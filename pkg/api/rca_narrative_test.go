package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// narrativeTestAssessment: Checkout's p95 rose after the cart service's CPU did,
// failed a target on two devices, and recovered.
func narrativeTestAssessment(confidence string) *rca.Assessment {
	onset, observed := time.Date(2026, 10, 5, 12, 3, 20, 0, time.UTC), 900.0
	return &rca.Assessment{
		AnalysisID: "rca-1", Outcome: rca.OutcomeSupported, Validity: rca.Validity{Verdict: rca.ValidityValid},
		Anomalies: []rca.Anomaly{
			{ID: "cpu", Role: rca.RoleCause, Series: "monitor/dynatrace/dt-src/cpu.time/abcdef012345", Onset: onset.Add(-time.Minute), Effect: 60, Unit: "%"},
			{ID: "slow", Role: rca.RoleSymptom, Series: "transaction/Checkout/p95_ms", Onset: onset, OnsetUncertainty: 10 * time.Second, End: onset.Add(3 * time.Minute), Recovered: true,
				Scope: rca.ScopeLoad, Effect: 300, Unit: "ms", PeakZ: 9, Targets: []rca.Target{{ID: "target", Name: "Checkout", Metric: "p95_duration_ms", Comparator: "lte", Threshold: 500, Observed: &observed, Unit: "ms", Status: rca.TargetFail,
					Devices: []rca.TargetDevice{{Label: "Pixel 8", Judged: 40, Missed: 30}}}}},
			{ID: "login", Role: rca.RoleSymptom, Series: "transaction/Login/error_rate", Onset: onset, Effect: 4, Unit: "%", PeakZ: 5},
			{ID: "chance", Role: rca.RoleSymptom, Series: "transaction/Browse/p95_ms", Onset: onset, Effect: 1, Unit: "ms", PeakZ: 99, FDRRejected: true},
		},
		Hypotheses: []rca.Hypothesis{
			{ID: "h1", Rank: 1, Signature: "resource_pressure", Symptoms: []string{"slow"}, ConfidenceSymptom: "slow", Confidence: confidence, Score: 3, Nodes: []string{"device:p9"},
				ConfidenceReasons: []string{"the evidence began before the symptom"}, Chain: []rca.ChainStep{{From: "cpu", To: "slow", Relation: rca.RelationPrecedes}}, Falsification: "CPU stays below saturation"},
			{ID: "h2", Rank: 2, Signature: "slow_query", Symptoms: []string{"slow"}, ConfidenceSymptom: "slow", Confidence: rca.ConfidenceLow, Score: 1, SecondaryTo: "h1"},
		},
		Graph:               rca.Graph{Nodes: []rca.GraphNode{{ID: "device:p9", Kind: rca.NodeDevice, Label: "Pixel 9"}}},
		UnexplainedSymptoms: []string{"login"},
		Verdicts: []rca.SymptomVerdicts{{Symptom: "slow", Series: "transaction/Checkout/p95_ms", Signatures: []rca.SignatureVerdict{
			{Signature: "resource_pressure", Verdict: signatures.Supported, HypothesisID: "h1"},
			{Signature: "pool_exhaustion", Verdict: signatures.Contradicted, Reasons: []string{"the pool kept 60% headroom"}, Contradicting: []string{"cpu"}, Contradiction: rca.ContradictionConnected},
			{Signature: "database_wait", Verdict: signatures.MissingEvidence},
		}}},
		Coverage:         []rca.Coverage{{Evidence: "monitor_sources", Status: rca.CoveragePartial, Detail: "1 of 2 sources"}, {Evidence: "intervals", Status: rca.CoverageComplete}},
		CoverageGuidance: []rca.CoverageGuidance{{Signature: "database_wait", Text: "Nothing measured it.", Suggestions: []rca.CoverageSuggestion{{Text: "Connect the database's monitoring."}}}},
		Limitations:      []rca.Limitation{{Code: rca.LimitationDeviceHubRTTUnavailable, Detail: "no hub round trip was recorded"}},
	}
}

