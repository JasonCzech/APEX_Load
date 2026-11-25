package storage

import (
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTerminalSummaryWrittenOnceAtTerminalTransition(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "terminal-summary.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	exerciseTerminalSummaryWrittenOnce(t, store)
}

// storedTerminalSummary reads tests.terminal_summary_json as stored: ok is
// false for NULL.
func storedTerminalSummary(t *testing.T, store *SQLiteStore, id string) (string, bool) {
	t.Helper()
	var raw sql.NullString
	if err := store.db.QueryRow(`SELECT terminal_summary_json FROM tests WHERE id = ?`, id).Scan(&raw); err != nil {
		t.Fatalf("read terminal summary of %s: %v", id, err)
	}
	return raw.String, raw.Valid
}

// summaryWritingStatements runs write and returns the exec statements it
// sent that write terminal_summary_json on tests.
func summaryWritingStatements(t *testing.T, write func()) []string {
	t.Helper()
	var mu sync.Mutex
	var statements []string
	previous := SetQueryObserver(func(event QueryEvent) {
		if event.Operation != QueryOperationExec || !strings.Contains(event.Statement, "terminal_summary_json") {
			return
		}
		mu.Lock()
		statements = append(statements, event.Statement)
		mu.Unlock()
	})
	defer SetQueryObserver(previous)
	write()
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), statements...)
}

