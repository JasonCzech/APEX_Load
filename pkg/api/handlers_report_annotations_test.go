package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func newReportAnnotationsTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore returned error: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	server := NewServer(ServerConfig{Store: store})
	testID := "report-annotations-test"
	// Commentary rows reference the stored run.
	if err := store.SaveTest(&storage.TestRecord{ID: testID, ProjectID: storage.DefaultProjectID, Name: "Annotations Run", Status: "COMPLETE", StartTime: time.Now().UTC()}); err != nil {
		t.Fatalf("SaveTest returned error: %v", err)
	}
	server.runner.mu.Lock()
	server.runner.tests[testID] = &ManagedTest{ID: testID, Name: "Annotations Run", Status: "COMPLETE"}
	server.runner.mu.Unlock()
	return server, testID
}

func TestReportAnnotationsEndpointsRoundTrip(t *testing.T) {
	server, testID := newReportAnnotationsTestServer(t)

	// GET returns generated defaults plus the section descriptors.
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+testID+"/report/annotations?profile=executive", nil)
	getResp := httptest.NewRecorder()
	server.mux.ServeHTTP(getResp, getReq)
	if getResp.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200 (body=%s)", getResp.Code, getResp.Body.String())
	}
	var initial reportAnnotationsResponse
	if err := json.Unmarshal(getResp.Body.Bytes(), &initial); err != nil {
		t.Fatalf("decode GET: %v", err)
	}
	if len(initial.Sections) != len(reportCommentarySectionOrder("executive")) {
		t.Fatalf("sections = %d, want %d", len(initial.Sections), len(reportCommentarySectionOrder("executive")))
	}
	if initial.Annotations == nil || initial.Annotations.Title == "" {
		t.Fatalf("expected default annotations with a title, got %#v", initial.Annotations)
	}
	if _, ok := initial.Annotations.SectionComments["decision"]; !ok {
		t.Fatalf("expected executive decision commentary default, got %#v", initial.Annotations.SectionComments)
	}

	auditReq := httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+testID+"/report/annotations?profile=audit", nil)
	auditResp := httptest.NewRecorder()
	server.mux.ServeHTTP(auditResp, auditReq)
	if auditResp.Code != http.StatusOK {
		t.Fatalf("audit GET status = %d, want 200 (body=%s)", auditResp.Code, auditResp.Body.String())
	}
	var auditInitial reportAnnotationsResponse
	if err := json.Unmarshal(auditResp.Body.Bytes(), &auditInitial); err != nil {
		t.Fatalf("decode audit GET: %v", err)
	}
	if len(auditInitial.Sections) != len(reportCommentarySectionOrder("audit")) {
		t.Fatalf("audit sections = %d, want %d", len(auditInitial.Sections), len(reportCommentarySectionOrder("audit")))
	}
	if _, ok := auditInitial.Annotations.SectionComments["audit_scope"]; !ok {
		t.Fatalf("expected audit commentary defaults, got %#v", auditInitial.Annotations.SectionComments)
	}

	// PUT analyst edits, including a verdict override and a curated finding.
	body, _ := json.Marshal(reportAnnotationsRequest{
		Title:              "Edited Title",
		PreparedBy:         "Jane Analyst",
		ExecutiveNarrative: "Edited narrative.",
		SectionComments:    map[string]string{"decision": "edited decision note"},
		VerdictOverride:    "Conditional Pass",
		VerdictExplanation: "Transient breach recovered without intervention.",
		Findings:           []ReportFinding{{Title: "Curated finding", Severity: "minor", Observed: "analyst observation"}},
	})
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/tests/"+testID+"/report/annotations?profile=executive", bytes.NewReader(body))
	putResp := httptest.NewRecorder()
	server.mux.ServeHTTP(putResp, putReq)
	if putResp.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, want 200 (body=%s)", putResp.Code, putResp.Body.String())
	}

	// GET reflects the saved edits.
	getReq2 := httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+testID+"/report/annotations?profile=executive", nil)
	getResp2 := httptest.NewRecorder()
	server.mux.ServeHTTP(getResp2, getReq2)
	var saved reportAnnotationsResponse
	if err := json.Unmarshal(getResp2.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode GET2: %v", err)
	}
	if saved.Annotations.Title != "Edited Title" {
		t.Fatalf("title = %q, want Edited Title", saved.Annotations.Title)
	}
	if saved.Annotations.ExecutiveNarrative != "Edited narrative." {
		t.Fatalf("narrative = %q, want edited", saved.Annotations.ExecutiveNarrative)
	}
	if saved.Annotations.SectionComments["decision"] != "edited decision note" {
		t.Fatalf("decision comment = %q, want edited", saved.Annotations.SectionComments["decision"])
	}
	if saved.Annotations.UpdatedBy == "" {
		t.Fatal("expected UpdatedBy to be recorded")
	}
	if saved.Annotations.VerdictOverride != "Conditional Pass" {
		t.Fatalf("verdict override = %q, want Conditional Pass", saved.Annotations.VerdictOverride)
	}
	if saved.Annotations.VerdictExplanation != "Transient breach recovered without intervention." {
		t.Fatalf("verdict explanation = %q, want analyst text", saved.Annotations.VerdictExplanation)
	}
	if len(saved.Annotations.Findings) != 1 {
		t.Fatalf("findings = %d, want 1 curated finding", len(saved.Annotations.Findings))
	}
	if got := saved.Annotations.Findings[0]; got.Title != "Curated finding" || got.ID != "F-01" {
		t.Fatalf("curated finding = %#v, want title 'Curated finding' with backfilled ID F-01", got)
	}
}

func TestReportAnnotationsRejectsStaleFullDocumentOverwrite(t *testing.T) {
	server, testID := newReportAnnotationsTestServer(t)
	path := "/api/v1/tests/" + testID + "/report/annotations?profile=executive"

	firstBody, _ := json.Marshal(reportAnnotationsRequest{
		Title:              "Initial",
		ExecutiveNarrative: "first narrative",
		SectionComments:    map[string]string{},
	})
	firstResp := httptest.NewRecorder()
	server.mux.ServeHTTP(firstResp, httptest.NewRequest(http.MethodPut, path, bytes.NewReader(firstBody)))
	if firstResp.Code != http.StatusOK {
		t.Fatalf("first PUT status = %d, body=%s", firstResp.Code, firstResp.Body.String())
	}
	var first reportAnnotationsResponse
	if err := json.Unmarshal(firstResp.Body.Bytes(), &first); err != nil {
		t.Fatalf("decode first PUT: %v", err)
	}

	secondBody, _ := json.Marshal(reportAnnotationsRequest{
		ExpectedUpdatedAt:  first.Annotations.UpdatedAt,
		Title:              "Composer update",
		ExecutiveNarrative: "newer composer narrative",
		SectionComments:    map[string]string{},
	})
	secondResp := httptest.NewRecorder()
	server.mux.ServeHTTP(secondResp, httptest.NewRequest(http.MethodPut, path, bytes.NewReader(secondBody)))
	if secondResp.Code != http.StatusOK {
		t.Fatalf("second PUT status = %d, body=%s", secondResp.Code, secondResp.Body.String())
	}

	staleVerdictBody, _ := json.Marshal(reportAnnotationsRequest{
		ExpectedUpdatedAt:  first.Annotations.UpdatedAt,
		Title:              "Initial",
		ExecutiveNarrative: "first narrative",
		SectionComments:    map[string]string{},
		VerdictOverride:    "Fail",
		VerdictExplanation: "stale verdict writer",
	})
	staleResp := httptest.NewRecorder()
	server.mux.ServeHTTP(staleResp, httptest.NewRequest(http.MethodPut, path, bytes.NewReader(staleVerdictBody)))
	if staleResp.Code != http.StatusConflict {
		t.Fatalf("stale PUT status = %d, want 409 (body=%s)", staleResp.Code, staleResp.Body.String())
	}

	getResp := httptest.NewRecorder()
	server.mux.ServeHTTP(getResp, httptest.NewRequest(http.MethodGet, path, nil))
	var current reportAnnotationsResponse
	if err := json.Unmarshal(getResp.Body.Bytes(), &current); err != nil {
		t.Fatalf("decode final GET: %v", err)
	}
	if current.Annotations.ExecutiveNarrative != "newer composer narrative" {
		t.Fatalf("narrative = %q, want newer composer narrative", current.Annotations.ExecutiveNarrative)
	}
	if current.Annotations.VerdictOverride != "" {
		t.Fatalf("stale verdict overwrote current annotations: %#v", current.Annotations)
	}
}

func TestReportAnnotationsPutUnknownTest(t *testing.T) {
	server, _ := newReportAnnotationsTestServer(t)
	body, _ := json.Marshal(reportAnnotationsRequest{Title: "x"})
	req := httptest.NewRequest(http.MethodPut, "/api/v1/tests/does-not-exist/report/annotations", bytes.NewReader(body))
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.Code)
	}
}

func TestReportAnnotationsRejectsUnknownSectionsAndOversizedFindings(t *testing.T) {
	server, testID := newReportAnnotationsTestServer(t)
	path := "/api/v1/tests/" + testID + "/report/annotations?profile=executive"
	tests := []struct {
		name string
		req  reportAnnotationsRequest
	}{
		{name: "unknown section", req: reportAnnotationsRequest{SectionComments: map[string]string{"overview": "wrong profile"}}},
		{name: "too many findings", req: reportAnnotationsRequest{SectionComments: map[string]string{}, Findings: make([]ReportFinding, reportAnnotationsMaxFindings+1)}},
		{name: "oversized narrative", req: reportAnnotationsRequest{SectionComments: map[string]string{}, ExecutiveNarrative: strings.Repeat("x", reportAnnotationsMaxNarrative+1)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := json.Marshal(tt.req)
			if err != nil {
				t.Fatal(err)
			}
			resp := httptest.NewRecorder()
			server.mux.ServeHTTP(resp, httptest.NewRequest(http.MethodPut, path, bytes.NewReader(body)))
			if resp.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%s)", resp.Code, resp.Body.String())
			}
		})
	}
}

