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
	rows, err := s.listRunIntervalColumnAfter(ctx, testID, "latency_json", true, after, limit)
	if err != nil {
		return nil, err
	}
	out := make([]RunLatencyRow, len(rows))
	for i, row := range rows {
		out[i] = RunLatencyRow{Timestamp: row.Timestamp, LatencyJSON: row.DeviceJSON, Cursor: row.Cursor}
	}
	return out, nil
}

// RunDeviceRow is one persisted interval row's device observer summary
// (device_json, protocol.DeviceSummary): the row's timestamp, the encoded
// summary ("" when the interval has none) and the cursor that resumes a read
// after it. Timestamp is returned as RunLatencyRow's is.
type RunDeviceRow struct {
	Timestamp  time.Time
	DeviceJSON string
	Cursor     RunLatencyCursor
}

// RunDeviceReader reads a run's persisted interval rows with their device
// observer summaries incrementally (device SLAs judged while the run is
// active). Every interval row is returned, with or without a summary: a
// device's crash totals carry through the intervals that report nothing.
type RunDeviceReader interface {
	// ListRunDeviceAfter returns the run's interval rows after the cursor,
	// oldest first, at most limit (1 to MaxRunLatencyPage); a zero cursor
	// starts at the oldest row the store retains for the run. Rows are
	// ordered and resumed as ListRunLatencyAfter's are.
	ListRunDeviceAfter(ctx context.Context, testID string, after RunLatencyCursor, limit int) ([]RunDeviceRow, error)
	RunIntervalRowsRetainedFrom(ctx context.Context, testID string) (time.Time, bool, error)
}

// ListRunDeviceAfter reads test_interval_summaries. It never writes.
func (s *SQLiteStore) ListRunDeviceAfter(ctx context.Context, testID string, after RunLatencyCursor, limit int) ([]RunDeviceRow, error) {
	return s.listRunIntervalColumnAfter(ctx, testID, "device_json", false, after, limit)
}

// listRunIntervalColumnAfter reads one JSON column of a run's interval rows
// after the cursor (see RunLatencyCursor). column is one of the fixed
// column names above, never caller text; with required set, only rows that
// carry a value are returned. The value comes back in DeviceJSON.
func (s *SQLiteStore) listRunIntervalColumnAfter(ctx context.Context, testID, column string, required bool, after RunLatencyCursor, limit int) ([]RunDeviceRow, error) {
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return nil, errors.New("run interval read requires a test id")
	}
	switch column {
	case "latency_json", "device_json":
	default:
		return nil, errors.New("unsupported run interval column")
	}
	if limit < 1 || limit > MaxRunLatencyPage {
		return nil, errors.New("run interval page must contain 1-3600 rows")
	}
	if after.Seq < 0 || after.Ties < 0 {
		return nil, errors.New("invalid run interval cursor")
	}
	postgres := s.db.dialect == storeDialectPostgres
	filter := ``
	if required {
		filter = ` AND ` + column + ` IS NOT NULL AND ` + column + ` <> ''`
	}
	query := `SELECT timestamp, ` + column + ` FROM test_interval_summaries
		WHERE test_id = ?` + filter
	if !postgres {
		query = `SELECT rowid, timestamp, ` + column + ` FROM test_interval_summaries
		WHERE test_id = ?` + filter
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
	out := []RunDeviceRow{}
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
		out = append(out, RunDeviceRow{Timestamp: at, DeviceJSON: encoded.String, Cursor: cursor})
	}
	return out, rows.Err()
}
