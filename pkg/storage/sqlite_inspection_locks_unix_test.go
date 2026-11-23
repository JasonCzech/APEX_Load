//go:build unix

package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The writer-lock probe, and the corrupt decision with another process
// holding the database open: an idle reader is no evidence (a damaged
// database is refused as corrupt at once), a writer is (a healthy database
// is never refused while it writes).

const sqliteLockChildEnv = "APEXLOAD_TEST_SQLITE_LOCK_HOLDER"

// TestSQLiteLockHolderChildProcess holds the database the parent names until
// its stop file exists. MODE:
//   - wal-idle: an idle WAL connection after one read;
//   - wal-write: an open WAL write transaction;
//   - rollback-read: an open read transaction in a rollback-journal database;
//   - rollback-write: an open rollback-journal write transaction (RESERVED);
//   - rollback-churn: rollback-journal write transactions one after another.
func TestSQLiteLockHolderChildProcess(t *testing.T) {
	path := os.Getenv(sqliteLockChildEnv)
	if path == "" {
		t.Skip("child process of the lock-probe tests")
	}
	mode, stop, ready := os.Getenv(sqliteLockChildEnv+"_MODE"), os.Getenv(sqliteLockChildEnv+"_STOP"), os.Getenv(sqliteLockChildEnv+"_READY")
	dsn := path + "?_pragma=busy_timeout(5000)"
	if strings.HasPrefix(mode, "rollback") {
		dsn += "&_pragma=journal_mode(DELETE)"
	}
	raw, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	stopped := func() bool { _, err := os.Stat(stop); return err == nil }
	var tx *sql.Tx
	switch mode {
	case "wal-idle":
		var v int
		if err := raw.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
			t.Fatal(err)
		}
	case "rollback-read":
		if tx, err = raw.Begin(); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master`).Scan(&n); err != nil {
			t.Fatal(err)
		}
	case "wal-write", "rollback-write":
		if tx, err = raw.Begin(); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('held', 'x', CURRENT_TIMESTAMP)`); err != nil {
			t.Fatal(err)
		}
	case "rollback-churn":
		for i := 0; !stopped(); i++ {
			if _, err := raw.Exec(`INSERT OR REPLACE INTO app_settings (key, value, updated_at) VALUES (?, hex(randomblob(2000)), CURRENT_TIMESTAMP)`, fmt.Sprintf("c%d", i%200)); err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				_ = os.WriteFile(ready, nil, 0o600)
			}
		}
		return
	default:
		t.Fatalf("unknown mode %q", mode)
	}
	_ = os.WriteFile(ready, nil, 0o600)
	for !stopped() {
		time.Sleep(20 * time.Millisecond)
	}
	if tx != nil {
		_ = tx.Rollback()
	}
}

// startSQLiteLockHolder starts the child in mode and returns its stop.
func startSQLiteLockHolder(t *testing.T, path, mode string) func() {
	t.Helper()
	dir := t.TempDir()
	stop, ready := filepath.Join(dir, "stop"), filepath.Join(dir, "ready")
	cmd := exec.Command(os.Args[0], "-test.run=^TestSQLiteLockHolderChildProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), sqliteLockChildEnv+"="+path, sqliteLockChildEnv+"_MODE="+mode,
		sqliteLockChildEnv+"_STOP="+stop, sqliteLockChildEnv+"_READY="+ready)
	out := &strings.Builder{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stopFn := func() {
		if !stopped {
			stopped = true
			_ = os.WriteFile(stop, nil, 0o600)
			_ = cmd.Wait()
		}
	}
	t.Cleanup(stopFn)
	for deadline := time.Now().Add(20 * time.Second); ; {
		if _, err := os.Stat(ready); err == nil {
			return stopFn
		}
		if time.Now().After(deadline) {
			t.Fatalf("lock holder (%s) never ready: %s", mode, out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The probe sees another process's write transaction (WAL and rollback),
// not its idle connection or read transaction, and nothing once it stops.
func TestLockProbeSeesWritersNotIdleReaders(t *testing.T) {
	for mode, wantHeld := range map[string]bool{"wal-idle": false, "wal-write": true, "rollback-read": false, "rollback-write": true} {
		t.Run(mode, func(t *testing.T) {
			path := baselineDatabaseWith(t)
			if strings.HasPrefix(mode, "rollback") {
				rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
			}
			if sqliteLockHeldElsewhere(path) {
				t.Fatal("a lock is reported with no other process")
			}
			stop := startSQLiteLockHolder(t, path, mode)
			if held := sqliteLockHeldElsewhere(path); held != wantHeld {
				t.Fatalf("%s: lock held = %t, want %t", mode, held, wantHeld)
			}
			stop()
			if sqliteLockHeldElsewhere(path) {
				t.Fatal("a lock is still reported after the other process stopped")
			}
		})
	}
}

// A damaged database another process merely has open (an idle WAL
// connection, a rollback-mode read transaction) is refused as corrupt at
// once, offering Start fresh.
func TestCorruptDatabaseWithAnIdleReaderIsRefusedAsCorrupt(t *testing.T) {
	for _, mode := range []string{"wal-idle", "rollback-read"} {
		t.Run(mode, func(t *testing.T) {
			path := baselineDatabaseWith(t)
			if mode == "rollback-read" {
				rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
			}
			overwriteDatabaseBytes(t, path, 4096, 4096*8)
			startSQLiteLockHolder(t, path, mode)
			wantCorruptRefusalSoon(t, path)
		})
	}
}

// A healthy baseline database another process keeps writing is never
// refused (as corrupt or anything else) by the inspection, in WAL or a
// rollback journal mode.
func TestHealthyDatabaseWithALiveWriterIsNeverRefused(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a writer process")
	}
	for _, mode := range []string{"wal", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			path := baselineDatabaseWith(t)
			if mode == "rollback" {
				rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`)
				startSQLiteLockHolder(t, path, "rollback-churn")
			} else {
				dir := t.TempDir()
				stop, ready := filepath.Join(dir, "stop"), filepath.Join(dir, "ready")
				cmd := exec.Command(os.Args[0], "-test.run=^TestSQLiteWALWriterChildProcess$", "-test.count=1")
				cmd.Env = append(os.Environ(), sqliteWriterChildEnv+"="+path, sqliteWriterChildEnv+"_STOP="+stop,
					sqliteWriterChildEnv+"_READY="+ready, sqliteWriterChildEnv+"_MODE=churn")
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.WriteFile(stop, nil, 0o600); _ = cmd.Wait() })
				for deadline := time.Now().Add(20 * time.Second); ; {
					if _, err := os.Stat(ready); err == nil {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("writer never started")
					}
					time.Sleep(20 * time.Millisecond)
				}
			}
			runs := 0
			for end := time.Now().Add(2 * time.Second); time.Now().Before(end); runs++ {
				_, err := inspectSQLiteFileBeforeOpening(path)
				var refusal *SchemaRefusalError
				if errors.As(err, &refusal) {
					t.Fatalf("inspection %d of a healthy database being written was refused: %v", runs, err)
				}
				if err != nil {
					t.Fatalf("inspection %d: %v", runs, err)
				}
			}
		})
	}
}
