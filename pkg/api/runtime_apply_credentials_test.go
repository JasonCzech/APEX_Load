package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// effectiveGroupConfigForApply resolves a group's script config the way a run
// does: scenario root merged with the group row, applied onto the group script.
func effectiveGroupConfigForApply(t *testing.T, server *Server, scenarioID string, group int) dsl.ScriptConfig {
	t.Helper()
	stored := server.runner.scenarios[scenarioID]
	script := cloneViaJSON(server.runner.scripts[stored.Scripts[group].ScriptID].Script)
	if err := applyRuntimeOverrides(script, mergeRuntimeSettings(stored.RuntimeSettings, stored.Scripts[group].RuntimeSettings)); err != nil {
		t.Fatalf("applyRuntimeOverrides: %v", err)
	}
	return script.Config
}

func rowJSONForApply(t *testing.T, row *RuntimeSettingsOverride) string {
	t.Helper()
	data, err := json.Marshal(row)
	if err != nil {
		t.Fatalf("marshal row: %v", err)
	}
	return string(data)
}

// sourceGroupSecretPrefix is the controller-sealed name prefix of group 0.
const sourceGroupSecretPrefix = runtimeOverrideSecretPrefix + "G1_"

func withheldFor(resp *ApplyRuntimeToGroupsResponse, group int) []string {
	for _, entry := range resp.WithheldCredentials {
		if entry.Group == group {
			return entry.Fields
		}
	}
	return nil
}

// Apply to groups copies the HTTP section and base URL but never their
// credentials: the target keeps its own sealed password, inherits the rest
// from its script, and the response names what was left out.
func TestApplyScenarioRuntimeToGroupsKeepsHTTPCredentialsLocal(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	source := httpScript("http-src", "Source")
	source.Config.BaseURL = "https://svc:base-pw-77@src.example.test"
	source.Config.HTTP.Proxy = dsl.ProxyConfig{URL: "http://proxy.example.test:8080", Username: "script-proxy-user", Password: "script-proxy-pw-77"}
	target := httpScript("http-tgt", "Target")
	target.Config.BaseURL = "https://target.example.test"
	target.Config.HTTP.DefaultHeaders = map[string]string{"X-Target-Only": "t"}
	server.runner.StoreScript(source)
	server.runner.StoreScript(target)
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "HTTP apply credentials", Duration: "1m",
		Groups: []CreateGroupEntry{
			{Name: "Source", ScriptID: "http-src", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{
				RequestTimeoutMs: 9000,
				Auth:             dsl.AuthConfig{Type: "basic", Username: "src-user", Password: "src-typed-pw-77"},
				DefaultHeaders:   map[string]string{"Authorization": "Bearer src-token-77", "X-Trace": "on"},
				Proxy:            dsl.ProxyConfig{URL: "http://proxy.example.test:8080", Username: "src-proxy-user", Password: "src-proxy-pw-77"},
			}}},
			{Name: "Target", ScriptID: "http-tgt", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{
				Auth: dsl.AuthConfig{Type: "basic", Username: "tgt-user", Password: "tgt-typed-pw"},
			}}},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	targetSealed := server.runner.scenarios[scenario.ID].Scripts[1].RuntimeSettings.HTTP.Auth
	if !isReservedRuntimeOverrideSecretReference(targetSealed.Password) {
		t.Fatalf("precondition: target password not sealed: %+v", targetSealed)
	}

	resp, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"http", "base_url"}})
	if err != nil || !ok {
		t.Fatalf("ApplyScenarioRuntimeToGroups: ok=%v err=%v", ok, err)
	}
	row := server.runner.scenarios[scenario.ID].Scripts[1].RuntimeSettings
	payload := rowJSONForApply(t, row)
	for _, forbidden := range []string{sourceGroupSecretPrefix, "src-user", "src-token-77", "base-pw-77", "src-proxy-user", "src-proxy-pw-77"} {
		if strings.Contains(payload, forbidden) {
			t.Fatalf("target row carries the source's credential %q: %s", forbidden, payload)
		}
	}
	if row.HTTP.Auth.Password != targetSealed.Password || row.HTTP.Auth.Username != targetSealed.Username {
		t.Fatalf("target auth = %+v, want its own %+v kept", row.HTTP.Auth, targetSealed)
	}
	effective := effectiveGroupConfigForApply(t, server, scenario.ID, 1)
	if effective.HTTP.RequestTimeoutMs != 9000 || effective.HTTP.DefaultHeaders["X-Trace"] != "on" || effective.HTTP.Auth.Type != "basic" {
		t.Fatalf("non-credential http settings not copied: %+v", effective.HTTP)
	}
	if _, kept := effective.HTTP.DefaultHeaders["X-Target-Only"]; kept {
		t.Fatalf("copy kept a header only the target had: %v", effective.HTTP.DefaultHeaders)
	}
	if effective.BaseURL != "https://target.example.test" {
		t.Fatalf("target base_url = %q, want its own", effective.BaseURL)
	}
	if effective.HTTP.Proxy.Password != "" || effective.HTTP.Proxy.Username != "" {
		t.Fatalf("target runs with the source's proxy credentials: %+v", effective.HTTP.Proxy)
	}
	withheld := withheldFor(resp, 1)
	for _, path := range []string{"base_url", "http.auth.password", "http.auth.username", "http.default_headers.Authorization", "http.proxy.password"} {
		if !slices.Contains(withheld, path) {
			t.Errorf("withheld %v does not name %s", withheld, path)
		}
	}
}

