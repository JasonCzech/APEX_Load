package rca

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// placesFixture is hypothesisFixture's checkout symptom and CPU onset, with the
// CPU measured by one Prometheus source, on what nodes name, and a second
// dependency only another transaction calls.
func placesFixture(cpuOnset time.Duration, service string, covers int, nodes ...string) ([]Anomaly, []Series, GraphInput) {
	anomalies, series, _ := hypothesisFixture(cpuOnset, 10*time.Second, false)
	series[1].ID, series[1].Nodes = "monitor/prometheus/prom/cpu/abc", nodes
	anomalies[1].Series = series[1].ID
	input := GraphInput{
		Calls: []GraphCall{
			{Transaction: "checkout", Action: "GET /cart", DependencyType: "http", Target: "api.shop.local"},
			{Transaction: "browse", Action: "GET /search", DependencyType: "http", Target: "search.shop.local"},
		},
		Sources:      []GraphSource{{ID: "prom", Provider: "prometheus", Label: "cluster metrics", Service: service}},
		Observations: []GraphObservation{{SourceID: "prom", Provider: "prometheus", Covers: covers}},
	}
	if service != "" {
		series[1].Nodes = append(slices.Clone(nodes), SourceNodeID("prom"))
	}
	return anomalies, series, input
}

func placesHypothesis(t *testing.T, anomalies []Anomaly, series []Series, input GraphInput) (*Hypothesis, []Limitation) {
	t.Helper()
	graph, limitations := BuildGraph(input, nil)
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	h := hypothesisFor(hypotheses, "resource_pressure")
	if h == nil {
		t.Fatalf("%+v", hypotheses)
	}
	return h, limitations
}

func TestSourceBindingConnectsWhatTheSourceMeasured(t *testing.T) {
	const before, during = 7 * time.Minute, 10 * time.Minute
	for name, c := range map[string]struct {
		onset      time.Duration
		service    string
		covers     int
		confidence string
		limitation string
	}{
		"unbound":                {before, "", 1, ConfidenceLow, ""},
		"bound, order unknown":   {during, "http:api.shop.local", 1, ConfidenceMedium, ""},
		"bound and preceding":    {before, "http:api.shop.local", 1, ConfidenceHigh, ""},
		"by target":              {before, "api.shop.local", 1, ConfidenceHigh, ""},
		"by host":                {before, "https://API.shop.local:443/health", MaxBoundSourcePlaces, ConfidenceHigh, ""},
		"covers too much":        {before, "http:api.shop.local", MaxBoundSourcePlaces + 1, ConfidenceMedium, LimitationSourceBindingBroad},
		"names nothing":          {before, "ledger", 1, ConfidenceLow, LimitationSourceBindingUnmatched},
		"another's dependency":   {before, "http:search.shop.local", 1, ConfidenceLow, ""},
		"another type, one host": {before, "grpc:api.shop.local", 1, ConfidenceLow, LimitationSourceBindingUnmatched},
	} {
		t.Run(name, func(t *testing.T) {
			anomalies, series, input := placesFixture(c.onset, c.service, c.covers)
			h, limitations := placesHypothesis(t, anomalies, series, input)
			if h.Confidence != c.confidence {
				t.Fatalf("%s %v", h.Confidence, h.ConfidenceReasons)
			}
			for _, code := range []string{LimitationSourceBindingBroad, LimitationSourceBindingUnmatched} {
				if hasLimitation(limitations, code) != (code == c.limitation) {
					t.Fatalf("%+v", limitations)
				}
			}
			want := []string{TransactionNodeID("checkout"), ActionNodeID("GET /cart"), DependencyNodeID("http:api.shop.local"), SourceNodeID("prom")}
			if c.confidence == ConfidenceLow {
				want = nil
			}
			if !slices.Equal(h.Path, want) {
				t.Fatalf("path %v", h.Path)
			}
		})
	}
}

