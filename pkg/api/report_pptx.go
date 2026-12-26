package api

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// PowerPoint export (export track EX6.3): a hand-written PresentationML
// package, as writeReportDOCXPackage writes Word, with no new dependency. It
// lays out the same document the other formats render: a title slide (run,
// verdict, prepared by, generated time with its zone named), then each block
// in definition order — a captured block from its validated snapshot (facts,
// tables, re-encoded PNG figures), a server block from its server charts
// (rasterizeReportCharts) and its table (a timeline, load-impact or latency
// section's own table; any other section's CSV rows, labelled and
// formatted), with the section's caveats in its KEY POINTS card or on a
// slide after them — then appendix slides that name the blocks not captured
// for the run, and a closing slide indexing the deck. A block's note is its
// first slide's speaker notes. report_pptx_layout.go draws the slides.

const pptxContentType = "application/vnd.openxmlformats-officedocument.presentationml.presentation"

// PowerPoint layout limits.
const (
	// pptxTableRowsPerSlide is where a long table continues on a new slide.
	pptxTableRowsPerSlide = 12
	// pptxMaxTableSlidesPerTable bounds one table's slides; the last
	// slide says where the rest of its rows are (pptxTableRestSentence).
	pptxMaxTableSlidesPerTable = 8
	// pptxMaxTableColumns and pptxMaxCellRunes keep a table on its slide.
	pptxMaxTableColumns = 12
	pptxMaxCellRunes    = 200
	// pptxMaxFacts is the stat-card grid's size (the snapshot cap).
	pptxMaxFacts = 24
	// pptxMaxLines bounds a list slide's lines (a KEY POINTS or NOTES card
	// is measured: pptxLinesCardFits).
	pptxMaxLines = 14

	pptxSlideWidth  = 12192000
	pptxSlideHeight = 6858000
)

// pptxCapturedContent is a captured block as the deck lays it out.
type pptxCapturedContent struct {
	Title      string
	Notes      []string
	Provenance string
	Snapshot   validatedSnapshot
}

// pptxTable is one table of text cells.
type pptxTable struct {
	FigureID string
	Caption  string
	Columns  []string
	Numeric  []bool
	Rows     [][]string
	// NumericCells, when a row has them, align that row's cells by their
	// own values (a transposed table's Run ID row beside numbers) in place
	// of their columns' Numeric.
	NumericCells [][]bool
	// Captured marks a captured snapshot's table, whose rows are in no
	// export; a server section's table rows are its CSV rows.
	Captured bool
	// Pack lets a short table share a slide with the block's stat cards or
	// other short tables.
	Pack bool
	// Tones colour cells (row, column) by tone. A table without Tones (a
	// captured or series table) reads a status cell's text; with Tones, ""
	// is no tone.
	Tones [][]string
	// RowNoun and RowsNoun say what a row is ("time point", "time points")
	// in the sentence on where a cut table's other rows are; "" reads
	// "row"/"rows".
	RowNoun, RowsNoun string
}