// A browser group's browser settings are copied without the source's HTTP
// credentials, proxy credentials, client certificates, storage state or
// session identities.
func TestApplyScenarioRuntimeToGroupsKeepsBrowserCredentialsLocal(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	browserScript := func(id string, browser dsl.BrowserConfig) *dsl.Script {
		return &dsl.Script{ID: id, Name: id, Protocol: "browser", Version: "1.0.0", Config: dsl.ScriptConfig{BaseURL: "https://example.test", Browser: browser}, Actions: []dsl.Action{{Name: "open", Type: "browser_navigate", Target: "/"}}}
	}
	server.runner.StoreScript(browserScript("browser-src", dsl.BrowserConfig{
		Locale:             "fr-FR",
		Timezone:           "Europe/Paris",
		StorageState:       "{{secret.SRC_STATE}}",
		HTTPCredentials:    dsl.BrowserHTTPCredentials{Username: "script-user", Password: "script-pw-77"},
		Proxy:              dsl.BrowserProxyConfig{Server: "http://proxy.example.test:3128", Username: "script-proxy", Password: "script-proxy-pw-77"},
		ClientCertificates: []dsl.BrowserClientCertificate{{Origin: "https://src.example.test", CertPath: "/certs/src.pem", KeyPath: "/certs/src.key", Passphrase: "cert-pw-77"}},
	}))
	server.runner.StoreScript(browserScript("browser-tgt", dsl.BrowserConfig{
		HTTPCredentials:    dsl.BrowserHTTPCredentials{Username: "tgt-script-user", Password: "{{secret.TGT_PW}}"},
		ClientCertificates: []dsl.BrowserClientCertificate{{Origin: "https://tgt.example.test", CertPath: "/certs/tgt.pem", KeyPath: "/certs/tgt.key"}},
	}))
	server.runner.StoreScript(browserScript("browser-own", dsl.BrowserConfig{}))
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Browser apply credentials", Duration: "1m",
		Groups: []CreateGroupEntry{
			{Name: "Source", ScriptID: "browser-src", VUsers: 1},
			{Name: "Inheriting", ScriptID: "browser-tgt", VUsers: 1},
			{Name: "Own", ScriptID: "browser-own", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{
				HTTPCredentials: dsl.BrowserHTTPCredentials{Username: "own-user", Password: "own-typed-pw"},
			}}},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	ownSealed := server.runner.scenarios[scenario.ID].Scripts[2].RuntimeSettings.BrowserConfig.HTTPCredentials

	resp, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1, 2}, Fields: []string{"browser_config"}})
	if err != nil || !ok {
		t.Fatalf("ApplyScenarioRuntimeToGroups: ok=%v err=%v", ok, err)
	}
	after := server.runner.scenarios[scenario.ID]
	for _, group := range []int{1, 2} {
		payload := rowJSONForApply(t, after.Scripts[group].RuntimeSettings)
		for _, forbidden := range []string{sourceGroupSecretPrefix, "script-user", "script-pw-77", "script-proxy", "cert-pw-77", "SRC_STATE", "/certs/src.pem"} {
			if strings.Contains(payload, forbidden) {
				t.Fatalf("group %d row carries the source's credential %q: %s", group, forbidden, payload)
			}
		}
		effective := effectiveGroupConfigForApply(t, server, scenario.ID, group)
		if effective.Browser.Timezone != "Europe/Paris" || effective.Browser.Locale != "fr-FR" || effective.Browser.Proxy.Server != "http://proxy.example.test:3128" {
			t.Fatalf("group %d non-credential browser settings not copied: %+v", group, effective.Browser)
		}
		if effective.Browser.Proxy.Password != "" || effective.Browser.StorageState != "" {
			t.Fatalf("group %d runs with the source's proxy password or storage state: %+v", group, effective.Browser)
		}
		if withheld := withheldFor(resp, group); !slices.Contains(withheld, "browser.http_credentials.password") || !slices.Contains(withheld, "browser.client_certificates") {
			t.Errorf("group %d withheld = %v", group, withheld)
		}
	}
	inheriting := effectiveGroupConfigForApply(t, server, scenario.ID, 1).Browser
	if inheriting.HTTPCredentials.Username != "tgt-script-user" || inheriting.HTTPCredentials.Password != "{{secret.TGT_PW}}" {
		t.Fatalf("inheriting target credentials = %+v, want its script's", inheriting.HTTPCredentials)
	}
	if len(inheriting.ClientCertificates) != 1 || inheriting.ClientCertificates[0].Origin != "https://tgt.example.test" {
		t.Fatalf("inheriting target certificates = %+v, want its script's", inheriting.ClientCertificates)
	}
	if own := after.Scripts[2].RuntimeSettings.BrowserConfig.HTTPCredentials; own.Username != ownSealed.Username || own.Password != ownSealed.Password {
		t.Fatalf("own target credentials = %+v, want %+v kept", own, ownSealed)
	}
}

