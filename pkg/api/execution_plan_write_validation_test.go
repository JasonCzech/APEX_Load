package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

func validateExecutionPlanRawRow(t *testing.T, row string) (int, string) {
	t.Helper()
	server := &Server{}
	return server.validateExecutionPlan(&storage.ExecutionPlan{
		Name:    "plan",
		Entries: []storage.ExecutionPlanEntry{{ScenarioID: "scenario", RuntimeOverrides: json.RawMessage(row)}},
	})
}

// A plan entry row the run would refuse (an unknown or empty override_fields
// path, a value the script validation rejects) is refused when the plan is
// saved, naming what is wrong.
func TestValidateExecutionPlanRefusesRowsTheRunCannotApply(t *testing.T) {
	refused := []struct {
		row  string
		want string
	}{
		{`{"http":{"request_timeout_ms":1000},"override_fields":["http.zz_not_a_field"]}`, "http.zz_not_a_field"},
		{`{"http":{"request_timeout_ms":1000},"override_fields":[""]}`, "empty field paths"},
		{`{"pacing":{"type":"bogus"}}`, "config.pacing.type"},
		{`{"pacing":{"type":"bogus"},"override_fields":["pacing.type"]}`, "config.pacing.type"},
		// A partial row that sets every setting an issue names owns it.
		{`{"http":{"proxy_mode":"custom","proxy":{"url":""}},"override_fields":["http.proxy_mode","http.proxy.url"]}`, "config.http.proxy.url"},
		{`{"web_runtime":{"network_simulation":{"mode":"preset","preset":"bogus"}},"override_fields":["web_runtime.network_simulation"]}`, "config.web_runtime.network_simulation.preset"},
		// An issue naming a setting the partial row sets, without its config
		// path, is the row's own: the scenario cannot clear it.
		{`{"run_logic":{"termination_mode":"bogus"},"override_fields":["run_logic.termination_mode"]}`, "termination_mode must be duration or iterations"},
		{`{"run_logic":{"termination_mode":"bogus"},"override_fields":["run_logic"]}`, "termination_mode must be duration or iterations"},
		// A browser value only the browser dry run applies (the http dry run
		// drops the section) still fails every browser group the entry runs.
		{`{"browser_config":{"engine":"firefox"}}`, "config.browser.engine"},
		{`{"browser_config":{"engine":"firefox"},"override_fields":["browser.engine"]}`, "config.browser.engine"},
		// The compact browser block sets the same values.
		{`{"browser":{"orientation":"sideways"}}`, "config.browser.orientation"},
		{`{"browser":{"device_profile":"Nokia 3310"}}`, "config.browser.device_profile"},
		{`{"browser_config":{"orientation":"sideways"}}`, "config.browser.orientation"},
	}
	for _, tc := range refused {
		status, message := validateExecutionPlanRawRow(t, tc.row)
		if status != http.StatusBadRequest || !strings.Contains(message, tc.want) {
			t.Fatalf("validate %s = (%d, %q), want 400 naming %s", tc.row, status, message, tc.want)
		}
	}
	accepted := []string{
		`{"http":{"request_timeout_ms":1000}}`,
		`{"http":{"request_timeout_ms":1000},"override_fields":["http.request_timeout_ms"]}`,
		`{"pacing":{"type":"fixed_delay","delay_ms":500}}`,
		// An open workload's pacing comes from the scenario a partial row
		// layers over; the run judges it.
		`{"run_logic":{"workload_model":"open"},"override_fields":["run_logic.workload_model"]}`,
		// A partial row layers over the scenario, which may supply the
		// sibling setting an issue names: a custom proxy's URL, an allow
		// list's hosts, a preset mode's preset.
		`{"http":{"proxy_mode":"custom"},"override_fields":["http.proxy_mode"]}`,
		`{"web_runtime":{"download_filters":{"mode":"allow_list"}},"override_fields":["web_runtime.download_filters.mode"]}`,
		`{"web_runtime":{"network_simulation":{"mode":"preset"}},"override_fields":["web_runtime.network_simulation.mode"]}`,
		// A browser issue that weighs the row's value against a setting the
		// row does not set (the session strategy a preflight URL needs) is
		// the scenario's to clear: the run judges it.
		`{"browser_config":{"session":{"preflight_url":"/lightning"}},"override_fields":["browser.session.preflight_url"]}`,
		`{"browser":{"orientation":"landscape","device_profile":"pixel_8"}}`,
		// Unknown top-level keys stay ignored, so a stored row carrying one
		// can still be saved.
		`{"think_time_multiplier":2}`,
	}
	for _, row := range accepted {
		if status, message := validateExecutionPlanRawRow(t, row); status != 0 {
			t.Fatalf("validate %s = (%d, %q), want accepted", row, status, message)
		}
	}
}

