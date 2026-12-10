package api

import (
	"bytes"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
)

// Regression tests for the EX6 round-2 review of the server renderers.

// seriesTestProfile is a definition placing one card per block, in order.
func seriesTestProfile(t *testing.T, blocks ...ReportBlockRef) RunArchiveReportProfile {
	t.Helper()
	for index := range blocks {
		if blocks[index].ID == "" {
			blocks[index].ID = "b" + string(rune('1'+index))
		}
	}
	def, err := normalizeReportDefinitionShape(ReportDefinition{Name: "Series", BaseProfile: "engineer", Blocks: blocks})
	if err != nil {
		t.Fatal(err)
	}
	profile, err := reportProfileForDefinition(def)
	if err != nil {
		t.Fatal(err)
	}
	return profile
}

// seriesTestDeckText renders the profile's deck and returns its slide text
// (every <a:t> run, slide by slide) and its speaker notes.
func seriesTestDeckText(t *testing.T, report *RunArchiveReport, profile RunArchiveReportProfile) (slides []string, notes string) {
	t.Helper()
	var deck bytes.Buffer
	if err := writeReportPPTX(report, &deck, profile, nil, nil); err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("APEXLOAD_PPTX_SAMPLE_DIR"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, strings.ReplaceAll(t.Name(), "/", "_")+".pptx"), deck.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	parts := pptxParts(t, deck.Bytes())
	runs := regexp.MustCompile(`<a:t>([^<]*)</a:t>`)
	text := func(body []byte) string {
		var out []string
		for _, match := range runs.FindAllSubmatch(body, -1) {
			out = append(out, html.UnescapeString(string(match[1])))
		}
		return strings.Join(out, " | ")
	}
	for index := 1; ; index++ {
		body, ok := parts["ppt/slides/slide"+strconv.Itoa(index)+".xml"]
		if !ok {
			break
		}
		slides = append(slides, text(body))
		if notesBody, ok := parts["ppt/notesSlides/notesSlide"+strconv.Itoa(index)+".xml"]; ok {
			notes += text(notesBody) + "\n"
		}
	}
	return slides, notes
}

// TestSeriesNotesReachCSVAndDeck: a series section's caveats are note rows
// in the CSV, and a slide of their own after the deck's figure and table.
func TestSeriesNotesReachCSVAndDeck(t *testing.T) {
	report := seriesSectionsReport()
	caveat := "The block's transaction selection is not applied here: the archived intervals keep the phases of every request together."
	_, _, rows := renderSeriesBlock(t, report, "card.phases_timeline", reportSectionPhasesTimeline, &ReportBlockView{Transactions: []string{"Login"}})
	if !csvHasRow(rows, reportSectionPhasesTimeline, "", "note", caveat) {
		t.Fatalf("CSV lacks the caveat: %v", rows)
	}
	profile := seriesTestProfile(t, ReportBlockRef{Block: "card.phases_timeline", View: &ReportBlockView{Transactions: []string{"Login"}}})
	slides, _ := seriesTestDeckText(t, report, profile)
	joined := strings.Join(slides, "\n")
	if !strings.Contains(joined, caveat) {
		t.Fatalf("the deck drops the caveat:\n%s", joined)
	}
	// The caveat fits the KEY POINTS card of the block's first slide (the
	// slide after the cover).
	if first := slides[1]; !strings.Contains(first, "KEY POINTS") || !strings.Contains(first, caveat) {
		t.Fatalf("the caveat is not in the block's KEY POINTS:\n%s", joined)
	}
}

