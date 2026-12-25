package rca

import (
	"slices"
	"testing"
	"time"
)

func (r *generatorRun) provisional() ProvisionalInput {
	input := r.input()
	return ProvisionalInput{Validity: input.Validity, Detection: input.Detection, Level: input.Detection.Levels[0], Generators: r.generators}
}

// portsRunOut is a run whose load generator runs out of ports a minute before
// the checkout slows: a whole run's analysis is sure of it.
func portsRunOut() *generatorRun {
	r := newGeneratorRun(1, 1200, "gen-1")
	r.use("gen-1", "ephemeral_port_pct", step(40, 95, 1140), setPorts)
	return r
}

func TestProvisionalConfidenceIsNeverMoreThanLow(t *testing.T) {
	r := portsRunOut()
	if h := hypothesisFor(r.analyze().Hypotheses, "load_generator"); h == nil || h.Confidence != ConfidenceHigh {
		t.Fatalf("the fixture no longer earns high confidence: %+v", h)
	}
	got := AnalyzeProvisional(r.provisional(), DefaultParams, NewBudgeter(DefaultBudget, nil, nil))
	if got.Skipped != "" || len(got.Changes) == 0 || hypothesisFor(got.Hypotheses, "load_generator") == nil {
		t.Fatalf("%+v", got)
	}
	for _, h := range got.Hypotheses {
		if h.Confidence != ConfidenceLow || h.Probability != nil || !slices.Contains(h.ConfidenceReasons, ReasonProvisional) {
			t.Errorf("%s: %s %v %q", h.Signature, h.Confidence, h.Probability, h.ConfidenceReasons)
		}
	}
	if got.Validity.Verdict != ValiditySuspect {
		t.Errorf("validity %+v", got.Validity)
	}
}

func TestProvisionalReadingOfASteadyLevelIsEmpty(t *testing.T) {
	r := newGeneratorRun(1, generatorSeconds+1, "gen-1")
	got := AnalyzeProvisional(r.provisional(), DefaultParams, NewBudgeter(DefaultBudget, nil, nil))
	if got.Skipped != "" || len(got.Changes)+len(got.Hypotheses) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestProvisionalKeepsOnlyChangesOfTheEndedLevel(t *testing.T) {
	r := portsRunOut()
	input := r.provisional()
	// The change is in the earlier of two levels at the same load.
	split := r.at(1500)
	input.Detection.Levels = []LoadLevel{{Start: detectStart, End: split, VUsers: 5}, {Start: split, End: r.at(generatorSeconds), VUsers: 5}}
	input.Level = input.Detection.Levels[1]
	got := AnalyzeProvisional(input, DefaultParams, NewBudgeter(DefaultBudget, nil, nil))
	for _, a := range got.Changes {
		if a.Onset.Before(split) {
			t.Errorf("a change of an earlier level: %s at %s", a.Series, a.Onset)
		}
	}
}

func TestProvisionalOverBudgetGivesNoPartialFindings(t *testing.T) {
	input := portsRunOut().provisional()
	// Whichever check runs out of time, nothing found before it is given.
	complete := false
	for calls := 1; calls < 5000 && !complete; calls++ {
		n := 0
		now := func() time.Time {
			if n++; n > calls {
				return detectStart.Add(time.Hour)
			}
			return detectStart
		}
		got := AnalyzeProvisional(input, DefaultParams, NewBudgeter(Budget{MaxWallTime: time.Second}, now, nil))
		complete = got.Skipped == ""
		if !complete && (got.Skipped != ProvisionalOverBudget || len(got.Changes)+len(got.Hypotheses)+len(got.Limitations) != 0 || got.Validity.Verdict != "") {
			t.Fatalf("after %d checks: %+v", calls, got)
		}
	}
	if !complete {
		t.Fatal("no budget was enough")
	}
	// Memory that was freed again does not make a cut stage whole.
	reads := 0
	heap := func() uint64 {
		if reads++; reads == 3 {
			return 1 << 30
		}
		return 0
	}
	if got := AnalyzeProvisional(input, DefaultParams, NewBudgeter(Budget{MaxHeapBytes: 1 << 20}, nil, heap)); got.Skipped != ProvisionalOverBudget {
		t.Fatalf("heap breach: %+v", got)
	}
}

func TestProvisionalWithoutEvidence(t *testing.T) {
	if got := AnalyzeProvisional(ProvisionalInput{Level: oneLevel(10)[0]}, DefaultParams, NewBudgeter(DefaultBudget, nil, nil)); got.Skipped != ProvisionalNoEvidence {
		t.Fatalf("%+v", got)
	}
}
