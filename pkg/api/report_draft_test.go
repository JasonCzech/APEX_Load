package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

const reportDraftRoute = "/api/v1/tests/native/report/draft"

func sampleReportDraft() ReportDraftDefinition {
	return ReportDraftDefinition{Name: " Release review ", BaseProfile: "Engineer", Blocks: []ReportDraftBlock{
		{ID: "b1", Block: "card.timeline", Note: "Peak at minute 12.", View: json.RawMessage(`{ "graphs": ["p95"], "from": 1758369600000, "to": 1758369660000 }`)},
		{ID: "b2", Block: "section.verdict", Hidden: true},
	}}
}

func decodeReportDraftReply(t *testing.T, reply *httptest.ResponseRecorder) ReportDraftResponse {
	t.Helper()
	var body ReportDraftResponse
	if err := json.Unmarshal(reply.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %s: %v", reply.Body.String(), err)
	}
	return body
}

// TestReportDraftRoundTrip: a run starts with no draft; a saved draft comes
// back trimmed, with its views as sent, at revision 1, and the next save
// moves it to revision 2.
func TestReportDraftRoundTrip(t *testing.T) {
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	empty := timeslotRequest(t, server, http.MethodGet, reportDraftRoute, nil)
	if empty.Code != http.StatusOK || !strings.Contains(empty.Body.String(), `"definition":null`) || decodeReportDraftReply(t, empty).Revision != 0 {
		t.Fatalf("no draft: %d %s", empty.Code, empty.Body.String())
	}
	saved := timeslotRequest(t, server, http.MethodPut, reportDraftRoute, ReportDraftRequest{Definition: sampleReportDraft()})
	if saved.Code != http.StatusOK {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	got := decodeReportDraftReply(t, timeslotRequest(t, server, http.MethodGet, reportDraftRoute, nil))
	if got.Revision != 1 || got.Definition == nil || got.UpdatedAt == nil {
		t.Fatalf("draft = %+v", got)
	}
	if got.Definition.Name != "Release review" || got.Definition.BaseProfile != "engineer" || len(got.Definition.Blocks) != 2 {
		t.Fatalf("definition = %+v", got.Definition)
	}
	if string(got.Definition.Blocks[0].View) != `{"graphs":["p95"],"from":1758369600000,"to":1758369660000}` || !got.Definition.Blocks[1].Hidden {
		t.Fatalf("blocks = %+v", got.Definition.Blocks)
	}
	next := sampleReportDraft()
	next.Blocks = nil
	again := timeslotRequest(t, server, http.MethodPut, reportDraftRoute, ReportDraftRequest{Definition: next, ExpectedRevision: 1})
	if again.Code != http.StatusOK || decodeReportDraftReply(t, again).Revision != 2 || len(decodeReportDraftReply(t, again).Definition.Blocks) != 0 {
		t.Fatalf("an emptied draft: %d %s", again.Code, again.Body.String())
	}
	// Refused content: an unknown block, a view that is not an object, a
	// snapshot (unknown field), an unknown base profile, a missing run.
	for name, body := range map[string]any{
		"unknown block": ReportDraftRequest{Definition: ReportDraftDefinition{BaseProfile: "engineer", Blocks: []ReportDraftBlock{{ID: "b1", Block: "card.nope"}}}, ExpectedRevision: 2},
		"array view":    ReportDraftRequest{Definition: ReportDraftDefinition{BaseProfile: "engineer", Blocks: []ReportDraftBlock{{ID: "b1", Block: "card.timeline", View: json.RawMessage(`[1]`)}}}, ExpectedRevision: 2},
		"duplicate id":  ReportDraftRequest{Definition: ReportDraftDefinition{BaseProfile: "engineer", Blocks: []ReportDraftBlock{{ID: "b1", Block: "card.timeline"}, {ID: "b1", Block: "card.kpi_scorecard"}}}, ExpectedRevision: 2},
		"snapshot":      map[string]any{"definition": map[string]any{"base_profile": "engineer", "blocks": []any{}}, "expected_revision": 2, "snapshots": []any{}},
		"base profile":  ReportDraftRequest{Definition: ReportDraftDefinition{BaseProfile: "board"}, ExpectedRevision: 2},
	} {
		if reply := timeslotRequest(t, server, http.MethodPut, reportDraftRoute, body); reply.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, reply.Code, reply.Body.String())
		}
	}
	if reply := timeslotRequest(t, server, http.MethodPut, "/api/v1/tests/missing/report/draft", ReportDraftRequest{Definition: sampleReportDraft()}); reply.Code != http.StatusNotFound {
		t.Fatalf("missing run: %d", reply.Code)
	}
	huge := sampleReportDraft()
	huge.Blocks[0].View = json.RawMessage(`{"graphs":["` + strings.Repeat("x", maxReportDefinitionStoredBytes) + `"]}`)
	if reply := timeslotRequest(t, server, http.MethodPut, reportDraftRoute, ReportDraftRequest{Definition: huge, ExpectedRevision: 2}); reply.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("an oversized draft: %d", reply.Code)
	}
}