// TestSeriesCaveatsTooLongForTheCardGetASlide: caveats the KEY POINTS card
// cannot hold whole follow the block's figures and tables on a NOTES slide.
func TestSeriesCaveatsTooLongForTheCardGetASlide(t *testing.T) {
	long := strings.Repeat("A caveat that runs on. ", 20)
	block := pptxBlock{Title: "Series", Figures: []reportDocumentChart{{ID: "a", Width: 10, Height: 5, PNG: []byte("x")}}, Lines: []string{long, "short"}}
	slides := pptxSlidesForBlock(block)
	if len(slides) != 2 || len(slides[0].Points) != 0 || slides[1].LinesHeading != "NOTES" || len(slides[1].Lines) != 2 || slides[1].Title != "Series (continued)" {
		t.Fatalf("slides = %+v", slides)
	}
	// Many short caveats that overflow the card move together too.
	many := make([]string, pptxMaxLines)
	for index := range many {
		many[index] = strings.Repeat("Caveat words ", 12)
	}
	block.Lines = many
	if slides = pptxSlidesForBlock(block); len(slides) != 2 || len(slides[0].Points) != 0 || len(slides[1].Lines) != pptxMaxLines {
		t.Fatalf("many caveats: %+v", slides)
	}
}

// TestSeriesReadFailuresSayCouldNotBeRead: a series that could not be read
// is stated by its section ("could not be read"), never listed as not
// captured.
func TestSeriesReadFailuresSayCouldNotBeRead(t *testing.T) {
	report := seriesSectionsReport()
	report.ServerSeries = &reportServerSeries{
		IntervalsRead: true, IntervalsError: true, ResourcesRead: true, ResourcesError: true,
		LatencyNote: "The archived latency distributions could not be read.", LatencyError: true,
	}
	report.SummaryTimeline = nil
	profile := seriesTestProfile(t,
		ReportBlockRef{Block: "card.phases_timeline"}, ReportBlockRef{Block: "card.infrastructure_timeline"},
		ReportBlockRef{Block: "card.load_impact"}, ReportBlockRef{Block: "card.latency_distribution"})
	data := buildRunArchiveReportRenderData(report, profile, nil, nil)
	sections, notCaptured := reportApplicableSections(profile, &data)
	for _, id := range reportSeriesSectionIDs {
		if slices.Contains(notCaptured, reportSectionTitle(id)) {
			t.Errorf("%s is listed as not captured: %v", id, notCaptured)
		}
	}
	for _, section := range sections {
		if !slices.Contains(reportSeriesSectionIDs, section.ID) {
			continue
		}
		html, err := section.HTML(&data)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(html), "could not be read") {
			t.Errorf("%s does not state the failure: %s", section.ID, html)
		}
	}
	// Not captured (the run recorded none) is still listed.
	report.ServerSeries = &reportServerSeries{LatencyNote: "Latency distributions were not captured for this run."}
	data = buildRunArchiveReportRenderData(report, profile, nil, nil)
	if _, notCaptured := reportApplicableSections(profile, &data); !slices.Contains(notCaptured, reportSectionTitle(reportSectionLatencyDistribution)) {
		t.Fatalf("an uncaptured distribution is not listed: %v", notCaptured)
	}
}