func TestReportAnnotationsRejectsNormalizedDocumentOverStoredSizeLimit(t *testing.T) {
	server, testID := newReportAnnotationsTestServer(t)
	findings := make([]ReportFinding, 50)
	for i := range findings {
		findings[i] = ReportFinding{
			Title:     "Finding",
			Observed:  strings.Repeat("o", 1400),
			Evidence:  strings.Repeat("e", 1400),
			RootCause: strings.Repeat("r", 1400),
			Impact:    strings.Repeat("i", 1400),
		}
	}
	body, err := json.Marshal(reportAnnotationsRequest{
		Title:           "Large but individually valid",
		SectionComments: map[string]string{},
		Findings:        findings,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(body) <= reportAnnotationsMaxStoredBytes || len(body) >= reportAnnotationsMaxRequestBytes {
		t.Fatalf("test payload size = %d, want between stored limit %d and request limit %d", len(body), reportAnnotationsMaxStoredBytes, reportAnnotationsMaxRequestBytes)
	}

	path := "/api/v1/tests/" + testID + "/report/annotations?profile=executive"
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, httptest.NewRequest(http.MethodPut, path, bytes.NewReader(body)))
	if resp.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 (body=%s)", resp.Code, resp.Body.String())
	}
}

func TestReportAnnotationsRejectsRequestBodyOverEnvelope(t *testing.T) {
	server, testID := newReportAnnotationsTestServer(t)
	body := []byte(`{"executive_narrative":"` + strings.Repeat("x", reportAnnotationsMaxRequestBytes) + `"}`)
	if len(body) <= reportAnnotationsMaxRequestBytes {
		t.Fatalf("test body size = %d, want over %d", len(body), reportAnnotationsMaxRequestBytes)
	}

	path := "/api/v1/tests/" + testID + "/report/annotations?profile=executive"
	req := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(body))
	// Exercise MaxBytesReader rather than relying on a Content-Length shortcut.
	req.ContentLength = -1
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 (body=%s)", resp.Code, resp.Body.String())
	}
}

func TestReportAnnotationsAuthRequirement(t *testing.T) {
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/tests/t1/report/annotations", nil)
	getReq.SetPathValue("id", "t1")
	getRule, ok := accessRequirementForRequest(getReq)
	if !ok {
		t.Fatal("expected an access requirement for GET annotations")
	}
	if !containsRole(getRule.GlobalRoles, RoleViewer) {
		t.Fatalf("GET should allow viewer, got %v", getRule.GlobalRoles)
	}

	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/tests/t1/report/annotations", nil)
	putReq.SetPathValue("id", "t1")
	putRule, ok := accessRequirementForRequest(putReq)
	if !ok {
		t.Fatal("expected an access requirement for PUT annotations")
	}
	if containsRole(putRule.GlobalRoles, RoleViewer) {
		t.Fatalf("PUT must not allow viewer, got %v", putRule.GlobalRoles)
	}
	if !containsRole(putRule.GlobalRoles, RoleEditor) {
		t.Fatalf("PUT should allow editor, got %v", putRule.GlobalRoles)
	}
}

func containsRole(roles []string, want string) bool {
	for _, role := range roles {
		if role == want {
			return true
		}
	}
	return false
}

// A run deleted from storage after the handler found it is not found: the
// commentary row references the stored run (WP4.3).
func TestReportAnnotationsSaveForDeletedRunIsNotFound(t *testing.T) {
	server, testID := newReportAnnotationsTestServer(t)
	if err := server.store.DeleteTest(testID); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(reportAnnotationsRequest{Title: "Edited", SectionComments: map[string]string{}})
	req := httptest.NewRequest(http.MethodPut, "/api/v1/tests/"+testID+"/report/annotations?profile=executive", bytes.NewReader(body))
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusNotFound {
		t.Fatalf("PUT status = %d, want 404 (body=%s)", resp.Code, resp.Body.String())
	}
}

// narrativeRouteServer archives a run where every third request is a named
// transaction, so the two populations state different figures.
func narrativeRouteServer(t *testing.T) (*Server, *RunArchiveReport) {
	t.Helper()
	server, store := baselineTestServer(t)
	record := exemplarArchiveFixture(t, server, store, "narrative-run", func(i int, tx *TransactionEvent) {
		if i%3 == 0 {
			tx.Population, tx.BusinessTransaction, tx.DependencyType, tx.ActionName = "transaction", true, "", "Checkout"
		}
	})
	admitArchiveForTest(t, record)
	server.runner.mu.Lock()
	server.runner.tests["narrative-run"] = &ManagedTest{ID: "narrative-run", ProjectID: storage.DefaultProjectID, Name: "narrative-run", Status: "COMPLETE"}
	server.runner.mu.Unlock()
	report, err := server.archiveReadCaches().cachedRunArchiveReport(record)
	if err != nil {
		t.Fatal(err)
	}
	if report.MetricPopulations["action"].Transactions == 0 || report.MetricPopulations["transaction"].Transactions == 0 {
		t.Fatalf("fixture populations %+v", report.MetricPopulations)
	}
	return server, report
}

func getNarrative(t *testing.T, server *Server, query string) (int, *ReportAnnotations, string) {
	t.Helper()
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/api/v1/tests/narrative-run/report/annotations?"+query, nil))
	var out reportAnnotationsResponse
	if resp.Code == http.StatusOK {
		if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}
	return resp.Code, out.Annotations, resp.Body.String()
}

func TestDefaultNarrativeUsesRequestedPopulation(t *testing.T) {
	server, report := narrativeRouteServer(t)
	selected := *report
	selected.SelectedPopulation = "action"
	transactions := reportHeadline(&selected)
	if transactions.Population != "action" || transactions.Label == reportHeadline(report).Label {
		t.Fatalf("headline for requests = %+v", transactions)
	}
	for _, profile := range []string{"engineer", "executive"} {
		code, ann, body := getNarrative(t, server, "profile="+profile+"&population=action")
		if code != http.StatusOK {
			t.Fatalf("%s: %d %s", profile, code, body)
		}
		want := defaultReportAnnotations(&selected, "narrative-run", profile).ExecutiveNarrative
		if ann.ExecutiveNarrative != want || ann.NarrativePopulation != "action" {
			t.Fatalf("%s narrative (%s) = %q, want %q", profile, ann.NarrativePopulation, ann.ExecutiveNarrative, want)
		}
		if !strings.Contains(ann.ExecutiveNarrative, transactions.Label) || !strings.Contains(ann.ExecutiveNarrative, fmt.Sprintf("%.1f attempts/s", transactions.PeakTPS)) {
			t.Fatalf("%s narrative does not state the request figures: %q", profile, ann.ExecutiveNarrative)
		}
	}
}

func TestDefaultNarrativeWithoutPopulationIsUnchanged(t *testing.T) {
	server, report := narrativeRouteServer(t)
	code, ann, body := getNarrative(t, server, "profile=engineer")
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	if want := defaultReportAnnotations(report, "narrative-run", "engineer").ExecutiveNarrative; ann.ExecutiveNarrative != want || ann.NarrativePopulation != "script" {
		t.Fatalf("default narrative (%s) = %q, want %q", ann.NarrativePopulation, ann.ExecutiveNarrative, want)
	}
	if !strings.Contains(ann.ExecutiveNarrative, "Transactions · whole run") {
		t.Fatalf("default narrative should state the page's default population, script transactions: %q", ann.ExecutiveNarrative)
	}
}

func TestReportAnnotationsRejectInvalidPopulation(t *testing.T) {
	server, _ := narrativeRouteServer(t)
	code, _, body := getNarrative(t, server, "profile=engineer&population=requests")
	report := httptest.NewRecorder()
	server.mux.ServeHTTP(report, httptest.NewRequest(http.MethodGet, "/api/v1/tests/narrative-run/archive/report?population=requests", nil))
	if code != http.StatusBadRequest || report.Code != http.StatusBadRequest || body != report.Body.String() {
		t.Fatalf("annotations %d %s; report route %d %s", code, body, report.Code, report.Body.String())
	}
	put := httptest.NewRecorder()
	payload, _ := json.Marshal(reportAnnotationsRequest{ExecutiveNarrative: "Edited.", NarrativePopulation: "requests"})
	server.mux.ServeHTTP(put, httptest.NewRequest(http.MethodPut, "/api/v1/tests/narrative-run/report/annotations?profile=engineer", bytes.NewReader(payload)))
	if put.Code != http.StatusBadRequest || !strings.Contains(put.Body.String(), "narrative_population") {
		t.Fatalf("PUT invalid narrative_population: %d %s", put.Code, put.Body.String())
	}
}

func TestSavedNarrativeKeepsItsPopulation(t *testing.T) {
	server, _ := narrativeRouteServer(t)
	save := func(req reportAnnotationsRequest) *ReportAnnotations {
		t.Helper()
		payload, _ := json.Marshal(req)
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, httptest.NewRequest(http.MethodPut, "/api/v1/tests/narrative-run/report/annotations?profile=engineer", bytes.NewReader(payload)))
		var out reportAnnotationsResponse
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &out) != nil {
			t.Fatalf("PUT: %d %s", resp.Code, resp.Body.String())
		}
		return out.Annotations
	}
	saved := save(reportAnnotationsRequest{ExecutiveNarrative: "Checkout held 3 attempts/s.", NarrativePopulation: "transaction"})
	if saved.NarrativePopulation != "transaction" {
		t.Fatalf("saved narrative population = %q", saved.NarrativePopulation)
	}
	// Read under another population, the saved narrative is shown as saved,
	// with the population it was written for, not regenerated.
	for _, query := range []string{"profile=engineer&population=action", "profile=engineer"} {
		_, ann, _ := getNarrative(t, server, query)
		if ann.ExecutiveNarrative != "Checkout held 3 attempts/s." || ann.NarrativePopulation != "transaction" {
			t.Fatalf("%s: narrative (%s) %q", query, ann.NarrativePopulation, ann.ExecutiveNarrative)
		}
	}
	// Saving the same narrative text again keeps its population: an older
	// client edits only the title and sends no population, and a newer
	// client sends the population its page shows now.
	retitled := save(reportAnnotationsRequest{ExpectedUpdatedAt: saved.UpdatedAt, Title: "Retitled", ExecutiveNarrative: "Checkout held 3 attempts/s."})
	if retitled.NarrativePopulation != "transaction" {
		t.Fatalf("older client relabelled the narrative as %q", retitled.NarrativePopulation)
	}
	resaved := save(reportAnnotationsRequest{ExpectedUpdatedAt: retitled.UpdatedAt, Title: "Retitled", ExecutiveNarrative: "Checkout held 3 attempts/s.", NarrativePopulation: "action"})
	if resaved.NarrativePopulation != "transaction" {
		t.Fatalf("unedited narrative relabelled as %q", resaved.NarrativePopulation)
	}
	if _, ann, _ := getNarrative(t, server, "profile=engineer&population=action"); ann.NarrativePopulation != "transaction" {
		t.Fatalf("stored population after resave = %q", ann.NarrativePopulation)
	}
	// An older client sends no population: its narrative was edited from the
	// run's default population.
	legacy := save(reportAnnotationsRequest{ExpectedUpdatedAt: resaved.UpdatedAt, ExecutiveNarrative: "Edited by an older client."})
	if legacy.NarrativePopulation != "script" {
		t.Fatalf("legacy save population = %q, want the default, script transactions", legacy.NarrativePopulation)
	}
	// Clearing the narrative falls back to one generated for the requested
	// population.
	save(reportAnnotationsRequest{ExpectedUpdatedAt: legacy.UpdatedAt, NarrativePopulation: "transaction"})
	if _, ann, _ := getNarrative(t, server, "profile=engineer&population=transaction"); ann.NarrativePopulation != "transaction" || !strings.Contains(ann.ExecutiveNarrative, "All recorded rows · whole run") {
		t.Fatalf("cleared narrative (%s) %q", ann.NarrativePopulation, ann.ExecutiveNarrative)
	}
}

