package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"
)

// PostgreSQL CREATE IF NOT EXISTS and independent unique indexes do not make
// an entire concurrent initialization atomic. Serialize APEX initialization in
// this database before even creating its ledger. Existing per-migration
// transaction locks remain usable within this session lock.
const postgresInitializationLock int64 = 7241801551050296674

// initializePostgres runs init() on one pinned session that holds the
// initialization lock. timeout bounds the whole of it: waiting for a peer that
// holds the lock and retrying DDL that hit lock_timeout (0 means
// defaultDatabaseInitTimeout).
func (s *SQLiteStore) initializePostgres(timeout time.Duration) error {
	if timeout <= 0 {
		timeout = defaultDatabaseInitTimeout
	}
	s.initDeadline = time.Now().Add(timeout)
	defer func() { s.initDeadline = time.Time{} }()
	ctx, cancel := context.WithDeadline(context.Background(), s.initDeadline)
	defer cancel()
	return s.withPostgresInitializationLock(ctx, s.init)
}

// postgresInitLockWaitLogInterval is how often a controller waiting for the
// initialization lock says so.
var postgresInitLockWaitLogInterval = 15 * time.Second

func (s *SQLiteStore) withPostgresInitializationLock(ctx context.Context, initialize func() error) error {
	conn, err := s.db.initializationConnection(ctx)
	if err != nil {
		return fmt.Errorf("acquire PostgreSQL initialization connection: %w", err)
	}
	// Never return a possibly locked session to the pool, including cancellation,
	// a failed migration or an uncertain unlock. Discard releases session locks.
	defer func() {
		s.db.initializationConn = nil
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
	}()
	// The operator's opt-in lock_timeout and statement_timeout
	// (APEXLOAD_DATABASE_LOCK_TIMEOUT / _STATEMENT_TIMEOUT, or the URL) are for
	// request traffic, not initialization: either would cut short the wait for
	// a peer's initialization lock, and a statement_timeout would turn a DDL
	// lock wait into an error init does not retry. The context deadline
	// (InitializationTimeout) bounds the wait instead, and initialization
	// statements may run long. Session-level settings, gone with the session.
	if _, err := observedExecContext(ctx, conn, storeDialectPostgres,
		`SELECT set_config('lock_timeout', '0', false), set_config('statement_timeout', '0', false)`); err != nil {
		return fmt.Errorf("clear PostgreSQL session timeouts for initialization: %w", err)
	}
	// Observed like every store statement: a long wait here is a concurrent
	// controller initializing the same database, and it is logged while it
	// lasts.
	waited := make(chan struct{})
	go logPostgresInitializationLockWait(ctx, waited)
	_, err = observedExecContext(ctx, conn, storeDialectPostgres, `SELECT pg_advisory_lock($1)`, postgresInitializationLock)
	close(waited)
	if err != nil {
		return fmt.Errorf("lock PostgreSQL initialization: %w", err)
	}
	// A schema statement that queues behind a running controller's lock blocks
	// every later reader and writer of that table while it waits. The short
	// lock_timeout makes it give up instead; init retries it with backoff
	// (retrySchemaLockTimeout). statement_timeout stays 0. The setting ends
	// with the session, which is discarded after initialization.
	if _, err := observedExecContext(ctx, conn, storeDialectPostgres,
		fmt.Sprintf(`SET lock_timeout = '%dms'`, postgresInitLockTimeout.Milliseconds())); err != nil {
		return fmt.Errorf("set PostgreSQL initialization lock_timeout: %w", err)
	}
	s.db.initializationConn = conn
	if hook := postgresInitSessionTestHook.Load(); hook != nil {
		var pid int
		if err := observedQueryRowContext(ctx, conn, storeDialectPostgres, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
			return err
		}
		(*hook)(pid)
	}
	return initialize()
}

// postgresInitSessionTestHook, when set, receives the backend pid of the
// session that holds the initialization lock. Tests use it to prove a later
// step runs after that session is gone; production never sets it.
var postgresInitSessionTestHook atomic.Pointer[func(pid int)]

// logPostgresInitializationLockWait logs every postgresInitLockWaitLogInterval
// until done is closed or ctx ends.
func logPostgresInitializationLockWait(ctx context.Context, done <-chan struct{}) {
	started := time.Now()
	ticker := time.NewTicker(postgresInitLockWaitLogInterval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			deadline, _ := ctx.Deadline()
			slog.Info("waiting for the PostgreSQL initialization lock; another controller is initializing this database",
				"waited", time.Since(started).Round(time.Second), "gives_up_in", time.Until(deadline).Round(time.Second),
				"timeout_env", databaseInitTimeoutEnv)
		}
	}
}

// Both the normal pool and a pinned initialization session implement this
// surface. Pinning avoids consuming an extra pool slot (including max-open=1)
// and prevents reconnecting on a different session after losing the lock.
type storeExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

func (db *storeDB) executor() storeExecutor {
	if db.initializationConn != nil {
		return db.initializationConn
	}
	return db.db
}
