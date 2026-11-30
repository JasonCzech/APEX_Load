package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// A continue-policy run's adoption checkpoint as pkg/api writes it.
const armedContinuityCheckpointFixture = `{"version":1,"execution_generation":3,"execution_lease_owner_id":"controller-b/epoch-3",` +
	`"run_supervision_token":{"ciphertext":"c2VhbGVk","key_id":"k1"},` +
	`"pinned_secret_ciphertext":"cGlubmVk","pinned_secret_key":{"ciphertext":"a2V5","key_id":"k1"},` +
	`"shards":{"checkout":[{"group":"checkout","target":"gen-a:9091","vusers":5,"vuser_id_offset":10,"java_host":{"pid":7}},{"group":"checkout","target":"gen-b:9091","vusers":5}]},` +
	`"completed_targets":["gen-c:9091"],"stopped_targets":["gen-a:9091"],"archive_targets":["gen-old:9091"],"armed_at":"2026-11-27T10:00:00Z",` +
	`"failovers":[{"prior_generation":2,"generation":3,"adopted_at":"2026-11-27T10:00:00Z","last_observed_at":"2026-11-27T09:59:52Z","gap_seconds":8,"adopted_generators":2}],` +
	`"pending_adoptions":[{"generation":4,"owner_id":"controller-c/epoch-4","token":{"ciphertext":"bmV4dA==","key_id":"k1"},"prepared_at":"2026-11-27T10:01:00Z"}]}`

func TestRetireRunContinuityCheckpointJSON(t *testing.T) {
	retired, changed := RetireRunContinuityCheckpointJSON(armedContinuityCheckpointFixture)
	if !changed {
		t.Fatal("an armed checkpoint was not retired")
	}
	for _, gone := range []string{"run_supervision_token", "pending_adoptions", "stopped_targets", "c2VhbGVk", "bmV4dA==", "vusers", "vuser_id_offset", "java_host"} {
		if strings.Contains(retired, gone) {
			t.Errorf("retired checkpoint still holds %q: %s", gone, retired)
		}
	}
	var got struct {
		Version             int    `json:"version"`
		ExecutionGeneration uint64 `json:"execution_generation"`
		Owner               string `json:"execution_lease_owner_id"`
		PinnedCiphertext    string `json:"pinned_secret_ciphertext"`
		Shards              map[string][]map[string]any
		CompletedTargets    []string         `json:"completed_targets"`
		ArchiveTargets      []string         `json:"archive_targets"`
		Failovers           []map[string]any `json:"failovers"`
	}
	if err := json.Unmarshal([]byte(retired), &got); err != nil {
		t.Fatalf("retired checkpoint does not decode: %v", err)
	}
	if got.Version != 1 || got.ExecutionGeneration != 3 || got.Owner != "controller-b/epoch-3" || got.PinnedCiphertext != "cGlubmVk" {
		t.Errorf("retired checkpoint lost its identity or pinned secrets: %+v", got)
	}
	if len(got.Failovers) != 1 || got.Failovers[0]["gap_seconds"] != float64(8) || got.Failovers[0]["last_observed_at"] != "2026-11-27T09:59:52Z" {
		t.Errorf("retired checkpoint lost the failover record: %+v", got.Failovers)
	}
	shards := got.Shards["checkout"]
	if len(shards) != 2 || shards[0]["target"] != "gen-a:9091" || shards[1]["target"] != "gen-b:9091" || shards[0]["group"] != "checkout" || len(shards[0]) != 2 {
		t.Errorf("retired shards = %+v, want each shard's group and target only", got.Shards)
	}
	if len(got.CompletedTargets) != 1 || len(got.ArchiveTargets) != 1 {
		t.Errorf("retired checkpoint lost its retired participants: %+v", got)
	}
	again, changedAgain := RetireRunContinuityCheckpointJSON(retired)
	if changedAgain || again != retired {
		t.Errorf("retiring twice changed the record: %s", again)
	}

	for name, raw := range map[string]string{
		"empty":                    "",
		"blank":                    "  ",
		"unreadable":               "{not json",
		"not an object":            `[1,2]`,
		"unknown record":           `{"version":9,"something":"else"}`,
		"nothing to drop":          `{"version":1,"execution_generation":7}`,
		"unreadable shards":        `{"version":1,"execution_generation":7,"run_supervision_token":{"ciphertext":"x"},"shards":"oops"}`,
		"journal already retired":  `{"version":6,"source":"gen-a:9091","prior":{"version":1,"execution_generation":3},"restart_checkpoint":null}`,
		"journal unreadable prior": `{"version":6,"source":"gen-a:9091","prior":"oops","roll_forward_checkpoint":{"run_supervision_token":{"ciphertext":"x"}}}`,
		"source without prior":     `{"version":6,"source":"gen-a:9091","execution_generation":3,"run_supervision_token":{"ciphertext":"x"}}`,
		"prior without source":     `{"version":6,"prior":{"run_supervision_token":{"ciphertext":"x"}}}`,
	} {
		if out, changed := RetireRunContinuityCheckpointJSON(raw); changed || out != raw {
			t.Errorf("%s: rewritten to %q", name, out)
		}
	}
}

