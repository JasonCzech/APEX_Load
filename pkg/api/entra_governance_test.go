package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

const entraGovernanceTestAPIKey = "entra-governance-test-key"

func entraGovernanceTestAuth() AuthSettings {
	return normalizeAuthSettings(AuthSettings{
		Mode: authModeOIDC, Provider: authProviderEntra, EntraTenantID: entraTestTenant, ClientID: entraTestClient,
		RedirectURL: "https://apexload.test" + oidcCallbackPath, LogoutURL: "https://apexload.test/?signed_out=1",
	})
}

func newEntraGovernanceTestServer(t *testing.T) (*Server, *storage.SQLiteStore) {
	t.Helper()
	t.Setenv("APEXLOAD_ENV", "production")
	t.Setenv("APEXLOAD_ENTRA_CLIENT_SECRET", "fixture-client-secret")
	t.Setenv("APEXLOAD_AUTH_SESSION_SECRET", "fixture-session-secret-local-test-only")
	db, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "entra-governance.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := NewServer(ServerConfig{Store: db})
	settings := s.runner.GetSystemSettings()
	settings.Auth = entraGovernanceTestAuth()
	if _, err := s.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveServiceAccount(&storage.ServiceAccount{ID: "test-recovery", Name: "Test recovery", KeyHash: hashAPIKey(entraGovernanceTestAPIKey),
		Active: true, GlobalRoles: []string{RoleSystemAdmin}, Scopes: []string{"service_accounts:manage", "audit:read"}}); err != nil {
		t.Fatal(err)
	}
	return s, db
}

