package storage

// SQLite store — administrator-registered Kubernetes cluster connections.
// Same SQL serves the PostgreSQL backend via rewriteSQL.

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ClusterConnectionStore is satisfied by both backends; PostgresStore reaches
// these through the embedded SQLite implementation, with rewriteSQL handling
// the dialect differences.
var (
	_ ClusterConnectionStore = (*SQLiteStore)(nil)
	_ ClusterConnectionStore = (*PostgresStore)(nil)
)

const clusterConnectionSelect = `SELECT id, name, COALESCE(description, ''), kind,
	COALESCE(api_server_url, ''), namespace, COALESCE(generator_selector, ''),
	COALESCE(generator_statefulset, ''), COALESCE(generator_container, ''),
	COALESCE(ca_certificate_pem, ''), COALESCE(tls_mode, 'custom_ca'), COALESCE(auth_mode, 'in_cluster'),
	COALESCE(azure_tenant_id, ''), COALESCE(azure_client_id, ''), COALESCE(azure_scope, ''), COALESCE(azure_authority, ''),
	COALESCE(client_secret_ciphertext, ''), COALESCE(client_secret_wrapped_key, ''), COALESCE(client_secret_env_var, ''),
	COALESCE(static_token_ciphertext, ''), COALESCE(static_token_wrapped_key, ''),
	COALESCE(aws_region, ''), COALESCE(aws_cluster_name, ''), COALESCE(aws_credential_mode, ''),
	COALESCE(aws_access_key_id, ''), COALESCE(aws_role_arn, ''), COALESCE(aws_sts_endpoint, ''),
	COALESCE(aws_secret_key_ciphertext, ''), COALESCE(aws_secret_key_wrapped_key, ''),
	COALESCE(aws_external_id_ciphertext, ''), COALESCE(aws_external_id_wrapped_key, ''),
	COALESCE(status, 'active'), last_checked_at, COALESCE(last_check_status, ''), COALESCE(last_check_message, ''),
	COALESCE(labels_json, ''), created_at, updated_at
	FROM cluster_connections`

// scanClusterConnection is shared by Get and List so the two projections can
// never drift (the fleetPoolSelect/scanFleetPool convention).
func scanClusterConnection(row capacityRowScanner) (*ClusterConnection, error) {
	var conn ClusterConnection
	var labelsJSON string
	var lastCheckedAt sql.NullTime
	if err := row.Scan(&conn.ID, &conn.Name, &conn.Description, &conn.Kind,
		&conn.APIServerURL, &conn.Namespace, &conn.GeneratorSelector,
		&conn.GeneratorStatefulSet, &conn.GeneratorContainer,
		&conn.CACertificatePEM, &conn.TLSMode, &conn.AuthMode,
		&conn.AzureTenantID, &conn.AzureClientID, &conn.AzureScope, &conn.AzureAuthority,
		&conn.ClientSecretCiphertext, &conn.ClientSecretWrappedKey, &conn.ClientSecretEnvVar,
		&conn.StaticTokenCiphertext, &conn.StaticTokenWrappedKey,
		&conn.AWSRegion, &conn.AWSClusterName, &conn.AWSCredentialMode,
		&conn.AWSAccessKeyID, &conn.AWSRoleARN, &conn.AWSSTSEndpoint,
		&conn.AWSSecretKeyCiphertext, &conn.AWSSecretKeyWrappedKey,
		&conn.AWSExternalIDCiphertext, &conn.AWSExternalIDWrappedKey,
		&conn.Status, &lastCheckedAt, &conn.LastCheckStatus, &conn.LastCheckMessage,
		&labelsJSON, &conn.CreatedAt, &conn.UpdatedAt); err != nil {
		return nil, err
	}
	conn.Labels = unmarshalTags(labelsJSON)
	if lastCheckedAt.Valid {
		checked := lastCheckedAt.Time
		conn.LastCheckedAt = &checked
	}
	return &conn, nil
}

func (s *SQLiteStore) CreateClusterConnection(conn *ClusterConnection) error {
	_, err := s.createClusterConnectionInternal(context.Background(), conn, "", 0, false)
	return err
}

