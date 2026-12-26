package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// reportRootCauseTestAssessment: Checkout's p95 rose after the cart
// service's CPU did; garbage collection is a weaker second hypothesis.
func reportRootCauseTestAssessment() *rca.Assessment {
	onset := time.Date(2026, 10, 5, 12, 3, 20, 0, time.UTC)
	p50, p95 := .012, 1.5
	return &rca.Assessment{
		SchemaVersion: rca.AssessmentSchemaVersion, AnalysisID: "rca-1", Revision: 2,
		Inputs:     rca.InputDigests{Engine: "apexload.rca.engine.v2+test"},
		Acceptance: rca.Acceptance{Status: rca.AcceptanceBreached},
		Validity:   rca.Validity{Verdict: rca.ValidityUnknown, Reasons: []string{"no load generator statistics were archived"}},
		Anomalies: []rca.Anomaly{
			{ID: "anomaly-cpu", Series: "monitor/dynatrace/dt-src/builtin:service.cpu.time/abcdef012345", Onset: onset.Add(-50 * time.Second), Effect: 60, Unit: "%"},
			{ID: "anomaly-sym", Series: "transaction/Checkout/p95_ms", Onset: onset, Effect: 300, Unit: "ms", SuccessShift: rca.SuccessAlsoSlowed,
				Shape:        &rca.Shape{Kind: rca.ShapeTail, P50Change: &p50, P95Change: &p95, Samples: 240},
				Errors:       []rca.ErrorClassShare{{Class: "http_5xx", Failures: 60, SharePct: 75, DeltaPts: 60, StatusCode: 503}},
				FirstFailure: &rca.FirstFailure{At: onset, Class: "http_5xx", StatusCode: 503, Signature: "payment # unavailable", Action: "POST /pay"}, Contributions: []rca.Contribution{
					{Action: "POST /pay", Node: "action:POST /pay", DeltaMs: 270, SharePct: 90, Basis: rca.ContributionEarlierIntervals},
					{Action: rca.ContributionOther, DeltaMs: 30, SharePct: 10, Basis: rca.ContributionEarlierIntervals}}},
		},
		Hypotheses: []rca.Hypothesis{
			{ID: "hypothesis-cpu", Signature: "resource_pressure", Symptoms: []string{"anomaly-sym"}, Rank: 1, Confidence: rca.ConfidenceMedium,
				ConfidenceReasons: []string{"the evidence is connected to the symptom through the run's graph"},
				Chain:             []rca.ChainStep{{From: "anomaly-cpu", To: "anomaly-sym", Relation: rca.RelationPrecedes}},
				Supporting:        []rca.EvidenceRef{{Locator: "monitor_points.jsonl#cpu"}},
				Path:              []string{"transaction:Checkout", "dependency:http:cart"},
				Competing:         []string{"garbage_collection"}, Falsification: "CPU stays below saturation while latency rises"},
			{ID: "hypothesis-gc", Signature: "garbage_collection", Symptoms: []string{"anomaly-sym"}, Rank: 2, Confidence: rca.ConfidenceLow,
				Contradicting: []rca.EvidenceRef{{Locator: "monitor_points.jsonl#gc"}}, Falsification: "GC pauses stay flat while latency rises"},
		},
		Graph:       rca.Graph{Nodes: []rca.GraphNode{{ID: "transaction:Checkout", Label: "Checkout"}, {ID: "dependency:http:cart", Label: "http:cart"}}},
		Outcome:     rca.OutcomeSupported,
		Coverage:    []rca.Coverage{{Evidence: "monitor_sources", Status: rca.CoveragePartial, Detail: "1 of 2 sources"}},
		Limitations: []rca.Limitation{{Code: "validity_caps_confidence", Detail: "run validity is unknown"}},
		BrowserBaseline: &rca.BrowserBaseline{Version: rca.BrowserBaselineVersion, Status: rca.DetectionComplete, Baseline: rca.BaselineRef{TestID: "base-run", Qualification: rca.BaselinePartial, Reasons: []string{"pacing_changed"}},
			Results: []rca.BrowserBaselineResult{
				{ID: "bb-1", Series: "browser_document/lcp/abc/p75", Metric: "lcp", Unit: "ms", Level: "vusers=20", State: rca.BrowserBaselineAnomaly, Direction: rca.DirectionIncrease, Current: 3100, ExpectedLow: 1800, ExpectedHigh: 2400,
					Evidence: []rca.EvidenceRef{{Kind: "browser_document", Locator: "browser_documents.jsonl#lcp · chromium · profile=desktop · main_frame · navigation"}}},
				{ID: "bb-2", Series: "browser_document/cls/def/p75", Metric: "cls", Unit: "score", Level: "vusers=20", State: rca.BrowserBaselineWithinRange, Current: 0.05, ExpectedLow: 0.03, ExpectedHigh: 0.08},
				{ID: "bb-3", Series: "browser_document/inp/ghi/p75", Metric: "inp", Unit: "ms", Level: "vusers=20", State: rca.BrowserBaselineUnscored, Reason: rca.BrowserBaselineNoBaselineCohort},
			}, Limitations: []rca.Limitation{}, Policy: "policy-1@3", Excluded: map[string]int64{"outside_steady_load": 4}},
	}
}

