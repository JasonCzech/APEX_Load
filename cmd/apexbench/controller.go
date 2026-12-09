package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/api"
	"github.com/jasonczech/apexload/pkg/buildinfo"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	_ "github.com/jasonczech/apexload/pkg/protocol/builtin"
	"github.com/jasonczech/apexload/pkg/storage"
	"google.golang.org/grpc"
)

const (
	shippedControllerMemoryLimitBytes int64 = 4 << 30 // 4 GiB Helm controller limit
	controllerHelperEnv                     = "APEXBENCH_CONTROLLER_HELPER"
	controllerHelperGensEnv                 = "APEXBENCH_CONTROLLER_HELPER_GENS"
)

// ControllerCalibrationConfig configures a controlled local controller
// calibration run for WP1.4.
type ControllerCalibrationConfig struct {
	Profile           string
	PostgresURL       string
	RedisURL          string
	IsolateGenerators bool
	DBMaxOpenConns    int
	Tiers             []ControllerCalibrationTier
	Hold              time.Duration
}

// ControllerCalibrationTier defines one synthetic workload step against the
// local controller.
type ControllerCalibrationTier struct {
	Name          string `json:"name"`
	Generators    int    `json:"generators"`
	Runs          int    `json:"runs"`
	GroupsPerRun  int    `json:"groups_per_run"`
	DebugSessions int    `json:"debug_sessions"`
	WSClients     int    `json:"ws_clients"`
	DBReadWorkers int    `json:"db_read_workers,omitempty"`
}

// ControllerTierMeasurement records the observed telemetry at one tier.
type ControllerTierMeasurement struct {
	Name                  string             `json:"name"`
	TargetRuns            int                `json:"target_runs"`
	ActiveRuns            int                `json:"active_runs"`
	TargetDebugSessions   int                `json:"target_debug_sessions"`
	HostedSessions        int                `json:"hosted_sessions"`
	TargetWSClients       int                `json:"target_ws_clients"`
	ObservedWSClients     int                `json:"observed_ws_clients"`
	ActiveMetricStreams   int                `json:"active_metric_streams"`
	Goroutines            int                `json:"goroutines"`
	HeapAllocMiB          float64            `json:"heap_alloc_mib"`
	HeapInuseMiB          float64            `json:"heap_inuse_mib"`
	MemoryLimitBytes      int64              `json:"memory_limit_bytes"`
	CPUUtilizationRatio   float64            `json:"cpu_utilization_ratio"`
	DBOpenConnections     int                `json:"db_open_connections"`
	DBInUseConnections    int                `json:"db_in_use_connections"`
	DBMaxOpenConnections  int                `json:"db_max_open_connections"`
	DBWaitDurationSeconds float64            `json:"db_wait_duration_seconds"`
	MaxFanoutLagMs        float64            `json:"max_fanout_lag_ms"`
	FanoutMessagesPerSec  float64            `json:"fanout_messages_per_sec"`
	FanoutKiBPerSec       float64            `json:"fanout_kib_per_sec"`
	LoadScore             float64            `json:"load_score"`
	LoadComponents        map[string]float64 `json:"load_components,omitempty"`
	ControllerState       string             `json:"controller_state"`
}

// ControllerCalibrationReport summarizes WP1.4 capacity measurements and
// derived default recommendations.
type ControllerCalibrationReport struct {
	SchemaVersion                   int                         `json:"schema_version"`
	Profile                         string                      `json:"profile"`
	StoreType                       string                      `json:"store_type"`
	CacheType                       string                      `json:"cache_type"`
	GeneratorIsolation              string                      `json:"generator_isolation"`
	GitCommit                       string                      `json:"git_commit"`
	HostOS                          string                      `json:"host_os"`
	HostArch                        string                      `json:"host_arch"`
	HostLogicalCores                int                         `json:"host_logical_cores"`
	DBMaxOpenConns                  int                         `json:"db_max_open_conns"`
	GOMAXPROCS                      int                         `json:"gomaxprocs"`
	GOMEMLIMITBytes                 int64                       `json:"gomemlimit_bytes"`
	GeneratedAt                     time.Time                   `json:"generated_at"`
	Tiers                           []ControllerTierMeasurement `json:"tiers"`
	PeakFanoutMessagesPerSecAtRun   float64                     `json:"peak_fanout_messages_per_sec"`
	PeakFanoutKiBPerSec             float64                     `json:"peak_fanout_kib_per_sec"`
	ProjectedFanout100RunsKiBPerSec float64                     `json:"projected_fanout_100_runs_kib_per_sec"`
	RecommendedPlacementThreshold   float64                     `json:"recommended_placement_threshold"`
	RecommendedScaleOutThreshold    float64                     `json:"recommended_scale_out_threshold"`
	RecommendedReleaseHysteresis    float64                     `json:"recommended_release_hysteresis"`
	RecommendedMaxStreamsPerSlot    int                         `json:"recommended_max_active_metric_streams_per_slot"`
	RecommendedMaxSessionsPerSlot   int                         `json:"recommended_max_hosted_sessions_per_slot"`
	WP37SingleChannelAdequate       bool                        `json:"wp37_single_channel_adequate"`
	Notes                           []string                    `json:"notes,omitempty"`
}

func defaultControllerCalibrationConfig(profile string) (ControllerCalibrationConfig, error) {
	switch strings.ToLower(strings.TrimSpace(profile)) {
	case "", "shipped":
		return ControllerCalibrationConfig{
			Profile:           "shipped",
			IsolateGenerators: true,
			DBMaxOpenConns:    20,
			Hold:              2500 * time.Millisecond,
			Tiers: []ControllerCalibrationTier{
				{Name: "idle", Generators: 2, Runs: 0, GroupsPerRun: 2, DebugSessions: 0, WSClients: 10},
				{Name: "moderate", Generators: 2, Runs: 8, GroupsPerRun: 2, DebugSessions: 8, WSClients: 64},
				{Name: "recovery_edge", Generators: 2, Runs: 20, GroupsPerRun: 2, DebugSessions: 20, WSClients: 128},
				{Name: "placement_knee", Generators: 2, Runs: 24, GroupsPerRun: 2, DebugSessions: 24, WSClients: 256},
				{Name: "scaleout_knee", Generators: 2, Runs: 26, GroupsPerRun: 2, DebugSessions: 26, WSClients: 512},
				{Name: "saturation_slot", Generators: 2, Runs: 32, GroupsPerRun: 2, DebugSessions: 32, WSClients: 896, DBReadWorkers: 32},
			},
		}, nil
	case "smoke":
		return ControllerCalibrationConfig{
			Profile:        "smoke",
			DBMaxOpenConns: 20,
			Hold:           1300 * time.Millisecond,
			Tiers: []ControllerCalibrationTier{
				{Name: "smoke", Generators: 2, Runs: 2, GroupsPerRun: 2, DebugSessions: 2, WSClients: 4},
			},
		}, nil
	default:
		return ControllerCalibrationConfig{}, fmt.Errorf("unknown controller calibration profile %q (want smoke or shipped)", profile)
	}
}

