package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
	_ "modernc.org/sqlite"
)

var startFreshTime = time.Date(2026, 11, 22, 18, 4, 5, 0, time.FixedZone("EST", -5*3600))

func writeDatabaseFiles(t *testing.T, dir string, names ...string) string {
	t.Helper()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("contents of "+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "apexload.db")
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestMoveAsidePreBaselineDatabaseRenamesTheDatabaseAndSidecars(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal", "apexload.db-shm")
	moved, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "apexload.pre-baseline-20261122T230405Z.db")
	if len(moved) != 3 || moved[0] != want || moved[1] != want+"-wal" || moved[2] != want+"-shm" {
		t.Fatalf("moved = %q, want the database under %s first, then its sidecars", moved, want)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if got := readFile(t, want+suffix); got != "contents of apexload.db"+suffix {
			t.Fatalf("%s holds %q", want+suffix, got)
		}
		if _, err := os.Lstat(db + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s is still there: %v", db+suffix, err)
		}
	}
}

func TestMoveAsidePreBaselineDatabaseWithoutSidecars(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db")
	moved, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if err != nil {
		t.Fatal(err)
	}
	if len(moved) != 1 || readFile(t, moved[0]) != "contents of apexload.db" {
		t.Fatalf("moved = %q", moved)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(moved[0] + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a sidecar %s appeared: %v", moved[0]+suffix, err)
		}
	}
}

// An earlier Start fresh in the same second (or any file of that name) is
// never overwritten: the next free numbered name is used.
func TestMoveAsidePreBaselineDatabaseNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	taken := "apexload.pre-baseline-20261122T230405Z.db"
	db := writeDatabaseFiles(t, dir, "apexload.db", taken, "apexload.pre-baseline-20261122T230405Z-2.db-wal")
	moved, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "apexload.pre-baseline-20261122T230405Z-3.db"); moved[0] != want {
		t.Fatalf("moved to %s, want %s", moved[0], want)
	}
	if got := readFile(t, filepath.Join(dir, taken)); got != "contents of "+taken {
		t.Fatalf("the existing %s was overwritten: %q", taken, got)
	}
}

// A failure partway (here, moving the database file after its -wal moved)
// moves back what moved: the old database is left in place, whole.
func TestMoveAsidePreBaselineDatabaseFailureLeavesTheOldFilesInPlace(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	previous, previousRename := linkDatabaseFile, renameDatabaseFile
	t.Cleanup(func() { linkDatabaseFile, renameDatabaseFile = previous, previousRename })
	linkDatabaseFile = func(from, to string) error {
		if from == db {
			return errors.New("injected failure")
		}
		return previous(from, to)
	}
	renameDatabaseFile = func(from, to string) error {
		if from == db {
			return errors.New("injected failure")
		}
		return previousRename(from, to)
	}
	if _, err := moveAsidePreBaselineDatabase(db, startFreshTime); err == nil || !strings.Contains(err.Error(), "injected failure") {
		t.Fatalf("move = %v, want the injected failure", err)
	}
	for _, name := range []string{"apexload.db", "apexload.db-wal"} {
		if got := readFile(t, filepath.Join(dir, name)); got != "contents of "+name {
			t.Fatalf("%s after the failed move holds %q", name, got)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("the failed move left extra files: %v", entries)
	}
}

func TestMoveAsidePreBaselineDatabaseNeedsTheDatabaseFile(t *testing.T) {
	if _, err := moveAsidePreBaselineDatabase(filepath.Join(t.TempDir(), "apexload.db"), startFreshTime); err == nil {
		t.Fatal("moved a database that does not exist")
	}
}

func TestStartupRefusalOffersStartFreshOnlyWhereItHelps(t *testing.T) {
	database := writeDatabaseFiles(t, t.TempDir(), "apexload.db")
	for cause, wantFresh := range map[storage.SchemaRefusalCause]bool{
		storage.SchemaRefusalPreBaseline:         true,
		storage.SchemaRefusalFingerprintMismatch: true,
		storage.SchemaRefusalTablesWithoutLedger: true,
		storage.SchemaRefusalNewerBuild:          false,
		storage.SchemaRefusalHotJournal:          false,
		storage.SchemaRefusalIncompleteBaseline:  true,
		storage.SchemaRefusalCorrupt:             true,
	} {
		lifecycle := newDesktopControllerLifecycle()
		lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: cause, Where: "this SQLite database", Detail: "detail", Remedy: "remedy"}, database)
		refusal := lifecycle.GetStartupRefusal()
		if refusal == nil || refusal.CanStartFresh != wantFresh || refusal.Cause != string(cause) {
			t.Fatalf("%s refusal = %+v, want Start fresh %t", cause, refusal, wantFresh)
		}
		if cause == storage.SchemaRefusalPreBaseline && !strings.Contains(refusal.Message, "predates the new APEX Load database schema") {
			t.Fatalf("pre-baseline message = %q", refusal.Message)
		}
		if cause == storage.SchemaRefusalNewerBuild && (strings.Contains(refusal.Message, "Start fresh") || !strings.Contains(refusal.Message, "newer version")) {
			t.Fatalf("newer-build message = %q", refusal.Message)
		}
	}
	// A database outside the app data folder is never moved aside.
	lifecycle := newDesktopControllerLifecycle()
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline}, "")
	if lifecycle.GetStartupRefusal().CanStartFresh {
		t.Fatal("Start fresh offered for a database outside the app data folder")
	}
}

