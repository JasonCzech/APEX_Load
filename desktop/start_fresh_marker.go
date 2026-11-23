package main

import (
	"crypto/sha256"
	"encoding/hex"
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

	"golang.org/x/text/unicode/norm"
)

// The Start fresh record. Start fresh moves a database and its -wal, -shm
// and -journal aside one file at a time. Before the first move it records
// the planned moves (an intent); once every move succeeded, or the undo of
// a failed one put everything back, it removes the record. A failed undo
// rewrites it with the files left under their new names (stuck), and a crash
// mid-way leaves the intent. While a file of this database is still under
// its new name, the desktop app neither offers Start fresh nor opens the
// database (a -wal under another name would make it read as an older or
// emptier one): it lists the files to move back. Nothing is ever moved or
// deleted because of a record entry; the person moves the files. Without a
// record nothing is stuck: a leftover sidecar of a Start fresh that
// succeeded never blocks.
//
// Each database has a record of its own, beside it, holding its own state,
// files and database file name: one database's Start fresh never touches
// another's record. The record's name is a bounded key of the database file
// name (startFreshStuckMarkerPath), the same for every spelling of it that
// names the same file on a case-insensitive file system, and short enough
// for any database name. Names are compared as the file system does (NFC
// and case-folded on macOS and Windows, exact elsewhere). A record that
// names another database, or whose every entry is ignored, blocks: it is
// never removed for being someone else's.

// startFreshRecordPrefix starts every record's name:
// .apexload-start-fresh-<16 hex digits>.json.
const startFreshRecordPrefix = ".apexload-start-fresh-"

// legacyStartFreshMarker is the one shared record an unreleased draft wrote
// for every database of a folder. It is never written now. Like a record an
// unreleased draft named after the database file
// (.apexload-start-fresh-<database file name>.json), it blocks when it names
// this database's files or cannot be read; any other is ignored.
const legacyStartFreshMarker = ".apexload-start-fresh-stuck.json"

// startFreshFoldNames: names compare NFC-normalised and case-folded, as
// the default file systems of macOS and Windows do. Tests replace it.
var startFreshFoldNames = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

// startFreshNameKey is name as this system compares file names.
func startFreshNameKey(name string) string {
	if !startFreshFoldNames {
		return name
	}
	return strings.ToLower(norm.NFC.String(name))
}

// stuckStartFreshFile is one file under its new name, by full path
// (Current) and the full path it had (Original). Kind says what to do:
// "" move it back; "extra_name" the same file also has its original name
// (the move stopped between link and remove): remove the new name;
// "conflict" a different file now has the original name: compare them
// before moving anything.
type stuckStartFreshFile struct {
	Current  string `json:"current"`
	Original string `json:"original"`
	Kind     string `json:"kind,omitempty"`
}

const (
	stuckFileExtraName = "extra_name"
	stuckFileConflict  = "conflict"
)

// startFreshMarkerEntry is a record entry on disk: names relative to the
// record's folder, so moving the whole folder (the Windows legacy-folder
// migration) keeps the block working.
type startFreshMarkerEntry struct {
	Current  string `json:"current"`
	Original string `json:"original"`
}

// startFreshMarkerFile is the record on disk. State "moving": the planned
// moves of a Start fresh that has not finished (written before the first
// move); "moved": every planned move happened (written after the last, so
// a record that then cannot be removed blocks nothing, whatever the
// original names hold later); "stuck": files a failed undo left under their
// new names. Database is the database file name the record belongs to;
// DatabaseFile, DatabaseSize and DatabaseModTime identify the database file
// a moving record plans to move (device and inode, or volume and file
// index; then its size and modification time): only that file found under
// its planned new name proves the move happened.
type startFreshMarkerFile struct {
	Database        string                  `json:"database"`
	DatabaseFile    string                  `json:"database_file,omitempty"`
	DatabaseSize    int64                   `json:"database_size,omitempty"`
	DatabaseModTime string                  `json:"database_mod_time,omitempty"`
	State           string                  `json:"state"`
	Files           []startFreshMarkerEntry `json:"files"`
}

// startFreshDatabaseIdentity is what a moving record knows of the database
// file it plans to move.
type startFreshDatabaseIdentity struct {
	file    string
	size    int64
	modTime string
}

// databaseIdentityOf reads path's identity, size and modification time.
func databaseIdentityOf(path string) startFreshDatabaseIdentity {
	identity := startFreshDatabaseIdentity{file: databaseFileIdentity(path)}
	if info, err := os.Stat(path); err == nil {
		identity.size, identity.modTime = info.Size(), info.ModTime().UTC().Format(time.RFC3339Nano)
	}
	return identity
}

