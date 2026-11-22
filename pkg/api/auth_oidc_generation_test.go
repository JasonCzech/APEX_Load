package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

type changeAuthorityAfterOIDCAuditStore struct {
	SQLiteStore *storage.SQLiteStore
	afterAudit  func()
}

func (s *changeAuthorityAfterOIDCAuditStore) SaveLegacySignInAudit(ctx context.Context, generation int64, event *storage.AuditEvent) error {
	if err := s.SQLiteStore.SaveLegacySignInAudit(ctx, generation, event); err != nil {
		return err
	}
	if s.afterAudit != nil {
		s.afterAudit()
	}
	return nil
}

func TestGenericOIDCCredentialsDoNotSurviveEntraRollback(t *testing.T) {
	t.Setenv("APEXLOAD_ENV", "production")
	t.Setenv("APEXLOAD_ENTRA_CLIENT_SECRET", "entra-fixture-secret")
	t.Setenv("APEXLOAD_OIDC_CLIENT_SECRET", "oidc-fixture-secret")
	t.Setenv("APEXLOAD_AUTH_SESSION_SECRET", strings.Repeat("s", productionSecretMinBytes))
	provider := newFakeOIDCProvider(t)
	t.Cleanup(provider.Close)
	var exchanges atomic.Int64
	var stallExchange atomic.Bool
	exchangeEntered, releaseExchange := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseExchange) })
	defer release()
	provider.checkVerifier = func(string) {
		exchanges.Add(1)
		if stallExchange.Load() {
			close(exchangeEntered)
			<-releaseExchange
		}
	}
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "oidc-generation.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	auditStore := &changeAuthorityAfterOIDCAuditStore{SQLiteStore: store}
	s := NewServer(ServerConfig{Store: sqliteOverlay(auditStore)})
	enableOIDCAuth(t, s, provider.Issuer)
	settings := s.runner.GetSystemSettings()
	generic := settings.Auth
	setAuth := func(auth AuthSettings) {
		t.Helper()
		settings.Auth = auth
		if _, err := s.runner.UpdateSystemSettings(settings); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	user := &storage.User{ID: "legacy-alice", Subject: "alice", Active: true, CreatedAt: now, UpdatedAt: now}
	grant := &storage.UserRoleBinding{ID: "legacy-admin", UserID: user.ID, ScopeType: "global", Role: RoleSystemAdmin, CreatedAt: now, UpdatedAt: now}
	if err := store.SaveUserWithRoleBindings(user, []*storage.UserRoleBinding{grant}); err != nil {
		t.Fatal(err)
	}
	statusForCookie := func(cookie *http.Cookie) AuthStatusResponse {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.AddCookie(cookie)
		resp := httptest.NewRecorder()
		s.mux.ServeHTTP(resp, req)
		var status AuthStatusResponse
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &status) != nil {
			t.Fatalf("GET /auth/me = %d %s", resp.Code, resp.Body.String())
		}
		return status
	}
	startLogin := func() *http.Request {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, oidcLoginPath, nil)
		resp := httptest.NewRecorder()
		s.mux.ServeHTTP(resp, req)
		if resp.Code != http.StatusFound {
			t.Fatalf("GET /auth/login = %d %s", resp.Code, resp.Body.String())
		}
		authorizeURL, err := url.Parse(resp.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		query := authorizeURL.Query()
		callback := httptest.NewRequest(http.MethodGet, oidcCallbackURL(query.Get("nonce"), query.Get("state")), nil)
		callback.AddCookie(findResponseCookie(t, resp.Result().Cookies(), oidcStateCookieName))
		return callback
	}
	oldSession := issueOIDCTestSessionCookie(t, s, user.Subject)
	if status := statusForCookie(oldSession); !status.Authenticated {
		t.Fatalf("generation-zero cookie rejected before any Entra activation: %+v", status)
	}
	oldCallback := startLogin()
	setAuth(entraGovernanceTestAuth())
	setAuth(generic)

	status := statusForCookie(oldSession)
	if status.Authenticated || status.User != nil || status.SessionStatus != "revoked" || status.LogoutCSRF == "" {
		t.Fatalf("status for pre-cutover cookie after rollback: %+v", status)
	}
	protected := httptest.NewRequest(http.MethodGet, "/api/v1/system/settings", nil)
	protected.AddCookie(oldSession)
	protectedResponse := httptest.NewRecorder()
	s.mux.ServeHTTP(protectedResponse, protected)
	if protectedResponse.Code != http.StatusUnauthorized {
		t.Fatalf("stale session authenticated a protected request: %d %s", protectedResponse.Code, protectedResponse.Body.String())
	}
	callbackResponse := httptest.NewRecorder()
	s.mux.ServeHTTP(callbackResponse, oldCallback)
	if callbackResponse.Code != http.StatusUnauthorized || exchanges.Load() != 0 {
		t.Fatalf("pre-cutover callback after rollback = %d %s, exchanges=%d", callbackResponse.Code, callbackResponse.Body.String(), exchanges.Load())
	}
	logout := httptest.NewRequest(http.MethodPost, oidcLogoutPath, nil)
	logout.AddCookie(oldSession)
	logout.Header.Set("X-APEXLoad-CSRF-Token", status.LogoutCSRF)
	logoutResponse := httptest.NewRecorder()
	s.mux.ServeHTTP(logoutResponse, logout)
	if logoutResponse.Code != http.StatusOK || findResponseCookie(t, logoutResponse.Result().Cookies(), oidcSessionCookieName).MaxAge >= 0 {
		t.Fatalf("could not clear stale local session: %d %s", logoutResponse.Code, logoutResponse.Body.String())
	}

	freshResponse := httptest.NewRecorder()
	s.mux.ServeHTTP(freshResponse, startLogin())
	if freshResponse.Code != http.StatusSeeOther || exchanges.Load() != 1 {
		t.Fatalf("fresh callback after rollback = %d %s, exchanges=%d", freshResponse.Code, freshResponse.Body.String(), exchanges.Load())
	}
	freshSession := findResponseCookie(t, freshResponse.Result().Cookies(), oidcSessionCookieName)
	if status := statusForCookie(freshSession); !status.Authenticated || status.User == nil || status.User.Subject != user.Subject {
		t.Fatalf("fresh session rejected after rollback: %+v", status)
	}

	stalledCallback := startLogin()
	stalledResponse := httptest.NewRecorder()
	finished := make(chan struct{})
	stallExchange.Store(true)
	go func() {
		defer close(finished)
		s.mux.ServeHTTP(stalledResponse, stalledCallback)
	}()
	select {
	case <-exchangeEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("callback did not enter the provider exchange")
	}
	setAuth(entraGovernanceTestAuth())
	setAuth(generic)
	release()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("stalled callback did not finish")
	}
	if stalledResponse.Code != http.StatusConflict || len(stalledResponse.Result().Cookies()) != 0 {
		t.Fatalf("stale exchange published a session: %d %s", stalledResponse.Code, stalledResponse.Body.String())
	}
	stallExchange.Store(false)
	auditStore.afterAudit = func() {
		setAuth(entraGovernanceTestAuth())
		setAuth(generic)
	}
	lateAudit := httptest.NewRecorder()
	s.mux.ServeHTTP(lateAudit, startLogin())
	if lateAudit.Code != http.StatusConflict || len(lateAudit.Result().Cookies()) != 0 {
		t.Fatalf("an authority change after audit published a stale session: %d %s", lateAudit.Code, lateAudit.Body.String())
	}
}
