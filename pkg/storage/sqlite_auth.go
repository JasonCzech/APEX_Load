package storage

// SQLite store — auth. Split from sqlite.go (same package, behavior-preserving).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	storageViewerRole       = "viewer"
	storageEditorRole       = "editor"
	storageProjectAdminRole = "project_admin"
	storageCIRunnerRole     = "ci_runner"
	storageSystemAdminRole  = "system_admin"
)

// ErrRoleScopeNotFound means a durable scoped grant references an ownership
// anchor that does not exist (or was deleted while the mutation was in flight).
// Callers may safely surface this as a validation/conflict error rather than an
// opaque storage failure.
var ErrRoleScopeNotFound = errors.New("role scope not found")

// ErrUserNotFound means a role-binding write lost its owning user (or was
// given an owner that never existed). PostgreSQL compatibility migrations do
// not retain schema-level foreign keys, so this invariant is enforced under an
// explicit row lock in the write transaction.
var ErrUserNotFound = errors.New("user not found")

func normalizeAuthorizationRole(role string) (string, error) {
	role = strings.ToLower(strings.TrimSpace(role))
	switch role {
	case storageViewerRole, storageEditorRole, storageProjectAdminRole, storageCIRunnerRole, storageSystemAdminRole:
		return role, nil
	case "":
		return "", errors.New("authorization role is required")
	default:
		return "", fmt.Errorf("unsupported authorization role %q", role)
	}
}

