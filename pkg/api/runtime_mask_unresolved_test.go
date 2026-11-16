package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/scrub"
)

func basicAuthRuntime(username, password string) *RuntimeSettingsOverride {
	return &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: username, Password: password}}}
}

func editorEchoGroups(t *testing.T, server *Server, scenarioID string) []CreateGroupEntry {
	t.Helper()
	stored := server.runner.scenarios[scenarioID]
	if stored == nil {
		t.Fatalf("scenario %s not stored", scenarioID)
	}
	masked := maskStoredScenarioForEditor(stored)
	groups := make([]CreateGroupEntry, 0, len(masked.Scripts))
	for _, ref := range masked.Scripts {
		groups = append(groups, CreateGroupEntry{Name: ref.Name, ScriptID: ref.ScriptID, VUsers: ref.VUsers, RuntimeSettings: ref.RuntimeSettings})
	}
	return groups
}

func storedGroupAuth(server *Server, scenarioID string) map[string]dsl.AuthConfig {
	out := map[string]dsl.AuthConfig{}
	for _, ref := range server.runner.scenarios[scenarioID].Scripts {
		if ref.RuntimeSettings != nil && ref.RuntimeSettings.HTTP != nil {
			out[ref.Name] = ref.RuntimeSettings.HTTP.Auth
		}
	}
	return out
}

func TestScenarioUpdateRefusesRenamedSharedScriptGroupWithMaskedCredentials(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "Shared"))
	base := CreateScenarioRequest{
		Name: "Shared script", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{
			{Name: "one", ScriptID: "script-a", VUsers: 1, RuntimeSettings: basicAuthRuntime("user-one", "pw-one")},
			{Name: "two", ScriptID: "script-a", VUsers: 1, RuntimeSettings: basicAuthRuntime("user-two", "pw-two")},
		},
	}
	scenario, err := server.runner.StoreScenario(base)
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	before := storedGroupAuth(server, scenario.ID)

	update := base
	update.Groups = editorEchoGroups(t, server, scenario.ID)
	update.Groups[0].Name = "uno"
	_, _, err = server.runner.UpdateScenario(scenario.ID, update)
	if err == nil || !strings.Contains(err.Error(), `group "uno"`) || !strings.Contains(err.Error(), "http.auth.password") {
		t.Fatalf("UpdateScenario after rename = %v, want a refusal naming group \"uno\" and its masked password", err)
	}
	after := storedGroupAuth(server, scenario.ID)
	if !reflect.DeepEqual(after, before) || len(after) != 2 {
		t.Fatalf("stored rows changed on a refused save: before %#v after %#v", before, after)
	}

	// A save that keeps the names still restores both groups' credentials.
	update.Groups = editorEchoGroups(t, server, scenario.ID)
	if _, ok, err := server.runner.UpdateScenario(scenario.ID, update); err != nil || !ok {
		t.Fatalf("UpdateScenario without rename: ok=%v err=%v", ok, err)
	}
	for name, auth := range storedGroupAuth(server, scenario.ID) {
		if !isReservedRuntimeOverrideSecretReference(auth.Password) || !isReservedRuntimeOverrideSecretReference(auth.Username) {
			t.Fatalf("group %s auth = %#v, want kept credential references", name, auth)
		}
	}
}

func TestScenarioCreateRefusesCopiedMaskedCredentials(t *testing.T) {
	for _, partial := range []bool{true, false} {
		server, _ := newRuntimeOverrideTestServer(t)
		server.runner.StoreScript(httpScript("script-a", "A"))
		row := basicAuthRuntime("svc", "pw")
		row.Env = map[string]string{"API_TOKEN": "token-value"}
		if partial {
			row.OverrideFields = []string{"http.auth.type", "http.auth.username", "http.auth.password", "env.API_TOKEN"}
		}
		source, err := server.runner.StoreScenario(CreateScenarioRequest{
			Name: "Source", Duration: "1m", ScenarioMode: "vuser_driven",
			Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: row}},
		})
		if err != nil {
			t.Fatalf("partial=%v StoreScenario source: %v", partial, err)
		}
		copyReq := CreateScenarioRequest{
			Name: "Source (copy)", Duration: "1m", ScenarioMode: "vuser_driven",
			Groups: editorEchoGroups(t, server, source.ID),
		}
		_, err = server.runner.StoreScenario(copyReq)
		if err == nil || !strings.Contains(err.Error(), "http.auth.password") || !strings.Contains(err.Error(), "env.API_TOKEN") {
			t.Fatalf("partial=%v copy with masked credentials = %v, want a refusal naming the credentials", partial, err)
		}
		if len(server.runner.scenarios) != 1 {
			t.Fatalf("partial=%v refused copy stored a scenario: %d scenarios", partial, len(server.runner.scenarios))
		}
	}
}

