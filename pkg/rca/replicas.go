package rca

import (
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

// replicaGap compares the replicas a workload wanted, whose number rose as a,
// with those ready when the symptom began, or when they were wanted if later.
// It is nil when the ready ones were not measured then.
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
		short := w.Value-served[last].Value > ReplicasShortShare*w.Value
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
	return &gap
}
