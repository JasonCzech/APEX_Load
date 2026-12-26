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
// asserts what the engine does today. Three seeds of each shape run by
// default; APEXLOAD_RCA_SYNTHETIC=1 runs fifty.
//
// Two kinds of assertion: a rule holds for every one of these seeds, while a
// finding (the fault's onset and cause) may be missed on as many of the fifty
// as its shape says, and on none of the default three. That no unlabelled cause
// is stated with high confidence is a rule for every shape.
func syntheticSeeds() uint64 {
	if os.Getenv("APEXLOAD_RCA_SYNTHETIC") == "1" {
		return 50
	}
	return 3
}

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
	return syntheticArchiveOf(t, server, store, rcafixture.Config{Shape: shape, Seed: seed}, mutate)
}

func syntheticArchiveOf(t *testing.T, server *Server, store *storage.SQLiteStore, config rcafixture.Config, mutate func(*rcafixture.Run)) syntheticRun {
	t.Helper()
	run, err := rcafixture.Generate(config)
	if err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(&run)
	}
	id := strings.NewReplacer("/", "-", "=", "-").Replace(t.Name() + "-" + string(config.Shape))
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

// sameChange reports whether a series is another measure of a labelled change:
// the engine also reads the changed transaction's other percentiles, phases and
// kinds of failure, the action it calls and the dependency behind that, which
// all rise with it. In a run of a saturated load generator, so does the
// generator's own CPU.
func sameChange(run syntheticRun, series string) bool {
	if run.Truth.ExpectedValidity != "" && strings.HasPrefix(series, "generator/") && strings.HasSuffix(series, "/cpu_pct") {
		return true
	}
	measures := map[string][]string{
		rcafixture.MeasureLatency: {"p50_ms", "p95_ms", "p99_ms", "success_p95_ms", "server_ms", "total_ms", "phase_server_ms", "phase_download_ms"},
		rcafixture.MeasureErrors:  {"error_rate", "errors/http_5xx"},
	}
	for _, target := range run.Truth.Targets {
		for _, service := range rcafixture.Services() {
			if service.Transaction != target.Transaction {
				continue
			}
			for _, of := range []string{"transaction/" + service.Transaction, "action/" + service.Action, "dependency/http:" + service.Target} {
				if measure, ok := strings.CutPrefix(series, of+"/"); ok && slices.Contains(measures[target.Measure], measure) {
					return true
				}
			}
		}
	}
	return false
}

// namesPlace reports whether a hypothesis says only where a labelled cause is:
// that the labelled service is the slow or failing dependency. It is right,
// though it is not the cause.
func namesPlace(run syntheticRun, h rca.Hypothesis) bool {
	if h.Signature != signatures.DownstreamSlowdown.Name && h.Signature != signatures.DownstreamErrors.Name {
		return false
	}
	return len(h.Nodes) > 0 && !slices.ContainsFunc(h.Nodes, func(node string) bool {
		return !slices.ContainsFunc(run.Truth.ExpectedSignatures, func(want rcafixture.ExpectedSignature) bool {
			return slices.ContainsFunc(rcafixture.Services(), func(service rcafixture.Service) bool {
				return service.EntityID == want.TargetEntity && node == "dependency:http:"+service.Target
			})
		})
	})
}

