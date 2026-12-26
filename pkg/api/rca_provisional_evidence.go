package api

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// This file turns what a run in progress holds in memory and in the monitor
// store into the evidence a provisional reading is made of, with the code that
// reads a finished run's archive. It only reads.

// rcaProvisionalLimits bound the monitor evidence one pass reads.
type rcaProvisionalLimits struct {
	receipts, points int
	monitors         time.Duration
}

var defaultRCAProvisionalLimits = rcaProvisionalLimits{receipts: 200, points: 50_000, monitors: 2 * time.Second}

// rcaProvisionalSnapshot is a run as a pass found it.
type rcaProvisionalSnapshot struct {
	id, project, scenario, status string
	identity                      rcaProvisionalIdentity
	test                          *ManagedTest
	started                       time.Time
	// history are the installed points, which are never changed.
	history []*LiveMetrics
	trimmed bool
	// devices says the run drives mobile devices, and tables are what its live
	// tables did so far.
	devices    bool
	tables     []RunArchiveLiveTableSummary
	shards     []GeneratorShardSummary
	groups     []TestGroup
	workload   *rca.WorkloadKey
	continuity *RunContinuityStatus
}

// rcaProvisionalSnapshot copies what a pass needs of a run it may read: one
// this controller drives and that is under way. It holds the runner's lock for
// no longer than copying the history's pointers takes.
func (tr *TestRunner) rcaProvisionalSnapshot(id string) (rcaProvisionalSnapshot, bool) {
	out, ok := tr.rcaProvisionalRunSnapshot(id)
	if ok {
		// It takes the runner's lock itself.
		out.tables = tr.liveTableArchiveSummaries(id)
	}
	return out, ok
}

func (tr *TestRunner) rcaProvisionalRunSnapshot(id string) (rcaProvisionalSnapshot, bool) {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	test := tr.tests[id]
	if !tr.rcaProvisionalReadableLocked(test) {
		return rcaProvisionalSnapshot{}, false
	}
	out := rcaProvisionalSnapshot{
		id: test.ID, project: normalizeProjectID(test.ProjectID), scenario: test.ScenarioID, status: test.Status, identity: rcaProvisionalIdentityOf(test), test: test,
		started: *test.StartedAt, history: slices.Clone(test.History), trimmed: test.historyTrimmed > 0,
		shards: slices.Clone(test.GeneratorShards), continuity: runContinuityStatusLocked(test),
		devices: runHasDeviceObserver(test.Groups),
	}
	if initial := test.initialArchiveProvenance; initial != nil {
		out.groups, out.workload = initial.Groups, initial.Workload
	}
	return out, true
}

// rcaProvisionalReadableLocked reports whether this controller drives the run
// and it is under way. The caller holds tr.mu.
func (tr *TestRunner) rcaProvisionalReadableLocked(test *ManagedTest) bool {
	return test != nil && test.StartedAt != nil && (test.Status == "RUNNING" || test.Status == "PAUSED") && tr.isAdmittedOwnerOfSlot(managedTestEffectiveOwnerSlot(test))
}

// rcaProvisionalCurrent reports whether a pass's run is still the one it began
// with.
func (tr *TestRunner) rcaProvisionalCurrent(run rcaProvisionalSnapshot) bool {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	test := tr.tests[run.id]
	return test == run.test && tr.rcaProvisionalReadableLocked(test) && rcaProvisionalIdentityOf(test) == run.identity
}

// summaries are the run's intervals as its archive will hold them, without the
// breakdowns no provisional reading uses.
func (run rcaProvisionalSnapshot) summaries() []IntervalSummaryRecord {
	out := make([]IntervalSummaryRecord, 0, len(run.history))
	for _, live := range run.history {
		if live == nil || live.Timestamp.IsZero() {
			continue
		}
		record := intervalMeasuresFromLive(live)
		record.LLM, record.Device, record.Telemetry = live.LLM, live.Device, live.Telemetry
		out = append(out, record)
	}
	slices.SortStableFunc(out, func(a, b IntervalSummaryRecord) int { return a.Timestamp.Compare(b.Timestamp) })
	return out
}

// beginsAfter reports whether the first interval held began after a time.
func (run rcaProvisionalSnapshot) beginsAfter(at time.Time) bool {
	for _, live := range run.history {
		if live != nil && !live.Timestamp.IsZero() {
			return live.Timestamp.Add(-time.Duration(live.SampleWindowSeconds * float64(time.Second))).After(at)
		}
	}
	return true
}

