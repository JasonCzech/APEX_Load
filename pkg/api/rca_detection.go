package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Detection limitations the archive adapter adds.
const (
	limitationIntervalDistributionsReconstructed = "interval_distributions_reconstructed"
	limitationIntervalDistributionsMissing       = "interval_distributions_missing"
	limitationDetectionEvidenceCut               = "detection_evidence_cut"
	limitationMonitorSemanticsUnknown            = "monitor_semantics_unknown"
	limitationActionsJudged                      = "actions_judged"
	limitationDetectionEvidenceUnreadable        = "detection_evidence_unreadable"
	limitationCumulativeSeriesRated              = "cumulative_series_rated"
	limitationActionDetailCut                    = "action_series_detail_cut"
)

// rcaJointDimension is the archive dimension of joint (version 3) interval
// evidence, keyed by its exact [action, network profile, hierarchy, phase]
// tuple; its series IDs start with rca.SeriesJointPrefix.
const rcaJointDimension = "action_dimensions"

// rcaIdentityScope is the run a series' measurement identity belongs to.
type rcaIdentityScope struct {
	project, scenario string
}

func archiveIdentityScope(manifest *RunArchiveManifest) rcaIdentityScope {
	provenance := manifest.Provenance
	if manifest.InitialProvenance != nil {
		provenance = *manifest.InitialProvenance
	}
	return rcaIdentityScope{project: normalizeProjectID(provenance.ProjectID), scenario: provenance.ScenarioID}
}

// rcaRunSeriesIdentity is the measurement identity of a transaction, action or
// joint series: the MetricPoint projection of what it measures in the run.
func rcaRunSeriesIdentity(scope rcaIdentityScope, dimension, key, metric, unit, inputKind string, bucket time.Duration) string {
	point := analysis.MetricPoint{ProjectID: scope.project, Source: "apexload", ScenarioID: scope.scenario, MetricName: dimension + "." + metric,
		Kind: analysis.KindGauge, InputKind: inputKind, Unit: unit, Dimensions: map[string]string{dimension: key}}
	identity, err := analysis.MeasurementSeriesIdentityOfRecorded(point, analysis.SeriesObservation{Mode: rca.ObservationInterval, BucketNanos: int64(bucket)})
	if err != nil {
		return ""
	}
	return identity.SHA256
}

// What a transaction's intervals can lack in time.
const (
	detailIntervalsTruncated = "the archived interval distributions were truncated"
	detailIntervalsStopped   = "the analysis budget stopped the interval read before every interval was collected"
	// detailIntervalsUnreadable starts the detail of a failed read.
	detailIntervalsUnreadable = "the interval distributions"
	detailIntervalsBounded    = ", within bounds that cut some intervals"
)

// intervalsCut reports that readTransactionSeries did not read every interval.
func intervalsCut(limitations []rca.Limitation) bool {
	return slices.ContainsFunc(limitations, func(l rca.Limitation) bool {
		return l.Detail == detailIntervalsTruncated || l.Detail == detailIntervalsStopped || strings.HasSuffix(l.Detail, detailIntervalsBounded)
	})
}

// errRCADetectionStopped ends an archive read once the analysis budget is
// spent; what was read so far is still analyzed.
var errRCADetectionStopped = errors.New("detection evidence read stopped")

// archiveLoadLevels are the run's steady load levels with their load: VUsers
// for a closed model, the target arrival rate for an open one, both for a
// mixed run. They are the same settled spans baseline comparison uses, which
// skip each level's first 30 s (rca.DetectParams.LevelSettle).
func archiveLoadLevels(summaries []IntervalSummaryRecord, started time.Time, arrivalModel string) []rca.LoadLevel {
	if started.IsZero() {
		return nil
	}
	levels := func(windows []BaselineLoadWindow, set func(*rca.LoadLevel, float64)) []rca.LoadLevel {
		out := make([]rca.LoadLevel, 0, len(windows))
		for _, window := range windows {
			level := rca.LoadLevel{
				Start: started.Add(time.Duration(window.StartSeconds * float64(time.Second))),
				End:   started.Add(time.Duration(window.EndSeconds * float64(time.Second))),
			}
			// The load is a duration-weighted mean; keep its float noise out
			// of the assessment.
			set(&level, math.Round(window.Load*1e6)/1e6)
			out = append(out, level)
		}
		return out
	}
	vusers := levels(baselineStableWindows(summaries, started, "", BaselineComparisonWindow{}), func(l *rca.LoadLevel, load float64) { l.VUsers = load })
	if arrivalModel != rca.ArrivalOpen && arrivalModel != rca.ArrivalMixed {
		return vusers
	}
	rate := levels(stableLoadWindows(summaries, started, "", BaselineComparisonWindow{}, func(s IntervalSummaryRecord) (float64, bool) {
		return s.TargetTPS, s.TargetTPS > 0
	}), func(l *rca.LoadLevel, load float64) { l.Rate = load })
	if arrivalModel == rca.ArrivalOpen {
		return rate
	}
	return intersectLoadLevels(vusers, rate)
}

// intersectLoadLevels returns the overlaps of two sorted, disjoint level
// lists, each carrying both loads.
func intersectLoadLevels(a, b []rca.LoadLevel) []rca.LoadLevel {
	var out []rca.LoadLevel
	for i, j := 0, 0; i < len(a) && j < len(b); {
		start, end := a[i].Start, a[i].End
		if b[j].Start.After(start) {
			start = b[j].Start
		}
		if b[j].End.Before(end) {
			end = b[j].End
		}
		if start.Before(end) {
			out = append(out, rca.LoadLevel{Start: start, End: end, VUsers: a[i].VUsers + b[j].VUsers, Rate: a[i].Rate + b[j].Rate})
		}
		if a[i].End.Before(b[j].End) {
			i++
		} else {
			j++
		}
	}
	return out
}

// rcaSeriesReader collects series up to a series limit and the budget's
// points per series, counting what it leaves out.
type rcaSeriesReader struct {
	// limit is how many series the reader may hold; negative means no limit.
	limit     int
	maxPoints int
	series    map[string]*rca.Series
	// coarsening widens the buckets of a series longer than maxPoints.
	coarsening map[string]*rca.Coarsening
	// left are the series left out over the limit, without points.
	left map[string]rca.Series
}

func newRCASeriesReader(limit, maxPoints int) *rcaSeriesReader {
	return &rcaSeriesReader{limit: limit, maxPoints: maxPoints, series: map[string]*rca.Series{}, coarsening: map[string]*rca.Coarsening{}, left: map[string]rca.Series{}}
}

// leave notes a series left out.
func (r *rcaSeriesReader) leave(s rca.Series) {
	s.Points, s.Widths = nil, nil
	r.left[s.ID] = s
}

// leftOut returns the series left out, in ID order.
func (r *rcaSeriesReader) leftOut() []rca.Series {
	out := make([]rca.Series, 0, len(r.left))
	for _, id := range slices.Sorted(maps.Keys(r.left)) {
		out = append(out, r.left[id])
	}
	return out
}

// add appends a point to a series, creating it from template when it is new.
func (r *rcaSeriesReader) add(template *rca.Series, point rca.SeriesPoint) {
	s := r.series[template.ID]
	if s == nil {
		if r.limit >= 0 && len(r.series) >= r.limit {
			if _, noted := r.left[template.ID]; !noted {
				r.leave(*template)
			}
			return
		}
		created := *template
		created.Points = nil
		s = &created
		r.series[template.ID] = s
	}
	c := r.coarsening[template.ID]
	if c == nil {
		c = &rca.Coarsening{}
		r.coarsening[template.ID] = c
	}
	c.Append(s, point, r.maxPoints)
}

