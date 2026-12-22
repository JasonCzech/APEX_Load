package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis/duckdb"
	"github.com/jasonczech/apexload/pkg/api"
	"github.com/jasonczech/apexload/pkg/buildinfo"
	"github.com/jasonczech/apexload/pkg/config"
	"github.com/jasonczech/apexload/pkg/debugserver"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/kubeops"
	"github.com/jasonczech/apexload/pkg/netpolicy"
	browserprotocol "github.com/jasonczech/apexload/pkg/protocol/browser"
	_ "github.com/jasonczech/apexload/pkg/protocol/builtin"
	httpprotocol "github.com/jasonczech/apexload/pkg/protocol/http"
	"github.com/jasonczech/apexload/pkg/runtimetuning"
	"github.com/jasonczech/apexload/pkg/storage"
	"github.com/jasonczech/apexload/pkg/telemetry"
)

func main() {
	if handled, code := duckdb.DispatchNativeWorker(); handled {
		os.Exit(code)
	}
	if len(os.Args) > 1 && os.Args[1] == "recover-auth" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		err := runAuthRecovery(ctx, os.Args[2:], os.Stdout, os.Stderr)
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	loadLocalDotEnv()
	logLevel, logLevelErr := config.ResolveLogLevel(os.Getenv)
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel})))
	if logLevelErr != nil {
		slog.Warn("invalid log-level configuration; using info", "err", logLevelErr)
	}
	err := runController()
	duckdb.ReleaseNativeWorkerTemplate()
	if err != nil {
		slog.Error("controller stopped with an error", "err", err)
		os.Exit(1)
	}
}

// validateOutboundProxyEnvironment refuses an invalid proxy mode at startup, not
// when the first run or integration call needs it. The reverse generator setting
// is read by generators only, but deployments often share one environment, so an
// invalid value there is a warning.
func validateOutboundProxyEnvironment() error {
	if _, err := netpolicy.ReverseGeneratorProxyMode(); err != nil {
		slog.Warn("a setting that only generators read has an invalid value; generators with reverse connectivity will not start with it", "setting", netpolicy.ReverseGeneratorProxyEnv)
	}
	_, engineErr := httpprotocol.DefaultProxyModeFromEnv()
	return errors.Join(engineErr, netpolicy.ValidateIntegrationProxyMode())
}

