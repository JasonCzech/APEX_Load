package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

var (
	ErrDirectoryForbidden = errors.New("directory grant is outside the actor's administrative scope")
	ErrDirectoryRevision  = errors.New("directory mapping changed")
	ErrDirectoryConflict  = errors.New("directory mapping or grant conflicts with existing data")
	ErrDirectoryLastAdmin = errors.New("change would remove the last interactive system administrator")
	ErrDirectorySelfAdmin = errors.New("change would remove your system administrator access")
	// ErrEntraIdentityOffboarded is a conflict (errors.Is ErrDirectoryConflict) with
	// its own message, so clients can offer an explicit system-admin restore.
	ErrEntraIdentityOffboarded = fmt.Errorf("%w: this Entra identity was offboarded; a system administrator must restore it explicitly", ErrDirectoryConflict)
	errDirectoryAnchorsChanged = errors.New("directory mapping scope anchors changed")
)

type EntraDirectoryActor struct {
	UserID, TokenHash, ServiceAccountID, KeyHash string
}

type DirectoryMappingMutation struct {
	Directory                EntraDirectory
	Actor                    EntraDirectoryActor
	Mapping                  DirectoryRoleMapping
	ExpectedRevision         int64
	Add                      []DirectoryRoleGrant
	Remove                   []string
	Delete                   bool
	DisplayName, Description *string
	Event                    *AuditEvent
	Now                      time.Time // Request time for callers. Authorization uses the database clock.
}

const directoryMappingColumns = `id, cloud, tenant_id, source_type, client_id, external_id, display_name, description, revision`

func scanDirectoryMapping(row userScanner) (DirectoryRoleMapping, error) {
	var m DirectoryRoleMapping
	err := row.Scan(&m.ID, &m.Cloud, &m.TenantID, &m.SourceType, &m.ClientID, &m.ExternalID, &m.DisplayName, &m.Description, &m.Revision)
	return m, err
}

func getDirectoryMappingTx(ctx context.Context, tx *storeTx, directory EntraDirectory, id string) (DirectoryRoleMapping, error) {
	m, err := scanDirectoryMapping(tx.QueryRowContext(ctx, `SELECT `+directoryMappingColumns+` FROM directory_role_mappings
		WHERE id = ? AND cloud = ? AND tenant_id = ? AND (client_id = '' OR client_id = ?)`,
		id, directory.Cloud, directory.TenantID, directory.ClientID))
	if err != nil {
		return m, err
	}
	m.Grants, err = directoryGrantsTx(ctx, tx, m.ID)
	return m, err
}

func directoryGrantsTx(ctx context.Context, tx *storeTx, id string) ([]DirectoryRoleGrant, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, scope_type, scope_id, role FROM directory_role_mapping_grants
		WHERE mapping_id = ? ORDER BY scope_type, scope_id, role, id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	grants := []DirectoryRoleGrant{}
	for rows.Next() {
		var grant DirectoryRoleGrant
		if err := rows.Scan(&grant.ID, &grant.ScopeType, &grant.ScopeID, &grant.Role); err != nil {
			return nil, err
		}
		grants = append(grants, grant)
	}
	return grants, rows.Err()
}

func (s *SQLiteStore) GetDirectoryRoleMapping(ctx context.Context, d EntraDirectory, id string) (DirectoryRoleMapping, error) {
	tx, err := s.db.BeginTx(ctx, s.entraReadSnapshotOptions())
	if err != nil {
		return DirectoryRoleMapping{}, err
	}
	defer tx.Rollback()
	return getDirectoryMappingTx(ctx, tx, d, id)
}

