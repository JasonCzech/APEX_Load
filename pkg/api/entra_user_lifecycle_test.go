package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestEntraUserDisableReauthorizesAnAdmittedActor(t *testing.T) {
	t.Setenv("APEXLOAD_ENV", "production")
	t.Setenv("APEXLOAD_ENTRA_TENANT_ID", entraTestTenant)
	t.Setenv("APEXLOAD_ENTRA_CLIENT_ID", entraTestClient)
	t.Setenv("APEXLOAD_ENTRA_CLIENT_SECRET", "test-client-secret")
	t.Setenv("APEXLOAD_AUTH_SESSION_SECRET", strings.Repeat("s", 32))
	t.Setenv("APEXLOAD_ENTRA_REDIRECT_URL", "https://apexload.test/api/v1/auth/callback")
	t.Setenv("APEXLOAD_ENTRA_LOGOUT_URL", "https://apexload.test/?signed_out=1")
	t.Setenv("APEXLOAD_ENTRA_ADMIN_GROUP_ID", entraTestGroup)
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2})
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
	now := time.Now().UTC()
	const handle = "valid-session-handle"
	tokenHash := entraTokenHash(handle)
	admin := storage.EntraLogin{
		Directory: entraDirectory(settings, generation), UserID: "entra-admin", Subject: "entra:" + entraTestTenant + ":" + entraTestUser,
		ObjectID: entraTestUser, SessionHash: tokenHash, AllowJIT: true, Now: now, ExpiresAt: now.Add(time.Hour),
		Observations: []storage.EntraObservation{{Kind: "token_group", ExternalIDs: []string{entraTestGroup},
			Available: true, IssuedAt: now, ExpiresAt: now.Add(time.Hour), Sequence: 1}},
	}
	if status, err := store.CompleteEntraLogin(ctx, admin); err != nil || status != "active" {
		t.Fatalf("admit administrator: %s %v", status, err)
	}
	target := &storage.User{ID: "target", Subject: "legacy-target", Email: "current@example.test", DisplayName: "Current name", Active: true, CreatedAt: now, UpdatedAt: now}
	if err := store.SaveUser(target); err != nil {
		t.Fatal(err)
	}
	secret, err := authSessionSecret(settings)
	if err != nil {
		t.Fatal(err)
	}
	reply := httptest.NewRecorder()
	if err := server.setEntraCookie(reply, settings, secret, entraSessionCookie, handle, "/", admin.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/users/target/disable", nil)
	req.SetPathValue("id", target.ID)
	req.AddCookie(findResponseCookie(t, reply.Result().Cookies(), entraCookie(settings, entraSessionCookie)))
	session, _, err := resolveEntraSession(req, settings, generation, store)
	if err != nil || session.User == nil {
		t.Fatalf("resolve first admission: %+v %v", session, err)
	}
	req = withAuthenticatedContext(req, authResolution{User: authenticatedEntraUser(session), EntraGeneration: generation})
	entraProfile := admin
	entraProfile.UserID = "entra-profile"
	entraProfile.ObjectID = "75aff1e2-1a5b-49df-8d3d-86a36beee870"
	entraProfile.Subject = "entra:" + entraTestTenant + ":" + entraProfile.ObjectID
	entraProfile.SessionHash = "other-session"
	entraProfile.Name = "Current name"
	entraProfile.Email = "current@example.test"
	if status, err := store.CompleteEntraLogin(ctx, entraProfile); err != nil || status != "active" {
		t.Fatalf("admit Entra profile: %s %v", status, err)
	}
	for _, profileID := range []string{entraProfile.UserID, target.ID} {
		for _, scenario := range []struct {
			body, email, name string
		}{
			{body: `{}`, email: "current@example.test", name: "Current name"},
			{body: `{"email":"","display_name":""}`},
		} {
			patch := httptest.NewRequestWithContext(req.Context(), http.MethodPatch, "/api/v1/auth/users/"+profileID, strings.NewReader(scenario.body))
			patch.SetPathValue("id", profileID)
			patch.AddCookie(findResponseCookie(t, reply.Result().Cookies(), entraCookie(settings, entraSessionCookie)))
			out := httptest.NewRecorder()
			server.handleUpdateUser(out, patch)
			if out.Code != http.StatusOK {
				t.Fatalf("profile patch %s: %d %s", scenario.body, out.Code, out.Body.String())
			}
			updated, err := store.GetUser(profileID)
			if err != nil || updated.Email != scenario.email || updated.DisplayName != scenario.name {
				t.Fatalf("profile patch %s persisted %+v, %v", scenario.body, updated, err)
			}
		}
	}
	if err := store.RevokeEntraSession(ctx, tokenHash); err != nil {
		t.Fatal(err)
	}
	result := httptest.NewRecorder()
	server.handleDisableUser(result, req)
	if result.Code != http.StatusForbidden {
		t.Fatalf("in-flight request after actor revocation: %d %s", result.Code, result.Body.String())
	}
	persisted, err := store.GetUser(target.ID)
	if err != nil || !persisted.Active {
		t.Fatalf("denied disable affected target: %+v %v", persisted, err)
	}
}
