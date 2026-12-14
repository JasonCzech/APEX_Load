//go:build postgres_integration

package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/monitorprovider"
)

// SO-30 / SO-31: the primary adopts the initial archive finalization of a
// terminal row on a worker slot only once that slot's lease term has ended,
// not while it has merely expired (its owner may still renew it in place), and
// only the owning slot may annotate a job's failure.
func TestPostgresScaleOutArchiveAdoptionWaitsForEndedWorkerTermAndFailureMarkIsSlotOwned(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "so30_archive_adoption")
	s := pg.SQLiteStore
	slotAwareExec := func(query string, args ...any) {
		t.Helper()
		tx, err := s.db.Begin()
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
			t.Fatalf("set slot_aware: %v", err)
		}
		if _, err := tx.Exec(query, args...); err != nil {
			t.Fatalf("exec %q: %v", query, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit: %v", err)
		}
	}
	var err error
	now := time.Now().UTC().Truncate(time.Microsecond)
	_, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "adopt-primary", now, 2*time.Minute)
	if err != nil || term0 == nil {
		t.Fatalf("acquire primary: %+v %v", term0, err)
	}
	slot1Lease, _ := ExecutionLeaseNameForSlot(1)
	slot2Lease, _ := ExecutionLeaseNameForSlot(2)
	_, term1, err := s.TryAcquireSchedulerLeaseTerm(slot1Lease, "adopt-worker-1", now, 2*time.Minute)
	if err != nil || term1 == nil {
		t.Fatalf("acquire slot 1: %+v %v", term1, err)
	}
	_, term2, err := s.TryAcquireSchedulerLeaseTerm(slot2Lease, "adopt-worker-2", now, 2*time.Minute)
	if err != nil || term2 == nil {
		t.Fatalf("acquire slot 2: %+v %v", term2, err)
	}

	endAt := now.Add(5 * time.Second)
	newWorkerRow := func(id string) *TestRecord {
		t.Helper()
		row := &TestRecord{ID: id, ProjectID: DefaultProjectID, Name: id, Status: "COMPLETE", StartTime: now, EndTime: &endAt, Groups: []any{}}
		if err := s.SaveTest(row); err != nil {
			t.Fatalf("SaveTest(%s): %v", id, err)
		}
		if ok, err := s.SetTestExecutionSlot(t.Context(), id, 1); err != nil || !ok {
			t.Fatalf("SetTestExecutionSlot(%s): %v %v", id, ok, err)
		}
		slotAwareExec(`UPDATE tests SET placement_state = 'in_window', execution_generation = ? WHERE id = ?`, int64(term1.Generation), id)
		loaded, err := s.GetTest(id)
		if err != nil || loaded.PlacementState != "in_window" || loaded.ExecutionSlot != 1 {
			t.Fatalf("worker row %s = %+v, %v", id, loaded, err)
		}
		return loaded
	}
	newJob := func(row *TestRecord) *ArchiveFinalizationJob {
		return &ArchiveFinalizationJob{TestID: row.ID, ProjectID: DefaultProjectID, ArchiveRecord: RunArchiveRecord{
			TestID: row.ID, ArchivePath: "/tmp/adopt-" + row.ID, ManifestPath: "/tmp/adopt-" + row.ID + "/manifest.json",
			ManifestSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			CreatedAt:      row.StartTime, CompletedAt: *row.EndTime,
		}}
	}
	attempts := func(id string) int {
		t.Helper()
		job, err := s.GetArchiveFinalizationJob(id)
		if err != nil {
			t.Fatalf("GetArchiveFinalizationJob(%s): %v", id, err)
		}
		return job.Attempts
	}

	owned := newWorkerRow("adopt-owned")
	job := newJob(owned)
	if held, created, err := s.SaveArchiveFinalizationJobIfOrphanIfLeaseHeld(job, slot1Lease, term1.OwnerID); err != nil || !held || !created {
		t.Fatalf("worker intent = (%v, %v, %v), want created", held, created, err)
	}
	// SO-31: neither another worker slot nor the primary (while slot 1 is live)
	// may annotate slot 1's job.
	if held, err := s.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(owned.ID, job.IntentToken, errors.New("other slot"), now, slot2Lease, term2.OwnerID); err != nil || !held {
		t.Fatalf("slot 2 mark = (%v, %v)", held, err)
	}
	if held, err := s.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(owned.ID, job.IntentToken, errors.New("primary"), now, ExecutionLeaseName, term0.OwnerID); err != nil || !held {
		t.Fatalf("primary mark = (%v, %v)", held, err)
	}
	if got := attempts(owned.ID); got != 0 {
		t.Fatalf("attempts after non-owner marks = %d, want 0", got)
	}
	if held, err := s.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(owned.ID, job.IntentToken, errors.New("owner"), now, slot1Lease, term1.OwnerID); err != nil || !held {
		t.Fatalf("owner mark = (%v, %v)", held, err)
	}
	if got := attempts(owned.ID); got != 1 {
		t.Fatalf("attempts after owner mark = %d, want 1", got)
	}

	orphan := newWorkerRow("adopt-orphan")
	// The worker's term merely expires: its owner may still renew it in place.
	slotAwareExec(`UPDATE scheduler_leases SET expires_at = ? WHERE name = ?`, time.Now().UTC().Add(-time.Minute), slot1Lease)
	identity := &ArchiveFinalizationRunIdentity{
		ProjectID: DefaultProjectID, ExecutionGeneration: owned.ExecutionGeneration, Status: "COMPLETE",
		StartTime: owned.StartTime, EndTime: *owned.EndTime, LeaseName: ExecutionLeaseName, LeaseOwner: term0.OwnerID,
	}
	if identity.RunIncarnation, err = TestRunIncarnation(owned.InitialProvenance); err != nil {
		t.Fatalf("TestRunIncarnation: %v", err)
	}
	completeAsPrimary := func() bool {
		t.Helper()
		current, err := s.GetArchiveFinalizationJob(owned.ID)
		if err != nil {
			t.Fatalf("GetArchiveFinalizationJob: %v", err)
		}
		completed, err := s.completeArchiveFinalization(owned.ID, current.IntentToken, "", &current.ArchiveRecord, identity, nil)
		if err != nil {
			t.Fatalf("completeArchiveFinalization: %v", err)
		}
		return completed
	}
	if completeAsPrimary() {
		t.Fatal("SO-30: primary completed a worker job while the worker term had only expired")
	}
	if held, created, err := s.SaveArchiveFinalizationJobIfOrphanIfLeaseHeld(newJob(orphan), ExecutionLeaseName, term0.OwnerID); err != nil || held || created {
		t.Fatalf("SO-30: primary intent on merely expired worker term = (%v, %v, %v), want refused", held, created, err)
	}
	if _, err := s.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(owned.ID, job.IntentToken, errors.New("primary early"), now, ExecutionLeaseName, term0.OwnerID); err != nil {
		t.Fatalf("primary early mark: %v", err)
	}
	if got := attempts(owned.ID); got != 1 {
		t.Fatalf("attempts after early primary mark = %d, want 1", got)
	}

	// A direct monitor job of the run, still reconciling: slot 0 does not
	// poll it while the run is a worker's and in its window.
	monitorJob := &RunMonitorJob{ID: "adopt-monitor", ProjectID: DefaultProjectID, RunID: owned.ID, ScenarioID: "sc-1", State: "reconciling",
		ExpiresAt: now.Add(time.Hour), StartedAt: now, Source: MonitorSource{ID: "adopt-src", Pack: monitorprovider.PackPrometheusQuery}}
	monitorRaw, _ := json.Marshal(monitorJob)
	monitorValues, err := runMonitorJobPayloadValues(string(monitorRaw))
	if err != nil {
		t.Fatalf("runMonitorJobPayloadValues: %v", err)
	}
	if _, err := s.db.Exec(`INSERT INTO run_monitor_jobs (id, project_id, test_id, collector_id, state, next_sequence, expires_at, source_id, management_config_key, `+runMonitorJobPayloadColumns+`) VALUES (?, ?, ?, '', 'reconciling', 0, ?, ?, NULL, ?, ?, ?, ?)`,
		joinArgs([]any{monitorJob.ID, DefaultProjectID, owned.ID, monitorJob.ExpiresAt, monitorJob.Source.ID}, monitorValues)...); err != nil {
		t.Fatalf("insert run_monitor_jobs: %v", err)
	}
	primaryPolls := func() bool {
		t.Helper()
		jobs, err := s.PollDirectRunMonitorJobsForSlot(time.Now().UTC(), 0)
		if err != nil {
			t.Fatalf("PollDirectRunMonitorJobsForSlot: %v", err)
		}
		for _, polled := range jobs {
			if polled.ID == monitorJob.ID {
				return true
			}
		}
		return false
	}
	if primaryPolls() {
		t.Fatal("slot 0 polled the monitor job of a worker run in its window")
	}
	if held, adopted, err := s.AdoptWorkerArchiveRunIfLeaseHeld(owned.ID, ExecutionLeaseName, term0.OwnerID); err != nil || !held || adopted {
		t.Fatalf("L3: adoption on a merely expired worker term = (%v, %v, %v), want refused", held, adopted, err)
	}

	if ended, err := s.TerminateExpiredSchedulerLeaseTerm(t.Context(), slot1Lease, term1.OwnerID, term1.Generation, 0); err != nil || !ended {
		t.Fatalf("TerminateExpiredSchedulerLeaseTerm = (%v, %v)", ended, err)
	}
	// Round 3, L2: a failure annotation never adopts, even once the term has
	// ended: it can follow an attempt that failed before the primary's gate,
	// and an ended term alone does not prove the fence headroom.
	if held, err := s.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(owned.ID, job.IntentToken, errors.New("primary unadopted"), now, ExecutionLeaseName, term0.OwnerID); err != nil || !held {
		t.Fatalf("primary mark on an ended term = (%v, %v)", held, err)
	}
	if got := attempts(owned.ID); got != 1 {
		t.Fatalf("L2: attempts after the primary's mark on an unadopted job = %d, want 1", got)
	}
	if loaded, err := s.GetTest(owned.ID); err != nil || loaded.ExecutionSlot != 1 {
		t.Fatalf("L2: row after the primary's mark = %+v, %v; want still on slot 1", loaded, err)
	}
	// Round 3, L3: the gate's adoption moves the run onto slot 0 (only under
	// the primary's lease), and slot 0 then polls its monitor job.
	if held, adopted, err := s.AdoptWorkerArchiveRunIfLeaseHeld(owned.ID, slot2Lease, term2.OwnerID); err != nil || held || adopted {
		t.Fatalf("L3: adoption under a worker lease = (%v, %v, %v), want refused", held, adopted, err)
	}
	if held, adopted, err := s.AdoptWorkerArchiveRunIfLeaseHeld(owned.ID, ExecutionLeaseName, term0.OwnerID); err != nil || !held || !adopted {
		t.Fatalf("L3: primary adoption = (%v, %v, %v), want adopted", held, adopted, err)
	}
	if loaded, err := s.GetTest(owned.ID); err != nil || loaded.ExecutionSlot != 0 || loaded.IntendedSlot != 1 || loaded.PlacementState != "in_window" {
		t.Fatalf("H1: adopted worker row = %+v, %v; want moved to slot 0 in its window with slot 1 kept as intended", loaded, err)
	}
	if !primaryPolls() {
		t.Fatal("L3: slot 0 does not poll the monitor job of the run it adopted")
	}
	if held, err := s.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(owned.ID, job.IntentToken, errors.New("primary adopted"), now, ExecutionLeaseName, term0.OwnerID); err != nil || !held {
		t.Fatalf("adopted primary mark = (%v, %v)", held, err)
	}
	if got := attempts(owned.ID); got != 2 {
		t.Fatalf("attempts after adopted primary mark = %d, want 2", got)
	}
	if !completeAsPrimary() {
		t.Fatal("SO-30: primary could not complete a worker job after the worker term ended")
	}
	if _, err := s.GetRunArchive(owned.ID); err != nil {
		t.Fatalf("catalog after adoption: %v", err)
	}
	if held, created, err := s.SaveArchiveFinalizationJobIfOrphanIfLeaseHeld(newJob(orphan), ExecutionLeaseName, term0.OwnerID); err != nil || !held || !created {
		t.Fatalf("SO-30: primary intent after worker term ended = (%v, %v, %v), want created", held, created, err)
	}
}

