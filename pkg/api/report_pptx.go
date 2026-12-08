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
)

// PowerPoint export (export track EX6.3): a hand-written PresentationML
// package, as writeReportDOCXPackage writes Word, with no new dependency. It
// lays out the same document the other formats render: a title slide (run,
// verdict, prepared by, generated time with its zone named), then each block
// in definition order — a captured block from its validated snapshot (facts,
// tables, re-encoded PNG figures), a server block from its server charts
// (rasterizeReportCharts) and its table (a timeline, load-impact or latency
// section's own table; any other section's CSV rows, labelled and
// formatted), with the section's notes on a slide after them — and a
// closing slide that names the blocks not captured for the run. A block's
// note is its first slide's speaker notes.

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
	// pptxMaxFacts is the tile grid's size (the snapshot cap).
	pptxMaxFacts = 24
	// pptxMaxLines bounds a text slide's bullets.
	pptxMaxLines = 14

	pptxSlideWidth  = 12192000
	pptxSlideHeight = 6858000
	pptxMarginX     = 457200
	pptxContentTop  = 1463040
	pptxContentW    = pptxSlideWidth - 2*pptxMarginX
	pptxContentH    = 6583680 - pptxContentTop
	pptxTableRowH   = 370840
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
	Caption string
	Columns []string
	Numeric []bool
	Rows    [][]string
	// Captured marks a captured snapshot's table, whose rows are in no
	// export; a server section's table rows are its CSV rows.
	Captured bool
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
	Title   string
	Scope   string
	Notes   []string
	Figures []reportDocumentChart
	Tables  []pptxTable
	Facts   []SnapshotFact
	Lines   []string
}

// pptxSlide is one slide's content.
type pptxSlide struct {
	Title   string
	Scope   string
	Notes   []string
	Figure  *reportDocumentChart
	Table   *pptxTable
	Facts   []SnapshotFact
	Lines   []string
	Lead    []string // title slide lines
	IsTitle bool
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
	lead := []string{
		profile.Label + " report",
		"Verdict: " + firstNonEmptyReportText(data.Verdict.Status, "Not assessed"),
	}
	if explanation := strings.TrimSpace(data.Verdict.Explanation); explanation != "" {
		lead = append(lead, explanation)
	}
	preparedBy := ""
	if data.Annotations != nil {
		preparedBy = strings.TrimSpace(data.Annotations.PreparedBy)
	}
	lead = append(lead, "Prepared by: "+firstNonEmptyReportText(preparedBy, "Not recorded"), "Generated "+formatReportDateTimeIn(data.GeneratedAt, location))
	if note := data.TimeZoneNote(); note != "" {
		lead = append(lead, note)
	}
	slides := []pptxSlide{{IsTitle: true, Title: reportRunName(report), Lead: lead}}

	sections, notCaptured := reportApplicableSections(profile, &data)
	for _, section := range sections {
		block, err := pptxBlockForSection(section, report, profile, &data)
		if err != nil {
			return nil, nil, err
		}
		slides = append(slides, pptxSlidesForBlock(block)...)
	}
	slides = append(slides, pptxNotCapturedSlides(notCaptured)...)
	return slides, notCaptured, nil
}