// A failed-closed evacuation journal as pkg/api writes it: a staged
// evacuation a successor was rolling forward, then restarting, each nested
// checkpoint with its own sealed token and adoption intent.
const failedClosedEvacuationJournalFixture = `{"version":6,"test_id":"run","source":"gen-a:9091","generation":4,"owner_id":"controller-c/epoch-4",` +
	`"prepared_at":"2026-11-27T10:00:00Z","phase":"replacement_restarting","source_fenced_at":"2026-11-27T10:00:05Z",` +
	`"before_shards":{"checkout":[{"group":"checkout","target":"gen-a:9091","vusers":5}]},` +
	`"next_shards":{"checkout":[{"group":"checkout","target":"gen-r:9091","vusers":5}]},` +
	`"prior":{"version":1,"execution_generation":3,"execution_lease_owner_id":"controller-b/epoch-3","run_supervision_token":{"ciphertext":"cHJpb3I=","key_id":"k1"},` +
	`"pinned_secret_ciphertext":"cGlubmVk","pinned_secret_key":{"ciphertext":"a2V5","key_id":"k1"},` +
	`"shards":{"checkout":[{"group":"checkout","target":"gen-a:9091","vusers":5,"vuser_id_offset":10}]},"stopped_targets":["gen-a:9091"],` +
	`"failovers":[{"prior_generation":2,"generation":3,"adopted_at":"2026-11-27T09:00:00Z","gap_seconds":4,"adopted_generators":1}],` +
	`"pending_adoptions":[{"generation":4,"owner_id":"controller-c/epoch-4","token":{"ciphertext":"aW50ZW50","key_id":"k1"},"prepared_at":"2026-11-27T10:01:00Z"}]},` +
	`"roll_forward_generation":4,"roll_forward_checkpoint":{"version":1,"execution_generation":4,"run_supervision_token":{"ciphertext":"Zm9yd2FyZA==","key_id":"k1"},"shards":{"checkout":[{"group":"checkout","target":"gen-r:9091","vusers":5}]}},` +
	`"restart_generation":5,"restart_checkpoint":{"version":1,"execution_generation":5,"run_supervision_token":{"ciphertext":"cmVzdGFydA==","key_id":"k1"},"shards":{"checkout":[{"group":"checkout","target":"gen-s:9091","vusers":5}]},` +
	`"pending_adoptions":[{"generation":6,"owner_id":"controller-d/epoch-6","token":{"ciphertext":"bGF0ZXI=","key_id":"k1"},"prepared_at":"2026-11-27T10:02:00Z"}]},` +
	`"restart_excluded":["gen-old:9091"]}`

