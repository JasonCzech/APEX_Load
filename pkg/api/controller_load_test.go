package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestComputeControllerLoadComponentsAndBounds(t *testing.T) {
	settings := defaultControllerScalingSettings()
	settings.MaxActiveMetricStreamsPerSlot = 10
	settings.MaxHostedSessionsPerSlot = 4

	cases := []struct {
		name      string
		in        controllerLoadInputs
		fanoutMs  float64
		wantComp  string
		wantValue float64
		wantScore float64
	}{
		{
			name:      "all zero",
			in:        controllerLoadInputs{},
			fanoutMs:  500,
			wantComp:  "cpu",
			wantValue: 0,
			wantScore: 0,
		},
		{
			name: "heap bounds and clamping above 1",
			in: controllerLoadInputs{
				HeapInuseBytes:   2048,
				MemoryLimitBytes: 1024,
			},
			fanoutMs:  500,
			wantComp:  "heap",
			wantValue: 1,
			wantScore: 1,
		},
		{
			name: "cpu NaN clamped to zero and negative clamped to zero",
			in: controllerLoadInputs{
				CPUUtilizationRatio: math.NaN(),
				WebSocketClients:    maxHubClients / 2,
			},
			fanoutMs:  500,
			wantComp:  "cpu",
			wantValue: 0,
			wantScore: 0.5,
		},
		{
			name: "metric streams dominate",
			in: controllerLoadInputs{
				ActiveMetricStreams: 8,
			},
			fanoutMs:  500,
			wantComp:  "metric_streams",
			wantValue: 0.8,
			wantScore: 0.8,
		},
		{
			name: "hosted sessions dominate",
			in: controllerLoadInputs{
				HostedSessions: 3,
			},
			fanoutMs:  500,
			wantComp:  "sessions",
			wantValue: 0.75,
			wantScore: 0.75,
		},
		{
			name: "fanout lag dominates",
			in: controllerLoadInputs{
				MaxFanoutLagMs: 450,
			},
			fanoutMs:  500,
			wantComp:  "fanout_lag",
			wantValue: 0.9,
			wantScore: 0.9,
		},
		{
			name: "db pool utilization dominates",
			in: controllerLoadInputs{
				DBPool: storage.DatabasePoolStats{
					PrimaryInUse:   15,
					PrimaryMaxOpen: 25,
				},
			},
			fanoutMs:  500,
			wantComp:  "db_pool_wait",
			wantValue: 0.6,
			wantScore: 0.6,
		},
		{
			name: "single-connection sqlite pool ignores in-use occupancy without wait duration",
			in: controllerLoadInputs{
				DBPool: storage.DatabasePoolStats{
					PrimaryInUse:   1,
					PrimaryMaxOpen: 1,
				},
			},
			fanoutMs:  500,
			wantComp:  "db_pool_wait",
			wantValue: 0,
			wantScore: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			comps, score := computeControllerLoadComponents(tc.in, settings, tc.fanoutMs)
			if math.Abs(comps[tc.wantComp]-tc.wantValue) > 1e-9 {
				t.Fatalf("component %s = %v, want %v (all=%v)", tc.wantComp, comps[tc.wantComp], tc.wantValue, comps)
			}
			if math.Abs(score-tc.wantScore) > 1e-9 {
				t.Fatalf("score = %v, want %v", score, tc.wantScore)
			}
		})
	}
}

func TestControllerLoadSamplerHysteresis(t *testing.T) {
	settings := defaultControllerScalingSettings()
	settings.PlacementThreshold = 0.75
	settings.ReleaseHysteresis = 0.10 // release at <= 0.65
	settings.MaxHostedSessionsPerSlot = 100

	sampler := newControllerLoadSampler()
	base := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

	step := func(sessions int, hasSlot bool, dt time.Duration) controllerLoadSnapshot {
		return sampler.advance(controllerLoadInputs{
			HostedSessions: sessions,
			HasSlot:        hasSlot,
		}, settings, 500, runtime.MemStats{}, 0, false, base.Add(dt))
	}

	if snap := step(70, true, time.Second); snap.Saturated || snap.State != "accepting" {
		t.Fatalf("0.70 should stay accepting, got %+v", snap)
	}
	if snap := step(75, true, 2*time.Second); !snap.Saturated || snap.State != "saturated" {
		t.Fatalf("0.75 should become saturated, got %+v", snap)
	}
	if snap := step(68, true, 3*time.Second); !snap.Saturated || snap.State != "saturated" {
		t.Fatalf("0.68 inside hysteresis band should stay saturated, got %+v", snap)
	}
	if snap := step(65, true, 4*time.Second); snap.Saturated || snap.State != "accepting" {
		t.Fatalf("0.65 at release threshold should become accepting, got %+v", snap)
	}
	if snap := step(90, false, 5*time.Second); snap.State != "standby" {
		t.Fatalf("without slot should report standby, got %+v", snap)
	}
}

