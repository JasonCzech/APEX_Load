package api

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Block snapshots (export track §1.2, EX2.1): what the browser captured of a
// dashboard card, posted with a report definition to the compose route. A
// snapshot is request-only and never stored. Every string in it is hostile
// input: it is checked here and only ever rendered as escaped text; figures
// are only ever the server's re-encoded PNG, placed in an <img> as a data:
// URI. A client SVG (svg_b64) is accepted for compatibility and ignored: no
// output carries client vector content, which a reader's renderer could be
// made to spend unbounded time painting (mask, clip-path, filter, animation).

// Snapshot caps (§1.5), plus request-wide caps (security review of EX2): the
// per-block caps alone let 40 blocks carry ~2M table cells in 8 MiB, which
// the Word and PDF converters would turn into hundreds of MB.
//
//	request body                   8 MiB (route MaxBodyBytes)
//	compose requests in flight     2 per controller; beyond that 429 + Retry-After
//	snapshots                      40 (one per block)
//	figures                        24 per request, 6 per block
//	decoded figure pixels          16,000,000 per request (each PNG <= 2000 x 2000)
//	SVG (svg_b64)                  ignored; at most 512 KiB of base64 accepted
//	PNG                            1 MiB per figure
//	table cells                    20,000 per request; per block 6 tables of
//	                               200 rows x 24 columns; cell <= 512 bytes
//	snapshot text                  1 MiB per request (every string summed)
//	facts                          24 per block; label <= 128, value <= 256 bytes
//	notes                          8 per block, <= 1 KiB each; scope <= 512 bytes
//	rendered HTML                  48 MiB before Word or PDF conversion
//	output document                64 MiB, enforced while it is written
const (
	maxComposeTableCellsPerRequest   = 20000
	maxComposeTextBytesPerRequest    = 1 << 20
	maxComposeFigurePixelsPerRequest = 16_000_000
	maxComposeSnapshots              = maxReportDefinitionBlocks
	maxComposeFiguresPerRequest      = 24
	maxComposeFiguresPerBlock        = 6
	maxComposeSVGBytes               = 512 << 10
	maxComposePNGBytes               = 1 << 20
	maxComposePNGSide                = 2000
	maxComposeTablesPerBlock         = 6
	maxComposeTableRows              = 200
	maxComposeTableColumns           = 24
	maxComposeCellBytes              = 512
	maxComposeFactsPerBlock          = 24
	maxComposeFactLabelBytes         = 128
	maxComposeFactValueBytes         = 256
	maxComposeNotesPerBlock          = 8
	maxComposeNoteBytes              = 1 << 10
	maxComposeScopeBytes             = 512
	maxComposeRefBytes               = maxReportBlockRefIDBytes
	maxComposeFigureIDBytes          = 128
	maxComposeFigureTitleBytes       = 512
	maxComposeFigureAltBytes         = 1 << 10
	maxComposeCapturedAtBytes        = 64
	maxComposeClaimedFigureDimension = 100000
	// composeDocumentMaxAspect is the tallest figure the documents draw at
	// full width (height / width); a taller raster is padded with white on
	// both sides so it fits one PDF or Word page.
	composeDocumentMaxAspect = 1.2
)

// Fact tones (§1.2).
const (
	composeToneNeutral = "neutral"
	composeToneGood    = "good"
	composeToneWarn    = "warn"
	composeToneBad     = "bad"
)

// ComposeRequest is the compose route's body: a definition (inline, or a
// built-in by id), the browser's block snapshots and the viewer's IANA time
// zone for captured-block timestamps.
type ComposeRequest struct {
	Definition ReportDefinition `json:"definition"`
	Snapshots  []BlockSnapshot  `json:"snapshots,omitempty"`
	TimeZone   string           `json:"time_zone,omitempty"`
}

