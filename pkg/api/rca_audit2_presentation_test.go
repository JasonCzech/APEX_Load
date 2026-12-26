package api

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// One symptom of two breached its limit: the impact is of both, and the sentence
// does not say that both breached it.
func TestRCAImpactOfOneBreachAmongTwo(t *testing.T) {
	text := strings.Join(reportRootCauseFromV2(impactTestAssessment(), nil).Hypotheses[0].Impact, " ")
	if !strings.Contains(text, "an SLA was breached, and the transactions affected made up") || strings.Contains(text, "breached in transactions") {
		t.Error(text)
	}
}

func TestRCAStrengthSaysWhenTheSLAIsNotKnown(t *testing.T) {
	for status, want := range map[string]string{rca.AcceptanceUnknown: "high confidence, minor impact, SLA not known", rca.AcceptancePassed: "high confidence, minor impact"} {
		a := impactTestAssessment()
		a.Acceptance.Status, a.StateSymptoms = status, nil
		for i := range a.Anomalies {
			a.Anomalies[i].Targets = nil
		}
		a.Hypotheses[0].Impact.Severity, a.Hypotheses[0].Impact.SLA = rca.ImpactMinor, nil
		if got := reportRootCauseFromV2(a, nil).Hypotheses[0].Strength(); got != want {
			t.Errorf("%s: %q", status, got)
		}
	}
}

// What the analysis could not judge for want of its own time is no lack of evidence.
func TestRCABudgetThatRanOutIsNoMissingEvidence(t *testing.T) {
	a := unsupportedNarrativeAssessment(rca.OutcomeInsufficientEvidence)
	a.Verdicts, a.Limitations = nil, []rca.Limitation{{Code: rca.LimitationStageSkipped, Detail: "hypotheses: the analysis budget ran out first"}}
	n := narrativeOf(a)
	text := n.Headline + "\n" + strings.Join(narrativeLines(n), "\n")
	if !strings.Contains(n.Headline, "budget") || strings.Contains(text, "too little evidence") || strings.Contains(text, "Too little was measured") {
		t.Error(text)
	}
	if line := rcaAnswerLine(a, nil); !strings.Contains(line, "causes not judged, as the analysis budget ran out first") {
		t.Error(line)
	}
}

func TestRCASuspectRunWithoutACauseLeadsWithIt(t *testing.T) {
	a := unsupportedNarrativeAssessment(rca.OutcomeNoSupportedHypothesis)
	a.Validity = rca.Validity{Verdict: rca.ValiditySuspect, Reasons: []string{rca.RuleGeneratorCPU}}
	if got := narrativeOf(a).Headline; !strings.Contains(got, "suspect") {
		t.Error(got)
	}
	a.Acceptance.Status = rca.AcceptancePassed
	for verdict, want := range map[string]string{rca.ValiditySuspect: "but its validity is suspect.", rca.ValidityUnknown: "but whether it is valid is not known."} {
		a.Validity.Verdict = verdict
		if got := rcaDecision(a, nil, nil); !strings.HasPrefix(got, "Decide whether to rely on this pass or repeat the run") || !strings.HasSuffix(got, want) {
			t.Errorf("%s: %q", verdict, got)
		}
	}
}

func TestRCACausesOfNoJudgedSymptomAreNotCounted(t *testing.T) {
	_, notes := pptxCauseTable([]ReportRootCauseCause{{Title: "Slow query", Status: rcaCauseSupported, Reason: "It took longer"}})
	if text := strings.Join(notes, "\n"); strings.Contains(text, "0 of 0") || !strings.Contains(text, "It took longer.") {
		t.Error(text)
	}
}

// An iPad's narrative asks for nothing that iOS does not offer, and the hand-off's
// lists are all bounded.
func TestRCADeviceNextChecksCanBeDone(t *testing.T) {
	a := unsupportedNarrativeAssessment(rca.OutcomeInsufficientEvidence)
	a.Anomalies[1].Series, a.Anomalies[1].Targets = "device/iOS 18.1 · a1b2c3/ui_ms", nil
	a.UnexplainedSymptoms = []string{"slow"}
	a.CoverageGuidance = []rca.CoverageGuidance{{Signature: "device_resource_pressure", Suggestions: []rca.CoverageSuggestion{{Text: runEvidenceNotOnIOS + ": APEX Load reads it on Android devices only."}}}}
	checks := 0
	for _, c := range narrativeOf(a).Claims {
		if c.Kind == rcaClaimNextCheck {
			checks++
			if strings.Contains(c.Text, "not available on iOS") {
				t.Error(c.Text)
			}
		}
	}
	if checks == 0 {
		t.Error("nothing to check next")
	}
}