// A JVM argument carrying a credential stays with each group.
func TestApplyToGroupsKeepsJavaVMCredentialsLocal(t *testing.T) {
	source := &RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{JDKSelection: "bundled", AdditionalVMParameters: []string{"-Xmx512m", "-Dapp.password=src-pw-77"}}}
	next, withheld := keepTargetCopiedCredentials(replaceRuntimeFields(nil, source, []string{"java_vuser"}), nil, "java_vuser")
	if !slices.Equal(withheld, []string{"java_vuser.additional_vm_parameters"}) || next.JavaVuser.AdditionalVMParameters != nil || next.JavaVuser.JDKSelection != "bundled" {
		t.Fatalf("java copy = %+v withheld=%v", next.JavaVuser, withheld)
	}
	script := &dsl.Script{Config: dsl.ScriptConfig{JavaVuser: dsl.JavaVuserConfig{AdditionalVMParameters: []string{"-Dapp.password={{secret.OWN}}"}}}}
	if err := applyRuntimeOverrides(script, next); err != nil {
		t.Fatal(err)
	}
	if got := script.Config.JavaVuser.AdditionalVMParameters; !slices.Equal(got, []string{"-Dapp.password={{secret.OWN}}"}) {
		t.Fatalf("target JVM arguments = %v, want its own", got)
	}
	prior := &RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{AdditionalVMParameters: []string{"-Dapp.password={{secret." + runtimeOverrideSecretPrefix + "G2_OWN}}"}}}
	kept, _ := keepTargetCopiedCredentials(replaceRuntimeFields(prior, source, []string{"java_vuser"}), prior, "java_vuser")
	if !slices.Equal(kept.JavaVuser.AdditionalVMParameters, prior.JavaVuser.AdditionalVMParameters) {
		t.Fatalf("target's own JVM arguments = %v, want kept", kept.JavaVuser.AdditionalVMParameters)
	}
	plain, none := keepTargetCopiedCredentials(replaceRuntimeFields(nil, &RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{AdditionalVMParameters: []string{"-Xmx1g"}}}, []string{"java_vuser"}), nil, "java_vuser")
	if len(none) != 0 || !slices.Equal(plain.JavaVuser.AdditionalVMParameters, []string{"-Xmx1g"}) {
		t.Fatalf("credential-free JVM arguments not copied: %+v %v", plain.JavaVuser, none)
	}
}

