package api

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/buildinfo"
	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/runtimetuning"
	"github.com/jasonczech/apexload/pkg/storage"
	"github.com/shirou/gopsutil/v3/process"
)

const (
	controllerHeartbeatInterval = 5 * time.Second
	controllerInstanceTTL       = 20 * time.Second
	controllerHeartbeatTimeout  = 3 * time.Second
	// controllerHeartbeatStateReadTimeout bounds the scale-state read that
	// precedes the registry upsert inside controllerHeartbeatTimeout.
	controllerHeartbeatStateReadTimeout = time.Second
	distributedFanoutGateCadenceMs      = 1000.0
	// controllerStateRecovering is the published state of a worker slot's
	// holder that is not admitted yet: neither placement nor session routing
	// treats it as accepting.
	controllerStateRecovering = "recovering"
	// executionAdmissionClosedComponent is the internal load component (1) a
	// worker slot's holder that is not admitted publishes in every state,
	// draining included, so placement skips it whatever its state shows
	// (R8 L5). publicLoadComponents drops it.
	executionAdmissionClosedComponent = "execution_admission_closed"
)

type controllerInstanceStore interface {
	UpsertControllerInstanceContext(ctx context.Context, record storage.ControllerInstanceRecord, ttl time.Duration) (storage.ControllerInstanceRecord, error)
	ListLiveControllerInstancesContext(ctx context.Context) ([]storage.ControllerInstanceRecord, error)
	DeleteControllerInstanceContext(ctx context.Context, id, processNonce string) error
}

type databasePoolStatsProvider interface {
	DatabasePoolStats() storage.DatabasePoolStats
}

// controllerLoadSnapshot captures one instantaneous measurement of the
// controller's runtime, database pools, load components, normalized score, and
// hysteresis state.
type controllerLoadSnapshot struct {
	GOMAXPROCS          int
	Goroutines          int
	MemoryLimitBytes    int64
	HeapInuseBytes      uint64
	HeapAllocBytes      uint64
	CPUSecondsTotal     float64
	CPUUtilizationRatio float64
	DBPool              storage.DatabasePoolStats
	ActiveMetricStreams int
	HostedSessions      int
	WebSocketClients    int
	MaxFanoutLagMs      float64
	Components          map[string]float64
	Score               float64
	Saturated           bool
	HasSlot             bool
	State               string
}

type controllerLoadInputs struct {
	HeapInuseBytes      uint64
	MemoryLimitBytes    int64
	CPUUtilizationRatio float64
	ActiveMetricStreams int
	MaxFanoutLagMs      float64
	WebSocketClients    int
	HostedSessions      int
	DBPool              storage.DatabasePoolStats
	DBWaitRatio         float64
	HasSlot             bool
}

// controllerLoadWindow is the span the CPU and database-wait ratios are
// averaged over. A raw sample between two calls can span milliseconds, so one
// burst would latch "saturated" (SO-76); over the window a short burst barely
// moves the ratio while sustained load reaches it in full.
const controllerLoadWindow = 30 * time.Second

// controllerLoadMinSampleSpacing is the least time between two samples kept
// in a window's history, which bounds it at about window/spacing entries
// however often the sampler is advanced.
const controllerLoadMinSampleSpacing = time.Second

// controllerLoadFastPathSamples is how many consecutive raw samples at or
// above the placement threshold report saturation before the window catches
// up.
const controllerLoadFastPathSamples = 2

// controllerLoadFastPathSpan is the least time those hot samples must cover
// together, so a burst of a few seconds caught by two closely spaced samples
// (extra heartbeats follow saturation) does not flap placement.
const controllerLoadFastPathSpan = 10 * time.Second

// counterSample is one reading of a cumulative counter (CPU seconds, database
// pool wait seconds) at a time.
type counterSample struct {
	at    time.Time
	value float64
}

type controllerLoadSampler struct {
	mu              sync.Mutex
	lastSampleAt    time.Time
	hasCPU          bool
	lastCPUSeconds  float64
	lastCPURatio    float64
	hasDBPool       bool
	lastDBWaitDur   time.Duration
	lastDBWaitRatio float64
	// cpuHistory and dbWaitHistory hold the counter readings of the last
	// controllerLoadWindow: the first entry is the newest reading at least a
	// window old (or the first reading, early on), the ratio's baseline.
	cpuHistory    []counterSample
	dbWaitHistory []counterSample
	saturated     bool
	// rawHotSamples counts consecutive raw samples at or above the placement
	// threshold (the fast path); rawHotSince is where the first of them began.
	rawHotSamples int
	rawHotSince   time.Time
	// latest is the snapshot of the last advance, read without advancing
	// (latestControllerLoad).
	latest         controllerLoadSnapshot
	hasLatest      bool
	now            func() time.Time
	readCPUSeconds func() (float64, bool)
}

