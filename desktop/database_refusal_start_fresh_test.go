package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
	_ "modernc.org/sqlite"
)

func copyTestFile(t *testing.T, from, to string) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

// A pre-baseline database in rollback-journal mode with a hot -journal is
// refused as pre_baseline (decided on a rolled-back copy), so Start fresh is
// offered. Start fresh moves the -journal with the database: none is left at
// the old path for the new database to inherit, and the moved database,
// opened, rolls its unfinished transaction back.
func TestStartFreshMovesAHotJournalWithTheDatabase(t *testing.T) {
	src := filepath.Join(t.TempDir(), "apexload.db")
	db, err := sql.Open("sqlite", "file:"+src+"?_pragma=journal_mode(DELETE)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	for _, statement := range []string{
		`CREATE TABLE schema_backfills (name TEXT PRIMARY KEY)`,
		`CREATE TABLE filler (id INTEGER PRIMARY KEY, v TEXT)`,
		`INSERT INTO schema_backfills VALUES ('old')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3000; i++ {
		if _, err := db.Exec(`INSERT INTO filler (v) VALUES (?)`, strings.Repeat("a", 200)); err != nil {
			t.Fatal(err)
		}
	}
	for _, statement := range []string{`PRAGMA cache_size = 2`, `BEGIN`} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE filler SET v = ?`, strings.Repeat("b", 200)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "apexload.db")
	copyTestFile(t, src, path)
	copyTestFile(t, src+"-journal", path+"-journal")
	_, _ = db.Exec(`ROLLBACK`)
	_ = db.Close()

	_, err = storage.NewSQLiteStore(path)
	var refusal *storage.SchemaRefusalError
	if !errors.As(err, &refusal) || !refusal.StartsFreshInstead() {
		t.Fatalf("start = %v, want a refusal offering Start fresh", err)
	}
	moved, err := moveAsidePreBaselineDatabase(path, startFreshTime)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + "-journal"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the hot journal stayed at the old path: %v", err)
	}
	if _, err := os.Stat(moved[0] + "-journal"); err != nil {
		t.Fatalf("the hot journal did not move with the database: %v (moved %q)", err, moved)
	}
	check, err := sql.Open("sqlite", moved[0])
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	var integrity string
	var unfinished int
	if err := check.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("moved database integrity = %q, %v", integrity, err)
	}
	if err := check.QueryRow(`SELECT COUNT(*) FROM filler WHERE v LIKE 'b%'`).Scan(&unfinished); err != nil || unfinished != 0 {
		t.Fatalf("the moved database kept %d rows of the unfinished transaction (%v)", unfinished, err)
	}
}

// An existing -journal at a Start fresh name is a collision like the others:
// the move picks the next name and overwrites nothing.
func TestMoveAsideAvoidsAJournalAtTheNewName(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-journal")
	taken := filepath.Join(dir, "apexload.pre-baseline-20261122T230405Z.db-journal")
	if err := os.WriteFile(taken, []byte("someone else's"), 0o600); err != nil {
		t.Fatal(err)
	}
	moved, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if err != nil {
		t.Fatal(err)
	}
	if moved[0] == strings.TrimSuffix(taken, "-journal") {
		t.Fatalf("moved onto a name whose -journal exists: %q", moved)
	}
	if got := readFile(t, taken); got != "someone else's" {
		t.Fatalf("the existing -journal was overwritten: %q", got)
	}
	if got := readFile(t, moved[0]+"-journal"); got != "contents of apexload.db-journal" {
		t.Fatalf("moved -journal holds %q", got)
	}
}

