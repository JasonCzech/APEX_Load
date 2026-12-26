package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dynatrace"
	"github.com/jasonczech/apexload/pkg/metricsemantics"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/prometheus"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

func guideKinds(coverage []RunMonitorCoverage, series []rca.Series, kinds ...string) []rca.CoverageSuggestion {
	manifest := &RunArchiveManifest{MonitorCoverage: coverage}
	out, _ := guideRCACoverage([]rca.CoverageGuidance{{Signature: "x", MissingKinds: kinds}}, manifest, series, newRCAMetricSemantics(manifest, nil), nil)
	if len(out) == 0 {
		return nil
	}
	return out[0].Suggestions
}

func suggestionTexts(suggestions []rca.CoverageSuggestion) string {
	var out []string
	for _, s := range suggestions {
		out = append(out, s.Action+" "+s.Text)
	}
	return strings.Join(out, "\n")
}

// Whatever a signature requires, the guidance says what measures it or that
// nothing shipped does.
func TestRCAGuidanceCoversEveryRequiredKind(t *testing.T) {
	none := []string{signatures.KindRebalance, signatures.KindRetries}
	for _, sig := range signatures.All() {
		for _, kind := range sig.Required {
			if kind == signatures.KindValidityAnomaly {
				continue // judged, never measured
			}
			got := guideKinds(nil, nil, kind)
			custom := slices.ContainsFunc(got, func(s rca.CoverageSuggestion) bool { return s.Action == rca.SuggestCustomMetric })
			if len(got) == 0 || len(got) > rca.MaxCoverageSuggestions || custom != slices.Contains(none, kind) {
				t.Errorf("%s: %s", kind, suggestionTexts(got))
			}
			for _, s := range got {
				if s.Text == "" || s.Kind != kind || s.SourceID != "" || strings.Contains(s.Text, `""`) || strings.Contains(s.Text, "()") {
					t.Errorf("%s: %+v", kind, s)
				}
			}
			if _, named := metricsemantics.KindNamed(kind); !named && guidanceKindLabel(kind) == kind {
				t.Errorf("%s has no label", kind)
			}
		}
	}
}

func TestRCAGuidanceTakesTheLeastWorkFirst(t *testing.T) {
	prom := RunMonitorCoverage{SourceID: "prom", SourceName: "cluster metrics", Pack: "prometheus-query", Batches: 4, PrometheusSelection: &prometheus.Selection{}}
	got := guideKinds([]RunMonitorCoverage{prom}, nil, signatures.KindGC)
	if len(got) != 3 || got[0].Action != rca.SuggestAddMetric || got[0].Preset != "go_gc_seconds_rate" || got[0].SourceID != "prom" || got[1].Preset != "jvm_gc_seconds_rate" ||
		got[2].Action != rca.SuggestConnectSource || got[2].Pack != "dynatrace" || got[2].SourceID != "" ||
		got[0].Text != `Add the preset go_gc_seconds_rate to the prometheus-query source "cluster metrics": Go garbage collection time.` {
		t.Fatalf("%s", suggestionTexts(got))
	}
	// A pack of queries runs on the same connection.
	if got := guideKinds([]RunMonitorCoverage{prom}, nil, signatures.KindKVCache); len(got) == 0 || got[0].Action != rca.SuggestAddPack || got[0].Pack != "vllm" || got[0].SourceID != "prom" {
		t.Fatalf("%s", suggestionTexts(got))
	}
	// A metric no preset reads is asked for by its name.
	if got := guideKinds([]RunMonitorCoverage{prom}, nil, signatures.KindPool); len(got) == 0 || got[0].Metric != "hikaricp_connections_active" || got[0].SourceID != "prom" {
		t.Fatalf("%s", suggestionTexts(got))
	}
	// A collector that runs one pack can run another.
	ssh := RunMonitorCoverage{SourceID: "ssh", Pack: "ssh-linux", Batches: 4}
	if got := guideKinds([]RunMonitorCoverage{ssh}, nil, signatures.KindThreads); len(got) == 0 || got[0].Action != rca.SuggestAddPack || got[0].Pack != "jmx" || got[0].Metric != "jvm.threads" {
		t.Fatalf("%s", suggestionTexts(got))
	}
	// Each of several missing kinds has its turn.
	if got := guideKinds([]RunMonitorCoverage{prom}, nil, signatures.KindReplicasDesired, signatures.KindReplicasReady); len(got) != 3 || got[0].Kind == got[1].Kind {
		t.Fatalf("%s", suggestionTexts(got))
	}
	// One no longer there is nothing to add to.
	gone := prom
	gone.Reason = "source_deleted"
	if got := guideKinds([]RunMonitorCoverage{gone}, nil, signatures.KindGC); got[0].Action != rca.SuggestConnectSource {
		t.Fatalf("%s", suggestionTexts(got))
	}
}

