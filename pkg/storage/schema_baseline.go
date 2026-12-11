package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Fresh baseline (data-model remediation WP3.1). The schema starts as a fresh
// install: init() builds an empty database in one transaction from one
// CREATE TABLE per table, then the indexes, triggers, functions, seed rows and
// (on PostgreSQL) foreign keys, and records one ledger row (version 100,
// baseline). A database already at the baseline gets no DDL. Anything else,
// including every database an earlier build created, is refused before any
// statement changes it.

// ErrSchemaStartRefused matches (errors.Is) every SchemaRefusalError.
var ErrSchemaStartRefused = errors.New("database refused")

// StartFreshRemedyClause is the part of a SQLite refusal's remedy that
// names the desktop app's Start fresh; the desktop removes it where it offers
// no Start fresh button.
const StartFreshRemedyClause = ", or in the desktop app choose Start fresh"

// SchemaRefusalCause names why a start refused the database.
type SchemaRefusalCause string

const (
	// SchemaRefusalPreBaseline: the ledger records releases of the schema
	// before the fresh baseline (an earlier build created the database).
	SchemaRefusalPreBaseline SchemaRefusalCause = "pre_baseline"
	// SchemaRefusalTablesWithoutLedger: tables with APEX Load names but no
	// schema_migrations ledger.
	SchemaRefusalTablesWithoutLedger SchemaRefusalCause = "tables_without_ledger"
	// SchemaRefusalForeignObjects: views or other non-table relations with
	// the names of APEX Load tables.
	SchemaRefusalForeignObjects SchemaRefusalCause = "foreign_objects"
	// SchemaRefusalForeignLedger: a schema_migrations table that is not APEX
	// Load's ledger, or one with no rows or versions this build does not know.
	SchemaRefusalForeignLedger SchemaRefusalCause = "foreign_ledger"
	// SchemaRefusalFingerprintMismatch: the baseline row was written by a
	// build of a different draft of the baseline.
	SchemaRefusalFingerprintMismatch SchemaRefusalCause = "fingerprint_mismatch"
	// SchemaRefusalNewerBuild: the ledger records a version above this
	// build's.
	SchemaRefusalNewerBuild SchemaRefusalCause = "newer_build"
	// SchemaRefusalMissingSchema: the first schema the PostgreSQL search_path
	// names does not exist (or it names none).
	SchemaRefusalMissingSchema SchemaRefusalCause = "missing_schema"
	// SchemaRefusalSchemaNotUsable: the first schema the PostgreSQL
	// search_path names exists, but the login has no USAGE privilege on it.
	SchemaRefusalSchemaNotUsable SchemaRefusalCause = "schema_not_usable"
	// SchemaRefusalHotJournal: a SQLite rollback-journal database has a hot
	// journal (the program that last wrote it stopped mid-transaction) and
	// is read-only, or a copy to check it safely could not be made beside it.
	SchemaRefusalHotJournal SchemaRefusalCause = "hot_journal"
	// SchemaRefusalIncompleteBaseline: the ledger records the baseline, but
	// tables the baseline creates are missing.
	SchemaRefusalIncompleteBaseline SchemaRefusalCause = "incomplete_baseline"
	// SchemaRefusalCannotInspect: a SQLite database the start cannot read
	// without changing it, or cannot decide (sqlite_preflight.go: a WAL
	// database's -wal in a read-only folder or one SQLite cannot read, a
	// rollback-journal or WAL database whose schema this build cannot parse
	// and whose ledger cannot be read), so it is not opened.
	SchemaRefusalCannotInspect SchemaRefusalCause = "cannot_inspect"
	// SchemaRefusalCorrupt: SQLite found a damaged page in the database file
	// and no other process was changing it.
	SchemaRefusalCorrupt SchemaRefusalCause = "corrupt"
	// SchemaRefusalTriggerFunctionsChanged: a PostgreSQL revision-tracking
	// function's body or search_path is not the baseline's for this schema
	// (a schema renamed after its build, a function replaced or repointed),
	// so writes would bump no counter or another schema's.
	SchemaRefusalTriggerFunctionsChanged SchemaRefusalCause = "trigger_functions_changed"
	// SchemaRefusalPendingMigrationsReadOnly: the database is this build's
	// baseline with schema migrations still to apply, but the controller may
	// not change it (a read-only file or open, a read-only PostgreSQL login
	// or session, a standby). Nothing was applied.
	SchemaRefusalPendingMigrationsReadOnly SchemaRefusalCause = "pending_migrations_read_only"
)

// SchemaRefusalReason says, for hot_journal and cannot_inspect, what stopped
// the check, and for trigger_functions_changed whether the functions are
// only missing; empty for other causes.
type SchemaRefusalReason string

const (
	// SchemaRefusalReasonReadOnlyFile: a hot journal in a read-only file.
	SchemaRefusalReasonReadOnlyFile SchemaRefusalReason = "read_only_file"
	// SchemaRefusalReasonNoFreeSpace: too little free space beside the
	// database for the hot-journal check's copy.
	SchemaRefusalReasonNoFreeSpace SchemaRefusalReason = "no_free_space"
	// SchemaRefusalReasonCopyFailed: the hot-journal check's copy could not
	// be made or checked (a read-only folder, say).
	SchemaRefusalReasonCopyFailed SchemaRefusalReason = "copy_failed"
	// SchemaRefusalReasonReadOnlyDirectory: a WAL database with a -wal in a
	// directory this process may not write.
	SchemaRefusalReasonReadOnlyDirectory SchemaRefusalReason = "read_only_directory"
	// SchemaRefusalReasonUnreadable: SQLite could not read it read-only (or,
	// for a hot journal, could not read the copy made to check it).
	SchemaRefusalReasonUnreadable SchemaRefusalReason = "unreadable"
	// SchemaRefusalReasonUnparsableSchema: a schema statement this SQLite
	// cannot parse (likely newer syntax), and its ledger could not decide.
	SchemaRefusalReasonUnparsableSchema SchemaRefusalReason = "unparsable_schema"
	// SchemaRefusalReasonReadOnlyOpen: a hot journal in a database the DSN
	// opens read-only (mode=ro); the file itself may be writable.
	SchemaRefusalReasonReadOnlyOpen SchemaRefusalReason = "read_only_open"
	// SchemaRefusalReasonFunctionsMissing: PostgreSQL revision-tracking
	// functions are missing (nothing renamed or replaced), or repair mode
	// could not re-create them; repair mode is the remedy.
	SchemaRefusalReasonFunctionsMissing SchemaRefusalReason = "functions_missing"
)