// JVM arguments are passed to the Java process as written: a typed
// credential and a {{secret.NAME}} reference are refused alike with a message
// that says so, and every other argument rule the run applies is checked at
// save.
func TestValidateExecutionPlanJVMArguments(t *testing.T) {
	jvmRow := func(parameters ...string) string {
		raw, _ := json.Marshal(map[string]any{"java_vuser": map[string]any{"additional_vm_parameters": parameters}})
		return string(raw)
	}
	for _, parameter := range []string{
		"-Djavax.net.ssl.keyStorePassword=hunter2",
		"-Djavax.net.ssl.keyStorePassword={{secret.KEYSTORE_PASS}}",
		"-Dx=user:pw@host",
		"-Dx=https://tok@host/",
		"-Dx=https://h/?token=abc",
		"-Dx=https://{{secret.U}}:{{secret.P}}@host",
	} {
		status, message := validateExecutionPlanRawRow(t, jvmRow("-Xmx512m", parameter))
		if status != http.StatusBadRequest || !strings.Contains(message, "java_vuser.additional_vm_parameters.1 cannot hold a credential") {
			t.Fatalf("validate %q = (%d, %q), want the JVM credential refusal", parameter, status, message)
		}
		if strings.Contains(message, "must be {{secret.NAME}} references") || strings.Contains(message, "must be a {{secret.NAME}} reference") || strings.Contains(message, "hunter2") {
			t.Fatalf("validate %q = %q, want no reference advice and no echoed value", parameter, message)
		}
	}
	for _, parameter := range []string{"-Dlabel={{run.id}}", "-jar", "@args.txt"} {
		status, message := validateExecutionPlanRawRow(t, jvmRow(parameter))
		if status != http.StatusBadRequest || !strings.Contains(message, "java_vuser.additional_vm_parameters.0 is invalid") {
			t.Fatalf("validate %q = (%d, %q), want the argument refused at save", parameter, status, message)
		}
	}
	// An address is not userinfo: a mail recipient or a Kerberos principal
	// is a plain value.
	if status, message := validateExecutionPlanRawRow(t, jvmRow("-Dalert.mail=ops@example.com", "-Djava.security.krb5.principal=svc@EXAMPLE.COM", "-Xmx512m")); status != 0 {
		t.Fatalf("address-like JVM properties = (%d, %q), want accepted", status, message)
	}
}

