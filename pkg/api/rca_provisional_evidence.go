package api

import (
	"context"
	"fmt"
	"maps"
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
	history    []*LiveMetrics
	trimmed    bool
	shards     []GeneratorShardSummary
	groups     []TestGroup
	workload   *rca.WorkloadKey
	continuity *RunContinuityStatus
}

// rcaProvisionalSnapshot copies what a pass needs of a run it may read: one
// this controller drives and that is under way. It holds the runner's lock for
// no longer than copying the history's pointers takes.
func (tr *TestRunner) rcaProvisionalSnapshot(id string) (rcaProvisionalSnapshot, bool) {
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

// manifest holds what the series are read with. It is never written.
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

// rcaProvisionalLevel is the newest of the run's steady levels that ended at or
// before boundary and after the last one read, and the levels up to it.
func rcaProvisionalLevel(levels []rca.LoadLevel, boundary, last time.Time) (rca.LoadLevel, []rca.LoadLevel, bool) {
	// Levels are reckoned in seconds from the run's start.
	const rounding = time.Millisecond
	for i, level := range slices.Backward(levels) {
		if level.End.After(boundary.Add(rounding)) {
			continue
		}
		if !level.End.After(last.Add(rounding)) {
			break
		}
		return level, levels[:i+1], true
	}
	return rca.LoadLevel{}, nil, false
}

// rcaProvisionalInput reads a level's evidence for the engine. missing says, for
// people, what of it was left out.
func rcaProvisionalInput(ctx context.Context, run rcaProvisionalSnapshot, summaries []IntervalSummaryRecord, level rca.LoadLevel, levels []rca.LoadLevel, sources metricSLALiveSources, kinds []rcaMetricKind, limits rcaProvisionalLimits, budget rca.Budget, budgeter *rca.Budgeter) (input rca.ProvisionalInput, missing []string) {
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
	input.Validity = archiveValidityInput(manifest, archiveValidityIntervals(manifest, summaries), summaries, resources, nil)

	// The transactions and what explains them are what a reading is about; the
	// steps' own series are detail no explanation rests on.
	limit, cut := budget.MaxSeries, 0
	transactions := newTransactionCollector(manifest, limit, budget.MaxSeriesPoints, map[string]bool{}, "")
	read := 0
	run.eachDistribution(until, func(record IntervalDistributionRecord) bool {
		transactions.add(record)
		read++
		return read%100 != 0 || !budgeter.Exhausted()
	})
	if read == 0 {
		missing = append(missing, "Response times and errors of each transaction: this run's intervals hold none")
	}
	reader, _, _ := transactions.finish()
	addSummaryLLMSeries(reader, archiveIdentityScope(manifest), summaries)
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
	addDeviceCrashSeries(devices, manifest, summaries)
	addDeviceMetricSeries(devices, manifest, summaries, nil)
	room(devices)

	monitors := newRCASeriesReader(limit, budget.MaxSeriesPoints)
	points, unread := rcaProvisionalMonitorPoints(ctx, run, jobs, level, sources, limits)
	missing = append(missing, unread...)
	collected := newMonitorCollector(manifest, monitors, newRCAMetricSemantics(manifest, kinds), nil)
	for i := range points {
		collected.add(&points[i])
	}
	if unknown := collected.finish().unknown; len(unknown) > 0 {
		missing = append(missing, "Monitor metrics whose meaning is not known")
	}
	room(monitors)

	if cut > 0 {
		missing = append(missing, fmt.Sprintf("%d series over the limit of %d a provisional reading takes", cut, budget.MaxSeries))
	}
	if run.trimmed {
		missing = append(missing, "The run's earliest intervals, which the controller no longer holds in memory")
	}
	input.Generators = generators.names
	input.Detection.Series = slices.Concat(series, generators.series, monitors.list(), devices.list())
	return input, missing
}

// rcaProvisionalMonitorPoints reads the points the run's monitors have for the
// level, in time order. A source that cannot be read whole within the limits is
// left out and named, so that no series is judged around a hole.
func rcaProvisionalMonitorPoints(ctx context.Context, run rcaProvisionalSnapshot, jobs []storage.RunMonitorJob, level rca.LoadLevel, sources metricSLALiveSources, limits rcaProvisionalLimits) (points []analysis.MetricPoint, missing []string) {
	ctx, cancel := context.WithTimeout(ctx, limits.monitors)
	defer cancel()
	// Detection leaves out each level's first seconds itself.
	from := level.Start.Add(-steadySettleSeconds * time.Second)
	receipts := limits.receipts
	for _, job := range jobs {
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
		for _, point := range read {
			if !point.TimestampUTC.After(level.End) && !point.TimestampUTC.Before(run.started) {
				points = append(points, point)
			}
		}
	}
	slices.SortStableFunc(points, func(a, b analysis.MetricPoint) int { return a.TimestampUTC.Compare(b.TimestampUTC) })
	return points, missing
}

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