func TestReportRootCauseFromV2(t *testing.T) {
	view := reportRootCauseFromV2(reportRootCauseTestAssessment(), nil)
	top := view.Hypotheses[0]
	if view.Source != reportRootCauseV2 || view.AnalysisID != "rca-1" || view.Revision != 2 || view.Acceptance != rca.AcceptanceBreached ||
		view.Summary != "Checkout · p95 latency rose by 300 ms, consistent with resource pressure (medium confidence)." {
		t.Fatalf("%+v", view)
	}
	if top.Title != "Resource pressure" || top.Explains[0] != "Checkout · p95 latency" ||
		top.Chain[0] != "builtin:service.cpu.time · Dynatrace (+60 pts, changed at 2026-10-05 12:02:30 UTC) began before Checkout · p95 latency" ||
		!slices.Equal(top.Path, []string{"Checkout", "http:cart"}) || top.Competing[0] != "Garbage collection" || len(top.Contradicting) != 0 || top.Evidence[0] != "monitor_points.jsonl#cpu" {
		t.Fatalf("%+v", top)
	}
	if len(view.Contributions) != 1 || view.Contributions[0].Change != "Checkout · p95 latency (+300 ms, against earlier intervals at the same load) from 2026-10-05 12:03:20 UTC" ||
		view.Contributions[0].Steps[0] != "POST /pay: +270 ms mean, 90% of the change" {
		t.Fatalf("%+v", view.Contributions)
	}
	if len(view.Errors) != 1 || !slices.Equal(view.Errors[0].Details, []string{"Only the slowest results moved: p50 +1%, p95 +150% (240 results)", "HTTP 5xx errors (mostly 503): 75% of the failures, +60 pts",
		"First at 2026-10-05 12:03:20 UTC in POST /pay, HTTP 503: payment # unavailable", "Successful requests slowed too"}) {
		t.Fatalf("%+v", view.Errors)
	}
	if title := rcaSeriesTitle("transaction/Checkout/errors/timeout"); title != "Checkout · timeouts" {
		t.Fatal(title)
	}
	if title := rcaSeriesTitle("event/prom/checkout/target_down"); title != "checkout · targets down" {
		t.Errorf("event series %q", title)
	}
	if text := rcaEvidenceText(rca.EvidenceRef{Kind: rca.EvidenceProviderEvent, Title: "High latency", Source: "prom", Locator: "x"}); text != "High latency (event of prom)" {
		t.Errorf("event evidence %q", text)
	}
	for id, want := range map[string]string{
		"dependency/jms_queue:shop/orders/messaging/age_ms":  "jms_queue:shop/orders · message age",
		"dependency/kafka_topic:orders/broker/billing/lag":   "kafka_topic:orders/billing · consumer lag at the broker",
		"broker/bus-1/orders/depth":                          "bus-1/orders · queue depth",
		"dependency/browser:cdn.shop.local/browser/total_ms": "browser:cdn.shop.local · total time",
		"dependency/grpc:orders:9000/grpc/call_ms":           "grpc:orders:9000 · call time",
		"event/browser/console_error":                        "browser · console errors",
		"dependency/broker/server_ms":                        "broker · server time",
	} {
		if title := rcaSeriesTitle(id); title != want {
			t.Errorf("%s: %q", id, title)
		}
	}
	if title := rcaSignatureTitle("broker_backlog"); title != "Broker backlog" {
		t.Fatal(title)
	}
	if title := rcaSeriesTitle("dependency/http:pay/response_bytes"); title != "http:pay · response size" {
		t.Fatal(title)
	}
	if view.Hypotheses[1].Contradicting[0] != "monitor_points.jsonl#gc" || view.Limitations[0] != "Validity caps confidence: run validity is unknown" {
		t.Fatalf("%+v", view)
	}
	for id, want := range map[string]string{
		"action/Cart/Add item/error_rate":   "Cart/Add item · error rate",
		"dependency/http:api.shop/dns_ms":   "http:api.shop · DNS time",
		"dependency/http:api/server_ms":     "http:api · server time",
		"monitor/prometheus/prom/jvm_gc/ab": "jvm_gc · Prometheus",
		"odd":                               "odd",
	} {
		if got := rcaSeriesTitle(id); got != want {
			t.Errorf("rcaSeriesTitle(%q) = %q, want %q", id, got, want)
		}
	}
	for effect, want := range map[float64]string{312.4: "+312 ms", -4.25: "-4.25 ms", 12.5: "+12.5 ms", 0: "0 ms"} {
		if got := rcaEffectText(rca.Anomaly{Effect: effect, Unit: "ms"}); got != want {
			t.Errorf("rcaEffectText(%v) = %q, want %q", effect, got, want)
		}
	}
}

