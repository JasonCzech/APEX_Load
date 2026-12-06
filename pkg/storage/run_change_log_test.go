package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

func openRunChangeLogSQLiteStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "run-change-log.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// runChangesSince reads every log row past after and the head, checking the
// log is dense: each revision past after appears, in order.
func runChangesSince(t *testing.T, s *SQLiteStore, after int64) ([]RunChange, RunChangeHead) {
	t.Helper()
	head, err := s.GetRunChangeHead()
	if err != nil {
		t.Fatal(err)
	}
	changes, err := s.ListRunChangesAfter(after, 100000)
	if err != nil {
		t.Fatal(err)
	}
	next := after + 1
	for _, change := range changes {
		switch change.Revision {
		case next:
			next++
		case next - 1:
		default:
			t.Fatalf("log is not dense past %d: revision %d after %d (%+v)", after, change.Revision, next-1, changes)
		}
	}
	if next-1 != head.Revision {
		t.Fatalf("log past %d ends at revision %d, head is %d", after, next-1, head.Revision)
	}
	return changes, head
}

func describeRunChanges(changes []RunChange) []string {
	out := make([]string, len(changes))
	for i, change := range changes {
		op := "upsert"
		if change.Deleted {
			op = "delete"
		}
		out[i] = change.TestID + ":" + op
	}
	return out
}

func TestRunChangeLogRecordsStateChangesNotCheckpoints(t *testing.T) {
	exerciseRunChangeLogRecordsStateChangesNotCheckpoints(t, openRunChangeLogSQLiteStore(t))
}

