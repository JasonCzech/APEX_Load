package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// SchedulerLeaseState is what a lease row records, read for observation
// (SchedulerLeaseStateContext): its owner token, monotonic generation, when
// that owner acquired it, when it expires, and whether it has expired by the
// database clock. A released lease keeps its row (owner and generation) with
// an expiry in the past.
type SchedulerLeaseState struct {
	OwnerID    string
	Generation uint64
	AcquiredAt time.Time
	ExpiresAt  time.Time
	Expired    bool
	// ObservedAt is the clock Expired was decided by when the row was read:
	// the database clock on PostgreSQL, this host's on SQLite.
	ObservedAt time.Time
}

// postgresSchedulerLeaseStateRead reads the row and the database clock in one
// round trip, without a lock.
const postgresSchedulerLeaseStateRead = `SELECT owner_id, generation, acquired_at, expires_at, clock_timestamp() FROM scheduler_leases WHERE name = ?`

// SchedulerLeaseStateContext reads the lease row named name for display
// (found is false when there is no row). It is a plain read, bounded by ctx,
// that takes no lock. It runs on the main pool, never the execution lease's
// reserved one (leasePoolFor), so a display read cannot hold a connection a
// renewal or release needs. Expired is decided by the database
// clock on PostgreSQL; SQLite's clock is this host's.
func (s *SQLiteStore) SchedulerLeaseStateContext(ctx context.Context, name string) (SchedulerLeaseState, bool, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return SchedulerLeaseState{}, false, errors.New("scheduler lease name is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var state SchedulerLeaseState
	var generation int64
	var err error
	var now time.Time
	if s.db.dialect == storeDialectPostgres {
		err = s.db.QueryRowContext(ctx, postgresSchedulerLeaseStateRead, name).
			Scan(&state.OwnerID, &generation, &state.AcquiredAt, &state.ExpiresAt, &now)
	} else {
		err = s.db.QueryRowContext(ctx, `SELECT owner_id, generation, acquired_at, expires_at FROM scheduler_leases WHERE name = ?`, name).
			Scan(&state.OwnerID, &generation, &state.AcquiredAt, &state.ExpiresAt)
		now = time.Now()
	}
	if errors.Is(err, sql.ErrNoRows) {
		return SchedulerLeaseState{}, false, nil
	}
	if err != nil {
		return SchedulerLeaseState{}, false, err
	}
	if generation > 0 {
		state.Generation = uint64(generation)
	}
	state.AcquiredAt = state.AcquiredAt.UTC()
	state.ExpiresAt = state.ExpiresAt.UTC()
	state.Expired = !now.Before(state.ExpiresAt)
	state.ObservedAt = now.UTC()
	return state, true, nil
}

// DatabaseNowContext reads the database clock (this host's clock on SQLite),
// for a decision that compares against times other controllers wrote.
func (s *SQLiteStore) DatabaseNowContext(ctx context.Context) (time.Time, error) {
	if s == nil || s.db == nil {
		return time.Time{}, errors.New("storage is not initialized")
	}
	if s.db.dialect != storeDialectPostgres {
		return time.Now().UTC(), nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var now time.Time
	if err := s.db.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return time.Time{}, err
	}
	return now.UTC(), nil
}

// LiveExecutionLeaseGeneration is one unexpired execution-slot lease row:
// the slot's lease name and the generation its current holder runs under.
type LiveExecutionLeaseGeneration struct {
	Name       string
	Generation uint64
}

// LiveExecutionLeaseGenerationsContext lists every execution-slot lease row
// (slot 0's ExecutionLeaseName and each WorkerExecutionLeasePrefix row) that a
// holder owns and that has not expired, by the database clock on PostgreSQL
// (this host's clock on SQLite). A released row (no owner) or an expired one
// is a dead lineage and is left out. It is a plain read bounded by ctx that
// takes no lock, on the main pool.
func (s *SQLiteStore) LiveExecutionLeaseGenerationsContext(ctx context.Context) ([]LiveExecutionLeaseGeneration, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("storage is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	query := `SELECT name, COALESCE(owner_id, ''), COALESCE(generation, 0), expires_at FROM scheduler_leases WHERE name = ? OR name LIKE 'controller-execution-slot-%'`
	now := time.Now()
	if s.db.dialect == storeDialectPostgres {
		query = `SELECT name, COALESCE(owner_id, ''), COALESCE(generation, 0), expires_at, clock_timestamp() FROM scheduler_leases WHERE name = ? OR name LIKE 'controller-execution-slot-%'`
	}
	rows, err := s.db.QueryContext(ctx, query, ExecutionLeaseName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type leaseRow struct {
		name       string
		owner      string
		generation int64
		expires    time.Time
	}
	var all []leaseRow
	for rows.Next() {
		var row leaseRow
		if s.db.dialect == storeDialectPostgres {
			var dbNow time.Time
			if err := rows.Scan(&row.name, &row.owner, &row.generation, &row.expires, &dbNow); err != nil {
				return nil, err
			}
			now = dbNow
		} else if err := rows.Scan(&row.name, &row.owner, &row.generation, &row.expires); err != nil {
			return nil, err
		}
		all = append(all, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	live := make([]LiveExecutionLeaseGeneration, 0, len(all))
	for _, row := range all {
		if _, ok := ExecutionSlotForLeaseName(row.name); !ok {
			continue
		}
		if strings.TrimSpace(row.owner) == "" || row.generation <= 0 || !now.Before(row.expires) {
			continue
		}
		live = append(live, LiveExecutionLeaseGeneration{Name: row.name, Generation: uint64(row.generation)})
	}
	return live, nil
}
