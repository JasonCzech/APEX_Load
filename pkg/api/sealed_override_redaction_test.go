package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// A sealed override credential of any size or shape runs, and it reaches no
// surface: not the classic replay response, the stored debug session report or
// the debug HAR, although the target echoes the Authorization header it got
// into a response body the HAR keeps.
func TestReplayAndDebugRunWithSealedOverrideOfAnySizeOrShape(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		raw, _ := json.Marshal(map[string]string{"echo": r.Header.Get("Authorization")})
		_, _ = w.Write(raw)
	}))
	defer target.Close()
	server := NewServer(ServerConfig{})
	stored := server.runner.StoreScript(&dsl.Script{
		Name:     "sealed override " + t.Name(),
		Version:  "1.0.0",
		Protocol: "http",
		Config:   dsl.ScriptConfig{BaseURL: target.URL},
		Actions:  []dsl.Action{{Name: "fetch", Type: "request", Method: "GET", Target: "/v1/items"}},
	})
	if stored == nil {
		t.Fatal("StoreScript returned nil")
	}
	replayPath := "/api/v1/scripts/" + stored.ID + "/replay"
	debugPath := "/api/v1/scripts/" + stored.ID + "/debug/sessions"
	for _, tc := range []struct {
		name, token, session string
	}{
		{"8 KiB token", strings.Repeat("t0k", 2731), "b2200000-0000-4000-8000-000000000011"},
		{"token that quotes past the rule limit", strings.Repeat("ab.", 1400), "b2200000-0000-4000-8000-000000000012"},
		{"whitespace-only token", "   ", "b2200000-0000-4000-8000-000000000013"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hidden := func(label, surface string) {
				t.Helper()
				if strings.TrimSpace(tc.token) != "" && strings.Contains(surface, tc.token) {
					t.Fatalf("%s carries the sealed token", label)
				}
			}
			override := &RuntimeSettingsOverride{
				HTTP:           &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "bearer", Token: tc.token}},
				OverrideFields: []string{"http.auth.type", "http.auth.token"},
			}
			resp := postReplayAPIJSON(t, server, replayPath, ReplayScriptRequest{RuntimeOverrides: override})
			if resp.Code != http.StatusOK {
				t.Fatalf("classic replay status = %d, body = %.400s", resp.Code, resp.Body.String())
			}
			hidden("classic replay response", resp.Body.String())
			resp = postReplayAPIJSON(t, server, debugPath, ScriptDebugStartRequest{
				ReplaySessionID:  tc.session,
				RuntimeOverrides: override,
				RuntimeProfile:   &engine.ReplayRuntimeProfile{HAROptions: &protocol.ReplayHAROptions{Bodies: "both"}},
			})
			if resp.Code != http.StatusOK {
				t.Fatalf("debug start status = %d, body = %.400s", resp.Code, resp.Body.String())
			}
			waitForScriptDebugStatus(t, server.scriptDebug, tc.session, ScriptDebugCompleted)
			report := httptest.NewRecorder()
			server.mux.ServeHTTP(report, httptest.NewRequest(http.MethodGet, "/api/v1/replay/sessions/"+tc.session, nil))
			if report.Code != http.StatusOK || !strings.Contains(report.Body.String(), "/v1/items") {
				t.Fatalf("stored debug report status = %d, body = %.400s", report.Code, report.Body.String())
			}
			hidden("stored debug report", report.Body.String())
			har := httptest.NewRecorder()
			server.mux.ServeHTTP(har, httptest.NewRequest(http.MethodGet, "/api/v1/replay/sessions/"+tc.session+"/export?format=har", nil))
			if har.Code != http.StatusOK || !strings.Contains(har.Body.String(), `\"echo\"`) {
				t.Fatalf("debug HAR status = %d, want the echoed response body; body = %.400s", har.Code, har.Body.String())
			}
			hidden("debug HAR", har.Body.String())
		})
	}
}

func TestDebugStartRejectsInvalidRedactionRuleBeforeStarting(t *testing.T) {
	protocolName := registerReplayAPIProtocol(t, func(action *protocol.Action) (*protocol.Result, error) {
		return &protocol.Result{StatusCode: 200, Success: true}, nil
	})
	server := NewServer(ServerConfig{})
	stored := server.runner.StoreScript(&dsl.Script{
		Name:     "invalid rule " + t.Name(),
		Version:  "1.0.0",
		Protocol: protocolName,
		Config:   dsl.ScriptConfig{BaseURL: "https://stored.example.test"},
		Actions:  []dsl.Action{{Name: "fetch", Type: "GET", Method: "GET", Target: "/v1/items"}},
	})
	resp := postReplayAPIJSON(t, server, "/api/v1/scripts/"+stored.ID+"/debug/sessions", ScriptDebugStartRequest{
		ReplaySessionID: "b2200000-0000-4000-8000-000000000021",
		RedactionRules:  []engine.RedactionRule{{Pattern: "   "}},
	})
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("debug start status = %d, want 400; body = %.400s", resp.Code, resp.Body.String())
	}
	if _, ok := server.scriptDebug.Get("b2200000-0000-4000-8000-000000000021"); ok {
		t.Fatal("a session was started for an invalid redaction rule")
	}
}