// A database path that is a symbolic link is not a private regular file:
// Start fresh is not offered, and the move refuses it, leaving the link and
// the database it points to (and that database's -wal) in place.
func TestStartFreshIsNotOfferedForASymlinkedDatabase(t *testing.T) {
	elsewhere := t.TempDir()
	target := writeDatabaseFiles(t, elsewhere, "apexload.db", "apexload.db-wal")
	db := filepath.Join(t.TempDir(), "apexload.db")
	if err := os.Symlink(target, db); err != nil {
		t.Skip(err)
	}
	lifecycle := newDesktopControllerLifecycle()
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline}, db)
	if lifecycle.GetStartupRefusal().CanStartFresh {
		t.Fatal("Start fresh offered for a symbolic link")
	}
	if _, err := moveAsidePreBaselineDatabase(db, startFreshTime); err == nil {
		t.Fatal("moved a symbolic link aside")
	}
	if info, err := os.Lstat(db); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link changed: %v, %v", info, err)
	}
	if got := readFile(t, target+"-wal"); got != "contents of apexload.db-wal" {
		t.Fatalf("the linked database's -wal changed: %q", got)
	}
}

// On a file system without hard links the move falls back to a rename after
// checking the new name is free, and never overwrites.
func TestMoveAsideFallsBackToRenameWithoutHardLinks(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	previous := linkDatabaseFile
	t.Cleanup(func() { linkDatabaseFile = previous })
	linkDatabaseFile = func(string, string) error { return errors.New("operation not supported") }
	moved, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, moved[0]); got != "contents of apexload.db" {
		t.Fatalf("moved database holds %q", got)
	}
	if _, err := os.Lstat(db); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the old name is still there: %v", err)
	}
	if err := moveDatabaseFile(moved[1], moved[0]); err == nil {
		t.Fatal("the fallback overwrote an existing file")
	}
}

// A database whose name does not end in .db keeps its name before the
// suffix.
func TestMoveAsideDatabaseWithoutADBSuffix(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "apexload.sqlite")
	if err := os.WriteFile(db, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	moved, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if err != nil || moved[0] != filepath.Join(dir, "apexload.sqlite.pre-baseline-20261122T230405Z.db") {
		t.Fatalf("moved = %q, %v", moved, err)
	}
}

// End to end: a database an earlier build created in the app data folder is
// refused before the window state is restored, and Start fresh moves it
// aside (keeping its rows), starts the engine and restores the window state.
func TestStartFreshEndToEndRestoresTheWindowState(t *testing.T) {
	appData := t.TempDir()
	t.Setenv("APEXLOAD_DESKTOP_APP_DATA", appData)
	t.Setenv("APEXLOAD_DB", "")
	t.Setenv("APEXLOAD_STORE", "")
	t.Setenv("APEXLOAD_DATABASE_URL", "")
	old, err := sql.Open("sqlite", filepath.Join(appData, "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT, fingerprint TEXT, applied_at DATETIME);
		INSERT INTO schema_migrations VALUES (70, 'old', 'x', CURRENT_TIMESTAMP);
		CREATE TABLE tests (id TEXT PRIMARY KEY); INSERT INTO tests VALUES ('keep-me');`); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()

	lifecycle := newDesktopControllerLifecycle()
	restores := 0
	setup := desktopControllerSetup{Capability: "cap", RecorderProxyToken: "tok", BeforeServerPublication: func() { restores++ }}
	if lifecycle.initializeController(context.Background(), setup) {
		t.Fatal("the earlier build's database was not refused")
	}
	if refusal := lifecycle.GetStartupRefusal(); refusal == nil || !refusal.CanStartFresh || restores != 0 {
		t.Fatalf("refusal = %+v, restores = %d", refusal, restores)
	}
	result, err := lifecycle.startFresh(context.Background())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		lifecycle.shutdownController(ctx, desktopShutdownHooks{})
	})
	if err != nil || result.StartError != "" {
		t.Fatalf("startFresh = %+v, %v", result, err)
	}
	moved, err := sql.Open("sqlite", result.MovedTo[0])
	if err != nil {
		t.Fatal(err)
	}
	defer moved.Close()
	var kept string
	if err := moved.QueryRow(`SELECT id FROM tests`).Scan(&kept); err != nil || kept != "keep-me" {
		t.Fatalf("the moved database lost its rows: %q %v", kept, err)
	}
	if restores != 1 {
		t.Fatalf("the window state was restored %d times in the Start fresh session, want once", restores)
	}
}

func TestStartFreshIsRefusedWithoutARefusedDatabase(t *testing.T) {
	lifecycle := newDesktopControllerLifecycle()
	if _, err := lifecycle.startFresh(context.Background()); err == nil {
		t.Fatal("Start fresh ran without a refused database")
	}
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db")
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalNewerBuild}, db)
	if _, err := lifecycle.startFresh(context.Background()); err == nil {
		t.Fatal("Start fresh ran for a database a newer build created")
	}
	if got := readFile(t, db); got != "contents of apexload.db" {
		t.Fatalf("the refused database changed: %q", got)
	}
}
