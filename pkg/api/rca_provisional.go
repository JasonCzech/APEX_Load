package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// A provisional reading says what changed within a load level of a run that is
// still under way, and what might explain it, once the level has ended. It is a
// display aid: it is held in this controller's memory, sent to the run's viewers
// and read back through one route. Nothing stores it, and no stop rule, SLA, CI
// result, check, notification, report, critique or export reads it. The analysis
// of the finished run's archive replaces it.

const (
	rcaProvisionalSchema = "apexload.root_cause_provisional.v1"
	// rcaProvisionalMessage is the websocket message that carries a reading.
	rcaProvisionalMessage = "rca_provisional"
)

// What a reading says of its level.
const (
	rcaProvisionalReadingState = "reading"
	rcaProvisionalNothingFound = "nothing_found"
	rcaProvisionalSkipped      = "skipped"
)

// Why a run has no provisional readings to show, or has no more to come.
const (
	rcaProvisionalDisabled = "disabled"
	rcaProvisionalNoneYet  = "none_yet"
	rcaProvisionalNotHeld  = "not_held_here"
	rcaProvisionalReplaced = "replaced"
	rcaProvisionalEnded    = "ended"
)

const (
	maxRCAProvisionalQueue        = 64
	maxRCAProvisionalRuns         = 64
	maxRCAProvisionalReadings     = 5
	maxRCAProvisionalChanges      = 5
	maxRCAProvisionalExplanations = 3
	maxRCAProvisionalMissing      = 13
	maxRCAProvisionalBytes        = 32 << 10
	rcaProvisionalRetention       = 30 * time.Minute
	rcaProvisionalSweepInterval   = time.Minute
	// rcaProvisionalGateTimeout bounds the read of a project's settings.
	rcaProvisionalGateTimeout = 5 * time.Second
	// maxRCAProvisionalNamed bounds the names in one missing-evidence line.
	maxRCAProvisionalNamed = 3
)

// defaultRCAProvisionalBudget bounds one pass, its evidence reads included. Its
// memory is what the evidence takes (rcaProvisionalUse), not the process's heap,
// which grows with everything else the controller does: room for all the
// intervals, points and series the other bounds allow, and for the samples of
// some twenty load generators.
var defaultRCAProvisionalBudget = rca.Budget{
	MaxSeries: 300, MaxSeriesPoints: 3600, MaxExemplars: 1, MaxGraphNodes: 500, MaxGraphEdges: 2000,
	MaxWallTime: 5 * time.Second, MaxHeapBytes: 128 << 20,
}

// RCAProvisionalResponse are the provisional readings of a run.
type RCAProvisionalResponse struct {
	SchemaVersion string `json:"schema_version"`
	Available     bool   `json:"available"`
	// Reason is disabled, none_yet, not_held_here, replaced or ended; with
	// readings it is empty or ended. not_held_here is also said of a run that
	// ended, by a controller that did not drive it.
	Reason string `json:"reason,omitempty"`
	// Readings are the latest, newest first.
	Readings []RCAProvisionalReading `json:"readings"`
}

// RCAProvisionalReading is what one ended load level of a run in progress showed.
type RCAProvisionalReading struct {
	SchemaVersion string `json:"schema_version"`
	Label         string `json:"label"`
	TestID        string `json:"test_id"`
	ProjectID     string `json:"project_id"`
	Generation    uint64 `json:"generation"`
	Sequence      int64  `json:"sequence"`
	// State is reading, nothing_found or skipped.
	State         string              `json:"state"`
	SkippedReason string              `json:"skipped_reason,omitempty"`
	Level         RCAProvisionalLevel `json:"level"`
	// EvidenceThrough is the end of the evidence the reading used.
	EvidenceThrough time.Time               `json:"evidence_through"`
	ComputedAt      time.Time               `json:"computed_at"`
	Validity        *RCAProvisionalValidity `json:"validity,omitempty"`
	// Changes are what moved in the level, by when they seem to have begun;
	// MoreChanges counts the later ones left out. OrderUnclear says that which
	// of them was first cannot be told.
	Changes              []RCAProvisionalChange      `json:"changes"`
	MoreChanges          int                         `json:"more_changes,omitempty"`
	OrderUnclear         bool                        `json:"order_unclear,omitempty"`
	PossibleExplanations []RCAProvisionalExplanation `json:"possible_explanations"`
	MissingEvidence      []string                    `json:"missing_evidence"`
}

// RCAProvisionalLevel is the load level a reading is about.
type RCAProvisionalLevel struct {
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	VUsers float64   `json:"vusers,omitempty"`
	Rate   float64   `json:"rate,omitempty"`
	Label  string    `json:"label"`
	// ReadFrom is set when the controller no longer held the level's first
	// part: only what came after it was read.
	ReadFrom *time.Time `json:"read_from,omitempty"`
}

