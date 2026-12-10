package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// A desktop build that starts from the fresh baseline refuses the local
// database an earlier build created (storage.SchemaRefusalError). The startup
// failure screen explains why and, when a new empty database is the remedy,
// offers Start fresh: only on that click, the old database file and its -wal,
// -shm and -journal files are renamed aside (never overwritten, never
// deleted) and the local engine starts on a new, empty database at the usual
// path.

// DesktopStartupRefusal is what the startup failure screen shows for a
// refused local database.
type DesktopStartupRefusal struct {
	Cause string `json:"cause"`
	// Reason says what stopped the check (storage.SchemaRefusalReason).
	Reason        string `json:"reason,omitempty"`
	Message       string `json:"message"`
	Detail        string `json:"detail"`
	Remedy        string `json:"remedy,omitempty"`
	CanStartFresh bool   `json:"can_start_fresh"`
	DatabasePath  string `json:"database_path"`
	// StuckFiles are files an earlier Start fresh left under their new
	// names, each with the name to move it back to; MarkerPath is the
	// record of them (start_fresh_marker.go).
	StuckFiles []stuckStartFreshFile `json:"stuck_files,omitempty"`
	MarkerPath string                `json:"marker_path,omitempty"`
}

// startFreshIncompleteCause is the desktop's own cause for a start held
// back by the Start fresh marker, before the database is opened.
const startFreshIncompleteCause = "start_fresh_incomplete"

// recordStartFreshMarkerBlock keeps the stuck-files screen for a start the
// marker holds back: no Start fresh, the files to move back listed.
func (a *desktopControllerLifecycle) recordStartFreshMarkerBlock(dbPath string, marker startFreshMarkerState) {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	detail := "the local database was not opened: " + marker.message()
	if len(marker.stuck) != 0 {
		detail += " Files: " + movePairs(marker.stuck) + "."
	}
	a.startupRefusal = &DesktopStartupRefusal{
		Cause:        startFreshIncompleteCause,
		Message:      marker.message(),
		Detail:       detail,
		DatabasePath: dbPath,
		StuckFiles:   marker.stuck,
		MarkerPath:   marker.path,
	}
}

// DesktopStartFreshResult says where Start fresh moved the old files and,
// when the local engine then did not start, why.
type DesktopStartFreshResult struct {
	MovedTo      []string `json:"moved_to"`
	DatabasePath string   `json:"database_path"`
	StartError   string   `json:"start_error,omitempty"`
	// Warning: the files moved, but the record of the moves could not be
	// removed (the next start still reads it as a finished Start fresh).
	Warning string `json:"warning,omitempty"`
}

// startFreshOffer is the sentence that describes the Start fresh button.
const startFreshOffer = "Start fresh keeps the old database file under a new name and starts with a new, empty database."

// desktopRefusalMessage is the plain-language explanation of a refusal when
// no Start fresh button is shown.
func desktopRefusalMessage(refusal *storage.SchemaRefusalError) string {
	return desktopRefusalMessageWith(refusal, false, "")
}

// desktopRefusalMessageWith is the explanation the startup screen shows: what
// was found and what to do, and, only when the screen shows the button
// (canStartFresh), what Start fresh does; otherwise why it is not offered
// (noStartFresh names the reason for a database Start fresh could have
// helped).
func desktopRefusalMessageWith(refusal *storage.SchemaRefusalError, canStartFresh bool, noStartFresh string) string {
	message := desktopRefusalText(refusal, canStartFresh, noStartFresh)
	if refusal.Backend == "postgres" {
		// The desktop app on APEXLOAD_DATABASE_URL: a schema, not a local
		// file.
		message = strings.ReplaceAll(message, "Your local database", "The PostgreSQL schema APEX Load is set to use")
	}
	return message
}

