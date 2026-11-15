package api

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// createQueuedPartialPacingTest queues a run whose one HTTP group overrides
// pacing through a partial row (override_fields lists the pacing leaves).
func createQueuedPartialPacingTest(t *testing.T, server *Server, scriptID string) *ManagedTest {
	t.Helper()
	server.runner.StoreScript(httpScript(scriptID, "Checkout "+scriptID))
	test, err := server.runner.CreateTest(CreateTestRequest{
		Name:     "Partial run " + scriptID,
		Duration: "5m",
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: scriptID,
			VUsers:   2,
			RuntimeSettings: &RuntimeSettingsOverride{
				Pacing:         &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 500},
				OverrideFields: []string{"pacing.type", "pacing.delay_ms"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	return test
}

func groupSettingsSnapshot(t *testing.T, server *Server, testID string) (*TestGroup, string) {
	t.Helper()
	managed, ok := server.runner.GetTest(testID)
	if !ok {
		t.Fatal("test disappeared")
	}
	group := managed.Groups[0]
	return &group, mustGroupSettingsRevision(t, server.runner, testID, "Buyers")
}

func TestUpdateTestGroupRuntimeSettingsRejectsUnknownOverrideFieldPath(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	test := createQueuedPartialPacingTest(t, server, "unknown-path")
	before, revision := groupSettingsSnapshot(t, server, test.ID)

	_, err := server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers", revision, &RuntimeSettingsOverride{
		Pacing:         &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 700},
		OverrideFields: []string{"config.pacing.type", "config.pacing.delay_ms", "http.not_a_real_field"},
	}, []string{"pacing"})
	if err == nil || !strings.Contains(err.Error(), "not_a_real_field") {
		t.Fatalf("unknown override_fields path error = %v, want a refusal naming it", err)
	}
	after, afterRevision := groupSettingsSnapshot(t, server, test.ID)
	if afterRevision != revision || after.RuntimeSettings.Pacing.DelayMs != before.RuntimeSettings.Pacing.DelayMs {
		t.Fatalf("refused edit changed the row: before=%#v after=%#v", before.RuntimeSettings, after.RuntimeSettings)
	}
}

func TestUpdateTestGroupRuntimeSettingsPartialRequestWithoutSectionPathsClearsSection(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	test := createQueuedPartialPacingTest(t, server, "residual")
	_, revision := groupSettingsSnapshot(t, server, test.ID)

	// The request carries a pacing value but lists no pacing path: under
	// partial semantics pacing is reset to inherited, never applied whole.
	result, err := server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers", revision, &RuntimeSettingsOverride{
		Pacing:         &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 900},
		ThinkTime:      &dsl.ThinkTimeConfig{Type: "fixed", MeanMs: 100},
		OverrideFields: []string{"think_time.type"},
	}, []string{"pacing"})
	if err != nil {
		t.Fatalf("UpdateTestGroupRuntimeSettings: %v", err)
	}
	if result.NoChanges {
		t.Fatal("clearing the pacing override reported no changes")
	}
	group, _ := groupSettingsSnapshot(t, server, test.ID)
	if group.RuntimeSettings != nil && group.RuntimeSettings.Pacing != nil {
		t.Fatalf("stored row still holds pacing: %#v", group.RuntimeSettings)
	}
	script := httpScript("residual", "Checkout residual")
	if group.script.Config.Pacing.DelayMs != script.Config.Pacing.DelayMs || group.script.Config.Pacing.Type != script.Config.Pacing.Type {
		t.Fatalf("compiled pacing = %#v, want the script's %#v", group.script.Config.Pacing, script.Config.Pacing)
	}
}

