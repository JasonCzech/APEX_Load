package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

const entraRuntimeID = "current"

// EntraAuthority reads the same durable provider configuration that governs
// authentication writes. A zero generation means Entra has never been active.
func (s *SQLiteStore) EntraAuthority(ctx context.Context) (string, int64, error) {
	var auth string
	var generation int64
	err := s.db.QueryRowContext(ctx, `SELECT auth_json, generation FROM entra_auth_runtime WHERE id = ?`, entraRuntimeID).Scan(&auth, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	return auth, generation, err
}

func systemEntraAuth(raw string) (json.RawMessage, error) {
	var settings struct {
		Auth json.RawMessage `json:"auth"`
	}
	if raw == "" {
		return json.RawMessage("{}"), nil
	}
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return nil, err
	}
	if len(settings.Auth) == 0 || bytes.Equal(settings.Auth, []byte("null")) {
		return json.RawMessage("{}"), nil
	}
	return settings.Auth, nil
}

func entraSecurityConfig(auth json.RawMessage) (string, error) {
	var lookup map[string]json.RawMessage
	if err := json.Unmarshal(auth, &lookup); err != nil {
		return "", err
	}
	if string(lookup["mode"]) != `"oidc"` || string(lookup["provider"]) != `"entra"` {
		return "", nil
	}
	fields := []string{"entra_cloud", "entra_tenant_id", "client_id", "redirect_url", "session_max_age_seconds",
		"session_secret_env_var", "graph_enabled", "graph_sync_interval_seconds", "graph_credential_type", "graph_client_id", "graph_client_secret_env_var"}
	config := make(map[string]json.RawMessage, len(fields))
	for _, field := range fields {
		if value, ok := lookup[field]; ok {
			config[field] = value
		}
	}
	value, err := json.Marshal(config)
	return string(value), err
}

// syncEntraAuthority persists the Entra generation in the same transaction as
// the system settings CAS. Unrelated settings updates keep the generation.
func syncEntraAuthority(tx authMutationTx, raw string) error {
	auth, err := systemEntraAuth(raw)
	if err != nil {
		return err
	}
	security, err := entraSecurityConfig(auth)
	if err != nil {
		return err
	}
	if security == "" {
		_, err = tx.Exec(`UPDATE entra_auth_runtime SET auth_json = ?,
			generation = generation + CASE WHEN security_config <> '' THEN 1 ELSE 0 END,
			security_config = '' WHERE id = ? AND auth_json <> ?`,
			string(auth), entraRuntimeID, string(auth))
		return err
	}
	_, err = tx.Exec(`INSERT INTO entra_auth_runtime (id, generation, security_config, auth_json)
		VALUES (?, 1, ?, ?) ON CONFLICT(id) DO UPDATE SET
		generation = entra_auth_runtime.generation + CASE WHEN entra_auth_runtime.security_config <> excluded.security_config THEN 1 ELSE 0 END,
		auth_json = excluded.auth_json, security_config = excluded.security_config
		WHERE entra_auth_runtime.auth_json <> excluded.auth_json`, entraRuntimeID, security, string(auth))
	return err
}

var ErrEntraGenerationChanged = errors.New("Entra configuration changed")

// The initial INSERT serializes legacy writes with the first Entra activation,
// which would otherwise have no existing runtime row to lock.
func lockLegacyAuthGeneration(tx authMutationTx, generation int64) error {
	if _, err := tx.Exec(`INSERT INTO entra_auth_runtime (id) VALUES (?) ON CONFLICT(id) DO NOTHING`, entraRuntimeID); err != nil {
		return err
	}
	result, err := tx.Exec(`UPDATE entra_auth_runtime SET generation = generation
		WHERE id = ? AND generation = ? AND security_config = ''`, entraRuntimeID, generation)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrEntraGenerationChanged
	}
	return nil
}

func (s *SQLiteStore) lockLegacyScopedWrite(ctx context.Context, tx *storeTx, generation int64) error {
	if tx.dialect == storeDialectPostgres {
		if err := lockAuthMutationTablesContext(ctx, tx); err != nil {
			return err
		}
	}
	return lockLegacyAuthGeneration(contextAuthMutationTx{storeTransaction: tx, ctx: ctx}, generation)
}