// SchemaRefusalError is the error a start returns when it refuses the
// database. Nothing in the database was changed.
type SchemaRefusalError struct {
	Cause SchemaRefusalCause
	// Reason says what stopped the check (hot_journal, cannot_inspect).
	Reason SchemaRefusalReason
	// Backend is "sqlite" or "postgres".
	Backend string
	// Where names the database: "this SQLite database" or the PostgreSQL
	// schema.
	Where string
	// Detail says what was found.
	Detail string
	// Remedy says what to do instead; it never suggests deleting anything.
	Remedy string
	// Changed replaces "Nothing in it was changed." in the message: for a
	// SQLite database it says exactly what the inspection may have touched
	// (sqliteRefusalUnchanged: a -shm index may be created).
	Changed string
}

// Error names the cause in parentheses, as the runbook's table does:
// "database refused (pre_baseline): this SQLite database cannot be opened
// by this build: ...".
func (e *SchemaRefusalError) Error() string {
	changed := e.Changed
	if changed == "" {
		changed = "Nothing in it was changed."
	}
	return fmt.Sprintf("%s (%s): %s cannot be opened by this build: %s. %s %s", ErrSchemaStartRefused, e.Cause, e.Where, e.Detail, changed, e.Remedy)
}

// LogAttrs are the structured fields a refusal is logged with.
func (e *SchemaRefusalError) LogAttrs() []any {
	return []any{"cause", string(e.Cause), "reason", string(e.Reason), "where", e.Where, "detail", e.Detail, "remedy", e.Remedy, "start_fresh", e.StartsFreshInstead()}
}

func (e *SchemaRefusalError) Is(target error) bool { return target == ErrSchemaStartRefused }

// StartsFreshInstead reports whether starting on a new, empty database is
// the remedy (as the desktop app's Start fresh does): true for a database an
// earlier build or a different baseline draft created, one missing baseline
// tables or a damaged one (moved aside, it can still be restored from or
// recovered); false for one
// a newer build created, which that build can still open, a schema that only
// needs creating or a grant, and a hot journal, which must stay next to its
// database to be rolled back.
func (e *SchemaRefusalError) StartsFreshInstead() bool {
	switch e.Cause {
	case SchemaRefusalNewerBuild, SchemaRefusalMissingSchema, SchemaRefusalSchemaNotUsable, SchemaRefusalHotJournal, SchemaRefusalCannotInspect,
		SchemaRefusalTriggerFunctionsChanged, SchemaRefusalPendingMigrationsReadOnly:
		return false
	}
	return true
}

// legacyApplicationTableNames are tables that only builds before the baseline
// created. Finding one is enough to recognise such a database, even when it
// holds none of the baseline's tables.
var legacyApplicationTableNames = []string{
	"schema_backfills", "object_activity_migrations",
	"import_source_artifacts", "import_source_revisions", "import_batches",
}

var anyCreateTableNamePattern = regexp.MustCompile(`(?i)\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-z_][a-z0-9_]*)`)

// applicationTableNames lists every table name an APEX Load build creates,
// in lower case.
func applicationTableNames(dialect storeDialect) map[string]bool {
	names := map[string]bool{}
	for _, statement := range schemaCreateTableStatementsFor(dialect) {
		for _, match := range createTableNamePattern.FindAllStringSubmatch(statement, -1) {
			names[strings.ToLower(match[1])] = true
		}
	}
	for _, migration := range schemaMigrations {
		for _, statement := range migration.statements(dialect) {
			for _, match := range anyCreateTableNamePattern.FindAllStringSubmatch(statement, -1) {
				names[strings.ToLower(match[1])] = true
			}
		}
	}
	for _, name := range legacyApplicationTableNames {
		names[name] = true
	}
	return names
}

type schemaStart int

const (
	schemaStartEmpty schemaStart = iota + 1
	// schemaStartAtBaseline: the ledger records the baseline and every
	// migration of this build (the database is at head).
	schemaStartAtBaseline
	// schemaStartPending: the ledger records the baseline and a strict
	// prefix of this build's migrations; init() applies the rest (WP3.2).
	// It is never a refusal.
	schemaStartPending
)

// schemaRelation is one named relation of the database: SQLite tables,
// views and indexes (one name space), or PostgreSQL pg_class entries.
type schemaRelation struct {
	name string
	kind string // "table" for a base table
}

func (s *SQLiteStore) listSchemaRelations() ([]schemaRelation, error) {
	query := `SELECT name, type FROM sqlite_master WHERE type IN ('table', 'view', 'index', 'trigger') AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`
	if s.db.dialect == storeDialectPostgres {
		query = `SELECT c.relname, CASE c.relkind WHEN 'r' THEN 'table' WHEN 'p' THEN 'partitioned table' WHEN 'v' THEN 'view'
				WHEN 'm' THEN 'materialized view' WHEN 'f' THEN 'foreign table' WHEN 'S' THEN 'sequence' WHEN 'i' THEN 'index'
				WHEN 'I' THEN 'partitioned index' WHEN 'c' THEN 'composite type' ELSE c.relkind::text END
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema()`
	}
	rows, err := s.db.Query(query)
	if err != nil {
		return nil, fmt.Errorf("list schema relations: %w", err)
	}
	var relations []schemaRelation
	err = collectRows(rows, func(rows *sql.Rows) error {
		var relation schemaRelation
		if err := rows.Scan(&relation.name, &relation.kind); err != nil {
			return err
		}
		relations = append(relations, relation)
		return nil
	})
	return relations, err
}

