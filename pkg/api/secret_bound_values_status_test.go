package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/importartifact"
	"github.com/jasonczech/apexload/pkg/secretstore"
	"github.com/jasonczech/apexload/pkg/storage"
)

// The replay preflight a readiness check
// (or a debug start) hands the Script Editor lists required_secrets the
// editor then probes verbatim at POST /projects/{id}/secrets/status
// (ScriptEditor.tsx requiredProjectSecretNames). Every name the server's own
// preflight lists must be accepted by that probe, or the editor's secret
// status goes 'unavailable' and Debug waits forever.
func TestSecretStatusAnswersThePreflightsBoundValueKeys(t *testing.T) {
	server, _, _, projectID := newProjectSecretAPIServer(t)
	create := secretAPIRequest(t, server, http.MethodPost, "/api/v1/projects/"+projectID+"/secrets", map[string]any{
		"secrets": []map[string]any{{
			"name": "CRM_LOGIN", "value": "pw-secret",
			"bound_values": []map[string]string{{"name": "username", "value": "svc_load"}},
		}},
	})
	if create.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", create.Code, create.Body.String())
	}
	script := boundValuesRuntimeScript("bound-values-debug", projectID, map[string]string{
		"X-User":        "{{secret.CRM_LOGIN:username}}",
		"Authorization": "{{secret.CRM_LOGIN}}",
	})
	if _, err := server.runner.StoreScriptDurable(script); err != nil {
		t.Fatal(err)
	}

	// "Check readiness" on a saved script: POST /scripts/{id}/validate.
	validation := secretAPIRequest(t, server, http.MethodPost, "/api/v1/scripts/"+script.ID+"/validate", map[string]any{})
	if validation.Code != http.StatusOK {
		t.Fatalf("validate = %d %s", validation.Code, validation.Body.String())
	}
	var payload struct {
		Preflight *struct {
			Valid           bool     `json:"valid"`
			RequiredSecrets []string `json:"required_secrets"`
			MissingSecrets  []string `json:"missing_secrets"`
		} `json:"preflight"`
	}
	if err := json.Unmarshal(validation.Body.Bytes(), &payload); err != nil || payload.Preflight == nil {
		t.Fatalf("decode validation %s: %v", validation.Body.String(), err)
	}
	if !slices.Contains(payload.Preflight.RequiredSecrets, "CRM_LOGIN:username") {
		t.Fatalf("preflight required_secrets = %q; want the bound value key listed", payload.Preflight.RequiredSecrets)
	}

	// The editor probes exactly the preflight's required_secrets.
	status := secretAPIRequest(t, server, http.MethodPost, "/api/v1/projects/"+projectID+"/secrets/status", map[string]any{
		"names": payload.Preflight.RequiredSecrets,
	})
	if status.Code != http.StatusOK {
		t.Fatalf("project secret status probe of the preflight's own required_secrets %q = %d %s\n"+
			"=> ScriptEditor's probe .catch() sets state 'unavailable'; replayStartGate waits: "+
			"'Project secret status is temporarily unavailable. Retry the credential check before running.'",
			payload.Preflight.RequiredSecrets, status.Code, status.Body.String())
	}
	var statusPayload struct {
		Secrets []projectSecretStatus `json:"secrets"`
	}
	if err := json.Unmarshal(status.Body.Bytes(), &statusPayload); err != nil {
		t.Fatalf("decode status %s: %v", status.Body.String(), err)
	}
	for _, secret := range statusPayload.Secrets {
		if !secret.Configured {
			t.Fatalf("configured secret reported unconfigured: %#v", statusPayload.Secrets)
		}
	}
}

