package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestTerminalSLAStatusPrefersArchivedTransactionRuleEvidence(t *testing.T) {
	server := NewServer(ServerConfig{})
	testID := "terminal-sla-archive"
	server.runner.mu.Lock()
	server.runner.tests[testID] = &ManagedTest{
		ID: testID, Status: "FAILED",
		GoalConfig:  &GoalConfig{TransactionRules: []TransactionSLARule{{Transaction: "Checkout", Metric: "error_count", Comparator: "lte", Threshold: 0, Severity: "fail"}}},
		LiveMetrics: &LiveMetrics{GoalStatus: &GoalStatus{}},
	}
	server.runner.mu.Unlock()

	root := t.TempDir()
	manifestPath := filepath.Join(root, runArchiveManifestFileName)
	manifest := RunArchiveManifest{
		SchemaVersion: archiveSchemaVersion,
		TestID:        testID, Status: "FAILED", SLAEvaluated: true, SLABreached: true,
		TransactionRuleResults:            []TransactionSLARuleResult{{Status: "fail", MatchedCount: 2, Message: "archive result"}},
		TransactionResponseTimeSLAResults: []TransactionResponseTimeSLAResult{{Group: "buyers", Transaction: "Checkout", ThresholdMs: 500, EligibleSuccessCount: 2, Status: "pass"}},
	}
	content, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	server.runner.mu.Lock()
	server.runner.archives[testID] = &storage.RunArchiveRecord{TestID: testID, ArchivePath: root, ManifestPath: manifestPath}
	server.runner.mu.Unlock()

	request := httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+testID+"/sla-status", nil)
	request.SetPathValue("id", testID)
	response := httptest.NewRecorder()
	server.handleGetTestSLAStatus(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	var report SLABreachReport
	if err := json.Unmarshal(response.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if !report.SLABreached || len(report.TransactionRuleResults) != 1 || report.TransactionRuleResults[0].Message != "archive result" || len(report.TransactionResponseTimeSLAResults) != 1 || report.TransactionResponseTimeSLAResults[0].Group != "buyers" {
		t.Fatalf("report = %#v", report)
	}
}

func TestLiveSLAStatusIncludesProvisionalTransactionResponseRows(t *testing.T) {
	server := NewServer(ServerConfig{})
	testID := "live-response-time-sla"
	threshold := 500.0
	server.runner.mu.Lock()
	server.runner.tests[testID] = &ManagedTest{
		ID: testID, Status: "RUNNING",
		GoalConfig: &GoalConfig{TransactionResponseTimeSLAMs: &threshold},
		LiveMetrics: &LiveMetrics{TransactionResponseTimeSLA: []TransactionResponseTimeSLAResult{{
			Group: "buyers", Transaction: "Checkout", ThresholdMs: threshold,
			EligibleSuccessCount: 20, MissedCount: 1, MetPct: 95, Status: "pass",
		}}},
	}
	server.runner.mu.Unlock()

	request := httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+testID+"/sla-status", nil)
	request.SetPathValue("id", testID)
	response := httptest.NewRecorder()
	server.handleGetTestSLAStatus(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	var report SLABreachReport
	if err := json.Unmarshal(response.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.SLAEvaluated || len(report.TransactionResponseTimeSLAResults) != 1 || report.TransactionResponseTimeSLAResults[0].Transaction != "Checkout" {
		t.Fatalf("report = %#v", report)
	}
}

func TestTerminalTransactionSLAStatusWaitsForArchiveEvidence(t *testing.T) {
	server := NewServer(ServerConfig{})
	testID := "terminal-sla-pending"
	server.runner.mu.Lock()
	server.runner.tests[testID] = &ManagedTest{
		ID: testID, Status: "COMPLETE",
		GoalConfig: &GoalConfig{TransactionRules: []TransactionSLARule{{Transaction: "Checkout", Metric: "minimum_count", Comparator: "gte", Threshold: 1, Severity: "fail"}}},
	}
	server.runner.mu.Unlock()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+testID+"/sla-status", nil)
	request.SetPathValue("id", testID)
	response := httptest.NewRecorder()
	server.handleGetTestSLAStatus(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
}

func TestTerminalResponseTimeSLAStatusWaitsForArchiveEvidence(t *testing.T) {
	server := NewServer(ServerConfig{})
	testID := "terminal-response-time-sla-pending"
	threshold := 500.0
	server.runner.mu.Lock()
	server.runner.tests[testID] = &ManagedTest{
		ID: testID, Status: "COMPLETE",
		Groups: []TestGroup{{Name: "buyers", TransactionResponseTimeSLAMs: &threshold}},
	}
	server.runner.mu.Unlock()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+testID+"/sla-status", nil)
	request.SetPathValue("id", testID)
	response := httptest.NewRecorder()
	server.handleGetTestSLAStatus(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
}

func getSLAStatus(t *testing.T, server *Server, testID string) (int, SLABreachReport) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+testID+"/sla-status", nil)
	request.SetPathValue("id", testID)
	response := httptest.NewRecorder()
	server.handleGetTestSLAStatus(response, request)
	var report SLABreachReport
	if response.Code == http.StatusOK {
		if err := json.Unmarshal(response.Body.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
	}
	return response.Code, report
}

func TestSLAStatusMetricSLATerminal(t *testing.T) {
	server := NewServer(ServerConfig{})
	frozen := &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault)}}

	// Not yet started: a preview from current settings, not frozen.
	server.runner.mu.Lock()
	server.runner.settings.MetricSLAs.Defaults = []analysis.MetricSLA{latencyDefault("route", 250)}
	server.runner.tests["queued"] = &ManagedTest{ID: "queued", Status: "QUEUED", GoalConfig: &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{scenarioMetricSLA("cpu")}}}}
	// Active: the frozen set, no results yet.
	server.runner.tests["running"] = &ManagedTest{ID: "running", Status: "RUNNING", LiveMetrics: &LiveMetrics{}, initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: frozen}}
	// Terminal without a manifest: the outcome is not known yet.
	server.runner.tests["finishing"] = &ManagedTest{ID: "finishing", Status: "COMPLETE", initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: frozen}}
	// Terminal with only warning-severity SLAs, or failed before running:
	// the archive cannot change the breach result, so no wait.
	warnOnly := latencyDefault("warn", 1)
	warnOnly.Severity = "warning"
	server.runner.tests["warn-only"] = &ManagedTest{ID: "warn-only", Status: "COMPLETE", initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{resolved(warnOnly, "system_default")}}}}
	server.runner.tests["failed-early"] = &ManagedTest{ID: "failed-early", Status: "FAILED", initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: frozen}}
	// Cancelled while queued: never admitted, so no preview either.
	server.runner.tests["cancelled"] = &ManagedTest{ID: "cancelled", Status: "ABORTED", GoalConfig: &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{scenarioMetricSLA("cpu")}}}}
	// Terminal, admitted by an older binary: no metric SLAs, no wait.
	server.runner.tests["legacy"] = &ManagedTest{ID: "legacy", Status: "COMPLETE", initialArchiveProvenance: &RunArchiveProvenance{}}
	server.runner.mu.Unlock()

	code, report := getSLAStatus(t, server, "queued")
	if code != http.StatusOK || report.MetricSLAsFrozen || len(report.MetricSLAs) != 2 || report.MetricSLAs[0].Threshold != 250 || report.MetricSLAs[1].ID != "cpu" {
		t.Fatalf("preview: %d %+v", code, report)
	}
	code, report = getSLAStatus(t, server, "running")
	if code != http.StatusOK || !report.MetricSLAsFrozen || len(report.MetricSLAs) != 1 || report.MetricSLAs[0].Threshold != 100 || report.MetricSLAResults != nil {
		t.Fatalf("active run reports its frozen set: %d %+v", code, report)
	}
	if code, _ = getSLAStatus(t, server, "finishing"); code != http.StatusServiceUnavailable {
		t.Fatalf("terminal run with frozen metric SLAs and no manifest must wait: %d", code)
	}
	for _, id := range []string{"warn-only", "failed-early"} {
		if code, _ := getSLAStatus(t, server, id); code != http.StatusOK {
			t.Fatalf("%s must not wait for an archive: %d", id, code)
		}
	}
	if code, report := getSLAStatus(t, server, "cancelled"); code != http.StatusOK || report.MetricSLAs != nil || report.MetricSLAsFrozen {
		t.Fatalf("never-admitted terminal run: %d %+v", code, report)
	}
	if code, report = getSLAStatus(t, server, "legacy"); code != http.StatusOK || !report.MetricSLAsFrozen || len(report.MetricSLAs) != 0 {
		t.Fatalf("legacy terminal run: %d %+v", code, report)
	}

	// Terminal with a manifest: frozen set and results, legacy rules projected.
	root := t.TempDir()
	manifestPath := filepath.Join(root, runArchiveManifestFileName)
	observed := 140.0
	manifest := RunArchiveManifest{
		SchemaVersion: archiveSchemaVersion, TestID: "finishing", Status: "COMPLETE", SLABreached: true,
		InitialProvenance:  &RunArchiveProvenance{MetricSLAs: frozen},
		MonitorRuleResults: []analysis.MonitorRuleResult{{Rule: analysis.MonitorRule{SourceID: "apm", Metric: "latency", Unit: "ms", Statistic: "avg", Comparator: "lt", Threshold: 80}, Status: "pass"}},
		MetricSLAResults:   []analysis.MetricSLAResult{{SLA: frozen.SLAs[0], Status: "fail", Observed: &observed}},
	}
	content, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	server.runner.mu.Lock()
	server.runner.archives["finishing"] = &storage.RunArchiveRecord{TestID: "finishing", ArchivePath: root, ManifestPath: manifestPath}
	server.runner.mu.Unlock()
	code, report = getSLAStatus(t, server, "finishing")
	if code != http.StatusOK || !report.SLABreached || !report.MetricSLAsFrozen || len(report.MetricSLAs) != 1 || len(report.MetricSLAResults) != 2 || !report.MetricSLAResults[0].Legacy || report.MetricSLAResults[1].Status != "fail" {
		t.Fatalf("terminal: %d %+v", code, report)
	}
	if report.SLAIncomplete {
		t.Fatal("a judged run is not incomplete")
	}
}

