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
	// Terminal with a set that cannot fail the run (warning-only, or a run
	// that did not complete). Right after a run that reached its load phase
	// ends, its archive is on its way, so the results are pending for a short
	// grace; a run that failed before it started never publishes one.
	warnOnly := latencyDefault("warn", 1)
	warnOnly.Severity = "warning"
	warnFreeze := &RunArchiveProvenance{MetricSLAs: &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{resolved(warnOnly, "system_default")}}}
	ranAt := time.Now().Add(-time.Minute)
	justEnded := time.Now().Add(-5 * time.Second)
	server.runner.tests["warn-only"] = &ManagedTest{ID: "warn-only", Status: "COMPLETE", StartedAt: &ranAt, EndedAt: &justEnded, initialArchiveProvenance: warnFreeze}
	server.runner.tests["failed-midway"] = &ManagedTest{ID: "failed-midway", Status: "FAILED", StartedAt: &ranAt, EndedAt: &justEnded, initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: frozen}}
	server.runner.tests["failed-early"] = &ManagedTest{ID: "failed-early", Status: "FAILED", EndedAt: &justEnded, initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: frozen}}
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
	// Frozen metric SLAs are judged from the archive whatever their severity
	// and the run's final status, so while an archive is expected their
	// results are pending too.
	for _, id := range []string{"warn-only", "failed-midway"} {
		if code, _ := getSLAStatus(t, server, id); code != http.StatusServiceUnavailable {
			t.Fatalf("%s ran and has frozen metric SLAs but no manifest yet, so it must wait: %d", id, code)
		}
	}
	// A run that failed before it started never publishes an archive.
	if code, report := getSLAStatus(t, server, "failed-early"); code != http.StatusOK || report.SLAIncomplete || !report.MetricSLAsFrozen {
		t.Fatalf("a run that failed before it started must answer at once: %d %+v", code, report)
	}
	// The grace is short: with no archive, finalization job or recovery in
	// sight (a start that failed at its commit, a run cut off by a restart),
	// the live view answers minutes later, never an "incomplete" SLA.
	server.runner.mu.Lock()
	minutesAgo := time.Now().Add(-slaStatusAdvisoryGrace - time.Second)
	server.runner.tests["warn-only"].EndedAt = &minutesAgo
	server.runner.tests["failed-midway"].EndedAt = &minutesAgo
	server.runner.mu.Unlock()
	for _, id := range []string{"warn-only", "failed-midway"} {
		if code, report := getSLAStatus(t, server, id); code != http.StatusOK || report.SLAIncomplete || !report.MetricSLAsFrozen {
			t.Fatalf("%s after the grace with no archive in sight: %d %+v", id, code, report)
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
	// The same lost archive is not an error for a set that cannot fail the
	// run (warning-only, or a run that did not complete): the live view
	// answers, with the frozen set and no "incomplete" flag.
	warnOnly := latencyDefault("warn", 1)
	warnOnly.Severity = "warning"
	for id, fixture := range map[string]struct {
		status string
		freeze *analysis.RunMetricSLAFreeze
	}{
		"failed-archive-warn":   {"COMPLETE", &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{resolved(warnOnly, analysis.MetricSLAProvenanceSystemDefault)}}},
		"failed-archive-failed": {"FAILED", frozen},
	} {
		lost := &storage.RunArchiveFailure{TestID: id, ProjectID: storage.DefaultProjectID, StartTime: start, EndTime: end, Status: fixture.status, Reason: storage.RunArchiveFailureRemoteCollection}
		if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, ProjectID: lost.ProjectID, StartTime: start, EndTime: &end, Status: fixture.status}); err != nil {
			t.Fatal(err)
		}
		if saved, err := store.SaveRunArchiveFailure(lost, "", ""); err != nil || !saved {
			t.Fatalf("%s: save failure: %t %v", id, saved, err)
		}
		server.runner.mu.Lock()
		server.runner.tests[id] = &ManagedTest{ID: id, ProjectID: storage.DefaultProjectID, Status: fixture.status, CreatedAt: start, StartedAt: &start, EndedAt: &end, initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: fixture.freeze}}
		server.runner.mu.Unlock()
		if code, report := getSLAStatus(t, server, id); code != http.StatusOK || report.SLAIncomplete || !report.MetricSLAsFrozen || len(report.MetricSLAs) != 1 {
			t.Fatalf("%s: a lost archive turned a set that cannot fail the run into an error: %d %+v", id, code, report)
		}
	}

	// An archive record that exists but cannot be read yet: an advisory set
	// waits for it, but only for slaStatusAdvisoryWait, and then the live
	// view answers (a set that can fail the run gets an error instead).
	warnFreeze := &RunArchiveProvenance{MetricSLAs: &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{resolved(warnOnly, analysis.MetricSLAProvenanceSystemDefault)}}}
	for id, ended := range map[string]time.Time{"unreadable-warn-recent": time.Now().Add(-5 * time.Minute), "unreadable-warn-old": time.Now().Add(-slaStatusAdvisoryWait - time.Minute)} {
		endedAt := ended
		if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, ProjectID: storage.DefaultProjectID, StartTime: start, EndTime: &endedAt, Status: "COMPLETE"}); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveRunArchive(&storage.RunArchiveRecord{TestID: id, ArchivePath: "/nonexistent", ManifestPath: "/nonexistent/manifest.json", CreatedAt: endedAt}); err != nil {
			t.Fatal(err)
		}
		server.runner.mu.Lock()
		server.runner.tests[id] = &ManagedTest{ID: id, ProjectID: storage.DefaultProjectID, Status: "COMPLETE", CreatedAt: start, StartedAt: &start, EndedAt: &endedAt, initialArchiveProvenance: warnFreeze}
		server.runner.mu.Unlock()
	}
	if code, _ := getSLAStatus(t, server, "unreadable-warn-recent"); code != http.StatusServiceUnavailable {
		t.Fatalf("an advisory set waits for an archive that is recorded but not readable yet: %d", code)
	}
	if code, report := getSLAStatus(t, server, "unreadable-warn-old"); code != http.StatusOK || report.SLAIncomplete {
		t.Fatalf("the advisory wait is bounded: %d %+v", code, report)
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

	// An advisory set (warning-only) waits for the same job, but only for
	// slaStatusAdvisoryWait: jobs retry without limit, and results that
	// cannot change the run's outcome are not worth an unbounded wait.
	warnOnly := latencyDefault("warn", 1)
	warnOnly.Severity = "warning"
	warnFreeze := &RunArchiveProvenance{MetricSLAs: &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{resolved(warnOnly, "system_default")}}}
	for id, ended := range map[string]time.Time{"job-warn-recent": time.Now().UTC().Add(-5 * time.Minute), "job-warn-old": time.Now().UTC().Add(-slaStatusAdvisoryWait - time.Minute)} {
		endedAt := ended
		if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "COMPLETE", StartTime: endedAt, EndTime: &endedAt}); err != nil {
			t.Fatal(err)
		}
		job := &storage.ArchiveFinalizationJob{TestID: id, ProjectID: storage.DefaultProjectID, ArchiveRecord: storage.RunArchiveRecord{TestID: id, CreatedAt: endedAt, CompletedAt: endedAt, ArchiveBackend: "filesystem"}, PersistArtifacts: true}
		if err := store.SaveArchiveFinalizationJob(job); err != nil {
			t.Fatal(err)
		}
		server.runner.mu.Lock()
		server.runner.tests[id] = &ManagedTest{ID: id, Status: "COMPLETE", EndedAt: &endedAt, initialArchiveProvenance: warnFreeze}
		server.runner.mu.Unlock()
	}
	if code, _ := getSLAStatus(t, server, "job-warn-recent"); code != http.StatusServiceUnavailable {
		t.Fatalf("an advisory set waits for a finalization job that is still publishing: %d", code)
	}
	if code, report := getSLAStatus(t, server, "job-warn-old"); code != http.StatusOK || report.SLAIncomplete || !report.MetricSLAsFrozen {
		t.Fatalf("the advisory wait on a finalization job is bounded: %d %+v", code, report)
	}
	// With no end time there is nothing to bound the wait by: the live view answers.
	server.runner.mu.Lock()
	server.runner.tests["job-warn-recent"].EndedAt = nil
	server.runner.mu.Unlock()
	if code, _ := getSLAStatus(t, server, "job-warn-recent"); code != http.StatusOK {
		t.Fatalf("an advisory set without an end time must not wait: %d", code)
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

func TestSLAStatusMetricSLAProvisionalAndTerminal(t *testing.T) {
	server := NewServer(ServerConfig{})
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "live.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	const testID = "live-metric-sla"
	start := time.Now().Add(-2 * time.Minute).UTC().Truncate(time.Microsecond)
	if err := store.SaveTest(&storage.TestRecord{ID: testID, Name: testID, ProjectID: storage.DefaultProjectID, Status: "RUNNING", Groups: []any{}, StartTime: start}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 24; i++ {
		at := start.Add(time.Duration(i) * 5 * time.Second)
		metrics := map[string]any{"timestamp": at, "latency": NetworkLatency{Targets: []LatencyTarget{probe("api", at, 500, true)}}}
		if err := store.SaveHistory(testID, at, metrics); err != nil {
			t.Fatal(err)
		}
	}
	frozen := &analysis.RunMetricSLAFreeze{SLAs: []analysis.ResolvedMetricSLA{resolved(latencyDefault("route", 100), analysis.MetricSLAProvenanceSystemDefault)}}
	server.runner.mu.Lock()
	server.runner.testStore = store
	server.runner.tests[testID] = &ManagedTest{ID: testID, ProjectID: storage.DefaultProjectID, Status: "RUNNING", StartedAt: &start, LiveMetrics: &LiveMetrics{GoalStatus: &GoalStatus{}}, initialArchiveProvenance: &RunArchiveProvenance{MetricSLAs: frozen}}
	// Not yet started: the preview alone, with no provisional block.
	server.runner.tests["queued-live"] = &ManagedTest{ID: "queued-live", Status: "QUEUED", GoalConfig: &GoalConfig{MetricSLAs: &analysis.MetricSLAConfig{Additional: []analysis.MetricSLA{latencyDefault("mine", 100)}}}}
	server.runner.mu.Unlock()

	code, report := getSLAStatus(t, server, "queued-live")
	if code != http.StatusOK || report.MetricSLAProvisional != nil || report.MetricSLAResults != nil || report.MetricSLAsFrozen {
		t.Fatalf("pre-start: %d %+v", code, report)
	}

	// Active: results judged on the evidence so far, marked provisional. A
	// provisional breach never sets sla_breached or sla_evaluated.
	code, report = getSLAStatus(t, server, testID)
	if code != http.StatusOK || !report.MetricSLAsFrozen || len(report.MetricSLAResults) != 1 {
		t.Fatalf("active: %d %+v", code, report)
	}
	provisional := report.MetricSLAProvisional
	if provisional == nil || !provisional.Complete || provisional.PartialWindow || provisional.EvidenceFrom != nil || provisional.ComputedAt.IsZero() {
		t.Fatalf("provisional block: %+v", provisional)
	}
	if want := start.Add(23 * 5 * time.Second); provisional.EvaluatedThrough == nil || !provisional.EvaluatedThrough.Equal(want) {
		t.Fatalf("evaluated through %v, want %v", provisional.EvaluatedThrough, want)
	}
	result := report.MetricSLAResults[0]
	if result.Status != "fail" || result.Observed == nil || *result.Observed != 500 || result.SLA.ID != "route" || result.SeriesBreached != 1 {
		t.Fatalf("provisional result: %+v", result)
	}
	if report.SLABreached || report.SLAEvaluated || report.SLAIncomplete {
		t.Fatalf("a provisional breach must not reach the verdict fields: %+v", report)
	}
	var raw map[string]json.RawMessage
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+testID+"/sla-status", nil)
	request.SetPathValue("id", testID)
	server.handleGetTestSLAStatus(response, request)
	if err := json.Unmarshal(response.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	var block map[string]json.RawMessage
	if err := json.Unmarshal(raw["metric_sla_provisional"], &block); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"evaluated_through", "partial_window", "complete", "computed_at"} {
		if _, ok := block[key]; !ok {
			t.Fatalf("metric_sla_provisional lacks %q: %s", key, raw["metric_sla_provisional"])
		}
	}
	if server.runner.metricSLALive().len() != 1 {
		t.Fatalf("provisional cache entries: %d", server.runner.metricSLALive().len())
	}

	// Terminal: the archive's written-once results only, no provisional
	// block, and the cache entry is dropped.
	root := t.TempDir()
	manifestPath := filepath.Join(root, runArchiveManifestFileName)
	archived := analysis.MetricSLAResult{SLA: frozen.SLAs[0], Status: "pass", Unit: "ms", Message: "archived"}
	manifest := RunArchiveManifest{SchemaVersion: archiveSchemaVersion, TestID: testID, Status: "COMPLETE",
		InitialProvenance: &RunArchiveProvenance{MetricSLAs: frozen}, MetricSLAResults: []analysis.MetricSLAResult{archived},
		MetricSLAEvaluation: &analysis.MetricSLAEvaluation{EvaluatedAt: time.Now().UTC(), SLAs: 1, Results: 1}}
	content, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	server.runner.mu.Lock()
	server.runner.tests[testID].Status = "COMPLETE"
	server.runner.archives[testID] = &storage.RunArchiveRecord{TestID: testID, ArchivePath: root, ManifestPath: manifestPath}
	server.runner.mu.Unlock()
	code, report = getSLAStatus(t, server, testID)
	if code != http.StatusOK || report.MetricSLAProvisional != nil || len(report.MetricSLAResults) != 1 || report.MetricSLAResults[0].Message != "archived" || report.MetricSLAResults[0].Status != "pass" {
		t.Fatalf("terminal: %d %+v", code, report)
	}
	if server.runner.metricSLALive().len() != 0 {
		t.Fatal("the finished run's provisional entry was kept")
	}
}
