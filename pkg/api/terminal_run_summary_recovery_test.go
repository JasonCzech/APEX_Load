package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// unreadableHistoryStore is a SQLite store whose interval history for one run
// cannot be decoded: a corrupt row, a permanent error.
type unreadableHistoryStore struct {
	*storage.SQLiteStore
	badID string
}

// errUnreadableHistory is the error a corrupt stored point reads as: the
// store wraps the JSON decoder's error.
var errUnreadableHistory = func() error {
	var metrics map[string]any
	return fmt.Errorf("decode test unreadable-history history metrics: %w", json.Unmarshal([]byte(`{"tps":`), &metrics))
}()

func (s *unreadableHistoryStore) GetHistoryLimit(testID string, limit int) ([]any, error) {
	if testID == s.badID {
		return nil, errUnreadableHistory
	}
	return s.SQLiteStore.GetHistoryLimit(testID, limit)
}

func (s *unreadableHistoryStore) GetHistory(testID string) ([]any, error) {
	if testID == s.badID {
		return nil, errUnreadableHistory
	}
	return s.SQLiteStore.GetHistory(testID)
}

func (s *unreadableHistoryStore) ListLatestHistoryByTestIDs(ids []string) (map[string][]any, error) {
	for _, id := range ids {
		if id == s.badID {
			return nil, errUnreadableHistory
		}
	}
	return s.SQLiteStore.ListLatestHistoryByTestIDs(ids)
}

// An interrupted run whose newest history point is permanently unreadable is
// still failed, with a summary without metrics, and a leader reload of the
// active runs (the failover path, before adoption) does not stop on it.
func TestInterruptedRunWithUnreadableHistoryIsFailed(t *testing.T) {
	base := openSetBasedBootSQLite(t)
	started := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	const id = "unreadable-history"
	if err := base.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "RUNNING", ProjectID: storage.DefaultProjectID, StartTime: started, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	store := &unreadableHistoryStore{SQLiteStore: base, badID: id}
	leader := NewTestRunner(1, NewHub(), store)
	leader.mu.RLock()
	failed := leader.tests[id]
	status, metrics, history := failed.Status, failed.LiveMetrics, len(failed.History)
	leader.mu.RUnlock()
	record, err := base.GetTest(id)
	if err != nil {
		t.Fatal(err)
	}
	if status != "FAILED" || record.Status != "FAILED" || metrics != nil || history != 0 {
		t.Fatalf("interrupted run with unreadable history: in memory %s (%d points), durable %s; want FAILED without metrics", status, history, record.Status)
	}
	if record.TerminalSummaryJSON != `{"schema_version":1}` {
		t.Fatalf("summary = %q, want one without metrics", record.TerminalSummaryJSON)
	}
	if _, err := leader.reloadActiveStoredTests(); err != nil {
		t.Fatalf("leader reload of active runs: %v", err)
	}
}

type failingStatusStore struct{ *storage.SQLiteStore }

func (failingStatusStore) UpdateTestStatusIfActiveWithSummary(string, string, *time.Time, string, string) (storage.TestStatusTransitionResult, error) {
	return "", errors.New("terminal database unavailable")
}

func (failingStatusStore) UpdateTestStatusIfActive(string, string, *time.Time, string) (storage.TestStatusTransitionResult, error) {
	return "", errors.New("terminal database unavailable")
}

// A failed recovery write leaves the run as it was: the newest point read for
// its summary is not kept, so the run's own window load cannot count it twice.
func TestFailedRecoveryWriteRestoresTheRunsMetrics(t *testing.T) {
	store := openSetBasedBootSQLite(t)
	started := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	const id = "recovery-write-fails"
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "RUNNING", ProjectID: storage.DefaultProjectID, StartTime: started, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveHistory(id, started, map[string]any{"timestamp": started, "tps": 3.0, "active_vusers": 1}); err != nil {
		t.Fatal(err)
	}
	runner := NewTestRunner(1, NewHub(), failingStatusStore{SQLiteStore: store})
	record, err := store.GetTest(id)
	if err != nil {
		t.Fatal(err)
	}
	test := managedTestFromRecord(record)
	if err := runner.reconcileStoredActiveTest(test); err == nil {
		t.Fatal("the recovery write did not fail")
	}
	if test.Status != "RUNNING" || test.LiveMetrics != nil || len(test.History) != 0 || test.historyBytes != 0 {
		t.Fatalf("failed recovery left %s with %d points", test.Status, len(test.History))
	}
}

