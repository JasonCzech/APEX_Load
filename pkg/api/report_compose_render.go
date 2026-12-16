package api

import (
	"bytes"
	"encoding/base64"
	"html/template"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Captured-block rendering (export track EX2.2): a validated snapshot becomes
// one section of the report shell, in the HTML, the PDF text lines, the CSV
// rows, and (through the HTML) Word. Client text is only ever written as
// escaped template text, PDF text lines or sanitized CSV cells.

// composeProvenance is who captured the snapshots and when the server
// received them, stated under every captured block.
type composeProvenance struct {
	// Actor comes from the request identity, never from the body.
	Actor      string
	ReceivedAt time.Time
	Location   *time.Location
}

// statement is the provenance sentence for a block with the given scope.
func (p composeProvenance) statement(scope string) string {
	location := p.Location
	if location == nil {
		location = time.UTC
	}
	actor := strings.TrimSpace(p.Actor)
	if actor == "" {
		actor = "an unidentified user"
	}
	sentence := "Dashboard view captured by " + actor + " at " + p.ReceivedAt.In(location).Format("Jan 2, 2006, 3:04:05 PM") + " " + location.String()
	if scope = strings.TrimSpace(scope); scope != "" {
		sentence += "; " + scope
	}
	return sentence + "."
}

// composeActorName is the request identity's name made safe for a document
// line: control characters dropped, length bounded.
func composeActorName(display, subject string) string {
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || composeBidiControl(r) {
			return -1
		}
		return r
	}, firstNonEmptyReportText(display, subject))
	name = strings.TrimSpace(name)
	if len(name) > 256 {
		name = truncateComposeText(name[:256])
	}
	return name
}

// capturedBlock is a captured card ready to place in a definition's plan.
type capturedBlock struct {
	Renderer reportSectionRenderer
	Charts   []reportDocumentChart
	// Slide is the block's content as the PowerPoint writer lays it out.
	Slide *pptxCapturedContent
}

// capturedBlockView is the captured_block template's data.
type capturedBlockView struct {
	Title         string
	BlockNotes    []string
	Scope         string
	Facts         []SnapshotFact
	Tables        []capturedTableView
	Figures       []capturedFigureView
	PairedFigures bool
	Notes         []string
	Provenance    string
}

type capturedTableView struct {
	Caption string
	Columns []SnapshotColumn
	Rows    [][]capturedCellView
}

type capturedCellView struct {
	Text    string
	Numeric bool
}

type capturedFigureView struct {
	ID, ChartID, Alt, Title string
	Source                  template.URL
	Tables                  []capturedTableView
}

// buildCapturedBlocks turns validated snapshots into captured blocks keyed by
// their block ref id.
func buildCapturedBlocks(def ReportDefinition, snaps []validatedSnapshot, provenance composeProvenance) map[string]capturedBlock {
	if len(snaps) == 0 {
		return nil
	}
	out := make(map[string]capturedBlock, len(snaps))
	for _, snap := range snaps {
		if snap.BlockIndex < 0 || snap.BlockIndex >= len(def.Blocks) {
			continue
		}
		ref := def.Blocks[snap.BlockIndex]
		spec, _ := lookupReportBlock(ref.Block)
		title := firstNonEmptyReportText(strings.TrimSpace(ref.Title), spec.Label, ref.Block)
		var notes []string
		if note := strings.TrimSpace(ref.Note); note != "" {
			notes = []string{note}
		}
		statement := provenance.statement(snap.Scope)
		block := capturedBlock{Renderer: capturedBlockRenderer(snap, title, notes, statement), Slide: &pptxCapturedContent{Title: title, Notes: notes, Provenance: statement, Snapshot: snap}}
		for _, figure := range snap.Figures {
			block.Charts = append(block.Charts, figure.Document)
		}
		out[ref.ID] = block
	}
	return out
}

