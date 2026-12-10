package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/config"
	"github.com/jasonczech/apexload/pkg/storage"
)

func newDatabaseBrowserTestServer(t *testing.T) (*Server, *storage.SQLiteStore) {
	t.Helper()
	t.Setenv(config.EnvDatabaseBrowserEnabled, "true")
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "browse.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	now := time.Now().UTC()
	if err := store.SaveProjectSecretCipher(&storage.ProjectSecretCipher{
		ProjectID: storage.DefaultProjectID, SecretName: "DB_PASSWORD", Provider: "local",
		Ciphertext: "CIPHER-must-not-leak", WrappedKeyJSON: `{"wrapped":"KEY-must-not-leak"}`,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return &Server{store: store}, store
}

func databaseBrowserRequest(path string, resolution authResolution) *http.Request {
	request := httptest.NewRequest(http.MethodGet, path, nil)
	return withAuthenticatedContext(request, resolution)
}

func databaseBrowserAdmin() authResolution {
	return authResolution{User: &AuthenticatedUser{Subject: "admin@example.test", GlobalRoles: map[string]struct{}{RoleSystemAdmin: {}}}}
}

// serveDatabaseBrowser dispatches like the mux does, so path values are set.
func serveDatabaseBrowser(server *Server, request *http.Request) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	for _, route := range databaseBrowserAPIRouteCatalog.Routes {
		mux.Handle(route.Method+" "+route.Path, route.Handler(server))
	}
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	return response
}

func TestDatabaseBrowserRoutesAreSystemAdminOnly(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "access.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	admin := databaseBrowserAdmin()
	viewer := authResolution{User: &AuthenticatedUser{Subject: "viewer", GlobalRoles: map[string]struct{}{RoleViewer: {}, RoleEditor: {}, RoleProjectAdmin: {}}}}
	for _, path := range []string{
		"/api/v1/system/database/capabilities",
		"/api/v1/system/database/tables",
		"/api/v1/system/database/tables/tests/rows",
		"/api/v1/system/database/tables/tests/rows/abc",
		"/api/v1/system/database/tables/tests/export.csv",
	} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		requirement, ok := accessRequirementForRequest(request)
		if !ok {
			t.Fatalf("%s has no access requirement", path)
		}
		if len(requirement.GlobalRoles) != 1 || requirement.GlobalRoles[0] != RoleSystemAdmin || len(requirement.ProjectRoles) != 0 || len(requirement.DomainRoles) != 0 {
			t.Errorf("%s requirement = %+v, want system_admin only", path, requirement)
		}
		if authorizeAccessRequirement(httptest.NewRecorder(), request, store, viewer, requirement) {
			t.Errorf("%s admitted a non-admin", path)
		}
		if !authorizeAccessRequirement(httptest.NewRecorder(), request, store, admin, requirement) {
			t.Errorf("%s refused a system admin", path)
		}
		if !requirement.RefuseServiceAccounts || !strings.Contains(renderAccessRoles(requirement), "service accounts refused") {
			t.Errorf("%s does not refuse service accounts at the middleware", path)
		}
		if scope := requiredServiceAccountScope(request); scope == "system:read" {
			t.Errorf("%s falls back to the system:read service-account scope", path)
		}
	}
}

func TestDatabaseBrowserSwitch(t *testing.T) {
	server, _ := newDatabaseBrowserTestServer(t)
	for _, tc := range []struct {
		env     string
		desktop bool
		want    bool
	}{
		{"", false, false}, {"false", false, false}, {"true", false, true},
		{"", true, true}, {"false", true, false},
	} {
		t.Setenv(config.EnvDatabaseBrowserEnabled, tc.env)
		server.desktopMode = tc.desktop
		response := serveDatabaseBrowser(server, databaseBrowserRequest("/api/v1/system/database/capabilities", databaseBrowserAdmin()))
		var caps DatabaseBrowserCapabilities
		if err := json.Unmarshal(response.Body.Bytes(), &caps); err != nil || response.Code != http.StatusOK {
			t.Fatalf("capabilities = %d %s", response.Code, response.Body.String())
		}
		if caps.Enabled != tc.want || !caps.ReadOnly || (caps.Enabled == (caps.DisabledReason != "")) {
			t.Errorf("env %q desktop %v: capabilities = %+v", tc.env, tc.desktop, caps)
		}
		if caps.Enabled && (caps.Backend != "sqlite" || caps.SchemaVersion == 0 || caps.AppliedSchemaVersion != caps.SchemaVersion) {
			t.Errorf("enabled capabilities = %+v", caps)
		}
		rows := serveDatabaseBrowser(server, databaseBrowserRequest("/api/v1/system/database/tables/project_secrets/rows", databaseBrowserAdmin()))
		if tc.want != (rows.Code == http.StatusOK) || !tc.want && rows.Code != http.StatusNotFound {
			t.Errorf("env %q desktop %v: rows = %d %s", tc.env, tc.desktop, rows.Code, rows.Body.String())
		}
	}
}