// movedDatabaseAt reports whether path holds, beyond doubt, the database
// file this moving record planned to move: the same inode or file index,
// or, where neither side's can be read, the same size and modification
// time.
func (record startFreshMarkerFile) movedDatabaseAt(path string) bool {
	found := databaseIdentityOf(path)
	if record.DatabaseFile != "" && found.file != "" {
		return sameDatabaseFile(record.DatabaseFile, found.file)
	}
	return record.DatabaseModTime != "" && found.modTime == record.DatabaseModTime && found.size == record.DatabaseSize
}

const (
	startFreshMarkerMoving = "moving"
	startFreshMarkerMoved  = "moved"
	startFreshMarkerStuck  = "stuck"
)

// writeStartFreshMarker writes the stuck record; tests replace it.
var writeStartFreshMarker = recordStuckStartFreshFiles

// removeStartFreshRecord removes a record; tests replace it.
var removeStartFreshRecord = os.Remove

// startFreshStuckMarkerPath is dbPath's record: named from the first 16
// hex digits of the SHA-256 of the NFC-normalised, lower-cased database
// file name, so every spelling of one file has one record and no database
// name is too long for its record's.
func startFreshStuckMarkerPath(dbPath string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(norm.NFC.String(filepath.Base(dbPath)))))
	return filepath.Join(filepath.Dir(dbPath), startFreshRecordPrefix+hex.EncodeToString(sum[:])[:16]+".json")
}

// startFreshHashedRecordName reports a record name of this build's form.
func startFreshHashedRecordName(name string) bool {
	key, ok := strings.CutPrefix(name, startFreshRecordPrefix)
	if !ok {
		return false
	}
	key, ok = strings.CutSuffix(key, ".json")
	if !ok || len(key) != 16 {
		return false
	}
	_, err := hex.DecodeString(key)
	return err == nil && strings.ToLower(key) == key
}

// recordStuckStartFreshFiles records files a failed undo left under their
// new names.
func recordStuckStartFreshFiles(dbPath string, stuck []stuckStartFreshFile) error {
	return writeStartFreshMarkerFile(dbPath, startFreshMarkerStuck, startFreshDatabaseIdentity{}, stuck)
}

// recordStartFreshIntent records the moves a Start fresh is about to make,
// with the identity, size and modification time of the database file it
// moves.
func recordStartFreshIntent(dbPath string, planned []stuckStartFreshFile) error {
	return writeStartFreshMarkerFile(dbPath, startFreshMarkerMoving, databaseIdentityOf(dbPath), planned)
}

// recordStartFreshMoved records that every planned move happened.
func recordStartFreshMoved(dbPath string, planned []stuckStartFreshFile) error {
	return writeStartFreshMarkerFile(dbPath, startFreshMarkerMoved, startFreshDatabaseIdentity{}, planned)
}

// writeStartFreshMarkerFile writes dbPath's record atomically and
// owner-only (writePrivateFileAtomic: a temporary file, flushed and renamed
// over it), and flushes the folder where the system allows it.
func writeStartFreshMarkerFile(dbPath, state string, database startFreshDatabaseIdentity, files []stuckStartFreshFile) error {
	entries := make([]startFreshMarkerEntry, len(files))
	for i, file := range files {
		entries[i] = startFreshMarkerEntry{Current: filepath.Base(file.Current), Original: filepath.Base(file.Original)}
	}
	data, err := json.MarshalIndent(startFreshMarkerFile{Database: filepath.Base(dbPath), DatabaseFile: database.file, DatabaseSize: database.size,
		DatabaseModTime: database.modTime, State: state, Files: entries}, "", "  ")
	if err != nil {
		return err
	}
	if err := writePrivateFileAtomic(startFreshStuckMarkerPath(dbPath), data); err != nil {
		return err
	}
	syncFolder(filepath.Dir(dbPath))
	return nil
}

// syncFolder flushes a folder's entries where the system supports it.
func syncFolder(dir string) {
	if folder, err := os.Open(dir); err == nil {
		_ = folder.Sync()
		_ = folder.Close()
	}
}