func TestArchivedLegacyRunReportsMetricSLAsFrozen(t *testing.T) {
	server := NewServer(ServerConfig{})
	root := t.TempDir()
	manifestPath := filepath.Join(root, runArchiveManifestFileName)
	content, err := json.Marshal(RunArchiveManifest{SchemaVersion: archiveSchemaVersion, TestID: "legacy-archived", Status: "COMPLETE", InitialProvenance: &RunArchiveProvenance{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	server.runner.mu.Lock()
	server.runner.archives["legacy-archived"] = &storage.RunArchiveRecord{TestID: "legacy-archived", ArchivePath: root, ManifestPath: manifestPath}
	server.runner.mu.Unlock()
	if code, report := getSLAStatus(t, server, "legacy-archived"); code != http.StatusOK || !report.MetricSLAsFrozen || len(report.MetricSLAs) != 0 {
		t.Fatalf("archived legacy run must match the in-memory answer: %d %+v", code, report)
	}
}

func TestSLAStatusMetricSLAIncompleteAndArchiveFailure(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "sla-failure.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	server := NewServer(ServerConfig{Store: store})
	frozen := &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceScenario)}}
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	end := start.Add(time.Minute)
	failure := &storage.RunArchiveFailure{TestID: "failed-archive", ProjectID: storage.DefaultProjectID, StartTime: start, EndTime: end, Status: "COMPLETE", Reason: storage.RunArchiveFailureRemoteCollection}
	if err := store.SaveTest(&storage.TestRecord{ID: failure.TestID, Name: "f", ProjectID: failure.ProjectID, StartTime: start, EndTime: &end, Status: failure.Status}); err != nil {
		t.Fatal(err)
	}
	if saved, err := store.SaveRunArchiveFailure(failure, "", ""); err != nil || !saved {
		t.Fatalf("save failure: %t %v", saved, err)
	}
	server.runner.mu.Lock()
	server.runner.tests["failed-archive"] = &ManagedTest{ID: "failed-archive", ProjectID: storage.DefaultProjectID, Status: "COMPLETE", CreatedAt: start, EndedAt: &end, initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: frozen}}
	server.runner.mu.Unlock()
	if code, _ := getSLAStatus(t, server, "failed-archive"); code != http.StatusInternalServerError {
		t.Fatalf("a permanently failed finalization must not stay pending: %d", code)
	}

	root := t.TempDir()
	manifestPath := filepath.Join(root, runArchiveManifestFileName)
	content, err := json.Marshal(RunArchiveManifest{SchemaVersion: archiveSchemaVersion, TestID: "incomplete", Status: "COMPLETE", InitialProvenance: &RunArchiveProvenance{MetricSLAs: frozen},
		MetricSLAResults: []analysis.MetricSLAResult{{SLA: frozen.SLAs[0], Status: "not_evaluated"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	server.runner.mu.Lock()
	server.runner.archives["incomplete"] = &storage.RunArchiveRecord{TestID: "incomplete", ArchivePath: root, ManifestPath: manifestPath}
	server.runner.mu.Unlock()
	if code, report := getSLAStatus(t, server, "incomplete"); code != http.StatusOK || !report.SLAIncomplete || report.SLABreached {
		t.Fatalf("an unjudged fail-severity SLA reports incomplete: %d %+v", code, report)
	}
}

func TestSLAStatusLongFinishedRunWithoutArchiveIsIncompleteNotPending(t *testing.T) {
	server := NewServer(ServerConfig{})
	frozen := &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault)}}
	recent := time.Now().Add(-time.Minute)
	pruned := time.Now().Add(-3 * time.Hour)
	server.runner.mu.Lock()
	server.runner.tests["recent"] = &ManagedTest{ID: "recent", Status: "COMPLETE", EndedAt: &recent, initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: frozen}}
	server.runner.tests["pruned"] = &ManagedTest{ID: "pruned", Status: "COMPLETE", EndedAt: &pruned, initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: frozen}}
	server.runner.mu.Unlock()
	if code, _ := getSLAStatus(t, server, "recent"); code != http.StatusServiceUnavailable {
		t.Fatalf("a just-finished run is pending: %d", code)
	}
	code, report := getSLAStatus(t, server, "pruned")
	if code != http.StatusOK || !report.SLAIncomplete || !report.MetricSLAsFrozen || len(report.MetricSLAs) != 1 {
		t.Fatalf("a long-finished run with no archive must not stay pending: %d %+v", code, report)
	}
}

