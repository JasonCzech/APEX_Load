package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Interval-row retention (data-model remediation WP5.7, off by default).
//
// A finished run's interval rows (test_interval_summaries, and the legacy
// test_history rows of the same run) duplicate its archive's interval file
// once the archive is complete. Retention stamps tests.interval_rows_pruned_at
// first and then deletes the rows in bounded chunks, each chunk its own
// statement; from the stamp on, readers serve the run's history from the
// archive, so a pass interrupted between chunks leaves a consistent run that
// a later pass finishes. The chunk delete that finds nothing left stamps
// tests.interval_rows_deleted_at, so a finished run leaves the finish list
// (and its partial index, idx_tests_interval_rows_pruned_at_id) for good and
// no pass probes it again. The stamps are never cleared: the rows they record
// as gone do not come back. A finished run never leaves its terminal status
// (runcontract.TerminalRunStatuses) and its incarnation is fixed for the life
// of the row (initial_provenance_json is written once), so a stamped row is
// never re-run with new rows; deleting the run deletes the stamp.
//
// A run is stamped only while all of these hold, checked by the stamping
// statement itself:
//   - the run is finished (terminal status and an end time) and not stamped;
//   - its run_archives row is complete: completed_at before the cutoff
//     (stored in UTC, so the comparison orders instants), an archive and
//     manifest path, at least one archived interval and no fewer archived
//     intervals than the database holds;
//   - no archive work is open for it: no finalization job (pending or failing
//     publication), no refresh job (an adjunct refresh in progress), no
//     recorded archive failure, no replica hold or unresolved collection
//     intent (a distributed run whose generator sources are still being
//     collected), and no cleanup job;
//   - it still holds interval rows.
//
// The API layer verifies the archive itself before it stamps (manifest
// checksum, interval file row count, source coverage, sidecars); this
// predicate is the database-side guard.
//
// TimescaleDB: test_interval_summaries may be a hypertable partitioned by
// timestamp. A chunk delete names one run and selects its oldest rows by
// (test_id, timestamp), so it reads each hypertable chunk through its
// (test_id, timestamp) index and uses no physical row address (ctid is not
// unique across chunks); it never drops chunks, which hold many runs.

// IntervalRowRetentionStore is the storage side of interval-row retention.
type IntervalRowRetentionStore interface {
	// ListIntervalRowRetentionCandidates returns up to limit unstamped runs,
	// oldest archive first, that are eligible at cutoff.
	ListIntervalRowRetentionCandidates(ctx context.Context, cutoff time.Time, limit int) ([]string, error)
	// ListPrunedRunsWithIntervalRows returns up to limit stamped runs whose
	// deletion has not finished (a pass stopped between chunks, or before the
	// delete that finds no row left recorded the end).
	ListPrunedRunsWithIntervalRows(ctx context.Context, limit int) ([]string, error)
	// CountRunIntervalRows counts the run's test_interval_summaries rows.
	CountRunIntervalRows(ctx context.Context, testID string) (int64, error)
	// CountRunIntervalRowsWithLatency counts those rows that carry a network
	// latency probe.
	CountRunIntervalRowsWithLatency(ctx context.Context, testID string) (int64, error)
	// StampIntervalRowsPruned stamps an eligible run with now and reports
	// whether it did.
	StampIntervalRowsPruned(ctx context.Context, testID string, cutoff, now time.Time) (bool, error)
	// DeletePrunedIntervalRows deletes at most batch rows of a stamped run,
	// interval summaries first, in one statement, and returns how many; when
	// none is left it records the deletion as finished.
	DeletePrunedIntervalRows(ctx context.Context, testID string, batch int) (int64, error)
	IntervalRowsPrunedReader
}

// IntervalRowsPrunedReader reports when retention pruned a run's interval
// rows, or nil when it has not.
type IntervalRowsPrunedReader interface {
	IntervalRowsPrunedAt(ctx context.Context, testID string) (*time.Time, error)
}

// IntervalRowDeleteBatch is the default chunk of one delete statement.
const IntervalRowDeleteBatch = 5000

