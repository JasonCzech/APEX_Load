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
	return state, true, nil
}