// A credential held in one field of a pair (inline password or secret name)
// is withheld with its siblings, so the target keeps its own credential in
// whichever field carries it.
func TestApplyScenarioRuntimeToGroupsWithholdsCredentialPairsAsAUnit(t *testing.T) {
	for _, tc := range []struct {
		name           string
		source, target dsl.KafkaConfig
	}{
		{
			name:   "source inline password, target secret name",
			source: dsl.KafkaConfig{SASLMechanism: "plain", SASLUsername: "src-user", SASLPassword: "src-pw-77"},
			target: dsl.KafkaConfig{SASLMechanism: "plain", SASLUsername: "own-user", SASLPasswordSecret: "OWN_PW"},
		},
		{
			name:   "source secret name, target inline password",
			source: dsl.KafkaConfig{SASLMechanism: "plain", SASLUsername: "src-user", SASLPasswordSecret: "SRC_PW"},
			target: dsl.KafkaConfig{SASLMechanism: "plain", SASLUsername: "own-user", SASLPassword: "{{secret.OWN_INLINE}}"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newRuntimeOverrideTestServer(t)
			source := kafkaScriptForProtocolApply("kafka-pair-src")
			source.Config.Kafka.Topic = "copied"
			source.Config.Kafka.SASLMechanism = tc.source.SASLMechanism
			source.Config.Kafka.SASLUsername = tc.source.SASLUsername
			source.Config.Kafka.SASLPassword = tc.source.SASLPassword
			source.Config.Kafka.SASLPasswordSecret = tc.source.SASLPasswordSecret
			target := kafkaScriptForProtocolApply("kafka-pair-tgt")
			target.Config.Kafka.SASLMechanism = tc.target.SASLMechanism
			target.Config.Kafka.SASLUsername = tc.target.SASLUsername
			target.Config.Kafka.SASLPassword = tc.target.SASLPassword
			target.Config.Kafka.SASLPasswordSecret = tc.target.SASLPasswordSecret
			server.runner.StoreScript(source)
			server.runner.StoreScript(target)
			scenario, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "pairs", Duration: "1m", Groups: []CreateGroupEntry{
				{Name: "Source", ScriptID: source.ID, VUsers: 1}, {Name: "Target", ScriptID: target.ID, VUsers: 1},
			}})
			if err != nil {
				t.Fatalf("StoreScenario: %v", err)
			}
			resp, _, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"kafka"}})
			if err != nil {
				t.Fatalf("ApplyScenarioRuntimeToGroups: %v", err)
			}
			row := server.runner.scenarios[scenario.ID].Scripts[1].RuntimeSettings
			for _, path := range []string{"kafka.sasl_username", "kafka.sasl_password", "kafka.sasl_password_secret"} {
				if overrideFieldsCoverPath(row.OverrideFields, path) {
					t.Errorf("override_fields %v cover %s", row.OverrideFields, path)
				}
				if !slices.Contains(withheldFor(resp, 1), path) {
					t.Errorf("withheld %v does not name %s", withheldFor(resp, 1), path)
				}
			}
			k := effectiveGroupConfigForApply(t, server, scenario.ID, 1).Kafka
			if k.Topic != "copied" || k.SASLUsername != tc.target.SASLUsername || k.SASLPassword != tc.target.SASLPassword || k.SASLPasswordSecret != tc.target.SASLPasswordSecret {
				t.Fatalf("target kafka = user %q password %q secret %q topic %q, want its own credential and the copied topic", k.SASLUsername, k.SASLPassword, k.SASLPasswordSecret, k.Topic)
			}
		})
	}
	// The same unit rule covers the other pairs.
	for _, tc := range []struct {
		section string
		source  *RuntimeSettingsOverride
		want    []string
	}{
		{"database", &RuntimeSettingsOverride{Database: &dsl.DatabaseConfig{Driver: "postgres", DSNSecret: "SRC_DSN"}}, []string{"database.dsn_secret", "database.dsn"}},
		{"eventhubs", &RuntimeSettingsOverride{EventHubs: &dsl.EventHubsConfig{ConnectionString: "Endpoint=sb://x/;SharedAccessKey=k77"}}, []string{"eventhubs.connection_string", "eventhubs.connection_string_secret"}},
	} {
		got := runtimeProtocolCredentialFieldPaths(replaceRuntimeFields(nil, tc.source, []string{tc.section}), tc.section)
		for _, path := range tc.want {
			if !slices.Contains(got, path) {
				t.Errorf("%s withheld paths %v miss %s", tc.section, got, path)
			}
		}
	}
}

