package api

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/prometheus"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// prometheusPodCPU are the pod_cpu_cores points of two replicas of each named
// workload, the payments workload's rising from risesAt seconds.
func prometheusPodCPU(risesAt int, workloads ...string) []analysis.MetricPoint {
	var points []analysis.MetricPoint
	for second := 0; second < 360; second += 10 {
		for _, workload := range workloads {
			for replica, suffix := range []string{"x2x4z", "k8b7c"} {
				value := 0.3 + 0.01*float64((second/10+replica)%3)
				if workload == "payments" && second >= risesAt {
					value += 0.6
				}
				pod := workload + "-7d9f8b6c5d-" + suffix
				points = append(points, analysis.MetricPoint{Source: "prom-src", MetricName: "pod_cpu_cores", Kind: analysis.KindGauge, Unit: "cores", Quality: analysis.QualityValid,
					TimestampUTC: eventAt(float64(second)), Value: &value, Dimensions: map[string]string{"namespace": "shop", "pod": pod},
					Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderPrometheus, MetricID: "pod_cpu_cores", QueryID: "pod_cpu_cores", Mode: "evaluation_point", EvaluationStepSeconds: 10, Statistic: "rate", EntityIDs: map[string]string{"series": "hash-" + pod}}})
			}
		}
	}
	return points
}

// prometheusCheckout archives the checkout run whose payment slows at 200 s on
// healthy generators, with those points as its only monitoring, bound to
// service.
func prometheusCheckout(t *testing.T, service string, points []analysis.MetricPoint, mappings ...map[string]any) *rca.Assessment {
	t.Helper()
	return monitoredCheckout(t, checkoutSteps(460), service, nil, points, mappings...)
}

// monitoredCheckout is prometheusCheckout for other steps, with the queries the
// source froze.
func monitoredCheckout(t *testing.T, steps []checkoutStep, service string, queries []prometheus.Query, points []analysis.MetricPoint, mappings ...map[string]any) *rca.Assessment {
	t.Helper()
	server, store := baselineTestServer(t)
	record := checkoutArchiveFixture(t, server, store, "rca-run", steps)
	writeArchiveSidecar(t, record, "interval_summaries.jsonl", secondWindows(360), func(m *RunArchiveManifest) { m.IntervalSummaryCount = 360 })
	resources := generatorSamples(360, nil, "")
	writeArchiveSidecar(t, record, "resource_samples.jsonl", resources, func(m *RunArchiveManifest) {
		m.ResourceSamplesFile, m.ResourceSampleCount = "resource_samples.jsonl", int64(len(resources))
	})
	writeArchiveSidecar(t, record, "monitor_points.jsonl", points, func(m *RunArchiveManifest) {
		m.MonitorEvidenceFile = "monitor_points.jsonl"
		m.MonitorCoverage = []RunMonitorCoverage{{SourceID: "prom-src", SourceName: "cluster metrics", Pack: "prometheus-query", Service: service, PrometheusSelection: &prometheus.Selection{Queries: queries}}}
	})
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
	for i, mapping := range mappings {
		if reply := timeslotRequest(t, server, http.MethodPost, "/api/v1/analysis/rca-mappings?project_id="+storage.DefaultProjectID, map[string]any{"name": fmt.Sprint(i), "definition": mapping}); reply.Code != http.StatusOK {
			t.Fatalf("map: %d %s", reply.Code, reply.Body.String())
		}
	}
	return completedRCAAssessment(t, server, "rca-run", map[string]any{})
}

