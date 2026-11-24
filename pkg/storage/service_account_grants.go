package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Service-account grants are rows (data-model remediation WP4.11): each role
// on one scope is a service_account_role_bindings row, and the API scopes are
// service_account_scopes rows in the order they were saved. ServiceAccount
// keeps its map/list shape, so the API and every authorizer read the same
// struct they read when the grants were JSON columns.

const (
	serviceAccountScopeGlobal     = "global"
	serviceAccountScopeProject    = "project"
	serviceAccountScopeDomain     = "domain"
	serviceAccountScopeRepository = "application_repository"
)

// serviceAccountColumns are the account columns of every arm of
// serviceAccountWithGrantsQuery, named so its ORDER BY can use them.
const serviceAccountColumns = `sa.id AS id, sa.name AS name, sa.description AS description, COALESCE(sa.owner_id, '') AS owner_id,
	COALESCE(sa.contact_email, '') AS contact_email, sa.key_hash AS key_hash, sa.active AS active,
	sa.created_at AS created_at, sa.updated_at AS updated_at, sa.last_used_at AS last_used_at, sa.expires_at AS expires_at,
	sa.key_rotated_at AS key_rotated_at, sa.rotation_interval_days AS rotation_interval_days`

// serviceAccountWithGrantsQuery reads the service accounts matching where (a
// predicate on sa, "" for all) and their grants in one statement, so a reader
// never pairs one committed version of the account row with another version
// of its grants. It is a UNION ALL of three arms, each filtered by where: the
// account row alone (grant_kind NULL), one row per role binding and one row
// per API scope. Filtering every arm lets both engines find the account by
// its own key and then its grants by the (service_account_id, ...) primary
// keys, instead of reading every account's grant rows on each lookup (the
// per-request API-key path). Callers pass the where arguments once per arm
// (serviceAccountWithGrantsArgs). order names result columns and must end
// with serviceAccountGrantOrder.
func serviceAccountWithGrantsQuery(where, order string) string {
	filter := ""
	if where != "" {
		filter = ` WHERE ` + where
	}
	return `SELECT ` + serviceAccountColumns + `,
	CAST(NULL AS TEXT) AS grant_kind, '' AS scope_type, '' AS scope_id, '' AS grant_value, 0 AS grant_ordinal
	FROM service_accounts sa` + filter + `
	UNION ALL
	SELECT ` + serviceAccountColumns + `, 'role', b.scope_type, b.scope_id, b.role, 0
	FROM service_accounts sa JOIN service_account_role_bindings b ON b.service_account_id = sa.id` + filter + `
	UNION ALL
	SELECT ` + serviceAccountColumns + `, 'scope', '', '', s.scope, s.ordinal
	FROM service_accounts sa JOIN service_account_scopes s ON s.service_account_id = sa.id` + filter + `
	ORDER BY ` + order
}

// serviceAccountWithGrantsArgs repeats the where arguments for each arm of
// serviceAccountWithGrantsQuery.
func serviceAccountWithGrantsArgs(args []any) []any {
	out := make([]any, 0, 3*len(args))
	for range 3 {
		out = append(out, args...)
	}
	return out
}

// serviceAccountGrantOrder keeps an account's rows together after the
// caller's account order and puts its API scopes in their saved order. The
// account-only row (grant_kind NULL) sorts first on SQLite and last on
// PostgreSQL; the reader accepts either.
const serviceAccountGrantOrder = `id, grant_kind, grant_ordinal, scope_type, scope_id, grant_value`

type serviceAccountQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// queryServiceAccountsWithGrants returns the accounts matching where, in
// order (which must end with serviceAccountGrantOrder), each with its grants.
func queryServiceAccountsWithGrants(ctx context.Context, q serviceAccountQueryer, where, order string, args ...any) ([]*ServiceAccount, error) {
	rows, err := q.QueryContext(ctx, serviceAccountWithGrantsQuery(where, order), serviceAccountWithGrantsArgs(args)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	accounts := []*ServiceAccount{}
	var current *ServiceAccount
	for rows.Next() {
		var account ServiceAccount
		var active any
		var lastUsedAt, expiresAt, keyRotatedAt sql.NullTime
		var rotationIntervalDays sql.NullInt64
		var kind, scopeType, scopeID, value sql.NullString
		var ordinal sql.NullInt64
		if err := rows.Scan(&account.ID, &account.Name, &account.Description, &account.OwnerID, &account.ContactEmail, &account.KeyHash, &active,
			&account.CreatedAt, &account.UpdatedAt, &lastUsedAt, &expiresAt, &keyRotatedAt, &rotationIntervalDays,
			&kind, &scopeType, &scopeID, &value, &ordinal); err != nil {
			return nil, err
		}
		if current == nil || current.ID != account.ID {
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
			account.GlobalRoles = []string{}
			account.ProjectRoles = map[string][]string{}
			account.DomainRoles = map[string][]string{}
			account.RepositoryRoles = map[string][]string{}
			current = &account
			accounts = append(accounts, current)
		}
		if !kind.Valid {
			continue
		}
		switch kind.String {
		case "scope":
			current.Scopes = append(current.Scopes, value.String)
		case "role":
			if err := addServiceAccountRoleGrant(current, scopeType.String, scopeID.String, value.String); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("service account %s has an unknown grant kind %q", current.ID, kind.String)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, account := range accounts {
		sortServiceAccountRoles(account)
		populateServiceAccountDerivedFields(account)
	}
	return accounts, nil
}

func addServiceAccountRoleGrant(account *ServiceAccount, scopeType, scopeID, role string) error {
	switch scopeType {
	case serviceAccountScopeGlobal:
		account.GlobalRoles = append(account.GlobalRoles, role)
	case serviceAccountScopeProject:
		account.ProjectRoles[scopeID] = append(account.ProjectRoles[scopeID], role)
	case serviceAccountScopeDomain:
		account.DomainRoles[scopeID] = append(account.DomainRoles[scopeID], role)
	case serviceAccountScopeRepository:
		account.RepositoryRoles[scopeID] = append(account.RepositoryRoles[scopeID], role)
	default:
		return fmt.Errorf("service account %s has a grant on unknown scope type %q", account.ID, scopeType)
	}
	return nil
}

// sortServiceAccountRoles puts each role list in the sorted order the JSON
// grants were written in (normalizeAuthorizationRoles), independent of the
// database's collation.
func sortServiceAccountRoles(account *ServiceAccount) {
	sort.Strings(account.GlobalRoles)
	for _, roles := range []map[string][]string{account.ProjectRoles, account.DomainRoles, account.RepositoryRoles} {
		for _, list := range roles {
			sort.Strings(list)
		}
	}
}

func getOneServiceAccount(ctx context.Context, q serviceAccountQueryer, where string, args ...any) (*ServiceAccount, error) {
	accounts, err := queryServiceAccountsWithGrants(ctx, q, where, serviceAccountGrantOrder, args...)
	if err != nil {
		return nil, err
	}
	switch len(accounts) {
	case 0:
		return nil, sql.ErrNoRows
	case 1:
		return accounts[0], nil
	default:
		return nil, errors.New("service account lookup matched more than one account")
	}
}

// normalizeServiceAccountScopedRoles keys each scoped grant by the scope ID
// the authorizer and the scope lock use (normalizeProjectID, normalizeDomainID,
// a trimmed repository ID), merges keys that normalize alike, drops an empty
// key and an empty role list (neither grants anything), and leaves each role
// list normalized (sorted, deduplicated, lower case).
func normalizeServiceAccountScopedRoles(label string, input map[string][]string, normalizeID func(string) string) (map[string][]string, error) {
	if input == nil {
		return nil, nil
	}
	merged := make(map[string][]string, len(input))
	for scopeID, roles := range input {
		normalized, err := normalizeAuthorizationRoles(roles)
		if err != nil {
			return nil, fmt.Errorf("%s %q roles: %w", label, strings.TrimSpace(scopeID), err)
		}
		id := normalizeID(scopeID)
		if id == "" || len(normalized) == 0 {
			continue
		}
		merged[id] = append(merged[id], normalized...)
	}
	for id, roles := range merged {
		// Re-normalize lists that merged from two keys.
		normalized, err := normalizeAuthorizationRoles(roles)
		if err != nil {
			return nil, err
		}
		merged[id] = normalized
	}
	return merged, nil
}

// writeServiceAccountGrants replaces the account's grant rows with the
// account's (normalized) grants.
func writeServiceAccountGrants(tx interface {
	Exec(string, ...any) (sql.Result, error)
}, account *ServiceAccount, replace bool) error {
	if replace {
		if _, err := tx.Exec(`DELETE FROM service_account_role_bindings WHERE service_account_id = ?`, account.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM service_account_scopes WHERE service_account_id = ?`, account.ID); err != nil {
			return err
		}
	}
	insert := func(scopeType, scopeID, role string) error {
		_, err := tx.Exec(`INSERT INTO service_account_role_bindings (service_account_id, scope_type, scope_id, role) VALUES (?, ?, ?, ?)`,
			account.ID, scopeType, scopeID, role)
		return err
	}
	for _, role := range account.GlobalRoles {
		if err := insert(serviceAccountScopeGlobal, "", role); err != nil {
			return err
		}
	}
	for _, scoped := range []struct {
		scopeType string
		roles     map[string][]string
	}{
		{serviceAccountScopeDomain, account.DomainRoles},
		{serviceAccountScopeRepository, account.RepositoryRoles},
		{serviceAccountScopeProject, account.ProjectRoles},
	} {
		ids := make([]string, 0, len(scoped.roles))
		for id := range scoped.roles {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			for _, role := range scoped.roles[id] {
				if err := insert(scoped.scopeType, id, role); err != nil {
					return err
				}
			}
		}
	}
	for ordinal, scope := range account.Scopes {
		if _, err := tx.Exec(`INSERT INTO service_account_scopes (service_account_id, ordinal, scope) VALUES (?, ?, ?)`, account.ID, ordinal, scope); err != nil {
			return err
		}
	}
	return nil
}

// deleteServiceAccountBindingsByScope removes every service-account grant on
// one scope. The accounts that held one get a new updated_at, in id order
// (a deterministic lock order on PostgreSQL), so a metadata edit read before
// the delete fails its compare-and-set instead of writing the grant back —
// as the JSON rewrite this replaces did.
func deleteServiceAccountBindingsByScope(tx *storeTx, scopeType, scopeID string) error {
	if strings.TrimSpace(scopeID) == "" {
		return nil
	}
	rows, err := tx.Query(`SELECT DISTINCT service_account_id FROM service_account_role_bindings WHERE scope_type = ? AND scope_id = ? ORDER BY service_account_id`, scopeType, scopeID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if len(ids) == 0 {
		return nil
	}
	now := time.Now().UTC()
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE service_accounts SET updated_at = ? WHERE id = ?`, now, id); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`DELETE FROM service_account_role_bindings WHERE scope_type = ? AND scope_id = ?`, scopeType, scopeID)
	return err
}