// windowedCounterRatio is the counter's rate over the window ending at now,
// divided by scale: (value - baseline) / (max(elapsed, window) * scale). Time
// before the first reading counts as idle, so a burst right after start is
// diluted over the whole window too. A counter that went backwards reports 0.
func windowedCounterRatio(history []counterSample, now time.Time, value, scale float64) float64 {
	if len(history) == 0 || scale <= 0 {
		return 0
	}
	base := history[0]
	span := now.Sub(base.at)
	if span < controllerLoadWindow {
		span = controllerLoadWindow
	}
	delta := value - base.value
	if delta <= 0 || span <= 0 {
		return 0
	}
	return clampUnitFloat(delta / (span.Seconds() * scale))
}

// pushCounterSample records a reading at now (at most one per
// controllerLoadMinSampleSpacing) and drops readings a newer one replaces as
// the window's baseline.
func pushCounterSample(history []counterSample, now time.Time, value float64) []counterSample {
	if n := len(history); n == 0 || now.Sub(history[n-1].at) >= controllerLoadMinSampleSpacing {
		history = append(history, counterSample{at: now, value: value})
	}
	drop := 0
	for drop+1 < len(history) && now.Sub(history[drop+1].at) >= controllerLoadWindow {
		drop++
	}
	if drop > 0 {
		history = append(history[:0], history[drop:]...)
	}
	return history
}

func newControllerProcessNonce() string {
	return uuid.NewString()
}

func newControllerLoadSampler() *controllerLoadSampler {
	return &controllerLoadSampler{
		now:            time.Now,
		readCPUSeconds: readProcessCPUSeconds,
	}
}

var (
	currentProcessOnce   sync.Once
	currentProcessHandle *process.Process
)

func selfProcessHandle() *process.Process {
	currentProcessOnce.Do(func() {
		if p, err := process.NewProcess(int32(os.Getpid())); err == nil {
			currentProcessHandle = p
		}
	})
	return currentProcessHandle
}

func readProcessCPUSeconds() (cpuSeconds float64, ok bool) {
	defer func() {
		if recover() != nil {
			cpuSeconds, ok = readRuntimeBusyCPUSeconds()
		}
	}()
	if proc := selfProcessHandle(); proc != nil {
		if times, err := proc.Times(); err == nil && times != nil {
			total := times.User + times.System
			if !math.IsNaN(total) && !math.IsInf(total, 0) && total >= 0 {
				return total, true
			}
		}
	}
	return readRuntimeBusyCPUSeconds()
}

// readRuntimeBusyCPUSeconds subtracts Go scheduler and GC mark idle time from
// /cpu/classes/total:cpu-seconds so an idle process does not report ~100% CPU.
func readRuntimeBusyCPUSeconds() (float64, bool) {
	samples := []metrics.Sample{
		{Name: "/cpu/classes/total:cpu-seconds"},
		{Name: "/cpu/classes/idle:cpu-seconds"},
		{Name: "/cpu/classes/gc/mark/idle:cpu-seconds"},
	}
	metrics.Read(samples)
	if samples[0].Value.Kind() != metrics.KindFloat64 {
		return 0, false
	}
	busy := samples[0].Value.Float64()
	if samples[1].Value.Kind() == metrics.KindFloat64 {
		busy -= samples[1].Value.Float64()
	}
	if samples[2].Value.Kind() == metrics.KindFloat64 {
		busy -= samples[2].Value.Float64()
	}
	if math.IsNaN(busy) || busy < 0 {
		busy = 0
	}
	return busy, true
}

func clampUnitFloat(v float64) float64 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if math.IsInf(v, 1) || v >= 1 {
		return 1
	}
	return v
}