func TestRCAGuidanceChecksASourceThatReturnedNothing(t *testing.T) {
	queries := shippedPrometheusQueries(t)[metricsemantics.PackPrometheusPresets]
	i := slices.IndexFunc(queries, func(q prometheus.Query) bool { return q.ID == "jvm_gc_seconds_rate" })
	for name, c := range map[string]struct {
		coverage RunMonitorCoverage
		kind     string
		metric   string
	}{
		"query":            {RunMonitorCoverage{Pack: "prometheus-query", PrometheusSelection: &prometheus.Selection{Queries: queries[i : i+1]}, Batches: 9}, signatures.KindGC, "jvm_gc_seconds_rate"},
		"selector":         {RunMonitorCoverage{Pack: "dynatrace", Dynatrace: &dynatrace.Selection{Metrics: []dynatrace.MetricSelection{{Name: "gc", MetricSelector: "builtin:tech.jvm.memory.gc.suspensionTime:avg"}}}}, signatures.KindGC, "gc"},
		"fixed pack":       {RunMonitorCoverage{Pack: "jmx"}, signatures.KindThreads, "jvm.threads"},
		"management pack":  {RunMonitorCoverage{Pack: "kafka-offsets"}, signatures.KindConsumerLag, ""},
		"unknown contents": {RunMonitorCoverage{Pack: "cloudwatch"}, signatures.KindDiskQueue, ""},
	} {
		c.coverage.SourceID, c.coverage.Reason = "src", "no_accepted_samples"
		got := guideKinds([]RunMonitorCoverage{c.coverage}, nil, c.kind)
		if len(got) == 0 || got[0].Action != rca.SuggestCheckSource || got[0].SourceID != "src" || got[0].Metric != c.metric || !strings.Contains(got[0].Text, "no accepted samples") {
			t.Errorf("%s: %s", name, suggestionTexts(got))
		}
		for _, s := range got[1:] {
			if s.Pack == c.coverage.Pack {
				t.Errorf("%s is asked for what it already does: %s", name, suggestionTexts(got))
			}
		}
	}
}

func TestRCAGuidanceOnProviderEvents(t *testing.T) {
	source := RunMonitorCoverage{SourceID: "dt", Pack: "dynatrace", Batches: 3, Dynatrace: &dynatrace.Selection{}}
	if got := guideKinds([]RunMonitorCoverage{source}, nil, signatures.KindProviderEvent); len(got) == 0 || got[0].Action != rca.SuggestAddMetric || got[0].SourceID != "dt" {
		t.Fatalf("%s", suggestionTexts(got))
	}
	// It watched, and nothing happened.
	source.Dynatrace = &dynatrace.Selection{Problems: true, Events: true}
	for _, kind := range []string{signatures.KindProviderEvent, signatures.KindDeployEvent} {
		if got := guideKinds([]RunMonitorCoverage{source}, nil, kind); len(got) != 0 {
			t.Fatalf("%s", suggestionTexts(got))
		}
	}
	source.Batches = 0
	if got := guideKinds([]RunMonitorCoverage{source}, nil, signatures.KindProviderEvent); len(got) == 0 || got[0].Action != rca.SuggestCheckSource {
		t.Fatalf("%s", suggestionTexts(got))
	}
}

