package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/internal/llmfixture"
	"github.com/jasonczech/apexload/pkg/storage"
)

func newAIAgentTestStore(t *testing.T) *storage.SQLiteStore {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() {
		_ = store.Close()
	})
	return store
}

func newAIAgentTestServer(t *testing.T, cfg ServerConfig) *Server {
	t.Helper()
	if cfg.Store == nil {
		cfg.Store = newAIAgentTestStore(t)
	}
	s := NewServer(cfg)
	t.Cleanup(func() {
		_ = s.Shutdown(context.Background())
	})
	return s
}

func seedTestProject(t *testing.T, server *Server, id string) {
	t.Helper()
	if err := server.store.SaveProject(&storage.Project{
		ID:   id,
		Name: id,
	}); err != nil {
		t.Fatalf("SaveProject(%s): %v", id, err)
	}
}

func updateTestAIAgentSystemSettings(t *testing.T, server *Server, cfg AIAgentSettings) SystemSettings {
	t.Helper()
	current := server.systemSettingsDomainService().Get()
	current.AIAgent = cfg
	updated, err := server.runner.UpdateSystemSettings(current)
	if err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	return updated
}

func TestAIAgentSettingsNormalizationValidationAndDeepClone(t *testing.T) {
	temp := 0.5
	in := SystemSettings{
		General: defaultSystemSettings(4).General,
		AIAgent: AIAgentSettings{
			Enabled:     true,
			Provider:    " openai-compatible ",
			BaseURL:     " https://llm.example.test/v1/// ",
			Model:       " gpt-4o-mini ",
			APIKeyEnvVar: "APEXLOAD_AI_KEY",
			Temperature: &temp,
		},
	}
	cloned := cloneSystemSettings(in)
	*cloned.AIAgent.Temperature = 1.9
	if *in.AIAgent.Temperature != 0.5 {
		t.Fatalf("cloneSystemSettings shared Temperature pointer: got %v, want 0.5", *in.AIAgent.Temperature)
	}

	norm := normalizeAIAgentSettings(in.AIAgent)
	if norm.Provider != aiAgentProviderOpenAICompatible || norm.BaseURL != "https://llm.example.test/v1" || norm.Model != "gpt-4o-mini" {
		t.Fatalf("normalized = %+v", norm)
	}
	if norm.TimeoutSeconds != aiAgentDefaultTimeoutSeconds || norm.MaxTokens != aiAgentDefaultMaxTokens {
		t.Fatalf("defaults = (%d, %d)", norm.TimeoutSeconds, norm.MaxTokens)
	}

	if err := validateAIAgentSettings(AIAgentSettings{}); err != nil {
		t.Fatalf("zero AIAgentSettings should normalize cleanly: %v", err)
	}
	if err := validateAIAgentSettings(AIAgentSettings{Enabled: true}); err == nil {
		t.Fatal("expected enabled settings without model to fail")
	}
	if err := validateAIAgentSettings(AIAgentSettings{Enabled: true, Model: "m", Provider: "bedrock"}); err == nil {
		t.Fatal("expected unsupported provider to fail")
	}
	anthropicTempHigh := 1.5
	if err := validateAIAgentSettings(AIAgentSettings{Enabled: true, Model: "claude-sonnet-4-5", Provider: "anthropic", Temperature: &anthropicTempHigh}); err == nil {
		t.Fatal("expected temperature > 1 to fail for anthropic provider")
	}
	anthropicTempOK := 1.0
	if err := validateAIAgentSettings(AIAgentSettings{Enabled: true, Model: "claude-sonnet-4-5", Provider: "anthropic", Temperature: &anthropicTempOK}); err != nil {
		t.Fatalf("anthropic valid settings failed: %v", err)
	}
	if got := normalizeAIAgentSettings(AIAgentSettings{Provider: "anthropic"}).BaseURL; got != defaultAnthropicBaseURL {
		t.Fatalf("anthropic default BaseURL = %q, want %q", got, defaultAnthropicBaseURL)
	}
	geminiTempHigh := 1.5
	if err := validateAIAgentSettings(AIAgentSettings{Enabled: true, Model: "gemini-2.5-flash", Provider: "gemini", Temperature: &geminiTempHigh}); err != nil {
		t.Fatalf("gemini valid settings with temperature 1.5 failed: %v", err)
	}
	if got := normalizeAIAgentSettings(AIAgentSettings{Provider: "gemini"}).BaseURL; got != defaultGeminiBaseURL {
		t.Fatalf("gemini default BaseURL = %q, want %q", got, defaultGeminiBaseURL)
	}
	if err := validateAIAgentSettings(AIAgentSettings{APIKeyEnvVar: "OPENAI_API_KEY"}); err == nil {
		t.Fatal("expected non-APEXLOAD_ env var to fail D3 validation")
	}
	for _, badURL := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"https://metadata.google.internal/v1",
		"https://user:pass@llm.example.test/v1",
		"https://llm.example.test/v1?foo=bar",
		"https://llm.example.test/v1#frag",
	} {
		if err := validateAIAgentSettings(AIAgentSettings{BaseURL: badURL}); err == nil {
			t.Fatalf("expected invalid/metadata base URL %q to be rejected", badURL)
		}
	}
}

func TestSystemSettingsEchoRoundTripAndETagIsolation(t *testing.T) {
	server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
	server.clusterSecretWrapper = testKeyWrapper(t)

	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/settings", nil)
	getResp := httptest.NewRecorder()
	server.mux.ServeHTTP(getResp, getReq)
	if getResp.Code != http.StatusOK {
		t.Fatalf("GET status = %d body=%s", getResp.Code, getResp.Body.String())
	}
	etagBefore := getResp.Header().Get("ETag")

	var bodyMap map[string]any
	if err := json.Unmarshal(getResp.Body.Bytes(), &bodyMap); err != nil {
		t.Fatalf("unmarshal GET: %v", err)
	}
	agentMap, ok := bodyMap["ai_agent"].(map[string]any)
	if !ok {
		t.Fatalf("expected ai_agent object in GET response, got %#v", bodyMap["ai_agent"])
	}
	if agentMap["has_stored_api_key"] != false || agentMap["key_storage_available"] != true {
		t.Fatalf("unexpected ai_agent projections: %#v", agentMap)
	}

	// Saving a stored credential must not alter SystemSettings ETag/CAS revision.
	putCredReq := httptest.NewRequest(http.MethodPut, "/api/v1/integrations/ai-agent/credentials", strings.NewReader(`{"api_key":"secret-k1"}`))
	putCredReq.Header.Set("Content-Type", "application/json")
	putCredResp := httptest.NewRecorder()
	server.mux.ServeHTTP(putCredResp, putCredReq)
	if putCredResp.Code != http.StatusOK {
		t.Fatalf("PUT credentials status = %d body=%s", putCredResp.Code, putCredResp.Body.String())
	}

	getAfterCred := httptest.NewRecorder()
	server.mux.ServeHTTP(getAfterCred, httptest.NewRequest(http.MethodGet, "/api/v1/system/settings", nil))
	if gotETag := getAfterCred.Header().Get("ETag"); gotETag != etagBefore {
		t.Fatalf("ETag changed across credential save: got %q, want %q", gotETag, etagBefore)
	}

	// Echoing the full GET representation (including projection booleans) into strict PUT must succeed.
	echoBytes := getAfterCred.Body.Bytes()
	var echoPayload map[string]any
	_ = json.Unmarshal(echoBytes, &echoPayload)
	agentEcho := echoPayload["ai_agent"].(map[string]any)
	agentEcho["enabled"] = true
	agentEcho["model"] = "gpt-4o-mini"
	agentEcho["api_key_env_var"] = "APEXLOAD_TEST_AGENT_KEY"
	rawPut, _ := json.Marshal(echoPayload)

	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/system/settings", bytes.NewReader(rawPut))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.Header.Set("If-Match", etagBefore)
	putResp := httptest.NewRecorder()
	server.mux.ServeHTTP(putResp, putReq)
	if putResp.Code != http.StatusOK {
		t.Fatalf("echo PUT status = %d body=%s", putResp.Code, putResp.Body.String())
	}
	if strings.Contains(putResp.Body.String(), "secret-k1") {
		t.Fatal("raw API key leaked in PUT response")
	}

	// Unknown nested field still fails strict decoding.
	agentEcho["unknown_extra_field"] = true
	badPutBytes, _ := json.Marshal(echoPayload)
	badPutReq := httptest.NewRequest(http.MethodPut, "/api/v1/system/settings", bytes.NewReader(badPutBytes))
	badPutReq.Header.Set("Content-Type", "application/json")
	badPutReq.Header.Set("If-Match", putResp.Header().Get("ETag"))
	badPutResp := httptest.NewRecorder()
	server.mux.ServeHTTP(badPutResp, badPutReq)
	if badPutResp.Code != http.StatusBadRequest {
		t.Fatalf("expected unknown field in ai_agent to return 400, got %d body=%s", badPutResp.Code, badPutResp.Body.String())
	}
}

func TestAIAgentCredentialsSealedLifecycleAndAADInvalidation(t *testing.T) {
	store := newAIAgentTestStore(t)
	server := newAIAgentTestServer(t, ServerConfig{Store: store})

	// Without key wrapping configured, stored key entry returns 503.
	noKeyResp := httptest.NewRecorder()
	noKeyReq := httptest.NewRequest(http.MethodPut, "/api/v1/integrations/ai-agent/credentials", strings.NewReader(`{"api_key":"secret-1"}`))
	noKeyReq.Header.Set("Content-Type", "application/json")
	server.mux.ServeHTTP(noKeyResp, noKeyReq)
	if noKeyResp.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 without keywrap, got %d", noKeyResp.Code)
	}

	wrapper := testKeyWrapper(t)
	server.clusterSecretWrapper = wrapper
	t.Setenv("APEXLOAD_AGENT_KEY_TEST", "env-key-fallback")
	updateTestAIAgentSystemSettings(t, server, AIAgentSettings{
		Enabled:      true,
		Provider:     aiAgentProviderOpenAICompatible,
		BaseURL:      "https://api-a.example.test/v1",
		Model:        "gpt-4o-mini",
		APIKeyEnvVar: "APEXLOAD_AGENT_KEY_TEST",
	})

	// Save stored key -> precedence over env var.
	putResp := httptest.NewRecorder()
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/integrations/ai-agent/credentials", strings.NewReader(`{"api_key":"stored-key-primary"}`))
	putReq.Header.Set("Content-Type", "application/json")
	server.mux.ServeHTTP(putResp, putReq)
	if putResp.Code != http.StatusOK {
		t.Fatalf("PUT credentials status = %d body=%s", putResp.Code, putResp.Body.String())
	}
	rawSetting, err := store.GetSetting(aiAgentCredentialsSettingKey)
	if err != nil || rawSetting == "" {
		t.Fatalf("stored credential record missing: err=%v raw=%q", err, rawSetting)
	}
	if strings.Contains(rawSetting, "stored-key-primary") {
		t.Fatal("stored API key persisted in plaintext!")
	}

	key, src, err := server.resolveAIAgentAPIKey(context.Background(), server.systemSettingsDomainService().Get().AIAgent)
	if err != nil || src != "stored" || key != "stored-key-primary" {
		t.Fatalf("resolveAIAgentAPIKey = (%q, %q, %v), want stored primary key", key, src, err)
	}

	// Verify AAD rejects unsealing with a different BaseURL even if record bytes were copied.
	var record storedAIAgentCredentialRecord
	_ = json.Unmarshal([]byte(rawSetting), &record)
	if _, err := openCredentialEnvelope(context.Background(), wrapper, aiAgentCredentialAAD(aiAgentProviderOpenAICompatible, "https://api-b.example.test/v1"), "ai agent api key", record.Ciphertext, record.WrappedKey); err == nil {
		t.Fatal("expected AAD mismatch to fail decryption")
	}

	// Changing BaseURL in SystemSettings invalidates stored key projection & falls back only to env (if configured).
	updateTestAIAgentSystemSettings(t, server, AIAgentSettings{
		Enabled:      true,
		Provider:     aiAgentProviderOpenAICompatible,
		BaseURL:      "https://api-b.example.test/v1",
		Model:        "gpt-4o-mini",
		APIKeyEnvVar: "APEXLOAD_AGENT_KEY_TEST",
	})
	if server.hasActiveAIAgentStoredKey(context.Background(), server.systemSettingsDomainService().Get().AIAgent) {
		t.Fatal("hasActiveAIAgentStoredKey should be false after BaseURL changed")
	}
	keyAfterMove, srcAfterMove, err := server.resolveAIAgentAPIKey(context.Background(), server.systemSettingsDomainService().Get().AIAgent)
	if err != nil || srcAfterMove != "env" || keyAfterMove != "env-key-fallback" {
		t.Fatalf("expected fallback to env after BaseURL move, got (%q, %q, %v)", keyAfterMove, srcAfterMove, err)
	}

	// DELETE clears stored record cleanly.
	delResp := httptest.NewRecorder()
	server.mux.ServeHTTP(delResp, httptest.NewRequest(http.MethodDelete, "/api/v1/integrations/ai-agent/credentials", nil))
	if delResp.Code != http.StatusOK {
		t.Fatalf("DELETE credentials status = %d body=%s", delResp.Code, delResp.Body.String())
	}
	if server.hasActiveAIAgentStoredKey(context.Background(), server.systemSettingsDomainService().Get().AIAgent) {
		t.Fatal("stored key still reported active after delete")
	}
}

func TestAIAgentStatusAndPolicyEvaluation(t *testing.T) {
	server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
	fetchStatus := func(query string) AIAgentStatusResponse {
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/api/v1/ai/agent/status"+query, nil))
		if resp.Code != http.StatusOK {
			t.Fatalf("status HTTP %d: %s", resp.Code, resp.Body.String())
		}
		if strings.Contains(resp.Body.String(), "base_url") || strings.Contains(resp.Body.String(), "system_prompt") || strings.Contains(resp.Body.String(), "api_key_env_var") {
			t.Fatalf("status leaked admin fields: %s", resp.Body.String())
		}
		var out AIAgentStatusResponse
		if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode status: %v", err)
		}
		return out
	}

	if got := fetchStatus(""); got.Enabled || got.Configured || got.StatusReason != aiAgentStatusNotConfigured {
		t.Fatalf("default status = %+v", got)
	}

	updateTestAIAgentSystemSettings(t, server, AIAgentSettings{
		Enabled:      true,
		Provider:     aiAgentProviderOpenAICompatible,
		BaseURL:      "https://api.openai.com/v1",
		Model:        "gpt-4o-mini",
		APIKeyEnvVar: "APEXLOAD_MISSING_AGENT_ENV",
		SystemPrompt: "Secret admin system prompt",
	})
	if got := fetchStatus(""); got.Enabled || !got.Configured || got.StatusReason != aiAgentStatusMissingCredential {
		t.Fatalf("missing credential status = %+v", got)
	}

	t.Setenv("APEXLOAD_MISSING_AGENT_ENV", "sk-test-ready")
	// D1: When APEXLOAD_AI_ALLOWED_PROVIDERS is unset, system-admin-configured provider is allowed.
	if got := fetchStatus(""); !got.Enabled || !got.Configured || got.StatusReason != aiAgentStatusReady {
		t.Fatalf("ready status = %+v", got)
	}

	// D1: When explicitly set without openai_compatible, blocked.
	t.Setenv("APEXLOAD_AI_ALLOWED_PROVIDERS", "deterministic-local")
	if got := fetchStatus(""); got.Enabled || got.StatusReason != aiAgentStatusProviderNotAllowed {
		t.Fatalf("provider_not_allowed status = %+v", got)
	}

	t.Setenv("APEXLOAD_AI_ALLOWED_PROVIDERS", "deterministic-local,openai_compatible")
	if got := fetchStatus(""); !got.Enabled || got.StatusReason != aiAgentStatusReady {
		t.Fatalf("explicitly allowed status = %+v", got)
	}

	t.Setenv("APEXLOAD_AI_DISABLED_PROJECTS", "proj-blocked")
	seedTestProject(t, server, "proj-blocked")
	if got := fetchStatus("?project_id=proj-blocked"); got.Enabled || got.StatusReason != aiAgentStatusDisabledForProject {
		t.Fatalf("project-disabled status = %+v", got)
	}

	t.Setenv("APEXLOAD_AI_ENABLED", "false")
	if got := fetchStatus(""); got.Enabled || got.StatusReason != aiAgentStatusDisabledByPolicy {
		t.Fatalf("policy-disabled status = %+v", got)
	}
}

