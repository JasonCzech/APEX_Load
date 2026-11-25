package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// What is observed. Each of these is timed, logged when it is slow, and
// reported to the optional observer:
//
//   - every statement run through the storeDB and storeTx wrapper methods
//     (Exec/Query/QueryRow and their Context forms), including on the pinned
//     PostgreSQL initialization session;
//   - storeDB.Begin/BeginTx and storeTx.Commit/Rollback, as the operations
//     begin, commit and rollback. The first Commit or Rollback on a storeTx is
//     always reported, including one that fails with sql.ErrTxDone because a
//     canceled context already rolled the transaction back; a second end on
//     the same storeTx (the usual deferred Rollback after a Commit) is not,
//     so it adds no event;
//   - every statement, including BEGIN IMMEDIATE, COMMIT and ROLLBACK, on the
//     raw SQLite connection the auth mutations pin (sqlite_auth.go);
//   - the PostgreSQL initialization advisory lock and the PostgreSQL-native
//     foreign-key DDL.
//
// Not observed: connection setup inside the drivers, Ping, and discarding the
// initialization session.
//
// What "duration" measures. The clock starts before the wrapper asks
// database/sql to run the statement, so every duration includes waiting for a
// pool connection. On SQLite, whose pool has one connection, one long
// statement makes every statement queued behind it look slow too; on
// PostgreSQL the same happens once the pool is exhausted. Separating the wait
// would need a wrapping driver. After that:
//
//   - exec, begin, commit, rollback: the whole operation, until the driver
//     reports its result.
//   - query and query_row: time to first result, i.e. until the driver hands
//     back the result set. Iterating rows and Scan run after the wrapper has
//     returned, so a long streaming read is under-reported by the time spent
//     fetching rows after the first. *sql.Rows and *sql.Row are concrete types,
//     so the wrapper cannot follow them to Close without changing every caller.
//
// Statement arguments never leave this file: the slow-query log and the
// observer both receive the statement text only.

// QueryOperation names the wrapper method family that ran a statement.
type QueryOperation string

const (
	QueryOperationExec     QueryOperation = "exec"
	QueryOperationQuery    QueryOperation = "query"
	QueryOperationQueryRow QueryOperation = "query_row"
	// Transaction control through database/sql. Statement-count tests that
	// want data statements only filter these out.
	QueryOperationBegin    QueryOperation = "begin"
	QueryOperationCommit   QueryOperation = "commit"
	QueryOperationRollback QueryOperation = "rollback"
)

// QueryEvent describes one statement sent to the database. It never carries
// the statement's arguments.
type QueryEvent struct {
	// Statement is the text sent to the driver, after the dialect rewrite. For
	// begin, commit and rollback it is "BEGIN", "COMMIT" or "ROLLBACK".
	Statement string
	Operation QueryOperation
	// Duration follows the semantics documented above: it includes waiting for
	// a pool connection, then covers the whole operation for exec, begin,
	// commit and rollback, and time to first result for query and query_row.
	Duration time.Duration
	// ErrorClass is empty on success. Otherwise it is one of a small, bounded
	// set suitable as a metric label: "canceled", "deadline_exceeded",
	// "bad_conn", "conn_done", "tx_done", "sqlstate_<class>" for a PostgreSQL
	// error (the two-character SQLSTATE class, for example "sqlstate_23" for an
	// integrity violation), "sqlite_<primary result code>" for a SQLite error
	// (for example "sqlite_5" for SQLITE_BUSY), or "other".
	ErrorClass string
}

// QueryObserver receives one QueryEvent per observed operation, synchronously
// on the goroutine that ran it. It must be safe for concurrent use and cheap:
// it runs on every statement the store issues. A panic in the observer is
// recovered, the event is dropped and a rate-limited warning is logged; the
// statement's result still reaches its caller.
type QueryObserver func(QueryEvent)

var queryObserver atomic.Pointer[QueryObserver]