// inspectSchemaStart decides, without changing anything, what init() does
// with the database: build the baseline (empty), nothing (at the baseline),
// or refuse (any other state, returned as a *SchemaRefusalError).
func (s *SQLiteStore) inspectSchemaStart() (schemaStart, error) {
	if s.db.dialect == storeDialectPostgres {
		if _, err := s.requirePostgresTargetSchema(); err != nil {
			return 0, err
		}
	}
	relations, err := s.listSchemaRelations()
	if err != nil {
		return 0, err
	}
	known := applicationTableNames(s.db.dialect)
	if s.db.dialect == storeDialectPostgres {
		for _, table := range []insertSeqTable{auditEventsTable, objectActivityTable} {
			known[table.sequence()] = true
		}
	}
	releases := schemaReleasesFor(s.db.dialect)
	current := releases[len(releases)-1]
	// A newer build decides first: it may have turned a table into a view,
	// or added objects under names this build gives its own, and what it
	// wrote is not this build's to judge.
	if newest, ok := s.newestLedgerVersion(relations); ok && newest > current.Version {
		return 0, s.refuseSchemaStart(SchemaRefusalNewerBuild,
			fmt.Sprintf("database schema version %d is newer than supported version %d; a later build created it", newest, current.Version))
	}
	var tables, foreign []string
	ledgerPresent := false
	for _, relation := range relations {
		// SQLite trigger names do not share the tables' name space: a
		// trigger named users stands in for no table. (The empty-database
		// check below still compares them with the baseline's triggers.)
		if s.db.dialect == storeDialectSQLite && relation.kind == "trigger" {
			continue
		}
		// SQLite names are case-insensitive: "USERS" is the users table.
		name := relation.name
		if s.db.dialect == storeDialectSQLite {
			name = strings.ToLower(name)
		}
		if !known[name] {
			continue
		}
		expected := "table"
		if strings.HasSuffix(name, "_insert_seq") {
			expected = "sequence"
		}
		if relation.kind != expected {
			foreign = append(foreign, fmt.Sprintf("%s (%s)", relation.name, relation.kind))
			continue
		}
		tables = append(tables, relation.name)
		if name == "schema_migrations" {
			ledgerPresent = true
		}
	}
	if len(foreign) != 0 {
		return 0, s.refuseSchemaStart(SchemaRefusalForeignObjects,
			fmt.Sprintf("it holds %d relations with names APEX Load uses for its tables, which are not tables (%s)", len(foreign), sampleTableNames(foreign)))
	}
	if !ledgerPresent {
		if len(tables) == 0 {
			// Nothing of APEX Load's: the build may run only if no object of
			// another application has a name the baseline gives its own (an
			// index of that name would stand in for the baseline's, a trigger
			// stay on another table).
			collisions, err := s.baselineNameCollisions(relations)
			if err != nil {
				return 0, err
			}
			if len(collisions) != 0 {
				return 0, s.refuseSchemaStart(SchemaRefusalForeignObjects,
					fmt.Sprintf("it holds %d objects with names the baseline gives its own indexes, triggers, sequences, types or functions (%s)", len(collisions), sampleTableNames(collisions)))
			}
			return schemaStartEmpty, nil
		}
		return 0, s.refuseSchemaStart(SchemaRefusalTablesWithoutLedger,
			fmt.Sprintf("it holds %d tables with names APEX Load uses (%s) but no schema_migrations ledger", len(tables), sampleTableNames(tables)))
	}
	catalog, err := s.bootCatalog()
	if err != nil {
		return 0, fmt.Errorf("read schema catalog: %w", err)
	}
	ledgerTable := catalog.Table("schema_migrations")
	if s.db.dialect == storeDialectSQLite && ledgerTable == nil {
		// SQLite names are case-insensitive: SCHEMA_MIGRATIONS is the ledger.
		for _, name := range catalog.TableNames() {
			if strings.EqualFold(name, "schema_migrations") {
				ledgerTable = catalog.Table(name)
				break
			}
		}
		if ledgerTable == nil {
			// sqlite_master lists the ledger table but SQLite could not parse
			// its statement (only a writable_schema read gets this far): the
			// ledger cannot be read, which is not another tool's ledger.
			return 0, errSchemaLedgerNotParsed
		}
	}
	hasColumn := func(name string) bool {
		if ledgerTable == nil {
			return false
		}
		for _, column := range ledgerTable.Columns {
			if column.Name == name || (s.db.dialect == storeDialectSQLite && strings.EqualFold(column.Name, name)) {
				return true
			}
		}
		return false
	}
	if !hasColumn("version") || !hasColumn("name") || !hasColumn("fingerprint") {
		return 0, s.refuseSchemaStart(SchemaRefusalForeignLedger,
			"its schema_migrations table is not an APEX Load ledger (it has no version, name and fingerprint columns); another tool may own this database")
	}
	if s.db.dialect == storeDialectSQLite {
		// A version that is not a whole number (text, NULL, a real) is no
		// version an APEX Load build wrote.
		var odd int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE typeof(version) <> 'integer'`).Scan(&odd); err != nil {
			return 0, fmt.Errorf("read schema migration ledger: %w", err)
		}
		if odd != 0 {
			return 0, s.refuseSchemaStart(SchemaRefusalForeignLedger,
				fmt.Sprintf("its schema_migrations ledger records %d versions that are not whole numbers, which no APEX Load build wrote", odd))
		}
	}
	// A row without a name or fingerprint is no row an APEX Load build wrote.
	var unnamed int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version IS NULL OR name IS NULL OR fingerprint IS NULL`).Scan(&unnamed); err != nil {
		return 0, fmt.Errorf("read schema migration ledger: %w", err)
	}
	if unnamed != 0 {
		return 0, s.refuseSchemaStart(SchemaRefusalForeignLedger,
			fmt.Sprintf("its schema_migrations ledger has %d rows without a version, name or fingerprint, which no APEX Load build wrote", unnamed))
	}
	ledger, err := s.readSchemaLedger()
	if err != nil {
		return 0, err
	}
	if len(ledger) == 0 {
		return 0, s.refuseSchemaStart(SchemaRefusalForeignLedger, "its schema_migrations ledger has no rows")
	}
	newest := ledger[len(ledger)-1]
	if newest.Version > current.Version {
		return 0, s.refuseSchemaStart(SchemaRefusalNewerBuild,
			fmt.Sprintf("database schema version %d is newer than supported version %d; a later build created it", newest.Version, current.Version))
	}
	if oldest := ledger[0]; oldest.Version < baselineSchemaVersion {
		highest := oldest.Version
		for _, row := range ledger {
			if row.Version < baselineSchemaVersion {
				highest = row.Version
			}
			// Only versions 1 to lastPreBaselineSchemaVersion were ever
			// released before the baseline; anything else below it no build
			// wrote.
			if row.Version < 1 || (row.Version > lastPreBaselineSchemaVersion && row.Version < baselineSchemaVersion) {
				return 0, s.refuseSchemaStart(SchemaRefusalForeignLedger,
					fmt.Sprintf("its schema_migrations ledger records version %d, which no APEX Load build wrote", row.Version))
			}
		}
		return 0, s.refuseSchemaStart(SchemaRefusalPreBaseline,
			fmt.Sprintf("it was created by a build before the fresh baseline: its schema_migrations ledger records versions %d to %d of the earlier schema, which this build does not upgrade", oldest.Version, highest))
	}
	expected := make(map[int]schemaRelease, len(releases))
	for _, release := range releases {
		expected[release.Version] = release
	}
	for _, row := range ledger {
		release, ok := expected[row.Version]
		switch {
		case !ok:
			return 0, s.refuseSchemaStart(SchemaRefusalForeignLedger,
				fmt.Sprintf("its schema_migrations ledger records version %d, which this build does not know", row.Version))
		case row.Version == baselineSchemaVersion && row.Name == release.Name && row.Fingerprint != release.Fingerprint:
			return 0, s.refuseSchemaStart(SchemaRefusalFingerprintMismatch,
				fmt.Sprintf("its baseline (schema version %d) has fingerprint %s, but this build's baseline is %s: it was built from a different draft of the baseline", row.Version, row.Fingerprint, release.Fingerprint))
		case row.Name == release.Name && row.Fingerprint != release.Fingerprint:
			// The same migration, applied from another draft of it (a
			// development build): like a baseline draft, a new database
			// answers it.
			return 0, s.refuseSchemaStart(SchemaRefusalFingerprintMismatch,
				fmt.Sprintf("its schema migration %d (%s) has fingerprint %s, but this build's is %s: it was applied from a different draft of that migration", row.Version, row.Name, row.Fingerprint, release.Fingerprint))
		case row.Name != release.Name || row.Fingerprint != release.Fingerprint:
			return 0, s.refuseSchemaStart(SchemaRefusalForeignLedger,
				fmt.Sprintf("schema migration %d identity mismatch: found %q/%s, want %q/%s", row.Version, row.Name, row.Fingerprint, release.Name, release.Fingerprint))
		}
	}
	// Every row is one of this build's releases, none newer than its newest.
	// The ledger must be the baseline and then the migrations in order with
	// no gap (WP3.2): a strict prefix of the releases has migrations pending,
	// anything else is refused.
	for i, row := range ledger {
		if want := releases[i]; row.Version != want.Version {
			return 0, s.refuseSchemaStart(SchemaRefusalForeignLedger,
				fmt.Sprintf("its schema_migrations ledger records version %d without version %d (%s) before it: the versions must run without a gap", row.Version, want.Version, want.Name))
		}
	}
	pending := pendingSchemaMigrations(len(ledger))
	// The ledger says baseline; the tables must be there too.
	present := map[string]bool{}
	for _, table := range tables {
		present[strings.ToLower(table)] = true
	}
	var missing []string
	for _, table := range baselineTableNames(s.db.dialect) {
		if !present[table] {
			missing = append(missing, table)
		}
	}
	if len(missing) != 0 {
		return 0, s.refuseSchemaStart(SchemaRefusalIncompleteBaseline,
			fmt.Sprintf("its ledger records the baseline, but %d of the baseline's tables are missing (%s)", len(missing), sampleTableNames(missing)))
	}
	if len(pending) != 0 && s.boot != nil {
		// A store that may not write is refused as such before anything
		// else (a trigger function check, repair mode): their remedies are
		// not its to carry out.
		s.boot.pendingMigrations = pending
		readOnly, reason, err := s.mayNotApplyMigrations()
		if err != nil {
			return 0, err
		}
		if readOnly {
			return 0, s.refusePendingOnReadOnly(errors.New(reason))
		}
	}
	if s.db.dialect == storeDialectPostgres {
		appliedMaxVersion := currentSchemaRelease(s.db.dialect).Version - len(pending)
		problems, err := s.postgresTriggerFunctionProblemsUpTo(appliedMaxVersion)
		if err != nil {
			return 0, err
		}
		// A function that does not exist at all (dropped, with its
		// triggers) is what repair mode re-creates (WP3.3): with
		// APEXLOAD_SCHEMA_REPAIR=1 only those are not a refusal.
		var changed, absent []string
		for _, problem := range problems {
			if strings.HasSuffix(problem, postgresTriggerFunctionMissing) {
				absent = append(absent, strings.TrimSuffix(problem, postgresTriggerFunctionMissing))
			} else {
				changed = append(changed, problem)
			}
		}
		if s.boot != nil && s.boot.repair && len(changed) == 0 {
			s.boot.missingFunctions = absent
			problems = nil
		}
		if len(problems) != 0 && len(changed) == 0 {
			// Only missing: nothing was renamed or replaced, and repair mode
			// is the whole remedy.
			refusal := s.refuseSchemaStart(SchemaRefusalTriggerFunctionsChanged,
				fmt.Sprintf("%d of its revision-tracking trigger functions are missing: %s", len(absent), strings.Join(absent, ", "))).(*SchemaRefusalError)
			refusal.Reason = SchemaRefusalReasonFunctionsMissing
			refusal.Remedy = "Start once with " + schemaRepairEnv + "=1 (with a login that may create functions in the schema and owns its tables), which re-creates the missing functions and their triggers; then start as usual."
			return 0, refusal
		}
		if len(problems) != 0 {
			refusal := s.refuseSchemaStart(SchemaRefusalTriggerFunctionsChanged,
				fmt.Sprintf("%d of its revision-tracking trigger functions differ from the baseline: %s", len(problems), strings.Join(problems, "; "))).(*SchemaRefusalError)
			var functions []string
			for _, problem := range changed {
				functions = append(functions, strings.SplitN(problem, " ", 2)[0])
			}
			if statements := s.postgresTriggerFunctionRemedy(functions); statements != "" && len(functions) != 0 {
				refusal.Remedy = "A schema renamed or restored under another name after its build: run " + statements +
					" A function whose body was replaced: restore the schema from a backup, or point the controller at a new, empty schema. Then start again."
			}
			if len(absent) != 0 {
				refusal.Remedy += " A missing function (" + strings.Join(absent, ", ") + "): start once with " + schemaRepairEnv + "=1, which re-creates it and its triggers."
			}
			return 0, refusal
		}
	}
	if s.boot != nil {
		s.boot.pendingMigrations = pending
	}
	if len(pending) != 0 {
		return schemaStartPending, nil
	}
	return schemaStartAtBaseline, nil
}

