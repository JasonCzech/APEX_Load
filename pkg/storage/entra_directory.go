package storage

import (
	"context"
	"database/sql"
	"time"
)

type EntraDirectory struct {
	Cloud, TenantID, ClientID string
	Generation                int64
	GraphEnabled              bool
}

type DirectoryRoleGrant struct {
	ID        string `json:"id"`
	ScopeType string `json:"scope_type"`
	ScopeID   string `json:"scope_id"`
	Role      string `json:"role"`
}

type DirectoryRoleMapping struct {
	ID               string               `json:"id"`
	Cloud            string               `json:"cloud"`
	TenantID         string               `json:"tenant_id"`
	ClientID         string               `json:"client_id,omitempty"`
	SourceType       string               `json:"source_type"`
	ExternalID       string               `json:"external_id"`
	DisplayName      string               `json:"display_name"`
	Description      string               `json:"description"`
	Revision         int64                `json:"revision"`
	Grants           []DirectoryRoleGrant `json:"grants"`
	HiddenGrantCount int                  `json:"hidden_grant_count,omitempty"`
}

func insertDirectoryMapping(tx *storeTx, mapping *DirectoryRoleMapping) error {
	_, err := tx.Exec(`INSERT INTO directory_role_mappings
		(id, cloud, tenant_id, source_type, client_id, external_id, display_name, description)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, mapping.ID, mapping.Cloud, mapping.TenantID, mapping.SourceType,
		mapping.ClientID, mapping.ExternalID, mapping.DisplayName, mapping.Description)
	if err != nil {
		return err
	}
	for _, grant := range mapping.Grants {
		if err := insertDirectoryGrant(tx, mapping.ID, grant); err != nil {
			return err
		}
	}
	return nil
}

func insertDirectoryGrant(tx *storeTx, mappingID string, grant DirectoryRoleGrant) error {
	_, err := tx.Exec(`INSERT INTO directory_role_mapping_grants (id, mapping_id, scope_type, scope_id, role)
		VALUES (?, ?, ?, ?, ?)`, grant.ID, mappingID, grant.ScopeType, grant.ScopeID, grant.Role)
	return err
}

const entraDirectoryBindingColumns = `g.id, g.scope_type, g.scope_id, g.role, m.id, m.source_type, m.display_name, m.external_id`

const entraDirectoryBindingSource = ` FROM user_directory_observations o
	JOIN user_directory_memberships e ON e.user_id = o.user_id AND e.kind = o.kind
	JOIN directory_role_mappings m ON m.external_id = e.external_id AND m.cloud = ? AND m.tenant_id = ?
	JOIN directory_role_mapping_grants g ON g.mapping_id = m.id
	WHERE o.generation = ? AND o.expires_at > ? AND o.availability = 'complete'
	  AND ((o.kind = ? AND m.source_type = 'group' AND m.client_id = '')
	    OR (o.kind = 'token_app_role' AND m.source_type = 'app_role' AND m.client_id = ?))`

func (d EntraDirectory) groupKind() string {
	if d.GraphEnabled {
		return "graph_group"
	}
	return "token_group"
}

func readEntraBindings(ctx context.Context, tx *storeTx, d EntraDirectory, userID string, now time.Time) ([]*UserRoleBinding, error) {
	// Direct and directory grants are read from one snapshot. Keep provenance
	// even where several sources grant the same scope and role.
	rows, err := tx.QueryContext(ctx, `SELECT id, scope_type, COALESCE(scope_id, ''), role, '', '', '', ''
		FROM user_role_bindings WHERE user_id = ?
		UNION ALL SELECT `+entraDirectoryBindingColumns+entraDirectoryBindingSource+` AND o.user_id = ?`,
		userID, d.Cloud, d.TenantID, d.Generation, now, d.groupKind(), d.ClientID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bindings []*UserRoleBinding
	for rows.Next() {
		binding := &UserRoleBinding{UserID: userID}
		if err := rows.Scan(&binding.ID, &binding.ScopeType, &binding.ScopeID, &binding.Role, &binding.MappingID,
			&binding.SourceType, &binding.SourceName, &binding.ExternalID); err != nil {
			return nil, err
		}
		bindings = append(bindings, binding)
	}
	return bindings, rows.Err()
}

func (s *SQLiteStore) entraReadSnapshotOptions() *sql.TxOptions {
	options := &sql.TxOptions{ReadOnly: true}
	if s.db.dialect == storeDialectPostgres {
		options.Isolation = sql.LevelRepeatableRead
	}
	return options
}

func (s *SQLiteStore) EntraUserBindings(ctx context.Context, d EntraDirectory, userID string, now time.Time) ([]*UserRoleBinding, error) {
	tx, err := s.db.BeginTx(ctx, s.entraReadSnapshotOptions())
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return readEntraBindings(ctx, tx, d, userID, now)
}

// EntraDirectoryBindingsForUsers reads mapped grants for a page of users.
// The caller has already loaded their direct bindings and selected users in
// the active identity namespace. Every requested ID has a map entry.
func (s *SQLiteStore) EntraDirectoryBindingsForUsers(ctx context.Context, d EntraDirectory, userIDs []string, now time.Time) (map[string][]*UserRoleBinding, error) {
	return entraDirectoryBindingsForUsers(ctx, s.db, d, userIDs, now)
}

func entraDirectoryBindingsForUsers(ctx context.Context, db statementRunner, d EntraDirectory, userIDs []string, now time.Time) (map[string][]*UserRoleBinding, error) {
	bindings := make(map[string][]*UserRoleBinding, len(userIDs))
	for _, id := range userIDs {
		bindings[id] = nil
	}
	err := forEachIDBatch(userIDs, func(_ []string, ids []any, placeholders string) error {
		args := []any{d.Cloud, d.TenantID, d.Generation, now, d.groupKind(), d.ClientID, d.Generation}
		rows, err := db.QueryContext(ctx, `SELECT o.user_id, `+entraDirectoryBindingColumns+entraDirectoryBindingSource+`
			AND EXISTS (SELECT 1 FROM entra_auth_runtime WHERE id = 'current' AND generation = ? AND security_config <> '')
			AND o.user_id IN (`+placeholders+`)`, append(args, ids...)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			binding := &UserRoleBinding{}
			if err := rows.Scan(&binding.UserID, &binding.ID, &binding.ScopeType, &binding.ScopeID, &binding.Role,
				&binding.MappingID, &binding.SourceType, &binding.SourceName, &binding.ExternalID); err != nil {
				return err
			}
			bindings[binding.UserID] = append(bindings[binding.UserID], binding)
		}
		return rows.Err()
	})
	return bindings, err
}

// ResolveEntraSubjectAccess rechecks a durable actor such as the initiator of
// a delayed run publication. It does not mint or revive an interactive session.
func (s *SQLiteStore) ResolveEntraSubjectAccess(ctx context.Context, d EntraDirectory, subject string, now time.Time) (*User, error) {
	tx, err := s.db.BeginTx(ctx, s.entraReadSnapshotOptions())
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	u, err := scanUser(tx.QueryRowContext(ctx, userSelectColumns()+` FROM users
		WHERE subject = ? AND identity_provider = 'entra' AND entra_cloud = ? AND entra_tenant_id = ?
		   AND active = TRUE AND EXISTS (SELECT 1 FROM entra_auth_runtime WHERE id = 'current' AND generation = ? AND security_config <> '')`,
		subject, d.Cloud, d.TenantID, d.Generation))
	if err != nil {
		return nil, err
	}
	u.Bindings, err = readEntraBindings(ctx, tx, d, u.ID, now)
	return u, err
}
