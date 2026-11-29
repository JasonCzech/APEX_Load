package storage

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// A frozen or partitioned lease holder can keep the lease row locked inside a
// fenced transaction long after its lease expired: the server-side limits a
// bound fence sets restart with every statement and idle gap (they must not
// end legitimate work before the holder's deadline), and on PostgreSQL 16 and
// earlier nothing ends the transaction as a whole. The holder's writes can no
// longer commit (its fence refuses them once its local deadline, which comes
// before the database expiry, has passed), but the lock it holds keeps the
// successor from acquiring. So the successor evicts it: an acquirer that finds
// the lease expired by the database clock and cannot get the row lock
// terminates the backend holding it (review round 3, H1).

// postgresTakeoverLockProbe is how long a takeover attempt waits for the
// lease row lock before it looks for an expired holder to evict.
const postgresTakeoverLockProbe = time.Second

// postgresEvictExpiredLeaseHolder terminates the backend whose transaction
// holds the lease row lock, only while, in the same statement, the lease is
// expired by the database clock and names an owner other than the acquirer.
// The holder is found through the row's xmax: a FOR UPDATE locker's
// transaction id, which that backend holds as a granted ExclusiveLock on its
// own transactionid. A row locked by several transactions has a MultiXactId
// there instead, which names no backend's transaction id lock; that case is
// left to the ordinary wait. The holder's transaction must also have begun
// before the lease expired: a contender's acquisition, which begins after it,
// is never terminated. Only backends of this database are considered.
const postgresEvictExpiredLeaseHolder = `SELECT activity.pid, pg_terminate_backend(activity.pid)
FROM scheduler_leases lease
JOIN pg_locks holder ON holder.locktype = 'transactionid' AND holder.mode = 'ExclusiveLock' AND holder.granted AND holder.transactionid = lease.xmax
JOIN pg_stat_activity activity ON activity.pid = holder.pid AND activity.backend_xid = lease.xmax
WHERE lease.name = ? AND lease.owner_id <> ? AND lease.expires_at <= clock_timestamp()
	AND activity.pid <> pg_backend_pid() AND activity.datname = current_database()
	AND activity.xact_start IS NOT NULL AND activity.xact_start < lease.expires_at`

// evictionRefusedOnce logs, once per store, that this database role may not
// terminate the expired holder's backend.
var evictionRefusedOnce sync.Map // *SQLiteStore -> *sync.Once

// evictExpiredSchedulerLeaseHolder terminates the backend holding the row
// lock of lease name while the lease is expired and names another owner than
// ownerID. It reports how many backends it terminated. Without the privilege
// to terminate the holder (pg_signal_backend, or the same role), it logs once
// and reports none: the acquirer then waits as before.
func (s *SQLiteStore) evictExpiredSchedulerLeaseHolder(ctx context.Context, name, ownerID string) (int, error) {
	if s == nil || s.db == nil || s.db.dialect != storeDialectPostgres {
		return 0, nil
	}
	rows, err := s.db.leasePoolFor(name).QueryContext(ctx, postgresEvictExpiredLeaseHolder, name, ownerID)
	if err != nil {
		if postgresInsufficientPrivilege(err) {
			s.logEvictionRefused(name, err)
			return 0, nil
		}
		return 0, err
	}
	defer rows.Close()
	terminated := 0
	for rows.Next() {
		var pid int64
		var ok bool
		if err := rows.Scan(&pid, &ok); err != nil {
			return terminated, err
		}
		if ok {
			terminated++
			slog.Warn("terminated the backend of an expired scheduler lease holder that kept the lease row locked", "lease", name, "pid", pid)
		}
	}
	if err := rows.Err(); err != nil {
		if postgresInsufficientPrivilege(err) {
			s.logEvictionRefused(name, err)
			return terminated, nil
		}
		return terminated, err
	}
	return terminated, nil
}

func (s *SQLiteStore) logEvictionRefused(name string, err error) {
	once, _ := evictionRefusedOnce.LoadOrStore(s, &sync.Once{})
	once.(*sync.Once).Do(func() {
		slog.Warn("cannot terminate an expired scheduler lease holder that keeps the lease row locked (the database role needs pg_signal_backend); waiting for it instead", "lease", name, "err", err)
	})
}

// postgresInsufficientPrivilege reports SQLSTATE 42501.
func postgresInsufficientPrivilege(err error) bool {
	var coded interface{ SQLState() string }
	return errors.As(err, &coded) && coded.SQLState() == "42501"
}

// postgresLockNotAvailable reports SQLSTATE 55P03 (lock_timeout).
func postgresLockNotAvailable(err error) bool {
	var coded interface{ SQLState() string }
	return errors.As(err, &coded) && coded.SQLState() == "55P03"
}
