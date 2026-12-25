package appium

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// FeatureDeviceMetricsV1 is the runtime feature of the device metrics
// sampler: a script that sets config.appium.metrics needs a generator that
// honours it.
const FeatureDeviceMetricsV1 = "device_metrics_v1"

const (
	// DefaultMetricsInterval is config.appium.metrics.interval_ms when the
	// script sets none; MinMetricsInterval is its floor.
	DefaultMetricsInterval = 5 * time.Second
	MinMetricsInterval     = time.Second
	// metricsRoundBudget is the most one sample round may spend on its
	// commands: a round over it drops its slowest optional source for the
	// rest of the session.
	metricsRoundBudget = 500 * time.Millisecond
	// metricsRoundCap bounds a whole round (the probe at session open
	// included), so a hung hub holds the next step up by at most this.
	metricsRoundCap = 5 * time.Second
	// maxSourceFailures is how many samples in a row a source may fail
	// before it is marked unavailable and not tried again.
	maxSourceFailures = 3
	// maxPendingSamples bounds the samples waiting for the next step's
	// result; older ones are dropped (and counted).
	maxPendingSamples = protocol.MaxCarriedDeviceSamples
	// maxReasonLength bounds an unavailable reason.
	maxReasonLength = 240
)

// metricsConfig is the script's config.appium.metrics.
type metricsConfig struct {
	enabled  bool
	interval time.Duration
}

// parseMetricsConfig resolves the defaults: on for any provider but
// generic (a lab device the run owns), off for generic unless the script
// turns it on; every 5 s, never more often than every second.
func parseMetricsConfig(config map[string]any, provider string) metricsConfig {
	cfg := metricsConfig{
		enabled:  !strings.EqualFold(strings.TrimSpace(provider), deviceprovider.Generic) && strings.TrimSpace(provider) != "",
		interval: configDuration(config, "appium_metrics_interval_ms", DefaultMetricsInterval),
	}
	if enabled, ok := config["appium_metrics_enabled"].(bool); ok {
		cfg.enabled = enabled
	}
	cfg.interval = max(cfg.interval, MinMetricsInterval)
	return cfg
}

// WarningDeviceSampleTimedOut marks the first step after a sample round
// (or the session's metrics probe) ran past its cap.
const WarningDeviceSampleTimedOut = protocol.WarningDeviceSampleTimedOut

// deviceSampler samples the app and device between steps. Its state is
// guarded by Appium.busy, which a step, an iteration start, a renewal and a
// sample round each hold; only skipped, owedTick and canSample are touched
// without it.
//
// A session's sources are found by a probe when it opens (findSources).
// Each source the probe asks either works (kept for its metrics), fails or
// hangs (rejected: never asked again in that session), or is not asked in
// time (its metrics wait in reprobe for a later round). A round reads the
// kept sources, then re-probes. A kept source that fails or hangs
// repeatedly is given up on (giveUp): rejected too, and its metrics that
// have a later source go to reprobe. A command given up on at the round cap
// stalls sampling until a step's command has been answered.
type deviceSampler struct {
	interval time.Duration
	budget   time.Duration
	// cap bounds one round (metricsRoundCap unless a test sets it).
	cap time.Duration
	// shell: the provider's sessions may run adb shell commands (local,
	// kobiton), so shell sources may be tried.
	shell bool
	// app is the package the per-app metrics describe; appFrom says where
	// it came from (capabilities or current_package). appCut: finding it
	// ran out of the probe's time, so app sources wait for a re-probe.
	app, appFrom string
	appCut       bool
	// appMissing: why the session has no app package, when finding it
	// failed for good.
	appMissing string
	// chosen is the source kept for each metric; unavailable says why a
	// metric has none (with the source it lost, if any).
	chosen      map[string]*sourceState
	unavailable map[string]deviceprovider.MetricSource
	// rejected: sources this session's probes asked that failed or hung,
	// and kept sources given up on, with why.
	rejected map[string]string
	// reprobe lists metrics whose sources were not asked in time, or whose
	// kept source was given up on while a later one may still work.
	reprobe []string
	// changed: the record's view (sources, app) changed since the session
	// record last took it.
	changed bool
	// counters are the running totals of counter metrics (network bytes) at
	// the previous sample, by metric and source (counterKey), for the
	// deltas: a source that takes a metric over mid-session starts its own
	// baseline.
	counters map[counterKey]float64
	// lastRound is when the session's latest round (the probe included)
	// started, and prevRound the one before it: a sample's IntervalMs runs
	// from the previous round.
	lastRound, prevRound time.Time
	// readIn is, by source, the start of the round in which it last
	// answered. A counter's delta or a resetting source's figures cover the
	// sample's interval only when the source also answered in the previous
	// round (see sampleRound).
	readIn  map[string]time.Time
	pending []protocol.DeviceSample
	dropped int
	count   int
	// stepped is set once the virtual user ran a step.
	stepped bool
	// skipped counts the ticks that got no round: a tick whose owed round
	// was never taken (another tick found the session held before it was,
	// or the session was free at the next tick), or one while sampling was
	// stalled.
	skipped atomic.Int64
	// owedTick is when the latest tick that found the session held (a step,
	// an iteration start or a renewal had it) came, as a mark (tickMark:
	// nanoseconds since epoch on the monotonic clock; 0: none owed). Such a
	// tick takes no round; the next step or iteration start takes one for
	// it (takeOwedRound). At most one round is owed: a tick that finds one
	// already owed counts the earlier tick as skipped. A tick on a free
	// session less than half an interval after a round began (one taken
	// late at a step's start) is owed too.
	owedTick atomic.Int64
	// epoch is the sampler's start: owed tick marks count from it, so they
	// compare on the monotonic clock and a wall-clock step changes nothing.
	epoch time.Time
	// canSample: a round could read something now (not halted, a session
	// open, a source kept or waiting for a re-probe). A tick that finds the
	// session held owes nothing while it is false, as a tick on a free
	// session then takes no round. Kept by noteCanSample.
	canSample atomic.Bool
	// lastTick is the tick the latest round served: its own tick, the owed
	// tick it was taken for, or, for the probe, its start. An owed tick
	// less than half an interval after it is covered by that round. Rounds
	// follow the ticks, not each other, so a round taken late at a step's
	// start does not push the next one later.
	lastTick time.Time
	// stalled: a command a round (or the probe) gave up on may still hold
	// the server. No round runs until a step's command has been answered,
	// and that step carries WarningDeviceSampleTimedOut.
	stalled bool
	// overRounds counts the rounds in a row that ran over the budget.
	overRounds int
	// reportedSkipped is the skipped count a result last carried.
	reportedSkipped int64
	// halted: a panic stopped sampling for good (see halt).
	halted bool
	// stop ends the sampling loop; done closes when it has ended.
	stop context.CancelFunc
	done chan struct{}
}

