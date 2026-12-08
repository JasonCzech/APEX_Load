package api

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
	"time"
)

const pptxTestAutoName = "InquireCollectionData_POST_https_csi_perf_t3_test_att_com_38443_Services_co"

// pptxTestRows builds CSV rows: group, then key/metric/value triples.
func pptxTestRows(group string, triples ...string) []pptxCSVRow {
	var rows []pptxCSVRow
	for index := 0; index+2 < len(triples); index += 3 {
		rows = append(rows, pptxCSVRow{Group: group, Key: triples[index], Metric: triples[index+1], Value: triples[index+2]})
	}
	return rows
}

// TestPPTXPivotsLongFormRows: a section's single-item rows are headline
// stat cards and KEY POINTS; its keyed rows are one row per item with a
// column per measure; constant columns are KEY POINTS; a "_kind" column
// colours its base column; long automatic names are shortened with the
// full names in the speaker notes.
func TestPPTXPivotsLongFormRows(t *testing.T) {
	rows := pptxTestRows("overview",
		"", "schema_version", "apexload.archive_report.v1",
		"", "population", "archive_records",
		"", "transactions", "95907",
		"", "avg_response_ms", "567.6384342227394",
		"", "error_pct", "0",
		"", "peak_tps", "80.0677693599863",
		"", "peak_active_vusers", "20",
		"", "completeness_score_pct", "85",
		"", "p95_ms", "1007.3")
	for _, item := range []struct{ key, volume, p95, result, kind string }{
		{pptxTestAutoName, "19529", "755.98", "Pass — near limit (94%)", "warn"},
		{"InquireCollectionData", "19523", "818.36", "Fail", "fail"},
		{"InquireDispatchWorkOrderList", "12440", "1149.48", "Fail", "fail"},
	} {
		rows = append(rows, pptxTestRows("sla",
			item.key, "volume", item.volume,
			item.key, "p95_ms", item.p95,
			item.key, "percentile_quality", "exact",
			item.key, "sla_ms", "800",
			item.key, "result", item.result,
			item.key, "result_kind", item.kind,
			item.key, "notes", "")...)
	}
	block := pptxBlock{Title: "SLA", Server: true}
	pptxShapeServerRows(&block, rows, time.UTC)
	var cards []string
	for _, fact := range block.Facts {
		cards = append(cards, fact.Label+"="+fact.Value)
	}
	if got := strings.Join(cards, "|"); got != "Transactions=95,907|Error (%)=0|P95 (ms)=1,007.3|Peak TPS=80.1|Peak active VUsers=20|Completeness score (%)=85" {
		t.Fatalf("cards = %s", got)
	}
	// The population the cards count is their caption, not a point.
	if block.FactsCaption != "Population: Archive records" {
		t.Fatalf("caption = %q", block.FactsCaption)
	}
	var points []string
	for _, point := range block.Points {
		points = append(points, pptxPointText(point))
	}
	joined := strings.Join(points, "|")
	if strings.Contains(joined, "Population —") {
		t.Errorf("the captioned population is a point: %s", joined)
	}
	for _, want := range []string{"Average response (ms) — 567.6", "Percentile quality — Exact (every row)", "SLA (ms) — 800 (every row)"} {
		if !strings.Contains(joined, want) {
			t.Errorf("points lack %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "Schema") {
		t.Errorf("a machine field is a point: %s", joined)
	}
	if len(block.Tables) != 1 {
		t.Fatalf("tables = %+v", block.Tables)
	}
	table := block.Tables[0]
	if got := strings.Join(table.Columns, "|"); got != "Transaction|Volume|P95 (ms)|Result" {
		t.Fatalf("columns = %s", got)
	}
	if !table.Pack || !table.Numeric[1] || table.Numeric[3] || len(table.Rows) != 3 {
		t.Fatalf("table = %+v", table)
	}
	if table.Rows[0][0] != "InquireCollectionData · POST …" || table.Rows[1][0] != "InquireCollectionData" || table.Rows[0][1] != "19,529" {
		t.Fatalf("rows = %q", table.Rows)
	}
	if table.Tones[0][3] != "warn" || table.Tones[1][3] != "bad" {
		t.Fatalf("tones = %q", table.Tones)
	}
	if notes := strings.Join(block.Notes, "\n"); !strings.Contains(notes, "InquireCollectionData · POST … = "+pptxTestAutoName) {
		t.Fatalf("full names not in the notes: %q", notes)
	}
	// The cards, the table and the points share one slide.
	slides := pptxSlidesForBlock(block)
	if len(slides) != 1 || len(slides[0].Facts) != 6 || len(slides[0].Stack) != 1 || len(slides[0].Points) == 0 {
		t.Fatalf("slides = %+v", slides)
	}
	body := pptxSlideXML(slides[0], "", 2)
	for _, want := range []string{`name="Stat card"`, ">Transaction<", ">InquireCollectionData · POST …<", `val="B45309"/></a:solidFill><a:latin typeface="Calibri"/><a:cs typeface="Calibri"/></a:rPr><a:t>Pass — near limit (94%)<`, ">KEY POINTS<"} {
		if !strings.Contains(body, want) {
			t.Errorf("slide lacks %q", want)
		}
	}
}

// TestPPTXDisplayValuesAndNames: tokens read as words, booleans as Yes/No,
// times in the report's zone; long names are shortened.
func TestPPTXDisplayValuesAndNames(t *testing.T) {
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip(err)
	}
	for value, want := range map[string]string{"true": "Yes", "false": "No", "needs_review": "Needs review", "1234567": "1,234,567", "n/a": "n/a", "2026-11-28T21:03:19Z": "Nov 28, 2026, 3:03:19 PM CST", "Pass — near limit (94%)": "Pass — near limit (94%)"} {
		if got := pptxDisplayValue(value, chicago); got != want {
			t.Errorf("pptxDisplayValue(%q) = %q, want %q", value, got, want)
		}
	}
	if got := pptxDisplayValue("2026-11-28T21:03:19Z", time.UTC); !strings.HasSuffix(got, "UTC") {
		t.Errorf("a server-only time = %q", got)
	}
	if got, cut := pptxDisplayName(pptxTestAutoName); got != "InquireCollectionData · POST …" || !cut {
		t.Errorf("auto name = %q", got)
	}
	long := strings.Repeat("segment-", 10) + "end"
	if got, cut := pptxDisplayName(long); !cut || !strings.Contains(got, "…") || !strings.HasSuffix(got, "end") || len([]rune(got)) != pptxMaxNameRunes {
		t.Errorf("long name = %q", got)
	}
	if got, cut := pptxDisplayName("Login"); got != "Login" || cut {
		t.Errorf("short name = %q", got)
	}
	// A time-keyed pivot states its keys in the report's zone.
	rows := pptxTestRows("summary_timeline", "2026-11-28T21:03:19Z", "tps", "1", "2026-11-28T21:03:24Z", "tps", "2", "2026-11-28T21:03:29Z", "tps", "3")
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, rows, chicago)
	if len(block.Tables) != 1 || block.Tables[0].Columns[0] != "Time" || block.Tables[0].Rows[0][0] != "Nov 28, 2026, 3:03:19 PM CST" {
		t.Fatalf("time pivot = %+v", block.Tables)
	}
}