func TestAIAgentRoutesRBACAndHAFollowerReplica(t *testing.T) {
	store := newAIAgentTestStore(t)
	server := newAIAgentTestServer(t, ServerConfig{Store: store})
	// Simulate an HA follower replica (non-leader lease) — these routes must never 503.
	server.runner.leadership = &executionLeadership{now: time.Now}
	enableTrustedHeaderAuth(t, server)
	seedTestProject(t, server, "proj-a")
	seedTestProject(t, server, "proj-b")

	mockLLM := llmfixture.NewServer(llmfixture.Config{
		Dialect:    llmfixture.DialectOpenAIChat,
		Model:      "gpt-4o-mini-mock",
		OutputText: "Follower reply OK.",
	})
	defer mockLLM.Close()

	t.Setenv("APEXLOAD_AGENT_KEY_RBAC", "rbac-secret-key")
	updateTestAIAgentSystemSettings(t, server, AIAgentSettings{
		Enabled:      true,
		Provider:     aiAgentProviderOpenAICompatible,
		BaseURL:      mockLLM.URL + "/v1",
		Model:        "gpt-4o-mini-mock",
		APIKeyEnvVar: "APEXLOAD_AGENT_KEY_RBAC",
	})

	doReq := func(method, path, body, roles, projectRoles string) *httptest.ResponseRecorder {
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("X-Auth-Request-User", "u1")
		if roles != "" {
			req.Header.Set("X-APEXLoad-Roles", roles)
		}
		if projectRoles != "" {
			req.Header.Set("X-APEXLoad-Project-Roles", projectRoles)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, req)
		return rec
	}

	// Admin endpoints reject editor.
	if rec := doReq(http.MethodPut, "/api/v1/integrations/ai-agent/credentials", `{"api_key":"k"}`, RoleEditor, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("editor PUT credentials = %d, want 403", rec.Code)
	}
	if rec := doReq(http.MethodPost, "/api/v1/integrations/ai-agent/test-connection", "", RoleEditor, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("editor test-connection = %d, want 403", rec.Code)
	}

	// System admin succeeds even on HA follower.
	if rec := doReq(http.MethodPost, "/api/v1/integrations/ai-agent/test-connection", "", RoleSystemAdmin, ""); rec.Code != http.StatusOK {
		t.Fatalf("sysadmin test-connection on follower = %d body=%s", rec.Code, rec.Body.String())
	}

	// Query-scoped status enforces project viewer RBAC.
	if rec := doReq(http.MethodGet, "/api/v1/ai/agent/status?project_id=proj-b", "", "", "proj-a="+RoleEditor); rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
		t.Fatalf("cross-project status = %d body=%s, want 403/404", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/api/v1/ai/agent/status?project_id=proj-a", "", "", "proj-a="+RoleViewer); rec.Code != http.StatusOK {
		t.Fatalf("proj-a viewer status = %d body=%s", rec.Code, rec.Body.String())
	}

	// Chat rejects viewer and cross-project editor, allows proj-a editor.
	chatPayload := `{"project_id":"proj-a","message":"What does min TLS do?","page_context":{"selected_field_path":"config.http.tls.min_version"}}`
	if rec := doReq(http.MethodPost, "/api/v1/ai/agent/chat", chatPayload, "", "proj-a="+RoleViewer); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer chat = %d, want 403", rec.Code)
	}
	if rec := doReq(http.MethodPost, "/api/v1/ai/agent/chat", chatPayload, "", "proj-b="+RoleEditor); rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
		t.Fatalf("cross-project chat = %d body=%s", rec.Code, rec.Body.String())
	}
	chatOK := doReq(http.MethodPost, "/api/v1/ai/agent/chat", chatPayload, "", "proj-a="+RoleEditor)
	if chatOK.Code != http.StatusOK {
		t.Fatalf("proj-a editor chat on follower = %d body=%s", chatOK.Code, chatOK.Body.String())
	}
	if !strings.Contains(chatOK.Body.String(), "Follower reply OK.") {
		t.Fatalf("unexpected chat reply: %s", chatOK.Body.String())
	}
}

func TestAIAgentMaxCompletionTokensFallbackAndEmptyReasoningOutput(t *testing.T) {
	server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
	t.Setenv("APEXLOAD_AGENT_KEY_WIRE", "wire-secret")

	var mode atomic.Int32 // 0 = fallback max_tokens, 1 = finish_reason length empty content
	var sawMaxCompletion atomic.Int32
	var sawMaxTokens atomic.Int32
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if mode.Load() == 0 {
			if _, hasMCT := body["max_completion_tokens"]; hasMCT {
				sawMaxCompletion.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"Unsupported parameter: 'max_completion_tokens' is not supported with this model."}}`))
				return
			}
			if _, hasMT := body["max_tokens"]; hasMT {
				sawMaxTokens.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": "legacy-compat",
					"choices": []map[string]any{{
						"finish_reason": "stop",
						"message":       map[string]any{"role": "assistant", "content": "Fallback reply worked."},
					}},
					"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4, "total_tokens": 14},
				})
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "reasoning-model",
			"choices": []map[string]any{{
				"finish_reason": "length",
				"message":       map[string]any{"role": "assistant", "content": ""},
			}},
		})
	}))
	defer stub.Close()

	updateTestAIAgentSystemSettings(t, server, AIAgentSettings{
		Enabled:      true,
		Provider:     aiAgentProviderOpenAICompatible,
		BaseURL:      stub.URL + "/v1",
		Model:        "legacy-compat",
		APIKeyEnvVar: "APEXLOAD_AGENT_KEY_WIRE",
	})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(`{"message":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "Fallback reply worked.") {
		t.Fatalf("fallback status=%d body=%s", resp.Code, resp.Body.String())
	}
	if sawMaxCompletion.Load() != 1 || sawMaxTokens.Load() != 1 {
		t.Fatalf("expected 1 max_completion_tokens attempt and 1 max_tokens fallback, got %d / %d", sawMaxCompletion.Load(), sawMaxTokens.Load())
	}

	mode.Store(1)
	emptyReq := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(`{"message":"hi"}`))
	emptyReq.Header.Set("Content-Type", "application/json")
	emptyResp := httptest.NewRecorder()
	server.mux.ServeHTTP(emptyResp, emptyReq)
	if emptyResp.Code != http.StatusBadGateway || !strings.Contains(emptyResp.Body.String(), "max_tokens") {
		t.Fatalf("expected 502 mentioning max_tokens on finish_reason=length empty output, got %d body=%s", emptyResp.Code, emptyResp.Body.String())
	}
}