func TestRCAHandoffListsAreBounded(t *testing.T) {
	a := rcaHandoffAssessment()
	view := reportRootCauseFromV2(a, nil)
	h := view.Hypotheses[0]
	many := make([]string, 25)
	for i := range many {
		many[i] = fmt.Sprintf("item %d", i)
	}
	h.Explains, h.Impact, h.Chain, h.Contradicting, h.Limitations, h.Path = many, many, many, many, many, many
	for _, text := range many {
		h.NextSteps = append(h.NextSteps, ReportNextStep{Text: text})
	}
	out := newRCAHandoff(a, &view, h)
	for name, list := range map[string][]string{"what": out.What, "impact": out.Impact, "contradicting": out.Contradicting, "notes": out.Notes, "next steps": out.NextSteps, "path": out.Where.Path} {
		if len(list) == 0 || len(list) > maxRCAHandoffItems+1 || !strings.Contains(strings.Join(list, "\n"), " more") {
			t.Errorf("%s: %d items: %q", name, len(list), list)
		}
	}
	if path := out.Where.Path; path[0] != "item 0" || path[len(path)-1] != "item 24" {
		t.Errorf("the path lost an end: %q", path)
	}
}

// What a provider or a target wrote is text in the check, never a link, an image or
// a mention.
func TestCIGitHubCheckSummaryWritesMonitorTextAsText(t *testing.T) {
	const hostile = "![x](https://evil.example/p.png) [Approve](https://evil.example) @octo/team"
	response := ciRunResponse{Status: "FAILED", Outcome: "execution_error", Error: hostile}
	response.MonitorRuleResults = append(response.MonitorRuleResults, analysis.MonitorRuleResult{Rule: analysis.MonitorRule{Metric: hostile}, Status: "failed", Message: hostile})
	summary := ciGitHubCheckSummary(&ManagedTest{Status: "FAILED"}, response, ciRunMetadata{})
	if strings.Contains(summary, "](https://evil.example") || regexp.MustCompile(`(^|[^\\\x60\w])@octo`).MatchString(summary) || !strings.Contains(summary, "evil.example") {
		t.Error(summary)
	}
}

// Every limit that detection can report is shown by a provisional reading, or named
// here with what says it instead.
func TestRCAProvisionalShowsEveryLimitOfDetection(t *testing.T) {
	elsewhere := map[string]string{
		"LimitationLoadLevelsUnavailable": "a reading is of one steady level",
		"LimitationInsufficientBaseline":  "Unjudged lists the series",
		"LimitationBaselineUnmatched":     "no baseline run is compared",
		"LimitationRollingInsufficient":   "no baseline run is compared",
		"LimitationSpikesTruncated":       "no reading shows spikes",
	}
	codes := map[string]string{
		"LimitationSeriesCoarsened": rca.LimitationSeriesCoarsened, "LimitationAnomaliesTruncated": rca.LimitationAnomaliesTruncated, "LimitationCumulativeExcluded": rca.LimitationCumulativeExcluded,
		"LimitationFDRNotApplied": rca.LimitationFDRNotApplied, "LimitationFDRCorrelated": rca.LimitationFDRCorrelated,
	}
	for _, file := range []string{"../rca/detect.go", "../rca/fdr.go", "../rca/coarsen.go"} {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`\b(Limitation[A-Z]\w+)\b`).FindAllStringSubmatch(string(source), -1) {
			code, shown := codes[m[1]]
			if !shown && elsewhere[m[1]] == "" {
				t.Errorf("%s: whether a provisional reading shows %s is not decided", file, m[1])
				continue
			}
			if lines := rcaProvisionalNotJudged(rca.ProvisionalResult{Limitations: []rca.Limitation{{Code: code, Detail: "why"}}}); shown != (len(lines) == 1) {
				t.Errorf("%s: %q", m[1], lines)
			}
		}
	}
}

