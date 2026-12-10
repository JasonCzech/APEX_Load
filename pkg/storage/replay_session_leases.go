package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// ReplaySessionLeaseAcquireResult identifies why a distributed replay-session
// reservation did or did not succeed. Active leases and retained-ID tombstones
// share a dedicated table and use the database clock for ownership fencing.
type ReplaySessionLeaseAcquireResult string

const (
	ReplaySessionLeaseAcquired        ReplaySessionLeaseAcquireResult = "acquired"
	ReplaySessionLeaseConflict        ReplaySessionLeaseAcquireResult = "conflict"
	ReplaySessionLeaseGlobalCapacity  ReplaySessionLeaseAcquireResult = "global_capacity"
	ReplaySessionLeaseProjectCapacity ReplaySessionLeaseAcquireResult = "project_capacity"
	ReplaySessionLeaseSlotNotOwned    ReplaySessionLeaseAcquireResult = "slot_not_owned"
)

// ErrReplaySessionSlotNotOwned is returned when a worker slot session lease
// acquisition finds that the caller's execution slot lease is missing or
// held by a different owner inside the acquisition transaction.
var ErrReplaySessionSlotNotOwned = errors.New("execution slot lease is not held by session owner")

const (
	replaySessionAllocatorName  = "replay-session-allocator:v2"
	replaySessionAllocatorOwner = "replay-session-allocator"
	replaySessionCleanupBatch   = 256
	replaySessionStateActive    = "active"
	replaySessionStateRetained  = "retained"
)

// ExecutionLeaseProcessKey returns the live-process prefix (`<ownerID>/<processNonce>/`)
// for an execution lease owner token when shaped as `<ownerID>/<processNonce>/<attempt>`,
// allowing retained session ownership checks to hold across in-process term rotations.
// Legacy or shorter tokens return trimmed as-is for exact comparison.
func ExecutionLeaseProcessKey(token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	lastSlash := strings.LastIndexByte(token, '/')
	if lastSlash <= 0 || lastSlash == len(token)-1 {
		return token
	}
	for i := lastSlash + 1; i < len(token); i++ {
		if token[i] < '0' || token[i] > '9' {
			return token
		}
	}
	firstSlash := strings.IndexByte(token[:lastSlash], '/')
	if firstSlash <= 0 || firstSlash >= lastSlash-1 {
		return token
	}
	return token[:lastSlash+1]
}

// SameExecutionLeaseProcess reports whether two non-empty lease owner tokens
// belong to the same live controller process across in-process term rotations.
func SameExecutionLeaseProcess(a, b string) bool {
	ka := ExecutionLeaseProcessKey(a)
	return ka != "" && ka == ExecutionLeaseProcessKey(b)
}

// sqlLeaseOwnerProcessKey mirrors ExecutionLeaseProcessKey in dialect-portable
// SQLite and PostgreSQL SQL using rtrim over trailing attempt digits.
func sqlLeaseOwnerProcessKey(expr string) string {
	return "(CASE WHEN rtrim(" + expr + ", '0123456789') <> " + expr + " AND rtrim(" + expr + ", '0123456789') LIKE '_%/_%/' THEN rtrim(" + expr + ", '0123456789') ELSE " + expr + " END)"
}

// TryAcquireReplaySessionLease atomically enforces exact-ID ownership plus the
// global and per-project active-session caps, attributing the session to slot 0.
func (s *SQLiteStore) TryAcquireReplaySessionLease(
	ctx context.Context,
	sessionID, ownerToken, projectID string,
	ttl time.Duration,
	globalLimit, projectLimit int,
) (ReplaySessionLeaseAcquireResult, error) {
	return s.TryAcquireReplaySessionLeaseWithSlot(ctx, sessionID, ownerToken, projectID, ttl, globalLimit, projectLimit, 0, "")
}

