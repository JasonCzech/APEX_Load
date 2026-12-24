package api

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/rca"
)

// exportedLabel starts the labels a target reported; see rca.ExportedLabel.
const exportedLabel = rca.ExportedLabel

// pointPlaces is what a point's labels say it measures, as the values the
// graph names nodes by.
type pointPlaces struct {
	workload, pod string
	// node is where the pod runs, or what was measured when no pod is named.
	node            string
	services        []string
	hosts, queues   []string
	measuresTheNode bool
}

// labelledThing is a point's labels without those that only name a part of
// what it measures, "" when nothing is left. It counts what a source covers
// where the labels name no workload or host.
func labelledThing(dimensions map[string]string) string {
	var out []string
	for _, key := range slices.Sorted(maps.Keys(dimensions)) {
		if value := strings.TrimSpace(dimensions[key]); value != "" && !rca.PartDimensions[strings.ToLower(key)] {
			out = append(out, key+"\x00"+value)
		}
	}
	return strings.Join(out, "\x00")
}

// placesOf reads a point's dimensions. A pod or a workload is what the point
// measures; the host and the node beside it are then the exporter's, or shared
// with every other pod there, and do not say what the point is of. A pod whose
// name is not of the workload beside it is the exporter's too (kube-state-metrics
// reports on every workload): placed there, it would join them all.
func placesOf(dimensions map[string]string) pointPlaces {
	named := map[string][]string{}
	for _, key := range slices.Sorted(maps.Keys(dimensions)) {
		name := strings.ToLower(key)
		if dimensions[exportedLabel+name] != "" {
			continue
		}
		kind, ok := rca.PlaceDimensions[strings.TrimPrefix(name, exportedLabel)]
		if !ok {
			continue
		}
		value := strings.TrimSpace(dimensions[key])
		if kind == rca.InfraHost {
			value = rca.DependencyHost(value)
		}
		if value != "" && !slices.Contains(named[kind], value) {
			named[kind] = append(named[kind], value)
		}
	}
	first := func(kind string) string {
		if values := named[kind]; len(values) > 0 {
			return values[0]
		}
		return ""
	}
	p := pointPlaces{pod: first(rca.InfraPod), node: first(rca.InfraNode), services: named[rca.InfraService], queues: named[rca.InfraQueue]}
	if namespace := first(rca.PlaceNamespace); namespace != "" {
		if p.pod != "" {
			p.pod = namespace + "/" + p.pod
		}
		// Without a namespace the label may be of something else, such as a
		// model's deployment.
		if workload := first(rca.InfraWorkload); workload != "" {
			p.workload = namespace + "/" + workload
			if p.pod != "" && !podOfWorkload(strings.TrimPrefix(p.pod, namespace+"/"), workload) {
				p.pod = ""
			}
		}
	}
	if p.pod == "" && p.workload == "" {
		p.hosts, p.measuresTheNode = named[rca.InfraHost], p.node != ""
	}
	return p
}

func podOfWorkload(pod, workload string) bool {
	return strings.HasPrefix(pod, workload+"-") || slices.Contains(rca.PodWorkloads(pod), workload)
}

// each calls f with each thing the point measures, by infrastructure type.
func (p pointPlaces) each(f func(kind, value string)) {
	for _, host := range p.hosts {
		f(rca.InfraHost, host)
	}
	if p.measuresTheNode {
		f(rca.InfraNode, p.node)
	}
	if p.pod != "" {
		f(rca.InfraPod, p.pod)
	}
	for _, queue := range p.queues {
		f(rca.InfraQueue, queue)
	}
	for _, service := range p.services {
		f(rca.InfraService, service)
	}
	if p.workload != "" {
		f(rca.InfraWorkload, p.workload)
	}
}

// covered names what a point is of, to count how much its source covers: a
// workload, read from the pod's name where only that is given, or a service;
// else a host. Every replica of a workload is that workload.
func (p pointPlaces) covered(provider analysis.ProviderMeasurement) (workload, host string) {
	switch {
	case p.workload != "":
		return p.workload, ""
	case p.pod != "":
		namespace, pod, both := strings.Cut(p.pod, "/")
		if !both {
			namespace, pod = "", p.pod
		}
		if names := rca.PodWorkloads(pod); len(names) > 0 {
			pod = names[0]
		}
		return namespace + "/" + pod, ""
	case len(p.services) > 0:
		return p.services[0], ""
	}
	for _, key := range slices.Sorted(maps.Keys(provider.EntityIDs)) {
		value := strings.TrimSpace(provider.EntityIDs[key])
		name := strings.ToLower(key)
		switch {
		case value == "" || key == providerSeriesEntityKey:
		case strings.Contains(name, "service"), name == "tier", strings.Contains(name, "process_group"), strings.Contains(name, "cloud_application"):
			return key + ":" + value, ""
		case host == "" && (strings.Contains(name, "host") || name == "node"):
			host = value
		}
	}
	switch {
	case host != "":
	case len(p.hosts) > 0:
		host = p.hosts[0]
	case p.measuresTheNode:
		host = p.node
	}
	return "", host
}

// rcaSourceBindings are the dependencies the run's monitor sources were bound
// to, by source. A run archived before its manifest said so has them in the
// evidence revision, from its frozen monitor jobs.
func rcaSourceBindings(manifest *RunArchiveManifest, sources []rcaEvidenceSource) map[string]string {
	out := map[string]string{}
	bind := func(source, service string) {
		if service = strings.TrimSpace(service); source != "" && service != "" && out[source] == "" {
			out[source] = service
		}
	}
	for _, coverage := range manifest.MonitorCoverage {
		bind(coverage.SourceID, coverage.Service)
	}
	for _, source := range sources {
		bind(source.SourceID, source.Service)
	}
	return out
}

// attachBoundSources adds to each monitored series of a bound source that
// source's node, after whatever its labels named.
func attachBoundSources(series []rca.Series, bindings map[string]string) {
	for i := range series {
		if s := &series[i]; s.Kind == rca.SeriesProvider && s.Measured != nil && bindings[s.Measured.Source] != "" {
			s.Nodes = append(slices.Clone(s.Nodes), rca.SourceNodeID(s.Measured.Source))
		}
	}
}

// rcaSourcesDigest identifies the frozen monitor sources for evidence reuse.
func rcaSourcesDigest(sources []rcaEvidenceSource) string {
	if len(sources) == 0 {
		return ""
	}
	body, _ := json.Marshal(sources)
	return sha256BytesHex(body)
}