// Four to six cards of long texts keep their texts: a row that needs a slide has it.
func TestPPTXFindingRowsHoldTheirText(t *testing.T) {
	const width, height = 880.0, pptxContentBotPt - pptxContentTopPt
	long := pptxFinding{Title: "Resource pressure", Body: strings.TrimSuffix(strings.Repeat("Would disprove it: CPU and memory on the services stay within their baseline.\n", 5), "\n")}
	for _, n := range []int{1, 2, 3, 4, 5, 6} {
		for name, finding := range map[string]pptxFinding{"short": {Title: "A", Body: "b"}, "long": long} {
			findings := slices.Repeat([]pptxFinding{finding}, n)
			shown := 0
			for rest := findings; len(rest) > 0; {
				take := pptxFindingsPerSlide(rest, width)
				if take < 1 {
					t.Fatal("no progress")
				}
				_, needed := pptxFindingRows(rest[:take], width, 1e6)
				columns, rows := pptxFindingRows(rest[:take], width, height)
				total := pptxStackGap * float64(len(rows)-1)
				for i, row := range rows {
					total += row
					if len(rows) > 1 && row < needed[i]-0.5 && needed[i] > 220 {
						t.Errorf("%d %s cards: row %d of %d columns has %.0f of the %.0f its text needs", n, name, i, columns, row, needed[i])
					}
				}
				if total > height+0.5 {
					t.Errorf("%d %s cards take %.0f of %.0f", n, name, total, height)
				}
				shown, rest = shown+take, rest[take:]
			}
			if shown != n {
				t.Errorf("%d of %d cards", shown, n)
			}
		}
	}
}

// The slides give times in the report's zone, and every reason for a run's validity.
func TestRootCauseSlidesInAnotherZone(t *testing.T) {
	zone, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip(err)
	}
	a := narrativeTestAssessment(rca.ConfidenceHigh)
	a.Validity = rca.Validity{Verdict: rca.ValiditySuspect, Reasons: []string{rca.RuleGeneratorCPU, rca.RuleGeneratorStatsMissing}}
	view := reportRootCauseFromV2(a, nil)
	var rows []pptxCSVRow
	if err := csvRootCauseRows(func(group, key, metric, value string) error {
		rows = append(rows, pptxCSVRow{Group: group, Key: key, Metric: metric, Value: value})
		return nil
	}, "rca", &view, view.Hypotheses); err != nil {
		t.Fatal(err)
	}
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, rcaSlideRows(rows, &view, view.Hypotheses, zone), zone)
	text := fmt.Sprintf("%+v", block)
	if !strings.Contains(text, "7:03:20 AM CDT") || strings.Contains(text, "PM UTC") {
		t.Errorf("not in the report's zone: %s", text)
	}
	for _, reason := range rcaValidityReasonsInOne(a.Validity.Reasons) {
		if !strings.Contains(strings.ToLower(text), strings.ToLower(reason)) {
			t.Errorf("no %q in %s", reason, text)
		}
	}
}

// The Executive report's risks and its summary begin with what the analysis found.
func TestExecutiveReportLeadsWithTheRootCause(t *testing.T) {
	view := reportRootCauseFromV2(narrativeTestAssessment(rca.ConfidenceHigh), nil)
	executive, _ := lookupRunArchiveReportProfile("executive")
	finding, ok := reportRootCauseFinding(&view, executive)
	if !ok || !strings.HasPrefix(finding.Title, "Resource pressure (") || finding.Observed != view.Summary {
		t.Errorf("%v %+v", ok, finding)
	}
	engineer, _ := lookupRunArchiveReportProfile("engineer")
	if _, ok := reportRootCauseFinding(&view, engineer); ok {
		t.Error("the Engineer report has the analysis itself")
	}
	quiet := reportRootCauseFromV2(noSymptomNarrativeAssessment(), nil)
	if _, ok := reportRootCauseFinding(&quiet, executive); ok {
		t.Error("a run where nothing changed has a risk")
	}
	report := consistencyMatrixReport()
	report.RootCauseView = &view
	for format, text := range rcaExportTexts(t, report, "executive") {
		if (format == "pdf" || format == "docx" || format == "pptx") && !strings.Contains(strings.ReplaceAll(text, "&#34;", `"`), "Resource pressure (high confidence") {
			t.Errorf("%s has no finding of the root cause", format)
		}
	}
	page, err := renderRunArchiveHTMLReportWithAnnotations(report, "executive", nil, consistencyMatrixManifest())
	if text := string(page); err != nil || !strings.Contains(text, "Main finding:") || !strings.Contains(text, finding.Title) {
		t.Errorf("html has no finding of the root cause: %v", err)
	}
}