func pptxCount(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

func pptxIsAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// pptxBlock is one block of the document before it is cut into slides.
type pptxBlock struct {
	Title string
	// Eyebrow is the small label above the title ("DASHBOARD VIEW").
	Eyebrow string
	// Subtitle is the one-line scope under the title (a captured view's
	// scope, a server section's window).
	Subtitle string
	// Scope is the provenance line at the foot of the slide.
	Scope     string
	Notes     []string
	Figures   []reportDocumentChart
	FigureIDs []string
	Tables    []pptxTable
	Facts     []SnapshotFact
	// FactsCaption says what the stat cards count ("Headline metrics:
	// Transactions · whole run"); it is drawn above them.
	FactsCaption string
	// Points are the KEY POINTS shown beside a figure, table or stat cards:
	// facts that are not cards, and the snapshot's notes.
	Points []pptxPoint
	// Lines are a server section's caveats: KEY POINTS on its first slide
	// when they fit, else a slide of their own.
	Lines []string
	// Findings are finding cards, six a slide.
	Findings []pptxFinding
	// Server marks a server section: its figures pair up two a slide, and
	// its KEY POINTS that do not fit go to the speaker notes (a captured
	// block's are there already).
	Server bool
}

// pptxPoint is one KEY POINTS bullet: a fact ("Label — value", the value
// in its tone's colour) or, with no label, a sentence.
type pptxPoint struct {
	Label string
	Text  string
	Tone  string
}

// pptxIndexEntry is one line of the closing slide's contents index.
type pptxIndexEntry struct {
	Number int
	Title  string
}

// pptxSlideKind is a slide's layout.
type pptxSlideKind int

const (
	pptxKindContent pptxSlideKind = iota
	pptxKindCover
	pptxKindClosing
)

// pptxSlide is one slide's content.
type pptxSlide struct {
	Kind     pptxSlideKind
	Eyebrow  string
	Title    string
	Subtitle string
	// Scope is a content slide's provenance line (with any "N more rows"
	// sentence).
	Scope  string
	Notes  []string
	Figure *reportDocumentChart
	// Figure2 is a second figure stacked under the first.
	Figure2 *reportDocumentChart
	Table   *pptxTable
	// Stack are further short tables under Table (or under the cards).
	Stack []*pptxTable
	Facts []SnapshotFact
	// FactsCaption is drawn above the stat cards.
	FactsCaption string
	Findings     []pptxFinding
	Compact      []pptxCompactCard
	Lines        []string
	// LinesHeading heads the Lines card ("NOTES", "NOT CAPTURED").
	LinesHeading string
	Points       []pptxPoint
	// PointsMore counts the KEY POINTS that did not fit; they are in the
	// speaker notes.
	PointsMore int
	// Cover: Tagline is the verdict sentence, Lead the prepared-by and
	// generated lines, Agenda the block titles.
	Tagline string
	Lead    []string
	Agenda  []string
	// Closing: the contents index.
	Index []pptxIndexEntry
	// Footer is the deck's footer text; the slide number is added when the
	// slide is written.
	Footer string
}

// writeReportPPTX renders the profile's document as a PowerPoint deck.
func writeReportPPTX(report *RunArchiveReport, writer io.Writer, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest) error {
	_, err := writeReportPPTXNotCaptured(report, writer, profile, annotations, manifest)
	return err
}

// writeReportPPTXNotCaptured renders the deck and returns its "Not
// captured" list, so a caller setting the header does not build the
// render data a second time.
func writeReportPPTXNotCaptured(report *RunArchiveReport, writer io.Writer, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest) ([]string, error) {
	if report == nil || report.Manifest == nil {
		return nil, fmt.Errorf("archive report is incomplete")
	}
	slides, notCaptured, err := buildPPTXSlidesNotCaptured(report, profile, annotations, manifest)
	if err != nil {
		return nil, err
	}
	return notCaptured, writePPTXPackage(writer, profile.Label+" report: "+reportRunName(report), slides)
}

// buildPPTXSlides lays the document out as slides.
func buildPPTXSlides(report *RunArchiveReport, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest) ([]pptxSlide, error) {
	slides, _, err := buildPPTXSlidesNotCaptured(report, profile, annotations, manifest)
	return slides, err
}

// buildPPTXSlidesNotCaptured lays the document out as slides and returns
// the blocks it lists as not captured.
func buildPPTXSlidesNotCaptured(report *RunArchiveReport, profile RunArchiveReportProfile, annotations *ReportAnnotations, manifest *TestRunManifest) ([]pptxSlide, []string, error) {
	data := buildRunArchiveReportRenderData(report, profile, annotations, manifest)
	location := reportTimeLocation(report)
	reportTitle := profile.Label + " report"
	runName := reportRunName(report)
	runLine := runName
	if report.Manifest == nil {
		return nil, nil, fmt.Errorf("archive report is incomplete")
	}
	if id := strings.TrimSpace(report.Manifest.TestID); id != "" {
		runLine += " · " + id
	}
	tagline := "Verdict: " + firstNonEmptyReportText(data.Verdict.Status, "Not assessed")
	if explanation := strings.TrimSpace(data.Verdict.Explanation); explanation != "" {
		tagline += " — " + explanation
	}
	preparedBy := ""
	if data.Annotations != nil {
		preparedBy = strings.TrimSpace(data.Annotations.PreparedBy)
	}
	generated := formatReportDateTimeIn(data.GeneratedAt, location)
	lead := []string{"Prepared by: " + firstNonEmptyReportText(preparedBy, "Not recorded"), "Generated " + generated}
	if note := data.TimeZoneNote(); note != "" {
		lead = append(lead, note)
	}
	eyebrow := "APEX LOAD · RUN REPORT"
	if unit := profile.headerUnit(); unit != "" {
		eyebrow = "APEX LOAD · " + strings.ToUpper(unit)
	}
	cover := pptxSlide{Kind: pptxKindCover, Eyebrow: eyebrow, Title: reportTitle, Subtitle: runLine, Tagline: tagline, Lead: lead}
	slides := []pptxSlide{cover}

	var index []pptxIndexEntry
	sections, notCaptured := reportApplicableSections(profile, &data)
	var blocks []pptxBlock
	for _, section := range sections {
		block, err := pptxBlockForSection(section, report, profile, &data)
		if err != nil {
			return nil, nil, err
		}
		blocks = append(blocks, block)
	}
	for _, group := range pptxGroupCompactBlocks(blocks) {
		if !group.Compact {
			index = append(index, pptxIndexEntry{Number: len(slides) + 1, Title: group.Blocks[0].Title})
			slides = append(slides, pptxSlidesForBlock(group.Blocks[0])...)
			continue
		}
		// Near-empty server sections share "At a glance" slides, each
		// keeping its title on its own card.
		for start := 0; start < len(group.Blocks); start += pptxCompactPerSlide {
			part := group.Blocks[start:min(start+pptxCompactPerSlide, len(group.Blocks))]
			for _, block := range part {
				index = append(index, pptxIndexEntry{Number: len(slides) + 1, Title: block.Title})
			}
			slides = append(slides, pptxCompactSlides(part)...)
		}
	}
	if len(notCaptured) > 0 {
		index = append(index, pptxIndexEntry{Number: len(slides) + 1, Title: "Appendix: not captured for this run"})
	}
	slides = append(slides, pptxNotCapturedSlides(notCaptured)...)
	for _, entry := range index {
		if !strings.HasPrefix(entry.Title, "Appendix: ") {
			slides[0].Agenda = append(slides[0].Agenda, entry.Title)
		}
	}
	slides = append(slides, pptxSlide{Kind: pptxKindClosing, Title: "End of report", Subtitle: reportTitle + " · " + runName, Index: index})
	footer := pptxTruncate(reportTitle, 60) + " | " + pptxTruncate(runName, 60) + " | Generated " + generated + " | APEX Load"
	for position := range slides {
		slides[position].Footer = footer
	}
	return slides, notCaptured, nil
}

// pptxNotCapturedSlides lists the blocks not captured, pptxMaxLines a
// slide, continuing on as many slides as the list needs.
func pptxNotCapturedSlides(labels []string) []pptxSlide {
	var slides []pptxSlide
	for start := 0; start < len(labels); start += pptxMaxLines {
		slide := pptxSlide{Eyebrow: "APPENDIX", Title: "Not captured for this run", Subtitle: "These blocks have no rendering for this run, or the run produced nothing for them.", LinesHeading: "NOT CAPTURED", Lines: labels[start:min(start+pptxMaxLines, len(labels))]}
		if start > 0 {
			slide.Title += " (continued)"
		}
		slides = append(slides, slide)
	}
	return slides
}

// pptxBlockGroup is one block laid out on its own slides, or a run of
// compact blocks laid out as "At a glance" cards.
type pptxBlockGroup struct {
	Compact bool
	Blocks  []pptxBlock
}

// pptxGroupCompactBlocks groups consecutive compact blocks. A lone compact
// block (a full section on either side) stays where the definition puts it,
// on a slide of its own: moving it to a later run of compact blocks would
// reorder the deck against the report's other formats.
func pptxGroupCompactBlocks(blocks []pptxBlock) []pptxBlockGroup {
	var groups []pptxBlockGroup
	for _, block := range blocks {
		compact := pptxBlockIsCompact(block)
		if compact && len(groups) > 0 && groups[len(groups)-1].Compact {
			last := &groups[len(groups)-1]
			last.Blocks = append(last.Blocks, block)
			continue
		}
		groups = append(groups, pptxBlockGroup{Compact: compact, Blocks: []pptxBlock{block}})
	}
	return groups
}

// pptxBlockForSection is one rendered section as a block: a captured
// snapshot as captured, a server section from its charts and its table.
func pptxBlockForSection(section reportSectionRenderer, report *RunArchiveReport, profile RunArchiveReportProfile, data *runArchiveHTMLReportData) (pptxBlock, error) {
	plan := profile.definition
	if plan != nil {
		if content, ok := plan.CapturedSlides[section.ID]; ok {
			return pptxCapturedBlock(content), nil
		}
	}
	block := pptxBlock{Title: section.Label, Eyebrow: pptxSectionFamily(section.ID), Scope: "Rendered by the server from the run archive.", Server: true}
	if plan != nil {
		block.Notes = append(block.Notes, plan.Overrides[section.ID].Notes...)
	}
	charts, err := rasterizeReportCharts(reportSectionChartSpecs(section.ID, report, profile))
	if err != nil {
		return pptxBlock{}, err
	}
	block.Figures = charts
	// The device experience lays out the tables its PDF prints (the
	// slowest timing rows), with its notes.
	if section.ID == reportSectionDeviceExperience {
		view := data.DeviceExperienceView()
		if view.Absent != "" {
			block.Lines = append(block.Lines, view.Absent)
			block.Figures = nil
			return block, nil
		}
		block.Lines = append(block.Lines, view.Notes...)
		if view.PrintedNote != "" {
			block.Lines = append(block.Lines, view.PrintedNote)
		}
		// The deck links nothing: it names the kept videos and logs.
		block.Lines = append(block.Lines, view.FileLines()...)
		block.Tables = pptxDeviceExperienceTables(view)
		return block, nil
	}
	// A timeline, load-impact or latency section lays out the table its
	// other formats print (labelled, pivoted, formatted), with its caveats.
	if section.Applies != nil {
		if view, ok := reportSeriesSectionViewFor(section.ID, data, plan); ok {
			block.Scope += " " + view.Window
			block.Subtitle = view.Window
			block.Lines = append(block.Lines, view.Summary...)
			block.Lines = append(block.Lines, view.Notes...)
			if view.Absent != "" {
				block.Lines = append(block.Lines, view.Absent)
				block.Figures = nil
				return block, nil
			}
			if len(view.Rows) > 0 {
				// The CSV export holds a row per measure; a deck row is one
				// key (a time point, a bucket). A short table may sit under
				// the section's figure.
				table := pptxTable{Columns: view.Columns, Numeric: make([]bool, len(view.Columns)), Pack: true}
				if len(view.Columns) > 0 {
					table.RowNoun, table.RowsNoun = pptxRowNoun(view.Columns[0])
				}
				for index := 1; index < len(table.Numeric); index++ {
					table.Numeric[index] = true
				}
				table.Rows = view.Rows
				block.Tables = []pptxTable{table}
			}
			return block, nil
		}
	}
	var window string
	var rows []pptxCSVRow
	if section.CSV != nil {
		err := section.CSV(data, func(group, key, metric, value string) error {
			switch metric {
			case "analyst_note":
				return nil
			case "window":
				window = value
				return nil
			case "note":
				block.Lines = append(block.Lines, value)
				return nil
			}
			if section.ID == "rca" && strings.HasPrefix(key, csvCauseKey) {
				return nil // One table, below.
			}
			rows = append(rows, pptxCSVRow{Group: group, Key: key, Metric: metric, Value: value})
			return nil
		})
		if err != nil {
			return pptxBlock{}, err
		}
	}
	if window != "" {
		block.Scope += " " + window
		block.Subtitle = window
	}
	if section.ID == "rca" {
		rows = rcaSlideRows(rows, data.RootCause, data.RootCauseHypotheses, reportTimeLocation(report))
	}
	pptxShapeServerRows(&block, rows, reportTimeLocation(report))
	if section.ID == "rca" && data.RootCause != nil && len(data.RootCause.Causes) > 0 {
		table, notes := pptxCauseTable(data.RootCause.Causes)
		block.Tables, block.Notes = append(block.Tables, table), append(block.Notes, notes...)
	}
	if isScopedReport(report) {
		// The KPI set of a scoped report covers its window, as the PDF
		// says ("Headline metrics: … · filtered window").
		if caption, ok := strings.CutSuffix(block.FactsCaption, " · "+pptxKPIScopeWholeRun); ok {
			block.FactsCaption = caption + " · filtered window"
		}
	}
	return block, nil
}

// pptxMeasureUnits are the unit suffixes of the CSV's measure keys.
var pptxMeasureUnits = map[string]string{"ms": "ms", "pct": "%", "kbps": "KB/s", "mb": "MB", "bytes": "bytes", "seconds": "s", "s": "s"}

// pptxMeasureWords are measure-key words read differently in a label.
var pptxMeasureWords = map[string]string{"avg": "average", "tps": "TPS", "vusers": "VUsers", "id": "ID", "url": "URL", "sla": "SLA", "http": "HTTP", "p95": "P95", "p50": "P50", "p90": "P90", "p99": "P99", "rps": "RPS", "cpu": "CPU", "gc": "GC", "io": "I/O", "dns": "DNS", "tls": "TLS", "ttfb": "TTFB"}

// pptxMeasureLabels are measure keys whose unit is not their last word:
// a release trend's error_pct_trend is a change in points of the error rate.
// The release trend's trajectory runs from the release's first run to its
// last, so its labels say so beside the vs-prior-run Change column.
var pptxMeasureLabels = map[string]string{
	"avg_response_trend_pct":    "Average response trend across the release (%)",
	"error_pct_trend":           "Error rate trend across the release (pts)",
	"kpi_breakdown_group":       "KPI scorecard breakdown by group",
	"kpi_breakdown_transaction": "KPI scorecard breakdown by transaction",
	"throughput_per_s":          "Throughput (/s)",
}

// pptxMeasureLabel is a CSV measure key as a label: "avg_ms" reads
// "Average (ms)", "error_pct" "Error (%)", "expected_count" "Expected count".
func pptxMeasureLabel(metric string) string {
	if label, ok := pptxMeasureLabels[strings.TrimSpace(metric)]; ok {
		return label
	}
	var words []string
	for _, word := range strings.FieldsFunc(strings.TrimSpace(metric), func(r rune) bool { return r == '_' || r == '-' }) {
		for index, part := range pptxCamelWords(word) {
			if index > 0 {
				part = strings.ToLower(part)
			}
			words = append(words, part)
		}
	}
	if len(words) == 0 {
		return metric
	}
	unit := ""
	if len(words) > 1 {
		if suffix, ok := pptxMeasureUnits[strings.ToLower(words[len(words)-1])]; ok {
			unit, words = suffix, words[:len(words)-1]
		}
	}
	for index, word := range words {
		lower := strings.ToLower(word)
		if replacement, ok := pptxMeasureWords[lower]; ok {
			words[index] = replacement
		}
	}
	label := strings.Join(words, " ")
	if first, size := utf8.DecodeRuneInString(label); first != utf8.RuneError {
		label = strings.ToUpper(string(first)) + label[size:]
	}
	if unit != "" {
		label += " (" + unit + ")"
	}
	return label
}

// pptxValueText is a CSV value for a slide: a fractional number with at
// most a decimal or two (the dashboard's rate rule) and a long whole number
// grouped; any other value as written.
func pptxValueText(value string) string {
	trimmed := strings.TrimSpace(value)
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		return value
	}
	if strings.ContainsAny(trimmed, ".eE") {
		return formatReportThroughput(parsed)
	}
	if digits := strings.TrimPrefix(trimmed, "-"); len(digits) >= 5 {
		return strings.TrimSuffix(trimmed, digits) + groupThousands(digits)
	}
	return value
}

