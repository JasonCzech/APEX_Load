package api

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/runcontract"
	"github.com/jasonczech/apexload/pkg/storage"
)

// A provisional metric SLA evaluation judges an active run's frozen SLAs on
// the evidence collected so far. It is a display aid: it is never written to
// the run, never sets or reads sla_breached, never alerts and never stops a
// run. The run-end evaluation (persistRunMetricSLAs) is the only verdict.

// metricSLALiveLimits bounds one replica's provisional evaluations.
type metricSLALiveLimits struct {
	// ttl is how long a computed answer is served before it is refreshed.
	ttl time.Duration
	// idle evicts a run nobody has asked about for this long.
	idle time.Duration
	// entries is the most runs cached at once.
	entries int
	// latencyRows is the most interval rows one refresh reads.
	latencyRows int
	// receipts is the most monitor batch receipts one refresh reads, shared
	// evenly among the run's collector jobs.
	receipts int
	// work is the wall time one refresh spends reading evidence. Provider
	// scans get their share of it (1/metricSLALiveProviderWorkShare) from when
	// they begin, so a refresh with provider sources may run up to that share
	// longer.
	work time.Duration
	// providerPoints is the most points of SLA metrics one refresh re-scans
	// per provider source, and the most it retains in all. A source is also
	// over budget once a refresh has scanned metricSLALiveProviderScanFactor
	// times this many of its points of any metric.
	providerPoints int
	// refreshSlots is the most refreshes this replica runs at once, across all
	// runs; a request that finds none free is answered from what it has.
	refreshSlots int
}

// metricSLALiveProviderScanFactor bounds the points of any metric one refresh
// pages through per provider source, as a multiple of the SLA point budget:
// points of metrics no SLA names cost a read even though they are not kept.
const metricSLALiveProviderScanFactor = 4

// metricSLALiveProviderWorkShare is the share of a refresh's work budget kept
// for provider scans when the run has provider sources: collector batches
// are read first and must not use it all.
const metricSLALiveProviderWorkShare = 2 // 1/2

// metricSLALiveProviderMaxTimeouts is how many consecutive refreshes may run
// out of time while scanning one provider source before it is set aside like
// a source over the point budget.
const metricSLALiveProviderMaxTimeouts = 3

// A provider scan cut by the work budget counts as a time-out against its
// source only when the scan itself ran for at least
// 1/metricSLALiveProviderOwnScanShare of the provider time share (and at
// least metricSLALiveProviderOwnScanFloor, within that share). A shorter scan
// was starved by work done before it, which is not the source's own cost.
const (
	metricSLALiveProviderOwnScanShare = 4 // 1/4
	metricSLALiveProviderOwnScanFloor = 10 * time.Millisecond
)

// metricSLALiveSpacingGaps is how many probe gaps of a target are seen before
// its coverage bucket is sized; metricSLALiveMaxPendingRows bounds the rows
// held back meanwhile.
const (
	metricSLALiveSpacingGaps    = 3
	metricSLALiveMaxPendingRows = 600
)

func defaultMetricSLALiveLimits() metricSLALiveLimits {
	return metricSLALiveLimits{ttl: 10 * time.Second, idle: 5 * time.Minute, entries: 64, latencyRows: 3600, receipts: 200, work: 2 * time.Second, providerPoints: 50000, refreshSlots: 4}
}

// metricSLALiveHorizon stands in for the unknown end of an active run when
// windows are opened; every series is judged up to its evidence watermark.
const metricSLALiveHorizon = 50 * 365 * 24 * time.Hour

const metricSLALiveWindowPendingMessage = "the SLA window has not opened yet"

// metricSLALiveMonitorStore is the read-only part of the monitor store a
// provisional evaluation uses.
type metricSLALiveMonitorStore interface {
	ListRunMonitorJobs(project, run string) ([]storage.RunMonitorJob, error)
	ListMonitorBatchReceipts(project, run string, afterJob string, afterSequence int64, limit int) ([]storage.MonitorBatchReceipt, error)
}

// metricSLALiveSources are the evidence readers of a provisional evaluation.
// Any of them may be nil: the evidence is then unavailable on this replica.
type metricSLALiveSources struct {
	latency storage.RunLatencyReader
	// device reads the run's interval rows with their device summaries.
	device storage.RunDeviceReader
	// retainedFrom returns the oldest interval row the store retains for the
	// run, and true once older rows may have been trimmed.
	retainedFrom    func(ctx context.Context, testID string) (time.Time, bool, error)
	monitors        metricSLALiveMonitorStore
	readEvidence    func(ctx context.Context, project, run string, receipt storage.MonitorBatchReceipt) (analysis.MonitorEvidenceEnvelope, error)
	canonicalPoints func(ctx context.Context, project, run, source, after string, limit int) (canonicalMonitorPage, error)
}

// metricSLALiveRun identifies one incarnation of an active run.
type metricSLALiveRun struct {
	project, id     string
	start           time.Time
	metricsInterval int
	slas            []analysis.ResolvedMetricSLA
	// deviceObservers is set when the run has a device observer group.
	deviceObservers bool
}

func (r metricSLALiveRun) key() string {
	return r.id + "\x00" + strconv.FormatInt(r.start.UnixNano(), 10)
}

// metricSLALiveCache holds one replica's provisional evaluations, one entry
// per run incarnation. Entries refresh at most once per ttl; concurrent
// requests for a run share one refresh.
type metricSLALiveCache struct {
	mu      sync.Mutex
	entries map[string]*metricSLALiveEntry
	limits  metricSLALiveLimits
	now     func() time.Time
	// slots bounds concurrent refreshes across runs: with more polled runs
	// than entries every poll is a cold start, which must not pile up.
	slots chan struct{}
}