// A shutdown that begins while Start fresh is moving the files makes it stop
// before replacing the initialisation channel: the channel the shutdown
// published stays closed, and the result says APEX Load is shutting down.
// Without the re-check Start fresh would install an open channel nobody
// closes.
func TestShutdownDuringStartFreshStopsBeforeANewStart(t *testing.T) {
	appData := t.TempDir()
	t.Setenv("APEXLOAD_DESKTOP_APP_DATA", appData)
	t.Setenv("APEXLOAD_DB", "")
	t.Setenv("APEXLOAD_STORE", "")
	t.Setenv("APEXLOAD_DATABASE_URL", "")
	db := filepath.Join(appData, "apexload.db")
	if err := os.WriteFile(db, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	lifecycle := newDesktopControllerLifecycle()
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline}, db)
	lifecycle.retrySetup = desktopControllerSetup{Capability: "cap", RecorderProxyToken: strings.Repeat("t", 40)}
	lifecycle.publishInitialisation()

	shutdownDone := make(chan struct{})
	previous := linkDatabaseFile
	t.Cleanup(func() { linkDatabaseFile = previous })
	started := false
	linkDatabaseFile = func(from, to string) error {
		if !started {
			started = true
			begun := make(chan struct{})
			go func() {
				defer close(shutdownDone)
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				lifecycle.shutdownController(ctx, desktopShutdownHooks{Begin: func() { close(begun) }})
			}()
			<-begun
		}
		return previous(from, to)
	}
	result, err := lifecycle.startFresh(context.Background())
	if err != nil || result.StartError != "APEX Load is shutting down" || len(result.MovedTo) == 0 {
		t.Fatalf("startFresh = %+v, %v, want the files moved and a shutting-down result", result, err)
	}
	select {
	case <-shutdownDone:
	case <-time.After(10 * time.Second):
		t.Fatal("the shutdown did not finish")
	}
	lifecycle.lifecycleMu.RLock()
	initialised, server, store := lifecycle.initialised, lifecycle.server, lifecycle.store
	lifecycle.lifecycleMu.RUnlock()
	select {
	case <-initialised:
	default:
		t.Fatal("Start fresh replaced the initialisation channel during a shutdown, and nobody closes it")
	}
	if server != nil || store != nil {
		t.Fatalf("a server or store was published after the shutdown: %v %v", server, store)
	}
}

// The refusal details never name the Start fresh button when the screen
// does not show it.
func TestRefusalDetailsOmitStartFreshWithoutTheButton(t *testing.T) {
	database := writeDatabaseFiles(t, t.TempDir(), "apexload.db")
	remedy := "Point the controller at a new, empty SQLite database file (APEXLOAD_DB)" + storage.StartFreshRemedyClause + "."
	for name, record := range map[string]struct {
		cause storage.SchemaRefusalCause
		path  string
		fresh bool
	}{
		"offered":                   {storage.SchemaRefusalPreBaseline, database, true},
		"outside the app data":      {storage.SchemaRefusalPreBaseline, "", false},
		"not a Start fresh refusal": {storage.SchemaRefusalNewerBuild, database, false},
	} {
		lifecycle := newDesktopControllerLifecycle()
		lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: record.cause, Where: "this SQLite database", Detail: "detail", Remedy: remedy}, record.path)
		refusal := lifecycle.GetStartupRefusal()
		if refusal.CanStartFresh != record.fresh {
			t.Fatalf("%s: CanStartFresh = %t", name, refusal.CanStartFresh)
		}
		if mentions := strings.Contains(refusal.Detail, "Start fresh"); mentions != record.fresh {
			t.Fatalf("%s: details %q mention Start fresh = %t, button shown = %t", name, refusal.Detail, mentions, record.fresh)
		}
		if !strings.Contains(refusal.Detail, "(APEXLOAD_DB)") {
			t.Fatalf("%s: details lost the rest of the remedy: %q", name, refusal.Detail)
		}
	}
}

// The database file's move (the last) fails, and moving the -wal back fails
// too: the error names the -wal under its new name, and Start fresh never
// says the old database was left in place.
func TestFailedUndoNamesTheFilesLeftUnderTheirNewNames(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal", "apexload.db-shm", "apexload.db-journal")
	previousLink, previousRename := linkDatabaseFile, renameDatabaseFile
	t.Cleanup(func() { linkDatabaseFile, renameDatabaseFile = previousLink, previousRename })
	fail := func(from, to string) bool {
		return from == db || (strings.HasSuffix(from, "-wal") && to == db+"-wal")
	}
	linkDatabaseFile = func(from, to string) error {
		if fail(from, to) {
			return errors.New("injected failure")
		}
		return previousLink(from, to)
	}
	renameDatabaseFile = func(from, to string) error {
		if fail(from, to) {
			return errors.New("injected failure")
		}
		return previousRename(from, to)
	}
	_, err := moveAsidePreBaselineDatabase(db, startFreshTime)
	if err == nil {
		t.Fatal("the move succeeded")
	}
	if _, statErr := os.Stat(db + "-wal"); statErr == nil {
		t.Fatal("setup: the -wal was moved back")
	}
	if !errors.Is(err, errMoveAsidePartlyUndone) || !strings.Contains(err.Error(), db+"-wal (still named") ||
		!strings.Contains(err.Error(), "pre-baseline") || !strings.Contains(err.Error(), "moved back") {
		t.Fatalf("the -wal stayed under its new name but the error says %q", err)
	}
	for _, sidecar := range []string{"-shm", "-journal"} {
		if got := readFile(t, db+sidecar); got != "contents of apexload.db"+sidecar {
			t.Fatalf("%s was not moved back: %q", sidecar, got)
		}
	}

}

