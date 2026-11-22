package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

type EntraUserProjectScope struct {
	DomainID, RepositoryID string
}

type EntraUserPage struct {
	Users         []*User
	ProjectScopes map[string]EntraUserProjectScope
}

// VisitEntraUserPages reads users, their grants, and referenced project scopes
// from one snapshot. Visit must process the supplied data without calling the
// store because SQLite reserves its only connection until the scan finishes.
func (s *SQLiteStore) VisitEntraUserPages(ctx context.Context, d EntraDirectory, now time.Time, active *bool, visit func(EntraUserPage) error) error {
	tx, err := s.db.BeginTx(ctx, s.entraReadSnapshotOptions())
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var generation int64
	if err := tx.QueryRowContext(ctx, `SELECT generation FROM entra_auth_runtime WHERE id = 'current' AND security_config <> ''`).Scan(&generation); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrEntraGenerationChanged
		}
		return err
	}
	if generation != d.Generation {
		return ErrEntraGenerationChanged
	}
	const pageSize = 200
	for offset := 0; ; offset += pageSize {
		users, err := s.listUsers(ctx, tx, UserFilter{Active: active, Limit: pageSize, Offset: offset})
		if err != nil {
			return err
		}
		if len(users) == 0 {
			return nil
		}
		var ids []string
		for _, user := range users {
			if user.IdentityProvider == "entra" && user.EntraCloud == d.Cloud && user.EntraTenantID == d.TenantID {
				ids = append(ids, user.ID)
			}
		}
		mapped, err := entraDirectoryBindingsForUsers(ctx, tx, d, ids, now)
		if err != nil {
			return err
		}
		var projects []string
		for _, user := range users {
			user.DirectoryBindings = mapped[user.ID]
			for _, grants := range [2][]*UserRoleBinding{user.Bindings, user.DirectoryBindings} {
				for _, grant := range grants {
					if grant.ScopeType == "project" {
						projects = append(projects, grant.ScopeID)
					}
				}
			}
		}
		scopes, err := entraUserProjectScopes(ctx, tx, projects)
		if err != nil {
			return err
		}
		if err := visit(EntraUserPage{Users: users, ProjectScopes: scopes}); err != nil {
			return err
		}
		if len(users) < pageSize {
			return nil
		}
	}
}

func entraUserProjectScopes(ctx context.Context, tx *storeTx, projectIDs []string) (map[string]EntraUserProjectScope, error) {
	scopes := make(map[string]EntraUserProjectScope)
	err := forEachIDBatch(projectIDs, func(_ []string, args []any, placeholders string) error {
		rows, err := tx.QueryContext(ctx, `SELECT p.id, COALESCE(NULLIF(p.domain_id, ''), ?), COALESCE(c.repository_id, r.id, '')
			FROM projects p LEFT JOIN repository_categories c ON c.id = COALESCE(NULLIF(p.category_id, ''), ?)
			LEFT JOIN application_repositories r ON r.domain_id = COALESCE(NULLIF(p.domain_id, ''), ?)
			WHERE p.id IN (`+placeholders+`)`, append([]any{DefaultDomainID, DefaultRepositoryCategoryID, DefaultDomainID}, args...)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var scope EntraUserProjectScope
			if err := rows.Scan(&id, &scope.DomainID, &scope.RepositoryID); err != nil {
				return err
			}
			scope.RepositoryID = strings.TrimSpace(scope.RepositoryID)
			scopes[id] = scope
		}
		return rows.Err()
	})
	return scopes, err
}