// HA-16: a terminal run whose column holds a failed-closed evacuation
// journal loses the sealed tokens and intents of every nested checkpoint and
// keeps the journal's topology, source and timestamps.
func TestRetireRunContinuityCheckpointJSONStripsEvacuationJournalCredentials(t *testing.T) {
	retired, changed := RetireRunContinuityCheckpointJSON(failedClosedEvacuationJournalFixture)
	if !changed {
		t.Fatal("a journal holding sealed tokens was not retired")
	}
	for _, gone := range []string{"run_supervision_token", "pending_adoptions", "stopped_targets", "cHJpb3I=", "aW50ZW50", "Zm9yd2FyZA==", "cmVzdGFydA==", "bGF0ZXI="} {
		if strings.Contains(retired, gone) {
			t.Errorf("retired journal still holds %q: %s", gone, retired)
		}
	}
	var before, after map[string]json.RawMessage
	if err := json.Unmarshal([]byte(failedClosedEvacuationJournalFixture), &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(retired), &after); err != nil {
		t.Fatalf("retired journal does not decode: %v", err)
	}
	// Every top-level field but the nested checkpoints is byte-identical.
	for key, value := range before {
		if key == "prior" || key == "roll_forward_checkpoint" || key == "restart_checkpoint" {
			continue
		}
		if string(after[key]) != string(value) {
			t.Errorf("journal field %q changed: %s -> %s", key, value, after[key])
		}
	}
	if len(after) != len(before) {
		t.Errorf("journal fields = %d, want %d", len(after), len(before))
	}
	var prior struct {
		ExecutionGeneration uint64                      `json:"execution_generation"`
		PinnedCiphertext    string                      `json:"pinned_secret_ciphertext"`
		PinnedKey           map[string]any              `json:"pinned_secret_key"`
		Shards              map[string][]map[string]any `json:"shards"`
		Failovers           []map[string]any            `json:"failovers"`
	}
	if err := json.Unmarshal(after["prior"], &prior); err != nil {
		t.Fatal(err)
	}
	if prior.ExecutionGeneration != 3 || prior.PinnedCiphertext != "cGlubmVk" || prior.PinnedKey == nil || len(prior.Failovers) != 1 {
		t.Errorf("the prior checkpoint lost what a support bundle or the report reads: %+v", prior)
	}
	// The journal's topology keeps its placement detail.
	if shard := prior.Shards["checkout"]; len(shard) != 1 || shard[0]["target"] != "gen-a:9091" || shard[0]["vusers"] != float64(5) || shard[0]["vuser_id_offset"] != float64(10) {
		t.Errorf("prior shards = %+v", prior.Shards)
	}
	for _, key := range []string{"roll_forward_checkpoint", "restart_checkpoint"} {
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(after[key], &nested); err != nil || nested["shards"] == nil || nested["execution_generation"] == nil {
			t.Errorf("%s lost its topology: %s (%v)", key, after[key], err)
		}
	}
	again, changedAgain := RetireRunContinuityCheckpointJSON(retired)
	if changedAgain || again != retired {
		t.Errorf("retiring a journal twice changed it: %s", again)
	}
}

