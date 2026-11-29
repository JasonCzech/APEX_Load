package storage

import (
	"encoding/json"
	"strings"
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

	evacuationJournal := `{"version":3,"test_id":"run","source":"gen-a:9091","generation":3,"owner_id":"o","phase":"staged","prior":{"version":1,"execution_generation":3,"run_supervision_token":{"ciphertext":"x"}},"before_shards":{},"next_shards":{}}`
	for name, raw := range map[string]string{
		"empty":              "",
		"blank":              "  ",
		"unreadable":         "{not json",
		"not an object":      `[1,2]`,
		"evacuation journal": evacuationJournal,
		"unknown record":     `{"version":9,"something":"else"}`,
		"nothing to drop":    `{"version":1,"execution_generation":7}`,
		"unreadable shards":  `{"version":1,"execution_generation":7,"run_supervision_token":{"ciphertext":"x"},"shards":"oops"}`,
	} {
		if out, changed := RetireRunContinuityCheckpointJSON(raw); changed || out != raw {
			t.Errorf("%s: rewritten to %q", name, out)
		}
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

	// An evacuation journal left by a fail-closed evacuation stays as it is:
	// the archive retry and the operator intervention read its topology.
	journal := `{"version":3,"test_id":"retire-journal","source":"gen-a:9091","generation":3,"owner_id":"controller-b/epoch-3","phase":"staged","prior":{"version":1,"execution_generation":3},"before_shards":{},"next_shards":{}}`
	arm("retire-journal", "STOPPING", journal)
	endedAt := time.Now().UTC()
	if _, err := store.UpdateTestStatusIfActiveAndLeaseHeld("retire-journal", "FAILED", &endedAt, "evacuation failed", testExecutionLeaseName, owner); err != nil {
		t.Fatal(err)
	}
	if got := stored("retire-journal"); got != journal {
		t.Errorf("an evacuation journal was rewritten at the terminal transition: %s", got)
	}
}

func TestTerminalTransitionRetiresContinuityCheckpoint(t *testing.T) {
	checkTerminalTransitionRetiresContinuityCheckpoint(t, newHAFencingStore(t))
}