func saveNarrative(t *testing.T, server *Server, profile string, req reportAnnotationsRequest) *ReportAnnotations {
	t.Helper()
	payload, _ := json.Marshal(req)
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, httptest.NewRequest(http.MethodPut, "/api/v1/tests/narrative-run/report/annotations?profile="+profile, bytes.NewReader(payload)))
	var out reportAnnotationsResponse
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &out) != nil {
		t.Fatalf("PUT: %d %s", resp.Code, resp.Body.String())
	}
	return out.Annotations
}

// Narratives saved before populations were recorded were edited from the
// run's default population; the audit narrative states no population.
func TestLegacySavedNarrativeShowsDefaultPopulation(t *testing.T) {
	server, _ := narrativeRouteServer(t)
	if err := saveReportAnnotations(server.store, &ReportAnnotations{TestID: "narrative-run", Profile: "engineer", ExecutiveNarrative: "Written before populations."}); err != nil {
		t.Fatal(err)
	}
	if _, ann, _ := getNarrative(t, server, "profile=engineer&population=transaction"); ann.ExecutiveNarrative != "Written before populations." || ann.NarrativePopulation != "action" {
		t.Fatalf("legacy narrative (%s) %q", ann.NarrativePopulation, ann.ExecutiveNarrative)
	}
	auditSavedAt := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if err := saveReportAnnotations(server.store, &ReportAnnotations{TestID: "narrative-run", Profile: "audit", ExecutiveNarrative: "Audit text.", NarrativePopulation: "transaction", UpdatedAt: auditSavedAt}); err != nil {
		t.Fatal(err)
	}
	if _, ann, _ := getNarrative(t, server, "profile=audit&population=transaction"); ann.ExecutiveNarrative != "Audit text." || ann.NarrativePopulation != "" {
		t.Fatalf("audit narrative (%s) %q", ann.NarrativePopulation, ann.ExecutiveNarrative)
	}
	saved := saveNarrative(t, server, "audit", reportAnnotationsRequest{ExpectedUpdatedAt: auditSavedAt, ExecutiveNarrative: "Audit note.", NarrativePopulation: "transaction"})
	if stored, err := loadReportAnnotations(server.store, "narrative-run", "audit"); err != nil || saved.NarrativePopulation != "" || stored.NarrativePopulation != "" {
		t.Fatalf("audit save kept population %q / %+v %v", saved.NarrativePopulation, stored, err)
	}
}