// The capabilities carry the drift the store recorded at its start (WP3.3),
// whether or not the browser is on; a fresh database has none.
func TestDatabaseBrowserCapabilitiesReportSchemaDrift(t *testing.T) {
	path := filepath.Join(t.TempDir(), "drift.db")
	store, err := storage.NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	read := func(server *Server) DatabaseBrowserCapabilities {
		t.Helper()
		response := serveDatabaseBrowser(server, databaseBrowserRequest("/api/v1/system/database/capabilities", databaseBrowserAdmin()))
		var caps DatabaseBrowserCapabilities
		if err := json.Unmarshal(response.Body.Bytes(), &caps); err != nil || response.Code != http.StatusOK {
			t.Fatalf("capabilities = %d %s", response.Code, response.Body.String())
		}
		return caps
	}
	if caps := read(&Server{store: store}); len(caps.Drift) != 0 {
		t.Fatalf("fresh database drift = %+v", caps.Drift)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	// Drop an index outside the store, then start again.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP INDEX idx_tests_status_start_time`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	reopened, err := storage.NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	for _, enabled := range []string{"true", "false"} {
		t.Setenv(config.EnvDatabaseBrowserEnabled, enabled)
		caps := read(&Server{store: reopened})
		if len(caps.Drift) != 1 || caps.Drift[0].Name != "idx_tests_status_start_time" || caps.Drift[0].Problem != "missing" || !caps.Drift[0].Repairable {
			t.Fatalf("browser enabled=%s: drift = %+v", enabled, caps.Drift)
		}
	}
}