// SO-30 / SO-31: every archive write the primary may make on a worker row
// (collection attempts, cache, exhaustion, job deletion) waits for the worker
// term to have ended, not merely expired; the job's record and prepared
// manifest are fenced by lease and slot ownership. Once a new holder takes the
// slot, the rows the primary never touched are the holder's and the primary is
// refused on them. H1: the rows the primary adopted (its first fenced write
// moved them to slot 0) stay the primary's: the new holder is refused on them,
// they no longer count toward the worker slot's emptiness, and they hold slot
// 0's idle release. Evidence receipt resets are fenced the same way.
func TestPostgresScaleOutArchiveWritesFollowWorkerTermOwnership(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "so30_archive_writes")
	s := pg.SQLiteStore
	slotAwareExec := func(query string, args ...any) {
		t.Helper()
		tx, err := s.db.Begin()
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
			t.Fatalf("set slot_aware: %v", err)
		}
		if _, err := tx.Exec(query, args...); err != nil {
			t.Fatalf("exec %q: %v", query, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit: %v", err)
		}
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	_, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "writes-primary", now, 2*time.Minute)
	if err != nil || term0 == nil {
		t.Fatalf("acquire primary: %+v %v", term0, err)
	}
	slot1Lease, _ := ExecutionLeaseNameForSlot(1)
	_, termA, err := s.TryAcquireSchedulerLeaseTerm(slot1Lease, "writes-worker-a", now, 2*time.Minute)
	if err != nil || termA == nil {
		t.Fatalf("acquire slot 1: %+v %v", termA, err)
	}
	endAt := now.Add(5 * time.Second)
	identityHex := strings.Repeat("ab", 32)
	// newWorkerRun starts a run on slot 1, records its collection intent as
	// the worker, then ends it with the archive window still open.
	newWorkerRun := func(id string, withIntent bool) (*TestRecord, *RunArchiveCollectionIntent) {
		t.Helper()
		row := &TestRecord{ID: id, ProjectID: DefaultProjectID, Name: id, Status: "RUNNING", StartTime: now, Groups: []any{}}
		if err := s.SaveTest(row); err != nil {
			t.Fatalf("SaveTest(%s): %v", id, err)
		}
		if ok, err := s.SetTestExecutionSlot(t.Context(), id, 1); err != nil || !ok {
			t.Fatalf("SetTestExecutionSlot(%s): %v %v", id, ok, err)
		}
		var intent *RunArchiveCollectionIntent
		if withIntent {
			var saved bool
			intent, saved, err = s.PrepareRunArchiveCollection(id, DefaultProjectID, now, map[string]string{"gen-a:9091": identityHex}, slot1Lease, termA.OwnerID)
			if err != nil || !saved {
				t.Fatalf("PrepareRunArchiveCollection(%s): %v %v", id, saved, err)
			}
		}
		slotAwareExec(`UPDATE tests SET status = 'COMPLETE', end_time = ?, placement_state = 'in_window', execution_generation = ? WHERE id = ?`, endAt, int64(termA.Generation), id)
		loaded, err := s.GetTest(id)
		if err != nil || loaded.PlacementState != "in_window" || loaded.ExecutionSlot != 1 {
			t.Fatalf("worker row %s = %+v, %v", id, loaded, err)
		}
		return loaded, intent
	}
	attempts := func(id string) int {
		t.Helper()
		job, err := s.GetArchiveFinalizationJob(id)
		if err != nil {
			t.Fatalf("GetArchiveFinalizationJob(%s): %v", id, err)
		}
		return job.Attempts
	}

	jobRow, _ := newWorkerRun("writes-job", false)
	job := &ArchiveFinalizationJob{TestID: jobRow.ID, ProjectID: DefaultProjectID, ArchiveRecord: RunArchiveRecord{
		TestID: jobRow.ID, ArchivePath: "/tmp/writes-job", ManifestPath: "/tmp/writes-job/manifest.json",
		CreatedAt: now, CompletedAt: endAt,
	}}
	if held, created, err := s.SaveArchiveFinalizationJobIfOrphanIfLeaseHeld(job, slot1Lease, termA.OwnerID); err != nil || !held || !created {
		t.Fatalf("worker intent = (%v, %v, %v), want created", held, created, err)
	}
	collected, collectedIntent := newWorkerRun("writes-collect", true)
	reclaimed, reclaimedIntent := newWorkerRun("writes-reclaimed", true)
	adoptedJobRow, _ := newWorkerRun("writes-adopted-job", false)
	adoptedJob := &ArchiveFinalizationJob{TestID: adoptedJobRow.ID, ProjectID: DefaultProjectID, ArchiveRecord: RunArchiveRecord{
		TestID: adoptedJobRow.ID, ArchivePath: "/tmp/writes-adopted-job", ManifestPath: "/tmp/writes-adopted-job/manifest.json",
		ManifestSHA256: strings.Repeat("ef", 32), CreatedAt: now, CompletedAt: endAt,
	}}
	if held, created, err := s.SaveArchiveFinalizationJobIfOrphanIfLeaseHeld(adoptedJob, slot1Lease, termA.OwnerID); err != nil || !held || !created {
		t.Fatalf("worker intent (adopted) = (%v, %v, %v), want created", held, created, err)
	}
	adoptedRun, adoptedIntent := newWorkerRun("writes-adopted-intent", true)
	receipt := RunEvidenceReceipt{TestID: adoptedRun.ID, ExecutionGeneration: termA.Generation, SourceIdentity: identityHex, Target: "gen-a:9091",
		SourceGeneration: "1", Kind: EvidenceKindHARNative, Name: "a.har", SHA256: strings.Repeat("cd", 32), Bytes: 1}
	if state, err := s.AcceptRunEvidenceReceipt(receipt); err != nil || state != EvidenceReceiptAccepted {
		t.Fatalf("worker evidence receipt = %q, %v", state, err)
	}
	isOnPrimary := func(id string) bool {
		t.Helper()
		loaded, err := s.GetTest(id)
		if err != nil {
			t.Fatalf("GetTest(%s): %v", id, err)
		}
		return loaded.ExecutionSlot == 0 && loaded.IntendedSlot == 1
	}

	// The worker term merely expires: it may still be renewed in place, so the
	// primary may not touch its rows yet (gap d and the collection writes).
	slotAwareExec(`UPDATE scheduler_leases SET expires_at = ? WHERE name = ?`, time.Now().UTC().Add(-time.Minute), slot1Lease)
	if held, deleted, err := s.DeleteArchiveFinalizationJobIfLeaseHeld(job.TestID, job.IntentToken, ExecutionLeaseName, term0.OwnerID); err != nil || deleted {
		t.Errorf("gap d: primary deleted a worker job while the term had only expired: (%v, %v, %v)", held, deleted, err)
	}
	if claimed, err := s.ClaimRunArchiveCollectionAttempt(collected.ID, collectedIntent.IntentToken, 0, ExecutionLeaseName, term0.OwnerID); err != nil || claimed {
		t.Errorf("M1: primary claimed a collection attempt on an expired-only term: (%v, %v)", claimed, err)
	}
	if _, ok, err := s.ConfigureRunArchiveCollectionCache(collected.ID, collectedIntent.IntentToken, 1<<20, ExecutionLeaseName, term0.OwnerID); err != nil || ok {
		t.Errorf("M1: primary configured a collection cache on an expired-only term: (%v, %v)", ok, err)
	}

	// Once the term has ended, the primary adopts the collection: it claims
	// attempts, writes the cache and, with nothing reachable, exhausts the
	// intent, which closes the archive window.
	if ended, err := s.TerminateExpiredSchedulerLeaseTerm(t.Context(), slot1Lease, termA.OwnerID, termA.Generation, 0); err != nil || !ended {
		t.Fatalf("TerminateExpiredSchedulerLeaseTerm = (%v, %v)", ended, err)
	}
	if claimed, err := s.ClaimRunArchiveCollectionAttempt(collected.ID, collectedIntent.IntentToken, 0, ExecutionLeaseName, term0.OwnerID); err != nil || !claimed {
		t.Errorf("M1: primary claim after the term ended = (%v, %v), want claimed", claimed, err)
	}
	if _, ok, err := s.ConfigureRunArchiveCollectionCache(collected.ID, collectedIntent.IntentToken, 1<<20, ExecutionLeaseName, term0.OwnerID); err != nil || !ok {
		t.Errorf("M1: primary cache after the term ended = (%v, %v), want configured", ok, err)
	}
	if exhausted, err := s.ExhaustRunArchiveCollection(collected.ID, collectedIntent.IntentToken, 1, ExecutionLeaseName, term0.OwnerID); err != nil || !exhausted {
		t.Errorf("M1: primary exhaustion after the term ended = (%v, %v), want exhausted", exhausted, err)
	}
	if loaded, err := s.GetTest(collected.ID); err != nil || loaded.PlacementState != "completed" {
		t.Errorf("M1: exhausted worker row = %+v, %v; want its window closed", loaded, err)
	}
	if !isOnPrimary(collected.ID) {
		t.Errorf("H1: a collection the primary adopted is not on slot 0")
	}
	// H1: the primary's first fenced write on a job or a collection adopts
	// the row onto slot 0 (its own write still applies). A failure mark is
	// not such a write (round 3, L2): it never adopts, and its job stays the
	// worker's until the primary's gate adopts the run.
	if held, err := s.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(adoptedJobRow.ID, adoptedJob.IntentToken, errors.New("primary unadopted"), now, ExecutionLeaseName, term0.OwnerID); err != nil || !held {
		t.Fatalf("primary mark on an ended term = (%v, %v)", held, err)
	}
	if isOnPrimary(adoptedJobRow.ID) || attempts(adoptedJobRow.ID) != 0 {
		t.Fatalf("L2: the primary's failure mark adopted a worker job (attempts %d)", attempts(adoptedJobRow.ID))
	}
	if held, adopted, err := s.AdoptWorkerArchiveRunIfLeaseHeld(adoptedJobRow.ID, ExecutionLeaseName, term0.OwnerID); err != nil || !held || !adopted {
		t.Fatalf("primary gate adoption on an ended term = (%v, %v, %v)", held, adopted, err)
	}
	if held, err := s.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(adoptedJobRow.ID, adoptedJob.IntentToken, errors.New("primary adopted"), now, ExecutionLeaseName, term0.OwnerID); err != nil || !held {
		t.Fatalf("primary mark on an adopted job = (%v, %v)", held, err)
	}
	if claimed, err := s.ClaimRunArchiveCollectionAttempt(adoptedRun.ID, adoptedIntent.IntentToken, 0, ExecutionLeaseName, term0.OwnerID); err != nil || !claimed {
		t.Fatalf("primary claim on an ended term = (%v, %v)", claimed, err)
	}
	if !isOnPrimary(adoptedJobRow.ID) || !isOnPrimary(adoptedRun.ID) {
		t.Fatal("H1: the primary's first write on a worker row's archive work did not move it to slot 0")
	}
	if got := attempts(adoptedJobRow.ID); got != 1 {
		t.Fatalf("attempts after the primary's mark on its adopted job = %d, want 1", got)
	}

	// L5b: a new holder takes slot 1 after the termination. The primary is
	// refused again: completion, failure marks, record and manifest writes
	// (gap b), deletion and collection writes all belong to the new holder.
	_, termB, err := s.TryAcquireSchedulerLeaseTerm(slot1Lease, "writes-worker-b", time.Now().UTC(), 2*time.Minute)
	if err != nil || termB == nil {
		t.Fatalf("acquire slot 1 by a new holder: %+v %v", termB, err)
	}
	identity := &ArchiveFinalizationRunIdentity{
		ProjectID: DefaultProjectID, ExecutionGeneration: jobRow.ExecutionGeneration, Status: "COMPLETE",
		StartTime: jobRow.StartTime, EndTime: *jobRow.EndTime, LeaseName: ExecutionLeaseName, LeaseOwner: term0.OwnerID,
	}
	if identity.RunIncarnation, err = TestRunIncarnation(jobRow.InitialProvenance); err != nil {
		t.Fatalf("TestRunIncarnation: %v", err)
	}
	current, err := s.GetArchiveFinalizationJob(job.TestID)
	if err != nil {
		t.Fatalf("GetArchiveFinalizationJob: %v", err)
	}
	if completed, err := s.completeArchiveFinalization(job.TestID, current.IntentToken, "", &current.ArchiveRecord, identity, nil); err != nil || completed {
		t.Fatalf("L5b: primary completion under a new holder = (%v, %v), want refused", completed, err)
	}
	if _, err := s.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(job.TestID, job.IntentToken, errors.New("primary"), now, ExecutionLeaseName, term0.OwnerID); err != nil {
		t.Fatalf("primary mark: %v", err)
	}
	if got := attempts(job.TestID); got != 0 {
		t.Fatalf("L5b: attempts after the primary's mark under a new holder = %d, want 0", got)
	}
	moved := job.ArchiveRecord
	moved.ArchivePath = "/tmp/writes-job-v2"
	if held, updated, err := s.UpdateArchiveFinalizationRecordIfTokenAndLeaseHeld(job.TestID, job.IntentToken, &moved, ExecutionLeaseName, term0.OwnerID); err != nil || held || updated {
		t.Fatalf("gap b: primary record update under a new holder = (%v, %v, %v), want refused", held, updated, err)
	}
	manifest := `{"test_id":"` + job.TestID + `"}`
	sum := sha256.Sum256([]byte(manifest))
	prepared := job.ArchiveRecord
	prepared.ManifestSHA256 = hex.EncodeToString(sum[:])
	if held, updated, err := s.PrepareArchiveFinalizationManifestIfTokenAndLeaseHeld(job.TestID, job.IntentToken, &prepared, manifest, ExecutionLeaseName, term0.OwnerID); err != nil || held || updated {
		t.Fatalf("gap b: primary manifest preparation under a new holder = (%v, %v, %v), want refused", held, updated, err)
	}
	if held, deleted, err := s.DeleteArchiveFinalizationJobIfLeaseHeld(job.TestID, job.IntentToken, ExecutionLeaseName, term0.OwnerID); err != nil || deleted {
		t.Fatalf("L5b: primary deletion under a new holder = (%v, %v, %v), want refused", held, deleted, err)
	}
	if claimed, err := s.ClaimRunArchiveCollectionAttempt(reclaimed.ID, reclaimedIntent.IntentToken, 0, ExecutionLeaseName, term0.OwnerID); err != nil || claimed {
		t.Fatalf("L5b: primary collection claim under a new holder = (%v, %v), want refused", claimed, err)
	}
	if current, err := s.GetArchiveFinalizationJob(job.TestID); err != nil || current.ArchiveRecord.ArchivePath != job.ArchiveRecord.ArchivePath || current.PreparedManifestJSON != "" {
		t.Fatalf("job after the primary's refused writes = %+v, %v; want unchanged", current, err)
	}

	// H1: what the primary adopted stays the primary's. The new holder is
	// refused on it, and it does not count toward slot 1's emptiness.
	if _, err := s.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(adoptedJobRow.ID, adoptedJob.IntentToken, errors.New("new holder"), now, slot1Lease, termB.OwnerID); err != nil {
		t.Fatalf("new holder mark on adopted job: %v", err)
	}
	if got := attempts(adoptedJobRow.ID); got != 1 {
		t.Errorf("H1: attempts after the new holder's mark on an adopted job = %d, want 1", got)
	}
	adoptedMoved := adoptedJob.ArchiveRecord
	adoptedMoved.ArchivePath = "/tmp/writes-adopted-job-v2"
	if held, updated, err := s.UpdateArchiveFinalizationRecordIfTokenAndLeaseHeld(adoptedJobRow.ID, adoptedJob.IntentToken, &adoptedMoved, slot1Lease, termB.OwnerID); err != nil || held || updated {
		t.Errorf("H1: new holder record update on an adopted job = (%v, %v, %v), want refused", held, updated, err)
	}
	if claimed, err := s.ClaimRunArchiveCollectionAttempt(adoptedRun.ID, adoptedIntent.IntentToken, 1, slot1Lease, termB.OwnerID); err != nil || claimed {
		t.Errorf("H1: new holder claim on an adopted collection = (%v, %v), want refused", claimed, err)
	}
	if _, ok, err := s.ConfigureRunArchiveCollectionCache(adoptedRun.ID, adoptedIntent.IntentToken, 1<<20, slot1Lease, termB.OwnerID); err != nil || ok {
		t.Errorf("H1: new holder cache on an adopted collection = (%v, %v), want refused", ok, err)
	}
	if held, reset, err := s.ResetAcceptedRunEvidenceReceiptsIfLeaseHeld(adoptedRun.ID, 0, slot1Lease, termB.OwnerID); err != nil || held || reset != 0 {
		t.Errorf("receipt reset by a slot that does not own the run = (%v, %d, %v), want refused", held, reset, err)
	}
	if receipts, err := s.ListRunEvidenceReceipts(adoptedRun.ID); err != nil || len(receipts) != 1 {
		t.Errorf("receipts after a refused reset = %+v, %v; want kept", receipts, err)
	}
	if emptiness, err := s.CheckWorkerSlotEmptinessContext(t.Context(), 1); err != nil || emptiness.PendingArchives != 2 {
		t.Errorf("H1: slot 1 pending archives = %+v, %v; want only the 2 rows the primary never adopted", emptiness, err)
	}
	// Slot 0 keeps its term while adopted work is pending.
	if released, err := s.ReleaseSchedulerLeaseTermIfTestsIdle(t.Context(), ExecutionLeaseName, term0.OwnerID, term0.Generation); err != nil || released {
		t.Fatalf("H1: slot 0 idle release with adopted archive work pending = (%v, %v), want refused", released, err)
	}
	// The primary finishes the adopted work.
	if held, updated, err := s.UpdateArchiveFinalizationRecordIfTokenAndLeaseHeld(adoptedJobRow.ID, adoptedJob.IntentToken, &adoptedMoved, ExecutionLeaseName, term0.OwnerID); err != nil || !held || !updated {
		t.Fatalf("H1: primary record update on its adopted job = (%v, %v, %v), want updated", held, updated, err)
	}
	adoptedIdentity := &ArchiveFinalizationRunIdentity{
		ProjectID: DefaultProjectID, ExecutionGeneration: adoptedJobRow.ExecutionGeneration, Status: "COMPLETE",
		StartTime: adoptedJobRow.StartTime, EndTime: *adoptedJobRow.EndTime, LeaseName: ExecutionLeaseName, LeaseOwner: term0.OwnerID,
	}
	if adoptedIdentity.RunIncarnation, err = TestRunIncarnation(adoptedJobRow.InitialProvenance); err != nil {
		t.Fatalf("TestRunIncarnation: %v", err)
	}
	if completed, err := s.completeArchiveFinalization(adoptedJobRow.ID, adoptedJob.IntentToken, "", &adoptedMoved, adoptedIdentity, nil); err != nil || !completed {
		t.Fatalf("H1: primary completion of its adopted job under a new holder = (%v, %v), want completed", completed, err)
	}
	if held, reset, err := s.ResetAcceptedRunEvidenceReceiptsIfLeaseHeld(adoptedRun.ID, 0, ExecutionLeaseName, term0.OwnerID); err != nil || !held || reset != 1 {
		t.Errorf("primary receipt reset on its adopted run = (%v, %d, %v), want 1 reset", held, reset, err)
	}
	if _, ok, err := s.ConfigureRunArchiveCollectionCache(adoptedRun.ID, adoptedIntent.IntentToken, 1<<20, ExecutionLeaseName, term0.OwnerID); err != nil || !ok {
		t.Errorf("H1: primary cache on its adopted collection = (%v, %v), want configured", ok, err)
	}
	if exhausted, err := s.ExhaustRunArchiveCollection(adoptedRun.ID, adoptedIntent.IntentToken, 1, ExecutionLeaseName, term0.OwnerID); err != nil || !exhausted {
		t.Errorf("H1: primary exhaustion of its adopted collection = (%v, %v), want exhausted", exhausted, err)
	}

	// The new holder owns all of it.
	if _, err := s.MarkArchiveFinalizationJobFailedIfTokenAndLeaseHeld(job.TestID, job.IntentToken, errors.New("new holder"), now, slot1Lease, termB.OwnerID); err != nil {
		t.Fatalf("new holder mark: %v", err)
	}
	if got := attempts(job.TestID); got != 1 {
		t.Fatalf("attempts after the new holder's mark = %d, want 1", got)
	}
	if held, updated, err := s.UpdateArchiveFinalizationRecordIfTokenAndLeaseHeld(job.TestID, job.IntentToken, &moved, slot1Lease, termB.OwnerID); err != nil || !held || !updated {
		t.Fatalf("new holder record update = (%v, %v, %v), want updated", held, updated, err)
	}
	if claimed, err := s.ClaimRunArchiveCollectionAttempt(reclaimed.ID, reclaimedIntent.IntentToken, 0, slot1Lease, termB.OwnerID); err != nil || !claimed {
		t.Fatalf("new holder collection claim = (%v, %v), want claimed", claimed, err)
	}
}