func TestNoSourceConnectsTwoDependencies(t *testing.T) {
	// One source watches the pods of both dependencies' workloads, on one
	// cluster node. Search's pod runs hot, and only browse calls search.
	labels := func(input *GraphInput) {
		input.Observations = []GraphObservation{{SourceID: "prom", Provider: "prometheus", Covers: 2,
			Infrastructure: map[string][]string{InfraPod: {"shop/api-0", "shop/search-0"}, InfraWorkload: {"shop/api", "shop/search"}, InfraNode: {"node-a"}},
			Placements:     []GraphPlacement{{Pod: "shop/api-0", Node: "node-a"}, {Pod: "shop/search-0", Node: "node-a"}}}}
		input.Mappings = []GraphMapping{{ID: "m", Revision: 1, Dependency: "http:api.shop.local", NodeID: "workload:shop/api", Decision: MappingApproved}}
	}
	anomalies, series, input := placesFixture(7*time.Minute, "", 2, InfrastructureNodeID(InfraPod, "shop/search-0"))
	labels(&input)
	if h, _ := placesHypothesis(t, anomalies, series, input); h.Confidence != ConfidenceLow || len(h.Path) != 0 {
		t.Fatalf("search explains checkout: %s %v", h.Confidence, h.Path)
	}
	// Bound to search, the same source still says nothing of checkout, though
	// it also monitors what checkout calls.
	anomalies, series, input = placesFixture(7*time.Minute, "http:search.shop.local", 2, InfrastructureNodeID(InfraPod, "shop/search-0"))
	labels(&input)
	if h, _ := placesHypothesis(t, anomalies, series, input); h.Confidence != ConfidenceLow || len(h.Path) != 0 {
		t.Fatalf("a source led on: %s %v", h.Confidence, h.Path)
	}
	graph, _ := BuildGraph(input, nil)
	walker := newGraphWalker(graph)
	api, search := DependencyNodeID("http:api.shop.local"), DependencyNodeID("http:search.shop.local")
	if reached := walker.reach([]string{search}); len(reached) != 2 || !reached[SourceNodeID("prom")] {
		t.Fatalf("search reaches %v", reached)
	}
	// The mapped workload reaches its pod and the node under it, no further.
	reached := walker.reach([]string{api})
	if len(reached) != 4 || !reached["workload:shop/api"] || !reached["pod:shop/api-0"] || !reached["node:node-a"] {
		t.Fatalf("api reaches %v", reached)
	}
}

func TestPodsArePlacedInMeasuredWorkloads(t *testing.T) {
	pods := []string{"shop/api-7d9f8b6c5d-x2x4z", "shop/api-cache-0", "shop/agent-k8x7z", "shop/ledger-5f6b7c8d9f-abcde", "shop/orphan-0", "bare-0"}
	graph, _ := BuildGraph(GraphInput{Observations: []GraphObservation{{SourceID: "prom", Infrastructure: map[string][]string{
		InfraPod: pods, InfraWorkload: {"shop/api", "shop/api-cache", "shop/agent", "shop/ledger", "other/orphan"}}}}}, nil)
	for pod, workload := range map[string]string{pods[0]: "shop/api", pods[1]: "shop/api-cache", pods[2]: "shop/agent", pods[3]: "", pods[4]: "", pods[5]: ""} {
		var in []string
		for _, e := range graph.Edges {
			if e.Kind == EdgeContains && e.To == InfrastructureNodeID(InfraPod, pod) {
				in = append(in, e.From)
			}
		}
		want := []string{InfrastructureNodeID(InfraWorkload, workload)}
		if workload == "" {
			want = nil
		}
		if !slices.Equal(in, want) {
			t.Errorf("%s in %v, want %v", pod, in, want)
		}
	}
	// A workload no point named exists once an operator says it does.
	graph, _ = BuildGraph(GraphInput{
		Calls:        []GraphCall{{Action: "a", DependencyType: "http", Target: "orphan"}},
		Observations: []GraphObservation{{SourceID: "prom", Infrastructure: map[string][]string{InfraPod: {"shop/orphan-0"}}}},
		Mappings:     []GraphMapping{{ID: "m", Dependency: "http:orphan", NodeID: "workload:shop/orphan", Decision: MappingApproved}},
	}, nil)
	if e := edgeOf(graph, EdgeContains, "workload:shop/orphan", "pod:shop/orphan-0"); e == nil || e.Provenance != ProvenancePodName {
		t.Fatalf("%+v", graph.Edges)
	}
	// Its replicas are one entity.
	named := newEntities(graph)
	if of := named.of(Series{ID: "monitor/prometheus/prom/cpu/x", Nodes: []string{"pod:shop/orphan-0", SourceNodeID("prom")}}); of != "workload:shop/orphan" {
		t.Fatal(of)
	}
	if of := named.of(Series{ID: "monitor/prometheus/prom/cpu/x", Nodes: []string{SourceNodeID("prom")}}); of != "monitor/prometheus/prom/cpu" {
		t.Fatal(of)
	}
}

