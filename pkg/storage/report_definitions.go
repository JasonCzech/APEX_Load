package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MaxReportDefinitionsPerProject is how many report templates one project
// keeps (export track open decision 11).
const MaxReportDefinitionsPerProject = 50

// StoredReportDefinition is one project report template (export track EX4.2).
// DefinitionJSON is the template as the API normalised it; the store keeps it
// as written. Revision is the compare-and-swap token of an edit or delete.
type StoredReportDefinition struct {
	ID             string
	ProjectID      string
	Name           string
	Owner          string
	Revision       int64
	DefinitionJSON string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// ReportDefinitionStore keeps project report templates. Revision semantics are
// those of the dashboard definitions: a create stores revision 1, an update
// at the expected revision stores the next one, and an update or delete at
// any other revision changes nothing and reports false.
type ReportDefinitionStore interface {
	ListReportDefinitions(projectID string) ([]StoredReportDefinition, error)
	// GetReportDefinition returns ErrReportDefinitionNotFound for an unknown id.
	GetReportDefinition(id string) (StoredReportDefinition, error)
	CreateReportDefinition(def *StoredReportDefinition) error
	UpdateReportDefinitionIfRevision(def *StoredReportDefinition, expected int64) (bool, error)
	DeleteReportDefinitionIfRevision(id, projectID string, expected int64) (bool, error)
}

var (
	// ErrReportDefinitionNotFound is an unknown template id.
	ErrReportDefinitionNotFound = errors.New("report definition not found")
	// ErrReportDefinitionNameTaken refuses a second template of one name in
	// a project.
	ErrReportDefinitionNameTaken = errors.New("the project already has a report template of that name")
)

// ReportDefinitionRefused marks a template refused for its own content or its
// project (the project's template limit, a project that does not exist, a
// missing id or payload); any other error is the store's own.
type ReportDefinitionRefused struct{ Err error }

func (e *ReportDefinitionRefused) Error() string { return e.Err.Error() }
func (e *ReportDefinitionRefused) Unwrap() error { return e.Err }

func refusedReportDefinition(err error) error { return &ReportDefinitionRefused{Err: err} }

// reportDefinitionNameKey is the name a template is unique by in its
// project: trimmed and case-folded in Go, so "Weekly" and "weekly" collide
// the same way on SQLite and PostgreSQL.
func reportDefinitionNameKey(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func checkStoredReportDefinition(def *StoredReportDefinition) error {
	if def == nil || strings.TrimSpace(def.ID) == "" || strings.TrimSpace(def.Name) == "" || strings.TrimSpace(def.DefinitionJSON) == "" {
		return refusedReportDefinition(errors.New("a report definition needs an id, a name and a payload"))
	}
	return nil
}

const reportDefinitionSelect = `SELECT id, project_id, name, owner, revision, definition_json, created_at, updated_at FROM report_definitions`

func scanReportDefinition(row capacityRowScanner) (StoredReportDefinition, error) {
	var def StoredReportDefinition
	err := row.Scan(&def.ID, &def.ProjectID, &def.Name, &def.Owner, &def.Revision, &def.DefinitionJSON, &def.CreatedAt, &def.UpdatedAt)
	return def, err
}

// ListReportDefinitions lists a project's templates by name.
func (s *SQLiteStore) ListReportDefinitions(projectID string) ([]StoredReportDefinition, error) {
	rows, err := s.db.Query(reportDefinitionSelect+` WHERE project_id = ? ORDER BY name, id`, normalizeProjectID(projectID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StoredReportDefinition{}
	for rows.Next() {
		def, err := scanReportDefinition(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, def)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) GetReportDefinition(id string) (StoredReportDefinition, error) {
	def, err := scanReportDefinition(s.db.QueryRow(reportDefinitionSelect+` WHERE id = ?`, strings.TrimSpace(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return StoredReportDefinition{}, ErrReportDefinitionNotFound
	}
	return def, err
}

// CreateReportDefinition stores a new template at revision 1. The project row
// lock orders it against the project's deletion and against other creates,
// so the per-project limit holds under concurrency.
func (s *SQLiteStore) CreateReportDefinition(def *StoredReportDefinition) error {
	if err := checkStoredReportDefinition(def); err != nil {
		return err
	}
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	projectID, err := lockProjectForOwnedMutation(tx, def.ProjectID)
	if err != nil {
		if errors.Is(err, ErrOwnedProjectNotFound) || errors.Is(err, ErrAllProjectsNotAProjectID) {
			return refusedReportDefinition(err)
		}
		return err
	}
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM report_definitions WHERE project_id = ?`, projectID).Scan(&count); err != nil {
		return err
	}
	if count >= MaxReportDefinitionsPerProject {
		return refusedReportDefinition(fmt.Errorf("the project already has the maximum of %d report templates; delete one first", MaxReportDefinitionsPerProject))
	}
	if _, err := tx.Exec(`INSERT INTO report_definitions (id, project_id, name, name_key, owner, revision, definition_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?)`,
		def.ID, projectID, def.Name, reportDefinitionNameKey(def.Name), def.Owner, def.DefinitionJSON, now, now); err != nil {
		if isUniqueConstraintErr(err) {
			return ErrReportDefinitionNameTaken
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	def.ProjectID, def.Revision, def.CreatedAt, def.UpdatedAt = projectID, 1, now, now
	return nil
}

// UpdateReportDefinitionIfRevision replaces a template's name and payload
// while its stored revision is expected. false (no error) is a stale revision,
// an unknown id or a template of another project.
func (s *SQLiteStore) UpdateReportDefinitionIfRevision(def *StoredReportDefinition, expected int64) (bool, error) {
	if expected <= 0 {
		return false, refusedReportDefinition(errors.New("the expected revision is required"))
	}
	if err := checkStoredReportDefinition(def); err != nil {
		return false, err
	}
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	projectID, err := lockProjectForOwnedMutation(tx, def.ProjectID)
	if errors.Is(err, ErrOwnedProjectNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	result, err := tx.Exec(`UPDATE report_definitions SET name = ?, name_key = ?, definition_json = ?, revision = revision + 1, updated_at = ? WHERE id = ? AND project_id = ? AND revision = ?`,
		def.Name, reportDefinitionNameKey(def.Name), def.DefinitionJSON, now, def.ID, projectID, expected)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return false, ErrReportDefinitionNameTaken
		}
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return false, err
	}
	var createdAt time.Time
	var owner string
	if err := tx.QueryRow(`SELECT created_at, owner FROM report_definitions WHERE id = ?`, def.ID).Scan(&createdAt, &owner); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	def.ProjectID, def.Revision, def.UpdatedAt, def.CreatedAt, def.Owner = projectID, expected+1, now, createdAt, owner
	return true, nil
}

// DeleteReportDefinitionIfRevision deletes a project's template at its
// expected revision; false is a stale revision or an unknown template.
func (s *SQLiteStore) DeleteReportDefinitionIfRevision(id, projectID string, expected int64) (bool, error) {
	if expected <= 0 {
		return false, refusedReportDefinition(errors.New("the expected revision is required"))
	}
	return execAffectedOne(s.db.Exec(`DELETE FROM report_definitions WHERE id = ? AND project_id = ? AND revision = ?`, strings.TrimSpace(id), normalizeProjectID(projectID), expected))
}
