package api

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/metricsemantics"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/prometheus"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// presetReading is what a shipped preset returned through the checkout run:
// good until it went bad at 150 s.
type presetReading struct {
	preset    string
	labels    map[string]string
	good, bad float64
}

func (r presetReading) points() []analysis.MetricPoint {
	var out []analysis.MetricPoint
	for second := 0; second < 360; second += 10 {
		value := r.good * (1 + 0.01*float64(second/10%3))
		if second >= 150 {
			value = r.bad * (1 - 0.01*float64(second/10%3))
		}
		out = append(out, analysis.MetricPoint{Source: "prom-src", MetricName: r.preset, Kind: analysis.KindGauge, Quality: analysis.QualityValid, TimestampUTC: eventAt(float64(second)), Value: &value, Dimensions: r.labels,
			Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderPrometheus, MetricID: r.preset, QueryID: r.preset, Mode: "evaluation_point", EvaluationStepSeconds: 10, Statistic: "gauge"}})
	}
	return out
}

var (
	readingHost       = map[string]string{"job": "payments", "instance": "10.0.0.7:9100"}
	readingPod        = map[string]string{"namespace": "shop", "pod": "payments-7d9f8b6c5d-x2x4z"}
	readingDatabase   = map[string]string{"job": "payments", "instance": "10.0.0.7:9187", "datname": "orders"}
	readingNode       = map[string]string{"node": "node-a"}
	readingDeployment = map[string]string{"namespace": "shop", "deployment": "payments"}
)

// shippedReadings feed each signature on a typed kind from presets alone.
var shippedReadings = map[string][]presetReading{
	"cpu_throttling":     {{"pod_cpu_throttled_percent", readingPod, 1, 60}},
	"disk_io_saturation": {{"host_disk_busy_percent", readingHost, 12, 99}, {"host_disk_queue", readingHost, 0.4, 30}},
	"network_loss":       {{"host_tcp_retransmits", readingHost, 1, 80}, {"host_network_receive_drops", readingHost, 0, 50}, {"pod_network_receive_drops", readingPod, 0, 50}},
	"thread_exhaustion":  {{"tomcat_threads_busy_percent", readingHost, 20, 100}, {"executor_queued_tasks", map[string]string{"job": "payments", "instance": "10.0.0.7:9100", "name": "orders"}, 0, 40}},
	"cache_miss_storm":   {{"redis_cache_hit_percent", readingHost, 96, 11}},
	"slow_query":         {{"postgres_statement_time_ms", readingDatabase, 4, 300}, {"mysql_statement_time_ms", readingHost, 4, 300}},
	"replication_lag":    {{"postgres_replication_lag_seconds", readingHost, 0.1, 40}, {"mysql_replication_lag_seconds", readingHost, 0, 40}},
	"circuit_breaker":    {{"circuit_breaker_open_percent", map[string]string{"job": "payments", "instance": "10.0.0.7:9100", "name": "bank"}, 0, 100}},
	"node_pressure":      {{"node_condition_pressure", readingNode, 0, 100}, {"node_condition_not_ready", readingNode, 0, 100}, {"pods_evicted", map[string]string{"namespace": "shop"}, 0, 3}},
	"autoscaling_lag":    {{"deployment_replicas_desired", readingDeployment, 2, 6}},
	"deployment_change":  {{"deployment_rollout_percent", readingDeployment, 0, 75}},
}

// shippedBeside are what a signature needs measured beside each reading, and
// which did not change.
var shippedBeside = map[string][]presetReading{"autoscaling_lag": {{"deployment_replicas_available", readingDeployment, 2, 2}}}

// failingSteps are the checkout's with its payment slower and failing
// from 200 s.
func failingSteps() []checkoutStep {
	steps := checkoutSteps(460)
	steps[1].mutate = func(i int, tx *TransactionEvent) {
		if i >= 200 {
			tx.Success, tx.StatusCode, tx.ErrorMessage = false, 503, "HTTP 503"
		}
	}
	return steps
}

