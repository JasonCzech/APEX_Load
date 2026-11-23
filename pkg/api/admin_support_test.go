package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/importartifact"
	"github.com/jasonczech/apexload/pkg/secretstore"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	testSupportTenantID = "11111111-2222-3333-4444-555555555555"
	testSupportClientID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
)

type mockEntraAndTeamsHarness struct {
	server           *httptest.Server
	tokenCalls       atomic.Int32
	webhookCalls     atomic.Int32
	failFirst401     atomic.Bool
	webhookStatus    atomic.Int32
	lastAuthHeader   atomic.Value
	lastTeamsPayload atomic.Value
}

func newMockEntraAndTeamsHarness(t *testing.T) *mockEntraAndTeamsHarness {
	t.Helper()
	t.Setenv("APEXLOAD_ALLOW_PRIVATE_WEBHOOKS", "true")
	t.Setenv("APEXLOAD_NOTIFICATIONS_ALLOW_INSECURE_HTTP", "true")
	t.Setenv(adminSupportAllowCustomHostsEnv, "true")

	h := &mockEntraAndTeamsHarness{}
	h.webhookStatus.Store(http.StatusAccepted)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /"+testSupportTenantID+"/v2.0/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		baseURL := h.server.URL
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"token_endpoint": %q,
			"authorization_endpoint": %q,
			"issuer": %q
		}`,
			baseURL+"/"+testSupportTenantID+"/oauth2/v2.0/token",
			baseURL+"/"+testSupportTenantID+"/oauth2/v2.0/authorize",
			baseURL+"/"+testSupportTenantID+"/v2.0",
		)
	})
	mux.HandleFunc("POST /"+testSupportTenantID+"/oauth2/v2.0/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		n := h.tokenCalls.Add(1)
		grantType := r.FormValue("grant_type")
		if grantType != "client_credentials" && grantType != "client_assertion" {
			// azidentity workload identity sends client_credentials with client_assertion_type
			if r.FormValue("client_assertion") == "" {
				http.Error(w, "invalid grant", http.StatusBadRequest)
				return
			}
		}
		if !strings.Contains(" "+r.FormValue("scope")+" ", " "+defaultAdminSupportScope+" ") {
			http.Error(w, "unexpected scope: "+r.FormValue("scope"), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"token_type":"Bearer","expires_in":3600,"access_token":"entra-tok-%d"}`, n)
	})

	mux.HandleFunc("POST /workflows/teams-trigger", func(w http.ResponseWriter, r *http.Request) {
		h.webhookCalls.Add(1)
		authHeader := r.Header.Get("Authorization")
		h.lastAuthHeader.Store(authHeader)
		if !strings.HasPrefix(authHeader, "Bearer entra-tok-") {
			http.Error(w, "missing bearer token", http.StatusUnauthorized)
			return
		}
		if h.failFirst401.CompareAndSwap(true, false) {
			http.Error(w, "token expired", http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		h.lastTeamsPayload.Store(append([]byte(nil), body...))
		status := int(h.webhookStatus.Load())
		w.WriteHeader(status)
	})

	h.server = httptest.NewTLSServer(mux)
	t.Cleanup(h.server.Close)
	return h
}

func configureReadyAdminSupport(t *testing.T, server *Server, harness *mockEntraAndTeamsHarness, allowAgents bool) SystemSettings {
	t.Helper()
	server.clusterSecretWrapper = testKeyWrapper(t)
	server.adminSupportHTTPClient = func(timeout time.Duration) *http.Client {
		base := harness.server.Client()
		return &http.Client{
			Timeout:   timeout,
			Transport: base.Transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}

	current := server.systemSettingsDomainService().Get()
	current.AdminSupport = AdminSupportSettings{
		Enabled:            true,
		ChannelLabel:       "#apex-admin-triage",
		Guidance:           "Include the failing run or script if applicable.",
		DashboardBaseURL:   "https://apexload.corp.example",
		EntraAuthMode:      adminSupportEntraAuthClientSecret,
		TenantID:           testSupportTenantID,
		ClientID:           testSupportClientID,
		AuthBaseURL:        harness.server.URL,
		Scope:              defaultAdminSupportScope,
		AllowAgentRequests: allowAgents,
		RetentionDays:      30,
	}
	updated, err := server.runner.UpdateSystemSettings(current)
	if err != nil {
		t.Fatalf("UpdateSystemSettings(AdminSupport): %v", err)
	}

	credBody, _ := json.Marshal(map[string]string{
		"webhook_url":   harness.server.URL + "/workflows/teams-trigger",
		"client_secret": "super-secret-entra-client-secret",
	})
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/integrations/admin-support/credentials", bytes.NewReader(credBody))
	putReq.Header.Set("X-Auth-Request-User", "dana")
	putReq.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
	putResp := httptest.NewRecorder()
	server.mux.ServeHTTP(putResp, putReq)
	if putResp.Code != http.StatusOK {
		t.Fatalf("PUT credentials status = %d, body = %s", putResp.Code, putResp.Body.String())
	}
	return updated
}

func TestAdminSupportHostAllowlistsKeywrapAndNonAdminRedaction(t *testing.T) {
	server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})

	// 1. Without keywrap, PUT credentials returns 503.
	rawCreds := `{"webhook_url":"https://prod-01.westus.logic.azure.com/workflows/abc/triggers/manual/paths/invoke"}`
	t.Setenv("APEXLOAD_ALLOW_PRIVATE_WEBHOOKS", "true")
	noWrapReq := httptest.NewRequest(http.MethodPut, "/api/v1/integrations/admin-support/credentials", strings.NewReader(rawCreds))
	noWrapResp := httptest.NewRecorder()
	server.mux.ServeHTTP(noWrapResp, noWrapReq)
	if noWrapResp.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 without keywrap, got %d (%s)", noWrapResp.Code, noWrapResp.Body.String())
	}

	server.clusterSecretWrapper = testKeyWrapper(t)

	// 2. Non-Power-Platform / non-Logic-Apps webhook URL is rejected to prevent Entra token exfiltration.
	badHookReq := httptest.NewRequest(http.MethodPut, "/api/v1/integrations/admin-support/credentials", strings.NewReader(`{"webhook_url":"https://hooks.slack.com/services/T0/B0/XX"}`))
	badHookResp := httptest.NewRecorder()
	server.mux.ServeHTTP(badHookResp, badHookReq)
	if badHookResp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-Microsoft webhook host, got %d (%s)", badHookResp.Code, badHookResp.Body.String())
	}

	// 3. Non-Microsoft Entra authority URL is rejected to prevent client_secret exfiltration.
	badAuth := defaultAdminSupportSettings()
	badAuth.AuthBaseURL = "https://evil-login.example.com"
	if err := validateAdminSupportSettingsUpdateRules(badAuth); err == nil {
		t.Fatal("expected error for non-Microsoft auth_base_url")
	}

	// 4. Enabled requires dashboard_base_url, tenant_id, and client_id.
	missingFields := defaultAdminSupportSettings()
	missingFields.Enabled = true
	if err := validateAdminSupportSettings(missingFields); err == nil {
		t.Fatal("expected error when enabled without dashboard_base_url/tenant_id/client_id")
	}

	// 5. Configure valid settings + credentials, verify tenant AAD binding & non-admin GET redaction + echo compatibility.
	harness := newMockEntraAndTeamsHarness(t)
	configureReadyAdminSupport(t, server, harness, false)

	// Non-admin viewer sees redacted sensitive metadata in GET /api/v1/system/settings.
	viewerCtx := context.WithValue(context.Background(), authUserContextKey{}, &AuthenticatedUser{
		ID:          "usr_viewer",
		Subject:     "oidc:viewer@corp.example",
		GlobalRoles: map[string]struct{}{RoleViewer: {}},
	})
	// Switch runtime auth mode to oidc for the request check by inspecting writeSystemSettingsResponseForRequest directly.
	settings := server.systemSettingsDomainService().Get()
	settings.Auth.Mode = "oidc"
	settings.AdminSupport.WebhookURLEnvVar = "APEXLOAD_TEAMS_SUPPORT_URL"
	settings.AdminSupport.ClientSecretEnvVar = "APEXLOAD_TEAMS_CLIENT_SECRET"

	viewerRec := httptest.NewRecorder()
	server.writeSystemSettingsResponseForRequest(viewerCtx, viewerRec, http.StatusOK, settings)
	var viewerDoc map[string]any
	if err := json.Unmarshal(viewerRec.Body.Bytes(), &viewerDoc); err != nil {
		t.Fatalf("decode viewer settings: %v", err)
	}
	supportSection := viewerDoc["admin_support"].(map[string]any)
	for _, blankKey := range []string{"tenant_id", "client_id", "webhook_url_env_var", "client_secret_env_var", "webhook_host"} {
		if got, _ := supportSection[blankKey].(string); got != "" {
			t.Fatalf("non-admin settings leaked %s = %q", blankKey, got)
		}
	}

	// Admin GET response includes projections and can be echoed directly into decodeSystemSettingsUpdate.
	adminGetReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/settings", nil)
	adminGetResp := httptest.NewRecorder()
	server.mux.ServeHTTP(adminGetResp, adminGetReq)
	if adminGetResp.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/system/settings = %d", adminGetResp.Code)
	}
	if _, err := decodeSystemSettingsUpdate(adminGetResp.Body.Bytes()); err != nil {
		t.Fatalf("echoing GET /api/v1/system/settings into decodeSystemSettingsUpdate failed: %v", err)
	}

	// Changing TenantID invalidates the tenant-bound sealed client_secret.
	changed := server.systemSettingsDomainService().Get()
	changed.AdminSupport.TenantID = "99999999-8888-7777-6666-555555555555"
	changed.AdminSupport.Enabled = false
	if _, err := server.runner.UpdateSystemSettings(changed); err != nil {
		t.Fatalf("UpdateSystemSettings(changed tenant): %v", err)
	}
	proj := server.projectAdminSupportCredentialStatus(context.Background(), changed.AdminSupport)
	if proj.HasStoredClientSecret {
		t.Fatal("expected stored client_secret bound to previous tenant_id to report HasStoredClientSecret=false")
	}
}

func TestAdminSupportEntraTokenCaching401RefreshAndWorkloadIdentity(t *testing.T) {
	server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
	harness := newMockEntraAndTeamsHarness(t)
	updated := configureReadyAdminSupport(t, server, harness, false)

	// 1. Test card succeeds and caches Entra token.
	testBody, _ := json.Marshal(AdminSupportTestWebhookRequest{ExpectedRevision: systemSettingsRevision(updated)})
	testReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/settings/admin-support/test", bytes.NewReader(testBody))
	testResp := httptest.NewRecorder()
	server.mux.ServeHTTP(testResp, testReq)
	if testResp.Code != http.StatusOK {
		t.Fatalf("test webhook = %d, body = %s", testResp.Code, testResp.Body.String())
	}
	if got := harness.tokenCalls.Load(); got != 1 {
		t.Fatalf("tokenCalls after 1st delivery = %d, want 1", got)
	}

	// 2. Second delivery reuses cached token (tokenCalls stays 1).
	testReq2 := httptest.NewRequest(http.MethodPost, "/api/v1/system/settings/admin-support/test", bytes.NewReader(testBody))
	testResp2 := httptest.NewRecorder()
	server.mux.ServeHTTP(testResp2, testReq2)
	if testResp2.Code != http.StatusOK {
		t.Fatalf("2nd test webhook = %d, body = %s", testResp2.Code, testResp2.Body.String())
	}
	if got := harness.tokenCalls.Load(); got != 1 {
		t.Fatalf("expected cached token reuse (tokenCalls=1), got %d", got)
	}

	// 3. Simulated 401 from Teams Workflows invalidates cached token and retries with fresh token (tokenCalls becomes 2).
	harness.failFirst401.Store(true)
	testReq3 := httptest.NewRequest(http.MethodPost, "/api/v1/system/settings/admin-support/test", bytes.NewReader(testBody))
	testResp3 := httptest.NewRecorder()
	server.mux.ServeHTTP(testResp3, testReq3)
	if testResp3.Code != http.StatusOK {
		t.Fatalf("401-retry test webhook = %d, body = %s", testResp3.Code, testResp3.Body.String())
	}
	if got := harness.tokenCalls.Load(); got != 2 {
		t.Fatalf("expected 401 token refresh to mint 2nd token, got %d", got)
	}
	if gotAuth, _ := harness.lastAuthHeader.Load().(string); gotAuth != "Bearer entra-tok-2" {
		t.Fatalf("expected retry to use refreshed token Bearer entra-tok-2, got %q", gotAuth)
	}

	// 4. Workload Identity mode uses AZURE_FEDERATED_TOKEN_FILE.
	tokenFile := filepath.Join(t.TempDir(), "federated-token")
	if err := os.WriteFile(tokenFile, []byte("eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJ3aSJ9.sig"), 0o600); err != nil {
		t.Fatalf("write federated token: %v", err)
	}
	t.Setenv("AZURE_FEDERATED_TOKEN_FILE", tokenFile)

	wiSettings := server.systemSettingsDomainService().Get()
	wiSettings.AdminSupport.EntraAuthMode = adminSupportEntraAuthWorkloadIdentity
	wiUpdated, err := server.runner.UpdateSystemSettings(wiSettings)
	if err != nil {
		t.Fatalf("UpdateSystemSettings(workload_identity): %v", err)
	}
	wiBody, _ := json.Marshal(AdminSupportTestWebhookRequest{ExpectedRevision: systemSettingsRevision(wiUpdated)})
	wiReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/settings/admin-support/test", bytes.NewReader(wiBody))
	wiResp := httptest.NewRecorder()
	server.mux.ServeHTTP(wiResp, wiReq)
	if wiResp.Code != http.StatusOK {
		t.Fatalf("workload_identity test webhook = %d, body = %s", wiResp.Code, wiResp.Body.String())
	}
	if got := harness.tokenCalls.Load(); got != 3 {
		t.Fatalf("expected workload_identity to mint token #3, got %d", got)
	}
}