// TestDeckUsesLabelledPivotedFormattedTables: the deck lays a series
// section out from its own table (labelled, pivoted, formatted), and any
// other server section's CSV rows with labels and bounded decimals.
func TestDeckUsesLabelledPivotedFormattedTables(t *testing.T) {
	report := seriesSectionsReport()
	report.ServerSeries.Intervals[0].P95 = 100.0094082840235
	profile := seriesTestProfile(t, ReportBlockRef{Block: "card.load_impact"}, ReportBlockRef{Block: "card.latency_distribution"}, ReportBlockRef{Block: "card.infrastructure_timeline"}, ReportBlockRef{Block: "card.phases_timeline", View: &ReportBlockView{Transactions: []string{"Login"}}})
	slides, _ := seriesTestDeckText(t, report, profile)
	joined := strings.Join(slides, "\n")
	for _, want := range []string{"Metric | 2 VUsers | 4 VUsers | 8 VUsers", "P95 (ms) | 100.0", "Percentile | Latency (ms)", "P95 | 120.0"} {
		if !strings.Contains(joined, want) {
			t.Errorf("deck lacks %q", want)
		}
	}
	for _, unwanted := range []string{"p95_ms", "100.0094", "latency_distribution", "| samples |"} {
		if strings.Contains(joined, unwanted) {
			t.Errorf("deck holds machine text %q:\n%s", unwanted, joined)
		}
	}
	for metric, want := range map[string]string{"avg_ms": "Average (ms)", "error_pct": "Error (%)", "p95_ms": "P95 (ms)", "expected_count": "Expected count", "net_sent_kbps": "Net sent (KB/s)", "samples": "Samples"} {
		if got := pptxMeasureLabel(metric); got != want {
			t.Errorf("pptxMeasureLabel(%q) = %q, want %q", metric, got, want)
		}
	}
	for value, want := range map[string]string{"859.0094082840235": "859.0", "0.123": "0.12", "1234567": "1,234,567", "2026": "2026", "-12345": "-12,345", "PASS": "PASS", "2026-06-09T17:00:00Z": "2026-06-09T17:00:00Z"} {
		if got := pptxValueText(value); got != want {
			t.Errorf("pptxValueText(%q) = %q, want %q", value, got, want)
		}
	}
}

// TestLatencySectionSelectsSeveralTransactions: two or more transactions
// select what merges (as the card does), and the population line names
// them; a selection the route refuses draws the population with a note.
func TestLatencySectionSelectsSeveralTransactions(t *testing.T) {
	series := &reportServerSeries{}
	query := latencyDistributionQuery{population: latencyPopulationTransaction}
	applyReportLatencySelection(&query, []string{"Login", " Search ", "Login"}, series)
	if !slices.Equal(query.names, []string{"Login", "Search"}) || query.name != "Login" || !query.matchesName("Search") || query.matchesName("Checkout") {
		t.Fatalf("query = %+v", query)
	}
	report := seriesSectionsReport()
	report.ServerSeries.LatencyNames = series.LatencyNames
	html, _, _ := renderSeriesBlock(t, report, "card.latency_distribution", reportSectionLatencyDistribution, &ReportBlockView{Transactions: []string{"Login", "Search"}})
	if !strings.Contains(html, "Population: Named transactions, Login, Search.") || strings.Contains(html, "whole population") {
		t.Fatalf("population line: %s", html)
	}
	// The population is named, never its route token: as the KPI tiles
	// name the set when the report collapses transactions, else by the
	// shared names.
	collapsible := &RunArchiveReport{MetricPopulations: map[string]ArchiveMetricPopulation{reportKPIPopulationTransaction: {ScriptOnly: &ArchiveScriptOnlyPopulation{}}}}
	for _, tc := range []struct {
		report      *RunArchiveReport
		token, want string
	}{
		{nil, "script", "Transactions"},
		{nil, "transaction", "Named transactions"},
		{nil, "request", "Requests / actions"},
		{nil, "", ""},
		{collapsible, "script", "Transactions"},
		{collapsible, "action", "Requests"},
		{collapsible, "transaction", "All recorded rows"},
	} {
		if got := reportLatencyPopulationLabel(tc.report, tc.token); got != tc.want {
			t.Errorf("reportLatencyPopulationLabel(%q) = %q, want %q", tc.token, got, tc.want)
		}
	}
	tooMany := make([]string, maxScopeExactNames+1)
	for index := range tooMany {
		tooMany[index] = "T" + strconv.Itoa(index)
	}
	refused := &reportServerSeries{}
	query = latencyDistributionQuery{population: latencyPopulationTransaction}
	applyReportLatencySelection(&query, tooMany, refused)
	if len(query.names) != 0 || query.name != "" || !strings.Contains(refused.LatencyNamesNote, "whole population is drawn") {
		t.Fatalf("refused selection: %+v %q", query, refused.LatencyNamesNote)
	}
}