// RCAProvisionalValidity says whether the load generators could carry the level.
type RCAProvisionalValidity struct {
	Verdict string   `json:"verdict"`
	Reasons []string `json:"reasons"`
}

// RCAProvisionalChange is one measurement that moved.
type RCAProvisionalChange struct {
	Title     string `json:"title"`
	Direction string `json:"direction"`
	// Pattern is bursts, dispersion or tail for a change that is no step: the
	// values as a whole did not rise or fall.
	Pattern string    `json:"pattern,omitempty"`
	Amount  string    `json:"amount"`
	Onset   time.Time `json:"onset"`
	// OnsetUncertaintyMs is how far off Onset may be, either way.
	OnsetUncertaintyMs int64 `json:"onset_uncertainty_ms,omitempty"`
	// MayBeFirst says that no other change is known to have begun before it.
	MayBeFirst bool `json:"may_be_first,omitempty"`
}

// RCAProvisionalExplanation is something that might explain the changes.
type RCAProvisionalExplanation struct {
	Title string `json:"title"`
	// Confidence is always low.
	Confidence string   `json:"confidence"`
	Reasons    []string `json:"reasons"`
	Evidence   []string `json:"evidence"`
}

// rcaProvisionalIdentity tells one execution of a run from another.
type rcaProvisionalIdentity struct {
	generation uint64
	started    int64 // Unix microseconds, as every store keeps them
}

// rcaProvisionalIdentityOf reads a run's identity. The caller holds tr.mu.
func rcaProvisionalIdentityOf(test *ManagedTest) rcaProvisionalIdentity {
	out := rcaProvisionalIdentity{generation: effectiveRemoteWorkerExecutionGeneration(test)}
	if test.StartedAt != nil {
		out.started = test.StartedAt.UnixMicro()
	}
	return out
}

// rcaProvisionalSample is the load of one published interval.
type rcaProvisionalSample struct {
	id           string
	identity     rcaProvisionalIdentity
	at           time.Time
	window, rate float64
	active       float64
	vusers       int64
}

// observeRCAProvisionalLoad passes a published interval's load on. It is called
// for every interval of every run, so it does no more than that: it reads no
// store, starts nothing and never waits for a reading.
func (tr *TestRunner) observeRCAProvisionalLoad(id string, identity rcaProvisionalIdentity, live *LiveMetrics) {
	observe := tr.rcaProvisionalObserver.Load()
	if observe == nil {
		return
	}
	(*observe)(rcaProvisionalSample{id: id, identity: identity, at: live.Timestamp, window: live.SampleWindowSeconds, rate: live.TargetTPS, active: live.ActiveRuntimeSeconds, vusers: live.ActiveVUsers})
}

// rcaProvisionalService finds the ends of runs' load levels and holds what was
// read of them.
type rcaProvisionalService struct {
	server *Server
	budget rca.Budget
	limits rcaProvisionalLimits
	// Test seams; production uses the clock and the engine.
	now     func() time.Time
	elapsed func() time.Time
	analyze func(rca.ProvisionalInput, rca.Params, *rca.Budgeter) rca.ProvisionalResult

	wake chan struct{}

	// mu guards the fields below and is held only to read or change them: never
	// with the runner's lock, nor while evidence is read, analyzed or sent.
	mu    sync.Mutex
	runs  map[string]*rcaProvisionalRun
	queue []string
}

// rcaProvisionalRun is what is known of one execution of a run.
type rcaProvisionalRun struct {
	identity rcaProvisionalIdentity
	// sampled, last and active are the previous interval's.
	sampled bool
	last    time.Time
	active  float64
	axes    rcaProvisionalAxes
	// boundary is the end of a level nobody has read yet, zero when none.
	boundary rcaProvisionalBoundary
	// unconfirmed says that the boundary is an interval without any VUser, which
	// may be the run's last: a run that ended has no level to read.
	unconfirmed bool
	// retryAt is when a level that could not be read yet may be tried again.
	retryAt time.Time
	// levelEnd is the end of the last level read.
	levelEnd time.Time
	sequence int64
	readings []RCAProvisionalReading // newest first
	updated  time.Time
	ended    time.Time // when the run was first seen to have ended
}

// rcaProvisionalAxes follow a run's VUsers and its target rate; which of them its
// levels are of depends on its arrival model.
type rcaProvisionalAxes [2]struct {
	// current is the steady span under way, and ended the last one that was
	// long enough to be a level.
	current, ended steadySpan
}

// rcaProvisionalBoundary is where a level ended, with what was followed of the
// load by then: the controller's history may no longer reach the level's start.
type rcaProvisionalBoundary struct {
	end time.Time
	// at is end in seconds from the run's start.
	at   float64
	axes rcaProvisionalAxes
}