// rcaSectionHTML cuts one report section out of a rendered HTML report.
func rcaSectionHTML(t *testing.T, html, id string) string {
	t.Helper()
	start := strings.Index(html, `data-report-section="`+id+`"`)
	if start < 0 {
		t.Fatalf("section %s missing", id)
	}
	end := strings.Index(html[start+1:], "data-report-section=")
	if end < 0 {
		return html[start:]
	}
	return html[start : start+1+end]
}

// TestRootCauseSectionRendersOneModelInEveryFormat: HTML, PDF and CSV render
// the same generated root cause, from v1 or v2, and keep it apart from the
// analyst's findings.
func TestRootCauseSectionRendersOneModelInEveryFormat(t *testing.T) {
	manifest := consistencyMatrixManifest()
	v2 := reportRootCauseFromV2(reportRootCauseTestAssessment(), nil)
	for _, tc := range []struct {
		name  string
		view  func(*RunArchiveReport) *ReportRootCause
		title string
		extra []string
	}{
		{"v2", func(*RunArchiveReport) *ReportRootCause { return &v2 }, "Resource pressure", []string{"CPU stays below saturation while latency rises", "Contradicting evidence", "http:cart", "270 ms mean, 90% of the change", "Other steps and time outside requests", "HTTP 5xx errors (mostly 503): 75% of the failures", "payment # unavailable", "Successful requests slowed too",
			"2 cohorts compared with baseline run base-run at the same load, 1 anomaly, 1 unscored", "p75 3100 ms, higher than the baseline",
			"Baseline run base-run partial: pacing changed", "Browser policy policy-1@3", "Excluded outside steady load: 4 buckets", "Unscored " + strings.ReplaceAll(rca.BrowserBaselineNoBaselineCohort, "_", " ") + ": 1 cohort"}},
		{"v1", func(r *RunArchiveReport) *ReportRootCause {
			view := reportRootCauseFromV1(buildRunRootCauseSummary("matrix-run", r))
			if len(view.Observations) == 0 || len(view.Hypotheses) != 0 {
				t.Fatalf("the matrix report's run summary = %+v, want observations and no hypothesis", view)
			}
			return &view
		}, "", []string{reportRunSummaryLabel, "What the run showed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := consistencyMatrixReport()
			report.RootCauseView = tc.view(report)
			title := tc.title
			if title == "" {
				title = report.RootCauseView.Observations[0].Title
			}
			annotations := defaultReportAnnotations(report, "matrix-run", "engineer")
			annotations.Findings = []ReportFinding{{ID: "F-1", Title: "Analyst-only finding", Severity: "major", Observed: "seen by the analyst"}}

			html, err := renderRunArchiveHTMLReportWithAnnotations(report, "engineer", annotations, manifest)
			if err != nil {
				t.Fatal(err)
			}
			section, findings := rcaSectionHTML(t, string(html), "rca"), rcaSectionHTML(t, string(html), "root_cause")
			if !strings.Contains(section, title) || strings.Contains(section, "Analyst-only finding") {
				t.Fatalf("rca section: %s", section)
			}
			for _, want := range tc.extra {
				if !strings.Contains(section, want) {
					t.Fatalf("rca section lacks %q: %s", want, section)
				}
			}
			if !strings.Contains(findings, "Analyst-only finding") || strings.Contains(findings, title) {
				t.Fatalf("findings section: %s", findings)
			}

			profile, _ := lookupRunArchiveReportProfile("engineer")
			pdf := strings.Join(buildRunArchiveReportPDFLines(report, profile, annotations, manifest), "\n")
			if !strings.Contains(pdf, "Root-cause analysis") || !strings.Contains(pdf, title) {
				t.Fatalf("pdf lacks the root cause")
			}
			for _, want := range tc.extra {
				if !strings.Contains(pdf, want) {
					t.Fatalf("pdf lacks %q", want)
				}
			}

			var out bytes.Buffer
			if err := writeRunArchiveReportCSVWithProfileAndAnnotations(report, &out, "engineer", annotations, manifest); err != nil {
				t.Fatal(err)
			}
			rows, err := csv.NewReader(&out).ReadAll()
			if err != nil {
				t.Fatal(err)
			}
			found, browser := false, false
			qualification := map[string]bool{}
			for _, row := range rows {
				if row[0] == "rca" && row[1] == "browser_baseline" && row[2] == "qualification" {
					qualification[row[3]] = true
				}
				if row[0] == "rca" && row[1] == map[string]string{"v1": "observation_1", "v2": "hypothesis_1"}[tc.name] && row[2] == "title" && row[3] == title {
					found = true
				}
				if row[0] == "rca" && row[1] == "browser_baseline" && row[2] == "finding" && strings.Contains(row[3], "p75 3100 ms") {
					browser = true
				}
				if row[0] == "rca" && strings.Contains(strings.Join(row, ","), "Analyst-only finding") {
					t.Fatalf("analyst finding in the rca rows: %v", row)
				}
			}
			if !found || (tc.name == "v2") != browser {
				t.Fatalf("csv lacks the rca hypothesis or browser baseline: %v", rows)
			}
			if tc.name == "v2" {
				for _, want := range []string{"Baseline run base-run partial: pacing changed", "Browser policy policy-1@3", "Excluded outside steady load: 4 buckets"} {
					if !qualification[want] {
						t.Fatalf("csv lacks the baseline qualification %q: %v", want, qualification)
					}
				}
			}
			if tc.name == "v2" {
				if b := report.RootCauseView.BrowserBaseline; b == nil || b.Compared != 2 || b.Anomalies != 1 || b.Unscored != 1 || len(b.Findings) != 1 {
					t.Fatalf("browser baseline view: %+v", b)
				}
			}
		})
	}
}