// CreateClusterConnectionIfLeaseHeld creates a cluster connection while
// fenced by Primary slot-0 execution lease ownership.
func (s *SQLiteStore) CreateClusterConnectionIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, conn *ClusterConnection) (bool, error) {
	return s.createClusterConnectionInternal(ctx, conn, primaryOwnerID, primaryGeneration, true)
}

func (s *SQLiteStore) createClusterConnectionInternal(ctx context.Context, conn *ClusterConnection, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, error) {
	if conn == nil || strings.TrimSpace(conn.ID) == "" {
		return false, errors.New("cluster connection id is required")
	}
	if err := conn.Validate(); err != nil {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if fencePrimary {
		held, err := schedulerLeaseTermHeldInTransactionContext(ctx, tx, s.db.dialect, ExecutionLeaseName, strings.TrimSpace(primaryOwnerID), primaryGeneration)
		if err != nil || !held {
			return false, err
		}
	}
	now := localVersionTimestamp()
	if conn.CreatedAt.IsZero() {
		conn.CreatedAt = now
	}
	conn.UpdatedAt = now
	if conn.Status == "" {
		conn.Status = "active"
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cluster_connections (
			id, name, description, kind, api_server_url, namespace, generator_selector,
			generator_statefulset, generator_container, ca_certificate_pem, tls_mode, auth_mode,
			azure_tenant_id, azure_client_id, azure_scope, azure_authority,
			client_secret_ciphertext, client_secret_wrapped_key, client_secret_env_var,
			static_token_ciphertext, static_token_wrapped_key,
			aws_region, aws_cluster_name, aws_credential_mode, aws_access_key_id, aws_role_arn, aws_sts_endpoint,
			aws_secret_key_ciphertext, aws_secret_key_wrapped_key,
			aws_external_id_ciphertext, aws_external_id_wrapped_key,
			status, labels_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		conn.ID, conn.Name, conn.Description, conn.Kind, conn.APIServerURL, conn.Namespace, conn.GeneratorSelector,
		conn.GeneratorStatefulSet, conn.GeneratorContainer, conn.CACertificatePEM, conn.TLSMode, conn.AuthMode,
		conn.AzureTenantID, conn.AzureClientID, conn.AzureScope, conn.AzureAuthority,
		conn.ClientSecretCiphertext, conn.ClientSecretWrappedKey, conn.ClientSecretEnvVar,
		conn.StaticTokenCiphertext, conn.StaticTokenWrappedKey,
		conn.AWSRegion, conn.AWSClusterName, conn.AWSCredentialMode, conn.AWSAccessKeyID, conn.AWSRoleARN, conn.AWSSTSEndpoint,
		conn.AWSSecretKeyCiphertext, conn.AWSSecretKeyWrappedKey,
		conn.AWSExternalIDCiphertext, conn.AWSExternalIDWrappedKey,
		conn.Status, marshalTags(conn.Labels), conn.CreatedAt, conn.UpdatedAt)
	if err != nil {
		return true, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// UpdateClusterConnectionIfUnchanged applies administrator edits under an
// optimistic-concurrency check on updated_at, so two admins editing the same
// connection cannot silently overwrite each other.
//
// The caller is responsible for carrying forward the existing ciphertext when
// the request omits a credential; this method writes exactly what it is given,
// so a caller that passes empty ciphertext WILL clear the stored credential.
func (s *SQLiteStore) UpdateClusterConnectionIfUnchanged(conn *ClusterConnection, expectedUpdatedAt time.Time) (bool, error) {
	held, updated, err := s.updateClusterConnectionIfUnchangedInternal(context.Background(), conn, expectedUpdatedAt, "", 0, false)
	if !held && err == nil {
		return false, nil
	}
	return updated, err
}

// UpdateClusterConnectionIfUnchangedIfLeaseHeld applies administrator edits
// under optimistic concurrency while fenced by Primary slot-0 execution lease
// ownership.
func (s *SQLiteStore) UpdateClusterConnectionIfUnchangedIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, conn *ClusterConnection, expectedUpdatedAt time.Time) (bool, bool, error) {
	return s.updateClusterConnectionIfUnchangedInternal(ctx, conn, expectedUpdatedAt, primaryOwnerID, primaryGeneration, true)
}

func (s *SQLiteStore) updateClusterConnectionIfUnchangedInternal(ctx context.Context, conn *ClusterConnection, expectedUpdatedAt time.Time, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, bool, error) {
	if conn == nil || strings.TrimSpace(conn.ID) == "" {
		return false, false, errors.New("cluster connection id is required")
	}
	if expectedUpdatedAt.IsZero() {
		return false, false, errors.New("expected cluster connection updated_at is required")
	}
	if err := conn.Validate(); err != nil {
		return false, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	if fencePrimary {
		held, err := schedulerLeaseTermHeldInTransactionContext(ctx, tx, s.db.dialect, ExecutionLeaseName, strings.TrimSpace(primaryOwnerID), primaryGeneration)
		if err != nil || !held {
			return false, false, err
		}
	}

	var currentUpdatedAt time.Time
	var currentUpdatedRaw string
	var currentKind string
	if err := tx.QueryRowContext(ctx, `SELECT updated_at, CAST(updated_at AS TEXT), kind FROM cluster_connections WHERE id = ?`, conn.ID).
		Scan(&currentUpdatedAt, &currentUpdatedRaw, &currentKind); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, false, nil
		}
		return true, false, err
	}
	if !currentUpdatedAt.Equal(expectedUpdatedAt) {
		return true, false, nil
	}
	if currentKind != conn.Kind {
		return true, false, ErrClusterConnectionKindImmutable
	}
	conn.UpdatedAt = localVersionTimestamp()
	result, err := tx.ExecContext(ctx, `UPDATE cluster_connections SET
			name = ?, description = ?, kind = ?, api_server_url = ?, namespace = ?, generator_selector = ?,
			generator_statefulset = ?, generator_container = ?, ca_certificate_pem = ?, tls_mode = ?, auth_mode = ?,
			azure_tenant_id = ?, azure_client_id = ?, azure_scope = ?, azure_authority = ?,
			client_secret_ciphertext = ?, client_secret_wrapped_key = ?, client_secret_env_var = ?,
			static_token_ciphertext = ?, static_token_wrapped_key = ?,
			aws_region = ?, aws_cluster_name = ?, aws_credential_mode = ?,
			aws_access_key_id = ?, aws_role_arn = ?, aws_sts_endpoint = ?,
			aws_secret_key_ciphertext = ?, aws_secret_key_wrapped_key = ?,
			aws_external_id_ciphertext = ?, aws_external_id_wrapped_key = ?,
			status = ?, labels_json = ?, updated_at = ?
		WHERE id = ? AND CAST(updated_at AS TEXT) = ?`,
		conn.Name, conn.Description, conn.Kind, conn.APIServerURL, conn.Namespace, conn.GeneratorSelector,
		conn.GeneratorStatefulSet, conn.GeneratorContainer, conn.CACertificatePEM, conn.TLSMode, conn.AuthMode,
		conn.AzureTenantID, conn.AzureClientID, conn.AzureScope, conn.AzureAuthority,
		conn.ClientSecretCiphertext, conn.ClientSecretWrappedKey, conn.ClientSecretEnvVar,
		conn.StaticTokenCiphertext, conn.StaticTokenWrappedKey,
		conn.AWSRegion, conn.AWSClusterName, conn.AWSCredentialMode,
		conn.AWSAccessKeyID, conn.AWSRoleARN, conn.AWSSTSEndpoint,
		conn.AWSSecretKeyCiphertext, conn.AWSSecretKeyWrappedKey,
		conn.AWSExternalIDCiphertext, conn.AWSExternalIDWrappedKey,
		conn.Status, marshalTags(conn.Labels), conn.UpdatedAt, conn.ID, currentUpdatedRaw)
	if err != nil {
		return true, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return true, false, err
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, true, nil
}

// UpdateClusterConnectionHealth records a probe result. It deliberately skips
// the CAS check and touches only probe-owned columns — the same reasoning as
// UpdateFleetPoolDesiredSize, so a background health write cannot restore stale
// administrator fields.
func (s *SQLiteStore) UpdateClusterConnectionHealth(id, status, message string, checkedAt time.Time) error {
	_, err := s.updateClusterConnectionHealthInternal(context.Background(), id, status, message, checkedAt, "", 0, false)
	return err
}

// UpdateClusterConnectionHealthIfLeaseHeld records a probe result while fenced
// by Primary slot-0 execution lease ownership.
func (s *SQLiteStore) UpdateClusterConnectionHealthIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, id, status, message string, checkedAt time.Time) (bool, error) {
	return s.updateClusterConnectionHealthInternal(ctx, id, status, message, checkedAt, primaryOwnerID, primaryGeneration, true)
}

func (s *SQLiteStore) updateClusterConnectionHealthInternal(ctx context.Context, id, status, message string, checkedAt time.Time, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if fencePrimary {
		held, err := schedulerLeaseTermHeldInTransactionContext(ctx, tx, s.db.dialect, ExecutionLeaseName, strings.TrimSpace(primaryOwnerID), primaryGeneration)
		if err != nil || !held {
			return false, err
		}
	}
	result, err := tx.ExecContext(ctx, `UPDATE cluster_connections SET last_check_status = ?, last_check_message = ?, last_checked_at = ?
		WHERE id = ?`, status, message, checkedAt, id)
	if err != nil {
		return true, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return true, err
	}
	if affected != 1 {
		return true, sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *SQLiteStore) GetClusterConnection(id string) (*ClusterConnection, error) {
	return scanClusterConnection(s.db.QueryRow(clusterConnectionSelect+` WHERE id = ?`, id))
}

func (s *SQLiteStore) ListClusterConnections() ([]*ClusterConnection, error) {
	rows, err := s.db.Query(clusterConnectionSelect + ` ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	connections := make([]*ClusterConnection, 0)
	for rows.Next() {
		conn, err := scanClusterConnection(rows)
		if err != nil {
			return nil, err
		}
		connections = append(connections, conn)
	}
	return connections, rows.Err()
}

// DeleteClusterConnectionIfUnreferenced refuses rather than cascading. A fleet
// pool left pointing at a deleted connection would fall back to the
// controller's own cluster on the next scale — i.e. start generators somewhere
// the administrator never chose. Returns false when pools still reference it.
func (s *SQLiteStore) DeleteClusterConnectionIfUnreferenced(id string) (bool, error) {
	held, deleted, err := s.deleteClusterConnectionIfUnreferencedInternal(context.Background(), id, "", 0, false)
	if !held && err == nil {
		return false, nil
	}
	return deleted, err
}

// DeleteClusterConnectionIfLeaseHeld removes an unreferenced cluster connection
// while fenced by Primary slot-0 execution lease ownership.
func (s *SQLiteStore) DeleteClusterConnectionIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, id string) (bool, bool, error) {
	return s.deleteClusterConnectionIfUnreferencedInternal(ctx, id, primaryOwnerID, primaryGeneration, true)
}

func (s *SQLiteStore) deleteClusterConnectionIfUnreferencedInternal(ctx context.Context, id, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	if fencePrimary {
		held, err := schedulerLeaseTermHeldInTransactionContext(ctx, tx, s.db.dialect, ExecutionLeaseName, strings.TrimSpace(primaryOwnerID), primaryGeneration)
		if err != nil || !held {
			return false, false, err
		}
	}

	var referencing int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fleet_pools WHERE cluster_id = ?`, id).Scan(&referencing); err != nil {
		return true, false, err
	}
	if referencing > 0 {
		return true, false, nil
	}
	// A domain's default cluster is a reference too. Without this check the
	// Postgres foreign key would surface as a raw 500 instead of the existing
	// 409, and on SQLite the delete would fail with an opaque constraint error.
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM domain_deployment_targets WHERE default_cluster_id = ?`, id).Scan(&referencing); err != nil {
		return true, false, err
	}
	if referencing > 0 {
		return true, false, nil
	}
	// Lock child execution_targets rows in deterministic order before checking
	// reverse_generator_owners so ClaimReverseGeneratorIdentityIfTargetExists
	// cannot commit an ownership row after this check and become orphaned.
	if s.db.dialect == storeDialectPostgres {
		lockRows, lockErr := tx.QueryContext(ctx, `SELECT id FROM execution_targets WHERE cluster_connection_id = ? ORDER BY id FOR UPDATE`, id)
		if lockErr != nil {
			return true, false, lockErr
		}
		for lockRows.Next() {
			var childID string
			if scanErr := lockRows.Scan(&childID); scanErr != nil {
				_ = lockRows.Close()
				return true, false, scanErr
			}
		}
		if err := lockRows.Err(); err != nil {
			_ = lockRows.Close()
			return true, false, err
		}
		if err := lockRows.Close(); err != nil {
			return true, false, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `UPDATE execution_targets SET updated_at = updated_at WHERE cluster_connection_id = ?`, id); err != nil {
			return true, false, err
		}
	}

	// Every legacy cluster has a normalized execution-target projection. It is
	// safe to remove that projection with the cluster only when it is not
	// assigned to a worker execution slot and no pool, domain policy, enrolled
	// reverse generator, or active capacity operation references it.
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM execution_targets et WHERE et.cluster_connection_id = ? AND (
		COALESCE(et.execution_slot, 0) <> 0 OR
		EXISTS (SELECT 1 FROM fleet_pools fp WHERE fp.execution_target_id = et.id) OR
		EXISTS (SELECT 1 FROM domain_deployment_targets dt WHERE dt.default_execution_target_id = et.id) OR
		EXISTS (SELECT 1 FROM domain_execution_target_allowlist da WHERE da.execution_target_id = et.id) OR
		EXISTS (SELECT 1 FROM reverse_generator_owners rgo WHERE rgo.execution_target_id = et.id AND NOT EXISTS (
			SELECT 1 FROM capacity_instance_intents ci
			WHERE ci.execution_target_id = rgo.execution_target_id
				AND ci.generator_id = rgo.generator_id
				AND LOWER(TRIM(COALESCE(ci.state, ''))) = ?
		)) OR
		EXISTS (SELECT 1 FROM capacity_instance_intents ci WHERE ci.execution_target_id = et.id AND LOWER(TRIM(COALESCE(ci.state, ''))) <> ?) OR
		EXISTS (SELECT 1 FROM provisioning_requests pr WHERE pr.execution_target_id = et.id AND LOWER(TRIM(COALESCE(pr.status, ''))) NOT IN `+provisioningRequestFinishedIn+`)
	)`, joinArgs([]any{id, CapacityIntentTerminated, CapacityIntentTerminated}, provisioningRequestFinishedArgs)...).Scan(&referencing); err != nil {
		return true, false, err
	}
	if referencing > 0 {
		return true, false, nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM reverse_generator_owners WHERE execution_target_id IN (SELECT id FROM execution_targets WHERE cluster_connection_id = ?)`, id); err != nil {
		return true, false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM execution_targets WHERE cluster_connection_id = ?`, id); err != nil {
		return true, false, err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM cluster_connections WHERE id = ?`, id)
	if err != nil {
		return true, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return true, false, err
	}
	if affected != 1 {
		return true, false, sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, true, nil
}

// ListFleetPoolsForCluster backs the "which pools would break" message on a
// refused delete.
func (s *SQLiteStore) ListFleetPoolsForCluster(clusterID string) ([]*FleetPool, error) {
	rows, err := s.db.Query(fleetPoolSelect+` WHERE cluster_id = ? ORDER BY name ASC`, clusterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pools := make([]*FleetPool, 0)
	for rows.Next() {
		pool, err := scanFleetPool(rows)
		if err != nil {
			return nil, err
		}
		pools = append(pools, pool)
	}
	return pools, rows.Err()
}
