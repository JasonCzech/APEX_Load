package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readAllRunLatency pages through a run's latency rows page rows at a time,
// resuming each read at the previous page's last cursor.
func readAllRunLatency(t *testing.T, store *SQLiteStore, run string, page int) []RunLatencyRow {
	t.Helper()
	var out []RunLatencyRow
	var cursor RunLatencyCursor
	for reads := 0; ; reads++ {
		if reads > 1000 {
			t.Fatalf("%s: paging never ended", run)
		}
		rows, err := store.ListRunLatencyAfter(context.Background(), run, cursor, page)
		if err != nil {
			t.Fatalf("%s: %v", run, err)
		}
		out = append(out, rows...)
		if len(rows) < page {
			return out
		}
		cursor = rows[len(rows)-1].Cursor
	}
}

// runLatencySinceExercise is shared by the SQLite test and its PostgreSQL twin.
func runLatencySinceExercise(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	for _, id := range []string{"run", "other"} {
		if err := store.SaveTest(&TestRecord{ID: id, Name: id, ProjectID: DefaultProjectID, Status: "RUNNING", Groups: []any{}, StartTime: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	// Microsecond spacing: both dialects must order and bound identically.
	start := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	at := func(i int) time.Time { return start.Add(time.Duration(i) * 7 * time.Microsecond) }
	const rows = 12
	// Written in time order, as a controller writes them, with another run's
	// row in between; every fourth row has no latency and must be skipped.
	for i := 0; i < rows; i++ {
		metrics := map[string]any{"timestamp": at(i), "tps": float64(i)}
		if i%4 != 3 {
			metrics["latency"] = map[string]any{"targets": []map[string]any{{"name": "t", "endpoint": "e", "latency_ms": float64(i + 1), "last_success": true, "timestamp": at(i)}}}
		}
		if err := store.SaveHistory("run", at(i), metrics); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if err := store.SaveHistory("other", at(1), map[string]any{"timestamp": at(1), "latency": map[string]any{"targets": []map[string]any{{"name": "x"}}}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	all, err := store.ListRunLatencyAfter(ctx, "run", RunLatencyCursor{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 9 {
		t.Fatalf("read %d latency rows, want 9", len(all))
	}
	for i := range all {
		if all[i].LatencyJSON == "" {
			t.Fatalf("row %d has no latency document", i)
		}
		if all[i].Cursor.IsZero() {
			t.Fatalf("row %d has no cursor", i)
		}
		if i > 0 && !all[i].Timestamp.After(all[i-1].Timestamp) {
			t.Fatalf("rows out of order at %d: %s then %s", i, all[i-1].Timestamp, all[i].Timestamp)
		}
	}
	if !all[0].Timestamp.Equal(at(0)) || !all[8].Timestamp.Equal(at(10)) {
		t.Fatalf("timestamps lost precision: first %s last %s", all[0].Timestamp.Format(time.RFC3339Nano), all[8].Timestamp.Format(time.RFC3339Nano))
	}
	// A read resumes strictly after the row its cursor came from (all[3] is
	// at(4): at(3) carries no latency).
	after, err := store.ListRunLatencyAfter(ctx, "run", all[3].Cursor, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 5 || !after[0].Timestamp.Equal(at(5)) {
		t.Fatalf("rows after at(4): %d, first %v", len(after), after)
	}
	// The limit keeps the oldest rows of the range, so a caller can page.
	page, err := store.ListRunLatencyAfter(ctx, "run", RunLatencyCursor{}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 2 || !page[0].Timestamp.Equal(at(0)) || !page[1].Timestamp.Equal(at(1)) {
		t.Fatalf("limited page: %v", page)
	}
	if paged := readAllRunLatency(t, store, "run", 2); len(paged) != 9 || !paged[8].Timestamp.Equal(at(10)) {
		t.Fatalf("paged read returned %d rows", len(paged))
	}
	if none, err := store.ListRunLatencyAfter(ctx, "run", all[8].Cursor, 10); err != nil || len(none) != 0 {
		t.Fatalf("rows after the last: %v %v", none, err)
	}
	if none, err := store.ListRunLatencyAfter(ctx, "missing", RunLatencyCursor{}, 10); err != nil || len(none) != 0 {
		t.Fatalf("unknown run: %v %v", none, err)
	}
	for _, limit := range []int{0, -1, MaxRunLatencyPage + 1} {
		if _, err := store.ListRunLatencyAfter(ctx, "run", RunLatencyCursor{}, limit); err == nil {
			t.Fatalf("limit %d accepted", limit)
		}
	}
	if _, err := store.ListRunLatencyAfter(ctx, " ", RunLatencyCursor{}, 1); err == nil {
		t.Fatal("blank test id accepted")
	}
	if _, err := store.ListRunLatencyAfter(ctx, "run", RunLatencyCursor{Seq: -1}, 1); err == nil {
		t.Fatal("negative cursor accepted")
	}
	// Twelve rows are far below the retention cap: nothing is trimmed.
	if _, windowed, err := store.RunIntervalRowsRetainedFrom(ctx, "run"); err != nil || windowed {
		t.Fatalf("retention of a short run: %v %v", windowed, err)
	}
}

// runLatencySinceZoneExercise writes rows the way a controller does, with
// timestamps in its local zone, and pages through them with the returned
// cursors. SQLite stores and compares those timestamps as text, so the read
// must not depend on their text order.
func runLatencySinceZoneExercise(t *testing.T, store *SQLiteStore, run string, start time.Time, rows int) {
	t.Helper()
	ctx := context.Background()
	if err := store.SaveTest(&TestRecord{ID: run, Name: run, ProjectID: DefaultProjectID, Status: "RUNNING", Groups: []any{}, StartTime: time.Now()}); err != nil {
		t.Fatal(err)
	}
	at := func(i int) time.Time { return start.Add(time.Duration(i) * time.Second) }
	for i := 0; i < rows; i++ {
		// time.Now() stamps rows in the Local zone: so does this.
		stamp := at(i).In(time.Local)
		metrics := map[string]any{"timestamp": stamp, "latency": map[string]any{"targets": []map[string]any{{"name": "t", "endpoint": "e", "latency_ms": float64(i + 1), "last_success": true, "timestamp": stamp}}}}
		if err := store.SaveHistory(run, stamp, metrics); err != nil {
			t.Fatal(err)
		}
	}
	first, err := store.ListRunLatencyAfter(ctx, run, RunLatencyCursor{}, 4)
	if err != nil {
		t.Fatalf("%s: %v", run, err)
	}
	if len(first) != 4 || !first[0].Timestamp.Equal(at(0)) || !first[3].Timestamp.Equal(at(3)) {
		t.Fatalf("%s: first page %v", run, first)
	}
	// The live evaluator's delta read: everything after the last row read.
	delta, err := store.ListRunLatencyAfter(ctx, run, first[3].Cursor, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(delta) != rows-4 {
		t.Fatalf("%s: delta read returned %d rows (%v), want %d", run, len(delta), delta, rows-4)
	}
	for i, row := range delta {
		if !row.Timestamp.Equal(at(4 + i)) {
			t.Fatalf("%s: delta row %d is %s, want %s", run, i, row.Timestamp, at(4+i))
		}
	}
	after, err := store.ListRunLatencyAfter(ctx, run, delta[len(delta)-1].Cursor, 100)
	if err != nil || len(after) != 0 {
		t.Fatalf("%s: rows after the last: %v %v", run, after, err)
	}
	// One row at a time reads every row once, in time order.
	paged := readAllRunLatency(t, store, run, 1)
	if len(paged) != rows {
		t.Fatalf("%s: one-row pages read %d rows, want %d", run, len(paged), rows)
	}
	for i, row := range paged {
		if !row.Timestamp.Equal(at(i)) {
			t.Fatalf("%s: paged row %d is %s, want %s", run, i, row.Timestamp, at(i))
		}
	}
}

// runLatencyZoneCase is one controller zone the latency reader is run in.
type runLatencyZoneCase struct {
	name  string
	zone  *time.Location
	start time.Time
	rows  int
}

// runLatencyZoneCases are fixed offsets crossing local midnight, and a
// daylight-saving fall-back in America/Chicago (01:59:59 CDT is followed by
// 01:00:00 CST, which sorts below it as text).
func runLatencyZoneCases(t *testing.T) []runLatencyZoneCase {
	t.Helper()
	type zoneCase = runLatencyZoneCase
	var cases []zoneCase
	for _, zone := range []*time.Location{
		time.FixedZone("CST", -6*3600),
		time.FixedZone("CET", 3600),
		time.FixedZone("IST", 5*3600+1800),
		time.UTC,
	} {
		// Local wall time 23:59:55 onward: the rows cross midnight in the zone.
		cases = append(cases, zoneCase{name: zone.String(), zone: zone, start: time.Date(2026, 12, 5, 23, 59, 55, 0, zone), rows: 10})
	}
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Logf("America/Chicago unavailable, DST case skipped: %v", err)
		return cases
	}
	// 06:59:57Z-07:00:02Z: 01:59:57-01:59:59 CDT, then 01:00:00-01:00:02 CST.
	return append(cases, zoneCase{name: "chicago-fall-back", zone: chicago, start: time.Date(2026, 11, 1, 6, 59, 57, 0, time.UTC), rows: 6})
}

func TestListRunLatencySinceInNonUTCZones(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "latency-zones.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// A controller stamps rows with time.Now(), in the process's local zone,
	// so each case runs with that zone as Local. Not parallel: Local is global.
	saved := time.Local
	defer func() { time.Local = saved }()
	for _, c := range runLatencyZoneCases(t) {
		time.Local = c.zone
		runLatencySinceZoneExercise(t, store, "run-"+c.name, c.start, c.rows)
	}
}

func TestListRunLatencySince(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "latency.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	runLatencySinceExercise(t, store)
}

// runDeviceAfterExercise is shared by the SQLite test and its PostgreSQL twin:
// every interval row is returned, with or without a device summary, in time
// order, and a read resumed at a cursor returns only later rows.
func runDeviceAfterExercise(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	for _, id := range []string{"device-run", "device-other"} {
		if err := store.SaveTest(&TestRecord{ID: id, Name: id, ProjectID: DefaultProjectID, Status: "RUNNING", Groups: []any{}, StartTime: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	at := func(i int) time.Time { return start.Add(time.Duration(i) * time.Second) }
	for i := 0; i < 6; i++ {
		metrics := map[string]any{"timestamp": at(i), "tps": float64(i)}
		if i%2 == 0 {
			metrics["device"] = map[string]any{"devices": map[string]any{"pixel-7": map[string]any{"device_label": "pixel-7", "sample_count": 1, "crash_watch": true, "app_crashes": i / 4}}}
		}
		if err := store.SaveHistory("device-run", at(i), metrics); err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			if err := store.SaveHistory("device-other", at(i), map[string]any{"timestamp": at(i)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	all, err := store.ListRunDeviceAfter(ctx, "device-run", RunLatencyCursor{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 6 {
		t.Fatalf("read %d device rows, want every interval row (6)", len(all))
	}
	for i, row := range all {
		if (row.DeviceJSON != "") != (i%2 == 0) {
			t.Fatalf("row %d device document %q", i, row.DeviceJSON)
		}
		if !row.Timestamp.Equal(at(i)) || row.Cursor.IsZero() {
			t.Fatalf("row %d: %+v", i, row)
		}
	}
	if !strings.Contains(all[4].DeviceJSON, `"app_crashes":1`) || !strings.Contains(all[4].DeviceJSON, `"crash_watch":true`) {
		t.Fatalf("device document lost the crash counts: %s", all[4].DeviceJSON)
	}
	after, err := store.ListRunDeviceAfter(ctx, "device-run", all[2].Cursor, 100)
	if err != nil || len(after) != 3 || !after[0].Timestamp.Equal(at(3)) {
		t.Fatalf("resumed read: %+v %v", after, err)
	}
	page, err := store.ListRunDeviceAfter(ctx, "device-run", RunLatencyCursor{}, 2)
	if err != nil || len(page) != 2 {
		t.Fatalf("page: %+v %v", page, err)
	}
	for _, limit := range []int{0, MaxRunLatencyPage + 1} {
		if _, err := store.ListRunDeviceAfter(ctx, "device-run", RunLatencyCursor{}, limit); err == nil {
			t.Fatalf("limit %d accepted", limit)
		}
	}
	if _, err := store.ListRunDeviceAfter(ctx, " ", RunLatencyCursor{}, 1); err == nil {
		t.Fatal("blank run accepted")
	}
	// The latency reader still skips rows without a latency document.
	if rows, err := store.ListRunLatencyAfter(ctx, "device-run", RunLatencyCursor{}, 100); err != nil || len(rows) != 0 {
		t.Fatalf("latency rows of a run without probes: %d %v", len(rows), err)
	}
}

func TestListRunDeviceAfter(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "device.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	runDeviceAfterExercise(t, store)
}
