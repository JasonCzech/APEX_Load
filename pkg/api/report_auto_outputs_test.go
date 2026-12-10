package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
)

// reportAutoOutputHarness is a run whose archive was durably finalized with
// one project template that generates html and pdf at run end, on a server
// whose renderer is a stand-in that counts its calls.
type reportAutoOutputHarness struct {
	server     *Server
	store      *storage.SQLiteStore
	test       *ManagedTest
	templateID string
	mu         sync.Mutex
	calls      map[string]int
	fail       error
}

func (h *reportAutoOutputHarness) renderCalls(format string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls[format]
}

func newReportAutoOutputHarness(t *testing.T, auto ReportDefinitionAuto) *reportAutoOutputHarness {
	t.Helper()
	root := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", root)
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	h := &reportAutoOutputHarness{store: store, calls: map[string]int{}}
	def := sampleReportTemplate("Run-end review")
	def.Auto = &auto
	normalized, err := normalizeReportTemplate(def, uuid.NewString())
	if err != nil {
		t.Fatalf("template: %v", err)
	}
	payload, _ := json.Marshal(normalized)
	if err := store.CreateReportDefinition(&storage.StoredReportDefinition{ID: normalized.ID, ProjectID: storage.DefaultProjectID, Name: normalized.Name, DefinitionJSON: string(payload)}); err != nil {
		t.Fatal(err)
	}
	h.templateID = normalized.ID
	previousRender, previousDelay := renderReportAutoOutput, reportAutoOutputRetryDelay
	renderReportAutoOutput = func(_ context.Context, _ *Server, testID string, def ReportDefinition, format string) ([]byte, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.calls[format]++
		if h.fail != nil {
			return nil, h.fail
		}
		return []byte("<html><body><h2>" + def.Name + "</h2><p>" + testID + " " + format + "</p></body></html>"), nil
	}
	reportAutoOutputRetryDelay = 0
	t.Cleanup(func() { renderReportAutoOutput, reportAutoOutputRetryDelay = previousRender, previousDelay })
	h.server = NewServer(ServerConfig{Store: store})
	test, record := createArchiveFinalizationTest(t, store, "auto-run", root)
	h.server.runner.mu.Lock()
	h.server.runner.tests[test.ID] = test
	h.server.runner.mu.Unlock()
	if err := h.server.runner.finalizeRunArchiveDurably(context.Background(), test, record, true); err != nil {
		t.Fatalf("finalize: %v", err)
	}
	h.test = test
	return h
}

func (h *reportAutoOutputHarness) rows(t *testing.T) map[string]storage.ReportAutoOutput {
	t.Helper()
	rows, err := h.store.ListReportAutoOutputs(h.test.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]storage.ReportAutoOutput{}
	for _, row := range rows {
		out[row.Format] = row
	}
	return out
}