// TestSharedSectionTakesTheFirstCardsView: two cards placing one section
// render it with the first card's view, even when that card has none.
func TestSharedSectionTakesTheFirstCardsView(t *testing.T) {
	profile := seriesTestProfile(t,
		ReportBlockRef{Block: "card.timeline"},
		ReportBlockRef{Block: "card.run_shape", View: steadyView()})
	view := profile.definition.sectionView("graphs")
	if view == nil || view.Window != nil {
		t.Fatalf("graphs view = %+v, want the first card's (whole run)", view)
	}
	profile = seriesTestProfile(t,
		ReportBlockRef{Block: "card.run_shape", View: steadyView()},
		ReportBlockRef{Block: "card.timeline"})
	if view := profile.definition.sectionView("graphs"); view == nil || view.Window == nil || view.Window.Mode != reportViewWindowSteady {
		t.Fatalf("graphs view = %+v, want steady", view)
	}
}

// TestAbsoluteWindowEdges: a window touching one recorded interval is that
// moment; one between sparse intervals is kept and says it holds none; a
// scoped report without started_at counts from the run's first interval,
// not the scope's.
func TestAbsoluteWindowEdges(t *testing.T) {
	report := seriesSectionsReport()
	report.Manifest.Provenance.StartedAt = nil
	last := seriesTestStart.Add(5 * time.Minute)
	point := resolveReportWindow(report, &ReportViewWindow{Mode: reportViewWindowAbsolute, FromMs: 300_000, ToMs: 400_000})
	if !point.bounded() || !point.From.Equal(last) || !point.To.Equal(last) || strings.Contains(point.Note, "whole run") {
		t.Fatalf("one-point window = %+v", point)
	}
	if !point.contains(last) || point.contains(last.Add(-time.Minute)) {
		t.Fatalf("one-point window contains the wrong moments: %+v", point)
	}
	first := resolveReportWindow(report, &ReportViewWindow{Mode: reportViewWindowAbsolute, FromMs: 0, ToMs: 0})
	if !first.bounded() || !first.From.Equal(seriesTestStart) || !first.To.Equal(seriesTestStart) {
		t.Fatalf("window at the first interval = %+v", first)
	}
	sparse := seriesSectionsReport()
	sparse.Manifest.Provenance.StartedAt = nil
	sparse.SummaryTimeline = []RunArchiveSummaryPoint{sparse.SummaryTimeline[0], sparse.SummaryTimeline[5]}
	between := resolveReportWindow(sparse, &ReportViewWindow{Mode: reportViewWindowAbsolute, FromMs: 60_000, ToMs: 120_000})
	if !between.bounded() || !strings.Contains(between.Note, "holds none of them") {
		t.Fatalf("between sparse intervals = %+v", between)
	}
	scoped := seriesSectionsReport()
	scoped.Manifest.Provenance.StartedAt = nil
	scoped.SummaryTimeline = scoped.SummaryTimeline[2:]
	scoped.unscopedTimelineStart = seriesTestStart
	window := resolveReportWindow(scoped, &ReportViewWindow{Mode: reportViewWindowAbsolute, FromMs: 180_000, ToMs: 240_000})
	if !window.From.Equal(seriesTestStart.Add(3*time.Minute)) || !window.To.Equal(seriesTestStart.Add(4*time.Minute)) {
		t.Fatalf("scoped window = %+v, want 17:03-17:04", window)
	}
}

