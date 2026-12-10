//go:build postgres_integration

package storage

import (
	"testing"
	"time"
)

func TestPostgresSLAHistoryRoundTrip(t *testing.T) {
	store, _ := newPostgresTestStore(t, "sla_history")
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := store.SaveTest(&TestRecord{ID: "pg-sla", Name: "pg-sla", Status: "RUNNING", StartTime: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveHistory("pg-sla", now, map[string]any{
		"timestamp":       now,
		"avg_response_ms": 400.0,
		"sla_eligible":    5,
		"sla_missed":      2,
		"transactions": map[string]any{
			"Checkout": map[string]any{"name": "Checkout", "tps": 5.0, "count": 5, "errors": 0, "avg_ms": 400.0, "sla_eligible": 5, "sla_missed": 2},
		},
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := store.GetHistory("pg-sla")
	if err != nil || len(rows) != 1 {
		t.Fatalf("GetHistory: %+v, err=%v", rows, err)
	}
	row := rows[0].(IntervalSummaryRecord)
	if row.NetworkPhases != nil {
		t.Fatalf("expected nil NetworkPhases when only SLA counts saved, got %+v", row.NetworkPhases)
	}
	if row.SLAEligible == nil || *row.SLAEligible != 5 || row.SLAMissed == nil || *row.SLAMissed != 2 {
		t.Fatalf("SLA fleet counts = %v/%v, want 5/2", row.SLAEligible, row.SLAMissed)
	}
	if tx := row.Transactions["Checkout"]; tx == nil || tx.SLAEligible == nil || *tx.SLAEligible != 5 || *tx.SLAMissed != 2 {
		t.Fatalf("Checkout tx SLA = %+v, want 5/2", tx)
	}
}