// levelAt is the level under way at a time as its load was followed, whether it
// ended at the boundary, and the length of its intervals. ok is false when the
// load was not followed there.
func (b rcaProvisionalBoundary) levelAt(started, at time.Time, model string) (level rca.LoadLevel, ended bool, interval time.Duration, ok bool) {
	const rounding = 1e-3
	seconds := at.Sub(started).Seconds()
	level.End = at
	start := 0.0
	for i, axis := range b.axes {
		if i == 0 && model == rca.ArrivalOpen || i == 1 && model != rca.ArrivalOpen && model != rca.ArrivalMixed {
			continue
		}
		span := axis.ended
		if span.intervals == 0 || seconds <= span.start+rounding || seconds > span.end+rounding {
			span = axis.current
		}
		if span.intervals == 0 || seconds <= span.start+rounding || seconds > span.end+rounding {
			return level, false, 0, false
		}
		load := math.Round(span.sum/span.weight*1e6) / 1e6
		if i == 0 {
			level.VUsers = load
		} else {
			level.Rate = load
		}
		start = max(start, span.start)
		interval = max(interval, time.Duration(span.weight/float64(span.intervals)*float64(time.Second)))
		ended = ended || axis.ended.intervals > 0 && math.Abs(axis.ended.end-b.at) <= rounding
	}
	level.Start = started.Add(time.Duration((start + steadySettleSeconds) * float64(time.Second)))
	return level, ended, interval, true
}

func newRCAProvisionalService(server *Server) *rcaProvisionalService {
	return &rcaProvisionalService{
		server: server, budget: defaultRCAProvisionalBudget, limits: defaultRCAProvisionalLimits,
		now: time.Now, elapsed: time.Now, analyze: rca.AnalyzeProvisional,
		wake: make(chan struct{}, 1), runs: map[string]*rcaProvisionalRun{},
	}
}

// startRCAProvisionalWorker starts this controller's one reader of ended load
// levels. It has no lease and stores nothing: it reads only runs this
// controller drives.
func (s *Server) startRCAProvisionalWorker() {
	if s == nil || s.runner == nil || s.rcaProvisionalCancel != nil {
		return
	}
	service := s.rcaProvisional
	ctx, cancel := context.WithCancel(context.Background())
	// What is dropped of ended, moved or disabled runs waits for no reading.
	if !s.launchBackground(func() { service.work(ctx) }) || !s.launchBackground(func() { service.keepSwept(ctx) }) {
		cancel()
		return
	}
	observe := service.observe
	s.runner.rcaProvisionalObserver.Store(&observe)
	s.rcaProvisionalCancel = func() {
		s.runner.rcaProvisionalObserver.Store(nil)
		cancel()
	}
}

func (p *rcaProvisionalService) keepSwept(ctx context.Context) {
	ticker := time.NewTicker(rcaProvisionalSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.sweep(ctx)
		}
	}
}

func (p *rcaProvisionalService) work(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.wake:
			for ctx.Err() == nil && p.readNext(ctx) {
			}
		}
	}
}

// observe follows a run's load and queues the end of a level that lasted long
// enough to be read.
func (p *rcaProvisionalService) observe(sample rcaProvisionalSample) {
	p.mu.Lock()
	defer p.mu.Unlock()
	run := p.runs[sample.id]
	if run == nil || run.identity != sample.identity {
		if run != nil && sample.identity.generation < run.identity.generation {
			return
		}
		run = &rcaProvisionalRun{identity: sample.identity}
		p.runs[sample.id] = run
	}
	if run.sampled && !sample.at.After(run.last) {
		return
	}
	end := float64(sample.at.UnixMicro()-sample.identity.started) / 1e6
	duration, estimated := sample.window, false
	if !(duration > 0) {
		if estimated = !run.sampled; run.sampled {
			duration = sample.at.Sub(run.last).Seconds()
		}
	}
	paused := run.sampled && steadyIntervalPaused(sample.active, run.active, duration)
	run.sampled, run.last, run.active = true, sample.at, sample.active
	// The run went on past the interval that ended the level.
	run.unconfirmed = false
	boundary := rcaProvisionalBoundary{}
	usable := [2]bool{}
	loads := [2]float64{float64(sample.vusers), sample.rate}
	for i, load := range loads {
		axis := &run.axes[i]
		usable[i] = steadyIntervalUsable(estimated, paused, duration, load, sample.vusers)
		if !usable[i] || axis.current.ends(end-duration, duration, load) {
			if axis.current.end-axis.current.start >= steadySettleSeconds+steadyMinimumSeconds {
				boundary.at, axis.ended = max(boundary.at, axis.current.end), axis.current
			}
			axis.current = steadySpan{}
		}
	}
	if boundary.at > 0 {
		// A newer level takes the place of one still waiting.
		boundary.axes = run.axes
		boundary.end = time.UnixMicro(sample.identity.started + int64(boundary.at*1e6)).UTC()
		run.boundary, run.unconfirmed = boundary, sample.vusers == 0
	}
	for i, load := range loads {
		if usable[i] {
			run.axes[i].current.add(end-duration, duration, load)
		}
	}
	p.lineUpLocked(sample.id, run)
}

