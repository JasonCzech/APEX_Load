package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

type EntraLoginAttempt struct {
	StateHash, BrowserHash, Nonce, Verifier, ReturnTo string
	Generation, Sequence                              int64
	ExpiresAt                                         time.Time
}

type EntraObservation struct {
	Kind                string
	ExternalIDs         []string
	Available           bool
	IssuedAt, ExpiresAt time.Time
	Sequence            int64
}

type EntraLogin struct {
	Directory                                                EntraDirectory
	UserID, Subject, ObjectID, UPN, Email, Name, SessionHash string
	AllowJIT, Bootstrap, GroupUnavailable                    bool
	Observations                                             []EntraObservation
	Now, ExpiresAt                                           time.Time
}

type EntraSessionResult struct {
	User      *User
	ExpiresAt time.Time
	Status    string
}

func (s *SQLiteStore) SaveEntraLoginAttempt(ctx context.Context, attempt EntraLoginAttempt) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var sequence int64
	err = tx.QueryRowContext(ctx, `UPDATE entra_auth_runtime SET observation_sequence = observation_sequence + 1
		WHERE id = ? AND generation = ? AND security_config <> '' RETURNING observation_sequence`,
		entraRuntimeID, attempt.Generation).Scan(&sequence)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO entra_login_attempts
		(state_hash, browser_hash, nonce, verifier, return_to, generation, observation_sequence, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, attempt.StateHash, attempt.BrowserHash, attempt.Nonce, attempt.Verifier,
		attempt.ReturnTo, attempt.Generation, sequence, attempt.ExpiresAt); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) ConsumeEntraLoginAttempt(ctx context.Context, stateHash, browserHash string, generation int64, now time.Time) (EntraLoginAttempt, error) {
	out := EntraLoginAttempt{Generation: generation}
	err := s.db.QueryRowContext(ctx, `DELETE FROM entra_login_attempts
		WHERE state_hash = ? AND browser_hash = ? AND generation = ? AND expires_at > ?
		RETURNING nonce, verifier, return_to, observation_sequence, expires_at`, stateHash, browserHash, generation, now).
		Scan(&out.Nonce, &out.Verifier, &out.ReturnTo, &out.Sequence, &out.ExpiresAt)
	return out, err
}

