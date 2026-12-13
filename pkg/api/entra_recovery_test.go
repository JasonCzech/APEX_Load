package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestEntraOfflineRecoveryRejectsOldSettingsRevisionAfterProviderReplacement(t *testing.T) {
	s, db := newEntraGovernanceTestServer(t)
	before := s.runner.GetSystemSettings()
	previousRevision := systemSettingsRevision(before)
	if !validSystemSettingsRevision(before.Revision) {
		t.Fatal("fixture must begin with a stored settings revision")
	}
	t.Setenv("RECOVERY_PROXY_SECRET", strings.Repeat("s", 32))
	replacement := AuthSettings{Mode: authModeTrustedHeaders, TrustedProxySecretEnvVar: "RECOVERY_PROXY_SECRET"}
	if _, err := RecoverEntraAuthOffline(t.Context(), db, "INC-2003", &replacement, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	service := newTestRunnerSystemSettingsService(s.runner)
	if _, err := service.Update(before, nil, previousRevision, nil); !errors.Is(err, errSystemSettingsConflict) {
		t.Fatalf("pre-recovery settings ETag accepted a stale update: %v", err)
	}
	after := service.Get()
	if after.Auth.Mode != authModeTrustedHeaders || !validSystemSettingsRevision(after.Revision) || after.Revision == previousRevision {
		t.Fatal("provider replacement did not write a new settings revision")
	}
}

func TestEntraOfflineRecoveryRetiresSessionsAndGrantsScopedAPIRecovery(t *testing.T) {
	s, db := newEntraGovernanceTestServer(t)
	ctx := t.Context()
	settings := s.runner.GetSystemSettings().Auth
	raw, err := db.GetSettingContext(ctx, systemSettingsStoreKey)
	if err != nil {
		t.Fatal(err)
	}
	_, generation, err := db.EntraAuthority(ctx)
	if err != nil {
		t.Fatal(err)
	}
	directory := entraDirectory(settings, generation)
	const userID, handle = "offline-recovery-admin", "pre-recovery-session"
	now := time.Now().UTC()
	if err := db.OnboardEntraUser(ctx, storage.EntraUserMutation{
		Directory: directory, Actor: storage.EntraDirectoryActor{ServiceAccountID: "test-recovery", KeyHash: hashAPIKey(entraGovernanceTestAPIKey)},
		User: &storage.User{ID: userID, Active: true}, ObjectID: entraTestUser, Now: now,
		Add:   []storage.DirectoryRoleGrant{{ID: "offline-admin-grant", ScopeType: "global", Role: RoleSystemAdmin}},
		Event: &storage.AuditEvent{ID: "offline-onboard", Action: "auth.user.onboard", Status: "success", CreatedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	login := storage.EntraLogin{Directory: directory, UserID: userID, Subject: "entra:" + directory.TenantID + ":" + entraTestUser,
		ObjectID: entraTestUser, SessionHash: entraTokenHash(handle), Now: now, ExpiresAt: now.Add(time.Hour)}
	if status, err := db.CompleteEntraLogin(ctx, login); err != nil || status != "active" {
		t.Fatalf("original session = %s, %v", status, err)
	}
	if err := db.DeleteServiceAccount("test-recovery"); err != nil {
		t.Fatal(err)
	}
	var key string
	result, err := RecoverEntraAuthOffline(ctx, db, "INC-2002", nil, func(raw string) error {
		key = raw
		return nil
	})
	if err != nil || result.Generation != generation+1 || !strings.HasPrefix(key, "srk_") {
		t.Fatalf("offline recovery = %+v, %v", result, err)
	}
	if after, err := db.GetSettingContext(ctx, systemSettingsStoreKey); err != nil || raw != after {
		t.Fatal("recovery changed the stored settings without a provider replacement")
	}
	secret, err := authSessionSecret(settings)
	if err != nil {
		t.Fatal(err)
	}
	cookieResponse := httptest.NewRecorder()
	if err := s.setEntraCookie(cookieResponse, settings, secret, entraSessionCookie, handle, "/", login.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	request.AddCookie(findResponseCookie(t, cookieResponse.Result().Cookies(), entraCookie(settings, entraSessionCookie)))
	response := httptest.NewRecorder()
	s.mux.ServeHTTP(response, request)
	var auth AuthStatusResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &auth) != nil || auth.Authenticated || auth.SessionStatus != "revoked" {
		t.Fatalf("pre-recovery session can still authenticate: %d %s", response.Code, response.Body.String())
	}
	for _, check := range []struct {
		path string
		want int
	}{
		{"/api/v1/system/settings", http.StatusOK},
		{"/api/v1/auth/directory-mappings", http.StatusOK},
		{"/api/v1/auth/audit-events", http.StatusOK},
		{"/api/v1/projects", http.StatusForbidden},
	} {
		request := httptest.NewRequest(http.MethodGet, check.path, nil)
		request.Header.Set("X-APEXLoad-API-Key", key)
		response := httptest.NewRecorder()
		s.mux.ServeHTTP(response, request)
		if response.Code != check.want {
			t.Errorf("%s returned %d, want %d", check.path, response.Code, check.want)
		}
	}
}
