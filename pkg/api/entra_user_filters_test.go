package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestEntraUserListFiltersVisibleDirectAndDirectoryGrants(t *testing.T) {
	t.Setenv("APEXLOAD_ENV", "production")
	t.Setenv("APEXLOAD_ENTRA_TENANT_ID", entraTestTenant)
	t.Setenv("APEXLOAD_ENTRA_CLIENT_ID", entraTestClient)
	t.Setenv("APEXLOAD_ENTRA_CLIENT_SECRET", "test-client-secret")
	t.Setenv("APEXLOAD_AUTH_SESSION_SECRET", strings.Repeat("s", 32))
	t.Setenv("APEXLOAD_ENTRA_REDIRECT_URL", "https://apexload.test/api/v1/auth/callback")
	t.Setenv("APEXLOAD_ENTRA_LOGOUT_URL", "https://apexload.test/?signed_out=1")
	t.Setenv("APEXLOAD_ENTRA_ADMIN_GROUP_ID", "")
	t.Setenv("APEXLOAD_ENTRA_CLOUD", "public")
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server := NewServer(ServerConfig{Store: store})
	ctx := context.Background()
	if err := server.seedEntraSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if err := server.refreshReadinessSettingsForStartup(); err != nil {
		t.Fatal(err)
	}
	settings, generation, err := resolveEntraAuthority(ctx, server.authSettingsForRequest(), store)
	if err != nil {
		t.Fatal(err)
	}
	directory := entraDirectory(settings, generation)
	now := time.Now().UTC()
	for _, prefix := range []string{"managed", "hidden"} {
		domainID, repoID, categoryID := prefix+"-domain", prefix+"-repository", prefix+"-category"
		if err := store.CreateDomainHierarchy(&storage.Domain{ID: domainID, Name: domainID},
			&storage.ApplicationRepository{ID: repoID, DomainID: domainID, Name: repoID},
			&storage.RepositoryCategory{ID: categoryID, DomainID: domainID, RepositoryID: repoID, Name: categoryID}); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveProject(&storage.Project{ID: prefix + "-project", DomainID: domainID, CategoryID: categoryID, Name: prefix, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	recovery := &storage.ServiceAccount{ID: "recovery", Name: "Recovery", KeyHash: "recovery-hash", Active: true,
		GlobalRoles: []string{RoleSystemAdmin}, Scopes: []string{"service_accounts:manage"}}
	if err := store.SaveServiceAccount(recovery); err != nil {
		t.Fatal(err)
	}
	const domainGroup = "a68c7f3f-11eb-442c-9004-2c9b0592bd1c"
	for _, mapping := range []storage.DirectoryRoleMapping{
		{ID: "project-mapping", ExternalID: entraTestGroup, Grants: []storage.DirectoryRoleGrant{
			{ID: "project-viewer", ScopeType: "project", ScopeID: "managed-project", Role: RoleViewer},
			{ID: "hidden-editor", ScopeType: "project", ScopeID: "hidden-project", Role: RoleEditor},
		}},
		{ID: "domain-mapping", ExternalID: domainGroup, Grants: []storage.DirectoryRoleGrant{
			{ID: "domain-viewer", ScopeType: "domain", ScopeID: "managed-domain", Role: RoleViewer},
		}},
	} {
		mapping.Cloud, mapping.TenantID, mapping.SourceType = directory.Cloud, directory.TenantID, "group"
		_, err := store.MutateDirectoryRoleMapping(ctx, storage.DirectoryMappingMutation{
			Directory: directory, Mapping: mapping, Now: now,
			Actor: storage.EntraDirectoryActor{ServiceAccountID: recovery.ID, KeyHash: recovery.KeyHash},
			Event: &storage.AuditEvent{ID: mapping.ID, Action: "auth.directory_mapping.create", Status: "success", CreatedAt: now},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, user := range []struct {
		id, object, group string
		loginAt, expiry   time.Time
	}{
		{"project-user", entraTestUser, entraTestGroup, now.Add(-time.Minute), now.Add(time.Hour)},
		{"domain-user", "75aff1e2-1a5b-49df-8d3d-86a36beee870", domainGroup, now, now.Add(time.Hour)},
		{"expired-user", "766be4e7-a947-4f93-af0d-479115fd4727", entraTestGroup, now.Add(-time.Hour), now.Add(time.Hour)},
	} {
		login := storage.EntraLogin{
			Directory: directory, UserID: user.id, Subject: "entra:" + directory.TenantID + ":" + user.object,
			ObjectID: user.object, AllowJIT: true, SessionHash: user.id + "-session", Now: user.loginAt, ExpiresAt: user.expiry,
			Observations: []storage.EntraObservation{{Kind: "token_group", ExternalIDs: []string{user.group},
				Available: true, IssuedAt: user.loginAt, ExpiresAt: user.expiry, Sequence: 1}},
		}
		if status, err := store.CompleteEntraLogin(ctx, login); status != "active" || err != nil {
			t.Fatalf("admit %s: %s %v", user.id, status, err)
		}
		if user.id == "expired-user" {
			login.SessionHash = "refreshed-expired-user"
			login.Observations[0].Sequence++
			login.Observations[0].IssuedAt = now.Add(-30 * time.Minute)
			login.Observations[0].ExpiresAt = now.Add(-time.Minute)
			if status, err := store.CompleteEntraLogin(ctx, login); status != "no_effective_access" || err != nil {
				t.Fatalf("refresh expired evidence: %s %v", status, err)
			}
		}
	}
	if err := store.SaveUserRoleBinding(&storage.UserRoleBinding{ID: "hidden-direct", UserID: "domain-user",
		ScopeType: "domain", ScopeID: "hidden-domain", Role: RoleProjectAdmin, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	delegated := &AuthenticatedUser{EntraIdentity: true, DomainRoles: map[string]map[string]struct{}{"managed-domain": {RoleProjectAdmin: {}}}}
	system := &AuthenticatedUser{EntraIdentity: true, GlobalRoles: map[string]struct{}{RoleSystemAdmin: {}}}
	for _, tc := range []struct {
		name, query, wantUser string
		total, mapped         int
		more, system          bool
	}{
		{name: "first page", query: "role=VIEWER&domain_id=managed-domain&limit=1", wantUser: "domain-user", total: 2, mapped: 1, more: true},
		{name: "second page", query: "role=viewer&domain_id=managed-domain&limit=1&offset=1", wantUser: "project-user", total: 2, mapped: 1},
		{name: "exact project", query: "role=viewer&project_id=managed-project", wantUser: "project-user", total: 1, mapped: 1},
		{name: "mapped scope search", query: "q=MAN%25GED-PROJECT", wantUser: "project-user", total: 1, mapped: 1},
		{name: "hidden mapped role", query: "role=editor"},
		{name: "hidden mapped project", query: "project_id=hidden-project"},
		{name: "hidden direct domain", query: "domain_id=hidden-domain"},
		{name: "hidden direct role", query: "role=project_admin"},
		{name: "hidden scope search", query: "q=hidden"},
		{name: "high limit with no matches", query: "role=does-not-exist&limit=2000000000"},
		{name: "independent filters for system admin", query: "role=viewer&project_id=hidden-project", wantUser: "project-user", total: 1, mapped: 2, system: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller := delegated
			if tc.system {
				caller = system
			}
			req := withAuthenticatedContext(httptest.NewRequest(http.MethodGet, "/api/v1/auth/users?"+tc.query, nil), authResolution{User: caller, EntraGeneration: generation})
			response := httptest.NewRecorder()
			server.handleListUsers(response, req)
			if response.Code != http.StatusOK {
				t.Fatalf("list users: %d %s", response.Code, response.Body.String())
			}
			var result AuthUserListResponse
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Total != tc.total || result.HasMore != tc.more || result.Count != len(result.Users) {
				t.Fatalf("invalid pagination: %+v", result)
			}
			if tc.wantUser == "" {
				if len(result.Users) != 0 {
					t.Fatalf("filter exposed a user: %s", response.Body.String())
				}
				return
			}
			if len(result.Users) != 1 || result.Users[0].ID != tc.wantUser || len(result.Users[0].DirectoryBindings) != tc.mapped || len(result.Users[0].Bindings) != 0 {
				t.Fatalf("unexpected visible user and grants: %s", response.Body.String())
			}
		})
	}
}
