package storage

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Starts in separate processes: several at once on one file, and one killed
// mid-build. The child is this test binary running TestSQLiteStartChildProcess.

const (
	sqliteStartChildPathEnv   = "APEXLOAD_TEST_START_CHILD_PATH"
	sqliteStartChildHangAtEnv = "APEXLOAD_TEST_START_CHILD_HANG_AT"
)

// TestSQLiteStartChildProcess opens the database the parent names; with a
// hang step it stops there for good, so the parent can kill it mid-build.
func TestSQLiteStartChildProcess(t *testing.T) {
	path := os.Getenv(sqliteStartChildPathEnv)
	if path == "" {
		t.Skip("child process of TestMultiProcessStarts and TestStartAfterAProcessKilledMidBuild")
	}
	if step := os.Getenv(sqliteStartChildHangAtEnv); step != "" {
		baselineBuildTestHook = func(label string) error {
			if label == step {
				_ = os.WriteFile(path+".reached", nil, 0o600)
				time.Sleep(time.Hour)
			}
			return nil
		}
	}
	store, err := NewSQLiteStore(path)
	if err != nil {
		fmt.Println("CHILD-ERROR:", err)
		os.Exit(3)
	}
	_ = store.Close()
}

func sqliteStartChild(path, hangAt string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run", "^TestSQLiteStartChildProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), sqliteStartChildPathEnv+"="+path, sqliteStartChildHangAtEnv+"="+hangAt)
	return cmd
}

func requireOneBaselineRow(t *testing.T, path string) {
	t.Helper()
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("later start: %v", err)
	}
	status, err := store.SchemaStatus()
	_ = store.Close()
	if err != nil || len(status.Applied) != len(schemaReleasesFor(storeDialectSQLite)) {
		t.Fatalf("ledger = %#v, %v", status, err)
	}
}

func TestMultiProcessStarts(t *testing.T) {
	if testing.Short() {
		t.Skip("starts child processes")
	}
	for name, prepare := range map[string]func(t *testing.T, path string){
		"new file": func(*testing.T, string) {},
		"rollback-journal file with another application's table": func(t *testing.T, path string) {
			rawSQLiteExec(t, path, `PRAGMA journal_mode=DELETE`, `CREATE TABLE operator_notes (note TEXT)`)
		},
		"zero-byte file": func(t *testing.T, path string) { _ = os.WriteFile(path, nil, 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			for round := range 3 {
				path := filepath.Join(t.TempDir(), "multi.db")
				prepare(t, path)
				var cmds []*exec.Cmd
				outputs := make([]*strings.Builder, 4)
				for i := range 4 {
					cmd := sqliteStartChild(path, "")
					outputs[i] = &strings.Builder{}
					cmd.Stdout, cmd.Stderr = outputs[i], outputs[i]
					if err := cmd.Start(); err != nil {
						t.Fatal(err)
					}
					cmds = append(cmds, cmd)
				}
				for i, cmd := range cmds {
					if err := cmd.Wait(); err != nil {
						t.Errorf("round %d child %d: %v\n%s", round, i, err, outputs[i].String())
					}
				}
				requireOneBaselineRow(t, path)
			}
		})
	}
}

func TestStartAfterAProcessKilledMidBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("starts child processes")
	}
	for _, step := range []string{"table users", "default project", "schema_migrations"} {
		t.Run(step, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "killed.db")
			cmd := sqliteStartChild(path, step)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(60 * time.Second)
			for {
				if _, err := os.Stat(path + ".reached"); err == nil {
					break
				}
				if time.Now().After(deadline) {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
					t.Fatal("the child never reached the step")
				}
				time.Sleep(20 * time.Millisecond)
			}
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			_ = os.Remove(path + ".reached")
			requireOneBaselineRow(t, path)
		})
	}
}
