package api

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"hash/crc32"
	stdhtml "html"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// ---- fixtures ---------------------------------------------------------------

// composeTestPNG is a w x h PNG with a two-color pattern.
func composeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBA{R: 15, G: 118, B: 110, A: 255}
			if (x+y)%2 == 0 {
				c = color.NRGBA{R: 180, G: 83, B: 9, A: 128}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func b64(data []byte) string { return base64.StdEncoding.EncodeToString(data) }

func b64s(data string) string { return b64([]byte(data)) }

// composeTestDefinition is an inline engineer definition with three cards
// that accept figures, a tabular card, a server-only section and a hidden
// card.
func composeTestDefinition() ReportDefinition {
	return ReportDefinition{Name: "Composed", BaseProfile: "engineer", Blocks: []ReportBlockRef{
		{ID: "b1", Block: "card.timeline", Title: "Timeline"},
		{ID: "b2", Block: "card.kpi_scorecard"},
		{ID: "b3", Block: "section.verdict"},
		{ID: "b4", Block: "card.time_anatomy"},
		{ID: "b5", Block: "card.sla_scoreboard", Hidden: true},
		{ID: "b6", Block: "card.network_phases"},
		{ID: "b7", Block: "card.browser"},
		{ID: "b8", Block: "card.llm"},
	}}
}

func normalizedComposeTestDefinition(t *testing.T) ReportDefinition {
	t.Helper()
	def, err := resolveComposeDefinition(composeTestDefinition())
	if err != nil {
		t.Fatal(err)
	}
	return def
}

func composeTestFigure(t *testing.T) SnapshotFigure {
	return SnapshotFigure{ID: "f", Title: "Throughput", Alt: "Throughput over the run", PNGB64: b64(composeTestPNG(t, 40, 20))}
}

const composeTestSVG = `<?xml version="1.0" encoding="UTF-8"?><svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="400" height="200" viewBox="0 0 400 200"><defs><linearGradient id="g"><stop offset="0" stop-color="#0f766e"/></linearGradient><style>.a{fill:url(#g)}</style></defs><rect class="a" width="400" height="200" fill="url(#g)"/><use href="#g"/><use xlink:href="#g"/><text x="4" y="12">P95 &lt; 300 ms</text></svg>`

func composeValidate(t *testing.T, snaps ...BlockSnapshot) ([]validatedSnapshot, error) {
	t.Helper()
	return validateBlockSnapshots(normalizedComposeTestDefinition(t), snaps)
}

// ---- PNG chunk helpers ------------------------------------------------------

func pngChunkTypes(t *testing.T, data []byte) []string {
	t.Helper()
	if !bytes.HasPrefix(data, pngSignature) {
		t.Fatal("not a PNG")
	}
	var types []string
	rest := data[len(pngSignature):]
	for len(rest) >= 12 {
		length := binary.BigEndian.Uint32(rest[:4])
		types = append(types, string(rest[4:8]))
		rest = rest[12+int(length):]
	}
	return types
}

func pngChunk(kind string, payload []byte) []byte {
	var out bytes.Buffer
	_ = binary.Write(&out, binary.BigEndian, uint32(len(payload)))
	out.WriteString(kind)
	out.Write(payload)
	crc := crc32.NewIEEE()
	crc.Write([]byte(kind))
	crc.Write(payload)
	_ = binary.Write(&out, binary.BigEndian, crc.Sum32())
	return out.Bytes()
}

// pngWithChunksAfterIHDR inserts chunks right after IHDR.
func pngWithChunksAfterIHDR(data []byte, chunks ...[]byte) []byte {
	ihdrEnd := len(pngSignature) + 8 + 13 + 4
	var out bytes.Buffer
	out.Write(data[:ihdrEnd])
	for _, chunk := range chunks {
		out.Write(chunk)
	}
	out.Write(data[ihdrEnd:])
	return out.Bytes()
}

// pngBomb is a tiny PNG whose header claims width x height pixels.
func pngBomb(width, height uint32) []byte {
	var out bytes.Buffer
	out.Write(pngSignature)
	header := make([]byte, 13)
	binary.BigEndian.PutUint32(header[0:4], width)
	binary.BigEndian.PutUint32(header[4:8], height)
	header[8], header[9] = 8, 2
	out.Write(pngChunk("IHDR", header))
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	_, _ = zw.Write(make([]byte, 1024))
	_ = zw.Close()
	out.Write(pngChunk("IDAT", compressed.Bytes()))
	out.Write(pngChunk("IEND", nil))
	return out.Bytes()
}

// ---- EX2.1 validation -------------------------------------------------------

func TestComposeRejectsMalformedOrOversizedFigures(t *testing.T) {
	validPNG := b64(composeTestPNG(t, 40, 20))
	figure := func(mutate func(*SnapshotFigure)) BlockSnapshot {
		f := composeTestFigure(t)
		mutate(&f)
		return BlockSnapshot{Ref: "b1", Figures: []SnapshotFigure{f}}
	}
	oversizedPNG := append(append([]byte{}, pngSignature...), make([]byte, maxComposePNGBytes)...)
	validDecoded := composeTestPNG(t, 40, 20)
	truncated := validDecoded[:len(validDecoded)-20]
	facts := func(n int) []SnapshotFact {
		out := make([]SnapshotFact, n)
		for i := range out {
			out[i] = SnapshotFact{Label: fmt.Sprintf("F%d", i), Value: "1"}
		}
		return out
	}
	table := func(cols, rows int) SnapshotTable {
		tbl := SnapshotTable{}
		for c := 0; c < cols; c++ {
			tbl.Columns = append(tbl.Columns, SnapshotColumn{Label: fmt.Sprintf("c%d", c)})
		}
		for r := 0; r < rows; r++ {
			tbl.Rows = append(tbl.Rows, make([]string, cols))
		}
		return tbl
	}
	figures := func(n int) []SnapshotFigure {
		out := make([]SnapshotFigure, n)
		for i := range out {
			out[i] = composeTestFigure(t)
		}
		return out
	}
	cases := []struct {
		name  string
		snaps []BlockSnapshot
		want  string
	}{
		{"svg over the cap", []BlockSnapshot{figure(func(f *SnapshotFigure) {
			f.SVGB64 = strings.Repeat("A", base64.StdEncoding.EncodedLen(maxComposeSVGBytes)+4)
		})}, "svg_b64 is more than"},
		{"png missing", []BlockSnapshot{figure(func(f *SnapshotFigure) { f.PNGB64 = "" })}, "png_b64 is required"},
		{"png not base64", []BlockSnapshot{figure(func(f *SnapshotFigure) { f.PNGB64 = "!!!!" })}, "not valid base64"},
		{"png not a png", []BlockSnapshot{figure(func(f *SnapshotFigure) { f.PNGB64 = b64s("GIF89a....") })}, "not a PNG"},
		{"png over 1 MiB", []BlockSnapshot{figure(func(f *SnapshotFigure) { f.PNGB64 = b64(oversizedPNG) })}, "more than"},
		{"png wider than 2000", []BlockSnapshot{figure(func(f *SnapshotFigure) { f.PNGB64 = b64(composeTestPNG(t, 2001, 1)) })}, "at most 2000 x 2000"},
		{"png decompression bomb", []BlockSnapshot{figure(func(f *SnapshotFigure) { f.PNGB64 = b64(pngBomb(100000, 100000)) })}, "at most 2000 x 2000"},
		{"png zero pixels", []BlockSnapshot{figure(func(f *SnapshotFigure) { f.PNGB64 = b64(pngBomb(0, 10)) })}, "PNG"},
		{"png truncated", []BlockSnapshot{figure(func(f *SnapshotFigure) { f.PNGB64 = b64(truncated) })}, "not a valid PNG"},
		{"alt missing", []BlockSnapshot{figure(func(f *SnapshotFigure) { f.Alt = " " })}, "alt is required"},
		{"negative width", []BlockSnapshot{figure(func(f *SnapshotFigure) { f.Width = -1 })}, "width and height"},
		{"facts over 24", []BlockSnapshot{{Ref: "b2", Facts: facts(25)}}, "at most 24 facts"},
		{"fact label over 128", []BlockSnapshot{{Ref: "b2", Facts: []SnapshotFact{{Label: strings.Repeat("a", 129), Value: "1"}}}}, "label is 129 bytes"},
		{"fact value over 256", []BlockSnapshot{{Ref: "b2", Facts: []SnapshotFact{{Label: "a", Value: strings.Repeat("a", 257)}}}}, "value is 257 bytes"},
		{"fact label empty", []BlockSnapshot{{Ref: "b2", Facts: []SnapshotFact{{Label: " ", Value: "1"}}}}, "label is required"},
		{"fact unknown tone", []BlockSnapshot{{Ref: "b2", Facts: []SnapshotFact{{Label: "a", Value: "1", Tone: "red"}}}}, "tone"},
		{"tables over 6", []BlockSnapshot{{Ref: "b2", Tables: []SnapshotTable{table(1, 1), table(1, 1), table(1, 1), table(1, 1), table(1, 1), table(1, 1), table(1, 1)}}}, "at most 6 tables"},
		{"rows over 200", []BlockSnapshot{{Ref: "b2", Tables: []SnapshotTable{table(1, 201)}}}, "at most 200 rows"},
		{"columns over 24", []BlockSnapshot{{Ref: "b2", Tables: []SnapshotTable{table(25, 1)}}}, "at most 24 columns"},
		{"no columns", []BlockSnapshot{{Ref: "b2", Tables: []SnapshotTable{{}}}}, "at least one column"},
		{"cell over 512", []BlockSnapshot{{Ref: "b2", Tables: []SnapshotTable{{Columns: []SnapshotColumn{{Label: "a"}}, Rows: [][]string{{strings.Repeat("x", 513)}}}}}}, "513 bytes"},
		{"ragged row", []BlockSnapshot{{Ref: "b2", Tables: []SnapshotTable{{Columns: []SnapshotColumn{{Label: "a"}, {Label: "b"}}, Rows: [][]string{{"1"}}}}}}, "1 cells for 2 columns"},
		{"notes over 8", []BlockSnapshot{{Ref: "b2", Facts: facts(1), Notes: make([]string, 9)}}, "at most 8 notes"},
		{"note over 1 KiB", []BlockSnapshot{{Ref: "b2", Facts: facts(1), Notes: []string{strings.Repeat("n", 1025)}}}, "1025 bytes"},
		{"scope over 512", []BlockSnapshot{{Ref: "b2", Facts: facts(1), Scope: strings.Repeat("s", 513)}}, "513 bytes"},
		{"figures over 6 per block", []BlockSnapshot{{Ref: "b1", Figures: figures(7)}}, "at most 6 figures"},
		{"figures over 24 per request", []BlockSnapshot{{Ref: "b1", Figures: figures(5)}, {Ref: "b4", Figures: figures(5)}, {Ref: "b6", Figures: figures(5)}, {Ref: "b7", Figures: figures(5)}, {Ref: "b8", Figures: figures(5)}}, "at most 24 figures"},
		{"control character in label", []BlockSnapshot{{Ref: "b2", Facts: []SnapshotFact{{Label: "a\x1eapexload-chart:x", Value: "1"}}}}, "control character"},
		{"newline in a fact", []BlockSnapshot{{Ref: "b2", Facts: []SnapshotFact{{Label: "a\nb", Value: "1"}}}}, "control character"},
		{"bidi override in a cell", []BlockSnapshot{{Ref: "b2", Tables: []SnapshotTable{{Columns: []SnapshotColumn{{Label: "a"}}, Rows: [][]string{{"abc\u202Edef"}}}}}}, "U+202E"},
		{"invalid UTF-8", []BlockSnapshot{{Ref: "b2", Facts: []SnapshotFact{{Label: "\xc3\x28", Value: "1"}}}}, "UTF-8"},
		{"captured_at not RFC 3339", []BlockSnapshot{{Ref: "b2", Facts: facts(1), CapturedAt: "yesterday"}}, "RFC 3339"},
		{"unknown ref", []BlockSnapshot{{Ref: "nope", Facts: facts(1)}}, "names no block"},
		{"duplicate ref", []BlockSnapshot{{Ref: "b2", Facts: facts(1)}, {Ref: "b2", Facts: facts(1)}}, "used twice"},
		{"part the card does not accept", []BlockSnapshot{{Ref: "b2", Figures: []SnapshotFigure{composeTestFigure(t)}}}, "does not accept figures"},
		{"too many snapshots", make([]BlockSnapshot, maxComposeSnapshots+1), "at most 40 snapshots"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := composeValidate(t, tc.snaps...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one containing %q", err, tc.want)
			}
			var snapshotErr *composeSnapshotError
			if !errors.As(err, &snapshotErr) {
				t.Fatalf("error %v is not a snapshot rule error", err)
			}
		})
	}

	// The accepted shapes: a safe SVG (fragment hrefs and url(#id)), a PNG
	// alone, and the per-block and per-request maxima.
	accepted, err := composeValidate(t,
		figure(func(f *SnapshotFigure) { f.SVGB64 = b64s(composeTestSVG) }),
		BlockSnapshot{Ref: "b4", Figures: figures(6)},
		BlockSnapshot{Ref: "b6", Figures: figures(6)},
		BlockSnapshot{Ref: "b7", Figures: figures(6)},
		BlockSnapshot{Ref: "b8", Figures: []SnapshotFigure{{Alt: "PNG only", PNGB64: validPNG}}},
		BlockSnapshot{Ref: "b2", Facts: facts(24), Tables: []SnapshotTable{table(24, 200)}, Notes: []string{"line one\nline two"}, CapturedAt: "2026-12-06T11:59:00Z"},
	)
	if err != nil {
		t.Fatalf("valid snapshots refused: %v", err)
	}
	if len(accepted) != 6 || accepted[0].Ref != "b1" || accepted[1].Ref != "b2" {
		t.Fatalf("accepted = %d snapshots in order %v", len(accepted), []string{accepted[0].Ref, accepted[1].Ref})
	}
	if figure := accepted[0].Figures[0]; figure.Width != 40 || figure.Height != 20 || figure.ChartID != "captured-1-1" {
		t.Fatalf("figure = %+v", figure)
	}
}