// sourceState is one kept source's standing in the current session.
type sourceState struct {
	source   *metricSource
	failures int
	// disabled is why the source is no longer tried (failed repeatedly, ran
	// past the round cap, or dropped over the round budget).
	disabled string
	// budgetNote: its commands alone take longer than the round budget.
	budgetNote string
	// noProcess counts samples in a row without the app's process, and
	// seen samples in a row with it since processNote was set.
	noProcess, seen int
	processNote     string
	// rest is how many more rounds skip the source (see absenceRest).
	rest int
}

// absenceRest is how many rounds a source whose "app not running" answer
// is slow (slowAbsence) is skipped after giving it, so an app that is down
// or idle does not hold the session for a second every round; it is asked
// again within absenceRest+1 rounds of coming back.
const absenceRest = 2

func newDeviceSampler(cfg metricsConfig, provider string) *deviceSampler {
	return &deviceSampler{
		interval: cfg.interval,
		budget:   metricsRoundBudget,
		shell:    allowsShell(provider),
		epoch:    time.Now(),
	}
}

// tickMark is a tick's owedTick mark: nanoseconds since the sampler's epoch
// on the monotonic clock, never 0 (no tick owed).
func (s *deviceSampler) tickMark(tick time.Time) int64 {
	if mark := int64(tick.Sub(s.epoch)); mark != 0 {
		return mark
	}
	return 1
}

// tickAt is the tick an owedTick mark stands for, with its monotonic
// reading.
func (s *deviceSampler) tickAt(mark int64) time.Time {
	return s.epoch.Add(time.Duration(mark))
}

// startSampler starts the sampling loop: each tick takes a sample round if
// no step holds the session. Otherwise the round is owed, never queued: the
// next step (or iteration) start takes it before its clock starts
// (takeOwedRound). So an observer whose steps run back to back is still
// sampled once per tick, on average once per interval, and no round ever
// runs inside a step. No two rounds start less than half an interval apart.
func (a *Appium) startSampler() {
	s := a.sampler
	if s == nil || s.stop != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.stop = cancel
	s.done = make(chan struct{})
	go func() {
		defer close(s.done)
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			var tick time.Time
			select {
			case <-ctx.Done():
				return
			case tick = <-ticker.C:
			}
			if !a.busy.TryLock() {
				if !s.canSample.Load() {
					// No round could read anything: nothing is owed.
					continue
				}
				// Owed to the next step's start. Only one round is owed: an
				// earlier tick still owed gets none.
				if s.owedTick.Swap(s.tickMark(tick)) != 0 {
					s.skipped.Add(1)
				}
				continue
			}
			ok := a.freeTick(ctx, tick)
			a.busy.Unlock()
			if !ok {
				return
			}
		}
	}()
}

// freeTick handles a tick that found the session free; the caller holds
// it. An earlier tick still owed got no round of its own and is skipped
// (unless the latest round covers it). The tick takes its round now,
// unless a round began less than half an interval ago (one taken late for
// the previous tick, at a step's start): then its round is owed to a later
// step, as a held tick's is. It reports false when a panic stopped sampling.
func (a *Appium) freeTick(ctx context.Context, tick time.Time) bool {
	s := a.sampler
	possible := a.samplingPossible()
	if owed := s.owedTick.Swap(0); owed != 0 && possible && !s.covers(s.tickAt(owed)) {
		s.skipped.Add(1)
	}
	if !s.lastRound.IsZero() && tick.Sub(s.lastRound) < s.interval/2 {
		if possible {
			s.owedTick.Store(s.tickMark(tick))
		}
		return true
	}
	s.lastTick = tick
	return a.safeRound(ctx)
}

// covers reports whether the latest round covers a tick: the tick came less
// than half an interval after the tick that round served (or the probe).
func (s *deviceSampler) covers(tick time.Time) bool {
	return !s.lastTick.IsZero() && tick.Sub(s.lastTick) < s.interval/2
}