// checkNothingElse wants no strong increase in a scope beyond the labelled
// ones: on the changed transactions, in any measure of that change, and on one
// series of each cause's metric.
func checkNothingElse(run syntheticRun, a *rca.Assessment, scope string) error {
	var problems []error
	moved := map[string]string{}
	for _, x := range strongIncreases(a, scope, anySeries) {
		if slices.ContainsFunc(run.Truth.Targets, func(target rcafixture.Target) bool { return targetSeries(target)(x.Series) }) || sameChange(run, x.Series) {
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

// blamedServices are the medium hypotheses that call a service slow in a run whose
// generator was saturated, which unexpectedCauses leaves out.
func blamedServices(run syntheticRun, a *rca.Assessment) int {
	if run.Truth.ExpectedValidity == "" {
		return 0
	}
	n := 0
	for _, h := range a.Hypotheses {
		if h.Signature == signatures.DownstreamSlowdown.Name && h.Confidence == rca.ConfidenceMedium {
			n++
		}
	}
	return n
}

// unexpectedCauses are the hypotheses of a confidence that the label does not
// expect, which neither name a labelled cause nor say where it is.
func unexpectedCauses(run syntheticRun, a *rca.Assessment, confidence string) []rca.Hypothesis {
	var out []rca.Hypothesis
	for _, h := range a.Hypotheses {
		// A saturated generator is the cause itself, and measures every service as
		// slow, which is no service's cause.
		if run.Truth.ExpectedValidity != "" && (h.Signature == signatures.LoadGenerator.Name || h.Signature == signatures.DownstreamSlowdown.Name) {
			continue
		}
		if h.Confidence == confidence && !namesPlace(run, h) && !slices.ContainsFunc(run.Truth.ExpectedSignatures, func(want rcafixture.ExpectedSignature) bool { return namesCause(a, h, want) }) {
			out = append(out, h)
		}
	}
	return out
}

// checkOwnSymptoms wants every hypothesis of a labelled cause that is more than
// a weak lead to explain only the transaction that calls its service, and the one-line summary to name that one
// when the cause leads.
func checkOwnSymptoms(a *rca.Assessment, want rcafixture.ExpectedSignature) error {
	services := rcafixture.Services()
	own := services[slices.IndexFunc(services, func(s rcafixture.Service) bool { return s.EntityID == want.TargetEntity })].Transaction
	var problems []error
	for _, h := range a.Hypotheses {
		if !namesCause(a, h, want) || h.Confidence == rca.ConfidenceLow {
			continue
		}
		for _, x := range a.Anomalies {
			if slices.Contains(h.Symptoms, x.ID) && !strings.HasPrefix(x.Series, "transaction/"+own+"/") {
				problems = append(problems, fmt.Errorf("%s on %s claims %s with %s confidence", want.Signature, want.TargetEntity, x.Series, h.Confidence))
			}
		}
		if summary := reportRootCauseFromV2(a, nil).Summary; h.Rank == 1 && !strings.HasPrefix(summary, own+" · ") {
			problems = append(problems, fmt.Errorf("the summary names another symptom: %s", summary))
		}
	}
	return errors.Join(problems...)
}

// syntheticShape is what the suite expects of one shape.
type syntheticShape struct {
	levels  int
	noHigh  bool
	reasons []string
	// rule must hold for every seed; finding may be missed.
	rule, finding func(*testing.T, syntheticRun, *rca.Assessment) error
	// missed and misled are how many of fifty seeds may miss the finding, and
	// name an unlabelled cause with medium confidence: as many as today's engine
	// does. Lower them when it improves.
	missed, misled int
	// blamed is how many of fifty seeds may, with medium confidence, call a service
	// slow that only a saturated generator measured as slow.
	blamed int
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
		rcafixture.ShapeDrift: {levels: 1, missed: 6, finding: truth(rca.OnsetTolerance)},
		// A run saturated from its start has no healthy interval to compare
		// with, so alone it shows nothing. Against a healthy run at the same
		// load, cause and symptom stand out for the whole level. State
		// evidence could name the cause without the baseline run, but only for
		// a breached target, and this run has none.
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
			if wrong := unexpectedCauses(run, a, rca.ConfidenceHigh); len(wrong) > 0 {
				problems = append(problems, fmt.Errorf("against the baseline an unlabelled cause is high: %+v", wrong))
			}
			return errors.Join(append(problems, checkCauses(run, a), checkNothingElse(run, a, rca.ScopeLoad), checkNothingElse(run, a, rca.ScopeTime))...)
		}},
		// Each level is judged alone, so growth that came with the load is no
		// onset. Two levels are too few to say how it responds to the load.
		rcafixture.ShapeLoadStep: {levels: 2, rule: quiet},
		// Every burst is an error-rate onset of its own.
		rcafixture.ShapeIntermittent: {levels: 1, finding: func(_ *testing.T, run syntheticRun, a *rca.Assessment) error {
			problems := []error{checkTruth(run, a, 0)}
			for i, burst := range run.Truth.Fault.Bursts {
				problems = append(problems, checkOnset(a, fmt.Sprintf("burst %d", i+1), targetSeries(run.Truth.Targets[0]), burst.Start, 0))
			}
			return errors.Join(problems...)
		}},
		// Both causes are found, each the root of a fault of its own that takes
		// in the slow dependency in front of it and explains only the
		// transaction that calls its service: the two have no path in common.
		// A fall in throughput the pool does not explain may leave the other
		// service's CPU as a lead of its own, with low confidence.
		rcafixture.ShapeMultiFault: {levels: 1, finding: func(_ *testing.T, run syntheticRun, a *rca.Assessment) error {
			problems := []error{checkTruth(run, a, 0)}
			faults := slices.DeleteFunc(slices.Clone(a.Faults), func(f rca.Fault) bool {
				return slices.ContainsFunc(a.Hypotheses, func(h rca.Hypothesis) bool { return h.ID == f.Root && h.Confidence == rca.ConfidenceLow })
			})
			if len(faults) != len(run.Truth.ExpectedSignatures) {
				problems = append(problems, fmt.Errorf("%d faults: %+v", len(faults), a.Faults))
			}
			for _, want := range run.Truth.ExpectedSignatures {
				h := expectedHypothesis(a, want)
				if h == nil || !slices.ContainsFunc(a.Faults, func(f rca.Fault) bool { return f.Root == h.ID }) {
					problems = append(problems, fmt.Errorf("%s on %s is no fault's root", want.Signature, want.TargetEntity))
				}
				problems = append(problems, checkOwnSymptoms(a, want))
			}
			return errors.Join(problems...)
		}},
		rcafixture.ShapeHealthy: {levels: 1, misled: 1, rule: quiet},
		// A saturated generator makes the run suspect, which caps every
		// confidence at medium, and it ranks first as the cause itself.
		rcafixture.ShapeGeneratorSaturated: {levels: 1, missed: 1, blamed: 50, noHigh: true, reasons: []string{rca.RuleGeneratorCPU}, finding: func(_ *testing.T, run syntheticRun, a *rca.Assessment) error {
			problems := []error{checkTruth(run, a, 0)}
			if len(a.Hypotheses) == 0 || a.Hypotheses[0].Signature != signatures.LoadGenerator.Name {
				problems = append(problems, errors.New("the load generator does not rank first"))
			}
			return errors.Join(problems...)
		}},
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
			var missedSeeds, wrongHigh, wrongMedium, blamed []uint64
			supported := 0
			for seed := uint64(1); seed <= syntheticSeeds(); seed++ {
				// A subtest frees each run's archive when it ends.
				t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
					run := syntheticArchive(t, server, store, shape, seed, nil)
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
					if len(unexpectedCauses(run, a, rca.ConfidenceHigh)) > 0 {
						wrongHigh = append(wrongHigh, seed)
					}
					if len(unexpectedCauses(run, a, rca.ConfidenceMedium)) > 0 {
						wrongMedium = append(wrongMedium, seed)
					}
					if blamedServices(run, a) > 0 {
						blamed = append(blamed, seed)
					}
				})
			}
			// Measures of today's engine, for comparing one version with the next.
			t.Logf("%s, %d seeds: %d with a supported cause; fault missed on seeds %v; an unlabelled cause of medium confidence on seeds %v; a service blamed for the generator on seeds %v", shape, syntheticSeeds(), supported, missedSeeds, wrongMedium, blamed)
			if len(wrongHigh) > 0 {
				t.Errorf("seeds %v state an unlabelled cause with high confidence", wrongHigh)
			}
			allowed := func(of50 int) int { return of50 * int(syntheticSeeds()/50) }
			if len(wrongMedium) > allowed(expect.misled) {
				t.Errorf("seeds %v name an unlabelled cause with medium confidence, more than %d", wrongMedium, allowed(expect.misled))
			}
			if most := (expect.blamed*int(syntheticSeeds()) + 49) / 50; len(blamed) > most {
				t.Errorf("seeds %v blame a service for the generator, more than %d", blamed, most)
			}
			if len(missed) > allowed(expect.missed) {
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

// On this seed noise opens an onset of the slowed transaction minutes before
// the fault, and is not back at the baseline when the fault arrives. The two
// were once one anomaly with the noise's onset, so that the symptom seemed to
// precede its cause and the true cause was ruled out.
func TestRCASyntheticFaultKeepsItsOnsetAfterNoise(t *testing.T) {
	enableSyntheticRCA(t)
	server, store := syntheticRCAServer(t)
	run := syntheticArchive(t, server, store, rcafixture.ShapeStep, 51, nil)
	a := completedRCAAssessment(t, server, run.id, map[string]any{})
	symptom := targetSeries(run.Truth.Targets[0])
	if !slices.ContainsFunc(a.Anomalies, func(x rca.Anomaly) bool {
		return symptom(x.Series) && x.Scope == rca.ScopeTime && x.Superseded && run.Truth.Targets[0].Start.Sub(x.Onset) > 2*time.Minute
	}) {
		t.Fatalf("noise no longer opens an onset on this seed: choose one where it does\n%s", describeSynthetic(run, a))
	}
	if err := checkTruth(run, a, 0); err != nil {
		t.Fatalf("%v\n%s", err, describeSynthetic(run, a))
	}
}

// In a run where nothing is wrong, noise moves two signals by a few deviations:
// a provider metric and then a transaction that depends on its service. On this
// seed that once made a cause with high confidence.
func TestRCASyntheticNoiseIsNoHighConfidenceCause(t *testing.T) {
	enableSyntheticRCA(t)
	server, store := syntheticRCAServer(t)
	run := syntheticArchive(t, server, store, rcafixture.ShapeHealthy, 8, nil)
	a := completedRCAAssessment(t, server, run.id, map[string]any{})
	if a.Validity.Verdict != rca.ValidityValid || len(strongIncreases(a, rca.ScopeTime, anySeries)) != 0 || hasHighConfidence(a) {
		t.Fatal(describeSynthetic(run, a))
	}
}

// The classic Dynatrace API gives a provider's samples by the minute. The cause's
// onset is then known to a minute, which its symptom follows by less: the cause is
// found, but which came first is not, so no confidence is high.
func TestRCASyntheticMinuteSamples(t *testing.T) {
	enableSyntheticRCA(t)
	server, store := syntheticRCAServer(t)
	for shape, allowed := range map[rcafixture.Shape]int{rcafixture.ShapeStep: 2, rcafixture.ShapeHealthy: 1} {
		var wrong []string
		for seed := uint64(1); seed <= syntheticSeeds(); seed++ {
			t.Run(fmt.Sprintf("%s/seed=%d", shape, seed), func(t *testing.T) {
				run := syntheticArchiveOf(t, server, store, rcafixture.Config{Shape: shape, Seed: seed, ProviderInterval: time.Minute}, nil)
				a := completedRCAAssessment(t, server, run.id, map[string]any{})
				if a.Validity.Verdict != rca.ValidityValid || hasHighConfidence(a) {
					t.Fatal(describeSynthetic(run, a))
				}
				err := errors.Join(checkCauses(run, a), checkNothingElse(run, a, rca.ScopeTime))
				if err == nil && len(unexpectedCauses(run, a, rca.ConfidenceMedium)) > 0 {
					err = errors.New("an unlabelled cause has medium confidence")
				}
				if err != nil {
					wrong = append(wrong, fmt.Sprintf("%v\n%s", err, describeSynthetic(run, a)))
				}
			})
		}
		t.Logf("%s by the minute, %d seeds: %d wrong", shape, syntheticSeeds(), len(wrong))
		if len(wrong) > allowed*int(syntheticSeeds()/50) {
			t.Errorf("%s: %d of %d seeds are wrong:\n%s", shape, len(wrong), syntheticSeeds(), strings.Join(wrong, "\n"))
		}
	}
}