func TestSLAStatusAfterPendingWindowAndUnreadableArchive(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "sla-window.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	server := NewServer(ServerConfig{Store: store})
	old := time.Now().Add(-3 * time.Hour)
	recent := time.Now().Add(-time.Minute)
	failRule := TransactionSLARule{Transaction: "Checkout", Metric: "error_count", Comparator: "lte", Threshold: 0, Severity: "fail"}
	warnRule := failRule
	warnRule.Severity = "warning"
	required := &storage.MonitorBindings{Sources: []storage.MonitorBinding{{SourceID: "prom", Required: true}}}
	frozen := &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{resolved(latencyDefault("r", 1), "system_default")}}
	live := &LiveMetrics{GoalStatus: &GoalStatus{}}
	server.runner.mu.Lock()
	server.runner.tests["tx-old"] = &ManagedTest{ID: "tx-old", Status: "COMPLETE", EndedAt: &old, LiveMetrics: live, GoalConfig: &GoalConfig{TransactionRules: []TransactionSLARule{failRule}}}
	server.runner.tests["tx-warn-old"] = &ManagedTest{ID: "tx-warn-old", Status: "COMPLETE", EndedAt: &old, LiveMetrics: live, GoalConfig: &GoalConfig{TransactionRules: []TransactionSLARule{warnRule}}}
	server.runner.tests["monitor-recent"] = &ManagedTest{ID: "monitor-recent", Status: "COMPLETE", EndedAt: &recent, MonitorBindings: required}
	server.runner.tests["monitor-old"] = &ManagedTest{ID: "monitor-old", Status: "COMPLETE", EndedAt: &old, MonitorBindings: required}
	server.runner.tests["unreadable"] = &ManagedTest{ID: "unreadable", ProjectID: storage.DefaultProjectID, Status: "COMPLETE", EndedAt: &old, initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: frozen}}
	server.runner.tests["no-criteria"] = &ManagedTest{ID: "no-criteria", Status: "COMPLETE", EndedAt: &old, LiveMetrics: live}
	server.runner.mu.Unlock()
	// An archive record exists for "unreadable" but its files do not.
	if err := store.SaveTest(&storage.TestRecord{ID: "unreadable", Name: "u", ProjectID: storage.DefaultProjectID, StartTime: old, EndTime: &old, Status: "COMPLETE"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRunArchive(&storage.RunArchiveRecord{TestID: "unreadable", ArchivePath: "/nonexistent", ManifestPath: "/nonexistent/manifest.json", CreatedAt: old}); err != nil {
		t.Fatal(err)
	}

	if code, report := getSLAStatus(t, server, "tx-old"); code != http.StatusOK || !report.SLAIncomplete || report.SLABreached {
		t.Fatalf("transaction criteria with no archive past the window are incomplete, never passing: %d %+v", code, report)
	}
	if code, report := getSLAStatus(t, server, "tx-warn-old"); code != http.StatusOK || report.SLAIncomplete {
		t.Fatalf("warning-only rules never make a run incomplete: %d %+v", code, report)
	}
	if code, _ := getSLAStatus(t, server, "monitor-recent"); code != http.StatusServiceUnavailable {
		t.Fatalf("a required monitor is judged by the archive, so a fresh run is pending: %d", code)
	}
	if code, report := getSLAStatus(t, server, "monitor-old"); code != http.StatusOK || !report.SLAIncomplete {
		t.Fatalf("required monitor past the window: %d %+v", code, report)
	}
	if code, _ := getSLAStatus(t, server, "unreadable"); code != http.StatusInternalServerError {
		t.Fatalf("an archive that exists but cannot be read is an error: %d", code)
	}
	if code, report := getSLAStatus(t, server, "no-criteria"); code != http.StatusOK || report.SLAIncomplete {
		t.Fatalf("a run with no criteria keeps the live answer: %d %+v", code, report)
	}
}

func TestSLAStatusPendingAnswerCarriesTheMachineCode(t *testing.T) {
	server := NewServer(ServerConfig{})
	frozen := &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault)}}
	recent := time.Now().Add(-time.Minute)
	server.runner.mu.Lock()
	server.runner.tests["pending"] = &ManagedTest{ID: "pending", Status: "COMPLETE", EndedAt: &recent, initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: frozen},
		ArchiveFailure: &storage.RunArchiveFailure{Reason: storage.RunArchiveFailureUnconfirmed}}
	server.runner.mu.Unlock()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/tests/pending/sla-status", nil)
	request.SetPathValue("id", "pending")
	response := httptest.NewRecorder()
	server.handleGetTestSLAStatus(response, request)
	var body struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(response.Body.Bytes(), &body)
	// apexctl keys on this exact code (cmd/apexctl slaStatusPendingBody).
	if response.Code != http.StatusServiceUnavailable || body.Code != "sla_status_pending" || response.Header().Get("Retry-After") != "5" || !strings.Contains(body.Error, "not yet available") {
		t.Fatalf("pending answer: %d %q %s", response.Code, response.Header().Get("Retry-After"), response.Body.String())
	}
}