func TestEntraGovernanceRejectsRequestsAdmittedBeforeProviderChange(t *testing.T) {
	s, db := newEntraGovernanceTestServer(t)
	ctx := context.Background()
	settings := s.runner.GetSystemSettings()
	_, generation, err := db.EntraAuthority(ctx)
	if err != nil || generation == 0 {
		t.Fatalf("initial authority generation = %d, %v", generation, err)
	}
	directory := entraDirectory(settings.Auth, generation)
	now := time.Now().UTC()
	const adminID, handle = "cutover-admin", "cutover-test-session"
	if err := db.OnboardEntraUser(ctx, storage.EntraUserMutation{
		Directory: directory, Actor: storage.EntraDirectoryActor{ServiceAccountID: "test-recovery", KeyHash: hashAPIKey(entraGovernanceTestAPIKey)},
		User: &storage.User{ID: adminID, Active: true}, ObjectID: entraTestUser,
		Add: []storage.DirectoryRoleGrant{{ID: "cutover-system-admin", ScopeType: "global", Role: RoleSystemAdmin}}, Now: now,
		Event: &storage.AuditEvent{ID: "cutover-onboard", Action: "auth.user.onboard", Status: "success", CreatedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	expires := now.Add(time.Hour)
	login := storage.EntraLogin{Directory: directory, UserID: adminID, ObjectID: entraTestUser, Subject: "entra:" + entraTestTenant + ":" + entraTestUser,
		SessionHash: entraTokenHash(handle), Now: now, ExpiresAt: expires}
	if status, err := db.CompleteEntraLogin(ctx, login); err != nil || status != "active" {
		t.Fatalf("admit Entra administrator = %s, %v", status, err)
	}
	secret, err := authSessionSecret(settings.Auth)
	if err != nil {
		t.Fatal(err)
	}
	cookieResponse := httptest.NewRecorder()
	if err := s.setEntraCookie(cookieResponse, settings.Auth, secret, entraSessionCookie, handle, "/", expires); err != nil {
		t.Fatal(err)
	}
	admit := func(r *http.Request) context.Context {
		t.Helper()
		var admitted context.Context
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			admitted = r.Context()
			w.WriteHeader(http.StatusNoContent)
		})
		response := httptest.NewRecorder()
		authMiddleware(s.authSettingsForRequest, db, nil)(next).ServeHTTP(response, r)
		if admitted == nil || response.Code != http.StatusNoContent {
			t.Fatalf("request admission = %d %s", response.Code, response.Body.String())
		}
		return admitted
	}
	const mappingsPath = "/api/v1/auth/directory-mappings"
	initial := httptest.NewRequest(http.MethodGet, mappingsPath, nil)
	initial.AddCookie(findResponseCookie(t, cookieResponse.Result().Cookies(), entraCookie(settings.Auth, entraSessionCookie)))
	admitted := admit(initial)
	if got, _ := admitted.Value(entraGenerationContextKey{}).(int64); got != generation {
		t.Fatalf("admission context generation = %d, want %d", got, generation)
	}

	settings.Auth.ClientID = "8c871fa2-413a-4df5-aee8-7a5707813aee"
	if _, err := s.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatal(err)
	}
	const mappedRole = "Second.Client.Reader"
	create := httptest.NewRequest(http.MethodPost, mappingsPath, strings.NewReader(`{"source_type":"app_role","external_id":"`+mappedRole+`","grants":[{"scope_type":"global","role":"viewer"}]}`))
	create.Header.Set("X-APEXLoad-API-Key", entraGovernanceTestAPIKey)
	mappingResponse := httptest.NewRecorder()
	s.mux.ServeHTTP(mappingResponse, create)
	var mapping storage.DirectoryRoleMapping
	if mappingResponse.Code != http.StatusCreated || json.Unmarshal(mappingResponse.Body.Bytes(), &mapping) != nil || mapping.ClientID != settings.Auth.ClientID {
		t.Fatalf("recovery key could not target new authority: %d %s", mappingResponse.Code, mappingResponse.Body.String())
	}
	recoveryList := httptest.NewRequest(http.MethodGet, mappingsPath, nil)
	recoveryList.Header.Set("X-APEXLoad-API-Key", entraGovernanceTestAPIKey)
	recoveryResponse := httptest.NewRecorder()
	s.mux.ServeHTTP(recoveryResponse, recoveryList)
	if recoveryResponse.Code != http.StatusOK || !strings.Contains(recoveryResponse.Body.String(), mappedRole) {
		t.Fatalf("recovery key cannot read new mapping: %d %s", recoveryResponse.Code, recoveryResponse.Body.String())
	}

	assertDenied := func(handler http.HandlerFunc, req *http.Request) {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "authentication configuration changed") {
			t.Errorf("stale admission %s %s = %d %s", req.Method, req.URL.Path, response.Code, response.Body.String())
		}
	}
	for _, read := range []struct {
		path, id string
		handler  http.HandlerFunc
	}{
		{mappingsPath, "", s.handleListEntraDirectoryMappings},
		{mappingsPath + "/" + mapping.ID, mapping.ID, s.handleGetEntraDirectoryMapping},
		{"/api/v1/auth/users", "", s.handleListUsers},
		{"/api/v1/auth/users/" + adminID, adminID, s.handleGetUser},
		{"/api/v1/auth/effective-access/principal?principal_type=user&principal_id=" + adminID, "", s.handleGetAuthEffectiveAccessForPrincipal},
		{"/api/v1/auth/directory/groups?search=reader", "", s.handleSearchEntraGroups},
		{"/api/v1/auth/directory/status", "", s.handleGetEntraGraphStatus},
	} {
		req := httptest.NewRequestWithContext(admitted, http.MethodGet, read.path, nil)
		req.SetPathValue("id", read.id)
		assertDenied(read.handler, req)
	}

	settings.Auth = normalizeAuthSettings(AuthSettings{Mode: authModeTrustedHeaders, TrustedProxyCIDRs: []string{"192.0.2.0/24"}})
	if _, err := s.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatal(err)
	}
	for _, write := range []struct {
		path, subject, body string
		handler             http.HandlerFunc
	}{
		{"/api/v1/auth/users", "stale-create", `{"subject":"stale-create"}`, s.handleCreateUser},
		{"/api/v1/auth/users/onboard", "stale-onboard", `{"subject":"stale-onboard","bindings":[{"scope_type":"global","role":"viewer"}]}`, s.handleOnboardUser},
	} {
		assertDenied(write.handler, httptest.NewRequestWithContext(admitted, http.MethodPost, write.path, strings.NewReader(write.body)))
		if _, err := db.GetUserBySubject(write.subject); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("stale %s persisted a legacy user: %v", write.path, err)
		}
	}

	legacy := &storage.User{ID: "cutover-legacy", Subject: "cutover-legacy", Active: true, CreatedAt: now, UpdatedAt: now}
	if err := db.SaveUserWithRoleBindings(legacy, []*storage.UserRoleBinding{{ID: "cutover-legacy-admin", UserID: legacy.ID,
		ScopeType: "global", Role: RoleSystemAdmin, CreatedAt: now, UpdatedAt: now}}); err != nil {
		t.Fatal(err)
	}
	legacyRequest := httptest.NewRequest(http.MethodGet, "/api/v1/auth/users", nil)
	legacyRequest.Header.Set(settings.Auth.UserHeader, legacy.Subject)
	legacyAdmission := admit(legacyRequest)
	settings.Auth = entraGovernanceTestAuth()
	if _, err := s.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatal(err)
	}
	assertDenied(s.handleListUsers, httptest.NewRequestWithContext(legacyAdmission, http.MethodGet, "/api/v1/auth/users", nil))
}