type metricSLALiveEntry struct {
	testID     string
	lastAccess time.Time // guarded by the cache's mu

	mu          sync.Mutex // held for a refresh: the single flight
	state       *metricSLALiveState
	computedAt  time.Time
	results     []analysis.MetricSLAResult
	provisional runcontract.MetricSLAProvisional
}

func newMetricSLALiveCache() *metricSLALiveCache {
	limits := defaultMetricSLALiveLimits()
	return &metricSLALiveCache{entries: map[string]*metricSLALiveEntry{}, limits: limits, now: time.Now, slots: make(chan struct{}, limits.refreshSlots)}
}

// evaluate returns the run's provisional results, refreshing them when the
// cached answer is older than the ttl.
func (c *metricSLALiveCache) evaluate(ctx context.Context, run metricSLALiveRun, sources metricSLALiveSources) ([]analysis.MetricSLAResult, runcontract.MetricSLAProvisional) {
	entry := c.entry(run)
	entry.mu.Lock()
	defer entry.mu.Unlock()
	now := c.now()
	if entry.state == nil || now.Sub(entry.computedAt) >= c.limits.ttl {
		select {
		case c.slots <- struct{}{}:
			defer func() { <-c.slots }()
		default:
			// Every refresh slot is busy: never wait for one. The last
			// answer stands (refreshed on a later request); with none, the
			// frozen set is reported alone and the answer is incomplete.
			if entry.state == nil {
				return nil, runcontract.MetricSLAProvisional{Complete: false, ComputedAt: now.UTC()}
			}
			return analysis.CloneMetricSLAResults(entry.results), cloneMetricSLAProvisional(entry.provisional)
		}
		if entry.state == nil {
			entry.state = newMetricSLALiveState(run)
		}
		entry.results, entry.provisional = entry.state.refresh(ctx, sources, c.limits, c.now)
		entry.computedAt = entry.provisional.ComputedAt
	}
	return analysis.CloneMetricSLAResults(entry.results), cloneMetricSLAProvisional(entry.provisional)
}

func cloneMetricSLAProvisional(p runcontract.MetricSLAProvisional) runcontract.MetricSLAProvisional {
	p.EvaluatedThrough = cloneTimePtr(p.EvaluatedThrough)
	p.EvidenceFrom = cloneTimePtr(p.EvidenceFrom)
	return p
}

// entry returns the run's entry, creating it and evicting idle, superseded
// and (over the bound) least recently used entries.
func (c *metricSLALiveCache) entry(run metricSLALiveRun) *metricSLALiveEntry {
	key := run.key()
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		if k == key {
			continue
		}
		// An older incarnation of this run, or a run nobody asks about.
		if e.testID == run.id || now.Sub(e.lastAccess) >= c.limits.idle {
			delete(c.entries, k)
		}
	}
	entry := c.entries[key]
	if entry == nil {
		for len(c.entries) >= c.limits.entries {
			oldest := ""
			for k, e := range c.entries {
				if oldest == "" || e.lastAccess.Before(c.entries[oldest].lastAccess) {
					oldest = k
				}
			}
			delete(c.entries, oldest)
		}
		entry = &metricSLALiveEntry{testID: run.id}
		c.entries[key] = entry
	}
	entry.lastAccess = now
	return entry
}

// evict drops every entry of a run; called once the run is terminal. Runs
// nobody has asked about for the idle period go with it, so a replica that
// stops receiving live requests does not keep their state.
func (c *metricSLALiveCache) evict(testID string) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		if e.testID == testID || now.Sub(e.lastAccess) >= c.limits.idle {
			delete(c.entries, k)
		}
	}
}

