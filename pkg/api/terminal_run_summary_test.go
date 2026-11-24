package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// residentTerminalState renders what a finished run keeps resident: its live
// point and retained history point with the fields their JSON form omits,
// whether they are one point, its sparkline and its history accounting.
func residentTerminalState(t *testing.T, test *ManagedTest) string {
	t.Helper()
	type point struct {
		Metrics              *LiveMetrics
		ActiveRuntimeSeconds float64
		SampleWindowSeconds  float64
		Peaks                map[string]*ServerTelemetrySummary
	}
	render := func(metrics *LiveMetrics) *point {
		if metrics == nil {
			return nil
		}
		return &point{metrics, metrics.ActiveRuntimeSeconds, metrics.SampleWindowSeconds, metrics.slaTelemetryPeaks}
	}
	state := struct {
		Live         *point
		History      []*point
		LiveIsTail   bool
		Sparkline    []TestSparklinePoint
		HistoryBytes int64
		Weights      []int64
		Comparison   *runComparisonBreakdown
	}{Live: render(test.LiveMetrics), Sparkline: test.Sparkline, HistoryBytes: test.historyBytes, Weights: test.historyWeights, Comparison: test.comparisonBreakdown}
	for _, metrics := range test.History {
		state.History = append(state.History, render(metrics))
	}
	state.LiveIsTail = len(test.History) == 1 && test.History[0] == test.LiveMetrics
	encoded, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// terminalSummaryHistoryReads counts the interval-history statements of a
// statement count.
func terminalSummaryHistoryReads(counts map[string]int) int {
	reads := 0
	for statement, count := range counts {
		if strings.Contains(statement, "test_interval_summaries") || strings.Contains(statement, "test_history") {
			reads += count
		}
	}
	return reads
}

// terminalSummaryPoint is a point carrying every collection terminal
// compaction drops, server telemetry for the SLA peaks, and the fields
// LiveMetrics keeps out of its JSON form.
func terminalSummaryPoint(second int) *LiveMetrics {
	runTotal := int64(100 * second)
	return &LiveMetrics{
		Timestamp: time.Unix(int64(1_800_000_000+second), 0).UTC(), ActiveVUsers: int64(second), TPS: float64(second) + 0.5,
		TotalTx: int64(10 * second), TotalErrors: 1, ErrorPct: 10, P95Ms: float64(100 + second), RunTotalTx: &runTotal,
		ErrorBreakdown: map[string]int64{"timeout": 1},
		Transactions: map[string]*TxMetrics{
			"checkout": {Count: int64(second), ServerTelemetry: &ServerTelemetrySummary{Samples: int64(second), AvgServerProcessingMs: float64(200 + second), AvgTransferMs: 30}},
		},
		GroupMetrics:         map[string]*GroupLiveMetrics{"buyers": {Name: "buyers", VUsers: second, Transactions: int64(10 * second)}},
		ActiveRuntimeSeconds: float64(second), SampleWindowSeconds: 1,
	}
}

// The summary a finished run is stored with is what terminal compaction
// leaves resident in the process that finished it: a reboot serves the run
// exactly as that process did, from the row, without reading interval rows.
func TestTerminalSummaryEqualsInProcessCompaction(t *testing.T) {
	exerciseTerminalSummaryEqualsInProcessCompaction(t, openSetBasedBootSQLite)
}

func exerciseTerminalSummaryEqualsInProcessCompaction(t *testing.T, open func(*testing.T) *storage.SQLiteStore) {
	store := open(t)
	runner := NewTestRunner(1, NewHub(), store)
	started := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	const id = "terminal-summary-in-process"
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "RUNNING", ProjectID: storage.DefaultProjectID, StartTime: started, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	history := []*LiveMetrics{terminalSummaryPoint(1), terminalSummaryPoint(2), terminalSummaryPoint(3)}
	// Interval rows that differ from the resident points: a boot that read
	// them would load other values.
	for second := 1; second <= 5; second++ {
		if err := store.SaveHistory(id, started.Add(time.Duration(second)*time.Second), map[string]any{"timestamp": started, "tps": 999.0, "active_vusers": 999}); err != nil {
			t.Fatal(err)
		}
	}
	run := &ManagedTest{ID: id, Name: id, ProjectID: storage.DefaultProjectID, Status: "RUNNING", CreatedAt: started, History: history, LiveMetrics: history[len(history)-1]}
	runner.mu.Lock()
	runner.tests[id] = run
	runner.mu.Unlock()
	if err := runner.completeTestRun(run, "COMPLETE", started.Add(time.Minute), "", nil); err != nil {
		t.Fatalf("completeTestRun: %v", err)
	}
	runner.mu.RLock()
	inProcess := residentTerminalState(t, run)
	peaks := len(run.LiveMetrics.slaTelemetryPeaks)
	sparkline := len(run.Sparkline)
	runner.mu.RUnlock()
	_, _, comparable := comparableBaselineBreakdown(run)
	if peaks == 0 || sparkline != len(history) || !comparable {
		t.Fatalf("the fixture did not exercise compaction: %d SLA peaks, %d sparkline points, comparison breakdown %t", peaks, sparkline, comparable)
	}
	record, err := store.GetTest(id)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != "COMPLETE" || record.TerminalSummaryJSON == "" {
		t.Fatalf("terminal row %s has summary %q", record.Status, record.TerminalSummaryJSON)
	}

	var booted *TestRunner
	counts := countBootStatements(t, func() { booted = bootFollower(store, store) })
	if reads := terminalSummaryHistoryReads(counts); reads != 0 {
		t.Fatalf("boot read interval history %d times for a finished run with a summary", reads)
	}
	booted.mu.RLock()
	rebooted := residentTerminalState(t, booted.tests[id])
	booted.mu.RUnlock()
	if rebooted != inProcess {
		t.Fatalf("rebooted finished run differs from the in-process compaction:\nin process %s\nrebooted  %s", inProcess, rebooted)
	}

	// HA reload re-hydrates it the same way.
	booted.mu.Lock()
	booted.tests = map[string]*ManagedTest{}
	booted.mu.Unlock()
	counts = countBootStatements(t, func() {
		if err := booted.reloadStoredTests(); err != nil {
			t.Fatal(err)
		}
	})
	if reads := terminalSummaryHistoryReads(counts); reads != 0 {
		t.Fatalf("reload read interval history %d times", reads)
	}
	booted.mu.RLock()
	reloaded := residentTerminalState(t, booted.tests[id])
	booted.mu.RUnlock()
	if reloaded != inProcess {
		t.Fatalf("reloaded finished run differs from the in-process compaction:\nin process %s\nreloaded  %s", inProcess, reloaded)
	}
}

// Finished runs boot from their stored summary with no interval-history
// statement, however many there are.
func TestBootUsesTerminalSummaryWithoutHistoryQuery(t *testing.T) {
	exerciseBootUsesTerminalSummaryWithoutHistoryQuery(t, openSetBasedBootSQLite)
}

func exerciseBootUsesTerminalSummaryWithoutHistoryQuery(t *testing.T, open func(*testing.T) *storage.SQLiteStore) {
	for _, runs := range []int{3, storedHydrationBatchSize + 3} {
		t.Run(fmt.Sprint(runs), func(t *testing.T) {
			store := open(t)
			seedSetBasedBootStore(t, store, bootSeed{finishedRuns: runs})
			_ = bootFollower(store, store)
			var booted *TestRunner
			counts := countBootStatements(t, func() { booted = bootFollower(store, store) })
			if reads := terminalSummaryHistoryReads(counts); reads != 0 {
				t.Fatalf("boot of %d finished runs read interval history %d times", runs, reads)
			}
			booted.mu.RLock()
			defer booted.mu.RUnlock()
			for index := 0; index < runs; index++ {
				test := booted.tests[fmt.Sprintf("boot-run-%04d", index)]
				if test == nil || test.LiveMetrics == nil || test.LiveMetrics.ActiveVUsers != 1 || len(test.Sparkline) != 1 {
					t.Fatalf("finished run %d did not load its summary: %#v", index, test)
				}
			}
		})
	}
}

// A run a leader boot fails was interrupted before it wrote a summary; its
// summary is built, once, from its newest stored point, which is exactly what
// a boot rebuilt for a finished run before the summary was persisted.
func TestRecoveredRunSummaryEqualsHistoryReconstruction(t *testing.T) {
	store := openSetBasedBootSQLite(t)
	started := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	const id = "terminal-summary-recovered"
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "RUNNING", ProjectID: storage.DefaultProjectID, StartTime: started, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	for second := 1; second <= 4; second++ {
		at := started.Add(time.Duration(second) * time.Second)
		if err := store.SaveHistory(id, at, map[string]any{
			"timestamp": at, "active_vusers": second, "tps": float64(second) + 0.5, "p95_ms": float64(20 + second), "total_transactions": 10 * second,
			"transactions": map[string]any{"Checkout": map[string]any{"count": second, "avg_ms": 30.5}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	// The reconstruction a boot performed for a finished run: its newest
	// stored point, compacted.
	reconstructed := &ManagedTest{ID: id, Status: "FAILED"}
	if err := (&TestRunner{historyStore: store}).loadStoredTestHistoryLimit(reconstructed, 1); err != nil {
		t.Fatal(err)
	}
	compactTerminalManagedTestLocked(reconstructed)
	want := residentTerminalState(t, reconstructed)

	leader := NewTestRunner(1, NewHub(), store)
	leader.mu.RLock()
	failed := leader.tests[id]
	status, onLeader := failed.Status, residentTerminalState(t, failed)
	leader.mu.RUnlock()
	if status != "FAILED" || onLeader != want {
		t.Fatalf("leader boot left the run %s with %s, want FAILED with %s", status, onLeader, want)
	}
	record, err := store.GetTest(id)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != "FAILED" || record.TerminalSummaryJSON == "" {
		t.Fatalf("recovered row %s has summary %q", record.Status, record.TerminalSummaryJSON)
	}
	var follower *TestRunner
	counts := countBootStatements(t, func() { follower = bootFollower(store, store) })
	if reads := terminalSummaryHistoryReads(counts); reads != 0 {
		t.Fatalf("boot read interval history %d times for the recovered run", reads)
	}
	follower.mu.RLock()
	got := residentTerminalState(t, follower.tests[id])
	follower.mu.RUnlock()
	if got != want {
		t.Fatalf("recovered run boots as %s, want the history reconstruction %s", got, want)
	}
}

// A finished run whose summary column is empty loads without live metrics or
// a sparkline, and boot still reads no interval history for it.
func TestTerminalRunWithoutSummaryLoadsWithoutHistoryQuery(t *testing.T) {
	store := openSetBasedBootSQLite(t)
	started := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	const id = "terminal-summary-missing"
	ended := started.Add(time.Minute)
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "COMPLETE", ProjectID: storage.DefaultProjectID, StartTime: started, EndTime: &ended, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveHistory(id, started, map[string]any{"timestamp": started, "tps": 5.0, "active_vusers": 2}); err != nil {
		t.Fatal(err)
	}
	var booted *TestRunner
	counts := countBootStatements(t, func() { booted = bootFollower(store, store) })
	if reads := terminalSummaryHistoryReads(counts); reads != 0 {
		t.Fatalf("boot read interval history %d times for a finished run without a summary", reads)
	}
	booted.mu.RLock()
	test := booted.tests[id]
	booted.mu.RUnlock()
	if test == nil || test.Status != "COMPLETE" || test.LiveMetrics != nil || len(test.History) != 0 || len(test.Sparkline) != 0 {
		t.Fatalf("finished run without a summary loaded %#v", test)
	}
	// The run list still renders it.
	if listed := booted.ListTests(); len(listed) != 1 || listed[0].ID != id || listed[0].LiveMetrics != nil {
		t.Fatalf("run list = %#v", listed)
	}
}

func TestStoredTerminalSummaryOfAnotherVersionIsIgnored(t *testing.T) {
	for _, raw := range []string{"", "  ", "{", `{"schema_version":2,"live_metrics":{"metrics":{"tps":7}}}`, `{"live_metrics":{"metrics":{"tps":7}}}`} {
		test := &ManagedTest{ID: "summary-version", Status: "COMPLETE"}
		if applyStoredTerminalRunSummary(test, raw) || test.LiveMetrics != nil || test.History != nil || test.Sparkline != nil {
			t.Fatalf("summary %q was applied: %#v", raw, test)
		}
	}
	test := &ManagedTest{ID: "summary-version", Status: "COMPLETE"}
	if !applyStoredTerminalRunSummary(test, `{"schema_version":1,"live_metrics":{"metrics":{"tps":7}}}`) || test.LiveMetrics == nil || test.LiveMetrics.TPS != 7 || len(test.History) != 1 || test.History[0] != test.LiveMetrics {
		t.Fatalf("version 1 summary not applied: %#v", test)
	}
}

// A run with no metrics still records a summary, so an empty column only
// means the run was written by a store that cannot carry one.
func TestTerminalSummaryOfRunWithoutMetrics(t *testing.T) {
	encoded := terminalRunSummaryJSON(&ManagedTest{ID: "no-metrics", Status: "ABORTED"})
	if encoded != `{"schema_version":1}` {
		t.Fatalf("summary of a run without metrics = %s", encoded)
	}
	if terminalRunSummaryJSONForStatus(&ManagedTest{ID: "running"}, "RUNNING") != "" {
		t.Fatal("a non-terminal status write carries a summary")
	}
}
