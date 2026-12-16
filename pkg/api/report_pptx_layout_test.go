package api

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
)

// pptxStressSlides is a deck of the layout's hard cases: a long report and
// run name, a block with only a figure, a figure with 24 tone facts and
// many notes as KEY POINTS, 24 stat cards, a 12 × 12 table of long cells,
// a long title, folded caveats, a notes slide, a long not-captured list,
// and the closing index.
func pptxStressSlides(t *testing.T) []pptxSlide {
	t.Helper()
	charts, err := rasterizeReportCharts([]reportDocumentChartSpec{{ID: "c", Title: "Latency histogram (samples per log-spaced bin)", Unit: "samples", StartLabel: "1 ms", EndLabel: "10 s", Height: reportChartHeight, Series: []reportChartSeries{{Label: "Samples", Color: reportChartAccent, Values: []float64{1, 40, 900, 12000, 3000, 200, 8}}}}})
	if err != nil {
		t.Fatal(err)
	}
	figure := charts[0]
	tones := []string{"good", "warn", "bad", "neutral"}
	var facts []SnapshotFact
	for index := range pptxMaxFacts {
		facts = append(facts, SnapshotFact{Label: "Fact label number " + strconv.Itoa(index+1) + " with a longer description", Value: strconv.Itoa(100+index*37) + " ms", Tone: tones[index%len(tones)]})
	}
	var points []pptxPoint
	for _, fact := range facts {
		points = append(points, pptxPoint{Label: fact.Label, Text: fact.Value, Tone: fact.Tone})
	}
	for index := range 6 {
		points = append(points, pptxPoint{Text: "Snapshot note " + strconv.Itoa(index+1) + ": " + strings.Repeat("the view was filtered to the steady-state window ", 3)})
	}
	var columns []string
	numeric := make([]bool, pptxMaxTableColumns)
	var rows [][]string
	for column := range pptxMaxTableColumns {
		columns = append(columns, "Column heading "+strconv.Itoa(column+1))
		numeric[column] = column > 0
	}
	for row := range 30 {
		var cells []string
		for column := range pptxMaxTableColumns {
			if column == 0 {
				cells = append(cells, "/api/v1/orders/"+strconv.Itoa(row)+"/items?expand=customer,lines,shipping-address")
				continue
			}
			cells = append(cells, strconv.Itoa(row*1000+column*7)+".25")
		}
		cells[len(cells)-1] = []string{"PASS", "FAIL", "Warning"}[row%3]
		rows = append(rows, cells)
	}
	longRun := "Checkout and payment soak test across three regions with the new connection pool and retry policy enabled"
	blocks := []pptxBlock{
		{Title: "Only a figure", Eyebrow: "DASHBOARD VIEW", Scope: "Dashboard view captured by Ada Analyst at Dec 6, 2026, 6:00:00 AM America/Chicago.", Figures: []reportDocumentChart{figure}},
		{Title: "Response time with every fact beside it", Eyebrow: "DASHBOARD VIEW", Subtitle: "Steady state · all transactions · P95", Scope: "Dashboard view captured by Ada Analyst at Dec 6, 2026, 6:00:00 AM America/Chicago; steady state.", Notes: []string{"Speaker note."}, Figures: []reportDocumentChart{figure}, Points: points},
		{Title: "KPI scorecard", Eyebrow: "DASHBOARD VIEW", Scope: "Dashboard view captured by Ada Analyst.", Facts: facts},
		{Title: "KPI scorecard with notes", Eyebrow: "DASHBOARD VIEW", Scope: "Dashboard view captured by Ada Analyst.", Facts: facts[:5], Points: points[24:27]},
		{Title: "A very long block title that keeps going well past what fits on one line of the slide header at full size", Eyebrow: "RUN ARCHIVE", Subtitle: "Window: the whole run, " + strings.Repeat("from ramp-up to ramp-down ", 8), Scope: "Rendered by the server from the run archive. " + strings.Repeat("Window detail. ", 30), Tables: []pptxTable{{Caption: "Transactions by endpoint", Columns: columns, Numeric: numeric, Rows: rows}}},
		{Title: "Phases timeline", Eyebrow: "RUN ARCHIVE", Subtitle: "Whole run", Scope: "Rendered by the server from the run archive.", Figures: []reportDocumentChart{figure}, Tables: []pptxTable{{Columns: []string{"Phase", "Average (ms)", "P95 (ms)"}, Numeric: []bool{false, true, true}, Rows: [][]string{{"DNS", "1.2", "3.4"}, {"Connect", "10.5", "22.0"}, {"TLS", "14.0", "30.1"}}}}, Lines: []string{"The block's transaction selection is not applied here: the archived intervals keep the phases of every request together."}},
		{Title: "Load impact", Eyebrow: "RUN ARCHIVE", Scope: "Rendered by the server from the run archive.", Figures: []reportDocumentChart{figure}, Lines: []string{strings.Repeat("A long caveat about the sample that was read. ", 8), "Another caveat."}},
		{Title: "Empty block", Eyebrow: "RUN ARCHIVE"},
	}
	cover := pptxSlide{Kind: pptxKindCover, Eyebrow: "APEX LOAD · RUN REPORT", Title: "Quarterly performance review for the checkout platform — engineering report", Subtitle: longRun + " · 7f9c2d1e-4b6a", Tagline: "Verdict: Fail — " + strings.Repeat("P95 latency breached its target on four transactions; ", 4), Lead: []string{"Prepared by: Ada Analyst", "Generated Dec 6, 2026, 6:00:00 AM CST", "Times are in America/Chicago (CST); generated Dec 6, 2026, 12:00:00 PM UTC."}}
	slides := []pptxSlide{cover}
	var index []pptxIndexEntry
	for _, block := range blocks {
		index = append(index, pptxIndexEntry{Number: len(slides) + 1, Title: block.Title})
		slides[0].Agenda = append(slides[0].Agenda, block.Title)
		slides = append(slides, pptxSlidesForBlock(block)...)
	}
	labels := make([]string, 17)
	for position := range labels {
		labels[position] = "Not captured block " + strconv.Itoa(position+1)
	}
	index = append(index, pptxIndexEntry{Number: len(slides) + 1, Title: "Appendix: not captured for this run"})
	slides = append(slides, pptxNotCapturedSlides(labels)...)
	slides = append(slides, pptxSlide{Kind: pptxKindClosing, Title: "End of report", Subtitle: cover.Title + " · " + longRun, Index: index})
	for position := range slides {
		slides[position].Footer = pptxTruncate(cover.Title, 60) + " | " + pptxTruncate(longRun, 60) + " | Generated Dec 6, 2026, 6:00:00 AM CST | APEX Load"
	}
	return slides
}

