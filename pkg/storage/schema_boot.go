package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Quiet boot (data-model remediation Phase 1). init() used to re-issue the
// whole schema history on every start: every CREATE TABLE/INDEX, every ADD
// COLUMN (its "already exists" error swallowed), every foreign-key block and
// VALIDATE, and a dozen table-scanning backfills. On PostgreSQL even a no-op
// CREATE INDEX IF NOT EXISTS or ALTER TABLE takes a lock that queues behind,
// and then blocks, running controllers' reads and writes.
//
// init() now reads the live catalog once (LoadSchemaCatalog, a handful of
// statements) and issues a DDL statement only when the catalog says the object
// it creates is missing; the statements themselves are unchanged, so a fresh
// database is built exactly as before. One-way legacy repairs run once per
// database and record a marker row in schema_backfills; see the gating table on
// each call site in init(). APEXLOAD_SCHEMA_REPAIR=1 ignores the markers for
// one start.
//
// schemaBootState lives only for the duration of one init().
type schemaBootState struct {
	catalog *SchemaCatalog
	// stale is set after DDL that the in-memory catalog does not track (a new
	// table, a rebuild, a rename); the next lookup reloads the catalog.
	stale bool
	// noted is set when noteColumnAdded recorded a column by name only; a
	// lookup that needs column attributes reloads the catalog first.
	noted bool
	// tablesNoted is set when noteTableCreated recorded a table by name only;
	// any column lookup reloads the catalog first.
	tablesNoted bool
	// indexTables maps every index name in the catalog to its table.
	indexTables map[string]string
	// createdTables holds the tables this init() created. They are empty, so
	// their online indexes are built in init() (schema_online_indexes.go).
	createdTables map[string]bool
	// backfills holds the completed markers; nil until the table is read.
	backfills map[string]bool
	repair    bool
	// ledgerCurrent is set when the ledger already records every release.
	ledgerCurrent bool
	// defaultHierarchyPresent is set when the default domain, repository,
	// category and project rows all exist.
	defaultHierarchyPresent bool
}

const schemaRepairEnv = "APEXLOAD_SCHEMA_REPAIR"

func (s *SQLiteStore) beginSchemaBoot() {
	s.boot = &schemaBootState{repair: envBool(schemaRepairEnv), createdTables: map[string]bool{}}
	if s.boot.repair {
		slog.Warn("schema repair mode: every one-time schema backfill runs again on this start", "env", schemaRepairEnv)
	}
}

func (s *SQLiteStore) endSchemaBoot() { s.boot = nil }

// bootCatalog returns the live catalog, reloading it when DDL made the copy
// stale. Outside init() it loads a fresh copy every call.
func (s *SQLiteStore) bootCatalog() (*SchemaCatalog, error) {
	if s.boot == nil {
		return s.LoadSchemaCatalog(context.Background())
	}
	if s.boot.catalog != nil && !s.boot.stale {
		return s.boot.catalog, nil
	}
	catalog, err := s.LoadSchemaCatalog(context.Background())
	if err != nil {
		return nil, err
	}
	s.boot.catalog, s.boot.stale, s.boot.noted, s.boot.tablesNoted = catalog, false, false, false
	s.boot.indexTables = make(map[string]string)
	for _, table := range catalog.Tables {
		for _, index := range table.Indexes {
			s.boot.indexTables[index.Name] = table.Name
		}
	}
	return catalog, nil
}

// schemaChanged marks the boot catalog stale after DDL it does not track.
func (s *SQLiteStore) schemaChanged() {
	if s.boot != nil {
		s.boot.stale = true
	}
}

func (s *SQLiteStore) bootHasTable(name string) (bool, error) {
	catalog, err := s.bootCatalog()
	if err != nil {
		return false, err
	}
	return catalog.Table(name) != nil, nil
}

// bootCatalogWithAttributes is bootCatalog for lookups that read column
// types or nullability, which noteColumnAdded does not record.
func (s *SQLiteStore) bootCatalogWithAttributes() (*SchemaCatalog, error) {
	if s.boot != nil && (s.boot.noted || s.boot.tablesNoted) {
		s.boot.stale = true
	}
	return s.bootCatalog()
}