func TestComposeRefusesSnapshotsForServerOnlyBlocks(t *testing.T) {
	for _, id := range reportServerOnlySections {
		def, err := resolveComposeDefinition(ReportDefinition{Name: "S", BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: reportBlockSectionPrefix + id}}})
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if _, err := validateBlockSnapshots(def, []BlockSnapshot{{Ref: "b1", Facts: []SnapshotFact{{Label: "a", Value: "b"}}}}); err == nil || !strings.Contains(err.Error(), "archive only") {
			t.Fatalf("%s: error = %v", id, err)
		}
		// Even an empty or hidden one.
		def.Blocks[0].Hidden = true
		def.Blocks = append(def.Blocks, ReportBlockRef{ID: "b2", Block: "card.timeline"})
		if _, err := validateBlockSnapshots(def, []BlockSnapshot{{Ref: "b1"}}); err == nil {
			t.Fatalf("%s: a hidden server-only block took a snapshot", id)
		}
	}
	// A section block that is not server-only takes none either.
	def, err := resolveComposeDefinition(ReportDefinition{Name: "S", BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "section.graphs"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validateBlockSnapshots(def, []BlockSnapshot{{Ref: "b1", Facts: []SnapshotFact{{Label: "a", Value: "b"}}}}); err == nil || !strings.Contains(err.Error(), "server section") {
		t.Fatalf("section.graphs: error = %v", err)
	}
	// A definition over the audit profile takes no snapshot, even for a card.
	audit, err := resolveComposeDefinition(ReportDefinition{Name: "A", BaseProfile: "audit", Blocks: []ReportBlockRef{{ID: "b1", Block: "card.timeline"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validateBlockSnapshots(audit, []BlockSnapshot{{Ref: "b1"}}); err == nil || !strings.Contains(err.Error(), "audit") {
		t.Fatalf("audit: error = %v", err)
	}
	if got, err := validateBlockSnapshots(audit, nil); err != nil || got != nil {
		t.Fatalf("audit without snapshots: %v %v", got, err)
	}
}

func TestComposeReencodesPNG(t *testing.T) {
	source := composeTestPNG(t, 30, 12)
	// Ancillary text, a color profile and an APNG animation control chunk.
	hostile := pngWithChunksAfterIHDR(source,
		pngChunk("tEXt", []byte("Comment\x00<script>alert(1)</script>")),
		pngChunk("acTL", []byte{0, 0, 0, 2, 0, 0, 0, 0}),
		pngChunk("gAMA", []byte{0, 0, 177, 143}),
	)
	if types := pngChunkTypes(t, hostile); !strings.Contains(strings.Join(types, ","), "tEXt") {
		t.Fatalf("fixture chunks = %v", types)
	}
	got, err := composeValidate(t, BlockSnapshot{Ref: "b1", Figures: []SnapshotFigure{{Alt: "a", Width: 9999, Height: 1, PNGB64: b64(hostile)}}})
	if err != nil {
		t.Fatal(err)
	}
	figure := got[0].Figures[0]
	// The hostile bytes are not passed through; the output is what Go's
	// encoder makes of the pixels alone.
	if bytes.Equal(figure.PNG, hostile) || len(figure.PNG) >= len(hostile) {
		t.Fatal("the PNG was passed through")
	}
	for _, data := range [][]byte{figure.PNG, figure.Document.PNG} {
		for _, kind := range pngChunkTypes(t, data) {
			if kind != "IHDR" && kind != "IDAT" && kind != "IEND" {
				t.Fatalf("re-encoded PNG carries chunk %q", kind)
			}
		}
	}
	if bytes.Contains(figure.PNG, []byte("<script>")) {
		t.Fatal("ancillary text survived")
	}
	// Real dimensions replace the claimed ones; the pixels survive.
	if figure.Width != 30 || figure.Height != 12 {
		t.Fatalf("dimensions %dx%d", figure.Width, figure.Height)
	}
	want, _ := png.Decode(bytes.NewReader(source))
	have, err := png.Decode(bytes.NewReader(figure.PNG))
	if err != nil {
		t.Fatal(err)
	}
	// Opaque pixels survive exactly; translucent ones are composited onto
	// white (the documents have no alpha).
	for _, point := range []image.Point{{1, 0}, {28, 11}} {
		wr, wg, wb, wa := want.At(point.X, point.Y).RGBA()
		hr, hg, hb, ha := have.At(point.X, point.Y).RGBA()
		if wr != hr || wg != hg || wb != hb || wa != ha {
			t.Fatalf("pixel %v changed", point)
		}
	}
	if _, _, _, alpha := have.At(0, 0).RGBA(); alpha != 0xffff {
		t.Fatal("a translucent pixel was not composited")
	}
	if r, _, _, _ := have.At(0, 0).RGBA(); r>>8 <= 180 {
		t.Fatal("a translucent pixel was not composited onto white")
	}
	// One encode serves the HTML and Word when no padding is needed.
	if !bytes.Equal(figure.PNG, figure.Document.PNG) {
		t.Fatal("the figure was encoded twice")
	}
	// A tall figure is padded for the documents so it fits a page; the
	// RGB stream matches its size.
	tall, err := composeValidate(t, BlockSnapshot{Ref: "b1", Figures: []SnapshotFigure{{Alt: "tall", PNGB64: b64(composeTestPNG(t, 10, 1200))}}})
	if err != nil {
		t.Fatal(err)
	}
	doc := tall[0].Figures[0].Document
	if doc.Height != 1200 || float64(doc.Height)/float64(doc.Width) > composeDocumentMaxAspect+0.01 {
		t.Fatalf("document chart %dx%d", doc.Width, doc.Height)
	}
	reader, err := zlib.NewReader(bytes.NewReader(doc.RGB))
	if err != nil {
		t.Fatal(err)
	}
	pixels, _ := io.ReadAll(reader)
	if len(pixels) != doc.Width*doc.Height*3 {
		t.Fatalf("RGB stream is %d bytes for %dx%d", len(pixels), doc.Width, doc.Height)
	}
}

func TestComposeIgnoresHiddenAndEmptySnapshots(t *testing.T) {
	// b5 is hidden: its snapshot is not even decoded.
	got, err := composeValidate(t,
		BlockSnapshot{Ref: "b5", Facts: []SnapshotFact{{Label: "x"}}, Figures: []SnapshotFigure{{PNGB64: "not even base64"}}},
		BlockSnapshot{Ref: "b2", Scope: "only a scope", Notes: []string{"and a note"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("hidden or empty snapshots were kept: %+v", got)
	}
}

func TestComposeTimeZone(t *testing.T) {
	for _, name := range []string{"", "UTC", "America/Chicago", "Etc/GMT+5"} {
		if _, err := composeTimeZone(name); err != nil {
			t.Fatalf("%q: %v", name, err)
		}
	}
	for _, name := range []string{"Local", "local", "Mars/Olympus", "../../etc/passwd", "/etc/localtime", "America/Chicago\x00", strings.Repeat("A", 65), "America\\Chicago"} {
		if _, err := composeTimeZone(name); err == nil {
			t.Fatalf("%q was accepted", name)
		}
	}
}

func TestResolveComposeDefinition(t *testing.T) {
	builtin, err := resolveComposeDefinition(ReportDefinition{ID: "builtin:engineer"})
	if err != nil || builtin.ID != "builtin:engineer" || len(builtin.Blocks) == 0 {
		t.Fatalf("builtin by id: %+v %v", builtin, err)
	}
	same, _ := lookupBuiltinReportDefinition("builtin:engineer")
	if _, err := resolveComposeDefinition(same); err != nil {
		t.Fatalf("the builtin inline: %v", err)
	}
	changed := same
	changed.Blocks = append([]ReportBlockRef(nil), same.Blocks[:2]...)
	if _, err := resolveComposeDefinition(changed); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("a changed builtin: %v", err)
	}
	for _, id := range []string{"0b8c6a3e-template", "builtin:nope"} {
		if _, err := resolveComposeDefinition(ReportDefinition{ID: id, Name: "x", BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "card.timeline"}}}); err == nil {
			t.Fatalf("%q was accepted", id)
		}
	}
	inline, err := resolveComposeDefinition(ReportDefinition{BaseProfile: "Executive", Blocks: []ReportBlockRef{{ID: "b1", Block: "card.timeline"}}})
	if err != nil || inline.Name == "" || inline.BaseProfile != "executive" {
		t.Fatalf("inline: %+v %v", inline, err)
	}
	if _, err := resolveComposeDefinition(ReportDefinition{BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "card.nope"}}}); err == nil {
		t.Fatal("an unknown block was accepted")
	}
	// Inline free text gets the snapshot text rule: a title that would be a
	// text-PDF chart marker, a control character in a name or a view entry.
	for _, def := range []ReportDefinition{
		{BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "section.errors", Title: "\x1eapexload-chart:throughput"}}},
		{Name: "a\x07b", BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "section.errors"}}},
		{BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "card.timeline", View: &ReportBlockView{Transactions: []string{"checkout\x00"}}}}},
	} {
		if _, err := resolveComposeDefinition(def); err == nil || !strings.Contains(err.Error(), "control character") {
			t.Fatalf("%+v: error = %v", def, err)
		}
	}
	if _, err := resolveComposeDefinition(ReportDefinition{BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "section.errors", Note: "line one\nline two"}}}); err != nil {
		t.Fatalf("a multi-line note was refused: %v", err)
	}
}