// TestPPTXFindingCards: items with titles and severities are finding cards
// (severity chip in its tone, title, observed text, other fields labelled);
// the group's untitled summary item is facts; cards run six a slide.
func TestPPTXFindingCards(t *testing.T) {
	rows := pptxTestRows("risk_summary",
		"F-01", "title", "SLA target breached",
		"F-01", "severity", "major",
		"F-01", "observed", "2 of 2 transactions exceeded P95 ≤ 800 ms.",
		"F-01", "impact", "Service-level objectives were not met.",
		"F-02", "title", "Throughput below target",
		"F-02", "severity", "minor",
		"F-02", "observed", "Throughput was below its pace.")
	rows = append(rows, pptxTestRows("rca",
		"", "outcome", "breached",
		"", "summary", "The strongest signal is telemetry health.",
		"hypothesis_1", "title", "Telemetry health degraded",
		"hypothesis_1", "severity", "critical",
		"hypothesis_1", "detail", "max sample age 2878 ms")...)
	block := pptxBlock{Title: "Top risks", Server: true}
	pptxShapeServerRows(&block, rows, time.UTC)
	if len(block.Findings) != 3 || block.Findings[0].Tone != "bad" || block.Findings[1].Tone != "warn" || block.Findings[2].Key != "hypothesis_1" {
		t.Fatalf("findings = %+v", block.Findings)
	}
	if block.Findings[0].Body != "2 of 2 transactions exceeded P95 ≤ 800 ms.\nImpact: Service-level objectives were not met." {
		t.Fatalf("body = %q", block.Findings[0].Body)
	}
	if len(block.Facts) != 1 || block.Facts[0].Value != "Breached" || len(block.Points) != 1 {
		t.Fatalf("the untitled item: facts %+v points %+v", block.Facts, block.Points)
	}
	// A row of findings (two beside the KEY POINTS card) shares the stat
	// card's slide; the rest follow.
	slides := pptxSlidesForBlock(block)
	if len(slides) != 2 || len(slides[0].Facts) != 1 || len(slides[0].Findings) != 2 || len(slides[1].Findings) != 1 {
		t.Fatalf("slides = %+v", slides)
	}
	body := pptxSlideXML(slides[0], "", 3) + pptxSlideXML(slides[1], "", 4)
	for _, want := range []string{`name="Finding card"`, `name="Stat card"`, ">MAJOR<", ">F-01<", ">SLA target breached<", ">CRITICAL<", `val="FCE7F3"`} {
		if !strings.Contains(body, want) {
			t.Errorf("finding slide lacks %q", want)
		}
	}
	many := pptxBlock{Title: "Findings", Server: true}
	for range 8 {
		many.Findings = append(many.Findings, block.Findings[0])
	}
	if slides := pptxSlidesForBlock(many); len(slides) != 2 || len(slides[0].Findings) != 6 || len(slides[1].Findings) != 2 {
		t.Fatalf("8 findings: %d slides", len(slides))
	}
}

// TestPPTXCompactSections: near-empty server sections are compact; runs of
// them share "At a glance" slides, each keeping its title; a verdict, a
// table or a captured block never is.
func TestPPTXCompactSections(t *testing.T) {
	recommendations := pptxBlock{Title: "Recommendations", Eyebrow: "VERDICT", Server: true, Lines: []string{"No recommendations were recorded."}, Notes: []string{"Say who owns the fixes."}}
	signoff := pptxBlock{Title: "Sign-off", Eyebrow: "VERDICT", Server: true, Facts: []SnapshotFact{{Label: "Prepared by", Value: "n/a"}}}
	context := pptxBlock{Title: "Run context", Eyebrow: "SETUP & EVIDENCE", Server: true, Points: []pptxPoint{{Label: "Runtime overrides", Text: "Yes"}}}
	for _, block := range []pptxBlock{recommendations, signoff, context} {
		if !pptxBlockIsCompact(block) {
			t.Fatalf("%s is not compact", block.Title)
		}
	}
	verdict := pptxBlock{Title: "Verdict", Server: true, Facts: []SnapshotFact{{Label: "Status", Value: "Fail", Tone: "bad"}}}
	table := pptxBlock{Title: "Table", Server: true, Facts: signoff.Facts, Tables: []pptxTable{{Columns: []string{"a"}}}}
	captured := pptxBlock{Title: "Captured", Facts: signoff.Facts}
	long := pptxBlock{Title: "Long", Server: true, Lines: []string{strings.Repeat("word ", 40)}}
	for _, block := range []pptxBlock{verdict, table, captured, long, {Title: "Empty", Server: true}} {
		if pptxBlockIsCompact(block) {
			t.Fatalf("%s is compact", block.Title)
		}
	}
	slides := pptxCompactSlides([]pptxBlock{recommendations, signoff, context})
	if len(slides) != 1 || slides[0].Title != "At a glance" || slides[0].Eyebrow != "AT A GLANCE" || len(slides[0].Compact) != 3 || slides[0].Subtitle != "Recommendations · Sign-off · Run context" {
		t.Fatalf("slides = %+v", slides)
	}
	if strings.Join(slides[0].Notes, "|") != "Recommendations:|Say who owns the fixes." {
		t.Fatalf("notes = %q", slides[0].Notes)
	}
	body := pptxSlideXML(slides[0], "", 4)
	if strings.Count(body, `name="Compact card"`) != 3 || !strings.Contains(body, ">Sign-off<") || !strings.Contains(body, ">No recommendations were recorded.<") || !strings.Contains(body, ">Prepared by: <") {
		t.Fatalf("compact slide = %s", body)
	}
	// One compact block alone keeps its own title.
	if alone := pptxCompactSlides([]pptxBlock{signoff}); len(alone) != 1 || alone[0].Title != "Sign-off" || alone[0].Eyebrow != "VERDICT" {
		t.Fatalf("alone = %+v", alone)
	}
	// Seven make two slides.
	seven := []pptxBlock{signoff, signoff, signoff, signoff, signoff, signoff, signoff}
	var compact []pptxSlide
	for start := 0; start < len(seven); start += pptxCompactPerSlide {
		compact = append(compact, pptxCompactSlides(seven[start:min(start+pptxCompactPerSlide, len(seven))])...)
	}
	if len(compact) != 2 || len(compact[0].Compact) != 6 {
		t.Fatalf("seven compact blocks: %d slides", len(compact))
	}
}

