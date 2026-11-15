package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/scrub"
)

// initRecordingProtocol records the resolved protocol config each VUser is
// initialized with, and fails every action with an error that quotes the
// resolved HTTP auth and proxy passwords, so a credential that escaped the
// redaction matcher would show up in the run evidence.
type initRecordingProtocol struct {
	record func(map[string]any)
	config map[string]any
}

func (p *initRecordingProtocol) Name() string { return "init-recording" }
func (p *initRecordingProtocol) Init(_ context.Context, config map[string]any) error {
	p.config = config
	p.record(config)
	return nil
}
func (p *initRecordingProtocol) Execute(_ context.Context, action *protocol.Action) (*protocol.Result, error) {
	password := protocol.ConfigString(p.config, "auth_password")
	proxyPassword := protocol.ConfigString(p.config, "proxy_password")
	return &protocol.Result{
		ActionName:   action.Name,
		Success:      false,
		StatusCode:   http.StatusUnauthorized,
		ErrorMessage: "auth rejected for " + password + " via proxy " + proxyPassword,
		Snapshot: &protocol.ErrorSnapshot{
			RequestURL:     action.Target,
			RequestHeaders: map[string]string{"Authorization": "Basic " + password, "Proxy-Authorization": "Basic " + proxyPassword},
			ResponseBody:   `{"error":"invalid password ` + password + `"}`,
		},
	}, nil
}
func (p *initRecordingProtocol) Teardown(_ context.Context) error    { return nil }
func (p *initRecordingProtocol) HealthCheck(_ context.Context) error { return nil }

var initRecordingProtocolCounter atomic.Uint64

type recordedProtocolInits struct {
	mu      sync.Mutex
	configs []map[string]any
}

func (r *recordedProtocolInits) last(t *testing.T) map[string]any {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.configs) == 0 {
		t.Fatal("the protocol was never initialized")
	}
	return r.configs[len(r.configs)-1]
}

func (r *recordedProtocolInits) reset() {
	r.mu.Lock()
	r.configs = nil
	r.mu.Unlock()
}

func registerInitRecordingProtocol(t *testing.T) (string, *recordedProtocolInits) {
	t.Helper()
	inits := &recordedProtocolInits{}
	name := "init-recording-" + strings.ReplaceAll(strings.ToLower(t.Name()), "/", "-") + "-" + strconv.FormatUint(initRecordingProtocolCounter.Add(1), 10)
	protocol.Register(name, func() protocol.Protocol {
		return &initRecordingProtocol{record: func(config map[string]any) {
			inits.mu.Lock()
			inits.configs = append(inits.configs, config)
			inits.mu.Unlock()
		}}
	})
	return name, inits
}

func credentialOverride(password, proxyPassword string) *RuntimeSettingsOverride {
	return &RuntimeSettingsOverride{
		HTTP: &dsl.HTTPConfig{
			Auth:      dsl.AuthConfig{Type: "basic", Username: "override-user", Password: password},
			ProxyMode: "custom",
			Proxy:     dsl.ProxyConfig{URL: "http://proxy.example.test:3128", Username: "override-proxy-user", Password: proxyPassword},
		},
		OverrideFields: []string{
			"http.auth.type", "http.auth.username", "http.auth.password",
			"http.proxy_mode", "http.proxy.url", "http.proxy.username", "http.proxy.password",
		},
	}
}

func getDebugSessionEvidence(t *testing.T, server *Server, sessionID string) []string {
	t.Helper()
	var evidence []string
	for _, path := range []string{
		"/api/v1/script-debug/sessions/" + sessionID,
		"/api/v1/script-debug/sessions/" + sessionID + "/export?format=json",
		"/api/v1/script-debug/sessions/" + sessionID + "/export?format=log",
	} {
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, path, nil))
		if resp.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, resp.Code, resp.Body.String())
		}
		evidence = append(evidence, resp.Body.String())
	}
	return evidence
}

