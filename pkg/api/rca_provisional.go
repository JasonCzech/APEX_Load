package api

import (
	"context"
	"encoding/json"
	"log/slog"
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
	maxRCAProvisionalMissing      = 12
	maxRCAProvisionalBytes        = 32 << 10
	rcaProvisionalRetention       = 30 * time.Minute
	rcaProvisionalSweepInterval   = time.Minute
)

// defaultRCAProvisionalBudget bounds one pass, its evidence reads included.
var defaultRCAProvisionalBudget = rca.Budget{
	MaxSeries: 300, MaxSeriesPoints: 3600, MaxExemplars: 1, MaxGraphNodes: 500, MaxGraphEdges: 2000,
	MaxWallTime: 5 * time.Second, MaxHeapBytes: 64 << 20,
}

// RCAProvisionalResponse are the provisional readings of a run.
type RCAProvisionalResponse struct {
	SchemaVersion string `json:"schema_version"`
	Available     bool   `json:"available"`
	// Reason is disabled, none_yet, not_held_here, replaced or ended; with
	// readings it is empty or ended.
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
	// Changes are what moved in the level, first to last; MoreChanges counts
	// the later ones left out.
	Changes              []RCAProvisionalChange      `json:"changes"`
	MoreChanges          int                         `json:"more_changes,omitempty"`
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
}

// RCAProvisionalValidity says whether the load generators could carry the level.
type RCAProvisionalValidity struct {
	Verdict string   `json:"verdict"`
	Reasons []string `json:"reasons"`
}

// RCAProvisionalChange is one measurement that moved.
type RCAProvisionalChange struct {
	Title     string    `json:"title"`
	Direction string    `json:"direction"`
	Amount    string    `json:"amount"`
	Onset     time.Time `json:"onset"`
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
	// Test seams; production uses the clock, the process's heap and the engine.
	now     func() time.Time
	elapsed func() time.Time
	heap    func() uint64
	analyze func(rca.ProvisionalInput, rca.Params, *rca.Budgeter) rca.ProvisionalResult

	wake chan struct{}

	// mu guards the fields below and is held only to read or change them: never
	// with the runner's lock, nor while evidence is read, analyzed or sent.
	mu      sync.Mutex
	runs    map[string]*rcaProvisionalRun
	queue   []string
	skipped int64 // boundaries the full queue had no room for
}

// rcaProvisionalRun is what is known of one execution of a run.
type rcaProvisionalRun struct {
	identity rcaProvisionalIdentity
	// sampled, last and active are the previous interval's.
	sampled      bool
	last         time.Time
	active       float64
	vusers, rate steadySpan
	// boundary is the end of a level nobody has read yet, zero when none.
	boundary time.Time
	// levelEnd is the end of the last level read.
	levelEnd time.Time
	sequence int64
	readings []RCAProvisionalReading // newest first
	updated  time.Time
	ended    time.Time // when the run was first seen to have ended
}