func TestScenarioCopyWithItsSourceKeepsTheSourcesStoredCredentials(t *testing.T) {
	for _, partial := range []bool{true, false} {
		server, _ := newRuntimeOverrideTestServer(t)
		server.runner.StoreScript(httpScript("script-a", "A"))
		row := basicAuthRuntime("svc", "pw")
		row.Env = map[string]string{"API_TOKEN": "token-value"}
		if partial {
			row.OverrideFields = []string{"http.auth.type", "http.auth.username", "http.auth.password", "env.API_TOKEN"}
		}
		source, err := server.runner.StoreScenario(CreateScenarioRequest{
			Name: "Source", Duration: "1m", ScenarioMode: "vuser_driven",
			Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: row}},
		})
		if err != nil {
			t.Fatalf("partial=%v StoreScenario source: %v", partial, err)
		}
		copied, err := server.runner.StoreScenario(CreateScenarioRequest{
			Name: "Source (copy)", Duration: "1m", ScenarioMode: "vuser_driven",
			Groups:           editorEchoGroups(t, server, source.ID),
			SourceScenarioID: source.ID,
		})
		if err != nil {
			t.Fatalf("partial=%v copy with its source: %v", partial, err)
		}
		want := server.runner.scenarios[source.ID].Scripts[0].RuntimeSettings
		got := server.runner.scenarios[copied.ID].Scripts[0].RuntimeSettings
		if got == nil || got.HTTP == nil || !reflect.DeepEqual(got.HTTP.Auth, want.HTTP.Auth) || got.Env["API_TOKEN"] != want.Env["API_TOKEN"] {
			t.Fatalf("partial=%v copied row = %#v, want the source's credential references %#v", partial, got, want)
		}
		if !isReservedRuntimeOverrideSecretReference(got.HTTP.Auth.Password) || !isReservedRuntimeOverrideSecretReference(got.Env["API_TOKEN"]) {
			t.Fatalf("partial=%v copied credentials = %q / %q, want stored references", partial, got.HTTP.Auth.Password, got.Env["API_TOKEN"])
		}
		if partial && !slices.Contains(got.OverrideFields, "http.auth.password") {
			t.Fatalf("copied override_fields = %v, want the credential still listed", got.OverrideFields)
		}

		// Deleting the source keeps the credentials the copy still uses.
		secrets := server.runner.projectSecretStore.(*runtimeProjectionSecretStore)
		before := len(secrets.values)
		if !server.runner.DeleteScenario(source.ID) {
			t.Fatalf("partial=%v delete source failed", partial)
		}
		if after := len(secrets.values); after != before || before == 0 {
			t.Fatalf("partial=%v stored credentials %d -> %d after deleting the source, want the copy's kept", partial, before, after)
		}
	}
}

func TestScenarioCopyRefusesASourceOutsideTheCopysProject(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "A"))
	source, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Source", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: basicAuthRuntime("svc", "pw")}},
	})
	if err != nil {
		t.Fatalf("StoreScenario source: %v", err)
	}
	for name, req := range map[string]CreateScenarioRequest{
		"unknown source": {SourceScenarioID: "missing"},
		"other project":  {SourceScenarioID: source.ID, ProjectID: "other-project"},
	} {
		req.Name, req.Duration, req.ScenarioMode = "Copy", "1m", "vuser_driven"
		req.Groups = editorEchoGroups(t, server, source.ID)
		if _, err := server.runner.StoreScenario(req); err == nil || !strings.Contains(err.Error(), "source_scenario_id") {
			t.Fatalf("%s: StoreScenario = %v, want a source_scenario_id refusal", name, err)
		}
	}
}

// The source of a copy is needed only to restore the copy's masked
// credentials: a copy without any saves even when its source is gone, and a
// redaction rule's [REDACTED] replacement is not a mask.
func TestScenarioCopyWithoutMasksSavesWhenItsSourceIsGone(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "A"))
	copied, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Copy", Duration: "1m", ScenarioMode: "vuser_driven",
		SourceScenarioID: "deleted-source",
		RuntimeSettings: &RuntimeSettingsOverride{
			Pacing:         &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 100},
			RedactionRules: []engine.RedactionRule{{Name: "ssn", Pattern: `\d{3}-\d{2}-\d{4}`, Replacement: "[REDACTED]"}},
		},
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1}},
	})
	if err != nil || copied == nil {
		t.Fatalf("copy without masks and a missing source = %v, want saved", err)
	}
}

func TestScenarioUpdateScriptSwapNeverAdoptsAnotherGroupsCredentials(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "A"))
	server.runner.StoreScript(httpScript("script-b", "B"))
	base := CreateScenarioRequest{
		Name: "Swap", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{
			{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: basicAuthRuntime("user-a", "pw-a")},
			{Name: "B", ScriptID: "script-b", VUsers: 1, RuntimeSettings: basicAuthRuntime("user-b", "pw-b")},
		},
	}
	scenario, err := server.runner.StoreScenario(base)
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	update := base
	update.Groups = editorEchoGroups(t, server, scenario.ID)
	update.Groups[0].ScriptID = "script-b"
	if got := existingGroupRuntime(server.runner.scenarios[scenario.ID], update.Groups, 0); got != nil {
		t.Fatalf("group A on B's script matched prior %#v, want no prior", got.HTTP)
	}
	_, _, err = server.runner.UpdateScenario(scenario.ID, update)
	if err == nil || !strings.Contains(err.Error(), `group "A"`) {
		t.Fatalf("UpdateScenario after a script swap = %v, want a refusal naming group \"A\"", err)
	}
}

