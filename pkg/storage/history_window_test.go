package storage

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// historyWindowRows is a run that holds a whole trim interval more than the
// store keeps, as it does just before the paced trim fires.
const historyWindowRows = maxPersistedTestHistoryPoints + historyTrimInterval - 1

// seedNativeEvidenceRows inserts interval rows carrying native evidence at the
// given second offsets, without going through SaveHistory (so no trim runs).
func seedNativeEvidenceRows(t *testing.T, store *SQLiteStore, testID string, offsets []int) {
	t.Helper()
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, offset := range offsets {
		evidence, err := json.Marshal(&NativeIntervalEvidence{Version: 2, WindowSeconds: 1, Dimensions: map[string]map[string]NativeIntervalMetric{"transaction": {"Purchase": {Count: int64(offset + 1)}}}})
		if err != nil {
			t.Fatal(err)
		}
		at := historyTrimTestStart.Add(time.Duration(offset) * time.Second)
		if _, err := tx.Exec(`INSERT INTO test_interval_summaries (test_id, schema_version, timestamp, native_evidence_json) VALUES (?, ?, ?, ?)`, testID, intervalSummarySchemaVersionV1, at, string(evidence)); err != nil {
			t.Fatalf("seed native evidence row at %d: %v", offset, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func offsetsFrom(start, count int) []int {
	offsets := make([]int, 0, count)
	for offset := start; offset < start+count; offset++ {
		offsets = append(offsets, offset)
	}
	return offsets
}

// checkHistoryReadersSeeTheRetainedWindow drives SaveHistory until a run holds
// 3,659 rows that the paced trim has not yet cut back, adds a second row at
// the timestamp that is its 3,600th-newest, and requires every unbounded
// reader to return exactly the rows at or after that cutoff: 3,599 newer rows
// and both rows at the cutoff. A run below the limit is read whole and is not
// reported as trimmed.
func checkHistoryReadersSeeTheRetainedWindow(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	wantRows := maxPersistedTestHistoryPoints + 1

	saveHistoryTrimTestRun(t, store, "window-native")
	// Trims run on inserts 1, 61, ..., 3601; inserts 3602-3660 add 59 rows on
	// top of the 3,600 that trim kept (offsets 2..3660).
	lastOffset := maxPersistedTestHistoryPoints + historyTrimInterval
	for offset := 1; offset <= lastOffset; offset++ {
		at := historyTrimTestStart.Add(time.Duration(offset) * time.Second)
		evidence := &NativeIntervalEvidence{Version: 2, WindowSeconds: 1, Dimensions: map[string]map[string]NativeIntervalMetric{"transaction": {"Purchase": {Count: int64(offset)}}}}
		if err := store.SaveHistory("window-native", at, map[string]any{"timestamp": at, "native_evidence": evidence}); err != nil {
			t.Fatalf("save %d: %v", offset, err)
		}
	}
	if got := historyRowCount(t, store, "test_interval_summaries", "window-native"); got != historyWindowRows {
		t.Fatalf("the run holds %d rows, want %d untrimmed", got, historyWindowRows)
	}
	cutoffOffset := lastOffset - maxPersistedTestHistoryPoints + 1
	cutoffAt := historyTrimTestStart.Add(time.Duration(cutoffOffset) * time.Second)
	if _, err := store.db.Exec(`INSERT INTO test_interval_summaries SELECT * FROM test_interval_summaries WHERE test_id = ? AND timestamp = ?`, "window-native", cutoffAt); err != nil {
		t.Fatalf("add a row that ties the cutoff: %v", err)
	}
	if got := historyRowsBefore(t, store, "test_interval_summaries", "window-native", cutoffOffset); got != historyWindowRows-maxPersistedTestHistoryPoints {
		t.Fatalf("the run holds %d rows older than the cutoff, want %d", got, historyWindowRows-maxPersistedTestHistoryPoints)
	}
	var read []time.Time
	if err := store.ForEachNativeIntervalEvidence(ctx, "window-native", func(at time.Time, evidence *NativeIntervalEvidence) error {
		if evidence == nil {
			t.Fatalf("row at %s has no evidence", at)
		}
		read = append(read, at.UTC())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(read) != wantRows {
		t.Fatalf("ForEachNativeIntervalEvidence read %d rows, want %d (the retained window plus the cutoff tie)", len(read), wantRows)
	}
	if !read[0].Equal(cutoffAt) || !read[1].Equal(cutoffAt) || read[2].Equal(cutoffAt) {
		t.Fatalf("window starts %s, %s, %s; want two rows at the cutoff %s", read[0], read[1], read[2], cutoffAt)
	}
	if last := historyTrimTestStart.Add(time.Duration(lastOffset) * time.Second); !read[len(read)-1].Equal(last) {
		t.Fatalf("window ends at %s, want %s", read[len(read)-1], last)
	}
	if trimmed, err := store.NativeIntervalEvidenceTrimmed(ctx, "window-native"); err != nil || !trimmed {
		t.Fatalf("a run at the cap reports trimmed=%v err=%v", trimmed, err)
	}
	typed, err := store.GetHistory("window-native")
	if err != nil {
		t.Fatal(err)
	}
	if len(typed) != wantRows {
		t.Fatalf("GetHistory read %d typed rows, want %d", len(typed), wantRows)
	}
	if over, err := store.GetHistoryLimit("window-native", historyWindowRows+10); err != nil || len(over) != wantRows {
		t.Fatalf("GetHistoryLimit above the store limit read %d rows (%v), want %d", len(over), err, wantRows)
	}

	// Legacy rows, inserted directly: offsets 0..3658, the 3,600th newest
	// being 59, plus a second row at 59.
	saveHistoryTrimTestRun(t, store, "window-legacy")
	seedHistoryRows(t, store, "test_history", "window-legacy", 0, historyWindowRows)
	seedHistoryRows(t, store, "test_history", "window-legacy", historyWindowRows-maxPersistedTestHistoryPoints, 1)
	legacy, err := store.GetHistory("window-legacy")
	if err != nil {
		t.Fatal(err)
	}
	if len(legacy) != wantRows {
		t.Fatalf("GetHistory read %d legacy rows, want %d", len(legacy), wantRows)
	}

	saveHistoryTrimTestRun(t, store, "window-short")
	seedNativeEvidenceRows(t, store, "window-short", offsetsFrom(0, maxPersistedTestHistoryPoints-1))
	count := 0
	if err := store.ForEachNativeIntervalEvidence(ctx, "window-short", func(time.Time, *NativeIntervalEvidence) error {
		count++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if count != maxPersistedTestHistoryPoints-1 {
		t.Fatalf("a run below the cap read %d rows, want all %d", count, maxPersistedTestHistoryPoints-1)
	}
	if trimmed, err := store.NativeIntervalEvidenceTrimmed(ctx, "window-short"); err != nil || trimmed {
		t.Fatalf("a run below the cap reports trimmed=%v err=%v", trimmed, err)
	}
}

func TestHistoryReadersSeeTheRetainedWindow(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	checkHistoryReadersSeeTheRetainedWindow(t, store)
}

func sqliteExplainDetails(t *testing.T, store *SQLiteStore, query string, args ...any) []string {
	t.Helper()
	rows, err := store.db.Query(`EXPLAIN QUERY PLAN `+query, args...)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return details
}

// The cutoff lookup and the windowed evidence page both read
// idx_test_interval_summaries_test_time in order, without a scan or a sort.
func TestHistoryWindowReadsUseRunTimeIndex(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const index = "idx_test_interval_summaries_test_time"
	at := historyTrimTestStart
	plans := map[string][]string{
		"cutoff":           sqliteExplainDetails(t, store, persistedHistoryCutoffQueries["test_interval_summaries"], "run", maxPersistedTestHistoryPoints-1),
		"windowed page":    sqliteExplainDetails(t, store, nativeEvidencePageQuery(true, false), "run", at, nativeEvidencePageSize, 0),
		"windowed resumed": sqliteExplainDetails(t, store, nativeEvidencePageQuery(true, true), "run", at, at, nativeEvidencePageSize, 0),
	}
	for name, details := range plans {
		t.Logf("%s plan: %q", name, details)
		uses := 0
		for _, detail := range details {
			if strings.HasPrefix(detail, "SCAN test_interval_summaries") || strings.Contains(detail, "TEMP B-TREE") {
				t.Fatalf("%s scans or sorts: %q", name, details)
			}
			if strings.Contains(detail, "INDEX "+index+" ") {
				uses++
			}
		}
		if uses != 1 {
			t.Fatalf("%s uses %s %d times, want 1: %q", name, index, uses, details)
		}
	}
}
