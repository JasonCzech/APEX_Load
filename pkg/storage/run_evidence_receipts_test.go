package storage

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func evidenceReceiptFixture(test, source, generation string, executionGeneration uint64) RunEvidenceReceipt {
	return RunEvidenceReceipt{TestID: test, ExecutionGeneration: executionGeneration, SourceIdentity: source, Target: "gen-1:9090", SourceGeneration: generation, Sequence: 1, Kind: EvidenceKindHARNative, Name: "browser_har_" + generation + ".har", SHA256: strings.Repeat("a", 64), Bytes: 42}
}

func testRunEvidenceReceipts(t *testing.T, s *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC()
	for _, id := range []string{"evidence-run", "archived-run"} {
		if err := s.SaveTest(&TestRecord{ID: id, Name: id, Status: "COMPLETE", StartTime: now, EndTime: &now}); err != nil {
			t.Fatal(err)
		}
	}
	accept := func(r RunEvidenceReceipt, want string) {
		t.Helper()
		state, err := s.AcceptRunEvidenceReceipt(r)
		if err != nil || state != want {
			t.Fatalf("accept %s/%s: state %q err %v, want %q", r.SourceIdentity, r.SourceGeneration, state, err, want)
		}
	}
	first := evidenceReceiptFixture("evidence-run", "source-a", "g1", 2)
	accept(first, EvidenceReceiptAccepted)
	// A repeated upload of the same artifact is idempotent.
	accept(first, EvidenceReceiptAccepted)
	changed := first
	changed.SHA256 = strings.Repeat("b", 64)
	if _, err := s.AcceptRunEvidenceReceipt(changed); !errors.Is(err, ErrEvidenceReceiptConflict) {
		t.Fatalf("changed content for one artifact: %v", err)
	}
	// An older execution generation is fenced.
	stale := evidenceReceiptFixture("evidence-run", "source-b", "g2", 1)
	accept(stale, EvidenceReceiptTombstoned)
	second := evidenceReceiptFixture("evidence-run", "source-b", "g3", 2)
	accept(second, EvidenceReceiptAccepted)
	if n, err := s.PublishRunEvidenceReceipts("evidence-run"); err != nil || n != 2 {
		t.Fatalf("published %d: %v", n, err)
	}
	// A published receipt is final.
	accept(first, EvidenceReceiptPublished)
	// The stale generation's upload was refused without a row.
	receipts, err := s.ListRunEvidenceReceipts("evidence-run")
	if err != nil || len(receipts) != 2 {
		t.Fatalf("receipts %+v %v", receipts, err)
	}
	states := map[string]string{}
	for _, r := range receipts {
		states[r.SourceGeneration] = r.State
		if r.Kind != EvidenceKindHARNative || r.Bytes != 42 || r.ExecutionGeneration == 0 {
			t.Fatalf("receipt lost its fields: %+v", r)
		}
	}
	if _, recorded := states["g2"]; recorded || states["g1"] != EvidenceReceiptPublished || states["g3"] != EvidenceReceiptPublished {
		t.Fatalf("states %v", states)
	}
	// After the archive is published an upload is tombstoned, and deleting
	// the archive tombstones what it held.
	if err := s.SaveRunArchive(&RunArchiveRecord{TestID: "archived-run", ArchiveBackend: "filesystem", ArchivePath: "/tmp/x", ManifestPath: "/tmp/x/manifest.json", CreatedAt: now, CompletedAt: now}); err != nil {
		t.Fatal(err)
	}
	accept(evidenceReceiptFixture("archived-run", "source-a", "late", 1), EvidenceReceiptTombstoned)
	if err := s.SaveRunArchive(&RunArchiveRecord{TestID: "evidence-run", ArchiveBackend: "filesystem", ArchivePath: "/tmp/y", ManifestPath: "/tmp/y/manifest.json", CreatedAt: now, CompletedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRunArchive("evidence-run"); err != nil {
		t.Fatal(err)
	}
	receipts, _ = s.ListRunEvidenceReceipts("evidence-run")
	for _, r := range receipts {
		if r.State != EvidenceReceiptTombstoned {
			t.Fatalf("deleted archive kept a live receipt: %+v", r)
		}
	}
	// Retention's guarded archive delete tombstones receipts too.
	if err := s.SaveTest(&TestRecord{ID: "retained-run", Name: "retained", Status: "COMPLETE", StartTime: now, EndTime: &now}); err != nil {
		t.Fatal(err)
	}
	accept(evidenceReceiptFixture("retained-run", "source-a", "g7", 1), EvidenceReceiptAccepted)
	retained := &RunArchiveRecord{TestID: "retained-run", ArchiveBackend: "filesystem", ArchivePath: "/tmp/z", ManifestPath: "/tmp/z/manifest.json", CreatedAt: now, CompletedAt: now}
	if err := s.SaveRunArchive(retained); err != nil {
		t.Fatal(err)
	}
	stored, err := s.GetRunArchive("retained-run")
	if err != nil {
		t.Fatal(err)
	}
	if deleted, err := s.DeleteRunArchiveIfUnchanged(stored); err != nil || !deleted {
		t.Fatalf("retention delete: %v %v", deleted, err)
	}
	if receipts, _ := s.ListRunEvidenceReceipts("retained-run"); len(receipts) != 1 || receipts[0].State != EvidenceReceiptTombstoned {
		t.Fatalf("retention left a live receipt: %+v", receipts)
	}
	// A staging attempt forgets an earlier attempt's accepted claims, and a
	// collection retry without the execution fence (generation 0) inherits
	// the newest generation instead of tombstoning its evidence.
	if err := s.SaveTest(&TestRecord{ID: "retry-run", Name: "retry", Status: "COMPLETE", StartTime: now, EndTime: &now}); err != nil {
		t.Fatal(err)
	}
	accept(evidenceReceiptFixture("retry-run", "source-a", "g10", 3), EvidenceReceiptAccepted)
	accept(evidenceReceiptFixture("retry-run", "source-a", "g11", 0), EvidenceReceiptAccepted)
	if receipts, _ := s.ListRunEvidenceReceipts("retry-run"); len(receipts) != 2 || receipts[1].ExecutionGeneration != 3 {
		t.Fatalf("unfenced retry receipts %+v", receipts)
	}
	// An older generation's attempt (a deposed controller) neither forgets a
	// newer generation's claims nor changes them.
	if n, err := s.ResetAcceptedRunEvidenceReceipts("retry-run", 2); err != nil || n != 0 {
		t.Fatalf("stale reset %d: %v", n, err)
	}
	if state, err := s.AcceptRunEvidenceReceipt(evidenceReceiptFixture("retry-run", "source-a", "g10", 2)); err != nil || state != EvidenceReceiptTombstoned {
		t.Fatalf("stale accept %q %v", state, err)
	}
	if receipts, _ := s.ListRunEvidenceReceipts("retry-run"); len(receipts) != 2 || receipts[0].State != EvidenceReceiptAccepted || receipts[0].ExecutionGeneration != 3 {
		t.Fatalf("a stale attempt changed newer claims: %+v", receipts)
	}
	if n, err := s.ResetAcceptedRunEvidenceReceipts("retry-run", 0); err != nil || n != 2 {
		t.Fatalf("reset %d: %v", n, err)
	}
	if receipts, _ := s.ListRunEvidenceReceipts("retry-run"); len(receipts) != 0 {
		t.Fatalf("reset kept %+v", receipts)
	}
	// Deleting a run tombstones its receipts; the rows outlive it.
	if err := s.SaveTest(&TestRecord{ID: "deleted-run-graph", Name: "deleted", Status: "COMPLETE", StartTime: now, EndTime: &now}); err != nil {
		t.Fatal(err)
	}
	accept(evidenceReceiptFixture("deleted-run-graph", "source-a", "g8", 1), EvidenceReceiptAccepted)
	if err := s.DeleteTest("deleted-run-graph"); err != nil {
		t.Fatal(err)
	}
	if receipts, err := s.ListRunEvidenceReceipts("deleted-run-graph"); err != nil || len(receipts) != 1 || receipts[0].State != EvidenceReceiptTombstoned {
		t.Fatalf("deleted run receipts %+v %v", receipts, err)
	}
	// An unknown run is tombstoned; malformed receipts are refused.
	accept(evidenceReceiptFixture("deleted-run", "source-a", "g9", 1), EvidenceReceiptTombstoned)
	for name, mutate := range map[string]func(*RunEvidenceReceipt){
		"kind":     func(r *RunEvidenceReceipt) { r.Kind = "screenshot" },
		"sha":      func(r *RunEvidenceReceipt) { r.SHA256 = "ABC" },
		"source":   func(r *RunEvidenceReceipt) { r.SourceIdentity = "" },
		"bytes":    func(r *RunEvidenceReceipt) { r.Bytes = -1 },
		"test":     func(r *RunEvidenceReceipt) { r.TestID = " " },
		"name":     func(r *RunEvidenceReceipt) { r.Name = "" },
		"sequence": func(r *RunEvidenceReceipt) { r.Sequence = -1 },
	} {
		bad := evidenceReceiptFixture("evidence-run", "source-a", "bad", 1)
		mutate(&bad)
		if _, err := s.AcceptRunEvidenceReceipt(bad); err == nil {
			t.Fatalf("malformed %s receipt accepted", name)
		}
	}
	testRunEvidenceReceiptFences(t, s)
}

// A generation's reset forgets its own and older claims only, and an accept
// fenced on the execution lease records nothing once its term has ended.
func testRunEvidenceReceiptFences(t *testing.T, s *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC()
	if err := s.SaveTest(&TestRecord{ID: "fenced-run", Name: "fenced", Status: "COMPLETE", StartTime: now, EndTime: &now}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []RunEvidenceReceipt{evidenceReceiptFixture("fenced-run", "source-a", "f1", 4), evidenceReceiptFixture("fenced-run", "source-b", "f2", 5)} {
		if state, err := s.AcceptRunEvidenceReceipt(r); err != nil || state != EvidenceReceiptAccepted {
			t.Fatalf("accept %s: %q %v", r.SourceGeneration, state, err)
		}
	}
	if n, err := s.ResetAcceptedRunEvidenceReceipts("fenced-run", 4); err != nil || n != 1 {
		t.Fatalf("generation 4 reset forgot %d: %v", n, err)
	}
	if receipts, _ := s.ListRunEvidenceReceipts("fenced-run"); len(receipts) != 1 || receipts[0].SourceGeneration != "f2" || receipts[0].ExecutionGeneration != 5 {
		t.Fatalf("generation 4 reset left %+v", receipts)
	}
	const lease = ExecutionLeaseName
	ok, term, err := s.TryAcquireSchedulerLeaseTerm(lease, "controller-a", now, time.Minute)
	if err != nil || !ok || term == nil {
		t.Fatalf("acquire lease: %v %v", ok, err)
	}
	fenced := evidenceReceiptFixture("fenced-run", "source-c", "f3", term.Generation)
	fenced.LeaseName, fenced.LeaseOwner = lease, "controller-a"
	if term.Generation < 5 {
		// Keep the run's newest recorded generation from refusing the term.
		if _, err := s.ResetAcceptedRunEvidenceReceipts("fenced-run", 0); err != nil {
			t.Fatal(err)
		}
	}
	if state, err := s.AcceptRunEvidenceReceipt(fenced); err != nil || state != EvidenceReceiptAccepted {
		t.Fatalf("lease holder's accept: %q %v", state, err)
	}
	// Another owner, or the same owner under an ended term, records nothing.
	for name, mutate := range map[string]func(*RunEvidenceReceipt){
		"owner":      func(r *RunEvidenceReceipt) { r.LeaseOwner = "controller-b" },
		"generation": func(r *RunEvidenceReceipt) { r.ExecutionGeneration = term.Generation + 1 },
		"lease":      func(r *RunEvidenceReceipt) { r.LeaseName = "receipt-fence-other" },
	} {
		deposed := evidenceReceiptFixture("fenced-run", "source-d", "f4-"+name, term.Generation)
		deposed.LeaseName, deposed.LeaseOwner = lease, "controller-a"
		mutate(&deposed)
		if state, err := s.AcceptRunEvidenceReceipt(deposed); err != nil || state != EvidenceReceiptTombstoned {
			t.Fatalf("%s-fenced accept: %q %v", name, state, err)
		}
	}
	receipts, _ := s.ListRunEvidenceReceipts("fenced-run")
	want := 2 // f2 and the holder's f3
	if term.Generation < 5 {
		want = 1 // f2 was forgotten to let the term in
	}
	if len(receipts) != want {
		t.Fatalf("receipts after fenced accepts: %+v", receipts)
	}
	for _, r := range receipts {
		if r.SourceIdentity == "source-d" {
			t.Fatalf("a fenced accept wrote %+v", r)
		}
	}
	if err := s.ReleaseSchedulerLease(lease, "controller-a"); err != nil {
		t.Fatalf("release lease: %v", err)
	}
	// A takeover: once another controller holds a later term, the deposed
	// controller's accept under its own term records nothing, and the new
	// holder's does.
	const takeover = ExecutionLeaseName
	ok, deposedTerm, err := s.TryAcquireSchedulerLeaseTerm(takeover, "controller-old", now, 300*time.Millisecond)
	if err != nil || !ok {
		t.Fatalf("acquire old term: %v %v", ok, err)
	}
	time.Sleep(600 * time.Millisecond)
	ok, newTerm, err := s.TryAcquireSchedulerLeaseTerm(takeover, "controller-new", time.Now().UTC(), time.Minute)
	if err != nil || !ok || newTerm.Generation <= deposedTerm.Generation {
		t.Fatalf("takeover: %v %+v %v", ok, newTerm, err)
	}
	if _, err := s.ResetAcceptedRunEvidenceReceipts("fenced-run", 0); err != nil {
		t.Fatal(err)
	}
	old := evidenceReceiptFixture("fenced-run", "source-f", "f6", deposedTerm.Generation)
	old.LeaseName, old.LeaseOwner = takeover, "controller-old"
	if state, err := s.AcceptRunEvidenceReceipt(old); err != nil || state != EvidenceReceiptTombstoned {
		t.Fatalf("deposed accept after takeover: %q %v", state, err)
	}
	current := evidenceReceiptFixture("fenced-run", "source-f", "f7", newTerm.Generation)
	current.LeaseName, current.LeaseOwner = takeover, "controller-new"
	if state, err := s.AcceptRunEvidenceReceipt(current); err != nil || state != EvidenceReceiptAccepted {
		t.Fatalf("new holder's accept: %q %v", state, err)
	}
	if receipts, _ := s.ListRunEvidenceReceipts("fenced-run"); len(receipts) != 1 || receipts[0].SourceGeneration != "f7" {
		t.Fatalf("takeover receipts: %+v", receipts)
	}
	for name, mutate := range map[string]func(*RunEvidenceReceipt){
		"no owner":      func(r *RunEvidenceReceipt) { r.LeaseOwner = "" },
		"no generation": func(r *RunEvidenceReceipt) { r.ExecutionGeneration = 0 },
	} {
		bad := evidenceReceiptFixture("fenced-run", "source-e", "f5", term.Generation)
		bad.LeaseName, bad.LeaseOwner = lease, "controller-a"
		mutate(&bad)
		if _, err := s.AcceptRunEvidenceReceipt(bad); err == nil {
			t.Fatalf("lease fence with %s accepted", name)
		}
	}
}

func TestRunEvidenceReceiptsSQLite(t *testing.T) {
	s, err := NewSQLiteStore(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	testRunEvidenceReceipts(t, s)
}

// Completing an archive finalization publishes the receipts accepted for it
// in the same transaction, without a separate publish call.
func TestArchiveFinalizationCompletionPublishesAcceptedReceipts(t *testing.T) {
	testArchiveFinalizationPublishesReceipts(t, newHAFencingStore(t))
}

func testArchiveFinalizationPublishesReceipts(t *testing.T, s *SQLiteStore) {
	t.Helper()
	f := seedArchiveFailureRun(t, s)
	if state, err := s.AcceptRunEvidenceReceipt(evidenceReceiptFixture(f.TestID, "source-a", "g1", 1)); err != nil || state != EvidenceReceiptAccepted {
		t.Fatalf("accept: %q %v", state, err)
	}
	record := RunArchiveRecord{TestID: f.TestID, ArchivePath: "/archive/run", ManifestPath: "/archive/run/manifest.json", CreatedAt: f.StartTime, CompletedAt: f.EndTime}
	job := &ArchiveFinalizationJob{TestID: f.TestID, ProjectID: f.ProjectID, ArchiveRecord: record}
	if err := s.SaveArchiveFinalizationJob(job); err != nil {
		t.Fatal(err)
	}
	if done, err := s.CompleteArchiveFinalization(f.TestID, job.IntentToken, "", &record); err != nil || !done {
		t.Fatalf("complete: %v %v", done, err)
	}
	receipts, err := s.ListRunEvidenceReceipts(f.TestID)
	if err != nil || len(receipts) != 1 || receipts[0].State != EvidenceReceiptPublished {
		t.Fatalf("receipts after completion %+v %v", receipts, err)
	}
}

// Device evidence receipts: each segment, screenshot and log of one
// session has its own source generation, so a session's artifacts never
// collide.
func TestRunEvidenceReceiptDeviceKinds(t *testing.T) {
	s, err := NewSQLiteStore(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().UTC()
	if err := s.SaveTest(&TestRecord{ID: "device-run", Name: "device-run", Status: "COMPLETE", StartTime: now, EndTime: &now}); err != nil {
		t.Fatal(err)
	}
	recording := strings.Repeat("ab", 16)
	for index, kind := range []string{EvidenceKindDeviceVideo, EvidenceKindDeviceVideo, EvidenceKindDeviceScreenshot, EvidenceKindDeviceLog} {
		stem := kind + "_" + recording + "_0000" + string(rune('1'+index))
		receipt := RunEvidenceReceipt{TestID: "device-run", ExecutionGeneration: 1, SourceIdentity: "source-a", SourceGeneration: stem, Sequence: int64(index + 1), Kind: kind, Name: stem + ".bin", SHA256: strings.Repeat("c", 64), Bytes: 7}
		if state, err := s.AcceptRunEvidenceReceipt(receipt); err != nil || state != EvidenceReceiptAccepted {
			t.Fatalf("%s: %q %v", kind, state, err)
		}
	}
	receipts, err := s.ListRunEvidenceReceipts("device-run")
	if err != nil || len(receipts) != 4 {
		t.Fatalf("receipts %+v %v", receipts, err)
	}
	bad := evidenceReceiptFixture("device-run", "source-a", "x1", 1)
	bad.Kind = "device_trace"
	if _, err := s.AcceptRunEvidenceReceipt(bad); err == nil {
		t.Fatal("an unknown evidence kind was accepted")
	}
}
