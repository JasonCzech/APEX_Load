package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestAllControllerRoutesClassified(t *testing.T) {
	discovered, err := discoverControllerRoutes("server.go")
	if err != nil {
		t.Fatalf("discoverControllerRoutes: %v", err)
	}

	expected := make(map[string]bool, len(discovered)+6)
	for _, route := range discovered {
		// Bridge routes live on the standalone recording-agent bridge mux, not Server.mux.
		if route.Path == bridgePairPath || route.Path == bridgeStatusPath {
			continue
		}
		expected[route.Method+" "+route.Path] = true
	}
	for _, runtimeRoute := range []string{
		"OPTIONS /api/",
		"GET /",
		"POST /internal/v1/commands/{command}",
		"GET /desktop/bootstrap",
		"GET /desktop/download",
	} {
		expected[runtimeRoute] = true
	}

	for key := range expected {
		method, path, ok := splitMethodPath(key)
		if !ok {
			t.Fatalf("invalid route key %q", key)
		}
		if _, classified := classifyRoute(method, path); !classified {
			t.Errorf("unclassified controller route: %s", key)
		}
	}

	for _, key := range allRouteClassificationKeys() {
		if !expected[key] {
			t.Errorf("stale classification entry %q does not match any mounted controller route", key)
		}
	}
}

type wp24TestNode struct {
	srv  *Server
	http *httptest.Server
}

func writeWP24KeyRingFile(t *testing.T, path string, active, previous []byte) {
	t.Helper()
	doc := map[string]string{
		"active": base64.StdEncoding.EncodeToString(active),
	}
	if len(previous) > 0 {
		doc["previous"] = base64.StdEncoding.EncodeToString(previous)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal peer key ring: %v", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		t.Fatalf("write temp key ring: %v", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatalf("rename key ring: %v", err)
	}
}

func startWP24ControllerNode(t *testing.T, store storage.Store, controllerID, keyPath string) *wp24TestNode {
	t.Helper()
	t.Setenv("APEXLOAD_CONTROLLER_ID", controllerID)
	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      4,
		ScaleOutStandbys:      0,
		ScaleOutPeerKeyFile:   keyPath,
		ScaleOutPeerScheme:    "http",
		AllowedOrigins:        []string{"https://dashboard.example"},
	})
	srv.captureStartupAuthSettings()
	hs := httptest.NewServer(srv.httpServer.Handler)
	addr := strings.TrimPrefix(hs.URL, "http://")
	srv.setBoundAddr(addr)

	t.Cleanup(func() {
		if srv.leadership != nil {
			srv.leadership.relinquish()
		}
		hs.Close()
	})
	return &wp24TestNode{srv: srv, http: hs}
}

func setupWP24PrimaryAndStandby(t *testing.T) (store *multiSlotMemoryLeaseStore, keyPath string, key1, key2 []byte, primary, standby *wp24TestNode) {
	t.Helper()
	return setupWP24PrimaryAndStandbyWithSettings(t, nil)
}

func acquireAndAwaitWP24Slot(t *testing.T, node *wp24TestNode, wantSlot int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		node.srv.leadership.tick()
		if node.srv.isExecutionLeader() && node.srv.leadership.slot() == wantSlot {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s failed to become admitted on slot %d (leader=%v admitted=%v slot=%d)",
		node.srv.controllerID, wantSlot, node.srv.leadership.IsLeader(), node.srv.leadership.IsAdmitted(), node.srv.leadership.slot())
}

func setupWP24PrimaryAndStandbyWithSettings(t *testing.T, configureAuth func(*AuthSettings)) (store *multiSlotMemoryLeaseStore, keyPath string, key1, key2 []byte, primary, standby *wp24TestNode) {
	t.Helper()
	store = newMultiSlotMemoryLeaseStore(t, "wp24.db")
	keyPath, key1, key2, primary, standby = setupWP24PrimaryAndStandbyWithStore(t, store, configureAuth)
	return store, keyPath, key1, key2, primary, standby
}

