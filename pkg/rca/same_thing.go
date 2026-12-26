package rca

import (
	"maps"
	"slices"
	"strings"
)

// place is what two series both name.
type place int

const (
	// noPlace: nothing, though one of them names something.
	noPlace place = iota
	// sourcePlace: neither names anything, so only their source can be common.
	sourcePlace
	// severalPlace: a node several measured things may be on or behind, such as
	// a host, a cluster node, a service, a queue, any other provider entity, or
	// one of the run's own.
	severalPlace
	// onePlace: a pod or a workload, which is one thing but for what the
	// series' labels say.
	onePlace
)

// difference is how much the labels two series both have tell them apart.
type difference int

const (
	noDifference difference = iota
	// scraperDiffers: only in who measured, as two exporters of one pod do.
	scraperDiffers
	// measuredDiffers: in what was measured.
	measuredDiffers
)

// likeness is all that decides whether two series measure one thing.
type likeness struct {
	// apart: they name two clusters, pods or workloads.
	apart bool
	place place
	// shared: several things have the name of the place (localhost, a pod of
	// two clusters), and nothing says that both series mean one of them.
	shared    bool
	oneSource bool
	labels    difference
}

// one is the decision: a pod or a workload is one thing unless the labels name
// two things measured there; anywhere else, and where several have the name,
// any label tells two things apart. A shared name, or none, shows nothing
// across sources.
func (l likeness) one() bool {
	switch {
	case l.apart || l.place == noPlace:
		return false
	case l.place == sourcePlace || l.shared:
		return l.oneSource && l.labels == noDifference
	case l.place == onePlace:
		return l.labels != measuredDiffers
	}
	return l.labels == noDifference
}

// sameThing reports whether two series measure one thing. The most specific
// thing both name decides: a pod, else a workload, else any other node, else,
// where neither names one, their source.
func sameThing(a, b Series, graph Graph) bool {
	if a.Measured == nil {
		a.Measured = &Measured{}
	}
	if b.Measured == nil {
		b.Measured = &Measured{}
	}
	labels, others := a.Measured.Dimensions, b.Measured.Dimensions
	apart, oneCluster := compareScopes(labels, others)
	base := likeness{apart: apart, oneSource: a.Measured.Source != "" && a.Measured.Source == b.Measured.Source}
	stands := func(id string) bool { return graph.walk != nil && graph.walk.shared[id] }
	of, other := namedNodes(a, graph), namedNodes(b, graph)
	if len(of) == 0 && len(other) == 0 {
		base.place, base.labels = sourcePlace, compareLabels(labels, others, "")
		return base.one()
	}
	for _, kind := range []string{InfraPod, InfraWorkload} {
		n, m, compared := commonPlace(kind, of, other)
		if !compared {
			continue
		}
		l := base
		l.place, l.labels = onePlace, compareLabels(labels, others, kind)
		ambiguous := n != "" && severalNamespaces(n, m, graph)
		l.apart = l.apart || n == "" || ambiguous && n != m
		// One cluster has one pod or workload of a name in a namespace.
		l.shared = ambiguous || !oneCluster && (stands(n) || stands(m))
		return l.one()
	}
	return slices.ContainsFunc(of, func(n string) bool {
		if !slices.Contains(other, n) {
			return false
		}
		l := base
		l.place, l.shared, l.labels = severalPlace, stands(n), compareLabels(labels, others, "")
		return l.one()
	})
}

// namedNodes are the nodes a series names, but for its source.
func namedNodes(s Series, graph Graph) []string {
	var out []string
	for _, n := range seriesNodes(s) {
		if n = graph.Resolve(n); !isSourceNode(n) {
			out = append(out, n)
		}
	}
	return out
}

// commonPlace finds the pod, or the workload, two series' nodes both name, as
// each names it. Only names of one form are compared: labels and each type of a
// provider's entity name the same pod differently. compared is false where they
// have no form in common; the names are "" where those of any form differ. An
// entity, which is one thing's alone, stands before a name. The nodes are read,
// not the labels, whose pod may be the exporter's.
func commonPlace(kind string, a, b []string) (n, m string, compared bool) {
	of, other := placeForms(kind, a), placeForms(kind, b)
	for form, names := range of {
		if len(other[form]) == 0 {
			continue
		}
		x, y := commonName(names, other[form])
		if x == "" {
			return "", "", true
		}
		if !compared || form != kind {
			n, m = x, y
		}
		compared = true
	}
	return n, m, compared
}

// commonName finds a name in both lists, else a pod only one of them gives with
// its namespace.
func commonName(a, b []string) (n, m string) {
	for _, n := range a {
		if slices.Contains(b, n) {
			return n, n
		}
	}
	for _, n := range a {
		for _, m := range b {
			if mayBeOnePod(n, m) {
				return n, m
			}
		}
	}
	return "", ""
}

// placeForms are the nodes that name a pod, or a workload, by how they do: by
// labels (the kind itself), or as one type of a provider's entity.
func placeForms(kind string, nodes []string) map[string][]string {
	out := map[string][]string{}
	for _, id := range nodes {
		form := ""
		if entity, ok := strings.CutPrefix(id, entityNodePrefix); ok {
			_, entity, _ = strings.Cut(entity, ":")
			if entityPlace(entity) == kind {
				form = id[:strings.LastIndex(id, "-")]
			}
		} else if named, _, ok := infrastructureNode(id); ok && named == kind {
			form = kind
		}
		if form != "" {
			out[form] = append(out[form], id)
		}
	}
	return out
}

