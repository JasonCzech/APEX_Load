package rca

import (
	"slices"
	"testing"
	"time"
)

func TestAssessValidityNotesSharedGeneratorWhenSaturated(t *testing.T) {
	start := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	intervals := make([]ValidityInterval, 4)
	samples := make([]GeneratorSample, 0, 8)
	for i := range intervals {
		ivStart := start.Add(time.Duration(i) * time.Second)
		ivEnd := ivStart.Add(time.Second)
		dropped := int64(0)
		results := int64(100)
		intervals[i] = ValidityInterval{
			Start:          ivStart,
			End:            ivEnd,
			Attempts:       100,
			Results:        &results,
			DroppedResults: &dropped,
		}
		samples = append(samples, GeneratorSample{
			Generator:       "gen-shared",
			At:              ivEnd,
			CPUPct:          94,
			CoScheduledRuns: 3,
		})
	}
	v := AssessValidity(ValidityInput{
		ArrivalModel:              ArrivalClosed,
		Intervals:                 intervals,
		Generators:                []string{"gen-shared"},
		Samples:                   samples,
		GeneratorIdentityRecorded: true,
	}, DefaultValidityRules)

	if v.Verdict != ValiditySuspect {
		t.Fatalf("Verdict = %q, want suspect", v.Verdict)
	}
	if !slices.Contains(v.Limitations, LimitationSharedGenerator) {
		t.Fatalf("Limitations = %v, want %q when co-scheduled runs saturate generator", v.Limitations, LimitationSharedGenerator)
	}
	foundAdvisory := false
	for _, w := range v.Windows {
		for _, f := range w.Findings {
			if f.Rule == RuleGeneratorSharedWithOtherRuns && f.Generator == "gen-shared" && f.Value == 3 {
				foundAdvisory = true
			}
		}
	}
	if !foundAdvisory {
		t.Fatalf("expected %q advisory finding on gen-shared, windows=%+v", RuleGeneratorSharedWithOtherRuns, v.Windows)
	}
}