func (s *SQLiteStore) CompleteEntraLogin(ctx context.Context, in EntraLogin) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := s.lockEntraAuthMutation(ctx, tx, in.Directory.Generation); err != nil {
		return "", err
	}
	// Authentication and Graph I/O can precede a database lock wait. Preserve
	// the verified login times, but check admission using the clock after locking.
	now, err := preciseDatabaseTimeContext(ctx, tx, tx.dialect)
	if err != nil {
		return "", err
	}
	d := in.Directory
	var blocked int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM entra_offboarded_identities WHERE cloud = ? AND tenant_id = ? AND object_id = ?`,
		d.Cloud, d.TenantID, in.ObjectID).Scan(&blocked)
	if err == nil {
		return finishEntraLogin(ctx, tx, in, "disabled", "", false)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	var userID, provider, cloud, tenantID, objectID string
	var epoch int
	var active any
	err = tx.QueryRowContext(ctx, `SELECT id, identity_provider, entra_cloud, entra_tenant_id, entra_object_id, active, session_epoch
		FROM users WHERE subject = ?`, in.Subject).Scan(&userID, &provider, &cloud, &tenantID, &objectID, &active, &epoch)
	created := errors.Is(err, sql.ErrNoRows)
	if err != nil && !created {
		return "", err
	}
	if !created && (provider != "entra" || cloud != d.Cloud || tenantID != d.TenantID || objectID != in.ObjectID) {
		return finishEntraLogin(ctx, tx, in, "disabled", userID, false)
	}
	if created && !now.Before(in.ExpiresAt) {
		return finishEntraLogin(ctx, tx, in, "expired", "", false)
	}
	bootstrap := false
	if created && in.Bootstrap {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
			return "", err
		}
		bootstrap = count == 0
	}
	if created && !bootstrap {
		if !in.AllowJIT {
			return finishEntraLogin(ctx, tx, in, "not_onboarded", "", false)
		}
		match, err := matchingEntraGrant(ctx, tx, in, now)
		if err != nil {
			return "", err
		}
		if !match {
			return finishEntraLogin(ctx, tx, in, entraNoGrantStatus(in, "not_onboarded"), "", false)
		}
	}
	if created {
		// A new identity must remain unpublished if recording directory evidence
		// takes long enough for access to expire. Keep the denial audit separate.
		if _, err := tx.ExecContext(ctx, `SAVEPOINT entra_login_enrollment`); err != nil {
			return "", err
		}
		userID = in.UserID
		reason := "jit"
		if bootstrap {
			reason = "bootstrap"
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO users (id, subject, email, display_name, active, created_at, updated_at, last_seen_at,
			identity_provider, entra_cloud, entra_tenant_id, entra_object_id, user_principal_name, provisioned_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'entra', ?, ?, ?, ?, ?)`, userID, in.Subject, in.Email, in.Name,
			s.boolValue(true), in.Now, in.Now, in.Now, d.Cloud, d.TenantID, in.ObjectID, in.UPN, reason)
		if err != nil {
			return "", err
		}
		if bootstrap {
			_, err = tx.ExecContext(ctx, `INSERT INTO user_role_bindings (id, user_id, scope_type, scope_id, role, created_at, updated_at)
				VALUES (?, ?, 'global', '', 'system_admin', ?, ?)`, uuid.NewString(), userID, in.Now, in.Now)
			if err != nil {
				return "", err
			}
			if err := saveEntraAudit(contextAuthMutationTx{ctx: ctx, storeTransaction: tx}, entraLoginAudit(in, userID, "auth.bootstrap.admin_granted", "success", "")); err != nil {
				return "", err
			}
		}
	}
	if err := replaceEntraObservations(ctx, tx, d, userID, in.Observations, in.Now); err != nil {
		return "", err
	}
	if err := markEntraGraphRefreshedAtLogin(ctx, tx, d, userID, in.Observations, in.Now); err != nil {
		return "", err
	}
	if !created && !sqlBool(active) {
		return finishEntraLogin(ctx, tx, in, "disabled", userID, false)
	}
	now, err = preciseDatabaseTimeContext(ctx, tx, tx.dialect)
	if err != nil {
		return "", err
	}
	if !now.Before(in.ExpiresAt) {
		return denyEntraLoginAfterObservations(ctx, tx, in, "expired", userID, created)
	}
	grants, err := readEntraBindings(ctx, tx, d, userID, now)
	if err != nil {
		return "", err
	}
	if len(grants) == 0 {
		reason := "no_effective_access"
		if created {
			reason = "not_onboarded"
		}
		return denyEntraLoginAfterObservations(ctx, tx, in, entraNoGrantStatus(in, reason), userID, created)
	}
	if !created {
		// An absent optional claim keeps the stored value. A stored "<nil>" is the
		// placeholder an earlier release wrote for absent claims; treat it as empty.
		_, err = tx.ExecContext(ctx, `UPDATE users SET
			display_name = COALESCE(NULLIF(?, ''), NULLIF(display_name, '`+entraProfilePlaceholder+`'), ''),
			email = COALESCE(NULLIF(?, ''), NULLIF(email, '`+entraProfilePlaceholder+`'), ''),
			user_principal_name = COALESCE(NULLIF(?, ''), NULLIF(user_principal_name, '`+entraProfilePlaceholder+`'), ''),
			last_seen_at = ?, updated_at = ? WHERE id = ?`,
			in.Name, in.Email, in.UPN, in.Now, in.Now, userID)
		if err != nil {
			return "", err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO entra_sessions (token_hash, user_id, session_epoch, generation, issued_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?)`, in.SessionHash, userID, epoch, d.Generation, in.Now, in.ExpiresAt); err != nil {
		return "", err
	}
	return finishEntraLogin(ctx, tx, in, "active", userID, created && !bootstrap)
}

func denyEntraLoginAfterObservations(ctx context.Context, tx *storeTx, in EntraLogin, status, userID string, created bool) (string, error) {
	if created {
		if _, err := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT entra_login_enrollment`); err != nil {
			return "", err
		}
		userID = ""
	}
	return finishEntraLogin(ctx, tx, in, status, userID, false)
}

func matchingEntraGrant(ctx context.Context, tx *storeTx, in EntraLogin, now time.Time) (bool, error) {
	for _, observation := range in.Observations {
		if !observation.Available || len(observation.ExternalIDs) == 0 || !now.Before(observation.ExpiresAt) {
			continue
		}
		source, client := "group", ""
		if observation.Kind == "token_app_role" {
			source, client = "app_role", in.Directory.ClientID
		} else if observation.Kind != in.Directory.groupKind() {
			continue
		}
		matched := false
		err := forEachIDBatch(observation.ExternalIDs, func(_ []string, ids []any, placeholders string) error {
			if matched {
				return nil
			}
			args := append([]any{in.Directory.Cloud, in.Directory.TenantID, source, client}, ids...)
			var found int
			err := tx.QueryRowContext(ctx, `SELECT 1 FROM directory_role_mappings m JOIN directory_role_mapping_grants g ON g.mapping_id = m.id
				WHERE m.cloud = ? AND m.tenant_id = ? AND m.source_type = ? AND m.client_id = ?
				  AND m.external_id IN (`+placeholders+`) LIMIT 1`, args...).Scan(&found)
			matched = err == nil
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		})
		if err != nil || matched {
			return matched, err
		}
	}
	return false, nil
}