// checkTerminalTransitionRetiresContinuityCheckpoint runs on SQLite and on
// PostgreSQL (run_continuity_retire_postgres_integration_test.go).
func checkTerminalTransitionRetiresContinuityCheckpoint(t *testing.T, store *SQLiteStore) {
	t.Helper()
	const owner = "controller-b/epoch-3"
	if acquired, err := store.TryAcquireSchedulerLease(testExecutionLeaseName, owner, time.Now(), time.Minute); err != nil || !acquired {
		t.Fatalf("acquire lease = (%v, %v)", acquired, err)
	}
	arm := func(id, status, checkpoint string) {
		t.Helper()
		start := time.Now().UTC()
		record := &TestRecord{ID: id, Name: id, Status: "RUNNING", StartTime: start, StartedAt: &start, Groups: []any{}}
		if saved, err := store.SaveTestIfLeaseHeld(record, testExecutionLeaseName, owner); err != nil || !saved {
			t.Fatalf("save %s = (%v, %v)", id, saved, err)
		}
		if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(id, checkpoint, testExecutionLeaseName, owner); err != nil || result != TestStatusTransitionUpdated {
			t.Fatalf("arm %s = (%q, %v)", id, result, err)
		}
		if status != "RUNNING" {
			if result, err := store.UpdateTestStatusIfActiveAndLeaseHeld(id, status, nil, "", testExecutionLeaseName, owner); err != nil || result != TestStatusTransitionUpdated {
				t.Fatalf("move %s to %s = (%q, %v)", id, status, result, err)
			}
		}
	}
	stored := func(id string) string {
		t.Helper()
		got, err := store.GetTest(id)
		if err != nil || got == nil {
			t.Fatalf("read %s: %v", id, err)
		}
		return got.ContinuityCheckpoint
	}
	want, _ := RetireRunContinuityCheckpointJSON(armedContinuityCheckpointFixture)

	// A non-terminal transition keeps the full checkpoint: a STOPPING run
	// can still be adopted or proven stopped.
	arm("retire-stopping", "STOPPING", armedContinuityCheckpointFixture)
	if got := stored("retire-stopping"); got != armedContinuityCheckpointFixture {
		t.Fatalf("STOPPING run's checkpoint was rewritten: %s", got)
	}

	// Every terminal write path retires it, in the status transaction.
	for _, path := range []struct {
		name, status string
		write        func(id, status string, endedAt *time.Time) error
	}{
		{"lease-held", "COMPLETE", func(id, status string, endedAt *time.Time) error {
			_, err := store.UpdateTestStatusIfActiveAndLeaseHeld(id, status, endedAt, "", testExecutionLeaseName, owner)
			return err
		}},
		{"lease-held with summary", "FAILED", func(id, status string, endedAt *time.Time) error {
			_, err := store.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, status, endedAt, "generator lost", `{"v":1}`, testExecutionLeaseName, owner)
			return err
		}},
		{"if active", "ABORTED", func(id, status string, endedAt *time.Time) error {
			_, err := store.UpdateTestStatusIfActive(id, status, endedAt, "aborted")
			return err
		}},
		{"unconditional", "COMPLETE", func(id, status string, endedAt *time.Time) error {
			return store.UpdateTestStatus(id, status, endedAt, "")
		}},
	} {
		id := "retire-" + strings.ReplaceAll(path.name, " ", "-")
		arm(id, "STOPPING", armedContinuityCheckpointFixture)
		endedAt := time.Now().UTC()
		if err := path.write(id, path.status, &endedAt); err != nil {
			t.Fatalf("%s: terminal write: %v", path.name, err)
		}
		if got := stored(id); got != want {
			t.Errorf("%s: terminal checkpoint = %s, want the retired record %s", path.name, got, want)
		}
		// A repeated terminal write (the unchanged path) leaves it retired.
		if err := path.write(id, path.status, &endedAt); err != nil {
			t.Fatalf("%s: repeated terminal write: %v", path.name, err)
		}
		if got := stored(id); got != want {
			t.Errorf("%s: repeated terminal write changed the checkpoint: %s", path.name, got)
		}
		// Nothing can re-arm the finished run with a credential.
		if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(id, armedContinuityCheckpointFixture, testExecutionLeaseName, owner); err != nil || result != TestStatusTransitionUnchanged {
			t.Errorf("%s: re-arming a finished run = (%q, %v), want unchanged", path.name, result, err)
		}
	}

	// An evacuation journal left by a fail-closed evacuation keeps its
	// topology (the archive retry and the operator intervention read it) and
	// loses the sealed tokens of its nested checkpoints.
	arm("retire-journal", "STOPPING", failedClosedEvacuationJournalFixture)
	endedAt := time.Now().UTC()
	if _, err := store.UpdateTestStatusIfActiveAndLeaseHeld("retire-journal", "FAILED", &endedAt, "evacuation failed", testExecutionLeaseName, owner); err != nil {
		t.Fatal(err)
	}
	wantJournal, _ := RetireRunContinuityCheckpointJSON(failedClosedEvacuationJournalFixture)
	if got := stored("retire-journal"); got != wantJournal {
		t.Errorf("journal at the terminal transition = %s, want %s", got, wantJournal)
	}

	// An unreadable checkpoint never fails the terminal transaction; it is
	// kept as it is.
	arm("retire-unreadable", "STOPPING", `{"version":1,"execution_generation":3,"run_supervision_token":{"ciphertext":"x"},"shards":"oops"}`)
	if result, err := store.UpdateTestStatusIfActiveAndLeaseHeld("retire-unreadable", "FAILED", &endedAt, "", testExecutionLeaseName, owner); err != nil || result != TestStatusTransitionUpdated {
		t.Fatalf("terminal write over an unreadable checkpoint = (%q, %v)", result, err)
	}
	if got, err := store.GetTest("retire-unreadable"); err != nil || got.Status != "FAILED" {
		t.Fatalf("unreadable checkpoint run = %+v, %v", got, err)
	}
}