func TestRCAPrometheusOnlyRunConnectsThroughItsBinding(t *testing.T) {
	const bound = "http:payments.shop.local"
	many := []string{"payments"}
	for i := range rca.MaxBoundSourcePlaces {
		many = append(many, fmt.Sprintf("other-%d", i))
	}
	source := []string{rca.TransactionNodeID("Checkout"), rca.ActionNodeID("POST /pay"), rca.DependencyNodeID(bound), rca.SourceNodeID("prom-src")}
	for name, c := range map[string]struct {
		service    string
		points     []analysis.MetricPoint
		confidence string
		limitation string
	}{
		"unbound":             {"", prometheusPodCPU(150, "payments", "ledger"), rca.ConfidenceLow, ""},
		"bound":               {bound, prometheusPodCPU(200, "payments", "ledger"), rca.ConfidenceMedium, ""},
		"bound and preceding": {bound, prometheusPodCPU(150, "payments", "ledger"), rca.ConfidenceHigh, ""},
		"bound by host":       {"payments.shop.local", prometheusPodCPU(150, "payments"), rca.ConfidenceHigh, ""},
		"bound, broad":        {bound, prometheusPodCPU(150, many...), rca.ConfidenceMedium, rca.LimitationSourceBindingBroad},
		"bound to no call":    {"http:ledger.shop.local", prometheusPodCPU(150, "payments"), rca.ConfidenceLow, rca.LimitationSourceBindingUnmatched},
	} {
		t.Run(name, func(t *testing.T) {
			a := prometheusCheckout(t, c.service, c.points)
			h := rcaHypothesis(a, "resource_pressure")
			if h == nil || h.Confidence != c.confidence || h.ConfidenceCap != nil {
				t.Fatalf("%s %+v\n%+v", a.Validity.Verdict, a.Hypotheses, a.Anomalies)
			}
			want := source
			if c.confidence == rca.ConfidenceLow {
				want = nil
			}
			if !slices.Equal(h.Path, want) {
				t.Fatalf("path %v", h.Path)
			}
			for _, code := range []string{rca.LimitationSourceBindingBroad, rca.LimitationSourceBindingUnmatched} {
				if rcaLimitation(a, code) != (code == c.limitation) {
					t.Fatalf("%s: %+v", code, a.Limitations)
				}
			}
			// The hash that tells Prometheus' series apart is no node.
			for _, n := range a.Graph.Nodes {
				if n.Kind == rca.NodeProviderEntity {
					t.Fatalf("%+v", n)
				}
			}
		})
	}
}

func TestRCAMappingToAWorkloadConnectsItsPods(t *testing.T) {
	points := prometheusPodCPU(150, "payments", "ledger")
	value := 2.0
	for second := 0; second < 360; second += 10 {
		points = append(points, analysis.MetricPoint{Source: "prom-src", MetricName: "deployment_replicas_available", Kind: analysis.KindGauge, Unit: "replicas", Quality: analysis.QualityValid,
			TimestampUTC: eventAt(float64(second)), Value: &value, Dimensions: map[string]string{"namespace": "shop", "deployment": "payments"},
			Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderPrometheus, QueryID: "deployment_replicas_available", Mode: "evaluation_point", EvaluationStepSeconds: 10, Statistic: "gauge"}})
	}
	a := prometheusCheckout(t, "", points, map[string]any{"dependency": "http:payments.shop.local", "node_id": "workload:shop/payments", "decision": rca.MappingApproved})
	h := rcaHypothesis(a, "resource_pressure")
	if h == nil || h.Confidence != rca.ConfidenceHigh || len(h.Path) != 5 || h.Path[3] != "workload:shop/payments" || h.Path[4][:4] != "pod:" {
		t.Fatalf("%+v\n%+v", h, a.Graph.Edges)
	}
	// The other dependencies' workload is what nobody mapped.
	a = prometheusCheckout(t, "", points, map[string]any{"dependency": "http:payments.shop.local", "node_id": "workload:shop/ledger", "decision": rca.MappingApproved})
	if h = rcaHypothesis(a, "resource_pressure"); h == nil || h.Confidence != rca.ConfidenceLow {
		t.Fatalf("%+v", h)
	}
}

