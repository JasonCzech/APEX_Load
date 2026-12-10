package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ScenarioDraft is scenario-builder progress saved to a project: the builder's
// own draft document, kept until it is complete enough to save as a scenario.
// It is not a scenario, so no run, plan or schedule can use it.
type ScenarioDraft struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	// ScenarioID names the scenario an edit draft changes; that scenario keeps
	// its saved version until the changes are saved complete.
	ScenarioID string `json:"scenario_id,omitempty"`
	Name       string `json:"name"`
	// Document is the builder's draft (JSON), empty in summaries.
	Document  string    `json:"-"`
	Revision  int64     `json:"revision"`
	CreatedBy string    `json:"created_by,omitempty"`
	UpdatedBy string    `json:"updated_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

var (
	// ErrScenarioDraftNotFound is a draft that does not exist in the project.
	ErrScenarioDraftNotFound = errors.New("scenario draft not found")
	// ErrScenarioDraftProjectNotFound is a draft saved to a project that does not exist.
	ErrScenarioDraftProjectNotFound = errors.New("project not found")
	// ErrScenarioDraftScenarioProject is a draft naming a scenario of
	// another project.
	ErrScenarioDraftScenarioProject = errors.New("scenario_id must name a scenario in this project")
)

// CreateScenarioDraft saves a new draft at revision 1. The project row is
// locked in the same transaction, so a concurrent project deletion cannot
// leave a draft behind.
func (s *SQLiteStore) CreateScenarioDraft(draft *ScenarioDraft) error {
	if draft == nil || strings.TrimSpace(draft.ID) == "" || strings.TrimSpace(draft.Name) == "" || draft.Document == "" {
		return errors.New("scenario draft id, name and document are required")
	}
	draft.ProjectID = normalizeProjectID(draft.ProjectID)
	now := time.Now().UTC()
	draft.CreatedAt, draft.UpdatedAt, draft.Revision = now, now, 1
	draft.UpdatedBy = draft.CreatedBy
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Noted before the project lock, which the auto-scenario delete also
	// takes first (scenario_use_locks.go).
	use, err := noteScenarioUsesTx(tx, []string{draft.ScenarioID})
	if err != nil {
		return err
	}
	locked, err := tx.Exec(`UPDATE projects SET updated_at = updated_at WHERE id = ?`, draft.ProjectID)
	if err != nil {
		return err
	}
	if affected, err := locked.RowsAffected(); err != nil {
		return err
	} else if affected != 1 {
		return ErrScenarioDraftProjectNotFound
	}
	// The project row lock above already orders this create against the
	// auto-scenario delete (which takes the project first). The scenario
	// lock is kept anyway, so the create does not rely on that: a writer of
	// a use always holds the scenario it names (scenario_use_locks.go).
	if err := use.lock(); err != nil {
		return err
	}
	if err := requireDraftScenarioTx(tx, draft.ScenarioID, draft.ProjectID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO scenario_drafts (id, project_id, scenario_id, name, document_json, revision, created_by, updated_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		draft.ID, draft.ProjectID, nullableString(draft.ScenarioID), draft.Name, draft.Document, draft.Revision, draft.CreatedBy, draft.UpdatedBy, draft.CreatedAt, draft.UpdatedAt); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateScenarioDraftIfRevision replaces a draft's name, scenario and
// document when it is still at expectedRevision, and advances the revision.
// It reports false when the draft is missing or another save came first.
// On success draft contains this mutation's snapshot, even if a subsequent
// writer has already advanced the persisted revision.
func (s *SQLiteStore) UpdateScenarioDraftIfRevision(draft *ScenarioDraft, expectedRevision int64) (bool, error) {
	if draft == nil || strings.TrimSpace(draft.ID) == "" || strings.TrimSpace(draft.Name) == "" || draft.Document == "" {
		return false, errors.New("scenario draft id, name and document are required")
	}
	draft.ProjectID = normalizeProjectID(draft.ProjectID)
	now := time.Now().UTC()
	var stored *ScenarioDraft
	// One statement: the UPDATE matches only while the scenario it names
	// exists, so the check and the write are atomic on SQLite too (where it
	// runs on its own, and the save returns its own committed snapshot). On
	// PostgreSQL it runs in a transaction that first holds the scenario (no
	// note: no lock comes before this one, so whether the scenario is gone
	// is decided from the UPDATE's own result).
	scenarioID := strings.TrimSpace(draft.ScenarioID)
	err := inPostgresWriteTx(s.db, func(executor testSaveExecutor) error {
		if tx, ok := executor.(*storeTx); ok {
			if err := keyShareScenariosTx(tx, scenarioID); err != nil {
				return err
			}
		}
		if scenarioID != "" {
			// A scenario that is gone is decided below, from the UPDATE's
			// own result; one of another project is refused here.
			if _, err := checkDraftScenarioProject(executor, scenarioID, draft.ProjectID); err != nil {
				return err
			}
		}
		var err error
		stored, err = scanScenarioDraft(executor.QueryRow(`UPDATE scenario_drafts SET scenario_id = ?, name = ?, document_json = ?, revision = revision + 1, updated_by = ?, updated_at = ?
		WHERE id = ? AND project_id = ? AND revision = ? AND (? = '' OR EXISTS (SELECT 1 FROM scenarios WHERE id = ?)) RETURNING `+fmt.Sprintf(scenarioDraftColumns, `document_json`),
			nullableString(draft.ScenarioID), draft.Name, draft.Document, draft.UpdatedBy, now, draft.ID, draft.ProjectID, expectedRevision, scenarioID, scenarioID))
		if errors.Is(err, sql.ErrNoRows) && scenarioID != "" {
			// No row: the draft is gone, its revision moved on, or the
			// scenario is gone. One read decides, revision first: only a
			// draft still at the expected revision failed for its scenario.
			var revision sql.NullInt64
			var scenarioExists bool
			if readErr := executor.QueryRow(`SELECT (SELECT revision FROM scenario_drafts WHERE id = ? AND project_id = ?), EXISTS (SELECT 1 FROM scenarios WHERE id = ?)`,
				draft.ID, draft.ProjectID, scenarioID).Scan(&revision, &scenarioExists); readErr != nil {
				return readErr
			}
			if revision.Valid && revision.Int64 == expectedRevision && !scenarioExists {
				return fmt.Errorf("%w: %s", ErrScenarioDeletedConcurrently, scenarioID)
			}
		}
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	*draft = *stored
	return true, nil
}

// requireDraftScenarioTx: a draft that names a scenario needs it to exist
// (the API checks it against its scenario cache, which can lag a delete by
// up to its refresh interval on another replica). A named scenario absent in
// the write's own transaction was deleted meanwhile: the save is refused
// with ErrScenarioDeletedConcurrently (409), not stored naming a deleted
// scenario.
//
// The scenario must also be in the draft's project (scenarios.project_id,
// WP4.2): ErrScenarioDraftScenarioProject otherwise.
func requireDraftScenarioTx(tx testSaveExecutor, scenarioID, projectID string) error {
	scenarioID = strings.TrimSpace(scenarioID)
	if scenarioID == "" {
		return nil
	}
	exists, err := checkDraftScenarioProject(tx, scenarioID, projectID)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: %s", ErrScenarioDeletedConcurrently, scenarioID)
	}
	return nil
}

// checkDraftScenarioProject reports whether the scenario a draft names
// exists, and refuses one stored in another project than the draft's.
func checkDraftScenarioProject(executor testSaveExecutor, scenarioID, projectID string) (bool, error) {
	var owner string
	if err := executor.QueryRow(`SELECT project_id FROM scenarios WHERE id = ?`, scenarioID).Scan(&owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if owner, projectID = normalizeProjectID(owner), normalizeProjectID(projectID); owner != projectID {
		return true, fmt.Errorf("%w: scenario %q belongs to project %q, not the draft's project %q", ErrScenarioDraftScenarioProject, scenarioID, owner, projectID)
	}
	return true, nil
}

const scenarioDraftColumns = `id, project_id, COALESCE(scenario_id, ''), name, %s, revision, COALESCE(created_by, ''), COALESCE(updated_by, ''), created_at, updated_at`

func scanScenarioDraft(row interface{ Scan(...any) error }) (*ScenarioDraft, error) {
	var draft ScenarioDraft
	if err := row.Scan(&draft.ID, &draft.ProjectID, &draft.ScenarioID, &draft.Name, &draft.Document, &draft.Revision, &draft.CreatedBy, &draft.UpdatedBy, &draft.CreatedAt, &draft.UpdatedAt); err != nil {
		return nil, err
	}
	return &draft, nil
}

// GetScenarioDraft reads one of a project's drafts with its document.
func (s *SQLiteStore) GetScenarioDraft(projectID, id string) (*ScenarioDraft, error) {
	draft, err := scanScenarioDraft(s.db.QueryRow(`SELECT `+fmt.Sprintf(scenarioDraftColumns, `document_json`)+` FROM scenario_drafts WHERE id = ? AND project_id = ?`, id, normalizeProjectID(projectID)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrScenarioDraftNotFound
	}
	return draft, err
}

// ListScenarioDrafts lists a project's drafts, most recently saved first,
// without their documents.
func (s *SQLiteStore) ListScenarioDrafts(projectID string) ([]*ScenarioDraft, error) {
	rows, err := s.db.Query(`SELECT `+fmt.Sprintf(scenarioDraftColumns, `''`)+` FROM scenario_drafts WHERE project_id = ? ORDER BY updated_at DESC, id`, normalizeProjectID(projectID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	drafts := []*ScenarioDraft{}
	for rows.Next() {
		draft, err := scanScenarioDraft(rows)
		if err != nil {
			return nil, err
		}
		drafts = append(drafts, draft)
	}
	return drafts, rows.Err()
}

// DeleteScenarioDraft deletes one of a project's drafts, reporting whether it
// was deleted. A positive expectedRevision deletes it only at that revision, so
// work saved to it since is kept.
func (s *SQLiteStore) DeleteScenarioDraft(projectID, id string, expectedRevision int64) (bool, error) {
	query, args := `DELETE FROM scenario_drafts WHERE id = ? AND project_id = ?`, []any{id, normalizeProjectID(projectID)}
	if expectedRevision > 0 {
		query, args = query+` AND revision = ?`, append(args, expectedRevision)
	}
	result, err := s.db.Exec(query, args...)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}
