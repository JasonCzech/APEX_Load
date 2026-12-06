package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
)

// metricSLALatencyBucket is the coverage bucket width for route latency
// series. Probes run every max(5 s, metrics interval); a bucket of at least
// two probe periods (and never under 30 s) tolerates a missed probe without
// calling the target unobserved.
func metricSLALatencyBucket(metricsIntervalSeconds int) time.Duration {
	cadence := max(5, metricsIntervalSeconds)
	return max(30*time.Second, 2*time.Duration(cadence)*time.Second)
}

// metricSLAManifestMetricsInterval is the metrics interval the run executed
// with, from its admission receipt when present.
func metricSLAManifestMetricsInterval(manifest *RunArchiveManifest) int {
	if manifest.InitialProvenance != nil && manifest.InitialProvenance.ExecutionSettings.General.MetricsIntervalSeconds > 0 {
		return manifest.InitialProvenance.ExecutionSettings.General.MetricsIntervalSeconds
	}
	return manifest.Provenance.ExecutionSettings.General.MetricsIntervalSeconds
}

// metricSLALatencyRow is the narrow projection of an archived interval
// summary that latency evaluation needs.
type metricSLALatencyRow struct {
	Timestamp time.Time       `json:"timestamp"`
	Latency   *NetworkLatency `json:"latency"`
}

// metricSLALatencySeries is one SLA's view of one probed target.
type metricSLALatencySeries struct {
	target, endpoint string
	acc              *analysis.MetricSLASampleAccumulator
}

// metricSLALatencyEvidence accumulates the archived probes of a run for every
// route latency SLA, without retaining the probes themselves.
type metricSLALatencyEvidence struct {
	slas []analysis.ResolvedMetricSLA
	// windows[i] is slas[i]'s judged interval; ok[i] is false when it does
	// not overlap the run.
	from, until []time.Time
	ok          []bool
	series      []map[string]*metricSLALatencySeries
	order       [][]string
	lastProbe   map[string]time.Time
	probes      int
	targets     map[string]bool
	bucket      time.Duration
	// overflow[i] marks an SLA that matched more targets than one SLA may
	// judge (targets rotate over a long run).
	overflow []bool
	// matched[i] marks an SLA whose dimension filter matched a probed target
	// that reported its metric at any time in the run, inside its window or
	// not.
	matched []bool
	// targetBucket is each target's bucket sized from its probe spacing.
	targetBucket map[string]time.Duration
	// fault is set when the archived evidence could not be parsed; every SLA
	// is then not evaluated rather than judged on part of it.
	fault string
	// liveUntil is set only for a provisional evaluation of an active run:
	// each series is judged on the evidence up to it (or the SLA's own window
	// end, when earlier) instead of the run's end.
	liveUntil time.Time
}

func newMetricSLALatencyEvidence(slas []analysis.ResolvedMetricSLA, start, end time.Time, bucket time.Duration) *metricSLALatencyEvidence {
	e := &metricSLALatencyEvidence{slas: slas, lastProbe: map[string]time.Time{}, targets: map[string]bool{}, bucket: bucket}
	for _, sla := range slas {
		from, until, ok := analysis.MetricSLAWindow(sla.MetricSLA, start, end)
		e.from = append(e.from, from)
		e.until = append(e.until, until)
		e.ok = append(e.ok, ok)
		e.series = append(e.series, map[string]*metricSLALatencySeries{})
		e.order = append(e.order, nil)
		e.overflow = append(e.overflow, false)
		e.matched = append(e.matched, false)
	}
	return e
}

func (e *metricSLALatencyEvidence) bucketFor(key string) time.Duration {
	if bucket, ok := e.targetBucket[key]; ok {
		return bucket
	}
	return e.bucket
}