// lineUpLocked puts a run whose level is to be read in the queue. One the queue
// has no room for is put there at a later interval or sweep. The caller holds
// p.mu.
func (p *rcaProvisionalService) lineUpLocked(id string, run *rcaProvisionalRun) {
	if run.boundary.end.IsZero() || run.unconfirmed || p.now().Before(run.retryAt) || len(p.queue) >= maxRCAProvisionalQueue || slices.Contains(p.queue, id) {
		return
	}
	p.queue = append(p.queue, id)
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// readNext reads the next queued level. It reports whether one was queued.
func (p *rcaProvisionalService) readNext(ctx context.Context) bool {
	p.mu.Lock()
	if len(p.queue) == 0 {
		p.mu.Unlock()
		return false
	}
	id := p.queue[0]
	p.queue = p.queue[1:]
	run := p.runs[id]
	if run == nil || run.boundary.end.IsZero() {
		p.mu.Unlock()
		return true
	}
	identity, boundary, last := run.identity, run.boundary, run.levelEnd
	run.boundary = rcaProvisionalBoundary{}
	p.mu.Unlock()
	p.read(ctx, id, identity, boundary, last)
	return true
}

// readLater puts back a level that could not be read yet, unless a newer one
// waits.
func (p *rcaProvisionalService) readLater(id string, identity rcaProvisionalIdentity, boundary rcaProvisionalBoundary) {
	p.mu.Lock()
	defer p.mu.Unlock()
	run := p.runs[id]
	if run == nil || run.identity != identity {
		return
	}
	run.retryAt = p.now().Add(rcaProvisionalSweepInterval)
	if run.boundary.end.IsZero() {
		run.boundary = boundary
	}
}

// read reads the level that ended at boundary, if the run's intervals confirm
// there was one, and holds and sends the reading. A run that is no longer this
// controller's to read, or whose project turned the feature off, is left alone;
// while it is not known whether the project did, the level waits.
func (p *rcaProvisionalService) read(ctx context.Context, id string, identity rcaProvisionalIdentity, boundary rcaProvisionalBoundary, last time.Time) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("provisional reading panicked", "test_id", id, "panic", recovered)
		}
	}()
	runner := p.server.runner
	run, ok := runner.rcaProvisionalSnapshot(id)
	if !ok || run.identity != identity {
		return
	}
	on := func() bool {
		enabled, err := p.enabled(ctx, run.project)
		if err != nil && ctx.Err() == nil {
			slog.Warn("a provisional reading waits: the project's settings could not be read", "test_id", id, "error", err)
			p.readLater(id, identity, boundary)
		}
		return enabled
	}
	if !on() {
		return
	}
	reading, ok := p.readLevel(ctx, run, boundary, last)
	if !ok || ctx.Err() != nil || !on() || !runner.rcaProvisionalCurrent(run) {
		return
	}
	if reading, ok = p.hold(id, identity, reading); !ok {
		return
	}
	// No top-level status: clients take one to be the run's. A run that ends now
	// may be said to have ended before this arrives, which changes nothing: it is
	// kept with the run's other readings either way.
	runner.hub.BroadcastScopedJSON(run.id, run.project, map[string]any{
		"type": rcaProvisionalMessage, "test_id": run.id, "project_id": run.project, "timestamp": reading.ComputedAt, "data": reading,
	})
}

