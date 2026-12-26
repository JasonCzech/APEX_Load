package rca

import (
	"math"
	"slices"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// episodesOf are the stretches in which the buckets of one change were away from
// the baseline, where it was clearly back at least once in between; nil otherwise.
// A bucket or two beyond K keeps a change open, so that noise does not end it, and
// one that came and went several times can then be one change with one onset. It was
// back when ConfirmBuckets in a row were within SpikeReturn of how far it had stayed
// by then, and within what a baseline takes in, and away again once as many were not.
// Before it had stayed beyond that it was not away: a slow climb is still near where
// it began, and has not come back there. Of a small episode the second of those is
// little, so where a far larger one follows at once, what lay between is held against
// that one instead (leapt).
func (d *detector) episodesOf(sign float64, from, end int) []timeSpan {
	p := d.o.params
	out, begun := []timeSpan{{from: d.points[from].At}}, from
	// stayed is the farthest the episode under way was for ConfirmBuckets in a row.
	inside, outside, open, stayed, back := 0, 0, true, 0.0, p.K
	for i := from; i < end; i++ {
		if open && i-from+1 >= p.ConfirmBuckets {
			stayed = max(stayed, d.held(sign, i+1))
			back = max(p.K, min(baselineAdmitZ, p.SpikeReturn*stayed))
		}
		if sign*d.zs[i] > back {
			inside, outside = 0, outside+1
		} else {
			inside, outside = inside+1, 0
		}
		switch {
		case open && inside >= p.ConfirmBuckets && stayed > baselineAdmitZ:
			open, out[len(out)-1].to = false, d.points[i-inside+1].At
		case !open && outside == p.ConfirmBuckets:
			begun = i - outside + 1
			open, stayed, out = true, 0, append(out, timeSpan{from: d.points[begun].At})
		case open && stayed > baselineAdmitZ:
			if rest, again := d.leapt(sign, begun, i); again > 0 {
				out[len(out)-1].to = d.points[rest].At
				begun, stayed, out = again, 0, append(out, timeSpan{from: d.points[again].At})
			}
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

// held is the farthest a side was from the baseline throughout the ConfirmBuckets
// before end.
func (d *detector) held(sign float64, end int) float64 {
	least := math.Inf(1)
	for _, z := range d.zs[end-d.o.params.ConfirmBuckets : end] {
		least = min(least, sign*z)
	}
	return least
}

// leapt finds a far larger episode that began with the last ConfirmBuckets up to i,
// inside one that was away from begun on: for as many buckets before, and one on the
// way up at most, the side had been within SpikeReturn of it and within what a baseline
// takes in. rest is where that time began and again the larger episode, 0 for none.
func (d *detector) leapt(sign float64, begun, i int) (rest, again int) {
	p := d.o.params
	quiet := min(baselineAdmitZ, p.SpikeReturn*d.held(sign, i+1))
	within := func(j int) bool { return j > begun && sign*d.zs[j] <= quiet }
	again = i + 1 - p.ConfirmBuckets
	if !within(again - 1) {
		again--
	}
	for rest = again; within(rest - 1); rest-- {
	}
	if again-rest < p.ConfirmBuckets {
		return 0, 0
	}
	for j := begun + p.ConfirmBuckets; j <= rest; j++ {
		if d.held(sign, j) > baselineAdmitZ {
			return rest, again
		}
	}
	return 0, 0
}

// lastBack is when a cause was last back to normal in the time of a symptom, and
// whether it was: what it was compared by may have been over as the symptom began
// (asOf), and it or another change of the series like it came again during it.
func (a Anomaly) lastBack(symptom Anomaly, changes []Anomaly) (time.Time, bool) {
	end, back := a.End, a.Recovered
	if a.later != nil {
		for _, e := range a.later.episodes {
			switch {
			case !e.from.After(end) || !e.from.Before(symptom.End):
			case e.to.IsZero():
				end, back = a.later.End, a.later.Recovered
			default:
				end, back = e.to, true
			}
		}
	}
	for _, x := range changes {
		if x.ID != a.ID && SameChange(x, a) && x.Onset.After(end) && x.Onset.Before(symptom.End) {
			end, back = x.End, x.Recovered
		}
	}
	return end, back
}

// asOf is a cause's change as a symptom should be compared with it. Of one that came
// and went, that is the episode under way when the symptom began, or the last one
// before it: that an earlier episode came first says nothing of a later one. before
// are the symptom's own episodes that were over by then.
func (a Anomaly) asOf(symptom Anomaly, before []Anomaly) Anomaly {
	if a.Scope != symptom.Scope {
		return a
	}
	at := -1
	for i, e := range a.episodes {
		if !e.from.After(symptom.Onset.Add(a.dated + symptom.OnsetUncertainty)) {
			at = i
		}
	}
	if at >= 0 {
		episode := func(i int) Anomaly {
			e := a
			if i > 0 {
				e.Onset, e.OnsetUncertainty = a.episodes[i].from, a.dated
			}
			return e
		}
		out := episode(at)
		if to := a.episodes[at].to; !to.IsZero() && !to.After(symptom.Onset) {
			out.End, out.Recovered, out.later = to, true, &a
			// It was the symptom's earlier episode, and the next came later.
			if at+1 < len(a.episodes) && slices.ContainsFunc(before, func(b Anomaly) bool { return accountsFor(b, out) }) {
				out = episode(at + 1)
			}
		}
		if at > 0 || !out.Onset.Equal(a.Onset) || !out.End.Equal(a.End) {
			return out
		}
	}
	// It began with an earlier episode of the symptom, and too little time passed
	// after the last for its buckets to show whether it was back in between.
	var last *Anomaly
	for i := range before {
		b := &before[i]
		if !b.Onset.Before(a.End) || !b.End.After(a.Onset) {
			continue
		}
		if onsetOrder(a, *b) == signatures.Precedes {
			return a
		}
		if last == nil || b.End.After(last.End) {
			last = b
		}
	}
	if last != nil && a.End.After(symptom.Onset) && a.Onset.Before(last.End) && symptom.Onset.Sub(last.End) < a.resolves {
		a.OnsetUncertainty += symptom.Onset.Sub(last.End)
		a.Onset = last.End
	}
	return a
}
