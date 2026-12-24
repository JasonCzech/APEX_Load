package api

import (
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca"
)

func computedSectionsReport() *RunArchiveReport {
	report := consistencyMatrixReport()
	good, knee, crossed := 4, 6, 8
	gained, median := 0.4, 2.5
	report.Insights = []ReportInsight{
		{ID: insightSLACrossedAtLoad, Severity: insightSeverityMajor, Sentence: "P95 crossed the 800 ms SLA at 8 VUsers <checkout>.", Evidence: map[string]float64{"vusers": 8, "p95_ms": 871}},
		{ID: insightConnectionReuseLow, Severity: insightSeverityMinor, Subject: "Login", Sentence: "Login reused 12% of connections."},
	}
	report.InsightsNotEvaluated = []ReportInsightNotEvaluated{{ID: insightGeneratorMemoryGrowth, Reason: "no load generator memory samples"}}
	report.Scalability = &RunArchiveScalability{
		ThroughputBasis: scalabilityBasisScript,
		SLAMs:           800,
		KneeAtVUsers:    &knee, KneeLastGoodVUsers: &good, KneeQuality: rca.KneeStrong, KneeMarginalThroughput: &gained, MedianMarginalThroughput: &median,
		SLACrossedAtVUsers: &crossed,
		Points: []RunArchiveScalabilityPoint{
			{StageIndex: 0, VUsers: 2, Throughput: 4.26, P95Ms: 310, P95Group: "checkout"},
			{StageIndex: 1, VUsers: 8, Throughput: 1250.5, P95Ms: 871.4, P95Group: "checkout", Partial: true},
			{StageIndex: 2, VUsers: 2, Throughput: 0.004, P95Ms: 42.26, RampDown: true},
		},
	}
	report.Targets = []RunArchiveTarget{
		{Host: "api.example.test", Port: 443, Protocol: "https", Requests: 19000, SharePct: 97.3},
		{Host: archiveReportTargetOther, Requests: 523, SharePct: 2.7},
	}
	return report
}

func renderComputedSection(t *testing.T, report *RunArchiveReport, id string) (string, []string, [][4]string) {
	t.Helper()
	profile, _ := lookupRunArchiveReportProfile("engineer")
	data := buildRunArchiveReportRenderData(report, profile, nil, nil)
	section := reportSectionRegistry[id]
	html, err := section.HTML(&data)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	section.PDF(&data, &lines)
	var rows [][4]string
	if err := section.CSV(&data, func(s, k, m, v string) error { rows = append(rows, [4]string{s, k, m, v}); return nil }); err != nil {
		t.Fatal(err)
	}
	if section.Label != reportSectionTitle(id) || len(lines) == 0 || lines[0] != reportSectionTitle(id) || len(rows) == 0 {
		t.Fatalf("%s: label %q, lines %v, %d CSV rows", id, section.Label, lines, len(rows))
	}
	return string(html), lines, rows
}

func csvHasRow(rows [][4]string, section, key, metric, value string) bool {
	return slices.Contains(rows, [4]string{section, key, metric, value})
}

func TestInsightsSectionRendersFindingsAndNotEvaluated(t *testing.T) {
	report := computedSectionsReport()
	html, lines, rows := renderComputedSection(t, report, reportSectionInsights)
	for _, want := range []string{"<h2>Insights</h2>", `<span class="pill warn">Major</span>`, "8 VUsers &lt;checkout&gt;.", "<h3>Not evaluated</h3>", "<strong>Load generator memory growth</strong>: no load generator memory samples"} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML lacks %q:\n%s", want, html)
		}
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "- [Minor] Login reused 12% of connections.") || !strings.Contains(joined, "  Load generator memory growth: no load generator memory samples") {
		t.Errorf("PDF lines:\n%s", joined)
	}
	if !csvHasRow(rows, "insight", "connection_reuse_low / Login", "severity", "minor") || !csvHasRow(rows, "insight", "sla_crossed_at_load", "evidence_p95_ms", "871") ||
		!csvHasRow(rows, "insight_not_evaluated", "generator_memory_growth", "reason", "no load generator memory samples") {
		t.Errorf("CSV rows: %v", rows)
	}
	data := runArchiveHTMLReportData{Report: report}
	if !reportInsightsApply(&data) {
		t.Fatal("insights do not apply")
	}
	report.Insights = nil
	if reportInsightsApply(&data) {
		t.Fatal("an empty insights field applies")
	}
	html, _, rows = renderComputedSection(t, report, reportSectionInsights)
	if !strings.Contains(html, "No rule-based findings") || !csvHasRow(rows, "insight_not_evaluated", "generator_memory_growth", "reason", "no load generator memory samples") {
		t.Fatalf("empty insights: %s %v", html, rows)
	}
	report.InsightsNotEvaluated = nil
	if _, _, rows = renderComputedSection(t, report, reportSectionInsights); rows[0][2] != "note" {
		t.Fatalf("no insights at all: %v", rows)
	}
}