// pptxCapturedBlock is a captured snapshot as a block.
func pptxCapturedBlock(content pptxCapturedContent) pptxBlock {
	snap := content.Snapshot
	block := pptxBlock{Title: content.Title, Eyebrow: "DASHBOARD VIEW", Subtitle: strings.TrimSpace(snap.Scope), Scope: content.Provenance, Notes: append([]string(nil), content.Notes...), Facts: snap.Facts}
	for _, figure := range snap.Figures {
		block.Figures = append(block.Figures, figure.Document)
		block.FigureIDs = append(block.FigureIDs, figure.ID)
	}
	for _, table := range snap.Tables {
		converted := pptxTable{FigureID: table.FigureID, Caption: table.Caption, Captured: true, Pack: table.FigureID != ""}
		for _, column := range table.Columns {
			converted.Columns = append(converted.Columns, column.Label)
			converted.Numeric = append(converted.Numeric, column.Numeric)
		}
		converted.Rows = table.Rows
		block.Tables = append(block.Tables, converted)
	}
	// The snapshot's own notes travel with the block note in the speaker
	// notes; facts shown beside a figure or table travel there too. Both
	// are the KEY POINTS beside the block's first slide: the facts first,
	// in their tones, then the notes.
	block.Notes = append(block.Notes, snap.Notes...)
	if len(block.Figures)+len(block.Tables) > 0 {
		for _, fact := range snap.Facts {
			block.Notes = append(block.Notes, fact.Label+": "+fact.Value)
			block.Points = append(block.Points, pptxPoint{Label: fact.Label, Text: fact.Value, Tone: fact.Tone})
		}
		block.Facts = nil
	}
	for _, note := range snap.Notes {
		if note = strings.TrimSpace(note); note != "" {
			block.Points = append(block.Points, pptxPoint{Text: note})
		}
	}
	return block
}