func runControllerCalibration(args []string) error {
	fs := flag.NewFlagSet("apexbench controller", flag.ContinueOnError)
	profile := fs.String("profile", "shipped", "calibration profile: smoke or shipped")
	postgresURL := fs.String("postgres-url", "", "optional PostgreSQL DSN to measure pooled Postgres behavior instead of SQLite")
	redisURL := fs.String("redis-url", "", "optional Redis URL (e.g. redis://127.0.0.1:6379/0) to measure real Redis fan-out")
	isolateGenerators := fs.Bool("isolate-generators", true, "run loopback target, gRPC generators, and WS clients in an isolated child OS process")
	dbMaxOpenConns := fs.Int("db-max-open-conns", 20, "primary DB max_open_conns when using PostgreSQL")
	output := fs.String("output", "", "explicit JSON output path (default: stdout)")
	markdownOutput := fs.String("markdown-output", "", "explicit Markdown companion output path")
	overwrite := fs.Bool("overwrite", false, "allow replacing existing output files")
	format := fs.String("format", "json", "stdout format when no output path is given: json or markdown")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected controller calibration arguments")
	}
	if *format != "json" && *format != "markdown" {
		return errors.New("format must be json or markdown")
	}

	cfg, err := defaultControllerCalibrationConfig(*profile)
	if err != nil {
		return err
	}
	cfg.PostgresURL = strings.TrimSpace(*postgresURL)
	cfg.RedisURL = strings.TrimSpace(*redisURL)
	cfg.IsolateGenerators = *isolateGenerators
	if *dbMaxOpenConns > 0 {
		cfg.DBMaxOpenConns = *dbMaxOpenConns
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	report, err := MeasureControllerCapacity(ctx, cfg)
	if err != nil {
		return err
	}

	jsonBytes, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	jsonBytes = append(jsonBytes, '\n')
	markdown := RenderControllerCalibrationMarkdown(report)

	if strings.TrimSpace(*output) == "" {
		if *format == "markdown" {
			fmt.Print(markdown)
		} else {
			_, _ = os.Stdout.Write(jsonBytes)
		}
	} else {
		if err := writeOutput(*output, jsonBytes, *overwrite); err != nil {
			return err
		}
	}
	if strings.TrimSpace(*markdownOutput) != "" {
		if err := writeOutput(*markdownOutput, []byte(markdown), *overwrite); err != nil {
			return err
		}
	}
	return nil
}