func TestScalabilitySectionRendersStagesAndSentences(t *testing.T) {
	report := computedSectionsReport()
	html, lines, rows := renderComputedSection(t, report, reportSectionScalability)
	for _, want := range []string{
		"<h2>Scalability</h2>", "successful script transactions per second",
		`<td class="num">2</td><td class="num">8</td><td class="num">1,250.5</td><td class="num">871</td><td>checkout</td><td>Partial</td>`,
		`<td class="num">&lt;0.01</td><td class="num">42.3</td><td>—</td><td>Ramp-down</td>`,
		"Knee between 4 and 6 VUsers. Throughput gained 0.40/s per added VUser past it, against 2.5/s before it.",
		"SLA crossed at 8 VUsers: P95 went over the 800 ms limit and no later ramp-up stage came back under it.",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML lacks %q:\n%s", want, html)
		}
	}
	if !slices.Contains(lines, "|1|2|4.3|310|checkout|—|") {
		t.Errorf("PDF lines: %v", lines)
	}
	for _, want := range [][4]string{
		{"scalability", "", "throughput_basis", "script_transactions"},
		{"scalability", "", "knee_at_vusers", "6"},
		{"scalability", "", "knee_last_good_vusers", "4"},
		{"scalability", "", "sla_crossed_at_vusers", "8"},
		{"scalability", "stage_1", "partial", "true"},
		{"scalability", "stage_2", "ramp_down", "true"},
	} {
		if !slices.Contains(rows, want) {
			t.Errorf("CSV lacks %v", want)
		}
	}

	// Without a knee or a crossing the sentences say why.
	report.Scalability.KneeAtVUsers, report.Scalability.SLACrossedAtVUsers = nil, nil
	report.Scalability.ThroughputBasis = scalabilityBasisTransactions
	report.InsightsNotEvaluated = []ReportInsightNotEvaluated{{ID: insightScalabilityKnee, Reason: "fewer than 4 ramp-up stages"}}
	sentences := reportScalabilitySentences(report)
	if !slices.Equal(sentences, []string{"Knee not evaluated: fewer than 4 ramp-up stages", "P95 stayed within the 800 ms limit at every ramp-up stage."}) {
		t.Fatalf("sentences = %v", sentences)
	}
	report.InsightsNotEvaluated = []ReportInsightNotEvaluated{{ID: insightSLACrossedAtLoad, Reason: "no stage under the limit before it"}}
	if sentences := reportScalabilitySentences(report); sentences[1] != "SLA crossing not evaluated: no stage under the limit before it" || !strings.HasPrefix(sentences[0], "No knee") {
		t.Fatalf("sentences = %v", sentences)
	}
	if html, _, _ := renderComputedSection(t, report, reportSectionScalability); !strings.Contains(html, "automatic request rows included") {
		t.Fatal("the transactions basis is not stated")
	}

	data := runArchiveHTMLReportData{Report: report}
	report.Scalability.Points = nil
	if reportScalabilityApply(&data) {
		t.Fatal("a curve with no points applies")
	}
	report.Scalability = nil
	if reportScalabilityApply(&data) || data.ScalabilityView() != nil {
		t.Fatal("a missing curve applies")
	}
	if html, _, rows := renderComputedSection(t, report, reportSectionScalability); !strings.Contains(html, "No load stages") || rows[0][2] != "note" {
		t.Fatalf("missing curve: %s %v", html, rows)
	}
}

func TestTargetsSectionRendersHostsByRequests(t *testing.T) {
	report := computedSectionsReport()
	html, lines, rows := renderComputedSection(t, report, reportSectionTargets)
	for _, want := range []string{
		"<h2>Targets</h2>",
		`<td class="mono">api.example.test</td><td class="num">443</td><td>https</td><td class="num">19,000</td><td class="num">97.3%</td>`,
		`<td class="mono">(other)</td><td class="num">—</td><td>—</td><td class="num">523</td>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML lacks %q:\n%s", want, html)
		}
	}
	if !slices.Contains(lines, "|api.example.test|443|https|19,000|97.3%|") {
		t.Errorf("PDF lines: %v", lines)
	}
	if !csvHasRow(rows, "target", "api.example.test:443", "requests", "19000") || !csvHasRow(rows, "target", "(other)", "share_pct", "2.7") {
		t.Errorf("CSV rows: %v", rows)
	}
	data := runArchiveHTMLReportData{Report: report}
	report.Targets = nil
	if reportTargetsApply(&data) {
		t.Fatal("no targets applies")
	}
	if html, _, rows := renderComputedSection(t, report, reportSectionTargets); !strings.Contains(html, "No request targets") || rows[0][2] != "note" {
		t.Fatalf("no targets: %s %v", html, rows)
	}
}

// TestComputedSectionsAreOmittedWhenEmpty: a definition that places the
// three sections renders them when the run has the facts and names them
// under "Not captured" when it does not.
func TestComputedSectionsAreOmittedWhenEmpty(t *testing.T) {
	pinReportGeneratedAt(t)
	def := ReportDefinition{ID: "facts", Name: "Facts", BaseProfile: "engineer", Blocks: []ReportBlockRef{
		{ID: "b1", Block: "card.findings"},
		{ID: "b2", Block: "card.scalability"},
		{ID: "b3", Block: "card.targets"},
	}}
	profile := profileForDefinitionForTest(t, def)
	if !slices.Equal(profile.SectionOrder, []string{"insights", "root_cause", "scalability", "targets"}) {
		t.Fatalf("sections = %v", profile.SectionOrder)
	}
	full, err := renderRunArchiveHTMLReportForProfile(computedSectionsReport(), profile, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"insights", "scalability", "targets"} {
		if reportSectionMarkerCount(string(full), id) != 1 {
			t.Errorf("%s did not render", id)
		}
	}
	empty, err := renderRunArchiveHTMLReportForProfile(consistencyMatrixReport(), profile, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"insights", "scalability", "targets"} {
		if reportSectionMarkerCount(string(empty), id) != 0 {
			t.Errorf("%s rendered without its facts", id)
		}
	}
	if !strings.Contains(string(empty), "Not captured for this run: Insights, Scalability, Targets.") {
		t.Fatal("the empty sections are not named")
	}
}
