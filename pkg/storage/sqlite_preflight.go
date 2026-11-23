package storage

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// The store's connection DSN sets journal_mode(WAL) (sqliteDSN), which
// rewrites the header of a file in rollback-journal mode as the connection
// opens, and closing a read-write connection to a WAL database checkpoints
// its -wal into the main file and removes the -wal and -shm files. The
// database file and its -wal of a database the start refuses must be left
// unchanged, so NewSQLiteStore first inspects an existing file, the target of
// a symbolic link, and opens normally only a file it would not refuse:
//
//   - A WAL file in place through a read-only connection (mode=ro), which
//     can neither checkpoint nor truncate the -wal. It uses the real -shm,
//     so it coordinates with other processes' wal-index locks; the -shm is a
//     derived index with no data, which the connection may create or update
//     and the start never removes. A WAL file without a -wal is read with
//     immutable=1 (a read-only connection would create an empty -wal; the
//     main file holds everything), which also reads one in a read-only
//     directory; a clean one there is opened that way too, whatever the
//     file's own mode. A busy database is read again until the start
//     deadline; a page that does not parse ("malformed") is read again only
//     while another process shows signs of writing it (its files change,
//     or it holds a SQLite writer's lock; merely having it open is no
//     sign), and is otherwise refused as corrupt. Past
//     the deadline the start fails with a transient error, never a refusal;
//     a refusal is confirmed by a second inspection.
//   - A rollback-journal file through a read-only connection with no journal
//     pragma, which creates no file. A hot journal (the program writing it
//     stopped mid-transaction) can be rolled back only by a writable
//     connection: a writable file is checked on a copy of it and its
//     -journal in a private directory beside it, owned by this start while
//     it copies (rollback mode is rare and opt-in), after sweeping stopped
//     starts' copies and checking free space, and
//     opened normally, which rolls the journal back, unless it would be
//     refused; a read-only one is refused as hot_journal.
//
// The inspection takes the DSN's own parameters, except every journal-mode
// setting (_journal_mode, _journal, a journal_mode _pragma in any spelling)
// and mode; mode=ro in the DSN makes the whole open read-only.

// sqliteHeaderMagic starts every SQLite database file.
var sqliteHeaderMagic = []byte("SQLite format 3\x00")

// sqliteInspectionDirPrefix names the private directories the hot-journal
// check makes beside a database.
const sqliteInspectionDirPrefix = ".apexload-inspect-"

// sqliteFileUsesWAL reports whether the file's header says WAL mode (read
// and write versions 2). A file it cannot read as a database is not.
func sqliteFileUsesWAL(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	header := make([]byte, 20)
	if _, err := io.ReadFull(file, header); err != nil {
		return false
	}
	// SQLite decides WAL mode from the read version (byte 19) alone.
	return bytes.Equal(header[:16], sqliteHeaderMagic) && header[19] == 2
}

// sqliteLocation is a DSN as the store hands it to the driver: the file it
// names, its parameters, and whether it asks for a read-only open.
type sqliteLocation struct {
	path string
	// params: what the inspection keeps (sqliteInspectionParam);
	// readOnlyParams: what a store opened read-only keeps.
	params         []string
	readOnlyParams []string
	readOnly       bool
	// problem: the DSN names a file this build cannot identify as the driver
	// and SQLite would; the start fails with it instead of guessing.
	problem string
}

// sqliteDSNParam is one query parameter: as written, and decoded.
type sqliteDSNParam struct{ raw, key, value string }

// sqliteDSNParams splits a DSN query as the driver reads it (url.ParseQuery:
// decoded keys and values).
func sqliteDSNParams(query string) []sqliteDSNParam {
	var params []sqliteDSNParam
	for _, raw := range strings.Split(query, "&") {
		if raw == "" {
			continue
		}
		key, value, _ := strings.Cut(raw, "=")
		if unescaped, err := url.QueryUnescape(key); err == nil {
			key = unescaped
		}
		if unescaped, err := url.QueryUnescape(value); err == nil {
			value = unescaped
		}
		params = append(params, sqliteDSNParam{raw: raw, key: key, value: value})
	}
	return params
}

// sqlitePragmaName is the pragma a _pragma value sets, lower-cased, without
// a schema ("main.journal_mode(WAL)" and " journal_mode = WAL" are both
// journal_mode).
func sqlitePragmaName(value string) string {
	name := value
	if i := strings.IndexAny(name, "(="); i >= 0 {
		name = name[:i]
	}
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}
	return strings.ToLower(strings.Trim(strings.TrimSpace(name), "\"'`[]"))
}

// sqliteJournalModeParam reports a parameter that sets the journal mode:
// the driver's _journal_mode and _journal shorthands, or a _pragma of
// journal_mode in any spelling. A read-only inspection that ran one would
// try to rewrite a rollback-journal file and fail.
func sqliteJournalModeParam(param sqliteDSNParam) bool {
	switch param.key {
	case "_journal_mode", "_journal":
		return true
	case "_pragma":
		return sqlitePragmaName(param.value) == "journal_mode"
	}
	return false
}

// sqliteURIOnlyParams are parameters SQLite itself reads from a file: URI
// and ignores in a plain file name.
var sqliteURIOnlyParams = map[string]bool{"mode": true, "immutable": true, "cache": true, "psow": true, "nolock": true, "modeof": true}