func TestScenarioUpdateGroupMovedOntoADeletedGroupsScriptNeverAdoptsItsCredentials(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "A"))
	server.runner.StoreScript(httpScript("script-b", "B"))
	base := CreateScenarioRequest{
		Name: "Move", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{
			{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: basicAuthRuntime("user-a", "pw-a")},
			{Name: "B", ScriptID: "script-b", VUsers: 1, RuntimeSettings: basicAuthRuntime("user-b", "pw-b")},
		},
	}
	scenario, err := server.runner.StoreScenario(base)
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	// Delete B and move A onto B's script, echoing A's masked row.
	update := base
	update.Groups = editorEchoGroups(t, server, scenario.ID)[:1]
	update.Groups[0].ScriptID = "script-b"
	if got := existingGroupRuntime(server.runner.scenarios[scenario.ID], update.Groups, 0); got != nil {
		t.Fatalf("group A on deleted group B's script matched prior %#v, want no prior", got.HTTP)
	}
	_, _, err = server.runner.UpdateScenario(scenario.ID, update)
	if err == nil || !strings.Contains(err.Error(), `group "A"`) {
		t.Fatalf("UpdateScenario after moving A onto B's script = %v, want a refusal naming group \"A\"", err)
	}

	// A renamed group on its own script still keeps its credentials.
	rename := base
	rename.Groups = editorEchoGroups(t, server, scenario.ID)
	rename.Groups[1].Name = "B2"
	if got := existingGroupRuntime(server.runner.scenarios[scenario.ID], rename.Groups, 1); got == nil {
		t.Fatalf("renamed group B2 on its own script found no prior")
	}
}

func TestReconcileRestoresVariantSentinels(t *testing.T) {
	prior := &RuntimeSettingsOverride{
		HTTP:  &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: "svc", Password: "{{secret.MY_PW}}"}},
		Kafka: &dsl.KafkaConfig{Brokers: []string{"b1:9092"}, SASLMechanism: "PLAIN", SASLUsername: "kuser", SASLPassword: "{{secret.KAFKA_PW}}"},
	}
	for _, sentinel := range []string{scrub.Redacted, "[redacted]", " [REDACTED] "} {
		incoming := &RuntimeSettingsOverride{
			HTTP:  &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: "svc", Password: sentinel}},
			Kafka: &dsl.KafkaConfig{Brokers: []string{"b1:9092"}, SASLMechanism: "PLAIN", SASLUsername: "kuser", SASLPassword: sentinel},
		}
		report := &runtimeReconcileReport{}
		got := reconcileGroupRuntimeSecretsReporting(incoming, prior, report)
		if got.HTTP.Auth.Password != "{{secret.MY_PW}}" || got.Kafka.SASLPassword != "{{secret.KAFKA_PW}}" || report.err("scenario") != nil {
			t.Fatalf("sentinel %q: http=%q kafka=%q err=%v, want both restored", sentinel, got.HTTP.Auth.Password, got.Kafka.SASLPassword, report.err("scenario"))
		}
		report = &runtimeReconcileReport{}
		reconcileGroupRuntimeSecretsReporting(incoming, nil, report)
		if err := report.err("scenario"); err == nil || !strings.Contains(err.Error(), "http.auth.password") || !strings.Contains(err.Error(), "kafka.sasl_password") {
			t.Fatalf("sentinel %q with no prior: err=%v, want both paths refused", sentinel, err)
		}
	}
}

func TestScenarioUpdateWithVariantSentinelKeepsStoredReference(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "A"))
	base := CreateScenarioRequest{
		Name: "Variant", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: basicAuthRuntime("svc", "{{secret.MY_PW}}")}},
	}
	scenario, err := server.runner.StoreScenario(base)
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	for _, sentinel := range []string{"[redacted]", " [REDACTED] "} {
		update := base
		update.Groups = []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: basicAuthRuntime("svc", sentinel)}}
		if _, ok, err := server.runner.UpdateScenario(scenario.ID, update); err != nil || !ok {
			t.Fatalf("sentinel %q: UpdateScenario ok=%v err=%v", sentinel, ok, err)
		}
		if got := storedGroupAuth(server, scenario.ID)["A"].Password; got != "{{secret.MY_PW}}" {
			t.Fatalf("sentinel %q: stored password = %q, want the project reference kept", sentinel, got)
		}
	}
}

func TestReconcileURLPlaceholderInAnyUserinfoPart(t *testing.T) {
	const prior = "https://olduser:oldpw@proxy.test:8080/"
	cases := []struct {
		incoming string
		want     string
		resolved bool
	}{
		{incoming: scrub.Redacted, want: prior, resolved: true},
		{incoming: "https://%5BREDACTED%5D@proxy.test:8080/", want: prior, resolved: true},
		{incoming: "https://olduser:[REDACTED]@proxy.test:8080/", want: prior, resolved: true},
		{incoming: "https://olduser:%5BREDACTED%5D@proxy.test:8080/", want: prior, resolved: true},
		{incoming: "https://newuser:[REDACTED]@proxy.test:8080/", resolved: false},
		{incoming: "https://newuser:%5BREDACTED%5D@proxy.test:8080/", resolved: false},
		{incoming: "https://[REDACTED]:newpass@proxy.test:8080/", resolved: false},
	}
	for _, tc := range cases {
		got, resolved := reconcileMaskedURLChecked(tc.incoming, prior)
		if resolved != tc.resolved || (tc.resolved && got != tc.want) {
			t.Fatalf("reconcile %q = %q resolved=%v, want %q resolved=%v", tc.incoming, got, resolved, tc.want, tc.resolved)
		}
	}
	// Each URL leaf reports its own path.
	incoming := &RuntimeSettingsOverride{
		BaseURL:       "https://newuser:[REDACTED]@app.test/",
		HTTP:          &dsl.HTTPConfig{Proxy: dsl.ProxyConfig{URL: "https://newuser:[REDACTED]@proxy.test/"}},
		BrowserConfig: &dsl.BrowserConfig{Proxy: dsl.BrowserProxyConfig{Server: "https://newuser:%5BREDACTED%5D@proxy.test/"}},
	}
	report := &runtimeReconcileReport{}
	reconcileGroupRuntimeSecretsReporting(incoming, &RuntimeSettingsOverride{
		BaseURL:       "https://u:p@app.test/",
		HTTP:          &dsl.HTTPConfig{Proxy: dsl.ProxyConfig{URL: "https://u:p@proxy.test/"}},
		BrowserConfig: &dsl.BrowserConfig{Proxy: dsl.BrowserProxyConfig{Server: "https://u:p@proxy.test/"}},
	}, report)
	err := report.err("scenario")
	for _, path := range []string{"base_url", "http.proxy.url", "browser_config.proxy.server"} {
		if err == nil || !strings.Contains(err.Error(), path) {
			t.Fatalf("placeholder password refusal = %v, want it to name %s", err, path)
		}
	}
}

