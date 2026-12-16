package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/dslwalk"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/runcontract"
	"github.com/jasonczech/apexload/pkg/scrub"
)

// Goal load calibration (the probe). Each step runs the group's script on the
// controller under its own engine, held by the throughput cap to the step's
// rate, so the probe never offers the system under test more than a small
// fraction of the run's target.
var (
	goalCalibrationStep1Duration = 20 * time.Second
	goalCalibrationStep2Duration = 30 * time.Second
	// goalCalibrationStepMaxIters stops a step early once it has this many
	// measured iterations: more add little to the mean.
	goalCalibrationStepMaxIters = 200
)

// goalCalibrationSink measures each completed iteration's wall time, think
// time included. An iteration starts after its cap wait, so cap waits are not
// counted. Each VUser's first iteration is warm-up (connections, caches) and
// is left out of the mean when there are others.
//
// The group's counters are read at the first completed iteration and at the
// last: transactions per iteration and the step's rate come from the span
// between them, so Init's transactions, warm-up time and iterations cut off
// when the step stops do not count.
type goalCalibrationSink struct {
	mu       sync.Mutex
	counters func() (attempted, completed int64)
	warmed   map[int]bool
	sum      float64
	count    int
	warmSum  float64
	warmSeen int
	base     goalCalibrationCounts
	last     goalCalibrationCounts
	done     chan struct{}
	target   int
	closed   bool
	// warmupOnly ends the step at its first completed iteration: the
	// warm-up pass before step 1.
	warmupOnly bool
}

type goalCalibrationCounts struct {
	attempted, completed int64
	at                   time.Time
	set                  bool
}

func newGoalCalibrationSink(target int) *goalCalibrationSink {
	return &goalCalibrationSink{warmed: map[int]bool{}, done: make(chan struct{}), target: target}
}

func (s *goalCalibrationSink) OnVUserStarted(int)                                            {}
func (s *goalCalibrationSink) OnVUserInitFailed(int, error)                                  {}
func (s *goalCalibrationSink) OnIterationStarted(int, int64, time.Time)                      {}
func (s *goalCalibrationSink) OnIterationAborted(int, int64, time.Time, time.Duration, bool) {}
func (s *goalCalibrationSink) OnVUserFinished(int)                                           {}

func (s *goalCalibrationSink) OnIterationCompleted(ev engine.IterationEvent) {
	if ev.Interrupted || ev.StartedAt.IsZero() {
		return
	}
	now := time.Now()
	wall := float64(now.Sub(ev.StartedAt)) / float64(time.Millisecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.counters != nil {
		// The engine counts the iteration before it notifies the sink.
		attempted, completed := s.counters()
		counts := goalCalibrationCounts{attempted: attempted, completed: completed, at: now, set: true}
		if !s.base.set {
			s.base = counts
		} else {
			s.last = counts
		}
	}
	if !s.warmed[ev.VUserID] {
		s.warmed[ev.VUserID] = true
		s.warmSum += wall
		s.warmSeen++
		if s.warmupOnly && !s.closed {
			s.closed = true
			close(s.done)
		}
		return
	}
	s.sum += wall
	s.count++
	if s.count >= s.target && !s.closed {
		s.closed = true
		close(s.done)
	}
}

// meanIterMs is the measured iterations' mean wall time and their count;
// with none, the warm-up iterations'.
func (s *goalCalibrationSink) meanIterMs() (float64, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.count > 0 {
		return s.sum / float64(s.count), s.count
	}
	if s.warmSeen > 0 {
		return s.warmSum / float64(s.warmSeen), s.warmSeen
	}
	return 0, 0
}

// span is the attempted transactions, completed iterations and time between
// the first and the last completed iteration; ok is false with fewer than two.
func (s *goalCalibrationSink) span() (attempted, completed int64, elapsed time.Duration, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.base.set || !s.last.set || s.last.completed <= s.base.completed || !s.last.at.After(s.base.at) {
		return 0, 0, 0, false
	}
	return s.last.attempted - s.base.attempted, s.last.completed - s.base.completed, s.last.at.Sub(s.base.at), true
}

// goalCalibrationScriptFingerprint identifies what a receipt measured: the
// script's actions and run settings, its pacing left out (calibration sets
// it).
func goalCalibrationScriptFingerprint(script *dsl.Script) string {
	if script == nil {
		return ""
	}
	config := script.Config
	config.Pacing = dsl.PacingConfig{}
	payload, err := json.Marshal(struct {
		ID       string           `json:"id"`
		Config   dsl.ScriptConfig `json:"config"`
		Init     []dsl.Action     `json:"init"`
		Actions  []dsl.Action     `json:"actions"`
		Teardown []dsl.Action     `json:"teardown"`
	}{script.ID, config, script.Init, script.Actions, script.Teardown})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:12])
}

