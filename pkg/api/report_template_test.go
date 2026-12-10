package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

const reportTemplatesRoute = "/api/v1/reports/definitions?project_id=" + storage.DefaultProjectID

func sampleReportTemplate(name string) ReportDefinition {
	return ReportDefinition{Name: name, BaseProfile: "engineer", Blocks: []ReportBlockRef{
		{ID: "b1", Block: "section.verdict"},
		{ID: "b2", Block: "section.errors", Title: "Errors seen", Note: "Watch the 503s."},
		{ID: "b3", Block: "card.timeline", View: &ReportBlockView{Window: &ReportViewWindow{Mode: "steady"}}},
	}}
}

func decodeReportTemplate(t *testing.T, reply *httptest.ResponseRecorder) ReportTemplate {
	t.Helper()
	var template ReportTemplate
	if err := json.Unmarshal(reply.Body.Bytes(), &template); err != nil {
		t.Fatalf("decode %s: %v", reply.Body.String(), err)
	}
	return template
}

func templateRoute(id string, query string) string {
	return "/api/v1/reports/definitions/" + id + "?project_id=" + storage.DefaultProjectID + query
}

// TestReportDefinitionCRUD: create, list, update at the revision, refuse a
// stale update, a duplicate name and a client id, and delete at the revision.
func TestReportDefinitionCRUD(t *testing.T) {
	server, _ := baselineTestServer(t)
	created := timeslotRequest(t, server, http.MethodPost, reportTemplatesRoute, sampleReportTemplate(" Release review "))
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	template := decodeReportTemplate(t, created)
	if template.Revision != 1 || template.ProjectID != storage.DefaultProjectID || template.Definition.Name != "Release review" || template.Definition.ID == "" || len(template.Definition.Blocks) != 3 {
		t.Fatalf("created = %+v", template)
	}
	var list ReportDefinitionsResponse
	if err := json.Unmarshal(timeslotRequest(t, server, http.MethodGet, reportTemplatesRoute, nil).Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(list.Definitions, builtinReportDefinitions()) || len(list.Templates) != 1 || list.TemplateLimit != storage.MaxReportDefinitionsPerProject {
		t.Fatalf("list = %+v", list)
	}
	if !reflect.DeepEqual(list.Templates[0].Definition, template.Definition) {
		t.Fatalf("listed %+v, created %+v", list.Templates[0].Definition, template.Definition)
	}
	if reply := timeslotRequest(t, server, http.MethodPost, reportTemplatesRoute, sampleReportTemplate("Release review")); reply.Code != http.StatusConflict {
		t.Fatalf("duplicate name: %d %s", reply.Code, reply.Body.String())
	}
	withID := sampleReportTemplate("Mine")
	withID.ID = "my-own-id"
	if reply := timeslotRequest(t, server, http.MethodPost, reportTemplatesRoute, withID); reply.Code != http.StatusBadRequest {
		t.Fatalf("client id: %d", reply.Code)
	}
	if reply := timeslotRequest(t, server, http.MethodPost, reportTemplatesRoute, map[string]any{"name": "X", "base_profile": "engineer", "blocks": []any{map[string]any{"id": "b1", "block": "section.verdict"}}, "snapshots": []any{}}); reply.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: %d", reply.Code)
	}
	edit := sampleReportTemplate("Release review v2")
	edit.Blocks = edit.Blocks[:2]
	updated := timeslotRequest(t, server, http.MethodPut, templateRoute(template.Definition.ID, ""), ReportTemplateUpdateRequest{Definition: edit, ExpectedRevision: 1})
	if updated.Code != http.StatusOK {
		t.Fatalf("update: %d %s", updated.Code, updated.Body.String())
	}
	if got := decodeReportTemplate(t, updated); got.Revision != 2 || got.Definition.Name != "Release review v2" || len(got.Definition.Blocks) != 2 || got.Definition.ID != template.Definition.ID || !got.CreatedAt.Equal(template.CreatedAt) {
		t.Fatalf("updated = %+v (created %v)", got, template.CreatedAt)
	}
	if reply := timeslotRequest(t, server, http.MethodPut, templateRoute(template.Definition.ID, ""), ReportTemplateUpdateRequest{Definition: edit, ExpectedRevision: 1}); reply.Code != http.StatusConflict {
		t.Fatalf("stale update: %d", reply.Code)
	}
	if reply := timeslotRequest(t, server, http.MethodPut, templateRoute(template.Definition.ID, ""), ReportTemplateUpdateRequest{Definition: edit}); reply.Code != http.StatusBadRequest {
		t.Fatalf("update without a revision: %d", reply.Code)
	}
	if reply := timeslotRequest(t, server, http.MethodDelete, templateRoute(template.Definition.ID, "&revision=1"), nil); reply.Code != http.StatusConflict {
		t.Fatalf("stale delete: %d", reply.Code)
	}
	if reply := timeslotRequest(t, server, http.MethodDelete, templateRoute(template.Definition.ID, ""), nil); reply.Code != http.StatusBadRequest {
		t.Fatalf("delete without a revision: %d", reply.Code)
	}
	if reply := timeslotRequest(t, server, http.MethodDelete, templateRoute(template.Definition.ID, "&revision=2"), nil); reply.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", reply.Code, reply.Body.String())
	}
	if reply := timeslotRequest(t, server, http.MethodDelete, templateRoute(template.Definition.ID, "&revision=2"), nil); reply.Code != http.StatusNotFound {
		t.Fatalf("delete again: %d", reply.Code)
	}
}