func (c *metricSLALiveCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// metricSLALiveState is one run's incremental evidence: accumulators and the
// cursors that say how far each evidence stream has been read.
type metricSLALiveState struct {
	run                               metricSLALiveRun
	latencyIdx, monitorIdx, deviceIdx []int

	latency *metricSLALatencyEvidence
	spacing *metricSLAProbeSpacing
	// latencyCursor is where the next latency read resumes.
	latencyCursor  storage.RunLatencyCursor
	latencyStarted bool
	// latencyPending holds rows read but not yet judged: rows wait while a
	// target in them has not had its coverage bucket sized.
	latencyPending []metricSLALatencyRow
	// latencyHole is set once a retained row could not be decoded: the row is
	// passed over, latency SLAs are not evaluated (as at run end, which does
	// not judge around an unreadable row) and the answer stays incomplete.
	latencyHole  bool
	evidenceFrom time.Time
	partial      bool
	// evaluatedThrough is the latest evaluated_through answered, which a
	// later answer never goes below.
	evaluatedThrough time.Time

	monitor *metricSLAMonitorEvidence
	// receiptCursor is, per collector job, the last receipt sequence read.
	receiptCursor map[string]int64
	// sampleWatermark is, per collector source, its newest accepted sample.
	sampleWatermark map[string]time.Time
	// refreshes counts refreshes, to rotate which collector job is read first.
	refreshes int
	// caughtUp marks collector jobs whose accepted batches have all been read
	// at least once.
	caughtUp map[string]bool
	// overBudget is, per provider source set aside (over the provisional
	// point budget, or out of time on metricSLALiveProviderMaxTimeouts
	// consecutive refreshes), the SLAs it held back and why. Such a source
	// only grows: it is not scanned again, and those SLAs are judged when the
	// run ends.
	overBudget map[string]metricSLALiveSetAside
	// providerTimeouts counts, per provider source, the refreshes whose own
	// scan of it ran out of time since its last completed scan, over-budget
	// outcome or read error. A refresh that starved the source (the budget
	// was spent before its scan had its minimum share) leaves it unchanged.
	providerTimeouts map[string]int
	// monitorsUnread is set when the run's monitor jobs could not be listed
	// in this refresh: every monitor SLA is held back.
	monitorsUnread bool
	// latencyUnread is set when this refresh could not read route latency rows
	// (the read failed, or this replica has no reader). While no probe has
	// been read, nothing is known about route latency: every latency SLA is
	// held back rather than called not applicable.
	latencyUnread bool

	device *metricSLADeviceEvidence
	// deviceCursor is where the next device row read resumes, and
	// deviceLastAt the newest row judged (a row read twice is skipped).
	deviceCursor  storage.RunLatencyCursor
	deviceLastAt  time.Time
	deviceStarted bool
	// deviceHole is set once a retained row's device summary could not be
	// decoded; deviceUnread when this refresh could not read device rows.
	deviceHole   bool
	deviceUnread bool
}

// metricSLALiveSetAside is a provider source set aside for the rest of the
// run: every SLA it could carry or had supplied points for, and the message
// they are held with.
type metricSLALiveSetAside struct {
	held    []int
	message string
}

func newMetricSLALiveState(run metricSLALiveRun) *metricSLALiveState {
	st := &metricSLALiveState{run: run, receiptCursor: map[string]int64{}, sampleWatermark: map[string]time.Time{}, caughtUp: map[string]bool{}, overBudget: map[string]metricSLALiveSetAside{}, providerTimeouts: map[string]int{}}
	var latencySLAs, monitorSLAs, deviceSLAs []analysis.ResolvedMetricSLA
	for i, sla := range run.slas {
		switch sla.Family {
		case analysis.MetricSLAFamilyNetworkLatency:
			st.latencyIdx = append(st.latencyIdx, i)
			latencySLAs = append(latencySLAs, sla)
		case analysis.MetricSLAFamilyDevice:
			st.deviceIdx = append(st.deviceIdx, i)
			deviceSLAs = append(deviceSLAs, sla)
		default:
			st.monitorIdx = append(st.monitorIdx, i)
			monitorSLAs = append(monitorSLAs, sla)
		}
	}
	horizon := run.start.Add(metricSLALiveHorizon)
	if len(latencySLAs) > 0 {
		st.latency = newMetricSLALatencyEvidence(latencySLAs, run.start, horizon, metricSLALatencyBucket(run.metricsInterval))
		st.latency.targetBucket = map[string]time.Duration{}
		st.spacing = newMetricSLAProbeSpacing()
		st.spacing.settled = map[string]bool{}
		st.spacing.first = map[string]time.Time{}
	}
	if len(deviceSLAs) > 0 {
		st.device = newMetricSLADeviceEvidence(deviceSLAs, run.deviceObservers, run.start, horizon, metricSLADeviceBucket(run.metricsInterval))
	}
	if len(monitorSLAs) > 0 {
		st.monitor = newMetricSLAMonitorEvidence(monitorSLAs, &RunArchiveManifest{}, run.start, horizon)
		st.monitor.live = &metricSLAMonitorLive{watermark: map[string]time.Time{}, held: make([]string, len(monitorSLAs)), contributed: map[string]bool{}, awaitUntil: map[string]time.Time{}, promUnclean: map[string]map[[2]time.Time]bool{}}
	}
	return st
}

// metricSLALiveWork tracks one refresh's wall-time budget.
type metricSLALiveWork struct {
	now      func() time.Time
	deadline time.Time
	total    time.Duration
}

func (w metricSLALiveWork) spent() bool { return !w.now().Before(w.deadline) }

// refresh reads the evidence that arrived since the last refresh, within the
// limits, and judges every SLA on what has been collected so far. Unreadable
// evidence never fails the refresh: the answer is marked incomplete.
func (st *metricSLALiveState) refresh(ctx context.Context, sources metricSLALiveSources, limits metricSLALiveLimits, clock func() time.Time) ([]analysis.MetricSLAResult, runcontract.MetricSLAProvisional) {
	now := clock().UTC()
	work := metricSLALiveWork{now: clock, deadline: clock().Add(limits.work), total: limits.work}
	complete := true
	if st.latency != nil && !st.refreshLatency(ctx, sources, limits) {
		complete = false
	}
	if st.monitor != nil && !st.refreshMonitors(ctx, sources, limits, work, now) {
		complete = false
	}
	if st.device != nil && st.run.deviceObservers && !st.refreshDevice(ctx, sources, limits) {
		complete = false
	}

	results := make([]analysis.MetricSLAResult, len(st.run.slas))
	budget := analysis.NewMetricSLASeriesBudget()
	// through is the earliest watermark among the evidence streams the
	// results drew on, so no result is presented as fresher than it is.
	var through time.Time
	contributes := func(at time.Time) {
		if !at.IsZero() && (through.IsZero() || at.Before(through)) {
			through = at
		}
	}
	notEvaluated := func(i int, message string) {
		sla := st.run.slas[i]
		results[i] = analysis.MetricSLAResult{SLA: sla, Unit: sla.Unit, Status: analysis.MetricSLAStatusNotEvaluated, Message: message}
	}
	if st.latency != nil {
		for _, at := range st.latency.lastProbe {
			if at.After(st.latency.liveUntil) {
				st.latency.liveUntil = at
			}
		}
		if !st.latencyHole {
			contributes(st.latency.liveUntil)
		}
		// Until the first probe is recorded a default cannot be called not
		// applicable; a run that records none (a distributed run) is, once
		// probes are overdue. Probes read but held back until their spacing
		// is known are not overdue.
		learning := st.latency.probes == 0 && len(st.latencyPending) > 0
		awaiting := st.latency.probes == 0 && now.Before(st.run.start.Add(max(time.Minute, 2*st.latency.bucket)))
		for j, result := range st.latency.results(budget) {
			i := st.latencyIdx[j]
			results[i] = result
			switch {
			case st.latencyHole:
				notEvaluated(i, metricSLALiveLatencyRowUnreadMessage)
			case st.latencyUnread && st.latency.probes == 0:
				// No probe has been read: whether the run records any is
				// unknown, so no default is called not applicable.
				notEvaluated(i, metricSLALiveLatencyUnreadMessage)
			case st.partial && st.latency.until[j].Before(st.evidenceFrom):
				// The window closed before the oldest row this replica can
				// still read.
				notEvaluated(i, metricSLALiveWindowLostMessage)
			case learning && (result.Status == analysis.MetricSLAStatusNotApplicable || result.Status == analysis.MetricSLAStatusNotEvaluated):
				notEvaluated(i, metricSLALiveLearningProbesMessage)
			case awaiting && result.Status == analysis.MetricSLAStatusNotApplicable:
				notEvaluated(i, metricSLALiveAwaitingProbesMessage)
			}
		}
	}
	if st.monitor != nil {
		st.monitor.live.contributed = map[string]bool{}
		st.monitor.live.now = now
		for j, result := range st.monitor.results(budget) {
			i := st.monitorIdx[j]
			results[i] = result
			switch {
			case st.monitorsUnread:
				notEvaluated(i, metricSLALiveCollectorUnreadMessage)
			case result.Status == analysis.MetricSLAStatusNotApplicable && st.monitor.awaitingFirstEvidence(st.monitor.slas[j].MetricSLA, now):
				notEvaluated(i, metricSLALiveAwaitingMonitorMessage)
			}
		}
		if st.monitorsUnread {
			// Every monitor result was held back: none drew on a source.
			st.monitor.live.contributed = map[string]bool{}
		}
		for source := range st.monitor.live.contributed {
			contributes(st.monitor.live.watermark[source])
		}
		// Provider points are re-read on every refresh; none are kept between
		// refreshes.
		st.monitor.points = nil
	}
	if st.device != nil {
		if !st.deviceHole && len(st.device.labels) > 0 {
			contributes(st.device.liveUntil)
		}
		for j, result := range st.device.results(budget) {
			i := st.deviceIdx[j]
			results[i] = result
			switch {
			case !st.run.deviceObservers:
				// No device observer: decided as at run end.
			case st.deviceHole:
				notEvaluated(i, metricSLALiveDeviceRowUnreadMessage)
			case st.deviceUnread && st.device.liveUntil.IsZero():
				notEvaluated(i, metricSLALiveDeviceUnreadMessage)
			case st.partial && st.device.until[j].Before(st.evidenceFrom):
				notEvaluated(i, metricSLALiveWindowLostMessage)
			case len(st.device.labels) == 0 && !st.device.labelsOverflow:
				// A device session can take minutes to open: until one
				// reports, a default is not called not applicable, nor a
				// session called unopened.
				if st.partial {
					notEvaluated(i, metricSLALiveDeviceRowsLostMessage)
				} else {
					notEvaluated(i, metricSLALiveAwaitingDeviceMessage)
				}
			}
		}
	}
	// An SLA whose window opens later has judged nothing yet. Applicability
	// comes first, as at run end: a default that nothing in the run can
	// report stays not applicable.
	pending := func(i int, reported bool) {
		sla := st.run.slas[i]
		if from := st.run.start.Add(time.Duration(sla.StartOffsetSeconds) * time.Second); now.After(from) {
			return
		}
		if results[i].Status == analysis.MetricSLAStatusNotApplicable && !reported {
			return
		}
		notEvaluated(i, metricSLALiveWindowPendingMessage)
	}
	for j, i := range st.latencyIdx {
		pending(i, st.latency.probes > 0 && st.latency.matched[j])
	}
	for j, i := range st.monitorIdx {
		pending(i, st.monitor.matched[j])
	}
	for j, i := range st.deviceIdx {
		pending(i, st.run.deviceObservers && len(st.device.labelsMatching(st.device.slas[j].MetricSLA)) > 0)
	}
	results = boundMetricSLAResultsSize(results, maxMetricSLAResultsBytes)
	provisional := runcontract.MetricSLAProvisional{PartialWindow: st.partial, Complete: complete, ComputedAt: now}
	// The watermark never goes back between answers: a source held back in
	// one refresh drops out of the minimum, and rejoins behind it later.
	if through.Before(st.evaluatedThrough) {
		through = st.evaluatedThrough
	}
	st.evaluatedThrough = through
	if !through.IsZero() {
		through = through.UTC()
		provisional.EvaluatedThrough = &through
	}
	if st.partial && !st.evidenceFrom.IsZero() {
		from := st.evidenceFrom.UTC()
		provisional.EvidenceFrom = &from
	}
	return results, provisional
}

// refreshLatency reads the route latency rows persisted since the last
// refresh. It reports false when the read failed, more rows remain, or a row
// could not be decoded.
func (st *metricSLALiveState) refreshLatency(ctx context.Context, sources metricSLALiveSources, limits metricSLALiveLimits) bool {
	st.latencyUnread = true
	if sources.latency == nil {
		return false
	}
	// A read from the start with the store's full page covers the whole
	// retained window: it never leaves rows behind, even when it fills the page.
	fromStart := st.latencyCursor.IsZero() && limits.latencyRows >= storage.MaxRunLatencyPage
	rows, err := sources.latency.ListRunLatencyAfter(ctx, st.run.id, st.latencyCursor, limits.latencyRows)
	if err != nil {
		return false
	}
	st.latencyUnread = false
	complete := fromStart || len(rows) < limits.latencyRows
	decoded := make([]metricSLALatencyRow, 0, len(rows))
	for _, row := range rows {
		var latency NetworkLatency
		if err := json.Unmarshal([]byte(row.LatencyJSON), &latency); err != nil {
			// One unreadable row is passed over, not fatal; the answer says
			// it is incomplete for as long as it is built on this state.
			st.latencyHole = true
			continue
		}
		decoded = append(decoded, metricSLALatencyRow{Timestamp: row.Timestamp, Latency: &latency})
	}
	if len(rows) > 0 {
		// The store's cursor, not a timestamp: SQLite orders timestamps as
		// zone-stamped text, which a daylight-saving change reorders.
		st.latencyCursor = rows[len(rows)-1].Cursor
	}
	if !st.latencyStarted && len(rows) > 0 {
		st.latencyStarted = true
		st.markPartialLatencyWindow(ctx, sources)
	}
	for _, row := range decoded {
		st.spacing.add(row)
	}
	st.latencyPending = append(st.latencyPending, decoded...)
	st.settleProbeSpacing()
	return complete && !st.latencyHole
}

// refreshDevice reads the interval rows persisted since the last refresh
// and feeds their device summaries (every row, with or without one: a crash
// total carries through rows that report nothing). It reports false when
// the read failed, more rows remain, or a row could not be decoded.
func (st *metricSLALiveState) refreshDevice(ctx context.Context, sources metricSLALiveSources, limits metricSLALiveLimits) bool {
	st.deviceUnread = true
	if sources.device == nil {
		return false
	}
	fromStart := st.deviceCursor.IsZero() && limits.latencyRows >= storage.MaxRunLatencyPage
	rows, err := sources.device.ListRunDeviceAfter(ctx, st.run.id, st.deviceCursor, limits.latencyRows)
	if err != nil {
		return false
	}
	st.deviceUnread = false
	complete := fromStart || len(rows) < limits.latencyRows
	if len(rows) > 0 {
		st.deviceCursor = rows[len(rows)-1].Cursor
	}
	if !st.deviceStarted && len(rows) > 0 {
		st.deviceStarted = true
		st.markPartialDeviceWindow(ctx, sources)
	}
	for _, row := range rows {
		// A PostgreSQL read resumed at a shared timestamp can return a row
		// again; a crash count must never be added twice.
		if !st.deviceLastAt.IsZero() && !row.Timestamp.After(st.deviceLastAt) {
			continue
		}
		st.deviceLastAt = row.Timestamp
		decoded := metricSLADeviceRow{Timestamp: row.Timestamp}
		if strings.TrimSpace(row.DeviceJSON) != "" {
			var summary protocol.DeviceSummary
			if err := json.Unmarshal([]byte(row.DeviceJSON), &summary); err != nil {
				st.deviceHole = true
				continue
			}
			decoded.Device = summary.Sanitized()
		}
		st.device.addRow(decoded)
		if row.Timestamp.After(st.device.liveUntil) {
			st.device.liveUntil = row.Timestamp
		}
	}
	return complete && !st.deviceHole
}

// markPartialDeviceWindow notes, on the first read, that the retained rows
// no longer reach the run's start (as markPartialLatencyWindow does): device
// SLAs are then judged, and crash totals counted, from the oldest row kept.
func (st *metricSLALiveState) markPartialDeviceWindow(ctx context.Context, sources metricSLALiveSources) {
	if sources.device == nil {
		return
	}
	cutoff, windowed, err := sources.device.RunIntervalRowsRetainedFrom(ctx, st.run.id)
	if err != nil || !windowed || !cutoff.After(st.run.start.Add(st.device.bucket)) {
		return
	}
	st.partial = true
	if st.evidenceFrom.IsZero() || cutoff.Before(st.evidenceFrom) {
		st.evidenceFrom = cutoff
	}
	for i := range st.device.from {
		if st.device.from[i].Before(cutoff) {
			st.device.from[i] = cutoff
			st.device.rows[i] = analysis.NewMetricSLASampleAccumulator(cutoff, st.device.until[i], st.device.bucket)
		}
	}
}

// settleProbeSpacing sizes the coverage bucket of each target whose probe
// spacing is known, and judges the rows held back once every target in them
// has one. Coverage buckets follow each target's probe spacing, as at run end;
// a target keeps the bucket it was first judged with, so it is sized only
// after metricSLALiveSpacingGaps gaps, or once it has been seen for three
// default buckets (a target probed more slowly than that still gets a bucket
// of twice the gaps it showed). A target first seen with one probe would
// otherwise keep a bucket narrower than its real spacing all run.
//
// The bucket is fixed from the gaps seen before it is sized, while run end
// sizes it from the median gap of the whole run: if the probe spacing changes
// later in the run, live coverage can differ from the run-end coverage.
func (st *metricSLALiveState) settleProbeSpacing() {
	spacing := st.spacing
	var newest time.Time
	for _, at := range spacing.last {
		if at.After(newest) {
			newest = at
		}
	}
	settleAfter := 3 * max(st.latency.bucket, spacing.roundBound())
	force := len(st.latencyPending) >= metricSLALiveMaxPendingRows
	var ready []string
	for key := range spacing.last {
		if spacing.settled[key] {
			continue
		}
		if force || len(spacing.gaps[key]) >= metricSLALiveSpacingGaps || newest.Sub(spacing.first[key]) >= settleAfter {
			ready = append(ready, key)
		}
	}
	if len(ready) > 0 {
		buckets := spacing.buckets(st.latency.bucket)
		for _, key := range ready {
			st.latency.targetBucket[key] = buckets[key]
			spacing.settled[key] = true
			delete(spacing.gaps, key)
		}
	}
	for key := range spacing.last {
		if !spacing.settled[key] {
			return
		}
	}
	for _, row := range st.latencyPending {
		st.latency.addRow(row)
	}
	st.latencyPending = nil
}

// markPartialLatencyWindow notes, on the first read, that the retained rows
// no longer reach the run's start: the store has trimmed rows, and the oldest
// one it keeps is later than one coverage bucket into the run. SLAs are then
// judged from that row.
func (st *metricSLALiveState) markPartialLatencyWindow(ctx context.Context, sources metricSLALiveSources) {
	if sources.retainedFrom == nil {
		return
	}
	cutoff, windowed, err := sources.retainedFrom(ctx, st.run.id)
	if err != nil || !windowed || !cutoff.After(st.run.start.Add(st.latency.bucket)) {
		return
	}
	st.partial, st.evidenceFrom = true, cutoff
	for i := range st.latency.from {
		if st.latency.from[i].Before(cutoff) {
			st.latency.from[i] = cutoff
		}
	}
}

// refreshMonitors reads newly accepted collector batches and re-scans the
// provider series. It reports false when evidence was unreadable or a budget
// left evidence unread. An SLA that could draw on a source left unread, cut
// or still being caught up is held back for this refresh; SLAs that source
// cannot report are judged as usual.
func (st *metricSLALiveState) refreshMonitors(ctx context.Context, sources metricSLALiveSources, limits metricSLALiveLimits, work metricSLALiveWork, now time.Time) bool {
	st.monitor.resetProviderPoints(limits.providerPoints)
	live := st.monitor.live
	live.held = make([]string, len(st.monitor.slas))
	st.monitorsUnread = false
	st.refreshes++
	if sources.monitors == nil {
		return false
	}
	jobs, err := sources.monitors.ListRunMonitorJobs(st.run.project, st.run.id)
	if err != nil {
		// Nothing is known about the sources this refresh: every monitor SLA
		// is held back, and the coverage, cursors and samples read so far
		// are kept for the next refresh.
		st.monitorsUnread = true
		return false
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].ID < jobs[j].ID })
	coverage := make(map[string]RunMonitorCoverage, len(jobs))
	for _, job := range jobs {
		coverage[job.Source.ID] = runMonitorCoverageForJob(job)
		// A source that has delivered nothing is awaited for a grace period
		// from its start, as route latency probes are.
		started := job.StartedAt
		if started.IsZero() {
			started = st.run.start
		}
		live.awaitUntil[job.Source.ID] = started.Add(max(time.Minute, 2*time.Duration(job.Source.IntervalSeconds)*time.Second))
		live.notePrometheusCoverage(job.Source.ID, job.Coverage)
	}
	st.monitor.coverage = coverage
	complete := true

	var collectors, providers []storage.RunMonitorJob
	for _, job := range jobs {
		if !st.monitor.admitsSource(job.Source.ID, job.Source.Pack) {
			continue
		}
		if !monitorprovider.Canonical(job.Source.Pack) {
			collectors = append(collectors, job)
		} else if canonicalProviderPack(job.Source.Pack) {
			providers = append(providers, job)
		}
	}
	// Collector batches are read first; with provider sources to scan, they
	// may use only part of the work budget.
	collectorWork := work
	if len(providers) > 0 {
		collectorWork.deadline = work.deadline.Add(-work.total / metricSLALiveProviderWorkShare)
	}
	if n := len(collectors); n > 0 {
		// Start with a different job each refresh, so a budget smaller than
		// the job count still reaches every job in turn.
		first := st.refreshes % n
		collectors = append(collectors[first:], collectors[:first]...)
		left := limits.receipts
		share := max(1, left/n)
		state := make([]metricSLACollectorRead, n)
		for i, job := range collectors {
			if sources.readEvidence == nil {
				state[i] = metricSLACollectorFailed
				continue
			}
			var read int
			read, state[i] = st.readCollectorJob(ctx, sources, job, min(share, left), collectorWork)
			left -= read
		}
		// What the caught-up jobs did not use goes to those still behind.
		for i, job := range collectors {
			if state[i] != metricSLACollectorBehind || left <= 0 {
				continue
			}
			var read int
			read, state[i] = st.readCollectorJob(ctx, sources, job, left, collectorWork)
			left -= read
		}
		for i, job := range collectors {
			switch state[i] {
			case metricSLACollectorCaughtUp:
				st.caughtUp[job.ID] = true
			case metricSLACollectorBehind:
				complete = false
				message := metricSLALiveCollectorBehindMessage
				if !st.caughtUp[job.ID] {
					// Evidence collected before this replica started reading
					// the run (a cold start, or an evicted entry) is still
					// being read.
					message = metricSLALiveCollectorCatchUpMessage
				}
				st.monitor.holdFor(job.Source.ID, message, -1)
			case metricSLACollectorFailed:
				complete = false
				st.monitor.holdFor(job.Source.ID, metricSLALiveCollectorUnreadMessage, -1)
			}
		}
	}

	budgetMessage := fmt.Sprintf(metricSLALiveProviderBudgetMessage, limits.providerPoints)
	providerWork := work
	providerShare := work.total / metricSLALiveProviderWorkShare
	minOwnScan := min(providerShare, max(providerShare/metricSLALiveProviderOwnScanShare, metricSLALiveProviderOwnScanFloor))
	if n := len(providers); n > 0 {
		// Start with a different source each refresh, as collectors do, so
		// the same source is not always scanned last.
		first := st.refreshes % n
		providers = append(providers[first:], providers[:first]...)
		// The provider time share starts when provider scanning does, so a
		// slow latency read or collector pass cannot consume it all; the
		// refresh as a whole still ends by its work budget plus that share.
		own := work.now().Add(providerShare)
		if bound := work.deadline.Add(providerShare); own.After(bound) {
			own = bound
		}
		if own.After(providerWork.deadline) {
			providerWork.deadline = own
		}
	}
	for _, job := range providers {
		// Provider series are judged whole or not at all.
		firstPoint := len(st.monitor.points)
		if aside, over := st.overBudget[job.Source.ID]; over {
			// Not scanned again: the source only grows. It is judged at run
			// end, and the answer is not incomplete on its account.
			for _, i := range aside.held {
				if live.held[i] == "" {
					live.held[i] = aside.message
				}
			}
			st.monitor.holdFor(job.Source.ID, aside.message, firstPoint)
			continue
		}
		if sources.canonicalPoints == nil {
			complete = false
			st.monitor.holdFor(job.Source.ID, metricSLALiveProviderUnreadMessage, firstPoint)
			continue
		}
		latest, outcome := st.scanProviderJob(ctx, sources, job, limits, providerWork, minOwnScan)
		switch outcome {
		case metricSLAProviderTimedOut:
			st.providerTimeouts[job.Source.ID]++
		case metricSLAProviderStarved:
			// Not the source's own cost: the count neither grows nor resets.
		default:
			delete(st.providerTimeouts, job.Source.ID)
		}
		switch {
		case outcome == metricSLAProviderScanned:
			watermark := job.QueryWatermark
			if watermark.IsZero() {
				watermark = latest
			}
			live.watermark[job.Source.ID] = watermark
		case outcome == metricSLAProviderOverBudget:
			st.setProviderAside(job.Source.ID, budgetMessage, firstPoint)
		case outcome == metricSLAProviderTimedOut && st.providerTimeouts[job.Source.ID] >= metricSLALiveProviderMaxTimeouts:
			// A scan that keeps running out of time would be retried, and
			// reported incomplete, for the rest of the run.
			delete(st.providerTimeouts, job.Source.ID)
			st.setProviderAside(job.Source.ID, metricSLALiveProviderTimeMessage, firstPoint)
		default:
			// A read that failed, was starved or ran out of time is retried.
			complete = false
			st.monitor.holdFor(job.Source.ID, metricSLALiveProviderUnreadMessage, firstPoint)
		}
	}
	for source, at := range st.sampleWatermark {
		if at.After(live.watermark[source]) {
			live.watermark[source] = at
		}
	}
	return complete
}

