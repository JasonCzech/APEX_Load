package storage

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSaveHistoryBatchPersistsMultiRunRowsInSingleTransaction(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "batch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	if err := store.SaveHistoryBatch(nil); err != nil {
		t.Fatalf("empty batch failed: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	for _, id := range []string{"run-1", "run-2", "run-legacy"} {
		if err := store.SaveTest(&TestRecord{ID: id, Name: id, Status: "RUNNING", StartTime: now}); err != nil {
			t.Fatalf("SaveTest(%s): %v", id, err)
		}
	}

	if err := store.SaveHistoryBatch([]HistoryBatchItem{
		{
			TestID:    "run-1",
			Timestamp: now,
			Metrics: map[string]any{
				"timestamp":       now,
				"tps":             42.5,
				"avg_response_ms": 12.0,
			},
		},
		{
			TestID:    "run-2",
			Timestamp: now.Add(time.Second),
			Metrics: map[string]any{
				"timestamp":       now.Add(time.Second),
				"tps":             88.0,
				"avg_response_ms": 21.0,
			},
		},
		{
			TestID:    "run-1",
			Timestamp: now.Add(2 * time.Second),
			Metrics: map[string]any{
				"timestamp":       now.Add(2 * time.Second),
				"tps":             45.0,
				"avg_response_ms": 11.0,
			},
		},
		{
			TestID:    "run-legacy",
			Timestamp: now.Add(3 * time.Second),
			Metrics:   "legacy-scalar-fallback",
		},
	}); err != nil {
		t.Fatalf("SaveHistoryBatch failed: %v", err)
	}

	h1, err := store.GetHistory("run-1")
	if err != nil || len(h1) != 2 {
		t.Fatalf("GetHistory(run-1) = %d rows (%v), want 2", len(h1), err)
	}
	h2, err := store.GetHistory("run-2")
	if err != nil || len(h2) != 1 {
		t.Fatalf("GetHistory(run-2) = %d rows (%v), want 1", len(h2), err)
	}
	hLegacy, err := store.GetHistory("run-legacy")
	if err != nil || len(hLegacy) != 1 {
		t.Fatalf("GetHistory(run-legacy) = %d rows (%v), want 1", len(hLegacy), err)
	}
}