// TestReportDefinitionRendersOnReportRoutesAndCompose: definition=<id>
// renders a template of the run's project on the GET report routes and on
// compose, as the same definition sent inline does.
func TestReportDefinitionRendersOnReportRoutesAndCompose(t *testing.T) {
	pinReportGeneratedAt(t)
	disableChromiumForTest(t)
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	created := timeslotRequest(t, server, http.MethodPost, reportTemplatesRoute, sampleReportTemplate("Release review"))
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	template := decodeReportTemplate(t, created)
	html := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/report?definition="+template.Definition.ID, nil)
	if html.Code != http.StatusOK || !strings.Contains(html.Body.String(), "Errors seen") || !strings.Contains(html.Body.String(), "Watch the 503s.") {
		t.Fatalf("GET report: %d", html.Code)
	}
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/report?format=csv&definition="+template.Definition.ID, nil); reply.Code != http.StatusOK || !strings.Contains(reply.Body.String(), "Watch the 503s.") {
		t.Fatalf("GET archive csv: %d %s", reply.Code, reply.Body.String())
	}
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/report?profile=audit&definition="+template.Definition.ID, nil); reply.Code != http.StatusBadRequest {
		t.Fatalf("definition and profile disagree: %d", reply.Code)
	}
	viaID := composeHTTP(t, server, "/api/v1/tests/native/report/compose", composeRequestBody(t, ComposeRequest{Definition: ReportDefinition{ID: template.Definition.ID}}), nil)
	inline := template.Definition
	inline.ID = ""
	viaInline := composeHTTP(t, server, "/api/v1/tests/native/report/compose", composeRequestBody(t, ComposeRequest{Definition: inline}), nil)
	if viaID.Code != http.StatusOK || viaInline.Code != http.StatusOK || viaID.Body.String() != viaInline.Body.String() {
		t.Fatalf("compose by id %d / inline %d %s", viaID.Code, viaInline.Code, viaID.Body.String())
	}
	sameBlocks := composeHTTP(t, server, "/api/v1/tests/native/report/compose", composeRequestBody(t, ComposeRequest{Definition: template.Definition}), nil)
	if sameBlocks.Code != http.StatusOK {
		t.Fatalf("compose by id with the template's blocks: %d %s", sameBlocks.Code, sameBlocks.Body.String())
	}
	changed := template.Definition
	changed.Blocks = changed.Blocks[:1]
	if reply := composeHTTP(t, server, "/api/v1/tests/native/report/compose", composeRequestBody(t, ComposeRequest{Definition: changed}), nil); reply.Code != http.StatusBadRequest || !strings.Contains(reply.Body.String(), "differs") {
		t.Fatalf("compose by id with other blocks: %d %s", reply.Code, reply.Body.String())
	}
}

