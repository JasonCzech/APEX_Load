package rca

import (
	"math"
	"sort"
	"strings"
)

// RunHistory is what one earlier run of a rolling baseline had: the usual
// value and spread of each symptom series at each load. The points behind them
// are not kept.
type RunHistory struct {
	TestID string
	series map[string][]levelReference
}

type levelReference struct {
	load LoadLevel
	reference
	// of is the series without its points, on the buckets it had there.
	of Series
}

// SummarizeRun reads a run's symptom series for a rolling baseline.
func SummarizeRun(testID string, levels []LoadLevel, series []Series, params DetectParams) RunHistory {
	out := RunHistory{TestID: testID, series: map[string][]levelReference{}}
	o := &detectOutput{params: params}
	levels = sortedLevels(levels)
	comparable, _ := comparableSeries(series)
	for _, s := range comparable {
		if s.role() != RoleSymptom || s.eventRule() != "" || s.Kind == SeriesBrowserDocument || strings.HasPrefix(s.ID, SeriesJointPrefix) {
			continue
		}
		spans := segments(s, levels)
		for _, group := range levelGroups(levels, params.LevelTolerance) {
			at := s.over(levels[group[0]])
			var used []SeriesPoint
			for _, i := range group {
				for _, p := range spans[i] {
					if usableForSeries(at, p) {
						used = append(used, p)
					}
				}
			}
			if len(used) < params.minBaseline(at) {
				continue
			}
			// As the baseline run's own is taken, or their scales would not be of one kind.
			ref := o.reference(used[:o.beforeChange(used, at)], at)
			at.Points, at.Records = nil, nil
			out.series[s.ID] = append(out.series[s.ID], levelReference{load: levels[group[0]], reference: ref, of: at})
		}
	}
	return out
}

// at is the run's reference for a series at a load, false when the run held
// none, or measured it on buckets or in terms that do not compare.
func (h RunHistory) at(s Series, load LoadLevel, tolerance float64) (reference, bool) {
	r, ok, _ := h.find(s, load, tolerance)
	return r, ok
}

// find is at, and whether only the width of its buckets sets the run apart.
func (h RunHistory) find(s Series, load LoadLevel, tolerance float64) (found reference, ok, otherWidth bool) {
	for _, r := range h.series[s.ID] {
		if !sameLoad(load, r.load, tolerance) || r.of.Contract != s.Contract || r.of.Per != s.Per || r.of.Unit != s.Unit {
			continue
		}
		if max(s.Bucket, r.of.Bucket)*10 <= min(s.Bucket, r.of.Bucket)*11 {
			return r.reference, true, false
		}
		otherWidth = true
	}
	return reference{}, false, otherWidth
}

// RunApartSDs is how many standard deviations of the runs' usual values a value
// of another run may lie from their middle and say nothing. Nor does one no
// farther from it than two of the runs were.
const RunApartSDs = 2.0

// rolling is a reference over several runs: the middle of their usual values,
// the spread within a run, and apart how far from that middle runs lie anyway. A
// run's place among the others is one draw, however many buckets it has, so it is
// no spread of theirs. It is the first alone, and 0 runs, when there are too few.
func (o *detectOutput) rolling(refs []reference) (reference, int) {
	if len(refs) < RollingMinRuns {
		return refs[0], 0
	}
	centres, within := make([]float64, len(refs)), make([]float64, len(refs))
	out := refs[0]
	for i, r := range refs {
		centres[i], within[i] = r.median, r.scale
		out.noise = math.Max(out.noise, r.noise)
	}
	sort.Float64s(centres)
	sort.Float64s(within)
	out.median = medianSorted(centres)
	between := make([]float64, len(refs))
	for i, c := range centres {
		between[i] = math.Abs(c - out.median)
	}
	sort.Float64s(between)
	// Two runs far from the others say that runs do that; one may be the odd one.
	out.scale, out.apart = medianSorted(within), math.Max(RunApartSDs*o.params.MADScale*medianSorted(between), between[len(between)-2])
	out.spread = math.Min(out.spread, out.scale)
	return out, len(refs)
}