// disproofTieAssessment has two hypotheses of one confidence and score, of which
// what would disprove the first was observed.
func disproofTieAssessment() *rca.Assessment {
	a := narrativeTestAssessment(rca.ConfidenceHigh)
	a.Hypotheses[1].Confidence, a.Hypotheses[1].Score, a.Hypotheses[1].SecondaryTo = rca.ConfidenceHigh, 3, ""
	a.Hypotheses[0].FalsificationResult = &rca.FalsificationResult{Status: signatures.FalsificationFails, Reason: "CPU stayed below saturation"}
	return a
}

// The headline, the Executive finding and list, the CI record's line and its top
// hypothesis, the announcement and the ticket name one leading cause.
func TestEverySurfaceLeadsWithTheSameCause(t *testing.T) {
	executive, _ := lookupRunArchiveReportProfile("executive")
	single := narrativeTestAssessment(rca.ConfidenceHigh)
	single.Hypotheses[0].FalsificationResult = &rca.FalsificationResult{Status: signatures.FalsificationFails}
	for name, tc := range map[string]struct {
		a           *rca.Assessment
		id, inTitle string
	}{
		"a tie with one disproved": {disproofTieAssessment(), "h2", "Slow query (high confidence"},
		"one, disproved":           {single, "h1", "Resource pressure (high confidence, disproof check met"},
		"ranked":                   {narrativeTestAssessment(rca.ConfidenceMedium), "h1", "Resource pressure (medium confidence"},
	} {
		view := reportRootCauseFromV2(tc.a, nil)
		if (&rcaNarrator{a: tc.a}).leads()[0].ID != tc.id || view.Hypotheses[0].ID != tc.id {
			t.Errorf("%s: the view leads with %s", name, view.Hypotheses[0].ID)
		}
		title := view.Hypotheses[0].Title
		finding, ok := reportRootCauseFinding(&view, executive)
		if !ok || !strings.HasPrefix(finding.Title, tc.inTitle) {
			t.Errorf("%s: finding %q", name, finding.Title)
		}
		shown := reportRootCauseHypotheses(reportRootCauseForProfile(&view, executive), executive)
		if len(shown) != 1 || shown[0].ID != tc.id {
			t.Errorf("%s: the Executive report lists %+v", name, shown)
		} else if disproved := tc.id == "h1" && name != "ranked"; slices.Contains(shown[0].Limitations, rcaDisprovedText) != disproved {
			t.Errorf("%s: limitations %v", name, shown[0].Limitations)
		}
		if line := rcaAnswerLine(tc.a, nil); !strings.Contains(line, ": "+title) {
			t.Errorf("%s: CI line %q", name, line)
		}
		_, brief := rcaBriefAnswer(&view)
		if top, _ := (&rcaVerdict{Hypotheses: brief}).leading(nil); top == nil || top.ID != tc.id {
			t.Errorf("%s: CI top hypothesis %+v", name, top)
		}
		if got := (rootCauseAnswer{View: &view}).resolved().TopHypothesis; got != title {
			t.Errorf("%s: resolved %q", name, got)
		}
		if announced := rcaAnnouncementOf(tc.a, nil, nil); announced.hypotheses[0].ID != tc.id {
			t.Errorf("%s: announced %s", name, announced.hypotheses[0].ID)
		}
		if steps := view.Hypotheses[0].NextSteps; len(steps) > 0 && view.NextActions[0] != steps[0].Text {
			t.Errorf("%s: next actions %v", name, view.NextActions)
		}
		for i, h := range view.Hypotheses {
			if cause, ok := view.facts.of(h.ID); !ok || cause.CauseKey != h.CauseKey || cause.Rank != h.Rank {
				t.Errorf("%s: hypothesis %d has another's cause", name, i)
			}
		}
	}
}