func TestShortSealedOverrideUserNameIsNotMatchedAsBareSubstring(t *testing.T) {
	script := &dsl.Script{Name: "kafka", Protocol: "kafka", Actions: []dsl.Action{{Name: "send", Type: "produce", Target: "app-orders"}}}
	const password = "Kafka-pw-7731"
	override := &RuntimeSettingsOverride{
		Kafka:          &dsl.KafkaConfig{SASLMechanism: "PLAIN", SASLUsername: "app", SASLPassword: password},
		OverrideFields: []string{"kafka.sasl_mechanism", "kafka.sasl_username", "kafka.sasl_password"},
	}
	protected, values, _, err := protectRuntimeOverrideSecretsWithOptions("test:t1", 0, script, override, true, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if protected.Kafka.SASLUsername == "app" {
		t.Fatal("the active SASL user name is no longer sealed for storage")
	}
	applied := cloneScriptDefinition(script)
	if err := applyRuntimeOverrides(applied, protected); err != nil {
		t.Fatal(err)
	}
	referenced, err := filterReferencedRuntimeSecretValues(applied, values)
	if err != nil {
		t.Fatal(err)
	}
	matcher, err := engine.WithSecretValueRedactionChecked(nil, runtimeSecretValueList(engine.WithoutShortIdentityOverrideSecrets(applied, referenced)))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Content-Type: application/json", "topic app-orders"} {
		if got := matcher.ScrubText(text); got != text {
			t.Errorf("ScrubText(%q) = %q, want unchanged", text, got)
		}
	}
	if got := matcher.ScrubText("pw " + password); strings.Contains(got, password) {
		t.Errorf("sealed password survived: %q", got)
	}

}

func TestShortSealedHTTPUserNameKeepsItsBasicCompositeRegistered(t *testing.T) {
	script := &dsl.Script{Name: "http", Protocol: "http", Actions: []dsl.Action{{Name: "get", Type: "GET", Target: "https://api.example.test/admin/items"}}}
	const password = "Http-pw-7731"
	override := &RuntimeSettingsOverride{
		HTTP:           &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: "admin", Password: password}},
		OverrideFields: []string{"http.auth.type", "http.auth.username", "http.auth.password"},
	}
	protected, values, _, err := protectRuntimeOverrideSecretsWithOptions("test:t1", 0, script, override, true, false, false)
	if err != nil {
		t.Fatal(err)
	}
	applied := cloneScriptDefinition(script)
	if err := applyRuntimeOverrides(applied, protected); err != nil {
		t.Fatal(err)
	}
	referenced, err := filterReferencedRuntimeSecretValues(applied, values)
	if err != nil {
		t.Fatal(err)
	}
	matcher, err := engine.WithSecretValueRedactionChecked(nil, runtimeSecretValueList(engine.WithoutShortIdentityOverrideSecrets(applied, referenced)))
	if err != nil {
		t.Fatal(err)
	}
	if text := "GET https://api.example.test/admin/items"; matcher.ScrubText(text) != text {
		t.Errorf("the short user name rewrote %q to %q", text, matcher.ScrubText(text))
	}
	resolver := overlayRuntimeSecretResolver(referenced, nil)
	composites := engine.RuntimeProtocolAuthCompositeValues(applied, resolver)
	basic := base64.StdEncoding.EncodeToString([]byte("admin:" + password))
	if !strings.Contains(strings.Join(composites, "\n"), basic) {
		t.Errorf("Basic composite of the pair is not registered: %q", composites)
	}
}

func TestLongSealedOverrideUserNameIsStillMatched(t *testing.T) {
	script := &dsl.Script{Name: "kafka", Protocol: "kafka", Actions: []dsl.Action{{Name: "send", Type: "produce", Target: "orders"}}}
	override := &RuntimeSettingsOverride{
		Kafka:          &dsl.KafkaConfig{SASLMechanism: "PLAIN", SASLUsername: "svc-orders-writer", SASLPassword: "Kafka-pw-7731"},
		OverrideFields: []string{"kafka.sasl_mechanism", "kafka.sasl_username", "kafka.sasl_password"},
	}
	protected, values, _, err := protectRuntimeOverrideSecretsWithOptions("test:t1", 0, script, override, true, false, false)
	if err != nil {
		t.Fatal(err)
	}
	applied := cloneScriptDefinition(script)
	if err := applyRuntimeOverrides(applied, protected); err != nil {
		t.Fatal(err)
	}
	referenced, err := filterReferencedRuntimeSecretValues(applied, values)
	if err != nil {
		t.Fatal(err)
	}
	if got := engine.WithoutShortIdentityOverrideSecrets(applied, referenced); len(got) != len(referenced) {
		t.Fatalf("a user name at the length floor was exempted: %d of %d kept", len(got), len(referenced))
	}
}