func computeControllerLoadComponents(in controllerLoadInputs, settings ControllerScalingSettings, fanoutBudgetMs float64) (map[string]float64, float64) {
	heapRatio := 0.0
	if in.MemoryLimitBytes > 0 {
		heapRatio = clampUnitFloat(float64(in.HeapInuseBytes) / float64(in.MemoryLimitBytes))
	}
	cpuRatio := clampUnitFloat(in.CPUUtilizationRatio)
	streamCap := max(1, settings.MaxActiveMetricStreamsPerSlot)
	streamRatio := clampUnitFloat(float64(in.ActiveMetricStreams) / float64(streamCap))
	fanoutRatio := 0.0
	if fanoutBudgetMs > 0 {
		fanoutRatio = clampUnitFloat(in.MaxFanoutLagMs / fanoutBudgetMs)
	}
	wsRatio := clampUnitFloat(float64(in.WebSocketClients) / float64(maxHubClients))
	sessionCap := max(1, settings.MaxHostedSessionsPerSlot)
	sessionRatio := clampUnitFloat(float64(in.HostedSessions) / float64(sessionCap))

	dbWaitRatio := clampUnitFloat(in.DBWaitRatio)
	if in.DBPool.PrimaryMaxOpen > 1 {
		poolUtil := clampUnitFloat(float64(in.DBPool.PrimaryInUse) / float64(in.DBPool.PrimaryMaxOpen))
		if poolUtil > dbWaitRatio {
			dbWaitRatio = poolUtil
		}
	}

	components := map[string]float64{
		"heap":              heapRatio,
		"cpu":               cpuRatio,
		"metric_streams":    streamRatio,
		"fanout_lag":        fanoutRatio,
		"websocket_clients": wsRatio,
		"sessions":          sessionRatio,
		"db_pool_wait":      dbWaitRatio,
	}
	score := 0.0
	for _, value := range components {
		if value > score {
			score = value
		}
	}
	return components, score
}

func (l *controllerLoadSampler) advance(in controllerLoadInputs, settings ControllerScalingSettings, fanoutBudgetMs float64, mem runtime.MemStats, cpuSeconds float64, cpuOK bool, now time.Time) controllerLoadSnapshot {
	l.mu.Lock()
	defer l.mu.Unlock()

	// The ratios are averages over controllerLoadWindow (SO-76), not the
	// raw change since the previous call.
	cpuRatio := l.lastCPURatio
	dbWaitRatio := l.lastDBWaitRatio
	// The raw ratios since the previous sample feed only the fast path
	// below, and only when that sample is at least
	// controllerLoadMinSampleSpacing old.
	rawOK := false
	rawFrom := l.lastSampleAt
	var rawCPU, rawDBWait float64
	if !l.lastSampleAt.IsZero() && cpuOK && l.hasCPU {
		if elapsed := now.Sub(l.lastSampleAt); elapsed >= controllerLoadMinSampleSpacing {
			rawOK = true
			procs := float64(max(1, runtime.GOMAXPROCS(0)))
			if delta := cpuSeconds - l.lastCPUSeconds; delta > 0 {
				rawCPU = clampUnitFloat(delta / (elapsed.Seconds() * procs))
			}
			if delta := in.DBPool.PrimaryWaitDuration - l.lastDBWaitDur; delta > 0 {
				rawDBWait = clampUnitFloat(delta.Seconds() / elapsed.Seconds())
			}
		}
	}
	if l.lastSampleAt.IsZero() || now.After(l.lastSampleAt) {
		if cpuOK {
			procs := max(1, runtime.GOMAXPROCS(0))
			cpuRatio = windowedCounterRatio(l.cpuHistory, now, cpuSeconds, float64(procs))
			l.cpuHistory = pushCounterSample(l.cpuHistory, now, cpuSeconds)
			l.lastCPUSeconds = cpuSeconds
			l.hasCPU = true
			l.lastCPURatio = cpuRatio
		}
		waitSeconds := in.DBPool.PrimaryWaitDuration.Seconds()
		dbWaitRatio = windowedCounterRatio(l.dbWaitHistory, now, waitSeconds, 1)
		l.dbWaitHistory = pushCounterSample(l.dbWaitHistory, now, waitSeconds)
		l.lastDBWaitDur = in.DBPool.PrimaryWaitDuration
		l.hasDBPool = true
		l.lastDBWaitRatio = dbWaitRatio
		l.lastSampleAt = now
	}

	in.CPUUtilizationRatio = cpuRatio
	in.DBWaitRatio = dbWaitRatio

	components, score := computeControllerLoadComponents(in, settings, fanoutBudgetMs)

	// Fast path: the window delays detection of sustained load by up to its
	// length, so two consecutive raw samples at or above the placement
	// threshold, covering at least controllerLoadFastPathSpan together,
	// report the raw ratios at once. One burst still never does,
	// and cooling down follows the windowed ratios (SO-76).
	if rawOK {
		rawIn := in
		rawIn.CPUUtilizationRatio = max(cpuRatio, rawCPU)
		rawIn.DBWaitRatio = max(dbWaitRatio, rawDBWait)
		rawComponents, rawScore := computeControllerLoadComponents(rawIn, settings, fanoutBudgetMs)
		if rawScore >= settings.PlacementThreshold {
			if l.rawHotSamples == 0 {
				l.rawHotSince = rawFrom
			}
			l.rawHotSamples++
		} else {
			l.rawHotSamples = 0
		}
		if l.rawHotSamples >= controllerLoadFastPathSamples && now.Sub(l.rawHotSince) >= controllerLoadFastPathSpan && rawScore > score {
			in = rawIn
			components, score = rawComponents, rawScore
		}
	}

	releaseAt := settings.PlacementThreshold - settings.ReleaseHysteresis
	if releaseAt < 0 {
		releaseAt = 0
	}
	if !l.saturated && score >= settings.PlacementThreshold {
		l.saturated = true
	} else if l.saturated && score <= releaseAt {
		l.saturated = false
	}

	state := "standby"
	if in.HasSlot {
		if l.saturated {
			state = "saturated"
		} else {
			state = "accepting"
		}
	}

	snap := controllerLoadSnapshot{
		GOMAXPROCS:          runtime.GOMAXPROCS(0),
		Goroutines:          runtime.NumGoroutine(),
		MemoryLimitBytes:    in.MemoryLimitBytes,
		HeapInuseBytes:      mem.HeapInuse,
		HeapAllocBytes:      mem.HeapAlloc,
		CPUSecondsTotal:     cpuSeconds,
		CPUUtilizationRatio: in.CPUUtilizationRatio,
		DBPool:              in.DBPool,
		ActiveMetricStreams: in.ActiveMetricStreams,
		HostedSessions:      in.HostedSessions,
		WebSocketClients:    in.WebSocketClients,
		MaxFanoutLagMs:      in.MaxFanoutLagMs,
		Components:          components,
		Score:               score,
		Saturated:           l.saturated,
		HasSlot:             in.HasSlot,
		State:               state,
	}
	l.latest = snap
	l.hasLatest = true
	return snap
}