// parseSQLiteLocation reads a plain path, a path with "?parameters", or a
// file: URI, as the driver and SQLite do: the query is everything after the
// first '?' (the driver passes a plain path to SQLite without it, so SQLite
// reads no URI parameter there), and a file: URI's path ends at '#'. It
// reports false for an in-memory database and anything without a file.
func parseSQLiteLocation(dsn string) (sqliteLocation, bool) {
	name, query := dsn, ""
	if i := strings.IndexByte(dsn, '?'); i >= 1 {
		name, query = dsn[:i], dsn[i+1:]
	}
	fileURI := strings.HasPrefix(name, "file:")
	if fileURI {
		if i := strings.IndexByte(name, '#'); i >= 0 {
			if query != "" {
				// SQLite reads no parameter after the '#'; the driver reads
				// them all.
				return sqliteLocation{problem: "has a '#' before the parameters of its file: URI; remove it"}, true
			}
			name = name[:i]
		}
		if i := strings.IndexByte(query, '#'); i >= 0 {
			// SQLite stops reading the URI's parameters there; the driver
			// does not. Which file and mode that opens is not worth
			// guessing.
			return sqliteLocation{problem: "has a '#' among the parameters of its file: URI; remove it (and what follows it up to the next parameter)"}, true
		}
	}
	params := sqliteDSNParams(query)
	if strings.TrimSpace(name) == "" || (!fileURI && name == ":memory:") {
		return sqliteLocation{}, false
	}
	// A repeated mode: the last one counts here. SQLite takes the last too,
	// except that one wider than an earlier one (mode=ro&mode=rw) makes the
	// open fail with SQLITE_PERM, which the real open then reports.
	mode := ""
	for _, param := range params {
		if param.key == "mode" {
			mode = param.value
		}
	}
	if fileURI && mode == "memory" {
		return sqliteLocation{}, false
	}
	path := name
	if fileURI {
		rest := strings.TrimPrefix(name, "file:")
		if authorityAndPath, ok := strings.CutPrefix(rest, "//"); ok {
			authority, pathPart, _ := strings.Cut(authorityAndPath, "/")
			if authority != "" && authority != "localhost" {
				return sqliteLocation{}, false
			}
			rest = "/" + pathPart
		}
		unescaped, err := sqliteURIUnescape(rest)
		if err != nil {
			return sqliteLocation{problem: fmt.Sprintf("names a file this build cannot read (%v)", err)}, true
		}
		path = unescaped
		// Only a name that is exactly :memory: (or empty) is SQLite's
		// in-memory database; a folder named x:memory:y is a folder.
		if path == ":memory:" || path == "" {
			return sqliteLocation{}, false
		}
		// file:///C:/... names the Windows path C:/... (on Windows only: on
		// any other system it names /C:/...).
		if runtime.GOOS == "windows" && len(path) >= 3 && path[0] == '/' && path[2] == ':' {
			path = path[1:]
		}
		path = filepath.FromSlash(path)
	}
	location := sqliteLocation{path: path, readOnly: mode == "ro"}
	for _, param := range params {
		switch {
		case param.key == "mode", sqliteJournalModeParam(param):
			// mode=ro opens read-only (the store opens such a file through
			// a read-only file: URI, whatever form APEXLOAD_DB has).
		case !fileURI && sqliteURIOnlyParams[param.key]:
			// Ignored by the real open of a plain path: ignored here too.
		default:
			if sqliteInspectionParam(param) {
				location.params = append(location.params, param.raw)
			}
			if sqliteInspectionParam(param) || sqliteReadOnlyOpenParams[param.key] {
				location.readOnlyParams = append(location.readOnlyParams, param.raw)
			}
		}
	}
	return location, path != ""
}

// sqliteInspectionParam reports a parameter of APEXLOAD_DB the read-only
// inspection keeps: the file's identity and how it is opened (vfs,
// immutable, nolock) and the busy timeout. Any other may write or need to
// (a _pragma such as optimize or auto_vacuum, _auto_vacuum/_vacuum,
// _txlock=immediate), which a read-only connection refuses, and none
// changes what the inspection reads. The real read-write open keeps them
// all.
func sqliteInspectionParam(param sqliteDSNParam) bool {
	switch param.key {
	case "vfs", "immutable", "nolock", "_busy_timeout", "_timeout":
		return true
	case "_pragma":
		return sqlitePragmaName(param.value) == "busy_timeout"
	}
	return false
}

// sqliteCheckInspectionParams opens an in-memory database with the
// inspection's vfs and busy-timeout parameters, so one SQLite or its driver
// rejects fails here, before any inspection of the file.
func sqliteCheckInspectionParams(location sqliteLocation) error {
	var checked []string
	for _, param := range sqliteDSNParams(strings.Join(location.params, "&")) {
		if param.key != "immutable" && param.key != "nolock" {
			checked = append(checked, param.raw)
		}
	}
	if len(checked) == 0 {
		return nil
	}
	db, err := sql.Open("sqlite", "file:apexload-dsn-check?mode=memory&"+strings.Join(checked, "&"))
	if err != nil {
		return err
	}
	defer db.Close()
	return db.Ping()
}

// sqliteReadOnlyOpenParams are, beyond the inspection's, the parameters a
// store opened read-only keeps: how values read back are converted. Its
// other tuning (pragmas, _auto_vacuum, _query_only, _txlock) is dropped.
var sqliteReadOnlyOpenParams = map[string]bool{
	"_time_format": true, "_time_integer_format": true, "_timezone": true, "_inttotime": true, "_texttotime": true, "_dqs": true, "_error_rc": true,
}

// sqliteURIUnescape decodes a file: URI's path as SQLite does: %HH is the
// byte HH, and a '%' not followed by two hex digits stands for itself.
// A %00 (SQLite ends the name there) is an error.
func sqliteURIUnescape(text string) (string, error) {
	var decoded strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '%' && i+2 < len(text) && isHexDigit(text[i+1]) && isHexDigit(text[i+2]) {
			value := unhexDigit(text[i+1])<<4 | unhexDigit(text[i+2])
			if value == 0 {
				return "", errors.New("its path holds %00")
			}
			decoded.WriteByte(value)
			i += 2
			continue
		}
		decoded.WriteByte(text[i])
	}
	return decoded.String(), nil
}