// addRow feeds one archived interval summary. A probe is repeated on every
// row until the next one completes, so a target's probe is counted once per
// distinct probe timestamp.
func (e *metricSLALatencyEvidence) addRow(row metricSLALatencyRow) {
	if row.Latency == nil {
		return
	}
	for _, target := range row.Latency.Targets {
		key := latencyTargetKey(target)
		at := target.Timestamp
		if at.IsZero() {
			at = row.Timestamp
		}
		if at.IsZero() {
			continue
		}
		if last, seen := e.lastProbe[key]; seen && !at.After(last) {
			continue
		}
		e.lastProbe[key] = at
		e.probes++
		e.targets[key] = true
		dimensions := map[string]string{"target": strings.TrimSpace(target.Name), "endpoint": strings.TrimSpace(target.Endpoint)}
		for i, sla := range e.slas {
			if !analysis.MetricSLADimensionsMatch(sla.Dimensions, dimensions) {
				continue
			}
			// The metric must exist for the target: a TLS timing on plain
			// HTTP, or any timing of a target that never answered, does not.
			if _, exists := metricSLALatencySample(sla.Metric, target); exists {
				e.matched[i] = true
			}
			if !e.ok[i] {
				continue
			}
			series := e.series[i][key]
			if series == nil {
				if len(e.series[i]) >= analysis.MaxMetricSLASeriesPerSLA {
					// Never judge on part of the targets.
					e.overflow[i] = true
					continue
				}
				series = &metricSLALatencySeries{target: dimensions["target"], endpoint: dimensions["endpoint"], acc: analysis.NewMetricSLASampleAccumulator(e.from[i], e.until[i], e.bucketFor(key))}
				e.series[i][key] = series
				e.order[i] = append(e.order[i], key)
			}
			if at.Before(e.from[i]) || at.After(e.until[i]) {
				continue
			}
			value, ok := metricSLALatencySample(sla.Metric, target)
			if ok {
				series.acc.Add(at, value)
			} else {
				// A failed probe still shows the target was observed; it is
				// just not a latency sample.
				series.acc.MarkCovered(at)
			}
		}
	}
}

// metricSLALatencySample maps one probe to a sample of a catalogue metric.
// Phase and total timings count only for successful probes with a positive
// value (a failed probe records 0); jitter needs two successful probes; success is 100
// or 0 per probe so its average is the exact run success rate.
func metricSLALatencySample(metric string, target LatencyTarget) (float64, bool) {
	positive := func(v float64) (float64, bool) { return v, target.LastSuccess && v > 0 }
	switch metric {
	case "latency_ms":
		return positive(target.LatencyMs)
	case "probe_total_ms":
		return positive(target.ProbeTotalMs)
	case "dns_ms":
		return positive(target.DNSMs)
	case "connect_ms":
		return positive(target.ConnectMs)
	case "tls_ms":
		return positive(target.TLSMs)
	case "ttfb_ms":
		return positive(target.TTFBMs)
	case "jitter_ms":
		// Jitter is computed from successful probes only, so it is a sample
		// only when this probe succeeded and the rolling window held at
		// least two successes (otherwise the recorded 0 means "unknown").
		successes := target.SuccessRatePct * float64(target.SampleCount) / 100
		return target.JitterMs, target.LastSuccess && target.SampleCount >= 2 && successes >= 1.5
	case "probe_success_pct":
		if target.LastSuccess {
			return 100, true
		}
		return 0, true
	}
	return 0, false
}