func TestOnlyDefinitiveArchiveFailuresEndTheSLAWait(t *testing.T) {
	if definitiveRunArchiveFailure(&storage.RunArchiveFailure{Reason: storage.RunArchiveFailureUnconfirmed}) || definitiveRunArchiveFailure(nil) {
		t.Fatal("the routine unconfirmed marker is not a failure")
	}
	for _, reason := range []string{storage.RunArchiveFailureLocalFinalization, storage.RunArchiveFailureRemoteCollection, storage.RunArchiveFailureRemoteUnavailable} {
		if !definitiveRunArchiveFailure(&storage.RunArchiveFailure{Reason: reason}) {
			t.Fatalf("%s is a definitive failure", reason)
		}
	}
}

func TestLiveArchiveRecoveryKeepsTheSLAOutcomePending(t *testing.T) {
	for state, live := range map[string]bool{"collection_pending": true, "cache_recovery_pending": true, "publication_pending": true, "exhausted": false, "unavailable": false} {
		if runArchiveRecoveryLive(&RunArchiveRecovery{State: state}, time.Now()) != live {
			t.Fatalf("%s: live should be %t", state, live)
		}
	}
	if runArchiveRecoveryLive(nil, time.Now()) {
		t.Fatal("no recovery is not live")
	}
	if accessLogLevel(http.StatusServiceUnavailable, slaStatusPendingCode) != slog.LevelInfo || accessLogLevel(http.StatusServiceUnavailable, "") != slog.LevelError {
		t.Fatal("a pending SLA answer is logged at INFO; other 503s stay errors")
	}
}