// errSchemaLedgerNotParsed: the schema_migrations table exists but SQLite
// could not parse its CREATE statement, so its rows cannot be read.
var errSchemaLedgerNotParsed = errors.New("the schema_migrations ledger table's statement does not parse")

// newestLedgerVersion reads the newest version a schema_migrations table
// records, when there is one and it can be read; ok is false otherwise
// (the full checks then decide).
func (s *SQLiteStore) newestLedgerVersion(relations []schemaRelation) (int, bool) {
	present := false
	for _, relation := range relations {
		if strings.EqualFold(relation.name, "schema_migrations") && relation.kind == "table" {
			present = true
		}
	}
	if !present {
		return 0, false
	}
	// Only an APEX Load ledger's versions count (version, name and
	// fingerprint columns): another tool's schema_migrations numbers its
	// versions its own way (a date, say). A row without a name or a
	// fingerprint is no row an APEX Load build wrote, so it never counts.
	var newest int64
	var name, fingerprint sql.NullString
	query := `SELECT version, name, fingerprint FROM schema_migrations WHERE name IS NOT NULL AND fingerprint IS NOT NULL ORDER BY version DESC LIMIT 1`
	if s.db.dialect == storeDialectSQLite {
		// Only whole-number versions (text sorts above every number).
		query = `SELECT version, name, fingerprint FROM schema_migrations WHERE typeof(version) = 'integer' AND name IS NOT NULL AND fingerprint IS NOT NULL ORDER BY version DESC LIMIT 1`
	}
	if err := s.db.QueryRow(query).Scan(&newest, &name, &fingerprint); err != nil {
		return 0, false
	}
	return int(newest), true
}

// sampleTableNames names up to five relations, for a message.
func sampleTableNames(names []string) string {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	if len(sorted) > 5 {
		return strings.Join(sorted[:5], ", ") + ", ..."
	}
	return strings.Join(sorted, ", ")
}