func narrativeOf(a *rca.Assessment) *RCANarrative { return newRCANarrative(a, newRCASeriesWords(a)) }

func narrativeLines(n *RCANarrative) []string {
	var out []string
	for _, c := range n.Claims {
		out = append(out, c.Kind+": "+c.Text)
	}
	return out
}

func unsupportedNarrativeAssessment(outcome string) *rca.Assessment {
	a := narrativeTestAssessment("")
	a.Outcome, a.Hypotheses, a.UnexplainedSymptoms = outcome, nil, []string{"slow", "login"}
	return a
}

func noSymptomNarrativeAssessment() *rca.Assessment {
	return &rca.Assessment{AnalysisID: "rca-1", Outcome: rca.OutcomeNoSupportedHypothesis, Validity: rca.Validity{Verdict: rca.ValidityValid}, Detection: rca.Detection{SeriesEvaluated: 12}}
}

const narrativeTestWhen = "when: Checkout · p95 latency began to change at Oct 5, 2026, 12:03:20 PM UTC ± 10 s and had recovered by Oct 5, 2026, 12:06:20 PM UTC."
const narrativeTestMagnitude = "magnitude: Checkout · p95 latency rose by 300 ms against the baseline run. It breached Checkout: p95 duration ≤ 500 ms, observed 900 ms, 400 ms (80%) past it."
const narrativeTestImpact = " Major impact: an SLA was breached, and how much of the run was affected is not known."
const narrativeTestRuledOut = "ruled_out: Pool exhaustion (the pool kept 60% headroom)."

var narrativeTestMissing = []string{
	"missing: Evidence with gaps: monitor sources (partial, 1 of 2 sources).",
	"missing: About the devices: device hub round trip not measured: no hub round trip was recorded.",
	"missing: Causes that could not be judged: database wait.",
}