// take moves another reader's series in, in ID order, as far as the limit goes.
func (r *rcaSeriesReader) take(other *rcaSeriesReader) {
	maps.Copy(r.left, other.left)
	for _, id := range slices.Sorted(maps.Keys(other.series)) {
		if r.limit >= 0 && len(r.series) >= r.limit {
			r.leave(*other.series[id])
			continue
		}
		r.series[id] = other.series[id]
	}
}

// list returns the series in ID order.
func (r *rcaSeriesReader) list() []rca.Series {
	ids := slices.Sorted(maps.Keys(r.series))
	out := make([]rca.Series, 0, len(ids))
	for _, id := range ids {
		out = append(out, *r.series[id])
	}
	return out
}

// archiveDetectionInput reads a run archive's series for onset detection:
// per transaction, the interval p95, error rate and throughput from the
// interval distributions, and every provider series from the monitor points.
// Transaction series take the series budget first, then the dependencies the
// run's rows reached (rows is nil when they were not read), and action detail
// takes only what every other series leaves. reserved is how many series the
// caller adds that come before the monitors'. Evidence that cannot be
// read becomes a limitation; only cancellation fails the read.
// observe, when set, sees every provider point read. semantics says what the
// monitors' metrics measure; nil reads them without an operator's decisions.
func archiveDetectionInput(ctx context.Context, record *storage.RunArchiveRecord, manifest *RunArchiveManifest, summaries []IntervalSummaryRecord, arrivalModel string, budgeter *rca.Budgeter, budget rca.Budget, observe func(analysis.MetricPoint), rows *rcaRowCollectors, reserved int, semantics *rcaMetricSemantics) (rca.DetectionInput, error) {
	input := rca.DetectionInput{Levels: archiveLoadLevels(summaries, archiveRunStarted(manifest), arrivalModel)}
	input.Limitations = steadyTimeLimitations(summaries, archiveRunStarted(manifest), arrivalModel, input.Levels)
	unreadable := func(what string, err error) {
		input.Limitations = append(input.Limitations, rca.Limitation{Code: limitationDetectionEvidenceUnreadable, Detail: what + " could not be read: " + err.Error()})
	}
	limit := -1
	if budget.MaxSeries > 0 {
		limit = budget.MaxSeries
	}
	var detailActions map[string]bool
	without := ""
	if rows != nil {
		detailActions = rows.steps.detailActions()
		if rows.devices.refusalsOnly() {
			without = metricSLADeviceSessionAction
		}
	}
	transactions, joint, actionDetail, limitations, err := readTransactionSeries(ctx, record, manifest, budgeter, limit, budget.MaxSeriesPoints, detailActions, without)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return input, ctxErr
	}
	if err != nil {
		unreadable(detailIntervalsUnreadable, err)
		transactions = newRCASeriesReader(limit, budget.MaxSeriesPoints)
		joint = newRCASeriesReader(limit, budget.MaxSeriesPoints)
	}
	addSummaryLLMSeries(transactions, archiveIdentityScope(manifest), summaries)
	input.LeaveOut(transactions.leftOut()...)
	judged := transactions.list()
	jointSeries := joint.list()
	var percentiles, phases []rca.Series
	if rows != nil {
		var thin []rca.Limitation
		percentiles, thin = rows.percentiles.percentileSeries(judged, [][]rca.Series{actionDetail, jointSeries}, input.Levels, budget.MaxSeriesPoints)
		phases = rows.instances.phaseSeries(judged)
		limitations = slices.Concat(limitations, thin, rows.instances.limitations())
	}
	input.Limitations = append(input.Limitations, limitations...)
	if limit >= 0 {
		limit = max(0, limit-len(transactions.series))
	}
	var own, detail, failures []rca.Series
	ownDropped := 0
	if rows != nil {
		var cut []rca.Limitation
		own, detail, cut = rows.dependencies.series()
		input.Limitations = append(input.Limitations, cut...)
		failures, cut = rows.errors.series()
		input.Limitations = append(input.Limitations, cut...)
		input.Limitations = append(input.Limitations, rows.steps.limitations()...)
		if limit >= 0 {
			if ownDropped = max(0, len(own)-limit); ownDropped > 0 {
				input.LeaveOut(own[limit:]...)
				own = own[:limit]
				input.Limitations = append(input.Limitations, rca.Limitation{Code: limitationDependencySeriesCut, Detail: fmt.Sprintf("the series budget left out %d dependency series", ownDropped)})
			}
			limit -= len(own)
		}
		// What the clients measured of their messages and the brokers of their
		// queues counts among the dependencies' series.
		messages, cut := rows.messaging.series()
		input.Limitations = append(input.Limitations, cut...)
		if limit >= 0 && len(messages) > limit {
			ownDropped += len(messages) - limit
			input.Limitations = append(input.Limitations, rca.Limitation{Code: limitationMessagingDimensionsCut, Detail: fmt.Sprintf("the series budget left out %d client measures of queues and topics", len(messages)-limit)})
			input.LeaveOut(messages[limit:]...)
			messages = messages[:limit]
		}
		own = append(own, messages...)
		if limit >= 0 {
			limit -= len(messages)
		}
		// So does what the other protocols recorded of theirs.
		protocols, protocolDetail, cut := rows.protocols.series()
		input.Limitations = append(input.Limitations, cut...)
		if limit >= 0 && len(protocols) > limit {
			ownDropped += len(protocols) - limit
			input.Limitations = append(input.Limitations, rca.Limitation{Code: limitationDependencySeriesCut, Detail: fmt.Sprintf("the series budget left out %d series protocols gave of their dependencies", len(protocols)-limit)})
			input.LeaveOut(protocols[limit:]...)
			protocols = protocols[:limit]
		}
		own, detail = append(own, protocols...), append(detail, protocolDetail...)
		if limit >= 0 {
			limit -= len(protocols)
		}
		brokers, dropped, cut, err := readBrokerSeries(ctx, record, manifest, rows.messaging, budgeter, limit, budget.MaxSeriesPoints)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return input, ctxErr
		}
		if err != nil {
			unreadable("the brokers' state", err)
		}
		input.Limitations = append(input.Limitations, cut...)
		own, ownDropped = append(own, brokers...), ownDropped+len(dropped)
		input.LeaveOut(dropped...)
		if limit >= 0 {
			limit = max(0, limit-len(brokers))
		}
	}
	// However many series the monitors have, those of the load generators and
	// the providers' events are few and say what no other does.
	if limit >= 0 {
		limit = max(0, limit-reserved)
	}
	monitors := newRCASeriesReader(limit, budget.MaxSeriesPoints)
	if semantics == nil {
		semantics = newRCAMetricSemantics(manifest, nil)
	}
	read, err := readMonitorSeries(ctx, record, manifest, monitors, budgeter, semantics, observe)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return input, ctxErr
	}
	if err != nil {
		unreadable("the monitor points", err)
	}
	if len(read.unknown) > 0 {
		input.Limitations = append(input.Limitations, rca.Limitation{Code: limitationMonitorSemanticsUnknown, Detail: read.unknown.detail()})
	}
	if len(read.unsupported) > 0 {
		input.Limitations = append(input.Limitations, rca.Limitation{Code: limitationMonitorKindUnsupported, Detail: read.unsupported.detail()})
	}
	if rated := read.rated; rated > 0 {
		input.Limitations = append(input.Limitations, rca.Limitation{Code: limitationCumulativeSeriesRated, Detail: fmt.Sprintf("%d counter series were read as the count added per bucket between samples; a counter reset is a gap", rated)})
	}
	input.LeaveOut(monitors.leftOut()...)
	if read.cut || len(monitors.left) > 0 {
		input.Limitations = append(input.Limitations, rca.Limitation{Code: limitationDetectionEvidenceCut, Detail: fmt.Sprintf("the series budget or analysis budget left out monitor evidence (%d series)", len(monitors.left))})
	}
	// The devices' crash counts and then what they sampled (a few series per
	// device) come next.
	deviceLimit := -1
	if limit >= 0 {
		deviceLimit = max(0, limit-len(monitors.series))
	}
	devices := newRCASeriesReader(deviceLimit, budget.MaxSeriesPoints)
	var kinds *deviceKinds
	if rows != nil {
		kinds = rows.devices.kinds
	}
	addDeviceCrashSeries(devices, manifest, summaries, kinds)
	var ran *deviceCollector
	if rows != nil {
		ran = rows.devices
	}
	input.Limitations = append(input.Limitations, addDeviceMetricSeries(devices, manifest, summaries, ran)...)
	input.LeaveOut(devices.leftOut()...)
	if len(devices.left) > 0 {
		input.Limitations = append(input.Limitations, rca.Limitation{Code: limitationDetectionEvidenceCut, Detail: fmt.Sprintf("the series budget left out %d device series", len(devices.left))})
	}
	// Joint action-dimension slices take what the series budget leaves.
	input.LeaveOut(joint.leftOut()...)
	jointDropped := len(joint.left)
	if limit >= 0 {
		if remaining := max(0, limit-len(monitors.series)-len(devices.series)); len(jointSeries) > remaining {
			jointDropped += len(jointSeries) - remaining
			input.LeaveOut(jointSeries[remaining:]...)
			jointSeries = jointSeries[:remaining]
		}
	}
	if jointDropped > 0 {
		input.Limitations = append(input.Limitations, rca.Limitation{Code: limitationDetectionEvidenceCut, Detail: fmt.Sprintf("the series budget left out %d joint action-dimension series", jointDropped)})
	}
	// One record of what the budget cut, across every kind of series.
	budgeter.Series(len(transactions.series) + len(transactions.left) + len(own) + ownDropped + len(monitors.series) + len(monitors.left) + len(jointSeries) + jointDropped + len(devices.series) + len(devices.left))
	input.Series = slices.Concat(judged, own, monitors.list(), jointSeries, devices.list(), percentiles, detail, failures, phases, actionDetail)
	if rows != nil {
		rows.devices.markHubTimeApart(input.Series)
	}
	if budget.MaxSeries > 0 {
		var dropped []rca.Series
		input.Series, dropped = trimRCAYieldingSeries(input.Series, budget.MaxSeries)
		input.LeaveOut(dropped...)
		input.Limitations = append(input.Limitations, rcaYieldedLimitations(dropped)...)
	}
	return input, nil
}