func TestExecutiveRootCauseShowsTheLeadingHypothesis(t *testing.T) {
	report := consistencyMatrixReport()
	v2 := reportRootCauseFromV2(reportRootCauseTestAssessment(), nil)
	report.RootCauseView = &v2
	html, err := renderRunArchiveHTMLReportWithAnnotations(report, "executive", nil, consistencyMatrixManifest())
	if err != nil {
		t.Fatal(err)
	}
	section := rcaSectionHTML(t, string(html), "rca")
	if !strings.Contains(section, "Resource pressure") || strings.Contains(section, "GC pauses stay flat") || !strings.Contains(section, "1 more ranked in the Engineer report") {
		t.Fatalf("executive rca section: %s", section)
	}
	// A report without an attached view renders the run summary, so the section is never
	// blank.
	report.RootCauseView = nil
	engineer, _ := lookupRunArchiveReportProfile("engineer")
	if data := buildRunArchiveReportRenderData(report, engineer, nil, nil); data.RootCause == nil || data.RootCause.Source != reportRootCauseV1 {
		t.Fatalf("fallback: %+v", data.RootCause)
	}
	// Profiles without the section skip it.
	audit, _ := lookupRunArchiveReportProfile("audit")
	if data := buildRunArchiveReportRenderData(report, audit, nil, nil); data.RootCause != nil {
		t.Fatalf("audit computed a root cause: %+v", data.RootCause)
	}
}