// After a Start fresh whose undo failed, the button is off for the session
// and a second click is refused (it would move the database to another
// name than its stuck -wal); a later start does not offer it either while a
// file is stuck under its new name, and says which.
func TestStartFreshIsOffAfterAPartlyUndoneMove(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	previousLink, previousRename := linkDatabaseFile, renameDatabaseFile
	t.Cleanup(func() { linkDatabaseFile, renameDatabaseFile = previousLink, previousRename })
	failing := true
	fail := func(from, to string) bool {
		return failing && (from == db || (strings.HasSuffix(from, "-wal") && to == db+"-wal"))
	}
	linkDatabaseFile = func(from, to string) error {
		if fail(from, to) {
			return errors.New("injected failure")
		}
		return previousLink(from, to)
	}
	renameDatabaseFile = func(from, to string) error {
		if fail(from, to) {
			return errors.New("injected failure")
		}
		return previousRename(from, to)
	}
	lifecycle := newDesktopControllerLifecycle()
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline, Remedy: "r" + storage.StartFreshRemedyClause}, db)
	if _, err := lifecycle.startFresh(context.Background()); !errors.Is(err, errMoveAsidePartlyUndone) || strings.Contains(err.Error(), "left in place") {
		t.Fatalf("setup: startFresh = %v", err)
	}
	refusal := lifecycle.GetStartupRefusal()
	if refusal == nil || refusal.CanStartFresh || len(refusal.StuckFiles) != 1 || refusal.StuckFiles[0].Original != db+"-wal" ||
		!strings.Contains(refusal.StuckFiles[0].Current, ".pre-baseline-") || !strings.Contains(refusal.Message, "quit and reopen APEX Load") ||
		strings.Contains(refusal.Remedy, storage.StartFreshRemedyClause) {
		t.Fatalf("after a partly undone move the screen shows %+v", refusal)
	}
	failing = false
	if _, err := lifecycle.startFresh(context.Background()); err == nil {
		t.Fatal("a second Start fresh ran after a partly undone move")
	}
	if got := readFile(t, db); got != "contents of apexload.db" {
		t.Fatalf("the database moved away from its stuck -wal: %q", got)
	}
	restarted := newDesktopControllerLifecycle()
	restarted.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline}, db)
	if refusal := restarted.GetStartupRefusal(); refusal.CanStartFresh || len(refusal.StuckFiles) != 1 || !strings.Contains(refusal.Message, startFreshStuckMarkerPath(db)) {
		t.Fatalf("a later start while the -wal is stuck under its new name: %+v", refusal)
	}
}