func TestValidateControllerScalingSettings(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*ControllerScalingSettings)
		wantErr bool
	}{
		{name: "defaults valid", mutate: func(*ControllerScalingSettings) {}, wantErr: false},
		{name: "placement NaN", mutate: func(s *ControllerScalingSettings) { s.PlacementThreshold = math.NaN() }, wantErr: true},
		{name: "placement zero", mutate: func(s *ControllerScalingSettings) { s.PlacementThreshold = 0 }, wantErr: true},
		{name: "scale_out below placement", mutate: func(s *ControllerScalingSettings) { s.ScaleOutThreshold = 0.5 }, wantErr: true},
		{name: "hysteresis too small", mutate: func(s *ControllerScalingSettings) { s.ReleaseHysteresis = 0.005 }, wantErr: true},
		{name: "hysteresis >= placement", mutate: func(s *ControllerScalingSettings) { s.ReleaseHysteresis = s.PlacementThreshold }, wantErr: true},
		{name: "max streams zero", mutate: func(s *ControllerScalingSettings) { s.MaxActiveMetricStreamsPerSlot = 0 }, wantErr: true},
		{name: "max sessions zero", mutate: func(s *ControllerScalingSettings) { s.MaxHostedSessionsPerSlot = 0 }, wantErr: true},
		{name: "negative cooldown", mutate: func(s *ControllerScalingSettings) { s.ScaleInCooldownSeconds = -1 }, wantErr: true},
		{name: "max slots invalid zero override", mutate: func(s *ControllerScalingSettings) { s.MaxSlots = -1 }, wantErr: true},
		{name: "max slots too large", mutate: func(s *ControllerScalingSettings) { s.MaxSlots = 65 }, wantErr: true},
		{name: "max slots valid", mutate: func(s *ControllerScalingSettings) { s.MaxSlots = 12 }, wantErr: false},
		{name: "standbys negative", mutate: func(s *ControllerScalingSettings) { v := -1; s.Standbys = &v }, wantErr: true},
		{name: "standbys too large", mutate: func(s *ControllerScalingSettings) { v := 65; s.Standbys = &v }, wantErr: true},
		{name: "standbys valid zero", mutate: func(s *ControllerScalingSettings) { v := 0; s.Standbys = &v }, wantErr: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := defaultControllerScalingSettings()
			tc.mutate(&s)
			err := validateControllerScalingSettings(s)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v, wantErr=%t", err, tc.wantErr)
			}
		})
	}
}

func TestControllerRegistryTwoProcessesAndAdminRoute(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "controllers.db")
	store1, err := storage.NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("store1: %v", err)
	}
	defer store1.Close()
	store2, err := storage.NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("store2: %v", err)
	}
	defer store2.Close()

	ctx := context.Background()
	s1 := NewServer(ServerConfig{Addr: "127.0.0.1:0", Store: store1})
	s2 := NewServer(ServerConfig{Addr: "127.0.0.1:0", Store: store2})
	s1.controllerID = "controller-one"
	s2.controllerID = "controller-two"

	if err := s1.registerControllerInstanceOnce(ctx); err != nil {
		t.Fatalf("register s1: %v", err)
	}
	if err := s2.registerControllerInstanceOnce(ctx); err != nil {
		t.Fatalf("register s2: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/controllers", nil)
	resp := httptest.NewRecorder()
	s1.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/system/controllers status = %d body=%s", resp.Code, resp.Body.String())
	}
	if strings.Contains(resp.Body.String(), "process_nonce") || strings.Contains(resp.Body.String(), s1.processNonce) {
		t.Fatalf("response leaked process_nonce: %s", resp.Body.String())
	}
	var payload ControllerInstancesResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Controllers) != 2 {
		t.Fatalf("controllers count = %d, want 2 (%+v)", len(payload.Controllers), payload.Controllers)
	}

	// Verify RBAC enforcement when local auth is enabled (non-system_admin denied).
	authStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatalf("authStore: %v", err)
	}
	defer authStore.Close()
	authServer := NewServer(ServerConfig{Addr: "127.0.0.1:0", Store: authStore})
	settings := authServer.runner.GetSystemSettings()
	settings.Auth.Mode = authModeTrustedHeaders
	settings.Auth.TrustedProxyCIDRs = []string{"127.0.0.1/32"}
	if _, err := authServer.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	deniedReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/controllers", nil)
	deniedReq.RemoteAddr = "127.0.0.1:12345"
	deniedReq.Header.Set("X-Auth-Request-User", "viewer-1")
	deniedReq.Header.Set("X-APEXLoad-Roles", RoleViewer)
	deniedResp := httptest.NewRecorder()
	authServer.mux.ServeHTTP(deniedResp, deniedReq)
	if deniedResp.Code != http.StatusForbidden {
		t.Fatalf("viewer status = %d, want 403", deniedResp.Code)
	}

	adminReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/controllers", nil)
	adminReq.RemoteAddr = "127.0.0.1:12345"
	adminReq.Header.Set("X-Auth-Request-User", "admin-1")
	adminReq.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
	adminResp := httptest.NewRecorder()
	authServer.mux.ServeHTTP(adminResp, adminReq)
	if adminResp.Code != http.StatusOK {
		t.Fatalf("sysadmin status = %d, want 200 body=%s", adminResp.Code, adminResp.Body.String())
	}

	// Verify /metrics exports every new WP1.1 / WP1.3 metric exactly once.
	mReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	mResp := httptest.NewRecorder()
	s1.mux.ServeHTTP(mResp, mReq)
	if mResp.Code != http.StatusOK {
		t.Fatalf("/metrics status = %d", mResp.Code)
	}
	mBody := mResp.Body.String()
	var sampleLines []string
	for _, line := range strings.Split(mBody, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		sampleLines = append(sampleLines, trimmed)
	}
	samplesText := "\n" + strings.Join(sampleLines, "\n") + "\n"
	expectedMetrics := []string{
		"\napexload_controller_gomaxprocs ",
		"\napexload_controller_goroutines ",
		"\napexload_controller_memory_limit_bytes ",
		"\napexload_controller_heap_inuse_bytes ",
		"\napexload_controller_heap_alloc_bytes ",
		"\napexload_controller_cpu_seconds_total ",
		"\napexload_controller_cpu_utilization_ratio ",
		fmt.Sprintf("\napexload_controller_db_open_connections{pool=%q}", "primary"),
		fmt.Sprintf("\napexload_controller_db_in_use_connections{pool=%q}", "primary"),
		fmt.Sprintf("\napexload_controller_db_max_open_connections{pool=%q}", "primary"),
		fmt.Sprintf("\napexload_controller_db_wait_count_total{pool=%q}", "primary"),
		fmt.Sprintf("\napexload_controller_db_wait_duration_seconds_total{pool=%q}", "primary"),
		"\napexload_controller_active_metric_streams ",
		"\napexload_controller_hosted_sessions ",
		"\napexload_controller_load_score ",
		fmt.Sprintf("\napexload_controller_load_component{component=%q}", "cpu"),
		fmt.Sprintf("\napexload_controller_load_component{component=%q}", "heap"),
		fmt.Sprintf("\napexload_controller_load_component{component=%q}", "db_pool_wait"),
	}
	for _, needle := range expectedMetrics {
		if got := strings.Count(samplesText, needle); got != 1 {
			t.Fatalf("metric %q sample count = %d, want 1", strings.TrimSpace(needle), got)
		}
	}
}