// readLevel is the reading of the run's level that ended at boundary; ok is
// false when there was none after the last one read.
func (p *rcaProvisionalService) readLevel(ctx context.Context, run rcaProvisionalSnapshot, boundary rcaProvisionalBoundary, last time.Time) (reading RCAProvisionalReading, ok bool) {
	use := &rcaProvisionalUse{}
	budgeter := rca.NewBudgeter(p.budget, p.elapsed, use.bytes)
	ctx, cancel := context.WithTimeout(ctx, p.budget.MaxWallTime)
	defer cancel()
	summaries := run.summaries()
	use.keep(len(summaries), summaryRecordBytes)
	model := archiveArrivalModel(run.workload)
	level, levels, ok := rcaProvisionalLevel(archiveLoadLevels(summaries, run.started, model), boundary.end, last)
	if !ok {
		// The history may no longer reach far enough back to show it.
		followed, ended, interval, known := boundary.levelAt(run.started, boundary.end, model)
		if !known || !ended || !followed.End.After(last.Add(rcaProvisionalRounding)) || followed.End.Sub(followed.Start) < steadyMinimumSeconds*time.Second || !run.beginsAfter(followed.Start.Add(interval/2-steadySettleSeconds*time.Second)) {
			return reading, false
		}
		return rcaProvisionalUnread(run, followed, nil, rcaProvisionalStartGone, p.now()), true
	}
	kinds, _, err := loadRCAMetricKinds(p.server.store, run.project)
	// The level may have begun before the first interval the controller still holds.
	followed, _, interval, known := boundary.levelAt(run.started, level.End, model)
	cut := known && level.Start.Sub(followed.Start) > interval*3/2
	input, missing := rcaProvisionalInput(ctx, run, summaries, level, levels, p.server.runner.metricSLALiveSources(), kinds, p.limits, p.budget, budgeter, use)
	if err != nil {
		missing = append(missing, "The project's decisions on what its metrics measure: they could not be read")
	}
	if cut {
		// What is held cannot vouch for the part that is not.
		input.Validity.EvidenceGaps = append(input.Validity.EvidenceGaps, validityGapLevelStartNotHeld)
		missing = slices.Insert(missing, 0, "Whether the load generators could carry the level's first part, which the controller no longer holds")
	}
	reading = rcaProvisionalReading(run, input, p.analyze(input, rca.DefaultParams, budgeter), missing, p.now())
	if cut {
		from := reading.Level.Start
		switch {
		case reading.State == rcaProvisionalReadingState:
			reading.Level.ReadFrom = &from
		case reading.SkippedReason != rcaProvisionalNoRoom:
			reading = rcaProvisionalUnread(run, level, reading.MissingEvidence, rcaProvisionalStartGone, p.now())
		}
		reading.Level.Start = followed.Start.UTC()
	}
	return reading, true
}