// keeps "transaction" and no version (its figures were every row's); one saved
// since records version 2.
// transactions; one saved since keeps "transaction" (all rows).
func TestPreEX5TransactionNarrativeKeepsItsRecordedPopulation(t *testing.T) {
	server, _ := narrativeRouteServer(t)
	if err := saveReportAnnotations(server.store, &ReportAnnotations{TestID: "narrative-run", Profile: "engineer", ExecutiveNarrative: "Old text.", NarrativePopulation: "transaction", UpdatedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	// Its figures were every row's: it is not passed off as the script view; the
	// page names it as written for an earlier population.
	if _, ann, _ := getNarrative(t, server, "profile=engineer&population=script"); ann.NarrativePopulation != "transaction" || ann.NarrativePopulationVersion != 0 {
		t.Fatalf("pre-EX5 transaction narrative reads as %q v%d", ann.NarrativePopulation, ann.NarrativePopulationVersion)
	}

	saved := saveNarrative(t, server, "engineer", reportAnnotationsRequest{ExpectedUpdatedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), ExecutiveNarrative: "New text.", NarrativePopulation: "transaction"})
	stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer")
	if err != nil || stored.NarrativePopulationVersion != reportNarrativePopulationVersion {
		t.Fatalf("stored %+v %v", stored, err)
	}
	if _, ann, _ := getNarrative(t, server, "profile=engineer&population=script"); ann.NarrativePopulation != "transaction" {
		t.Fatalf("a narrative saved for all rows reads as %q", ann.NarrativePopulation)
	}
	// An unchanged resave keeps the meaning it was saved under.
	resaved := saveNarrative(t, server, "engineer", reportAnnotationsRequest{ExpectedUpdatedAt: saved.UpdatedAt, ExecutiveNarrative: "New text.", Title: "T"})
	if resaved.NarrativePopulation != "transaction" {
		t.Fatalf("resave = %q", resaved.NarrativePopulation)
	}
}

// cachedReportCount is how many archive reports the server has built and
// kept; a save that never built the report leaves an emptied cache empty.
func cachedReportCount(server *Server) int {
	cache := server.archiveReadCaches().reports
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return len(cache.items) + len(cache.inFlight)
}

// A row holding the generated narrative verbatim (saved by an older client)
// is text the analyst already has: a verdict-only save keeps it, and does
// not build the archive report.
func TestStoredGeneratedNarrativeSurvivesVerdictOnlySave(t *testing.T) {
	server, report := narrativeRouteServer(t)
	// Written before EX5, under the old default: requests.
	legacyDefault := *report
	legacyDefault.SelectedPopulation = "action"
	defaults := defaultReportAnnotations(&legacyDefault, "narrative-run", "engineer")
	savedAt := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	comments := map[string]string{"performance": defaults.SectionComments["performance"]}
	if err := saveReportAnnotations(server.store, &ReportAnnotations{TestID: "narrative-run", Profile: "engineer", ExecutiveNarrative: defaults.ExecutiveNarrative, SectionComments: comments, UpdatedAt: savedAt}); err != nil {
		t.Fatal(err)
	}
	server.archiveReadCaches().reports.deleteTest("narrative-run")
	saveNarrative(t, server, "engineer", reportAnnotationsRequest{ExpectedUpdatedAt: savedAt, ExecutiveNarrative: defaults.ExecutiveNarrative, SectionComments: comments, VerdictOverride: "Conditional Pass"})
	if built := cachedReportCount(server); built != 0 {
		t.Fatalf("verdict-only save built %d archive reports", built)
	}
	stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer")
	if err != nil || stored.ExecutiveNarrative != defaults.ExecutiveNarrative || stored.SectionComments["performance"] != comments["performance"] || stored.NarrativePopulation != "" {
		t.Fatalf("stored commentary %+v %v", stored, err)
	}
	if _, ann, _ := getNarrative(t, server, "profile=engineer&population=transaction"); ann.ExecutiveNarrative != defaults.ExecutiveNarrative || ann.NarrativePopulation != "action" {
		t.Fatalf("read back (%s) %q", ann.NarrativePopulation, ann.ExecutiveNarrative)
	}
}

// Without an archive the no-evidence defaults a read seeds are generated
// text: sent back, they are stored empty, never frozen into the row. Text
// the analyst wrote is stored as sent.
func TestSaveWithoutArchiveStoresTextAsSent(t *testing.T) {
	server, testID := newReportAnnotationsTestServer(t)
	defaults := defaultReportAnnotations(nil, testID, "executive")
	risks := defaultRiskComment(nil)
	shown := getReportAnnotations(t, server, testID, "executive")
	if shown.Title != defaults.Title || shown.ExecutiveNarrative != defaults.ExecutiveNarrative {
		t.Fatalf("no-archive read = %q / %q, want the no-evidence defaults", shown.Title, shown.ExecutiveNarrative)
	}
	saved := decodeReportAnnotationsPut(t, putReportAnnotations(t, server, testID, "executive", reportAnnotationsRequest{Title: shown.Title, ExecutiveNarrative: shown.ExecutiveNarrative, NarrativePopulation: "transaction", SectionComments: map[string]string{"risks": risks}}))
	if saved.Title != defaults.Title || saved.ExecutiveNarrative != defaults.ExecutiveNarrative {
		t.Fatalf("PUT response should show the text sent: %+v", saved)
	}
	stored, err := loadReportAnnotations(server.store, testID, "executive")
	if err != nil || stored.Title != "" || stored.ExecutiveNarrative != "" || stored.NarrativePopulation != "" || stored.SectionComments["risks"] != risks {
		t.Fatalf("stored commentary %+v %v", stored, err)
	}

	own := decodeReportAnnotationsPut(t, putReportAnnotations(t, server, testID, "executive", reportAnnotationsRequest{ExpectedUpdatedAt: saved.UpdatedAt, Title: "Own title", ExecutiveNarrative: "Own narrative.", NarrativePopulation: "transaction", SectionComments: map[string]string{"risks": risks}}))
	stored, err = loadReportAnnotations(server.store, testID, "executive")
	if err != nil || own.UpdatedAt.IsZero() || stored.Title != "Own title" || stored.ExecutiveNarrative != "Own narrative." || stored.NarrativePopulation != "transaction" {
		t.Fatalf("stored hand-written commentary %+v %v", stored, err)
	}
}

// A verdict set on a run without an archive resends the no-evidence
// defaults: that is no commentary change, so no row is written and the
// revision stays where it was.
func TestNoArchiveVerdictOnlySaveKeepsRevision(t *testing.T) {
	server, testID := newReportAnnotationsTestServer(t)
	fresh := getReportAnnotations(t, server, testID, "engineer")
	saved := decodeReportAnnotationsPut(t, putReportAnnotations(t, server, testID, "engineer", resendWithVerdict(fresh, "Pass", "no archive")))
	if !saved.UpdatedAt.IsZero() || saved.VerdictOverride != "Pass" {
		t.Fatalf("verdict on an unsaved no-archive audience = %+v", saved)
	}
	if stored, err := loadReportAnnotations(server.store, testID, "engineer"); err != nil || stored != nil {
		t.Fatalf("verdict-only save stored commentary %+v %v", stored, err)
	}

	// A saved audience whose title and narrative were cleared: the read seeds
	// the defaults again, and a verdict resent with them keeps the row.
	first := decodeReportAnnotationsPut(t, putReportAnnotations(t, server, testID, "engineer", reportAnnotationsRequest{SectionComments: map[string]string{"overview": "Hand-written overview."}, VerdictOverride: "Pass", VerdictExplanation: "no archive", ExpectedVerdictUpdatedAt: saved.VerdictUpdatedAt}))
	records, err := reportRecordStore(server.store)
	if err != nil {
		t.Fatal(err)
	}
	rawBefore, err := records.GetRunReportAnnotations(testID, "engineer")
	if err != nil {
		t.Fatal(err)
	}
	seeded := getReportAnnotations(t, server, testID, "engineer")
	if seeded.Title == "" || seeded.ExecutiveNarrative == "" {
		t.Fatalf("read did not seed the defaults: %+v", seeded)
	}
	verdict := decodeReportAnnotationsPut(t, putReportAnnotations(t, server, testID, "engineer", resendWithVerdict(seeded, "Fail", "still no archive")))
	if !verdict.UpdatedAt.Equal(first.UpdatedAt) || verdict.VerdictOverride != "Fail" {
		t.Fatalf("verdict over the no-evidence defaults moved the revision: %v (want %v)", verdict.UpdatedAt, first.UpdatedAt)
	}
	if rawAfter, err := records.GetRunReportAnnotations(testID, "engineer"); err != nil || rawAfter != rawBefore {
		t.Fatalf("verdict-only save rewrote the row (%v):\n%s\n%s", err, rawBefore, rawAfter)
	}
}

// hideRunArchive makes a run's archive absent (no record the runner serves)
// until the returned function restores it.
func hideRunArchive(t *testing.T, server *Server, testID string) func() {
	t.Helper()
	server.runner.mu.Lock()
	record := server.runner.archives[testID]
	delete(server.runner.archives, testID)
	server.runner.mu.Unlock()
	hidden := record.ManifestPath + ".hidden"
	if err := os.Rename(record.ManifestPath, hidden); err != nil {
		t.Fatal(err)
	}
	server.archiveReadCaches().reports.deleteTest(testID)
	return func() {
		t.Helper()
		if err := os.Rename(hidden, record.ManifestPath); err != nil {
			t.Fatal(err)
		}
		server.runner.mu.Lock()
		server.runner.archives[testID] = record
		server.runner.mu.Unlock()
	}
}

// The no-evidence defaults saved while the archive was absent are stored
// empty, so once the archive is readable the page and exports show its
// generated text, not "No archived run evidence".
func TestNoArchiveDefaultsRegenerateOnceArchiveReadable(t *testing.T) {
	server, report := narrativeRouteServer(t)
	restore := hideRunArchive(t, server, "narrative-run")
	_, shown, _ := getNarrative(t, server, "profile=engineer")
	noEvidence := defaultReportAnnotations(nil, "narrative-run", "engineer")
	if shown.ExecutiveNarrative != noEvidence.ExecutiveNarrative || shown.Title != noEvidence.Title {
		t.Fatalf("hidden archive read = %q / %q", shown.Title, shown.ExecutiveNarrative)
	}
	sent := resendWithVerdict(shown, "Pass", "without evidence")
	sent.SectionComments = map[string]string{"overview": "Hand-written overview."}
	saveNarrative(t, server, "engineer", sent)
	stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer")
	if err != nil || stored == nil || stored.Title != "" || stored.ExecutiveNarrative != "" || stored.SectionComments["overview"] != "Hand-written overview." {
		t.Fatalf("stored commentary %+v %v", stored, err)
	}

	restore()
	want := defaultReportAnnotations(report, "narrative-run", "engineer")
	_, ann, _ := getNarrative(t, server, "profile=engineer")
	if ann.ExecutiveNarrative != want.ExecutiveNarrative || ann.Title != want.Title || ann.SectionComments["overview"] != "Hand-written overview." {
		t.Fatalf("readable archive read = %q / %q / %q, want the generated text", ann.Title, ann.ExecutiveNarrative, ann.SectionComments["overview"])
	}
}

// A run whose archive record remains but whose files cannot be read is a run
// without archive evidence, as a read shows it: a verdict-only save never
// needs the archive, and a commentary save that resends the no-evidence text
// the page showed stores it empty instead of being refused. Nothing waits
// for a repair that may never come.
func TestSaveWithUnreadableArchiveTreatsItAsNoArchive(t *testing.T) {
	server, report := narrativeRouteServer(t)
	_, shown, _ := getNarrative(t, server, "profile=engineer")
	server.runner.mu.Lock()
	record := server.runner.archives["narrative-run"]
	server.runner.mu.Unlock()
	hidden := record.ManifestPath + ".hidden"
	if err := os.Rename(record.ManifestPath, hidden); err != nil {
		t.Fatal(err)
	}
	server.archiveReadCaches().reports.deleteTest("narrative-run")

	verdict := saveNarrative(t, server, "engineer", reportAnnotationsRequest{VerdictOnly: true, VerdictOverride: "Pass", VerdictExplanation: "unreadable", ExpectedVerdictUpdatedAt: shown.VerdictUpdatedAt})
	if verdict.VerdictOverride != "Pass" || verdict.VerdictUpdatedAt == nil {
		t.Fatalf("verdict-only save with an unreadable archive = %+v", verdict)
	}
	if stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer"); err != nil || stored != nil {
		t.Fatalf("verdict-only save stored commentary %+v %v", stored, err)
	}

	// The page now shows the no-evidence text; sent back with a comment of
	// the analyst's, it is stored empty.
	_, broken, _ := getNarrative(t, server, "profile=engineer")
	noEvidence := defaultReportAnnotations(nil, "narrative-run", "engineer")
	if broken.ExecutiveNarrative != noEvidence.ExecutiveNarrative || broken.Title != noEvidence.Title {
		t.Fatalf("unreadable archive read = %q / %q", broken.Title, broken.ExecutiveNarrative)
	}
	sent := resendWithVerdict(broken, broken.VerdictOverride, broken.VerdictExplanation)
	sent.SectionComments = map[string]string{"overview": "Hand-written overview."}
	saveNarrative(t, server, "engineer", sent)
	stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer")
	if err != nil || stored == nil || stored.Title != "" || stored.ExecutiveNarrative != "" || stored.SectionComments["overview"] != "Hand-written overview." {
		t.Fatalf("stored commentary %+v %v", stored, err)
	}

	// Readable again: the generated text returns.
	if err := os.Rename(hidden, record.ManifestPath); err != nil {
		t.Fatal(err)
	}
	want := defaultReportAnnotations(report, "narrative-run", "engineer")
	if _, ann, _ := getNarrative(t, server, "profile=engineer"); ann.ExecutiveNarrative != want.ExecutiveNarrative || ann.Title != want.Title || ann.VerdictOverride != "Pass" {
		t.Fatalf("readable archive read = %q / %q / %q", ann.Title, ann.ExecutiveNarrative, ann.VerdictOverride)
	}
}

// failingArchiveStore fails every archive record read, as a shared store
// that cannot be reached does.
type failingArchiveStore struct{ archivePersistence }

func (failingArchiveStore) GetRunArchive(string) (*storage.RunArchiveRecord, error) {
	return nil, errors.New("archive store unreachable")
}

// In HA every save reads the archive record from shared storage. A read that
// fails is a lookup failure, retried, not an absent archive: generated text
// the page received earlier is not frozen as the analyst's. A verdict-only
// save needs no archive and goes through.
func TestHAArchiveLookupFailureIsRetryable(t *testing.T) {
	server, _ := narrativeRouteServer(t)
	_, shown, _ := getNarrative(t, server, "profile=engineer")
	server.runner.leadership = &executionLeadership{now: time.Now}
	server.runner.archiveStore = failingArchiveStore{server.runner.archiveStore}
	server.archiveReadCaches().reports.deleteTest("narrative-run")

	if _, ok, err := server.runner.LookupRunArchiveContext(context.Background(), "narrative-run"); ok || err == nil || !isTransientArchiveError(err) {
		t.Fatalf("lookup with a failing store = %v %v, want a transient error", ok, err)
	}
	sent := resendWithVerdict(shown, "", "")
	sent.SectionComments = map[string]string{"overview": "Hand-written overview.", "performance": shown.SectionComments["performance"]}
	resp := putReportAnnotations(t, server, "narrative-run", "engineer", sent)
	if resp.Code != http.StatusServiceUnavailable || reportAnnotationsErrorBody(t, resp)["code"] != reportArchiveUnavailableCode || resp.Header().Get("Retry-After") == "" {
		t.Fatalf("PUT with a failed archive lookup = %d %s, want 503", resp.Code, resp.Body.String())
	}
	if stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer"); err != nil || stored != nil {
		t.Fatalf("refused save stored commentary %+v %v", stored, err)
	}
	verdict := decodeReportAnnotationsPut(t, putReportAnnotations(t, server, "narrative-run", "engineer", reportAnnotationsRequest{VerdictOnly: true, VerdictOverride: "Fail", VerdictExplanation: "lookup down"}))
	if verdict.VerdictOverride != "Fail" {
		t.Fatalf("verdict-only save during a failed lookup = %+v", verdict)
	}
}

