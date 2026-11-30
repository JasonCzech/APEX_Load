package api

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func newMiniredisCacheForTest(t *testing.T, redisServer *miniredis.Miniredis) CacheBackend {
	t.Helper()
	cache, err := newCacheBackend(cacheRuntimeConfig{
		Backend:       cacheBackendRedis,
		RedisURL:      "redis://" + redisServer.Addr() + "/0",
		KeyPrefix:     "apexload-outage-test",
		Timeout:       200 * time.Millisecond,
		DialTimeout:   200 * time.Millisecond,
		ReadTimeout:   200 * time.Millisecond,
		WriteTimeout:  200 * time.Millisecond,
		FanoutChannel: "events",
	})
	if err != nil {
		t.Fatalf("new redis cache: %v", err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	return cache
}

// awaitCacheReachable waits until cache answers again after a restart: the
// go-redis pool keeps failing dials for a while after many failed ones, as a
// real controller does when Redis returns.
func awaitCacheReachable(t *testing.T, cache CacheBackend) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		err := cache.Ping(ctx)
		cancel()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("cache still unreachable after the restart: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestIsRunStopRequestNamesOnlyRunStopRoutes(t *testing.T) {
	tests := []struct {
		method, path string
		want         bool
	}{
		{http.MethodPost, "/api/v1/tests/run-1/stop", true},
		{http.MethodPost, "/api/v1/tests/run-1/abort", true},
		{http.MethodPost, "/api/v1/ci/runs/run-1/abort", true},
		{http.MethodPost, "/api/v1/remotes/remote-1/runs/run-1/stop", true},
		{http.MethodPost, "/api/v1/remotes/remote-1/runs/run-1/abort", true},
		{http.MethodGet, "/api/v1/tests/run-1/stop", false},
		{http.MethodPost, "/api/v1/tests/run-1/start", false},
		{http.MethodPost, "/api/v1/tests//stop", false},
		{http.MethodPost, "/api/v1/tests/run-1/stop/extra", false},
		{http.MethodPost, "/api/v1/remotes/remote-1/runs/run-1/start", false},
		{http.MethodPost, "/api/v1/recorder/rec-1/stop", false},
		{http.MethodPost, "/api/v1/ci/runs", false},
		// An escaped slash splits differently and keeps the reservation.
		{http.MethodPost, "/api/v1/tests/run%2F1/stop", false},
		// A plan run stop is idempotent on its plan run too.
		{http.MethodPost, "/api/v1/execution-plans/plan-1/runs/run-1/stop", true},
		{http.MethodPost, "/api/v1/execution-plans/plan-1/runs/run-1", false},
		{http.MethodPost, "/api/v1/execution-plans/plan-1/runs", false},
		{http.MethodPost, "/api/v1/tests/run-1/pause", false},
	}
	for _, test := range tests {
		req := httptest.NewRequest(test.method, test.path, nil)
		if got := isRunStopRequest(req); got != test.want {
			t.Errorf("isRunStopRequest(%s %s) = %v, want %v", test.method, test.path, got, test.want)
		}
	}
	if isRunStopRequest(nil) {
		t.Fatal("a nil request was taken for a run stop")
	}
}

// A service account's run stop is metered on this controller while the
// shared rate-limit store is down: served within the limit, 429 past it.
// Anything else, or a middleware without the fallback, still answers 503.
func TestServiceAccountRunStopRateLimitFallsBackLocally(t *testing.T) {
	t.Setenv("APEXLOAD_API_KEY_RATE_LIMIT_PER_MINUTE", "1")
	down := &unavailableCacheBackend{info: CacheBackendInfo{Backend: cacheBackendRedis}, err: fmt.Errorf("redis down")}
	server := &Server{}
	account := &AuthenticatedServiceAccount{ID: "svc-1"}
	call := func(path string, fallback localRateLimitFunc) int {
		resp := httptest.NewRecorder()
		if enforceServiceAccountRateLimit(resp, httptest.NewRequest(http.MethodPost, path, nil), down, account, fallback) {
			return http.StatusOK
		}
		return resp.Code
	}
	if got := call("/api/v1/tests/run-1/stop", server.allowLocalRateLimit); got != http.StatusOK {
		t.Fatalf("first stop = %d, want 200", got)
	}
	if got := call("/api/v1/execution-plans/plan-1/runs/run-1/stop", server.allowLocalRateLimit); got != http.StatusTooManyRequests {
		t.Fatalf("second stop past the limit = %d, want 429", got)
	}
	if got := call("/api/v1/tests/run-1/pause", server.allowLocalRateLimit); got != http.StatusServiceUnavailable {
		t.Fatalf("pause = %d, want 503", got)
	}
	if got := call("/api/v1/tests/run-2/stop", nil); got != http.StatusServiceUnavailable {
		t.Fatalf("stop without a fallback = %d, want 503", got)
	}
}

// HA-09: while Redis/Valkey is down, a mutation carrying an Idempotency-Key
// is refused, but a run's stop and abort are served (and are served the same
// way once Redis returns, so a replayed key answers with the run's status).
func TestRunStopAndAbortServedWhileIdempotencyStoreIsDown(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_API_KEY_RATE_LIMIT_PER_MINUTE", "100")
	redisServer := miniredis.RunT(t)
	cache := newMiniredisCacheForTest(t, redisServer)
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore returned error: %v", err)
	}
	defer store.Close()

	const apiKey = "apexload-outage-stop-service-account-key"
	sum := sha256.Sum256([]byte(apiKey))
	now := time.Now()
	if err := store.SaveServiceAccount(&storage.ServiceAccount{
		ID:          "svc-outage-stop",
		Name:        "Outage Stop Automation",
		KeyHash:     fmt.Sprintf("%x", sum[:]),
		Active:      true,
		GlobalRoles: []string{RoleSystemAdmin},
		Scopes:      []string{"automation:*"},
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("SaveServiceAccount returned error: %v", err)
	}

	server := NewServer(ServerConfig{Store: store, Cache: cache, MaxConcurrent: 2, Addr: ":8080"})
	enableTrustedHeaderAuth(t, server)
	server.runner.StoreScript(&dsl.Script{
		ID:       "script-outage-stop",
		Name:     "Outage Stop Script",
		Protocol: "http",
		Version:  "1.0.0",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.com"},
		Actions:  []dsl.Action{{Name: "step", Type: "request", Target: "/"}},
	})
	scheduledTest := func(name string) string {
		t.Helper()
		scheduledAt := time.Now().UTC().Add(time.Hour)
		run, err := server.runner.CreateTest(CreateTestRequest{
			Name:             name,
			Duration:         "30s",
			ScriptID:         "script-outage-stop",
			VUsers:           1,
			ScheduledStartAt: &scheduledAt,
		})
		if err != nil {
			t.Fatalf("CreateTest returned error: %v", err)
		}
		return run.ID
	}
	asAdmin := func(method, path, key string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("X-Auth-Request-User", "alice")
		req.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		return resp
	}
	asServiceAccount := func(method, path, key string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("X-APEXLoad-API-Key", apiKey)
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		return resp
	}
	wantStatus := func(id, want string) {
		t.Helper()
		if stored, ok := server.runner.GetTest(id); !ok || stored.Status != want {
			t.Fatalf("test %s = %#v, want %s", id, stored, want)
		}
	}

	stopped := scheduledTest("Stopped during the outage")
	aborted := scheduledTest("Aborted during the outage")
	byKey := scheduledTest("Stopped by an API key during the outage")

	redisServer.Close()

	// The control: any other keyed mutation still needs the shared cache.
	if resp := asAdmin(http.MethodPost, "/api/v1/system/usage/snapshots", "snapshot-during-outage"); resp.Code != http.StatusServiceUnavailable {
		t.Fatalf("keyed snapshot during the outage = %d %s, want 503 from the idempotency store", resp.Code, resp.Body.String())
	}
	if resp := asAdmin(http.MethodPost, "/api/v1/system/usage/snapshots", ""); resp.Code != http.StatusCreated {
		t.Fatalf("unkeyed snapshot during the outage = %d %s, want 201", resp.Code, resp.Body.String())
	}
	if resp := asServiceAccount(http.MethodGet, "/api/v1/system/settings", ""); resp.Code != http.StatusServiceUnavailable {
		t.Fatalf("API-key read during the outage = %d %s, want 503 from the rate limit", resp.Code, resp.Body.String())
	}

	if resp := asAdmin(http.MethodPost, "/api/v1/tests/"+stopped+"/stop", "stop-key"); resp.Code != http.StatusOK {
		t.Fatalf("stop during the outage = %d %s, want 200", resp.Code, resp.Body.String())
	}
	wantStatus(stopped, "ABORTED")
	if resp := asAdmin(http.MethodPost, "/api/v1/tests/"+aborted+"/abort", "abort-key"); resp.Code != http.StatusOK {
		t.Fatalf("abort during the outage = %d %s, want 200", resp.Code, resp.Body.String())
	}
	wantStatus(aborted, "ABORTED")
	// A service account is rate limited through the same cache: its stop is
	// served, metered by this controller.
	if resp := asServiceAccount(http.MethodPost, "/api/v1/tests/"+byKey+"/stop", "api-key-stop"); resp.Code != http.StatusOK || resp.Header().Get("X-RateLimit-Limit") != "100" {
		t.Fatalf("API-key stop during the outage = %d %v %s, want 200 metered locally", resp.Code, resp.Header(), resp.Body.String())
	}
	wantStatus(byKey, "ABORTED")
	// A retry while the cache is still down is answered the same way.
	if resp := asAdmin(http.MethodPost, "/api/v1/tests/"+stopped+"/stop", "stop-key"); resp.Code != http.StatusOK {
		t.Fatalf("stop retried during the outage = %d %s, want 200", resp.Code, resp.Body.String())
	}
	// A keyed execution-plan run stop reaches its handler too (which answers
	// 404 for a plan that does not exist), by a user or a service account,
	// instead of a 503 from the idempotency store.
	for name, send := range map[string]func(method, path, key string) *httptest.ResponseRecorder{"user": asAdmin, "service account": asServiceAccount} {
		resp := send(http.MethodPost, "/api/v1/execution-plans/plan-missing/runs/run-missing/stop", "plan-stop-key")
		if resp.Code != http.StatusNotFound {
			t.Fatalf("keyed plan run stop by a %s during the outage = %d %s, want the handler's 404", name, resp.Code, resp.Body.String())
		}
	}

	if err := redisServer.Restart(); err != nil {
		t.Fatalf("restart miniredis: %v", err)
	}
	awaitCacheReachable(t, cache)
	// The same keys replayed once Redis is back: no reservation, no 409; the
	// run is already ended, and the answer says so.
	for _, replay := range []struct{ path, key string }{
		{"/api/v1/tests/" + stopped + "/stop", "stop-key"},
		{"/api/v1/tests/" + aborted + "/abort", "abort-key"},
	} {
		resp := asAdmin(http.MethodPost, replay.path, replay.key)
		if resp.Code != http.StatusOK || !strings.Contains(strings.ToLower(resp.Body.String()), `"status":"aborted"`) {
			t.Fatalf("replay of %s after Redis returned = %d %s, want 200 with the ended status", replay.path, resp.Code, resp.Body.String())
		}
	}
	if resp := asServiceAccount(http.MethodPost, "/api/v1/tests/"+byKey+"/stop", "api-key-stop"); resp.Code != http.StatusOK || resp.Header().Get("X-RateLimit-Limit") != "100" {
		t.Fatalf("API-key stop after Redis returned = %d %v %s, want 200 metered by the shared cache", resp.Code, resp.Header(), resp.Body.String())
	}
	// Metered by the shared cache again, not by this controller's fallback.
	if count, err := redisServer.Get("apexload-outage-test:rate-limit:service-account:svc-outage-stop"); err != nil || count != "1" {
		t.Fatalf("shared rate-limit count after Redis returned = %q (%v), want 1", count, err)
	}
	wantStatus(stopped, "ABORTED")
	// Other keyed mutations reserve their keys again.
	if resp := asAdmin(http.MethodPost, "/api/v1/system/usage/snapshots", "snapshot-after-outage"); resp.Code != http.StatusCreated {
		t.Fatalf("keyed snapshot after the outage = %d %s, want 201", resp.Code, resp.Body.String())
	}
	if resp := asAdmin(http.MethodPost, "/api/v1/system/usage/snapshots", "snapshot-after-outage"); resp.Code != http.StatusConflict {
		t.Fatalf("duplicate keyed snapshot after the outage = %d %s, want 409", resp.Code, resp.Body.String())
	}
}

// levelRecorder is a slog handler that keeps the level of each record.
type levelRecorder struct {
	mu     sync.Mutex
	levels []slog.Level
}

func (h *levelRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (h *levelRecorder) Handle(_ context.Context, record slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.levels = append(h.levels, record.Level)
	return nil
}
func (h *levelRecorder) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *levelRecorder) WithGroup(string) slog.Handler      { return h }

func (h *levelRecorder) last() slog.Level {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.levels[len(h.levels)-1]
}

// Shared-cache failures warn once per kind and interval, at DEBUG between.
func TestLogCacheUnavailableThrottlesPerKind(t *testing.T) {
	recorder := &levelRecorder{}
	logger := slog.New(recorder)
	kind := "test-kind-" + t.Name()
	other := kind + "-other"
	start := time.Unix(2_000_000, 0)
	for _, step := range []struct {
		kind string
		at   time.Duration
		want slog.Level
	}{
		{kind, 0, slog.LevelWarn},
		{kind, time.Second, slog.LevelDebug},
		{other, time.Second, slog.LevelWarn},
		{kind, localRateLimitWarnInterval - time.Nanosecond, slog.LevelDebug},
		{kind, localRateLimitWarnInterval, slog.LevelWarn},
		{other, localRateLimitWarnInterval, slog.LevelDebug},
		{kind, localRateLimitWarnInterval + time.Second, slog.LevelDebug},
	} {
		logCacheUnavailableAt(logger, start.Add(step.at), step.kind, "cache unavailable")
		if got := recorder.last(); got != step.want {
			t.Fatalf("%s at +%s logged at %s, want %s", step.kind, step.at, got, step.want)
		}
	}
}

// A run stop never reserves its key, so a duplicate is answered by the run
// rather than refused with 409, whether or not the cache is up.
func TestEnforceIdempotencyKeySkipsRunStops(t *testing.T) {
	cache := newMemoryCacheBackend(cacheRuntimeConfig{KeyPrefix: "idempotency-stop"})
	resolution := authResolution{User: &AuthenticatedUser{Subject: "alice"}}
	for attempt := 0; attempt < 2; attempt++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tests/run-1/stop", nil)
		req.Header.Set("Idempotency-Key", "stop-twice")
		resp := httptest.NewRecorder()
		reservation, ok := enforceIdempotencyKey(resp, req, cache, resolution)
		if !ok || reservation != nil {
			t.Fatalf("attempt %d: reservation=%#v ok=%v status=%d, want no reservation and pass", attempt, reservation, ok, resp.Code)
		}
	}
	down := &unavailableCacheBackend{info: CacheBackendInfo{Backend: cacheBackendRedis}, err: fmt.Errorf("redis down")}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ci/runs/run-1/abort", nil)
	req.Header.Set("Idempotency-Key", "abort-while-down")
	if reservation, ok := enforceIdempotencyKey(httptest.NewRecorder(), req, down, resolution); !ok || reservation != nil {
		t.Fatalf("CI abort with the cache down: reservation=%#v ok=%v, want pass", reservation, ok)
	}
	planStop := httptest.NewRequest(http.MethodPost, "/api/v1/execution-plans/plan-1/runs/run-1/stop", nil)
	planStop.Header.Set("Idempotency-Key", "plan-stop-while-down")
	if reservation, ok := enforceIdempotencyKey(httptest.NewRecorder(), planStop, down, resolution); !ok || reservation != nil {
		t.Fatalf("plan run stop with the cache down: reservation=%#v ok=%v, want pass", reservation, ok)
	}
	other := httptest.NewRequest(http.MethodPost, "/api/v1/tests/run-1/pause", nil)
	other.Header.Set("Idempotency-Key", "pause-while-down")
	resp := httptest.NewRecorder()
	if _, ok := enforceIdempotencyKey(resp, other, down, resolution); ok || resp.Code != http.StatusServiceUnavailable {
		t.Fatalf("pause with the cache down: ok=%v status=%d, want 503", ok, resp.Code)
	}
}

// HA-09: a reverse generator's reconnect and the login routes are metered by
// this controller while the shared cache is down, instead of refused; the
// limit still applies, and the shared cache meters again once it is back.
func TestSharedOrLocalRateLimitFallsBackWhileCacheIsDown(t *testing.T) {
	t.Setenv(reverseGatewayRateLimitEnvVar, "2")
	redisServer := miniredis.RunT(t)
	server := &Server{cache: newMiniredisCacheForTest(t, redisServer)}
	attempt := func() int {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/generator-gateway/connect", nil)
		req.RemoteAddr = "10.0.0.7:50000"
		resp := httptest.NewRecorder()
		if server.allowReverseGatewayAttempt(resp, req, "target-1") {
			return http.StatusOK
		}
		return resp.Code
	}

	redisServer.Close()
	for i, want := range []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests} {
		if got := attempt(); got != want {
			t.Fatalf("attempt %d with the cache down = %d, want %d", i+1, got, want)
		}
	}

	if err := redisServer.Restart(); err != nil {
		t.Fatalf("restart miniredis: %v", err)
	}
	awaitCacheReachable(t, server.cache)
	// The shared cache meters from its own count, not the local one.
	for i, want := range []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests} {
		if got := attempt(); got != want {
			t.Fatalf("attempt %d after the cache returned = %d, want %d", i+1, got, want)
		}
	}

	// A request whose own context ended keeps the cache's error and never
	// reaches the local limiter.
	redisServer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	untouched := &Server{cache: server.cache}
	if _, _, err := untouched.allowSharedOrLocalRateLimit(ctx, "test", "canceled", 1, time.Minute); err == nil {
		t.Fatal("rate limit for a canceled request returned no error")
	}
	if untouched.localRateLimits != nil {
		t.Fatal("a canceled request was metered by the local limiter")
	}
}