// exerciseTerminalSummaryWrittenOnce checks, for every write that can record
// a terminal status (WP5.3), that the summary is written by the statement
// that records the status, that the first terminal write's summary is kept
// by every later write of the finished run, and that a non-terminal write
// clears it.
func exerciseTerminalSummaryWrittenOnce(t *testing.T, store *SQLiteStore) {
	t.Helper()
	const leaseName, owner = "terminal-summary-lease", "terminal-summary-owner"
	acquired, generation, err := store.TryAcquireSchedulerLeaseWithGeneration(leaseName, owner, time.Time{}, time.Hour)
	if err != nil || !acquired {
		t.Fatalf("acquire lease: %v %v", acquired, err)
	}
	started := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	saveRunning := func(id string) {
		t.Helper()
		record := &TestRecord{ID: id, Name: id, Status: "RUNNING", ProjectID: DefaultProjectID, StartTime: started, Groups: []any{}, MaterializationKey: "key-" + id}
		if err := store.SaveTest(record); err != nil {
			t.Fatalf("SaveTest(%s): %v", id, err)
		}
		if _, valid := storedTerminalSummary(t, store, id); valid {
			t.Fatalf("running run %s has a terminal summary", id)
		}
	}
	const first, second = `{"schema_version":1,"sparkline":[{"tps":1}]}`, `{"schema_version":1,"sparkline":[{"tps":2}]}`
	ended := started.Add(time.Minute)
	writers := []struct {
		name  string
		write func(id, status, summary string) error
	}{
		{"UpdateTestStatusWithSummary", func(id, status, summary string) error {
			return store.UpdateTestStatusWithSummary(id, status, &ended, "", summary)
		}},
		{"UpdateTestStatusIfActiveWithSummary", func(id, status, summary string) error {
			_, err := store.UpdateTestStatusIfActiveWithSummary(id, status, &ended, "", summary)
			return err
		}},
		{"UpdateTestStatusIfActiveAndLeaseHeldWithSummary", func(id, status, summary string) error {
			result, err := store.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, status, &ended, "", summary, leaseName, owner)
			if err == nil && result == TestStatusTransitionFenced {
				t.Fatalf("%s: lease-held write was fenced", id)
			}
			return err
		}},
		{"UpdateTestStatusIfActiveAndMaterializationKeyWithSummary", func(id, status, summary string) error {
			result, err := store.UpdateTestStatusIfActiveAndMaterializationKeyWithSummary(id, "key-"+id, status, &ended, "", summary)
			if err == nil && result == TestStatusTransitionFenced {
				t.Fatalf("%s: keyed write was fenced", id)
			}
			return err
		}},
		{"UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary", func(id, status, summary string) error {
			result, err := store.UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary(id, "key-"+id, status, &ended, "", summary, leaseName, owner, generation)
			if err == nil && result == TestStatusTransitionFenced {
				t.Fatalf("%s: keyed lease-term write was fenced", id)
			}
			return err
		}},
		{"SaveTest", func(id, status, summary string) error {
			record, err := store.GetTest(id)
			if err != nil {
				return err
			}
			record.Status, record.EndTime, record.TerminalSummaryJSON = status, &ended, summary
			return store.SaveTest(record)
		}},
	}
	for index, writer := range writers {
		id := "terminal-summary-" + writer.name
		saveRunning(id)
		// The status write carries the summary: one statement writes both.
		statements := summaryWritingStatements(t, func() {
			if err := writer.write(id, "COMPLETE", first); err != nil {
				t.Fatalf("%s terminal write: %v", writer.name, err)
			}
		})
		if len(statements) != 1 || !strings.Contains(statements[0], "status") {
			t.Fatalf("%s wrote the summary in %d statements, want one that also records the status: %q", writer.name, len(statements), statements)
		}
		record, err := store.GetTest(id)
		if err != nil {
			t.Fatal(err)
		}
		if record.Status != "COMPLETE" || record.TerminalSummaryJSON != first {
			t.Fatalf("%s: stored %s with summary %q, want COMPLETE with %q", writer.name, record.Status, record.TerminalSummaryJSON, first)
		}
		// Every later write of the finished run keeps the first summary: the
		// same writer again, the other writers, a full-row save, and a write
		// that carries none.
		later := append([]struct {
			name  string
			write func(id, status, summary string) error
		}{writers[index]}, writers...)
		for _, again := range later {
			for _, summary := range []string{second, ""} {
				if err := again.write(id, "COMPLETE", summary); err != nil {
					t.Fatalf("%s then %s: %v", writer.name, again.name, err)
				}
				if got, _ := storedTerminalSummary(t, store, id); got != first {
					t.Fatalf("%s then %s (summary %q) replaced the summary with %q", writer.name, again.name, summary, got)
				}
			}
		}
		if err := store.UpdateTestStatus(id, "FAILED", &ended, "late failure"); err != nil {
			t.Fatal(err)
		}
		if got, _ := storedTerminalSummary(t, store, id); got != first {
			t.Fatalf("%s: a later terminal status replaced the summary with %q", writer.name, got)
		}
		// A run made non-terminal again has no summary until it finishes again.
		record, err = store.GetTest(id)
		if err != nil {
			t.Fatal(err)
		}
		record.Status, record.EndTime, record.TerminalSummaryJSON = "QUEUED", nil, first
		if err := store.SaveTest(record); err != nil {
			t.Fatal(err)
		}
		if got, valid := storedTerminalSummary(t, store, id); valid {
			t.Fatalf("%s: a non-terminal save kept the summary %q", writer.name, got)
		}
		if err := store.UpdateTestStatus(id, "COMPLETE", &ended, ""); err != nil {
			t.Fatal(err)
		}
		if got, valid := storedTerminalSummary(t, store, id); valid {
			t.Fatalf("%s: a terminal write without a summary stored %q", writer.name, got)
		}
		if err := writer.write(id, "COMPLETE", second); err != nil {
			t.Fatal(err)
		}
		if got, _ := storedTerminalSummary(t, store, id); got != second {
			t.Fatalf("%s: the first summary of an empty terminal row was not stored: %q", writer.name, got)
		}
	}

	// A provisional summary is replaced by the next terminal write that
	// carries one, through every writer, and that summary is then final.
	provisional := TerminalSummaryProvisionalPrefix + `,"schema_version":1}`
	for _, writer := range writers {
		id := "terminal-summary-provisional-" + writer.name
		saveRunning(id)
		if _, err := store.UpdateTestStatusIfActiveAndMaterializationKeyWithSummary(id, "key-"+id, "ABORTED", &ended, "", provisional); err != nil {
			t.Fatal(err)
		}
		if got, _ := storedTerminalSummary(t, store, id); got != provisional {
			t.Fatalf("%s: provisional summary stored as %q", writer.name, got)
		}
		if err := writer.write(id, "ABORTED", ""); err != nil {
			t.Fatal(err)
		}
		if got, _ := storedTerminalSummary(t, store, id); got != provisional {
			t.Fatalf("%s: a write without a summary replaced the provisional one with %q", writer.name, got)
		}
		if err := writer.write(id, "ABORTED", first); err != nil {
			t.Fatal(err)
		}
		if got, _ := storedTerminalSummary(t, store, id); got != first {
			t.Fatalf("%s did not replace the provisional summary: %q", writer.name, got)
		}
		if err := writer.write(id, "ABORTED", second); err != nil {
			t.Fatal(err)
		}
		if got, _ := storedTerminalSummary(t, store, id); got != first {
			t.Fatalf("%s replaced the final summary that followed a provisional one: %q", writer.name, got)
		}
	}

	// A full-row save never replaces a provisional summary that has metrics
	// with one that has none, and replaces it with one that has metrics.
	{
		id := "terminal-summary-provisional-metrics"
		saveRunning(id)
		withMetrics := TerminalSummaryProvisionalPrefix + `,"schema_version":1,"live_metrics":{"metrics":{"tps":3}}}`
		if _, err := store.UpdateTestStatusIfActiveWithSummary(id, "ABORTED", &ended, "", withMetrics); err != nil {
			t.Fatal(err)
		}
		saveFull := func(summary string) {
			t.Helper()
			record, err := store.GetTest(id)
			if err != nil {
				t.Fatal(err)
			}
			record.TerminalSummaryJSON = summary
			if err := store.SaveTest(record); err != nil {
				t.Fatal(err)
			}
		}
		saveFull(`{"schema_version":1}`)
		if got, _ := storedTerminalSummary(t, store, id); got != withMetrics {
			t.Fatalf("a full-row save without metrics replaced a provisional summary with metrics: %q", got)
		}
		final := `{"schema_version":1,"live_metrics":{"metrics":{"tps":4}}}`
		saveFull(final)
		if got, _ := storedTerminalSummary(t, store, id); got != final {
			t.Fatalf("a full-row save with metrics did not replace the provisional summary: %q", got)
		}
	}

	// A narrow status write that leaves the run active clears the column.
	id := "terminal-summary-stopping"
	saveRunning(id)
	if _, err := store.UpdateTestStatusIfActiveWithSummary(id, "STOPPING", nil, "", first); err != nil {
		t.Fatal(err)
	}
	if got, valid := storedTerminalSummary(t, store, id); valid {
		t.Fatalf("a non-terminal status write stored the summary %q", got)
	}
	// A create with a terminal status stores its summary.
	created := &TestRecord{ID: "terminal-summary-created", Name: "created", Status: "FAILED", ProjectID: DefaultProjectID, StartTime: started, EndTime: &ended, Groups: []any{}, TerminalSummaryJSON: first}
	if inserted, err := store.CreateTestIfAbsent(created); err != nil || !inserted {
		t.Fatalf("CreateTestIfAbsent: %v %v", inserted, err)
	}
	if got, _ := storedTerminalSummary(t, store, created.ID); got != first {
		t.Fatalf("a terminal create stored %q", got)
	}
}