// resources are the load generators' samples up to until. A distributed point
// holds each generator's latest, so one repeats until the next arrives.
func (run rcaProvisionalSnapshot) resources(until time.Time) []ResourceSample {
	var out []ResourceSample
	seen := map[string]time.Time{}
	for _, live := range run.history {
		if live == nil || live.Timestamp.After(until) {
			continue
		}
		if len(live.GeneratorResources) == 0 {
			if live.Resources != nil {
				out = append(out, resourceSampleFromLive(live.Timestamp, live.ActiveVUsers, live.Resources))
			}
			continue
		}
		for _, key := range slices.Sorted(maps.Keys(live.GeneratorResources)) {
			generator := live.GeneratorResources[key]
			if generator == nil {
				continue
			}
			target := strings.TrimSpace(generator.Target)
			if generator.Resources == nil || generator.Timestamp.IsZero() || generator.Timestamp.After(until) || !generator.Timestamp.After(seen[target]) {
				continue
			}
			seen[target] = generator.Timestamp
			sample := resourceSampleFromLive(generator.Timestamp, int64(generator.ActiveVUsers), generator.Resources)
			sample.Generator = target
			out = append(out, sample)
		}
	}
	return out
}

// manifest holds what the series are read with. It is never written. What the
// live tables did is judged apart (rcaProvisionalTables): an archive's counts are
// of the whole run.
func (run rcaProvisionalSnapshot) manifest(jobs []storage.RunMonitorJob) *RunArchiveManifest {
	started := run.started
	out := &RunArchiveManifest{TestID: run.id, Continuity: run.continuity, Provenance: RunArchiveProvenance{
		ProjectID: run.project, ScenarioID: run.scenario, StartedAt: &started, GeneratorShards: run.shards, Groups: run.groups, Workload: run.workload,
	}}
	for _, job := range jobs {
		out.MonitorCoverage = append(out.MonitorCoverage, runMonitorCoverageForJob(job))
	}
	return out
}

// eachDistribution gives the run's native interval evidence up to until, one
// interval at a time as the archive holds it.
func (run rcaProvisionalSnapshot) eachDistribution(until time.Time, visit func(IntervalDistributionRecord) bool) {
	var previous time.Time
	for _, live := range run.history {
		if live == nil || live.NativeEvidence == nil || live.NativeEvidence.Version < 2 || live.Timestamp.After(until) || !live.Timestamp.After(previous) {
			continue
		}
		previous = live.Timestamp
		if !visit(intervalDistributionRecordFromNative(live.Timestamp.UTC(), live.NativeEvidence)) {
			return
		}
	}
}

// rcaProvisionalRounding is how far apart one level's times may be: they are
// reckoned in seconds from the run's start.
const rcaProvisionalRounding = time.Millisecond

// What a held record takes, its strings and maps by a guess.
const (
	seriesPointBytes = 40
	recordExtraBytes = 256
)

var (
	summaryRecordBytes  = int(reflect.TypeFor[IntervalSummaryRecord]().Size()) + recordExtraBytes
	resourceSampleBytes = int(reflect.TypeFor[ResourceSample]().Size()) + recordExtraBytes
	metricPointBytes    = int(reflect.TypeFor[analysis.MetricPoint]().Size()) + recordExtraBytes
)

// rcaProvisionalUse counts the memory a pass's evidence takes, which is what the
// pass is held to. The process's heap would charge it with what the rest of the
// controller took meanwhile.
type rcaProvisionalUse struct{ kept, reading uint64 }

func (u *rcaProvisionalUse) bytes() uint64 { return u.kept + u.reading }

// keep counts records held until the pass ends.
func (u *rcaProvisionalUse) keep(count, size int) { u.kept += uint64(count * size) }

// hold counts the points of readers still being filled, in place of what was
// counted of them before.
func (u *rcaProvisionalUse) hold(readers ...*rcaSeriesReader) {
	points := 0
	for _, reader := range readers {
		for _, s := range reader.series {
			points += len(s.Points)
		}
	}
	u.reading = uint64(points * seriesPointBytes)
}