func (s *SQLiteStore) bootHasColumn(table, column string) (bool, error) {
	if s.boot != nil && s.boot.tablesNoted {
		s.boot.stale = true
	}
	catalog, err := s.bootCatalog()
	if err != nil {
		return false, err
	}
	return catalog.Table(table).Column(column) != nil, nil
}

// bootColumn returns a column with its attributes, or nil when it is absent.
func (s *SQLiteStore) bootColumn(table, column string) (*CatalogColumn, error) {
	catalog, err := s.bootCatalogWithAttributes()
	if err != nil {
		return nil, err
	}
	return catalog.Table(table).Column(column), nil
}

func (s *SQLiteStore) bootHasIndex(name string) (bool, error) {
	catalog, err := s.bootCatalog()
	if err != nil {
		return false, err
	}
	if s.boot != nil {
		_, ok := s.boot.indexTables[name]
		return ok, nil
	}
	for _, table := range catalog.Tables {
		if table.Index(name) != nil {
			return true, nil
		}
	}
	return false, nil
}

func (s *SQLiteStore) bootHasTrigger(table, name string) (bool, error) {
	catalog, err := s.bootCatalog()
	if err != nil {
		return false, err
	}
	entry := catalog.Table(table)
	if entry == nil {
		return false, nil
	}
	for _, trigger := range entry.Triggers {
		if trigger == name {
			return true, nil
		}
	}
	return false, nil
}

// noteColumnAdded and noteIndexCreated keep the boot catalog current after
// the two DDL kinds init() issues in bulk, so a long upgrade does not reload
// it after every statement.
func (s *SQLiteStore) noteColumnAdded(table, column string) {
	if s.boot == nil || s.boot.stale || s.boot.catalog == nil {
		return
	}
	if entry := s.boot.catalog.Table(table); entry != nil && entry.Column(column) == nil {
		entry.Columns = append(entry.Columns, CatalogColumn{Name: column})
		s.boot.noted = true
		return
	}
	s.boot.stale = true
}

func (s *SQLiteStore) noteIndexCreated(table, name string) {
	if s.boot == nil || s.boot.stale || s.boot.catalog == nil {
		return
	}
	entry := s.boot.catalog.Table(table)
	if entry == nil {
		s.boot.stale = true
		return
	}
	entry.Indexes = append(entry.Indexes, CatalogIndex{Name: name, Origin: CatalogIndexOriginCreateIndex})
	s.boot.indexTables[name] = table
}

// noteTableCreated records a table created by name only. Its columns are
// unknown until the catalog is read again, which the next column lookup
// does; a new table has no named index or trigger init() did not create.
func (s *SQLiteStore) noteTableCreated(table string) {
	if s.boot == nil || s.boot.stale || s.boot.catalog == nil {
		return
	}
	if s.boot.catalog.Table(table) == nil {
		s.boot.catalog.Tables[table] = &CatalogTable{Name: table}
	}
	s.boot.tablesNoted = true
}

func (s *SQLiteStore) noteTriggerCreated(table, name string) {
	if s.boot == nil || s.boot.stale || s.boot.catalog == nil {
		return
	}
	if entry := s.boot.catalog.Table(table); entry != nil {
		entry.Triggers = append(entry.Triggers, name)
		return
	}
	s.boot.stale = true
}

var (
	createTableIfNotExistsPattern = regexp.MustCompile(`(?is)^\s*CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-z_][a-z0-9_]*)`)
	createIndexIfNotExistsPattern = regexp.MustCompile(`(?is)^\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+IF\s+NOT\s+EXISTS\s+([a-z_][a-z0-9_]*)\s+ON\s+([a-z_][a-z0-9_]*)`)
	addColumnPattern              = regexp.MustCompile(`(?is)^\s*ALTER\s+TABLE\s+([a-z_][a-z0-9_]*)\s+ADD\s+COLUMN\s+([a-z_][a-z0-9_]*)\b`)
)

