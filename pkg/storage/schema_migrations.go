// docs/DATA_MODEL.md describes this schema; regenerate it after a schema change.
//go:generate go run ../../cmd/datamodeldoc -out ../../docs/DATA_MODEL.md

package storage

import (
	"context"
	"fmt"
	"time"
)

const schemaMigrationLedgerDDL = `CREATE TABLE IF NOT EXISTS schema_migrations (
	version INTEGER PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	fingerprint TEXT NOT NULL,
	applied_at DATETIME NOT NULL
)`

type schemaRelease struct {
	Version     int
	Name        string
	Fingerprint string
}

// The schema starts from a fresh baseline (data-model remediation WP3.1): a
// database is created in one step from one CREATE TABLE per table and records
// one ledger row, version 100 named baseline. Databases created by builds
// before the baseline (ledger versions 1 to 98, which converged an older
// schema on every start; the last was 98, admin-support-requests) are
// refused, never upgraded: any ledger row below the baseline refuses the
// start. Version 100 is deliberately above every one of those releases, so
// those builds refuse a baseline database too ("newer than supported") before
// they change it.
const (
	baselineSchemaVersion = 100
	baselineSchemaName    = "baseline"
	// lastPreBaselineSchemaVersion is the last release of the earlier schema
	// (98, admin-support-requests).
	lastPreBaselineSchemaVersion = 98
)

// schemaReleasesFor lists the ledger rows this build expects, in order: the
// baseline, then each migration of the registry (WP3.2,
// schema_migration_runner.go). A fingerprint covers the schema as the dialect
// builds it, so the two dialects record different ones.
func schemaReleasesFor(dialect storeDialect) []schemaRelease {
	releases := []schemaRelease{{Version: baselineSchemaVersion, Name: baselineSchemaName, Fingerprint: baselineFingerprint(dialect)}}
	for _, m := range schemaMigrations {
		releases = append(releases, schemaRelease{Version: m.version, Name: m.name, Fingerprint: schemaMigrationFingerprint(m, dialect)})
	}
	return releases
}

func currentSchemaRelease(dialect storeDialect) schemaRelease {
	releases := schemaReleasesFor(dialect)
	return releases[len(releases)-1]
}

func currentSchemaVersionLabel() string {
	return fmt.Sprintf("apexload.schema.v%d", baselineSchemaVersion+len(schemaMigrations))
}

type SchemaMigrationRecord struct {
	Version     int       `json:"version"`
	Name        string    `json:"name"`
	Fingerprint string    `json:"fingerprint"`
	AppliedAt   time.Time `json:"applied_at"`
}

type SchemaStatus struct {
	CurrentVersion int                     `json:"current_version"`
	AppliedVersion int                     `json:"applied_version"`
	Applied        []SchemaMigrationRecord `json:"applied"`
	Pending        []SchemaMigrationRecord `json:"pending"`
	// PendingIndexes are the index changes the PostgreSQL online builder has
	// not made yet (schema_online_indexes.go); always empty on SQLite.
	PendingIndexes []SchemaPendingIndex `json:"pending_indexes"`
	// Drift lists where the live schema differed from this build's golden
	// catalog, and what the revision-tracking checks found, when the store
	// started (schema_repair.go). It never blocks a start; never null.
	Drift []SchemaDrift `json:"drift"`
	// DriftCheckedAt is when this controller's start checked for drift: the
	// list describes the database as this replica saw it then.
	DriftCheckedAt *time.Time `json:"drift_checked_at,omitempty"`
}

// SchemaStatus inspects the ordered migration ledger and, on PostgreSQL, the
// index changes the online builder has still to make, without mutating
// either, and reports the drift the store's start recorded.
func (s *SQLiteStore) SchemaStatus() (SchemaStatus, error) {
	status, err := s.schemaLedgerStatus()
	var checkedAt time.Time
	status.Drift, checkedAt = s.schemaDriftReport()
	if !checkedAt.IsZero() {
		status.DriftCheckedAt = &checkedAt
	}
	if err != nil {
		return status, err
	}
	pending, err := s.pendingSchemaIndexes(context.Background())
	if err != nil {
		return status, err
	}
	status.PendingIndexes = pending
	return status, nil
}

// schemaLedgerStatus is SchemaStatus without the index check: init() reads the
// ledger before the indexes exist.
func (s *SQLiteStore) schemaLedgerStatus() (SchemaStatus, error) {
	if s == nil || s.db == nil {
		return SchemaStatus{}, fmt.Errorf("storage is not initialized")
	}
	releases := schemaReleasesFor(s.db.dialect)
	status := SchemaStatus{CurrentVersion: releases[len(releases)-1].Version}
	rows, err := s.db.Query(`SELECT version, name, fingerprint, applied_at FROM schema_migrations ORDER BY version`)
	if err != nil {
		return status, fmt.Errorf("read schema migration ledger: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var record SchemaMigrationRecord
		if err := rows.Scan(&record.Version, &record.Name, &record.Fingerprint, &record.AppliedAt); err != nil {
			return status, fmt.Errorf("scan schema migration ledger: %w", err)
		}
		status.Applied = append(status.Applied, record)
		if record.Version > status.AppliedVersion {
			status.AppliedVersion = record.Version
		}
	}
	if err := rows.Err(); err != nil {
		return status, fmt.Errorf("read schema migration ledger: %w", err)
	}
	appliedVersions := make(map[int]bool, len(status.Applied))
	for _, applied := range status.Applied {
		appliedVersions[applied.Version] = true
	}
	for _, release := range releases {
		if !appliedVersions[release.Version] {
			status.Pending = append(status.Pending, SchemaMigrationRecord{
				Version: release.Version, Name: release.Name, Fingerprint: release.Fingerprint,
			})
		}
	}
	return status, nil
}

func (s *PostgresStore) SchemaStatus() (SchemaStatus, error) {
	if s == nil || s.SQLiteStore == nil {
		return SchemaStatus{}, fmt.Errorf("postgres store is not initialized")
	}
	return s.SQLiteStore.SchemaStatus()
}