// addDeviceCrashSeries adds, per device label a device observer watched
// for crashes, its app crash and not-responding events per interval
// (rca.SeriesDevice event series, unit events): each window's own counts,
// merged across generators. Detection treats any count above zero as an
// onset and the quiet buckets after it as a fresh baseline, so every burst
// of crashes is its own anomaly. The device summaries (interval and report)
// hold only these window counts; running totals, for MP7.2's crash SLA, are
// derived from them (protocol.DeviceCrashRunningTotals).
//
// Nothing on iOS reports an app that hangs, so its devices have no
// not-responding series; and where no crash log was read (kinds), a crash shows
// only at a failed step, so that none was counted rules none out.
func addDeviceCrashSeries(reader *rcaSeriesReader, manifest *RunArchiveManifest, summaries []IntervalSummaryRecord, kinds *deviceKinds) {
	windows := archiveIntervalWindows(summaries)
	if reader == nil || len(windows) == 0 {
		return
	}
	device := make([]*protocol.DeviceSummary, len(windows))
	watched := false
	for i, w := range windows {
		device[i] = summaries[w.summary].Device
		if device[i] != nil {
			for _, label := range device[i].Devices {
				watched = watched || (label != nil && label.CrashWatch)
			}
		}
	}
	if !watched {
		return
	}
	file := "interval_summaries.jsonl"
	if manifest != nil && manifest.IntervalSummariesFile != "" {
		file = manifest.IntervalSummariesFile
	}
	bucket := windows[0].end.Sub(windows[0].start)
	templates := map[string]*rca.Series{}
	series := func(label, counter string) *rca.Series {
		id := rca.SeriesDevice + "/" + label + "/" + counter
		if found := templates[id]; found != nil {
			return found
		}
		created := &rca.Series{ID: id, Kind: rca.SeriesDevice, Measures: signatures.KindAppCrash, Unit: rca.SeriesUnitEvents,
			// The events counted in each window.
			Observation: rca.ObservationInterval, Bucket: bucket, SilenceUnproven: kinds.crashesUnseen(label),
			Evidence: rca.EvidenceRef{Kind: "interval", Locator: file + "#device=" + label}}
		templates[id] = created
		return created
	}
	counts := protocol.DeviceCrashWindowCounts(device)
	for i, w := range windows {
		for _, label := range slices.Sorted(maps.Keys(counts[i])) {
			count := counts[i][label]
			reader.add(series(label, protocol.DeviceCounterAppCrashes), rca.SeriesPoint{At: w.start, Value: float64(count.AppCrashes), Valid: true})
			if iosDevice(label) && count.AppNotResponding == 0 {
				continue
			}
			reader.add(series(label, protocol.DeviceCounterAppNotResponding), rca.SeriesPoint{At: w.start, Value: float64(count.AppNotResponding), Valid: true})
		}
	}
}

// transactionSeries builds one dimension's series from the interval
// distributions: a p95, error-rate and throughput point per key and interval.
type transactionSeries struct {
	dimension string
	scope     rcaIdentityScope
	reader    *rcaSeriesReader
	// names is the sorted list of keys seen so far.
	names     []string
	templates map[string]*transactionTemplates
	// only, when set, are the keys read from now on.
	only map[string]bool
	// without is an action whose series are left out, "" for none.
	without string
}

type transactionTemplates struct {
	latency, errorRate, throughput               rca.Series
	ttft, tpot, outputTokensPerSec, throttleRate rca.Series
}

type distributionInterval struct {
	start    time.Time
	complete bool
}

func newTransactionSeries(dimension string, scope rcaIdentityScope, limit, maxPoints int) *transactionSeries {
	return &transactionSeries{dimension: dimension, scope: scope, reader: newRCASeriesReader(limit, maxPoints), templates: map[string]*transactionTemplates{}}
}

// reads reports whether a key's series are kept. The engine files a streamed
// protocol's results under child:<action> or aggregate:<action>
// (metricActionDimension), while the rows the names come from say <action>.
func (t *transactionSeries) reads(name string) bool {
	if t.without != "" && t.actionOf(name) == t.without {
		return false
	}
	if t.only == nil || t.only[name] {
		return true
	}
	for _, prefix := range []string{"child:", "aggregate:"} {
		if action, ok := strings.CutPrefix(name, prefix); ok && t.only[action] {
			return true
		}
	}
	return false
}

