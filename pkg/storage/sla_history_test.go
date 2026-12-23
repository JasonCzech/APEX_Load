package storage

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestSQLiteSLAHistoryRoundTripAndCompaction(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "sla_history.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	now := time.Now().UTC().Truncate(time.Millisecond)
	for _, id := range []string{"run-no-sla", "run-sla-no-phases", "run-sla-with-phases"} {
		if err := store.SaveTest(&TestRecord{ID: id, Name: id, Status: "RUNNING", StartTime: now}); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Run without SLA leaves network_phases_json NULL and SLA counts nil.
	if err := store.SaveHistory("run-no-sla", now, map[string]any{
		"timestamp":       now,
		"avg_response_ms": 42.0,
		"transactions": map[string]any{
			"Browse": map[string]any{"name": "Browse", "tps": 1.0, "count": 1, "errors": 0, "avg_ms": 42.0},
		},
	}); err != nil {
		t.Fatal(err)
	}
	var nullCount int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM test_interval_summaries WHERE test_id = ? AND network_phases_json IS NULL`, "run-no-sla").Scan(&nullCount); err != nil || nullCount != 1 {
		t.Fatalf("non-SLA run must store NULL network_phases_json, got count=%d err=%v", nullCount, err)
	}
	noSLAHist, err := store.GetHistory("run-no-sla")
	if err != nil || len(noSLAHist) != 1 {
		t.Fatalf("GetHistory(run-no-sla) = %+v, err=%v", noSLAHist, err)
	}
	noSLARow := noSLAHist[0].(IntervalSummaryRecord)
	if noSLARow.NetworkPhases != nil || noSLARow.SLAEligible != nil || noSLARow.SLAMissed != nil {
		t.Fatalf("expected nil NetworkPhases and SLA counts, got %+v", noSLARow)
	}
	if tx := noSLARow.Transactions["Browse"]; tx == nil || tx.SLAEligible != nil || tx.SLAMissed != nil {
		t.Fatalf("expected nil tx SLA counts, got %+v", tx)
	}

	// 2. Run with SLA (including idle 0/0 window) and NO network phases keeps NetworkPhases == nil.
	if err := store.SaveHistory("run-sla-no-phases", now, map[string]any{
		"timestamp":       now,
		"avg_response_ms": 0.0,
		"sla_eligible":    0,
		"sla_missed":      0,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveHistory("run-sla-no-phases", now.Add(time.Second), map[string]any{
		"timestamp":       now.Add(time.Second),
		"avg_response_ms": 600.0,
		"sla_eligible":    4,
		"sla_missed":      1,
		"transactions": map[string]any{
			"Login": map[string]any{"name": "Login", "tps": 4.0, "count": 4, "errors": 0, "avg_ms": 600.0, "sla_eligible": 4, "sla_missed": 1},
			"Other": map[string]any{"name": "Other", "tps": 1.0, "count": 1, "errors": 0, "avg_ms": 100.0},
		},
	}); err != nil {
		t.Fatal(err)
	}
	slaNoPhaseHist, err := store.GetHistory("run-sla-no-phases")
	if err != nil || len(slaNoPhaseHist) != 2 {
		t.Fatalf("GetHistory(run-sla-no-phases) = %+v, err=%v", slaNoPhaseHist, err)
	}
	idleRow := slaNoPhaseHist[0].(IntervalSummaryRecord)
	if idleRow.NetworkPhases != nil || idleRow.SLAEligible == nil || *idleRow.SLAEligible != 0 || idleRow.SLAMissed == nil || *idleRow.SLAMissed != 0 {
		t.Fatalf("idle SLA row mismatch: %+v", idleRow)
	}
	activeRow := slaNoPhaseHist[1].(IntervalSummaryRecord)
	if activeRow.NetworkPhases != nil || activeRow.SLAEligible == nil || *activeRow.SLAEligible != 4 || activeRow.SLAMissed == nil || *activeRow.SLAMissed != 1 {
		t.Fatalf("active SLA row without phases mismatch: %+v", activeRow)
	}
	if login := activeRow.Transactions["Login"]; login == nil || login.SLAEligible == nil || *login.SLAEligible != 4 || *login.SLAMissed != 1 {
		t.Fatalf("Login tx SLA mismatch: %+v", login)
	}
	if other := activeRow.Transactions["Other"]; other == nil || other.SLAEligible != nil || other.SLAMissed != nil {
		t.Fatalf("unconfigured tx Other must remain nil, got %+v", other)
	}

	// 3. Run with BOTH network phases AND SLA preserves both faithfully (also via ListLatestHistoryByTestIDs).
	sampleWithBoth := networkPhaseHistorySample(now, 2.5)
	sampleWithBoth["sla_eligible"] = 7
	sampleWithBoth["sla_missed"] = 2
	if err := store.SaveHistory("run-sla-with-phases", now, sampleWithBoth); err != nil {
		t.Fatal(err)
	}
	bothHist, err := store.GetHistory("run-sla-with-phases")
	if err != nil || len(bothHist) != 1 {
		t.Fatalf("GetHistory(run-sla-with-phases) = %+v, err=%v", bothHist, err)
	}
	bothRow := bothHist[0].(IntervalSummaryRecord)
	if bothRow.NetworkPhases == nil || bothRow.NetworkPhases.AvgDNSMs != 2.5 || bothRow.SLAEligible == nil || *bothRow.SLAEligible != 7 || *bothRow.SLAMissed != 2 {
		t.Fatalf("SLA + network phases row mismatch: %+v (phases=%+v)", bothRow, bothRow.NetworkPhases)
	}
	latestByID, err := store.ListLatestHistoryByTestIDs([]string{"run-sla-with-phases", "run-no-sla"})
	if err != nil {
		t.Fatalf("ListLatestHistoryByTestIDs: %v", err)
	}
	rows := latestByID["run-sla-with-phases"]
	if len(rows) != 1 {
		t.Fatalf("set-based latest history len = %d, want 1", len(rows))
	}
	if got := rows[0].(IntervalSummaryRecord); got.SLAEligible == nil || *got.SLAEligible != 7 || got.SLAMissed == nil || *got.SLAMissed != 2 || got.NetworkPhases == nil {
		t.Fatalf("set-based latest history read mismatch: %+v", got)
	}

	// 4. Compaction clears SLA counts on overflow and propagates absence on same-key collision.
	tooMany := make(map[string]*IntervalTransactionRecord, maxPersistedIntervalSummaryTransactions+4)
	for i := 0; i < maxPersistedIntervalSummaryTransactions+4; i++ {
		e, m := int64(2), int64(1)
		name := fmt.Sprintf("tx-%04d", i)
		tooMany[name] = &IntervalTransactionRecord{Name: name, Count: 2, TPS: 1, SLAEligible: &e, SLAMissed: &m}
	}
	compacted := compactIntervalSummaryTransactions(tooMany)
	if ov := compacted[intervalSummaryTransactionOverflow]; ov == nil || ov.SLAEligible != nil || ov.SLAMissed != nil {
		t.Fatalf("overflow row must never retain SLA counts, got %+v", ov)
	}

	dest := make(map[string]*IntervalTransactionRecord)
	e1, m1 := int64(3), int64(1)
	mergeIntervalSummaryTransaction(dest, "Shared", &IntervalTransactionRecord{Name: "Shared", Count: 3, SLAEligible: &e1, SLAMissed: &m1})
	mergeIntervalSummaryTransaction(dest, "Shared", &IntervalTransactionRecord{Name: "Shared", Count: 2})
	if shared := dest["Shared"]; shared == nil || shared.SLAEligible != nil || shared.SLAMissed != nil {
		t.Fatalf("colliding known+absent SLA merge must become nil, got %+v", shared)
	}
}

// Attempts that were not timed are counted and are in no average.
func TestMergedIntervalTransactionsWeighTimedAttempts(t *testing.T) {
	merged := map[string]*IntervalTransactionRecord{}
	mergeIntervalSummaryTransaction(merged, "Open", &IntervalTransactionRecord{Count: 10, NotTimed: 10})
	mergeIntervalSummaryTransaction(merged, "Open", &IntervalTransactionRecord{Count: 10, AvgMs: 2000})
	mergeIntervalSummaryTransaction(merged, "Open", &IntervalTransactionRecord{Count: 4, NotTimed: 4})
	if got := merged["Open"]; got.Count != 24 || got.NotTimed != 14 || got.AvgMs != 2000 {
		t.Fatalf("merged = %+v, want 24 attempts, 14 not timed, 2000 ms", got)
	}
	mergeIntervalSummaryTransaction(merged, "Never", &IntervalTransactionRecord{Count: 1, NotTimed: 1})
	mergeIntervalSummaryTransaction(merged, "Never", &IntervalTransactionRecord{Count: 1, NotTimed: 1})
	if got := merged["Never"]; got.NotTimed != 2 || got.AvgMs != 0 {
		t.Fatalf("merged without a timed attempt = %+v", got)
	}
}
