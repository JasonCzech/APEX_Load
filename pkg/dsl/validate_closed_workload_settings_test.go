package dsl

import (
	"reflect"
	"testing"
)

func TestClosedWorkloadIgnoredSettingsNamesOpenOnlyFields(t *testing.T) {
	closed := ScriptConfig{}
	closed.Pacing.Type = "tps"
	closed.Pacing.TPS = 10
	closed.Pacing.ArrivalProcess = "poisson"
	closed.RunLogic.MaxInFlight = 5
	got := ClosedWorkloadIgnoredSettings(closed)
	want := []string{"config.pacing.arrival_process", "config.run_logic.max_in_flight"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ignored = %v, want %v", got, want)
	}
	if issues := ValidateWorkloadSettingsIssues(closed.RunLogic, closed.Pacing); len(issues) != 0 {
		t.Fatalf("closed workload leftovers must stay valid, got issues %v", issues)
	}

	gamma := closed
	gamma.Pacing.ArrivalProcess = "gamma"
	gamma.Pacing.Burstiness = 2
	gamma.Pacing.RateStages = []PacingRateStage{{DurationSeconds: 10, TargetTPS: 5}}
	gamma.RunLogic.MaxInFlight = 0
	got = ClosedWorkloadIgnoredSettings(gamma)
	want = []string{"config.pacing.arrival_process", "config.pacing.burstiness", "config.pacing.rate_stages"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("gamma ignored = %v, want %v", got, want)
	}

	open := closed
	open.RunLogic.WorkloadModel = "open"
	if got := ClosedWorkloadIgnoredSettings(open); len(got) != 0 {
		t.Fatalf("open workload ignored = %v, want none", got)
	}
	uniform := ScriptConfig{}
	uniform.Pacing.ArrivalProcess = "uniform"
	seed := int64(7)
	uniform.Pacing.Seed = &seed
	if got := ClosedWorkloadIgnoredSettings(uniform); len(got) != 0 {
		t.Fatalf("uniform arrival and seed ignored = %v, want none", got)
	}
}
