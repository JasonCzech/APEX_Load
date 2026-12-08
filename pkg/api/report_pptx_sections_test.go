package api

import (
	"bytes"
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