// SetQueryObserver installs observer for every store in the process (nil
// removes it) and returns the previously installed observer, so a caller can
// restore it. Tests use it to count statements; no production code installs
// one (a metrics hookup would, without pkg/storage importing a metrics
// client).
func SetQueryObserver(observer QueryObserver) QueryObserver {
	var next *QueryObserver
	if observer != nil {
		next = &observer
	}
	previous := queryObserver.Swap(next)
	if previous == nil {
		return nil
	}
	return *previous
}

const (
	slowQueryThresholdEnv     = "APEXLOAD_DB_SLOW_QUERY_MS"
	defaultSlowQueryThreshold = 250 * time.Millisecond
	slowQueryStatementChars   = 160
)

var (
	slowQueryThresholdOnce sync.Once
	// slowQueryThresholdNanos is the slow-statement threshold; 0 disables the
	// slow-query log.
	slowQueryThresholdNanos atomic.Int64
)

// slowQueryThreshold reads APEXLOAD_DB_SLOW_QUERY_MS once per process. Unset,
// blank, negative or unparseable values use the 250 ms default; 0 disables the
// log.
func slowQueryThreshold() time.Duration {
	slowQueryThresholdOnce.Do(func() {
		slowQueryThresholdNanos.Store(int64(parseSlowQueryThreshold(os.Getenv(slowQueryThresholdEnv))))
	})
	return time.Duration(slowQueryThresholdNanos.Load())
}

func parseSlowQueryThreshold(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultSlowQueryThreshold
	}
	ms, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || ms < 0 || ms > int64(time.Duration(1<<63-1)/time.Millisecond) {
		return defaultSlowQueryThreshold
	}
	return time.Duration(ms) * time.Millisecond
}

// statementRunner is the surface *sql.DB, *sql.Conn and *sql.Tx share.
type statementRunner interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// observedExecContext runs an already-rewritten statement on runner and
// records it.
func observedExecContext(ctx context.Context, runner statementRunner, dialect storeDialect, statement string, args ...any) (sql.Result, error) {
	started := time.Now()
	result, err := runner.ExecContext(ctx, statement, args...)
	recordStatement(dialect, QueryOperationExec, statement, started, err)
	return result, classifyReferenceConstraint(classifyProjectIDConstraint(err))
}

func observedQueryContext(ctx context.Context, runner statementRunner, dialect storeDialect, statement string, args ...any) (*sql.Rows, error) {
	started := time.Now()
	rows, err := runner.QueryContext(ctx, statement, args...)
	recordStatement(dialect, QueryOperationQuery, statement, started, err)
	return rows, err
}

func observedQueryRowContext(ctx context.Context, runner statementRunner, dialect storeDialect, statement string, args ...any) *sql.Row {
	started := time.Now()
	row := runner.QueryRowContext(ctx, statement, args...)
	// Row.Err reports the query error without consuming the row; sql.ErrNoRows
	// only surfaces at Scan, after the wrapper has returned.
	recordStatement(dialect, QueryOperationQueryRow, statement, started, row.Err())
	return row
}

// observedBeginTx starts a transaction on runner and records it as a begin.
func observedBeginTx(ctx context.Context, runner interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}, dialect storeDialect, opts *sql.TxOptions) (*sql.Tx, error) {
	started := time.Now()
	tx, err := runner.BeginTx(ctx, opts)
	recordStatement(dialect, QueryOperationBegin, "BEGIN", started, err)
	return tx, err
}

// observedTxEnd runs the Commit or Rollback that ends tx and records it. The
// first end called on a storeTx is always recorded, whatever it returns: when
// the BeginTx context is canceled, database/sql rolls the transaction back in
// the background and the caller's Commit fails with sql.ErrTxDone (class
// tx_done), and that failed commit must be visible. Only a later end on the
// same storeTx, such as the deferred Rollback after a Commit, is not recorded;
// it still runs, so its result reaches the caller unchanged.
func observedTxEnd(tx *storeTx, end func() error, operation QueryOperation, statement string) error {
	if !tx.ended.CompareAndSwap(false, true) {
		return end()
	}
	started := time.Now()
	err := end()
	recordStatement(tx.dialect, operation, statement, started, err)
	return err
}

