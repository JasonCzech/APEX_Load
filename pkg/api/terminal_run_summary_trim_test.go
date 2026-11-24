package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

// transientHistoryStore fails its first history reads with a transient error
// (a lock or statement timeout), then serves them.
type transientHistoryStore struct {
	*storage.SQLiteStore
	failures atomic.Int32
}

func (s *transientHistoryStore) fail() error {
	if s.failures.Add(-1) >= 0 {
		return fmt.Errorf("canceling statement due to lock timeout: %w", context.DeadlineExceeded)
	}
	return nil
}

func (s *transientHistoryStore) GetHistoryLimit(id string, limit int) ([]any, error) {
	if err := s.fail(); err != nil {
		return nil, err
	}
	return s.SQLiteStore.GetHistoryLimit(id, limit)
}

func (s *transientHistoryStore) GetHistory(id string) ([]any, error) {
	if err := s.fail(); err != nil {
		return nil, err
	}
	return s.SQLiteStore.GetHistory(id)
}

func (s *transientHistoryStore) ListLatestHistoryByTestIDs(ids []string) (map[string][]any, error) {
	if err := s.fail(); err != nil {
		return nil, err
	}
	return s.SQLiteStore.ListLatestHistoryByTestIDs(ids)
}

// A transient history-read error during recovery still fails the run, but its
// summary without metrics is provisional: a later terminal write with the
// readable summary replaces it. A corrupt point's summary is final.
func TestTransientHistoryErrorLeavesRecoverySummaryProvisional(t *testing.T) {
	base := openSetBasedBootSQLite(t)
	started := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	const id = "transient-history"
	if err := base.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "RUNNING", ProjectID: storage.DefaultProjectID, StartTime: started, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	if err := base.SaveHistory(id, started, map[string]any{"timestamp": started, "tps": 7.0, "active_vusers": 3, "total_transactions": 70}); err != nil {
		t.Fatal(err)
	}
	store := &transientHistoryStore{SQLiteStore: base}
	store.failures.Store(2) // the batch prefetch and the per-row read
	_ = NewTestRunner(1, NewHub(), store)
	record, err := base.GetTest(id)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != "FAILED" || !strings.HasPrefix(record.TerminalSummaryJSON, storage.TerminalSummaryProvisionalPrefix) {
		t.Fatalf("transient read error: run %s with summary %q, want FAILED with a provisional one", record.Status, record.TerminalSummaryJSON)
	}
	readable, err := (&TestRunner{historyStore: base}).storedTerminalRunSummaryJSON(id)
	if err != nil {
		t.Fatal(err)
	}
	ended := started.Add(time.Minute)
	if err := base.UpdateTestStatusWithSummary(id, "FAILED", &ended, record.Error, readable); err != nil {
		t.Fatal(err)
	}
	if record, _ = base.GetTest(id); !strings.Contains(record.TerminalSummaryJSON, `"tps":7`) {
		t.Fatalf("the readable summary did not replace the provisional one: %s", record.TerminalSummaryJSON)
	}

	if historyDecodeError(fmt.Errorf("read: %w", context.DeadlineExceeded)) || !historyDecodeError(errUnreadableHistory) {
		t.Fatal("history read errors are misclassified")
	}
}

