package api

import (
	"context"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
)

func latencyDefault(id string, threshold float64) analysis.MetricSLA {
	return analysis.MetricSLA{ID: id, Family: analysis.MetricSLAFamilyNetworkLatency, Metric: "latency_ms", Unit: "ms", Statistic: "max", Comparator: "lte", Threshold: threshold, Severity: "fail", Enabled: true}
}

func TestMetricSLAsFrozenAtStartSurviveSettingsEdit(t *testing.T) {
	runner, store, test := newPassiveTransitionTestRunner(t, "metric-sla-freeze")
	runner.mu.Lock()
	runner.settings.MetricSLAs.Defaults = []analysis.MetricSLA{latencyDefault("route", 100)}
	off := true
	test.GoalConfig = &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{
		Overrides:  map[string]analysis.MetricSLAOverride{"deleted-default": {Disabled: &off}},
		Additional: []analysis.MetricSLA{scenarioMetricSLA("cpu")},
	}}
	initial, err := runner.telemetryAdmissionProvenanceLocked(test)
	runner.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	freeze := initial.MetricSLAs
	if freeze == nil || len(freeze.SLAs) != 2 || freeze.SLAs[0].ID != "route" || freeze.SLAs[0].Provenance != analysis.MetricSLAProvenanceSystemDefault || freeze.SLAs[1].Provenance != analysis.MetricSLAProvenanceScenario || freeze.SettingsRevision == "" || freeze.FrozenAt.IsZero() {
		t.Fatalf("freeze %+v", freeze)
	}
	if len(freeze.OrphanedOverrides) != 1 || freeze.OrphanedOverrides[0] != "deleted-default" {
		t.Fatalf("orphaned overrides not recorded: %+v", freeze.OrphanedOverrides)
	}
	if saved, err := store.SaveTestInitialProvenance(test.ID, test.ProjectID, initialProvenanceForStorage(initial)); err != nil || !saved {
		t.Fatalf("save receipt: %t %v", saved, err)
	}

	// Edit the defaults and the scenario layer after Start.
	runner.mu.Lock()
	runner.settings.MetricSLAs.Defaults = []analysis.MetricSLA{latencyDefault("route", 5), latencyDefault("new", 1)}
	runner.mu.Unlock()
	test.GoalConfig = nil

	row, err := store.GetTest(test.ID)
	if err != nil {
		t.Fatal(err)
	}
	restored := managedTestFromRecord(row)
	runner.mu.Lock()
	readmitted, err := runner.telemetryAdmissionProvenanceLocked(restored)
	runner.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := readmitted.MetricSLAs; got == nil || len(got.SLAs) != 2 || got.SLAs[0].Threshold != 100 {
		t.Fatalf("durable freeze changed after a settings edit: %+v", got)
	}
	if got := buildRunArchiveProvenanceFromSnapshot(restored).MetricSLAs; got == nil || len(got.SLAs) != 2 || got.SLAs[0].Threshold != 100 {
		t.Fatalf("archive provenance does not carry the freeze forward: %+v", got)
	}
	manifest := &RunArchiveManifest{InitialProvenance: readmitted, Provenance: RunArchiveProvenance{MetricSLAs: analysis.FreezeMetricSLAs(nil, nil, test.CreatedAt, "")}}
	if got := metricSLAsFromManifest(manifest); got == nil || len(got.SLAs) != 2 {
		t.Fatalf("manifest accessor must prefer the admission receipt: %+v", got)
	}

	// A new run of the same test definition (a re-run) freezes again with
	// today's defaults; a run admitted with no defaults freezes an empty set.
	replacement := &ManagedTest{ID: test.ID + "-rerun", ProjectID: test.ProjectID, CreatedAt: test.CreatedAt}
	runner.mu.Lock()
	rerun, err := runner.telemetryAdmissionProvenanceLocked(replacement)
	runner.settings.MetricSLAs.Defaults = nil
	empty, emptyErr := runner.telemetryAdmissionProvenanceLocked(&ManagedTest{ID: test.ID + "-empty", ProjectID: test.ProjectID, CreatedAt: test.CreatedAt})
	runner.mu.Unlock()
	if err != nil || emptyErr != nil {
		t.Fatal(err, emptyErr)
	}
	if rerun.MetricSLAs == nil || len(rerun.MetricSLAs.SLAs) != 2 || rerun.MetricSLAs.SLAs[0].Threshold != 5 {
		t.Fatalf("re-run did not freeze current defaults: %+v", rerun.MetricSLAs)
	}
	if empty.MetricSLAs == nil || empty.MetricSLAs.SLAs == nil || len(empty.MetricSLAs.SLAs) != 0 {
		t.Fatalf("a run with no metric SLAs must still record an empty freeze: %+v", empty.MetricSLAs)
	}
}

func TestRunWithoutFreezeHasNoMetricSLAs(t *testing.T) {
	// A receipt written by a binary that predates metric SLAs has no freeze;
	// the run is never judged by today's defaults, even if refreshed provenance
	// happened to carry one.
	manifest := &RunArchiveManifest{InitialProvenance: &RunArchiveProvenance{}, Provenance: RunArchiveProvenance{MetricSLAs: analysis.FreezeMetricSLAs([]analysis.MetricSLA{latencyDefault("route", 1)}, nil, time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC), "")}}
	if metricSLAsFromManifest(manifest) != nil {
		t.Fatal("legacy receipt acquired a freeze")
	}
	runner := &TestRunner{}
	if err := runner.persistRunMetricSLAs(context.Background(), nil, manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.MetricSLAEvaluation != nil || manifest.MetricSLAResults != nil || manifest.SLABreached {
		t.Fatalf("legacy run was judged: %+v", manifest)
	}
	if monitoringAcceptanceIncomplete(manifest) {
		t.Fatal("a legacy run with no freeze cannot be incomplete on metric SLAs")
	}
}