// A hot journal in a read-only folder: the copy fails because the folder is
// read-only, and the screen says so, not that free space is short.
func TestHotJournalInAReadOnlyFolderIsNotAFreeSpaceProblem(t *testing.T) {
	src := filepath.Join(t.TempDir(), "apexload.db")
	db, err := sql.Open("sqlite", "file:"+src+"?_pragma=journal_mode(DELETE)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	for _, statement := range []string{`CREATE TABLE schema_backfills (name TEXT PRIMARY KEY)`, `CREATE TABLE filler (id INTEGER PRIMARY KEY, v TEXT)`} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3000; i++ {
		if _, err := db.Exec(`INSERT INTO filler (v) VALUES (?)`, strings.Repeat("a", 200)); err != nil {
			t.Fatal(err)
		}
	}
	for _, statement := range []string{`PRAGMA cache_size = 2`, `BEGIN`} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE filler SET v = ?`, strings.Repeat("b", 200)); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "apexload.db")
	copyTestFile(t, src, path)
	copyTestFile(t, src+"-journal", path+"-journal")
	_, _ = db.Exec(`ROLLBACK`)
	_ = db.Close()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	_, err = storage.NewSQLiteStore(path)
	var refusal *storage.SchemaRefusalError
	if !errors.As(err, &refusal) || refusal.Cause != storage.SchemaRefusalHotJournal {
		t.Fatalf("start = %v, want hot_journal", err)
	}
	if refusal.Reason != storage.SchemaRefusalReasonCopyFailed || strings.Contains(refusal.Detail, "free space") {
		t.Fatalf("refusal = %+v, want a failed copy that does not mention free space", refusal)
	}
	if msg := desktopRefusalMessage(refusal); strings.Contains(msg, "free space") || !strings.Contains(msg, "writable") {
		t.Fatalf("a read-only folder is reported as: %q", msg)
	}
}

// A desktop app on PostgreSQL gets schema advice, never APEXLOAD_DB or the
// app data folder.
func TestPostgresRefusalGivesSchemaAdviceNotSQLiteAdvice(t *testing.T) {
	lifecycle := newDesktopControllerLifecycle()
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline, Backend: "postgres", Where: `PostgreSQL schema "apexload"`,
		Detail: "d", Remedy: "Point the controller at a new, empty PostgreSQL database, or an empty schema of one (search_path in APEXLOAD_DATABASE_URL)."}, "")
	msg := lifecycle.GetStartupRefusal().Message
	if strings.Contains(msg, "APEXLOAD_DB ") || strings.Contains(msg, "app data folder") || strings.Contains(msg, "local database") ||
		!strings.Contains(msg, "APEXLOAD_DATABASE_URL") || !strings.Contains(msg, "PostgreSQL schema") {
		t.Fatalf("PostgreSQL refusal: %q", msg)
	}
}

// The screen's text says what stopped the check: free space for a hot
// journal that could not be copied, a read-only folder or SQLite's error for
// a database that could not be read read-only.
func TestRefusalMessagesSayWhatStoppedTheCheck(t *testing.T) {
	for name, tc := range map[string]struct {
		cause      storage.SchemaRefusalCause
		reason     storage.SchemaRefusalReason
		want, deny string
	}{
		"hot journal, no space":    {storage.SchemaRefusalHotJournal, storage.SchemaRefusalReasonNoFreeSpace, "not enough free space", "writable"},
		"hot journal, copy failed": {storage.SchemaRefusalHotJournal, storage.SchemaRefusalReasonCopyFailed, "writable", "free space"},
		"hot journal, read-only":   {storage.SchemaRefusalHotJournal, storage.SchemaRefusalReasonReadOnlyFile, "unfinished write", "free space"},
		"read-only directory":      {storage.SchemaRefusalCannotInspect, storage.SchemaRefusalReasonReadOnlyDirectory, "read-only", "could not read"},
		"could not read read-only": {storage.SchemaRefusalCannotInspect, storage.SchemaRefusalReasonUnreadable, "could not read", "folder is read-only"},
	} {
		// The text follows the structured reason, whatever the detail says.
		msg := desktopRefusalMessage(&storage.SchemaRefusalError{Cause: tc.cause, Reason: tc.reason, Detail: "free space read-only directory"})
		if !strings.Contains(msg, tc.want) || strings.Contains(msg, tc.deny) {
			t.Errorf("%s: %q", name, msg)
		}
	}
}

// A leftover sidecar of a Start fresh that succeeded (its kept database
// deleted later) never turns Start fresh off: only the marker a failed undo
// writes does.
func TestOrphanSidecarWithoutAMarkerDoesNotBlockStartFresh(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.pre-baseline-20260101T000000Z.db-shm")
	lifecycle := newDesktopControllerLifecycle()
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline, Backend: "sqlite"}, db)
	if refusal := lifecycle.GetStartupRefusal(); !refusal.CanStartFresh {
		t.Fatalf("an orphan -shm with no marker turns Start fresh off: %q", refusal.Message)
	}
}

// The marker guard works in a folder whose path holds glob metacharacters,
// names each file and its original name, and lifts once the file is back.
func TestStuckFileMarkerInABracketedFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Jason [work]")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.pre-baseline-20260101T000000Z.db-wal")
	stuckName := filepath.Join(dir, "apexload.pre-baseline-20260101T000000Z.db-wal")
	if err := recordStuckStartFreshFiles(db, []stuckStartFreshFile{{Current: stuckName, Original: db + "-wal"}}); err != nil {
		t.Fatal(err)
	}
	lifecycle := newDesktopControllerLifecycle()
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline, Backend: "sqlite"}, db)
	refusal := lifecycle.GetStartupRefusal()
	if refusal.CanStartFresh || len(refusal.StuckFiles) != 1 || refusal.StuckFiles[0] != (stuckStartFreshFile{Current: stuckName, Original: db + "-wal"}) {
		t.Fatalf("stuck -wal in %q: %+v", dir, refusal)
	}
	if err := os.Rename(stuckName, db+"-wal"); err != nil {
		t.Fatal(err)
	}
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline, Backend: "sqlite"}, db)
	if refusal := lifecycle.GetStartupRefusal(); !refusal.CanStartFresh {
		t.Fatalf("Start fresh stays off after the file was moved back: %q", refusal.Message)
	}
	if _, err := os.Stat(startFreshStuckMarkerPath(db)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the marker outlived the files it lists: %v", err)
	}
}

// A read-only hot-journal file's screen says the file is read-only and to
// make it writable; a read-only open says mode=ro.
func TestReadOnlyHotJournalMessagesNameWhatIsReadOnly(t *testing.T) {
	file := desktopRefusalMessageWith(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalHotJournal, Reason: storage.SchemaRefusalReasonReadOnlyFile, Backend: "sqlite"}, false, "")
	if !strings.Contains(file, "read-only") || !strings.Contains(file, "Make the file writable") {
		t.Fatalf("read_only_file: %q", file)
	}
	open := desktopRefusalMessageWith(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalHotJournal, Reason: storage.SchemaRefusalReasonReadOnlyOpen, Backend: "sqlite"}, false, "")
	if !strings.Contains(open, "mode=ro") || strings.Contains(open, "file is read-only") {
		t.Fatalf("read_only_open: %q", open)
	}
}

// After Start fresh is turned off, the diagnostics bundle's startup_error
// is the screen's current text, not the first one that offered Start fresh.
func TestDiagnosticsStartupErrorFollowsTheCurrentRefusal(t *testing.T) {
	db := writeDatabaseFiles(t, t.TempDir(), "apexload.db")
	app := NewApp()
	app.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline, Backend: "sqlite"}, db)
	app.recordStartupFailure(app.desktopControllerLifecycle.GetStartupRefusal().Message, nil)
	app.turnOffStartFresh("Start fresh could not finish and is off: injected")
	out, err := app.ExportDiagnostics()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, startFreshOffer) || !strings.Contains(out, "is off: injected") {
		t.Fatalf("diagnostics:\n%s", out)
	}
}

// A PostgreSQL schema's no-Start-fresh text fits the cause: another
// application's schema is not kept "for the build that created it".
func TestPostgresNoStartFreshTextFitsTheCause(t *testing.T) {
	for cause, want := range map[storage.SchemaRefusalCause]string{
		storage.SchemaRefusalPreBaseline:         "keep the old one for the build that created it",
		storage.SchemaRefusalForeignLedger:       "a schema_migrations ledger APEX Load did not write",
		storage.SchemaRefusalForeignObjects:      "another application's objects",
		storage.SchemaRefusalTablesWithoutLedger: "APEX Load tables without a schema ledger (a partial or older APEX Load schema)",
		storage.SchemaRefusalIncompleteBaseline:  "restore this one from a backup",
	} {
		lifecycle := newDesktopControllerLifecycle()
		lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: cause, Backend: "postgres"}, "")
		if msg := lifecycle.GetStartupRefusal().Message; !strings.Contains(msg, want) ||
			(cause != storage.SchemaRefusalPreBaseline && strings.Contains(msg, "build that created it")) {
			t.Errorf("%s: %q", cause, msg)
		}
	}
}

// partlyUndoneStartFresh runs a Start fresh whose database move fails and
// whose -wal cannot be moved back, leaving the -wal under its new name.
func partlyUndoneStartFresh(t *testing.T, db string) (*desktopControllerLifecycle, error) {
	t.Helper()
	previousLink, previousRename := linkDatabaseFile, renameDatabaseFile
	t.Cleanup(func() { linkDatabaseFile, renameDatabaseFile = previousLink, previousRename })
	failing := true
	fail := func(from, to string) bool {
		return failing && (from == db || (strings.HasSuffix(from, "-wal") && to == db+"-wal"))
	}
	linkDatabaseFile = func(from, to string) error {
		if fail(from, to) {
			return errors.New("injected failure")
		}
		return previousLink(from, to)
	}
	renameDatabaseFile = func(from, to string) error {
		if fail(from, to) {
			return errors.New("injected failure")
		}
		return previousRename(from, to)
	}
	lifecycle := newDesktopControllerLifecycle()
	lifecycle.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline, Backend: "sqlite"}, db)
	_, err := lifecycle.startFresh(context.Background())
	if !errors.Is(err, errMoveAsidePartlyUndone) {
		t.Fatalf("setup: startFresh = %v", err)
	}
	failing = false
	return lifecycle, err
}

// When the marker cannot be written the block lasts only this session, and
// the screen and the error say so: move the files back before quitting.
// (After a restart, with no marker, Start fresh is offered again: documented
// behaviour, with no name-guessing guard in its place.)
func TestMarkerWriteFailureSaysTheBlockEndsWithTheSession(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	previous := writeStartFreshMarker
	t.Cleanup(func() { writeStartFreshMarker = previous })
	// The stuck record cannot be written, and the intent written before the
	// first move is gone too (the disk lost it): nothing records the block.
	writeStartFreshMarker = func(dbPath string, _ []stuckStartFreshFile) error {
		_ = os.Remove(startFreshStuckMarkerPath(dbPath))
		return errors.New("no space left on device")
	}
	lifecycle, err := partlyUndoneStartFresh(t, db)
	refusal := lifecycle.GetStartupRefusal()
	for name, text := range map[string]string{"error": err.Error(), "screen": refusal.Message} {
		if !strings.Contains(text, "will not stay off after a restart") || !strings.Contains(text, "move these files back before quitting APEX Load") ||
			!strings.Contains(text, " back to "+db+"-wal") {
			t.Fatalf("%s: %q", name, text)
		}
	}
	if refusal.CanStartFresh || len(refusal.StuckFiles) != 1 {
		t.Fatalf("screen: %+v", refusal)
	}
}

// A marker that exists but cannot be parsed (a torn write, a damaged file)
// blocks Start fresh and names itself.
func TestTornMarkerBlocksStartFresh(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	partlyUndoneStartFresh(t, db)
	data, err := os.ReadFile(startFreshStuckMarkerPath(db))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(startFreshStuckMarkerPath(db), data[:len(data)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	restarted := newDesktopControllerLifecycle()
	restarted.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline, Backend: "sqlite"}, db)
	r := restarted.GetStartupRefusal()
	if r.CanStartFresh || !strings.Contains(r.Message, startFreshStuckMarkerPath(db)) || !strings.Contains(r.Message, "cannot be read") || !strings.Contains(r.Message, "delete it") {
		t.Fatalf("a torn marker: %+v", r)
	}
	if _, err := os.Stat(startFreshStuckMarkerPath(db)); err != nil {
		t.Fatalf("the torn marker was removed: %v", err)
	}
}

// The marker is written atomically: no temporary file is left beside it,
// and its entries are names relative to its folder.
func TestMarkerIsWrittenAtomicallyWithRelativeNames(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	partlyUndoneStartFresh(t, db)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp-") {
			t.Fatalf("a temporary marker file was left: %s", entry.Name())
		}
	}
	data, err := os.ReadFile(startFreshStuckMarkerPath(db))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), dir) || !strings.Contains(string(data), `"original": "apexload.db-wal"`) {
		t.Fatalf("marker = %s", data)
	}
}

// Marker entries outside its folder, or naming the live database, are
// flagged and ignored; a moved app data folder keeps the block working.
func TestMarkerEntriesAreConfinedToTheirFolder(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.pre-baseline-20260101T000000Z.db-wal")
	outside := writeDatabaseFiles(t, t.TempDir(), "elsewhere.db-wal")
	marker := `{"database": "apexload.db", "state": "stuck", "files": [{"current": "../` + filepath.Base(filepath.Dir(outside)) + `/elsewhere.db-wal", "original": "apexload.db-wal"},
		{"current": "apexload.db", "original": "apexload.db-wal"},
		{"current": "apexload.pre-baseline-20260101T000000Z.db-wal", "original": "apexload.db-wal"}]}`
	if err := os.WriteFile(startFreshStuckMarkerPath(db), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	state := readStartFreshMarker(db)
	if len(state.stuck) != 1 || state.stuck[0].Current != filepath.Join(dir, "apexload.pre-baseline-20260101T000000Z.db-wal") || len(state.ignored) != 2 {
		t.Fatalf("marker state = %+v", state)
	}
	if !strings.Contains(state.message(), "were ignored") {
		t.Fatalf("message = %q", state.message())
	}
	// The whole folder moves (the Windows legacy-folder migration): the
	// relative entries still name the moved files.
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if state := readStartFreshMarker(filepath.Join(moved, "apexload.db")); !state.blocks() || len(state.stuck) != 1 {
		t.Fatalf("after the folder moved: %+v", state)
	}
}

// While the marker lists a stuck file the desktop app does not open the
// local database at all: a pre-baseline database whose content is in its
// stuck -wal looks empty without it, and opening it would build the
// baseline inside the old file.
func TestStuckWalKeepsTheDesktopFromOpeningTheDatabase(t *testing.T) {
	appData := t.TempDir()
	t.Setenv("APEXLOAD_DESKTOP_APP_DATA", appData)
	t.Setenv("APEXLOAD_DB", "")
	t.Setenv("APEXLOAD_STORE", "")
	t.Setenv("APEXLOAD_DATABASE_URL", "")
	src := filepath.Join(t.TempDir(), "apexload.db")
	conn, err := sql.Open("sqlite", "file:"+src+"?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	for _, statement := range []string{`CREATE TABLE schema_backfills (name TEXT PRIMARY KEY)`, `INSERT INTO schema_backfills VALUES ('old')`} {
		if _, err := conn.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	db := filepath.Join(appData, "apexload.db")
	copyTestFile(t, src, db)
	stuck := filepath.Join(appData, "apexload.pre-baseline-20260101T000000Z.db-wal")
	copyTestFile(t, src+"-wal", stuck)
	_ = conn.Close()
	before := readFile(t, db)
	if err := recordStuckStartFreshFiles(db, []stuckStartFreshFile{{Current: stuck, Original: db + "-wal"}}); err != nil {
		t.Fatal(err)
	}
	lifecycle := newDesktopControllerLifecycle()
	if lifecycle.initializeController(context.Background(), desktopControllerSetup{Capability: "cap", RecorderProxyToken: strings.Repeat("t", 40)}) {
		t.Fatal("the desktop opened a database whose -wal is stuck under another name")
	}
	refusal := lifecycle.GetStartupRefusal()
	if refusal == nil || refusal.Cause != startFreshIncompleteCause || refusal.CanStartFresh || len(refusal.StuckFiles) != 1 ||
		!strings.Contains(refusal.Message, "quit and reopen APEX Load") {
		t.Fatalf("startup refusal = %+v", refusal)
	}
	if readFile(t, db) != before {
		t.Fatal("the old database file was changed")
	}
	if _, err := os.Stat(db + "-wal"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a -wal was created beside the old database: %v", err)
	}
}

// When the stuck record cannot be written, the record of the planned moves
// (written before the first move) still lists the files: the block survives
// a restart.
func TestMarkerWriteFailureFallsBackToThePlannedMoves(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	previous := writeStartFreshMarker
	t.Cleanup(func() { writeStartFreshMarker = previous })
	writeStartFreshMarker = func(string, []stuckStartFreshFile) error { return errors.New("no space left on device") }
	lifecycle, err := partlyUndoneStartFresh(t, db)
	if strings.Contains(err.Error(), "will not stay off") || strings.Contains(lifecycle.GetStartupRefusal().Message, "will not stay off") {
		t.Fatalf("the planned-moves record still holds the block, but the screen says it ends: %v", err)
	}
	restarted := newDesktopControllerLifecycle()
	restarted.recordStartupRefusal(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalPreBaseline, Backend: "sqlite"}, db)
	if r := restarted.GetStartupRefusal(); r.CanStartFresh || len(r.StuckFiles) != 1 || r.StuckFiles[0].Original != db+"-wal" {
		t.Fatalf("after a restart: %+v", r)
	}
}

// A marker for one database does not block another in the same folder
// (APEXLOAD_DB=fresh.db beside a stuck apexload.db), and a later write keeps
// the other database's entries.
func TestMarkerForOneDatabaseDoesNotBlockAnotherInTheSameFolder(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "apexload.db")
	stuck := filepath.Join(dir, "apexload.pre-baseline-20260101T000000Z.db-wal")
	if err := os.WriteFile(stuck, []byte("wal"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recordStuckStartFreshFiles(db, []stuckStartFreshFile{{Current: stuck, Original: db + "-wal"}}); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "fresh.db")
	if state := readStartFreshMarker(other); state.blocks() {
		t.Fatalf("fresh.db is blocked by apexload.db's marker: %+v", state.stuck)
	}
	otherStuck := filepath.Join(dir, "fresh.pre-baseline-20260101T000000Z.db-shm")
	if err := os.WriteFile(otherStuck, []byte("shm"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recordStuckStartFreshFiles(other, []stuckStartFreshFile{{Current: otherStuck, Original: other + "-shm"}}); err != nil {
		t.Fatal(err)
	}
	if state := readStartFreshMarker(db); len(state.stuck) != 1 || state.stuck[0].Current != stuck {
		t.Fatalf("the second write dropped apexload.db's entry: %+v", state)
	}
	if state := readStartFreshMarker(other); len(state.stuck) != 1 || state.stuck[0].Current != otherStuck {
		t.Fatalf("fresh.db's own entry: %+v", state)
	}
}

// A crash part way through the moves leaves the record of the planned
// moves: the files already moved block, with the move-back list. A crash
// after the last move (every file moved, nothing at the originals) is a
// finished Start fresh: nothing blocks and the record goes.
func TestCrashDuringStartFreshMovesLeavesARecord(t *testing.T) {
	for name, tc := range map[string]struct {
		stopAfter int
		blocks    bool
	}{
		"after the first move": {1, true},
		"after the last move":  {3, false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal", "apexload.db-shm")
			moveAsideAfterMoveTestHook = func(done int) bool { return done == tc.stopAfter }
			t.Cleanup(func() { moveAsideAfterMoveTestHook = nil })
			if _, err := moveAsidePreBaselineDatabase(db, startFreshTime); !errors.Is(err, errMoveAsideCrashed) {
				t.Fatalf("move = %v", err)
			}
			moveAsideAfterMoveTestHook = nil
			state := readStartFreshMarker(db)
			if state.blocks() != tc.blocks {
				t.Fatalf("blocks = %t (%+v)", state.blocks(), state)
			}
			if tc.blocks && (len(state.stuck) != 1 || state.stuck[0].Original != db+"-wal") {
				t.Fatalf("move-back list = %+v", state.stuck)
			}
			if _, err := os.Stat(startFreshStuckMarkerPath(db)); tc.blocks != (err == nil) {
				t.Fatalf("marker present = %v", err)
			}
		})
	}
}

// A Start fresh that finishes leaves no record; a stale temporary marker
// file is removed on the next read.
func TestStartFreshLeavesNoRecordWhenItFinishes(t *testing.T) {
	dir := t.TempDir()
	db := writeDatabaseFiles(t, dir, "apexload.db", "apexload.db-wal")
	if _, err := moveAsidePreBaselineDatabase(db, startFreshTime); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(startFreshStuckMarkerPath(db)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a finished move left its record: %v", err)
	}
	stale := filepath.Join(dir, ".apexload-state-123.tmp")
	if err := os.WriteFile(stale, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	readStartFreshMarker(db)
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a stale temporary marker file was kept: %v", err)
	}
}

// A newer build most likely wrote a database whose schema cannot be read:
// the screen says so, and never sends the user to reopen it.
func TestUnparsableSchemaScreenSaysANewerBuildWroteIt(t *testing.T) {
	msg := desktopRefusalMessage(&storage.SchemaRefusalError{Cause: storage.SchemaRefusalCannotInspect, Reason: storage.SchemaRefusalReasonUnparsableSchema})
	if !strings.Contains(msg, "newer") || strings.Contains(msg, "closes cleanly") || strings.Contains(msg, "sqlite3") {
		t.Fatalf("unparsable_schema screen text: %q", msg)
	}
}
