package api

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// pptxParts unzips a deck into its parts.
func pptxParts(t *testing.T, deck []byte) map[string][]byte {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(deck), int64(len(deck)))
	if err != nil {
		t.Fatalf("not a zip: %v", err)
	}
	parts := map[string][]byte{}
	for _, file := range reader.File {
		handle, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(handle)
		_ = handle.Close()
		if err != nil {
			t.Fatal(err)
		}
		parts[file.Name] = body
	}
	return parts
}

// pptxSlideCount counts the deck's slides.
func pptxSlideCount(parts map[string][]byte) int {
	count := 0
	for name := range parts {
		if strings.HasPrefix(name, "ppt/slides/slide") && strings.HasSuffix(name, ".xml") {
			count++
		}
	}
	return count
}

// pptxTestDeck renders a deck from a composed definition.
func pptxTestDeck(t *testing.T, def ReportDefinition, snaps []BlockSnapshot) []byte {
	t.Helper()
	profile := composeProfileForTest(t, def, snaps, testComposeProvenance())
	var out bytes.Buffer
	if err := writeReportPPTX(consistencyMatrixReport(), &out, profile, &ReportAnnotations{PreparedBy: "Ada Analyst"}, consistencyMatrixManifest()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func pptxTestDefinition(t *testing.T) ReportDefinition {
	t.Helper()
	def, err := resolveComposeDefinition(ReportDefinition{Name: "Deck", BaseProfile: "engineer", Blocks: []ReportBlockRef{
		{ID: "b1", Block: "card.timeline", Title: "Timeline", Note: "Look at the ramp."},
		{ID: "b2", Block: "card.kpi_scorecard"},
		{ID: "b3", Block: "section.verdict"},
		{ID: "b4", Block: "card.sla_scoreboard", Hidden: true},
		{ID: "b5", Block: "card.exemplars"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return def
}

func pptxTestSnapshots(t *testing.T) []BlockSnapshot {
	return []BlockSnapshot{
		{Ref: "b1", Scope: "steady state", Figures: []SnapshotFigure{composeTestFigure(t)}},
		{Ref: "b2", Facts: []SnapshotFact{{Label: "P95", Value: "120 ms", Tone: "good"}, {Label: "Errors", Value: "4.8%", Tone: "bad"}}},
	}
}

// TestPPTXPackageIsWellFormed: every required part is present, every part
// parses as XML, every relationship resolves to a part, and every slide and
// notes slide has its content type.
func TestPPTXPackageIsWellFormed(t *testing.T) {
	pinReportGeneratedAt(t)
	parts := pptxParts(t, pptxTestDeck(t, pptxTestDefinition(t), pptxTestSnapshots(t)))
	for _, required := range []string{"[Content_Types].xml", "_rels/.rels", "docProps/core.xml", "docProps/app.xml", "ppt/presentation.xml", "ppt/_rels/presentation.xml.rels",
		"ppt/slideMasters/slideMaster1.xml", "ppt/slideLayouts/slideLayout1.xml", "ppt/theme/theme1.xml", "ppt/notesMasters/notesMaster1.xml", "ppt/slides/slide1.xml"} {
		if _, ok := parts[required]; !ok {
			t.Errorf("missing part %s", required)
		}
	}
	targetPattern := regexp.MustCompile(`Target="([^"]+)"`)
	for name, body := range parts {
		if !strings.HasSuffix(name, ".xml") && !strings.HasSuffix(name, ".rels") {
			continue
		}
		decoder := xml.NewDecoder(bytes.NewReader(body))
		for {
			if _, err := decoder.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s is not well-formed XML: %v", name, err)
			}
		}
		if !strings.HasSuffix(name, ".rels") {
			continue
		}
		// _rels/x.xml.rels resolves against x.xml's directory.
		base := path.Dir(path.Dir(name))
		for _, match := range targetPattern.FindAllStringSubmatch(string(body), -1) {
			target := path.Clean(path.Join(base, match[1]))
			if name == "_rels/.rels" {
				target = match[1]
			}
			if _, ok := parts[target]; !ok {
				t.Errorf("%s: relationship target %s (%s) is missing", name, match[1], target)
			}
		}
	}
	types := string(parts["[Content_Types].xml"])
	for name := range parts {
		if (strings.HasPrefix(name, "ppt/slides/slide") || strings.HasPrefix(name, "ppt/notesSlides/notesSlide")) && strings.HasSuffix(name, ".xml") {
			if !strings.Contains(types, `PartName="/`+name+`"`) {
				t.Errorf("%s has no content type", name)
			}
		}
	}
	presentation := string(parts["ppt/presentation.xml"])
	if strings.Count(presentation, "<p:sldId ") != pptxSlideCount(parts) {
		t.Fatal("the slide list and the slide parts disagree")
	}
	if !bytes.HasPrefix(parts["ppt/media/image1.png"], pngSignature) {
		t.Fatal("the captured figure is not embedded as a PNG")
	}
}

// TestPPTXOneSlidePerBlock: a title slide, one slide per visible block that
// fits on one, and a closing slide naming the block not captured.
func TestPPTXOneSlidePerBlock(t *testing.T) {
	pinReportGeneratedAt(t)
	profile := composeProfileForTest(t, pptxTestDefinition(t), pptxTestSnapshots(t), testComposeProvenance())
	slides, err := buildPPTXSlides(consistencyMatrixReport(), profile, &ReportAnnotations{PreparedBy: "Ada Analyst"}, consistencyMatrixManifest())
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, slide := range slides {
		titles = append(titles, slide.Title)
	}
	// b2 is a captured card: its slide carries the card's own title. The
	// cover names the report; the closing slide indexes the deck.
	want := []string{"Deck report", "Timeline", "KPI scorecard", reportSectionTitle("verdict"), "Not captured for this run", "End of report"}
	if strings.Join(titles, "|") != strings.Join(want, "|") {
		t.Fatalf("slides %q\nwant %q", titles, want)
	}
	cover := slides[0]
	if cover.Kind != pptxKindCover || !strings.HasPrefix(cover.Subtitle, reportRunName(consistencyMatrixReport())) || !strings.HasPrefix(cover.Tagline, "Verdict: ") {
		t.Fatalf("cover = %+v", cover)
	}
	lead := strings.Join(cover.Lead, "\n")
	for _, line := range []string{"Prepared by: Ada Analyst", "Generated Dec 6, 2026, 12:00:00 PM UTC"} {
		if !strings.Contains(lead, line) {
			t.Errorf("title slide lacks %q:\n%s", line, lead)
		}
	}
	if strings.Join(cover.Agenda, "|") != "Timeline|KPI scorecard|"+reportSectionTitle("verdict") {
		t.Errorf("agenda = %q", cover.Agenda)
	}
	closing := slides[len(slides)-1]
	var index []string
	for _, entry := range closing.Index {
		index = append(index, strconv.Itoa(entry.Number)+" "+entry.Title)
	}
	if closing.Kind != pptxKindClosing || strings.Join(index, "|") != "2 Timeline|3 KPI scorecard|4 "+reportSectionTitle("verdict")+"|5 Appendix: not captured for this run" {
		t.Errorf("closing index = %q", index)
	}
	for _, slide := range slides {
		if !strings.HasPrefix(slide.Footer, "Deck report | ") || !strings.Contains(slide.Footer, "| Generated Dec 6, 2026, 12:00:00 PM UTC | APEX Load") {
			t.Fatalf("footer = %q", slide.Footer)
		}
	}
	if slides[4].Eyebrow != "APPENDIX" || slides[1].Eyebrow != "DASHBOARD VIEW" || slides[3].Eyebrow != "VERDICT" || slides[1].Subtitle != "steady state" {
		t.Errorf("eyebrows %q %q %q, subtitle %q", slides[1].Eyebrow, slides[3].Eyebrow, slides[4].Eyebrow, slides[1].Subtitle)
	}
	if slides[1].Figure == nil || !strings.Contains(slides[1].Scope, "Dashboard view captured by Ada Analyst") || len(slides[1].Notes) != 1 || slides[1].Notes[0] != "Look at the ramp." {
		t.Fatalf("captured figure slide = %+v", slides[1])
	}
	if len(slides[2].Facts) != 2 || slides[2].Facts[1].Tone != "bad" {
		t.Fatalf("facts slide = %+v", slides[2])
	}
	// The verdict section is a toned stat card, its explanation a KEY POINT.
	if verdict := slides[3]; len(verdict.Facts) != 1 || verdict.Facts[0].Label != "Status" || verdict.Facts[0].Tone != "bad" || len(verdict.Points) == 0 || verdict.Points[0].Label != "Explanation" {
		t.Fatalf("server section slide = %+v", verdict)
	}
	if strings.Join(slides[4].Lines, "|") != "Trace exemplars" {
		t.Fatalf("not captured = %q", slides[4].Lines)
	}
	parts := pptxParts(t, pptxTestDeck(t, pptxTestDefinition(t), pptxTestSnapshots(t)))
	if pptxSlideCount(parts) != len(want) || !strings.Contains(string(parts["ppt/notesSlides/notesSlide2.xml"]), "Look at the ramp.") {
		t.Fatalf("%d slide parts; notes %s", pptxSlideCount(parts), parts["ppt/notesSlides/notesSlide2.xml"])
	}
	if slide3 := string(parts["ppt/slides/slide3.xml"]); strings.Count(slide3, `name="Stat card"`) != 2 || !strings.Contains(slide3, `prst="roundRect"`) {
		t.Fatal("facts are not stat cards")
	}
}

func TestPPTXSplitsLongTables(t *testing.T) {
	rows := func(count int) [][]string {
		out := make([][]string, count)
		for index := range out {
			out[index] = []string{"row", "1"}
		}
		return out
	}
	block := pptxBlock{Title: "Actions", Scope: "scope", Notes: []string{"note"}, Tables: []pptxTable{{Columns: []string{"Name", "Count"}, Rows: rows(30)}}}
	slides := pptxSlidesForBlock(block)
	// A cut table shares its rows evenly: 30 rows read 10 + 10 + 10, and
	// 15 read 8 + 7 rather than 12 + 3.
	if len(slides) != 3 || len(slides[0].Table.Rows) != 10 || len(slides[1].Table.Rows) != 10 || len(slides[2].Table.Rows) != 10 {
		t.Fatalf("split = %d slides", len(slides))
	}
	fifteen := block
	fifteen.Tables = []pptxTable{{Columns: []string{"Name", "Count"}, Rows: rows(15)}}
	if split := pptxSlidesForBlock(fifteen); len(split) != 2 || len(split[0].Table.Rows) != 8 || len(split[1].Table.Rows) != 7 {
		t.Fatalf("15 rows split = %d slides", len(split))
	}
	if slides[0].Title != "Actions" || slides[1].Title != "Actions (continued)" || len(slides[0].Notes) != 1 || slides[1].Notes != nil {
		t.Fatalf("titles/notes: %q %q %v %v", slides[0].Title, slides[1].Title, slides[0].Notes, slides[1].Notes)
	}
	// A very long table stops at the slide cap and says where the rest is.
	block.Tables[0].Rows = rows(200)
	slides = pptxSlidesForBlock(block)
	if len(slides) != pptxMaxTableSlidesPerTable || !strings.Contains(slides[len(slides)-1].Scope, "104 more rows are in the CSV export.") {
		t.Fatalf("capped: %d slides, last scope %q", len(slides), slides[len(slides)-1].Scope)
	}
	// The cap is per table: a second table still gets its slides, and a
	// captured table's rest is in no export, so it is only said to be cut.
	// An empty table says nothing about more rows.
	captured := pptxTable{Caption: "Errors", Columns: []string{"Name", "Count"}, Rows: rows(97), Captured: true}
	empty := pptxTable{Columns: []string{"Name", "Count"}}
	two := pptxBlock{Title: "Two", Tables: []pptxTable{{Columns: []string{"Name", "Count"}, Rows: rows(200)}, captured, empty}}
	slides = pptxSlidesForBlock(two)
	if len(slides) != 2*pptxMaxTableSlidesPerTable+1 {
		t.Fatalf("two capped tables and an empty one: %d slides", len(slides))
	}
	if scope := slides[pptxMaxTableSlidesPerTable-1].Scope; !strings.Contains(scope, "104 more rows are in the CSV export.") || strings.Contains(scope, "captured") {
		t.Fatalf("first table's last slide %q", scope)
	}
	if scope := slides[2*pptxMaxTableSlidesPerTable-1].Scope; !strings.Contains(scope, `1 more row of the captured table "Errors" is not shown in the deck.`) || strings.Contains(scope, "CSV") {
		t.Fatalf("captured table's last slide %q", scope)
	}
	for _, slide := range slides {
		if strings.Contains(slide.Scope, "0 more") {
			t.Fatalf("a slide says %q", slide.Scope)
		}
	}
	// Columns past the cap are dropped and said to be.
	wide := pptxTable{Rows: [][]string{{"a"}}}
	for index := range pptxMaxTableColumns + 2 {
		wide.Columns = append(wide.Columns, "c"+strconv.Itoa(index))
		wide.Numeric = append(wide.Numeric, false)
	}
	slides = pptxSlidesForBlock(pptxBlock{Title: "Wide", Tables: []pptxTable{wide}})
	if len(slides[0].Table.Columns) != pptxMaxTableColumns || !strings.Contains(slides[0].Scope, "2 columns beyond the first 12 are not shown.") {
		t.Fatalf("wide: %d columns, scope %q", len(slides[0].Table.Columns), slides[0].Scope)
	}
	// Figures come first, one slide each, then the table.
	block.Tables[0].Rows = rows(3)
	block.Figures = []reportDocumentChart{{ID: "a", Width: 10, Height: 5, PNG: []byte("x")}, {ID: "b", Width: 10, Height: 5, PNG: []byte("x")}}
	if slides = pptxSlidesForBlock(block); len(slides) != 3 || slides[0].Figure == nil || slides[2].Table == nil {
		t.Fatalf("figures then table: %+v", slides)
	}
}

func TestPPTXEscapesText(t *testing.T) {
	pinReportGeneratedAt(t)
	hostile := `<b>&"bold"</b> ]]> ` + "\u202e"
	def, err := resolveComposeDefinition(ReportDefinition{Name: "Deck", BaseProfile: "engineer", Blocks: []ReportBlockRef{
		{ID: "b1", Block: "card.kpi_scorecard", Title: "KPIs <script>", Note: "a & b"},
		{ID: "b2", Block: "card.sla_scoreboard"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	snaps := []BlockSnapshot{
		{Ref: "b1", Facts: []SnapshotFact{{Label: "P95 <ms>", Value: "1 & 2"}}},
		{Ref: "b2", Tables: []SnapshotTable{{Caption: "Cap'tion", Columns: []SnapshotColumn{{Label: "Name"}}, Rows: [][]string{{"x<y"}}}}},
	}
	parts := pptxParts(t, pptxTestDeck(t, def, snaps))
	all := ""
	for name, body := range parts {
		if strings.HasSuffix(name, ".xml") {
			all += string(body)
		}
	}
	for _, want := range []string{"KPIs &lt;script&gt;", "P95 &lt;ms&gt;", "1 &amp; 2", "x&lt;y", "Cap&#39;tion", "a &amp; b"} {
		if !strings.Contains(all, want) {
			t.Errorf("deck lacks %q", want)
		}
	}
	for _, raw := range []string{"<script>", "<ms>", "x<y"} {
		if strings.Contains(all, raw) {
			t.Errorf("deck holds raw %q", raw)
		}
	}
	if got := pptxText(hostile + "\x01\x1e\n"); strings.ContainsAny(got, "<>\x01\x1e\n") || !strings.Contains(got, "&lt;b&gt;&amp;&#34;bold&#34;") {
		t.Fatalf("pptxText = %q", got)
	}
}

// TestPPTXRoutes: the GET report route and the compose route serve a deck,
// the GET route names the not-captured blocks, and a deck waits for a
// compose slot like any composition.
func TestPPTXRoutes(t *testing.T) {
	pinReportGeneratedAt(t)
	disableChromiumForTest(t)
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/report?format=pptx&definition=builtin:engineer", nil)
	if reply.Code != http.StatusOK || reply.Header().Get("Content-Type") != pptxContentType || !strings.Contains(reply.Header().Get("Content-Disposition"), ".pptx") {
		t.Fatalf("GET pptx: %d %v %s", reply.Code, reply.Header(), reply.Body.String())
	}
	if _, ok := reply.Header()[http.CanonicalHeaderKey(reportNotCapturedHeader)]; !ok {
		t.Fatal("a definition render does not name its not-captured blocks")
	}
	if parts := pptxParts(t, reply.Body.Bytes()); pptxSlideCount(parts) < 2 {
		t.Fatal("the deck has no block slides")
	}
	// A profile render sends no header; the deck is offered wherever Word is.
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/report?format=pptx&profile=executive", nil); reply.Code != http.StatusOK || reply.Header().Get(reportNotCapturedHeader) != "" {
		t.Fatalf("profile pptx: %d %v", reply.Code, reply.Header())
	}
	// The other document formats name them too, CSV included.
	def := url.QueryEscape("builtin:engineer")
	for _, format := range []string{"csv", "docx", "pdf"} {
		reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/report?format="+format+"&definition="+def, nil)
		if _, ok := reply.Header()[http.CanonicalHeaderKey(reportNotCapturedHeader)]; reply.Code != http.StatusOK || !ok {
			t.Fatalf("%s: %d %v", format, reply.Code, reply.Header())
		}
	}
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/report?definition="+def, nil); reply.Header().Get(reportNotCapturedHeader) == "" && !strings.Contains(reply.Body.String(), "Not captured") {
		if _, ok := reply.Header()[http.CanonicalHeaderKey(reportNotCapturedHeader)]; !ok {
			t.Fatal("the HTML route sends no header")
		}
	}
	// Compose.
	request := ComposeRequest{Definition: pptxTestDefinition(t), Snapshots: pptxTestSnapshots(t)}
	request.Definition.ID = ""
	composed := composeHTTP(t, server, "/api/v1/tests/native/report/compose?format=pptx", composeRequestBody(t, request), nil)
	if composed.Code != http.StatusOK || composed.Header().Get("Content-Type") != pptxContentType {
		t.Fatalf("compose pptx: %d %s", composed.Code, composed.Body.String())
	}
	if got := composed.Header().Get(reportNotCapturedHeader); got != "Trace%20exemplars" {
		t.Fatalf("compose not captured = %q", got)
	}
	parts := pptxParts(t, composed.Body.Bytes())
	names := make([]string, 0, len(parts))
	for name := range parts {
		names = append(names, name)
	}
	sort.Strings(names)
	if _, ok := parts["ppt/media/image1.png"]; !ok {
		t.Fatalf("the captured figure is missing: %v", names)
	}
	// With every compose slot taken, the deck is refused with 429.
	for range reportComposeMaxInFlight {
		reportComposeSlots <- struct{}{}
	}
	busy := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/report?format=pptx&definition=builtin:engineer", nil)
	for range reportComposeMaxInFlight {
		<-reportComposeSlots
	}
	if busy.Code != http.StatusTooManyRequests || busy.Header().Get("Retry-After") == "" {
		t.Fatalf("busy: %d", busy.Code)
	}
	if dir := os.Getenv("APEXLOAD_PPTX_SAMPLE_DIR"); dir != "" {
		if err := os.WriteFile(path.Join(dir, "sample.pptx"), composed.Body.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestPPTXDeterministic: with the generated time pinned, a deck renders to
// the same bytes every time, composed or server-only.
func TestPPTXDeterministic(t *testing.T) {
	pinReportGeneratedAt(t)
	first := pptxTestDeck(t, pptxTestDefinition(t), pptxTestSnapshots(t))
	second := pptxTestDeck(t, pptxTestDefinition(t), pptxTestSnapshots(t))
	if !bytes.Equal(first, second) {
		t.Fatal("two renders of the composed deck differ")
	}
	profile, ok := lookupRunArchiveReportProfile("engineer")
	if !ok {
		t.Fatal("no engineer profile")
	}
	render := func() []byte {
		var out bytes.Buffer
		if err := writeReportPPTX(consistencyMatrixReport(), &out, profile, nil, consistencyMatrixManifest()); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	if !bytes.Equal(render(), render()) {
		t.Fatal("two renders of the server-only deck differ")
	}
	if core := string(pptxParts(t, first)["docProps/core.xml"]); !strings.Contains(core, "2026-12-06T12:00:00Z") {
		t.Fatalf("core properties do not use the pinned time: %s", core)
	}
}

// TestPPTXTimeZone: a composed export states its times in the viewer's
// zone (cover, footer, time-keyed rows); a server-only export in UTC.
func TestPPTXTimeZone(t *testing.T) {
	pinReportGeneratedAt(t)
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip(err)
	}
	composed := composeProfileForTest(t, pptxTestDefinition(t), pptxTestSnapshots(t), testComposeProvenance())
	report := consistencyMatrixReport()
	report.TimeLocation = chicago
	slides, err := buildPPTXSlides(report, composed, &ReportAnnotations{PreparedBy: "Ada Analyst"}, consistencyMatrixManifest())
	if err != nil {
		t.Fatal(err)
	}
	lead := strings.Join(slides[0].Lead, "\n")
	if !strings.Contains(lead, "Generated Dec 6, 2026, 6:00:00 AM CST") || !strings.Contains(lead, "Times are in America/Chicago (CST)") {
		t.Fatalf("composed cover lead = %q", lead)
	}
	for _, slide := range slides {
		if !strings.Contains(slide.Footer, "| Generated Dec 6, 2026, 6:00:00 AM CST |") {
			t.Fatalf("composed footer = %q", slide.Footer)
		}
	}
	timeRows := pptxTestRows("summary_timeline", "2026-11-28T21:03:19Z", "tps", "1", "2026-11-28T21:03:24Z", "tps", "2")
	block := pptxBlock{Server: true}
	pptxShapeServerRows(&block, timeRows, reportTimeLocation(report))
	if got := block.Tables[0].Rows[0][0]; got != "Nov 28, 2026, 3:03:19 PM CST" {
		t.Fatalf("composed time key = %q", got)
	}

	server, ok := lookupRunArchiveReportProfile("engineer")
	if !ok {
		t.Fatal("no engineer profile")
	}
	plain := consistencyMatrixReport()
	slides, err = buildPPTXSlides(plain, server, nil, consistencyMatrixManifest())
	if err != nil {
		t.Fatal(err)
	}
	if lead := strings.Join(slides[0].Lead, "\n"); !strings.Contains(lead, "Generated Dec 6, 2026, 12:00:00 PM UTC") || strings.Contains(lead, "Times are in") {
		t.Fatalf("server-only cover lead = %q", lead)
	}
	for _, slide := range slides {
		if !strings.Contains(slide.Footer, "| Generated Dec 6, 2026, 12:00:00 PM UTC |") {
			t.Fatalf("server-only footer = %q", slide.Footer)
		}
		for _, row := range append(slideTableRows(slide.Table), pptxStackRows(slide.Stack)...) {
			if strings.Contains(strings.Join(row, " "), " CST") {
				t.Fatalf("a server-only row is in a local zone: %q", row)
			}
		}
	}
	block = pptxBlock{Server: true}
	pptxShapeServerRows(&block, timeRows, reportTimeLocation(plain))
	if got := block.Tables[0].Rows[0][0]; got != "Nov 28, 2026, 9:03:19 PM UTC" {
		t.Fatalf("server-only time key = %q", got)
	}
}

func slideTableRows(table *pptxTable) [][]string {
	if table == nil {
		return nil
	}
	return table.Rows
}

func pptxStackRows(stack []*pptxTable) [][]string {
	var rows [][]string
	for _, table := range stack {
		rows = append(rows, table.Rows...)
	}
	return rows
}

// TestPPTXNotCapturedSlidesSplit: a long "Not captured" list continues on
// as many slides as it needs, pptxMaxLines a slide.
func TestPPTXNotCapturedSlidesSplit(t *testing.T) {
	labels := make([]string, 2*pptxMaxLines+3)
	for index := range labels {
		labels[index] = "Block " + strconv.Itoa(index)
	}
	slides := pptxNotCapturedSlides(labels)
	if len(slides) != 3 || len(slides[0].Lines) != pptxMaxLines || len(slides[2].Lines) != 3 || slides[1].Title != "Not captured for this run (continued)" || slides[2].Lines[2] != labels[len(labels)-1] {
		t.Fatalf("split = %+v", slides)
	}
	if pptxNotCapturedSlides(nil) != nil {
		t.Fatal("an empty list made a slide")
	}
}

func TestReportNotCapturedHeaderEncoding(t *testing.T) {
	// URI-component encoding: a space is %20, a comma %2C, "+" stays.
	if got := encodeReportNotCaptured([]string{"Trace exemplars", "A, b", "C++"}); got != "Trace%20exemplars,A%2C%20b,C++" {
		t.Fatalf("encoded %q", got)
	}
	long := make([]string, 400)
	for index := range long {
		long[index] = strings.Repeat("x", 30)
	}
	got := encodeReportNotCaptured(long)
	if len(got) > reportNotCapturedHeaderMaxBytes || !strings.HasSuffix(got, "%20more") {
		t.Fatalf("cut header: %d bytes, ends %q", len(got), got[len(got)-20:])
	}
	parts := strings.Split(got, ",")
	if kept, marker := len(parts)-1, parts[len(parts)-1]; marker != "+"+strconv.Itoa(len(long)-kept)+"%20more" {
		t.Fatalf("marker %q after %d labels", marker, kept)
	}
	// The last label needs no room for a marker: a list that fits exactly
	// is written whole.
	exact := []string{strings.Repeat("y", reportNotCapturedHeaderMaxBytes-2), "z"}
	if got := encodeReportNotCaptured(exact); got != exact[0]+",z" {
		t.Fatalf("exact fit cut: %d bytes, ends %q", len(got), got[len(got)-12:])
	}
	// One label too many is cut, with the marker in budget.
	over := []string{strings.Repeat("y", reportNotCapturedHeaderMaxBytes-1), "z"}
	if got := encodeReportNotCaptured(over); len(got) > reportNotCapturedHeaderMaxBytes || !strings.HasSuffix(got, "%20more") {
		t.Fatalf("over: %d bytes, ends %q", len(got), got[max(0, len(got)-12):])
	}
}