// L1: a pool rebind that ends an expired worker term keeps that holder's own
// expiry, so a reader can wait a fence headroom past the real loss of the
// fence before adopting the slot's archive work.
func TestPostgresRebindEndingExpiredWorkerTermKeepsItsExpiry(t *testing.T) {
	pg, _ := newPostgresTestStore(t, "so30_rebind_expiry")
	s := pg.SQLiteStore
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	_, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "rebind-primary", now, 2*time.Minute)
	if err != nil || term0 == nil {
		t.Fatalf("acquire primary: %+v %v", term0, err)
	}
	target := &ExecutionTarget{ID: "rebind-expiry-target", Name: "Rebind expiry", Kind: ExecutionTargetStatic, Region: "local",
		Static: &StaticExecutionTargetSpec{Targets: []string{"gen-rebind:9090"}}, CreatedAt: now, UpdatedAt: now}
	if err := s.CreateExecutionTarget(target); err != nil {
		t.Fatalf("CreateExecutionTarget: %v", err)
	}
	pool := &FleetPool{ID: "rebind-expiry-pool", Name: "Rebind expiry", CloudProvider: "static", ExecutionTargetID: target.ID, CreatedAt: now, UpdatedAt: now}
	if err := s.CreateFleetPoolWithMembers(pool, nil); err != nil {
		t.Fatalf("CreateFleetPoolWithMembers: %v", err)
	}
	if held, err := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, pool.ID, 1, func(string) (bool, error) { return false, nil }, term0.OwnerID, term0.Generation); err != nil || !held {
		t.Fatalf("rebind 0->1: %v %v", held, err)
	}
	slot1Lease, _ := ExecutionLeaseNameForSlot(1)
	_, term1, err := s.TryAcquireSchedulerLeaseTerm(slot1Lease, "rebind-worker", time.Now().UTC(), 2*time.Minute)
	if err != nil || term1 == nil {
		t.Fatalf("acquire slot 1: %+v %v", term1, err)
	}
	lostAt := time.Now().UTC().Add(-10 * time.Second).Truncate(time.Microsecond)
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := tx.Exec(`SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
		_ = tx.Rollback()
		t.Fatalf("set slot_aware: %v", err)
	}
	if _, err := tx.Exec(`UPDATE scheduler_leases SET expires_at = ? WHERE name = ?`, lostAt, slot1Lease); err != nil {
		_ = tx.Rollback()
		t.Fatalf("expire slot 1: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if held, err := s.RebindIdleFleetPoolSlotIfLeaseHeld(ctx, pool.ID, 0, nil, term0.OwnerID, term0.Generation); err != nil || !held {
		t.Fatalf("rebind 1->0: %v %v", held, err)
	}
	lease, err := s.GetSchedulerLease(slot1Lease)
	if err != nil {
		t.Fatalf("GetSchedulerLease: %v", err)
	}
	if lease.OwnerID != "" || lease.Generation <= term1.Generation {
		t.Fatalf("slot 1 lease after rebind = %+v; want the expired term ended", lease)
	}
	if !lease.ExpiresAt.UTC().Equal(lostAt) {
		t.Fatalf("L1: slot 1 expiry after rebind = %s, want the ended holder's own expiry %s", lease.ExpiresAt.UTC(), lostAt)
	}
}
