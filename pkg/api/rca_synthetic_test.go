package api

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/rcafixture"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// The synthetic suite pushes seeded fault shapes (pkg/internal/rcafixture)
// through the real archive adapter, analysis worker and engine. It is the
// regression net for engine changes until the evaluation corpus exists, so it
// asserts what the engine does today and says which work package of the
// improvement plan tightens an assertion. Three seeds of each shape run by
// default; APEXLOAD_RCA_SYNTHETIC=1 runs fifty.
//
// Two kinds of assertion: a rule holds for every one of these seeds, while a finding (the fault's onset and cause) may be
// missed on a bounded share of the seeds, which is none of the default three.
func syntheticSeeds() uint64 {
	if os.Getenv("APEXLOAD_RCA_SYNTHETIC") == "1" {
		return 50
	}
	return 3
}

// What today's engine may get wrong, as shares of a shape's seeds. Both come
// mostly from the defects TestRCASyntheticKnownDefects pins; lower them when
// those are fixed.
const (
	// missShare bounds the runs whose fault is missed, for each transaction
	// the fault changes, as every one is another chance for the noise. Fifty
	// seeds miss up to 14% with one changed transaction and 20% with two.
	missShare = 0.15
	// wrongHighShare bounds the runs with a high-confidence cause the label
	// does not name, controls included. Fifty seeds have up to 6%, and
	// 4% of the healthy runs.
	wrongHighShare = 0.08
)

// strongZ separates an injected change from the weak false onsets healthy
// noise gives.
const strongZ = 8

type syntheticRun struct {
	rcafixture.Run
	id     string
	server *Server
	store  *storage.SQLiteStore
}

// syntheticArchive generates a run, changes it when mutate is set, and
// archives it under an ID of its own.
func syntheticArchive(t *testing.T, server *Server, store *storage.SQLiteStore, shape rcafixture.Shape, seed uint64, mutate func(*rcafixture.Run)) syntheticRun {
	t.Helper()
	run, err := rcafixture.Generate(rcafixture.Config{Shape: shape, Seed: seed})
	if err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(&run)
	}
	id := strings.NewReplacer("/", "-", "=", "-").Replace(t.Name() + "-" + string(shape))
	writeSyntheticArchive(t, server, store, id, run)
	return syntheticRun{Run: run, id: id, server: server, store: store}
}

func describeSynthetic(run syntheticRun, a *rca.Assessment) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s seed %d: outcome %s, validity %s", run.Config.Shape, run.Config.Seed, a.Outcome, a.Validity.Verdict)
	for _, want := range run.Truth.ExpectedSignatures {
		fmt.Fprintf(&b, "\n  expected %s on %s from %s", want.Signature, want.TargetEntity, want.FaultStart.Sub(run.Start))
	}
	for _, target := range run.Truth.Targets {
		fmt.Fprintf(&b, "\n  expected %s %s from %s", target.Transaction, target.Measure, target.Start.Sub(run.Start))
	}
	for _, x := range a.Anomalies {
		fmt.Fprintf(&b, "\n  %s %s %s at %s ±%s to %s, z %.1f", x.Scope, x.Series, x.Direction, x.Onset.Sub(run.Start), x.OnsetUncertainty, x.End.Sub(run.Start), x.PeakZ)
	}
	for _, h := range a.Hypotheses {
		fmt.Fprintf(&b, "\n  #%d %s %s %.2f on %v", h.Rank, h.Signature, h.Confidence, h.Score, h.Nodes)
	}
	return b.String()
}

func targetSeries(target rcafixture.Target) func(string) bool {
	return func(series string) bool { return series == "transaction/"+target.Transaction+"/"+target.Measure }
}

// causeSeries matches the provider series of a labelled cause by metric. Both
// services have one, whose names differ only by a digest: checkNothingElse
// lets just one of them move strongly, and namesCause checks the entity.
func causeSeries(want rcafixture.ExpectedSignature) func(string) bool {
	return func(series string) bool { return strings.Contains(series, "/"+want.Metric+"/") }
}

func anySeries(string) bool { return true }

// strongIncreases are the anomalies that rise well beyond noise in a scope.
func strongIncreases(a *rca.Assessment, scope string, series func(string) bool) []rca.Anomaly {
	var out []rca.Anomaly
	for _, x := range a.Anomalies {
		if x.Scope == scope && x.Direction == rca.DirectionIncrease && x.PeakZ >= strongZ && series(x.Series) {
			out = append(out, x)
		}
	}
	return out
}