// Env names and other map keys are case-sensitive: two names differing only
// in letter case are two variables, each held to the reference rule. Struct
// keys, header names and exact repeats still collide.
func TestValidateExecutionPlanAcceptsCaseVariantMapKeys(t *testing.T) {
	accepted := []string{
		`{"env":{"Region":"a","REGION":"b"}}`,
		`{"env":{"API_TOKEN":"{{secret.A}}","api_token":"{{secret.B}}"}}`,
		`{"soap":{"namespaces":{"ns":"urn:a","NS":"urn:b"}}}`,
		`{"kafka":{"properties":{"client.id":"a","Client.Id":"b"}}}`,
	}
	for _, row := range accepted {
		if status, message := validateExecutionPlanRawRow(t, row); status != 0 {
			t.Fatalf("validate %s = (%d, %q), want accepted", row, status, message)
		}
		if masked, changed := maskExecutionPlanRuntimeOverridesRow(json.RawMessage(row)); changed {
			t.Fatalf("masked read of %s = %s, want it returned as stored", row, masked)
		}
	}
	repeated := []string{
		`{"env":{"API_TOKEN":"{{secret.A}}","API_TOKEN":"{{secret.B}}"}}`,
		`{"http":{"request_timeout_ms":1},"HTTP":{"request_timeout_ms":2}}`,
		`{"http":{"auth":{"password":"{{secret.A}}","Password":"{{secret.B}}"}}}`,
		`{"env":{"A":"1"},"ENV":{"B":"2"}}`,
		`{"http":{"default_headers":{"Authorization":"Bearer {{secret.A}}","authorization":"Bearer {{secret.B}}"}}}`,
		`{"grpc":{"metadata":{"x-tenant":"a","X-Tenant":"b"}}}`,
	}
	for _, row := range repeated {
		status, message := validateExecutionPlanRawRow(t, row)
		if status != http.StatusBadRequest || !strings.Contains(message, "repeats a key") {
			t.Fatalf("validate %s = (%d, %q), want the repeated key refused", row, status, message)
		}
	}
	// A typed credential under either casing is still caught by the
	// reference rule, not the repeat rule.
	status, message := validateExecutionPlanRawRow(t, `{"env":{"API_TOKEN":"hunter2","api_token":"{{secret.A}}"}}`)
	if status != http.StatusBadRequest || !strings.Contains(message, "env.API_TOKEN") || strings.Contains(message, "repeats a key") || strings.Contains(message, "hunter2") {
		t.Fatalf("typed env credential = (%d, %q), want the reference refusal naming env.API_TOKEN", status, message)
	}
	// Both names reach the run.
	entry := storage.ExecutionPlanEntry{ScenarioID: "scenario", RuntimeOverrides: json.RawMessage(`{"env":{"Region":"a","REGION":"b"}}`), RuntimeOverridesSchema: executionPlanRuntimeOverridesSchema}
	req, err := buildPlanEntryCreateRequest("plan", storage.DefaultProjectID, nil, entry)
	if err != nil {
		t.Fatal(err)
	}
	if req.RuntimeSettings.Env["Region"] != "a" || req.RuntimeSettings.Env["REGION"] != "b" {
		t.Fatalf("materialized env = %v, want both names", req.RuntimeSettings.Env)
	}
}

// The placeholder check refuses only what a masked read writes: a whole
// [REDACTED] value anywhere, or the placeholder inside a URL or header. A
// redaction rule's replacement text is not a masked credential.
func TestValidateExecutionPlanRedactionPlaceholderRule(t *testing.T) {
	accepted := []string{
		`{"redaction_rules":[{"pattern":"token=[^&]+","replacement":"[REDACTED]"}]}`,
		`{"redaction_rules":[{"pattern":"secret","replacement":"<[REDACTED] by policy>"}]}`,
		`{"env":{"NOTE":"values are shown as [REDACTED] in logs"}}`,
	}
	for _, row := range accepted {
		if status, message := validateExecutionPlanRawRow(t, row); status != 0 {
			t.Fatalf("validate %s = (%d, %q), want accepted", row, status, message)
		}
	}
	refused := []struct{ row, path string }{
		{`{"http":{"auth":{"password":"[REDACTED]"}}}`, "http.auth.password"},
		{`{"base_url":"https://api.example.test/?token=%5BREDACTED%5D"}`, "base_url"},
		{`{"http":{"default_headers":{"Cookie":"sid=[REDACTED]; csrf=[REDACTED]"}}}`, "http.default_headers.Cookie"},
		{`{"env":{"REGION":"[REDACTED]"}}`, "env.REGION"},
	}
	for _, tc := range refused {
		status, message := validateExecutionPlanRawRow(t, tc.row)
		if status != http.StatusBadRequest || !strings.Contains(message, tc.path) || !strings.Contains(message, "redaction placeholder") {
			t.Fatalf("validate %s = (%d, %q), want 400 naming %s", tc.row, status, message, tc.path)
		}
	}
}