// capturedBlockRenderer is the section renderer of one captured block.
func capturedBlockRenderer(snap validatedSnapshot, title string, blockNotes []string, provenance string) reportSectionRenderer {
	id := capturedSectionID(snap.BlockIndex)
	view := capturedBlockView{Title: title, BlockNotes: blockNotes, Scope: snap.Scope, Facts: snap.Facts, Notes: snap.Notes, Provenance: provenance}
	figureIndexByID := make(map[string]int, len(snap.Figures))
	for _, figure := range snap.Figures {
		// Always the server's re-encoded PNG, in every output.
		source := "data:image/png;base64," + base64.StdEncoding.EncodeToString(figure.PNG)
		if figure.ID != "" {
			if _, exists := figureIndexByID[figure.ID]; !exists {
				figureIndexByID[figure.ID] = len(view.Figures)
			}
		}
		view.Figures = append(view.Figures, capturedFigureView{
			ID: figure.ID, ChartID: figure.ChartID, Alt: figure.Alt, Title: figure.Title,
			// The URI is built here from validated bytes in a fixed scheme
			// and the base64 alphabet only, so it is safe to mark trusted.
			Source: template.URL(source),
		})
	}
	for _, table := range snap.Tables {
		tableView := capturedTableView{Caption: table.Caption, Columns: table.Columns}
		for _, row := range table.Rows {
			cells := make([]capturedCellView, 0, len(row))
			for index, cell := range row {
				cells = append(cells, capturedCellView{Text: cell, Numeric: index < len(table.Columns) && table.Columns[index].Numeric})
			}
			tableView.Rows = append(tableView.Rows, cells)
		}
		if table.FigureID != "" {
			if figIdx, ok := figureIndexByID[table.FigureID]; ok {
				view.Figures[figIdx].Tables = append(view.Figures[figIdx].Tables, tableView)
				view.PairedFigures = true
				continue
			}
		}
		view.Tables = append(view.Tables, tableView)
	}
	return reportSectionRenderer{
		ID:    id,
		Label: title,
		HTML: func(*runArchiveHTMLReportData) (template.HTML, error) {
			var buf bytes.Buffer
			if err := reportSectionTemplates.ExecuteTemplate(&buf, "captured_block", view); err != nil {
				return "", err
			}
			return template.HTML(buf.String()), nil
		},
		PDF: func(_ *runArchiveHTMLReportData, lines *[]string) {
			*lines = append(*lines, capturedBlockPDFLines(snap, title, blockNotes, provenance)...)
		},
		CSV: func(_ *runArchiveHTMLReportData, write reportCSVWriteFunc) error {
			return capturedBlockCSV(write, id, snap, blockNotes, provenance)
		},
	}
}

// capturedBlockPDFLines is the block as text-PDF lines. The heading is the
// first line; figures are chart markers the renderer swaps for the raster.
// Client text cannot forge a marker (control characters are refused) and is
// kept from being read as a table row.
func capturedBlockPDFLines(snap validatedSnapshot, title string, blockNotes []string, provenance string) []string {
	lines := []string{pdfClientHeading(title)}
	for _, note := range blockNotes {
		lines = append(lines, pdfClientLine("Note: "+note))
	}
	if snap.Scope != "" {
		lines = append(lines, pdfClientLine("Scope: "+snap.Scope))
	}
	for _, fact := range snap.Facts {
		lines = append(lines, pdfClientLine(fact.Label+": "+fact.Value))
	}
	appendTable := func(table SnapshotTable) {
		if table.Caption != "" {
			lines = append(lines, pdfClientLine(table.Caption))
		}
		header := make([]string, 0, len(table.Columns))
		for _, column := range table.Columns {
			header = append(header, column.Label)
		}
		lines = append(lines, pdfClientLine(strings.Join(header, " · ")))
		for _, row := range table.Rows {
			lines = append(lines, pdfClientLine(strings.Join(row, " · ")))
		}
	}
	figureIDs := make(map[string]bool, len(snap.Figures))
	for _, figure := range snap.Figures {
		if figure.ID != "" {
			figureIDs[figure.ID] = true
		}
	}
	pairedByFigure := make(map[string][]SnapshotTable)
	for _, table := range snap.Tables {
		if table.FigureID != "" && figureIDs[table.FigureID] {
			pairedByFigure[table.FigureID] = append(pairedByFigure[table.FigureID], table)
			continue
		}
		appendTable(table)
	}
	for _, figure := range snap.Figures {
		lines = append(lines, reportDocumentChartMarker+figure.ChartID)
		lines = append(lines, pdfClientLine("Figure: "+firstNonEmptyReportText(figure.Title, figure.Alt)))
		if figure.Title != "" && figure.Alt != figure.Title {
			lines = append(lines, pdfClientLine(figure.Alt))
		}
		if figure.ID != "" {
			for _, table := range pairedByFigure[figure.ID] {
				appendTable(table)
			}
			delete(pairedByFigure, figure.ID)
		}
	}
	for _, note := range snap.Notes {
		for _, part := range strings.Split(note, "\n") {
			if part = strings.TrimSpace(part); part != "" {
				lines = append(lines, pdfClientLine("- "+part))
			}
		}
	}
	return append(lines, pdfClientLine(provenance), "")
}