func TestRCANarrativeGolden(t *testing.T) {
	supported := func(sure string) []string {
		return append([]string{
			"what: Resource pressure is the leading hypothesis: cpu.time · Dynatrace (+60 pts) began before Checkout · p95 latency. It can account for what follows from it: a slow query.",
			narrativeTestWhen, narrativeTestMagnitude + narrativeTestImpact,
			"affected: It covers Checkout · p95 latency. No supported cause explains Login · error rate. Devices: Pixel 8 (missed 30 of 40); Pixel 9.",
			"certainty: " + sure + " confidence: the evidence began before the symptom.",
			narrativeTestRuledOut,
			"next_check: Look for what would disprove resource pressure: CPU stays below saturation.",
			"next_check: On Pixel 9, compare CPU and memory with their limits and requests, before and during the symptom.",
			"next_check: On Pixel 9, find the process or container that uses the most and whether its work per request grew.",
			"next_check: To judge database wait too: connect the database's monitoring.",
		}, narrativeTestMissing...)
	}
	for name, tc := range map[string]struct {
		assessment         *rca.Assessment
		template, headline string
		claims             []string
	}{
		"high":   {narrativeTestAssessment(rca.ConfidenceHigh), rcaNarrativeSupported, "Checkout · p95 latency rose by 300 ms, most likely caused by resource pressure (high confidence).", supported("High")},
		"medium": {narrativeTestAssessment(rca.ConfidenceMedium), rcaNarrativeSupported, "Checkout · p95 latency rose by 300 ms, consistent with resource pressure (medium confidence).", supported("Medium")},
		"low":    {narrativeTestAssessment(rca.ConfidenceLow), rcaNarrativeSupported, "Checkout · p95 latency rose by 300 ms, which coincided with resource pressure (low confidence).", supported("Low")},
		"no supported hypothesis": {unsupportedNarrativeAssessment(rca.OutcomeNoSupportedHypothesis), rcaNarrativeUnsupported,
			"Checkout · p95 latency rose by 300 ms, and the evidence supports no cause for it. The same holds for 1 other change or breached target.", append([]string{
				"what: Checkout · p95 latency rose by 300 ms. No known cause that was judged is supported.", narrativeTestWhen, narrativeTestMagnitude,
				"affected: Changed or breached: Checkout · p95 latency; Login · error rate. Devices: Pixel 8 (missed 30 of 40).",
				"certainty: The run is valid, so its results can be relied on.", narrativeTestRuledOut,
				"next_check: Measure what could not be judged: for database wait, connect the database's monitoring.",
			}, narrativeTestMissing...)},
		"insufficient evidence": {unsupportedNarrativeAssessment(rca.OutcomeInsufficientEvidence), rcaNarrativeInsufficient,
			"Checkout · p95 latency rose by 300 ms, but there was too little evidence to judge any cause. The same holds for 1 other change or breached target.", append([]string{
				"what: Checkout · p95 latency rose by 300 ms. Too little was measured to say what caused a change.", narrativeTestWhen, narrativeTestMagnitude,
				"affected: Changed or breached: Checkout · p95 latency; Login · error rate. Devices: Pixel 8 (missed 30 of 40).",
				"certainty: The run is valid, so its results can be relied on.", narrativeTestRuledOut,
				"next_check: Measure what could not be judged: for database wait, connect the database's monitoring.",
			}, narrativeTestMissing...)},
		"no symptom": {noSymptomNarrativeAssessment(), rcaNarrativeNoSymptom, "No change to explain was found in this run's results.",
			[]string{"what: Of 12 series judged, none that measures the run's results is known to have changed for the worse by more than chance explains.", "certainty: The run is valid, so its results can be relied on."}},
	} {
		got := narrativeOf(tc.assessment)
		if got.Version != rcaNarrativeVersion || got.Template != tc.template || got.Headline != tc.headline {
			t.Errorf("%s: %s %q", name, got.Template, got.Headline)
		}
		if lines := narrativeLines(got); !slices.Equal(lines, tc.claims) {
			t.Errorf("%s:\n got %s\nwant %s", name, strings.Join(lines, "\n     "), strings.Join(tc.claims, "\n     "))
		}
	}
}

// Every claim but a missing one says what it rests on, each value is of a
// reference, and no wording claims more than the evidence.
func TestRCANarrativeClaimsAreReferenced(t *testing.T) {
	invalid := narrativeTestAssessment(rca.ConfidenceMedium)
	invalid.Validity = rca.Validity{Verdict: rca.ValidityInvalid, Reasons: []string{rca.RuleGeneratorCPU}}
	state := unsupportedNarrativeAssessment(rca.OutcomeNoSupportedHypothesis)
	state.Anomalies, state.StateSymptoms = nil, []rca.StateSymptom{{Target: rca.Target{ID: "slow", Name: "Checkout", Metric: "p95_duration_ms", Comparator: "lte", Threshold: 500, Unit: "ms", Status: rca.TargetFail}, State: rca.StateNoOnset}}
	infinite := narrativeTestAssessment(rca.ConfidenceHigh)
	infinite.Anomalies[1].Effect = math.Inf(1)
	for name, a := range map[string]*rca.Assessment{
		"supported": narrativeTestAssessment(rca.ConfidenceHigh), "invalid": invalid, "state": state, "infinite": infinite, "no symptom": noSymptomNarrativeAssessment(),
		"unsupported": unsupportedNarrativeAssessment(rca.OutcomeNoSupportedHypothesis), "insufficient": unsupportedNarrativeAssessment(rca.OutcomeInsufficientEvidence),
		"nothing": {AnalysisID: "rca-1", Outcome: rca.OutcomeInsufficientEvidence}, "report fixture": reportRootCauseTestAssessment(),
	} {
		n := narrativeOf(a)
		if n.Headline == "" || len(n.Claims) == 0 {
			t.Errorf("%s: %+v", name, n)
		}
		if body, err := json.Marshal(n); err != nil || strings.Contains(strings.ToLower(string(body)), "root cause is") {
			t.Errorf("%s: %v %s", name, err, body)
		}
		for _, c := range n.Claims {
			if len(c.References) == 0 && c.Kind != rcaClaimMissing || slices.Contains(c.References, "") {
				t.Errorf("%s: %s has no reference: %s", name, c.Kind, c.Text)
			}
			if rcaClaimTitles[c.Kind] == "" || !strings.HasSuffix(c.Text, ".") || strings.Contains(c.Text, "..") {
				t.Errorf("%s: %+v", name, c)
			}
			for _, v := range c.Values {
				if !slices.Contains(c.References, v.Reference) || v.Field == "" || (v.Value == nil) == (v.At == nil) || v.At != nil && !strings.Contains(c.Text, v.Text) {
					t.Errorf("%s: value %+v of %+v", name, v, c)
				}
			}
		}
	}
	n := narrativeOf(invalid)
	if !strings.HasPrefix(n.Headline, "The run is invalid (a load generator held high CPU), so its results may not describe the system under test. Checkout") || n.Claims[0].Kind != rcaClaimCertainty {
		t.Errorf("an invalid run does not lead with that: %q %+v", n.Headline, n.Claims[0])
	}
}

