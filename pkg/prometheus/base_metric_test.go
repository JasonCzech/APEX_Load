package prometheus

import (
	"slices"
	"testing"
	"time"
)

func TestExpressionMetricsFollowsOneMetric(t *testing.T) {
	for expr, want := range map[string]BaseMetric{
		`node_memory_MemAvailable_bytes`:                                  {Name: "node_memory_MemAvailable_bytes", Scale: 1},
		`{__name__="up_time"}`:                                            {Name: "up_time", Scale: 1},
		`avg by (pod) (vllm:kv_cache_usage_perc) * 100`:                   {Name: "vllm:kv_cache_usage_perc", Scale: 100},
		`(2) * max(cache_ratio{pod="a"} / 4)`:                             {Name: "cache_ratio", Scale: 0.5},
		`sum by (pod) (rate(container_cpu_usage_seconds_total[2m]))`:      {Name: "container_cpu_usage_seconds_total", Scale: 1, Reshaped: true},
		`sum(queue_messages)`:                                             {Name: "queue_messages", Scale: 1, Reshaped: true},
		`min(increase(kube_pod_container_status_restarts_total[5m]))`:     {Name: "kube_pod_container_status_restarts_total", Scale: 1, Reshaped: true},
		`avg(irate(node_cpu_seconds_total{mode="idle"}[1m])) * (100) * 2`: {Name: "node_cpu_seconds_total", Scale: 200, Reshaped: true},
	} {
		got, ok, names := ExpressionMetrics(Query{Expression: expr})
		if !ok || got.Name != want.Name || got.Scale != want.Scale || got.Reshaped != want.Reshaped || !slices.Contains(names, want.Name) {
			t.Errorf("%s: %+v %v %v", expr, got, ok, names)
		}
	}
}

func TestExpressionMetricsReadsItsWindow(t *testing.T) {
	for expr, want := range map[string]time.Duration{
		`up`:               0,
		`sum(rate(a[5m]))`: 5 * time.Minute,
		`histogram_quantile(0.95, sum by (le) (rate(a_bucket[2m])))`: 2 * time.Minute,
		`max_over_time(rate(a[1m])[10m:30s])`:                        10 * time.Minute,
	} {
		if got, _, _ := ExpressionMetrics(Query{Expression: expr}); got.Window != want {
			t.Errorf("%s: %s", expr, got.Window)
		}
	}
}

func TestExpressionMetricsFollowsNothingThatCouldTurnAround(t *testing.T) {
	for expr, names := range map[string]int{
		`1 - node_memory_free_ratio`:  1,
		`100 / requests_per_second`:   1,
		`free_bytes / total_bytes`:    2,
		`free_bytes * -1`:             1,
		`-free_bytes`:                 1,
		`free_bytes * 0`:              1,
		`free_bytes > 5`:              1,
		`free_bytes + 5`:              1,
		`a_total * b_total`:           2,
		`count(up)`:                   1,
		`topk(3, cpu_seconds)`:        1,
		`stddev(cpu_seconds)`:         1,
		`deriv(free_bytes[5m])`:       1,
		`{job="cart"}`:                0,
		`rate(cpu_total[1m:10s])`:     1,
		`sum(`:                        0,
		`cpu{pod={{param.missing}}}`:  0,
		`histogram_quantile(0.95, x)`: 1,
	} {
		if got, ok, read := ExpressionMetrics(Query{Expression: expr}); ok || len(read) != names {
			t.Errorf("%s: followed %+v (%v), names %v", expr, got, ok, read)
		}
	}
}

func TestExpressionMetricsReadsParametersAndLabels(t *testing.T) {
	q := Query{Expression: `node_cpu_seconds_total{mode={{param.mode}}}`, Parameters: map[string]Parameter{"mode": {Type: "label_value", Value: "idle"}}}
	got, ok, _ := ExpressionMetrics(q)
	if !ok || !got.Only("mode", "idle") || got.Only("mode", "user") || got.Only("cpu", "idle") {
		t.Fatalf("%+v %v", got, ok)
	}
	for expr, only := range map[string]bool{`c{mode=~"idle"}`: true, `c{mode=~"idle|iowait"}`: false, `c{mode!="idle"}`: false, `c`: false} {
		if got, _, _ := ExpressionMetrics(Query{Expression: expr}); got.Only("mode", "idle") != only {
			t.Errorf("%s: only idle should be %v", expr, only)
		}
	}
}