// A failure that is the controller's, not the archive's (here the shared
// store cannot be read), is refused however long it lasts: it never counts
// toward the bound, so a controller incident cannot make an archive look
// absent and freeze resent generated text. The refusal promises no end.
func TestControllerArchiveFailureNeverEndsRefusals(t *testing.T) {
	server, _ := narrativeRouteServer(t)
	_, shown, _ := getNarrative(t, server, "profile=engineer")
	now := time.Now()
	server.archiveUnavailable.now = func() time.Time { return now }
	server.runner.leadership = &executionLeadership{now: time.Now}
	server.runner.archiveStore = failingArchiveStore{server.runner.archiveStore}
	server.archiveReadCaches().reports.deleteTest("narrative-run")

	sent := resendWithVerdict(shown, "", "")
	sent.SectionComments = map[string]string{"overview": "Hand-written overview.", "performance": shown.SectionComments["performance"]}
	for i := 0; i < 3*archiveUnavailableMaxFailures; i++ {
		resp := putReportAnnotations(t, server, "narrative-run", "engineer", sent)
		body := reportAnnotationsErrorBody(t, resp)
		if resp.Code != http.StatusServiceUnavailable || body["code"] != reportArchiveUnavailableCode {
			t.Fatalf("PUT %d with a failing store = %d %s, want 503", i+1, resp.Code, resp.Body.String())
		}
		if strings.Contains(body["error"], "no longer refused") {
			t.Fatalf("PUT %d refusal = %q, promises an end to a controller-side failure", i+1, body["error"])
		}
		now = now.Add(archiveUnavailableMaxSpan)
	}
	if stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer"); err != nil || stored != nil {
		t.Fatalf("refused saves stored commentary %+v %v", stored, err)
	}
	server.archiveUnavailable.mu.Lock()
	tracked := len(server.archiveUnavailable.streaks)
	server.archiveUnavailable.mu.Unlock()
	if tracked != 0 {
		t.Fatalf("controller-side failures tracked %d streaks, want none", tracked)
	}
}

// scanFailingArchiveStore returns a run archive row that does not decode:
// scanErr is a real database/sql scan failure (realSQLScanError).
type scanFailingArchiveStore struct {
	archivePersistence
	scanErr error
}

func (s scanFailingArchiveStore) GetRunArchive(string) (*storage.RunArchiveRecord, error) {
	return nil, fmt.Errorf("get run archive: %w", s.scanErr)
}

// missingTestStore has no row for any test.
type missingTestStore struct{ testPersistence }

func (missingTestStore) GetTest(string) (*storage.TestRecord, error) {
	return nil, fmt.Errorf("get test: %w", sql.ErrNoRows)
}

// busyTestStore fails every test read, as a busy database does.
type busyTestStore struct{ testPersistence }

func (busyTestStore) GetTest(string) (*storage.TestRecord, error) {
	return nil, errors.New("database is locked (5) (SQLITE_BUSY)")
}

// In HA, an archive row that does not decode, or a test row that is gone, is
// a run with no archive to serve, never retried: only a driver, connection
// or busy failure is.
func TestHAArchiveLookupUnreadableRowsAreNoArchive(t *testing.T) {
	server, _ := narrativeRouteServer(t)
	server.runner.leadership = &executionLeadership{now: time.Now}
	if server.runner.testStore == nil {
		t.Fatal("test server has no test store")
	}
	archives, tests := server.runner.archiveStore, server.runner.testStore
	lookup := func() (*storage.RunArchiveRecord, bool, error) {
		server.archiveReadCaches().forgetRunArchiveCache("narrative-run")
		return server.runner.LookupRunArchiveContext(context.Background(), "narrative-run")
	}
	if record, ok, err := lookup(); !ok || err != nil || record == nil {
		t.Fatalf("HA lookup = %v %v %v, want the archive", record, ok, err)
	}

	server.runner.archiveStore = scanFailingArchiveStore{archives, realSQLScanError(t)}
	if record, ok, err := lookup(); ok || err != nil || record != nil {
		t.Fatalf("lookup of an undecodable archive row = %v %v %v, want no archive", record, ok, err)
	}
	server.runner.archiveStore = archives

	server.runner.testStore = missingTestStore{tests}
	if record, ok, err := lookup(); ok || err != nil || record != nil {
		t.Fatalf("lookup with no test row = %v %v %v, want no archive", record, ok, err)
	}

	server.runner.testStore = busyTestStore{tests}
	if _, ok, err := lookup(); ok || !isTransientArchiveError(err) {
		t.Fatalf("lookup with a busy test store = %v %v, want a transient error", ok, err)
	}
	server.runner.testStore = tests
}

// A local I/O failure while the archive is read (here the manifest cannot be
// opened) is not a missing archive: a save that resends the generated text
// the page received is refused with a retryable 503, nothing is stored, and
// once the archive reads again the same save goes through.
func TestArchiveIOFailureRefusesResentGeneratedText(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file permissions do not deny this user a read")
	}
	server, _ := narrativeRouteServer(t)
	_, shown, _ := getNarrative(t, server, "profile=engineer")
	server.runner.mu.Lock()
	record := server.runner.archives["narrative-run"]
	server.runner.mu.Unlock()
	if err := os.Chmod(record.ManifestPath, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(record.ManifestPath, 0o644) })
	server.archiveReadCaches().reports.deleteTest("narrative-run")

	sent := resendWithVerdict(shown, "", "")
	sent.SectionComments = map[string]string{"overview": "Hand-written overview.", "performance": shown.SectionComments["performance"]}
	resp := putReportAnnotations(t, server, "narrative-run", "engineer", sent)
	if resp.Code != http.StatusServiceUnavailable || reportAnnotationsErrorBody(t, resp)["code"] != reportArchiveUnavailableCode || resp.Header().Get("Retry-After") == "" {
		t.Fatalf("PUT while the archive cannot be read = %d %s, want 503", resp.Code, resp.Body.String())
	}
	if stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer"); err != nil || stored != nil {
		t.Fatalf("refused save stored commentary %+v %v", stored, err)
	}

	if err := os.Chmod(record.ManifestPath, 0o644); err != nil {
		t.Fatal(err)
	}
	saveNarrative(t, server, "engineer", sent)
	stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer")
	if err != nil || stored == nil || stored.ExecutiveNarrative != "" || stored.Title != "" || stored.SectionComments["overview"] != "Hand-written overview." {
		t.Fatalf("retried save stored %+v %v, want the generated text left out", stored, err)
	}
}

// An archive that keeps failing with a transient error of its own does not
// refuse commentary saves forever: once its failures have lasted the bound
// (archiveUnavailableTracker) it counts as no archive and the save goes
// through. Each refusal says when refusals stop; attempts hours apart still
// add up, and page views that fail meanwhile are not counted.
func TestArchiveTransientFailureBoundEndsRefusals(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file permissions do not deny this user a read")
	}
	server, _ := narrativeRouteServer(t)
	_, shown, _ := getNarrative(t, server, "profile=engineer")
	now := time.Now()
	server.archiveUnavailable.now = func() time.Time { return now }
	server.runner.mu.Lock()
	record := server.runner.archives["narrative-run"]
	server.runner.mu.Unlock()
	if err := os.Chmod(record.ManifestPath, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(record.ManifestPath, 0o644) })
	server.archiveReadCaches().reports.deleteTest("narrative-run")

	sent := resendWithVerdict(shown, "", "")
	sent.SectionComments = map[string]string{"overview": "Hand-written overview."}
	wantWhen := []string{
		"once 3 more failed attempts have been refused and at least 10 more minutes have passed",
		"once 2 more failed attempts have been refused (",
		"once 1 more failed attempt has been refused (",
		"from the next attempt (",
	}
	for i := 0; i < archiveUnavailableMaxFailures-1; i++ {
		resp := putReportAnnotations(t, server, "narrative-run", "engineer", sent)
		body := reportAnnotationsErrorBody(t, resp)
		if resp.Code != http.StatusServiceUnavailable || body["code"] != reportArchiveUnavailableCode || resp.Header().Get("Retry-After") != strconv.Itoa(reportArchiveUnavailableRetryAfterSeconds) {
			t.Fatalf("PUT %d within the bound = %d %s, want 503", i+1, resp.Code, resp.Body.String())
		}
		if !strings.Contains(body["error"], "saves are no longer refused "+wantWhen[i]) {
			t.Fatalf("PUT %d refusal = %q, want it to say refusals stop %q", i+1, body["error"], wantWhen[i])
		}
		// A page view that fails is no save attempt: not counted.
		for j := 0; j < archiveUnavailableMaxFailures; j++ {
			getNarrative(t, server, "profile=engineer")
		}
		// Far longer apart than any gap: still one streak.
		now = now.Add(3 * time.Hour)
	}
	saveNarrative(t, server, "engineer", sent)
	stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer")
	if err != nil || stored == nil || stored.SectionComments["overview"] != "Hand-written overview." {
		t.Fatalf("save past the bound stored %+v %v", stored, err)
	}
}

// reportAuditEvents lists the commentary update events recorded so far.
func reportAuditEvents(t *testing.T, store storage.Store) []*storage.AuditEvent {
	t.Helper()
	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: "report.annotations.update", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return events
}

