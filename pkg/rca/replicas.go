package rca

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// ReplicasShortShare is the part of the replicas a workload wants that must be
// missing for it to be short of them.
const ReplicasShortShare = 0.1

// replicaPlace names the workload a replica count is of, by the source that
// measured it: "" for one its labels do not name.
func replicaPlace(s Series, graph Graph) string {
	if kind := measures(s); kind != signatures.KindReplicasDesired && kind != signatures.KindReplicasReady {
		return ""
	}
	for _, id := range s.Nodes {
		if id = graph.Resolve(id); strings.HasPrefix(id, InfrastructureNodeID(InfraWorkload, "")) {
			source := ""
			if s.Measured != nil {
				source = s.Measured.Source
			}
			return source + "\x00" + id
		}
	}
	return ""
}

// replicaGap compares the replicas a workload wanted with those ready when the
// symptom began, or when either number changed as a if later. It is nil when
// one of them was not measured then.
func replicaGap(desired Series, a, symptom Anomaly, ready Series) *signatures.ReplicaGap {
	at := symptom.Onset
	if a.Onset.After(at) {
		at = a.Onset
	}
	// Two scrapes of one poll need not be of one moment, and a value holds
	// until the next.
	slack := 2 * max(desired.Bucket, ready.Bucket)
	within := a.OnsetUncertainty + symptom.OnsetUncertainty + desired.Bucket
	wanted, served := usableBetween(desired, at.Add(-within), symptom.End), usableBetween(ready, at.Add(-within-slack), symptom.End)
	gap := signatures.ReplicaGap{}
	compared, last, next := false, -1, 0
	var complete time.Time
	for _, w := range wanted {
		for next < len(served) && !served[next].At.After(w.At) {
			last, next = next, next+1
		}
		if last < 0 || w.At.Sub(served[last].At) > slack {
			continue
		}
		short := shortOf(w.Value, served[last].Value)
		if !w.At.After(at.Add(within)) {
			compared = true
			gap.Short = gap.Short || short
		}
		switch {
		case short:
			complete = time.Time{}
		case complete.IsZero():
			complete = w.At
		}
	}
	if !compared {
		return nil
	}
	if gap.Short && !complete.IsZero() {
		gap.ReadyFor = symptom.End.Sub(complete)
	}
	if gap.Short && a.Series == ready.ID {
		gap.NotMissed, gap.Untold = wantedAsTheyWent(desired, ready, a.Onset.Add(-within), at, within, slack)
	}
	return &gap
}

func shortOf(wanted, ready float64) bool { return wanted-ready > ReplicasShortShare*wanted }

// wantedAsTheyWent holds the replicas a workload wanted against those left each time
// some went between from and at, give or take within, or the last time before that where
// none did. notMissed says that each time nearly all of those wanted were left, or as
// many as before were ready again by at, so that what was missing then is not those that
// went. untold says that this could not be told: the wanted count was not measured as
// they went, or the ready one had a gap in which it was that low.
func wantedAsTheyWent(desired, ready Series, from, at time.Time, within, slack time.Duration) (notMissed, untold bool) {
	to := at.Add(within)
	wanted, served := usableBetween(desired, time.Time{}, to.Add(slack)), usableBetween(ready, time.Time{}, to)
	judged, most := false, math.Inf(-1) // most is the most that were ready after a fall, until at
	for i := len(served) - 1; i > 0; i-- {
		before, after := served[i-1], served[i]
		if judged && after.At.Before(from) {
			break
		}
		if !after.At.After(at) {
			most = max(most, after.Value)
		}
		if after.Value >= before.Value {
			continue
		}
		judged = true
		if most >= before.Value {
			continue
		}
		fewest, measured := fewestThrough(wanted, before.At, after.At, slack)
		switch {
		case measured && shortOf(fewest, after.Value):
			return false, false
		case !measured || after.At.Sub(before.At) > slack:
			untold = true
		}
	}
	return judged && !untold, !judged || untold
}

// fewestThrough is the lowest value a count had from one time to another, give or take
// that two scrapes of one poll need not be of one moment. measured is false where it
// was silent for longer than slack around any of that time.
func fewestThrough(points []SeriesPoint, from, to time.Time, slack time.Duration) (fewest float64, measured bool) {
	first := sort.Search(len(points), func(i int) bool { return points[i].At.After(from) })
	fewest, seen := math.Inf(1), from
	if first > 0 && from.Sub(points[first-1].At) <= slack {
		fewest, seen = points[first-1].Value, points[first-1].At
	}
	for _, p := range points[first:] {
		if p.At.After(to.Add(slack)) || p.At.Sub(seen) > slack {
			break
		}
		fewest, seen = min(fewest, p.Value), p.At
	}
	return fewest, !math.IsInf(fewest, 1) && to.Sub(seen) <= slack
}
