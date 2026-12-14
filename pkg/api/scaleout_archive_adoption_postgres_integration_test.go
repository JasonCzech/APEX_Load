//go:build postgres_integration

package api

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/storage"
)

// so30PrimaryRunner returns a primary (slot 0) runner that holds the durable
// execution lease, with a 1 s fence headroom (lease TTL 10 s; tick again
// before a step that needs the lease).
func so30PrimaryRunner(t *testing.T, store *storage.SQLiteStore, owner string) (*TestRunner, *executionLeadership) {
	t.Helper()
	leader := newExecutionLeadership(store, owner)
	leader.ttl = 10 * time.Second
	leader.scaleOutEnabled = true // worker slot leases require a slot-aware primary lease row
	leader.tick()
	t.Cleanup(leader.relinquish)
	if !leader.IsAdmitted() {
		t.Fatal("primary did not acquire the execution lease")
	}
	tr := NewTestRunner(10, NewHub(), store, WithExecutionLeadership(leader))
	if !tr.durableExecutionFence {
		t.Fatal("primary runner is not durably fenced")
	}
	tr.scaleOutEnabled = true
	return tr, leader
}

// so30WorkerArchive writes a finalizable local archive for the durable
// terminal row id in worker slot's archive root.
func so30WorkerArchive(t *testing.T, store *storage.SQLiteStore, id string, slot int) *storage.RunArchiveRecord {
	t.Helper()
	durable, err := store.GetTest(id)
	if err != nil || durable.EndTime == nil {
		t.Fatalf("durable terminal row %s = %+v, %v", id, durable, err)
	}
	incarnation, err := storage.TestRunIncarnation(durable.InitialProvenance)
	if err != nil {
		t.Fatalf("TestRunIncarnation: %v", err)
	}
	archivePath := filepath.Join(resolveSlottedArchiveRoot(slot), id)
	if err := os.MkdirAll(archivePath, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := RunArchiveManifest{
		SchemaVersion: archiveSchemaVersion, TestID: id, TestName: id, Status: durable.Status,
		CreatedAt: durable.StartTime, CompletedAt: *durable.EndTime,
		Provenance: RunArchiveProvenance{RunIncarnation: incarnation, ExecutionGeneration: durable.ExecutionGeneration, ProjectID: durable.ProjectID},
	}
	manifestPath := filepath.Join(archivePath, runArchiveManifestFileName)
	if err := writeIndentedJSONFile(manifestPath, manifest); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	return &storage.RunArchiveRecord{
		TestID: id, SchemaVersion: archiveSchemaVersion, ArchiveBackend: archiveBackendFilesystem,
		ArchivePath: archivePath, ManifestPath: manifestPath, ManifestSHA256: sha256BytesHex(data),
		CreatedAt: durable.StartTime, CompletedAt: *durable.EndTime,
	}
}

func so30LeaseOwner(t *testing.T, store *storage.SQLiteStore, leaseName string) storage.SchedulerLeaseState {
	t.Helper()
	state, found, err := store.SchedulerLeaseStateContext(context.Background(), leaseName)
	if err != nil || !found {
		t.Fatalf("lease %s: found=%v err=%v", leaseName, found, err)
	}
	return state
}

// SO-30: the primary adopts a vacant worker slot's initial archive
// finalization only after the slot's term has ended: not within the fence
// headroom of the holder's expiry, not by ending the term of a slot that still
// has a run that is not terminal (L2), and not once a new holder took the slot
// (L5b). When it does adopt, it completes the finalization (L5a). An ended term
// is adopted only a fence headroom past the old holder's expiry (L1), and the
// rule is the same with scale-out off as in storage (L3).
func TestPostgresScaleOutPrimaryAdoptsWorkerArchiveOnlyAfterTermEnded(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", root)
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	store := openSetBasedBootPostgres(t)
	ctx := context.Background()
	tr, leader := so30PrimaryRunner(t, store, "so30-primary")
	now := time.Now().UTC().Truncate(time.Microsecond)
	slot1Lease, _ := storage.ExecutionLeaseNameForSlot(1)
	_, term1, err := store.TryAcquireSchedulerLeaseTerm(slot1Lease, "so30-worker-1", now, 2*time.Minute)
	if err != nil || term1 == nil {
		t.Fatalf("acquire slot 1: %+v %v", term1, err)
	}
	endAt := now.Add(5 * time.Second)
	startOnSlot1 := func(id string) *storage.TestRecord {
		t.Helper()
		row := &storage.TestRecord{ID: id, ProjectID: storage.DefaultProjectID, Name: id, Status: "RUNNING", StartTime: now, Groups: []any{}}
		if err := store.SaveTest(row); err != nil {
			t.Fatalf("SaveTest(%s): %v", id, err)
		}
		if ok, err := store.SetTestExecutionSlot(ctx, id, 1); err != nil || !ok {
			t.Fatalf("SetTestExecutionSlot(%s): %v %v", id, ok, err)
		}
		return row
	}
	// finishWithWorkerJob queues the worker's initial finalization, ends the
	// run (its window stays open for the job) and writes its archive.
	finishWithWorkerJob := func(id string) *storage.ArchiveFinalizationJob {
		t.Helper()
		row := startOnSlot1(id)
		archivePath := filepath.Join(resolveSlottedArchiveRoot(1), id)
		job := &storage.ArchiveFinalizationJob{TestID: id, ProjectID: storage.DefaultProjectID, ArchiveRecord: storage.RunArchiveRecord{
			TestID: id, ArchivePath: archivePath, ManifestPath: filepath.Join(archivePath, runArchiveManifestFileName), CreatedAt: now, CompletedAt: endAt,
		}}
		if held, created, err := store.SaveArchiveFinalizationJobIfOrphanIfLeaseHeld(job, slot1Lease, term1.OwnerID); err != nil || !held || !created {
			t.Fatalf("worker intent %s = (%v, %v, %v)", id, held, created, err)
		}
		row.Status, row.EndTime = "COMPLETE", &endAt
		if err := store.SaveTest(row); err != nil {
			t.Fatalf("SaveTest(%s terminal): %v", id, err)
		}
		if loaded, err := store.GetTest(id); err != nil || loaded.PlacementState != "in_window" || loaded.ExecutionSlot != 1 {
			t.Fatalf("terminal worker row %s = %+v, %v; want slot 1 in_window", id, loaded, err)
		}
		record := so30WorkerArchive(t, store, id, 1)
		if ok, err := store.UpdateArchiveFinalizationRecordIfToken(id, job.IntentToken, record); err != nil || !ok {
			t.Fatalf("record archive of %s: %v %v", id, ok, err)
		}
		job.ArchiveRecord = *record
		return job
	}
	job := finishWithWorkerJob("so30-adopt")
	laterJob := finishWithWorkerJob("so30-new-holder")
	busy := startOnSlot1("so30-busy")
	// The worker stops renewing: its term has expired, but only just.
	if err := store.ReleaseSchedulerLease(slot1Lease, term1.OwnerID); err != nil {
		t.Fatalf("ReleaseSchedulerLease: %v", err)
	}

	if err := tr.processArchiveFinalizationJob(ctx, job); err != nil {
		t.Fatalf("SO-30: primary processed a worker job within the fence headroom: %v", err)
	}
	if state := so30LeaseOwner(t, store, slot1Lease); state.OwnerID != term1.OwnerID {
		t.Fatalf("slot 1 term within headroom = %+v; want still owned by the worker", state)
	}

	// L2: past the headroom, but slot 1 still has a run that is not terminal:
	// the holder may only be stalled, so its term is not ended.
	time.Sleep(1200 * time.Millisecond)
	leader.tick()
	if err := tr.processArchiveFinalizationJob(ctx, job); err != nil {
		t.Fatalf("primary on a busy slot: %v", err)
	}
	if state := so30LeaseOwner(t, store, slot1Lease); state.OwnerID != term1.OwnerID {
		t.Errorf("L2: slot 1 term with a running run = %+v; want still owned by the worker", state)
	}
	if current, err := store.GetArchiveFinalizationJob(job.TestID); err != nil || current.IntentToken != job.IntentToken {
		t.Errorf("L2: job on a busy slot = %+v, %v; want left queued", current, err)
	}

	// Once the slot runs nothing, the primary ends the term and finalizes.
	busyEnd := time.Now().UTC().Truncate(time.Microsecond)
	busy.Status, busy.EndTime = "COMPLETE", &busyEnd
	if err := store.SaveTest(busy); err != nil {
		t.Fatalf("SaveTest(busy terminal): %v", err)
	}
	leader.tick()
	if err := tr.processArchiveFinalizationJob(ctx, job); err != nil {
		t.Fatalf("L5a: primary adoption failed: %v", err)
	}
	if state := so30LeaseOwner(t, store, slot1Lease); state.OwnerID != "" || state.Generation <= term1.Generation {
		t.Fatalf("slot 1 term after adoption = %+v; want ended by the primary", state)
	}
	if _, err := store.GetArchiveFinalizationJob(job.TestID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("L5a: adopted job still queued: %v", err)
	}
	if archived, err := store.GetRunArchive(job.TestID); err != nil || archived.ManifestSHA256 == "" {
		t.Fatalf("L5a: adopted archive not catalogued: %+v, %v", archived, err)
	}

	// L5b: a new holder takes slot 1. The primary leaves its other job alone
	// and may not annotate it.
	if _, termB, err := store.TryAcquireSchedulerLeaseTerm(slot1Lease, "so30-worker-1b", time.Now().UTC(), 2*time.Minute); err != nil || termB == nil {
		t.Fatalf("new holder of slot 1: %+v %v", termB, err)
	}
	leader.tick()
	if err := tr.processArchiveFinalizationJob(ctx, laterJob); err != nil {
		t.Fatalf("primary under a new holder: %v", err)
	}
	if _, err := store.GetRunArchive(laterJob.TestID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("L5b: primary published a job of the new holder's slot: %v", err)
	}
	tr.markArchiveFinalizationFailed(laterJob.TestID, laterJob.IntentToken, errors.New("primary"))
	if current, err := store.GetArchiveFinalizationJob(laterJob.TestID); err != nil || current.Attempts != 0 {
		t.Fatalf("L5b: job after the primary's mark = %+v, %v; want untouched", current, err)
	}

	// L1: a term that was already ended is adopted only a fence headroom past
	// the old holder's expiry. L3: with scale-out off the rule is storage's
	// (an ended term), never a live or merely expired one.
	slot2Lease, _ := storage.ExecutionLeaseNameForSlot(2)
	slot3Lease, _ := storage.ExecutionLeaseNameForSlot(3)
	_, term2, err := store.TryAcquireSchedulerLeaseTerm(slot2Lease, "so30-worker-2", time.Now().UTC(), 2*time.Minute)
	if err != nil || term2 == nil {
		t.Fatalf("acquire slot 2: %+v %v", term2, err)
	}
	_, term3, err := store.TryAcquireSchedulerLeaseTerm(slot3Lease, "so30-worker-3", time.Now().UTC(), 2*time.Minute)
	if err != nil || term3 == nil {
		t.Fatalf("acquire slot 3: %+v %v", term3, err)
	}
	tr.scaleOutEnabled = false
	if tr.archiveAdoptionWorkerTermEnded(ctx, 3) {
		t.Error("L3: scale-out off adopted a live worker term")
	}
	tr.scaleOutEnabled = true
	if err := store.ReleaseSchedulerLease(slot2Lease, term2.OwnerID); err != nil {
		t.Fatal(err)
	}
	if ended, err := store.TerminateExpiredSchedulerLeaseTerm(ctx, slot2Lease, term2.OwnerID, term2.Generation, 0); err != nil || !ended {
		t.Fatalf("end slot 2 term: %v %v", ended, err)
	}
	if err := store.ReleaseSchedulerLease(slot3Lease, term3.OwnerID); err != nil {
		t.Fatal(err)
	}
	if tr.archiveAdoptionWorkerTermEnded(ctx, 2) {
		t.Error("L1: adopted an ended term within the fence headroom of its holder's expiry")
	}
	tr.scaleOutEnabled = false
	if tr.archiveAdoptionWorkerTermEnded(ctx, 3) {
		t.Error("L3: scale-out off adopted a merely expired worker term")
	}
	time.Sleep(1200 * time.Millisecond)
	if !tr.archiveAdoptionWorkerTermEnded(ctx, 3) {
		t.Error("L3: scale-out off did not end an idle worker term expired past the headroom")
	}
	if state := so30LeaseOwner(t, store, slot3Lease); state.OwnerID != "" {
		t.Errorf("L3: slot 3 term = %+v; want ended, as storage requires", state)
	}
	tr.scaleOutEnabled = true
	if !tr.archiveAdoptionWorkerTermEnded(ctx, 2) {
		t.Fatal("L1: an ended term past the fence headroom was not adoptable")
	}
}

// M1: a worker that dies after its run ended but before collection finished
// leaves an unresolved collection intent and no finalization job. Once the
// worker term has ended, the primary retries that collection: it collects what
// the generators still hold, and exhausts the intent (recording the source as
// not collected and closing the window) when nothing is reachable by the
// terminal deadline. Within the fence headroom it does nothing. The terminal
// deadline of a worker's run is measured by the database clock, not the
// primary's (round 2, clocks), and the primary's first fenced write moves the
// row onto slot 0 (H1).
func TestPostgresScaleOutPrimaryRetriesDeadWorkerCollection(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", root)
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	t.Setenv("APEXLOAD_ARCHIVE_COLLECTION_MAX_BYTES", "1048576")
	t.Setenv("APEXLOAD_ARCHIVE_COLLECTION_CACHE_MAX_BYTES", "2097152")
	store := openSetBasedBootPostgres(t)
	ctx := context.Background()
	tr, leader := so30PrimaryRunner(t, store, "m1-primary")
	now := time.Now().UTC().Truncate(time.Microsecond)
	slot1Lease, _ := storage.ExecutionLeaseNameForSlot(1)
	_, term1, err := store.TryAcquireSchedulerLeaseTerm(slot1Lease, "m1-worker-1", now, 2*time.Minute)
	if err != nil || term1 == nil {
		t.Fatalf("acquire slot 1: %+v %v", term1, err)
	}
	token := bytes.Repeat([]byte{1}, 32)
	endAt := time.Now().UTC().Truncate(time.Microsecond)
	reachableIdentity := so30CollectingRun(t, store, "m1-reachable", 1, slot1Lease, term1.OwnerID, token, now, endAt, "gen-reachable")
	so30CollectingRun(t, store, "m1-unreachable", 1, slot1Lease, term1.OwnerID, token, now, endAt, "gen-unreachable")
	// A run that ended 7 h ago by the database clock is past the terminal
	// deadline whatever the primary's clock says.
	so30CollectingRun(t, store, "m1-overdue", 1, slot1Lease, term1.OwnerID, token, now.Add(-8*time.Hour), now.Add(-7*time.Hour), "gen-overdue")
	source := coverageArchiveClient(t, "m1-reachable")
	setSourceIdentityManifest(t, source, reachableIdentity)
	var dials, overdueDials, reads, closes atomic.Int32
	tr.setExecutionBackend(newDistributedExecutionBackend([]string{"unrelated"}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
		dials.Add(1)
		if target == "gen-overdue" {
			overdueDials.Add(1)
		}
		if target == "gen-reachable" {
			return &collectionRetryArchiveClient{source: source, reads: &reads, closes: &closes}, nil
		}
		return nil, errors.New("generator gone with its worker")
	}))
	if err := store.ReleaseSchedulerLease(slot1Lease, term1.OwnerID); err != nil {
		t.Fatalf("ReleaseSchedulerLease: %v", err)
	}

	if err := tr.retryRunArchiveCollections(ctx, time.Now().UTC()); err != nil {
		t.Fatalf("retry within the fence headroom: %v", err)
	}
	if dials.Load() != 0 {
		t.Fatal("M1: primary collected a worker run within the fence headroom")
	}

	// The primary's clock runs 8 h behind the database's.
	time.Sleep(1200 * time.Millisecond)
	leader.tick()
	_ = tr.retryRunArchiveCollections(ctx, time.Now().UTC().Add(-8*time.Hour)) // the unreachable source fails this attempt
	if state := so30LeaseOwner(t, store, slot1Lease); state.OwnerID != "" {
		t.Errorf("M1: slot 1 term = %+v; want ended by the primary", state)
	}
	if job, err := store.GetArchiveFinalizationJob("m1-reachable"); err != nil || job == nil {
		t.Errorf("M1: reachable worker run not collected by the primary: %v", err)
	}
	if intent, err := store.GetRunArchiveCollection("m1-reachable"); err != nil || !intent.Resolved {
		t.Errorf("M1: reachable collection intent = %+v, %v; want resolved", intent, err)
	}
	unreachable, err := store.GetRunArchiveCollection("m1-unreachable")
	if err != nil || unreachable.Attempts != 1 || unreachable.Exhausted {
		t.Errorf("M1: unreachable collection intent = %+v, %v; want one attempt spent", unreachable, err)
	}
	for _, id := range []string{"m1-reachable", "m1-unreachable", "m1-overdue"} {
		if loaded, err := store.GetTest(id); err != nil || loaded.ExecutionSlot != 0 || loaded.IntendedSlot != 1 {
			t.Errorf("H1: adopted worker row %s = %+v, %v; want moved to slot 0 with slot 1 kept as intended", id, loaded, err)
		}
	}

	// Past the terminal deadline by the database clock nothing is fetched:
	// the intent is exhausted and the run's window closes.
	if overdueDials.Load() != 0 {
		t.Fatal("clocks: a collection past its terminal deadline by the database clock dialed a generator")
	}
	if overdue, err := store.GetRunArchiveCollection("m1-overdue"); err != nil || !overdue.Exhausted {
		t.Errorf("M1: overdue collection intent = %+v, %v; want exhausted", overdue, err)
	}
	if loaded, err := store.GetTest("m1-overdue"); err != nil || loaded.PlacementState != "completed" {
		t.Errorf("M1: exhausted worker row = %+v, %v; want its window closed", loaded, err)
	}
	if emptiness, err := store.CheckWorkerSlotEmptinessContext(ctx, 1); err != nil || emptiness.PendingArchives != 0 {
		t.Errorf("H1: slot 1 pending archives = %+v, %v; want none once the primary adopted them", emptiness, err)
	}
}