// A run whose summary crosses the size limit because of its comparison
// breakdown keeps a trimmed breakdown, its highest-volume entries first, and
// stays a comparison baseline after a restart.
func TestTerminalSummaryCeilingKeepsComparisonBaseline(t *testing.T) {
	point := &LiveMetrics{Timestamp: time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC), TPS: 50, TotalTx: 5000,
		Transactions: map[string]*TxMetrics{}, DependencyHealth: map[string]*TxMetrics{}}
	tx := func(name string, i int) *TxMetrics {
		return &TxMetrics{Name: name, TPS: 1.5, Count: int64(1000 - i), Errors: 2, AvgMs: 31.5, P50Ms: 28, P90Ms: 55, P95Ms: 70, P99Ms: 120,
			PercentileQuality: "sketch", Groups: []string{"browse"},
			ServerTelemetry: &ServerTelemetrySummary{Samples: 3, AvgServerProcessingMs: 40},
			Exemplars:       []engine.TraceExemplar{{TraceID: strings.Repeat("a", 32), SpanID: strings.Repeat("b", 16), DurationMs: 120, Success: true, Reason: strings.Repeat("slowest ", 20), Timestamp: point.Timestamp}}}
	}
	for i := 0; i < 300; i++ {
		name := fmt.Sprintf("T%03d_Checkout_Submit_Order", i)
		point.Transactions[name] = tx(name, i)
		dependency := fmt.Sprintf("https://api.example.internal/v2/orders/%03d", i)
		point.DependencyHealth[dependency] = tx(dependency, i)
	}
	test := &ManagedTest{ID: "many-tx", Status: "COMPLETE", LiveMetrics: point, History: []*LiveMetrics{point}}
	if full, _ := json.Marshal(terminalRunSummaryOf(test)); len(full) <= maxTerminalRunSummaryBytes {
		t.Fatalf("fixture summary is %d bytes, not over the %d byte limit", len(full), maxTerminalRunSummaryBytes)
	}
	encoded := terminalRunSummaryJSON(test)
	if encoded == "" || len(encoded) > maxTerminalRunSummaryBytes {
		t.Fatalf("summary of %d bytes, limit %d", len(encoded), maxTerminalRunSummaryBytes)
	}
	if len(point.Transactions["T000_Checkout_Submit_Order"].Exemplars) != 1 {
		t.Fatal("trimming changed the resident point")
	}
	loaded := &ManagedTest{ID: "many-tx", Status: "COMPLETE"}
	if !applyStoredTerminalRunSummary(loaded, encoded) {
		t.Fatal("trimmed summary does not decode")
	}
	gotTx, gotDeps, ok := comparableBaselineBreakdown(loaded)
	if !ok || len(gotTx) == 0 || len(gotDeps) == 0 {
		t.Fatalf("after reboot a 300-transaction run is no longer a comparison baseline (summary %d bytes)", len(encoded))
	}
	busiest := gotTx["T000_Checkout_Submit_Order"]
	if busiest == nil || busiest.Count != 1000 || busiest.Exemplars != nil || busiest.ServerTelemetry != nil {
		t.Fatalf("trimmed breakdown lost the busiest entry or kept its detail: %+v", busiest)
	}
}

// A follower promoted to leader that itself fails an interrupted run (the old
// leader died before its terminal write) serves the summary it stored, as a
// fresh boot does, not the window it held.
func TestPromotedFollowerFailingRunServesStoredSummary(t *testing.T) {
	store := openSetBasedBootSQLite(t)
	started := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	const id = "promoted-fails"
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "RUNNING", ProjectID: storage.DefaultProjectID, StartTime: started, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	save := func(second int) {
		at := started.Add(time.Duration(second) * time.Second)
		if err := store.SaveHistory(id, at, map[string]any{"timestamp": at, "active_vusers": second, "tps": float64(second), "total_transactions": 10 * second}); err != nil {
			t.Fatal(err)
		}
	}
	save(1)
	leadership := newExecutionLeadership(&fakeLeaseStore{dfltOK: false}, "promoted")
	follower := NewTestRunner(2, NewHub(), store, WithExecutionLeadership(leadership))
	for second := 2; second <= 6; second++ {
		save(second)
	}
	leadership.mu.Lock()
	leadership.leader.Store(true)
	leadership.mu.Unlock()
	if err := follower.reloadStoredTests(); err != nil {
		t.Fatal(err)
	}
	record, err := store.GetTest(id)
	if err != nil {
		t.Fatal(err)
	}
	follower.mu.RLock()
	current := follower.tests[id]
	gotStatus, got := current.Status, residentTerminalState(t, current)
	follower.mu.RUnlock()
	if record.Status != "FAILED" || gotStatus != "FAILED" {
		t.Fatalf("promoted leader left the run durable %s, in memory %s; want FAILED", record.Status, gotStatus)
	}
	fresh := bootFollower(store, store)
	fresh.mu.RLock()
	want := residentTerminalState(t, fresh.tests[id])
	fresh.mu.RUnlock()
	if got != want {
		t.Fatalf("promoted leader that failed the run serves\n%s\nfresh boot serves\n%s", got, want)
	}
}
