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
	var points []string
	for _, point := range block.Points {
		points = append(points, pptxPointText(point))
	}
	joined := strings.Join(points, "|")
	for _, want := range []string{"Population — Archive records", "Average response (ms) — 567.6", "Percentile quality — Exact (every row)", "SLA (ms) — 800 (every row)"} {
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
		"script", "errorRate", "0",
		"script", "throughputPeak", "41.92056053778091",
		"script", "vusersPeak", "20")...)
	block := pptxBlock{Title: "Executive Overview", Server: true}
	pptxShapeServerRows(&block, rows, time.UTC)
	var cards []string
	for _, fact := range block.Facts {
		cards = append(cards, fact.Label+"="+fact.Value)
	}
	if got := strings.Join(cards, "|"); got != "Transactions=31,963|Error rate (%)=0|P95 (ms)=1,007.3|Peak throughput (/s)=41.9|Peak VUsers=20" {
		t.Fatalf("cards = %s", got)
	}
	var points []string
	for _, point := range block.Points {
		points = append(points, pptxPointText(point))
	}
	joined := strings.Join(points, "|")
	for _, want := range []string{"Archive records · Transactions — 95,907", "Archive records · Peak TPS — 80.1", "Archive records · Errors — 0", "Headline metrics · Errors — 0", "Headline metrics · P99 — 1,443.8", "Headline metrics · Population — Transaction"} {
		if !strings.Contains(joined, want) {
			t.Errorf("points lack %q: %s", want, joined)
		}
	}
	for _, unwanted := range []string{"Archive records · Population", "Headline metrics · Label", "Schema"} {
		if strings.Contains(joined, unwanted) {
			t.Errorf("points hold %q: %s", unwanted, joined)
		}
	}
	// The report's own population's other figures come first.
	if !strings.HasPrefix(block.Points[0].Label, "Headline metrics · ") {
		t.Errorf("first point = %+v", block.Points[0])
	}
	if len(block.Tables) != 1 || block.Tables[0].Columns[0] != "Population" {
		t.Fatalf("tables = %+v", block.Tables)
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

// TestPPTXLoneCompactBlockMerges: a lone compact block joins the next run
// of compact blocks; one with no later run stays in place.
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
	if got := describe(pptxGroupCompactBlocks([]pptxBlock{compact("Baseline"), big("Overview"), compact("Context"), compact("Sign-off"), big("Errors")})); got != "Overview | Baseline+Context+Sign-off | Errors" {
		t.Fatalf("groups = %s", got)
	}
	if got := describe(pptxGroupCompactBlocks([]pptxBlock{big("Overview"), compact("Baseline"), big("Errors")})); got != "Overview | Baseline | Errors" {
		t.Fatalf("groups = %s", got)
	}
}

// TestPPTXTransposesWideFewItemPivots: a pivot of a few items and many
// measures reads a row per measure; key "" is the run's own row.
func TestPPTXTransposesWideFewItemPivots(t *testing.T) {
	var rows []pptxCSVRow
	for index, metric := range []string{"release_id", "release_name", "metric_population", "run_count", "has_baseline", "regressed", "avg_response_trend_pct", "error_pct_trend"} {
		rows = append(rows, pptxCSVRow{Group: "release_trend", Key: "", Metric: metric, Value: strconv.Itoa(index)})
	}
	for index, metric := range []string{"run_id", "run_name", "error_pct", "avg_response_ms"} {
		rows = append(rows, pptxCSVRow{Group: "release_trend", Key: "current", Metric: metric, Value: strconv.Itoa(10 + index)})
	}
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, rows, time.UTC)
	if len(block.Tables) != 1 {
		t.Fatalf("tables = %+v", block.Tables)
	}
	table := block.Tables[0]
	if strings.Join(table.Columns, "|") != "Measure|Run|current" || len(table.Rows) != 12 || table.Rows[0][0] != "Release ID" || table.Rows[0][1] != "0" || table.Rows[11][2] != "13" {
		t.Fatalf("transposed = %q / %q", table.Columns, table.Rows)
	}
	// A narrow pivot keeps a row per item, key "" as "Run".
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, pptxTestRows("trend", "", "count", "1", "current", "count", "2"), time.UTC)
	if table := block.Tables[0]; table.Rows[0][0] != "Run" || table.Columns[0] != "Item" {
		t.Fatalf("narrow = %+v", table)
	}
}

// TestPPTXStatusTones: status words colour only status cells; read
// failures and unknowns have no tone.
func TestPPTXStatusTones(t *testing.T) {
	for value, want := range map[string]string{
		"Pass": "good", "Pass — near limit (94%)": "good", "Passed with warnings": "warn", "Pass rate below target": "",
		"Fail": "bad", "Failed: 2 of 3": "bad", "Failed to read": "", "Unknown": "", "Fail (unknown)": "",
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
