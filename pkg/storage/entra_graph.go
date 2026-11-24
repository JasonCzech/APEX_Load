package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type EntraGraphUser struct {
	ID, ObjectID string
}

type EntraGraphStatus struct {
	RequestID             string     `json:"request_id,omitempty"`
	RequestedAt           *time.Time `json:"requested_at,omitempty"`
	CompletedAt           *time.Time `json:"completed_at,omitempty"`
	LastSuccessfulRefresh *time.Time `json:"last_successful_refresh,omitempty"`
	Pending               int        `json:"pending"`
	Stale                 int        `json:"stale"`
	Covered               int        `json:"covered"`
	Failed                int        `json:"failed"`
	PermissionFailures    int        `json:"permission_failures"`
}

func (s *SQLiteStore) EntraGraphFresh(ctx context.Context, d EntraDirectory, objectID string, now time.Time) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM users u JOIN user_directory_observations o ON o.user_id = u.id
		WHERE u.identity_provider = 'entra' AND u.entra_cloud = ? AND u.entra_tenant_id = ? AND u.entra_object_id = ?
		  AND o.kind = 'graph_group' AND o.generation = ? AND o.availability = 'complete' AND o.expires_at > ?`,
		d.Cloud, d.TenantID, objectID, d.Generation, now).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *SQLiteStore) NextEntraGraphSequence(ctx context.Context, generation int64) (int64, error) {
	var sequence int64
	err := s.db.QueryRowContext(ctx, `UPDATE entra_auth_runtime SET observation_sequence = observation_sequence + 1
		WHERE id = 'current' AND generation = ? AND security_config <> '' RETURNING observation_sequence`, generation).Scan(&sequence)
	return sequence, err
}

const entraGraphEligible = ` FROM users u
	LEFT JOIN user_directory_observations o ON o.user_id = u.id AND o.generation = ? AND o.kind = 'graph_group'
	LEFT JOIN entra_graph_refreshes r ON r.user_id = u.id AND r.generation = ?
	LEFT JOIN entra_graph_sync_requests q ON q.generation = ?
	WHERE u.active = TRUE AND u.identity_provider = 'entra' AND u.entra_cloud = ? AND u.entra_tenant_id = ?
	AND EXISTS (SELECT 1 FROM entra_sessions s WHERE s.user_id = u.id AND s.generation = ?
		AND s.expires_at > ? AND s.session_epoch = u.session_epoch)`

// Temporary failures remain pending for the manual request while Retry-After
// is in effect. A completed attempt with a configuration or permission error
// remains visible in diagnostics and an operator can request a new sync.
const entraGraphPendingUser = `(q.requested_at IS NOT NULL AND q.completed_at IS NULL
	AND (r.attempted_at IS NULL OR r.attempted_at < q.requested_at
		OR r.error_code IN ('throttled', 'unavailable', 'invalid_response')))`

func entraGraphEligibleQuery(d EntraDirectory, now time.Time) (string, []any) {
	return entraGraphEligible, []any{d.Generation, d.Generation, d.Generation, d.Cloud, d.TenantID, d.Generation, now}
}

func (s *SQLiteStore) ListEntraGraphWork(ctx context.Context, d EntraDirectory, now time.Time, interval time.Duration, limit int) ([]EntraGraphUser, error) {
	base, args := entraGraphEligibleQuery(d, now)
	// A permanent error backs a user off for longer, but an operator's manual
	// sync requested after that attempt (e.g. after granting admin consent)
	// retries it immediately instead of waiting out the backoff.
	query := `SELECT u.id, u.entra_object_id` + base + ` AND (r.next_attempt_at IS NULL OR r.next_attempt_at <= ?
			OR (q.requested_at IS NOT NULL AND q.completed_at IS NULL AND r.attempted_at < q.requested_at
				AND r.error_code IN ('permission_denied', 'credential_unavailable', 'invalid_object_id')))
		AND (` + entraGraphPendingUser + `
		OR (? = 1 AND (o.observed_at IS NULL OR o.observed_at <= ?)))
		ORDER BY COALESCE(r.attempted_at, u.created_at), u.id LIMIT ?`
	scheduled := 0
	if interval > 0 {
		scheduled = 1
	}
	rows, err := s.db.QueryContext(ctx, query, append(args, now, scheduled, now.Add(-interval), limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EntraGraphUser
	for rows.Next() {
		var user EntraGraphUser
		if err := rows.Scan(&user.ID, &user.ObjectID); err != nil {
			return nil, err
		}
		out = append(out, user)
	}
	return out, rows.Err()
}

type EntraGraphRefresh struct {
	Directory               EntraDirectory
	User                    EntraGraphUser
	Observation             EntraObservation
	Now, RetryAt            time.Time
	ErrorCode               string
	LeaseName, LeaseOwnerID string
	LeaseGeneration         uint64
}

func checkEntraGraphLease(ctx context.Context, tx *storeTx, lease, owner string, term uint64) error {
	if lease == "" {
		return nil
	}
	held, err := schedulerLeaseTermHeldInTransactionContext(ctx, tx, tx.dialect, lease, owner, term)
	if err != nil {
		return err
	}
	if !held {
		return ErrEntraGenerationChanged
	}
	return nil
}

func (s *SQLiteStore) PublishEntraGraphRefresh(ctx context.Context, in EntraGraphRefresh) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkEntraGraphLease(ctx, tx, in.LeaseName, in.LeaseOwnerID, in.LeaseGeneration); err != nil {
		return err
	}
	if err := s.lockEntraAuthMutation(ctx, tx, in.Directory.Generation); err != nil {
		return err
	}
	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM users WHERE id = ? AND identity_provider = 'entra' AND entra_cloud = ? AND entra_tenant_id = ?
		AND entra_object_id = ? AND active = TRUE`, in.User.ID, in.Directory.Cloud, in.Directory.TenantID, in.User.ObjectID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if in.ErrorCode == "" {
		if err := replaceEntraObservations(ctx, tx, in.Directory, in.User.ID, []EntraObservation{in.Observation}, in.Now); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO entra_graph_refreshes (generation, user_id, observation_sequence, attempted_at, next_attempt_at, error_code)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(generation, user_id) DO UPDATE SET observation_sequence = excluded.observation_sequence,
		attempted_at = excluded.attempted_at, next_attempt_at = excluded.next_attempt_at, error_code = excluded.error_code
		WHERE entra_graph_refreshes.observation_sequence < excluded.observation_sequence`,
		in.Directory.Generation, in.User.ID, in.Observation.Sequence, in.Now, in.RetryAt, in.ErrorCode); err != nil {
		return err
	}
	// A sign-in that refreshed concurrently may hold a newer sequence, which
	// skips the upsert above. A successful scheduled read still counts as the
	// leader's attempt for manual-sync completion, so advance attempted_at
	// (forward only) without touching the newer row's other fields.
	if in.ErrorCode == "" {
		if _, err := tx.ExecContext(ctx, `UPDATE entra_graph_refreshes SET attempted_at = ?
			WHERE generation = ? AND user_id = ? AND attempted_at < ?`,
			in.Now, in.Directory.Generation, in.User.ID, in.Now); err != nil {
			return err
		}
	}
	// The lease lock prevents takeover but does not extend expiration while
	// this transaction waits for auth or observation rows.
	if err := checkEntraGraphLease(ctx, tx, in.LeaseName, in.LeaseOwnerID, in.LeaseGeneration); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) RequestEntraGraphSync(ctx context.Context, generation int64, id string, now time.Time) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := lockEntraGeneration(ctx, tx, generation); err != nil {
		return "", err
	}
	var result string
	err = tx.QueryRowContext(ctx, `INSERT INTO entra_graph_sync_requests (generation, request_id, requested_at)
		VALUES (?, ?, ?) ON CONFLICT(generation) DO UPDATE SET
		request_id = CASE WHEN entra_graph_sync_requests.completed_at IS NOT NULL THEN excluded.request_id ELSE entra_graph_sync_requests.request_id END,
		requested_at = excluded.requested_at,
		completed_at = NULL RETURNING request_id`, generation, id, now).Scan(&result)
	// A repeated request while one is still open keeps its request ID but moves
	// requested_at forward, so users attempted before this press (for example a
	// permission failure the operator has since fixed) are retried again.
	if err != nil {
		return "", err
	}
	return result, tx.Commit()
}

func (s *SQLiteStore) EntraGraphSyncStatus(ctx context.Context, d EntraDirectory, now time.Time) (EntraGraphStatus, error) {
	var out EntraGraphStatus
	var requested, completed, last sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT request_id, requested_at, completed_at FROM entra_graph_sync_requests WHERE generation = ?`,
		d.Generation).Scan(&out.RequestID, &requested, &completed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	if requested.Valid {
		out.RequestedAt = &requested.Time
	}
	if completed.Valid {
		out.CompletedAt = &completed.Time
	}
	base, args := entraGraphEligibleQuery(d, now)
	err = s.db.QueryRowContext(ctx, `SELECT
		COUNT(CASE WHEN `+entraGraphPendingUser+` THEN 1 END),
		COUNT(CASE WHEN o.expires_at IS NULL OR o.expires_at <= ? THEN 1 END),
		COUNT(CASE WHEN o.expires_at > ? THEN 1 END),
		COUNT(CASE WHEN r.error_code <> '' THEN 1 END),
		COUNT(CASE WHEN r.error_code = 'permission_denied' THEN 1 END)`+base, append([]any{now, now}, args...)...).
		Scan(&out.Pending, &out.Stale, &out.Covered, &out.Failed, &out.PermissionFailures)
	if err != nil {
		return out, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT o.observed_at`+base+` AND o.observed_at IS NOT NULL ORDER BY o.observed_at DESC LIMIT 1`, args...).Scan(&last)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if last.Valid {
		out.LastSuccessfulRefresh = &last.Time
	}
	return out, err
}

func (s *SQLiteStore) FinishEntraGraphSync(ctx context.Context, d EntraDirectory, now time.Time, leaseName, owner string, term uint64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkEntraGraphLease(ctx, tx, leaseName, owner, term); err != nil {
		return err
	}
	if err := lockEntraGeneration(ctx, tx, d.Generation); err != nil {
		return err
	}
	base, args := entraGraphEligibleQuery(d, now)
	if _, err := tx.ExecContext(ctx, `UPDATE entra_graph_sync_requests SET completed_at = ? WHERE generation = ? AND completed_at IS NULL
		AND NOT EXISTS (SELECT 1`+base+` AND `+entraGraphPendingUser+`)`, append([]any{now, d.Generation}, args...)...); err != nil {
		return err
	}
	if err := checkEntraGraphLease(ctx, tx, leaseName, owner, term); err != nil {
		return err
	}
	return tx.Commit()
}