func runController() (runErr error) {
	loadLocalDotEnv()
	if err := validatePaaSControllerConfig(os.Getenv); err != nil {
		return err
	}
	scaleOutConfig, err := config.LoadControllerScaleOutConfig(os.Getenv)
	if err != nil {
		return err
	}
	if scaleOutConfig.Enabled {
		if _, err := scaleOutConfig.ValidateStartupPrerequisites(os.Getenv); err != nil {
			return err
		}
		if err := api.ValidateRemoteCacheStartupFromEnv(); err != nil {
			return err
		}
	}
	tlsCertFile, tlsKeyFile, err := loadControllerTLSConfig(os.Getenv)
	if err != nil {
		return err
	}
	peerTransportWarning, err := resolveControllerScaleOutPeerScheme(&scaleOutConfig, tlsCertFile, os.Getenv("APEXLOAD_ENV"))
	if err != nil {
		return err
	}
	if peerTransportWarning != "" {
		slog.Warn(peerTransportWarning)
	}
	peerCertificateWarning, err := checkServedPeerCertificate(scaleOutConfig, tlsCertFile, tlsKeyFile, os.Getenv("APEXLOAD_ENV"), os.Getenv)
	if err != nil {
		return err
	}
	if peerCertificateWarning != "" {
		slog.Warn(peerCertificateWarning)
	}
	if applied, value, err := applyTLSCompatibilityDefaults(os.Getenv, os.Setenv); err != nil {
		slog.Warn("failed to apply TLS compatibility defaults", "err", err)
	} else if applied {
		slog.Warn("applied TLS compatibility defaults", "godebug", value)
	}
	logRuntimeTuning(runtimetuning.ApplyFromCgroup(os.Getenv))
	if err := httpprotocol.ValidateHTTP3OperatorEnvironment(); err != nil {
		return fmt.Errorf("invalid HTTP/3 operator configuration: %w", err)
	}
	if err := validateOutboundProxyEnvironment(); err != nil {
		return fmt.Errorf("invalid outbound proxy configuration: %w", err)
	}
	netpolicy.UseCheckedDefaultTransportProxy()
	build := buildinfo.Get()
	tracingConfig, err := telemetry.LoadConfig(os.Getenv, "apexload-controller", build.Version)
	if err != nil {
		return fmt.Errorf("configure OpenTelemetry tracing: %w", err)
	}
	tracingRuntime, err := telemetry.Configure(context.Background(), tracingConfig)
	if err != nil {
		return fmt.Errorf("initialize OpenTelemetry tracing: %w", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := tracingRuntime.Shutdown(shutdownCtx); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("flush OpenTelemetry tracing: %w", err))
		}
	}()
	if status := tracingRuntime.Status(); status.Ready {
		slog.Info("OpenTelemetry tracing enabled", "service", status.ServiceName, "protocol", status.Protocol, "sampler", status.Sampler)
	}

	// Optional pprof debug server (disabled unless APEXLOAD_PPROF_ADDR is set).
	if pprofSrv, err := debugserver.StartPprofFromEnv(os.Getenv); err != nil {
		slog.Error("failed to start pprof debug server", "err", err)
	} else if pprofSrv != nil {
		defer pprofSrv.Close()
	}

	// Controller HTTP bind address (for API + embedded dashboard).
	addr, bindScope := config.ResolveControllerBindAddr(os.Getenv)
	slog.Info("controller bind address resolved", "addr", addr, "bind_scope", bindScope)

	generatorTargets := parseGeneratorTargets(os.Getenv("APEXLOAD_GENERATORS"))
	generatorTimeout := parseGeneratorTimeout(os.Getenv("APEXLOAD_GENERATOR_TIMEOUT"))
	runSupervisionTTL, runSupervisionRenew, runSupervisionErr := parseGeneratorRunSupervision(os.Getenv)
	if runSupervisionErr != nil {
		return runSupervisionErr
	}
	if len(generatorTargets) > 0 {
		security := generatorrpc.TransportSecurityFromEnv()
		if err := validateGeneratorTransportStartup(generatorTargets, os.Getenv("APEXLOAD_ENV"), security); err != nil {
			return fmt.Errorf("refusing to start with unsafe generator gRPC transport: %w", err)
		}
		// Validate certificate/key files and token-only production requirements at
		// startup rather than discovering a broken trust boundary when the first
		// distributed run is already staging.
		if _, err := generatorrpc.DialOptionsFromEnv(); err != nil {
			return fmt.Errorf("invalid generator gRPC transport configuration: %w", err)
		}
		slog.Info("distributed execution enabled", "generators", generatorTargets, "timeout", generatorTimeout, "grpc_transport", security.String())
	}

	storeConfig := storage.StoreConfigFromEnv()
	if err := validateHAStoreStartup(envIsTruthy(os.Getenv("APEXLOAD_CONTROLLER_HA")), storeConfig); err != nil {
		return err
	}
	if warning := ignoredDatabaseURLWarning(storeConfig); warning != "" {
		slog.Warn(warning, "store", storeConfig.Backend)
	}
	store, err := storage.NewConfiguredStore(storeConfig)
	if err != nil {
		var refusal *storage.SchemaRefusalError
		if errors.As(err, &refusal) {
			slog.Error("database refused", refusal.LogAttrs()...)
		}
		return fmt.Errorf("initialize storage: %w", err)
	}
	defer store.Close()
	if err := validateScaleOutDisabledOnStore(context.Background(), scaleOutConfig.Enabled, storeConfig, store); err != nil {
		return err
	}

	recorderProxyAddr := recorderProxyAddrFromEnv()
	k8sRestartConfig := config.LoadK8sRestartOperatorConfig()
	k8sRestartSettings := api.K8sRestartSettings{
		Enabled:              k8sRestartConfig.Enabled,
		Namespace:            k8sRestartConfig.Namespace,
		ControllerDeployment: k8sRestartConfig.ControllerDeployment,
		GeneratorStatefulSet: k8sRestartConfig.GeneratorStatefulSet,
		GeneratorSelector:    k8sRestartConfig.GeneratorSelector,
		AllowForce:           k8sRestartConfig.AllowForce,
	}
	var restarter api.KubeRestarter
	if k8sRestartConfig.Enabled || (scaleOutConfig.Enabled && scaleOutConfig.Autoscaling) {
		client, err := kubeops.NewInClusterClient(kubeops.Config{
			Namespace:         k8sRestartConfig.Namespace,
			GeneratorSelector: k8sRestartConfig.GeneratorSelector,
		})
		if podClientErr := requireControllerAutoscalingPodClient(scaleOutConfig.Enabled && scaleOutConfig.Autoscaling, k8sRestartConfig.Namespace, err); podClientErr != nil {
			return podClientErr
		}
		if err != nil {
			slog.Warn("Kubernetes controller pod client requested but unavailable", "err", err)
		} else {
			restarter = kubeRestarterAdapter{client: client}
			if k8sRestartConfig.Enabled {
				slog.Info("Kubernetes restart controls enabled", "namespace", k8sRestartConfig.Namespace, "generator_selector", k8sRestartConfig.GeneratorSelector)
			} else {
				slog.Info("Kubernetes Q2 scale-out pod inspection enabled", "namespace", k8sRestartConfig.Namespace)
			}
		}
	}
	haLeaderElection := envIsTruthy(os.Getenv("APEXLOAD_CONTROLLER_HA"))
	if haLeaderElection {
		slog.Info("HA execution leader election enabled; only the lease holder will run tests")
	}

	activeEndpointPublisher, err := activeEndpointPublisherFromEnv(haLeaderElection, addr)
	if err != nil {
		return fmt.Errorf("configure active controller endpoint routing: %w", err)
	}
	activeEndpointPublisherFactory, err := activeEndpointPublisherFactoryFromEnv(haLeaderElection, scaleOutConfig.Enabled, addr)
	if err != nil {
		return fmt.Errorf("configure slot controller endpoint routing: %w", err)
	}
	importAssetDir, err := importAssetDirFromEnv()
	if err != nil {
		return err
	}

	server := api.NewServer(api.ServerConfig{
		Addr:                           addr,
		BindScope:                      bindScope,
		MetricsAddr:                    strings.TrimSpace(os.Getenv("APEXLOAD_METRICS_ADDR")),
		MetricsToken:                   strings.TrimSpace(os.Getenv("APEXLOAD_METRICS_TOKEN")),
		ProxyAddr:                      recorderProxyAddr,
		MaxConcurrent:                  10,
		Store:                          store,
		GeneratorTargets:               generatorTargets,
		EnableDynamicGenerators:        dynamicGeneratorsEnabled(os.Getenv),
		PaaSComputeEnabled:             envIsTruthy(os.Getenv("APEXLOAD_PAAS_COMPUTE_ENABLED")),
		GeneratorTimeout:               generatorTimeout,
		GeneratorRunSupervisionTTL:     runSupervisionTTL,
		GeneratorRunSupervisionRenew:   runSupervisionRenew,
		ImportAssetDir:                 importAssetDir,
		BrunoArtifactDir:               brunoArtifactDirFromEnv(),
		K8sRestart:                     k8sRestartSettings,
		KubeRestarter:                  restarter,
		HAExecutionLeadership:          haLeaderElection,
		StandaloneExecutionTerm:        standaloneExecutionTermEnabled(os.Getenv, haLeaderElection, scaleOutConfig.Enabled, len(generatorTargets) > 0, storeBackendIsPostgres(storeConfig)),
		ScaleOutEnabled:                scaleOutConfig.Enabled,
		ScaleOutAutoscaling:            scaleOutConfig.Autoscaling,
		ScaleOutMaxSlots:               scaleOutConfig.MaxSlots,
		ScaleOutStandbys:               scaleOutConfig.Standbys,
		ScaleOutPeerKeyFile:            scaleOutConfig.PeerKeyFile,
		ScaleOutPeerScheme:             scaleOutConfig.PeerScheme,
		ScaleOutPeerCAFile:             scaleOutConfig.PeerCAFile,
		ScaleOutPeerTLSServerName:      scaleOutConfig.PeerTLSServerName,
		ScaleOutPeerListenAddr:         scaleOutConfig.PeerListenAddr,
		ScaleOutPeerTLSCertFile:        scaleOutConfig.PeerTLSCertFile,
		ScaleOutPeerTLSKeyFile:         scaleOutConfig.PeerTLSKeyFile,
		TLSCertFile:                    tlsCertFile,
		TLSKeyFile:                     tlsKeyFile,
		ActiveEndpointPublisher:        activeEndpointPublisher,
		ActiveEndpointPublisherFactory: activeEndpointPublisherFactory,
		TracingStatus:                  tracingRuntime.Status(),
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := server.StartScheduler(ctx); err != nil {
		return fmt.Errorf("start scenario scheduler: %w", err)
	}
	// The execution lease deliberately outlives the signal. Graceful Shutdown
	// stops fail-policy runs and hands continue-policy runs to the successor
	// while this replica still holds the lease (lease-fenced writes and generator
	// stops need the live term), then releases it. Cancelling leadership on the
	// signal raced that stop pass and stopped every run; leadershipCtx is only a
	// fallback for when Shutdown never reaches its release point.
	leadershipCtx, stopLeadership := context.WithCancel(context.Background())
	defer stopLeadership()
	var background sync.WaitGroup
	background.Add(2)
	go func() {
		defer background.Done()
		if waitForControllerListener(ctx, server, 25*time.Millisecond) {
			server.RunExecutionLeadership(leadershipCtx)
		}
	}()
	go func() {
		defer background.Done()
		server.RunGeneratorPodTerminationWatcher(ctx, 5*time.Second)
	}()

	runErr = serveController(ctx, server, 30*time.Second)
	// A Serve failure is also a shutdown signal for the leadership, scheduler,
	// and pod-watcher loops. Wait for them before the deferred storage close so
	// none can continue using the database after cleanup.
	stop()
	stopLeadership()
	workersDone := make(chan struct{})
	go func() {
		background.Wait()
		close(workersDone)
	}()
	select {
	case <-workersDone:
	case <-time.After(30 * time.Second):
		runErr = errors.Join(runErr, fmt.Errorf("controller background workers did not stop within 30s"))
	}
	return runErr
}

// storeBackendIsPostgres reports whether the metadata store is PostgreSQL,
// spelled as StoreConfigFromEnv accepts it.
func storeBackendIsPostgres(config storage.StoreConfig) bool {
	switch strings.ToLower(strings.TrimSpace(config.Backend)) {
	case storage.StoreBackendPostgres, "postgresql":
		return true
	}
	return false
}

// standaloneExecutionTermEnabled decides whether a controller without HA takes
// its own durable execution lease (api.ServerConfig.StandaloneExecutionTerm).
// It applies only when the controller dispatches to generators. It is on by
// default with PostgreSQL. SQLite serves every query on one connection, so a
// slow query can delay a lease renewal past its TTL and stop runs; there it
// takes APEXLOAD_CONTROLLER_STANDALONE_TERM=true. =false turns it off anywhere.
func standaloneExecutionTermEnabled(getenv func(string) string, ha, scaleOut, staticGenerators, postgres bool) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	if ha || scaleOut || !(staticGenerators || dynamicGeneratorsEnabled(getenv)) {
		return false
	}
	if raw := strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_STANDALONE_TERM")); raw != "" {
		return envIsTruthy(raw)
	}
	return postgres
}