// checkOnset wants a strong increase that begins at the labelled moment:
// within one bucket, plus the onset's own uncertainty, plus slack. The engine
// states the uncertainty, so no more than three buckets of it count.
func checkOnset(a *rca.Assessment, what string, series func(string) bool, at time.Time, slack time.Duration) error {
	for _, x := range strongIncreases(a, rca.ScopeTime, series) {
		if x.Onset.Sub(at).Abs() <= rcafixture.Interval+min(x.OnsetUncertainty, 3*rcafixture.Interval)+slack {
			return nil
		}
	}
	return fmt.Errorf("no onset of %s at %s after the start", what, at.Sub(rcafixture.Start))
}

// namesCause reports whether a hypothesis is the cause a label expects: its
// signature, on evidence about its entity that includes the labelled metric.
func namesCause(a *rca.Assessment, h rca.Hypothesis, want rcafixture.ExpectedSignature) bool {
	return h.Signature == want.Signature &&
		slices.ContainsFunc(h.Nodes, func(node string) bool { return strings.HasSuffix(node, ":"+want.TargetEntity) }) &&
		slices.ContainsFunc(h.Chain, func(step rca.ChainStep) bool {
			return slices.ContainsFunc(a.Anomalies, func(x rca.Anomaly) bool { return x.ID == step.From && causeSeries(want)(x.Series) })
		})
}

// expectedHypothesis finds the hypothesis a label expects.
func expectedHypothesis(a *rca.Assessment, want rcafixture.ExpectedSignature) *rca.Hypothesis {
	for i := range a.Hypotheses {
		if h := &a.Hypotheses[i]; namesCause(a, *h, want) {
			return h
		}
	}
	return nil
}

// checkCauses wants a hypothesis for every labelled cause, connected to its
// symptom (an unconnected one is low).
func checkCauses(run syntheticRun, a *rca.Assessment) error {
	for _, want := range run.Truth.ExpectedSignatures {
		if h := expectedHypothesis(a, want); h == nil || h.Confidence == rca.ConfidenceLow {
			return fmt.Errorf("%s on %s is missing or low", want.Signature, want.TargetEntity)
		}
	}
	return nil
}

// checkTruth wants every labelled change's onset and every labelled cause.
func checkTruth(run syntheticRun, a *rca.Assessment, slack time.Duration) error {
	var problems []error
	for _, target := range run.Truth.Targets {
		problems = append(problems, checkOnset(a, target.Transaction+" "+target.Measure, targetSeries(target), target.Start, slack))
	}
	for _, want := range run.Truth.ExpectedSignatures {
		problems = append(problems, checkOnset(a, want.Metric, causeSeries(want), want.FaultStart, slack))
	}
	return errors.Join(append(problems, checkCauses(run, a))...)
}

// checkNothingElse wants no strong increase in a scope beyond the labelled
// ones: on the changed transactions, and on one series of each cause's metric.
func checkNothingElse(run syntheticRun, a *rca.Assessment, scope string) error {
	var problems []error
	moved := map[string]string{}
	for _, x := range strongIncreases(a, scope, anySeries) {
		if slices.ContainsFunc(run.Truth.Targets, func(target rcafixture.Target) bool { return targetSeries(target)(x.Series) }) {
			continue
		}
		i := slices.IndexFunc(run.Truth.ExpectedSignatures, func(want rcafixture.ExpectedSignature) bool { return causeSeries(want)(x.Series) })
		if i < 0 {
			problems = append(problems, fmt.Errorf("%s rises strongly, which the label does not name", x.Series))
			continue
		}
		metric := run.Truth.ExpectedSignatures[i].Metric
		if other, ok := moved[metric]; ok && other != x.Series {
			problems = append(problems, fmt.Errorf("%s of both services rises strongly", metric))
		}
		moved[metric] = x.Series
	}
	return errors.Join(problems...)
}

func hasHighConfidence(a *rca.Assessment) bool {
	return slices.ContainsFunc(a.Hypotheses, func(h rca.Hypothesis) bool { return h.Confidence == rca.ConfidenceHigh })
}

// unexpectedHigh are the high-confidence hypotheses the label does not expect.
func unexpectedHigh(run syntheticRun, a *rca.Assessment) []rca.Hypothesis {
	var out []rca.Hypothesis
	for _, h := range a.Hypotheses {
		if h.Confidence == rca.ConfidenceHigh && !slices.ContainsFunc(run.Truth.ExpectedSignatures, func(want rcafixture.ExpectedSignature) bool { return namesCause(a, h, want) }) {
			out = append(out, h)
		}
	}
	return out
}