func TestRCANarrativeEdgeCases(t *testing.T) {
	headline := func(change func(*rca.Assessment)) string {
		a := narrativeTestAssessment(rca.ConfidenceHigh)
		change(a)
		return narrativeOf(a).Headline
	}
	tie := func(a *rca.Assessment) *rca.Hypothesis {
		h := &a.Hypotheses[1]
		h.Confidence, h.Score, h.SecondaryTo = rca.ConfidenceHigh, 3, ""
		return h
	}
	const lead = "Checkout · p95 latency rose by 300 ms, most likely caused by resource pressure"
	target := rca.Target{ID: "slow", Name: "Checkout", Metric: "p95_duration_ms", Comparator: "lte", Threshold: 500, Unit: "ms", Status: rca.TargetFail}
	for name, tc := range map[string]struct {
		change func(*rca.Assessment)
		want   string
	}{
		"equal scores name both":        {func(a *rca.Assessment) { tie(a) }, lead + " or a slow query (high confidence)."},
		"equal scores, one earned more": {func(a *rca.Assessment) { tie(a); a.Hypotheses[0].ConfidenceCap = &rca.ConfidenceCap{Reason: "suspect"} }, lead + " (high confidence)."},
		"an improvement beside it": {func(a *rca.Assessment) {
			*a = *unsupportedNarrativeAssessment(rca.OutcomeNoSupportedHypothesis)
			a.Anomalies = append(a.Anomalies, rca.Anomaly{ID: "better", Role: rca.RoleSymptom, Series: "transaction/Search/p95_ms", Direction: rca.DirectionDecrease, Effect: -300, Unit: "ms", PeakZ: -90})
		}, "Checkout · p95 latency rose by 300 ms, and the evidence supports no cause for it. The same holds for 1 other change or breached target."},
		"only improvements": {func(a *rca.Assessment) {
			*a = *noSymptomNarrativeAssessment()
			a.Anomalies = []rca.Anomaly{{ID: "better", Role: rca.RoleSymptom, Series: "transaction/Search/p95_ms", Direction: rca.DirectionDecrease, Effect: -300, Unit: "ms", PeakZ: -90},
				{ID: "more", Role: rca.RoleSymptom, Series: "transaction/Search/throughput", Direction: rca.DirectionIncrease, Effect: 3, Unit: "1/s", PeakZ: 9}}
		}, "No change to explain was found in this run's results."},
		"less throughput": {func(a *rca.Assessment) {
			*a = *noSymptomNarrativeAssessment()
			a.Anomalies = []rca.Anomaly{{ID: "less", Role: rca.RoleSymptom, Series: "transaction/Search/throughput", Direction: rca.DirectionDecrease, Effect: -3, Unit: "1/s", PeakZ: -9}}
		}, "Search · throughput fell by 3/s, and the evidence supports no cause for it."},
		"equal scores, another symptom": {func(a *rca.Assessment) { tie(a).ConfidenceSymptom = "login" }, lead + " (high confidence). As well supported: Login · error rate rose by 4 pts, most likely caused by a slow query (high confidence)."},
		"a consequence is no equal":     {func(a *rca.Assessment) { tie(a).SecondaryTo = "h1" }, lead + " (high confidence)."},
		"a dependency before its cause": {func(a *rca.Assessment) {
			tie(a).ConfidenceReasons = []string{rca.ReasonCauseBehind + "resource_pressure"}
		}, lead + " (high confidence)."},
		"a symptom cut from the list": {func(a *rca.Assessment) { a.Anomalies = a.Anomalies[:1] }, "Checkout · p95 latency changed, most likely caused by resource pressure (high confidence)."},
		"nor in the verdicts":         {func(a *rca.Assessment) { a.Anomalies, a.Verdicts = nil, nil }, "A change no longer listed in the analysis changed, most likely caused by resource pressure (high confidence)."},
		"a breached target": {func(a *rca.Assessment) {
			a.Anomalies, a.StateSymptoms = nil, []rca.StateSymptom{{Target: target, State: rca.StateNoOnset}}
		}, "The run failed a target (Checkout: p95 duration ≤ 500 ms), most likely caused by resource pressure (high confidence)."},
		"a tail": {func(a *rca.Assessment) { a.Anomalies[1].Pattern = rca.PatternTail }, "Checkout · p95 latency rose by 300 ms for the slowest results only, most likely caused by resource pressure (high confidence)."},
		"a fall": {func(a *rca.Assessment) { a.Anomalies[1].Effect = -300 }, "Checkout · p95 latency fell by 300 ms, most likely caused by resource pressure (high confidence)."},
		"trimmed, without a symptom": {func(a *rca.Assessment) {
			*a = *noSymptomNarrativeAssessment()
			a.Limitations = []rca.Limitation{{Code: rca.LimitationAssessmentTrimmed}}
		}, "The analysis lists no change in this run's results, but it was cut to fit its size limit, so one may be missing."},
		"breached, without a symptom": {func(a *rca.Assessment) {
			*a = *noSymptomNarrativeAssessment()
			a.Acceptance.Status = rca.AcceptanceBreached
		}, "No change to explain was found in this run's results. The run did breach its acceptance criteria."},
		"a failed target beside changes": {func(a *rca.Assessment) {
			*a = *unsupportedNarrativeAssessment(rca.OutcomeNoSupportedHypothesis)
			beside := target
			beside.ID = "t"
			a.StateSymptoms = []rca.StateSymptom{{Target: beside}}
		}, "Checkout · p95 latency rose by 300 ms, and the evidence supports no cause for it. The same holds for 1 other change or breached target. The run failed one target without a change that explains it: Checkout: p95 duration ≤ 500 ms."},
	} {
		if got := headline(tc.change); got != tc.want {
			t.Errorf("%s: %q", name, got)
		}
	}
	a := narrativeTestAssessment(rca.ConfidenceHigh)
	a.Anomalies[1].Recovered = false
	if text := strings.Join(narrativeLines(narrativeOf(a)), "\n"); !strings.Contains(text, "± 10 s and had not recovered when its load level ended at Oct 5, 2026, 12:06:20 PM UTC.") {
		t.Errorf("unrecovered: %s", text)
	}
	a.Anomalies[1].Superseded = true
	if text := strings.Join(narrativeLines(narrativeOf(a)), "\n"); !strings.Contains(text, "± 10 s and had not recovered by Oct 5, 2026, 12:06:20 PM UTC, when a larger change took over.") || strings.Contains(text, "load level ended") {
		t.Errorf("superseded: %s", text)
	}
	a.Anomalies, a.Verdicts = nil, nil
	if body, _ := json.Marshal(narrativeLines(narrativeOf(a))); regexp.MustCompile(`\b(cpu|slow|login)\b[^ ]`).Match(body) {
		t.Errorf("an ID is printed: %s", body)
	}
}