// actionOf is the action a key names, "" for a transaction.
func (t *transactionSeries) actionOf(name string) string {
	switch t.dimension {
	case "action":
		return name
	case rcaJointDimension:
		var labels []string
		if json.Unmarshal([]byte(name), &labels) == nil && len(labels) > 0 {
			return labels[0]
		}
	}
	return ""
}

// restrict drops every key but these; nil keeps them all.
func (t *transactionSeries) restrict(only map[string]bool) {
	if t.only = only; only == nil {
		return
	}
	t.names = slices.DeleteFunc(t.names, func(name string) bool { return !t.reads(name) })
	for name, templates := range t.templates {
		if t.reads(name) {
			continue
		}
		delete(t.templates, name)
		for _, s := range []*rca.Series{&templates.latency, &templates.errorRate, &templates.throughput, &templates.ttft, &templates.tpot, &templates.outputTokensPerSec, &templates.throttleRate} {
			delete(t.reader.series, s.ID)
			delete(t.reader.coarsening, s.ID)
		}
	}
}

// templatesFor returns a key's series templates, created on first sight.
func (t *transactionSeries) templatesFor(name string, bucket time.Duration) (*transactionTemplates, bool) {
	if found, ok := t.templates[name]; ok {
		return found, false
	}
	evidence := rca.EvidenceRef{Kind: "interval", Locator: intervalDistributionsArchiveFileName + "#" + t.dimension + "=" + name}
	// A joint slice measures its action; transaction and action series
	// default to their own node.
	var nodes []string
	if t.dimension == rcaJointDimension {
		var labels []string
		if json.Unmarshal([]byte(name), &labels) == nil && len(labels) == 4 && labels[0] != "" {
			nodes = []string{rca.ActionNodeID(labels[0])}
		}
	}
	series := func(suffix, kind, measures, unit, inputKind string) rca.Series {
		return rca.Series{ID: t.dimension + "/" + name + "/" + suffix, Kind: kind, Measures: measures, Unit: unit, Observation: rca.ObservationInterval, Bucket: bucket, Evidence: evidence,
			Nodes: slices.Clone(nodes), Identity: rcaRunSeriesIdentity(t.scope, t.dimension, name, suffix, unit, inputKind, bucket)}
	}
	created := &transactionTemplates{
		latency:            series("p95_ms", rca.SeriesLatency, "", "ms", analysis.KindObservation),
		errorRate:          series("error_rate", rca.SeriesErrorRate, "", "%", analysis.KindCounter),
		throughput:         series("throughput", rca.SeriesThroughput, "", "1/s", analysis.KindCounter),
		ttft:               series("ttft_p95_ms", rca.SeriesLatency, signatures.KindTTFT, "ms", analysis.KindObservation),
		tpot:               series("tpot_p95_ms", rca.SeriesLatency, signatures.KindTPOT, "ms", analysis.KindObservation),
		outputTokensPerSec: series("output_tokens_per_s", rca.SeriesThroughput, signatures.KindThroughput, "tokens/s", analysis.KindCounter),
		throttleRate:       series(rca.SeriesThrottleRate, rca.SeriesErrorRate, signatures.KindRateLimit, "%", analysis.KindCounter),
	}
	// A failure is as rare here as in a dependency's error rate.
	created.errorRate.Dispersion = 100
	created.throttleRate.Dispersion = 100
	t.templates[name] = created
	index, _ := slices.BinarySearch(t.names, name)
	t.names = slices.Insert(t.names, index, name)
	return created, true
}