// A verdict-only save sets the run's verdict and nothing else: the
// commentary row, its revision and the archive report are untouched, a
// stale verdict revision is refused with verdict_conflict, and the change is
// audited (an unchanged verdict is not).
func TestVerdictOnlySaveLeavesCommentaryAlone(t *testing.T) {
	server, _ := narrativeRouteServer(t)
	first := saveNarrative(t, server, "engineer", reportAnnotationsRequest{Title: "Hand title", ExecutiveNarrative: "Hand narrative.", NarrativePopulation: "transaction", SectionComments: map[string]string{"overview": "Hand overview."}})
	records, err := reportRecordStore(server.store)
	if err != nil {
		t.Fatal(err)
	}
	rawBefore, err := records.GetRunReportAnnotations("narrative-run", "engineer")
	if err != nil {
		t.Fatal(err)
	}
	server.archiveReadCaches().reports.deleteTest("narrative-run")
	auditBefore := len(reportAuditEvents(t, server.store))

	// The commentary fields and revision sent are ignored, however stale.
	req := reportAnnotationsRequest{
		VerdictOnly: true, VerdictOverride: "Conditional Pass", VerdictExplanation: " transient breach ",
		ExpectedUpdatedAt: first.UpdatedAt.Add(-time.Hour), Title: "Not this", ExecutiveNarrative: "Nor this.",
		SectionComments: map[string]string{"overview": "Nor this."},
	}
	saved := decodeReportAnnotationsPut(t, putReportAnnotations(t, server, "narrative-run", "engineer", req))
	if saved.VerdictOverride != "Conditional Pass" || saved.VerdictExplanation != "transient breach" || saved.VerdictUpdatedAt == nil || saved.VerdictProfile != "engineer" {
		t.Fatalf("verdict-only response verdict = %+v", saved)
	}
	if !saved.UpdatedAt.Equal(first.UpdatedAt) || saved.Title != "Hand title" || saved.SectionComments["overview"] != "Hand overview." {
		t.Fatalf("verdict-only response commentary = %+v, want the stored row", saved)
	}
	if rawAfter, err := records.GetRunReportAnnotations("narrative-run", "engineer"); err != nil || rawAfter != rawBefore {
		t.Fatalf("verdict-only save rewrote the commentary row (%v)", err)
	}
	if built := cachedReportCount(server); built != 0 {
		t.Fatalf("verdict-only save built %d archive reports", built)
	}
	events := reportAuditEvents(t, server.store)
	if len(events) != auditBefore+1 || events[0].Details["verdict_changed"] != true || events[0].Details["commentary_changed"] != false || events[0].Details["verdict_only"] != true {
		t.Fatalf("audit after a verdict-only save = %d events, latest %+v", len(events), events[0].Details)
	}

	// The same verdict again: nothing written, nothing audited.
	req.ExpectedVerdictUpdatedAt = saved.VerdictUpdatedAt
	again := decodeReportAnnotationsPut(t, putReportAnnotations(t, server, "narrative-run", "engineer", req))
	if !again.VerdictUpdatedAt.Equal(*saved.VerdictUpdatedAt) || len(reportAuditEvents(t, server.store)) != auditBefore+1 {
		t.Fatalf("unchanged verdict-only save moved the verdict or was audited: %+v", again)
	}

	// A stale verdict revision: verdict_conflict, nothing saved.
	stale := saved.VerdictUpdatedAt.Add(-time.Minute)
	resp := putReportAnnotations(t, server, "narrative-run", "executive", reportAnnotationsRequest{VerdictOnly: true, VerdictOverride: "Fail", ExpectedVerdictUpdatedAt: &stale})
	if resp.Code != http.StatusConflict || reportAnnotationsErrorBody(t, resp)["code"] != reportVerdictConflictCode {
		t.Fatalf("stale verdict-only save = %d %s, want 409 verdict_conflict", resp.Code, resp.Body.String())
	}
	if got := getReportAnnotations(t, server, "narrative-run", "engineer"); got.VerdictOverride != "Conditional Pass" {
		t.Fatalf("stale verdict-only save changed the verdict to %q", got.VerdictOverride)
	}
	if stored, err := loadReportAnnotations(server.store, "narrative-run", "executive"); err != nil || stored != nil {
		t.Fatalf("verdict-only save created a commentary row %+v %v", stored, err)
	}
}

