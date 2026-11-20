package api

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// The controller-wide AI agent key and its connection test belong to system
// settings, so a service account needs settings:manage for them, as it does
// for PUT /api/v1/system/settings, not the generic write scope.
func TestAIAgentCredentialRoutesRequireSettingsManageScope(t *testing.T) {
	writeOnly := &AuthenticatedServiceAccount{ID: "svc-write", Scopes: []string{"write"}}
	settingsManager := &AuthenticatedServiceAccount{ID: "svc-settings", Scopes: []string{"settings:manage"}}
	for _, route := range []struct{ method, path string }{
		{http.MethodPut, "/api/v1/integrations/ai-agent/credentials"},
		{http.MethodDelete, "/api/v1/integrations/ai-agent/credentials"},
		{http.MethodPost, "/api/v1/integrations/ai-agent/test-connection"},
	} {
		req := httptest.NewRequest(route.method, route.path, nil)
		requirement, ok := accessRequirementForRequest(req)
		if !ok || requirement.ServiceAccountScope != "settings:manage" {
			t.Fatalf("%s %s: requirement=%+v ok=%v, want settings:manage scope", route.method, route.path, requirement, ok)
		}
		if got := requiredServiceAccountScope(req); got != "settings:manage" {
			t.Errorf("%s %s: required scope = %q, want settings:manage", route.method, route.path, got)
		}
		if serviceAccountAllowsRequest(writeOnly, req) {
			t.Errorf("%s %s: a write-only key is allowed", route.method, route.path)
		}
		if !serviceAccountAllowsRequest(settingsManager, req) {
			t.Errorf("%s %s: a settings:manage key is refused", route.method, route.path)
		}
	}
}

func TestWriteScopedSystemAdminKeyCannotDeleteAIAgentCredential(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore returned error: %v", err)
	}
	defer store.Close()
	key := "apexload-write-only-admin-key"
	sum := sha256.Sum256([]byte(key))
	now := time.Now()
	if err := store.SaveServiceAccount(&storage.ServiceAccount{
		ID:          "svc-write-admin",
		Name:        "General Automation",
		KeyHash:     fmt.Sprintf("%x", sum[:]),
		Active:      true,
		GlobalRoles: []string{RoleSystemAdmin},
		Scopes:      []string{"write"},
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("SaveServiceAccount returned error: %v", err)
	}
	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	enableTrustedHeaderAuth(t, server)

	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		req := httptest.NewRequest(method, "/api/v1/integrations/ai-agent/credentials", strings.NewReader(`{"api_key":"replacement"}`))
		req.Header.Set("X-APEXLoad-API-Key", key)
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		if resp.Code != http.StatusForbidden {
			t.Errorf("%s ai-agent credentials with a write-only system_admin key = %d %s, want 403", method, resp.Code, strings.TrimSpace(resp.Body.String()))
		}
	}
}

// The effective-inputs preview only reads; a least-privilege results:read
// key (the MCP's read tools) must be able to call it.
func TestEffectiveInputsPreviewRequiresResultsReadScope(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scenarios/effective-inputs", nil)
	requirement, ok := accessRequirementForRequest(req)
	if !ok || requirement.ServiceAccountScope != "results:read" || requirement.ProjectLookup == nil || requirement.MaxBodyBytes != 1<<20 {
		t.Fatalf("requirement=%+v ok=%v, want results:read with project lookup and 1 MiB body", requirement, ok)
	}
	if got := requiredServiceAccountScope(req); got != "results:read" {
		t.Fatalf("required scope = %q, want results:read", got)
	}
	if !serviceAccountAllowsRequest(&AuthenticatedServiceAccount{ID: "svc-read", Scopes: []string{"results:read"}}, req) {
		t.Fatal("a results:read key is refused")
	}
}

func TestAIAgentBaseURLRejectsMetadataShortNameAndZonedLinkLocal(t *testing.T) {
	for _, raw := range []string{
		"http://metadata/computeMetadata/v1",
		"http://metadata./computeMetadata/v1",
		"http://[fe80::1%25eth0]/v1",
		"http://[FE80::abcd%25en0]:8080/v1",
		"http://169.254.169.254/latest",
		"http://[fd00:ec2::254]/latest",
	} {
		if err := validateAIAgentSettings(AIAgentSettings{BaseURL: raw}); err == nil {
			t.Errorf("validateAIAgentSettings accepted %q", raw)
		}
		if err := validateAIAgentTransportURL(AIAgentSettings{BaseURL: raw, Model: "m"}); err == nil {
			t.Errorf("validateAIAgentTransportURL accepted %q", raw)
		}
		if _, err := newAIAgentHTTPClient(AIAgentSettings{BaseURL: raw, Model: "m"}, 0); err == nil {
			t.Errorf("newAIAgentHTTPClient built a client for %q", raw)
		}
	}
	// Private model gateways stay allowed.
	for _, raw := range []string{"http://10.20.30.40:8080/v1", "https://llm.internal.example.test/v1"} {
		if err := validateAIAgentEndpointSyntaxOnly(raw); err != nil {
			t.Errorf("private base_url %q refused: %v", raw, err)
		}
	}
}

func validateAIAgentEndpointSyntaxOnly(raw string) error {
	_, err := validateAIAgentEndpointSyntax(raw)
	return err
}

