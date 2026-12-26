package api

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// TestRCAValidityReasonTextsAreSentences: every validity rule the engine
// declares reads as a sentence.
func TestRCAValidityReasonTextsAreSentences(t *testing.T) {
	var rules []string
	files, err := filepath.Glob("../rca/*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range regexp.MustCompile(`(?m)^(?:const )?\s*Rule\w+\s*= "(\w+)"`).FindAllStringSubmatch(string(raw), -1) {
			rules = append(rules, match[1])
		}
	}
	if !slices.Contains(rules, rca.RuleGeneratorSharedWithOtherRuns) || !slices.Contains(rules, rca.RuleSharedDataUnknown) || !slices.Contains(rules, rca.RuleDeviceSamplesMissing) {
		t.Fatalf("rules %v", rules)
	}
	for _, rule := range rules {
		wording, ok := validityReasonWordings[rule]
		if !ok || (wording.threshold == nil) != (wording.detail == "") {
			t.Errorf("rule %s: wording %+v", rule, wording)
		}
		if text := rcaValidityReasonText(rule); strings.Contains(text, "%") {
			t.Errorf("rule %s reads %q", rule, text)
		}
	}
	if len(validityReasonWordings) != len(rules) {
		t.Errorf("%d rules, %d wordings", len(rules), len(validityReasonWordings))
	}
	if got := rcaValidityReasonText("some_new_rule"); got != "Some new rule" {
		t.Errorf("an unknown reason reads %q", got)
	}
	// v1 still states the thresholds the verdict used.
	detail := validityRootCauseDetail(&rca.Validity{Verdict: rca.ValidityInvalid, Rules: rca.DefaultValidityRules, Reasons: []string{rca.RuleDroppedResults, rca.RuleShedArrivals}})
	if detail != "More than 0.1% of an interval's results were dropped; planned arrivals were dropped, as no VUser was free." {
		t.Errorf("v1 detail %q", detail)
	}
}

// reportOnsetTestAssessment dates the report fixture's symptom and cause.
func reportOnsetTestAssessment() *rca.Assessment {
	a := reportRootCauseTestAssessment()
	a.Validity.Reasons = []string{rca.RuleGeneratorStatsMissing}
	cause, symptom := &a.Anomalies[0], &a.Anomalies[1]
	cause.OnsetUncertainty, cause.End = 20*time.Second, symptom.Onset.Add(4*time.Minute)
	symptom.OnsetUncertainty, symptom.End = 10*time.Second, symptom.Onset.Add(3*time.Minute)
	return a
}

func TestReportHypothesisSpan(t *testing.T) {
	a := reportOnsetTestAssessment()
	symptomOnset := a.Anomalies[1].Onset
	top := reportRootCauseFromV2(a, nil).Hypotheses[0]
	// The onset is the symptom's although the cause began earlier; the window
	// ends with the cause, which outlasted it.
	if top.Onset == nil || !top.Onset.Equal(symptomOnset) || top.OnsetUncertaintyMs != 10_000 || top.WindowEnd == nil || !top.WindowEnd.Equal(symptomOnset.Add(4*time.Minute)) {
		t.Fatalf("span %v ± %d to %v", top.Onset, top.OnsetUncertaintyMs, top.WindowEnd)
	}
	// A breached target without a detected change has no onset: a dated symptom
	// beside it gives its own, and the cause's never stands in.
	withTarget := reportOnsetTestAssessment()
	withTarget.StateSymptoms = []rca.StateSymptom{{Target: rca.Target{ID: "target-1"}, State: rca.StateNoOnset}}
	withTarget.Hypotheses[0].Symptoms = append(withTarget.Hypotheses[0].Symptoms, "target-1")
	if h := reportRootCauseFromV2(withTarget, nil).Hypotheses[0]; h.Onset == nil || !h.Onset.Equal(symptomOnset) {
		t.Fatalf("target beside a symptom: %+v", h)
	}
	withTarget.Hypotheses[0].Symptoms = []string{"target-1"}
	if h := reportRootCauseFromV2(withTarget, nil).Hypotheses[0]; h.Onset != nil || h.onsetText(time.UTC) != "" || h.onsetUncertaintyCell() != "" || h.WindowEnd == nil {
		t.Fatalf("target only: %+v", h)
	}
	// Trimmed symptom: the cause's onset stands in. Nothing left: no span.
	a.Anomalies = a.Anomalies[:1]
	if h := reportRootCauseFromV2(a, nil).Hypotheses[0]; h.Onset == nil || !h.Onset.Equal(symptomOnset.Add(-50*time.Second)) || h.OnsetUncertaintyMs != 20_000 {
		t.Fatalf("cause only: %+v", h)
	}
	a.Anomalies = nil
	if h := reportRootCauseFromV2(a, nil).Hypotheses[0]; h.Onset != nil || h.WindowEnd != nil || h.onsetText(time.UTC) != "" || h.onsetUncertaintyCell() != "" {
		t.Fatalf("no anomalies: %+v", h)
	}
	for ms, want := range map[int64]string{0: "", 400: " ± 400 ms", 10_000: " ± 10 s", 150_000: " ± 3 min"} {
		h := ReportRootCauseHypothesis{Onset: &symptomOnset, OnsetUncertaintyMs: ms}
		if got := h.onsetText(time.UTC); got != formatReportDateTime(symptomOnset)+want {
			t.Errorf("%d ms: %q", ms, got)
		}
	}
}