// latestSnapshot returns the snapshot of the last advance, without
// advancing.
func (l *controllerLoadSampler) latestSnapshot() (controllerLoadSnapshot, bool) {
	if l == nil {
		return controllerLoadSnapshot{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.latest, l.hasLatest
}

func (s *Server) hostedSessionCount() int {
	if s == nil {
		return 0
	}
	total := 0
	if s.scriptDebug != nil {
		total += s.scriptDebug.ActiveSessionCount()
	}
	if s.browserReplay != nil {
		total += s.browserReplay.ActiveSessionCount()
	}
	if s.browserRecording != nil {
		total += s.browserRecording.ActiveSessionCount()
	}
	if s.recorder != nil {
		total += s.recorder.ActiveSessionCount()
	}
	return total
}

func (s *Server) databasePoolStats() storage.DatabasePoolStats {
	if s == nil || s.store == nil {
		return storage.DatabasePoolStats{}
	}
	if provider, ok := s.store.(databasePoolStatsProvider); ok {
		return provider.DatabasePoolStats()
	}
	return storage.DatabasePoolStats{}
}

func (l *controllerLoadSampler) isSaturated() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	sat := l.saturated
	l.mu.Unlock()
	return sat
}

func (s *Server) isControllerLoadSaturated() bool {
	return s != nil && s.controllerLoad != nil && s.controllerLoad.isSaturated()
}

func (s *Server) sampleControllerLoad() controllerLoadSnapshot {
	return s.sampleControllerLoadWith(s.controllerLoad)
}

// latestControllerLoad is the heartbeat sampler's last snapshot, read
// without advancing it: only the heartbeat advances the sampler that drives
// saturation (SO-76). Before the first heartbeat it samples once.
func (s *Server) latestControllerLoad() controllerLoadSnapshot {
	if s != nil {
		if snap, ok := s.controllerLoad.latestSnapshot(); ok {
			return snap
		}
	}
	return s.sampleControllerLoad()
}

func (s *Server) sampleControllerLoadForMetrics() controllerLoadSnapshot {
	return s.sampleControllerLoadWith(s.metricsControllerLoad)
}

func (s *Server) sampleControllerLoadWith(sampler *controllerLoadSampler) controllerLoadSnapshot {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	if sampler == nil {
		sampler = newControllerLoadSampler()
	}
	nowFn := sampler.now
	if nowFn == nil {
		nowFn = time.Now
	}
	cpuFn := sampler.readCPUSeconds
	if cpuFn == nil {
		cpuFn = readProcessCPUSeconds
	}
	cpuSeconds, cpuOK := cpuFn()

	settings := defaultSystemSettings(10)
	if s.runner != nil {
		settings = s.runner.GetSystemSettings()
	}
	scaling := settings.ControllerScaling
	if scaling == (ControllerScalingSettings{}) {
		scaling = defaultControllerScalingSettings()
	}
	fanoutBudgetMs := defaultTelemetryControllerFanoutBudgetMs
	if settings.Thresholds.MaxTelemetryControllerFanoutMs != nil && *settings.Thresholds.MaxTelemetryControllerFanoutMs > 0 {
		fanoutBudgetMs = *settings.Thresholds.MaxTelemetryControllerFanoutMs
	}

	maxFanoutLagMs := 0.0
	activeStreams := 0
	if s.runner != nil {
		activeStreams = s.runner.activeMetricStreamCount()
		for _, snap := range s.runner.liveMetricsSnapshot() {
			if snap.metrics != nil && snap.metrics.Telemetry != nil {
				lag := snap.metrics.Telemetry.ControllerFanoutLagMs
				if snap.distributed {
					if lag > distributedFanoutGateCadenceMs {
						lag -= distributedFanoutGateCadenceMs
					} else {
						lag = 0
					}
				}
				if lag > maxFanoutLagMs {
					maxFanoutLagMs = lag
				}
			}
		}
	}

	wsClients := 0
	if s.hub != nil {
		wsClients = s.hub.ClientCount()
	}

	hasSlot := !s.haExecution || s.leadership == nil || s.leadership.IsLeader()

	return sampler.advance(controllerLoadInputs{
		HeapInuseBytes:      mem.HeapInuse,
		MemoryLimitBytes:    runtimetuning.EffectiveMemoryLimitBytes(),
		ActiveMetricStreams: activeStreams,
		MaxFanoutLagMs:      maxFanoutLagMs,
		WebSocketClients:    wsClients,
		HostedSessions:      s.hostedSessionCount(),
		DBPool:              s.databasePoolStats(),
		HasSlot:             hasSlot,
	}, scaling, fanoutBudgetMs, mem, cpuSeconds, cpuOK, nowFn())
}

func (s *Server) controllerInternalAddress() string {
	if s == nil {
		return strings.TrimSpace(os.Getenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR"))
	}
	addr := strings.TrimSpace(s.BoundAddr())
	if s.peerListenerEnabled() {
		// Peers reach this controller on its dedicated peer listener (SO-67).
		addr = strings.TrimSpace(s.PeerBoundAddr())
	}
	advertised, loopbackRefused := controllerAdvertisedAddress(addr, s.scaleOutEnabled, os.Getenv, s.interfaceAddrs)
	if loopbackRefused {
		slog.Warn("controller internal address has no non-loopback interface in Kubernetes scale-out mode; refusing 127.0.0.1 peer advertisement", "controller_id", s.controllerID, "bound_addr", addr)
	}
	return advertised
}

// ControllerAdvertisedAddress returns the address a controller listening on
// listenAddr advertises to its peers, as controllerInternalAddress derives it
// from the bound address. The startup certificate check uses it so that it
// verifies the host peers dial.
func ControllerAdvertisedAddress(listenAddr string, scaleOutEnabled bool, getenv func(string) string) string {
	advertised, _ := controllerAdvertisedAddress(listenAddr, scaleOutEnabled, getenv, nil)
	return advertised
}

// controllerAdvertisedAddress is APEXLOAD_CONTROLLER_INTERNAL_ADDR when set,
// else listenAddr with an empty or unspecified host replaced by
// APEXLOAD_POD_IP / POD_IP, then the first non-loopback interface address,
// then 127.0.0.1. In Kubernetes scale-out it returns "" and true instead of a
// loopback address.
func controllerAdvertisedAddress(listenAddr string, scaleOutEnabled bool, getenv func(string) string, interfaceAddrs func() ([]net.Addr, error)) (string, bool) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if configured := strings.TrimSpace(getenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR")); configured != "" {
		return configured, false
	}
	addr := strings.TrimSpace(listenAddr)
	if addr == "" {
		return "", false
	}
	if host, port, err := net.SplitHostPort(addr); err == nil && port != "" {
		ip := net.ParseIP(host)
		if host == "" || (ip != nil && ip.IsUnspecified()) {
			for _, envKey := range []string{"APEXLOAD_POD_IP", "POD_IP"} {
				if podIP := strings.TrimSpace(getenv(envKey)); podIP != "" {
					return net.JoinHostPort(podIP, port), false
				}
			}
			inKubernetesScaleOut := scaleOutEnabled && strings.TrimSpace(getenv("APEXLOAD_K8S_NAMESPACE")) != ""
			if nonLoopback := firstNonLoopbackUnicastIP(interfaceAddrs); nonLoopback != "" {
				return net.JoinHostPort(nonLoopback, port), false
			}
			if inKubernetesScaleOut {
				return "", true
			}
			return net.JoinHostPort("127.0.0.1", port), false
		}
	}
	return addr, false
}

// firstNonLoopbackUnicastIP returns the first usable unicast address that
// interfaceAddrs lists (net.InterfaceAddrs when nil), preferring IPv4.
func firstNonLoopbackUnicastIP(interfaceAddrs func() ([]net.Addr, error)) string {
	if interfaceAddrs == nil {
		interfaceAddrs = net.InterfaceAddrs
	}
	addrs, err := interfaceAddrs()
	if err != nil {
		return ""
	}
	var v6Fallback string
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok || ipNet == nil {
			continue
		}
		ip := ipNet.IP
		if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
			continue
		}
		if v4 := ip.To4(); v4 != nil {
			return v4.String()
		}
		if v6Fallback == "" {
			v6Fallback = ip.String()
		}
	}
	return v6Fallback
}

