//go:build unix

package storage

import (
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const sqliteOpenCloseWriterEnv = "APEXLOAD_TEST_OPEN_CLOSE_WRITER"

// TestSQLiteOpenCloseWriterChildProcess opens the database the parent names,
// writes, then VACUUMs (MODE vacuum) or creates and drops a table (MODE
// ddl), and closes it (the -wal disappears), over and over until its stop
// file exists.
func TestSQLiteOpenCloseWriterChildProcess(t *testing.T) {
	path := os.Getenv(sqliteOpenCloseWriterEnv)
	if path == "" {
		t.Skip("child process of TestInspectionAgainstAnOpenCloseWriter")
	}
	stop, ready, mode := os.Getenv(sqliteOpenCloseWriterEnv+"_STOP"), os.Getenv(sqliteOpenCloseWriterEnv+"_READY"), os.Getenv(sqliteOpenCloseWriterEnv+"_MODE")
	for i := 0; ; i++ {
		if _, err := os.Stat(stop); err == nil {
			return
		}
		raw, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=wal_autocheckpoint(5)")
		if err != nil {
			t.Fatal(err)
		}
		raw.SetMaxOpenConns(1)
		for j := 0; j < 20; j++ {
			if _, err := raw.Exec(`INSERT OR REPLACE INTO app_settings (key, value, updated_at) VALUES (?, hex(randomblob(3000)), CURRENT_TIMESTAMP)`, fmt.Sprintf("k%d", (i*20+j)%300)); err != nil {
				t.Fatal(err)
			}
		}
		switch mode {
		case "vacuum":
			if _, err := raw.Exec(`VACUUM`); err != nil {
				t.Fatal(err)
			}
		case "ddl":
			for _, statement := range []string{`CREATE TABLE IF NOT EXISTS zz_tmp(x)`, `DROP TABLE zz_tmp`} {
				if _, err := raw.Exec(statement); err != nil {
					t.Fatal(err)
				}
			}
		}
		_ = raw.Close()
		if i == 0 {
			_ = os.WriteFile(ready, nil, 0o600)
		}
	}
}

// A healthy database another process keeps opening, rewriting (VACUUM, or
// a table created and dropped) and closing, so its -wal comes and goes: no
// inspection fails or refuses.
func TestInspectionAgainstAnOpenCloseWriter(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a writer process")
	}
	for _, mode := range []string{"vacuum", "ddl"} {
		t.Run(mode, func(t *testing.T) {
			path := baselineDatabaseWith(t)
			dir := t.TempDir()
			stop, ready := filepath.Join(dir, "stop"), filepath.Join(dir, "ready")
			cmd := exec.Command(os.Args[0], "-test.run=^TestSQLiteOpenCloseWriterChildProcess$", "-test.count=1")
			cmd.Env = append(os.Environ(), sqliteOpenCloseWriterEnv+"="+path, sqliteOpenCloseWriterEnv+"_STOP="+stop,
				sqliteOpenCloseWriterEnv+"_READY="+ready, sqliteOpenCloseWriterEnv+"_MODE="+mode)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.WriteFile(stop, nil, 0o600); _ = cmd.Wait() }()
			for deadline := time.Now().Add(20 * time.Second); ; {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("writer never started")
				}
				time.Sleep(10 * time.Millisecond)
			}
			failures, runs := map[string]int{}, 0
			for end := time.Now().Add(3 * time.Second); time.Now().Before(end); runs++ {
				if _, err := inspectSQLiteFileBeforeOpening(path); err != nil {
					failures[err.Error()]++
				}
			}
			if len(failures) != 0 {
				t.Fatalf("%d inspections of a healthy database: failures %v", runs, failures)
			}
		})
	}
}