// TestReportDraftCompareAndSwapConflict: a save from a stale revision, or a
// first save when a draft already exists, is a conflict and changes nothing.
func TestReportDraftCompareAndSwapConflict(t *testing.T) {
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	if reply := timeslotRequest(t, server, http.MethodPut, reportDraftRoute, ReportDraftRequest{Definition: sampleReportDraft()}); reply.Code != http.StatusOK {
		t.Fatalf("first save: %d %s", reply.Code, reply.Body.String())
	}
	other := sampleReportDraft()
	other.Name = "Someone else's"
	for _, expected := range []int64{0, 2, 7} {
		reply := timeslotRequest(t, server, http.MethodPut, reportDraftRoute, ReportDraftRequest{Definition: other, ExpectedRevision: expected})
		if reply.Code != http.StatusConflict || !strings.Contains(reply.Body.String(), "changed elsewhere") {
			t.Fatalf("expected revision %d: %d %s", expected, reply.Code, reply.Body.String())
		}
	}
	if reply := timeslotRequest(t, server, http.MethodPut, reportDraftRoute, ReportDraftRequest{Definition: other, ExpectedRevision: -1}); reply.Code != http.StatusBadRequest {
		t.Fatalf("negative revision: %d", reply.Code)
	}
	got := decodeReportDraftReply(t, timeslotRequest(t, server, http.MethodGet, reportDraftRoute, nil))
	if got.Revision != 1 || got.Definition.Name != "Release review" {
		t.Fatalf("after conflicts = %+v", got)
	}
	// A write that raced past the revision check loses at the stored-text
	// compare-and-swap.
	raw, _, err := loadReportDraft(store, "native")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.CompareAndSwapRunReportAnnotations(storage.RunReportRecord{TestID: "native", Profile: reportDraftProfileKey, PayloadJSON: strings.Replace(raw, `"revision":1`, `"revision":2`, 1)}, raw); err != nil || !ok {
		t.Fatalf("concurrent writer: %v %v", ok, err)
	}
	if reply := timeslotRequest(t, server, http.MethodPut, reportDraftRoute, ReportDraftRequest{Definition: other, ExpectedRevision: 1}); reply.Code != http.StatusConflict {
		t.Fatalf("after a concurrent write: %d %s", reply.Code, reply.Body.String())
	}
}

// TestReportDraftKeyUnreachableThroughAnnotations: the annotation routes
// resolve "@draft" to the engineer profile, so they neither read nor write
// the draft.
func TestReportDraftKeyUnreachableThroughAnnotations(t *testing.T) {
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	if reply := timeslotRequest(t, server, http.MethodPut, reportDraftRoute, ReportDraftRequest{Definition: sampleReportDraft()}); reply.Code != http.StatusOK {
		t.Fatalf("save draft: %d", reply.Code)
	}
	before, _, err := loadReportDraft(store, "native")
	if err != nil || before == "" {
		t.Fatalf("draft = %q, %v", before, err)
	}
	if normalizeReportProfileID(reportDraftProfileKey) == reportDraftProfileKey {
		t.Fatal("normalizeReportProfileID yields the reserved draft key")
	}
	put := timeslotRequest(t, server, http.MethodPut, "/api/v1/tests/native/report/annotations?profile="+reportDraftProfileKey, map[string]any{"title": "Overwritten?", "section_comments": map[string]string{}})
	if put.Code != http.StatusOK || !strings.Contains(put.Body.String(), `"profile":"engineer"`) {
		t.Fatalf("annotations PUT: %d %s", put.Code, put.Body.String())
	}
	get := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/report/annotations?profile="+reportDraftProfileKey, nil)
	if get.Code != http.StatusOK || strings.Contains(get.Body.String(), "card.timeline") || !strings.Contains(get.Body.String(), "Overwritten?") {
		t.Fatalf("annotations GET: %d %s", get.Code, get.Body.String())
	}
	after, _, err := loadReportDraft(store, "native")
	if err != nil || after != before {
		t.Fatalf("the draft changed through the annotations route: %q -> %q (%v)", before, after, err)
	}
}