// TestArchiveReportAttachesV2RootCauseWherePresented: the report JSON and
// its exports carry v2 where the project presents it and an analysis
// completed, and v1 otherwise.
func TestArchiveReportAttachesV2RootCauseWherePresented(t *testing.T) {
	server, store := baselineTestServer(t)
	exemplarArchiveFixture(t, server, store, "rca-report-run", func(i int, tx *TransactionEvent) {
		tx.DurationMs = 100 + float64(i%7)
		if i >= 200 {
			tx.DurationMs = 400 + float64(i%7)
		}
	})
	view := func() *ReportRootCause {
		t.Helper()
		reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/rca-report-run/archive/report", nil)
		var report RunArchiveReport
		if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &report) != nil {
			t.Fatalf("report: %d %s", reply.Code, reply.Body.String())
		}
		return report.RootCauseView
	}
	if v := view(); v == nil || v.Source != reportRootCauseV1 || len(v.Notes) != 0 {
		t.Fatalf("not presented: %+v", v)
	}
	t.Setenv("APEXLOAD_RCA_V2_PRESENT_PROJECTS", storage.DefaultProjectID)
	if v := view(); v == nil || v.Source != reportRootCauseV1 || len(v.Notes) != 1 {
		t.Fatalf("presented without an analysis: %+v", v)
	}
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	assessment := completedRCAAssessment(t, server, "rca-report-run", map[string]any{})
	if v := view(); v == nil || v.Source != reportRootCauseV2 || v.AnalysisID != assessment.AnalysisID || v.Revision != assessment.Revision || v.CompletedAt == nil {
		t.Fatalf("presented: %+v", v)
	}
	reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/rca-report-run/archive/report?format=csv&profile=engineer", nil)
	if reply.Code != http.StatusOK || !strings.Contains(reply.Body.String(), "rca,,source,v2") || !strings.Contains(reply.Body.String(), "rca,,analysis_id,"+assessment.AnalysisID) {
		t.Fatalf("csv: %d %s", reply.Code, reply.Body.String())
	}
	if v := view(); len(v.Notes) != 0 {
		t.Fatalf("a current analysis carries notes: %+v", v.Notes)
	}
	// Evidence archived after the analysis changes the archive it judged.
	rewriteCIRunArchiveManifest(t, store, server.runner.archives["rca-report-run"], func(m *RunArchiveManifest) {
		m.SLADetails = append(m.SLADetails, "late monitoring evidence")
	})
	if v := view(); v == nil || v.Source != reportRootCauseV2 || len(v.Notes) != 1 || !strings.Contains(v.Notes[0], "earlier revision") {
		t.Fatalf("an analysis of an earlier archive revision: %+v", v)
	}
}

func TestRootCauseSectionRendersBrowserSelectionWithoutBaselineInEveryFormat(t *testing.T) {
	assessment := reportRootCauseTestAssessment()
	assessment.BrowserBaseline = nil
	assessment.Inputs.BrowserSelection = "sha256:receipt-9999"
	assessment.BrowserSelection = &rca.BrowserBaselineSelection{
		Version:        "browser_selection.v1",
		Status:         "not_selected",
		InventoryCount: 2,
		Policy:         "policy-1@3",
		Reasons:        []string{"no_compatible_candidate"},
		Rejected: []rca.BrowserCandidateRejection{
			{TestID: "cand-run-1", Digest: "sha256:cand-1", Reasons: []string{"policy_revision_mismatch", "step_topology_mismatch"}},
			{TestID: "cand-run-2", Reasons: []string{"clock_unqualified"}},
		},
	}
	v2 := reportRootCauseFromV2(assessment, nil)
	if v2.BrowserBaseline != nil || v2.BrowserSelection == nil {
		t.Fatalf("expected BrowserSelection without BrowserBaseline, got baseline=%+v selection=%+v", v2.BrowserBaseline, v2.BrowserSelection)
	}
	report := consistencyMatrixReport()
	report.RootCauseView = &v2
	manifest := consistencyMatrixManifest()

	html, err := renderRunArchiveHTMLReportWithAnnotations(report, "engineer", nil, manifest)
	if err != nil {
		t.Fatal(err)
	}
	section := rcaSectionHTML(t, string(html), "rca")
	for _, want := range []string{
		"Browser baseline selection (browser_selection.v1, not selected): 2 candidates inspected, policy policy-1@3, receipt sha256:receipt-9999.",
		"Reasons: no_compatible_candidate",
		"Rejected cand-run-1 (policy_revision_mismatch, step_topology_mismatch) [sha256:cand-1]",
		"Rejected cand-run-2 (clock_unqualified)",
	} {
		if !strings.Contains(section, want) {
			t.Fatalf("HTML rca section lacks %q:\n%s", want, section)
		}
	}

	profile, _ := lookupRunArchiveReportProfile("engineer")
	pdf := strings.Join(buildRunArchiveReportPDFLines(report, profile, nil, manifest), "\n")
	for _, want := range []string{
		"Browser baseline selection (browser_selection.v1, not selected): 2 candidates inspected, policy policy-1@3, receipt sha256:receipt-9999.",
		"Reasons: no_compatible_candidate",
		"Rejected cand-run-1 (policy_revision_mismatch, step_topology_mismatch) [sha256:cand-1]",
	} {
		if !strings.Contains(pdf, want) {
			t.Fatalf("PDF lacks %q:\n%s", want, pdf)
		}
	}

	var csvBuf bytes.Buffer
	if err := writeRunArchiveReportCSVWithProfileAndAnnotations(report, &csvBuf, "engineer", nil, manifest); err != nil {
		t.Fatal(err)
	}
	csvBody := csvBuf.String()
	for _, want := range []string{
		"rca,browser_selection,status,not_selected",
		"rca,browser_selection,policy,policy-1@3",
		"rca,browser_selection,receipt_digest,sha256:receipt-9999",
		"rca,browser_selection,reasons,no_compatible_candidate",
		`rca,browser_selection,rejected_candidate,"cand-run-1 (policy_revision_mismatch, step_topology_mismatch) [sha256:cand-1]"`,
	} {
		if !strings.Contains(csvBody, want) {
			t.Fatalf("CSV lacks %q:\n%s", want, csvBody)
		}
	}
}