// TestPPTXServerFiguresPair: a server section's figures run two a slide,
// the second embedded under its own relationship.
func TestPPTXServerFiguresPair(t *testing.T) {
	charts, err := rasterizeReportCharts([]reportDocumentChartSpec{
		{ID: "a", Title: "A", Unit: "ms", Height: reportChartHeight, Series: []reportChartSeries{{Label: "a", Color: reportChartAccent, Values: []float64{1, 2}}}},
		{ID: "b", Title: "B", Unit: "ms", Height: reportChartHeight, Series: []reportChartSeries{{Label: "b", Color: reportChartAccent, Values: []float64{2, 1}}}},
		{ID: "c", Title: "C", Unit: "ms", Height: reportChartHeight, Series: []reportChartSeries{{Label: "c", Color: reportChartAccent, Values: []float64{1, 1}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	slides := pptxSlidesForBlock(pptxBlock{Title: "Graphs", Server: true, Figures: charts})
	if len(slides) != 2 || slides[0].Figure2 == nil || slides[1].Figure2 != nil {
		t.Fatalf("slides = %+v", slides)
	}
	var deck bytes.Buffer
	if err := writePPTXPackage(&deck, "Pairs", slides); err != nil {
		t.Fatal(err)
	}
	parts := pptxParts(t, deck.Bytes())
	if !strings.Contains(string(parts["ppt/slides/_rels/slide1.xml.rels"]), `Id="rId4"`) || !strings.Contains(string(parts["ppt/slides/slide1.xml"]), `r:embed="rId4"`) || len(parts["ppt/media/image3.png"]) == 0 {
		t.Fatal("the second figure is not embedded")
	}
	// A captured block's figures stay one a slide.
	if slides := pptxSlidesForBlock(pptxBlock{Title: "Captured", Figures: charts}); len(slides) != 3 {
		t.Fatalf("captured figures: %d slides", len(slides))
	}
}

// TestPPTXHeadlineCardsUseTheReportPopulation: an overview section writes
// the archive-records overview, the metric populations and the report's
// own KPI set; the stat cards are the KPI set alone (the dashboard's
// tiles), and the archive-record figures are KEY POINTS named as such,
// never mixed into the card row.
func TestPPTXHeadlineCardsUseTheReportPopulation(t *testing.T) {
	rows := pptxTestRows("overview", "", "schema_version", "apexload.archive_report.v1")
	for _, population := range []struct{ key, count, peak string }{{"action", "31972", "41.92"}, {"transaction", "63935", "83.84"}, {"unknown", "0", "Unknown"}} {
		rows = append(rows, pptxTestRows("metric_populations",
			population.key, "count", population.count,
			population.key, "errors", "0",
			population.key, "p95_ms", "987.37",
			population.key, "peak_tps", population.peak)...)
	}
	rows = append(rows, pptxTestRows("overview",
		"", "population", "archive_records",
		"", "transactions", "95907",
		"", "errors", "0",
		"", "error_pct", "0",
		"", "avg_response_ms", "567.6384342227394",
		"", "peak_tps", "80.0677693599863",
		"", "peak_active_vusers", "20",
		"", "completeness_score_pct", "85",
		"", "completeness_status", "needs_review")...)
	rows = append(rows, pptxTestRows("kpis",
		"script", "label", "Transactions",
		"script", "population", "transaction",
		"script", "count", "31963",
		"script", "errors", "0",
		"script", "avgResponseTime", "612.0015523574147",
		"script", "p95", "1007.3164823425021",
		"script", "p95_percentile_source", "approximate",
		"script", "p99", "1443.8206754334628",
		"script", "p99_percentile_source", "approximate",
		"script", "errorRate", "0",
		"script", "throughputPeak", "41.92056053778091",
		"script", "vusersPeak", "20")...)
	block := pptxBlock{Title: "Executive Overview", Server: true}
	pptxShapeServerRows(&block, rows, time.UTC)
	var cards []string
	for _, fact := range block.Facts {
		cards = append(cards, fact.Label+"="+fact.Value)
	}
	// The HTML executive overview's tiles, in its order; the count is a
	// point.
	if got := strings.Join(cards, "|"); got != "Peak throughput=41.9 /s|P95 response time=≈ 1,007 ms|Error rate=0.00%|Peak VUsers=20" {
		t.Fatalf("cards = %s", got)
	}
	if block.FactsCaption != "Headline metrics: Transactions · whole run" {
		t.Fatalf("caption = %q", block.FactsCaption)
	}
	slide := pptxSlidesForBlock(block)[0]
	if slide.FactsCaption != block.FactsCaption || !strings.Contains(pptxSlideXML(slide, "", 2), ">Headline metrics: Transactions · whole run<") {
		t.Fatal("the caption is not drawn above the cards")
	}
	var points []string
	for _, point := range block.Points {
		points = append(points, pptxPointText(point))
	}
	joined := strings.Join(points, "|")
	for _, want := range []string{"Archive records · Transactions — 95,907", "Archive records · Peak TPS — 80.1", "Archive records · Errors — 0", "Headline metrics · Count — 31,963", "Headline metrics · Errors — 0", "Headline metrics · P99 response time — ≈ 1,444 ms", "Headline metrics · Avg response time — 612 ms", "Metric populations · Errors — 0 (every row)"} {
		if !strings.Contains(joined, want) {
			t.Errorf("points lack %q: %s", want, joined)
		}
	}
	for _, unwanted := range []string{"Archive records · Population", "Headline metrics · Label", "Headline metrics · Population", "Schema"} {
		if strings.Contains(joined, unwanted) {
			t.Errorf("points hold %q: %s", unwanted, joined)
		}
	}
	// The report's own population's other figures come first.
	if !strings.HasPrefix(block.Points[0].Label, "Headline metrics · ") {
		t.Errorf("first point = %+v", block.Points[0])
	}
	// The populations read as the HTML's verdict table names them, even on
	// a report whose KPI set is the collapsed "Transactions".
	if len(block.Tables) != 1 || block.Tables[0].Columns[0] != "Population" {
		t.Fatalf("tables = %+v", block.Tables)
	}
	var populations []string
	for _, row := range block.Tables[0].Rows {
		populations = append(populations, row[0])
	}
	if got := strings.Join(populations, "|"); got != "Requests / actions|Named transactions|Unclassified legacy records" {
		t.Fatalf("populations = %s", got)
	}
	// A goal run's card is the throughput against its target, as the
	// set's ThroughputTile; a small error rate reads "<0.01%" and warns; a
	// tile with no value reads "—"; only a described quality is "≈".
	goal := pptxTestRows("kpis",
		"action", "label", "Requests",
		"action", "count", "100",
		"action", "p95", "",
		"action", "p99", "1443.8",
		"action", "p99_percentile_source", "exact",
		"action", "errorRate", "0.004",
		"action", "throughput", "48.26",
		"action", "throughput_target", "50",
		"action", "vusersPeak", "5")
	goalBlock := pptxBlock{Server: true}
	pptxShapeServerRows(&goalBlock, goal, time.UTC)
	cards = nil
	for _, fact := range goalBlock.Facts {
		cards = append(cards, fact.Label+"="+fact.Value+"/"+fact.Tone)
	}
	if got := strings.Join(cards, "|"); got != "Throughput / target=48.3 / 50.0 /s/|P95 response time=—/|Error rate=<0.01%/warn|Peak VUsers=5/" {
		t.Fatalf("goal cards = %s", got)
	}
	points = nil
	for _, point := range goalBlock.Points {
		points = append(points, pptxPointText(point))
	}
	if joined := strings.Join(points, "|"); !strings.Contains(joined, "P99 response time — 1,444 ms") || strings.Contains(joined, "≈") {
		t.Fatalf("goal points = %s", joined)
	}
	for source, approximate := range map[string]bool{"exact": false, "approximate": true, "approximate_tdigest": true, "averaged": true, "mystery": false} {
		set, _ := pptxKPISet([]pptxFact{{Group: pptxKPIGroup, Metric: "p95", Raw: "10"}, {Group: pptxKPIGroup, Metric: "p95_percentile_source", Raw: source}})
		if len(set.KPIs) != 1 || set.KPIs[0].Approximate != approximate {
			t.Errorf("source %q: approximate = %+v", source, set.KPIs)
		}
	}
	for _, point := range goalBlock.Points {
		if strings.Contains(point.Label, "target") {
			t.Fatalf("the target is a point beside its card: %+v", point)
		}
	}
	// With no KPI group the cards still come from one group only.
	other := pptxBlock{Server: true}
	pptxShapeServerRows(&other, append(pptxTestRows("first", "", "transactions", "10", "", "note_text", "x"), pptxTestRows("second", "", "p95_ms", "5", "", "peak_tps", "2")...), time.UTC)
	if len(other.Facts) != 1 || other.Facts[0].Value != "10" {
		t.Fatalf("cards from two groups: %+v", other.Facts)
	}
}

// TestPPTXRepeatedItemMeasures: a key whose measure repeats (two samples
// at one time, a transaction in two SLA result sets) is a second numbered
// row, not an overwrite of the first.
func TestPPTXRepeatedItemMeasures(t *testing.T) {
	rows := pptxTestRows("summary_timeline",
		"2026-11-28T21:33:14Z", "tps", "1", "2026-11-28T21:33:14Z", "p95_ms", "10",
		"2026-11-28T21:33:19Z", "tps", "2", "2026-11-28T21:33:19Z", "p95_ms", "20",
		"2026-11-28T21:33:19Z", "tps", "3", "2026-11-28T21:33:19Z", "p95_ms", "30")
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, rows, time.UTC)
	if len(block.Tables) != 1 || len(block.Tables[0].Rows) != 3 {
		t.Fatalf("timeline = %+v", block.Tables)
	}
	table := block.Tables[0]
	if table.Rows[1][0] != "Nov 28, 2026, 9:33:19 PM UTC" || table.Rows[1][1] != "2" || table.Rows[2][0] != "Nov 28, 2026, 9:33:19 PM UTC (2)" || table.Rows[2][1] != "3" || table.Rows[2][2] != "30" {
		t.Fatalf("rows = %q", table.Rows)
	}
	if got := pptxTableRestSentence(table, 104); got != "104 more time points are in the CSV export." {
		t.Fatalf("rest sentence = %q", got)
	}
	sla := pptxTestRows("sla",
		"Login", "p95_ms", "700", "Login", "result", "Pass",
		"Search", "p95_ms", "900", "Search", "result", "Fail",
		"Login", "p95_ms", "850", "Login", "result", "Fail")
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, sla, time.UTC)
	if len(block.Tables) != 1 || len(block.Tables[0].Rows) != 3 || block.Tables[0].Rows[2][0] != "Login (2)" || block.Tables[0].Rows[0][2] != "Pass" || block.Tables[0].Rows[2][2] != "Fail" {
		t.Fatalf("sla = %+v", block.Tables)
	}
}

// TestPPTXSecondResultSetInAnotherOrder: a key's second result set that
// starts with a measure the first lacks is a second occurrence as a whole.
func TestPPTXSecondResultSetInAnotherOrder(t *testing.T) {
	rows := pptxTestRows("sla",
		"Login", "p95_ms", "700", "Login", "result", "Pass",
		"Search", "p95_ms", "900", "Search", "result", "Fail",
		"Login", "notes", "second set", "Login", "p95_ms", "850", "Login", "result", "Fail")
	groups := pptxGroupRows(rows)
	if len(groups) != 1 || len(groups[0].Keys) != 3 {
		t.Fatalf("groups = %+v", groups)
	}
	first, second := groups[0].Items[groups[0].Keys[0]], groups[0].Items[groups[0].Keys[2]]
	if strings.Join(first.Metrics, ",") != "p95_ms,result" || strings.Join(second.Metrics, ",") != "notes,p95_ms,result" || second.Occurrence != 2 {
		t.Fatalf("first = %+v, second = %+v", first, second)
	}
	// Rows written a measure at a time across items still make one item
	// per key.
	interleaved := pptxTestRows("actions", "A", "count", "1", "B", "count", "2", "A", "p95_ms", "3", "B", "p95_ms", "4")
	if groups := pptxGroupRows(interleaved); len(groups[0].Keys) != 2 {
		t.Fatalf("interleaved = %+v", groups[0].Keys)
	}
}

// TestPPTXRowNouns: "Runtime" is not a time column, and a one-word acronym
// keeps its capitals.
func TestPPTXRowNouns(t *testing.T) {
	for header, want := range map[string]string{"Time": "time points", "Start time": "time points", "Runtime": "runtimes", "URL": "URLs", "Transaction": "transactions", "Item": "items", "Status": "rows"} {
		if _, many := pptxRowNoun(header); many != want {
			t.Errorf("pptxRowNoun(%q) = %q, want %q", header, many, want)
		}
	}
}

// TestPPTXDisplayNameCollisions: names that shorten to the same text are
// numbered, and each full name is in the notes under its own label.
func TestPPTXDisplayNameCollisions(t *testing.T) {
	hostA := "Inquire_POST_https_hostA_example_com_443_Services_one"
	hostB := "Inquire_POST_https_hostB_example_com_443_Services_one"
	rows := pptxTestRows("actions", hostA, "count", "1", hostB, "count", "2", "Login", "count", "3")
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, rows, time.UTC)
	if len(block.Tables) != 1 {
		t.Fatalf("tables = %+v", block.Tables)
	}
	names := []string{block.Tables[0].Rows[0][0], block.Tables[0].Rows[1][0], block.Tables[0].Rows[2][0]}
	if names[0] != "Inquire · POST … #1" || names[1] != "Inquire · POST … #2" || names[2] != "Login" {
		t.Fatalf("names = %q", names)
	}
	notes := strings.Join(block.Notes, "\n")
	if !strings.Contains(notes, "Inquire · POST … #1 = "+hostA) || !strings.Contains(notes, "Inquire · POST … #2 = "+hostB) || strings.Contains(notes, "Login =") {
		t.Fatalf("notes = %q", notes)
	}
	// Long names cut in the middle that collide are numbered too.
	long1 := strings.Repeat("a", 30) + "-first-" + strings.Repeat("z", 20)
	long2 := strings.Repeat("a", 30) + "-other-" + strings.Repeat("z", 20)
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("actions", long1, "count", "1", long2, "count", "2"), time.UTC)
	if rows := block.Tables[0].Rows; rows[0][0] == rows[1][0] || !strings.HasSuffix(rows[0][0], " #1") {
		t.Fatalf("cut names = %q", rows)
	}
	// A number never repeats a name another row already reads.
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("actions", hostA, "count", "1", hostB, "count", "2", "Inquire · POST … #1", "count", "3"), time.UTC)
	seen := map[string]bool{}
	for _, row := range block.Tables[0].Rows {
		if seen[row[0]] {
			t.Fatalf("names repeat: %q", block.Tables[0].Rows)
		}
		seen[row[0]] = true
	}
	// Time keys that read the same to the second are numbered, and the
	// notes state them in the report's zone to the fraction of a second.
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip(err)
	}
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("summary_timeline", "2026-11-28T21:03:19.25Z", "tps", "1", "2026-11-28T21:03:19.75Z", "tps", "2", "2026-11-28T21:03:24Z", "tps", "3"), chicago)
	notes = strings.Join(block.Notes, "\n")
	if !strings.Contains(notes, "Nov 28, 2026, 3:03:19 PM CST #1 = Nov 28, 2026, 3:03:19.25 PM CST") || strings.Contains(notes, "21:03:19") {
		t.Fatalf("time notes = %q", notes)
	}
}