func TestPendingFinalizationJobKeepsTheSLAOutcomePendingPastTheWindow(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "sla-job.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	server := NewServer(ServerConfig{Store: store})
	old := time.Now().UTC().Add(-3 * time.Hour)
	if err := store.SaveTest(&storage.TestRecord{ID: "job-run", Name: "j", Status: "COMPLETE", StartTime: old, EndTime: &old}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveArchiveFinalizationJob(&storage.ArchiveFinalizationJob{TestID: "job-run", ProjectID: storage.DefaultProjectID, ArchiveRecord: storage.RunArchiveRecord{TestID: "job-run", CreatedAt: old, CompletedAt: old, ArchiveBackend: "filesystem"}, PersistArtifacts: true}); err != nil {
		t.Fatal(err)
	}
	frozen := &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{resolved(latencyDefault("r", 1), "system_default")}}
	server.runner.mu.Lock()
	server.runner.tests["job-run"] = &ManagedTest{ID: "job-run", Status: "COMPLETE", EndedAt: &old, initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: frozen}}
	server.runner.mu.Unlock()
	if code, _ := getSLAStatus(t, server, "job-run"); code != http.StatusServiceUnavailable {
		t.Fatalf("a finalization job still publishing keeps the outcome pending: %d", code)
	}
}