// pptxTableRestSentence says where a cut table's remaining rows are: a
// server section's rows are its CSV rows; a captured snapshot's are in no
// export, so the sentence only says they are not shown.
func pptxTableRestSentence(table pptxTable, rest int) string {
	one, many := "row", "rows"
	if table.RowNoun != "" && table.RowsNoun != "" {
		one, many = table.RowNoun, table.RowsNoun
	}
	what := pptxCount(rest, "more "+one, "more "+many)
	if table.Captured {
		label := "this captured table"
		if caption := strings.TrimSpace(table.Caption); caption != "" {
			label = "the captured table " + strconv.Quote(caption)
		}
		return fmt.Sprintf("%s of %s %s not shown in the deck.", what, label, pptxIsAre(rest))
	}
	return fmt.Sprintf("%s %s in the CSV export.", what, pptxIsAre(rest))
}

// pptxMinPackedFigureH is the least height a figure keeps when a short
// table shares its slide.
const pptxMinPackedFigureH = 180.0

// pptxSlidesForBlock cuts a block into slides: its stat cards, its figures
// (a server section's two a slide), its finding cards, then its tables at
// up to pptxTableRowsPerSlide rows a slide, shared evenly — a short server
// table joins the cards, the tables or the single figure before it when
// there is room — else its text. Only the first slide carries the block's
// speaker notes and the KEY POINTS card; a section's caveats join the card when
// they fit, and are NOTES slides of their own otherwise, as many as they
// need.
func pptxSlidesForBlock(block pptxBlock) []pptxSlide {
	var slides []pptxSlide
	next := func() pptxSlide {
		slide := pptxSlide{Eyebrow: block.Eyebrow, Title: block.Title, Subtitle: block.Subtitle, Scope: block.Scope}
		if len(slides) == 0 {
			slide.Notes = append([]string(nil), block.Notes...)
		} else {
			slide.Title += " (continued)"
		}
		return slide
	}
	// notesSlides lays caveats out on NOTES slides, as many to a slide as
	// the card shows whole (measured as linesCard lays them out), so none
	// is dropped. A caveat too long for a card of its own is drawn
	// shortened and kept whole in that slide's speaker notes.
	notesSlides := func(lines []string) {
		for start := 0; start < len(lines); {
			end := start + 1
			for end < len(lines) && pptxLinesCardFits("NOTES", lines[start:end+1]) {
				end++
			}
			slide := next()
			slide.LinesHeading = "NOTES"
			slide.Lines = lines[start:end]
			if end == start+1 && !pptxLinesCardFits("NOTES", slide.Lines) {
				slide.Notes = append(slide.Notes, lines[start])
			}
			slides = append(slides, slide)
			start = end
		}
	}
	// The first slide has a KEY POINTS card when the block has points or
	// caveats; its content is laid out narrower.
	panel := len(block.Points)+len(block.Lines) > 0
	contentWidth := func() float64 {
		if len(slides) == 0 && panel {
			return pptxMainW
		}
		return pptxFullW
	}
	if len(block.Facts) > 0 {
		slide := next()
		slide.Facts = block.Facts[:min(len(block.Facts), pptxMaxFacts)]
		slide.FactsCaption = block.FactsCaption
		slides = append(slides, slide)
	}
	emitTable := func(table pptxTable) {
		var dropped string
		if extra := len(table.Columns) - pptxMaxTableColumns; extra > 0 {
			table.Columns, table.Numeric = table.Columns[:pptxMaxTableColumns], table.Numeric[:min(len(table.Numeric), pptxMaxTableColumns)]
			dropped = fmt.Sprintf(" %s beyond the first %d %s not shown.", pptxCount(extra, "column", "columns"), pptxMaxTableColumns, pptxIsAre(extra))
		}
		rows := table.Rows
		// A short table shares the previous slide when it fits
		// under that slide's cards, tables or single figure.
		if table.Pack && len(rows) <= pptxTableRowsPerSlide && len(slides) > 0 {
			last := &slides[len(slides)-1]
			width := pptxFullW
			if len(slides) == 1 && panel {
				width = pptxMainW
			}
			plain := len(last.Findings) == 0 && len(last.Lines) == 0
			underCards := plain && last.Figure == nil && (last.Table != nil || len(last.Facts) > 0) &&
				pptxSlideStackHeight(*last, width)+pptxPackedTableHeight(&table) <= pptxContentBotPt-pptxContentTopPt
			underFigure := plain && last.Figure != nil && last.Figure2 == nil && last.Table == nil && len(last.Stack) == 0 && len(last.Facts) == 0 &&
				pptxPackedTableHeight(&table)+pptxMinPackedFigureH <= pptxContentBotPt-pptxContentTopPt
			if underCards || underFigure {
				packed := table
				if last.Table == nil && len(last.Facts) == 0 {
					last.Table = &packed
				} else {
					last.Stack = append(last.Stack, &packed)
				}
				if dropped != "" {
					last.Scope = strings.TrimSpace(last.Scope + dropped)
				}
				return
			}
		}
		// A table cut over several slides shares its rows evenly (15 rows
		// read 8 + 7, not 12 + 3), up to the slide cap.
		perSlide := pptxTableRowsPerSlide
		if needed := (len(rows) + perSlide - 1) / perSlide; needed > 1 && needed <= pptxMaxTableSlidesPerTable {
			perSlide = (len(rows) + needed - 1) / needed
		}
		tableSlides := 0
		for start := 0; start < len(rows) || start == 0; start += perSlide {
			if tableSlides == pptxMaxTableSlidesPerTable {
				// start > 0 here: the cap is per table, so a table that is
				// cut always has rows left.
				last := &slides[len(slides)-1]
				last.Scope = strings.TrimSpace(last.Scope + " " + pptxTableRestSentence(table, len(rows)-start))
				break
			}
			end := min(start+perSlide, len(rows))
			part := table
			part.Rows = rows[start:end]
			if table.Tones != nil {
				part.Tones = table.Tones[min(start, len(table.Tones)):min(end, len(table.Tones))]
			}
			if table.NumericCells != nil {
				// Each row keeps its own cell alignment.
				part.NumericCells = table.NumericCells[min(start, len(table.NumericCells)):min(end, len(table.NumericCells))]
			}
			slide := next()
			slide.Table = &part
			if dropped != "" && tableSlides == 0 {
				slide.Scope = strings.TrimSpace(slide.Scope + dropped)
			}
			slides = append(slides, slide)
			tableSlides++
			if len(rows) == 0 {
				break
			}
		}
	}
	pairedTables := make([]bool, len(block.Tables))
	for index := 0; index < len(block.Figures); index++ {
		slide := next()
		slide.Figure = &block.Figures[index]
		if block.Server && index+1 < len(block.Figures) {
			index++
			slide.Figure2 = &block.Figures[index]
		}
		slides = append(slides, slide)
		if !block.Server && index < len(block.FigureIDs) && block.FigureIDs[index] != "" {
			figID := block.FigureIDs[index]
			for tIdx, table := range block.Tables {
				if !pairedTables[tIdx] && table.FigureID == figID {
					pairedTables[tIdx] = true
					emitTable(table)
				}
			}
		}
	}
	// A card shows what fits; a finding's notes go with the slide it is on.
	addFindings := func(slide *pptxSlide, findings []pptxFinding) {
		slide.Findings = findings
		for _, finding := range findings {
			slide.Notes = append(slide.Notes, finding.Notes...)
		}
	}
	start := 0
	if len(slides) == 1 && slides[0].Figure == nil && len(block.Findings) > 0 {
		// One row of short findings fits under one row of stat cards (a figure
		// slide has no room for them).
		width := contentWidth()
		if panel {
			width = pptxMainW
		}
		if len(slides[0].Facts) <= pptxStatColumns(len(slides[0].Facts), width) {
			row := block.Findings[:min(len(block.Findings), pptxFindingColumns(width))]
			room := pptxContentBotPt - pptxContentTopPt - pptxSlideCardsHeight(slides[0], width) - pptxStackGap
			// Texts that need more room get slides of their own.
			if _, needed := pptxFindingRows(row, width, 1e6); needed[0] <= room {
				start = len(row)
				addFindings(&slides[0], row)
			}
		}
	}
	for start < len(block.Findings) {
		perSlide := pptxFindingsPerSlide(block.Findings[start:], contentWidth())
		slide := next()
		addFindings(&slide, block.Findings[start:min(start+perSlide, len(block.Findings))])
		slides = append(slides, slide)
		start += perSlide
	}
	for tIdx, table := range block.Tables {
		if pairedTables[tIdx] {
			continue
		}
		if table.FigureID != "" {
			table.Pack = false
		}
		emitTable(table)
	}
	if len(slides) == 0 {
		switch {
		case len(block.Lines) > 0 && len(block.Points) == 0:
			notesSlides(block.Lines)
			return slides
		case len(block.Lines)+len(block.Points) == 0:
			slide := next()
			slide.Lines = []string{"This block has nothing to show for the run."}
			return append(slides, slide)
		}
		// Only KEY POINTS and caveats: one card, measured as linesCard lays
		// it out, the section's short caveats first (they are its message,
		// as "no prior run to compare against"), then as many points as
		// fit; the points past the card are in the speaker notes, counted.
		// Caveats too long or too many for the card are NOTES slides. A
		// point too long for the card even alone goes to the speaker notes
		// by itself; the points after it still fill the card.
		var points, long []string
		for _, point := range block.Points {
			text := pptxPointText(point)
			if !pptxLinesCardFits("KEY POINTS", []string{text}) {
				long = append(long, text)
				continue
			}
			points = append(points, text)
		}
		card := func(lead []string) (lines []string, rest []string) {
			for keep := len(points); keep >= 0; keep-- {
				lines = append(append([]string(nil), lead...), points[:keep]...)
				if left := len(points) - keep + len(long); left > 0 {
					lines = append(lines, pptxCount(left, "more key point is", "more key points are")+" in the speaker notes.")
				}
				if pptxLinesCardFits("KEY POINTS", lines) {
					return lines, append(append([]string(nil), long...), points[keep:]...)
				}
			}
			return nil, nil
		}
		var caveats []pptxPoint
		for _, line := range block.Lines {
			caveats = append(caveats, pptxPoint{Text: line})
		}
		if pptxCaveatsFitWhole(caveats) {
			if lines, rest := card(block.Lines); lines != nil {
				slide := next()
				slide.LinesHeading = "KEY POINTS"
				slide.Lines = lines
				slide.Notes = pptxNotesWithOverflow(slide.Notes, rest)
				return append(slides, slide)
			}
		}
		slide := next()
		slide.LinesHeading = "KEY POINTS"
		lines, rest := card(nil)
		if lines == nil {
			// Not even the count fits (it always does): the notes hold all.
			rest = append(append([]string(nil), long...), points...)
			lines = []string{pptxCount(len(rest), "key point is", "key points are") + " in the speaker notes."}
		}
		slide.Lines = lines
		slide.Notes = pptxNotesWithOverflow(slide.Notes, rest)
		slides = append(slides, slide)
		notesSlides(block.Lines)
		return slides
	}
	// A section's notes are its caveats (selection not applied, a sample
	// read, a read failure): they join the first slide's KEY POINTS when
	// everything fits there, and otherwise follow its figures and tables on
	// NOTES slides of their own rather than being dropped.
	var caveats []pptxPoint
	for _, line := range block.Lines {
		caveats = append(caveats, pptxPoint{Text: line})
	}
	combined := append(append([]pptxPoint(nil), block.Points...), caveats...)
	if pptxKeyPointsFit(combined) == len(combined) && pptxCaveatsFitWhole(caveats) {
		slides[0].Points = combined
		return slides
	}
	slides[0].Points, slides[0].PointsMore = pptxKeyPointsFor(block.Points)
	if block.Server && slides[0].PointsMore > 0 {
		// A server section's points are in no other part of the deck: the
		// ones the card leaves out are the first slide's speaker notes.
		var rest []string
		for _, point := range block.Points[len(slides[0].Points):] {
			rest = append(rest, pptxPointText(point))
		}
		slides[0].Notes = pptxNotesWithOverflow(slides[0].Notes, rest)
	}
	notesSlides(block.Lines)
	return slides
}