// entityPlace is InfraPod or InfraWorkload for a provider entity whose ID says
// it is one, as Dynatrace's do (CLOUD_APPLICATION_INSTANCE-1A2B, K8S_POD-1A2B);
// else "".
func entityPlace(id string) string {
	i := strings.LastIndex(id, "-")
	if i <= 0 {
		return ""
	}
	switch strings.ToUpper(id[:i]) {
	case "CLOUD_APPLICATION_INSTANCE", "KUBERNETES_POD", "K8S_POD":
		return InfraPod
	case "CLOUD_APPLICATION", "K8S_DEPLOYMENT", "K8S_STATEFULSET", "K8S_DAEMONSET":
		return InfraWorkload
	}
	return ""
}

// mayBeOnePod reports whether two pods labels name have one name, and only one
// of them a namespace.
func mayBeOnePod(a, b string) bool {
	name, namespace, ok := podName(a)
	other, otherNamespace, otherOK := podName(b)
	return ok && otherOK && name == other && (namespace == "") != (otherNamespace == "")
}

// podName reads a pod's node that labels name.
func podName(id string) (name, namespace string, ok bool) {
	kind, value, ok := infrastructureNode(id)
	if !ok || kind != InfraPod {
		return "", "", false
	}
	if namespace, name, both := strings.Cut(value, "/"); both {
		return name, namespace, true
	}
	return value, "", true
}

// severalNamespaces reports whether one of two names of a pod has no namespace
// while pods of that name were measured in several, so it may be any of them.
func severalNamespaces(a, b string, graph Graph) bool {
	name, namespace, ok := podName(a)
	_, other, _ := podName(b)
	if !ok || namespace != "" && other != "" {
		return false
	}
	namespace += other
	for id := range graph.walkable().kinds {
		if n, in, ok := podName(id); ok && n == name && in != "" && in != namespace {
			if namespace != "" {
				return true
			}
			namespace = in
		}
	}
	return false
}

// compareScopes reports whether two series' labels name different clusters or
// environments, and whether they name one cluster. Labels of one key are
// compared where both have one, and else the names whatever their keys.
func compareScopes(a, b map[string]string) (differ, oneCluster bool) {
	other := scopeLabels(b)
	for kind, labels := range scopeLabels(a) {
		if len(other[kind]) == 0 {
			continue
		}
		common := false
		for key, value := range labels {
			v, both := other[kind][key]
			if both && v != value {
				return true, false
			}
			for _, v := range other[kind] {
				common = common || v == value
			}
		}
		if !common {
			return true, false
		}
		oneCluster = oneCluster || kind == "cluster"
	}
	return false, oneCluster
}

// scraperDimensions say who measured, not what: Prometheus' and its operator's
// own labels, and OpenTelemetry's of the instrumentation. Those a target
// reported itself (exported_job) are its own.
var scraperDimensions = map[string]bool{
	"job": true, "service": true, "endpoint": true, "exporter": true, "metrics_path": true, "scrape_job": true,
	"prometheus": true, "prometheus_replica": true, "otel_scope_name": true, "otel_scope_version": true,
}

// compareLabels says how far the labels both series have tell them apart,
// where both name a pod or a workload (kind), or neither (""). Labels of a part
// of one thing, or of a cluster (compareScopes), do not.
func compareLabels(a, b map[string]string, kind string) difference {
	out := noDifference
	others := targetLabels(b)
	oneJob := a["job"] != "" && a["job"] == b["job"]
	for label, value := range targetLabels(a) {
		other, both := others[label]
		if !both || other == value || PartDimensions[label] || ScopeDimensions[label] != "" {
			continue
		}
		if !saysWhoMeasured(label, value, other, kind, oneJob) {
			return measuredDiffers
		}
		out = scraperDiffers
	}
	return out
}

// targetLabels are a series' labels by lower-case name, those a target
// reported in place of the scraper's of the same name.
func targetLabels(dimensions map[string]string) map[string]string {
	out := make(map[string]string, len(dimensions))
	exported := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(dimensions)) {
		value := strings.TrimSpace(dimensions[key])
		if value == "" {
			continue
		}
		name, reported := strings.CutPrefix(strings.ToLower(key), ExportedLabel)
		if reported && scraperDimensions[name] {
			name = ExportedLabel + name
		}
		if reported || !exported[name] {
			out[name], exported[name] = value, reported
		}
	}
	return out
}

// saysWhoMeasured reports whether a label that differs between two series of
// one pod or workload tells only their exporters apart. The nodes have compared
// what names the pod or the workload. A pod runs on one node, so another is the
// exporter's; a workload's replicas run on several. An address is of what was
// measured (an exporter of several databases, a replica) unless only its port
// differs, or its port does too and no job says that one exporter measured both.
func saysWhoMeasured(label, value, other, kind string, oneJob bool) bool {
	switch PlaceDimensions[label] {
	case InfraPod, InfraWorkload, PlaceNamespace:
		return true
	case InfraNode:
		return kind == InfraPod
	case InfraHost:
		if host := DependencyHost(value); host != "" && host == DependencyHost(other) {
			return true
		}
		port, otherPort := targetPort(value), targetPort(other)
		return !oneJob && port != "" && otherPort != "" && port != otherPort
	}
	return scraperDimensions[label]
}