// The base_url check sees only the literal host. A configured DNS name that
// resolves (or rebinds) to the metadata service must be refused when the
// client dials the resolved address, while private addresses still connect.
func TestAIAgentHTTPClientRefusesResolvedMetadataAddressAtDial(t *testing.T) {
	for _, address := range []string{"169.254.169.254:80", "[fe80::1%eth0]:443", "[fd00:ec2::254]:80", "[ff02::1]:80"} {
		err := aiAgentMetadataDialControl("tcp", address, nil)
		if err == nil || !strings.Contains(err.Error(), "link-local or metadata") {
			t.Errorf("dial control for %s = %v, want link-local/metadata refusal", address, err)
		}
	}
	for _, address := range []string{"10.0.0.5:443", "192.168.1.10:8080", "127.0.0.1:1", "[fd12:3456::1]:443", "203.0.113.7:443"} {
		if err := aiAgentMetadataDialControl("tcp", address, nil); err != nil {
			t.Errorf("dial control for %s = %v, want allowed", address, err)
		}
	}

	// The operator-configured host bypasses the private-range block, but not
	// the metadata block: Control runs on the resolved address before connect.
	client := newAIAgentAllowlistedHTTPClient([]string{"169.254.169.254"}, nil, 5*time.Second)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://169.254.169.254/v1/chat/completions", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "link-local or metadata") {
		t.Fatalf("allowlisted metadata dial err = %v, want refusal before connect", err)
	}

	// A private, operator-configured host still connects.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	host := strings.TrimPrefix(upstream.URL, "http://")
	host = host[:strings.LastIndex(host, ":")]
	okResp, err := newAIAgentAllowlistedHTTPClient([]string{host}, nil, 5*time.Second).Get(upstream.URL)
	if err != nil {
		t.Fatalf("allowlisted loopback upstream: %v", err)
	}
	_ = okResp.Body.Close()
}

// A caller over the per-user rate limit or the concurrency cap must be
// refused before the handler unwraps the stored key or projects the script.
func TestAIAgentChatThrottlesBeforeResolvingKeyAndContext(t *testing.T) {
	t.Setenv("APEXLOAD_FX_PLATFORM_UNSET_AGENT_KEY", "")
	server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
	// The key env var is empty, so resolving the key would answer 503.
	updateTestAIAgentSystemSettings(t, server, AIAgentSettings{
		Enabled:      true,
		Provider:     aiAgentProviderOpenAICompatible,
		BaseURL:      "https://llm.example.test/v1",
		Model:        "gpt-4o-mini",
		APIKeyEnvVar: "APEXLOAD_FX_PLATFORM_UNSET_AGENT_KEY",
	})
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		return resp
	}
	if resp := post(`{"message":"hi"}`); resp.Code != http.StatusServiceUnavailable {
		t.Fatalf("sanity: unthrottled chat without a key = %d %s, want 503", resp.Code, resp.Body.String())
	}

	releases := make([]func(), 0, aiAgentMaxConcurrentRequests)
	for i := 0; i < aiAgentMaxConcurrentRequests; i++ {
		release, status, reason := server.aiAgentRequests.acquire(fmt.Sprintf("user:fx-platform-%d", i))
		if status != 0 {
			t.Fatalf("saturating acquire %d: %d %s", i, status, reason)
		}
		releases = append(releases, release)
	}
	defer func() {
		for _, release := range releases {
			release()
		}
	}()
	inlineScript := `{"message":"hi","script":{"name":"Shop","version":"1.0.0","protocol":"http","config":{"base_url":"https://shop.internal"},"actions":[{"name":"Home","type":"GET","target":"/"}]}}`
	for _, body := range []string{`{"message":"hi"}`, inlineScript} {
		if resp := post(body); resp.Code != http.StatusTooManyRequests {
			t.Errorf("throttled chat %s = %d %s, want 429 before the key or script context is resolved", body, resp.Code, resp.Body.String())
		}
	}
	// A malformed message is still a 400, not a limiter slot.
	if resp := post(`{"message":"   "}`); resp.Code != http.StatusBadRequest {
		t.Errorf("empty message while throttled = %d, want 400", resp.Code)
	}
}

// fxPlatformCountingBody counts reads so a test can tell whether anything
// decoded the request body.
type fxPlatformCountingBody struct {
	io.Reader
	reads int
}

func (b *fxPlatformCountingBody) Read(p []byte) (int, error) {
	b.reads++
	return b.Reader.Read(p)
}

func (b *fxPlatformCountingBody) Close() error { return nil }

// Only a service account carries token scopes. A person's request must not pay
// for scope resolution, which for a library import decodes the whole bundle.
func TestGrantIfScopeAllowsSkipsScopeWorkWithoutServiceAccount(t *testing.T) {
	newImport := func() (*http.Request, *fxPlatformCountingBody) {
		body := &fxPlatformCountingBody{Reader: strings.NewReader(`{"bundle":{"items":[{"kind":"script"}]}}`)}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/library/import", nil)
		req.Body = body
		return req, body
	}
	requirement, ok := accessRequirementForRequest(httptest.NewRequest(http.MethodPost, "/api/v1/library/import", nil))
	if !ok {
		t.Fatal("no requirement for library import")
	}

	req, body := newImport()
	person := authResolution{User: &AuthenticatedUser{ID: "u1"}}
	if !grantIfScopeAllows(httptest.NewRecorder(), req, nil, person, requirement) {
		t.Fatal("person refused")
	}
	if body.reads != 0 {
		t.Fatalf("person's import body was read %d times for scope resolution, want 0", body.reads)
	}

	// A service account is still held to its scopes.
	req, body = newImport()
	account := authResolution{ServiceAccount: &AuthenticatedServiceAccount{ID: "svc-read", Scopes: []string{"read"}}}
	rec := httptest.NewRecorder()
	if grantIfScopeAllows(rec, req, nil, account, requirement) || rec.Code != http.StatusForbidden {
		t.Fatalf("read-only service account import granted (code %d)", rec.Code)
	}
	if body.reads == 0 {
		t.Fatal("service account import scopes were not resolved from the body")
	}
}