func TestEntraEffectiveAccessResolvesRepositoryOnlyQuery(t *testing.T) {
	s, db := newEntraGovernanceTestServer(t)
	const domainID, repositoryID = "operations", "operations-repository"
	if err := db.CreateDomainHierarchy(&storage.Domain{ID: domainID, Name: "Operations"},
		&storage.ApplicationRepository{ID: repositoryID, DomainID: domainID, Name: "Operations"},
		&storage.RepositoryCategory{ID: "operations-category", DomainID: domainID, RepositoryID: repositoryID, Name: "Operations"}); err != nil {
		t.Fatal(err)
	}
	onboard := httptest.NewRequest(http.MethodPost, "/api/v1/auth/users/onboard", strings.NewReader(`{
		"entra_object_id":"`+entraTestUser+`",
		"bindings":[{"scope_type":"application_repository","scope_id":"`+repositoryID+`","role":"viewer"}]
	}`))
	onboard.Header.Set("X-APEXLoad-API-Key", entraGovernanceTestAPIKey)
	record := httptest.NewRecorder()
	s.mux.ServeHTTP(record, onboard)
	var user storage.User
	if record.Code != http.StatusCreated || json.Unmarshal(record.Body.Bytes(), &user) != nil || user.ID == "" {
		t.Fatalf("onboard user: %d %s", record.Code, record.Body.String())
	}

	for _, tc := range []struct {
		name, domain, repository, wantDomain string
		allowed                              bool
	}{
		{name: "repository only", repository: repositoryID, wantDomain: domainID, allowed: true},
		{name: "explicit different domain", domain: storage.DefaultDomainID, repository: repositoryID, wantDomain: storage.DefaultDomainID},
		{name: "unknown repository", repository: "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := url.Values{"principal_type": {"user"}, "principal_id": {user.ID}, "application_repository_id": {tc.repository}}
			if tc.domain != "" {
				q.Set("domain_id", tc.domain)
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/effective-access/principal?"+q.Encode(), nil)
			req.Header.Set("X-APEXLoad-API-Key", entraGovernanceTestAPIKey)
			res := httptest.NewRecorder()
			s.mux.ServeHTTP(res, req)
			var access AuthEffectiveAccessResponse
			if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &access) != nil || access.DomainID != tc.wantDomain {
				t.Fatalf("simulate domain %q: %d %s", tc.wantDomain, res.Code, res.Body.String())
			}
			operations := make(map[string]AuthEffectiveAccessOperation)
			for _, resource := range access.Resources {
				for _, operation := range resource.Operations {
					operations[operation.ID] = operation
				}
			}
			for _, id := range []string{"view_domains", "view_application_repository"} {
				got, ok := operations[id]
				if !ok || got.Allowed != tc.allowed || (got.Allowed && (got.GrantSource != "application_repository" || len(got.GrantSourceDetails) != 1)) {
					t.Errorf("%s = %+v, want allowed=%v", id, got, tc.allowed)
				}
			}
		})
	}
}

func TestEntraDirectoryMappingRejectsChunkedTrailingAndOversizedBodies(t *testing.T) {
	s, _ := newEntraGovernanceTestServer(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength != -1 {
			t.Errorf("test expected chunked request, ContentLength = %d", r.ContentLength)
		}
		s.mux.ServeHTTP(w, r)
	}))
	defer server.Close()

	send := func(method, path, body, revision string, status int) (string, string) {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, io.NopCloser(strings.NewReader(body)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-APEXLoad-API-Key", entraGovernanceTestAPIKey)
		req.Header.Set("Content-Type", "application/json")
		if revision != "" {
			req.Header.Set("If-Match", revision)
		}
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status {
			t.Fatalf("%s %s = %d %s (%v), want %d", method, path, res.StatusCode, data, err, status)
		}
		return string(data), res.Header.Get("ETag")
	}

	const path = "/api/v1/auth/directory-mappings"
	const valid = `{"source_type":"app_role","external_id":"Fixture.Reader","grants":[{"scope_type":"global","scope_id":"","role":"viewer"}]}`
	send(http.MethodPost, path, valid+` {}`, "", http.StatusBadRequest)
	send(http.MethodPost, path, valid+strings.Repeat(" ", maxEntraMutationBodyBytes-len(valid)+1), "", http.StatusRequestEntityTooLarge)
	created, revision := send(http.MethodPost, path, valid+strings.Repeat(" ", maxEntraMutationBodyBytes-len(valid)), "", http.StatusCreated)
	var mapping storage.DirectoryRoleMapping
	if err := json.Unmarshal([]byte(created), &mapping); err != nil || mapping.ID == "" || revision == "" {
		t.Fatalf("created mapping = %s, ETag = %s (%v)", created, revision, err)
	}

	const patch = `{"display_name":"Updated"}`
	item := path + "/" + mapping.ID
	send(http.MethodPatch, item, patch+` trailing`, revision, http.StatusBadRequest)
	send(http.MethodPatch, item, patch+` trailing`+strings.Repeat(" ", maxEntraMutationBodyBytes), revision, http.StatusRequestEntityTooLarge)
	// The unchanged revision proves neither rejected request changed the mapping.
	send(http.MethodPatch, item, patch, revision, http.StatusOK)
}
