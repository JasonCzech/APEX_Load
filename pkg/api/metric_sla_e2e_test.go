package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// pacedMetricSLAProtocol completes each action after a short pause so a
// multi-second run stays small.
type pacedMetricSLAProtocol struct{}

func (*pacedMetricSLAProtocol) Name() string                               { return "metric-sla-e2e" }
func (*pacedMetricSLAProtocol) Init(context.Context, map[string]any) error { return nil }
func (*pacedMetricSLAProtocol) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	select {
	case <-ctx.Done():
	case <-time.After(200 * time.Millisecond):
	}
	return &protocol.Result{ActionName: action.Name, BusinessTransaction: true, StartTime: time.Now(), Success: true, Duration: 200 * time.Millisecond}, nil
}
func (*pacedMetricSLAProtocol) Teardown(context.Context) error    { return nil }
func (*pacedMetricSLAProtocol) HealthCheck(context.Context) error { return nil }

// runMetricSLAEndToEnd runs a real local test against a reachable target
// with one system default written through the settings update path, and
// returns the archived manifest and the sla-status report.
func runMetricSLAEndToEnd(t *testing.T, limitMs float64) (*RunArchiveManifest, SLABreachReport) {
	t.Helper()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(target.Close)
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "metric-sla-e2e.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	protocolName := registerRunnerTestProtocol(t, "metric-sla-e2e", func() protocol.Protocol { return &pacedMetricSLAProtocol{} })
	server := NewServer(ServerConfig{Store: store})
	runner := server.runner
	settings := runner.GetSystemSettings()
	settings.General.MetricsIntervalSeconds = 1
	settings.MetricSLAs.Defaults = []analysis.MetricSLA{{ID: "route-latency", Name: "Route latency", Family: analysis.MetricSLAFamilyNetworkLatency, Metric: "latency_ms", Unit: "ms", Statistic: "max", Comparator: "lte", Threshold: limitMs, Severity: "fail", MinCoveragePct: 50, Enabled: true}}
	if _, err := runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	runner.StoreScript(&dsl.Script{
		ID: "metric-sla-e2e-script", Name: "Metric SLA e2e", Protocol: protocolName, Version: "1.0.0",
		Config:  dsl.ScriptConfig{BaseURL: target.URL},
		Actions: []dsl.Action{{Name: "transaction", Type: "request", Target: "/"}},
	})
	created, err := runner.CreateTest(CreateTestRequest{Name: "Metric SLA e2e", Duration: "12s", ScriptID: "metric-sla-e2e-script", VUsers: 1})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	if err := runner.StartTest(created.ID); err != nil {
		t.Fatalf("StartTest: %v", err)
	}
	waitForTestStatusWithin(t, runner, created.ID, 90*time.Second, "COMPLETE")
	var manifest *RunArchiveManifest
	deadline := time.Now().Add(60 * time.Second)
	for {
		manifest, err = runner.GetRunArchiveManifest(created.ID)
		if err == nil && manifest.MetricSLAEvaluation != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("metric SLAs were not evaluated: %v %+v", err, manifest)
		}
		time.Sleep(200 * time.Millisecond)
	}
	code, report := getSLAStatus(t, server, created.ID)
	if code != http.StatusOK {
		t.Fatalf("sla-status %d", code)
	}
	return manifest, report
}

func TestMetricSLAEndToEndFailsRunOnBreach(t *testing.T) {
	manifest, report := runMetricSLAEndToEnd(t, 0.000001)
	freeze := metricSLAsFromManifest(manifest)
	if freeze == nil || len(freeze.SLAs) != 1 || freeze.SLAs[0].Provenance != analysis.MetricSLAProvenanceSystemDefault || freeze.SLAs[0].ID == "" {
		t.Fatalf("frozen set %+v", freeze)
	}
	if len(manifest.MetricSLAResults) != 1 {
		t.Fatalf("results %+v", manifest.MetricSLAResults)
	}
	result := manifest.MetricSLAResults[0]
	if result.Status != analysis.MetricSLAStatusFail || result.SeriesEvaluated < 1 || !manifest.SLABreached {
		t.Fatalf("breach not recorded: %+v (breached %t)", result, manifest.SLABreached)
	}
	verdict := deriveReportVerdict(&RunArchiveReport{Manifest: manifest, Completeness: RunArchiveCompletenessScore{ScorePct: 100, Status: "complete"}})
	if verdict.Status != reportVerdictFail {
		t.Fatalf("verdict %+v", verdict)
	}
	if !report.SLABreached || !report.MetricSLAsFrozen || len(report.MetricSLAResults) != 1 || report.MetricSLAResults[0].Status != analysis.MetricSLAStatusFail {
		t.Fatalf("sla-status %+v", report)
	}
}