// BlockSnapshot is one card as the browser captured it.
type BlockSnapshot struct {
	// Ref is the ReportBlockRef.id the snapshot fills.
	Ref string `json:"ref"`
	// Scope is the human scope line: population, window, transactions.
	Scope string `json:"scope,omitempty"`
	// CapturedAt is the browser's RFC 3339 capture time; the document states
	// the server's receive time instead.
	CapturedAt string           `json:"captured_at,omitempty"`
	Facts      []SnapshotFact   `json:"facts,omitempty"`
	Tables     []SnapshotTable  `json:"tables,omitempty"`
	Figures    []SnapshotFigure `json:"figures,omitempty"`
	Notes      []string         `json:"notes,omitempty"`
}

// SnapshotFact is one labelled value.
type SnapshotFact struct {
	Label string `json:"label"`
	Value string `json:"value"`
	// Tone is neutral, good, warn or bad ("" is neutral).
	Tone string `json:"tone,omitempty"`
}

// SnapshotTable is one captured table of text cells.
type SnapshotTable struct {
	FigureID string           `json:"figure_id,omitempty"`
	Caption  string           `json:"caption,omitempty"`
	Columns  []SnapshotColumn `json:"columns"`
	Rows     [][]string       `json:"rows"`
}

// SnapshotColumn is a table column header.
type SnapshotColumn struct {
	Label   string `json:"label"`
	Numeric bool   `json:"numeric,omitempty"`
}

