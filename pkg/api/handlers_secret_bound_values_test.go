package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/importartifact"
	"github.com/jasonczech/apexload/pkg/secretstore"
	"github.com/jasonczech/apexload/pkg/storage"
)

type boundValuesSecretPayload struct {
	Secret  secretstore.Metadata   `json:"secret"`
	Secrets []secretstore.Metadata `json:"secrets"`
}

func decodeBoundValuesPayload(t *testing.T, response *httptest.ResponseRecorder) boundValuesSecretPayload {
	t.Helper()
	var payload boundValuesSecretPayload
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode %s: %v", response.Body.String(), err)
	}
	return payload
}

func TestProjectSecretBoundValuesCreateListRotateAndEdit(t *testing.T) {
	server, records, managed, projectID := newProjectSecretAPIServer(t)
	base := "/api/v1/projects/" + projectID + "/secrets"

	for body, want := range map[string]string{
		`{"name":"password","value":"x"}`: "looks like a credential",
		`{"name":"value","value":"x"}`:    "is reserved",
		`{"name":"user","value":" x"}`:    "cannot start or end with whitespace",
		`{"name":"9user","value":"x"}`:    "must start with a letter",
	} {
		var item map[string]any
		_ = json.Unmarshal([]byte(body), &item)
		response := secretAPIRequest(t, server, http.MethodPost, base, map[string]any{
			"secrets": []map[string]any{{"name": "CRM_LOGIN", "value": "pw-one", "bound_values": []map[string]any{item}}},
		})
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), want) {
			t.Fatalf("bound value %s: %d %s; want 400 %q", body, response.Code, response.Body.String(), want)
		}
	}
	override := secretAPIRequest(t, server, http.MethodPost, base, map[string]any{
		"secrets": []map[string]any{{"name": runtimeOverrideSecretPrefix + "G0_X", "value": "pw",
			"bound_values": []map[string]string{{"name": "username", "value": "svc"}}}},
	})
	if override.Code != http.StatusBadRequest {
		t.Fatalf("runtime override prefix with bound values = %d %s", override.Code, override.Body.String())
	}
	conflicting := secretAPIRequest(t, server, http.MethodPost, base, map[string]any{
		"secrets": []map[string]any{
			{"name": "CRM_LOGIN", "value": "pw-one", "bound_values": []map[string]string{{"name": "username", "value": "svc_load"}}},
			{"name": "crm.login", "value": "pw-one", "bound_values": []map[string]string{{"name": "username", "value": "other"}}},
		},
	})
	if conflicting.Code != http.StatusBadRequest || !strings.Contains(conflicting.Body.String(), "conflicting values") {
		t.Fatalf("conflicting bound values in one batch = %d %s", conflicting.Code, conflicting.Body.String())
	}

	create := secretAPIRequest(t, server, http.MethodPost, base, map[string]any{
		"secrets": []map[string]any{{"name": "crm.login", "value": "pw-one", "bound_values": []map[string]string{
			{"name": "UserName", "value": "svc_load"}, {"name": "domain", "value": "CORP"},
		}}},
	})
	if create.Code != http.StatusCreated || strings.Contains(create.Body.String(), "pw-one") {
		t.Fatalf("create = %d %s", create.Code, create.Body.String())
	}
	created := decodeBoundValuesPayload(t, create).Secrets[0]
	if len(created.BoundValues) != 2 || created.BoundValues[1] != (secretstore.BoundValue{Name: "username", Value: "svc_load"}) {
		t.Fatalf("created bound values = %#v", created.BoundValues)
	}

	list := secretAPIRequest(t, server, http.MethodGet, base, nil)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"svc_load"`) || strings.Contains(list.Body.String(), "pw-one") ||
		!strings.Contains(list.Body.String(), `"bound_values_supported":true`) {
		t.Fatalf("list = %d %s", list.Code, list.Body.String())
	}
	status := secretAPIRequest(t, server, http.MethodPost, base+"/status", map[string]any{"names": []string{"CRM_LOGIN"}})
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"svc_load"`) {
		t.Fatalf("status = %d %s", status.Code, status.Body.String())
	}

	// Rotation without bound values keeps them.
	if rotate := secretAPIRequest(t, server, http.MethodPut, base+"/CRM_LOGIN", map[string]any{"value": "pw-two"}); rotate.Code != http.StatusOK ||
		len(decodeBoundValuesPayload(t, rotate).Secret.BoundValues) != 2 {
		t.Fatalf("plain rotate = %d %s", rotate.Code, rotate.Body.String())
	}
	if rotate := secretAPIRequest(t, server, http.MethodPut, base+"/CRM_LOGIN", map[string]any{"value": "pw-three", "bound_values": []any{}}); rotate.Code != http.StatusBadRequest ||
		!strings.Contains(rotate.Body.String(), "requires a current bound values revision") {
		t.Fatalf("rotate with bound values and no revision = %d %s", rotate.Code, rotate.Body.String())
	}
	if rotate := secretAPIRequest(t, server, http.MethodPut, base+"/CRM_LOGIN", map[string]any{"value": "pw-three", "bound_values": []any{},
		"expected_bound_values_revision": secretstore.BoundValuesRevision(nil)}); rotate.Code != http.StatusConflict {
		t.Fatalf("rotate with stale revision = %d %s", rotate.Code, rotate.Body.String())
	}
	if value, _, _ := managed.Get(context.Background(), projectID, "CRM_LOGIN"); value != "pw-two" {
		t.Fatalf("stale rotation changed the value to %q", value)
	}
	rotated := secretAPIRequest(t, server, http.MethodPut, base+"/CRM_LOGIN", map[string]any{"value": "pw-three",
		"bound_values":                   []map[string]string{{"name": "username", "value": "svc_two"}},
		"expected_bound_values_revision": created.BoundValuesRevision})
	if rotated.Code != http.StatusOK {
		t.Fatalf("rotate with bound values = %d %s", rotated.Code, rotated.Body.String())
	}
	afterRotate := decodeBoundValuesPayload(t, rotated).Secret
	if len(afterRotate.BoundValues) != 1 || afterRotate.BoundValues[0].Value != "svc_two" {
		t.Fatalf("rotated bound values = %#v", afterRotate.BoundValues)
	}

	// The edit route changes only the bound values.
	edit := base + "/CRM_LOGIN/bound-values"
	if response := secretAPIRequest(t, server, http.MethodPut, edit, map[string]any{"bound_values": []any{}}); response.Code != http.StatusBadRequest {
		t.Fatalf("edit without revision = %d %s", response.Code, response.Body.String())
	}
	if response := secretAPIRequest(t, server, http.MethodPut, edit, map[string]any{"boundValues": []any{},
		"expected_bound_values_revision": afterRotate.BoundValuesRevision}); response.Code != http.StatusBadRequest ||
		!strings.Contains(response.Body.String(), "bound_values is required") {
		t.Fatalf("edit without bound_values = %d %s", response.Code, response.Body.String())
	}
	if response := secretAPIRequest(t, server, http.MethodPut, base+"/"+runtimeOverrideSecretPrefix+"G1_X/bound-values", map[string]any{"bound_values": []any{},
		"expected_bound_values_revision": secretstore.BoundValuesRevision(nil)}); response.Code != http.StatusBadRequest ||
		!strings.Contains(response.Body.String(), "reserved") {
		t.Fatalf("edit of a reserved runtime credential = %d %s", response.Code, response.Body.String())
	}
	if response := secretAPIRequest(t, server, http.MethodPut, edit, map[string]any{"bound_values": []any{},
		"expected_bound_values_revision": created.BoundValuesRevision}); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "refresh the secret") {
		t.Fatalf("edit with stale revision = %d %s", response.Code, response.Body.String())
	}
	updated := secretAPIRequest(t, server, http.MethodPut, edit, map[string]any{
		"bound_values":                   []map[string]string{{"name": "username", "value": "svc_three"}, {"name": "tenant", "value": "eu"}},
		"expected_bound_values_revision": afterRotate.BoundValuesRevision,
	})
	if updated.Code != http.StatusOK || strings.Contains(updated.Body.String(), "pw-three") {
		t.Fatalf("edit = %d %s", updated.Code, updated.Body.String())
	}
	if value, _, _ := managed.Get(context.Background(), projectID, "CRM_LOGIN"); value != "pw-three" {
		t.Fatalf("bound values edit changed the secret value to %q", value)
	}
	if response := secretAPIRequest(t, server, http.MethodPut, base+"/MISSING/bound-values", map[string]any{"bound_values": []any{},
		"expected_bound_values_revision": secretstore.BoundValuesRevision(nil)}); response.Code != http.StatusNotFound {
		t.Fatalf("edit of a missing secret = %d %s", response.Code, response.Body.String())
	}

	events, err := records.ListAuditEvents(storage.AuditEventFilter{ProjectID: projectID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	foundEdit, foundRotation := false, false
	for _, event := range events {
		encoded, _ := json.Marshal(event)
		for _, value := range []string{"svc_load", "svc_two", "svc_three", "pw-one", "pw-three"} {
			if strings.Contains(string(encoded), value) {
				t.Fatalf("audit event %s recorded value %q: %s", event.Action, value, encoded)
			}
		}
		if event.Action == "project_secret.rotate" && event.Status == "success" && strings.Contains(string(encoded), `"bound_values_removed":["domain"]`) {
			foundRotation = true
		}
		if event.Action == "project_secret.bound_values.update" && event.Status == "success" {
			foundEdit = true
			if !strings.Contains(string(encoded), `"bound_values_added":["tenant"]`) || !strings.Contains(string(encoded), `"bound_values_changed":["username"]`) {
				t.Fatalf("bound values audit details = %s", encoded)
			}
		}
	}
	if !foundEdit {
		t.Fatal("bound values edit was not audited")
	}
	if !foundRotation {
		t.Fatal("a rotation that replaced bound values did not audit their names")
	}
}

func TestProjectSecretBoundValuesEditRequiresSharedUsageAcknowledgement(t *testing.T) {
	server, _, _, projectID := newProjectSecretAPIServer(t)
	base := "/api/v1/projects/" + projectID + "/secrets"
	create := secretAPIRequest(t, server, http.MethodPost, base, map[string]any{
		"secrets": []map[string]any{{"name": "CRM_LOGIN", "value": "pw", "bound_values": []map[string]string{{"name": "username", "value": "svc"}}}},
	})
	if create.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", create.Code, create.Body.String())
	}
	revision := decodeBoundValuesPayload(t, create).Secrets[0].BoundValuesRevision
	for _, id := range []string{"bound-one", "bound-two"} {
		script := &dsl.Script{ID: id, Name: id, Version: "1", Protocol: "http", ProjectID: projectID,
			Config:  dsl.ScriptConfig{BaseURL: "https://example.test", HTTP: dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: "svc", Password: "{{secret.CRM_LOGIN}}"}}},
			Actions: []dsl.Action{{Name: "Call", Type: "request", Target: "/"}}}
		if _, err := server.runner.StoreScriptDurable(script); err != nil {
			t.Fatal(err)
		}
	}
	edit := base + "/CRM_LOGIN/bound-values"
	body := map[string]any{"bound_values": []map[string]string{{"name": "username", "value": "svc_two"}}, "expected_bound_values_revision": revision}
	if response := secretAPIRequest(t, server, http.MethodPut, edit, body); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "usage revision") {
		t.Fatalf("shared edit without usage = %d %s", response.Code, response.Body.String())
	}
	usageResponse := secretAPIRequest(t, server, http.MethodGet, base+"/CRM_LOGIN/usage", nil)
	var usage projectSecretUsage
	if err := json.Unmarshal(usageResponse.Body.Bytes(), &usage); err != nil || usage.ConsumerCount != 2 {
		t.Fatalf("usage = %s, %v", usageResponse.Body.String(), err)
	}
	body["expected_usage_revision"] = usage.UsageRevision
	if response := secretAPIRequest(t, server, http.MethodPut, edit, body); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "acknowledgement") {
		t.Fatalf("shared edit without acknowledgement = %d %s", response.Code, response.Body.String())
	}
	body["acknowledge_shared_usage"] = true
	if response := secretAPIRequest(t, server, http.MethodPut, edit, body); response.Code != http.StatusOK {
		t.Fatalf("acknowledged shared edit = %d %s", response.Code, response.Body.String())
	}
}