func normalizeAuthorizationRoles(roles []string) ([]string, error) {
	if roles == nil {
		return nil, nil
	}
	set := make(map[string]struct{}, len(roles))
	for _, role := range roles {
		normalized, err := normalizeAuthorizationRole(role)
		if err != nil {
			return nil, err
		}
		set[normalized] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for role := range set {
		out = append(out, role)
	}
	sort.Strings(out)
	return out, nil
}

func normalizeUserRoleBindingValues(binding *UserRoleBinding) error {
	if binding == nil {
		return errors.New("user role binding is required")
	}
	binding.ID = strings.TrimSpace(binding.ID)
	if binding.ID == "" {
		return errors.New("user role binding id is required")
	}
	binding.UserID = strings.TrimSpace(binding.UserID)
	if binding.UserID == "" {
		return errors.New("user role binding user id is required")
	}
	role, err := normalizeAuthorizationRole(binding.Role)
	if err != nil {
		return err
	}
	binding.Role = role
	binding.ScopeType = strings.ToLower(strings.TrimSpace(binding.ScopeType))
	binding.ScopeID = strings.TrimSpace(binding.ScopeID)
	switch binding.ScopeType {
	case "global":
		binding.ScopeID = ""
	case "project":
		if binding.ScopeID == "" {
			return errors.New("project role scope id is required")
		}
		binding.ScopeID = normalizeProjectID(binding.ScopeID)
	case "domain":
		if binding.ScopeID == "" {
			return errors.New("domain role scope id is required")
		}
		binding.ScopeID = normalizeDomainID(binding.ScopeID)
	case "application_repository":
		if binding.ScopeID == "" {
			return errors.New("application repository role scope id is required")
		}
	default:
		return fmt.Errorf("unsupported role scope type %q", binding.ScopeType)
	}
	return nil
}

func normalizeServiceAccountAuthorization(account *ServiceAccount) error {
	if account == nil {
		return errors.New("service account is required")
	}
	var err error
	account.GlobalRoles, err = normalizeAuthorizationRoles(account.GlobalRoles)
	if err != nil {
		return err
	}
	for label, scopedRoles := range map[string]map[string][]string{
		"project":                account.ProjectRoles,
		"domain":                 account.DomainRoles,
		"application repository": account.RepositoryRoles,
	} {
		for scopeID, roles := range scopedRoles {
			normalized, err := normalizeAuthorizationRoles(roles)
			if err != nil {
				return fmt.Errorf("%s %q roles: %w", label, strings.TrimSpace(scopeID), err)
			}
			scopedRoles[scopeID] = normalized
		}
	}
	return nil
}

func lockRoleScope(tx *storeTx, scopeType, scopeID string) error {
	return lockRoleScopeContext(context.Background(), tx, scopeType, scopeID)
}

func lockRoleScopeContext(ctx context.Context, tx *storeTx, scopeType, scopeID string) error {
	var table string
	switch scopeType {
	case "project":
		table = "projects"
	case "domain":
		table = "domains"
	case "application_repository":
		table = "application_repositories"
	default:
		return fmt.Errorf("unsupported role scope type %q", scopeType)
	}
	result, err := tx.ExecContext(ctx, `UPDATE `+table+` SET updated_at = updated_at WHERE id = ?`, scopeID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("%w: %s %q", ErrRoleScopeNotFound, scopeType, scopeID)
	}
	return nil
}

func normalizeAndLockUserRoleBindingScope(tx *storeTx, binding *UserRoleBinding) error {
	return normalizeAndLockUserRoleBindingScopeContext(context.Background(), tx, binding)
}

func normalizeAndLockUserRoleBindingScopeContext(ctx context.Context, tx *storeTx, binding *UserRoleBinding) error {
	if err := normalizeUserRoleBindingValues(binding); err != nil {
		return err
	}
	switch binding.ScopeType {
	case "global":
		return nil
	case "project":
	case "domain":
	case "application_repository":
	}
	return lockRoleScopeContext(ctx, tx, binding.ScopeType, binding.ScopeID)
}

func lockUserRoleBindingOwner(tx *storeTx, binding *UserRoleBinding) error {
	if binding == nil {
		return fmt.Errorf("user role binding is required")
	}
	binding.UserID = strings.TrimSpace(binding.UserID)
	if binding.UserID == "" {
		return fmt.Errorf("user role binding user id is required")
	}
	result, err := tx.Exec(`UPDATE users SET updated_at = updated_at WHERE id = ?`, binding.UserID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("%w: %q", ErrUserNotFound, binding.UserID)
	}
	return nil
}

func sortedGrantedScopeIDs(roles map[string][]string, normalize func(string) string) []string {
	ids := make([]string, 0, len(roles))
	for id, grantedRoles := range roles {
		if len(grantedRoles) == 0 {
			continue
		}
		id = normalize(id)
		if id != "" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// lockServiceAccountRoleScopes validates every embedded scoped grant and pairs
// the write with project/domain deletion. Lock order is deterministic across
// controllers so overlapping account edits cannot deadlock each other merely
// because JSON map iteration order differs.
func lockServiceAccountRoleScopes(tx *storeTx, accounts ...*ServiceAccount) error {
	domainRoles := map[string][]string{}
	repositoryRoles := map[string][]string{}
	projectRoles := map[string][]string{}
	for _, account := range accounts {
		if account == nil {
			continue
		}
		for id, roles := range account.DomainRoles {
			if len(roles) > 0 {
				domainRoles[id] = roles
			}
		}
		for id, roles := range account.RepositoryRoles {
			if len(roles) > 0 {
				repositoryRoles[id] = roles
			}
		}
		for id, roles := range account.ProjectRoles {
			if len(roles) > 0 {
				projectRoles[id] = roles
			}
		}
	}
	for _, id := range sortedGrantedScopeIDs(domainRoles, normalizeDomainID) {
		if err := lockRoleScope(tx, "domain", id); err != nil {
			return err
		}
	}
	for _, id := range sortedGrantedScopeIDs(repositoryRoles, strings.TrimSpace) {
		if err := lockRoleScope(tx, "application_repository", id); err != nil {
			return err
		}
	}
	for _, id := range sortedGrantedScopeIDs(projectRoles, normalizeProjectID) {
		if err := lockRoleScope(tx, "project", id); err != nil {
			return err
		}
	}
	return nil
}

func grantedScopeIDSet(roles map[string][]string, normalize func(string) string) map[string]struct{} {
	set := make(map[string]struct{}, len(roles))
	for id, grantedRoles := range roles {
		if len(grantedRoles) == 0 {
			continue
		}
		if id = normalize(id); id != "" {
			set[id] = struct{}{}
		}
	}
	return set
}

// lockServiceAccountRoleScopeTransition strictly validates every requested
// scope while best-effort locking scopes that are only being removed. The
// latter may already be absent in a legacy database; administrators must still
// be able to clean a dormant dangling grant instead of being permanently
// blocked by the invariant that the cleanup is trying to restore.
func lockServiceAccountRoleScopeTransition(tx *storeTx, current, next *ServiceAccount) error {
	type scopeTransition struct {
		scopeType string
		current   map[string]struct{}
		next      map[string]struct{}
	}
	transitions := []scopeTransition{
		{scopeType: "domain", current: grantedScopeIDSet(current.DomainRoles, normalizeDomainID), next: grantedScopeIDSet(next.DomainRoles, normalizeDomainID)},
		{scopeType: "application_repository", current: grantedScopeIDSet(current.RepositoryRoles, strings.TrimSpace), next: grantedScopeIDSet(next.RepositoryRoles, strings.TrimSpace)},
		{scopeType: "project", current: grantedScopeIDSet(current.ProjectRoles, normalizeProjectID), next: grantedScopeIDSet(next.ProjectRoles, normalizeProjectID)},
	}
	for _, transition := range transitions {
		union := make(map[string]struct{}, len(transition.current)+len(transition.next))
		for id := range transition.current {
			union[id] = struct{}{}
		}
		for id := range transition.next {
			union[id] = struct{}{}
		}
		ids := make([]string, 0, len(union))
		for id := range union {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			err := lockRoleScope(tx, transition.scopeType, id)
			_, required := transition.next[id]
			if err != nil && !(errors.Is(err, ErrRoleScopeNotFound) && !required) {
				return err
			}
		}
	}
	return nil
}

func (s *SQLiteStore) SaveServiceAccount(account *ServiceAccount) error {
	if account == nil {
		return fmt.Errorf("service account is required")
	}
	if err := normalizeServiceAccountAuthorization(account); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockServiceAccountRoleScopes(tx, account); err != nil {
		return err
	}
	if err := s.insertServiceAccount(tx, account); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) insertServiceAccount(tx authMutationTx, account *ServiceAccount) error {
	globalRolesJSON, err := json.Marshal(account.GlobalRoles)
	if err != nil {
		return err
	}
	projectRolesJSON, err := json.Marshal(account.ProjectRoles)
	if err != nil {
		return err
	}
	domainRolesJSON, err := json.Marshal(account.DomainRoles)
	if err != nil {
		return err
	}
	repositoryRolesJSON, err := json.Marshal(account.RepositoryRoles)
	if err != nil {
		return err
	}
	scopesJSON, err := json.Marshal(account.Scopes)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO service_accounts (id, name, description, owner_id, contact_email, key_hash, active, global_roles_json, project_roles_json, domain_roles_json, repository_roles_json, scopes_json, created_at, updated_at, last_used_at, expires_at, key_rotated_at, rotation_interval_days)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		account.ID,
		account.Name,
		account.Description,
		account.OwnerID,
		account.ContactEmail,
		account.KeyHash,
		s.boolValue(account.Active),
		string(globalRolesJSON),
		string(projectRolesJSON),
		string(domainRolesJSON),
		string(repositoryRolesJSON),
		string(scopesJSON),
		account.CreatedAt,
		account.UpdatedAt,
		account.LastUsedAt,
		account.ExpiresAt,
		account.KeyRotatedAt,
		account.RotationIntervalDays,
	)
	return err
}

// UpdateServiceAccountMetadata performs an optimistic metadata-only update.
// Keeping key_hash, key_rotated_at, and last_used_at out of this statement is
// intentional: a stale PATCH must never undo a concurrent rotation, restore a
// deleted credential, or roll back authentication telemetry.
func (s *SQLiteStore) UpdateServiceAccountMetadata(account *ServiceAccount, expectedUpdatedAt time.Time) (bool, error) {
	if account == nil {
		return false, fmt.Errorf("service account is required")
	}
	if err := normalizeServiceAccountAuthorization(account); err != nil {
		return false, err
	}
	globalRolesJSON, err := json.Marshal(account.GlobalRoles)
	if err != nil {
		return false, err
	}
	projectRolesJSON, err := json.Marshal(account.ProjectRoles)
	if err != nil {
		return false, err
	}
	domainRolesJSON, err := json.Marshal(account.DomainRoles)
	if err != nil {
		return false, err
	}
	repositoryRolesJSON, err := json.Marshal(account.RepositoryRoles)
	if err != nil {
		return false, err
	}
	scopesJSON, err := json.Marshal(account.Scopes)
	if err != nil {
		return false, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var currentProjectRolesJSON, currentDomainRolesJSON, currentRepositoryRolesJSON string
	if err := tx.QueryRow(`SELECT COALESCE(project_roles_json, ''), COALESCE(domain_roles_json, ''), COALESCE(repository_roles_json, '')
		FROM service_accounts WHERE id = ?`, account.ID).Scan(&currentProjectRolesJSON, &currentDomainRolesJSON, &currentRepositoryRolesJSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	currentScopes := &ServiceAccount{}
	for _, encoded := range []struct {
		label string
		raw   string
		into  *map[string][]string
	}{
		{label: "project", raw: currentProjectRolesJSON, into: &currentScopes.ProjectRoles},
		{label: "domain", raw: currentDomainRolesJSON, into: &currentScopes.DomainRoles},
		{label: "application repository", raw: currentRepositoryRolesJSON, into: &currentScopes.RepositoryRoles},
	} {
		if strings.TrimSpace(encoded.raw) == "" || strings.TrimSpace(encoded.raw) == "null" {
			continue
		}
		if err := json.Unmarshal([]byte(encoded.raw), encoded.into); err != nil {
			return false, fmt.Errorf("decode current service account %s roles: %w", encoded.label, err)
		}
	}
	// Lock both the persisted and requested scopes. A role-removal edit must
	// serialize with deletion of the old owner just as a role-addition edit does;
	// otherwise deletion cleanup could overwrite unrelated concurrent changes.
	if err := lockServiceAccountRoleScopeTransition(tx, currentScopes, account); err != nil {
		return false, err
	}
	result, err := tx.Exec(`UPDATE service_accounts SET
		name = ?, description = ?, owner_id = ?, contact_email = ?, active = ?,
		global_roles_json = ?, project_roles_json = ?, domain_roles_json = ?,
		repository_roles_json = ?, scopes_json = ?, updated_at = ?, expires_at = ?,
		rotation_interval_days = ?
		WHERE id = ? AND updated_at = ?`,
		account.Name,
		account.Description,
		account.OwnerID,
		account.ContactEmail,
		s.boolValue(account.Active),
		string(globalRolesJSON),
		string(projectRolesJSON),
		string(domainRolesJSON),
		string(repositoryRolesJSON),
		string(scopesJSON),
		account.UpdatedAt,
		account.ExpiresAt,
		account.RotationIntervalDays,
		account.ID,
		expectedUpdatedAt,
	)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	if err != nil || rows != 1 {
		return false, err
	}
	return true, tx.Commit()
}

func (s *SQLiteStore) GetServiceAccount(id string) (*ServiceAccount, error) {
	return s.getServiceAccountByQuery(serviceAccountSelectColumns()+` FROM service_accounts WHERE id = ?`, id)
}

func (s *SQLiteStore) GetServiceAccountByKeyHash(keyHash string) (*ServiceAccount, error) {
	return s.getServiceAccountByQuery(serviceAccountSelectColumns()+` FROM service_accounts WHERE key_hash = ?`, keyHash)
}

func serviceAccountSelectColumns() string {
	return `SELECT id, name, description, COALESCE(owner_id, ''), COALESCE(contact_email, ''), key_hash, active, global_roles_json, project_roles_json, COALESCE(domain_roles_json, ''), COALESCE(repository_roles_json, ''), COALESCE(scopes_json, ''), created_at, updated_at, last_used_at, expires_at, key_rotated_at, rotation_interval_days`
}

func (s *SQLiteStore) getServiceAccountByQuery(query string, args ...any) (*ServiceAccount, error) {
	var account ServiceAccount
	var active any
	var globalRolesJSON string
	var projectRolesJSON string
	var domainRolesJSON string
	var repositoryRolesJSON string
	var scopesJSON string
	var lastUsedAt sql.NullTime
	var expiresAt sql.NullTime
	var keyRotatedAt sql.NullTime
	var rotationIntervalDays sql.NullInt64
	err := s.db.QueryRow(query, args...).Scan(
		&account.ID,
		&account.Name,
		&account.Description,
		&account.OwnerID,
		&account.ContactEmail,
		&account.KeyHash,
		&active,
		&globalRolesJSON,
		&projectRolesJSON,
		&domainRolesJSON,
		&repositoryRolesJSON,
		&scopesJSON,
		&account.CreatedAt,
		&account.UpdatedAt,
		&lastUsedAt,
		&expiresAt,
		&keyRotatedAt,
		&rotationIntervalDays,
	)
	if err != nil {
		return nil, err
	}
	account.Active = sqlBool(active)
	if lastUsedAt.Valid {
		account.LastUsedAt = &lastUsedAt.Time
	}
	if expiresAt.Valid {
		account.ExpiresAt = &expiresAt.Time
	}
	if keyRotatedAt.Valid {
		account.KeyRotatedAt = &keyRotatedAt.Time
	}
	if rotationIntervalDays.Valid {
		account.RotationIntervalDays = int(rotationIntervalDays.Int64)
	}
	if err := json.Unmarshal([]byte(globalRolesJSON), &account.GlobalRoles); err != nil && strings.TrimSpace(globalRolesJSON) != "" {
		return nil, err
	}
	if err := json.Unmarshal([]byte(projectRolesJSON), &account.ProjectRoles); err != nil && strings.TrimSpace(projectRolesJSON) != "" {
		return nil, err
	}
	if err := json.Unmarshal([]byte(domainRolesJSON), &account.DomainRoles); err != nil && strings.TrimSpace(domainRolesJSON) != "" {
		return nil, err
	}
	if err := json.Unmarshal([]byte(repositoryRolesJSON), &account.RepositoryRoles); err != nil && strings.TrimSpace(repositoryRolesJSON) != "" {
		return nil, err
	}
	if err := json.Unmarshal([]byte(scopesJSON), &account.Scopes); err != nil && strings.TrimSpace(scopesJSON) != "" {
		return nil, err
	}
	if account.ProjectRoles == nil {
		account.ProjectRoles = map[string][]string{}
	}
	if account.DomainRoles == nil {
		account.DomainRoles = map[string][]string{}
	}
	if account.RepositoryRoles == nil {
		account.RepositoryRoles = map[string][]string{}
	}
	populateServiceAccountDerivedFields(&account)
	return &account, nil
}

func (s *SQLiteStore) ListServiceAccounts() ([]*ServiceAccount, error) {
	rows, err := s.db.Query(serviceAccountSelectColumns() + ` FROM service_accounts ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	accounts := []*ServiceAccount{}
	for rows.Next() {
		var account ServiceAccount
		var active any
		var globalRolesJSON string
		var projectRolesJSON string
		var domainRolesJSON string
		var repositoryRolesJSON string
		var scopesJSON string
		var lastUsedAt sql.NullTime
		var expiresAt sql.NullTime
		var keyRotatedAt sql.NullTime
		var rotationIntervalDays sql.NullInt64
		if err := rows.Scan(&account.ID, &account.Name, &account.Description, &account.OwnerID, &account.ContactEmail, &account.KeyHash, &active, &globalRolesJSON, &projectRolesJSON, &domainRolesJSON, &repositoryRolesJSON, &scopesJSON, &account.CreatedAt, &account.UpdatedAt, &lastUsedAt, &expiresAt, &keyRotatedAt, &rotationIntervalDays); err != nil {
			return nil, err
		}
		account.Active = sqlBool(active)
		if lastUsedAt.Valid {
			account.LastUsedAt = &lastUsedAt.Time
		}
		if expiresAt.Valid {
			account.ExpiresAt = &expiresAt.Time
		}
		if keyRotatedAt.Valid {
			account.KeyRotatedAt = &keyRotatedAt.Time
		}
		if rotationIntervalDays.Valid {
			account.RotationIntervalDays = int(rotationIntervalDays.Int64)
		}
		if err := json.Unmarshal([]byte(globalRolesJSON), &account.GlobalRoles); err != nil && strings.TrimSpace(globalRolesJSON) != "" {
			return nil, err
		}
		if err := json.Unmarshal([]byte(projectRolesJSON), &account.ProjectRoles); err != nil && strings.TrimSpace(projectRolesJSON) != "" {
			return nil, err
		}
		if err := json.Unmarshal([]byte(domainRolesJSON), &account.DomainRoles); err != nil && strings.TrimSpace(domainRolesJSON) != "" {
			return nil, err
		}
		if err := json.Unmarshal([]byte(repositoryRolesJSON), &account.RepositoryRoles); err != nil && strings.TrimSpace(repositoryRolesJSON) != "" {
			return nil, err
		}
		if err := json.Unmarshal([]byte(scopesJSON), &account.Scopes); err != nil && strings.TrimSpace(scopesJSON) != "" {
			return nil, err
		}
		if account.ProjectRoles == nil {
			account.ProjectRoles = map[string][]string{}
		}
		if account.DomainRoles == nil {
			account.DomainRoles = map[string][]string{}
		}
		if account.RepositoryRoles == nil {
			account.RepositoryRoles = map[string][]string{}
		}
		populateServiceAccountDerivedFields(&account)
		accounts = append(accounts, &account)
	}
	return accounts, rows.Err()
}

func (s *SQLiteStore) RotateServiceAccountKey(id string, keyHash string, updatedAt time.Time) error {
	_, err := s.db.Exec(`UPDATE service_accounts SET key_hash = ?, updated_at = ?, key_rotated_at = ? WHERE id = ?`, keyHash, updatedAt, updatedAt, id)
	return err
}

// RotateServiceAccountKeyIfUnchanged guarantees that a key returned to the
// caller is the credential that won the rotation race. A stale rotation cannot
// silently succeed after a concurrent rotation, metadata update, use update, or
// deletion.
func (s *SQLiteStore) RotateServiceAccountKeyIfUnchanged(id, keyHash string, expectedUpdatedAt, updatedAt time.Time) (bool, error) {
	result, err := s.db.Exec(`UPDATE service_accounts SET key_hash = ?, updated_at = ?, key_rotated_at = ? WHERE id = ? AND updated_at = ?`,
		keyHash, updatedAt, updatedAt, id, expectedUpdatedAt)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}

func populateServiceAccountDerivedFields(account *ServiceAccount) {
	if account == nil || account.RotationIntervalDays <= 0 {
		return
	}
	anchor := account.CreatedAt
	if account.KeyRotatedAt != nil {
		anchor = *account.KeyRotatedAt
	}
	due := anchor.AddDate(0, 0, account.RotationIntervalDays)
	account.RotationDueAt = &due
}

func (s *SQLiteStore) UpdateServiceAccountLastUsed(id string, lastUsedAt time.Time) error {
	// Authentication telemetry is not an administrative account mutation and
	// must not invalidate metadata/key-rotation CAS snapshots. Throttle the
	// durable timestamp to avoid turning every authenticated request into a
	// control-plane write while still keeping last-used reporting current.
	const writeInterval = time.Minute
	_, err := s.db.Exec(`UPDATE service_accounts SET last_used_at = ?
		WHERE id = ? AND (last_used_at IS NULL OR last_used_at < ?)`,
		lastUsedAt, id, lastUsedAt.Add(-writeInterval))
	return err
}

func (s *SQLiteStore) UpdateServiceAccountActive(id string, active bool, updatedAt time.Time) error {
	_, err := s.db.Exec(`UPDATE service_accounts SET active = ?, updated_at = ? WHERE id = ?`, s.boolValue(active), updatedAt, id)
	return err
}

func (s *SQLiteStore) DeleteServiceAccount(id string) error {
	_, err := s.db.Exec(`DELETE FROM service_accounts WHERE id = ?`, id)
	return err
}

func revokeGitHubIdentityKeysTx(tx interface {
	Exec(string, ...any) (sql.Result, error)
}, revokedAt time.Time, keys ...string) error {
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		if err := revokeGitHubConnectionTx(tx, key, revokedAt); err != nil {
			return err
		}
	}
	return nil
}

var ErrReservedEntraIdentity = errors.New("Entra identities require the Entra identity lifecycle")

func reservedEntraSubject(subject string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(subject)), "entra:")
}

func (s *SQLiteStore) SaveUser(user *User) error {
	return s.saveUser(context.Background(), nil, false, user)
}

func (s *SQLiteStore) SaveUserAtAuthGeneration(ctx context.Context, generation int64, entra bool, user *User) error {
	return s.saveUser(ctx, &generation, entra, user)
}

func (s *SQLiteStore) saveUser(ctx context.Context, generation *int64, entra bool, user *User) error {
	if user == nil {
		return fmt.Errorf("user is required")
	}
	user.Subject = strings.TrimSpace(user.Subject)
	if user.Subject == "" {
		return fmt.Errorf("user subject is required")
	}
	if reservedEntraSubject(user.Subject) || user.IdentityProvider == "entra" {
		return ErrReservedEntraIdentity
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if generation != nil {
		var err error
		if entra {
			err = s.lockEntraAuthMutation(ctx, tx, *generation)
		} else {
			err = s.lockLegacyScopedWrite(ctx, tx, *generation)
		}
		if err != nil {
			return err
		}
	}
	var currentSubject string
	lookupErr := tx.QueryRow(`SELECT subject FROM users WHERE id = ?`, user.ID).Scan(&currentSubject)
	if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
		return lookupErr
	}
	if errors.Is(lookupErr, sql.ErrNoRows) || strings.TrimSpace(currentSubject) != user.Subject {
		// Identity-keyed OAuth credentials must never transfer to a newly-created
		// principal or remain under a retired subject after rename. Fence all keys
		// in the same transaction as the user claim/update so an older callback
		// cannot repopulate them after this mutation returns.
		if err := revokeGitHubIdentityKeysTx(tx, time.Now().UTC(), user.ID, currentSubject, user.Subject); err != nil {
			return err
		}
	}
	result, err := tx.Exec(`INSERT INTO users (id, subject, email, display_name, active, created_at, updated_at, last_seen_at, disabled_at, session_epoch)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			subject=excluded.subject,
			email=excluded.email,
			display_name=excluded.display_name,
			active=excluded.active,
			updated_at=excluded.updated_at,
			last_seen_at=excluded.last_seen_at,
			disabled_at=excluded.disabled_at,
			session_epoch=CASE WHEN users.subject <> excluded.subject
				THEN users.session_epoch + 1
				ELSE CASE WHEN users.session_epoch > excluded.session_epoch
					THEN users.session_epoch ELSE excluded.session_epoch END
				END
			WHERE users.identity_provider <> 'entra' AND LOWER(TRIM(users.subject)) NOT LIKE 'entra:%'`,
		user.ID,
		user.Subject,
		user.Email,
		user.DisplayName,
		s.boolValue(user.Active),
		user.CreatedAt,
		user.UpdatedAt,
		user.LastSeenAt,
		user.DisabledAt,
		user.SessionEpoch,
	)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrReservedEntraIdentity
	}
	return tx.Commit()
}

func (s *SQLiteStore) UpdateUserIdentitySeen(id string, displayName string, email string, lastSeenAt time.Time, updatedAt time.Time) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("user id is required")
	}
	_, err := s.db.Exec(`UPDATE users
		SET display_name = ?, email = ?, last_seen_at = ?, updated_at = ?
		WHERE id = ?`,
		displayName, email, lastSeenAt, updatedAt, id)
	return err
}

func (s *SQLiteStore) UpdateLegacyUserIdentitySeen(ctx context.Context, generation int64, id, subject, displayName, email string, lastSeenAt, updatedAt time.Time) error {
	_, err := s.withGovernedAuthMutation(ctx, &generation, func(tx authMutationTx) (bool, error) {
		result, err := tx.Exec(`UPDATE users SET display_name = ?, email = ?, last_seen_at = ?, updated_at = ?
			WHERE id = ? AND subject = ? AND identity_provider <> 'entra'`, displayName, email, lastSeenAt, updatedAt, id, subject)
		if err != nil {
			return false, err
		}
		count, err := result.RowsAffected()
		if err == nil && count != 1 {
			err = ErrUserConcurrentChange
		}
		return count == 1, err
	})
	return err
}

func (s *SQLiteStore) SaveUserWithRoleBindings(user *User, bindings []*UserRoleBinding) error {
	return s.saveUserWithRoleBindings(context.Background(), nil, user, bindings)
}

func (s *SQLiteStore) SaveLegacyUserWithRoleBindings(ctx context.Context, generation int64, user *User, bindings []*UserRoleBinding) error {
	return s.saveUserWithRoleBindings(ctx, &generation, user, bindings)
}

func (s *SQLiteStore) saveUserWithRoleBindings(ctx context.Context, generation *int64, user *User, bindings []*UserRoleBinding) error {
	if user == nil {
		return fmt.Errorf("user is required")
	}
	user.Subject = strings.TrimSpace(user.Subject)
	if user.Subject == "" {
		return fmt.Errorf("user subject is required")
	}
	if reservedEntraSubject(user.Subject) || user.IdentityProvider == "entra" {
		return ErrReservedEntraIdentity
	}
	user.ID = strings.TrimSpace(user.ID)
	if user.ID == "" {
		return fmt.Errorf("user id is required")
	}
	scopes := make([]DirectoryRoleGrant, 0, len(bindings))
	for _, binding := range bindings {
		if err := normalizeUserRoleBindingValues(binding); err != nil {
			return err
		}
		if binding.UserID != user.ID {
			return fmt.Errorf("user role binding owner %q does not match user %q", binding.UserID, user.ID)
		}
		scopes = append(scopes, DirectoryRoleGrant{ScopeType: binding.ScopeType, ScopeID: binding.ScopeID})
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockDirectoryGrantScopes(ctx, tx, scopes); err != nil {
		return err
	}
	if generation != nil {
		if err := s.lockLegacyScopedWrite(ctx, tx, *generation); err != nil {
			return err
		}
	}
	var currentSubject string
	lookupErr := tx.QueryRow(`SELECT subject FROM users WHERE id = ?`, user.ID).Scan(&currentSubject)
	if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
		return lookupErr
	}
	if errors.Is(lookupErr, sql.ErrNoRows) || strings.TrimSpace(currentSubject) != user.Subject {
		if err := revokeGitHubIdentityKeysTx(tx, time.Now().UTC(), user.ID, currentSubject, user.Subject); err != nil {
			return err
		}
	}
	result, err := tx.Exec(`INSERT INTO users (id, subject, email, display_name, active, created_at, updated_at, last_seen_at, disabled_at, session_epoch)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			subject=excluded.subject,
			email=excluded.email,
			display_name=excluded.display_name,
			active=excluded.active,
			updated_at=excluded.updated_at,
			last_seen_at=excluded.last_seen_at,
			disabled_at=excluded.disabled_at,
			session_epoch=CASE WHEN users.subject <> excluded.subject
				THEN users.session_epoch + 1
				ELSE CASE WHEN users.session_epoch > excluded.session_epoch
					THEN users.session_epoch ELSE excluded.session_epoch END
				END
			WHERE users.identity_provider <> 'entra' AND LOWER(TRIM(users.subject)) NOT LIKE 'entra:%'`,
		user.ID,
		user.Subject,
		user.Email,
		user.DisplayName,
		s.boolValue(user.Active),
		user.CreatedAt,
		user.UpdatedAt,
		user.LastSeenAt,
		user.DisabledAt,
		user.SessionEpoch,
	)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrReservedEntraIdentity
	}
	for _, binding := range bindings {
		if binding == nil {
			return fmt.Errorf("user role binding is required")
		}
		if _, err := tx.Exec(`INSERT INTO user_role_bindings (id, user_id, scope_type, scope_id, role, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(user_id, scope_type, scope_id, role) DO UPDATE SET
				updated_at=excluded.updated_at`,
			binding.ID,
			binding.UserID,
			binding.ScopeType,
			binding.ScopeID,
			binding.Role,
			binding.CreatedAt,
			binding.UpdatedAt,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// BootstrapFirstAdmin atomically inserts the first user, its system-admin binding,
// and the bootstrap audit event only when the user table is still empty. The
// BEGIN IMMEDIATE lock closes the first-request race for SQLite/shared-DB
// controller deployments.
func (s *SQLiteStore) BootstrapFirstAdmin(user *User, binding *UserRoleBinding, event *AuditEvent) (bool, error) {
	return s.bootstrapFirstAdmin(context.Background(), nil, user, binding, event)
}

func (s *SQLiteStore) BootstrapLegacyFirstAdmin(ctx context.Context, generation int64, user *User, binding *UserRoleBinding, event *AuditEvent) (bool, error) {
	return s.bootstrapFirstAdmin(ctx, &generation, user, binding, event)
}

var errBootstrapAlreadyInitialized = errors.New("first-admin bootstrap requires an empty user table")

func (s *SQLiteStore) bootstrapFirstAdmin(ctx context.Context, generation *int64, user *User, binding *UserRoleBinding, event *AuditEvent) (bool, error) {
	if user == nil {
		return false, fmt.Errorf("user is required")
	}
	if binding == nil {
		return false, fmt.Errorf("user role binding is required")
	}
	if event == nil {
		return false, fmt.Errorf("audit event is required")
	}
	user.Subject = strings.TrimSpace(user.Subject)
	if user.Subject == "" {
		return false, fmt.Errorf("user subject is required")
	}
	user.ID = strings.TrimSpace(user.ID)
	if user.ID == "" {
		return false, fmt.Errorf("user id is required")
	}
	if err := normalizeUserRoleBindingValues(binding); err != nil {
		return false, err
	}
	if binding.UserID != user.ID {
		return false, fmt.Errorf("bootstrap role binding owner %q does not match user %q", binding.UserID, user.ID)
	}
	if binding.ScopeType != "global" || binding.Role != storageSystemAdminRole {
		return false, errors.New("bootstrap role binding must grant global system_admin")
	}
	granted, err := s.withGovernedAuthMutation(ctx, generation, func(tx authMutationTx) (bool, error) {
		var count int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
			return false, err
		}
		if count != 0 {
			return false, errBootstrapAlreadyInitialized
		}
		if err := revokeGitHubIdentityKeysTx(tx, time.Now().UTC(), user.ID, user.Subject); err != nil {
			return false, err
		}
		if _, err := tx.Exec(`INSERT INTO users (id, subject, email, display_name, active, created_at, updated_at, last_seen_at, disabled_at, session_epoch)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			user.ID,
			user.Subject,
			user.Email,
			user.DisplayName,
			s.boolValue(user.Active),
			user.CreatedAt,
			user.UpdatedAt,
			user.LastSeenAt,
			user.DisabledAt,
			user.SessionEpoch,
		); err != nil {
			return false, err
		}
		if _, err := tx.Exec(`INSERT INTO user_role_bindings (id, user_id, scope_type, scope_id, role, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
			binding.ID,
			binding.UserID,
			binding.ScopeType,
			binding.ScopeID,
			binding.Role,
			binding.CreatedAt,
			binding.UpdatedAt,
		); err != nil {
			return false, err
		}
		if err := saveEntraAudit(tx, event); err != nil {
			return false, err
		}
		return true, nil
	})
	if errors.Is(err, errBootstrapAlreadyInitialized) {
		return false, nil
	}
	return granted, err
}

func (s *SQLiteStore) GetUser(id string) (*User, error) {
	return s.getUserWithBindings(context.Background(), nil, `u.id = ?`, id)
}

func (s *SQLiteStore) GetUserBySubject(subject string) (*User, error) {
	return s.getUserWithBindings(context.Background(), nil, `u.subject = ?`, strings.TrimSpace(subject))
}

func (s *SQLiteStore) ListUsers(filter UserFilter) ([]*User, error) {
	return s.listUsers(context.Background(), s.db, filter)
}

func (s *SQLiteStore) listUsers(ctx context.Context, db statementRunner, filter UserFilter) ([]*User, error) {
	if filter.Limit <= 0 {
		filter.Limit = 100
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	query := strings.Builder{}
	query.WriteString(userSelectColumns() + ` FROM users WHERE 1 = 1`)
	args := []any{}
	if q := strings.TrimSpace(filter.Query); q != "" {
		query.WriteString(` AND (LOWER(subject) LIKE ? OR LOWER(email) LIKE ? OR LOWER(display_name) LIKE ? OR EXISTS (
			SELECT 1 FROM user_role_bindings b
			WHERE b.user_id = users.id
			  AND (LOWER(b.role) LIKE ? OR LOWER(b.scope_type) LIKE ? OR LOWER(COALESCE(b.scope_id, '')) LIKE ?)
		))`)
		like := "%" + strings.ToLower(q) + "%"
		args = append(args, like, like, like, like, like, like)
	}
	if filter.Active != nil {
		query.WriteString(` AND active = ?`)
		args = append(args, s.boolValue(*filter.Active))
	}
	if role := strings.ToLower(strings.TrimSpace(filter.Role)); role != "" {
		query.WriteString(` AND EXISTS (
			SELECT 1 FROM user_role_bindings b
			WHERE b.user_id = users.id AND LOWER(TRIM(b.role)) = ?
		)`)
		args = append(args, role)
	}
	if projectID := strings.TrimSpace(filter.ProjectID); projectID != "" {
		query.WriteString(` AND EXISTS (
			SELECT 1 FROM user_role_bindings b
			WHERE b.user_id = users.id AND LOWER(TRIM(b.scope_type)) = 'project' AND b.scope_id = ?
		)`)
		args = append(args, projectID)
	}
	if domainID := strings.TrimSpace(filter.DomainID); domainID != "" {
		query.WriteString(` AND EXISTS (
			SELECT 1 FROM user_role_bindings b
			WHERE b.user_id = users.id AND (
				(LOWER(TRIM(b.scope_type)) = 'domain' AND b.scope_id = ?)
				OR (LOWER(TRIM(b.scope_type)) = 'project' AND EXISTS (
					SELECT 1 FROM projects p WHERE p.id = b.scope_id AND p.domain_id = ?
				))
			)
		)`)
		args = append(args, domainID, domainID)
	}
	query.WriteString(` ORDER BY updated_at DESC, id ASC LIMIT ? OFFSET ?`)
	args = append(args, filter.Limit, filter.Offset)
	rows, err := db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, err
	}
	// Idempotent belt-and-braces: the explicit Close below is kept because it
	// surfaces the Close error, which a bare defer would discard. The defer
	// covers the paths that never reach it — an early return or a panic in a
	// scan helper. sql.Rows.Close is documented idempotent, so both can run.
	defer rows.Close()
	users := []*User{}
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	// One bindings read for the whole page (per setBasedReadBatchSize ids)
	// instead of one per user; each user's bindings keep ListUserRoleBindings'
	// order.
	userIDs := make([]string, len(users))
	for index, user := range users {
		userIDs[index] = user.ID
	}
	bindingsByUser, err := listUserRoleBindingsByUserIDs(ctx, db, userIDs)
	if err != nil {
		return nil, err
	}
	for _, user := range users {
		bindings := bindingsByUser[user.ID]
		if bindings == nil {
			bindings = []*UserRoleBinding{}
		}
		user.Bindings = bindings
	}
	return users, nil
}

func (s *SQLiteStore) CountUsers(filter UserFilter) (int, error) {
	query := strings.Builder{}
	query.WriteString(`SELECT COUNT(*) FROM users WHERE 1 = 1`)
	args := []any{}
	if q := strings.TrimSpace(filter.Query); q != "" {
		query.WriteString(` AND (LOWER(subject) LIKE ? OR LOWER(email) LIKE ? OR LOWER(display_name) LIKE ? OR EXISTS (
			SELECT 1 FROM user_role_bindings b
			WHERE b.user_id = users.id
			  AND (LOWER(b.role) LIKE ? OR LOWER(b.scope_type) LIKE ? OR LOWER(COALESCE(b.scope_id, '')) LIKE ?)
		))`)
		like := "%" + strings.ToLower(q) + "%"
		args = append(args, like, like, like, like, like, like)
	}
	if filter.Active != nil {
		query.WriteString(` AND active = ?`)
		args = append(args, s.boolValue(*filter.Active))
	}
	if role := strings.ToLower(strings.TrimSpace(filter.Role)); role != "" {
		query.WriteString(` AND EXISTS (
			SELECT 1 FROM user_role_bindings b
			WHERE b.user_id = users.id AND LOWER(TRIM(b.role)) = ?
		)`)
		args = append(args, role)
	}
	if projectID := strings.TrimSpace(filter.ProjectID); projectID != "" {
		query.WriteString(` AND EXISTS (
			SELECT 1 FROM user_role_bindings b
			WHERE b.user_id = users.id AND LOWER(TRIM(b.scope_type)) = 'project' AND b.scope_id = ?
		)`)
		args = append(args, projectID)
	}
	if domainID := strings.TrimSpace(filter.DomainID); domainID != "" {
		query.WriteString(` AND EXISTS (
			SELECT 1 FROM user_role_bindings b
			WHERE b.user_id = users.id AND (
				(LOWER(TRIM(b.scope_type)) = 'domain' AND b.scope_id = ?)
				OR (LOWER(TRIM(b.scope_type)) = 'project' AND EXISTS (
					SELECT 1 FROM projects p WHERE p.id = b.scope_id AND p.domain_id = ?
				))
			)
		)`)
		args = append(args, domainID, domainID)
	}
	var count int
	if err := s.db.QueryRow(query.String(), args...).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *SQLiteStore) UpdateUserActive(id string, active bool, updatedAt time.Time) error {
	return s.updateUserActiveTx(s.db, id, active, updatedAt)
}

func (s *SQLiteStore) updateUserActiveTx(tx authMutationTx, id string, active bool, updatedAt time.Time) error {
	var disabledAt any
	if !active {
		disabledAt = updatedAt
	}
	_, err := tx.Exec(`UPDATE users SET active = ?, updated_at = ?, disabled_at = ?,
		session_epoch = session_epoch + CASE WHEN identity_provider = 'entra' AND active = TRUE AND ? = FALSE THEN 1 ELSE 0 END WHERE id = ?`,
		s.boolValue(active), updatedAt, disabledAt, s.boolValue(active), id)
	return err
}

type authMutationTx interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

type authConnMutationTx struct {
	ctx     context.Context
	conn    *sql.Conn
	dialect storeDialect
}

type contextAuthMutationTx struct {
	ctx              context.Context
	storeTransaction *storeTx
}

func (tx contextAuthMutationTx) Exec(query string, args ...any) (sql.Result, error) {
	return tx.storeTransaction.ExecContext(tx.ctx, query, args...)
}

func (tx contextAuthMutationTx) QueryRow(query string, args ...any) *sql.Row {
	return tx.storeTransaction.QueryRowContext(tx.ctx, query, args...)
}

// authConnMutationTx runs statements on the connection that holds SQLite's
// BEGIN IMMEDIATE. It bypasses storeDB, so it applies the same rewrite and
// statement observation (query_observability.go) itself.
func (tx authConnMutationTx) Exec(query string, args ...any) (sql.Result, error) {
	return observedExecContext(tx.ctx, tx.conn, tx.dialect, rewriteSQL(query, tx.dialect), args...)
}

func (tx authConnMutationTx) QueryRow(query string, args ...any) *sql.Row {
	return observedQueryRowContext(tx.ctx, tx.conn, tx.dialect, rewriteSQL(query, tx.dialect), args...)
}

func (s *SQLiteStore) withAuthMutationLock(fn func(authMutationTx) (bool, error)) (bool, error) {
	return s.withAuthMutationLockContext(context.Background(), fn)
}

func (s *SQLiteStore) withAuthMutationLockContext(ctx context.Context, fn func(authMutationTx) (bool, error)) (bool, error) {
	if s.db.dialect == storeDialectSQLite {
		conn, err := s.db.db.Conn(ctx)
		if err != nil {
			return false, err
		}
		defer conn.Close()
		deadline := time.Now().Add(2 * time.Second)
		for {
			if _, err := observedExecContext(ctx, conn, storeDialectSQLite, `BEGIN IMMEDIATE`); err != nil {
				if strings.Contains(strings.ToLower(err.Error()), "database is locked") && time.Now().Before(deadline) {
					time.Sleep(10 * time.Millisecond)
					continue
				}
				return false, err
			}
			break
		}
		done := false
		defer func() {
			if !done {
				_, _ = observedExecContext(context.WithoutCancel(ctx), conn, storeDialectSQLite, `ROLLBACK`)
			}
		}()
		ok, err := fn(authConnMutationTx{ctx: ctx, conn: conn, dialect: s.db.dialect})
		if err != nil {
			return false, err
		}
		if _, err := observedExecContext(ctx, conn, storeDialectSQLite, `COMMIT`); err != nil {
			return false, err
		}
		done = true
		return ok, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if s.db.dialect == storeDialectPostgres {
		// OAuth completion takes the revocation lifecycle row before writing the
		// connection. Take table locks in that same order so offboarding/rename
		// cannot deadlock with an in-flight callback (revocation row -> connection
		// versus connection table -> revocation row).
		if err := lockAuthMutationTablesContext(ctx, tx); err != nil {
			return false, err
		}
	}
	ok, err := fn(contextAuthMutationTx{storeTransaction: tx, ctx: ctx})
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return ok, nil
}

func (s *SQLiteStore) authMutationTargetIsActiveGlobalAdmin(tx authMutationTx, userID string) (bool, error) {
	directory, err := currentEntraDirectoryTx(tx)
	if err != nil {
		return false, err
	}
	if directory.Generation != 0 {
		count, err := countEntraAdministrators(tx, directory, time.Now().UTC(), userID)
		return count > 0, err
	}
	var count int
	err = tx.QueryRow(`SELECT COUNT(*) FROM users u
		JOIN user_role_bindings b ON b.user_id = u.id
		WHERE u.id = ? AND u.active = ?
			  AND u.identity_provider <> 'entra' AND LOWER(TRIM(u.subject)) NOT LIKE 'entra:%'
		  AND LOWER(TRIM(b.scope_type)) = 'global'
		  AND LOWER(TRIM(b.role)) = ?`,
		userID, s.boolValue(true), storageSystemAdminRole).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func (s *SQLiteStore) authMutationActiveGlobalAdminCount(tx authMutationTx) (int, error) {
	directory, err := currentEntraDirectoryTx(tx)
	if err != nil {
		return 0, err
	}
	if directory.Generation != 0 {
		return countEntraAdministrators(tx, directory, time.Now().UTC(), "")
	}
	var count int
	err = tx.QueryRow(`SELECT COUNT(DISTINCT u.id) FROM users u
		JOIN user_role_bindings b ON b.user_id = u.id
		WHERE u.active = ?
			  AND u.identity_provider <> 'entra' AND LOWER(TRIM(u.subject)) NOT LIKE 'entra:%'
		  AND LOWER(TRIM(b.scope_type)) = 'global'
		  AND LOWER(TRIM(b.role)) = ?`,
		s.boolValue(true), storageSystemAdminRole).Scan(&count)
	return count, err
}

func (s *SQLiteStore) UpdateUserActiveGuardLastAdmin(id string, active bool, updatedAt time.Time) (bool, error) {
	if active {
		return true, s.UpdateUserActive(id, true, updatedAt)
	}
	return s.updateUserActiveGuardLastAdmin(context.Background(), nil, id, active, updatedAt)
}

func (s *SQLiteStore) UpdateLegacyUserActive(ctx context.Context, generation int64, id string, active bool, updatedAt time.Time) (bool, error) {
	return s.updateUserActiveGuardLastAdmin(ctx, &generation, id, active, updatedAt)
}

func (s *SQLiteStore) updateUserActiveGuardLastAdmin(ctx context.Context, generation *int64, id string, active bool, updatedAt time.Time) (bool, error) {
	return s.withGovernedAuthMutation(ctx, generation, func(tx authMutationTx) (bool, error) {
		if active {
			err := s.updateUserActiveTx(tx, id, true, updatedAt)
			return err == nil, err
		}
		isAdmin, err := s.authMutationTargetIsActiveGlobalAdmin(tx, id)
		if err != nil {
			return false, err
		}
		if isAdmin {
			count, err := s.authMutationActiveGlobalAdminCount(tx)
			if err != nil {
				return false, err
			}
			if count <= 1 {
				return false, nil
			}
		}
		err = s.updateUserActiveTx(tx, id, false, updatedAt)
		return err == nil, err
	})
}

// UpdateUserGuardLastAdmin updates only administrator-editable fields under the
// same serialization lock used by role/deletion mutations. It intentionally
// leaves last_seen_at and session_epoch untouched so a stale profile request
// cannot undo a concurrent login observation or session revocation.
func (s *SQLiteStore) UpdateUserGuardLastAdmin(user *User) (bool, error) {
	return s.updateUserGuardLastAdmin(context.Background(), nil, user, nil)
}

// ErrUserConcurrentChange reports that administrator-owned user fields changed
// since the caller loaded its snapshot. Session-epoch/last-seen-only maintenance
// is deliberately excluded from this comparison.
var ErrUserConcurrentChange = errors.New("user changed concurrently")

// UpdateUserGuardLastAdminIfUnchanged adds optimistic concurrency to the guarded
// administrator update without conflicting with concurrent last-seen/session
// maintenance that leaves identity/profile fields unchanged.
func (s *SQLiteStore) UpdateUserGuardLastAdminIfUnchanged(user *User, expected *User) (bool, error) {
	return s.updateUserGuardLastAdminIfUnchanged(context.Background(), nil, user, expected)
}

func (s *SQLiteStore) UpdateLegacyUserIfUnchanged(ctx context.Context, generation int64, user *User, expected *User) (bool, error) {
	return s.updateUserGuardLastAdminIfUnchanged(ctx, &generation, user, expected)
}

func (s *SQLiteStore) updateUserGuardLastAdminIfUnchanged(ctx context.Context, generation *int64, user *User, expected *User) (bool, error) {
	if expected == nil || user == nil || strings.TrimSpace(expected.ID) == "" || expected.ID != user.ID {
		return false, fmt.Errorf("matching current and expected users are required")
	}
	return s.updateUserGuardLastAdmin(ctx, generation, user, expected)
}

func (s *SQLiteStore) updateUserGuardLastAdmin(ctx context.Context, generation *int64, user *User, expected *User) (bool, error) {
	if user == nil {
		return false, fmt.Errorf("user is required")
	}
	user.Subject = strings.TrimSpace(user.Subject)
	if user.Subject == "" {
		return false, fmt.Errorf("user subject is required")
	}
	return s.withGovernedAuthMutation(ctx, generation, func(tx authMutationTx) (bool, error) {
		current, err := scanUser(tx.QueryRow(userSelectColumns()+` FROM users WHERE id = ?`, user.ID))
		if err != nil {
			if err == sql.ErrNoRows {
				return false, nil
			}
			return false, err
		}
		if !matchesExpectedUserProfile(current, expected) {
			return false, ErrUserConcurrentChange
		}
		isAdmin, err := s.authMutationTargetIsActiveGlobalAdmin(tx, user.ID)
		if err != nil {
			return false, err
		}
		makesAdminUnreachable := !user.Active || user.Subject != strings.TrimSpace(current.Subject)
		if isAdmin && current.Active && makesAdminUnreachable {
			count, err := s.authMutationActiveGlobalAdminCount(tx)
			if err != nil {
				return false, err
			}
			if count <= 1 {
				return false, nil
			}
		}
		return s.updateUserProfileTx(tx, current, user, time.Now().UTC())
	})
}

func matchesExpectedUserProfile(current, expected *User) bool {
	return expected == nil || (strings.TrimSpace(current.Subject) == strings.TrimSpace(expected.Subject) &&
		current.Email == expected.Email && current.DisplayName == expected.DisplayName &&
		current.Active == expected.Active && sameUserDisabledAt(current.DisabledAt, expected.DisabledAt))
}

func (s *SQLiteStore) updateUserProfileTx(tx authMutationTx, current, user *User, now time.Time) (bool, error) {
	if strings.TrimSpace(current.Subject) != user.Subject {
		if current.IdentityProvider == "entra" || reservedEntraSubject(current.Subject) || reservedEntraSubject(user.Subject) {
			return false, ErrReservedEntraIdentity
		}
		if err := revokeGitHubIdentityKeysTx(tx, now, user.ID, current.Subject, user.Subject); err != nil {
			return false, err
		}
	}
	result, err := tx.Exec(`UPDATE users SET subject = ?, email = ?, display_name = ?, active = ?, updated_at = ?, disabled_at = ?,
		session_epoch = session_epoch + CASE WHEN subject <> ? OR (identity_provider = 'entra' AND active = TRUE AND ? = FALSE) THEN 1 ELSE 0 END WHERE id = ?`,
		user.Subject, user.Email, user.DisplayName, s.boolValue(user.Active), user.UpdatedAt, user.DisabledAt, user.Subject, s.boolValue(user.Active), user.ID)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}

func sameUserDisabledAt(current, expected *time.Time) bool {
	if current == nil || expected == nil {
		return current == nil && expected == nil
	}
	return current.Equal(*expected)
}

func (s *SQLiteStore) CountActiveGlobalRoleHolders(role string) (int, error) {
	normalized := strings.ToLower(strings.TrimSpace(role))
	if normalized == "" {
		return 0, nil
	}
	if normalized == storageSystemAdminRole {
		directory, err := currentEntraDirectoryTx(s.db)
		if err != nil {
			return 0, err
		}
		if directory.Generation != 0 {
			return countEntraAdministrators(s.db, directory, time.Now().UTC(), "")
		}
	}
	var count int
	err := s.db.QueryRow(`SELECT COUNT(DISTINCT u.id) FROM users u
		JOIN user_role_bindings b ON b.user_id = u.id
		 WHERE u.active = ?
		   AND u.identity_provider <> 'entra' AND LOWER(TRIM(u.subject)) NOT LIKE 'entra:%'
		  AND LOWER(TRIM(b.scope_type)) = 'global'
		  AND LOWER(TRIM(b.role)) = ?`, s.boolValue(true), normalized).Scan(&count)
	if err != nil {
		return 0, err
	}
	return count, nil
}

func (s *SQLiteStore) BumpUserSessionEpoch(id string, updatedAt time.Time) (int, error) {
	return bumpUserSessionEpochTx(s.db, id, updatedAt)
}

func (s *SQLiteStore) BumpLegacyUserSessionEpoch(ctx context.Context, generation int64, id string, updatedAt time.Time) (int, error) {
	var epoch int
	_, err := s.withGovernedAuthMutation(ctx, &generation, func(tx authMutationTx) (bool, error) {
		var err error
		epoch, err = bumpUserSessionEpochTx(tx, id, updatedAt)
		return err == nil, err
	})
	return epoch, err
}

func bumpUserSessionEpochTx(tx authMutationTx, id string, updatedAt time.Time) (int, error) {
	if _, err := tx.Exec(`UPDATE users SET session_epoch = session_epoch + 1, updated_at = ? WHERE id = ?`, updatedAt.UTC(), id); err != nil {
		return 0, err
	}
	var epoch sql.NullInt64
	if err := tx.QueryRow(`SELECT COALESCE(session_epoch, 0) FROM users WHERE id = ?`, id).Scan(&epoch); err != nil {
		return 0, err
	}
	return int(epoch.Int64), nil
}

func (s *SQLiteStore) DeleteUser(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("user id is required")
	}
	_, err := s.withAuthMutationLock(func(tx authMutationTx) (bool, error) {
		err := deleteUserTx(tx, id, time.Now().UTC())
		return err == nil, err
	})
	return err
}

func deleteUserTx(tx authMutationTx, id string, now time.Time) error {
	var subject string
	if err := tx.QueryRow(`SELECT subject FROM users WHERE id = ?`, id).Scan(&subject); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := revokeGitHubIdentityKeysTx(tx, now, id, subject); err != nil {
		return err
	}
	if err := offboardEntraUser(tx, id, now); err != nil {
		return err
	}
	// Delete child bindings explicitly for compatibility with existing schemas.
	if _, err := tx.Exec(`DELETE FROM user_role_bindings WHERE user_id = ?`, id); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM users WHERE id = ?`, id)
	return err
}

func (s *SQLiteStore) DeleteUserGuardLastAdmin(id string) (bool, error) {
	return s.deleteUserGuardLastAdmin(context.Background(), nil, id)
}

func (s *SQLiteStore) DeleteLegacyUser(ctx context.Context, generation int64, id string) (bool, error) {
	return s.deleteUserGuardLastAdmin(ctx, &generation, id)
}

func (s *SQLiteStore) deleteUserGuardLastAdmin(ctx context.Context, generation *int64, id string) (bool, error) {
	return s.withGovernedAuthMutation(ctx, generation, func(tx authMutationTx) (bool, error) {
		isAdmin, err := s.authMutationTargetIsActiveGlobalAdmin(tx, id)
		if err != nil {
			return false, err
		}
		if isAdmin {
			count, err := s.authMutationActiveGlobalAdminCount(tx)
			if err != nil {
				return false, err
			}
			if count <= 1 {
				return false, nil
			}
		}
		err = deleteUserTx(tx, id, time.Now().UTC())
		return err == nil, err
	})
}

func (s *SQLiteStore) SaveUserRoleBinding(binding *UserRoleBinding) error {
	return s.saveUserRoleBinding(context.Background(), nil, binding)
}

func (s *SQLiteStore) SaveLegacyUserRoleBinding(ctx context.Context, generation int64, binding *UserRoleBinding) error {
	return s.saveUserRoleBinding(ctx, &generation, binding)
}

func (s *SQLiteStore) saveUserRoleBinding(ctx context.Context, generation *int64, binding *UserRoleBinding) error {
	if binding == nil {
		return fmt.Errorf("user role binding is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := normalizeAndLockUserRoleBindingScopeContext(ctx, tx, binding); err != nil {
		return err
	}
	if generation != nil {
		if err := s.lockLegacyScopedWrite(ctx, tx, *generation); err != nil {
			return err
		}
	}
	if err := lockUserRoleBindingOwner(tx, binding); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO user_role_bindings (id, user_id, scope_type, scope_id, role, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, scope_type, scope_id, role) DO UPDATE SET
			updated_at=excluded.updated_at`,
		binding.ID,
		binding.UserID,
		binding.ScopeType,
		binding.ScopeID,
		binding.Role,
		binding.CreatedAt,
		binding.UpdatedAt,
	)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) DeleteUserRoleBinding(id string) error {
	_, err := s.db.Exec(`DELETE FROM user_role_bindings WHERE id = ?`, id)
	return err
}

func (s *SQLiteStore) DeleteUserRoleBindingGuardLastAdmin(id string) (bool, error) {
	return s.deleteUserRoleBindingGuardLastAdmin(context.Background(), nil, id)
}

func (s *SQLiteStore) DeleteLegacyUserRoleBinding(ctx context.Context, generation int64, id string) (bool, error) {
	return s.deleteUserRoleBindingGuardLastAdmin(ctx, &generation, id)
}

func (s *SQLiteStore) deleteUserRoleBindingGuardLastAdmin(ctx context.Context, generation *int64, id string) (bool, error) {
	return s.withGovernedAuthMutation(ctx, generation, func(tx authMutationTx) (bool, error) {
		var userID, scopeType, role string
		var active any
		err := tx.QueryRow(`SELECT b.user_id, b.scope_type, b.role, u.active
			FROM user_role_bindings b
			JOIN users u ON u.id = b.user_id
			WHERE b.id = ?`, id).Scan(&userID, &scopeType, &role, &active)
		if err != nil {
			if err == sql.ErrNoRows {
				return true, nil
			}
			return false, err
		}
		if sqlBool(active) && strings.TrimSpace(scopeType) == "global" && strings.EqualFold(strings.TrimSpace(role), storageSystemAdminRole) {
			count, err := s.authMutationActiveGlobalAdminCount(tx)
			if err != nil {
				return false, err
			}
			if count <= 1 {
				return false, nil
			}
		}
		_, err = tx.Exec(`DELETE FROM user_role_bindings WHERE id = ?`, id)
		return err == nil, err
	})
}

// userRoleBindingColumns are the columns ListUserRoleBindings reads, in
// scanUserRoleBinding's order.
const userRoleBindingColumns = `id, user_id, scope_type, COALESCE(scope_id, ''), role, created_at, updated_at`

func (s *SQLiteStore) ListUserRoleBindings(userID string) ([]*UserRoleBinding, error) {
	rows, err := s.db.Query(`SELECT `+userRoleBindingColumns+` FROM user_role_bindings WHERE user_id = ? ORDER BY scope_type, scope_id, role`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bindings := []*UserRoleBinding{}
	for rows.Next() {
		binding, err := scanUserRoleBinding(rows)
		if err != nil {
			return nil, err
		}
		bindings = append(bindings, binding)
	}
	return bindings, rows.Err()
}

// listUserRoleBindingsByUserIDs returns, for each id, what ListUserRoleBindings
// returns for it, in one statement per setBasedReadBatchSize ids. Ordering by
// user_id first leaves each user's bindings in ListUserRoleBindings' order. A
// user with no bindings is absent from the map.
func listUserRoleBindingsByUserIDs(ctx context.Context, db statementRunner, userIDs []string) (map[string][]*UserRoleBinding, error) {
	out := make(map[string][]*UserRoleBinding)
	err := forEachIDBatch(userIDs, func(_ []string, args []any, placeholders string) error {
		rows, err := db.QueryContext(ctx, `SELECT `+userRoleBindingColumns+` FROM user_role_bindings WHERE user_id IN (`+placeholders+`) ORDER BY user_id, scope_type, scope_id, role`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			binding, err := scanUserRoleBinding(rows)
			if err != nil {
				return err
			}
			out[binding.UserID] = append(out[binding.UserID], binding)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func scanUserRoleBinding(scanner userScanner) (*UserRoleBinding, error) {
	var binding UserRoleBinding
	if err := scanner.Scan(&binding.ID, &binding.UserID, &binding.ScopeType, &binding.ScopeID, &binding.Role, &binding.CreatedAt, &binding.UpdatedAt); err != nil {
		return nil, err
	}
	return &binding, nil
}

func userSelectColumns() string {
	return `SELECT id, subject, COALESCE(email, ''), COALESCE(display_name, ''), active, created_at, updated_at, last_seen_at, disabled_at, COALESCE(session_epoch, 0), identity_provider, entra_cloud, entra_tenant_id, entra_object_id, user_principal_name, provisioned_by`
}

// userWithBindingsSelect reads a user and its role bindings in one statement:
// the userSelectColumns columns qualified by u, then the userRoleBindingColumns
// columns qualified by b. The LEFT JOIN keeps a user with no binding as one row
// whose binding columns are NULL. Callers add a WHERE on a unique users column
// (u.id or u.subject) and userWithBindingsOrder.
const userWithBindingsSelect = `SELECT u.id, u.subject, COALESCE(u.email, ''), COALESCE(u.display_name, ''), u.active, u.created_at, u.updated_at, u.last_seen_at, u.disabled_at, COALESCE(u.session_epoch, 0),
	u.identity_provider, u.entra_cloud, u.entra_tenant_id, u.entra_object_id, u.user_principal_name, u.provisioned_by,
	b.id, b.user_id, b.scope_type, COALESCE(b.scope_id, ''), b.role, b.created_at, b.updated_at
	FROM users u
	LEFT JOIN user_role_bindings b ON b.user_id = u.id`

// userWithBindingsOrder is ListUserRoleBindings' order over the joined rows.
const userWithBindingsOrder = ` ORDER BY b.scope_type, b.scope_id, b.role`

// userBindingLimit caps how many bindings getUserWithBindings accepts; err is
// returned when a user has more than max.
type userBindingLimit struct {
	max int
	err error
}

// getUserWithBindings returns the user matching where together with its role
// bindings, as reading the user row and then ListUserRoleBindings would, but in
// one statement. It is not cached: every call reads the current bindings, so a
// revoked binding stops authorizing on the next request. A missing user is
// sql.ErrNoRows; a user with no bindings has an empty, non-nil Bindings.
func (s *SQLiteStore) getUserWithBindings(ctx context.Context, limit *userBindingLimit, where string, args ...any) (*User, error) {
	rows, err := s.db.QueryContext(ctx, userWithBindingsSelect+` WHERE `+where+userWithBindingsOrder, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var user *User
	bindings := []*UserRoleBinding{}
	userColumns := len((&userScanTarget{}).dest())
	for rows.Next() {
		// First pass: the user columns, and b.user_id as the binding sentinel.
		// user_id is NOT NULL, so NULL there means the LEFT JOIN found no
		// binding; any other binding column may be NULL only in a corrupt row,
		// which the second pass rejects.
		var target userScanTarget
		var bindingUserID sql.NullString
		dest := append(target.dest(), new(any), &bindingUserID, new(any), new(any), new(any), new(any), new(any))
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		if user == nil {
			user = target.result()
		}
		if !bindingUserID.Valid {
			continue
		}
		if limit != nil && len(bindings) >= limit.max {
			return nil, limit.err
		}
		// Second pass over the same row: the binding columns into the
		// non-nullable types scanUserRoleBinding uses, so a NULL id, scope_type,
		// role or timestamp fails the lookup as ListUserRoleBindings does.
		var binding UserRoleBinding
		dest = make([]any, 0, userColumns+7)
		for range userColumns {
			dest = append(dest, new(any))
		}
		dest = append(dest, &binding.ID, &binding.UserID, &binding.ScopeType, &binding.ScopeID, &binding.Role, &binding.CreatedAt, &binding.UpdatedAt)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		bindings = append(bindings, &binding)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if user == nil {
		return nil, sql.ErrNoRows
	}
	user.Bindings = bindings
	return user, nil
}

// userScanTarget holds the userSelectColumns scan destinations, so the same
// decoding serves a users row and the user half of a joined row.
type userScanTarget struct {
	user         User
	active       any
	lastSeenAt   sql.NullTime
	disabledAt   sql.NullTime
	sessionEpoch sql.NullInt64
}

func (t *userScanTarget) dest() []any {
	return []any{&t.user.ID, &t.user.Subject, &t.user.Email, &t.user.DisplayName, &t.active, &t.user.CreatedAt, &t.user.UpdatedAt, &t.lastSeenAt, &t.disabledAt, &t.sessionEpoch, &t.user.IdentityProvider, &t.user.EntraCloud, &t.user.EntraTenantID, &t.user.EntraObjectID, &t.user.UserPrincipalName, &t.user.ProvisionedBy}
}

func (t *userScanTarget) result() *User {
	user := t.user
	user.Active = sqlBool(t.active)
	if t.sessionEpoch.Valid {
		user.SessionEpoch = int(t.sessionEpoch.Int64)
	}
	if t.lastSeenAt.Valid {
		lastSeenAt := t.lastSeenAt.Time
		user.LastSeenAt = &lastSeenAt
	}
	if t.disabledAt.Valid {
		disabledAt := t.disabledAt.Time
		user.DisabledAt = &disabledAt
	}
	return &user
}

func scanUser(scanner userScanner) (*User, error) {
	var target userScanTarget
	if err := scanner.Scan(target.dest()...); err != nil {
		return nil, err
	}
	return target.result(), nil
}

func (s *SQLiteStore) SaveAuditEvent(event *AuditEvent) error {
	return s.SaveAuditEventContext(context.Background(), event)
}

func (s *SQLiteStore) SaveAuditEventContext(ctx context.Context, event *AuditEvent) error {
	query, args, err := auditEventInsert(event)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, query, args...)
	return err
}

func (s *SQLiteStore) SaveLegacySignInAudit(ctx context.Context, generation int64, event *AuditEvent) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	bound := contextAuthMutationTx{ctx: ctx, storeTransaction: tx}
	if err := lockLegacyAuthGeneration(bound, generation); err != nil {
		return err
	}
	if err := saveEntraAudit(bound, event); err != nil {
		return err
	}
	return tx.Commit()
}

// auditEventInsert is the statement and arguments that store one audit event,
// shared by SaveAuditEvent and writers that record the event inside their own
// transaction (RepairOrphans).
func auditEventInsert(event *AuditEvent) (string, []any, error) {
	if event == nil {
		return "", nil, fmt.Errorf("audit event is required")
	}
	detailsJSON, err := json.Marshal(event.Details)
	if err != nil {
		return "", nil, err
	}
	return `INSERT INTO audit_events (id, action, actor_type, actor_subject, actor_display_name, project_id, domain_id, resource_type, resource_id, status, details_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, []any{
			event.ID,
			event.Action,
			event.ActorType,
			event.ActorSubject,
			event.ActorDisplayName,
			event.ProjectID,
			event.DomainID,
			event.ResourceType,
			event.ResourceID,
			event.Status,
			string(detailsJSON),
			event.CreatedAt,
		}, nil
}

// auditRetentionBatchRows bounds each retention DELETE statement, so a prune
// of a long-neglected log holds its locks, and writes its WAL or undo, in
// slices instead of one statement over every expired row.
const auditRetentionBatchRows = 5000

// auditRetentionTables are the tables retention prunes, in the order each
// batch deletes from them.
var auditRetentionTables = []insertSeqTable{objectActivityTable, auditEventsTable}

// auditRetentionBoundQuery reads the created_at of the
// auditRetentionBatchRows-th oldest row of table created before the bound
// cutoff. SQLite returns the stored text, so binding it back compares with
// the stored values exactly, whatever text form wrote them.
func auditRetentionBoundQuery(dialect storeDialect, table insertSeqTable) string {
	column := "created_at"
	if dialect != storeDialectPostgres {
		column = "CAST(created_at AS TEXT)"
	}
	return `SELECT ` + column + ` FROM ` + string(table) + ` WHERE created_at < ? ORDER BY created_at LIMIT 1 OFFSET ` + strconv.Itoa(auditRetentionBatchRows-1)
}

// auditRetentionDeleteStatement deletes the rows of table created before the
// cutoff and before each of bounds further created_at bounds, all bound in
// that order. With tie set it deletes instead the oldest
// auditRetentionBatchRows of the rows created before the cutoff and at or
// before each bound, oldest first in the order the history lists them.
func auditRetentionDeleteStatement(dialect storeDialect, table insertSeqTable, bounds int, tie bool) string {
	if !tie {
		return `DELETE FROM ` + string(table) + ` WHERE created_at < ?` + strings.Repeat(` AND created_at < ?`, bounds)
	}
	key := "rowid"
	if dialect == storeDialectPostgres {
		key = "id"
	}
	return `DELETE FROM ` + string(table) + ` WHERE ` + key + ` IN (SELECT ` + key + ` FROM ` + string(table) +
		` WHERE created_at < ?` + strings.Repeat(` AND created_at <= ?`, bounds) + ` ORDER BY ` + dialect.oldestFirst("") +
		` LIMIT ` + strconv.Itoa(auditRetentionBatchRows) + `)`
}

// DeleteAuditEventsBefore prunes the object activity timeline and the audit log
// to the same cutoff in batches, oldest first, checking ctx between batches.
// Each batch is one transaction with one time bound for both tables: the
// cutoff, or the created_at of either table's 5,000th-oldest expired row when
// that is earlier. It deletes the rows older than the bound from each table
// (activity first, then audit), at most auditRetentionBatchRows per
// statement, so between batches and after a failure both tables are pruned
// to the same instant and no remaining row of either is older than a deleted
// one. When rows sharing the bound's created_at are the oldest left, so there
// is nothing older to delete, the batch deletes the oldest
// auditRetentionBatchRows rows at or before the bound from each table
// instead. Batches committed before a failure stay deleted, and the next prune
// resumes from the oldest row left. It returns the number of audit rows
// removed, including those of committed batches when it also returns an
// error.
func (s *SQLiteStore) DeleteAuditEventsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	cutoff = cutoff.UTC()
	var pruned int64
	for {
		if err := ctx.Err(); err != nil {
			return pruned, err
		}
		audit, more, err := s.deleteAuditRetentionBatch(cutoff)
		if err != nil {
			return pruned, err
		}
		pruned += audit
		if !more {
			return pruned, nil
		}
	}
}

// deleteAuditRetentionBatch runs one retention transaction. It returns the
// audit rows it deleted and whether a table had more expired rows than one
// batch takes, so another batch is due.
func (s *SQLiteStore) deleteAuditRetentionBatch(cutoff time.Time) (int64, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	var bounds []any
	for _, table := range auditRetentionTables {
		var bound any
		var err error
		if s.db.dialect == storeDialectPostgres {
			var at time.Time
			err = tx.QueryRow(auditRetentionBoundQuery(s.db.dialect, table), cutoff).Scan(&at)
			bound = at
		} else {
			var text string
			err = tx.QueryRow(auditRetentionBoundQuery(s.db.dialect, table), cutoff).Scan(&text)
			bound = text
		}
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, false, err
		}
		bounds = append(bounds, bound)
	}
	args := append([]any{cutoff}, bounds...)
	deleteFromEach := func(tie bool) ([]int64, error) {
		deleted := make([]int64, len(auditRetentionTables))
		for i, table := range auditRetentionTables {
			result, err := tx.Exec(auditRetentionDeleteStatement(s.db.dialect, table, len(bounds), tie), args...)
			if err != nil {
				return nil, err
			}
			if deleted[i], err = result.RowsAffected(); err != nil {
				return nil, err
			}
		}
		return deleted, nil
	}
	deleted, err := deleteFromEach(false)
	if err != nil {
		return 0, false, err
	}
	if len(bounds) > 0 && deleted[0] == 0 && deleted[1] == 0 {
		// The oldest rows left share the bound's created_at.
		if deleted, err = deleteFromEach(true); err != nil {
			return 0, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return deleted[1], len(bounds) > 0, nil
}

// ListAuditEvents lists audit events newest first. With AfterID set it
// resumes after that event (keyset paging) and Offset counts from there.
func (s *SQLiteStore) ListAuditEvents(filter AuditEventFilter) ([]*AuditEvent, error) {
	query, args, found, err := s.auditEventsListQuery(filter)
	if err != nil {
		return nil, err
	}
	if !found {
		return []*AuditEvent{}, nil
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []*AuditEvent{}
	for rows.Next() {
		var event AuditEvent
		var detailsJSON string
		if err := rows.Scan(&event.ID, &event.Action, &event.ActorType, &event.ActorSubject, &event.ActorDisplayName, &event.ProjectID, &event.DomainID, &event.ResourceType, &event.ResourceID, &event.Status, &detailsJSON, &event.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(detailsJSON), &event.Details); err != nil && strings.TrimSpace(detailsJSON) != "" {
			return nil, err
		}
		events = append(events, &event)
	}
	return events, rows.Err()
}

// auditEventsListQuery is the statement ListAuditEvents runs for filter;
// found is false when filter.AfterID names no event, so the list is empty.
func (s *SQLiteStore) auditEventsListQuery(filter AuditEventFilter) (query string, args []any, found bool, err error) {
	if filter.Limit <= 0 {
		filter.Limit = 100
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	where, args := buildAuditEventFilterWhere(filter)
	var statement strings.Builder
	statement.WriteString(`SELECT id, action, actor_type, actor_subject, actor_display_name, COALESCE(project_id, ''), COALESCE(domain_id, ''), resource_type, resource_id, status, details_json, created_at FROM audit_events`)
	statement.WriteString(where)
	if after := strings.TrimSpace(filter.AfterID); after != "" {
		predicate, cursorArgs, found, err := s.listedAfter(auditEventsTable, after, where, args)
		if err != nil || !found {
			return "", nil, false, err
		}
		statement.WriteString(` AND ` + predicate)
		args = append(args, cursorArgs...)
	}
	statement.WriteString(` ORDER BY ` + s.db.dialect.newestFirst("") + ` LIMIT ? OFFSET ?`)
	args = append(args, filter.Limit, filter.Offset)
	return statement.String(), args, true, nil
}

func (s *SQLiteStore) CountAuditEvents(filter AuditEventFilter) (int, error) {
	where, args := buildAuditEventFilterWhere(filter)
	query := `SELECT COUNT(*) FROM audit_events` + where
	var count int
	if err := s.db.QueryRow(query, args...).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func buildAuditEventFilterWhere(filter AuditEventFilter) (string, []any) {
	query := strings.Builder{}
	query.WriteString(` WHERE 1 = 1`)
	args := make([]any, 0, 8)
	appendFilter := func(column string, value string) {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return
		}
		query.WriteString(` AND ` + column + ` = ?`)
		args = append(args, trimmed)
	}
	if filter.FleetOnly {
		query.WriteString(` AND (action LIKE 'fleet.%' OR action LIKE 'generator.%' OR action LIKE 'provisioning.%' OR resource_type IN ('fleet_alert', 'fleet_pool', 'generator', 'provisioning_request', 'provisioning_operation'))`)
	}
	appendFilter("action", filter.Action)
	appendFilter("actor_type", filter.ActorType)
	appendFilter("actor_subject", filter.ActorSubject)
	appendFilter("project_id", filter.ProjectID)
	appendFilter("domain_id", filter.DomainID)
	appendFilter("resource_type", filter.ResourceType)
	appendFilter("resource_id", filter.ResourceID)
	appendFilter("status", filter.Status)
	if filter.ProjectIDs != nil {
		placeholders := make([]string, 0, len(filter.ProjectIDs))
		for _, id := range filter.ProjectIDs {
			trimmed := strings.TrimSpace(id)
			if trimmed == "" {
				continue
			}
			placeholders = append(placeholders, "?")
			args = append(args, trimmed)
		}
		if len(placeholders) == 0 {
			// A non-nil-but-all-blank allow-list means "no authorized projects":
			// match nothing rather than degrading to an unfiltered read.
			query.WriteString(` AND 1 = 0`)
		} else {
			query.WriteString(` AND project_id IN (` + strings.Join(placeholders, ", ") + `)`)
		}
	}
	if filter.CreatedAfter != nil {
		query.WriteString(` AND created_at >= ?`)
		args = append(args, *filter.CreatedAfter)
	}
	if filter.CreatedBefore != nil {
		query.WriteString(` AND created_at <= ?`)
		args = append(args, *filter.CreatedBefore)
	}
	return query.String(), args
}