func TestMappingCandidatesFromPointLabels(t *testing.T) {
	observed := []GraphObservation{{SourceID: "prom", Infrastructure: map[string][]string{
		InfraWorkload: {"shop/api", "spare/api"}, InfraPod: {"shop/api-0"}, InfraService: {"api"}, InfraNode: {"node-a"}, InfraHost: {"10.0.0.7"}}}}
	for target, want := range map[string][]string{
		"http://api.shop.svc.cluster.local:8080/x": {"service:api", "workload:shop/api"},
		"api.shop.svc":             {"service:api", "workload:shop/api"},
		"api-0.api.shop.svc":       {"service:api", "workload:shop/api"},
		"api.spare":                {"workload:spare/api"},
		"api":                      {"service:api", "workload:shop/api", "workload:spare/api"},
		"10.0.0.7:9000":            {"infrastructure:host:10.0.0.7"},
		"node-a":                   {"node:node-a"},
		"api-0":                    nil,
		"api.shop.example.invalid": nil,
	} {
		input := GraphInput{Calls: []GraphCall{{Action: "a", DependencyType: "http", Target: target}}, Observations: observed}
		graph, _ := BuildGraph(input, nil)
		var got []string
		for _, e := range graph.Edges {
			if e.Kind == EdgeMapsTo {
				got = append(got, e.To)
				if e.Used || e.Confidence != ConfidenceInferred {
					t.Errorf("%s: %+v", target, e)
				}
			}
		}
		if slices.Sort(got); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", target, got, want)
		}
		// Rejecting them all leaves none.
		for i, node := range want {
			input.Mappings = append(input.Mappings, GraphMapping{ID: fmt.Sprint(i), Dependency: "http:" + target, NodeID: node, Decision: MappingRejected})
		}
		graph, _ = BuildGraph(input, nil)
		if slices.ContainsFunc(graph.Edges, func(e GraphEdge) bool { return e.Kind == EdgeMapsTo }) {
			t.Errorf("%s: rejected candidates kept", target)
		}
	}
	// A topic is no workload of its name.
	graph, _ := BuildGraph(GraphInput{Calls: []GraphCall{{Action: "a", DependencyType: "kafka_topic", Target: "api"}}, Observations: observed}, nil)
	if slices.ContainsFunc(graph.Edges, func(e GraphEdge) bool { return e.Kind == EdgeMapsTo }) {
		t.Fatalf("%+v", graph.Edges)
	}
}

func TestBindingPorts(t *testing.T) {
	dependency := &GraphNode{Type: "http", Attributes: map[string]string{"target": "https://api.shop.local:8443/cart", "host": "api.shop.local"}}
	for service, want := range map[string]bool{"api.shop.local": true, "api.shop.local:8443": true, "http:api.shop.local": true, "api.shop.local:9090": false, "http://u@api.shop.local:9090/x": false, "http://u@api.shop.local:8443/x": true, "http://api.shop.local": true, "https://api.shop.local:8443": true, "http://shop.local:8443": false, "shop.local": false} {
		if got := bindsHost(service, dependency, []string{dependency.Attributes["target"]}); got != want {
			t.Errorf("%s: %t", service, got)
		}
	}
	if targetPort("[::1]:8080") != "8080" || targetPort("::1") != "" || targetPort("[::1]") != "" {
		t.Error("IPv6 ports")
	}
}

func TestAnUnrelatedEventDoesNotCorroborateThroughItsSource(t *testing.T) {
	anomalies, series, input := placesFixture(7*time.Minute, "http:api.shop.local", 2, InfrastructureNodeID(InfraPod, "shop/api-0"))
	alert := Series{ID: "event/prom/search/alert", Kind: SeriesEvent, Events: EventsRare, Measures: signatures.KindProviderEvent, Role: RoleCause, Nodes: []string{InfrastructureNodeID(InfraPod, "shop/search-0"), SourceNodeID("prom")}}
	fired := anomalies[1]
	fired.ID, fired.Series, fired.Evidence = "alert", alert.ID, []EvidenceRef{{ID: "e-alert", Kind: EvidenceProviderEvent}}
	h, _ := placesHypothesis(t, append(anomalies, fired), append(series, alert), input)
	if strings.Contains(strings.Join(h.ConfidenceReasons, " "), "also recorded") {
		t.Fatalf("%v", h.ConfidenceReasons)
	}
}