// TestReportAutoOutputEnqueuedAtArchiveCommit: the durable archive commit
// queues one row per format of a template that generates at run end; a
// refresh of the archive (a later commit) queues nothing again.
func TestReportAutoOutputEnqueuedAtArchiveCommit(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html", "pdf"}})
	rows := h.rows(t)
	if len(rows) != 2 || rows["html"].Status != storage.ReportAutoOutputQueued || rows["pdf"].DefinitionID != h.templateID {
		t.Fatalf("queued = %+v", rows)
	}
	refresh, err := h.store.BumpArchiveRefreshJob(h.test.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.store.ClaimReportAutoOutput(h.test.ID, h.templateID, "html", 0); err != nil {
		t.Fatal(err)
	}
	if err := h.server.runner.processArchiveRefreshJob(context.Background(), refresh); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	after := h.rows(t)
	if len(after) != 2 || after["html"].Status != storage.ReportAutoOutputGenerating {
		t.Fatalf("a refresh re-queued the run-end reports: %+v", after)
	}
}

// TestReportAutoOutputListedOnRun: the worker renders each format, the
// archive refresh publishes the files as declared artifacts of the run, the
// rows complete with their artifact, the run lists them with a download URL,
// and the archive file route serves the bytes.
func TestReportAutoOutputListedOnRun(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html", "pdf"}})
	if err := h.server.retryReportAutoOutputs(context.Background()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	rows := h.rows(t)
	for _, format := range []string{"html", "pdf"} {
		row := rows[format]
		if row.Status != storage.ReportAutoOutputComplete || row.Attempts != 1 || row.Artifact != reportAutoOutputArtifactName(h.templateID, format) {
			t.Fatalf("%s row = %+v", format, row)
		}
	}
	catalog, err := h.store.GetRunArchive(h.test.ID)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := loadRunArchiveManifestFromRecord(catalog)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.ReportAutoOutputs) != 2 || manifest.ReportAutoOutputs[0].DefinitionName != "Run-end review" {
		t.Fatalf("manifest outputs = %+v", manifest.ReportAutoOutputs)
	}
	declared := 0
	for _, artifact := range manifest.Artifacts {
		if artifact.Kind == "report" && artifact.RecordType == reportAutoOutputRecordType && len(artifact.SHA256) == 64 {
			declared++
		}
	}
	if declared != 2 {
		t.Fatalf("declared report artifacts = %d in %+v", declared, manifest.Artifacts)
	}
	reply := timeslotRequest(t, h.server, http.MethodGet, "/api/v1/tests/"+h.test.ID+"/report/auto-outputs", nil)
	if reply.Code != http.StatusOK {
		t.Fatalf("list: %d %s", reply.Code, reply.Body.String())
	}
	var listed ReportAutoOutputsResponse
	if err := json.Unmarshal(reply.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Outputs) != 2 {
		t.Fatalf("listed = %+v", listed)
	}
	for _, output := range listed.Outputs {
		if !output.Final || output.DefinitionName != "Run-end review" || output.MaxAttempts != storage.ReportAutoOutputMaxAttempts || output.DownloadURL == "" {
			t.Fatalf("listed output = %+v", output)
		}
		file := timeslotRequest(t, h.server, http.MethodGet, output.DownloadURL, nil)
		if file.Code != http.StatusOK || !bytes.Contains(file.Body.Bytes(), []byte(h.test.ID+" "+output.Format)) {
			t.Fatalf("download %s: %d %s", output.DownloadURL, file.Code, file.Body.String())
		}
		if ct := file.Header().Get("Content-Type"); ct != "application/octet-stream" {
			t.Fatalf("download content type %q", ct)
		}
	}
	// Nothing is left pending, and a later sweep renders nothing again.
	if err := h.server.retryReportAutoOutputs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.renderCalls("html") != 1 || h.renderCalls("pdf") != 1 {
		t.Fatalf("render calls html=%d pdf=%d", h.renderCalls("html"), h.renderCalls("pdf"))
	}
	// A later adjunct refresh (a notes edit) keeps the reports declared.
	refresh, err := h.store.BumpArchiveRefreshJob(h.test.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.server.runner.processArchiveRefreshJob(context.Background(), refresh); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if published, err := h.server.publishedReportAutoOutputs(context.Background(), h.test.ID); err != nil || len(published) != 2 {
		t.Fatalf("after a refresh the archive declares %v", published)
	}
}

// TestReportAutoOutputRetriesAreBounded: a failing render is tried three
// times, the error is recorded on the row and the run's outcome is unchanged.
func TestReportAutoOutputRetriesAreBounded(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html"}})
	h.fail = errors.New("renderer exploded")
	for sweep := 0; sweep < 5; sweep++ {
		if err := h.server.retryReportAutoOutputs(context.Background()); err != nil {
			t.Fatalf("sweep %d: %v", sweep, err)
		}
	}
	if calls := h.renderCalls("html"); calls != storage.ReportAutoOutputMaxAttempts {
		t.Fatalf("render attempts = %d, want %d", calls, storage.ReportAutoOutputMaxAttempts)
	}
	row := h.rows(t)["html"]
	if row.Status != storage.ReportAutoOutputFailed || row.Attempts != storage.ReportAutoOutputMaxAttempts || !strings.Contains(row.Error, "renderer exploded") {
		t.Fatalf("row = %+v", row)
	}
	durable, err := h.store.GetTest(h.test.ID)
	if err != nil || durable.Status != "COMPLETE" {
		t.Fatalf("run outcome changed: %+v, %v", durable, err)
	}
	reply := timeslotRequest(t, h.server, http.MethodGet, "/api/v1/tests/"+h.test.ID+"/report/auto-outputs", nil)
	var listed ReportAutoOutputsResponse
	if err := json.Unmarshal(reply.Body.Bytes(), &listed); err != nil || len(listed.Outputs) != 1 || !listed.Outputs[0].Final || listed.Outputs[0].DownloadURL != "" || listed.Outputs[0].Error == "" {
		t.Fatalf("listed failure = %+v, %v", listed, err)
	}
}

// TestReportAutoOutputOnlyOnPrimaryLeader: a follower leaves the queue
// alone; the execution leader at slot 0 drains it.
func TestReportAutoOutputOnlyOnPrimaryLeader(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html"}})
	h.server.runner.leadership = newExecutionLeadership(h.store, "follower")
	if err := h.server.retryReportAutoOutputs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.renderCalls("html") != 0 || h.rows(t)["html"].Status != storage.ReportAutoOutputQueued {
		t.Fatalf("a follower generated the report: calls %d, row %+v", h.renderCalls("html"), h.rows(t)["html"])
	}
	h.server.runner.leadership = nil
	if err := h.server.retryReportAutoOutputs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.renderCalls("html") != 1 || h.rows(t)["html"].Status != storage.ReportAutoOutputComplete {
		t.Fatalf("the leader did not generate the report: %+v", h.rows(t)["html"])
	}
}

// TestReportAutoOutputAbandonedWhenTemplateDeleted: a template deleted before
// its row runs abandons the row, visibly, without rendering or an error; a
// template that stopped generating a format abandons that format's row.
func TestReportAutoOutputAbandonedWhenTemplateDeleted(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html"}})
	if ok, err := h.store.DeleteReportDefinitionIfRevision(h.templateID, storage.DefaultProjectID, 1); err != nil || !ok {
		t.Fatalf("delete template: %v, %v", ok, err)
	}
	if err := h.server.retryReportAutoOutputs(context.Background()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	row := h.rows(t)["html"]
	if row.Status != storage.ReportAutoOutputAbandoned || !strings.Contains(row.Error, "deleted") || h.renderCalls("html") != 0 {
		t.Fatalf("row = %+v, calls %d", row, h.renderCalls("html"))
	}
	if pending, err := h.store.ListPendingReportAutoOutputs(100, 0); err != nil || len(pending) != 0 {
		t.Fatalf("pending after abandon = %v, %v", pending, err)
	}
}

func TestReportAutoOutputAbandonedWhenTemplateStopsGenerating(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html", "pdf"}})
	def := sampleReportTemplate("Run-end review")
	def.ID = h.templateID
	def.Auto = &ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html"}}
	normalized, err := normalizeReportTemplate(def, h.templateID)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(normalized)
	if ok, err := h.store.UpdateReportDefinitionIfRevision(&storage.StoredReportDefinition{ID: h.templateID, ProjectID: storage.DefaultProjectID, Name: normalized.Name, DefinitionJSON: string(payload)}, 1); err != nil || !ok {
		t.Fatalf("update: %v %v", ok, err)
	}
	if err := h.server.retryReportAutoOutputs(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows := h.rows(t)
	if rows["pdf"].Status != storage.ReportAutoOutputAbandoned || rows["html"].Status != storage.ReportAutoOutputComplete {
		t.Fatalf("rows = %+v", rows)
	}
}

// TestReportAutoOutputRendersServerOnlyInUTC renders a template through the
// real server-only path: the template's titles and notes, times in UTC, and
// the PDF and Word writers' file signatures.
func TestReportAutoOutputRendersServerOnlyInUTC(t *testing.T) {
	pinReportGeneratedAt(t)
	disableChromiumForTest(t)
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	def := sampleReportTemplate("Release review")
	def.ID = "tmpl-1"
	html, err := server.renderReportDefinitionServerOnly(context.Background(), "native", def, "html")
	if err != nil {
		t.Fatalf("html: %v", err)
	}
	if !bytes.Contains(html, []byte("Errors seen")) || !bytes.Contains(html, []byte("Watch the 503s.")) || !bytes.Contains(html, []byte("UTC")) {
		t.Fatalf("html report lacks the template's blocks or UTC")
	}
	// The HTML file (and so the Confluence page) reads the archived series
	// for its series sections, as the GET report route does.
	series := def
	series.Blocks = append(append([]ReportBlockRef(nil), def.Blocks...), ReportBlockRef{ID: "b4", Block: "section." + reportSectionPhasesTimeline}, ReportBlockRef{ID: "b5", Block: "section." + reportSectionLatencyDistribution})
	seriesHTML, err := server.renderReportDefinitionServerOnly(context.Background(), "native", series, "html")
	if err != nil {
		t.Fatalf("html with series sections: %v", err)
	}
	if bytes.Contains(seriesHTML, []byte("which this export did not read")) {
		t.Fatal("the run-end HTML report did not read the archived series")
	}
	pdf, err := server.renderReportDefinitionServerOnly(context.Background(), "native", def, "pdf")
	if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF")) {
		t.Fatalf("pdf: %v", err)
	}
	docx, err := server.renderReportDefinitionServerOnly(context.Background(), "native", def, "docx")
	if err != nil || !bytes.HasPrefix(docx, []byte("PK")) {
		t.Fatalf("docx: %v", err)
	}
	// The deck is the GET report route's pptx for the definition: a
	// PowerPoint package whose slides carry the template's blocks.
	deck, err := server.renderReportDefinitionServerOnly(context.Background(), "native", def, "pptx")
	if err != nil {
		t.Fatalf("pptx: %v", err)
	}
	if !reportAutoOutputDeckContains(t, deck, "Errors seen") {
		t.Fatal("pptx slides lack the template's blocks")
	}
	if _, err := server.renderReportDefinitionServerOnly(context.Background(), "native", def, "xlsx"); err == nil {
		t.Fatal("an unsupported format rendered")
	}
}

// reportAutoOutputDeckContains reports whether a slide of a PowerPoint
// package contains text.
func reportAutoOutputDeckContains(t *testing.T, deck []byte, text string) bool {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(deck), int64(len(deck)))
	if err != nil {
		t.Fatalf("pptx is not a package: %v", err)
	}
	presentation := false
	found := false
	for _, file := range reader.File {
		if file.Name == "ppt/presentation.xml" {
			presentation = true
		}
		if !strings.HasPrefix(file.Name, "ppt/slides/slide") {
			continue
		}
		rc, err := file.Open()
		if err != nil {
			t.Fatalf("open %s: %v", file.Name, err)
		}
		body, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read %s: %v", file.Name, err)
		}
		if bytes.Contains(body, []byte(text)) {
			found = true
		}
	}
	if !presentation {
		t.Fatal("pptx package lacks ppt/presentation.xml")
	}
	return found
}

// TestReportDefinitionAutoValidation: auto takes the registered formats once
// each (html, pdf, docx and pptx), refuses others, and on_run_end
// needs something to produce; unknown keys inside auto are refused by the
// strict decoder as before.
func TestReportDefinitionAutoValidation(t *testing.T) {
	base := sampleReportTemplate("Auto")
	check := func(auto ReportDefinitionAuto) error {
		def := base
		def.Auto = &auto
		_, err := normalizeReportTemplate(def, "tmpl-auto")
		return err
	}
	if err := check(ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"HTML", "pdf", "html", "docx"}, Confluence: true}); err != nil {
		t.Fatalf("valid auto: %v", err)
	}
	if err := check(ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"csv"}}); err == nil {
		t.Fatal("csv accepted")
	}
	if err := check(ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"pptx"}}); err != nil {
		t.Fatalf("pptx refused: %v", err)
	}
	if err := check(ReportDefinitionAuto{OnRunEnd: true}); err == nil {
		t.Fatal("on_run_end with nothing to produce accepted")
	}
	if err := check(ReportDefinitionAuto{OnRunEnd: false, Formats: []string{"html"}}); err != nil {
		t.Fatalf("dormant auto: %v", err)
	}
	server, _ := baselineTestServer(t)
	body := map[string]any{"name": "X", "base_profile": "engineer", "blocks": []any{map[string]any{"id": "b1", "block": "section.verdict"}}, "auto": map[string]any{"on_run_end": true, "formats": []string{"html"}, "email": true}}
	if reply := timeslotRequest(t, server, http.MethodPost, reportTemplatesRoute, body); reply.Code != http.StatusBadRequest {
		t.Fatalf("unknown auto key: %d %s", reply.Code, reply.Body.String())
	}
}

