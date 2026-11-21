package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// setSlowQueryThresholdForTest overrides the APEXLOAD_DB_SLOW_QUERY_MS value
// for one test.
func setSlowQueryThresholdForTest(t *testing.T, threshold time.Duration) {
	t.Helper()
	slowQueryThreshold() // settle the env read so it cannot overwrite the override
	previous := slowQueryThresholdNanos.Load()
	slowQueryThresholdNanos.Store(int64(threshold))
	t.Cleanup(func() { slowQueryThresholdNanos.Store(previous) })
}

// captureSlogForTest routes the default slog logger into a buffer of JSON
// records for one test. Storage tests do not run in parallel.
func captureSlogForTest(t *testing.T) *lockedBuffer {
	t.Helper()
	buffer := &lockedBuffer{}
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(buffer, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(original) })
	return buffer
}

type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *lockedBuffer) records(t *testing.T) []map[string]any {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var records []map[string]any
	for _, line := range bytes.Split(b.buffer.Bytes(), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		record := map[string]any{}
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatalf("decode slog record %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// observeStatementsForTest installs a recording observer for one test and
// returns a function that snapshots the events whose statement contains
// marker, so statements from anything else in the process are ignored.
func observeStatementsForTest(t *testing.T, marker string) func() []QueryEvent {
	t.Helper()
	var (
		mu     sync.Mutex
		events []QueryEvent
	)
	previous := SetQueryObserver(func(event QueryEvent) {
		if !strings.Contains(event.Statement, marker) {
			return
		}
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
	})
	t.Cleanup(func() { SetQueryObserver(previous) })
	return func() []QueryEvent {
		mu.Lock()
		defer mu.Unlock()
		return append([]QueryEvent(nil), events...)
	}
}

func TestSlowQueryLogOmitsArguments(t *testing.T) {
	setSlowQueryThresholdForTest(t, time.Nanosecond)
	logs := captureSlogForTest(t)
	const secretArgument = "argument-value-that-must-never-be-logged-7f3a"
	// The Postgres dialect label on a SQLite handle makes the rewrite visible:
	// SQLite accepts the rewritten $1 placeholder, so the statement runs and
	// the log must carry the rewritten text, not the caller's.
	db := newDialectProbeDB(t, storeDialectPostgres)
	ctx := context.Background()
	// Short enough to be logged whole, so an argument appended anywhere to the
	// logged text would show up.
	const short = "SELECT ?   AS\n\t\tslow_log_probe"
	const shortLogged = "SELECT $1 AS slow_log_probe"
	if _, err := db.ExecContext(ctx, short, secretArgument); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, short, secretArgument)
	if err != nil {
		t.Fatal(err)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	var echoed string
	if err := db.QueryRowContext(ctx, short, secretArgument).Scan(&echoed); err != nil || echoed != secretArgument {
		t.Fatalf("probe query = %q, %v", echoed, err)
	}
	padding := strings.Repeat("x", 300)
	long := "SELECT ? AS slow_log_probe_long, '" + padding + "' AS padding"
	if _, err := db.ExecContext(ctx, long, secretArgument); err != nil {
		t.Fatal(err)
	}

	if strings.Contains(logs.String(), secretArgument) {
		t.Fatalf("slow-query log contains a statement argument:\n%s", logs.String())
	}
	var slow []map[string]any
	for _, record := range logs.records(t) {
		// The threshold is 1 ns, so filter out anything else in the process.
		if statement, _ := record["statement"].(string); record["msg"] == "slow database statement" && strings.Contains(statement, "slow_log_probe") {
			slow = append(slow, record)
		}
	}
	if len(slow) != 4 {
		t.Fatalf("slow-query records = %d, want 4:\n%s", len(slow), logs.String())
	}
	for index, operation := range []QueryOperation{QueryOperationExec, QueryOperationQuery, QueryOperationQueryRow, QueryOperationExec} {
		record := slow[index]
		if record["level"] != "WARN" {
			t.Fatalf("record %d level = %v, want WARN", index, record["level"])
		}
		if record["operation"] != string(operation) {
			t.Fatalf("record %d operation = %v, want %s", index, record["operation"], operation)
		}
		if duration, ok := record["duration_ms"].(float64); !ok || duration <= 0 {
			t.Fatalf("record %d duration_ms = %v, want a positive number", index, record["duration_ms"])
		}
		for key := range record {
			switch key {
			case "time", "level", "msg", "duration_ms", "threshold_ms", "operation", "error_class", "statement":
			default:
				t.Fatalf("slow-query record carries unexpected attribute %q: %v", key, record)
			}
		}
	}
	for index := 0; index < 3; index++ {
		if statement := slow[index]["statement"]; statement != shortLogged {
			t.Fatalf("record %d statement = %q, want the rewritten, whitespace-collapsed %q", index, statement, shortLogged)
		}
	}
	statement, _ := slow[3]["statement"].(string)
	wantPrefix := "SELECT $1 AS slow_log_probe_long, '" + padding
	if len([]rune(statement)) != slowQueryStatementChars || !strings.HasPrefix(wantPrefix, statement) {
		t.Fatalf("logged statement = %q (%d chars), want the first %d characters of the rewritten statement", statement, len([]rune(statement)), slowQueryStatementChars)
	}
}

func TestSlowQueryLogRespectsThreshold(t *testing.T) {
	logs := captureSlogForTest(t)
	db := newDialectProbeDB(t, storeDialectSQLite)
	setSlowQueryThresholdForTest(t, time.Hour)
	if _, err := db.ExecContext(context.Background(), `SELECT 1`); err != nil {
		t.Fatal(err)
	}
	setSlowQueryThresholdForTest(t, 0)
	if _, err := db.ExecContext(context.Background(), `SELECT 1`); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), "slow database statement") {
		t.Fatalf("fast statement (or disabled log) was logged as slow:\n%s", logs.String())
	}
}

func TestParseSlowQueryThreshold(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{"", defaultSlowQueryThreshold},
		{"  ", defaultSlowQueryThreshold},
		{"250", 250 * time.Millisecond},
		{" 1000 ", time.Second},
		{"0", 0},
		{"-5", defaultSlowQueryThreshold},
		{"1.5", defaultSlowQueryThreshold},
		{"fast", defaultSlowQueryThreshold},
		{"99999999999999999999", defaultSlowQueryThreshold},
		{strconv.FormatInt(int64(time.Duration(1<<63-1)/time.Millisecond)+1, 10), defaultSlowQueryThreshold},
	} {
		if got := parseSlowQueryThreshold(tc.raw); got != tc.want {
			t.Errorf("parseSlowQueryThreshold(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestSlowQueryStatementPreview(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		{"empty", "", ""},
		{"collapses whitespace", "\n\t  SELECT  1\n\tFROM t  \n", "SELECT 1 FROM t"},
		{"exactly the limit", strings.Repeat("a", 160), strings.Repeat("a", 160)},
		{"truncates", strings.Repeat("a", 200), strings.Repeat("a", 160)},
		{"no trailing space at the cut", strings.Repeat("a", 160) + " b", strings.Repeat("a", 160)},
		{"counts characters not bytes", strings.Repeat("é", 200), strings.Repeat("é", 160)},
	} {
		if got := slowQueryStatementPreview(tc.in); got != tc.want {
			t.Errorf("%s: preview = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestQueryObserverSeesEveryStatement drives each wrapper entry point once and
// requires exactly one event per statement, carrying the rewritten text, the
// operation and the error class, and never an argument.
func TestQueryObserverSeesEveryStatement(t *testing.T) {
	const marker = "observer_probe_marker"
	events := observeStatementsForTest(t, marker)
	ctx := context.Background()
	db := newDialectProbeDB(t, storeDialectPostgres)
	const argument = "observer-argument-never-reported"
	probe := "SELECT ? AS " + marker
	wantStatement := "SELECT $1 AS " + marker

	scanRow := func(row *sql.Row) {
		t.Helper()
		var value string
		if err := row.Scan(&value); err != nil {
			t.Fatal(err)
		}
	}
	drainRows := func(query func() (*sql.Rows, error)) {
		t.Helper()
		rows, err := query()
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
	}
	mustExec := func(_ sql.Result, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	type step struct {
		name      string
		operation QueryOperation
		run       func()
	}
	steps := []step{
		{"storeDB.Exec", QueryOperationExec, func() { mustExec(db.Exec(probe, argument)) }},
		{"storeDB.ExecContext", QueryOperationExec, func() { mustExec(db.ExecContext(ctx, probe, argument)) }},
		{"storeDB.Query", QueryOperationQuery, func() { drainRows(func() (*sql.Rows, error) { return db.Query(probe, argument) }) }},
		{"storeDB.QueryContext", QueryOperationQuery, func() { drainRows(func() (*sql.Rows, error) { return db.QueryContext(ctx, probe, argument) }) }},
		{"storeDB.QueryRow", QueryOperationQueryRow, func() { scanRow(db.QueryRow(probe, argument)) }},
		{"storeDB.QueryRowContext", QueryOperationQueryRow, func() { scanRow(db.QueryRowContext(ctx, probe, argument)) }},
	}
	runSteps := func(steps []step) {
		t.Helper()
		for _, step := range steps {
			before := len(events())
			step.run()
			got := events()[before:]
			if len(got) != 1 {
				t.Fatalf("%s produced %d observer events, want 1: %+v", step.name, len(got), got)
			}
			event := got[0]
			if event.Statement != wantStatement {
				t.Fatalf("%s statement = %q, want the rewritten %q", step.name, event.Statement, wantStatement)
			}
			if event.Operation != step.operation {
				t.Fatalf("%s operation = %q, want %q", step.name, event.Operation, step.operation)
			}
			if event.ErrorClass != "" {
				t.Fatalf("%s error class = %q, want empty", step.name, event.ErrorClass)
			}
			if event.Duration <= 0 {
				t.Fatalf("%s duration = %v, want positive", step.name, event.Duration)
			}
		}
	}
	runSteps(steps)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	runSteps([]step{
		{"storeTx.Exec", QueryOperationExec, func() { mustExec(tx.Exec(probe, argument)) }},
		{"storeTx.ExecContext", QueryOperationExec, func() { mustExec(tx.ExecContext(ctx, probe, argument)) }},
		{"storeTx.Query", QueryOperationQuery, func() { drainRows(func() (*sql.Rows, error) { return tx.Query(probe, argument) }) }},
		{"storeTx.QueryContext", QueryOperationQuery, func() { drainRows(func() (*sql.Rows, error) { return tx.QueryContext(ctx, probe, argument) }) }},
		{"storeTx.QueryRow", QueryOperationQueryRow, func() { scanRow(tx.QueryRow(probe, argument)) }},
		{"storeTx.QueryRowContext", QueryOperationQueryRow, func() { scanRow(tx.QueryRowContext(ctx, probe, argument)) }},
	})
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	// The pinned PostgreSQL initialization session: executor() hands out the
	// pinned *sql.Conn, and transactions begun on it stay observed.
	pinned, err := db.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	db.initializationConn = pinned
	runSteps(steps)
	pinnedTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	runSteps([]step{{"pinned storeTx.QueryRow", QueryOperationQueryRow, func() { scanRow(pinnedTx.QueryRow(probe, argument)) }}})
	if err := pinnedTx.Rollback(); err != nil {
		t.Fatal(err)
	}
	db.initializationConn = nil

	// The SQLite auth path runs on a raw connection that holds BEGIN IMMEDIATE.
	authTx := authConnMutationTx{ctx: ctx, conn: pinned, dialect: storeDialectPostgres}
	runSteps([]step{
		{"authConnMutationTx.Exec", QueryOperationExec, func() { mustExec(authTx.Exec(probe, argument)) }},
		{"authConnMutationTx.QueryRow", QueryOperationQueryRow, func() { scanRow(authTx.QueryRow(probe, argument)) }},
	})
	if err := pinned.Close(); err != nil {
		t.Fatal(err)
	}

	// Native statements skip the rewrite but are still observed.
	before := len(events())
	mustExec(db.execNativeContext(ctx, "SELECT ? AS "+marker+"_native", argument))
	if got := events()[before:]; len(got) != 1 || got[0].Statement != "SELECT ? AS "+marker+"_native" || got[0].Operation != QueryOperationExec {
		t.Fatalf("execNativeContext events = %+v, want one unrewritten exec", got)
	}

	// Failures are observed with a bounded error class.
	before = len(events())
	if _, err := db.ExecContext(ctx, "SELECT "+marker+" FROM missing_observer_table"); err == nil {
		t.Fatal("query against a missing table succeeded")
	}
	if got := events()[before:]; len(got) != 1 || got[0].ErrorClass != "other" {
		// The probe handle is labelled PostgreSQL, so the SQLite result code
		// is deliberately not decoded; the SQLite-labelled case is below.
		t.Fatalf("failed statement events = %+v, want one with error class other", got)
	}
	sqliteDB := newDialectProbeDB(t, storeDialectSQLite)
	before = len(events())
	if err := sqliteDB.QueryRowContext(ctx, "SELECT "+marker+" FROM missing_observer_table").Scan(new(string)); err == nil {
		t.Fatal("query against a missing table succeeded")
	}
	if got := events()[before:]; len(got) != 1 || got[0].ErrorClass != "sqlite_1" || got[0].Operation != QueryOperationQueryRow {
		t.Fatalf("failed SQLite statement events = %+v, want one query_row with error class sqlite_1", got)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	before = len(events())
	if _, err := sqliteDB.ExecContext(canceled, "SELECT 1 AS "+marker); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled exec err = %v", err)
	}
	if got := events()[before:]; len(got) != 1 || got[0].ErrorClass != "canceled" {
		t.Fatalf("canceled statement events = %+v, want one with error class canceled", got)
	}

	for _, event := range events() {
		if strings.Contains(fmt.Sprintf("%+v", event), argument) {
			t.Fatalf("observer event carries an argument: %+v", event)
		}
	}

	// Removing the observer stops delivery.
	SetQueryObserver(nil)
	before = len(events())
	mustExec(db.ExecContext(ctx, probe, argument))
	if got := len(events()) - before; got != 0 {
		t.Fatalf("removed observer still received %d events", got)
	}
}

// TestQueryObserverSeesStoreStatements covers the store-level paths that
// bypass storeDB: BootstrapFirstAdmin and withAuthMutationLock run their data
// statements on a raw SQLite connection holding BEGIN IMMEDIATE.
func TestQueryObserverSeesStoreStatements(t *testing.T) {
	var (
		mu         sync.Mutex
		statements []string
	)
	previous := SetQueryObserver(func(event QueryEvent) {
		mu.Lock()
		statements = append(statements, event.Statement)
		mu.Unlock()
	})
	t.Cleanup(func() { SetQueryObserver(previous) })
	snapshot := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), statements...)
	}

	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "observer.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if len(snapshot()) == 0 {
		t.Fatal("opening a store issued no observed statements")
	}

	now := time.Now().UTC()
	user := &User{ID: "observer-admin", Subject: "observer-admin-subject", Active: true, CreatedAt: now, UpdatedAt: now}
	binding := &UserRoleBinding{ID: "observer-binding", UserID: user.ID, ScopeType: "global", Role: "system_admin", CreatedAt: now, UpdatedAt: now}
	event := &AuditEvent{ID: "observer-event", Action: "auth.bootstrap.admin_granted", ActorType: "system", ActorSubject: user.Subject, ResourceType: "user", ResourceID: user.ID, Status: "success", CreatedAt: now}
	before := len(snapshot())
	if granted, err := store.BootstrapFirstAdmin(user, binding, event); err != nil || !granted {
		t.Fatalf("BootstrapFirstAdmin = %v, %v", granted, err)
	}
	requireObserved(t, snapshot()[before:], "BEGIN IMMEDIATE", "SELECT COUNT(*) FROM users", "INSERT INTO users", "INSERT INTO user_role_bindings", "INSERT INTO audit_events", "COMMIT")

	// A second bootstrap finds the user and rolls back on the raw connection.
	before = len(snapshot())
	if granted, err := store.BootstrapFirstAdmin(user, binding, event); err != nil || granted {
		t.Fatalf("second BootstrapFirstAdmin = %v, %v; want false, nil", granted, err)
	}
	requireObserved(t, snapshot()[before:], "BEGIN IMMEDIATE", "ROLLBACK")

	before = len(snapshot())
	if _, err := store.UpdateUserActiveGuardLastAdmin(user.ID, false, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	// BEGIN IMMEDIATE is where SQLite waits for the write lock, so it must be
	// timed like any statement.
	requireObserved(t, snapshot()[before:], "BEGIN IMMEDIATE", "users")
}

func requireObserved(t *testing.T, statements []string, fragments ...string) {
	t.Helper()
	for _, fragment := range fragments {
		found := false
		for _, statement := range statements {
			if strings.Contains(statement, fragment) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("no observed statement contains %q; observed:\n%s", fragment, strings.Join(statements, "\n"))
		}
	}
}

// TestQueryObserverPanicLeavesResultAndPoolUsable is the sharpest case: a
// SQLite store has one connection, so a *sql.Rows lost to an observer panic
// would wedge every later statement.
func TestQueryObserverPanicLeavesResultAndPoolUsable(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "observer-panic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	logs := captureSlogForTest(t)
	previousLogged := queryObserverPanicLastLogged.Swap(0)
	t.Cleanup(func() { queryObserverPanicLastLogged.Store(previousLogged) })
	panicsBefore := queryObserverPanics.Load()
	previous := SetQueryObserver(func(QueryEvent) { panic("observer exploded") })
	t.Cleanup(func() { SetQueryObserver(previous) })

	ctx := context.Background()
	rows, err := store.db.QueryContext(ctx, `SELECT 1 UNION ALL SELECT 2`)
	if err != nil {
		t.Fatalf("query after observer panic: %v", err)
	}
	var sum int
	for rows.Next() {
		var value int
		if err := rows.Scan(&value); err != nil {
			t.Fatal(err)
		}
		sum += value
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if sum != 3 {
		t.Fatalf("query result = %d, want 3", sum)
	}

	// Leak a *sql.Rows on purpose in the failure mode: if the panic escaped,
	// the handle above would never have reached us and this would time out.
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var value int
	if err := store.db.QueryRowContext(bounded, `SELECT 7`).Scan(&value); err != nil || value != 7 {
		t.Fatalf("query row after observer panics = %d, %v; the pool is wedged", value, err)
	}
	if _, err := store.db.ExecContext(bounded, `SELECT 1`); err != nil {
		t.Fatalf("exec after observer panics: %v", err)
	}
	tx, err := store.db.BeginTx(bounded, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := queryObserverPanics.Load() - panicsBefore; got < 5 {
		t.Fatalf("recorded %d observer panics, want at least 5 (query, query_row, exec, begin, commit)", got)
	}
	warnings := 0
	for _, record := range logs.records(t) {
		if record["msg"] == "database query observer panicked; event dropped" {
			warnings++
			if record["panic"] != "observer exploded" {
				t.Fatalf("panic warning = %v", record)
			}
		}
	}
	if warnings != 1 {
		t.Fatalf("observer panic warnings = %d, want 1 (rate-limited):\n%s", warnings, logs.String())
	}
}

// TestQueryObserverSeesTransactionControl covers begin, commit and rollback,
// and the rule that a Rollback after Commit (which database/sql answers with
// sql.ErrTxDone without contacting the database) adds no event.
func TestQueryObserverSeesTransactionControl(t *testing.T) {
	db := newDialectProbeDB(t, storeDialectSQLite)
	var (
		mu     sync.Mutex
		events []QueryEvent
	)
	previous := SetQueryObserver(func(event QueryEvent) {
		switch event.Operation {
		case QueryOperationBegin, QueryOperationCommit, QueryOperationRollback:
			mu.Lock()
			events = append(events, event)
			mu.Unlock()
		}
	})
	t.Cleanup(func() { SetQueryObserver(previous) })
	operations := func() []string {
		mu.Lock()
		defer mu.Unlock()
		var got []string
		for _, event := range events {
			got = append(got, string(event.Operation)+":"+event.Statement+":"+event.ErrorClass)
		}
		return got
	}

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("rollback after commit = %v, want sql.ErrTxDone", err)
	}
	tx, err = db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := db.BeginTx(canceled, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("begin with a canceled context = %v", err)
	}
	want := []string{"begin:BEGIN:", "commit:COMMIT:", "begin:BEGIN:", "rollback:ROLLBACK:", "begin:BEGIN:canceled"}
	if got := operations(); !reflect.DeepEqual(got, want) {
		t.Fatalf("transaction events = %v, want %v", got, want)
	}

	// Canceling the BeginTx context makes database/sql roll the transaction
	// back in the background; the caller's Commit then fails with
	// sql.ErrTxDone. That failed commit is the transaction's first end, so it
	// must be reported, while the deferred Rollback after it must not.
	mu.Lock()
	events = nil
	mu.Unlock()
	txCtx, cancelTx := context.WithCancel(context.Background())
	defer cancelTx()
	tx, err = db.BeginTx(txCtx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`SELECT 1`); err != nil {
		t.Fatal(err)
	}
	cancelTx()
	// Wait for the background rollback: once it has run, the raw *sql.Tx
	// refuses new work with sql.ErrTxDone (a context-free probe, so the
	// canceled context cannot answer first).
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, probeErr := tx.tx.ExecContext(context.Background(), `SELECT 1`)
		if errors.Is(probeErr, sql.ErrTxDone) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("database/sql did not roll back the canceled transaction; last probe = %v", probeErr)
		}
		time.Sleep(time.Millisecond)
	}
	if err := tx.Commit(); !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("commit after the context rolled back = %v, want sql.ErrTxDone", err)
	}
	if err := tx.Rollback(); !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("deferred rollback after the failed commit = %v, want sql.ErrTxDone", err)
	}
	want = []string{"begin:BEGIN:", "commit:COMMIT:tx_done"}
	if got := operations(); !reflect.DeepEqual(got, want) {
		t.Fatalf("canceled transaction events = %v, want %v", got, want)
	}
}

func TestQueryErrorClass(t *testing.T) {
	for _, tc := range []struct {
		name    string
		dialect storeDialect
		err     error
		want    string
	}{
		{"nil", storeDialectPostgres, nil, ""},
		{"canceled", storeDialectPostgres, fmt.Errorf("wrapped: %w", context.Canceled), "canceled"},
		{"deadline", storeDialectSQLite, context.DeadlineExceeded, "deadline_exceeded"},
		{"tx done", storeDialectPostgres, sql.ErrTxDone, "tx_done"},
		{"conn done", storeDialectPostgres, sql.ErrConnDone, "conn_done"},
		{"sqlstate", storeDialectPostgres, fmt.Errorf("wrapped: %w", fakeSQLStateError("23505")), "sqlstate_23"},
		{"short sqlstate", storeDialectPostgres, fakeSQLStateError("4"), "other"},
		{"sqlite code", storeDialectSQLite, fakeCodedError(2067), "sqlite_19"},
		{"code ignored off sqlite", storeDialectPostgres, fakeCodedError(2067), "other"},
		{"other", storeDialectSQLite, errors.New("boom"), "other"},
	} {
		if got := queryErrorClass(tc.dialect, tc.err); got != tc.want {
			t.Errorf("%s: queryErrorClass = %q, want %q", tc.name, got, tc.want)
		}
	}
}

type fakeSQLStateError string

func (e fakeSQLStateError) Error() string    { return "sqlstate " + string(e) }
func (e fakeSQLStateError) SQLState() string { return string(e) }

type fakeCodedError int

func (e fakeCodedError) Error() string { return "code " + strconv.Itoa(int(e)) }
func (e fakeCodedError) Code() int     { return int(e) }

// TestRewriteCacheReturnsIdenticalSQL drives the cache over a broad statement
// corpus: every schema statement for both dialects, every column migration,
// every statement a fresh store issues while it initializes, and every SQL-like
// string literal in the package's production source. Each one must rewrite to
// byte-identical SQL on a cache miss, on a cache hit, and uncached.
func TestRewriteCacheReturnsIdenticalSQL(t *testing.T) {
	corpus := rewriteCacheCorpus(t)
	if len(corpus) < 1000 {
		t.Fatalf("rewrite corpus has only %d statements; the collection regressed", len(corpus))
	}
	postgresRewriteCache.reset()
	t.Cleanup(postgresRewriteCache.reset)

	for _, statement := range corpus {
		want := rewritePostgresSQL(statement)
		miss := rewriteSQL(statement, storeDialectPostgres)
		hit := rewriteSQL(statement, storeDialectPostgres)
		if miss != want || hit != want {
			t.Fatalf("cached rewrite differs from uncached for %q:\nuncached: %q\nmiss:     %q\nhit:      %q", statement, want, miss, hit)
		}
		if got := rewriteSQL(statement, storeDialectSQLite); got != statement {
			t.Fatalf("SQLite rewrite changed %q to %q", statement, got)
		}
	}
	if size := postgresRewriteCache.size(); size == 0 || size > sqlRewriteCacheMaxEntries {
		t.Fatalf("cache size after the corpus = %d, want between 1 and %d", size, sqlRewriteCacheMaxEntries)
	}
	// The SQLite pass above must not have populated the cache.
	postgresRewriteCache.reset()
	for _, statement := range corpus[:100] {
		rewriteSQL(statement, storeDialectSQLite)
	}
	if size := postgresRewriteCache.size(); size != 0 {
		t.Fatalf("SQLite rewrites populated the PostgreSQL cache with %d entries", size)
	}
}

func TestRewriteCacheBounds(t *testing.T) {
	postgresRewriteCache.reset()
	t.Cleanup(postgresRewriteCache.reset)

	long := "SELECT * FROM t WHERE created_at > DATETIME('now') AND note = '" + strings.Repeat("n", sqlRewriteCacheMaxStatementBytes) + "' AND id = ?"
	if got, want := rewriteSQL(long, storeDialectPostgres), rewritePostgresSQL(long); got != want {
		t.Fatalf("long statement rewrite differs")
	}
	if size := postgresRewriteCache.size(); size != 0 {
		t.Fatalf("a statement of %d bytes was cached", len(long))
	}

	calls := 0
	countingRewrite := func(query string) string {
		calls++
		return rewritePostgresSQL(query)
	}
	cache := &sqlRewriteCache{}
	for index := 0; index < sqlRewriteCacheMaxEntries; index++ {
		cache.rewrite(fmt.Sprintf("SELECT %d FROM t WHERE id = ?", index), countingRewrite)
	}
	if size := cache.size(); size != sqlRewriteCacheMaxEntries {
		t.Fatalf("cache size = %d, want %d", size, sqlRewriteCacheMaxEntries)
	}
	calls = 0
	if got := cache.rewrite("SELECT 0 FROM t WHERE id = ?", countingRewrite); got != "SELECT 0 FROM t WHERE id = $1" || calls != 0 {
		t.Fatalf("hit = %q after %d rewrites, want a cached $1 rewrite", got, calls)
	}
	// Re-storing a cached key at the bound must not reset the map.
	cache.mu.Lock()
	cache.entries["SELECT 0 FROM t WHERE id = ?"] = "SELECT 0 FROM t WHERE id = $1"
	cache.mu.Unlock()
	if size := cache.size(); size != sqlRewriteCacheMaxEntries {
		t.Fatalf("cache size = %d, want %d", size, sqlRewriteCacheMaxEntries)
	}
	cache.rewrite("SELECT 'one more' FROM t", countingRewrite)
	if size := cache.size(); size != 1 {
		t.Fatalf("cache size after overflow = %d, want a fresh map holding 1 entry", size)
	}
}

func TestRewriteCacheIsSafeForConcurrentUse(t *testing.T) {
	postgresRewriteCache.reset()
	t.Cleanup(postgresRewriteCache.reset)
	statements := make([]string, 64)
	want := make([]string, len(statements))
	for index := range statements {
		statements[index] = fmt.Sprintf("INSERT OR IGNORE INTO t%d (id, created_at) VALUES (?, DATETIME('now'))", index)
		want[index] = rewritePostgresSQL(statements[index])
	}
	var wait sync.WaitGroup
	errs := make(chan string, 16)
	for worker := 0; worker < 16; worker++ {
		wait.Add(1)
		go func(worker int) {
			defer wait.Done()
			for round := 0; round < 200; round++ {
				index := (worker + round) % len(statements)
				if got := rewriteSQL(statements[index], storeDialectPostgres); got != want[index] {
					errs <- fmt.Sprintf("worker %d: %q rewrote to %q, want %q", worker, statements[index], got, want[index])
					return
				}
			}
		}(worker)
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func rewriteCacheCorpus(t *testing.T) []string {
	t.Helper()
	seen := map[string]struct{}{}
	add := func(statement string) {
		if strings.TrimSpace(statement) != "" {
			seen[statement] = struct{}{}
		}
	}
	for _, statement := range schemaCreateTableStatementsFor(storeDialectSQLite) {
		add(statement)
	}
	for _, statement := range schemaCreateTableStatementsFor(storeDialectPostgres) {
		add(statement)
	}
	for _, migration := range schemaColumnMigrations() {
		add(migration.query)
		add(migration.postgresQuery)
	}

	// A SQLite store passes its statements to the driver unrewritten, so what
	// the observer sees while one initializes is exactly the input rewriteSQL
	// receives on PostgreSQL for the same calls.
	var mu sync.Mutex
	previous := SetQueryObserver(func(event QueryEvent) {
		mu.Lock()
		add(event.Statement)
		mu.Unlock()
	})
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "rewrite-corpus.db"))
	SetQueryObserver(previous)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	for _, literal := range packageSQLLiterals(t) {
		add(literal)
	}
	corpus := make([]string, 0, len(seen))
	for statement := range seen {
		corpus = append(corpus, statement)
	}
	sort.Strings(corpus)
	return corpus
}

// packageSQLLiterals returns every string literal in the package's production
// source that contains a SQL keyword, including fragments that callers splice
// into larger statements.
func packageSQLLiterals(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	keywords := []string{"SELECT", "INSERT", "UPDATE", "DELETE", "CREATE", "ALTER", "WHERE", "COALESCE", "DATETIME", "INTEGER"}
	var literals []string
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			literal, ok := node.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			value, err := strconv.Unquote(literal.Value)
			if err != nil {
				return true
			}
			for _, keyword := range keywords {
				if strings.Contains(value, keyword) {
					literals = append(literals, value)
					break
				}
			}
			return true
		})
	}
	return literals
}