// TestPPTXCompactOverflow: a block whose items would not all fit a compact
// card is not compact (its items would be cut off unseen).
func TestPPTXCompactOverflow(t *testing.T) {
	var points []pptxPoint
	for range pptxCompactLimit {
		points = append(points, pptxPoint{Text: strings.Repeat("word ", 31)})
	}
	if block := (pptxBlock{Title: "Busy", Server: true, Points: points}); pptxBlockIsCompact(block) {
		t.Fatalf("five 155-character points are compact (card needs %.0f pt)", pptxCompactCardHeight(pptxCompactCardFor(block), pptxCompactNarrowW))
	}
	if block := (pptxBlock{Title: "Short", Server: true, Points: []pptxPoint{{Text: "One short point."}}}); !pptxBlockIsCompact(block) {
		t.Fatal("one short point is not compact")
	}
	// Every compact block's items fit its card at the narrowest width.
	for count := 1; count <= pptxCompactLimit; count++ {
		block := pptxBlock{Title: "Any", Server: true, Points: points[:count]}
		if pptxBlockIsCompact(block) && pptxCompactCardHeight(pptxCompactCardFor(block), pptxCompactNarrowW) > pptxCompactMaxH {
			t.Fatalf("%d points: compact but too tall", count)
		}
	}
}