// TestChartLegendIsLaidOutByWidth: a legend of long labels never overlaps
// and ends at the plot's right edge.
func TestChartLegendIsLaidOutByWidth(t *testing.T) {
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
	for _, series := range [][]reportChartSeries{
		{{Label: "Process memory"}, {Label: "Free memory"}},
		{{Label: "Process CPU"}, {Label: "Free CPU"}},
		{{Label: "DNS"}, {Label: "Connect"}, {Label: "TLS"}, {Label: "Server"}, {Label: "Download"}, {Label: "No TTFB (unsplit)"}},
	} {
		entries := reportChartLegendLayout(series, right, face)
		if entries[len(entries)-1].LabelEnd != right {
			t.Fatalf("legend does not end at the right edge: %+v", entries)
		}
		for index, entry := range entries {
			if entry.SwatchX+14 >= entry.LabelX || entry.LabelX >= entry.LabelEnd || entry.SwatchX < 0 {
				t.Fatalf("entry %d overlaps itself: %+v", index, entry)
			}
			if index > 0 && entries[index-1].LabelEnd >= entry.SwatchX {
				t.Fatalf("entries %d and %d overlap: %+v", index-1, index, entries)
			}
		}
	}
	// The rasterized chart still draws.
	if _, err := rasterizeReportCharts([]reportDocumentChartSpec{{ID: "c", Title: "Memory (MB)", Unit: "MB", Height: reportChartHeight, Series: []reportChartSeries{{Label: "Process memory", Color: reportChartAccent, Values: []float64{1, 2}}, {Label: "Free memory", Color: reportChartAccent2, Values: []float64{3, 4}}}}}); err != nil {
		t.Fatal(err)
	}
}

// TestReportResourceMergerUnalignedGenerators: generators whose samples
// fall unevenly into seconds, or that do not report a metric, do not make
// the merged line zigzag or sag toward zero.
func TestReportResourceMergerUnalignedGenerators(t *testing.T) {
	merger := newReportResourceMerger(reportSeriesMaxResourceBuckets, reportSeriesMaxResourceEntries)
	// gen-a samples at .95 s, gen-b at .05 s but drifting: every third
	// second gen-b lands twice in one bucket and misses the next.
	for second := range 12 {
		at := seriesTestStart.Add(time.Duration(second) * time.Second)
		merger.add(&ResourceSample{Timestamp: at.Add(950 * time.Millisecond), Generator: "gen-a", CPUProcessPct: 20, NetSentKbps: 100})
		offset := 50 * time.Millisecond
		if second%3 == 2 {
			offset = -100 * time.Millisecond // lands in the previous second
		}
		merger.add(&ResourceSample{Timestamp: at.Add(offset), Generator: "gen-b", CPUProcessPct: 80})
	}
	merged, _, generators, _ := merger.result()
	if generators != 2 {
		t.Fatalf("generators = %d", generators)
	}
	for _, sample := range merged {
		if sample.Timestamp.Before(seriesTestStart) {
			continue
		}
		if sample.CPUProcessPct != 50 {
			t.Fatalf("CPU zigzags: %v = %v (all %+v)", sample.Timestamp, sample.CPUProcessPct, merged)
		}
		// gen-b never reports network: the average is gen-a's, not half.
		if sample.NetSentKbps != 100 {
			t.Fatalf("network averaged with a generator that does not report it: %v", sample.NetSentKbps)
		}
	}
	// A generator gone for longer than the carry stops counting.
	gone := newReportResourceMerger(reportSeriesMaxResourceBuckets, reportSeriesMaxResourceEntries)
	gone.add(&ResourceSample{Timestamp: seriesTestStart, Generator: "gen-a", CPUProcessPct: 20})
	gone.add(&ResourceSample{Timestamp: seriesTestStart, Generator: "gen-b", CPUProcessPct: 80})
	gone.add(&ResourceSample{Timestamp: seriesTestStart.Add(10 * time.Second), Generator: "gen-a", CPUProcessPct: 20})
	merged, _, _, _ = gone.result()
	if merged[len(merged)-1].CPUProcessPct != 20 {
		t.Fatalf("a departed generator still counts: %+v", merged)
	}
}

