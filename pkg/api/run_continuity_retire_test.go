package api

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/storage"
)

// HA-16: a terminal run's continuity checkpoint is retired in its terminal
// status transaction (storage.RetireRunContinuityCheckpointJSON). The storage
// layer rewrites JSON keys; this pins those keys to runContinuityCheckpoint
// and checks every reader of a finished run's checkpoint still gets what it
// needs: the report and API (failovers), an archive collection retry pending
// after the run ended (its participant targets), and a support bundle's
// redaction (the sealed pinned secrets).
func TestRetiredContinuityCheckpointKeepsWhatTerminalReadersNeed(t *testing.T) {
	observed := time.Date(2026, 11, 27, 9, 59, 52, 0, time.UTC)
	full := runContinuityCheckpoint{
		Version: runContinuityCheckpointVersion, ExecutionGeneration: 3, ExecutionLeaseOwnerID: "controller-b/epoch-3",
		RunSupervisionToken:    keywrap.WrappedKey{Ciphertext: "c2VhbGVk"},
		PinnedSecretCiphertext: "cGlubmVk", PinnedSecretKey: &keywrap.WrappedKey{Ciphertext: "a2V5"},
		Shards: map[string][]GeneratorShardSummary{
			"checkout": {{Group: "checkout", Target: "gen-a:9091", VUsers: 5, VUserIDOffset: 10}, {Group: "checkout", Target: "gen-b:9091", VUsers: 5}},
			"browse":   {{Group: "browse", Target: "gen-c:9091", VUsers: 2}},
		},
		CompletedTargets: []string{"gen-c:9091"}, StoppedTargets: []string{"gen-a:9091"}, ArchiveTargets: []string{"gen-old:9091"},
		ArmedAt:          observed,
		Failovers:        []RunFailover{{PriorGeneration: 2, Generation: 3, AdoptedAt: observed.Add(8 * time.Second), LastObservedAt: &observed, GapSeconds: 8, AdoptedGenerators: 2}},
		PendingAdoptions: []runAdoptionIntent{{Generation: 4, OwnerID: "controller-c/epoch-4", Token: keywrap.WrappedKey{Ciphertext: "bmV4dA=="}, PreparedAt: observed}},
	}
	encoded, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(encoded)
	// The keys the storage layer drops are this struct's.
	for _, key := range []string{"run_supervision_token", "pending_adoptions", "stopped_targets", "shards", "failovers", "pinned_secret_ciphertext", "pinned_secret_key", "execution_generation"} {
		if !strings.Contains(raw, `"`+key+`"`) {
			t.Fatalf("runContinuityCheckpoint no longer encodes %q; update storage.RetireRunContinuityCheckpointJSON", key)
		}
	}
	retired, changed := storage.RetireRunContinuityCheckpointJSON(raw)
	if !changed {
		t.Fatal("the checkpoint was not retired")
	}
	for _, secret := range []string{"c2VhbGVk", "bmV4dA=="} {
		if strings.Contains(retired, secret) {
			t.Errorf("the retired checkpoint still holds a sealed run-supervision token (%s)", secret)
		}
	}

	checkpoint, present, err := decodeRunContinuityCheckpoint(retired)
	if err != nil || !present {
		t.Fatalf("the retired checkpoint does not decode: present=%v err=%v", present, err)
	}
	if checkpoint.RunSupervisionToken.Ciphertext != "" || checkpoint.RunSupervisionToken.Metadata != nil || checkpoint.PendingAdoptions != nil || checkpoint.StoppedTargets != nil {
		t.Errorf("adoption credentials survived: %+v", checkpoint)
	}
	if !reflect.DeepEqual(checkpoint.Failovers, full.Failovers) {
		t.Errorf("failovers = %+v, want %+v", checkpoint.Failovers, full.Failovers)
	}
	if checkpoint.PinnedSecretCiphertext != full.PinnedSecretCiphertext || checkpoint.PinnedSecretKey == nil || checkpoint.PinnedSecretKey.Ciphertext != full.PinnedSecretKey.Ciphertext {
		t.Error("the sealed pinned secrets a support bundle's redaction opens were dropped")
	}
	if checkpoint.ExecutionGeneration != 3 || !slices.Equal(checkpoint.ArchiveTargets, full.ArchiveTargets) || !slices.Equal(checkpoint.CompletedTargets, full.CompletedTargets) {
		t.Errorf("retired participants or generation lost: %+v", checkpoint)
	}
	for group, shards := range checkpoint.Shards {
		for _, shard := range shards {
			if shard.Group != group || shard.Target == "" || shard.VUsers != 0 || shard.VUserIDOffset != 0 {
				t.Errorf("retired shard %+v keeps placement detail or lost its target", shard)
			}
		}
	}

	// An archive collection retry pending after the run ended keeps the same
	// required participants.
	if got, want := continuityAssignedTargets(retired), continuityAssignedTargets(raw); !maps.Equal(got, want) || len(got) != 3 {
		t.Errorf("archive retry participants = %v, want %v", got, want)
	}
	if fencedEvacuationGuardSource(retired) != "" || interruptedRunEvacuation(retired) {
		t.Error("the retired checkpoint reads as an evacuation journal")
	}

	// A restart rehydrates the finished run from the stored row: the report
	// and the API still carry its failover record, and it is not armed.
	test := &ManagedTest{ID: "run", Status: "COMPLETE", Assignment: &GeneratorAssignmentSettings{FailoverPolicy: "continue"}}
	setContinuityCheckpointLocked(test, retired)
	archived := archivedRunContinuity(test)
	if archived == nil || len(archived.Failovers) != 1 || archived.Failovers[0].GapSeconds != 8 || archived.Armed {
		t.Fatalf("archived continuity after a reload = %+v", archived)
	}
	if status := runContinuityStatusLocked(test); status == nil || status.Armed || status.ExecutionGeneration != 3 || len(status.Failovers) != 1 {
		t.Fatalf("API continuity after a reload = %+v", status)
	}

	// A record without a gap (written before HA-02) retires unchanged in
	// that respect: nothing invents a gap.
	legacy := full
	legacy.Failovers = []RunFailover{{PriorGeneration: 2, Generation: 3, AdoptedAt: observed, AdoptedGenerators: 1}}
	encoded, _ = json.Marshal(legacy)
	retired, _ = storage.RetireRunContinuityCheckpointJSON(string(encoded))
	checkpoint, _, _ = decodeRunContinuityCheckpoint(retired)
	if len(checkpoint.Failovers) != 1 || checkpoint.Failovers[0].LastObservedAt != nil || checkpoint.Failovers[0].GapSeconds != 0 {
		t.Errorf("a gapless failover record changed: %+v", checkpoint.Failovers)
	}
}