func TestRCAPlacesOfLabels(t *testing.T) {
	for name, c := range map[string]struct {
		labels map[string]string
		want   []string
	}{
		"a pod is not its exporter or node":    {map[string]string{"namespace": "shop", "pod": "pay-0", "instance": "10.0.0.1:8080", "node": "node-a"}, []string{"pod:shop/pay-0"}},
		"what was scraped, not the exporter":   {map[string]string{"exported_namespace": "shop", "exported_pod": "pay-0", "namespace": "monitoring", "pod": "exporter-0"}, []string{"pod:shop/pay-0"}},
		"a workload, not what reports on it":   {map[string]string{"namespace": "shop", "deployment": "pay", "pod": "kube-state-metrics-6d4b75cb6d-x2x4z", "node": "node-a"}, []string{"workload:shop/pay"}},
		"its own labels' workload":             {map[string]string{"exported_namespace": "shop", "namespace": "monitoring", "deployment": "pay", "pod": "kube-state-metrics-0"}, []string{"workload:shop/pay"}},
		"a workload and its pod":               {map[string]string{"namespace": "shop", "deployment": "pay", "pod": "pay-6d4b75cb6d-x2x4z"}, []string{"pod:shop/pay-6d4b75cb6d-x2x4z", "workload:shop/pay"}},
		"a workload":                           {map[string]string{"namespace": "shop", "deployment": "pay", "instance": "10.0.0.1:8080"}, []string{"workload:shop/pay"}},
		"a model's deployment is no workload":  {map[string]string{"deployment": "chat-model"}, nil},
		"an Elastic service on its host":       {map[string]string{"service.name": "pay", "host.name": "Web-1"}, []string{"infrastructure:host:web-1", "service:pay"}},
		"a cluster node":                       {map[string]string{"node": "node-a"}, []string{"node:node-a"}},
		"a namespace alone names nothing":      {map[string]string{"namespace": "shop"}, nil},
		"Prometheus' service is what it reads": {map[string]string{"service": "kube-state-metrics"}, nil},
	} {
		if got := pointNodes(analysis.MetricPoint{Dimensions: c.labels}); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// A series of more entities than one names says so.
func TestRCASeriesNodesAreBoundedAndSaid(t *testing.T) {
	of := func(n int) rca.Series {
		var nodes []string
		for i := range n {
			nodes = addSeriesNodes(nodes, pointNodes(analysis.MetricPoint{Dimensions: map[string]string{"namespace": "shop", "pod": fmt.Sprintf("pay-%d", i)}}))
		}
		return rca.Series{Nodes: nodes}
	}
	whole := []rca.Series{of(1), of(maxProviderSeriesNodes)}
	if limitations := boundSeriesNodes(whole); limitations != nil || len(whole[1].Nodes) != maxProviderSeriesNodes {
		t.Fatalf("%+v", limitations)
	}
	cut := []rca.Series{of(3), of(5 * maxProviderSeriesNodes)}
	if limitations := boundSeriesNodes(cut); limitationCodes(limitations) != rca.LimitationGraphTruncated || !strings.HasPrefix(limitations[0].Detail, "1 provider series") || len(cut[1].Nodes) != maxProviderSeriesNodes {
		t.Fatalf("%+v, %d nodes", limitations, len(cut[1].Nodes))
	}
}

func TestRCASourceCoverageCountsWorkloadsNotReplicas(t *testing.T) {
	collector := newGraphObservationCollector()
	observe := func(source string, labels map[string]string) {
		collector.observe(analysis.MetricPoint{Source: source, Dimensions: labels, Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderPrometheus}})
	}
	for i := range 20 {
		suffix := string("bcdfghjklmnpqrstvwxz"[i])
		observe("replicas", map[string]string{"namespace": "shop", "pod": "pay-7d9f8b6c5d-x2x4" + suffix, "node": "node-" + suffix, "instance": "10.0.0.1:8080"})
		observe("hosts", map[string]string{"instance": fmt.Sprintf("10.0.0.%d:9100", i)})
	}
	covers := map[string]int{}
	for _, o := range collector.list() {
		covers[o.SourceID] = o.Covers
	}
	if covers["replicas"] != 1 || covers["hosts"] != 20 {
		t.Fatalf("%v", covers)
	}
}

func TestRCASourceBindingsAreFrozenEvidence(t *testing.T) {
	job := storage.RunMonitorJob{ID: "job", Source: storage.MonitorSource{ID: "prom-src", Name: "cluster metrics", Pack: "prometheus-query", Service: "http:payments"}}
	if coverage := runMonitorCoverageForJob(job); coverage.Service != "http:payments" {
		t.Fatalf("%+v", coverage)
	}
	// An archive from before its manifest named bindings takes them from its
	// frozen jobs.
	manifest := &RunArchiveManifest{MonitorCoverage: []RunMonitorCoverage{{SourceID: "prom-src"}, {SourceID: "dt", Service: "http:cart"}}}
	bindings := rcaSourceBindings(manifest, []rcaEvidenceSource{{SourceID: "prom-src", Service: " http:payments "}, {SourceID: "dt", Service: "stale"}, {SourceID: "free"}})
	if len(bindings) != 2 || bindings["prom-src"] != "http:payments" || bindings["dt"] != "http:cart" {
		t.Fatalf("%v", bindings)
	}
	latest := rcaEvidence{ArchiveDigest: "a", MonitorSources: []rcaEvidenceSource{{SourceID: "prom-src"}}}
	current := latest
	if !sameEvidence(latest, current) {
		t.Fatal("the same sources read as changed")
	}
	current.MonitorSources = []rcaEvidenceSource{{SourceID: "prom-src", Service: "http:payments"}}
	if sameEvidence(latest, current) {
		t.Fatal("a binding the latest evidence lacks was not captured")
	}
	// A binding to a database's driver is to the one host the run reached.
	calls := newGraphCallCollector()
	calls.add(&TransactionEvent{ActionName: "SELECT", Population: "action", DependencyType: "database", DependencyTarget: "db.shop.local"})
	input := archiveGraphInput(manifest, calls, newGraphObservationCollector(), nil, map[string]string{"dt": "database:pgx"})
	if input.Sources[1].Service != "database:db.shop.local" || input.Sources[0].Service != "" {
		t.Fatalf("%+v", input.Sources)
	}
}

func TestRCAEventsOfABoundSourceCarryIt(t *testing.T) {
	e := eventCollector(RunMonitorCoverage{SourceID: "prom"})
	e.bindings = map[string]string{"prom": "http:payments"}
	e.add("prom", monitorprovider.Diagnostic{ID: "a", Provider: monitorprovider.ProviderPrometheus, Kind: "alert", Status: "firing", TimestampUTC: eventAt(200), Summary: "HighCPU",
		Properties: map[string]string{"active_at": eventAt(150).Format(time.RFC3339Nano)}, EntityIDs: map[string]string{"namespace": "shop", "pod": "pay-0"}})
	series, _ := e.series(-1)
	if len(series) != 1 || series[0].Nodes[len(series[0].Nodes)-1] != rca.SourceNodeID("prom") || !slices.Contains(series[0].Nodes, "pod:shop/pay-0") {
		t.Fatalf("%+v", series)
	}
}

// Points whose labels name no workload or host still say how much a source
// covers.
func TestRCASourceCoverageCountsWhatItCannotName(t *testing.T) {
	collector := newGraphObservationCollector()
	observe := func(source, metric string, labels map[string]string) {
		collector.observe(analysis.MetricPoint{Source: source, MetricName: metric, Dimensions: labels, Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderPrometheus}})
	}
	for i := range 20 {
		observe("apps", "cpu_by_app", map[string]string{"app": fmt.Sprintf("app-%d", i)})
		observe("scalers", "hpa_desired_replicas", map[string]string{"namespace": "shop", "horizontalpodautoscaler": fmt.Sprintf("app-%d", i)})
		observe("one", fmt.Sprintf("metric-%d", i), map[string]string{"app": "payments"})
		observe("parts", "latency", map[string]string{"app": "payments", "le": fmt.Sprint(i)})
		observe("bare", "queue", nil)
	}
	covers := map[string]int{}
	for _, o := range collector.list() {
		covers[o.SourceID] = o.Covers
	}
	if covers["apps"] != 20 || covers["scalers"] != 20 || covers["one"] != 1 || covers["parts"] != 1 || covers["bare"] != 0 {
		t.Fatalf("%v", covers)
	}
}