// pptxOverflowHeading leads the key points a slide leaves to its speaker
// notes, so they do not read as more items of a list the notes end with.
const pptxOverflowHeading = "Key points not on the slide:"

// pptxNotesWithOverflow is notes followed by the key points the slide
// leaves out, under pptxOverflowHeading (nothing is added for none).
func pptxNotesWithOverflow(notes, rest []string) []string {
	if len(rest) == 0 {
		return notes
	}
	return append(append(notes, pptxOverflowHeading), rest...)
}

// pptxKeyPointsFor is as many points as the KEY POINTS card holds, with
// the count of those left out (each is in the speaker notes).
func pptxKeyPointsFor(points []pptxPoint) ([]pptxPoint, int) {
	fit := pptxKeyPointsFit(points)
	if fit == len(points) {
		return points, 0
	}
	fit = pptxKeyPointsFitWithMore(points)
	return points[:fit], len(points) - fit
}

// pptxCaveatsFitWhole says no caveat would be cut short in the card: a
// caveat is read whole or on the notes slide.
func pptxCaveatsFitWhole(caveats []pptxPoint) bool {
	for _, caveat := range caveats {
		if utf8.RuneCountInString(caveat.Text) > pptxPointMaxRunes {
			return false
		}
	}
	return true
}

// ---- package -------------------------------------------------------------------