func (s *Server) controllerWrappingKeyStatus() string {
	if s == nil {
		return "unconfigured"
	}
	unreachable := s.wrappingKey.unreachableError()
	if s.wrappingKey.configError() != nil ||
		s.wrappingKey.mismatchError() != nil ||
		s.wrappingKey.leadingRefusal() != nil ||
		errors.Is(unreachable, keywrap.ErrKeyServiceRefused) {
		return "refused"
	}
	status := s.wrappingKey.checkStatus()
	if status.walking {
		return "checking"
	}
	if status.unverified {
		return "unverified"
	}
	if unreachable != nil {
		return "unreachable"
	}
	if keywrap.WrappingKeyConfigured() || s.brunoArtifactWrapper != nil || (s.runner != nil && s.runner.continuityKeyWrapper != nil) {
		if s.haExecution && s.leadership != nil && !s.wrappingKey.isVerified() {
			return "checking"
		}
		return "healthy"
	}
	return "unconfigured"
}

// ControllerID returns this server's controller instance identifier.
func (s *Server) ControllerID() string {
	if s == nil {
		return ""
	}
	return s.controllerID
}

// withFanoutHealthComponents adds the live-event fan-out health to the
// registry row every controller can read (SO-17): fanout_publish_failing is 1
// while this controller's publishes fail, so peers and the Controllers page
// see that its events are not reaching them; fanout_subscribed is 0 while it
// cannot receive theirs.
func (s *Server) withFanoutHealthComponents(components map[string]float64) map[string]float64 {
	if s == nil || !s.scaleOutEnabled || !s.remoteFanoutConfigured() {
		return components
	}
	out := make(map[string]float64, len(components)+2)
	for k, v := range components {
		out[k] = v
	}
	out["fanout_publish_failing"] = 0
	if s.hub != nil && s.hub.FanoutPublishFailing() {
		out["fanout_publish_failing"] = 1
	}
	out["fanout_subscribed"] = 0
	if s.fanoutSubscribed.Load() {
		out["fanout_subscribed"] = 1
	}
	return out
}