func TestScenarioUpdateRefusesURLPlaceholderPasswordForANewUser(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "A"))
	base := CreateScenarioRequest{
		Name: "URL", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{BaseURL: "https://olduser:oldpw@app.test/"}}},
	}
	scenario, err := server.runner.StoreScenario(base)
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	storedBefore := server.runner.scenarios[scenario.ID].Scripts[0].RuntimeSettings.BaseURL
	update := base
	update.Groups = []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{BaseURL: "https://newuser:[REDACTED]@app.test/"}}}
	if _, _, err := server.runner.UpdateScenario(scenario.ID, update); err == nil || !strings.Contains(err.Error(), "base_url") {
		t.Fatalf("UpdateScenario with a placeholder password = %v, want a refusal naming base_url", err)
	}
	if got := server.runner.scenarios[scenario.ID].Scripts[0].RuntimeSettings.BaseURL; got != storedBefore {
		t.Fatalf("stored base_url changed on a refused save: %q -> %q", storedBefore, got)
	}
}

func TestReconcileProtocolMapKeys(t *testing.T) {
	prior := &RuntimeSettingsOverride{
		GRPC: &dsl.GRPCConfig{Metadata: map[string]string{"Authorization": "{{secret.GRPC_AUTH}}", "x-tenant": "east"}},
		JMS:  &dsl.JMSConfig{Properties: map[string]string{"password": "{{secret.JMS_PW}}"}},
	}
	report := &runtimeReconcileReport{}
	got := reconcileGroupRuntimeSecretsReporting(&RuntimeSettingsOverride{
		GRPC: &dsl.GRPCConfig{Metadata: map[string]string{"authorization": scrub.Redacted, "x-tenant": "east"}},
	}, prior, report)
	if got.GRPC.Metadata["authorization"] != "{{secret.GRPC_AUTH}}" || report.err("scenario") != nil {
		t.Fatalf("case-changed metadata key = %#v err=%v, want the prior credential restored", got.GRPC.Metadata, report.err("scenario"))
	}

	report = &runtimeReconcileReport{}
	got = reconcileGroupRuntimeSecretsReporting(&RuntimeSettingsOverride{
		JMS: &dsl.JMSConfig{Properties: map[string]string{"jms.password": scrub.Redacted}},
	}, prior, report)
	if err := report.err("scenario"); err == nil || !strings.Contains(err.Error(), "jms.properties") {
		t.Fatalf("renamed property key with a mask: err=%v, want a refusal naming the key", err)
	}
	if _, kept := got.JMS.Properties["jms.password"]; kept {
		t.Fatalf("renamed property kept the sentinel: %#v", got.JMS.Properties)
	}
}

func TestScenarioUpdateRefusesV1KafkaEchoWithNoStoredValue(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "A"))
	base := CreateScenarioRequest{
		Name: "Kafka", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1}},
	}
	scenario, err := server.runner.StoreScenario(base)
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	update := base
	update.Groups = []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{
		Kafka: &dsl.KafkaConfig{Brokers: []string{"b1:9092"}, SASLMechanism: "PLAIN", SASLUsername: scrub.Redacted, SASLPassword: scrub.Redacted},
	}}}
	if _, _, err := server.runner.UpdateScenario(scenario.ID, update); err == nil || !strings.Contains(err.Error(), "kafka.sasl_password") {
		t.Fatalf("UpdateScenario with an unmatched kafka mask = %v, want a refusal naming kafka.sasl_password", err)
	}
}

