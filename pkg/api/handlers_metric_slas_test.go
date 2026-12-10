package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/elastic"
	"github.com/jasonczech/apexload/pkg/prometheus"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestProjectMetricSLAsResponse(t *testing.T) {
	server, _ := newTimeslotServer(t)
	resp := putMetricSLADefaults(t, server, `{"metric_slas":{"defaults":[`+metricSLALatencyDefault+`]}}`)
	if resp.Code != http.StatusOK {
		t.Fatalf("seed defaults: %d %s", resp.Code, resp.Body.String())
	}
	got := httptest.NewRecorder()
	server.mux.ServeHTTP(got, httptest.NewRequest(http.MethodGet, "/api/v1/projects/proj-a/metric-slas", nil))
	if got.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", got.Code, got.Body.String())
	}
	var body ProjectMetricSLAsResponse
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Defaults) != 1 || body.Defaults[0].ID != "route-latency" || body.SettingsRevision == "" {
		t.Fatalf("defaults %+v revision %q", body.Defaults, body.SettingsRevision)
	}
	if len(body.Catalog.RouteLatency) != len(analysis.RouteLatencyMetrics) || body.Limits.MaxDefaults != analysis.MaxMetricSLADefaults {
		t.Fatalf("catalog %+v limits %+v", body.Catalog.RouteLatency, body.Limits)
	}
	packs := map[string]MetricSLAPackCatalog{}
	for _, pack := range body.Catalog.Packs {
		packs[pack.Pack] = pack
	}
	if linux := packs["linux-hosts"]; linux.Dynamic || len(linux.Metrics) == 0 {
		t.Fatalf("linux-hosts catalog %+v", linux)
	}
	if jmx := packs["jmx"]; !jmx.Dynamic || jmx.Metrics == nil {
		t.Fatalf("jmx catalog %+v", jmx)
	}
	// Monitoring is not enabled for proj-a in tests: route latency still works.
	if body.MonitoringEnabled || body.Sources == nil || len(body.Sources) != 0 {
		t.Fatalf("monitoring-disabled shape: enabled=%v sources=%#v", body.MonitoringEnabled, body.Sources)
	}
}