// A plain username is an identity a plan may store typed; a username that is
// the credential (the only credential of an active auth block, or
// credential-shaped) must be a reference, and a stored legacy row of that
// shape is masked on read. A credential-shaped WebSocket subprotocol too.
func TestValidateExecutionPlanUsernameRule(t *testing.T) {
	accepted := []string{
		`{"http":{"auth":{"type":"basic","username":"alice","password":"{{secret.P}}"}}}`,
		`{"http":{"auth":{"type":"basic","username":"{{secret.API_KEY}}"}}}`,
		`{"http":{"auth":{"username":"alice"}},"override_fields":["http.auth.username"]}`,
		// The password a partial row leaves to the scenario may be there:
		// the run judges the merged block.
		`{"http":{"auth":{"type":"basic","username":"alice"}},"override_fields":["http.auth.type","http.auth.username"]}`,
		`{"websocket":{"subprotocol":"graphql-ws"}}`,
	}
	for _, row := range accepted {
		if status, message := validateExecutionPlanRawRow(t, row); status != 0 {
			t.Fatalf("validate %s = (%d, %q), want accepted", row, status, message)
		}
	}
	refused := []struct{ row, path string }{
		{`{"http":{"auth":{"type":"basic","username":"sk_live_abc123"}}}`, "http.auth.username"},
		// A partial row that sets the whole auth block owns its credentials.
		{`{"http":{"auth":{"type":"basic","username":"alice"}},"override_fields":["http.auth"]}`, "http.auth.username"},
		{`{"kafka":{"sasl_username":"Bearer abc123def456ghi"}}`, "kafka.sasl_username"},
		{`{"websocket":{"subprotocol":"Bearer abc123def456ghi"}}`, "websocket.subprotocol"},
	}
	for _, tc := range refused {
		status, message := validateExecutionPlanRawRow(t, tc.row)
		if status != http.StatusBadRequest || !strings.Contains(message, tc.path) || strings.Contains(message, "abc123") {
			t.Fatalf("validate %s = (%d, %q), want 400 naming %s without the value", tc.row, status, message, tc.path)
		}
	}
	masked, changed := maskExecutionPlanRuntimeOverridesRow(json.RawMessage(`{"http":{"auth":{"type":"basic","username":"sk_live_abc123"}}}`))
	if !changed || strings.Contains(string(masked), "sk_live_abc123") {
		t.Fatalf("masked legacy sole-username row = %s (changed %v), want the username redacted", masked, changed)
	}
	plain, changed := maskExecutionPlanRuntimeOverridesRow(json.RawMessage(`{"http":{"auth":{"type":"basic","username":"alice","password":"{{secret.P}}"}}}`))
	if changed || !strings.Contains(string(plain), `"alice"`) {
		t.Fatalf("masked plain-username row = %s (changed %v), want it returned as stored", plain, changed)
	}
}

// A plan entry's plain usernames run as typed whatever the row's shape (a
// whole section or a partial row), and only a credential-shaped one is
// sealed.
func TestPlanEntryProtectKeepsPlainUsernamesLiteral(t *testing.T) {
	rows := []string{
		`{"kafka":{"sasl_mechanism":"PLAIN","sasl_username":"svc","sasl_password":"{{secret.K}}"},"http":{"auth":{"type":"basic","username":"alice","password":"{{secret.P}}"},"proxy":{"username":"proxy-ops","password":"{{secret.PP}}"}}}`,
		`{"kafka":{"sasl_username":"svc"},"http":{"auth":{"username":"alice"},"proxy":{"username":"proxy-ops"}},"override_fields":["kafka.sasl_username","http.auth.username","http.proxy.username"]}`,
	}
	for _, row := range rows {
		var overrides *RuntimeSettingsOverride
		if err := json.Unmarshal([]byte(row), &overrides); err != nil {
			t.Fatal(err)
		}
		protected, values, err := protectPlanEntryRuntimeOverrideSecrets("plan-test", -1, nil, overrides, false)
		if err != nil || len(values) != 0 {
			t.Fatalf("protect %s = %d values, %v; want nothing sealed", row, len(values), err)
		}
		if protected.Kafka.SASLUsername != "svc" || protected.HTTP.Auth.Username != "alice" || protected.HTTP.Proxy.Username != "proxy-ops" {
			t.Fatalf("protect %s kept %+v / %+v, want the usernames literal", row, protected.Kafka, protected.HTTP.Auth)
		}
	}
	var shaped *RuntimeSettingsOverride
	if err := json.Unmarshal([]byte(`{"http":{"proxy":{"username":"Bearer abc123def456ghi"}}}`), &shaped); err != nil {
		t.Fatal(err)
	}
	if _, values, err := protectPlanEntryRuntimeOverrideSecrets("plan-test", -1, nil, shaped, false); err != nil || len(values) != 1 {
		t.Fatalf("credential-shaped username sealed %d values (%v), want 1", len(values), err)
	}
}

