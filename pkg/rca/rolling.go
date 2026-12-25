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
			ref := o.reference(used, at)
			at.Points, at.Records = nil, nil
			out.series[s.ID] = append(out.series[s.ID], levelReference{load: levels[group[0]], reference: ref, of: at})
		}
	}
	return out
}

// at is the run's reference for a series at a load, false when the run held
// none, or measured it on buckets or in terms that do not compare.
func (h RunHistory) at(s Series, load LoadLevel, tolerance float64) (reference, bool) {
	for _, r := range h.series[s.ID] {
		if sameLoad(load, r.load, tolerance) && r.of.Contract == s.Contract && r.of.Per == s.Per && r.of.Unit == s.Unit && max(s.Bucket, r.of.Bucket)*10 <= min(s.Bucket, r.of.Bucket)*11 {
			return r.reference, true
		}
	}
	return reference{}, false
}

// rolling is a reference over several runs: the middle of their usual values,
// and as spread both that within a run and that between them. It is the first
// alone, and 0 runs, when there are too few.
func (o *detectOutput) rolling(refs []reference) (reference, int) {
	if len(refs) < RollingMinRuns {
		return refs[0], 0
	}
	centres, within, unstepped := make([]float64, len(refs)), make([]float64, len(refs)), make([]float64, len(refs))
	out := refs[0]
	for i, r := range refs {
		centres[i], within[i], unstepped[i] = r.median, r.scale, r.unstepped
		out.noise = math.Max(out.noise, r.noise)
		out.empties = max(out.empties, r.empties)
	}
	sort.Float64s(centres)
	sort.Float64s(within)
	sort.Float64s(unstepped)
	out.median = medianSorted(centres)
	between := make([]float64, len(refs))
	for i, c := range centres {
		between[i] = math.Abs(c - out.median)
	}
	sort.Float64s(between)
	out.scale = math.Hypot(medianSorted(within), o.params.MADScale*medianSorted(between))
	out.unstepped = math.Hypot(medianSorted(unstepped), o.params.MADScale*medianSorted(between))
	out.spread = math.Min(out.spread, out.scale)
	return out, len(refs)
}