// samplingPossible reports whether a round could read anything now; the
// caller holds the session.
func (a *Appium) samplingPossible() bool {
	s := a.sampler
	return s != nil && !s.halted && a.session != "" && a.driver != nil && (len(s.chosen) > 0 || len(s.reprobe) > 0)
}

// noteCanSample publishes samplingPossible for the sampling loop, which
// reads it without the session; the caller holds the session.
func (a *Appium) noteCanSample() {
	if a.sampler != nil {
		a.sampler.canSample.Store(a.samplingPossible())
	}
}

// safeRound takes one round; the caller holds the session. A panic in a
// source or parser stops sampling for the virtual user, says why in the
// record, and never takes the generator down.
func (a *Appium) safeRound(ctx context.Context) (ok bool) {
	defer a.noteCanSample()
	defer func() {
		if recovered := recover(); recovered != nil {
			a.sampler.halt(fmt.Sprintf("the sampler stopped: %v", recovered))
			ok = false
		}
	}()
	a.sampleRound(ctx)
	return true
}

// takeOwedRound takes the round a tick owed because a step held the
// session, at the start of the next step or iteration; the caller holds the
// session, so no command of a step is in flight. It returns how long the
// round took (0: none taken). The round runs even if ctx is cancelled
// while it does (the round cap still bounds it), so a stopping run never
// abandons a command mid-round; a ctx already done takes none and leaves
// the round owed. The round is the owed tick's: an owed tick less than half
// an interval after the tick the latest round served (or the probe) is
// covered by that round and takes none. A round less than half an interval
// after the latest one began waits for a later step (it stays owed). None
// is taken once sampling has halted, with no session or nothing to read, or
// while sampling is stalled (the owed tick is then skipped, as is a tick
// that finds the session free while stalled).
func (a *Appium) takeOwedRound(ctx context.Context) time.Duration {
	s := a.sampler
	if s == nil {
		return 0
	}
	// Only the steps take owed rounds: from here a full buffer loses samples.
	defer func() { s.stepped = true }()
	for {
		owed := s.owedTick.Load()
		if owed == 0 || ctx.Err() != nil {
			return 0
		}
		tick := s.tickAt(owed)
		possible, covered := a.samplingPossible(), s.covers(tick)
		if possible && !s.stalled && !covered && !s.lastRound.IsZero() && time.Since(s.lastRound) < s.interval/2 {
			return 0
		}
		if !s.owedTick.CompareAndSwap(owed, 0) {
			// A later tick took its place (and counted this one skipped).
			continue
		}
		switch {
		case !possible || covered:
			return 0
		case s.stalled:
			s.skipped.Add(1)
			return 0
		}
		s.lastTick = tick
		started := time.Now()
		a.safeRound(context.WithoutCancel(ctx))
		return time.Since(started)
	}
}

// halt marks every metric unavailable for the rest of the virtual user's
// run: sampling has stopped.
func (s *deviceSampler) halt(reason string) {
	if s.unavailable == nil {
		s.unavailable = map[string]deviceprovider.MetricSource{}
	}
	for _, metric := range protocol.DeviceMetricNames {
		entry := deviceprovider.MetricSource{Unavailable: boundReason(reason)}
		if state := s.chosen[metric]; state != nil {
			entry.Source, entry.Scope = state.source.id, state.source.scopeOf(metric)
		}
		s.unavailable[metric] = entry
	}
	s.chosen = map[string]*sourceState{}
	s.reprobe = nil
	s.halted = true
	s.changed = true
	s.canSample.Store(false)
}

// stopSampler ends the sampling loop and waits for a round in flight.
func (a *Appium) stopSampler() {
	s := a.sampler
	if s == nil || s.stop == nil {
		return
	}
	s.stop()
	<-s.done
	s.stop = nil
	s.done = nil
}

// lockSession takes the session for a step, waiting for a sample round in
// flight; it returns how long it waited. The step then takes any round owed
// (takeOwedRound) before its clock starts.
func (a *Appium) lockSession() time.Duration {
	if a.busy.TryLock() {
		return 0
	}
	started := time.Now()
	a.busy.Lock()
	return time.Since(started)
}

// candidates lists the sources to try for a metric, in order.
func (s *deviceSampler) candidates(metric string, platform string, provider deviceprovider.Provider) []*metricSource {
	var out []*metricSource
	if reader, ok := provider.(deviceprovider.MetricsReader); ok {
		out = append(out, providerSource(reader))
	}
	if strings.EqualFold(platform, "ios") {
		return append(out, iosSources[metric]...)
	}
	return append(out, androidSources[metric]...)
}

// giveUp disables a kept source that failed or hung repeatedly: it is not
// asked again in this session, and each metric it served that has a later
// source this session may still try (app memory by pid when Appium's by
// package name stops parsing or hangs) is probed again after the round's
// reads, or after a stall clears.
func (a *Appium) giveUp(state *sourceState) {
	s := a.sampler
	lost := s.metricsOf(state)
	s.disable(state)
	s.rejected[state.source.id] = state.disabled
	for _, metric := range lost {
		if a.hasLaterSource(metric, state.source) && !slices.Contains(s.reprobe, metric) {
			s.reprobe = append(s.reprobe, metric)
		}
	}
}

// hasLaterSource reports whether metric has a source after failed in its
// list that this session may still try: not rejected, and not a shell
// source with a provider that is not asked for adb shell.
func (a *Appium) hasLaterSource(metric string, failed *metricSource) bool {
	s := a.sampler
	later := false
	for _, source := range s.candidates(metric, a.platform(), a.provider) {
		if source.id == failed.id {
			later = true
			continue
		}
		if !later {
			continue
		}
		if _, rejected := s.rejected[source.id]; rejected || source.shell && !s.shell {
			continue
		}
		return true
	}
	return false
}

