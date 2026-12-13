package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// entraProfilePlaceholder is what an earlier release persisted for an absent
// optional ID-token claim (fmt.Sprint(nil)). It is never a real profile value.
const entraProfilePlaceholder = "<nil>"

// RepairEntraProfilePlaceholders clears the "<nil>" placeholder an earlier
// release wrote into Entra users' display name, email and UPN when the ID token
// omitted those optional claims. It is idempotent and touches only Entra rows,
// so it is safe to run on every startup.
func (s *SQLiteStore) RepairEntraProfilePlaceholders(ctx context.Context) (int64, error) {
	var total int64
	for _, column := range []string{"display_name", "email", "user_principal_name"} {
		res, err := s.db.ExecContext(ctx, `UPDATE users SET `+column+` = '' WHERE identity_provider = 'entra' AND `+column+` = ?`, entraProfilePlaceholder)
		if err != nil {
			return total, err
		}
		if n, err := res.RowsAffected(); err == nil {
			total += n
		}
	}
	return total, nil
}

type EntraUserMutation struct {
	Directory                 EntraDirectory
	Actor                     EntraDirectoryActor
	User                      *User
	ObjectID, ExpectedSubject string
	Restore                   bool
	Add                       []DirectoryRoleGrant
	Remove                    []string
	Event                     *AuditEvent
	Now                       time.Time // Timestamp for persisted user and binding changes. Authorization uses the database clock.
}

type EntraUserLifecycleAction string

const (
	EntraUserUpdate         EntraUserLifecycleAction = "update"
	EntraUserEnable         EntraUserLifecycleAction = "enable"
	EntraUserDisable        EntraUserLifecycleAction = "disable"
	EntraUserDelete         EntraUserLifecycleAction = "delete"
	EntraUserRevokeSessions EntraUserLifecycleAction = "sessions.revoke"
)

type EntraUserLifecycleMutation struct {
	Directory         EntraDirectory
	Actor             EntraDirectoryActor
	Action            EntraUserLifecycleAction
	UserID            string
	Profile, Expected *User
	Event             *AuditEvent
}

