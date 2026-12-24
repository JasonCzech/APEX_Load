package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/buildinfo"
	"github.com/jasonczech/apexload/pkg/config"
	"github.com/jasonczech/apexload/pkg/debugserver"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/hostnet"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/protocol/browser"
	_ "github.com/jasonczech/apexload/pkg/protocol/builtin"
	httpprotocol "github.com/jasonczech/apexload/pkg/protocol/http"
	"github.com/jasonczech/apexload/pkg/protocol/java_vuser"
	"github.com/jasonczech/apexload/pkg/runtimetuning"
	"github.com/jasonczech/apexload/pkg/telemetry"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

const (
	generatorTerminationBudget = 120 * time.Second
	shutdownSafetyMargin       = 10 * time.Second
	archiveShutdownMargin      = 10 * time.Second
	browserShutdownTimeout     = 10 * time.Second
	grpcShutdownTimeout        = 5 * time.Second
)

// serviceShutdownTimeout is how long the generator's service may take to stop:
// its runs drain, the last one ends after its hard stop, and the archives are
// finished after that.
func serviceShutdownTimeout(drain time.Duration) time.Duration {
	return drain + generatorrpc.RunSupervisionHardGrace + archiveShutdownMargin
}

type grpcStopper interface {
	GracefulStop()
	Stop()
}

type generatorReadinessSource interface {
	ReadinessError() error
	ReadinessChanges() <-chan struct{}
}

type generatorShutdownService interface {
	SetDraining(bool)
	ActiveVUsers() int32
	Shutdown(context.Context) error
}

type healthStatusSetter interface {
	SetServingStatus(string, healthpb.HealthCheckResponse_ServingStatus)
}

