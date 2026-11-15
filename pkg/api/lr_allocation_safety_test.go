package api

import (
	"context"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"testing"
	"time"
)

func TestLRAllocationRejectsOlderGeneratorsAndResharding(t *testing.T) {
	for _, p := range []dsl.Parameter{{Selection: "unique", AutoAllocate: true}, {Selection: "unique", BlockSize: 2, Update: "once"}} {
		g := TestGroup{script: &dsl.Script{Protocol: "http", Parameters: []dsl.Parameter{p}}}
		required := groupRequiredRuntimeFeature(g)
		if required == "" || protocol.RuntimeFeaturesSatisfy(nil, required) {
			t.Fatal("older generator accepted new allocation contract")
		}
		if !protocol.RuntimeFeaturesSatisfy([]string{dsl.FeatureLRFidelityV1}, required) {
			t.Fatal("current generator rejected")
		}
		if allowed, _ := groupAllowsGeneratorLossReshard(g); allowed {
			t.Fatal("failover would lose frozen allocation state")
		}
	}
}

func TestDistributedAllocationOffsetsPreserveScenarioPopulation(t *testing.T) {
	left, right := &startupAssignmentFakeClient{}, &startupAssignmentFakeClient{}
	plans := []distributedTargetAssignmentPlan{
		{target: "later", client: right, shards: []GeneratorShardSummary{{ShardOrdinal: 9, VUsers: 2, VUserIDOffset: 9000000}}},
		{target: "earlier", client: left, shards: []GeneratorShardSummary{{ShardOrdinal: 3, VUsers: 1, VUserIDOffset: 3000000}}},
	}
	b := newDistributedExecutionBackend(nil, time.Second, nil)
	results := b.assignDistributedGroupTargets(context.Background(), plans, generatorrpc.Script{}, generatorrpc.Assignment{ParameterPopulation: 7, ParameterOffset: 4}, "script", nil, nil)
	for _, result := range results {
		if result.err != nil {
			t.Fatal(result.err)
		}
	}
	if left.assignments[0].ParameterOffset != 4 || right.assignments[0].ParameterOffset != 5 {
		t.Fatalf("offsets left=%d right=%d", left.assignments[0].ParameterOffset, right.assignments[0].ParameterOffset)
	}
	if left.assignments[0].ParameterPopulation != 7 || right.assignments[0].ParameterPopulation != 7 {
		t.Fatal("global population was reduced to a shard/group size")
	}
}

func TestShardParameterRangesFollowPlannedPeak(t *testing.T) {
	peak := []GeneratorShardSummary{
		{Target: "a", VUsers: 5},
		{Target: "b", VUsers: 3},
		{Target: "c", VUsers: 4},
	}
	active := []GeneratorShardSummary{
		{Target: "a", ShardOrdinal: 0, VUsers: 1},
		{Target: "b", ShardOrdinal: 1, VUsers: 0},
		{Target: "c", ShardOrdinal: 2, VUsers: 2},
	}

	gotDefault := assignShardParameterRanges(active, peak, engine.ParameterAllocation{})
	wantDefault := [][3]uint32{{0, 12, 5}, {5, 12, 3}, {8, 12, 4}}
	for i, want := range wantDefault {
		if gotDefault[i].ParameterOffset != want[0] || gotDefault[i].ParameterPopulation != want[1] || gotDefault[i].ParameterSpan != want[2] {
			t.Fatalf("default shard %d = (offset=%d, pop=%d, span=%d), want %v", i, gotDefault[i].ParameterOffset, gotDefault[i].ParameterPopulation, gotDefault[i].ParameterSpan, want)
		}
		if active[i].ParameterOffset != 0 || active[i].ParameterPopulation != 0 || active[i].ParameterSpan != 0 {
			t.Fatalf("active slice was mutated at index %d: %+v", i, active[i])
		}
	}

	gotCohort := assignShardParameterRanges(active, peak, engine.ParameterAllocation{Population: 20, Offset: 6})
	wantCohort := [][3]uint32{{6, 20, 5}, {11, 20, 3}, {14, 20, 4}}
	for i, want := range wantCohort {
		if gotCohort[i].ParameterOffset != want[0] || gotCohort[i].ParameterPopulation != want[1] || gotCohort[i].ParameterSpan != want[2] {
			t.Fatalf("cohort shard %d = (offset=%d, pop=%d, span=%d), want %v", i, gotCohort[i].ParameterOffset, gotCohort[i].ParameterPopulation, gotCohort[i].ParameterSpan, want)
		}
		if active[i].ParameterOffset != 0 || active[i].ParameterPopulation != 0 || active[i].ParameterSpan != 0 {
			t.Fatalf("active slice was mutated during cohort assignment at index %d: %+v", i, active[i])
		}
	}

	activeExceeded := append([]GeneratorShardSummary(nil), active...)
	activeExceeded[0].VUsers = 7
	gotExceeded := assignShardParameterRanges(activeExceeded, peak, engine.ParameterAllocation{})
	wantExceeded := [][3]uint32{{0, 14, 7}, {7, 14, 3}, {10, 14, 4}}
	for i, want := range wantExceeded {
		if gotExceeded[i].ParameterOffset != want[0] || gotExceeded[i].ParameterPopulation != want[1] || gotExceeded[i].ParameterSpan != want[2] {
			t.Fatalf("exceeded shard %d = (offset=%d, pop=%d, span=%d), want %v", i, gotExceeded[i].ParameterOffset, gotExceeded[i].ParameterPopulation, gotExceeded[i].ParameterSpan, want)
		}
	}
}