// Evidence validity is judged by in an archive that a run in progress has not
// got, so a level it would matter to is not called valid.
const (
	validityGapDroppedShareUnmeasured = "dropped_results_share_unmeasured"
	validityGapDeviceSessionsUnread   = "device_sessions_unread"
	validityGapLevelStartNotHeld      = "level_start_not_held"
	validityGapLiveTableTimeUnknown   = "live_table_event_time_unknown"
	validityGapLiveTableUnobserved    = "live_table_unobserved"
)

// rcaProvisionalValidity is the evidence a level's validity is judged by, and
// what for people it lacks. Results are dropped, and counted, one by one, while
// an interval only holds its transactions: a share of those would be too large.
func rcaProvisionalValidity(run rcaProvisionalSnapshot, manifest *RunArchiveManifest, level rca.LoadLevel, summaries []IntervalSummaryRecord, resources []ResourceSample) (input rca.ValidityInput, missing []string) {
	intervals := archiveValidityIntervals(manifest, summaries)
	dropped, before := false, int64(0)
	for i := range intervals {
		interval := &intervals[i]
		if interval.DroppedResults == nil {
			continue
		}
		if total := *interval.DroppedResults; total > before {
			dropped = dropped || interval.End.After(level.Start) && interval.Start.Before(level.End)
			before = total
		}
		interval.DroppedResults = nil
	}
	input = archiveValidityInput(manifest, intervals, summaries, resources, nil)
	tables, untimed, unobserved := rcaProvisionalTables(run.tables, level)
	input.SharedData = tables
	itself := func(name string) string { return name }
	if len(untimed) > 0 {
		input.EvidenceGaps = append(input.EvidenceGaps, validityGapLiveTableTimeUnknown)
		missing = append(missing, "When live table operations were rejected or their outcome was lost, which may have been in this level: "+rcaProvisionalNames(untimed, itself))
	}
	if len(unobserved) > 0 {
		input.EvidenceGaps = append(input.EvidenceGaps, validityGapLiveTableUnobserved)
		missing = append(missing, "All that live tables did in this level, part of which may not have been recorded: "+rcaProvisionalNames(unobserved, itself))
	}
	if dropped {
		input.EvidenceGaps = append(input.EvidenceGaps, validityGapDroppedShareUnmeasured)
		missing = append(missing, "How large a share of the results was dropped: some were in this level, and all are counted once the run has ended")
	}
	if run.devices {
		input.EvidenceGaps = append(input.EvidenceGaps, validityGapDeviceSessionsUnread)
		missing = append(missing, "Whether every device session opened and kept its device")
	}
	return input, missing
}

// rcaProvisionalTables is what the run's live tables are known to have done
// within a level that puts its load in doubt. Their counters are of the whole
// run, so only their events tell when. untimed names the tables that did such a
// thing at a time that is not known, and unobserved those whose observations may
// lack part of the level. An operation still under way is neither: a run in
// progress nearly always has one.
func rcaProvisionalTables(tables []RunArchiveLiveTableSummary, level rca.LoadLevel) (within []rca.SharedDataEvidence, untimed, unobserved []string) {
	for _, table := range tables {
		name := firstNonEmpty(table.Alias, table.TableID)
		observed := table.Observations
		if observed == nil || observed.Version != 1 {
			unobserved = append(unobserved, name)
			continue
		}
		evidence := rca.SharedDataEvidence{TableID: table.TableID}
		unclear, gap := false, false
		var timed uint64
		for _, event := range observed.Events {
			var count *uint64
			switch event.Kind {
			case "capacity_rejection":
				count = &evidence.Throttled
			case "unknown_outcome", "unknown_pop_attempt":
				count = &evidence.UnknownOutcomes
			case "recovery_observation_gap":
				timed += event.Count
				// Nothing before a gap without a length was observed: the table was
				// restored from a checkpoint without observations.
				from := event.First
				if !from.Before(event.Last) {
					from = time.Time{}
				}
				gap = gap || !from.After(level.End) && !event.Last.Before(level.Start)
				continue
			default:
				continue
			}
			timed += event.Count
			switch {
			case level.Holds(event.First) || level.Holds(event.Last):
				// How many of them is not known, but at least one.
				*count++
			case event.First.Before(level.Start) && event.Last.After(level.End) && event.Count > 2:
				// Only the first and the last have a time.
				unclear = true
			}
		}
		if observed.Throttled+observed.UnknownOutcomes+observed.RecoveryGaps > timed {
			// The oldest events are dropped, so all of them came before the first
			// kept, or before the end of a gap, which reaches back.
			before := level.End
			if len(observed.Events) > 0 {
				if before = observed.Events[0].First; observed.Events[0].Kind == "recovery_observation_gap" {
					before = observed.Events[0].Last
				}
			}
			unclear = unclear || before.After(level.Start)
		}
		if evidence.Throttled+evidence.UnknownOutcomes > 0 {
			within = append(within, evidence)
		} else if unclear {
			untimed = append(untimed, name)
		}
		if gap {
			unobserved = append(unobserved, name)
		}
	}
	return within, untimed, unobserved
}

