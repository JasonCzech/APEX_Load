package api

import (
	"errors"
	"strings"
	"testing"
)

// A load zone with no generators must be named in the advisory and in the
// start refusal, and the advisory's counts must agree with that refusal
// (local certification test T35 found "recommends 1 but only 1 are
// currently available" with no zone named).
func TestCapacityAdvisoryNamesLoadZoneWithNoGenerators(t *testing.T) {
	specs := []generatorTargetSpec{
		{Address: "gen-1:9091", Region: "east"}, {Address: "gen-2:9092", Region: "east"},
		{Address: "gen-3:9093", Region: "west"}, {Address: "gen-4:9094", Region: "west"},
	}
	base := &CapacityAdvisory{TotalVUsers: 4, RecommendedGenerators: 1, AvailableGenerators: 4, ConfiguredAvailableGenerators: 4}
	assignment := &GeneratorAssignmentSettings{Mode: generatorAssignmentModeLoadZoneWeighted, LoadZoneWeights: map[string]int{"north": 100}}

	advisory := adjustCapacityAdvisoryForAssignment(base, assignment, specs)
	if advisory == nil || !advisory.RequiresOverride {
		t.Fatalf("advisory = %+v, want RequiresOverride", advisory)
	}
	if advisory.AvailableGenerators != 0 {
		t.Fatalf("available = %d, want 0", advisory.AvailableGenerators)
	}
	if advisory.ShortfallGenerators != base.ShortfallGenerators {
		t.Fatalf("shortfall changed to %d: earlier capacity approvals compare it", advisory.ShortfallGenerators)
	}
	if !strings.Contains(strings.Join(advisory.Warnings, " "), "load zone north") {
		t.Fatalf("warnings %q do not name load zone north", advisory.Warnings)
	}
	if base.AvailableGenerators != 4 {
		t.Fatalf("the input advisory was mutated: %+v", base)
	}

	err := buildCapacityShortfallStartError("t-1", advisory, StartTestOptions{})
	var shortfall *CapacityShortfallError
	if !errors.As(err, &shortfall) {
		t.Fatalf("start error = %v, want *CapacityShortfallError", err)
	}
	if msg := shortfall.Error(); !strings.Contains(msg, "north") || !strings.Contains(msg, "none that this test can use") {
		t.Fatalf("start refusal %q must name the zone and say no usable generator is available", msg)
	}
}

// A zone that has generators keeps the existing shortfall arithmetic.
func TestCapacityAdvisoryKeepsCountsForPopulatedLoadZone(t *testing.T) {
	specs := []generatorTargetSpec{{Address: "gen-1:9091", Region: "east"}, {Address: "gen-3:9093", Region: "west"}}
	base := &CapacityAdvisory{TotalVUsers: 4, RecommendedGenerators: 1, AvailableGenerators: 2, ConfiguredAvailableGenerators: 2}
	assignment := &GeneratorAssignmentSettings{Mode: generatorAssignmentModeLoadZoneWeighted, LoadZoneWeights: map[string]int{"east": 70, "west": 30}}

	advisory := adjustCapacityAdvisoryForAssignment(base, assignment, specs)
	if advisory.RequiresOverride || advisory.AvailableGenerators != 2 {
		t.Fatalf("advisory = %+v, want no override and 2 available", advisory)
	}
}