// ---- EX2.2 rendering --------------------------------------------------------

func composeProfileForTest(t *testing.T, def ReportDefinition, snaps []BlockSnapshot, provenance composeProvenance) RunArchiveReportProfile {
	t.Helper()
	validated, err := validateBlockSnapshots(def, snaps)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := reportProfileForComposition(def, buildCapturedBlocks(def, validated, provenance))
	if err != nil {
		t.Fatal(err)
	}
	return profile
}

func testComposeProvenance() composeProvenance {
	return composeProvenance{Actor: "Ada Analyst", ReceivedAt: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC), Location: time.UTC}
}

func TestComposeEscapesSnapshotText(t *testing.T) {
	pinReportGeneratedAt(t)
	const attack = `<script>alert(1)</script><img src=x onerror=alert(2)>"'&`
	def := normalizedComposeTestDefinition(t)
	def.Blocks[1].Title = attack
	def.Blocks[1].Note = attack
	f := composeTestFigure(t)
	f.Title, f.Alt = attack, attack
	snaps := []BlockSnapshot{
		{Ref: "b1", Scope: attack, Figures: []SnapshotFigure{f}},
		{Ref: "b2", Scope: attack, Facts: []SnapshotFact{{Label: attack, Value: attack}, {Label: "|a|b|", Value: "|"}},
			Tables: []SnapshotTable{{Caption: attack, Columns: []SnapshotColumn{{Label: attack}, {Label: "n", Numeric: true}}, Rows: [][]string{{"=HYPERLINK(\"https://evil.example\")", "-12.5"}, {attack, "+cmd"}}}},
			Notes:  []string{attack}},
	}
	profile := composeProfileForTest(t, def, snaps, testComposeProvenance())
	body, err := renderRunArchiveHTMLReportForProfile(consistencyMatrixReport(), profile, nil, consistencyMatrixManifest())
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	for _, raw := range []string{"<script>alert(1)", "<img src=x", "onerror=alert(2)>"} {
		if strings.Contains(html, raw) {
			t.Fatalf("raw markup %q reached the document", raw)
		}
	}
	if !strings.Contains(html, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatal("the escaped text is missing")
	}
	if strings.Count(html, `data-report-section="captured-`) != 2 {
		t.Fatal("captured sections are missing")
	}

	// Word: the document part is well-formed XML and carries the text.
	var docx bytes.Buffer
	if err := writeRunArchiveReportDOCXForProfile(consistencyMatrixReport(), &docx, profile, nil, consistencyMatrixManifest()); err != nil {
		t.Fatal(err)
	}
	document := docxPart(t, docx.Bytes(), "word/document.xml")
	decoder := xml.NewDecoder(bytes.NewReader(document))
	for {
		if _, err := decoder.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("document.xml is not well-formed: %v", err)
		}
	}
	if !bytes.Contains(document, []byte("&lt;script&gt;alert(1)&lt;/script&gt;")) {
		t.Fatal("Word lost the text")
	}

	// CSV: client text never becomes a formula.
	var out bytes.Buffer
	if err := writeRunArchiveReportCSVForProfile(consistencyMatrixReport(), &out, profile, nil, consistencyMatrixManifest()); err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(&out).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	sawHyperlink := false
	for _, record := range records {
		if !strings.HasPrefix(record[0], "captured-") {
			continue
		}
		for _, cell := range record {
			if trimmed := strings.TrimSpace(cell); trimmed != "" && strings.ContainsRune("=+@", rune(trimmed[0])) {
				t.Fatalf("formula cell %q in %v", cell, record)
			}
		}
		if strings.Contains(record[3], "HYPERLINK") {
			sawHyperlink = record[3] == `'=HYPERLINK("https://evil.example")`
		}
		if record[3] == "-12.5" {
			continue
		}
	}
	if !sawHyperlink {
		t.Fatal("the formula cell was not neutralized as expected")
	}

	// PDF: a client line shaped like a table row stays text.
	lines := buildRunArchiveReportPDFLines(consistencyMatrixReport(), profile, nil, consistencyMatrixManifest())
	for _, line := range lines {
		if _, table := parseReportTableLine(line); table && strings.Contains(line, "|a|b|") {
			t.Fatalf("client line parsed as a table: %q", line)
		}
	}
}