// TestPPTXLoneCompactBlockMerges: consecutive compact blocks share a group;
// a lone compact block between full sections stays where the definition
// puts it, so the deck's order is the definition's.
func TestPPTXLoneCompactBlockMerges(t *testing.T) {
	compact := func(title string) pptxBlock {
		return pptxBlock{Title: title, Server: true, Lines: []string{"Nothing recorded."}}
	}
	big := func(title string) pptxBlock {
		return pptxBlock{Title: title, Server: true, Tables: []pptxTable{{Columns: []string{"a"}, Rows: [][]string{{"1"}}}}}
	}
	describe := func(groups []pptxBlockGroup) string {
		var out []string
		for _, group := range groups {
			var titles []string
			for _, block := range group.Blocks {
				titles = append(titles, block.Title)
			}
			out = append(out, strings.Join(titles, "+"))
		}
		return strings.Join(out, " | ")
	}
	if got := describe(pptxGroupCompactBlocks([]pptxBlock{compact("Baseline"), big("Overview"), compact("Context"), compact("Sign-off"), big("Errors")})); got != "Baseline | Overview | Context+Sign-off | Errors" {
		t.Fatalf("groups = %s", got)
	}
	if got := describe(pptxGroupCompactBlocks([]pptxBlock{big("Overview"), compact("Baseline"), big("Errors")})); got != "Overview | Baseline | Errors" {
		t.Fatalf("groups = %s", got)
	}
}

// TestPPTXTransposesWideFewItemPivots: a pivot of a few items and many
// measures reads a row per measure.
func TestPPTXTransposesWideFewItemPivots(t *testing.T) {
	var rows []pptxCSVRow
	for _, key := range []string{"current", "baseline"} {
		for index, metric := range []string{"m1", "m2", "m3", "m4", "m5", "m6", "m7", "m8", "m9"} {
			rows = append(rows, pptxCSVRow{Group: "wide", Key: key, Metric: metric, Value: strconv.Itoa(index + len(key))})
		}
	}
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, rows, time.UTC)
	if len(block.Tables) != 1 {
		t.Fatalf("tables = %+v", block.Tables)
	}
	table := block.Tables[0]
	if strings.Join(table.Columns, "|") != "Measure|Current|Baseline" || len(table.Rows) != 9 || table.Rows[0][0] != "M1" || table.Rows[0][1] != "7" || table.Rows[8][2] != "16" {
		t.Fatalf("transposed = %q / %q", table.Columns, table.Rows)
	}
	// A narrow pivot keeps a row per item; key "" is the group's summary
	// row, and machine keys read as words.
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("trend", "", "count", "1", "current", "count", "2"), time.UTC)
	if table := block.Tables[0]; table.Rows[0][0] != "Summary" || table.Rows[1][0] != "Current" || table.Columns[0] != "Item" {
		t.Fatalf("narrow = %+v", table)
	}
	// A named group's keys are names, kept as written.
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("actions", "login", "count", "1", "search", "count", "2"), time.UTC)
	if table := block.Tables[0]; table.Rows[0][0] != "login" {
		t.Fatalf("named = %+v", table)
	}
}

// TestPPTXReleaseTrendRecords: the release trend's records (the release's
// own summary, the run, its baseline, the deltas) share no measures with
// one another except the run and its baseline: the summary is facts with
// no prefix, the run and baseline a Measure | Current | Baseline table,
// and the deltas its Change column. Without a baseline the run is facts
// too, never a sparse table.
func TestPPTXReleaseTrendRecords(t *testing.T) {
	summary := pptxTestRows("release_trend",
		"", "release_id", "rel-1",
		"", "release_name", "Spring",
		"", "metric_population", "transaction",
		"", "run_count", "4",
		"", "has_baseline", "true",
		"", "regressed", "false",
		"", "avg_response_trend_pct", "2.5",
		"", "error_pct_trend", "0")
	point := func(key, run string, errorPct, avg, peak, completeness string) []pptxCSVRow {
		return pptxTestRows("release_trend",
			key, "run_id", run,
			key, "run_name", "Run "+run,
			key, "error_pct", errorPct,
			key, "avg_response_ms", avg,
			key, "peak_tps", peak,
			key, "completeness_pct", completeness,
			key, "sla_breached", "false")
	}
	rows := append(append(append([]pptxCSVRow(nil), summary...), point("current", "r2", "0.5", "640", "41.9", "98")...), point("baseline", "r1", "0.25", "600", "40", "100")...)
	rows = append(rows, pptxTestRows("release_trend",
		"delta", "error_pct_delta", "0.25",
		"delta", "avg_response_ms_delta", "40",
		"delta", "avg_response_pct_delta", "6.67",
		"delta", "peak_tps_delta", "1.9",
		"delta", "completeness_delta", "-2")...)
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, rows, time.UTC)
	if len(block.Tables) != 1 {
		t.Fatalf("tables = %+v", block.Tables)
	}
	table := block.Tables[0]
	// The HTML's order and words: Prior run | This run | Change.
	if got := strings.Join(table.Columns, "|"); got != "Measure|Prior run|This run|Change" {
		t.Fatalf("columns = %s", got)
	}
	byMeasure := map[string][]string{}
	numericBy := map[string][]bool{}
	for index, row := range table.Rows {
		byMeasure[row[0]] = row
		numericBy[row[0]] = table.NumericCells[index]
	}
	for measure, want := range map[string]string{
		"Run ID":                "r1|r2|",
		"Error (%)":             "0.25|0.50|+0.25 pts",
		"Average response (ms)": "600|640|+40 (+6.7%)",
		"Peak TPS":              "40|41.9|+1.9",
		"Completeness (%)":      "100|98|-2 pts",
		"SLA breached":          "No|No|",
	} {
		row, ok := byMeasure[measure]
		if !ok || strings.Join(row[1:], "|") != want {
			t.Errorf("%s = %q, want %s (rows %q)", measure, row, want, table.Rows)
		}
	}
	// Each cell is aligned by its own value: the run ID left, the numbers
	// right, and the run columns' headers as their numbers.
	if numericBy["Run ID"][1] || numericBy["Run name"][2] || !numericBy["Error (%)"][1] || !numericBy["Error (%)"][2] || !table.Numeric[1] || !table.Numeric[2] {
		t.Fatalf("alignment = %v / %v", table.NumericCells, table.Numeric)
	}
	shapes := &pptxShapes{id: 1}
	shapes.table(&table, 0, 0, 600, 400)
	body := shapes.body.String()
	aligned := func(text string) bool {
		at := strings.Index(body, ">"+text+"<")
		return at > 0 && strings.Contains(body[strings.LastIndex(body[:at], "<a:p>"):at], `algn="r"`)
	}
	if aligned("r1") || !aligned("0.25") || !aligned("+0.25 pts") {
		t.Fatal("cells are not aligned by their own values")
	}
	var points []string
	for _, point := range block.Points {
		points = append(points, pptxPointText(point))
	}
	joined := strings.Join(points, "|")
	// The release is named once (its name, not its ID beside it), and the
	// trajectory facts say they span the release, not the prior run.
	for _, want := range []string{"Release name — Spring", "Run count — 4", "Regressed — No", "Metric population — Named transaction attempts", "Error rate trend across the release (pts) — 0", "Average response trend across the release (%) — 2.5"} {
		if !strings.Contains(joined, want) {
			t.Errorf("points lack %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "Release ID") || strings.Contains(joined, "Run ·") || strings.Contains(joined, "Delta") || strings.Contains(joined, "Summary ·") {
		t.Errorf("points = %s", joined)
	}
	// No baseline: the slide says what the HTML and PDF say (the release,
	// the population in the PDF's words, the run count and the note); a
	// trend or regression flag against no prior run is dropped, and the
	// run's own measures are the speaker notes, never cards or points.
	noBaseline := pptxTestRows("release_trend",
		"", "release_id", "rel-1",
		"", "release_name", "Spring",
		"", "metric_population", "transaction",
		"", "run_count", "1",
		"", "has_baseline", "false",
		"", "regressed", "false",
		"", "avg_response_trend_pct", "0",
		"", "error_pct_trend", "0")
	rows = append(noBaseline, point("current", "r2", "0.5", "640", "41.9", "98")...)
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, rows, time.UTC)
	if len(block.Tables) != 0 || len(block.Facts) != 0 || block.FactsCaption != "" {
		t.Fatalf("a run alone: tables %+v, cards %+v, caption %q", block.Tables, block.Facts, block.FactsCaption)
	}
	points = nil
	for _, point := range block.Points {
		points = append(points, pptxPointText(point))
	}
	joined = strings.Join(points, "|")
	if joined != "Release name — Spring|Metric population — Named transaction attempts|Run count — 1" {
		t.Errorf("points = %s", joined)
	}
	if len(block.Lines) != 1 || block.Lines[0] != pptxReleaseTrendNoBaselineNote {
		t.Errorf("lines = %q", block.Lines)
	}
	notes := strings.Join(block.Notes, "|")
	for _, want := range []string{"This run · Error (%) — 0.5", "This run · Peak TPS — 41.9", "This run · Completeness (%) — 98", "This run · SLA breached — No"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q: %s", want, notes)
		}
	}
	// The card holds the note first, then the points, on one slide.
	slides := pptxSlidesForBlock(block)
	if len(slides) != 1 || slides[0].Lines[0] != pptxReleaseTrendNoBaselineNote || len(slides[0].Lines) != 4 {
		t.Fatalf("no-baseline slides = %+v", slides)
	}
	if label := pptxMeasureLabel("error_pct_trend"); label != "Error rate trend across the release (pts)" {
		t.Errorf("error_pct_trend label = %q", label)
	}
	// A legacy population reads as the PDF's.
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("release_trend", "", "metric_population", "unknown", "", "release_name", "Spring"), time.UTC)
	if got := pptxPointText(block.Points[0]); got != "Metric population — Unknown (legacy archive records)" {
		t.Errorf("legacy population = %q", got)
	}
	// A small record set is a compact card.
	small := pptxBlock{Title: "Release Trend", Server: true}
	pptxShapeServerRows(&small, pptxTestRows("release_trend", "", "release_name", "Spring", "current", "peak_tps", "83.84", "current", "avg_response_ms", "602.2"), time.UTC)
	if len(small.Facts) != 0 || !pptxBlockIsCompact(small) {
		t.Fatalf("small release trend = %+v", small)
	}
}