// TestReportDraftNotInDatasetExport: the run dataset carries the profiles'
// commentary, never the draft (open decision 10).
func TestReportDraftNotInDatasetExport(t *testing.T) {
	server, store := baselineTestServer(t)
	test := comparisonArchiveFixture(t, server, store, "native", 100, 100)
	if reply := timeslotRequest(t, server, http.MethodPut, reportDraftRoute, ReportDraftRequest{Definition: sampleReportDraft()}); reply.Code != http.StatusOK {
		t.Fatalf("save draft: %d", reply.Code)
	}
	if reply := timeslotRequest(t, server, http.MethodPut, "/api/v1/tests/native/report/annotations?profile=executive", map[string]any{"title": "Exec", "section_comments": map[string]string{}}); reply.Code != http.StatusOK {
		t.Fatalf("save annotations: %d %s", reply.Code, reply.Body.String())
	}
	envelope := server.buildRunDatasetEnvelope(context.Background(), test, server.runner.archives["native"], nil, "", false)
	if _, ok := envelope.ReportAnnotations["executive"]; !ok {
		t.Fatalf("the executive commentary is missing: %+v", envelope.ReportAnnotations)
	}
	encoded, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), reportDraftProfileKey) || strings.Contains(string(encoded), "Release review") {
		t.Fatalf("the dataset carries the draft: %s", encoded)
	}
}

// TestReportDraftRBAC: viewers of the run's project read the draft, its
// editors write it, and another project's editor does neither.
func TestReportDraftRBAC(t *testing.T) {
	for method, roles := range map[string][]string{
		http.MethodGet: {RoleViewer, RoleEditor, RoleProjectAdmin},
		http.MethodPut: {RoleEditor, RoleProjectAdmin},
	} {
		got, ok := accessRequirementFromRouteCatalog(method, "/api/v1/tests/{id}/report/draft")
		if !ok || got.ProjectLookup == nil || !reflect.DeepEqual(got.ProjectRoles, roles) {
			t.Fatalf("%s access = %+v (%v)", method, got, ok)
		}
		if _, ok := classifyRoute(method, "/api/v1/tests/{id}/report/draft"); !ok {
			t.Fatalf("%s is not classified", method)
		}
	}
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	enableTrustedHeaderAuth(t, server)
	call := func(method, user, roles string) int {
		var body *strings.Reader
		if method == http.MethodPut {
			payload, _ := json.Marshal(ReportDraftRequest{Definition: sampleReportDraft()})
			body = strings.NewReader(string(payload))
		} else {
			body = strings.NewReader("")
		}
		req := httptest.NewRequest(method, reportDraftRoute, body)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Auth-Request-User", user)
		req.Header.Set("X-APEXLoad-Project-Roles", roles)
		reply := httptest.NewRecorder()
		server.mux.ServeHTTP(reply, req)
		return reply.Code
	}
	if code := call(http.MethodGet, "draft-viewer", storage.DefaultProjectID+"="+RoleViewer); code != http.StatusOK {
		t.Fatalf("viewer GET: %d", code)
	}
	if code := call(http.MethodPut, "draft-viewer", storage.DefaultProjectID+"="+RoleViewer); code != http.StatusForbidden {
		t.Fatalf("viewer PUT: %d", code)
	}
	if code := call(http.MethodGet, "draft-other", "another-project="+RoleEditor); code != http.StatusForbidden {
		t.Fatalf("another project's editor GET: %d", code)
	}
	if code := call(http.MethodPut, "draft-editor", storage.DefaultProjectID+"="+RoleEditor); code != http.StatusOK {
		t.Fatalf("editor PUT: %d", code)
	}
}

func TestReportDraftHeaderUnitRoundTripAndValidation(t *testing.T) {
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)

	draft := sampleReportDraft()
	draft.HeaderUnit = "  Checkout Reliability  "
	draft.Blocks = append(draft.Blocks, ReportDraftBlock{
		ID:    "b3",
		Block: "card.kpi_scorecard",
		View:  json.RawMessage(`{"mode":"group"}`),
	})
	saved := timeslotRequest(t, server, http.MethodPut, reportDraftRoute, ReportDraftRequest{Definition: draft})
	if saved.Code != http.StatusOK {
		t.Fatalf("save header_unit draft: %d %s", saved.Code, saved.Body.String())
	}
	got := decodeReportDraftReply(t, timeslotRequest(t, server, http.MethodGet, reportDraftRoute, nil))
	if got.Definition == nil || got.Definition.HeaderUnit != "Checkout Reliability" {
		t.Fatalf("HeaderUnit = %+v, want %q", got.Definition, "Checkout Reliability")
	}
	if len(got.Definition.Blocks) != 3 || string(got.Definition.Blocks[2].View) != `{"mode":"group"}` {
		t.Fatalf("draft blocks = %+v", got.Definition.Blocks)
	}

	for name, badUnit := range map[string]string{
		"over 128 bytes": strings.Repeat("u", 129),
		"control char":   "Checkout\nTeam",
	} {
		bad := sampleReportDraft()
		bad.HeaderUnit = badUnit
		reply := timeslotRequest(t, server, http.MethodPut, reportDraftRoute, ReportDraftRequest{Definition: bad, ExpectedRevision: got.Revision})
		if reply.Code != http.StatusBadRequest {
			t.Errorf("%s: got status %d, want 400 (%s)", name, reply.Code, reply.Body.String())
		}
	}
}