func TestProjectSecretBoundValuesEditAuditFailureLeavesRowUnchanged(t *testing.T) {
	server, records, managed, projectID := newProjectSecretAPIServer(t)
	base := "/api/v1/projects/" + projectID + "/secrets"
	create := secretAPIRequest(t, server, http.MethodPost, base, map[string]any{
		"secrets": []map[string]any{{"name": "CRM_LOGIN", "value": "pw", "bound_values": []map[string]string{{"name": "username", "value": "svc"}}}},
	})
	revision := decodeBoundValuesPayload(t, create).Secrets[0].BoundValuesRevision
	server.store = storeOverlay(&selectiveAuditFailureStore{Store: records, action: "project_secret.bound_values.update", status: "pending"})
	response := secretAPIRequest(t, server, http.MethodPut, base+"/CRM_LOGIN/bound-values", map[string]any{
		"bound_values": []map[string]string{{"name": "username", "value": "svc_two"}}, "expected_bound_values_revision": revision})
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("edit with failing audit = %d %s", response.Code, response.Body.String())
	}
	if _, metadata, _ := managed.Get(context.Background(), projectID, "CRM_LOGIN"); metadata.BoundValuesRevision != revision {
		t.Fatalf("edit with failing audit changed the bound values: %#v", metadata.BoundValues)
	}
}