// goalCalibrationProbeScript is the script a step runs: unpaced and without
// the limits that would end it early.
func goalCalibrationProbeScript(script *dsl.Script) *dsl.Script {
	probe := *script
	probe.Config.Pacing = dsl.PacingConfig{}
	probe.Config.RunLogic.Iterations = 0
	probe.Config.RunLogic.GlobalIterations = 0
	probe.Config.RunLogic.MaxTransactions = 0
	return &probe
}

// goalCalibrationDeferReason says why a group cannot be probed on the
// controller, or "" when it can. A distributed run's Java and browser groups
// run on generators set up for them; the controller may have neither a JVM
// nor a browser, so they run uncalibrated (as the goal worksheet says).
func goalCalibrationDeferReason(group engine.GroupConfig, distributed ...bool) string {
	switch {
	case group.Script == nil:
		return "the group has no script"
	case len(distributed) > 0 && distributed[0] && goalCalibrationAuthoringNeedsRun(group.Script.Protocol):
		return "Java and browser scripts of a distributed run are not probed on the controller"
	case dsl.CanonicalWorkloadModel(group.Script.Config.RunLogic.WorkloadModel) != "closed":
		return "open-workload groups set their own arrival rate"
	case len(group.Script.Config.Pacing.RateStages) > 0:
		return "the group's pacing sets its own arrival rate"
	case goalCalibrationScriptUses(group.Script, "rendezvous"):
		return "the script waits at rendezvous points, which a one- or two-VUser probe cannot fill"
	case len(group.LiveTableBindings) > 0 || goalCalibrationScriptUses(group.Script, "live_table"):
		return "the script uses live tables, which the probe does not connect"
	}
	return ""
}

// goalCalibrationScriptUses reports whether any of a script's actions, in any
// container (control flow, source-interpreted bodies, init and teardown), has
// the given type.
func goalCalibrationScriptUses(script *dsl.Script, actionType string) bool {
	found := false
	_ = dslwalk.WalkActions(script, func(ref dslwalk.ActionRef) error {
		if ref.Action != nil && dsl.CanonicalActionType(strings.ToLower(strings.TrimSpace(ref.Action.Type))) == actionType {
			found = true
		}
		return nil
	})
	return found
}

// runGoalCalibrationStep runs one capped probe step of a group. A warm-up
// step ends at its first completed iteration.
func runGoalCalibrationStep(ctx context.Context, base engine.GroupConfig, runID string, vusers int, capTPS, cost float64, duration time.Duration, warmup bool) (goalCalibrationProbe, error) {
	sink := newGoalCalibrationSink(goalCalibrationStepMaxIters)
	sink.warmupOnly = warmup
	group := engine.GroupConfig{
		Name:                     base.Name,
		Script:                   goalCalibrationProbeScript(base.Script),
		VUsers:                   vusers,
		RampUp:                   min(time.Duration(vusers)*200*time.Millisecond, duration/4),
		InitStrategy:             base.InitStrategy,
		RedactionConfig:          base.RedactionConfig,
		SecretResolver:           base.SecretResolver,
		RunID:                    runID,
		IterationSink:            sink,
		ThroughputCapEnabled:     true,
		ThroughputCapTPS:         capTPS,
		ThroughputCapInitialCost: cost,
	}
	mge, err := engine.NewMultiGroup(engine.MultiGroupConfig{
		TerminationMode: dsl.TerminationDuration,
		Groups:          []engine.GroupConfig{group},
		Duration:        duration,
	})
	if err != nil {
		return goalCalibrationProbe{}, err
	}
	defer mge.ClosePreparedRuntime()
	sink.counters = func() (int64, int64) {
		// Main-iteration transactions over every iteration that ended:
		// Init's transactions are not an iteration's, and an interrupted
		// iteration's transactions were still attempted.
		return mge.GroupIterationAttemptedTransactions(base.Name), mge.GroupEndedIterations(base.Name)
	}
	stepCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	started := time.Now()
	type runOutcome struct{ err error }
	finished := make(chan runOutcome, 1)
	go func() {
		_, runErr := mge.Run(stepCtx)
		finished <- runOutcome{runErr}
	}()
	var runErr error
	select {
	case outcome := <-finished:
		runErr = outcome.err
	case <-sink.done:
		mge.Stop()
		runErr = (<-finished).err
	case <-ctx.Done():
		mge.Stop()
		<-finished
		return goalCalibrationProbe{}, ctx.Err()
	}
	iterMs, measured := sink.meanIterMs()
	if runErr != nil && measured == 0 {
		return goalCalibrationProbe{}, runErr
	}
	probe := goalCalibrationProbe{IterMs: iterMs, ARTMs: goalCalibrationMeanART(mge, base.Name)}
	if attempted, completed, elapsed, ok := sink.span(); ok {
		probe.Iterations, probe.Attempted, probe.Elapsed = int(completed), attempted, elapsed
	} else {
		// One completed iteration: the whole step stands in.
		probe.Iterations = int(mge.GroupEndedIterations(base.Name))
		probe.Attempted = mge.GroupIterationAttemptedTransactions(base.Name)
		probe.Elapsed = time.Since(started)
	}
	return probe, nil
}