// add records one interval. A key absent from a complete interval after it
// first appeared completed nothing in it, so its throughput is zero there.
// Before it first appeared it was not measured, so there is no point: a
// group or request that starts later than the run begins at its own first
// interval instead of climbing from a baseline of zeros, which would make
// its appearance the run's largest anomaly.
func (t *transactionSeries) add(r IntervalDistributionRecord, current distributionInterval, bucket time.Duration) {
	present := r.Dimensions[t.dimension]
	if current.complete {
		for _, name := range t.names {
			if _, ok := present[name]; !ok {
				t.reader.add(&t.templates[name].throughput, rca.SeriesPoint{At: current.start, Valid: true})
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(present)) {
		if !t.reads(name) {
			continue
		}
		metric := present[name]
		templates, _ := t.templatesFor(name, bucket)
		counted, count := metric.Count > 0, addCount(0, metric.Count)
		t.reader.add(&templates.latency, rca.SeriesPoint{At: current.start, Value: metric.P95, Valid: counted && archivePercentileAvailable(metric.PercentileQuality) && finiteNonNegative(metric.P95), Count: count})
		errorRate := 0.0
		if counted {
			errorRate = float64(metric.Errors) / float64(metric.Count) * 100
		}
		t.reader.add(&templates.errorRate, rca.SeriesPoint{At: current.start, Value: errorRate, Valid: counted, Count: count})
		t.reader.add(&templates.throughput, rca.SeriesPoint{At: current.start, Value: float64(metric.Count) / r.WindowSeconds, Valid: true})
		if ok, streamed, ttftP95, tpotP95, outTokSec, throttlePct := extractIntervalLLMValues(metric.LLM, r.WindowSeconds); ok {
			t.reader.add(&templates.ttft, rca.SeriesPoint{At: current.start, Value: ttftP95, Valid: streamed && finiteNonNegative(ttftP95), Count: streamedCount(metric.LLM)})
			t.reader.add(&templates.tpot, rca.SeriesPoint{At: current.start, Value: tpotP95, Valid: streamed && finiteNonNegative(tpotP95), Count: streamedCount(metric.LLM)})
			t.reader.add(&templates.outputTokensPerSec, rca.SeriesPoint{At: current.start, Value: outTokSec, Valid: finiteNonNegative(outTokSec)})
			t.reader.add(&templates.throttleRate, rca.SeriesPoint{At: current.start, Value: throttlePct, Valid: finiteNonNegative(throttlePct), Count: addCount(0, metric.LLM.IntervalSummary.Requests)})
		}
	}
}

// widenStartClock widens the onsets of distributions rebuilt from rows by how
// long the transaction usually takes. They count a transaction where it
// started, so one that slowed because of a call it made at its end reads as
// slow from before that call: which came first cannot be told any closer.
func (t *transactionSeries) widenStartClock() {
	for _, templates := range t.templates {
		latency := t.reader.series[templates.latency.ID]
		if latency == nil {
			continue
		}
		var values []float64
		for _, p := range latency.Points {
			if p.Valid {
				values = append(values, p.Value)
			}
		}
		if len(values) == 0 {
			continue
		}
		slices.Sort(values)
		usual := time.Duration(values[len(values)/2] * float64(time.Millisecond))
		for _, s := range []*rca.Series{&templates.latency, &templates.errorRate, &templates.throughput, &templates.ttft, &templates.tpot, &templates.outputTokensPerSec, &templates.throttleRate} {
			if kept := t.reader.series[s.ID]; kept != nil {
				kept.ClockUncertainty += usual
			}
		}
	}
}

// streamedCount is how many streamed requests an interval's token times are
// of, 0 when not recorded.
func streamedCount(m *LiveLLMMetrics) int32 {
	if m.IntervalSummary == nil {
		return 0
	}
	return addCount(0, m.IntervalSummary.StreamedRequests)
}

// extractIntervalLLMValues reads what finished in one interval, and is not ok
// when no request did. The summary and rates beside it are of the last half
// minute (llmRollingWindow), so they would repeat earlier intervals and hide a
// stall.
func extractIntervalLLMValues(m *LiveLLMMetrics, windowSec float64) (ok, streamed bool, ttftP95, tpotP95, outTokSec, throttlePct float64) {
	if m == nil || m.IntervalSummary == nil || max(m.IntervalRequests, m.IntervalSummary.Requests) <= 0 {
		return false, false, 0, 0, 0, 0
	}
	sub := m.IntervalSummary
	streamed = sub.StreamedRequests > 0 || sub.P95TTFTMs > 0 || sub.P95TPOTMs > 0
	outTokSec = m.IntervalOutputTokensPerSec
	if outTokSec <= 0 && windowSec > 0 {
		outTokSec = float64(sub.CompletionTokens) / windowSec
	}
	if sub.Requests > 0 {
		throttlePct = float64(sub.ThrottledRequests) / float64(sub.Requests) * 100
	}
	return true, streamed, sub.P95TTFTMs, sub.P95TPOTMs, outTokSec, throttlePct
}

// addSummaryLLMSeries emits run-level LLM interval series (ttft_p95_ms,
// tpot_p95_ms, output_tokens_per_s, throttle_rate) when interval summaries
// carry LLM metrics and per-key interval distributions did not already record
// them.
func addSummaryLLMSeries(reader *rcaSeriesReader, scope rcaIdentityScope, summaries []IntervalSummaryRecord) {
	if reader == nil || len(summaries) == 0 {
		return
	}
	for id := range reader.series {
		if strings.HasSuffix(id, "/ttft_p95_ms") {
			return
		}
	}
	hasLLM := false
	for _, s := range summaries {
		if ok, _, _, _, _, _ := extractIntervalLLMValues(s.LLM, s.SampleWindowSeconds); ok {
			hasLLM = true
			break
		}
	}
	if !hasLLM {
		return
	}
	dimension, key := "transaction", "llm"
	for _, id := range slices.Sorted(maps.Keys(reader.series)) {
		parts := strings.SplitN(id, "/", 3)
		if len(parts) == 3 && (parts[0] == "transaction" || parts[0] == "action") {
			dimension, key = parts[0], parts[1]
			break
		}
	}
	windows := archiveIntervalWindows(summaries)
	if len(windows) == 0 {
		return
	}
	bucket := windows[0].end.Sub(windows[0].start)
	ts := newTransactionSeries(dimension, scope, -1, reader.maxPoints)
	ts.reader = reader
	templates, _ := ts.templatesFor(key, bucket)
	// These series aggregate the whole run, whichever key they are filed
	// under.
	for _, s := range []*rca.Series{&templates.ttft, &templates.tpot, &templates.outputTokensPerSec, &templates.throttleRate} {
		s.RunLevel = true
	}
	began := false
	for _, w := range windows {
		s := summaries[w.summary]
		ok, streamed, ttftP95, tpotP95, outTokSec, throttlePct := extractIntervalLLMValues(s.LLM, w.end.Sub(w.start).Seconds())
		if !ok {
			// Once requests had finished, an interval in which none did gave
			// no tokens, and has no times or rates.
			if began {
				gap := rca.SeriesPoint{At: w.start}
				reader.add(&templates.ttft, gap)
				reader.add(&templates.tpot, gap)
				reader.add(&templates.throttleRate, gap)
				reader.add(&templates.outputTokensPerSec, rca.SeriesPoint{At: w.start, Valid: s.LLM == nil || !s.LLM.Incomplete})
			}
			continue
		}
		began = true
		reader.add(&templates.ttft, rca.SeriesPoint{At: w.start, Value: ttftP95, Valid: streamed && finiteNonNegative(ttftP95), Count: streamedCount(s.LLM)})
		reader.add(&templates.tpot, rca.SeriesPoint{At: w.start, Value: tpotP95, Valid: streamed && finiteNonNegative(tpotP95), Count: streamedCount(s.LLM)})
		reader.add(&templates.outputTokensPerSec, rca.SeriesPoint{At: w.start, Value: outTokSec, Valid: finiteNonNegative(outTokSec)})
		reader.add(&templates.throttleRate, rca.SeriesPoint{At: w.start, Value: throttlePct, Valid: finiteNonNegative(throttlePct), Count: addCount(0, s.LLM.IntervalSummary.Requests)})
	}
}

// automaticIterationTransactions are the names the engine gives the
// per-iteration transaction it records for a script that defines none: the
// script's name, or script_iteration.
func automaticIterationTransactions(manifest *RunArchiveManifest) map[string]bool {
	provenance := manifest.Provenance
	if manifest.InitialProvenance != nil {
		provenance = *manifest.InitialProvenance
	}
	names := map[string]bool{"script_iteration": true}
	for _, g := range provenance.Groups {
		if name := strings.TrimSpace(g.ScriptName); name != "" {
			names[name] = true
		}
	}
	return names
}

// readTransactionSeries reads the run's transaction series. A run whose
// scripts defined no business transactions, so that it recorded at most the
// engine's automatic per-iteration ones, is judged on its actions too; once
// an authored transaction appears, the actions are detail, returned
// separately and only for detailActions (nil for every one). The action without
// is left out, "" for none. Runs
// archived without the distributions sidecar are rebuilt from their rows,
// within bounds.
// Joint interval evidence (version 3) also becomes series, one per exact
// [action, network profile, hierarchy, phase] tuple it recorded, returned
// separately; absence from a record of another version is not a zero.
func readTransactionSeries(ctx context.Context, record *storage.RunArchiveRecord, manifest *RunArchiveManifest, budgeter *rca.Budgeter, limit, maxPoints int, detailActions map[string]bool, without string) (*rcaSeriesReader, *rcaSeriesReader, []rca.Series, []rca.Limitation, error) {
	var limitations []rca.Limitation
	collected := newTransactionCollector(manifest, limit, maxPoints, detailActions, without)
	read := 0
	emit := func(r IntervalDistributionRecord) error {
		if read%1000 == 999 && budgeter.Exhausted() {
			return errRCADetectionStopped
		}
		read++
		collected.add(r)
		return ctx.Err()
	}
	var err error
	if manifest.IntervalDistributionsFile != "" {
		err = forEachArchiveRecordContext(ctx, record, func(m *RunArchiveManifest) string { return m.IntervalDistributionsFile }, func(r *IntervalDistributionRecord) error { return emit(*r) })
		if manifest.IntervalDistributionsTruncated {
			limitations = append(limitations, rca.Limitation{Code: limitationDetectionEvidenceCut, Detail: detailIntervalsTruncated})
		}
	} else {
		var truncated bool
		truncated, err = reconstructIntervalDistributions(ctx, record, emit)
		detail := "the run archived no interval distributions; they were rebuilt from its rows"
		if truncated {
			detail += detailIntervalsBounded
		}
		limitations = append(limitations, rca.Limitation{Code: limitationIntervalDistributionsReconstructed, Detail: detail})
	}
	if errors.Is(err, errRCADetectionStopped) {
		limitations = append(limitations, rca.Limitation{Code: limitationDetectionEvidenceCut, Detail: detailIntervalsStopped})
		err = nil
	}
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if manifest.IntervalDistributionsFile == "" || manifest.IntervalDistributionsSource == intervalDistributionSourceRows {
		collected.transactions.widenStartClock()
	}
	reader, detail, more := collected.finish()
	return reader, collected.joint.reader, detail, append(limitations, more...), nil
}

// transactionCollector builds a run's transaction series from its intervals,
// given one at a time and in order.
type transactionCollector struct {
	transactions, actions, joint *transactionSeries
	automatic                    map[string]bool
	detailActions                map[string]bool
	without                      string
	// asDetail says the actions are detail; actionNames are the distinct ones
	// seen, to say how many are left out.
	asDetail    bool
	actionNames map[string]bool
}

// newTransactionCollector starts a collector; readTransactionSeries says what
// detailActions and without do.
func newTransactionCollector(manifest *RunArchiveManifest, limit, maxPoints int, detailActions map[string]bool, without string) *transactionCollector {
	scope := archiveIdentityScope(manifest)
	c := &transactionCollector{
		transactions: newTransactionSeries("transaction", scope, limit, maxPoints), actions: newTransactionSeries("action", scope, limit, maxPoints), joint: newTransactionSeries(rcaJointDimension, scope, limit, maxPoints),
		automatic: automaticIterationTransactions(manifest), detailActions: detailActions, without: without, actionNames: map[string]bool{},
	}
	c.actions.without, c.joint.without = without, without
	return c
}

// authored reports whether a transaction the script defined was seen.
func (c *transactionCollector) authored() bool {
	return slices.ContainsFunc(c.transactions.names, func(name string) bool { return !c.automatic[name] })
}

func (c *transactionCollector) add(r IntervalDistributionRecord) {
	if r.WindowSeconds <= 0 || math.IsNaN(r.WindowSeconds) || math.IsInf(r.WindowSeconds, 0) {
		return
	}
	bucket := time.Duration(r.WindowSeconds * float64(time.Second))
	current := distributionInterval{start: r.Timestamp.UTC().Add(-bucket), complete: !r.Incomplete}
	c.transactions.add(r, current, bucket)
	if r.EvidenceVersion >= 3 {
		c.joint.add(r, current, bucket)
	}
	for name := range r.Dimensions["action"] {
		if name != c.without && len(c.actionNames) < maxRCAActionNames {
			c.actionNames[name] = true
		}
	}
	if !c.asDetail && c.authored() {
		c.asDetail = true
		c.actions.restrict(c.detailActions)
	}
	c.actions.add(r, current, bucket)
}

// finish returns the series that are judged, those that are detail, and what
// was left out.
func (c *transactionCollector) finish() (*rcaSeriesReader, []rca.Series, []rca.Limitation) {
	transactions, actions := c.transactions, c.actions
	var limitations []rca.Limitation
	var detail []rca.Series
	chosen := transactions
	switch {
	case c.asDetail:
		detail = actions.reader.list()
		for i := range detail {
			detail[i].Role = rca.RoleDetail
		}
	case len(actions.names) == 0:
	case len(transactions.names) == 0:
		chosen = actions
		limitations = append(limitations, rca.Limitation{Code: limitationActionsJudged, Detail: "the run defined no business transactions, so its actions were judged"})
	default:
		// The automatic per-iteration transactions say an iteration slowed;
		// the actions say which request did.
		for _, id := range slices.Sorted(maps.Keys(actions.reader.series)) {
			if transactions.reader.limit >= 0 && len(transactions.reader.series) >= transactions.reader.limit {
				transactions.reader.leave(*actions.reader.series[id])
				continue
			}
			transactions.reader.series[id] = actions.reader.series[id]
		}
		maps.Copy(transactions.reader.left, actions.reader.left)
		limitations = append(limitations, rca.Limitation{Code: limitationActionsJudged, Detail: "the run's scripts defined no business transactions, so its actions were judged beside their automatic per-iteration transactions"})
	}
	if left := len(c.actionNames) - len(actions.names); c.asDetail && left > 0 {
		count := strconv.Itoa(left)
		if len(c.actionNames) == maxRCAActionNames {
			count = "at least " + count
		}
		limitations = append(limitations, rca.Limitation{Code: limitationActionDetailCut, Detail: count + " of the least busy actions have no detail series; the transactions they belong to were judged"})
	}
	if len(chosen.names) == 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationIntervalDistributionsMissing, Detail: "no transaction intervals were available, so only provider series were judged"})
	}
	if len(chosen.reader.left) > 0 {
		limitations = append(limitations, rca.Limitation{Code: limitationDetectionEvidenceCut, Detail: fmt.Sprintf("the series budget left out %d %s series", len(chosen.reader.left), chosen.dimension)})
	}
	return chosen.reader, detail, limitations
}