func TestApplicationSecretBoundValuesAuthorizationAndScope(t *testing.T) {
	records, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = records.Close() })
	now := time.Now().UTC()
	if err := records.SaveProject(&storage.Project{ID: "bound-project", Name: "Bound", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := records.SaveApplication(&storage.Application{ID: "bound-app", ProjectID: "bound-project", Name: "Bound app", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{Key: bytes.Repeat([]byte{0x45}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	projectStore := &secretstore.DatabaseStore{Records: records, Wrapper: wrapper}
	appStore := &secretstore.DatabaseStore{Records: storage.ApplicationSecretStorage{SQLiteStore: records}, Wrapper: wrapper}
	server := NewServer(ServerConfig{Store: records, ProjectSecretStore: projectStore, ApplicationSecretStore: appStore})
	enableTrustedHeaderAuth(t, server)
	for _, role := range []struct{ subject, role string }{{"viewer", RoleViewer}, {"editor", RoleEditor}, {"admin", RoleProjectAdmin}} {
		if err := records.SaveUser(&storage.User{ID: role.subject, Subject: role.subject, Active: true, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := records.SaveUserRoleBinding(&storage.UserRoleBinding{ID: role.subject + "-binding", UserID: role.subject,
			ScopeType: "project", ScopeID: "bound-project", Role: role.role, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := projectStore.CreateWithBoundValues(context.Background(), "bound-project", "PROJECT_ONLY", "pw",
		[]secretstore.BoundValue{{Name: "username", Value: "project-user"}}, "admin"); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/applications/bound-app/secrets"
	create := secretAPIRequestAsSubject(t, server, http.MethodPost, path, "editor", map[string]any{
		"secrets": []map[string]any{{"name": "CRM_LOGIN", "value": "app-pw", "bound_values": []map[string]string{{"name": "username", "value": "app-user"}}}},
	})
	if create.Code != http.StatusCreated {
		t.Fatalf("editor create = %d %s", create.Code, create.Body.String())
	}
	revision := decodeBoundValuesPayload(t, create).Secrets[0].BoundValuesRevision
	edit := path + "/CRM_LOGIN/bound-values"
	body := map[string]any{"bound_values": []map[string]string{{"name": "username", "value": "app-user-2"}}, "expected_bound_values_revision": revision}
	if response := secretAPIRequestAsSubject(t, server, http.MethodPut, edit, "viewer", body); response.Code != http.StatusForbidden {
		t.Fatalf("viewer edit = %d %s", response.Code, response.Body.String())
	}
	if response := secretAPIRequestAsSubject(t, server, http.MethodPut, path+"/CRM_LOGIN", "editor", map[string]any{"value": "editor-must-not-rotate"}); response.Code != http.StatusForbidden {
		t.Fatalf("editor rotate = %d %s", response.Code, response.Body.String())
	}
	if response := secretAPIRequestAsSubject(t, server, http.MethodPut, edit, "editor", body); response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), "app-user-2") {
		t.Fatalf("editor edit = %d %s", response.Code, response.Body.String())
	}
	inherited := secretAPIRequestAsSubject(t, server, http.MethodPut, path+"/PROJECT_ONLY/bound-values", "editor", map[string]any{
		"bound_values": []any{}, "expected_bound_values_revision": secretstore.BoundValuesRevision([]secretstore.BoundValue{{Name: "username", Value: "project-user"}})})
	if inherited.Code != http.StatusNotFound || !strings.Contains(inherited.Body.String(), "override it in the application first") {
		t.Fatalf("edit of an inherited project secret = %d %s", inherited.Code, inherited.Body.String())
	}
	if _, metadata, _ := projectStore.Get(context.Background(), "bound-project", "PROJECT_ONLY"); len(metadata.BoundValues) != 1 {
		t.Fatalf("application edit reached the project row: %#v", metadata.BoundValues)
	}
	serviceRequest := httptest.NewRequest(http.MethodPut, edit, strings.NewReader(`{"bound_values":[],"expected_bound_values_revision":"x"}`))
	serviceRequest.Header.Set("Content-Type", "application/json")
	serviceRequest.SetPathValue("id", "bound-app")
	serviceRequest.SetPathValue("name", "CRM_LOGIN")
	serviceRequest = withAuthenticatedContext(serviceRequest, authResolution{ServiceAccount: &AuthenticatedServiceAccount{ID: "service-account"}})
	serviceResponse := httptest.NewRecorder()
	server.handleUpdateApplicationSecretBoundValues(serviceResponse, serviceRequest)
	if serviceResponse.Code != http.StatusForbidden {
		t.Fatalf("service account edit = %d %s", serviceResponse.Code, serviceResponse.Body.String())
	}
}

// Create and rotate refuse a bound value equal to the secret value written in
// the same request (bound values are listed in clear); the editor-only bound
// values PUT carries no value and is not checked.
func TestProjectSecretBoundValuesRefuseTheSecretValueAtCreateAndRotate(t *testing.T) {
	server, _, managed, projectID := newProjectSecretAPIServer(t)
	base := "/api/v1/projects/" + projectID + "/secrets"

	refused := secretAPIRequest(t, server, http.MethodPost, base, map[string]any{
		"secrets": []map[string]any{{"name": "CRM_LOGIN", "value": "pw-one", "bound_values": []map[string]string{
			{"name": "username", "value": "pw-one"}}}},
	})
	if refused.Code != http.StatusBadRequest || !strings.Contains(refused.Body.String(), `bound value \"username\" is the same as the secret value`) ||
		strings.Contains(refused.Body.String(), "pw-one") {
		t.Fatalf("create with the value as a bound value = %d %s; want 400 without the value", refused.Code, refused.Body.String())
	}
	if _, _, err := managed.Get(context.Background(), projectID, "CRM_LOGIN"); err == nil {
		t.Fatal("refused create stored the secret")
	}

	create := secretAPIRequest(t, server, http.MethodPost, base, map[string]any{
		"secrets": []map[string]any{{"name": "CRM_LOGIN", "value": "pw-one", "bound_values": []map[string]string{
			{"name": "username", "value": "svc_load"}}}},
	})
	if create.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", create.Code, create.Body.String())
	}
	created := decodeBoundValuesPayload(t, create).Secrets[0]

	rotate := secretAPIRequest(t, server, http.MethodPut, base+"/CRM_LOGIN", map[string]any{"value": "pw-two",
		"bound_values":                   []map[string]string{{"name": "username", "value": "pw-two"}},
		"expected_bound_values_revision": created.BoundValuesRevision})
	if rotate.Code != http.StatusBadRequest || !strings.Contains(rotate.Body.String(), "is the same as the secret value") ||
		strings.Contains(rotate.Body.String(), "pw-two") {
		t.Fatalf("rotate with the new value as a bound value = %d %s; want 400 without the value", rotate.Code, rotate.Body.String())
	}
	if value, _, _ := managed.Get(context.Background(), projectID, "CRM_LOGIN"); value != "pw-one" {
		t.Fatalf("refused rotation changed the value to %q", value)
	}

	// The previous value as a bound value is not the value written by this
	// request, and the editor-only PUT is not checked (decision).
	edit := secretAPIRequest(t, server, http.MethodPut, base+"/CRM_LOGIN/bound-values", map[string]any{
		"bound_values":                   []map[string]string{{"name": "username", "value": "pw-one"}},
		"expected_bound_values_revision": created.BoundValuesRevision,
	})
	if edit.Code != http.StatusOK {
		t.Fatalf("editor-only bound values PUT = %d %s; want 200", edit.Code, edit.Body.String())
	}
}