func TestCreateTestRequestRestoresGroupBrowserEchoFromInheritedRoot(t *testing.T) {
	headless := true
	prior := &StoredScenario{
		Name: "Browser", Duration: "1m",
		RuntimeSettings: &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{
			Headless:        &headless,
			HTTPCredentials: dsl.BrowserHTTPCredentials{Username: "{{secret.ROOT_USER}}", Password: "{{secret.ROOT_PW}}"},
			Proxy:           dsl.BrowserProxyConfig{Server: "http://proxy.test:3128", Username: "proxy-user", Password: "{{secret.PROXY_PW}}"},
		}},
		Scripts: []ScenarioScriptRef{{Order: 0, ScriptID: "script-a", Name: "A", VUsers: 1}},
	}
	groupBrowser := maskRuntimeSettings(prior.RuntimeSettings).BrowserConfig
	groupBrowser.DeviceProfile = "iphone_13"
	req := CreateTestRequest{Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{BrowserConfig: groupBrowser}}}}

	got := createTestRequestFromScenario(req, prior)
	if got.runtimeSecretReconcileErr != nil {
		t.Fatalf("reconcile error = %v, want the inherited credentials restored", got.runtimeSecretReconcileErr)
	}
	browser := got.Groups[0].RuntimeSettings.BrowserConfig
	if browser.HTTPCredentials.Password != "{{secret.ROOT_PW}}" || browser.HTTPCredentials.Username != "{{secret.ROOT_USER}}" ||
		browser.Proxy.Password != "{{secret.PROXY_PW}}" || browser.DeviceProfile != "iphone_13" {
		t.Fatalf("group browser_config = %#v, want root credentials with the edited device profile", browser)
	}
}

func TestCreateTestRequestRefusesRenamedSharedScriptGroupWithMaskedCredentials(t *testing.T) {
	prior := &StoredScenario{
		Name: "Shared", Duration: "1m",
		Scripts: []ScenarioScriptRef{
			{Order: 0, ScriptID: "shared", Name: "one", VUsers: 1, RuntimeSettings: basicAuthRuntime("user-one", "{{secret.ONE}}")},
			{Order: 1, ScriptID: "shared", Name: "two", VUsers: 1, RuntimeSettings: basicAuthRuntime("user-two", "{{secret.TWO}}")},
		},
	}
	req := CreateTestRequest{Groups: []CreateGroupEntry{
		{Name: "uno", ScriptID: "shared", VUsers: 1, RuntimeSettings: maskRuntimeSettings(prior.Scripts[0].RuntimeSettings)},
		{Name: "two", ScriptID: "shared", VUsers: 1, RuntimeSettings: maskRuntimeSettings(prior.Scripts[1].RuntimeSettings)},
	}}
	got := createTestRequestFromScenario(req, prior)
	if got.runtimeSecretReconcileErr == nil || !strings.Contains(got.runtimeSecretReconcileErr.Error(), `group "uno"`) {
		t.Fatalf("reconcile error = %v, want a refusal naming group \"uno\"", got.runtimeSecretReconcileErr)
	}
	if got.Groups[1].RuntimeSettings.HTTP.Auth.Password != "{{secret.TWO}}" {
		t.Fatalf("group two password = %q, want its own reference", got.Groups[1].RuntimeSettings.HTTP.Auth.Password)
	}
}

func TestLibraryImportDropsUnrestorableMaskedCredentials(t *testing.T) {
	partial := basicAuthRuntime(scrub.Redacted, scrub.Redacted)
	partial.Env = map[string]string{"API_TOKEN": scrub.Redacted, "REGION": "east"}
	partial.OverrideFields = []string{"http.auth.type", "http.auth.username", "http.auth.password", "env.API_TOKEN", "env.REGION"}
	onlyCredentials := &RuntimeSettingsOverride{Env: map[string]string{"API_TOKEN": scrub.Redacted}, OverrideFields: []string{"env.API_TOKEN"}}
	req := CreateScenarioRequest{Groups: []CreateGroupEntry{
		{Name: "A", ScriptID: "script-a", RuntimeSettings: partial},
		{Name: "B", ScriptID: "script-b", RuntimeSettings: onlyCredentials},
	}}
	notes := dropUnresolvedRuntimeSentinels(&req, nil)
	if len(notes) != 2 || !strings.Contains(notes[0], `group "A"`) || !strings.Contains(notes[0], "http.auth.password") || !strings.Contains(notes[0], "env.API_TOKEN") {
		t.Fatalf("notes = %q, want one per row naming the dropped credentials", notes)
	}
	row := req.Groups[0].RuntimeSettings
	if strings.Join(row.OverrideFields, ",") != "http.auth.type,env.REGION" || row.Env["REGION"] != "east" {
		t.Fatalf("partial row = fields %v env %v, want credential paths dropped and other fields kept", row.OverrideFields, row.Env)
	}
	if req.Groups[1].RuntimeSettings != nil {
		t.Fatalf("row with only credentials = %#v, want no override (never an empty v1 row)", req.Groups[1].RuntimeSettings)
	}
	report := &runtimeReconcileReport{}
	reconcileGroupRuntimeSecretsReporting(row, nil, report)
	if err := report.err("scenario"); err != nil {
		t.Fatalf("dropped row still carries a sentinel: %v", err)
	}
}

