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
