package api

import (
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

// widthFor is the narrowest width at which windows typically hold need
// requests: rca.RowWindowMinShare of those with any do, and no stretch of
// them that would make detection start over holds too few. Failing that it is
// the widest allowed. share is how many of the windows with requests held
// enough at that width. counts are per window.
func widthFor(windows []rowWindow, counts []int, width, base time.Duration, need int) (time.Duration, float64) {
	if len(windows) == 0 || width <= 0 {
		return width, 0
	}
	limit := min(rca.MaxRowWindow, windows[len(windows)-1].end.Sub(windows[0].start)/rca.MinRowWindows)
	best, share := width, 0.0
	for _, multiple := range rowWindowMultiples {
		candidate := width * multiple
		if multiple > 1 && candidate > limit {
			break
		}
		sums := counts
		if multiple > 1 {
			joined, to := regroup(windows, candidate, base)
			sums = make([]int, len(joined))
			for i, n := range counts {
				sums[to[i]] += n
			}
		}
		used, enough, short, some, broken := 0, 0, 0, false, false
		for _, n := range sums {
			if n > 0 {
				used++
			}
			if n >= need {
				enough++
				short, some = 0, false
				continue
			}
			// A stretch without any request is a pause, which no width fixes.
			short, some = short+1, some || n > 0
			broken = broken || some && short > rowGapLimit
		}
		if used == 0 {
			return width, 0
		}
		// A longer series would be averaged down later, and the mean of
		// percentiles is not one.
		if maxPoints := rca.DefaultBudget.MaxSeriesPoints; maxPoints > 0 && len(sums) > maxPoints {
			best, share = candidate, float64(enough)/float64(used)
			continue
		}
		best, share = candidate, float64(enough)/float64(used)
		if share >= rca.RowWindowMinShare && !broken {
			break
		}
	}
	return best, share
}