func TestAdminSupportBundleOnlyCardForcedRedactionAndAntiProbing(t *testing.T) {
	server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
	harness := newMockEntraAndTeamsHarness(t)
	configureReadyAdminSupport(t, server, harness, false)

	seedTestProject(t, server, "proj-alpha")
	seedTestProject(t, server, "proj-secret-other")

	// Save a script in proj-alpha with config.log.redact_run_evidence = false and a literal credential.
	off := false
	const literalToken = "lit-cred-xyz-998877"
	const sentinelClientErr = "TypeError: cannot read property 'p99' of undefined at Chart.tsx:44"
	const sentinelAPIErr = "upstream gateway timeout on /api/v1/tests/run-alpha/stop"
	script := &dsl.Script{
		ID:        "scr-alpha",
		ProjectID: "proj-alpha",
		Name:      "Alpha Checkout",
		Protocol:  "http",
		Config:    dsl.ScriptConfig{Log: dsl.LogConfig{RedactRunEvidence: &off}},
		Actions: []dsl.Action{
			{
				Type:   "GET",
				Target: "https://api.alpha.example/orders",
				Headers: map[string]string{
					"Authorization": "Bearer " + literalToken,
				},
			},
		},
	}
	if err := server.store.SaveScript(script); err != nil {
		t.Fatalf("SaveScript: %v", err)
	}

	// Register a live ManagedTest in runner with an error sample containing the literal credential.
	server.runner.mu.Lock()
	server.runner.tests["run-alpha"] = &ManagedTest{
		ID:        "run-alpha",
		ProjectID: "proj-alpha",
		Name:      "Alpha Peak Run",
		Status:    "FAILED",
		Error:     "auth failed with token " + literalToken,
		Groups:    []TestGroup{{Name: "buyers", ScriptID: "scr-alpha"}},
		LiveMetrics: &LiveMetrics{
			ErrorPatterns: []LiveErrorPattern{
				{
					Signature:      "http_401",
					Sample:         "401 rejected header Bearer " + literalToken,
					Count:          12,
					Actions:        []string{"GET /orders"},
					AffectedGroups: []string{"buyers"},
					StatusCode:     401,
				},
			},
		},
	}
	server.runner.tests["run-forbidden"] = &ManagedTest{
		ID:        "run-forbidden",
		ProjectID: "proj-secret-other",
		Name:      "Secret Other Run",
		Status:    "FAILED",
		Error:     "top-secret failure details",
	}
	server.runner.mu.Unlock()

	// Submit as a user who ONLY has viewer access to proj-alpha (NOT proj-secret-other).
	alphaViewer := &AuthenticatedUser{
		ID:          "usr_jane",
		Subject:     "oidc:jane.doe@corp.example",
		DisplayName: "Jane Doe",
		Email:       "jane.doe@corp.example",
		ProjectRoles: map[string]map[string]struct{}{
			"proj-alpha": {RoleViewer: {}},
		},
	}

	reqPayload := CreateSupportRequestPayload{
		Category:    storage.AdminSupportCategoryBug,
		Severity:    storage.AdminSupportSeverityBlocking,
		Source:      storage.AdminSupportSourceOperatorUI,
		Title:       "Stop failed on Alpha Peak Run",
		Description: "Observed failure with token " + literalToken + " while stopping.",
		ContactNote: "@jane.doe on Teams",
		PageRoute:   "#/test/run-alpha?token=" + literalToken,
		ProjectID:   "proj-alpha",
		TestID:      "run-alpha",
		ClientErrors: []SupportClientErrorItem{
			{Kind: "render", Message: sentinelClientErr, Path: "#/test/run-alpha"},
		},
		APIFailures: []SupportAPIFailureItem{
			{Method: "POST", Path: "/api/v1/tests/run-alpha/stop", Status: 502, Message: sentinelAPIErr},
		},
	}
	rawBody, _ := json.Marshal(reqPayload)
	postReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", bytes.NewReader(rawBody))
	postReq = postReq.WithContext(context.WithValue(postReq.Context(), authUserContextKey{}, alphaViewer))
	postResp := httptest.NewRecorder()
	server.handleCreateSupportRequest(postResp, postReq)
	if postResp.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/support/requests = %d, body = %s", postResp.Code, postResp.Body.String())
	}

	var created CreateSupportRequestResponse
	if err := json.Unmarshal(postResp.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.DeliveryStatus != storage.AdminSupportDeliveryAccepted {
		t.Fatalf("DeliveryStatus = %q, want accepted (err=%q)", created.DeliveryStatus, created.DeliveryError)
	}

	// D1: Verify ZERO diagnostic error strings or literal secrets appear in the Teams Adaptive Card JSON!
	teamsBytes, _ := harness.lastTeamsPayload.Load().([]byte)
	teamsJSON := string(teamsBytes)
	for _, forbiddenInCard := range []string{
		sentinelClientErr,
		sentinelAPIErr,
		literalToken,
		"401 rejected header",
	} {
		if strings.Contains(teamsJSON, forbiddenInCard) {
			t.Fatalf("Teams Adaptive Card leaked forbidden diagnostic/secret %q: %s", forbiddenInCard, teamsJSON)
		}
	}
	for _, expectedInCard := range []string{
		"1 client error, 1 API failure, 1 run error pattern",
		"https://apexload.corp.example/#/settings?setting=admin-support\\u0026resourceId=" + created.ID,
		"https://teams.microsoft.com/l/chat/0/0?users=jane.doe%40corp.example",
	} {
		if !strings.Contains(teamsJSON, expectedInCard) && !strings.Contains(teamsJSON, strings.ReplaceAll(expectedInCard, "\\u0026", "&")) {
			t.Fatalf("Teams Adaptive Card missing expected %q: %s", expectedInCard, teamsJSON)
		}
	}

	// D2: Verify stored bundle in APEX Load has run_diagnostics attached WITH literalToken scrubbed!
	detailReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/support/requests/"+created.ID, nil)
	detailResp := httptest.NewRecorder()
	server.mux.ServeHTTP(detailResp, detailReq)
	if detailResp.Code != http.StatusOK {
		t.Fatalf("GET detail = %d, body = %s", detailResp.Code, detailResp.Body.String())
	}
	if strings.Contains(detailResp.Body.String(), literalToken) {
		t.Fatalf("stored diagnostic bundle leaked literal script credential %q: %s", literalToken, detailResp.Body.String())
	}
	var detail AdminSupportRequestDetailResponse
	if err := json.Unmarshal(detailResp.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.DiagnosticBundle == nil || detail.DiagnosticBundle.RunDiagnostics == nil {
		t.Fatalf("expected RunDiagnostics in stored bundle, got %+v", detail.DiagnosticBundle)
	}

	// R4 Anti-probing: missing test_id vs forbidden test_id produce identical truncation_notes and unverified quarantine.
	submitWithTestID := func(tid string) CreateSupportRequestResponse {
		p := CreateSupportRequestPayload{
			Category:    storage.AdminSupportCategoryAssistance,
			Title:       "Need help checking run",
			Description: "Checking run ID behavior",
			TestID:      tid,
		}
		b, _ := json.Marshal(p)
		r := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", bytes.NewReader(b))
		r = r.WithContext(context.WithValue(r.Context(), authUserContextKey{}, alphaViewer))
		rec := httptest.NewRecorder()
		server.handleCreateSupportRequest(rec, r)
		if rec.Code != http.StatusCreated {
			t.Fatalf("submitWithTestID(%s) = %d: %s", tid, rec.Code, rec.Body.String())
		}
		var out CreateSupportRequestResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	respMissing := submitWithTestID("run-does-not-exist")
	respForbidden := submitWithTestID("run-forbidden")
	if strings.Join(respMissing.TruncationNotes, ",") != strings.Join(respForbidden.TruncationNotes, ",") {
		t.Fatalf("anti-probing mismatch: missing notes=%v vs forbidden notes=%v", respMissing.TruncationNotes, respForbidden.TruncationNotes)
	}
	supportStore := server.store.(storage.AdminSupportRequestStore)
	storedForbidden, err := supportStore.GetAdminSupportRequest(context.Background(), respForbidden.ID)
	if err != nil {
		t.Fatalf("GetAdminSupportRequest(forbidden): %v", err)
	}
	if storedForbidden.TestID != "" || strings.Contains(storedForbidden.DiagnosticBundleJSON, "top-secret failure details") {
		t.Fatalf("forbidden run leaked into request or bundle: %+v", storedForbidden)
	}

	// Fail-closed redaction withholding: run referencing a missing script omits run_diagnostics!
	server.runner.mu.Lock()
	server.runner.tests["run-broken-script"] = &ManagedTest{
		ID:        "run-broken-script",
		ProjectID: "proj-alpha",
		Name:      "Broken Script Run",
		Status:    "FAILED",
		Error:     "unscrubbable raw error",
		Groups:    []TestGroup{{Name: "g1", ScriptID: "scr-missing-999"}},
	}
	server.runner.mu.Unlock()
	respWithheld := submitWithTestID("run-broken-script")
	if !strings.Contains(strings.Join(respWithheld.TruncationNotes, ","), "server_diagnostics_withheld: forced credential redaction unavailable") {
		t.Fatalf("expected fail-closed withholding note, got %v", respWithheld.TruncationNotes)
	}
	storedWithheld, _ := supportStore.GetAdminSupportRequest(context.Background(), respWithheld.ID)
	if strings.Contains(storedWithheld.DiagnosticBundleJSON, "unscrubbable raw error") {
		t.Fatalf("expected fail-closed bundle to withhold run_diagnostics, got %s", storedWithheld.DiagnosticBundleJSON)
	}
}

func TestAdminSupportCardByteCapAgentGateIdempotencyRateLimitSlotSaturationAndTriage(t *testing.T) {
	// 1. Adversarial all-'<' card marshals strictly <= 22528 bytes (R17).
	encodedCard, _, err := buildAdminSupportTeamsPayload(adminSupportCardInput{
		RequestID:           "sup_adversarial",
		Category:            storage.AdminSupportCategoryBug,
		Severity:            storage.AdminSupportSeverityBlocking,
		Source:              storage.AdminSupportSourceOperatorUI,
		Title:               strings.Repeat("<", 160),
		Description:         strings.Repeat("<", 4000),
		ReporterLabel:       strings.Repeat("<", 160),
		ContactNote:         strings.Repeat("<", 200),
		VerifiedProjectName: strings.Repeat("<", 120),
		VerifiedPageRoute:   strings.Repeat("<", 200),
		DashboardBaseURL:    "https://apexload.corp.example",
		CreatedAt:           time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("buildAdminSupportTeamsPayload adversarial: %v", err)
	}
	if len(encodedCard) > maxTeamsAdaptiveCardBytes {
		t.Fatalf("adversarial card bytes = %d, exceeds %d", len(encodedCard), maxTeamsAdaptiveCardBytes)
	}

	server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
	harness := newMockEntraAndTeamsHarness(t)
	configureReadyAdminSupport(t, server, harness, false)

	// 2. D4 Agent gate: MCP / service account rejected with 403 by default, while human ai_companion succeeds!
	mcpBody := `{"category":"assistance","source":"mcp","title":"Agent escalation","description":"Need admin help"}`
	mcpReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(mcpBody))
	mcpResp := httptest.NewRecorder()
	server.mux.ServeHTTP(mcpResp, mcpReq)
	if mcpResp.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for mcp source when allow_agent_requests=false, got %d", mcpResp.Code)
	}

	saCtx := context.WithValue(context.Background(), authServiceAccountContextKey{}, &AuthenticatedServiceAccount{
		ID:     "sa_1",
		Name:   "ci-bot",
		Scopes: []string{"read", "write"},
	})
	saCtx = context.WithValue(saCtx, authUserContextKey{}, &AuthenticatedUser{
		ID:          "sa_1",
		Subject:     "service_account:ci-bot",
		GlobalRoles: map[string]struct{}{RoleEditor: {}},
	})
	saReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(`{"category":"assistance","title":"SA escalation","description":"Need admin help"}`))
	saReq = saReq.WithContext(saCtx)
	saResp := httptest.NewRecorder()
	server.handleCreateSupportRequest(saResp, saReq)
	if saResp.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for service account when allow_agent_requests=false, got %d", saResp.Code)
	}

	// Human ai_companion is allowed even when allow_agent_requests=false!
	humanAI := `{"category":"assistance","source":"ai_companion","title":"Runtime settings question","description":"Need clarification on max VUsers"}`
	aiReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(humanAI))
	aiReq.Header.Set("Idempotency-Key", "idem-ai-001")
	aiResp := httptest.NewRecorder()
	server.mux.ServeHTTP(aiResp, aiReq)
	if aiResp.Code != http.StatusCreated {
		t.Fatalf("expected 201 for human ai_companion, got %d: %s", aiResp.Code, aiResp.Body.String())
	}
	webhooksAfterFirst := harness.webhookCalls.Load()

	// 3. Idempotency-Key: exact retry returns 201 without re-delivering; modified payload returns 409!
	aiRetry := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(humanAI))
	aiRetry.Header.Set("Idempotency-Key", "idem-ai-001")
	aiRetryResp := httptest.NewRecorder()
	server.mux.ServeHTTP(aiRetryResp, aiRetry)
	if aiRetryResp.Code != http.StatusCreated || harness.webhookCalls.Load() != webhooksAfterFirst {
		t.Fatalf("expected idempotent replay without webhook re-post, code=%d calls=%d", aiRetryResp.Code, harness.webhookCalls.Load())
	}

	aiConflict := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(`{"category":"bug","source":"ai_companion","title":"Different","description":"Different"}`))
	aiConflict.Header.Set("Idempotency-Key", "idem-ai-001")
	aiConflictResp := httptest.NewRecorder()
	server.mux.ServeHTTP(aiConflictResp, aiConflict)
	if aiConflictResp.Code != http.StatusConflict {
		t.Fatalf("expected 409 on Idempotency-Key payload mismatch, got %d", aiConflictResp.Code)
	}

	// 4. Slot saturation -> non-blocking pending return -> Admin Retry delivers -> Triage CAS!
	releases := make([]func(), 0, adminSupportMaxConcurrentDeliveries)
	for i := 0; i < adminSupportMaxConcurrentDeliveries; i++ {
		rel, ok := server.tryAcquireAdminSupportDeliverySlot()
		if !ok {
			t.Fatalf("expected slot %d to be available", i)
		}
		releases = append(releases, rel)
	}
	satReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(`{"category":"bug","severity":"high","title":"Busy slots","description":"All workers busy"}`))
	satResp := httptest.NewRecorder()
	server.mux.ServeHTTP(satResp, satReq)
	for _, rel := range releases {
		rel()
	}
	if satResp.Code != http.StatusCreated {
		t.Fatalf("expected 201 when slots saturated, got %d: %s", satResp.Code, satResp.Body.String())
	}
	var satCreated CreateSupportRequestResponse
	_ = json.Unmarshal(satResp.Body.Bytes(), &satCreated)
	if satCreated.DeliveryStatus != storage.AdminSupportDeliveryPending {
		t.Fatalf("expected pending when slots saturated, got %q", satCreated.DeliveryStatus)
	}

	// Admin Retry claims the pending attempt=0 request and delivers it!
	retryReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/support/requests/"+satCreated.ID+"/retry", nil)
	retryResp := httptest.NewRecorder()
	server.mux.ServeHTTP(retryResp, retryReq)
	if retryResp.Code != http.StatusOK {
		t.Fatalf("POST retry = %d: %s", retryResp.Code, retryResp.Body.String())
	}

	// Triage CAS: open -> acknowledged, then stale expected_status="open" -> 409!
	patchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/system/support/requests/"+satCreated.ID, strings.NewReader(`{"expected_status":"open","status":"acknowledged"}`))
	patchResp := httptest.NewRecorder()
	server.mux.ServeHTTP(patchResp, patchReq)
	if patchResp.Code != http.StatusOK {
		t.Fatalf("PATCH status = %d: %s", patchResp.Code, patchResp.Body.String())
	}
	stalePatchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/system/support/requests/"+satCreated.ID, strings.NewReader(`{"expected_status":"open","status":"resolved"}`))
	stalePatchResp := httptest.NewRecorder()
	server.mux.ServeHTTP(stalePatchResp, stalePatchReq)
	if stalePatchResp.Code != http.StatusConflict {
		t.Fatalf("expected 409 on stale expected_status, got %d", stalePatchResp.Code)
	}

	// 5. Principal rate limit (6 per 5m): 4 more submissions reach 6 total for dev-bypass; 7th returns 429!
	for i := 0; i < 4; i++ {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(fmt.Sprintf(`{"category":"assistance","title":"Req %d","description":"Body"}`, i)))
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, r)
		if rec.Code != http.StatusCreated {
			t.Fatalf("rate-limit warmup %d = %d: %s", i, rec.Code, rec.Body.String())
		}
	}
	overReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(`{"category":"assistance","title":"Over limit","description":"7th in 5m"}`))
	overResp := httptest.NewRecorder()
	server.mux.ServeHTTP(overResp, overReq)
	if overResp.Code != http.StatusTooManyRequests || overResp.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After on 7th request, got %d (Retry-After=%q)", overResp.Code, overResp.Header().Get("Retry-After"))
	}
}