// TestReportResourceMergerCarryIsATime: the carry spans about two seconds
// whatever the bucket width, at least one bucket, so a coarsened run does
// not keep a departed generator in the average for two wide buckets.
func TestReportResourceMergerCarryIsATime(t *testing.T) {
	for width, want := range map[time.Duration]int64{time.Second: 2, 2 * time.Second: 1, 32 * time.Second: 1, 128 * time.Second: 1, 0: 1} {
		if got := reportResourceCarryBuckets(width); got != want {
			t.Errorf("reportResourceCarryBuckets(%v) = %d, want %d", width, got, want)
		}
	}
	// Four buckets for 64 seconds: 16-second buckets. gen-b reports only
	// in the first; it stands in for the next bucket only.
	merger := newReportResourceMerger(4, 0)
	merger.add(&ResourceSample{Timestamp: seriesTestStart, Generator: "gen-b", CPUProcessPct: 80})
	for second := range 64 {
		merger.add(&ResourceSample{Timestamp: seriesTestStart.Add(time.Duration(second) * time.Second), Generator: "gen-a", CPUProcessPct: 20})
	}
	merged, _, _, width := merger.result()
	if width != 16*time.Second || len(merged) != 4 {
		t.Fatalf("coarsened to %d buckets of %v", len(merged), width)
	}
	if merged[1].CPUProcessPct != 50 {
		t.Fatalf("the next bucket does not carry gen-b: %+v", merged)
	}
	if merged[2].CPUProcessPct != 20 || merged[3].CPUProcessPct != 20 {
		t.Fatalf("gen-b is carried past the window: %+v", merged)
	}
}

// TestReportResourceMergerPointLimitCountsMergedBuckets: the bucket limit
// counts merged (time) buckets, not generator-buckets, so a large fleet
// keeps its points; the separate entry cap still bounds memory.
func TestReportResourceMergerPointLimitCountsMergedBuckets(t *testing.T) {
	fill := func(merger *reportResourceMerger, generators, seconds int) {
		for second := range seconds {
			at := seriesTestStart.Add(time.Duration(second) * time.Second)
			for generator := range generators {
				merger.add(&ResourceSample{Timestamp: at, Generator: "gen-" + strconv.Itoa(generator), CPUProcessPct: 40})
			}
		}
	}
	// 20 generators over 100 seconds against a 50-bucket limit and no
	// entry cap: 2-second buckets, 50 points (counting generator-buckets
	// would have left 2).
	wide := newReportResourceMerger(50, 0)
	fill(wide, 20, 100)
	merged, _, generators, width := wide.result()
	if generators != 20 || width != 2*time.Second || len(merged) != 50 {
		t.Fatalf("%d generators: %d buckets of %v", generators, len(merged), width)
	}
	// The entry cap widens the bucket only as far as it must.
	capped := newReportResourceMerger(50, 400)
	fill(capped, 20, 100)
	merged, _, _, width = capped.result()
	if capped.entries > 400 || width != 8*time.Second || len(merged) != 13 {
		t.Fatalf("capped: %d entries, %d buckets of %v", capped.entries, len(merged), width)
	}
	for _, sample := range merged {
		if sample.CPUProcessPct != 40 {
			t.Fatalf("merged bucket %+v", sample)
		}
	}
}