// results judges every latency SLA. Series of a target that never answered
// in the window carry no latency, so only a success-rate SLA sees them.
func (e *metricSLALatencyEvidence) results(budget *analysis.MetricSLASeriesBudget) []analysis.MetricSLAResult {
	out := make([]analysis.MetricSLAResult, 0, len(e.slas))
	for i, sla := range e.slas {
		if e.fault != "" {
			out = append(out, analysis.MetricSLAResult{SLA: sla, Unit: sla.Unit, Status: analysis.MetricSLAStatusNotEvaluated, Message: e.fault})
			continue
		}
		if !e.ok[i] {
			// Applicability comes first (spec table 3.4): on a run that
			// recorded no probes, or probed no target this SLA selects, a
			// default does not apply, whatever its window. Otherwise a
			// window that never opened inside the run judged nothing.
			status, message := analysis.MetricSLAStatusNotEvaluated, metricSLAWindowMissMessage
			if e.probes == 0 || !e.matched[i] {
				status, message = metricSLAEmptyStatus(sla, e.emptyMessage())
			}
			out = append(out, analysis.MetricSLAResult{SLA: sla, Unit: sla.Unit, Status: status, Message: message})
			continue
		}
		if e.overflow[i] {
			out = append(out, analysis.MetricSLATooManySeriesResult(sla))
			continue
		}
		var series []analysis.MetricSLASeriesResult
		for _, key := range e.order[i] {
			s := e.series[i][key]
			if s.acc.Samples() == 0 {
				// Not probed in the window, never answered, or a phase this
				// target never reports (TLS on plain HTTP, DNS on an IP
				// literal, phases of a TCP probe): the metric does not exist
				// for it.
				continue
			}
			acc := s.acc
			if !e.liveUntil.IsZero() && e.liveUntil.Before(e.until[i]) {
				acc = acc.WithUntil(e.liveUntil)
			}
			result := analysis.JudgeMetricSLASamples(sla.MetricSLA, acc)
			result.Dimensions = map[string]string{"target": s.target, "endpoint": s.endpoint}
			series = append(series, result)
		}
		if len(series) > 0 && !budget.Take(len(series)) {
			out = append(out, analysis.MetricSLAOverBudgetResult(sla))
			continue
		}
		status, message := metricSLAEmptyStatus(sla, e.emptyMessage())
		out = append(out, analysis.FoldMetricSLAResult(sla, series, status, message))
	}
	return out
}

func (e *metricSLALatencyEvidence) emptyMessage() string {
	if e.probes == 0 {
		return "the run recorded no route latency probes"
	}
	return fmt.Sprintf("no reachable probed target matched this SLA (%d targets probed)", len(e.targets))
}

// metricSLAEmptyStatus decides how an SLA that matched no series is reported:
// a system default (or a scenario override of one) that does not fit the run
// is not applicable; an SLA the scenario authored itself expected evidence,
// so its absence is not evaluated.
const metricSLAWindowMissMessage = "the SLA window does not overlap the run"

func metricSLAEmptyStatus(sla analysis.ResolvedMetricSLA, message string) (string, string) {
	if sla.Provenance == analysis.MetricSLAProvenanceScenario {
		return analysis.MetricSLAStatusNotEvaluated, message
	}
	return analysis.MetricSLAStatusNotApplicable, message
}

// readMetricSLALatencyEvidence streams the archive's interval summaries into
// the latency evidence. The file is opened by the in-memory manifest's name:
// finalization has not yet written the manifest that names it to disk.
func readMetricSLALatencyEvidence(ctx context.Context, archivePath string, manifest *RunArchiveManifest, evidence *metricSLALatencyEvidence) error {
	if manifest.IntervalSummariesFile == "" || manifest.IntervalSummaryCount == 0 {
		return nil
	}
	// Two passes: the first learns each target's real probe spacing (rounds
	// slow down with many or unreachable targets, and the publication
	// cadence can change mid-run), the second judges with coverage buckets
	// sized from it.
	spacing := newMetricSLAProbeSpacing()
	if done, err := scanMetricSLALatencyRows(ctx, archivePath, manifest, evidence, spacing.add); done || err != nil {
		return err
	}
	evidence.targetBucket = spacing.buckets(evidence.bucket)
	evidence.lastProbe = map[string]time.Time{}
	_, err := scanMetricSLALatencyRows(ctx, archivePath, manifest, evidence, evidence.addRow)
	return err
}