func TestReconcileRefusesMaskedIdentityAndCertificateAfterAnEdit(t *testing.T) {
	prior := &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{
		Session:            &dsl.BrowserSessionConfig{Strategy: "login_steps", Identities: []dsl.BrowserIdentity{{Username: "alice", Password: "{{secret.ALICE_PW}}"}}},
		ClientCertificates: []dsl.BrowserClientCertificate{{Origin: "https://a.test", PfxPath: "/certs/a.pfx", Passphrase: "{{secret.CERT_PW}}"}},
	}}
	unchanged := &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{
		Session:            &dsl.BrowserSessionConfig{Strategy: "login_steps", Identities: []dsl.BrowserIdentity{{Username: "alice", Password: scrub.Redacted}}},
		ClientCertificates: []dsl.BrowserClientCertificate{{Origin: "https://a.test", PfxPath: "/certs/a.pfx", Passphrase: scrub.Redacted}},
	}}
	report := &runtimeReconcileReport{}
	got := reconcileGroupRuntimeSecretsReporting(unchanged, prior, report)
	if report.err("scenario") != nil || got.BrowserConfig.Session.Identities[0].Password != "{{secret.ALICE_PW}}" || got.BrowserConfig.ClientCertificates[0].Passphrase != "{{secret.CERT_PW}}" {
		t.Fatalf("unchanged echo: err=%v browser=%#v, want both restored", report.err("scenario"), got.BrowserConfig)
	}
	edited := &RuntimeSettingsOverride{BrowserConfig: &dsl.BrowserConfig{
		Session:            &dsl.BrowserSessionConfig{Strategy: "login_steps", Identities: []dsl.BrowserIdentity{{Username: "alice2", Password: scrub.Redacted}}},
		ClientCertificates: []dsl.BrowserClientCertificate{{Origin: "https://b.test", PfxPath: "/certs/a.pfx", Passphrase: scrub.Redacted}},
	}}
	report = &runtimeReconcileReport{}
	reconcileGroupRuntimeSecretsReporting(edited, prior, report)
	err := report.err("scenario")
	for _, path := range []string{"browser_config.session.identities.0.password", "browser_config.client_certificates.0.passphrase"} {
		if err == nil || !strings.Contains(err.Error(), path) {
			t.Fatalf("edited identity/certificate: err=%v, want it to name %s", err, path)
		}
	}
}

func TestLibraryImportDropsMaskedBrowserCredentialsFromAPartialRow(t *testing.T) {
	headless := true
	row := &RuntimeSettingsOverride{
		BrowserConfig: &dsl.BrowserConfig{
			Headless:           &headless,
			HTTPCredentials:    dsl.BrowserHTTPCredentials{Username: scrub.Redacted, Password: scrub.Redacted},
			ClientCertificates: []dsl.BrowserClientCertificate{{Origin: "https://a.test", PfxPath: "/certs/a.pfx", Passphrase: scrub.Redacted}},
		},
		OverrideFields: []string{"browser.headless", "browser_config.http_credentials.username", "browser.http_credentials.password", "browser.client_certificates"},
	}
	req := CreateScenarioRequest{Groups: []CreateGroupEntry{{Name: "A", ScriptID: "s", RuntimeSettings: row}}}
	notes := dropUnresolvedRuntimeSentinels(&req, nil)
	if len(notes) != 1 || !strings.Contains(notes[0], "browser_config.http_credentials.password") || !strings.Contains(notes[0], "client_certificates.0.passphrase") {
		t.Fatalf("notes = %q, want the browser credentials named", notes)
	}
	got := req.Groups[0].RuntimeSettings
	if strings.Join(got.OverrideFields, ",") != "browser.headless" {
		t.Fatalf("override_fields = %v, want only browser.headless", got.OverrideFields)
	}
	script := &dsl.Script{Protocol: "browser", Config: dsl.ScriptConfig{Browser: dsl.BrowserConfig{HTTPCredentials: dsl.BrowserHTTPCredentials{Username: "own-user", Password: "own-pw"}}}}
	if err := applyRuntimeOverrides(script, got); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if script.Config.Browser.HTTPCredentials.Username != "own-user" || script.Config.Browser.HTTPCredentials.Password != "own-pw" {
		t.Fatalf("browser credentials = %+v, want the script's own", script.Config.Browser.HTTPCredentials)
	}
}

func TestLibraryImportKeepsScriptCredentialsUnderAMaskedWholeSectionRow(t *testing.T) {
	row := basicAuthRuntime(scrub.Redacted, scrub.Redacted)
	row.HTTP.MaxMetaRefresh = 3
	row.Env = map[string]string{"API_TOKEN": scrub.Redacted, "REGION": "east"}
	req := CreateScenarioRequest{Groups: []CreateGroupEntry{{Name: "A", ScriptID: "s", RuntimeSettings: row}}}
	notes := dropUnresolvedRuntimeSentinels(&req, nil)
	if len(notes) != 1 || !strings.Contains(notes[0], "http.auth.password") {
		t.Fatalf("notes = %q, want the http credentials named", notes)
	}
	got := req.Groups[0].RuntimeSettings
	script := &dsl.Script{Protocol: "http", Config: dsl.ScriptConfig{
		HTTP: dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: "own-user", Password: "own-pw"}},
	}}
	if err := applyRuntimeOverrides(script, got); err != nil {
		t.Fatalf("apply: %v", err)
	}
	auth := script.Config.HTTP.Auth
	if auth.Type != "basic" || auth.Username != "own-user" || auth.Password != "own-pw" {
		t.Fatalf("auth = %+v, want the script's own credentials (never basic with empty credentials)", auth)
	}
	if script.Config.HTTP.MaxMetaRefresh != 3 {
		t.Fatalf("max_meta_refresh = %d, want the row's other setting kept", script.Config.HTTP.MaxMetaRefresh)
	}
	if slices.Contains(got.OverrideFields, "env.API_TOKEN") || !slices.Contains(got.OverrideFields, "env.REGION") || got.Env["REGION"] != "east" {
		t.Fatalf("row = fields %v env %v, want the masked token dropped and the region kept", got.OverrideFields, got.Env)
	}
}

