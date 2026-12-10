package storage

import (
	"context"
	"errors"
	"testing"
	"time"
)

// checkNewestTestHistoryTimestamp runs on SQLite and on PostgreSQL
// (newest_history_timestamp_postgres_integration_test.go). HA-02's failover
// gap reads it inside the adoption pass, under the pass's context.
func checkNewestTestHistoryTimestamp(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	for _, id := range []string{"newest-typed", "newest-legacy", "newest-none"} {
		if err := store.SaveTest(&TestRecord{ID: id, Name: id, ProjectID: DefaultProjectID, Status: "RUNNING", StartTime: start, StartedAt: &start, Groups: []any{}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, found, err := store.NewestTestHistoryTimestamp(ctx, "newest-none"); err != nil || found {
		t.Fatalf("a run without history = (found %v, %v)", found, err)
	}
	if _, found, err := store.NewestTestHistoryTimestamp(ctx, "missing-run"); err != nil || found {
		t.Fatalf("a missing run = (found %v, %v)", found, err)
	}

	newest := start.Add(40 * time.Second)
	for _, at := range []time.Time{start.Add(10 * time.Second), newest, start.Add(20 * time.Second)} {
		if err := store.SaveHistory("newest-typed", at, IntervalSummaryRecord{Timestamp: at, TPS: 1}); err != nil {
			t.Fatal(err)
		}
	}
	got, found, err := store.NewestTestHistoryTimestamp(ctx, "newest-typed")
	if err != nil || !found || !got.Equal(newest) {
		t.Fatalf("typed history newest = (%v, %v, %v), want %v", got, found, err, newest)
	}
	// The same sample GetHistoryLimit(id, 1) hydrates.
	history, err := store.GetHistoryLimit("newest-typed", 1)
	if err != nil || len(history) != 1 {
		t.Fatalf("GetHistoryLimit = %v, %v", history, err)
	}
	if record, ok := history[0].(IntervalSummaryRecord); !ok || !record.Timestamp.Equal(got) {
		t.Fatalf("GetHistoryLimit newest = %+v, want %v", history[0], got)
	}

	// A run with only legacy rows.
	legacyNewest := start.Add(30 * time.Second)
	for _, at := range []time.Time{start.Add(5 * time.Second), legacyNewest} {
		if _, err := store.db.Exec(`INSERT INTO test_history (test_id, timestamp, metrics_json) VALUES (?, ?, ?)`, "newest-legacy", at, `{"tps":1}`); err != nil {
			t.Fatal(err)
		}
	}
	if got, found, err := store.NewestTestHistoryTimestamp(ctx, "newest-legacy"); err != nil || !found || !got.Equal(legacyNewest) {
		t.Fatalf("legacy history newest = (%v, %v, %v), want %v", got, found, err, legacyNewest)
	}

	// The read honours its context.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := store.NewestTestHistoryTimestamp(cancelled, "newest-typed"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled read = %v, want context.Canceled", err)
	}
}

func TestNewestTestHistoryTimestamp(t *testing.T) {
	checkNewestTestHistoryTimestamp(t, newHAFencingStore(t))
}
