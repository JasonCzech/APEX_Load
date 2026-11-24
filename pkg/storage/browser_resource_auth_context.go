package storage

import (
	"context"
	"errors"
	"strings"
)

// Context variants preserve the established authorizer's exact SQL predicates,
// decoders and parent-scope normalization. Resource reads use these methods so
// cancellation also interrupts acquisition of an occupied database connection.
// They do not introduce an alternative role or credential policy.
const maxBrowserResourceAuthBindings = 4096

// HasUsersContext supports bounded authentication bootstrap checks without
// loading user records or waiting indefinitely for a database connection.
func (s *SQLiteStore) HasUsersContext(ctx context.Context) (bool, error) {
	var exists any
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users)`).Scan(&exists); err != nil {
		return false, err
	}
	return sqlBool(exists), nil
}

func (s *SQLiteStore) GetUserBySubjectContext(ctx context.Context, subject string) (*User, error) {
	return s.getUserWithBindings(ctx, &userBindingLimit{
		max: maxBrowserResourceAuthBindings,
		err: errors.New("browser resource authorization binding limit exceeded"),
	}, `u.subject = ?`, strings.TrimSpace(subject))
}

func (s *SQLiteStore) GetServiceAccountContext(ctx context.Context, id string) (*ServiceAccount, error) {
	return getOneServiceAccount(ctx, s.db, `sa.id = ?`, id)
}

func (s *SQLiteStore) GetProjectContext(ctx context.Context, id string) (*Project, error) {
	return scanProjectRow(s.db.QueryRowContext(ctx, `SELECT `+projectSelectColumns+` FROM projects WHERE id = ?`, id))
}

func (s *SQLiteStore) GetRepositoryCategoryContext(ctx context.Context, id string) (*RepositoryCategory, error) {
	var category RepositoryCategory
	err := s.db.QueryRowContext(ctx, `SELECT id, domain_id, repository_id, name, COALESCE(description, ''), COALESCE(sort_order, 0), created_at, updated_at FROM repository_categories WHERE id = ?`, normalizeRepositoryCategoryID(id)).Scan(
		&category.ID, &category.DomainID, &category.RepositoryID, &category.Name, &category.Description, &category.SortOrder, &category.CreatedAt, &category.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &category, nil
}

func (s *SQLiteStore) GetApplicationRepositoryContext(ctx context.Context, domainID string) (*ApplicationRepository, error) {
	var repository ApplicationRepository
	err := s.db.QueryRowContext(ctx, `SELECT id, domain_id, name, COALESCE(description, ''), created_at, updated_at FROM application_repositories WHERE domain_id = ?`, normalizeDomainID(domainID)).Scan(
		&repository.ID, &repository.DomainID, &repository.Name, &repository.Description, &repository.CreatedAt, &repository.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &repository, nil
}

func (s *SQLiteStore) GetLocalAuthSessionByTokenHashForGenerationContext(ctx context.Context, generation, tokenHash string) (*LocalAuthSession, error) {
	generation, err := canonicalLocalAuthGeneration(generation)
	if err != nil {
		return nil, err
	}
	tokenHash, err = canonicalLocalSessionTokenHash(tokenHash)
	if err != nil {
		return nil, err
	}
	session := &LocalAuthSession{}
	err = s.db.QueryRowContext(ctx, `SELECT sessions.token_hash, sessions.user_id, sessions.session_epoch, sessions.created_at, sessions.expires_at
		FROM local_auth_sessions AS sessions
		JOIN local_auth_runtime AS runtime ON runtime.singleton_key = ? AND runtime.generation = ?
		WHERE sessions.token_hash = ?`, "current", generation, tokenHash).Scan(
		&session.TokenHash, &session.UserID, &session.SessionEpoch, &session.CreatedAt, &session.ExpiresAt)
	return session, err
}

func (s *SQLiteStore) GetLocalAuthGenerationContext(ctx context.Context) (string, error) {
	var generation string
	if err := s.db.QueryRowContext(ctx, `SELECT generation FROM local_auth_runtime WHERE singleton_key = ?`, "current").Scan(&generation); err != nil {
		return "", err
	}
	return canonicalLocalAuthGeneration(generation)
}
