package api

import (
	"encoding/json"
	"maps"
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