func docxPart(t *testing.T, data []byte, name string) []byte {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range archive.File {
		if file.Name == name {
			reader, err := file.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			body, err := io.ReadAll(reader)
			if err != nil {
				t.Fatal(err)
			}
			return body
		}
	}
	t.Fatalf("no %s in the package", name)
	return nil
}

var composeImgPattern = regexp.MustCompile(`<img data-chart-id="([^"]+)" alt="[^"]*"(?: title="[^"]*")? src="([^"]+)"`)

func TestComposeEmitsFiguresOnlyAsDataImages(t *testing.T) {
	pinReportGeneratedAt(t)
	const marker = "client-svg-marker-7f3a"
	def := normalizedComposeTestDefinition(t)
	withSVG := composeTestFigure(t)
	withSVG.SVGB64 = b64s(strings.Replace(composeTestSVG, `<defs>`, `<defs><g id="`+marker+`"/>`, 1))
	pngOnly := composeTestFigure(t)
	profile := composeProfileForTest(t, def, []BlockSnapshot{{Ref: "b1", Figures: []SnapshotFigure{withSVG, pngOnly}}}, testComposeProvenance())
	body, err := renderRunArchiveHTMLReportForProfile(consistencyMatrixReport(), profile, nil, consistencyMatrixManifest())
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	if strings.Contains(html, marker) {
		t.Fatal("client SVG markup reached the document inline")
	}
	start := strings.Index(html, `data-report-section="captured-1"`)
	end := strings.Index(html[start:], "</section>")
	block := html[start : start+end]
	if strings.Contains(block, "<svg") {
		t.Fatal("the captured block holds inline svg")
	}
	matches := composeImgPattern.FindAllStringSubmatch(block, -1)
	if len(matches) != 2 || !strings.Contains(block, `<div class="charts">`) {
		t.Fatalf("figures = %v", matches)
	}
	// html/template writes "+" in the attribute as a character reference,
	// which the browser decodes.
	for _, match := range matches {
		match[2] = stdhtml.UnescapeString(match[2])
	}
	// A client SVG is ignored: the figure is the re-encoded PNG too.
	if matches[0][1] != "captured-1-1" || !strings.HasPrefix(matches[0][2], "data:image/png;base64,") {
		t.Fatalf("svg figure = %v", matches[0])
	}
	if strings.Contains(stdhtml.UnescapeString(html), "image/svg") {
		t.Fatal("client SVG reached the document")
	}
	if matches[1][1] != "captured-1-2" || !strings.HasPrefix(matches[1][2], "data:image/png;base64,") {
		t.Fatalf("png figure = %v", matches[1])
	}
	// The data URI holds the re-encoded PNG (re-encoding is deterministic),
	// not the client's bytes.
	validated, err := validateBlockSnapshots(def, []BlockSnapshot{{Ref: "b1", Figures: []SnapshotFigure{withSVG, pngOnly}}})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(matches[1][2], "data:image/png;base64,"))
	if err != nil || !bytes.Equal(decoded, validated[0].Figures[1].PNG) {
		t.Fatal("the PNG data URI is not the re-encoded PNG")
	}
}

func TestComposeStampsProvenance(t *testing.T) {
	chicago, _ := time.LoadLocation("America/Chicago")
	provenance := composeProvenance{Actor: "Ada", ReceivedAt: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC), Location: chicago}
	if got := provenance.statement("Transactions; steady state"); got != "Dashboard view captured by Ada at Dec 6, 2026, 6:00:00 AM America/Chicago; Transactions; steady state." {
		t.Fatalf("statement = %q", got)
	}
	if got := (composeProvenance{ReceivedAt: provenance.ReceivedAt}).statement(""); got != "Dashboard view captured by an unidentified user at Dec 6, 2026, 12:00:00 PM UTC." {
		t.Fatalf("statement = %q", got)
	}
	if got := composeActorName("", "user\x00\u202Ename"); got != "username" {
		t.Fatalf("actor = %q", got)
	}
}