func TestLeadingMetricSaysWhichWayTheValueMoves(t *testing.T) {
	for expr, want := range map[string]int{
		`100 * sum(free) / sum(total)`:                                        1,
		`100 * (1 - sum(free) / sum(total))`:                                  -1,
		`(total - free) / total`:                                              -1,
		`sum(rate(free[2m])) / (sum(rate(free[2m])) + sum(rate(other[2m])))`:  1,
		`sum(rate(other[2m])) / (sum(rate(free[2m])) + sum(rate(other[2m])))`: -1,
		`100 * clamp_min(1 - free / total, 0)`:                                -1,
		`free * -1`:                                                           -1,
		`-free / total`:                                                       -1,
		`free > 5`:                                                            1,
		`free or other`:                                                       1,
		`histogram_quantile(0.9, rate(free[5m]))`:                             1,
		`avg_over_time(free[5m:1m])`:                                          1,
		`free - free offset 5m`:                                               0,
		`stddev(free)`:                                                        0,
		`deriv(free[5m])`:                                                     0,
		`free > bool 5`:                                                       0,
		`total`:                                                               0,
	} {
		base, got := LeadingMetric(Query{Expression: expr}, []string{"free"})
		if got != want || got != 0 && base.Name != "free" {
			t.Errorf("%s: %d %+v, want %d", expr, got, base, want)
		}
	}
}

// A sum is of several things, however it is dressed up, until one total is divided
// by another.
func TestLeadingMetricSaysWhatAddsUp(t *testing.T) {
	for expr, want := range map[string]bool{
		`100 * sum by (instance) (rate(busy[2m])) or vector(0)`: true,
		`round(100 * sum by (instance) (rate(busy[2m])))`:       true,
		`clamp_max(sum(busy) * 100, 100)`:                       true,
		`100 * (1 - sum(busy))`:                                 true,
		`sum(busy) / 4`:                                         true,
		`sum(busy / limit)`:                                     true,
		`sum(max by (disk) (busy))`:                             true,
		`max(sum by (host) (busy))`:                             true,
		`100 * sum(busy) / sum(limit)`:                          false,
		`100 * clamp_min(1 - sum(busy) / sum(limit), 0)`:        false,
		`sum(busy) / (sum(busy) + sum(idle))`:                   false,
		`100 * max by (instance) (rate(busy[2m])) or vector(0)`: false,
		`max(busy) + sum(idle)`:                                 false,
		`sum_over_time(busy[5m])`:                               false,
		`busy / limit or vector(0)`:                             false,
	} {
		if base, sign := LeadingMetric(Query{Expression: expr}, []string{"busy"}); sign == 0 || base.Summed != want {
			t.Errorf("%s: %+v (%d), want summed %t", expr, base, sign, want)
		}
	}
}

// An average within one host is that host's own value, also where the busiest host is
// then picked; one over hosts is no host's.
func TestBaseMetricSaysWhatAnAverageIsOf(t *testing.T) {
	for expr, want := range map[string]bool{
		`avg by (host) (busy)`:                                   true,
		`max(avg by (host) (busy))`:                              true,
		`max(100 * (1 - avg by (host) (busy)))`:                  true,
		`max(sum by (host) (busy) / sum by (host) (total))`:      true,
		`max(avg by (host) (busy) + avg by (host, mode) (busy))`: true,
		`avg(busy)`:                                                  false,
		`avg(avg by (host) (busy))`:                                  false,
		`avg(max by (host) (busy))`:                                  false,
		`avg without (cpu) (busy)`:                                   false,
		`max(avg by (host) (busy) + avg by (rack) (busy))`:           false,
		`sum(avg by (host) (busy)) / sum(total)`:                     false,
		`max by (host) (busy)`:                                       false,
		`max by (rack) (sum by (rack) (busy) / sum by (rack) (all))`: false,
	} {
		base, _ := LeadingMetric(Query{Expression: expr}, []string{"busy"})
		if got := base.AveragedBy("host"); got != want {
			t.Errorf("%s: %t in %+v", expr, got, base)
		}
		if followed, ok, _ := ExpressionMetrics(Query{Expression: expr}); ok && followed.AveragedBy("host") != want {
			t.Errorf("%s, followed: %+v", expr, followed)
		}
	}
}

func TestBaseMetricNever(t *testing.T) {
	for expr, never := range map[string]bool{`c{status!="true"}`: true, `c{status=~"false|unknown"}`: true, `c{status="true"}`: false, `c{status=~"true|false"}`: false, `c`: false} {
		if got, _, _ := ExpressionMetrics(Query{Expression: expr}); got.Never("status", "true") != never {
			t.Errorf("%s: never true should be %v", expr, never)
		}
	}
}
