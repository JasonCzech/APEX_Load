package storage

import (
	"database/sql"
	"errors"
	"fmt"
)

// canonicalTestStatusPhase names the schema phase that rewrites tests.status
// into canonical form (upper case, no surrounding space). From this release
// every write path stores the canonical form (canonicalTestStatus), so SQL
// compares the column to registered status sets directly instead of through
// UPPER(TRIM(...)), which no index can serve.
const canonicalTestStatusPhase = "canonical-test-status"

// canonicalizeTestStatuses rewrites any non-canonical tests.status. The
// rewrite uses SQL UPPER(TRIM(...)), the expression the scans it replaces
// used, so a row those scans matched is matched by the plain comparison. It is
// a run-once schema backfill (backfillCanonicalTestStatus): every write path
// stores the canonical form, so only rows written by an older build need it.
// A bulk copy of rows into an initialized database needs
// APEXLOAD_SCHEMA_REPAIR=1, like every other run-once backfill.
func (s *SQLiteStore) canonicalizeTestStatuses() error {
	var found int
	err := s.db.QueryRow(`SELECT 1 FROM tests WHERE status <> UPPER(TRIM(status)) LIMIT 1`).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("probe non-canonical test statuses: %w", err)
	}
	if _, err := s.db.Exec(`UPDATE tests SET status = UPPER(TRIM(status)) WHERE status <> UPPER(TRIM(status))`); err != nil {
		return fmt.Errorf("canonicalize test statuses: %w", err)
	}
	return nil
}