// syntheticShape is what the suite expects of one shape.
type syntheticShape struct {
	levels  int
	noHigh  bool
	reasons []string
	// rule must hold for every seed; finding may be missed, see missShare.
	rule, finding func(*testing.T, syntheticRun, *rca.Assessment) error
}

func TestRCASyntheticShapes(t *testing.T) {
	enableSyntheticRCA(t)
	truth := func(slack time.Duration) func(*testing.T, syntheticRun, *rca.Assessment) error {
		return func(_ *testing.T, run syntheticRun, a *rca.Assessment) error { return checkTruth(run, a, slack) }
	}
	quiet := func(_ *testing.T, _ syntheticRun, a *rca.Assessment) error {
		if found := strongIncreases(a, rca.ScopeTime, anySeries); len(found) > 0 {
			return fmt.Errorf("%d strong onsets, none expected", len(found))
		}
		return nil
	}
	shapes := map[rcafixture.Shape]syntheticShape{
		rcafixture.ShapeStep: {levels: 1, finding: func(_ *testing.T, run syntheticRun, a *rca.Assessment) error {
			if err := checkTruth(run, a, 0); err != nil {
				return err
			}
			if first := a.Hypotheses[0]; !namesCause(a, first, run.Truth.ExpectedSignatures[0]) {
				return fmt.Errorf("%s ranks first", first.Signature)
			}
			return nil
		}},
		// A ramp is found once it has grown out of the noise, so its onset
		// may lag its start by the evaluation's tolerance.
		rcafixture.ShapeDrift: {levels: 1, finding: truth(rca.OnsetTolerance)},
		// A run saturated from its start has no healthy interval to compare
		// with, so alone it shows nothing. Against a healthy run at the same
		// load, cause and symptom stand out for the whole level. Package 3.1
		// (state evidence) is to name the cause without the baseline run; the
		// rule changes then.
		rcafixture.ShapeSaturatedFromStart: {levels: 1, rule: quiet, finding: func(t *testing.T, run syntheticRun, _ *rca.Assessment) error {
			server, store := run.server, run.store
			baseline := syntheticArchive(t, server, store, rcafixture.ShapeHealthy, run.Config.Seed, nil)
			a := completedRCAAssessment(t, server, run.id, map[string]any{"baseline_test_id": baseline.id})
			start := a.Detection.Levels[0].Start
			var problems []error
			for what, series := range map[string]func(string) bool{"cause": causeSeries(run.Truth.ExpectedSignatures[0]), "symptom": targetSeries(run.Truth.Targets[0])} {
				if found := strongIncreases(a, rca.ScopeLoad, series); len(found) != 1 || found[0].Baseline.TestID != baseline.id || found[0].Recovered || found[0].Onset.Sub(start) > 2*rcafixture.Interval {
					problems = append(problems, fmt.Errorf("the %s does not differ from the baseline throughout: %+v", what, found))
				}
			}
			if wrong := unexpectedHigh(run, a); len(wrong) > 0 {
				problems = append(problems, fmt.Errorf("against the baseline an unlabelled cause is high: %+v", wrong))
			}
			return errors.Join(append(problems, checkCauses(run, a), checkNothingElse(run, a, rca.ScopeLoad), checkNothingElse(run, a, rca.ScopeTime))...)
		}},
		// Each level is judged alone, so growth that came with the load is no
		// onset. Package 3.2 (load response) is to classify that growth.
		rcafixture.ShapeLoadStep: {levels: 2, rule: quiet},
		// Every burst is an error-rate onset of its own.
		rcafixture.ShapeIntermittent: {levels: 1, finding: func(_ *testing.T, run syntheticRun, a *rca.Assessment) error {
			problems := []error{checkTruth(run, a, 0)}
			for i, burst := range run.Truth.Fault.Bursts {
				problems = append(problems, checkOnset(a, fmt.Sprintf("burst %d", i+1), targetSeries(run.Truth.Targets[0]), burst.Start, 0))
			}
			return errors.Join(problems...)
		}},
		// Both faults are found. Today they are a flat list in which each
		// also competes with the other; package 3.5 (chains and multiple
		// faults) is to report two roots with their own symptoms, and
		// tightens this.
		rcafixture.ShapeMultiFault: {levels: 1, finding: truth(0)},
		rcafixture.ShapeHealthy:    {levels: 1, rule: quiet},
		// A saturated generator makes the run suspect, which caps every
		// confidence at medium. Package 1.7 (load generator as a suspect) is
		// to rank the generator as the cause, and tightens this.
		rcafixture.ShapeGeneratorSaturated: {levels: 1, noHigh: true, reasons: []string{rca.RuleGeneratorCPU}, finding: truth(0)},
	}
	for _, shape := range rcafixture.Shapes() {
		expect, ok := shapes[shape]
		if !ok {
			t.Fatalf("no expectation for %s", shape)
		}
		t.Run(string(shape), func(t *testing.T) {
			t.Parallel()
			server, store := syntheticRCAServer(t)
			var missed []string
			var missedSeeds, wrongHigh []uint64
			supported, changes := 0, 1
			for seed := uint64(1); seed <= syntheticSeeds(); seed++ {
				// A subtest frees each run's archive when it ends.
				t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
					run := syntheticArchive(t, server, store, shape, seed, nil)
					changes = max(1, len(run.Truth.Targets))
					a := completedRCAAssessment(t, server, run.id, map[string]any{})
					validity := rca.ValidityValid
					if run.Truth.ExpectedValidity != "" {
						validity = run.Truth.ExpectedValidity
					}
					if a.Validity.Verdict != validity || !slices.Equal(a.Validity.Reasons, expect.reasons) || a.Detection.Status != rca.DetectionComplete || len(a.Detection.Levels) != expect.levels {
						t.Fatalf("validity %v, detection %s, %d levels\n%s", a.Validity.Reasons, a.Detection.Status, len(a.Detection.Levels), describeSynthetic(run, a))
					}
					if expect.noHigh && hasHighConfidence(a) {
						t.Fatalf("a cause is stated with high confidence\n%s", describeSynthetic(run, a))
					}
					if rcaLimitation(a, limitationIntervalDistributionsReconstructed) {
						t.Fatal("the analysis did not read the archived interval distributions")
					}
					if err := checkNothingElse(run, a, rca.ScopeTime); err != nil {
						t.Fatalf("%v\n%s", err, describeSynthetic(run, a))
					}
					if expect.rule != nil {
						if err := expect.rule(t, run, a); err != nil {
							t.Fatalf("%v\n%s", err, describeSynthetic(run, a))
						}
					}
					if expect.finding != nil {
						if err := expect.finding(t, run, a); err != nil {
							missedSeeds = append(missedSeeds, seed)
							missed = append(missed, fmt.Sprintf("%v\n%s", err, describeSynthetic(run, a)))
						}
					}
					if a.Outcome == rca.OutcomeSupported {
						supported++
					}
					if len(unexpectedHigh(run, a)) > 0 {
						wrongHigh = append(wrongHigh, seed)
					}
				})
			}
			// Measures of today's engine, for comparing one version with the
			// next; not asserted.
			t.Logf("%d seeds: %d with a supported cause; fault missed on seeds %v; a high-confidence cause the label does not expect on seeds %v", syntheticSeeds(), supported, missedSeeds, wrongHigh)
			if float64(len(wrongHigh)) > wrongHighShare*float64(syntheticSeeds()) {
				t.Errorf("seeds %v state an unlabelled cause with high confidence", wrongHigh)
			}
			if float64(len(missed)) > missShare*float64(changes)*float64(syntheticSeeds()) {
				t.Fatalf("%d of %d seeds missed the fault:\n%s", len(missed), syntheticSeeds(), strings.Join(missed, "\n"))
			}
		})
	}

	// The step again without generator samples: validity is unknown, so the
	// same evidence stops at medium.
	t.Run("without_generator_stats", func(t *testing.T) {
		t.Parallel()
		server, store := syntheticRCAServer(t)
		complete := syntheticArchive(t, server, store, rcafixture.ShapeStep, 1, nil)
		want := complete.Truth.ExpectedSignatures[0]
		with := expectedHypothesis(completedRCAAssessment(t, server, complete.id, map[string]any{}), want)
		t.Run("missing", func(t *testing.T) {
			run := syntheticArchive(t, server, store, rcafixture.ShapeStep, 1, func(run *rcafixture.Run) { run.Resources = nil })
			a := completedRCAAssessment(t, server, run.id, map[string]any{})
			without := expectedHypothesis(a, want)
			if a.Validity.Verdict != rca.ValidityUnknown || !rcaLimitation(a, rca.LimitationValidityCapsConfidence) ||
				with == nil || with.Confidence != rca.ConfidenceHigh || without == nil || without.Confidence != rca.ConfidenceMedium {
				t.Fatalf("with statistics %+v\nwithout: %s", with, describeSynthetic(run, a))
			}
		})
	})
}