func desktopRefusalText(refusal *storage.SchemaRefusalError, canStartFresh bool, noStartFresh string) string {
	var found string
	switch refusal.Cause {
	case storage.SchemaRefusalNewerBuild:
		return "Your local database was created by a newer version of APEX Load. Open it with that version, or a newer one; this version cannot use it."
	case storage.SchemaRefusalHotJournal:
		switch refusal.Reason {
		case storage.SchemaRefusalReasonNoFreeSpace:
			return "Your local database has an unfinished write, and there is not enough free space beside it to check it safely (see the details for how much is needed). " +
				"Free that much space and start again, or open it with the version of APEX Load that wrote it (or the sqlite3 shell), which completes the recovery, keeping the -journal file next to it."
		case storage.SchemaRefusalReasonCopyFailed:
			return "Your local database has an unfinished write, and the copy this version checks it on could not be made beside it (see the details for why; a read-only folder, say). " +
				"Make the folder writable and start again, or open it with the version of APEX Load that wrote it (or the sqlite3 shell), which completes the recovery, keeping the -journal file next to it."
		case storage.SchemaRefusalReasonReadOnlyFile:
			return "Your local database has an unfinished write, and the database file is read-only, so the unfinished write cannot be rolled back. " +
				"Make the file writable, then start again; keep the -journal file next to it."
		case storage.SchemaRefusalReasonReadOnlyOpen:
			return "Your local database has an unfinished write, and APEX Load is set to open it read-only (mode=ro in APEXLOAD_DB), so it cannot be rolled back. " +
				"Remove mode=ro for one start, or open it with the version of APEX Load that wrote it (or the sqlite3 shell), keeping the -journal file next to it; then start again."
		case storage.SchemaRefusalReasonUnreadable:
			return "Your local database has an unfinished write, and the copy this version checks it on could not be read (see the details for SQLite's error). " +
				"Open it with the version of APEX Load that wrote it (or the sqlite3 shell), which completes the recovery, keeping the -journal file next to it; then start again."
		}
		return "Your local database has an unfinished write: the program that last wrote it stopped part way through, and its -journal file holds the rest. " +
			"Open it with the version of APEX Load that wrote it (or the sqlite3 shell), which completes the recovery, keeping the -journal file next to it; then start again."
	case storage.SchemaRefusalCannotInspect:
		if refusal.Reason == storage.SchemaRefusalReasonUnparsableSchema {
			return "Your local database holds a schema this version cannot read, and its version record cannot be read either: a newer version of APEX Load most likely wrote it. " +
				"Open it with that version, or restore a backup this version can read."
		}
		if refusal.Reason == storage.SchemaRefusalReasonReadOnlyDirectory {
			return "Your local database was not closed cleanly, and its folder is read-only, so this version cannot read it without changing it. " +
				"Make the folder writable, or open the database once with the version of APEX Load that wrote it (or the sqlite3 shell) so it closes cleanly; then start again."
		}
		return "This version could not read your local database without changing it (see the details for SQLite's error). " +
			"Open it once with the version of APEX Load that wrote it (or the sqlite3 shell) so it closes cleanly; then start again."
	case storage.SchemaRefusalPendingMigrationsReadOnly:
		if refusal.Backend == "postgres" {
			return "The PostgreSQL schema APEX Load is set to use needs schema updates this version applies when it starts, but the login APEX Load uses may not change it (see the details for which updates and why). " +
				"Start once with a login that owns the schema, on the primary server; nothing was changed."
		}
		return "Your local database needs schema updates this version applies when it starts, but it is read-only (see the details for which updates). " +
			"Make the database file and its folder writable, or remove mode=ro from APEXLOAD_DB, and start again; nothing was changed."
	case storage.SchemaRefusalMissingSchema, storage.SchemaRefusalSchemaNotUsable:
		return "The PostgreSQL schema APEX Load is set to use does not exist or this login may not use it. Check search_path in APEXLOAD_DATABASE_URL and the login's grants, then start again."
	case storage.SchemaRefusalTriggerFunctionsChanged:
		if refusal.Reason == storage.SchemaRefusalReasonFunctionsMissing {
			return "The PostgreSQL schema APEX Load is set to use is missing revision-tracking functions. Start APEX Load once with APEXLOAD_SCHEMA_REPAIR=1 (with a login that owns the schema), which re-creates them and their triggers; then start as usual."
		}
		return "The PostgreSQL schema APEX Load is set to use has changed revision-tracking functions (it may have been renamed). See the details for the statements that repair it, then start again."
	case storage.SchemaRefusalIncompleteBaseline:
		found = "Your local database is missing tables this version needs. Restore it from a backup."
	case storage.SchemaRefusalCorrupt:
		found = "Your local database file is damaged, so this version cannot read it. Restore it from a backup, or keep the file for SQLite's .recover command."
	case storage.SchemaRefusalFingerprintMismatch:
		found = "Your local database was created by a build of APEX Load with a different draft of its database schema, so this version cannot use it."
	case storage.SchemaRefusalPreBaseline:
		found = "Your local database predates the new APEX Load database schema. This version starts from the new schema and cannot open databases earlier versions created."
	default:
		found = "Your local database holds data this version of APEX Load does not recognise, so it cannot use it."
	}
	if canStartFresh {
		return found + " " + startFreshOffer
	}
	if noStartFresh != "" {
		return found + " " + noStartFresh
	}
	return found
}

