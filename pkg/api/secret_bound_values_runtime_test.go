package api

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/secretstore"
)

func boundValuesRuntimeScript(id, projectID string, headers map[string]string) *dsl.Script {
	return &dsl.Script{ID: id, Name: id, Version: "1", Protocol: "http", ProjectID: projectID,
		Config:  dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions: []dsl.Action{{Name: "Call", Type: "request", Target: "/", Headers: headers}}}
}

func TestStartPinsBoundValuesWithTheSecret(t *testing.T) {
	_, _, managed, projectID := newProjectSecretAPIServer(t)
	bound, _ := secretstore.CanonicalBoundValues("CRM_LOGIN", []secretstore.BoundValue{{Name: "username", Value: "svc_load"}})
	if _, err := managed.(secretstore.BoundValuesStore).CreateWithBoundValues(context.Background(), projectID, "CRM_LOGIN", "pw-secret", bound, "editor"); err != nil {
		t.Fatal(err)
	}
	runner := NewTestRunner(1, NewHub(), nil, WithProjectSecretStore(managed))
	newRun := func(id string, headers map[string]string) *ManagedTest {
		run := &ManagedTest{ID: id, ProjectID: projectID, Status: "QUEUED",
			groupSpecs:    []engine.GroupConfig{{Name: "group", Script: boundValuesRuntimeScript(id+"-script", projectID, headers)}},
			Groups:        []TestGroup{{Name: "group"}},
			pinnedSecrets: &runPinnedSecretState{}}
		runner.tests[run.ID] = run
		return run
	}
	run := newRun("bound-run", map[string]string{"X-User": "{{secret.CRM_LOGIN:username}}", "Authorization": "{{secret.CRM_LOGIN}}"})
	if err := runner.validateStartSecretRequirements(run.ID); err != nil {
		t.Fatal(err)
	}
	pins := run.pinnedSecrets.snapshot()[0]
	if pins["CRM_LOGIN"] != "pw-secret" || pins["CRM_LOGIN:username"] != "svc_load" {
		t.Fatalf("pins = %v; want the secret and its bound value pinned together", pins)
	}
	missing := newRun("missing-bound-run", map[string]string{"X-Domain": "{{secret.CRM_LOGIN:domain}}"})
	err := runner.validateStartSecretRequirements(missing.ID)
	if err == nil || !strings.Contains(err.Error(), "bound value(s) not set: CRM_LOGIN:domain") {
		t.Fatalf("start with a missing bound value = %v", err)
	}
}

