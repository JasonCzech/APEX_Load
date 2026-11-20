//go:build postgres_integration

package storage

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// Saving a 100k-row live table as a pool on Postgres must finish inside
// the handler's fixed 15 s save budget (project_live_table_save_as_pool.go:194).
func TestSaveLargeLiveTableAsPoolFitsSaveBudgetOnPostgres(t *testing.T) {
	s := newPostgresLiveTableTestStore(t).SQLiteStore
	_, term := liveTableTestFixture(t, s)

	// Measure one plain round trip so the result can be read against latency.
	const probes = 2000
	probeStart := time.Now()
	for i := 0; i < probes; i++ {
		var one int
		if err := s.db.db.QueryRowContext(context.Background(), `SELECT 1`).Scan(&one); err != nil {
			t.Fatal(err)
		}
	}
	rtt := time.Since(probeStart) / probes
	t.Logf("measured round trip (SELECT 1): %v", rtt)

	rows := make([]*SharedDataPoolRow, 0, MaxLiveTableSeedRows)
	for i := 0; i < MaxLiveTableSeedRows; i++ {
		rows = append(rows, &SharedDataPoolRow{ID: fmt.Sprintf("live-row-%06d", i), Data: map[string]string{"id": fmt.Sprintf("v%06d", i)}, Status: "available"})
	}
	// Same budget as the handler: context.WithTimeout(..., 15*time.Second).
	saveCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := time.Now()
	result, err := s.SaveLiveTableSnapshotAsPool(saveCtx, LiveTableSnapshotPoolRequest{PoolID: "large-saved-pool", ProjectID: DefaultProjectID, Name: "Large saved", Columns: []string{"id"}, Rows: rows}, term)
	elapsed := time.Since(start)
	// Two statements per row would be ~2*len(rows) round trips of latency alone.
	t.Logf("SaveLiveTableSnapshotAsPool(%d rows) elapsed=%v err=%v (budget 15s; per-row statements would cost ~%v of latency)", len(rows), elapsed, err, time.Duration(2*len(rows))*rtt)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(saveCtx.Err(), context.DeadlineExceeded) {
			t.Fatalf("save of %d rows did not finish within the 15s save budget: elapsed=%v err=%v", len(rows), elapsed, err)
		}
		t.Fatalf("save failed: elapsed=%v err=%v", elapsed, err)
	}
	if result == nil || result.Pool == nil {
		t.Fatalf("no saved pool: %+v", result)
	}
	var count int
	if err := s.db.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM shared_data_pool_rows WHERE pool_id=$1`, result.Pool.ID).Scan(&count); err != nil || count != len(rows) {
		t.Fatalf("saved pool row count = %d (%v), want %d", count, err, len(rows))
	}
}