// scanMetricSLALatencyRows feeds every archived interval row to visit. It
// returns done when the evidence was found faulty (recorded on evidence).
func scanMetricSLALatencyRows(ctx context.Context, archivePath string, manifest *RunArchiveManifest, evidence *metricSLALatencyEvidence, visit func(metricSLALatencyRow)) (bool, error) {
	file, _, err := openArchiveArtifactForRead(archivePath, manifest.IntervalSummariesFile)
	if err != nil {
		return true, err
	}
	defer file.Close()
	scanner := newArchiveJSONLScanner(file)
	var count int64
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return true, err
		}
		count++
		if count > manifest.IntervalSummaryCount {
			evidence.fault = "archived interval summaries exceed the manifest count; route latency was not judged"
			return true, nil
		}
		var row metricSLALatencyRow
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			evidence.fault = "an archived interval summary could not be read; route latency was not judged"
			return true, nil
		}
		visit(row)
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			evidence.fault = "an archived interval summary is too large to read; route latency was not judged"
			return true, nil
		}
		return true, err
	}
	return false, nil
}

// metricSLAProbeSpacing learns each target's probe spacing and how many
// targets a probe round covers.
type metricSLAProbeSpacing struct {
	last map[string]time.Time
	gaps map[string][]time.Duration
	// settled marks targets whose bucket is already sized (a provisional
	// evaluation sizes a target once): their gaps are no longer collected.
	settled map[string]bool
	// first is each target's first probe; kept only by a provisional
	// evaluation (settled is set).
	first map[string]time.Time
}

const metricSLAMaxSpacingSamples = 4096

// metricSLAProbeTargetWorst bounds one target's probe in a round: DNS (2 s),
// an HTTP probe (5 s) and its TCP fallback (5 s), plus slack. A round runs
// its targets maxConcurrentLatencyTargets at a time.
const metricSLAProbeTargetWorst = 20 * time.Second

func newMetricSLAProbeSpacing() *metricSLAProbeSpacing {
	return &metricSLAProbeSpacing{last: map[string]time.Time{}, gaps: map[string][]time.Duration{}}
}

func (p *metricSLAProbeSpacing) add(row metricSLALatencyRow) {
	if row.Latency == nil {
		return
	}
	for _, target := range row.Latency.Targets {
		key := latencyTargetKey(target)
		at := target.Timestamp
		if at.IsZero() {
			at = row.Timestamp
		}
		last, seen := p.last[key]
		if at.IsZero() || seen && !at.After(last) {
			continue
		}
		p.last[key] = at
		if !seen && p.settled != nil {
			p.first[key] = at
		}
		if seen && !p.settled[key] && len(p.gaps[key]) < metricSLAMaxSpacingSamples {
			p.gaps[key] = append(p.gaps[key], at.Sub(last))
		}
	}
}

// roundBound is two worst-case probe rounds for the targets seen so far.
func (p *metricSLAProbeSpacing) roundBound() time.Duration {
	rounds := (len(p.last) + maxConcurrentLatencyTargets - 1) / maxConcurrentLatencyTargets
	return 2 * time.Duration(max(1, rounds)) * metricSLAProbeTargetWorst
}

// buckets sizes each target's coverage bucket so that only a stall of the
// probe loop counts as missing evidence. A target that is down is still
// probed (its failures are covered); what legitimately slows probing is the
// round itself, which waits for its slowest targets. The bucket is the
// largest of: the cadence floor, two worst-case rounds for this run's target
// count, and twice the target's median spacing (a uniformly slower
// cadence). A gap longer than that is a real gap in the evidence.
func (p *metricSLAProbeSpacing) buckets(floor time.Duration) map[string]time.Duration {
	roundBound := p.roundBound()
	out := make(map[string]time.Duration, len(p.last))
	for key := range p.last {
		bucket := max(floor, roundBound)
		if gaps := p.gaps[key]; len(gaps) > 0 {
			sorted := slices.Clone(gaps)
			slices.Sort(sorted)
			bucket = max(bucket, 2*sorted[len(sorted)/2])
		}
		out[key] = bucket
	}
	return out
}