func TestMetricSLAEndToEndPasses(t *testing.T) {
	manifest, report := runMetricSLAEndToEnd(t, 60000)
	if len(manifest.MetricSLAResults) != 1 || manifest.MetricSLAResults[0].Status != analysis.MetricSLAStatusPass || manifest.SLABreached {
		t.Fatalf("results %+v", manifest.MetricSLAResults)
	}
	if manifest.SLAEvaluated {
		t.Fatal("a system default alone must not mark the run's SLAs evaluated")
	}
	if report.SLABreached || len(report.MetricSLAResults) != 1 || report.MetricSLAResults[0].Status != analysis.MetricSLAStatusPass {
		t.Fatalf("sla-status %+v", report)
	}
}

func TestQueuedRunFreezesAtAdmission(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "metric-sla-queued.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	protocolName := registerRunnerTestProtocol(t, "metric-sla-queued", func() protocol.Protocol { return &pacedMetricSLAProtocol{} })
	runner := NewTestRunner(1, NewHub(), store) // one run at a time: the second queues
	setLimit := func(limit float64) {
		settings := runner.GetSystemSettings()
		settings.MetricSLAs.Defaults = []analysis.MetricSLA{{ID: "route", Family: analysis.MetricSLAFamilyNetworkLatency, Metric: "latency_ms", Unit: "ms", Statistic: "max", Comparator: "lte", Threshold: limit, Severity: "fail", Enabled: true}}
		if _, err := runner.UpdateSystemSettings(settings); err != nil {
			t.Fatal(err)
		}
	}
	setLimit(100)
	runner.StoreScript(&dsl.Script{ID: "queued-script", Name: "Queued", Protocol: protocolName, Version: "1.0.0", Config: dsl.ScriptConfig{BaseURL: "https://example.test"}, Actions: []dsl.Action{{Name: "t", Type: "request", Target: "/"}}})
	first, err := runner.CreateTest(CreateTestRequest{Name: "first", Duration: "1m", ScriptID: "queued-script", VUsers: 1})
	if err != nil {
		t.Fatal(err)
	}
	second, err := runner.CreateTest(CreateTestRequest{Name: "second", Duration: "1m", ScriptID: "queued-script", VUsers: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.StartTest(first.ID); err != nil {
		t.Fatal(err)
	}
	waitForTestStatusWithin(t, runner, first.ID, 30*time.Second, "RUNNING")
	if err := runner.StartTest(second.ID); err != nil {
		t.Fatal(err)
	}
	queued, _ := runner.GetTest(second.ID)
	if queued.initialArchiveProvenance != nil {
		t.Fatalf("a queued run (%s) must not be frozen yet", queued.Status)
	}
	setLimit(250) // changed while the second run waits in the queue
	if err := runner.StopTest(first.ID); err != nil {
		t.Fatal(err)
	}
	waitForTestStatusWithin(t, runner, second.ID, 60*time.Second, "RUNNING")
	admitted, _ := runner.GetTest(second.ID)
	if admitted.initialArchiveProvenance == nil || admitted.initialArchiveProvenance.MetricSLAs == nil || len(admitted.initialArchiveProvenance.MetricSLAs.SLAs) != 1 || admitted.initialArchiveProvenance.MetricSLAs.SLAs[0].Threshold != 250 {
		t.Fatalf("queued run must freeze the settings in force when admitted: %+v", admitted.initialArchiveProvenance)
	}
	_ = runner.StopTest(second.ID)
}