// intervalRowRetentionEligible is the eligibility predicate over the tests
// row named run, with the cutoff bound once.
func intervalRowRetentionEligible(run string) (string, []any) {
	predicate := run + `.status IN ` + terminalRunStatusIn + ` AND ` + run + `.end_time IS NOT NULL
	AND ` + run + `.interval_rows_pruned_at IS NULL
	AND EXISTS (SELECT 1 FROM run_archives a WHERE a.test_id = ` + run + `.id
		AND a.completed_at IS NOT NULL AND a.completed_at < ?
		AND COALESCE(a.interval_summary_count, 0) > 0
		AND a.interval_summary_count >= (SELECT COUNT(*) FROM test_interval_summaries cs WHERE cs.test_id = ` + run + `.id)
		AND COALESCE(a.archive_path, '') <> '' AND COALESCE(a.manifest_path, '') <> '')
	AND NOT EXISTS (SELECT 1 FROM archive_finalization_jobs j WHERE j.test_id = ` + run + `.id)
	AND NOT EXISTS (SELECT 1 FROM archive_refresh_jobs r WHERE r.test_id = ` + run + `.id)
	AND NOT EXISTS (SELECT 1 FROM run_archive_failures f WHERE f.test_id = ` + run + `.id)
	AND NOT EXISTS (SELECT 1 FROM run_archive_replica_holds h WHERE h.test_id = ` + run + `.id)
	AND NOT EXISTS (SELECT 1 FROM run_archive_collection_intents c WHERE c.test_id = ` + run + `.id AND c.resolved = 0)
	AND NOT EXISTS (SELECT 1 FROM archive_cleanup_jobs x WHERE x.test_id = ` + run + `.id)`
	return predicate, terminalRunStatusArgs
}

// intervalRowsPresent is true while the run still holds interval rows.
func intervalRowsPresent(run string) string {
	return `(EXISTS (SELECT 1 FROM test_interval_summaries s WHERE s.test_id = ` + run + `.id)
	OR EXISTS (SELECT 1 FROM test_history th WHERE th.test_id = ` + run + `.id))`
}

// maxIntervalRowRetentionCandidates bounds one candidate read.
const maxIntervalRowRetentionCandidates = 1000

func clampIntervalRowRetentionLimit(limit int) int {
	if limit > maxIntervalRowRetentionCandidates {
		return maxIntervalRowRetentionCandidates
	}
	return limit
}

func (s *SQLiteStore) queryIntervalRowRetentionIDs(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// intervalRowRetentionCandidatesQuery lists the eligible unstamped runs,
// oldest archive first. The CROSS JOIN keeps tests the outer table on SQLite,
// so the statement reads the finished unstamped runs through their partial
// index (idx_tests_status_end_time_id) instead of every archive, pruned ones
// included; PostgreSQL plans the join by cost.
func intervalRowRetentionCandidatesQuery() (string, []any) {
	eligible, statusArgs := intervalRowRetentionEligible("t")
	return `SELECT t.id FROM tests t CROSS JOIN run_archives ra
		WHERE ra.test_id = t.id AND ` + eligible + ` AND ` + intervalRowsPresent("t") + `
		ORDER BY ra.completed_at ASC, t.id ASC LIMIT ?`, statusArgs
}

// prunedRunsWithIntervalRowsQuery lists the stamped runs whose deletion has
// not finished, through idx_tests_interval_rows_pruned_at_id.
const prunedRunsWithIntervalRowsQuery = `SELECT t.id FROM tests t
		WHERE t.interval_rows_pruned_at IS NOT NULL AND t.interval_rows_deleted_at IS NULL
		ORDER BY t.interval_rows_pruned_at ASC, t.id ASC LIMIT ?`

func (s *SQLiteStore) ListIntervalRowRetentionCandidates(ctx context.Context, cutoff time.Time, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, nil
	}
	query, statusArgs := intervalRowRetentionCandidatesQuery()
	return s.queryIntervalRowRetentionIDs(ctx, query, joinArgs(statusArgs, []any{cutoff.UTC(), clampIntervalRowRetentionLimit(limit)})...)
}

func (s *SQLiteStore) ListPrunedRunsWithIntervalRows(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, nil
	}
	return s.queryIntervalRowRetentionIDs(ctx, prunedRunsWithIntervalRowsQuery, clampIntervalRowRetentionLimit(limit))
}