// probeOutcome is what one source answered during the probe.
type probeOutcome struct {
	values map[string]float64
	err    error
	cost   time.Duration
	// unsent: the source was not asked in time, or was cut short because
	// sources before it used the time; it is asked again later.
	unsent bool
}

// errProbeOutOfTime is the reason of a source not asked in time.
var errProbeOutOfTime = errors.New("not probed: the probe ran out of time; tried again after the next step")

// probeMetrics tries each metric's sources once, in order, and keeps the
// first that works; the record says which, or why none did. The probe's
// answers are the session's first sample, but for the frame statistics,
// which its read only resets (see metricSource.resets).
func (a *Appium) probeMetrics(ctx context.Context, record *deviceprovider.SessionRecord) {
	s := a.sampler
	if s == nil {
		return
	}
	if !s.halted {
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					s.halt(fmt.Sprintf("the sampler stopped: %v", recovered))
				}
			}()
			a.probeSources(ctx)
		}()
	}
	s.changed = false
	record.AppPackage, record.AppPackageFrom = s.app, s.appFrom
	record.MetricSources = s.metricSources()
	a.noteCanSample()
}

// probeSources finds each metric's source for a new session. A new session
// (a renewal) may be another device: everything about its sources starts
// over. Samples not yet carried by a step, and the counts, are the virtual
// user's and stay.
func (a *Appium) probeSources(ctx context.Context) {
	s := a.sampler
	s.chosen = map[string]*sourceState{}
	s.unavailable = map[string]deviceprovider.MetricSource{}
	s.rejected = map[string]string{}
	s.counters = map[counterKey]float64{}
	s.readIn = map[string]time.Time{}
	s.reprobe, s.stalled = nil, false
	s.overRounds = 0
	// The probe is a round: it settles a round a tick owed before it.
	s.owedTick.Store(0)
	ctx, cancel := context.WithTimeout(ctx, s.roundCap())
	defer cancel()
	platform := a.platform()
	a.findApp(ctx, platform)
	sample := protocol.DeviceSample{At: time.Now(), Values: map[string]float64{}, Sources: map[string]string{}}
	// The session's first round: the next one's interval runs from here,
	// and it covers the ticks of the next half interval.
	s.lastRound, s.prevRound = sample.At, time.Time{}
	s.lastTick = sample.At
	for _, cost := range a.findSources(ctx, platform, protocol.DeviceMetricNames, &sample) {
		sample.RoundMs += milliseconds(cost)
	}
	// A probe is not judged against the budget: its first commands are
	// the session's coldest. A sample with no values is not kept.
	if len(sample.Values) > 0 {
		s.keep(sample)
	}
}

// findApp resolves the app the per-app metrics describe.
// Like a probed source, getCurrentPackage that ran past the deadline is
// blamed only if it used at least half of it itself: then the session has
// no app package (appMissing says why) and it is not asked again;
// otherwise app sources wait for a re-probe (appCut).
func (a *Appium) findApp(ctx context.Context, platform string) {
	s := a.sampler
	started := time.Now()
	s.app, s.appFrom = a.resolveApp(ctx, platform)
	s.appCut, s.appMissing = false, ""
	if s.app != "" || ctx.Err() == nil {
		return
	}
	// getCurrentPackage was given up on: the server may still be on it.
	s.stalled = true
	if time.Since(started) >= s.roundCap()/2 {
		s.appMissing = fmt.Sprintf("no app package: mobile: getCurrentPackage did not answer within the %d ms a probe may take (set appium:appPackage)", s.roundCap().Milliseconds())
		return
	}
	s.appCut = true
}