// A refusal names the entry, so a plan with many entries says which one to
// open.
func TestValidateExecutionPlanNamesTheRefusedEntry(t *testing.T) {
	server := &Server{}
	status, message := server.validateExecutionPlan(&storage.ExecutionPlan{
		Name: "plan",
		Entries: []storage.ExecutionPlanEntry{
			{Order: 0, ScenarioID: "first", RuntimeOverrides: json.RawMessage(`{"http":{"request_timeout_ms":1000}}`)},
			{Order: 1, ScenarioID: "second", ScenarioName: "Checkout", RuntimeOverrides: json.RawMessage(`{"http":{"auth":{"type":"basic","username":"alice","password":"[REDACTED]"}}}`)},
		},
	})
	if status != http.StatusBadRequest || !strings.HasPrefix(message, "entry 2 (Checkout): ") || !strings.Contains(message, "http.auth.password") {
		t.Fatalf("validate = (%d, %q), want 400 naming entry 2 (Checkout) and the path", status, message)
	}
}

// A service account runs a plan whose entry types a username beside a
// referenced password: nothing is written to the secret store and the run
// carries the username.
func TestServiceAccountExecutionPlanRunKeepsTypedUsername(t *testing.T) {
	server, _, secrets, plan := newExecutionPlanSecretAuthorityFixture(t, "service-username", false)
	secrets.mu.Lock()
	secrets.values["API_PASSWORD"] = "pw-from-store"
	secrets.mu.Unlock()
	plan.Entries[0].RuntimeOverrides = json.RawMessage(`{"http":{"auth":{"type":"basic","username":"ops","password":"{{secret.API_PASSWORD}}"},"proxy":{"username":"proxy-ops","password":"{{secret.API_PASSWORD}}"}}}`)
	plan.Entries[0].RuntimeOverridesSchema = executionPlanRuntimeOverridesSchema
	actor := testCreationActor{Type: "service_account", Subject: "plan-runner", DisplayName: "Plan runner"}
	if err := server.runner.preflightExecutionPlanRuntimeSecretAuthority(plan, "plan", "run-preflight", actor); err != nil {
		t.Fatalf("preflight = %v, want no secret-write authority needed", err)
	}
	result, err := server.runner.MaterializeAndRunExecutionPlan(plan, "plan-runner", "Plan runner", actor)
	if err != nil || result == nil || len(result.Results) != 1 || result.Results[0].TestID == "" {
		t.Fatalf("service-account plan run = %#v, %v", result, err)
	}
	secrets.mu.Lock()
	createCalls := secrets.createCalls
	secrets.mu.Unlock()
	if createCalls != 0 {
		t.Fatalf("plan run made %d secret-store Create calls, want none", createCalls)
	}
	// The run's stored root settings keep the usernames typed (a staged run
	// that cannot start releases its compiled scripts).
	server.runner.mu.RLock()
	var settings *RuntimeSettingsOverride
	if test := server.runner.tests[result.Results[0].TestID]; test != nil {
		settings = cloneRuntimeSettings(test.RuntimeSettings)
	}
	server.runner.mu.RUnlock()
	if settings == nil || settings.HTTP == nil {
		t.Fatalf("materialized test %q has no runtime settings", result.Results[0].TestID)
	}
	if settings.HTTP.Auth.Username != "ops" || settings.HTTP.Proxy.Username != "proxy-ops" || settings.HTTP.Auth.Password != "{{secret.API_PASSWORD}}" {
		t.Fatalf("run auth = %+v proxy user %q, want the typed usernames and the reference", settings.HTTP.Auth, settings.HTTP.Proxy.Username)
	}
}

// Every shared vector row of references or plain values saves: the save-time
// dry run refuses no row the run accepts.
func TestValidateExecutionPlanAcceptsEveryReferenceVectorRow(t *testing.T) {
	for _, vector := range loadRuntimeCredentialVectors(t).PlanRows {
		if len(vector.TypedPaths) > 0 {
			continue
		}
		if status, message := validateExecutionPlanRawRow(t, string(vector.Row)); status != 0 {
			t.Errorf("vector %q = (%d, %q), want accepted", vector.Name, status, message)
		}
	}
}