func TestControllerScalingPartialPUTAndReset(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "settings.db"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	defer store.Close()
	server := NewServer(ServerConfig{Addr: "127.0.0.1:0", Store: store})

	custom := `{"controller_scaling":{"placement_threshold":0.70,"scale_out_threshold":0.85,"release_hysteresis":0.12,"max_active_metric_streams_per_slot":48,"max_hosted_sessions_per_slot":24,"scale_out_cooldown_seconds":45,"scale_in_cooldown_seconds":180}}`
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, withCurrentSystemSettingsIfMatch(httptest.NewRequest(http.MethodPut, "/api/v1/system/settings", bytes.NewBufferString(custom)), server))
	if resp.Code != http.StatusOK {
		t.Fatalf("custom PUT status = %d body=%s", resp.Code, resp.Body.String())
	}

	// Omitting controller_scaling on an unrelated PUT must preserve custom settings.
	partial := `{"general":{"api_endpoint":":8080","max_concurrent_tests":10,"metrics_interval_seconds":2}}`
	partialResp := httptest.NewRecorder()
	server.mux.ServeHTTP(partialResp, withCurrentSystemSettingsIfMatch(httptest.NewRequest(http.MethodPut, "/api/v1/system/settings", bytes.NewBufferString(partial)), server))
	if partialResp.Code != http.StatusOK {
		t.Fatalf("partial PUT status = %d body=%s", partialResp.Code, partialResp.Body.String())
	}
	if got := server.runner.GetSystemSettings().ControllerScaling; got.PlacementThreshold != 0.70 || got.MaxActiveMetricStreamsPerSlot != 48 {
		t.Fatalf("omitted controller_scaling wiped: %+v", got)
	}

	// Explicit empty reset returns controller_scaling to defaults.
	reset := `{"controller_scaling":{}}`
	resetResp := httptest.NewRecorder()
	server.mux.ServeHTTP(resetResp, withCurrentSystemSettingsIfMatch(httptest.NewRequest(http.MethodPut, "/api/v1/system/settings", bytes.NewBufferString(reset)), server))
	if resetResp.Code != http.StatusOK {
		t.Fatalf("reset PUT status = %d body=%s", resetResp.Code, resetResp.Body.String())
	}
	if got := server.runner.GetSystemSettings().ControllerScaling; got != defaultControllerScalingSettings() {
		t.Fatalf("reset controller_scaling = %+v, want %+v", got, defaultControllerScalingSettings())
	}

	// Partial controller_scaling update keeps omitted fields at defaults.
	partialSection := `{"controller_scaling":{"placement_threshold":0.72}}`
	partialSectionResp := httptest.NewRecorder()
	server.mux.ServeHTTP(partialSectionResp, withCurrentSystemSettingsIfMatch(httptest.NewRequest(http.MethodPut, "/api/v1/system/settings", bytes.NewBufferString(partialSection)), server))
	if partialSectionResp.Code != http.StatusOK {
		t.Fatalf("partial section PUT status = %d body=%s", partialSectionResp.Code, partialSectionResp.Body.String())
	}
	if got := server.runner.GetSystemSettings().ControllerScaling; got.PlacementThreshold != 0.72 || got.ScaleOutThreshold != defaultControllerScalingSettings().ScaleOutThreshold {
		t.Fatalf("partial section controller_scaling = %+v", got)
	}

	// Explicit zero cooldowns are valid and must not be overwritten by defaults.
	zeroCooldown := `{"controller_scaling":{"scale_out_cooldown_seconds":0,"scale_in_cooldown_seconds":0}}`
	zeroResp := httptest.NewRecorder()
	server.mux.ServeHTTP(zeroResp, withCurrentSystemSettingsIfMatch(httptest.NewRequest(http.MethodPut, "/api/v1/system/settings", bytes.NewBufferString(zeroCooldown)), server))
	if zeroResp.Code != http.StatusOK {
		t.Fatalf("zero cooldown PUT status = %d body=%s", zeroResp.Code, zeroResp.Body.String())
	}
	if got := server.runner.GetSystemSettings().ControllerScaling; got.ScaleOutCooldownSeconds != 0 || got.ScaleInCooldownSeconds != 0 || got.PlacementThreshold != defaultControllerScalingSettings().PlacementThreshold {
		t.Fatalf("zero cooldown controller_scaling = %+v", got)
	}

	// Explicit invalid fields (including partial-zero and all-zero threshold/cap payloads) must be rejected with 400 Bad Request.
	for _, invalid := range []string{
		`{"controller_scaling":{"placement_threshold":0}}`,
		`{"controller_scaling":{"scale_out_threshold":0}}`,
		`{"controller_scaling":{"release_hysteresis":0}}`,
		`{"controller_scaling":{"max_active_metric_streams_per_slot":0}}`,
		`{"controller_scaling":{"max_hosted_sessions_per_slot":0}}`,
		`{"controller_scaling":{"placement_threshold":0,"scale_out_threshold":0.8}}`,
		`{"controller_scaling":{"scale_out_threshold":0.5}}`,
		`{"controller_scaling":{"max_slots":0}}`,
		`{"controller_scaling":{"max_slots":65}}`,
		`{"controller_scaling":{"standbys":-1}}`,
		`{"controller_scaling":{"standbys":65}}`,
		`{"controller_scaling":{"placement_threshold":0,"scale_out_threshold":0,"release_hysteresis":0,"max_active_metric_streams_per_slot":0,"max_hosted_sessions_per_slot":0,"scale_out_cooldown_seconds":0,"scale_in_cooldown_seconds":0}}`,
	} {
		invResp := httptest.NewRecorder()
		server.mux.ServeHTTP(invResp, withCurrentSystemSettingsIfMatch(httptest.NewRequest(http.MethodPut, "/api/v1/system/settings", bytes.NewBufferString(invalid)), server))
		if invResp.Code != http.StatusBadRequest {
			t.Fatalf("invalid payload %s status = %d, want 400 (body=%s)", invalid, invResp.Code, invResp.Body.String())
		}
	}

	validOverride := `{"controller_scaling":{"max_slots":6,"standbys":0}}`
	ovrResp := httptest.NewRecorder()
	server.mux.ServeHTTP(ovrResp, withCurrentSystemSettingsIfMatch(httptest.NewRequest(http.MethodPut, "/api/v1/system/settings", bytes.NewBufferString(validOverride)), server))
	if ovrResp.Code != http.StatusOK {
		t.Fatalf("valid max_slots/standbys PUT status = %d body=%s", ovrResp.Code, ovrResp.Body.String())
	}
	gotScaling := server.runner.GetSystemSettings().ControllerScaling
	if gotScaling.MaxSlots != 6 || gotScaling.Standbys == nil || *gotScaling.Standbys != 0 {
		t.Fatalf("unexpected controller_scaling override: %+v", gotScaling)
	}
}

