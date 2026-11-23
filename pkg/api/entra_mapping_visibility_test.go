package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestEntraMappingWriteUsesCurrentActorToProjectResponse(t *testing.T) {
	server, store := newEntraGovernanceTestServer(t)
	ctx := context.Background()
	settings, generation, err := resolveEntraAuthority(ctx, server.authSettingsForRequest(), store)
	if err != nil {
		t.Fatal(err)
	}
	directory := entraDirectory(settings, generation)
	now := time.Now().UTC()
	recovery := storage.EntraDirectoryActor{ServiceAccountID: "test-recovery", KeyHash: hashAPIKey(entraGovernanceTestAPIKey)}
	for _, id := range []string{"managed", "losing-access"} {
		if err := store.SaveProject(&storage.Project{ID: id, Name: id}); err != nil {
			t.Fatal(err)
		}
	}
	mapping := storage.DirectoryRoleMapping{ID: "project-map", Cloud: directory.Cloud, TenantID: directory.TenantID,
		SourceType: "group", ExternalID: entraTestGroup, Grants: []storage.DirectoryRoleGrant{
			{ID: "managed-viewer", ScopeType: "project", ScopeID: "managed", Role: RoleViewer},
			{ID: "hidden-viewer", ScopeType: "project", ScopeID: "losing-access", Role: RoleViewer},
		}}
	if _, err := store.MutateDirectoryRoleMapping(ctx, storage.DirectoryMappingMutation{Directory: directory, Mapping: mapping, Actor: recovery,
		Event: &storage.AuditEvent{ID: "mapping", CreatedAt: now}}); err != nil {
		t.Fatal(err)
	}
	const actorID, handle = "mapping-actor", "mapping-actor-session"
	if err := store.OnboardEntraUser(ctx, storage.EntraUserMutation{Directory: directory, Actor: recovery, ObjectID: entraTestUser,
		User: &storage.User{ID: actorID, Active: true}, Now: now, Event: &storage.AuditEvent{ID: "actor", CreatedAt: now},
		Add: []storage.DirectoryRoleGrant{
			{ID: "managed-admin", ScopeType: "project", ScopeID: "managed", Role: RoleProjectAdmin},
			{ID: "obsolete-admin", ScopeType: "project", ScopeID: "losing-access", Role: RoleProjectAdmin},
		}}); err != nil {
		t.Fatal(err)
	}
	expires := now.Add(time.Hour)
	login := storage.EntraLogin{Directory: directory, UserID: actorID, ObjectID: entraTestUser,
		Subject: "entra:" + directory.TenantID + ":" + entraTestUser, SessionHash: entraTokenHash(handle), Now: now, ExpiresAt: expires}
	if status, err := store.CompleteEntraLogin(ctx, login); err != nil || status != "active" {
		t.Fatalf("admit mapping administrator: %q %v", status, err)
	}
	secret, err := authSessionSecret(settings)
	if err != nil {
		t.Fatal(err)
	}
	cookie := httptest.NewRecorder()
	if err := server.setEntraCookie(cookie, settings, secret, entraSessionCookie, handle, "/", expires); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/auth/directory-mappings/"+mapping.ID,
		strings.NewReader(`{"add":[{"scope_type":"project","scope_id":"managed","role":"editor"}]}`))
	request.SetPathValue("id", mapping.ID)
	request.Header.Set("If-Match", `"1"`)
	request.AddCookie(findResponseCookie(t, cookie.Result().Cookies(), entraCookie(settings, entraSessionCookie)))
	resolution, err := resolveRequestAuth(request, settings, store)
	if err != nil || resolution.User == nil || !resolution.User.hasProjectRole("losing-access", RoleProjectAdmin) {
		t.Fatalf("actor was not authorized for both projects at admission: %+v %v", resolution, err)
	}
	request = withAuthenticatedContext(request, resolution)
	if _, err := store.MutateEntraDirectBindings(ctx, storage.EntraUserMutation{Directory: directory, Actor: recovery,
		User: &storage.User{ID: actorID}, Remove: []string{"obsolete-admin"}, Event: &storage.AuditEvent{ID: "revoke", CreatedAt: now}}); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	server.handlePatchEntraDirectoryMapping(response, request)
	var result storage.DirectoryRoleMapping
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil || result.Revision != 2 ||
		result.HiddenGrantCount != 1 || len(result.Grants) != 2 || strings.Contains(response.Body.String(), "losing-access") {
		t.Fatalf("mapping mutation response disclosed a previously manageable grant: %d %s", response.Code, response.Body.String())
	}
	persisted, err := store.GetDirectoryRoleMapping(ctx, directory, mapping.ID)
	if err != nil || len(persisted.Grants) != 3 {
		t.Fatalf("managed edit did not preserve the hidden grant: %+v %v", persisted, err)
	}
}