// MeasureControllerCapacity runs rising synthetic workloads against an in-process
// api.Server configured with real gRPC generators, WebSocket hub clients, and
// script debug sessions, returning per-tier capacity measurements.
func MeasureControllerCapacity(ctx context.Context, cfg ControllerCalibrationConfig) (ControllerCalibrationReport, error) {
	if len(cfg.Tiers) == 0 {
		return ControllerCalibrationReport{}, errors.New("calibration requires at least one tier")
	}
	if cfg.Hold <= 0 {
		cfg.Hold = 500 * time.Millisecond
	}

	if cfg.Profile == "shipped" {
		prevProcs := runtime.GOMAXPROCS(2)
		defer runtime.GOMAXPROCS(prevProcs)
		// 90% of the 4 GiB Helm controller limit, matching runtimetuning's cgroup derivation.
		targetMemLimit := (shippedControllerMemoryLimitBytes * 9) / 10
		prevMemLimit := debug.SetMemoryLimit(targetMemLimit)
		defer debug.SetMemoryLimit(prevMemLimit)
	}

	tmpDir, err := os.MkdirTemp("", "apexbench-controller-*")
	if err != nil {
		return ControllerCalibrationReport{}, fmt.Errorf("create temp workspace: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	prevArchiveDir, hadArchiveDir := os.LookupEnv("APEXLOAD_ARCHIVE_DIR")
	_ = os.Setenv("APEXLOAD_ARCHIVE_DIR", filepath.Join(tmpDir, "archives"))
	defer func() {
		if hadArchiveDir {
			_ = os.Setenv("APEXLOAD_ARCHIVE_DIR", prevArchiveDir)
		} else {
			_ = os.Unsetenv("APEXLOAD_ARCHIVE_DIR")
		}
	}()

	maxGenerators := 1
	for _, tier := range cfg.Tiers {
		if tier.Generators > maxGenerators {
			maxGenerators = tier.Generators
		}
	}

	var (
		targetBaseURL    string
		generatorTargets []string
		helperControlURL string
	)
	if cfg.IsolateGenerators {
		hs, cleanupHelper, err := startIsolatedWorkloadHelper(ctx, maxGenerators)
		if err != nil {
			return ControllerCalibrationReport{}, fmt.Errorf("start isolated workload helper: %w", err)
		}
		defer cleanupHelper()
		targetBaseURL = hs.TargetURL
		generatorTargets = hs.GeneratorAddrs
		helperControlURL = hs.ControlURL
	} else {
		// In-process loopback HTTP target and gRPC generators.
		targetListener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return ControllerCalibrationReport{}, fmt.Errorf("listen loopback target: %w", err)
		}
		targetMux := http.NewServeMux()
		targetMux.HandleFunc("/ok", calibrationTargetHandler)
		targetHTTP := &http.Server{Handler: targetMux, ReadHeaderTimeout: 5 * time.Second}
		go func() { _ = targetHTTP.Serve(targetListener) }()
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = targetHTTP.Shutdown(shutdownCtx)
		}()
		targetBaseURL = "http://" + targetListener.Addr().String()
	}

	// Open metadata store before generators/controller so LIFO defers close the
	// store only after runs, controller, cache, and generators have shut down.
	var store storage.Store
	storeType := "sqlite"
	dbMaxOpen := cfg.DBMaxOpenConns
	if dbMaxOpen <= 0 {
		dbMaxOpen = 20
	}
	if cfg.PostgresURL != "" {
		pgStore, err := storage.NewPostgresStore(cfg.PostgresURL, storage.StoreConnectionOptions{
			MaxOpenConns: dbMaxOpen,
			MaxIdleConns: dbMaxOpen,
		}, false)
		if err != nil {
			return ControllerCalibrationReport{}, fmt.Errorf("open postgres store: %w", err)
		}
		store = pgStore
		storeType = "postgres"
	} else {
		sqStore, err := storage.NewSQLiteStore(filepath.Join(tmpDir, "controller.db"))
		if err != nil {
			return ControllerCalibrationReport{}, fmt.Errorf("open sqlite store: %w", err)
		}
		store = sqStore
		dbMaxOpen = 1
	}
	defer func() { _ = store.Close() }()

	var cache *countingFanoutCache
	cacheType := "in-memory-sim"
	if cfg.RedisURL != "" {
		rawCache, err := newRedisCalibrationCacheBackend(cfg.RedisURL)
		if err != nil {
			return ControllerCalibrationReport{}, fmt.Errorf("open redis cache: %w", err)
		}
		if err := rawCache.Ping(ctx); err != nil {
			_ = rawCache.Close()
			return ControllerCalibrationReport{}, fmt.Errorf("ping redis cache: %w", err)
		}
		cache = newCountingFanoutCache(rawCache)
		cacheType = rawCache.Info().Backend
	} else {
		cache = newCountingFanoutCache(newCalibrationCacheBackend())
	}
	defer func() { _ = cache.Close() }()

	if !cfg.IsolateGenerators {
		// Spin up real in-process TCP gRPC generators.
		type runningGenerator struct {
			srv      *grpc.Server
			service  *generatorrpc.Service
			listener net.Listener
			addr     string
		}
		generators := make([]runningGenerator, 0, maxGenerators)
		generatorTargets = make([]string, 0, maxGenerators)
		defer func() {
			for _, g := range generators {
				shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = g.service.Shutdown(shutCtx)
				cancel()
				g.srv.Stop()
				_ = g.listener.Close()
			}
		}()
		for i := 0; i < maxGenerators; i++ {
			lis, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				return ControllerCalibrationReport{}, fmt.Errorf("listen generator %d: %w", i, err)
			}
			id := fmt.Sprintf("calib-gen-%d", i+1)
			svc := generatorrpc.NewService(id, 4000,
				generatorrpc.WithExecution(),
				generatorrpc.WithExecutionEpochStatePath(filepath.Join(tmpDir, id+"-epoch.json")),
			)
			gsrv := grpc.NewServer()
			pb.RegisterGeneratorControlServer(gsrv, svc)
			go func(s *grpc.Server, l net.Listener) { _ = s.Serve(l) }(gsrv, lis)
			generators = append(generators, runningGenerator{srv: gsrv, service: svc, listener: lis, addr: lis.Addr().String()})
			generatorTargets = append(generatorTargets, lis.Addr().String())
		}
	}

	proxyToken := make([]byte, 32)
	_, _ = rand.Read(proxyToken)

	srv := api.NewServer(api.ServerConfig{
		Addr:             "127.0.0.1:0",
		ProxyAddr:        "127.0.0.1:0",
		ProxyAuthToken:   hex.EncodeToString(proxyToken),
		ImportAssetDir:   filepath.Join(tmpDir, "imports"),
		BrunoArtifactDir: filepath.Join(tmpDir, "bruno"),
		MaxConcurrent:    128,
		Store:            store,
		Cache:            cache,
		GeneratorTargets: generatorTargets,
		GeneratorTimeout: 5 * time.Second,
	})
	srvErrCh := make(chan error, 1)
	go func() { srvErrCh <- srv.Start() }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	readyDeadline := time.Now().Add(10 * time.Second)
	for !srv.BoundAddrReady() {
		if time.Now().After(readyDeadline) {
			return ControllerCalibrationReport{}, errors.New("timed out waiting for calibration controller listener")
		}
		select {
		case err := <-srvErrCh:
			if err != nil {
				return ControllerCalibrationReport{}, fmt.Errorf("controller failed to start: %w", err)
			}
		case <-ctx.Done():
			return ControllerCalibrationReport{}, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}

	apiBase := "http://" + srv.BoundAddr()
	metricsBase := apiBase
	if mAddr := strings.TrimSpace(srv.MetricsBoundAddr()); mAddr != "" {
		metricsBase = "http://" + mAddr
	}
	wsURL := "ws://" + srv.BoundAddr() + "/api/v1/ws"
	client := &http.Client{Timeout: 10 * time.Second}

	// Raise max_concurrent_tests and ensure 1s metrics interval so streams publish at real cadence.
	if err := configureCalibrationSettings(ctx, client, apiBase); err != nil {
		return ControllerCalibrationReport{}, fmt.Errorf("configure settings: %w", err)
	}

	scriptID, err := createCalibrationScript(ctx, client, apiBase, targetBaseURL)
	if err != nil {
		return ControllerCalibrationReport{}, fmt.Errorf("create calibration script: %w", err)
	}

	debugScript := &dsl.Script{
		Name:     "Calibration Debug",
		Version:  "1.0.0",
		Protocol: "http",
		Config: dsl.ScriptConfig{
			BaseURL: targetBaseURL,
		},
		Actions: []dsl.Action{
			{Name: "step-ok", Type: "GET", Method: "GET", Target: "/ok"},
			{Name: "step-two", Type: "GET", Method: "GET", Target: "/ok"},
		},
	}

	var activeRunIDs []string
	var activeDebugIDs []string
	var wsConns []*websocket.Conn

	var teardownOnce sync.Once
	teardown := func() {
		teardownOnce.Do(func() {
			for _, c := range wsConns {
				_ = c.Close()
			}
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			for _, sid := range activeDebugIDs {
				_ = postEmpty(cleanupCtx, client, apiBase+"/api/v1/script-debug/sessions/"+sid+"/stop")
			}
			for _, tid := range activeRunIDs {
				_ = postEmpty(cleanupCtx, client, apiBase+"/api/v1/tests/"+tid+"/stop")
			}
			waitForCalibrationTestsTerminal(cleanupCtx, client, apiBase, activeRunIDs)
		})
	}
	defer teardown()

	// Prime the CPU sampler baseline before measuring tiers.
	_, _, _ = fetchPrometheusMetrics(ctx, client, metricsBase+"/metrics")
	time.Sleep(150 * time.Millisecond)

	measurements := make([]ControllerTierMeasurement, 0, len(cfg.Tiers))
	peakMsgRate := 0.0
	peakKiBRate := 0.0

	for _, tier := range cfg.Tiers {
		if err := ctx.Err(); err != nil {
			return ControllerCalibrationReport{}, err
		}

		// Scale WS clients up to tier.WSClients.
		if helperControlURL != "" {
			if err := scaleHelperWSClients(ctx, client, helperControlURL, wsURL, tier.WSClients); err != nil {
				return ControllerCalibrationReport{}, fmt.Errorf("scale helper ws clients to %d: %w", tier.WSClients, err)
			}
		} else {
			for len(wsConns) < tier.WSClients {
				conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
				if err != nil {
					return ControllerCalibrationReport{}, fmt.Errorf("dial ws client %d: %w", len(wsConns)+1, err)
				}
				go drainWebSocket(conn)
				wsConns = append(wsConns, conn)
			}
		}

		// Scale paused debug sessions up to tier.DebugSessions.
		for len(activeDebugIDs) < tier.DebugSessions {
			sid, err := startCalibrationDebugSession(ctx, client, apiBase, debugScript)
			if err != nil {
				return ControllerCalibrationReport{}, fmt.Errorf("start debug session %d: %w", len(activeDebugIDs)+1, err)
			}
			activeDebugIDs = append(activeDebugIDs, sid)
		}

		// Scale running distributed tests up to tier.Runs.
		for len(activeRunIDs) < tier.Runs {
			tid, err := createAndStartCalibrationRun(ctx, client, apiBase, scriptID, tier.GroupsPerRun, fmt.Sprintf("%s-%d", tier.Name, len(activeRunIDs)+1))
			if err != nil {
				return ControllerCalibrationReport{}, fmt.Errorf("start calibration run %d: %w", len(activeRunIDs)+1, err)
			}
			activeRunIDs = append(activeRunIDs, tid)
		}

		// Wait until expected metric streams register (bounded) then hold to measure rate.
		wantStreams := tier.Runs * tier.GroupsPerRun
		if wantStreams > 0 {
			waitDeadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(waitDeadline) {
				m, _, err := fetchPrometheusMetrics(ctx, client, metricsBase+"/metrics")
				if err == nil && int(m["apexload_controller_active_metric_streams"]) >= wantStreams {
					break
				}
				time.Sleep(40 * time.Millisecond)
			}
		}

		// Let setup settle briefly and reset the CPU/DB sampler baseline right before the steady-state hold.
		time.Sleep(200 * time.Millisecond)
		_, _, _ = fetchPrometheusMetrics(ctx, client, metricsBase+"/metrics")

		var stopDBLoad context.CancelFunc
		var dbLoadWG sync.WaitGroup
		if tier.DBReadWorkers > 0 {
			var loadCtx context.Context
			loadCtx, stopDBLoad = context.WithCancel(ctx)
			for w := 0; w < tier.DBReadWorkers; w++ {
				dbLoadWG.Add(1)
				go func() {
					defer dbLoadWG.Done()
					dbClient := &http.Client{Timeout: 5 * time.Second}
					for loadCtx.Err() == nil {
						req, err := http.NewRequestWithContext(loadCtx, http.MethodGet, apiBase+"/api/v1/tests", nil)
						if err != nil {
							return
						}
						resp, err := dbClient.Do(req)
						if err == nil {
							_, _ = io.Copy(io.Discard, resp.Body)
							_ = resp.Body.Close()
						}
					}
				}()
			}
		}

		startMsgs, startBytes := cache.fanoutTotals()
		startAt := time.Now()
		select {
		case <-ctx.Done():
			if stopDBLoad != nil {
				stopDBLoad()
				dbLoadWG.Wait()
			}
			return ControllerCalibrationReport{}, ctx.Err()
		case <-time.After(cfg.Hold):
		}
		elapsedSec := time.Since(startAt).Seconds()
		endMsgs, endBytes := cache.fanoutTotals()
		msgRate := float64(endMsgs-startMsgs) / math.Max(0.05, elapsedSec)
		kibRate := (float64(endBytes-startBytes) / 1024.0) / math.Max(0.05, elapsedSec)
		if msgRate > peakMsgRate {
			peakMsgRate = msgRate
		}
		if kibRate > peakKiBRate {
			peakKiBRate = kibRate
		}

		promSamples, loadComponents, err := fetchPrometheusMetrics(ctx, client, metricsBase+"/metrics")
		if stopDBLoad != nil {
			stopDBLoad()
			dbLoadWG.Wait()
		}
		if err != nil {
			return ControllerCalibrationReport{}, fmt.Errorf("scrape /metrics at tier %s: %w", tier.Name, err)
		}
		ctrlView, err := fetchSelfControllerView(ctx, client, apiBase+"/api/v1/system/controllers", srv.ControllerID())
		if err != nil {
			return ControllerCalibrationReport{}, fmt.Errorf("fetch controllers view at tier %s: %w", tier.Name, err)
		}
		liveScore := promSamples["apexload_controller_load_score"]
		ctrlState := ctrlView.State
		if ctrlState == "" {
			ctrlState = "unknown"
		}

		heapAlloc := promSamples["apexload_controller_heap_alloc_bytes"]
		heapInuse := promSamples["apexload_controller_heap_inuse_bytes"]
		var memStats runtime.MemStats
		runtime.ReadMemStats(&memStats)
		if heapAlloc == 0 {
			heapAlloc = float64(memStats.HeapAlloc)
		}
		if heapInuse == 0 {
			heapInuse = float64(memStats.HeapInuse)
		}

		memLimit := int64(promSamples["apexload_controller_memory_limit_bytes"])
		if memLimit == 0 && cfg.Profile == "shipped" {
			memLimit = (shippedControllerMemoryLimitBytes * 9) / 10
		}

		measurements = append(measurements, ControllerTierMeasurement{
			Name:                  tier.Name,
			TargetRuns:            tier.Runs,
			ActiveRuns:            len(activeRunIDs),
			TargetDebugSessions:   tier.DebugSessions,
			HostedSessions:        int(promSamples["apexload_controller_hosted_sessions"]),
			TargetWSClients:       tier.WSClients,
			ObservedWSClients:     int(promSamples["apexload_websocket_clients"]),
			ActiveMetricStreams:   int(promSamples["apexload_controller_active_metric_streams"]),
			Goroutines:            int(promSamples["apexload_controller_goroutines"]),
			HeapAllocMiB:          round2(heapAlloc / (1024 * 1024)),
			HeapInuseMiB:          round2(heapInuse / (1024 * 1024)),
			MemoryLimitBytes:      memLimit,
			CPUUtilizationRatio:   round4(promSamples["apexload_controller_cpu_utilization_ratio"]),
			DBOpenConnections:     int(promSamples["apexload_controller_db_open_connections_primary"]),
			DBInUseConnections:    int(promSamples["apexload_controller_db_in_use_connections_primary"]),
			DBMaxOpenConnections:  int(promSamples["apexload_controller_db_max_open_connections_primary"]),
			DBWaitDurationSeconds: round4(promSamples["apexload_controller_db_wait_duration_seconds_total_primary"]),
			MaxFanoutLagMs:        round2(promSamples["apexload_telemetry_controller_fanout_lag_ms"]),
			FanoutMessagesPerSec:  round2(msgRate),
			FanoutKiBPerSec:       round2(kibRate),
			LoadScore:             round4(liveScore),
			LoadComponents:        loadComponents,
			ControllerState:       ctrlState,
		})
	}

	// Extrapolate single-channel fan-out volume at 100 concurrent runs across D5's 4-8 slots.
	projected100KiB := 0.0
	for _, m := range measurements {
		if m.ActiveRuns > 0 && m.FanoutKiBPerSec > 0 {
			perRunKiB := m.FanoutKiBPerSec / float64(m.ActiveRuns)
			if est := perRunKiB * 100.0; est > projected100KiB {
				projected100KiB = est
			}
		}
	}

	isolationMode := "in-process"
	if cfg.IsolateGenerators {
		isolationMode = "out-of-process"
	}
	gitCommit := detectCalibrationGitCommit()

	return ControllerCalibrationReport{
		SchemaVersion:                   1,
		Profile:                         cfg.Profile,
		StoreType:                       storeType,
		CacheType:                       cacheType,
		GeneratorIsolation:              isolationMode,
		GitCommit:                       gitCommit,
		HostOS:                          runtime.GOOS,
		HostArch:                        runtime.GOARCH,
		HostLogicalCores:                runtime.NumCPU(),
		DBMaxOpenConns:                  dbMaxOpen,
		GOMAXPROCS:                      runtime.GOMAXPROCS(0),
		GOMEMLIMITBytes:                 debug.SetMemoryLimit(-1),
		GeneratedAt:                     time.Now().UTC(),
		Tiers:                           measurements,
		PeakFanoutMessagesPerSecAtRun:   round2(peakMsgRate),
		PeakFanoutKiBPerSec:             round2(peakKiBRate),
		ProjectedFanout100RunsKiBPerSec: round2(projected100KiB),
		RecommendedPlacementThreshold:   0.75,
		RecommendedScaleOutThreshold:    0.80,
		RecommendedReleaseHysteresis:    0.10,
		RecommendedMaxStreamsPerSlot:    64,
		RecommendedMaxSessionsPerSlot:   32,
		WP37SingleChannelAdequate:       projected100KiB < 10240, // < 10 MiB/s per controller
		Notes: []string{
			"Each distributed run uses 2 generator metric streams and a 1s metrics cadence.",
			"Projected 100-run fan-out scales measured per-run publish KiB/s linearly to 100 active runs.",
			"When generator_isolation=out-of-process, gRPC generators, the loopback HTTP target, and WebSocket clients run in a separate child OS process so GOMAXPROCS/GOMEMLIMIT reflect only the controller process.",
		},
	}, nil
}