// checkTerminalSaveRetiresRecoveryState covers the full-row test save
// (writePreparedTestWithExecutor): a pre-start abort writes ABORTED with
// SaveTest while the run is INITIALIZING, after armRunContinuity sealed its
// checkpoint (HA-16). It runs on SQLite and on PostgreSQL.
func checkTerminalSaveRetiresRecoveryState(t *testing.T, store *SQLiteStore) {
	t.Helper()
	const owner = "controller-b/epoch-3"
	if acquired, err := store.TryAcquireSchedulerLease(testExecutionLeaseName, owner, time.Now(), time.Minute); err != nil || !acquired {
		t.Fatalf("acquire lease = (%v, %v)", acquired, err)
	}
	const telemetryPayload = `{"cursor":1}`
	arm := func(id, checkpoint string) *TestRecord {
		t.Helper()
		start := time.Now().UTC()
		record := &TestRecord{ID: id, Name: id, Status: "INITIALIZING", StartTime: start, Groups: []any{}}
		if saved, err := store.SaveTestIfLeaseHeld(record, testExecutionLeaseName, owner); err != nil || !saved {
			t.Fatalf("save %s = (%v, %v)", id, saved, err)
		}
		if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(id, checkpoint, testExecutionLeaseName, owner); err != nil || result != TestStatusTransitionUpdated {
			t.Fatalf("arm %s = (%q, %v)", id, result, err)
		}
		if _, err := store.db.Exec(`UPDATE tests SET telemetry_checkpoint_json = ?, telemetry_checkpoint_revision = 4 WHERE id = ?`, telemetryPayload, id); err != nil {
			t.Fatal(err)
		}
		return record
	}
	recovery := func(id string) (string, sql.NullString, int64) {
		t.Helper()
		var continuity, telemetry sql.NullString
		var revision int64
		if err := store.db.QueryRow(`SELECT continuity_checkpoint_json, telemetry_checkpoint_json, telemetry_checkpoint_revision FROM tests WHERE id = ?`, id).Scan(&continuity, &telemetry, &revision); err != nil {
			t.Fatal(err)
		}
		return continuity.String, telemetry, revision
	}
	want, _ := RetireRunContinuityCheckpointJSON(armedContinuityCheckpointFixture)

	// A non-terminal full-row save keeps both.
	record := arm("save-initializing", armedContinuityCheckpointFixture)
	record.Error = "still starting"
	if err := store.SaveTest(record); err != nil {
		t.Fatal(err)
	}
	if continuity, telemetry, _ := recovery("save-initializing"); continuity != armedContinuityCheckpointFixture || telemetry.String != telemetryPayload {
		t.Fatalf("a non-terminal save changed the recovery state: %s / %v", continuity, telemetry)
	}

	for _, path := range []struct {
		name, status string
		save         func(record *TestRecord) error
	}{
		{"save", "ABORTED", store.SaveTest},
		{"save if lease held", "ABORTED", func(record *TestRecord) error {
			saved, err := store.SaveTestIfLeaseHeld(record, testExecutionLeaseName, owner)
			if err == nil && !saved {
				err = errors.New("not saved")
			}
			return err
		}},
		{"save with run monitors", "FAILED", func(record *TestRecord) error {
			saved, err := store.SaveTestWithRunMonitors(record, testExecutionLeaseName, owner, true)
			if err == nil && !saved {
				err = errors.New("not saved")
			}
			return err
		}},
	} {
		id := "save-" + strings.ReplaceAll(path.name, " ", "-")
		record := arm(id, armedContinuityCheckpointFixture)
		endedAt := time.Now().UTC()
		record.Status, record.EndTime, record.Error = path.status, &endedAt, "test cancelled before start"
		if err := path.save(record); err != nil {
			t.Fatalf("%s: terminal save: %v", path.name, err)
		}
		continuity, telemetry, revision := recovery(id)
		if continuity != want {
			t.Errorf("%s: terminal save left the checkpoint %s, want %s", path.name, continuity, want)
		}
		if telemetry.Valid || revision != 4 {
			t.Errorf("%s: terminal save kept the telemetry checkpoint (%v) or lost its revision (%d)", path.name, telemetry, revision)
		}
		// A repeated terminal save is idempotent.
		if err := path.save(record); err != nil {
			t.Fatalf("%s: repeated terminal save: %v", path.name, err)
		}
		if continuity, _, _ := recovery(id); continuity != want {
			t.Errorf("%s: repeated terminal save changed the checkpoint: %s", path.name, continuity)
		}
	}

	// The retire is part of the save's transaction: a terminal save that
	// rolls back leaves the run's recovery state as it was.
	record = arm("save-rolled-back", armedContinuityCheckpointFixture)
	endedAt := time.Now().UTC()
	record.Status, record.EndTime = "ABORTED", &endedAt
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.saveTestWithExecutor(tx, record); err != nil {
		_ = tx.Rollback()
		t.Fatalf("terminal save inside the transaction: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if continuity, telemetry, _ := recovery("save-rolled-back"); continuity != armedContinuityCheckpointFixture || telemetry.String != telemetryPayload {
		t.Errorf("a rolled-back terminal save changed the recovery state: %s / %v", continuity, telemetry)
	}

	// An unreadable checkpoint never fails the terminal save.
	unreadable := `{"version":1,"execution_generation":3,"run_supervision_token":{"ciphertext":"x"},"shards":"oops"}`
	record = arm("save-unreadable", unreadable)
	record.Status, record.EndTime = "ABORTED", &endedAt
	if err := store.SaveTest(record); err != nil {
		t.Fatalf("terminal save over an unreadable checkpoint: %v", err)
	}
	if continuity, _, _ := recovery("save-unreadable"); continuity != unreadable {
		t.Errorf("an unreadable checkpoint was rewritten: %s", continuity)
	}
}

func TestTerminalSaveRetiresRecoveryState(t *testing.T) {
	checkTerminalSaveRetiresRecoveryState(t, newHAFencingStore(t))
}

func TestTerminalTransitionRetiresContinuityCheckpoint(t *testing.T) {
	checkTerminalTransitionRetiresContinuityCheckpoint(t, newHAFencingStore(t))
}

// recoveryStateStatements lists the statements write sends that read or write
// a run's recovery columns.
func recoveryStateStatements(t *testing.T, write func()) []string {
	t.Helper()
	var mu sync.Mutex
	var statements []string
	previous := SetQueryObserver(func(event QueryEvent) {
		if !strings.Contains(event.Statement, "continuity_checkpoint_json") && !strings.Contains(event.Statement, "telemetry_checkpoint_json") {
			return
		}
		mu.Lock()
		statements = append(statements, string(event.Operation)+": "+event.Statement)
		mu.Unlock()
	})
	defer SetQueryObserver(previous)
	write()
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), statements...)
}

