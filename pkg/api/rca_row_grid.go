package api

import (
	"math"
	"slices"
	"sort"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// rowWindow is a stretch of the run rows are counted in: one archived
// interval, or several consecutive ones. seconds is the time the intervals
// cover, without a pause between them.
type rowWindow struct {
	start, end time.Time
	seconds    float64
}

// rcaRowWindows places archived rows in the run's interval windows, on the
// clock its transaction series use. A row's timestamp is its start. Live
// interval distributions count a result when it completes, so beside them a
// row belongs to the window it ended in; distributions rebuilt from rows
// count it where it started. Mixing the two would put a long request's
// dependency evidence ahead of the symptom it is part of.
//
// Archives sample about once a second. A collector over its memory bound
// widens its windows (widen) before it gives anything up.
type rcaRowWindows struct {
	native     []intervalWindow
	completion bool
	// base is the native window's typical width and width the current one.
	base, width time.Duration
	windows     []rowWindow
	// levels are the run's steady load levels, in time order.
	levels []rca.LoadLevel
	// of maps a native window to the current one holding it.
	of []int32
}

func newRCARowWindows(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) rcaRowWindows {
	ordered := slices.Clone(summaries)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Timestamp.Before(ordered[j].Timestamp) })
	w := rcaRowWindows{native: archiveIntervalWindows(ordered),
		completion: manifest.IntervalDistributionsFile != "" && manifest.IntervalDistributionsSource == intervalDistributionSourceNative}
	widths := make([]time.Duration, 0, len(w.native))
	for i, n := range w.native {
		w.windows = append(w.windows, rowWindow{start: n.start, end: n.end, seconds: n.end.Sub(n.start).Seconds()})
		w.of = append(w.of, int32(i))
		widths = append(widths, n.end.Sub(n.start))
	}
	if len(widths) > 0 {
		slices.Sort(widths)
		w.base = widths[len(widths)/2]
	}
	w.width = w.base
	return w
}

// index is the window a row falls in, or -1.
func (w *rcaRowWindows) index(tx *TransactionEvent) int {
	at := tx.Timestamp.UTC()
	if w.completion {
		span := min(max(timeAnatomyPos(tx.DurationMs), timeAnatomyPos(tx.ElapsedMs)), timeAnatomyMaxSpanMs)
		at = at.Add(time.Duration(timeAnatomyMsToNs(span)))
	}
	index := sort.Search(len(w.native), func(i int) bool { return !w.native[i].end.Before(at) })
	if index == len(w.native) || !at.After(w.native[index].start) {
		return -1
	}
	return int(w.of[index])
}

// regroup joins consecutive windows into ones at least width wide, returning
// where each went. base is the native width: half of it is jitter.
func regroup(windows []rowWindow, width, base time.Duration) ([]rowWindow, []int32) {
	var out []rowWindow
	to := make([]int32, len(windows))
	for i, w := range windows {
		if n := len(out); n == 0 || w.start.Sub(out[n-1].start) >= width-base/2 {
			out = append(out, w)
		} else {
			out[n-1].end, out[n-1].seconds = w.end, out[n-1].seconds+w.seconds
		}
		to[i] = int32(len(out) - 1)
	}
	return out, to
}

// widen doubles the windows' width, returning where each old one went, or nil
// when they would pass rca.MaxRowWindow.
func (w *rcaRowWindows) widen() []int32 {
	if w.base <= 0 || 2*w.width > rca.MaxRowWindow {
		return nil
	}
	var to []int32
	w.width *= 2
	w.windows, to = regroup(w.windows, w.width, w.base)
	for i, at := range w.of {
		w.of[i] = to[at]
	}
	return to
}

// stepWindows are the windows as the engine reads them.
func (w *rcaRowWindows) stepWindows() []rca.StepWindow {
	out := make([]rca.StepWindow, 0, len(w.windows))
	for _, x := range w.windows {
		out = append(out, rca.StepWindow{Start: x.start, End: x.end})
	}
	return out
}

// rowWindowMultiples are the widths a series is tried at, times its
// collector's.
var rowWindowMultiples = []time.Duration{1, 2, 3, 5, 8, 12, 20, 30, 60}

// rowGapLimit is how many windows in a row may hold too few requests: a
// longer gap makes onset detection start over.
var rowGapLimit = rca.DefaultDetectParams.MaxGapBuckets

// rowSeriesPoints is the most points each of n series a collector builds may
// have. Their points count against the analysis's heap budget, those of a
// baseline too, and series no conclusion rests on must not end it.
func rowSeriesPoints(n int) int { return pointsEach(rca.MaxRowDetailPoints, n) }

// dependencySeriesPoints is that for the dependencies' own series, and for the
// providers' events, which a baseline has none of.
func dependencySeriesPoints(n int) int { return pointsEach(rca.MaxRowSeriesPoints, n) }

func pointsEach(all, n int) int {
	return max(min(all/max(n, 1), rca.DefaultBudget.MaxSeriesPoints), 1)
}

