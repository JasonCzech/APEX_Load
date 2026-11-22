package api

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

type cutoverOnRead struct {
	reader io.Reader
	onRead func()
}

func TestEntraConfiguredURLsUseEffectiveHTTPSPort(t *testing.T) {
	settings := entraGovernanceTestAuth()
	settings.RedirectURL = "https://apexload.test:443" + oidcCallbackPath
	if err := validateEntraSettings(settings); err != nil {
		t.Fatalf("explicit default port on the same origin: %v", err)
	}
	settings.LogoutURL = "https://apexload.test:8443/?signed_out=1"
	if err := validateEntraSettings(settings); err == nil {
		t.Fatal("accepted a different origin port")
	}
}

type cutoverBeforeLegacyBootstrapStore struct {
	SQLiteStore *storage.SQLiteStore
	cutover     func()
}

func (s *cutoverBeforeLegacyBootstrapStore) ListUsers(filter storage.UserFilter) ([]*storage.User, error) {
	if s.cutover != nil {
		cutover := s.cutover
		s.cutover = nil
		cutover()
	}
	return s.SQLiteStore.ListUsers(filter)
}

func (r *cutoverOnRead) Read(p []byte) (int, error) {
	if r.onRead != nil {
		r.onRead()
		r.onRead = nil
	}
	return r.reader.Read(p)
}

func TestEntraCutoverFencesLegacyOnboardingDuringBodyRead(t *testing.T) {
	t.Setenv("APEXLOAD_ENV", "production")
	t.Setenv("APEXLOAD_ENTRA_CLIENT_SECRET", "fixture-client-secret")
	t.Setenv("APEXLOAD_AUTH_SESSION_SECRET", "fixture-session-secret-local-test-only")
	db, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "cutover.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := NewServer(ServerConfig{Store: db})
	settings := s.runner.GetSystemSettings()
	settings.Auth = normalizeAuthSettings(AuthSettings{Mode: authModeTrustedHeaders, TrustedProxyCIDRs: []string{"192.0.2.0/24"}})
	if _, err := s.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	admin := &storage.User{ID: "legacy-admin", Subject: "legacy-admin", Active: true, CreatedAt: now, UpdatedAt: now}
	grant := &storage.UserRoleBinding{ID: "global-admin", UserID: admin.ID, ScopeType: "global", Role: RoleSystemAdmin, CreatedAt: now, UpdatedAt: now}
	if err := db.SaveUserWithRoleBindings(admin, []*storage.UserRoleBinding{grant}); err != nil {
		t.Fatal(err)
	}
	reader := &cutoverOnRead{
		reader: strings.NewReader(`{"subject":"stale-onboarding","bindings":[{"scope_type":"global","role":"viewer"}]}`),
		onRead: func() {
			settings.Auth = entraGovernanceTestAuth()
			if _, err := s.runner.UpdateSystemSettings(settings); err != nil {
				t.Fatal(err)
			}
		},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/users/onboard", reader)
	req.RemoteAddr = "192.0.2.1:1234"
	req.Header.Set(settings.Auth.UserHeader, admin.Subject)
	resp := httptest.NewRecorder()
	authMiddleware(s.authSettingsForRequest, db, nil)(http.HandlerFunc(s.handleOnboardUser)).ServeHTTP(resp, req)
	if resp.Code != http.StatusConflict || !strings.Contains(resp.Body.String(), "authentication configuration changed") {
		t.Fatalf("in-flight onboarding = %d %s", resp.Code, resp.Body.String())
	}
	if user, err := db.GetUserBySubject("stale-onboarding"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("in-flight onboarding wrote a user: %#v, %v", user, err)
	}
}

func TestEntraCutoverFencesStalledLegacyBootstrap(t *testing.T) {
	t.Setenv("APEXLOAD_ENV", "production")
	t.Setenv("APEXLOAD_ALLOW_BOOTSTRAP_ADMIN", "true")
	t.Setenv("APEXLOAD_BOOTSTRAP_SUBJECT", "legacy-admin")
	t.Setenv("APEXLOAD_ENTRA_CLIENT_SECRET", "fixture-client-secret")
	t.Setenv("APEXLOAD_AUTH_SESSION_SECRET", "fixture-session-secret-local-test-only")
	db, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "bootstrap-cutover.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := NewServer(ServerConfig{Store: db})
	settings := s.runner.GetSystemSettings()
	settings.Auth = normalizeAuthSettings(AuthSettings{Mode: authModeTrustedHeaders, TrustedProxyCIDRs: []string{"192.0.2.0/24"}})
	if _, err := s.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatal(err)
	}
	store := sqliteOverlay(&cutoverBeforeLegacyBootstrapStore{SQLiteStore: db, cutover: func() {
		settings.Auth = entraGovernanceTestAuth()
		if _, err := s.runner.UpdateSystemSettings(settings); err != nil {
			t.Fatal(err)
		}
	}})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects", nil)
	req.RemoteAddr = "192.0.2.1:1234"
	req.Header.Set(settings.Auth.UserHeader, "legacy-admin")
	if _, err := resolveRequestAuth(req, settings.Auth, store); !errors.Is(err, storage.ErrEntraGenerationChanged) {
		t.Fatalf("in-flight bootstrap resolved with err=%v", err)
	}
	if users, err := db.ListUsers(storage.UserFilter{Limit: 1}); err != nil || len(users) != 0 {
		t.Fatalf("legacy bootstrap closed the first-admin window: %#v, %v", users, err)
	}
}