func TestUpdateTestGroupRuntimeSettingsUnlistedLeafIsNotAChange(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	test := createQueuedPartialPacingTest(t, server, "unlisted")
	view, err := server.runner.GetTestGroupRuntimeSettingsView(test.ID, "Buyers")
	if err != nil {
		t.Fatal(err)
	}
	server.runner.mu.Lock()
	server.runner.tests[test.ID].validatedScriptShakeoutPass = "prior-pass"
	server.runner.mu.Unlock()

	incoming := cloneRuntimeSettings(view.RuntimeSettings)
	incoming.Pacing.MinDelayMs = 77 // not listed in override_fields
	result, err := server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers", view.Revision, incoming, []string{"pacing"})
	if err != nil {
		t.Fatalf("UpdateTestGroupRuntimeSettings: %v", err)
	}
	if !result.NoChanges || len(result.Fields) != 0 || result.Revision != view.Revision {
		t.Fatalf("unlisted leaf reported as a change: %#v", result)
	}
	server.runner.mu.RLock()
	pass := server.runner.tests[test.ID].validatedScriptShakeoutPass
	server.runner.mu.RUnlock()
	if pass != "prior-pass" {
		t.Fatalf("shakeout authorization = %q, want it kept", pass)
	}
}

func TestUpdateTestGroupRuntimeSettingsV1RowReportsAnyLeafChange(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	test := createQueuedGroupSettingsTest(t, server)
	result, err := server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers", mustGroupSettingsRevision(t, server.runner, test.ID, "Buyers"), &RuntimeSettingsOverride{
		Pacing: &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 500, MinDelayMs: 77},
	}, []string{"pacing"})
	if err != nil {
		t.Fatalf("UpdateTestGroupRuntimeSettings: %v", err)
	}
	if result.NoChanges || len(result.Fields) != 1 || result.Fields[0] != "pacing" {
		t.Fatalf("v1 whole-section leaf edit = %#v, want a pacing change", result)
	}
}

func TestUpdateTestGroupRuntimeSettingsRejectsSectionForAnotherProtocol(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	test := createQueuedPartialPacingTest(t, server, "wrong-protocol")
	for _, tc := range []struct {
		field    string
		settings *RuntimeSettingsOverride
	}{
		{"kafka", &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{Topic: "orders", ClientID: "c1"}}},
		{"soap", &RuntimeSettingsOverride{SOAP: &dsl.SOAPConfig{Version: "1.2"}}},
		{"java_vuser", &RuntimeSettingsOverride{JavaVuser: &RuntimeJavaVuserOverride{ActionTimeoutMs: 5000}}},
	} {
		before, revision := groupSettingsSnapshot(t, server, test.ID)
		_, err := server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers", revision, tc.settings, []string{tc.field})
		if err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Fatalf("%s on an http group: err = %v, want a refusal naming it", tc.field, err)
		}
		after, afterRevision := groupSettingsSnapshot(t, server, test.ID)
		if afterRevision != revision || runtimeSettingsFieldValue(after.RuntimeSettings, tc.field) != nil || after.RuntimeSettings.Pacing.DelayMs != before.RuntimeSettings.Pacing.DelayMs {
			t.Fatalf("%s refusal changed the row: %#v", tc.field, after.RuntimeSettings)
		}
	}
}

func TestUpdateTestGroupRuntimeSettingsClearsStaleSectionForAnotherProtocol(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	test := createQueuedPartialPacingTest(t, server, "stale-protocol")
	// A run created before the protocol check, or from a scenario whose
	// group script changed protocol, may already hold the section.
	server.runner.mu.Lock()
	stored := server.runner.tests[test.ID].Groups[0].RuntimeSettings
	stored.Kafka = &dsl.KafkaConfig{Topic: "orders"}
	stored.OverrideFields = append(stored.OverrideFields, "kafka")
	server.runner.mu.Unlock()
	revision := mustGroupSettingsRevision(t, server.runner, test.ID, "Buyers")

	result, err := server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers", revision, &RuntimeSettingsOverride{
		Pacing:         &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 500},
		OverrideFields: []string{"pacing.type", "pacing.delay_ms"},
	}, []string{"kafka"})
	if err != nil {
		t.Fatalf("clearing a stale kafka section: %v", err)
	}
	if result.NoChanges {
		t.Fatal("clearing the stale kafka section reported no changes")
	}
	group, _ := groupSettingsSnapshot(t, server, test.ID)
	if group.RuntimeSettings.Kafka != nil || group.RuntimeSettings.Pacing == nil || group.RuntimeSettings.Pacing.DelayMs != 500 {
		t.Fatalf("row after clear = %#v, want kafka gone and pacing kept", group.RuntimeSettings)
	}
}