// TryAcquireReplaySessionLeaseWithSlot atomically enforces exact-ID ownership plus the
// global and per-project active-session caps while stamping execution_slot and
// execution_lease_owner for multi-controller session routing and dead-worker sweep.
func (s *SQLiteStore) TryAcquireReplaySessionLeaseWithSlot(
	ctx context.Context,
	sessionID, ownerToken, projectID string,
	ttl time.Duration,
	globalLimit, projectLimit int,
	executionSlot int,
	executionLeaseOwner string,
) (ReplaySessionLeaseAcquireResult, error) {
	sessionID, ownerToken, projectID, err := validateReplaySessionLeaseIdentity(sessionID, ownerToken, projectID, ttl)
	if err != nil {
		return "", err
	}
	if globalLimit <= 0 || projectLimit <= 0 || projectLimit > globalLimit {
		return "", errors.New("replay session lease limits must be positive and project limit must not exceed global limit")
	}
	if executionSlot < 0 {
		return "", errors.New("replay session execution_slot must be non-negative")
	}
	executionLeaseOwner = strings.TrimSpace(executionLeaseOwner)
	if ctx == nil {
		ctx = context.Background()
	}

	tx, err := s.beginReplaySessionLeaseTransaction(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	// This insert is intentionally the first database operation. On SQLite it
	// obtains the writer lock before any snapshot read; on PostgreSQL the update
	// below row-locks the shared allocator until commit.
	metadataNow := time.Now().UTC()
	if _, err := replayLeaseExecContext(ctx, tx, `INSERT INTO scheduler_leases (name, owner_id, generation, acquired_at, expires_at, updated_at)
		VALUES (?, ?, 1, ?, ?, ?)
		ON CONFLICT(name) DO NOTHING`, replaySessionAllocatorName, replaySessionAllocatorOwner, metadataNow, metadataNow, metadataNow); err != nil {
		return "", fmt.Errorf("initialize replay session allocator: %w", err)
	}
	if _, err := replayLeaseExecContext(ctx, tx, `UPDATE scheduler_leases SET updated_at = updated_at WHERE name = ?`, replaySessionAllocatorName); err != nil {
		return "", fmt.Errorf("lock replay session allocator: %w", err)
	}

	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return "", fmt.Errorf("read replay session lease database clock: %w", err)
	}

	if executionSlot >= 1 && s.db.dialect == storeDialectPostgres {
		slotLeaseName, nameErr := ExecutionLeaseNameForSlot(executionSlot)
		if nameErr != nil {
			return "", nameErr
		}
		var slotOwner string
		var slotExpiry time.Time
		slotErr := replayLeaseQueryRowContext(ctx, tx, `SELECT owner_id, expires_at FROM scheduler_leases WHERE name = ?`, slotLeaseName).Scan(&slotOwner, &slotExpiry)
		if errors.Is(slotErr, sql.ErrNoRows) || (slotErr == nil && !slotExpiry.After(now)) {
			return ReplaySessionLeaseSlotNotOwned, fmt.Errorf("%w: slot %d lease expired", ErrReplaySessionSlotNotOwned, executionSlot)
		}
		if slotErr != nil {
			return "", fmt.Errorf("verify replay session slot lease: %w", slotErr)
		}
		if executionLeaseOwner != "" && strings.TrimSpace(slotOwner) != executionLeaseOwner {
			return ReplaySessionLeaseSlotNotOwned, fmt.Errorf("%w: slot %d owned by %q", ErrReplaySessionSlotNotOwned, executionSlot, strings.TrimSpace(slotOwner))
		}
	}

	// Remove a bounded batch on every admission so abandoned active rows and
	// expired retained-ID tombstones cannot accumulate without limit. The expiry
	// index keeps this independent of the historical table size.
	if _, err := replayLeaseExecContext(ctx, tx, `DELETE FROM replay_session_leases
		WHERE session_id IN (
			SELECT session_id FROM replay_session_leases
			WHERE expires_at <= ?
			ORDER BY expires_at, session_id
			LIMIT ?
		)`, now, replaySessionCleanupBatch); err != nil {
		return "", fmt.Errorf("purge expired replay session leases: %w", err)
	}

	// Durable artifacts keep the namespace even after process pruning or lease
	// expiry. Physical cleanup, not a clock alone, releases this tombstone.
	var artifactCount int
	if err := replayLeaseQueryRowContext(ctx, tx, `SELECT COUNT(*) FROM replay_artifact_receipts WHERE session_id=?`, sessionID).Scan(&artifactCount); err != nil {
		return "", err
	}
	if artifactCount != 0 {
		return ReplaySessionLeaseConflict, nil
	}

	var existingExpiry time.Time
	err = replayLeaseQueryRowContext(ctx, tx, `SELECT expires_at FROM replay_session_leases WHERE session_id = ?`, sessionID).Scan(&existingExpiry)
	if err == nil && existingExpiry.After(now) {
		return ReplaySessionLeaseConflict, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read replay session lease: %w", err)
	}

	var globalCount int
	if err := replayLeaseQueryRowContext(ctx, tx, `SELECT COUNT(*) FROM replay_session_leases
		WHERE state = ? AND expires_at > ?`, replaySessionStateActive, now).Scan(&globalCount); err != nil {
		return "", fmt.Errorf("count active replay session leases: %w", err)
	}
	if globalCount >= globalLimit {
		return ReplaySessionLeaseGlobalCapacity, nil
	}

	var projectCount int
	if err := replayLeaseQueryRowContext(ctx, tx, `SELECT COUNT(*) FROM replay_session_leases
		WHERE project_id = ? AND state = ? AND expires_at > ?`,
		projectID, replaySessionStateActive, now).Scan(&projectCount); err != nil {
		return "", fmt.Errorf("count active project replay session leases: %w", err)
	}
	if projectCount >= projectLimit {
		return ReplaySessionLeaseProjectCapacity, nil
	}

	expiresAt := now.Add(ttl)
	result, err := replayLeaseExecContext(ctx, tx, `INSERT INTO replay_session_leases (session_id, owner_token, project_id, state, generation, execution_slot, execution_lease_owner, expires_at, updated_at)
		VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET
		owner_token=excluded.owner_token,
		project_id=excluded.project_id,
		state=excluded.state,
		generation=replay_session_leases.generation + 1,
		execution_slot=excluded.execution_slot,
		execution_lease_owner=excluded.execution_lease_owner,
		expires_at=excluded.expires_at,
		updated_at=excluded.updated_at
		WHERE replay_session_leases.expires_at <= ?
		AND replay_session_leases.generation > 0
		AND replay_session_leases.generation < ?`,
		sessionID, ownerToken, projectID, replaySessionStateActive, executionSlot, executionLeaseOwner, expiresAt, now, now, int64(math.MaxInt64))
	if err != nil {
		return "", fmt.Errorf("acquire replay session lease: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return "", fmt.Errorf("read replay session lease acquisition result: %w", err)
	}
	if affected != 1 {
		// The allocator lock should make an ordinary ownership race impossible.
		// Treat an exhausted/corrupt generation as an operational error instead
		// of weakening the fence.
		return "", fmt.Errorf("replay session lease %q could not advance its fencing generation", sessionID)
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit replay session lease: %w", err)
	}
	s.clearSweptSessionTombstone(sessionID)
	return ReplaySessionLeaseAcquired, nil
}

// RenewReplaySessionLease extends only an unexpired lease still owned by the
// exact project/token pair. Returning false means the caller has lost the
// fence and must stop the active replay.
func (s *SQLiteStore) RenewReplaySessionLease(ctx context.Context, sessionID, ownerToken, projectID string, ttl time.Duration) (bool, error) {
	sessionID, ownerToken, projectID, err := validateReplaySessionLeaseIdentity(sessionID, ownerToken, projectID, ttl)
	if err != nil {
		return false, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.beginReplaySessionLeaseTransaction(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return false, fmt.Errorf("read replay session lease database clock: %w", err)
	}
	result, err := replayLeaseExecContext(ctx, tx, `UPDATE replay_session_leases
		SET expires_at = ?, updated_at = ?
		WHERE session_id = ? AND owner_token = ? AND project_id = ?
		AND state = ? AND expires_at > ?`, now.Add(ttl), now, sessionID, ownerToken, projectID, replaySessionStateActive, now)
	if err != nil {
		return false, fmt.Errorf("renew replay session lease: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read replay session lease renewal result: %w", err)
	}
	if affected != 1 {
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit replay session lease renewal: %w", err)
	}
	return true, nil
}

// RetainReplaySessionLease atomically removes an active lease from capacity
// while preserving the globally addressable session id as a tombstone for the
// manager's terminal-retention window.
func (s *SQLiteStore) RetainReplaySessionLease(ctx context.Context, sessionID, ownerToken, projectID string, ttl time.Duration) (bool, error) {
	sessionID, ownerToken, projectID, err := validateReplaySessionLeaseIdentity(sessionID, ownerToken, projectID, ttl)
	if err != nil {
		return false, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.beginReplaySessionLeaseTransaction(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return false, fmt.Errorf("read replay session lease database clock: %w", err)
	}
	result, err := replayLeaseExecContext(ctx, tx, `UPDATE replay_session_leases
		SET state = ?, expires_at = ?, updated_at = ?
		WHERE session_id = ? AND owner_token = ? AND project_id = ?
		AND state = ? AND expires_at > ?`, replaySessionStateRetained, now.Add(ttl), now,
		sessionID, ownerToken, projectID, replaySessionStateActive, now)
	if err != nil {
		return false, fmt.Errorf("retain replay session lease: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read replay session retention result: %w", err)
	}
	if affected != 1 {
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit replay session retention: %w", err)
	}
	return true, nil
}

// ReleaseReplaySessionLease deletes only an active lease still owned by the
// exact project/token pair. Owner fencing makes deletion safe: a delayed release
// from an old owner cannot affect a successor.
func (s *SQLiteStore) ReleaseReplaySessionLease(ctx context.Context, sessionID, ownerToken, projectID string) (bool, error) {
	return s.deleteReplaySessionLease(ctx, sessionID, ownerToken, projectID, replaySessionStateActive)
}

// ReleaseRetainedReplaySessionLease removes an owner-fenced retained-ID
// tombstone when the corresponding terminal session is pruned.
func (s *SQLiteStore) ReleaseRetainedReplaySessionLease(ctx context.Context, sessionID, ownerToken, projectID string) (bool, error) {
	return s.deleteReplaySessionLease(ctx, sessionID, ownerToken, projectID, replaySessionStateRetained)
}

func (s *SQLiteStore) deleteReplaySessionLease(ctx context.Context, sessionID, ownerToken, projectID, state string) (bool, error) {
	sessionID, ownerToken, projectID, err := validateReplaySessionLeaseIdentity(sessionID, ownerToken, projectID, time.Second)
	if err != nil {
		return false, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.beginReplaySessionLeaseTransaction(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	result, err := replayLeaseExecContext(ctx, tx, `DELETE FROM replay_session_leases
		WHERE session_id = ? AND owner_token = ? AND project_id = ? AND state = ?`,
		sessionID, ownerToken, projectID, state)
	if err != nil {
		return false, fmt.Errorf("release replay session lease: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read replay session lease release result: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit replay session lease release: %w", err)
	}
	return affected == 1, nil
}

// ReplaySessionLeaseRoutingInfo describes a durable session lease row for
// owner routing, project scope resolution, and dead-worker host detection.
type ReplaySessionLeaseRoutingInfo struct {
	SessionID           string
	ProjectID           string
	State               string
	ExecutionSlot       int
	ExecutionLeaseOwner string
	ExpiresAt           time.Time
	Expired             bool
	Exists              bool
}

// LookupReplaySessionLeaseContext returns the durable routing and project
// metadata for sessionID evaluated against the database clock.
func (s *SQLiteStore) LookupReplaySessionLeaseContext(ctx context.Context, sessionID string) (ReplaySessionLeaseRoutingInfo, error) {
	sessionID = strings.TrimSpace(sessionID)
	if s == nil || s.db == nil || sessionID == "" {
		return ReplaySessionLeaseRoutingInfo{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ReplaySessionLeaseRoutingInfo{}, err
	}
	defer tx.Rollback()

	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return ReplaySessionLeaseRoutingInfo{}, fmt.Errorf("read replay session lease database clock: %w", err)
	}
	var info ReplaySessionLeaseRoutingInfo
	err = replayLeaseQueryRowContext(ctx, tx, `SELECT session_id, project_id, state, execution_slot, execution_lease_owner, expires_at
		FROM replay_session_leases WHERE session_id = ?`, sessionID).
		Scan(&info.SessionID, &info.ProjectID, &info.State, &info.ExecutionSlot, &info.ExecutionLeaseOwner, &info.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ReplaySessionLeaseRoutingInfo{}, nil
	}
	if err != nil {
		return ReplaySessionLeaseRoutingInfo{}, fmt.Errorf("lookup replay session lease: %w", err)
	}
	info.ProjectID = normalizeProjectID(info.ProjectID)
	info.ExecutionLeaseOwner = strings.TrimSpace(info.ExecutionLeaseOwner)
	info.ExpiresAt = info.ExpiresAt.UTC()
	info.Expired = !info.ExpiresAt.After(now)
	info.Exists = true
	return info, nil
}

const sweptReplaySessionTombstoneTTL = 2 * time.Hour
const maxSweptReplaySessionTombstones = 4096

// SweptReplaySessionTombstone identifies an active worker-slot session row
// removed because its owning controller slot lease expired or rotated.
type SweptReplaySessionTombstone struct {
	SessionID     string
	ProjectID     string
	ExecutionSlot int
	ExpiresAt     time.Time
}

// SweepDeadSlotReplaySessionLeasesContext removes active worker-slot session
// leases whose owning worker slot lease has expired or rotated to a new holder,
// freeing their IDs and global/project caps while leaving live worker sessions
// and retained artifact tombstones untouched.
func (s *SQLiteStore) SweepDeadSlotReplaySessionLeasesContext(ctx context.Context) (int64, error) {
	swept, err := s.SweepDeadSlotReplaySessionLeasesDetailedContext(ctx)
	if err != nil {
		return 0, err
	}
	return int64(len(swept)), nil
}

// SweepDeadSlotReplaySessionLeasesDetailedContext removes active worker-slot
// session leases whose owning worker slot lease has expired or rotated,
// returning the swept session metadata so callers can retain short-lived 410
// host-lost tombstones.
func (s *SQLiteStore) SweepDeadSlotReplaySessionLeasesDetailedContext(ctx context.Context) ([]SweptReplaySessionTombstone, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if s.db.dialect != storeDialectPostgres {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.beginReplaySessionLeaseTransaction(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return nil, fmt.Errorf("read replay session sweep clock: %w", err)
	}
	rows, err := tx.QueryContext(ctx, `DELETE FROM replay_session_leases
		WHERE state = ? AND (execution_slot >= 1 OR execution_lease_owner <> '')
		  AND NOT EXISTS (
			SELECT 1 FROM scheduler_leases sl
			WHERE sl.name = (CASE WHEN replay_session_leases.execution_slot = 0 THEN 'controller-execution-leader' ELSE ('controller-execution-slot-' || replay_session_leases.execution_slot::text) END)
			  AND sl.expires_at > ?
			  AND (replay_session_leases.execution_lease_owner = '' OR `+sqlLeaseOwnerProcessKey("sl.owner_id")+` = `+sqlLeaseOwnerProcessKey("replay_session_leases.execution_lease_owner")+`)
		  )
		RETURNING session_id, project_id, execution_slot`, replaySessionStateActive, now)
	if err != nil {
		return nil, fmt.Errorf("sweep dead worker replay session leases: %w", err)
	}
	var swept []SweptReplaySessionTombstone
	for rows.Next() {
		var item SweptReplaySessionTombstone
		if scanErr := rows.Scan(&item.SessionID, &item.ProjectID, &item.ExecutionSlot); scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan swept replay session tombstone: %w", scanErr)
		}
		item.SessionID = strings.TrimSpace(item.SessionID)
		item.ProjectID = normalizeProjectID(item.ProjectID)
		item.ExpiresAt = time.Now().UTC().Add(sweptReplaySessionTombstoneTTL)
		swept = append(swept, item)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return nil, fmt.Errorf("close swept replay session rows: %w", closeErr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate swept replay session rows: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit dead worker replay session sweep: %w", err)
	}
	s.recordSweptSessionTombstones(swept)
	return swept, nil
}

func (s *SQLiteStore) recordSweptSessionTombstones(tombstones []SweptReplaySessionTombstone) {
	if s == nil || len(tombstones) == 0 {
		return
	}
	now := time.Now().UTC()
	s.sweptSessionTombstonesMu.Lock()
	defer s.sweptSessionTombstonesMu.Unlock()
	if s.sweptSessionTombstones == nil {
		s.sweptSessionTombstones = make(map[string]SweptReplaySessionTombstone, len(tombstones))
	}
	for id, existing := range s.sweptSessionTombstones {
		if !existing.ExpiresAt.After(now) {
			delete(s.sweptSessionTombstones, id)
		}
	}
	for _, tomb := range tombstones {
		if tomb.SessionID == "" {
			continue
		}
		if len(s.sweptSessionTombstones) >= maxSweptReplaySessionTombstones {
			for evictID := range s.sweptSessionTombstones {
				delete(s.sweptSessionTombstones, evictID)
				break
			}
		}
		s.sweptSessionTombstones[tomb.SessionID] = tomb
	}
}

func (s *SQLiteStore) clearSweptSessionTombstone(sessionID string) {
	if s == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	s.sweptSessionTombstonesMu.Lock()
	delete(s.sweptSessionTombstones, sessionID)
	s.sweptSessionTombstonesMu.Unlock()
}

// LookupSweptReplaySessionTombstone reports whether sessionID was recently
// removed by dead-slot sweep so callers can continue returning 410 Gone
// without keeping active session capacity locked.
func (s *SQLiteStore) LookupSweptReplaySessionTombstone(sessionID string) (SweptReplaySessionTombstone, bool) {
	if s == nil {
		return SweptReplaySessionTombstone{}, false
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return SweptReplaySessionTombstone{}, false
	}
	now := time.Now().UTC()
	s.sweptSessionTombstonesMu.Lock()
	defer s.sweptSessionTombstonesMu.Unlock()
	if s.sweptSessionTombstones == nil {
		return SweptReplaySessionTombstone{}, false
	}
	tomb, ok := s.sweptSessionTombstones[sessionID]
	if !ok {
		return SweptReplaySessionTombstone{}, false
	}
	if !tomb.ExpiresAt.After(now) {
		delete(s.sweptSessionTombstones, sessionID)
		return SweptReplaySessionTombstone{}, false
	}
	return tomb, true
}

func validateReplaySessionLeaseIdentity(sessionID, ownerToken, projectID string, ttl time.Duration) (string, string, string, error) {
	sessionID = strings.TrimSpace(sessionID)
	ownerToken = strings.TrimSpace(ownerToken)
	projectID = normalizeProjectID(strings.TrimSpace(projectID))
	if sessionID == "" || ownerToken == "" {
		return "", "", "", errors.New("replay session id and owner token are required")
	}
	if ttl <= 0 {
		return "", "", "", errors.New("replay session lease ttl must be positive")
	}
	return sessionID, ownerToken, projectID, nil
}

func (s *SQLiteStore) beginReplaySessionLeaseTransaction(ctx context.Context) (*storeTx, error) {
	return s.db.BeginTx(ctx, nil)
}

func replayLeaseExecContext(ctx context.Context, tx *storeTx, query string, args ...any) (sql.Result, error) {
	return tx.ExecContext(ctx, query, args...)
}

func replayLeaseQueryRowContext(ctx context.Context, tx *storeTx, query string, args ...any) *sql.Row {
	return tx.QueryRowContext(ctx, query, args...)
}

func preciseDatabaseTimeContext(ctx context.Context, tx *storeTx, dialect storeDialect) (time.Time, error) {
	if dialect == storeDialectPostgres {
		var now time.Time
		if err := replayLeaseQueryRowContext(ctx, tx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
			return time.Time{}, err
		}
		return now.UTC(), nil
	}
	var raw string
	if err := replayLeaseQueryRowContext(ctx, tx, `SELECT strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`).Scan(&raw); err != nil {
		return time.Time{}, err
	}
	now, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse SQLite clock %q: %w", raw, err)
	}
	return now.UTC(), nil
}