// withAdmissionClosedComponent adds executionAdmissionClosedComponent to a
// copy of components when closed.
func withAdmissionClosedComponent(components map[string]float64, closed bool) map[string]float64 {
	if !closed {
		return components
	}
	out := make(map[string]float64, len(components)+1)
	for k, v := range components {
		out[k] = v
	}
	out[executionAdmissionClosedComponent] = 1
	return out
}

func (s *Server) registerControllerInstanceOnce(ctx context.Context) error {
	if s == nil || s.store == nil {
		return nil
	}
	if s.scaleOutEnabled {
		s.refreshScaleOutStateForHeartbeat(ctx)
	}
	registry, ok := s.store.(controllerInstanceStore)
	if !ok {
		return nil
	}
	snap := s.sampleControllerLoad()
	build := buildinfo.Get()
	var slot *int
	if snap.HasSlot {
		currentSlot := 0
		if s.leadership != nil {
			currentSlot = s.leadership.slot()
		}
		if currentSlot >= 0 {
			slot = &currentSlot
		}
	}
	retiring := slot == nil && s.isRetiringController()
	admissionClosed := slot != nil && *slot >= 1 && s.leadership != nil && !s.leadership.IsAdmitted()
	if retiring {
		snap.State = "retiring"
	} else if slot != nil && *slot >= 1 && s.isSlotDrainingOrRetired(*slot) {
		// Draining takes precedence over recovering (R7): the slot is on its
		// way out either way. Placement still learns it is not admitted
		// from executionAdmissionClosedComponent (R8 L5).
		snap.State = "draining"
	} else if admissionClosed {
		// A worker slot's holder that is not admitted (acquisition recovery,
		// for example while slot 0's generator names do not resolve) refuses
		// every grant, so it must not look like placement capacity (R6 M1).
		// Slot 0, and every controller with scale-out off, keeps its state.
		snap.State = controllerStateRecovering
	}
	s.reconcileRetiringPodDeletionCost(ctx, retiring)
	_, err := registry.UpsertControllerInstanceContext(ctx, storage.ControllerInstanceRecord{
		ID:                s.controllerID,
		ProcessNonce:      s.processNonce,
		InternalAddr:      s.controllerInternalAddress(),
		BuildVersion:      build.Version,
		BuildCommit:       build.Commit,
		ExecutionSlot:     slot,
		State:             snap.State,
		WrappingKeyStatus: s.controllerWrappingKeyStatus(),
		LoadScoreMilli:    int64(math.Round(snap.Score * 1000)),
		LoadComponents:    withAdmissionClosedComponent(s.heartbeatLoadComponents(s.withFanoutHealthComponents(snap.Components)), admissionClosed),
	}, controllerInstanceTTL)
	if s.scaleOutEnabled && err == nil {
		s.maybeReleaseRetiredWorkerSlot()
	}
	return err
}