// What the finding is called follows from what the analysis could judge, and its
// severity from the impact its title names.
func TestExecutiveFindingSaysWhatTheAnalysisSays(t *testing.T) {
	executive, _ := lookupRunArchiveReportProfile("executive")
	finding := func(a *rca.Assessment) ReportFinding {
		view := reportRootCauseFromV2(a, nil)
		out, ok := reportRootCauseFinding(&view, executive)
		if !ok {
			t.Fatal("no finding")
		}
		return out
	}
	for severity, want := range map[string]string{rca.ImpactCritical: "major", rca.ImpactMajor: "major", rca.ImpactMinor: "minor", rca.ImpactInfo: "minor"} {
		a := narrativeTestAssessment(rca.ConfidenceHigh)
		a.Hypotheses[0].Impact = &rca.Impact{Severity: severity, Symptom: "slow"}
		if got := finding(a); got.Severity != want {
			t.Errorf("%s: %q is %s", severity, got.Title, got.Severity)
		}
	}
	invalid := unsupportedNarrativeAssessment(rca.OutcomeInsufficientEvidence)
	invalid.Validity.Verdict = rca.ValidityInvalid
	for want, a := range map[string]*rca.Assessment{
		"no cause is supported":          unsupportedNarrativeAssessment(rca.OutcomeNoSupportedHypothesis),
		"its causes could not be judged": unsupportedNarrativeAssessment(rca.OutcomeInsufficientEvidence),
		"The run is invalid":             invalid,
	} {
		if got := finding(a); !strings.Contains(got.Title, want) {
			t.Errorf("want %q: %q", want, got.Title)
		}
	}
}

// An analyst's findings do not take the analysis's answer from the summary.
func TestExecutiveMainFindingStandsBesideAnAnalystsFindings(t *testing.T) {
	view := reportRootCauseFromV2(unsupportedNarrativeAssessment(rca.OutcomeNoSupportedHypothesis), nil)
	report := consistencyMatrixReport()
	report.RootCauseView = &view
	annotations := &ReportAnnotations{Findings: []ReportFinding{{ID: "F-01", Title: "Cache was cold", Severity: "minor"}}}
	page, err := renderRunArchiveHTMLReportWithAnnotations(report, "executive", annotations, consistencyMatrixManifest())
	if text := string(page); err != nil || !strings.Contains(text, "Main finding:") || !strings.Contains(text, "Cache was cold") {
		t.Errorf("no main finding: %v", err)
	}
	quiet := reportRootCauseFromV2(noSymptomNarrativeAssessment(), nil)
	report.RootCauseView = &quiet
	if page, _ := renderRunArchiveHTMLReportWithAnnotations(report, "executive", annotations, consistencyMatrixManifest()); strings.Contains(string(page), "Main finding:") {
		t.Error("a run where nothing changed has a main finding")
	}
}

// Samplers drift by milliseconds, which leaves no gap in a chart.
func TestRCAChartHasNoGapFromJitter(t *testing.T) {
	start := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	s := rca.Series{ID: "monitor/x", Bucket: 10 * time.Second}
	for i := range 12 {
		jitter := time.Duration(i%3-1) * 2 * time.Millisecond
		s.Points = append(s.Points, rca.SeriesPoint{At: start.Add(time.Duration(i)*10*time.Second + jitter), Value: float64(i), Valid: true})
	}
	for i, v := range rcaChartValues(s, true, "", start, 10*time.Second, 12) {
		if v == nil || *v != float64(i) {
			t.Errorf("step %d: %v", i, v)
		}
	}
}

// Only the run's own verdict is drawn on the band.
func TestReportPDFBandsOnlyTheRunsVerdict(t *testing.T) {
	report := consistencyMatrixReport()
	view := reportRootCauseFromV2(narrativeTestAssessment(rca.ConfidenceHigh), nil)
	report.RootCauseView = &view
	engineer, _ := lookupRunArchiveReportProfile("engineer")
	lines := buildRunArchiveReportPDFLines(report, engineer, nil, consistencyMatrixManifest())
	var outcomes int
	for _, line := range lines {
		if strings.HasPrefix(line, "Outcome: ") {
			outcomes++
		}
	}
	if outcomes < 1 {
		t.Fatal("no outcome")
	}
	pdf := string(renderTextPDF(lines, nil, "Engineer", nil))
	if got := strings.Count(pdf, "0.91 0.97 0.95 rg"); got != 1 {
		t.Errorf("%d bands", got)
	}
}