func TestAIAgentOutboundSecurityRedirectsSanitizedErrorsAndCancellation(t *testing.T) {
	server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
	t.Setenv("APEXLOAD_AGENT_KEY_SEC", "sec-secret")

	crossOriginHit := atomic.Bool{}
	targetB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		crossOriginHit.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer targetB.Close()

	var serverBehavior atomic.Int32 // 0 = cross-origin redirect, 1 = 500 with raw secret, 2 = hang until ctx cancel
	enteredUpstream := make(chan struct{}, 1)
	canceledUpstream := make(chan struct{}, 1)
	testDone := make(chan struct{})
	defer close(testDone)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch serverBehavior.Load() {
		case 0:
			http.Redirect(w, r, targetB.URL+"/v1/chat/completions", http.StatusFound)
		case 1:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"RAW_UPSTREAM_SECRET_SHOULD_NOT_LEAK"}`))
		case 2:
			select {
			case enteredUpstream <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
				select {
				case canceledUpstream <- struct{}{}:
				default:
				}
			case <-testDone:
			}
		}
	}))
	defer primary.Close()

	updateTestAIAgentSystemSettings(t, server, AIAgentSettings{
		Enabled:      true,
		Provider:     aiAgentProviderOpenAICompatible,
		BaseURL:      primary.URL + "/v1",
		Model:        "gpt-4o-mini",
		APIKeyEnvVar: "APEXLOAD_AGENT_KEY_SEC",
	})

	// 1. Cross-origin redirect blocked.
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, "/api/v1/integrations/ai-agent/test-connection", nil))
	if resp.Code != http.StatusOK || crossOriginHit.Load() || !strings.Contains(resp.Body.String(), `"ok":false`) {
		t.Fatalf("redirect test = %d crossHit=%t body=%s", resp.Code, crossOriginHit.Load(), resp.Body.String())
	}

	// 2. Upstream raw error body is sanitized.
	serverBehavior.Store(1)
	chatReq := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(`{"message":"hello"}`))
	chatReq.Header.Set("Content-Type", "application/json")
	chatResp := httptest.NewRecorder()
	server.mux.ServeHTTP(chatResp, chatReq)
	if chatResp.Code != http.StatusBadGateway || strings.Contains(chatResp.Body.String(), "RAW_UPSTREAM_SECRET_SHOULD_NOT_LEAK") {
		t.Fatalf("raw upstream error leaked: status=%d body=%s", chatResp.Code, chatResp.Body.String())
	}

	// 3. Client disconnect / context cancellation aborts upstream request.
	serverBehavior.Store(2)
	ctx, cancel := context.WithCancel(context.Background())
	cancelReq := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(`{"message":"hello"}`)).WithContext(ctx)
	cancelReq.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() {
		server.mux.ServeHTTP(httptest.NewRecorder(), cancelReq)
		close(done)
	}()
	select {
	case <-enteredUpstream:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream HTTP handler was not entered before cancellation test")
	}
	cancel()
	select {
	case <-canceledUpstream:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream HTTP call was not canceled on client context cancel")
	}
	<-done
}

func TestAIAgentContextMinimizationHostMaskingAndByteCap(t *testing.T) {
	server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
	t.Setenv("APEXLOAD_AGENT_KEY_CTX", "ctx-secret")

	var capturedBody atomic.Value
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		capturedBody.Store(string(raw))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "gpt-4o-mini",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": "OK"},
			}},
		})
	}))
	defer mockServer.Close()

	updateTestAIAgentSystemSettings(t, server, AIAgentSettings{
		Enabled:      true,
		Provider:     aiAgentProviderOpenAICompatible,
		BaseURL:      mockServer.URL + "/v1",
		Model:        "gpt-4o-mini",
		APIKeyEnvVar: "APEXLOAD_AGENT_KEY_CTX",
	})

	reqBody := map[string]any{
		"message": "Why should min_version be 1.2?",
		"page_context": map[string]any{
			"active_group":        "security_proxy_auth",
			"active_section":      "http",
			"selected_field_path": "config.http.tls.min_version",
		},
		"script": map[string]any{
			"name":     "Checkout_Script",
			"version":  "1.0.0",
			"protocol": "http",
			"config": map[string]any{
				"base_url": "https://secret-shop.internal.corp:8443/api",
				"http": map[string]any{
					"tls": map[string]any{"min_version": "1.2"},
					"proxy_mode": "custom",
					"proxy": map[string]any{
						"url":      "http://proxy-user:proxy-pass@corp-proxy.internal:8080/pac",
						"username": "proxy-user-literal",
						"password": "proxy-password-literal-999",
						"no_proxy": []string{"internal-bypass.example"},
					},
					"auth": map[string]any{
						"type":     "basic",
						"username": "auth-user-literal",
						"password": "auth-password-literal-888",
						"domain":   "CORP.INTERNAL",
						"hosts":    []string{"auth-target.internal:8443"},
					},
					"default_headers": map[string]any{
						"Authorization": "Bearer super-secret-header-token",
					},
				},
				"websocket": map[string]any{
					"origin": "https://bad host.internal:8443/secret-ws-path",
				},
				"browser": map[string]any{
					"session": map[string]any{
						"preflight_url": "https://preflight-secret.internal:8443/ready",
					},
				},
				"appium": map[string]any{
					"server_url": "https://appium-secret.internal:4723/wd/hub",
					"capabilities": map[string]any{
						"appium:accessKey": "APPIUM_CAP_SECRET_DO_NOT_SEND",
					},
				},
				"java_vuser": map[string]any{
					"additional_vm_parameters": []string{"-Dsecret.token=JAVA_VM_SECRET_DO_NOT_SEND", "-Xmx512m"},
					"classpath_assets": []map[string]any{{
						"entry":       "lib/app.jar",
						"sha256":      "abc",
						"storage_ref": "file:///var/lib/secret-path/app.jar",
					}},
				},
				"kafka": map[string]any{
					"brokers": []string{"kafka-secret.internal:9092"},
				},
				"grpc": map[string]any{
					"authority": "grpc-secret.internal:50051",
					"metadata":  map[string]any{"x-api-key": "grpc-secret-meta-val"},
				},
				"web_runtime": map[string]any{
					"source_ips": []string{"10.24.55.12"},
				},
				"observability": map[string]any{
					"external_metrics": []map[string]any{
						{"name": "Prom", "url": "https://prom-secret.internal:9090/metrics"},
					},
				},
			},
			"actions": []map[string]any{{
				"name":   "Secret_Action",
				"type":   "request",
				"method": "POST",
				"target": "/internal-secret-endpoint",
				"body":   "SECRET_ACTION_BODY_DO_NOT_SEND",
				"headers": map[string]any{
					"X-Action-Secret": "ACTION_HEADER_SECRET_DO_NOT_SEND",
				},
			}},
			"parameters": []map[string]any{{
				"name":   "apiToken",
				"type":   "list",
				"values": []string{"PARAM_DEFAULT_SECRET_DO_NOT_SEND"},
			}},
			"data_sources": []map[string]any{{
				"name":        "users",
				"type":        "csv",
				"strategy":    "sequential",
				"inline_data": "username,password\nalice,CSV_ROW_SECRET_DO_NOT_SEND\n",
			}},
		},
	}
	encodedReq, err := json.Marshal(reqBody)
	if err != nil {
		t.Fatal(err)
	}
	resp := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", bytes.NewReader(encodedReq))
	httpReq.Header.Set("Content-Type", "application/json")
	server.mux.ServeHTTP(resp, httpReq)
	if resp.Code != http.StatusOK {
		t.Fatalf("chat status = %d body=%s", resp.Code, resp.Body.String())
	}

	sent, _ := capturedBody.Load().(string)
	for _, forbidden := range []string{
		"secret-shop.internal.corp",
		"corp-proxy.internal",
		"proxy-user-literal",
		"proxy-password-literal-999",
		"internal-bypass.example",
		"auth-user-literal",
		"auth-password-literal-888",
		"CORP.INTERNAL",
		"auth-target.internal",
		"super-secret-header-token",
		"kafka-secret.internal",
		"grpc-secret.internal",
		"grpc-secret-meta-val",
		"10.24.55.12",
		"prom-secret.internal",
		"/internal-secret-endpoint",
		"SECRET_ACTION_BODY_DO_NOT_SEND",
		"ACTION_HEADER_SECRET_DO_NOT_SEND",
		"PARAM_DEFAULT_SECRET_DO_NOT_SEND",
		"CSV_ROW_SECRET_DO_NOT_SEND",
		"bad host.internal",
		"secret-ws-path",
		"preflight-secret.internal",
		"appium-secret.internal",
		"APPIUM_CAP_SECRET_DO_NOT_SEND",
		"JAVA_VM_SECRET_DO_NOT_SEND",
		"/var/lib/secret-path/app.jar",
	} {
		if strings.Contains(sent, forbidden) {
			t.Fatalf("upstream payload leaked %q!\npayload=%s", forbidden, sent)
		}
	}
	// Scheme, ports, catalog help, and structural counts must still be preserved inside decoded context JSON.
	var upstreamPayload struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(sent), &upstreamPayload); err != nil {
		t.Fatalf("decode upstream JSON: %v\npayload=%s", err, sent)
	}
	if len(upstreamPayload.Messages) < 3 {
		t.Fatalf("expected system+context+user messages, got %d", len(upstreamPayload.Messages))
	}
	ctxTurn := upstreamPayload.Messages[1].Content
	startTag := "<untrusted_script_context>\n"
	endTag := "\n</untrusted_script_context>"
	startIdx := strings.Index(ctxTurn, startTag)
	endIdx := strings.Index(ctxTurn, endTag)
	if startIdx < 0 || endIdx <= startIdx {
		t.Fatalf("missing untrusted_script_context envelope: %s", ctxTurn)
	}
	ctxRaw := ctxTurn[startIdx+len(startTag) : endIdx]
	var decodedCtx aiAgentMinimizedContext
	if err := json.Unmarshal([]byte(ctxRaw), &decodedCtx); err != nil {
		t.Fatalf("unmarshal minimized context JSON: %v\nraw=%s", err, ctxRaw)
	}
	if decodedCtx.Config.BaseURL != "https://<host>:8443" {
		t.Fatalf("masked base_url = %q, want https://<host>:8443", decodedCtx.Config.BaseURL)
	}
	if len(decodedCtx.Config.Kafka.Brokers) != 1 || decodedCtx.Config.Kafka.Brokers[0] != "<host>:9092" {
		t.Fatalf("masked kafka brokers = %v, want [<host>:9092]", decodedCtx.Config.Kafka.Brokers)
	}
	if decodedCtx.Config.GRPC.Authority != "<host>:50051" {
		t.Fatalf("masked grpc authority = %q, want <host>:50051", decodedCtx.Config.GRPC.Authority)
	}
	if decodedCtx.Config.WebSocket.Origin != "https://<host>" {
		t.Fatalf("masked malformed websocket origin = %q, want https://<host>", decodedCtx.Config.WebSocket.Origin)
	}
	if decodedCtx.Config.Appium.Capabilities["appium:accessKey"] != aiAgentPresentHeaderSentinel {
		t.Fatalf("masked appium capability = %v, want %s", decodedCtx.Config.Appium.Capabilities["appium:accessKey"], aiAgentPresentHeaderSentinel)
	}
	if decodedCtx.SelectedFieldHelp == nil || decodedCtx.SelectedFieldHelp.Path != "config.http.tls.min_version" || decodedCtx.SelectedFieldHelp.WhatItDoes == "" {
		t.Fatalf("selected_field_help incomplete: %+v", decodedCtx.SelectedFieldHelp)
	}

	// Verify 32 KiB context byte cap rejects oversized configs cleanly with 413.
	bigHeaders := make(map[string]string, 1500)
	for i := 0; i < 1500; i++ {
		bigHeaders[fmt.Sprintf("X-Custom-Header-%04d-PaddingKey", i)] = "val"
	}
	bigScript := &dsl.Script{
		Name:     "TooLarge",
		Version:  "1.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: "https://example.test",
			HTTP:    dsl.HTTPConfig{DefaultHeaders: bigHeaders},
		},
	}
	if _, err := buildMinimizedAIAgentContext(bigScript, AIAgentPageContext{}); err == nil {
		t.Fatal("expected buildMinimizedAIAgentContext to fail cleanly above 32 KiB")
	} else {
		var capErr aiAgentContextTooLargeError
		if !errors.As(err, &capErr) {
			t.Fatalf("expected aiAgentContextTooLargeError, got %T: %v", err, err)
		}
	}

	// Catalog URL/host masking invariant: verify every URL/host/broker/ip/domain/endpoint catalog path
	// listed here stays explicitly covered when sanitizeConfigForAIAgent runs.
	covered := []string{
		"config.base_url",
		"config.http.proxy.pac_url",
		"config.http.proxy.url",
		"config.http.proxy.no_proxy",
		"config.http.auth.domain",
		"config.http.auth.hosts",
		"config.web_runtime.download_filters.hosts",
		"config.web_runtime.source_ips",
		"config.websocket.origin",
		"config.grpc.authority",
		"config.database.dsn",
		"config.database.dsn_secret",
		"config.network.host",
		"config.network.address",
		"config.appium.server_url",
		"config.browser.http_credentials.origin",
		"config.browser.proxy.server",
		"config.browser.proxy.bypass",
		"config.browser.session.preflight_url",
		"config.browser.session.jwt.login_url",
		"config.browser.session.jwt.start_url",
		"config.sapgui.connection_string",
		"config.jms.broker_url",
		"config.kafka.brokers",
		"config.kafka.oauth.token_url",
		"config.kafka.schema_registry_url",
		"config.eventhubs.namespace",
		"config.eventhubs.connection_string",
		"config.eventhubs.connection_string_secret",
		"config.eventhubs.checkpoint_container_url",
	}
	for _, field := range dsl.ConfigCatalog() {
		lowerPath := strings.ToLower(field.Path)
		if (strings.Contains(lowerPath, "url") || strings.HasSuffix(lowerPath, ".host") || strings.HasSuffix(lowerPath, ".hosts") || strings.HasSuffix(lowerPath, ".domain") || strings.Contains(lowerPath, "broker") || strings.HasSuffix(lowerPath, ".authority") || strings.HasSuffix(lowerPath, ".origin") || strings.HasSuffix(lowerPath, ".address") || strings.HasSuffix(lowerPath, ".source_ips") || strings.HasSuffix(lowerPath, ".namespace") || strings.HasSuffix(lowerPath, ".no_proxy") || strings.HasSuffix(lowerPath, ".bypass")) &&
			!strings.HasSuffix(lowerPath, "_urls") {
			if !slices.Contains(covered, field.Path) {
				t.Errorf("catalog host/URL field %q must be verified in covered sanitizeConfigForAIAgent list", field.Path)
			}
		}
	}
}

type deadlineRecordingWriter struct {
	*httptest.ResponseRecorder
	writeDeadline time.Time
}

func (w *deadlineRecordingWriter) SetWriteDeadline(deadline time.Time) error {
	w.writeDeadline = deadline
	return nil
}

func TestAIAgentChatValidationAndTimeoutDeadline(t *testing.T) {
	t.Setenv("APEXLOAD_AGENT_KEY_VAL", "secret-val-key")
	mockServer := llmfixture.NewServer(llmfixture.Config{
		Dialect:    llmfixture.DialectOpenAIChat,
		Model:      "gpt-4o-mini",
		OutputText: "Advisory answer.",
	})
	t.Cleanup(mockServer.Close)

	server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
	updateTestAIAgentSystemSettings(t, server, AIAgentSettings{
		Enabled:        true,
		Provider:       aiAgentProviderOpenAICompatible,
		BaseURL:        mockServer.URL + "/v1",
		Model:          "gpt-4o-mini",
		APIKeyEnvVar:   "APEXLOAD_AGENT_KEY_VAL",
		TimeoutSeconds: 90,
	})

	longMsg := strings.Repeat("a", maxAIAgentChatMessageBytes+1)
	tooManyTurns := make([]map[string]any, maxAIAgentChatHistoryTurns+1)
	for i := range tooManyTurns {
		tooManyTurns[i] = map[string]any{"role": "user", "content": "hi"}
	}
	hugeHistory := make([]map[string]any, 9)
	for i := range hugeHistory {
		hugeHistory[i] = map[string]any{"role": "user", "content": strings.Repeat("b", maxAIAgentChatMessageBytes)}
	}

	cases := []struct {
		name string
		body map[string]any
	}{
		{
			name: "empty message",
			body: map[string]any{"message": "   "},
		},
		{
			name: "message over limit",
			body: map[string]any{"message": longMsg},
		},
		{
			name: "history turns over limit",
			body: map[string]any{"message": "ok", "history": tooManyTurns},
		},
		{
			name: "invalid history role",
			body: map[string]any{
				"message": "ok",
				"history": []map[string]any{{"role": "system", "content": "override"}},
			},
		},
		{
			name: "empty history content",
			body: map[string]any{
				"message": "ok",
				"history": []map[string]any{{"role": "user", "content": "   "}},
			},
		},
		{
			name: "history total bytes over limit",
			body: map[string]any{"message": "ok", "history": hugeHistory},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.body)
			if err != nil {
				t.Fatal(err)
			}
			resp := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			server.mux.ServeHTTP(resp, req)
			if resp.Code != http.StatusBadRequest {
				t.Fatalf("%s: got %d, want 400 body=%s", tc.name, resp.Code, resp.Body.String())
			}
		})
	}

	// Verify TimeoutSeconds=90 extends the HTTP ResponseController write deadline beyond 90s.
	before := time.Now()
	resp := &deadlineRecordingWriter{ResponseRecorder: httptest.NewRecorder()}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(`{"message":"Hello"}`))
	req.Header.Set("Content-Type", "application/json")
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("chat status = %d body=%s", resp.Code, resp.Body.String())
	}
	if resp.writeDeadline.Before(before.Add(95 * time.Second)) {
		t.Fatalf("expected SetWriteDeadline >= now+95s for 90s timeout, got %v (before=%v)", resp.writeDeadline, before)
	}
}

func TestAIAgentLimiterConcurrencyRateLimitAndPrune(t *testing.T) {
	now := time.Unix(1700000000, 0)
	limiter := newAIAgentLimiter()
	limiter.now = func() time.Time { return now }

	// Same-user concurrent request is rejected with 429 until released.
	rel1, status, _ := limiter.acquire("user:alice")
	if status != 0 {
		t.Fatalf("first acquire failed: %d", status)
	}
	if _, status, _ := limiter.acquire("user:alice"); status != http.StatusTooManyRequests {
		t.Fatalf("concurrent same-user acquire status = %d, want 429", status)
	}
	rel1()

	// Global concurrency limit (8) rejects the 9th concurrent user with 429.
	releases := make([]func(), 0, aiAgentMaxConcurrentRequests)
	for i := 0; i < aiAgentMaxConcurrentRequests; i++ {
		rel, st, _ := limiter.acquire(fmt.Sprintf("user:conc-%d", i))
		if st != 0 {
			t.Fatalf("concurrent user %d acquire failed: %d", i, st)
		}
		releases = append(releases, rel)
	}
	if _, st, _ := limiter.acquire("user:overflow"); st != http.StatusTooManyRequests {
		t.Fatalf("global cap overflow status = %d, want 429", st)
	}
	for _, rel := range releases {
		rel()
	}

	// Per-user rate limit (20/min): 21st request fails with 429, succeeds after window expires.
	for i := 0; i < aiAgentUserRateLimitCount; i++ {
		rel, st, _ := limiter.acquire("user:rate")
		if st != 0 {
			t.Fatalf("rate req %d failed: %d", i, st)
		}
		rel()
	}
	if _, st, _ := limiter.acquire("user:rate"); st != http.StatusTooManyRequests {
		t.Fatalf("rate limit 21st status = %d, want 429", st)
	}
	now = now.Add(aiAgentUserRateLimitWindow + time.Second)
	relAfter, st, _ := limiter.acquire("user:rate")
	if st != 0 {
		t.Fatalf("rate limit after window expiry status = %d, want 0", st)
	}
	relAfter()

	// Populate >1024 expired keys plus one active in-flight key, then verify stale keys are pruned.
	for i := 0; i < 1030; i++ {
		limiter.userWindows[fmt.Sprintf("user:stale-%d", i)] = []time.Time{now.Add(-2 * time.Minute)}
	}
	relKeep, st, _ := limiter.acquire("user:trigger")
	if st != 0 {
		t.Fatalf("trigger acquire failed: %d", st)
	}
	relKeep()
	if len(limiter.userWindows) > 100 {
		t.Fatalf("expected stale userWindows entries to be pruned, remaining=%d", len(limiter.userWindows))
	}
	if _, ok := limiter.userWindows["user:trigger"]; !ok {
		t.Fatal("expected active trigger user window to be retained")
	}
}

func TestAIAgentAnthropicAndGeminiAdapters(t *testing.T) {
	t.Run("anthropic_messages_and_tool_use", func(t *testing.T) {
		server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
		t.Setenv("APEXLOAD_AGENT_KEY_ANT", "ant-secret-key")

		var sawTools atomic.Bool
		var maxTokensMode atomic.Bool
		var rejectToolsMode atomic.Bool
		stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/messages" {
				t.Fatalf("anthropic path = %q, want /v1/messages", r.URL.Path)
			}
			if got := r.Header.Get("x-api-key"); got != "ant-secret-key" {
				t.Fatalf("x-api-key = %q, want ant-secret-key", got)
			}
			if got := r.Header.Get("anthropic-version"); got != anthropicAPIVersion {
				t.Fatalf("anthropic-version = %q, want %q", got, anthropicAPIVersion)
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode anthropic body: %v", err)
			}
			if strings.TrimSpace(fmt.Sprint(body["system"])) == "" {
				t.Fatalf("expected top-level system prompt in anthropic payload")
			}
			msgs, _ := body["messages"].([]any)
			if len(msgs) == 0 || msgs[0].(map[string]any)["role"] != "user" {
				t.Fatalf("expected coalesced user-first messages, got %#v", msgs)
			}
			// Verify strict role alternation in coalesced messages.
			for i := 1; i < len(msgs); i++ {
				if msgs[i].(map[string]any)["role"] == msgs[i-1].(map[string]any)["role"] {
					t.Fatalf("messages did not strictly alternate roles: %#v", msgs)
				}
			}

			if _, hasTools := body["tools"]; hasTools {
				if rejectToolsMode.Load() {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"message":"tool use is unsupported for this route"}}`))
					return
				}
				sawTools.Store(true)
			}
			if maxTokensMode.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model":       "claude-sonnet-4-5",
					"stop_reason": "max_tokens",
					"content":     []any{},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model":       "claude-sonnet-4-5",
				"stop_reason": "tool_use",
				"content": []map[string]any{
					{"type": "text", "text": "Raise TLS minimum version to 1.3 for modern ciphers."},
					{
						"type": "tool_use",
						"id":   "toolu_1",
						"name": aiAgentProposalToolName,
						"input": map[string]any{
							"proposals": []map[string]any{{
								"path":   "config.http.tls.min_version",
								"value":  "1.3",
								"reason": "Require TLS 1.3.",
							}},
						},
					},
				},
				"usage": map[string]any{"input_tokens": 120, "output_tokens": 45},
			})
		}))
		defer stub.Close()

		temp := 0.4
		updateTestAIAgentSystemSettings(t, server, AIAgentSettings{
			Enabled:      true,
			Provider:     aiAgentProviderAnthropic,
			BaseURL:      stub.URL + "/v1",
			Model:        "claude-sonnet-4-5",
			APIKeyEnvVar: "APEXLOAD_AGENT_KEY_ANT",
			Temperature:  &temp,
		})

		reqPayload := `{
			"message":"Should I upgrade TLS?",
			"history":[{"role":"user","content":"Hello"}],
			"script":{"name":"Shop","version":"1.0.0","protocol":"http","config":{"base_url":"https://shop.internal","http":{"tls":{"min_version":"1.2"}}},"actions":[{"name":"Home","type":"http_request","method":"GET","target":"/"}]}
		}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(reqPayload))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("anthropic chat status = %d body=%s", resp.Code, resp.Body.String())
		}
		if !sawTools.Load() {
			t.Fatal("expected anthropic request to include tools")
		}
		var out AIAgentChatResponse
		if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if out.Provider != aiAgentProviderAnthropic || out.Usage == nil || out.Usage.TotalTokens != 165 {
			t.Fatalf("unexpected usage/provider: %+v", out)
		}
		if len(out.Proposals) != 1 || out.Proposals[0].Path != "config.http.tls.min_version" || out.Proposals[0].ProposedValue != "1.3" {
			t.Fatalf("proposals = %+v", out.Proposals)
		}

		// Verify 400 rejecting tools retries cleanly without tools.
		rejectToolsMode.Store(true)
		retryReq := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(`{"message":"Retry without tools"}`))
		retryReq.Header.Set("Content-Type", "application/json")
		retryResp := httptest.NewRecorder()
		server.mux.ServeHTTP(retryResp, retryReq)
		if retryResp.Code != http.StatusOK || !strings.Contains(retryResp.Body.String(), "Raise TLS minimum version") {
			t.Fatalf("anthropic 400 tool fallback status=%d body=%s", retryResp.Code, retryResp.Body.String())
		}

		// Verify stop_reason=max_tokens empty reply surfaces max_tokens guidance.
		maxTokensMode.Store(true)
		emptyReq := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(`{"message":"Exhaust"}`))
		emptyReq.Header.Set("Content-Type", "application/json")
		emptyResp := httptest.NewRecorder()
		server.mux.ServeHTTP(emptyResp, emptyReq)
		if emptyResp.Code != http.StatusBadGateway || !strings.Contains(emptyResp.Body.String(), "max_tokens") {
			t.Fatalf("expected 502 mentioning max_tokens, got %d body=%s", emptyResp.Code, emptyResp.Body.String())
		}
	})

	t.Run("gemini_generate_content_header_auth_thought_filter_and_function_call", func(t *testing.T) {
		server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
		t.Setenv("APEXLOAD_AGENT_KEY_GEM", "gem-secret-key")

		var maxTokensMode atomic.Bool
		var rejectToolsMode atomic.Bool
		var sawRequestPath string
		stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sawRequestPath = r.URL.EscapedPath()
			if r.URL.RawQuery != "" {
				t.Fatalf("gemini request must NOT carry query params (?key=), got %q", r.URL.RawQuery)
			}
			if got := r.Header.Get("x-goog-api-key"); got != "gem-secret-key" {
				t.Fatalf("x-goog-api-key = %q, want gem-secret-key", got)
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode gemini body: %v", err)
			}
			if _, hasTools := body["tools"]; hasTools && rejectToolsMode.Load() {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"Invalid JSON payload: Unknown name \"anyOf\" at 'tools'"}}`))
				return
			}
			contents, _ := body["contents"].([]any)
			if len(contents) == 0 {
				http.Error(w, "missing contents", http.StatusBadRequest)
				return
			}
			for i := 1; i < len(contents); i++ {
				if contents[i].(map[string]any)["role"] == contents[i-1].(map[string]any)["role"] {
					http.Error(w, "gemini contents did not alternate user/model", http.StatusBadRequest)
					return
				}
			}
			if !rejectToolsMode.Load() && !maxTokensMode.Load() && len(contents) < 2 {
				http.Error(w, "expected coalesced user and model turns", http.StatusBadRequest)
				return
			}
			if maxTokensMode.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"modelVersion": "gemini-2.5-flash",
					"candidates": []map[string]any{{
						"finishReason": "MAX_TOKENS",
						"content":      map[string]any{"parts": []map[string]any{{"thought": true, "text": "hidden thinking"}}},
					}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"modelVersion": "gemini-2.5-flash",
				"candidates": []map[string]any{{
					"finishReason": "STOP",
					"content": map[string]any{
						"parts": []map[string]any{
							{"thought": true, "text": "INTERNAL_THOUGHT_MUST_BE_FILTERED"},
							{"text": "Enable keep-alive and enforce TLS 1.3."},
							{
								"functionCall": map[string]any{
									"name": aiAgentProposalToolName,
									"args": map[string]any{
										"proposals": []map[string]any{{
											"path":   "config.http.cookies_enabled",
											"value":  "null",
											"reason": "Reset to engine default.",
										}},
									},
								},
							},
						},
					},
				}},
				"usageMetadata": map[string]any{
					"promptTokenCount":     50,
					"candidatesTokenCount": 20,
					"totalTokenCount":      70,
				},
			})
		}))
		defer stub.Close()

		updateTestAIAgentSystemSettings(t, server, AIAgentSettings{
			Enabled:      true,
			Provider:     aiAgentProviderGemini,
			BaseURL:      stub.URL + "/v1beta",
			Model:        "models/gemini-2.5/custom?beta",
			APIKeyEnvVar: "APEXLOAD_AGENT_KEY_GEM",
		})

		reqBody := `{
			"message":"Reset cookies_enabled",
			"history":[{"role":"assistant","content":"Previous answer"}],
			"script":{"name":"API","version":"1.0.0","protocol":"http","config":{"base_url":"https://api.internal","http":{"cookies_enabled":false}},"actions":[{"name":"Ping","type":"http_request","method":"GET","target":"/ping"}]}
		}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(reqBody))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("gemini chat status = %d body=%s", resp.Code, resp.Body.String())
		}
		if wantPath := "/v1beta/models/gemini-2.5%2Fcustom%3Fbeta:generateContent"; sawRequestPath != wantPath {
			t.Fatalf("gemini request path = %q, want %q", sawRequestPath, wantPath)
		}
		if strings.Contains(resp.Body.String(), "INTERNAL_THOUGHT_MUST_BE_FILTERED") {
			t.Fatalf("response leaked thought summary: %s", resp.Body.String())
		}
		var out AIAgentChatResponse
		if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal gemini response: %v", err)
		}
		if out.Usage == nil || out.Usage.TotalTokens != 70 {
			t.Fatalf("usage = %+v", out.Usage)
		}
		if len(out.Proposals) != 1 || out.Proposals[0].ProposedValue != nil || out.Proposals[0].BaselineValue != false {
			t.Fatalf("expected tri-state null proposal with false baseline, got %+v", out.Proposals)
		}

		// Verify Gemini 400 tool rejection falls back without tools.
		rejectToolsMode.Store(true)
		fallbackReq := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(`{"message":"Fallback"}`))
		fallbackReq.Header.Set("Content-Type", "application/json")
		fallbackResp := httptest.NewRecorder()
		server.mux.ServeHTTP(fallbackResp, fallbackReq)
		if fallbackResp.Code != http.StatusOK {
			t.Fatalf("gemini 400 tool fallback status=%d body=%s", fallbackResp.Code, fallbackResp.Body.String())
		}

		// Verify MAX_TOKENS with only thought parts triggers max_tokens error.
		maxTokensMode.Store(true)
		maxTokReq := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(`{"message":"Empty"}`))
		maxTokReq.Header.Set("Content-Type", "application/json")
		maxTokResp := httptest.NewRecorder()
		server.mux.ServeHTTP(maxTokResp, maxTokReq)
		if maxTokResp.Code != http.StatusBadGateway || !strings.Contains(maxTokResp.Body.String(), "max_tokens") {
			t.Fatalf("expected 502 mentioning max_tokens on MAX_TOKENS, got %d body=%s", maxTokResp.Code, maxTokResp.Body.String())
		}
	})

	t.Run("openai_compatible_tool_calls_and_tools_400_retry", func(t *testing.T) {
		server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
		t.Setenv("APEXLOAD_AGENT_KEY_OAI_TOOLS", "oai-secret")

		var sawMaxCompletionWhenRejectingTools int32
		var mode atomic.Int32 // 0 = reject tools once -> succeed, 1 = tool_call only (no content), 2 = invalid proposal only (no content)
		stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch mode.Load() {
			case 0:
				if _, hasTools := body["tools"]; hasTools {
					atomic.AddInt32(&sawMaxCompletionWhenRejectingTools, 1)
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"message":"unknown field 'tools'"}}`))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": "gpt-4o-mini",
					"choices": []map[string]any{{
						"finish_reason": "stop",
						"message":       map[string]any{"role": "assistant", "content": "Plain text answer without tools."},
					}},
				})
			case 1:
				argsBytes, _ := json.Marshal(map[string]any{
					"proposals": []map[string]any{{
						"path":   "config.http.tls.min_version",
						"value":  "1.3",
						"reason": "Use TLS 1.3",
					}},
				})
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": "gpt-4o-mini",
					"choices": []map[string]any{{
						"finish_reason": "tool_calls",
						"message": map[string]any{
							"role":    "assistant",
							"content": nil,
							"tool_calls": []map[string]any{{
								"id":   "call_1",
								"type": "function",
								"function": map[string]any{
									"name":      aiAgentProposalToolName,
									"arguments": string(argsBytes),
								},
							}},
						},
					}},
				})
			case 2:
				argsBytes, _ := json.Marshal(map[string]any{
					"proposals": []map[string]any{{
						"path":   "config.http.unknown_bad_path",
						"value":  "x",
						"reason": "bad",
					}},
				})
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": "gpt-4o-mini",
					"choices": []map[string]any{{
						"finish_reason": "tool_calls",
						"message": map[string]any{
							"role":    "assistant",
							"content": "",
							"tool_calls": []map[string]any{{
								"id":   "call_2",
								"type": "function",
								"function": map[string]any{
									"name":      aiAgentProposalToolName,
									"arguments": string(argsBytes),
								},
							}},
						},
					}},
				})
			}
		}))
		defer stub.Close()

		updateTestAIAgentSystemSettings(t, server, AIAgentSettings{
			Enabled:      true,
			Provider:     aiAgentProviderOpenAICompatible,
			BaseURL:      stub.URL + "/v1",
			Model:        "gpt-4o-mini",
			APIKeyEnvVar: "APEXLOAD_AGENT_KEY_OAI_TOOLS",
		})

		req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(`{"message":"test tools fallback"}`))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK || atomic.LoadInt32(&sawMaxCompletionWhenRejectingTools) != 1 {
			t.Fatalf("tools retry failed: code=%d attempts=%d body=%s", resp.Code, sawMaxCompletionWhenRejectingTools, resp.Body.String())
		}

		mode.Store(1)
		toolOnlyReq := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(`{"message":"set tls","script":{"name":"Shop","version":"1.0.0","protocol":"http","config":{"base_url":"https://shop.internal","http":{"tls":{"min_version":"1.2"}}},"actions":[{"name":"Home","type":"http_request","method":"GET","target":"/"}]}}`))
		toolOnlyReq.Header.Set("Content-Type", "application/json")
		toolOnlyResp := httptest.NewRecorder()
		server.mux.ServeHTTP(toolOnlyResp, toolOnlyReq)
		if toolOnlyResp.Code != http.StatusOK {
			t.Fatalf("tool_calls only status=%d body=%s", toolOnlyResp.Code, toolOnlyResp.Body.String())
		}
		var out AIAgentChatResponse
		_ = json.Unmarshal(toolOnlyResp.Body.Bytes(), &out)
		if strings.TrimSpace(out.Reply) == "" || len(out.Proposals) != 1 || out.Proposals[0].ProposedValue != "1.3" {
			t.Fatalf("expected fallback reply + valid proposal, got %+v", out)
		}

		mode.Store(2)
		badOnlyReq := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(`{"message":"bad only","script":{"name":"Shop","version":"1.0.0","protocol":"http","config":{"base_url":"https://shop.internal"},"actions":[{"name":"Home","type":"http_request","method":"GET","target":"/"}]}}`))
		badOnlyReq.Header.Set("Content-Type", "application/json")
		badOnlyResp := httptest.NewRecorder()
		server.mux.ServeHTTP(badOnlyResp, badOnlyReq)
		if badOnlyResp.Code != http.StatusBadGateway {
			t.Fatalf("expected 502 when response contains only rejected proposals and empty reply, got %d body=%s", badOnlyResp.Code, badOnlyResp.Body.String())
		}
	})
}

