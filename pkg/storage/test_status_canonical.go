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
// used, so a row those scans matched is matched by the plain comparison. On a
// database that is already canonical the existence probe finds no row, which
// means it reads the whole tests table on every boot, and nothing is written.
// That read is cheap at realistic row counts and also repairs rows copied in
// after the first boot (for example by the SQLite-to-PostgreSQL copy guide).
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