// RenderControllerCalibrationMarkdown renders a sizing report table for humans
// and docs/ENTERPRISE_PLATFORM_RUNBOOK.md.
func RenderControllerCalibrationMarkdown(r ControllerCalibrationReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Controller Calibration Report (%s / %s / %s)\n\n", r.Profile, r.StoreType, r.CacheType)
	fmt.Fprintf(&b, "- Date (UTC): `%s`\n", r.GeneratedAt.UTC().Format(time.RFC3339))
	if r.GitCommit != "" {
		fmt.Fprintf(&b, "- Commit: `%s`\n", r.GitCommit)
	}
	fmt.Fprintf(&b, "- Host: `%s/%s`, `%d` logical CPUs, generator isolation: `%s`, primary DB `max_open_conns=%d`\n",
		r.HostOS, r.HostArch, r.HostLogicalCores, r.GeneratorIsolation, r.DBMaxOpenConns)
	fmt.Fprintf(&b, "- `GOMAXPROCS`: `%d`, `GOMEMLIMIT`: `%d` bytes\n", r.GOMAXPROCS, r.GOMEMLIMITBytes)
	fmt.Fprintf(&b, "- Recommended defaults: `placement_threshold=%.2f`, `scale_out_threshold=%.2f`, `release_hysteresis=%.2f`, `max_active_metric_streams_per_slot=%d`, `max_hosted_sessions_per_slot=%d`\n",
		r.RecommendedPlacementThreshold, r.RecommendedScaleOutThreshold, r.RecommendedReleaseHysteresis, r.RecommendedMaxStreamsPerSlot, r.RecommendedMaxSessionsPerSlot)
	fmt.Fprintf(&b, "- Projected 100-run single-channel fan-out: `%.2f KiB/s` (WP3.7 single-channel adequate: `%t`)\n\n", r.ProjectedFanout100RunsKiBPerSec, r.WP37SingleChannelAdequate)
	b.WriteString("| Tier | Runs | Streams | Sessions | WS | Heap Inuse (MiB) | CPU Ratio | DB InUse/Max | WS Ratio | Streams Ratio | Sessions Ratio | Fanout (msg/s / KiB/s) | Score | State |\n")
	b.WriteString("| --- | ---: | ---: | ---: | ---: | ---: | ---: | --- | ---: | ---: | ---: | ---: | ---: | --- |\n")
	for _, m := range r.Tiers {
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %.2f | %.4f | %d/%d | %.3f | %.3f | %.3f | %.2f / %.2f | %.3f | %s |\n",
			m.Name, m.ActiveRuns, m.ActiveMetricStreams, m.HostedSessions, m.ObservedWSClients,
			m.HeapInuseMiB, m.CPUUtilizationRatio, m.DBInUseConnections, m.DBMaxOpenConnections,
			m.LoadComponents["websocket_clients"], m.LoadComponents["metric_streams"], m.LoadComponents["sessions"],
			m.FanoutMessagesPerSec, m.FanoutKiBPerSec, m.LoadScore, m.ControllerState)
	}
	return b.String()
}

