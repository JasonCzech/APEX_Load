package rca

import (
	"fmt"
	"math"
	"strings"
)

// Percentile limitations: windows with too few results for a percentile, and
// transactions whose percentiles or shape are not known.
const (
	LimitationThinBuckets            = "thin_buckets_skipped"
	LimitationPercentilesUnavailable = "percentiles_unavailable"
)

// The least results a window needs for each percentile: fewer say nothing of
// it, only of the largest of them.
const (
	P50MinSamples = 5
	P95MinSamples = 20
	P99MinSamples = 100
	// ThinSeriesShare is the share of a p95's windows with too few results from
	// which it is kept as it is, and its confidence limited, as gaps would
	// leave nothing to judge.
	ThinSeriesShare = 0.5
	// MaxPercentileTransactions are the transactions (or actions, in a run that
	// authored none) whose distributions are counted, the busiest first.
	MaxPercentileTransactions = 200
	// PercentileMinRowShare is the least share of a transaction's results that
	// must be in the archive's rows for its distributions to come from them.
	PercentileMinRowShare = 0.9
)

// Bounds on a shift's shape.
const (
	// A shift moved everyone when the median rose by ShapeWholeShare of what
	// the p95 did, and only the tail when it moved less than ShapeStillRatio.
	ShapeWholeShare = 0.5
	ShapeStillRatio = 0.1
	// Two modes are ShapeModeRatio apart, each with ShapeModeShare of the
	// results and at least ShapeModeMinSamples of them, with a valley between
	// at most ShapeValleyShare as high as the lower one.
	ShapeModeRatio      = 2
	ShapeModeShare      = 0.1
	ShapeModeMinSamples = 10
	ShapeValleyShare    = 0.5
	// shapeBinRatio is the width of the bins modes are looked for on, and
	// shapeValleySigmas how many standard deviations of their counts a valley
	// must be below both modes by.
	shapeBinRatio     = 1.15
	shapeValleySigmas = 2
)

// Shapes of a latency change.
const (
	// ShapeWhole: typical results moved with the slow ones.
	ShapeWhole = "whole"
	// ShapeTail: only the slow ones moved.
	ShapeTail = "tail"
	// ShapeBimodal: the results split into a fast and a slow group that were
	// not apart before.
	ShapeBimodal = "bimodal"
	// ShapeUndetermined: neither, or too few results to say.
	ShapeUndetermined = "undetermined"
)

// Shape says which part of a transaction's results a latency change moved. It
// describes the change and ranks nothing.
type Shape struct {
	Kind string `json:"kind"`
	// The relative change of each percentile between the baseline and the
	// anomaly's window, taken from all results of each together (0.5 is half
	// as long again); absent when either held too few for it.
	P50Change *float64 `json:"p50_change,omitempty"`
	P95Change *float64 `json:"p95_change,omitempty"`
	P99Change *float64 `json:"p99_change,omitempty"`
	// Samples are the results in the anomaly's window.
	Samples int `json:"samples"`
}

// DistributionBin counts results of about one value.
type DistributionBin struct {
	Value float64
	Count int
}

// Distribution is a set of results, in order of value.
type Distribution []DistributionBin

func (d Distribution) total() int {
	n := 0
	for _, b := range d {
		n += b.Count
	}
	return n
}

// quantile interpolates between the two values around rank q*(n-1).
func (d Distribution) quantile(q float64) float64 {
	n := d.total()
	if n == 0 {
		return 0
	}
	at := func(rank int) float64 {
		seen := 0
		for _, b := range d {
			if seen += b.Count; seen > rank {
				return b.Value
			}
		}
		return d[len(d)-1].Value
	}
	rank := q * float64(n-1)
	lower := int(rank)
	low, high := at(lower), at(min(lower+1, n-1))
	return low + (rank-float64(lower))*(high-low)
}