// HA-16 (review): a run aborted while INITIALIZING (the pre-start abort
// branch of the stop) is written ABORTED with a full-row save, never through
// UpdateTestStatus*. armRunContinuity runs while INITIALIZING, so an armed
// continue-policy run aborted in that window kept its sealed token,
// adoption intents and placement, and its telemetry checkpoint. The full-row
// save now retires both.
func TestPreStartAbortOfAnArmedRunRetiresItsRecoveryState(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const owner = "controller-a/epoch-1"
	if acquired, err := store.TryAcquireSchedulerLease(executionLeaseName, owner, time.Now(), time.Minute); err != nil || !acquired {
		t.Fatalf("acquire lease = (%v, %v)", acquired, err)
	}
	start := time.Now().UTC().Truncate(time.Microsecond)
	const id = "armed-initializing-abort"
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "INITIALIZING", StartTime: start, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	observed := start.Add(-time.Minute)
	armed := runContinuityCheckpoint{
		Version: runContinuityCheckpointVersion, ExecutionGeneration: 1, ExecutionLeaseOwnerID: owner,
		RunSupervisionToken: keywrap.WrappedKey{Ciphertext: "c2VhbGVk"},
		Shards:              map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-a:9091", VUsers: 4}}},
		ArmedAt:             start,
		PendingAdoptions:    []runAdoptionIntent{{Generation: 2, OwnerID: "controller-b/epoch-2", Token: keywrap.WrappedKey{Ciphertext: "bmV4dA=="}, PreparedAt: observed}},
	}
	encoded, err := json.Marshal(armed)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(id, string(encoded), executionLeaseName, owner); err != nil || result != storage.TestStatusTransitionUpdated {
		t.Fatalf("arm = (%q, %v)", result, err)
	}

	runner := NewTestRunner(1, NewHub(), store)
	runner.setExecutionBackend(&lifecycleTransitionBackend{})
	t.Cleanup(runner.beginShutdown)
	test := initializingRun(runner, id)
	test.CreatedAt = start
	if err := runner.StopTest(id); err != nil {
		t.Fatalf("pre-start abort: %v", err)
	}
	record, err := store.GetTest(id)
	if err != nil || record.Status != "ABORTED" {
		t.Fatalf("aborted row = %+v, %v", record, err)
	}
	for _, secret := range []string{"c2VhbGVk", "bmV4dA==", "pending_adoptions", "run_supervision_token"} {
		if strings.Contains(record.ContinuityCheckpoint, secret) {
			t.Errorf("the aborted run's checkpoint still holds %q: %s", secret, record.ContinuityCheckpoint)
		}
	}
	retired, present, err := decodeRunContinuityCheckpoint(record.ContinuityCheckpoint)
	if err != nil || !present || retired.ExecutionGeneration != 1 || continuityAssignedTargets(record.ContinuityCheckpoint)["gen-a:9091"] != true {
		t.Errorf("the retired checkpoint lost what terminal readers need: %+v, %v", retired, err)
	}
	// A second stop of the finished run changes nothing.
	_ = runner.StopTest(id)
	if again, err := store.GetTest(id); err != nil || again.ContinuityCheckpoint != record.ContinuityCheckpoint {
		t.Errorf("a repeated stop changed the retired checkpoint: %v", err)
	}
}