func TestComposeFallsBackWithoutSnapshot(t *testing.T) {
	pinReportGeneratedAt(t)
	def := normalizedComposeTestDefinition(t)
	render := func(snaps []BlockSnapshot) string {
		profile := composeProfileForTest(t, def, snaps, testComposeProvenance())
		body, err := renderRunArchiveHTMLReportForProfile(consistencyMatrixReport(), profile, nil, consistencyMatrixManifest())
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	plain := render(nil)
	if reportSectionMarkerCount(plain, "graphs") != 1 || strings.Contains(plain, `data-report-section="captured-`) {
		t.Fatal("without a snapshot the timeline does not fall back to graphs")
	}
	if empty := render([]BlockSnapshot{{Ref: "b1", Scope: "x"}}); empty != plain {
		t.Fatal("an empty snapshot is not treated as absent")
	}
	captured := render([]BlockSnapshot{{Ref: "b1", Figures: []SnapshotFigure{composeTestFigure(t)}}})
	if reportSectionMarkerCount(captured, "graphs") != 0 || reportSectionMarkerCount(captured, "captured-1") != 1 {
		t.Fatal("the captured block does not replace the fallback")
	}
	// The captured block keeps the definition's position and title.
	if strings.Index(captured, `data-report-section="captured-1"`) > strings.Index(captured, `data-report-section="technical_overview"`) {
		t.Fatal("the captured block moved")
	}
	if !strings.Contains(captured, "<h2>Timeline</h2>") {
		t.Fatal("the block title is missing")
	}
}

// ---- EX2.3 PDF and Word -----------------------------------------------------

func TestComposeDOCXEmbedsClientPNG(t *testing.T) {
	pinReportGeneratedAt(t)
	def, err := resolveComposeDefinition(ReportDefinition{Name: "W", BaseProfile: "engineer", Blocks: []ReportBlockRef{
		{ID: "x", Block: "card.network_phases"}, {ID: "y", Block: "card.browser"}, {ID: "z", Block: "section.errors"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	snaps := []BlockSnapshot{
		{Ref: "y", Figures: []SnapshotFigure{{Title: "Second", Alt: "b", PNGB64: b64(composeTestPNG(t, 50, 10))}, {Title: "Third", Alt: "c", PNGB64: b64(composeTestPNG(t, 60, 10))}}},
		{Ref: "x", Figures: []SnapshotFigure{{Title: "First", Alt: "a", PNGB64: b64(composeTestPNG(t, 40, 10))}}},
	}
	validated, err := validateBlockSnapshots(def, snaps)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := reportProfileForComposition(def, buildCapturedBlocks(def, validated, testComposeProvenance()))
	if err != nil {
		t.Fatal(err)
	}
	var docx bytes.Buffer
	if err := writeRunArchiveReportDOCXForProfile(consistencyMatrixReport(), &docx, profile, nil, consistencyMatrixManifest()); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(docx.Bytes()), int64(docx.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var media []string
	for _, file := range archive.File {
		if strings.HasPrefix(file.Name, "word/media/chart-") {
			media = append(media, file.Name)
		}
	}
	sort.Strings(media)
	if !reflect.DeepEqual(media, []string{"word/media/chart-1.png", "word/media/chart-2.png", "word/media/chart-3.png"}) {
		t.Fatalf("media = %v", media)
	}
	// Document order: block x (First), then block y (Second, Third).
	want := []validatedFigure{validated[0].Figures[0], validated[1].Figures[0], validated[1].Figures[1]}
	for index, figure := range want {
		if !bytes.Equal(docxPart(t, docx.Bytes(), fmt.Sprintf("word/media/chart-%d.png", index+1)), figure.Document.PNG) {
			t.Fatalf("media part %d is not %s", index+1, figure.Title)
		}
	}
	document := string(docxPart(t, docx.Bytes(), "word/document.xml"))
	first, second, third := strings.Index(document, `r:embed="rId4"`), strings.Index(document, `r:embed="rId5"`), strings.Index(document, `r:embed="rId6"`)
	if first < 0 || !(first < second && second < third) {
		t.Fatalf("drawings out of order: %d %d %d", first, second, third)
	}
	if !strings.Contains(document, `name="First"`) {
		t.Fatal("the figure title is not the drawing name")
	}
}

// TestProfileDOCXUnchanged: a profile's Word output is the same through the
// definition path with no captured blocks, and the converter's img handling
// leaves a document without captured figures alone. (The bytes were also
// compared by hash before and after EX2.)
func TestProfileDOCXUnchanged(t *testing.T) {
	pinReportGeneratedAt(t)
	for _, id := range []string{"executive", "engineer", "audit"} {
		profile, _ := lookupRunArchiveReportProfile(id)
		builtin, _ := lookupBuiltinReportDefinition("builtin:" + id)
		composed, err := reportProfileForComposition(builtin, nil)
		if err != nil {
			t.Fatal(err)
		}
		var direct, viaCompose bytes.Buffer
		if err := writeRunArchiveReportDOCXForProfile(consistencyMatrixReport(), &direct, profile, nil, consistencyMatrixManifest()); err != nil {
			t.Fatal(err)
		}
		if err := writeRunArchiveReportDOCXForProfile(consistencyMatrixReport(), &viaCompose, composed, nil, consistencyMatrixManifest()); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(direct.Bytes(), viaCompose.Bytes()) {
			t.Fatalf("%s: Word output differs", id)
		}
		charts, err := buildReportDocumentChartsForProfile(consistencyMatrixReport(), profile)
		if err != nil {
			t.Fatal(err)
		}
		for _, chart := range charts {
			if strings.HasPrefix(chart.ID, capturedSectionPrefix) {
				t.Fatalf("%s: a profile chart id uses the captured prefix", id)
			}
		}
	}
	for id := range reportSectionRegistry {
		if strings.HasPrefix(id, capturedSectionPrefix) {
			t.Fatalf("registry section %q uses the captured prefix", id)
		}
	}
	// A captured figure's title never stands in for a server chart's.
	server := reportDocumentChart{ID: "throughput", Title: "Throughput (TPS)", Width: 10, Height: 5}
	hijack := reportDocumentChart{ID: "captured-1-1", Title: "Throughput (TPS)", Width: 10, Height: 5}
	body, _, err := convertReportHTMLToDOCXBody([]byte(`<html><body><div class="charts"><svg aria-label="Throughput (TPS)"></svg><img src="x"><img data-chart-id="unknown"></div></body></html>`), []reportDocumentChart{server, hijack})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `r:embed="rId4"`) || strings.Contains(string(body), `r:embed="rId5"`) {
		t.Fatalf("the aria-label lookup found the captured figure: %s", body)
	}
}

// TestComposePDFViaChromiumCarriesFigures prints a composed document through
// headless Chromium; like the other browser tests it runs only with
// APEXLOAD_BROWSER_TESTS=require.
func TestComposePDFViaChromiumCarriesFigures(t *testing.T) {
	switch strings.TrimSpace(os.Getenv("APEXLOAD_BROWSER_TESTS")) {
	case "require":
	case "", "auto", "skip":
		t.Skip("Chromium PDF rendering requires APEXLOAD_BROWSER_TESTS=require")
	default:
		t.Fatal("invalid APEXLOAD_BROWSER_TESTS value; use require, auto or skip")
	}
	def := normalizedComposeTestDefinition(t)
	f := composeTestFigure(t)
	f.SVGB64 = b64s(composeTestSVG)
	profile := composeProfileForTest(t, def, []BlockSnapshot{{Ref: "b1", Figures: []SnapshotFigure{f}}}, testComposeProvenance())
	pdf, err := renderRunArchiveReportPDFViaChromium(consistencyMatrixReport(), profile, nil, consistencyMatrixManifest())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF")) || len(pdf) < 1000 {
		t.Fatal("not a PDF")
	}
}

func TestComposeTextPDFFallbackEmbedsRaster(t *testing.T) {
	pinReportGeneratedAt(t)
	def := normalizedComposeTestDefinition(t)
	profile := composeProfileForTest(t, def, []BlockSnapshot{{Ref: "b1", Figures: []SnapshotFigure{{Alt: "raster", PNGB64: b64(composeTestPNG(t, 37, 23))}}}}, testComposeProvenance())
	var pdf bytes.Buffer
	if err := writeRunArchiveReportPDFForProfile(consistencyMatrixReport(), &pdf, profile.withFallbackNotice(reportComposeFallbackNotice), nil, consistencyMatrixManifest()); err != nil {
		t.Fatal(err)
	}
	body := pdf.String()
	if !strings.Contains(body, "/Subtype /Image /Width 37 /Height 23") {
		t.Fatal("the captured raster is not embedded")
	}
	firstPage := body[:strings.Index(body, "endstream")]
	if !strings.Contains(firstPage, "Notice: this PDF was produced by the built-in renderer") {
		t.Fatal("the fallback notice is not on the first page")
	}
	// The plain profile has no notice and the plan was copied, not shared.
	if profile.definition.Notice != "" {
		t.Fatal("withFallbackNotice changed the original plan")
	}
}

// ---- EX2.4 route ------------------------------------------------------------

func composeRequestBody(t *testing.T, request any) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(request); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func composeHTTP(t *testing.T, server *Server, path string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, body)
	req.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	reply := httptest.NewRecorder()
	server.mux.ServeHTTP(reply, req)
	return reply
}

func disableChromiumForTest(t *testing.T) {
	t.Helper()
	previous, previousCompose := reportPDFChromiumRenderer, reportComposePDFRenderer
	reportPDFChromiumRenderer = func(*RunArchiveReport, RunArchiveReportProfile, *ReportAnnotations, *TestRunManifest) ([]byte, error) {
		return nil, errors.New("chromium disabled in tests")
	}
	reportComposePDFRenderer = func([]byte, string) ([]byte, error) {
		return nil, errors.New("chromium disabled in tests")
	}
	t.Cleanup(func() { reportPDFChromiumRenderer, reportComposePDFRenderer = previous, previousCompose })
}

func TestComposeRouteRequiresProjectViewer(t *testing.T) {
	const path = "/api/v1/tests/{id}/report/compose"
	got, ok := accessRequirementFromRouteCatalog(http.MethodPost, "/api/v1/tests/native/report/compose")
	if !ok {
		t.Fatal("route is absent from the authorization catalog")
	}
	if got.ProjectLookup == nil || got.MaxBodyBytes != 8<<20 || !reflect.DeepEqual(got.ProjectRoles, []string{RoleViewer, RoleEditor, RoleProjectAdmin}) {
		t.Fatalf("access = %+v", got)
	}
	if _, ok := classifyRoute(http.MethodPost, path); !ok {
		t.Fatal("route is not classified")
	}
	pinReportGeneratedAt(t)
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	enableTrustedHeaderAuth(t, server)
	request := ComposeRequest{Definition: ReportDefinition{ID: "builtin:engineer"}}
	viewer := map[string]string{"X-Auth-Request-User": "compose-viewer", "X-APEXLoad-Project-Roles": storage.DefaultProjectID + "=" + RoleViewer}
	if reply := composeHTTP(t, server, "/api/v1/tests/native/report/compose", composeRequestBody(t, request), viewer); reply.Code != http.StatusOK {
		t.Fatalf("project viewer: status %d %s", reply.Code, reply.Body.String())
	}
	other := map[string]string{"X-Auth-Request-User": "compose-other", "X-APEXLoad-Project-Roles": "another-project=" + RoleEditor}
	if reply := composeHTTP(t, server, "/api/v1/tests/native/report/compose", composeRequestBody(t, request), other); reply.Code != http.StatusForbidden {
		t.Fatalf("another project's editor: status %d", reply.Code)
	}
	if reply := composeHTTP(t, server, "/api/v1/tests/native/report/compose", composeRequestBody(t, request), nil); reply.Code != http.StatusUnauthorized && reply.Code != http.StatusForbidden {
		t.Fatalf("anonymous: status %d", reply.Code)
	}
}

func TestComposeRouteBodyLimit(t *testing.T) {
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	// Through the server's full handler chain, which applies the body limit.
	send := func(size int) *httptest.ResponseRecorder {
		body := ComposeRequest{Definition: composeTestDefinition(), Snapshots: []BlockSnapshot{{Ref: "b2", Scope: strings.Repeat("x", size)}}}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tests/native/report/compose", composeRequestBody(t, body))
		req.Header.Set("Content-Type", "application/json")
		reply := httptest.NewRecorder()
		server.httpServer.Handler.ServeHTTP(reply, req)
		return reply
	}
	if reply := send(9 << 20); reply.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("9 MiB: status %d %s", reply.Code, reply.Body.String())
	}
	// Under 8 MiB the body is read and the snapshot rule refuses it.
	if reply := send(7 << 20); reply.Code != http.StatusBadRequest || !strings.Contains(reply.Body.String(), "bytes of snapshot text") {
		t.Fatalf("7 MiB: status %d %s", reply.Code, reply.Body.String())
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tests/native/report/compose", strings.NewReader("{}"))
	if limit := requestMaxBodyBytes(req); limit != reportComposeMaxBodyBytes {
		t.Fatalf("body limit %d", limit)
	}
}

func TestComposeRouteDoesNotPersist(t *testing.T) {
	pinReportGeneratedAt(t)
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	snapshot := func() string {
		var parts []string
		for _, profile := range []string{"executive", "engineer", "audit"} {
			saved, err := loadReportAnnotations(store, "native", profile)
			if err != nil {
				t.Fatal(err)
			}
			encoded, _ := json.Marshal(saved)
			parts = append(parts, string(encoded))
		}
		verdict, err := loadRunReportVerdict(store, "native")
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(verdict)
		return strings.Join(append(parts, string(encoded)), "|")
	}
	before := snapshot()
	request := ComposeRequest{Definition: composeTestDefinition(), Snapshots: []BlockSnapshot{{Ref: "b2", Facts: []SnapshotFact{{Label: "P95", Value: "120 ms"}}}}}
	for _, format := range []string{"html", "docx"} {
		if reply := composeHTTP(t, server, "/api/v1/tests/native/report/compose?format="+format, composeRequestBody(t, request), nil); reply.Code != http.StatusOK {
			t.Fatalf("%s: status %d %s", format, reply.Code, reply.Body.String())
		}
	}
	if after := snapshot(); after != before {
		t.Fatalf("compose changed stored state:\n%s\n%s", before, after)
	}
}

func TestComposeRouteMatchesGetForBuiltinWithoutSnapshots(t *testing.T) {
	pinReportGeneratedAt(t)
	disableChromiumForTest(t)
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	for _, profile := range []string{"executive", "engineer", "audit"} {
		request := ComposeRequest{Definition: ReportDefinition{ID: "builtin:" + profile}}
		for _, pair := range []struct{ get, format string }{
			{"/api/v1/tests/native/report?profile=" + profile, "html"},
			{"/api/v1/tests/native/archive/report?format=pdf&profile=" + profile, "pdf"},
			{"/api/v1/tests/native/archive/report?format=docx&profile=" + profile, "docx"},
		} {
			get := timeslotRequest(t, server, http.MethodGet, pair.get, nil)
			composed := composeHTTP(t, server, "/api/v1/tests/native/report/compose?format="+pair.format, composeRequestBody(t, request), nil)
			if get.Code != http.StatusOK || composed.Code != http.StatusOK {
				t.Fatalf("%s %s: status %d / %d %s", profile, pair.format, get.Code, composed.Code, composed.Body.String())
			}
			if !bytes.Equal(get.Body.Bytes(), composed.Body.Bytes()) {
				t.Fatalf("%s %s: the composed document differs from the GET", profile, pair.format)
			}
		}
	}
}

func TestComposeRouteRequestErrors(t *testing.T) {
	pinReportGeneratedAt(t)
	disableChromiumForTest(t)
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	route := "/api/v1/tests/native/report/compose"
	valid := ComposeRequest{Definition: composeTestDefinition()}
	cases := []struct {
		name  string
		path  string
		body  any
		code  int
		match string
	}{
		// EX6 adds PowerPoint: the error now names pptx, and pptx (rejected
		// before EX6) renders a deck — a zip, so the body starts "PK".
		{"unknown format", route + "?format=csv", valid, http.StatusBadRequest, "not html, light_html, pdf, docx or pptx"},
		{"pptx renders", route + "?format=pptx", valid, http.StatusOK, "PK"},
		{"unknown body field", route, map[string]any{"definition": valid.Definition, "actor": "mallory"}, http.StatusBadRequest, "unknown field"},
		{"stored template id", route, ComposeRequest{Definition: ReportDefinition{ID: "tmpl-1", Name: "T", BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "card.timeline"}}}}, http.StatusNotFound, "not found in the run's project"},
		{"bad time zone", route, ComposeRequest{Definition: valid.Definition, TimeZone: "Local"}, http.StatusBadRequest, "time_zone"},
		{"bad snapshot", route, ComposeRequest{Definition: valid.Definition, Snapshots: []BlockSnapshot{{Ref: "b3", Facts: []SnapshotFact{{Label: "a"}}}}}, http.StatusBadRequest, "archive only"},
		{"bad population", route + "?population=everything", valid, http.StatusBadRequest, "population"},
		{"empty body", route, nil, http.StatusBadRequest, "invalid request body"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body io.Reader = strings.NewReader("")
			if tc.body != nil {
				body = composeRequestBody(t, tc.body)
			}
			reply := composeHTTP(t, server, tc.path, body, nil)
			if reply.Code != tc.code || !strings.Contains(reply.Body.String(), tc.match) {
				t.Fatalf("status %d %s", reply.Code, reply.Body.String())
			}
		})
	}
	// A run without an archive answers as the GET route does.
	get := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/missing/report?profile=engineer", nil)
	composed := composeHTTP(t, server, "/api/v1/tests/missing/report/compose", composeRequestBody(t, valid), nil)
	if get.Code == http.StatusOK || get.Code != composed.Code || get.Body.String() != composed.Body.String() {
		t.Fatalf("no archive: GET %d %s / compose %d %s", get.Code, get.Body.String(), composed.Code, composed.Body.String())
	}
}