// pptxText is text made safe for a PresentationML run: characters XML 1.0
// cannot hold are dropped, line breaks become spaces, and it is escaped.
func pptxText(value string) string {
	value = strings.ToValidUTF8(value, "")
	value = strings.Map(func(r rune) rune {
		switch r {
		case '\t', '\n', '\r':
			return ' '
		}
		if r < 0x20 || (r >= 0xFFFE && r <= 0xFFFF) || (r >= 0xD800 && r <= 0xDFFF) {
			return -1
		}
		return r
	}, sanitizeDOCXText(value))
	var out bytes.Buffer
	_ = xml.EscapeText(&out, []byte(value))
	return out.String()
}

func pptxTruncate(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit-1]) + "…"
}

const (
	pptxNamespaces = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"`
	pptxXMLHeader  = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
	pptxRelNS      = `http://schemas.openxmlformats.org/officeDocument/2006/relationships/`
	pptxGroupProps = `<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>`
)

// pptxPart is one file of the package.
type pptxPart struct {
	name string
	body []byte
}

// writePPTXPackage writes the slides as a .pptx package.
func writePPTXPackage(writer io.Writer, title string, slides []pptxSlide) error {
	parts := []pptxPart{
		{"docProps/core.xml", []byte(buildDOCXCoreProperties(title))},
		{"docProps/app.xml", []byte(pptxAppPropertiesXML)},
		{"ppt/slideMasters/slideMaster1.xml", []byte(pptxSlideMasterXML)},
		{"ppt/slideMasters/_rels/slideMaster1.xml.rels", []byte(pptxRelationships([][3]string{{"rId1", "slideLayout", "../slideLayouts/slideLayout1.xml"}, {"rId2", "theme", "../theme/theme1.xml"}}))},
		{"ppt/slideLayouts/slideLayout1.xml", []byte(pptxSlideLayoutXML)},
		{"ppt/slideLayouts/_rels/slideLayout1.xml.rels", []byte(pptxRelationships([][3]string{{"rId1", "slideMaster", "../slideMasters/slideMaster1.xml"}}))},
		{"ppt/notesMasters/notesMaster1.xml", []byte(pptxNotesMasterXML)},
		{"ppt/notesMasters/_rels/notesMaster1.xml.rels", []byte(pptxRelationships([][3]string{{"rId1", "theme", "../theme/theme2.xml"}}))},
		{"ppt/theme/theme1.xml", []byte(pptxThemeXML)},
		{"ppt/theme/theme2.xml", []byte(pptxThemeXML)},
		{"ppt/presProps.xml", []byte(pptxXMLHeader + `<p:presentationPr ` + pptxNamespaces + `/>`)},
		{"ppt/viewProps.xml", []byte(pptxXMLHeader + `<p:viewPr ` + pptxNamespaces + `/>`)},
		{"ppt/tableStyles.xml", []byte(pptxXMLHeader + `<a:tblStyleLst xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" def="{5C22544A-7EE6-4342-B048-85BDC9FD1C3A}"/>`)},
	}
	presentationRels := [][3]string{
		{"rId1", "slideMaster", "slideMasters/slideMaster1.xml"},
		{"rId2", "notesMaster", "notesMasters/notesMaster1.xml"},
		{"rId3", "theme", "theme/theme1.xml"},
		{"rId4", "presProps", "presProps.xml"},
		{"rId5", "viewProps", "viewProps.xml"},
		{"rId6", "tableStyles", "tableStyles.xml"},
	}
	var slideIDs strings.Builder
	images := 0
	var types strings.Builder
	for index, slide := range slides {
		number := index + 1
		relID := "rId" + strconv.Itoa(10+index)
		presentationRels = append(presentationRels, [3]string{relID, "slide", "slides/slide" + strconv.Itoa(number) + ".xml"})
		fmt.Fprintf(&slideIDs, `<p:sldId id="%d" r:id="%s"/>`, 256+index, relID)
		rels := [][3]string{{"rId1", "slideLayout", "../slideLayouts/slideLayout1.xml"}}
		imageRel := ""
		if slide.Figure != nil {
			images++
			imageRel = "rId2"
			name := "image" + strconv.Itoa(images) + ".png"
			rels = append(rels, [3]string{imageRel, "image", "../media/" + name})
			parts = append(parts, pptxPart{"ppt/media/" + name, slide.Figure.PNG})
			if slide.Figure2 != nil {
				// The second figure is rId4 (rId3 is the notes).
				images++
				name := "image" + strconv.Itoa(images) + ".png"
				rels = append(rels, [3]string{"rId4", "image", "../media/" + name})
				parts = append(parts, pptxPart{"ppt/media/" + name, slide.Figure2.PNG})
			}
		}
		if len(slide.Notes) > 0 {
			notesName := "notesSlide" + strconv.Itoa(number) + ".xml"
			rels = append(rels, [3]string{"rId3", "notesSlide", "../notesSlides/" + notesName})
			parts = append(parts,
				pptxPart{"ppt/notesSlides/" + notesName, []byte(pptxNotesSlideXML(slide.Notes))},
				pptxPart{"ppt/notesSlides/_rels/" + notesName + ".rels", []byte(pptxRelationships([][3]string{{"rId1", "notesMaster", "../notesMasters/notesMaster1.xml"}, {"rId2", "slide", "../slides/slide" + strconv.Itoa(number) + ".xml"}}))},
			)
			fmt.Fprintf(&types, `<Override PartName="/ppt/notesSlides/%s" ContentType="application/vnd.openxmlformats-officedocument.presentationml.notesSlide+xml"/>`, notesName)
		}
		parts = append(parts,
			pptxPart{"ppt/slides/slide" + strconv.Itoa(number) + ".xml", []byte(pptxSlideXML(slide, imageRel, number))},
			pptxPart{"ppt/slides/_rels/slide" + strconv.Itoa(number) + ".xml.rels", []byte(pptxRelationships(rels))},
		)
		fmt.Fprintf(&types, `<Override PartName="/ppt/slides/slide%d.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`, number)
	}
	presentation := pptxXMLHeader + `<p:presentation ` + pptxNamespaces + ` saveSubsetFonts="1">` +
		`<p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst>` +
		`<p:notesMasterIdLst><p:notesMasterId r:id="rId2"/></p:notesMasterIdLst>` +
		`<p:sldIdLst>` + slideIDs.String() + `</p:sldIdLst>` +
		fmt.Sprintf(`<p:sldSz cx="%d" cy="%d"/><p:notesSz cx="6858000" cy="9144000"/>`, pptxSlideWidth, pptxSlideHeight) +
		`</p:presentation>`
	parts = append(parts,
		pptxPart{"ppt/presentation.xml", []byte(presentation)},
		pptxPart{"ppt/_rels/presentation.xml.rels", []byte(pptxRelationships(presentationRels))},
	)
	contentTypes := pptxXMLHeader + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Default Extension="png" ContentType="image/png"/>` +
		`<Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/>` +
		`<Override PartName="/ppt/slideMasters/slideMaster1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideMaster+xml"/>` +
		`<Override PartName="/ppt/slideLayouts/slideLayout1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideLayout+xml"/>` +
		`<Override PartName="/ppt/notesMasters/notesMaster1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.notesMaster+xml"/>` +
		`<Override PartName="/ppt/theme/theme1.xml" ContentType="application/vnd.openxmlformats-officedocument.theme+xml"/>` +
		`<Override PartName="/ppt/theme/theme2.xml" ContentType="application/vnd.openxmlformats-officedocument.theme+xml"/>` +
		`<Override PartName="/ppt/presProps.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presProps+xml"/>` +
		`<Override PartName="/ppt/viewProps.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.viewProps+xml"/>` +
		`<Override PartName="/ppt/tableStyles.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.tableStyles+xml"/>` +
		`<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>` +
		`<Override PartName="/docProps/app.xml" ContentType="application/vnd.openxmlformats-officedocument.extended-properties+xml"/>` +
		types.String() + `</Types>`
	packageRels := pptxXMLHeader + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>` +
		`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/extended-properties" Target="docProps/app.xml"/>` +
		`</Relationships>`
	parts = append([]pptxPart{{"[Content_Types].xml", []byte(contentTypes)}, {"_rels/.rels", []byte(packageRels)}}, parts...)

	archive := zip.NewWriter(writer)
	for _, part := range parts {
		header := &zip.FileHeader{Name: part.name, Method: zip.Deflate}
		header.Modified = time.Date(1980, time.January, 1, 0, 0, 0, 0, time.UTC)
		entry, err := archive.CreateHeader(header)
		if err != nil {
			_ = archive.Close()
			return fmt.Errorf("create PPTX part %q: %w", part.name, err)
		}
		if _, err := entry.Write(part.body); err != nil {
			_ = archive.Close()
			return fmt.Errorf("write PPTX part %q: %w", part.name, err)
		}
	}
	if err := archive.Close(); err != nil {
		return fmt.Errorf("finalize PPTX package: %w", err)
	}
	return nil
}

