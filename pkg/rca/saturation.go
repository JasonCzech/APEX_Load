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
// Two pods are two things whatever they share: the replicas of a workload are.
// One pod may be named with its namespace by one series and without by the
// other (mayBeOnePod): that is a node both name too, unless pods of that name
// were measured in several namespaces, or the two in different clusters, which
// shared names do not show for two nodes.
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
	if podsDiffer(of, other) {
		return false
	}
	stands := func(n string) bool { return graph.walk != nil && graph.walk.shared[n] }
	return slices.ContainsFunc(of, func(n string) bool {
		return slices.ContainsFunc(other, func(m string) bool {
			if n != m && (!mayBeOnePod(n, m) || severalNamespaces(n, m, graph) || scopesDiffer(a, b)) {
				return false
			}
			shared := stands(n) || stands(m)
			return (!shared || oneSource) && (!shared && !severalThings(n) || !labelsDiffer(a, b))
		})
	})
}

// severalThings reports whether several measured things, such as two
// databases, may be on or behind one node. Only a pod and a workload are one
// thing by themselves, named by labels or as a provider's entity, and a
// workload only where no two pods of it are named (podsDiffer):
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
		pod, workload := placeEntity(entity)
		return !pod && !workload
	}
	kind, _, ok := infrastructureNode(id)
	return !ok || kind != InfraPod && kind != InfraWorkload
}

// placeEntity reports whether a provider entity's ID says it is a pod or a
// workload, as Dynatrace's do (CLOUD_APPLICATION_INSTANCE-1A2B, K8S_POD-1A2B).
func placeEntity(id string) (pod, workload bool) {
	i := strings.LastIndex(id, "-")
	if i <= 0 {
		return false, false
	}
	switch strings.ToUpper(id[:i]) {
	case "CLOUD_APPLICATION_INSTANCE", "KUBERNETES_POD", "K8S_POD":
		return true, false
	case "CLOUD_APPLICATION", "K8S_DEPLOYMENT", "K8S_STATEFULSET", "K8S_DAEMONSET":
		return false, true
	}
	return false, false
}

// podsDiffer reports whether two series' nodes name pods and none in common.
// Only names of one form are compared: a pod's labels and each type of a
// provider's entity name the same pod differently. The nodes are read, not the
// labels, whose pod may be the exporter's.
func podsDiffer(a, b []string) bool {
	pods := func(nodes []string) map[string][]string {
		out := map[string][]string{}
		for _, n := range nodes {
			form := podForm(n)
			if form == "" {
				continue
			}
			out[form] = append(out[form], n)
		}
		return out
	}
	of, other := pods(a), pods(b)
	differ := false
	for form, names := range of {
		if len(other[form]) == 0 {
			continue
		}
		if slices.ContainsFunc(names, func(n string) bool {
			return slices.ContainsFunc(other[form], func(m string) bool { return mayBeOnePod(n, m) })
		}) {
			return false
		}
		differ = true
	}
	return differ
}

// podForm is how a node names a pod: by labels, or as one type of a provider's
// entity; "" for a node that is no pod.
func podForm(id string) string {
	if entity, ok := strings.CutPrefix(id, entityNodePrefix); ok {
		_, entity, _ = strings.Cut(entity, ":")
		if pod, _ := placeEntity(entity); pod {
			return id[:strings.LastIndex(id, "-")]
		}
		return ""
	}
	if kind, _, ok := infrastructureNode(id); ok && kind == InfraPod {
		return InfraPod
	}
	return ""
}

// mayBeOnePod reports whether two nodes may be one pod: they are one node or,
// where only one of them has a namespace, have one name.
func mayBeOnePod(a, b string) bool {
	form := podForm(a)
	if form == "" || form != podForm(b) {
		return false
	}
	if a == b {
		return true
	}
	name, qualified := podName(a)
	otherName, otherQualified := podName(b)
	return form == InfraPod && qualified != otherQualified && name == otherName
}

// podName reads the name of a pod labels name, and whether its namespace is
// given too.
func podName(id string) (name string, qualified bool) {
	_, value, _ := infrastructureNode(id)
	if _, name, qualified = strings.Cut(value, "/"); qualified {
		return name, true
	}
	return value, false
}

// severalNamespaces reports whether pods of the name two nodes have were
// measured in several namespaces, so the node without one may be any of them.
func severalNamespaces(a, b string, graph Graph) bool {
	name, _ := podName(a)
	for id := range graph.walkable().kinds {
		if podForm(id) != InfraPod || id == a || id == b {
			continue
		}
		if other, qualified := podName(id); qualified && other == name {
			return true
		}
	}
	return false
}

// scopesDiffer reports whether two series' labels name different clusters or
// environments.
func scopesDiffer(a, b Series) bool {
	if a.Measured == nil || b.Measured == nil {
		return false
	}
	other := NameScopes(b.Measured.Dimensions)
	for kind, value := range NameScopes(a.Measured.Dimensions) {
		if other[kind] != "" && other[kind] != value {
			return true
		}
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