// TestReportDefinitionCrossProjectIsNotFound: another project's template is
// not found — on the report routes, on compose and on writes — never 403.
func TestReportDefinitionCrossProjectIsNotFound(t *testing.T) {
	pinReportGeneratedAt(t)
	disableChromiumForTest(t)
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: "other", Name: "Other", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	created := timeslotRequest(t, server, http.MethodPost, "/api/v1/reports/definitions?project_id=other", sampleReportTemplate("Theirs"))
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	id := decodeReportTemplate(t, created).Definition.ID
	for name, reply := range map[string]*httptest.ResponseRecorder{
		"GET report":   timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/report?definition="+id, nil),
		"GET archive":  timeslotRequest(t, server, http.MethodGet, "/api/v1/tests/native/archive/report?format=csv&definition="+id, nil),
		"compose":      composeHTTP(t, server, "/api/v1/tests/native/report/compose", composeRequestBody(t, ComposeRequest{Definition: ReportDefinition{ID: id}}), nil),
		"unknown id":   composeHTTP(t, server, "/api/v1/tests/native/report/compose", composeRequestBody(t, ComposeRequest{Definition: ReportDefinition{ID: "tmpl-1"}}), nil),
		"PUT":          timeslotRequest(t, server, http.MethodPut, templateRoute(id, ""), ReportTemplateUpdateRequest{Definition: sampleReportTemplate("Mine now"), ExpectedRevision: 1}),
		"DELETE":       timeslotRequest(t, server, http.MethodDelete, templateRoute(id, "&revision=1"), nil),
		"unknown PUT":  timeslotRequest(t, server, http.MethodPut, templateRoute("no-such-template", ""), ReportTemplateUpdateRequest{Definition: sampleReportTemplate("X"), ExpectedRevision: 1}),
		"other's list": timeslotRequest(t, server, http.MethodGet, reportTemplatesRoute, nil),
	} {
		if name == "other's list" {
			if strings.Contains(reply.Body.String(), "Theirs") {
				t.Errorf("the default project lists another project's template")
			}
			continue
		}
		if reply.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s", name, reply.Code, reply.Body.String())
		}
	}
	if row, err := store.GetReportDefinition(id); err != nil || row.Revision != 1 || row.Name != "Theirs" {
		t.Fatalf("the other project's template changed: %+v %v", row, err)
	}
}

// TestBuiltinReportDefinitionsAreReadOnly: a write to a built-in id is 403.
func TestBuiltinReportDefinitionsAreReadOnly(t *testing.T) {
	server, _ := baselineTestServer(t)
	for _, reply := range []*httptest.ResponseRecorder{
		timeslotRequest(t, server, http.MethodPut, templateRoute("builtin:engineer", ""), ReportTemplateUpdateRequest{Definition: sampleReportTemplate("Mine"), ExpectedRevision: 1}),
		timeslotRequest(t, server, http.MethodDelete, templateRoute("builtin:executive", "&revision=1"), nil),
		timeslotRequest(t, server, http.MethodPost, reportTemplatesRoute, func() ReportDefinition { def := sampleReportTemplate("Mine"); def.ID = "builtin:audit"; return def }()),
	} {
		if reply.Code != http.StatusForbidden {
			t.Errorf("status %d %s", reply.Code, reply.Body.String())
		}
	}
}

// TestTemplateRejectsAbsoluteWindow: a template keeps relative windows only
// (open decision 2); a draft keeps an absolute one.
func TestTemplateRejectsAbsoluteWindow(t *testing.T) {
	server, _ := baselineTestServer(t)
	def := sampleReportTemplate("Zoomed")
	def.Blocks[2].View = &ReportBlockView{Window: &ReportViewWindow{Mode: "absolute", FromMs: 1000, ToMs: 5000}}
	reply := timeslotRequest(t, server, http.MethodPost, reportTemplatesRoute, def)
	if reply.Code != http.StatusBadRequest || !strings.Contains(reply.Body.String(), "relative windows only") {
		t.Fatalf("create: %d %s", reply.Code, reply.Body.String())
	}
	def.Blocks[2].View.Window = &ReportViewWindow{Mode: "full"}
	created := timeslotRequest(t, server, http.MethodPost, reportTemplatesRoute, def)
	if created.Code != http.StatusCreated {
		t.Fatalf("full window: %d %s", created.Code, created.Body.String())
	}
	template := decodeReportTemplate(t, created)
	def.Blocks[2].View.Window = &ReportViewWindow{Mode: "absolute", FromMs: 1000, ToMs: 5000}
	if reply := timeslotRequest(t, server, http.MethodPut, templateRoute(template.Definition.ID, ""), ReportTemplateUpdateRequest{Definition: def, ExpectedRevision: template.Revision}); reply.Code != http.StatusBadRequest {
		t.Fatalf("update to an absolute window: %d", reply.Code)
	}
}