func entraNoGrantStatus(in EntraLogin, fallback string) string {
	if in.GroupUnavailable {
		return "group_access_unavailable"
	}
	for _, observation := range in.Observations {
		if observation.Kind != "token_app_role" && !observation.Available {
			return "group_access_unavailable"
		}
	}
	return fallback
}

func replaceEntraObservations(ctx context.Context, tx *storeTx, d EntraDirectory, userID string, observations []EntraObservation, observedAt time.Time) error {
	if len(observations) == 0 {
		return nil
	}
	now, err := preciseDatabaseTimeContext(ctx, tx, tx.dialect)
	if err != nil {
		return err
	}
	hadAdmin, err := hasEntraAdministrator(contextAuthMutationTx{ctx: ctx, storeTransaction: tx}, d, now)
	if err != nil {
		return err
	}
	for _, observation := range observations {
		if err := replaceEntraObservation(ctx, tx, d, userID, observation, observedAt); err != nil {
			return err
		}
	}
	hasAdmin, err := hasEntraAdministrator(contextAuthMutationTx{ctx: ctx, storeTransaction: tx}, d, now)
	if err != nil {
		return err
	}
	return recordEntraAdminAvailability(ctx, tx, hadAdmin, hasAdmin, now)
}

func replaceEntraObservation(ctx context.Context, tx *storeTx, d EntraDirectory, userID string, observed EntraObservation, now time.Time) error {
	availability := "unavailable"
	if observed.Available {
		availability = "complete"
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO user_directory_observations
		(user_id, kind, generation, observation_sequence, issued_at, observed_at, expires_at, availability)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(user_id, kind) DO UPDATE SET
		generation = excluded.generation, observation_sequence = excluded.observation_sequence, issued_at = excluded.issued_at,
		observed_at = excluded.observed_at, expires_at = excluded.expires_at, availability = excluded.availability
		WHERE user_directory_observations.generation < excluded.generation
		   OR (user_directory_observations.generation = excluded.generation AND
			((excluded.kind = 'graph_group' AND user_directory_observations.observation_sequence < excluded.observation_sequence)
			 OR (excluded.kind <> 'graph_group' AND (user_directory_observations.issued_at < excluded.issued_at OR
			     (user_directory_observations.issued_at = excluded.issued_at AND
			      user_directory_observations.observation_sequence < excluded.observation_sequence)))))`,
		userID, observed.Kind, d.Generation, observed.Sequence, observed.IssuedAt, now, observed.ExpiresAt, availability)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 0 {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_directory_memberships WHERE user_id = ? AND kind = ?`, userID, observed.Kind); err != nil {
		return err
	}
	if !observed.Available {
		return nil
	}
	for _, id := range observed.ExternalIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_directory_memberships (user_id, kind, external_id) VALUES (?, ?, ?)
			ON CONFLICT(user_id, kind, external_id) DO NOTHING`, userID, observed.Kind, id); err != nil {
			return err
		}
	}
	return nil
}

func finishEntraLogin(ctx context.Context, tx *storeTx, in EntraLogin, status, userID string, jit bool) (string, error) {
	action, outcome := "auth.oidc.login_rejected", "failure"
	if status == "active" {
		action, outcome = "auth.oidc.login", "success"
	}
	if jit {
		if err := saveEntraAudit(contextAuthMutationTx{ctx: ctx, storeTransaction: tx}, entraLoginAudit(in, userID, "auth.user.jit_provisioned", "success", "")); err != nil {
			return "", err
		}
	}
	if err := saveEntraAudit(contextAuthMutationTx{ctx: ctx, storeTransaction: tx}, entraLoginAudit(in, userID, action, outcome, status)); err != nil {
		return "", err
	}
	return status, tx.Commit()
}

func entraLoginAudit(in EntraLogin, id, action, outcome, reason string) *AuditEvent {
	return &AuditEvent{ID: uuid.NewString(), Action: action, ActorType: "user", ActorSubject: in.Subject,
		ResourceType: "user", ResourceID: id, Status: outcome, CreatedAt: in.Now, Details: map[string]any{"reason": reason}}
}

func (s *SQLiteStore) ResolveEntraSession(ctx context.Context, d EntraDirectory, hash string, now time.Time) (EntraSessionResult, error) {
	tx, err := s.db.BeginTx(ctx, s.entraReadSnapshotOptions())
	if err != nil {
		return EntraSessionResult{}, err
	}
	defer tx.Rollback()
	var target userScanTarget
	var sessionEpoch int
	var expires time.Time
	var generation, current int64
	err = tx.QueryRowContext(ctx, `SELECT u.id, u.subject, COALESCE(u.email, ''), COALESCE(u.display_name, ''), u.active,
		u.created_at, u.updated_at, u.last_seen_at, u.disabled_at, u.session_epoch,
		u.identity_provider, u.entra_cloud, u.entra_tenant_id, u.entra_object_id, u.user_principal_name, u.provisioned_by,
		s.session_epoch, s.generation, s.expires_at, r.generation
		FROM entra_sessions s JOIN users u ON u.id = s.user_id
		JOIN entra_auth_runtime r ON r.id = 'current' AND r.security_config <> ''
		WHERE s.token_hash = ? AND u.identity_provider = 'entra' AND u.entra_cloud = ? AND u.entra_tenant_id = ?`,
		hash, d.Cloud, d.TenantID).Scan(append(target.dest(), &sessionEpoch, &generation, &expires, &current)...)
	if errors.Is(err, sql.ErrNoRows) {
		return EntraSessionResult{Status: "revoked"}, nil
	}
	if err != nil {
		return EntraSessionResult{}, err
	}
	result := EntraSessionResult{ExpiresAt: expires}
	user := target.result()
	switch {
	case !now.Before(expires):
		result.Status = "expired"
	case !user.Active:
		result.Status = "disabled"
	case current != generation || generation != d.Generation || sessionEpoch != user.SessionEpoch:
		result.Status = "revoked"
	default:
		grants, err := readEntraBindings(ctx, tx, d, user.ID, now)
		if err != nil {
			return EntraSessionResult{}, err
		}
		if len(grants) == 0 {
			result.Status = "no_effective_access"
		} else {
			user.Bindings, result.User, result.Status = grants, user, "active"
		}
	}
	return result, nil
}

func (s *SQLiteStore) RevokeEntraSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM entra_sessions WHERE token_hash = ?`, tokenHash)
	return err
}