// TestConfluenceTemplatePageBody: a template page keeps headings, text and
// tables of the rendered report, without attributes, scripts, styles or
// figures; the fixed page is unchanged without template blocks.
func TestConfluenceTemplatePageBody(t *testing.T) {
	rendered := []byte(`<!doctype html><html><head><style>h2{color:red}</style><script>alert(1)</script></head><body>
<section class="x" onclick="evil()"><h2 id="a">Errors seen</h2><div class="analyst"><p>Watch the &lt;503s&gt;.</p></div>
<svg><text>chart</text></svg><table class="t"><tr><th>Name</th><td data-x="1">checkout</td></tr></table><img src="data:x"></section></body></html>`)
	body, err := confluenceStorageFromReportHTML(rendered)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"<script", "alert", "<style", "color:red", "<svg", "chart", "onclick", "class=", "<img", "<section", "<div"} {
		if strings.Contains(body, bad) {
			t.Fatalf("converted body keeps %q: %s", bad, body)
		}
	}
	for _, want := range []string{"<h2>Errors seen</h2>", "<p>Watch the &lt;503s&gt;.</p>", "<th>Name</th>", "<td>checkout</td>"} {
		if !strings.Contains(body, want) {
			t.Fatalf("converted body lacks %q: %s", want, body)
		}
	}
	report := &RunArchiveReport{Manifest: &RunArchiveManifest{TestID: "run-1", TestName: "Checkout", Status: "COMPLETE"}}
	page := confluencePageBody(report, "https://apex.example/#/report/run-1", body)
	if !strings.Contains(page, "<h2>Errors seen</h2>") || strings.Contains(page, "<h2>Summary</h2>") || !strings.Contains(page, "Open full report") {
		t.Fatalf("template page = %s", page)
	}
	if fixed := confluencePageBody(report, ""); !strings.Contains(fixed, "<h2>Summary</h2>") {
		t.Fatalf("fixed page changed: %s", fixed)
	}
	if title := confluenceTemplatePageTitle(report, "run-1", "Weekly", "0f8e2c1a-1111-2222-3333-444455556666"); title != "Checkout — Weekly [0f8e2c1a] — APEX Load run run-1" {
		t.Fatalf("title = %q", title)
	}
	// Two templates whose names share their first 60 characters get
	// different, stable titles.
	long := strings.Repeat("Quarterly release readiness review ", 3)
	first := confluenceTemplatePageTitle(report, "run-1", long+"A", "aaaaaaaa-0000")
	second := confluenceTemplatePageTitle(report, "run-1", long+"B", "bbbbbbbb-0000")
	if first == second || first != confluenceTemplatePageTitle(report, "run-1", long+"A", "aaaaaaaa-0000") {
		t.Fatalf("titles collide or drift: %q / %q", first, second)
	}
}

