package api

import (
	"context"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

const entraUnassignedTestUser = "719161ba-aa9e-4637-b798-6c87131498d8"
const entraDelegatedTestUser = "2c11c28b-1752-41bc-9fb4-cede43a7cb7c"

// TestEntraBrowserFixture is opt-in and only exists in the API test binary.
// It runs the real controller routes and serves fake Microsoft tokens locally.
func TestEntraBrowserFixture(t *testing.T) {
	addr := os.Getenv("APEXLOAD_ENTRA_BROWSER_FIXTURE_ADDR")
	if addr == "" {
		t.Skip("test-only listener not requested")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" {
		t.Fatal("the browser fixture requires an explicit IPv4 loopback address")
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	origin := "https://" + listener.Addr().String()
	t.Setenv("APEXLOAD_ENV", "production")
	t.Setenv("APEXLOAD_ENTRA_TENANT_ID", entraTestTenant)
	t.Setenv("APEXLOAD_ENTRA_CLIENT_ID", entraTestClient)
	t.Setenv("APEXLOAD_ENTRA_CLIENT_SECRET", "fixture-client-secret")
	t.Setenv("APEXLOAD_AUTH_SESSION_SECRET", "fixture-session-secret-local-test-only")
	t.Setenv("APEXLOAD_ENTRA_REDIRECT_URL", origin+oidcCallbackPath)
	t.Setenv("APEXLOAD_ENTRA_LOGOUT_URL", origin+"/?signed_out=1")
	t.Setenv("APEXLOAD_ENTRA_ADMIN_GROUP_ID", entraTestGroup)
	db, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "entra.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	controller := NewServer(ServerConfig{Store: db, MaxConcurrent: 2})
	if err := controller.seedEntraSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if err := controller.refreshReadinessSettingsForStartup(); err != nil {
		t.Fatal(err)
	}
	settings := controller.runner.GetSystemSettings()
	settings.Auth.AutoRedirect = true
	settings, err = controller.runner.UpdateSystemSettings(settings)
	if err != nil {
		t.Fatal(err)
	}
	seedEntraBrowserProjects(t, db, ctx)

	provider := newFakeOIDCProvider(t)
	defer provider.Close()
	provider.clientID = entraTestClient
	original := provider.server.Config.Handler
	provider.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/authorize":
			q := r.URL.Query()
			if q.Get("redirect_uri") != origin+oidcCallbackPath || q.Get("client_id") != entraTestClient ||
				q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			accountLink := func(account string) string {
				params := url.Values{"code": {q.Get("nonce") + "." + account}, "state": {q.Get("state")}}
				return origin + oidcCallbackPath + "?" + params.Encode()
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprintf(w, `<!doctype html><title>Microsoft sign-in fixture</title><h1>Choose a test account</h1>
				<a href="%s">Assigned account</a> <a href="%s">Unassigned account</a> <a href="%s">Delegated account</a>`,
				template.HTMLEscapeString(accountLink("assigned")), template.HTMLEscapeString(accountLink("unassigned")),
				template.HTMLEscapeString(accountLink("delegated")))
		case "/token":
			if r.ParseForm() != nil || r.Form.Get("code_verifier") == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			nonce, choice, _ := strings.Cut(r.Form.Get("code"), ".")
			objectID, groups := entraUnassignedTestUser, []string{}
			roles := []string{}
			switch choice {
			case "assigned":
				objectID, groups = entraTestUser, []string{entraTestGroup}
			case "delegated":
				objectID, roles = entraDelegatedTestUser, []string{"Fixture.Delegated"}
			}
			token, err := provider.signIDTokenWithClaims(nonce, map[string]any{"tid": entraTestTenant, "oid": objectID, "groups": groups, "roles": roles})
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"id_token": token, "access_token": "fixture-token", "token_type": "Bearer", "expires_in": 3600})
		case "/logout":
			http.Redirect(w, r, origin+"/?signed_out=1", http.StatusSeeOther)
		default:
			original.ServeHTTP(w, r)
		}
	})

	mock := settings.Auth
	mock.Provider, mock.IssuerURL = "", provider.Issuer
	runtime, err := newOIDCRuntime(ctx, mock)
	if err != nil {
		t.Fatal(err)
	}
	runtime.logoutURL = provider.Issuer + "/logout"
	controller.oidcRuntime, controller.oidcRuntimeKey = runtime, oidcRuntimeConfigurationKey(settings.Auth)

	web := httptest.NewUnstartedServer(controller.mux)
	_ = web.Listener.Close()
	web.Listener = listener
	web.StartTLS()
	defer web.Close()
	t.Logf("Entra browser fixture ready at %s", web.URL)
	select {
	case <-ctx.Done():
	case <-time.After(8 * time.Minute):
		t.Fatal("browser fixture exceeded its lifetime")
	}
}

func seedEntraBrowserProjects(t *testing.T, db *storage.SQLiteStore, ctx context.Context) {
	t.Helper()
	now := time.Now().UTC()
	for id, name := range map[string]string{"entra-retail": "Fixture Retail", "entra-ops": "Fixture Operations"} {
		if err := db.CreateDomainHierarchy(&storage.Domain{ID: id, Name: name},
			&storage.ApplicationRepository{ID: id + "-repo", DomainID: id, Name: name},
			&storage.RepositoryCategory{ID: id + "-category", DomainID: id, RepositoryID: id + "-repo", Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []storage.Project{
		{ID: "fixture-checkout", DomainID: "entra-retail", Name: "Fixture Checkout"},
		{ID: "fixture-billing", DomainID: "entra-ops", Name: "Fixture Billing"},
		{ID: "fixture-payroll", DomainID: "entra-ops", Name: "Fixture Payroll"},
	} {
		p.CategoryID, p.CreatedAt, p.UpdatedAt = p.DomainID+"-category", now, now
		if err := db.SaveProject(&p); err != nil {
			t.Fatal(err)
		}
	}
	fixtureAdmin := &storage.ServiceAccount{ID: "fixture-admin", Name: "Fixture setup", KeyHash: "fixture-admin-hash", Active: true,
		GlobalRoles: []string{RoleSystemAdmin}, Scopes: []string{"service_accounts:manage"}}
	if err := db.SaveServiceAccount(fixtureAdmin); err != nil {
		t.Fatal(err)
	}
	_, generation, err := db.EntraAuthority(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.MutateDirectoryRoleMapping(ctx, storage.DirectoryMappingMutation{
		Directory: storage.EntraDirectory{Cloud: "public", TenantID: entraTestTenant, ClientID: entraTestClient, Generation: generation},
		Actor:     storage.EntraDirectoryActor{ServiceAccountID: fixtureAdmin.ID, KeyHash: fixtureAdmin.KeyHash},
		Mapping: storage.DirectoryRoleMapping{ID: "fixture-delegation", Cloud: "public", TenantID: entraTestTenant, ClientID: entraTestClient,
			SourceType: "app_role", ExternalID: "Fixture.Delegated", DisplayName: "Fixture delegated administrator", Grants: []storage.DirectoryRoleGrant{
				{ID: "fixture-retail-admin", ScopeType: "domain", ScopeID: "entra-retail", Role: RoleProjectAdmin},
				{ID: "fixture-billing-viewer", ScopeType: "project", ScopeID: "fixture-billing", Role: RoleViewer},
			}},
		Now: now, Event: &storage.AuditEvent{ID: "fixture-delegation-audit", CreatedAt: now},
	})
	if err != nil {
		t.Fatal(err)
	}
}