func newRCAProvisionalService(server *Server) *rcaProvisionalService {
	return &rcaProvisionalService{
		server: server, budget: defaultRCAProvisionalBudget, limits: defaultRCAProvisionalLimits,
		now: time.Now, elapsed: time.Now, heap: rca.LiveHeapBytes, analyze: rca.AnalyzeProvisional,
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
	if !s.launchBackground(func() { service.work(ctx) }) {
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

func (p *rcaProvisionalService) work(ctx context.Context) {
	sweep := time.NewTicker(rcaProvisionalSweepInterval)
	defer sweep.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sweep.C:
			p.sweep()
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
	boundary := 0.0
	for _, axis := range []struct {
		span *steadySpan
		load float64
	}{{&run.vusers, float64(sample.vusers)}, {&run.rate, sample.rate}} {
		usable := steadyIntervalUsable(estimated, paused, duration, axis.load, sample.vusers)
		if !usable || axis.span.ends(end-duration, duration, axis.load) {
			if axis.span.end-axis.span.start >= steadySettleSeconds+steadyMinimumSeconds {
				boundary = max(boundary, axis.span.end)
			}
			*axis.span = steadySpan{}
		}
		if usable {
			axis.span.add(end-duration, duration, axis.load)
		}
	}
	if boundary <= 0 {
		return
	}
	if run.boundary.IsZero() {
		if len(p.queue) >= maxRCAProvisionalQueue {
			p.skipped++
			return
		}
		p.queue = append(p.queue, sample.id)
	}
	// A newer level takes the place of one still waiting.
	run.boundary = time.UnixMicro(sample.identity.started + int64(boundary*1e6)).UTC()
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
	if run == nil || run.boundary.IsZero() {
		p.mu.Unlock()
		return true
	}
	identity, boundary, last := run.identity, run.boundary, run.levelEnd
	run.boundary = time.Time{}
	p.mu.Unlock()
	p.read(ctx, id, identity, boundary, last)
	return true
}

// read reads the level that ended at boundary, if the run's intervals confirm
// there was one, and holds and sends the reading. A run that is no longer this
// controller's to read, or whose project turned the feature off, is left alone.
func (p *rcaProvisionalService) read(ctx context.Context, id string, identity rcaProvisionalIdentity, boundary, last time.Time) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("provisional reading panicked", "test_id", id, "panic", recovered)
		}
	}()
	runner := p.server.runner
	run, ok := runner.rcaProvisionalSnapshot(id)
	if !ok || run.identity != identity || !p.enabled(run.project) {
		return
	}
	budgeter := rca.NewBudgeter(p.budget, p.elapsed, p.heap)
	ctx, cancel := context.WithTimeout(ctx, p.budget.MaxWallTime)
	defer cancel()
	summaries := run.summaries()
	level, levels, ok := rcaProvisionalLevel(archiveLoadLevels(summaries, run.started, archiveArrivalModel(run.workload)), boundary, last)
	if !ok {
		return
	}
	kinds, _, err := loadRCAMetricKinds(p.server.store, run.project)
	input, missing := rcaProvisionalInput(ctx, run, summaries, level, levels, runner.metricSLALiveSources(), kinds, p.limits, p.budget, budgeter)
	if err != nil {
		missing = append(missing, "The project's decisions on what its metrics measure: they could not be read")
	}
	result := p.analyze(input, rca.DefaultParams, budgeter)
	reading := rcaProvisionalReading(run, input, result, missing, p.now())
	if ctx.Err() == context.Canceled || !runner.rcaProvisionalCurrent(run) || !p.enabled(run.project) {
		return
	}
	if reading, ok = p.hold(id, identity, reading); !ok {
		return
	}
	// No top-level status: clients take one to be the run's.
	runner.hub.BroadcastScopedJSON(run.id, run.project, map[string]any{
		"type": rcaProvisionalMessage, "test_id": run.id, "project_id": run.project, "timestamp": reading.ComputedAt, "data": reading,
	})
}

