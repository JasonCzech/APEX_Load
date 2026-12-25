package analysis

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/bits"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/monitorprovider"
)

// MetricSLAWindow returns the interval an SLA judges within a run's load
// window, applying its offsets exactly as monitor rules do.
func MetricSLAWindow(sla MetricSLA, start, end time.Time) (time.Time, time.Time, bool) {
	from := start.Add(time.Duration(sla.StartOffsetSeconds) * time.Second)
	until := end
	if sla.EndOffsetSeconds != nil {
		candidate := start.Add(time.Duration(*sla.EndOffsetSeconds) * time.Second)
		if candidate.Before(until) {
			until = candidate
		}
	}
	return from, until, !start.IsZero() && !end.IsZero() && until.After(from)
}

// MetricSLADimensionsMatch reports whether a series' dimensions satisfy an
// SLA's filter: every filter key must be present with the same value.
func MetricSLADimensionsMatch(filter, dimensions map[string]string) bool {
	for k, v := range filter {
		if got, ok := dimensions[k]; !ok || got != v {
			return false
		}
	}
	return true
}

// MetricSLASampleAccumulator folds timestamped samples of one series without
// retaining them: count, sum, extrema and which coverage buckets were seen.
type MetricSLASampleAccumulator struct {
	from, until time.Time
	bucket      time.Duration
	count       int
	sum         float64
	min, max    float64
	// covered is a bitset over coverage buckets counted from the window's
	// start (one bit each), so a long run costs bits, not map entries. A bit
	// records the bucket a sample really fell in; CoveragePct reads it against
	// the window's end, so a view with an earlier end (WithUntil) judges the
	// same marks.
	covered []uint64
	// rejectedKind is set when the series carries a measurement kind that is
	// not a level (a counter, histogram or summary), which an average,
	// minimum or maximum would misrepresent.
	rejectedKind string
}

// NewMetricSLASampleAccumulator accepts samples inside [from, until]. A sample
// marks the coverage bucket of bucketWidth that contains it.
func NewMetricSLASampleAccumulator(from, until time.Time, bucketWidth time.Duration) *MetricSLASampleAccumulator {
	if bucketWidth <= 0 {
		bucketWidth = 30 * time.Second
	}
	return &MetricSLASampleAccumulator{from: from, until: until, bucket: bucketWidth, min: math.Inf(1), max: math.Inf(-1)}
}

// Add records one sample; samples outside the window or non-finite are ignored.
func (a *MetricSLASampleAccumulator) Add(at time.Time, value float64) {
	if at.Before(a.from) || at.After(a.until) || math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	a.count++
	a.sum += value
	a.min = math.Min(a.min, value)
	a.max = math.Max(a.max, value)
	a.mark(at)
}

// mark sets the coverage bit of the bucket containing at.
func (a *MetricSLASampleAccumulator) mark(at time.Time) {
	index := int64(at.Sub(a.from) / a.bucket)
	if index < 0 {
		return
	}
	word, bit := index/64, uint64(1)<<(index%64)
	if word >= int64(len(a.covered)) {
		grown := make([]uint64, word+1, max(word+1, int64(2*len(a.covered))))
		copy(grown, a.covered)
		a.covered = grown
	}
	a.covered[word] |= bit
}

// coveredBuckets counts the marked buckets among the window's expected ones.
// A sample in the trailing remainder (which expectedBuckets folds into the
// last full bucket) counts for that last bucket.
func (a *MetricSLASampleAccumulator) coveredBuckets() int64 {
	expected := a.expectedBuckets()
	var n int64
	for word, bitsInWord := range a.covered {
		base := int64(word) * 64
		if base >= expected {
			break
		}
		if base+64 > expected {
			bitsInWord &= uint64(1)<<(expected-base) - 1
		}
		n += int64(bits.OnesCount64(bitsInWord))
	}
	marked := func(index int64) bool {
		word := index / 64
		return word < int64(len(a.covered)) && a.covered[word]&(uint64(1)<<(index%64)) != 0
	}
	if !marked(expected-1) && a.markedAtOrAfter(expected) {
		n++
	}
	return n
}

// markedAtOrAfter reports a mark in the window's trailing remainder: at an
// index from first on, inside the window.
func (a *MetricSLASampleAccumulator) markedAtOrAfter(first int64) bool {
	last := int64(a.until.Sub(a.from) / a.bucket)
	for index := first; index <= last; index++ {
		word := index / 64
		if word >= int64(len(a.covered)) {
			return false
		}
		if a.covered[word]&(uint64(1)<<(index%64)) != 0 {
			return true
		}
	}
	return false
}