func recordStatement(dialect storeDialect, operation QueryOperation, statement string, started time.Time, err error) {
	elapsed := time.Since(started)
	observer := queryObserver.Load()
	threshold := slowQueryThreshold()
	slow := threshold > 0 && elapsed >= threshold
	if observer == nil && !slow {
		return
	}
	errorClass := queryErrorClass(dialect, err)
	if slow {
		slog.Warn("slow database statement",
			"duration_ms", float64(elapsed)/float64(time.Millisecond),
			"threshold_ms", threshold.Milliseconds(),
			"operation", string(operation),
			"error_class", errorClass,
			"statement", slowQueryStatementPreview(statement),
		)
	}
	if observer != nil {
		deliverQueryEvent(*observer, QueryEvent{
			Statement:  statement,
			Operation:  operation,
			Duration:   elapsed,
			ErrorClass: errorClass,
		})
	}
}

const queryObserverPanicLogInterval = time.Minute

var (
	queryObserverPanics          atomic.Int64
	queryObserverPanicLastLogged atomic.Int64
)

// deliverQueryEvent calls the observer and contains any panic. The observer
// runs after the driver returned the statement's *sql.Rows or *sql.Row but
// before the caller receives it, so a panic escaping here would lose that
// handle without closing it and pin its connection (on SQLite, the only one)
// for good. The warning is logged at most once a minute and counts the events
// dropped so far.
func deliverQueryEvent(observer QueryObserver, event QueryEvent) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}
		dropped := queryObserverPanics.Add(1)
		now := time.Now().UnixNano()
		last := queryObserverPanicLastLogged.Load()
		if last != 0 && now-last < int64(queryObserverPanicLogInterval) {
			return
		}
		if !queryObserverPanicLastLogged.CompareAndSwap(last, now) {
			return
		}
		slog.Warn("database query observer panicked; event dropped",
			"panic", fmt.Sprint(recovered),
			"operation", string(event.Operation),
			"dropped_events", dropped,
		)
	}()
	observer(event)
}

// slowQueryStatementPreview collapses whitespace runs (the package writes
// multi-line SQL, whose indentation would otherwise fill the preview) and keeps
// the first 160 characters, never splitting a UTF-8 sequence.
func slowQueryStatementPreview(statement string) string {
	var preview strings.Builder
	preview.Grow(min(len(statement), slowQueryStatementChars*2))
	chars := 0
	pendingSpace := false
	for _, r := range statement {
		if unicode.IsSpace(r) {
			pendingSpace = chars > 0
			continue
		}
		if pendingSpace {
			if chars == slowQueryStatementChars {
				break
			}
			preview.WriteByte(' ')
			chars++
			pendingSpace = false
		}
		if chars == slowQueryStatementChars {
			break
		}
		preview.WriteRune(r)
		chars++
	}
	return preview.String()
}

func queryErrorClass(dialect storeDialect, err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, driver.ErrBadConn):
		return "bad_conn"
	case errors.Is(err, sql.ErrConnDone):
		return "conn_done"
	case errors.Is(err, sql.ErrTxDone):
		return "tx_done"
	}
	var sqlState interface{ SQLState() string }
	if errors.As(err, &sqlState) {
		if code := sqlState.SQLState(); len(code) >= 2 {
			return "sqlstate_" + strings.ToLower(code[:2])
		}
	}
	if dialect == storeDialectSQLite {
		var coded interface{ Code() int }
		if errors.As(err, &coded) {
			return "sqlite_" + strconv.Itoa(coded.Code()&0xff)
		}
	}
	return "other"
}
