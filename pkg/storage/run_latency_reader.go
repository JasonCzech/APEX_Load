package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// RunLatencyRow is one persisted interval row's route latency probe data:
// the row's timestamp, its encoded latency document, and the cursor that
// resumes a read after it.
//
// Timestamp is returned exactly as the store decoded it, in the zone it was
// written in; it is not normalised to UTC.
type RunLatencyRow struct {
	Timestamp   time.Time
	LatencyJSON string
	Cursor      RunLatencyCursor
}

// RunLatencyCursor marks how far a run's latency rows have been read. The
// zero cursor starts at the oldest retained row. Callers only pass back a
// Cursor this reader returned.
//
// SQLite keeps timestamps as text in the writer's zone and compares them as
// text, so their order breaks wherever the zone's UTC offset changes (a
// daylight-saving fall-back writes an hour of rows that sort below the hour
// before it). A SQLite read is therefore ordered and resumed by insertion
// (Seq, the row's rowid): the controller writes a run's rows in time order.
// This assumes rowids are not renumbered while the run is active (nothing
// rewrites the table's rowids under a reader that holds a cursor).
// PostgreSQL compares timestamps as instants; a read there is ordered by
// timestamp and resumed at Timestamp, skipping the Ties rows at that
// timestamp already read. There is no unique tie-breaker, so rows sharing a
// timestamp may come back in another order on the next read: one may be
// returned twice (a caller de-duplicates probes by their own timestamps) and
// another skipped, which only lowers coverage.
type RunLatencyCursor struct {
	Seq       int64
	Timestamp time.Time
	Ties      int
}

// IsZero reports whether the cursor starts at the oldest retained row.
func (c RunLatencyCursor) IsZero() bool {
	return c.Seq == 0 && c.Timestamp.IsZero() && c.Ties == 0
}

// RunLatencyReader reads a run's persisted route latency rows incrementally.
type RunLatencyReader interface {
	// ListRunLatencyAfter returns the run's interval rows that carry route
	// latency and come after the cursor, oldest first, at most limit. A zero
	// cursor starts at the oldest row the store retains for the run.
	ListRunLatencyAfter(ctx context.Context, testID string, after RunLatencyCursor, limit int) ([]RunLatencyRow, error)
	// RunIntervalRowsRetainedFrom returns the timestamp of the oldest interval
	// row the store retains for the run, and true, once the run holds as many
	// rows as the store keeps (older rows may have been trimmed); false while
	// every row the run wrote is still retained.
	RunIntervalRowsRetainedFrom(ctx context.Context, testID string) (time.Time, bool, error)
}

// MaxRunLatencyPage is the largest page ListRunLatencyAfter serves. It is
// also the most rows the store retains for a run, so a read from the start
// with this limit returns every retained row.
const MaxRunLatencyPage = maxPersistedTestHistoryPoints

// RunIntervalRowsRetainedFrom reports the run's retention cutoff in
// test_interval_summaries (persistedHistoryCutoff).
func (s *SQLiteStore) RunIntervalRowsRetainedFrom(ctx context.Context, testID string) (time.Time, bool, error) {
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return time.Time{}, false, errors.New("run interval retention read requires a test id")
	}
	return s.persistedHistoryCutoff(ctx, "test_interval_summaries", testID)
}

// ListRunLatencyAfter reads test_interval_summaries. It never writes. A read
// from the start is bounded to the retained window (persistedHistoryCutoff),
// the same window the writer trim keeps, whether or not the paced trim has
// run. See RunLatencyCursor for how each dialect orders and resumes.
func (s *SQLiteStore) ListRunLatencyAfter(ctx context.Context, testID string, after RunLatencyCursor, limit int) ([]RunLatencyRow, error) {
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return nil, errors.New("run latency read requires a test id")
	}
	if limit < 1 || limit > MaxRunLatencyPage {
		return nil, errors.New("run latency page must contain 1-3600 rows")
	}
	if after.Seq < 0 || after.Ties < 0 {
		return nil, errors.New("invalid run latency cursor")
	}
	postgres := s.db.dialect == storeDialectPostgres
	query := `SELECT timestamp, latency_json FROM test_interval_summaries
		WHERE test_id = ? AND latency_json IS NOT NULL AND latency_json <> ''`
	if !postgres {
		query = `SELECT rowid, timestamp, latency_json FROM test_interval_summaries
		WHERE test_id = ? AND latency_json IS NOT NULL AND latency_json <> ''`
	}
	args := []any{testID}
	if after.IsZero() {
		cutoff, windowed, err := s.persistedHistoryCutoff(ctx, "test_interval_summaries", testID)
		if err != nil {
			return nil, err
		}
		if windowed {
			query += ` AND timestamp >= ?`
			args = append(args, cutoff)
		}
	}
	switch {
	case postgres && !after.IsZero():
		query += ` AND timestamp >= ? ORDER BY timestamp ASC LIMIT ? OFFSET ?`
		args = append(args, after.Timestamp, limit, after.Ties)
	case postgres:
		query += ` ORDER BY timestamp ASC LIMIT ?`
		args = append(args, limit)
	case !after.IsZero():
		query += ` AND rowid > ? ORDER BY rowid ASC LIMIT ?`
		args = append(args, after.Seq, limit)
	default:
		query += ` ORDER BY rowid ASC LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RunLatencyRow{}
	cursor := after
	for rows.Next() {
		var at time.Time
		var encoded sql.NullString
		if postgres {
			if err := rows.Scan(&at, &encoded); err != nil {
				return nil, err
			}
			// Rows sharing a timestamp are counted, so the next read skips
			// exactly the ones already returned.
			if !cursor.Timestamp.IsZero() && at.Equal(cursor.Timestamp) {
				cursor.Ties++
			} else {
				cursor.Timestamp, cursor.Ties = at, 1
			}
		} else {
			var seq int64
			if err := rows.Scan(&seq, &at, &encoded); err != nil {
				return nil, err
			}
			cursor = RunLatencyCursor{Seq: seq, Timestamp: at}
		}
		out = append(out, RunLatencyRow{Timestamp: at, LatencyJSON: encoded.String, Cursor: cursor})
	}
	return out, rows.Err()
}