// enabled reports whether a project computes and shows root-cause analyses. A
// failed read of its settings is an error, not a project that turned them off.
func (p *rcaProvisionalService) enabled(ctx context.Context, project string) (bool, error) {
	on := func(gates AnalysisGates) bool { return gates.RootCause.Enabled && gates.RootCause.Present }
	gates := analysisGatesFromEnv(project)
	if on(gates) || project == "" {
		return on(gates), nil
	}
	ctx, cancel := context.WithTimeout(ctx, rcaProvisionalGateTimeout)
	defer cancel()
	var stored *storage.Project
	var err error
	switch getter := p.server.store.(type) {
	case interface {
		GetProjectContext(context.Context, string) (*storage.Project, error)
	}:
		stored, err = getter.GetProjectContext(ctx, project)
	case projectGetter:
		stored, err = getter.GetProject(project)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if err == nil && stored != nil {
		gates = combineAnalysisGates(gates, analysisGatesFromSettings(stored.Settings.Analysis))
	}
	return on(gates), nil
}

// hold numbers a reading and keeps it with the run's latest.
func (p *rcaProvisionalService) hold(id string, identity rcaProvisionalIdentity, reading RCAProvisionalReading) (RCAProvisionalReading, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	run := p.runs[id]
	if run == nil || run.identity != identity {
		return reading, false
	}
	run.sequence++
	reading.Sequence = run.sequence
	run.levelEnd, run.updated = reading.Level.End, reading.ComputedAt
	run.readings = append([]RCAProvisionalReading{reading}, run.readings[:min(len(run.readings), maxRCAProvisionalReadings-1)]...)
	for {
		held, oldest := 0, (*rcaProvisionalRun)(nil)
		for _, other := range p.runs {
			if len(other.readings) == 0 {
				continue
			}
			if held++; other != run && (oldest == nil || other.updated.Before(oldest.updated)) {
				oldest = other
			}
		}
		if held <= maxRCAProvisionalRuns || oldest == nil {
			return reading, true
		}
		oldest.readings = nil
	}
}

// rcaProvisionalStatus is what decides whether a run's readings are kept.
type rcaProvisionalStatus struct {
	project         string
	identity        rcaProvisionalIdentity
	owned, terminal bool
	ended           time.Time
}

// rcaProvisionalEndedHere reports whether an ended run's readings, if there are
// any, are this controller's: it would have been the one to drive the run.
func (tr *TestRunner) rcaProvisionalEndedHere(test *ManagedTest) bool {
	return tr.isExecutionLeader() && tr.runnerExecutionSlot() == test.executionSlot
}

func (tr *TestRunner) rcaProvisionalStatus(id string) (rcaProvisionalStatus, bool) {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	test := tr.tests[id]
	if test == nil {
		return rcaProvisionalStatus{}, false
	}
	out := rcaProvisionalStatus{project: normalizeProjectID(test.ProjectID), identity: rcaProvisionalIdentityOf(test), owned: tr.rcaProvisionalEndedHere(test), terminal: isTerminalTestStatus(test.Status)}
	if !out.terminal {
		out.owned = tr.isAdmittedOwnerOfSlot(managedTestEffectiveOwnerSlot(test))
	} else if test.EndedAt != nil {
		out.ended = *test.EndedAt
	}
	return out, true
}

// sweep drops what is held of runs that are gone, were started again, moved to
// another controller, ended a while ago or whose project turned the feature
// off. What a run's own analysis replaced goes when it is next asked for, or in
// time with the rest. It also lines up the levels that wait to be tried again.
func (p *rcaProvisionalService) sweep(ctx context.Context) {
	p.mu.Lock()
	ids := slices.Collect(maps.Keys(p.runs))
	p.mu.Unlock()
	// First what needs no store, which may not answer.
	statuses := map[string]rcaProvisionalStatus{}
	for _, id := range ids {
		status, ok := p.server.runner.rcaProvisionalStatus(id)
		p.readings(id, status, ok)
		if ok {
			statuses[id] = status
		}
	}
	off := map[string]bool{}
	for id, status := range statuses {
		disabled, asked := off[status.project]
		if !asked {
			on, err := p.enabled(ctx, status.project)
			// Not knowing is no reason to drop them.
			disabled = err == nil && !on
			off[status.project] = disabled
		}
		if disabled {
			p.readings(id, status, false)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, run := range p.runs {
		p.lineUpLocked(id, run)
	}
}

// readings returns what is held of a run, dropping it when keep is false or its
// status says it is no longer the run's, or no longer this controller's.
func (p *rcaProvisionalService) readings(id string, status rcaProvisionalStatus, keep bool) []RCAProvisionalReading {
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	run := p.runs[id]
	if run == nil {
		return nil
	}
	if status.terminal && run.ended.IsZero() {
		if run.ended = status.ended; run.ended.IsZero() {
			run.ended = now
		}
	}
	if !keep || !status.owned || run.identity != status.identity || status.terminal && (len(run.readings) == 0 || now.Sub(run.ended) >= rcaProvisionalRetention) {
		p.dropLocked(id)
		return nil
	}
	return slices.Clone(run.readings)
}

// dropLocked forgets a run. The caller holds p.mu.
func (p *rcaProvisionalService) dropLocked(id string) {
	delete(p.runs, id)
	p.queue = slices.DeleteFunc(p.queue, func(queued string) bool { return queued == id })
}

// handleGetRCAProvisional returns the provisional readings this controller holds
// of a run, for a viewer who opens or reconnects to it.
func (s *Server) handleGetRCAProvisional(w http.ResponseWriter, r *http.Request) {
	test, ok := s.archiveDomainService().GetTestSummary(r.PathValue("id"))
	if !ok || test == nil {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	out := RCAProvisionalResponse{SchemaVersion: rcaProvisionalSchema, Readings: []RCAProvisionalReading{}}
	service, project := s.rcaProvisional, normalizeProjectID(test.ProjectID)
	status, held := s.runner.rcaProvisionalStatus(test.ID)
	enabled, err := service.enabled(r.Context(), project)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "project settings unavailable")
		return
	}
	if !enabled {
		service.readings(test.ID, status, false)
		out.Reason = rcaProvisionalDisabled
		writeJSON(w, http.StatusOK, out)
		return
	}
	if store, ok := s.store.(storage.RCAStore); ok {
		latest, err := store.LatestCompletedRCAAnalysis(project, test.ID)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "root-cause analyses unavailable")
			return
		}
		if latest != nil {
			service.readings(test.ID, status, false)
			out.Reason = rcaProvisionalReplaced
			writeJSON(w, http.StatusOK, out)
			return
		}
	}
	if readings := service.readings(test.ID, status, held); len(readings) > 0 {
		out.Available, out.Readings = true, readings
	}
	ended := isTerminalTestStatus(test.Status)
	switch {
	case ended && s.runner.rcaProvisionalEndedHere(test):
		out.Reason = rcaProvisionalEnded
	case ended, !held, !status.owned:
		out.Reason = rcaProvisionalNotHeld
	case !out.Available:
		out.Reason = rcaProvisionalNoneYet
	}
	writeJSON(w, http.StatusOK, out)
}