// HA-16 (review): a terminal run whose column holds a failed-closed
// evacuation journal keeps its topology, fenced source and failover record
// for every post-terminal reader, and loses the sealed tokens and adoption
// intents of the checkpoints it nests.
func TestRetiredEvacuationJournalKeepsWhatTerminalReadersNeed(t *testing.T) {
	at := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	checkpoint := func(generation uint64, target, token string) runContinuityCheckpoint {
		return runContinuityCheckpoint{
			Version: runContinuityCheckpointVersion, ExecutionGeneration: generation, ExecutionLeaseOwnerID: "controller/epoch",
			RunSupervisionToken: keywrap.WrappedKey{Ciphertext: token},
			Shards:              map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: target, VUsers: 3}}},
			StoppedTargets:      []string{target},
			ArmedAt:             at,
			PendingAdoptions:    []runAdoptionIntent{{Generation: generation + 1, OwnerID: "next", Token: keywrap.WrappedKey{Ciphertext: token + "-intent"}, PreparedAt: at}},
		}
	}
	prior := checkpoint(3, "gen-a:9091", "cHJpb3I")
	prior.PinnedSecretCiphertext, prior.PinnedSecretKey = "cGlubmVk", &keywrap.WrappedKey{Ciphertext: "a2V5"}
	prior.Failovers = []RunFailover{{PriorGeneration: 2, Generation: 3, AdoptedAt: at, GapSeconds: 4, AdoptedGenerators: 1}}
	rollForward := checkpoint(4, "gen-r:9091", "Zm9yd2FyZA")
	restart := checkpoint(5, "gen-s:9091", "cmVzdGFydA")
	journal := runEvacuationCheckpoint{
		Version: runEvacuationRestartCheckpointVersion, TestID: "run", Source: "gen-a:9091", Generation: 4, OwnerID: "controller-c/epoch-4",
		PreparedAt: at, Phase: runEvacuationPhaseStaged, SourceFencedAt: at.Add(time.Second), CommittingAt: at.Add(2 * time.Second),
		BeforeShards: map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-a:9091", VUsers: 3}}},
		NextShards:   map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-r:9091", VUsers: 3}}},
		Prior:        prior, RollForwardGeneration: 4, RollForwardCheckpoint: &rollForward, RestartGeneration: 5, RestartCheckpoint: &restart,
	}
	encoded, err := json.Marshal(journal)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(encoded)
	// The keys the storage layer reads are this struct's.
	for _, key := range []string{`"source"`, `"prior"`, `"roll_forward_checkpoint"`, `"restart_checkpoint"`} {
		if !strings.Contains(raw, key) {
			t.Fatalf("runEvacuationCheckpoint no longer encodes %s; update storage.RetireRunContinuityCheckpointJSON", key)
		}
	}
	retired, changed := storage.RetireRunContinuityCheckpointJSON(raw)
	if !changed {
		t.Fatal("the journal was not retired")
	}
	for _, secret := range []string{"cHJpb3I", "Zm9yd2FyZA", "cmVzdGFydA", "-intent"} {
		if strings.Contains(retired, secret) {
			t.Errorf("the retired journal still holds a sealed token (%s)", secret)
		}
	}
	var decoded runEvacuationCheckpoint
	if err := json.Unmarshal([]byte(retired), &decoded); err != nil {
		t.Fatal(err)
	}
	for name, nested := range map[string]*runContinuityCheckpoint{"prior": &decoded.Prior, "roll-forward": decoded.RollForwardCheckpoint, "restart": decoded.RestartCheckpoint} {
		if nested == nil || nested.RunSupervisionToken.Ciphertext != "" || nested.PendingAdoptions != nil || nested.StoppedTargets != nil || len(nested.Shards["g"]) != 1 || nested.Shards["g"][0].VUsers != 3 {
			t.Errorf("%s checkpoint after retirement = %+v", name, nested)
		}
	}
	// The archive retry's participants and fenced source, the interrupted
	// evacuation's detection, and the hydrated failover record are unchanged.
	if got, want := continuityAssignedTargets(retired), continuityAssignedTargets(raw); !maps.Equal(got, want) || len(got) == 0 {
		t.Errorf("archive retry participants = %v, want %v", got, want)
	}
	if fencedEvacuationGuardSource(retired) != fencedEvacuationGuardSource(raw) || fencedEvacuationGuardSource(retired) != "gen-a:9091" {
		t.Errorf("fenced source = %q, want gen-a:9091", fencedEvacuationGuardSource(retired))
	}
	if !interruptedRunEvacuation(retired) {
		t.Error("the retired journal no longer reads as an evacuation journal")
	}
	test := &ManagedTest{ID: "run", Status: "FAILED"}
	setContinuityCheckpointLocked(test, retired)
	if len(test.continuityFailovers) != 1 || test.continuityFailovers[0].GapSeconds != 4 {
		t.Errorf("hydrated failovers = %+v", test.continuityFailovers)
	}
	// A support bundle opens the pinned secrets from the journal's prior.
	if decoded.Prior.PinnedSecretCiphertext != "cGlubmVk" || decoded.Prior.PinnedSecretKey == nil || decoded.Prior.Version != runContinuityCheckpointVersion {
		t.Errorf("the prior checkpoint's pinned secrets were dropped: %+v", decoded.Prior)
	}
}
