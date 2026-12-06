package api

import (
	"sort"

	"github.com/jasonczech/apexload/pkg/engine"
)

const (
	// Keep small archives exact so report values remain stable and easy to audit.
	// Larger archives move to a duration sketch: every percentile is within
	// 0.5% of the value at its rank, and its memory does not grow with the
	// number of transactions in the run.
	archiveExactQuantileLimit = 1_024

	// Percentiles behind release-gate verdicts (the report overview, the
	// transaction and request populations with their per-name tables, and
	// transaction SLA rules) stay exact for longer.
	archiveGateExactQuantileLimit = 20_000

	// One report's gate accumulators share a memory budget for the exact
	// samples they hold beyond the ordinary limit (8 bytes each). An accumulator
	// the budget cannot cover moves to the sketch at the ordinary limit, so
	// thousands of distinct transactions cost what they cost before.
	archiveGateQuantileBudgetBytes = 40 << 20
	archiveGateExactSampleBytes    = 8
)

// archiveQuantileBudget is the memory one report's gate accumulators share. A
// report is built by a single goroutine, so it needs no locking.
type archiveQuantileBudget struct {
	remainingBytes int64
}

func newArchiveQuantileBudget() *archiveQuantileBudget {
	return &archiveQuantileBudget{remainingBytes: archiveGateQuantileBudgetBytes}
}

// take reserves bytes and reports whether they fit. A nil budget is unlimited.
func (b *archiveQuantileBudget) take(bytes int64) bool {
	if b == nil {
		return true
	}
	if b.remainingBytes < bytes {
		return false
	}
	b.remainingBytes -= bytes
	return true
}

func (b *archiveQuantileBudget) release(bytes int64) {
	if b != nil {
		b.remainingBytes += bytes
	}
}

// Percentile quality on report rows, SLA rule results, load levels and live
// windows. A report percentile without one used every observation; a live one
// came from the merged duration sketch.
const (
	// percentileQualityApproximate: from the duration sketch, within 0.5% of
	// the value at its rank.
	percentileQualityApproximate = "approximate"
	// percentileQualityTDigest: merged from t-digests recorded before the
	// sketch, with no error bound.
	percentileQualityTDigest = "approximate_tdigest"
	// percentileQualityAveraged: the count-weighted mean of the sources'
	// percentiles, when a source sent no mergeable distribution.
	percentileQualityAveraged = "averaged"
)

// reportPercentileQuality names the quality of report percentiles merged from
// stored distributions of the given kind.
func reportPercentileQuality(kind engine.DurationDistributionKind) string {
	switch kind {
	case engine.DurationDistributionSketch:
		return percentileQualityApproximate
	case engine.DurationDistributionTDigest:
		return percentileQualityTDigest
	}
	return ""
}

// reportPercentileQualityDescription explains a percentile that is not exact,
// in the dashboard's words, or returns "" for an exact one.
func reportPercentileQualityDescription(quality string) string {
	switch quality {
	case percentileQualityApproximate:
		return "Approximate: from a duration sketch, within 0.5% of the value at its rank."
	case percentileQualityTDigest:
		return "Approximate: merged from t-digests recorded before duration sketches, with no error bound."
	case percentileQualityAveraged:
		return "Averaged: a source sent no mergeable distribution, so these percentiles average the sources' own."
	}
	return ""
}

// reportCSVPercentileQuality names a percentile's quality in a CSV cell,
// "exact" when it used every observation.
func reportCSVPercentileQuality(quality string) string {
	if quality == "" {
		return "exact"
	}
	return quality
}

// reportPercentileQualitySuffix marks a percentile that is not exact in report
// text.
func reportPercentileQualitySuffix(quality string) string {
	switch quality {
	case percentileQualityApproximate:
		return " (approximate)"
	case percentileQualityTDigest:
		return " (approximate, t-digest)"
	case percentileQualityAveraged:
		return " (averaged)"
	}
	return ""
}

type archiveQuantileAccumulator struct {
	exact  []float64
	sketch *engine.DurationSketch
	// gate marks a percentile that can decide a release gate.
	gate   bool
	budget *archiveQuantileBudget
	// exactLimit, when positive, replaces archiveExactQuantileLimit as the
	// number of samples kept exact before the sketch. Non-gate accumulators
	// that exist many times per report (time anatomy rows) keep fewer.
	exactLimit int
}

// newArchiveGateQuantileAccumulator returns an accumulator for a percentile
// that can decide a release gate.
func newArchiveGateQuantileAccumulator(budget *archiveQuantileBudget) *archiveQuantileAccumulator {
	return &archiveQuantileAccumulator{gate: true, budget: budget}
}

func (acc *archiveQuantileAccumulator) Add(value float64) {
	if acc == nil {
		return
	}
	if acc.sketch == nil {
		if acc.keepExact() {
			acc.exact = append(acc.exact, value)
			return
		}
		acc.promote()
	}
	acc.sketch.Add(value)
}

// keepExact reports whether the next sample still fits the exact list.
func (acc *archiveQuantileAccumulator) keepExact() bool {
	n := len(acc.exact)
	if n < acc.ordinaryExactLimit() {
		return true
	}
	return acc.gate && n < archiveGateExactQuantileLimit && acc.budget.take(archiveGateExactSampleBytes)
}

// ordinaryExactLimit is how many samples stay exact without the gate budget.
func (acc *archiveQuantileAccumulator) ordinaryExactLimit() int {
	if acc.exactLimit > 0 {
		return acc.exactLimit
	}
	return archiveExactQuantileLimit
}

// promote moves the exact samples into a sketch and returns a gate
// accumulator's extra exact samples to the budget.
func (acc *archiveQuantileAccumulator) promote() {
	if acc.gate {
		acc.budget.release(int64(max(len(acc.exact)-acc.ordinaryExactLimit(), 0)) * archiveGateExactSampleBytes)
	}
	acc.sketch = engine.NewDurationSketch()
	for _, sample := range acc.exact {
		acc.sketch.Add(sample)
	}
	acc.exact = nil
}

// merge adds every observation of other. Exact samples go through Add, so the
// result stays exact while it fits this accumulator's own limits; a sketch is
// merged bucket for bucket, as if its samples had been added here.
func (acc *archiveQuantileAccumulator) merge(other *archiveQuantileAccumulator) {
	if acc == nil || other == nil {
		return
	}
	if other.sketch == nil {
		for _, sample := range other.exact {
			acc.Add(sample)
		}
		return
	}
	if acc.sketch == nil {
		acc.promote()
	}
	acc.sketch.Merge(other.sketch)
}

// PercentileQuality is percentileQualityApproximate once the accumulator has
// moved to the sketch, and empty while its percentiles are exact.
func (acc *archiveQuantileAccumulator) PercentileQuality() string {
	if acc != nil && acc.sketch != nil {
		return percentileQualityApproximate
	}
	return ""
}

func (acc *archiveQuantileAccumulator) Count() int64 {
	if acc == nil {
		return 0
	}
	if acc.sketch != nil {
		return acc.sketch.Count()
	}
	return int64(len(acc.exact))
}

func (acc *archiveQuantileAccumulator) Quantile(q float64) float64 {
	if acc == nil {
		return 0
	}
	if acc.sketch != nil {
		return acc.sketch.Quantile(q)
	}
	if len(acc.exact) == 0 {
		return 0
	}
	sort.Float64s(acc.exact)
	return archiveAnalysisPercentile(acc.exact, q)
}
