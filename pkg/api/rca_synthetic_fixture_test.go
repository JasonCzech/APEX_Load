package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/dynatrace"
	"github.com/jasonczech/apexload/pkg/internal/rcafixture"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/storage"
)

// syntheticSource is the monitor source the generated provider points name.
const syntheticSource = "dt-synthetic"

// enableSyntheticRCA turns the root-cause engine on for the default project.
// It is apart from syntheticRCAServer because a parallel test cannot set the
// environment itself; its parent calls this.
func enableSyntheticRCA(t *testing.T) {
	t.Helper()
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
}

// syntheticRCAServer is a server whose project has approved each simulated
// service's dependency mapping.
func syntheticRCAServer(t *testing.T) (*Server, *storage.SQLiteStore) {
	t.Helper()
	server, store := baselineTestServer(t)
	for _, service := range rcafixture.Services() {
		approval := timeslotRequest(t, server, http.MethodPost, "/api/v1/analysis/rca-mappings?project_id="+storage.DefaultProjectID, map[string]any{
			"name": service.Transaction, "definition": map[string]any{"dependency": "http:" + service.Target, "provider": monitorprovider.ProviderDynatrace, "entity_id": service.EntityID, "decision": rca.MappingApproved},
		})
		if approval.Code != http.StatusOK {
			t.Fatalf("approve %s: %d %s", service.Target, approval.Code, approval.Body.String())
		}
	}
	return server, store
}

