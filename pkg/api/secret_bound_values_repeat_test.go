package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/secretstore"
	"github.com/jasonczech/apexload/pkg/storage"
)

const repeatedBoundValueMessage = "is the same as the secret value; bound values are shown in clear"

func requireRepeatedBoundValueRefusal(t *testing.T, label string, response *httptest.ResponseRecorder, value string) {
	t.Helper()
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), repeatedBoundValueMessage) {
		t.Fatalf("%s = %d %s; want 400 %q", label, response.Code, response.Body.String(), repeatedBoundValueMessage)
	}
	if strings.Contains(response.Body.String(), strings.TrimSpace(value)) {
		t.Fatalf("%s refusal echoes the value: %s", label, response.Body.String())
	}
}

// A bound value may not repeat the secret's own value: bound values are
// listed in clear and written unmasked to run evidence. Create and rotate,
// which write the value, refuse it; the editor-only bound values update
// never compares, since a refusal there would tell an editor the value.
func TestBoundValueRepeatingTheSecretValueIsRefused(t *testing.T) {
	server, _, managed, projectID := newProjectSecretAPIServer(t)
	base := "/api/v1/projects/" + projectID + "/secrets"
	ctx := context.Background()

	for _, value := range []string{"pw-same", "pw-same\n"} {
		response := secretAPIRequest(t, server, http.MethodPost, base, map[string]any{
			"secrets": []map[string]any{{"name": "CRM_LOGIN", "value": value, "bound_values": []map[string]string{
				{"name": "domain", "value": "CORP"}, {"name": "username", "value": "pw-same"},
			}}},
		})
		requireRepeatedBoundValueRefusal(t, "create with "+strings.TrimSpace(value), response, value)
		if !strings.Contains(response.Body.String(), "username") {
			t.Fatalf("create refusal does not name the bound value: %s", response.Body.String())
		}
	}
	if _, _, err := managed.Get(ctx, projectID, "CRM_LOGIN"); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatalf("a refused create stored the secret: %v", err)
	}

	create := secretAPIRequest(t, server, http.MethodPost, base, map[string]any{
		"secrets": []map[string]any{{"name": "CRM_LOGIN", "value": "pw-one", "bound_values": []map[string]string{{"name": "username", "value": "svc_load"}}}},
	})
	if create.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", create.Code, create.Body.String())
	}
	revision := decodeBoundValuesPayload(t, create).Secrets[0].BoundValuesRevision
	storedValue := func() string {
		t.Helper()
		value, _, err := managed.Get(ctx, projectID, "CRM_LOGIN")
		if err != nil {
			t.Fatal(err)
		}
		return value
	}

	// A rotation that sends bound values checks them against its new value.
	sent := secretAPIRequest(t, server, http.MethodPut, base+"/CRM_LOGIN", map[string]any{"value": "pw-two",
		"bound_values":                   []map[string]string{{"name": "username", "value": "pw-two"}},
		"expected_bound_values_revision": revision})
	requireRepeatedBoundValueRefusal(t, "rotate sending a repeated bound value", sent, "pw-two")
	// A rotation that keeps them checks its new value against the kept ones.
	for _, value := range []string{"svc_load", " svc_load "} {
		requireRepeatedBoundValueRefusal(t, "rotate to a kept bound value", secretAPIRequest(t, server, http.MethodPut, base+"/CRM_LOGIN", map[string]any{"value": value}), value)
	}
	if value := storedValue(); value != "pw-one" {
		t.Fatalf("a refused rotation changed the value to %q", value)
	}
	if rotate := secretAPIRequest(t, server, http.MethodPut, base+"/CRM_LOGIN", map[string]any{"value": "pw-two"}); rotate.Code != http.StatusOK {
		t.Fatalf("rotate to a new value = %d %s", rotate.Code, rotate.Body.String())
	}

	// Editors cannot read the value, so the bound values update must not
	// confirm a guess of it by refusing.
	edit := secretAPIRequest(t, server, http.MethodPut, base+"/CRM_LOGIN/bound-values", map[string]any{
		"bound_values": []map[string]string{{"name": "username", "value": "pw-two"}}, "expected_bound_values_revision": revision})
	if edit.Code != http.StatusOK {
		t.Fatalf("bound values update = %d %s; it must not compare with the stored value", edit.Code, edit.Body.String())
	}
}

// At application scope the rotation compares with the application row's own
// bound values, which replace the project's.
func TestApplicationSecretRefusesABoundValueRepeatingTheValue(t *testing.T) {
	server, _, appStore := boundValueScopeServer(t)
	scope := storage.ApplicationSecretScopeID("bound-app")
	path := "/api/v1/applications/bound-app/secrets"

	requireRepeatedBoundValueRefusal(t, "application rotate to a kept bound value",
		secretAPIRequest(t, server, http.MethodPut, path+"/SHARED", map[string]any{"value": "app-user"}), "app-user")
	if value, _, err := appStore.Get(context.Background(), scope, "SHARED"); err != nil || value != "pw-SHARED" {
		t.Fatalf("a refused application rotation changed the value: %q %v", value, err)
	}
	if rotate := secretAPIRequest(t, server, http.MethodPut, path+"/SHARED", map[string]any{"value": "project-user"}); rotate.Code != http.StatusOK {
		t.Fatalf("the project row's bound values were compared: %d %s", rotate.Code, rotate.Body.String())
	}
	requireRepeatedBoundValueRefusal(t, "application create", secretAPIRequest(t, server, http.MethodPost, path, map[string]any{
		"secrets": []map[string]any{{"name": "NEW_LOGIN", "value": "dup-pw-9", "bound_values": []map[string]string{{"name": "username", "value": "dup-pw-9"}}}},
	}), "dup-pw-9")
}

type listFailingSecretStore struct {
	secretstore.Store
	replaced bool
}

func (*listFailingSecretStore) List(context.Context, string) ([]secretstore.Metadata, error) {
	return nil, errors.New("simulated listing outage")
}

func (s *listFailingSecretStore) Replace(ctx context.Context, projectID, name, value, actor string) (secretstore.Metadata, error) {
	s.replaced = true
	return s.Store.Replace(ctx, projectID, name, value, actor)
}

// A rotation that keeps the bound values cannot check its new value against
// them when they cannot be read, so it fails closed before writing.
func TestRotationKeepingBoundValuesFailsClosedWhenTheyCannotBeRead(t *testing.T) {
	server, _, managed, projectID := newProjectSecretAPIServer(t)
	base := "/api/v1/projects/" + projectID + "/secrets"
	if create := secretAPIRequest(t, server, http.MethodPost, base, map[string]any{
		"secrets": []map[string]any{{"name": "CRM_LOGIN", "value": "pw-one", "bound_values": []map[string]string{{"name": "username", "value": "svc_load"}}}},
	}); create.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", create.Code, create.Body.String())
	}
	failing := &listFailingSecretStore{Store: managed}
	server.projectSecretStore = failing
	response := secretAPIRequest(t, server, http.MethodPut, base+"/CRM_LOGIN", map[string]any{"value": "pw-two"})
	// 5xx bodies are sanitized to a reference; the reason is logged.
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("rotate with an unreadable listing = %d %s", response.Code, response.Body.String())
	}
	if failing.replaced {
		t.Fatal("the rotation wrote the value without checking the bound values")
	}
	if value, _, _ := managed.Get(context.Background(), projectID, "CRM_LOGIN"); value != "pw-one" {
		t.Fatalf("value = %q; want it unchanged", value)
	}
}
