package api

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/collectoragent"
	"github.com/jasonczech/apexload/pkg/elastic"
	"github.com/jasonczech/apexload/pkg/metricsemantics"
	"github.com/jasonczech/apexload/pkg/prometheus"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// shippedPrometheusQueries are the packs' queries and the dashboard's presets,
// by the pack that ships them.
func shippedPrometheusQueries(t *testing.T) map[string][]prometheus.Query {
	t.Helper()
	out := map[string][]prometheus.Query{}
	for _, pack := range prometheus.InferenceMetricPacks() {
		queries, err := pack.BuildQueries(prometheus.PackRenderOptions{})
		if err != nil {
			t.Fatal(err)
		}
		out[pack.ID] = queries
	}
	body, err := os.ReadFile("../prometheus/testdata/dashboard-presets.json")
	if err != nil {
		t.Fatal(err)
	}
	var presets []prometheus.Query
	if err := json.Unmarshal(body, &presets); err != nil {
		t.Fatal(err)
	}
	out[metricsemantics.PackPrometheusPresets] = presets
	return out
}

// Every metric the platform ships says what it measures, so a new one cannot
// silently read as nothing or as the wrong cause, and the table claims no pack
// emits what it does not.
func TestRCAMetricSemanticsCoverEveryShippedMetric(t *testing.T) {
	emitted := map[string]bool{}
	check := func(namespace, key, pack string) metricsemantics.Entry {
		entry, ok := metricsemantics.Lookup(namespace, key)
		if !ok {
			t.Errorf("%s/%s has no entry in pkg/metricsemantics", namespace, key)
		} else if !slices.Contains(entry.Packs, pack) {
			t.Errorf("%s is not listed as emitted by %s", entry.ID(), pack)
		}
		emitted[namespace+"/"+key] = true
		return entry
	}
	for pack, queries := range shippedPrometheusQueries(t) {
		for _, q := range queries {
			entry := check(metricsemantics.PrometheusQuery, q.ID, pack)
			base, follows, names := prometheus.ExpressionMetrics(q)
			for _, metric := range entry.Metrics {
				if !slices.Contains(names, metric) && len(entry.Metrics) == 1 {
					t.Errorf("%s does not read %s", q.ID, metric)
				}
			}
			if _, ok := metricsemantics.Query(q.ID, names); !ok {
				t.Errorf("the shipped %s is not recognized", q.ID)
			}
			if _, ok := metricsemantics.Metric(metricsemantics.PrometheusMetric, base.Name, selectedPart(base, nil)); follows && !ok {
				t.Errorf("%s follows %s, which has no entry", q.ID, base.Name)
			}
			if !sameUnit(entry.Unit, q.Unit) {
				t.Errorf("%s is in %s, listed in %s", q.ID, q.Unit, entry.Unit)
			}
		}
	}
	for _, pack := range prometheus.InferenceMetricPacks() {
		for _, q := range pack.Queries {
			entry, _ := metricsemantics.Lookup(metricsemantics.PrometheusQuery, q.ID)
			if want := append([]string{q.PrimaryMetric}, q.FallbackMetrics...); !slices.Equal(entry.Metrics, want) {
				t.Errorf("%s reads %v, listed %v", q.ID, want, entry.Metrics)
			}
		}
	}
	for profile, contract := range map[string][]MonitoringMetricSpec{gpuInferenceMonitoringProfile().ID: gpuInferenceMetricContract(), oracleDBMonitoringProfile().ID: oracleDBMetricContract()} {
		for _, spec := range contract {
			check(metricsemantics.Canonical, spec.CanonicalName, profile)
		}
	}
	for _, product := range []string{elastic.ProductElasticsearch, elastic.ProductOpenSearch} {
		for name, unit := range elastic.HealthMetrics(product) {
			if entry := check(metricsemantics.Canonical, name, product); !sameUnit(entry.Unit, unit) {
				t.Errorf("%s is in %s, listed in %s", name, unit, entry.Unit)
			}
		}
	}
	for pack, metrics := range collectoragent.FixedPackMetrics() {
		for _, m := range metrics {
			if entry := check(metricsemantics.Collector, pack+"/"+m.Metric, pack); !sameUnit(entry.Unit, m.Unit) {
				t.Errorf("%s/%s is in %s, listed in %s", pack, m.Metric, m.Unit, entry.Unit)
			}
		}
	}
	// The Java packs' metrics are named in their runner.
	source, err := os.ReadFile("../../runners/monitor-java/ApexMonitor.java")
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range strings.Split(string(source), `metric("`)[1:] {
		name, _, _ := strings.Cut(part, `"`)
		pack := "jmx"
		if strings.HasPrefix(name, "jdbc.") {
			pack = "jdbc"
		}
		check(metricsemantics.Collector, pack+"/"+name, pack)
	}
	for _, entry := range metricsemantics.All() {
		if len(entry.Packs) > 0 && !emitted[entry.ID()] {
			t.Errorf("%s is listed as emitted by %v, which does not", entry.ID(), entry.Packs)
		}
	}
}

// Without its frozen query a shipped metric is read by its name, which must
// then say the same of any cause.
func TestShippedMetricNamesReadAsTheirCause(t *testing.T) {
	for _, queries := range shippedPrometheusQueries(t) {
		for _, q := range queries {
			entry, _ := metricsemantics.Lookup(metricsemantics.PrometheusQuery, q.ID)
			want := entry.Kind
			if entry.Role != metricsemantics.RoleCause && want != signatures.KindTTFT && want != signatures.KindTPOT {
				want = ""
			}
			if got := signatures.Classify(q.Name + " " + q.ID); got != want {
				t.Errorf("%q: the keywords read %q, declared %q", q.Name, got, want)
			}
		}
	}
}