func TestSampleControllerLoadSubtractsDistributedCadenceOnlyForDistributedRuns(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "cadence.db"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	defer store.Close()
	backend := newDistributedExecutionBackend([]string{"gen-1:50051"}, time.Second, nil)
	server := NewServer(ServerConfig{Addr: "127.0.0.1:0", Store: store})
	backend.activeMetricStreams.Store(2)
	server.runner.setExecutionBackend(backend)

	// Configure a non-1s metrics interval to verify distributed lag subtracts
	// the fixed 1000ms publish gate rather than MetricsIntervalSeconds.
	settings := server.runner.GetSystemSettings()
	settings.General.MetricsIntervalSeconds = 3
	if _, err := server.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}

	server.runner.mu.Lock()
	server.runner.tests["dist-run"] = &ManagedTest{
		ID:                     "dist-run",
		Status:                 "RUNNING",
		distributedTestRuntime: distributedTestRuntime{remoteClientsByTarget: map[string]generatorClient{"gen-1:50051": nil}},
		LiveMetrics: &LiveMetrics{
			Telemetry: &TelemetryHealth{
				ControllerFanoutLagMs: 1200,
			},
		},
	}
	server.runner.mu.Unlock()

	snap := server.sampleControllerLoad()
	if math.Abs(snap.Components["fanout_lag"]-0.4) > 1e-6 {
		t.Fatalf("distributed fanout_lag = %v, want 0.4 ((1200-1000)/500) all=%+v", snap.Components["fanout_lag"], snap.Components)
	}

	// A concurrent local run's lag must not have 1000ms subtracted.
	server.runner.mu.Lock()
	server.runner.tests["dist-run"].LiveMetrics.Telemetry.ControllerFanoutLagMs = 950
	server.runner.tests["local-run"] = &ManagedTest{
		ID:     "local-run",
		Status: "RUNNING",
		LiveMetrics: &LiveMetrics{
			Telemetry: &TelemetryHealth{
				ControllerFanoutLagMs: 300,
			},
		},
	}
	server.runner.mu.Unlock()
	snapLocal := server.sampleControllerLoad()
	if math.Abs(snapLocal.Components["fanout_lag"]-0.6) > 1e-6 {
		t.Fatalf("local run fanout_lag = %v, want 0.6 (300/500) all=%+v", snapLocal.Components["fanout_lag"], snapLocal.Components)
	}
}