// A verdict-only save that loses the compare-and-swap wrote nothing and
// says so.
func TestVerdictOnlySaveRaceIsVerdictConflict(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	raceID := "report-annotations-verdict-only-race"
	if err := store.SaveTest(&storage.TestRecord{ID: raceID, ProjectID: storage.DefaultProjectID, Name: "Race Run", Status: "COMPLETE", StartTime: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	raceServer := NewServer(ServerConfig{Store: verdictRaceStore{store}})
	raceServer.runner.mu.Lock()
	raceServer.runner.tests[raceID] = &ManagedTest{ID: raceID, Name: "Race Run", Status: "COMPLETE"}
	raceServer.runner.mu.Unlock()
	resp := putReportAnnotations(t, raceServer, raceID, "engineer", reportAnnotationsRequest{VerdictOnly: true, VerdictOverride: "Fail"})
	if body := reportAnnotationsErrorBody(t, resp); resp.Code != http.StatusConflict || body["code"] != reportVerdictConflictCode || strings.Contains(body["error"], "commentary was saved") {
		t.Fatalf("raced verdict-only save = %d %#v", resp.Code, body)
	}
	if events := reportAuditEvents(t, store); len(events) != 0 {
		t.Fatalf("raced verdict-only save recorded %d audit events", len(events))
	}
}

// verdictWriteErrorStore fails every verdict write.
type verdictWriteErrorStore struct {
	*storage.SQLiteStore
}

func (verdictWriteErrorStore) CompareAndSwapRunReportVerdict(storage.RunReportRecord, string) (bool, error) {
	return false, errors.New("verdict write failed")
}

// A verdict write that fails claims the commentary was saved only when it
// was, and a commentary written ahead of a refused or failed verdict is
// audited.
func TestVerdictWriteFailureReportsWhatWasSaved(t *testing.T) {
	newServer := func(wrap func(*storage.SQLiteStore) storage.Store) (*Server, *storage.SQLiteStore, string) {
		store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		id := "report-annotations-verdict-write"
		if err := store.SaveTest(&storage.TestRecord{ID: id, ProjectID: storage.DefaultProjectID, Name: "Run", Status: "COMPLETE", StartTime: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		server := NewServer(ServerConfig{Store: wrap(store)})
		server.runner.mu.Lock()
		server.runner.tests[id] = &ManagedTest{ID: id, Name: "Run", Status: "COMPLETE"}
		server.runner.mu.Unlock()
		return server, store, id
	}

	server, store, id := newServer(func(s *storage.SQLiteStore) storage.Store { return verdictWriteErrorStore{s} })
	loaded := getReportAnnotations(t, server, id, "engineer")
	resp := putReportAnnotations(t, server, id, "engineer", resendWithVerdict(loaded, "Fail", "unchanged commentary"))
	if resp.Code != http.StatusInternalServerError || strings.Contains(resp.Body.String(), "commentary was saved") {
		t.Fatalf("failed verdict write, nothing else = %d %s", resp.Code, resp.Body.String())
	}
	if events := reportAuditEvents(t, store); len(events) != 0 {
		t.Fatalf("nothing saved, %d audit events", len(events))
	}
	resp = putReportAnnotations(t, server, id, "engineer", reportAnnotationsRequest{Title: "Edited", VerdictOverride: "Fail"})
	if resp.Code != http.StatusInternalServerError {
		t.Fatalf("failed verdict write after a commentary write = %d %s", resp.Code, resp.Body.String())
	}
	if stored, err := loadReportAnnotations(store, id, "engineer"); err != nil || stored == nil || stored.Title != "Edited" {
		t.Fatalf("commentary ahead of a failed verdict write = %+v %v", stored, err)
	}
	if events := reportAuditEvents(t, store); len(events) != 1 || events[0].Details["commentary_changed"] != true || events[0].Details["verdict_changed"] != false {
		t.Fatalf("commentary written ahead of a failed verdict: %d audit events", len(events))
	}

	race, raceStore, raceID := newServer(func(s *storage.SQLiteStore) storage.Store { return verdictRaceStore{s} })
	resp = putReportAnnotations(t, race, raceID, "engineer", reportAnnotationsRequest{Title: "Edited", VerdictOverride: "Fail"})
	if resp.Code != http.StatusConflict || reportAnnotationsErrorBody(t, resp)["code"] != reportVerdictConflictCommentarySavedCode {
		t.Fatalf("raced verdict after a commentary write = %d %s", resp.Code, resp.Body.String())
	}
	if events := reportAuditEvents(t, raceStore); len(events) != 1 || events[0].Details["commentary_changed"] != true || events[0].Details["verdict_changed"] != false {
		t.Fatalf("commentary written ahead of a raced verdict: %d audit events", len(events))
	}
}

// The "Not provided" placeholder is an empty comment to a read: a save of it
// is refused rather than reported saved.
func TestReportAnnotationsRejectNotProvidedPlaceholder(t *testing.T) {
	server, testID := newReportAnnotationsTestServer(t)
	resp := putReportAnnotations(t, server, testID, "engineer", reportAnnotationsRequest{SectionComments: map[string]string{"overview": " Not provided "}})
	if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "placeholder") {
		t.Fatalf("placeholder comment = %d %s, want 400", resp.Code, resp.Body.String())
	}
	// Whitespace around a comment is trimmed in the response, as stored.
	saved := decodeReportAnnotationsPut(t, putReportAnnotations(t, server, testID, "engineer", reportAnnotationsRequest{SectionComments: map[string]string{"overview": "  Hand overview.  "}}))
	if saved.SectionComments["overview"] != "Hand overview." {
		t.Fatalf("response comment %q, want it trimmed", saved.SectionComments["overview"])
	}
	if got := getReportAnnotations(t, server, testID, "engineer"); got.SectionComments["overview"] != "Hand overview." {
		t.Fatalf("stored comment %q", got.SectionComments["overview"])
	}
}

// Rows saved by older code differ from what a save stores only in ways a
// read does not show ("Not provided" comments, untrimmed text, findings not
// yet normalized, a population on the audit narrative): a verdict-only save
// keeps them and their revision.
func TestVerdictOnlySaveKeepsLegacyRows(t *testing.T) {
	server, testID := newReportAnnotationsTestServer(t)
	savedAt := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	rows := map[string]*ReportAnnotations{
		"engineer": {
			TestID: testID, Profile: "engineer", Title: "  Hand title ", PreparedBy: " Ana ", ExecutiveNarrative: "  Hand narrative.  ",
			SectionComments: map[string]string{"overview": "Not provided", "performance": " Hand performance. ", "errors": "  "},
			Findings:        []ReportFinding{{Title: " Slow login ", Severity: "warning"}},
			UpdatedAt:       savedAt, UpdatedBy: "old",
		},
		"audit": {
			TestID: testID, Profile: "audit", ExecutiveNarrative: "Audit notes.", NarrativePopulation: "action", NarrativePopulationVersion: 2,
			SectionComments: map[string]string{"approvals": " Not provided "}, UpdatedAt: savedAt, UpdatedBy: "old",
		},
	}
	records, err := reportRecordStore(server.store)
	if err != nil {
		t.Fatal(err)
	}
	for profile, row := range rows {
		if err := saveReportAnnotations(server.store, row); err != nil {
			t.Fatal(err)
		}
		rawBefore, err := records.GetRunReportAnnotations(testID, profile)
		if err != nil {
			t.Fatal(err)
		}
		loaded := getReportAnnotations(t, server, testID, profile)
		saved := decodeReportAnnotationsPut(t, putReportAnnotations(t, server, testID, profile, resendWithVerdict(loaded, "Pass", "legacy "+profile)))
		if !saved.UpdatedAt.Equal(savedAt) {
			t.Fatalf("%s verdict-only save moved the revision to %v", profile, saved.UpdatedAt)
		}
		if rawAfter, err := records.GetRunReportAnnotations(testID, profile); err != nil || rawAfter != rawBefore {
			t.Fatalf("%s verdict-only save rewrote the legacy row (%v):\n%s\n%s", profile, err, rawBefore, rawAfter)
		}
	}
	// A real edit still writes.
	loaded := getReportAnnotations(t, server, testID, "engineer")
	edit := resendWithVerdict(loaded, loaded.VerdictOverride, loaded.VerdictExplanation)
	edit.Title = "Hand title, revised"
	if saved := decodeReportAnnotationsPut(t, putReportAnnotations(t, server, testID, "engineer", edit)); !saved.UpdatedAt.After(savedAt) {
		t.Fatalf("an edit kept the legacy revision %v", saved.UpdatedAt)
	}
}

// A save whose commentary is already stored and whose verdict lost its race
// wrote nothing: it says so (verdict_conflict), not that the commentary was
// saved.
func TestUnchangedCommentaryVerdictRaceSavesNothing(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	raceID := "report-annotations-verdict-race-unchanged"
	if err := store.SaveTest(&storage.TestRecord{ID: raceID, ProjectID: storage.DefaultProjectID, Name: "Race Run", Status: "COMPLETE", StartTime: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	raceServer := NewServer(ServerConfig{Store: verdictRaceStore{store}})
	raceServer.runner.mu.Lock()
	raceServer.runner.tests[raceID] = &ManagedTest{ID: raceID, Name: "Race Run", Status: "COMPLETE"}
	raceServer.runner.mu.Unlock()
	loaded := getReportAnnotations(t, raceServer, raceID, "executive")
	resp := putReportAnnotations(t, raceServer, raceID, "executive", resendWithVerdict(loaded, "Fail", "raced"))
	if resp.Code != http.StatusConflict {
		t.Fatalf("raced verdict-only PUT = %d, want 409 (%s)", resp.Code, resp.Body.String())
	}
	if body := reportAnnotationsErrorBody(t, resp); body["code"] != reportVerdictConflictCode || strings.Contains(body["error"], "commentary was saved") {
		t.Fatalf("raced verdict-only body = %#v, want code %q and no saved claim", body, reportVerdictConflictCode)
	}
	if stored, err := loadReportAnnotations(store, raceID, "executive"); err != nil || stored != nil {
		t.Fatalf("raced verdict-only save stored commentary %+v %v", stored, err)
	}
}

// A save that changes neither the verdict nor the commentary is not an
// update: it records no audit event.
func TestNoOpReportAnnotationsSaveRecordsNoAuditEvent(t *testing.T) {
	server, testID := newReportAnnotationsTestServer(t)
	count := func() int {
		t.Helper()
		events, err := server.store.ListAuditEvents(storage.AuditEventFilter{Action: "report.annotations.update", Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		return len(events)
	}
	decodeReportAnnotationsPut(t, putReportAnnotations(t, server, testID, "executive", reportAnnotationsRequest{Title: "Exec", VerdictOverride: "Pass", VerdictExplanation: "why"}))
	if got := count(); got != 1 {
		t.Fatalf("audit events after a change = %d, want 1", got)
	}
	loaded := getReportAnnotations(t, server, testID, "executive")
	decodeReportAnnotationsPut(t, putReportAnnotations(t, server, testID, "executive", resendWithVerdict(loaded, loaded.VerdictOverride, loaded.VerdictExplanation)))
	if got := count(); got != 1 {
		t.Fatalf("audit events after a no-op save = %d, want 1", got)
	}
	decodeReportAnnotationsPut(t, putReportAnnotations(t, server, testID, "executive", resendWithVerdict(loaded, "Fail", "changed")))
	if got := count(); got != 2 {
		t.Fatalf("audit events after a verdict change = %d, want 2", got)
	}
}

// Generated text sent back unedited while saving something else is stored
// empty, so it keeps following the population the page asks for.
func TestUneditedGeneratedCommentaryKeepsRegenerating(t *testing.T) {
	server, report := narrativeRouteServer(t)
	_, shown, _ := getNarrative(t, server, "profile=engineer&population=transaction")
	sent := map[string]string{"performance": shown.SectionComments["performance"], "overview": "Hand-written overview."}
	saved := saveNarrative(t, server, "engineer", reportAnnotationsRequest{Title: "Retitled", ExecutiveNarrative: shown.ExecutiveNarrative, NarrativePopulation: "transaction", SectionComments: sent})
	if saved.ExecutiveNarrative != shown.ExecutiveNarrative || saved.NarrativePopulation != "transaction" || saved.SectionComments["performance"] != sent["performance"] {
		t.Fatalf("PUT response should show the text sent: %+v", saved)
	}
	stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer")
	if err != nil || stored.ExecutiveNarrative != "" || stored.NarrativePopulation != "" || stored.SectionComments["performance"] != "" || stored.SectionComments["overview"] != "Hand-written overview." || stored.Title != "Retitled" {
		t.Fatalf("stored commentary %+v %v", stored, err)
	}
	requests := *report
	requests.SelectedPopulation = "action"
	want := defaultReportAnnotations(&requests, "narrative-run", "engineer")
	_, ann, _ := getNarrative(t, server, "profile=engineer&population=action")
	if ann.ExecutiveNarrative != want.ExecutiveNarrative || ann.NarrativePopulation != "action" || ann.SectionComments["performance"] != want.SectionComments["performance"] || ann.SectionComments["performance"] == sent["performance"] {
		t.Fatalf("regenerated for action: (%s) %q / %q", ann.NarrativePopulation, ann.ExecutiveNarrative, ann.SectionComments["performance"])
	}
}

// verdictRaceStore loses every verdict compare-and-swap, as when another
// audience saves a verdict between the handler's read and its write.
type verdictRaceStore struct {
	*storage.SQLiteStore
}

func (verdictRaceStore) CompareAndSwapRunReportVerdict(storage.RunReportRecord, string) (bool, error) {
	return false, nil
}

func reportAnnotationsErrorBody(t *testing.T, resp *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", resp.Body.String(), err)
	}
	return body
}

// TestReportAnnotationsVerdictConflictCodes: the two verdict refusals carry
// machine-readable codes; the commentary revision conflict carries none.
func TestReportAnnotationsVerdictConflictCodes(t *testing.T) {
	server, testID := newReportAnnotationsTestServer(t)
	set := putReportAnnotations(t, server, testID, "executive", reportAnnotationsRequest{Title: "Exec", VerdictOverride: "Pass", VerdictExplanation: "first"})
	if set.Code != http.StatusOK {
		t.Fatalf("verdict PUT = %d (%s)", set.Code, set.Body.String())
	}
	loaded := getReportAnnotations(t, server, testID, "engineer")

	// A verdict change against a stale verdict revision: verdict_conflict.
	stale := loaded.VerdictUpdatedAt.Add(-time.Minute)
	resp := putReportAnnotations(t, server, testID, "engineer", reportAnnotationsRequest{ExpectedUpdatedAt: loaded.UpdatedAt, Title: "Eng", VerdictOverride: "Fail", VerdictExplanation: "stale", ExpectedVerdictUpdatedAt: &stale})
	if resp.Code != http.StatusConflict {
		t.Fatalf("stale verdict PUT = %d, want 409 (%s)", resp.Code, resp.Body.String())
	}
	if body := reportAnnotationsErrorBody(t, resp); body["code"] != reportVerdictConflictCode || !strings.Contains(body["error"], "analyst verdict") {
		t.Fatalf("stale verdict body = %#v, want code %q", body, reportVerdictConflictCode)
	}

	// A commentary revision conflict: no code.
	if ok := putReportAnnotations(t, server, testID, "engineer", reportAnnotationsRequest{ExpectedUpdatedAt: loaded.UpdatedAt, Title: "Eng 1", VerdictOverride: loaded.VerdictOverride, VerdictExplanation: loaded.VerdictExplanation, ExpectedVerdictUpdatedAt: loaded.VerdictUpdatedAt}); ok.Code != http.StatusOK {
		t.Fatalf("engineer PUT = %d (%s)", ok.Code, ok.Body.String())
	}
	resp = putReportAnnotations(t, server, testID, "engineer", reportAnnotationsRequest{ExpectedUpdatedAt: loaded.UpdatedAt, Title: "Eng 2", VerdictOverride: loaded.VerdictOverride, VerdictExplanation: loaded.VerdictExplanation, ExpectedVerdictUpdatedAt: loaded.VerdictUpdatedAt})
	if resp.Code != http.StatusConflict {
		t.Fatalf("stale commentary PUT = %d, want 409 (%s)", resp.Code, resp.Body.String())
	}
	if body := reportAnnotationsErrorBody(t, resp); body["code"] != "" {
		t.Fatalf("commentary conflict carries code %q, want none", body["code"])
	}

	// The commentary saved, the verdict lost its race: verdict_conflict_commentary_saved.
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore returned error: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	raceID := "report-annotations-verdict-race"
	if err := store.SaveTest(&storage.TestRecord{ID: raceID, ProjectID: storage.DefaultProjectID, Name: "Race Run", Status: "COMPLETE", StartTime: time.Now().UTC()}); err != nil {
		t.Fatalf("SaveTest returned error: %v", err)
	}
	raceServer := NewServer(ServerConfig{Store: verdictRaceStore{store}})
	raceServer.runner.mu.Lock()
	raceServer.runner.tests[raceID] = &ManagedTest{ID: raceID, Name: "Race Run", Status: "COMPLETE"}
	raceServer.runner.mu.Unlock()
	resp = putReportAnnotations(t, raceServer, raceID, "executive", reportAnnotationsRequest{Title: "Exec", ExecutiveNarrative: "saved anyway", VerdictOverride: "Fail", VerdictExplanation: "raced"})
	if resp.Code != http.StatusConflict {
		t.Fatalf("raced verdict PUT = %d, want 409 (%s)", resp.Code, resp.Body.String())
	}
	if body := reportAnnotationsErrorBody(t, resp); body["code"] != reportVerdictConflictCommentarySavedCode || !strings.Contains(body["error"], "commentary was saved") {
		t.Fatalf("raced verdict body = %#v, want code %q", body, reportVerdictConflictCommentarySavedCode)
	}
	if got := getReportAnnotations(t, raceServer, raceID, "executive"); got.Title != "Exec" || got.VerdictOverride != "" {
		t.Fatalf("raced save = title %q verdict %q, want the commentary saved without the verdict", got.Title, got.VerdictOverride)
	}
}

// decodeReportAnnotationsPut decodes a successful annotations PUT.
func decodeReportAnnotationsPut(t *testing.T, resp *httptest.ResponseRecorder) *ReportAnnotations {
	t.Helper()
	if resp.Code != http.StatusOK {
		t.Fatalf("PUT status = %d (body=%s)", resp.Code, resp.Body.String())
	}
	var out reportAnnotationsResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode PUT: %v", err)
	}
	return out.Annotations
}

// resendWithVerdict is the request a page that resends the commentary as
// loaded (the run page's verdict drawer) sends to set the verdict.
func resendWithVerdict(loaded *ReportAnnotations, verdict, explanation string) reportAnnotationsRequest {
	return reportAnnotationsRequest{
		ExpectedUpdatedAt:        loaded.UpdatedAt,
		Title:                    loaded.Title,
		PreparedBy:               loaded.PreparedBy,
		ExecutiveNarrative:       loaded.ExecutiveNarrative,
		SectionComments:          loaded.SectionComments,
		VerdictOverride:          verdict,
		VerdictExplanation:       explanation,
		ExpectedVerdictUpdatedAt: loaded.VerdictUpdatedAt,
		Findings:                 loaded.Findings,
		NarrativePopulation:      loaded.NarrativePopulation,
	}
}

// A save that changes only the verdict leaves the audience's commentary row
// and its revision alone, so another editor holding that revision can still
// save; a commentary change still moves it, and the revision check still
// refuses a stale one.
func TestVerdictOnlySaveKeepsCommentaryRevision(t *testing.T) {
	server, testID := newReportAnnotationsTestServer(t)
	first := decodeReportAnnotationsPut(t, putReportAnnotations(t, server, testID, "executive", reportAnnotationsRequest{
		Title: "Exec", PreparedBy: "Ana", ExecutiveNarrative: "Narrative.", SectionComments: map[string]string{"decision": "Ship it."},
		Findings: []ReportFinding{{Title: "Curated", Severity: "minor"}},
	}))
	records, err := reportRecordStore(server.store)
	if err != nil {
		t.Fatal(err)
	}
	rawBefore, err := records.GetRunReportAnnotations(testID, "executive")
	if err != nil {
		t.Fatal(err)
	}

	// A -> B -> A: every verdict save leaves the commentary revision as it was.
	for _, verdict := range []string{"Pass", "Fail", "Pass"} {
		loaded := getReportAnnotations(t, server, testID, "executive")
		saved := decodeReportAnnotationsPut(t, putReportAnnotations(t, server, testID, "executive", resendWithVerdict(loaded, verdict, "why "+verdict)))
		if !saved.UpdatedAt.Equal(first.UpdatedAt) || saved.UpdatedBy != first.UpdatedBy {
			t.Fatalf("verdict %s save moved the commentary revision: %v/%q, want %v/%q", verdict, saved.UpdatedAt, saved.UpdatedBy, first.UpdatedAt, first.UpdatedBy)
		}
		if saved.VerdictOverride != verdict || saved.VerdictExplanation != "why "+verdict || saved.VerdictUpdatedAt == nil {
			t.Fatalf("verdict %s save response = %+v", verdict, saved)
		}
		if saved.Title != "Exec" || saved.ExecutiveNarrative != "Narrative." || saved.SectionComments["decision"] != "Ship it." {
			t.Fatalf("verdict %s save response commentary = %+v", verdict, saved)
		}
		got := getReportAnnotations(t, server, testID, "executive")
		if !got.UpdatedAt.Equal(first.UpdatedAt) || got.VerdictOverride != verdict {
			t.Fatalf("after verdict %s: updated_at %v verdict %q", verdict, got.UpdatedAt, got.VerdictOverride)
		}
	}
	if rawAfter, err := records.GetRunReportAnnotations(testID, "executive"); err != nil || rawAfter != rawBefore {
		t.Fatalf("verdict-only saves rewrote the commentary row (%v):\n%s\n%s", err, rawBefore, rawAfter)
	}

	// The revision check still applies to a save that changes nothing stored.
	staleReq := resendWithVerdict(getReportAnnotations(t, server, testID, "executive"), "Pass", "why Pass")
	staleReq.ExpectedUpdatedAt = first.UpdatedAt.Add(-time.Minute)
	if resp := putReportAnnotations(t, server, testID, "executive", staleReq); resp.Code != http.StatusConflict {
		t.Fatalf("stale unchanged PUT = %d, want 409 (%s)", resp.Code, resp.Body.String())
	}

	// An editor holding the first revision still saves a commentary change,
	// and that moves the revision.
	loaded := getReportAnnotations(t, server, testID, "executive")
	edit := resendWithVerdict(loaded, loaded.VerdictOverride, loaded.VerdictExplanation)
	edit.ExpectedUpdatedAt = first.UpdatedAt
	edit.ExecutiveNarrative = "Narrative, revised."
	edited := decodeReportAnnotationsPut(t, putReportAnnotations(t, server, testID, "executive", edit))
	if !edited.UpdatedAt.After(first.UpdatedAt) {
		t.Fatalf("commentary change kept revision %v (first %v)", edited.UpdatedAt, first.UpdatedAt)
	}
	if got := getReportAnnotations(t, server, testID, "executive"); got.ExecutiveNarrative != "Narrative, revised." || !got.UpdatedAt.Equal(edited.UpdatedAt) || got.VerdictOverride != "Pass" {
		t.Fatalf("after commentary change: %+v", got)
	}
}

// Generated text a read seeds into a cleared field (or an audience never
// saved) and that is sent back unedited is not a commentary change: a
// verdict set from it keeps the revision and the stored row.
func TestVerdictOnlySaveOfGeneratedTextKeepsCommentaryRevision(t *testing.T) {
	server, _ := narrativeRouteServer(t)
	query := "profile=engineer&population=transaction"

	// An audience never saved: no row is created, the revision stays zero.
	_, fresh, _ := getNarrative(t, server, query)
	if fresh.Title == "" || fresh.SectionComments["performance"] == "" || fresh.ExecutiveNarrative == "" {
		t.Fatalf("fixture defaults %+v", fresh)
	}
	saved := saveNarrative(t, server, "engineer", resendWithVerdict(fresh, "Pass", "fresh"))
	if !saved.UpdatedAt.IsZero() || saved.VerdictOverride != "Pass" {
		t.Fatalf("verdict on an unsaved audience = %+v", saved)
	}
	if stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer"); err != nil || stored != nil {
		t.Fatalf("verdict on an unsaved audience stored commentary %+v %v", stored, err)
	}

	// The analyst clears the title, the narrative and a starter comment, and
	// writes one comment of their own.
	_, loaded, _ := getNarrative(t, server, query)
	cleared := saveNarrative(t, server, "engineer", reportAnnotationsRequest{
		ExpectedUpdatedAt: loaded.UpdatedAt, ExpectedVerdictUpdatedAt: loaded.VerdictUpdatedAt,
		VerdictOverride: loaded.VerdictOverride, VerdictExplanation: loaded.VerdictExplanation,
		SectionComments: map[string]string{"performance": "", "overview": "Hand-written overview."},
	})
	if cleared.UpdatedAt.IsZero() {
		t.Fatal("commentary save kept the zero revision")
	}
	// A read seeds them again; the drawer sends them back with a verdict.
	_, seeded, _ := getNarrative(t, server, query)
	if seeded.Title == "" || seeded.ExecutiveNarrative == "" || seeded.SectionComments["performance"] == "" {
		t.Fatalf("read did not seed the cleared fields: %+v", seeded)
	}
	verdict := saveNarrative(t, server, "engineer", resendWithVerdict(seeded, "Fail", "seeded"))
	if !verdict.UpdatedAt.Equal(cleared.UpdatedAt) || verdict.VerdictOverride != "Fail" {
		t.Fatalf("verdict over seeded text moved the revision: %v (want %v) %+v", verdict.UpdatedAt, cleared.UpdatedAt, verdict)
	}
	stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer")
	if err != nil || stored.Title != "" || stored.ExecutiveNarrative != "" || stored.SectionComments["performance"] != "" || stored.SectionComments["overview"] != "Hand-written overview." || !stored.UpdatedAt.Equal(cleared.UpdatedAt) {
		t.Fatalf("stored commentary %+v %v", stored, err)
	}

	// The generated title sent back as new text is stored empty too.
	retitled := saveNarrative(t, server, "engineer", reportAnnotationsRequest{
		ExpectedUpdatedAt: cleared.UpdatedAt, Title: seeded.Title, ExecutiveNarrative: "Own narrative.", NarrativePopulation: "transaction",
		VerdictOverride: verdict.VerdictOverride, VerdictExplanation: verdict.VerdictExplanation, ExpectedVerdictUpdatedAt: verdict.VerdictUpdatedAt,
	})
	if retitled.Title != seeded.Title {
		t.Fatalf("response title %q, want the text sent", retitled.Title)
	}
	if stored, err := loadReportAnnotations(server.store, "narrative-run", "engineer"); err != nil || stored.Title != "" || stored.ExecutiveNarrative != "Own narrative." {
		t.Fatalf("stored after retitle %+v %v", stored, err)
	}
}