// execSchemaObjectIfMissing runs one CREATE TABLE IF NOT EXISTS or CREATE
// [UNIQUE] INDEX IF NOT EXISTS statement only when the catalog lacks the
// object. IF NOT EXISTS tests the name alone, so skipping a name the catalog
// holds is the same outcome without the statement (and, on PostgreSQL, without
// its lock). Any other statement runs unconditionally.
func (s *SQLiteStore) execSchemaObjectIfMissing(statement string) error {
	if match := createTableIfNotExistsPattern.FindStringSubmatch(statement); match != nil {
		table := strings.ToLower(match[1])
		exists, err := s.bootHasTable(table)
		if err != nil || exists {
			return err
		}
		if err := s.execSchemaDDL(table, statement); err != nil {
			return err
		}
		s.noteTableCreated(table)
		if s.boot != nil {
			s.boot.createdTables[table] = true
		}
		return nil
	}
	if match := createIndexIfNotExistsPattern.FindStringSubmatch(statement); match != nil {
		index, table := strings.ToLower(match[1]), strings.ToLower(match[2])
		exists, err := s.bootHasIndex(index)
		if err != nil || exists {
			return err
		}
		if err := s.execSchemaDDL(table, statement); err != nil {
			return err
		}
		s.noteIndexCreated(table, index)
		return nil
	}
	if err := s.execSchemaDDL("", statement); err != nil {
		return err
	}
	s.schemaChanged()
	return nil
}

// schemaBackfillsDDL holds one row per one-time boot backfill this database
// has completed. It is global schema state, like schema_migrations, so it has
// no project or run scope column (a deviation from ruling R7, which asks one
// of every new table; nothing here belongs to a project or a run).
const schemaBackfillsDDL = `CREATE TABLE IF NOT EXISTS schema_backfills (
			name TEXT PRIMARY KEY,
			completed_at DATETIME NOT NULL
		)`

// Run-once markers for boot backfills (WP1.4). Each name is the fingerprint
// phase of the step it gates, with a suffix when one phase holds several
// independently gated parts.
const (
	backfillExecutionTargetEnrollmentExpiry = "execution-target-enrollment-expiry-backfill"
	backfillDataPoolPagingState             = "data-pool-paging-state"
	backfillSanitizedSourceAvailability     = "sanitized-source-availability"
	backfillGitHubCheckLinkKind             = "github-check-link-kind"
	backfillBlankScriptID                   = "blank-script-id"
	backfillArchiveFinalizationIntentToken  = "archive-finalization-intent-token"
	backfillGitHubRemoteBlobSHA             = "github-remote-blob-sha"
	backfillGitHubSyncTargetOwner           = "github-sync-target-owner"
	backfillFleetPoolMembership             = "fleet-pool-membership-consolidation"
	backfillIntervalAndArchiveSchemaVersion = "interval-and-archive-schema-version"
	backfillDefaultProjectScopes            = "default-domain-project-application/project-scopes"
	backfillLegacyProjectHierarchy          = "default-domain-project-application/legacy-hierarchy"
	backfillCanonicalTestStatus             = "canonical-test-status"
)

// schemaBackfillNames lists every marker init() may write.
var schemaBackfillNames = []string{
	backfillExecutionTargetEnrollmentExpiry,
	backfillDataPoolPagingState,
	backfillSanitizedSourceAvailability,
	backfillGitHubCheckLinkKind,
	backfillBlankScriptID,
	backfillArchiveFinalizationIntentToken,
	backfillGitHubRemoteBlobSHA,
	backfillGitHubSyncTargetOwner,
	backfillFleetPoolMembership,
	backfillIntervalAndArchiveSchemaVersion,
	backfillDefaultProjectScopes,
	backfillLegacyProjectHierarchy,
	backfillCanonicalTestStatus,
}

// loadSchemaBackfills reads the completed markers. It runs after the CREATE
// TABLE pass, which creates schema_backfills on a database that predates it.
func (s *SQLiteStore) loadSchemaBackfills() error {
	if s.boot == nil {
		return nil
	}
	rows, err := s.db.Query(`SELECT name FROM schema_backfills`)
	if err != nil {
		return fmt.Errorf("read schema backfill markers: %w", err)
	}
	done := map[string]bool{}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		done[name] = true
		return nil
	}); err != nil {
		return fmt.Errorf("read schema backfill markers: %w", err)
	}
	s.boot.backfills = done
	return nil
}