func setupWP24PrimaryAndStandbyWithStore(t *testing.T, store storage.Store, configureAuth func(*AuthSettings)) (keyPath string, key1, key2 []byte, primary, standby *wp24TestNode) {
	t.Helper()
	dir := t.TempDir()
	keyPath = filepath.Join(dir, "peer.json")
	key1 = bytes.Repeat([]byte{0x31}, 32)
	key2 = bytes.Repeat([]byte{0x42}, 32)
	writeWP24KeyRingFile(t, keyPath, key1, key2)

	primary = startWP24ControllerNode(t, store, "ctrl-primary", keyPath)
	standby = startWP24ControllerNode(t, store, "ctrl-standby", keyPath)

	acquireAndAwaitWP24Slot(t, primary, 0)
	standby.srv.leadership.setContendGate(func() bool { return false })

	if configureAuth != nil {
		settings := primary.srv.runner.GetSystemSettings()
		configureAuth(&settings.Auth)
		if _, err := primary.srv.runner.UpdateSystemSettings(settings); err != nil {
			t.Fatalf("UpdateSystemSettings(primary): %v", err)
		}
		primary.srv.captureStartupAuthSettings()
		standby.srv.runner.refreshSystemSettingsFromStore(true)
		standby.srv.captureStartupAuthSettings()
	}

	if err := primary.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register primary instance: %v", err)
	}
	if err := standby.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register standby instance: %v", err)
	}
	return keyPath, key1, key2, primary, standby
}