// pptxNotCapturedSlides lists the blocks not captured, pptxMaxLines a
// slide, continuing on as many slides as the list needs.
func pptxNotCapturedSlides(labels []string) []pptxSlide {
	var slides []pptxSlide
	for start := 0; start < len(labels); start += pptxMaxLines {
		slide := pptxSlide{Title: "Not captured for this run", Scope: "These blocks have no rendering for this run, or the run produced nothing for them.", Lines: labels[start:min(start+pptxMaxLines, len(labels))]}
		if start > 0 {
			slide.Title += " (continued)"
		}
		slides = append(slides, slide)
	}
	return slides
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
	block := pptxBlock{Title: section.Label, Scope: "Rendered by the server from the run archive."}
	if plan != nil {
		block.Notes = append(block.Notes, plan.Overrides[section.ID].Notes...)
	}
	charts, err := rasterizeReportCharts(reportSectionChartSpecs(section.ID, report, plan))
	if err != nil {
		return pptxBlock{}, err
	}
	block.Figures = charts
	// A timeline, load-impact or latency section lays out the table its
	// other formats print (labelled, pivoted, formatted), with its caveats.
	if section.Applies != nil {
		if view, ok := reportSeriesSectionViewFor(section.ID, data, plan); ok {
			block.Scope += " " + view.Window
			block.Lines = append(block.Lines, view.Notes...)
			if view.Absent != "" {
				block.Lines = append(block.Lines, view.Absent)
				block.Figures = nil
				return block, nil
			}
			if len(view.Rows) > 0 {
				table := pptxTable{Columns: view.Columns, Numeric: make([]bool, len(view.Columns))}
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
	var rows [][3]string
	keyed := false
	if section.CSV != nil {
		err := section.CSV(data, func(_, key, metric, value string) error {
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
			keyed = keyed || strings.TrimSpace(key) != ""
			rows = append(rows, [3]string{key, pptxMeasureLabel(metric), pptxValueText(value)})
			return nil
		})
		if err != nil {
			return pptxBlock{}, err
		}
	}
	if window != "" {
		block.Scope += " " + window
	}
	if len(rows) > 0 {
		// The CSV's long rows, labelled and formatted: the item column only
		// when some row names an item.
		table := pptxTable{Columns: []string{"Measure", "Value"}, Numeric: []bool{false, true}}
		if keyed {
			table = pptxTable{Columns: []string{"Item", "Measure", "Value"}, Numeric: []bool{false, false, true}}
		}
		for _, row := range rows {
			if keyed {
				table.Rows = append(table.Rows, []string{row[0], row[1], row[2]})
			} else {
				table.Rows = append(table.Rows, []string{row[1], row[2]})
			}
		}
		block.Tables = []pptxTable{table}
	}
	return block, nil
}

// pptxMeasureUnits are the unit suffixes of the CSV's measure keys.
var pptxMeasureUnits = map[string]string{"ms": "ms", "pct": "%", "kbps": "KB/s", "mb": "MB", "bytes": "bytes", "seconds": "s", "s": "s"}

// pptxMeasureWords are measure-key words read differently in a label.
var pptxMeasureWords = map[string]string{"avg": "average", "tps": "TPS", "vusers": "VUsers", "id": "ID", "url": "URL", "sla": "SLA", "http": "HTTP", "p95": "P95", "p50": "P50", "p90": "P90", "p99": "P99", "rps": "RPS", "cpu": "CPU", "gc": "GC", "io": "I/O", "dns": "DNS", "tls": "TLS", "ttfb": "TTFB"}

// pptxMeasureLabel is a CSV measure key as a label: "avg_ms" reads
// "Average (ms)", "error_pct" "Error (%)", "expected_count" "Expected count".
func pptxMeasureLabel(metric string) string {
	words := strings.FieldsFunc(strings.TrimSpace(metric), func(r rune) bool { return r == '_' || r == '-' })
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
	label = strings.ToUpper(label[:1]) + label[1:]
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
	block := pptxBlock{Title: content.Title, Scope: content.Provenance, Notes: append([]string(nil), content.Notes...), Facts: snap.Facts}
	for _, figure := range snap.Figures {
		block.Figures = append(block.Figures, figure.Document)
	}
	for _, table := range snap.Tables {
		converted := pptxTable{Caption: table.Caption, Captured: true}
		for _, column := range table.Columns {
			converted.Columns = append(converted.Columns, column.Label)
			converted.Numeric = append(converted.Numeric, column.Numeric)
		}
		converted.Rows = table.Rows
		block.Tables = append(block.Tables, converted)
	}
	// The snapshot's own notes travel with the block note in the speaker
	// notes; facts shown beside a figure or table travel there too.
	block.Notes = append(block.Notes, snap.Notes...)
	if len(block.Figures)+len(block.Tables) > 0 {
		for _, fact := range snap.Facts {
			block.Notes = append(block.Notes, fact.Label+": "+fact.Value)
		}
		block.Facts = nil
	}
	return block
}

// pptxTableRestSentence says where a cut table's remaining rows are: a
// server section's rows are its CSV rows; a captured snapshot's are in no
// export, so the sentence only says they are not shown.
func pptxTableRestSentence(table pptxTable, rest int) string {
	what := pptxCount(rest, "more row", "more rows")
	if table.Captured {
		label := "this captured table"
		if caption := strings.TrimSpace(table.Caption); caption != "" {
			label = "the captured table " + strconv.Quote(caption)
		}
		return fmt.Sprintf("%s of %s %s not shown in the deck.", what, label, pptxIsAre(rest))
	}
	return fmt.Sprintf("%s %s in the CSV export.", what, pptxIsAre(rest))
}

// pptxSlidesForBlock cuts a block into slides: one per figure, then its
// tables at pptxTableRowsPerSlide rows a slide, else its facts as a tile
// grid, else its text. Only the first slide carries the speaker notes.
func pptxSlidesForBlock(block pptxBlock) []pptxSlide {
	var slides []pptxSlide
	next := func() pptxSlide {
		slide := pptxSlide{Title: block.Title, Scope: block.Scope}
		if len(slides) == 0 {
			slide.Notes = block.Notes
		} else {
			slide.Title += " (continued)"
		}
		return slide
	}
	for index := range block.Figures {
		slide := next()
		slide.Figure = &block.Figures[index]
		slides = append(slides, slide)
	}
	for _, table := range block.Tables {
		var dropped string
		if extra := len(table.Columns) - pptxMaxTableColumns; extra > 0 {
			table.Columns, table.Numeric = table.Columns[:pptxMaxTableColumns], table.Numeric[:min(len(table.Numeric), pptxMaxTableColumns)]
			dropped = fmt.Sprintf(" %s beyond the first %d %s not shown.", pptxCount(extra, "column", "columns"), pptxMaxTableColumns, pptxIsAre(extra))
		}
		rows := table.Rows
		tableSlides := 0
		for start := 0; start < len(rows) || start == 0; start += pptxTableRowsPerSlide {
			if tableSlides == pptxMaxTableSlidesPerTable {
				// start > 0 here: the cap is per table, so a table that is
				// cut always has rows left.
				last := &slides[len(slides)-1]
				last.Scope = strings.TrimSpace(last.Scope + " " + pptxTableRestSentence(table, len(rows)-start))
				break
			}
			end := min(start+pptxTableRowsPerSlide, len(rows))
			part := table
			part.Rows = rows[start:end]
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
	if len(slides) > 0 {
		// A section's notes are its caveats (selection not applied, a
		// sample read, a read failure): they follow its figures and tables
		// on a slide of their own rather than being dropped.
		if len(block.Lines) > 0 && len(block.Facts) == 0 {
			slide := next()
			slide.Lines = block.Lines[:min(len(block.Lines), pptxMaxLines)]
			slides = append(slides, slide)
		}
		return slides
	}
	slide := next()
	switch {
	case len(block.Facts) > 0:
		slide.Facts = block.Facts[:min(len(block.Facts), pptxMaxFacts)]
	case len(block.Lines) > 0:
		slide.Lines = block.Lines[:min(len(block.Lines), pptxMaxLines)]
	default:
		slide.Lines = []string{"This block has nothing to show for the run."}
	}
	return append(slides, slide)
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
			pptxPart{"ppt/slides/slide" + strconv.Itoa(number) + ".xml", []byte(pptxSlideXML(slide, imageRel))},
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

// pptxShapes builds one slide's shape tree with unique shape ids.
type pptxShapes struct {
	body strings.Builder
	id   int
}

func (s *pptxShapes) nextID() int {
	s.id++
	return s.id
}

// paragraph is one text paragraph.
func pptxParagraph(text string, size int, bold bool, color, align string) string {
	attrs := ""
	if bold {
		attrs = ` b="1"`
	}
	ppr := ""
	if align != "" {
		ppr = `<a:pPr algn="` + align + `"/>`
	}
	return `<a:p>` + ppr + `<a:r><a:rPr lang="en-US" sz="` + strconv.Itoa(size) + `"` + attrs + ` dirty="0"><a:solidFill><a:srgbClr val="` + color + `"/></a:solidFill></a:rPr><a:t>` + pptxText(text) + `</a:t></a:r></a:p>`
}

func (s *pptxShapes) textBox(name string, x, y, cx, cy int, paragraphs string) {
	fmt.Fprintf(&s.body, `<p:sp><p:nvSpPr><p:cNvPr id="%d" name="%s"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr><p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:noFill/></p:spPr><p:txBody><a:bodyPr wrap="square" lIns="0" tIns="0" rIns="0" bIns="0" anchor="t"><a:normAutofit/></a:bodyPr><a:lstStyle/>%s</p:txBody></p:sp>`,
		s.nextID(), name, x, y, cx, cy, paragraphs)
}

func (s *pptxShapes) picture(chart *reportDocumentChart, relID string) {
	width, height := pptxContentW, pptxContentH
	if chart.Width > 0 && chart.Height > 0 {
		// Fit the figure in the content area, keeping its aspect ratio.
		if scaled := pptxContentW * chart.Height / chart.Width; scaled <= pptxContentH {
			height = scaled
		} else {
			width = pptxContentH * chart.Width / chart.Height
		}
	}
	x := pptxMarginX + (pptxContentW-width)/2
	fmt.Fprintf(&s.body, `<p:pic><p:nvPicPr><p:cNvPr id="%d" name="Figure" descr="%s"/><p:cNvPicPr><a:picLocks noChangeAspect="1"/></p:cNvPicPr><p:nvPr/></p:nvPicPr><p:blipFill><a:blip r:embed="%s"/><a:stretch><a:fillRect/></a:stretch></p:blipFill><p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr></p:pic>`,
		s.nextID(), pptxText(chart.Title), relID, x, pptxContentTop, width, height)
}

func pptxCell(text string, numeric, header bool) string {
	align := ""
	if numeric {
		align = "r"
	}
	color := "1F2933"
	fill := ""
	if header {
		fill = `<a:solidFill><a:srgbClr val="F1F5F9"/></a:solidFill>`
	}
	return `<a:tc><a:txBody><a:bodyPr/><a:lstStyle/>` + pptxParagraph(pptxTruncate(text, pptxMaxCellRunes), 1100, header, color, align) + `</a:txBody><a:tcPr marL="91440" marR="91440" marT="45720" marB="45720"><a:lnB w="6350"><a:solidFill><a:srgbClr val="E2E8F0"/></a:solidFill></a:lnB>` + fill + `</a:tcPr></a:tc>`
}

func (s *pptxShapes) table(table *pptxTable) {
	columns := max(1, len(table.Columns))
	top := pptxContentTop
	if table.Caption != "" {
		s.textBox("Caption", pptxMarginX, top, pptxContentW, 320040, pptxParagraph(table.Caption, 1200, true, "5B6875", ""))
		top += 365760
	}
	columnW := pptxContentW / columns
	var grid, rows strings.Builder
	for range columns {
		fmt.Fprintf(&grid, `<a:gridCol w="%d"/>`, columnW)
	}
	numeric := func(index int) bool { return index < len(table.Numeric) && table.Numeric[index] }
	rows.WriteString(`<a:tr h="` + strconv.Itoa(pptxTableRowH) + `">`)
	for index := 0; index < columns; index++ {
		label := ""
		if index < len(table.Columns) {
			label = table.Columns[index]
		}
		rows.WriteString(pptxCell(label, numeric(index), true))
	}
	rows.WriteString(`</a:tr>`)
	for _, row := range table.Rows {
		rows.WriteString(`<a:tr h="` + strconv.Itoa(pptxTableRowH) + `">`)
		for index := 0; index < columns; index++ {
			cell := ""
			if index < len(row) {
				cell = row[index]
			}
			rows.WriteString(pptxCell(cell, numeric(index), false))
		}
		rows.WriteString(`</a:tr>`)
	}
	fmt.Fprintf(&s.body, `<p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="%d" name="Table"/><p:cNvGraphicFramePr><a:graphicFrameLocks noGrp="1"/></p:cNvGraphicFramePr><p:nvPr/></p:nvGraphicFramePr><p:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></p:xfrm><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/table"><a:tbl><a:tblPr firstRow="1" bandRow="1"/><a:tblGrid>%s</a:tblGrid>%s</a:tbl></a:graphicData></a:graphic></p:graphicFrame>`,
		s.nextID(), pptxMarginX, top, columnW*columns, pptxTableRowH*(len(table.Rows)+1), grid.String(), rows.String())
}

// pptxToneColors are a fact tile's fill, border and value colours by tone.
var pptxToneColors = map[string][3]string{
	"good":    {"ECFDF5", "10B981", "047857"},
	"warn":    {"FFFBEB", "F59E0B", "B45309"},
	"bad":     {"FEF2F2", "EF4444", "B91C1C"},
	"neutral": {"F8FAFC", "CBD5E1", "1F2933"},
}

func (s *pptxShapes) tiles(facts []SnapshotFact) {
	const columns, gap = 4, 182880
	rows := (len(facts) + columns - 1) / columns
	tileW := (pptxContentW - (columns-1)*gap) / columns
	tileH := min(1005840, (pptxContentH-(rows-1)*gap)/max(1, rows))
	for index, fact := range facts {
		colors, ok := pptxToneColors[fact.Tone]
		if !ok {
			colors = pptxToneColors["neutral"]
		}
		x := pptxMarginX + (index%columns)*(tileW+gap)
		y := pptxContentTop + (index/columns)*(tileH+gap)
		fmt.Fprintf(&s.body, `<p:sp><p:nvSpPr><p:cNvPr id="%d" name="Fact"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr><p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="roundRect"><a:avLst/></a:prstGeom><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:ln w="12700"><a:solidFill><a:srgbClr val="%s"/></a:solidFill></a:ln></p:spPr><p:txBody><a:bodyPr wrap="square" lIns="137160" tIns="91440" rIns="137160" bIns="91440" anchor="ctr"><a:normAutofit/></a:bodyPr><a:lstStyle/>%s%s</p:txBody></p:sp>`,
			s.nextID(), x, y, tileW, tileH, colors[0], colors[1],
			pptxParagraph(fact.Label, 1100, false, "5B6875", ""), pptxParagraph(fact.Value, 2000, true, colors[2], ""))
	}
}

// pptxSlideXML is one slide part.
func pptxSlideXML(slide pptxSlide, imageRel string) string {
	shapes := &pptxShapes{id: 1}
	if slide.IsTitle {
		shapes.textBox("Title", pptxMarginX, 2011680, pptxContentW, 914400, pptxParagraph(slide.Title, 3600, true, "1F2933", ""))
		var lead strings.Builder
		for index, line := range slide.Lead {
			size, color := 1600, "5B6875"
			if index == 0 {
				size, color = 2000, "0F766E"
			}
			lead.WriteString(pptxParagraph(line, size, index == 1, color, ""))
		}
		shapes.textBox("Subtitle", pptxMarginX, 3017520, pptxContentW, 2743200, lead.String())
	} else {
		shapes.textBox("Title", pptxMarginX, 274320, pptxContentW, 640080, pptxParagraph(slide.Title, 2600, true, "1F2933", ""))
		if slide.Scope != "" {
			shapes.textBox("Scope", pptxMarginX, 960120, pptxContentW, 457200, pptxParagraph(slide.Scope, 1100, false, "5B6875", ""))
		}
		switch {
		case slide.Figure != nil:
			shapes.picture(slide.Figure, imageRel)
		case slide.Table != nil:
			shapes.table(slide.Table)
		case len(slide.Facts) > 0:
			shapes.tiles(slide.Facts)
		case len(slide.Lines) > 0:
			var lines strings.Builder
			for _, line := range slide.Lines {
				lines.WriteString(pptxParagraph("• "+line, 1600, false, "1F2933", ""))
			}
			shapes.textBox("Text", pptxMarginX, pptxContentTop, pptxContentW, pptxContentH, lines.String())
		}
	}
	return pptxXMLHeader + `<p:sld ` + pptxNamespaces + `><p:cSld><p:spTree>` + pptxGroupProps + shapes.body.String() + `</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sld>`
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
	`<a:clrScheme name="APEX Load"><a:dk1><a:srgbClr val="1F2933"/></a:dk1><a:lt1><a:srgbClr val="FFFFFF"/></a:lt1><a:dk2><a:srgbClr val="0F766E"/></a:dk2><a:lt2><a:srgbClr val="F1F5F9"/></a:lt2>` +
	`<a:accent1><a:srgbClr val="0F766E"/></a:accent1><a:accent2><a:srgbClr val="B45309"/></a:accent2><a:accent3><a:srgbClr val="2563EB"/></a:accent3><a:accent4><a:srgbClr val="7C3AED"/></a:accent4><a:accent5><a:srgbClr val="DB2777"/></a:accent5><a:accent6><a:srgbClr val="64748B"/></a:accent6>` +
	`<a:hlink><a:srgbClr val="0F766E"/></a:hlink><a:folHlink><a:srgbClr val="5B6875"/></a:folHlink></a:clrScheme>` +
	`<a:fontScheme name="APEX Load"><a:majorFont><a:latin typeface="Calibri"/><a:ea typeface=""/><a:cs typeface=""/></a:majorFont><a:minorFont><a:latin typeface="Calibri"/><a:ea typeface=""/><a:cs typeface=""/></a:minorFont></a:fontScheme>` +
	`<a:fmtScheme name="APEX Load"><a:fillStyleLst><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:fillStyleLst>` +
	`<a:lnStyleLst><a:ln w="9525"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:ln><a:ln w="12700"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:ln><a:ln w="19050"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:ln></a:lnStyleLst>` +
	`<a:effectStyleLst><a:effectStyle><a:effectLst/></a:effectStyle><a:effectStyle><a:effectLst/></a:effectStyle><a:effectStyle><a:effectLst/></a:effectStyle></a:effectStyleLst>` +
	`<a:bgFillStyleLst><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:bgFillStyleLst></a:fmtScheme>` +
	`</a:themeElements><a:objectDefaults/><a:extraClrSchemeLst/></a:theme>`

const pptxAppPropertiesXML = pptxXMLHeader + `<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties" xmlns:vt="http://schemas.openxmlformats.org/officeDocument/2006/docPropsVTypes"><Application>APEX Load</Application><AppVersion>1.0</AppVersion></Properties>`