// An archive without the interval distributions finalize writes, as an older
// run has, is judged on ones rebuilt from its rows while it is analysed. The fixture
// builds its file the same way, so this covers the read path and limitation.
func TestRCASyntheticWithoutIntervalDistributions(t *testing.T) {
	enableSyntheticRCA(t)
	server, store := syntheticRCAServer(t)
	run := syntheticArchive(t, server, store, rcafixture.ShapeStep, 1, nil)
	record, err := store.GetRunArchive(run.id)
	if err != nil {
		t.Fatal(err)
	}
	writeArchiveSidecar(t, record, intervalDistributionsArchiveFileName, []IntervalDistributionRecord{}, func(m *RunArchiveManifest) {
		m.IntervalDistributionsFile, m.IntervalDistributionsSource, m.IntervalDistributionCount = "", "", 0
	})
	a := completedRCAAssessment(t, server, run.id, map[string]any{})
	if err := checkTruth(run, a, 0); err != nil || !rcaLimitation(a, limitationIntervalDistributionsReconstructed) {
		t.Fatalf("%v\n%s", err, describeSynthetic(run, a))
	}
}

// The labels use the engine's own words.
func TestRCASyntheticLabelsNameKnownSignatures(t *testing.T) {
	known := map[string]bool{}
	for _, s := range signatures.All() {
		known[s.Name] = true
	}
	for _, shape := range rcafixture.Shapes() {
		run, err := rcafixture.Generate(rcafixture.Config{Shape: shape, Seed: 1})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range run.Truth.ExpectedSignatures {
			if !known[want.Signature] {
				t.Fatalf("%s expects unknown signature %q", shape, want.Signature)
			}
		}
		if v := run.Truth.ExpectedValidity; v != "" && v != rca.ValiditySuspect || run.Truth.Control() != (run.Truth.Class == rca.HealthyClass) {
			t.Fatalf("%s: %+v", shape, run.Truth)
		}
	}
}

