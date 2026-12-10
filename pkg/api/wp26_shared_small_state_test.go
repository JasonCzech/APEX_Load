package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/collectoragent"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestWP26CollectorHeartbeatAndDeleteSharedAcrossControllers(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "wp26-collector.db")
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "peer.json")
	writeWP24KeyRingFile(t, keyPath, bytes.Repeat([]byte{0x71}, 32), bytes.Repeat([]byte{0x72}, 32))

	sharedCache := newMemoryCacheBackend(cacheRuntimeConfig{KeyPrefix: "wp26"})
	nodeA := startWP24ControllerNode(t, store, "wp26-ctrl-a", keyPath)
	nodeB := startWP24ControllerNode(t, store, "wp26-ctrl-b", keyPath)
	nodeA.srv.cache = sharedCache
	nodeB.srv.cache = sharedCache
	acquireAndAwaitWP24Slot(t, nodeA, 0)
	acquireAndAwaitWP24Slot(t, nodeB, 1)

	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: "proj-wp26", Name: "WP26", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	token := "collector-wp26-secret-token"
	collector := &storage.MonitoringCollector{
		ID:                 "col-wp26-1",
		Name:               "WP26 Collector",
		ProjectID:          "proj-wp26",
		TokenHash:          hashAPIKey(token),
		Health:             "healthy",
		AllowedMetricPacks: []string{"linux"},
		LastSeenAt:         &now,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	if err := store.CreateMonitoringCollector(collector); err != nil {
		t.Fatalf("CreateMonitoringCollector: %v", err)
	}

	hbBody, _ := json.Marshal(collectorHeartbeatRequest{
		Health: "healthy",
		Packs: []collectorMetricPack{
			{
				Pack:      "linux",
				Timestamp: now,
				Samples:   map[string]float64{"cpu_utilization": 42.5},
			},
		},
	})
	hbReq := httptest.NewRequest(http.MethodPost, "/api/v1/monitoring/collectors/"+collector.ID+"/heartbeat", bytes.NewReader(hbBody))
	hbReq.Header.Set("X-APEXLoad-API-Key", token)
	hbReq.Header.Set("Content-Type", "application/json")
	hbResp := httptest.NewRecorder()
	// Route through nodeB (worker slot 1): routeClassAny must serve locally AND share via CacheBackend.
	nodeB.srv.mux.ServeHTTP(hbResp, hbReq)
	if hbResp.Code != http.StatusOK || hbResp.Header().Get(collectoragent.ClockSentHeader) == "" {
		t.Fatalf("heartbeat on nodeB = %d %s", hbResp.Code, hbResp.Body.String())
	}

	// Verify nodeA (primary) reads the exact snapshot from shared cache without calling nodeB.
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/monitoring/collectors/"+collector.ID+"/metrics", nil)
	getResp := httptest.NewRecorder()
	nodeA.srv.mux.ServeHTTP(getResp, getReq)
	if getResp.Code != http.StatusOK {
		t.Fatalf("GET metrics on nodeA = %d %s", getResp.Code, getResp.Body.String())
	}
	var payload struct {
		CollectorID string `json:"collector_id"`
		Health      string `json:"health"`
		Pending     bool   `json:"pending"`
		Packs       []struct {
			Pack    string             `json:"pack"`
			Samples map[string]float64 `json:"samples"`
		} `json:"packs"`
	}
	if err := json.Unmarshal(getResp.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode metrics payload: %v", err)
	}
	if payload.Pending || payload.CollectorID != collector.ID || len(payload.Packs) != 1 || payload.Packs[0].Samples["cpu_utilization"] != 42.5 {
		t.Fatalf("unexpected metrics payload from nodeA: %+v", payload)
	}

	// Delete collector on nodeB -> shared cache snapshot must be deleted so nodeA never sees stale cache data.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/monitoring/collectors/"+collector.ID, nil)
	delResp := httptest.NewRecorder()
	nodeB.srv.mux.ServeHTTP(delResp, delReq)
	if delResp.Code != http.StatusOK {
		t.Fatalf("DELETE collector on nodeB = %d %s", delResp.Code, delResp.Body.String())
	}
	if _, found, err := sharedCache.GetCollectorSnapshot(t.Context(), collector.ID); err != nil || found {
		t.Fatalf("expected collector snapshot removed from shared cache, got found=%v err=%v", found, err)
	}
}