// findSources tries the sources of the given metrics, in order, and keeps
// each metric's first that works; its answers go into sample. It returns
// the cost of each source it asked and kept.
func (a *Appium) findSources(ctx context.Context, platform string, metrics []string, sample *protocol.DeviceSample) map[*sourceState]time.Duration {
	s := a.sampler
	kept := map[string]*sourceState{}
	for _, state := range s.chosen {
		kept[state.source.id] = state
	}
	tried := map[string]probeOutcome{}
	costs := map[*sourceState]time.Duration{}
	for _, metric := range metrics {
		var reasons []string
		unprobed := false
		// fallback is the first source that found no app row where that
		// may only mean the app was idle: a later source that answers
		// settles the metric, and the fallback is kept only if none does.
		var fallback *metricSource
		choose := func(source *metricSource, outcome probeOutcome) {
			state := kept[source.id]
			if state == nil {
				state = &sourceState{source: source}
				kept[source.id] = state
				costs[state] = outcome.cost
				s.noteProcess(state, outcome.err)
			}
			if value, ok := outcome.values[metric]; ok {
				s.record(sample, metric, source.id, value, false)
			}
			s.chosen[metric] = state
		}
		for _, source := range s.candidates(metric, platform, a.provider) {
			if state := kept[source.id]; state != nil && state.disabled == "" {
				// Already kept for another metric: its answer, if it was
				// asked just now, holds this metric too.
				if value, ok := tried[source.id].values[metric]; ok {
					s.record(sample, metric, source.id, value, false)
				}
				s.chosen[metric] = state
				break
			}
			if source.shell && !s.shell {
				reasons = append(reasons, source.id+": this device provider is not asked for adb shell")
				continue
			}
			if reason, ok := s.rejected[source.id]; ok {
				reasons = append(reasons, source.id+": "+reason)
				continue
			}
			if source.needsApp && s.app == "" {
				switch {
				case s.appCut:
					reasons = append(reasons, source.id+": "+errProbeOutOfTime.Error())
					unprobed = true
				case s.appMissing != "":
					reasons = append(reasons, source.id+": "+s.appMissing)
				default:
					reasons = append(reasons, source.id+": no app package (set appium:appPackage, or have the app in front when the session opens)")
				}
				continue
			}
			outcome, done := tried[source.id]
			if !done {
				outcome = a.probeSource(ctx, source)
				tried[source.id] = outcome
				if !outcome.unsent && outcome.err != nil && !errors.Is(outcome.err, errNoAppProcess) {
					s.rejected[source.id] = s.failureReason(outcome.err)
				}
			}
			if outcome.unsent {
				reasons = append(reasons, source.id+": "+errProbeOutOfTime.Error())
				unprobed = true
				continue
			}
			if reason, ok := s.rejected[source.id]; ok {
				reasons = append(reasons, source.id+": "+reason)
				continue
			}
			// A source that worked supplies its metrics, though a round may
			// lack one (no frames drawn); only the provider's API may not
			// supply a metric at all.
			if _, has := outcome.values[metric]; !has && outcome.err == nil && source.partial {
				reasons = append(reasons, source.id+": answered no "+metric)
				continue
			}
			if source.vagueAbsence && errors.Is(outcome.err, errNoAppProcess) {
				if fallback == nil {
					fallback = source
				}
				reasons = append(reasons, source.id+": no row for the app")
				continue
			}
			choose(source, outcome)
			break
		}
		if s.chosen[metric] == nil && fallback != nil && !unprobed {
			choose(fallback, tried[fallback.id])
		}
		if s.chosen[metric] != nil {
			delete(s.unavailable, metric)
			continue
		}
		if unprobed {
			s.reprobe = append(s.reprobe, metric)
		}
		if len(reasons) == 0 && platform == "ios" {
			reasons = append(reasons, "APEX has no source for it on iOS (checked on a simulated iPad, never on a real one)")
		} else if len(reasons) == 0 {
			reasons = append(reasons, fmt.Sprintf("no source for %s on %s", metric, platformName(platform)))
		}
		entry := deviceprovider.MetricSource{Unavailable: boundReason(strings.Join(reasons, "; "))}
		if lost := s.unavailable[metric]; lost.Source != "" {
			// A kept source given up on this session stays named when no
			// later one took over.
			entry.Source, entry.Scope = lost.Source, lost.Scope
		}
		s.unavailable[metric] = entry
	}
	s.changed = true
	return costs
}

// probeSource asks one source during a probe. One that ran past the
// probe's deadline is blamed (rejected) only if it used at least half of
// it itself; one never sent, or cut short because others used the time,
// is unsent. Anything given up on stalls sampling.
func (a *Appium) probeSource(ctx context.Context, source *metricSource) probeOutcome {
	s := a.sampler
	if s.stalled || ctx.Err() != nil {
		return probeOutcome{unsent: true}
	}
	started := time.Now()
	values, err := source.read(ctx, a, s.app)
	cost := time.Since(started)
	if err != nil && ctx.Err() != nil {
		s.stalled = true
		if cost < s.roundCap()/2 {
			return probeOutcome{unsent: true, cost: cost}
		}
		return probeOutcome{err: context.DeadlineExceeded, cost: cost}
	}
	if err == nil {
		s.readIn[source.id] = s.lastRound
	}
	if err == nil && source.resets {
		// The first read only starts the source's figures: what it answered
		// covers an unknown span (since the app started, or since anything
		// else last reset them), so none of it is published.
		values = map[string]float64{}
	}
	return probeOutcome{values: values, err: err, cost: cost}
}