func (s *SQLiteStore) withGovernedAuthMutation(ctx context.Context, generation *int64, fn func(authMutationTx) (bool, error)) (bool, error) {
	return s.withAuthMutationLockContext(ctx, func(tx authMutationTx) (bool, error) {
		if generation != nil {
			if err := lockLegacyAuthGeneration(tx, *generation); err != nil {
				return false, err
			}
		}
		return fn(tx)
	})
}

// lockEntraGeneration serializes a writer with provider changes. Callers take
// any applicable scope/auth locks before touching the runtime row.
func lockEntraGeneration(ctx context.Context, tx *storeTx, generation int64) error {
	result, err := tx.ExecContext(ctx, `UPDATE entra_auth_runtime SET generation = generation
		WHERE id = ? AND generation = ? AND security_config <> ''`, entraRuntimeID, generation)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrEntraGenerationChanged
	}
	return nil
}

// SeedEntraSettings atomically compares the complete settings document and
// records the one-time seed, optional administrator mapping, and audit.
func (s *SQLiteStore) SeedEntraSettings(ctx context.Context, expected, next string, mapping *DirectoryRoleMapping, event *AuditEvent) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	rawResult, err := casSystemSettingsTx(tx, expected, next, event.CreatedAt)
	if err != nil || !rawResult {
		return false, err
	}
	if err := syncEntraAuthority(tx, next); err != nil {
		return false, err
	}
	result, err := tx.Exec(`UPDATE entra_auth_runtime SET seeded_at = ? WHERE id = ? AND seeded_at IS NULL`, event.CreatedAt, entraRuntimeID)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil || count != 1 {
		return false, err
	}
	if mapping != nil {
		if err := insertDirectoryMapping(tx, mapping); err != nil {
			return false, err
		}
	}
	if err := saveEntraAudit(tx, event); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s *SQLiteStore) EntraSettingsSeeded(ctx context.Context) (bool, error) {
	var at sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT seeded_at FROM entra_auth_runtime WHERE id = ?`, entraRuntimeID).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return at.Valid, err
}

func casSystemSettingsTx(tx authMutationTx, expected, next string, at time.Time) (bool, error) {
	var result sql.Result
	var err error
	if expected == "" {
		result, err = tx.Exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('system_settings', ?, ?)
			ON CONFLICT(key) DO NOTHING`, next, at)
	} else {
		result, err = tx.Exec(`UPDATE app_settings SET value = ?, updated_at = ?
			WHERE key = 'system_settings' AND value = ?`, next, at, expected)
	}
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func saveEntraAudit(tx interface {
	Exec(string, ...any) (sql.Result, error)
}, event *AuditEvent) error {
	query, args, err := auditEventInsert(event)
	if err != nil {
		return err
	}
	_, err = tx.Exec(query, args...)
	return err
}

func (s *SQLiteStore) AuditEntraAdminAvailability(ctx context.Context, generation int64, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.lockEntraAuthMutation(ctx, tx, generation); err != nil {
		return err
	}
	directory, err := currentEntraDirectoryTx(tx)
	if err != nil {
		return err
	}
	hasAdmin, err := hasEntraAdministrator(tx, directory, now)
	if err != nil {
		return err
	}
	if err := recordEntraAdminAvailability(ctx, tx, false, hasAdmin, now); err != nil {
		return err
	}
	return tx.Commit()
}

// Observation writers supply actual pre-change availability. The durable
// marker also detects expiry, and lets a poll observe changes made elsewhere.
func recordEntraAdminAvailability(ctx context.Context, tx *storeTx, hadAdmin, hasAdmin bool, now time.Time) error {
	var old string
	if err := tx.QueryRowContext(ctx, `SELECT last_admin_state FROM entra_auth_runtime WHERE id = 'current'`).Scan(&old); err != nil {
		return err
	}
	next := "missing"
	if hasAdmin {
		next = "present"
	}
	if old != next {
		if _, err := tx.ExecContext(ctx, `UPDATE entra_auth_runtime SET last_admin_state = ? WHERE id = 'current'`, next); err != nil {
			return err
		}
	}
	if !hasAdmin && (hadAdmin || old == "present") {
		if err := saveEntraAudit(contextAuthMutationTx{ctx: ctx, storeTransaction: tx}, &AuditEvent{ID: uuid.NewString(), Action: "auth.entra.admin_access_lost", ActorType: "system",
			ResourceType: "system_settings", ResourceID: "global", Status: "failure", CreatedAt: now}); err != nil {
			return err
		}
	}
	return nil
}