// TestPPTXRecordCardsCaptionPopulation: a card group's own population is
// the cards' caption, and a key-named record's headline measures are not
// cards.
func TestPPTXRecordCardsCaptionPopulation(t *testing.T) {
	rows := pptxTestRows("sla_rollup",
		"", "population", "transaction",
		"", "status", "Fail",
		"", "p95_ms", "900",
		"Login", "count", "5",
		"Login", "note_text", "x")
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, rows, time.UTC)
	var cards []string
	for _, fact := range block.Facts {
		cards = append(cards, fact.Label+"="+fact.Value)
	}
	if got := strings.Join(cards, "|"); got != "Status=Fail|P95 (ms)=900" || block.FactsCaption != "Population: Named transactions" {
		t.Fatalf("cards = %s, caption %q", got, block.FactsCaption)
	}
	for _, point := range block.Points {
		if strings.HasPrefix(point.Label, "Population") {
			t.Fatalf("the captioned population is a point: %+v", block.Points)
		}
	}
}

// TestPPTXDeltaChangeDetails: a bare delta maps only through a known unit
// and never through a count stem; a "_pct" change is in points; a tiny
// change has no sign artefact; a sparse pivot keeps its delta record's
// values as facts.
func TestPPTXDeltaChangeDetails(t *testing.T) {
	pivot := &pptxRowGroup{Name: "t", Keys: []string{"a", "b"}, Items: map[string]*pptxRowItem{
		"a": {Key: "a", Metrics: []string{"error_pct", "completeness_pct", "rate_extra"}, Values: map[string]string{"error_pct": "1", "completeness_pct": "90", "rate_extra": "1"}},
		"b": {Key: "b", Metrics: []string{"error_pct", "completeness_pct", "rate_extra"}, Values: map[string]string{"error_pct": "2", "completeness_pct": "95", "rate_extra": "2"}},
	}}
	delta := &pptxRowItem{Key: "delta", Metrics: []string{"error_delta", "completeness_delta", "rate_delta", "error_pct_delta"}, Values: map[string]string{"error_delta": "3", "completeness_delta": "-0.001", "rate_delta": "0.004", "error_pct_delta": "0.003"}}
	changes, placed := pptxDeltaChanges(pivot, delta, time.UTC)
	if changes["error_pct"] != "0 pts" || changes["completeness_pct"] != "0 pts" || placed["error_delta"] || placed["rate_delta"] || changes["rate_extra"] != "" {
		t.Errorf("changes = %q, placed = %v", changes, placed)
	}
	for raw, want := range map[string]string{"0.006": "+0.01", "-0.004": "0", "0.001": "0", "-0.25": "-0.25", "40": "+40", "6.67": "+6.7", "0": "0", "-12345": "-12,345"} {
		if got := pptxSignedChange(raw, time.UTC); got != want {
			t.Errorf("pptxSignedChange(%q) = %q, want %q", raw, got, want)
		}
	}
	// Three sparse items and a delta record: the items are facts, and the
	// delta's values with them.
	rows := pptxTestRows("trend",
		"a", "count", "1", "a", "x1", "1", "a", "x2", "2", "a", "x3", "3",
		"b", "count", "2", "b", "y1", "1", "b", "y2", "2", "b", "y3", "3",
		"c", "count", "3", "c", "z1", "1", "c", "z2", "2", "c", "z3", "3",
		"delta", "count_delta", "1")
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, rows, time.UTC)
	var points []string
	for _, point := range block.Points {
		points = append(points, pptxPointText(point))
	}
	if joined := strings.Join(points, "|"); len(block.Tables) != 0 || !strings.Contains(joined, "Delta · Count delta — 1") || len(block.Facts) != 0 {
		t.Fatalf("sparse with a delta: tables %d, cards %+v, points %s", len(block.Tables), block.Facts, joined)
	}
}