func isHexDigit(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

func unhexDigit(c byte) byte {
	switch {
	case '0' <= c && c <= '9':
		return c - '0'
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10
	}
	return c - 'A' + 10
}

// sqliteFileURI is the file: URI of an absolute path. A Windows path
// (C:\...) becomes file:///C:/..., not file://C:/..., where SQLite would read
// the drive letter as the URI authority.
func sqliteFileURI(absolute string) string {
	path := filepath.ToSlash(absolute)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

// dsn is the location's parameters on path, plus extra.
func (l sqliteLocation) dsn(path string, extra ...string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	params := append([]string(nil), l.params...)
	hasBusyTimeout := false
	for _, param := range sqliteDSNParams(strings.Join(params, "&")) {
		if param.key == "_busy_timeout" || param.key == "_timeout" || (param.key == "_pragma" && sqlitePragmaName(param.value) == "busy_timeout") {
			hasBusyTimeout = true
		}
	}
	if !hasBusyTimeout {
		params = append(params, "_pragma=busy_timeout(5000)")
	}
	params = append(params, extra...)
	return sqliteFileURI(absolute) + "?" + strings.Join(params, "&"), nil
}

// sqlitePreflight is what the inspection learned about the file.
type sqlitePreflight struct {
	location sqliteLocation
	exists   bool
	wal      bool
	// readOnly: the DSN says mode=ro, or this process cannot write the file.
	readOnly bool
	// immutable: a clean WAL file in a read-only directory, opened with
	// immutable=1 because no -shm can be created beside it.
	immutable bool
}

func sqliteDirWritable(dir string) bool {
	probe, err := os.CreateTemp(dir, ".apexload-write-probe-")
	if err != nil {
		return false
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return true
}

func sqliteFileWritable(path string) bool {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	_ = file.Close()
	return true
}

func sqliteSidecarExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// sqliteReadOnlyRollback is SQLITE_READONLY_ROLLBACK: a read-only connection
// found a hot journal it cannot roll back.
const sqliteReadOnlyRollback = 776

// Seams for the hot-journal check's file operations; tests replace them.
var (
	copySQLiteInspectionFile = copySQLiteFile
	sqliteFreeBytes          = diskFreeBytes
)

// inspectSQLiteFileBeforeOpening returns the refusal for an existing file a
// start would refuse, without changing the file; nil for a file that does not
// exist, is empty of APEX Load tables, or is at the baseline.
func inspectSQLiteFileBeforeOpening(dsn string) (sqlitePreflight, error) {
	location, ok := parseSQLiteLocation(dsn)
	if !ok {
		return sqlitePreflight{}, nil
	}
	if location.problem != "" {
		return sqlitePreflight{}, fmt.Errorf("the SQLite database setting (APEXLOAD_DB) %s, so the start cannot tell which file it opens", location.problem)
	}
	preflight := sqlitePreflight{location: location, readOnly: location.readOnly}
	// SQLite names the -wal, -shm and -journal after the file a link points
	// to, so the inspection looks there too.
	path := location.path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return preflight, nil
	}
	if err != nil || info.IsDir() || info.Size() == 0 {
		// The normal open reports what is wrong with the path.
		return preflight, nil //nolint:nilerr // the store's own open reports an unusable path, with the driver's error
	}
	preflight.exists = true
	// A parameter the inspection keeps that SQLite or its driver rejects (a
	// busy timeout of "5s", an unknown vfs) is the setting's error, the
	// same in either journal mode: never a refusal of the database.
	if err := sqliteCheckInspectionParams(location); err != nil {
		return preflight, fmt.Errorf("the SQLite database setting (APEXLOAD_DB) has a parameter SQLite rejects: %w", err)
	}
	// SQLite opens a -wal that exists whatever the header's read version
	// says (and creates a -shm for it), so either makes it a WAL inspection.
	preflight.wal = sqliteFileUsesWAL(path) || sqliteSidecarExists(path+"-wal")
	// A rollback-journal database with a -journal may be one whose page 1
	// was torn mid-write: SQLite rolls a hot journal back before it reads
	// the header, so the header is judged after that decision (on the
	// rolled-back copy, or on the file once the journal is known not hot).
	if preflight.wal || !sqliteSidecarExists(path+"-journal") {
		if err := sqliteHeaderRefusal(path); err != nil {
			return preflight, err
		}
	}
	preflight.readOnly = preflight.readOnly || !sqliteFileWritable(path)
	if !preflight.wal {
		err := inspectSQLiteRollbackJournalFile(location, path, location.readOnly, !sqliteFileWritable(path))
		var refusal *SchemaRefusalError
		if errors.As(err, &refusal) {
			// A rollback-journal database has no -wal or -shm: the
			// read-only inspection creates no file at all.
			refusal.Changed = sqliteRollbackRefusalUnchanged
		}
		return preflight, err
	}
	// Without a -wal the main file holds everything: immutable=1 reads it
	// and creates nothing (a read-only connection would create an empty
	// -wal). With one, the read-only connection reads it in place. In a
	// directory this process may not write, where SQLite can create neither
	// a -wal nor a -shm, a clean file is also opened that way, whatever its
	// own mode and whether a -shm is left over.
	clean := !sqliteSidecarExists(path + "-wal")
	if clean && !sqliteDirWritable(filepath.Dir(path)) {
		preflight.immutable = true
		preflight.readOnly = true
	}
	err = inspectSQLiteWALInPlace(location, path, clean)
	var refusal *SchemaRefusalError
	if errors.As(err, &refusal) {
		// Confirmed by a second inspection: a refusal read from a page
		// another process was rewriting is not repeated.
		err = inspectSQLiteWALInPlace(location, path, clean)
	}
	return preflight, err
}

// sqliteInspectionBusy reports busy or locked: another connection holds a
// lock the read needs.
func sqliteInspectionBusy(err error) bool {
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		switch coded.Code() & 0xff {
		case 5, 6: // SQLITE_BUSY, SQLITE_LOCKED
			return true
		}
	}
	return strings.Contains(err.Error(), "database is locked") || strings.Contains(err.Error(), "database table is locked")
}

// sqliteInspectionCorrupt reports SQLITE_CORRUPT: a page that does not parse,
// because the file is damaged, or (WAL only) because another process
// rewrote it during the read.
func sqliteInspectionCorrupt(err error) bool {
	if sqliteSchemaUnparsable(err) {
		return false
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) && coded.Code()&0xff == 11 {
		return true
	}
	return strings.Contains(err.Error(), "malformed")
}

// sqliteSchemaUnparsable reports SQLite's "malformed database schema": a
// schema statement this SQLite cannot parse (newer syntax a newer build
// wrote), reported as SQLITE_CORRUPT although no page is damaged.
func sqliteSchemaUnparsable(err error) bool {
	return err != nil && strings.Contains(err.Error(), "malformed database schema")
}

// sqliteDamageRefusal is the refusal of a file SQLite cannot read as a
// database although it starts with the SQLite magic: corrupt (Start fresh,
// or a restore from a backup). That includes a file format version above 2:
// no SQLite release writes one, and a future format would change the magic.
func sqliteDamageRefusal(path string, err error) error {
	return sqliteCorruptRefusal(path, err)
}

// sqliteInspectionDamaged reports a damaged database file: SQLITE_CORRUPT,
// or SQLITE_NOTADB ("file is not a database") for a file that starts with
// the SQLite magic, which is what a damaged header (page size, payload
// fractions) gives. A file without the magic is not a SQLite database at
// all and is reported as before.
func sqliteInspectionDamaged(path string, err error) bool {
	if sqliteInspectionCorrupt(err) {
		return true
	}
	var coded interface{ Code() int }
	notADatabase := (errors.As(err, &coded) && coded.Code()&0xff == 26) || strings.Contains(err.Error(), "file is not a database")
	return notADatabase && sqliteFileHasMagic(path)
}

// sqliteHeaderRefusal is the corrupt refusal of a header no SQLite writes:
// a schema format above 4, or a file format version above 2. nil
// otherwise.
func sqliteHeaderRefusal(path string) error {
	if format, unknown := sqliteSchemaFormatAboveFour(path); unknown {
		return sqliteRefusal(SchemaRefusalCorrupt,
			fmt.Sprintf("the database file is damaged (its header names schema format %d; SQLite writes 1 to 4)", format))
	}
	if version, unknown := sqliteFileFormatVersionAboveTwo(path); unknown {
		// No SQLite release writes a file format version above 2 (a
		// future format would change the magic): damage. SQLite would
		// refuse to read it, or open it read-only and fail later.
		return sqliteRefusal(SchemaRefusalCorrupt,
			fmt.Sprintf("the database file is damaged (its header names SQLite file format version %d, which no SQLite writes)", version))
	}
	return nil
}

// sqliteFileFormatVersionAboveTwo reports a file with the SQLite magic whose
// header's write or read version (bytes 18 and 19) is above 2.
func sqliteFileFormatVersionAboveTwo(path string) (int, bool) {
	file, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer file.Close()
	header := make([]byte, 20)
	if _, err := io.ReadFull(file, header); err != nil || !bytes.Equal(header[:16], sqliteHeaderMagic) {
		return 0, false
	}
	version := int(max(header[18], header[19]))
	return version, version > 2
}

// sqliteSchemaFormatAboveFour reports a file with the SQLite magic whose
// schema format number (header bytes 44 to 47) is above 4. (0, an empty
// schema, is valid.)
func sqliteSchemaFormatAboveFour(path string) (uint32, bool) {
	file, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer file.Close()
	header := make([]byte, 48)
	if _, err := io.ReadFull(file, header); err != nil || !bytes.Equal(header[:16], sqliteHeaderMagic) {
		return 0, false
	}
	format := uint32(header[44])<<24 | uint32(header[45])<<16 | uint32(header[46])<<8 | uint32(header[47])
	return format, format > 4
}

// sqliteFileHasMagic reports whether the file starts with the 16-byte
// SQLite header string.
func sqliteFileHasMagic(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	header := make([]byte, len(sqliteHeaderMagic))
	if _, err := io.ReadFull(file, header); err != nil {
		return false
	}
	return bytes.Equal(header, sqliteHeaderMagic)
}

// sqliteFileStamps are the size and modification time of a database file
// and its -wal. (Not the -shm: a read-only connection that is the only one
// rewrites the -shm index itself.)
//
// Each stamp also holds the file's identity, read when the stamp is taken
// (sqliteFileChangeStamp: device, inode and change time on Unix; volume
// serial and file index on Windows, through an open handle), so a file deleted and re-created, or rewritten in place, with
// the same size within one modification-time tick (FAT and exFAT, HFS+,
// ext3, network shares) still counts as changed.
type sqliteFileStamps [2]struct {
	size    int64
	modTime time.Time
	exists  bool
	info    os.FileInfo
	change  string
}

func (s sqliteFileStamps) equal(other sqliteFileStamps) bool {
	for i := range s {
		if s[i].exists != other[i].exists || s[i].size != other[i].size || !s[i].modTime.Equal(other[i].modTime) || s[i].change != other[i].change {
			return false
		}
		if s[i].exists && !os.SameFile(s[i].info, other[i].info) {
			return false
		}
	}
	return true
}

func stampSQLiteFiles(path string) sqliteFileStamps {
	return stampSQLiteFilesWith(path, "-wal")
}

// stampSQLiteFilesWith stamps the database file and its sidecar.
func stampSQLiteFilesWith(path, sidecar string) sqliteFileStamps {
	var stamps sqliteFileStamps
	for i, suffix := range []string{"", sidecar} {
		if info, err := os.Stat(path + suffix); err == nil {
			// os.SameFile loads a Windows file's identity lazily, from the
			// path: compare the info with itself now so it holds the
			// identity of the file stamped, not of whatever has the name
			// when the stamps are compared.
			_ = os.SameFile(info, info)
			stamps[i].size, stamps[i].modTime, stamps[i].exists, stamps[i].info = info.Size(), info.ModTime(), true, info
			stamps[i].change = sqliteFileChangeStamp(path + suffix)
		}
	}
	return stamps
}

// Seams for the inspection's reads and its evidence of another process;
// tests replace them.
var (
	inspectSQLiteDatabaseRead = inspectSQLiteDatabase
	// sqliteAnotherProcessActive reports evidence that another process is
	// writing the database: its files changed since before (size or
	// modification time of the database or its -wal), or another process
	// holds a SQLite writer's lock on it. A process that only has it open
	// is not evidence.
	sqliteAnotherProcessActive = func(path string, before sqliteFileStamps) bool {
		return !stampSQLiteFiles(path).equal(before) || sqliteLockHeldElsewhere(path)
	}
	sqliteInspectionRetryPause = 50 * time.Millisecond
)

// sqliteCorruptRefusal is the refusal of a damaged database file.
func sqliteCorruptRefusal(path string, err error) error {
	reason := strings.TrimPrefix(err.Error(), "inspect SQLite database "+path+": ")
	return sqliteRefusal(SchemaRefusalCorrupt, fmt.Sprintf("the database file is damaged (%s)", reason))
}

// inspectSQLiteWALInPlace inspects a WAL database through a read-only
// connection to the real files. clean says no -wal existed when the start
// looked; a -wal that appears later (a writer started meanwhile) is read
// through the -shm instead of immutably.
func inspectSQLiteWALInPlace(location sqliteLocation, path string, clean bool) error {
	deadline := time.Now().Add(sqliteStartBusyDeadline)
	for {
		extra := []string{"mode=ro"}
		if clean && !sqliteSidecarExists(path+"-wal") {
			extra = append(extra, "immutable=1")
		}
		inspection, err := location.dsn(path, extra...)
		if err != nil {
			return fmt.Errorf("inspect SQLite database %s: %w", path, err)
		}
		before := stampSQLiteFiles(path)
		err = inspectSQLiteDatabaseRead(path, inspection)
		var refusal *SchemaRefusalError
		if err == nil || errors.As(err, &refusal) {
			return err
		}
		switch {
		case sqliteInspectionBusy(err):
			if time.Now().Before(deadline) {
				time.Sleep(sqliteInspectionRetryPause)
				continue
			}
			// Not a refusal: the start can be tried again.
			return fmt.Errorf("%w (another process kept it locked, so the start could not check it; start again)", err)
		case sqliteSchemaUnparsable(err) || sqliteInspectionDamaged(path, err):
			// A page (or a schema statement) that does not parse is read
			// again only while another process shows signs of rewriting the
			// database (a VACUUM rewrites the schema too); otherwise the
			// file is damaged, or a newer build wrote its schema.
			time.Sleep(sqliteInspectionRetryPause)
			if !sqliteAnotherProcessActive(path, before) {
				if sqliteSchemaUnparsable(err) {
					return inspectSQLiteUnparsableSchema(path, inspection, err)
				}
				return sqliteDamageRefusal(path, err)
			}
			if time.Now().Before(deadline) {
				continue
			}
			return fmt.Errorf("%w (another process kept changing it, so the start could not check it; start again)", err)
		}
		// Any other error: read again while another process shows signs of
		// writing (its rewrite may be what the read tripped on), then refuse.
		time.Sleep(sqliteInspectionRetryPause)
		if sqliteAnotherProcessActive(path, before) && time.Now().Before(deadline) {
			continue
		}
		if !sqliteDirWritable(filepath.Dir(path)) {
			return sqliteRefusalWith(SchemaRefusalCannotInspect, SchemaRefusalReasonReadOnlyDirectory,
				fmt.Sprintf("it is a WAL database with a -wal file in a read-only directory, where SQLite cannot create the -shm index it needs to read it (%v)", err))
		}
		return sqliteRefusalWith(SchemaRefusalCannotInspect, SchemaRefusalReasonUnreadable, fmt.Sprintf("SQLite could not read it read-only (%v)", err))
	}
}

// errSQLiteChangedDuringCopy: the database or its -journal changed while
// the hot-journal check copied them (the -journal disappeared, or another
// program rolled it back and wrote): the copy may pair files of different
// moments, so the inspection starts again.
var errSQLiteChangedDuringCopy = errors.New("the database or its -journal changed during the check")

// inspectSQLiteRollbackJournalFile inspects a file in a rollback journal
// mode, again when it changes during the hot-journal check. readOnlyOpen
// says the DSN asks for a read-only open (mode=ro); readOnlyFile that this
// process may not write the file.
func inspectSQLiteRollbackJournalFile(location sqliteLocation, path string, readOnlyOpen, readOnlyFile bool) error {
	for attempt := 1; ; attempt++ {
		err := inspectSQLiteRollbackJournalAttempt(location, path, readOnlyOpen, readOnlyFile)
		if !errors.Is(err, errSQLiteChangedDuringCopy) {
			return err
		}
		if attempt == 3 {
			return fmt.Errorf("inspect SQLite database %s: another process kept finishing and starting transactions, so the start could not check it; start again", path)
		}
	}
}

// inspectSQLiteRollbackJournalOnce is one attempt for a file this process
// may write (or not), opened as the DSN says (tests).
func inspectSQLiteRollbackJournalOnce(location sqliteLocation, path string, readOnly bool) error {
	return inspectSQLiteRollbackJournalAttempt(location, path, location.readOnly, readOnly && !location.readOnly)
}

func inspectSQLiteRollbackJournalAttempt(location sqliteLocation, path string, readOnlyOpen, readOnlyFile bool) error {
	inspection, err := location.dsn(path, "mode=ro")
	if err != nil {
		return fmt.Errorf("inspect SQLite database %s: %w", path, err)
	}
	err = inspectSQLiteDatabaseRead(path, inspection)
	var coded interface{ Code() int }
	if !errors.As(err, &coded) || coded.Code() != sqliteReadOnlyRollback {
		// No hot journal to roll back first: the header is judged now
		// (inspectSQLiteFileBeforeOpening left it to this decision).
		if headerErr := sqliteHeaderRefusal(path); headerErr != nil {
			return headerErr
		}
	}
	if sqliteSchemaUnparsable(err) && !errors.As(err, new(*SchemaRefusalError)) {
		// Read under a shared lock: no other process is rewriting it.
		return inspectSQLiteUnparsableSchema(path, inspection, err)
	}
	if err != nil && !errors.As(err, new(*SchemaRefusalError)) && sqliteInspectionDamaged(path, err) {
		// A rollback-journal database is read under a shared lock, so a
		// page that does not parse is damage, not another process's write.
		return sqliteDamageRefusal(path, err)
	}
	if !errors.As(err, &coded) || coded.Code() != sqliteReadOnlyRollback {
		return err
	}
	const hot = "its -journal file holds a transaction the program that last wrote it did not finish (a hot journal), and "
	switch {
	case readOnlyFile && readOnlyOpen:
		// Both: the file is what must change first; mode=ro is named too,
		// so one start says everything.
		return sqliteRefusalWith(SchemaRefusalHotJournal, SchemaRefusalReasonReadOnlyFile,
			hot+"the file is read-only (and APEXLOAD_DB also opens it read-only, mode=ro), so it cannot be rolled back here")
	case readOnlyFile:
		return sqliteRefusalWith(SchemaRefusalHotJournal, SchemaRefusalReasonReadOnlyFile,
			hot+"the file is read-only, so it cannot be rolled back here")
	case readOnlyOpen:
		return sqliteRefusalWith(SchemaRefusalHotJournal, SchemaRefusalReasonReadOnlyOpen,
			hot+"the database is opened read-only (mode=ro in APEXLOAD_DB), so it cannot be rolled back here")
	}
	// A writable file: a writable open rolls the journal back, as SQLite
	// does for every program. Whether the start would then refuse it is
	// decided on a copy, so the real file is rolled back only when it opens.
	// A refusal decided on a copy is confirmed on a second, independent
	// copy: a journal swapped during one copy in a way the stamps cannot
	// see would not give the same answer twice.
	first := checkSQLiteHotJournalCopy(location, path)
	var refusal *SchemaRefusalError
	if !errors.As(first, &refusal) || refusal.Reason == SchemaRefusalReasonNoFreeSpace || refusal.Reason == SchemaRefusalReasonCopyFailed {
		return first
	}
	second := checkSQLiteHotJournalCopy(location, path)
	var confirmed *SchemaRefusalError
	if errors.As(second, &confirmed) && confirmed.Cause == refusal.Cause {
		return first
	}
	return errSQLiteChangedDuringCopy
}

// checkSQLiteHotJournalCopy decides a writable hot-journal database on a
// copy of it and its -journal in a private directory beside it.
func checkSQLiteHotJournalCopy(location sqliteLocation, path string) error {
	// Stale copies a stopped start left go first, so a crash loop cannot
	// stack them; a concurrent start's copy is owned and kept.
	sweepSQLiteInspectionDirs(filepath.Dir(path))
	// The copy of the database and its -journal, and room for the copy's
	// rollback, which can write the journal's pages back past the end of
	// the copied file (a transaction that shrank the database): up to the
	// database plus twice the journal.
	var needed int64
	for _, suffix := range []string{"", "-journal", "-journal"} {
		if info, err := os.Stat(path + suffix); err == nil {
			needed += info.Size()
		}
	}
	const hot = "its -journal file holds a transaction the program that last wrote it did not finish (a hot journal), and "
	const orOpen = ", or open it with the build that wrote it, which rolls the journal back"
	cannotCopy := func(reason string) error {
		return sqliteRefusalWith(SchemaRefusalHotJournal, SchemaRefusalReasonCopyFailed,
			hot+reason+"; make sure the folder beside it can be written"+orOpen)
	}
	if free, ok := sqliteFreeBytes(filepath.Dir(path)); ok && free < uint64(needed) {
		return sqliteRefusalWith(SchemaRefusalHotJournal, SchemaRefusalReasonNoFreeSpace,
			hot+fmt.Sprintf("there is not enough free space beside the database to check it safely (needs %d bytes, %d free); free space beside it", needed, free)+orOpen)
	}
	dir, release, err := makeSQLiteInspectionDir(filepath.Dir(path))
	if err != nil {
		return cannotCopy(fmt.Sprintf("a copy to check it safely could not be made beside it (%v)", err))
	}
	defer func() {
		release()
		_ = os.RemoveAll(dir)
	}()
	copied := filepath.Join(dir, "inspect.db")
	// The two files are copied one after the other with no lock held: a
	// program that rolls the journal back and writes in between would pair
	// the crashed database with another transaction's journal. Any change
	// to either file during the copy starts the check again.
	before := stampSQLiteFilesWith(path, "-journal")
	for _, suffix := range []string{"", "-journal"} {
		if err := copySQLiteInspectionFile(path+suffix, copied+suffix); err != nil {
			if suffix == "-journal" && errors.Is(err, fs.ErrNotExist) {
				return errSQLiteChangedDuringCopy
			}
			return cannotCopy(fmt.Sprintf("a copy to check it safely could not be made beside it (needs %d bytes: %v)", needed, err))
		}
	}
	if !stampSQLiteFilesWith(path, "-journal").equal(before) {
		return errSQLiteChangedDuringCopy
	}
	inspection, err := location.dsn(copied)
	if err != nil {
		return cannotCopy(fmt.Sprintf("its copy could not be opened (%v)", err))
	}
	readErr := inspectSQLiteDatabaseRead(path, inspection)
	// The read rolled the copy's journal back: its header is what the
	// database's will be once the start rolls the real one back.
	if headerErr := sqliteHeaderRefusal(copied); headerErr != nil {
		return headerErr
	}
	if err := readErr; err != nil {
		var refusal *SchemaRefusalError
		if errors.As(err, &refusal) {
			return err
		}
		if sqliteSchemaUnparsable(err) {
			return inspectSQLiteUnparsableSchema(path, inspection, err)
		}
		if sqliteInspectionDamaged(copied, err) {
			// The error names the database (path), not the copy.
			return sqliteDamageRefusal(path, err)
		}
		return sqliteRefusalWith(SchemaRefusalHotJournal, SchemaRefusalReasonUnreadable,
			hot+fmt.Sprintf("its copy, made to check it safely, could not be read (%v)", err)+orOpen)
	}
	return nil
}

// sqliteInspectionOwnerFile is the file in an inspection directory its
// start holds locked (Unix) or open (Windows) while it copies and checks.
const sqliteInspectionOwnerFile = "owner.lock"

// sqliteInspectionOwnerGrace: a sweep never claims an owner file younger
// than this, so a start between creating and locking its owner file keeps
// its directory.
var sqliteInspectionOwnerGrace = 10 * time.Second

// makeSQLiteInspectionDir makes a private inspection directory beside the
// database, owned by this start until release is called.
func makeSQLiteInspectionDir(parent string) (string, func(), error) {
	dir, err := os.MkdirTemp(parent, sqliteInspectionDirPrefix)
	if err != nil {
		return "", nil, err
	}
	release, err := holdSQLiteInspectionOwner(filepath.Join(dir, sqliteInspectionOwnerFile))
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	return dir, release, nil
}

// sweepSQLiteInspectionDirs removes the private directories stopped starts
// left beside the database: one whose owner file no start holds, or, without
// an owner file (a start stopped before writing it), one older than a
// minute. A concurrent start's directory is owned, however long its copy
// takes.
func sweepSQLiteInspectionDirs(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), sqliteInspectionDirPrefix) {
			continue
		}
		inspection := filepath.Join(dir, entry.Name())
		owner := filepath.Join(inspection, sqliteInspectionOwnerFile)
		if info, err := os.Lstat(owner); err == nil {
			// An owner file is created, then locked: one younger than the
			// grace may not be locked yet, and is never claimed.
			// A modification time more than a minute in the future (a
			// clock stepped back, a file server's clock ahead) never ages
			// past the grace, so it counts as stale too: the claim, not
			// the age, is the ownership test. (A smaller skew is left to
			// age, so a start that has not locked its file yet keeps it.)
			if age := time.Since(info.ModTime()); (age > sqliteInspectionOwnerGrace || age < -time.Minute) && claimSQLiteInspectionOwner(owner) {
				_ = os.RemoveAll(inspection)
			}
			continue
		}
		if info, err := entry.Info(); err == nil {
			// Without an owner file only age tells: more than a minute
			// old, or more than an hour in the future.
			if age := time.Since(info.ModTime()); age > time.Minute || age < -time.Hour {
				_ = os.RemoveAll(inspection)
			}
		}
	}
}