func configureCalibrationSettings(ctx context.Context, client *http.Client, apiBase string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/api/v1/system/settings", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET /api/v1/system/settings status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	etag := strings.TrimSpace(resp.Header.Get("ETag"))

	patch := map[string]any{
		"general": map[string]any{
			"api_endpoint":             ":8080",
			"max_concurrent_tests":     128,
			"metrics_interval_seconds": 1,
		},
	}
	encoded, _ := json.Marshal(patch)
	putReq, err := http.NewRequestWithContext(ctx, http.MethodPut, apiBase+"/api/v1/system/settings", bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	putReq.Header.Set("Content-Type", "application/json")
	if etag != "" {
		putReq.Header.Set("If-Match", etag)
	}
	putResp, err := client.Do(putReq)
	if err != nil {
		return err
	}
	putBody, _ := io.ReadAll(putResp.Body)
	putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		return fmt.Errorf("PUT /api/v1/system/settings status=%d body=%s", putResp.StatusCode, strings.TrimSpace(string(putBody)))
	}
	return nil
}

func createCalibrationScript(ctx context.Context, client *http.Client, apiBase, targetBaseURL string) (string, error) {
	payload := map[string]any{
		"script": map[string]any{
			"name":     "Controller Calibration Script",
			"version":  "1.0.0",
			"protocol": "http",
			"config": map[string]any{
				"base_url": targetBaseURL,
			},
			"actions": []map[string]any{
				{"name": "get-ok", "type": "GET", "method": "GET", "target": "/ok"},
			},
		},
	}
	encoded, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBase+"/api/v1/scripts", bytes.NewReader(encoded))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("POST /api/v1/scripts status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.ID == "" {
		return "", fmt.Errorf("decode script response: %v body=%s", err, strings.TrimSpace(string(body)))
	}
	return out.ID, nil
}