// rcaProvisionalLevel is the newest of the run's steady levels that ended at or
// before boundary and after the last one read, and the levels up to it.
func rcaProvisionalLevel(levels []rca.LoadLevel, boundary, last time.Time) (rca.LoadLevel, []rca.LoadLevel, bool) {
	for i, level := range slices.Backward(levels) {
		if level.End.After(boundary.Add(rcaProvisionalRounding)) {
			continue
		}
		if !level.End.After(last.Add(rcaProvisionalRounding)) {
			break
		}
		return level, levels[:i+1], true
	}
	return rca.LoadLevel{}, nil, false
}

// rcaProvisionalInput reads a level's evidence for the engine. missing says, for
// people, what of it was left out.
func rcaProvisionalInput(ctx context.Context, run rcaProvisionalSnapshot, summaries []IntervalSummaryRecord, level rca.LoadLevel, levels []rca.LoadLevel, sources metricSLALiveSources, kinds []rcaMetricKind, limits rcaProvisionalLimits, budget rca.Budget, budgeter *rca.Budgeter, use *rcaProvisionalUse) (input rca.ProvisionalInput, missing []string) {
	var jobs []storage.RunMonitorJob
	if sources.monitors != nil {
		var err error
		if jobs, err = sources.monitors.ListRunMonitorJobs(run.project, run.id); err != nil {
			jobs, missing = nil, append(missing, "Monitor data: it could not be read")
		}
	}
	manifest := run.manifest(jobs)
	// Levels and validity need no interval after the level's end.
	end, _ := slices.BinarySearchFunc(summaries, level.End.Add(time.Millisecond), func(s IntervalSummaryRecord, at time.Time) int { return s.Timestamp.Compare(at) })
	summaries = summaries[:end]
	until := level.End.Add(time.Millisecond)
	resources := run.resources(until)
	input = rca.ProvisionalInput{Level: level, Detection: rca.DetectionInput{Levels: levels}}
	use.keep(len(resources), resourceSampleBytes)
	var unjudged []string
	input.Validity, unjudged = rcaProvisionalValidity(run, manifest, level, summaries, resources)
	missing = append(missing, unjudged...)

	// The transactions and what explains them are what a reading is about; the
	// steps' own series are detail no explanation rests on.
	limit, cut := budget.MaxSeries, 0
	transactions := newTransactionCollector(manifest, limit, budget.MaxSeriesPoints, map[string]bool{}, "")
	// No reading uses the slices of several dimensions at once.
	transactions.joint.reader.limit = 0
	read := 0
	run.eachDistribution(until, func(record IntervalDistributionRecord) bool {
		transactions.add(record)
		if read++; read%100 != 0 {
			return true
		}
		use.hold(transactions.transactions.reader, transactions.actions.reader)
		return !budgeter.Exhausted()
	})
	if read == 0 {
		missing = append(missing, "Response times and errors of each transaction: this run's intervals hold none")
	}
	reader, _, _ := transactions.finish()
	newLLMCollector(summaries, levels).addTo(reader, archiveIdentityScope(manifest))
	series := reader.list()
	room := func(r *rcaSeriesReader) {
		cut += len(r.left)
		limit = max(0, limit-len(r.series))
	}
	room(reader)

	generators := generatorSeries(manifest, summaries, resources, generatorEvidence{})
	generators.join(continuitySeries(manifest, summaries, levels), limit)
	cut += len(generators.leftOut)
	limit = max(0, limit-len(generators.series))

	devices := newRCASeriesReader(limit, budget.MaxSeriesPoints)
	addDeviceCrashSeries(devices, manifest, summaries, newDeviceKinds(summaries))
	for _, l := range addDeviceMetricSeries(devices, manifest, summaries, nil) {
		missing = append(missing, rcaLimitationText(l))
	}
	room(devices)

	monitors := newRCASeriesReader(limit, budget.MaxSeriesPoints)
	use.hold(reader, devices)
	points, unread := rcaProvisionalMonitorPoints(ctx, run, jobs, level, sources, limits)
	missing = append(missing, unread...)
	use.keep(len(points), metricPointBytes)
	collected := newMonitorCollector(manifest, monitors, newRCAMetricSemantics(manifest, kinds), nil)
	for i := range points {
		collected.add(&points[i])
	}
	if unknown := collected.finish().unknown; len(unknown) > 0 {
		missing = append(missing, "Monitor metrics whose meaning is not known")
	}
	room(monitors)
	use.hold(reader, devices, monitors)
	for _, s := range generators.series {
		use.keep(len(s.Points), seriesPointBytes)
	}

	if cut > 0 {
		missing = append(missing, fmt.Sprintf("%d series over the limit of %d a provisional reading takes", cut, budget.MaxSeries))
	}
	if run.trimmed {
		missing = append(missing, "The run's earliest intervals, which the controller no longer holds in memory")
	}
	input.Generators = generators.names
	input.Detection.Series = slices.Concat(series, generators.series, monitors.list(), devices.list())
	for _, l := range boundSeriesNodes(input.Detection.Series) {
		missing = append(missing, rcaLimitationText(l))
	}
	return input, missing
}

