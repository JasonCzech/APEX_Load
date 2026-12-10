package api

import (
	"testing"
	"time"
)

// round15AbsentRestartJournal is a restart's journal whose source, the old
// replacement gen-3, was proven absent (SourceAbsentAt, never fenced), with
// the share moving to gen-4.
func round15AbsentRestartJournal(t *testing.T, now time.Time, phase string) (runEvacuationCheckpoint, string) {
	t.Helper()
	guard := runEvacuationCheckpoint{
		Version: runEvacuationRestartCheckpointVersion, TestID: "durable-run", Source: "gen-3", Generation: 7, OwnerID: "old",
		PreparedAt: now, Phase: phase, SourceAbsentAt: now, CommittingAt: now,
		BeforeShards: round14Shards("gen-3"),
		Prior:        runContinuityCheckpoint{Version: runContinuityCheckpointVersion, Shards: round14Shards("gen-3")},
		NextShards:   round14Shards("gen-4"),
	}
	return guard, round14Encode(t, guard)
}

// A successor that restarts the share again from a restart's journal whose
// source was proven absent retires that source: a ledger older than the
// journal no longer requires it for the rest of the run. Before round 15
// only a fenced source was retired, so the absent one stayed required and
// coverage was understated. (Review round 15, L3.)
func TestAbsentRestartSourceIsRetiredOnRestore(t *testing.T) {
	now := time.Now()
	for _, phase := range []string{runEvacuationPhaseReplacementCommitting, runEvacuationPhaseReplacementRestarting} {
		guard, raw := round15AbsentRestartJournal(t, now, phase)
		planned := runEvacuationRestartCheckpoint(guard, "gen-4")
		topology := newAdoptedSourceTopology(planned, raw)
		if !topology.retired["gen-3"] || topology.assigned["gen-3"] {
			t.Fatalf("%s: retired %v assigned %v; want gen-3 retired, not assigned", phase, topology.retired, topology.assigned)
		}
		ledger := &telemetrySourceLedger{}
		ledger.assign("gen-3", now.Add(-time.Hour))
		ledger.reconcileAdoptedTopology(topology, now)
		_, requirements, _ := ledger.coverageSnapshot()
		if r := requirements["gen-3"]; r.retiredAtMs != now.UnixMilli() || !r.evacuated {
			t.Fatalf("%s: gen-3 requirement after the restore %+v; want retired at the restore", phase, r)
		}
	}
}

// The absent source is retired only where the adopted topology does not
// assign it (a successor that rolls the restart back adopts its prior
// topology, which does), and the collection retry's view is unchanged:
// continuityParticipants still reports only a fenced source, so the absent
// source keeps its assignment there. A fenced restart source is retired as
// before. (Review round 15, L3.)
func TestAbsentRestartSourceRetirementEdges(t *testing.T) {
	now := time.Now()
	guard, raw := round15AbsentRestartJournal(t, now, runEvacuationPhaseReplacementCommitting)
	if topology := newAdoptedSourceTopology(guard.Prior, raw); topology.retired["gen-3"] {
		t.Fatalf("a rollback that assigns gen-3 retired it: %v", topology.retired)
	}
	if participants, fenced := continuityParticipants(raw); fenced != "" || !participants["gen-3"] {
		t.Fatalf("continuityParticipants = %v, %q; want gen-3 a participant and nothing fenced", participants, fenced)
	}
	if assigned := continuityAssignedTargets(raw); !assigned["gen-3"] {
		t.Fatalf("the collection retry's assigned targets %v lost gen-3", assigned)
	}
	if source := absentRestartSource(round14Encode(t, runContinuityCheckpoint{Version: runContinuityCheckpointVersion, Shards: round14Shards("gen-4")})); source != "" {
		t.Fatalf("an armed checkpoint has an absent restart source %q", source)
	}
	guard.SourceFencedAt = now
	fencedRaw := round14Encode(t, guard)
	if source := absentRestartSource(fencedRaw); source != "" {
		t.Fatalf("a fenced restart source counted as absent: %q", source)
	}
	if topology := newAdoptedSourceTopology(runEvacuationRestartCheckpoint(guard, "gen-4"), fencedRaw); !topology.retired["gen-3"] {
		t.Fatalf("a fenced restart source was not retired: %v", topology.retired)
	}
}
