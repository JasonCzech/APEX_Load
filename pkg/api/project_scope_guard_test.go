package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func projectScopeGuardServer(t *testing.T) (*Server, *storage.SQLiteStore) {
	t.Helper()
	store := phase1Store(t)
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: "proj-a", Name: "proj-a", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	enableTrustedHeaderAuth(t, server)
	return server, store
}

func serveProjectScopeGuardRequest(server *Server, method, target string, body any, headers map[string]string) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body != nil {
		payload, _ := json.Marshal(body)
		reader = bytes.NewReader(payload)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	return resp
}

var (
	projectScopeGuardGlobalHeaders = map[string]string{"X-Auth-Request-User": "global-admin", "X-APEXLoad-Roles": RoleSystemAdmin}
	projectScopeGuardScopedHeaders = map[string]string{"X-Auth-Request-User": "scoped-admin", "X-APEXLoad-Project-Roles": "proj-a=" + RoleProjectAdmin}
)

// A client-sent project_id=* is never the internal "every project" scope:
// every list route refuses it with 400, for a global principal (whose reads
// skip the per-route project lookup) and for a project-scoped one alike.
func TestListRoutesRejectAllProjectsSentinelProjectID(t *testing.T) {
	server, _ := projectScopeGuardServer(t)
	routes := []string{
		"/api/v1/data-pools",
		"/api/v1/run-calendar",
		"/api/v1/monitoring/dashboards/graphs",
		"/api/v1/ai/review-queue",
		"/api/v1/execution-plans",
		"/api/v1/object-repositories",
		"/api/v1/correlation-rulesets",
		"/api/v1/capacity/timeslots",
		"/api/v1/monitoring/collectors",
		"/api/v1/system/usage/snapshots",
		"/api/v1/integrations/github/sync-jobs",
	}
	for _, principal := range []struct {
		name    string
		headers map[string]string
	}{{"global", projectScopeGuardGlobalHeaders}, {"project_scoped", projectScopeGuardScopedHeaders}} {
		for _, route := range routes {
			for _, value := range []string{"*", "%20*%20"} {
				resp := serveProjectScopeGuardRequest(server, http.MethodGet, route+"?project_id="+value, nil, principal.headers)
				if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), `project_id \"*\" is not a project id`) {
					t.Fatalf("%s GET %s?project_id=%s = %d %s, want 400 sentinel refusal", principal.name, route, value, resp.Code, resp.Body.String())
				}
			}
		}
	}
	// An absent filter and a real project still reach the handler.
	if resp := serveProjectScopeGuardRequest(server, http.MethodGet, "/api/v1/data-pools", nil, projectScopeGuardGlobalHeaders); resp.Code != http.StatusOK {
		t.Fatalf("global GET /api/v1/data-pools = %d %s, want 200", resp.Code, resp.Body.String())
	}
	if resp := serveProjectScopeGuardRequest(server, http.MethodGet, "/api/v1/execution-plans?project_id=proj-a", nil, projectScopeGuardScopedHeaders); resp.Code != http.StatusOK {
		t.Fatalf("scoped GET /api/v1/execution-plans?project_id=proj-a = %d %s, want 200", resp.Code, resp.Body.String())
	}
}

// The per-route project lookup refuses the sentinel too, so a body or path
// resolver cannot hand it to a project-scoped principal's authorization.
func TestResolveRequirementProjectRejectsAllProjectsSentinel(t *testing.T) {
	requirement := accessRequirement{ProjectLookup: func(*http.Request, storage.Store) (string, int, string) { return " * ", 0, "" }}
	resp := httptest.NewRecorder()
	if _, resolved, ok := resolveRequirementProject(resp, httptest.NewRequest(http.MethodPost, "/", nil), nil, requirement); ok || resolved {
		t.Fatalf("resolveRequirementProject accepted the sentinel: resolved=%v ok=%v", resolved, ok)
	}
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("sentinel lookup status = %d, want 400", resp.Code)
	}
}

func TestStorageListProjectScopeFailsClosedOnClientSentinel(t *testing.T) {
	if got := storageListProjectScope(" * "); got != "" {
		t.Fatalf("storageListProjectScope(client *) = %q, want the empty id storage refuses", got)
	}
}

// Create handlers for tables whose project_id has no foreign key refuse the
// sentinel and (where they check existence) an unknown project, so neither
// can be stored and later read back as "every project".
func TestCreateHandlersRejectUnstorableProjectIDs(t *testing.T) {
	server, store := projectScopeGuardServer(t)
	start := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Minute)
	timeslot := func(projectID string) map[string]any {
		return map[string]any{"project_id": projectID, "start_at": start, "end_at": start.Add(time.Hour), "timezone": "UTC"}
	}
	cases := []struct {
		name         string
		method, path string
		body         func(projectID string) map[string]any
		checksExists bool
	}{
		{"capacity_reservation", http.MethodPost, "/api/v1/capacity/timeslots", timeslot, true},
		{"capacity_availability", http.MethodPost, "/api/v1/capacity/timeslots/availability", timeslot, false},
		{"monitoring_collector", http.MethodPost, "/api/v1/monitoring/collectors", func(p string) map[string]any { return map[string]any{"project_id": p, "name": "c"} }, true},
		{"execution_plan", http.MethodPost, "/api/v1/execution-plans", func(p string) map[string]any { return map[string]any{"project_id": p, "name": "plan"} }, false},
		{"reusable_block", http.MethodPost, "/api/v1/scripts/authoring/components", func(p string) map[string]any { return map[string]any{"project_id": p, "name": "block"} }, false},
		{"object_repository", http.MethodPost, "/api/v1/object-repositories", func(p string) map[string]any { return map[string]any{"project_id": p, "name": "repo"} }, false},
		{"correlation_ruleset", http.MethodPost, "/api/v1/correlation-rulesets", func(p string) map[string]any { return map[string]any{"project_id": p, "name": "rules"} }, false},
		{"data_pool", http.MethodPost, "/api/v1/data-pools", func(p string) map[string]any { return map[string]any{"project_id": p, "name": "pool"} }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := serveProjectScopeGuardRequest(server, tc.method, tc.path, tc.body("*"), projectScopeGuardGlobalHeaders)
			if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), `project_id \"*\" is not a project id`) {
				t.Fatalf("%s %s project_id=* = %d %s, want 400 sentinel refusal", tc.method, tc.path, resp.Code, resp.Body.String())
			}
			if tc.checksExists {
				resp := serveProjectScopeGuardRequest(server, tc.method, tc.path, tc.body("no-such-project"), projectScopeGuardGlobalHeaders)
				if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "not found") {
					t.Fatalf("%s %s unknown project = %d %s, want 400 project not found", tc.method, tc.path, resp.Code, resp.Body.String())
				}
			}
		})
	}
	reservations, err := store.ListCapacityReservations(storage.AllProjects, 0, 0)
	if err != nil || len(reservations) != 0 {
		t.Fatalf("stored reservations = %#v, %v; want none", reservations, err)
	}
	collectors, err := store.ListMonitoringCollectors(storage.AllProjects, 0, 0)
	if err != nil || len(collectors) != 0 {
		t.Fatalf("stored collectors = %#v, %v; want none", collectors, err)
	}
	// A real project is still accepted.
	if resp := serveProjectScopeGuardRequest(server, http.MethodPost, "/api/v1/capacity/timeslots", timeslot("proj-a"), projectScopeGuardGlobalHeaders); resp.Code != http.StatusCreated {
		t.Fatalf("create timeslot in proj-a = %d %s, want 201", resp.Code, resp.Body.String())
	}
}