// An HA follower that held a run while it ran serves, once the leader
// finishes it, the summary the leader stored, as a freshly booted replica
// does, not the window it last saw.
func TestFollowerReloadAppliesTerminalSummaryToActiveReplica(t *testing.T) {
	store := openSetBasedBootSQLite(t)
	started := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	const id = "follower-finished"
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "RUNNING", ProjectID: storage.DefaultProjectID, StartTime: started, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	save := func(second int) {
		at := started.Add(time.Duration(second) * time.Second)
		if err := store.SaveHistory(id, at, map[string]any{"timestamp": at, "active_vusers": second, "tps": float64(second), "total_transactions": 10 * second,
			"transactions": map[string]any{"Checkout": map[string]any{"count": second, "avg_ms": 30.5}}}); err != nil {
			t.Fatal(err)
		}
	}
	save(1)
	follower := bootFollower(store, store)
	for second := 2; second <= 6; second++ {
		save(second)
	}
	final := &ManagedTest{ID: id, Status: "COMPLETE"}
	if err := (&TestRunner{historyStore: store}).loadStoredTestHistoryLimit(final, 1); err != nil {
		t.Fatal(err)
	}
	ended := started.Add(time.Minute)
	if _, err := store.UpdateTestStatusIfActiveWithSummary(id, "COMPLETE", &ended, "", terminalRunSummaryJSON(final)); err != nil {
		t.Fatal(err)
	}
	if err := follower.reloadStoredTests(); err != nil {
		t.Fatal(err)
	}
	fresh := bootFollower(store, store)
	follower.mu.RLock()
	got, gotStatus := residentTerminalState(t, follower.tests[id]), follower.tests[id].Status
	follower.mu.RUnlock()
	fresh.mu.RLock()
	want := residentTerminalState(t, fresh.tests[id])
	fresh.mu.RUnlock()
	if gotStatus != "COMPLETE" || got != want {
		t.Fatalf("follower after reload (%s) serves %s; a fresh boot serves %s", gotStatus, got, want)
	}
}

// A run finished before a restart stays a comparison baseline: its summary
// keeps the bounded breakdown compaction captured.
func TestComparisonBaselineSurvivesReboot(t *testing.T) {
	store := openSetBasedBootSQLite(t)
	started := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	const id = "comparison-baseline"
	// The runner boots first, so it does not fail the run as interrupted.
	runner := NewTestRunner(1, NewHub(), store)
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: "Checkout", Status: "RUNNING", ProjectID: storage.DefaultProjectID, StartTime: started, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	point := &LiveMetrics{Timestamp: started.Add(3 * time.Second), ActiveVUsers: 3, TotalTx: 30,
		Transactions:     map[string]*TxMetrics{"Checkout": {Name: "Checkout", Count: 21, AvgMs: 30.5}},
		DependencyHealth: map[string]*TxMetrics{"db": {Name: "db", Count: 4, AvgMs: 2}}}
	run := &ManagedTest{ID: id, Name: "Checkout", ProjectID: storage.DefaultProjectID, Status: "RUNNING", CreatedAt: started, LiveMetrics: point, History: []*LiveMetrics{point}}
	runner.mu.Lock()
	runner.tests[id] = run
	runner.mu.Unlock()
	if err := runner.completeTestRun(run, "COMPLETE", started.Add(time.Minute), "", nil); err != nil {
		t.Fatal(err)
	}
	runner.mu.RLock()
	wantTx, wantDeps, inProcess := comparableBaselineBreakdown(run)
	compacted := run.LiveMetrics.Transactions == nil
	runner.mu.RUnlock()
	if !inProcess || !compacted {
		t.Fatal("in-process completion kept no comparison breakdown")
	}
	booted := bootFollower(store, store)
	booted.mu.RLock()
	gotTx, gotDeps, ok := comparableBaselineBreakdown(booted.tests[id])
	booted.mu.RUnlock()
	if !ok || gotTx["Checkout"] == nil || gotTx["Checkout"].Count != wantTx["Checkout"].Count || gotDeps["db"] == nil || gotDeps["db"].Count != wantDeps["db"].Count {
		t.Fatalf("after reboot the comparison breakdown is %v/%v (%t), want %v/%v", gotTx, gotDeps, ok, wantTx, wantDeps)
	}
}

type summaryDecodeCounter struct{ count *atomic.Int32 }

func (h summaryDecodeCounter) Enabled(context.Context, slog.Level) bool { return true }
func (h summaryDecodeCounter) Handle(_ context.Context, r slog.Record) error {
	if strings.Contains(r.Message, "stored terminal run summary") {
		h.count.Add(1)
	}
	return nil
}
func (h summaryDecodeCounter) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h summaryDecodeCounter) WithGroup(string) slog.Handler      { return h }

// A follower reload that reuses an unchanged finished replica does not decode
// its stored summary: the decode belongs to hydration only.
func TestFollowerReloadDoesNotDecodeReusedSummaries(t *testing.T) {
	store := openSetBasedBootSQLite(t)
	started := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	ended := started.Add(time.Minute)
	const id = "reused-summary"
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "COMPLETE", ProjectID: storage.DefaultProjectID, StartTime: started, EndTime: &ended, Groups: []any{}, TerminalSummaryJSON: `{"schema_version":2}`}); err != nil {
		t.Fatal(err)
	}
	follower := bootFollower(store, store)
	var decodes atomic.Int32
	previous := slog.Default()
	slog.SetDefault(slog.New(summaryDecodeCounter{count: &decodes}))
	defer slog.SetDefault(previous)
	for i := 0; i < 3; i++ {
		if err := follower.reloadStoredTests(); err != nil {
			t.Fatal(err)
		}
	}
	if got := decodes.Load(); got != 0 {
		t.Fatalf("3 reloads of an unchanged, reused finished replica decoded its summary %d times", got)
	}
}