// setProviderAside holds back, for the rest of the run, every SLA a provider
// source could carry or had supplied points for in this refresh, whether or
// not another source already holds it this refresh: a hold for another
// reason may lift later, and the SLA must not then be judged without this
// source.
func (st *metricSLALiveState) setProviderAside(sourceID, message string, firstPoint int) {
	held := []int{}
	for i := range st.monitor.slas {
		if st.monitor.mayDrawOn(i, sourceID, firstPoint) {
			held = append(held, i)
		}
	}
	st.monitor.holdFor(sourceID, message, firstPoint)
	st.overBudget[sourceID] = metricSLALiveSetAside{held: held, message: message}
}

// metricSLACollectorRead is how far one refresh got with a collector job.
type metricSLACollectorRead int

const (
	// metricSLACollectorCaughtUp: every accepted batch has been read.
	metricSLACollectorCaughtUp metricSLACollectorRead = iota
	// metricSLACollectorBehind: the refresh's budget ran out first.
	metricSLACollectorBehind
	// metricSLACollectorFailed: a batch could not be read; later batches wait
	// behind it so no series is judged around a hole.
	metricSLACollectorFailed
)

// readCollectorJob feeds up to allow of a collector job's batches accepted
// since the last refresh, and returns how many it read.
func (st *metricSLALiveState) readCollectorJob(ctx context.Context, sources metricSLALiveSources, job storage.RunMonitorJob, allow int, work metricSLALiveWork) (int, metricSLACollectorRead) {
	cursor, started := st.receiptCursor[job.ID]
	if !started {
		cursor = -1
	}
	read := 0
	for {
		// One more than may be read, to learn whether the job has more.
		want := min(100, allow-read+1)
		page, err := sources.monitors.ListMonitorBatchReceipts(st.run.project, st.run.id, job.ID, cursor, want)
		if err != nil {
			return read, metricSLACollectorFailed
		}
		for _, receipt := range page {
			if receipt.JobID != job.ID {
				// The page ran on into the next job: this one is read.
				return read, metricSLACollectorCaughtUp
			}
			if read >= allow || work.spent() || ctx.Err() != nil {
				return read, metricSLACollectorBehind
			}
			evidence, err := sources.readEvidence(ctx, st.run.project, st.run.id, receipt)
			if err != nil {
				return read, metricSLACollectorFailed
			}
			points := make([]analysis.MetricPoint, 0, len(evidence.Points))
			for _, point := range evidence.Points {
				point, err = analysis.NormalizeRunClock(point, job.StartedAt)
				if err != nil {
					return read, metricSLACollectorFailed
				}
				point.ReceivedAt = receipt.ReceivedAt
				point.Quality = monitorPointQuality(point, receipt.ReceivedAt)
				points = append(points, point)
			}
			for _, point := range points {
				st.monitor.addPoint(point)
				// A sample stamped after its batch arrived (a skewed host
				// clock) must not move the source's watermark past the
				// evidence actually received.
				at := point.TimestampUTC
				if !receipt.ReceivedAt.IsZero() && at.After(receipt.ReceivedAt) {
					at = receipt.ReceivedAt
				}
				if at.After(st.sampleWatermark[point.Source]) {
					st.sampleWatermark[point.Source] = at
				}
			}
			cursor = receipt.Sequence
			st.receiptCursor[job.ID] = cursor
			read++
		}
		if len(page) < want {
			return read, metricSLACollectorCaughtUp
		}
	}
}