// TestRootCauseOnsetAndReasonsInEveryFormat: every export states when a
// hypothesis began, how certain that is and why its confidence is what it is,
// and names the validity reason in words.
func TestRootCauseOnsetAndReasonsInEveryFormat(t *testing.T) {
	report := consistencyMatrixReport()
	assessment := reportOnsetTestAssessment()
	// Enough evidence to fill a slide's card, which must still state these.
	for i := range 12 {
		assessment.Hypotheses[0].Supporting = append(assessment.Hypotheses[0].Supporting, rca.EvidenceRef{ID: fmt.Sprint("evidence-", i), Locator: fmt.Sprintf("monitor_points.jsonl#monitor/dynatrace/source/builtin:service.cpu.time/%d", i)})
	}
	view := reportRootCauseFromV2(assessment, nil)
	report.RootCauseView = &view
	manifest := consistencyMatrixManifest()
	profile, _ := lookupRunArchiveReportProfile("engineer")
	const reason, validity = "The evidence is connected to the symptom through the run", "generator statistics are missing"
	onset := view.Hypotheses[0].onsetText(time.UTC)
	if !strings.HasPrefix(onset, formatReportDateTime(*view.Hypotheses[0].Onset)+" ± 10 s") {
		t.Fatalf("onset %q", onset)
	}
	contains := func(format, body string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %q", format, want)
			}
		}
		if strings.Contains(body, rca.RuleGeneratorStatsMissing) {
			t.Errorf("%s prints the validity code", format)
		}
	}

	html, err := renderRunArchiveHTMLReportWithAnnotations(report, "engineer", nil, manifest)
	if err != nil {
		t.Fatal(err)
	}
	contains("html", rcaSectionHTML(t, string(html), "rca"), onset, reason, validity)
	contains("pdf", pdfASCIIText(strings.Join(buildRunArchiveReportPDFLines(report, profile, nil, manifest), " ")), pdfASCIIText("Onset: "+onset), "Confidence: "+reason, validity)

	parts := func(name string, body []byte, prefix string) string {
		t.Helper()
		archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
		if err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		for _, file := range archive.File {
			if strings.HasPrefix(file.Name, prefix) && strings.HasSuffix(file.Name, ".xml") {
				text.Write(readDOCXTestPart(t, archive, file.Name))
			}
		}
		if text.Len() == 0 {
			t.Fatalf("%s has no %s parts", name, prefix)
		}
		return text.String()
	}
	var docx, pptx bytes.Buffer
	if err := writeRunArchiveReportDOCXForProfile(report, &docx, profile, nil, manifest); err != nil {
		t.Fatal(err)
	}
	contains("docx", parts("docx", docx.Bytes(), "word/document"), onset, reason, validity)
	if err := writeReportPPTX(report, &pptx, profile, nil, manifest); err != nil {
		t.Fatal(err)
	}
	contains("pptx", parts("pptx", pptx.Bytes(), "ppt/slides/"), formatReportDateTime(*view.Hypotheses[0].Onset), "± 10 s", reason, validity, "Would disprove it")
	// A card shows what fits; the speaker notes hold the whole hypothesis.
	if notes := parts("pptx notes", pptx.Bytes(), "ppt/notesSlides/"); !strings.Contains(notes, "builtin:service.cpu.time/11") {
		t.Error("the speaker notes cut the hypothesis's evidence")
	}
	// Each of many hypotheses keeps its own card.
	many := *report
	manyView := view
	manyView.Hypotheses = nil
	for rank := range 5 {
		h := view.Hypotheses[0]
		h.Rank, h.Title = rank+1, fmt.Sprint("Cause ", rank+1)
		h.Reasons = []string{fmt.Sprint("Reason ", rank+1)}
		h.Detail, h.Competing, h.Limitations, h.Contradicting = fmt.Sprint("Detail ", rank), []string{fmt.Sprint("Other ", rank)}, []string{fmt.Sprint("Limit ", rank)}, []string{fmt.Sprint("Against ", rank)}
		h.Explains, h.Chain, h.Evidence, h.Falsification = []string{fmt.Sprint("Symptom ", rank)}, []string{fmt.Sprint("Step ", rank)}, []string{fmt.Sprint("Locator ", rank)}, fmt.Sprint("Check ", rank)
		manyView.Hypotheses = append(manyView.Hypotheses, h)
	}
	many.RootCauseView = &manyView
	pptx.Reset()
	if err := writeReportPPTX(&many, &pptx, profile, nil, manifest); err != nil {
		t.Fatal(err)
	}
	contains("pptx with many hypotheses", parts("pptx", pptx.Bytes(), "ppt/slides/"), formatReportDateTime(*view.Hypotheses[0].Onset), "Reason 1", "Reason 5")
	// The notes of a hypothesis go with the slide that shows its card.
	cards := 0
	block := pptxBlock{Title: "Root cause", Findings: make([]pptxFinding, 20)}
	for i := range block.Findings {
		block.Findings[i] = pptxFinding{Title: fmt.Sprint("Cause ", i), Notes: []string{fmt.Sprint("Whole ", i)}}
	}
	for _, slide := range pptxSlidesForBlock(block) {
		cards += len(slide.Findings)
		for i, finding := range slide.Findings {
			if len(slide.Notes) != len(slide.Findings) || slide.Notes[i] != finding.Notes[0] {
				t.Fatalf("slide notes %v for %d cards", slide.Notes, len(slide.Findings))
			}
		}
	}
	if cards != len(block.Findings) {
		t.Fatalf("%d of %d cards are on slides", cards, len(block.Findings))
	}

	light, _, err := renderLightDashboardHTML(report, profile, nil, manifest, lightDashboardRenderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rowOf := map[string][]string{}
	for _, row := range extractLightDashboardJSON(t, light).RootCause.Hypotheses[0].Rows {
		rowOf[row.Label] = row.Values
	}
	if !slices.Equal(rowOf["Onset"], []string{onset}) || len(rowOf["Confidence"]) == 0 || !strings.HasPrefix(rowOf["Confidence"][0], reason) {
		t.Errorf("light html hypothesis %v", rowOf)
	}
	contains("light html script", string(light), "rcRows(hli, hy.rows)")

	var flat bytes.Buffer
	if err := writeRunArchiveReportCSVWithProfileAndAnnotations(report, &flat, "engineer", nil, manifest); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&flat).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var metrics []string
	values := map[string]string{}
	for _, row := range rows {
		if row[0] == "rca" && row[1] == "hypothesis_1" {
			if row[3] != "" {
				metrics = append(metrics, row[2])
			}
			values[row[2]] = row[3]
		}
	}
	added := []string{"onset", "onset_uncertainty_ms", "onset_symptom", "changed_throughout", "episodes", "recovery", "ended_at", "window_end", "confidence_reasons"}
	if len(metrics) < len(added) || !slices.Equal(metrics[len(metrics)-len(added):], added) {
		t.Errorf("csv measures %v", metrics)
	}
	if values["onset"] != "2026-10-05T12:03:20Z" || values["onset_uncertainty_ms"] != "10000" || values["window_end"] != "2026-10-05T12:07:20Z" || !strings.HasPrefix(values["confidence_reasons"], reason) {
		t.Errorf("csv values %v", values)
	}

	var bundle bytes.Buffer
	if err := writeRunArchiveAnalysisBundle(report, &bundle, "engineer", nil, manifest); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(bundle.Bytes()), int64(bundle.Len()))
	if err != nil {
		t.Fatal(err)
	}
	table, err := csv.NewReader(bytes.NewReader(readDOCXTestPart(t, archive, "root_cause_hypotheses.csv"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	// Columns are only ever added at the end.
	if n := slices.Index(table[0], "confidence_reasons") + 1; n < 6 || !slices.Equal(table[0][n-6:n], []string{"falsification", "path", "onset", "onset_uncertainty_ms", "window_end", "confidence_reasons"}) ||
		!slices.Equal(table[1][n-4:n-1], []string{"2026-10-05T12:03:20Z", "10000", "2026-10-05T12:07:20Z"}) || !strings.HasPrefix(table[1][n-1], reason) {
		t.Errorf("analysis zip %v", table)
	}
}

// TestRCANotificationLinksAreAbsoluteWithAPublicURL: both root-cause events
// link the run's root cause at the controller's public address, whole in a
// CloudEvent too, and say the validity reason in words.
func TestRCANotificationLinksAreAbsoluteWithAPublicURL(t *testing.T) {
	const testID, analysisID = "0f8fad5b-d9cb-469f-a165-70867728950e", "7c9e6679-7425-40de-944b-e07fc1f90ae7"
	assessment := reportOnsetTestAssessment()
	assessment.Hypotheses[0].ID = "hypothesis-0123456789abcdef"
	path := "/" + rcaReportLink(testID, analysisID, "hypothesis-0123456789abcdef")
	event := func() NotificationEvent {
		return rcaAnalysisCompletedEvent(&storage.RCAAnalysis{ID: analysisID, TestID: testID, Revision: 1}, assessment, nil)
	}
	t.Setenv("APEXLOAD_PUBLIC_URL", "")
	if conditions := event().Conditions; conditions[len(conditions)-1] != "report:"+path {
		t.Fatalf("without a public URL: %v", conditions)
	}
	t.Setenv("APEXLOAD_PUBLIC_URL", "https://apex-load.performance.example.com/")
	want := "report:https://apex-load.performance.example.com" + path
	completed := event()
	if completed.Conditions[len(completed.Conditions)-1] != want {
		t.Fatalf("with a public URL: %v", completed.Conditions)
	}
	if sent := buildCloudEventNotificationPayload(NotificationWebhookSettings{}, completed).Data.Event.Conditions; !slices.Contains(sent, want) {
		t.Fatalf("cloud event conditions %v", sent)
	}

	server, _ := rcaTestServer(t)
	received := notificationCapture(t, server, notificationEventRunValidity)
	server.archiveReadCaches().reports.deleteTest("rca-run")
	if _, err := server.archiveReadCaches().reports.getOrLoad(runArchiveReportCacheKey(server.runner.archives["rca-run"]), func() (*RunArchiveReport, error) {
		return &RunArchiveReport{Validity: &rca.Validity{Verdict: rca.ValidityInvalid, Reasons: []string{rca.RuleGeneratorOOMKill}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.archiveReadCaches().reports.deleteTest("rca-run") })
	server.notifyRunValidity("rca-run")
	text := fmt.Sprint(expectNotification(t, received))
	for _, want := range []string{"<https://apex-load.performance.example.com/#/report/rca-run?section=diagnostics|",
		"run validity invalid: A load generator container was OOM-killed"} {
		if !strings.Contains(text, want) {
			t.Errorf("the validity announcement lacks %q: %s", want, text)
		}
	}
}

// TestRCASentenceSaysReasonCodesInWords: the engine lists an invalid run's
// reason codes inside a phrase.
func TestRCASentenceSaysReasonCodesInWords(t *testing.T) {
	const phrase = "the run is invalid (dropped_results, generator_oom_kill), so its symptoms may come from the load generators"
	const want = "he run is invalid (results were dropped; a load generator container was OOM-killed), so its symptoms may come from the load generators"
	if got := rcaSentence(phrase); got != "T"+want {
		t.Errorf("reason %q", got)
	}
	if got := rcaLimitationText(rca.Limitation{Code: "validity_caps_confidence", Detail: phrase}); got != "Validity caps confidence: t"+want {
		t.Errorf("limitation %q", got)
	}
	// What the engine says since validity.v3: of the whole run, of missing
	// evidence, and of a symptom's own time.
	for phrase, want := range map[string]string{
		"the run is suspect (generator_cpu, generator_memory) throughout, so its symptoms may come from the load generators": "The run is suspect (a load generator held high CPU; a load generator was near its memory limit) throughout, so its symptoms may come from the load generators",
		"the run's validity is unknown (generator_stats_missing), so its symptoms may partly come from the load generators":  "The run's validity is unknown (load generator statistics are missing), so its symptoms may partly come from the load generators",
		"the run was suspect at 2 separate times from 23:59:30 to 00:01:00 (generator_gc), during the symptom":               "The run was suspect at 2 separate times from 23:59:30 to 00:01:00 UTC (a load generator was often paused for garbage collection), during the symptom",
		"the run was suspect from 10:00:00 to 10:01:30 (generator_gc), during the symptom":                                   "The run was suspect from 10:00:00 to 10:01:30 UTC (a load generator was often paused for garbage collection), during the symptom",
	} {
		if got := rcaReasonText(phrase); got != want {
			t.Errorf("reason %q, want %q", got, want)
		}
	}
	// A run's devices, and the metrics of a device, a hub or a generator.
	for phrase, want := range map[string]string{
		"the run was suspect from 10:00:00 to 10:01:30 (device_lost, device_session_unopened), during the symptom": "The run was suspect from 10:00:00 to 10:01:30 UTC (devices were lost during the run; device sessions did not open, so their VUsers sent no load), during the symptom",
		"mem_pss_mb of Pixel 8 held at least 420 MiB; x":                                                           "App memory of Pixel 8 held at least 420 MiB; x",
		"hub_rtt_ms of http://lab:4723 rose by 80 ms against the symptom's 400 ms":                                 "Device hub round trip of http://lab:4723 rose by 80 ms against the symptom's 400 ms",
		"memory_pct of generator-1 was only at 40% when the symptom began, below the 72%":                          "Memory of generator-1 was only at 40% when the symptom began, below the 72%",
		"some_thing of Pixel 8 stays": "Some_thing of Pixel 8 stays",
	} {
		if got := rcaReasonText(phrase); got != want {
			t.Errorf("reason %q, want %q", got, want)
		}
	}
	if got := rcaLimitationText(rca.Limitation{Code: rca.LimitationDeviceMetricSparse, Detail: "2 device metrics were not judged (cpu_pct of Pixel 8, frame_p90_ms of Pixel 8)"}); got != "Too few device samples to judge: 2 device metrics were not judged (CPU of Pixel 8, p90 frame time of Pixel 8)" {
		t.Errorf("sparse limitation %q", got)
	}
	if got := rcaSentence("the run is invalid (), so"); got != "The run is invalid (), so" {
		t.Errorf("no codes %q", got)
	}
}

// TestCIValidityGateErrorNamesItsReasonsInWords: the error is prose, the
// reasons beside it stay codes.
func TestCIValidityGateErrorNamesItsReasonsInWords(t *testing.T) {
	response := &ciRunResponse{Status: "COMPLETE", ResultsPresent: true,
		Validity: &ciRunValidity{Verdict: rca.ValidityInvalid, Reasons: []string{rca.RuleDroppedResults, rca.RuleShedArrivals}}}
	finalizeCIRunOutcome(response, ciRunMetadata{ValidityGate: ciValidityGateInvalid})
	if response.Outcome != "run_invalid" || !strings.HasSuffix(response.Error, "fails: Results were dropped; planned arrivals were dropped, as no VUser was free") {
		t.Fatalf("%s: %s", response.Outcome, response.Error)
	}
	if !slices.Equal(response.Validity.Reasons, []string{rca.RuleDroppedResults, rca.RuleShedArrivals}) {
		t.Fatalf("reasons %v", response.Validity.Reasons)
	}
}

// The confidence is what the evidence earns for one symptom, so the summary
// names that one, not the first by ID or the one with the highest score.
func TestRCASummaryNamesTheSymptomItsConfidenceIsFor(t *testing.T) {
	for name, tc := range map[string]struct {
		symptoms []string
		recorded string
		want     string
	}{
		"recorded":                {[]string{"a", "b"}, "b", "browse · p95 latency changed, "},
		"older, with one symptom": {[]string{"a"}, "", "checkout · p95 latency changed, "},
		"older, with several":     {[]string{"a", "b"}, "", "At least one of 2 changes is "},
	} {
		a := &rca.Assessment{
			Outcome:   rca.OutcomeSupported,
			Anomalies: []rca.Anomaly{{ID: "a", Series: "transaction/checkout/p95_ms"}, {ID: "b", Series: "transaction/browse/p95_ms"}},
			Hypotheses: []rca.Hypothesis{{
				ID: "h", Rank: 1, Signature: "resource_pressure", Confidence: rca.ConfidenceHigh, Symptoms: tc.symptoms, ConfidenceSymptom: tc.recorded,
			}},
			Verdicts: []rca.SymptomVerdicts{
				{Symptom: "a", Signatures: []rca.SignatureVerdict{{Signature: "resource_pressure", HypothesisID: "h", Score: 2.5}}},
				{Symptom: "b", Signatures: []rca.SignatureVerdict{{Signature: "resource_pressure", HypothesisID: "h", Score: 1.5}}},
			},
		}
		if got := reportRootCauseFromV2(a, nil).Summary; got != tc.want+"most likely caused by resource pressure (high confidence)." {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// The engine names a series by its ID in its reasons and limitations; people
// read its title, in the title's own case. rcaIntegration.test.ts has the same
// phrases.
func TestRCAReasonsNameSeriesInWords(t *testing.T) {
	const cpu, unlisted = "monitor/dynatrace/dt-src/builtin:service.cpu.time/3f5b3652a6ab", "monitor/dynatrace/dt-src/builtin:service.pool usage/c1520d84bec2"
	a := &rca.Assessment{
		Outcome:   rca.OutcomeSupported,
		Anomalies: []rca.Anomaly{{ID: "cpu", Series: cpu}, {ID: "slow", Series: "transaction/Add to cart/p95_ms"}},
		Hypotheses: []rca.Hypothesis{{
			ID: "h", Rank: 1, Signature: "resource_pressure", Confidence: rca.ConfidenceHigh, Symptoms: []string{"slow"},
			ConfidenceReasons: []string{
				cpu + " is connected to the symptom through the run's graph",
				"the symptom's changes follow those of " + cpu + " by 10 s",
				"transaction/Add to cart/p95_ms bends between 10 and 20 VUsers",
				"the evidence began before the symptom",
			},
			Limitations: []string{"how many threads " + unlisted + " may leave idle is not known"},
		}},
		Verdicts: []rca.SymptomVerdicts{{Symptom: "slow", Signatures: []rca.SignatureVerdict{{Signature: "pool_exhaustion", Verdict: "missing_evidence", Reasons: []string{"the limit of " + unlisted + " is not known"}}}}},
		Limitations: []rca.Limitation{
			{Code: rca.LimitationStateBoundUnknown, Detail: "the limit of 2 monitored series is not known: " + cpu + ", " + unlisted + "; a decision settles it"},
			{Code: limitationGeneratorMetricsMissing, Detail: "no load generator recorded memory_pct, gc_pause_pct, ephemeral_port_pct, so running short of that was not looked for"},
		},
	}
	view := reportRootCauseFromV2(a, nil)
	for what, tc := range map[string][2][]string{
		"reasons": {view.Hypotheses[0].Reasons, {
			"builtin:service.cpu.time · Dynatrace is connected to the symptom through the run's graph",
			"The symptom's changes follow those of builtin:service.cpu.time · Dynatrace by 10 s",
			"Add to cart · p95 latency bends between 10 and 20 VUsers",
			"The evidence began before the symptom",
		}},
		"hypothesis limitations": {view.Hypotheses[0].Limitations, {"How many threads builtin:service.pool usage · Dynatrace may leave idle is not known"}},
		"considered":             {view.Considered[0].Causes[0].Reasons, {"The limit of builtin:service.pool usage · Dynatrace is not known"}},
		"limitations": {view.Limitations, {
			"Resource limits not known: the limit of 2 monitored series is not known: builtin:service.cpu.time · Dynatrace, builtin:service.pool usage · Dynatrace; a decision settles it",
			"Load generator metrics not recorded: no load generator recorded memory, garbage collection pauses, ephemeral ports in use, so running short of that was not looked for",
		}},
	} {
		if !slices.Equal(tc[0], tc[1]) {
			t.Errorf("%s: %q", what, tc[0])
		}
	}
}

// Several reason codes in one sentence read as their titles, not their words.
func TestRCAReasonCodesTogetherReadAsWords(t *testing.T) {
	if got := rcaCodesText([]string{rca.ReasonMixChanged, rca.ReasonSLANotPassed, "some_new_reason"}); got != "transaction mix changed, SLA not passed, some new reason" {
		t.Error(got)
	}
	browser := reportBrowserBaselineFromV2(&rca.BrowserBaseline{Baseline: rca.BaselineRef{TestID: "base", Qualification: rca.BaselinePartial, Reasons: []string{rca.ReasonConfigChanged}}})
	if len(browser.Qualification) != 1 || browser.Qualification[0] != "Baseline run base partial: runtime settings changed" {
		t.Errorf("%q", browser.Qualification)
	}
}

// A deck's root cause begins with what the analysis says, in words, and the PDF
// writes a label once.
func TestRootCauseSlidesAndPagesReadAsText(t *testing.T) {
	a := impactTestAssessment()
	a.Hypotheses[0].Impact.Severity = rca.ImpactMinor
	view := reportRootCauseFromV2(a, nil)
	view.Engine = rca.EngineVersion()
	bare := view.Hypotheses[0]
	bare.Rank, bare.Reasons, bare.Severity = 2, nil, ""
	view.Hypotheses = append(view.Hypotheses[:1:1], bare)
	var rows []pptxCSVRow
	if err := csvRootCauseRows(func(group, key, metric, value string) error {
		rows = append(rows, pptxCSVRow{Group: group, Key: key, Metric: metric, Value: value})
		return nil
	}, "rca", &view, view.Hypotheses); err != nil {
		t.Fatal(err)
	}
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, rcaSlideRows(rows, &view, view.Hypotheses, time.UTC), time.UTC)
	at := func(label string) int {
		return slices.IndexFunc(block.Points, func(p pptxPoint) bool { return p.Label == label })
	}
	if at("Summary") != 0 || at("What happened") < 0 || at("What to check next") < 0 || at("Source") < at("What to check next") || at("Engine") < at("Source") {
		t.Errorf("the points are in the order %+v", block.Points)
	}
	for _, p := range block.Points {
		if strings.Contains(p.Label, "_") || strings.HasPrefix(p.Label, "narrative") {
			t.Errorf("a machine key is a label: %q", p.Label)
		}
	}
	if len(block.Findings) == 0 {
		t.Fatal("no cards")
	}
	for i, f := range block.Findings {
		if strings.Contains(f.Key, "_") || strings.Contains(f.Body, "(ms)") {
			t.Errorf("card %+v", f)
		}
		// A hypothesis without a reason, as the second here, is one all the same.
		if len(f.Notes) == 0 || strings.Contains(f.Body, "Falsification") || strings.Contains(f.Body, "Chain:") {
			t.Errorf("card %+v", f)
		}
		if i == 0 && (f.Key != "Hypothesis 1" || f.Tone != "neutral" || !strings.Contains(f.Body, "PM UTC ± 10 s")) {
			t.Errorf("card %+v", f)
		}
	}

	var lines []string
	pdfRootCauseLines(&lines, &view, view.Hypotheses, time.FixedZone("UTC-6", -6*3600))
	if text := strings.Join(lines, "\n"); view.Hypotheses[0].Onset == nil || !strings.Contains(text, "Onset: "+formatReportDateTimeIn(*view.Hypotheses[0].Onset, time.FixedZone("UTC-6", -6*3600))) {
		t.Errorf("the onset is not in the report's zone: %s", text)
	}
	labels := map[string]int{}
	for _, line := range lines {
		if strings.HasPrefix(line, "#") {
			labels = map[string]int{}
		}
		if label, _, ok := strings.Cut(strings.TrimSpace(line), ":"); ok && slices.Contains([]string{"Impact", "Next steps", rcaClaimTitle(rcaClaimNextCheck), rcaClaimTitle(rcaClaimMissing)}, label) {
			if labels[label]++; labels[label] > 1 {
				t.Errorf("%q is written %d times", label, labels[label])
			}
		}
	}
	engine := "Source: root-cause analysis, engine apexload.rca.engine.v18+params.0123456789abcdef+signatures.0123456789abcdef+confidence.0123"
	engine = strings.ReplaceAll(engine, " ", "_")
	for _, line := range wrapPDFLines([]string{engine})[:1] {
		if !strings.HasSuffix(line, "+") && !strings.HasSuffix(line, ".") {
			t.Errorf("the engine is broken inside a word: %q", line)
		}
	}
	if got := wrapPDFLines([]string{"  - " + strings.Repeat("word ", 30)}); len(got) != 2 || !strings.HasPrefix(got[0], "  - word") || !strings.HasPrefix(got[1], "    word") {
		t.Errorf("a wrapped item is %q", got)
	}
}

// People get a run's validity reasons in words and the root cause as a link;
// machines keep the codes and the address.
func TestRunValidityMessagesReadAsText(t *testing.T) {
	t.Setenv("APEXLOAD_PUBLIC_URL", "https://apex.example.com/load")
	reasons := []string{rca.RuleShedArrivals, rca.RuleGeneratorSteal}
	conditions := []string{"run:t-1", "reason:" + reasons[0], "reason:" + reasons[1], "report:" + rcaPublicReportLink("t-1", "", "")}
	event := NotificationEvent{Type: notificationEventRunValidity, TestID: "t-1", Status: rca.ValidityInvalid, Summary: "run validity invalid: " + rcaValidityReasonList(reasons), Conditions: conditions, Links: rcaNotificationLinks("t-1", "", "")}
	if event.rootCauseLink() != "https://apex.example.com/load/#/report/t-1?section=diagnostics" {
		t.Fatalf("link %q", event.rootCauseLink())
	}
	for channel, payload := range map[string]any{"slack": buildSlackNotificationPayload(event), "teams": buildTeamsNotificationPayload(event)} {
		body, _ := json.Marshal(payload)
		text := string(body)
		if strings.Contains(text, "reason:") || strings.Contains(text, "report:") || !strings.Contains(text, "run:t-1") ||
			!strings.Contains(text, "Planned arrivals were dropped, as no VUser was free; a load generator's CPU was taken by other machines") {
			t.Errorf("%s: %s", channel, text)
		}
	}
	sent := buildCloudEventNotificationPayload(NotificationWebhookSettings{}, event).Data.Event.Conditions
	if !slices.Equal(sent, conditions) {
		t.Errorf("cloud event conditions %v", sent)
	}
	// A link at the limit is whole; one over it is left out, not cut.
	for length, want := range map[int]int{agentLinkMaxRunes: 1, agentLinkMaxRunes + 1: 0} {
		event.Conditions = []string{rcaReportCondition + strings.Repeat("a", length-len(rcaReportCondition))}
		if sent := buildCloudEventNotificationPayload(NotificationWebhookSettings{}, event).Data.Event.Conditions; len(sent) != want || want == 1 && sent[0] != event.Conditions[0] {
			t.Errorf("a condition of %d runes: %d sent", length, len(sent))
		}
	}
	for _, base := range []string{"apex.example.com", "https://apex.example.com?x=1", "https://apex.example.com/#a", "ftp://apex.example.com"} {
		t.Setenv("APEXLOAD_PUBLIC_URL", base)
		if links := rcaNotificationLinks("t-1", "", ""); links != nil {
			t.Errorf("%s made the link %s", base, links.RootCause)
		}
		if link := rcaPublicReportLink("t-1", "", ""); link != "/#/report/t-1?section=diagnostics" {
			t.Errorf("%s made the condition %s", base, link)
		}
	}
	if got := validityRootCauseDetail(&rca.Validity{Verdict: rca.ValidityInvalid, Reasons: []string{rca.RuleShedArrivals, "some_new_rule"}}); got != "Planned arrivals were dropped, as no VUser was free; some new rule." {
		t.Errorf("detail %q", got)
	}
}

// The brief and the summary say when the leading cause's symptoms began.
func TestLeadingCauseSaysWhen(t *testing.T) {
	view := reportRootCauseFromV2(reportOnsetTestAssessment(), nil)
	onset := view.Hypotheses[0].Onset
	if _, brief := rcaBriefAnswer(&view); onset == nil || brief[0].Onset == nil || !brief[0].Onset.Equal(*onset) || brief[0].OnsetUncertaintyMs != 10000 || brief[0].WindowEnd == nil {
		t.Errorf("summary %+v", brief[0])
	}
	findings := agentRCAFindings("t-1", &RunArchiveReport{RootCauseView: &view})
	if len(findings) == 0 || findings[0].Scope.Window == nil || !findings[0].Scope.Window.From.Equal(*onset) || !findings[0].Scope.Window.To.Equal(*view.Hypotheses[0].WindowEnd) {
		t.Errorf("findings %+v", findings)
	}
}