// sampleRound takes one sample: each kept source once, then the metrics
// waiting for a re-probe. The caller holds the session.
func (a *Appium) sampleRound(parent context.Context) {
	s := a.sampler
	if s == nil || s.halted || a.session == "" || a.driver == nil {
		return
	}
	if len(s.chosen) == 0 && len(s.reprobe) == 0 {
		// Nothing to read: no round, and no tick counts as skipped.
		return
	}
	if s.stalled {
		// A command given up on may still hold the server: no more
		// commands until a step's has been answered.
		s.skipped.Add(1)
		return
	}
	ctx, cancel := context.WithTimeout(parent, s.roundCap())
	defer cancel()
	sample := protocol.DeviceSample{At: time.Now(), Values: map[string]float64{}, Sources: map[string]string{}}
	if !s.lastRound.IsZero() {
		sample.IntervalMs = milliseconds(sample.At.Sub(s.lastRound))
	}
	s.lastRound, s.prevRound = sample.At, s.lastRound
	// costs are every command's time; judged leaves out the commands cut
	// short at the cap and the answers that found no app, which the budget
	// does not judge.
	costs := map[*sourceState]time.Duration{}
	judged := map[*sourceState]time.Duration{}
	// idle holds the sources that found no row for the app where that may
	// mean it is idle; processSeen: another app source found its process.
	var idle []*sourceState
	processSeen := false
	for _, state := range s.activeSources() {
		if s.stalled {
			break
		}
		if state.rest > 0 {
			state.rest--
			continue
		}
		started := time.Now()
		values, err := state.source.read(ctx, a, s.app)
		cost := time.Since(started)
		if parent.Err() != nil {
			// The run is stopping: no sample.
			return
		}
		costs[state] = cost
		if ctx.Err() != nil {
			// The round ran past its cap. Cancelling the request does not
			// stop the server, which may still be busy with it, so
			// sampling stalls. The source is blamed only if it used at
			// least half the cap itself (an optional one is dropped at
			// once, memory after maxSourceFailures such rounds); otherwise
			// the sources before it used the time, and the budget judges
			// them. The values read so far are kept.
			s.stalled = true
			if cost >= s.roundCap()/2 {
				state.failures++
				if state.source.optional || state.failures >= maxSourceFailures {
					state.disabled = fmt.Sprintf("did not answer within the %d ms a sample round may take", s.roundCap().Milliseconds())
					// Its metrics are re-probed once the stall clears.
					a.giveUp(state)
				}
			}
			continue
		}
		if !errors.Is(err, errNoAppProcess) {
			judged[state] = cost
		}
		if err != nil && isSessionGone(err) {
			// The next step finds the session gone and reports it.
			return
		}
		if err != nil && !errors.Is(err, errNoAppProcess) {
			state.failures++
			if state.failures >= maxSourceFailures {
				state.disabled = fmt.Sprintf("failed %d samples in a row: %s", state.failures, s.failureReason(err))
				a.giveUp(state)
			}
			continue
		}
		state.failures = 0
		// continuous: the source also answered in the previous round, so a
		// counter's delta and a resetting source's figures cover exactly
		// this sample's interval. Otherwise (the source was cut off, failed,
		// rested or is new) the read only starts a new span: a counter's
		// total becomes its baseline and a resetting source's figures are
		// not published.
		continuous := false
		if err == nil {
			continuous = !s.prevRound.IsZero() && s.readIn[state.source.id].Equal(s.prevRound)
			s.readIn[state.source.id] = sample.At
		}
		if errors.Is(err, errNoAppProcess) {
			if state.source.slowAbsence {
				// Appium retries before it says so (about 1.1 s on the
				// lab): not asked again for absenceRest rounds.
				state.rest = absenceRest
			}
			if state.source.vagueAbsence {
				idle = append(idle, state)
				continue
			}
		} else if state.source.scope == deviceprovider.MetricScopeApp {
			// An app source answered: the app's process is there.
			processSeen = true
		}
		s.noteProcess(state, err)
		if state.source.resets && !continuous {
			continue
		}
		for _, metric := range s.metricsOf(state) {
			if value, ok := values[metric]; ok {
				s.record(&sample, metric, state.source.id, value, continuous)
			}
		}
	}
	for _, state := range idle {
		if !processSeen {
			s.noteProcess(state, errNoAppProcess)
			continue
		}
		// The app runs but had no CPU row: it was idle.
		s.noteProcess(state, nil)
		for _, metric := range s.metricsOf(state) {
			s.record(&sample, metric, state.source.id, 0, true)
		}
	}
	reprobed := false
	if metrics := s.reprobe; len(metrics) > 0 && !s.stalled {
		// Metrics the probe ran out of time for are probed now, after the
		// kept sources have been read. A source the probe gave up on is
		// not asked again.
		s.reprobe, reprobed = nil, true
		platform := a.platform()
		if s.appCut {
			a.findApp(ctx, platform)
			for _, state := range s.chosen {
				// A note names the app it looked for.
				state.processNote, state.noProcess, state.seen = "", 0, 0
			}
			s.changed = true
		}
		maps.Copy(costs, a.findSources(ctx, platform, metrics, &sample))
		if parent.Err() != nil {
			return
		}
	}
	for _, cost := range costs {
		sample.RoundMs += milliseconds(cost)
	}
	if !reprobed {
		// A round that re-probed is not judged: its new commands are cold.
		s.enforceBudget(judged, a.hubRTT)
	}
	if len(sample.Values) > 0 {
		s.keep(sample)
	}
}

// noteProcess follows whether an app source found the app's process. After
// maxSourceFailures samples in a row without it, the record says so (the
// app is not running, or the package is wrong or runs under another
// process name); two samples in a row that find it clear that, so an app
// down for a few samples changes the record at most twice.
func (s *deviceSampler) noteProcess(state *sourceState, err error) {
	if errors.Is(err, errNoAppProcess) {
		state.seen = 0
		state.noProcess++
		if state.noProcess >= maxSourceFailures && state.processNote == "" {
			absent := "app not running"
			if state.source.vagueAbsence {
				absent = "app not running or idle"
			}
			state.processNote = fmt.Sprintf("the app's process was not found in %d samples in a row (%s, or check appium:appPackage, now %q)", maxSourceFailures, absent, s.app)
			s.changed = true
		}
		return
	}
	state.noProcess = 0
	if state.processNote == "" {
		return
	}
	if state.seen++; state.seen >= 2 {
		state.processNote, state.seen = "", 0
		s.changed = true
	}
}

// roundCap bounds a round; tests shorten it.
func (s *deviceSampler) roundCap() time.Duration {
	if s.cap > 0 {
		return s.cap
	}
	return metricsRoundCap
}

// counterKey names a counter's running total: a metric as one source
// counts it.
type counterKey struct{ metric, source string }