// A change against the baseline run that was there from the start of its load level
// did not begin at its onset.
func TestRCANarrativeOfARunSlowThroughout(t *testing.T) {
	a := narrativeTestAssessment(rca.ConfidenceHigh)
	onset := a.Anomalies[1].Onset
	a.Detection.Params.LevelSettle = 30 * time.Second
	a.Detection.Levels = []rca.LoadLevel{{Start: onset.Add(-30 * time.Second), End: onset.Add(time.Hour)}}
	said := func() (string, string) {
		return strings.Join(narrativeLines(narrativeOf(a)), "\n"), rcaAnswerLine(a, &onset)
	}
	text, line := said()
	if !strings.Contains(text, "already differed from the baseline run when its load level was first judged, at Oct 5, 2026, 12:03:20 PM UTC ± 10 s and had recovered") || strings.Contains(text, "began to change at") ||
		!strings.Contains(line, "since its load level began, judged from 12:03 UTC") {
		t.Errorf("%s\n%s", text, line)
	}
	a.Detection.Levels[0].Start = onset.Add(-10 * time.Minute)
	if text, line := said(); !strings.Contains(text, "began to change at") || !strings.Contains(line, " from 12:03 UTC") {
		t.Errorf("changed later: %s\n%s", text, line)
	}
	a.Detection.Levels[0].Start, a.Anomalies[1].Scope = onset.Add(-30*time.Second), rca.ScopeTime
	if text, _ := said(); !strings.Contains(text, "began to change at") {
		t.Errorf("within the run: %s", text)
	}
}