func TestScenarioMetricSLAsPreview(t *testing.T) {
	server, store := newTimeslotServer(t)
	resp := putMetricSLADefaults(t, server, `{"metric_slas":{"defaults":[`+metricSLALatencyDefault+`,{"id":"cpu","family":"monitor","metric":"cpu_usage","unit":"percent","statistic":"max","comparator":"lt","threshold":80,"severity":"fail","enabled":true}]}}`)
	if resp.Code != http.StatusOK {
		t.Fatalf("seed defaults: %d %s", resp.Code, resp.Body.String())
	}
	now := time.Now().UTC()
	if err := store.SaveScript(&dsl.Script{ID: "s1", Name: "S", Protocol: "http", ProjectID: "proj-a", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	off := true
	threshold := 250.0
	goals := &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{
		Overrides:  map[string]analysis.MetricSLAOverride{"route-latency": {Threshold: &threshold}, "cpu": {Disabled: &off}, "gone": {}},
		Additional: []analysis.MetricSLA{scenarioMetricSLA("own-cpu")},
	}}
	if err := store.SaveScenario(&storage.Scenario{ID: "sc1", Name: "Sc", ProjectID: "proj-a", Duration: "1m", CreatedAt: now, GoalConfig: goalConfigForStorage(goals)}, []storage.ScenarioScript{{ScriptID: "s1"}}); err != nil {
		t.Fatal(err)
	}
	got := httptest.NewRecorder()
	server.mux.ServeHTTP(got, httptest.NewRequest(http.MethodGet, "/api/v1/scenarios/sc1/metric-slas", nil))
	if got.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", got.Code, got.Body.String())
	}
	var body ScenarioMetricSLAsResponse
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.SLAs) != 2 || strings.Join(body.OrphanedOverrides, ",") != "gone" || body.ShadowedAdditional == nil {
		t.Fatalf("preview %+v orphans %v", body.SLAs, body.OrphanedOverrides)
	}
	latency, own := body.SLAs[0], body.SLAs[1]
	if latency.SLA.Provenance != analysis.MetricSLAProvenanceScenarioOverride || latency.SLA.Threshold != 250 || latency.Applicability != metricSLAApplicabilityApplies {
		t.Fatalf("latency preview %+v", latency)
	}
	if own.SLA.Provenance != analysis.MetricSLAProvenanceScenario || own.Applicability != metricSLAApplicabilityBlocksStart || !strings.Contains(own.Message, "not enabled") {
		t.Fatalf("monitor preview without monitoring %+v", own)
	}

	missing := httptest.NewRecorder()
	server.mux.ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/api/v1/scenarios/nope/metric-slas", nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing scenario = %d", missing.Code)
	}

	// A scenario SLA that collides with a default id is rejected at save.
	collide := scenarioMetricSLA("route-latency")
	_, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "Collide", ProjectID: "proj-a", Duration: "1m", Groups: []CreateGroupEntry{{ScriptID: "s1", VUsers: 1}}, GoalConfig: &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{collide}}}})
	if err == nil || !strings.Contains(err.Error(), "already used by a system default") {
		t.Fatalf("colliding scenario SLA saved: %v", err)
	}

	// A default created AFTER the scenario was saved must not block later
	// saves or runs: the scenario SLA is shadowed instead.
	if _, err := server.runner.StoreScriptDurable(&dsl.Script{ID: "s-shadow", Name: "s-shadow", Protocol: "http", Version: "1.0.0", ProjectID: "proj-a", Config: dsl.ScriptConfig{BaseURL: "https://example.test"}, Actions: []dsl.Action{{Name: "step", Type: "request", Target: "/"}}}); err != nil {
		t.Fatalf("store script: %v", err)
	}
	saved, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "Before", ProjectID: "proj-a", Duration: "1m", Groups: []CreateGroupEntry{{ScriptID: "s-shadow", VUsers: 1}}, GoalConfig: &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{scenarioMetricSLA("later-default")}}}})
	if err != nil {
		t.Fatalf("save before the default existed: %v", err)
	}
	resp = putMetricSLADefaults(t, server, `{"metric_slas":{"defaults":[`+metricSLALatencyDefault+`,{"id":"cpu","family":"monitor","metric":"cpu_usage","unit":"percent","statistic":"max","comparator":"lt","threshold":80,"severity":"fail","enabled":true},{"id":"later-default","family":"monitor","metric":"mem","unit":"bytes","statistic":"max","comparator":"lt","threshold":1,"severity":"fail","enabled":true}]}}`)
	if resp.Code != http.StatusOK {
		t.Fatalf("add colliding default: %d %s", resp.Code, resp.Body.String())
	}
	if _, _, err := server.runner.UpdateScenario(saved.ID, CreateScenarioRequest{Name: "Renamed", ProjectID: "proj-a", Duration: "1m", Groups: []CreateGroupEntry{{ScriptID: "s-shadow", VUsers: 1}}, GoalConfig: saved.GoalConfig}); err != nil {
		t.Fatalf("an unrelated save was blocked by a later default: %v", err)
	}
	// Copying that scenario carries the shadowed SLA and must save too.
	if _, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "Copy", ProjectID: "proj-a", SourceScenarioID: saved.ID, Duration: "1m", Groups: []CreateGroupEntry{{ScriptID: "s-shadow", VUsers: 1}}, GoalConfig: saved.GoalConfig}); err != nil {
		t.Fatalf("copying a scenario with a shadowed SLA was blocked: %v", err)
	}
	// A brand-new scenario authoring that id is still rejected.
	if _, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "New", ProjectID: "proj-a", Duration: "1m", Groups: []CreateGroupEntry{{ScriptID: "s-shadow", VUsers: 1}}, GoalConfig: saved.GoalConfig}); err == nil || !strings.Contains(err.Error(), "already used by a system default") {
		t.Fatalf("new scenario authoring a default's id: %v", err)
	}
	shadowedResp := httptest.NewRecorder()
	server.mux.ServeHTTP(shadowedResp, httptest.NewRequest(http.MethodGet, "/api/v1/scenarios/"+saved.ID+"/metric-slas", nil))
	var shadowedBody ScenarioMetricSLAsResponse
	if err := json.Unmarshal(shadowedResp.Body.Bytes(), &shadowedBody); err != nil || strings.Join(shadowedBody.ShadowedAdditional, ",") != "later-default" {
		t.Fatalf("preview of a shadowed SLA: %d %s", shadowedResp.Code, shadowedResp.Body.String())
	}
}