// A copy of an http section whose source script holds literal credentials
// stores no credential in the target row, so the stored-row repair that runs
// on reload (which seals a legacy literal without its value) has nothing to
// rewrite and the target keeps its own credential.
func TestApplyScenarioRuntimeToGroupsScriptLiteralsSurviveReload(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	source := httpScript("literal-src", "Source")
	source.Config.HTTP = dsl.HTTPConfig{RequestTimeoutMs: 7000, Auth: dsl.AuthConfig{Type: "basic", Username: "script-user", Password: "script-pw-77"}}
	target := httpScript("literal-tgt", "Target")
	target.Config.HTTP = dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: "tgt-user", Password: "{{secret.TGT_PW}}"}}
	server.runner.StoreScript(source)
	server.runner.StoreScript(target)
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "literal copy", Duration: "1m", Groups: []CreateGroupEntry{
		{Name: "Source", ScriptID: source.ID, VUsers: 1}, {Name: "Target", ScriptID: target.ID, VUsers: 1},
	}})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	if _, _, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"http"}}); err != nil {
		t.Fatalf("ApplyScenarioRuntimeToGroups: %v", err)
	}
	_, before, err := store.GetScenario(scenario.ID)
	if err != nil {
		t.Fatalf("GetScenario: %v", err)
	}
	stored := rowJSONForApply(t, decodeStoredRuntimeSettings(before[1].RuntimeSettings))
	if strings.Contains(stored, "script-user") || strings.Contains(stored, "script-pw-77") || strings.Contains(stored, "{{secret.") {
		t.Fatalf("stored target row carries a credential: %s", stored)
	}
	if err := server.runner.reloadStoredScenarios(); err != nil {
		t.Fatalf("reloadStoredScenarios: %v", err)
	}
	_, after, err := store.GetScenario(scenario.ID)
	if err != nil {
		t.Fatalf("GetScenario: %v", err)
	}
	if reloaded := rowJSONForApply(t, decodeStoredRuntimeSettings(after[1].RuntimeSettings)); reloaded != stored {
		t.Fatalf("reload rewrote the copied row:\n before %s\n after  %s", stored, reloaded)
	}
	auth := effectiveGroupConfigForApply(t, server, scenario.ID, 1).HTTP
	if auth.RequestTimeoutMs != 7000 || auth.Auth.Username != "tgt-user" || auth.Auth.Password != "{{secret.TGT_PW}}" {
		t.Fatalf("target http after reload = timeout %d auth %+v, want the copied timeout and its own credential", auth.RequestTimeoutMs, auth.Auth)
	}
}