func dynamicGeneratorsEnabled(getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	if envIsTruthy(getenv("APEXLOAD_DYNAMIC_GENERATORS")) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(getenv("APEXLOAD_ENVIRONMENT"))) {
	case "azure_container_apps", "aws_ecs_fargate":
		return true
	default:
		return false
	}
}

func validatePaaSControllerConfig(getenv func(string) string) error {
	if getenv == nil {
		getenv = os.Getenv
	}
	deployment := strings.ToLower(strings.TrimSpace(getenv("APEXLOAD_ENVIRONMENT")))
	if envIsTruthy(getenv("APEXLOAD_CONTROLLER_SCALE_OUT")) {
		if deployment == "azure_container_apps" || deployment == "aws_ecs_fargate" || deployment == "azure_app_service" || strings.TrimSpace(getenv("WEBSITE_SITE_NAME")) != "" {
			return fmt.Errorf("APEXLOAD_CONTROLLER_SCALE_OUT is supported only on Kubernetes and is not supported on PaaS targets")
		}
	}
	if deployment != "azure_container_apps" && deployment != "aws_ecs_fargate" {
		return nil
	}
	if envIsTruthy(getenv("APEXLOAD_CONTROLLER_HA")) {
		return fmt.Errorf("APEXLOAD_CONTROLLER_HA is not supported for %s; the initial PaaS release requires one orchestrator/gateway replica", deployment)
	}
	role := strings.ToLower(strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_ROLE")))
	if role != "" && role != "all" {
		return fmt.Errorf("APEXLOAD_CONTROLLER_ROLE=%s is not available for %s yet; use all with a single replica", role, deployment)
	}
	storeBackend := strings.ToLower(strings.TrimSpace(getenv("APEXLOAD_STORE")))
	if storeBackend != storage.StoreBackendPostgres && storeBackend != "postgresql" {
		return fmt.Errorf("%s requires APEXLOAD_STORE=postgres", deployment)
	}
	if strings.TrimSpace(getenv("APEXLOAD_DATABASE_URL")) == "" {
		return fmt.Errorf("%s requires APEXLOAD_DATABASE_URL", deployment)
	}
	if strings.TrimSpace(getenv("APEXLOAD_REDIS_URL")) == "" {
		return fmt.Errorf("%s requires APEXLOAD_REDIS_URL", deployment)
	}
	cacheBackend := strings.ToLower(strings.TrimSpace(getenv("APEXLOAD_CACHE_BACKEND")))
	if cacheBackend != "redis" && cacheBackend != "valkey" {
		return fmt.Errorf("%s requires APEXLOAD_CACHE_BACKEND=redis or valkey", deployment)
	}
	archiveBackend := strings.ToLower(strings.TrimSpace(getenv("APEXLOAD_ARCHIVE_BACKEND")))
	if archiveBackend != "s3" && archiveBackend != "azure_blob" && archiveBackend != "gcs" {
		return fmt.Errorf("%s requires APEXLOAD_ARCHIVE_BACKEND=s3, azure_blob, or gcs so archives and import assets survive controller replacement", deployment)
	}
	return nil
}

type controllerLifecycle interface {
	Start() error
	Shutdown(context.Context) error
}

type controllerListenerState interface {
	BoundAddrReady() bool
}

// waitForControllerListener keeps HA leadership and its active EndpointSlice
// unpublished until the API listener has successfully bound. If startup fails,
// serveController cancels ctx and the leadership worker exits without ever
// advertising an unreachable pod.
func waitForControllerListener(ctx context.Context, server controllerListenerState, pollInterval time.Duration) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if server == nil {
		return false
	}
	if pollInterval <= 0 {
		pollInterval = 25 * time.Millisecond
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		if server.BoundAddrReady() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}

// serveController runs the blocking HTTP server until either a process signal
// cancels ctx or Serve fails. Both paths converge on the same coordinated
// shutdown, so fatal listener errors cannot bypass deferred storage/debug-server
// cleanup via os.Exit from a child goroutine.
func serveController(ctx context.Context, server controllerLifecycle, shutdownTimeout time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if shutdownTimeout <= 0 {
		shutdownTimeout = 30 * time.Second
	}
	startDone := make(chan error, 1)
	go func() { startDone <- server.Start() }()

	var startErr error
	startObserved := false
	select {
	case <-ctx.Done():
		slog.Info("shutting down")
	case startErr = <-startDone:
		startObserved = true
		if startErr != nil {
			startErr = fmt.Errorf("server: %w", startErr)
		}
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancelShutdown()
	shutdownErr := server.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		shutdownErr = fmt.Errorf("server shutdown: %w", shutdownErr)
	}
	// Replay browsers close before their Playwright driver exits with us.
	browserprotocol.ShutdownPool(10 * time.Second)
	// When signal cancellation won, wait for Start to observe Shutdown. The
	// buffered channel also lets a late Serve return exit without leaking a
	// sender when the shutdown deadline expires.
	if !startObserved {
		select {
		case err := <-startDone:
			if err != nil {
				startErr = fmt.Errorf("server: %w", err)
			}
		case <-shutdownCtx.Done():
			startErr = shutdownCtx.Err()
		}
	}
	return errors.Join(startErr, shutdownErr)
}

func validateGeneratorTransportStartup(targets []string, appEnv string, security generatorrpc.TransportSecurity) error {
	if len(targets) == 0 {
		return nil
	}
	if security.AuthenticatedTunnel && !(security.TLS && (security.MutualTLS || security.Token)) {
		for _, target := range targets {
			if _, reverse := generatorrpc.ReverseGeneratorID(target); !reverse {
				return fmt.Errorf("authenticated WSS tunnel security applies only to reverse generator targets; direct target %q requires gRPC mTLS or verified TLS plus %s", target, "APEXLOAD_GRPC_AUTH_TOKEN")
			}
		}
	}
	if !security.MustRefuseInsecure(appEnv) {
		return nil
	}
	return fmt.Errorf("production distributed execution requires mTLS or verified TLS plus %s; configured %s", "APEXLOAD_GRPC_AUTH_TOKEN", security.String())
}
func logRuntimeTuning(settings runtimetuning.Settings) {
	if settings.GOMAXPROCS == 0 && settings.GOMEMLIMIT == 0 {
		return
	}
	args := []any{}
	if settings.GOMAXPROCS > 0 {
		args = append(args, "gomaxprocs", settings.GOMAXPROCS, "gomaxprocs_source", settings.GOMAXPROCSSource)
	}
	if settings.GOMEMLIMIT > 0 {
		args = append(args, "gomemlimit", settings.GOMEMLIMIT, "gomemlimit_source", settings.GOMEMLIMITSource)
	}
	slog.Info("go runtime tuning applied", args...)
}

// validateHAStoreStartup refuses HA on a per-replica store. The execution
// lease lives in the store, so with SQLite every replica leases against its own
// file, each believes it is the leader, and they run tests concurrently.
func validateHAStoreStartup(haEnabled bool, config storage.StoreConfig) error {
	if !haEnabled {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(config.Backend)) {
	case storage.StoreBackendPostgres, "postgresql":
		return nil
	}
	return fmt.Errorf("APEXLOAD_CONTROLLER_HA=true requires APEXLOAD_STORE=postgres; store %q is per-replica, so every replica would hold its own execution lease and run tests concurrently", strings.TrimSpace(config.Backend))
}

type scaleOutDisableBlockerStore interface {
	CheckScaleOutDisableBlockersContext(context.Context) (storage.ScaleOutDisableBlockers, error)
}

func validateScaleOutDisabledOnStore(ctx context.Context, scaleOutEnabled bool, config storage.StoreConfig, store any) error {
	if scaleOutEnabled || store == nil {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(config.Backend)) {
	case storage.StoreBackendPostgres, "postgresql":
	default:
		return nil
	}
	checker, ok := store.(scaleOutDisableBlockerStore)
	if !ok {
		return nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	blockers, err := checker.CheckScaleOutDisableBlockersContext(checkCtx)
	if err != nil {
		return fmt.Errorf("verify scale-out disable safety: %w", err)
	}
	if blockers.Any() {
		return fmt.Errorf("cannot disable APEXLOAD_CONTROLLER_SCALE_OUT while worker-slot state remains active: %s", blockers.Summary())
	}
	if resetter, ok := store.(interface {
		ResetUnboundIntendedSlotsContext(context.Context) error
	}); ok {
		if err := resetter.ResetUnboundIntendedSlotsContext(checkCtx); err != nil {
			return fmt.Errorf("reset advisory unbound slot hints: %w", err)
		}
	}
	return nil
}

// ignoredDatabaseURLWarning reports a database URL that the selected store
// will never use: the backend is chosen by APEXLOAD_STORE, not by the URL.
func ignoredDatabaseURLWarning(config storage.StoreConfig) string {
	if strings.TrimSpace(config.DatabaseURL) == "" {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(config.Backend)) {
	case storage.StoreBackendPostgres, "postgresql":
		return ""
	}
	return "APEXLOAD_DATABASE_URL is set but ignored because APEXLOAD_STORE is not postgres; set APEXLOAD_STORE=postgres to use it"
}

func envIsTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on", "enabled":
		return true
	default:
		return false
	}
}