// rcaProvisionalMonitorPoints reads the points the run's monitors have for the
// level, in time order. A source that cannot be read whole within the limits is
// left out and named, so that no series is judged around a hole. So is one that
// was read and had nothing for the level: a collection that fails sends nothing,
// not even a missing value, so no series tells of it.
func rcaProvisionalMonitorPoints(ctx context.Context, run rcaProvisionalSnapshot, jobs []storage.RunMonitorJob, level rca.LoadLevel, sources metricSLALiveSources, limits rcaProvisionalLimits) (points []analysis.MetricPoint, missing []string) {
	ctx, cancel := context.WithTimeout(ctx, limits.monitors)
	defer cancel()
	// Detection leaves out each level's first seconds itself.
	from := level.Start.Add(-steadySettleSeconds * time.Second)
	receipts := limits.receipts
	var quiet []storage.MonitorSource
	heard := map[string]bool{}
	for _, job := range jobs {
		if !rcaProvisionalMeasures(job.Source) {
			continue
		}
		var read []analysis.MetricPoint
		reason := ""
		switch {
		case !monitorprovider.Canonical(job.Source.Pack):
			read, reason = rcaProvisionalCollectorPoints(ctx, run, job, from, sources, &receipts, limits.points-len(points))
		case canonicalProviderPack(job.Source.Pack):
			read, reason = rcaProvisionalProviderPoints(ctx, run, job, sources, limits.points-len(points))
		}
		if reason != "" {
			missing = append(missing, "Monitor source "+firstNonEmpty(job.Source.Name, job.Source.ID)+": "+reason)
			continue
		}
		quiet = append(quiet, job.Source)
		// A collector's points do not carry the bucket they are of.
		width := collectorPacks[job.Source.Pack].bucket
		for _, point := range read {
			if !point.TimestampUTC.After(level.End) && !point.TimestampUTC.Before(run.started) {
				points = append(points, point)
				heard[job.Source.ID] = heard[job.Source.ID] || rcaProvisionalReaches(point, width, level.Start)
			}
		}
	}
	var silent []string
	for _, source := range quiet {
		if !heard[source.ID] {
			silent = appendUniqueStrings(silent, firstNonEmpty(source.Name, source.ID))
		}
	}
	if len(silent) > 0 {
		missing = append(missing, rcaProvisionalSourcesSilent+rcaProvisionalNames(silent, func(name string) string { return name }))
	}
	slices.SortStableFunc(points, func(a, b analysis.MetricPoint) int { return a.TimestampUTC.Compare(b.TimestampUTC) })
	return points, missing
}

// rcaProvisionalMeasures reports whether a source is set up to give any metric.
// One that gives only events, logs or traces has no points however well it works,
// so their absence says nothing of it.
func rcaProvisionalMeasures(source storage.MonitorSource) bool {
	switch {
	case source.Pack == monitorprovider.PackKubernetes:
		return false
	case source.Elastic != nil && (source.Elastic.ClusterHealth || source.Elastic.KibanaHealth || source.Elastic.LogstashHealth):
		return true // health is measured, but not declared as a metric
	}
	metrics, dynamic := metricSLASourceMetrics(source)
	return dynamic || len(metrics) > 0
}