// A refusal is not an answer of none.
func TestRCAGuidanceChecksASourceRefusedItsEvents(t *testing.T) {
	read := func(status map[string]string) map[string]monitorprovider.Coverage {
		out := map[string]monitorprovider.Coverage{}
		for key, s := range status {
			row := monitorprovider.Coverage{Status: s}
			if s == "unavailable" {
				row.Message = "the token may not list events in this namespace"
			}
			out[key] = row
		}
		return out
	}
	kubernetes := func(status map[string]string) RunMonitorCoverage {
		return RunMonitorCoverage{SourceID: "k8s", SourceName: "cluster", Pack: monitorprovider.PackKubernetes, Batches: 9, ProviderCoverage: read(status)}
	}
	events := RunMonitorCoverage{SourceID: "dt", SourceName: "Shop", Pack: "dynatrace", Batches: 9, Dynatrace: &dynatrace.Selection{Problems: true, Events: true},
		ProviderCoverage: read(map[string]string{"problems": "complete", "events": "permission_denied", "topology": "complete"})}
	kinds := []string{signatures.KindNodeCondition, signatures.KindEviction}
	for name, c := range map[string]struct {
		source RunMonitorCoverage
		kinds  []string
		want   string
	}{
		"refused":                  {kubernetes(map[string]string{"events:shop": "unavailable", "events:default": "unavailable"}), kinds, `Check the kubernetes source "cluster": node pressure or not ready could not be read (the token may not list events in this namespace).`},
		"refused one namespace":    {kubernetes(map[string]string{"events:shop": "unavailable", "events:default": "complete"}), []string{signatures.KindDeployEvent}, "could not be read (the token may not list events in this namespace)."},
		"answered":                 {kubernetes(map[string]string{"events:shop": "complete", "events:default": "partial"}), kinds, ""},
		"does not watch the nodes": {kubernetes(map[string]string{"events:shop": "complete"}), kinds[:1], `Have the kubernetes source "cluster" read the namespace default, where a cluster records its nodes' events.`},
		"lacks the events scope":   {events, []string{signatures.KindDeployEvent}, `Check the dynatrace source "Shop": `},
	} {
		got := suggestionTexts(guideKinds([]RunMonitorCoverage{c.source}, nil, c.kinds...))
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// A poll that failed before it could ask anything counts until a later one
// read its window.
func TestRCAGuidanceOnAPollThatFailedWhole(t *testing.T) {
	start := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	row := func(status string, minute int) monitorprovider.Coverage {
		return monitorprovider.Coverage{Status: status, From: start, To: start.Add(time.Duration(minute) * time.Minute)}
	}
	cut := func(c monitorprovider.Coverage) monitorprovider.Coverage {
		c.Truncated = true
		return c
	}
	type rows = map[string]monitorprovider.Coverage
	both, alerts := &dynatrace.Selection{Problems: true, Events: true}, &prometheus.Selection{Alerts: true}
	logs := &ElasticMonitoringMetadata{Signals: []string{"error"}}
	for name, c := range map[string]struct {
		source  RunMonitorCoverage
		refused bool
	}{
		"a collector never asked":      {RunMonitorCoverage{Pack: "dynatrace", Dynatrace: both, ProviderCoverage: rows{"controller": row("unavailable", 60)}}, true},
		"never asked":                  {RunMonitorCoverage{Pack: "dynatrace", Dynatrace: both, ProviderCoverage: rows{"executor": row("unavailable", 60)}}, true},
		"asked again":                  {RunMonitorCoverage{Pack: "dynatrace", Dynatrace: both, ProviderCoverage: rows{"executor": row("unavailable", 5), "events": row("complete", 60), "problems": row("complete", 60)}}, false},
		"a collector asked again":      {RunMonitorCoverage{Pack: "dynatrace", Dynatrace: both, ProviderCoverage: rows{"controller": row("unavailable", 5), "events": row("complete", 5), "problems": row("complete", 5)}}, false},
		"failed after it had answered": {RunMonitorCoverage{Pack: "dynatrace", Dynatrace: both, ProviderCoverage: rows{"executor": row("unavailable", 60), "events": row("complete", 5), "problems": row("complete", 5)}}, true},
		"asked again in part":          {RunMonitorCoverage{Pack: "dynatrace", Dynatrace: both, ProviderCoverage: rows{"executor": row("unavailable", 5), "events": row("complete", 60)}}, true},
		"asked again, and refused":     {RunMonitorCoverage{Pack: "dynatrace", Dynatrace: both, ProviderCoverage: rows{"executor": row("unavailable", 5), "events": row("complete", 60), "problems": row("permission_denied", 60)}}, true},
		"logs never read":              {RunMonitorCoverage{Pack: "elastic", Elastic: logs, ProviderCoverage: rows{"collection": row("unavailable", 60), "retention": row("truncated", 60)}}, true},
		"logs read again":              {RunMonitorCoverage{Pack: "elastic", Elastic: logs, ProviderCoverage: rows{"collection": row("unavailable", 5), "6f1e": row("empty", 60)}}, false},
		"logs refused since":           {RunMonitorCoverage{Pack: "elastic", Elastic: logs, ProviderCoverage: rows{"collection": row("unavailable", 5), "6f1e": row("forbidden", 60)}}, true},
		"logs refused, or health":      {RunMonitorCoverage{Pack: "elastic", Elastic: logs, ProviderCoverage: rows{"collection": row("unavailable", 5), "6f1e": row("forbidden", 60), "a07c": row("complete", 60)}}, true},
		"events never finished":        {RunMonitorCoverage{Pack: "dynatrace", Dynatrace: both, ProviderCoverage: rows{"executor": row("unavailable", 60), "events": row("pending", 60), "problems": row("complete", 60)}}, true},
		"more events than are kept":    {RunMonitorCoverage{Pack: "dynatrace", Dynatrace: both, ProviderCoverage: rows{"executor": row("unavailable", 5), "events": cut(row("partial", 60)), "problems": row("complete", 60)}}, false},
		"alerts never read":            {RunMonitorCoverage{Pack: "prometheus-query", PrometheusSelection: alerts, ProviderCoverage: rows{"query": row("unavailable", 60), "alerts_polling": row("partial", 60)}}, true},
		"alerts read again":            {RunMonitorCoverage{Pack: "prometheus-query", PrometheusSelection: alerts, ProviderCoverage: rows{"query": row("unavailable", 5), "alerts": row("complete", 59)}}, false},
		// Alerts are not read once the load ended.
		"failed only after the load": {RunMonitorCoverage{Pack: "prometheus-query", PrometheusSelection: alerts, ProviderCoverage: rows{"query": row("unavailable", 60), "alerts": row("complete", 59), "alerts_polling": row("complete", 60)}}, false},
	} {
		c.source.SourceID, c.source.Batches = "src", 9
		got := guideKinds([]RunMonitorCoverage{c.source}, nil, signatures.KindProviderEvent)
		if refused := len(got) > 0 && got[0].Action == rca.SuggestCheckSource && strings.Contains(got[0].Text, "could not be read"); refused != c.refused || !c.refused && len(got) != 0 {
			t.Errorf("%s: %s", name, suggestionTexts(got))
		}
	}
}

func TestRCAGuidanceOfARun(t *testing.T) {
	a := shippedCheckout(t, checkoutSteps(460), presetReading{"jvm_gc_seconds_rate", readingHost, 0.01, 0.4})
	if signatureVerdict(a, "garbage_collection") != signatures.Supported || len(a.CoverageGuidance) != rca.MaxCoverageGuidance || !rcaLimitation(a, rca.LimitationCoverageGuidanceTruncated) {
		t.Fatalf("%+v\n%+v", a.CoverageGuidance, a.Limitations)
	}
	// What competes with the hypothesis comes first.
	if first := a.CoverageGuidance[0]; first.Signature != "resource_pressure" || first.Text != "Nothing measured CPU or memory." || first.Suggestions[0].SourceID != "prom-src" {
		t.Fatalf("%+v", first)
	}
	for _, g := range a.CoverageGuidance {
		if g.Signature == "garbage_collection" || slices.Contains(g.MissingKinds, signatures.KindGC) || signatures.AboutInference(g.Signature) || len(g.Suggestions) == 0 {
			t.Errorf("%+v", g)
		}
	}
	view := reportRootCauseFromV2(a, nil)
	if len(view.CoverageGuidance) != len(a.CoverageGuidance) || view.CoverageGuidance[0].Title != rcaSignatureTitle("resource_pressure") || view.CoverageGuidance[0].Suggestions[0] != a.CoverageGuidance[0].Suggestions[0].Text {
		t.Fatalf("%+v", view.CoverageGuidance)
	}
	// It goes right after the coverage's sources.
	a.Coverage = []rca.Coverage{{Evidence: "monitor_sources", Sources: []rca.CoverageSource{{ID: "prom-src"}}}}
	verdicts := len(a.Verdicts)
	trimRCAAssessment(a, func() bool { return len(a.CoverageGuidance) == 0 })
	if len(a.Coverage[0].Sources) != 0 || len(a.CoverageGuidance) != 0 || len(a.Verdicts) != verdicts {
		t.Fatalf("%+v", a.Coverage)
	}
}