// copySQLiteFile copies from to a new file to and checks the copy is whole.
func copySQLiteFile(from, to string) error {
	source, err := os.Open(from)
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	target, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	written, err := io.Copy(target, source)
	if closeErr := target.Close(); err == nil {
		err = closeErr
	}
	if err == nil && written != info.Size() {
		err = fmt.Errorf("copied %d of %d bytes of %s", written, info.Size(), from)
	}
	return err
}

// sqliteRefusal is a refusal of a SQLite database found by the preflight.
func sqliteRefusal(cause SchemaRefusalCause, detail string) error {
	probe := &SQLiteStore{db: &storeDB{dialect: storeDialectSQLite}}
	return probe.refuseSchemaStart(cause, detail)
}

// sqliteRefusalWith is sqliteRefusal with the reason that stopped the check.
func sqliteRefusalWith(cause SchemaRefusalCause, reason SchemaRefusalReason, detail string) error {
	err := sqliteRefusal(cause, detail)
	refusal := err.(*SchemaRefusalError)
	refusal.Reason = reason
	if reason == SchemaRefusalReasonUnparsableSchema {
		// Not a file left open: opening it again changes nothing.
		refusal.Remedy = "A newer build of APEX Load most likely wrote it: open it with that build, or restore a backup this build can read."
	}
	return err
}