// No-Start-fresh reasons for a database Start fresh could otherwise have
// moved aside.
const (
	noStartFreshOutsideAppData = "It is not the database in the APEX Load app data folder, so APEX Load will not move it: point APEXLOAD_DB at a new file, or move the old one aside yourself."
	noStartFreshLink           = "Its path is a link to a database elsewhere, so APEX Load will not move it: move the database (and its -wal, -shm and -journal files) aside yourself, or point APEXLOAD_DB at a new file."
	noStartFreshPostgres       = "It is a PostgreSQL schema (APEXLOAD_DATABASE_URL), so APEX Load does not offer Start fresh: point search_path in APEXLOAD_DATABASE_URL at a new, empty schema"
)

// noStartFreshPostgresFor is why a PostgreSQL schema gets no Start fresh,
// with what to do for the cause.
func noStartFreshPostgresFor(cause storage.SchemaRefusalCause) string {
	switch cause {
	case storage.SchemaRefusalTablesWithoutLedger:
		return noStartFreshPostgres + " of APEX Load's own; this one holds APEX Load tables without a schema ledger (a partial or older APEX Load schema)."
	case storage.SchemaRefusalForeignLedger:
		return noStartFreshPostgres + " of APEX Load's own; this one has a schema_migrations ledger APEX Load did not write (another tool's)."
	case storage.SchemaRefusalForeignObjects:
		return noStartFreshPostgres + " of APEX Load's own; this one holds another application's objects."
	case storage.SchemaRefusalIncompleteBaseline:
		return noStartFreshPostgres + ", or restore this one from a backup."
	}
	return noStartFreshPostgres + ", and keep the old one for the build that created it."
}

// recordStartupRefusal keeps a refusal for the failure screen. Start fresh is
// offered only for the private SQLite database in the app data folder, and
// only when that path is a regular file: a symbolic link would be moved
// without the database it points to (or that database's -wal).
func (a *desktopControllerLifecycle) recordStartupRefusal(refusal *storage.SchemaRefusalError, privateDatabasePath string) {
	regular := false
	var stuckFiles []stuckStartFreshFile
	var markerPath string
	reason := noStartFreshOutsideAppData
	if refusal.Backend == "postgres" {
		reason = noStartFreshPostgresFor(refusal.Cause)
	}
	if privateDatabasePath != "" {
		if info, err := os.Lstat(privateDatabasePath); err == nil && info.Mode().IsRegular() {
			regular = true
		} else if err == nil && info.Mode()&os.ModeSymlink != 0 {
			reason = noStartFreshLink
		}
		if marker := readStartFreshMarker(privateDatabasePath); marker.blocks() {
			regular = false
			reason = marker.message()
			stuckFiles, markerPath = marker.stuck, marker.path
		}
	}
	canStartFresh := refusal.StartsFreshInstead() && regular
	detail, remedy := refusal.Error(), refusal.Remedy
	if !canStartFresh {
		// The details must not name a button the screen does not show.
		detail = strings.ReplaceAll(detail, storage.StartFreshRemedyClause, "")
		remedy = strings.ReplaceAll(remedy, storage.StartFreshRemedyClause, "")
	}
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	a.startupRefusal = &DesktopStartupRefusal{
		Cause:         string(refusal.Cause),
		Reason:        string(refusal.Reason),
		Message:       desktopRefusalMessageWith(refusal, canStartFresh, reason),
		Detail:        detail,
		Remedy:        remedy,
		CanStartFresh: canStartFresh,
		DatabasePath:  privateDatabasePath,
		StuckFiles:    stuckFiles,
		MarkerPath:    markerPath,
	}
}