// TestReportDefinitionRendersTakeComposeSlots: a document rendered from a
// definition that places a series section takes a compose slot (it reads
// the archive series), in the formats the route attaches series for; a
// builtin:<id> definition, a definition without series sections and a
// profile render other than the deck do not.
func TestReportDefinitionRendersTakeComposeSlots(t *testing.T) {
	series := seriesTestProfile(t, ReportBlockRef{Block: "card.load_impact"})
	plain := seriesTestProfile(t, ReportBlockRef{Block: "section.verdict"}, ReportBlockRef{Block: "section.errors"}, ReportBlockRef{Block: "card.timeline"})
	if reportProfileReadsServerSeries(plain) {
		t.Fatalf("a definition without series sections reads series: %v", plain.IncludedSections)
	}
	builtin, ok := lookupBuiltinReportDefinition("builtin:engineer")
	if !ok {
		t.Fatal("no builtin:engineer")
	}
	builtinProfile, err := reportProfileForDefinition(builtin)
	if err != nil {
		t.Fatal(err)
	}
	archive := reportArchiveRouteSeriesFormats
	for _, tc := range []struct {
		name       string
		format     string
		definition bool
		profile    RunArchiveReportProfile
		formats    []string
		want       bool
	}{
		{"deck", "pptx", false, RunArchiveReportProfile{}, archive, true},
		{"series deck", "pptx", true, series, archive, true},
		{"series pdf", "pdf", true, series, archive, true},
		{"series docx", "docx", true, series, archive, true},
		{"series csv", "csv", true, series, archive, true},
		{"series html page", "html", true, series, []string{"html"}, true},
		{"archive route html is json", "html", true, series, archive, false},
		{"plain pdf", "pdf", true, plain, archive, false},
		{"builtin pdf", "pdf", true, builtinProfile, archive, false},
		{"builtin html", "html", true, builtinProfile, []string{"html"}, false},
		{"profile pdf", "pdf", false, RunArchiveReportProfile{}, archive, false},
		{"json", "", true, series, archive, false},
		{"analysis tables", "analysis_zip", true, series, archive, false},
	} {
		if got := reportRenderNeedsComposeSlots(tc.format, tc.definition, tc.profile, tc.formats...); got != tc.want {
			t.Errorf("%s: reportRenderNeedsComposeSlots(%q) = %v", tc.name, tc.format, got)
		}
	}
	pinReportGeneratedAt(t)
	disableChromiumForTest(t)
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	template := ReportDefinition{Name: "Load impact", BaseProfile: "engineer", Blocks: []ReportBlockRef{{ID: "b1", Block: "card.load_impact"}}}
	created := timeslotRequest(t, server, http.MethodPost, reportTemplatesRoute, template)
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	seriesID := url.QueryEscape(decodeReportTemplate(t, created).Definition.ID)
	builtinID := url.QueryEscape("builtin:engineer")
	for range reportComposeMaxInFlight {
		reportComposeSlots <- struct{}{}
	}
	busyPDF := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/report?format=pdf&definition="+seriesID, nil)
	busyHTML := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/report?definition="+seriesID, nil)
	freeArchiveHTML := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/report?format=html&definition="+seriesID, nil)
	freePDF := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/report?format=pdf&profile=engineer", nil)
	freeBuiltinPDF := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/report?format=pdf&definition="+builtinID, nil)
	freeBuiltinCSV := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/report?format=csv&definition="+builtinID, nil)
	freeBuiltinHTML := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/report?definition="+builtinID, nil)
	for range reportComposeMaxInFlight {
		<-reportComposeSlots
	}
	if busyPDF.Code != http.StatusTooManyRequests || busyHTML.Code != http.StatusTooManyRequests {
		t.Fatalf("series definition renders while busy: pdf %d, html %d", busyPDF.Code, busyHTML.Code)
	}
	for name, reply := range map[string]int{"archive html": freeArchiveHTML.Code, "profile pdf": freePDF.Code, "builtin pdf": freeBuiltinPDF.Code, "builtin csv": freeBuiltinCSV.Code, "builtin html": freeBuiltinHTML.Code} {
		if reply != http.StatusOK {
			t.Errorf("%s was refused while the slots were busy: %d", name, reply)
		}
	}
}

// TestApexctlReportBuiltinProfilesMatchTheController pins apexctl's list of
// built-in profiles (which it checks before contacting the controller) to
// the controller's.
func TestApexctlReportBuiltinProfilesMatchTheController(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "cmd", "apexctl", "report.go"))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, profile := range buildRunArchiveReportProfiles() {
		ids = append(ids, `"`+profile.ID+`"`)
	}
	want := "var reportBuiltinProfiles = []string{" + strings.Join(ids, ", ") + "}"
	if !strings.Contains(string(source), want) {
		t.Fatalf("cmd/apexctl/report.go does not declare %s", want)
	}
}