func TestRecoveryLivenessEndsAfterItsRetryWindow(t *testing.T) {
	ended := time.Now().Add(-7 * time.Hour)
	if runArchiveRecoveryLive(&RunArchiveRecovery{State: "cache_recovery_pending", RetryWindowEndsAt: &ended}, time.Now()) {
		t.Fatal("a recovery long past its retry window is not live")
	}
}

func TestRefreshJobIsNotAPendingArchive(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "sla-refresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	server := NewServer(ServerConfig{Store: store})
	now := time.Now().UTC()
	if err := store.SaveTest(&storage.TestRecord{ID: "refresh-run", Name: "r", Status: "COMPLETE", StartTime: now, EndTime: &now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveArchiveFinalizationJob(&storage.ArchiveFinalizationJob{TestID: "refresh-run", ProjectID: storage.DefaultProjectID, RefreshToken: "token", ArchiveRecord: storage.RunArchiveRecord{TestID: "refresh-run", CreatedAt: now, CompletedAt: now, ArchiveBackend: "filesystem"}, PersistArtifacts: true}); err != nil {
		t.Skipf("store rejects a bare refresh job here: %v", err)
	}
	// A refresh over a run with no catalog record may be a first
	// publication still on its way.
	if pending, err := server.runner.archiveFinalizationJobPending("refresh-run"); err != nil || !pending {
		t.Fatalf("an uncatalogued run's job is pending: %t %v", pending, err)
	}
	// Once the archive is catalogued, a refresh job re-derives a published
	// archive and is not "on its way".
	if err := store.SaveRunArchive(&storage.RunArchiveRecord{TestID: "refresh-run", ArchivePath: t.TempDir(), ManifestPath: "/nonexistent/manifest.json", CreatedAt: now, CompletedAt: now}); err != nil {
		t.Fatal(err)
	}
	if pending, err := server.runner.archiveFinalizationJobPending("refresh-run"); err != nil || pending {
		t.Fatalf("a refresh over a published archive is not pending: %t %v", pending, err)
	}
}

// A note edit on a run whose first publication is still pending rebinds the
// refresh token onto that same (unpublished) finalization job.
func TestRefreshReboundOntoUnpublishedJobKeepsTheOutcomePending(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "probe.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	server := NewServer(ServerConfig{Store: store})
	old := time.Now().UTC().Add(-3 * time.Hour)
	if err := store.SaveTest(&storage.TestRecord{ID: "job-run", Name: "j", Status: "COMPLETE", StartTime: old, EndTime: &old}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveArchiveFinalizationJob(&storage.ArchiveFinalizationJob{TestID: "job-run", ProjectID: storage.DefaultProjectID, ArchiveRecord: storage.RunArchiveRecord{TestID: "job-run", CreatedAt: old, CompletedAt: old, ArchiveBackend: "filesystem"}, PersistArtifacts: true}); err != nil {
		t.Fatal(err)
	}
	refresh, err := store.BumpArchiveRefreshJob("job-run")
	if err != nil {
		t.Fatal(err)
	}
	job, rebound, err := store.RebindArchiveRefreshToFinalization("job-run", refresh.IntentToken)
	if err != nil || !rebound {
		t.Fatalf("rebind: %v %v", rebound, err)
	}
	if job.RefreshToken == "" {
		t.Fatal("the rebind should set the refresh token")
	}
	if _, err := store.GetRunArchive("job-run"); err == nil {
		t.Fatal("no catalog record expected")
	}
	frozen := &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{resolved(latencyDefault("r", 1), "system_default")}}
	server.runner.mu.Lock()
	server.runner.tests["job-run"] = &ManagedTest{ID: "job-run", Status: "COMPLETE", EndedAt: &old, initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: frozen}}
	server.runner.mu.Unlock()
	code, report := getSLAStatus(t, server, "job-run")
	if code != http.StatusServiceUnavailable {
		t.Fatalf("archive still on its way (unpublished job, refresh bound) answered %d incomplete=%v", code, report.SLAIncomplete)
	}
}

func TestStuckFinalizationJobStopsBeingPending(t *testing.T) {
	now := time.Now()
	recent, stuck := now.Add(-3*time.Hour), now.Add(-8*time.Hour)
	if !slaFinalizationStillExpected(&ManagedTest{EndedAt: &recent}, now) {
		t.Fatal("a job three hours after the run may still publish")
	}
	if slaFinalizationStillExpected(&ManagedTest{EndedAt: &stuck}, now) {
		t.Fatal("a job still failing past collection recovery plus one attempt is stuck, not pending")
	}
}