// A cause inside a sentence is a noun phrase, whichever signature it is.
func TestRCANarrativeCauseNouns(t *testing.T) {
	titles := map[string]bool{}
	for _, s := range signatures.All() {
		titles[s.Name] = true
		noun := rcaCauseNoun(s.Name)
		if first := noun[:1]; first != strings.ToLower(first) && noun[:2] != strings.ToUpper(noun[:2]) {
			t.Errorf("%s: %q", s.Name, noun)
		}
	}
	for name := range rcaCauseNouns {
		if !titles[name] {
			t.Errorf("%s is no signature", name)
		}
	}
}

// Documents put their own zone's times in a claim; the API and the tables keep
// UTC.
func TestRCANarrativeTimesFollowTheReportZone(t *testing.T) {
	location, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip(err)
	}
	view := reportRootCauseFromV2(narrativeTestAssessment(rca.ConfidenceHigh), nil)
	facts := fmt.Sprint(reportRootCauseFacts(&view, location))
	if !strings.Contains(facts, "Oct 5, 2026, 7:03:20 AM CDT ± 10 s and had recovered by Oct 5, 2026, 7:06:20 AM CDT") || strings.Contains(facts, "UTC") {
		t.Errorf("%s", facts)
	}
	if !strings.Contains(view.Narrative.Claims[1].Text, "12:03:20 PM UTC") {
		t.Errorf("%+v", view.Narrative.Claims[1])
	}
}

// Every surface leads with the same sentence.
func TestRCANarrativeHeadlineIsTheSameEverywhere(t *testing.T) {
	a := narrativeTestAssessment(rca.ConfidenceMedium)
	view := reportRootCauseFromV2(a, nil)
	want := view.Narrative.Headline
	if view.Summary != want {
		t.Fatalf("summary %q", view.Summary)
	}
	report := consistencyMatrixReport()
	report.RootCauseView = &view
	for format, text := range rcaExportTexts(t, report, "engineer") {
		said := want
		if format == "pdf" {
			said = pdfASCIIText(want)
		}
		// A slide breaks no sentence, and the CSV quotes one with a comma.
		if !strings.Contains(text, said) {
			t.Errorf("%s does not say %q", format, said)
		}
	}
	if headline, top := rcaSummaryAnswer(a); headline != want || len(top) == 0 || top[0].ID != "h1" {
		t.Errorf("summary answer %q %+v", headline, top)
	}
	if got := ciRootCauseText(&ciRunRootCause{State: "completed", Outcome: "supported", TopHypothesis: "Resource pressure", Headline: want}); got != want {
		t.Errorf("CI %q", got)
	}
}