// pptxRelationships is a relationships part: id, type (under the office
// relationships namespace) and target.
func pptxRelationships(rels [][3]string) string {
	var body strings.Builder
	body.WriteString(pptxXMLHeader + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for _, rel := range rels {
		fmt.Fprintf(&body, `<Relationship Id="%s" Type="%s%s" Target="%s"/>`, rel[0], pptxRelNS, rel[1], rel[2])
	}
	body.WriteString(`</Relationships>`)
	return body.String()
}

// pptxNotesSlideXML is a slide's speaker notes.
func pptxNotesSlideXML(notes []string) string {
	var paragraphs strings.Builder
	for _, note := range notes {
		for _, line := range strings.Split(note, "\n") {
			paragraphs.WriteString(`<a:p><a:r><a:rPr lang="en-US" dirty="0"/><a:t>` + pptxText(line) + `</a:t></a:r></a:p>`)
		}
	}
	return pptxXMLHeader + `<p:notes ` + pptxNamespaces + `><p:cSld><p:spTree>` + pptxGroupProps +
		`<p:sp><p:nvSpPr><p:cNvPr id="2" name="Slide Image Placeholder 1"/><p:cNvSpPr><a:spLocks noGrp="1" noRot="1" noChangeAspect="1"/></p:cNvSpPr><p:nvPr><p:ph type="sldImg"/></p:nvPr></p:nvSpPr><p:spPr/></p:sp>` +
		`<p:sp><p:nvSpPr><p:cNvPr id="3" name="Notes Placeholder 2"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph type="body" idx="1"/></p:nvPr></p:nvSpPr><p:spPr/><p:txBody><a:bodyPr/><a:lstStyle/>` + paragraphs.String() + `</p:txBody></p:sp>` +
		`</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:notes>`
}

const pptxClrMap = `<p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/>`

const pptxSlideMasterXML = pptxXMLHeader + `<p:sldMaster ` + pptxNamespaces + `><p:cSld><p:bg><p:bgRef idx="1001"><a:schemeClr val="bg1"/></p:bgRef></p:bg><p:spTree>` + pptxGroupProps + `</p:spTree></p:cSld>` + pptxClrMap +
	`<p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst>` +
	`<p:txStyles><p:titleStyle><a:lvl1pPr><a:defRPr sz="2800"/></a:lvl1pPr></p:titleStyle><p:bodyStyle><a:lvl1pPr><a:defRPr sz="1800"/></a:lvl1pPr></p:bodyStyle><p:otherStyle><a:lvl1pPr><a:defRPr sz="1800"/></a:lvl1pPr></p:otherStyle></p:txStyles></p:sldMaster>`

const pptxSlideLayoutXML = pptxXMLHeader + `<p:sldLayout ` + pptxNamespaces + ` type="blank" preserve="1"><p:cSld name="Blank"><p:spTree>` + pptxGroupProps + `</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sldLayout>`

const pptxNotesMasterXML = pptxXMLHeader + `<p:notesMaster ` + pptxNamespaces + `><p:cSld><p:bg><p:bgRef idx="1001"><a:schemeClr val="bg1"/></p:bgRef></p:bg><p:spTree>` + pptxGroupProps +
	`<p:sp><p:nvSpPr><p:cNvPr id="2" name="Slide Image Placeholder 1"/><p:cNvSpPr><a:spLocks noGrp="1" noRot="1" noChangeAspect="1"/></p:cNvSpPr><p:nvPr><p:ph type="sldImg" idx="2"/></p:nvPr></p:nvSpPr><p:spPr><a:xfrm><a:off x="381000" y="685800"/><a:ext cx="6096000" cy="3429000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:noFill/><a:ln w="12700"><a:solidFill><a:prstClr val="black"/></a:solidFill></a:ln></p:spPr></p:sp>` +
	`<p:sp><p:nvSpPr><p:cNvPr id="3" name="Notes Placeholder 2"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph type="body" sz="quarter" idx="3"/></p:nvPr></p:nvSpPr><p:spPr><a:xfrm><a:off x="685800" y="4343400"/><a:ext cx="5486400" cy="4114800"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr><p:txBody><a:bodyPr vert="horz" lIns="91440" tIns="45720" rIns="91440" bIns="45720" rtlCol="0"/><a:lstStyle/><a:p><a:endParaRPr lang="en-US"/></a:p></p:txBody></p:sp>` +
	`</p:spTree></p:cSld>` + pptxClrMap +
	`<p:notesStyle><a:lvl1pPr marL="0" algn="l"><a:defRPr sz="1200"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:latin typeface="+mn-lt"/></a:defRPr></a:lvl1pPr></p:notesStyle></p:notesMaster>`

const pptxThemeXML = pptxXMLHeader + `<a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" name="APEX Load"><a:themeElements>` +
	`<a:clrScheme name="APEX Load"><a:dk1><a:srgbClr val="0F172A"/></a:dk1><a:lt1><a:srgbClr val="FFFFFF"/></a:lt1><a:dk2><a:srgbClr val="00388F"/></a:dk2><a:lt2><a:srgbClr val="F3F4F6"/></a:lt2>` +
	`<a:accent1><a:srgbClr val="009FDB"/></a:accent1><a:accent2><a:srgbClr val="B45309"/></a:accent2><a:accent3><a:srgbClr val="2563EB"/></a:accent3><a:accent4><a:srgbClr val="7C3AED"/></a:accent4><a:accent5><a:srgbClr val="DB2777"/></a:accent5><a:accent6><a:srgbClr val="64748B"/></a:accent6>` +
	`<a:hlink><a:srgbClr val="0F766E"/></a:hlink><a:folHlink><a:srgbClr val="5B6875"/></a:folHlink></a:clrScheme>` +
	`<a:fontScheme name="APEX Load"><a:majorFont><a:latin typeface="Calibri"/><a:ea typeface=""/><a:cs typeface=""/></a:majorFont><a:minorFont><a:latin typeface="Calibri"/><a:ea typeface=""/><a:cs typeface=""/></a:minorFont></a:fontScheme>` +
	`<a:fmtScheme name="APEX Load"><a:fillStyleLst><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:fillStyleLst>` +
	`<a:lnStyleLst><a:ln w="9525"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:ln><a:ln w="12700"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:ln><a:ln w="19050"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:ln></a:lnStyleLst>` +
	`<a:effectStyleLst><a:effectStyle><a:effectLst/></a:effectStyle><a:effectStyle><a:effectLst/></a:effectStyle><a:effectStyle><a:effectLst/></a:effectStyle></a:effectStyleLst>` +
	`<a:bgFillStyleLst><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:bgFillStyleLst></a:fmtScheme>` +
	`</a:themeElements><a:objectDefaults/><a:extraClrSchemeLst/></a:theme>`

const pptxAppPropertiesXML = pptxXMLHeader + `<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties" xmlns:vt="http://schemas.openxmlformats.org/officeDocument/2006/docPropsVTypes"><Application>APEX Load</Application><AppVersion>1.0</AppVersion></Properties>`