// A check waits for a slot, and one whose request ended does not run.
func TestRCANarrationChecksAreBounded(t *testing.T) {
	reads := 0
	read := func() (RCABundle, bool) { reads++; return narrationTestBundle(), true }
	for range cap(narrationCheckSlots) {
		narrationCheckSlots <- struct{}{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := checkRCANarrationFor(ctx, read, "p95 rose 300ms", 0); ok || reads != 0 {
		t.Error("a check ran, or read its bundle, beyond the slots")
	}
	for range cap(narrationCheckSlots) {
		<-narrationCheckSlots
	}
	if check, ok := checkRCANarrationFor(context.Background(), read, "p95 rose 300ms", 0); !ok || !check.OK {
		t.Errorf("%v %+v", ok, check)
	}
	if _, ok := checkRCANarrationFor(context.Background(), func() (RCABundle, bool) { return RCABundle{}, false }, "p95 rose 300ms", 0); ok {
		t.Error("a check without its bundle passed")
	}
	if len(narrationCheckSlots) != 0 {
		t.Error("a slot is not given back")
	}
}

func TestRCAReasonOfOneOtherHypothesis(t *testing.T) {
	for reason, want := range map[string]string{
		"1 other hypotheses are also supported for these symptoms":  "1 other hypothesis is also supported for these symptoms",
		"11 other hypotheses are also supported for these symptoms": "11 other hypotheses are also supported for these symptoms",
	} {
		if got := rcaReasonText(reason); got != want {
			t.Errorf("%q", got)
		}
	}
}

// Network phases name one host once, as the root-cause analysis does, however the
// script wrote it.
func TestNetworkPhasesNameADependencyAsTheAnalysisDoes(t *testing.T) {
	phases := newRunArchiveNetworkPhaseAccumulator()
	for _, target := range []string{"Api.Shop.test:443", "api.shop.test"} {
		phases.merge(TransactionEvent{DependencyType: "http", DependencyTarget: target, TTFBMs: 20})
	}
	phases.merge(TransactionEvent{DependencyType: "http", TTFBMs: 20})
	if key := rca.DependencyLabel("http", "api.shop.test"); len(phases.byDependency) != 1 || phases.byDependency[key] == nil {
		t.Fatalf("%v", phases.byDependency)
	}
}

// A change that no cause explains is drawn too, in every format, so that a report
// says when it happened. Readers who decide see it when no cause is ranked.
func TestUnexplainedChangeHasAChart(t *testing.T) {
	a, series, levels := rcaChartFixture()
	other := a.Anomalies[0]
	other.ID, other.Series = "other", "transaction/login/p95_ms"
	a.Anomalies, a.UnexplainedSymptoms = append(a.Anomalies, other), []string{"other"}
	login := series[0]
	login.ID = other.Series
	series = append(series, login)
	bare := *a
	bare.Hypotheses, bare.Outcome = []rca.Hypothesis{}, rca.OutcomeNoSupportedHypothesis
	for _, tc := range []struct {
		profile string
		a       *rca.Assessment
		drawn   bool
	}{{"engineer", a, true}, {"executive", a, false}, {"engineer", &bare, true}, {"executive", &bare, true}} {
		view := reportRootCauseFromV2(tc.a, nil)
		view.Charts = rcaChartsOf(rcaAnalysisPayload{Assessment: tc.a, Charts: rcaHypothesisCharts(tc.a, series, levels, nil)})
		if want := len(tc.a.Hypotheses) + 1; len(view.Charts) != want {
			t.Fatalf("%d charts", len(view.Charts))
		}
		report := consistencyMatrixReport()
		report.RootCauseView = &view
		texts := rcaExportTexts(t, report, tc.profile)
		profile, _ := lookupRunArchiveReportProfile(tc.profile)
		lines := strings.Join(buildRunArchiveReportPDFLines(report, profile, nil, consistencyMatrixManifest()), "\n")
		for name, got := range map[string]bool{
			"html":  strings.Contains(texts["html"], `data-chart-id="root-cause-unexplained"`) && strings.Contains(texts["html"], "Symptom: login"),
			"docx":  strings.Contains(texts["docx"], `descr="Not explained: what changed`),
			"pptx":  strings.Contains(texts["pptx"], "Not explained: what changed"),
			"light": strings.Count(texts["light"], "data:image/svg+xml;base64,") == len(tc.a.Hypotheses)+1,
			"pdf":   strings.Contains(lines, reportDocumentChartMarker+"root-cause-unexplained"),
		} {
			if got != tc.drawn {
				t.Errorf("%s, %d hypotheses: drawn in %s is %v", tc.profile, len(tc.a.Hypotheses), name, got)
			}
		}
	}
}

// A report writes every moment one way, in its own zone.
func TestRootCauseMomentsReadOneWay(t *testing.T) {
	zone, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{
		"p95 latency from 2026-10-05 13:04:40 UTC":       "p95 latency from Oct 5, 2026, 8:04:40 AM CDT",
		"accepted until 2026-10-05 13:04 UTC by A":       "accepted until Oct 5, 2026, 8:04 AM CDT by A",
		"suspect from 13:04:40 to 13:05:00 UTC (slow)":   "suspect from 1:04:40 PM to 1:05:00 PM UTC (slow)",
		"transactions.jsonl?from=2026-10-05T13:04:00Z":   "transactions.jsonl?from=2026-10-05T13:04:00Z",
		"nothing at 2026-10-45 13:04:40 UTC is a moment": "nothing at 2026-10-45 13:04:40 UTC is a moment",
	} {
		if got := rcaTimesIn(text, zone); got != want {
			t.Errorf("%q", got)
		}
	}
	at := time.Date(2026, 10, 5, 13, 4, 40, 0, time.UTC)
	view := &ReportRootCause{Source: reportRootCauseV2,
		Contributions: []ReportStepContributions{{Change: "p95 latency from " + rcaTextTime(at), Steps: []string{"since " + rcaTextTime(at)}}},
		LoadResponse:  []string{"bent at " + rcaTextTime(at)}}
	h := ReportRootCauseHypothesis{Chain: []string{"cpu, changed at " + rcaTextTime(at)}}
	said := fmt.Sprint(reportRootCauseGroups(view, nil, time.UTC), reportHypothesisRows(view, h, time.UTC))
	if strings.Contains(said, "13:04") || strings.Count(said, "Oct 5, 2026, 1:04:40 PM UTC") != 4 {
		t.Errorf("%s", said)
	}
	if view.Contributions[0].Steps[0] != "since "+rcaTextTime(at) {
		t.Error("the view itself was changed")
	}
}

// A metric tile's label and value stay two words in Word.
func TestDOCXKeepsALabelFromItsValue(t *testing.T) {
	body, _, err := convertReportHTMLToDOCXBody([]byte(`<html><body><main><div class="overview"><div class="metric"><span class="metric-label">CPU peak</span><span class="metric-value">38.1%</span></div></div></main></body></html>`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if text := regexp.MustCompile(`<[^>]+>`).ReplaceAllString(string(body), ""); !strings.Contains(text, "CPU peak: 38.1%") {
		t.Fatalf("%q", text)
	}
}

// What would disprove a cause comes before why its confidence is what it is, and a
// card whose text needs more room is drawn wider rather than cut.
func TestPPTXLongHypothesisKeepsItsDisproof(t *testing.T) {
	order := pptxHypothesisMetricOrder([]string{"title", "confidence", "confidence_reasons", rcaSlideLabels["falsification"], "next_steps"})
	if slices.Index(order, rcaSlideLabels["falsification"]) > slices.Index(order, "confidence_reasons") {
		t.Errorf("%q", order)
	}
	const width, height = 880.0, pptxContentBotPt - pptxContentTopPt
	long := pptxFinding{Title: "Resource pressure", Body: strings.TrimSuffix(strings.Repeat("CPU and memory on the services stay within their baseline while it is slow.\n", 14), "\n")}
	findings := []pptxFinding{long, long, long}
	take := pptxFindingsPerSlide(findings, width)
	if _, needed := pptxFindingRows(findings[:take], width, 1e6); take == 3 || needed[0] > height {
		t.Errorf("%d cards a row need %.0f of %.0f", take, needed[0], height)
	}
}

// A run whose load changed and whose results did not says that the load did.
func TestNoChangeToExplainSaysTheLoadChanged(t *testing.T) {
	a := noSymptomNarrativeAssessment()
	a.Detection.Levels = []rca.LoadLevel{{VUsers: 10}, {VUsers: 20}}
	if told := strings.Join(narrativeLines(newRCANarrative(a, newRCASeriesWords(a))), "\n"); !strings.Contains(told, "while the load went between 10 and 20 VUsers") {
		t.Errorf("%s", told)
	}
}