func TestAdminSupportAdversarialRegressions(t *testing.T) {
	server := newAIAgentTestServer(t, ServerConfig{Store: newAIAgentTestStore(t)})
	harness := newMockEntraAndTeamsHarness(t)
	configureReadyAdminSupport(t, server, harness, false)

	seedTestProject(t, server, "proj-allowed")
	seedTestProject(t, server, "proj-restricted")

	server.runner.mu.Lock()
	server.runner.tests["run-restricted"] = &ManagedTest{
		ID:        "run-restricted",
		ProjectID: "proj-restricted",
		Name:      "Restricted Secret Run",
		Status:    "FAILED",
		Error:     "restricted error details",
	}
	// Terminal-trimmed ManagedTest must fail closed rather than leak wiped runtime secret provenance.
	server.runner.tests["run-trimmed"] = &ManagedTest{
		ID:                          "run-trimmed",
		ProjectID:                   "proj-allowed",
		Name:                        "Trimmed Run",
		Status:                      "FAILED",
		Error:                       "unredacted-trimmed-secret-value",
		terminalGroupRuntimeTrimmed: true,
	}
	// Live ManagedTest with grp.script + grp.redactionRules + grp.runtimeSecretValues (no stored ScriptID).
	inlineScript := &dsl.Script{
		Name:      "Inline Checkout",
		ProjectID: "proj-allowed",
		Protocol:  "http",
		Actions: []dsl.Action{
			{
				Type:    "GET",
				Target:  "https://api.allowed.example/items",
				Headers: map[string]string{"Authorization": "Bearer inline-draft-tok-777"},
			},
		},
	}
	server.runner.tests["run-inline"] = &ManagedTest{
		ID:        "run-inline",
		ProjectID: "proj-allowed",
		Name:      "Inline Run",
		Status:    "FAILED",
		Error:     "failed with inline-draft-tok-777 and override-secret-888 and ORD-12345",
		Groups: []TestGroup{
			{
				Name:                "inline-group",
				script:              inlineScript,
				redactionRules:      []engine.RedactionRule{{Name: "order", Pattern: `ORD-[0-9]+`, Replacement: "[ORD]"}},
				runtimeSecretValues: map[string]string{"http.bearer_token": "override-secret-888"},
			},
		},
	}
	server.runner.mu.Unlock()

	// 1. LocalScopeBoundViewer with global RoleViewer MUST NOT exfiltrate proj-restricted!
	localScopedUser := &AuthenticatedUser{
		ID:                    "local_user",
		Subject:               "local:user",
		DisplayName:           "Scoped Local User",
		LocalScopeBoundViewer: true,
		GlobalRoles:           map[string]struct{}{RoleViewer: {}},
		ProjectRoles: map[string]map[string]struct{}{
			"proj-allowed": {RoleViewer: {}},
		},
	}
	crossReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(`{"category":"bug","title":"Cross project probe","description":"Checking isolation","project_id":"proj-restricted","test_id":"run-restricted"}`))
	crossReq = crossReq.WithContext(context.WithValue(crossReq.Context(), authUserContextKey{}, localScopedUser))
	crossResp := httptest.NewRecorder()
	server.handleCreateSupportRequest(crossResp, crossReq)
	if crossResp.Code != http.StatusCreated {
		t.Fatalf("crossReq status = %d: %s", crossResp.Code, crossResp.Body.String())
	}
	var crossCreated CreateSupportRequestResponse
	_ = json.Unmarshal(crossResp.Body.Bytes(), &crossCreated)
	storedCross, err := server.store.(storage.AdminSupportRequestStore).GetAdminSupportRequest(context.Background(), crossCreated.ID)
	if err != nil {
		t.Fatalf("GetAdminSupportRequest(cross): %v", err)
	}
	if storedCross.ProjectID != "" || storedCross.TestID != "" || strings.Contains(storedCross.DiagnosticBundleJSON, "Restricted Secret Run") || strings.Contains(storedCross.DiagnosticBundleJSON, "restricted error details") {
		t.Fatalf("LocalScopeBoundViewer leaked restricted project/run context: project=%q test=%q bundle=%s", storedCross.ProjectID, storedCross.TestID, storedCross.DiagnosticBundleJSON)
	}

	// 2. Live inline ManagedTest scrubs inline script literal, grp.runtimeSecretValues, and grp.redactionRules!
	inlineReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(`{"category":"bug","title":"Inline run failure","description":"Checking inline redaction","test_id":"run-inline"}`))
	inlineReq = inlineReq.WithContext(context.WithValue(inlineReq.Context(), authUserContextKey{}, localScopedUser))
	inlineResp := httptest.NewRecorder()
	server.handleCreateSupportRequest(inlineResp, inlineReq)
	if inlineResp.Code != http.StatusCreated {
		t.Fatalf("inlineReq status = %d: %s", inlineResp.Code, inlineResp.Body.String())
	}
	var inlineCreated CreateSupportRequestResponse
	_ = json.Unmarshal(inlineResp.Body.Bytes(), &inlineCreated)
	storedInline, _ := server.store.(storage.AdminSupportRequestStore).GetAdminSupportRequest(context.Background(), inlineCreated.ID)
	for _, secret := range []string{"inline-draft-tok-777", "override-secret-888", "ORD-12345"} {
		if strings.Contains(storedInline.DiagnosticBundleJSON, secret) {
			t.Fatalf("inline ManagedTest bundle leaked %q: %s", secret, storedInline.DiagnosticBundleJSON)
		}
	}
	if !strings.Contains(storedInline.DiagnosticBundleJSON, "[ORD]") {
		t.Fatalf("expected grp.redactionRules replacement [ORD] in %s", storedInline.DiagnosticBundleJSON)
	}

	// 3. Terminal-trimmed ManagedTest fails closed without leaking wiped secrets!
	trimmedReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(`{"category":"bug","title":"Trimmed run","description":"Checking fail-closed","test_id":"run-trimmed"}`))
	trimmedReq = trimmedReq.WithContext(context.WithValue(trimmedReq.Context(), authUserContextKey{}, localScopedUser))
	trimmedResp := httptest.NewRecorder()
	server.handleCreateSupportRequest(trimmedResp, trimmedReq)
	var trimmedCreated CreateSupportRequestResponse
	_ = json.Unmarshal(trimmedResp.Body.Bytes(), &trimmedCreated)
	storedTrimmed, _ := server.store.(storage.AdminSupportRequestStore).GetAdminSupportRequest(context.Background(), trimmedCreated.ID)
	if strings.Contains(storedTrimmed.DiagnosticBundleJSON, "unredacted-trimmed-secret-value") || !strings.Contains(storedTrimmed.DiagnosticBundleJSON, "server_diagnostics_withheld") {
		t.Fatalf("expected terminal-trimmed test to withhold run_diagnostics safely: %s", storedTrimmed.DiagnosticBundleJSON)
	}

	// 4. Completed draft debug session (ScriptID == "", Events == nil, FinalReport.Events populated) scrubs recorded provenance & extracts FailedEvents!
	const draftDebugSecret = "draft-debug-secret-999"
	draftDebugScript := &dsl.Script{
		Name:      "Draft Debug",
		ProjectID: "proj-allowed",
		Protocol:  "http",
		Actions: []dsl.Action{
			{Type: "GET", Target: "https://api.allowed.example/debug", Headers: map[string]string{"X-Api-Key": draftDebugSecret}},
		},
	}
	now := time.Now().UTC()
	server.scriptDebug.mu.Lock()
	server.scriptDebug.sessions["dbg-draft-1"] = &ScriptDebugSession{
		ID:        "dbg-draft-1",
		ProjectID: "proj-allowed",
		Protocol:  "http",
		Status:    ScriptDebugFailed,
		StartedAt: &now,
		Events:    nil,
		Error:     "step failed with " + draftDebugSecret + " and var-secret-321",
		FinalReport: &engine.ReplayReport{
			Events: []engine.ReplayActionEvent{
				{ActionName: "GET /debug", Success: false, ErrorMessage: "401 key " + draftDebugSecret},
			},
		},
	}
	server.scriptDebug.sessions["dbg-unrecorded-draft"] = &ScriptDebugSession{
		ID:        "dbg-unrecorded-draft",
		ProjectID: "proj-allowed",
		Protocol:  "http",
		Status:    ScriptDebugFailed,
		Error:     "raw-unrecorded-draft-secret",
	}
	server.scriptDebug.mu.Unlock()
	server.recordReplaySupportRedaction("dbg-draft-1", draftDebugScript, nil, nil, map[string]string{"tok": "var-secret-321"}, nil)

	dbgReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(`{"category":"bug","title":"Draft debug failed","description":"Need help","replay_session_id":"dbg-draft-1"}`))
	dbgReq = dbgReq.WithContext(context.WithValue(dbgReq.Context(), authUserContextKey{}, localScopedUser))
	dbgResp := httptest.NewRecorder()
	server.handleCreateSupportRequest(dbgResp, dbgReq)
	var dbgCreated CreateSupportRequestResponse
	_ = json.Unmarshal(dbgResp.Body.Bytes(), &dbgCreated)
	storedDbg, _ := server.store.(storage.AdminSupportRequestStore).GetAdminSupportRequest(context.Background(), dbgCreated.ID)
	if strings.Contains(storedDbg.DiagnosticBundleJSON, draftDebugSecret) || strings.Contains(storedDbg.DiagnosticBundleJSON, "var-secret-321") {
		t.Fatalf("draft debug bundle leaked secret: %s", storedDbg.DiagnosticBundleJSON)
	}
	if !strings.Contains(storedDbg.DiagnosticBundleJSON, "GET /debug: 401 key [REDACTED]") {
		t.Fatalf("expected scrubbed FinalReport.Events failed_events in bundle, got %s", storedDbg.DiagnosticBundleJSON)
	}

	unrecReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(`{"category":"bug","title":"Unrecorded draft","description":"Need help","replay_session_id":"dbg-unrecorded-draft"}`))
	unrecReq = unrecReq.WithContext(context.WithValue(unrecReq.Context(), authUserContextKey{}, localScopedUser))
	unrecResp := httptest.NewRecorder()
	server.handleCreateSupportRequest(unrecResp, unrecReq)
	var unrecCreated CreateSupportRequestResponse
	_ = json.Unmarshal(unrecResp.Body.Bytes(), &unrecCreated)
	storedUnrec, _ := server.store.(storage.AdminSupportRequestStore).GetAdminSupportRequest(context.Background(), unrecCreated.ID)
	if strings.Contains(storedUnrec.DiagnosticBundleJSON, "raw-unrecorded-draft-secret") || !strings.Contains(storedUnrec.DiagnosticBundleJSON, "server_diagnostics_withheld") {
		t.Fatalf("unrecorded draft debug session must fail closed: %s", storedUnrec.DiagnosticBundleJSON)
	}

	// 5. marshalBoundedSupportBundle with > 70 items exceeding 64 KiB trims cleanly without error!
	oversized := SupportDiagnosticBundle{
		SchemaVersion: supportBundleSchemaVersion,
		GeneratedAt:   now.Format(time.RFC3339),
		RunDiagnostics: &SupportBundleRunDiagnostics{
			TestID:       "run-big",
			RecentErrors: make([]SupportBundleRunErrorItem, 10),
		},
		ReplayDiagnostics: &SupportBundleReplayDiag{
			SessionID:    "dbg-big",
			FailedEvents: make([]string, 10),
		},
		ClientReported: SupportBundleClientReported{
			ClientErrors:       make([]SupportClientErrorItem, 25),
			APIFailures:        make([]SupportAPIFailureItem, 25),
			AICompanionTurns:   make([]SupportAICompanionTurn, 6),
			DesktopDiagnostics: map[string]any{"blob": strings.Repeat("d", 3500)},
		},
	}
	for i := range oversized.ClientReported.ClientErrors {
		oversized.ClientReported.ClientErrors[i] = SupportClientErrorItem{Kind: "err", Message: strings.Repeat("c", 500), Stack: strings.Repeat("s", 1024)}
	}
	for i := range oversized.ClientReported.APIFailures {
		oversized.ClientReported.APIFailures[i] = SupportAPIFailureItem{Method: "POST", Path: "/api/v1/tests", Status: 500, Message: strings.Repeat("a", 300)}
	}
	for i := range oversized.ClientReported.AICompanionTurns {
		oversized.ClientReported.AICompanionTurns[i] = SupportAICompanionTurn{Role: "assistant", Content: strings.Repeat("t", 1500)}
	}
	for i := range oversized.RunDiagnostics.RecentErrors {
		oversized.RunDiagnostics.RecentErrors[i] = SupportBundleRunErrorItem{Action: "GET", Error: strings.Repeat("r", 300), Count: 1}
	}
	for i := range oversized.ReplayDiagnostics.FailedEvents {
		oversized.ReplayDiagnostics.FailedEvents[i] = strings.Repeat("e", 300)
	}
	boundedBytes, notes, err := marshalBoundedSupportBundle(&oversized)
	if err != nil || len(boundedBytes) > maxDiagnosticBundleJSONBytes {
		t.Fatalf("marshalBoundedSupportBundle(>70 items) err=%v len=%d", err, len(boundedBytes))
	}
	if len(notes) == 0 || notes[0] != "bundle_trimmed_to_64kib" {
		t.Fatalf("expected bundle_trimmed_to_64kib note, got %v", notes)
	}

	// 6. Concurrent identical Idempotency-Key calls coalesce onto a single DB row & single Teams card!
	webhooksBefore := harness.webhookCalls.Load()
	concurrentUser := &AuthenticatedUser{
		ID:          "usr_conc",
		Subject:     "oidc:concurrent@corp.example",
		DisplayName: "Concurrent Operator",
	}
	const workers = 6
	var wg sync.WaitGroup
	ids := make([]string, workers)
	codes := make([]int, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(`{"category":"assistance","title":"Concurrent click","description":"Same idempotency key"}`))
			r.Header.Set("Idempotency-Key", "idem-concurrent-key-1")
			r = r.WithContext(context.WithValue(r.Context(), authUserContextKey{}, concurrentUser))
			rec := httptest.NewRecorder()
			server.handleCreateSupportRequest(rec, r)
			codes[idx] = rec.Code
			var out CreateSupportRequestResponse
			_ = json.Unmarshal(rec.Body.Bytes(), &out)
			ids[idx] = out.ID
		}(i)
	}
	wg.Wait()
	for i := 0; i < workers; i++ {
		if codes[i] != http.StatusCreated {
			t.Fatalf("worker %d code = %d, want 201", i, codes[i])
		}
		if ids[i] == "" || ids[i] != ids[0] {
			t.Fatalf("worker %d returned ID %q != worker 0 ID %q (duplicate row created!)", i, ids[i], ids[0])
		}
	}
	if gotDelta := harness.webhookCalls.Load() - webhooksBefore; gotDelta != 1 {
		t.Fatalf("expected exactly 1 Teams webhook call across %d concurrent identical Idempotency-Key requests, got %d", workers, gotDelta)
	}

	// 7. truncateEscapedCardText never leaves an odd trailing backslash!
	if got := truncateEscapedCardText(`hello \[world\]`, 7); strings.HasSuffix(got, `\`) {
		t.Fatalf("truncateEscapedCardText left dangling backslash: %q", got)
	}
	if got := truncateEscapedCardText(`hello \\world`, 8); !strings.HasSuffix(got, `\\`) {
		t.Fatalf("truncateEscapedCardText should preserve even escaped backslash pair: %q", got)
	}
}

func TestAdminSupportRound2AuthenticatedIdempotencyApplicationSecretsAndOptionalBodies(t *testing.T) {
	t.Setenv("APEXLOAD_ALLOW_PRIVATE_WEBHOOKS", "true")
	t.Setenv("APEXLOAD_ADMIN_SUPPORT_ALLOW_CUSTOM_HOSTS", "true")

	records, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "support-r2.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = records.Close() })

	now := time.Now().UTC()
	if err := records.SaveProject(&storage.Project{
		ID:   "proj-r2",
		Name: "Round2 Project",
		Settings: storage.ProjectSettings{
			RedactionRules: []engine.RedactionRule{
				{Name: "invoice", Pattern: `INV-[0-9]+`, Replacement: "[INV]"},
			},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	if err := records.SaveApplication(&storage.Application{
		ID:        "app-r2",
		ProjectID: "proj-r2",
		Name:      "Round2 Checkout App",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveApplication: %v", err)
	}

	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{Key: bytes.Repeat([]byte{0x53}, 32)})
	if err != nil {
		t.Fatalf("NewLocalAESKeyWrapper: %v", err)
	}
	projectSecretStore := &secretstore.DatabaseStore{Records: records, Wrapper: wrapper}
	appSecretStore := &secretstore.DatabaseStore{Records: storage.ApplicationSecretStorage{SQLiteStore: records}, Wrapper: wrapper}

	const projSecretVal = "proj-secret-r2-value-111"
	const appSecretVal = "app-secret-r2-value-222"
	ctx := context.Background()
	if _, err := projectSecretStore.Create(ctx, "proj-r2", "PROJ_KEY", projSecretVal, "admin"); err != nil {
		t.Fatalf("projectSecretStore.Create: %v", err)
	}
	canonicalBound, err := secretstore.CanonicalBoundValues("APP_AUTH", []secretstore.BoundValue{{Name: "username", Value: "svc-checkout"}})
	if err != nil {
		t.Fatalf("CanonicalBoundValues: %v", err)
	}
	if _, err := appSecretStore.CreateWithBoundValues(ctx, storage.ApplicationSecretScopeID("app-r2"), "APP_AUTH", appSecretVal, canonicalBound, "admin"); err != nil {
		t.Fatalf("appSecretStore.CreateWithBoundValues: %v", err)
	}

	boundScript := &dsl.Script{
		ID:        "scr-r2-bound",
		ProjectID: "proj-r2",
		Name:      "Bound Checkout Script",
		Protocol:  "http",
		Config: dsl.ScriptConfig{
			HTTP: dsl.HTTPConfig{
				Auth: dsl.AuthConfig{
					Type:     "basic",
					Username: "{{secret.APP_AUTH:username}}",
					Password: "{{secret.APP_AUTH}}",
				},
			},
		},
		Actions: []dsl.Action{{Type: "GET", Target: "https://api.r2.example/ping"}},
	}
	if err := records.SaveScript(boundScript); err != nil {
		t.Fatalf("SaveScript: %v", err)
	}
	appID := "app-r2"
	if _, _, err := records.ReplaceLibraryAssignment("script", "scr-r2-bound", "proj-r2", &appID, nil, 0); err != nil {
		t.Fatalf("ReplaceLibraryAssignment: %v", err)
	}

	server := NewServer(ServerConfig{
		Store:                  records,
		ProjectSecretStore:     projectSecretStore,
		ApplicationSecretStore: appSecretStore,
		MaxConcurrent:          2,
	})

	harness := newMockEntraAndTeamsHarness(t)
	configureReadyAdminSupport(t, server, harness, false)
	enableTrustedHeaderAuth(t, server)

	// 1. Authenticated mux.ServeHTTP Idempotency-Key replay & conflict (exercises enforceIdempotencyKey exemption!).
	webhooksBefore := harness.webhookCalls.Load()
	makeAuthPost := func(body string, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Auth-Request-User", "dana")
		req.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, req)
		return rec
	}

	const idemPayload = `{"category":"assistance","title":"Auth idempotent request","description":"Checking middleware exemption"}`
	firstRec := makeAuthPost(idemPayload, "auth-idem-r2-1")
	if firstRec.Code != http.StatusCreated {
		t.Fatalf("first authenticated POST = %d: %s", firstRec.Code, firstRec.Body.String())
	}
	secondRec := makeAuthPost(idemPayload, "auth-idem-r2-1")
	if secondRec.Code != http.StatusCreated {
		t.Fatalf("second authenticated POST with same Idempotency-Key = %d (want 201, not 409!): %s", secondRec.Code, secondRec.Body.String())
	}
	var firstOut, secondOut CreateSupportRequestResponse
	_ = json.Unmarshal(firstRec.Body.Bytes(), &firstOut)
	_ = json.Unmarshal(secondRec.Body.Bytes(), &secondOut)
	if firstOut.ID == "" || firstOut.ID != secondOut.ID {
		t.Fatalf("expected identical request ID across authenticated replay, got %q vs %q", firstOut.ID, secondOut.ID)
	}
	if got := harness.webhookCalls.Load() - webhooksBefore; got != 1 {
		t.Fatalf("expected 1 webhook call across authenticated idempotent replay, got %d", got)
	}
	conflictRec := makeAuthPost(`{"category":"bug","title":"Different","description":"Different"}`, "auth-idem-r2-1")
	if conflictRec.Code != http.StatusConflict || strings.Contains(conflictRec.Body.String(), "duplicate idempotency key") {
		t.Fatalf("expected handler-level payload-mismatch 409, got %d: %s", conflictRec.Code, conflictRec.Body.String())
	}

	// 2. Application secret + bound BasicAuth composite + project RedactionRules scrubbed on standalone ScriptID!
	// Basic base64("svc-checkout:app-secret-r2-value-222") = "c3ZjLWNoZWNrb3V0OmFwcC1zZWNyZXQtcjItdmFsdWUtMjIy"
	const basicComposite = "c3ZjLWNoZWNrb3V0OmFwcC1zZWNyZXQtcjItdmFsdWUtMjIy"
	scriptBody := fmt.Sprintf(
		`{"category":"bug","title":"App secret check INV-42","description":"Leaked %s and %s and Basic %s","script_id":"scr-r2-bound","client_errors":[{"kind":"err","message":"client saw %s and INV-99"}]}`,
		projSecretVal, appSecretVal, basicComposite, appSecretVal,
	)
	scriptRec := makeAuthPost(scriptBody, "")
	if scriptRec.Code != http.StatusCreated {
		t.Fatalf("script support POST = %d: %s", scriptRec.Code, scriptRec.Body.String())
	}
	var scriptOut CreateSupportRequestResponse
	_ = json.Unmarshal(scriptRec.Body.Bytes(), &scriptOut)
	storedScriptReq, _ := records.GetAdminSupportRequest(ctx, scriptOut.ID)
	for _, secret := range []string{projSecretVal, appSecretVal, basicComposite, "INV-42", "INV-99"} {
		if strings.Contains(storedScriptReq.Title, secret) || strings.Contains(storedScriptReq.Description, secret) || strings.Contains(storedScriptReq.DiagnosticBundleJSON, secret) {
			t.Fatalf("application/project secret or rule %q leaked in stored record/bundle: title=%q desc=%q bundle=%s", secret, storedScriptReq.Title, storedScriptReq.Description, storedScriptReq.DiagnosticBundleJSON)
		}
	}

	// 3. Even when run redaction fails closed (trimmed run) OR attach_diagnostics=false, project/app secrets & rules STILL scrub caller fields!
	server.runner.mu.Lock()
	server.runner.tests["run-r2-trimmed"] = &ManagedTest{
		ID:                          "run-r2-trimmed",
		ProjectID:                   "proj-r2",
		ApplicationID:               "app-r2",
		Name:                        "Trimmed App Run",
		Status:                      "FAILED",
		Error:                       "trimmed run error",
		terminalGroupRuntimeTrimmed: true,
	}
	server.runner.mu.Unlock()

	trimmedBody := fmt.Sprintf(
		`{"category":"bug","title":"Trimmed INV-77","description":"Caller pasted %s and %s","test_id":"run-r2-trimmed","client_errors":[{"kind":"err","message":"saw %s"}]}`,
		projSecretVal, appSecretVal, projSecretVal,
	)
	trimmedRec := makeAuthPost(trimmedBody, "")
	if trimmedRec.Code != http.StatusCreated {
		t.Fatalf("trimmed POST = %d: %s", trimmedRec.Code, trimmedRec.Body.String())
	}
	var trimmedOut CreateSupportRequestResponse
	_ = json.Unmarshal(trimmedRec.Body.Bytes(), &trimmedOut)
	storedTrimmedReq, _ := records.GetAdminSupportRequest(ctx, trimmedOut.ID)
	for _, secret := range []string{projSecretVal, appSecretVal, "INV-77"} {
		if strings.Contains(storedTrimmedReq.Title, secret) || strings.Contains(storedTrimmedReq.Description, secret) || strings.Contains(storedTrimmedReq.DiagnosticBundleJSON, secret) {
			t.Fatalf("baseline project/app redaction skipped when run failed closed (%q leaked): title=%q desc=%q bundle=%s", secret, storedTrimmedReq.Title, storedTrimmedReq.Description, storedTrimmedReq.DiagnosticBundleJSON)
		}
	}

	noDiagBody := fmt.Sprintf(
		`{"category":"assistance","title":"No diag INV-88","description":"Caller pasted %s and %s","project_id":"proj-r2","script_id":"scr-r2-bound","attach_diagnostics":false}`,
		projSecretVal, appSecretVal,
	)
	noDiagRec := makeAuthPost(noDiagBody, "")
	if noDiagRec.Code != http.StatusCreated {
		t.Fatalf("noDiag POST = %d: %s", noDiagRec.Code, noDiagRec.Body.String())
	}
	var noDiagOut CreateSupportRequestResponse
	_ = json.Unmarshal(noDiagRec.Body.Bytes(), &noDiagOut)
	storedNoDiag, _ := records.GetAdminSupportRequest(ctx, noDiagOut.ID)
	for _, secret := range []string{projSecretVal, appSecretVal, "INV-88"} {
		if strings.Contains(storedNoDiag.Title, secret) || strings.Contains(storedNoDiag.Description, secret) {
			t.Fatalf("baseline project/app redaction skipped when attach_diagnostics=false (%q leaked): title=%q desc=%q", secret, storedNoDiag.Title, storedNoDiag.Description)
		}
	}

	// 4. Saved-script debug session missing recorded provenance fails closed instead of trusting store.GetScript!
	server.scriptDebug.mu.Lock()
	server.scriptDebug.sessions["dbg-r2-missing-prov"] = &ScriptDebugSession{
		ID:        "dbg-r2-missing-prov",
		ScriptID:  "scr-r2-bound",
		ProjectID: "proj-r2",
		Protocol:  "http",
		Status:    ScriptDebugFailed,
		Error:     "unsaved-draft-override-secret-leak",
	}
	server.scriptDebug.mu.Unlock()
	missProvRec := makeAuthPost(`{"category":"bug","title":"Missing prov","description":"Check fail-closed","replay_session_id":"dbg-r2-missing-prov"}`, "")
	var missProvOut CreateSupportRequestResponse
	_ = json.Unmarshal(missProvRec.Body.Bytes(), &missProvOut)
	storedMissProv, _ := records.GetAdminSupportRequest(ctx, missProvOut.ID)
	if strings.Contains(storedMissProv.DiagnosticBundleJSON, "unsaved-draft-override-secret-leak") || !strings.Contains(storedMissProv.DiagnosticBundleJSON, "server_diagnostics_withheld") {
		t.Fatalf("saved-script debug session without provenance must fail closed: %s", storedMissProv.DiagnosticBundleJSON)
	}

	// 5. Empty POST with ContentLength == -1 succeeds on /test and /retry (decodeOptionalJSONBody)!
	chunkedTestReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/settings/admin-support/test", io.NopCloser(strings.NewReader("")))
	chunkedTestReq.ContentLength = -1
	chunkedTestReq.Header.Set("X-Auth-Request-User", "dana")
	chunkedTestReq.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
	chunkedTestRec := httptest.NewRecorder()
	server.mux.ServeHTTP(chunkedTestRec, chunkedTestReq)
	if chunkedTestRec.Code != http.StatusOK {
		t.Fatalf("chunked empty POST /test = %d (want 200): %s", chunkedTestRec.Code, chunkedTestRec.Body.String())
	}

	pendingID := newAdminSupportRequestID()
	if err := records.CreateAdminSupportRequest(ctx, &storage.AdminSupportRequest{
		ID:              pendingID,
		Category:        storage.AdminSupportCategoryBug,
		Severity:        storage.AdminSupportSeverityNormal,
		Source:          storage.AdminSupportSourceOperatorUI,
		Status:          storage.AdminSupportStatusOpen,
		DeliveryStatus:  storage.AdminSupportDeliveryFailed,
		ReporterType:    "user",
		ReporterSubject: "dana",
		Title:           "Retry chunked",
		Description:     "Retry with ContentLength=-1",
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatalf("CreateAdminSupportRequest(pending): %v", err)
	}
	chunkedRetryReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/support/requests/"+pendingID+"/retry", io.NopCloser(strings.NewReader("")))
	chunkedRetryReq.ContentLength = -1
	chunkedRetryReq.Header.Set("X-Auth-Request-User", "dana")
	chunkedRetryReq.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
	chunkedRetryRec := httptest.NewRecorder()
	server.mux.ServeHTTP(chunkedRetryRec, chunkedRetryReq)
	if chunkedRetryRec.Code != http.StatusOK {
		t.Fatalf("chunked empty POST /retry = %d (want 200): %s", chunkedRetryRec.Code, chunkedRetryRec.Body.String())
	}
}

func TestAdminSupportRound3Regressions(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "support-r3.db")
	records, err := storage.NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = records.Close() })

	now := time.Now().UTC()
	if err := records.SaveProject(&storage.Project{
		ID:        "proj-r3",
		Name:      "Round3 Project",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	if err := records.SaveApplication(&storage.Application{
		ID:        "app-r3",
		ProjectID: "proj-r3",
		Name:      "Round3 App",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveApplication: %v", err)
	}

	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{Key: bytes.Repeat([]byte{0x61}, 32)})
	if err != nil {
		t.Fatalf("NewLocalAESKeyWrapper: %v", err)
	}
	projectSecretStore := &secretstore.DatabaseStore{Records: records, Wrapper: wrapper}
	appSecretStore := &secretstore.DatabaseStore{Records: storage.ApplicationSecretStorage{SQLiteStore: records}, Wrapper: wrapper}

	ctx := context.Background()
	const (
		projSharedPass = "proj-only-shared-pass-r3"
		appSharedPass  = "app-override-shared-pass-r3"
		pinnedOldPass  = "pinned-pre-rotation-pass-r3"
		liveNewPass    = "live-post-rotation-pass-r3"
		rtOverridePass = "runtime-override-pass-r3"
		dbgOverrideVal = "debug-override-pass-r3"
		scrLiteralVal  = "scr-r3-literal-token-991"
		dbgLiteralVal  = "dbg-r3-literal-token-882"
	)
	if _, err := projectSecretStore.Create(ctx, "proj-r3", "SHARED_BASIC", projSharedPass, "admin"); err != nil {
		t.Fatalf("projectSecretStore.Create(SHARED_BASIC): %v", err)
	}
	if _, err := appSecretStore.Create(ctx, storage.ApplicationSecretScopeID("app-r3"), "SHARED_BASIC", appSharedPass, "admin"); err != nil {
		t.Fatalf("appSecretStore.Create(SHARED_BASIC): %v", err)
	}
	if _, err := projectSecretStore.Create(ctx, "proj-r3", "ROTATED_BASIC", liveNewPass, "admin"); err != nil {
		t.Fatalf("projectSecretStore.Create(ROTATED_BASIC): %v", err)
	}

	appBoundScript := &dsl.Script{
		ID:        "scr-r3-app",
		ProjectID: "proj-r3",
		Name:      "App Scoped Basic Script",
		Protocol:  "http",
		Config: dsl.ScriptConfig{
			HTTP: dsl.HTTPConfig{
				Auth: dsl.AuthConfig{
					Type:     "basic",
					Username: "svc",
					Password: "{{secret.SHARED_BASIC}}",
				},
			},
		},
		Actions: []dsl.Action{
			{Type: "GET", Target: "https://api.r3.example/app", Headers: map[string]string{"X-Script-Token": scrLiteralVal}},
		},
	}
	if err := records.SaveScript(appBoundScript); err != nil {
		t.Fatalf("SaveScript(appBoundScript): %v", err)
	}
	appID := "app-r3"
	if _, _, err := records.ReplaceLibraryAssignment("script", "scr-r3-app", "proj-r3", &appID, nil, 0); err != nil {
		t.Fatalf("ReplaceLibraryAssignment: %v", err)
	}

	projScopedScript := &dsl.Script{
		ID:        "scr-r3-proj",
		ProjectID: "proj-r3",
		Name:      "Project Scoped Basic Script",
		Protocol:  "http",
		Config: dsl.ScriptConfig{
			HTTP: dsl.HTTPConfig{
				Auth: dsl.AuthConfig{
					Type:     "basic",
					Username: "svc",
					Password: "{{secret.SHARED_BASIC}}",
				},
			},
		},
		Actions: []dsl.Action{{Type: "GET", Target: "https://api.r3.example/proj"}},
	}

	server := NewServer(ServerConfig{
		Store:                  records,
		ProjectSecretStore:     projectSecretStore,
		ApplicationSecretStore: appSecretStore,
		MaxConcurrent:          2,
	})
	enableTrustedHeaderAuth(t, server)

	doAdminReq := func(method, path, body string) *httptest.ResponseRecorder {
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, reader)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("X-Auth-Request-User", "dana")
		req.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Finding #5: All 503 responses return actionable public messages rather than writeError's "internal server error".
	disabledCreate := doAdminReq(http.MethodPost, "/api/v1/support/requests", `{"category":"bug","title":"Check 503","description":"Channel disabled"}`)
	if disabledCreate.Code != http.StatusServiceUnavailable || !strings.Contains(disabledCreate.Body.String(), "Administrator support channel is not enabled or not fully configured.") || strings.Contains(disabledCreate.Body.String(), "internal server error") {
		t.Fatalf("expected descriptive 503 on disabled create, got %d: %s", disabledCreate.Code, disabledCreate.Body.String())
	}

	retryTargetID := newAdminSupportRequestID()
	if err := records.CreateAdminSupportRequest(ctx, &storage.AdminSupportRequest{
		ID:              retryTargetID,
		Category:        storage.AdminSupportCategoryBug,
		Severity:        storage.AdminSupportSeverityNormal,
		Source:          storage.AdminSupportSourceOperatorUI,
		Status:          storage.AdminSupportStatusOpen,
		DeliveryStatus:  storage.AdminSupportDeliveryFailed,
		ReporterType:    "user",
		ReporterSubject: "dana",
		Title:           "Pending retry",
		Description:     "Pending retry",
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatalf("CreateAdminSupportRequest: %v", err)
	}
	disabledRetry := doAdminReq(http.MethodPost, "/api/v1/system/support/requests/"+retryTargetID+"/retry", "")
	if disabledRetry.Code != http.StatusServiceUnavailable || !strings.Contains(disabledRetry.Body.String(), "Administrator support channel is not enabled or not fully configured.") || strings.Contains(disabledRetry.Body.String(), "internal server error") {
		t.Fatalf("expected descriptive 503 on disabled retry, got %d: %s", disabledRetry.Code, disabledRetry.Body.String())
	}

	// Enable without storing credentials -> /test returns descriptive 503!
	curSys := server.systemSettingsDomainService().Get()
	curSys.AdminSupport = AdminSupportSettings{
		Enabled:          true,
		DashboardBaseURL: "https://apex.corp.example",
		EntraAuthMode:    adminSupportEntraAuthClientSecret,
		TenantID:         testSupportTenantID,
		ClientID:         testSupportClientID,
	}
	if _, err := server.runner.UpdateSystemSettings(curSys); err != nil {
		t.Fatalf("UpdateSystemSettings incomplete AdminSupport: %v", err)
	}
	incompleteTest := doAdminReq(http.MethodPost, "/api/v1/system/settings/admin-support/test", "")
	if incompleteTest.Code != http.StatusServiceUnavailable || !strings.Contains(incompleteTest.Body.String(), "Admin support channel credentials or Microsoft Entra settings are incomplete.") || strings.Contains(incompleteTest.Body.String(), "internal server error") {
		t.Fatalf("expected descriptive 503 on incomplete /test, got %d: %s", incompleteTest.Code, incompleteTest.Body.String())
	}

	harness := newMockEntraAndTeamsHarness(t)
	configureReadyAdminSupport(t, server, harness, false)

	// Saturate all 4 delivery worker slots -> /test and /retry return descriptive busy 503!
	var releases []func()
	for i := 0; i < adminSupportMaxConcurrentDeliveries; i++ {
		rel, ok := server.tryAcquireAdminSupportDeliverySlot()
		if !ok {
			t.Fatalf("expected slot %d acquisition", i)
		}
		releases = append(releases, rel)
	}
	busyTest := doAdminReq(http.MethodPost, "/api/v1/system/settings/admin-support/test", "")
	busyRetry := doAdminReq(http.MethodPost, "/api/v1/system/support/requests/"+retryTargetID+"/retry", "")
	for _, rel := range releases {
		rel()
	}
	if busyTest.Code != http.StatusServiceUnavailable || !strings.Contains(busyTest.Body.String(), "all admin support webhook delivery workers are currently busy") {
		t.Fatalf("expected descriptive busy 503 on /test, got %d: %s", busyTest.Code, busyTest.Body.String())
	}
	if busyRetry.Code != http.StatusServiceUnavailable || !strings.Contains(busyRetry.Body.String(), "all admin support webhook delivery workers are currently busy") {
		t.Fatalf("expected descriptive busy 503 on /retry, got %d: %s", busyRetry.Code, busyRetry.Body.String())
	}

	// 2. Finding #1 + #3 (replay): Withheld terminal test_id paired with script_id + recorded replay_session_id
	// withholds ONLY run_diagnostics while STILL scrubbing script literals, replay literals, replay override composites,
	// and surviving run RedactionRules, AND retaining replay_diagnostics!
	dbgScript := &dsl.Script{
		ProjectID: "proj-r3",
		Name:      "Draft Replay With Override",
		Protocol:  "http",
		Config: dsl.ScriptConfig{
			HTTP: dsl.HTTPConfig{
				Auth: dsl.AuthConfig{
					Type:     "basic",
					Username: "svc",
					Password: "{{secret.__apexload_override_G0_dbg}}",
				},
			},
		},
		Actions: []dsl.Action{
			{Type: "GET", Target: "https://api.r3.example/dbg", Headers: map[string]string{"X-Dbg-Token": dbgLiteralVal}},
		},
	}
	dbgOverrideComposite := base64.StdEncoding.EncodeToString([]byte("svc:" + dbgOverrideVal))
	server.scriptDebug.mu.Lock()
	server.scriptDebug.sessions["dbg-r3-valid"] = &ScriptDebugSession{
		ID:        "dbg-r3-valid",
		ProjectID: "proj-r3",
		Protocol:  "http",
		Status:    ScriptDebugFailed,
		Error:     fmt.Sprintf("replay failed with %s and Basic %s", dbgLiteralVal, dbgOverrideComposite),
	}
	server.scriptDebug.mu.Unlock()
	server.recordReplaySupportRedaction(
		"dbg-r3-valid",
		dbgScript,
		nil,
		nil,
		nil,
		map[string]string{"__apexload_override_G0_dbg": dbgOverrideVal},
	)

	server.runner.mu.Lock()
	server.runner.tests["run-r3-terminal"] = &ManagedTest{
		ID:                          "run-r3-terminal",
		ProjectID:                   "proj-r3",
		Name:                        "Finished Run",
		Status:                      "FAILED",
		Error:                       "raw-withheld-run-error-r3",
		terminalGroupRuntimeTrimmed: true,
		RuntimeSettings: &RuntimeSettingsOverride{
			RedactionRules: []engine.RedactionRule{
				{Name: "acct", Pattern: `ACCT-[0-9]+`, Replacement: "[ACCT]"},
			},
		},
	}
	server.runner.mu.Unlock()

	pairedBody := fmt.Sprintf(
		`{"category":"bug","title":"Terminal ACCT-501 %s","description":"Leaked %s and %s and Basic %s","test_id":"run-r3-terminal","script_id":"scr-r3-app","replay_session_id":"dbg-r3-valid","client_errors":[{"kind":"err","message":"saw %s and ACCT-502"}]}`,
		scrLiteralVal, scrLiteralVal, dbgLiteralVal, dbgOverrideComposite, scrLiteralVal,
	)
	pairedRec := doAdminReq(http.MethodPost, "/api/v1/support/requests", pairedBody)
	if pairedRec.Code != http.StatusCreated {
		t.Fatalf("paired POST = %d: %s", pairedRec.Code, pairedRec.Body.String())
	}
	var pairedOut CreateSupportRequestResponse
	_ = json.Unmarshal(pairedRec.Body.Bytes(), &pairedOut)
	storedPaired, _ := records.GetAdminSupportRequest(ctx, pairedOut.ID)
	var pairedBundle SupportDiagnosticBundle
	if err := json.Unmarshal([]byte(storedPaired.DiagnosticBundleJSON), &pairedBundle); err != nil {
		t.Fatalf("unmarshal paired bundle: %v", err)
	}
	if pairedBundle.RunDiagnostics != nil || strings.Contains(storedPaired.DiagnosticBundleJSON, "raw-withheld-run-error-r3") {
		t.Fatalf("expected RunDiagnostics withheld for terminal trimmed run, got %s", storedPaired.DiagnosticBundleJSON)
	}
	if pairedBundle.ReplayDiagnostics == nil || pairedBundle.ReplayDiagnostics.SessionID != "dbg-r3-valid" {
		t.Fatalf("expected valid ReplayDiagnostics retained alongside withheld run, got %+v", pairedBundle.ReplayDiagnostics)
	}
	for _, secret := range []string{scrLiteralVal, dbgLiteralVal, dbgOverrideComposite, "ACCT-501", "ACCT-502"} {
		if strings.Contains(storedPaired.Title, secret) || strings.Contains(storedPaired.Description, secret) || strings.Contains(storedPaired.DiagnosticBundleJSON, secret) {
			t.Fatalf("paired request leaked %q when run was withheld: title=%q desc=%q bundle=%s", secret, storedPaired.Title, storedPaired.Description, storedPaired.DiagnosticBundleJSON)
		}
	}

	// 3. Finding #2 + #3 (run): Project-scoped Basic composite vs App-override Basic composite (when len(resolverByApp)==1)
	// AND runtimeSecretValues + pinnedSecrets Basic composites on live runs!
	overrideGroupScript := &dsl.Script{
		ProjectID: "proj-r3",
		Name:      "Runtime Override Basic Group",
		Protocol:  "http",
		Config: dsl.ScriptConfig{
			HTTP: dsl.HTTPConfig{
				Auth: dsl.AuthConfig{
					Type:     "basic",
					Username: "svc",
					Password: "{{secret.__apexload_override_G0_r3}}",
				},
			},
		},
		Actions: []dsl.Action{{Type: "GET", Target: "https://api.r3.example/override"}},
	}
	pinnedGroupScript := &dsl.Script{
		ProjectID: "proj-r3",
		Name:      "Pinned Rotated Basic Group",
		Protocol:  "http",
		Config: dsl.ScriptConfig{
			HTTP: dsl.HTTPConfig{
				Auth: dsl.AuthConfig{
					Type:     "basic",
					Username: "svc",
					Password: "{{secret.ROTATED_BASIC}}",
				},
			},
		},
		Actions: []dsl.Action{{Type: "GET", Target: "https://api.r3.example/pinned"}},
	}

	pinState := &runPinnedSecretState{}
	pinState.setIfAbsent(map[int]map[string]string{
		2: {"ROTATED_BASIC": pinnedOldPass},
	})

	projSharedComposite := base64.StdEncoding.EncodeToString([]byte("svc:" + projSharedPass))
	appSharedComposite := base64.StdEncoding.EncodeToString([]byte("svc:" + appSharedPass))
	rtOverrideComposite := base64.StdEncoding.EncodeToString([]byte("svc:" + rtOverridePass))
	pinnedOldComposite := base64.StdEncoding.EncodeToString([]byte("svc:" + pinnedOldPass))
	liveNewComposite := base64.StdEncoding.EncodeToString([]byte("svc:" + liveNewPass))

	server.runner.mu.Lock()
	server.runner.tests["run-r3-live-composites"] = &ManagedTest{
		ID:            "run-r3-live-composites",
		ProjectID:     "proj-r3",
		Name:          "Queued Composite Run",
		Status:        "QUEUED",
		Error:         fmt.Sprintf("group0 Basic %s | group1 Basic %s | group2 Basic %s", projSharedComposite, rtOverrideComposite, pinnedOldComposite),
		pinnedSecrets: pinState,
		Groups: []TestGroup{
			{Name: "g0-proj", script: projScopedScript},
			{Name: "g1-override", script: overrideGroupScript, runtimeSecretValues: map[string]string{"__apexload_override_G0_r3": rtOverridePass}},
			{Name: "g2-pinned", script: pinnedGroupScript},
		},
	}
	server.runner.mu.Unlock()

	compBody := fmt.Sprintf(
		`{"category":"bug","title":"Composites check","description":"proj Basic %s | app Basic %s | rt Basic %s | pinned Basic %s | live Basic %s","test_id":"run-r3-live-composites","script_id":"scr-r3-app"}`,
		projSharedComposite, appSharedComposite, rtOverrideComposite, pinnedOldComposite, liveNewComposite,
	)
	compRec := doAdminReq(http.MethodPost, "/api/v1/support/requests", compBody)
	if compRec.Code != http.StatusCreated {
		t.Fatalf("composites POST = %d: %s", compRec.Code, compRec.Body.String())
	}
	var compOut CreateSupportRequestResponse
	_ = json.Unmarshal(compRec.Body.Bytes(), &compOut)
	storedComp, _ := records.GetAdminSupportRequest(ctx, compOut.ID)
	for name, token := range map[string]string{
		"projSharedComposite": projSharedComposite,
		"appSharedComposite":  appSharedComposite,
		"rtOverrideComposite": rtOverrideComposite,
		"pinnedOldComposite":  pinnedOldComposite,
		"liveNewComposite":    liveNewComposite,
	} {
		if strings.Contains(storedComp.Description, token) || strings.Contains(storedComp.DiagnosticBundleJSON, token) {
			t.Fatalf("%s (%q) leaked in description=%q or bundle=%s", name, token, storedComp.Description, storedComp.DiagnosticBundleJSON)
		}
	}
}

type failingGetSettingOverlayStore struct {
	*storage.SQLiteStore
	failGetSetting atomic.Bool
}

func (f *failingGetSettingOverlayStore) GetSettingContext(ctx context.Context, key string) (string, error) {
	if f.failGetSetting.Load() && key == adminSupportCredentialsSettingKey {
		return "", fmt.Errorf("simulated transient database lock reading %s", key)
	}
	return f.SQLiteStore.GetSettingContext(ctx, key)
}

func TestAdminSupportRound4Regressions(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "support-r4.db")
	rawSQLite, err := storage.NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = rawSQLite.Close() })

	overlay := &failingGetSettingOverlayStore{SQLiteStore: rawSQLite}
	now := time.Now().UTC()
	if err := rawSQLite.SaveProject(&storage.Project{
		ID:   "proj-r4",
		Name: "Round4 Project",
		Settings: storage.ProjectSettings{
			RedactionRules: []engine.RedactionRule{
				{Name: "secret_tag", Pattern: `TAG-[0-9]+`, Replacement: "[TAG]"},
			},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{Key: bytes.Repeat([]byte{0x77}, 32)})
	if err != nil {
		t.Fatalf("NewLocalAESKeyWrapper: %v", err)
	}
	projectSecretStore := &secretstore.DatabaseStore{Records: rawSQLite, Wrapper: wrapper}
	ctx := context.Background()
	const r4ProjSecret = "r4-project-secret-value-555"
	if _, err := projectSecretStore.Create(ctx, "proj-r4", "R4_SECRET", r4ProjSecret, "admin"); err != nil {
		t.Fatalf("projectSecretStore.Create: %v", err)
	}

	server := NewServer(ServerConfig{
		Store:              overlay,
		ProjectSecretStore: projectSecretStore,
		MaxConcurrent:      2,
	})
	harness := newMockEntraAndTeamsHarness(t)
	configureReadyAdminSupport(t, server, harness, false)
	enableTrustedHeaderAuth(t, server)

	doAdmin := func(method, path, body string) *httptest.ResponseRecorder {
		var r io.Reader
		if body != "" {
			r = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, r)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("X-Auth-Request-User", "dana")
		req.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Finding #6: Transient DB read error on partial PUT or partial DELETE returns 503 WITHOUT wiping sibling credentials!
	overlay.failGetSetting.Store(true)
	partialPut := doAdmin(http.MethodPut, "/api/v1/integrations/admin-support/credentials", `{"client_secret":"rotated-secret-during-outage"}`)
	partialDel := doAdmin(http.MethodDelete, "/api/v1/integrations/admin-support/credentials?target=client_secret", "")
	overlay.failGetSetting.Store(false)
	if partialPut.Code != http.StatusServiceUnavailable || partialDel.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on partial PUT (%d) and partial DELETE (%d) during DB read outage", partialPut.Code, partialDel.Code)
	}
	storedAfterOutage, err := server.loadStoredAdminSupportCredentials(ctx)
	if err != nil {
		t.Fatalf("loadStoredAdminSupportCredentials after outage: %v", err)
	}
	if !storedAdminSupportWebhookValid(storedAfterOutage.Webhook) {
		t.Fatalf("expected sibling stored Webhook to survive DB read error during partial PUT/DELETE, got %+v", storedAfterOutage.Webhook)
	}

	// 2. Finding #1: Orphaned in-memory test/replay referencing a deleted/nonexistent project (when payload.ProjectID == "")
	// is demoted to unverified_context instead of attaching unredacted diagnostics, AND unverified_context is scrubbed by forcedRedactor!
	server.runner.mu.Lock()
	server.runner.tests["run-r4-orphan-proj"] = &ManagedTest{
		ID:        "run-r4-orphan-proj",
		ProjectID: "proj-deleted-ghost",
		Name:      "Ghost Project Run",
		Status:    "FAILED",
		Error:     "orphan-project-unredacted-secret-error",
		Groups:    []TestGroup{{Name: "g1", script: &dsl.Script{ProjectID: "proj-deleted-ghost", Name: "s1", Protocol: "http"}}},
	}
	server.runner.mu.Unlock()

	orphanRec := doAdmin(
		http.MethodPost,
		"/api/v1/support/requests",
		fmt.Sprintf(`{"category":"bug","title":"Orphan check","description":"Check","test_id":"run-r4-orphan-proj"}`),
	)
	if orphanRec.Code != http.StatusCreated {
		t.Fatalf("orphan POST = %d: %s", orphanRec.Code, orphanRec.Body.String())
	}
	var orphanOut CreateSupportRequestResponse
	_ = json.Unmarshal(orphanRec.Body.Bytes(), &orphanOut)
	storedOrphan, _ := rawSQLite.GetAdminSupportRequest(ctx, orphanOut.ID)
	if storedOrphan.ProjectID != "" || storedOrphan.TestID != "" || strings.Contains(storedOrphan.DiagnosticBundleJSON, "orphan-project-unredacted-secret-error") {
		t.Fatalf("expected orphan-project test to be rejected into unverified_context without attaching run_diagnostics, got %+v / %s", storedOrphan, storedOrphan.DiagnosticBundleJSON)
	}

	// Unverified resource ID containing project secret + TAG-99 is scrubbed when valid project_id is supplied!
	unverifiedScrubRec := doAdmin(
		http.MethodPost,
		"/api/v1/support/requests",
		fmt.Sprintf(`{"category":"bug","title":"Unverified scrub","description":"Check","project_id":"proj-r4","script_id":"missing-%s-TAG-99"}`, r4ProjSecret),
	)
	if unverifiedScrubRec.Code != http.StatusCreated {
		t.Fatalf("unverifiedScrub POST = %d: %s", unverifiedScrubRec.Code, unverifiedScrubRec.Body.String())
	}
	var unverifiedScrubOut CreateSupportRequestResponse
	_ = json.Unmarshal(unverifiedScrubRec.Body.Bytes(), &unverifiedScrubOut)
	storedUnverifiedScrub, _ := rawSQLite.GetAdminSupportRequest(ctx, unverifiedScrubOut.ID)
	if strings.Contains(storedUnverifiedScrub.DiagnosticBundleJSON, r4ProjSecret) || strings.Contains(storedUnverifiedScrub.DiagnosticBundleJSON, "TAG-99") {
		t.Fatalf("expected unverified_context to be scrubbed by forcedRedactor, got %s", storedUnverifiedScrub.DiagnosticBundleJSON)
	}

	// 3. Finding #5: PATCH /api/v1/system/support/requests/{id} returns parsed diagnostic_bundle in its 200 OK payload!
	patchRec := doAdmin(
		http.MethodPatch,
		"/api/v1/system/support/requests/"+unverifiedScrubOut.ID,
		`{"expected_status":"open","status":"acknowledged"}`,
	)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH status = %d: %s", patchRec.Code, patchRec.Body.String())
	}
	var patchDetail AdminSupportRequestDetailResponse
	if err := json.Unmarshal(patchRec.Body.Bytes(), &patchDetail); err != nil {
		t.Fatalf("unmarshal PATCH detail: %v", err)
	}
	if patchDetail.DiagnosticBundle == nil || patchDetail.DiagnosticBundle.VerifiedContext.ProjectID != "proj-r4" {
		t.Fatalf("expected PATCH response to preserve DiagnosticBundle, got %+v", patchDetail.DiagnosticBundle)
	}

	// 4. Finding #2: Transport *url.Error on Teams webhook OR Entra token endpoint never leaks webhook URL/host/sig or Tenant ID in delivery_error!
	server.clearAllAdminSupportTokens()
	server.adminSupportHTTPClient = func(timeout time.Duration) *http.Client {
		return &http.Client{
			Timeout: timeout,
			Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				return nil, fmt.Errorf("dial tcp 198.51.100.10:443: i/o timeout while contacting %s", req.URL.String())
			}),
		}
	}
	transportFailRec := doAdmin(http.MethodPost, "/api/v1/support/requests", `{"category":"assistance","title":"Transport leak check","description":"Check URL stripping"}`)
	if transportFailRec.Code != http.StatusCreated {
		t.Fatalf("transportFail POST = %d: %s", transportFailRec.Code, transportFailRec.Body.String())
	}
	var transportFailOut CreateSupportRequestResponse
	_ = json.Unmarshal(transportFailRec.Body.Bytes(), &transportFailOut)
	if transportFailOut.DeliveryStatus != storage.AdminSupportDeliveryFailed {
		t.Fatalf("expected failed delivery_status, got %q", transportFailOut.DeliveryStatus)
	}
	for _, forbidden := range []string{testSupportTenantID, testSupportClientID, harness.server.URL, "oauth2/v2.0/token", "workflows/teams-trigger"} {
		if strings.Contains(transportFailOut.DeliveryError, forbidden) {
			t.Fatalf("delivery_error leaked %q on Entra transport failure: %s", forbidden, transportFailOut.DeliveryError)
		}
	}

	// Now let Entra token succeed and fail the Teams Workflows webhook transport (*url.Error with full URL + query)!
	baseTransport := harness.server.Client().Transport
	server.adminSupportHTTPClient = func(timeout time.Duration) *http.Client {
		return &http.Client{
			Timeout: timeout,
			Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				if strings.Contains(req.URL.Path, "/oauth2/v2.0/token") {
					return baseTransport.RoundTrip(req)
				}
				return nil, fmt.Errorf("dial tcp 198.51.100.20:443: connection reset by peer")
			}),
		}
	}
	webhookTransportFailRec := doAdmin(http.MethodPost, "/api/v1/support/requests", `{"category":"assistance","title":"Webhook transport leak check","description":"Check webhook URL stripping"}`)
	if webhookTransportFailRec.Code != http.StatusCreated {
		t.Fatalf("webhookTransportFail POST = %d: %s", webhookTransportFailRec.Code, webhookTransportFailRec.Body.String())
	}
	var webhookTransportFailOut CreateSupportRequestResponse
	_ = json.Unmarshal(webhookTransportFailRec.Body.Bytes(), &webhookTransportFailOut)
	for _, forbidden := range []string{harness.server.URL, "workflows/teams-trigger", "127.0.0.1"} {
		if strings.Contains(webhookTransportFailOut.DeliveryError, forbidden) {
			t.Fatalf("delivery_error leaked %q on Teams webhook transport failure: %s", forbidden, webhookTransportFailOut.DeliveryError)
		}
	}

	// 5. PUT /api/v1/system/settings normalizes AdminSupport fields before persisting and returning live settings!
	getSysRec := doAdmin(http.MethodGet, "/api/v1/system/settings", "")
	if getSysRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/system/settings = %d: %s", getSysRec.Code, getSysRec.Body.String())
	}
	unnormalizedSys := server.systemSettingsDomainService().Get()
	unnormalizedSys.AdminSupport = AdminSupportSettings{
		Enabled:          true,
		DashboardBaseURL: "https://apexload.corp.example///",
		EntraAuthMode:    "Client-Secret",
		TenantID:         strings.ToUpper(testSupportTenantID),
		ClientID:         strings.ToUpper(testSupportClientID),
		AuthBaseURL:      "",
		Scope:            "",
		RetentionDays:    0,
	}
	sysJSON, _ := json.Marshal(unnormalizedSys)
	putSysReq := httptest.NewRequest(http.MethodPut, "/api/v1/system/settings", bytes.NewReader(sysJSON))
	putSysReq.Header.Set("Content-Type", "application/json")
	putSysReq.Header.Set("If-Match", getSysRec.Header().Get("ETag"))
	putSysReq.Header.Set("X-Auth-Request-User", "dana")
	putSysReq.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
	putSysRec := httptest.NewRecorder()
	server.mux.ServeHTTP(putSysRec, putSysReq)
	if putSysRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/system/settings = %d: %s", putSysRec.Code, putSysRec.Body.String())
	}
	var savedSys SystemSettings
	if err := json.Unmarshal(putSysRec.Body.Bytes(), &savedSys); err != nil {
		t.Fatalf("unmarshal PUT /api/v1/system/settings: %v", err)
	}
	if savedSys.AdminSupport.EntraAuthMode != adminSupportEntraAuthClientSecret ||
		savedSys.AdminSupport.TenantID != testSupportTenantID ||
		savedSys.AdminSupport.DashboardBaseURL != "https://apexload.corp.example" ||
		savedSys.AdminSupport.AuthBaseURL != defaultAdminSupportAuthBaseURL ||
		savedSys.AdminSupport.Scope != defaultAdminSupportScope ||
		savedSys.AdminSupport.RetentionDays != defaultAdminSupportRetentionDays {
		t.Fatalf("expected PUT /api/v1/system/settings to return normalized AdminSupport, got %+v", savedSys.AdminSupport)
	}
}

func TestAdminSupportRound7HydrationHAFollowerAndDesktopJSONScrubbing(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "support-r7.db")
	records, err := storage.NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = records.Close() })

	now := time.Now().UTC()
	if err := records.SaveProject(&storage.Project{
		ID:   "proj-r7",
		Name: "Round7 Project",
		Settings: storage.ProjectSettings{
			RedactionRules: []engine.RedactionRule{
				{Name: "greedy_tok", Pattern: `token=[^ ]+`, Replacement: "[REDACTED_TOK]"},
			},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{Key: bytes.Repeat([]byte{0x44}, 32)})
	if err != nil {
		t.Fatalf("NewLocalAESKeyWrapper: %v", err)
	}
	projectSecretStore := &secretstore.DatabaseStore{Records: records, Wrapper: wrapper}
	ctx := context.Background()
	const (
		rotatedOldVal = "ha-pre-rotation-secret-v1"
		rotatedNewVal = "ha-post-rotation-secret-v2"
	)
	if _, err := projectSecretStore.Create(ctx, "proj-r7", "HA_API_KEY", rotatedNewVal, "admin"); err != nil {
		t.Fatalf("projectSecretStore.Create: %v", err)
	}

	haSecretScript := &dsl.Script{
		ID:        "scr-r7-ha",
		ProjectID: "proj-r7",
		Name:      "HA Secret Script",
		Protocol:  "http",
		Config: dsl.ScriptConfig{
			HTTP: dsl.HTTPConfig{
				Auth: dsl.AuthConfig{
					Type:     "basic",
					Username: "svc",
					Password: "{{secret.HA_API_KEY}}",
				},
			},
		},
		Actions: []dsl.Action{{Type: "GET", Target: "https://api.r7.example/ha"}},
	}
	if err := records.SaveScript(haSecretScript); err != nil {
		t.Fatalf("SaveScript(haSecretScript): %v", err)
	}

	server := NewServer(ServerConfig{
		Store:              records,
		ProjectSecretStore: projectSecretStore,
		MaxConcurrent:      2,
	})
	server.runner.continuityKeyWrapper = wrapper
	harness := newMockEntraAndTeamsHarness(t)
	configureReadyAdminSupport(t, server, harness, false)
	enableTrustedHeaderAuth(t, server)

	var reqSeq atomic.Int32
	postSupport := func(body string) SupportDiagnosticBundle {
		t.Helper()
		n := reqSeq.Add(1)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Auth-Request-User", fmt.Sprintf("dana-r7-%d", n))
		req.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("POST /api/v1/support/requests = %d: %s", rec.Code, rec.Body.String())
		}
		var out CreateSupportRequestResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		stored, err := records.GetAdminSupportRequest(ctx, out.ID)
		if err != nil {
			t.Fatalf("GetAdminSupportRequest: %v", err)
		}
		var bundle SupportDiagnosticBundle
		if err := json.Unmarshal([]byte(stored.DiagnosticBundleJSON), &bundle); err != nil {
			t.Fatalf("unmarshal bundle: %v", err)
		}
		return bundle
	}

	// 1. Finding #1: Non-terminal test with runtimeHydrationError or storedRuntimeSettingsError fails closed!
	plainScript := &dsl.Script{
		ProjectID: "proj-r7",
		Name:      "Hydration Broken Script",
		Protocol:  "http",
		Actions:   []dsl.Action{{Type: "GET", Target: "https://api.r7.example/ping"}},
	}
	server.runner.mu.Lock()
	server.runner.tests["run-r7-hydration-err"] = &ManagedTest{
		ID:                    "run-r7-hydration-err",
		ProjectID:             "proj-r7",
		Name:                  "Broken Hydration Run",
		Status:                "RUNNING",
		Error:                 "unrecovered-legacy-override-secret-r7",
		executionFence:        "local-owner",
		runtimeHydrationError: "failed to compile restored runtime overrides",
		Groups:                []TestGroup{{Name: "g1", script: plainScript}},
	}
	server.runner.tests["run-r7-settings-err"] = &ManagedTest{
		ID:                         "run-r7-settings-err",
		ProjectID:                  "proj-r7",
		Name:                       "Broken Stored Settings Run",
		Status:                     "PAUSED",
		Error:                      "unrecovered-root-settings-secret-r7",
		executionFence:             "local-owner",
		storedRuntimeSettingsError: "corrupt runtime_settings json",
		Groups:                     []TestGroup{{Name: "g1", script: plainScript}},
	}
	server.runner.mu.Unlock()

	hydBundle := postSupport(`{"category":"bug","title":"Hydration error check","description":"Check fail-closed","test_id":"run-r7-hydration-err"}`)
	if hydBundle.RunDiagnostics != nil || !strings.Contains(strings.Join(hydBundle.TruncationNotes, ","), "server_diagnostics_withheld") {
		t.Fatalf("expected runtimeHydrationError run to fail closed, got %+v / notes=%v", hydBundle.RunDiagnostics, hydBundle.TruncationNotes)
	}
	setErrBundle := postSupport(`{"category":"bug","title":"Settings error check","description":"Check fail-closed","test_id":"run-r7-settings-err"}`)
	if setErrBundle.RunDiagnostics != nil || !strings.Contains(strings.Join(setErrBundle.TruncationNotes, ","), "server_diagnostics_withheld") {
		t.Fatalf("expected storedRuntimeSettingsError run to fail closed, got %+v / notes=%v", setErrBundle.RunDiagnostics, setErrBundle.TruncationNotes)
	}

	// 2. Finding #2: HA follower (leadership != nil, liveLocally == false, in-memory pinnedSecrets empty):
	//    (a) WITH ContinuityCheckpoint recovers pre-rotation pinned secret + composite and scrubs RunDiagnostics!
	//    (b) WITHOUT ContinuityCheckpoint when script references {{secret.HA_API_KEY}} fails closed!
	oldBasic := base64.StdEncoding.EncodeToString([]byte("svc:" + rotatedOldVal))
	pinnedCipher, pinnedKey, err := sealRunPinnedSecrets(ctx, wrapper, "run-r7-ha-checkpoint", map[int]map[string]string{
		0: {"HA_API_KEY": rotatedOldVal},
	})
	if err != nil {
		t.Fatalf("sealRunPinnedSecrets: %v", err)
	}
	checkpointJSON, err := json.Marshal(runContinuityCheckpoint{
		Version:                runContinuityCheckpointVersion,
		PinnedSecretCiphertext: pinnedCipher,
		PinnedSecretKey:        pinnedKey,
	})
	if err != nil {
		t.Fatalf("marshal checkpoint: %v", err)
	}

	startedAt := now.Add(-1 * time.Minute)
	groupsJSON, _ := json.Marshal([]TestGroup{{Name: "g1", ScriptID: "scr-r7-ha"}})
	var rawGroups any
	_ = json.Unmarshal(groupsJSON, &rawGroups)

	if err := records.SaveTest(&storage.TestRecord{
		ID:          "run-r7-ha-checkpoint",
		ProjectID:   "proj-r7",
		Name:        "HA Follower Checkpoint Run",
		Status:      "RUNNING",
		StartTime:   startedAt,
		StartedAt:   &startedAt,
		Error:       fmt.Sprintf("upstream rejected %s and Basic %s", rotatedOldVal, oldBasic),
		Groups:      rawGroups,
		TotalVUsers: 10,
	}); err != nil {
		t.Fatalf("SaveTest(checkpoint): %v", err)
	}
	if err := records.SaveTest(&storage.TestRecord{
		ID:          "run-r7-ha-unpinned",
		ProjectID:   "proj-r7",
		Name:        "HA Follower Unpinned Run",
		Status:      "RUNNING",
		StartTime:   startedAt,
		StartedAt:   &startedAt,
		Error:       fmt.Sprintf("upstream rejected %s", rotatedOldVal),
		Groups:      rawGroups,
		TotalVUsers: 10,
	}); err != nil {
		t.Fatalf("SaveTest(unpinned): %v", err)
	}
	if acquired, err := records.TryAcquireSchedulerLease(executionLeaseName, "leader-r7", now, time.Minute); err != nil || !acquired {
		t.Fatalf("TryAcquireSchedulerLease = (%v, %v)", acquired, err)
	}
	if res, err := records.UpdateTestContinuityCheckpointIfLeaseHeld("run-r7-ha-checkpoint", string(checkpointJSON), executionLeaseName, "leader-r7"); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("UpdateTestContinuityCheckpointIfLeaseHeld = (%q, %v)", res, err)
	}
	server.runner.leadership = newExecutionLeadership(records, "follower-r7")

	haCkptBundle := postSupport(`{"category":"bug","title":"HA checkpoint check","description":"Check checkpoint recovery","test_id":"run-r7-ha-checkpoint"}`)
	if haCkptBundle.RunDiagnostics == nil {
		t.Fatalf("expected HA follower run with valid ContinuityCheckpoint to attach scrubbed RunDiagnostics, got notes=%v", haCkptBundle.TruncationNotes)
	}
	if strings.Contains(haCkptBundle.RunDiagnostics.FailureReason, rotatedOldVal) || strings.Contains(haCkptBundle.RunDiagnostics.FailureReason, oldBasic) {
		t.Fatalf("expected ContinuityCheckpoint pinned secret & Basic composite scrubbed, got %q", haCkptBundle.RunDiagnostics.FailureReason)
	}

	haUnpinnedBundle := postSupport(`{"category":"bug","title":"HA unpinned check","description":"Check HA follower fail-closed","test_id":"run-r7-ha-unpinned"}`)
	if haUnpinnedBundle.RunDiagnostics != nil || !strings.Contains(strings.Join(haUnpinnedBundle.TruncationNotes, ","), "server_diagnostics_withheld") {
		t.Fatalf("expected HA follower run without ContinuityCheckpoint to fail closed when referencing {{secret.*}}, got %+v", haUnpinnedBundle.RunDiagnostics)
	}

	// 3. Finding #3: desktop_diagnostics walks string leaves/keys instead of running greedy regex over serialized JSON syntax!
	desktopBundle := postSupport(`{
		"category":"assistance",
		"title":"Desktop JSON scrub check",
		"description":"Verify greedy regex does not eat JSON quotes",
		"project_id":"proj-r7",
		"desktop_diagnostics":{
			"note":"prefix token=abc123",
			"nested":[{"api_key":"short-val","endpoint":"https://alice:pw99@internal.r7.example/v1?sig=secret"}]
		}
	}`)
	if desktopBundle.ClientReported.DesktopDiagnostics == nil {
		t.Fatalf("expected desktop_diagnostics to remain valid JSON rather than nil when greedy RedactionRule matches tail of string")
	}
	if gotNote, _ := desktopBundle.ClientReported.DesktopDiagnostics["note"].(string); gotNote != "prefix [REDACTED_TOK]" {
		t.Fatalf("desktop_diagnostics.note = %q, want %q", gotNote, "prefix [REDACTED_TOK]")
	}
	diagRaw, _ := json.Marshal(desktopBundle.ClientReported.DesktopDiagnostics)
	for _, secret := range []string{"abc123", "short-val", "pw99"} {
		if strings.Contains(string(diagRaw), secret) {
			t.Fatalf("desktop_diagnostics leaked %q: %s", secret, string(diagRaw))
		}
	}

	// 4. Round 8 Finding #1: Pre-RUNNING / post-shakeout runs (SHAKEOUT_REVIEW in non-HA post-restart mode,
	//    INITIALIZING on HA follower, and post-shakeout QUEUED with StartAuthorization.ScriptShakeoutPass != nil)
	//    fail closed when !liveLocally and !hasPinned for referenced {{secret.*}}!
	server.runner.leadership = nil // single-controller post-restart mode
	server.runner.mu.Lock()
	server.runner.tests["run-r8-shakeout-review"] = &ManagedTest{
		ID:            "run-r8-shakeout-review",
		ProjectID:     "proj-r7",
		Name:          "Restarted Shakeout Review Run",
		Status:        "SHAKEOUT_REVIEW",
		Error:         fmt.Sprintf("shakeout failed with %s", rotatedOldVal),
		pinnedSecrets: &runPinnedSecretState{},
		Groups:        []TestGroup{{Name: "g1", script: haSecretScript}},
	}
	server.runner.mu.Unlock()
	shakeoutRevBundle := postSupport(`{"category":"bug","title":"Shakeout review check","description":"Check post-restart SHAKEOUT_REVIEW fail-closed","test_id":"run-r8-shakeout-review"}`)
	if shakeoutRevBundle.RunDiagnostics != nil || !strings.Contains(strings.Join(shakeoutRevBundle.TruncationNotes, ","), "server_diagnostics_withheld") {
		t.Fatalf("expected post-restart SHAKEOUT_REVIEW run without pinned secrets to fail closed, got %+v", shakeoutRevBundle.RunDiagnostics)
	}

	startAuth := QueuedStartAuthorization{
		ScriptShakeoutPass: &ScriptShakeoutPassEvidence{
			PassedAt:       now.Add(-2 * time.Minute),
			EvidenceSHA256: "deadbeef",
		},
	}
	if err := records.SaveTest(&storage.TestRecord{
		ID:          "run-r8-ha-initializing",
		ProjectID:   "proj-r7",
		Name:        "HA Initializing Run",
		Status:      "INITIALIZING",
		StartTime:   now.Add(-30 * time.Second),
		Error:       fmt.Sprintf("init error with %s", rotatedOldVal),
		Groups:      rawGroups,
		TotalVUsers: 10,
	}); err != nil {
		t.Fatalf("SaveTest(initializing): %v", err)
	}
	if err := records.SaveTest(&storage.TestRecord{
		ID:                 "run-r8-ha-post-shakeout-queued",
		ProjectID:          "proj-r7",
		Name:               "HA Post-Shakeout Queued Run",
		Status:             "QUEUED",
		StartTime:          now.Add(-45 * time.Second),
		StartAuthorization: startAuth,
		Error:              fmt.Sprintf("queued after shakeout with %s", rotatedOldVal),
		Groups:             rawGroups,
		TotalVUsers:        10,
	}); err != nil {
		t.Fatalf("SaveTest(post-shakeout-queued): %v", err)
	}
	server.runner.leadership = newExecutionLeadership(records, "follower-r8")
	server.runner.haTestRefresh.expire()

	initBundle := postSupport(`{"category":"bug","title":"HA init check","description":"Check INITIALIZING fail-closed","test_id":"run-r8-ha-initializing"}`)
	if initBundle.RunDiagnostics != nil || !strings.Contains(strings.Join(initBundle.TruncationNotes, ","), "server_diagnostics_withheld") {
		t.Fatalf("expected HA INITIALIZING run without pinned secrets to fail closed, got %+v", initBundle.RunDiagnostics)
	}
	queuedBundle := postSupport(`{"category":"bug","title":"HA post-shakeout queued check","description":"Check post-shakeout QUEUED fail-closed","test_id":"run-r8-ha-post-shakeout-queued"}`)
	if queuedBundle.RunDiagnostics != nil || !strings.Contains(strings.Join(queuedBundle.TruncationNotes, ","), "server_diagnostics_withheld") {
		t.Fatalf("expected HA post-shakeout QUEUED run without pinned secrets to fail closed, got %+v", queuedBundle.RunDiagnostics)
	}

	// 5. Round 8 Finding #2: Stale local execution handle (cancel != nil) retained in tr.tests[id] across a
	//    delete/recreate race fails closed on identity mismatch instead of reading stale incarnation 1!
	inc2Start := now.Add(2 * time.Minute)
	if err := records.SaveTest(&storage.TestRecord{
		ID:          "run-r8-recreated",
		ProjectID:   "proj-r7",
		Name:        "Recreated Incarnation 2",
		Status:      "RUNNING",
		StartTime:   inc2Start,
		StartedAt:   &inc2Start,
		Error:       fmt.Sprintf("incarnation 2 leaked %s", rotatedOldVal),
		Groups:      rawGroups,
		TotalVUsers: 10,
	}); err != nil {
		t.Fatalf("SaveTest(recreated): %v", err)
	}
	stalePin := &runPinnedSecretState{}
	stalePin.setIfAbsent(map[int]map[string]string{0: {"HA_API_KEY": "incarnation-1-wrong-secret"}})
	_, staleCancel := context.WithCancel(context.Background())
	t.Cleanup(staleCancel)

	// Force haTestRefresh recent so GetTest("run-r8-recreated") hits getTestSnapshot's per-ID store fallback
	// while retaining the stale cancel!=nil handle in tr.tests["run-r8-recreated"]!
	server.runner.haTestRefresh.markFresh(time.Now())
	server.runner.mu.Lock()
	server.runner.tests["run-r8-recreated"] = &ManagedTest{
		ID:            "run-r8-recreated",
		ProjectID:     "proj-r7",
		Name:          "Stale Incarnation 1",
		Status:        "STOPPING",
		CreatedAt:     now.Add(-10 * time.Minute),
		cancel:        staleCancel,
		pinnedSecrets: stalePin,
		Groups:        []TestGroup{{Name: "g1", script: plainScript}},
	}
	server.runner.mu.Unlock()

	recreatedBundle := postSupport(`{"category":"bug","title":"Stale handle race check","description":"Check incarnation identity mismatch","test_id":"run-r8-recreated"}`)
	if recreatedBundle.RunDiagnostics != nil || !strings.Contains(strings.Join(recreatedBundle.TruncationNotes, ","), "server_diagnostics_withheld") {
		t.Fatalf("expected stale local handle incarnation mismatch to fail closed, got %+v", recreatedBundle.RunDiagnostics)
	}
}

type failingGetScriptOverlayStore struct {
	*storage.SQLiteStore
	failScriptID     atomic.Value
	notFoundScriptID atomic.Value
}

func (f *failingGetScriptOverlayStore) GetScript(id string) (*dsl.Script, error) {
	if target, _ := f.failScriptID.Load().(string); target != "" && id == target {
		return nil, fmt.Errorf("simulated transient database error loading script %s", id)
	}
	if missing, _ := f.notFoundScriptID.Load().(string); missing != "" && id == missing {
		return nil, sql.ErrNoRows
	}
	return f.SQLiteStore.GetScript(id)
}

func TestAdminSupportRound9StoppingAndReplayGetScriptFailures(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "support-r9.db")
	rawSQLite, err := storage.NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = rawSQLite.Close() })

	now := time.Now().UTC()
	if err := rawSQLite.SaveProject(&storage.Project{
		ID:        "proj-r9",
		Name:      "Round9 Project",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	if err := rawSQLite.SaveApplication(&storage.Application{
		ID:        "app-r9",
		ProjectID: "proj-r9",
		Name:      "Round9 App",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveApplication: %v", err)
	}

	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{Key: bytes.Repeat([]byte{0x59}, 32)})
	if err != nil {
		t.Fatalf("NewLocalAESKeyWrapper: %v", err)
	}
	projectSecretStore := &secretstore.DatabaseStore{Records: rawSQLite, Wrapper: wrapper}
	appSecretStore := &secretstore.DatabaseStore{Records: storage.ApplicationSecretStorage{SQLiteStore: rawSQLite}, Wrapper: wrapper}
	ctx := context.Background()
	const (
		rotatedStopSecret = "r9-pre-rotation-stopping-secret"
		appSecretR9       = "r9-app-secret-value-999"
	)
	if _, err := projectSecretStore.Create(ctx, "proj-r9", "STOP_KEY", "r9-post-rotation-secret", "admin"); err != nil {
		t.Fatalf("projectSecretStore.Create: %v", err)
	}
	if _, err := appSecretStore.Create(ctx, storage.ApplicationSecretScopeID("app-r9"), "APP_ONLY", appSecretR9, "admin"); err != nil {
		t.Fatalf("appSecretStore.Create: %v", err)
	}

	stopScript := &dsl.Script{
		ID:        "scr-r9-stop",
		ProjectID: "proj-r9",
		Name:      "Stopping Secret Script",
		Protocol:  "http",
		Config: dsl.ScriptConfig{
			HTTP: dsl.HTTPConfig{
				Auth: dsl.AuthConfig{Type: "bearer", Token: "{{secret.STOP_KEY}}"},
			},
		},
		Actions: []dsl.Action{{Type: "GET", Target: "https://api.r9.example/stop"}},
	}
	replayAppScript := &dsl.Script{
		ID:        "scr-r9-replay-app",
		ProjectID: "proj-r9",
		Name:      "Replay App Script",
		Protocol:  "http",
		Actions:   []dsl.Action{{Type: "GET", Target: "https://api.r9.example/replay"}},
	}
	if err := rawSQLite.SaveScript(stopScript); err != nil {
		t.Fatalf("SaveScript(stopScript): %v", err)
	}
	if err := rawSQLite.SaveScript(replayAppScript); err != nil {
		t.Fatalf("SaveScript(replayAppScript): %v", err)
	}
	appID := "app-r9"
	if _, _, err := rawSQLite.ReplaceLibraryAssignment("script", "scr-r9-replay-app", "proj-r9", &appID, nil, 0); err != nil {
		t.Fatalf("ReplaceLibraryAssignment: %v", err)
	}

	overlay := &failingGetScriptOverlayStore{SQLiteStore: rawSQLite}
	server := NewServer(ServerConfig{
		Store:                  overlay,
		ProjectSecretStore:     projectSecretStore,
		ApplicationSecretStore: appSecretStore,
		MaxConcurrent:          2,
	})
	harness := newMockEntraAndTeamsHarness(t)
	configureReadyAdminSupport(t, server, harness, false)
	enableTrustedHeaderAuth(t, server)

	var seq atomic.Int32
	sendReq := func(body string) *httptest.ResponseRecorder {
		n := seq.Add(1)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Auth-Request-User", fmt.Sprintf("dana-r9-%d", n))
		req.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
		rec := httptest.NewRecorder()
		server.mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Round 9 Finding #1: Reconciled STOPPING (executionFence != "") AND failed-adoption STOPPING
	//    (cancel != nil, executionCtx != nil, executionFence != "") without pinnedSecrets fail closed!
	execCtx, execCancel := context.WithCancel(context.Background())
	t.Cleanup(execCancel)
	server.runner.mu.Lock()
	server.runner.tests["run-r9-reconciled-stopping"] = &ManagedTest{
		ID:             "run-r9-reconciled-stopping",
		ProjectID:      "proj-r9",
		Name:           "Reconciled Stopping Run",
		Status:         "STOPPING",
		executionFence: "leader-epoch-1",
		Error:          "reconciled stopping leaked " + rotatedStopSecret,
		pinnedSecrets:  &runPinnedSecretState{},
		Groups:         []TestGroup{{Name: "g1", script: stopScript}},
	}
	server.runner.tests["run-r9-failed-adoption-stopping"] = &ManagedTest{
		ID:             "run-r9-failed-adoption-stopping",
		ProjectID:      "proj-r9",
		Name:           "Failed Adoption Stopping Run",
		Status:         "STOPPING",
		executionFence: "leader-epoch-2",
		executionCtx:   execCtx,
		cancel:         execCancel,
		Error:          "failed adoption stopping leaked " + rotatedStopSecret,
		pinnedSecrets:  &runPinnedSecretState{},
		Groups:         []TestGroup{{Name: "g1", script: stopScript}},
	}
	server.runner.mu.Unlock()

	for _, runID := range []string{"run-r9-reconciled-stopping", "run-r9-failed-adoption-stopping"} {
		rec := sendReq(fmt.Sprintf(`{"category":"bug","title":"Check %s","description":"Fail-closed check","test_id":%q}`, runID, runID))
		if rec.Code != http.StatusCreated {
			t.Fatalf("%s POST = %d: %s", runID, rec.Code, rec.Body.String())
		}
		var out CreateSupportRequestResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		stored, _ := rawSQLite.GetAdminSupportRequest(ctx, out.ID)
		if strings.Contains(stored.DiagnosticBundleJSON, rotatedStopSecret) || !strings.Contains(stored.DiagnosticBundleJSON, "server_diagnostics_withheld") {
			t.Fatalf("expected %s without pinnedSecrets to fail closed, got %s", runID, stored.DiagnosticBundleJSON)
		}
	}

	// 2. Round 9 Finding #2: Transient GetScript error on replay_session_id fails closed:
	//    - attach_diagnostics: false -> returns 503 instead of skipping baselineAppIDs!
	//    - Deleted script in store (sql.ErrNoRows) with prov.scripts still scrubs appSecretR9 when attach_diagnostics: false!
	server.scriptDebug.mu.Lock()
	server.scriptDebug.sessions["dbg-r9-app"] = &ScriptDebugSession{
		ID:        "dbg-r9-app",
		ScriptID:  "scr-r9-replay-app",
		ProjectID: "proj-r9",
		Protocol:  "http",
		Status:    ScriptDebugFailed,
		Error:     "replay error",
	}
	server.scriptDebug.mu.Unlock()
	server.recordReplaySupportRedaction("dbg-r9-app", replayAppScript, nil, nil, nil, nil)

	overlay.failScriptID.Store("scr-r9-replay-app")
	noDiagErrRec := sendReq(fmt.Sprintf(`{"category":"bug","title":"Transient DB err %s","description":"Check 503","replay_session_id":"dbg-r9-app","attach_diagnostics":false}`, appSecretR9))
	withDiagErrRec := sendReq(fmt.Sprintf(`{"category":"bug","title":"Transient DB err %s","description":"Check 503","replay_session_id":"dbg-r9-app","attach_diagnostics":true}`, appSecretR9))
	if noDiagErrRec.Code != http.StatusServiceUnavailable || withDiagErrRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when GetScript fails on replay_session_id, got noDiag=%d withDiag=%d", noDiagErrRec.Code, withDiagErrRec.Code)
	}
	overlay.failScriptID.Store("")

	// Simulate sql.ErrNoRows on GetScript -> prov.scripts still contributes app-r9 to baselineAppIDs!
	overlay.notFoundScriptID.Store("scr-r9-replay-app")
	deletedNoDiagRec := sendReq(fmt.Sprintf(`{"category":"bug","title":"Deleted script %s","description":"Leaked %s","replay_session_id":"dbg-r9-app","attach_diagnostics":false}`, appSecretR9, appSecretR9))
	overlay.notFoundScriptID.Store("")
	if deletedNoDiagRec.Code != http.StatusCreated {
		t.Fatalf("deletedNoDiag POST = %d: %s", deletedNoDiagRec.Code, deletedNoDiagRec.Body.String())
	}
	var deletedOut CreateSupportRequestResponse
	_ = json.Unmarshal(deletedNoDiagRec.Body.Bytes(), &deletedOut)
	storedDeleted, _ := rawSQLite.GetAdminSupportRequest(ctx, deletedOut.ID)
	if strings.Contains(storedDeleted.Title, appSecretR9) || strings.Contains(storedDeleted.Description, appSecretR9) {
		t.Fatalf("expected prov.scripts to contribute app-r9 baseline secret redaction after script deletion: title=%q desc=%q", storedDeleted.Title, storedDeleted.Description)
	}
}

func TestAdminSupportRound11HADurableIdempotency(t *testing.T) {
	rawSQLite, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r11-ha-idem.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = rawSQLite.Close() })

	serverA := NewServer(ServerConfig{Store: rawSQLite, MaxConcurrent: 2})
	harness := newMockEntraAndTeamsHarness(t)
	updatedSettings := configureReadyAdminSupport(t, serverA, harness, false)
	enableTrustedHeaderAuth(t, serverA)

	// Second independent replica sharing SQLiteStore + key wrapper (zero shared in-memory maps).
	serverB := NewServer(ServerConfig{Store: rawSQLite, MaxConcurrent: 2})
	serverB.clusterSecretWrapper = serverA.clusterSecretWrapper
	serverB.adminSupportHTTPClient = serverA.adminSupportHTTPClient
	if _, err := serverB.runner.UpdateSystemSettings(updatedSettings); err != nil {
		t.Fatalf("serverB.UpdateSystemSettings: %v", err)
	}
	enableTrustedHeaderAuth(t, serverB)

	send := func(srv *Server, user, key, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Auth-Request-User", user)
		req.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Multiple or blank Idempotency-Key headers are rejected with 400.
	multiReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(`{"category":"bug","title":"Multi","description":"Multi"}`))
	multiReq.Header.Set("Content-Type", "application/json")
	multiReq.Header.Set("X-Auth-Request-User", "dana-r11")
	multiReq.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
	multiReq.Header.Add("Idempotency-Key", "idem-1")
	multiReq.Header.Add("Idempotency-Key", "idem-2")
	multiRec := httptest.NewRecorder()
	serverA.mux.ServeHTTP(multiRec, multiReq)
	if multiRec.Code != http.StatusBadRequest {
		t.Fatalf("multiple Idempotency-Key headers status = %d, want 400", multiRec.Code)
	}

	blankReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(`{"category":"bug","title":"Blank","description":"Blank"}`))
	blankReq.Header.Set("Content-Type", "application/json")
	blankReq.Header.Set("X-Auth-Request-User", "dana-r11")
	blankReq.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
	blankReq.Header.Set("Idempotency-Key", "   ")
	blankRec := httptest.NewRecorder()
	serverA.mux.ServeHTTP(blankRec, blankReq)
	if blankRec.Code != http.StatusBadRequest {
		t.Fatalf("blank Idempotency-Key header status = %d, want 400", blankRec.Code)
	}

	// 2. Create on serverA, replay identical request on serverB -> 201 + Idempotent-Replayed: true + 1 webhook call!
	const body1 = `{"category":"bug","severity":"high","title":"HA idempotent support request","description":"Created on replica A, replayed on replica B"}`
	webhooksBefore := harness.webhookCalls.Load()
	recA := send(serverA, "dana-r11", "ha-idem-key-001", body1)
	if recA.Code != http.StatusCreated || recA.Header().Get("Idempotent-Replayed") != "" {
		t.Fatalf("serverA initial create = %d (replayed=%q): %s", recA.Code, recA.Header().Get("Idempotent-Replayed"), recA.Body.String())
	}
	var outA CreateSupportRequestResponse
	_ = json.Unmarshal(recA.Body.Bytes(), &outA)

	recB := send(serverB, "dana-r11", "ha-idem-key-001", body1)
	if recB.Code != http.StatusCreated || recB.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("serverB replay = %d (replayed=%q): %s", recB.Code, recB.Header().Get("Idempotent-Replayed"), recB.Body.String())
	}
	var outB CreateSupportRequestResponse
	_ = json.Unmarshal(recB.Body.Bytes(), &outB)
	if outB.ID != outA.ID || outB.DeliveryStatus != storage.AdminSupportDeliveryAccepted {
		t.Fatalf("serverB replay response = %+v, want ID=%q accepted", outB, outA.ID)
	}
	if got := harness.webhookCalls.Load() - webhooksBefore; got != 1 {
		t.Fatalf("expected exactly 1 Teams webhook call across HA replay, got %d", got)
	}

	// 3. Conflicting payload with same Idempotency-Key on serverB returns 409 Conflict!
	conflictB := send(serverB, "dana-r11", "ha-idem-key-001", `{"category":"bug","severity":"high","title":"Different payload","description":"Mutated"}`)
	if conflictB.Code != http.StatusConflict {
		t.Fatalf("serverB conflicting payload status = %d, want 409: %s", conflictB.Code, conflictB.Body.String())
	}

	// 4. Crash-after-insert recovery across replicas: unclaimed pending row (>2s old) is delivered on serverB replay!
	const crashBody = `{"category":"assistance","title":"Crash recovery test","description":"Replica A crashed right after SQL insert"}`
	var crashPayload CreateSupportRequestPayload
	_ = json.Unmarshal([]byte(crashBody), &crashPayload)
	keyHash, reqHash, err := serverA.adminSupportIdempotencyDigests(context.Background(), "user:dana-r11-crash", "ha-crash-key-002", crashPayload)
	if err != nil {
		t.Fatalf("adminSupportIdempotencyDigests: %v", err)
	}
	staleInsertTime := time.Now().UTC().Add(-5 * time.Second)
	_, created, err := rawSQLite.CreateOrGetAdminSupportRequest(context.Background(), &storage.AdminSupportRequest{
		ID:                     "sup_crashed_a",
		Category:               storage.AdminSupportCategoryAssistance,
		Severity:               storage.AdminSupportSeverityNormal,
		Source:                 storage.AdminSupportSourceOperatorUI,
		Status:                 storage.AdminSupportStatusOpen,
		DeliveryStatus:         storage.AdminSupportDeliveryPending,
		DeliveryAttempts:       0,
		ReporterType:           storage.AdminSupportReporterUser,
		ReporterSubject:        "dana-r11-crash",
		Title:                  "Crash recovery test",
		Description:            "Replica A crashed right after SQL insert",
		DiagnosticBundleJSON:   `{"schema_version":"apexload.support_bundle.v1","truncation_notes":["bundle_trimmed_to_64kib"]}`,
		IdempotencyKeyHash:     keyHash,
		IdempotencyRequestHash: reqHash,
		CreatedAt:              staleInsertTime,
		UpdatedAt:              staleInsertTime,
	})
	if err != nil || !created {
		t.Fatalf("seed crashed row = (%v, %v)", created, err)
	}

	webhooksBeforeRecover := harness.webhookCalls.Load()
	recoverRec := send(serverB, "dana-r11-crash", "ha-crash-key-002", crashBody)
	if recoverRec.Code != http.StatusCreated || recoverRec.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("serverB crash recovery = %d: %s", recoverRec.Code, recoverRec.Body.String())
	}
	var recoverOut CreateSupportRequestResponse
	_ = json.Unmarshal(recoverRec.Body.Bytes(), &recoverOut)
	if recoverOut.ID != "sup_crashed_a" || recoverOut.DeliveryStatus != storage.AdminSupportDeliveryAccepted {
		t.Fatalf("recoverOut = %+v, want sup_crashed_a accepted", recoverOut)
	}
	if len(recoverOut.TruncationNotes) != 1 || recoverOut.TruncationNotes[0] != "bundle_trimmed_to_64kib" {
		t.Fatalf("expected truncation_notes preserved on replay, got %+v", recoverOut.TruncationNotes)
	}
	if got := harness.webhookCalls.Load() - webhooksBeforeRecover; got != 1 {
		t.Fatalf("expected 1 webhook delivery during crash recovery on serverB, got %d", got)
	}
}

func TestAdminSupportRound12VerifyRecordingReplayProvenance(t *testing.T) {
	rawSQLite, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r12-verify-replay.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = rawSQLite.Close() })
	now := time.Now().UTC()
	if err := rawSQLite.SaveProject(&storage.Project{
		ID:        "proj-1",
		Name:      "Recorder Project",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveProject(proj-1): %v", err)
	}

	fake := newFakeBrowserRecorder(recordedBrowserArtifact())
	server := newBrowserRecorderTestServerWithStore(t, fake, rawSQLite)
	harness := newMockEntraAndTeamsHarness(t)
	configureReadyAdminSupport(t, server, harness, false)

	recID := startBrowserRecordingViaAPI(t, server)
	stopBrowserRecordingViaAPI(t, server, recID)

	const replaySessionID = "8f28ef09-cf20-4c28-9b85-ff9b0b6f6441"
	t.Cleanup(func() {
		if server.browserReplay != nil {
			_, _ = server.browserReplay.Stop(replaySessionID)
		}
	})
	verifyReq := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/browser-recorder/sessions/"+recID+"/verify",
		strings.NewReader(`{"replay_session_id":"`+replaySessionID+`"}`),
	)
	verifyReq.Header.Set("Content-Type", "application/json")
	verifyResp := httptest.NewRecorder()
	server.mux.ServeHTTP(verifyResp, verifyReq)
	if verifyResp.Code != http.StatusCreated {
		t.Fatalf("verify status = %d, want 201: %s", verifyResp.Code, verifyResp.Body.String())
	}

	// Support request citing replay_session_id from /verify must attach replay_diagnostics
	// (not withhold with server_diagnostics_withheld) because RecordReplayRedaction recorded provenance!
	supReq := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/support/requests",
		strings.NewReader(`{"category":"bug","title":"Verify replay diagnostic check","description":"Checking verify session provenance","replay_session_id":"`+replaySessionID+`"}`),
	)
	supReq.Header.Set("Content-Type", "application/json")
	supResp := httptest.NewRecorder()
	server.mux.ServeHTTP(supResp, supReq)
	if supResp.Code != http.StatusCreated {
		t.Fatalf("support request status = %d, want 201: %s", supResp.Code, supResp.Body.String())
	}
	var created CreateSupportRequestResponse
	_ = json.Unmarshal(supResp.Body.Bytes(), &created)
	stored, err := rawSQLite.GetAdminSupportRequest(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("GetAdminSupportRequest: %v", err)
	}
	if strings.Contains(stored.DiagnosticBundleJSON, "server_diagnostics_withheld") {
		t.Fatalf("expected verify replay session to carry provenance without server_diagnostics_withheld, got: %s", stored.DiagnosticBundleJSON)
	}
	parsed := parseStoredSupportDiagnosticBundle(stored.DiagnosticBundleJSON)
	if parsed == nil || parsed.ReplayDiagnostics == nil || parsed.ReplayDiagnostics.SessionID != replaySessionID {
		t.Fatalf("expected replay_diagnostics.session_id = %q, got %+v", replaySessionID, parsed)
	}
}

func TestAdminSupportRound13ReplayWithheldStillScrubsSessionSecrets(t *testing.T) {
	rawSQLite, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r13-replay-withheld.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = rawSQLite.Close() })
	now := time.Now().UTC()
	if err := rawSQLite.SaveProject(&storage.Project{
		ID:        "proj-r13",
		Name:      "Round 13 Project",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}

	server := NewServer(ServerConfig{Store: rawSQLite, MaxConcurrent: 2})
	harness := newMockEntraAndTeamsHarness(t)
	configureReadyAdminSupport(t, server, harness, false)

	const (
		varSecretVal     = "r13-session-var-secret-9988"
		runtimeSecretVal = "r13-runtime-override-secret-7766"
		ruleMatchedVal   = "R13PAT-55443322"
		literalAuthVal   = "r13-literal-bearer-1122"
	)

	execScript := &dsl.Script{
		ID:        "scr-r13-unsaved",
		ProjectID: "proj-r13",
		Name:      "R13 Debug Script",
		Protocol:  "http",
		Config: dsl.ScriptConfig{
			HTTP: dsl.HTTPConfig{
				Auth: dsl.AuthConfig{Type: "bearer", Token: literalAuthVal},
			},
		},
		Actions: []dsl.Action{{Type: "GET", Target: "https://api.r13.example/ping"}},
	}

	server.scriptDebug.mu.Lock()
	server.scriptDebug.sessions["dbg-r13-withheld"] = &ScriptDebugSession{
		ID:                         "dbg-r13-withheld",
		ScriptID:                   execScript.ID,
		ProjectID:                  "proj-r13",
		Protocol:                   "http",
		Status:                     ScriptDebugFailed,
		RuntimeEvidenceUnavailable: true,
		Error:                      "unscrubbed session error " + varSecretVal,
	}
	server.scriptDebug.mu.Unlock()

	server.recordReplaySupportRedaction(
		"dbg-r13-withheld",
		execScript,
		nil,
		[]engine.RedactionRule{{Name: "r13-pat", Pattern: `R13PAT-[0-9]{8}`}},
		map[string]string{"API_TOKEN": varSecretVal},
		map[string]string{"OVR_SEC": runtimeSecretVal},
	)

	body := fmt.Sprintf(`{
		"category":"bug",
		"title":"Debug failed %s and %s",
		"description":"Observed %s and %s in client logs",
		"replay_session_id":"dbg-r13-withheld",
		"attach_diagnostics":true,
		"client_errors":[{"kind":"error","message":"Leaked %s and %s"}]
	}`, varSecretVal, ruleMatchedVal, runtimeSecretVal, literalAuthVal, varSecretVal, runtimeSecretVal)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/support/requests status = %d: %s", resp.Code, resp.Body.String())
	}

	var out CreateSupportRequestResponse
	_ = json.Unmarshal(resp.Body.Bytes(), &out)
	stored, err := rawSQLite.GetAdminSupportRequest(context.Background(), out.ID)
	if err != nil {
		t.Fatalf("GetAdminSupportRequest: %v", err)
	}

	parsed := parseStoredSupportDiagnosticBundle(stored.DiagnosticBundleJSON)
	if parsed == nil || parsed.ReplayDiagnostics != nil || !strings.Contains(stored.DiagnosticBundleJSON, "server_diagnostics_withheld") {
		t.Fatalf("expected replay_diagnostics withheld when RuntimeEvidenceUnavailable=true, got: %s", stored.DiagnosticBundleJSON)
	}
	for _, secret := range []string{varSecretVal, runtimeSecretVal, ruleMatchedVal, literalAuthVal} {
		if strings.Contains(stored.Title, secret) || strings.Contains(stored.Description, secret) || strings.Contains(stored.DiagnosticBundleJSON, secret) {
			t.Fatalf("secret %q leaked when attach_diagnostics=true and RuntimeEvidenceUnavailable=true: title=%q desc=%q bundle=%s",
				secret, stored.Title, stored.Description, stored.DiagnosticBundleJSON)
		}
		if rawCard, ok := harness.lastTeamsPayload.Load().([]byte); ok && bytes.Contains(rawCard, []byte(secret)) {
			t.Fatalf("secret %q leaked onto Microsoft Teams Adaptive Card: %s", secret, string(rawCard))
		}
	}
}

func TestAdminSupportRound14RefusedReplayAppBindingAndShortTTLToken(t *testing.T) {
	rawSQLite, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r14-refused-app.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = rawSQLite.Close() })
	now := time.Now().UTC()
	for _, p := range []*storage.Project{
		{ID: "proj-r14", Name: "R14 Project", CreatedAt: now, UpdatedAt: now},
		{ID: "proj-r14-foreign", Name: "Foreign Project", CreatedAt: now, UpdatedAt: now},
	} {
		if err := rawSQLite.SaveProject(p); err != nil {
			t.Fatalf("SaveProject(%s): %v", p.ID, err)
		}
	}
	// Create an application in proj-r14-foreign and assign scr-r14-refused there; then run a debug session
	// in proj-r14 referencing scr-r14-refused's ID so secretBindingForScript sees app.ProjectID != script.ProjectID -> Refused: true!
	if err := rawSQLite.SaveApplication(&storage.Application{
		ID:        "app-r14-foreign",
		ProjectID: "proj-r14-foreign",
		Name:      "Foreign App",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveApplication: %v", err)
	}

	wrapper, err := importartifact.NewLocalAESKeyWrapper(importartifact.LocalKeyOptions{Key: bytes.Repeat([]byte{0x61}, 32)})
	if err != nil {
		t.Fatalf("NewLocalAESKeyWrapper: %v", err)
	}
	appSecretStore := &secretstore.DatabaseStore{Records: storage.ApplicationSecretStorage{SQLiteStore: rawSQLite}, Wrapper: wrapper}

	const (
		literalBearer = "r14-refused-literal-bearer-4455"
		rtBasicPass   = "r14-rt-basic-pass-6677"
	)
	expectedBasicComposite := "Basic " + base64.StdEncoding.EncodeToString([]byte("svc-user:"+rtBasicPass))

	foreignStoredScript := &dsl.Script{
		ID:        "scr-r14-refused",
		ProjectID: "proj-r14-foreign",
		Name:      "Foreign Stored Script",
		Protocol:  "http",
		Actions:   []dsl.Action{{Type: "GET", Target: "https://api.r14.example/foreign"}},
	}
	if err := rawSQLite.SaveScript(foreignStoredScript); err != nil {
		t.Fatalf("SaveScript: %v", err)
	}
	appID := "app-r14-foreign"
	if _, _, err := rawSQLite.ReplaceLibraryAssignment("script", foreignStoredScript.ID, "proj-r14-foreign", &appID, nil, 0); err != nil {
		t.Fatalf("ReplaceLibraryAssignment: %v", err)
	}

	refusedScript := &dsl.Script{
		ID:        "scr-r14-refused",
		ProjectID: "proj-r14",
		Name:      "Refused App Script",
		Protocol:  "http",
		Config: dsl.ScriptConfig{
			HTTP: dsl.HTTPConfig{
				Auth: dsl.AuthConfig{
					Type:     "basic",
					Username: "svc-user",
					Password: "{{secret.RT_BASIC_PW}}",
				},
			},
		},
		Actions: []dsl.Action{{
			Type:    "GET",
			Target:  "https://api.r14.example/data",
			Headers: map[string]string{"X-Api-Key": literalBearer},
		}},
	}

	server := NewServer(ServerConfig{
		Store:                  rawSQLite,
		ApplicationSecretStore: appSecretStore,
		MaxConcurrent:          2,
	})
	harness := newMockEntraAndTeamsHarness(t)
	configureReadyAdminSupport(t, server, harness, false)

	// Verify secretBindingForScript returns Refused: true.
	if b := server.runner.secretBindingForScript(refusedScript); !b.Refused {
		t.Fatalf("expected secretBindingForScript.Refused = true, got %+v", b)
	}

	server.scriptDebug.mu.Lock()
	server.scriptDebug.sessions["dbg-r14-refused"] = &ScriptDebugSession{
		ID:        "dbg-r14-refused",
		ScriptID:  refusedScript.ID,
		ProjectID: "proj-r14",
		Protocol:  "http",
		Status:    ScriptDebugFailed,
		Error:     "auth failed",
	}
	server.scriptDebug.mu.Unlock()
	server.recordReplaySupportRedaction(
		"dbg-r14-refused",
		refusedScript,
		nil,
		nil,
		nil,
		map[string]string{"RT_BASIC_PW": rtBasicPass},
	)

	reqBody := fmt.Sprintf(`{
		"category":"bug",
		"title":"Refused app leak check %s",
		"description":"Composite %s and raw %s",
		"replay_session_id":"dbg-r14-refused",
		"attach_diagnostics":true,
		"client_errors":[{"kind":"error","message":"Header %s"}]
	}`, literalBearer, expectedBasicComposite, rtBasicPass, expectedBasicComposite)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/support/requests status = %d: %s", resp.Code, resp.Body.String())
	}

	var out CreateSupportRequestResponse
	_ = json.Unmarshal(resp.Body.Bytes(), &out)
	stored, err := rawSQLite.GetAdminSupportRequest(context.Background(), out.ID)
	if err != nil {
		t.Fatalf("GetAdminSupportRequest: %v", err)
	}
	if !strings.Contains(stored.DiagnosticBundleJSON, "server_diagnostics_withheld") {
		t.Fatalf("expected server_diagnostics_withheld when b.Refused=true, got: %s", stored.DiagnosticBundleJSON)
	}
	for _, secret := range []string{literalBearer, rtBasicPass, expectedBasicComposite} {
		if strings.Contains(stored.Title, secret) || strings.Contains(stored.Description, secret) || strings.Contains(stored.DiagnosticBundleJSON, secret) {
			t.Fatalf("secret %q leaked when b.Refused=true: title=%q desc=%q bundle=%s", secret, stored.Title, stored.Description, stored.DiagnosticBundleJSON)
		}
		if rawCard, ok := harness.lastTeamsPayload.Load().([]byte); ok && bytes.Contains(rawCard, []byte(secret)) {
			t.Fatalf("secret %q leaked onto Teams card: %s", secret, string(rawCard))
		}
	}

	// Short-TTL (<30s and <=15s) workload-identity / client-secret token caching bounds check.
	var shortExpiresIn atomic.Int64
	shortExpiresIn.Store(20)
	var shortTokenMints atomic.Int32
	shortMux := http.NewServeMux()
	var shortSrv *httptest.Server
	shortMux.HandleFunc("GET /"+testSupportTenantID+"/v2.0/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"token_endpoint":%q,"authorization_endpoint":%q,"issuer":%q}`,
			shortSrv.URL+"/"+testSupportTenantID+"/oauth2/v2.0/token",
			shortSrv.URL+"/"+testSupportTenantID+"/oauth2/v2.0/authorize",
			shortSrv.URL+"/"+testSupportTenantID+"/v2.0",
		)
	})
	shortMux.HandleFunc("POST /"+testSupportTenantID+"/oauth2/v2.0/token", func(w http.ResponseWriter, r *http.Request) {
		n := shortTokenMints.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"token_type":"Bearer","expires_in":%d,"access_token":"short-wi-%d"}`, shortExpiresIn.Load(), n)
	})
	shortSrv = httptest.NewTLSServer(shortMux)
	t.Cleanup(shortSrv.Close)

	fedFile := filepath.Join(t.TempDir(), "r14-fed-token")
	_ = os.WriteFile(fedFile, []byte("eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJyMTQifQ.sig"), 0o600)
	t.Setenv("AZURE_FEDERATED_TOKEN_FILE", fedFile)

	wiServer := NewServer(ServerConfig{Store: rawSQLite})
	wiServer.adminSupportHTTPClient = func(timeout time.Duration) *http.Client {
		base := shortSrv.Client()
		return &http.Client{Timeout: timeout, Transport: base.Transport}
	}
	wiSettings := normalizeAdminSupportSettings(AdminSupportSettings{
		Enabled:          true,
		DashboardBaseURL: "https://apexload.corp.example",
		EntraAuthMode:    adminSupportEntraAuthWorkloadIdentity,
		TenantID:         testSupportTenantID,
		ClientID:         testSupportClientID,
		AuthBaseURL:      shortSrv.URL,
		Scope:            defaultAdminSupportScope,
	})

	// 1) expires_in = 20s -> cached for ~10s (ttl/2), never clamped to 30s past ExpiresOn!
	tok1, key1, err := wiServer.acquireAdminSupportBearerToken(context.Background(), wiSettings)
	if err != nil || tok1 == "" {
		t.Fatalf("acquireAdminSupportBearerToken(20s): tok=%q err=%v", tok1, err)
	}
	wiServer.adminSupportTokenMu.Lock()
	cachedEntry, hasCached := wiServer.adminSupportTokens[key1]
	wiServer.adminSupportTokenMu.Unlock()
	if !hasCached {
		t.Fatalf("expected 20s token to be cached at ttl/2")
	}
	if remaining := time.Until(cachedEntry.expiresAt); remaining > 15*time.Second {
		t.Fatalf("expected 20s token cache TTL <= 15s (ttl/2), got %v (must not clamp to 30s past ExpiresOn)", remaining)
	}

	// 2) expires_in = 10s (<= 15s) -> skipped from cache completely!
	wiServer.clearAllAdminSupportTokens()
	shortExpiresIn.Store(10)
	if _, key2, err := wiServer.acquireAdminSupportBearerToken(context.Background(), wiSettings); err != nil {
		t.Fatalf("acquireAdminSupportBearerToken(10s): %v", err)
	} else {
		wiServer.adminSupportTokenMu.Lock()
		_, stillCached := wiServer.adminSupportTokens[key2]
		wiServer.adminSupportTokenMu.Unlock()
		if stillCached {
			t.Fatalf("expected <=15s token not to be cached")
		}
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (fn roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return fn(r)
}

func TestEntraAdminSupportScopedProjectAccessAndBundle(t *testing.T) {
	s, db := newEntraGovernanceTestServer(t)
	harness := newMockEntraAndTeamsHarness(t)
	harnessURL, err := url.Parse(harness.server.URL)
	if err != nil {
		t.Fatalf("parse harness URL: %v", err)
	}
	s.clusterSecretWrapper = testKeyWrapper(t)
	s.adminSupportHTTPClient = func(timeout time.Duration) *http.Client {
		transport := harness.server.Client().Transport
		if transport == nil {
			transport = http.DefaultTransport
		}
		return &http.Client{
			Timeout: timeout,
			Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				cloned := req.Clone(req.Context())
				cloned.URL.Scheme = harnessURL.Scheme
				cloned.URL.Host = harnessURL.Host
				cloned.Host = harnessURL.Host
				return transport.RoundTrip(cloned)
			}),
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	t.Setenv("APEXLOAD_ADMIN_SUPPORT_WEBHOOK_URL", "https://prod-01.westus.logic.azure.com/workflows/teams-trigger")
	t.Setenv("APEXLOAD_ADMIN_SUPPORT_CLIENT_SECRET", "super-secret-entra-client-secret")
	seedSupport := s.runner.GetSystemSettings()
	seedSupport.AdminSupport = AdminSupportSettings{
		Enabled:            true,
		ChannelLabel:       "#apex-admin-triage",
		Guidance:           "Include the failing run or script if applicable.",
		DashboardBaseURL:   "https://apexload.corp.example",
		EntraAuthMode:      adminSupportEntraAuthClientSecret,
		TenantID:           testSupportTenantID,
		ClientID:           testSupportClientID,
		AuthBaseURL:        "https://login.microsoftonline.com",
		Scope:              defaultAdminSupportScope,
		ClientSecretEnvVar: "APEXLOAD_ADMIN_SUPPORT_CLIENT_SECRET",
		WebhookURLEnvVar:   "APEXLOAD_ADMIN_SUPPORT_WEBHOOK_URL",
		RetentionDays:      30,
	}
	if _, err := s.runner.UpdateSystemSettings(seedSupport); err != nil {
		t.Fatalf("UpdateSystemSettings(AdminSupport): %v", err)
	}

	ctx := context.Background()
	now := time.Now().UTC()
	const (
		allowedDomainID   = "dom-entra-allowed"
		allowedRepoID     = "repo-entra-allowed"
		forbiddenDomainID = "dom-entra-forbidden"
		forbiddenRepoID   = "repo-entra-forbidden"
		allowedProjectID  = "proj-entra-allowed"
		inheritedProjID   = "proj-entra-inherited"
		forbiddenProjID   = "proj-entra-forbidden"
	)
	for _, dom := range []struct {
		id, repoID, catID, projID, projName string
	}{
		{allowedDomainID, allowedRepoID, "cat-entra-allowed", allowedProjectID, "Allowed Entra Project"},
		{forbiddenDomainID, forbiddenRepoID, "cat-entra-forbidden", forbiddenProjID, "Forbidden Entra Project"},
	} {
		if err := db.CreateDomainHierarchy(
			&storage.Domain{ID: dom.id, Name: dom.id},
			&storage.ApplicationRepository{ID: dom.repoID, DomainID: dom.id, Name: dom.repoID},
			&storage.RepositoryCategory{ID: dom.catID, DomainID: dom.id, RepositoryID: dom.repoID, Name: dom.catID},
		); err != nil {
			t.Fatalf("CreateDomainHierarchy(%s): %v", dom.id, err)
		}
		if err := db.SaveProject(&storage.Project{
			ID:         dom.projID,
			DomainID:   dom.id,
			CategoryID: dom.catID,
			Name:       dom.projName,
			CreatedAt:  now,
			UpdatedAt:  now,
		}); err != nil {
			t.Fatalf("SaveProject(%s): %v", dom.projID, err)
		}
	}
	if err := db.SaveProject(&storage.Project{
		ID:         inheritedProjID,
		DomainID:   allowedDomainID,
		CategoryID: "cat-entra-allowed",
		Name:       "Inherited Domain Project",
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatalf("SaveProject(%s): %v", inheritedProjID, err)
	}

	settings := s.runner.GetSystemSettings()
	_, generation, err := db.EntraAuthority(ctx)
	if err != nil || generation == 0 {
		t.Fatalf("EntraAuthority = (%d, %v)", generation, err)
	}
	directory := entraDirectory(settings.Auth, generation)
	const (
		entraOperatorOID    = "aaaaaaaa-1111-2222-3333-444444444444"
		entraOperatorUserID = "entra-support-operator"
		sessionHandle       = "entra-support-session-handle"
	)
	if err := db.OnboardEntraUser(ctx, storage.EntraUserMutation{
		Directory: directory,
		Actor:     storage.EntraDirectoryActor{ServiceAccountID: "test-recovery", KeyHash: hashAPIKey(entraGovernanceTestAPIKey)},
		User: &storage.User{
			ID:          entraOperatorUserID,
			DisplayName: "Entra Support Operator",
			Email:       "operator@corp.example",
			Active:      true,
		},
		ObjectID: entraOperatorOID,
		Add: []storage.DirectoryRoleGrant{
			{ID: "grant-dom-viewer", ScopeType: "domain", ScopeID: allowedDomainID, Role: RoleViewer},
			{ID: "grant-repo-viewer", ScopeType: "application_repository", ScopeID: allowedRepoID, Role: RoleViewer},
			{ID: "grant-proj-editor", ScopeType: "project", ScopeID: allowedProjectID, Role: RoleEditor},
		},
		Now: now,
		Event: &storage.AuditEvent{
			ID:        "audit-onboard-support-operator",
			Action:    "auth.user.onboard",
			Status:    "success",
			CreatedAt: now,
		},
	}); err != nil {
		t.Fatalf("OnboardEntraUser: %v", err)
	}
	expires := now.Add(time.Hour)
	entraSubject := "entra:" + entraTestTenant + ":" + entraOperatorOID
	if status, err := db.CompleteEntraLogin(ctx, storage.EntraLogin{
		Directory:   directory,
		UserID:      entraOperatorUserID,
		ObjectID:    entraOperatorOID,
		Subject:     entraSubject,
		Name:        "Entra Support Operator",
		Email:       "operator@corp.example",
		SessionHash: entraTokenHash(sessionHandle),
		Now:         now,
		ExpiresAt:   expires,
	}); err != nil || status != "active" {
		t.Fatalf("CompleteEntraLogin = (%q, %v)", status, err)
	}
	secret, err := authSessionSecret(settings.Auth)
	if err != nil {
		t.Fatalf("authSessionSecret: %v", err)
	}
	cookieRec := httptest.NewRecorder()
	if err := s.setEntraCookie(cookieRec, settings.Auth, secret, entraSessionCookie, sessionHandle, "/", expires); err != nil {
		t.Fatalf("setEntraCookie: %v", err)
	}
	sessionCookie := findResponseCookie(t, cookieRec.Result().Cookies(), entraCookie(settings.Auth, entraSessionCookie))

	// 1) Status check succeeds for an authenticated Entra operator without global roles.
	statusReq := httptest.NewRequest(http.MethodGet, "/api/v1/support/status", nil)
	statusReq.AddCookie(sessionCookie)
	statusRec := httptest.NewRecorder()
	s.mux.ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("GET /support/status = %d body=%s", statusRec.Code, statusRec.Body.String())
	}

	// 2) Creating a request for a granted project includes verified project context and Entra reporter metadata.
	allowedBody := fmt.Sprintf(`{"category":"assistance","severity":"normal","title":"Entra scoped help","description":"Need help in granted project","project_id":%q}`, allowedProjectID)
	allowedReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(allowedBody))
	allowedReq.Header.Set("Content-Type", "application/json")
	allowedReq.AddCookie(sessionCookie)
	allowedRec := httptest.NewRecorder()
	s.mux.ServeHTTP(allowedRec, allowedReq)
	if allowedRec.Code != http.StatusCreated {
		t.Fatalf("POST /support/requests (allowed) = %d body=%s", allowedRec.Code, allowedRec.Body.String())
	}
	var allowedResp CreateSupportRequestResponse
	if err := json.Unmarshal(allowedRec.Body.Bytes(), &allowedResp); err != nil {
		t.Fatalf("decode allowed response: %v", err)
	}
	storedAllowed, err := db.GetAdminSupportRequest(ctx, allowedResp.ID)
	if err != nil {
		t.Fatalf("GetAdminSupportRequest(allowed): %v", err)
	}
	if storedAllowed.ProjectID != allowedProjectID || storedAllowed.ReporterType != storage.AdminSupportReporterUser || storedAllowed.ReporterSubject != entraSubject {
		t.Fatalf("stored allowed record = %+v", storedAllowed)
	}
	var allowedBundle SupportDiagnosticBundle
	if err := json.Unmarshal([]byte(storedAllowed.DiagnosticBundleJSON), &allowedBundle); err != nil {
		t.Fatalf("decode allowed bundle: %v", err)
	}
	if allowedBundle.VerifiedContext.ProjectID != allowedProjectID || allowedBundle.VerifiedContext.ProjectName != "Allowed Entra Project" {
		t.Fatalf("allowed bundle context = %+v", allowedBundle.VerifiedContext)
	}
	if len(allowedBundle.Reporter.ProjectRoles) != 1 || allowedBundle.Reporter.ProjectRoles[0] != RoleEditor {
		t.Fatalf("expected direct project role [editor] in bundle, got %v", allowedBundle.Reporter.ProjectRoles)
	}
	if len(allowedBundle.Reporter.DomainRoles) != 1 || allowedBundle.Reporter.DomainRoles[0] != RoleViewer {
		t.Fatalf("expected domain role [viewer] in allowed bundle, got %v", allowedBundle.Reporter.DomainRoles)
	}
	if len(allowedBundle.Reporter.RepositoryRoles) != 1 || allowedBundle.Reporter.RepositoryRoles[0] != RoleViewer {
		t.Fatalf("expected repository role [viewer] in allowed bundle, got %v", allowedBundle.Reporter.RepositoryRoles)
	}

	// 3) Domain-inherited project grant (without direct project binding) also attaches verified project context.
	inheritedBody := fmt.Sprintf(`{"category":"assistance","severity":"normal","title":"Domain inherited project help","description":"Checking Entra parent-domain inheritance","project_id":%q}`, inheritedProjID)
	inheritedReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(inheritedBody))
	inheritedReq.Header.Set("Content-Type", "application/json")
	inheritedReq.AddCookie(sessionCookie)
	inheritedRec := httptest.NewRecorder()
	s.mux.ServeHTTP(inheritedRec, inheritedReq)
	if inheritedRec.Code != http.StatusCreated {
		t.Fatalf("POST /support/requests (inherited) = %d body=%s", inheritedRec.Code, inheritedRec.Body.String())
	}
	var inheritedResp CreateSupportRequestResponse
	if err := json.Unmarshal(inheritedRec.Body.Bytes(), &inheritedResp); err != nil {
		t.Fatalf("decode inherited response: %v", err)
	}
	storedInherited, err := db.GetAdminSupportRequest(ctx, inheritedResp.ID)
	if err != nil {
		t.Fatalf("GetAdminSupportRequest(inherited): %v", err)
	}
	if storedInherited.ProjectID != inheritedProjID {
		t.Fatalf("expected domain-inherited project_id %q, got %q", inheritedProjID, storedInherited.ProjectID)
	}
	var inheritedBundle SupportDiagnosticBundle
	if err := json.Unmarshal([]byte(storedInherited.DiagnosticBundleJSON), &inheritedBundle); err != nil {
		t.Fatalf("decode inherited bundle: %v", err)
	}
	if inheritedBundle.VerifiedContext.ProjectID != inheritedProjID || len(inheritedBundle.Reporter.ProjectRoles) != 0 {
		t.Fatalf("unexpected inherited bundle context/direct roles: ctx=%+v project_roles=%v", inheritedBundle.VerifiedContext, inheritedBundle.Reporter.ProjectRoles)
	}
	if len(inheritedBundle.Reporter.DomainRoles) != 1 || inheritedBundle.Reporter.DomainRoles[0] != RoleViewer {
		t.Fatalf("expected inherited domain role [viewer] in bundle, got %v", inheritedBundle.Reporter.DomainRoles)
	}
	if len(inheritedBundle.Reporter.RepositoryRoles) != 1 || inheritedBundle.Reporter.RepositoryRoles[0] != RoleViewer {
		t.Fatalf("expected inherited repository role [viewer] in bundle, got %v", inheritedBundle.Reporter.RepositoryRoles)
	}

	// 4) Creating a request referencing a forbidden domain's project withholds that project's metadata.
	forbiddenBody := fmt.Sprintf(`{"category":"bug","severity":"normal","title":"Entra foreign project check","description":"Checking isolation","project_id":%q}`, forbiddenProjID)
	forbiddenReq := httptest.NewRequest(http.MethodPost, "/api/v1/support/requests", strings.NewReader(forbiddenBody))
	forbiddenReq.Header.Set("Content-Type", "application/json")
	forbiddenReq.AddCookie(sessionCookie)
	forbiddenRec := httptest.NewRecorder()
	s.mux.ServeHTTP(forbiddenRec, forbiddenReq)
	if forbiddenRec.Code != http.StatusCreated {
		t.Fatalf("POST /support/requests (forbidden) = %d body=%s", forbiddenRec.Code, forbiddenRec.Body.String())
	}
	var forbiddenResp CreateSupportRequestResponse
	if err := json.Unmarshal(forbiddenRec.Body.Bytes(), &forbiddenResp); err != nil {
		t.Fatalf("decode forbidden response: %v", err)
	}
	storedForbidden, err := db.GetAdminSupportRequest(ctx, forbiddenResp.ID)
	if err != nil {
		t.Fatalf("GetAdminSupportRequest(forbidden): %v", err)
	}
	if storedForbidden.ProjectID != "" {
		t.Fatalf("expected forbidden project_id to be withheld, got %q", storedForbidden.ProjectID)
	}
	var forbiddenBundle SupportDiagnosticBundle
	if err := json.Unmarshal([]byte(storedForbidden.DiagnosticBundleJSON), &forbiddenBundle); err != nil {
		t.Fatalf("decode forbidden bundle: %v", err)
	}
	if forbiddenBundle.VerifiedContext.ProjectID != "" || forbiddenBundle.VerifiedContext.ProjectName != "" {
		t.Fatalf("expected forbidden project metadata withheld, got %+v", forbiddenBundle.VerifiedContext)
	}
	if len(forbiddenBundle.Reporter.DomainRoles) != 0 || len(forbiddenBundle.Reporter.RepositoryRoles) != 0 || len(forbiddenBundle.Reporter.ProjectRoles) != 0 {
		t.Fatalf("expected no scoped roles recorded for forbidden project, got domain=%v repo=%v proj=%v",
			forbiddenBundle.Reporter.DomainRoles, forbiddenBundle.Reporter.RepositoryRoles, forbiddenBundle.Reporter.ProjectRoles)
	}
}