// samplingNoise is the standard deviation of one observation around the value
// of the window it fell in, from the sum of all their squares and, per
// window, their sum and number. What differs between windows is not in it.
type samplingNoise struct {
	squares, explained float64
	observations       int
	windows            int
}

func (n *samplingNoise) window(sum float64, observations int) {
	if observations > 0 {
		n.explained += sum * sum / float64(observations)
		n.observations += observations
		n.windows++
	}
}

func (n samplingNoise) deviation() float64 {
	if n.observations <= n.windows {
		return 0
	}
	return math.Sqrt(max(n.squares-n.explained, 0) / float64(n.observations-n.windows))
}

// levelNeed is what one load of a run needs its windows to be for a series:
// width, at most limit so that the load's levels still hold a baseline and a
// confirmed onset.
type levelNeed struct {
	load         rca.LoadLevel
	levels       []int
	width, limit time.Duration
	// used windows had a request, and enough of them as many as needed.
	used, enough int
}

// rowNeeds are a series' needs in one run. floor is the least width that
// keeps it within its points.
type rowNeeds struct {
	floor time.Duration
	loads []levelNeed
}

// share is how many of the windows with requests, in steady load, held enough;
// 1 when there were none to judge.
func (n rowNeeds) share() float64 {
	used, enough := 0, 0
	for _, l := range n.loads {
		used, enough = used+l.used, enough+l.enough
	}
	if used == 0 {
		return 1
	}
	return float64(enough) / float64(used)
}

// steady are the run's load levels, or the whole of it when none is known.
func (w *rcaRowWindows) steady(windows []rowWindow) []rca.LoadLevel {
	if len(w.levels) > 0 || len(windows) == 0 {
		return w.levels
	}
	return []rca.LoadLevel{{Start: windows[0].start, End: windows[len(windows)-1].end}}
}

// levelWindows are the windows that lie in a level, as detection reads them.
func levelWindows(windows []rowWindow, level rca.LoadLevel) (from, to int) {
	from = sort.Search(len(windows), func(i int) bool { return !windows[i].start.Before(level.Start) })
	end := level.End.Add(time.Millisecond)
	return from, max(from, sort.Search(len(windows), func(i int) bool { return windows[i].end.After(end) }))
}

// needs is how wide a series' windows must be, for each load by itself:
// ramps are never judged, and a quiet level must not cost a busy one its
// resolution. counts are per window from the series' first, need how many
// requests a value takes and pool how many it should rest on, 0 for no more
// than need.
func (w *rcaRowWindows) needs(first int, counts []int, need, pool, maxPoints int) rowNeeds {
	windows := w.windows[first:]
	levels := w.steady(windows)
	out := rowNeeds{floor: w.width}
	if len(windows) == 0 || w.width <= 0 {
		return out
	}
	if maxPoints > 0 && len(windows) > maxPoints {
		// A longer series would be averaged down later, and the mean of
		// percentiles is not one. A level's edges can split two windows.
		for _, multiple := range rowWindowMultiples[1:] {
			if w.width*time.Duration(int64(multiple)) > rca.MaxRowWindow {
				break
			}
			out.floor = w.width * time.Duration(int64(multiple))
			if joined, _ := regroup(windows, out.floor, w.base); len(joined)+2*len(levels) <= maxPoints {
				break
			}
		}
	}
	for _, group := range rca.LevelGroups(levels) {
		l := levelNeed{load: levels[group[0]], levels: group, width: w.width, limit: w.width}
		var spans [][]int
		var lengths []time.Duration
		var steady time.Duration
		for _, i := range group {
			if from, to := levelWindows(windows, levels[i]); to > from {
				spans = append(spans, []int{from, to})
				length := windows[to-1].end.Sub(windows[from].start)
				steady, lengths = steady+length, append(lengths, length)
			}
		}
		l.fit(windows, spans, counts, w.base, steady, confirmableWidth(lengths, steady), need, pool)
		out.loads = append(out.loads, l)
	}
	return out
}

// confirmableWidth is the widest windows of which the levels that make up at
// least half of a load's time each hold enough to confirm an onset, with
// rca.RowWindowRoom more to have one in: a change is confirmed inside one
// level.
func confirmableWidth(lengths []time.Duration, steady time.Duration) time.Duration {
	slices.Sort(lengths)
	held := time.Duration(0)
	for _, length := range slices.Backward(lengths) {
		if held += length; 2*held >= steady {
			return length / time.Duration(rca.DefaultDetectParams.ConfirmBuckets+rca.RowWindowRoom)
		}
	}
	return 0
}