func finiteNonNegative(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0
}

// monitorRead is what reading a run's monitor points left out or changed.
type monitorRead struct {
	// cut says the analysis budget stopped the read.
	cut bool
	// unknown are the points nothing says how to observe, and unsupported
	// those of a kind that cannot be judged.
	unknown, unsupported skippedMonitors
	// rated is how many counter series were read as rates.
	rated int
}

// readMonitorSeries groups the archived monitor points into one series per
// provider query or collector source, metric and dimension set, and reads each
// counter series as the count added per bucket.
//
// A collector may send every metric an exporter has. Its series therefore take
// what the providers' leave of the budget, those that can be causes first.
func readMonitorSeries(ctx context.Context, record *storage.RunArchiveRecord, manifest *RunArchiveManifest, reader *rcaSeriesReader, budgeter *rca.Budgeter, semantics *rcaMetricSemantics, observe func(analysis.MetricPoint)) (monitorRead, error) {
	collected := newMonitorCollector(manifest, reader, semantics, observe)
	if manifest.MonitorEvidenceFile == "" {
		return collected.out, nil
	}
	read := 0
	err := forEachArchiveRecordContext(ctx, record, func(m *RunArchiveManifest) string { return m.MonitorEvidenceFile }, func(point *analysis.MetricPoint) error {
		read++
		if read%10000 == 0 {
			if budgeter.Exhausted() {
				return errRCADetectionStopped
			}
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if point.MetricVersion == managementMetricVersion && manifest.MonitorManagementFile != "" {
			// readBrokerSeries reads the snapshots these repeat.
			return nil
		}
		collected.add(point)
		return nil
	})
	cut := errors.Is(err, errRCADetectionStopped)
	if cut {
		err = nil
	}
	out := collected.finish()
	out.cut = cut
	return out, err
}

// monitorCollector builds a run's monitor series from its points, each
// series' given in time order.
type monitorCollector struct {
	reader *rcaSeriesReader
	// causes and others are the collectors' series, which take what the
	// providers' leave.
	causes, others *rcaSeriesReader
	collectors     map[string]collectorSource
	project, file  string
	semantics      *rcaMetricSemantics
	observe        func(analysis.MetricPoint)
	// templates are the series by key: their identities repeat for every
	// bucket, so each is derived once.
	templates map[string]*rca.Series
	out       monitorRead
}

func newMonitorCollector(manifest *RunArchiveManifest, reader *rcaSeriesReader, semantics *rcaMetricSemantics, observe func(analysis.MetricPoint)) *monitorCollector {
	return &monitorCollector{
		reader: reader, causes: newRCASeriesReader(reader.limit, reader.maxPoints), others: newRCASeriesReader(reader.limit, reader.maxPoints),
		collectors: collectorSources(manifest), project: archiveIdentityScope(manifest).project, file: manifest.MonitorEvidenceFile,
		semantics: semantics, observe: observe, templates: map[string]*rca.Series{}, out: monitorRead{unknown: skippedMonitors{}, unsupported: skippedMonitors{}},
	}
}

func (c *monitorCollector) add(point *analysis.MetricPoint) {
	if point.Provider == nil {
		source := c.collectors[point.Source]
		key := monitorSeriesKey(*point)
		template, cached := c.templates[key]
		if !cached {
			built, reason := source.template(*point, c.project, c.file, c.semantics)
			if reason != "" {
				c.out.unknown.add(point.Source, source.name, reason)
				return
			}
			if built.ID != "" {
				template = &built
				if c.observe != nil {
					c.observe(*point)
				}
			}
			c.templates[key] = template
		}
		if template == nil {
			c.out.unsupported.add(point.Source, source.name, "kind "+firstNonEmpty(point.Kind, analysis.KindUnknown))
			return
		}
		to := c.others
		if template.Measures != "" && template.Role == "" {
			to = c.causes
		}
		// Late is how a value arrived; it still holds for its time.
		good := point.Quality == analysis.QualityValid || point.Quality == analysis.QualityStale
		// A collector can send a value again that its source has not
		// changed since. One that follows an invalid one takes its place.
		if s := to.series[template.ID]; s != nil && len(s.Points) > 0 && s.Points[len(s.Points)-1].At.Equal(point.TimestampUTC) {
			if s.Points[len(s.Points)-1].Valid || !good || point.Value == nil {
				return
			}
			if s.Native == 0 {
				s.Points = s.Points[:len(s.Points)-1]
			}
		}
		addMonitorPoint(to, template, point, good)
		return
	}
	if c.observe != nil {
		c.observe(*point)
	}
	key := monitorSeriesKey(*point)
	template, cached := c.templates[key]
	if !cached {
		built, ok := monitorSeriesTemplate(*point, c.project, c.file, c.semantics)
		if ok {
			template = &built
		}
		c.templates[key] = template
	}
	if template == nil {
		c.out.unknown.add(point.Source, c.collectors[point.Source].name, "no observation semantics")
		return
	}
	if len(point.Provider.EntityIDs) > 0 {
		// Entity IDs are not part of a series' identity; a later point
		// may name more of what the series measures.
		if nodes := addSeriesNodes(template.Nodes, pointNodes(*point)); len(nodes) != len(template.Nodes) {
			template.Nodes = nodes
			if s := c.reader.series[template.ID]; s != nil {
				s.Nodes = slices.Clone(nodes)
			}
		}
	}
	addMonitorPoint(c.reader, template, point, point.Quality == analysis.QualityValid)
}

// finish settles what was collected into the reader.
func (c *monitorCollector) finish() monitorRead {
	for _, collected := range []*rcaSeriesReader{c.causes, c.others} {
		for _, s := range collected.series {
			settleSampledBucket(s)
		}
		c.reader.take(collected)
	}
	// A counter accumulates from an origin and cannot be compared bucket to
	// bucket; what it counted in each bucket can.
	for _, s := range c.reader.series {
		if s.Observation != rca.ObservationCumulative {
			continue
		}
		if derived, ok := rateCumulativeSeries(*s); ok {
			*s = derived
			c.out.rated++
		}
	}
	return c.out
}

// addMonitorPoint adds a point to its series, which is as uncertain in time as
// its least certain point.
func addMonitorPoint(reader *rcaSeriesReader, template *rca.Series, point *analysis.MetricPoint, good bool) {
	if clock := pointClockUncertainty(*point); clock > template.ClockUncertainty {
		template.ClockUncertainty = clock
		if s := reader.series[template.ID]; s != nil {
			s.ClockUncertainty = clock
		}
	}
	if clockUnmeasured(*point) && !template.ClockUnmeasured {
		template.ClockUnmeasured = true
		if s := reader.series[template.ID]; s != nil {
			s.ClockUnmeasured = true
		}
	}
	value := 0.0
	if point.Value != nil {
		value = *point.Value
	}
	valid := point.Value != nil && good && !math.IsNaN(value) && !math.IsInf(value, 0)
	reader.add(template, rca.SeriesPoint{At: point.TimestampUTC.UTC(), Value: value, Valid: valid})
}

// rateCumulativeSeries turns a counter's samples into the count it added per
// bucket between consecutive samples, each on the bucket its earlier sample
// starts. Samples spaced wider or narrower than the series' bucket are
// scaled to it. A sample below its predecessor is a counter reset, whose
// bucket is a gap, as is a bucket beside an invalid sample. A series with
// fewer than two samples stays cumulative, and is excluded.
func rateCumulativeSeries(s rca.Series) (rca.Series, bool) {
	points := slices.Clone(s.Points)
	slices.SortStableFunc(points, func(a, b rca.SeriesPoint) int { return a.At.Compare(b.At) })
	bucket := s.Bucket
	if bucket <= 0 {
		// The median spacing: one extra poll must not shrink the bucket.
		bucket = rca.MedianStep(points)
	}
	if bucket <= 0 || len(points) < 2 {
		return s, false
	}
	// Counts are per the series' own width, so coarsened buckets, which
	// average them, keep the same measure.
	per := bucket
	if s.Native > 0 {
		per = s.Native
	}
	out := make([]rca.SeriesPoint, 0, len(points)-1)
	for i := 1; i < len(points); i++ {
		previous, current := points[i-1], points[i]
		point := rca.SeriesPoint{At: previous.At}
		if dt := current.At.Sub(previous.At); previous.Valid && current.Valid && !current.Reset && dt > 0 && current.Value >= previous.Value {
			point.Value, point.Valid = (current.Value-previous.Value)*float64(per)/float64(dt), true
		}
		out = append(out, point)
	}
	unit := "per " + strconv.FormatFloat(per.Seconds(), 'f', -1, 64) + " s"
	if base := strings.TrimSpace(s.Unit); base != "" && base != "1" {
		unit = base + " " + unit
	}
	s.Points, s.Observation, s.Bucket, s.Unit, s.Per = out, rca.ObservationInterval, bucket, unit, per
	return s, true
}

// skippedMonitor is one source's points left out for one reason; pack is the
// source's, where the archive names it.
type skippedMonitor struct{ source, pack, reason string }

// skippedMonitors counts them.
type skippedMonitors map[skippedMonitor]int

func (m skippedMonitors) add(source, pack, reason string) {
	key := skippedMonitor{source: source, pack: pack, reason: reason}
	if _, seen := m[key]; !seen && len(m) >= maxRCASkippedSources {
		key = skippedMonitor{source: otherMonitorSources, reason: reason}
	}
	m[key]++
}

const (
	// maxRCASkippedSources bounds the sources counted apart, and
	// maxRCAListedSources those a limitation names.
	maxRCASkippedSources = 200
	maxRCAListedSources  = 10
	maxRCAActionNames    = 10000
	otherMonitorSources  = "other sources"
)

// detail names the sources whose points went unjudged, those with the most
// first.
func (skipped skippedMonitors) detail() string {
	keys := slices.SortedFunc(maps.Keys(skipped), func(a, b skippedMonitor) int {
		return cmp.Or(cmp.Compare(skipped[b], skipped[a]), cmp.Compare(a.source, b.source), cmp.Compare(a.pack, b.pack), cmp.Compare(a.reason, b.reason))
	})
	total := 0
	for _, n := range skipped {
		total += n
	}
	named := make([]string, 0, maxRCAListedSources+1)
	for _, key := range keys[:min(len(keys), maxRCAListedSources)] {
		source := printableSource(key.source)
		if key.pack != "" {
			source += " [" + printableSource(key.pack) + "]"
		}
		named = append(named, fmt.Sprintf("%s: %d (%s)", source, skipped[key], key.reason))
	}
	if more := len(keys) - maxRCAListedSources; more > 0 {
		named = append(named, fmt.Sprintf("%d more", more))
	}
	return fmt.Sprintf("%d monitor points were not judged: %s", total, strings.Join(named, "; "))
}

// printableSource bounds a source name, which a provider chose, and drops
// what would not print.
func printableSource(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, name))
	if runes := []rune(name); len(runes) > 64 {
		name = string(runes[:64]) + "…"
	}
	if name == "" {
		return "unnamed source"
	}
	return name
}