// MutateEntraUserLifecycle authorizes the caller and checks interactive
// administrator availability in the same transaction as the user and audit.
func (s *SQLiteStore) MutateEntraUserLifecycle(ctx context.Context, in EntraUserLifecycleMutation) error {
	if in.UserID == "" || in.Event == nil {
		return errors.New("Entra lifecycle mutation requires a user and audit event")
	}
	if in.Action == EntraUserUpdate && (in.Profile == nil || in.Expected == nil || in.Profile.ID != in.UserID || in.Expected.ID != in.UserID) {
		return errors.New("Entra profile update requires matching current and expected users")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.lockEntraAuthMutation(ctx, tx, in.Directory.Generation); err != nil {
		return err
	}
	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return err
	}
	actor, err := directoryActorGrants(ctx, tx, in.Directory, in.Actor, now)
	if err != nil {
		return err
	}
	if !actor.systemAdmin {
		return ErrDirectoryForbidden
	}
	current, err := scanUser(tx.QueryRowContext(ctx, userSelectColumns()+` FROM users WHERE id = ?`, in.UserID))
	if err != nil {
		return err
	}

	removesAccess := in.Action == EntraUserDisable || in.Action == EntraUserDelete ||
		(in.Action == EntraUserUpdate && current.Active && !in.Profile.Active)
	if removesAccess && in.Actor.UserID == in.UserID {
		return ErrDirectorySelfAdmin
	}
	var hadAdmin bool
	if removesAccess {
		hadAdmin, err = hasEntraAdministrator(tx, in.Directory, now)
		if err != nil {
			return err
		}
	}
	var sessionEpoch int
	switch in.Action {
	case EntraUserUpdate:
		if !matchesExpectedUserProfile(current, in.Expected) {
			return ErrUserConcurrentChange
		}
		profile := *in.Profile
		profile.UpdatedAt = now
		if current.Active && !profile.Active {
			profile.DisabledAt = &now
		}
		updated, err := s.updateUserProfileTx(tx, current, &profile, now)
		if err != nil {
			return err
		}
		if !updated {
			return sql.ErrNoRows
		}
	case EntraUserEnable, EntraUserDisable:
		if err := s.updateUserActiveTx(tx, in.UserID, in.Action == EntraUserEnable, now); err != nil {
			return err
		}
	case EntraUserDelete:
		if err := deleteUserTx(tx, in.UserID, now); err != nil {
			return err
		}
	case EntraUserRevokeSessions:
		if err := tx.QueryRowContext(ctx, `UPDATE users SET session_epoch = session_epoch + 1, updated_at = ? WHERE id = ? RETURNING session_epoch`,
			now, in.UserID).Scan(&sessionEpoch); err != nil {
			return err
		}
	default:
		return errors.New("unsupported Entra user lifecycle mutation")
	}
	if hadAdmin {
		hasAdmin, err := hasEntraAdministrator(tx, in.Directory, now)
		if err != nil {
			return err
		}
		if !hasAdmin {
			return ErrDirectoryLastAdmin
		}
	}
	event := *in.Event
	event.CreatedAt = now
	details := make(map[string]any, len(event.Details)+1)
	for key, value := range event.Details {
		details[key] = value
	}
	details["subject"] = current.Subject
	if in.Action == EntraUserRevokeSessions {
		details["session_epoch"] = sessionEpoch
	}
	event.Details = details
	if err := saveEntraAudit(tx, &event); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) OnboardEntraUser(ctx context.Context, in EntraUserMutation) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockDirectoryGrantScopes(ctx, tx, in.Add); err != nil {
		return err
	}
	if err := s.lockEntraAuthMutation(ctx, tx, in.Directory.Generation); err != nil {
		return err
	}
	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return err
	}
	actor, err := directoryActorGrants(ctx, tx, in.Directory, in.Actor, now)
	if err != nil {
		return err
	}
	if !actor.systemAdmin {
		return ErrDirectoryForbidden
	}
	d := in.Directory
	if err := checkEntraUserTarget(tx, d, in.ObjectID, in.Restore); err != nil {
		return err
	}
	if in.Restore {
		if _, err := tx.Exec(`DELETE FROM entra_offboarded_identities WHERE cloud = ? AND tenant_id = ? AND object_id = ?`, d.Cloud, d.TenantID, in.ObjectID); err != nil {
			return err
		}
	}
	u := in.User
	_, err = tx.Exec(`INSERT INTO users (id, subject, email, display_name, active, created_at, updated_at, disabled_at,
		identity_provider, entra_cloud, entra_tenant_id, entra_object_id, provisioned_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'entra', ?, ?, ?, 'admin')`,
		u.ID, "entra:"+d.TenantID+":"+in.ObjectID, u.Email, u.DisplayName, s.boolValue(u.Active), in.Now, in.Now, u.DisabledAt, d.Cloud, d.TenantID, in.ObjectID)
	if err != nil {
		return err
	}
	for _, grant := range in.Add {
		if err := insertEntraDirectBinding(tx, u.ID, grant, in.Now); err != nil {
			return err
		}
	}
	in.Event.Details = map[string]any{"binding_count": len(in.Add), "restored": in.Restore}
	if err := saveEntraAudit(tx, in.Event); err != nil {
		return err
	}
	return tx.Commit()
}

