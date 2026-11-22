package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestEntraEffectiveAccessRequiresActiveIdentityInCurrentDirectory(t *testing.T) {
	server, store := newEntraGovernanceTestServer(t)
	const usersPath = "/api/v1/auth/users"
	request := func(method, path, body string, wantStatus int, dst any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-APEXLoad-API-Key", entraGovernanceTestAPIKey)
		res := httptest.NewRecorder()
		server.mux.ServeHTTP(res, req)
		if res.Code != wantStatus {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, res.Code, wantStatus, res.Body.String())
		}
		if dst != nil {
			if err := json.Unmarshal(res.Body.Bytes(), dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	var user storage.User
	request(http.MethodPost, usersPath+"/onboard", `{"entra_object_id":"`+entraTestUser+
		`","bindings":[{"scope_type":"global","role":"viewer"}]}`, http.StatusCreated, &user)
	userPath := usersPath + "/" + user.ID
	checkAccess := func(id string, allowed bool) {
		t.Helper()
		var access AuthEffectiveAccessResponse
		request(http.MethodGet, "/api/v1/auth/effective-access/principal?principal_type=user&principal_id="+id, "", http.StatusOK, &access)
		if count := countAllowedOps(access); (count > 0) != allowed || len(access.Resources) == 0 {
			t.Fatalf("user %s has %d allowed operations, want access=%t", id, count, allowed)
		}
	}
	checkBindingInspection := func() {
		t.Helper()
		var inspected storage.User
		request(http.MethodGet, userPath, "", http.StatusOK, &inspected)
		if len(inspected.Bindings) != 1 || inspected.Bindings[0].Role != RoleViewer {
			t.Fatalf("direct grant is missing from the inspector: %+v", inspected.Bindings)
		}
	}

	checkAccess(user.ID, true)
	request(http.MethodPost, userPath+"/disable", "", http.StatusOK, nil)
	checkAccess(user.ID, false)
	checkBindingInspection()
	request(http.MethodPost, userPath+"/enable", "", http.StatusOK, nil)
	checkAccess(user.ID, true)
	settings := server.runner.GetSystemSettings()
	settings.Auth.EntraTenantID = "c81f84e7-8166-42f5-ba8e-1ba935708a35"
	if _, err := server.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatal(err)
	}
	checkAccess(user.ID, false)
	checkBindingInspection()

	now := time.Now().UTC()
	legacy := &storage.User{ID: "simulated-legacy-user", Subject: "simulated-legacy-subject", Active: true, CreatedAt: now, UpdatedAt: now}
	if err := store.SaveUserWithRoleBindings(legacy, []*storage.UserRoleBinding{{ID: "simulated-legacy-viewer", UserID: legacy.ID,
		ScopeType: "global", Role: RoleViewer, CreatedAt: now, UpdatedAt: now}}); err != nil {
		t.Fatal(err)
	}
	checkAccess(legacy.ID, false)
	settings.Auth = normalizeAuthSettings(AuthSettings{Mode: authModeTrustedHeaders, TrustedProxyCIDRs: []string{"192.0.2.0/24"}})
	if _, err := server.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatal(err)
	}
	checkAccess(legacy.ID, true)
	checkAccess(user.ID, false)
	checkBindingInspection()
}