// record puts one value in the sample; a counter becomes its change since
// the same source's previous value (none on its first, so a source that
// takes the metric over from another only sets its baseline, none when that
// value is not from the previous round, continuous false, as its change
// would cover more than the sample's interval, and none after the total
// went down).
func (s *deviceSampler) record(sample *protocol.DeviceSample, metric, source string, value float64, continuous bool) {
	if isCounterMetric(metric) {
		key := counterKey{metric: metric, source: source}
		previous, seen := s.counters[key]
		s.counters[key] = value
		if !seen || !continuous || value < previous {
			return
		}
		value -= previous
	}
	sample.Values[metric] = value
	sample.Sources[metric] = source
}

func isCounterMetric(metric string) bool {
	return metric == protocol.DeviceMetricNetRxBytes || metric == protocol.DeviceMetricNetTxBytes
}

// keep queues a sample for the next step's result.
func (s *deviceSampler) keep(sample protocol.DeviceSample) {
	s.count++
	if len(s.pending) >= maxPendingSamples {
		s.pending = s.pending[1:]
		// Readings a long wait for the first step pushes out measured no
		// step: they are not lost samples.
		if s.stepped {
			s.dropped++
		}
	}
	s.pending = append(s.pending, sample)
}

// activeSources are the kept sources still tried, each once, in a stable
// order.
func (s *deviceSampler) activeSources() []*sourceState {
	var out []*sourceState
	for _, metric := range protocol.DeviceMetricNames {
		if state := s.chosen[metric]; state != nil && state.disabled == "" && !slices.Contains(out, state) {
			out = append(out, state)
		}
	}
	return out
}

func (s *deviceSampler) metricsOf(state *sourceState) []string {
	var out []string
	for _, metric := range protocol.DeviceMetricNames {
		if s.chosen[metric] == state {
			out = append(out, metric)
		}
	}
	return out
}

// enforceBudget judges a round against the budget. A source's time
// leaves out its declared window (top measures over a fixed one) and one
// server round trip per command it sends; a source disabled this round does not count. When the
// required sources alone are over, nothing is dropped and the required
// sources' record notes it until a round is not. Otherwise an optional
// source is dropped after maxSourceFailures over-budget rounds in a row
// (the last one's slowest goes; several slow ones are shed one at a time),
// so one slow round (a freeze, a busy host) costs nothing.
func (s *deviceSampler) enforceBudget(costs map[*sourceState]time.Duration, rtt time.Duration) {
	judge := func(state *sourceState) time.Duration {
		return max(0, costs[state]-state.source.window-time.Duration(state.source.commandCount())*rtt)
	}
	var total, required time.Duration
	var slowest *sourceState
	for state := range costs {
		if state.disabled != "" {
			continue
		}
		cost := judge(state)
		total += cost
		if !state.source.optional {
			required += cost
		} else if slowest == nil || cost > judge(slowest) {
			slowest = state
		}
	}
	over := required > s.budget
	// Every kept required source's note follows this round's judgement,
	// whether or not it was judged (resting, or no app this round).
	for _, state := range s.chosen {
		if state.source.optional {
			continue
		}
		note := ""
		if over {
			note = fmt.Sprintf("its commands alone take longer than the %d ms a sample round may spend; optional sources are kept", s.budget.Milliseconds())
		}
		if state.budgetNote != note {
			state.budgetNote = note
			s.changed = true
		}
	}
	if total <= s.budget || over || slowest == nil {
		s.overRounds = 0
		return
	}
	s.overRounds++
	if s.overRounds < maxSourceFailures {
		return
	}
	slowest.disabled = fmt.Sprintf("dropped: %d sample rounds in a row went over the %d ms budget (the last took %d ms), and this was the last one's slowest optional source (%d ms)",
		s.overRounds, s.budget.Milliseconds(), total.Milliseconds(), judge(slowest).Milliseconds())
	s.overRounds = 0
	s.disable(slowest)
}

// disable marks the metrics a source served unavailable for the rest of
// the session.
func (s *deviceSampler) disable(state *sourceState) {
	for _, metric := range s.metricsOf(state) {
		s.unavailable[metric] = deviceprovider.MetricSource{Source: state.source.id, Scope: state.source.scopeOf(metric), Unavailable: boundReason(state.disabled)}
		delete(s.chosen, metric)
	}
	s.changed = true
}

// metricSources is the record's view: each metric's source or reason.
func (s *deviceSampler) metricSources() map[string]deviceprovider.MetricSource {
	out := make(map[string]deviceprovider.MetricSource, len(protocol.DeviceMetricNames))
	maps.Copy(out, s.unavailable)
	for metric, state := range s.chosen {
		note := strings.Join(slices.DeleteFunc([]string{state.source.note, state.budgetNote}, func(text string) bool { return text == "" }), "; ")
		out[metric] = deviceprovider.MetricSource{Source: state.source.id, Scope: state.source.scopeOf(metric), Note: boundReason(note), AppNote: boundReason(state.processNote)}
	}
	return out
}