func checkEntraUserTarget(tx *storeTx, d EntraDirectory, oid string, restore bool) error {
	var exists int
	err := tx.QueryRow(`SELECT 1 FROM users WHERE subject = ? OR (entra_tenant_id = ? AND entra_object_id = ?) LIMIT 1`,
		"entra:"+d.TenantID+":"+oid, d.TenantID, oid).Scan(&exists)
	if err == nil {
		return ErrDirectoryConflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if restore {
		return nil
	}
	err = tx.QueryRow(`SELECT 1 FROM entra_offboarded_identities WHERE cloud = ? AND tenant_id = ? AND object_id = ?`, d.Cloud, d.TenantID, oid).Scan(&exists)
	if err == nil {
		return ErrEntraIdentityOffboarded
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func (s *SQLiteStore) LinkEntraUser(ctx context.Context, in EntraUserMutation) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.lockEntraAuthMutation(ctx, tx, in.Directory.Generation); err != nil {
		return err
	}
	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return err
	}
	actor, err := directoryActorGrants(ctx, tx, in.Directory, in.Actor, now)
	if err != nil {
		return err
	}
	if !actor.systemAdmin {
		return ErrDirectoryForbidden
	}
	var old, provider string
	if err := tx.QueryRow(`SELECT subject, identity_provider FROM users WHERE id = ?`, in.User.ID).Scan(&old, &provider); err != nil {
		return err
	}
	if provider != "" || old != in.ExpectedSubject || strings.HasPrefix(strings.ToLower(old), "local:") || strings.HasPrefix(strings.ToLower(old), "entra:") {
		return ErrDirectoryConflict
	}
	d := in.Directory
	if err := checkEntraUserTarget(tx, d, in.ObjectID, false); err != nil {
		// Linking cannot restore an offboarded identity, so report the plain
		// conflict rather than the onboarding-only "restore it explicitly" text.
		if errors.Is(err, ErrEntraIdentityOffboarded) {
			return ErrDirectoryConflict
		}
		return err
	}
	subject := "entra:" + d.TenantID + ":" + in.ObjectID
	if err := revokeGitHubIdentityKeysTx(tx, in.Now, in.User.ID, old, subject); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE users SET subject = ?, identity_provider = 'entra', entra_cloud = ?, entra_tenant_id = ?,
		entra_object_id = ?, provisioned_by = 'migration', session_epoch = session_epoch + 1, updated_at = ? WHERE id = ?`,
		subject, d.Cloud, d.TenantID, in.ObjectID, in.Now, in.User.ID); err != nil {
		return err
	}
	in.Event.Details = map[string]any{"old_subject": old, "new_subject": subject}
	if err := saveEntraAudit(tx, in.Event); err != nil {
		return err
	}
	return tx.Commit()
}

func insertEntraDirectBinding(tx *storeTx, id string, grant DirectoryRoleGrant, now time.Time) error {
	_, err := tx.Exec(`INSERT INTO user_role_bindings (id, user_id, scope_type, scope_id, role, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(user_id, scope_type, scope_id, role) DO NOTHING`,
		grant.ID, id, grant.ScopeType, grant.ScopeID, grant.Role, now, now)
	return err
}

func directBindingsForEntraTx(tx *storeTx, id string) ([]DirectoryRoleGrant, error) {
	rows, err := tx.Query(`SELECT id, scope_type, COALESCE(scope_id, ''), role FROM user_role_bindings WHERE user_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	grants := []DirectoryRoleGrant{}
	for rows.Next() {
		var g DirectoryRoleGrant
		if err := rows.Scan(&g.ID, &g.ScopeType, &g.ScopeID, &g.Role); err != nil {
			return nil, err
		}
		grants = append(grants, g)
	}
	return grants, rows.Err()
}

func (s *SQLiteStore) MutateEntraDirectBindings(ctx context.Context, in EntraUserMutation) ([]DirectoryRoleGrant, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	id := in.User.ID
	if tx.dialect == storeDialectSQLite {
		if err := lockEntraGeneration(ctx, tx, in.Directory.Generation); err != nil {
			return nil, err
		}
	}
	var removals []DirectoryRoleGrant
	if len(in.Remove) != 0 {
		current, err := directBindingsForEntraTx(tx, id)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]DirectoryRoleGrant, len(current))
		for _, grant := range current {
			byID[grant.ID] = grant
		}
		for _, remove := range in.Remove {
			if grant, ok := byID[remove]; ok {
				removals = append(removals, grant)
			}
		}
	}
	if err := lockDirectoryGrantScopes(ctx, tx, append(slices.Clone(in.Add), removals...)); err != nil {
		return nil, err
	}
	if err := s.lockEntraAuthMutation(ctx, tx, in.Directory.Generation); err != nil {
		return nil, err
	}
	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return nil, err
	}
	actor, err := directoryActorGrants(ctx, tx, in.Directory, in.Actor, now)
	if err != nil {
		return nil, err
	}
	var found int
	if err := tx.QueryRow(`SELECT 1 FROM users WHERE id = ? AND ((identity_provider = 'entra' AND entra_cloud = ? AND entra_tenant_id = ?)
		OR (identity_provider = '' AND LOWER(TRIM(subject)) NOT LIKE 'entra:%' AND LOWER(TRIM(subject)) NOT LIKE 'local:%'))`,
		id, in.Directory.Cloud, in.Directory.TenantID).Scan(&found); err != nil {
		return nil, err
	}
	before, err := directBindingsForEntraTx(tx, id)
	if err != nil {
		return nil, err
	}
	check := func(grant DirectoryRoleGrant) error {
		allowed, err := actor.canGrant(tx, grant)
		if err == nil && !allowed {
			return ErrDirectoryForbidden
		}
		return err
	}
	byID := make(map[string]DirectoryRoleGrant, len(before))
	for _, grant := range before {
		byID[grant.ID] = grant
	}
	adminBefore, err := hasEntraAdministrator(tx, in.Directory, now)
	if err != nil {
		return nil, err
	}
	for _, remove := range in.Remove {
		grant, ok := byID[remove]
		if !ok {
			return nil, sql.ErrNoRows
		}
		if err := check(grant); err != nil {
			return nil, err
		}
		if grant.Role == "system_admin" && in.Actor.UserID == id {
			return nil, ErrDirectoryLastAdmin
		}
		if _, err := tx.Exec(`DELETE FROM user_role_bindings WHERE id = ? AND user_id = ?`, remove, id); err != nil {
			return nil, err
		}
	}
	for _, grant := range in.Add {
		if err := check(grant); err != nil {
			return nil, err
		}
		if err := insertEntraDirectBinding(tx, id, grant, in.Now); err != nil {
			return nil, err
		}
	}
	if adminBefore {
		adminAfter, err := hasEntraAdministrator(tx, in.Directory, now)
		if err != nil {
			return nil, err
		}
		if !adminAfter {
			return nil, ErrDirectoryLastAdmin
		}
	}
	after, err := directBindingsForEntraTx(tx, id)
	if err != nil {
		return nil, err
	}
	in.Event.Details = map[string]any{"before_grants": before, "after_grants": after}
	if err := saveEntraAudit(tx, in.Event); err != nil {
		return nil, err
	}
	visible := make([]DirectoryRoleGrant, 0, len(after))
	for _, grant := range after {
		allowed, err := actor.canGrant(tx, grant)
		if err != nil {
			return nil, err
		}
		if allowed {
			visible = append(visible, grant)
		}
	}
	return visible, tx.Commit()
}