// turnOffStartFresh withdraws the Start fresh button for this session after
// a move whose undo failed: the screen then shows why, and the files to move
// back, instead of a button that would move the database away from them.
func (a *desktopControllerLifecycle) turnOffStartFresh(why string, stuck ...stuckStartFreshFile) {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if a.startupRefusal == nil {
		return
	}
	a.startupRefusal.CanStartFresh = false
	if len(stuck) != 0 {
		a.startupRefusal.StuckFiles = stuck
		if a.startupRefusal.DatabasePath != "" {
			a.startupRefusal.MarkerPath = startFreshStuckMarkerPath(a.startupRefusal.DatabasePath)
		}
	}
	message := strings.TrimSuffix(a.startupRefusal.Message, " "+startFreshOffer)
	a.startupRefusal.Message = message + " " + why
	a.startupRefusal.Detail = strings.ReplaceAll(a.startupRefusal.Detail, storage.StartFreshRemedyClause, "")
	a.startupRefusal.Remedy = strings.ReplaceAll(a.startupRefusal.Remedy, storage.StartFreshRemedyClause, "")
}

// startFreshAfterResetTestHook, when set, runs in startFresh right after the
// start's initialisation channel is replaced. Tests only.
var startFreshAfterResetTestHook func()

// GetStartupRefusal returns the refused-database explanation, or nil when the
// startup failure is something else.
func (a *desktopControllerLifecycle) GetStartupRefusal() *DesktopStartupRefusal {
	a.lifecycleMu.RLock()
	defer a.lifecycleMu.RUnlock()
	if a.startupRefusal == nil {
		return nil
	}
	copied := *a.startupRefusal
	return &copied
}

// startFresh renames the refused database aside and starts the local engine
// on a new, empty database. A failed rename leaves the old files in place
// and returns an error. Once the files have moved, the result says where,
// with StartError set when the engine then did not start (Start fresh is then
// no longer available: there is no refused database left to move).
// Shutdown waits for a running startFresh (startFreshMu).
func (a *desktopControllerLifecycle) startFresh(ctx context.Context) (DesktopStartFreshResult, error) {
	a.startFreshMu.Lock()
	defer a.startFreshMu.Unlock()
	a.lifecycleMu.Lock()
	refusal, setup := a.startupRefusal, a.retrySetup
	available := refusal != nil && refusal.CanStartFresh && refusal.DatabasePath != "" && a.server == nil && a.store == nil && !a.shuttingDown
	a.lifecycleMu.Unlock()
	if !available {
		return DesktopStartFreshResult{}, errors.New("Start fresh is available only after the local database was refused")
	}
	if marker := readStartFreshMarker(refusal.DatabasePath); marker.blocks() {
		why := marker.message()
		a.turnOffStartFresh(why, marker.stuck...)
		return DesktopStartFreshResult{}, errors.New(why)
	}
	moved, err := moveAsidePreBaselineDatabase(refusal.DatabasePath, time.Now())
	var partly *moveAsidePartlyUndoneError
	if errors.As(err, &partly) {
		// Off for this session, and on a later start while any file is
		// still under its new name (the marker, stuckStartFreshFiles).
		// The intent written before the first move still lists these files
		// when the stuck record cannot be written; only when neither is left
		// does the block end with this session.
		markErr := writeStartFreshMarker(refusal.DatabasePath, partly.stuck)
		if markErr != nil && !readStartFreshMarker(refusal.DatabasePath).blocks() {
			// No marker: the block lasts only this session. Say so plainly;
			// no name-guessing guard stands in for it.
			slog.Error("Start fresh could not record the files it left under their new names; the block will not survive a restart",
				"err", markErr, "files", movePairs(partly.stuck))
			why := fmt.Sprintf("Start fresh could not finish and is off. It could not record this (%v), so it will not stay off after a restart: "+
				"move these files back before quitting APEX Load: %s.", markErr, movePairs(partly.stuck))
			a.turnOffStartFresh(why, partly.stuck...)
			return DesktopStartFreshResult{}, fmt.Errorf("%w; %s", err, why)
		}
		if markErr != nil {
			slog.Error("Start fresh could not record the files it left under their new names; the record of its planned moves still lists them",
				"err", markErr, "files", movePairs(partly.stuck))
		}
		// The list shown now is the one a restart shows: read back from the
		// record, each file with what to do (move back, remove an extra
		// name, compare first).
		if recorded := readStartFreshMarker(refusal.DatabasePath); len(recorded.stuck) != 0 {
			partly.stuck = recorded.stuck
		}
		a.turnOffStartFresh("Start fresh could not finish and is off: do what is listed below for each file, then quit and reopen APEX Load.", partly.stuck...)
		return DesktopStartFreshResult{}, err
	}
	if err != nil {
		return DesktopStartFreshResult{}, fmt.Errorf("the old database was left in place: %w", err)
	}
	// A new initialisation channel, so GetAPIOrigin waits for this start
	// instead of reporting the refused one. A shutdown that began meanwhile
	// already published (closed) the old channel and would not close a new
	// one: stop instead.
	a.lifecycleMu.Lock()
	if a.shuttingDown {
		a.lifecycleMu.Unlock()
		return DesktopStartFreshResult{MovedTo: moved, DatabasePath: refusal.DatabasePath, StartError: "APEX Load is shutting down"}, nil
	}
	a.startupErr, a.startupRefusal = "", nil
	a.initialised = make(chan struct{})
	a.initialisedClosed = false
	a.lifecycleMu.Unlock()
	if hook := startFreshAfterResetTestHook; hook != nil {
		hook()
	}
	// The refused start stopped before BeforeServerPublication (the window
	// state restore), so this start runs it.
	result := DesktopStartFreshResult{MovedTo: moved, DatabasePath: refusal.DatabasePath}
	// The record of the moves must be gone before the new database starts
	// beside it; one that stays is read as a finished Start fresh (its
	// originals are the new database's files), but the screen says so.
	if err := clearStartFreshMarker(refusal.DatabasePath); err != nil {
		slog.Error("the record of a finished Start fresh could not be removed", "err", err)
		result.Warning = fmt.Sprintf("The record of this Start fresh could not be removed (%v). APEX Load reads it as finished; delete it if it is still there after APEX Load restarts.", err)
	}
	if !a.initializeController(ctx, setup) {
		result.StartError = a.GetStartupError()
		if result.StartError == "" {
			result.StartError = "the local engine did not start"
		}
	}
	return result, nil
}