// A stored analysis is told when it is read, with the note its archive needs.
func TestRCANarrativeIsInTheAnalysisResponse(t *testing.T) {
	server, _ := rcaTestServer(t)
	t.Setenv(envRCAV2PresentProjects, storage.DefaultProjectID)
	a := completedRCAAssessment(t, server, "rca-run", nil)
	store := server.store.(storage.RCAStore)
	stored, err := store.GetRCAAnalysis(storage.DefaultProjectID, "rca-run", a.AnalysisID)
	if err != nil || stored == nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored.Payload), rcaNarrativeVersion) {
		t.Error("the narrative is stored")
	}
	out := server.currentRCAAnalysisResponse(context.Background(), stored)
	if out.View == nil || out.View.Narrative == nil || out.View.Summary != out.View.Narrative.Headline || !reflect.DeepEqual(out.View.Narrative, narrativeOf(out.Assessment)) {
		t.Fatalf("%+v", out.View)
	}
	summary := server.rootCauseSummaries(context.Background(), storage.DefaultProjectID, []string{"rca-run"})["rca-run"]
	if ci := server.ciRunRootCause(context.Background(), &ManagedTest{ID: "rca-run", ProjectID: storage.DefaultProjectID}); summary.Headline != out.View.Summary || ci == nil || ci.Headline != out.View.Summary {
		t.Fatalf("summary %q, CI %+v, view %q", summary.Headline, ci, out.View.Summary)
	}
}

// The headline names the place among causes that are as well supported.
func TestRCANarrativeHeadlineNamesThePlaceAmongLeads(t *testing.T) {
	a := narrativeTestAssessment(rca.ConfidenceMedium)
	place := a.Hypotheses[0]
	place.ID, place.Signature, place.LocatesOnly = "place", "downstream_slowdown", true
	a.Hypotheses = append([]rca.Hypothesis{place}, a.Hypotheses...)
	want := " Of a slow dependency, only the place is known: that is where the run's own requests changed; what caused it there is not known."
	if n := narrativeOf(a); !strings.Contains(n.Headline, "a slow dependency or resource pressure") || !strings.HasSuffix(n.Headline, want) {
		t.Fatal(n.Headline)
	}
}

// A cause known from the symptom's own requests is a place: the answer says so.
func TestRCANarrativeSaysThatAPlaceIsNoCause(t *testing.T) {
	for _, tc := range []struct {
		only       bool
		confidence string
		said       bool
	}{{true, rca.ConfidenceHigh, true}, {true, rca.ConfidenceMedium, true}, {true, rca.ConfidenceLow, false}, {false, rca.ConfidenceMedium, false}} {
		only := tc.only
		a := narrativeTestAssessment(tc.confidence)
		a.Hypotheses[0].Signature, a.Hypotheses[0].LocatesOnly = "downstream_slowdown", only
		a.Hypotheses[0].ConfidenceReasons = []string{rca.ReasonSameRequests}
		a.Hypotheses[0].Chain[0].Relation = rca.RelationSameRequests
		n := narrativeOf(a)
		what := ""
		for _, c := range n.Claims {
			if c.Kind == rcaClaimWhat {
				what += c.Text
			}
		}
		if strings.HasSuffix(n.Headline, rcaLocatesOnlyText) != tc.said || strings.Contains(what, rcaLocatesOnlyText) != tc.said || !strings.Contains(what, "is measured on the same requests as") {
			t.Errorf("%+v: %q %q", tc, n.Headline, what)
		}
	}
}