func TestControllerLoadSamplersIsolatedAndZeroElapsedSafe(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "isolated.db"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	defer store.Close()
	server := NewServer(ServerConfig{Addr: "127.0.0.1:0", Store: store})
	base := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

	var hbNow, mNow time.Time
	var hbCPU, mCPU float64
	server.controllerLoad.now = func() time.Time { return hbNow }
	server.controllerLoad.readCPUSeconds = func() (float64, bool) { return hbCPU, true }
	server.metricsControllerLoad.now = func() time.Time { return mNow }
	server.metricsControllerLoad.readCPUSeconds = func() (float64, bool) { return mCPU, true }

	hbNow, hbCPU = base, 10.0
	_ = server.sampleControllerLoad()
	// Metrics scrapes with a spike must not poison the heartbeat sampler.
	mNow, mCPU = base.Add(time.Second), 1.0
	_ = server.sampleControllerLoadForMetrics()
	mNow, mCPU = base.Add(time.Second+10*time.Millisecond), 2.0
	mSnap := server.sampleControllerLoadForMetrics()
	// SO-76: a 10 ms burst is averaged over the 30 s window and latches
	// nothing (this used to assert that it saturated the metrics sampler).
	if mSnap.Saturated {
		t.Fatalf("a 10 ms CPU burst latched the metrics sampler saturated: %+v", mSnap)
	}
	// Duplicate timestamp must not clobber baseline CPU seconds or lose delta.
	hbNow, hbCPU = base.Add(5*time.Second), 10.5
	_ = server.sampleControllerLoad()
	hbNow, hbCPU = base.Add(5*time.Second), 15.0 // elapsed == 0, ignored
	dupSnap := server.sampleControllerLoad()
	if dupSnap.Saturated {
		t.Fatalf("heartbeat sampler was poisoned by metrics scrape or zero-elapsed call: %+v", dupSnap)
	}
	// Next real step averages from the window's baseline (10.0 at base) over
	// the full 30 s window (SO-76), not the raw 5 s step.
	hbNow, hbCPU = base.Add(10*time.Second), 11.5
	stepSnap := server.sampleControllerLoad()
	expectedCPU := 1.5 / (controllerLoadWindow.Seconds() * float64(max(1, stepSnap.GOMAXPROCS)))
	if math.Abs(stepSnap.CPUUtilizationRatio-expectedCPU) > 1e-6 {
		t.Fatalf("CPUUtilizationRatio = %v, want %v", stepSnap.CPUUtilizationRatio, expectedCPU)
	}
}

func TestControllerWrappingKeyStatusAllStates(t *testing.T) {
	t.Setenv("APEXLOAD_WRAPPING_MASTER_KEY", "")
	unconfigured := &Server{}
	if got := unconfigured.controllerWrappingKeyStatus(); got != "unconfigured" {
		t.Fatalf("unconfigured wrapping key status = %q, want unconfigured", got)
	}

	checking := &Server{}
	checking.recordWrappingKeyStatus(wrappingKeyCheckStatus{walking: true})
	if got := checking.controllerWrappingKeyStatus(); got != "checking" {
		t.Fatalf("walking wrapping key status = %q, want checking", got)
	}

	unverified := &Server{}
	unverified.recordWrappingKeyStatus(wrappingKeyCheckStatus{unverified: true})
	if got := unverified.controllerWrappingKeyStatus(); got != "unverified" {
		t.Fatalf("unverified wrapping key status = %q, want unverified", got)
	}

	unreachable := &Server{}
	unreachable.wrappingKey.mu.Lock()
	unreachable.wrappingKey.unreachable = errors.New("kms timeout")
	unreachable.wrappingKey.mu.Unlock()
	if got := unreachable.controllerWrappingKeyStatus(); got != "unreachable" {
		t.Fatalf("unreachable wrapping key status = %q, want unreachable", got)
	}

	refusedUnreachable := &Server{}
	refusedUnreachable.wrappingKey.mu.Lock()
	refusedUnreachable.wrappingKey.unreachable = fmt.Errorf("wrapped: %w", keywrap.ErrKeyServiceRefused)
	refusedUnreachable.wrappingKey.mu.Unlock()
	if got := refusedUnreachable.controllerWrappingKeyStatus(); got != "refused" {
		t.Fatalf("ErrKeyServiceRefused wrapping key status = %q, want refused", got)
	}

	// Continuity key wrapper on runner must also count as configured/healthy.
	wrapper, err := keywrap.NewLocalAESKeyWrapper(keywrap.LocalKeyOptions{
		Key:   []byte("0123456789abcdef0123456789abcdef"),
		KeyID: "test",
	})
	if err != nil {
		t.Fatalf("NewLocalAESKeyWrapper: %v", err)
	}
	runnerHealthy := &Server{runner: &TestRunner{continuityKeyWrapper: wrapper}}
	if got := runnerHealthy.controllerWrappingKeyStatus(); got != "healthy" {
		t.Fatalf("runner continuityKeyWrapper status = %q, want healthy", got)
	}

	t.Setenv("APEXLOAD_WRAPPING_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	s := &Server{}
	if got := s.controllerWrappingKeyStatus(); got != "healthy" {
		t.Fatalf("initial wrapping key status = %q, want healthy", got)
	}
	s.wrappingKey.recordRefusalWhileLeading(errors.New("refused"))
	if got := s.controllerWrappingKeyStatus(); got != "refused" {
		t.Fatalf("leading refusal wrapping key status = %q, want refused", got)
	}

	// HA controller with configured wrapping key must report "checking" until
	// startup installation verification succeeds via record(nil) / accept().
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "ha-wrap.db"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	defer store.Close()
	haSrv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
	})
	if got := haSrv.controllerWrappingKeyStatus(); got != "checking" {
		t.Fatalf("HA unverified wrapping key status = %q, want checking", got)
	}
	haSrv.wrappingKey.record(nil)
	if got := haSrv.controllerWrappingKeyStatus(); got != "healthy" {
		t.Fatalf("HA verified wrapping key status = %q, want healthy", got)
	}
}