// desktopJSON encodes a binding result; nil encodes as "".
func desktopJSON[T any](value *T) string {
	if value == nil {
		return ""
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// linkDatabaseFile creates newPath as a second name of oldPath and fails if
// newPath exists, so a move never overwrites a file. renameDatabaseFile is
// the fallback on a file system without hard links (FAT, exFAT, some network
// shares), after checking newPath does not exist. Tests replace both.
var (
	linkDatabaseFile   = os.Link
	renameDatabaseFile = os.Rename
	removeDatabaseFile = os.Remove
)

// moveDatabaseFile moves from to to without overwriting to: a hard link and
// removal of the old name, or, where links are not supported, a rename after
// checking that to does not exist.
func moveDatabaseFile(from, to string) error {
	linkErr := linkDatabaseFile(from, to)
	if linkErr == nil {
		if err := removeDatabaseFile(from); err != nil {
			// On Windows a read-only file takes a second name but refuses
			// removal; the new name is removed again, and if that fails too,
			// the error names it (the data is intact under both names).
			if undoErr := removeDatabaseFile(to); undoErr != nil {
				return &extraNameLeftError{err: fmt.Errorf("%w; the file also has the extra name %s, which could not be removed (%v): remove that name yourself", err, to, undoErr)}
			}
			return err
		}
		return nil
	}
	if errors.Is(linkErr, fs.ErrExist) {
		return linkErr
	}
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s: %w", to, fs.ErrExist)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := renameDatabaseFile(from, to); err != nil {
		return errors.Join(linkErr, err)
	}
	return nil
}

// extraNameLeftError: a move linked the new name, then could remove
// neither name, so the file now has both.
type extraNameLeftError struct{ err error }

func (e *extraNameLeftError) Error() string { return e.err.Error() }
func (e *extraNameLeftError) Unwrap() error { return e.err }

// startFreshLockAdvice says how to unlock a file (or folder) locked against
// moves, naming the flag set: on macOS and the BSDs an immutable or
// append-only file flag (Finder's Locked is one), on Linux chattr +i or +a.
// No link or rename can take such a file. "" when none is set. Tests
// replace it.
var startFreshLockAdvice = fileLockAdvice

// writeStartFreshIntent writes the record of the planned moves; tests
// replace it.
var writeStartFreshIntent = recordStartFreshIntent

// startFreshFileReadOnly reports a file a move cannot take: on Windows a
// read-only file takes a second name but refuses removal. Tests replace it.
var startFreshFileReadOnly = func(info os.FileInfo) bool {
	return runtime.GOOS == "windows" && info.Mode().Perm()&0o200 == 0
}

// errMoveAsidePartlyUndone: a move failed and moving back what had moved
// failed too, so part of the old database is under its new name.
var errMoveAsidePartlyUndone = errors.New("the old database was only partly moved aside")

// moveAsideAfterMoveTestHook, when set, runs after each move with the number
// of moves done; true stops the move there as a crash would (no undo, the
// intent marker left). Tests only.
var moveAsideAfterMoveTestHook func(done int) bool

// errMoveAsideCrashed is what a move stopped by moveAsideAfterMoveTestHook
// returns. Tests only.
var errMoveAsideCrashed = errors.New("stopped part way (test)")

// moveAsidePartlyUndoneError is errMoveAsidePartlyUndone with the files
// still under their new names.
type moveAsidePartlyUndoneError struct {
	message string
	stuck   []stuckStartFreshFile
}

func (e *moveAsidePartlyUndoneError) Error() string        { return e.message }
func (e *moveAsidePartlyUndoneError) Is(target error) bool { return target == errMoveAsidePartlyUndone }

// moveAsidePreBaselineDatabase renames dbPath and its -wal, -shm and -journal
// files to <name>.pre-baseline-<UTC date-time>[-N].db(-wal|-shm|-journal),
// never overwriting an
// existing name and never deleting data. The sidecars move first and the
// database file last; any failure moves back what had moved, so the old
// database is either wholly moved or wholly in place, or, when a move back
// fails too, the error (errMoveAsidePartlyUndone) names every file still
// under its new name. It returns the new paths, the database file's first.
func moveAsidePreBaselineDatabase(dbPath string, now time.Time) ([]string, error) {
	info, err := os.Lstat(dbPath)
	if err != nil {
		return nil, fmt.Errorf("find the database file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file (a symbolic link?): move it aside yourself", dbPath)
	}
	base := strings.TrimSuffix(dbPath, ".db")
	stamp := now.UTC().Format("20060102T150405Z")
	var target string
	for attempt := 1; ; attempt++ {
		suffix := ""
		if attempt > 1 {
			suffix = fmt.Sprintf("-%d", attempt)
		}
		target = base + ".pre-baseline-" + stamp + suffix + ".db"
		free := true
		for _, sidecar := range []string{"", "-wal", "-shm", "-journal"} {
			if _, err := os.Lstat(target + sidecar); !errors.Is(err, fs.ErrNotExist) {
				free = false
			}
		}
		if free {
			break
		}
		if attempt > 1000 {
			return nil, errors.New("no free name to move the database to")
		}
	}
	type move struct{ from, to string }
	var moves []move
	// A rollback journal moves too: a hot one belongs to this database (its
	// unfinished transaction is rolled back from it), and left behind it
	// would be deleted by the new database's first start.
	for _, sidecar := range []string{"-wal", "-shm", "-journal", ""} {
		fileInfo, err := os.Lstat(dbPath + sidecar)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		if startFreshFileReadOnly(fileInfo) {
			// Its move would leave it under two names: refuse before
			// moving anything.
			return nil, fmt.Errorf("%s is read-only, so it cannot be moved aside: clear its read-only attribute (Properties in File Explorer), then try Start fresh again", dbPath+sidecar)
		}
		if advice := startFreshLockAdvice(dbPath+sidecar, fileInfo); advice != "" {
			return nil, fmt.Errorf("%s cannot be moved aside: %s; then try Start fresh again", dbPath+sidecar, advice)
		}
		moves = append(moves, move{dbPath + sidecar, target + sidecar})
	}
	// Before the first move, the planned moves are recorded, so a crash
	// part way through leaves a record of the files under their new names
	// (start_fresh_marker.go). Without it the move does not start.
	planned := make([]stuckStartFreshFile, len(moves))
	for i, step := range moves {
		planned[i] = stuckStartFreshFile{Current: step.to, Original: step.from}
	}
	if err := writeStartFreshIntent(dbPath, planned); err != nil {
		record := startFreshStuckMarkerPath(dbPath)
		if _, statErr := os.Lstat(record); errors.Is(err, fs.ErrPermission) && statErr == nil {
			// A record left by an earlier Start fresh cannot be replaced
			// (on Windows a read-only file refuses it): that file, not the
			// folder, is what to fix.
			advice := "it may be read-only (clear its read-only attribute) or locked"
			if recordInfo, infoErr := os.Lstat(record); infoErr == nil {
				if lock := startFreshLockAdvice(record, recordInfo); lock != "" {
					advice = lock
				}
			}
			return nil, fmt.Errorf("the record of an earlier Start fresh, %s, cannot be replaced, so nothing was moved: %s; check what it lists, then fix or delete it and try Start fresh again (%w)", record, advice, err)
		}
		if errors.Is(err, fs.ErrPermission) {
			// The folder takes no new file: locked, or not writable.
			folder := filepath.Dir(dbPath)
			advice := "make it writable"
			if folderInfo, statErr := os.Stat(folder); statErr == nil {
				if lock := startFreshLockAdvice(folder, folderInfo); lock != "" {
					advice = lock
				}
			}
			return nil, fmt.Errorf("the folder %s does not let Start fresh write the record of its moves, so nothing was moved: %s; then try Start fresh again (%w)", folder, advice, err)
		}
		return nil, fmt.Errorf("record the planned moves before moving anything: %w", err)
	}
	var done []move
	// undo moves back what had moved and returns what could not be.
	undo := func() ([]string, []stuckStartFreshFile) {
		var described []string
		var stuck []stuckStartFreshFile
		for i := len(done) - 1; i >= 0; i-- {
			if err := moveDatabaseFile(done[i].to, done[i].from); err != nil {
				described = append(described, fmt.Sprintf("%s (still named %s: %v)", done[i].from, done[i].to, err))
				stuck = append(stuck, stuckStartFreshFile{Current: done[i].to, Original: done[i].from})
			}
		}
		return described, stuck
	}
	for _, step := range moves {
		if err := moveDatabaseFile(step.from, step.to); err != nil {
			described, stuck := undo()
			var extra *extraNameLeftError
			if errors.As(err, &extra) {
				// The failed step left the file under both names: recorded
				// like a failed undo, so it blocks after a restart too.
				described = append(described, fmt.Sprintf("%s (also named %s: remove that extra name)", step.from, step.to))
				stuck = append(stuck, stuckStartFreshFile{Current: step.to, Original: step.from, Kind: stuckFileExtraName})
			}
			if len(stuck) == 0 {
				_ = clearStartFreshMarker(dbPath) // a leftover intent reads as nothing moved
			}
			if len(stuck) != 0 {
				return nil, &moveAsidePartlyUndoneError{stuck: stuck, message: fmt.Sprintf("%v: move %s to %s: %v; these files could not be moved back and are still under their new names: %s. Move them back yourself, each to the name before it, before starting again",
					errMoveAsidePartlyUndone, step.from, step.to, err, strings.Join(described, "; "))}
			}
			return nil, fmt.Errorf("move %s to %s: %w", step.from, step.to, err)
		}
		done = append(done, step)
		if hook := moveAsideAfterMoveTestHook; hook != nil && hook(len(done)) {
			return nil, errMoveAsideCrashed // the process "stops" here
		}
	}
	// Every move happened: the record says so first (a "moved" record blocks
	// nothing, whatever the original names hold later, should it then not
	// be removable), then goes; startFresh checks it is gone. A leftover
	// intent (this rewrite failed too) still reads as finished: its
	// database entry names a different file at the original name.
	if err := recordStartFreshMoved(dbPath, planned); err != nil {
		slog.Error("the record of a finished Start fresh could not be marked finished", "err", err)
	}
	_ = clearStartFreshMarker(dbPath)
	moved := []string{target}
	for _, step := range moves {
		if step.to != target {
			moved = append(moved, step.to)
		}
	}
	return moved, nil
}