func TestReportReasonsNameSignatures(t *testing.T) {
	if got := rcaReasonText(rca.ReasonCauseBehind + "database_wait, pool_exhaustion"); got != "A supported cause lies behind this dependency: database wait, pool exhaustion" {
		t.Fatal(got)
	}
	if n := rcaChangeCount([]rca.Anomaly{{Role: rca.RoleSymptom}, {Role: rca.RoleCause}, {Role: rca.RoleDetail}, {Role: rca.RoleContext}}); n != 2 {
		t.Fatal(n)
	}
}

// The report tells what ordered a cause whose onset did not.
func TestReportRootCauseTellsTemporalEvidence(t *testing.T) {
	step := rca.ChainStep{From: "cpu", To: "p95", Relation: rca.RelationPrecedesByLag, Temporal: &rca.Temporal{
		OrderBasis: rca.OrderByLag, Lag: &rca.TemporalLag{Seconds: 40, LowSeconds: 25, HighSeconds: 55, Correlation: 0.9, Pairs: 40}, Dose: 0.8, CoRecovered: true}}
	label := func(id string) string { return id }
	if got := rcaChainLines([]rca.ChainStep{step}, nil, label); len(got) != 1 || got[0] != "cpu changed ahead of p95 (by 25 to 55 s; larger at the same times; ended together)" {
		t.Fatalf("%q", got)
	}
	// A lag that did not settle the order is not told as one.
	step.Relation, step.Temporal = rca.RelationUnordered, &rca.Temporal{OrderBasis: rca.OrderUnknown, Lag: step.Temporal.Lag}
	if got := rcaChainLines([]rca.ChainStep{step}, nil, label); len(got) != 1 || got[0] != "cpu began at about the same time as p95" {
		t.Fatalf("%q", got)
	}
}

// chainedAssessment is a database wait that filled a pool, and a garbage
// collection nothing links to them, with one symptom left over.
func chainedAssessment() *rca.Assessment {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	change := func(id, series string) rca.Anomaly {
		return rca.Anomaly{ID: id, Series: series, Onset: at, End: at.Add(time.Minute), Effect: 100, Unit: "ms", Scope: rca.ScopeTime}
	}
	return &rca.Assessment{
		Outcome:   rca.OutcomeSupported,
		Anomalies: []rca.Anomaly{change("slow", "transaction/Checkout/p95_ms"), change("search", "transaction/Search/p95_ms"), change("wait", "monitor/dynatrace/dt/db_wait/1"), change("pool", "monitor/dynatrace/dt/pool/1")},
		Hypotheses: []rca.Hypothesis{
			{ID: "h-wait", Signature: "database_wait", Rank: 1, Confidence: rca.ConfidenceHigh, Symptoms: []string{"slow"}, Variants: []rca.HypothesisVariant{{ID: "h-variant"}}},
			{ID: "h-pool", Signature: "pool_exhaustion", Rank: 2, Confidence: rca.ConfidenceHigh, Symptoms: []string{"slow"}, SecondaryTo: "h-wait",
				Chain: []rca.ChainStep{{From: "wait", To: "pool", Relation: rca.RelationLeadsTo}}},
			{ID: "h-gc", Signature: "garbage_collection", Rank: 3, Confidence: rca.ConfidenceLow, Symptoms: []string{"slow"}, PossibleUpstream: []string{"h-wait"}},
		},
		Faults:              []rca.Fault{{Root: "h-wait", Members: []string{"h-wait", "h-pool"}, Symptoms: []string{"slow"}}, {Root: "h-gc", Members: []string{"h-gc"}, Symptoms: []string{"slow"}}},
		UnexplainedSymptoms: []string{"search"},
	}
}