// A bound value key the secret lacks, or of a secret that does not exist, is
// answered as not configured (never a 400), and an invalid key is refused.
func TestSecretStatusReportsMissingBoundValueKeys(t *testing.T) {
	server, _, _, projectID := newProjectSecretAPIServer(t)
	create := secretAPIRequest(t, server, http.MethodPost, "/api/v1/projects/"+projectID+"/secrets", map[string]any{
		"secrets": []map[string]any{{"name": "CRM_LOGIN", "value": "pw", "bound_values": []map[string]string{{"name": "username", "value": "svc"}}}},
	})
	if create.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", create.Code, create.Body.String())
	}
	status := secretAPIRequest(t, server, http.MethodPost, "/api/v1/projects/"+projectID+"/secrets/status", map[string]any{
		"names": []string{"crm.login:UserName", "CRM_LOGIN:domain", "OTHER:username"},
	})
	if status.Code != http.StatusOK {
		t.Fatalf("status = %d %s", status.Code, status.Body.String())
	}
	var payload struct {
		Secrets []projectSecretStatus `json:"secrets"`
	}
	if err := json.Unmarshal(status.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, secret := range payload.Secrets {
		got[secret.Name] = secret.Configured
	}
	want := map[string]bool{"CRM_LOGIN:username": true, "CRM_LOGIN:domain": false, "OTHER:username": false}
	if len(got) != len(want) {
		t.Fatalf("statuses = %#v; want %#v", got, want)
	}
	for name, configured := range want {
		if got[name] != configured {
			t.Fatalf("statuses = %#v; want %#v", got, want)
		}
	}
	if bad := secretAPIRequest(t, server, http.MethodPost, "/api/v1/projects/"+projectID+"/secrets/status", map[string]any{
		"names": []string{"CRM_LOGIN:user:name"},
	}); bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid key status = %d %s", bad.Code, bad.Body.String())
	}
}

// boundValueScopeServer has project and application secret stores over one
// database: SHARED has a project row with username and domain and an
// application row with username only; PROJECT_ONLY has a project row.
func boundValueScopeServer(t *testing.T) (*Server, *secretstore.DatabaseStore, *secretstore.DatabaseStore) {
	t.Helper()
	records, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "bound-scope.db"))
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
	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{Key: bytes.Repeat([]byte{0x47}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	projectStore := &secretstore.DatabaseStore{Records: records, Wrapper: wrapper}
	appStore := &secretstore.DatabaseStore{Records: storage.ApplicationSecretStorage{SQLiteStore: records}, Wrapper: wrapper}
	ctx := context.Background()
	mustCreate := func(store *secretstore.DatabaseStore, scope, name string, bound ...secretstore.BoundValue) {
		t.Helper()
		canonical, err := secretstore.CanonicalBoundValues(name, bound)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateWithBoundValues(ctx, scope, name, "pw-"+name, canonical, "editor"); err != nil {
			t.Fatal(err)
		}
	}
	mustCreate(projectStore, "bound-project", "SHARED", secretstore.BoundValue{Name: "username", Value: "project-user"}, secretstore.BoundValue{Name: "domain", Value: "CORP"})
	mustCreate(appStore, storage.ApplicationSecretScopeID("bound-app"), "SHARED", secretstore.BoundValue{Name: "username", Value: "app-user"})
	mustCreate(projectStore, "bound-project", "PROJECT_ONLY", secretstore.BoundValue{Name: "username", Value: "p-user"})
	return NewServer(ServerConfig{Store: records, ProjectSecretStore: projectStore, ApplicationSecretStore: appStore}), projectStore, appStore
}

// The application status endpoint answers a bound value key from the row
// that answers its secret, as runs resolve it: an application row without
// the field is missing even when the project row has it.
func TestApplicationSecretStatusAnswersBoundValueKeysFromTheAnsweringRow(t *testing.T) {
	server, _, _ := boundValueScopeServer(t)
	status := secretAPIRequest(t, server, http.MethodPost, "/api/v1/applications/bound-app/secrets/status", map[string]any{
		"names": []string{"SHARED:username", "SHARED:domain", "PROJECT_ONLY:username", "PROJECT_ONLY:domain", "SHARED"},
	})
	if status.Code != http.StatusOK {
		t.Fatalf("status = %d %s", status.Code, status.Body.String())
	}
	var payload struct {
		Secrets []map[string]any `json:"secrets"`
	}
	if err := json.Unmarshal(status.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	got := map[string]map[string]any{}
	for _, secret := range payload.Secrets {
		got[secret["name"].(string)] = secret
	}
	want := map[string]struct {
		configured bool
		scope      string
	}{
		"SHARED":                {true, "application"},
		"SHARED:username":       {true, "application"},
		"SHARED:domain":         {false, ""},
		"PROJECT_ONLY:username": {true, "project"},
		"PROJECT_ONLY:domain":   {false, ""},
	}
	if len(got) != len(want) {
		t.Fatalf("statuses = %v", got)
	}
	for name, expected := range want {
		entry := got[name]
		configured, _ := entry["configured"].(bool)
		scope, _ := entry["source_scope"].(string)
		if configured != expected.configured || scope != expected.scope {
			t.Errorf("%s = %v; want configured=%v source_scope=%q", name, entry, expected.configured, expected.scope)
		}
	}
}