// schemaBackfillPending reports whether a gated step must run: its marker is
// absent, repair mode is on, or the store is outside init() (a direct call
// always runs).
func (s *SQLiteStore) schemaBackfillPending(name string) bool {
	if s.boot == nil || s.boot.repair || s.boot.backfills == nil {
		return true
	}
	return !s.boot.backfills[name]
}

// schemaExecer is the Exec surface *storeDB and *storeTx share.
type schemaExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// recordSchemaBackfill writes a step's marker through exec: the step's own
// transaction where it has one, otherwise the store.
func (s *SQLiteStore) recordSchemaBackfill(exec schemaExecer, name string) error {
	if s.boot == nil {
		return nil
	}
	if _, err := exec.Exec(`INSERT INTO schema_backfills (name, completed_at) VALUES (?, ?)
		ON CONFLICT(name) DO UPDATE SET completed_at = excluded.completed_at`, name, time.Now().UTC()); err != nil {
		return fmt.Errorf("record schema backfill %s: %w", name, err)
	}
	// s.boot.backfills is left as it was read: the marker may still roll back
	// with the step's transaction, and a step that init retries after a lock
	// timeout must then run again.
	return nil
}

// runSchemaBackfillOnce runs a gated step that has no transaction of its own
// and records its marker after it succeeds.
func (s *SQLiteStore) runSchemaBackfillOnce(name string, run func() error) error {
	if !s.schemaBackfillPending(name) {
		return nil
	}
	if err := run(); err != nil {
		return err
	}
	return s.recordSchemaBackfill(s.db, name)
}

// PostgreSQL initialization lock hygiene (WP1.5). The pinned initialization
// session runs with a short lock_timeout, so DDL that queues behind a running
// controller's transaction gives up instead of blocking every later reader of
// the table; the statement is retried with backoff until the initialization
// deadline.
var (
	postgresInitLockTimeout     = 5 * time.Second
	postgresInitRetryBackoffMin = 100 * time.Millisecond
	postgresInitRetryBackoffMax = 5 * time.Second
)

func isPostgresLockTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "55P03"
}

// execSchemaDDL runs one schema statement, retrying a PostgreSQL lock timeout.
// table names the table it locks, for the log.
func (s *SQLiteStore) execSchemaDDL(table, statement string) error {
	return s.retrySchemaLockTimeout(table, func() error {
		_, err := s.db.Exec(statement)
		return err
	})
}

// retrySchemaLockTimeout runs a schema step and, on PostgreSQL during
// initialization, re-runs it after a lock timeout. Every step it wraps is
// idempotent and either a single autocommit statement or a transaction that
// the timeout rolled back, so running it again is safe.
func (s *SQLiteStore) retrySchemaLockTimeout(table string, run func() error) error {
	backoff := postgresInitRetryBackoffMin
	for attempt := 1; ; attempt++ {
		err := run()
		if err == nil || s.db.dialect != storeDialectPostgres || s.db.initializationConn == nil || !isPostgresLockTimeout(err) {
			return err
		}
		if s.initDeadline.IsZero() || time.Until(s.initDeadline) < backoff {
			return fmt.Errorf("schema change on %s still waiting for a lock at the initialization deadline: %w", table, err)
		}
		slog.Warn("PostgreSQL schema change timed out waiting for a table lock; retrying",
			"table", table, "attempt", attempt, "lock_timeout", postgresInitLockTimeout, "retry_in", backoff)
		time.Sleep(backoff)
		backoff = min(backoff*2, postgresInitRetryBackoffMax)
	}
}

// initTimeout is how long a controller waits for the PostgreSQL
// initialization lock that another controller holds and for its own DDL to get
// its locks. APEXLOAD_DATABASE_INIT_TIMEOUT overrides the default.
const (
	databaseInitTimeoutEnv     = "APEXLOAD_DATABASE_INIT_TIMEOUT"
	defaultDatabaseInitTimeout = 10 * time.Minute
)

func databaseInitTimeoutFromEnv() (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(databaseInitTimeoutEnv))
	if raw == "" {
		return 0, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s=%q is not a duration with a unit, such as 30s or 10m: %w", databaseInitTimeoutEnv, raw, err)
	}
	if value <= 0 {
		return 0, fmt.Errorf("%s=%q must be positive", databaseInitTimeoutEnv, raw)
	}
	return value, nil
}