func TestComposeRouteRendersCapturedBlocks(t *testing.T) {
	pinReportGeneratedAt(t)
	disableChromiumForTest(t)
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	enableTrustedHeaderAuth(t, server)
	headers := map[string]string{"X-Auth-Request-User": "ada@example.test", "X-APEXLoad-Project-Roles": storage.DefaultProjectID + "=" + RoleViewer}
	figure := composeTestFigure(t)
	figure.SVGB64 = b64s(composeTestSVG)
	request := ComposeRequest{
		Definition: composeTestDefinition(),
		Snapshots:  []BlockSnapshot{{Ref: "b1", Scope: "Transactions · steady state", CapturedAt: "2026-12-06T11:59:30Z", Figures: []SnapshotFigure{figure}}, {Ref: "b2", Facts: []SnapshotFact{{Label: "P95", Value: "120 ms", Tone: "good"}}}},
		TimeZone:   "America/Chicago",
	}
	reply := composeHTTP(t, server, "/api/v1/tests/native/report/compose?format=html", composeRequestBody(t, request), headers)
	if reply.Code != http.StatusOK {
		t.Fatalf("status %d %s", reply.Code, reply.Body.String())
	}
	if reply.Header().Get("Content-Security-Policy") != reportComposeContentSecurityPolicy || !strings.Contains(reply.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("headers = %v", reply.Header())
	}
	html := reply.Body.String()
	// The actor is the request identity; the time is the server's receive
	// time in the viewer's zone; the header keeps UTC.
	if !strings.Contains(html, "Dashboard view captured by ada@example.test at Dec 6, 2026, 6:00:00 AM America/Chicago; Transactions · steady state.") {
		t.Fatal("the provenance line is missing or wrong")
	}
	if !strings.Contains(html, "Dec 6, 2026, 12:00:00 PM UTC") {
		t.Fatal("the header no longer states UTC")
	}
	// EX5.4: the composed export states its times in the viewer's zone and names it.
	if !strings.Contains(html, "Times are in America/Chicago (CST); generated Dec 6, 2026, 12:00:00 PM UTC.") || !strings.Contains(html, "Dec 6, 2026, 6:00:00 AM CST") {
		t.Fatal("the composed export does not state the viewer's zone")
	}
	for _, format := range []string{"pdf", "docx"} {
		reply := composeHTTP(t, server, "/api/v1/tests/native/report/compose?format="+format, composeRequestBody(t, request), headers)
		if reply.Code != http.StatusOK || reply.Body.Len() == 0 {
			t.Fatalf("%s: status %d %s", format, reply.Code, reply.Body.String())
		}
		if format == "pdf" && !strings.Contains(reply.Body.String(), "Notice: this PDF was produced by the built-in renderer") {
			t.Fatal("the PDF fallback has no notice")
		}
	}
	// Audit takes no snapshot through the route either.
	audit := ComposeRequest{Definition: ReportDefinition{ID: "builtin:audit"}, Snapshots: []BlockSnapshot{{Ref: "b1"}}}
	if reply := composeHTTP(t, server, "/api/v1/tests/native/report/compose", composeRequestBody(t, audit), headers); reply.Code != http.StatusBadRequest {
		t.Fatalf("audit with a snapshot: status %d", reply.Code)
	}
}

// ---- security review follow-ups --------------------------------------------

func TestComposeRequestWideCaps(t *testing.T) {
	table := func(cols, rows, cellBytes int) SnapshotTable {
		tbl := SnapshotTable{}
		for c := 0; c < cols; c++ {
			tbl.Columns = append(tbl.Columns, SnapshotColumn{Label: fmt.Sprintf("c%d", c)})
		}
		for r := 0; r < rows; r++ {
			row := make([]string, cols)
			for c := range row {
				row[c] = strings.Repeat("x", cellBytes)
			}
			tbl.Rows = append(tbl.Rows, row)
		}
		return tbl
	}
	full := table(24, 200, 1)
	// 4 x 4,800 cells in one block plus 1,200 in another: 20,400 > 20,000.
	if _, err := composeValidate(t, BlockSnapshot{Ref: "b2", Tables: []SnapshotTable{full, full, full, full}}, BlockSnapshot{Ref: "b4", Tables: []SnapshotTable{table(24, 50, 1)}}); err == nil || !strings.Contains(err.Error(), "table cells") {
		t.Fatalf("cells: %v", err)
	}
	// 2,100 cells of 512 bytes: over 1 MiB of text.
	if _, err := composeValidate(t, BlockSnapshot{Ref: "b2", Tables: []SnapshotTable{table(21, 100, 512)}}); err == nil || !strings.Contains(err.Error(), "bytes of snapshot text") {
		t.Fatalf("text: %v", err)
	}
	// Five 2000 x 2000 figures: 20M pixels > 16M.
	big := b64(composeTestPNG(t, 2000, 2000))
	figures := make([]SnapshotFigure, 5)
	for i := range figures {
		figures[i] = SnapshotFigure{Alt: "big", PNGB64: big}
	}
	if _, err := composeValidate(t, BlockSnapshot{Ref: "b1", Figures: figures}); err == nil || !strings.Contains(err.Error(), "decoded pixels") {
		t.Fatalf("pixels: %v", err)
	}
	// At the caps.
	if _, err := composeValidate(t, BlockSnapshot{Ref: "b2", Tables: []SnapshotTable{full, full, full, full}}, BlockSnapshot{Ref: "b4", Tables: []SnapshotTable{table(20, 40, 1)}}, BlockSnapshot{Ref: "b1", Figures: figures[:4]}); err != nil {
		t.Fatalf("at the caps: %v", err)
	}
}