// goalCalibrationMeanART is the group's mean transaction response time over
// the step, weighted by each window's transactions: one window at a probe's
// low rate often has none.
func goalCalibrationMeanART(mge *engine.MultiGroupEngine, group string) float64 {
	counts, means := mge.GroupWindowResponseTimes(group)
	var weighted, total float64
	for index, count := range counts {
		weighted += float64(count) * float64(means[index]) / float64(time.Millisecond)
		total += float64(count)
	}
	if total == 0 {
		return 0
	}
	return weighted / total
}

// goalCalibrationStepMaxDuration bounds how far step 1 is lengthened for a
// slow script.
var goalCalibrationStepMaxDuration = 60 * time.Second

// goalCalibrationTiming is how long a calibration's probe steps run: step 1
// at least Step1 (lengthened for slow scripts up to Step1Max), step 2 Step2.
type goalCalibrationTiming struct {
	Step1, Step1Max, Step2 time.Duration
	// HeadroomPct is the cycle's headroom over the projected peak iteration
	// (goalCalibrationHeadroomPct); zero means none.
	HeadroomPct float64
	// Distributed is set for a distributed run's pre-run calibration.
	Distributed bool
	// SkipWarmup leaves out the warm-up iteration before step 1.
	SkipWarmup bool
}

// goalCalibrationPreRunTiming is the timing of a run's pre-run calibration.
func goalCalibrationPreRunTiming() goalCalibrationTiming {
	return goalCalibrationTiming{Step1: goalCalibrationStep1Duration, Step1Max: goalCalibrationStepMaxDuration, Step2: goalCalibrationStep2Duration, HeadroomPct: goalCalibrationDefaultHeadroomPct}
}

// goalCalibrationStep1Length is step 1's length: long enough for about four
// iterations at its rate (one per VUser is warm-up), within the timing's
// bound.
func goalCalibrationStep1Length(script *dsl.Script, step1TPS float64, timing goalCalibrationTiming) time.Duration {
	length := timing.Step1
	if cost := engine.EstimateScriptTransactionsPerIteration(script); cost > 0 && step1TPS > 0 {
		needed := time.Duration(4 * cost / step1TPS * float64(time.Second))
		length = max(length, min(needed, max(timing.Step1Max, timing.Step1)))
	}
	return length
}

// goalCalibrationFailure is a probe's failure as a receipt may carry it: with
// secrets scrubbed and its length bounded, as other run errors are.
func goalCalibrationFailure(step string, err error) string {
	text := scrub.Value(fmt.Sprintf("%s failed: %v", step, err), scrub.Policy{})
	if len(text) > 300 {
		text = strings.ToValidUTF8(text[:300], "") + "…"
	}
	return text
}

// goalCalibrationStepStarted reports that a probe step began: its number
// (0 for the warm-up iteration, then 1 or 2), its rate and VUsers, and the
// longest it runs.
type goalCalibrationStepStarted func(step int, tps float64, vusers int, length time.Duration)

// calibrateGoalGroup runs both probe steps of a group against its peak target
// and fits its receipt. maxVUsers is the group's share of the run's VUser
// limit at the peak (0: none).
func calibrateGoalGroup(ctx context.Context, group engine.GroupConfig, runID string, peakTPS float64, maxVUsers int, now func() time.Time, started goalCalibrationStepStarted) (runcontract.GoalGroupCalibration, error) {
	return calibrateGoalGroupWithTiming(ctx, group, runID, peakTPS, maxVUsers, now, started, goalCalibrationPreRunTiming())
}