// shippedCheckout is the checkout run a source of those presets watched.
func shippedCheckout(t *testing.T, steps []checkoutStep, readings ...presetReading) *rca.Assessment {
	t.Helper()
	presets := shippedPrometheusQueries(t)[metricsemantics.PackPrometheusPresets]
	var queries []prometheus.Query
	var points []analysis.MetricPoint
	for _, r := range readings {
		i := slices.IndexFunc(presets, func(q prometheus.Query) bool { return q.ID == r.preset })
		if i < 0 {
			t.Fatalf("%s is not shipped", r.preset)
		}
		if !slices.ContainsFunc(queries, func(q prometheus.Query) bool { return q.ID == r.preset }) {
			queries = append(queries, presets[i])
		}
		for _, p := range r.points() {
			p.Unit = presets[i].Unit
			points = append(points, p)
		}
	}
	return monitoredCheckout(t, steps, "http:payments.shop.local", queries, points)
}

func signatureVerdict(a *rca.Assessment, signature string) string {
	verdict := ""
	for _, v := range a.Verdicts {
		for _, s := range v.Signatures {
			if s.Signature == signature && (verdict == "" || s.Verdict == signatures.Supported) {
				verdict = s.Verdict
			}
		}
	}
	return verdict
}

// Every signature on a typed kind can be judged from what the platform ships:
// each of its presets supports it when it went bad before the slowdown,
// contradicts it when it got better, and without them it lacks its evidence.
func TestRCAShippedPresetsFeedTheirSignatures(t *testing.T) {
	steps := failingSteps()
	var all []presetReading
	for _, signature := range slices.Sorted(maps.Keys(shippedReadings)) {
		for _, reading := range shippedReadings[signature] {
			// A run too short to call a metric steady can still see one improve.
			all = append(all, presetReading{reading.preset, reading.labels, reading.bad, reading.good})
			t.Run(fmt.Sprintf("%s from %s", signature, reading.preset), func(t *testing.T) {
				a := shippedCheckout(t, steps, append([]presetReading{reading}, shippedBeside[signature]...)...)
				want := rca.ConfidenceHigh
				if signature == "slow_query" {
					// Without the database's waits it may be one of them.
					want = rca.ConfidenceMedium
				}
				if h := rcaHypothesis(a, signature); h == nil || h.Confidence != want {
					t.Fatalf("%+v\n%+v\n%+v", h, a.Anomalies, a.Verdicts)
				}
			})
		}
	}
	for _, beside := range shippedBeside {
		all = append(all, beside...)
	}
	better, unwatched := shippedCheckout(t, steps, all...), shippedCheckout(t, steps)
	for signature := range shippedReadings {
		if got := signatureVerdict(better, signature); got != signatures.Contradicted {
			t.Errorf("%s on metrics that got better: %q", signature, got)
		}
		if got := signatureVerdict(unwatched, signature); got != signatures.MissingEvidence {
			t.Errorf("%s without its metrics: %q", signature, got)
		}
	}
}

// Row lock time tells a slow MySQL statement from a waiting one, where it is of
// the same server.
func TestRCAShippedPresetsTellASlowQueryFromAWait(t *testing.T) {
	slow := presetReading{"mysql_statement_time_ms", readingHost, 4, 300}
	other := map[string]string{"job": "ledger", "instance": "10.0.0.8:9100"}
	for name, c := range map[string]struct {
		labels map[string]string
		reason string
	}{
		"its own waits":      {readingHost, "database waits rose too"},
		"another database's": {other, "waits were not measured"},
	} {
		a := shippedCheckout(t, checkoutSteps(460), slow, presetReading{"mysql_row_lock_time", c.labels, 0, 5})
		h := rcaHypothesis(a, "slow_query")
		if h == nil || h.Confidence != rca.ConfidenceMedium || !strings.Contains(strings.Join(h.ConfidenceReasons, "\n"), c.reason) || signatureVerdict(a, "database_wait") != signatures.Supported {
			t.Errorf("%s: %+v", name, h)
		}
	}
}

// The dashboard names signatures as the report does.
func TestRCASignatureTitlesMatchTheDashboards(t *testing.T) {
	source, err := os.ReadFile("../../dashboard/src/components/rca/rcaModel.ts")
	if err != nil {
		t.Fatal(err)
	}
	for name, title := range rcaSignatureTitles {
		if !strings.Contains(string(source), fmt.Sprintf("  %s: '%s',\n", name, title)) {
			t.Errorf("the dashboard does not call %s %q", name, title)
		}
	}
}