func TestReportRootCauseTellsWhatFollowsFromWhat(t *testing.T) {
	view := reportRootCauseFromV2(chainedAssessment(), nil)
	wait, pool, gc := rcaSignatureTitle("database_wait"), rcaSignatureTitle("pool_exhaustion"), rcaSignatureTitle("garbage_collection")
	if !strings.HasSuffix(view.Narrative.Claims[0].Text, "It can account for what follows from it: "+strings.ToLower(pool)+".") || !slices.Equal(view.Faults, []string{"#1 " + wait + ", with #2 " + pool, "#3 " + gc}) ||
		len(view.Unexplained) != 1 || !strings.Contains(view.Unexplained[0], "Search") {
		t.Fatalf("%q %q %q", view.Summary, view.Faults, view.Unexplained)
	}
	if !view.Hypotheses[1].Consequence || view.Hypotheses[1].Relation[0] != "Follows from #1 "+wait || !strings.Contains(view.Hypotheses[1].Chain[0], "came first and can lead to") ||
		view.Hypotheses[0].Relation[0] != "Includes 1 other finding of this cause on mostly the same evidence" || !strings.HasPrefix(view.Hypotheses[2].Relation[0], "May follow from #1 "+wait) {
		t.Fatalf("%+v", view.Hypotheses)
	}
	var lines []string
	pdfRootCauseLines(&lines, &view, view.Hypotheses, time.UTC)
	text := strings.Join(lines, "\n")
	for _, want := range []string{"  Related causes: Follows from #1 " + wait, "Faults and what follows from them:\n  #1 " + wait + ", with #2 " + pool, "Not explained:\n  "} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	findings := agentRCAFindings("run", &RunArchiveReport{RootCauseView: &view})
	if len(findings) != 3 || !strings.HasPrefix(findings[0].Title, "Likely cause #1") || !strings.HasPrefix(findings[1].Title, "Likely consequence #2") {
		t.Fatalf("%+v", findings)
	}
	// Without a chain the faults would only repeat the hypotheses.
	a := chainedAssessment()
	a.Hypotheses[1].SecondaryTo = ""
	a.Faults = []rca.Fault{{Root: "h-wait", Members: []string{"h-wait"}}, {Root: "h-pool", Members: []string{"h-pool"}}}
	if view := reportRootCauseFromV2(a, nil); view.Faults != nil || strings.Contains(view.Summary, "follows") {
		t.Fatalf("%q %q", view.Faults, view.Summary)
	}
}

func TestRCAFaultsAreTrimmedWithTheirHypotheses(t *testing.T) {
	a := chainedAssessment()
	stored := a.Hypotheses
	if !trimRCAAssessment(a, func() bool { return len(a.Hypotheses) <= 1 }) {
		t.Fatal("not trimmed")
	}
	if len(a.Hypotheses) != 1 || len(a.Faults) != 1 || !slices.Equal(a.Faults[0].Members, []string{"h-wait"}) || len(a.UnexplainedSymptoms) != 0 || len(stored) != 3 || len(stored[2].PossibleUpstream) != 1 {
		t.Fatalf("%+v %+v %v", a.Hypotheses, a.Faults, a.UnexplainedSymptoms)
	}
	// Symptoms whose anomalies went are not named.
	b := chainedAssessment()
	b.Hypotheses[0].Chain = []rca.ChainStep{{From: "wait", To: "slow"}}
	trimRCAAssessment(b, func() bool { return len(b.Anomalies) <= 3 })
	if len(b.Hypotheses) != 3 || len(b.Faults) != 2 || len(b.UnexplainedSymptoms) != 0 {
		t.Fatalf("%+v", b)
	}
}