// calibrateGoalGroupWithTiming is calibrateGoalGroup with the given step
// lengths.
func calibrateGoalGroupWithTiming(ctx context.Context, group engine.GroupConfig, runID string, peakTPS float64, maxVUsers int, now func() time.Time, started goalCalibrationStepStarted, timing goalCalibrationTiming) (runcontract.GoalGroupCalibration, error) {
	if started == nil {
		started = func(int, float64, int, time.Duration) {}
	}
	stamp := func(receipt runcontract.GoalGroupCalibration) runcontract.GoalGroupCalibration {
		receipt.Group = group.Name
		receipt.PeakTPS = peakTPS
		receipt.MaxVUsers = maxVUsers
		receipt.ScriptFingerprint = goalCalibrationScriptFingerprint(group.Script)
		if receipt.CalibratedAt == "" {
			receipt.CalibratedAt = now().UTC().Format(time.RFC3339)
		}
		return receipt
	}
	deferred := func(reason string) runcontract.GoalGroupCalibration {
		return stamp(runcontract.GoalGroupCalibration{Deferred: true, DeferredReason: reason})
	}
	if reason := goalCalibrationDeferReason(group, timing.Distributed); reason != "" {
		return deferred(reason), nil
	}
	if !(peakTPS > 0) {
		return deferred("the group has no throughput target"), nil
	}
	step1TPS, step2TPS := goalCalibrationStepRates(peakTPS)
	step1VUsers, step1Length := min(2, max(1, int(math.Ceil(step1TPS)))), goalCalibrationStep1Length(group.Script, step1TPS, timing)
	warmupMs := 0.0
	if !timing.SkipWarmup {
		// One VUser, one iteration, at step 1's rate: connections, caches
		// and the target's own first-request costs are paid before anything
		// is measured. Step 1 still leaves out each VUser's first iteration.
		warmupLength := max(timing.Step1Max, step1Length)
		started(0, step1TPS, 1, warmupLength)
		warm, err := runGoalCalibrationStep(ctx, group, runID+"/calibration-warmup", 1, step1TPS, 0, warmupLength, true)
		if err != nil {
			if ctx.Err() != nil {
				return runcontract.GoalGroupCalibration{}, ctx.Err()
			}
			return deferred(goalCalibrationFailure("the warm-up iteration", err)), nil
		}
		warmupMs = warm.IterMs
	}
	started(1, step1TPS, step1VUsers, step1Length)
	step1, err := runGoalCalibrationStep(ctx, group, runID+"/calibration-1", step1VUsers, step1TPS, 0, step1Length, false)
	if err != nil {
		if ctx.Err() != nil {
			return runcontract.GoalGroupCalibration{}, ctx.Err()
		}
		return deferred(goalCalibrationFailure("step 1", err)), nil
	}
	fit := func(step2 goalCalibrationProbe) runcontract.GoalGroupCalibration {
		receipt := fitGoalCalibrationWithHeadroom(group.Name, peakTPS, step1, step2, maxVUsers, timing.HeadroomPct, now())
		receipt.WarmupIterMs = warmupMs
		receipt.PeakTPS = peakTPS
		setGoalCalibrationVUserGuardrails(&receipt, peakTPS)
		return stamp(receipt)
	}
	if !(step1.transactionsPerIteration() > 0) || !(step1.IterMs > 0) {
		return fit(goalCalibrationProbe{}), nil
	}
	// Step 2's VUsers: enough to deliver its rate at the unloaded iteration
	// time with a margin, at most 25.
	perVUser := step1.transactionsPerIteration() * 1000 / step1.IterMs
	vusers := min(goalCalibrationStep2MaxVU, max(2, int(math.Ceil(step2TPS/perVUser*1.5))))
	started(2, step2TPS, vusers, timing.Step2)
	step2, err := runGoalCalibrationStep(ctx, group, runID+"/calibration-2", vusers, step2TPS, step1.transactionsPerIteration(), timing.Step2, false)
	if err != nil {
		if ctx.Err() != nil {
			return runcontract.GoalGroupCalibration{}, ctx.Err()
		}
		// Step 1 alone still sizes the group, with the flat growth floor.
		step2 = goalCalibrationProbe{}
	}
	return fit(step2), nil
}