func TestAnEventOnlyItsSourceConnectsIsNotCertain(t *testing.T) {
	for name, c := range map[string]struct {
		nodes      []string
		mapped     bool
		confidence string
		check      string
	}{
		"of something else":          {[]string{"workload:shop/ledger"}, false, ConfidenceMedium, signatures.FalsificationNotChecked},
		"of the mapped dependency's": {[]string{"workload:shop/api"}, true, ConfidenceHigh, signatures.FalsificationHolds},
	} {
		anomalies, series, input := placesFixture(7*time.Minute, "http:api.shop.local", 1, c.nodes...)
		series[1].Kind, series[1].Events, series[1].Measures, series[1].Role = SeriesEvent, EventsRare, signatures.KindEviction, RoleCause
		input.Observations[0].Infrastructure = map[string][]string{InfraWorkload: {"shop/ledger", "shop/api"}}
		if c.mapped {
			input.Mappings = []GraphMapping{{ID: "m", Revision: 1, Dependency: "http:api.shop.local", NodeID: "workload:shop/api", Decision: MappingApproved}}
		}
		graph, _ := BuildGraph(input, nil)
		hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
		if h := hypothesisFor(hypotheses, "node_pressure"); h == nil || h.Confidence != c.confidence || h.FalsificationResult.Status != c.check {
			t.Errorf("%s: %+v", name, h)
		}
	}
}

func TestNamesOfSeveralClustersAreNotCertain(t *testing.T) {
	for name, c := range map[string]struct {
		service    string
		shared     []string
		confidence string
	}{
		"one cluster":        {"", nil, ConfidenceHigh},
		"two clusters":       {"", []string{"workload:shop/api"}, ConfidenceMedium},
		"another name's two": {"", []string{"workload:shop/ledger"}, ConfidenceHigh},
		"bound besides":      {"http:api.shop.local", []string{"workload:shop/api"}, ConfidenceHigh},
	} {
		anomalies, series, input := placesFixture(7*time.Minute, c.service, 1, "pod:shop/api-0")
		input.Observations[0].Infrastructure = map[string][]string{InfraWorkload: {"shop/api", "shop/ledger"}, InfraPod: {"shop/api-0"}}
		input.Mappings = []GraphMapping{{ID: "m", Revision: 1, Dependency: "http:api.shop.local", NodeID: "workload:shop/api", Decision: MappingApproved}}
		input.SharedNames = c.shared
		h, limitations := placesHypothesis(t, anomalies, series, input)
		if h.Confidence != c.confidence || hasLimitation(limitations, LimitationSharedNames) != (c.shared != nil) {
			t.Errorf("%s: %s %v %v", name, h.Confidence, h.ConfidenceReasons, limitations)
		}
	}
}

func TestACeilingKeepsTheNote(t *testing.T) {
	if fit := (dependencyFit{note: "the queue was at 95% of its maximum"}).capped(ConfidenceMedium, "broad"); fit.note == "" || fit.ceiling != ConfidenceMedium || fit.reason != "broad" {
		t.Fatalf("%+v", fit)
	}
}