func TestDistributedAssignmentUsesStoredShardParameterRange(t *testing.T) {
	client := &startupAssignmentFakeClient{}
	plans := []distributedTargetAssignmentPlan{
		{target: "only", client: client, shards: []GeneratorShardSummary{{ShardOrdinal: 1, VUsers: 1, ParameterOffset: 5, ParameterPopulation: 12}}},
	}
	b := newDistributedExecutionBackend(nil, time.Second, nil)
	results := b.assignDistributedGroupTargets(context.Background(), plans, generatorrpc.Script{}, generatorrpc.Assignment{}, "script", nil, nil)
	for _, result := range results {
		if result.err != nil {
			t.Fatal(result.err)
		}
	}
	if len(client.assignments) != 1 || client.assignments[0].ParameterOffset != 5 || client.assignments[0].ParameterPopulation != 12 {
		t.Fatalf("recorded assignments = %+v, want ParameterOffset=5 ParameterPopulation=12", client.assignments)
	}
}

func TestPreserveShardCoordinatesKeepsParameterRange(t *testing.T) {
	out, err := preserveShardCoordinatesByTarget(
		[]GeneratorShardSummary{{Target: "a", VUsers: 9}},
		[]GeneratorShardSummary{{Target: "a", ShardOrdinal: 1, ShardCount: 2, VUserIDOffset: 99, ParameterOffset: 5, ParameterPopulation: 12, ParameterSpan: 4}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].VUsers != 9 || out[0].ParameterOffset != 5 || out[0].ParameterPopulation != 12 || out[0].ParameterSpan != 4 {
		t.Fatalf("preserved shard = %+v, want VUsers=9 ParameterOffset=5 ParameterPopulation=12 ParameterSpan=4", out)
	}
}

func TestScaleSpansPreventOrdinalOverlapWhenLiveCapacityShifts(t *testing.T) {
	shards := []GeneratorShardSummary{
		{Group: "buyers", Target: "gen-a", ShardOrdinal: 0, ShardCount: 3, ParameterOffset: 0, ParameterPopulation: 12, ParameterSpan: 5},
		{Group: "buyers", Target: "gen-b", ShardOrdinal: 1, ShardCount: 3, ParameterOffset: 5, ParameterPopulation: 12, ParameterSpan: 3},
		{Group: "buyers", Target: "gen-c", ShardOrdinal: 2, ShardCount: 3, ParameterOffset: 8, ParameterPopulation: 12, ParameterSpan: 4},
	}
	shiftedLoads := map[string]generatorLoadSnapshot{
		"gen-a": {Target: "gen-a", AvailableCapacity: 6},
		"gen-b": {Target: "gen-b", AvailableCapacity: 6},
		"gen-c": {Target: "gen-c", AvailableCapacity: 6},
	}

	// Scaling to planned peak (12) on equal live capacities [6,6,6] must cap gen-b at 3 and spill onto gen-a/gen-c.
	bounded, spans, enforced := capScaleLoadsByShardSpan(shards, shiftedLoads, 12)
	if !enforced {
		t.Fatal("expected span cap to be enforced at planned peak")
	}
	scaled := capacityWeightedShardsForGroupIncludingZero(TestGroup{Name: "buyers", VUsers: 12}, []string{"gen-a", "gen-b", "gen-c"}, bounded, "")
	if len(scaled) != 3 {
		t.Fatalf("scaled shards = %+v, want 3 shards", scaled)
	}
	scaled, err := preserveShardCoordinatesByTarget(scaled, shards)
	if err != nil {
		t.Fatal(err)
	}
	for _, shard := range scaled {
		if shard.VUsers > spans[shard.Target] {
			t.Fatalf("shard %s VUsers=%d exceeded planned span=%d (would overlap ordinals)", shard.Target, shard.VUsers, spans[shard.Target])
		}
	}

	// Scaling below peak when live capacity shifted heavily to gen-b ([5,10,5], target=10):
	// gen-b must stay <= 3 so [4,3,3] / [5,3,2] never overlaps gen-c.
	heavyBLoads := map[string]generatorLoadSnapshot{
		"gen-a": {Target: "gen-a", AvailableCapacity: 5},
		"gen-b": {Target: "gen-b", AvailableCapacity: 10},
		"gen-c": {Target: "gen-c", AvailableCapacity: 5},
	}
	boundedSub, spansSub, enforcedSub := capScaleLoadsByShardSpan(shards, heavyBLoads, 10)
	if !enforcedSub {
		t.Fatal("expected span cap to be enforced below planned peak")
	}
	subScaled := capacityWeightedShardsForGroupIncludingZero(TestGroup{Name: "buyers", VUsers: 10}, []string{"gen-a", "gen-b", "gen-c"}, boundedSub, "")
	if len(subScaled) != 3 {
		t.Fatalf("sub-peak scaled shards = %+v, want 3 shards", subScaled)
	}
	for _, shard := range subScaled {
		if shard.VUsers > spansSub[shard.Target] {
			t.Fatalf("sub-peak shard %s VUsers=%d exceeded planned span=%d", shard.Target, shard.VUsers, spansSub[shard.Target])
		}
	}

	// When gen-a drops below its planned span and total remaining span-capped capacity is insufficient, refuse rather than overlap.
	insufficientLoads := map[string]generatorLoadSnapshot{
		"gen-a": {Target: "gen-a", AvailableCapacity: 4},
		"gen-b": {Target: "gen-b", AvailableCapacity: 10},
		"gen-c": {Target: "gen-c", AvailableCapacity: 4},
	}
	boundedShort, _, enforcedShort := capScaleLoadsByShardSpan(shards, insufficientLoads, 12)
	if !enforcedShort {
		t.Fatal("expected span cap when gen-a capacity dropped")
	}
	if impossible := capacityWeightedShardsForGroupIncludingZero(TestGroup{Name: "buyers", VUsers: 12}, []string{"gen-a", "gen-b", "gen-c"}, boundedShort, ""); len(impossible) != 0 {
		t.Fatalf("expected nil placement when span-capped capacity totals 11 < 12, got %+v", impossible)
	}

	// Scaling above planned peak (15 > 12) leaves live capacity uncapped (Open Decision 6).
	_, _, overPeakEnforced := capScaleLoadsByShardSpan(shards, heavyBLoads, 15)
	if overPeakEnforced {
		t.Fatal("did not expect span cap above planned peak")
	}

	// Legacy shards lacking ParameterSpan infer spans from sorted ParameterOffset / ParameterPopulation.
	legacyShards := []GeneratorShardSummary{
		{Group: "buyers", Target: "gen-a", ShardOrdinal: 0, ParameterOffset: 0, ParameterPopulation: 12},
		{Group: "buyers", Target: "gen-b", ShardOrdinal: 1, ParameterOffset: 5, ParameterPopulation: 12},
		{Group: "buyers", Target: "gen-c", ShardOrdinal: 2, ParameterOffset: 8, ParameterPopulation: 12},
	}
	_, legacySpans, legacyEnforced := capScaleLoadsByShardSpan(legacyShards, shiftedLoads, 12)
	if !legacyEnforced || legacySpans["gen-a"] != 5 || legacySpans["gen-b"] != 3 || legacySpans["gen-c"] != 4 {
		t.Fatalf("legacy inferred spans = %v (enforced=%v), want map[gen-a:5 gen-b:3 gen-c:4]", legacySpans, legacyEnforced)
	}
}
