package rca

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// How far a resource must have run out, as a symptom began, before more of it
// in use is more than weak evidence of a cause.
const (
	// DiskBusyMaterial and ThrottleMaterial are parts of the measure's bound.
	DiskBusyMaterial = 0.5
	ThrottleMaterial = 0.1
	// ReplicationLagMaterial is in seconds.
	ReplicationLagMaterial = 1.0
)

// saturationFit is the confidence a rise of a saturation measure allows: low
// while the resource was still far from running out as the symptom began, and
// medium when how far is not known; "" for no limit.
func saturationFit(a, symptom Anomaly, s Series, evidence string) (ceiling, reason string) {
	var part float64
	switch evidence {
	case signatures.KindDiskBusy:
		part = DiskBusyMaterial
	case signatures.KindCPUThrottle:
		part = ThrottleMaterial
	case signatures.KindDBReplicationLag:
	default:
		return "", ""
	}
	if s.Semantics.Polarity == signatures.LowerIsWorse {
		return "", ""
	}
	reached := a.from + a.Effect
	if use, known := useAround(s, symptom.Onset, a.OnsetUncertainty+symptom.OnsetUncertainty); known {
		reached = use
	}
	if part == 0 {
		scale, known := secondsPer(s.Unit)
		switch {
		case !known:
			return ConfidenceMedium, "how long the lag of " + s.ID + " was is not known from its unit"
		case reached*scale < ReplicationLagMaterial:
			return ConfidenceLow, fmt.Sprintf("%s was only %.3g s when the symptom began, which few reads would notice", s.ID, reached*scale)
		}
		return "", ""
	}
	bound := s.Semantics.Bound
	switch {
	case bound.Source == "" || bound.Value <= 0:
		return ConfidenceMedium, "what " + s.ID + " can reach at most is not known, so neither is how near it came"
	case reached < part*bound.Value:
		return ConfidenceLow, fmt.Sprintf("%s was only at %.3g of at most %.3g when the symptom began, so little of the time was lost to it", s.ID, reached, bound.Value)
	}
	return "", ""
}

// timed reports whether a series says how long something took, or for what part
// of the time it went on, rather than how often it began.
func timed(s Series) bool {
	unit := strings.ToLower(strings.TrimSpace(s.Unit))
	if unit == "%" || unit == "percent" || unit == "ratio" {
		return true
	}
	if of, per, rate := strings.Cut(unit, "/"); rate {
		_, ofTime := secondsPer(of)
		_, perTime := secondsPer(per)
		return ofTime && perTime
	}
	_, ok := secondsPer(unit)
	return ok
}

// beside is how the series of a kind measured on the same thing as s moved
// around a symptom.
func beside(s Series, kind string, series []Series, moved map[string]signatures.Availability, graph Graph) signatures.Availability {
	var out signatures.Availability
	for _, other := range series {
		state, judged := moved[other.ID]
		if judged && measures(other) == kind && sameThing(s, other, graph) {
			addMovement(&out, state)
		}
	}
	return out
}

// onlyCounted reports whether some of a kind's series only counts how often it
// began and nothing times the same thing: another's time says nothing of it.
func onlyCounted(waits []Series, graph Graph) bool {
	return slices.ContainsFunc(waits, func(s Series) bool {
		return !timed(s) && !slices.ContainsFunc(waits, func(other Series) bool { return timed(other) && sameThing(s, other, graph) })
	})
}

// sameThing reports whether two series measure one thing: a graph node both
// name or, where neither names one, one metric source. Most nodes, and a
// source, may have several measured things (severalThings), so they show it
// only when no label both series have differs. A name that several things have
// (localhost, a pod of two clusters) shows it only within one source besides.
func sameThing(a, b Series, graph Graph) bool {
	named := func(s Series) []string {
		var out []string
		for _, n := range seriesNodes(s) {
			if n = graph.Resolve(n); !isSourceNode(n) {
				out = append(out, n)
			}
		}
		return out
	}
	oneSource := a.Measured != nil && b.Measured != nil && a.Measured.Source != "" && a.Measured.Source == b.Measured.Source
	of, other := named(a), named(b)
	if len(of) == 0 && len(other) == 0 {
		return oneSource && !labelsDiffer(a, b)
	}
	return slices.ContainsFunc(of, func(n string) bool {
		if !slices.Contains(other, n) {
			return false
		}
		shared := graph.walk != nil && graph.walk.shared[n]
		return (!shared || oneSource) && (!shared && !severalThings(n) || !labelsDiffer(a, b))
	})
}

// severalThings reports whether several measured things, such as two
// databases, may be on or behind one node. Only a pod and a workload are one
// thing by themselves, named by labels or as a provider's entity:
//   - a host or a cluster node runs several, and its name has no port;
//   - a service or a queue is served or read by several;
//   - any other provider entity (a host, a service, an application, a process
//     group), or one whose ID does not say its type, may have several;
//   - a transaction, an action, a dependency and a load generator are the
//     run's own: its series of them have no labels, so nothing tells them apart.
//
// A kind not known here may have several too.
func severalThings(id string) bool {
	if entity, ok := strings.CutPrefix(id, entityNodePrefix); ok {
		_, entity, _ = strings.Cut(entity, ":")
		return !onePlaceEntity(entity)
	}
	kind, _, ok := infrastructureNode(id)
	return !ok || kind != InfraPod && kind != InfraWorkload
}

// onePlaceEntity reports whether a provider entity's ID says it is a pod or a
// workload, as Dynatrace's do (CLOUD_APPLICATION_INSTANCE-1A2B, K8S_POD-1A2B).
func onePlaceEntity(id string) bool {
	i := strings.LastIndex(id, "-")
	if i <= 0 {
		return false
	}
	switch strings.ToUpper(id[:i]) {
	case "CLOUD_APPLICATION_INSTANCE", "KUBERNETES_POD", "K8S_POD",
		"CLOUD_APPLICATION", "K8S_DEPLOYMENT", "K8S_STATEFULSET", "K8S_DAEMONSET":
		return true
	}
	return false
}

// labelsDiffer reports whether a label both series have tells what they
// measured apart. The statistic is how it was measured.
func labelsDiffer(a, b Series) bool {
	if a.Measured == nil || b.Measured == nil {
		return false
	}
	for label, value := range a.Measured.Dimensions {
		if v, both := b.Measured.Dimensions[label]; both && v != value && label != "statistic" {
			return true
		}
	}
	return false
}