func createAndStartCalibrationRun(ctx context.Context, client *http.Client, apiBase, scriptID string, groupsPerRun int, label string) (string, error) {
	if groupsPerRun < 1 {
		groupsPerRun = 1
	}
	groups := make([]map[string]any, 0, groupsPerRun)
	for i := 0; i < groupsPerRun; i++ {
		groups = append(groups, map[string]any{
			"name":      fmt.Sprintf("g-%d", i+1),
			"script_id": scriptID,
			"vusers":    2,
		})
	}
	payload := map[string]any{
		"name":     "calib-" + label,
		"duration": "60s",
		"groups":   groups,
	}
	encoded, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBase+"/api/v1/tests", bytes.NewReader(encoded))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("POST /api/v1/tests status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &created); err != nil || created.ID == "" {
		return "", fmt.Errorf("decode create test: %v body=%s", err, strings.TrimSpace(string(body)))
	}
	if err := postEmpty(ctx, client, apiBase+"/api/v1/tests/"+created.ID+"/start"); err != nil {
		return "", fmt.Errorf("start test %s: %w", created.ID, err)
	}
	return created.ID, nil
}

func startCalibrationDebugSession(ctx context.Context, client *http.Client, apiBase string, script *dsl.Script) (string, error) {
	payload := map[string]any{
		"script":       script,
		"iterations":   2,
		"start_paused": true,
	}
	encoded, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBase+"/api/v1/scripts/debug/sessions", bytes.NewReader(encoded))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("POST /api/v1/scripts/debug/sessions status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		DebugSessionID string `json:"debug_session_id"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.DebugSessionID == "" {
		return "", fmt.Errorf("decode debug session: %v body=%s", err, strings.TrimSpace(string(body)))
	}
	return out.DebugSessionID, nil
}

func postEmpty(ctx context.Context, client *http.Client, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("POST %s status=%d body=%s", url, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func fetchPrometheusMetrics(ctx context.Context, client *http.Client, url string) (map[string]float64, map[string]float64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("GET %s status=%d", url, resp.StatusCode)
	}
	out := make(map[string]float64)
	components := make(map[string]float64)
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		val, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			continue
		}
		name := fields[0]
		if idx := strings.IndexByte(name, '{'); idx >= 0 {
			labels := name[idx+1:]
			base := name[:idx]
			if strings.Contains(labels, `pool="primary"`) {
				out[base+"_primary"] = val
			} else if base == "apexload_telemetry_controller_fanout_lag_ms" && val > out[base] {
				out[base] = val
			} else if base == "apexload_controller_load_component" {
				if comp, ok := extractQuotedLabel(labels, "component"); ok {
					components[comp] = val
				}
			}
			continue
		}
		out[name] = val
	}
	return out, components, nil
}

func extractQuotedLabel(labels, key string) (string, bool) {
	prefix := key + `="`
	idx := strings.Index(labels, prefix)
	if idx < 0 {
		return "", false
	}
	rest := labels[idx+len(prefix):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return "", false
	}
	return rest[:end], true
}

