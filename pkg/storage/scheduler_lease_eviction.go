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
// fence sets restart with every statement and idle gap (they must not end
// legitimate work before the holder's deadline), and on PostgreSQL 16 and
// earlier nothing ends the transaction as a whole. The lock it holds keeps
// the successor from acquiring. So the successor evicts it: an acquirer that
// finds the lease expired by the database clock and cannot get the row lock
// terminates the fenced writers that hold it (review rounds 3 to 5).
//
// The holders are identified by the tag every PostgreSQL fenced transaction
// carries once it holds the lease row (postgresFenceTag): this
// installation's lease (the lease table's oid and the lease name, so another
// installation's schema in the same database never matches), the writer's
// owner and the writer's deadline, in the backend's application_name. Only a
// backend tagged for this lease, by an owner other than the acquirer, with a
// deadline already passed by the database clock is terminated, and only while
// the lease row is expired and names another owner. A renewal, a contender's
// acquisition and any other transaction carry no tag and are never
// terminated; a row locked by several transactions (MultiXact) needs no
// special case.
//
// What terminating does to the writer: a bound writer's deadline is its own
// local deadline, after which its fence refuses to commit, so nothing it
// could still commit is lost. An unbound writer (its store knows no local
// deadline for its token) is tagged with the lease row's expiry instead; past
// it, its commit would still have been accepted, so terminating it rolls back
// work it may be doing, slowly but alive. It sees a failed write, as for any
// lost session, and its lease has expired. Both kinds also end server side
// without eviction: a bound fence's statement and idle limits, and an unbound
// fence's idle limit (the time left until the lease's expiry plus the
// slack), end a frozen holder after its deadline.
//
// Privileges: application_name is visible in pg_stat_activity to every role,
// so finding the holder needs none. Terminating it needs the same role, or
// membership in pg_signal_backend for replicas that connect as different
// roles (never a superuser's backend). Without it the acquirer logs once
// what to grant and keeps waiting, until the frozen holder's own idle limit
// ends it.
//
// A remaining race: the tag is read and the backend signalled in one
// statement, but not atomically. A transaction that ends in between, and
// whose backend a connection pooler hands to another client at once, could
// have that client's transaction terminated. The window is the time between
// the snapshot and the signal of one statement, and the tagged transaction
// must be past its deadline and still holding the expired lease's row the
// moment before.

// postgresTakeoverLockProbe is how long a takeover attempt waits for the
// lease row lock before it looks for an expired holder to evict. It then
// keeps waiting for the rest of its budget.
const postgresTakeoverLockProbe = time.Second

// postgresEvictExpiredLeaseHolder terminates the tagged fenced writers of an
// expired lease (see above). Parameters: lease name, acquirer owner token
// (twice).
var postgresEvictExpiredLeaseHolder = `WITH lease AS MATERIALIZED (
	SELECT name, ` + postgresFenceLeaseIdentity("name") + ` AS lease_hash
	FROM scheduler_leases
	WHERE name = ? AND owner_id <> ? AND expires_at <= clock_timestamp()
), acquirer AS MATERIALIZED (
	SELECT left(md5(CAST(? AS TEXT)), 16) AS owner_hash
), tagged AS MATERIALIZED (
	SELECT activity.pid,
		split_part(activity.application_name, '/', 2) AS lease_hash,
		split_part(activity.application_name, '/', 3) AS owner_hash,
		CASE WHEN activity.application_name ~ '^` + postgresFenceTagPrefix + `[0-9a-f]{12}/[0-9a-f]{16}/[0-9]{1,18}$'
			THEN CAST(split_part(activity.application_name, '/', 4) AS BIGINT) END AS deadline_ms
	FROM pg_stat_activity activity
	WHERE activity.datid = (SELECT oid FROM pg_database WHERE datname = current_database())
		AND activity.pid <> pg_backend_pid()
		AND activity.application_name LIKE '` + postgresFenceTagPrefix + `%'
)
SELECT tagged.pid, pg_terminate_backend(tagged.pid)
FROM tagged, lease, acquirer
WHERE tagged.lease_hash = lease.lease_hash
	AND tagged.owner_hash <> acquirer.owner_hash
	AND tagged.deadline_ms IS NOT NULL
	AND tagged.deadline_ms < CAST(floor(extract(epoch FROM clock_timestamp()) * 1000) AS BIGINT)`

// evictionRefusedOnce logs, once per store, that this database role may not
// terminate the expired holder's backend.
var evictionRefusedOnce sync.Map // *SQLiteStore -> *sync.Once

// evictExpiredSchedulerLeaseHolder terminates the tagged fenced writers that
// hold the row lock of lease name while the lease is expired and names an
// owner other than ownerID. It reports how many backends it terminated.
// Without the privilege to terminate one (pg_signal_backend, or the same
// role), it logs once naming that grant and reports none: the acquirer then
// keeps waiting.
func (s *SQLiteStore) evictExpiredSchedulerLeaseHolder(ctx context.Context, name, ownerID string) (int, error) {
	if s == nil || s.db == nil || s.db.dialect != storeDialectPostgres {
		return 0, nil
	}
	rows, err := s.db.leasePoolFor(name).QueryContext(ctx, postgresEvictExpiredLeaseHolder, name, ownerID, ownerID)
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
			slog.Warn("terminated the backend of an expired scheduler lease holder that kept the lease row locked past its deadline", "lease", name, "pid", pid)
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
		slog.Warn("cannot terminate an expired scheduler lease holder that keeps the lease row locked; grant the controllers' database role pg_signal_backend (GRANT pg_signal_backend TO <role>) or run every replica as the same role; waiting for the holder instead", "lease", name, "err", err)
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