func applyTLSCompatibilityDefaults(getenv func(string) string, setenv func(string, string) error) (bool, string, error) {
	if getenv == nil || setenv == nil {
		return false, "", nil
	}
	if envIsTruthy(getenv("APEXLOAD_DISABLE_TLS_COMPAT")) || envIsTruthy(getenv("APEXLOAD_DISABLE_DEV_TLS_COMPAT")) {
		return false, "", nil
	}
	appEnv := strings.ToLower(strings.TrimSpace(getenv("APEXLOAD_ENV")))
	if (appEnv == "production" || appEnv == "prod") && !envIsTruthy(getenv("APEXLOAD_ENABLE_TLS_COMPAT")) {
		return false, "", nil
	}
	required := map[string]string{
		"x509negativeserial": "1",
		"tlsmlkem":           "0",
		"tlssecpmlkem":       "0",
	}
	existingRaw := strings.TrimSpace(getenv("GODEBUG"))
	entries := []string{}
	seen := map[string]struct{}{}
	if existingRaw != "" {
		for _, token := range strings.Split(existingRaw, ",") {
			token = strings.TrimSpace(token)
			if token == "" {
				continue
			}
			entries = append(entries, token)
			key := strings.ToLower(strings.TrimSpace(token))
			if idx := strings.Index(token, "="); idx >= 0 {
				key = strings.ToLower(strings.TrimSpace(token[:idx]))
			}
			seen[key] = struct{}{}
		}
	}
	changed := false
	for key, value := range required {
		if _, ok := seen[key]; ok {
			continue
		}
		entries = append(entries, key+"="+value)
		changed = true
	}
	if !changed {
		return false, strings.Join(entries, ","), nil
	}
	next := strings.Join(entries, ",")
	if err := setenv("GODEBUG", next); err != nil {
		return false, "", err
	}
	return true, next, nil
}