func TestReportRCAEffectOfPatternsAndChance(t *testing.T) {
	for want, a := range map[string]rca.Anomaly{
		"+120 ms, in short bursts":                     {Effect: 120, Unit: "ms", Pattern: rca.PatternBursts},
		"-120 ms, more variable":                       {Effect: -120, Unit: "ms", Pattern: rca.PatternDispersion},
		"+120 ms, slowest results only, within chance": {Effect: 120, Unit: "ms", Pattern: rca.PatternTail, FDRRejected: true},
	} {
		if got := rcaEffectText(a); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// Each symptom's causes are told for a report's reader: when the change began,
// what became of each cause, and how many could not explain it.
func TestReportConsideredCausesOfEachSymptom(t *testing.T) {
	at := time.Date(2026, 10, 5, 10, 5, 0, 0, time.UTC)
	change := rca.Anomaly{ID: "a", Series: "transaction/Checkout/p95_ms", Scope: rca.ScopeTime, Onset: at, Effect: 300, Unit: "ms"}
	again := change
	again.ID, again.Onset = "b", at.Add(35*time.Minute)
	verdict := func(v, contradiction string, reasons, missing []string) rca.SignatureVerdict {
		return rca.SignatureVerdict{Signature: "pool_exhaustion", Verdict: v, Contradiction: contradiction, Reasons: reasons, Missing: missing}
	}
	view := reportRootCauseFromV2(&rca.Assessment{Anomalies: []rca.Anomaly{change, again}, Verdicts: []rca.SymptomVerdicts{
		{Symptom: "a", NotApplicable: []string{"cold_start", "retries"}, Signatures: []rca.SignatureVerdict{
			verdict(signatures.Supported, "", nil, nil), verdict(signatures.Supported, "", []string{rca.ReasonConnectedElsewhere}, nil),
			verdict(signatures.Contradicted, rca.ContradictionConnected, nil, nil), verdict(signatures.Contradicted, rca.ContradictionWeak, nil, nil), verdict(signatures.Contradicted, "", nil, nil),
			verdict(signatures.MissingEvidence, "", nil, []string{"pool_wait"})}},
		{Symptom: "b"}, {Symptom: "trimmed", Series: "transaction/Login/p95_ms"},
	}}, nil)
	var symptoms, statuses []string
	for _, c := range view.Considered {
		symptoms = append(symptoms, c.Symptom)
	}
	for _, c := range view.Considered[0].Causes {
		statuses = append(statuses, c.Status)
	}
	const named = "Checkout · p95 latency (+300 ms, against earlier intervals at the same load) from "
	if !slices.Equal(symptoms, []string{named + "2026-10-05 10:05:00 UTC", named + "2026-10-05 10:40:00 UTC", "Login · p95 latency"}) || view.Considered[0].NotApplicable != 2 {
		t.Fatalf("%q %+v", symptoms, view.Considered[0])
	}
	if !slices.Equal(statuses, []string{rcaCauseSupported, rcaCauseNotSupported, rcaCauseRuledOut, rcaCauseNotSupported, rcaCauseNotSupported, rcaCauseNotMeasured}) || !slices.Equal(view.Considered[0].Causes[5].Reasons, []string{"Not measured: " + guidanceKindLabel("pool_wait")}) {
		t.Fatalf("%q %+v", statuses, view.Considered[0].Causes[5])
	}
}

// Two alike changes of one series are told apart by when each began.
func TestReportHeadingsSayWhenAChangeBegan(t *testing.T) {
	at := time.Date(2026, 10, 5, 10, 5, 0, 0, time.UTC)
	change := rca.Anomaly{ID: "a", Series: "transaction/Checkout/error_rate", Scope: rca.ScopeTime, Onset: at, Effect: 20, Unit: "%",
		Contributions: []rca.Contribution{{Action: "POST /pay"}}, Errors: []rca.ErrorClassShare{{Class: "timeout"}}}
	again := change
	again.ID, again.Onset = "b", at.Add(35*time.Minute)
	anomalies := []rca.Anomaly{change, again}
	steps, results := reportStepContributions(anomalies, nil), reportErrorStructure(anomalies, nil)
	spent := reportAttributions(&rca.Assessment{Attributions: []rca.Attribution{{Symptom: "a"}, {Symptom: "b"}}}, map[string]rca.Anomaly{"a": change, "b": again}, nil)
	if len(steps) != 2 || len(results) != 2 || len(spent) != 2 {
		t.Fatalf("%+v %+v %+v", steps, results, spent)
	}
	for i, want := range []string{"from 2026-10-05 10:05:00 UTC", "from 2026-10-05 10:40:00 UTC"} {
		for _, heading := range []string{steps[i].Change, results[i].Change, spent[i].Change} {
			if !strings.HasSuffix(heading, want) {
				t.Errorf("%q does not end in %q", heading, want)
			}
		}
	}
}
