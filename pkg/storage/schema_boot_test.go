package storage

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// bootStatementCapture records every statement the store reports to the query
// observer while it is installed.
type bootStatementCapture struct {
	mu     sync.Mutex
	events []QueryEvent
}

func captureBootStatements(t *testing.T, open func()) []QueryEvent {
	t.Helper()
	capture := &bootStatementCapture{}
	previous := SetQueryObserver(func(event QueryEvent) {
		capture.mu.Lock()
		capture.events = append(capture.events, event)
		capture.mu.Unlock()
	})
	defer SetQueryObserver(previous)
	open()
	capture.mu.Lock()
	defer capture.mu.Unlock()
	return append([]QueryEvent(nil), capture.events...)
}

type bootStatementSummary struct {
	statements int // exec, query and query_row
	control    int // begin, commit and rollback
	ddl        []string
	failed     []QueryEvent
}

// isBootDDLStatement reports DDL, including the guarded PL/pgSQL DO blocks
// (foreign-key add blocks, insert_seq, the trigger-function search_path pins)
// and TimescaleDB's CREATE EXTENSION and create_hypertable: init() issues each
// only when the catalog says it has work to do. The restart tests run without
// TimescaleDB, so its gate (timescaleSetupCurrent) is covered only by
// TestTimescaleSetupNeeded, not by these tests.
func isBootDDLStatement(statement string) bool {
	upper := strings.ToUpper(strings.TrimSpace(statement))
	return strings.HasPrefix(upper, "ALTER") || strings.HasPrefix(upper, "CREATE") || strings.HasPrefix(upper, "DROP") ||
		strings.HasPrefix(upper, "DO ") || strings.HasPrefix(upper, "DO$") || strings.HasPrefix(upper, "SELECT CREATE_HYPERTABLE") ||
		strings.Contains(upper, "VALIDATE CONSTRAINT")
}

func summarizeBootStatements(events []QueryEvent) bootStatementSummary {
	var summary bootStatementSummary
	for _, event := range events {
		switch event.Operation {
		case QueryOperationBegin, QueryOperationCommit, QueryOperationRollback:
			summary.control++
		default:
			summary.statements++
		}
		if isBootDDLStatement(event.Statement) {
			summary.ddl = append(summary.ddl, slowQueryStatementPreview(event.Statement))
		}
		if event.ErrorClass != "" {
			summary.failed = append(summary.failed, event)
		}
	}
	return summary
}

// upToDateRestartStatementBudget bounds the statements (exec, query and
// query_row; transaction control is counted separately) that reopening a
// database at the fresh baseline may issue: no DDL, only the checks a start
// at the baseline makes (the ledger and fingerprint, the table and object
// inventory, drift, and on PostgreSQL the schema selection, the trigger
// functions and the login's privileges). Measured on the fresh baseline
// (2026-11-22): 29 statements on SQLite and 46 on PostgreSQL (the
// initialization session's timeout reset, advisory lock and lock_timeout,
// the search_path and schema checks, the trigger-function and privilege
// checks, and the one-statement insert_seq drift check). The budgets leave
// room above those counts; a test log line prints the measured count. The
// PostgreSQL headroom is small: a new check at the baseline start should fold
// into an existing statement, or raise the budget on purpose. WP5.4 raised it
// to 53 on purpose: its run change trigger function and trigger add to the
// per-routine checks (50 measured 2026-11-24).
var upToDateRestartStatementBudget = map[string]int{"SQLite": 45, "PostgreSQL": 53}

func assertQuietRestart(t *testing.T, dialect string, events []QueryEvent) {
	t.Helper()
	summary := summarizeBootStatements(events)
	t.Logf("%s up-to-date restart: %d statements, %d transaction-control operations", dialect, summary.statements, summary.control)
	if len(summary.ddl) != 0 {
		t.Errorf("%s up-to-date restart issued %d DDL statements:\n%s", dialect, len(summary.ddl), strings.Join(summary.ddl, "\n"))
	}
	for _, event := range summary.failed {
		t.Errorf("%s up-to-date restart swallowed a %s error from %s", dialect, event.ErrorClass, slowQueryStatementPreview(event.Statement))
	}
	if budget := upToDateRestartStatementBudget[dialect]; summary.statements >= budget {
		var listing []string
		for _, event := range events {
			listing = append(listing, string(event.Operation)+": "+slowQueryStatementPreview(event.Statement))
		}
		t.Errorf("%s up-to-date restart issued %d statements, want fewer than %d:\n%s", dialect, summary.statements, budget, strings.Join(listing, "\n"))
	}
}

func reopenSQLiteStoreObserved(t *testing.T, path string) []QueryEvent {
	t.Helper()
	var store *SQLiteStore
	events := captureBootStatements(t, func() {
		var err error
		store, err = NewSQLiteStore(path)
		if err != nil {
			t.Fatalf("reopen SQLite store: %v", err)
		}
	})
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	return events
}

// TestUpToDateRestartIssuesNoDDL is the Phase 1 exit test on SQLite: reopening
// a database this build already initialized issues no DDL, swallows no error
// and stays inside the statement budget.
func TestUpToDateRestartIssuesNoDDL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quiet-restart.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	assertQuietRestart(t, "SQLite", reopenSQLiteStoreObserved(t, path))
}

func TestTimescaleSetupNeeded(t *testing.T) {
	configured := []timescaleHypertable{{table: "a", timeColumn: "t"}, {table: "b", timeColumn: "t"}}
	for _, tc := range []struct {
		name        string
		installed   bool
		hypertables map[string]bool
		want        bool
	}{
		{name: "extension missing", installed: false, hypertables: map[string]bool{"a": true, "b": true}, want: true},
		{name: "nothing converted", installed: true, hypertables: map[string]bool{}, want: true},
		{name: "one table missing", installed: true, hypertables: map[string]bool{"a": true}, want: true},
		{name: "all converted", installed: true, hypertables: map[string]bool{"a": true, "b": true}, want: false},
		{name: "extra hypertables", installed: true, hypertables: map[string]bool{"a": true, "b": true, "c": true}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := timescaleSetupNeeded(tc.installed, tc.hypertables, configured); got != tc.want {
				t.Fatalf("timescaleSetupNeeded = %t, want %t", got, tc.want)
			}
		})
	}
	if !timescaleSetupNeeded(true, map[string]bool{}, timescaleHypertables) {
		t.Fatal("the configured hypertables need setup on a database with none")
	}
}

func TestDatabaseInitTimeoutFromEnv(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{raw: "", want: 0},
		{raw: "  ", want: 0},
		{raw: "90s", want: 90 * time.Second},
		{raw: "15m", want: 15 * time.Minute},
		{raw: "600", wantErr: true},
		{raw: "0s", wantErr: true},
		{raw: "-1m", wantErr: true},
		{raw: "soon", wantErr: true},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			t.Setenv(databaseInitTimeoutEnv, tc.raw)
			got, err := databaseInitTimeoutFromEnv()
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("databaseInitTimeoutFromEnv(%q) = %v, %v", tc.raw, got, err)
			}
			config := StoreConfigFromEnv()
			if (config.Connections.envErr != nil) != tc.wantErr || config.Connections.InitializationTimeout != tc.want {
				t.Fatalf("StoreConfigFromEnv with %q: timeout %v, env error %v", tc.raw, config.Connections.InitializationTimeout, config.Connections.envErr)
			}
		})
	}
}