func TestScriptSecretStatusReportsBoundValues(t *testing.T) {
	server, _, _, projectID := newProjectSecretAPIServer(t)
	create := secretAPIRequest(t, server, http.MethodPost, "/api/v1/projects/"+projectID+"/secrets", map[string]any{
		"secrets": []map[string]any{{"name": "CRM_LOGIN", "value": "pw", "bound_values": []map[string]string{{"name": "username", "value": "svc"}}}},
	})
	if create.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", create.Code, create.Body.String())
	}
	script := boundValuesRuntimeScript("bound-status", projectID, map[string]string{
		"X-User": "{{secret.CRM_LOGIN:username}}", "X-Domain": "{{secret.CRM_LOGIN:domain}}", "X-Other": "{{secret.OTHER:username}}",
	})
	if _, err := server.runner.StoreScriptDurable(script); err != nil {
		t.Fatal(err)
	}
	response := secretAPIRequest(t, server, http.MethodGet, "/api/v1/scripts/"+script.ID+"/secret-status?details=bindings", nil)
	var payload struct {
		Required            []string                    `json:"required"`
		Missing             []string                    `json:"missing"`
		RequiredBoundValues []string                    `json:"required_bound_values"`
		MissingBoundValues  []string                    `json:"missing_bound_values"`
		Bindings            []scriptSecretBindingDetail `json:"bindings"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode %s: %v", response.Body.String(), err)
	}
	if !reflect.DeepEqual(payload.Required, []string{"CRM_LOGIN", "OTHER"}) || !reflect.DeepEqual(payload.Missing, []string{"OTHER"}) {
		t.Fatalf("required/missing = %v / %v", payload.Required, payload.Missing)
	}
	if !reflect.DeepEqual(payload.RequiredBoundValues, []string{"CRM_LOGIN:domain", "CRM_LOGIN:username", "OTHER:username"}) ||
		!reflect.DeepEqual(payload.MissingBoundValues, []string{"CRM_LOGIN:domain", "OTHER:username"}) {
		t.Fatalf("bound values required/missing = %v / %v", payload.RequiredBoundValues, payload.MissingBoundValues)
	}
	for _, binding := range payload.Bindings {
		if binding.Name == "CRM_LOGIN" && !reflect.DeepEqual(binding.ReferencedBoundValues, []string{"domain", "username"}) {
			t.Fatalf("CRM_LOGIN binding = %#v", binding)
		}
	}
	usage := secretAPIRequest(t, server, http.MethodGet, "/api/v1/projects/"+projectID+"/secrets/CRM_LOGIN/usage", nil)
	var counted projectSecretUsage
	if err := json.Unmarshal(usage.Body.Bytes(), &counted); err != nil || counted.ConsumerCount != 1 {
		t.Fatalf("a script reading only bound values must count as a consumer: %s", usage.Body.String())
	}
}

func TestRebindKeepsTheBoundValueName(t *testing.T) {
	got := replaceSecretReferencesInString("{{secret.OLD:username}} {{ secret.OLD }} {{secret.OTHER:username}}", "/x", func(_, name string) string {
		if name == "OLD" {
			return "NEW"
		}
		return name
	})
	if got != "{{secret.NEW:username}} {{secret.NEW}} {{secret.OTHER:username}}" {
		t.Fatalf("rebind = %q", got)
	}
}

func TestDistributedTargetNeedsTheBoundValuesFeature(t *testing.T) {
	old := generatorLoadSnapshot{HeartbeatOK: true, CompatibleFeatures: []string{generatorrpc.FeatureSecretBundleV1, generatorrpc.FeatureSecretBundleRequiredOnlyV1}}
	err := validateDistributedSecretTarget("gen-1", old, nil, []string{"PROXY:username"})
	if err == nil || !strings.Contains(err.Error(), generatorrpc.FeatureSecretBundleBoundValuesV1) {
		t.Fatalf("an older generator was not refused up front: %v", err)
	}
	upgraded := old
	upgraded.CompatibleFeatures = append(append([]string{}, old.CompatibleFeatures...), generatorrpc.FeatureSecretBundleBoundValuesV1)
	if err := validateDistributedSecretTarget("gen-1", upgraded, nil, []string{"PROXY:username"}); err != nil {
		t.Fatalf("an upgraded generator was refused: %v", err)
	}
	if err := validateDistributedSecretTarget("gen-1", old, nil, []string{"PROXY_PASSWORD"}); err != nil {
		t.Fatalf("a script without bound values needs no new feature: %v", err)
	}
}

// A scenario draft may keep env and credential values that read a secret's
// bound value, as it keeps {{secret.NAME}} references.
func TestScenarioDraftKeepsBoundValueReferences(t *testing.T) {
	draft := map[string]any{"groups": []any{map[string]any{
		"runtimeSettings": map[string]any{"env": map[string]any{"DB_USER": "{{secret.CRM_LOGIN:username}}"}},
		"password":        "{{ secret.CRM_LOGIN:username }}",
	}}}
	if reason := scenarioDraftInlineCredential(draft); reason != "" {
		t.Fatalf("bound value references refused: %s", reason)
	}
	literal := map[string]any{"env": map[string]any{"DB_USER": "svc_load"}}
	if scenarioDraftInlineCredential(literal) == "" {
		t.Fatal("a literal env value must still be refused")
	}
}
