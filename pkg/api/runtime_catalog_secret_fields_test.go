package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// Every scenario-scoped catalog Secret field of the HTTP, SOAP and browser
// sections resolves to a string field of the override, and seals under the
// name a run has always derived for it: a changed seal path would point a
// stored reference at a secret that was never written.
func TestCatalogSecretFieldsResolveAndKeepTheirSealNames(t *testing.T) {
	fields, unresolved := runtimeCatalogSecretFieldsFrom(dsl.ConfigCatalog())
	if len(unresolved) > 0 {
		t.Fatalf("catalog Secret fields name no override string field: %v", unresolved)
	}
	got := map[string]string{}
	for _, section := range runtimeTypedCredentialSections {
		for _, field := range fields[section] {
			got[field.path] = field.sealPath
		}
	}
	want := map[string]string{
		"http.auth.password":                       "http.auth.password",
		"http.auth.token":                          "http.auth.token",
		"http.proxy.password":                      "http.proxy.password",
		"soap.ws_security.username_token.password": "soap.ws_security.username_token.password",
		"browser_config.http_credentials.password": "browser.http_credentials.password",
		"browser_config.proxy.password":            "browser.proxy.password",
		"browser_config.storage_state":             "browser.storage_state",
		"browser_config.session.jwt.private_key":   "browser.session.jwt.private_key",
	}
	for path, seal := range want {
		if got[path] != seal {
			t.Errorf("%s seals as %q, want %q", path, got[path], seal)
		}
	}
	for path := range got {
		if _, ok := want[path]; !ok {
			t.Errorf("%s: new catalog Secret field; add its seal name here once it is released", path)
		}
	}
	_, unresolved = runtimeCatalogSecretFieldsFrom([]dsl.ConfigFieldMeta{{
		Path: "config.http.auth.not_a_field", Secret: true, Scopes: []string{dsl.ConfigScopeScenario},
	}})
	if !slices.Equal(unresolved, []string{"config.http.auth.not_a_field"}) {
		t.Fatalf("an unknown Secret path resolves: unresolved = %v", unresolved)
	}
}

// The seal, masked read, reconcile and plan rule take the credential fields
// of the typed sections from the catalog: flagging a plain field Secret makes
// every path treat it as a credential, with no other change.
func TestFlaggingACatalogFieldSecretMakesEveryPathTreatItAsACredential(t *testing.T) {
	const (
		catalogPath = "config.browser.session.jwt.client_id"
		path        = "browser_config.session.jwt.client_id"
		typed       = "typed-client-id-4471"
	)
	script := &dsl.Script{Protocol: "browser", Actions: []dsl.Action{{Name: "open", Type: "navigate", Target: "https://leaf.example.test/"}}}
	treatment := func() (sealed, masked, restored, planned bool) {
		overrides := runtimeOverrideRowWithLeaf(t, path, typed)
		_, values, err := protectRuntimeOverrideSecrets("test-id", -1, script, overrides, false)
		if err != nil {
			t.Fatalf("protect: %v", err)
		}
		sealed = len(values) > 0
		out, _ := json.Marshal(maskRuntimeSettings(overrides))
		masked = !strings.Contains(string(out), typed)
		echo := maskRuntimeSettingsForEditor(overrides)
		reconciled, _ := json.Marshal(reconcileGroupRuntimeSecrets(echo, overrides))
		restored = strings.Contains(string(reconciled), typed)
		planned = slices.Contains(executionPlanTypedCredentialPaths(overrides), path)
		return sealed, masked, restored, planned
	}
	if sealed, masked, _, planned := treatment(); sealed || masked || planned {
		t.Fatalf("%s is plain in the catalog but sealed=%v masked=%v plan=%v", path, sealed, masked, planned)
	}

	entries := dsl.ConfigCatalog()
	flagged := false
	for index := range entries {
		if entries[index].Path == catalogPath {
			entries[index].Secret = true
			flagged = true
		}
	}
	if !flagged {
		t.Fatalf("%s is not in the catalog", catalogPath)
	}
	fields, unresolved := runtimeCatalogSecretFieldsFrom(entries)
	if len(unresolved) > 0 {
		t.Fatalf("unresolved: %v", unresolved)
	}
	original := runtimeCatalogSecretFields
	t.Cleanup(func() { runtimeCatalogSecretFields = original })
	runtimeCatalogSecretFields = func() map[string][]runtimeCatalogSecretField { return fields }

	sealed, masked, restored, planned := treatment()
	if !sealed || !masked || !restored || !planned {
		t.Fatalf("%s flagged Secret: sealed=%v masked=%v restored=%v plan=%v, want all true", path, sealed, masked, restored, planned)
	}
	overrides := runtimeOverrideRowWithLeaf(t, path, typed)
	protected, values, err := protectRuntimeOverrideSecrets("test-id", -1, script, overrides, false)
	if err != nil {
		t.Fatal(err)
	}
	name := runtimeOverrideSecretName("test-id", -1, "browser.session.jwt.client_id")
	if values[name] != typed || protected.BrowserConfig.Session.JWT.ClientID != "{{secret."+name+"}}" {
		t.Fatalf("sealed as %q with values %v, want the catalog seal name %s", protected.BrowserConfig.Session.JWT.ClientID, values, name)
	}
}