func loadLocalDotEnv() {
	appEnv := strings.ToLower(strings.TrimSpace(os.Getenv("APEXLOAD_ENV")))
	if appEnv == "production" || appEnv == "prod" {
		return
	}
	if err := config.LoadDotEnv(".env"); err != nil {
		if os.IsNotExist(err) {
			return
		}
		slog.Warn("failed to load local .env", "err", err)
	}
}

func parseGeneratorTargets(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	targets := make([]string, 0, len(parts))
	for _, part := range parts {
		target := strings.TrimSpace(part)
		if target == "" {
			continue
		}
		targets = append(targets, target)
	}
	return targets
}

func parseGeneratorTimeout(raw string) time.Duration {
	if raw == "" {
		return 10 * time.Second
	}
	duration, err := time.ParseDuration(raw)
	if err != nil || duration <= 0 {
		slog.Warn("invalid APEXLOAD_GENERATOR_TIMEOUT, falling back to default", "value", raw)
		return 10 * time.Second
	}
	return duration
}

func parseGeneratorRunSupervision(getenv func(string) string) (time.Duration, time.Duration, error) {
	ttl := 60 * time.Second
	renew := 10 * time.Second
	if raw := strings.TrimSpace(getenv("APEXLOAD_GENERATOR_RUN_SUPERVISION_TTL")); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil {
			return 0, 0, fmt.Errorf("invalid APEXLOAD_GENERATOR_RUN_SUPERVISION_TTL: %w", err)
		}
		ttl = parsed
	}
	if raw := strings.TrimSpace(getenv("APEXLOAD_GENERATOR_RUN_SUPERVISION_RENEW_INTERVAL")); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil {
			return 0, 0, fmt.Errorf("invalid APEXLOAD_GENERATOR_RUN_SUPERVISION_RENEW_INTERVAL: %w", err)
		}
		renew = parsed
	}
	if ttl < 30*time.Second || ttl > 60*time.Second {
		return 0, 0, fmt.Errorf("APEXLOAD_GENERATOR_RUN_SUPERVISION_TTL must be between 30s and 60s")
	}
	if renew < time.Second || renew > ttl/3 {
		return 0, 0, fmt.Errorf("APEXLOAD_GENERATOR_RUN_SUPERVISION_RENEW_INTERVAL must be at least 1s and no greater than one-third of the TTL")
	}
	return ttl, renew, nil
}