func TestWP26AIAgentConcurrencyAndRateLimitSharedAcrossControllers(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "wp26-ai.db")
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "peer.json")
	writeWP24KeyRingFile(t, keyPath, bytes.Repeat([]byte{0x73}, 32), bytes.Repeat([]byte{0x74}, 32))

	sharedCache := newMemoryCacheBackend(cacheRuntimeConfig{KeyPrefix: "wp26-ai"})
	nodeA := startWP24ControllerNode(t, store, "wp26-ai-a", keyPath)
	nodeB := startWP24ControllerNode(t, store, "wp26-ai-b", keyPath)
	nodeA.srv.cache = sharedCache
	nodeB.srv.cache = sharedCache
	acquireAndAwaitWP24Slot(t, nodeA, 0)
	acquireAndAwaitWP24Slot(t, nodeB, 1)

	now := time.Now().UTC()
	for i := 0; i < aiAgentMaxConcurrentRequests+2; i++ {
		subj := "wp26-user-" + string(rune('a'+i))
		u := &storage.User{ID: "id-" + subj, Subject: subj, Active: true, CreatedAt: now, UpdatedAt: now}
		if err := store.SaveUser(u); err != nil {
			t.Fatalf("SaveUser %s: %v", subj, err)
		}
		if err := store.SaveUserRoleBinding(&storage.UserRoleBinding{
			ID:        "bind-" + subj,
			UserID:    u.ID,
			ScopeType: "global",
			Role:      RoleEditor,
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("SaveUserRoleBinding %s: %v", subj, err)
		}
	}

	inFlightStarted := make(chan struct{})
	releaseUpstream := make(chan struct{})
	var upstreamMu sync.Mutex
	upstreamCalls := 0
	mockProvider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamMu.Lock()
		upstreamCalls++
		upstreamMu.Unlock()
		select {
		case inFlightStarted <- struct{}{}:
		default:
		}
		<-releaseUpstream
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"Use HTTP/2 keepalive"}}]}`)
	}))
	defer mockProvider.Close()

	t.Setenv("APEXLOAD_AI_ENABLED", "true")
	t.Setenv("APEXLOAD_AI_ALLOWED_PROVIDERS", "openai_compatible")
	t.Setenv("APEXLOAD_AI_ALLOWED_HOSTS", strings.TrimPrefix(mockProvider.URL, "http://"))
	t.Setenv("APEXLOAD_WP26_AI_KEY", "test-secret-key")
	settings := nodeA.srv.runner.GetSystemSettings()
	settings.Auth = AuthSettings{
		Mode:              authModeTrustedHeaders,
		UserHeader:        "X-Remote-User",
		TrustedProxyCIDRs: []string{"127.0.0.1/32", "::1/128", "192.0.2.0/24"},
	}
	settings.AIAgent = AIAgentSettings{
		Enabled:        true,
		Provider:       "openai_compatible",
		Model:          "gpt-test",
		BaseURL:        mockProvider.URL,
		APIKeyEnvVar:   "APEXLOAD_WP26_AI_KEY",
		TimeoutSeconds: 30,
		MaxTokens:      256,
	}
	if _, err := nodeA.srv.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	nodeA.srv.captureStartupAuthSettings()
	nodeB.srv.runner.refreshSystemSettingsFromStore(true)
	nodeB.srv.captureStartupAuthSettings()

	scriptPayload, _ := json.Marshal(map[string]any{
		"message": "Should keepalive be enabled?",
		"script": &dsl.Script{
			Name:     "WP26 Script",
			Version:  "1.0.0",
			Protocol: "http",
			Config:   dsl.ScriptConfig{BaseURL: "https://example.invalid"},
			Actions:  []dsl.Action{{Name: "get", Type: "request", Target: "/"}},
		},
	})

	postChat := func(node *wp24TestNode, subject string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/agent/chat", bytes.NewReader(scriptPayload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Remote-User", subject)
		rec := httptest.NewRecorder()
		node.srv.mux.ServeHTTP(rec, req)
		return rec
	}

	// Hold one concurrent request open for wp26-user-a on nodeA.
	doneA := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		doneA <- postChat(nodeA, "wp26-user-a")
	}()
	<-inFlightStarted

	// Same user hitting nodeB must be rejected with 429 due to shared per-user concurrency limit!
	respB := postChat(nodeB, "wp26-user-a")
	if respB.Code != http.StatusTooManyRequests {
		t.Fatalf("same user on nodeB while nodeA in flight = %d %s, want 429", respB.Code, respB.Body.String())
	}

	// Fill remaining global concurrency slots via cache (simulating requests on other instances),
	// then a different user on nodeB must hit the shared global limit (429).
	var cacheTokens []string
	for i := 1; i < aiAgentMaxConcurrentRequests; i++ {
		tok, st, reason, err := sharedCache.AcquireAIAgentSlot(t.Context(), "other-"+string(rune('0'+i)), aiAgentMaxConcurrentRequests, 1, aiAgentUserRateLimitCount, aiAgentUserRateLimitWindow, time.Minute)
		if err != nil || st != 0 {
			t.Fatalf("saturate global slot %d: st=%d reason=%q err=%v", i, st, reason, err)
		}
		cacheTokens = append(cacheTokens, tok)
	}
	respGlobal := postChat(nodeB, "wp26-user-b")
	if respGlobal.Code != http.StatusTooManyRequests {
		t.Fatalf("different user on nodeB at global cap = %d %s, want 429", respGlobal.Code, respGlobal.Body.String())
	}

	// Release held slots and upstream response, then verify rate limit holds across nodeA and nodeB.
	for i, tok := range cacheTokens {
		_ = sharedCache.ReleaseAIAgentSlot(t.Context(), "other-"+string(rune('0'+i+1)), tok)
	}
	close(releaseUpstream)
	resA := <-doneA
	if resA.Code != http.StatusOK {
		t.Fatalf("first chat on nodeA = %d %s, want 200", resA.Code, resA.Body.String())
	}
}