// metricSLAProviderScan is how one refresh's scan of a provider source ended.
type metricSLAProviderScan int

const (
	metricSLAProviderScanned metricSLAProviderScan = iota
	// metricSLAProviderOverBudget: the source holds more points of the run's
	// SLA metrics, or more points in all, than one refresh may re-scan.
	metricSLAProviderOverBudget
	// metricSLAProviderUnread: a read failed.
	metricSLAProviderUnread
	// metricSLAProviderTimedOut: the work budget ran out part-way through
	// this source's own scan, after the scan had at least its minimum share.
	metricSLAProviderTimedOut
	// metricSLAProviderStarved: the work budget was spent before this
	// source's first page was read, or before its scan had its minimum share.
	metricSLAProviderStarved
)

// scanProviderJob feeds a provider job's current points (each bucket once,
// at its latest accepted revision) and returns the newest bucket end seen.
// Only points of a metric some SLA names count against the budget, but every
// point read costs time: past metricSLALiveProviderScanFactor times the
// budget in points of any metric, the source is over budget too. A scan cut
// by the work budget is a time-out only once it has run for minOwnScan.
func (st *metricSLALiveState) scanProviderJob(ctx context.Context, sources metricSLALiveSources, job storage.RunMonitorJob, limits metricSLALiveLimits, work metricSLALiveWork, minOwnScan time.Duration) (time.Time, metricSLAProviderScan) {
	var latest time.Time
	after := ""
	relevant, scanned, pages := 0, 0, 0
	started := work.now()
	for {
		if work.spent() || ctx.Err() != nil {
			if pages > 0 && work.now().Sub(started) >= minOwnScan {
				return latest, metricSLAProviderTimedOut
			}
			// Starved by the work done before it: not its own cost.
			return latest, metricSLAProviderStarved
		}
		page, err := sources.canonicalPoints(ctx, st.run.project, st.run.id, job.Source.ID, after, 500)
		if err != nil {
			return latest, metricSLAProviderUnread
		}
		pages++
		for _, point := range page.Points {
			if scanned++; scanned > metricSLALiveProviderScanFactor*limits.providerPoints {
				return latest, metricSLAProviderOverBudget
			}
			if len(st.monitor.byMetric[point.MetricName]) > 0 {
				relevant++
				if relevant > limits.providerPoints {
					return latest, metricSLAProviderOverBudget
				}
			}
			st.monitor.addPoint(point)
			at := point.TimestampUTC
			if point.Provider != nil && !point.Provider.BucketEnd.IsZero() {
				at = point.Provider.BucketEnd
			}
			if at.After(latest) {
				latest = at
			}
		}
		if !page.HasMore {
			return latest, metricSLAProviderScanned
		}
		after = page.AfterKey
	}
}