func TestSessionAndAuthNamedSettingsAreNotSealedButCredentialsAre(t *testing.T) {
	override := &RuntimeSettingsOverride{
		JMS: &dsl.JMSConfig{Properties: map[string]string{
			"session_id":                       "orders-7",
			"Solace_JMS_Authentication_Scheme": "AUTHENTICATION_SCHEME_BASIC",
			"session_token":                    "jms-session-tok-1",
			"password":                         "jms-prop-pw-1",
		}},
		GRPC: &dsl.GRPCConfig{Metadata: map[string]string{
			"x-session-affinity":   "node-3",
			"x-auth-request-email": "true",
			"authorization":        "Bearer grpc-token-1",
			"x-session-id":         "grpc-session-1",
		}},
		OverrideFields: []string{"jms.properties", "grpc.metadata"},
	}
	protected, values, _, err := protectRuntimeOverrideSecretsWithOptions("test:t1", 0, &dsl.Script{Name: "s"}, override, true, false, false)
	if err != nil {
		t.Fatal(err)
	}
	sealed := map[string]bool{}
	for _, value := range values {
		sealed[value] = true
	}
	for key, value := range map[string]string{
		"session_id": "orders-7", "Solace_JMS_Authentication_Scheme": "AUTHENTICATION_SCHEME_BASIC",
	} {
		if sealed[value] || protected.JMS.Properties[key] != value {
			t.Errorf("jms property %s was sealed", key)
		}
	}
	for key, value := range map[string]string{"x-session-affinity": "node-3", "x-auth-request-email": "true"} {
		if sealed[value] || protected.GRPC.Metadata[key] != value {
			t.Errorf("grpc metadata %s was sealed", key)
		}
	}
	for _, value := range []string{"jms-session-tok-1", "jms-prop-pw-1", "Bearer grpc-token-1", "grpc-session-1"} {
		if !sealed[value] {
			t.Errorf("credential %q was not sealed", value)
		}
	}
}

func TestLiveGroupSettingsEditKeepsShortSealedUserNameOutOfTheMatcher(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(parameterizedHTTPScript("script-a", "Checkout"))
	const password = "Http-pw-7731"
	test, err := server.runner.CreateTest(CreateTestRequest{
		Name:     "Short sealed user name",
		Duration: "5m",
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: "script-a",
			VUsers:   5,
			RuntimeSettings: &RuntimeSettingsOverride{
				Pacing:         &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 500},
				HTTP:           &dsl.HTTPConfig{Auth: dsl.AuthConfig{Type: "basic", Username: "app", Password: password}},
				OverrideFields: []string{"pacing", "http.auth.type", "http.auth.username", "http.auth.password"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	runner := server.runner
	// A restored or pre-provisioning run holds the sealed values in the
	// group's in-memory overlay; a live edit carries that overlay forward.
	runner.mu.Lock()
	managed := runner.tests[test.ID]
	auth := managed.Groups[0].RuntimeSettings.HTTP.Auth
	secretName := func(ref string) string {
		return strings.TrimSuffix(strings.TrimPrefix(ref, "{{secret."), "}}")
	}
	managed.Groups[0].runtimeSecretValues = map[string]string{secretName(auth.Username): "app", secretName(auth.Password): password}
	runner.mu.Unlock()
	assertMatcher := func(stage string) {
		t.Helper()
		runner.mu.Lock()
		config := runner.tests[test.ID].groupSpecs[0].RedactionConfig
		carried := len(runner.tests[test.ID].Groups[0].runtimeSecretValues)
		runner.mu.Unlock()
		if carried == 0 {
			t.Fatalf("%s: no sealed override values carried; the test no longer exercises the matcher", stage)
		}
		if text := "Content-Type: application/json"; config.ScrubText(text) != text {
			t.Errorf("%s: short user name rewrote %q to %q", stage, text, config.ScrubText(text))
		}
		if got := config.ScrubText("pw " + password); strings.Contains(got, password) {
			t.Errorf("%s: sealed password survived: %q", stage, got)
		}
	}
	if _, err := runner.UpdateTestGroupRuntimeSettings(test.ID, "Buyers", mustGroupSettingsRevision(t, runner, test.ID, "Buyers"), &RuntimeSettingsOverride{Pacing: &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 1777}}, []string{"pacing"}); err != nil {
		t.Fatalf("group settings edit: %v", err)
	}
	assertMatcher("after live edit")
}