// readSchemaLedger returns the ledger rows in version order.
func (s *SQLiteStore) readSchemaLedger() ([]SchemaMigrationRecord, error) {
	rows, err := s.db.Query(`SELECT version, name, fingerprint FROM schema_migrations ORDER BY version`)
	if err != nil {
		return nil, fmt.Errorf("read schema migration ledger: %w", err)
	}
	var ledger []SchemaMigrationRecord
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var record SchemaMigrationRecord
		if err := rows.Scan(&record.Version, &record.Name, &record.Fingerprint); err != nil {
			return err
		}
		ledger = append(ledger, record)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("read schema migration ledger: %w", err)
	}
	return ledger, nil
}

// refuseSchemaStart builds the refusal: what was found and, for the cause,
// what to do instead. It never suggests deleting the database.
func (s *SQLiteStore) refuseSchemaStart(cause SchemaRefusalCause, detail string) error {
	where := "this SQLite database"
	fresh := "Point the controller at a new, empty SQLite database file (APEXLOAD_DB)" + StartFreshRemedyClause + "."
	if s.db.dialect == storeDialectPostgres {
		where = "this PostgreSQL schema"
		var schema sql.NullString
		if err := s.db.QueryRow(`SELECT current_schema()`).Scan(&schema); err == nil && schema.String != "" {
			where = fmt.Sprintf("PostgreSQL schema %q", schema.String)
		}
		fresh = "Point the controller at a new, empty PostgreSQL database, or an empty schema of one (search_path in APEXLOAD_DATABASE_URL)."
	}
	remedy := fresh
	switch cause {
	case SchemaRefusalNewerBuild:
		remedy = "Run the APEX Load build that created it, or a newer one."
	case SchemaRefusalPreBaseline:
		remedy = "This build starts from a new schema and does not upgrade databases earlier builds created. " + fresh
	case SchemaRefusalForeignObjects, SchemaRefusalTablesWithoutLedger, SchemaRefusalForeignLedger:
		remedy = "This build creates its own schema only in an empty database. " + fresh
	case SchemaRefusalIncompleteBaseline:
		remedy = "Restore the database from a backup, or " + strings.ToLower(fresh[:1]) + fresh[1:]
	case SchemaRefusalTriggerFunctionsChanged:
		remedy = "A schema renamed after its build: for each listed function run ALTER FUNCTION <schema>.<function>() SET search_path = <schema>, pg_temp, naming this schema. A function whose body was replaced: restore the schema from a backup, or point the controller at a new, empty schema. Then start again."
	case SchemaRefusalCannotInspect:
		remedy = "Open it once with the program that last wrote it (or the sqlite3 shell, as a user who may write the file and its directory) so it checkpoints and closes cleanly; then start again. A start never opens it in a way that could change it before knowing it is APEX Load's."
	case SchemaRefusalCorrupt:
		remedy = "Restore it from a backup, or keep the file for SQLite's .recover command (sqlite3 <file> .recover), and " + strings.ToLower(fresh[:1]) + fresh[1:]
	case SchemaRefusalPendingMigrationsReadOnly:
		remedy = "Start this build once where it may change the database: a writable database file without mode=ro in APEXLOAD_DB, or a PostgreSQL login that owns the schema on the primary. It applies the pending migrations; later starts may then be read-only."
	case SchemaRefusalHotJournal:
		remedy = "Let the program that last wrote it recover it (open it with that program, or with the sqlite3 shell, which rolls the journal back), keeping its -journal file next to it; then start again."
	}
	refusal := &SchemaRefusalError{Cause: cause, Where: where, Detail: detail, Remedy: remedy, Backend: "postgres"}
	if s.db.dialect == storeDialectSQLite {
		refusal.Changed = sqliteRefusalUnchanged
		refusal.Backend = "sqlite"
	}
	return refusal
}

// sqliteRefusalUnchanged is what a refused SQLite start left as it was: the
// inspection reads a WAL database in place, so its -shm index (a derived
// cache with no data) may be created or updated.
const sqliteRefusalUnchanged = "Nothing in it was changed: the database file and its -wal are left unchanged; a -shm index file may be created."

// sqliteRollbackRefusalUnchanged is the same for a database in a rollback
// journal mode, which the inspection reads without creating any file.
const sqliteRollbackRefusalUnchanged = "Nothing in it was changed: the database file and its -journal are left unchanged."

// schemaBuildTx is the one transaction the baseline is built in. Store
// statements run in it (storeDB.executor), and a store transaction opened
// while it is set is a savepoint inside it, so a step that commits its own
// transaction still commits nothing until the build does.
type schemaBuildTx struct {
	runner   statementRunner
	commit   func() error
	rollback func() error
	next     int
}

func (b *schemaBuildTx) savepoint(ctx context.Context, dialect storeDialect) (*storeTx, error) {
	b.next++
	name := fmt.Sprintf("apexload_baseline_%d", b.next)
	if _, err := observedExecContext(ctx, b.runner, dialect, "SAVEPOINT "+name); err != nil {
		return nil, err
	}
	return &storeTx{tx: &schemaSavepoint{runner: b.runner, name: name}, dialect: dialect, slotAwareDeclared: true}, nil
}

// schemaSavepoint is a store transaction inside the baseline build. Commit
// releases the savepoint; Rollback undoes everything since it.
type schemaSavepoint struct {
	runner statementRunner
	name   string
	done   bool
}

func (sp *schemaSavepoint) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return sp.runner.ExecContext(ctx, query, args...)
}

func (sp *schemaSavepoint) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return sp.runner.QueryContext(ctx, query, args...)
}

func (sp *schemaSavepoint) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return sp.runner.QueryRowContext(ctx, query, args...)
}

func (sp *schemaSavepoint) Commit() error {
	if sp.done {
		return sql.ErrTxDone
	}
	sp.done = true
	_, err := sp.runner.ExecContext(context.Background(), "RELEASE SAVEPOINT "+sp.name)
	return err
}

func (sp *schemaSavepoint) Rollback() error {
	if sp.done {
		return sql.ErrTxDone
	}
	sp.done = true
	if _, err := sp.runner.ExecContext(context.Background(), "ROLLBACK TO SAVEPOINT "+sp.name); err != nil {
		return err
	}
	_, err := sp.runner.ExecContext(context.Background(), "RELEASE SAVEPOINT "+sp.name)
	return err
}

// baselineBuildTestHook, when set, runs before each build step with its
// label; an error fails the build there. Tests use it to inject a failure
// partway through; production never sets it.
var baselineBuildTestHook func(step string) error

// errBaselineBuiltConcurrently is returned by buildBaseline when, holding
// the write lock, it finds the baseline another store committed first.
var errBaselineBuiltConcurrently = errors.New("the baseline was built by a concurrent start")