func TestAIAgentProposalValidator(t *testing.T) {
	maxRedirects := 5
	cookiesEnabled := true
	httpScript := &dsl.Script{
		Name:     "Checkout",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: "https://shop.internal",
			HTTP: dsl.HTTPConfig{
				MaxRedirects:   &maxRedirects,
				CookiesEnabled: &cookiesEnabled,
				TLS: dsl.TLSConfig{
					MinVersion: "1.2",
				},
				Proxy: dsl.ProxyConfig{
					Username: "svc-proxy-user",
				},
				Auth: dsl.AuthConfig{
					Type:     "basic",
					Password: "SUPER_SECRET_PASSWORD_123",
				},
			},
		},
		Actions: []dsl.Action{{Name: "Home", Type: "http_request", Method: "GET", Target: "/"}},
	}

	rawProposals := []rawAIAgentProposal{
		// Reject: unknown path
		{Path: "config.http.nonexistent", Value: json.RawMessage(`1`), Reason: "bad"},
		// Reject: retired / non-author scope
		{Path: "config.bruno.bundle_ref", Value: json.RawMessage(`"ref"`), Reason: "non-author"},
		// Reject: non-matching protocol
		{Path: "config.kafka.tls.min_version", Value: json.RawMessage(`"1.3"`), Reason: "wrong protocol"},
		// Reject: websocket setting when HTTP script has NO ws_* actions
		{Path: "config.websocket.read_timeout_ms", Value: json.RawMessage(`5000`), Reason: "no ws steps"},
		// Reject: non-scalar list/map types
		{Path: "config.http.proxy.no_proxy", Value: json.RawMessage(`["a.internal"]`), Reason: "list"},
		{Path: "config.kafka.properties", Value: json.RawMessage(`{"a":"b"}`), Reason: "clear_only"},
		// Reject: type mismatches (string for int, decimal for int, string for bool)
		{Path: "config.http.request_timeout_ms", Value: json.RawMessage(`"5000"`), Reason: "string int"},
		{Path: "config.http.request_timeout_ms", Value: json.RawMessage(`5000.5`), Reason: "fractional int"},
		{Path: "config.http.cookies_enabled", Value: json.RawMessage(`"true"`), Reason: "string bool"},
		// Reject: out-of-range numeric bounds
		{Path: "config.http.quic.broken_ttl_ms", Value: json.RawMessage(`-1`), Reason: "below min"},
		{Path: "config.http.quic.broken_ttl_ms", Value: json.RawMessage(`700000`), Reason: "above max"},
		{Path: "config.think_time.multiplier", Value: json.RawMessage(`0`), Reason: "exclusive min 0"},
		// Reject: invalid select enum
		{Path: "config.http.tls.max_version", Value: json.RawMessage(`"0.9"`), Reason: "invalid option"},
		// Reject: null on non-tristate / non-nullable field
		{Path: "config.http.tls.min_version", Value: json.RawMessage(`null`), Reason: "cannot null select"},
		// Reject: redaction sentinels in literal string
		{Path: "config.base_url", Value: json.RawMessage(`"https://<host>/api"`), Reason: "host sentinel"},
		{Path: "config.base_url", Value: json.RawMessage(`"https://example.test/[REDACTED]"`), Reason: "redacted sentinel"},
		// Reject: raw literal on Secret / ImportReference / SealedAlways fields
		{Path: "config.http.auth.password", Value: json.RawMessage(`"new-plain-password"`), Reason: "plain secret"},
		{Path: "config.http.proxy.username", Value: json.RawMessage(`"bob"`), Reason: "plain import ref"},
		// Reject: no-ops (unchanged current value or default false bool)
		{Path: "config.http.max_redirects", Value: json.RawMessage(`5`), Reason: "already 5"},
		{Path: "config.http.tls.insecure_skip_verify", Value: json.RawMessage(`false`), Reason: "already default false"},
		// Accept: valid secret template reference (must omit baseline_value!)
		{Path: "config.http.auth.password", Value: json.RawMessage(`"{{secret.CHECKOUT_PASS}}"`), Reason: "Use project secret reference."},
		// Accept: empty string to clear ImportReference (must omit baseline_value!)
		{Path: "config.http.proxy.username", Value: json.RawMessage(`""`), Reason: "Clear literal proxy username."},
		// Accept: valid float within ExclusiveMin 0..100
		{Path: "config.think_time.multiplier", Value: json.RawMessage(`1.5`), Reason: "Scale think time."},
		// Accept: caution true tags
		{Path: "config.http.tls.insecure_skip_verify", Value: json.RawMessage(`true`), Reason: "Bypass test cert."},
		{Path: "config.http.tls.min_version", Value: json.RawMessage(`"1.0"`), Reason: "Legacy target."},
		{Path: "config.error_handling.continue_on_error", Value: json.RawMessage(`true`), Reason: "Continue load."},
		{Path: "config.log.redact_run_evidence", Value: json.RawMessage(`false`), Reason: "Debug raw logs."},
	}

	got := validateAndFilterAIAgentProposals(rawProposals, httpScript)
	if len(got) != 7 {
		t.Fatalf("expected 7 valid proposals, got %d: %+v", len(got), got)
	}

	// Verify sensitive fields NEVER expose baseline_value.
	byPath := make(map[string]AIAgentSettingProposal, len(got))
	for _, prop := range got {
		byPath[prop.Path] = prop
	}
	if p := byPath["config.http.auth.password"]; p.BaselineValue != nil || p.ProposedValue != "{{secret.CHECKOUT_PASS}}" {
		t.Fatalf("password proposal leaked baseline or wrong value: %+v", p)
	}
	if p := byPath["config.http.proxy.username"]; p.BaselineValue != nil || p.ProposedValue != "" {
		t.Fatalf("proxy username proposal leaked baseline or wrong value: %+v", p)
	}
	if encoded, _ := json.Marshal(got); strings.Contains(string(encoded), "SUPER_SECRET_PASSWORD_123") || strings.Contains(string(encoded), "svc-proxy-user") {
		t.Fatalf("encoded proposals leaked baseline credentials: %s", string(encoded))
	}

	// Verify caution flags and reasons.
	for _, riskyPath := range []string{
		"config.http.tls.insecure_skip_verify",
		"config.http.tls.min_version",
		"config.error_handling.continue_on_error",
		"config.log.redact_run_evidence",
	} {
		if p := byPath[riskyPath]; !p.Caution || strings.TrimSpace(p.CautionReason) == "" {
			t.Fatalf("expected caution=true with caution_reason for %s, got %+v", riskyPath, p)
		}
	}
	if byPath["config.think_time.multiplier"].Caution {
		t.Fatalf("unexpected caution on safe think_time.multiplier")
	}

	// HTTP script with nested ws_connect enables config.websocket.* proposals.
	httpWithWS := &dsl.Script{
		Name:     "WS inside HTTP",
		Version:  "1.0.0",
		Protocol: "http",
		Actions: []dsl.Action{{
			Name: "Block",
			Type: "if",
			Control: &dsl.ControlFlow{
				Steps: []dsl.Action{{Name: "Socket", Type: "ws_connect", Target: "wss://ws.internal"}},
			},
		}},
	}
	wsProps := validateAndFilterAIAgentProposals([]rawAIAgentProposal{{
		Path:   "config.websocket.read_timeout_ms",
		Value:  json.RawMessage(`8000`),
		Reason: "Increase WS read timeout.",
	}}, httpWithWS)
	if len(wsProps) != 1 || wsProps[0].Path != "config.websocket.read_timeout_ms" {
		t.Fatalf("expected websocket proposal when nested ws_connect exists, got %+v", wsProps)
	}

	// End-to-end audit check: audit event logs proposal_paths ONLY, never proposed values.
	store := newAIAgentTestStore(t)
	server := newAIAgentTestServer(t, ServerConfig{Store: store})
	t.Setenv("APEXLOAD_AGENT_KEY_AUDIT", "audit-key")
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		argsBytes, _ := json.Marshal(map[string]any{
			"proposals": []map[string]any{{
				"path":   "config.http.auth.password",
				"value":  "{{secret.UNIQUE_AUDIT_SECRET_REF}}",
				"reason": "Store credential in project secrets.",
			}},
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "gpt-4o-mini",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": "Updated credential reference.",
					"tool_calls": []map[string]any{{
						"id":   "call_audit",
						"type": "function",
						"function": map[string]any{
							"name":      aiAgentProposalToolName,
							"arguments": string(argsBytes),
						},
					}},
				},
			}},
		})
	}))
	defer stub.Close()

	updateTestAIAgentSystemSettings(t, server, AIAgentSettings{
		Enabled:      true,
		Provider:     aiAgentProviderOpenAICompatible,
		BaseURL:      stub.URL + "/v1",
		Model:        "gpt-4o-mini",
		APIKeyEnvVar: "APEXLOAD_AGENT_KEY_AUDIT",
	})

	chatBody, _ := json.Marshal(map[string]any{
		"message": "Protect password",
		"script":  httpScript,
	})
	chatReq := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", bytes.NewReader(chatBody))
	chatReq.Header.Set("Content-Type", "application/json")
	chatResp := httptest.NewRecorder()
	server.mux.ServeHTTP(chatResp, chatReq)
	if chatResp.Code != http.StatusOK {
		t.Fatalf("audit chat status = %d body=%s", chatResp.Code, chatResp.Body.String())
	}
	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: "ai.agent.chat", Limit: 10})
	if err != nil || len(events) == 0 {
		t.Fatalf("ListAuditEvents = (%v, %d), want >=1 event", err, len(events))
	}
	detailsJSON, _ := json.Marshal(events[0].Details)
	if !strings.Contains(string(detailsJSON), "config.http.auth.password") {
		t.Fatalf("expected proposal_paths in audit event details, got %s", string(detailsJSON))
	}
	if strings.Contains(string(detailsJSON), "UNIQUE_AUDIT_SECRET_REF") || strings.Contains(string(detailsJSON), "SUPER_SECRET_PASSWORD_123") {
		t.Fatalf("audit event leaked proposal/baseline value: %s", string(detailsJSON))
	}
}