// writeSyntheticArchive archives a generated run as a finished local run
// would be: transaction and action rows, interval summaries, generator
// samples, provider points and a manifest. The analysis then reads it like
// any other archive.
func writeSyntheticArchive(t *testing.T, server *Server, store *storage.SQLiteStore, id string, run rcafixture.Run) {
	t.Helper()
	root := t.TempDir()
	rows := syntheticRows(id, run)
	summaries, levels := syntheticSummaries(id, run)
	var resources []ResourceSample
	for _, sample := range run.Resources {
		resources = append(resources, ResourceSample{Timestamp: sample.At, TestID: id, TestName: id, CPUProcessPct: sample.CPUPct, CPUFreePct: 100 - sample.CPUPct, MemProcessMB: 200, MemFreeMB: 4000, ContainerCPUPeriodsDelta: 100})
	}
	start := run.Start
	manifest := RunArchiveManifest{
		SchemaVersion: archiveSchemaVersion, TestID: id, TestName: id, Status: "COMPLETE", CreatedAt: run.Start, CompletedAt: run.End,
		Provenance: RunArchiveProvenance{StartedAt: &start, Workload: &rca.WorkloadKey{Version: rca.WorkloadKeyVersion, Source: rca.WorkloadKeyFrozen,
			Groups: map[string]rca.WorkloadGroup{"shop": {ArrivalModel: rca.ArrivalClosed, Unit: rca.LoadUnitVUsers, Levels: levels}}}},
		TransactionsFile: "transactions.jsonl", IntervalSummariesFile: "interval_summaries.jsonl", ResourceSamplesFile: "resources.jsonl",
		TransactionCount: int64(len(rows)), IntervalSummaryCount: int64(len(summaries)), ResourceSampleCount: int64(len(resources)),
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	record := &storage.RunArchiveRecord{TestID: id, SchemaVersion: archiveSchemaVersion, ArchivePath: root, ManifestPath: filepath.Join(root, "manifest.json"), CreatedAt: run.Start, CompletedAt: run.End, TransactionCount: int64(len(rows)), IntervalSummaryCount: int64(len(summaries))}
	unchanged := func(*RunArchiveManifest) {}
	writeArchiveSidecar(t, record, "transactions.jsonl", rows, unchanged)
	writeArchiveSidecar(t, record, "interval_summaries.jsonl", summaries, unchanged)
	writeArchiveSidecar(t, record, "resources.jsonl", resources, unchanged)
	// Rebuilt from the rows, as finalize does for a run without native
	// interval evidence; the analysis then need not.
	var distributions []IntervalDistributionRecord
	if _, err := reconstructIntervalDistributions(context.Background(), record, func(r IntervalDistributionRecord) error {
		distributions = append(distributions, r)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	writeArchiveSidecar(t, record, intervalDistributionsArchiveFileName, distributions, func(m *RunArchiveManifest) {
		m.IntervalDistributionsFile, m.IntervalDistributionsSource, m.IntervalDistributionCount = intervalDistributionsArchiveFileName, intervalDistributionSourceRows, int64(len(distributions))
	})
	writeArchiveSidecar(t, record, "monitor_points.jsonl", syntheticMonitorPoints(t, run), func(m *RunArchiveManifest) {
		m.MonitorEvidenceFile = "monitor_points.jsonl"
		coverage := RunMonitorCoverage{SourceID: syntheticSource, Dynatrace: &dynatrace.Selection{}}
		for _, service := range rcafixture.Services() {
			coverage.Topology = append(coverage.Topology, monitorprovider.Entity{ID: service.EntityID, Name: service.Target, Type: "SERVICE"})
		}
		m.MonitorCoverage = []RunMonitorCoverage{coverage}
	})
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, ProjectID: storage.DefaultProjectID, Status: "COMPLETE", Groups: []any{}, StartTime: run.Start}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	server.runner.archives[id] = record
}

// syntheticRows are each request's action row and the business transaction
// row that wraps it, which copies the action's dependency and phase times as
// the engine's does.
func syntheticRows(id string, run rcafixture.Run) []TransactionEvent {
	rows := make([]TransactionEvent, 0, 2*len(run.Requests))
	for _, request := range run.Requests {
		action := TransactionEvent{Timestamp: request.At, TestID: id, TestName: id, Group: "shop", Population: "action", ActionName: request.Service.Action, SourceTransaction: request.Service.Transaction,
			VUserID: request.VUser, Iteration: request.Iteration, DependencyType: "http", DependencyTarget: request.Service.Target,
			DurationMs: request.DurationMs, TTFBMs: request.TTFBMs, DNSMs: request.DNSMs, ConnectMs: request.ConnectMs,
			StatusCode: request.Status, Success: request.Status < 400}
		if !action.Success {
			action.ErrorMessage = "service unavailable"
		}
		transaction := action
		transaction.Population, transaction.BusinessTransaction, transaction.ActionName, transaction.SourceTransaction = "transaction", true, request.Service.Transaction, ""
		rows = append(rows, action, transaction)
	}
	return rows
}

// syntheticSummaries are the run's interval summaries and its distinct
// VUser levels.
func syntheticSummaries(id string, run rcafixture.Run) ([]IntervalSummaryRecord, []float64) {
	summaries := make([]IntervalSummaryRecord, len(run.Intervals))
	var levels []float64
	for i, interval := range run.Intervals {
		summaries[i] = IntervalSummaryRecord{Timestamp: interval.End, TestID: id, TestName: id, ActiveVUsers: int64(interval.VUsers), SampleWindowSeconds: rcafixture.Interval.Seconds(), Telemetry: &TelemetryHealth{DroppedResultsAvailable: true}}
		if load := float64(interval.VUsers); len(levels) == 0 || levels[len(levels)-1] != load {
			levels = append(levels, load)
		}
	}
	for _, request := range run.Requests {
		i := sort.Search(len(run.Intervals), func(i int) bool { return !run.Intervals[i].End.Before(request.At) })
		if i == len(summaries) {
			continue
		}
		summary := &summaries[i]
		summary.AvgResponseMs += request.DurationMs
		if request.Status < 400 {
			summary.TotalTx++
		} else {
			summary.TotalErrors++
		}
	}
	for i := range summaries {
		if attempts := float64(summaries[i].TotalTx + summaries[i].TotalErrors); attempts > 0 {
			summaries[i].AvgResponseMs /= attempts
			summaries[i].TPS = float64(summaries[i].TotalTx) / rcafixture.Interval.Seconds()
			summaries[i].ErrorPct = float64(summaries[i].TotalErrors) / attempts * 100
		}
	}
	return summaries, levels
}

func syntheticMonitorPoints(t *testing.T, run rcafixture.Run) []analysis.MetricPoint {
	t.Helper()
	points := make([]analysis.MetricPoint, 0, len(run.Provider))
	// The classic API is only ever asked for minutes; a Grail query may ask for
	// ten seconds.
	resolution, backend := run.Config.ProviderInterval, "grail"
	if resolution >= time.Minute {
		backend = "classic"
	}
	for _, sample := range run.Provider {
		value := sample.Value
		point := analysis.MetricPoint{SchemaVersion: analysis.SchemaVersion, ProjectID: storage.DefaultProjectID, Source: syntheticSource, MetricName: sample.Metric, Kind: analysis.KindGauge, Unit: "%", Quality: analysis.QualityValid, TimestampUTC: sample.At, Value: &value,
			Dimensions: map[string]string{"service": sample.EntityID},
			Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderDynatrace, Backend: backend, MetricID: sample.Metric, BucketStart: sample.At, BucketEnd: sample.At.Add(resolution), Settled: true, ResolutionSeconds: int(resolution / time.Second), Statistic: "avg",
				EntityIDs: map[string]string{"dt.entity.service": sample.EntityID}}}
		if err := point.Validate(); err != nil {
			t.Fatal(err)
		}
		points = append(points, point)
	}
	return points
}