func recorderProxyAddrFromEnv() string {
	return strings.TrimSpace(os.Getenv("APEXLOAD_RECORDER_PROXY_ADDR"))
}

func brunoArtifactDirFromEnv() string {
	return strings.TrimSpace(os.Getenv("APEXLOAD_BRUNO_ARTIFACT_ROOT"))
}

func importAssetDirFromEnv() (string, error) {
	dir := strings.TrimSpace(os.Getenv("APEXLOAD_IMPORT_ASSET_DIR"))
	if dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		return dir, nil
	}
	appEnv := strings.ToLower(strings.TrimSpace(os.Getenv("APEXLOAD_ENV")))
	if appEnv == "production" || appEnv == "prod" {
		switch strings.ToLower(strings.TrimSpace(os.Getenv("APEXLOAD_ARCHIVE_BACKEND"))) {
		case "s3", "azure_blob", "gcs":
			// Import assets share the configured object backend and retain their
			// metadata/CAS state in PostgreSQL; no RWX filesystem is required.
			return "", nil
		}
		return "", fmt.Errorf("APEXLOAD_IMPORT_ASSET_DIR is required in production; import assets must not use the temporary default")
	}
	return "", nil
}

func activeEndpointPublisherFromEnv(haEnabled bool, bindAddr string) (api.ExecutionEndpointPublisher, error) {
	return activeEndpointPublisherForSlotFromEnv(haEnabled, bindAddr, 0)
}

func activeEndpointPublisherFactoryFromEnv(haEnabled, scaleOutEnabled bool, bindAddr string) (func(int) api.ExecutionEndpointPublisher, error) {
	if !scaleOutEnabled {
		return nil, nil
	}
	sliceName := strings.TrimSpace(os.Getenv("APEXLOAD_ACTIVE_ENDPOINT_SLICE"))
	if sliceName == "" {
		return nil, nil
	}
	slot0Pub, err := activeEndpointPublisherForSlotFromEnv(haEnabled, bindAddr, 0)
	if err != nil {
		return nil, err
	}
	if slot0Pub == nil {
		return nil, nil
	}
	return func(slot int) api.ExecutionEndpointPublisher {
		pub, pubErr := activeEndpointPublisherForSlotFromEnv(haEnabled, bindAddr, slot)
		if pubErr != nil {
			slog.Warn("failed to initialize slot active endpoint publisher", "slot", slot, "error", pubErr)
			return nil
		}
		return pub
	}, nil
}

func activeEndpointPublisherForSlotFromEnv(haEnabled bool, bindAddr string, slot int) (api.ExecutionEndpointPublisher, error) {
	sliceName := strings.TrimSpace(os.Getenv("APEXLOAD_ACTIVE_ENDPOINT_SLICE"))
	if sliceName == "" {
		return nil, nil
	}
	if !haEnabled {
		return nil, fmt.Errorf("APEXLOAD_ACTIVE_ENDPOINT_SLICE requires APEXLOAD_CONTROLLER_HA=true")
	}
	namespace := strings.TrimSpace(os.Getenv("APEXLOAD_POD_NAMESPACE"))
	podName := strings.TrimSpace(os.Getenv("APEXLOAD_POD_NAME"))
	podIP := strings.TrimSpace(os.Getenv("APEXLOAD_POD_IP"))
	serviceName := strings.TrimSpace(os.Getenv("APEXLOAD_ACTIVE_ENDPOINT_SERVICE"))
	if serviceName == "" {
		serviceName = sliceName
	}
	if slot >= 1 {
		baseSliceStem := strings.TrimSuffix(sliceName, "-active")
		if baseSliceStem == "" {
			baseSliceStem = sliceName
		}
		sliceName = fmt.Sprintf("%s-slot-%d", baseSliceStem, slot)
		baseSvcStem := strings.TrimSuffix(serviceName, "-active")
		if baseSvcStem == "" {
			baseSvcStem = serviceName
		}
		serviceName = fmt.Sprintf("%s-slot-%d", baseSvcStem, slot)
	}
	tokenFile := strings.TrimSpace(os.Getenv("APEXLOAD_ACTIVE_ENDPOINT_TOKEN_FILE"))
	caFile := strings.TrimSpace(os.Getenv("APEXLOAD_ACTIVE_ENDPOINT_CA_FILE"))
	client, err := kubeops.NewInClusterClient(kubeops.Config{
		Namespace: namespace,
		TokenFile: tokenFile,
		CAFile:    caFile,
	})
	if err != nil {
		return nil, err
	}
	endpointPort, err := controllerEndpointPort(bindAddr)
	if err != nil {
		return nil, err
	}
	return kubeops.NewActiveEndpointPublisher(client, kubeops.ActiveEndpointConfig{
		Namespace:         namespace,
		EndpointSliceName: sliceName,
		ServiceName:       serviceName,
		PodName:           podName,
		PodIP:             podIP,
		PortName:          "http",
		Port:              endpointPort,
	})
}