// What the reader is told first leaves out neither a disproof that was observed, nor
// doubt about the run, nor what was not judged.
func TestRCANarrativeTellsItsDoubts(t *testing.T) {
	disproved := narrativeTestAssessment(rca.ConfidenceHigh)
	disproved.Hypotheses[0].FalsificationResult = &rca.FalsificationResult{Status: signatures.FalsificationFails, Reason: "CPU stayed below saturation"}
	disproved.Acceptance.Status = rca.AcceptanceBreached
	suspect := narrativeTestAssessment(rca.ConfidenceHigh)
	suspect.Validity = rca.Validity{Verdict: rca.ValiditySuspect, Reasons: []string{rca.RuleGeneratorCPU}}
	unknown := narrativeTestAssessment(rca.ConfidenceHigh)
	unknown.Validity = rca.Validity{Verdict: rca.ValidityUnknown}
	partial := noSymptomNarrativeAssessment()
	partial.Detection.Status = rca.DetectionPartial
	partial.Limitations = []rca.Limitation{{Code: rca.LimitationBudgetTruncated, Detail: "series: 500 of 900"}, {Code: rca.LimitationBudgetTruncated, Detail: "graph_nodes: 5 of 9"}}
	cut := narrativeTestAssessment(rca.ConfidenceHigh)
	cut.Hypotheses = nil
	const rose = "Checkout · p95 latency rose by 300 ms"
	for name, tc := range map[string]struct {
		a              *rca.Assessment
		headline, line string
	}{
		"disproved": {disproved, rose + ", which coincided with resource pressure. The cause is unsettled: what would disprove resource pressure was observed.", ""},
		"suspect": {suspect, rose + ", most likely caused by resource pressure (high confidence). The run is suspect.",
			"certainty: The run is suspect (a load generator held high CPU), so its results may not describe the system under test."},
		"unknown": {unknown, rose + ", most likely caused by resource pressure (high confidence).", "certainty: Whether the run is valid is not known."},
		"partial": {partial, "No change to explain was found in what was judged of this run's results, but not all of it was judged.",
			"missing: Not all of what was measured was judged for changes: series, 500 of 900."},
		"cut to fit": {cut, rose + ". The analysis supports a cause, but was cut to fit its size limit and no longer lists it.", "what: " + rose + ". The supported cause is no longer listed."},
	} {
		n := narrativeOf(tc.a)
		if lines := narrativeLines(n); n.Headline != tc.headline || tc.line != "" && !slices.Contains(lines, tc.line) {
			t.Errorf("%s: %q\n%s", name, n.Headline, strings.Join(lines, "\n"))
		}
	}
	if view := reportRootCauseFromV2(disproved, nil); !strings.Contains(view.Decision, "until the cause is settled (what would disprove the likely one was observed)") {
		t.Errorf("the decision is %q", view.Decision)
	}
	if got := rcaAnswerLine(disproved, nil); !strings.HasSuffix(got, "Resource pressure, high confidence, but its disproof check was met") {
		t.Errorf("the answer is %q", got)
	}
	if got := rcaAnswerLine(suspect, nil); !strings.HasPrefix(got, "Suspect run: Checkout") {
		t.Errorf("the answer is %q", got)
	}
}

// A falsification says what is wrong already, and a reason keeps the names it holds.
func TestRCANarrativeKeepsNamesAndSaysWrongOnce(t *testing.T) {
	a := narrativeTestAssessment(rca.ConfidenceHigh)
	a.Anomalies[0].Series = "monitor/Dynatrace/CPU_Usage"
	h := &a.Hypotheses[0]
	h.Falsification = "This is wrong if CPU stays below saturation"
	h.ConfidenceReasons = []string{a.Anomalies[1].Series + " bends between 10 and 20 vusers"}
	text := strings.Join(narrativeLines(narrativeOf(a)), "\n")
	for _, want := range []string{"Look for what would disprove resource pressure: CPU stays below saturation.", "confidence: Checkout · p95 latency bends between"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
}