// rcaProvisionalAlwaysMissing is what no reading of a run in progress has.
var rcaProvisionalAlwaysMissing = []string{
	"Comparison with a baseline run",
	"Comparison with the run's other loads: a change that came with the load step, or in this level's first intervals, may not be found",
	"Request-level evidence: calls, dependencies, errors and phases",
	"Approved system mappings",
	"Monitor events, logs and traces, such as restarts, deployments and alerts",
	"Monitor data that arrives later",
}

// Why a level was not read.
const (
	rcaProvisionalNoRoom     = "The controller did not have the time or memory to read this level."
	rcaProvisionalTooLittle  = "This level had too few intervals, or too little evidence, for a change in it to be found."
	rcaProvisionalStartGone  = "The controller no longer holds the first part of this level, so it cannot tell whether anything changed in it."
	rcaProvisionalUnjudgedIs = "Too few intervals in this level for a change to be found: "
	// It claims no more than was read: the level's start may be gone, and a
	// monitor is not read back to the run's start.
	rcaProvisionalUnmeasured = "No usable value in what was read of this level: "
)

// rcaProvisionalUnread is the reading of a level that was not read.
func rcaProvisionalUnread(run rcaProvisionalSnapshot, level rca.LoadLevel, missing []string, reason string, now time.Time) RCAProvisionalReading {
	if missing == nil {
		missing = slices.Clone(rcaProvisionalAlwaysMissing)
	}
	return RCAProvisionalReading{
		SchemaVersion: rcaProvisionalSchema, Label: "Provisional", TestID: run.id, ProjectID: run.project, Generation: run.identity.generation,
		State: rcaProvisionalSkipped, SkippedReason: reason,
		Level:           RCAProvisionalLevel{Start: level.Start.UTC(), End: level.End.UTC(), VUsers: level.VUsers, Rate: level.Rate, Label: rcaProvisionalLevelText(level)},
		EvidenceThrough: level.End.UTC(), ComputedAt: now.UTC(),
		Changes: []RCAProvisionalChange{}, PossibleExplanations: []RCAProvisionalExplanation{}, MissingEvidence: missing,
	}
}

// rcaProvisionalNames lists the first names of a missing-evidence line and counts
// the rest.
func rcaProvisionalNames(ids []string, title func(string) string) string {
	names := make([]string, 0, maxRCAProvisionalNamed+1)
	for _, id := range ids[:min(len(ids), maxRCAProvisionalNamed)] {
		names = append(names, title(id))
	}
	if left := len(ids) - len(names); left > 0 {
		names = append(names, strconv.Itoa(left)+" more")
	}
	return strings.Join(names, ", ")
}

// rcaProvisionalNotJudged says what of a level the engine did not judge, or
// judged with less than it was given.
func rcaProvisionalNotJudged(result rca.ProvisionalResult) []string {
	var out []string
	if len(result.Unjudged) > 0 {
		out = append(out, rcaProvisionalUnjudgedIs+rcaProvisionalNames(result.Unjudged, rcaSeriesTitle))
	}
	if len(result.Unmeasured) > 0 {
		out = append(out, rcaProvisionalUnmeasured+rcaProvisionalNames(result.Unmeasured, rcaSeriesTitle))
	}
	for _, l := range result.Limitations {
		switch l.Code {
		case rca.LimitationSeriesCoarsened, rca.LimitationAnomaliesTruncated, rca.LimitationCumulativeExcluded, rca.LimitationFDRNotApplied, rca.LimitationFDRCorrelated, rca.LimitationGraphTruncated:
			out = append(out, rcaLimitationText(l))
		}
		// The rest is said by Unjudged and the lines every reading has, or is of
		// what no reading shows.
	}
	return out
}

