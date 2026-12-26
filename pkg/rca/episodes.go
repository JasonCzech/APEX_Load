package rca

import (
	"math"
	"slices"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// episodesOf are the stretches in which the buckets of one change were away from
// the baseline, where it was clearly back at least once in between; nil otherwise.
// A bucket or two beyond K keeps a change open, so that noise does not end it, and
// one that came and went several times can then be one change with one onset. It was
// back when ConfirmBuckets in a row were within SpikeReturn of how far it had stayed
// by then, and within what a baseline takes in, and away again once as many were not.
// Before it had stayed beyond that it was not away: a slow climb is still near where
// it began, and has not come back there.
func (d *detector) episodesOf(sign float64, from, end int) []timeSpan {
	p := d.o.params
	out := []timeSpan{{from: d.points[from].At}}
	// stayed is the farthest the episode under way was for ConfirmBuckets in a row.
	inside, outside, open, stayed, back := 0, 0, true, 0.0, p.K
	for i := from; i < end; i++ {
		if open && i-from+1 >= p.ConfirmBuckets {
			least := math.Inf(1)
			for _, z := range d.zs[i+1-p.ConfirmBuckets : i+1] {
				least = min(least, sign*z)
			}
			stayed = max(stayed, least)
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
			open, stayed, out = true, 0, append(out, timeSpan{from: d.points[i-outside+1].At})
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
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
			out.End, out.Recovered = to, true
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