// pdfClientLine marks a line of client text as plain for the text PDF: it is
// never read as a heading (or outline entry), a table row, a chart marker or
// the verdict line, whatever it says.
func pdfClientLine(line string) string {
	return reportPDFPlainLineMarker + pdfClientText(line)
}

// pdfClientHeading is a block title the client chose: it is the block's
// heading by position, but is kept from being read as a table row.
func pdfClientHeading(line string) string {
	line = pdfClientText(line)
	if strings.HasPrefix(strings.TrimSpace(line), "|") {
		return "> " + line
	}
	return line
}

func pdfClientText(line string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, line)
}

// capturedBlockCSV writes the block's rows. Client text only ever goes in
// the key and value columns, which the CSV writer neutralizes as formulas;
// the section and metric columns are server-made.
func capturedBlockCSV(write reportCSVWriteFunc, section string, snap validatedSnapshot, blockNotes []string, provenance string) error {
	for _, note := range blockNotes {
		if err := write(section, "", "analyst_note", note); err != nil {
			return err
		}
	}
	if snap.Scope != "" {
		if err := write(section, "", "scope", snap.Scope); err != nil {
			return err
		}
	}
	for _, fact := range snap.Facts {
		if err := write(section, fact.Label, "fact", fact.Value); err != nil {
			return err
		}
	}
	for tableIndex, table := range snap.Tables {
		for rowIndex, row := range table.Rows {
			for cellIndex, cell := range row {
				key := "table " + strconv.Itoa(tableIndex+1) + " row " + strconv.Itoa(rowIndex+1) + " / " + table.Columns[cellIndex].Label
				if err := write(section, key, "cell", cell); err != nil {
					return err
				}
			}
		}
	}
	for _, figure := range snap.Figures {
		if err := write(section, figure.ChartID, "figure", firstNonEmptyReportText(figure.Title, figure.Alt)); err != nil {
			return err
		}
	}
	for _, note := range snap.Notes {
		if err := write(section, "", "note", note); err != nil {
			return err
		}
	}
	return write(section, "", "provenance", provenance)
}

// reportComposeFallbackNotice is the first-page notice of a composed PDF the
// controller printed with its built-in renderer because headless Chromium is
// unavailable (open decision 5).
const reportComposeFallbackNotice = "Notice: this PDF was produced by the built-in renderer because headless Chromium is not available on the controller. Captured dashboard figures are embedded as images."

// withFallbackNotice returns the profile with the text-PDF fallback notice
// set on a copy of its plan.
func (profile RunArchiveReportProfile) withFallbackNotice(notice string) RunArchiveReportProfile {
	plan := reportDefinitionPlan{}
	if profile.definition != nil {
		plan = *profile.definition
	}
	plan.Notice = notice
	profile.definition = &plan
	return profile
}