func TestRCABindingToAnUnknownBreadthIsBroad(t *testing.T) {
	points := prometheusPodCPU(150, "payments", "ledger", "a", "b", "c", "d", "e", "f", "g", "h")
	for i := range points {
		points[i].Dimensions = map[string]string{"app": points[i].Dimensions["pod"]}
	}
	a := prometheusCheckout(t, "http:payments.shop.local", points)
	if h := rcaHypothesis(a, "resource_pressure"); h == nil || h.Confidence != rca.ConfidenceMedium || !rcaLimitation(a, rca.LimitationSourceBindingBroad) {
		t.Fatalf("%+v %+v", h, a.Limitations)
	}
}

func TestRCASameNamesInTwoClusters(t *testing.T) {
	mapping := map[string]any{"dependency": "http:payments.shop.local", "node_id": "workload:shop/payments", "decision": rca.MappingApproved}
	for _, clusters := range [][]string{{"east"}, {"east", "west"}} {
		var points []analysis.MetricPoint
		for _, cluster := range clusters {
			// Only the last cluster's run hot.
			risesAt := 1000
			if cluster == clusters[len(clusters)-1] {
				risesAt = 150
			}
			for _, p := range prometheusPodCPU(risesAt, "payments") {
				p.Dimensions["cluster"], p.Dimensions["deployment"] = cluster, "payments"
				p.Dimensions["pod"] = strings.Replace(p.Dimensions["pod"], "7d9f8b6c5d", map[string]string{"east": "7d9f8b6c5d", "west": "5c6b7d8f9d"}[cluster], 1)
				provider := *p.Provider
				provider.EntityIDs = map[string]string{"series": cluster + p.Dimensions["pod"]}
				p.Provider = &provider
				points = append(points, p)
			}
		}
		want := rca.ConfidenceHigh
		if len(clusters) > 1 {
			want = rca.ConfidenceMedium
		}
		a := prometheusCheckout(t, "", points, mapping)
		if h := rcaHypothesis(a, "resource_pressure"); h == nil || h.Confidence != want || rcaLimitation(a, rca.LimitationSharedNames) != (len(clusters) > 1) {
			t.Fatalf("%v: %+v %+v", clusters, h, a.Limitations)
		}
	}
}

