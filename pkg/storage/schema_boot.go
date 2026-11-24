package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Boot catalog (data-model remediation Phase 1, kept by WP3.1). init() reads
// the live catalog once (LoadSchemaCatalog, a handful of statements) to decide
// whether the database is empty, at the baseline or refused
// (schema_baseline.go), and the steps it runs look columns and triggers up in
// that copy instead of querying the catalog again.
//
// schemaBootState lives only for the duration of one init().
type schemaBootState struct {
	catalog *SchemaCatalog
	// stale is set after DDL that the in-memory catalog does not track; the
	// next lookup reloads the catalog.
	stale bool
	// defaultHierarchyPresent is set when the default domain, repository,
	// category and project rows all exist.
	defaultHierarchyPresent bool
	// pendingMigrations are the registry entries the ledger lacks, as the
	// last inspectSchemaStart found them (schema_migration_runner.go).
	pendingMigrations []schemaMigration
	// freshInstall is set once this init() built the baseline: the
	// migrations that follow run on empty tables.
	freshInstall bool
	// repair is APEXLOAD_SCHEMA_REPAIR=1 (schema_repair.go).
	repair bool
	// missingFunctions are the PostgreSQL baseline trigger functions that
	// do not exist, which only a start in repair mode lets through, to
	// re-create them.
	missingFunctions []string
	// repairFailures are what repair mode could not re-create, keyed
	// kind:table.name (and kind:.name), with the reason.
	repairFailures map[string]string
	// invalidUnique are declared UNIQUE indexes the catalog shows invalid,
	// reported as drift and never rebuilt automatically.
	invalidUnique []SchemaDrift
}

func (s *SQLiteStore) beginSchemaBoot() {
	s.boot = &schemaBootState{repair: schemaRepairRequested()}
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
	s.boot.catalog, s.boot.stale = catalog, false
	return catalog, nil
}

// schemaChanged marks the boot catalog stale after DDL it does not track.
func (s *SQLiteStore) schemaChanged() {
	if s.boot != nil {
		s.boot.stale = true
	}
}

func (s *SQLiteStore) bootHasColumn(table, column string) (bool, error) {
	catalog, err := s.bootCatalog()
	if err != nil {
		return false, err
	}
	return catalog.Table(table).Column(column) != nil, nil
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

var createIndexIfNotExistsPattern = regexp.MustCompile(`(?is)^\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+IF\s+NOT\s+EXISTS\s+([a-z_][a-z0-9_]*)\s+ON\s+([a-z_][a-z0-9_]*)`)

// PostgreSQL initialization lock hygiene (WP1.5). The pinned initialization
// session runs with a short lock_timeout, so a statement that queues behind a
// running controller's transaction gives up instead of blocking every later
// reader of the table; the step is retried with backoff until the
// initialization deadline.
var (
	postgresInitLockTimeout     = 5 * time.Second
	postgresInitRetryBackoffMin = 100 * time.Millisecond
	postgresInitRetryBackoffMax = 5 * time.Second
)

func isPostgresLockTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "55P03"
}

// retrySchemaLockTimeout runs a schema step and, on PostgreSQL during
// initialization, re-runs it after a lock timeout. Every step it wraps is
// idempotent and either a single autocommit statement or a transaction that
// the timeout rolled back, so running it again is safe.
func (s *SQLiteStore) retrySchemaLockTimeout(table string, run func() error) error {
	if s.db.schemaBuild != nil {
		// Inside the baseline build a lock timeout aborts the whole
		// transaction; init retries the build instead of the step.
		return run()
	}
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