// monitorSeriesKey is a cheap key over every field a point's measurement
// identity encodes, except provider entity IDs, which a series accumulates as
// nodes — save a provider's own series discriminator (Prometheus's label-set
// hash), which separates series the allowed labels alone would merge. Points
// with equal keys have equal identities.
func monitorSeriesKey(point analysis.MetricPoint) string {
	m := point.Provider
	if m == nil {
		// A collector's point; no provider is unnamed.
		m = &analysis.ProviderMeasurement{}
	}
	parts := []string{point.ProjectID, point.Source, point.ScenarioID, point.Host, point.Service, point.MetricName, point.Population, point.MetricVersion, point.Kind, point.InputKind, point.Unit,
		m.Name, m.Backend, strconv.FormatBool(m.Synthetic), m.MetricID, strconv.Itoa(m.ResolutionSeconds), m.Statistic, strconv.FormatBool(m.QueryWindow),
		m.QueryID, m.DefinitionHash, m.BackendProfile, m.Mode, m.AnalysisStatistic, strconv.Itoa(m.EvaluationStepSeconds), m.EntityIDs[providerSeriesEntityKey],
		m.CatalogPath, m.WindowKind, strconv.FormatBool(m.Approximate), m.DerivedAggregation}
	for _, key := range slices.Sorted(maps.Keys(point.Dimensions)) {
		parts = append(parts, key+"="+point.Dimensions[key])
	}
	for _, step := range point.Derivation {
		parts = append(parts, fmt.Sprintf("%+v", step))
	}
	return strings.Join(parts, "\x00")
}