func TestReconcileReportsAnUnmatchedMaskedJavaArgument(t *testing.T) {
	incoming := &RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{AdditionalVMParameters: []string{"-Xmx512m", scrub.Redacted}}}
	report := &runtimeReconcileReport{}
	reconcileGroupRuntimeSecretsReporting(incoming, nil, report)
	if !slices.Contains(report.unresolved, "java_vuser.additional_vm_parameters") {
		t.Fatalf("unresolved = %q, want the Java argument reported", report.unresolved)
	}
	req := CreateScenarioRequest{Groups: []CreateGroupEntry{{Name: "A", ScriptID: "s", RuntimeSettings: incoming}}}
	dropUnresolvedRuntimeSentinels(&req, nil)
	if got := req.Groups[0].RuntimeSettings; got != nil {
		t.Fatalf("row = %#v, want no override once the masked Java argument is dropped", got)
	}
}

// A whole-section (v1) row with an unrestorable credential becomes a partial
// row listing every path of each whole section it carried except the dropped
// credential leaves: the row still resets what its sections reset (as the
// source's runs did), and the script's own credential applies.
func TestLibraryImportKeepsWholeSectionResetsAroundADroppedCredential(t *testing.T) {
	row := basicAuthRuntime(scrub.Redacted, scrub.Redacted)
	row.HTTP.RequestTimeoutMs = 4500
	row.HTTP.CacheExcludedMIMETypes = []string{"video/mp4"}
	row.HTTP.KeepAlive = dsl.BoolPtr(false)
	row.Kafka = &dsl.KafkaConfig{Topic: "orders", SASLUsername: scrub.Redacted, SASLPassword: scrub.Redacted}
	row.ThinkTime = &dsl.ThinkTimeConfig{}
	req := CreateScenarioRequest{Groups: []CreateGroupEntry{{Name: "A", ScriptID: "s", RuntimeSettings: row}}}
	notes := dropUnresolvedRuntimeSentinels(&req, nil)
	if len(notes) != 1 || !strings.Contains(notes[0], "http.auth.password") || !strings.Contains(notes[0], "the rest of each section it replaced is still reset") {
		t.Fatalf("notes = %q, want the dropped credential and the conversion named", notes)
	}
	got := req.Groups[0].RuntimeSettings
	if _, err := normalizeRuntimeOverrideFields(got.OverrideFields); err != nil {
		t.Fatalf("override_fields %v: %v", got.OverrideFields, err)
	}
	for _, dropped := range []string{"http", "http.auth", "http.auth.username", "http.auth.password", "kafka", "kafka.sasl_username", "kafka.sasl_password"} {
		if slices.Contains(got.OverrideFields, dropped) {
			t.Fatalf("override_fields = %v, want %s not listed", got.OverrideFields, dropped)
		}
	}
	for _, listed := range []string{"http.auth.type", "http.request_timeout_ms", "http.max_meta_refresh", "http.proxy", "kafka.topic", "kafka.brokers", "think_time"} {
		if !slices.Contains(got.OverrideFields, listed) {
			t.Fatalf("override_fields = %v, want %s listed (every path of the whole sections)", got.OverrideFields, listed)
		}
	}
	script := &dsl.Script{Protocol: "http", Config: dsl.ScriptConfig{
		HTTP: dsl.HTTPConfig{
			Auth:           dsl.AuthConfig{Type: "basic", Username: "own-user", Password: "own-pw"},
			MaxMetaRefresh: 7,
			KeepAlive:      dsl.BoolPtr(true),
			TLS:            dsl.TLSConfig{InsecureSkipVerify: true},
		},
		ThinkTime: dsl.ThinkTimeConfig{Type: "fixed"},
	}}
	if err := applyRuntimeOverrides(script, got); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if script.Config.HTTP.Auth.Username != "own-user" || script.Config.HTTP.Auth.Password != "own-pw" {
		t.Fatalf("auth = %+v, want the script's own credentials", script.Config.HTTP.Auth)
	}
	if script.Config.HTTP.RequestTimeoutMs != 4500 || !slices.Equal(script.Config.HTTP.CacheExcludedMIMETypes, []string{"video/mp4"}) || script.Config.HTTP.KeepAlive == nil || *script.Config.HTTP.KeepAlive {
		t.Fatalf("http = %+v, want the row's settings applied", script.Config.HTTP)
	}
	if script.Config.HTTP.MaxMetaRefresh != 0 || script.Config.HTTP.TLS.InsecureSkipVerify {
		t.Fatalf("http = %+v, want the settings the whole section left empty still reset", script.Config.HTTP)
	}
	if script.Config.ThinkTime.Type != "" {
		t.Fatalf("think_time = %+v, want the empty section the row gave still reset", script.Config.ThinkTime)
	}
}