func TestComposeNeverServesClientSVG(t *testing.T) {
	pinReportGeneratedAt(t)
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	var printed string
	previous := reportComposePDFRenderer
	reportComposePDFRenderer = func(html []byte, label string) ([]byte, error) {
		printed = string(html)
		return []byte("%PDF-fake"), nil
	}
	t.Cleanup(func() { reportComposePDFRenderer = previous })
	// An SVG that would hang a reader's renderer: nested mask and clip-path
	// references, a CSS blur filter and an infinite animation.
	const hostile = `<svg xmlns="http://www.w3.org/2000/svg"><style>@keyframes k{to{opacity:0}} rect{animation:k 1s infinite;filter:blur(99px)}</style><mask id="m0"><rect/></mask><mask id="m1"><rect mask="url(#m0)"/><rect mask="url(#m0)"/></mask><clipPath id="c"><rect clip-path="url(#m1)"/></clipPath><rect mask="url(#m1)" clip-path="url(#c)"/></svg>`
	figure := composeTestFigure(t)
	figure.SVGB64 = b64s(hostile)
	request := ComposeRequest{Definition: composeTestDefinition(), Snapshots: []BlockSnapshot{{Ref: "b1", Figures: []SnapshotFigure{figure}}}}
	reply := composeHTTP(t, server, "/api/v1/tests/native/report/compose?format=pdf", composeRequestBody(t, request), nil)
	if reply.Code != http.StatusOK || reply.Body.String() != "%PDF-fake" {
		t.Fatalf("status %d %s", reply.Code, reply.Body.String())
	}
	// Chromium is handed the HTML the handler rendered: rasters only.
	if strings.Contains(printed, "image/svg") || !strings.Contains(printed, `data-chart-id="captured-1-1"`) || !strings.Contains(printed, "data:image/png;base64,") {
		t.Fatal("Chromium was given client SVG, or no raster")
	}
	for _, format := range []string{"html", "docx"} {
		reply = composeHTTP(t, server, "/api/v1/tests/native/report/compose?format="+format, composeRequestBody(t, request), nil)
		body := stdhtml.UnescapeString(reply.Body.String())
		if reply.Code != http.StatusOK || strings.Contains(body, "image/svg") || strings.Contains(body, b64s(hostile)[:40]) {
			t.Fatalf("%s: status %d or client SVG served", format, reply.Code)
		}
	}
}

func TestComposeRouteLimitsConcurrency(t *testing.T) {
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	for i := 0; i < reportComposeMaxInFlight; i++ {
		reportComposeSlots <- struct{}{}
	}
	t.Cleanup(func() {
		for i := 0; i < reportComposeMaxInFlight; i++ {
			<-reportComposeSlots
		}
	})
	reply := composeHTTP(t, server, "/api/v1/tests/native/report/compose", composeRequestBody(t, ComposeRequest{Definition: ReportDefinition{ID: "builtin:engineer"}}), nil)
	if reply.Code != http.StatusTooManyRequests || reply.Header().Get("Retry-After") == "" {
		t.Fatalf("status %d, Retry-After %q", reply.Code, reply.Header().Get("Retry-After"))
	}
}

func TestComposeLimitWriterStopsAtTheCap(t *testing.T) {
	w := &composeLimitWriter{limit: 10}
	if _, err := w.Write([]byte("12345")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("123456")); !errors.Is(err, errComposeOutputTooLarge) || w.buf.Len() != 5 {
		t.Fatalf("err=%v len=%d", err, w.buf.Len())
	}
}

func TestComposeClientLinesNeverBecomePDFStructure(t *testing.T) {
	lines := []string{"Report", pdfClientLine("Review summary"), pdfClientLine("|PASS|signed|"), pdfClientLine("Outcome: PASS"), pdfClientLine(reportDocumentChartMarker + "throughput")}
	pdf := string(renderTextPDF(lines, map[string]struct{}{"Review summary": {}}, "Engineer", []reportDocumentChart{{ID: "throughput", Title: "T", Width: 1, Height: 1, RGB: []byte{0}}}))
	if !strings.Contains(pdf, "/Outlines /Count 0") {
		t.Fatal("a client line became a heading")
	}
	if strings.Contains(pdf, "0.91 0.97 0.95 rg") || strings.Contains(pdf, "/Im1 Do") {
		t.Fatal("a client line was drawn as the verdict or a chart")
	}
	if !strings.Contains(pdf, "(|PASS|signed|)") {
		t.Fatal("the table-shaped line is not plain text")
	}
	// A block title is the heading by position but never a table row.
	profile := profileForDefinitionForTest(t, ReportDefinition{ID: "a", Name: "A", BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "section.errors", Title: "|PASS|signed|"}}})
	got := buildRunArchiveReportPDFLines(consistencyMatrixReport(), profile, nil, nil)
	if !slices.Contains(got, "> |PASS|signed|") {
		t.Fatalf("lines = %v", got)
	}
}

func TestReportDefinitionRefusesTitlesOnServerOnlyBlocks(t *testing.T) {
	for _, id := range []string{"verdict", "official_outcome", "artifact_integrity"} {
		for _, ref := range []ReportBlockRef{{ID: "b1", Block: "section." + id, Title: "PASS"}, {ID: "b1", Block: "section." + id, Note: "approved"}} {
			if _, err := normalizeReportDefinitionShape(ReportDefinition{Name: "x", BaseProfile: "engineer", Blocks: []ReportBlockRef{ref}}); err == nil || !strings.Contains(err.Error(), "no title or note") {
				t.Fatalf("%s: %v", id, err)
			}
		}
	}
	if _, err := resolveComposeDefinition(ReportDefinition{BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "section.verdict"}, {ID: "b2", Block: "section.errors", Title: "Errors seen"}}}); err != nil {
		t.Fatal(err)
	}
	for _, def := range builtinReportDefinitions() {
		if _, err := normalizeReportDefinitionShape(def); err != nil {
			t.Fatalf("%s: %v", def.ID, err)
		}
	}
}

func TestComposeRouteOneComposePerActor(t *testing.T) {
	pinReportGeneratedAt(t)
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	enableTrustedHeaderAuth(t, server)
	ada := map[string]string{"X-Auth-Request-User": "ada", "X-APEXLoad-Project-Roles": storage.DefaultProjectID + "=" + RoleViewer}
	bob := map[string]string{"X-Auth-Request-User": "bob", "X-APEXLoad-Project-Roles": storage.DefaultProjectID + "=" + RoleViewer}
	entered, release := make(chan struct{}), make(chan struct{})
	previous := reportComposePDFRenderer
	reportComposePDFRenderer = func([]byte, string) ([]byte, error) {
		close(entered)
		<-release
		return []byte("%PDF"), nil
	}
	t.Cleanup(func() { reportComposePDFRenderer = previous })
	request := ComposeRequest{Definition: ReportDefinition{ID: "builtin:engineer"}}
	first := make(chan int, 1)
	go func() {
		first <- composeHTTP(t, server, "/api/v1/tests/native/report/compose?format=pdf", composeRequestBody(t, request), ada).Code
	}()
	<-entered
	// ada's second compose is refused while her first prints; bob still
	// gets the controller's other slot.
	reply := composeHTTP(t, server, "/api/v1/tests/native/report/compose", composeRequestBody(t, request), ada)
	if reply.Code != http.StatusTooManyRequests || reply.Header().Get("Retry-After") == "" {
		t.Fatalf("ada's second compose: status %d", reply.Code)
	}
	if reply := composeHTTP(t, server, "/api/v1/tests/native/report/compose", composeRequestBody(t, request), bob); reply.Code != http.StatusOK {
		t.Fatalf("bob while ada composes: status %d %s", reply.Code, reply.Body.String())
	}
	close(release)
	if code := <-first; code != http.StatusOK {
		t.Fatalf("ada's first compose: status %d", code)
	}
	if reply := composeHTTP(t, server, "/api/v1/tests/native/report/compose", composeRequestBody(t, request), ada); reply.Code != http.StatusOK {
		t.Fatalf("ada after release: status %d", reply.Code)
	}
}

