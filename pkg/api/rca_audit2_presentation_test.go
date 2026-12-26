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

// A setting whose value is not kept is another cause when it changed to another value.
func TestRCANamedChangesHaveTheirOwnKey(t *testing.T) {
	key := func(digest string) string {
		changes := rca.OrderRunChanges([]rca.RunChange{{Kind: rca.ChangeRuntimeSetting, Scope: rca.ChangeScopeRun, Subject: "http.timeout", Versions: digest}})
		a := &rca.Assessment{Changes: changes, Hypotheses: []rca.Hypothesis{{ID: "h1", Signature: signatures.ChangeIntroduced.Name, Supporting: changes[0].Evidence}}}
		a.KeyCauses()
		return a.Hypotheses[0].CauseKey
	}
	if first := key("a b"); first == "" || first != key("a b") || first == key("a c") {
		t.Error("the keys do not follow what the setting was changed to")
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
	bundle := narrationTestBundle()
	for range cap(narrationCheckSlots) {
		narrationCheckSlots <- struct{}{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := checkRCANarrationFor(ctx, bundle, "p95 rose 300ms", 0); ok {
		t.Error("a check ran beyond the slots")
	}
	for range cap(narrationCheckSlots) {
		<-narrationCheckSlots
	}
	if check, ok := checkRCANarrationFor(context.Background(), bundle, "p95 rose 300ms", 0); !ok || !check.OK {
		t.Errorf("%v %+v", ok, check)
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