func TestAIAgentMultiSurfaceMinimizedContextAndDebugScrubbing(t *testing.T) {
	defaultFallback := "DEFAULT_SECRET_FALLBACK"
	multiScript := &dsl.Script{
		Name:     "Checkout Flow",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: "https://shop-secret.internal:8443",
		},
		DataSources: []dsl.DataSource{{
			Name:       "users_csv",
			Type:       "csv",
			Strategy:   "unique",
			Path:       "/var/private/users-secret.csv",
			Columns:    []string{"username", "tier"},
			InlineData: "alice,CSV_CELL_SECRET\n",
		}},
		Parameters: []dsl.Parameter{{
			Name:       "authUser",
			Type:       "file",
			DataSource: "users_csv",
			Column:     "username",
			Selection:  "unique",
			Update:     "each_iteration",
			Values:     []string{"PARAM_LITERAL_SECRET"},
		}},
		Actions: []dsl.Action{
			{
				Name:    "Branch https://internal-step.corp/secret",
				Type:    "control_if",
				Control: &dsl.ControlFlow{
					Steps: []dsl.Action{{
						Name:   "Child Login",
						Type:   "http_request",
						Method: "POST",
						Target: "https://secret-internal.corp:8443/v1/login?token=xyz",
						Body:   "ACTION_BODY_SECRET",
						Headers: map[string]string{
							"Authorization": "Bearer ACTION_HEADER_SECRET",
						},
						Extractors: []dsl.Extractor{{
							Name:         "sessionToken",
							Source:       "body",
							Type:         "regex",
							Expression:   "SECRET_REGEX_DO_NOT_LEAK=(\\w+)",
							OnMiss:       "fail",
							DefaultValue: &defaultFallback,
						}},
						Assertions: []dsl.Assertion{{
							Type:     "body_contains",
							Source:   "body",
							Expected: "SECRET_ASSERT_DO_NOT_LEAK",
						}},
					}},
					Else: []dsl.Action{{
						Name:   "Else Health",
						Type:   "GET",
						Target: "https://health.internal/status",
					}},
				},
			},
			{
				Name: "Seq",
				Type: "http_sequence",
				Params: map[string]any{
					"requests": []any{
						map[string]any{
							"name":   "Seq Step 1",
							"type":   "request",
							"method": "PUT",
							"target": "https://seq-secret.internal:9443/items/42?key=abc",
							"body":   "SEQ_BODY_SECRET",
							"extractors": []any{
								map[string]any{
									"name":       "seqVar",
									"source":     "body",
									"type":       "jsonpath",
									"expression": "$.SECRET_EXPR",
								},
							},
						},
					},
				},
			},
		},
	}

	// 1. Nested control_if then[0] + action-list surface.
	encoded, err := buildMinimizedAIAgentContext(multiScript, AIAgentPageContext{
		Workspace: "author",
		ActiveTab: "action-list",
		SelectedAction: &AIAgentSelectedActionRef{
			Phase:       "action",
			ActionIndex: 0,
			StepPath:    []string{"then[0]"},
		},
	})
	if err != nil {
		t.Fatalf("buildMinimizedAIAgentContext(then[0]): %v", err)
	}
	for _, secret := range []string{
		"shop-secret.internal",
		"secret-internal.corp",
		"token=xyz",
		"ACTION_BODY_SECRET",
		"ACTION_HEADER_SECRET",
		"SECRET_REGEX_DO_NOT_LEAK",
		"DEFAULT_SECRET_FALLBACK",
		"SECRET_ASSERT_DO_NOT_LEAK",
		"PARAM_LITERAL_SECRET",
		"CSV_CELL_SECRET",
		"/var/private/users-secret.csv",
	} {
		if strings.Contains(encoded, secret) {
			t.Fatalf("context leaked %q: %s", secret, encoded)
		}
	}
	var ctx1 aiAgentMinimizedContext
	if err := json.Unmarshal([]byte(encoded), &ctx1); err != nil {
		t.Fatalf("unmarshal ctx1: %v", err)
	}
	if ctx1.SelectedAction == nil || ctx1.SelectedAction.MaskedTarget != "https://<host>:8443" || ctx1.SelectedAction.Method != "POST" {
		t.Fatalf("unexpected selected_action: %+v", ctx1.SelectedAction)
	}
	if ctx1.SelectedAction.ActionSpec == nil || ctx1.SelectedAction.ActionSpec.Type != "POST" {
		t.Fatalf("expected POST ActionSpec fallback for http_request, got %+v", ctx1.SelectedAction.ActionSpec)
	}
	if len(ctx1.SelectedAction.Extractors) != 1 || ctx1.SelectedAction.Extractors[0].Name != "sessionToken" {
		t.Fatalf("unexpected extractor summary: %+v", ctx1.SelectedAction.Extractors)
	}
	if len(ctx1.ParameterSummaries) != 1 || ctx1.ParameterSummaries[0].Column != "username" || len(ctx1.DataSourceSummaries) != 1 || len(ctx1.DataSourceSummaries[0].Columns) != 2 {
		t.Fatalf("unexpected param/data source summaries: %+v / %+v", ctx1.ParameterSummaries, ctx1.DataSourceSummaries)
	}
	if len(ctx1.GroupFields) != 0 {
		t.Fatalf("expected GroupFields omitted outside runtime-settings, got %d", len(ctx1.GroupFields))
	}

	// 2. http_sequence child + out-of-bounds safety.
	seqEncoded, err := buildMinimizedAIAgentContext(multiScript, AIAgentPageContext{
		Workspace: "author",
		ActiveTab: "source",
		SelectedAction: &AIAgentSelectedActionRef{
			Phase:       "actions",
			ActionIndex: 1,
			StepPath:    []string{"requests[0]"},
		},
	})
	if err != nil {
		t.Fatalf("buildMinimizedAIAgentContext(requests[0]): %v", err)
	}
	if strings.Contains(seqEncoded, "SEQ_BODY_SECRET") || strings.Contains(seqEncoded, "SECRET_EXPR") || strings.Contains(seqEncoded, "seq-secret.internal") {
		t.Fatalf("sequence child leaked forbidden fields: %s", seqEncoded)
	}
	var ctxSeq aiAgentMinimizedContext
	_ = json.Unmarshal([]byte(seqEncoded), &ctxSeq)
	if ctxSeq.SelectedAction == nil || ctxSeq.SelectedAction.MaskedTarget != "https://<host>:9443" || len(ctxSeq.SelectedAction.Extractors) != 1 || ctxSeq.SelectedAction.Extractors[0].Name != "seqVar" {
		t.Fatalf("unexpected sequence selected_action: %+v", ctxSeq.SelectedAction)
	}

	oobEncoded, err := buildMinimizedAIAgentContext(multiScript, AIAgentPageContext{
		Workspace: "author",
		ActiveTab: "action-list",
		SelectedAction: &AIAgentSelectedActionRef{
			Phase:       "actions",
			ActionIndex: 0,
			StepPath:    []string{"then[99]"},
		},
	})
	if err != nil {
		t.Fatalf("out-of-range StepPath errored: %v", err)
	}
	var ctxOOB aiAgentMinimizedContext
	_ = json.Unmarshal([]byte(oobEncoded), &ctxOOB)
	if ctxOOB.SelectedAction != nil {
		t.Fatalf("expected nil SelectedAction for out-of-range StepPath, got %+v", ctxOOB.SelectedAction)
	}

	// 2b. Invalid StepPath containing an un-scrubbed host/URL must be dropped from page_context.
	badStepEncoded, err := buildMinimizedAIAgentContext(multiScript, AIAgentPageContext{
		Workspace: "author",
		ActiveTab: "action-list",
		SelectedAction: &AIAgentSelectedActionRef{
			Phase:       "actions",
			ActionIndex: 0,
			StepPath:    []string{"https://evil-step.internal/x"},
		},
	})
	if err != nil {
		t.Fatalf("invalid StepPath errored: %v", err)
	}
	if strings.Contains(badStepEncoded, "evil-step.internal") {
		t.Fatalf("invalid StepPath leaked URL into context: %s", badStepEncoded)
	}
	var ctxBadStep aiAgentMinimizedContext
	_ = json.Unmarshal([]byte(badStepEncoded), &ctxBadStep)
	if ctxBadStep.PageContext.SelectedAction != nil || ctxBadStep.SelectedAction != nil {
		t.Fatalf("expected invalid StepPath cleared, got page=%+v sel=%+v", ctxBadStep.PageContext.SelectedAction, ctxBadStep.SelectedAction)
	}

	// 3. Debug context scrubbing & end-to-end strict JSON chat call.
	actionIdx := 0
	passed := false
	debugEncoded, err := buildMinimizedAIAgentContext(multiScript, AIAgentPageContext{
		Workspace: "debug",
		ActiveTab: "action-list",
		DebugContext: &AIAgentDebugContextInput{
			Phase:                "action",
			ActionIndex:          &actionIdx,
			ActionName:           "Step https://10.24.8.9:8443/private?secret=1",
			Success:              &passed,
			StatusCode:           502,
			DurationMS:           412,
			DiagnosisCategory:    "correlation_unresolved",
			DiagnosisSeverity:    "error",
			DiagnosisCause:       "dial tcp corp-db.internal:5432: i/o timeout; lookup auth.internal: no such host; Upstream [2001:db8::1]:8443 https://10.24.8.9:8443/v1/auth?token=BAD_TOKEN returned 502",
			UnresolvedVariables:  []string{"sessionToken", "https://10.24.8.9/secret"},
			SessionOverridePaths: []string{"http.tls.min_version", "config.http.request_timeout_ms", "http.tls.min_version", "evil_raw_secret=123"},
		},
	})
	if err != nil {
		t.Fatalf("buildMinimizedAIAgentContext(debug): %v", err)
	}
	for _, secret := range []string{"10.24.8.9", "BAD_TOKEN", "evil_raw_secret=123", "/private?secret=1", "corp-db.internal", "auth.internal", "2001:db8::1"} {
		if strings.Contains(debugEncoded, secret) {
			t.Fatalf("debug context leaked %q: %s", secret, debugEncoded)
		}
	}
	var ctxDebug aiAgentMinimizedContext
	_ = json.Unmarshal([]byte(debugEncoded), &ctxDebug)
	if ctxDebug.PageContext.DebugContext != nil {
		t.Fatalf("raw PageContext.DebugContext must not be echoed: %+v", ctxDebug.PageContext.DebugContext)
	}
	wantOverrides := []string{"config.http.tls.min_version", "config.http.request_timeout_ms"}
	if ctxDebug.DebugSummary == nil || !slices.Equal(ctxDebug.DebugSummary.SessionOverridePaths, wantOverrides) {
		t.Fatalf("unexpected debug session_override_paths: %+v, want %v", ctxDebug.DebugSummary, wantOverrides)
	}

	// End-to-end HTTP strict decoding verification.
	store := newAIAgentTestStore(t)
	server := newAIAgentTestServer(t, ServerConfig{Store: store})
	t.Setenv("APEXLOAD_AGENT_KEY_MULTI", "multi-key")
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "gpt-4o-mini",
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": "Check the sessionToken extractor regex before replaying.",
				},
			}},
		})
	}))
	defer stub.Close()
	updateTestAIAgentSystemSettings(t, server, AIAgentSettings{
		Enabled:      true,
		Provider:     aiAgentProviderOpenAICompatible,
		BaseURL:      stub.URL + "/v1",
		Model:        "gpt-4o-mini",
		APIKeyEnvVar: "APEXLOAD_AGENT_KEY_MULTI",
	})

	reqPayload, _ := json.Marshal(AIAgentChatRequest{
		Message: "Why did Child Login fail?",
		Script:  multiScript,
		PageContext: AIAgentPageContext{
			Workspace: "debug",
			ActiveTab: "action-list",
			SelectedAction: &AIAgentSelectedActionRef{
				Phase:       "action",
				ActionIndex: 0,
				StepPath:    []string{"then[0]"},
			},
			DebugContext: &AIAgentDebugContextInput{
				Phase:                "action",
				ActionIndex:          &actionIdx,
				Success:              &passed,
				StatusCode:           502,
				DiagnosisCategory:    "http_5xx",
				SessionOverridePaths: []string{"http.tls.min_version"},
			},
		},
	})
	chatReq := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", bytes.NewReader(reqPayload))
	chatReq.Header.Set("Content-Type", "application/json")
	chatResp := httptest.NewRecorder()
	server.mux.ServeHTTP(chatResp, chatReq)
	if chatResp.Code != http.StatusOK {
		t.Fatalf("multi-surface chat HTTP %d: %s", chatResp.Code, chatResp.Body.String())
	}

	// 4. Adversarial bypass checks for Findings 1-9:
	// - non-numeric ports / protocol-relative / userinfo in maskAuthorityOnly & maskURLForAIAgent
	// - malformed {{...}} templates carrying secret hosts/paths
	// - URL/IP in PageContext identifier fields, SelectedFieldPath, ScriptName, Action.Type/Method, ValidationWarnings
	// - unbracketed IPv6, single-label host:port, SRV lookup, English "Lookup user profile" preservation
	// - DataFormatting options & ExternalMetrics labels/names/format redaction
	// - Case-variant ActionSpec ("post", "SELECT", "HTTP_SEQUENCE") and control branches (else, case, parallel, init/teardown)
	rawQUIC := &dsl.HTTPQUICConfig{}
	_ = json.Unmarshal([]byte(`{"handshake_timeout_ms":2500,"bad is not a script setting.quic_key_secret.internal":"https://quic-secret.internal/admin"}`), rawQUIC)
	hardenedScript := &dsl.Script{
		Name:     "Checkout https://name-secret.internal:8443/app",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: "{{env.SCHEME}}://scheme-secret.internal/v1/admin",
			HTTP: dsl.HTTPConfig{
				Version:   "3",
				UserAgent: "CustomAgent https://http-ua-secret.internal/v1",
				QUIC:      rawQUIC,
				Auth: dsl.AuthConfig{
					Hosts: []string{"*.authhost-secret.internal", "10.24.8.9:8080/v1/admin"},
				},
			},
			WebRuntime: dsl.WebRuntimeConfig{
				SourceIPs: []string{"10.24.55.10/24", "https://sourceip-secret.internal/admin?u=alice"},
				NetworkProfiles: []dsl.NetworkProfileWeight{
					{Name: "Profile https://netprof-secret.internal/wan", Weight: 1},
				},
				DataFormatting: dsl.DataFormattingConfig{
					Chain: []dsl.DFETransform{{
						Type:    "json",
						Options: map[string]string{"endpoint": "https://dfe-secret.internal/api"},
					}},
				},
			},
			Browser: dsl.BrowserConfig{
				Timezone: "bad\\\"SecretCorp_TZ",
				Session: &dsl.BrowserSessionConfig{
					Identities: []dsl.BrowserIdentity{
						{Username: "observer@identity-secret.internal", Password: "p1"},
						{Username: "observer@identity-secret.internal", Password: "p2"},
					},
				},
			},
			BrowserEmulation: &dsl.BrowserEmulationConfig{
				Mode:            "custom",
				CustomUserAgent: "BrowserEmu https://emu-ua-secret.internal/v1",
			},
			Results: dsl.ResultsConfig{
				CSVExports: []dsl.CSVExport{{
					ID:         "exp1",
					FileName:   "out.csv",
					ActionName: "Step https://csv-action-secret.internal/v1",
					Columns: []dsl.CSVExportColumn{{
						Name:         "col1",
						DefaultValue: ptrString("https://csv-def-secret.internal/v1"),
					}},
				}},
			},
			JavaVuser: dsl.JavaVuserConfig{
				AdditionalVMParameters: []string{"-Dsecret.url=https://vm-prop-secret.internal", "-agentlib:https://vm-arg-secret.internal"},
			},
			Kafka: dsl.KafkaConfig{
				Brokers: []string{"{{var.a}} 10.24.55.99:9092 }}", "{{kafka-secret.internal:9092}}"},
			},
			Observability: dsl.ObservabilityConfig{
				ExternalMetrics: []dsl.ExternalMetricConfig{
					{
						Name:       "Prom https://metric-name-secret.internal/m",
						MetricName: "req_https://10.9.8.7/x",
						URL:        "//prom-proto-rel.internal:9090/metrics",
						Format:     "https://format-secret.internal/fmt",
						Labels:     map[string]string{"env_token": "LABEL_SECRET_VAL"},
					},
					{
						Name:   "Valid Prom",
						URL:    "https://prom-valid.internal:9090/metrics",
						Format: "openmetrics-v1",
					},
				},
			},
		},
		Init: []dsl.Action{{
			Name:   "Init DB",
			Type:   "SELECT",
			Target: "db.internal:5432/prod_db",
		}},
		Actions: []dsl.Action{
			{
				Name:   "Case post",
				Type:   "post",
				Target: "user:secretpass@cred-target.internal",
			},
			{
				Name:   "SecretActionHTTP3",
				Type:   "http_request",
				Target: "http://action-http3-secret.internal/plain",
			},
			{
				Name: "Switch Block",
				Type: "control_switch",
				Control: &dsl.ControlFlow{
					Cases: []dsl.SwitchCase{{
						Steps: []dsl.Action{{Name: "Lookup user profile", Type: "http_request", Method: "POST", Target: "text:Admin Secret Payload"}},
					}},
					Default: []dsl.Action{{Name: "Default Step", Type: "HTTP_SEQUENCE"}},
				},
			},
		},
		Teardown: []dsl.Action{{
			Name:   "Close",
			Type:   "FTP_COMMAND",
			Target: "{{env.HOST}} https://tpl-secret.internal:8443/private }}",
		}},
	}
	hardenedCtxJSON, err := buildMinimizedAIAgentContext(hardenedScript, AIAgentPageContext{
		Workspace:         "debug",
		ActiveTab:         "action-list",
		ActiveGroup:       "https://group-secret.internal/x",
		SelectedFieldPath: "10.24.8.9:8443",
		SelectedAction:    &AIAgentSelectedActionRef{Phase: "actions", ActionIndex: 2, StepPath: []string{"cases[0].steps[0]"}},
		DebugContext: &AIAgentDebugContextInput{
			Phase:             "teardown",
			ActionName:        "Lookup user profile",
			DiagnosisCategory: "corp-db.internal:5432",
			DiagnosisCause:    "dial tcp postgres:5432; host=10.24.8.9 upstream=10.24.8.9:8443/v1/auth?token=BAD_PATH [10.24.8.9:8443]. 10.24.8.9/24 fe80::1%eth0 lookup _grpc._tcp.internal.corp: no such host; Account lookup failed",
		},
	})
	if err != nil {
		t.Fatalf("buildMinimizedAIAgentContext(hardened): %v", err)
	}
	for _, secret := range []string{
		"quic-secret.internal",
		"quic_key_secret.internal",
		"name-secret.internal",
		"scheme-secret.internal",
		"http-ua-secret.internal",
		"emu-ua-secret.internal",
		"netprof-secret.internal",
		"csv-action-secret.internal",
		"csv-def-secret.internal",
		"vm-prop-secret.internal",
		"vm-arg-secret.internal",
		"sourceip-secret.internal",
		"10.24.55.10",
		"authhost-secret.internal",
		"SecretCorp_TZ",
		"secretpass",
		"cred-target.internal",
		"SecretActionHTTP3",
		"action-http3-secret.internal",
		"dfe-secret.internal",
		"identity-secret.internal",
		"10.24.55.99",
		"kafka-secret.internal",
		"metric-name-secret.internal",
		"format-secret.internal",
		"prom-valid.internal",
		"10.9.8.7",
		"prom-proto-rel.internal",
		"LABEL_SECRET_VAL",
		"db.internal",
		"prod_db",
		"Admin Secret Payload",
		"tpl-secret.internal",
		"group-secret.internal",
		"10.24.8.9",
		"BAD_PATH",
		"/v1/auth",
		"fe80::1%eth0",
		"corp-db.internal",
		"postgres:5432",
		"_grpc._tcp.internal.corp",
	} {
		if strings.Contains(hardenedCtxJSON, secret) {
			t.Fatalf("hardened context leaked %q: %s", secret, hardenedCtxJSON)
		}
	}
	if !strings.Contains(hardenedCtxJSON, "Lookup user profile") || !strings.Contains(hardenedCtxJSON, "Account lookup failed") {
		t.Fatalf("expected English lookup phrases preserved cleanly: %s", hardenedCtxJSON)
	}
	var ctxHard aiAgentMinimizedContext
	_ = json.Unmarshal([]byte(hardenedCtxJSON), &ctxHard)
	if ctxHard.Config.Observability.ExternalMetrics[0].URL != "//<host>:9090" {
		t.Fatalf("expected protocol-relative URL masked to //<host>:9090, got %q", ctxHard.Config.Observability.ExternalMetrics[0].URL)
	}
	if ctxHard.Config.Observability.ExternalMetrics[0].Format != "" {
		t.Fatalf("expected unsafe ExternalMetrics Format cleared, got %q", ctxHard.Config.Observability.ExternalMetrics[0].Format)
	}
	if ctxHard.Config.Observability.ExternalMetrics[1].Format != "openmetrics-v1" {
		t.Fatalf("expected safe ExternalMetrics Format preserved, got %q", ctxHard.Config.Observability.ExternalMetrics[1].Format)
	}
	if len(ctxHard.ValidationWarnings) == 0 || !strings.Contains(strings.Join(ctxHard.ValidationWarnings, "\n"), "config.http.quic.<unsupported>") {
		t.Fatalf("expected sanitized QUIC config warning, got %v", ctxHard.ValidationWarnings)
	}
	if !strings.Contains(strings.Join(ctxHard.ValidationWarnings, "\n"), "source_ips[0]") {
		t.Fatalf("expected index [0] preserved in config validation warning, got %v", ctxHard.ValidationWarnings)
	}
	if ctxHard.Config.Observability.ExternalMetrics[0].Labels["env_token"] != aiAgentPresentHeaderSentinel {
		t.Fatalf("expected metric label redacted, got %+v", ctxHard.Config.Observability.ExternalMetrics[0].Labels)
	}
	if ctxHard.Config.WebRuntime.DataFormatting.Chain[0].Options["endpoint"] != aiAgentPresentHeaderSentinel {
		t.Fatalf("expected DFE option redacted, got %+v", ctxHard.Config.WebRuntime.DataFormatting.Chain[0].Options)
	}
	if ctxHard.SelectedAction == nil || ctxHard.SelectedAction.ActionSpec == nil || ctxHard.SelectedAction.ActionSpec.Type != "POST" {
		t.Fatalf("expected switch case child resolved with POST spec, got %+v", ctxHard.SelectedAction)
	}
	// Case-variant direct spec lookup checks (Finding 6 & Finding 9).
	initCtxJSON, err := buildMinimizedAIAgentContext(hardenedScript, AIAgentPageContext{
		ActiveTab:      "action-list",
		SelectedAction: &AIAgentSelectedActionRef{Phase: "init", ActionIndex: 0},
	})
	if err != nil {
		t.Fatalf("init context failed: %v", err)
	}
	var ctxInit aiAgentMinimizedContext
	_ = json.Unmarshal([]byte(initCtxJSON), &ctxInit)
	if ctxInit.SelectedAction == nil || ctxInit.SelectedAction.ActionSpec == nil {
		t.Fatalf("expected uppercase SELECT spec resolved, got %+v", ctxInit.SelectedAction)
	}
	childTyped := buildSequenceChildActionContext("actions", 0, []string{"requests[0]"}, map[string]any{
		"type":       "https://bad-type.internal/v1",
		"extractors": []dsl.Extractor{{Source: "body", Type: "jsonpath"}},
		"assertions": []dsl.Assertion{{Source: "body"}},
	})
	if childTyped == nil || strings.Contains(childTyped.Type, "bad-type.internal") || len(childTyped.Extractors) != 1 || childTyped.AssertionCount != 1 {
		t.Fatalf("unexpected typed sequence child context: %+v", childTyped)
	}
	escapedWarn := sanitizeValidationWarningText(`config.browser.timezone "bad\"SecretCorp_TZ_Tail" is not a valid IANA timezone`)
	if strings.Contains(escapedWarn, "SecretCorp_TZ_Tail") || !strings.Contains(escapedWarn, `"<host>"`) {
		t.Fatalf("escaped quote warning leaked or malformed: %q", escapedWarn)
	}
	enumWarn := sanitizeValidationWarningText(`config.http.version "auto+h3" is supported; "bad\"secret.internal" is invalid`)
	if strings.Contains(enumWarn, "secret.internal") || !strings.Contains(enumWarn, `"auto+h3"`) {
		t.Fatalf("expected enum hint preserved and escaped secret redacted: %q", enumWarn)
	}
	round3Scrub := sanitizeFreeTextForAIAgent(
		"[10.24.8.9]/v1 [10.24.8.9:8443]/v1 [::ffff:10.24.8.9]/v1 [corp.internal]/v1 Calling backend:8080/v1/admin?token=xyz `10.24.8.9` `corp-db.internal` {{10.24.8.9}} {{kafka-secret.internal:9092}} {{ env.SCHEME }}://spaced-tpl-secret.internal/v1/admin",
		240,
	)
	for _, secret := range []string{"10.24.8.9", "corp.internal", "backend", "xyz", "corp-db.internal", "kafka-secret.internal", "spaced-tpl-secret.internal"} {
		if strings.Contains(round3Scrub, secret) {
			t.Fatalf("round-3 scrub leaked %q in %q", secret, round3Scrub)
		}
	}
	if !strings.Contains(round3Scrub, "{{<host>:9092}}") || !strings.Contains(round3Scrub, "<host>:8080") {
		t.Fatalf("expected ports preserved beside <host> in round-3 scrub: %q", round3Scrub)
	}
	if safeTpl := sanitizeFreeTextForAIAgent("{{env.HOST}} {{var.token}} [corp-db.internal:5432] /api/v1/users/secret?token=xyz secret-path.internal/api", 240); !strings.Contains(safeTpl, "{{env.HOST}}") || strings.Contains(safeTpl, "corp-db.internal") || strings.Contains(safeTpl, "/users/secret") || strings.Contains(safeTpl, "secret-path.internal") {
		t.Fatalf("unexpected template/path scrub result: %q", safeTpl)
	}

	// Round-4 regressions: non-scheme URL prefixes, &/# separators, unbalanced braces, 2001:db8:::,
	// soap_request/java_http_request fallback, JavaHTTP/path config sanitization, and branch StepPaths.
	round4Scrub := sanitizeFreeTextForAIAgent(
		"-Dhttps://vm-arg-secret.internal/v1/admin?token=xyz -https://dash.internal/a {scheme}://brace.internal/b ${scheme}://dollar.internal/c ://noscheme.internal/d {{a}b}}://nested.internal/e",
		240,
	)
	for _, secret := range []string{"vm-arg-secret.internal", "dash.internal", "brace.internal", "dollar.internal", "noscheme.internal", "nested.internal", "token=xyz"} {
		if strings.Contains(round4Scrub, secret) {
			t.Fatalf("round-4 URL scrub leaked %q in %q", secret, round4Scrub)
		}
	}
	round4Tokens := sanitizeFreeTextForAIAgent(
		"host=10.24.8.9&port=8443 upstream=corp-db.internal&region=east 10.24.8.9#frag corp-db.internal#frag {{10.24.8.9} {corp-db.internal}} 2001:db8:::",
		240,
	)
	for _, secret := range []string{"10.24.8.9", "corp-db.internal", "2001:db8"} {
		if strings.Contains(round4Tokens, secret) {
			t.Fatalf("round-4 separator/brace/IPv6 scrub leaked %q in %q", secret, round4Tokens)
		}
	}
	if spec := summarizeActionSpecForAIAgent("soap_request", ""); spec == nil || spec.Type != "POST" {
		t.Fatalf("expected soap_request fallback to POST spec, got %+v", spec)
	}
	if spec := summarizeActionSpecForAIAgent("java_http_request", "PUT"); spec == nil || spec.Type != "PUT" {
		t.Fatalf("expected java_http_request fallback to PUT spec, got %+v", spec)
	}
	pathScript := &dsl.Script{
		Name:     "PathConfigTest",
		Protocol: "java_http",
		Config: dsl.ScriptConfig{
			HTTP: dsl.HTTPConfig{
				TLS: dsl.TLSConfig{
					ClientCertFile: "/etc/secret/client.crt",
					ClientKeyFile:  "/etc/secret/client.key",
					CACertFile:     "/etc/secret/ca.crt",
				},
			},
			GRPC: dsl.GRPCConfig{ProtoFiles: []string{"/opt/secret/proto/auth.proto"}},
			Network: dsl.NetworkConfig{
				BaseDN: "dc=secretcorp,dc=internal",
			},
			JavaHTTP: dsl.JavaHTTPConfig{
				ObjectSchema:    "com.secret https://schema-secret.internal/v1",
				RequestMapping:  map[string]string{"req": "https://reqmap-secret.internal/v1"},
				ResponseMapping: map[string]string{"tok": `token=([^;\r\n]+)`},
			},
			JavaVuser: dsl.JavaVuserConfig{
				RunnerCommand:            "/opt/runner/secret-cmd",
				HarnessJar:               "/opt/runner/secret-harness.jar",
				Classpath:                []string{"/opt/secret/lib/app.jar"},
				WorkDir:                  "/var/lib/secret-work",
				JDKHome:                  "/opt/secret-jdk",
				AdditionalVMParameters: []string{"-Dhttps://vm-prop-secret.internal/v1=val", "-Dhttps://vm-arg-secret.internal/v1"},
			},
			Browser: dsl.BrowserConfig{
				HARArtifactDir: "/var/har/secret-dir",
				ClientCertificates: []dsl.BrowserClientCertificate{{
					Origin:   "https://cert.internal",
					CertPath: "/etc/secret/b.crt",
					KeyPath:  "/etc/secret/b.key",
					PfxPath:  "/etc/secret/b.pfx",
				}},
			},
			Kafka: dsl.KafkaConfig{
				TLS: &dsl.KafkaTLSConfig{
					ClientCertFile: "/etc/secret/kafka.crt",
					ClientKeyFile:  "/etc/secret/kafka.key",
					CACertFile:     "/etc/secret/kafka-ca.crt",
				},
			},
			Results: dsl.ResultsConfig{
				PropertyAnalytics: []dsl.PropertyAnalytics{{
					Name:       "prop https://pa-secret.internal",
					Extraction: "regex_https://pa-ext-secret.internal",
					Values:     []string{"val_10.24.8.9"},
				}},
				CSVExports: []dsl.CSVExport{{
					ID:         "csv_10.24.8.9",
					FileName:   "/tmp/secret-export/out.csv",
					ActionName: "Step https://csv-step.internal",
					Columns: []dsl.CSVExportColumn{{
						Name:       "col_10.24.8.9",
						Extraction: "ext_https://csv-ext.internal",
						Metric:     "met_10.24.8.9",
					}},
				}},
			},
		},
		Actions: []dsl.Action{
			{
				Name: "IfBlock",
				Type: "control_if",
				Control: &dsl.ControlFlow{
					Else: []dsl.Action{{Name: "ElseStep", Type: "GET", Target: "https://else.internal/e"}},
				},
			},
			{
				Name: "SwitchBlock",
				Type: "control_switch",
				Control: &dsl.ControlFlow{
					Cases:   []dsl.SwitchCase{{Steps: []dsl.Action{{Name: "CaseStep", Type: "GET", Target: "https://case.internal/c"}}}},
					Default: []dsl.Action{{Name: "DefaultStep", Type: "POST", Target: "https://def.internal/d"}},
				},
			},
			{
				Name: "ParallelBlock",
				Type: "control_parallel",
				Control: &dsl.ControlFlow{
					Branches: []dsl.ParallelBranch{{Steps: []dsl.Action{{Name: "BranchStep", Type: "GET", Target: "https://branch.internal/b"}}}},
				},
			},
		},
	}
	pathEncoded, err := buildMinimizedAIAgentContext(pathScript, AIAgentPageContext{})
	if err != nil {
		t.Fatalf("buildMinimizedAIAgentContext(pathScript): %v", err)
	}
	for _, secret := range []string{
		"/etc/secret",
		"/opt/secret",
		"/opt/runner",
		"/var/lib/secret-work",
		"/opt/secret-jdk",
		"/var/har/secret-dir",
		"/tmp/secret-export",
		"secretcorp",
		"schema-secret.internal",
		"reqmap-secret.internal",
		"vm-prop-secret.internal",
		"vm-arg-secret.internal",
		"pa-secret.internal",
		"pa-ext-secret.internal",
		"csv-step.internal",
		"csv-ext.internal",
		"10.24.8.9",
		`token=([^;`,
	} {
		if strings.Contains(pathEncoded, secret) {
			t.Fatalf("path config context leaked %q: %s", secret, pathEncoded)
		}
	}
	for _, tc := range []struct {
		actionIdx int
		stepPath  []string
		wantName  string
	}{
		{0, []string{"else[0]"}, "ElseStep"},
		{1, []string{"case[0][0]"}, "CaseStep"},
		{1, []string{"default[0]"}, "DefaultStep"},
		{2, []string{"branches[0].steps[0]"}, "BranchStep"},
	} {
		branchJSON, branchErr := buildMinimizedAIAgentContext(pathScript, AIAgentPageContext{
			ActiveTab: "action-list",
			SelectedAction: &AIAgentSelectedActionRef{
				Phase:       "actions",
				ActionIndex: tc.actionIdx,
				StepPath:    tc.stepPath,
			},
		})
		if branchErr != nil {
			t.Fatalf("resolve %v failed: %v", tc.stepPath, branchErr)
		}
		var ctxBranch aiAgentMinimizedContext
		_ = json.Unmarshal([]byte(branchJSON), &ctxBranch)
		if ctxBranch.SelectedAction == nil || ctxBranch.SelectedAction.Name != tc.wantName {
			t.Fatalf("resolve %v: got %+v, want Name=%q", tc.stepPath, ctxBranch.SelectedAction, tc.wantName)
		}
	}

	// Round-5 regressions: context-aware & query tails, JMS TLS & JVM flags, Windows/relative CSV paths,
	// non-hostname prefix bypasses, placeholder adjacency/scheme dots/IPv6 >5-digit ports, and SOAP unquoted templates.
	round5Scrub := sanitizeFreeTextForAIAgent(
		"-Dhttps://vm-arg-secret.internal/v1/admin?token=xyz&api_key=SECRET123 "+
			"10.24.8.9:8443/v1/auth?token=BAD_TOKEN&code=LEAKED_CODE "+
			"{scheme}://brace.internal/b?token=x&code=LEAKED "+
			"://noscheme.internal/d?token=x&code=LEAKED "+
			"corp-db.internal/v1/auth?token=x&code=LEAKED "+
			"/api/v1/users?token=x&code=LEAKED "+
			"mime=text/plain&host=corp-db.internal "+
			"config.10.24.8.9/v1/admin?token=xyz actions[0].10.24.8.9 script.secret-corp.internal/api "+
			"secret.internal[2001:db8::1] secret.internal{{env.SCHEME}}://evil.internal/v1 secret.internal\x00APEX_HOST\x00 "+
			"secret.internalhttps://10.24.8.9/v1 my-app.internal+http://10.24.8.9/v1 "+
			"[2001:db8::1]:123456/secret/path?token=xyz val_10.24.8.9/v1/admin?token=xyz "+
			"v1/endpoint?host=corp-db.internal&region=east foo?bar=1&host=corp-db.internal&region=east "+
			"api/v1/users?token=SECRET123 url=api/v1/secret?host=corp-db.internal&region=east "+
			"api.prod.internal:65536/v1/admin?token=xyz corp-db.internal:99999 corp-db.internal:0 "+
			"{{corp-db.internal}}/v1/secret [2001:db8::1]secret.internal[2001:db8::2] "+
			"[2001:db8::1]corp-db.internal{{env.SCHEME}}://evil.internal/v1 HTTP/1.1 exit_code:0 "+
			"user:secretpass@[2001:db8::1] user:secretpass@[2001:db8::1]:8443/v1/auth?token=xyz "+
			"proxy=alice:secretpass@[2001:db8::1]:8443 user:secretpass@{{env.SCHEME}}://evil.internal/v1 "+
			"[localhost]/v1/secret dial [db-prod]/v1/secret [corp.internal]/v1 [10.24.8.9]/v1 "+
			"{{[2001:db8::1]}}/v1/secret {[2001:db8::1]}/v1/secret {{[2001:db8::1]}}:99999/v1/secret",
		2048,
	)
	for _, secret := range []string{
		"vm-arg-secret.internal",
		"SECRET123",
		"10.24.8.9",
		"BAD_TOKEN",
		"LEAKED_CODE",
		"LEAKED",
		"brace.internal",
		"noscheme.internal",
		"corp-db.internal",
		"api.prod.internal",
		"65536",
		"99999",
		"/api/v1/users",
		"api/v1/secret",
		"v1/endpoint",
		"secret-corp.internal",
		"secret.internal",
		"evil.internal",
		"2001:db8::1",
		"2001:db8::2",
		"/secret/path",
		"/v1/admin",
		"/v1/secret",
		"token=xyz",
		"secretpass",
		"alice:",
		"localhost",
		"db-prod",
		"corp.internal",
		"\x00",
	} {
		if strings.Contains(round5Scrub, secret) {
			t.Fatalf("round-5 scrub leaked %q in %q", secret, round5Scrub)
		}
	}
	if !strings.Contains(round5Scrub, "[<host>]") || !strings.Contains(round5Scrub, "mime=text/plain&host=<host>") || !strings.Contains(round5Scrub, "HTTP/1.1") || !strings.Contains(round5Scrub, "exit_code:0") {
		t.Fatalf("expected bracketed host sentinel, non-query key=val, protocol tokens, and exit_code:0 preserved: %q", round5Scrub)
	}
	if got := maskURLForAIAgent("secret.internal://api"); got != "<host>" {
		t.Fatalf("expected dotted scheme masked to <host>, got %q", got)
	}
	if got := maskURLForAIAgent("secret.internal://"); got != "<host>" {
		t.Fatalf("expected empty dotted scheme URL masked to <host>, got %q", got)
	}
	round5Script := &dsl.Script{
		Name:     "Round5Config",
		Protocol: "jms",
		Config: dsl.ScriptConfig{
			JMS: dsl.JMSConfig{
				Provider:    "solace",
				MessageVPN:  "vpn-https://jms-vpn.internal",
				Destination: "queue/orders.10.24.8.9/https://jms-dest.internal/q",
				TLS: &dsl.JMSTLSConfig{
					CACertSecret:  "https://ca-secret.internal/ca.pem",
					TrustStoreRef: "/etc/secret/solace/truststore.jks",
				},
			},
			JavaVuser: dsl.JavaVuserConfig{
				AdditionalVMParameters: []string{
					"-dmy.prop=SECRET_LOWER_VAL",
					"-javaagent:/opt/secret/agent.jar",
					"-Xloggc:/var/log/secret/gc.log",
					"-javaagent:lib/secret.jar=token=SECRET_AGENT",
					"-XX:+UseG1GC",
				},
			},
			Kafka: dsl.KafkaConfig{
				Topic:      "topic-https://kafka-topic.internal",
				Schema:     `{"$id":"https://schema-id-secret.internal/v1/order.avsc","type":"record"}`,
				OAuthScope: "https://oauth-scope-secret.internal/.default",
				OAuth: &dsl.KafkaOAuthConfig{
					Mode:     "client_credentials",
					TokenURL: "https://idp.internal/token",
					ClientID: "kafka-app",
					Scope:    "api://corp-kafka-app.internal/.default",
				},
			},
			EventHubs: dsl.EventHubsConfig{
				EventHub:      "hub-https://eh-secret.internal",
				ConsumerGroup: "cg-10.24.8.9",
				PartitionKey:  "pk-https://pk-secret.internal",
				PartitionID:   "pid-corp.internal",
			},
			WebSocket: dsl.WebSocketConfig{
				Subprotocol: "subproto-https://ws-proto.internal",
			},
			NativeServices: &dsl.NativeServicesConfig{
				LiveTables: []dsl.NativeLiveTableRequirement{{
					Alias:      "tbl_10.24.8.9",
					Operations: []string{"read"},
				}},
			},
			RunLogic: dsl.RunLogicConfig{
				Blocks: []dsl.RunLogicBlock{{
					Name:     "Block https://runlogic-secret.internal",
					Children: []dsl.RunLogicChild{{Action: "Act_10.24.8.9"}},
				}},
			},
			Results: dsl.ResultsConfig{
				CSVExports: []dsl.CSVExport{
					{ID: "win", FileName: `C:\secret-export\out.csv`},
					{ID: "rel", FileName: `secret-dir/out.csv`},
					{ID: "ok", FileName: `orders.csv`},
				},
			},
		},
	}
	round5CtxJSON, err := buildMinimizedAIAgentContext(round5Script, AIAgentPageContext{})
	if err != nil {
		t.Fatalf("buildMinimizedAIAgentContext(round5Script): %v", err)
	}
	for _, secret := range []string{
		"ca-secret.internal",
		"/etc/secret/solace/truststore.jks",
		"jms-vpn.internal",
		"jms-dest.internal",
		"SECRET_LOWER_VAL",
		"/opt/secret/agent.jar",
		"/var/log/secret/gc.log",
		"lib/secret.jar",
		"SECRET_AGENT",
		"secret-export",
		"secret-dir",
		"kafka-topic.internal",
		"schema-id-secret.internal",
		"oauth-scope-secret.internal",
		"corp-kafka-app.internal",
		"eh-secret.internal",
		"pk-secret.internal",
		"pid-corp.internal",
		"ws-proto.internal",
		"runlogic-secret.internal",
		"10.24.8.9",
	} {
		if strings.Contains(round5CtxJSON, secret) {
			t.Fatalf("round-5 config context leaked %q: %s", secret, round5CtxJSON)
		}
	}
	if !strings.Contains(round5CtxJSON, "-XX:+UseG1GC") || !strings.Contains(round5CtxJSON, `"orders.csv"`) {
		t.Fatalf("expected safe JVM GC flag and plain export filename kept: %s", round5CtxJSON)
	}
	soapScript := &dsl.Script{
		Name:     "Round6SOAP",
		Protocol: "soap",
		Config: dsl.ScriptConfig{
			SOAP: dsl.SOAPConfig{
				Version: "1.1",
				WSSecurity: &dsl.SOAPWSSecurityConfig{
					UsernameToken: &dsl.SOAPUsernameTokenConfig{
						Username: "{{corp\nsecret_user}}",
						Password: "{{corp_secret_pass}}",
					},
				},
			},
		},
		Actions: []dsl.Action{{
			Name:   "GetOrder",
			Type:   "soap_request",
			Target: "https://soap.internal/service",
		}},
	}
	soapCtxJSON, soapErr := buildMinimizedAIAgentContext(soapScript, AIAgentPageContext{})
	if soapErr != nil {
		t.Fatalf("buildMinimizedAIAgentContext(soapScript): %v", soapErr)
	}
	for _, secret := range []string{"secret_user", "corp_secret_pass", "corp"} {
		if strings.Contains(soapCtxJSON, secret) {
			t.Fatalf("soap validation warning leaked %q: %s", secret, soapCtxJSON)
		}
	}
	var ctxSoap aiAgentMinimizedContext
	_ = json.Unmarshal([]byte(soapCtxJSON), &ctxSoap)
	if !strings.Contains(strings.Join(ctxSoap.ValidationWarnings, "\n"), "template {{<redacted>}} is not resolved") {
		t.Fatalf("expected redacted unresolved template warning in soap context: %v", ctxSoap.ValidationWarnings)
	}
	passWarn := sanitizeValidationWarningText("config.soap.ws_security.username_token.password: template {{corp\nsecret_pass}} is not resolved here and would be sent literally; use a literal value or a {{secret.NAME}} reference")
	if strings.Contains(passWarn, "secret_pass") || strings.Contains(passWarn, "corp") || !strings.Contains(passWarn, "template {{<redacted>}} is not resolved") {
		t.Fatalf("expected soap password template warning redacted, got %q", passWarn)
	}

	retryOrig := []string{"https://retry-secret.internal/v1?k=SECRET"}
	round7Script := &dsl.Script{
		Name:     "Round7Config",
		Protocol: "sap_gui",
		Config: dsl.ScriptConfig{
			SAPGUI: dsl.SAPGUIConfig{
				Client:   "https://sap-secret.internal:8443/corp?token=XYZ",
				Language: "10.24.8.9",
			},
			HTTP: dsl.HTTPConfig{
				Version: "https://http-secret.internal/v1",
				DefaultHeaderList: dsl.HeaderList{
					{Name: "X-https://hdrname-secret.internal", Value: "secret-val"},
				},
			},
			JavaHTTP: dsl.JavaHTTPConfig{
				ExtractorType: "https://ext-secret.internal/v1",
			},
			JavaVuser: dsl.JavaVuserConfig{
				ParamLeftBrace:  "{10.24.8.9}",
				ParamRightBrace: "10.24.8.9",
			},
			ErrorHandling: dsl.ErrorHandlingConfig{
				RetryOn: retryOrig,
			},
			Log: dsl.LogConfig{
				ExtendedOptions: []string{"https://logopt-secret.internal"},
			},
			RunLogic: dsl.RunLogicConfig{
				Blocks: []dsl.RunLogicBlock{{
					Mode:     "https://mode-secret.internal",
					Children: []dsl.RunLogicChild{{Action: "Act1"}},
				}},
			},
			Kafka: dsl.KafkaConfig{
				Properties: map[string]string{
					"https://broker-secret.internal:9092": "secret-val",
				},
			},
			Appium: dsl.AppiumConfig{
				Capabilities: map[string]any{
					"https://cap-secret.internal": "cap-val",
				},
			},
		},
	}
	round7CtxJSON, round7Err := buildMinimizedAIAgentContext(round7Script, AIAgentPageContext{})
	if round7Err != nil {
		t.Fatalf("buildMinimizedAIAgentContext(round7Script): %v", round7Err)
	}
	for _, secret := range []string{
		"sap-secret.internal",
		"token=XYZ",
		"10.24.8.9",
		"http-secret.internal",
		"hdrname-secret.internal",
		"ext-secret.internal",
		"retry-secret.internal",
		"logopt-secret.internal",
		"mode-secret.internal",
		"broker-secret.internal:9092",
		"cap-secret.internal",
	} {
		if strings.Contains(round7CtxJSON, secret) {
			t.Fatalf("round-7 config context leaked %q: %s", secret, round7CtxJSON)
		}
	}
	if retryOrig[0] != "https://retry-secret.internal/v1?k=SECRET" {
		t.Fatalf("expected caller RetryOn slice unmutated, got %v", retryOrig)
	}
	var ctxRound7 aiAgentMinimizedContext
	_ = json.Unmarshal([]byte(round7CtxJSON), &ctxRound7)
	if _, ok := ctxRound7.Config.Kafka.Properties["https://<host>"]; !ok {
		t.Fatalf("expected clean masked Kafka map key without double <host>, got %+v", ctxRound7.Config.Kafka.Properties)
	}
	if _, ok := ctxRound7.Config.Appium.Capabilities["https://<host>"]; !ok {
		t.Fatalf("expected clean masked Appium capability key without double <host>, got %+v", ctxRound7.Config.Appium.Capabilities)
	}

	// Round-8 regressions: <host>-prefixed residual strings + truncation, map-key double-scrub,
	// = inside userinfo passwords, userinfo before brace-IPv6/single-label hosts, and brace-closed non-IPv6 bracket authorities.
	round8Scrub := sanitizeFreeTextForAIAgent(
		"alice:dGVzdA==@[2001:db8::1]:8443 proxy=alice:dGVzdA==@[2001:db8::1]:8443 "+
			"alice:sec=ret@{{env.SCHEME}}://evil.internal/v1 alice:dGVzdA==@corp.internal "+
			"user:secretpass@{{[2001:db8::1]}}/v1/secret user:secretpass@{{[2001:db8::1]}} "+
			"dial user:secretpass@db-prod user:secretpass@db-prod "+
			"{{[corp.internal]}}:8443/v1/secret {{[localhost]}}/v1/secret {[localhost]}/v1/secret dial {[db-prod]}/v1/secret",
		2048,
	)
	for _, secret := range []string{
		"alice:",
		"dGVzdA",
		"sec=ret",
		"user:",
		"secretpass",
		"2001:db8::1",
		"evil.internal",
		"corp.internal",
		"db-prod",
		"localhost",
		"/v1/secret",
	} {
		if strings.Contains(round8Scrub, secret) {
			t.Fatalf("round-8 scrub leaked %q in %q", secret, round8Scrub)
		}
	}
	if !strings.Contains(round8Scrub, "proxy=<host>:8443") || !strings.Contains(round8Scrub, "[<host>]:8443") {
		t.Fatalf("expected safe key= and bracketed port preserved in round-8 scrub: %q", round8Scrub)
	}
	round8ConfigScript := &dsl.Script{
		Name:     "Round8Config",
		Protocol: "sap_gui",
		Config: dsl.ScriptConfig{
			SAPGUI: dsl.SAPGUIConfig{
				Client: "<host> https://secret-corp.internal:8443/v1/admin?token=LEAK",
			},
			HTTP: dsl.HTTPConfig{
				DefaultHeaderList: dsl.HeaderList{
					{Name: "X-<host>-https://hdr-secret.internal/v1?k=SECRET", Value: "v"},
				},
			},
			ErrorHandling: dsl.ErrorHandlingConfig{
				RetryOn: []string{"<host> dial corp-db.internal:5432 10.24.8.9"},
			},
			Log: dsl.LogConfig{
				ExtendedOptions: []string{"<host> " + strings.Repeat("A", 5000)},
			},
		},
	}
	round8CtxJSON, round8Err := buildMinimizedAIAgentContext(round8ConfigScript, AIAgentPageContext{})
	if round8Err != nil {
		t.Fatalf("buildMinimizedAIAgentContext(round8ConfigScript): %v", round8Err)
	}
	for _, secret := range []string{"secret-corp.internal", "token=LEAK", "hdr-secret.internal", "k=SECRET", "corp-db.internal:5432", "10.24.8.9"} {
		if strings.Contains(round8CtxJSON, secret) {
			t.Fatalf("round-8 config context leaked %q: %s", secret, round8CtxJSON)
		}
	}
	var ctxRound8 aiAgentMinimizedContext
	_ = json.Unmarshal([]byte(round8CtxJSON), &ctxRound8)
	if gotLen := len([]rune(ctxRound8.Config.Log.ExtendedOptions[0])); gotLen > 240 {
		t.Fatalf("expected <host>-prefixed Log.ExtendedOptions truncated to <=240 runes, got %d", gotLen)
	}

	// Round-9 regressions: '=' inside userinfo without ':', bracketed/braced userinfo,
	// and brace-wrapped bracketed single-label host:port ({{[db-prod]}}:8443).
	round9Scrub := sanitizeFreeTextForAIAgent(
		"dGVzdA==@[2001:db8::1]:8443 dGVzdA==@corp.internal proxy=dGVzdA==@[2001:db8::1]:8443 "+
			"dial dGVzdA==@db-prod dial user=alice@db-prod [alice=secret]@[2001:db8::1] "+
			"{{dGVzdA==}}@[2001:db8::1] {{[db-prod]}}:8443 {[db-prod]}:8443 {{[db-prod]}}:99999 "+
			"{{[redis]}}:6379/v1/admin {[redis]}:6379/v1/admin {{[redis]}}:99999/v1/admin "+
			"[redis]:99999/v1/admin {{[redis]}}:6379 {[redis]}:6379 [redis]:6379 "+
			"{{[redis]:99999}}/v1/admin {[redis]:99999}/v1/admin {[redis]}:6379}/v1/admin "+
			"{{[redis]}}:99999}/v1/admin [redis:99999] [redis:99999]/v1/admin {{[redis:99999]}} "+
			"Calling redis:99999/v1/admin db-prod:99999/v1/admin {{redis}}:99999/v1/admin redis:0/v1/admin "+
			"[1234]:6379 [config.http.tls.min_version]:6379 [actions[0].target] config.http.request_timeout_ms:5000",
		2048,
	)
	for _, secret := range []string{
		"dGVzdA",
		"corp.internal",
		"db-prod",
		"redis",
		"/v1/admin",
		"alice",
		"secret",
		"2001:db8::1",
		"99999",
	} {
		if strings.Contains(round9Scrub, secret) {
			t.Fatalf("round-9 scrub leaked %q in %q", secret, round9Scrub)
		}
	}
	for _, kept := range []string{
		"proxy=<host>:8443",
		"[<host>]:8443",
		"[<host>]:6379",
		"[1234]:6379",
		"[config.http.tls.min_version]:6379",
		"[actions[0].target]",
		"config.http.request_timeout_ms:5000",
	} {
		if !strings.Contains(round9Scrub, kept) {
			t.Fatalf("expected %q preserved in round-9/11 scrub: %q", kept, round9Scrub)
		}
	}
}