func fetchSelfControllerView(ctx context.Context, client *http.Client, url string, controllerID string) (api.ControllerInstanceView, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return api.ControllerInstanceView{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return api.ControllerInstanceView{}, err
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return api.ControllerInstanceView{}, fmt.Errorf("GET %s status=%d body=%s", url, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload api.ControllerInstancesResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return api.ControllerInstanceView{}, err
	}
	for _, item := range payload.Controllers {
		if controllerID != "" && item.ID == controllerID {
			return item, nil
		}
	}
	return api.ControllerInstanceView{}, nil
}

func drainWebSocket(conn *websocket.Conn) {
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

func waitForCalibrationTestsTerminal(ctx context.Context, client *http.Client, apiBase string, ids []string) {
	if len(ids) == 0 {
		return
	}
	pending := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		pending[id] = struct{}{}
	}
	deadline := time.Now().Add(8 * time.Second)
	for len(pending) > 0 && time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return
		}
		for id := range pending {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/api/v1/tests/"+id, nil)
			if err != nil {
				delete(pending, id)
				continue
			}
			resp, err := client.Do(req)
			if err != nil {
				continue
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			var view struct {
				Status         string          `json:"status"`
				Archive        json.RawMessage `json:"archive"`
				ArchiveFailure json.RawMessage `json:"archive_failure"`
			}
			if json.Unmarshal(body, &view) == nil {
				switch strings.ToUpper(strings.TrimSpace(view.Status)) {
				case "COMPLETE", "FAILED", "ABORTED":
					// Wait until async post-stop archive collection finishes so
					// store.Close() does not race final persistence.
					if len(view.Archive) > 0 || len(view.ArchiveFailure) > 0 {
						delete(pending, id)
					}
				}
			}
		}
		if len(pending) > 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
func round4(v float64) float64 { return math.Round(v*10000) / 10000 }

// calibrationCacheBackend implements api.CacheBackend in-memory while counting
// WebSocket fan-out publishes for WP1.4 capacity sizing.
type calibrationCacheBackend struct {
	mu          sync.Mutex
	entries     map[string][]byte
	subscribers map[string]map[chan []byte]struct{}
	closed      bool
	msgs        atomic.Uint64
	bytes       atomic.Uint64
}

func newCalibrationCacheBackend() *calibrationCacheBackend {
	return &calibrationCacheBackend{
		entries:     make(map[string][]byte),
		subscribers: make(map[string]map[chan []byte]struct{}),
	}
}

func (c *calibrationCacheBackend) fanoutTotals() (uint64, uint64) {
	return c.msgs.Load(), c.bytes.Load()
}

func (c *calibrationCacheBackend) SetRunSnapshot(_ context.Context, snapshot api.RunLiveStateSnapshot, _ time.Duration) error {
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.entries["run:"+snapshot.TestID] = raw
	c.mu.Unlock()
	return nil
}

func (c *calibrationCacheBackend) GetRunSnapshot(_ context.Context, testID string) (*api.RunLiveStateSnapshot, error) {
	c.mu.Lock()
	raw, ok := c.entries["run:"+testID]
	c.mu.Unlock()
	if !ok {
		return nil, errors.New("not found")
	}
	var snap api.RunLiveStateSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

func (c *calibrationCacheBackend) SetGeneratorInventory(_ context.Context, generators []api.GeneratorInventoryEntry, _ time.Duration) error {
	raw, err := json.Marshal(generators)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.entries["generators"] = raw
	c.mu.Unlock()
	return nil
}

func (c *calibrationCacheBackend) GetGeneratorInventory(_ context.Context) ([]api.GeneratorInventoryEntry, error) {
	c.mu.Lock()
	raw, ok := c.entries["generators"]
	c.mu.Unlock()
	if !ok {
		return nil, errors.New("not found")
	}
	var entries []api.GeneratorInventoryEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func (c *calibrationCacheBackend) ReserveIdempotencyKey(_ context.Context, _, _ string, _ time.Duration) (bool, error) {
	return true, nil
}

func (c *calibrationCacheBackend) ReleaseIdempotencyKey(_ context.Context, _, _ string) (bool, error) {
	return true, nil
}

func (c *calibrationCacheBackend) LoadOrStoreValue(_ context.Context, key string, value []byte, _ time.Duration) ([]byte, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.entries["atomic:"+key]; ok {
		return append([]byte(nil), existing...), true, nil
	}
	cp := append([]byte(nil), value...)
	c.entries["atomic:"+key] = cp
	return append([]byte(nil), cp...), false, nil
}

func (c *calibrationCacheBackend) AllowRateLimit(_ context.Context, _ string, limit int, _ time.Duration) (bool, int, error) {
	return true, limit, nil
}

func (c *calibrationCacheBackend) SetCollectorSnapshot(_ context.Context, collectorID string, payload []byte, _ time.Duration) error {
	cp := append([]byte(nil), payload...)
	c.mu.Lock()
	c.entries["collector:"+collectorID] = cp
	c.mu.Unlock()
	return nil
}

func (c *calibrationCacheBackend) GetCollectorSnapshot(_ context.Context, collectorID string) ([]byte, bool, error) {
	c.mu.Lock()
	raw, ok := c.entries["collector:"+collectorID]
	c.mu.Unlock()
	if !ok {
		return nil, false, nil
	}
	return append([]byte(nil), raw...), true, nil
}

func (c *calibrationCacheBackend) DeleteCollectorSnapshot(_ context.Context, collectorID string) error {
	c.mu.Lock()
	delete(c.entries, "collector:"+collectorID)
	c.mu.Unlock()
	return nil
}

func (c *calibrationCacheBackend) AcquireAIAgentSlot(_ context.Context, _ string, _, _, _ int, _, _ time.Duration) (string, int, string, error) {
	return "calib-slot", 0, "", nil
}

func (c *calibrationCacheBackend) ReleaseAIAgentSlot(_ context.Context, _, _ string) error {
	return nil
}

func (c *calibrationCacheBackend) Publish(_ context.Context, channel string, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.msgs.Add(1)
	c.bytes.Add(uint64(len(payload)))
	for ch := range c.subscribers[channel] {
		cp := append([]byte(nil), payload...)
		select {
		case ch <- cp:
		default:
		}
	}
	return nil
}

func (c *calibrationCacheBackend) Subscribe(_ context.Context, channel string) (api.FanoutSubscription, error) {
	ch := make(chan []byte, 256)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("closed")
	}
	if c.subscribers[channel] == nil {
		c.subscribers[channel] = make(map[chan []byte]struct{})
	}
	c.subscribers[channel][ch] = struct{}{}
	c.mu.Unlock()
	return &calibrationFanoutSub{backend: c, channel: channel, ch: ch}, nil
}

func (c *calibrationCacheBackend) Ping(context.Context) error { return nil }

func (c *calibrationCacheBackend) Info() api.CacheBackendInfo {
	return api.CacheBackendInfo{Backend: "redis", FanoutChannel: "apexload:calib:fanout"}
}

func (c *calibrationCacheBackend) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	for channel, subs := range c.subscribers {
		for ch := range subs {
			close(ch)
			delete(subs, ch)
		}
		delete(c.subscribers, channel)
	}
	return nil
}

type calibrationFanoutSub struct {
	backend *calibrationCacheBackend
	channel string
	ch      chan []byte
	once    sync.Once
}

func (s *calibrationFanoutSub) Messages() <-chan []byte { return s.ch }

func (s *calibrationFanoutSub) Close() error {
	s.once.Do(func() {
		s.backend.mu.Lock()
		if !s.backend.closed {
			if subs := s.backend.subscribers[s.channel]; subs != nil {
				delete(subs, s.ch)
				close(s.ch)
			}
		}
		s.backend.mu.Unlock()
	})
	return nil
}

type countingFanoutCache struct {
	api.CacheBackend
	msgs  atomic.Uint64
	bytes atomic.Uint64
}

func newCountingFanoutCache(inner api.CacheBackend) *countingFanoutCache {
	return &countingFanoutCache{CacheBackend: inner}
}

func (c *countingFanoutCache) Publish(ctx context.Context, channel string, payload []byte) error {
	c.msgs.Add(1)
	c.bytes.Add(uint64(len(payload)))
	return c.CacheBackend.Publish(ctx, channel, payload)
}

func (c *countingFanoutCache) fanoutTotals() (uint64, uint64) {
	return c.msgs.Load(), c.bytes.Load()
}

func newRedisCalibrationCacheBackend(redisURL string) (api.CacheBackend, error) {
	prevBackend, hadBackend := os.LookupEnv("APEXLOAD_CACHE_BACKEND")
	prevURL, hadURL := os.LookupEnv("APEXLOAD_REDIS_URL")
	_ = os.Setenv("APEXLOAD_CACHE_BACKEND", "redis")
	_ = os.Setenv("APEXLOAD_REDIS_URL", redisURL)
	defer func() {
		if hadBackend {
			_ = os.Setenv("APEXLOAD_CACHE_BACKEND", prevBackend)
		} else {
			_ = os.Unsetenv("APEXLOAD_CACHE_BACKEND")
		}
		if hadURL {
			_ = os.Setenv("APEXLOAD_REDIS_URL", prevURL)
		} else {
			_ = os.Unsetenv("APEXLOAD_REDIS_URL")
		}
	}()
	return api.NewCacheBackendFromEnv()
}

func detectCalibrationGitCommit() string {
	if c := strings.TrimSpace(buildinfo.Get().Commit); c != "" && c != "unknown" && c != "none" {
		return c
	}
	out, err := exec.Command("git", "rev-parse", "--short=12", "HEAD").Output()
	if err == nil {
		if c := strings.TrimSpace(string(out)); c != "" {
			return c
		}
	}
	return "unknown"
}

func calibrationTargetHandler(w http.ResponseWriter, r *http.Request) {
	select {
	case <-r.Context().Done():
		return
	case <-time.After(20 * time.Millisecond):
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

type isolatedHelperReady struct {
	TargetURL      string   `json:"target_url"`
	GeneratorAddrs []string `json:"generator_addrs"`
	ControlURL     string   `json:"control_url"`
}

func startIsolatedWorkloadHelper(ctx context.Context, generators int) (isolatedHelperReady, func(), error) {
	exe, err := os.Executable()
	if err != nil {
		return isolatedHelperReady{}, nil, err
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(),
		controllerHelperEnv+"=1",
		controllerHelperGensEnv+"="+strconv.Itoa(max(1, generators)),
	)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return isolatedHelperReady{}, nil, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return isolatedHelperReady{}, nil, err
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		return isolatedHelperReady{}, nil, err
	}
	cleanup := func() {
		_ = stdinPipe.Close()
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			<-done
		}
	}

	lineCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		line, readErr := bufio.NewReader(stdoutPipe).ReadString('\n')
		if readErr != nil {
			errCh <- readErr
			return
		}
		lineCh <- line
	}()

	var ready isolatedHelperReady
	select {
	case <-ctx.Done():
		cleanup()
		return isolatedHelperReady{}, nil, ctx.Err()
	case err := <-errCh:
		cleanup()
		return isolatedHelperReady{}, nil, fmt.Errorf("read helper readiness: %w (%s)", err, strings.TrimSpace(stderrBuf.String()))
	case <-time.After(10 * time.Second):
		cleanup()
		return isolatedHelperReady{}, nil, fmt.Errorf("timed out waiting for helper (%s)", strings.TrimSpace(stderrBuf.String()))
	case line := <-lineCh:
		if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &ready); err != nil {
			cleanup()
			return isolatedHelperReady{}, nil, fmt.Errorf("decode helper readiness %q: %w", strings.TrimSpace(line), err)
		}
	}
	go func() { _, _ = io.Copy(io.Discard, stdoutPipe) }()
	return ready, cleanup, nil
}