// WithUntil returns a read-only view of the accumulator whose window ends at
// until, for judging a series on the evidence collected so far. It is valid
// only while no accepted sample is later than until; the view shares the
// accumulator's marks and must not be added to.
func (a *MetricSLASampleAccumulator) WithUntil(until time.Time) *MetricSLASampleAccumulator {
	view := *a
	view.until = until
	return &view
}

// AddPoint records a collector sample point. Only valid gauge or observation
// points (or points whose source declared no kind) are levels that can be
// judged; a counter, histogram or summary marks the whole series unjudgeable.
func (a *MetricSLASampleAccumulator) AddPoint(p MetricPoint) {
	switch p.Kind {
	case KindGauge, KindObservation, KindUnknown, "":
	default:
		if a.rejectedKind == "" {
			a.rejectedKind = p.Kind
		}
		return
	}
	if p.Value == nil || p.Quality != QualityValid {
		return
	}
	a.Add(p.TimestampUTC, *p.Value)
}

// AddAggregate records count samples known only by their summary: their
// mean, lowest and highest value (a reporting interval's summary of a
// device series). The samples count individually, so an average weighs
// each by its count; the bucket containing at is marked covered. A
// non-positive count, or a non-finite value, adds nothing.
func (a *MetricSLASampleAccumulator) AddAggregate(at time.Time, count int64, mean, low, high float64) {
	if count <= 0 || at.Before(a.from) || at.After(a.until) {
		return
	}
	for _, v := range []float64{mean, low, high} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return
		}
	}
	a.count += int(min(count, int64(math.MaxInt32)))
	a.sum += mean * float64(count)
	a.min = math.Min(a.min, low)
	a.max = math.Max(a.max, high)
	a.mark(at)
}

// MergeCoverage marks every bucket other marked. Both accumulators must
// share their window start and bucket width.
func (a *MetricSLASampleAccumulator) MergeCoverage(other *MetricSLASampleAccumulator) {
	if other == nil || !other.from.Equal(a.from) || other.bucket != a.bucket {
		return
	}
	if len(other.covered) > len(a.covered) {
		grown := make([]uint64, len(other.covered))
		copy(grown, a.covered)
		a.covered = grown
	}
	for i, word := range other.covered {
		a.covered[i] |= word
	}
}

// MarkCovered records that the series was observed in the bucket containing
// at without contributing a value (for example a failed latency probe).
func (a *MetricSLASampleAccumulator) MarkCovered(at time.Time) {
	if at.Before(a.from) || at.After(a.until) {
		return
	}
	a.mark(at)
}

// Samples is the number of samples accepted.
func (a *MetricSLASampleAccumulator) Samples() int { return a.count }

func (a *MetricSLASampleAccumulator) expectedBuckets() int64 {
	span := a.until.Sub(a.from)
	if span <= 0 {
		return 1
	}
	// A trailing remainder shorter than half a bucket is folded into the
	// last full bucket: a window that ends a few seconds after a sample must
	// not demand another one there. A longer remainder is a bucket of its own.
	n := int64(span / a.bucket)
	if span%a.bucket >= a.bucket/2 {
		n++
	}
	if n < 1 {
		n = 1
	}
	return n
}

// CoveragePct is the share of the window's buckets that contain a sample.
func (a *MetricSLASampleAccumulator) CoveragePct() float64 {
	return math.Min(100, 100*float64(a.coveredBuckets())/float64(a.expectedBuckets()))
}

// Statistic returns avg, min or max of the accepted samples.
func (a *MetricSLASampleAccumulator) Statistic(statistic string) (float64, bool) {
	if a.count == 0 {
		return 0, false
	}
	switch statistic {
	case MetricSLAStatisticAvg:
		return a.sum / float64(a.count), true
	case MetricSLAStatisticMin:
		return a.min, true
	case MetricSLAStatisticMax:
		return a.max, true
	}
	return 0, false
}