// A binding names what it says and nothing beside it: a port, a type or an
// operation, however an earlier analysis labeled it.
func TestSourceBindingReach(t *testing.T) {
	pay := GraphCall{Transaction: "pay", Action: "Pay", DependencyType: "soap", Target: "Shop.test:443#Pay"}
	get := GraphCall{Transaction: "get", Action: "Get", DependencyType: "soap", Target: "shop.test#Get"}
	secure := GraphCall{Transaction: "cart", Action: "GET /cart", DependencyType: "http", Target: "api.shop.local:443"}
	plain := GraphCall{Transaction: "cart", Action: "GET /cart", DependencyType: "http", Target: "api.shop.local:80"}
	several := []GraphCall{
		{Transaction: "cart", Action: "GET /cart", DependencyType: "http", Target: "api.shop.local"},
		{Transaction: "cart", Action: "Get", DependencyType: "soap", Target: "api.shop.local#Get"},
		{Transaction: "cart", Action: "Stock", DependencyType: "grpc", Target: "api.shop.local:443"},
	}
	other := GraphCall{Transaction: "cart", Action: "GET /cart", DependencyType: "http", Target: "api.shop.local:8443"}
	bare, database := several[0], GraphCall{Transaction: "cart", Action: "SELECT", DependencyType: "database", Target: "db.shop.local"}
	topic := GraphCall{Transaction: "cart", Action: "send", DependencyType: "kafka", Target: "Orders"}
	const api8443 = "http:api.shop.local:8443"
	const api, operation, grpc = "http:api.shop.local", "soap:api.shop.local#Get", "grpc:api.shop.local:443"
	for _, c := range []struct {
		calls   []GraphCall
		service string
		want    []string
	}{
		{[]GraphCall{pay, get}, "soap:shop.test#Pay", []string{"soap:shop.test#Pay"}},
		{[]GraphCall{pay, get}, "soap:Shop.test:443#Pay", []string{"soap:shop.test#Pay"}},
		{[]GraphCall{pay, get}, "Shop.test:443#Pay", []string{"soap:shop.test#Pay"}},
		{[]GraphCall{pay, get}, "shop.test#Pay", []string{"soap:shop.test#Pay"}},
		{[]GraphCall{pay, get}, "shop.test#pay", nil},
		{[]GraphCall{pay, get}, "https://shop.test/ws/#/home", []string{"soap:shop.test#Get", "soap:shop.test#Pay"}},
		{[]GraphCall{secure}, "http:API.shop.local:443", []string{api}},
		{[]GraphCall{secure}, "api.shop.local", []string{api}},
		{[]GraphCall{secure}, "api.shop.local:80", nil},
		{[]GraphCall{secure}, "http:api.shop.local:80", nil},
		{[]GraphCall{plain}, "api.shop.local:443", nil},
		{[]GraphCall{plain}, "http:api.shop.local:443", nil},
		// Both ports are one node, whichever was called first.
		{[]GraphCall{plain, secure}, "http:api.shop.local:443", []string{api}},
		{[]GraphCall{secure, plain}, "http:api.shop.local:80", []string{api}},
		{[]GraphCall{plain, secure}, "api.shop.local:443", []string{api}},
		{[]GraphCall{secure, plain}, "API.shop.local:80", []string{api}},
		{[]GraphCall{secure, plain}, "api.shop.local:8443", nil},
		// No port is 80 or 443, and no other.
		{[]GraphCall{bare, other}, "http:API.shop.local:8443", []string{api8443}},
		{[]GraphCall{bare, other}, "http:API.shop.local", []string{api}},
		{[]GraphCall{bare, other}, "http:api.shop.local:443", []string{api}},
		{[]GraphCall{bare}, "http:api.shop.local:8443", nil},
		{[]GraphCall{bare}, "api.shop.local:9090", nil},
		{[]GraphCall{database}, "db.shop.local:5432", []string{"database:db.shop.local"}},
		{several, "api.shop.local:443", []string{grpc}},
		{several, "api.shop.local:80", []string{api, operation}},
		{several, "api.shop.local", []string{api}},
		{several, "API.shop.local", []string{api}},
		{several, "API.shop.local:443", []string{grpc}},
		{several, "API.shop.local#Get", []string{operation}},
		{[]GraphCall{other, bare}, "http://API.shop.local:8443", []string{api8443}},
		{[]GraphCall{other}, "http://api.shop.local:8443/cart", []string{api8443}},
		{[]GraphCall{other}, "http://api.shop.local:9090", nil},
		{[]GraphCall{topic}, "Orders", []string{"kafka:Orders"}},
	} {
		graph, limitations := BuildGraph(GraphInput{Calls: c.calls,
			Sources: []GraphSource{{ID: "prom", Provider: "prometheus", Label: "metrics", Service: c.service}},
		}, nil)
		var bound []string
		for _, e := range graph.Edges {
			if e.Kind == EdgeMeasuredBy {
				bound = append(bound, strings.TrimPrefix(e.From, NodeDependency+":"))
			}
		}
		slices.Sort(bound)
		if !slices.Equal(bound, c.want) || hasLimitation(limitations, LimitationSourceBindingUnmatched) != (len(c.want) == 0) {
			t.Errorf("%s: %v, want %v", c.service, bound, c.want)
		}
	}
}