// TestReportDefinitionWriteRequiresEditor: template writes need the editor
// role in the query's project; a viewer may list.
func TestReportDefinitionWriteRequiresEditor(t *testing.T) {
	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/reports/definitions"},
		{http.MethodPut, "/api/v1/reports/definitions/{id}"},
		{http.MethodDelete, "/api/v1/reports/definitions/{id}"},
	} {
		got, ok := accessRequirementFromRouteCatalog(route.method, route.path)
		if !ok || got.ProjectLookup == nil || !reflect.DeepEqual(got.ProjectRoles, []string{RoleEditor, RoleProjectAdmin}) || got.MaxBodyBytes != maxReportDefinitionStoredBytes {
			t.Fatalf("%s %s access = %+v (%v)", route.method, route.path, got, ok)
		}
		if _, ok := classifyRoute(route.method, route.path); !ok {
			t.Fatalf("%s %s is not classified", route.method, route.path)
		}
	}
	server, _ := baselineTestServer(t)
	enableTrustedHeaderAuth(t, server)
	call := func(method, path, user, roles string, body any) *httptest.ResponseRecorder {
		payload := ""
		if body != nil {
			encoded, _ := json.Marshal(body)
			payload = string(encoded)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Auth-Request-User", user)
		req.Header.Set("X-APEXLoad-Project-Roles", roles)
		reply := httptest.NewRecorder()
		server.mux.ServeHTTP(reply, req)
		return reply
	}
	viewer := storage.DefaultProjectID + "=" + RoleViewer
	editor := storage.DefaultProjectID + "=" + RoleEditor
	if reply := call(http.MethodPost, reportTemplatesRoute, "tmpl-viewer", viewer, sampleReportTemplate("V")); reply.Code != http.StatusForbidden {
		t.Fatalf("viewer POST: %d", reply.Code)
	}
	created := call(http.MethodPost, reportTemplatesRoute, "tmpl-editor", editor, sampleReportTemplate("E"))
	if created.Code != http.StatusCreated {
		t.Fatalf("editor POST: %d %s", created.Code, created.Body.String())
	}
	template := decodeReportTemplate(t, created)
	if template.Owner != "tmpl-editor" {
		t.Fatalf("owner = %q", template.Owner)
	}
	if reply := call(http.MethodGet, reportTemplatesRoute, "tmpl-viewer", viewer, nil); reply.Code != http.StatusOK || !strings.Contains(reply.Body.String(), template.Definition.ID) {
		t.Fatalf("viewer list: %d", reply.Code)
	}
	if reply := call(http.MethodPut, templateRoute(template.Definition.ID, ""), "tmpl-viewer", viewer, ReportTemplateUpdateRequest{Definition: sampleReportTemplate("V"), ExpectedRevision: 1}); reply.Code != http.StatusForbidden {
		t.Fatalf("viewer PUT: %d", reply.Code)
	}
	if reply := call(http.MethodDelete, templateRoute(template.Definition.ID, "&revision="+strconv.FormatInt(template.Revision, 10)), "tmpl-viewer", viewer, nil); reply.Code != http.StatusForbidden {
		t.Fatalf("viewer DELETE: %d", reply.Code)
	}
	if reply := call(http.MethodPost, "/api/v1/reports/definitions?project_id=another-project", "tmpl-editor", editor, sampleReportTemplate("X")); reply.Code != http.StatusForbidden {
		t.Fatalf("editor of another project: %d", reply.Code)
	}
}