func TestAIAgentContextSelectedDSLKeywordAndTemplateEnrichment(t *testing.T) {
	script := &dsl.Script{
		Name:     "DSLHelpCheck",
		Version:  "1.0",
		Protocol: "http",
	}

	kwEncoded, err := buildMinimizedAIAgentContext(script, AIAgentPageContext{
		Workspace:         "author",
		ActiveTab:         "source",
		SelectedFieldPath: "extractor.on_miss",
	})
	if err != nil {
		t.Fatalf("buildMinimizedAIAgentContext(extractor.on_miss): %v", err)
	}
	var kwCtx aiAgentMinimizedContext
	if err := json.Unmarshal([]byte(kwEncoded), &kwCtx); err != nil {
		t.Fatal(err)
	}
	if kwCtx.PageContext.SelectedFieldPath != "extractor.on_miss" || kwCtx.SelectedFieldHelp == nil || kwCtx.SelectedFieldHelp.Path != "extractor.on_miss" || kwCtx.SelectedFieldHelp.WhatItDoes == "" {
		t.Fatalf("expected extractor.on_miss keyword help, got %+v", kwCtx.SelectedFieldHelp)
	}
	if kwCtx.SelectedFieldHelp.OptionNotes["fail"] == "" {
		t.Fatalf("expected extractor.on_miss option_notes, got %+v", kwCtx.SelectedFieldHelp)
	}

	// Secret and variable template paths must resolve canonically without leaking raw names.
	tplEncoded, err := buildMinimizedAIAgentContext(script, AIAgentPageContext{
		Workspace:         "author",
		ActiveTab:         "source",
		SelectedFieldPath: "{{secret.production_db_password}}",
	})
	if err != nil {
		t.Fatalf("buildMinimizedAIAgentContext(secret template): %v", err)
	}
	if strings.Contains(tplEncoded, "production_db_password") {
		t.Fatalf("template selection leaked secret identifier: %s", tplEncoded)
	}
	var tplCtx aiAgentMinimizedContext
	if err := json.Unmarshal([]byte(tplEncoded), &tplCtx); err != nil {
		t.Fatal(err)
	}
	if tplCtx.PageContext.SelectedFieldPath != "{{secret.<name>}}" || tplCtx.SelectedFieldHelp == nil || tplCtx.SelectedFieldHelp.Path != "{{secret.<name>}}" {
		t.Fatalf("expected canonical {{secret.<name>}} help, got path=%q help=%+v", tplCtx.PageContext.SelectedFieldPath, tplCtx.SelectedFieldHelp)
	}

	// Unrecognized paths normalize to empty without leaking user input.
	unknownEncoded, err := buildMinimizedAIAgentContext(script, AIAgentPageContext{
		Workspace:         "author",
		ActiveTab:         "source",
		SelectedFieldPath: "super_secret_unknown_field_xyz",
	})
	if err != nil {
		t.Fatalf("buildMinimizedAIAgentContext(unknown field): %v", err)
	}
	if strings.Contains(unknownEncoded, "super_secret_unknown_field_xyz") {
		t.Fatalf("unknown field path leaked into minimized context: %s", unknownEncoded)
	}
}