// beginBaselineBuild opens the build transaction holding the database's
// write lock. On SQLite that is BEGIN IMMEDIATE on a pinned connection, which
// waits out busy_timeout for a concurrent writer instead of failing a
// deferred transaction's lock upgrade; on PostgreSQL the transaction runs on
// the session that holds the initialization lock, at READ COMMITTED whatever
// the database's default_transaction_isolation: schema steps and migrations
// are written for it, and a step that reads after taking a lock (migration
// 118's worker check) must see what committed before the lock, not a snapshot
// from the transaction's first statement.
func (s *SQLiteStore) beginBaselineBuild(ctx context.Context) (*schemaBuildTx, error) {
	if s.db.dialect == storeDialectSQLite {
		conn, err := s.db.db.Conn(ctx)
		if err != nil {
			return nil, err
		}
		if _, err := observedExecContext(ctx, conn, s.db.dialect, `BEGIN IMMEDIATE`); err != nil {
			_ = conn.Close()
			return nil, err
		}
		end := func(statement string) func() error {
			return func() error {
				_, err := observedExecContext(context.Background(), conn, storeDialectSQLite, statement)
				closeErr := conn.Close()
				if err != nil {
					return err
				}
				return closeErr
			}
		}
		return &schemaBuildTx{runner: strictBuildRunner{conn}, commit: end(`COMMIT`), rollback: end(`ROLLBACK`)}, nil
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	sqlTx, ok := tx.tx.(*sql.Tx)
	if !ok {
		_ = tx.Rollback()
		return nil, errors.New("nested baseline build")
	}
	return &schemaBuildTx{runner: strictBuildRunner{sqlTx}, commit: sqlTx.Commit, rollback: sqlTx.Rollback}, nil
}

// buildBaseline creates the baseline in an empty database in one
// transaction. A failure rolls everything back and leaves the database empty.
// It inspects the database again once it holds the write lock: a concurrent
// start may have built the baseline since init() looked
// (errBaselineBuiltConcurrently), or made it something to refuse.
func (s *SQLiteStore) buildBaseline() error {
	build, err := s.beginBaselineBuild(context.Background())
	if err != nil {
		return fmt.Errorf("begin baseline build: %w", err)
	}
	s.db.schemaBuild = build
	s.schemaChanged()
	finished := false
	defer func() {
		s.db.schemaBuild = nil
		if !finished {
			_ = build.rollback()
		}
		s.schemaChanged()
	}()
	start, err := s.inspectSchemaStart()
	if err != nil {
		return err
	}
	if start == schemaStartAtBaseline || start == schemaStartPending {
		// A concurrent start built the baseline (and perhaps some
		// migrations) first: this start migrates what is left.
		finished = true
		_ = build.rollback()
		return errBaselineBuiltConcurrently
	}
	if err := s.buildBaselineSteps(); err != nil {
		// Roll back before explaining: the explanation reads settings on
		// the same session.
		s.db.schemaBuild = nil
		finished = true
		_ = build.rollback()
		if refusal := s.postgresBuildCollision(err); refusal != nil {
			return refusal
		}
		return s.explainBaselineBuildError(err)
	}
	s.db.schemaBuild = nil
	finished = true
	if err := build.commit(); err != nil {
		return s.explainBaselineBuildError(fmt.Errorf("commit baseline build: %w", err))
	}
	return nil
}

// postgresBaselineBuildLocks is about how many locks the PostgreSQL baseline
// build holds at once in its one transaction, measured on PostgreSQL 16
// (TestPostgresBaselineBuildLockFootprint keeps it current).
const postgresBaselineBuildLocks = 2600

// explainBaselineBuildError turns PostgreSQL's out-of-shared-memory error
// (53200), which a lock table too small for the one-transaction build
// raises, into a message naming the setting to raise.
func (s *SQLiteStore) explainBaselineBuildError(err error) error {
	var pgErr *pgconn.PgError
	if s.db.dialect != storeDialectPostgres || !errors.As(err, &pgErr) || pgErr.Code != "53200" {
		return err
	}
	settings := "max_locks_per_transaction times the server's backend and prepared-transaction slots"
	var maxLocks, backends, maxPrepared int
	if scanErr := s.db.QueryRow(postgresLockTableSettingsSQL).Scan(&maxLocks, &backends, &maxPrepared); scanErr == nil {
		settings = fmt.Sprintf("max_locks_per_transaction=%d for %d backends (max_connections + autovacuum_max_workers + 1 + max_worker_processes + max_wal_senders) and %d prepared transactions: %d lock slots",
			maxLocks, backends, maxPrepared, postgresLockTableSlots(maxLocks, backends, maxPrepared))
	}
	return fmt.Errorf("build baseline schema: PostgreSQL ran out of lock table space: the baseline is built in one transaction that holds about %d locks, "+
		"more than the server's shared lock table allows (%s, shared by every session). Raise max_locks_per_transaction (for example to %d) and restart PostgreSQL; "+
		"nothing was changed in the database: %w",
		postgresBaselineBuildLocks, settings, suggestedMaxLocksPerTransaction(backends+maxPrepared), err)
}

// postgresLockTableSettingsSQL reads max_locks_per_transaction, PostgreSQL's
// MaxBackends (max_connections + autovacuum_max_workers + 1 +
// max_worker_processes + max_wal_senders) and max_prepared_transactions.
const postgresLockTableSettingsSQL = `SELECT current_setting('max_locks_per_transaction')::int,
	current_setting('max_connections')::int + current_setting('autovacuum_max_workers')::int + 1 +
		current_setting('max_worker_processes')::int + current_setting('max_wal_senders')::int,
	current_setting('max_prepared_transactions')::int`

// postgresLockTableSlots is the size of PostgreSQL's shared lock table:
// max_locks_per_transaction * (MaxBackends + max_prepared_transactions).
func postgresLockTableSlots(maxLocks, backends, prepared int) int {
	return maxLocks * (backends + prepared)
}

// suggestedMaxLocksPerTransaction is the smallest max_locks_per_transaction
// whose lock table holds the build with half its slots left for other
// sessions, and at least PostgreSQL's default of 64 doubled.
func suggestedMaxLocksPerTransaction(sessions int) int {
	if sessions <= 0 {
		sessions = 100
	}
	need := (2*postgresBaselineBuildLocks + sessions - 1) / sessions
	return max(need, 128)
}

// baselineStep is one labelled step of the baseline build.
type baselineStep struct {
	label string
	run   func() error
}

// buildBaselineSteps runs every step of a fresh install inside the build
// transaction, in the order the converge-on-every-start init() of the
// reference commit ran them on an empty database, except that release groups
// are set after the seed rows (so the default project's legacy release has
// its group on the first start).
func (s *SQLiteStore) buildBaselineSteps() error {
	step := func(label string, run func() error) error {
		if hook := baselineBuildTestHook; hook != nil {
			if err := hook(label); err != nil {
				return err
			}
		}
		if err := run(); err != nil {
			return fmt.Errorf("build baseline schema (%s): %w", label, err)
		}
		return nil
	}
	exec := func(statement string) func() error {
		return func() error {
			_, err := s.db.Exec(statement)
			return err
		}
	}
	if s.db.dialect == storeDialectPostgres {
		// Every name the build creates or looks up resolves in the target
		// schema first: an APEX Load schema later on search_path must not
		// lend it trigger functions (to_regprocedure and EXECUTE FUNCTION
		// resolve through search_path). The rest of the configured path
		// stays after it, for event triggers and functions of other
		// applications that rely on it. The trigger functions keep this path
		// (SET search_path FROM CURRENT), so a write to this schema's tables
		// from a session of another schema bumps this schema's counters.
		// Local to the build transaction.
		if err := step("search_path", exec(`SELECT set_config('search_path', quote_ident(current_schema()) || ', ' || current_setting('search_path'), true)`)); err != nil {
			return err
		}
	}
	for _, statement := range schemaCreateTableStatementsFor(s.db.dialect) {
		table := "tables"
		if match := createTableNamePattern.FindStringSubmatch(statement); match != nil {
			table = "table " + strings.ToLower(match[1])
		}
		if err := step(table, exec(statement)); err != nil {
			return err
		}
	}
	s.schemaChanged()
	steps := []baselineStep{
		{"script content revisions", s.validateScriptRevisionInitialization},
		{"scenario content revisions", s.validateScenarioRevisionInitialization},
		{"execution targets", s.backfillKubernetesExecutionTargets},
		{"audit_events insertion order", func() error { return s.ensurePostgresInsertSeq(auditEventsTable) }},
		{"object_activity_events insertion order", func() error { return s.ensurePostgresInsertSeq(objectActivityTable) }},
		{"scheduler content triggers", s.ensureSchedulerContentRevisionTracking},
		{"start admission triggers", s.ensureStartAdmissionRevisionTracking},
		{"run change triggers", s.ensureRunChangeRevisionTracking},
		{dataPoolRowsPageIndex.name, exec(dataPoolRowsPageIndex.query)},
		{"script recordings", s.RepairLegacyScriptRecordings},
		{"generator pool pointers", s.alignGeneratorMetadataPoolPointers},
	}
	for _, index := range schemaIndexes {
		steps = append(steps, baselineStep{index.name, exec(index.statement(s.db.dialect))})
	}
	steps = append(steps,
		baselineStep{"default domain", s.ensureDefaultDomainHierarchy},
		baselineStep{"default project", s.ensureDefaultProject},
		baselineStep{"legacy application", s.ensureLegacyApplication},
		baselineStep{"release groups", s.backfillReleaseGroups},
		baselineStep{"foreign keys", s.ensurePostgresForeignKeys},
		baselineStep{"script content tracking", s.ensureScriptContentRevisionTracking},
		baselineStep{"scenario content tracking", s.ensureScenarioContentRevisionTracking},
		baselineStep{"trigger functions", s.requireTriggerFunctionsInCurrentSchema},
		baselineStep{"object placement", s.requireBaselineObjectPlacement},
		baselineStep{"schema_migrations", s.recordBaselineRelease},
	)
	for _, entry := range steps {
		if err := step(entry.label, entry.run); err != nil {
			return err
		}
		// The boot catalog does not track what a step created.
		s.schemaChanged()
	}
	return nil
}

// requireTriggerFunctionsInCurrentSchema fails the build if a trigger the
// baseline installs calls a function outside the schema. Triggers of other
// applications (an audit framework's, TimescaleDB's) are not the baseline's
// and are not checked.
func (s *SQLiteStore) requireTriggerFunctionsInCurrentSchema() error {
	if s.db.dialect != storeDialectPostgres {
		return nil
	}
	foreign, err := s.postgresTriggersCallingOtherSchemas()
	if err != nil {
		return err
	}
	if len(foreign) != 0 {
		return fmt.Errorf("triggers call functions outside the schema: %s", strings.Join(foreign, ", "))
	}
	return nil
}

// postgresTriggersCallingOtherSchemas lists "table.trigger -> schema.function"
// for every trigger the baseline installs on a table of the current schema
// whose function lives in another schema.
func (s *SQLiteStore) postgresTriggersCallingOtherSchemas() ([]string, error) {
	var names []string
	for name := range postgresExpectedTriggersUpTo(currentSchemaRelease(s.db.dialect).Version) {
		names = append(names, name)
	}
	sort.Strings(names)
	rows, err := s.db.Query(`SELECT c.relname || '.' || t.tgname || ' -> ' || pn.nspname || '.' || p.proname
		FROM pg_trigger t
		JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_proc p ON p.oid = t.tgfoid JOIN pg_namespace pn ON pn.oid = p.pronamespace
		WHERE n.nspname = current_schema() AND NOT t.tgisinternal AND pn.nspname <> current_schema()
			AND t.tgname = ANY(string_to_array(?, ','))
		ORDER BY 1`, strings.Join(names, ","))
	if err != nil {
		return nil, fmt.Errorf("inspect trigger functions: %w", err)
	}
	var foreign []string
	err = collectRows(rows, func(rows *sql.Rows) error {
		var entry string
		if err := rows.Scan(&entry); err != nil {
			return err
		}
		foreign = append(foreign, entry)
		return nil
	})
	return foreign, err
}

func (s *SQLiteStore) recordBaselineRelease() error {
	release := schemaReleasesFor(s.db.dialect)[0]
	_, err := s.db.Exec(`INSERT INTO schema_migrations (version, name, fingerprint, applied_at) VALUES (?, ?, ?, ?)`,
		release.Version, release.Name, release.Fingerprint, time.Now().UTC())
	return err
}

// backfillReleaseGroups gives every release without a group its own. It runs
// on every start: ensureLegacyProjectHierarchyTx inserts the legacy release
// of every new project without a group_id. It writes only when a release
// needs it, so a read-only database at the baseline still opens.
func (s *SQLiteStore) backfillReleaseGroups() error {
	var pending bool
	if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM releases WHERE group_id IS NULL OR TRIM(group_id) = '')`).Scan(&pending); err != nil {
		return fmt.Errorf("inspect release groups: %w", err)
	}
	if !pending {
		return nil
	}
	if _, err := s.db.Exec(`UPDATE releases SET group_id = id WHERE group_id IS NULL OR TRIM(group_id) = ''`); err != nil {
		return fmt.Errorf("backfill release groups: %w", err)
	}
	return nil
}

// startAtBaseline runs the steps a database at the baseline needs on every
// start. None issues DDL: each checks or repairs rows that a current write
// path can still leave behind (see each function), and writes only when it
// has something to change. Schema drift (missing tracking triggers, trigger
// functions in another schema, rows without a content revision, differences
// from the golden catalog) is reported by verifySchemaAgainstGolden, and
// repaired only in repair mode (schema_repair.go).
func (s *SQLiteStore) startAtBaseline() error {
	if err := s.requirePostgresTableReads(); err != nil {
		return err
	}
	run := s.retrySchemaLockTimeout
	for _, entry := range startAtBaselineSteps(s) {
		if err := run(entry.label, entry.run); err != nil {
			// A database the controller may only read (a read-only file, a
			// read-only login) still opens: the repair waits for a start
			// that may write.
			if isReadOnlyStoreError(err) {
				slog.Warn("skipped a start-up repair: the database is read-only", "step", entry.label, "error", err)
				continue
			}
			return err
		}
	}
	// Drift is checked after every start path, with the golden catalog
	// (verifySchemaAgainstGolden).
	return nil
}

// isReadOnlyStoreError reports a write refused because the database or the
// login may only read: SQLITE_READONLY, or PostgreSQL's
// read_only_sql_transaction and insufficient_privilege. A login that may not
// read a baseline table fails the start before the repairs run
// (requirePostgresTableReads), so insufficient_privilege here is a refused
// write.
func isReadOnlyStoreError(err error) bool {
	var coded interface{ Code() int }
	if errors.As(err, &coded) && coded.Code()&0xff == 8 {
		return true
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "25006" || pgErr.Code == "42501")
}

// startAtBaselineSteps lists the every-start steps, labelled by the table
// each locks.
func startAtBaselineSteps(s *SQLiteStore) []baselineStep {
	return []baselineStep{
		{"scripts", s.validateScriptRevisionInitialization},
		{"scenarios", s.validateScenarioRevisionInitialization},
		{"execution_targets", s.backfillKubernetesExecutionTargets},
		// Column present, so this only reports a sequence an administrator
		// must still link (insertion_order.go).
		{string(auditEventsTable), func() error { return s.ensurePostgresInsertSeq(auditEventsTable) }},
		{string(objectActivityTable), func() error { return s.ensurePostgresInsertSeq(objectActivityTable) }},
		{"releases", s.backfillReleaseGroups},
		{"script_recordings", s.RepairLegacyScriptRecordings},
		{"generator_metadata", s.alignGeneratorMetadataPoolPointers},
	}
}

// baselineFingerprint is the ledger fingerprint of the baseline as the
// dialect builds it: every table, index, trigger and function statement after
// rewriting, the insertion-order sequences and, on PostgreSQL, the foreign
// keys. Seed rows are not part of it.
func baselineFingerprint(dialect storeDialect) string {
	if dialect == storeDialectPostgres {
		return postgresBaselineFingerprint()
	}
	return sqliteBaselineFingerprint()
}

var (
	sqliteBaselineFingerprint   = sync.OnceValue(func() string { return computeBaselineFingerprint(storeDialectSQLite) })
	postgresBaselineFingerprint = sync.OnceValue(func() string { return computeBaselineFingerprint(storeDialectPostgres) })
)

// normalizeFingerprintWhitespace collapses each run of whitespace outside
// quoted literals, comments and dollar-quoted bodies to one space, so a
// change that only reformats a statement does not change the fingerprint.
// The text inside literals and bodies is kept byte for byte: it is what the
// database stores.
func normalizeFingerprintWhitespace(statement string) string {
	return strings.TrimSpace(rewriteSQLCodeSegments(statement, func(code string) string {
		return fingerprintWhitespace.ReplaceAllString(code, " ")
	}))
}

var fingerprintWhitespace = regexp.MustCompile(`\s+`)

func computeBaselineFingerprint(dialect storeDialect) string {
	return computeBaselineFingerprintWithIndexes(dialect, schemaIndexes)
}

// computeBaselineFingerprintWithIndexes is computeBaselineFingerprint with
// indexes in place of schemaIndexes: the sealed-baseline negative control
// (TestBaselineFingerprintIsFrozenCatchesABaselineEdit) fingerprints an
// edited baseline without changing the package's own list.
func computeBaselineFingerprintWithIndexes(dialect storeDialect, indexes []schemaIndex) string {
	hash := sha256.New()
	write := func(kind, name, statement string) {
		_, _ = fmt.Fprintf(hash, "%s\x00%s\x00%s\x00", kind, name, normalizeFingerprintWhitespace(statement))
	}
	for i, statement := range schemaCreateTableStatementsFor(dialect) {
		write("table", fmt.Sprintf("%06d", i), rewriteSQL(statement, dialect))
	}
	if dialect == storeDialectPostgres {
		for _, table := range []insertSeqTable{auditEventsTable, objectActivityTable} {
			write("insert-seq", string(table), table.postgresMigration())
		}
		for _, name := range postgresBaselineFunctionNames() {
			write("function-config", name, "search_path = <schema>, pg_temp")
		}
		for _, tracking := range postgresDeferredRevisionTrackings() {
			write("function", tracking.function, tracking.functionSQL)
			for _, table := range tracking.tables {
				name := tracking.triggerName(table)
				write("trigger", name, tracking.triggerSQL(name, table))
			}
		}
		for _, function := range postgresScriptRevisionFunctions() {
			write("function", function.name, postgresScriptRevisionFunctionSQL(function))
		}
		for _, trigger := range postgresScriptRevisionTriggers() {
			write("trigger", trigger.name, postgresScriptRevisionTriggerSQL(trigger))
		}
		for _, function := range postgresScenarioRevisionFunctions() {
			write("function", function.name, postgresScenarioRevisionFunctionSQL(function))
		}
		for _, trigger := range postgresScenarioRevisionTriggers() {
			write("trigger", trigger.name, postgresScenarioRevisionTriggerSQL(trigger))
		}
	} else {
		for _, triggers := range sqliteRevisionTriggerSets() {
			for _, trigger := range triggers {
				write("trigger", trigger.name, trigger.sql)
			}
		}
		for _, trigger := range sqliteScriptRevisionTriggers() {
			write("trigger", trigger.name, trigger.sql)
		}
		for _, trigger := range sqliteScenarioRevisionTriggers() {
			write("trigger", trigger.name, trigger.sql)
		}
	}
	write("index", dataPoolRowsPageIndex.name, rewriteSQL(dataPoolRowsPageIndex.query, dialect))
	for _, index := range indexes {
		write("index", index.name, rewriteSQL(index.statement(dialect), dialect))
	}
	if dialect == storeDialectPostgres {
		specs, err := postgresForeignKeySpecs()
		if err != nil {
			write("foreign-keys", "error", err.Error())
		}
		for _, spec := range specs {
			write("foreign-key", postgresForeignKeyConstraintName(spec), postgresAddForeignKeyStatement(spec))
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}