// checkTerminalMetadataSaveLeavesRecoveryStateAlone: a full-row save that
// keeps a finished run's terminal status (a rename, a tag edit, a baseline
// pin) is not a terminal transition. It sends no retire statement, leaves a
// retired record and the run-change log as they are, and leaves the record
// of a run that ended before HA-16 (still holding its adoption token) for
// the first wrapping-key canary check to count. A status write still retires
// that record, and a save that moves the run to a terminal status still
// retires its own. It runs on SQLite and on PostgreSQL (review of HA-16).
func checkTerminalMetadataSaveLeavesRecoveryStateAlone(t *testing.T, store *SQLiteStore) {
	t.Helper()
	const owner = "controller-b/epoch-3"
	if acquired, err := store.TryAcquireSchedulerLease(testExecutionLeaseName, owner, time.Now(), time.Minute); err != nil || !acquired {
		t.Fatalf("acquire lease = (%v, %v)", acquired, err)
	}
	want, _ := RetireRunContinuityCheckpointJSON(armedContinuityCheckpointFixture)
	continuityOf := func(id string) string {
		t.Helper()
		var continuity sql.NullString
		if err := store.db.QueryRow(`SELECT continuity_checkpoint_json FROM tests WHERE id = ?`, id).Scan(&continuity); err != nil {
			t.Fatal(err)
		}
		return continuity.String
	}
	changesOf := func(id string) int {
		t.Helper()
		changes, err := store.ListRunChangesAfter(0, 10000)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, change := range changes {
			if change.TestID == id {
				count++
			}
		}
		return count
	}

	// A run that ended through a status write: its record is retired.
	start := time.Now().UTC()
	ended := &TestRecord{ID: "metadata-save-retired", Name: "before", Status: "RUNNING", StartTime: start, StartedAt: &start, Groups: []any{}}
	if saved, err := store.SaveTestIfLeaseHeld(ended, testExecutionLeaseName, owner); err != nil || !saved {
		t.Fatalf("save = (%v, %v)", saved, err)
	}
	if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(ended.ID, armedContinuityCheckpointFixture, testExecutionLeaseName, owner); err != nil || result != TestStatusTransitionUpdated {
		t.Fatalf("arm = (%q, %v)", result, err)
	}
	endedAt := time.Now().UTC()
	if result, err := store.UpdateTestStatusIfActiveAndLeaseHeld(ended.ID, "COMPLETE", &endedAt, "", testExecutionLeaseName, owner); err != nil || result != TestStatusTransitionUpdated {
		t.Fatalf("end = (%q, %v)", result, err)
	}
	if got := continuityOf(ended.ID); got != want {
		t.Fatalf("ended run's record = %s, want the retired one", got)
	}
	record, err := store.GetTest(ended.ID)
	if err != nil {
		t.Fatal(err)
	}
	before := changesOf(ended.ID)
	record.Name = "renamed"
	statements := recoveryStateStatements(t, func() {
		if err := store.SaveTest(record); err != nil {
			t.Fatalf("rename: %v", err)
		}
	})
	if len(statements) != 0 {
		t.Errorf("a rename of a finished run sent retire statements: %q", statements)
	}
	if got := continuityOf(ended.ID); got != want {
		t.Errorf("a rename changed the retired record: %s", got)
	}
	// The rename itself is one run change; the retire adds none.
	if after := changesOf(ended.ID); after != before+1 {
		t.Errorf("run changes after the rename = %d, want %d (the rename's only)", after, before+1)
	}

	// A run that ended before HA-16: a terminal row still holding the full
	// record. A metadata save keeps it; a status write retires it.
	legacy := &TestRecord{ID: "metadata-save-legacy", Name: "legacy", Status: "ABORTED", StartTime: start, EndTime: &endedAt, Groups: []any{}}
	if err := store.SaveTest(legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE tests SET continuity_checkpoint_json = ? WHERE id = ?`, armedContinuityCheckpointFixture, legacy.ID); err != nil {
		t.Fatal(err)
	}
	legacy.Name = "legacy, tagged"
	if statements := recoveryStateStatements(t, func() {
		if err := store.SaveTest(legacy); err != nil {
			t.Fatalf("metadata save: %v", err)
		}
	}); len(statements) != 0 {
		t.Errorf("a metadata save of a pre-HA-16 run sent retire statements: %q", statements)
	}
	if got := continuityOf(legacy.ID); got != armedContinuityCheckpointFixture {
		t.Errorf("a metadata save rewrote a pre-HA-16 record: %s", got)
	}
	if err := store.UpdateTestStatus(legacy.ID, "ABORTED", &endedAt, ""); err != nil {
		t.Fatal(err)
	}
	if got := continuityOf(legacy.ID); got != want {
		t.Errorf("a status write left a pre-HA-16 record unretired: %s", got)
	}

	// A save that changes one terminal status to another is a terminal
	// transition: it retires.
	legacy.Status = "FAILED"
	if _, err := store.db.Exec(`UPDATE tests SET continuity_checkpoint_json = ? WHERE id = ?`, armedContinuityCheckpointFixture, legacy.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTest(legacy); err != nil {
		t.Fatal(err)
	}
	if got := continuityOf(legacy.ID); got != want {
		t.Errorf("a save from ABORTED to FAILED left the record unretired: %s", got)
	}

	// A status write over an already retired record reads it once and
	// writes nothing.
	statements = recoveryStateStatements(t, func() {
		if err := store.UpdateTestStatus(ended.ID, "COMPLETE", &endedAt, ""); err != nil {
			t.Fatal(err)
		}
	})
	for _, statement := range statements {
		if strings.HasPrefix(statement, string(QueryOperationExec)+":") {
			t.Errorf("a repeated status write of a retired run wrote its recovery state: %q", statement)
		}
	}
}

func TestTerminalMetadataSaveLeavesRecoveryStateAlone(t *testing.T) {
	checkTerminalMetadataSaveLeavesRecoveryStateAlone(t, newHAFencingStore(t))
}

// Retiring a retired record re-encodes nothing and reports no change.
func TestRetireRunContinuityCheckpointJSONLeavesARetiredRecordAsItIs(t *testing.T) {
	retired, changed := RetireRunContinuityCheckpointJSON(armedContinuityCheckpointFixture)
	if !changed {
		t.Fatal("the armed fixture was not retired")
	}
	// Spacing the canonical encoding would lose shows the value is returned
	// as read, not re-encoded.
	spaced := strings.Replace(retired, `"shards":{`, `"shards": {`, 1)
	if again, changedAgain := RetireRunContinuityCheckpointJSON(spaced); changedAgain || again != spaced {
		t.Fatalf("retiring a retired record = (%s, %v), want it unchanged", again, changedAgain)
	}
	// A shard with one more field than group and target is still reduced.
	partial := strings.Replace(retired, `"target":"gen-b:9091"}`, `"target":"gen-b:9091","vusers":5}`, 1)
	if partial == retired {
		t.Fatal("fixture shape changed")
	}
	if again, changedAgain := RetireRunContinuityCheckpointJSON(partial); !changedAgain || again != retired {
		t.Fatalf("a partly retired record = (%s, %v), want the retired one", again, changedAgain)
	}
}

// checkMaterializationStatusWriteReportsTheTransitionOnce: the
// materialization-keyed terminal writes report Updated only to the call that
// moved the run from an active status. A repeated write is still applied (a
// retry, a provisional summary replaced) and reported Unchanged, and of
// concurrent writes exactly one is Updated (review of HA-18: the API sends a
// staged run's test_aborted from that result). It runs on SQLite and on
// PostgreSQL.
func checkMaterializationStatusWriteReportsTheTransitionOnce(t *testing.T, store *SQLiteStore) {
	t.Helper()
	const leaseName, owner = "materialization-once-lease", "materialization-once-owner"
	acquired, generation, err := store.TryAcquireSchedulerLeaseWithGeneration(leaseName, owner, time.Time{}, time.Hour)
	if err != nil || !acquired {
		t.Fatalf("acquire lease: %v %v", acquired, err)
	}
	for _, writer := range []struct {
		name  string
		write func(id string, errStr string) (TestStatusTransitionResult, error)
	}{
		{"keyed", func(id, errStr string) (TestStatusTransitionResult, error) {
			ended := time.Now().UTC()
			return store.UpdateTestStatusIfActiveAndMaterializationKeyWithSummary(id, "key-"+id, "ABORTED", &ended, errStr, "")
		}},
		{"keyed lease term", func(id, errStr string) (TestStatusTransitionResult, error) {
			ended := time.Now().UTC()
			return store.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary(id, "key-"+id, "ABORTED", &ended, errStr, "", leaseName, owner, generation)
		}},
	} {
		t.Run(writer.name, func(t *testing.T) {
			queued := func(id string) {
				t.Helper()
				if err := store.SaveTest(&TestRecord{ID: id, Name: id, Status: "QUEUED", StartTime: time.Now().UTC(), MaterializationKey: "key-" + id, Groups: []any{}}); err != nil {
					t.Fatal(err)
				}
			}
			id := "once-" + strings.ReplaceAll(writer.name, " ", "-")
			queued(id)
			if result, err := writer.write(id, "first"); err != nil || result != TestStatusTransitionUpdated {
				t.Fatalf("first write = (%q, %v), want updated", result, err)
			}
			if result, err := writer.write(id, "again"); err != nil || result != TestStatusTransitionUnchanged {
				t.Fatalf("repeated write = (%q, %v), want unchanged", result, err)
			}
			// The repeat is still applied, as before.
			if record, err := store.GetTest(id); err != nil || record.Status != "ABORTED" || record.Error != "again" {
				t.Fatalf("row after the repeat = %+v, %v", record, err)
			}
			// A wrong key is fenced, not unchanged.
			ended := time.Now().UTC()
			if result, err := store.UpdateTestStatusIfActiveAndMaterializationKeyWithSummary(id, "other-key", "ABORTED", &ended, "", ""); err != nil || result != TestStatusTransitionFenced {
				t.Fatalf("wrong-key write = (%q, %v), want fenced", result, err)
			}

			concurrent := id + "-concurrent"
			queued(concurrent)
			const writers = 6
			results := make(chan TestStatusTransitionResult, writers)
			var start sync.WaitGroup
			start.Add(1)
			var done sync.WaitGroup
			for range writers {
				done.Add(1)
				go func() {
					defer done.Done()
					start.Wait()
					result, err := writer.write(concurrent, "concurrent")
					if err != nil {
						t.Errorf("concurrent write: %v", err)
					}
					results <- result
				}()
			}
			start.Done()
			done.Wait()
			close(results)
			updated := 0
			for result := range results {
				switch result {
				case TestStatusTransitionUpdated:
					updated++
				case TestStatusTransitionUnchanged:
				default:
					t.Errorf("concurrent write result %q", result)
				}
			}
			if updated != 1 {
				t.Fatalf("%d concurrent writes reported the transition, want exactly 1", updated)
			}
		})
	}
}

func TestMaterializationStatusWriteReportsTheTransitionOnce(t *testing.T) {
	checkMaterializationStatusWriteReportsTheTransitionOnce(t, newHAFencingStore(t))
}