// JudgeMetricSLASamples judges one sample series against an SLA.
func JudgeMetricSLASamples(sla MetricSLA, acc *MetricSLASampleAccumulator) MetricSLASeriesResult {
	result := MetricSLASeriesResult{Status: MetricSLAStatusNotEvaluated, Samples: acc.Samples(), CoveragePct: acc.CoveragePct()}
	if acc.rejectedKind != "" {
		result.Message = acc.rejectedKind + " series are not levels and cannot be judged by average, minimum or maximum"
		return result
	}
	required := sla.MinCoveragePct
	if required == 0 {
		required = MetricSLADefaultMinCoveragePct(sla.Family)
	}
	if acc.Samples() == 0 {
		result.Message = "no samples in the SLA window"
		return result
	}
	if result.CoveragePct < required {
		result.Message = fmt.Sprintf("coverage %.1f%% is below the required %g%%", result.CoveragePct, required)
		return result
	}
	observed, ok := acc.Statistic(sla.Statistic)
	if !ok {
		result.Message = "unsupported statistic"
		return result
	}
	if math.IsNaN(observed) || math.IsInf(observed, 0) {
		// Finite samples can still overflow a sum; a non-finite statistic is
		// not a judgement (and could not be archived as JSON).
		result.Message = "the statistic is not a finite number"
		return result
	}
	result.Observed = &observed
	result.Status = metricSLACompareStatus(sla, observed)
	return result
}

func metricSLACompareStatus(sla MetricSLA, observed float64) string {
	if metricSLAMeets(sla.Comparator, observed, sla.Threshold) {
		return MetricSLAStatusPass
	}
	if sla.Severity == MetricSLASeverityWarning {
		return MetricSLAStatusWarning
	}
	return MetricSLAStatusFail
}

func metricSLAMeets(comparator string, v, threshold float64) bool {
	switch comparator {
	case "lt":
		return v < threshold
	case "lte":
		return v <= threshold
	case "gt":
		return v > threshold
	case "gte":
		return v >= threshold
	case "eq":
		return v == threshold
	case "neq":
		return v != threshold
	}
	return false
}

// MetricSLAProviderSeries is one provider series (points sharing a source,
// dimensions and provider identity) that matched an SLA.
type MetricSLAProviderSeries struct {
	SourceID   string
	Dimensions map[string]string
	Points     []MetricPoint
}

// MetricSLASeriesBudget bounds how many series one run may judge across all
// its SLAs. It is not safe for concurrent use.
type MetricSLASeriesBudget struct{ remaining int }

// NewMetricSLASeriesBudget allows MaxMetricSLASeriesPerRun series.
func NewMetricSLASeriesBudget() *MetricSLASeriesBudget {
	return &MetricSLASeriesBudget{remaining: MaxMetricSLASeriesPerRun}
}

// Take reserves n series and reports whether they fit; nothing is reserved
// when they do not.
func (b *MetricSLASeriesBudget) Take(n int) bool {
	if n < 0 || n > b.remaining {
		return false
	}
	b.remaining -= n
	return true
}

// MetricSLAOverBudgetResult is the result of an SLA whose series could not be
// judged because the run's series budget was spent.
func MetricSLAOverBudgetResult(sla ResolvedMetricSLA) MetricSLAResult {
	return MetricSLAResult{SLA: sla, Unit: sla.Unit, Status: MetricSLAStatusNotEvaluated,
		Message: fmt.Sprintf("the run's metric SLAs matched more than %d series in total; this SLA was not judged — narrow the SLAs with a source, pack or dimension filter", MaxMetricSLASeriesPerRun)}
}

// MetricSLATooManySeriesResult is the result of an SLA that matched more
// series than one SLA may judge.
func MetricSLATooManySeriesResult(sla ResolvedMetricSLA) MetricSLAResult {
	return MetricSLAResult{SLA: sla, Unit: sla.Unit, Status: MetricSLAStatusNotEvaluated,
		Message: fmt.Sprintf("more than %d series matched; at most %d can be judged for one SLA — narrow it with a source, pack or dimension filter", MaxMetricSLASeriesPerSLA, MaxMetricSLASeriesPerSLA)}
}

// MetricSLAProviderPointJudgeable reports whether a provider point is of a
// kind an average, minimum or maximum can ever be judged from. A Prometheus
// terminal query-window value, a synthetic point and a percentile bucket are
// not: the monitor rule evaluator skips them whatever the window, so a series
// made only of them would stay "not evaluated" and hold back an SLA whose
// real series were judged. They are evidence for provider-pinned rules only.
func MetricSLAProviderPointJudgeable(p MetricPoint) bool {
	meta := p.Provider
	if meta == nil {
		return false
	}
	if meta.Name == "prometheus" {
		return meta.Mode == "evaluation_point"
	}
	if meta.Synthetic || meta.Statistic == "p95" || meta.Statistic == "p99" {
		return false
	}
	return !isElasticProvider(meta) || meta.Statistic != "p50" && meta.Statistic != "p90" && !meta.Approximate
}

