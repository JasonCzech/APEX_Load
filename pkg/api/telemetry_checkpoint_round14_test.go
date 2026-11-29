package api

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func round14Shards(targets ...string) map[string][]GeneratorShardSummary {
	out := map[string][]GeneratorShardSummary{}
	for _, target := range targets {
		out["checkout"] = append(out["checkout"], GeneratorShardSummary{Group: "checkout", Target: target, VUsers: 1})
	}
	return out
}

func round14Encode(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// round14Restore checkpoints a ledger prepared by setup and restores it as a
// successor adopting candidate would.
func round14Restore(t *testing.T, setup func(ledger *telemetrySourceLedger, start time.Time), topology *adoptedSourceTopology) (*telemetrySourceLedger, time.Time, time.Time) {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "controller.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	test := checkpointTestRun()
	test.executionGeneration = 0
	if err := store.SaveTest(&storage.TestRecord{ID: test.ID, Name: test.ID, RefKey: test.RefKey, ProjectID: test.ProjectID, StartTime: test.CreatedAt, Status: "RUNNING", InitialProvenance: test.initialArchiveProvenance}); err != nil {
		t.Fatal(err)
	}
	durable, err := store.GetTest(test.ID)
	if err != nil {
		t.Fatal(err)
	}
	test.RefKey = durable.RefKey
	runner := &TestRunner{tests: map[string]*ManagedTest{test.ID: test}, historyStore: store}
	acceptCheckpointBatch(test, checkpointBatch(test, 1), test.CreatedAt.Add(time.Second))
	start := test.CreatedAt
	setup(telemetrySourceLedgerLocked(test), start)
	runner.persistTelemetryCheckpoint(test)
	successor := checkpointTestRun()
	successor.RefKey = durable.RefKey
	successor.executionGeneration = 0
	// No testStore: the restore must not need to read the run's row.
	next := &TestRunner{tests: map[string]*ManagedTest{test.ID: successor}, historyStore: store}
	before := time.Now()
	next.restoreTelemetryCheckpoint(successor, 1, 0, topology)
	if !successor.telemetryCheckpointRestored {
		t.Fatal("telemetry checkpoint not restored")
	}
	return successor.telemetrySources, start, before
}

// An evacuation a successor rolls back (prepared, staged or rolling_back)
// only staged its replacement: gen-2, evacuated earlier in the run and
// listed only in the journal's next topology, never ran again. The successor
// adopts the prior topology, so gen-2 keeps its recorded evacuation and is
// not required for the rest of the run. (Review round 14, finding 1.)
func TestRolledBackEvacuationKeepsAStagedReplacementEvacuated(t *testing.T) {
	prior := runContinuityCheckpoint{Version: runContinuityCheckpointVersion, Shards: round14Shards("generator"), ArchiveTargets: []string{"gen-2"}}
	for _, phase := range []string{runEvacuationPhasePrepared, runEvacuationPhaseStaged, runEvacuationPhaseRollingBack} {
		t.Run(phase, func(t *testing.T) {
			guard := runEvacuationCheckpoint{
				Version: runEvacuationRollbackCheckpointVersion, TestID: "durable-run", Source: "generator", Generation: 7, OwnerID: "old",
				PreparedAt: time.Now(), Phase: phase, StagedTargets: []string{"gen-2"},
				BeforeShards: prior.Shards, Prior: prior, NextShards: round14Shards("gen-2"),
			}
			raw := round14Encode(t, guard)
			candidate := &runAdoptionCandidate{checkpoint: guard.Prior, continuityRecord: raw}
			restored, start, _ := round14Restore(t, func(ledger *telemetrySourceLedger, start time.Time) {
				ledger.assign("gen-2", start)
				ledger.retireEvacuated("gen-2", start.Add(time.Minute))
			}, candidate.adoptedSources())
			restored.markAdopted()
			restored.assign("generator", start.Add(5*time.Minute))
			_, requirements, _ := restored.coverageSnapshot()
			if r := requirements["gen-2"]; !r.evacuated || r.retiredAtMs != start.Add(time.Minute).UnixMilli() {
				t.Fatalf("gen-2, only staged by the rolled-back evacuation = %+v; want still evacuated at its first evacuation", r)
			}
			// The archive retry agrees: gen-2 holds no assignment in the journal.
			if continuityAssignedTargets(raw)["gen-2"] {
				t.Fatal("the archive retry counts the staged-only gen-2 as assigned")
			}
		})
	}
}

// A successor rolls a committing evacuation forward. The journal's source
// gen-3 had been evacuated before (the ledger says so) and was reused, then
// is evacuated again by this journal: it ran after its recorded evacuation,
// so it is required up to the restore, but not after (the adopted topology
// does not assign it). gen-4, evacuated earlier and reused as this
// evacuation's replacement, is required again. gen-5, evacuated and named by
// nothing, keeps its evacuation. (Review round 14, finding 1.)
func TestRolledForwardEvacuationReconcilesReusedSources(t *testing.T) {
	guard := runEvacuationCheckpoint{
		Version: runEvacuationRollForwardCheckpointVersion, TestID: "durable-run", Source: "gen-3", Generation: 7, OwnerID: "old",
		PreparedAt: time.Now(), Phase: runEvacuationPhaseReplacementCommitting, SourceFencedAt: time.Now(), CommittingAt: time.Now(),
		BeforeShards: round14Shards("generator", "gen-3"), Prior: runContinuityCheckpoint{Version: runContinuityCheckpointVersion, Shards: round14Shards("generator", "gen-3")},
		NextShards: round14Shards("generator", "gen-4"),
	}
	raw := round14Encode(t, guard)
	candidate := &runAdoptionCandidate{checkpoint: runEvacuationRollForwardCheckpoint(guard), continuityRecord: raw}
	restored, start, before := round14Restore(t, func(ledger *telemetrySourceLedger, start time.Time) {
		for _, source := range []string{"gen-3", "gen-4", "gen-5"} {
			ledger.assign(source, start)
			ledger.retireEvacuated(source, start.Add(time.Minute))
		}
	}, candidate.adoptedSources())
	_, requirements, _ := restored.coverageSnapshot()
	if r := requirements["gen-3"]; !r.evacuated || r.retiredAtMs < before.UnixMilli() || r.assignedAtMs != start.UnixMilli() {
		t.Fatalf("gen-3, reused then evacuated again = %+v; want required from its first assignment up to the restore", r)
	}
	if r := requirements["gen-4"]; r.evacuated || r.retiredAtMs != 0 {
		t.Fatalf("gen-4, reused as the replacement = %+v; want required again", r)
	}
	if r := requirements["gen-5"]; !r.evacuated || r.retiredAtMs != start.Add(time.Minute).UnixMilli() {
		t.Fatalf("gen-5, outside every topology = %+v; want still evacuated", r)
	}
}

// The predecessor recorded the replacement commit, then crashed before its
// ledger checkpoint recorded the source's evacuation. A successor that
// promotes or rolls the journal forward adopts a topology without the
// source: the source is evacuated at the restore instead of being required
// (and unknown) for the rest of the run. The same holds for an archive
// target the adopted checkpoint lists that the ledger still requires.
// (Review round 14, edge case near finding 1.)
func TestAdoptionRetiresAFencedSourceTheLedgerStillRequires(t *testing.T) {
	guard := runEvacuationCheckpoint{
		Version: runEvacuationRollForwardCheckpointVersion, TestID: "durable-run", Source: "gen-3", Generation: 7, OwnerID: "old",
		PreparedAt: time.Now(), Phase: runEvacuationPhaseReplacementCommitted, SourceFencedAt: time.Now(), CommittingAt: time.Now(), ReplacementCommittedAt: time.Now(),
		BeforeShards: round14Shards("generator", "gen-3"), Prior: runContinuityCheckpoint{Version: runContinuityCheckpointVersion, Shards: round14Shards("generator", "gen-3")},
		NextShards: round14Shards("generator", "gen-4"),
	}
	raw := round14Encode(t, guard)
	adopted := runContinuityCheckpoint{Version: runContinuityCheckpointVersion, Shards: guard.NextShards, ArchiveTargets: []string{"gen-6"}}
	candidate := &runAdoptionCandidate{checkpoint: adopted, continuityRecord: raw}
	restored, start, before := round14Restore(t, func(ledger *telemetrySourceLedger, start time.Time) {
		ledger.assign("gen-3", start)
		ledger.assign("gen-6", start)
		ledger.assign("gen-7", start)
		ledger.retire("gen-7", start.Add(time.Minute)) // its own terminal publication
	}, candidate.adoptedSources())
	_, requirements, _ := restored.coverageSnapshot()
	for _, source := range []string{"gen-3", "gen-6"} {
		if r := requirements[source]; !r.evacuated || r.retiredAtMs < before.UnixMilli() || r.assignedAtMs != start.UnixMilli() {
			t.Fatalf("%s, fenced and replaced after the checkpoint = %+v; want evacuated at the restore", source, r)
		}
	}
	if r := requirements["gen-7"]; r.evacuated || r.retiredAtMs != start.Add(time.Minute).UnixMilli() {
		t.Fatalf("gen-7, retired by its own publication = %+v; want unchanged", r)
	}
	if r := requirements["generator"]; r.evacuated || r.retiredAtMs != 0 {
		t.Fatalf("generator, still assigned = %+v; want required", r)
	}
}

// A committing evacuation the successor turns into a restart adopts the next
// topology with the missing share still on its old replacement (gen-4): it
// is required until the restart's own evacuation retires it, while gen-2,
// a retired generator the restart excludes and no topology assigns, keeps its
// evacuation. (Review round 14, finding 1.)
func TestRestartAdoptionKeepsAnExcludedRetiredGeneratorEvacuated(t *testing.T) {
	guard := runEvacuationCheckpoint{
		Version: runEvacuationRestartCheckpointVersion, TestID: "durable-run", Source: "gen-3", Generation: 7, OwnerID: "old",
		PreparedAt: time.Now(), Phase: runEvacuationPhaseReplacementCommitting, SourceFencedAt: time.Now(), CommittingAt: time.Now(),
		BeforeShards: round14Shards("generator", "gen-3"),
		Prior:        runContinuityCheckpoint{Version: runContinuityCheckpointVersion, Shards: round14Shards("generator", "gen-3"), ArchiveTargets: []string{"gen-2"}},
		NextShards:   round14Shards("generator", "gen-4"),
	}
	raw := round14Encode(t, guard)
	planned := runEvacuationRestartCheckpoint(guard, "gen-4")
	if excluded := runEvacuationRestartExcluded(guard, planned); !slices.Contains(excluded, "gen-2") {
		t.Fatalf("restart excludes %v; want the retired gen-2", excluded)
	}
	candidate := &runAdoptionCandidate{checkpoint: planned, continuityRecord: raw}
	restored, start, _ := round14Restore(t, func(ledger *telemetrySourceLedger, start time.Time) {
		ledger.assign("gen-2", start)
		ledger.retireEvacuated("gen-2", start.Add(time.Minute))
		ledger.assign("gen-4", start.Add(2*time.Minute))
	}, candidate.adoptedSources())
	_, requirements, _ := restored.coverageSnapshot()
	if r := requirements["gen-2"]; !r.evacuated || r.retiredAtMs != start.Add(time.Minute).UnixMilli() {
		t.Fatalf("gen-2, excluded by the restart = %+v; want still evacuated", r)
	}
	if r := requirements["gen-4"]; r.evacuated || r.retiredAtMs != 0 {
		t.Fatalf("gen-4, the restart's missing replacement = %+v; want required until the restart retires it", r)
	}
}

// Without a known topology every evacuated source is required up to the
// restore (it may have been reused at an unknown time), never left with a
// gap over it; a source not evacuated is unchanged. (Review round 14,
// finding 2.)
func TestRestoreWithoutTopologyIsConservative(t *testing.T) {
	restored, start, before := round14Restore(t, func(ledger *telemetrySourceLedger, start time.Time) {
		ledger.assign("gen-1", start)
		ledger.assign("gen-2", start)
		ledger.retireEvacuated("gen-2", start.Add(time.Minute))
	}, nil)
	_, requirements, _ := restored.coverageSnapshot()
	if r := requirements["gen-2"]; !r.evacuated || r.retiredAtMs < before.UnixMilli() {
		t.Fatalf("gen-2 with no topology = %+v; want required up to the restore", r)
	}
	if r := requirements["gen-1"]; r.evacuated || r.retiredAtMs != 0 || r.assignedAtMs != start.UnixMilli() {
		t.Fatalf("gen-1 with no topology = %+v; want unchanged", r)
	}
}

func TestContinuityParticipantsFollowTheJournalPhase(t *testing.T) {
	base := runEvacuationCheckpoint{
		Version: runEvacuationRollbackCheckpointVersion, Source: "src",
		BeforeShards: round14Shards("src", "a"), Prior: runContinuityCheckpoint{Shards: round14Shards("src", "a")}, NextShards: round14Shards("repl", "a"),
	}
	for _, tc := range []struct {
		name   string
		mutate func(*runEvacuationCheckpoint)
		ran    []string
		fenced string
	}{
		{"prepared", func(g *runEvacuationCheckpoint) { g.Phase = runEvacuationPhasePrepared }, []string{"a", "src"}, ""},
		{"staged", func(g *runEvacuationCheckpoint) { g.Phase = runEvacuationPhaseStaged }, []string{"a", "src"}, ""},
		{"rolling back", func(g *runEvacuationCheckpoint) { g.Phase = runEvacuationPhaseRollingBack }, []string{"a", "src"}, ""},
		{"source fenced", func(g *runEvacuationCheckpoint) {
			g.Phase, g.SourceFencedAt = runEvacuationPhaseSourceFenced, time.Now()
		}, []string{"a", "repl", "src"}, "src"},
		{"committing", func(g *runEvacuationCheckpoint) {
			g.Phase, g.SourceFencedAt, g.CommittingAt = runEvacuationPhaseReplacementCommitting, time.Now(), time.Now()
		}, []string{"a", "repl", "src"}, "src"},
		{"restarting", func(g *runEvacuationCheckpoint) {
			g.Phase, g.SourceFencedAt = runEvacuationPhaseReplacementRestarting, time.Now()
			g.RestartCheckpoint = &runContinuityCheckpoint{Shards: round14Shards("repl", "a")}
		}, []string{"a", "repl", "src"}, "src"},
		{"unknown phase", func(g *runEvacuationCheckpoint) { g.Phase = "" }, []string{"a", "repl", "src"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			guard := base
			tc.mutate(&guard)
			ran, fenced := continuityParticipants(round14Encode(t, guard))
			var targets []string
			for target := range ran {
				targets = append(targets, target)
			}
			slices.Sort(targets)
			if !slices.Equal(targets, tc.ran) || fenced != tc.fenced {
				t.Fatalf("participants = %v, fenced %q; want %v, %q", targets, fenced, tc.ran, tc.fenced)
			}
		})
	}
}