func (s *SQLiteStore) CountRunIntervalRows(ctx context.Context, testID string) (int64, error) {
	var count int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM test_interval_summaries WHERE test_id = ?`, strings.TrimSpace(testID)).Scan(&count)
	return count, err
}

// CountRunIntervalRowsWithLatency counts the run's interval rows that carry a
// network latency probe (latency_json): interval-row retention prunes a run
// only when its archive holds at least as many probes.
func (s *SQLiteStore) CountRunIntervalRowsWithLatency(ctx context.Context, testID string) (int64, error) {
	var count int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM test_interval_summaries WHERE test_id = ? AND latency_json IS NOT NULL AND latency_json <> ''`, strings.TrimSpace(testID)).Scan(&count)
	return count, err
}

func (s *SQLiteStore) StampIntervalRowsPruned(ctx context.Context, testID string, cutoff, now time.Time) (bool, error) {
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return false, errors.New("interval row retention test id is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin interval row retention stamp: %w", err)
	}
	defer tx.Rollback()
	// One statement takes the run's row lock (the write lock on SQLite) and
	// checks eligibility, so a refresh bump (which locks the row) cannot
	// interleave.
	eligible, statusArgs := intervalRowRetentionEligible("tests")
	result, err := tx.ExecContext(ctx, `UPDATE tests SET interval_rows_pruned_at = ? WHERE id = ? AND `+eligible+` AND `+intervalRowsPresent("tests"),
		joinArgs([]any{now.UTC(), testID}, statusArgs, []any{cutoff.UTC()})...)
	if err != nil {
		return false, fmt.Errorf("stamp interval row retention: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit interval row retention stamp: %w", err)
	}
	return affected > 0, nil
}

// pruneChunkQueries delete the oldest rows of a stamped run.
var pruneChunkQueries = []string{
	`DELETE FROM test_interval_summaries WHERE test_id = ? AND timestamp IN (
		SELECT timestamp FROM test_interval_summaries WHERE test_id = ? ORDER BY timestamp ASC LIMIT ?)
	AND EXISTS (SELECT 1 FROM tests WHERE id = ? AND interval_rows_pruned_at IS NOT NULL)`,
	`DELETE FROM test_history WHERE test_id = ? AND timestamp IN (
		SELECT timestamp FROM test_history WHERE test_id = ? ORDER BY timestamp ASC LIMIT ?)
	AND EXISTS (SELECT 1 FROM tests WHERE id = ? AND interval_rows_pruned_at IS NOT NULL)`,
}

func (s *SQLiteStore) DeletePrunedIntervalRows(ctx context.Context, testID string, batch int) (int64, error) {
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return 0, errors.New("interval row retention test id is required")
	}
	if batch <= 0 {
		batch = IntervalRowDeleteBatch
	}
	for _, query := range pruneChunkQueries {
		result, err := s.db.ExecContext(ctx, query, testID, testID, batch, testID)
		if err != nil {
			return 0, fmt.Errorf("prune interval rows: %w", err)
		}
		deleted, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		if deleted > 0 {
			return deleted, nil
		}
	}
	// Nothing left: the deletion is finished, and the run leaves the finish
	// list. Stamped rows gain no new interval rows (see above).
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin interval rows deleted stamp: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE tests SET interval_rows_deleted_at = ?
		WHERE id = ? AND interval_rows_pruned_at IS NOT NULL AND interval_rows_deleted_at IS NULL`, time.Now().UTC(), testID); err != nil {
		return 0, fmt.Errorf("record interval rows deleted: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit interval rows deleted stamp: %w", err)
	}
	return 0, nil
}

// PruneRunIntervalRows stamps an eligible run and deletes all of its rows,
// chunk by chunk. It reports whether it stamped the run.
func (s *SQLiteStore) PruneRunIntervalRows(ctx context.Context, testID string, cutoff, now time.Time) (bool, error) {
	stamped, err := s.StampIntervalRowsPruned(ctx, testID, cutoff, now)
	if err != nil || !stamped {
		return false, err
	}
	for {
		deleted, err := s.DeletePrunedIntervalRows(ctx, testID, IntervalRowDeleteBatch)
		if err != nil {
			return true, err
		}
		if deleted == 0 {
			return true, nil
		}
	}
}

func (s *SQLiteStore) IntervalRowsPrunedAt(ctx context.Context, testID string) (*time.Time, error) {
	var prunedAt *time.Time
	err := s.db.QueryRowContext(ctx, `SELECT interval_rows_pruned_at FROM tests WHERE id = ?`, strings.TrimSpace(testID)).Scan(&prunedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if prunedAt != nil {
		utc := prunedAt.UTC()
		prunedAt = &utc
	}
	return prunedAt, nil
}