func currentEntraDirectoryTx(tx interface{ QueryRow(string, ...any) *sql.Row }) (EntraDirectory, error) {
	var d EntraDirectory
	var raw string
	err := tx.QueryRow(`SELECT auth_json, generation FROM entra_auth_runtime WHERE id = 'current' AND security_config <> ''`).Scan(&raw, &d.Generation)
	if errors.Is(err, sql.ErrNoRows) {
		return d, nil
	}
	if err != nil {
		return d, err
	}
	var config struct {
		Cloud        string `json:"entra_cloud"`
		TenantID     string `json:"entra_tenant_id"`
		ClientID     string `json:"client_id"`
		GraphEnabled bool   `json:"graph_enabled"`
	}
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		return d, err
	}
	d.Cloud, d.TenantID, d.ClientID, d.GraphEnabled = config.Cloud, config.TenantID, config.ClientID, config.GraphEnabled
	return d, nil
}

func offboardEntraUser(tx authMutationTx, id string, now time.Time) error {
	var cloud, tenant, object string
	err := tx.QueryRow(`SELECT entra_cloud, entra_tenant_id, entra_object_id FROM users WHERE id = ? AND identity_provider = 'entra'`, id).
		Scan(&cloud, &tenant, &object)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO entra_offboarded_identities (cloud, tenant_id, object_id, offboarded_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(cloud, tenant_id, object_id) DO NOTHING`, cloud, tenant, object, now); err != nil {
		return err
	}
	for _, table := range []string{"entra_sessions", "user_directory_memberships", "user_directory_observations", "entra_graph_refreshes"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE user_id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

func deleteDirectoryScopeGrants(tx *storeTx, scope, id string, now time.Time) error {
	if id == "" {
		return nil
	}
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM directory_role_mapping_grants WHERE scope_type = ? AND scope_id = ?`, scope, id).Scan(&count); err != nil || count == 0 {
		return err
	}
	if _, err := tx.Exec(`UPDATE directory_role_mappings SET revision = revision + 1 WHERE id IN
		(SELECT mapping_id FROM directory_role_mapping_grants WHERE scope_type = ? AND scope_id = ?)`, scope, id); err != nil {
		return err
	}
	// Remember which mappings lose grants, so any left with none can be removed:
	// a mapping must hold at least one grant, and an empty one is invisible to
	// scoped admins (404) yet blocks them from mapping the same source again (409).
	rows, err := tx.Query(`SELECT DISTINCT mapping_id FROM directory_role_mapping_grants WHERE scope_type = ? AND scope_id = ?`, scope, id)
	if err != nil {
		return err
	}
	var affected []string
	for rows.Next() {
		var mappingID string
		if err := rows.Scan(&mappingID); err != nil {
			rows.Close()
			return err
		}
		affected = append(affected, mappingID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if _, err := tx.Exec(`DELETE FROM directory_role_mapping_grants WHERE scope_type = ? AND scope_id = ?`, scope, id); err != nil {
		return err
	}
	var emptied []string
	for _, mappingID := range affected {
		res, err := tx.Exec(`DELETE FROM directory_role_mappings WHERE id = ?
			AND NOT EXISTS (SELECT 1 FROM directory_role_mapping_grants WHERE mapping_id = ?)`, mappingID, mappingID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err == nil && n > 0 {
			emptied = append(emptied, mappingID)
		}
	}
	details := map[string]any{"grant_count": count}
	if len(emptied) > 0 {
		details["deleted_empty_mapping_ids"] = emptied
	}
	return saveEntraAudit(tx, &AuditEvent{ID: uuid.NewString(), Action: "auth.directory_mapping.scope_pruned", ActorType: "system", Status: "success",
		ResourceType: scope, ResourceID: id, CreatedAt: now, Details: details})
}