func main() {
	loadLocalDotEnv()
	logLevel, logLevelErr := config.ResolveLogLevel(os.Getenv)
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel})))
	if logLevelErr != nil {
		slog.Warn("invalid log-level configuration; using info", "err", logLevelErr)
	}
	logRuntimeTuning(runtimetuning.ApplyFromCgroup(os.Getenv))
	if err := httpprotocol.ValidateHTTP3OperatorEnvironment(); err != nil {
		slog.Error("invalid HTTP/3 operator configuration", "err", err)
		os.Exit(1)
	}
	build := buildinfo.Get()
	tracingConfig, err := telemetry.LoadConfig(os.Getenv, "apexload-generator", build.Version)
	if err != nil {
		slog.Error("invalid OpenTelemetry tracing configuration", "err", err)
		os.Exit(1)
	}
	tracingRuntime, err := telemetry.Configure(context.Background(), tracingConfig)
	if err != nil {
		slog.Error("failed to initialize OpenTelemetry tracing", "err", err)
		os.Exit(1)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := tracingRuntime.Shutdown(shutdownCtx); err != nil {
			slog.Error("failed to flush OpenTelemetry tracing", "err", err)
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

	cfg := config.LoadGeneratorConfigFromEnv(os.Getenv)
	reclaimAbandonedBrowserHAR()
	reclaimStaleDeviceEvidenceScratch()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	generatorID, err := os.Hostname()
	if err != nil || generatorID == "" {
		generatorID = "apexload-generator"
	}
	if configuredID := strings.TrimSpace(os.Getenv("APEXLOAD_GENERATOR_ID")); configuredID != "" {
		generatorID = configuredID
	}

	connectivityMode := strings.ToLower(strings.TrimSpace(os.Getenv(generatorConnectivityModeEnv)))
	if connectivityMode == "" {
		connectivityMode = "direct"
	}
	if connectivityMode != "direct" && connectivityMode != "reverse" && connectivityMode != "both" {
		slog.Error("invalid generator connectivity mode", "mode", connectivityMode)
		os.Exit(1)
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("APEXLOAD_GRPC_REVERSE_TUNNEL_SECURE")), "true") && connectivityMode != "reverse" {
		slog.Error("APEXLOAD_GRPC_REVERSE_TUNNEL_SECURE is valid only with reverse-only connectivity")
		os.Exit(1)
	}
	var listener net.Listener
	if connectivityMode == "direct" || connectivityMode == "both" {
		listener, err = net.Listen("tcp", cfg.ListenAddr)
		if err != nil {
			slog.Error("failed to listen", "addr", cfg.ListenAddr, "err", err)
			os.Exit(1)
		}
		defer listener.Close()
	}

	serverOptions, err := generatorrpc.ServerOptionsFromEnv()
	if err != nil {
		slog.Error("invalid gRPC transport configuration", "err", err)
		os.Exit(1)
	}
	security := generatorrpc.TransportSecurityFromEnv()
	appEnv := os.Getenv("APEXLOAD_ENV")
	if security.MustRefuseInsecure(appEnv) {
		// Fail closed: a plaintext, tokenless gRPC channel is never acceptable
		// in production. Refuse to start so a missing/misnamed token or TLS
		// secret cannot silently degrade the controller<->generator channel.
		slog.Error("refusing to start: generator gRPC is plaintext and unauthenticated with APEXLOAD_ENV=production; set APEXLOAD_GRPC_TLS_* and/or APEXLOAD_GRPC_AUTH_TOKEN")
		os.Exit(1)
	}
	if security.Insecure() {
		slog.Warn("generator gRPC is plaintext and unauthenticated; set APEXLOAD_GRPC_TLS_* and/or APEXLOAD_GRPC_AUTH_TOKEN")
	}

	grpcServer := grpc.NewServer(serverOptions...)
	healthServer := health.NewServer()
	healthServer.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	// Keep health on a dedicated service-only listener. Kubernetes native gRPC
	// probes cannot present the production mTLS certificate or bearer token, so
	// probing the secured control listener makes every healthy pod unready.
	healthAddr := strings.TrimSpace(os.Getenv("APEXLOAD_GENERATOR_HEALTH_ADDR"))
	if healthAddr == "" {
		healthAddr = ":9092"
	}
	healthListener, err := net.Listen("tcp", healthAddr)
	if err != nil {
		slog.Error("failed to listen for generator health", "addr", healthAddr, "err", err)
		os.Exit(1)
	}
	defer healthListener.Close()
	healthGRPCServer := grpc.NewServer()
	healthpb.RegisterHealthServer(healthGRPCServer, healthServer)
	supervisionConfig, err := generatorrpc.RunSupervisionConfigFromEnv(os.Getenv)
	if err != nil {
		slog.Error("invalid generator run supervision configuration", "err", err)
		os.Exit(1)
	}
	engine.EnableStrictProtocolTeardown()
	javaHostOption, closeJavaHosts, err := configureJavaHostRuntime(os.Getenv("APEXLOAD_JAVA_HOST_CONFIG"))
	if err != nil {
		slog.Error("invalid dedicated Java host configuration", "err", err)
		os.Exit(1)
	}
	defer closeJavaHosts()
	serviceOptions := []generatorrpc.ServiceOption{
		generatorrpc.WithExecution(),
		generatorrpc.WithRunSupervisionRequired(supervisionConfig.TTL, supervisionConfig.Drain),
		generatorrpc.WithMaxAdoptionGrace(supervisionConfig.MaxAdoptionGrace),
		generatorrpc.WithRuntimeContainmentFailureSignal(java_vuser.LocalProcessContainmentFailure()),
	}
	if javaHostOption != nil {
		serviceOptions = append(serviceOptions, javaHostOption)
	}
	logHostNetworkLimits(cfg.MaxVUsers, httpprotocol.HTTP3ExecutionError() == nil, hostnet.Collect("", os.Getenv))
	controlService := generatorrpc.NewService(generatorID, cfg.MaxVUsers, serviceOptions...)
	if err := controlService.ReadinessError(); err != nil {
		slog.Error("refusing to start without durable generator execution fencing", "generator_id", generatorID, "err", err)
		_ = closeJavaHosts()
		os.Exit(1)
	}
	safetyTriggered := startGeneratorSafetyWatchdog(controlService.SelfTerminationRequested(), generatorrpc.SafetyExitDelay, os.Exit)
	pb.RegisterGeneratorControlServer(grpcServer, controlService)
	publishGeneratorHealth(controlService, healthServer)
	go monitorGeneratorHealth(ctx, controlService, healthServer)

	errCh := make(chan error, 4)
	if listener != nil {
		go func() { errCh <- grpcServer.Serve(listener) }()
	}
	var reverseListener *generatorrpc.ConnListener
	if connectivityMode == "reverse" || connectivityMode == "both" {
		reverseListener = generatorrpc.NewConnListener(nil)
		defer reverseListener.Close()
		executionSlot, slotErr := parseReverseExecutionSlotEnv(os.Getenv(executionSlotEnv))
		if slotErr != nil {
			slog.Error("invalid reverse generator execution slot", "err", slotErr)
			_ = closeJavaHosts()
			os.Exit(1)
		}
		connector := reverseConnectorConfig{
			URL: os.Getenv(controllerURLEnv), GeneratorID: generatorID,
			ExecutionTargetID: os.Getenv(executionTargetIDEnv), ExecutionSlot: executionSlot, EnrollmentToken: os.Getenv(gatewayTokenEnv),
			Lifecycle: os.Getenv(generatorLifecycleEnv), LaunchNonce: os.Getenv(generatorLaunchNonceEnv),
			Production: strings.EqualFold(strings.TrimSpace(appEnv), "production") || strings.EqualFold(strings.TrimSpace(appEnv), "prod"),
		}
		if err := connector.validate(); err != nil {
			slog.Error("invalid reverse generator configuration", "err", err)
			_ = closeJavaHosts()
			os.Exit(1)
		}
		go func() { errCh <- grpcServer.Serve(reverseListener) }()
		go func() {
			if err := runReverseGeneratorConnector(ctx, reverseListener, connector); err != nil && !errors.Is(err, context.Canceled) {
				errCh <- err
			}
		}()
	}
	go func() {
		errCh <- healthGRPCServer.Serve(healthListener)
	}()

	slog.Info("apexload generator starting", "addr", cfg.ListenAddr, "health_addr", healthAddr, "generator_id", generatorID, "max_vusers", cfg.MaxVUsers, "grpc_transport", security.String(), "connectivity_mode", connectivityMode)

	waitForNaturalDrain := false
	serverFailed := false
	safetyExit := false
	select {
	case <-ctx.Done():
		slog.Info("generator shutting down")
		waitForNaturalDrain = true
	case err := <-errCh:
		slog.Error("generator server error", "err", err)
		serverFailed = true
	case <-safetyTriggered:
		safetyExit = true
	}

	// A fatal Serve error must take the same archive-safe shutdown path as a
	// signal. Skipping directly to os.Exit can leave open run manifests and the
	// durable terminal evidence needed by the replacement controller. Do not
	// wait for a natural drain when one listener is already unavailable.
	shutdownGeneratorRuntime(controlService, healthServer, grpcServer, healthGRPCServer, supervisionConfig.Drain, waitForNaturalDrain)
	if err := closeJavaHosts(); err != nil {
		slog.Error("Java host cleanup request failed")
		serverFailed = true
	}
	select {
	case <-safetyTriggered:
		safetyExit = true
	default:
	}
	if serverFailed || safetyExit {
		os.Exit(1)
	}
}