// A whole-section (v1) row whose masked credential header cannot be restored
// keeps its header map listed whole: the source's runs replaced the script's
// headers with the row's, so the script's other headers stay reset, and the
// script's own value for the dropped header does not apply either.
func TestLibraryImportKeepsAWholeHeaderMapAroundADroppedCredentialHeader(t *testing.T) {
	row := &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{
		DefaultHeaders:   map[string]string{"Authorization": scrub.Redacted, "X-Env": "prod"},
		RequestTimeoutMs: 4500,
	}}
	req := CreateScenarioRequest{Groups: []CreateGroupEntry{{Name: "A", ScriptID: "s", RuntimeSettings: row}}}
	notes := dropUnresolvedRuntimeSentinels(&req, nil)
	if len(notes) != 1 || !strings.Contains(notes[0], "http.default_headers.Authorization") || !strings.Contains(notes[0], "http.default_headers still replaces the script's whole map") {
		t.Fatalf("notes = %q, want the dropped header named and the whole map said to still apply", notes)
	}
	got := req.Groups[0].RuntimeSettings
	if !slices.Contains(got.OverrideFields, "http.default_headers") || slices.Contains(got.OverrideFields, "http.default_headers.X-Env") {
		t.Fatalf("override_fields = %v, want the header map listed whole", got.OverrideFields)
	}
	script := &dsl.Script{Protocol: "http", Config: dsl.ScriptConfig{HTTP: dsl.HTTPConfig{
		DefaultHeaders: map[string]string{"X-Debug": "1", "Authorization": "Bearer own"},
	}}}
	if err := applyRuntimeOverrides(script, got); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if headers := script.Config.HTTP.DefaultHeaders; len(headers) != 1 || headers["X-Env"] != "prod" {
		t.Fatalf("default headers = %v, want only the row's X-Env (the script's other headers still reset)", headers)
	}
	if script.Config.HTTP.RequestTimeoutMs != 4500 {
		t.Fatalf("request_timeout_ms = %d, want the row's other setting kept", script.Config.HTTP.RequestTimeoutMs)
	}
}

func sortedStringsCopy(values []string) []string {
	out := slices.Clone(values)
	slices.Sort(out)
	return out
}

func TestLibraryImportNamesTheWholeListDroppedWithAMaskedEntry(t *testing.T) {
	row := &RuntimeSettingsOverride{
		BrowserConfig: &dsl.BrowserConfig{ClientCertificates: []dsl.BrowserClientCertificate{
			{Origin: "https://a.test", PfxPath: "/certs/a.pfx", Passphrase: scrub.Redacted},
			{Origin: "https://b.test", PfxPath: "/certs/b.pfx"},
		}},
		OverrideFields: []string{"browser.client_certificates"},
	}
	java := &RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{AdditionalVMParameters: []string{"-Xmx512m", scrub.Redacted}}}
	req := CreateScenarioRequest{Groups: []CreateGroupEntry{
		{Name: "A", ScriptID: "s", RuntimeSettings: row},
		{Name: "B", ScriptID: "s2", RuntimeSettings: java},
	}}
	notes := dropUnresolvedRuntimeSentinels(&req, nil)
	if len(notes) != 2 || !strings.Contains(notes[0], "whole list browser.client_certificates") || !strings.Contains(notes[1], "whole list java_vuser.additional_vm_parameters") {
		t.Fatalf("notes = %q, want each dropped list named", notes)
	}
}

// A scenario copy echoes its source's masked rows; a Kafka broker list whose
// broker carries credentials reads back masked, and the create handler's
// request identity must not refuse that unchanged echo before the copy
// restores it from its source.
func TestScenarioCopyThroughTheAPIKeepsAMaskedKafkaCredentialBroker(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(kafkaScriptForProtocolApply("kafka-a"))
	row := &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{Mock: true, Topic: "orders", Brokers: []string{"k1.example.test:9092", "u:broker-secret@k2.example.test:9092"}}}
	source, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Source", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "kafka-a", VUsers: 1, RuntimeSettings: row}},
	})
	if err != nil {
		t.Fatalf("StoreScenario source: %v", err)
	}
	echo := editorEchoGroups(t, server, source.ID)
	if brokers := echo[0].RuntimeSettings.Kafka.Brokers; len(brokers) != 2 || !maskedRuntimeBroker(brokers[1]) {
		t.Fatalf("masked read brokers = %v, want the credential broker masked", brokers)
	}
	encoded, err := json.Marshal(CreateScenarioRequest{
		Name: "Source (copy)", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: echo, SourceScenarioID: source.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(encoded, &body); err != nil {
		t.Fatal(err)
	}
	rec := serveStrictRuntimeRoute(t, server, strictRuntimeRouteCase{method: http.MethodPost, path: "/api/v1/scenarios", body: body})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /scenarios copy with a masked credential broker = %d %s, want 201", rec.Code, rec.Body.String())
	}
	var created StoredScenario
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("decode created scenario: %v %s", err, rec.Body.String())
	}
	want := server.runner.scenarios[source.ID].Scripts[0].RuntimeSettings.Kafka.Brokers
	got := server.runner.scenarios[created.ID].Scripts[0].RuntimeSettings.Kafka.Brokers
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("copied brokers = %v, want the source's stored brokers %v", got, want)
	}

	// A run of the scenario echoing the masked rows, as run-only editors
	// send them, is not refused before the run restores them either.
	run := serveStrictRuntimeRoute(t, server, strictRuntimeRouteCase{method: http.MethodPost, path: "/api/v1/tests", body: map[string]any{
		"scenario_id": source.ID, "groups": body["groups"],
	}})
	if strings.Contains(run.Body.String(), "the broker list changed") {
		t.Fatalf("POST /tests echoing the masked credential broker = %d %s, want no broker refusal", run.Code, run.Body.String())
	}
}