func TestControllerInternalAddressPodIPFallback(t *testing.T) {
	t.Setenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR", "")
	t.Setenv("APEXLOAD_POD_IP", "10.244.1.9")
	if got := (&Server{}).controllerInternalAddress(); got != "" {
		t.Fatalf("unbound nil httpServer controllerInternalAddress = %q, want empty", got)
	}
	s := &Server{}
	s.setBoundAddr("[::]:8080")
	if got := s.controllerInternalAddress(); got != "10.244.1.9:8080" {
		t.Fatalf("controllerInternalAddress([::]:8080) = %q, want 10.244.1.9:8080", got)
	}
	t.Setenv("APEXLOAD_POD_IP", "fd00::9")
	s.setBoundAddr("0.0.0.0:9090")
	if got := s.controllerInternalAddress(); got != "[fd00::9]:9090" {
		t.Fatalf("controllerInternalAddress(0.0.0.0:9090) = %q, want [fd00::9]:9090", got)
	}
	t.Setenv("APEXLOAD_POD_IP", "")
	t.Setenv("POD_IP", "")
	// Without a pod IP the address is the host's first non-loopback unicast
	// address (PR R6, #542), else 127.0.0.1. The interface list is injected so
	// the result does not depend on the machine running the test.
	var hostAddrs []net.Addr
	s.interfaceAddrs = func() ([]net.Addr, error) { return hostAddrs, nil }
	cidr := func(raw string) net.Addr {
		t.Helper()
		ip, ipNet, err := net.ParseCIDR(raw)
		if err != nil {
			t.Fatal(err)
		}
		ipNet.IP = ip
		return ipNet
	}
	hostAddrs = []net.Addr{cidr("127.0.0.1/8"), cidr("::1/128"), cidr("fe80::1/64")}
	s.setBoundAddr(":8080")
	if got := s.controllerInternalAddress(); got != "127.0.0.1:8080" {
		t.Fatalf("controllerInternalAddress(:8080, loopback/link-local only) = %q, want 127.0.0.1:8080", got)
	}
	s.setBoundAddr("0.0.0.0:9090")
	if got := s.controllerInternalAddress(); got != "127.0.0.1:9090" {
		t.Fatalf("controllerInternalAddress(0.0.0.0:9090, loopback/link-local only) = %q, want 127.0.0.1:9090", got)
	}
	hostAddrs = []net.Addr{cidr("127.0.0.1/8"), cidr("fd00::7/64"), cidr("192.168.1.20/24")}
	if got := s.controllerInternalAddress(); got != "192.168.1.20:9090" {
		t.Fatalf("controllerInternalAddress(0.0.0.0:9090 with a LAN IPv4) = %q, want 192.168.1.20:9090", got)
	}
	hostAddrs = []net.Addr{cidr("127.0.0.1/8"), cidr("fd00::7/64")}
	if got := s.controllerInternalAddress(); got != "[fd00::7]:9090" {
		t.Fatalf("controllerInternalAddress(0.0.0.0:9090 with only an IPv6 unicast) = %q, want [fd00::7]:9090", got)
	}
	// Kubernetes scale-out refuses to advertise loopback to peers.
	hostAddrs = []net.Addr{cidr("127.0.0.1/8")}
	t.Setenv("APEXLOAD_K8S_NAMESPACE", "apexload")
	s.scaleOutEnabled = true
	if got := s.controllerInternalAddress(); got != "" {
		t.Fatalf("controllerInternalAddress in Kubernetes scale-out with loopback only = %q, want empty", got)
	}
	s.scaleOutEnabled = false
	t.Setenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR", "ctrl-1.internal:8080")
	if got := s.controllerInternalAddress(); got != "ctrl-1.internal:8080" {
		t.Fatalf("explicit APEXLOAD_CONTROLLER_INTERNAL_ADDR = %q", got)
	}
}

