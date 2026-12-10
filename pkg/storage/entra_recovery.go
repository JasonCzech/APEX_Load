package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

var ErrEntraRecoveryCommitUncertain = errors.New("could not confirm the offline recovery commit")

// ErrEntraRecoveryControllersRunning means a controller still holds an
// unexpired scheduler or execution lease, so --controllers-stopped is false.
var ErrEntraRecoveryControllersRunning = errors.New("a controller replica still holds an active lease")

// OpenEntraRecoveryStore opens an existing database without running migrations
// or starting the online schema builder. Recovery uses the deployed schema.
func OpenEntraRecoveryStore(ctx context.Context, config StoreConfig) (*SQLiteStore, error) {
	var db *sql.DB
	var dialect storeDialect
	var err error
	switch config.Backend {
	case StoreBackendSQLite:
		if !filepath.IsAbs(config.SQLitePath) || config.DatabaseURL != "" {
			return nil, errors.New("SQLite recovery requires an absolute APEXLOAD_DB path and no APEXLOAD_DATABASE_URL")
		}
		info, statErr := os.Stat(config.SQLitePath)
		if statErr != nil || !info.Mode().IsRegular() {
			return nil, errors.New("APEXLOAD_DB must identify an existing SQLite database file")
		}
		// The start's own read-only inspection first: the read-write open
		// below would roll back a hot journal or checkpoint a -wal of a
		// database the controller refuses.
		if _, err := inspectSQLiteFileBeforeOpening(config.SQLitePath); err != nil {
			return nil, fmt.Errorf("the recovery database is not one this build opens: %w", err)
		}
		path := filepath.ToSlash(config.SQLitePath)
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		databaseURL := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)"}
		db, err = sql.Open("sqlite", databaseURL.String())
		dialect = storeDialectSQLite
	case StoreBackendPostgres, "postgresql":
		if strings.TrimSpace(config.DatabaseURL) == "" {
			return nil, errors.New("PostgreSQL recovery requires APEXLOAD_DATABASE_URL")
		}
		if err := config.Connections.validatePostgres(); err != nil {
			return nil, errors.New("invalid PostgreSQL connection settings")
		}
		db, err = openPostgresDB(config.DatabaseURL, config.Connections)
		dialect = storeDialectPostgres
	default:
		return nil, errors.New("recovery requires APEXLOAD_STORE to select sqlite or postgres")
	}
	if err != nil {
		return nil, errors.New("could not open the configured recovery database")
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	store := newSQLStore(db, dialect, StoreBackendInfo{Type: config.Backend})
	// The controller's start decision, without changing anything: on
	// PostgreSQL the target-schema check (a search_path whose first schema
	// is missing would resolve names in the next one), then the database
	// must be at this build's baseline.
	store.beginSchemaBoot()
	start, err := store.inspectSchemaStart()
	pending := len(store.boot.pendingMigrations)
	store.endSchemaBoot()
	if err != nil || start != schemaStartAtBaseline {
		_ = db.Close()
		switch {
		case err != nil:
		case start == schemaStartPending:
			// Recovery never migrates: the controller does, on its start.
			err = fmt.Errorf("it has %d schema migrations this build has not applied yet; start the controller once (it applies them), then run the recovery again", pending)
		default:
			err = errors.New("it holds no APEX Load schema")
		}
		return nil, fmt.Errorf("the recovery database is not one this build opens: %w", err)
	}
	release := currentSchemaRelease(dialect)
	var version int
	var fingerprint string
	err = store.db.QueryRowContext(ctx, `SELECT version, fingerprint FROM schema_migrations ORDER BY version DESC LIMIT 1`).Scan(&version, &fingerprint)
	if err != nil || version != release.Version || fingerprint != release.Fingerprint {
		_ = db.Close()
		return nil, fmt.Errorf("cannot verify the recovery database schema; use the controller build for the deployed schema (expected %d)", release.Version)
	}
	return store, nil
}

// RecoverEntraAuth commits the complete settings CAS, authority generation,
// temporary service account and audit as one operation. The caller validates
// the replacement provider and changes only the auth section of next.
func (s *SQLiteStore) RecoverEntraAuth(ctx context.Context, expected, next string, generation int64, account *ServiceAccount, event *AuditEvent) error {
	if expected == "" || next == "" || generation <= 0 || account == nil || event == nil {
		return errors.New("recovery requires active Entra authority, a service account, and an audit event")
	}
	if err := normalizeServiceAccountAuthorization(account); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Take the same fence as every governed auth write, so recovery cannot
	// interleave with a live replica's last-admin check if one is still running.
	if tx.dialect == storeDialectPostgres {
		if err := lockAuthMutationTablesContext(ctx, tx); err != nil {
			return err
		}
	}
	// --controllers-stopped is the operator's attestation; verify it. Every
	// running controller renews scheduler/execution leases (30 s TTL) and a
	// clean shutdown expires them, so any unexpired lease means a live replica.
	now, err := preciseDatabaseTimeContext(ctx, tx, tx.dialect)
	if err != nil {
		return err
	}
	var liveLeases int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduler_leases WHERE expires_at > ?`, now).Scan(&liveLeases); err != nil {
		return err
	}
	if liveLeases > 0 {
		return ErrEntraRecoveryControllersRunning
	}
	bound := contextAuthMutationTx{ctx: ctx, storeTransaction: tx}
	changed, err := casSystemSettingsTx(bound, expected, next, event.CreatedAt)
	if err != nil {
		return err
	}
	if !changed {
		return ErrEntraGenerationChanged
	}
	if err := lockEntraGeneration(ctx, tx, generation); err != nil {
		return err
	}
	if err := syncEntraAuthority(bound, next); err != nil {
		return err
	}
	// Normal settings validation advances the generation only for security
	// configuration changes. Recovery also retires sessions if auth is identical.
	if _, err := bound.Exec(`UPDATE entra_auth_runtime SET generation = ? WHERE id = ?`, generation+1, entraRuntimeID); err != nil {
		return err
	}
	if err := s.insertServiceAccount(bound, account); err != nil {
		return err
	}
	if err := saveEntraAudit(bound, event); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		// A disconnected PostgreSQL client cannot know whether COMMIT reached
		// the server. Retain the caller's key so a successful commit is usable.
		return ErrEntraRecoveryCommitUncertain
	}
	return nil
}
