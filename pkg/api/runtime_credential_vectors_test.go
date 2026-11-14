package api

import (
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// runtimeCredentialVectors is testdata/runtime_credential_vectors.json, the
// fixture the dashboard and apexctl classifiers are checked against too.
type runtimeCredentialVectors struct {
	PlanRows []struct {
		Name       string          `json:"name"`
		TypedPaths []string        `json:"typed_paths"`
		CLI        *bool           `json:"cli"`
		Row        json.RawMessage `json:"row"`
	} `json:"plan_rows"`
	HeaderNames []struct {
		Name      string `json:"name"`
		Sensitive bool   `json:"sensitive"`
	} `json:"header_names"`
	EnvNames []struct {
		Name      string `json:"name"`
		Sensitive bool   `json:"sensitive"`
	} `json:"env_names"`
}

func loadRuntimeCredentialVectors(t *testing.T) runtimeCredentialVectors {
	t.Helper()
	raw, err := os.ReadFile("testdata/runtime_credential_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors runtimeCredentialVectors
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.PlanRows) == 0 || len(vectors.HeaderNames) == 0 || len(vectors.EnvNames) == 0 {
		t.Fatal("runtime credential vectors are empty")
	}
	return vectors
}

// The plan write rule and the run-side protect pass classify every vector
// row alike: a row the plan stores runs verbatim (no refusal, nothing
// sealed), and a row the plan refuses is one the run would seal or refuse.
func TestRuntimeCredentialVectorsPlanRuleMatchesRunProtect(t *testing.T) {
	vectors := loadRuntimeCredentialVectors(t)
	script := &dsl.Script{Protocol: "http", Actions: []dsl.Action{{Name: "request", Type: "request", Target: "/"}}}
	for _, vector := range vectors.PlanRows {
		t.Run(vector.Name, func(t *testing.T) {
			var overrides *RuntimeSettingsOverride
			if err := json.Unmarshal(vector.Row, &overrides); err != nil {
				t.Fatal(err)
			}
			paths := executionPlanTypedCredentialPaths(overrides)
			sort.Strings(paths)
			want := append([]string(nil), vector.TypedPaths...)
			sort.Strings(want)
			if !slices.Equal(paths, want) {
				t.Fatalf("plan typed paths = %v, want %v", paths, want)
			}
			for _, rejectExisting := range []bool{false, true} {
				protected, values, err := protectRuntimeOverrideSecrets("test-id", -1, script, overrides, rejectExisting)
				if len(want) == 0 {
					if err != nil {
						t.Fatalf("plan-accepted row refused at run (rejectExisting=%v): %v", rejectExisting, err)
					}
					if len(values) != 0 {
						t.Fatalf("plan-accepted row sealed %d controller secrets (rejectExisting=%v)", len(values), rejectExisting)
					}
					before, _ := json.Marshal(overrides)
					after, _ := json.Marshal(protected)
					if string(before) != string(after) {
						t.Fatalf("plan-accepted row changed at run:\n got %s\nwant %s", after, before)
					}
					continue
				}
				if err == nil && len(values) == 0 {
					t.Fatalf("plan-refused row neither sealed nor refused at run (rejectExisting=%v)", rejectExisting)
				}
			}
		})
	}
}

// The header rule is the narrow one (scrub.Policy{}.SensitiveHeader) and
// holds in every letter case: gRPC metadata keys are lower case.
func TestRuntimeCredentialVectorsHeaderNamesInEveryCase(t *testing.T) {
	for _, vector := range loadRuntimeCredentialVectors(t).HeaderNames {
		for _, spelling := range []string{vector.Name, strings.ToLower(vector.Name), strings.ToUpper(vector.Name)} {
			if got := runtimeHeaderCarriesTypedCredential(spelling, "plain-value"); got != vector.Sensitive {
				t.Errorf("header %q typed value classified %v, want %v", spelling, got, vector.Sensitive)
			}
		}
	}
}

func TestRuntimeCredentialVectorsEnvNames(t *testing.T) {
	for _, vector := range loadRuntimeCredentialVectors(t).EnvNames {
		if got := sensitiveEnvKey(vector.Name); got != vector.Sensitive {
			t.Errorf("sensitiveEnvKey(%q) = %v, want %v", vector.Name, got, vector.Sensitive)
		}
	}
}

// A plan entry override of references only reaches the compiled script of
// the test the entry creates verbatim, with nothing sealed.
func TestExecutionPlanReferenceRowsCompileIntoTheEntryTest(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	t.Cleanup(server.runner.beginShutdown)
	server.runner.StoreScript(httpScript("plan-script", "Plan"))
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Plan scenario", Duration: "1m",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "plan-script", VUsers: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	row := `{"http":{"default_headers":{"Authorization":"Bearer {{secret.API_TOKEN}}","Cookie":"sid={{secret.SESSION_ID}}"},` +
		`"proxy":{"url":"http://{{secret.PROXY_USER}}:{{secret.PROXY_PASS}}@proxy.example.test:8080"}},` +
		`"base_url":"https://api.example.test/v1?access_token={{secret.API_TOKEN}}",` +
		`"env":{"API_TOKEN":"Bearer {{secret.API_TOKEN}}"},` +
		`"override_fields":["http.default_headers","http.proxy.url","base_url","env.API_TOKEN"]}`
	if status, message := validateExecutionPlanRow(t, mustDecodeJSONMap(t, row)); status != 0 {
		t.Fatalf("plan validation = (%d, %q), want accepted", status, message)
	}
	entry := storage.ExecutionPlanEntry{ScenarioID: scenario.ID, RuntimeOverrides: json.RawMessage(row), RuntimeOverridesSchema: executionPlanRuntimeOverridesSchema}
	req, err := buildPlanEntryCreateRequest("plan", storage.DefaultProjectID, nil, entry)
	if err != nil {
		t.Fatal(err)
	}
	test, err := server.runner.CreateTest(req)
	if err != nil {
		t.Fatalf("CreateTest from a plan-accepted row: %v", err)
	}
	config := test.Groups[0].script.Config
	if got := config.HTTP.DefaultHeaders["Authorization"]; got != "Bearer {{secret.API_TOKEN}}" {
		t.Fatalf("compiled Authorization = %q", got)
	}
	if got := config.HTTP.DefaultHeaders["Cookie"]; got != "sid={{secret.SESSION_ID}}" {
		t.Fatalf("compiled Cookie = %q", got)
	}
	if got := config.HTTP.Proxy.URL; got != "http://{{secret.PROXY_USER}}:{{secret.PROXY_PASS}}@proxy.example.test:8080" {
		t.Fatalf("compiled proxy url = %q", got)
	}
	if got := config.BaseURL; got != "https://api.example.test/v1?access_token={{secret.API_TOKEN}}" {
		t.Fatalf("compiled base_url = %q", got)
	}
	compiled, _ := json.Marshal(config)
	if strings.Contains(string(compiled), runtimeOverrideSecretPrefix) {
		t.Fatalf("a plan-accepted row sealed a controller secret: %s", compiled)
	}
}

func mustDecodeJSONMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// Every Secret catalog field a scenario can override is a credential leaf of
// the controller: a typed value there is sealed at run, masked on read and
// refused by the plan write rule, in v1 and partial rows alike. A new Secret
// field without a credential leaf fails here.
func TestCatalogSecretScenarioFieldsAreRuntimeCredentialLeaves(t *testing.T) {
	const typed = "typed-catalog-secret-4471"
	script := &dsl.Script{Protocol: "http", Actions: []dsl.Action{{Name: "request", Type: "request", Target: "/"}}}
	checked := 0
	for _, field := range dsl.ConfigCatalog() {
		if !field.Secret || !slices.Contains(field.Scopes, dsl.ConfigScopeScenario) {
			continue
		}
		path := strings.TrimPrefix(field.Path, "config.")
		if _, err := normalizeOneRuntimeOverrideField(path); err != nil {
			// Not a runtime override field (a section scenarios cannot override).
			continue
		}
		segments := strings.Split(path, ".")
		if segments[0] == "browser" {
			segments[0] = "browser_config"
		}
		var leaf any = typed
		for index := len(segments) - 1; index >= 0; index-- {
			leaf = map[string]any{segments[index]: leaf}
		}
		for _, partial := range []bool{false, true} {
			row := leaf.(map[string]any)
			if partial {
				row["override_fields"] = []string{path}
			}
			raw, _ := json.Marshal(row)
			var overrides *RuntimeSettingsOverride
			if err := json.Unmarshal(raw, &overrides); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			if _, values, err := protectRuntimeOverrideSecrets("test-id", -1, script, overrides, false); err != nil || !slices.Contains(mapValues(values), typed) {
				t.Errorf("%s (partial=%v): typed value not sealed at run (err=%v)", path, partial, err)
			}
			if masked, _ := json.Marshal(maskRuntimeSettings(overrides)); strings.Contains(string(masked), typed) {
				t.Errorf("%s (partial=%v): typed value returned on a masked read", path, partial)
			}
			if len(executionPlanTypedCredentialPaths(overrides)) == 0 {
				t.Errorf("%s (partial=%v): typed value accepted by the plan write rule", path, partial)
			}
		}
		checked++
	}
	if checked < 10 {
		t.Fatalf("checked %d catalog Secret fields, want the overridable ones", checked)
	}
}

func mapValues(values map[string]string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, value)
	}
	return out
}