func TestPreviewMetricSLAApplicability(t *testing.T) {
	sla := analysis.ResolvedMetricSLA{MetricSLA: scenarioMetricSLA("cpu")}
	declares := func(id, pack, unit string) MetricSLASourceSummary {
		return MetricSLASourceSummary{ID: id, Pack: pack, Enabled: true, Metrics: []analysis.MetricSLACatalogEntry{{Metric: "cpu_usage", Unit: unit}}}
	}
	cases := []struct {
		name     string
		mutate   func(*analysis.ResolvedMetricSLA)
		attached []MetricSLASourceSummary
		want     string
		message  string
	}{
		{"applies", nil, []MetricSLASourceSummary{declares("a", "prometheus-query", "percent")}, metricSLAApplicabilityApplies, "Reported"},
		{"unit mismatch", nil, []MetricSLASourceSummary{declares("a", "prometheus-query", "ratio")}, metricSLAApplicabilityNotApplicable, "in ratio, not percent"},
		{"empty unit vs declared unit", func(s *analysis.ResolvedMetricSLA) { s.Unit = "" }, []MetricSLASourceSummary{declares("a", "prometheus-query", "percent")}, metricSLAApplicabilityNotApplicable, "set the SLA's unit to percent"},
		{"empty unit vs unitless provider", func(s *analysis.ResolvedMetricSLA) { s.Unit = "" }, []MetricSLASourceSummary{declares("a", "elastic", "")}, metricSLAApplicabilityNotApplicable, "No attached monitor"},
		{"dynamic", nil, []MetricSLASourceSummary{{ID: "j", Pack: "jmx", Dynamic: true, Enabled: true}}, metricSLAApplicabilityUnknown, "run time"},
		{"nothing attached", nil, nil, metricSLAApplicabilityNotApplicable, "No attached monitor"},
		{"pinned elsewhere", func(s *analysis.ResolvedMetricSLA) { s.SourceID = "b" }, []MetricSLASourceSummary{declares("a", "prometheus-query", "percent")}, metricSLAApplicabilityNotApplicable, "pinned"},
		{"pack filter", func(s *analysis.ResolvedMetricSLA) { s.Pack = "linux-hosts" }, []MetricSLASourceSummary{declares("a", "prometheus-query", "percent")}, metricSLAApplicabilityNotApplicable, "No attached"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			candidate := sla
			if tc.mutate != nil {
				tc.mutate(&candidate)
			}
			got := previewMetricSLA(candidate, true, false, tc.attached)
			if got.Applicability != tc.want || !strings.Contains(got.Message, tc.message) {
				t.Fatalf("got %+v", got)
			}
		})
	}
	latency := analysis.ResolvedMetricSLA{MetricSLA: analysis.MetricSLA{Family: analysis.MetricSLAFamilyNetworkLatency, Severity: "fail"}, Provenance: analysis.MetricSLAProvenanceSystemDefault}
	if got := previewMetricSLA(latency, false, false, nil); got.Applicability != metricSLAApplicabilityApplies {
		t.Fatalf("route latency needs no monitoring: %+v", got)
	}
	if got := previewMetricSLA(latency, true, true, nil); got.Applicability != metricSLAApplicabilityNotApplicable || !strings.Contains(got.Message, "local runs") {
		t.Fatalf("route latency default on a distributed controller: %+v", got)
	}
	latency.Provenance = analysis.MetricSLAProvenanceScenario
	if got := previewMetricSLA(latency, true, true, nil); got.Applicability != metricSLAApplicabilityNotEvaluated || !strings.Contains(got.Message, "Inconclusive") {
		t.Fatalf("scenario route latency SLA on a distributed controller: %+v", got)
	}
	// A scenario's own SLA is never "not applicable": it either cannot be
	// judged or blocks the start.
	own := sla
	own.Provenance = analysis.MetricSLAProvenanceScenario
	if got := previewMetricSLA(own, true, false, nil); got.Applicability != metricSLAApplicabilityNotEvaluated || !strings.Contains(got.Message, "Inconclusive") {
		t.Fatalf("scenario SLA with nothing attached: %+v", got)
	}
	own.Severity = "warning"
	if got := previewMetricSLA(own, true, false, nil); got.Applicability != metricSLAApplicabilityNotEvaluated || strings.Contains(got.Message, "Inconclusive") {
		t.Fatalf("warning scenario SLA: %+v", got)
	}
	if got := previewMetricSLA(own, false, false, nil); got.Applicability != metricSLAApplicabilityBlocksStart {
		t.Fatalf("scenario monitor SLA without monitoring: %+v", got)
	}
	// A scenario SLA pinned to a source that is not bound blocks the start;
	// one pinned to a bound but disabled source is merely not judged.
	pinned := own
	pinned.SourceID = "missing"
	if got := previewMetricSLA(pinned, true, false, []MetricSLASourceSummary{declares("a", "prometheus-query", "percent")}); got.Applicability != metricSLAApplicabilityBlocksStart {
		t.Fatalf("unattached pinned source: %+v", got)
	}
	disabledSource := declares("missing", "prometheus-query", "percent")
	disabledSource.Enabled = false
	if got := previewMetricSLA(pinned, true, false, []MetricSLASourceSummary{disabledSource}); got.Applicability != metricSLAApplicabilityNotEvaluated {
		t.Fatalf("attached but disabled pinned source: %+v", got)
	}
}