// providerSeriesEntityKey is the entity ID a provider uses to tell apart
// series whose allowed labels are equal (Prometheus: a hash of the full label
// set).
const providerSeriesEntityKey = "series"

// monitorSeriesTemplate builds the series a provider point belongs to. Its
// identity is the point's measurement series identity without entity IDs
// other than the provider's series discriminator,
// on the observation its provider declares (counters, and providers whose
// values accumulate, are cumulative); a point recorded without a project
// belongs to the run's. A point whose identity fields are incomplete keeps
// the archive.2 key and no identity.
func monitorSeriesTemplate(point analysis.MetricPoint, project, file string, metrics *rcaMetricSemantics) (rca.Series, bool) {
	m := point.Provider
	descriptor, known := monitorprovider.ByProviderName(m.Name)
	if !known {
		return rca.Series{}, false
	}
	observation := descriptor.Observation
	// A counter read at an instant still accumulates from its origin.
	if point.Kind == analysis.KindCounter || m.Statistic == "counter" {
		observation = rca.ObservationCumulative
	} else if m.WindowKind == "instant" {
		observation = rca.ObservationSnapshot
	}
	seconds := m.ResolutionSeconds
	if m.WindowKind == "instant" {
		seconds = 0
	}
	if (observation == rca.ObservationSnapshot || seconds <= 0) && m.EvaluationStepSeconds > 0 {
		seconds = m.EvaluationStepSeconds
	}
	measured := point
	provider := *m
	provider.EntityIDs = nil
	if series := m.EntityIDs[providerSeriesEntityKey]; series != "" {
		provider.EntityIDs = map[string]string{providerSeriesEntityKey: series}
	}
	measured.Provider = &provider
	digestOf, identity := measuredSeriesDigest(measured, project, analysis.SeriesObservation{Mode: observation, BucketNanos: int64(seconds) * int64(time.Second)},
		[]string{m.Name, point.Source, point.MetricName, m.QueryID, m.Statistic, point.Kind})
	semantics, role := metrics.provider(point)
	id := fmt.Sprintf("monitor/%s/%s/%s/%s", m.Name, point.Source, point.MetricName, digestOf[:12])
	return rca.Series{
		ID: id, Kind: rca.SeriesProvider, Unit: point.Unit, Observation: observation, Identity: identity,
		Bucket: time.Duration(seconds) * time.Second, ClockUncertainty: pointClockUncertainty(point), ClockUnmeasured: clockUnmeasured(point), Window: metrics.window(point),
		Evidence: rca.EvidenceRef{Kind: "monitor_series", Locator: file + "#" + id},
		Measures: semantics.Kind, Semantics: semantics, Role: role, Nodes: pointNodes(point),
		Measured: &rca.Measured{Source: point.Source, Metric: point.MetricName, Unit: point.Unit, Query: m.QueryID, Statistic: m.Statistic, Dimensions: maps.Clone(point.Dimensions)},
	}, true
}

// measuredSeriesDigest is what a series' ID ends in and its measurement
// identity. The ID is how a baseline run's series is paired with this one, so
// it leaves out the scenario the run was launched from: a copied scenario or an
// ad-hoc run measures the same series. The full identity stays on the series.
// Without a complete identity, the ID is of these legacy fields and the
// dimensions.
func measuredSeriesDigest(point analysis.MetricPoint, project string, grid analysis.SeriesObservation, legacy []string) (digest, identity string) {
	if strings.TrimSpace(point.ProjectID) == "" {
		point.ProjectID = project
	}
	full, err := analysis.MeasurementSeriesIdentityOfRecorded(point, grid)
	if err != nil {
		for _, key := range slices.Sorted(maps.Keys(point.Dimensions)) {
			legacy = append(legacy, key+"="+point.Dimensions[key])
		}
		sum := sha256.Sum256([]byte(strings.Join(legacy, "\x00")))
		return hex.EncodeToString(sum[:]), ""
	}
	point.ScenarioID = ""
	if comparison, err := analysis.MeasurementSeriesIdentityOfRecorded(point, grid); err == nil {
		return comparison.SHA256, full.SHA256
	}
	return full.SHA256, full.SHA256
}

// pointClockUncertainty is how far a point's time may be from the controller's:
// its clock uncertainty (WP2.2) and the offset measured, which its time keeps;
// zero when neither is recorded.
func pointClockUncertainty(point analysis.MetricPoint) time.Duration {
	if point.Timing == nil {
		return 0
	}
	off := 0.0
	if point.Timing.ClockUncertaintyMs != nil {
		off = max(0, *point.Timing.ClockUncertaintyMs)
	}
	if point.Timing.ClockOffsetMs != nil {
		off += math.Abs(*point.Timing.ClockOffsetMs)
	}
	return time.Duration(off * float64(time.Millisecond))
}

// clockUnmeasured reports whether a point says that nothing bounds how far its
// clock is off.
func clockUnmeasured(point analysis.MetricPoint) bool {
	return point.Timing != nil && point.Timing.OffsetStatus == analysis.OffsetUnknown && point.Timing.ClockUncertaintyMs == nil
}