func TestRCALoopbackHostsOfTwoSourcesAreTwo(t *testing.T) {
	collector := newGraphObservationCollector()
	for _, source := range []string{"a", "b"} {
		for _, host := range []string{"localhost:9100", "127.0.0.1:9100", "10.0.0.1:9100"} {
			collector.observe(analysis.MetricPoint{Source: source, MetricName: "cpu", Dimensions: map[string]string{"instance": host}})
		}
	}
	if len(collector.shared) != 2 || !collector.shared["infrastructure:host:localhost"] || !collector.shared["infrastructure:host:127.0.0.1"] {
		t.Fatalf("%v", collector.shared)
	}
}

// What kube-state-metrics says of two workloads does not join them.
func TestRCAAnExportersPodJoinsNoWorkloads(t *testing.T) {
	collector := newGraphObservationCollector()
	for _, workload := range []string{"payments", "ledger"} {
		collector.observe(analysis.MetricPoint{Source: "prom", MetricName: "available", Dimensions: map[string]string{"namespace": "shop", "deployment": workload, "pod": "kube-state-metrics-6d4b75cb6d-x2x4z"}})
	}
	graph, _ := rca.BuildGraph(rca.GraphInput{Observations: collector.list()}, nil)
	for _, e := range graph.Edges {
		if e.Kind == rca.EdgeContains {
			t.Fatalf("%+v", e)
		}
	}
}