// inspectSQLiteDatabase runs the start decision through dsn. path names the
// database in messages.
func inspectSQLiteDatabase(path, dsn string) error {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("inspect SQLite database %s: %w", path, err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	probe := newSQLStore(db, storeDialectSQLite, StoreBackendInfo{Type: "sqlite"})
	probe.beginSchemaBoot()
	defer probe.endSchemaBoot()
	if _, err := probe.inspectSchemaStart(); err != nil {
		var refusal *SchemaRefusalError
		if errors.As(err, &refusal) {
			return err
		}
		return fmt.Errorf("inspect SQLite database %s: %w", path, err)
	}
	return nil
}

// inspectSQLiteUnparsableSchema decides a database whose schema SQLite
// cannot parse ("malformed database schema", whatever the message after
// it: a syntax error, an unknown table option, datatype, function or
// collation, a statement naming a missing table or column, an invalid root
// page). The ledger decides, read first and still read-only, with
// writable_schema on (which skips the statements that do not parse):
//
//   - a ledger newer than this build: newer_build (a newer build wrote it);
//   - a ledger this build knows (its own baseline, a pre-baseline or legacy
//     one, a different draft of the baseline, a baseline missing tables):
//     corrupt, with Start fresh and the backup advice; at the baseline the
//     detail says the database holds an object this build cannot parse
//     (damage, or an index or view a newer SQLite added);
//   - no APEX Load tables at all: foreign_objects;
//   - another refusal of that read (a foreign ledger, tables without a
//     ledger): as it is;
//   - a ledger that cannot be read: corrupt when that read itself fails on
//     a damaged page (SQLITE_CORRUPT, SQLITE_NOTADB), for structural damage
//     this build recognises (an invalid root page, an orphan index), or
//     when the ledger table's own stored statement is plainly damaged (not
//     CREATE ... TABLE schema_migrations); cannot_inspect
//     (unparsable_schema) otherwise, with no Start fresh. A ledger table
//     whose statement does not parse is never a foreign ledger.
//
// The read drops the user's own pragmas (sqliteSchemaSkippingDSN): one that
// loads the schema (cache_size) would otherwise run before writable_schema.
func inspectSQLiteUnparsableSchema(path, dsn string, cause error) error {
	reason := strings.TrimPrefix(cause.Error(), "inspect SQLite database "+path+": ")
	skipping := sqliteSchemaSkippingDSN(dsn)
	err := inspectSQLiteDatabaseRead(path, skipping)
	var refusal *SchemaRefusalError
	if errors.As(err, &refusal) {
		switch refusal.Cause {
		case SchemaRefusalPreBaseline, SchemaRefusalFingerprintMismatch, SchemaRefusalIncompleteBaseline:
			return sqliteRefusal(SchemaRefusalCorrupt, fmt.Sprintf("the database file is damaged: its schema, which this build knows, holds a statement that does not parse (%s)", reason))
		}
		return err
	}
	if err == nil {
		known, knownErr := sqliteHasApplicationTables(skipping)
		switch {
		case knownErr != nil:
		case !known:
			return sqliteRefusal(SchemaRefusalForeignObjects,
				fmt.Sprintf("it holds no APEX Load tables, and an object this build's SQLite cannot parse (%s); another application's database", reason))
		default:
			return sqliteRefusal(SchemaRefusalCorrupt,
				fmt.Sprintf("it holds an object this build cannot parse (%s): a damaged schema, or an index, view or table another program (a newer SQLite) added to it", reason))
		}
	}
	if errors.Is(err, errSchemaLedgerNotParsed) {
		// The ledger table's own statement does not parse: its rows
		// cannot be read. Text no SQLite writes for it is damage.
		if sqliteLedgerStatementDamaged(skipping) {
			return sqliteRefusal(SchemaRefusalCorrupt,
				fmt.Sprintf("the database file is damaged: the statement that creates its schema_migrations ledger is not one SQLite writes (%s)", reason))
		}
	} else if err != nil && sqliteInspectionDamaged(path, err) {
		// The read that skips unparsable statements failed on a page:
		// damage, whatever the first error said.
		second := strings.TrimPrefix(err.Error(), "inspect SQLite database "+path+": ")
		return sqliteRefusal(SchemaRefusalCorrupt, fmt.Sprintf("the database file is damaged (%s; then %s)", reason, second))
	}
	texts := []string{reason}
	if err != nil {
		texts = append(texts, err.Error())
	}
	for _, text := range texts {
		if strings.Contains(text, "invalid rootpage") || strings.Contains(text, "orphan index") {
			return sqliteRefusal(SchemaRefusalCorrupt, fmt.Sprintf("the database file is damaged (%s)", reason))
		}
	}
	return sqliteRefusalWith(SchemaRefusalCannotInspect, SchemaRefusalReasonUnparsableSchema,
		fmt.Sprintf("its schema holds a statement this build's SQLite cannot parse (%s), and its ledger could not be read; a newer build most likely wrote it", reason))
}

// sqliteSkippingReadParams are the only parameters the read that skips
// unparsable statements keeps: the file's identity and how it is opened
// (vfs, mode, immutable, nolock) and the busy timeout. Every other one may
// defeat that read: the driver runs _pragma values in sorted order
// (busy_timeout first), so one that loads the schema (cache_size) would run
// before writable_schema; _auto_vacuum (_vacuum) loads it too, and
// _defensive turns writable_schema off. None changes what a read-only
// inspection reads.
var sqliteSkippingReadParams = map[string]bool{"vfs": true, "mode": true, "immutable": true, "nolock": true, "_busy_timeout": true, "_timeout": true}

// sqliteSchemaSkippingDSN is dsn for the read that skips unparsable
// statements: writable_schema on, and only sqliteSkippingReadParams (and a
// busy_timeout _pragma) of dsn's own.
func sqliteSchemaSkippingDSN(dsn string) string {
	base, query, _ := strings.Cut(dsn, "?")
	var kept []string
	for _, param := range sqliteDSNParams(query) {
		if sqliteSkippingReadParams[param.key] || (param.key == "_pragma" && sqlitePragmaName(param.value) == "busy_timeout") {
			kept = append(kept, param.raw)
		}
	}
	kept = append(kept, "_pragma=writable_schema(1)")
	return base + "?" + strings.Join(kept, "&")
}

// sqliteLedgerStatementShape is how every SQLite writes a CREATE TABLE
// statement for the ledger: CREATE, any words, TABLE, then the name, before
// the column list.
var sqliteLedgerStatementShape = regexp.MustCompile(`(?is)^\s*CREATE\b[^(]*\bTABLE\b[^(]*schema_migrations`)

// sqliteLedgerStatementDamaged reports whether the stored statement of the
// schema_migrations table is plainly damaged: not CREATE ... TABLE
// schema_migrations, or holding control bytes. (A statement of that shape
// that does not parse may be a newer SQLite's syntax.)
func sqliteLedgerStatementDamaged(dsn string) bool {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return false
	}
	defer db.Close()
	var statement sql.NullString
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND lower(name) = 'schema_migrations'`).Scan(&statement); err != nil {
		return false
	}
	for _, r := range statement.String {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == utf8.RuneError {
			return true
		}
	}
	return !sqliteLedgerStatementShape.MatchString(statement.String)
}

// sqliteHasApplicationTables reports whether the database names any table
// APEX Load creates (read through dsn, which skips unparsable statements).
func sqliteHasApplicationTables(dsn string) (bool, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return false, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT lower(name) FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		return false, err
	}
	known := applicationTableNames(storeDialectSQLite)
	found := false
	err = collectRows(rows, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		found = found || known[name]
		return nil
	})
	return found, err
}

// sqliteReadOnlyDSN opens a database read-only: mode=ro, and only the
// parameters a read-only connection can honour (no journal_mode, which
// would have to rewrite a rollback-journal file, and no other pragma that
// may write).
func sqliteReadOnlyDSN(location sqliteLocation, immutable bool) (string, error) {
	location.params = location.readOnlyParams
	if immutable {
		return location.dsn(location.path, "mode=ro", "immutable=1", "_pragma=foreign_keys(ON)")
	}
	return location.dsn(location.path, "mode=ro", "_pragma=foreign_keys(ON)")
}