// A credential typed into a replay or debug runtime override, or a project
// secret reference there, is resolved for the protocol on stored and draft
// routes alike, and neither the value nor its internal sealed reference name
// reaches the response, the debug session or its exports.
func TestReplayAndDebugRuntimeOverrideCredentialIsResolvedAndRedacted(t *testing.T) {
	server, _, managed, projectID := newProjectSecretAPIServer(t)
	const (
		storedPassword = "replay-store-auth-pw-7731"
		storedProxy    = "replay-store-proxy-pw-7731"
	)
	if _, err := managed.Create(context.Background(), projectID, "REPLAY_AUTH_PW", storedPassword, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := managed.Create(context.Background(), projectID, "REPLAY_PROXY_PW", storedProxy, "admin"); err != nil {
		t.Fatal(err)
	}
	protocolName, inits := registerInitRecordingProtocol(t)
	script := &dsl.Script{
		Name: "Override credential replay", Version: "1.0.0", Protocol: protocolName, ProjectID: projectID,
		Config:  dsl.ScriptConfig{BaseURL: "https://stored.example.test"},
		Actions: []dsl.Action{{Name: "fetch", Type: "GET", Method: "GET", Target: "/v1/items"}},
	}
	stored := server.runner.StoreScript(cloneScriptDefinition(script))
	if stored == nil {
		t.Fatal("StoreScript returned nil")
	}

	variants := []struct {
		name                  string
		override              *RuntimeSettingsOverride
		wantPassword, wantPxy string
	}{
		{"literal", credentialOverride("replay-typed-auth-pw-4412", "replay-typed-proxy-pw-4412"), "replay-typed-auth-pw-4412", "replay-typed-proxy-pw-4412"},
		{"secret reference", credentialOverride("{{secret.REPLAY_AUTH_PW}}", "{{secret.REPLAY_PROXY_PW}}"), storedPassword, storedProxy},
	}
	session := 0
	for _, variant := range variants {
		for _, route := range []struct {
			name, path string
			debug      bool
			draft      bool
		}{
			{"stored replay", "/api/v1/scripts/" + stored.ID + "/replay", false, false},
			{"draft replay", "/api/v1/scripts/replay", false, true},
			{"stored debug", "/api/v1/scripts/" + stored.ID + "/debug/sessions", true, false},
			{"draft debug", "/api/v1/scripts/debug/sessions", true, true},
		} {
			t.Run(variant.name+"/"+route.name, func(t *testing.T) {
				inits.reset()
				session++
				sessionID := "c3300000-0000-4000-8000-0000000000" + strconv.Itoa(10+session)
				var body any
				switch {
				case route.debug && route.draft:
					body = ScriptDebugStartRequest{ProjectID: projectID, ReplaySessionID: sessionID, Script: cloneScriptDefinition(script), RuntimeOverrides: cloneRuntimeSettings(variant.override)}
				case route.debug:
					body = ScriptDebugStartRequest{ReplaySessionID: sessionID, RuntimeOverrides: cloneRuntimeSettings(variant.override)}
				case route.draft:
					body = ReplayScriptRequest{ProjectID: projectID, Script: cloneScriptDefinition(script), RuntimeOverrides: cloneRuntimeSettings(variant.override)}
				default:
					body = ReplayScriptRequest{RuntimeOverrides: cloneRuntimeSettings(variant.override)}
				}
				resp := postReplayAPIJSON(t, server, route.path, body)
				if resp.Code != http.StatusOK {
					t.Fatalf("status = %d body=%s", resp.Code, resp.Body.String())
				}
				evidence := []string{resp.Body.String()}
				if route.debug {
					done := waitForScriptDebugStatus(t, server.scriptDebug, sessionID, ScriptDebugFailed)
					encoded, err := json.Marshal(done)
					if err != nil {
						t.Fatal(err)
					}
					evidence = append(evidence, string(encoded))
					evidence = append(evidence, getDebugSessionEvidence(t, server, sessionID)...)
				} else if !strings.Contains(resp.Body.String(), "auth rejected for") {
					t.Fatalf("replay report carries no action error, so the redaction check is vacuous: %s", resp.Body.String())
				}

				config := inits.last(t)
				if got := protocol.ConfigString(config, "auth_password"); got != variant.wantPassword {
					t.Fatalf("protocol auth_password = %q, want the resolved %q", got, variant.wantPassword)
				}
				if got := protocol.ConfigString(config, "proxy_password"); got != variant.wantPxy {
					t.Fatalf("protocol proxy_password = %q, want the resolved %q", got, variant.wantPxy)
				}
				for index, text := range evidence {
					for _, leaked := range []string{variant.wantPassword, variant.wantPxy, runtimeOverrideSecretPrefix} {
						if strings.Contains(text, leaked) {
							t.Fatalf("evidence[%d] carries %q: %.600s", index, leaked, text)
						}
					}
				}
			})
		}
	}
}

// The masked sentinel a read returns is never a credential: echoing it in an
// HTTP auth or proxy override on a replay or debug start is refused, on stored
// and draft routes.
func TestReplayAndDebugRuntimeOverrideRejectsSentinelOnHTTPAuthAndProxy(t *testing.T) {
	protocolName, inits := registerInitRecordingProtocol(t)
	server := NewServer(ServerConfig{})
	script := &dsl.Script{
		Name: "Override sentinel", Version: "1.0.0", Protocol: protocolName,
		Config:  dsl.ScriptConfig{BaseURL: "https://stored.example.test"},
		Actions: []dsl.Action{{Name: "fetch", Type: "GET", Method: "GET", Target: "/v1/items"}},
	}
	stored := server.runner.StoreScript(cloneScriptDefinition(script))
	if stored == nil {
		t.Fatal("StoreScript returned nil")
	}
	for _, override := range []struct {
		name     string
		override *RuntimeSettingsOverride
	}{
		{"http auth password", credentialOverride(scrub.Redacted, "proxy-pw-not-a-sentinel")},
		{"http proxy password", credentialOverride("auth-pw-not-a-sentinel", scrub.Redacted)},
	} {
		for _, route := range []struct {
			name, path string
			body       any
		}{
			{"stored replay", "/api/v1/scripts/" + stored.ID + "/replay", ReplayScriptRequest{RuntimeOverrides: override.override}},
			{"draft replay", "/api/v1/scripts/replay", ReplayScriptRequest{Script: cloneScriptDefinition(script), RuntimeOverrides: override.override}},
			{"stored debug", "/api/v1/scripts/" + stored.ID + "/debug/sessions", ScriptDebugStartRequest{ReplaySessionID: "c3300000-0000-4000-8000-000000000091", RuntimeOverrides: override.override}},
			{"draft debug", "/api/v1/scripts/debug/sessions", ScriptDebugStartRequest{ReplaySessionID: "c3300000-0000-4000-8000-000000000092", Script: cloneScriptDefinition(script), RuntimeOverrides: override.override}},
		} {
			t.Run(override.name+"/"+route.name, func(t *testing.T) {
				inits.reset()
				resp := postReplayAPIJSON(t, server, route.path, route.body)
				if resp.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400 for the masked sentinel; body=%s", resp.Code, resp.Body.String())
				}
				inits.mu.Lock()
				started := len(inits.configs)
				inits.mu.Unlock()
				if started != 0 {
					t.Fatalf("the protocol was initialized %d times for a refused start", started)
				}
			})
		}
	}
}