func TestWP24InternalCommandsAndPeerEnvelopeSecurity(t *testing.T) {
	_, keyPath, key1, key2, primary, standby := setupWP24PrimaryAndStandby(t)
	_ = key2

	// Unsigned / spoofed / smuggled direct requests to internal commands must fail closed with 401.
	for _, tc := range []struct {
		name    string
		headers map[string]string
		connHdr string
	}{
		{"unsigned", nil, ""},
		{"spoofed hop without sig", map[string]string{peerHopHeader: "1", peerSourceControllerHeader: "attacker"}, ""},
		{"connection smuggle", map[string]string{peerHopHeader: "1", peerSignatureHeader: "deadbeef"}, "keep-alive, X-APEXLoad-Peer-Hop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/internal/v1/commands/ping", strings.NewReader("{}"))
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			if tc.connHdr != "" {
				req.Header.Set("Connection", tc.connHdr)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("request error: %v", err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", resp.StatusCode)
			}
		})
	}

	// Signed ping from standby -> primary reports slot 0, role primary.
	pingReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/internal/v1/commands/ping", strings.NewReader("{}"))
	pingReq.Header.Set(peerTargetControllerHeader, primary.srv.controllerID)
	if err := standby.srv.signPeerRequest(pingReq, "10.0.0.5", "https", time.Now().UTC()); err != nil {
		t.Fatalf("signPeerRequest(ping): %v", err)
	}
	resp, err := http.DefaultClient.Do(pingReq)
	if err != nil {
		t.Fatalf("ping error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ping status = %d, want 200", resp.StatusCode)
	}
	var pingBody struct {
		OK           bool   `json:"ok"`
		ControllerID string `json:"controller_id"`
		Slot         *int   `json:"slot"`
		Role         string `json:"role"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&pingBody); err != nil {
		t.Fatalf("decode ping: %v", err)
	}
	if !pingBody.OK || pingBody.ControllerID != "ctrl-primary" || pingBody.Slot == nil || *pingBody.Slot != 0 || pingBody.Role != "primary" {
		t.Fatalf("unexpected primary ping = %+v", pingBody)
	}

	// Unknown command returns 404.
	unknownReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/internal/v1/commands/does-not-exist", strings.NewReader("{}"))
	unknownReq.Header.Set(peerTargetControllerHeader, standby.srv.controllerID)
	if err := primary.srv.signPeerRequest(unknownReq, "10.0.0.5", "http", time.Now().UTC()); err != nil {
		t.Fatalf("sign unknown command: %v", err)
	}
	resp2, err := http.DefaultClient.Do(unknownReq)
	if err != nil {
		t.Fatalf("unknown command error: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown command status = %d, want 404", resp2.StatusCode)
	}

	// Key rotation: primary reloads active=key3, previous=key1 -> unrotated peer (standby still holding
	// active=key1 and sending X-APEXLoad-Peer-Key-ID=active) AND explicit previous-key pings both succeed.
	key3 := bytes.Repeat([]byte{0x53}, 32)
	writeWP24KeyRingFile(t, keyPath, key3, key1)
	if reloaded, ok := primary.srv.peerKeyRing.forceReload(); !ok || !bytes.Equal(reloaded.Active, key3) {
		t.Fatalf("forceReload primary key3 failed: ok=%v", ok)
	}
	unrotatedPeerReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/internal/v1/commands/ping", strings.NewReader("{}"))
	unrotatedPeerReq.Header.Set(peerTargetControllerHeader, primary.srv.controllerID)
	if err := standby.srv.signPeerRequest(unrotatedPeerReq, "10.0.0.9", "http", time.Now().UTC()); err != nil {
		t.Fatalf("sign unrotated peer ping: %v", err)
	}
	unrotatedResp, err := http.DefaultClient.Do(unrotatedPeerReq)
	if err != nil {
		t.Fatalf("unrotated-peer active-header ping error: %v", err)
	}
	_ = unrotatedResp.Body.Close()
	if unrotatedResp.StatusCode != http.StatusOK {
		t.Fatalf("unrotated-peer active-header ping status = %d, want 200", unrotatedResp.StatusCode)
	}

	prevReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/internal/v1/commands/ping", strings.NewReader("{}"))
	prevReq.Header.Set(peerTargetControllerHeader, primary.srv.controllerID)
	if err := standby.srv.signPeerRequestWithKey(prevReq, key1, peerKeyIDPrevious, "10.0.0.9", "http", time.Now().UTC()); err != nil {
		t.Fatalf("sign previous-key ping: %v", err)
	}
	prevResp, err := http.DefaultClient.Do(prevReq)
	if err != nil {
		t.Fatalf("previous-key ping error: %v", err)
	}
	_ = prevResp.Body.Close()
	if prevResp.StatusCode != http.StatusOK {
		t.Fatalf("previous-key ping status = %d, want 200", prevResp.StatusCode)
	}

	// Expired timestamp is refused.
	expiredReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/internal/v1/commands/ping", strings.NewReader("{}"))
	expiredReq.Header.Set(peerTargetControllerHeader, primary.srv.controllerID)
	if err := standby.srv.signPeerRequest(expiredReq, "10.0.0.5", "http", time.Now().UTC().Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	expResp, err := http.DefaultClient.Do(expiredReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = expResp.Body.Close()
	if expResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired peer envelope status = %d, want 401", expResp.StatusCode)
	}

	// Repeated forged signatures within peerKeyReloadThrottle must NOT trigger repeated file reads/reloads.
	key4 := bytes.Repeat([]byte{0x54}, 32)
	writeWP24KeyRingFile(t, keyPath, key4, key3)
	forgedReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/internal/v1/commands/ping", strings.NewReader("{}"))
	forgedReq.Header.Set(peerHopHeader, "1")
	forgedReq.Header.Set(peerTimestampHeader, strconv.FormatInt(time.Now().UTC().Unix(), 10))
	forgedReq.Header.Set(peerKeyIDHeader, peerKeyIDActive)
	forgedReq.Header.Set(peerSourceControllerHeader, "ctrl-attacker")
	forgedReq.Header.Set(peerOrigRemoteAddrHeader, "10.0.0.9")
	forgedReq.Header.Set(peerOrigProtoHeader, "http")
	forgedReq.Header.Set(peerSignatureHeader, "0000")
	forgedResp, err := http.DefaultClient.Do(forgedReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = forgedResp.Body.Close()
	if forgedResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("forged peer envelope status = %d, want 401", forgedResp.StatusCode)
	}
	primary.srv.peerKeyRing.mu.Lock()
	stillActiveKey3 := bytes.Equal(primary.srv.peerKeyRing.ring.Active, key3)
	primary.srv.peerKeyRing.mu.Unlock()
	if !stillActiveKey3 {
		t.Fatal("expected throttled forceReload after recent reload not to re-read key4 on forged signature")
	}
}

func TestWP24ForwardingMiddlewareOnceTrustedIdentityHeaderDedupAndLoop(t *testing.T) {
	store, _, _, _, primary, standby := setupWP24PrimaryAndStandbyWithSettings(t, func(auth *AuthSettings) {
		*auth = AuthSettings{
			Mode:              authModeTrustedHeaders,
			UserHeader:        "X-Auth-User",
			NameHeader:        "X-Auth-Name",
			EmailHeader:       "X-Auth-Email",
			TrustedProxyCIDRs: []string{"127.0.0.1/32", "::1/128"},
		}
	})

	if err := store.SaveUser(&storage.User{
		ID:          "u-admin",
		Subject:     "alice@example.com",
		DisplayName: "Alice",
		Email:       "alice@example.com",
		Active:      true,
	}); err != nil {
		t.Fatalf("SaveUser: %v", err)
	}
	if err := store.SaveUserRoleBinding(&storage.UserRoleBinding{
		ID:        "b-admin",
		UserID:    "u-admin",
		ScopeType: "global",
		ScopeID:   "",
		Role:      RoleSystemAdmin,
	}); err != nil {
		t.Fatalf("SaveUserRoleBinding: %v", err)
	}

	// Send Idempotency-Key create request through standby (hop 0 -> forwarded once to primary).
	body := `{"name":"Forwarded Pool","cloud_provider":"kubernetes","description":"test"}`
	for attempt := 1; attempt <= 2; attempt++ {
		req, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/fleet/pools", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://dashboard.example")
		req.Header.Set("X-Request-ID", "wp24-req-123")
		req.Header.Set("Idempotency-Key", "wp24-idem-pool-1")
		req.Header.Set("X-Auth-User", "alice@example.com")
		req.Header.Set("X-Auth-Name", "Alice")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
		respBody, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if attempt == 1 && resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
			t.Fatalf("attempt 1 status = %d, body=%s", resp.StatusCode, respBody)
		}
		if attempt == 2 && resp.StatusCode != http.StatusConflict {
			t.Fatalf("attempt 2 duplicate idempotency key status = %d (want 409), body=%s", resp.StatusCode, respBody)
		}
		// Header deduplication check: single X-Request-ID, single CORS headers, no leaked owner-mismatch.
		if got := resp.Header.Values("X-Request-ID"); len(got) != 1 || got[0] != "wp24-req-123" {
			t.Fatalf("attempt %d X-Request-ID headers = %v, want [wp24-req-123]", attempt, got)
		}
		if got := resp.Header.Values("Access-Control-Allow-Origin"); len(got) != 1 {
			t.Fatalf("attempt %d Access-Control-Allow-Origin = %v, want single header", attempt, got)
		}
		if got := resp.Header.Get(ownerMismatchHeader); got != "" {
			t.Fatalf("leaked %s=%q", ownerMismatchHeader, got)
		}
	}

	// Verify only 1 pool was created (idempotency reserved once on owner, not double-charged) and 1 audit event.
	pools, err := store.ListFleetPools(50, 0)
	if err != nil {
		t.Fatalf("ListFleetPools: %v", err)
	}
	count := 0
	for _, p := range pools {
		if p.Name == "Forwarded Pool" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("Forwarded Pool count = %d, want 1", count)
	}

	// Direct pod spoofing: request arrives with spoofed pod IP + unsigned peer header -> refused 401.
	spoofReq, _ := http.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/fleet/pools", strings.NewReader(body))
	spoofReq.Header.Set("Content-Type", "application/json")
	spoofReq.Header.Set(peerOrigRemoteAddrHeader, "10.1.2.3")
	spoofReq.Header.Set("X-Auth-User", "alice@example.com")
	spoofResp, err := http.DefaultClient.Do(spoofReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = spoofResp.Body.Close()
	if spoofResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("spoofed peer header status = %d, want 401", spoofResp.StatusCode)
	}

	// 2-hop loop defense: peer-signed request targeting standby while slot 0 is elsewhere -> 503 controller_routing_loop.
	loopReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/fleet/pools", strings.NewReader(body))
	loopReq.Header.Set("Content-Type", "application/json")
	loopReq.Header.Set("X-Auth-User", "alice@example.com")
	loopReq.Header.Set(peerTargetControllerHeader, standby.srv.controllerID)
	if err := primary.srv.signPeerRequest(loopReq, "127.0.0.1", "http", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	loopResp, err := http.DefaultClient.Do(loopReq)
	if err != nil {
		t.Fatal(err)
	}
	loopBody, _ := io.ReadAll(loopResp.Body)
	_ = loopResp.Body.Close()
	if loopResp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(loopBody), "controller_routing_loop") {
		t.Fatalf("loop response = %d %s, want 503 controller_routing_loop", loopResp.StatusCode, loopBody)
	}
}

func TestWP24PreflightAuthSideEffectsMaxBytesAndOwnerChange503(t *testing.T) {
	t.Setenv("APEXLOAD_OIDC_CLIENT_SECRET", "wp24-oidc-test-secret")
	t.Setenv("APEXLOAD_AUTH_SESSION_SECRET", "wp24-session-test-secret")
	store, _, _, _, primary, standby := setupWP24PrimaryAndStandbyWithSettings(t, func(auth *AuthSettings) {
		*auth = AuthSettings{
			Mode:                authModeOIDC,
			ProviderName:        "Test OIDC",
			IssuerURL:           "https://issuer.example",
			ClientID:            "apexload-test",
			ClientSecretEnvVar:  "APEXLOAD_OIDC_CLIENT_SECRET",
			RedirectURL:         "http://127.0.0.1/api/v1/auth/callback",
			SessionSecretEnvVar: "APEXLOAD_AUTH_SESSION_SECRET",
			Scopes:              []string{"openid", "profile", "email"},
			RolesClaim:          "roles",
			ProjectRolesClaim:   "project_roles",
		}
	})

	rawKey := "apxl_wp24_test_key_1234567890"
	acct := storage.ServiceAccount{
		ID:          "sa-wp24",
		Name:        "wp24-sa",
		KeyHash:     hashAPIKey(rawKey),
		GlobalRoles: []string{RoleSystemAdmin},
		Scopes:      []string{"*"},
		Active:      true,
	}
	if err := store.SaveServiceAccount(&acct); err != nil {
		t.Fatalf("SaveServiceAccount: %v", err)
	}
	// Side-effect-free preflight must NOT update LastUsedAt on hop == 0.
	pfReq, _ := http.NewRequest(http.MethodPatch, standby.http.URL+"/api/v1/system/generators/drain", nil)
	pfReq.Header.Set("X-APEXLoad-API-Key", rawKey)
	pfRec := httptest.NewRecorder()
	if !standby.srv.preflightAuthenticateForForward(pfRec, pfReq, routeClassSpec{Class: routeClassPrimary, AuthProfile: routeAuthGeneric}) {
		t.Fatalf("preflightAuthenticateForForward failed: status=%d", pfRec.Code)
	}
	storedSA, err := store.GetServiceAccount(acct.ID)
	if err != nil {
		t.Fatalf("GetServiceAccount: %v", err)
	}
	if storedSA.LastUsedAt != nil {
		t.Fatalf("preflightAuthenticateForForward mutated LastUsedAt=%v, want nil", storedSA.LastUsedAt)
	}

	// Unauthenticated >8 MiB upload through non-owner standby MUST fail 401 before relaying body.
	bigBody := bytes.Repeat([]byte("a"), 9<<20)
	unauthReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/tests/import", bytes.NewReader(bigBody))
	unauthReq.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatalf("unauth big upload: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth >8MiB status = %d, want 401", unauthResp.StatusCode)
	}

	// Primary-forwarded payload exceeding per-route MaxBodyBytes (256 KiB) returns 413 MaxBytesError without evicting slotPeerCache.
	standby.srv.invalidateSlotPeerCache(0)
	if target, ok := standby.srv.resolveSlotOwner(context.Background(), 0, false); !ok || target.ControllerID != "ctrl-primary" {
		t.Fatalf("prime slotPeerCache = %+v, %v", target, ok)
	}
	tooBigReqBody := bytes.Repeat([]byte("{"), 300<<10)
	maxReq, _ := http.NewRequest(http.MethodPost, standby.http.URL+"/api/v1/fleet/provision-requests", bytes.NewReader(tooBigReqBody))
	maxReq.Header.Set("X-APEXLoad-API-Key", rawKey)
	maxReq.Header.Set("Content-Type", "application/json")
	maxResp, err := http.DefaultClient.Do(maxReq)
	if err != nil {
		t.Fatalf("oversized primary-forwarded request: %v", err)
	}
	_ = maxResp.Body.Close()
	if maxResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized primary-forwarded status = %d, want 413", maxResp.StatusCode)
	}
	standby.srv.slotPeerCacheMu.Lock()
	_, cached := standby.srv.slotPeerCache[0]
	standby.srv.slotPeerCacheMu.Unlock()
	if !cached {
		t.Fatal("413 MaxBytesError evicted slotPeerCache unexpectedly")
	}

	// Simulate stale owner: primary releases lease right as standby forwards to primary -> 503 primary_controller_unavailable, zero owner-mismatch header leak.
	primary.srv.leadership.relinquish()
	// Make standby's cached lease view stale by restoring previous held obs in cache, then release in DB!
	standby.srv.slotPeerCacheMu.Lock()
	standby.srv.slotPeerCache[0] = slotPeerCacheEntry{
		controllerID: "ctrl-primary",
		peerAddr:     strings.TrimPrefix(primary.http.URL, "http://"),
		resolvedAt:   time.Now(),
	}
	standby.srv.slotPeerCacheMu.Unlock()
	obs := standby.srv.executionLeaseObserverForSlot(0)
	obs.mu.Lock()
	obs.last = ExecutionLeaseObservation{State: executionLeaseStateHeld, Holder: primary.srv.controllerID, ownerToken: primary.srv.leadership.ownerID}
	obs.readAt = time.Now()
	obs.valid = true
	obs.mu.Unlock()

	req, _ := http.NewRequest(http.MethodPatch, standby.http.URL+"/api/v1/system/generators/drain", strings.NewReader(`{"draining":true}`))
	req.Header.Set("X-APEXLoad-API-Key", rawKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("stale owner request: %v", err)
	}
	rawResp, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(rawResp), "primary_controller_unavailable") {
		t.Fatalf("stale owner response = %d %s, want 503 primary_controller_unavailable", resp.StatusCode, rawResp)
	}
	if resp.Header.Get("Retry-After") != "2" {
		t.Fatalf("Retry-After = %q, want 2", resp.Header.Get("Retry-After"))
	}
	if got := resp.Header.Get(ownerMismatchHeader); got != "" {
		t.Fatalf("leaked %s=%q", ownerMismatchHeader, got)
	}
}

func TestWP24StreamFanoutLocalVsDegradedForward(t *testing.T) {
	store, _, _, _, primary, standby := setupWP24PrimaryAndStandby(t)
	_ = primary

	now := time.Now().UTC()
	testID := "wp24-stream-run-1"
	if err := store.SaveTest(&storage.TestRecord{
		ID:        testID,
		ProjectID: storage.DefaultProjectID,
		Name:      "Stream Test",
		Status:    "RUNNING",
		StartTime: now,
		Groups:    []any{},
	}); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	for _, srv := range []*Server{primary.srv, standby.srv} {
		srv.runner.mu.Lock()
		srv.runner.tests[testID] = &ManagedTest{ID: testID, ProjectID: storage.DefaultProjectID, Name: "Stream Test", Status: "RUNNING", CreatedAt: now}
		srv.runner.mu.Unlock()
	}

	wsURL := "ws" + strings.TrimPrefix(standby.http.URL, "http") + "/api/v1/tests/" + testID + "/stream"

	// Healthy fan-out serves WS locally on standby even though slot 0 lives on primary.
	standby.srv.setFanoutSubscribed(true)
	connLocal, respLocal, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("WS local fanout dial failed (resp=%+v): %v", respLocal, err)
	}
	_ = connLocal.Close()

	// Unhealthy fan-out forwards WS cleanly over the authenticated hop to primary.
	standby.srv.setFanoutSubscribed(false)
	connFwd, respFwd, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("WS degraded forward dial failed (resp=%+v): %v", respFwd, err)
	}
	if got := respFwd.Header.Values("X-Content-Type-Options"); len(got) != 1 {
		t.Fatalf("WS 101 duplicate security headers: %v", got)
	}
	_ = connFwd.Close()
}

func TestWP24PeerUnreachableBackoffAndTimeoutRecovery(t *testing.T) {
	t.Setenv("APEXLOAD_CONTROLLER_PEER_DIAL_TIMEOUT", "1s")
	t.Setenv("APEXLOAD_CONTROLLER_PEER_HEADER_TIMEOUT", "1s")

	store, keyPath, _, _, primary, _ := setupWP24PrimaryAndStandby(t)

	// Start worker1 holding slot 1 whose instance record points at workerDead,
	// and worker2 holding slot 2 pointing at its live test listener.
	worker1 := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
	acquireAndAwaitWP24Slot(t, worker1, 1)
	worker2 := startWP24ControllerNode(t, store, "ctrl-worker-2", keyPath)
	acquireAndAwaitWP24Slot(t, worker2, 2)

	var deadSrvMux sync.Mutex
	var respondSlow bool
	workerDead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deadSrvMux.Lock()
		slow := respondSlow
		deadSrvMux.Unlock()
		if slow {
			select {
			case <-time.After(3 * time.Second):
			case <-r.Context().Done():
			}
			return
		}
		worker1.srv.httpServer.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(workerDead.Close)

	now := time.Now().UTC()
	slotZero := 0
	slotOne := 1
	slotTwo := 2
	for _, rec := range []storage.ControllerInstanceRecord{
		{ID: primary.srv.controllerID, ProcessNonce: "n0", InternalAddr: strings.TrimPrefix(primary.http.URL, "http://"), BuildVersion: "dev", ExecutionSlot: &slotZero, State: "accepting", LoadScoreMilli: 500, StartedAt: now, HeartbeatAt: now},
		{ID: worker1.srv.controllerID, ProcessNonce: "n1", InternalAddr: strings.TrimPrefix(workerDead.URL, "http://"), BuildVersion: "dev", ExecutionSlot: &slotOne, State: "accepting", LoadScoreMilli: 50, StartedAt: now, HeartbeatAt: now},
		{ID: worker2.srv.controllerID, ProcessNonce: "n2", InternalAddr: strings.TrimPrefix(worker2.http.URL, "http://"), BuildVersion: "dev", ExecutionSlot: &slotTwo, State: "accepting", LoadScoreMilli: 100, StartedAt: now, HeartbeatAt: now},
	} {
		if _, err := store.UpsertControllerInstanceContext(context.Background(), rec, 30*time.Second); err != nil {
			t.Fatalf("UpsertControllerInstanceContext(%s): %v", rec.ID, err)
		}
	}

	// Make workerDead hang on response headers (ResponseHeaderTimeout=1s).
	deadSrvMux.Lock()
	respondSlow = true
	deadSrvMux.Unlock()

	code, err := primary.srv.postInternalPeerCommand(context.Background(), 1, "ping", nil, nil, 4096)
	if err == nil || code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 transport timeout to workerDead, got code=%d err=%v", code, err)
	}
	deadAddr := strings.TrimPrefix(workerDead.URL, "http://")
	if !primary.srv.isPeerMarkedUnreachable(worker1.srv.controllerID, deadAddr, time.Now()) {
		t.Fatal("expected ctrl-worker-1 to be marked unreachable after 503 timeout")
	}

	// Session placement avoids unreachable slot 1 and selects reachable slot 2.
	target := primary.srv.pickSessionCreateTarget(context.Background(), false, false)
	if target.Slot != 2 || target.ControllerID != worker2.srv.controllerID {
		t.Fatalf("pickSessionCreateTarget() = %+v, want slot 2 %s", target, worker2.srv.controllerID)
	}

	// Unbound placement candidates omit unreachable slot 1 cleanly.
	candidates, _, candErr := primary.srv.listSlotPlacementCandidates(context.Background())
	if candErr != nil {
		t.Fatalf("listSlotPlacementCandidates: %v", candErr)
	}
	for _, c := range candidates {
		if c.Slot == 1 {
			t.Fatalf("unreachable slot 1 appeared in placement candidates: %+v", candidates)
		}
	}

	// Recover workerDead -> successful peer response clears backoff immediately.
	deadSrvMux.Lock()
	respondSlow = false
	deadSrvMux.Unlock()
	code, _, err = primary.srv.postInternalPeerCommandToControllerAddr(context.Background(), worker1.srv.controllerID, deadAddr, "ping", nil, nil, 4096)
	if err != nil || code != http.StatusOK {
		t.Fatalf("expected recovered ping to succeed, got code=%d err=%v", code, err)
	}
	if primary.srv.isPeerMarkedUnreachable(worker1.srv.controllerID, deadAddr, time.Now()) {
		t.Fatal("expected successful peer response to clear unreachable backoff")
	}
}

func TestWP24ExecutionReadinessNeverForwardedInScaleOut(t *testing.T) {
	store, keyPath, _, _, primary, standby := setupWP24PrimaryAndStandby(t)
	worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)

	now := time.Now().UTC()
	slotZero := 0
	slotOne := 1
	for _, rec := range []storage.ControllerInstanceRecord{
		{ID: primary.srv.controllerID, ProcessNonce: "n0", InternalAddr: strings.TrimPrefix(primary.http.URL, "http://"), BuildVersion: "dev", ExecutionSlot: &slotZero, State: "accepting", LoadScoreMilli: 50, StartedAt: now, HeartbeatAt: now},
		{ID: worker.srv.controllerID, ProcessNonce: "n1", InternalAddr: strings.TrimPrefix(worker.http.URL, "http://"), BuildVersion: "dev", ExecutionSlot: &slotOne, State: "accepting", LoadScoreMilli: 50, StartedAt: now, HeartbeatAt: now},
		{ID: standby.srv.controllerID, ProcessNonce: "n2", InternalAddr: strings.TrimPrefix(standby.http.URL, "http://"), BuildVersion: "dev", State: "standby", LoadScoreMilli: 0, StartedAt: now, HeartbeatAt: now},
	} {
		if _, err := store.UpsertControllerInstanceContext(context.Background(), rec, 30*time.Second); err != nil {
			t.Fatalf("UpsertControllerInstanceContext(%s): %v", rec.ID, err)
		}
	}

	// Primary (slot 0) MUST answer 200 OK; Worker (slot 1) and Standby MUST answer 503 locally without forwarding to slot 0.
	respPrimary, err := http.Get(primary.http.URL + "/api/v1/system/execution-readiness")
	if err != nil {
		t.Fatalf("GET primary execution-readiness: %v", err)
	}
	_ = respPrimary.Body.Close()
	if respPrimary.StatusCode != http.StatusOK {
		t.Fatalf("primary /api/v1/system/execution-readiness = %d, want 200", respPrimary.StatusCode)
	}

	for name, node := range map[string]*wp24TestNode{"worker": worker, "standby": standby} {
		resp, err := http.Get(node.http.URL + "/api/v1/system/execution-readiness")
		if err != nil {
			t.Fatalf("GET %s execution-readiness: %v", name, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("%s /api/v1/system/execution-readiness = %d, want 503 (never forwarded to primary)", name, resp.StatusCode)
		}
	}
}

func TestWP24CreateTestSeesScriptCreatedOnStandby(t *testing.T) {
	_, _, _, _, _, standby := setupWP24PrimaryAndStandby(t)

	// 1. Create a script via standby (routeClassAny — commits locally on standby + shared store).
	scriptBody := `{"script":{"name":"cross-replica-script","version":"1.0.0","protocol":"http","config":{"base_url":"http://127.0.0.1:8090"},"actions":[{"name":"get","type":"request","method":"GET","target":"/"}]}}`
	respScript, err := http.Post(standby.http.URL+"/api/v1/scripts", "application/json", strings.NewReader(scriptBody))
	if err != nil {
		t.Fatalf("POST /api/v1/scripts via standby: %v", err)
	}
	defer respScript.Body.Close()
	if respScript.StatusCode != http.StatusCreated && respScript.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/scripts via standby = %d, want 200/201", respScript.StatusCode)
	}
	var createdScript struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(respScript.Body).Decode(&createdScript); err != nil || createdScript.ID == "" {
		t.Fatalf("decode standby script create: id=%q err=%v", createdScript.ID, err)
	}

	// 2. Immediately create a test referencing that script (forwards to Primary, which must refresh before lookup).
	testBody := fmt.Sprintf(`{"name":"cross-replica-test","duration":"10s","groups":[{"name":"g1","script_id":%q,"vusers":1}]}`, createdScript.ID)
	respTest, err := http.Post(standby.http.URL+"/api/v1/tests", "application/json", strings.NewReader(testBody))
	if err != nil {
		t.Fatalf("POST /api/v1/tests via standby: %v", err)
	}
	defer respTest.Body.Close()
	if respTest.StatusCode != http.StatusCreated && respTest.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(respTest.Body)
		t.Fatalf("POST /api/v1/tests = %d body=%s, want 200/201", respTest.StatusCode, string(raw))
	}
}