// A credential the source leaves empty is not copied either: the target keeps
// the credential its own row or its script holds, whether or not the source
// carries other credentials that force the copy to a partial row.
func TestApplyScenarioRuntimeToGroupsEmptySourceCredentialKeepsTargets(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	source := httpScript("http-empty-src", "Source")
	server.runner.StoreScript(source)
	targetScript := httpScript("http-empty-tgt", "Target")
	targetScript.Config.HTTP.Auth = dsl.AuthConfig{Type: "basic", Username: "tgt-script-user", Password: "{{secret.TGT_PW}}"}
	server.runner.StoreScript(targetScript)
	browserScript := func(id string, browser dsl.BrowserConfig) *dsl.Script {
		return &dsl.Script{ID: id, Name: id, Protocol: "browser", Version: "1.0.0", Config: dsl.ScriptConfig{BaseURL: "https://example.test", Browser: browser}, Actions: []dsl.Action{{Name: "open", Type: "browser_navigate", Target: "/"}}}
	}
	server.runner.StoreScript(browserScript("browser-empty-src", dsl.BrowserConfig{
		Locale: "fr-FR",
		Proxy:  dsl.BrowserProxyConfig{Server: "http://proxy.example.test:3128", Username: "src-proxy", Password: "src-proxy-pw-77"},
	}))
	server.runner.StoreScript(browserScript("browser-empty-tgt", dsl.BrowserConfig{
		HTTPCredentials: dsl.BrowserHTTPCredentials{Username: "tgt-script-user", Password: "{{secret.TGT_PW}}"},
	}))
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Empty source credentials", Duration: "1m",
		Groups: []CreateGroupEntry{
			{Name: "Proxy source", ScriptID: "http-empty-src", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{
				RequestTimeoutMs: 9000,
				Proxy:            dsl.ProxyConfig{URL: "http://proxy.example.test:8080", Username: "src-proxy-user", Password: "src-proxy-pw-77"},
			}}},
			{Name: "Plain source", ScriptID: "http-empty-src", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{RequestTimeoutMs: 7000}}},
			{Name: "Inheriting", ScriptID: "http-empty-tgt", VUsers: 1},
			{Name: "Own", ScriptID: "http-empty-src", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{
				Auth: dsl.AuthConfig{Type: "basic", Username: "own-user", Password: "own-typed-pw"},
			}}},
			{Name: "Browser source", ScriptID: "browser-empty-src", VUsers: 1},
			{Name: "Browser target", ScriptID: "browser-empty-tgt", VUsers: 1},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	ownSealed := server.runner.scenarios[scenario.ID].Scripts[3].RuntimeSettings.HTTP.Auth

	for _, sourceGroup := range []int{0, 1} {
		if _, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: sourceGroup, TargetGroups: []int{2, 3}, Fields: []string{"http"}}); err != nil || !ok {
			t.Fatalf("apply http from group %d: ok=%v err=%v", sourceGroup, ok, err)
		}
		inheriting := effectiveGroupConfigForApply(t, server, scenario.ID, 2).HTTP
		if inheriting.Auth.Type != "basic" || inheriting.Auth.Username != "tgt-script-user" || inheriting.Auth.Password != "{{secret.TGT_PW}}" {
			t.Fatalf("source %d: inheriting target auth = %+v, want its script's %+v", sourceGroup, inheriting.Auth, targetScript.Config.HTTP.Auth)
		}
		wantTimeout := []int{9000, 7000}[sourceGroup]
		if inheriting.RequestTimeoutMs != wantTimeout {
			t.Fatalf("source %d: request timeout = %d, want %d copied", sourceGroup, inheriting.RequestTimeoutMs, wantTimeout)
		}
		own := server.runner.scenarios[scenario.ID].Scripts[3].RuntimeSettings.HTTP.Auth
		if own.Password != ownSealed.Password || own.Username != ownSealed.Username || own.Type != "basic" {
			t.Fatalf("source %d: own target auth = %+v, want %+v kept", sourceGroup, own, ownSealed)
		}
		if effective := effectiveGroupConfigForApply(t, server, scenario.ID, 3).HTTP; effective.Auth.Type != "basic" || effective.RequestTimeoutMs != wantTimeout {
			t.Fatalf("source %d: own target effective http = %+v", sourceGroup, effective)
		}
	}

	if _, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 4, TargetGroups: []int{5}, Fields: []string{"browser_config"}}); err != nil || !ok {
		t.Fatalf("apply browser_config: ok=%v err=%v", ok, err)
	}
	browser := effectiveGroupConfigForApply(t, server, scenario.ID, 5).Browser
	if browser.HTTPCredentials.Username != "tgt-script-user" || browser.HTTPCredentials.Password != "{{secret.TGT_PW}}" {
		t.Fatalf("browser target credentials = %+v, want its script's", browser.HTTPCredentials)
	}
	if browser.Locale != "fr-FR" || browser.Proxy.Server != "http://proxy.example.test:3128" || browser.Proxy.Password != "" {
		t.Fatalf("browser target settings = %+v", browser)
	}
}