// pptxWriteSample writes a deck to APEXLOAD_PPTX_SAMPLE_DIR when it is set
// (to render it).
func pptxWriteSample(t *testing.T, name string, deck []byte) {
	if dir := os.Getenv("APEXLOAD_PPTX_SAMPLE_DIR"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, name), deck, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// pptxRunSizes are the font sizes (hundredths of a point) and texts of a
// slide part's runs.
var pptxRunPattern = regexp.MustCompile(`<a:rPr lang="en-US" sz="(\d+)"[^>]*>.*?<a:t>([^<]*)</a:t>`)

// TestPPTXStressDeckFits: the hard cases lay out within their boxes — long
// titles shrink and are cut, table cells are cut to their room, KEY POINTS
// past the card are counted, and the deck is a well-formed package.
func TestPPTXStressDeckFits(t *testing.T) {
	slides := pptxStressSlides(t)
	var deck bytes.Buffer
	if err := writePPTXPackage(&deck, "Stress", slides); err != nil {
		t.Fatal(err)
	}
	pptxWriteSample(t, "stress.pptx", deck.Bytes())
	parts := pptxParts(t, deck.Bytes())
	if pptxSlideCount(parts) != len(slides) {
		t.Fatalf("%d slide parts for %d slides", pptxSlideCount(parts), len(slides))
	}
	byTitle := map[string]pptxSlide{}
	for _, slide := range slides {
		if _, ok := byTitle[slide.Title]; !ok {
			byTitle[slide.Title] = slide
		}
	}
	// Only a figure: no card, the figure spans the content width.
	if slide := byTitle["Only a figure"]; slide.Figure == nil || len(slide.Points) != 0 {
		t.Fatalf("figure-only slide = %+v", slide)
	}
	// 24 facts and 6 notes do not fit the card: the rest are counted.
	full := byTitle["Response time with every fact beside it"]
	if len(full.Points) == 0 || full.PointsMore == 0 || len(full.Points)+full.PointsMore != 30 {
		t.Fatalf("KEY POINTS %d shown, %d more", len(full.Points), full.PointsMore)
	}
	// The folded caveat sits in the card; the long one has its own slide.
	if phases := byTitle["Phases timeline"]; len(phases.Points) != 1 || !strings.Contains(phases.Points[0].Text, "selection is not applied") {
		t.Fatalf("phases KEY POINTS = %+v", phases.Points)
	}
	if notes := byTitle["Load impact (continued)"]; notes.LinesHeading != "NOTES" || len(notes.Lines) != 2 {
		t.Fatalf("load impact notes slide = %+v", notes)
	}
	for number := 1; number <= len(slides); number++ {
		body := string(parts["ppt/slides/slide"+strconv.Itoa(number)+".xml"])
		for _, match := range pptxRunPattern.FindAllStringSubmatch(body, -1) {
			size, _ := strconv.Atoi(match[1])
			if size < 750 {
				t.Errorf("slide %d: run %q at %d is below the 7.5 pt floor", number, match[2], size)
			}
		}
	}
	// The long title shrank to the floor and was cut with an ellipsis.
	for number, slide := range slides {
		if !strings.HasPrefix(slide.Title, "A very long block title") {
			continue
		}
		body := string(parts["ppt/slides/slide"+strconv.Itoa(number+1)+".xml"])
		if !strings.Contains(body, `sz="1800" b="1"`) || !strings.Contains(body, "…") {
			t.Fatalf("long title not shrunk and cut: %s", body[:min(len(body), 3000)])
		}
		break
	}
	// Every table cell fits its column at its size and line budget.
	table := byTitle["A very long block title that keeps going well past what fits on one line of the slide header at full size"].Table
	// 30 rows share three slides evenly.
	if table == nil || len(table.Rows) != 10 || len(table.Columns) != pptxMaxTableColumns {
		t.Fatalf("table = %+v", table)
	}
	widths := pptxColumnWidths(table, len(table.Columns), pptxFullW, 7.5)
	var total float64
	for _, width := range widths {
		total += width
		if width < 30 {
			t.Errorf("a column is %.1f pt wide", width)
		}
	}
	if total > pptxFullW+0.5 {
		t.Errorf("columns span %.1f pt", total)
	}
}

// TestPPTXCoverAndClosing: the cover is blue with accent circles, the
// report title, run, verdict tagline and agenda; the closing slide is blue
// with a numbered contents index; both carry the footer and slide number.
func TestPPTXCoverAndClosing(t *testing.T) {
	pinReportGeneratedAt(t)
	deck := pptxTestDeck(t, pptxTestDefinition(t), pptxTestSnapshots(t))
	pptxWriteSample(t, "compose.pptx", deck)
	parts := pptxParts(t, deck)
	cover := string(parts["ppt/slides/slide1.xml"])
	for _, want := range []string{`<p:bg><p:bgPr><a:solidFill><a:srgbClr val="009FDB"/>`, `prst="ellipse"`, ">Deck report<", ">Verdict: ", ">CONTENTS<", "Timeline  ·  KPI scorecard", ">Prepared by: Ada Analyst<", `typeface="Calibri"`} {
		if !strings.Contains(cover, want) {
			t.Errorf("cover lacks %q", want)
		}
	}
	last := pptxSlideCount(parts)
	closing := string(parts["ppt/slides/slide"+strconv.Itoa(last)+".xml"])
	for _, want := range []string{`val="009FDB"`, ">End of report<", ">2<", ">Timeline<", ">5<", ">Appendix: not captured for this run<", ">" + strconv.Itoa(last) + "<"} {
		if !strings.Contains(closing, want) {
			t.Errorf("closing slide lacks %q", want)
		}
	}
	content := string(parts["ppt/slides/slide2.xml"])
	for _, want := range []string{`val="F3F4F6"`, `name="Top bar"`, ">DASHBOARD VIEW<", ">Timeline<", `i="1"`, ">Deck report | ", "| APEX Load<", ">2<"} {
		if !strings.Contains(content, want) {
			t.Errorf("content slide lacks %q", want)
		}
	}
	// The not-captured slide is an appendix card.
	appendix := string(parts["ppt/slides/slide5.xml"])
	if !strings.Contains(appendix, ">APPENDIX<") || !strings.Contains(appendix, ">NOT CAPTURED<") || !strings.Contains(appendix, ">Trace exemplars<") {
		t.Errorf("appendix slide = %s", appendix)
	}
	// An empty report is a cover and a closing slide that says so.
	empty := []pptxSlide{{Kind: pptxKindCover, Title: "Empty report", Subtitle: "Run"}, {Kind: pptxKindClosing, Title: "End of report", Subtitle: "Empty report · Run"}}
	if body := pptxSlideXML(empty[1], "", 2); !strings.Contains(body, "This report has no blocks.") {
		t.Fatalf("empty closing slide = %s", body)
	}
	var out bytes.Buffer
	if err := writePPTXPackage(&out, "Empty", empty); err != nil {
		t.Fatal(err)
	}
	pptxWriteSample(t, "empty.pptx", out.Bytes())
}

// TestPPTXClosingIndexCaps: a long index shrinks to more rows a column and
// ends "+N more".
func TestPPTXClosingIndexCaps(t *testing.T) {
	var index []pptxIndexEntry
	for number := range 60 {
		index = append(index, pptxIndexEntry{Number: number + 2, Title: "Block " + strconv.Itoa(number)})
	}
	body := pptxSlideXML(pptxSlide{Kind: pptxKindClosing, Title: "End of report", Index: index}, "", 70)
	largest := pptxIndexLayouts[len(pptxIndexLayouts)-1]
	shown := 2*largest.Rows - 1
	if got := strings.Count(body, `name="Index entry"`); got != shown || !strings.Contains(body, "+"+strconv.Itoa(60-shown)+" more") {
		t.Fatalf("%d entries shown; body lacks the more line", got)
	}
}

// TestPPTXKeyPointsCard: facts beside a figure are KEY POINTS bullets with
// their values in their tones' colours, followed by the snapshot's notes.
func TestPPTXKeyPointsCard(t *testing.T) {
	block := pptxCapturedBlock(pptxCapturedContent{Title: "Latency", Notes: []string{"Block note."}, Snapshot: validatedSnapshot{
		Facts:   []SnapshotFact{{Label: "P95", Value: "120 ms", Tone: "good"}, {Label: "Errors", Value: "4.8%", Tone: "bad"}, {Label: "Load", Value: "Ramp", Tone: "warn"}},
		Notes:   []string{"Filtered to Login."},
		Figures: []validatedFigure{{Document: reportDocumentChart{ID: "f", Width: 10, Height: 5, PNG: []byte("x")}}},
	}})
	slides := pptxSlidesForBlock(block)
	if len(slides) != 1 || len(slides[0].Points) != 4 || slides[0].Points[3].Text != "Filtered to Login." || slides[0].Points[0].Label != "P95" {
		t.Fatalf("points = %+v", slides[0].Points)
	}
	// The block note stays in the speaker notes only, with the facts.
	if strings.Join(slides[0].Notes, "|") != "Block note.|Filtered to Login.|P95: 120 ms|Errors: 4.8%|Load: Ramp" {
		t.Fatalf("notes = %q", slides[0].Notes)
	}
	body := pptxSlideXML(slides[0], "rId2", 2)
	for _, want := range []string{">KEY POINTS<", ">P95 — <", `val="4D7C0F"/></a:solidFill><a:latin typeface="Calibri"/><a:cs typeface="Calibri"/></a:rPr><a:t>120 ms<`, `val="BE185D"/></a:solidFill><a:latin typeface="Calibri"/><a:cs typeface="Calibri"/></a:rPr><a:t>4.8%<`, `val="B45309"`, `<a:buChar char="•"/>`, `name="Key points card"`} {
		if !strings.Contains(body, want) {
			t.Errorf("slide lacks %q", want)
		}
	}
	if strings.Contains(body, "Block note.") {
		t.Error("the block note is on the slide")
	}
	// The figure is narrowed to the left of the card.
	if !strings.Contains(body, `<a:off x="457200" y="1219200"/><a:ext cx="7823200"`) {
		t.Errorf("figure is not in the left content area: %s", body)
	}
}

// TestPPTXStatCards: facts alone are stat cards, one tone bar each, in up
// to four columns; with notes, a KEY POINTS card sits beside three columns.
func TestPPTXStatCards(t *testing.T) {
	var facts []SnapshotFact
	for index := range pptxMaxFacts {
		facts = append(facts, SnapshotFact{Label: "Fact " + strconv.Itoa(index), Value: strconv.Itoa(index), Tone: []string{"good", "bad", "warn", ""}[index%4]})
	}
	slides := pptxSlidesForBlock(pptxCapturedBlock(pptxCapturedContent{Title: "KPIs", Snapshot: validatedSnapshot{Facts: facts}}))
	if len(slides) != 1 || len(slides[0].Facts) != pptxMaxFacts || len(slides[0].Points) != 0 {
		t.Fatalf("slides = %+v", slides)
	}
	body := pptxSlideXML(slides[0], "", 2)
	if strings.Count(body, `name="Stat card"`) != pptxMaxFacts || strings.Count(body, `name="Stat tone"`) != pptxMaxFacts || !strings.Contains(body, `val="BE185D"`) || !strings.Contains(body, `val="00388F"`) {
		t.Fatalf("stat cards: %d", strings.Count(body, `name="Stat card"`))
	}
	if pptxStatColumns(24, pptxFullW) != 4 || pptxStatColumns(24, pptxMainW) != 3 || pptxStatColumns(2, pptxFullW) != 2 || pptxStatColumns(5, pptxFullW) != 3 || pptxStatColumns(4, pptxMainW) != 2 {
		t.Fatal("stat-card columns")
	}
	withNotes := pptxSlidesForBlock(pptxCapturedBlock(pptxCapturedContent{Title: "KPIs", Snapshot: validatedSnapshot{Facts: facts[:3], Notes: []string{"Measured at steady state."}}}))
	if len(withNotes[0].Points) != 1 || !strings.Contains(pptxSlideXML(withNotes[0], "", 2), ">KEY POINTS<") {
		t.Fatalf("facts with notes = %+v", withNotes[0])
	}
}

// TestPPTXTableStyle: a navy header row of white bold text, zebra body
// rows, hairline borders, numbers right-aligned but the first column left,
// status cells in their tones, and long cells cut to their room.
func TestPPTXTableStyle(t *testing.T) {
	table := pptxTable{Columns: []string{"Name", "Count", "Status"}, Numeric: []bool{true, true, false}, Rows: [][]string{{"a", "1", "PASS"}, {"b", "2", "FAIL"}, {strings.Repeat("long-name-", 40), "3", "ok"}}}
	body := pptxSlideXML(pptxSlide{Title: "Table", Table: &table}, "", 2)
	header := regexp.MustCompile(`<a:tc><a:txBody><a:bodyPr/><a:lstStyle/><a:p><a:pPr marL="0" indent="0"><a:buNone/></a:pPr><a:r><a:rPr lang="en-US" sz="1000" b="1" dirty="0"><a:solidFill><a:srgbClr val="FFFFFF"/>.*?<a:t>Name</a:t>.*?<a:solidFill><a:srgbClr val="0F172A"/></a:solidFill></a:tcPr>`)
	if !header.MatchString(body) {
		t.Errorf("header cell is not white bold on navy: %s", body)
	}
	for _, want := range []string{`<a:pPr algn="r" marL="0" indent="0"><a:buNone/></a:pPr><a:r><a:rPr lang="en-US" sz="950" dirty="0"><a:solidFill><a:srgbClr val="0F172A"/></a:solidFill><a:latin typeface="Calibri"/><a:cs typeface="Calibri"/></a:rPr><a:t>2<`,
		`<a:srgbClr val="F8FAFC"/></a:solidFill></a:tcPr>`, `<a:lnL w="6350"><a:solidFill><a:srgbClr val="CBD5E1"/>`, `b="1" dirty="0"><a:solidFill><a:srgbClr val="BE185D"/></a:solidFill><a:latin typeface="Calibri"/><a:cs typeface="Calibri"/></a:rPr><a:t>FAIL<`, `val="4D7C0F"`} {
		if !strings.Contains(body, want) {
			t.Errorf("table lacks %q", want)
		}
	}
	// The first column stays left-aligned although it is marked numeric.
	if strings.Contains(body, `algn="r" marL="0" indent="0"><a:buNone/></a:pPr><a:r><a:rPr lang="en-US" sz="950" dirty="0"><a:solidFill><a:srgbClr val="0F172A"/></a:solidFill><a:latin typeface="Calibri"/><a:cs typeface="Calibri"/></a:rPr><a:t>a<`) {
		t.Error("the first column is right-aligned")
	}
	long := regexp.MustCompile(`<a:t>(long-name-[^<]*)</a:t>`).FindStringSubmatch(body)
	if long == nil || !strings.HasSuffix(long[1], "…") || utf8.RuneCountInString(long[1]) >= 400 {
		t.Fatalf("long cell = %v", long)
	}
}

// TestPPTXWideGlyphWidths: CJK and emoji are measured a full em wide, so a
// CJK title that looks short by its rune count still shrinks and is cut
// to its box; Latin text measures as before.
func TestPPTXWideGlyphWidths(t *testing.T) {
	latin := strings.Repeat("abcdefghij", 4)
	if got := pptxTextUnits(latin, pptxBoldCharEm); got != 40 {
		t.Fatalf("Latin units = %v", got)
	}
	if lines := pptxLines(strings.Repeat("性能測試報告結果分析", 4), pptxFullW, 27, pptxBoldCharEm); lines < 2 {
		t.Fatalf("40 CJK characters at 27 pt fit %d line", lines)
	}
	cjk := strings.Repeat("性能測試報告結果分析", 6)
	title, size := pptxFitText(cjk, pptxFullW, 1, pptxBoldCharEm, 27, 24, 21, 18)
	if float64(utf8.RuneCountInString(title))*size > pptxFullW {
		t.Fatalf("CJK title %q at %v pt runs past its box", title, size)
	}
	if !strings.HasSuffix(title, "…") || size != 18 {
		t.Fatalf("CJK title = %q at %v pt", title, size)
	}
	// Joiners, variation selectors and combining marks take no width.
	if got := pptxTextUnits("👩‍💻️", pptxCharEm); got != 2/pptxCharEm {
		t.Fatalf("emoji sequence units = %v", got)
	}
	if got := pptxTruncateUnits("表表表表表", 4, pptxCharEm); got != "表…" {
		t.Fatalf("CJK cut = %q", got)
	}
	// A CJK column is wider than a Latin column of the same rune count.
	table := pptxTable{Columns: []string{"Name", "Other"}, Rows: [][]string{{"性能測試報告", "abcdef"}}}
	widths := pptxColumnWidths(&table, 2, pptxFullW, 9.5)
	if widths[0] <= widths[1] {
		t.Fatalf("widths = %v", widths)
	}
}

// TestPPTXCaveatsAreNeverDropped: caveats past a slide's fourteen continue
// on further NOTES slides, whether the block has figures, only caveats, or
// KEY POINTS as well.
func TestPPTXCaveatsAreNeverDropped(t *testing.T) {
	var lines []string
	for index := range 20 {
		lines = append(lines, "Caveat "+strconv.Itoa(index)+": the selection is not applied to this section's archived intervals.")
	}
	collect := func(slides []pptxSlide) string {
		var shown []string
		for _, slide := range slides {
			if slide.LinesHeading == "NOTES" {
				shown = append(shown, slide.Lines...)
			}
			for _, point := range slide.Points {
				shown = append(shown, point.Text)
			}
		}
		return strings.Join(shown, "|")
	}
	want := strings.Join(lines, "|")
	figure := reportDocumentChart{ID: "a", Width: 10, Height: 5, PNG: []byte("x")}
	withFigure := pptxSlidesForBlock(pptxBlock{Title: "Graphs", Server: true, Figures: []reportDocumentChart{figure}, Lines: lines})
	if got := collect(withFigure); got != want || len(withFigure) != 3 || withFigure[2].Title != "Graphs (continued)" {
		t.Fatalf("with a figure: %d slides, caveats %q", len(withFigure), got)
	}
	only := pptxSlidesForBlock(pptxBlock{Title: "Notes", Server: true, Lines: lines})
	if got := collect(only); got != want || len(only) == 0 {
		t.Fatalf("only caveats: %d slides, caveats %q", len(only), got)
	}
	for _, slide := range only {
		if !pptxLinesCardFits("NOTES", slide.Lines) {
			t.Fatalf("a NOTES slide drops caveats: %q", slide.Lines)
		}
	}
	mixed := pptxSlidesForBlock(pptxBlock{Title: "Mixed", Server: true, Points: []pptxPoint{{Label: "A", Text: "1"}}, Lines: lines})
	if got := collect(mixed); got != want || mixed[0].LinesHeading != "KEY POINTS" || mixed[0].Lines[0] != "A — 1" {
		t.Fatalf("points and caveats: %+v", mixed)
	}
	// Points past the measured card: the caveat leads the card, the card
	// says how many points are in the notes, and the notes hold them.
	var points []pptxPoint
	for index := range 20 {
		points = append(points, pptxPoint{Text: "Point " + strconv.Itoa(index)})
	}
	many := pptxSlidesForBlock(pptxBlock{Title: "Points", Server: true, Points: points, Lines: lines[:1]})
	shown := len(many[0].Lines) - 2
	more := strconv.Itoa(len(points)-shown) + " more key points are in the speaker notes."
	if len(many) != 1 || many[0].Lines[0] != lines[0] || shown <= 0 || shown >= len(points) || many[0].Lines[len(many[0].Lines)-1] != more ||
		!strings.Contains(strings.Join(many[0].Notes, "|"), "Point 19") || !pptxLinesCardFits("KEY POINTS", many[0].Lines) {
		t.Fatalf("many points: %+v", many[0])
	}
	// Short points and a short note: two columns hold all of them on one
	// card, the note first (a fixed count of fourteen would have moved the
	// note to a NOTES slide and six points to the speaker notes).
	short := pptxSlidesForBlock(pptxBlock{Title: "Points", Server: true, Points: points, Lines: []string{"First archived run for this release."}})
	if len(short) != 1 || len(short[0].Lines) != 21 || short[0].Lines[0] != "First archived run for this release." || short[0].Lines[20] != "Point 19" || len(short[0].Notes) != 0 {
		t.Fatalf("short points: %d slides, %+v", len(short), short[0])
	}
	if layout := pptxLayoutLines("KEY POINTS", short[0].Lines, pptxFullW, pptxContentBotPt-pptxContentTopPt); layout.Columns != 2 || !layout.Fits(short[0].Lines) {
		t.Fatalf("short layout = %+v", layout)
	}
}

// TestPPTXRound7Layout: NOTES slides are paged by measured fit; a card
// keeps the column count that shows more lines whole; only an over-long
// point leaves the card; points in the speaker notes are under a heading.
func TestPPTXRound7Layout(t *testing.T) {
	// L1: long caveats are paged so each NOTES slide shows all of its
	// own whole (fourteen of ~500 runes would not fit one card).
	var long []string
	for index := range 12 {
		long = append(long, "Caveat "+strconv.Itoa(index)+": "+strings.Repeat("the archived intervals are read without the selection. ", 9))
	}
	slides := pptxSlidesForBlock(pptxBlock{Title: "Notes", Server: true, Lines: long})
	var shown []string
	for _, slide := range slides {
		if slide.LinesHeading != "NOTES" || !pptxLinesCardFits("NOTES", slide.Lines) {
			t.Fatalf("NOTES slide does not show its caveats whole: %q", slide.Lines)
		}
		shown = append(shown, slide.Lines...)
	}
	if strings.Join(shown, "|") != strings.Join(long, "|") || len(slides) < 2 {
		t.Fatalf("%d NOTES slides, caveats %q", len(slides), shown)
	}
	// A caveat too long for a card alone is drawn shortened on its own
	// slide and kept whole in that slide's speaker notes.
	huge := strings.Repeat("x ", 400)
	slides = pptxSlidesForBlock(pptxBlock{Title: "Notes", Server: true, Lines: []string{"Short caveat.", huge}})
	last := slides[len(slides)-1]
	if len(last.Lines) != 1 || last.Lines[0] != huge || !slices.Contains(last.Notes, huge) {
		t.Fatalf("huge caveat slides = %+v", slides)
	}
	// L2: one line over sixty units (the default release-trend note) does
	// not halve the card: the layout keeps whichever column count shows
	// more lines whole.
	lines := []string{pptxReleaseTrendNoBaselineNote}
	for index := range 30 {
		lines = append(lines, "Point "+strconv.Itoa(index))
	}
	h := pptxContentBotPt - pptxContentTopPt
	one, two := pptxLayoutLinesIn("KEY POINTS", lines, pptxFullW, h, 1), pptxLayoutLinesIn("KEY POINTS", lines, pptxFullW, h, 2)
	layout := pptxLayoutLines("KEY POINTS", lines, pptxFullW, h)
	if two.whole(lines) <= one.whole(lines) || layout.Columns != 2 || layout.whole(lines) != two.whole(lines) {
		t.Fatalf("layout (%d columns) shows %d whole; one column %d, two %d", layout.Columns, layout.whole(lines), one.whole(lines), two.whole(lines))
	}
	// When every line fits one column whole, the long line is not cut to
	// fit two.
	if layout := pptxLayoutLines("KEY POINTS", lines[:9], pptxFullW, h); layout.Columns != 1 || !layout.Fits(lines[:9]) {
		t.Fatalf("nine lines = %+v", layout)
	}
	// The card is sized with the same layout it is drawn with.
	block := pptxBlock{Title: "Trend", Server: true, Lines: []string{pptxReleaseTrendNoBaselineNote}}
	for index := range 30 {
		block.Points = append(block.Points, pptxPoint{Text: "Point " + strconv.Itoa(index)})
	}
	slides = pptxSlidesForBlock(block)
	if len(slides) != 1 || slides[0].Lines[0] != pptxReleaseTrendNoBaselineNote || !pptxLinesCardFits("KEY POINTS", slides[0].Lines) {
		t.Fatalf("trend card = %+v", slides)
	}
	// L3 and L4: only the over-long point goes to the speaker notes, under
	// a heading after the section's own notes; the later points stay.
	block = pptxBlock{Title: "Points", Server: true, Notes: []string{"Full names in Checks:", "A = Alpha"}, Points: []pptxPoint{{Text: "First"}, {Text: strings.Repeat("y ", 400)}, {Text: "Third"}}}
	slides = pptxSlidesForBlock(block)
	card := strings.Join(slides[0].Lines, "|")
	if card != "First|Third|1 more key point is in the speaker notes." {
		t.Fatalf("card = %q", card)
	}
	if notes := slides[0].Notes; len(notes) != 4 || notes[2] != pptxOverflowHeading || notes[3] != strings.Repeat("y ", 400) {
		t.Fatalf("notes = %q", notes)
	}
	// A server section's points past its KEY POINTS card are headed too.
	var many []pptxPoint
	for index := range 40 {
		many = append(many, pptxPoint{Label: "Measure " + strconv.Itoa(index), Text: "value"})
	}
	figure := reportDocumentChart{ID: "a", Width: 10, Height: 5, PNG: []byte("x")}
	slides = pptxSlidesForBlock(pptxBlock{Title: "Graphs", Server: true, Notes: []string{"Run measures:"}, Figures: []reportDocumentChart{figure}, Points: many})
	if notes := slides[0].Notes; slides[0].PointsMore == 0 || len(notes) < 3 || notes[1] != pptxOverflowHeading || notes[len(notes)-1] != "Measure 39 — value" {
		t.Fatalf("server notes = %q (more %d)", notes, slides[0].PointsMore)
	}
}

// TestPPTXFigureSlideLayouts: findings never ride on a figure slide (the
// figure would hide them); a short table shares a single figure's slide,
// drawn under it.
func TestPPTXFigureSlideLayouts(t *testing.T) {
	figure := reportDocumentChart{ID: "a", Width: 1200, Height: 480, PNG: []byte("x")}
	finding := pptxFinding{Key: "F-1", Title: "Slow", Severity: "major", Tone: "bad"}
	slides := pptxSlidesForBlock(pptxBlock{Title: "Anatomy", Server: true, Figures: []reportDocumentChart{figure}, Findings: []pptxFinding{finding}})
	if len(slides) != 2 || len(slides[0].Findings) != 0 || len(slides[1].Findings) != 1 {
		t.Fatalf("findings with a figure: %+v", slides)
	}
	rows := make([][]string, 6)
	for index := range rows {
		rows[index] = []string{"p" + strconv.Itoa(index), "1"}
	}
	table := pptxTable{Columns: []string{"Percentile", "Latency (ms)"}, Numeric: []bool{false, true}, Rows: rows, Pack: true}
	slides = pptxSlidesForBlock(pptxBlock{Title: "Latency", Server: true, Figures: []reportDocumentChart{figure}, Tables: []pptxTable{table}})
	if len(slides) != 1 || slides[0].Figure == nil || slides[0].Table == nil {
		t.Fatalf("figure and short table: %d slides", len(slides))
	}
	body := pptxSlideXML(slides[0], "rId2", 3)
	picture := regexp.MustCompile(`<p:pic>.*?<a:off x="\d+" y="(\d+)"/><a:ext cx="\d+" cy="(\d+)"/>`).FindStringSubmatch(body)
	frame := regexp.MustCompile(`<p:graphicFrame>.*?<a:off x="\d+" y="(\d+)"/>`).FindStringSubmatch(body)
	if picture == nil || frame == nil {
		t.Fatal("the slide lacks its figure or table")
	}
	top, _ := strconv.Atoi(picture[1])
	height, _ := strconv.Atoi(picture[2])
	tableTop, _ := strconv.Atoi(frame[1])
	if tableTop < top+height || tableTop+pptxEMU(pptxPackedTableHeight(&table)) > pptxEMU(pptxContentBotPt+pptxStackGap) {
		t.Fatalf("table at %d overlaps the figure (%d + %d) or runs off", tableTop, top, height)
	}
	// A long table still gets its own slides.
	long := table
	long.Rows = append(append([][]string(nil), rows...), rows...)
	if slides := pptxSlidesForBlock(pptxBlock{Title: "Latency", Server: true, Figures: []reportDocumentChart{figure}, Tables: []pptxTable{long}}); len(slides) != 2 {
		t.Fatalf("figure and long table: %d slides", len(slides))
	}
}

// TestChartLegendStaysClearOfTheTitle: many or long series labels are
// shortened, then give way to "+N more", never running left of the bound.
func TestChartLegendStaysClearOfTheTitle(t *testing.T) {
	parsed, err := opentype.Parse(goregular.TTF)
	if err != nil {
		t.Fatal(err)
	}
	face, err := opentype.NewFace(parsed, &opentype.FaceOptions{Size: 12, DPI: 144, Hinting: font.HintingFull})
	if err != nil {
		t.Fatal(err)
	}
	defer face.Close()
	right := (reportChartWidth - 24) * 2
	left := right / 2
	var series []reportChartSeries
	for index := range 9 {
		series = append(series, reportChartSeries{Label: "Generator pod number " + strconv.Itoa(index) + " memory"})
	}
	entries := reportChartLegendLayoutWithin(series, left, right, face)
	shown, more := 0, ""
	for _, entry := range entries {
		if entry.Hidden {
			continue
		}
		if entry.LabelX < left || (entry.SwatchX >= 0 && entry.SwatchX < left) {
			t.Fatalf("entry runs past the left bound: %+v", entry)
		}
		if entry.SwatchX < 0 {
			more = entry.Label
		} else {
			shown++
		}
	}
	if shown == 0 || shown == len(series) || more != "+"+strconv.Itoa(len(series)-shown)+" more" {
		t.Fatalf("shown %d, more %q: %+v", shown, more, entries)
	}
	// Two long labels are shortened rather than dropped.
	two := []reportChartSeries{{Label: strings.Repeat("Process memory ", 4)}, {Label: strings.Repeat("Free memory ", 4)}}
	for _, entry := range reportChartLegendLayoutWithin(two, right-500, right, face) {
		if entry.Hidden || entry.SwatchX < right-500 || !strings.HasSuffix(entry.Label, "…") {
			t.Fatalf("two long labels: %+v", entry)
		}
	}
	if _, err := rasterizeReportCharts([]reportDocumentChartSpec{{ID: "c", Title: "A long chart title that takes room", Unit: "MB", Height: reportChartHeight, Series: series}}); err != nil {
		t.Fatal(err)
	}
}

func TestPPTXPairedFigureTablesAndHeaderUnit(t *testing.T) {
	charts, err := rasterizeReportCharts([]reportDocumentChartSpec{
		{ID: "vusers", Title: "Active VUsers", Unit: "vusers", StartLabel: "0:00", EndLabel: "0:10", Height: reportChartHeight, Series: []reportChartSeries{{Label: "VUsers", Color: reportChartAccent, Values: []float64{1, 5, 10}}}},
		{ID: "p95", Title: "P95 response time", Unit: "ms", StartLabel: "0:00", EndLabel: "0:10", Height: reportChartHeight, Series: []reportChartSeries{{Label: "P95", Color: reportChartAccent, Values: []float64{100, 120, 140}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tallRows := make([][]string, 20)
	for i := range tallRows {
		tallRows[i] = []string{"Series " + strconv.Itoa(i), "100"}
	}
	block := pptxBlock{
		Title:     "Synchronized timeline",
		Eyebrow:   "DASHBOARD VIEW",
		Scope:     "Whole run",
		Figures:   charts,
		FigureIDs: []string{"vusers", "p95"},
		Tables: []pptxTable{
			{FigureID: "vusers", Caption: "VUsers summary", Captured: true, Pack: true, Columns: []string{"Series", "Mean"}, Numeric: []bool{false, true}, Rows: [][]string{{"VUsers", "5.3"}}},
			{FigureID: "p95", Caption: "P95 summary", Captured: true, Pack: true, Columns: []string{"Series", "Mean"}, Numeric: []bool{false, true}, Rows: tallRows},
		},
	}
	slides := pptxSlidesForBlock(block)
	if len(slides) < 3 {
		t.Fatalf("expected at least 3 slides (fig1+packed table, fig2, fig2 spilled table), got %d", len(slides))
	}
	if slides[0].Figure == nil || slides[0].Figure.ID != "vusers" || slides[0].Table == nil || slides[0].Table.Caption != "VUsers summary" {
		t.Fatalf("slide[0] should pair vusers figure with its short table, got fig=%+v table=%+v", slides[0].Figure, slides[0].Table)
	}
	if slides[1].Figure == nil || slides[1].Figure.ID != "p95" || slides[1].Table != nil {
		t.Fatalf("slide[1] should hold p95 figure without tall table, got fig=%+v table=%+v", slides[1].Figure, slides[1].Table)
	}
	if slides[2].Table == nil || slides[2].Table.Caption != "P95 summary" {
		t.Fatalf("slide[2] should hold P95 summary immediately after p95 figure, got table=%+v", slides[2].Table)
	}

	// An orphan figure_id with Pack=true must not pack beneath an unrelated figure slide.
	orphanSlides := pptxSlidesForBlock(pptxBlock{
		Title:     "Orphan table",
		Eyebrow:   "DASHBOARD VIEW",
		Figures:   charts[:1],
		FigureIDs: []string{"vusers"},
		Tables: []pptxTable{
			{FigureID: "missing-lane", Caption: "Orphan summary", Captured: true, Pack: true, Columns: []string{"Series", "Mean"}, Numeric: []bool{false, true}, Rows: [][]string{{"Latency", "12"}}},
		},
	})
	if len(orphanSlides) != 2 || orphanSlides[0].Table != nil || orphanSlides[1].Table == nil || orphanSlides[1].Table.Caption != "Orphan summary" {
		t.Fatalf("orphan figure_id packed onto figure slide: %+v", orphanSlides)
	}
}