// clearStartFreshMarker removes dbPath's record (Start fresh finished, or
// its undo put everything back), trying again briefly (an indexer or
// antivirus can hold the file open on Windows), and flushes the folder.
func clearStartFreshMarker(dbPath string) error {
	path := startFreshStuckMarkerPath(dbPath)
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if attempt > 0 {
			time.Sleep(50 * time.Millisecond)
		}
		err = removeStartFreshRecord(path)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			syncFolder(filepath.Dir(dbPath))
			return nil
		}
	}
	return fmt.Errorf("remove the Start fresh record %s: %w", path, err)
}

// startFreshDatabaseFiles are the names (relative to the folder) a record
// entry's Original must have to belong to dbPath: the database file and its
// -wal, -shm and -journal, as startFreshNameKey keys.
func startFreshDatabaseFiles(dbPath string) map[string]bool {
	base := filepath.Base(dbPath)
	files := map[string]bool{}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		files[startFreshNameKey(base+suffix)] = true
	}
	return files
}

// startFreshMarkerState is what dbPath's record says now.
type startFreshMarkerState struct {
	path string
	// stuck: this database's files still under their new names, each with
	// what to do.
	stuck []stuckStartFreshFile
	// ignored: entries that name a file outside the record's folder, a file
	// of another database, or the live database itself; flagged, never
	// acted on.
	ignored []string
	// unreadable: the record exists but could not be read or parsed. It
	// blocks: a torn or damaged record must not let Start fresh separate a
	// database from its files.
	unreadable error
	// inspect: a record that blocks although it is not this build's record
	// of this database (an unreleased draft's that names it, one of another
	// database, one whose every entry is ignored); with the reason.
	inspect error
	// unknownDatabase: inspect is a moving record whose database file is
	// neither proven moved nor proven in place; its message carries its
	// own advice (never to move the listed files back).
	unknownDatabase bool
	// clearErr: a record with nothing left to block could not be removed.
	clearErr error
}

// blocks reports whether Start fresh, and opening the database, must wait.
func (m startFreshMarkerState) blocks() bool {
	return len(m.stuck) != 0 || m.unreadable != nil || m.inspect != nil
}