// A native protocol copy whose source holds no SASL credential keeps the
// target's own and does not report it as withheld.
func TestApplyScenarioRuntimeToGroupsEmptySourceProtocolCredentialKeepsTargets(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	source := kafkaScriptForProtocolApply("kafka-empty-src")
	source.Config.Kafka.Topic = "copied"
	target := kafkaScriptForProtocolApply("kafka-empty-tgt")
	target.Config.Kafka.SASLMechanism = "plain"
	target.Config.Kafka.SASLUsername = "own-user"
	target.Config.Kafka.SASLPasswordSecret = "OWN_PW"
	server.runner.StoreScript(source)
	server.runner.StoreScript(target)
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "empty kafka", Duration: "1m", Groups: []CreateGroupEntry{
		{Name: "Source", ScriptID: source.ID, VUsers: 1}, {Name: "Target", ScriptID: target.ID, VUsers: 1},
	}})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	resp, _, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"kafka"}})
	if err != nil {
		t.Fatalf("ApplyScenarioRuntimeToGroups: %v", err)
	}
	if withheld := withheldFor(resp, 1); len(withheld) != 0 {
		t.Fatalf("withheld = %v, want none: the source holds no credential", withheld)
	}
	k := effectiveGroupConfigForApply(t, server, scenario.ID, 1).Kafka
	if k.Topic != "copied" || k.SASLUsername != "own-user" || k.SASLPasswordSecret != "OWN_PW" {
		t.Fatalf("target kafka = user %q secret %q topic %q, want its own credential and the copied topic", k.SASLUsername, k.SASLPasswordSecret, k.Topic)
	}
	if k.SASLMechanism != "plain" {
		t.Fatalf("target SASL mechanism = %q, want its own %q kept with its credentials", k.SASLMechanism, "plain")
	}
}

// A target row that lists its own auth leaf by leaf keeps those leaves (and
// keeps inheriting the others) when the source holds no auth.
func TestApplyScenarioRuntimeToGroupsEmptySourceKeepsTargetOwnAuthLeaves(t *testing.T) {
	for _, scriptUser := range []string{"", "script-user"} {
		server, _ := newRuntimeOverrideTestServer(t)
		source := httpScript("leaf-src", "Source")
		target := httpScript("leaf-tgt", "Target")
		if scriptUser != "" {
			target.Config.HTTP.Auth = dsl.AuthConfig{Type: "basic", Username: scriptUser}
		}
		server.runner.StoreScript(source)
		server.runner.StoreScript(target)
		scenario, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "leaf", Duration: "1m", Groups: []CreateGroupEntry{
			{Name: "Source", ScriptID: source.ID, VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{RequestTimeoutMs: 5555}}},
			{Name: "Target", ScriptID: target.ID, VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{
				OverrideFields: []string{"http.auth.type", "http.auth.password"},
				HTTP:           &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Password: "{{secret.OWN_PW}}"}},
			}},
		}})
		if err != nil {
			t.Fatalf("StoreScenario: %v", err)
		}
		resp, _, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"http"}})
		if err != nil {
			t.Fatalf("ApplyScenarioRuntimeToGroups: %v", err)
		}
		if withheld := withheldFor(resp, 1); len(withheld) != 0 {
			t.Fatalf("script user %q: withheld = %v, want none", scriptUser, withheld)
		}
		http := effectiveGroupConfigForApply(t, server, scenario.ID, 1).HTTP
		if http.Auth.Type != "basic" || http.Auth.Password != "{{secret.OWN_PW}}" || http.Auth.Username != scriptUser || http.RequestTimeoutMs != 5555 {
			t.Fatalf("script user %q: target http = auth %+v timeout %d, want its own auth leaves, its script's username and the copied timeout", scriptUser, http.Auth, http.RequestTimeoutMs)
		}
	}
}

// A source that sets only an auth type does not pair it with the target's
// credential: the target keeps its own auth whole.
func TestApplyScenarioRuntimeToGroupsSourceAuthTypeOnlyKeepsTargetAuth(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	source := httpScript("type-src", "Source")
	target := httpScript("type-tgt", "Target")
	target.Config.HTTP.Auth = dsl.AuthConfig{Type: "basic", Username: "script-user", Password: "{{secret.TGT}}"}
	server.runner.StoreScript(source)
	server.runner.StoreScript(target)
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "type", Duration: "1m", Groups: []CreateGroupEntry{
		{Name: "Source", ScriptID: source.ID, VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "bearer"}}}},
		{Name: "Target", ScriptID: target.ID, VUsers: 1},
	}})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	if _, _, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"http"}}); err != nil {
		t.Fatalf("ApplyScenarioRuntimeToGroups: %v", err)
	}
	if auth := effectiveGroupConfigForApply(t, server, scenario.ID, 1).HTTP.Auth; auth.Type != "basic" || auth.Username != "script-user" || auth.Password != "{{secret.TGT}}" {
		t.Fatalf("target auth = %+v, want its script's basic auth kept", auth)
	}
}