// GroupMetricSLAProviderSeries splits provider points that match an SLA into
// series so that each can be judged by EvaluateMonitorRule, which requires
// one consistent series. Points without provider metadata, and points of a
// kind that can never be judged (MetricSLAProviderPointJudgeable), are ignored.
// packOf maps a point's source id to its monitor pack, so an SLA's pack filter
// applies; with a pack filter and no packOf nothing matches. Grouping stops
// early and reports overflow once more than MaxMetricSLASeriesPerSLA series
// are found, so the caller can report the SLA without judging any of them.
func GroupMetricSLAProviderSeries(sla MetricSLA, points []MetricPoint, packOf func(sourceID string) string) ([]MetricSLAProviderSeries, bool) {
	index := map[string]int{}
	var groups []MetricSLAProviderSeries
	for _, p := range points {
		if !MetricSLAProviderPointJudgeable(p) || p.MetricName != sla.Metric || p.Unit != sla.Unit || sla.SourceID != "" && p.Source != sla.SourceID || !MetricSLADimensionsMatch(sla.Dimensions, p.Dimensions) {
			continue
		}
		if sla.Pack != "" && (packOf == nil || packOf(p.Source) != sla.Pack) {
			continue
		}
		identity, _ := json.Marshal(providerIdentityOf(p.Provider)) // unambiguous, unlike %v
		key := fmt.Sprintf("%d:%s%s%s", len(p.Source), p.Source, sortedDimensionKey(p.Dimensions), identity)
		if p.Provider.Name == monitorprovider.ProviderPrometheus {
			key += "\x00" + p.Provider.QueryID + "\x00" + p.Provider.EntityIDs["series"]
		}
		i, ok := index[key]
		if !ok {
			if len(groups) >= MaxMetricSLASeriesPerSLA {
				return groups, true
			}
			i = len(groups)
			index[key] = i
			groups = append(groups, MetricSLAProviderSeries{SourceID: p.Source, Dimensions: maps.Clone(p.Dimensions)})
		}
		groups[i].Points = append(groups[i].Points, p)
	}
	return groups, false
}

func sortedDimensionKey(dimensions map[string]string) string {
	keys := make([]string, 0, len(dimensions))
	for k := range dimensions {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// Length-prefixed parts: label text may contain any separator.
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%d:%s%d:%s", len(k), k, len(dimensions[k]), dimensions[k])
	}
	return b.String()
}

// JudgeMetricSLAProviderSeries judges one provider series with the existing
// monitor rule evaluator, so settle, eligibility and coverage rules are shared.
func JudgeMetricSLAProviderSeries(sla MetricSLA, series MetricSLAProviderSeries, start, end time.Time) MetricSLASeriesResult {
	if sla.Unit == "" {
		// Provider measurements always carry a unit; an empty-unit SLA can only
		// describe collector sample series.
		return MetricSLASeriesResult{SourceID: series.SourceID, Dimensions: maps.Clone(series.Dimensions), Status: MetricSLAStatusNotEvaluated, Message: "provider series are judged only by an SLA that names their unit"}
	}
	rule := MonitorRule{
		SourceID: series.SourceID, Metric: sla.Metric, Unit: sla.Unit, Statistic: sla.Statistic,
		Comparator: sla.Comparator, Threshold: sla.Threshold, Severity: sla.Severity,
		MinCoveragePct: sla.MinCoveragePct, StartOffsetSeconds: sla.StartOffsetSeconds,
	}
	if sla.EndOffsetSeconds != nil {
		end := *sla.EndOffsetSeconds
		rule.EndOffsetSeconds = &end
	}
	if len(series.Dimensions) > 0 {
		rule.Dimensions = maps.Clone(series.Dimensions)
	}
	if len(series.Points) > 0 && series.Points[0].Provider != nil && series.Points[0].Provider.Name == monitorprovider.ProviderPrometheus {
		rule.QueryID = series.Points[0].Provider.QueryID
	}
	evaluated := EvaluateMonitorRule(rule, series.Points, start, end)
	if evaluated.Observed != nil && (math.IsNaN(*evaluated.Observed) || math.IsInf(*evaluated.Observed, 0)) {
		evaluated.Status, evaluated.Observed, evaluated.Message = "not_evaluated", nil, "the statistic is not a finite number"
	}
	result := MetricSLASeriesResult{SourceID: series.SourceID, Dimensions: maps.Clone(series.Dimensions), Status: evaluated.Status, Observed: evaluated.Observed, CoveragePct: evaluated.CoveragePct, Samples: evaluated.EligibleBuckets}
	switch evaluated.Status {
	case "pass", "fail", "warning":
	default:
		result.Status = MetricSLAStatusNotEvaluated
		result.Message = evaluated.Message
	}
	return result
}

// FoldMetricSLAResult combines series results into one SLA result. Status
// precedence is fail > warning > not_evaluated > pass; observed is the worst
// judged value for the comparator; at most MaxMetricSLAReportedSeries series
// are kept, worst first. emptyStatus and emptyMessage apply when no series
// matched (the caller decides between not_applicable and not_evaluated).
func FoldMetricSLAResult(sla ResolvedMetricSLA, series []MetricSLASeriesResult, emptyStatus, emptyMessage string) MetricSLAResult {
	result := MetricSLAResult{SLA: sla, Unit: sla.Unit}
	if len(series) == 0 {
		result.Status, result.Message = emptyStatus, emptyMessage
		return result
	}
	if len(series) > MaxMetricSLASeriesPerSLA {
		result.Status = MetricSLAStatusNotEvaluated
		result.Message = fmt.Sprintf("%d series matched; at most %d can be judged for one SLA — narrow it with a source, pack or dimension filter", len(series), MaxMetricSLASeriesPerSLA)
		return result
	}
	rank := map[string]int{MetricSLAStatusFail: 0, MetricSLAStatusWarning: 1, MetricSLAStatusNotEvaluated: 2, MetricSLAStatusPass: 3}
	// An unknown status sorts with "not evaluated", never ahead of a breach.
	seriesRank := func(status string) int {
		if r, ok := rank[status]; ok {
			return r
		}
		return rank[MetricSLAStatusNotEvaluated]
	}
	best := 4
	coverage := math.Inf(1)
	for _, s := range series {
		if r := seriesRank(s.Status); r < best {
			best = r
		}
		switch s.Status {
		case MetricSLAStatusFail, MetricSLAStatusWarning:
			result.SeriesBreached++
			result.SeriesEvaluated++
		case MetricSLAStatusPass:
			result.SeriesEvaluated++
		default:
			result.SeriesNotEvaluated++
		}
		coverage = math.Min(coverage, s.CoveragePct)
		judged := s.Status == MetricSLAStatusPass || s.Status == MetricSLAStatusFail || s.Status == MetricSLAStatusWarning
		if s.Observed != nil && judged && (result.Observed == nil || metricSLAWorse(sla.Comparator, sla.Threshold, *s.Observed, *result.Observed)) {
			v := *s.Observed
			result.Observed = &v
		}
	}
	result.CoveragePct = coverage
	result.Status = MetricSLAStatusNotEvaluated
	for status, r := range rank {
		if r == best {
			result.Status = status
		}
	}
	sorted := append([]MetricSLASeriesResult(nil), series...)
	sort.SliceStable(sorted, func(i, j int) bool {
		ri, rj := seriesRank(sorted[i].Status), seriesRank(sorted[j].Status)
		if ri != rj {
			return ri < rj
		}
		if sorted[i].Observed != nil && sorted[j].Observed != nil {
			return metricSLAWorse(sla.Comparator, sla.Threshold, *sorted[i].Observed, *sorted[j].Observed)
		}
		return sorted[i].Observed != nil && sorted[j].Observed == nil
	})
	if len(sorted) > MaxMetricSLAReportedSeries {
		sorted = sorted[:MaxMetricSLAReportedSeries]
		result.SeriesTruncated = true
	}
	result.Series = sorted
	switch result.Status {
	case MetricSLAStatusFail, MetricSLAStatusWarning:
		result.Message = fmt.Sprintf("%d of %d series breached the limit", result.SeriesBreached, len(series))
	case MetricSLAStatusNotEvaluated:
		result.Message = fmt.Sprintf("%d of %d series had too little evidence to judge", result.SeriesNotEvaluated, len(series))
	default:
		result.Message = fmt.Sprintf("all %d series met the limit", len(series))
	}
	return result
}

// metricSLAWorse reports whether a is further on the wrong side of the limit
// than b: highest for lt/lte, lowest for gt/gte, farthest from the limit for
// eq and nearest to it for neq.
func metricSLAWorse(comparator string, threshold, a, b float64) bool {
	switch comparator {
	case "lt", "lte":
		return a > b
	case "gt", "gte":
		return a < b
	case "eq":
		return math.Abs(a-threshold) > math.Abs(b-threshold)
	case "neq":
		return math.Abs(a-threshold) < math.Abs(b-threshold)
	}
	return false
}