func exerciseRunChangeLogRecordsStateChangesNotCheckpoints(t *testing.T, s *SQLiteStore) {
	start, err := s.GetRunChangeHead()
	if err != nil {
		t.Fatal(err)
	}
	expect := func(step string, after int64, want ...string) int64 {
		t.Helper()
		changes, head := runChangesSince(t, s, after)
		if got := describeRunChanges(changes); !slices.Equal(got, want) {
			t.Fatalf("%s: logged %v, want %v", step, got, want)
		}
		return head.Revision
	}
	began := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	record := &TestRecord{ID: "change-run", Name: "Run", Status: "RUNNING", ProjectID: DefaultProjectID, StartTime: began,
		TotalVUsers: 1, Duration: int64(time.Minute), Groups: []any{}, InitialProvenance: map[string]any{"run_incarnation": "change-run"}}
	if err := s.SaveTest(record); err != nil {
		t.Fatal(err)
	}
	cursor := expect("create", start.Revision, "change-run:upsert")

	// Per-batch telemetry checkpoints are not run changes.
	for revision := int64(1); revision <= 3; revision++ {
		if ok, err := s.SaveTelemetryCheckpoint(TelemetryCheckpointWrite{ID: record.ID, ProjectID: DefaultProjectID, StartTime: began,
			RunIncarnation: "change-run", Revision: revision, Payload: fmt.Sprintf(`{"version":1,"n":%d}`, revision)}); err != nil || !ok {
			t.Fatalf("SaveTelemetryCheckpoint(%d) = %v, %v", revision, ok, err)
		}
	}
	cursor = expect("checkpoints", cursor)

	// Lock-only no-op updates and an unchanged full save are not either.
	stored, err := s.GetTest(record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveTest(stored); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`UPDATE tests SET project_id = project_id WHERE id = ?`,
		`UPDATE tests SET id = id WHERE id = ?`,
		`UPDATE tests SET status = status WHERE id = ?`,
	} {
		if _, err := s.db.Exec(statement, record.ID); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	cursor = expect("no-op writes", cursor)

	// Status changes and the WP5.3 terminal summary are.
	ended := time.Now().UTC()
	if err := s.UpdateTestStatus(record.ID, "COMPLETE", &ended, ""); err != nil {
		t.Fatal(err)
	}
	cursor = expect("finish", cursor, "change-run:upsert")
	stored, err = s.GetTest(record.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored.TerminalSummaryJSON = `{"schema_version":1}`
	if err := s.SaveTest(stored); err != nil {
		t.Fatal(err)
	}
	cursor = expect("terminal summary", cursor, "change-run:upsert")

	if err := s.DeleteTest(record.ID); err != nil {
		t.Fatal(err)
	}
	expect("delete", cursor, "change-run:delete")
}

// TestRunChangeTrackedColumnsCoverTests: every tests column at head is
// classified run-change tracked or ignored, and the baseline's tests columns
// are exactly its frozen classification. The run change triggers are sealed
// baseline text built from baselineRunChangeTrackedColumns (audit M4), so a
// tests column a migration adds cannot be tracked yet: tracking it needs
// migration-declared trigger support (deferred, AGENTS.md "Schema Changes").
// Until then the migration lists it in runChangeIgnoredColumns, and a writer
// whose change of it a follower must see also sets a tracked column of the
// row in the same UPDATE (status, end_time, ...), so the run is logged.
func TestRunChangeTrackedColumnsCoverTests(t *testing.T) {
	s := openRunChangeLogSQLiteStore(t)
	catalog, err := s.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var columns []string
	for _, column := range catalog.Table("tests").Columns {
		columns = append(columns, column.Name)
	}
	classified := append(append([]string(nil), runChangeTrackedColumns...), runChangeIgnoredColumns...)
	classified = append(classified, placementRunChangeTrackedColumns...)
	sort.Strings(columns)
	sort.Strings(classified)
	if !slices.Equal(columns, classified) {
		t.Fatalf("tests columns %v\nclassified %v\na tests column a migration adds goes in runChangeIgnoredColumns or placementRunChangeTrackedColumns", columns, classified)
	}
	if !slices.Equal(runChangeTrackedColumns, baselineRunChangeTrackedColumns[:]) {
		t.Fatalf("runChangeTrackedColumns %v differs from the sealed baseline's %v: the run change triggers track only the baseline's columns, "+
			"so tracking a new column needs migration-declared trigger support (deferred, AGENTS.md \"Schema Changes\"); "+
			"meanwhile list it in runChangeIgnoredColumns and have its writers also set a tracked column", runChangeTrackedColumns, baselineRunChangeTrackedColumns)
	}
	frozen := append(append([]string(nil), baselineRunChangeTrackedColumns[:]...), baselineRunChangeIgnoredColumns[:]...)
	sort.Strings(frozen)
	if built := baselineTableColumnNames(t, "tests"); !slices.Equal(built, frozen) {
		t.Fatalf("the baseline's tests columns %v are not its frozen run-change classification %v", built, frozen)
	}
	if !slices.Contains(runChangeTrackedColumns, "terminal_summary_json") {
		t.Fatal("terminal_summary_json (WP5.3) must be tracked")
	}
}

func TestPruneRunChangeLogAdvancesPrunedThrough(t *testing.T) {
	exercisePruneRunChangeLogAdvancesPrunedThrough(t, openRunChangeLogSQLiteStore(t))
}

func exercisePruneRunChangeLogAdvancesPrunedThrough(t *testing.T, s *SQLiteStore) {
	now := time.Now().UTC().Truncate(time.Second)
	initial, err := s.GetRunChangeHead()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("prune-run-%d", i)
		if err := s.SaveTest(&TestRecord{ID: id, Name: id, Status: "QUEUED", ProjectID: DefaultProjectID, StartTime: now, Groups: []any{}}); err != nil {
			t.Fatal(err)
		}
	}
	changes, head := runChangesSince(t, s, initial.Revision)
	if len(changes) != 5 {
		t.Fatalf("logged %d changes, want 5", len(changes))
	}
	// The three oldest entries are two days old.
	old := now.Add(-48 * time.Hour)
	var oldArg any = old
	if s.db.dialect != storeDialectPostgres {
		oldArg = old.Format("2006-01-02 15:04:05")
	}
	if _, err := s.db.Exec(`UPDATE run_change_log SET changed_at = ? WHERE revision <= ?`, oldArg, changes[2].Revision); err != nil {
		t.Fatal(err)
	}
	deleted, err := s.PruneRunChangeLog(now.Add(-24*time.Hour), 2)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 3 {
		t.Fatalf("pruned %d rows, want 3", deleted)
	}
	after, err := s.GetRunChangeHead()
	if err != nil {
		t.Fatal(err)
	}
	if after.PrunedThrough != changes[2].Revision || after.Revision != head.Revision {
		t.Fatalf("head after prune = %+v, want pruned through %d at revision %d", after, changes[2].Revision, head.Revision)
	}
	left, err := s.ListRunChangesAfter(0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if got := describeRunChanges(left); !slices.Equal(got, []string{"prune-run-3:upsert", "prune-run-4:upsert"}) {
		t.Fatalf("left after prune: %v", got)
	}
	if deleted, err := s.PruneRunChangeLog(now.Add(-24*time.Hour), 2); err != nil || deleted != 0 {
		t.Fatalf("second prune = %d, %v; want nothing", deleted, err)
	}
}

func TestGetTestsByIDsReadsInChunks(t *testing.T) {
	s := openRunChangeLogSQLiteStore(t)
	now := time.Now().UTC()
	ids := []string{"missing-run"}
	for i := 0; i < RunChangeLogFetchBatch+3; i++ {
		id := fmt.Sprintf("chunk-run-%04d", i)
		ids = append(ids, id)
		if err := s.SaveTest(&TestRecord{ID: id, Name: id, Status: "COMPLETE", ProjectID: DefaultProjectID, StartTime: now, Groups: []any{}}); err != nil {
			t.Fatal(err)
		}
	}
	queries := 0
	previous := SetQueryObserver(func(event QueryEvent) {
		if event.Operation == QueryOperationQuery && strings.Contains(event.Statement, "FROM tests WHERE id IN") {
			queries++
		}
	})
	records, err := s.GetTestsByIDs(ids)
	SetQueryObserver(previous)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != RunChangeLogFetchBatch+3 {
		t.Fatalf("read %d runs, want %d", len(records), RunChangeLogFetchBatch+3)
	}
	if queries != 2 {
		t.Fatalf("read %d ids in %d statements, want 2", len(ids), queries)
	}
}