// bimodal reports whether the results fall into two groups with a valley
// between them. Values are counted on a logarithmic scale, on which one wide
// group stays one.
func (d Distribution) bimodal() bool {
	total := d.total()
	least := max(ShapeModeShare*float64(total), ShapeModeMinSamples)
	if float64(total) < 2*least {
		return false
	}
	bin := func(v float64) int { return int(math.Floor(math.Log(math.Max(v, 0.01)) / math.Log(shapeBinRatio))) }
	low, high := bin(d[0].Value), bin(d[len(d)-1].Value)
	counts := make([]float64, high-low+3)
	for _, b := range d {
		counts[bin(b.Value)-low+1] += float64(b.Count)
	}
	smooth := make([]float64, len(counts))
	for i := range counts {
		smooth[i] = counts[i] / 2
		if i > 0 {
			smooth[i] += counts[i-1] / 4
		}
		if i+1 < len(counts) {
			smooth[i] += counts[i+1] / 4
		}
	}
	// after[i] is the highest bin from i on.
	after := make([]int, len(smooth))
	for i := len(smooth) - 1; i >= 0; i-- {
		after[i] = i
		if i+1 < len(smooth) && smooth[after[i+1]] > smooth[i] {
			after[i] = after[i+1]
		}
	}
	apart := math.Log(ShapeModeRatio) / math.Log(shapeBinRatio)
	fast, below := 0, counts[0]
	for i := 1; i+1 < len(smooth); i++ {
		if smooth[i-1] > smooth[fast] {
			fast = i - 1
		}
		slow := after[i+1]
		below += counts[i]
		// The valley's own results are of either group.
		left, right := below-counts[i]/2, float64(total)-below+counts[i]/2
		lesser := math.Min(smooth[fast], smooth[slow])
		if left >= least && right >= least && float64(slow-fast) >= apart-0.5 && smooth[i] <= ShapeValleyShare*lesser &&
			lesser-smooth[i] >= shapeValleySigmas*math.Sqrt(lesser+smooth[i]) {
			return true
		}
	}
	return false
}

// PercentileEvidence is the latency of a run's transactions (its actions when
// it authored none) per window.
type PercentileEvidence struct {
	Windows []StepWindow
	Series  []PercentileSeries
}

// PercentileSeries is one transaction or action, by its series prefix. Merged
// is the distribution of its results in the marked windows.
type PercentileSeries struct {
	ID     string
	Merged func(in []bool) Distribution
}

func (e *PercentileEvidence) byID() map[string]*PercentileSeries {
	out := map[string]*PercentileSeries{}
	if e != nil {
		for i := range e.Series {
			out[e.Series[i].ID] = &e.Series[i]
		}
	}
	return out
}

// shapeOf says what part of the results moved between two sets of them.
func shapeOf(before, after Distribution, params DetectParams) *Shape {
	out := &Shape{Kind: ShapeUndetermined, Samples: after.total()}
	least := min(before.total(), out.Samples)
	// passed says a percentile moved by more than detection's floor.
	change := func(q float64, need int) (relative *float64, passed bool) {
		if least < need {
			return nil, false
		}
		was, is := before.quantile(q), after.quantile(q)
		if was <= 0 {
			return nil, false
		}
		moved := (is - was) / was
		return &moved, math.Abs(is-was) >= math.Max(params.RelativeFloor*was, params.LatencyFloorMs)
	}
	var typicalMoved, tailMoved, furtherMoved bool
	out.P50Change, typicalMoved = change(.5, P50MinSamples)
	out.P95Change, tailMoved = change(.95, P95MinSamples)
	out.P99Change, furtherMoved = change(.99, P99MinSamples)
	if out.P50Change == nil || out.P95Change == nil {
		return out
	}
	p50, p95 := *out.P50Change, *out.P95Change
	switch {
	case after.bimodal() && !before.bimodal():
		out.Kind = ShapeBimodal
	case typicalMoved && tailMoved && p50*p95 > 0 && math.Abs(p50) >= ShapeWholeShare*math.Abs(p95):
		out.Kind = ShapeWhole
	case math.Abs(p50) < ShapeStillRatio && (tailMoved || furtherMoved):
		out.Kind = ShapeTail
	}
	return out
}