// attachDeviceSamples puts the samples taken since the last step on this
// step's result, and the record again when a source changed.
func (a *Appium) attachDeviceSamples(result *protocol.Result, waited time.Duration, answered bool) {
	s := a.sampler
	if s == nil {
		return
	}
	if s.stalled && answered {
		// The server answered this step's command, so it is free again;
		// the step's time may include what was left of the command a
		// sample round gave up on. A step that sent nothing leaves the
		// stall to the next.
		result.WarningCodes = append(result.WarningCodes, WarningDeviceSampleTimedOut)
		s.stalled = false
	}
	if s.changed {
		a.record.AppPackage, a.record.AppPackageFrom = s.app, s.appFrom
		a.record.MetricSources = s.metricSources()
		a.recordPending = true
		s.changed = false
	}
	skipped := s.skipped.Load()
	if len(s.pending) == 0 && waited <= 0 && skipped == s.reportedSkipped {
		return
	}
	s.reportedSkipped = skipped
	device := &protocol.DeviceMetrics{
		Samples:        s.pending,
		SampleCount:    s.count,
		SkippedTicks:   int(skipped),
		DroppedSamples: s.dropped,
		DeviceLabel:    a.record.DeviceLabel,
		AppPackage:     s.app,
		StepWaitMs:     milliseconds(waited),
	}
	s.pending = nil
	if result.ClientMetrics == nil {
		result.ClientMetrics = &protocol.ClientMetrics{}
	}
	result.ClientMetrics.Device = device
}

var _ protocol.DeviceSampleFlusher = (*Appium)(nil)

// FlushDeviceSamples hands over the samples taken since the last step's
// result (protocol.DeviceSampleFlusher). The engine calls it when the
// virtual user ends, before Teardown, so the samples after its last step
// reach the window's device summary instead of being dropped. It waits for
// a sample round in flight, and leaves the sampler running. The device
// session record rides along when it changed after the last step.
func (a *Appium) FlushDeviceSamples() *protocol.DeviceMetrics {
	if a.sampler == nil && a.crash == nil {
		return nil
	}
	// First, so that the look at the app below cannot hold the session while an
	// iPad records.
	a.endIPadRecording()
	a.busy.Lock()
	defer a.busy.Unlock()
	a.completeLateRecord()
	// A crash after the last step is counted, though no step names it.
	a.flushCrashes()
	// After the crash check: Appium answers one command at a time, so a slow
	// answer would hold that up.
	a.readEndThermal()
	var carrier protocol.Result
	a.attachDeviceSamples(&carrier, 0, false)
	a.attachCrashCounts(&carrier)
	// A record that changed since the last step (a source dropped, the app
	// found) rides the flush: no step will carry it.
	a.attachSessionRecord(&carrier)
	record, _ := carrier.ProtocolEvidence[deviceprovider.EvidenceKey].(map[string]any)
	if carrier.ClientMetrics == nil || carrier.ClientMetrics.Device == nil {
		if record == nil {
			return nil
		}
		return &protocol.DeviceMetrics{DeviceLabel: a.record.DeviceLabel, AppPackage: a.record.AppPackage, SessionRecord: record}
	}
	carrier.ClientMetrics.Device.SessionRecord = record
	return carrier.ClientMetrics.Device
}

// platform is the session's platform name, lower case.
func (a *Appium) platform() string {
	for _, capabilities := range []map[string]any{a.sessionCapabilities, a.capabilities} {
		for _, key := range []string{"platformName", "appium:platformName"} {
			if name, _ := capabilities[key].(string); strings.TrimSpace(name) != "" {
				return strings.ToLower(strings.TrimSpace(name))
			}
		}
	}
	return ""
}

func platformName(platform string) string {
	switch platform {
	case "ios":
		return "iOS"
	case "android":
		return "Android"
	case "":
		return "an unknown platform"
	}
	return platform
}

// androidPackage is the shape of an Android package name: only such a name
// goes into a device command.
var androidPackage = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+$`)

// maxAppPackageLength bounds an app package name.
const maxAppPackageLength = 128

func validAndroidPackage(name string) bool {
	name = strings.TrimSpace(name)
	return len(name) <= maxAppPackageLength && androidPackage.MatchString(name)
}

// resolveApp finds the app the per-app metrics describe: the session's
// appium:appPackage, else config.appium.app.id, else the app in front when
// the session opened.
func (a *Appium) resolveApp(ctx context.Context, platform string) (string, string) {
	if platform == "ios" {
		return "", ""
	}
	for _, capabilities := range []map[string]any{a.capabilities, a.sessionCapabilities} {
		for _, key := range []string{"appium:appPackage", "appPackage"} {
			if name, _ := capabilities[key].(string); validAndroidPackage(name) {
				return strings.TrimSpace(name), "capabilities"
			}
		}
	}
	if validAndroidPackage(a.app.ID) {
		return a.app.ID, "app_id"
	}
	var current string
	if err := a.driver.execute(ctx, a.session, "mobile: getCurrentPackage", nil, &current); err == nil && validAndroidPackage(current) {
		return strings.TrimSpace(current), "current_package"
	}
	return "", ""
}

// failureReason is a source's error as a reason, with the fix for a server
// that refuses shell commands.
func (s *deviceSampler) failureReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Sprintf("did not answer within the %d ms a sample round may take", s.roundCap().Milliseconds())
	}
	if shellRefused(err) {
		return shellOffReason
	}
	return err.Error()
}

// shellOffReason is the reason of a shell source the server refused.
const shellOffReason = "mobile: shell is off on this Appium server (your own server needs --allow-insecure=uiautomator2:adb_shell)"

func boundReason(reason string) string {
	reason = strings.Join(strings.Fields(reason), " ")
	if len(reason) <= maxReasonLength {
		return reason
	}
	cut := maxReasonLength - 1
	for cut > 0 && !isRuneStart(reason[cut]) {
		cut--
	}
	return reason[:cut] + "…"
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }
