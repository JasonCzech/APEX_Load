package rca

import (
	"fmt"
	"slices"
	"strings"
)

// Infrastructure types a monitor point's labels name. A workload, a pod, a
// node and a service are nodes under their own prefix; hosts and queues under
// infrastructure.
const (
	InfraWorkload = "workload"
	InfraPod      = "pod"
	InfraNode     = "node"
	InfraService  = "service"
	InfraHost     = "host"
	InfraQueue    = "queue"
)

// EdgeMeasuredBy links a dependency to a monitor source an operator bound to
// it: whatever that source measured is of the dependency. The walk ends at the
// source. What else it monitors is not followed, or a source that watches a
// whole cluster would connect everything in it.
const EdgeMeasuredBy = "measured_by"

// Provenance of edges made without a provider's topology.
const (
	ProvenanceSourceBinding = "source_binding"
	// ProvenancePodName: the workload was read from the pod's name, and was
	// measured under that name itself.
	ProvenancePodName = "pod_name"
)

// Source binding and naming limitations.
const (
	// LimitationSharedNames: monitor points named one workload, pod, node,
	// service or host in several clusters or environments.
	LimitationSharedNames            = "infrastructure_name_ambiguous"
	LimitationSourceBindingUnmatched = "source_binding_unmatched"
	LimitationSourceBindingBroad     = "source_binding_broad"
)

const (
	// MaxBoundSourcePlaces is how many workloads or hosts, or other labelled
	// things where its labels name neither, a bound source may cover and still be taken to measure one dependency closely enough for
	// high confidence.
	MaxBoundSourcePlaces = 8
	// maxNamedBindings bounds the sources a limitation names.
	maxNamedBindings = 5
)

// ExportedLabel starts the labels a target reported that Prometheus' own
// labels of the same name displaced: those are what was measured, and the
// plain ones are the exporter's.
const ExportedLabel = "exported_"

// ScopeDimensions are the labels that say which cluster or environment a name
// is of. Two values of one kind are two things of one name.
var ScopeDimensions = map[string]string{
	"cluster": "cluster", "cluster_name": "cluster", "k8s_cluster": "cluster", "k8s.cluster.name": "cluster", "k8s_cluster_name": "cluster", "kubernetes_cluster": "cluster", "orchestrator.cluster.name": "cluster",
	"environment": "environment", "env": "environment", "deployment.environment": "environment", "deployment_environment": "environment",
	"deployment.environment.name": "environment", "deployment_environment_name": "environment", "service.environment": "environment",
}

// NameScopes are the cluster and the environment a series' labels put the names
// beside them in, those that are given.
func NameScopes(dimensions map[string]string) map[string]string {
	scopes := map[string]string{}
	for kind, labels := range scopeLabels(dimensions) {
		// Two labels of one kind: the lesser name, so the order they are read in
		// does not matter.
		for _, value := range labels {
			if scopes[kind] == "" || value < scopes[kind] {
				scopes[kind] = value
			}
		}
	}
	return scopes
}

// scopeLabels are the labels of each kind of scope by key. Those a target
// reported stand before all others of the kind, which are the scraper's.
func scopeLabels(dimensions map[string]string) map[string]map[string]string {
	scopes, exported := map[string]map[string]string{}, map[string]bool{}
	for key, value := range dimensions {
		name, reported := strings.CutPrefix(strings.ToLower(key), ExportedLabel)
		kind := ScopeDimensions[name]
		if value = strings.TrimSpace(value); kind == "" || value == "" || exported[kind] && !reported {
			continue
		}
		if scopes[kind] == nil || reported && !exported[kind] {
			scopes[kind], exported[kind] = map[string]string{}, reported
		}
		scopes[kind][name] = value
	}
	return scopes
}

// PlaceNamespace qualifies a pod or a workload; it is no node of its own.
const PlaceNamespace = "namespace"

// PlaceDimensions maps the labels that name infrastructure to its types.
var PlaceDimensions = map[string]string{
	"pod": InfraPod, "pod_name": InfraPod, "kubernetes_pod_name": InfraPod, "k8s_pod_name": InfraPod, "k8s.pod.name": InfraPod, "kubernetes.pod.name": InfraPod,
	"instance": InfraHost, "host": InfraHost, "hostname": InfraHost, "host_name": InfraHost, "host.name": InfraHost,
	"node": InfraNode, "kubernetes_node": InfraNode, "k8s_node_name": InfraNode, "k8s.node.name": InfraNode, "kubernetes.node.name": InfraNode,
	"queue": InfraQueue, "queue_name": InfraQueue, "topic": InfraQueue, "destination": InfraQueue,
	"namespace": PlaceNamespace, "kubernetes_namespace": PlaceNamespace, "k8s_namespace_name": PlaceNamespace, "k8s.namespace.name": PlaceNamespace, "kubernetes.namespace": PlaceNamespace,
	"deployment": InfraWorkload, "k8s_deployment_name": InfraWorkload, "k8s.deployment.name": InfraWorkload, "kubernetes.deployment.name": InfraWorkload,
	"statefulset": InfraWorkload, "k8s_statefulset_name": InfraWorkload, "k8s.statefulset.name": InfraWorkload, "kubernetes.statefulset.name": InfraWorkload,
	"daemonset": InfraWorkload, "k8s_daemonset_name": InfraWorkload, "k8s.daemonset.name": InfraWorkload, "kubernetes.daemonset.name": InfraWorkload,
	"workload": InfraWorkload,
	// Prometheus' own service label names what was scraped, which is often an
	// exporter, so it is not one of these. The last two are what the services
	// of Jaeger and Zipkin documents are called.
	"service.name": InfraService, "service_name": InfraService, "servicename": InfraService, "process.servicename": InfraService,
}

// PartDimensions tell apart parts of one measured thing, not things: a source
// is no broader for them.
var PartDimensions = map[string]bool{
	"statistic": true, "le": true, "quantile": true, "state": true, "mode": true, "status": true, "condition": true, "phase": true, "reason": true, "code": true, "method": true,
	"cpu": true, "core": true, "cpu.mode": true, "system.cpu.state": true, "system.memory.state": true, "device": true, "interface": true, "mountpoint": true, "fstype": true, "area": true, "gc": true, "gpu": true,
}

// GraphPlacement is where one pod belongs, as the labels of one point said:
// the workload it is part of and the node it runs on, "" when not labelled.
// All are the values their nodes are named by.
type GraphPlacement struct{ Pod, Workload, Node string }

// labelled reports whether an infrastructure type has its own ID prefix.
func labelled(kind string) bool {
	return kind == InfraWorkload || kind == InfraPod || kind == InfraNode || kind == InfraService
}

// InfrastructureNodeID names something a monitor point's labels name. A
// workload's and a pod's value is <namespace>/<name>.
func InfrastructureNodeID(kind, value string) string {
	if labelled(kind) {
		return kind + ":" + value
	}
	return NodeInfrastructure + ":" + kind + ":" + value
}

// SourceNodeID is the graph node of a monitor source.
func SourceNodeID(id string) string { return sourceNodePrefix + id }

const sourceNodePrefix = "source:"

func isSourceNode(id string) bool { return strings.HasPrefix(id, sourceNodePrefix) }

// infrastructureNode reads an ID InfrastructureNodeID gave.
func infrastructureNode(id string) (kind, value string, ok bool) {
	kind, value, _ = strings.Cut(id, ":")
	if kind == NodeInfrastructure {
		kind, value, _ = strings.Cut(value, ":")
		return kind, value, kind != "" && value != "" && !labelled(kind)
	}
	return kind, value, labelled(kind) && value != ""
}

func observedInfrastructure(id string) bool {
	_, _, ok := infrastructureNode(id)
	return ok
}

// MappableNodeID reports whether an operator can decide that a dependency is a
// node: a workload, a service, a cluster node or a host. A pod is replaced by
// the next rollout, so its workload is decided on instead.
func MappableNodeID(id string) bool {
	kind, value, ok := infrastructureNode(id)
	if !ok || strings.TrimSpace(value) != value {
		return false
	}
	switch kind {
	case InfraWorkload:
		namespace, name, both := strings.Cut(value, "/")
		return both && namespace != "" && name != "" && !strings.Contains(name, "/")
	case InfraService, InfraNode, InfraHost:
		return true
	}
	return false
}

// observedNode adds a node a point's labels name.
func (b *graphBuilder) observedNode(kind, value string) string {
	return b.node(GraphNode{ID: InfrastructureNodeID(kind, value), Kind: NodeInfrastructure, Label: value, Type: kind}).ID
}

// bindSources links each dependency to the monitor sources bound to it. A
// binding names a dependency's label, else its target, else its host; the first
// that any dependency answers to counts. It says which bindings named no
// dependency of the run, and which sources cover too much to be of one.
func (b *graphBuilder) bindSources(sources []GraphSource, observations []GraphObservation) []Limitation {
	covers := map[string]int{}
	for _, o := range observations {
		covers[o.SourceID] = max(covers[o.SourceID], o.Covers)
	}
	dependencies := sortedNodeIDs(b.nodes, NodeDependency)
	var unmatched, broad []string
	for _, source := range sources {
		service := strings.TrimSpace(source.Service)
		if source.ID == "" || service == "" {
			continue
		}
		node := b.nodes[SourceNodeID(source.ID)]
		if node.Attributes == nil {
			node.Attributes = map[string]string{}
		}
		node.Attributes["service"] = service
		matched := false
		for _, answers := range []func(*GraphNode) bool{
			func(d *GraphNode) bool {
				return d.Label == CanonicalDependency(service) && bindsPort(service, d.Type, b.targets[d.ID])
			},
			func(d *GraphNode) bool {
				return slices.ContainsFunc(b.targets[d.ID], func(target string) bool { return sameTarget(service, target, d.Type) })
			},
			func(d *GraphNode) bool { return bindsHost(service, d, b.targets[d.ID]) },
		} {
			for _, id := range dependencies {
				if answers(b.nodes[id]) {
					matched = true
					b.edge(GraphEdge{Kind: EdgeMeasuredBy, From: id, To: node.ID, Confidence: ConfidenceExplicit, Provenance: ProvenanceSourceBinding, Used: true})
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			unmatched = append(unmatched, fmt.Sprintf("%s (%s)", node.Label, service))
			continue
		}
		if n := covers[source.ID]; n > MaxBoundSourcePlaces {
			b.broad[node.ID] = n
			broad = append(broad, fmt.Sprintf("%s (%s, %d)", node.Label, service, n))
		}
	}
	var out []Limitation
	if unmatched = uniqueSorted(unmatched); len(unmatched) > 0 {
		out = append(out, Limitation{Code: LimitationSourceBindingUnmatched, Detail: fmt.Sprintf("%d monitor sources are bound to a dependency the run did not record, so what they measured is not connected through the binding: %s", len(unmatched), nameBindings(unmatched))})
	}
	if broad = uniqueSorted(broad); len(broad) > 0 {
		out = append(out, Limitation{Code: LimitationSourceBindingBroad, Detail: fmt.Sprintf("%d monitor sources bound to one dependency cover more than %d workloads, hosts or other labelled things, so the binding alone allows at most medium confidence: %s", len(broad), MaxBoundSourcePlaces, nameBindings(broad))})
	}
	return out
}

// shareNames marks the nodes that stand for several things of one name.
func (b *graphBuilder) shareNames(ids []string) (Limitation, bool) {
	var named []string
	for _, id := range ids {
		if b.nodes[id] != nil {
			b.shared[id] = true
			named = append(named, id)
		}
	}
	if len(named) == 0 {
		return Limitation{}, false
	}
	return Limitation{Code: LimitationSharedNames, Detail: fmt.Sprintf("%d names were measured in more than one cluster or environment and cannot be told apart, so what only they connect has at most medium confidence; restrict the queries to the run's own: %s", len(named), nameBindings(uniqueSorted(named)))}, true
}

// apart is what the walk reaches without passing through, or ending at, a node
// that stands for several things.
func (w symptomWalk) apart(reached map[string]bool) map[string]bool {
	if len(w.shared) == 0 {
		return reached
	}
	return w.reachBy(w.start, func(id string) []string {
		return slices.DeleteFunc(slices.Clone(w.following(id)), func(to string) bool { return w.shared[to] })
	})
}

func nameBindings(names []string) string {
	if len(names) <= maxNamedBindings {
		return strings.Join(names, "; ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:maxNamedBindings], "; "), len(names)-maxNamedBindings)
}

// bindsHost reports whether a binding names the host of a dependency the run
// called by targets. One that names a port, a dependency type or an operation
// names only what is on that port, of that type or that operation.
func bindsHost(service string, d *GraphNode, targets []string) bool {
	host := d.Attributes["host"]
	if host == "" || DependencyHost(untyped(service, d.Type)) != host {
		return false
	}
	// What follows a # in a URL is no operation.
	if at, operation, named := strings.Cut(service, "#"); named && !strings.Contains(at, "/") {
		if _, called, _ := strings.Cut(d.Label, "#"); called != operation {
			return false
		}
	}
	return bindsPort(service, d.Type, targets)
}

// bindsPort reports whether a binding names no port, or one a target is on. A
// web target without a port is on 80 or 443, which it does not say; another
// type's may be on any.
func bindsPort(service, kind string, targets []string) bool {
	bound := targetPort(untyped(service, kind))
	return bound == "" || slices.ContainsFunc(targets, func(target string) bool {
		port := targetPort(target)
		return port == bound || port == "" && (!webDependency(kind) || bound == "80" || bound == "443")
	})
}

// untyped is a binding without the dependency type it may begin with. The scheme
// of a URL is none.
func untyped(service, kind string) string {
	if rest, typed := strings.CutPrefix(service, kind+":"); typed && kind != "" && !strings.HasPrefix(rest, "//") {
		return rest
	}
	return service
}

// sameTarget reports whether a binding is a target as a call named it. The case of
// a web host does not count; that of an operation, a topic or a queue does.
func sameTarget(service, target, kind string) bool {
	if service == target {
		return true
	}
	if !webDependency(kind) && kind != "grpc" {
		return false
	}
	bound, operation, _ := strings.Cut(service, "#")
	called, of, _ := strings.Cut(target, "#")
	return operation == of && strings.EqualFold(bound, called)
}

// targetPort is the port a target names, or "".
func targetPort(target string) string {
	if i := strings.Index(target, "://"); i >= 0 {
		target = target[i+3:]
	}
	if i := strings.IndexAny(target, "/?#"); i >= 0 {
		target = target[:i]
	}
	if i := strings.LastIndex(target, "@"); i >= 0 {
		target = target[i+1:]
	}
	i := strings.LastIndex(target, ":")
	if i < 0 || strings.Count(target, ":") > 1 && !strings.HasSuffix(target[:i], "]") {
		return ""
	}
	return target[i+1:]
}

// placePods links pods to the workload they are part of and the node they run
// on. A pod whose points name no workload is placed by its name, only in a
// workload that was measured, or that an operator mapped, under that name.
func (b *graphBuilder) placePods(observations []GraphObservation) {
	placed := map[string]bool{}
	for _, o := range observations {
		for _, p := range o.Placements {
			pod := InfrastructureNodeID(InfraPod, p.Pod)
			if p.Pod == "" || b.nodes[pod] == nil {
				continue
			}
			if workload := InfrastructureNodeID(InfraWorkload, p.Workload); p.Workload != "" && b.nodes[workload] != nil {
				placed[pod] = true
				b.edge(GraphEdge{Kind: EdgeContains, From: workload, To: pod, Confidence: ConfidenceProvider, Provenance: ProvenanceMonitorPoints, Used: true})
			}
			if node := InfrastructureNodeID(InfraNode, p.Node); p.Node != "" && b.nodes[node] != nil {
				b.edge(GraphEdge{Kind: EdgeSharesInfrastructure, From: pod, To: node, Confidence: ConfidenceProvider, Provenance: ProvenanceMonitorPoints, Used: true})
			}
		}
	}
	for _, id := range sortedNodeIDs(b.nodes, NodeInfrastructure) {
		kind, value, _ := infrastructureNode(id)
		namespace, pod, both := strings.Cut(value, "/")
		if kind != InfraPod || !both || placed[id] {
			continue
		}
		for _, name := range PodWorkloads(pod) {
			if workload := InfrastructureNodeID(InfraWorkload, namespace+"/"+name); b.nodes[workload] != nil {
				b.edge(GraphEdge{Kind: EdgeContains, From: workload, To: id, Confidence: ConfidenceProvider, Provenance: ProvenancePodName, Used: true})
				break
			}
		}
	}
}

// PodWorkloads are the workloads a pod's name may be of, the likeliest first:
// a Deployment's pods end in its ReplicaSet's hash and five characters, a
// DaemonSet's in five characters, a StatefulSet's in an ordinal.
func PodWorkloads(pod string) []string {
	var out []string
	rest, last, ok := cutLast(pod)
	if !ok {
		return nil
	}
	if len(last) == 5 && generated(last) {
		if deployment, hash, ok := cutLast(rest); ok && len(hash) >= 6 && len(hash) <= 10 && generated(hash) {
			out = append(out, deployment)
		}
		out = append(out, rest)
	}
	if strings.Trim(last, "0123456789") == "" && len(last) <= 5 && !slices.Contains(out, rest) {
		out = append(out, rest)
	}
	return out
}

func cutLast(name string) (before, after string, ok bool) {
	i := strings.LastIndex(name, "-")
	if i <= 0 || i == len(name)-1 {
		return "", "", false
	}
	return name[:i], name[i+1:], true
}

// generated reports whether Kubernetes could have generated a suffix: it uses
// no vowels and none of 0, 1 and 3.
func generated(suffix string) bool {
	return strings.Trim(suffix, "bcdfghjklmnpqrstvwxz2456789") == ""
}

// clusterService reads a host as an in-cluster DNS name: <service>,
// <service>.<namespace> or <service>.<namespace>.svc and what follows it,
// with a StatefulSet pod's name perhaps in front. namespace is "" when the
// host does not say.
func clusterService(host string) (name, namespace string) {
	parts := strings.Split(strings.TrimSuffix(host, "."), ".")
	if i := slices.Index(parts, "svc"); i >= 2 {
		return parts[i-2], parts[i-1]
	}
	switch len(parts) {
	case 1:
		return parts[0], ""
	case 2:
		return parts[0], parts[1]
	}
	return "", ""
}

// placeCandidates index what monitor points' labels named, by the names a
// dependency's host may use for it.
type placeCandidates struct {
	// hosts are hosts, cluster nodes and services by name; workloads are by
	// <namespace>/<name> and by name.
	hosts, workloads map[string][]string
}

func (b *graphBuilder) placeCandidates() placeCandidates {
	c := placeCandidates{hosts: map[string][]string{}, workloads: map[string][]string{}}
	for id, n := range b.nodes {
		kind, value, ok := infrastructureNode(id)
		if n.Kind != NodeInfrastructure || !ok || !MappableNodeID(id) {
			continue
		}
		value = strings.ToLower(value)
		if kind == InfraWorkload {
			_, name, _ := strings.Cut(value, "/")
			c.workloads[value] = append(c.workloads[value], id)
			c.workloads[name] = append(c.workloads[name], id)
			continue
		}
		c.hosts[value] = append(c.hosts[value], id)
	}
	return c
}

// of are the nodes a dependency's host may be. A topic or a queue has a name,
// not a host, and is no workload.
func (c placeCandidates) of(host, dependencyType string) []string {
	for _, word := range []string{"kafka", "topic", "queue", "consumer_group", "hub"} {
		if strings.Contains(strings.ToLower(dependencyType), word) {
			return nil
		}
	}
	out := slices.Clone(c.hosts[host])
	name, namespace := clusterService(host)
	if name == "" {
		return out
	}
	if namespace == "" {
		return append(out, c.workloads[name]...)
	}
	out = append(out, c.workloads[namespace+"/"+name]...)
	// A service name comes without its namespace.
	for _, id := range c.hosts[name] {
		if strings.HasPrefix(id, InfraService+":") && strings.Contains(host, ".svc") {
			out = append(out, id)
		}
	}
	return out
}

// looselyConnected reports whether what connects a series to the symptom may
// be of something else, and why that limits it: only a source that covers many
// workloads or hosts; for an event, only its source, whose watch is as wide as
// its scope whatever few events it saw; or only a name several things have.
// apart is what is reached without those names.
func (w graphWalker) looselyConnected(s Series, evidence string, reached, apart map[string]bool) (string, bool) {
	covers, bound, shared := 0, false, ""
	for _, n := range seriesNodes(s) {
		n = w.graph.Resolve(n)
		switch {
		case !reached[n]:
		case !apart[n]:
			shared = n
		case w.broad[n] > 0:
			covers = w.broad[n]
		case isSourceNode(n) && providerEvent(s, evidence):
			bound = true
		default:
			return "", false
		}
	}
	switch {
	case covers > 0:
		return fmt.Sprintf("only its monitor source's binding connects %s, and that source covers %d workloads, hosts or other labelled things, not just this dependency's", s.ID, covers), true
	case bound:
		return fmt.Sprintf("only its monitor source's binding connects %s: the event names nothing this dependency is known to be, and the source watches more than what had events", s.ID), true
	case shared != "":
		return fmt.Sprintf("%s is connected only through names measured in more than one cluster or environment, so it may be another's", s.ID), true
	}
	return "", false
}
