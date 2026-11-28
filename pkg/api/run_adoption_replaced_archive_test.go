package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
)

// HA-17 after a controller failover: a generator an evacuation fenced and
// replaced is a checkpoint archive target. When the successor cannot redial
// it (it died), adoption must still treat it as replaced, so the run's
// final archive does not require it, and must keep it in the next checkpoint,
// so a second failover still knows. A generator that holds an assignment
// stays a required participant.
func TestAdoptionKeepsUndialableRetiredArchiveTargetReplaced(t *testing.T) {
	runner, store, _ := newAdoptionTestRunner(t)
	backend := newDistributedExecutionBackend([]string{"gen-a:9091"}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
		if target == "dead:9091" {
			return nil, errors.New("connection refused: generator was lost")
		}
		return &adoptionFakeClient{outcome: pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ALREADY_COMPLETED}, nil
	})
	runner.execution = backend
	test := storedContinueRun(t, runner, store, "retired-archive-unreachable", "continue")
	checkpoint, _, err := decodeRunContinuityCheckpoint(test.continuityCheckpoint)
	if err != nil {
		t.Fatal(err)
	}
	// gen-a holds the run's assignment; dead and retired were evacuated
	// earlier. gen-a is listed too, as a restart's reused target would be.
	checkpoint.ArchiveTargets = []string{"dead:9091", "gen-a:9091", "retired:9091"}
	encoded, _ := json.Marshal(checkpoint)
	setStoredAdoptionTestCheckpoint(t, runner, store, test, string(encoded))
	runner.tests[test.ID] = test
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatal(err)
	}
	defer backend.closeRemoteResources(runner, test)
	runner.mu.RLock()
	installed := test.adoptedResume != nil && test.adoptedResume.finishStatus == ""
	replaced := replacedArchiveSourcesLocked(test)
	_, retainedRetired := test.remoteArchiveClientsByTarget["retired:9091"]
	_, activeA := test.remoteClientsByTarget["gen-a:9091"]
	raw := test.continuityCheckpoint
	runner.mu.RUnlock()
	if !installed {
		t.Fatalf("run was not installed under the new term: %+v", test.adoptedResume)
	}
	if !replaced["dead:9091"] {
		t.Fatalf("undialable retired archive target is not treated as replaced: %v", replaced)
	}
	// Control: the dialable retired target keeps its transport (its evidence
	// is collected) and the assigned generator stays required.
	if !retainedRetired || !replaced["retired:9091"] {
		t.Fatalf("dialable retired archive target: retained=%v replaced=%v", retainedRetired, replaced)
	}
	if !activeA || replaced["gen-a:9091"] {
		t.Fatalf("assigned generator gen-a must stay a required participant: active=%v replaced=%v", activeA, replaced)
	}
	rearmed, _, err := decodeRunContinuityCheckpoint(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(rearmed.ArchiveTargets, "dead:9091") || !slices.Contains(rearmed.ArchiveTargets, "retired:9091") {
		t.Fatalf("re-armed checkpoint dropped a retired archive target: %v", rearmed.ArchiveTargets)
	}
	if rearmed.ExecutionGeneration <= checkpoint.ExecutionGeneration {
		t.Fatalf("checkpoint was not re-armed under the new term: %d <= %d", rearmed.ExecutionGeneration, checkpoint.ExecutionGeneration)
	}
}

func TestUnreachableRetiredArchiveTargets(t *testing.T) {
	checkpoint := runContinuityCheckpoint{
		Shards:         map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "assigned"}}},
		ArchiveTargets: []string{"dead", "assigned", "participant", "retained", " dead ", ""},
	}
	got := unreachableRetiredArchiveTargets(checkpoint,
		map[string]generatorClient{"participant": nil},
		map[string]generatorClient{"retained": &adoptionFakeClient{}})
	if !slices.Equal(got, []string{"dead"}) {
		t.Fatalf("unreachable retired archive targets = %v, want [dead]", got)
	}
}