// rcaProvisionalReading puts an engine result in words, within its bounds.
func rcaProvisionalReading(run rcaProvisionalSnapshot, input rca.ProvisionalInput, result rca.ProvisionalResult, missing []string, now time.Time) RCAProvisionalReading {
	missing = slices.Concat(rcaProvisionalAlwaysMissing, rcaProvisionalNotJudged(result), missing)
	if len(missing) > maxRCAProvisionalMissing {
		left := len(missing) - maxRCAProvisionalMissing + 1
		missing = append(missing[:maxRCAProvisionalMissing-1], strconv.Itoa(left)+" more")
	}
	switch result.Skipped {
	case "":
	case rca.ProvisionalOverBudget:
		return rcaProvisionalUnread(run, input.Level, missing, rcaProvisionalNoRoom, now).bounded()
	default:
		return rcaProvisionalUnread(run, input.Level, missing, rcaProvisionalTooLittle, now).bounded()
	}
	out := rcaProvisionalUnread(run, input.Level, missing, "", now)
	out.State = rcaProvisionalNothingFound
	out.Validity = &RCAProvisionalValidity{Verdict: result.Validity.Verdict, Reasons: rcaValidityReasonTexts(result.Validity.Reasons)}
	anomalies := map[string]rca.Anomaly{}
	var moved []rca.Anomaly
	for _, a := range result.Changes {
		anomalies[a.ID] = a
		if a.Role != rca.RoleDetail && a.Role != rca.RoleContext {
			moved = append(moved, a)
		}
	}
	first := 0
	for i, may := range rca.MayBeFirst(moved) {
		if may {
			first++
		}
		if len(out.Changes) == maxRCAProvisionalChanges {
			out.MoreChanges++
			continue
		}
		out.Changes = append(out.Changes, rcaProvisionalChange(moved[i], may))
	}
	out.OrderUnclear = first > 1
	if len(out.Changes) == 0 {
		return out.bounded()
	}
	out.State = rcaProvisionalReadingState
	words := rcaProvisionalSeriesWords(input)
	for _, h := range result.Hypotheses[:min(len(result.Hypotheses), maxRCAProvisionalExplanations)] {
		explanation := RCAProvisionalExplanation{Title: rcaSignatureTitle(h.Signature), Confidence: rca.ConfidenceLow, Reasons: []string{}, Evidence: []string{}}
		for _, reason := range h.ConfidenceReasons {
			explanation.Reasons = append(explanation.Reasons, rcaCapDated(words.say(reason, rcaReasonText), h.ConfidenceCap))
		}
		for _, step := range h.Chain {
			if a, ok := anomalies[step.From]; ok {
				explanation.Evidence = appendUniqueStrings(explanation.Evidence, rcaSeriesTitle(a.Series)+" ("+rcaEffectText(a)+")")
			}
		}
		out.PossibleExplanations = append(out.PossibleExplanations, explanation)
	}
	return out.bounded()
}

// rcaProvisionalChange puts an anomaly in words. Its pattern is given apart, for
// what a reader is told happened depends on it.
func rcaProvisionalChange(a rca.Anomaly, mayBeFirst bool) RCAProvisionalChange {
	out := RCAProvisionalChange{Title: rcaSeriesTitle(a.Series), Direction: a.Direction, Pattern: a.Pattern, Onset: a.Onset.UTC(), OnsetUncertaintyMs: a.OnsetUncertainty.Milliseconds(), MayBeFirst: mayBeFirst}
	a.Pattern = ""
	if out.Pattern == rca.PatternDispersion {
		// The sign of the change is the side it strayed to more.
		a.Effect = math.Abs(a.Effect)
		out.Amount = rcaEffectText(a) + " spread"
		return out
	}
	out.Amount = rcaEffectText(a)
	return out
}

// rcaProvisionalLevelText names a level by its load.
func rcaProvisionalLevelText(level rca.LoadLevel) string {
	number := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	var parts []string
	if level.VUsers > 0 {
		parts = append(parts, number(level.VUsers)+" VUsers")
	}
	if level.Rate > 0 {
		parts = append(parts, number(level.Rate)+"/s")
	}
	return strings.Join(parts, ", ")
}

// bounded cuts a reading to maxRCAProvisionalBytes: its text first, then its
// explanations, then its changes.
func (r RCAProvisionalReading) bounded() RCAProvisionalReading {
	fits := func() bool {
		data, err := json.Marshal(r)
		return err == nil && len(data) <= maxRCAProvisionalBytes
	}
	for _, runes := range []int{400, 120} {
		if fits() {
			return r
		}
		r.cutText(runes)
	}
	for !fits() && len(r.PossibleExplanations) > 0 {
		r.PossibleExplanations = r.PossibleExplanations[:len(r.PossibleExplanations)-1]
	}
	for !fits() && len(r.Changes) > 0 {
		r.Changes = r.Changes[:len(r.Changes)-1]
		r.MoreChanges++
	}
	return r
}

// cutText shortens every text to runes and every list of them to ten.
func (r *RCAProvisionalReading) cutText(runes int) {
	cut := func(text string) string {
		if all := []rune(text); len(all) > runes {
			return string(all[:runes-1]) + "…"
		}
		return text
	}
	list := func(texts []string) []string {
		out := make([]string, 0, min(len(texts), 10))
		for _, text := range texts[:min(len(texts), 10)] {
			out = append(out, cut(text))
		}
		return out
	}
	r.MissingEvidence = list(r.MissingEvidence)
	if r.Validity != nil {
		r.Validity.Reasons = list(r.Validity.Reasons)
	}
	for i := range r.Changes {
		r.Changes[i].Title = cut(r.Changes[i].Title)
	}
	for i := range r.PossibleExplanations {
		e := &r.PossibleExplanations[i]
		e.Title, e.Reasons, e.Evidence = cut(e.Title), list(e.Reasons), list(e.Evidence)
	}
}