// SnapshotFigure is one captured chart: a PNG (required; decoded and
// re-encoded). SVGB64 is accepted and ignored (see the file comment).
type SnapshotFigure struct {
	ID     string `json:"id,omitempty"`
	Title  string `json:"title,omitempty"`
	Alt    string `json:"alt"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
	SVGB64 string `json:"svg_b64,omitempty"`
	PNGB64 string `json:"png_b64"`
}

// validatedSnapshot is a snapshot that passed every rule, addressed to a
// visible card block of the definition.
type validatedSnapshot struct {
	Ref string
	// BlockIndex is the block's position in the definition; captured section
	// and chart ids derive from it, never from client text.
	BlockIndex int
	Scope      string
	Facts      []SnapshotFact
	Tables     []SnapshotTable
	Figures    []validatedFigure
	Notes      []string
}

// validatedFigure is a figure with its PNG re-encoded from the decoded
// pixels (real dimensions replace the claimed ones).
type validatedFigure struct {
	ID, Title, Alt string
	Width, Height  int
	PNG            []byte
	// ChartID is the server-assigned, block-namespaced id the documents key
	// the figure by ("captured-<block>-<figure>").
	ChartID string
	// Document is the figure as the PDF and Word writers embed it.
	Document reportDocumentChart
}

// composeSnapshotError is a snapshot rule violation: the request is a 400.
type composeSnapshotError struct{ message string }

func (e *composeSnapshotError) Error() string { return e.message }

func composeErrorf(format string, args ...any) error {
	return &composeSnapshotError{message: fmt.Sprintf(format, args...)}
}

// capturedSectionPrefix starts every captured section and chart id; no
// registry section or server chart id starts with it.
const capturedSectionPrefix = "captured-"

// capturedSectionID is the section id a captured block renders under.
func capturedSectionID(blockIndex int) string {
	return capturedSectionPrefix + strconv.Itoa(blockIndex+1)
}

// capturedChartID is a captured figure's chart id, namespaced by its block
// so it can collide neither with a server chart nor with another block's.
func capturedChartID(blockIndex, figureIndex int) string {
	return capturedSectionID(blockIndex) + "-" + strconv.Itoa(figureIndex+1)
}

// validateBlockSnapshots checks the snapshots against the (normalized)
// definition and the §1.5 caps. A snapshot names a block of the definition
// once; a definition over the audit profile takes none; a section block,
// server-only or not, takes none; a snapshot for a hidden block is ignored
// unread; a snapshot with no facts, tables or figures is treated as absent.
// The rest must use only the parts the card accepts and pass the text,
// SVG and PNG rules. The result is in definition order.
func validateBlockSnapshots(def ReportDefinition, snaps []BlockSnapshot) ([]validatedSnapshot, error) {
	if len(snaps) == 0 {
		return nil, nil
	}
	if len(snaps) > maxComposeSnapshots {
		return nil, composeErrorf("a request holds at most %d snapshots, got %d", maxComposeSnapshots, len(snaps))
	}
	if strings.EqualFold(strings.TrimSpace(def.BaseProfile), "audit") {
		return nil, composeErrorf("a definition over the audit profile renders from the archive only and accepts no snapshots")
	}
	blockIndex := make(map[string]int, len(def.Blocks))
	for index, ref := range def.Blocks {
		blockIndex[ref.ID] = index
	}
	if err := checkComposeRequestBudget(snaps); err != nil {
		return nil, err
	}
	pixels := maxComposeFigurePixelsPerRequest
	seen := make(map[string]struct{}, len(snaps))
	byIndex := map[int]validatedSnapshot{}
	for position, snap := range snaps {
		ref := snap.Ref
		if err := composeCheckText(fmt.Sprintf("snapshots[%d].ref", position), ref, maxComposeRefBytes, false); err != nil {
			return nil, err
		}
		if _, dup := seen[ref]; dup {
			return nil, composeErrorf("snapshots[%d]: ref %q is used twice", position, ref)
		}
		seen[ref] = struct{}{}
		index, ok := blockIndex[ref]
		if !ok {
			return nil, composeErrorf("snapshots[%d]: ref %q names no block of the definition", position, ref)
		}
		block := def.Blocks[index]
		spec, known := lookupReportBlock(block.Block)
		if !known {
			return nil, composeErrorf("snapshots[%d]: block %q is not in the report block catalog", position, block.Block)
		}
		if spec.ServerOnly {
			return nil, composeErrorf("snapshots[%d]: %s renders from the archive only and accepts no snapshot", position, spec.ID)
		}
		if spec.Kind != reportBlockKindCard {
			return nil, composeErrorf("snapshots[%d]: %s is a server section and accepts no snapshot", position, spec.ID)
		}
		if block.Hidden {
			continue
		}
		validated, present, err := validateBlockSnapshot(fmt.Sprintf("snapshots[%d]", position), snap, spec, index, &pixels)
		if err != nil {
			return nil, err
		}
		if present {
			byIndex[index] = validated
		}
	}
	out := make([]validatedSnapshot, 0, len(byIndex))
	for index := range def.Blocks {
		if snap, ok := byIndex[index]; ok {
			out = append(out, snap)
		}
	}
	return out, nil
}

// checkComposeRequestBudget applies the request-wide caps that need no
// decoding, over every snapshot (hidden blocks' included): figures, table
// cells and the total bytes of snapshot text.
func checkComposeRequestBudget(snaps []BlockSnapshot) error {
	figures, cells, text := 0, 0, 0
	for _, snap := range snaps {
		figures += len(snap.Figures)
		text += len(snap.Ref) + len(snap.Scope) + len(snap.CapturedAt)
		for _, note := range snap.Notes {
			text += len(note)
		}
		for _, fact := range snap.Facts {
			text += len(fact.Label) + len(fact.Value) + len(fact.Tone)
		}
		for _, table := range snap.Tables {
			text += len(table.FigureID) + len(table.Caption)
			for _, column := range table.Columns {
				text += len(column.Label)
			}
			for _, row := range table.Rows {
				cells += len(row)
				for _, cell := range row {
					text += len(cell)
				}
			}
		}
		for _, figure := range snap.Figures {
			text += len(figure.ID) + len(figure.Title) + len(figure.Alt)
		}
	}
	switch {
	case figures > maxComposeFiguresPerRequest:
		return composeErrorf("a request holds at most %d figures, got %d", maxComposeFiguresPerRequest, figures)
	case cells > maxComposeTableCellsPerRequest:
		return composeErrorf("a request holds at most %d table cells, got %d", maxComposeTableCellsPerRequest, cells)
	case text > maxComposeTextBytesPerRequest:
		return composeErrorf("a request holds at most %d bytes of snapshot text, got %d", maxComposeTextBytesPerRequest, text)
	}
	return nil
}

// validateBlockSnapshot checks one snapshot for a visible card. present is
// false for an empty snapshot (no facts, tables or figures). pixels is the
// request's remaining decoded-pixel budget.
func validateBlockSnapshot(field string, snap BlockSnapshot, spec reportBlockSpec, blockIndex int, pixels *int) (validatedSnapshot, bool, error) {
	parts := map[string]int{reportSnapshotFacts: len(snap.Facts), reportSnapshotTables: len(snap.Tables), reportSnapshotFigures: len(snap.Figures)}
	empty := true
	for _, part := range []string{reportSnapshotFacts, reportSnapshotTables, reportSnapshotFigures} {
		if parts[part] == 0 {
			continue
		}
		empty = false
		if !slices.Contains(spec.Accepts, part) {
			return validatedSnapshot{}, false, composeErrorf("%s: %s does not accept %s", field, spec.ID, part)
		}
	}
	if err := composeCheckText(field+".scope", snap.Scope, maxComposeScopeBytes, false); err != nil {
		return validatedSnapshot{}, false, err
	}
	if err := composeCheckText(field+".captured_at", snap.CapturedAt, maxComposeCapturedAtBytes, false); err != nil {
		return validatedSnapshot{}, false, err
	}
	if strings.TrimSpace(snap.CapturedAt) != "" {
		if _, err := time.Parse(time.RFC3339, strings.TrimSpace(snap.CapturedAt)); err != nil {
			return validatedSnapshot{}, false, composeErrorf("%s.captured_at is not an RFC 3339 time", field)
		}
	}
	if len(snap.Notes) > maxComposeNotesPerBlock {
		return validatedSnapshot{}, false, composeErrorf("%s holds at most %d notes", field, maxComposeNotesPerBlock)
	}
	notes := make([]string, 0, len(snap.Notes))
	for index, note := range snap.Notes {
		if err := composeCheckText(fmt.Sprintf("%s.notes[%d]", field, index), note, maxComposeNoteBytes, true); err != nil {
			return validatedSnapshot{}, false, err
		}
		if note = strings.TrimSpace(note); note != "" {
			notes = append(notes, note)
		}
	}
	if len(snap.Facts) > maxComposeFactsPerBlock {
		return validatedSnapshot{}, false, composeErrorf("%s holds at most %d facts", field, maxComposeFactsPerBlock)
	}
	facts := make([]SnapshotFact, 0, len(snap.Facts))
	for index, fact := range snap.Facts {
		name := fmt.Sprintf("%s.facts[%d]", field, index)
		if err := composeCheckText(name+".label", fact.Label, maxComposeFactLabelBytes, false); err != nil {
			return validatedSnapshot{}, false, err
		}
		if err := composeCheckText(name+".value", fact.Value, maxComposeFactValueBytes, false); err != nil {
			return validatedSnapshot{}, false, err
		}
		tone := strings.ToLower(strings.TrimSpace(fact.Tone))
		switch tone {
		case "":
			tone = composeToneNeutral
		case composeToneNeutral, composeToneGood, composeToneWarn, composeToneBad:
		default:
			return validatedSnapshot{}, false, composeErrorf("%s.tone %q is not neutral, good, warn or bad", name, fact.Tone)
		}
		if strings.TrimSpace(fact.Label) == "" {
			return validatedSnapshot{}, false, composeErrorf("%s.label is required", name)
		}
		facts = append(facts, SnapshotFact{Label: strings.TrimSpace(fact.Label), Value: strings.TrimSpace(fact.Value), Tone: tone})
	}
	if len(snap.Tables) > maxComposeTablesPerBlock {
		return validatedSnapshot{}, false, composeErrorf("%s holds at most %d tables", field, maxComposeTablesPerBlock)
	}
	tables := make([]SnapshotTable, 0, len(snap.Tables))
	for index, table := range snap.Tables {
		checked, err := validateSnapshotTable(fmt.Sprintf("%s.tables[%d]", field, index), table)
		if err != nil {
			return validatedSnapshot{}, false, err
		}
		tables = append(tables, checked)
	}
	if len(snap.Figures) > maxComposeFiguresPerBlock {
		return validatedSnapshot{}, false, composeErrorf("%s holds at most %d figures", field, maxComposeFiguresPerBlock)
	}
	figures := make([]validatedFigure, 0, len(snap.Figures))
	for index, figure := range snap.Figures {
		checked, err := validateSnapshotFigure(fmt.Sprintf("%s.figures[%d]", field, index), figure, capturedChartID(blockIndex, index), pixels)
		if err != nil {
			return validatedSnapshot{}, false, err
		}
		figures = append(figures, checked)
	}
	if empty {
		return validatedSnapshot{}, false, nil
	}
	return validatedSnapshot{
		Ref: snap.Ref, BlockIndex: blockIndex, Scope: strings.TrimSpace(snap.Scope),
		Facts: facts, Tables: tables, Figures: figures, Notes: notes,
	}, true, nil
}

func validateSnapshotTable(field string, table SnapshotTable) (SnapshotTable, error) {
	if err := composeCheckText(field+".figure_id", table.FigureID, maxComposeFigureIDBytes, false); err != nil {
		return SnapshotTable{}, err
	}
	if err := composeCheckText(field+".caption", table.Caption, maxComposeCellBytes, false); err != nil {
		return SnapshotTable{}, err
	}
	if len(table.Columns) == 0 {
		return SnapshotTable{}, composeErrorf("%s needs at least one column", field)
	}
	if len(table.Columns) > maxComposeTableColumns {
		return SnapshotTable{}, composeErrorf("%s holds at most %d columns", field, maxComposeTableColumns)
	}
	if len(table.Rows) > maxComposeTableRows {
		return SnapshotTable{}, composeErrorf("%s holds at most %d rows", field, maxComposeTableRows)
	}
	out := SnapshotTable{FigureID: strings.TrimSpace(table.FigureID), Caption: strings.TrimSpace(table.Caption), Columns: make([]SnapshotColumn, 0, len(table.Columns)), Rows: make([][]string, 0, len(table.Rows))}
	for index, column := range table.Columns {
		if err := composeCheckText(fmt.Sprintf("%s.columns[%d].label", field, index), column.Label, maxComposeCellBytes, false); err != nil {
			return SnapshotTable{}, err
		}
		out.Columns = append(out.Columns, SnapshotColumn{Label: strings.TrimSpace(column.Label), Numeric: column.Numeric})
	}
	for rowIndex, row := range table.Rows {
		if len(row) != len(table.Columns) {
			return SnapshotTable{}, composeErrorf("%s.rows[%d] has %d cells for %d columns", field, rowIndex, len(row), len(table.Columns))
		}
		cells := make([]string, 0, len(row))
		for cellIndex, cell := range row {
			if err := composeCheckText(fmt.Sprintf("%s.rows[%d][%d]", field, rowIndex, cellIndex), cell, maxComposeCellBytes, false); err != nil {
				return SnapshotTable{}, err
			}
			cells = append(cells, strings.TrimSpace(cell))
		}
		out.Rows = append(out.Rows, cells)
	}
	return out, nil
}

func validateSnapshotFigure(field string, figure SnapshotFigure, chartID string, pixels *int) (validatedFigure, error) {
	for _, check := range []struct {
		name, value string
		limit       int
	}{{"id", figure.ID, maxComposeFigureIDBytes}, {"title", figure.Title, maxComposeFigureTitleBytes}, {"alt", figure.Alt, maxComposeFigureAltBytes}} {
		if err := composeCheckText(field+"."+check.name, check.value, check.limit, false); err != nil {
			return validatedFigure{}, err
		}
	}
	alt := strings.TrimSpace(figure.Alt)
	if alt == "" {
		return validatedFigure{}, composeErrorf("%s.alt is required", field)
	}
	if figure.Width < 0 || figure.Height < 0 || figure.Width > maxComposeClaimedFigureDimension || figure.Height > maxComposeClaimedFigureDimension {
		return validatedFigure{}, composeErrorf("%s width and height must be between 0 and %d", field, maxComposeClaimedFigureDimension)
	}
	if strings.TrimSpace(figure.PNGB64) == "" {
		return validatedFigure{}, composeErrorf("%s.png_b64 is required", field)
	}
	pngBytes, err := composeDecodeBase64(figure.PNGB64, maxComposePNGBytes)
	if err != nil {
		return validatedFigure{}, composeErrorf("%s.png_b64: %v", field, err)
	}
	decoded, err := decodeSnapshotPNG(pngBytes, pixels)
	if err != nil {
		return validatedFigure{}, composeErrorf("%s.png_b64: %v", field, err)
	}
	// The client SVG is ignored, never decoded; only its size is bounded.
	if len(figure.SVGB64) > base64.StdEncoding.EncodedLen(maxComposeSVGBytes) {
		return validatedFigure{}, composeErrorf("%s.svg_b64 is more than %d bytes decoded", field, maxComposeSVGBytes)
	}
	title := strings.TrimSpace(figure.Title)
	reencoded, document, err := rasterizeSnapshotFigure(chartID, firstNonEmptyReportText(title, alt), decoded)
	if err != nil {
		return validatedFigure{}, composeErrorf("%s: %v", field, err)
	}
	bounds := decoded.Bounds()
	return validatedFigure{
		ID: strings.TrimSpace(figure.ID), Title: title, Alt: alt,
		Width: bounds.Dx(), Height: bounds.Dy(),
		PNG: reencoded, ChartID: chartID, Document: document,
	}, nil
}

// composeDecodeBase64 decodes standard base64 (padding optional),
// refusing anything that would decode past limit bytes before
// decoding it.
func composeDecodeBase64(value string, limit int) ([]byte, error) {
	value = strings.TrimSpace(value)
	encoding := base64.StdEncoding
	if len(value)%4 != 0 {
		encoding = base64.RawStdEncoding
	}
	if encoding.DecodedLen(len(value)) > limit+2 {
		return nil, fmt.Errorf("more than %d bytes decoded", limit)
	}
	data, err := encoding.Strict().DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("not valid base64")
	}
	if len(data) > limit {
		return nil, fmt.Errorf("more than %d bytes decoded", limit)
	}
	return data, nil
}

var pngSignature = []byte("\x89PNG\r\n\x1a\n")

// decodeSnapshotPNG decodes a PNG after checking its header: the real
// dimensions must be within maxComposePNGSide on each side, and within the
// request's remaining pixel budget, before any pixel buffer is allocated, so
// a small file that claims a huge canvas (a decompression bomb) is refused
// unread.
func decodeSnapshotPNG(data []byte, pixels *int) (image.Image, error) {
	if !bytes.HasPrefix(data, pngSignature) {
		return nil, errors.New("not a PNG image")
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("not a valid PNG image")
	}
	if config.Width < 1 || config.Height < 1 || config.Width > maxComposePNGSide || config.Height > maxComposePNGSide {
		return nil, fmt.Errorf("the image is %d x %d pixels; at most %d x %d is accepted", config.Width, config.Height, maxComposePNGSide, maxComposePNGSide)
	}
	if pixels != nil {
		if config.Width*config.Height > *pixels {
			return nil, fmt.Errorf("the request's figures exceed %d decoded pixels", maxComposeFigurePixelsPerRequest)
		}
		*pixels -= config.Width * config.Height
	}
	decoded, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("not a valid PNG image")
	}
	if bounds := decoded.Bounds(); bounds.Dx() != config.Width || bounds.Dy() != config.Height {
		return nil, errors.New("the image's dimensions are inconsistent")
	}
	return decoded, nil
}

// rasterizeSnapshotFigure draws the decoded pixels once, composited onto
// white, and encodes that canvas once as a plain 8-bit PNG: the output
// carries only IHDR, IDAT and IEND, so text, color-profile, APNG animation
// and any other ancillary chunk in the input is gone. The same PNG is the
// HTML figure and the Word image; the text PDF gets the canvas as
// zlib-compressed RGB. Only a figure taller than composeDocumentMaxAspect is
// drawn a second time, padded with white on both sides for the documents so
// it fits a page at full width.
func rasterizeSnapshotFigure(id, title string, decoded image.Image) ([]byte, reportDocumentChart, error) {
	bounds := decoded.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.Draw(canvas, canvas.Bounds(), decoded, bounds.Min, draw.Over)
	encoded, err := encodeSnapshotCanvas(canvas)
	if err != nil {
		return nil, reportDocumentChart{}, err
	}
	documentCanvas, documentPNG := canvas, encoded
	if float64(height) > float64(width)*composeDocumentMaxAspect {
		paddedWidth := int(float64(height)/composeDocumentMaxAspect + 0.999)
		padded := image.NewRGBA(image.Rect(0, 0, paddedWidth, height))
		draw.Draw(padded, padded.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
		offset := (paddedWidth - width) / 2
		draw.Draw(padded, image.Rect(offset, 0, offset+width, height), canvas, image.Point{}, draw.Src)
		if documentPNG, err = encodeSnapshotCanvas(padded); err != nil {
			return nil, reportDocumentChart{}, err
		}
		documentCanvas = padded
	}
	docWidth := documentCanvas.Bounds().Dx()
	var rgb bytes.Buffer
	compressor := zlib.NewWriter(&rgb)
	row := make([]byte, docWidth*3)
	for y := 0; y < height; y++ {
		for x := 0; x < docWidth; x++ {
			pixel := documentCanvas.RGBAAt(x, y)
			row[x*3], row[x*3+1], row[x*3+2] = pixel.R, pixel.G, pixel.B
		}
		if _, err := compressor.Write(row); err != nil {
			return nil, reportDocumentChart{}, err
		}
	}
	if err := compressor.Close(); err != nil {
		return nil, reportDocumentChart{}, err
	}
	return encoded, reportDocumentChart{ID: id, Title: title, Width: docWidth, Height: height, PNG: documentPNG, RGB: rgb.Bytes()}, nil
}

func encodeSnapshotCanvas(canvas image.Image) ([]byte, error) {
	var out bytes.Buffer
	if err := png.Encode(&out, canvas); err != nil {
		return nil, fmt.Errorf("re-encode figure: %w", err)
	}
	return out.Bytes(), nil
}

func truncateComposeText(value string) string {
	const limit = 64
	if len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut] + "…"
}

// composeCheckText enforces a byte cap, valid UTF-8, and no control or
// bidirectional-override characters on snapshot text. A note may hold line
// breaks.
func composeCheckText(field, value string, maxBytes int, allowNewlines bool) error {
	if len(value) > maxBytes {
		return composeErrorf("%s is %d bytes; the limit is %d", field, len(value), maxBytes)
	}
	if !utf8.ValidString(value) {
		return composeErrorf("%s is not valid UTF-8", field)
	}
	for _, r := range value {
		if r == '\n' && allowNewlines {
			continue
		}
		if unicode.IsControl(r) || composeBidiControl(r) || r == 0xFEFF || r == 0x2028 || r == 0x2029 {
			return composeErrorf("%s holds a control character (U+%04X)", field, r)
		}
	}
	return nil
}

// composeBidiControl reports the bidirectional embedding, override and
// isolate characters, which can make text read differently than it is.
func composeBidiControl(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F || r == 0x061C
}

// composeTimeZone resolves the request's IANA zone; "" is UTC. "Local" (the
// controller's own zone) and anything but a plain zone name are refused.
func composeTimeZone(name string) (*time.Location, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "UTC" {
		return time.UTC, nil
	}
	if len(name) > 64 || strings.EqualFold(name, "local") || strings.Contains(name, "..") {
		return nil, composeErrorf("time_zone %q is not an IANA time zone", truncateComposeText(name))
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '/' || r == '_' || r == '-' || r == '+') {
			return nil, composeErrorf("time_zone %q is not an IANA time zone", truncateComposeText(name))
		}
	}
	if name[0] == '/' {
		return nil, composeErrorf("time_zone %q is not an IANA time zone", name)
	}
	location, err := time.LoadLocation(name)
	if err != nil {
		return nil, composeErrorf("time_zone %q is not an IANA time zone", name)
	}
	return location, nil
}