// fit sets the width at which a load's windows typically hold need requests:
// the narrowest where rca.RowWindowMinShare of those with any do and no
// stretch that would make detection start over holds too few. When only the
// stretches cannot be helped it is the narrowest without them, and otherwise
// the limit. Pooling further is worth less: it stops where the baseline would
// take more than rca.RatePoolBaselineShare of the load.
func (l *levelNeed) fit(windows []rowWindow, spans [][]int, counts []int, base, steady, confirmable time.Duration, need, pool int) {
	params := rca.DefaultDetectParams
	unit := l.width
	settled, narrowest, pooled := false, time.Duration(0), pool <= need
	var poolWidth time.Duration
	for _, multiple := range rowWindowMultiples {
		candidate := unit * time.Duration(int64(multiple))
		baseline := time.Duration(params.BaselineBuckets(candidate)) * candidate
		if multiple > 1 && (candidate > min(rca.MaxRowWindow, confirmable) || baseline+time.Duration(params.ConfirmBuckets)*candidate > steady) {
			break
		}
		l.limit = candidate
		if settled && pooled {
			continue
		}
		used, enough, full, broken := 0, 0, 0, false
		for _, span := range spans {
			sums := counts[span[0]:span[1]]
			if multiple > 1 {
				joined, to := regroup(windows[span[0]:span[1]], candidate, base)
				merged := make([]int, len(joined))
				for i, n := range sums {
					merged[to[i]] += n
				}
				sums = merged
			}
			for _, n := range sums {
				if n > 0 {
					used++
				}
				if n >= need {
					enough++
				}
				if n >= pool {
					full++
				}
			}
			broken = broken || sparseStretch(sums, need)
		}
		if used == 0 {
			settled, pooled = true, true
			continue
		}
		typical := func(n int) bool { return float64(n) >= rca.RowWindowMinShare*float64(used) }
		if !settled {
			if typical(enough) && narrowest == 0 {
				narrowest, l.used, l.enough = candidate, used, enough
			}
			switch {
			case typical(enough) && !broken:
				settled, l.width, l.used, l.enough = true, candidate, used, enough
			case narrowest == 0:
				l.width, l.used, l.enough = candidate, used, enough
			}
		}
		if !pooled {
			if multiple > 1 && float64(baseline) > rca.RatePoolBaselineShare*float64(steady) {
				pooled = true
			} else {
				poolWidth, pooled = candidate, typical(full)
			}
		}
	}
	if !settled && narrowest > 0 {
		l.width = narrowest
	}
	l.width = max(l.width, poolWidth)
}

// sparseStretch reports whether requests went on for more than rowGapLimit
// windows without need of them in any, though there were as many in all. What
// comes before the first of them or after the last is a pause, which no width
// fixes, and so is one with only a straggler in it.
func sparseStretch(sums []int, need int) bool {
	first, last, total := -1, -1, 0
	for i, n := range sums {
		switch {
		case n >= need:
			if first >= 0 && last-first >= rowGapLimit && total >= need {
				return true
			}
			first, total = -1, 0
		case n > 0:
			if first < 0 {
				first = i
			}
			last, total = i, total+n
		}
	}
	return first >= 0 && last-first >= rowGapLimit && total >= need
}

// rowGrid is the windows a series is counted on: one width in each load
// level, and the widest of those elsewhere.
type rowGrid struct {
	widths []time.Duration
	widest time.Duration
}

// agree gives a series the windows both runs need, so that its values are
// alike at each load: the wider, but never one this run cannot be judged on.
// A run too short for the width the other needs is then counted on windows of
// its own, and percentiles that differ so are not compared.
func (n rowNeeds) agree(peer *rowNeeds) rowGrid {
	floor, levels := n.floor, 0
	if peer != nil {
		floor = max(floor, peer.floor)
	}
	for _, l := range n.loads {
		levels += len(l.levels)
	}
	out := rowGrid{widths: make([]time.Duration, levels), widest: floor}
	for _, l := range n.loads {
		width := l.width
		if peer != nil {
			for _, other := range peer.loads {
				if other.used > 0 && rca.SameLevel(l.load, other.load) {
					width = max(width, min(other.width, l.limit))
				}
			}
		}
		width = max(width, floor)
		out.widest = max(out.widest, width)
		for _, i := range l.levels {
			out.widths[i] = width
		}
	}
	return out
}

// join joins windows from a series' first onto a grid, returning where each
// went. No window crosses the edge of a level.
func (w *rcaRowWindows) join(first int, grid rowGrid) ([]rowWindow, []int32) {
	windows := w.windows[first:]
	var out []rowWindow
	to := make([]int32, 0, len(windows))
	add := func(from, end int, width time.Duration) {
		joined, at := regroup(windows[from:end], width, w.base)
		for _, i := range at {
			to = append(to, int32(len(out))+i)
		}
		out = append(out, joined...)
	}
	done := 0
	for i, level := range w.steady(windows) {
		from, end := levelWindows(windows, level)
		if from = max(from, done); end <= from {
			continue
		}
		add(done, from, grid.widest)
		add(from, end, grid.widths[i])
		done = end
	}
	add(done, len(windows), grid.widest)
	return out, to
}

// levelWidths states a grid's widths for detection.
func (w *rcaRowWindows) levelWidths(grid rowGrid) []rca.LevelWidth {
	var out []rca.LevelWidth
	for i, level := range w.levels {
		out = append(out, rca.LevelWidth{Start: level.Start, End: level.End, Bucket: grid.widths[i]})
	}
	return out
}