// TestPPTXRecordNamesAndBooleanTones: records whose names shorten alike are
// numbered with their full names in the notes; a named group's machine keys
// read as words; a repeat's note says which occurrence it is; boolean
// statuses take their measure's polarity.
func TestPPTXRecordNamesAndBooleanTones(t *testing.T) {
	hostA := "Inquire_POST_https_hostA_example_com_443_Services_one"
	hostB := "Inquire_POST_https_hostB_example_com_443_Services_one"
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("actions", hostA, "a1", "1", hostB, "b1", "1"), time.UTC)
	var points []string
	for _, point := range block.Points {
		points = append(points, pptxPointText(point))
	}
	joined := strings.Join(points, "|")
	notes := strings.Join(block.Notes, "\n")
	if !strings.Contains(joined, "Inquire · POST … #1 · A1 — 1") || !strings.Contains(joined, "Inquire · POST … #2 · B1 — 1") || !strings.Contains(notes, "Inquire · POST … #2 = "+hostB) {
		t.Fatalf("records: points %s, notes %q", joined, notes)
	}
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("network_phases",
		"overall", "count", "10", "overall", "avg_dns_ms", "1",
		"login", "count", "5", "login", "avg_dns_ms", "2",
		"http_version_mix", "actions", "3",
		"host_network:controller", "open_files", "100"), time.UTC)
	points = nil
	for _, point := range block.Points {
		points = append(points, pptxPointText(point))
	}
	joined = strings.Join(points, "|")
	if len(block.Tables) != 1 || block.Tables[0].Rows[0][0] != "Overall" || block.Tables[0].Rows[1][0] != "login" || !strings.Contains(joined, "HTTP version mix · Actions — 3") || !strings.Contains(joined, "Host network · controller · Open files — 100") {
		t.Fatalf("network phases: tables %+v, points %s", block.Tables, joined)
	}
	// "A" twice beside a literal "A (2)": the notes tell them apart.
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("sla", "A", "p95_ms", "1", "A (2)", "p95_ms", "2", "A", "p95_ms", "3"), time.UTC)
	notes = strings.Join(block.Notes, "\n")
	if !strings.Contains(notes, "A (2) #1 = A (2)") || !strings.Contains(notes, "A (2) #2 = A (occurrence 2)") {
		t.Fatalf("occurrence notes = %q", notes)
	}
	for _, check := range []struct{ metric, value, want string }{
		{"regressed", "true", "bad"}, {"regressed", "false", ""}, {"sla_breached", "true", "bad"}, {"sla_breached", "false", ""},
		{"compliant", "true", "good"}, {"compliant", "false", "bad"}, {"status", "Fail", "bad"},
	} {
		if got := pptxStatusTone(check.metric, check.value); got != check.want {
			t.Errorf("pptxStatusTone(%s, %s) = %q, want %q", check.metric, check.value, got, check.want)
		}
	}
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("release_trend", "", "regressed", "true", "", "release_name", "Spring"), time.UTC)
	for _, point := range block.Points {
		if point.Label == "Regressed" && point.Tone != "bad" {
			t.Fatalf("regressed point = %+v", point)
		}
	}
}

// TestPPTXSparsePivotsAreFacts: items that share a measure but leave most
// cells blank are facts named by their items, not a table of blanks.
func TestPPTXSparsePivotsAreFacts(t *testing.T) {
	rows := pptxTestRows("failover",
		"a", "count", "1", "a", "x1", "1", "a", "x2", "2", "a", "x3", "3",
		"b", "count", "2", "b", "y1", "1", "b", "y2", "2", "b", "y3", "3",
		"c", "count", "3", "c", "z1", "1", "c", "z2", "2", "c", "z3", "3")
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, rows, time.UTC)
	if len(block.Tables) != 0 {
		t.Fatalf("a sparse pivot is a table: %+v", block.Tables)
	}
	var points []string
	for _, point := range block.Points {
		points = append(points, pptxPointText(point))
	}
	if joined := strings.Join(points, "|"); !strings.Contains(joined, "A · X1 — 1") || !strings.Contains(joined, "B · Y3 — 3") {
		t.Fatalf("points = %s", joined)
	}
}

// TestPPTXStatusTones: status words colour only status cells; read
// failures and unknowns have no tone.
func TestPPTXStatusTones(t *testing.T) {
	for value, want := range map[string]string{
		"Pass": "good", "Pass — near limit (94%)": "good", "Passed with warnings": "warn", "Pass rate below target": "",
		"Fail": "bad", "Failed: 2 of 3": "bad", "Failed to read": "", "Unknown": "", "Fail (unknown)": "",
		"Fail — 3 unknown transactions": "bad", "Not read: 2 files": "", "Not ready": "",
	} {
		if got := pptxValueTone(value); got != want {
			t.Errorf("pptxValueTone(%q) = %q, want %q", value, got, want)
		}
	}
	// A pivot's item column named "Error" or "OK" is not coloured.
	rows := pptxTestRows("errors", "Error", "count", "3", "OK", "count", "1")
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, rows, time.UTC)
	body := pptxSlideXML(pptxSlidesForBlock(block)[0], "", 2)
	if strings.Contains(body, `val="BE185D"`) || strings.Contains(body, `val="4D7C0F"`) {
		t.Fatal("an item name is toned")
	}
}

// TestPPTXFindingBodiesAreFormatted: a finding's fields read as table
// cells do (numbers grouped, times in the report's zone, machine fields
// left out); a titleless keyed item's facts keep its name.
func TestPPTXFindingBodiesAreFormatted(t *testing.T) {
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip(err)
	}
	rows := pptxTestRows("rca",
		"h1", "title", "Slow",
		"h1", "severity", "major",
		"h1", "schema_version", "v9",
		"h1", "count", "123456",
		"h1", "first_seen", "2026-11-28T21:03:19Z",
		"h2", "confidence", "medium")
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, rows, chicago)
	if len(block.Findings) != 1 || block.Findings[0].Body != "Count: 123,456\nFirst seen: Nov 28, 2026, 3:03:19 PM CST" {
		t.Fatalf("findings = %+v", block.Findings)
	}
	if len(block.Points) != 1 || block.Points[0].Label != "h2 · Confidence" {
		t.Fatalf("points = %+v", block.Points)
	}
}

// TestPPTXTextFixes: a label's first letter is upper-cased by rune, and an
// emoji sequence keeps its zero-width joiner.
func TestPPTXTextFixes(t *testing.T) {
	if got := pptxMeasureLabel("élan_ms"); got != "Élan (ms)" {
		t.Fatalf("label = %q", got)
	}
	if got := sanitizeDOCXText("👩‍💻"); got != "👩‍💻" {
		t.Fatalf("an emoji sequence lost its joiner: %q", got)
	}
}

