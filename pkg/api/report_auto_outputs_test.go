package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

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
	if published := h.server.publishedReportAutoOutputs(context.Background(), h.test.ID); len(published) != 2 {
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
	if title := confluenceTemplatePageTitle(report, "run-1", "Weekly"); title != "Checkout — Weekly — APEX Load run run-1" {
		t.Fatalf("title = %q", title)
	}
}