func controllerEndpointPort(bindAddr string) (int32, error) {
	_, portText, err := net.SplitHostPort(strings.TrimSpace(bindAddr))
	if err != nil {
		return 0, fmt.Errorf("resolve controller endpoint port from bind address %q: %w", bindAddr, err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("controller bind address %q has an invalid port", bindAddr)
	}
	return int32(port), nil
}

// resolveControllerScaleOutPeerScheme settles the transport security of the
// controller peer hop with scale-out on (SO-36). The listener that serves the
// hop is the dedicated peer listener (its peer-only certificate, else the
// controller's own) or, with APEXLOAD_CONTROLLER_PEER_ADDR=api, the API
// listener (the controller's own certificate). When that listener serves TLS,
// peers default to https and an explicit http is refused. With
// APEXLOAD_ENV=production|prod the controller refuses to start unless a
// service mesh provides mutual TLS (APEXLOAD_CONTROLLER_PEER_MESH_MTLS=true)
// or the hop is TLS verified against APEXLOAD_CONTROLLER_PEER_CA_FILE.
// Elsewhere a plain-HTTP hop without mesh attestation returns a warning to
// log. An APEXLOAD_CONTROLLER_INTERNAL_ADDR override changes only where peers
// dial, not what the listener behind it serves, so it exempts nothing.
func resolveControllerScaleOutPeerScheme(cfg *config.ControllerScaleOutConfig, tlsCertFile string, appEnv string) (string, error) {
	if cfg == nil || !cfg.Enabled {
		return "", nil
	}
	listenerTLS := strings.TrimSpace(tlsCertFile) != ""
	listenerCertEnv := "APEXLOAD_CONTROLLER_TLS_CERT_FILE"
	if strings.TrimSpace(cfg.PeerListenAddr) != "" && strings.TrimSpace(cfg.PeerTLSCertFile) != "" {
		listenerTLS = true
		listenerCertEnv = "APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE"
	}
	if listenerTLS {
		switch strings.ToLower(strings.TrimSpace(cfg.PeerScheme)) {
		case "http":
			return "", fmt.Errorf("APEXLOAD_CONTROLLER_PEER_SCHEME=http conflicts with %s: the listener that serves the controller peer hop serves TLS, so peers must use https", listenerCertEnv)
		case "":
			cfg.PeerScheme = "https"
		}
	}
	scheme := config.EffectiveControllerPeerScheme(cfg.PeerScheme, cfg.PeerCAFile, cfg.PeerTLSServerName)
	// L3: TLS without a peer CA makes peers verify against the system roots,
	// which a private peer CA fails; mesh attestation does not change that.
	caWarning := ""
	if listenerTLS && scheme == "https" && strings.TrimSpace(cfg.PeerCAFile) == "" {
		caWarning = "controller peer hop serves TLS but APEXLOAD_CONTROLLER_PEER_CA_FILE is not set: peers verify the peer certificate against the system roots, so a certificate from a private CA fails every peer call; set APEXLOAD_CONTROLLER_PEER_CA_FILE (Helm: controller.scaleOut.peerCASecretName)"
	}
	switch strings.ToLower(strings.TrimSpace(appEnv)) {
	case "production", "prod":
		if cfg.PeerMeshMTLS {
			return caWarning, nil
		}
		var missing []string
		if !listenerTLS {
			missing = append(missing, "a certificate on the listener that serves the peer hop")
		}
		if scheme != "https" {
			missing = append(missing, "peer scheme https")
		}
		if strings.TrimSpace(cfg.PeerCAFile) == "" {
			missing = append(missing, "a peer CA file")
		}
		if len(missing) == 0 {
			return "", nil
		}
		return "", fmt.Errorf("APEXLOAD_CONTROLLER_SCALE_OUT=true with APEXLOAD_ENV=production requires TLS on the controller peer hop (missing: %s): set APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE and APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE (or the controller's APEXLOAD_CONTROLLER_TLS_CERT_FILE and APEXLOAD_CONTROLLER_TLS_KEY_FILE) and APEXLOAD_CONTROLLER_PEER_CA_FILE (Helm: controller.scaleOut.peerCASecretName with controller.scaleOut.peerListenerTLSSecretName, or controller.scaleOut.peerTLSSecretName for controller-wide TLS), or, when a service mesh provides mutual TLS between controller pods, set APEXLOAD_CONTROLLER_PEER_MESH_MTLS=true (Helm: controller.scaleOut.peerMeshMTLS=true); see \"Controller peer transport security\" in docs/ENTERPRISE_PLATFORM_RUNBOOK.md", strings.Join(missing, ", "))
	}
	if (!listenerTLS || scheme != "https") && !cfg.PeerMeshMTLS {
		return "controller peer hop is plain HTTP: forwarded requests, user credentials and internal commands cross the network unencrypted, and a controller sends them before the receiver proves its identity. Production refuses this; configure peer TLS (APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE, APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE, APEXLOAD_CONTROLLER_PEER_CA_FILE) or attest mesh mTLS with APEXLOAD_CONTROLLER_PEER_MESH_MTLS=true", nil
	}
	return caWarning, nil
}

// checkServedPeerCertificate verifies, with scale-out on and a peer CA file
// set, that the certificate this controller serves on the peer hop chains to
// that CA and covers the name peers verify (L2). A mismatch means every peer
// call to this controller would fail its handshake: production refuses to
// start, elsewhere it returns a warning to log. Without a peer TLS server
// name, peers verify the host they dial, which is the host of the address the
// controller will advertise (peerHopDialHost).
func checkServedPeerCertificate(cfg config.ControllerScaleOutConfig, tlsCertFile, tlsKeyFile, appEnv string, getenv func(string) string) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if !cfg.Enabled || strings.TrimSpace(cfg.PeerCAFile) == "" {
		return "", nil
	}
	dialHost := ""
	if strings.TrimSpace(cfg.PeerTLSServerName) == "" {
		dialHost = peerHopDialHost(cfg, getenv)
	}
	err := cfg.VerifyServedPeerCertificate(tlsCertFile, tlsKeyFile, dialHost)
	if err == nil {
		return "", nil
	}
	switch strings.ToLower(strings.TrimSpace(appEnv)) {
	case "production", "prod":
		return "", err
	}
	return err.Error(), nil
}