// so30CollectingRun ends a run on a worker slot whose archive the worker never
// collected: an unresolved collection intent for the targets, written under the
// worker's lease, and a terminal row still in its window. It returns the
// source identity of the first target.
func so30CollectingRun(t *testing.T, store *storage.SQLiteStore, id string, slot int, lease, owner string, token []byte, start, end time.Time, targets ...string) string {
	t.Helper()
	ctx := context.Background()
	row := &storage.TestRecord{ID: id, ProjectID: storage.DefaultProjectID, Name: id, Status: "RUNNING", StartTime: start, Groups: []any{}}
	if err := store.SaveTest(row); err != nil {
		t.Fatalf("SaveTest(%s): %v", id, err)
	}
	if ok, err := store.SetTestExecutionSlot(ctx, id, slot); err != nil || !ok {
		t.Fatalf("SetTestExecutionSlot(%s): %v %v", id, ok, err)
	}
	sources := make(map[string]string, len(targets))
	for _, target := range targets {
		sources[target] = generatorrpc.ArchiveSourceIdentity(id, token, target)
	}
	if _, saved, err := store.PrepareRunArchiveCollection(id, storage.DefaultProjectID, start, sources, lease, owner); err != nil || !saved {
		t.Fatalf("worker collection intent %s: %v %v", id, saved, err)
	}
	row.Status, row.EndTime = "COMPLETE", &end
	if err := store.SaveTest(row); err != nil {
		t.Fatalf("SaveTest(%s terminal): %v", id, err)
	}
	if loaded, err := store.GetTest(id); err != nil || loaded.PlacementState != "in_window" || loaded.ExecutionSlot != slot {
		t.Fatalf("terminal worker row %s = %+v, %v; want slot %d in_window", id, loaded, err, slot)
	}
	return sources[targets[0]]
}