// rcaProvisionalReaches reports whether a point is of a time or bucket that is
// not over before start. width is that of the buckets a collector times at their
// start, 0 for readings taken at an instant.
func rcaProvisionalReaches(point analysis.MetricPoint, width time.Duration, start time.Time) bool {
	return !point.TimestampUTC.Before(start) || point.TimestampUTC.Add(width).After(start) ||
		point.Provider != nil && point.Provider.WindowKind != "instant" && point.Provider.BucketEnd.After(start)
}

// rcaProvisionalSourcesSilent does not say why: a source may have failed, never
// have worked, be polled too rarely or deliver late.
const rcaProvisionalSourcesSilent = "Monitor sources from which nothing was read for this level: "

const (
	rcaProvisionalSourceUnread = "it could not be read"
	rcaProvisionalSourceLarge  = "it has more than a provisional reading takes"
	rcaProvisionalSourceSlow   = "reading it took too long"
)

// rcaProvisionalCollectorPoints reads a collector's batches from the newest
// back to the first received before from.
func rcaProvisionalCollectorPoints(ctx context.Context, run rcaProvisionalSnapshot, job storage.RunMonitorJob, from time.Time, sources metricSLALiveSources, receipts *int, room int) ([]analysis.MetricPoint, string) {
	if sources.readEvidence == nil {
		return nil, rcaProvisionalSourceUnread
	}
	var out []analysis.MetricPoint
	for next := job.NextSequence; next > 0; {
		after := max(int64(-1), next-101)
		page, err := sources.monitors.ListMonitorBatchReceipts(run.project, run.id, job.ID, after, int(next-1-after))
		if err != nil {
			return nil, rcaProvisionalSourceUnread
		}
		for _, receipt := range slices.Backward(page) {
			// A page can run on into the next job.
			if receipt.JobID != job.ID {
				continue
			}
			if !receipt.ReceivedAt.IsZero() && receipt.ReceivedAt.Before(from) {
				return out, ""
			}
			if ctx.Err() != nil {
				return nil, rcaProvisionalSourceSlow
			}
			if *receipts <= 0 || len(out)+receipt.SampleCount > room {
				return nil, rcaProvisionalSourceLarge
			}
			*receipts--
			evidence, err := sources.readEvidence(ctx, run.project, run.id, receipt)
			if err != nil {
				return nil, rcaProvisionalSourceUnread
			}
			for _, point := range evidence.Points {
				if point, err = analysis.NormalizeRunClock(point, job.StartedAt); err != nil {
					return nil, rcaProvisionalSourceUnread
				}
				point.ReceivedAt, point.Quality = receipt.ReceivedAt, monitorPointQuality(point, receipt.ReceivedAt)
				out = append(out, point)
			}
		}
		next = after + 1
	}
	return out, ""
}

// rcaProvisionalProviderPoints reads a provider's current points: each bucket
// once, at its latest revision.
func rcaProvisionalProviderPoints(ctx context.Context, run rcaProvisionalSnapshot, job storage.RunMonitorJob, sources metricSLALiveSources, room int) ([]analysis.MetricPoint, string) {
	if sources.canonicalPoints == nil {
		return nil, rcaProvisionalSourceUnread
	}
	var out []analysis.MetricPoint
	for after := ""; ; {
		if ctx.Err() != nil {
			return nil, rcaProvisionalSourceSlow
		}
		page, err := sources.canonicalPoints(ctx, run.project, run.id, job.Source.ID, after, 999)
		if ctx.Err() != nil {
			return nil, rcaProvisionalSourceSlow
		}
		if err != nil {
			return nil, rcaProvisionalSourceUnread
		}
		if out = append(out, page.Points...); len(out) > room {
			return nil, rcaProvisionalSourceLarge
		}
		if !page.HasMore {
			return out, ""
		}
		after = page.AfterKey
	}
}

// rcaProvisionalSeriesWords puts the IDs of a reading's series in words.
func rcaProvisionalSeriesWords(input rca.ProvisionalInput) rcaSeriesWords {
	ids := map[string]struct{}{}
	for _, s := range input.Detection.Series {
		ids[s.ID] = struct{}{}
	}
	return seriesWordsOf(slices.Collect(maps.Keys(ids)))
}
