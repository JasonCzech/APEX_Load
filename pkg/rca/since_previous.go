package rca

import (
	"slices"
	"time"
)

// What is known of a series between two changes of it (Anomaly.SincePrevious).
const (
	// SincePreviousQuiet: it was judged in between, against what the earlier change
	// was measured against, and nothing was found, so the earlier one was over.
	SincePreviousQuiet = "quiet"
	// SincePreviousNotJudged: no time in between was judged for long enough to show
	// it. A ramp, a pause and the time a load level takes to settle never are.
	SincePreviousNotJudged = "not_judged"
	// SincePreviousNotComparable: the two were measured against different baselines,
	// the beginnings of two loads, and the later one's may have been changed already.
	SincePreviousNotComparable = "not_comparable"
)

// SameChange reports whether two changes are of one series and scope and went the
// same way.
func SameChange(x, y Anomaly) bool {
	return x.Series == y.Series && x.Scope == y.Scope && (x.Effect < 0) == (y.Effect < 0)
}

// sincePrevious states, on every change that began after an earlier one like it had
// ended, what is known of the time between them. The spans it reads are the series'
// own: what another series lacked says nothing of it.
func (j JudgedSeries) sincePrevious(anomalies []Anomaly, series map[string]Series, levels []LoadLevel, p DetectParams) {
	type key struct {
		series, scope string
		fell          bool
	}
	of := map[key][]*Anomaly{}
	for i := range anomalies {
		if x := &anomalies[i]; !x.Onset.IsZero() && !x.End.IsZero() {
			k := key{x.Series, x.Scope, x.Effect < 0}
			of[k] = append(of[k], x)
		}
	}
	for k, changes := range of {
		slices.SortStableFunc(changes, func(x, y *Anomaly) int { return x.Onset.Compare(y.Onset) })
		last := changes[0]
		for _, x := range changes[1:] {
			if x.Onset.After(last.End) {
				x.SincePrevious = j.between(*last, *x, series[k.series], levels, p)
			}
			if !x.End.Before(last.End) {
				last = x
			}
		}
	}
}

// between is what is known of the time from the end of one change to the onset of the
// next one like it.
func (j JudgedSeries) between(before, x Anomaly, s Series, levels []LoadLevel, p DetectParams) string {
	if before.Recovered {
		return SincePreviousQuiet
	}
	alike := func(int) bool { return true }
	if x.Scope == ScopeTime && s.eventRule() != EventsRare {
		// Each load is compared with its own beginning.
		groups := s.referenceGroups(levels, p.LevelTolerance)
		group := slices.IndexFunc(groups, func(group []int) bool {
			return slices.ContainsFunc(group, func(i int) bool {
				return !before.Onset.Before(levels[i].Start) && before.Onset.Before(levels[i].End)
			})
		})
		alike = func(i int) bool { return group >= 0 && slices.Contains(groups[group], i) }
	}
	until, comparable := x.Onset.Add(-x.OnsetUncertainty), false
	for i, l := range s.eventLevels(levels) {
		if !alike(i) {
			continue
		}
		comparable = comparable || !x.Onset.Before(l.Start) && x.Onset.Before(l.End)
		enough := max(before.resolves, x.resolves, time.Duration(p.RecoveryBuckets)*s.over(levels[i]).Bucket)
		// What was judged of single buckets does not show that a pattern was gone.
		if before.Pattern == "" && j.quietTime(x.Scope, x.Series, latest(before.End, l.Start), earliest(until, l.End)) >= enough {
			return SincePreviousQuiet
		}
	}
	if !comparable {
		return SincePreviousNotComparable
	}
	return SincePreviousNotJudged
}

// quietTime is how much of [from, to] a series was judged in, less what was found
// there and left out.
func (j JudgedSeries) quietTime(scope, series string, from, to time.Time) time.Duration {
	overlap := func(a, b timeSpan) (timeSpan, bool) {
		both := timeSpan{latest(a.from, b.from), earliest(a.to, b.to)}
		return both, both.to.After(both.from)
	}
	var quiet time.Duration
	for _, span := range j.spans[scope][series] {
		judged, ok := overlap(span, timeSpan{from, to})
		if !ok {
			continue
		}
		left := judged.to.Sub(judged.from)
		for _, cut := range j.cut[series] {
			if lost, ok := overlap(judged, cut); ok {
				left -= lost.to.Sub(lost.from)
			}
		}
		quiet += max(left, 0)
	}
	return quiet
}
