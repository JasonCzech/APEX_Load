package storage

// SQLite store — reusable blocks. Same SQL serves PostgreSQL via rewriteSQL.

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrReusableBlockExists reports that CreateReusableBlock found its id taken,
// in any project. The caller answers with that alone, never naming the owner.
var ErrReusableBlockExists = errors.New("a reusable block with this id already exists")

// CreateReusableBlock inserts a new reusable block. It never overwrites: when
// the id is already taken it returns ErrReusableBlockExists and changes
// nothing. Blocks have no update path; one is replaced by delete + create.
func (s *SQLiteStore) CreateReusableBlock(block *ReusableBlock) error {
	if block == nil {
		return fmt.Errorf("reusable block is required")
	}
	if strings.TrimSpace(block.ID) == "" {
		return errors.New("reusable block id is required")
	}
	block.ProjectID = normalizeProjectID(block.ProjectID)
	if strings.TrimSpace(block.Name) == "" {
		return errors.New("reusable block name is required")
	}
	if strings.TrimSpace(block.Component) == "" {
		return errors.New("reusable block component is required")
	}
	now := time.Now()
	if block.CreatedAt.IsZero() {
		block.CreatedAt = now
	}
	block.UpdatedAt = now
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Lock and validate the owning project in the same transaction as creation.
	// This prevents a concurrent project deletion from acknowledging a dangling
	// block.
	projectLock, err := tx.Exec(`UPDATE projects SET updated_at = updated_at WHERE id = ?`, block.ProjectID)
	if err != nil {
		return err
	}
	affected, err := projectLock.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("project not found: %s", block.ProjectID)
	}
	// Create-only: a taken id, in any project, is refused and left untouched.
	// ON CONFLICT DO NOTHING keeps two concurrent creates of one id to a single
	// row on both dialects without a unique-violation round trip.
	result, err := tx.Exec(`INSERT INTO reusable_blocks (
			id, project_id, name, kind, component_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO NOTHING`,
		block.ID, block.ProjectID, block.Name, block.Kind, block.Component, block.CreatedAt, block.UpdatedAt)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err != nil {
		return err
	} else if affected != 1 {
		return fmt.Errorf("%w: %q", ErrReusableBlockExists, block.ID)
	}
	return tx.Commit()
}

const reusableBlockSelect = `SELECT id, COALESCE(project_id, ''), name, COALESCE(kind, ''),
	COALESCE(component_json, ''), created_at, updated_at FROM reusable_blocks`

func scanReusableBlock(row capacityRowScanner) (*ReusableBlock, error) {
	var b ReusableBlock
	if err := row.Scan(&b.ID, &b.ProjectID, &b.Name, &b.Kind, &b.Component, &b.CreatedAt, &b.UpdatedAt); err != nil {
		return nil, err
	}
	return &b, nil
}

func (s *SQLiteStore) GetReusableBlock(id string) (*ReusableBlock, error) {
	return scanReusableBlock(s.db.QueryRow(reusableBlockSelect+` WHERE id = ?`, id))
}

func (s *SQLiteStore) ListReusableBlocks(projectID string) ([]*ReusableBlock, error) {
	projectFilter, allProjects, err := resolveListProjectScope(projectID)
	if err != nil {
		return nil, err
	}
	query := reusableBlockSelect
	args := []any{}
	if !allProjects {
		query += ` WHERE project_id = ?`
		args = append(args, normalizeProjectID(projectFilter))
	}
	query += ` ORDER BY created_at DESC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	blocks := make([]*ReusableBlock, 0)
	for rows.Next() {
		b, err := scanReusableBlock(rows)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, b)
	}
	return blocks, rows.Err()
}

func (s *SQLiteStore) DeleteReusableBlock(id string) error {
	_, err := s.db.Exec(`DELETE FROM reusable_blocks WHERE id = ?`, id)
	return err
}