// A browser group reads only HTTP errors as warnings from the HTTP section:
// a new HTTP proxy or timeout is refused there, a stored one still loads and
// can be cleared, and HTTP errors as warnings is accepted.
func TestUpdateTestGroupRuntimeSettingsRefusesHTTPRowsABrowserGroupIgnores(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(&dsl.Script{
		ID: "browser-http-rows", Name: "Storefront", Protocol: "browser", Version: "1.0",
		Config:  dsl.ScriptConfig{BaseURL: "https://shop.example.test"},
		Actions: []dsl.Action{{Name: "home", Type: "browser_navigate", Target: "/"}},
	})
	test, err := server.runner.CreateTest(CreateTestRequest{
		Name:     "Browser HTTP rows",
		Duration: "5m",
		Groups:   []CreateGroupEntry{{Name: "Buyers", ScriptID: "browser-http-rows", VUsers: 1}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	revision := mustGroupSettingsRevision(t, server.runner, test.ID, "Buyers")
	for _, settings := range []*RuntimeSettingsOverride{
		{HTTP: &dsl.HTTPConfig{ProxyMode: "custom", Proxy: dsl.ProxyConfig{URL: "http://proxy.example.test:8080"}}, OverrideFields: []string{"http.proxy_mode", "http.proxy.url"}},
		{HTTP: &dsl.HTTPConfig{RequestTimeoutMs: 45000}, OverrideFields: []string{"http.request_timeout_ms"}},
		{HTTP: &dsl.HTTPConfig{RequestTimeoutMs: 45000}},
	} {
		_, err := server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers", revision, settings, []string{"http"})
		if err == nil || !strings.Contains(err.Error(), "browser") {
			t.Fatalf("http write %#v on a browser group: err = %v, want a refusal", settings.HTTP, err)
		}
	}
	yes := true
	result, err := server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers", revision, &RuntimeSettingsOverride{
		HTTP: &dsl.HTTPConfig{HTTPErrorsAsWarnings: &yes}, OverrideFields: []string{"http.http_errors_as_warnings"},
	}, []string{"http"})
	if err != nil || result.NoChanges {
		t.Fatalf("HTTP errors as warnings on a browser group: result=%#v err=%v, want it saved", result, err)
	}

	// A row stored before the check (or carried from an HTTP group) keeps
	// loading and can be cleared.
	server.runner.mu.Lock()
	stored := server.runner.tests[test.ID].Groups[0].RuntimeSettings
	stored.HTTP.RequestTimeoutMs = 45000
	stored.OverrideFields = append(stored.OverrideFields, "http.request_timeout_ms")
	server.runner.mu.Unlock()
	if _, err := server.runner.GetTestGroupRuntimeSettingsView(test.ID, "Buyers"); err != nil {
		t.Fatalf("view of a browser group with a stored HTTP timeout: %v", err)
	}
	revision = mustGroupSettingsRevision(t, server.runner, test.ID, "Buyers")
	if _, err := server.runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers", revision, &RuntimeSettingsOverride{
		HTTP: &dsl.HTTPConfig{HTTPErrorsAsWarnings: &yes}, OverrideFields: []string{"http.http_errors_as_warnings"},
	}, []string{"http"}); err != nil {
		t.Fatalf("clearing the stored HTTP timeout: %v", err)
	}
	group, _ := groupSettingsSnapshot(t, server, test.ID)
	if group.RuntimeSettings == nil || group.RuntimeSettings.HTTP == nil || group.RuntimeSettings.HTTP.RequestTimeoutMs != 0 || group.RuntimeSettings.HTTP.HTTPErrorsAsWarnings == nil {
		t.Fatalf("row after clear = %#v, want the timeout gone and HTTP errors as warnings kept", group.RuntimeSettings)
	}
}