// so30TakeoverDial is the primary's generator dialer for h1-takeover: a new
// holder takes slot 1 while the primary is collecting. Every other target is
// gone with its worker.
type so30TakeoverDial struct {
	store                            *storage.SQLiteStore
	lease                            string
	source                           archiveArtifactClient
	dials, otherDials, reads, closes atomic.Int32
	once                             sync.Once
	termB                            *storage.SchedulerLease
	takeoverErr                      error
}

func (d *so30TakeoverDial) dial(_ context.Context, target string) (generatorClient, error) {
	d.dials.Add(1)
	if target != "gen-takeover" {
		d.otherDials.Add(1)
		return nil, errors.New("generator gone with its worker")
	}
	d.once.Do(func() {
		_, d.termB, d.takeoverErr = d.store.TryAcquireSchedulerLeaseTerm(d.lease, "h1-worker-1b", time.Now().UTC(), 2*time.Minute)
	})
	return &collectionRetryArchiveClient{source: d.source, reads: &d.reads, closes: &d.closes}, nil
}

// H1 and round 3, M1 (per-pod archive staging: APEXLOAD_ARCHIVE_STAGING_DIR
// unset). A slot-1 directory already exists on the primary's own volume (left
// by an older build, or made by a lock), and still the primary collects the
// run it adopts from slot 1 in its own root, where its own cleanup retires the
// copies once the archive is published. A new holder takes slot 1 while the
// primary is collecting (h1-takeover): the primary still publishes, the new
// holder can neither annotate nor inherit the job (slot 1 counts no pending
// archive), and the primary completes it. A live slot-3 worker's queued job is
// left alone without making slot 3's directory on the primary's volume.
func TestPostgresScaleOutPrimaryCollectsAdoptedRunInItsOwnRootWithPerPodStaging(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", root)
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	t.Setenv("APEXLOAD_ARCHIVE_STAGING_DIR", "")
	t.Setenv("APEXLOAD_ARCHIVE_COLLECTION_MAX_BYTES", "1048576")
	t.Setenv("APEXLOAD_ARCHIVE_COLLECTION_CACHE_MAX_BYTES", "2097152")
	store := openSetBasedBootPostgres(t)
	ctx := context.Background()
	tr, leader := so30PrimaryRunner(t, store, "h1-primary")
	now := time.Now().UTC().Truncate(time.Microsecond)
	endAt := now.Add(time.Second)
	token := bytes.Repeat([]byte{1}, 32)
	ownRoot, err := resolveArchiveDirectoryRoot(resolveSlottedArchiveRoot(0), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(resolveSlottedArchiveRoot(1), 0o755); err != nil {
		t.Fatal(err)
	}

	slot1Lease, _ := storage.ExecutionLeaseNameForSlot(1)
	_, term1, err := store.TryAcquireSchedulerLeaseTerm(slot1Lease, "h1-worker-1", now, 2*time.Minute)
	if err != nil || term1 == nil {
		t.Fatalf("acquire slot 1: %+v %v", term1, err)
	}
	takeoverIdentity := so30CollectingRun(t, store, "h1-takeover", 1, slot1Lease, term1.OwnerID, token, now, endAt, "gen-takeover")
	takeoverSource := coverageArchiveClient(t, "h1-takeover")
	setSourceIdentityManifest(t, takeoverSource, takeoverIdentity)

	// A live slot-3 worker's queued finalization, its archive on its own volume.
	slot3Lease, _ := storage.ExecutionLeaseNameForSlot(3)
	_, term3, err := store.TryAcquireSchedulerLeaseTerm(slot3Lease, "h1-worker-3", now, 2*time.Minute)
	if err != nil || term3 == nil {
		t.Fatalf("acquire slot 3: %+v %v", term3, err)
	}
	liveRow := &storage.TestRecord{ID: "h1-live-worker", ProjectID: storage.DefaultProjectID, Name: "h1-live-worker", Status: "RUNNING", StartTime: now, Groups: []any{}}
	if err := store.SaveTest(liveRow); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.SetTestExecutionSlot(ctx, liveRow.ID, 3); err != nil || !ok {
		t.Fatalf("SetTestExecutionSlot(live): %v %v", ok, err)
	}
	// The resolved root, as a worker records it (on this host's temporary
	// directory the configured one can be a symlink).
	livePath := filepath.Join(ownRoot, "_slots", "slot-3", liveRow.ID)
	liveJob := &storage.ArchiveFinalizationJob{TestID: liveRow.ID, ProjectID: storage.DefaultProjectID, ArchiveRecord: storage.RunArchiveRecord{
		TestID: liveRow.ID, ArchivePath: livePath, ManifestPath: filepath.Join(livePath, runArchiveManifestFileName), CreatedAt: now, CompletedAt: endAt,
	}}
	if held, created, err := store.SaveArchiveFinalizationJobIfOrphanIfLeaseHeld(liveJob, slot3Lease, term3.OwnerID); err != nil || !held || !created {
		t.Fatalf("live worker intent = (%v, %v, %v)", held, created, err)
	}
	liveRow.Status, liveRow.EndTime = "COMPLETE", &endAt
	if err := store.SaveTest(liveRow); err != nil {
		t.Fatal(err)
	}

	dial := &so30TakeoverDial{store: store, lease: slot1Lease, source: takeoverSource}
	tr.setExecutionBackend(newDistributedExecutionBackend([]string{"unrelated"}, time.Second, dial.dial))
	if err := store.ReleaseSchedulerLease(slot1Lease, term1.OwnerID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	leader.tick()
	if err := tr.retryRunArchiveCollections(ctx, time.Now().UTC()); err != nil {
		t.Fatalf("primary collection pass: %v", err)
	}
	if dial.takeoverErr != nil || dial.termB == nil {
		t.Fatalf("new holder of slot 1: %+v %v", dial.termB, dial.takeoverErr)
	}

	job, err := store.GetArchiveFinalizationJob("h1-takeover")
	if err != nil || job == nil {
		t.Fatalf("H1: collection adopted before a new holder took the slot was not published: %v", err)
	}
	if !strings.HasPrefix(job.ArchiveRecord.ArchivePath, ownRoot+string(filepath.Separator)) || strings.Contains(job.ArchiveRecord.ArchivePath, string(filepath.Separator)+"_slots"+string(filepath.Separator)) {
		t.Errorf("M1: with per-pod staging the primary staged %q outside its own root %q", job.ArchiveRecord.ArchivePath, ownRoot)
	}
	takeoverIntent, err := store.GetRunArchiveCollection("h1-takeover")
	if err != nil {
		t.Fatal(err)
	}
	ownCache := filepath.Join(ownRoot, "_collection", "h1-takeover", takeoverIntent.IntentToken)
	if _, err := os.Stat(ownCache); err != nil {
		t.Errorf("M1: no collection cache in the primary's own root: %v", err)
	}
	for _, leaked := range []string{"_collection", "remote"} {
		if _, err := os.Stat(filepath.Join(resolveSlottedArchiveRoot(1), leaked)); !os.IsNotExist(err) {
			t.Errorf("M1: primary wrote %s into slot 1's directory with per-pod staging (%v)", leaked, err)
		}
	}
	if loaded, err := store.GetTest("h1-takeover"); err != nil || loaded.ExecutionSlot != 0 || loaded.IntendedSlot != 1 {
		t.Fatalf("H1: adopted row = %+v, %v; want on slot 0", loaded, err)
	}
	if held, err := store.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(job.TestID, job.IntentToken, errors.New("new holder"), time.Now().UTC(), slot1Lease, dial.termB.OwnerID); err != nil {
		t.Fatalf("new holder mark: %v %v", held, err)
	}
	moved := job.ArchiveRecord
	moved.ArchivePath += "-moved"
	if held, updated, err := store.UpdateArchiveFinalizationRecordIfTokenAndLeaseHeld(job.TestID, job.IntentToken, &moved, slot1Lease, dial.termB.OwnerID); err != nil || held || updated {
		t.Errorf("H1: new holder record update on the primary's job = (%v, %v, %v), want refused", held, updated, err)
	}
	if current, err := store.GetArchiveFinalizationJob(job.TestID); err != nil || current.Attempts != 0 || current.ArchiveRecord.ArchivePath != job.ArchiveRecord.ArchivePath {
		t.Errorf("H1: job after the new holder's writes = %+v, %v; want untouched", current, err)
	}
	if emptiness, err := store.CheckWorkerSlotEmptinessContext(ctx, 1); err != nil || emptiness.PendingArchives != 0 {
		t.Errorf("H1: slot 1 pending archives under the new holder = %+v, %v; want none", emptiness, err)
	}
	leader.tick()
	if err := tr.processArchiveFinalizationJob(ctx, job); err != nil {
		t.Fatalf("H1: primary finalization of its adopted job: %v", err)
	}
	if archived, err := store.GetRunArchive(job.TestID); err != nil || archived.ManifestSHA256 == "" {
		t.Fatalf("H1: adopted archive not catalogued: %+v, %v", archived, err)
	}

	// M1(2): the live worker's job is left before its root's fence is taken.
	if err := tr.processArchiveFinalizationJob(ctx, liveJob); err != nil {
		t.Errorf("primary pass over a live worker's job: %v", err)
	}
	if _, err := os.Stat(resolveSlottedArchiveRoot(3)); !os.IsNotExist(err) {
		t.Errorf("M1: the primary made slot 3's directory on its own volume for a job it does not own (%v)", err)
	}
	if current, err := store.GetArchiveFinalizationJob(liveJob.TestID); err != nil || current.Attempts != 0 {
		t.Errorf("live worker job = %+v, %v; want untouched", current, err)
	}

	// M1(3): the primary's own cleanup retires the published copies.
	if err := tr.retirePublishedCollectionCaches(ctx); err != nil {
		t.Fatalf("collection cache cleanup: %v", err)
	}
	if _, err := os.Stat(ownCache); !os.IsNotExist(err) {
		t.Errorf("M1: the published run's collection cache stays in the primary's root (%v)", err)
	}
}

// M-b and round 3, M1 (shared archive staging: APEXLOAD_ARCHIVE_STAGING_DIR
// set, as the chart sets it with archiveStaging.persistence.enabled): the
// primary collects a run it adopts from a worker slot in that slot's root,
// where the worker's files are.
//   - mb-cached: the worker verified one of two sources into its collection
//     cache, then died. Past the terminal deadline the primary publishes from
//     that cache without dialing a generator. Once the archive is published,
//     the primary's cleanup retires the cached copy in the vacant slot's root.
//   - mb-committed: the worker committed the merged source and died before
//     its outbox write. The primary publishes that source.
func TestPostgresScaleOutPrimaryKeepsAdoptedCollection(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", root)
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	t.Setenv("APEXLOAD_ARCHIVE_STAGING_DIR", filepath.Join(root, "_object_staging"))
	t.Setenv("APEXLOAD_ARCHIVE_COLLECTION_MAX_BYTES", "1048576")
	t.Setenv("APEXLOAD_ARCHIVE_COLLECTION_CACHE_MAX_BYTES", "2097152")
	store := openSetBasedBootPostgres(t)
	ctx := context.Background()
	tr, leader := so30PrimaryRunner(t, store, "mb-primary")
	now := time.Now().UTC().Truncate(time.Microsecond)
	endAt := now.Add(time.Second)
	token := bytes.Repeat([]byte{1}, 32)

	// A slot-2 worker on the same archive root (shared staging).
	workerLeadership := newSlotExecutionLeadership(store, "mb-worker-2", 2)
	workerLeadership.tick()
	if !workerLeadership.IsLeader() {
		t.Fatal("worker did not acquire slot 2")
	}
	worker := NewTestRunner(10, NewHub(), store, WithExecutionLeadership(workerLeadership))
	t.Cleanup(worker.beginShutdown)
	worker.scaleOutEnabled = true
	if !worker.durableExecutionFence || worker.runnerExecutionSlot() != 2 {
		t.Fatalf("slot-2 worker runner: fenced=%v slot=%d", worker.durableExecutionFence, worker.runnerExecutionSlot())
	}
	slot2Lease, _ := storage.ExecutionLeaseNameForSlot(2)
	workerOwner, _ := workerLeadership.executionLeaseTerm()
	workerStage := func(id string, targets []string, clients map[string]generatorClient) (*storage.RunArchiveRecord, error) {
		t.Helper()
		row, err := store.GetTest(id)
		if err != nil {
			t.Fatalf("GetTest(%s): %v", id, err)
		}
		run := managedTestFromRecord(row)
		run.remoteClientsByTarget = clients
		return newDistributedExecutionBackend(targets, time.Second, nil).stageRemoteArchive(worker, run, row.Status, "", *row.EndTime, true)
	}
	// mb-cached ended 7 h ago; the worker cached source a, never lost.
	cachedIdentity := so30CollectingRun(t, store, "mb-cached", 2, slot2Lease, workerOwner, token, now.Add(-8*time.Hour), now.Add(-7*time.Hour), "a", "lost")
	cachedSource := coverageArchiveClient(t, "mb-cached")
	setSourceIdentityManifest(t, cachedSource, cachedIdentity)
	if record, err := workerStage("mb-cached", []string{"a", "lost"}, map[string]generatorClient{"a": cachedSource}); err == nil || record != nil {
		t.Fatalf("worker stage without a required source = %+v, %v; want refused", record, err)
	}
	cachedIntent, err := store.GetRunArchiveCollection("mb-cached")
	if err != nil || len(cachedIntent.CachedSources) != 1 {
		t.Fatalf("worker cache of mb-cached = %+v, %v; want source a cached", cachedIntent, err)
	}
	committedIdentity := so30CollectingRun(t, store, "mb-committed", 2, slot2Lease, workerOwner, token, now, endAt, "c")
	committedSource := coverageArchiveClient(t, "mb-committed")
	setSourceIdentityManifest(t, committedSource, committedIdentity)
	committed, err := workerStage("mb-committed", []string{"c"}, map[string]generatorClient{"c": committedSource})
	if err != nil || committed == nil {
		t.Fatalf("worker stage of mb-committed: %+v, %v", committed, err)
	}
	slot2Root, err := resolveArchiveDirectoryRoot(resolveSlottedArchiveRoot(2), false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(committed.ArchivePath, slot2Root+string(filepath.Separator)) {
		t.Fatalf("worker committed %q outside its slot root %q", committed.ArchivePath, slot2Root)
	}
	slot2Cache := filepath.Join(slot2Root, "_collection", "mb-cached", cachedIntent.IntentToken)
	if _, err := os.Stat(slot2Cache); err != nil {
		t.Fatalf("worker cache directory of mb-cached: %v", err)
	}

	var dials atomic.Int32
	tr.setExecutionBackend(newDistributedExecutionBackend([]string{"unrelated"}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
		dials.Add(1)
		return nil, errors.New("generator gone with its worker")
	}))
	// The worker dies.
	if err := store.ReleaseSchedulerLease(slot2Lease, workerOwner); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	leader.tick()
	if err := tr.retryRunArchiveCollections(ctx, time.Now().UTC()); err != nil {
		t.Fatalf("primary collection pass: %v", err)
	}
	if dials.Load() != 0 {
		t.Errorf("M-b: primary dialed %d generators for runs whose sources the worker had cached or committed", dials.Load())
	}

	// mb-cached: published from the worker's cache in the worker's root.
	cachedJob, err := store.GetArchiveFinalizationJob("mb-cached")
	if err != nil || cachedJob == nil {
		t.Fatalf("M-b: primary did not publish from the worker's cache: %v", err)
	}
	if !strings.HasPrefix(cachedJob.ArchiveRecord.ArchivePath, slot2Root+string(filepath.Separator)) {
		t.Errorf("M-b: primary staged %q outside the worker's shared root", cachedJob.ArchiveRecord.ArchivePath)
	}
	manifest, err := loadRunArchiveManifestFromRecord(&cachedJob.ArchiveRecord)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.SourceCoverage == nil || len(manifest.SourceCoverage.Sources) != 2 {
		t.Fatalf("M-b: coverage = %+v", manifest.SourceCoverage)
	}
	for _, source := range manifest.SourceCoverage.Sources {
		if source.Collected != (source.Target == "a") {
			t.Errorf("M-b: source %s collected=%v; want only the cached source a", source.Target, source.Collected)
		}
	}
	// mb-committed: the worker's committed source, published as it is.
	committedJob, err := store.GetArchiveFinalizationJob("mb-committed")
	if err != nil || committedJob == nil {
		t.Fatalf("committed worker source not published: %v", err)
	}
	publishedPath, err := filepath.EvalSymlinks(committedJob.ArchiveRecord.ArchivePath)
	if err != nil || publishedPath != committed.ArchivePath {
		t.Fatalf("published %q (%v); want the worker's committed source %q", publishedPath, err, committed.ArchivePath)
	}
	for _, id := range []string{"mb-cached", "mb-committed"} {
		if loaded, err := store.GetTest(id); err != nil || loaded.ExecutionSlot != 0 || loaded.IntendedSlot != 2 {
			t.Errorf("H1: adopted row %s = %+v, %v; want on slot 0", id, loaded, err)
		}
	}

	// M1(3): once mb-cached is published, the primary retires the worker's
	// cached copy in the vacant slot's root.
	leader.tick()
	if err := tr.processArchiveFinalizationJob(ctx, cachedJob); err != nil {
		t.Fatalf("primary finalization of mb-cached: %v", err)
	}
	if archived, err := store.GetRunArchive("mb-cached"); err != nil || archived.ManifestSHA256 == "" {
		t.Fatalf("mb-cached not catalogued: %+v, %v", archived, err)
	}
	if err := tr.retirePublishedCollectionCaches(ctx); err != nil {
		t.Fatalf("collection cache cleanup: %v", err)
	}
	if _, err := os.Stat(slot2Cache); !os.IsNotExist(err) {
		t.Errorf("M1: the published run's cached copy stays in the vacant slot 2 root (%v)", err)
	}
}

// so30MonitorPendingStore reports a canonical provider monitor job of
// pendingRun as still reconciling, the state a dead worker's run in its window
// keeps while no controller polls it.
type so30MonitorPendingStore struct {
	SQLiteStore *storage.SQLiteStore
	pendingRun  string
}

func (s *so30MonitorPendingStore) ListRunMonitorJobs(project, run string) ([]storage.RunMonitorJob, error) {
	jobs, err := s.SQLiteStore.ListRunMonitorJobs(project, run)
	if err == nil && run == s.pendingRun {
		jobs = append(jobs, storage.RunMonitorJob{ID: "l3-monitor", ProjectID: project, RunID: run, State: "reconciling",
			Source: storage.MonitorSource{ID: "l3-source", Pack: monitorprovider.PackPrometheusQuery}})
	}
	return jobs, err
}

// Round 3, L3: the primary's finalization gate moves a dead worker's run that
// is still in its window onto slot 0 before the finalization waits on the
// run's monitoring. Slot 0 polls the direct monitor jobs only of its own runs
// and of closed ones, so without the move the wait would not end until the
// slot had a new holder. The job stays queued and unannotated.
func TestPostgresScaleOutPrimaryAdoptsWorkerRunBeforeWaitingOnItsMonitors(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", root)
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	base := openSetBasedBootPostgres(t)
	store := sqliteOverlay(&so30MonitorPendingStore{SQLiteStore: base, pendingRun: "l3-monitored"})
	ctx := context.Background()
	leader := newExecutionLeadership(store, "l3-primary")
	leader.ttl = 10 * time.Second
	leader.scaleOutEnabled = true
	leader.tick()
	t.Cleanup(leader.relinquish)
	if !leader.IsAdmitted() {
		t.Fatal("primary did not acquire the execution lease")
	}
	tr := NewTestRunner(10, NewHub(), store, WithExecutionLeadership(leader))
	if !tr.durableExecutionFence {
		t.Fatal("primary runner is not durably fenced")
	}
	tr.scaleOutEnabled = true
	now := time.Now().UTC().Truncate(time.Microsecond)
	endAt := now.Add(time.Second)
	slot1Lease, _ := storage.ExecutionLeaseNameForSlot(1)
	_, term1, err := base.TryAcquireSchedulerLeaseTerm(slot1Lease, "l3-worker-1", now, 2*time.Minute)
	if err != nil || term1 == nil {
		t.Fatalf("acquire slot 1: %+v %v", term1, err)
	}
	id := "l3-monitored"
	row := &storage.TestRecord{ID: id, ProjectID: storage.DefaultProjectID, Name: id, Status: "RUNNING", StartTime: now, Groups: []any{}}
	if err := base.SaveTest(row); err != nil {
		t.Fatal(err)
	}
	if ok, err := base.SetTestExecutionSlot(ctx, id, 1); err != nil || !ok {
		t.Fatalf("SetTestExecutionSlot: %v %v", ok, err)
	}
	archivePath := filepath.Join(resolveSlottedArchiveRoot(1), id)
	job := &storage.ArchiveFinalizationJob{TestID: id, ProjectID: storage.DefaultProjectID, ArchiveRecord: storage.RunArchiveRecord{
		TestID: id, ArchivePath: archivePath, ManifestPath: filepath.Join(archivePath, runArchiveManifestFileName), CreatedAt: now, CompletedAt: endAt,
	}}
	if held, created, err := base.SaveArchiveFinalizationJobIfOrphanIfLeaseHeld(job, slot1Lease, term1.OwnerID); err != nil || !held || !created {
		t.Fatalf("worker intent = (%v, %v, %v)", held, created, err)
	}
	row.Status, row.EndTime = "COMPLETE", &endAt
	if err := base.SaveTest(row); err != nil {
		t.Fatal(err)
	}
	record := so30WorkerArchive(t, base, id, 1)
	if ok, err := base.UpdateArchiveFinalizationRecordIfToken(id, job.IntentToken, record); err != nil || !ok {
		t.Fatalf("record archive: %v %v", ok, err)
	}
	job.ArchiveRecord = *record
	if err := base.ReleaseSchedulerLease(slot1Lease, term1.OwnerID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	leader.tick()

	if err := tr.processArchiveFinalizationJob(ctx, job); !errors.Is(err, errMonitoringPending) {
		t.Fatalf("finalization while the run's monitoring is pending = %v; want errMonitoringPending", err)
	}
	if loaded, err := base.GetTest(id); err != nil || loaded.ExecutionSlot != 0 || loaded.IntendedSlot != 1 || loaded.PlacementState != "in_window" {
		t.Fatalf("L3: run after the primary's gate = %+v, %v; want moved onto slot 0 in its window", loaded, err)
	}
	if current, err := base.GetArchiveFinalizationJob(id); err != nil || current.Attempts != 0 {
		t.Fatalf("L3: job after a pending-monitoring pass = %+v, %v; want queued and unannotated", current, err)
	}
	if _, err := base.GetRunArchive(id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("archive published while monitoring was pending: %v", err)
	}
}

// so30EndedWorkerRun runs id on worker slot under that slot's holder (lease,
// owner), queues the holder's initial finalization, ends the run and writes
// its archive in the slot's root. The terminal row stays in its window.
func so30EndedWorkerRun(t *testing.T, store *storage.SQLiteStore, id string, slot int, lease, owner string) *storage.ArchiveFinalizationJob {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	endAt := now.Add(time.Second)
	row := &storage.TestRecord{ID: id, ProjectID: storage.DefaultProjectID, Name: id, Status: "RUNNING", StartTime: now, Groups: []any{}}
	if err := store.SaveTest(row); err != nil {
		t.Fatalf("SaveTest(%s): %v", id, err)
	}
	if ok, err := store.SetTestExecutionSlot(context.Background(), id, slot); err != nil || !ok {
		t.Fatalf("SetTestExecutionSlot(%s): %v %v", id, ok, err)
	}
	archivePath := filepath.Join(resolveSlottedArchiveRoot(slot), id)
	job := &storage.ArchiveFinalizationJob{TestID: id, ProjectID: storage.DefaultProjectID, ArchiveRecord: storage.RunArchiveRecord{
		TestID: id, ArchivePath: archivePath, ManifestPath: filepath.Join(archivePath, runArchiveManifestFileName), CreatedAt: now, CompletedAt: endAt,
	}}
	if held, created, err := store.SaveArchiveFinalizationJobIfOrphanIfLeaseHeld(job, lease, owner); err != nil || !held || !created {
		t.Fatalf("worker intent %s = (%v, %v, %v)", id, held, created, err)
	}
	row.Status, row.EndTime = "COMPLETE", &endAt
	if err := store.SaveTest(row); err != nil {
		t.Fatalf("SaveTest(%s terminal): %v", id, err)
	}
	record := so30WorkerArchive(t, store, id, slot)
	if ok, err := store.UpdateArchiveFinalizationRecordIfToken(id, job.IntentToken, record); err != nil || !ok {
		t.Fatalf("record archive of %s: %v %v", id, ok, err)
	}
	job.ArchiveRecord = *record
	return job
}

// Round 4, L-1: with scale-out a controller gates every finalization job
// before it takes the job's source fence, and waits on a busy fence only a
// second. A slot's next holder leaves a run the primary adopted from that
// slot, whose source is in the holder's own root, without queueing behind the
// primary's upload; the primary leaves a job whose fence a frozen worker still
// holds for a later pass instead of waiting out its attempt, and finalizes it
// once the fence is free.
func TestPostgresScaleOutFinalizationGatesBeforeWaitingOnASourceFence(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("APEXLOAD_ARCHIVE_DIR", root)
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	t.Setenv("APEXLOAD_ARCHIVE_STAGING_DIR", filepath.Join(root, "_object_staging"))
	store := openSetBasedBootPostgres(t)
	ctx := context.Background()
	tr, leader := so30PrimaryRunner(t, store, "l1-primary")
	primary := so30LeaseOwner(t, store, storage.ExecutionLeaseName)
	slot1Lease, _ := storage.ExecutionLeaseNameForSlot(1)
	slot2Lease, _ := storage.ExecutionLeaseNameForSlot(2)
	_, term1, err := store.TryAcquireSchedulerLeaseTerm(slot1Lease, "l1-worker-1", time.Now().UTC(), 2*time.Minute)
	if err != nil || term1 == nil {
		t.Fatalf("acquire slot 1: %+v %v", term1, err)
	}
	_, term2, err := store.TryAcquireSchedulerLeaseTerm(slot2Lease, "l1-worker-2", time.Now().UTC(), 2*time.Minute)
	if err != nil || term2 == nil {
		t.Fatalf("acquire slot 2: %+v %v", term2, err)
	}
	adoptedJob := so30EndedWorkerRun(t, store, "l1-adopted", 1, slot1Lease, term1.OwnerID)
	frozenJob := so30EndedWorkerRun(t, store, "l1-frozen", 2, slot2Lease, term2.OwnerID)

	// Slot 1's holder dies, the primary adopts its run and is uploading it
	// (it holds the run's source fence) when slot 1 gets a new holder.
	if err := store.ReleaseSchedulerLease(slot1Lease, term1.OwnerID); err != nil {
		t.Fatal(err)
	}
	if ended, err := store.TerminateExpiredSchedulerLeaseTerm(ctx, slot1Lease, term1.OwnerID, term1.Generation, 0); err != nil || !ended {
		t.Fatalf("end slot 1 term: %v %v", ended, err)
	}
	if held, adopted, err := store.AdoptWorkerArchiveRunIfLeaseHeld(adoptedJob.TestID, storage.ExecutionLeaseName, primary.OwnerID); err != nil || !held || !adopted {
		t.Fatalf("primary adoption = (%v, %v, %v)", held, adopted, err)
	}
	releaseUpload, err := lockArchivePublicationSourceInRoot(ctx, resolveSlottedArchiveRoot(1), adoptedJob.TestID)
	if err != nil {
		t.Fatal(err)
	}
	workerLeader := newSlotExecutionLeadership(store, "l1-worker-1b", 1)
	workerLeader.ttl = 10 * time.Second
	workerLeader.tick()
	t.Cleanup(workerLeader.relinquish)
	if !workerLeader.IsAdmitted() {
		t.Fatal("the new holder did not acquire slot 1")
	}
	worker := NewTestRunner(10, NewHub(), store, WithExecutionLeadership(workerLeader))
	worker.scaleOutEnabled = true
	if slot := worker.runnerExecutionSlot(); slot != 1 {
		t.Fatalf("new holder runs slot %d; want 1", slot)
	}
	attemptCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	started := time.Now()
	err = worker.processArchiveFinalizationJob(attemptCtx, adoptedJob)
	elapsed := time.Since(started)
	cancel()
	releaseUpload()
	// Leaving the job at once, not after a second's wait on the fence, shows
	// the holder never queued on it.
	if err != nil || elapsed >= 900*time.Millisecond {
		t.Fatalf("L-1: new holder of slot 1 on the primary's adopted run = %v after %v; want left before its source fence", err, elapsed)
	}
	if current, err := store.GetArchiveFinalizationJob(adoptedJob.TestID); err != nil || current.IntentToken != adoptedJob.IntentToken || current.Attempts != 0 {
		t.Fatalf("adopted job after the holder's pass = %+v, %v; want untouched", current, err)
	}

	// Slot 2's holder froze holding its run's source fence, and its term
	// expired past the fence headroom.
	releaseFrozen, err := lockArchivePublicationSourceInRoot(ctx, resolveSlottedArchiveRoot(2), frozenJob.TestID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ReleaseSchedulerLease(slot2Lease, term2.OwnerID); err != nil {
		releaseFrozen()
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	leader.tick()
	attemptCtx, cancel = context.WithTimeout(ctx, 5*time.Second)
	started = time.Now()
	err = tr.processArchiveFinalizationJob(attemptCtx, frozenJob)
	elapsed = time.Since(started)
	cancel()
	if err != nil || elapsed > 3*time.Second {
		releaseFrozen()
		t.Fatalf("L-1: primary on a busy source fence = %v after %v; want left after about a second", err, elapsed)
	}
	if current, err := store.GetArchiveFinalizationJob(frozenJob.TestID); err != nil || current.Attempts != 0 {
		releaseFrozen()
		t.Fatalf("job after a busy-fence pass = %+v, %v; want queued and unannotated", current, err)
	}
	releaseFrozen()
	leader.tick()
	if err := tr.processArchiveFinalizationJob(ctx, frozenJob); err != nil {
		t.Fatalf("primary once the fence is free: %v", err)
	}
	if _, err := store.GetArchiveFinalizationJob(frozenJob.TestID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("job still queued after the fence was free: %v", err)
	}
	if archived, err := store.GetRunArchive(frozenJob.TestID); err != nil || archived.ManifestSHA256 == "" {
		t.Fatalf("frozen worker's run not catalogued: %+v, %v", archived, err)
	}
}

// Round 4, L-2: a run that ends before its window drops the advisory intended
// slot it was waiting on, so a closed or in-window terminal row on slot 0
// names a worker slot only where the primary adopted that slot's archive
// work. The rows are built through real transitions: a pending run pointed at
// slot 2 then cancelled, and a run granted to slot 2 then cancelled (closed,
// and in its window with archive work queued). An adopted run keeps its worker
// slot through a later terminal write.
func TestPostgresScaleOutRunEndedBeforeItsWindowIsNotAdopted(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", root)
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	t.Setenv("APEXLOAD_ARCHIVE_STAGING_DIR", filepath.Join(root, "_object_staging"))
	store := openSetBasedBootPostgres(t)
	ctx := context.Background()
	tr, _ := so30PrimaryRunner(t, store, "l2-primary")
	primary := so30LeaseOwner(t, store, storage.ExecutionLeaseName)
	slot1Lease, _ := storage.ExecutionLeaseNameForSlot(1)
	slot2Lease, _ := storage.ExecutionLeaseNameForSlot(2)
	_, term1, err := store.TryAcquireSchedulerLeaseTerm(slot1Lease, "l2-worker-1", time.Now().UTC(), 2*time.Minute)
	if err != nil || term1 == nil {
		t.Fatalf("acquire slot 1: %+v %v", term1, err)
	}
	_, term2, err := store.TryAcquireSchedulerLeaseTerm(slot2Lease, "l2-worker-2", time.Now().UTC(), 2*time.Minute)
	if err != nil || term2 == nil {
		t.Fatalf("acquire slot 2: %+v %v", term2, err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	pendingRun := func(id string) *storage.TestRecord {
		t.Helper()
		row := &storage.TestRecord{ID: id, RefKey: "ref-" + id, ProjectID: storage.DefaultProjectID, Name: id, Status: "PENDING", StartTime: now,
			Duration: 60, TotalVUsers: 1, Groups: []any{map[string]any{"name": "g1", "vusers": 1}}}
		if err := store.SaveTest(row); err != nil {
			t.Fatalf("SaveTest(%s): %v", id, err)
		}
		return row
	}
	grantToSlot2 := func(id string) {
		t.Helper()
		if held, _, err := store.IssueTestStartGrantIfLeaseHeld(ctx, primary.OwnerID, primary.Generation, storage.TestStartGrantInput{
			TestID: id, ProjectID: storage.DefaultProjectID, TargetSlot: 2, GrantOwnerID: term2.OwnerID, GrantGeneration: term2.Generation,
			GrantID: "grant-" + id, ReservedVUsers: 1,
		}); err != nil || !held {
			t.Fatalf("grant %s to slot 2: %v %v", id, held, err)
		}
		if loaded, err := store.GetTest(id); err != nil || loaded.PlacementState != "granted" || loaded.IntendedSlot != 2 {
			t.Fatalf("granted row %s = %+v, %v", id, loaded, err)
		}
	}
	cancelByPrimary := func(id string) {
		t.Helper()
		end := time.Now().UTC()
		if result, err := store.UpdateTestStatusIfActiveAndLeaseHeld(id, "ABORTED", &end, "cancelled", storage.ExecutionLeaseName, primary.OwnerID); err != nil || result != storage.TestStatusTransitionUpdated {
			t.Fatalf("cancel %s: %v %v", id, result, err)
		}
	}

	pending := pendingRun("l2-pending")
	if ok, err := store.SetTestIntendedSlot(ctx, pending.ID, 2, primary.OwnerID, primary.Generation); err != nil || !ok {
		t.Fatalf("SetTestIntendedSlot: %v %v", ok, err)
	}
	end := time.Now().UTC()
	pending.Status, pending.EndTime = "ABORTED", &end
	if err := store.SaveTest(pending); err != nil {
		t.Fatalf("SaveTest(cancelled pending run): %v", err)
	}
	pendingRun("l2-granted")
	grantToSlot2("l2-granted")
	cancelByPrimary("l2-granted")
	pendingRun("l2-granted-archive")
	grantToSlot2("l2-granted-archive")
	if err := store.SaveArchiveFinalizationJob(&storage.ArchiveFinalizationJob{TestID: "l2-granted-archive", ProjectID: storage.DefaultProjectID}); err != nil {
		t.Fatal(err)
	}
	cancelByPrimary("l2-granted-archive")

	ownRoot := resolveSlottedArchiveRoot(0)
	for _, tc := range []struct{ id, placement string }{
		{"l2-pending", "completed"},
		{"l2-granted", "completed"},
		{"l2-granted-archive", "in_window"},
	} {
		row, err := store.GetTest(tc.id)
		if err != nil {
			t.Fatal(err)
		}
		if row.ExecutionSlot != 0 || row.PlacementState != tc.placement || !isTerminalTestStatus(row.Status) {
			t.Fatalf("%s = slot %d %q %s; want terminal on slot 0 %q", tc.id, row.ExecutionSlot, row.PlacementState, row.Status, tc.placement)
		}
		if adopted := archiveAdoptedWorkerSlot(row); row.IntendedSlot != 0 || adopted != 0 || tr.archiveCollectionRoot(row) != ownRoot {
			t.Errorf("L-2: %s ended before its window reads as adopted: intended slot %d, adopted slot %d, collection root %q", tc.id, row.IntendedSlot, adopted, tr.archiveCollectionRoot(row))
		}
	}

	adoptedJob := so30EndedWorkerRun(t, store, "l2-adopted", 1, slot1Lease, term1.OwnerID)
	if err := store.ReleaseSchedulerLease(slot1Lease, term1.OwnerID); err != nil {
		t.Fatal(err)
	}
	if ended, err := store.TerminateExpiredSchedulerLeaseTerm(ctx, slot1Lease, term1.OwnerID, term1.Generation, 0); err != nil || !ended {
		t.Fatalf("end slot 1 term: %v %v", ended, err)
	}
	if held, adopted, err := store.AdoptWorkerArchiveRunIfLeaseHeld(adoptedJob.TestID, storage.ExecutionLeaseName, primary.OwnerID); err != nil || !held || !adopted {
		t.Fatalf("primary adoption = (%v, %v, %v)", held, adopted, err)
	}
	row, err := store.GetTest(adoptedJob.TestID)
	if err != nil {
		t.Fatal(err)
	}
	row.Status = "FAILED"
	if err := store.SaveTest(row); err != nil {
		t.Fatalf("SaveTest(adopted run): %v", err)
	}
	if loaded, err := store.GetTest(adoptedJob.TestID); err != nil || loaded.Status != "FAILED" || loaded.ExecutionSlot != 0 || loaded.IntendedSlot != 1 || archiveAdoptedWorkerSlot(loaded) != 1 {
		t.Fatalf("adopted run after a terminal write = %+v, %v; want still adopted from slot 1", loaded, err)
	}
}
