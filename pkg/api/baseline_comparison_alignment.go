package api

import (
	"math"
	"sort"
	"time"
)

// Stable windows are made only from fully recorded consecutive intervals. The
// settling period is trimmed, never extrapolated; interval-boundary cuts are excluded.
func baselineStableWindows(summaries []IntervalSummaryRecord, started time.Time, group string, selection BaselineComparisonWindow) []BaselineLoadWindow {
	return stableLoadWindows(summaries, started, group, selection, func(s IntervalSummaryRecord) (float64, bool) {
		if group == "" {
			return float64(s.ActiveVUsers), true
		}
		g := loadComparisonGroupForSummary(s, group)
		if g == nil {
			return 0, false
		}
		return float64(g.VUsers), true
	})
}

// stableWindowContiguity is how far, as a share of an interval's length, its
// start may sit from the previous interval's end and still continue a span.
const stableWindowContiguity = 0.25

// steadySpan is a stretch of consecutive intervals at one load. A live run
// follows its load with it too, one interval at a time.
type steadySpan struct {
	intervals                     int
	start, end                    float64
	sum, weight, minimum, maximum float64
}

// ends reports whether an interval does not continue the span: its load is off
// the span's weighted mean, or takes another interval's off it, by over 5%, or
// it does not follow the span's last interval.
func (s *steadySpan) ends(start, duration, load float64) bool {
	if s.intervals == 0 {
		return false
	}
	mean := (s.sum + load*duration) / (s.weight + duration)
	low, high := math.Min(s.minimum, load), math.Max(s.maximum, load)
	if math.Abs(low-mean) > mean*.05+1e-9 || math.Abs(high-mean) > mean*.05+1e-9 {
		return true
	}
	// A missed interval leaves a gap of about an interval; the jitter
	// between a summary's timestamp and its measured window is a few
	// milliseconds and must not end a steady span.
	return math.Abs(start-s.end) > math.Max(.001, duration*stableWindowContiguity)
}

// add takes in an interval that continues the span or begins it.
func (s *steadySpan) add(start, duration, load float64) {
	if s.intervals == 0 {
		s.start, s.minimum, s.maximum = start, load, load
	}
	s.intervals++
	s.end = start + duration
	s.sum += load * duration
	s.weight += duration
	s.minimum, s.maximum = math.Min(s.minimum, load), math.Max(s.maximum, load)
}

// steadyIntervalPaused reports whether an interval includes a pause: its
// active-runtime clock did not advance by the interval's length.
func steadyIntervalPaused(active, previous, duration float64) bool {
	return active-previous < duration-.5
}

// steadyIntervalUsable reports whether an interval can be part of a steady span.
func steadyIntervalUsable(estimated, paused bool, duration, load float64, vusers int64) bool {
	return !estimated && !paused && duration > 0 && load > 0 && vusers > 0
}

const (
	// steadySettleSeconds of each span are left out, and steadyMinimumSeconds
	// must be left after that for it to be a window.
	steadySettleSeconds  = 30
	steadyMinimumSeconds = 60
)

// stableLoadWindows finds the steady spans of the load loadOf measures; an
// interval it cannot measure ends a span.
func stableLoadWindows(summaries []IntervalSummaryRecord, started time.Time, group string, selection BaselineComparisonWindow, loadOf func(IntervalSummaryRecord) (float64, bool)) []BaselineLoadWindow {
	result := []BaselineLoadWindow{}
	if started.IsZero() {
		return result
	}
	type interval struct {
		start, end, load, total float64
		mix                     map[string]float64
	}
	var pending []interval
	previousLoad := 0.0
	var span steadySpan
	flush := func() {
		if len(pending) == 0 {
			return
		}
		settle := pending[0].start + steadySettleSeconds
		var kept []interval
		for _, v := range pending {
			if v.start >= settle && v.start >= selection.StartSeconds && (selection.EndSeconds == 0 || v.end <= selection.EndSeconds) {
				kept = append(kept, v)
			}
		}
		direction := "steady"
		rawLoad := pending[0].load
		if previousLoad > 0 {
			if rawLoad > previousLoad*1.05 {
				direction = "increasing"
			} else if rawLoad < previousLoad*.95 {
				direction = "decreasing"
			}
		}
		previousLoad = rawLoad
		pending = nil
		span = steadySpan{}
		if len(kept) == 0 {
			return
		}
		w := BaselineLoadWindow{BaselineComparisonWindow: BaselineComparisonWindow{kept[0].start, kept[len(kept)-1].end}, Group: group, Direction: direction, Mix: map[string]float64{}}
		seconds := w.EndSeconds - w.StartSeconds
		if seconds < steadyMinimumSeconds {
			return
		}
		// Weights are each interval's share of the measured time, not of the
		// span: tolerated timestamp jitter leaves the span a few
		// milliseconds off the intervals' sum, and a steady load must
		// average to exactly that load.
		measured := 0.0
		for _, v := range kept {
			measured += v.end - v.start
		}
		for _, v := range kept {
			weight := (v.end - v.start) / measured
			w.Load += v.load * weight
			w.TotalLoad += v.total * weight
			for k, m := range v.mix {
				w.Mix[k] += m * weight
			}
		}
		result = append(result, w)
	}
	for i, s := range summaries {
		duration, estimated := loadComparisonIntervalSeconds(summaries, i, started)
		end := s.Timestamp.Sub(started).Seconds()
		start := end - duration
		load, measured := loadOf(s)
		if !measured {
			flush()
			continue
		}
		paused := i > 0 && s.ActiveRuntimeSeconds != nil && summaries[i-1].ActiveRuntimeSeconds != nil && steadyIntervalPaused(*s.ActiveRuntimeSeconds, *summaries[i-1].ActiveRuntimeSeconds, duration)
		if !steadyIntervalUsable(estimated, paused, duration, load, s.ActiveVUsers) {
			flush()
			continue
		}
		mix := map[string]float64{}
		for name, g := range s.Groups {
			if g != nil {
				mix[name] = float64(g.VUsers) / float64(s.ActiveVUsers)
			}
		}
		v := interval{start, end, load, float64(s.ActiveVUsers), mix}
		if span.ends(start, duration, load) {
			flush()
		}
		pending = append(pending, v)
		span.add(start, duration, load)
	}
	flush()
	return result
}

func matchingBaselineWindow(current BaselineLoadWindow, candidates []BaselineLoadWindow, tolerance float64) *BaselineLoadWindow {
	var best *BaselineLoadWindow
	for i := range candidates {
		c := candidates[i]
		if c.Group != current.Group || c.Direction != current.Direction {
			continue
		}
		if math.Abs(c.Load-current.Load) > current.Load*tolerance/100+1e-9 {
			continue
		}
		if best == nil || math.Abs(c.Load-current.Load) < math.Abs(best.Load-current.Load) {
			copy := c
			best = &copy
		}
	}
	return best
}

func baselineWindowQualification(a, b BaselineLoadWindow, tolerance float64) []string {
	q := []string{}
	if math.Abs(a.TotalLoad-b.TotalLoad) > a.TotalLoad*tolerance/100+1e-9 {
		q = append(q, "Total observed VUser load differs")
	}
	if len(a.Mix) == 0 || len(b.Mix) == 0 {
		q = append(q, "Workload mix is unverified")
	}
	keys := map[string]bool{}
	for k := range a.Mix {
		keys[k] = true
	}
	for k := range b.Mix {
		keys[k] = true
	}
	for k := range keys {
		if math.Abs(a.Mix[k]-b.Mix[k]) > .05 {
			q = append(q, "Workload mix differs for "+k)
		}
	}
	sort.Strings(q)
	return q
}