// TestPPTXRound6Details: a cut transposed table keeps each row's own
// alignment; a KPI percentile source is no point; with no caption the KPI
// population reads as the set's label; a lone named item and a long
// single-measure item keep their names; a non-numeric change has no unit;
// a relative change maps onto a bare or unit-named measure.
func TestPPTXRound6Details(t *testing.T) {
	// L1: rows past the first slide align by their own cells.
	table := pptxTable{Columns: []string{"Measure", "A"}, Numeric: []bool{false, true}}
	for index := range 15 {
		table.Rows = append(table.Rows, []string{"m" + strconv.Itoa(index), strconv.Itoa(index)})
		table.NumericCells = append(table.NumericCells, []bool{false, index%2 == 0})
	}
	slides := pptxSlidesForBlock(pptxBlock{Title: "T", Server: true, Tables: []pptxTable{table}})
	if len(slides) != 2 || len(slides[1].Table.NumericCells) != len(slides[1].Table.Rows) {
		t.Fatalf("cut table slides = %+v", slides)
	}
	first := len(slides[0].Table.Rows)
	for index := range slides[1].Table.Rows {
		if slides[1].Table.NumericCells[index][1] != ((first+index)%2 == 0) {
			t.Fatalf("row %d alignment = %v", first+index, slides[1].Table.NumericCells[index])
		}
	}
	points := func(block pptxBlock) string {
		var out []string
		for _, point := range block.Points {
			out = append(out, pptxPointText(point))
		}
		return strings.Join(out, "|")
	}
	// L3 and L4: no card fits (no tile measure), so no caption; the
	// population point reads as the set's label, and the label point and
	// the percentile sources are not points.
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("kpis",
		"script", "label", "Transactions",
		"script", "population", "transaction",
		"script", "count", "10",
		"script", "p99", "12",
		"script", "p99_percentile_source", "approximate"), time.UTC)
	joined := points(block)
	if block.FactsCaption != "" || !strings.Contains(joined, "Population — Transactions") || strings.Contains(joined, "Label") || strings.Contains(joined, "source") {
		t.Fatalf("uncaptioned KPI points = %s (caption %q)", joined, block.FactsCaption)
	}
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("kpis", "script", "population", "script", "script", "count", "10"), time.UTC)
	if joined := points(block); !strings.Contains(joined, "Population — Transactions") {
		t.Fatalf("unlabelled KPI population = %s", joined)
	}
	// L5: one metric population says which it is; long single-measure
	// items say whose sentence each is.
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("metric_populations", "transaction", "count", "31972"), time.UTC)
	if len(block.Facts) != 1 || block.Facts[0].Label != "Count" || block.Facts[0].Value != "31,972" || block.FactsCaption != "Named transactions" {
		t.Fatalf("lone population = %+v (caption %q, points %s)", block.Facts, block.FactsCaption, points(block))
	}
	long := strings.Repeat("a long finding sentence ", 3)
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("checks", "first", "detail", long+"1", "second", "detail", long+"2"), time.UTC)
	if joined := points(block); !strings.Contains(joined, "First — "+long+"1") || !strings.Contains(joined, "Second — "+long+"2") {
		t.Fatalf("long single measure = %s", joined)
	}
	// L6: a non-numeric change keeps no unit; relative changes map onto a
	// bare measure and onto a unit-named one.
	pivot := &pptxRowGroup{Name: "t", Keys: []string{"a", "b"}, Items: map[string]*pptxRowItem{
		"a": {Key: "a", Metrics: []string{"error_pct", "p95", "p99_ms"}, Values: map[string]string{"error_pct": "1", "p95": "10", "p99_ms": "20"}},
		"b": {Key: "b", Metrics: []string{"error_pct", "p95", "p99_ms"}, Values: map[string]string{"error_pct": "2", "p95": "11", "p99_ms": "22"}},
	}}
	delta := &pptxRowItem{Key: "delta", Metrics: []string{"error_pct_delta", "p95_pct_delta", "p99_ms_pct_delta"}, Values: map[string]string{"error_pct_delta": "unknown", "p95_pct_delta": "10", "p99_ms_pct_delta": "10"}}
	changes, _ := pptxDeltaChanges(pivot, delta, time.UTC)
	if changes["error_pct"] != "Unknown" || changes["p95"] != "+10%" || changes["p99_ms"] != "+10%" {
		t.Fatalf("changes = %q", changes)
	}
}

// TestPPTXRound7Details: the release trend always states its population
// and names the release once; relative changes of a plain count map; a
// lone named item can be stat cards (a key-named record cannot); a long
// single-measure point names its group.
func TestPPTXRound7Details(t *testing.T) {
	points := func(block pptxBlock) string {
		var out []string
		for _, point := range block.Points {
			out = append(out, pptxPointText(point))
		}
		return strings.Join(out, "|")
	}
	// L5: no metric_population row (the CSV omits a legacy point's) reads
	// as the HTML and PDF, after the release's name, with or without a
	// prior run.
	for _, baseline := range []string{"true", "false"} {
		block := pptxBlock{Server: true}
		pptxShapeServerRows(&block, pptxTestRows("release_trend",
			"", "release_id", "rel-1",
			"", "release_name", "Spring",
			"", "run_count", "2",
			"", "has_baseline", baseline), time.UTC)
		joined := points(block)
		if !strings.HasPrefix(joined, "Release name — Spring|Metric population — Unknown (legacy archive records)|Run count — 2") || strings.Contains(joined, "Release ID") {
			t.Errorf("has_baseline %s: points = %s", baseline, joined)
		}
	}
	// L6: an unnamed release keeps its ID.
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("release_trend", "", "release_id", "rel-1", "", "metric_population", "transaction", "", "has_baseline", "true"), time.UTC)
	if joined := points(block); !strings.Contains(joined, "Release ID — rel-1") {
		t.Errorf("unnamed release = %s", joined)
	}
	// L8: a relative change of a plain count maps; of an error count it
	// does not (it reads as the change of the error rate).
	pivot := &pptxRowGroup{Name: "t", Keys: []string{"a", "b"}, Items: map[string]*pptxRowItem{
		"a": {Key: "a", Metrics: []string{"requests", "errors"}, Values: map[string]string{"requests": "100", "errors": "1"}},
		"b": {Key: "b", Metrics: []string{"requests", "errors"}, Values: map[string]string{"requests": "110", "errors": "2"}},
	}}
	delta := &pptxRowItem{Key: "delta", Metrics: []string{"requests_pct_delta", "errors_pct_delta"}, Values: map[string]string{"requests_pct_delta": "10", "errors_pct_delta": "100"}}
	changes, placed := pptxDeltaChanges(pivot, delta, time.UTC)
	if changes["requests"] != "+10%" || changes["errors"] != "" || !placed["requests_pct_delta"] || placed["errors_pct_delta"] {
		t.Fatalf("count changes = %q placed %v", changes, placed)
	}
	// L9: one transaction's SLA is stat cards captioned with its name, as
	// the HTML's one-row table; its other facts stay KEY POINTS.
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("sla", "Checkout", "status", "Pass", "Checkout", "p95_ms", "420", "Checkout", "threshold_ms", "500"), time.UTC)
	if len(block.Facts) != 2 || block.FactsCaption != "Checkout" || points(block) != "Threshold (ms) — 500" {
		t.Fatalf("lone SLA = %+v (caption %q, points %s)", block.Facts, block.FactsCaption, points(block))
	}
	// With no headline measure its facts are KEY POINTS named by it.
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("sla", "Checkout", "threshold_ms", "500"), time.UTC)
	if len(block.Facts) != 0 || points(block) != "Checkout · Threshold (ms) — 500" {
		t.Fatalf("lone SLA without cards = %+v (points %s)", block.Facts, points(block))
	}
	// A key-named record ("current") alone is still never stat cards.
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("release_trend", "current", "error_pct", "0.5", "current", "peak_tps", "41.9"), time.UTC)
	if len(block.Facts) != 0 || block.FactsCaption != "" || !strings.Contains(points(block), "This run · Error (%) — 0.5") {
		t.Fatalf("lone current = %+v (caption %q, points %s)", block.Facts, block.FactsCaption, points(block))
	}
	// L10: a long single-measure point names its group beside another.
	long := strings.Repeat("a long finding sentence ", 3)
	block = pptxBlock{Server: true}
	rows := append(pptxTestRows("checks", "first", "detail", long+"1", "second", "detail", long+"2"), pptxTestRows("overview", "", "status", "Pass")...)
	pptxShapeServerRows(&block, rows, time.UTC)
	if joined := points(block); !strings.Contains(joined, "Checks · First — "+long+"1") || !strings.Contains(joined, "Checks · Second — "+long+"2") {
		t.Fatalf("grouped long single measure = %s", joined)
	}
}
