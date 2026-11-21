//go:build postgres_integration

package storage

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func setPostgresInitTiming(t *testing.T, lockTimeout, backoffMin, waitLog time.Duration) {
	t.Helper()
	previousTimeout, previousMin, previousLog := postgresInitLockTimeout, postgresInitRetryBackoffMin, postgresInitLockWaitLogInterval
	postgresInitLockTimeout, postgresInitRetryBackoffMin, postgresInitLockWaitLogInterval = lockTimeout, backoffMin, waitLog
	t.Cleanup(func() {
		postgresInitLockTimeout, postgresInitRetryBackoffMin, postgresInitLockWaitLogInterval = previousTimeout, previousMin, previousLog
	})
}

// TestPostgresInitializationRetriesOnLockTimeout: a running controller's
// transaction holds a lock on a table that needs a new column. Initialization
// gives up on the ALTER after lock_timeout, retries with backoff and completes
// once the lock is released, while a concurrent reader of the table is never
// blocked for much longer than lock_timeout.
func TestPostgresInitializationRetriesOnLockTimeout(t *testing.T) {
	scopedURL := postgresBootTestURL(t, "lock_timeout")
	const lockTimeout = 500 * time.Millisecond
	setPostgresInitTiming(t, lockTimeout, 50*time.Millisecond, time.Hour)
	if err := openPostgresBootStore(t, scopedURL).Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("pgx", scopedURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `ALTER TABLE run_monitor_collector_readiness DROP COLUMN capabilities_json`); err != nil {
		t.Fatal(err)
	}
	holder, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback()
	// ACCESS SHARE, as any open read transaction holds; ADD COLUMN needs
	// ACCESS EXCLUSIVE.
	if _, err := holder.ExecContext(ctx, `LOCK TABLE run_monitor_collector_readiness IN ACCESS SHARE MODE`); err != nil {
		t.Fatal(err)
	}

	var timeouts atomic.Int64
	previous := SetQueryObserver(func(event QueryEvent) {
		if event.ErrorClass == "sqlstate_55" && strings.Contains(event.Statement, "ALTER TABLE run_monitor_collector_readiness") {
			timeouts.Add(1)
		}
	})
	defer SetQueryObserver(previous)

	initDone := make(chan error, 1)
	go func() {
		store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{}, false)
		if err == nil {
			err = store.Close()
		}
		initDone <- err
	}()

	// A reader on its own session, as a running controller's request would be.
	stopReading := make(chan struct{})
	var readers sync.WaitGroup
	var longest atomic.Int64
	var readErr atomic.Value
	readers.Go(func() {
		for {
			select {
			case <-stopReading:
				return
			default:
			}
			started := time.Now()
			readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			var count int
			err := db.QueryRowContext(readCtx, `SELECT COUNT(*) FROM run_monitor_collector_readiness`).Scan(&count)
			cancel()
			if err != nil {
				readErr.Store(err)
				return
			}
			if elapsed := int64(time.Since(started)); elapsed > longest.Load() {
				longest.Store(elapsed)
			}
			time.Sleep(20 * time.Millisecond)
		}
	})

	deadline := time.Now().Add(30 * time.Second)
	for timeouts.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if timeouts.Load() < 2 {
		t.Fatalf("initialization never hit lock_timeout on the held table (saw %d timeouts)", timeouts.Load())
	}
	select {
	case err := <-initDone:
		t.Fatalf("initialization finished while the table was still locked: %v", err)
	default:
	}
	if err := holder.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-initDone:
		if err != nil {
			t.Fatalf("initialization after the lock was released: %v", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("initialization did not finish after the lock was released")
	}
	close(stopReading)
	readers.Wait()
	if err, _ := readErr.Load().(error); err != nil {
		t.Fatalf("concurrent read failed: %v", err)
	}
	if blocked := time.Duration(longest.Load()); blocked > lockTimeout+time.Second {
		t.Errorf("a concurrent read waited %v, want at most about lock_timeout (%v)", blocked, lockTimeout)
	}
	var present bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'run_monitor_collector_readiness' AND column_name = 'capabilities_json')`).Scan(&present); err != nil {
		t.Fatal(err)
	}
	if !present {
		t.Fatal("initialization completed without adding the column")
	}
}

// TestPostgresInitializationWaitIsBoundedAndLogged: a controller waiting for
// another one's initialization lock logs while it waits and gives up at
// InitializationTimeout.
func TestPostgresInitializationWaitIsBoundedAndLogged(t *testing.T) {
	scopedURL := postgresBootTestURL(t, "init_wait")
	setPostgresInitTiming(t, postgresInitLockTimeout, postgresInitRetryBackoffMin, 100*time.Millisecond)
	db, err := sql.Open("pgx", scopedURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	holder, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if _, err := holder.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, postgresInitializationLock); err != nil {
		t.Fatal(err)
	}
	defer holder.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, postgresInitializationLock)

	var logs bytes.Buffer
	var logsMu sync.Mutex
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(lockedWriter{&logs, &logsMu}, nil)))
	defer slog.SetDefault(previous)

	started := time.Now()
	_, err = NewPostgresStore(scopedURL, StoreConnectionOptions{InitializationTimeout: 700 * time.Millisecond}, false)
	elapsed := time.Since(started)
	if err == nil || !strings.Contains(err.Error(), "lock PostgreSQL initialization") {
		t.Fatalf("NewPostgresStore while another controller holds the lock: %v", err)
	}
	if elapsed > 5*time.Second {
		t.Errorf("gave up after %v, want about the 700ms InitializationTimeout", elapsed)
	}
	logsMu.Lock()
	defer logsMu.Unlock()
	if n := strings.Count(logs.String(), "waiting for the PostgreSQL initialization lock"); n < 2 {
		t.Errorf("logged the wait %d times in %v, want one every 100ms:\n%s", n, elapsed, logs.String())
	}
}

// TestPostgresInitializationIgnoresOptInSessionTimeouts: the opt-in
// lock_timeout and statement_timeout apply to request sessions, not to
// initialization. With both set far below the time a peer holds the
// initialization lock, the store waits for the peer and then initializes.
func TestPostgresInitializationIgnoresOptInSessionTimeouts(t *testing.T) {
	scopedURL := postgresBootTestURL(t, "optin_timeouts")
	db, err := sql.Open("pgx", scopedURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	holder, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if _, err := holder.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, postgresInitializationLock); err != nil {
		t.Fatal(err)
	}
	const held = 1500 * time.Millisecond
	released := make(chan error, 1)
	go func() {
		time.Sleep(held)
		_, err := holder.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, postgresInitializationLock)
		released <- err
	}()
	started := time.Now()
	store, err := NewPostgresStore(scopedURL, StoreConnectionOptions{
		LockTimeout:           200 * time.Millisecond,
		StatementTimeout:      200 * time.Millisecond,
		InitializationTimeout: time.Minute,
	}, false)
	if err != nil {
		t.Fatalf("NewPostgresStore with opt-in timeouts below the peer's hold: %v", err)
	}
	defer store.Close()
	if err := <-released; err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(started); waited < held-100*time.Millisecond {
		t.Fatalf("initialized after %v, before the peer released its lock after %v", waited, held)
	}
	// The opt-in timeouts still apply to the store's ordinary sessions.
	var lockTimeout, statementTimeout string
	if err := store.db.QueryRow(`SELECT current_setting('lock_timeout'), current_setting('statement_timeout')`).Scan(&lockTimeout, &statementTimeout); err != nil {
		t.Fatal(err)
	}
	if lockTimeout != "200ms" || statementTimeout != "200ms" {
		t.Fatalf("pool session timeouts = %s / %s, want 200ms / 200ms", lockTimeout, statementTimeout)
	}
}

type lockedWriter struct {
	buffer *bytes.Buffer
	mu     *sync.Mutex
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buffer.Write(p)
}