func startGeneratorSafetyWatchdog(requests <-chan generatorrpc.SelfTerminationRequest, delay time.Duration, exit func(int)) <-chan struct{} {
	triggered := make(chan struct{})
	go func() {
		request, ok := <-requests
		if !ok {
			return
		}
		slog.Error("generator safety self-termination requested", "test_id", request.TestID, "execution_generation", request.ExecutionGeneration, "reason", request.Reason, "outstanding", request.Outstanding)
		close(triggered)
		timer := time.NewTimer(delay)
		defer timer.Stop()
		<-timer.C
		exit(1)
	}()
	return triggered
}

func shutdownGeneratorRuntime(service generatorShutdownService, health healthStatusSetter, controlServer grpcStopper, healthServer grpcStopper, drain time.Duration, waitForNaturalDrain bool) {
	if service == nil {
		return
	}
	service.SetDraining(true)
	if health != nil {
		health.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	}
	_ = waitForNaturalDrain // Shutdown owns the bounded soft/hard drain sequence.

	drainCtx, drainCancel := context.WithTimeout(context.Background(), serviceShutdownTimeout(drain))
	if err := service.Shutdown(drainCtx); err != nil {
		slog.Warn("generator service shutdown incomplete", "err", err)
	}
	drainCancel()
	// Browser VUsers' browsers close before their Playwright driver exits.
	browser.ShutdownPool(browserShutdownTimeout)
	if controlServer != nil && !gracefulStopWithTimeout(controlServer, grpcShutdownTimeout) {
		slog.Warn("generator control gRPC graceful shutdown timed out; forced stop")
	}
	if healthServer != nil && !gracefulStopWithTimeout(healthServer, grpcShutdownTimeout) {
		slog.Warn("generator health gRPC graceful shutdown timed out; forced stop")
	}
}

func publishGeneratorHealth(source generatorReadinessSource, health healthStatusSetter) {
	if health == nil {
		return
	}
	if source == nil || source.ReadinessError() != nil {
		health.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
		return
	}
	health.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
}

func monitorGeneratorHealth(ctx context.Context, source generatorReadinessSource, health healthStatusSetter) {
	if ctx == nil || source == nil || health == nil {
		return
	}
	changes := source.ReadinessChanges()
	for {
		select {
		case <-ctx.Done():
			return
		case <-changes:
			publishGeneratorHealth(source, health)
		}
	}
}

func gracefulStopWithTimeout(server grpcStopper, timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		server.GracefulStop()
		close(done)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		server.Stop()
		<-done
		return false
	}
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

// reclaimStaleDeviceEvidenceScratch removes the device evidence scratch
// directories (screen recording segments, screenshots) a generator that
// stopped mid-session left, untouched for an hour; a live session
// refreshes its own, so another generator on the host never takes it.
func reclaimStaleDeviceEvidenceScratch() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reclaimed, err := protocol.ReclaimStaleDeviceEvidenceScratch(ctx, "", protocol.DeviceEvidenceScratchStaleAfter)
	if err != nil {
		slog.Warn("device evidence scratch cleanup incomplete", "reclaimed", reclaimed, "err", err)
	} else if reclaimed > 0 {
		slog.Info("reclaimed device evidence scratch directories", "reclaimed", reclaimed)
	}
}

// reclaimAbandonedBrowserHAR retires the default HAR directory's working
// generations a killed generator left behind; each new browser context
// sweeps its own directory too.
func reclaimAbandonedBrowserHAR() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reclaimed, err := browser.ReclaimRuntimeHARWorking(ctx, "", 128)
	if err != nil {
		slog.Warn("browser HAR working cleanup incomplete", "reclaimed", reclaimed, "err", err)
	} else if reclaimed > 0 {
		slog.Info("reclaimed browser HAR working generations", "reclaimed", reclaimed)
	}
}