// readStartFreshMarker reads dbPath's record. A record whose files are all
// back (or, for an intent, all moved: every listed file under its new name,
// and each original either gone or a different file created since) is
// removed. Stale temporary record files go first.
func readStartFreshMarker(dbPath string) startFreshMarkerState {
	dir := filepath.Dir(dbPath)
	sweepStaleStartFreshMarkerTemps(dir)
	state := startFreshMarkerState{path: startFreshStuckMarkerPath(dbPath)}
	if path, reason := unreleasedStartFreshRecord(dbPath); reason != nil {
		state.path = path
		state.inspect = reason
		return state
	}
	data, err := os.ReadFile(state.path)
	if errors.Is(err, fs.ErrNotExist) {
		return state
	}
	if err != nil {
		state.unreadable = err
		return state
	}
	var record startFreshMarkerFile
	if err := json.Unmarshal(data, &record); err != nil || (record.State != startFreshMarkerMoving && record.State != startFreshMarkerMoved && record.State != startFreshMarkerStuck) || record.Database == "" {
		if err == nil && record.Database == "" {
			err = errors.New("it names no database")
		} else if err == nil {
			err = fmt.Errorf("unknown state %q", record.State)
		}
		state.unreadable = fmt.Errorf("it is not a complete record (%v)", err)
		return state
	}
	live, own := filepath.Base(dbPath), startFreshDatabaseFiles(dbPath)
	if startFreshNameKey(record.Database) != startFreshNameKey(live) {
		// Another database whose name has the same key (it differs from
		// this one's only in case or normalisation, on a file system that
		// tells them apart): its record, never removed or rewritten here.
		state.inspect = fmt.Errorf("it is the record of another database, %s, not of %s", record.Database, live)
		return state
	}
	if record.State == startFreshMarkerMoved {
		// Every move happened: nothing it lists is this database's any
		// more, whatever the original names hold now.
		if err := clearStartFreshMarker(dbPath); err != nil {
			state.clearErr = err
			slog.Error("a finished Start fresh record could not be removed", "record", state.path, "err", err)
		}
		return state
	}
	plain := func(name string) bool {
		return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`) && filepath.Base(name) == name && !filepath.IsAbs(name)
	}
	var underNewNames []stuckStartFreshFile
	finished := true
	// databaseMoved: the database file, moved last, is not at its name any
	// more (a different file is): every planned move happened.
	databaseMoved := false
	// databaseUnknown: a different file is at the database's name and the
	// planned one is not under its new name: not proven either way.
	databaseUnknown := false
	for _, entry := range record.Files {
		if !plain(entry.Current) || !plain(entry.Original) || startFreshNameKey(entry.Current) == startFreshNameKey(live) || !own[startFreshNameKey(entry.Original)] {
			state.ignored = append(state.ignored, fmt.Sprintf("%s -> %s", entry.Current, entry.Original))
			continue
		}
		file := stuckStartFreshFile{Current: filepath.Join(dir, entry.Current), Original: filepath.Join(dir, entry.Original)}
		current, currentErr := os.Lstat(file.Current)
		original, originalErr := os.Lstat(file.Original)
		isDatabase := startFreshNameKey(entry.Original) == startFreshNameKey(live)
		if record.State == startFreshMarkerMoving && isDatabase && currentErr == nil && (originalErr != nil || !os.SameFile(current, original)) && record.movedDatabaseAt(file.Current) {
			// The database file this record planned to move is under its
			// planned new name: it moved, and it moves last, so every
			// planned move happened. Nothing is listed, whatever the
			// original names hold now (the new database's files).
			databaseMoved = true
			continue
		}
		if record.State == startFreshMarkerMoving && isDatabase && currentErr == nil && (originalErr != nil || !os.SameFile(current, original)) {
			// A file under the database's planned new name that this record
			// cannot prove is the database it planned to move: unknown, as
			// below. (The same file under both names is an extra name.)
			databaseUnknown = true
			continue
		}
		switch {
		case currentErr != nil:
			// Not (or no longer) under its new name: nothing to move back.
			if record.State == startFreshMarkerMoving && originalErr == nil {
				if isDatabase && record.DatabaseFile != "" {
					if identity := databaseFileIdentity(file.Original); identity != "" && differentDatabaseFile(record.DatabaseFile, identity) {
						// A different file has the database's name (a new
						// database, or a copy of the old one restored
						// there), and the one this record planned to move
						// is not under its new name: which is which is not
						// proven. It blocks, listing nothing to move: no
						// sidecar is ever sent beside a database file that
						// is not the one it planned to move.
						databaseUnknown = true
						continue
					}
				}
				finished = false // this move had not happened
			}
			continue
		case originalErr == nil && os.SameFile(current, original):
			// Linked but the old name not removed: still one move short.
			file.Kind = stuckFileExtraName
			finished = false
		case originalErr == nil:
			// A different file now has the original name (the new
			// database's, after a finished Start fresh): moving the old one
			// back would overwrite it.
			file.Kind = stuckFileConflict
		}
		underNewNames = append(underNewNames, file)
	}
	if len(state.ignored) != 0 {
		slog.Error("the Start fresh record lists files outside its folder, of another database, or the database itself; those entries are ignored",
			"record", state.path, "entries", strings.Join(state.ignored, "; "))
		if len(state.ignored) == len(record.Files) {
			// Nothing in it is this database's: not a record to remove
			// as finished. It blocks until someone looks at it.
			state.inspect = errors.New("none of its entries names a file of this database in its folder")
			return state
		}
	}
	if record.State == startFreshMarkerMoving && databaseUnknown && !databaseMoved {
		state.inspect = fmt.Errorf("this Start fresh cannot prove where the database file it planned to move is: neither the file at %s nor one under its planned new name is proven to be it, "+
			"so it cannot tell whether the files it moved belong beside this database; do not move any of them beside it. "+
			"Once you have found where the old database went (and kept its -wal and -shm with it), delete this record", filepath.Join(dir, live))
		state.unknownDatabase = true
		return state
	}
	if record.State == startFreshMarkerMoving && (finished || databaseMoved) {
		// Every planned move happened (an original that exists again is a
		// different, newer file): a Start fresh that finished. It is
		// rewritten "moved" first, so a record that then cannot be removed
		// never reads as unfinished again, whatever the names hold later.
		underNewNames = nil
		planned := make([]stuckStartFreshFile, 0, len(record.Files))
		for _, entry := range record.Files {
			planned = append(planned, stuckStartFreshFile{Current: filepath.Join(dir, entry.Current), Original: filepath.Join(dir, entry.Original)})
		}
		if err := recordStartFreshMoved(dbPath, planned); err != nil {
			slog.Error("a finished Start fresh record could not be marked finished", "record", state.path, "err", err)
		}
	}
	state.stuck = underNewNames
	if len(state.stuck) == 0 {
		if err := clearStartFreshMarker(dbPath); err != nil {
			state.clearErr = err
			slog.Error("a finished Start fresh record could not be removed", "record", state.path, "err", err)
		}
	}
	return state
}

// unreleasedStartFreshRecord returns the path and reason of a record an
// unreleased draft wrote (the shared .apexload-start-fresh-stuck.json, or
// one named .apexload-start-fresh-<database file name>.json) that names
// this database's files (read as raw text, so a torn one counts too) or
// cannot be read. One that names none is logged and ignored.
func unreleasedStartFreshRecord(dbPath string) (string, error) {
	dir := filepath.Dir(dbPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		// The database beside them cannot be opened either; the start
		// reports that.
		return "", nil //nolint:nilerr // an unlistable folder is reported by the database open, not as a record
	}
	base := filepath.Base(dbPath)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, startFreshRecordPrefix) || !strings.HasSuffix(name, ".json") || startFreshHashedRecordName(name) {
			continue
		}
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			return path, fmt.Errorf("it is a record an earlier draft of APEX Load wrote, and it cannot be read (%v)", err)
		}
		text := startFreshNameKey(string(data))
		for key := range startFreshDatabaseFiles(dbPath) {
			if strings.Contains(text, `"`+key+`"`) {
				return path, fmt.Errorf("it is a record an earlier draft of APEX Load wrote, and it lists files of %s", base)
			}
		}
		slog.Warn("a Start fresh record an earlier draft wrote lists no file of this database; it is ignored", "record", path, "database", base)
	}
	return "", nil
}

// sweepStaleStartFreshMarkerTemps removes temporary record files a crashed
// write left beside the record (older than a minute: a write takes
// milliseconds).
func sweepStaleStartFreshMarkerTemps(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !(strings.HasPrefix(name, legacyStartFreshMarker+".tmp-") || (strings.HasPrefix(name, ".apexload-state-") && strings.HasSuffix(name, ".tmp"))) {
			continue
		}
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > time.Minute {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// stuckStartFreshFiles lists dbPath's files still under their new names.
func stuckStartFreshFiles(dbPath string) []stuckStartFreshFile {
	return readStartFreshMarker(dbPath).stuck
}

// message is what the screen says while the record blocks. The files are
// listed by the screen (DesktopStartupRefusal.StuckFiles), not in this text.
func (m startFreshMarkerState) message() string {
	if m.unreadable != nil {
		return fmt.Sprintf("A record of files an earlier Start fresh could not move back, %s, cannot be read (%v). "+
			"Inspect it; once the files it lists are back under their original names, delete it, then quit and reopen APEX Load.", m.path, m.unreadable)
	}
	if m.inspect != nil && m.unknownDatabase {
		return fmt.Sprintf("A Start fresh record, %s, keeps this database closed: %v, then quit and reopen APEX Load.", m.path, m.inspect)
	}
	if m.inspect != nil {
		return fmt.Sprintf("A Start fresh record, %s, keeps this database closed: %v. "+
			"Inspect it; once the files it lists are back under their original names, delete it, then quit and reopen APEX Load.", m.path, m.inspect)
	}
	text := "An earlier Start fresh could not move every file back, so APEX Load will not open the database or offer Start fresh until they are back under their original names. " +
		"Do what is listed below for each file, then quit and reopen APEX Load. The list is recorded in " + m.path + "."
	for _, file := range m.stuck {
		if file.Kind == stuckFileConflict {
			text += " Where a different file already has the original name, do not move anything over it: compare the two first. " +
				"Then keep the one you need: either move the listed file out of this folder (or delete it), or rename the file that has the original name aside and move the listed file back to that name. " +
				"Once the listed name is gone from this folder the block ends at the next start."
			break
		}
	}
	if len(m.ignored) != 0 {
		text += " Entries naming a file outside that folder, another database's file, or the database itself, were ignored: " + strings.Join(m.ignored, "; ") + "."
	}
	return text
}

// movePairs is the files as one line of text, for logs and error messages.
func movePairs(stuck []stuckStartFreshFile) string {
	pairs := make([]string, len(stuck))
	for i, file := range stuck {
		switch file.Kind {
		case stuckFileExtraName:
			pairs[i] = "remove the extra name " + file.Current + " (the same file as " + file.Original + ")"
		case stuckFileConflict:
			pairs[i] = file.Current + " (a different file now has the name " + file.Original + "; compare them before moving anything, then move or delete " + file.Current + ", or rename " + file.Original + " aside and move " + file.Current + " back to " + file.Original + ")"
		default:
			pairs[i] = file.Current + " back to " + file.Original
		}
	}
	return strings.Join(pairs, "; ")
}