// peerHopDialHost returns the host of the address this controller will
// advertise to its peers: api.ControllerAdvertisedAddress applied to the
// listener that serves the peer hop (the dedicated peer listener, else the API
// listener with APEXLOAD_CONTROLLER_PEER_ADDR=api). A host name in that listen
// address is resolved first, as net.Listen does, because the controller
// advertises the address it bound. It returns "" when the host is not known.
func peerHopDialHost(cfg config.ControllerScaleOutConfig, getenv func(string) string) string {
	listenAddr := strings.TrimSpace(cfg.PeerListenAddr)
	if listenAddr == "" {
		listenAddr, _ = config.ResolveControllerBindAddr(getenv)
	}
	if host, _, err := net.SplitHostPort(listenAddr); err == nil && host != "" && net.ParseIP(host) == nil {
		if resolved, resolveErr := net.ResolveTCPAddr("tcp", listenAddr); resolveErr == nil {
			listenAddr = resolved.String()
		}
	}
	host, _, err := net.SplitHostPort(api.ControllerAdvertisedAddress(listenAddr, cfg.Enabled, getenv))
	if err != nil {
		return ""
	}
	return host
}

func loadControllerTLSConfig(getenv func(string) string) (string, string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	certFile := strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_TLS_CERT_FILE"))
	keyFile := strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_TLS_KEY_FILE"))
	if (certFile == "") != (keyFile == "") {
		return "", "", fmt.Errorf("APEXLOAD_CONTROLLER_TLS_CERT_FILE and APEXLOAD_CONTROLLER_TLS_KEY_FILE must both be set")
	}
	if certFile != "" {
		if _, err := tls.LoadX509KeyPair(certFile, keyFile); err != nil {
			return "", "", fmt.Errorf("invalid controller TLS certificate/key pair: %w", err)
		}
	}
	return certFile, keyFile, nil
}

type kubeRestarterAdapter struct {
	client *kubeops.Client
}

func (a kubeRestarterAdapter) DeletePod(ctx context.Context, namespace string, name string) error {
	return a.client.DeletePod(ctx, namespace, name)
}

func (a kubeRestarterAdapter) RolloutRestart(ctx context.Context, kind string, namespace string, name string) error {
	return a.client.RolloutRestart(ctx, kind, namespace, name)
}

func (a kubeRestarterAdapter) ScaleStatefulSet(ctx context.Context, namespace string, name string, replicas int) error {
	return a.client.ScaleStatefulSet(ctx, namespace, name, replicas)
}

func (a kubeRestarterAdapter) PatchPodAnnotations(ctx context.Context, namespace string, name string, annotations map[string]*string) error {
	return a.client.PatchPodAnnotations(ctx, namespace, name, annotations)
}

func kubePodRefFromClient(pod kubeops.PodRef) api.KubePodRef {
	var annotations map[string]string
	if len(pod.Annotations) > 0 {
		annotations = make(map[string]string, len(pod.Annotations))
		for k, v := range pod.Annotations {
			annotations[k] = v
		}
	}
	return api.KubePodRef{
		StatefulSetUID:      pod.StatefulSetUID,
		StatefulSetName:     pod.StatefulSetName,
		OwnerReplicaSetUID:  pod.OwnerReplicaSetUID,
		OwnerReplicaSetName: pod.OwnerReplicaSetName,
		UID:                 pod.UID,
		NodeName:            pod.NodeName,
		Name:                pod.Name,
		Namespace:           pod.Namespace,
		IP:                  pod.IP,
		Phase:               pod.Phase,
		Ready:               pod.Ready,
		Terminating:         pod.Terminating,
		Annotations:         annotations,
	}
}

func (a kubeRestarterAdapter) PodByIP(ctx context.Context, namespace string, selector string, ip string) (api.KubePodRef, error) {
	pod, err := a.client.PodByIP(ctx, namespace, selector, ip)
	return kubePodRefFromClient(pod), err
}

// requireControllerAutoscalingPodClient refuses to start controller
// autoscaling without a Kubernetes pod client: the primary could then neither
// set nor verify pod-deletion-cost, nor lower its replica hold (SO-46). It
// detects a missing namespace or in-cluster config; an RBAC denial only shows
// on the first pod list and is reported at runtime (hold_frozen_reason).
func requireControllerAutoscalingPodClient(autoscaling bool, namespace string, clientErr error) error {
	if !autoscaling {
		return nil
	}
	if strings.TrimSpace(namespace) == "" {
		return errors.New("APEXLOAD_CONTROLLER_AUTOSCALING=true requires the controller namespace (APEXLOAD_K8S_NAMESPACE or the service account namespace file)")
	}
	if clientErr != nil {
		return fmt.Errorf("APEXLOAD_CONTROLLER_AUTOSCALING=true requires an in-cluster Kubernetes pod client: %w", clientErr)
	}
	return nil
}

func (a kubeRestarterAdapter) ListPods(ctx context.Context, namespace string, selector string) ([]api.KubePodRef, error) {
	pods, err := a.client.ListPods(ctx, namespace, selector)
	if err != nil {
		return nil, err
	}
	out := make([]api.KubePodRef, 0, len(pods))
	for _, pod := range pods {
		out = append(out, kubePodRefFromClient(pod))
	}
	return out, nil
}

// ListNodes lets the controller name the zone of a lost generator's node
// (LC-16); it needs the optional node-read ClusterRole.
func (a kubeRestarterAdapter) ListNodes(ctx context.Context, labelSelector string) ([]kubeops.NodeRef, error) {
	return a.client.ListNodes(ctx, labelSelector)
}

var _ api.GeneratorNodeLister = kubeRestarterAdapter{}

func (a kubeRestarterAdapter) StatefulSetAutoscalingLimit(ctx context.Context, namespace, workload string) (kubeops.StatefulSetAutoscalingLimit, error) {
	return a.client.StatefulSetAutoscalingLimit(ctx, namespace, workload)
}
