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
	wantDefault := [][2]uint32{{0, 12}, {5, 12}, {8, 12}}
	for i, want := range wantDefault {
		if gotDefault[i].ParameterOffset != want[0] || gotDefault[i].ParameterPopulation != want[1] {
			t.Fatalf("default shard %d = (offset=%d, pop=%d), want %v", i, gotDefault[i].ParameterOffset, gotDefault[i].ParameterPopulation, want)
		}
		if active[i].ParameterOffset != 0 || active[i].ParameterPopulation != 0 {
			t.Fatalf("active slice was mutated at index %d: %+v", i, active[i])
		}
	}

	gotCohort := assignShardParameterRanges(active, peak, engine.ParameterAllocation{Population: 20, Offset: 6})
	wantCohort := [][2]uint32{{6, 20}, {11, 20}, {14, 20}}
	for i, want := range wantCohort {
		if gotCohort[i].ParameterOffset != want[0] || gotCohort[i].ParameterPopulation != want[1] {
			t.Fatalf("cohort shard %d = (offset=%d, pop=%d), want %v", i, gotCohort[i].ParameterOffset, gotCohort[i].ParameterPopulation, want)
		}
		if active[i].ParameterOffset != 0 || active[i].ParameterPopulation != 0 {
			t.Fatalf("active slice was mutated during cohort assignment at index %d: %+v", i, active[i])
		}
	}

	activeExceeded := append([]GeneratorShardSummary(nil), active...)
	activeExceeded[0].VUsers = 7
	gotExceeded := assignShardParameterRanges(activeExceeded, peak, engine.ParameterAllocation{})
	wantExceeded := [][2]uint32{{0, 14}, {7, 14}, {10, 14}}
	for i, want := range wantExceeded {
		if gotExceeded[i].ParameterOffset != want[0] || gotExceeded[i].ParameterPopulation != want[1] {
			t.Fatalf("exceeded shard %d = (offset=%d, pop=%d), want %v", i, gotExceeded[i].ParameterOffset, gotExceeded[i].ParameterPopulation, want)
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
		[]GeneratorShardSummary{{Target: "a", ShardOrdinal: 1, ShardCount: 2, VUserIDOffset: 99, ParameterOffset: 5, ParameterPopulation: 12}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].VUsers != 9 || out[0].ParameterOffset != 5 || out[0].ParameterPopulation != 12 {
		t.Fatalf("preserved shard = %+v, want VUsers=9 ParameterOffset=5 ParameterPopulation=12", out)
	}
}