// resetProviderPoints forgets the retained provider points before a re-scan
// (a later revision of a bucket supersedes an earlier one, so provider
// evidence is never accumulated across refreshes).
func (e *metricSLAMonitorEvidence) resetProviderPoints(maxPoints int) {
	e.maxPoints = maxPoints
	e.points = nil
	e.indexEntries = 0
	for i := range e.providerPoints {
		e.providerPoints[i] = nil
		e.pointsDropped[i] = false
	}
}

// admitsSource reports whether any SLA's source pin and pack filter admit a
// source, so evidence no SLA can use is not read.
func (e *metricSLAMonitorEvidence) admitsSource(sourceID, pack string) bool {
	for _, sla := range e.slas {
		if (sla.SourceID == "" || sla.SourceID == sourceID) && (sla.Pack == "" || sla.Pack == pack) {
			return true
		}
	}
	return false
}

// metricSLALive returns the runner's provisional evaluation cache.
func (tr *TestRunner) metricSLALive() *metricSLALiveCache {
	tr.metricSLALiveOnce.Do(func() { tr.metricSLALiveCache = newMetricSLALiveCache() })
	return tr.metricSLALiveCache
}

// metricSLALiveSources wires the runner's stores as evidence readers. All of
// them only read.
func (tr *TestRunner) metricSLALiveSources() metricSLALiveSources {
	var sources metricSLALiveSources
	sources.latency, _ = tr.testStore.(storage.RunLatencyReader)
	sources.device, _ = tr.testStore.(storage.RunDeviceReader)
	if sources.latency != nil {
		sources.retainedFrom = sources.latency.RunIntervalRowsRetainedFrom
	}
	if store, ok := tr.testStore.(storage.RunMonitorStore); ok {
		sources.monitors = store
		sources.readEvidence = readMonitorEvidence
		sources.canonicalPoints = func(ctx context.Context, project, run, source, after string, limit int) (canonicalMonitorPage, error) {
			return loadCanonicalMonitorData(ctx, store, project, run, source, "point", after, limit)
		}
	}
	return sources
}