// These tests pin what the engine gets wrong today, on seeds that show it.
// They are not requirements: when the engine is fixed they fail, and are then
// replaced by the right answer (checkTruth) and the shares lowered.
func TestRCASyntheticKnownDefects(t *testing.T) {
	enableSyntheticRCA(t)

	// An onset that noise opened stays open until three intervals in a row
	// are back at the baseline. A real fault that arrives before then joins
	// it: one anomaly with the fault's size and the noise's onset, minutes
	// too early. The symptom then seems to precede its cause, so the true
	// cause is ruled out, however plainly it was measured.
	t.Run("weak_onset_absorbs_the_fault", func(t *testing.T) {
		t.Parallel()
		server, store := syntheticRCAServer(t)
		run := syntheticArchive(t, server, store, rcafixture.ShapeStep, 10, nil)
		a := completedRCAAssessment(t, server, run.id, map[string]any{})
		symptom, cause := run.Truth.Targets[0], run.Truth.ExpectedSignatures[0]
		found := strongIncreases(a, rca.ScopeTime, targetSeries(symptom))
		if len(found) != 1 || symptom.Start.Sub(found[0].Onset) < 2*time.Minute || checkOnset(a, cause.Metric, causeSeries(cause), cause.FaultStart, 0) != nil || expectedHypothesis(a, cause) != nil {
			t.Fatalf("the engine changed: if %s now begins at its fault and %s is found, assert that instead\n%s", symptom.Transaction, cause.Signature, describeSynthetic(run, a))
		}
	})

	// In a run where nothing is wrong, two signals that noise moved by a few
	// deviations, a provider metric and then a transaction that depends on
	// its service, make a cause with high confidence: confidence weighs order
	// and connection but not how far the metric moved.
	t.Run("noise_becomes_a_high_confidence_cause", func(t *testing.T) {
		t.Parallel()
		server, store := syntheticRCAServer(t)
		run := syntheticArchive(t, server, store, rcafixture.ShapeHealthy, 8, nil)
		a := completedRCAAssessment(t, server, run.id, map[string]any{})
		if a.Validity.Verdict != rca.ValidityValid || len(strongIncreases(a, rca.ScopeTime, anySeries)) != 0 || len(unexpectedHigh(run, a)) == 0 {
			t.Fatalf("the engine changed: if no control has a high-confidence cause on any seed, make that a rule\n%s", describeSynthetic(run, a))
		}
	})
}