func (s *SQLiteStore) PruneEntraAuth(ctx context.Context, now time.Time) error {
	const batch = 1000
	if _, err := s.db.ExecContext(ctx, `DELETE FROM entra_login_attempts WHERE state_hash IN
		(SELECT state_hash FROM entra_login_attempts WHERE expires_at <= ? LIMIT ?)`, now, batch); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM entra_sessions WHERE token_hash IN
		(SELECT token_hash FROM entra_sessions WHERE expires_at <= ? LIMIT ?)`, now, batch); err != nil {
		return err
	}
	// Graph refresh bookkeeping is keyed by auth generation, and every generation
	// bump strands the previous generation's rows. Prune them so the table stays
	// bounded by the current generation's signed-in users; offboarding deletes
	// from it by user_id while holding the auth fence.
	const currentGeneration = `(SELECT generation FROM entra_auth_runtime WHERE id = '` + entraRuntimeID + `')`
	if _, err := s.db.ExecContext(ctx, `DELETE FROM entra_graph_refreshes WHERE (generation, user_id) IN
		(SELECT generation, user_id FROM entra_graph_refreshes WHERE generation < `+currentGeneration+` LIMIT ?)`, batch); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM entra_graph_sync_requests WHERE generation < `+currentGeneration)
	return err
}

// entraGraphNeverAttempted is the attempted_at recorded for a refresh row that
// a sign-in created: the leader has not attempted this user, so any open manual
// sync still counts them as pending.
var entraGraphNeverAttempted = time.Unix(0, 0).UTC()

// markEntraGraphRefreshedAtLogin records a successful sign-in Graph refresh in
// the refresh bookkeeping:
//   - it clears a previous scheduled failure, so diagnostics stop counting the
//     user as failed;
//   - it raises observation_sequence to the sign-in's, so an older scheduled
//     attempt still in flight cannot publish a stale error over it;
//   - it makes the user due now (next_attempt_at), so a manual sync is not
//     held back by a permanent-error backoff the sign-in has cleared.
//
// attempted_at is never advanced here (a new row gets entraGraphNeverAttempted):
// manual-sync completion stays defined by the leader's own refresh attempts.
func markEntraGraphRefreshedAtLogin(ctx context.Context, tx *storeTx, d EntraDirectory, userID string, observations []EntraObservation, now time.Time) error {
	for _, observation := range observations {
		if observation.Kind != "graph_group" || !observation.Available || observation.Sequence == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO entra_graph_refreshes (generation, user_id, observation_sequence, attempted_at, next_attempt_at, error_code)
			VALUES (?, ?, ?, ?, ?, '') ON CONFLICT(generation, user_id) DO UPDATE SET observation_sequence = excluded.observation_sequence,
			next_attempt_at = excluded.next_attempt_at, error_code = ''
			WHERE entra_graph_refreshes.observation_sequence < excluded.observation_sequence`,
			d.Generation, userID, observation.Sequence, entraGraphNeverAttempted, now); err != nil {
			return err
		}
	}
	return nil
}