// provisionalMetricSLAs judges an active run's frozen metric SLAs on the
// evidence collected so far. ok is false when the run is not in a state a
// provisional answer applies to (its load has not started, it is terminal, or it has no frozen SLAs).
func (tr *TestRunner) provisionalMetricSLAs(ctx context.Context, test *ManagedTest, slas []analysis.ResolvedMetricSLA) ([]analysis.MetricSLAResult, *runcontract.MetricSLAProvisional, bool) {
	if test == nil || len(slas) == 0 || isTerminalTestStatus(test.Status) {
		return nil, nil, false
	}
	if test.StartedAt == nil || test.StartedAt.IsZero() || test.StartedAt.After(time.Now()) {
		// Admitted but not yet running its load: there is nothing to judge,
		// and the status reports the frozen set alone, as before the start.
		return nil, nil, false
	}
	run := metricSLALiveRun{project: test.ProjectID, id: test.ID, start: test.StartedAt.UTC(), slas: slas, deviceObservers: runHasDeviceObserver(test.Groups)}
	if test.initialArchiveProvenance != nil {
		run.metricsInterval = test.initialArchiveProvenance.ExecutionSettings.General.MetricsIntervalSeconds
	}
	// One client going away must not abandon a refresh others wait on.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	results, provisional := tr.metricSLALive().evaluate(ctx, run, tr.metricSLALiveSources())
	return results, &provisional, true
}