// refreshScaleOutStateForHeartbeat refreshes the cached scale state with one
// bounded read before the registry upsert. It skips the multi-statement
// highest-active-slot scan, which every autoscaler tick runs (followers
// through refreshScaleOutStateCache; the primary notes the scan inside its
// tick, or rescans with a bounded deadline when the tick fails before it),
// and leaves most of the heartbeat budget to the upsert: under database pool
// saturation a slow pre-read must not make a live slot holder miss its
// heartbeat and drop out of the registry (SO-48). On failure the cached state
// stays in use.
func (s *Server) refreshScaleOutStateForHeartbeat(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	reader, ok := s.store.(controllerScaleStateReader)
	if !ok {
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, controllerHeartbeatStateReadTimeout)
	defer cancel()
	state, err := reader.GetControllerScaleStateContext(readCtx)
	if err != nil {
		return
	}
	s.setCachedScaleOutStateIfNewer(state)
}

func (s *Server) triggerControllerInstanceHeartbeat() {
	if s == nil {
		return
	}
	s.controllerHeartbeatMu.Lock()
	wake := s.controllerHeartbeatWake
	s.controllerHeartbeatMu.Unlock()
	if wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}

func (s *Server) startControllerInstanceHeartbeat(parent context.Context) {
	if s == nil || (!s.haExecution && !s.scaleOutEnabled) || s.store == nil {
		return
	}
	if _, ok := s.store.(controllerInstanceStore); !ok {
		return
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	wake := make(chan struct{}, 1)
	s.controllerHeartbeatMu.Lock()
	if s.controllerHeartbeatCancel != nil {
		s.controllerHeartbeatMu.Unlock()
		cancel()
		close(done)
		return
	}
	s.controllerHeartbeatCancel = cancel
	s.controllerHeartbeatDone = done
	s.controllerHeartbeatWake = wake
	s.controllerHeartbeatMu.Unlock()

	if !s.launchBackground(func() {
		defer close(done)
		writeOnce := func() {
			hbCtx, hbCancel := context.WithTimeout(ctx, controllerHeartbeatTimeout)
			if err := s.registerControllerInstanceOnce(hbCtx); err != nil && ctx.Err() == nil {
				slog.Warn("controller instance heartbeat failed", "controller_id", s.controllerID, "error", err)
			}
			hbCancel()
		}
		writeOnce()
		ticker := time.NewTicker(controllerHeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				writeOnce()
			case <-wake:
				writeOnce()
			}
		}
	}) {
		cancel()
		close(done)
		s.controllerHeartbeatMu.Lock()
		if s.controllerHeartbeatDone == done {
			s.controllerHeartbeatCancel = nil
			s.controllerHeartbeatDone = nil
			s.controllerHeartbeatWake = nil
		}
		s.controllerHeartbeatMu.Unlock()
	}
}