// ListDirectoryRoleMappings walks stable IDs. The caller projects its authorized
// grants before producing the externally visible page and cursor.
func (s *SQLiteStore) ListDirectoryRoleMappings(ctx context.Context, d EntraDirectory, after string, limit int) ([]DirectoryRoleMapping, error) {
	tx, err := s.db.BeginTx(ctx, s.entraReadSnapshotOptions())
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT `+directoryMappingColumns+` FROM directory_role_mappings
		WHERE cloud = ? AND tenant_id = ? AND (client_id = '' OR client_id = ?) AND id > ? ORDER BY id LIMIT ?`,
		d.Cloud, d.TenantID, d.ClientID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []DirectoryRoleMapping
	for rows.Next() {
		mapping, err := scanDirectoryMapping(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, mapping)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range result {
		result[i].Grants, err = directoryGrantsTx(ctx, tx, result[i].ID)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

type directoryGrantScope struct {
	kind, id string
}

func directoryGrantScopes(grants []DirectoryRoleGrant) []directoryGrantScope {
	idsByScope := map[string]map[string]struct{}{
		"domain": {}, "application_repository": {}, "project": {},
	}
	for _, grant := range grants {
		if ids, ok := idsByScope[grant.ScopeType]; ok {
			ids[grant.ScopeID] = struct{}{}
		}
	}
	// Match the order used by service-account edits and scope deletion.
	var anchors []directoryGrantScope
	for _, scope := range []string{"domain", "application_repository", "project"} {
		ids := make([]string, 0, len(idsByScope[scope]))
		for id := range idsByScope[scope] {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			anchors = append(anchors, directoryGrantScope{kind: scope, id: id})
		}
	}
	return anchors
}

func lockDirectoryGrantScopes(ctx context.Context, tx *storeTx, grants []DirectoryRoleGrant) error {
	return lockDirectoryGrantAnchors(ctx, tx, directoryGrantScopes(grants))
}

func lockDirectoryGrantAnchors(ctx context.Context, tx *storeTx, anchors []directoryGrantScope) error {
	var missing error
	for _, anchor := range anchors {
		err := lockRoleScopeContext(ctx, tx, anchor.kind, anchor.id)
		if errors.Is(err, ErrRoleScopeNotFound) {
			if missing == nil {
				missing = err
			}
			continue
		}
		if err != nil {
			return err
		}
	}
	return missing
}

func (s *SQLiteStore) lockEntraAuthMutation(ctx context.Context, tx *storeTx, generation int64) error {
	if s.db.dialect == storeDialectPostgres {
		if err := lockAuthMutationTablesContext(ctx, tx); err != nil {
			return err
		}
	}
	return lockEntraGeneration(ctx, tx, generation)
}

func lockAuthMutationTables(tx *storeTx) error {
	return lockAuthMutationTablesContext(context.Background(), tx)
}

func lockAuthMutationTablesContext(ctx context.Context, tx *storeTx) error {
	_, err := tx.ExecContext(ctx, `LOCK TABLE github_connection_revocations, github_connections, users, user_role_bindings IN EXCLUSIVE MODE`)
	return err
}

func (s *SQLiteStore) MutateDirectoryRoleMapping(ctx context.Context, in DirectoryMappingMutation) (DirectoryRoleMapping, error) {
	for range 4 {
		mapping, err := s.mutateDirectoryRoleMapping(ctx, in)
		if !errors.Is(err, errDirectoryAnchorsChanged) {
			return mapping, err
		}
	}
	return DirectoryRoleMapping{}, ErrDirectoryConflict
}

func (s *SQLiteStore) mutateDirectoryRoleMapping(ctx context.Context, in DirectoryMappingMutation) (DirectoryRoleMapping, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DirectoryRoleMapping{}, err
	}
	defer tx.Rollback()
	if tx.dialect == storeDialectSQLite {
		// Reserve SQLite's writer before examining the current mapping so a
		// competing edit cannot leave this transaction with a stale snapshot.
		if err := lockEntraGeneration(ctx, tx, in.Directory.Generation); err != nil {
			return DirectoryRoleMapping{}, err
		}
	}
	creating := in.ExpectedRevision == 0
	before := in.Mapping
	if !creating {
		before, err = getDirectoryMappingTx(ctx, tx, in.Directory, in.Mapping.ID)
		if err != nil {
			return DirectoryRoleMapping{}, err
		}
	}
	anchors := directoryGrantScopes(append(slices.Clone(before.Grants), in.Add...))
	anchorErr := lockDirectoryGrantAnchors(ctx, tx, anchors)
	if anchorErr != nil && (creating || !errors.Is(anchorErr, ErrRoleScopeNotFound)) {
		return DirectoryRoleMapping{}, anchorErr
	}
	if err := s.lockEntraAuthMutation(ctx, tx, in.Directory.Generation); err != nil {
		return DirectoryRoleMapping{}, err
	}
	if !creating {
		before, err = getDirectoryMappingTx(ctx, tx, in.Directory, in.Mapping.ID)
		if err != nil {
			return DirectoryRoleMapping{}, err
		}
		currentAnchors := directoryGrantScopes(append(slices.Clone(before.Grants), in.Add...))
		if !slices.Equal(currentAnchors, anchors) {
			return DirectoryRoleMapping{}, errDirectoryAnchorsChanged
		}
	}
	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return DirectoryRoleMapping{}, err
	}
	actor, err := directoryActorGrants(ctx, tx, in.Directory, in.Actor, now)
	if err != nil {
		return DirectoryRoleMapping{}, err
	}
	if !creating {
		visible, err := actor.visibleMapping(tx, before)
		if err != nil {
			return DirectoryRoleMapping{}, err
		}
		if len(visible.Grants) == 0 && !actor.systemAdmin {
			return DirectoryRoleMapping{}, sql.ErrNoRows
		}
		if before.Revision != in.ExpectedRevision {
			return DirectoryRoleMapping{}, ErrDirectoryRevision
		}
	}
	if anchorErr != nil {
		return DirectoryRoleMapping{}, anchorErr
	}
	after, err := applyDirectoryMutation(tx, in, before, creating, actor, now)
	if err != nil {
		return DirectoryRoleMapping{}, err
	}
	if in.Event.Details == nil {
		in.Event.Details = make(map[string]any)
	}
	in.Event.Details["before_grants"], in.Event.Details["after_grants"] = before.Grants, after.Grants
	if creating {
		in.Event.Details["before_grants"] = nil
	}
	if err := saveEntraAudit(tx, in.Event); err != nil {
		return DirectoryRoleMapping{}, err
	}
	visible, err := actor.visibleMapping(tx, after)
	if err != nil {
		return DirectoryRoleMapping{}, err
	}
	return visible, tx.Commit()
}

type directoryActorRoles struct {
	systemAdmin, globalProjectAdmin bool
	bindings                        []*UserRoleBinding
}

func (actor directoryActorRoles) visibleMapping(tx *storeTx, mapping DirectoryRoleMapping) (DirectoryRoleMapping, error) {
	visible := make([]DirectoryRoleGrant, 0, len(mapping.Grants))
	for _, grant := range mapping.Grants {
		allowed, err := actor.canGrant(tx, grant)
		if err != nil {
			return DirectoryRoleMapping{}, err
		}
		if allowed {
			visible = append(visible, grant)
		}
	}
	mapping.HiddenGrantCount = len(mapping.Grants) - len(visible)
	mapping.Grants = visible
	return mapping, nil
}

func directoryActorGrants(ctx context.Context, tx *storeTx, d EntraDirectory, actor EntraDirectoryActor, now time.Time) (directoryActorRoles, error) {
	if actor.ServiceAccountID != "" {
		var active any
		var expires sql.NullTime
		var globalJSON, domainJSON, repoJSON, projectJSON, scopeJSON string
		err := tx.QueryRowContext(ctx, `SELECT active, expires_at, global_roles_json, COALESCE(domain_roles_json, ''),
			COALESCE(repository_roles_json, ''), project_roles_json, COALESCE(scopes_json, '') FROM service_accounts WHERE id = ? AND key_hash = ?`,
			actor.ServiceAccountID, actor.KeyHash).Scan(&active, &expires, &globalJSON, &domainJSON, &repoJSON, &projectJSON, &scopeJSON)
		if errors.Is(err, sql.ErrNoRows) {
			return directoryActorRoles{}, ErrDirectoryForbidden
		}
		if err != nil {
			return directoryActorRoles{}, err
		}
		if !sqlBool(active) || (expires.Valid && !now.Before(expires.Time)) {
			return directoryActorRoles{}, ErrDirectoryForbidden
		}
		var scopes, global []string
		if err := json.Unmarshal([]byte(scopeJSON), &scopes); err != nil && scopeJSON != "" {
			return directoryActorRoles{}, err
		}
		if !slices.ContainsFunc(scopes, func(scope string) bool {
			switch strings.ToLower(strings.TrimSpace(scope)) {
			case "service_accounts:manage", "*", "automation:*":
				return true
			default:
				return false
			}
		}) {
			return directoryActorRoles{}, ErrDirectoryForbidden
		}
		if err := json.Unmarshal([]byte(globalJSON), &global); err != nil {
			return directoryActorRoles{}, err
		}
		out := directoryActorRoles{systemAdmin: slices.Contains(global, "system_admin"), globalProjectAdmin: slices.Contains(global, "project_admin")}
		for scope, raw := range map[string]string{"domain": domainJSON, "application_repository": repoJSON, "project": projectJSON} {
			var roles map[string][]string
			if err := json.Unmarshal([]byte(raw), &roles); err != nil && raw != "" {
				return directoryActorRoles{}, err
			}
			for id, values := range roles {
				if slices.Contains(values, "project_admin") {
					out.bindings = append(out.bindings, &UserRoleBinding{ScopeType: scope, ScopeID: id, Role: "project_admin"})
				}
			}
		}
		return out, nil
	}
	var active any
	err := tx.QueryRowContext(ctx, `SELECT u.active FROM users u JOIN entra_sessions s ON s.user_id = u.id
		WHERE u.id = ? AND u.identity_provider = 'entra' AND u.entra_cloud = ? AND u.entra_tenant_id = ?
		  AND s.token_hash = ? AND s.generation = ? AND s.session_epoch = u.session_epoch AND s.expires_at > ?`,
		actor.UserID, d.Cloud, d.TenantID, actor.TokenHash, d.Generation, now).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return directoryActorRoles{}, ErrDirectoryForbidden
	}
	if err != nil {
		return directoryActorRoles{}, err
	}
	if !sqlBool(active) {
		return directoryActorRoles{}, ErrDirectoryForbidden
	}
	grants, err := readEntraBindings(ctx, tx, d, actor.UserID, now)
	if err != nil {
		return directoryActorRoles{}, err
	}
	out := directoryActorRoles{bindings: grants}
	for _, b := range grants {
		if b.ScopeType == "global" {
			out.systemAdmin = out.systemAdmin || b.Role == "system_admin"
			out.globalProjectAdmin = out.globalProjectAdmin || b.Role == "project_admin"
		}
	}
	return out, nil
}

func (actor directoryActorRoles) canGrant(tx *storeTx, grant DirectoryRoleGrant) (bool, error) {
	if actor.systemAdmin {
		return true, nil
	}
	if grant.ScopeType == "global" || grant.Role == "system_admin" {
		return false, nil
	}
	if actor.globalProjectAdmin {
		return true, nil
	}
	if actor.hasAdmin(grant.ScopeType, grant.ScopeID) {
		return true, nil
	}
	if grant.ScopeType != "project" {
		return false, nil
	}
	var domain, repository string
	err := tx.QueryRow(`SELECT p.domain_id, COALESCE(
		(SELECT c.repository_id FROM repository_categories c WHERE c.id = p.category_id),
		(SELECT r.id FROM application_repositories r WHERE r.domain_id = p.domain_id), '')
		FROM projects p WHERE p.id = ?`, grant.ScopeID).Scan(&domain, &repository)
	if err != nil {
		return false, err
	}
	return actor.hasAdmin("domain", domain) || actor.hasAdmin("application_repository", repository), nil
}

func (actor directoryActorRoles) hasAdmin(scope, id string) bool {
	for _, b := range actor.bindings {
		if b.Role == "project_admin" && b.ScopeType == scope && b.ScopeID == id {
			return true
		}
	}
	return false
}

func applyDirectoryMutation(tx *storeTx, in DirectoryMappingMutation, before DirectoryRoleMapping, creating bool, actor directoryActorRoles, now time.Time) (DirectoryRoleMapping, error) {
	check := func(grant DirectoryRoleGrant) error {
		ok, err := actor.canGrant(tx, grant)
		if err == nil && !ok {
			err = ErrDirectoryForbidden
		}
		return err
	}
	if creating {
		for _, grant := range before.Grants {
			if err := check(grant); err != nil {
				return DirectoryRoleMapping{}, err
			}
		}
		var duplicate int
		err := tx.QueryRow(`SELECT 1 FROM directory_role_mappings WHERE cloud = ? AND tenant_id = ?
			AND source_type = ? AND client_id = ? AND external_id = ?`, before.Cloud, before.TenantID, before.SourceType, before.ClientID, before.ExternalID).Scan(&duplicate)
		if err == nil {
			return DirectoryRoleMapping{}, ErrDirectoryConflict
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return DirectoryRoleMapping{}, err
		}
		if err := insertDirectoryMapping(tx, &before); err != nil {
			return DirectoryRoleMapping{}, err
		}
		before.Revision = 1
		return before, nil
	}
	if (in.DisplayName != nil || in.Description != nil) && !actor.systemAdmin {
		return DirectoryRoleMapping{}, ErrDirectoryForbidden
	}
	remove := map[string]bool{}
	for _, id := range in.Remove {
		remove[id] = true
	}
	after := before
	after.Grants = nil
	for _, grant := range before.Grants {
		if in.Delete || remove[grant.ID] {
			if err := check(grant); err != nil {
				return DirectoryRoleMapping{}, err
			}
			delete(remove, grant.ID)
		} else {
			after.Grants = append(after.Grants, grant)
		}
	}
	if len(remove) > 0 {
		return DirectoryRoleMapping{}, ErrDirectoryConflict
	}
	for _, grant := range in.Add {
		if err := check(grant); err != nil {
			return DirectoryRoleMapping{}, err
		}
		for _, retained := range after.Grants {
			if retained.ScopeID == grant.ScopeID && retained.ScopeType == grant.ScopeType && retained.Role == grant.Role {
				return DirectoryRoleMapping{}, ErrDirectoryConflict
			}
		}
		after.Grants = append(after.Grants, grant)
	}
	if !in.Delete && len(after.Grants) == 0 {
		return DirectoryRoleMapping{}, ErrDirectoryConflict
	}
	lastAdminRelevant := slices.ContainsFunc(before.Grants, func(g DirectoryRoleGrant) bool { return g.ScopeType == "global" && g.Role == "system_admin" })
	adminBefore := false
	if lastAdminRelevant {
		var err error
		adminBefore, err = hasEntraAdministrator(tx, in.Directory, now)
		if err != nil {
			return DirectoryRoleMapping{}, err
		}
	}
	if in.Delete {
		if _, err := tx.Exec(`DELETE FROM directory_role_mapping_grants WHERE mapping_id = ?`, before.ID); err != nil {
			return DirectoryRoleMapping{}, err
		}
		if _, err := tx.Exec(`DELETE FROM directory_role_mappings WHERE id = ?`, before.ID); err != nil {
			return DirectoryRoleMapping{}, err
		}
	} else {
		for _, id := range in.Remove {
			if _, err := tx.Exec(`DELETE FROM directory_role_mapping_grants WHERE id = ? AND mapping_id = ?`, id, before.ID); err != nil {
				return DirectoryRoleMapping{}, err
			}
		}
		for _, grant := range in.Add {
			if err := insertDirectoryGrant(tx, before.ID, grant); err != nil {
				return DirectoryRoleMapping{}, err
			}
		}
		if in.DisplayName != nil {
			after.DisplayName = strings.TrimSpace(*in.DisplayName)
		}
		if in.Description != nil {
			after.Description = strings.TrimSpace(*in.Description)
		}
		after.Revision++
		if _, err := tx.Exec(`UPDATE directory_role_mappings SET revision = ?, display_name = ?, description = ? WHERE id = ?`,
			after.Revision, after.DisplayName, after.Description, after.ID); err != nil {
			return DirectoryRoleMapping{}, err
		}
	}
	if lastAdminRelevant && actor.systemAdmin && in.Actor.UserID != "" {
		count, err := countEntraAdministrators(tx, in.Directory, now, in.Actor.UserID)
		if err != nil {
			return DirectoryRoleMapping{}, err
		}
		if count == 0 {
			return DirectoryRoleMapping{}, ErrDirectorySelfAdmin
		}
	}
	if adminBefore {
		adminAfter, err := hasEntraAdministrator(tx, in.Directory, now)
		if err != nil {
			return DirectoryRoleMapping{}, err
		}
		if !adminAfter {
			return DirectoryRoleMapping{}, ErrDirectoryLastAdmin
		}
	}
	return after, nil
}

type entraAdminQuery interface{ QueryRow(string, ...any) *sql.Row }

const entraInteractiveAdministrators = ` FROM users u WHERE u.active = TRUE AND u.identity_provider = 'entra' AND u.entra_cloud = ?
		AND u.entra_tenant_id = ? AND (? = '' OR u.id = ?)
		AND (EXISTS (SELECT 1 FROM user_role_bindings b WHERE b.user_id = u.id AND b.scope_type = 'global' AND b.role = 'system_admin')
		OR EXISTS (SELECT 1 FROM user_directory_observations o JOIN user_directory_memberships e ON e.user_id = o.user_id AND e.kind = o.kind
		JOIN directory_role_mappings m ON m.external_id = e.external_id AND m.cloud = u.entra_cloud AND m.tenant_id = u.entra_tenant_id
		JOIN directory_role_mapping_grants g ON g.mapping_id = m.id AND g.scope_type = 'global' AND g.role = 'system_admin'
		WHERE o.user_id = u.id AND o.generation = ? AND o.expires_at > ? AND o.availability = 'complete'
		  AND ((o.kind = ? AND m.source_type = 'group' AND m.client_id = '') OR (o.kind = 'token_app_role' AND m.source_type = 'app_role' AND m.client_id = ?))))`

func hasEntraAdministrator(tx entraAdminQuery, d EntraDirectory, now time.Time) (bool, error) {
	var exists bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1`+entraInteractiveAdministrators+`)`,
		d.Cloud, d.TenantID, "", "", d.Generation, now, d.groupKind(), d.ClientID).Scan(&exists)
	return exists, err
}

func countEntraAdministrators(tx entraAdminQuery, d EntraDirectory, now time.Time, userID string) (int, error) {
	var count int
	err := tx.QueryRow(`SELECT COUNT(*)`+entraInteractiveAdministrators,
		d.Cloud, d.TenantID, userID, userID, d.Generation, now, d.groupKind(), d.ClientID).Scan(&count)
	return count, err
}