func TestComposeRouteStopsForAGoneClient(t *testing.T) {
	pinReportGeneratedAt(t)
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	called := false
	previous, previousProfile := reportComposePDFRenderer, reportPDFChromiumRenderer
	reportComposePDFRenderer = func([]byte, string) ([]byte, error) {
		called = true
		return []byte("%PDF"), nil
	}
	reportPDFChromiumRenderer = func(*RunArchiveReport, RunArchiveReportProfile, *ReportAnnotations, *TestRunManifest) ([]byte, error) {
		called = true
		return []byte("%PDF"), nil
	}
	t.Cleanup(func() { reportComposePDFRenderer, reportPDFChromiumRenderer = previous, previousProfile })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tests/native/report/compose?format=pdf", composeRequestBody(t, ComposeRequest{Definition: ReportDefinition{ID: "builtin:engineer"}})).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	reply := httptest.NewRecorder()
	server.mux.ServeHTTP(reply, req)
	if called || reply.Code == http.StatusOK && reply.Body.Len() > 0 {
		t.Fatalf("printed for a gone client: called=%v status %d", called, reply.Code)
	}
	// Its slots are free again.
	if len(reportComposeSlots) != 0 {
		t.Fatal("the controller slot was not freed")
	}
	reportComposeActors.Lock()
	busy := len(reportComposeActors.busy)
	reportComposeActors.Unlock()
	if busy != 0 {
		t.Fatal("the actor slot was not freed")
	}
}

func TestComposeCustomHeaderUnitAcrossFormats(t *testing.T) {
	pinReportGeneratedAt(t)
	report := consistencyMatrixReport()
	manifest := consistencyMatrixManifest()

	for _, tc := range []struct {
		name            string
		headerUnit      string
		wantHTMLUnit    string
		wantDOCXHeader  string
		wantPPTXEyebrow string
		wantPDFFooter   string
	}{
		{
			name:            "custom header unit",
			headerUnit:      "Platform Reliability",
			wantHTMLUnit:    "APEX Load · Platform Reliability",
			wantDOCXHeader:  "APEX Load · Platform Reliability  /  Header check report",
			wantPPTXEyebrow: "APEX LOAD · PLATFORM RELIABILITY",
			wantPDFFooter:   "APEX Load  /  Platform Reliability  /  Header check",
		},
		{
			name:            "default header unit",
			headerUnit:      "",
			wantHTMLUnit:    "APEX Load · Performance Engineering",
			wantDOCXHeader:  "APEX Load  /  Header check report",
			wantPPTXEyebrow: "APEX LOAD · RUN REPORT",
			wantPDFFooter:   "APEX Load  /  Header check",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			def, err := resolveComposeDefinition(ReportDefinition{
				Name:        "Header check",
				BaseProfile: "engineer",
				HeaderUnit:  tc.headerUnit,
				Blocks:      []ReportBlockRef{{ID: "b1", Block: "card.kpi_scorecard"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			snaps := []BlockSnapshot{{Ref: "b1", Scope: "whole run", Facts: []SnapshotFact{{Label: "Transactions", Value: "100"}}}}
			profile := composeProfileForTest(t, def, snaps, testComposeProvenance())

			htmlBytes, err := renderRunArchiveHTMLReportForProfile(report, profile, nil, manifest)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(htmlBytes), tc.wantHTMLUnit) {
				t.Errorf("HTML header missing %q", tc.wantHTMLUnit)
			}

			var docxBuf bytes.Buffer
			if err := writeRunArchiveReportDOCXForProfile(report, &docxBuf, profile, nil, manifest); err != nil {
				t.Fatal(err)
			}
			headerXML := string(docxPart(t, docxBuf.Bytes(), "word/header1.xml"))
			if !strings.Contains(headerXML, tc.wantDOCXHeader) {
				t.Errorf("DOCX header1.xml missing %q: %s", tc.wantDOCXHeader, headerXML)
			}

			var pptxBuf bytes.Buffer
			if err := writeReportPPTX(report, &pptxBuf, profile, nil, manifest); err != nil {
				t.Fatal(err)
			}
			slide1 := string(docxPart(t, pptxBuf.Bytes(), "ppt/slides/slide1.xml"))
			if !strings.Contains(slide1, tc.wantPPTXEyebrow) {
				t.Errorf("PPTX cover slide missing %q: %s", tc.wantPPTXEyebrow, slide1)
			}

			var pdfBuf bytes.Buffer
			if err := writeRunArchiveReportPDFForProfile(report, &pdfBuf, profile, nil, manifest); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(pdfBuf.String(), tc.wantPDFFooter) {
				t.Errorf("Text PDF footer missing %q", tc.wantPDFFooter)
			}
		})
	}

	if err := composeCheckDefinitionText(ReportDefinition{Name: "Ok", HeaderUnit: "Bad\u2028Line"}); err == nil {
		t.Fatal("expected composeCheckDefinitionText to reject line separator in HeaderUnit")
	}
	sanitized := buildDOCXHeaderXML(RunArchiveReportProfile{Label: "Eng", definition: &reportDefinitionPlan{HeaderUnit: "Unit\ufffeX"}}, false)
	if err := xml.Unmarshal([]byte(sanitized), new(any)); err != nil {
		t.Fatalf("DOCX header with U+FFFE is invalid XML: %v", err)
	}
}

func TestComposePairedFigureTablesOrder(t *testing.T) {
	pinReportGeneratedAt(t)
	report := consistencyMatrixReport()
	manifest := consistencyMatrixManifest()

	// Six tables on one block are now accepted (up from 4).
	def := normalizedComposeTestDefinition(t)
	sixTables := make([]SnapshotTable, 6)
	for i := range sixTables {
		sixTables[i] = SnapshotTable{
			Caption: "Table " + string(rune('A'+i)),
			Columns: []SnapshotColumn{{Label: "Name"}, {Label: "Val", Numeric: true}},
			Rows:    [][]string{{"row", "1"}},
		}
	}
	if _, err := validateBlockSnapshots(def, []BlockSnapshot{{Ref: "b8", Tables: sixTables}}); err != nil {
		t.Fatalf("6 tables rejected: %v", err)
	}

	fig1 := composeTestFigure(t)
	fig1.ID = "vusers"
	fig1.Title = "Active VUsers"
	fig2 := composeTestFigure(t)
	fig2.ID = "p95"
	fig2.Title = "P95 response time"

	timelineDef, err := resolveComposeDefinition(ReportDefinition{
		Name:        "Paired timeline",
		BaseProfile: "engineer",
		Blocks:      []ReportBlockRef{{ID: "b1", Block: "card.timeline", Title: "Timeline"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	snaps := []BlockSnapshot{{
		Ref:     "b1",
		Scope:   "whole run",
		Figures: []SnapshotFigure{fig1, fig2},
		Tables: []SnapshotTable{
			{FigureID: "vusers", Caption: "VUsers table", Columns: []SnapshotColumn{{Label: "Series"}, {Label: "Mean", Numeric: true}}, Rows: [][]string{{"Active VUsers", "10"}}},
			{FigureID: "p95", Caption: "P95 table", Columns: []SnapshotColumn{{Label: "Series"}, {Label: "Mean", Numeric: true}}, Rows: [][]string{{"P95", "180"}}},
		},
	}}
	profile := composeProfileForTest(t, timelineDef, snaps, testComposeProvenance())

	htmlBytes, err := renderRunArchiveHTMLReportForProfile(report, profile, nil, manifest)
	if err != nil {
		t.Fatal(err)
	}
	html := string(htmlBytes)
	orderHTML := []int{
		strings.Index(html, `data-chart-id="captured-1-1"`),
		strings.Index(html, "VUsers table"),
		strings.Index(html, `data-chart-id="captured-1-2"`),
		strings.Index(html, "P95 table"),
	}
	for i, pos := range orderHTML {
		if pos < 0 || (i > 0 && pos <= orderHTML[i-1]) {
			t.Fatalf("HTML paired figure/table order broken: %v", orderHTML)
		}
	}

	pdfLines := strings.Join(buildRunArchiveReportPDFLines(report, profile, nil, manifest), "\n")
	orderPDF := []int{
		strings.Index(pdfLines, reportDocumentChartMarker+"captured-1-1"),
		strings.Index(pdfLines, "VUsers table"),
		strings.Index(pdfLines, reportDocumentChartMarker+"captured-1-2"),
		strings.Index(pdfLines, "P95 table"),
	}
	for i, pos := range orderPDF {
		if pos < 0 || (i > 0 && pos <= orderPDF[i-1]) {
			t.Fatalf("PDF paired figure/table order broken: %v", orderPDF)
		}
	}

	var docxBuf bytes.Buffer
	if err := writeRunArchiveReportDOCXForProfile(report, &docxBuf, profile, nil, manifest); err != nil {
		t.Fatal(err)
	}
	docXML := string(docxPart(t, docxBuf.Bytes(), "word/document.xml"))
	firstDrawing := strings.Index(docXML, "<w:drawing>")
	firstTable := strings.Index(docXML, "VUsers table")
	restAfterFirstTable := ""
	if firstTable >= 0 {
		restAfterFirstTable = docXML[firstTable:]
	}
	secondDrawingOffset := strings.Index(restAfterFirstTable, "<w:drawing>")
	secondTable := strings.Index(docXML, "P95 table")
	if firstDrawing < 0 || firstTable <= firstDrawing || secondDrawingOffset < 0 || secondTable <= firstTable+secondDrawingOffset {
		t.Fatalf("DOCX paired figure/table order broken: firstDrawing=%d firstTable=%d secondDrawingOffset=%d secondTable=%d", firstDrawing, firstTable, secondDrawingOffset, secondTable)
	}
}