// enabled reports whether a project computes and shows root-cause analyses.
func (p *rcaProvisionalService) enabled(project string) bool {
	gates := projectAnalysisGates(p.server.store, project).RootCause
	return gates.Enabled && gates.Present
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

func (tr *TestRunner) rcaProvisionalStatus(id string) (rcaProvisionalStatus, bool) {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	test := tr.tests[id]
	if test == nil {
		return rcaProvisionalStatus{}, false
	}
	out := rcaProvisionalStatus{project: normalizeProjectID(test.ProjectID), identity: rcaProvisionalIdentityOf(test), owned: tr.isExecutionLeader(), terminal: isTerminalTestStatus(test.Status)}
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
// time with the rest.
func (p *rcaProvisionalService) sweep() {
	p.mu.Lock()
	ids := make([]string, 0, len(p.runs))
	for id := range p.runs {
		ids = append(ids, id)
	}
	p.mu.Unlock()
	enabled := map[string]bool{}
	for _, id := range ids {
		status, ok := p.server.runner.rcaProvisionalStatus(id)
		if ok {
			on, asked := enabled[status.project]
			if !asked {
				on = p.enabled(status.project)
				enabled[status.project] = on
			}
			ok = on
		}
		p.readings(id, status, ok)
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
	if !service.enabled(project) {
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
	switch {
	case isTerminalTestStatus(test.Status):
		out.Reason = rcaProvisionalEnded
	case !held || !status.owned:
		out.Reason = rcaProvisionalNotHeld
	case !out.Available:
		out.Reason = rcaProvisionalNoneYet
	}
	writeJSON(w, http.StatusOK, out)
}

// rcaProvisionalAlwaysMissing is what no reading of a run in progress has.
var rcaProvisionalAlwaysMissing = []string{
	"Comparison with a baseline run",
	"Request-level evidence: calls, dependencies, errors and phases",
	"Approved system mappings",
	"Monitor data that arrives later",
}

// rcaProvisionalReading puts an engine result in words, within its bounds.
func rcaProvisionalReading(run rcaProvisionalSnapshot, input rca.ProvisionalInput, result rca.ProvisionalResult, missing []string, now time.Time) RCAProvisionalReading {
	level := input.Level
	out := RCAProvisionalReading{
		SchemaVersion: rcaProvisionalSchema, Label: "Provisional", TestID: run.id, ProjectID: run.project, Generation: run.identity.generation,
		State:           rcaProvisionalNothingFound,
		Level:           RCAProvisionalLevel{Start: level.Start.UTC(), End: level.End.UTC(), VUsers: level.VUsers, Rate: level.Rate, Label: rcaProvisionalLevelText(level)},
		EvidenceThrough: level.End.UTC(), ComputedAt: now.UTC(),
		Changes: []RCAProvisionalChange{}, PossibleExplanations: []RCAProvisionalExplanation{},
		MissingEvidence: slices.Concat(rcaProvisionalAlwaysMissing, missing),
	}
	if len(out.MissingEvidence) > maxRCAProvisionalMissing {
		left := len(out.MissingEvidence) - maxRCAProvisionalMissing + 1
		out.MissingEvidence = append(out.MissingEvidence[:maxRCAProvisionalMissing-1], strconv.Itoa(left)+" more")
	}
	switch result.Skipped {
	case "":
	case rca.ProvisionalOverBudget:
		out.State, out.SkippedReason = rcaProvisionalSkipped, "The controller did not have the time or memory to read this level."
		return out.bounded()
	default:
		out.State, out.SkippedReason = rcaProvisionalSkipped, "This level had too little evidence to read."
		return out.bounded()
	}
	out.Validity = &RCAProvisionalValidity{Verdict: result.Validity.Verdict, Reasons: rcaValidityReasonTexts(result.Validity.Reasons)}
	anomalies := map[string]rca.Anomaly{}
	for _, a := range result.Changes {
		anomalies[a.ID] = a
		if a.Role == rca.RoleDetail || a.Role == rca.RoleContext {
			continue
		}
		if len(out.Changes) == maxRCAProvisionalChanges {
			out.MoreChanges++
			continue
		}
		out.Changes = append(out.Changes, RCAProvisionalChange{Title: rcaSeriesTitle(a.Series), Direction: a.Direction, Amount: rcaEffectText(a), Onset: a.Onset.UTC()})
	}
	if len(out.Changes) == 0 {
		return out.bounded()
	}
	out.State = rcaProvisionalReadingState
	words := rcaProvisionalSeriesWords(input)
	for _, h := range result.Hypotheses[:min(len(result.Hypotheses), maxRCAProvisionalExplanations)] {
		explanation := RCAProvisionalExplanation{Title: rcaSignatureTitle(h.Signature), Confidence: rca.ConfidenceLow, Reasons: []string{}, Evidence: []string{}}
		for _, reason := range h.ConfidenceReasons {
			explanation.Reasons = append(explanation.Reasons, words.say(reason, rcaReasonText))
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