// TestConfluenceTemplatePageTablesAndNavigation: a table caption becomes a
// bold paragraph before its table (storage XHTML has no caption), cells keep
// a valid colspan/rowspan and nothing else, and the report's in-page
// navigation links are left out.
func TestConfluenceTemplatePageTablesAndNavigation(t *testing.T) {
	rendered := []byte(`<html><body><a class="skip-link" href="#main">Skip to report</a>
<table><caption>Run <em>summary</em></caption><tr><th colspan="2" class="x">Both</th><td rowspan="3">Tall</td><td colspan="1">One</td><td colspan="9999">Huge</td><td colspan="2&quot; onclick=&quot;x">Bad</td></tr></table>
<a class="back-link" href="#contents">Back to contents</a><p>after</p></body></html>`)
	body, err := confluenceStorageFromReportHTML(rendered)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<p><strong>Run summary</strong></p><table>`, `<th colspan="2">Both</th>`, `<td rowspan="3">Tall</td>`, `<td>One</td>`, `<td>Huge</td>`, `<td>Bad</td>`, `<p>after</p>`} {
		if !strings.Contains(body, want) {
			t.Fatalf("converted body lacks %q: %s", want, body)
		}
	}
	for _, bad := range []string{"<caption", "Back to contents", "Skip to report", "class=", "onclick", "9999"} {
		if strings.Contains(body, bad) {
			t.Fatalf("converted body keeps %q: %s", bad, body)
		}
	}
	if strings.Index(body, "Run summary") > strings.Index(body, "<table>") {
		t.Fatalf("caption is not before its table: %s", body)
	}
}

// TestReportAutoOutputFilesHaveTheirOwnAllowance (review H1): the run-end
// files of a run are not charged to the 64 MiB adjunct allowance the notes,
// test manifest and archive manifest share; two 40 MiB files store together
// and the adjunct allowance is untouched. A file over the per-file cap, or a
// new file past the per-run file cap, is left out with its reason while the
// others are stored.
func TestReportAutoOutputFilesHaveTheirOwnAllowance(t *testing.T) {
	root := t.TempDir()
	budget, err := newArchiveAdjunctBudget(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer budget.close()
	before := budget.remaining
	tr := &TestRunner{}
	id := "00000000-0000-0000-0000-000000000001"
	staged := func(format string, size int) stagedReportAutoOutput {
		return stagedReportAutoOutput{
			output: RunArchiveReportAutoOutput{Name: reportAutoOutputArtifactName(id, format), DefinitionID: id, Format: format},
			data:   bytes.Repeat([]byte(format[:1]), size),
			result: &stagedReportAutoOutputResult{},
		}
	}
	files := []stagedReportAutoOutput{staged("pdf", 40<<20), staged("pptx", 40<<20), staged("docx", reportAutoOutputMaxBytes+1)}
	tr.stageReportAutoOutputs("run-1", files)
	defer tr.clearStagedReportAutoOutputs("run-1")
	manifest := &RunArchiveManifest{TestID: "run-1"}
	if err := tr.writeStagedReportAutoOutputs("run-1", root, manifest, budget); err != nil {
		t.Fatalf("two 40 MiB run-end files did not store together: %v", err)
	}
	if len(manifest.ReportAutoOutputs) != 2 {
		t.Fatalf("declared = %+v", manifest.ReportAutoOutputs)
	}
	if files[0].result.get() != nil || files[1].result.get() != nil {
		t.Fatalf("stored files carry errors: %v / %v", files[0].result.get(), files[1].result.get())
	}
	if err := files[2].result.get(); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("oversized file result = %v", err)
	}
	if budget.remaining != before || budget.failure() != nil {
		t.Fatalf("the adjunct allowance was charged: %d of %d left, failure %v", budget.remaining, before, budget.failure())
	}
	if err := writeArchiveArtifactDurableWithBudget(root, runArchiveManifestFileName, []byte("{}"), 0o644, budget); err != nil {
		t.Fatalf("the manifest no longer fits after the reports: %v", err)
	}

	// The per-run file cap: a run already keeping the most files takes no
	// new one, but replaces one it keeps.
	full := &RunArchiveManifest{TestID: "run-2"}
	for i := 0; i < reportAutoOutputMaxFilesPerRun; i++ {
		full.ReportAutoOutputs = append(full.ReportAutoOutputs, RunArchiveReportAutoOutput{Name: fmt.Sprintf("report-%08d-0000-0000-0000-000000000000.html", i), Format: "html"})
	}
	extra := staged("html", 16)
	replacement := stagedReportAutoOutput{output: RunArchiveReportAutoOutput{Name: full.ReportAutoOutputs[0].Name, Format: "html"}, data: []byte("new"), result: &stagedReportAutoOutputResult{}}
	tr.stageReportAutoOutputs("run-2", []stagedReportAutoOutput{extra, replacement})
	defer tr.clearStagedReportAutoOutputs("run-2")
	if err := tr.writeStagedReportAutoOutputs("run-2", root, full, budget); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(extra.result.get(), errReportAutoOutputRunFileLimit) || replacement.result.get() != nil || len(full.ReportAutoOutputs) != reportAutoOutputMaxFilesPerRun {
		t.Fatalf("cap: extra %v, replacement %v, files %d", extra.result.get(), replacement.result.get(), len(full.ReportAutoOutputs))
	}
}

// TestReportAutoOutputLargeFilesPublish (review H1, end to end): two 40 MiB
// reports of one run are both published (in separate archive versions, so
// no more than one batch is held in memory) and both rows complete.
func TestReportAutoOutputLargeFilesPublish(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html", "pdf"}})
	renderReportAutoOutput = func(_ context.Context, _ *Server, _ string, _ ReportDefinition, format string) ([]byte, error) {
		return bytes.Repeat([]byte(format[:1]), 40<<20), nil
	}
	if err := h.server.retryReportAutoOutputs(context.Background()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	rows := h.rows(t)
	for _, format := range []string{"html", "pdf"} {
		if row := rows[format]; row.Status != storage.ReportAutoOutputComplete || row.Attempts != 1 {
			t.Fatalf("%s row = %+v", format, row)
		}
	}
	if published, err := h.server.publishedReportAutoOutputs(context.Background(), h.test.ID); err != nil || len(published) != 2 {
		t.Fatalf("published = %v", published)
	}
}

// TestReportAutoOutputConfluenceNeedsAutoPublish (review M2): a template's
// page publishes only to connections set to publish automatically; with
// none the row is abandoned with the reason and nothing is rendered.
func TestReportAutoOutputConfluenceNeedsAutoPublish(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Confluence: true})
	if err := h.store.CreateConfluenceConnection(&storage.ConfluenceConnection{
		ID: "wiki-manual", ProjectID: storage.DefaultProjectID, Name: "Manual only", Enabled: true,
		SiteURL: "https://example.atlassian.net", Email: "bot@example.com", SpaceID: "1", ParentPageID: "2", TokenSecretName: "wiki-token",
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.server.retryReportAutoOutputs(context.Background()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	row := h.rows(t)[storage.ReportAutoOutputFormatConfluence]
	if row.Status != storage.ReportAutoOutputAbandoned || row.Error != reportAutoConfluenceNoDestination || h.renderCalls("html") != 0 {
		t.Fatalf("row = %+v, html renders %d", row, h.renderCalls("html"))
	}
	if links := joinReportAutoOutputLinks([]string{strings.Repeat("a", reportAutoOutputMaxLinkBytes-10), "https://wiki/page-two"}); links != strings.Repeat("a", reportAutoOutputMaxLinkBytes-10) {
		t.Fatalf("links were cut inside a URL: %d bytes", len(links))
	}
}

// TestReportAutoOutputAfterArchiveRemoved (review L5): once retention removed
// the run's archive (the run kept), queued rows are abandoned with the
// reason instead of failing three times, and complete rows lose their
// download link.
func TestReportAutoOutputAfterArchiveRemoved(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html", "pdf"}})
	claim, claimed, err := h.store.ClaimReportAutoOutput(h.test.ID, h.templateID, "html", 0)
	if err != nil || !claimed {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	if err := h.store.FinishReportAutoOutput(h.test.ID, h.templateID, "html", claim.Attempts, storage.ReportAutoOutputComplete, reportAutoOutputArtifactName(h.templateID, "html"), ""); err != nil {
		t.Fatal(err)
	}
	if err := h.store.DeleteRunArchive(h.test.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.server.retryReportAutoOutputs(context.Background()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	rows := h.rows(t)
	if rows["pdf"].Status != storage.ReportAutoOutputAbandoned || !strings.Contains(rows["pdf"].Error, "archive was removed") || h.renderCalls("pdf") != 0 {
		t.Fatalf("pdf row = %+v", rows["pdf"])
	}
	reply := timeslotRequest(t, h.server, http.MethodGet, "/api/v1/tests/"+h.test.ID+"/report/auto-outputs", nil)
	var listed ReportAutoOutputsResponse
	if err := json.Unmarshal(reply.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	for _, output := range listed.Outputs {
		if output.DownloadURL != "" {
			t.Fatalf("a removed archive's file is still linked: %+v", output)
		}
	}
}

// TestReportAutoOutputStopsWhenLeadershipLost (review L3): a controller that
// is no longer the execution leader claims nothing more.
func TestReportAutoOutputStopsWhenLeadershipLost(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html", "pdf"}})
	renderReportAutoOutput = func(_ context.Context, s *Server, _ string, _ ReportDefinition, format string) ([]byte, error) {
		h.mu.Lock()
		h.calls[format]++
		h.mu.Unlock()
		// Leadership moves away during the first render.
		s.runner.leadership = newExecutionLeadership(h.store, "follower")
		return []byte("<html><body>" + format + "</body></html>"), nil
	}
	_ = h.server.retryReportAutoOutputs(context.Background())
	if calls := h.renderCalls("html") + h.renderCalls("pdf"); calls != 1 {
		t.Fatalf("renders after leadership was lost = %d, want 1", calls)
	}
	rows := h.rows(t)
	queued := 0
	for _, row := range rows {
		if row.Status == storage.ReportAutoOutputGenerating {
			t.Fatalf("a claimed row was left generating: %+v", row)
		}
		if row.Status == storage.ReportAutoOutputQueued {
			queued++
		}
	}
	if queued != 1 {
		t.Fatalf("rows = %+v", rows)
	}
}

// TestReportTemplateUpdateKeepsAuto (review M1, L6): an update that leaves
// auto out keeps the stored run-end outputs; an explicit null or {} clears
// them; values stored before the formats were narrowed are normalized on
// update but still refused when new.
func TestReportTemplateUpdateKeepsAuto(t *testing.T) {
	server, store := baselineTestServer(t)
	def := sampleReportTemplate("Auto kept")
	def.Auto = &ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"pdf"}, Confluence: true}
	created := timeslotRequest(t, server, http.MethodPost, reportTemplatesRoute, def)
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	template := decodeReportTemplate(t, created)
	id := template.Definition.ID
	edit := template.Definition
	edit.Auto = nil
	edit.Name = "Auto kept, renamed"
	reply := timeslotRequest(t, server, http.MethodPut, templateRoute(id, ""), ReportTemplateUpdateRequest{Definition: edit, ExpectedRevision: 1})
	if reply.Code != http.StatusOK {
		t.Fatalf("update: %d %s", reply.Code, reply.Body.String())
	}
	if got := decodeReportTemplate(t, reply).Definition.Auto; got == nil || !got.OnRunEnd || !got.Confluence || len(got.Formats) != 1 {
		t.Fatalf("an update without auto changed it: %+v", got)
	}
	// An explicit null clears it.
	raw, _ := json.Marshal(edit)
	var withNull map[string]any
	_ = json.Unmarshal(raw, &withNull)
	withNull["auto"] = nil
	reply = timeslotRequest(t, server, http.MethodPut, templateRoute(id, ""), map[string]any{"definition": withNull, "expected_revision": 2})
	if reply.Code != http.StatusOK || decodeReportTemplate(t, reply).Definition.Auto != nil {
		t.Fatalf("null auto: %d %s", reply.Code, reply.Body.String())
	}
	// {} clears it too.
	withNull["auto"] = map[string]any{}
	reply = timeslotRequest(t, server, http.MethodPut, templateRoute(id, ""), map[string]any{"definition": withNull, "expected_revision": 3})
	if reply.Code != http.StatusOK || decodeReportTemplate(t, reply).Definition.Auto != nil {
		t.Fatalf("empty auto: %d %s", reply.Code, reply.Body.String())
	}
	// A template stored with csv (and one stored with nothing to generate)
	// still saves: csv is dropped, and an on_run_end left with nothing is
	// turned off. A new csv is still refused.
	row, err := store.GetReportDefinition(id)
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]any
	_ = json.Unmarshal([]byte(row.DefinitionJSON), &stored)
	stored["auto"] = map[string]any{"on_run_end": true, "formats": []string{"csv", "html"}, "confluence": false}
	legacy, _ := json.Marshal(stored)
	row.DefinitionJSON = string(legacy)
	if ok, err := store.UpdateReportDefinitionIfRevision(&row, 4); err != nil || !ok {
		t.Fatalf("seed legacy: %v %v", ok, err)
	}
	reply = timeslotRequest(t, server, http.MethodPut, templateRoute(id, ""), ReportTemplateUpdateRequest{Definition: edit, ExpectedRevision: 5})
	if reply.Code != http.StatusOK {
		t.Fatalf("legacy csv update: %d %s", reply.Code, reply.Body.String())
	}
	if got := decodeReportTemplate(t, reply).Definition.Auto; got == nil || !got.OnRunEnd || len(got.Formats) != 1 || got.Formats[0] != "html" {
		t.Fatalf("legacy csv normalized to %+v", got)
	}
	stored["auto"] = map[string]any{"on_run_end": true, "formats": []string{"csv"}}
	legacy, _ = json.Marshal(stored)
	row.DefinitionJSON = string(legacy)
	if ok, err := store.UpdateReportDefinitionIfRevision(&row, 6); err != nil || !ok {
		t.Fatalf("seed legacy: %v %v", ok, err)
	}
	reply = timeslotRequest(t, server, http.MethodPut, templateRoute(id, ""), ReportTemplateUpdateRequest{Definition: edit, ExpectedRevision: 7})
	if reply.Code != http.StatusOK {
		t.Fatalf("legacy empty update: %d %s", reply.Code, reply.Body.String())
	}
	if got := decodeReportTemplate(t, reply).Definition.Auto; got != nil {
		t.Fatalf("legacy auto with nothing to generate normalized to %+v", got)
	}
	edit.Auto = &ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"csv"}}
	if reply := timeslotRequest(t, server, http.MethodPut, templateRoute(id, ""), ReportTemplateUpdateRequest{Definition: edit, ExpectedRevision: 8}); reply.Code != http.StatusBadRequest {
		t.Fatalf("new csv: %d %s", reply.Code, reply.Body.String())
	}
}

// TestReportAutoOutputFailingRunDoesNotBlockQueue (round 2 #1): a run whose
// processing keeps failing (here its archive manifest cannot be read) is
// passed over without an attempt counted and moved behind the other runs,
// whose reports are still generated.
func TestReportAutoOutputFailingRunDoesNotBlockQueue(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html"}})
	bad, record := createArchiveFinalizationTest(t, h.store, "bad-run", os.Getenv("APEXLOAD_ARCHIVE_DIR"))
	h.server.runner.mu.Lock()
	h.server.runner.tests[bad.ID] = bad
	h.server.runner.mu.Unlock()
	if err := h.server.runner.finalizeRunArchiveDurably(context.Background(), bad, record, true); err != nil {
		t.Fatalf("finalize bad-run: %v", err)
	}
	catalogued, err := h.store.GetRunArchive(bad.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(catalogued.ManifestPath); err != nil {
		t.Fatal(err)
	}
	// The healthy run's rows go behind the failing run's.
	if err := h.store.DeferReportAutoOutputs(h.test.ID, 0, 24*time.Hour, "setup"); err != nil {
		t.Fatal(err)
	}
	head, err := h.store.ListPendingReportAutoOutputs(1, 0)
	if err != nil || len(head) != 1 || head[0].TestID != bad.ID {
		t.Fatalf("setup: head of the queue = %+v, %v", head, err)
	}
	before := head[0].UpdatedAt
	err = h.server.retryReportAutoOutputs(context.Background())
	if err == nil || !strings.Contains(err.Error(), bad.ID) {
		t.Fatalf("drain error = %v, want the failing run's", err)
	}
	if row := h.rows(t)["html"]; row.Status != storage.ReportAutoOutputComplete {
		t.Fatalf("the failing run blocked the healthy run: %+v", row)
	}
	rows, err := h.store.ListReportAutoOutputs(bad.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("bad-run rows = %+v, %v", rows, err)
	}
	if row := rows[0]; row.Status != storage.ReportAutoOutputQueued || row.Attempts != 0 || !row.UpdatedAt.After(before) {
		t.Fatalf("the failing run's row was not passed over and moved back: %+v (was %v)", row, before)
	}
}

// TestConfluenceTemplatePageTitleFitsLimit (round 2 #2): the longest run
// and template names still give a title within Confluence's 255 characters,
// with the template, its id and the run id kept whole.
func TestConfluenceTemplatePageTitleFitsLimit(t *testing.T) {
	testID := "0f8e2c1a-1111-2222-3333-444455556666"
	report := &RunArchiveReport{Manifest: &RunArchiveManifest{TestID: testID, TestName: strings.Repeat("é", 400), Status: "COMPLETE"}}
	title := confluenceTemplatePageTitle(report, testID, strings.Repeat("Ü", 100), "abcdef12-3456")
	if n := utf8.RuneCountInString(title); n > confluenceTitleMaxRunes {
		t.Fatalf("title is %d characters: %q", n, title)
	}
	if want := " — " + strings.Repeat("Ü", 60) + " [abcdef12] — APEX Load run " + testID; !strings.HasSuffix(title, want) || !strings.HasPrefix(title, "éé") {
		t.Fatalf("title = %q", title)
	}
	if !utf8.ValidString(title) {
		t.Fatal("title cut inside a character")
	}
}

// TestReportAutoOutputStaleLastClaimCompletesFromManifest (round 2 #3): a
// claim that went stale on its last attempt after its file reached the
// archive completes from the manifest instead of failing; one whose file
// never arrived fails with the reason.
func TestReportAutoOutputStaleLastClaimCompletesFromManifest(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html", "pdf"}})
	name := reportAutoOutputArtifactName(h.templateID, "html")
	// The html file was committed, then the controller stopped.
	if err := h.server.publishStagedReportAutoOutputs(context.Background(), h.test.ID, []stagedReportAutoOutput{{
		output: RunArchiveReportAutoOutput{Name: name, DefinitionID: h.templateID, Format: "html", GeneratedAt: time.Now().UTC()},
		data:   []byte("<html><body>stored</body></html>"),
		result: &stagedReportAutoOutputResult{},
	}}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	var stale []storage.ReportAutoOutput
	for _, format := range []string{"html", "pdf"} {
		for attempt := 1; attempt <= storage.ReportAutoOutputMaxAttempts; attempt++ {
			claim, claimed, err := h.store.ClaimReportAutoOutput(h.test.ID, h.templateID, format, 0)
			if err != nil || !claimed {
				t.Fatalf("%s claim %d: %v %v", format, attempt, claimed, err)
			}
			if attempt < storage.ReportAutoOutputMaxAttempts {
				if err := h.store.FinishReportAutoOutput(h.test.ID, h.templateID, format, attempt, storage.ReportAutoOutputFailed, "", "transient"); err != nil {
					t.Fatal(err)
				}
				continue
			}
			stale = append(stale, *claim)
		}
	}
	// The sweep lists such a row once its claim is stale; hand it over as
	// listed.
	progressed, err := h.server.processReportAutoOutputsForRun(context.Background(), h.store, h.test.ID, stale)
	if err != nil || !progressed {
		t.Fatalf("process: %v, %v", progressed, err)
	}
	rows := h.rows(t)
	if row := rows["html"]; row.Status != storage.ReportAutoOutputComplete || row.Artifact != name || row.Attempts != storage.ReportAutoOutputMaxAttempts {
		t.Fatalf("html row = %+v", row)
	}
	if row := rows["pdf"]; row.Status != storage.ReportAutoOutputFailed || !strings.Contains(row.Error, "controller generating it stopped") {
		t.Fatalf("pdf row = %+v", row)
	}
	if h.renderCalls("html")+h.renderCalls("pdf") != 0 {
		t.Fatal("a stale last claim was rendered again")
	}
}

// TestReportAutoOutputConfluenceKeepsFirstTitle (round 2 #4): the first
// attempt's page title is kept on the row and reused, so a template renamed
// between attempts does not publish a second page; the list hides it.
func TestReportAutoOutputConfluenceKeepsFirstTitle(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Confluence: true})
	// Publishing fails after the title is chosen (the fixture archive builds
	// no report, and there is no API token secret).
	if err := h.store.CreateConfluenceConnection(&storage.ConfluenceConnection{
		ID: "wiki-auto", ProjectID: storage.DefaultProjectID, Name: "Auto", Enabled: true, AutoPublish: true,
		SiteURL: "https://example.atlassian.net", Email: "bot@example.com", SpaceID: "1", ParentPageID: "2", TokenSecretName: "wiki-token",
	}); err != nil {
		t.Fatal(err)
	}
	// One pass per attempt (a drain would retry at once: the test retry
	// delay is zero).
	pass := func() {
		t.Helper()
		items, err := h.store.ListReportAutoOutputs(h.test.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.server.processReportAutoOutputsForRun(context.Background(), h.store, h.test.ID, items); err != nil {
			t.Fatalf("process: %v", err)
		}
	}
	pass()
	first := h.rows(t)[storage.ReportAutoOutputFormatConfluence]
	if first.Status != storage.ReportAutoOutputFailed || !strings.Contains(first.Artifact, "Run-end review") {
		t.Fatalf("first attempt = %+v", first)
	}
	def := sampleReportTemplate("Renamed review")
	def.ID = h.templateID
	def.Auto = &ReportDefinitionAuto{OnRunEnd: true, Confluence: true}
	normalized, err := normalizeReportTemplate(def, h.templateID)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(normalized)
	if ok, err := h.store.UpdateReportDefinitionIfRevision(&storage.StoredReportDefinition{ID: h.templateID, ProjectID: storage.DefaultProjectID, Name: normalized.Name, DefinitionJSON: string(payload)}, 1); err != nil || !ok {
		t.Fatalf("rename: %v %v", ok, err)
	}
	pass()
	second := h.rows(t)[storage.ReportAutoOutputFormatConfluence]
	if second.Attempts != 2 || second.Artifact != first.Artifact || strings.Contains(second.Artifact, "Renamed") {
		t.Fatalf("second attempt = %+v, first title %q", second, first.Artifact)
	}
	reply := timeslotRequest(t, h.server, http.MethodGet, "/api/v1/tests/"+h.test.ID+"/report/auto-outputs", nil)
	var listed ReportAutoOutputsResponse
	if err := json.Unmarshal(reply.Body.Bytes(), &listed); err != nil || len(listed.Outputs) != 1 || listed.Outputs[0].Artifact != "" {
		t.Fatalf("listed = %+v, %v", listed, err)
	}
}

// TestReportAutoOutputClaimRefreshedWhileWorking (round 2 #5): a claim is
// refreshed while its report renders, so a long batch never looks stale.
func TestReportAutoOutputClaimRefreshedWhileWorking(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html"}})
	previous := reportAutoOutputClaimRefreshInterval
	reportAutoOutputClaimRefreshInterval = 5 * time.Millisecond
	t.Cleanup(func() { reportAutoOutputClaimRefreshInterval = previous })
	refreshed := false
	renderReportAutoOutput = func(_ context.Context, _ *Server, testID string, _ ReportDefinition, format string) ([]byte, error) {
		rows, err := h.store.ListReportAutoOutputs(testID)
		if err != nil || len(rows) != 1 {
			return nil, fmt.Errorf("rows: %v %v", rows, err)
		}
		claimedAt := rows[0].UpdatedAt
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			rows, err = h.store.ListReportAutoOutputs(testID)
			if err == nil && len(rows) == 1 && rows[0].Status == storage.ReportAutoOutputGenerating && rows[0].UpdatedAt.After(claimedAt) {
				refreshed = true
				break
			}
		}
		return []byte("<html><body>" + format + "</body></html>"), nil
	}
	if err := h.server.retryReportAutoOutputs(context.Background()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if !refreshed {
		t.Fatal("the claim was not refreshed while the report rendered")
	}
	if row := h.rows(t)["html"]; row.Status != storage.ReportAutoOutputComplete || row.Attempts != 1 {
		t.Fatalf("row = %+v", row)
	}
}

// reportAutoOutputListFailingStore fails the run-end report list with a
// detail that must not reach the client.
type reportAutoOutputListFailingStore struct {
	SQLiteStore *storage.SQLiteStore
}

func (reportAutoOutputListFailingStore) ListReportAutoOutputs(string) ([]storage.ReportAutoOutput, error) {
	return nil, errors.New("pq: relation report_auto_outputs secret detail")
}

// TestReportAutoOutputListHidesStoreError (round 2 #6): a store failure is
// answered with a generic message.
func TestReportAutoOutputListHidesStoreError(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html"}})
	server := NewServer(ServerConfig{Store: sqliteOverlay(&reportAutoOutputListFailingStore{SQLiteStore: h.store})})
	reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/"+h.test.ID+"/report/auto-outputs", nil)
	if reply.Code != http.StatusInternalServerError || strings.Contains(reply.Body.String(), "secret detail") {
		t.Fatalf("reply = %d %s", reply.Code, reply.Body.String())
	}
}

// removeManifest makes the harness run's archive manifest unreadable while
// its catalog record stays.
func (h *reportAutoOutputHarness) removeManifest(t *testing.T) {
	t.Helper()
	catalogued, err := h.store.GetRunArchive(h.test.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(catalogued.ManifestPath); err != nil {
		t.Fatal(err)
	}
}

// staleLastClaim uses up a row's attempts and returns its last claim, as the
// sweep lists it once that claim is stale.
func (h *reportAutoOutputHarness) staleLastClaim(t *testing.T, format, artifact string) storage.ReportAutoOutput {
	t.Helper()
	var last storage.ReportAutoOutput
	for attempt := 1; attempt <= storage.ReportAutoOutputMaxAttempts; attempt++ {
		claim, claimed, err := h.store.ClaimReportAutoOutput(h.test.ID, h.templateID, format, 0)
		if err != nil || !claimed {
			t.Fatalf("%s claim %d: %v %v", format, attempt, claimed, err)
		}
		if attempt < storage.ReportAutoOutputMaxAttempts {
			if err := h.store.FinishReportAutoOutput(h.test.ID, h.templateID, format, attempt, storage.ReportAutoOutputFailed, artifact, "transient"); err != nil {
				t.Fatal(err)
			}
			continue
		}
		last = *claim
	}
	return last
}

func (h *reportAutoOutputHarness) listed(t *testing.T) ReportAutoOutputsResponse {
	t.Helper()
	reply := timeslotRequest(t, h.server, http.MethodGet, "/api/v1/tests/"+h.test.ID+"/report/auto-outputs", nil)
	var listed ReportAutoOutputsResponse
	if err := json.Unmarshal(reply.Body.Bytes(), &listed); err != nil {
		t.Fatalf("list: %v (%s)", err, reply.Body.String())
	}
	return listed
}

// TestReportAutoOutputUnreadableManifestWaitsThenEnds (round 3 #1): a run
// whose archive manifest stays unreadable claims nothing; a stale last claim
// is ended failed with the reason instead of staying generating; the other
// rows wait for a delay (a drain at once neither lists nor reads the run
// again), and once they were queued longer than the bound a deferral fails
// them with the reason, final, so later drains leave the run alone.
func TestReportAutoOutputUnreadableManifestWaitsThenEnds(t *testing.T) {
	previousAge := reportAutoOutputMaxDeferAge
	t.Cleanup(func() { reportAutoOutputMaxDeferAge = previousAge })

	t.Run("stale last claim and backoff", func(t *testing.T) {
		h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html", "pdf"}})
		reportAutoOutputRetryDelay = time.Minute
		stale := h.staleLastClaim(t, "pdf", "")
		h.removeManifest(t)
		queued := h.rows(t)["html"]
		progressed, err := h.server.processReportAutoOutputsForRun(context.Background(), h.store, h.test.ID, []storage.ReportAutoOutput{queued, stale})
		if err == nil || progressed {
			t.Fatalf("process = %v, %v; want the manifest error with nothing ended", progressed, err)
		}
		rows := h.rows(t)
		// Round 4 #1: a read error does not fail a last attempt whose file
		// may be stored; the row is left for a later sweep.
		if row := rows["pdf"]; row.Status != storage.ReportAutoOutputGenerating || row.Attempts != storage.ReportAutoOutputMaxAttempts || row.Error != "" {
			t.Fatalf("stale last claim was not left for a later sweep: %+v", row)
		}
		if row := rows["html"]; row.Status != storage.ReportAutoOutputQueued || row.Attempts != 0 {
			t.Fatalf("a row was claimed without the manifest: %+v", row)
		}
		before := time.Now().UTC()
		if err := h.server.retryReportAutoOutputs(context.Background()); err == nil || !strings.Contains(err.Error(), h.test.ID) {
			t.Fatalf("drain = %v, want the run's error", err)
		}
		waiting := h.rows(t)["html"]
		if waiting.Status != storage.ReportAutoOutputQueued || waiting.Attempts != 0 || !strings.Contains(waiting.Error, "manifest") || waiting.UpdatedAt.Before(before.Add(50*time.Second)) {
			t.Fatalf("the run was not put back with a delay: %+v", waiting)
		}
		// The next drain (the worker ticks every minute) does not touch the
		// waiting run.
		if err := h.server.retryReportAutoOutputs(context.Background()); err != nil {
			t.Fatalf("a drain read the waiting run again: %v", err)
		}
		if again := h.rows(t)["html"]; !again.UpdatedAt.Equal(waiting.UpdatedAt) || again.Status != storage.ReportAutoOutputQueued {
			t.Fatalf("the waiting run was processed again: %+v (was %+v)", again, waiting)
		}
		if h.renderCalls("html")+h.renderCalls("pdf") != 0 {
			t.Fatal("a report rendered without the manifest")
		}
		// Once the rows were queued longer than the bound, the sweep ends
		// the stale last claim with the reason.
		reportAutoOutputMaxDeferAge = time.Nanosecond
		stale = h.rows(t)["pdf"]
		if progressed, err := h.server.processReportAutoOutputsForRun(context.Background(), h.store, h.test.ID, []storage.ReportAutoOutput{stale}); err == nil || !progressed {
			t.Fatalf("process past the bound = %v, %v", progressed, err)
		}
		if row := h.rows(t)["pdf"]; row.Status != storage.ReportAutoOutputFailed || !strings.Contains(row.Error, "could not be checked") {
			t.Fatalf("stale last claim past the bound = %+v", row)
		}
		for _, view := range h.listed(t).Outputs {
			if view.Status == storage.ReportAutoOutputGenerating {
				t.Fatalf("a row is still generating: %+v", view)
			}
		}
	})

	t.Run("bound", func(t *testing.T) {
		h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html", "pdf"}})
		h.removeManifest(t)
		reportAutoOutputMaxDeferAge = time.Nanosecond
		if err := h.server.retryReportAutoOutputs(context.Background()); err == nil {
			t.Fatal("drain succeeded without the manifest")
		}
		// Round 4 #2: the run's first deferral never ends it, however old
		// its rows.
		for _, view := range h.listed(t).Outputs {
			if view.Status != storage.ReportAutoOutputQueued || !strings.HasPrefix(view.Error, "waiting to retry: ") {
				t.Fatalf("the first deferral ended a row: %+v", view)
			}
		}
		// Due again once its delay (as long as the rows have been queued)
		// is over.
		time.Sleep(time.Since(h.rows(t)["html"].CreatedAt) + 100*time.Millisecond)
		if err := h.server.retryReportAutoOutputs(context.Background()); err == nil {
			t.Fatal("drain succeeded without the manifest")
		}
		listed := h.listed(t)
		if len(listed.Outputs) != 2 {
			t.Fatalf("listed = %+v", listed)
		}
		for _, view := range listed.Outputs {
			if view.Status != storage.ReportAutoOutputFailed || !view.Final || !strings.Contains(view.Error, "gave up") || !strings.Contains(view.Error, "manifest") {
				t.Fatalf("row did not end at the bound: %+v", view)
			}
		}
		if err := h.server.retryReportAutoOutputs(context.Background()); err != nil {
			t.Fatalf("a drain read an ended run again: %v", err)
		}
		if h.renderCalls("html")+h.renderCalls("pdf") != 0 {
			t.Fatal("a report rendered without the manifest")
		}
	})
}

// TestReportAutoOutputFlushFailsFilesTheRefreshNeverWrote (round 3 #2):
// when the archive refresh fails and the archive cannot be read back, a
// file the refresh never wrote fails with the refresh's error at once; only
// a file written into the version being built is left for the stale-claim
// sweep.
func TestReportAutoOutputFlushFailsFilesTheRefreshNeverWrote(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html", "pdf"}})
	batch := []reportAutoOutputRendered{}
	for _, format := range []string{"html", "pdf"} {
		claim, claimed, err := h.store.ClaimReportAutoOutput(h.test.ID, h.templateID, format, 0)
		if err != nil || !claimed {
			t.Fatalf("claim %s: %v %v", format, claimed, err)
		}
		batch = append(batch, reportAutoOutputRendered{item: *claim, attempt: claim.Attempts, file: stagedReportAutoOutput{
			output: RunArchiveReportAutoOutput{Name: reportAutoOutputArtifactName(h.templateID, format), DefinitionID: h.templateID, Format: format, GeneratedAt: time.Now().UTC()},
			data:   []byte("<html><body>" + format + "</body></html>"),
			result: &stagedReportAutoOutputResult{},
		}})
	}
	// pdf stands for a file the refresh wrote into its version before it
	// failed.
	batch[1].file.result.set(nil)
	h.removeManifest(t)
	if err := h.server.flushReportAutoOutputs(context.Background(), h.store, nil, h.test.ID, batch, map[string]string{}); err == nil {
		t.Fatal("flush reported no read-back error")
	}
	rows := h.rows(t)
	if row := rows["html"]; row.Status != storage.ReportAutoOutputFailed || !strings.Contains(row.Error, "store in the run archive") {
		t.Fatalf("a file the refresh never wrote was left generating: %+v", row)
	}
	if row := rows["pdf"]; row.Status != storage.ReportAutoOutputGenerating {
		t.Fatalf("a written file was not left for the stale-claim sweep: %+v", row)
	}
}

// TestReportAutoOutputConfluenceStaleLastClaimLooksPageUp (round 3 #3,
// round 4 #1, #4): a Confluence claim that went stale on its last attempt
// completes when its kept title is found on every destination; found on
// some only, it fails saying where, with those links kept; when the lookup
// fails it is left for a later sweep until the bound, then fails saying the
// page may have been published; a drain cancelled mid-lookup ends nothing;
// with no page of that title it fails as stopped.
func TestReportAutoOutputConfluenceStaleLastClaimLooksPageUp(t *testing.T) {
	previous, previousAge := reportAutoConfluencePageLookup, reportAutoOutputMaxDeferAge
	t.Cleanup(func() { reportAutoConfluencePageLookup, reportAutoOutputMaxDeferAge = previous, previousAge })
	type outcome struct {
		before, row storage.ReportAutoOutput
		progressed  bool
		err         error
	}
	run := func(t *testing.T, ctx context.Context, connections int, lookup func(context.Context, *Server, *storage.ConfluenceConnection, string) (string, bool, error)) outcome {
		t.Helper()
		h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Confluence: true})
		if err := h.store.CreateConfluenceConnection(&storage.ConfluenceConnection{
			ID: "wiki-auto-0", ProjectID: storage.DefaultProjectID, Name: "Auto 0", Enabled: true, AutoPublish: true,
			SiteURL: "https://example.atlassian.net", Email: "bot@example.com", SpaceID: "1", ParentPageID: "2", TokenSecretName: "wiki-token",
		}); err != nil {
			t.Fatal(err)
		}
		if connections > 1 {
			// The store keeps one connection per project; the destination
			// code takes any number.
			h.server.store = sqliteOverlay(&extraConfluenceDestinationsStore{SQLiteStore: h.store, extra: connections - 1})
		}
		stale := h.staleLastClaim(t, storage.ReportAutoOutputFormatConfluence, "Kept title")
		before := h.rows(t)[storage.ReportAutoOutputFormatConfluence]
		reportAutoConfluencePageLookup = lookup
		progressed, err := h.server.processReportAutoOutputsForRun(ctx, h.store, h.test.ID, []storage.ReportAutoOutput{stale})
		return outcome{before: before, row: h.rows(t)[storage.ReportAutoOutputFormatConfluence], progressed: progressed, err: err}
	}
	const link0 = "https://example.atlassian.net/wiki/spaces/1/pages/77"
	t.Run("found", func(t *testing.T) {
		got := run(t, context.Background(), 1, func(_ context.Context, _ *Server, _ *storage.ConfluenceConnection, title string) (string, bool, error) {
			if title != "Kept title" {
				return "", false, nil
			}
			return link0, true, nil
		})
		if got.err != nil || !got.progressed || got.row.Status != storage.ReportAutoOutputComplete || got.row.Artifact != link0 {
			t.Fatalf("a published page was failed: %+v (%v, %v)", got.row, got.progressed, got.err)
		}
	})
	t.Run("found on some destinations", func(t *testing.T) {
		got := run(t, context.Background(), 2, func(_ context.Context, _ *Server, c *storage.ConfluenceConnection, _ string) (string, bool, error) {
			if c.ID == "wiki-auto-0" {
				return link0, true, nil
			}
			return "", false, nil
		})
		row := got.row
		if got.err != nil || !got.progressed || row.Status != storage.ReportAutoOutputFailed || !strings.Contains(row.Error, "published on 1 of 2 destinations") || !strings.Contains(row.Error, link0) || !strings.Contains(row.Artifact, link0) {
			t.Fatalf("partial publication = %+v (%v, %v)", row, got.progressed, got.err)
		}
	})
	t.Run("lookup failed", func(t *testing.T) {
		got := run(t, context.Background(), 1, func(context.Context, *Server, *storage.ConfluenceConnection, string) (string, bool, error) {
			return "", false, errors.New("Confluence returned HTTP 503")
		})
		if got.err != nil || got.progressed || got.row.Status != storage.ReportAutoOutputGenerating || got.row.Attempts != storage.ReportAutoOutputMaxAttempts || got.row.Error != "" {
			t.Fatalf("a failed lookup ended the row: %+v (%v, %v)", got.row, got.progressed, got.err)
		}
		if got.row.UpdatedAt.Before(got.before.UpdatedAt) {
			t.Fatalf("the left row's stale clock went back: %+v (was %+v)", got.row, got.before)
		}
	})
	t.Run("lookup failed past the bound", func(t *testing.T) {
		reportAutoOutputMaxDeferAge = time.Nanosecond
		defer func() { reportAutoOutputMaxDeferAge = previousAge }()
		got := run(t, context.Background(), 1, func(context.Context, *Server, *storage.ConfluenceConnection, string) (string, bool, error) {
			return "", false, errors.New("Confluence returned HTTP 503")
		})
		if got.err != nil || !got.progressed || got.row.Status != storage.ReportAutoOutputFailed || !strings.Contains(got.row.Error, "may have been published") || !strings.Contains(got.row.Error, "Kept title") {
			t.Fatalf("row = %+v (%v, %v)", got.row, got.progressed, got.err)
		}
	})
	t.Run("drain cancelled during the lookup", func(t *testing.T) {
		reportAutoOutputMaxDeferAge = time.Nanosecond // even past the bound
		defer func() { reportAutoOutputMaxDeferAge = previousAge }()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		got := run(t, ctx, 1, func(lookupCtx context.Context, _ *Server, _ *storage.ConfluenceConnection, _ string) (string, bool, error) {
			cancel()
			<-lookupCtx.Done()
			return "", false, lookupCtx.Err()
		})
		if !errors.Is(got.err, context.Canceled) || got.progressed {
			t.Fatalf("process = %v, %v; want the cancellation", got.progressed, got.err)
		}
		if got.row.Status != storage.ReportAutoOutputGenerating || got.row.Error != "" || !got.row.UpdatedAt.Equal(got.before.UpdatedAt) {
			t.Fatalf("a cancelled drain touched the row: %+v (was %+v)", got.row, got.before)
		}
	})
	t.Run("not found", func(t *testing.T) {
		got := run(t, context.Background(), 1, func(context.Context, *Server, *storage.ConfluenceConnection, string) (string, bool, error) {
			return "", false, nil
		})
		if got.err != nil || !got.progressed || got.row.Status != storage.ReportAutoOutputFailed || !strings.Contains(got.row.Error, "controller generating it stopped") {
			t.Fatalf("row = %+v (%v, %v)", got.row, got.progressed, got.err)
		}
	})
}

// extraConfluenceDestinationsStore lists extra copies of a project's
// Confluence connection, as further destinations.
type extraConfluenceDestinationsStore struct {
	SQLiteStore *storage.SQLiteStore
	extra       int
}

func (s *extraConfluenceDestinationsStore) ListConfluenceConnections(projectID string) ([]*storage.ConfluenceConnection, error) {
	connections, err := s.SQLiteStore.ListConfluenceConnections(projectID)
	if err != nil || len(connections) == 0 {
		return connections, err
	}
	for i := 1; i <= s.extra; i++ {
		c := *connections[0]
		c.ID, c.Name = fmt.Sprintf("wiki-auto-%d", i), fmt.Sprintf("Auto %d", i)
		connections = append(connections, &c)
	}
	return connections, nil
}

// TestReportAutoOutputUnreadableManifestLeavesStaleLastWhenNotLeading
// (round 4 #1): with the manifest unreadable, a cancelled drain or a
// controller that lost the lease ends nothing, even past the bound.
func TestReportAutoOutputUnreadableManifestLeavesStaleLastWhenNotLeading(t *testing.T) {
	previousAge := reportAutoOutputMaxDeferAge
	t.Cleanup(func() { reportAutoOutputMaxDeferAge = previousAge })
	reportAutoOutputMaxDeferAge = time.Nanosecond
	check := func(t *testing.T, h *reportAutoOutputHarness, ctx context.Context, stale storage.ReportAutoOutput) {
		t.Helper()
		h.removeManifest(t)
		progressed, err := h.server.processReportAutoOutputsForRun(ctx, h.store, h.test.ID, []storage.ReportAutoOutput{stale})
		if err == nil || progressed {
			t.Fatalf("process = %v, %v", progressed, err)
		}
		if row := h.rows(t)["pdf"]; row.Status != storage.ReportAutoOutputGenerating || row.Error != "" || !row.UpdatedAt.Equal(stale.UpdatedAt) {
			t.Fatalf("the stale last claim was touched: %+v (was %+v)", row, stale)
		}
	}
	t.Run("cancelled", func(t *testing.T) {
		h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"pdf"}})
		stale := h.staleLastClaim(t, "pdf", "")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		check(t, h, ctx, stale)
	})
	t.Run("not leading", func(t *testing.T) {
		h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"pdf"}})
		stale := h.staleLastClaim(t, "pdf", "")
		h.server.runner.leadership = newExecutionLeadership(h.store, "follower")
		check(t, h, context.Background(), stale)
	})
}

// TestReportAutoOutputLeaderHandoffRequeuesRenderedRows (round 4 #7): a
// drain cancelled (leadership handed off) before anything was stored gives
// its claims back without counting the attempt: rendered rows waiting in a
// batch, and the row being rendered.
func TestReportAutoOutputLeaderHandoffRequeuesRenderedRows(t *testing.T) {
	t.Run("flush", func(t *testing.T) {
		h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html", "pdf"}})
		batch := []reportAutoOutputRendered{}
		for _, format := range []string{"html", "pdf"} {
			claim, claimed, err := h.store.ClaimReportAutoOutput(h.test.ID, h.templateID, format, 0)
			if err != nil || !claimed {
				t.Fatalf("claim %s: %v %v", format, claimed, err)
			}
			batch = append(batch, reportAutoOutputRendered{item: *claim, attempt: claim.Attempts, file: stagedReportAutoOutput{
				output: RunArchiveReportAutoOutput{Name: reportAutoOutputArtifactName(h.templateID, format), DefinitionID: h.templateID, Format: format, GeneratedAt: time.Now().UTC()},
				data:   []byte("<html><body>" + format + "</body></html>"),
				result: &stagedReportAutoOutputResult{},
			}})
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := h.server.flushReportAutoOutputs(ctx, h.store, nil, h.test.ID, batch, map[string]string{}); err != nil {
			t.Fatalf("flush: %v", err)
		}
		for format, row := range h.rows(t) {
			if row.Status != storage.ReportAutoOutputQueued || row.Attempts != 0 || row.Error != "" {
				t.Fatalf("%s was not given back without an attempt: %+v", format, row)
			}
		}
	})
	t.Run("render", func(t *testing.T) {
		h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Formats: []string{"html", "pdf"}})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		renderReportAutoOutput = func(attemptCtx context.Context, _ *Server, _ string, _ ReportDefinition, format string) ([]byte, error) {
			h.mu.Lock()
			h.calls[format]++
			h.mu.Unlock()
			cancel()
			<-attemptCtx.Done()
			return nil, attemptCtx.Err()
		}
		items, err := h.store.ListPendingReportAutoOutputs(10, 0)
		if err != nil || len(items) != 2 {
			t.Fatalf("pending = %+v, %v", items, err)
		}
		if _, err := h.server.processReportAutoOutputsForRun(ctx, h.store, h.test.ID, items); !errors.Is(err, context.Canceled) {
			t.Fatalf("process = %v, want the cancellation", err)
		}
		if calls := h.renderCalls("html") + h.renderCalls("pdf"); calls != 1 {
			t.Fatalf("renders = %d, want 1", calls)
		}
		for format, row := range h.rows(t) {
			if row.Status != storage.ReportAutoOutputQueued || row.Attempts != 0 || row.Error != "" {
				t.Fatalf("%s was not given back without an attempt: %+v", format, row)
			}
		}
	})
}

// TestReportAutoOutputConfluenceStopsWhenTitleNotKept (round 3 #4): a page
// title that cannot be kept on the row (a lost claim) stops the attempt
// before anything publishes.
func TestReportAutoOutputConfluenceStopsWhenTitleNotKept(t *testing.T) {
	h := newReportAutoOutputHarness(t, ReportDefinitionAuto{OnRunEnd: true, Confluence: true})
	if err := h.store.CreateConfluenceConnection(&storage.ConfluenceConnection{
		ID: "wiki-auto", ProjectID: storage.DefaultProjectID, Name: "Auto", Enabled: true, AutoPublish: true,
		SiteURL: "https://example.atlassian.net", Email: "bot@example.com", SpaceID: "1", ParentPageID: "2", TokenSecretName: "wiki-token",
	}); err != nil {
		t.Fatal(err)
	}
	def := sampleReportTemplate("Run-end review")
	def.ID = h.templateID
	kept := ""
	_, title, err := h.server.publishReportAutoConfluence(context.Background(), h.test.ID, storage.DefaultProjectID, def, "", func(title string) error {
		kept = title
		return fmt.Errorf("keep the Confluence page title: %w", storage.ErrReportAutoOutputClaimLost)
	})
	if !errors.Is(err, storage.ErrReportAutoOutputClaimLost) || kept == "" || title != kept {
		t.Fatalf("publish = %q, %v (kept %q); want the claim-lost error before publishing", title, err, kept)
	}
}