func TestMetricSLASourceMetrics(t *testing.T) {
	metrics, dynamic := metricSLASourceMetrics(storage.MonitorSource{Pack: "prometheus-query", Prometheus: &prometheus.Selection{Queries: []prometheus.Query{{Name: "cpu_usage", Unit: "percent"}}}})
	if dynamic || len(metrics) != 1 || metrics[0].Metric != "cpu_usage" || metrics[0].Unit != "percent" {
		t.Fatalf("prometheus %+v %v", metrics, dynamic)
	}
	metrics, dynamic = metricSLASourceMetrics(storage.MonitorSource{Pack: "linux-hosts"})
	if dynamic || len(metrics) != 3 {
		t.Fatalf("linux-hosts %+v %v", metrics, dynamic)
	}
	if metrics, dynamic = metricSLASourceMetrics(storage.MonitorSource{Pack: "jdbc"}); !dynamic || len(metrics) != 0 {
		t.Fatalf("jdbc %+v %v", metrics, dynamic)
	}
	// Elastic units follow what the collector puts on its points.
	for _, tc := range []struct {
		definition elastic.MetricDefinition
		want       string
	}{
		{elastic.MetricDefinition{Unit: "", Statistic: "avg"}, ""},
		{elastic.MetricDefinition{Unit: "", Statistic: "count"}, "count"},
		{elastic.MetricDefinition{Unit: "bytes", Statistic: "cardinality"}, "count"},
		{elastic.MetricDefinition{Unit: "s", Statistic: "max"}, "ms"},
		{elastic.MetricDefinition{Unit: "percent", Statistic: "avg"}, "percent"},
	} {
		if got := elasticCollectedUnit(tc.definition); got != tc.want {
			t.Fatalf("%+v: unit %q, want %q", tc.definition, got, tc.want)
		}
	}
}