// An approved Java VUser started for debugging with a harmless override
// (log level, an env value) starts, and the overridden copy keeps a valid
// approval stamp, so the override does not send it back to review.
func TestDebugApprovedJavaVuserHarmlessOverrideKeepsApproval(t *testing.T) {
	const projectID = "project-java-debug-harmless"
	server := newJavaVuserGovernanceServer(t, projectID)
	approved := approveCombinedJavaVuserThroughAPI(t, server, projectID)
	harmless := &RuntimeSettingsOverride{
		Log:            &dsl.LogConfig{Level: "extended"},
		Env:            map[string]string{"DEBUG_TENANT": "east"},
		OverrideFields: []string{"log.level", "env.DEBUG_TENANT"},
	}
	resp := postReplayAPIJSON(t, server, "/api/v1/scripts/"+approved.Script.ID+"/debug/sessions", ScriptDebugStartRequest{
		ReplaySessionID:  "c3300000-0000-4000-8000-000000000093",
		RuntimeOverrides: cloneRuntimeSettings(harmless),
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("debug start status = %d body=%s", resp.Code, resp.Body.String())
	}
	rec := httptest.NewRecorder()
	overridden, _, _, ok := server.applyReplayOrDebugRuntimeOverrides(rec, approved.Script.ID, approved.Script.Script, approved.Script.Script, cloneRuntimeSettings(harmless), nil)
	if !ok {
		t.Fatalf("harmless override refused: %d %s", rec.Code, rec.Body.String())
	}
	if overridden.Config.Log.Level != "extended" {
		t.Fatalf("override not applied: log level = %q", overridden.Config.Log.Level)
	}
	if conflict := server.runner.javaVuserApprovalConflict(overridden); conflict != "" {
		t.Fatalf("overridden copy lost its approval: %s", conflict)
	}
}