func (s *Server) stopControllerInstanceHeartbeat(ctx context.Context) {
	if s == nil {
		return
	}
	s.controllerHeartbeatMu.Lock()
	cancel := s.controllerHeartbeatCancel
	done := s.controllerHeartbeatDone
	s.controllerHeartbeatCancel = nil
	s.controllerHeartbeatDone = nil
	s.controllerHeartbeatWake = nil
	s.controllerHeartbeatMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		if ctx == nil {
			<-done
		} else {
			select {
			case <-done:
			case <-ctx.Done():
			}
		}
	}
	if registry, ok := s.store.(controllerInstanceStore); ok && s.controllerID != "" && s.processNonce != "" {
		if ctx == nil {
			ctx = context.Background()
		}
		delCtx, delCancel := context.WithTimeout(ctx, controllerHeartbeatTimeout)
		_ = registry.DeleteControllerInstanceContext(delCtx, s.controllerID, s.processNonce)
		delCancel()
	}
}

// ControllerInstanceView is the administrator-facing projection of a live
// controller instance. ProcessNonce is deliberately omitted.
type ControllerInstanceView struct {
	ID                string             `json:"id"`
	InternalAddr      string             `json:"internal_addr"`
	BuildVersion      string             `json:"build_version"`
	BuildCommit       string             `json:"build_commit"`
	ExecutionSlot     *int               `json:"execution_slot"`
	State             string             `json:"state"`
	WrappingKeyStatus string             `json:"wrapping_key_status"`
	LoadScore         float64            `json:"load_score"`
	LoadComponents    map[string]float64 `json:"load_components,omitempty"`
	StartedAt         time.Time          `json:"started_at"`
	HeartbeatAt       time.Time          `json:"heartbeat_at"`
	ExpiresAt         time.Time          `json:"expires_at"`
}

type ControllerInstancesResponse struct {
	GeneratedAt        time.Time                 `json:"generated_at"`
	ScaleOutEnabled    bool                      `json:"scale_out_enabled"`
	AutoscalingEnabled bool                      `json:"autoscaling_enabled"`
	Controllers        []ControllerInstanceView  `json:"controllers"`
	ScaleState         *ControllerScaleStateView `json:"scale_state,omitempty"`
}

func (s *Server) handleListControllerInstances(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	var (
		records []storage.ControllerInstanceRecord
		views   []ControllerInstanceView
	)
	if registry, ok := s.store.(controllerInstanceStore); ok {
		var err error
		records, err = registry.ListLiveControllerInstancesContext(r.Context())
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "failed to load controller instances")
			return
		}
		views = make([]ControllerInstanceView, 0, len(records))
		for _, rec := range records {
			views = append(views, ControllerInstanceView{
				ID:                rec.ID,
				InternalAddr:      rec.InternalAddr,
				BuildVersion:      rec.BuildVersion,
				BuildCommit:       rec.BuildCommit,
				ExecutionSlot:     rec.ExecutionSlot,
				State:             rec.State,
				WrappingKeyStatus: rec.WrappingKeyStatus,
				LoadScore:         float64(rec.LoadScoreMilli) / 1000.0,
				LoadComponents:    publicLoadComponents(rec.LoadComponents),
				StartedAt:         rec.StartedAt,
				HeartbeatAt:       rec.HeartbeatAt,
				ExpiresAt:         rec.ExpiresAt,
			})
		}
	} else if s.haExecution || s.scaleOutEnabled {
		writeError(w, http.StatusServiceUnavailable, "controller instance registry is unavailable")
		return
	}
	if len(views) == 0 && !s.haExecution && !s.scaleOutEnabled {
		snap := s.sampleControllerLoad()
		build := buildinfo.Get()
		slot := 0
		startedAt := s.controllerStartedAt
		if startedAt.IsZero() {
			startedAt = now
		}
		views = append(views, ControllerInstanceView{
			ID:                s.controllerID,
			InternalAddr:      s.controllerInternalAddress(),
			BuildVersion:      build.Version,
			BuildCommit:       build.Commit,
			ExecutionSlot:     &slot,
			State:             snap.State,
			WrappingKeyStatus: s.controllerWrappingKeyStatus(),
			LoadScore:         snap.Score,
			LoadComponents:    snap.Components,
			StartedAt:         startedAt,
			HeartbeatAt:       now,
			ExpiresAt:         now.Add(controllerInstanceTTL),
		})
	}
	resp := ControllerInstancesResponse{
		GeneratedAt:        now,
		ScaleOutEnabled:    s.scaleOutEnabled,
		AutoscalingEnabled: s.scaleOutAutoscaling,
		Controllers:        views,
	}
	if s.scaleOutEnabled {
		resp.ScaleState = s.currentControllerScaleStateView(r.Context(), records)
	}
	writeJSON(w, http.StatusOK, resp)
}
