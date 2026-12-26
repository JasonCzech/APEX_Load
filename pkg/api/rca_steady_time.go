package api

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// limitationSteadyTimeNotJudged: the run held a load for a time that is in no steady
// level, as interval summaries that came late or not at all broke it up.
const limitationSteadyTimeNotJudged = "steady_time_not_judged"

// heldLoad is a stretch at one load, across the summaries missing from it.
type heldLoad struct {
	// spans follow each load a level is of (steadySpan).
	spans []steadySpan
	// start and end are in seconds of the run, and intervals what was measured.
	start, end float64
	intervals  [][2]float64
	// cuts are what ended a level inside it.
	cuts []steadyCut
}

// steadyCut is where a summary did not follow the one before it: it came seconds
// late, or a whole interval and more is missing, however many summaries that is. It
// has no seconds where a summary did not say what time it covers.
type steadyCut struct {
	at, seconds float64
	missing     bool
}

// steadyTimeLimitations says how long the run held a load without that being in any
// level, when late or missing interval summaries are why and it is at least as long
// as a level, and names the loads no level is of, within 5%. A ramp, a pause, the time a level
// takes to settle and stages planned shorter than a level are not that: they would
// be in no level had every summary come in time.
func steadyTimeLimitations(summaries []IntervalSummaryRecord, started time.Time, arrivalModel string, levels []rca.LoadLevel) []rca.Limitation {
	if len(levels) == 0 {
		return nil
	}
	open, mixed := arrivalModel == rca.ArrivalOpen, arrivalModel == rca.ArrivalMixed
	loads := func(vusers, rate float64) []float64 {
		switch {
		case open:
			return []float64{rate}
		case mixed:
			return []float64{vusers, rate}
		}
		return []float64{vusers}
	}
	var lost, unjudged float64
	var never []rca.LoadLevel
	var cuts []steadyCut
	judge := func(held heldLoad) {
		from := held.start + steadySettleSeconds
		if len(held.cuts) == 0 || held.end-from < steadyMinimumSeconds {
			return
		}
		at := rca.LoadLevel{}
		for i, span := range held.spans {
			if mean := span.sum / span.weight; open || i > 0 {
				at.Rate = mean
			} else {
				at.VUsers = mean
			}
		}
		// A level's own load has whichever the arrival model does not hold too.
		same := func(l rca.LoadLevel) bool {
			of := loads(l.VUsers, l.Rate)
			for i, mean := range loads(at.VUsers, at.Rate) {
				if math.Abs(mean-of[i]) > of[i]*.05+1e-9 {
					return false
				}
			}
			return true
		}
		seconds := 0.0
		for _, v := range held.intervals {
			start := math.Max(v[0], from)
			seconds += math.Max(0, v[1]-start)
			for _, l := range levels {
				seconds -= math.Max(0, math.Min(v[1], l.End.Sub(started).Seconds())-math.Max(start, l.Start.Sub(started).Seconds()))
			}
		}
		if seconds >= steadyMinimumSeconds {
			lost += seconds
			cuts = append(cuts, held.cuts...)
			if !slices.ContainsFunc(levels, same) {
				unjudged += seconds
				if !slices.ContainsFunc(never, same) {
					never = append(never, at)
				}
			}
		}
	}
	held := heldLoad{}
	flush := func() {
		if len(held.intervals) > 0 {
			judge(held)
		}
		held = heldLoad{}
	}
	for i, s := range summaries {
		duration, estimated := loadComparisonIntervalSeconds(summaries, i, started)
		start := s.Timestamp.Sub(started).Seconds() - duration
		of := loads(float64(s.ActiveVUsers), s.TargetTPS)
		usable := true
		for _, load := range of {
			usable = usable && steadyIntervalUsable(false, false, duration, load, s.ActiveVUsers)
		}
		if !usable {
			flush()
			continue
		}
		// The time since the summary before, for what it missed of the active
		// clock: a pause that reported nothing looks like a gap.
		if i > 0 && s.ActiveRuntimeSeconds != nil && summaries[i-1].ActiveRuntimeSeconds != nil &&
			steadyIntervalPaused(*s.ActiveRuntimeSeconds, *summaries[i-1].ActiveRuntimeSeconds, math.Max(duration, s.Timestamp.Sub(summaries[i-1].Timestamp).Seconds())) {
			flush()
			if steadyIntervalPaused(*s.ActiveRuntimeSeconds, *summaries[i-1].ActiveRuntimeSeconds, duration) {
				continue
			}
		}
		if estimated {
			// How much it covers is not known: it ends a level, and measures
			// nothing of the load held.
			if len(held.intervals) > 0 {
				held.cuts = append(held.cuts, steadyCut{at: held.end})
			}
			continue
		}
		gap := start - held.end
		for k := range held.spans {
			// The spans' own rule, for the load alone.
			follows := held.spans[k]
			if follows.ends(follows.end, duration, of[k]) {
				flush()
				break
			}
		}
		if len(held.intervals) == 0 {
			held = heldLoad{spans: make([]steadySpan, len(of)), start: start}
		} else if math.Abs(gap) > math.Max(.001, duration*stableWindowContiguity) {
			held.cuts = append(held.cuts, steadyCut{at: held.end, seconds: gap, missing: gap >= duration*(1-stableWindowContiguity)})
		}
		for k, load := range of {
			held.spans[k].add(start, duration, load)
		}
		held.intervals, held.end = append(held.intervals, [2]float64{start, start + duration}), start+duration
	}
	flush()
	if lost == 0 {
		return nil
	}
	first := cuts[0]
	what := "an interval summary did not say what time it covers"
	if first.missing {
		what = fmt.Sprintf("%.1f s of interval summaries are missing", first.seconds)
	} else if first.seconds != 0 {
		what = fmt.Sprintf("an interval summary came %.1f s off its time", math.Abs(first.seconds))
	}
	long := func(seconds float64) string { return (time.Duration(math.Round(seconds)) * time.Second).String() }
	missed := ""
	if len(never) > 0 {
		var labels []string
		for _, l := range never {
			labels = append(labels, l.Label())
		}
		missed = fmt.Sprintf(" (%s of it at a load that was not judged at all: %s)", long(unjudged), rcaListed(labels, "; "))
	}
	return []rca.Limitation{{Code: limitationSteadyTimeNotJudged, Detail: fmt.Sprintf(
		"the run held its load for another %s that no steady level holds%s, so changes then were not looked for: interval summaries that were late, missing or did not say what time they cover broke it up %d times, first at %s, where %s",
		long(lost), missed, len(cuts), started.Add(time.Duration(first.at*float64(time.Second))).UTC().Format(time.RFC3339), what)}}
}