func TestHALeadershipFollowerAndLeaderControllerRegistration(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "ha-ctrl.db"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	defer store.Close()

	s := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
	})
	s.setBoundAddr("127.0.0.1:8081")

	// Before acquiring leadership: standby, execution_slot = nil.
	if err := s.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("follower register: %v", err)
	}
	rows, err := store.ListLiveControllerInstancesContext(context.Background())
	if err != nil || len(rows) != 1 {
		t.Fatalf("ListLiveControllerInstancesContext follower = %+v err=%v", rows, err)
	}
	if rows[0].State != "standby" || rows[0].ExecutionSlot != nil {
		t.Fatalf("follower row = %+v, want state=standby execution_slot=nil", rows[0])
	}

	// After acquiring leadership: accepting, execution_slot = 0.
	s.leadership.tick()
	if !s.leadership.IsLeader() {
		t.Fatal("expected HA controller to become leader after tick")
	}
	if err := s.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("leader register: %v", err)
	}
	rows, err = store.ListLiveControllerInstancesContext(context.Background())
	if err != nil || len(rows) != 1 {
		t.Fatalf("ListLiveControllerInstancesContext leader = %+v err=%v", rows, err)
	}
	if rows[0].State != "accepting" || rows[0].ExecutionSlot == nil || *rows[0].ExecutionSlot != 0 {
		t.Fatalf("leader row = %+v, want state=accepting execution_slot=0", rows[0])
	}
}

func TestRedactedSystemSettingsResponseAndStoredValidation(t *testing.T) {
	// Even a zero SystemSettings literal must always emit the schema-required controller_scaling section.
	resp := redactedSystemSettingsResponse(SystemSettings{})
	cs, ok := resp["controller_scaling"].(map[string]any)
	if !ok || cs["placement_threshold"] != defaultControllerScalingSettings().PlacementThreshold {
		t.Fatalf("redactedSystemSettingsResponse missing defaulted controller_scaling: %#v", resp["controller_scaling"])
	}

	// Stored blobs carrying an explicit all-zero controller_scaling section must fail validation cleanly.
	rawZero := `{"general":{"api_endpoint":":8080","max_concurrent_tests":5,"metrics_interval_seconds":2},"controller_scaling":{"placement_threshold":0,"scale_out_threshold":0,"release_hysteresis":0,"max_active_metric_streams_per_slot":0,"max_hosted_sessions_per_slot":0,"scale_out_cooldown_seconds":0,"scale_in_cooldown_seconds":0}}`
	if _, err := systemSettingsFromStoredValue(rawZero, defaultSystemSettings(5)); err == nil {
		t.Fatal("expected stored all-zero controller_scaling blob to fail validation")
	}
}

func TestControllerLoadSnapshotHasSlotAligned(t *testing.T) {
	snap := controllerLoadSnapshot{HasSlot: false, State: "standby"}
	if snap.HasSlot {
		t.Fatal("expected HasSlot false")
	}
	s := NewServer(ServerConfig{Addr: "127.0.0.1:0"})
	if s.ControllerID() == "" {
		t.Fatal("expected non-empty ControllerID")
	}

	// Single-active fallback when haExecution=true without a lease store must
	// match holdsExecutionLeadership() and report HasSlot=true rather than standby.
	fallback := &Server{
		haExecution:           true,
		controllerLoad:        newControllerLoadSampler(),
		metricsControllerLoad: newControllerLoadSampler(),
		controllerID:          "fallback-ctrl",
	}
	fbSnap := fallback.sampleControllerLoad()
	if !fbSnap.HasSlot || fbSnap.State != "accepting" {
		t.Fatalf("expected single-active fallback HasSlot=true state=accepting, got %+v", fbSnap)
	}
}

func TestReadProcessCPUSecondsExcludesIdleWallTime(t *testing.T) {
	sampler := newControllerLoadSampler()
	settings := defaultControllerScalingSettings()
	base := time.Now().UTC()

	cpu1, ok1 := readProcessCPUSeconds()
	if !ok1 {
		t.Fatal("expected readProcessCPUSeconds to report ok=true")
	}
	_ = sampler.advance(controllerLoadInputs{HasSlot: true}, settings, 500, runtime.MemStats{}, cpu1, ok1, base)

	time.Sleep(80 * time.Millisecond)
	cpu2, ok2 := readProcessCPUSeconds()
	if !ok2 {
		t.Fatal("expected second readProcessCPUSeconds to report ok=true")
	}
	snap := sampler.advance(controllerLoadInputs{HasSlot: true}, settings, 500, runtime.MemStats{}, cpu2, ok2, base.Add(80*time.Millisecond))
	if snap.CPUUtilizationRatio >= 0.75 {
		t.Fatalf("idle sleep should not report saturated CPUUtilizationRatio (got %v, deltaCPU=%v)", snap.CPUUtilizationRatio, cpu2-cpu1)
	}
}