func TestDatabaseBrowserRefusesServiceAccounts(t *testing.T) {
	server, _ := newDatabaseBrowserTestServer(t)
	account := authResolution{ServiceAccount: &AuthenticatedServiceAccount{ID: "svc", Name: "CI", Scopes: []string{"*"}}}
	for _, path := range []string{"/api/v1/system/database/capabilities", "/api/v1/system/database/tables", "/api/v1/system/database/tables/project_secrets/rows"} {
		if response := serveDatabaseBrowser(server, databaseBrowserRequest(path, account)); response.Code != http.StatusForbidden {
			t.Errorf("%s with a service account = %d %s", path, response.Code, response.Body.String())
		}
	}
	// The dev auth mode resolves no account, but a service account's key is
	// still refused; a bearer token that is not one is not.
	store := server.store.(*storage.SQLiteStore)
	now := time.Now().UTC()
	if err := store.SaveServiceAccount(&storage.ServiceAccount{ID: "svc-key", Name: "CI key", KeyHash: hashAPIKey("apexload_some_key"), Active: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for header, want := range map[string]int{"X-APEXLoad-API-Key": http.StatusForbidden, "Authorization": http.StatusForbidden} {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/system/database/tables", nil)
		value := "apexload_some_key"
		if header == "Authorization" {
			value = "Bearer " + value
		}
		request.Header.Set(header, value)
		if response := serveDatabaseBrowser(server, request); response.Code != want {
			t.Errorf("%s key without a resolved account = %d", header, response.Code)
		}
	}
	other := httptest.NewRequest(http.MethodGet, "/api/v1/system/database/tables", nil)
	other.Header.Set("Authorization", "Bearer not-a-service-account")
	if response := serveDatabaseBrowser(server, other); response.Code != http.StatusOK {
		t.Errorf("unrelated bearer token = %d", response.Code)
	}
}

func TestDatabaseBrowserRowsAreRedactedAndAudited(t *testing.T) {
	server, store := newDatabaseBrowserTestServer(t)
	admin := databaseBrowserAdmin()
	tables := serveDatabaseBrowser(server, databaseBrowserRequest("/api/v1/system/database/tables", admin))
	if tables.Code != http.StatusOK || !strings.Contains(tables.Body.String(), `"name":"project_secrets"`) {
		t.Fatalf("tables = %d %.300s", tables.Code, tables.Body.String())
	}
	path := "/api/v1/system/database/tables/project_secrets/rows?filter_column=project_id&filter_value=" + storage.DefaultProjectID
	for range 2 {
		response := serveDatabaseBrowser(server, databaseBrowserRequest(path, admin))
		body := response.Body.String()
		if response.Code != http.StatusOK || !strings.Contains(body, "DB_PASSWORD") {
			t.Fatalf("rows = %d %s", response.Code, body)
		}
		if strings.Contains(body, "must-not-leak") || !strings.Contains(body, `"redacted":true`) {
			t.Fatalf("rows response leaked or did not mark redaction: %s", body)
		}
		var page storage.BrowseRowsPage
		if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || len(page.Rows) != 1 {
			t.Fatalf("decode rows: %v %s", err, body)
		}
		detail := serveDatabaseBrowser(server, databaseBrowserRequest("/api/v1/system/database/tables/project_secrets/rows/"+page.Rows[0].Key, admin))
		if detail.Code != http.StatusOK || strings.Contains(detail.Body.String(), "must-not-leak") {
			t.Fatalf("row detail = %d %s", detail.Code, detail.Body.String())
		}
	}
	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: auditActionDatabaseBrowse, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	// Two page views and two row views fold into one event each.
	if len(events) != 2 {
		t.Fatalf("audit events = %d, want one per view kind", len(events))
	}
	for _, event := range events {
		if event.ResourceType != "database_table" || event.ResourceID != "project_secrets" || event.ActorSubject != "admin@example.test" {
			t.Errorf("audit event = %+v", event)
		}
		if encoded, _ := json.Marshal(event.Details); strings.Contains(string(encoded), storage.DefaultProjectID) {
			t.Errorf("audit details record the filter value: %s", encoded)
		}
	}
}

func TestDatabaseBrowserRejectsBadRequests(t *testing.T) {
	server, _ := newDatabaseBrowserTestServer(t)
	admin := databaseBrowserAdmin()
	for path, want := range map[string]int{
		"/api/v1/system/database/tables/nope/rows":                                                                http.StatusNotFound,
		"/api/v1/system/database/tables/sqlite_master/rows":                                                       http.StatusNotFound,
		"/api/v1/system/database/tables/project_secrets/rows?filter_column=provider":                              http.StatusBadRequest,
		"/api/v1/system/database/tables/project_secrets/rows?filter_value=x":                                      http.StatusBadRequest,
		"/api/v1/system/database/tables/project_secrets/rows?limit=0":                                             http.StatusBadRequest,
		"/api/v1/system/database/tables/project_secrets/rows?limit=201":                                           http.StatusBadRequest,
		"/api/v1/system/database/tables/project_secrets/rows?order=sideways":                                      http.StatusBadRequest,
		"/api/v1/system/database/tables/project_secrets/rows?cursor=%25%25":                                       http.StatusBadRequest,
		"/api/v1/system/database/tables/schema_migrations/rows?filter_column=version&filter_value=1%20OR%201%3D1": http.StatusBadRequest,
		"/api/v1/system/database/tables/project_secrets/rows/bm90LWEtcm93LWtleQ":                                  http.StatusBadRequest,
	} {
		if response := serveDatabaseBrowser(server, databaseBrowserRequest(path, admin)); response.Code != want {
			t.Errorf("%s = %d %s, want %d", path, response.Code, response.Body.String(), want)
		}
	}
}

func TestDatabaseBrowserAdmitsOneQueryAtATime(t *testing.T) {
	server, _ := newDatabaseBrowserTestServer(t)
	server.databaseBrowse.Lock()
	response := serveDatabaseBrowser(server, databaseBrowserRequest("/api/v1/system/database/tables", databaseBrowserAdmin()))
	server.databaseBrowse.Unlock()
	if response.Code != http.StatusTooManyRequests || response.Header().Get("Retry-After") == "" {
		t.Fatalf("busy browse = %d %s", response.Code, response.Body.String())
	}
	if again := serveDatabaseBrowser(server, databaseBrowserRequest("/api/v1/system/database/tables", databaseBrowserAdmin())); again.Code != http.StatusOK {
		t.Fatalf("browse after release = %d", again.Code)
	}
}

type failingAuditBrowseStore struct {
	*storage.SQLiteStore
	fail bool
}

func (s *failingAuditBrowseStore) SaveAuditEvent(event *storage.AuditEvent) error {
	if s.fail {
		return errors.New("audit store down")
	}
	return s.SQLiteStore.SaveAuditEvent(event)
}

func TestDatabaseBrowserWithholdsRowsWhenTheAuditFails(t *testing.T) {
	_, store := newDatabaseBrowserTestServer(t)
	failing := &failingAuditBrowseStore{SQLiteStore: store, fail: true}
	server := &Server{store: failing}
	path := "/api/v1/system/database/tables/project_secrets/rows"
	response := serveDatabaseBrowser(server, databaseBrowserRequest(path, databaseBrowserAdmin()))
	if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), "DB_PASSWORD") {
		t.Fatalf("rows with a failing audit = %d %s", response.Code, response.Body.String())
	}
	// The failed event does not mute the retry's audit.
	failing.fail = false
	if retry := serveDatabaseBrowser(server, databaseBrowserRequest(path, databaseBrowserAdmin())); retry.Code != http.StatusOK {
		t.Fatalf("retry = %d %s", retry.Code, retry.Body.String())
	}
	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: auditActionDatabaseBrowse, Limit: 10})
	if err != nil || len(events) != 1 {
		t.Fatalf("audit events after retry = %d, %v", len(events), err)
	}
}
