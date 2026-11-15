package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/scrub"
)

// A client-written scenario or run row may not author a controller-reserved
// APEX_RUNTIME_OVERRIDE_* reference at any place; a masked echo of a sealed
// leaf, or an unchanged echo of the stored reference at its own place, still
// saves, and a run of a stored scenario with sealed credentials still starts.
func TestClientAuthoredRuntimeRowsRefuseReservedSecretReferences(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-reserved", "Buyers"))
	created := authoringAPIRequest(t, server, http.MethodPost, "/api/v1/scenarios", CreateScenarioRequest{
		Name: "Reserved names", Duration: "1m",
		Groups: []CreateGroupEntry{{
			Name: "Buyers", ScriptID: "script-reserved", VUsers: 1,
			RuntimeSettings: &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "bearer", Token: "typed-token-6610"}}},
		}},
	}, "")
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d body=%s", created.Code, created.Body.String())
	}
	var scenario StoredScenario
	if err := json.Unmarshal(created.Body.Bytes(), &scenario); err != nil {
		t.Fatal(err)
	}
	stored, _ := server.runner.GetScenario(scenario.ID)
	sealed := stored.Scripts[0].RuntimeSettings.HTTP.Auth.Token
	if !isReservedRuntimeOverrideSecretReference(sealed) {
		t.Fatalf("stored token = %q, want a sealed reference", sealed)
	}
	request := func(token string, header map[string]string) CreateScenarioRequest {
		return CreateScenarioRequest{
			Name: "Reserved names", Duration: "1m",
			Groups: []CreateGroupEntry{{
				Name: "Buyers", ScriptID: "script-reserved", VUsers: 2,
				RuntimeSettings: &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{
					Auth: dsl.AuthConfig{Type: "bearer", Token: token}, DefaultHeaders: header,
				}},
			}},
		}
	}

	// Retargeting the sealed name into another place is refused, on update
	// and on create.
	for name, body := range map[string]CreateScenarioRequest{
		"update header": request(scrub.Redacted, map[string]string{"X-Route": "Bearer " + sealed}),
		"update env": {
			Name: "Reserved names", Duration: "1m",
			Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-reserved", VUsers: 1,
				RuntimeSettings: &RuntimeSettingsOverride{Env: map[string]string{"REGION": sealed}}}},
		},
	} {
		if response := authoringAPIRequest(t, server, http.MethodPut, "/api/v1/scenarios/"+scenario.ID, body, ""); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "reserved internal secret") {
			t.Fatalf("%s: status = %d body=%s, want 400", name, response.Code, response.Body.String())
		}
	}
	if response := authoringAPIRequest(t, server, http.MethodPost, "/api/v1/scenarios", request(sealed, nil), ""); response.Code != http.StatusBadRequest {
		t.Fatalf("create with a reserved reference: status = %d body=%s, want 400", response.Code, response.Body.String())
	}

	// A masked echo and an unchanged echo of the stored reference both save.
	for name, token := range map[string]string{"masked echo": scrub.Redacted, "unchanged echo": sealed} {
		if response := authoringAPIRequest(t, server, http.MethodPut, "/api/v1/scenarios/"+scenario.ID, request(token, nil), ""); response.Code != http.StatusOK {
			t.Fatalf("%s: status = %d body=%s, want 200", name, response.Code, response.Body.String())
		}
		after, _ := server.runner.GetScenario(scenario.ID)
		if got := after.Scripts[0].RuntimeSettings.HTTP.Auth.Token; !isReservedRuntimeOverrideSecretReference(got) {
			t.Fatalf("%s: stored token = %q, want the sealed reference kept", name, got)
		}
		sealed = after.Scripts[0].RuntimeSettings.HTTP.Auth.Token
	}

	// A run of the stored scenario starts; a run whose rows author the
	// reserved name is refused.
	if response := authoringAPIRequest(t, server, http.MethodPost, "/api/v1/tests", CreateTestRequest{Name: "From scenario", ScenarioID: scenario.ID}, ""); response.Code != http.StatusCreated {
		t.Fatalf("run of the stored scenario: status = %d body=%s", response.Code, response.Body.String())
	}
	for name, body := range map[string]CreateTestRequest{
		"scripts only": {Name: "Scripts", Duration: "1m", Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-reserved", VUsers: 1,
			RuntimeSettings: &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{UserAgent: sealed}}}}},
		"from scenario": {Name: "Scenario", ScenarioID: scenario.ID, Groups: []CreateGroupEntry{{Name: "Buyers", ScriptID: "script-reserved", VUsers: 1,
			RuntimeSettings: &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{
				Auth: dsl.AuthConfig{Type: "bearer", Token: scrub.Redacted}, UserAgent: sealed,
			}}}}},
		"root row": {Name: "Root", ScenarioID: scenario.ID, RuntimeSettings: &RuntimeSettingsOverride{Env: map[string]string{"REGION": sealed}}},
	} {
		if response := authoringAPIRequest(t, server, http.MethodPost, "/api/v1/tests", body, ""); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "reserved internal secret") {
			t.Fatalf("%s: status = %d body=%s, want 400", name, response.Code, response.Body.String())
		}
	}
}

// A plan entry row never holds a controller-reserved reference, at a
// credential place or any other.
func TestExecutionPlanRowsRefuseReservedSecretReferencesAnywhere(t *testing.T) {
	const reserved = "{{secret.APEX_RUNTIME_OVERRIDE_G1_ABC}}"
	for name, row := range map[string]*RuntimeSettingsOverride{
		"http.auth.username": {HTTP: &dsl.HTTPConfig{Auth: dsl.AuthConfig{Username: reserved}}},
		"http.user_agent":    {HTTP: &dsl.HTTPConfig{UserAgent: reserved}},
		"env":                {Env: map[string]string{"REGION": reserved}},
		"base_url path":      {BaseURL: "https://api.example.test/" + reserved},
	} {
		if err := validateExecutionPlanRuntimeOverrideSecrets(row); err == nil || !strings.Contains(err.Error(), "reserved internal secret") {
			t.Errorf("%s: err = %v, want the reserved reference refused", name, err)
		}
	}
	if err := validateExecutionPlanRuntimeOverrideSecrets(&RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{UserAgent: "{{secret.AGENT}}"}}); err != nil {
		t.Fatalf("project reference: %v", err)
	}
}

// A project secret cannot be created under the reserved prefix the
// controller seals runtime credentials under.
func TestProjectSecretCreateRefusesReservedPrefix(t *testing.T) {
	server, _, _, projectID := newProjectSecretAPIServer(t)
	response := secretAPIRequest(t, server, http.MethodPost, "/api/v1/projects/"+projectID+"/secrets", map[string]any{
		"secrets": []map[string]string{{"name": "apex-runtime-override.G1_X", "value": "v"}},
	})
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "reserved") {
		t.Fatalf("status = %d body=%s, want 400 for a reserved name", response.Code, response.Body.String())
	}
}