// TestReauditSO76ShortCPUBurstDoesNotLatchSaturated: a CPU burst between two
// samples no longer latches "saturated"; load sustained over the window does.
func TestReauditSO76ShortCPUBurstDoesNotLatchSaturated(t *testing.T) {
	settings := defaultControllerScalingSettings()
	procs := float64(max(1, runtime.GOMAXPROCS(0)))
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	sampler := newControllerLoadSampler()
	cpu := 100.0
	step := func(at time.Duration, busyFraction float64, dt time.Duration) controllerLoadSnapshot {
		cpu += busyFraction * procs * dt.Seconds()
		return sampler.advance(controllerLoadInputs{HasSlot: true}, settings, 500, runtime.MemStats{}, cpu, true, base.Add(at))
	}
	// Idle heartbeats, then one 5 s window fully busy, then idle again.
	at := time.Duration(0)
	_ = step(at, 0, 0)
	for i := 0; i < 6; i++ {
		at += 5 * time.Second
		if snap := step(at, 0, 5*time.Second); snap.Saturated {
			t.Fatalf("idle sample saturated: %+v", snap)
		}
	}
	at += 5 * time.Second
	if snap := step(at, 1, 5*time.Second); snap.Saturated {
		t.Fatalf("SO-76: one 5 s CPU burst latched saturated (cpu ratio %.3f)", snap.CPUUtilizationRatio)
	}
	// A burst between two calls milliseconds apart does not either.
	at += 10 * time.Millisecond
	if snap := step(at, 1, 10*time.Millisecond); snap.Saturated {
		t.Fatalf("SO-76: a 10 ms burst latched saturated (cpu ratio %.3f)", snap.CPUUtilizationRatio)
	}
	// Sustained full CPU over more than the window saturates.
	saturated := false
	for i := 0; i < 10; i++ {
		at += 5 * time.Second
		if snap := step(at, 1, 5*time.Second); snap.Saturated {
			saturated = true
		}
	}
	if !saturated {
		t.Fatal("sustained full CPU over the window did not saturate")
	}
}

// TestReauditSO76FastPathSaturatesOnTwoHotSamplesAndCoolsByWindow: sustained
// load is reported after two consecutive hot heartbeats, not after the whole
// window; a single hot heartbeat is not; once the load stops, the window
// (not the raw samples) governs cool-down.
func TestReauditSO76FastPathSaturatesOnTwoHotSamplesAndCoolsByWindow(t *testing.T) {
	settings := defaultControllerScalingSettings()
	procs := float64(max(1, runtime.GOMAXPROCS(0)))
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	sampler := newControllerLoadSampler()
	cpu := 100.0
	at := time.Duration(0)
	stepFor := func(busyFraction float64, dt time.Duration) controllerLoadSnapshot {
		at += dt
		cpu += busyFraction * procs * dt.Seconds()
		return sampler.advance(controllerLoadInputs{HasSlot: true}, settings, 500, runtime.MemStats{}, cpu, true, base.Add(at))
	}
	step := func(busyFraction float64) controllerLoadSnapshot { return stepFor(busyFraction, 5*time.Second) }
	_ = sampler.advance(controllerLoadInputs{HasSlot: true}, settings, 500, runtime.MemStats{}, cpu, true, base)
	for i := 0; i < 8; i++ {
		_ = step(0)
	}
	// One hot heartbeat, then idle: never saturated.
	if snap := step(1); snap.Saturated {
		t.Fatalf("one hot heartbeat saturated (score %.3f)", snap.Score)
	}
	if snap := step(0); snap.Saturated {
		t.Fatalf("idle heartbeat after one burst saturated (score %.3f)", snap.Score)
	}
	// A ~3 s burst caught by closely spaced heartbeats (extra heartbeats
	// follow saturation) is two hot samples, but they span too little time.
	_ = step(0)
	_ = step(0)
	if snap := stepFor(1, 1500*time.Millisecond); snap.Saturated {
		t.Fatalf("first sample of a short burst saturated (score %.3f)", snap.Score)
	}
	if snap := stepFor(1, 1500*time.Millisecond); snap.Saturated {
		t.Fatalf("SO-76: a 3 s burst over two close heartbeats saturated (score %.3f)", snap.Score)
	}
	for i := 0; i < 8; i++ {
		if snap := step(0); snap.Saturated {
			t.Fatalf("idle heartbeat after a short burst saturated (score %.3f)", snap.Score)
		}
	}
	// Two consecutive hot heartbeats saturate at once (10 s, not 30 s).
	_ = step(1)
	snap := step(1)
	if !snap.Saturated {
		t.Fatalf("SO-76: two consecutive hot heartbeats did not saturate (score %.3f, cpu %.3f)", snap.Score, snap.CPUUtilizationRatio)
	}
	// Load stays on past the window, then stops: the windowed ratio still
	// holds the recent busy time, so the first idle heartbeat (raw ratio 0)
	// does not release; the window releases it later.
	for i := 0; i < 8; i++ {
		_ = step(1)
	}
	if snap := step(0); !snap.Saturated {
		t.Fatalf("released on the first idle heartbeat: cool-down must follow the window (score %.3f)", snap.Score)
	}
	released := false
	for i := 0; i < 8; i++ {
		if snap := step(0); !snap.Saturated {
			released = true
			break
		}
	}
	if !released {
		t.Fatal("never released after the load stopped for longer than the window")
	}
}