// The summary leaves out raw monitoring samples and stays within its byte
// limit, keeping the live point's scalars when it would not.
func TestTerminalSummaryIsBounded(t *testing.T) {
	point := &LiveMetrics{TPS: 4, TotalTx: 9,
		ELK:       &ELKCaptureStatus{Samples: []ELKLogSample{{}}},
		Dynatrace: &DynatraceCaptureStatus{Logs: []DynatraceLogSample{{}}, Problems: []DynatraceProblemSummary{{}}}}
	test := &ManagedTest{ID: "bounded", LiveMetrics: point, History: []*LiveMetrics{point}}
	var summary terminalRunSummary
	if err := json.Unmarshal([]byte(terminalRunSummaryJSON(test)), &summary); err != nil {
		t.Fatal(err)
	}
	metrics := summary.LiveMetrics.Metrics
	if metrics.ELK == nil || len(metrics.ELK.Samples) != 0 || metrics.Dynatrace == nil || len(metrics.Dynatrace.Logs) != 0 || len(metrics.Dynatrace.Problems) != 0 {
		t.Fatalf("summary kept raw monitoring samples: %+v %+v", metrics.ELK, metrics.Dynatrace)
	}
	if len(point.ELK.Samples) != 1 || len(point.Dynatrace.Logs) != 1 {
		t.Fatal("the summary changed the resident point")
	}
	huge := &LiveMetrics{TPS: 4, TotalTx: 9, GeneratorResources: map[string]*GeneratorResourceSnapshot{}}
	for index := 0; index < 5000; index++ {
		huge.GeneratorResources[fmt.Sprintf("gen-%05d-%s", index, strings.Repeat("y", 60))] = &GeneratorResourceSnapshot{GeneratorID: fmt.Sprint(index), Target: strings.Repeat("t", 40)}
	}
	encoded := terminalRunSummaryJSON(&ManagedTest{ID: "huge", LiveMetrics: huge, History: []*LiveMetrics{huge}})
	if encoded == "" || len(encoded) > maxTerminalRunSummaryBytes {
		t.Fatalf("summary of %d bytes exceeds the %d byte limit", len(encoded), maxTerminalRunSummaryBytes)
	}
	trimmed := &ManagedTest{ID: "huge", Status: "COMPLETE"}
	if !applyStoredTerminalRunSummary(trimmed, encoded) || trimmed.LiveMetrics == nil || trimmed.LiveMetrics.TPS != 4 || trimmed.LiveMetrics.TotalTx != 9 || len(trimmed.LiveMetrics.GeneratorResources) != 0 {
		t.Fatalf("over-limit summary did not keep the live point's scalars: %+v", trimmed.LiveMetrics)
	}
}

// An execution plan ending a run that has started writes a provisional
// summary, which the run's own terminal write replaces; a staged run whose
// stored point cannot be read is ended with a summary without metrics.
func TestExecutionPlanStagedRunSummary(t *testing.T) {
	base := openSetBasedBootSQLite(t)
	started := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	runner := NewTestRunner(1, NewHub(), &unreadableHistoryStore{SQLiteStore: base, badID: "staged-unreadable"})
	point := &LiveMetrics{TPS: 2}
	running := &ManagedTest{ID: "staged-running", MaterializationKey: "key", Status: "RUNNING", StartedAt: &started, LiveMetrics: point, History: []*LiveMetrics{point}}
	waiting := &ManagedTest{ID: "staged-waiting", MaterializationKey: "key", Status: "INITIALIZING"}
	runner.mu.Lock()
	runner.tests[running.ID], runner.tests[waiting.ID] = running, waiting
	runner.mu.Unlock()
	if summary := runner.executionPlanStagedTestTerminalSummary(running.ID, "key", "ABORTED"); !strings.HasPrefix(summary, storage.TerminalSummaryProvisionalPrefix) || !strings.Contains(summary, `"tps":2`) {
		t.Fatalf("started staged run summary = %s, want a provisional one with its metrics", summary)
	}
	if summary := runner.executionPlanStagedTestTerminalSummary(waiting.ID, "key", "ABORTED"); summary != `{"schema_version":1}` {
		t.Fatalf("unstarted staged run summary = %s", summary)
	}
	if summary := runner.executionPlanStagedTestTerminalSummary("staged-unreadable", "key", "FAILED"); summary != `{"schema_version":1}` {
		t.Fatalf("unreadable staged run summary = %s", summary)
	}
	loaded := &ManagedTest{ID: "provisional"}
	if !applyStoredTerminalRunSummary(loaded, provisionalTerminalRunSummaryJSON(&ManagedTest{ID: "provisional", LiveMetrics: point})) || loaded.LiveMetrics == nil {
		t.Fatal("a provisional summary does not load")
	}
}
