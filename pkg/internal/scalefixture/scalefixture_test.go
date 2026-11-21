package scalefixture

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// openBareSchema creates the fixture's tables with exactly the columns the
// table specs list, so the fixture is tested here without the storage
// package. ids are primary keys and ref keys unique, so a collision fails the
// insert.
func openBareSchema(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	for _, spec := range []table{projectsTable, scriptsTable, scenariosTable, scenarioScriptsTable, testsTable, intervalsTable, auditEventsTable} {
		columns := make([]string, len(spec.columns))
		for i, column := range spec.columns {
			switch column {
			case "id":
				columns[i] = column + " PRIMARY KEY"
			case "ref_key":
				columns[i] = column + " UNIQUE"
			default:
				columns[i] = column
			}
		}
		if _, err := db.Exec(`CREATE TABLE ` + spec.name + ` (` + strings.Join(columns, ", ") + `)`); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func seedBare(t *testing.T) (*Fixture, *sql.DB) {
	t.Helper()
	db := openBareSchema(t)
	f, err := Seed(context.Background(), db, SQLite, Small)
	if err != nil {
		t.Fatal(err)
	}
	return f, db
}

func countRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// digest hashes every row of every table in insertion order.
func digest(t *testing.T, db *sql.DB) string {
	t.Helper()
	hash := sha256.New()
	for _, name := range Tables() {
		rows, err := db.Query(`SELECT * FROM ` + name + ` ORDER BY rowid`)
		if err != nil {
			t.Fatal(err)
		}
		columns, _ := rows.Columns()
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		for rows.Next() {
			if err := rows.Scan(pointers...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(hash, "%s%v\n", name, values)
		}
		rows.Close()
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func TestSeedWritesTheSizeItNames(t *testing.T) {
	f, db := seedBare(t)
	for _, name := range Tables() {
		if got := countRows(t, db, `SELECT COUNT(*) FROM `+name); got != f.RowCounts[name] || got == 0 {
			t.Errorf("%s holds %d rows, RowCounts says %d", name, got, f.RowCounts[name])
		}
	}
	for name, want := range map[string]int{"projects": Small.Projects, "scripts": Small.Scripts, "scenarios": Small.Scenarios, "tests": Small.Runs, "audit_events": Small.AuditEvents} {
		if f.RowCounts[name] != want {
			t.Errorf("%s: wrote %d, size wants %d", name, f.RowCounts[name], want)
		}
	}
	long := countRows(t, db, `SELECT COUNT(*) FROM (SELECT test_id FROM test_interval_summaries GROUP BY test_id HAVING COUNT(*) = ?)`, Small.LongRunIntervals)
	if long != Small.LongRuns {
		t.Errorf("%d long runs, want %d", long, Small.LongRuns)
	}
	if missing := countRows(t, db, `SELECT COUNT(*) FROM test_interval_summaries WHERE transactions_json IS NULL`); missing != 0 {
		t.Errorf("%d interval rows carry no transactions_json; every tick sends one", missing)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM tests WHERE status = 'RUNNING' AND id = ?`, f.Running.ID); n != 1 || f.Running.Intervals != Small.LongRunIntervals {
		t.Errorf("running run %+v not seeded as RUNNING with the full window", f.Running)
	}
	// State columns the transitions set.
	for status, column := range map[string]string{"PENDING": "pending_since", "QUEUED": "pending_since", "PAUSED": "paused_at"} {
		total := countRows(t, db, `SELECT COUNT(*) FROM tests WHERE status = ?`, status)
		set := countRows(t, db, `SELECT COUNT(*) FROM tests WHERE status = ? AND `+column+` IS NOT NULL`, status)
		if total == 0 || set != total {
			t.Errorf("%s runs: %d of %d have %s", status, set, total, column)
		}
	}
	if len(f.SampleRuns) == 0 || f.LargestProject.Runs <= Small.RunsPerProject() {
		t.Errorf("samples %d, largest project %d runs", len(f.SampleRuns), f.LargestProject.Runs)
	}
}

func TestSeedIsDeterministic(t *testing.T) {
	_, first := seedBare(t)
	_, second := seedBare(t)
	if a, b := digest(t, first), digest(t, second); a != b {
		t.Fatalf("two seeds of the same size differ: %s vs %s", a, b)
	}
}

func TestVictimsAreUniqueAndUncounted(t *testing.T) {
	f, db := seedBare(t)
	ctx := context.Background()
	before := map[string]int{}
	for k, v := range f.RowCounts {
		before[k] = v
	}
	for range 2 {
		if _, err := f.InsertVictimProject(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := f.InsertVictimRun(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := f.InsertVictimScript(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := f.InsertExpiredAuditEvents(ctx, 50); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range before {
		if f.RowCounts[k] != v {
			t.Errorf("victims changed RowCounts[%s] from %d to %d", k, v, f.RowCounts[k])
		}
	}
	if got, want := countRows(t, db, `SELECT COUNT(*) FROM tests`), Small.Runs+2*(Small.RunsPerProject()+1); got != want {
		t.Errorf("tests holds %d rows after victims, want %d", got, want)
	}
	cutoff, err := f.InsertExpiredAuditEvents(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM audit_events WHERE created_at < ?`, cutoff); n != 110 {
		t.Errorf("%d events before the retention cutoff, want only the 110 victims", n)
	}
}

func TestTicksMoveForward(t *testing.T) {
	f, db := seedBare(t)
	previous := f.Running.LastIntervalAt
	for range 3 {
		at, metrics := f.NextTick()
		if !at.After(previous) || metrics["timestamp"] != at {
			t.Fatalf("tick at %s after %s", at, previous)
		}
		previous = at
	}
	if err := f.InsertRunningIntervals(context.Background(), 5); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM test_interval_summaries WHERE test_id = ?`, f.Running.ID); n != Small.LongRunIntervals+5 {
		t.Fatalf("running run has %d interval rows, want %d", n, Small.LongRunIntervals+5)
	}
	if n := countRows(t, db, `SELECT COUNT(DISTINCT timestamp) FROM test_interval_summaries WHERE test_id = ?`, f.Running.ID); n != Small.LongRunIntervals+5 {
		t.Fatalf("inserted intervals reuse timestamps: %d distinct", n)
	}
	if at, _ := f.NextTick(); !at.After(previous.Add(5 * 1e9)) {
		t.Fatalf("tick after inserted intervals at %s, want after %s", at, previous.Add(5*1e9))
	}
}

func TestInsertStatementsStayUnderParameterLimits(t *testing.T) {
	if got := insertStatement(Postgres, table{"t", []string{"a", "b"}}, 2); got != "INSERT INTO t (a, b) VALUES ($1,$2),($3,$4)" {
		t.Errorf("PostgreSQL statement = %q", got)
	}
	if got := insertStatement(SQLite, table{"t", []string{"a", "b"}}, 2); got != "INSERT INTO t (a, b) VALUES (?,?),(?,?)" {
		t.Errorf("SQLite statement = %q", got)
	}
	for _, dialect := range []Dialect{SQLite, Postgres} {
		for _, spec := range []table{projectsTable, scriptsTable, scenariosTable, scenarioScriptsTable, testsTable, intervalsTable, auditEventsTable} {
			w := newBulkWriter(context.Background(), nil, dialect, spec)
			if params := w.perBatch * len(spec.columns); params > dialect.maxParameters() {
				t.Errorf("%s %s batch binds %d parameters, over %d", dialect, spec.name, params, dialect.maxParameters())
			}
		}
	}
	w := newBulkWriter(context.Background(), nil, SQLite, projectsTable)
	if err := w.add("too", "few"); err == nil {
		t.Error("a row narrower than the column list was accepted")
	}
}

func TestRemainingTimeCountsTimeAlreadySpent(t *testing.T) {
	start := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	now := start.Add(7 * time.Minute)
	// A benchmark: the -timeout clock started with the binary, so seven
	// minutes of earlier tests leave three of ten.
	if left, bounded := remainingTime(nil, 10*time.Minute, start, now); !bounded || left != 3*time.Minute {
		t.Errorf("benchmark remaining = %s, %v; want 3m0s, true", left, bounded)
	}
	if _, bounded := remainingTime(nil, 0, start, now); bounded {
		t.Error("-timeout 0 reported a bound")
	}
	// A test: its own deadline wins.
	deadline := func() (time.Time, bool) { return now.Add(90 * time.Second), true }
	if left, bounded := remainingTime(deadline, 10*time.Minute, start, now); !bounded || left != 90*time.Second {
		t.Errorf("test remaining = %s, %v; want 1m30s, true", left, bounded)
	}
	unset := func() (time.Time, bool) { return time.Time{}, false }
	if _, bounded := remainingTime(unset, 10*time.Minute, start, now); bounded {
		t.Error("a test without a deadline reported a bound")
	}
}

func TestParseSize(t *testing.T) {
	for raw, want := range map[string]string{"": "S", "s": "S", " M ": "M", "L": "L"} {
		size, err := ParseSize(raw)
		if err != nil || size.Name != want {
			t.Errorf("ParseSize(%q) = %s, %v", raw, size.Name, err)
		}
	}
	if _, err := ParseSize("XL"); err == nil {
		t.Error("ParseSize accepted XL")
	}
	for _, size := range []Size{Small, Medium, Large} {
		if err := size.validate(); err != nil {
			t.Error(err)
		}
		if size.BenchmarkBudget() <= size.SeedBudget() {
			t.Errorf("%s benchmark budget %s does not cover its seed budget %s", size.Name, size.BenchmarkBudget(), size.SeedBudget())
		}
	}
}