// describeShapes says of each p95 change which part of the results moved,
// comparing its window with the buckets detection used as its baseline.
func describeShapes(anomalies []Anomaly, references map[string][]timeSpan, run, baseline *PercentileEvidence, params DetectParams, budgeter *Budgeter) []Limitation {
	if run == nil || len(run.Series) == 0 {
		return nil
	}
	current, earlier := run.byID(), baseline.byID()
	unknown := map[string]bool{}
	for i := range anomalies {
		a := &anomalies[i]
		key, latency, ok := explainedSeries(a.Series)
		if !ok || !latency || a.Role == RoleDetail {
			continue
		}
		if budgeter.Exhausted() {
			return []Limitation{{Code: LimitationStageSkipped, Detail: "shift shapes: the analysis budget ran out first"}}
		}
		before, windows := current[key], run.Windows
		if a.Scope == ScopeLoad {
			before, windows = earlier[key], nil
			if baseline != nil {
				windows = baseline.Windows
			}
		}
		after := current[key]
		if after == nil || before == nil {
			unknown[key] = true
			continue
		}
		then, now := before.Merged(windowsWithin(windows, references[a.ID])), after.Merged(windowsWithin(run.Windows, []timeSpan{{a.Onset, a.End}}))
		if len(then) == 0 || len(now) == 0 {
			unknown[key] = true
			continue
		}
		a.Shape = shapeOf(then, now, params)
	}
	if len(unknown) > 0 {
		return []Limitation{{Code: LimitationPercentilesUnavailable, Detail: fmt.Sprintf("whether everyone or only the slowest were affected is not known for %d transactions whose latency changed: the archive's rows do not hold their results", len(unknown))}}
	}
	return nil
}

// GapThinWindows makes gaps of a p95 series' windows that hold too few results
// for one, and says how many. A stretch of more than a gap detection reads
// across is kept: what slows a transaction also makes it complete less often,
// so the slowdown itself would be the gap. When ThinSeriesShare of the windows
// are thin, all are kept and the series is marked Thin.
func GapThinWindows(s *Series, levels []LoadLevel) int {
	thin := func(p SeriesPoint) bool { return p.Valid && p.Count > 0 && p.Count < P95MinSamples }
	counted, few := 0, 0
	for i, p := range s.Points {
		if !p.Valid || p.Count <= 0 || len(levels) > 0 && !insideLevel(*s, s.Points[i], levels) {
			continue
		}
		counted++
		if thin(p) {
			few++
		}
	}
	if counted > 0 && float64(few) > ThinSeriesShare*float64(counted) {
		s.Thin = true
		return 0
	}
	gaps, start := 0, -1
	for i := 0; i <= len(s.Points); i++ {
		if i < len(s.Points) && (thin(s.Points[i]) || !s.Points[i].Valid) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 && i-start <= DefaultDetectParams.MaxGapBuckets {
			for j := start; j < i; j++ {
				if s.Points[j].Valid {
					s.Points[j].Valid = false
					gaps++
				}
			}
		}
		start = -1
	}
	return gaps
}

func insideLevel(s Series, p SeriesPoint, levels []LoadLevel) bool {
	for _, l := range levels {
		if !p.At.Before(l.Start) && s.over(l).within(p, l) {
			return true
		}
	}
	return false
}

// thinReason limits the confidence of what explains a symptom whose percentile
// rests on few results.
func thinReason(s Series) string {
	return fmt.Sprintf("most windows of %s held fewer than %d results, too few for a p95, so its onset is less certain", strings.TrimSpace(s.ID), P95MinSamples)
}

// countWeight scales what one bucket adds to the CUSUM by how many results it
// rests on against the baseline's typical bucket, so that a few of them
// cannot raise what many would not.
func countWeight(ref reference, p SeriesPoint) float64 {
	if ref.count <= 0 || p.Count <= 0 {
		return 1
	}
	return math.Min(1, math.Sqrt(float64(p.Count)/ref.count))
}
