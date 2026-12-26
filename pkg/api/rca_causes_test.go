package api

import (
	"encoding/csv"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// causesTestAssessment: three symptoms whose verdicts differ.
func causesTestAssessment() *rca.Assessment {
	const against, weak = rca.ContradictionConnected, rca.ContradictionWeak
	verdicts := func(symptom string, na []string, list ...rca.SignatureVerdict) rca.SymptomVerdicts {
		return rca.SymptomVerdicts{Symptom: symptom, Series: "transaction/" + symptom + "/p95_ms", NotApplicable: na, Signatures: list}
	}
	return &rca.Assessment{
		AnalysisID: "rca-1", Outcome: rca.OutcomeSupported, Validity: rca.Validity{Verdict: rca.ValidityValid}, Inputs: rca.InputDigests{Engine: rcaEngineVersion},
		Anomalies:  []rca.Anomaly{{ID: "slow", Role: rca.RoleSymptom, Series: "transaction/slow/p95_ms", Effect: 300, Unit: "ms"}, {ID: "late", Role: rca.RoleCause, Series: "monitor/dynatrace/dt/gc/abcdef012345"}},
		Hypotheses: []rca.Hypothesis{{ID: "h1", Rank: 1, Signature: "resource_pressure", Symptoms: []string{"slow"}, Confidence: rca.ConfidenceHigh}, {ID: "h2", Rank: 2, Signature: "change_introduced", Symptoms: []string{"errors"}, Confidence: rca.ConfidenceLow}},
		Verdicts: []rca.SymptomVerdicts{
			verdicts("slow", []string{"capacity_limit", "change_introduced"},
				rca.SignatureVerdict{Signature: "resource_pressure", Verdict: signatures.Supported, HypothesisID: "h1", Supporting: []string{"late"}},
				rca.SignatureVerdict{Signature: "provider_event", Verdict: signatures.Supported, HypothesisID: "h1"},
				rca.SignatureVerdict{Signature: "garbage_collection", Verdict: signatures.Contradicted, Contradiction: against, Score: -.5, Reasons: []string{"gc changed only after the symptom began"}, Contradicting: []string{"late", "trimmed"}},
				rca.SignatureVerdict{Signature: "pool_exhaustion", Verdict: signatures.Contradicted, Contradiction: against, Score: -1, Reasons: []string{"the pool kept 60% headroom"}},
				rca.SignatureVerdict{Signature: "retries", Verdict: signatures.Contradicted, Contradiction: weak, Score: -.1, Reasons: []string{"retries stayed within its baseline"}},
				rca.SignatureVerdict{Signature: "database_wait", Verdict: signatures.MissingEvidence, Missing: []string{signatures.KindDBWait}},
				rca.SignatureVerdict{Signature: "device_thermal", Verdict: signatures.MissingEvidence, Missing: []string{signatures.KindDeviceTemperature}},
				rca.SignatureVerdict{Signature: "slow_query", Verdict: signatures.MissingEvidence, Missing: []string{signatures.KindDBQueryTime}}),
			verdicts("errors", []string{"capacity_limit", "change_introduced"},
				rca.SignatureVerdict{Signature: "resource_pressure", Verdict: signatures.Contradicted, Contradiction: against, Score: -2, Reasons: []string{"cpu stayed within its baseline"}},
				rca.SignatureVerdict{Signature: "garbage_collection", Verdict: signatures.MissingEvidence, Reasons: []string{"gc was not judged through the symptom's window"}},
				rca.SignatureVerdict{Signature: "pool_exhaustion", Verdict: signatures.Contradicted, Contradiction: against, Score: -.2, Reasons: []string{"the pool kept 40% headroom"}},
				rca.SignatureVerdict{Signature: "retries", Verdict: signatures.Supported, Reasons: []string{rca.ReasonConnectedElsewhere}}),
			verdicts("fewer", []string{"capacity_limit", "change_introduced", "garbage_collection"},
				rca.SignatureVerdict{Signature: "resource_pressure", Verdict: signatures.MissingEvidence, Missing: []string{signatures.KindCPU}},
				rca.SignatureVerdict{Signature: "pool_exhaustion", Verdict: signatures.Contradicted, Contradiction: weak, Reasons: []string{"pool stayed within its baseline"}}),
		},
		CoverageGuidance: []rca.CoverageGuidance{{Signature: "slow_query", MissingKinds: []string{signatures.KindDBQueryTime}, Text: "Nothing measured the statements' time.", Suggestions: []rca.CoverageSuggestion{{Text: "Connect the database's monitoring."}}}},
	}
}

// TestRCACauseFatesAggregateMixedVerdicts: a cause supported for any symptom is
// supported, one that connected evidence contradicts for any is ruled out, and
// the reason says for how many when they differ.
func TestRCACauseFatesAggregateMixedVerdicts(t *testing.T) {
	view := reportRootCauseFromV2(causesTestAssessment(), nil)
	var got []string
	for _, c := range view.Causes {
		got = append(got, fmt.Sprintf("%s %s %d/%d %q %v %v", c.Signature, c.Status, c.SymptomCount, c.ApplicableSymptomCount, c.Reason, c.References, c.MeasureWith))
	}
	want := []string{
		`provider_event supported 1/1 "Part of hypothesis #1 (high confidence)" [h1] []`,
		`resource_pressure supported 1/3 "Supported for 1 of 3 symptoms, ruled out for 1, not measured for 1. Hypothesis #1 (high confidence)" [h1 late] []`,
		`change_introduced supported 1/1 "Hypothesis #2 (low confidence)" [h2] []`,
		`pool_exhaustion ruled_out 2/3 "Ruled out for 2 of 3 symptoms, not supported (weak evidence) for 1. The pool kept 60% headroom" [] []`,
		`garbage_collection ruled_out 1/2 "Ruled out for 1 of 2 symptoms, not measured for 1. Gc changed only after the symptom began" [late] []`,
		`retries not_supported 2/2 "Retries stayed within its baseline" [] []`,
		`slow_query not_measured 1/1 "Nothing measured the statements' time" [] [Connect the database's monitoring.]`,
		`database_wait not_measured 1/1 "Nothing measured ` + guidanceKindLabel(signatures.KindDBWait) + `" [] []`,
		`device_thermal not_measured 1/1 "Nothing measured ` + guidanceKindLabel(signatures.KindDeviceTemperature) + `" [] []`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if want := "3 supported, 2 ruled out, 1 not supported (weak evidence), 3 not measured, 1 not applicable."; view.CausesSummary != want {
		t.Errorf("summary %q, want %q", view.CausesSummary, want)
	}
	var ruledOut, missing string
	for _, c := range view.Narrative.Claims {
		switch {
		case c.Kind == rcaClaimRuledOut:
			ruledOut = c.Text
		case strings.HasPrefix(c.Text, "Causes that could not"):
			missing = c.Text
		}
	}
	if ruledOut != "Pool exhaustion for 2 of 3 symptoms (the pool kept 60% headroom); Garbage collection for 1 of 2 symptoms (gc changed only after the symptom began)." || !strings.HasPrefix(missing, "Causes that could not be judged: slow query, database wait") {
		t.Errorf("the narrative says otherwise: %q %q", ruledOut, missing)
	}
}

// TestRCACausesSummarySaysWhyThereAreNone: an analysis that keeps no verdicts
// never reads as though nothing was ruled out.
func TestRCACausesSummarySaysWhyThereAreNone(t *testing.T) {
	const again = "Re-analyze the run to see ruled-out causes"
	for name, tc := range map[string]struct {
		change func(*rca.Assessment)
		want   string
		listed bool
	}{
		"before verdicts": {func(a *rca.Assessment) {
			a.Verdicts, a.Inputs.Engine = nil, "apexload.rca.engine.v9+validity.v2"
			a.Limitations = []rca.Limitation{{Code: rca.LimitationAssessmentTrimmed}}
		}, again, false},
		"no reason recorded": {func(a *rca.Assessment) { a.Verdicts = nil }, again, false},
		"stage skipped": {func(a *rca.Assessment) {
			a.Verdicts, a.Limitations = nil, []rca.Limitation{{Code: rca.LimitationStageSkipped, Detail: "hypotheses: the analysis budget ran out first"}}
		}, "Not judged: the analysis budget ran out first.", false},
		"cut": {func(a *rca.Assessment) {
			a.Verdicts, a.Limitations = nil, []rca.Limitation{{Code: rca.LimitationAssessmentTrimmed}}
		}, "Not listed: the analysis was cut", false},
		"nothing to explain": {func(a *rca.Assessment) {
			a.Verdicts, a.Limitations = nil, []rca.Limitation{{Code: rca.LimitationNoSymptoms}}
		}, "Not judged: there was no change to explain.", false},
		"some cut":    {func(a *rca.Assessment) { a.UnexplainedSymptoms = []string{"other"} }, "Only the verdicts for the 3 largest symptoms are kept.", true},
		"invalid run": {func(a *rca.Assessment) { a.Validity.Verdict = rca.ValidityInvalid }, "The run is invalid, so they may not hold", true},
		"before the connection was kept": {func(a *rca.Assessment) {
			for i := range a.Verdicts {
				for j := range a.Verdicts[i].Signatures {
					a.Verdicts[i].Signatures[j].Contradiction = ""
				}
			}
		}, "0 ruled out", true},
	} {
		a := causesTestAssessment()
		tc.change(a)
		view := reportRootCauseFromV2(a, nil)
		if !strings.Contains(view.CausesSummary, tc.want) || (len(view.Causes) > 0) != tc.listed {
			t.Errorf("%s: %d causes, %q", name, len(view.Causes), view.CausesSummary)
		}
	}
}

// TestRCACausesInEveryExport: the engineer's exports list each cause under its
// result, the executive's only count them, and the ZIP's table keeps its
// headers when it is empty.
func TestRCACausesInEveryExport(t *testing.T) {
	view := reportRootCauseFromV2(causesTestAssessment(), nil)
	report := consistencyMatrixReport()
	report.RootCauseView = &view
	for format, text := range rcaExportTexts(t, report, "engineer") {
		for _, want := range []string{"3 supported, 2 ruled out", "Pool exhaustion", "The pool kept 60% headroom", "Retries stayed within its baseline", "Connect the database's monitoring."} {
			if !strings.Contains(text, want) {
				t.Errorf("%s lacks %q", format, want)
			}
		}
	}
	for format, text := range rcaExportTexts(t, report, "executive") {
		if !strings.Contains(text, "3 supported, 2 ruled out") || strings.Contains(text, "Retries stayed within its baseline") {
			t.Errorf("the executive %s does more or less than count the causes", format)
		}
		if format != "zip" {
			continue
		}
		at := strings.Index(text, "run_id,analysis_id,revision,signature,title,status,reason")
		if at < 0 {
			t.Fatal("the ZIP has no headers for the causes")
		}
		if rows, err := csv.NewReader(strings.NewReader(strings.SplitN(text[at:], "\n\n", 2)[0])).ReadAll(); err != nil || len(rows) != 1 {
			t.Errorf("rows %v, %v", rows, err)
		}
	}
}

// TestPPTXCausesFitOneSlide: every known cause at once is on one slide, and the
// notes give each its reason.
func TestPPTXCausesFitOneSlide(t *testing.T) {
	var causes []ReportRootCauseCause
	for _, s := range signatures.All() {
		causes = append(causes, ReportRootCauseCause{Signature: s.Name, Title: s.Title, Status: rcaCauseNotSupported, Reason: "Because of " + s.Name, SymptomCount: 1, ApplicableSymptomCount: 1})
	}
	for _, n := range []int{1, pptxCauseRows, pptxCauseRows + 1, len(causes)} {
		table, notes := pptxCauseTable(causes[:n])
		slides := pptxSlidesForBlock(pptxBlock{Title: "Root cause", Server: true, Tables: []pptxTable{table}, Notes: notes})
		if len(slides) != 1 || len(table.Columns) > pptxMaxTableColumns || len(slides[0].Notes) != n+1 {
			t.Fatalf("%d causes: %d slides, %d columns, %d notes", n, len(slides), len(table.Columns), len(notes))
		}
		drawn := pptxSlideXML(slides[0], "", 1)
		for _, c := range causes[:n] {
			if !strings.Contains(drawn, ">"+c.Title+"<") {
				t.Errorf("%d causes: %s is not on the slide", n, c.Title)
			}
		}
		if strings.Count(drawn, "Not supported (weak evidence)") != n {
			t.Errorf("%d causes: a result is cut", n)
		}
	}
}