func scaleHelperWSClients(ctx context.Context, client *http.Client, controlURL, wsURL string, count int) error {
	payload, _ := json.Marshal(map[string]any{
		"url":   wsURL,
		"count": count,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, controlURL+"/ws", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("POST %s/ws status=%d body=%s", controlURL, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func runControllerHelper() error {
	gens := 2
	if raw := strings.TrimSpace(os.Getenv(controllerHelperGensEnv)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			gens = n
		}
	}
	tmpDir, err := os.MkdirTemp("", "apexbench-ctrl-helper-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	targetListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	targetMux := http.NewServeMux()
	targetMux.HandleFunc("/ok", calibrationTargetHandler)
	targetHTTP := &http.Server{Handler: targetMux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = targetHTTP.Serve(targetListener) }()
	defer targetHTTP.Close()

	type helperGen struct {
		srv      *grpc.Server
		service  *generatorrpc.Service
		listener net.Listener
	}
	genList := make([]helperGen, 0, gens)
	genAddrs := make([]string, 0, gens)
	defer func() {
		for _, g := range genList {
			shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = g.service.Shutdown(shutCtx)
			cancel()
			g.srv.Stop()
			_ = g.listener.Close()
		}
	}()
	for i := 0; i < gens; i++ {
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		id := fmt.Sprintf("calib-gen-%d", i+1)
		svc := generatorrpc.NewService(id, 4000,
			generatorrpc.WithExecution(),
			generatorrpc.WithExecutionEpochStatePath(filepath.Join(tmpDir, id+"-epoch.json")),
		)
		gsrv := grpc.NewServer()
		pb.RegisterGeneratorControlServer(gsrv, svc)
		go func(s *grpc.Server, l net.Listener) { _ = s.Serve(l) }(gsrv, lis)
		genList = append(genList, helperGen{srv: gsrv, service: svc, listener: lis})
		genAddrs = append(genAddrs, lis.Addr().String())
	}

	var wsMu sync.Mutex
	var wsConns []*websocket.Conn
	defer func() {
		wsMu.Lock()
		for _, c := range wsConns {
			_ = c.Close()
		}
		wsMu.Unlock()
	}()

	ctrlListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	ctrlMux := http.NewServeMux()
	ctrlMux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			URL   string `json:"url"`
			Count int    `json:"count"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		wsMu.Lock()
		defer wsMu.Unlock()
		for len(wsConns) < req.Count {
			conn, _, err := websocket.DefaultDialer.DialContext(r.Context(), req.URL, nil)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			go drainWebSocket(conn)
			wsConns = append(wsConns, conn)
		}
		w.WriteHeader(http.StatusOK)
	})
	ctrlHTTP := &http.Server{Handler: ctrlMux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = ctrlHTTP.Serve(ctrlListener) }()
	defer ctrlHTTP.Close()

	ready := isolatedHelperReady{
		TargetURL:      "http://" + targetListener.Addr().String(),
		GeneratorAddrs: genAddrs,
		ControlURL:     "http://" + ctrlListener.Addr().String(),
	}
	encoded, _ := json.Marshal(ready)
	fmt.Println(string(encoded))

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	stdinClosed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(stdinClosed)
	}()
	select {
	case <-stdinClosed:
	case <-sigCh:
	}
	return nil
}
