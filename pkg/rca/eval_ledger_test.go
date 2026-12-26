package rca

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHeldOutLedgerTakesAnEngineOnce(t *testing.T) {
	manifest, assessments := readyCorpus()
	evaluate := func(at time.Time) HeldOutEvaluation {
		t.Helper()
		scores, err := ScoreEvaluation(manifest, assessments, SplitHeldOut)
		if err != nil {
			t.Fatal(err)
		}
		e, err := NewHeldOutEvaluation(manifest, assessments, scores, at)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	var ledger EvalLedger
	first := evaluate(detectStart)
	if added, err := ledger.Record(first); !added || err != nil || ledger.Validate() != nil {
		t.Fatal(added, err, ledger.Validate())
	}
	// The same again, and with a calibration trial more, is the same result.
	seed := "more"
	for EvalSplit(seed) != SplitCalibration {
		seed += "+"
	}
	manifest.Trials = append(manifest.Trials, EvalTrial{ID: "more", Seed: seed, RunID: "more", Class: "class-0", Assessment: "more.json", ExpectedSignature: "retries", FaultStart: &detectStart})
	if added, err := ledger.Record(evaluate(detectStart.Add(time.Hour))); added || err != nil {
		t.Fatal(added, err)
	}
	// So it is with a held-out field trial more, of whatever engine: it counts toward
	// no bar.
	for EvalSplit(seed) != SplitHeldOut {
		seed += "+"
	}
	field := fieldTrial(EvalTrial{ID: "late", Seed: seed, RunID: "late", Class: "class-0", Assessment: "late.json", ExpectedSignature: "retries", FaultStart: &detectStart})
	manifest.Trials = append(manifest.Trials, field)
	late := evalAssessment(detectStart, ConfidenceHigh, "retries")
	late.Inputs.Engine = "a later one"
	assessments[field.ID] = late
	if added, err := ledger.Record(evaluate(detectStart.Add(2 * time.Hour))); added || err != nil {
		t.Fatal(added, err)
	}
	held := manifest.ControlledHeldOut()[0].ID
	// So is another analysis of the same evidence, and what a later scorer makes
	// of the same assessments.
	again := assessments[held]
	again.AnalysisID, again.Revision, again.Inputs.EvidenceRevision = "another", 7, 9
	assessments[held] = again
	rescored := evaluate(detectStart)
	rescored.Bars = append(slices.Clone(rescored.Bars), BarResult{Name: "a later bar"})
	if added, err := ledger.Record(rescored); added || err != nil {
		t.Fatal(added, err)
	}
	changed := assessments[held]
	changed.Hypotheses = nil
	assessments[held] = changed
	if _, err := ledger.Record(evaluate(detectStart)); err == nil || !strings.Contains(err.Error(), "once") {
		t.Fatalf("a second result of one engine: %v", err)
	}
	for id, a := range assessments {
		a.Inputs.Engine = "next"
		assessments[id] = a
	}
	if added, err := ledger.Record(evaluate(detectStart)); !added || err != nil || len(ledger.Evaluations) != 2 || ledger.Validate() != nil {
		t.Fatal(added, err, ledger.Validate())
	}
	changed.Inputs.Engine = "old"
	assessments[held] = changed
	scores, err := ScoreEvaluation(manifest, assessments, SplitHeldOut)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewHeldOutEvaluation(manifest, assessments, scores, detectStart); err == nil {
		t.Fatal("two engines passed for one")
	}
	ledger.Evaluations[1].Engine = ledger.Evaluations[0].Engine
	if ledger.Validate() == nil {
		t.Fatal("an engine twice")
	}
}

// Without trials nothing was measured, so no bar is met.
func TestNoBarIsMetWithoutTrials(t *testing.T) {
	scores, err := ScoreEvaluation(EvalManifest{Schema: EvalManifestSchema}, nil, SplitHeldOut)
	if err != nil {
		t.Fatal(err)
	}
	for _, bar := range scores.Bars {
		if bar.Met {
			t.Errorf("%s is met by no trials", bar.Name)
		}
	}
	if _, err := NewHeldOutEvaluation(EvalManifest{}, nil, scores, detectStart); err == nil || !strings.Contains(err.Error(), "no corpus") {
		t.Fatal(err)
	}
}
