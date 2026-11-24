package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// ScriptDebugRunModeSingle identifies a single-VUser script debug save.
	ScriptDebugRunModeSingle = "script_debug"
	// ScriptDebugRunModeConcurrency identifies a multi-VUser debug save.
	ScriptDebugRunModeConcurrency = "concurrency"

	// MaxSavedDebugRunsPerScript caps saved debug runs per script across both modes.
	MaxSavedDebugRunsPerScript = 20
	// MaxListedSavedDebugRuns caps the number of rows returned by ListScriptDebugRuns.
	MaxListedSavedDebugRuns = 50
	// MaxSavedDebugRunSummaryBytes caps stored multi-VUser summary JSON payloads.
	MaxSavedDebugRunSummaryBytes = 1 << 20
	// MaxSavedDebugRunClientContextBytes caps opaque client context JSON payloads.
	MaxSavedDebugRunClientContextBytes = 256 << 10
	// MaxSavedDebugRunEvidenceHardCapBytes is the storage hard limit matching the env cap ceiling.
	MaxSavedDebugRunEvidenceHardCapBytes = 16 << 20
	// DefaultSavedDebugRunTTL sets default retention for saved debug runs.
	DefaultSavedDebugRunTTL = 90 * 24 * time.Hour
)

var (
	// ErrScriptDebugRunLimit is returned when a script already has MaxSavedDebugRunsPerScript saved runs.
	ErrScriptDebugRunLimit = errors.New("script saved debug run limit reached")
	// ErrScriptDebugRunScriptNotFound is returned when the owning script or project cannot be resolved.
	ErrScriptDebugRunScriptNotFound = errors.New("script not found")
	// ErrScriptDebugRunNotFound is returned when a requested saved debug run does not exist or is expired.
	ErrScriptDebugRunNotFound = errors.New("saved debug run not found")
	// ErrScriptDebugRunInvalid is returned for malformed saved debug run inputs.
	ErrScriptDebugRunInvalid = errors.New("invalid saved debug run")
)

// ScriptDebugRunHeader holds viewer-readable metadata for a saved debug run.
// It excludes single-user evidence and client context so viewer queries do not carry sensitive runtime values.
type ScriptDebugRunHeader struct {
	ID                    string          `json:"id"`
	ProjectID             string          `json:"project_id"`
	ScriptID              string          `json:"script_id"`
	SourceSessionID       string          `json:"source_session_id"`
	Name                  string          `json:"name"`
	Note                  string          `json:"note"`
	Mode                  string          `json:"mode"`
	Outcome               string          `json:"outcome"`
	Protocol              string          `json:"protocol"`
	ScriptContentRevision string          `json:"script_content_revision"`
	ScriptContentHash     string          `json:"script_content_hash"`
	VUsers                int             `json:"vusers"`
	StopMode              string          `json:"stop_mode"`
	Iterations            int             `json:"iterations"`
	DurationMS            int64           `json:"duration_ms"`
	StartedAt             time.Time       `json:"started_at"`
	CompletedAt           time.Time       `json:"completed_at"`
	Header                json.RawMessage `json:"header"`
	EvidenceBytes         int64           `json:"evidence_bytes"`
	CreatedBy             string          `json:"created_by"`
	CreatedAt             time.Time       `json:"created_at"`
	ExpiresAt             time.Time       `json:"expires_at"`
}

// ScriptDebugRunMeta holds the viewer-readable header plus frozen run config
// and (for multi-VUser saves) the redacted summary payload.
type ScriptDebugRunMeta struct {
	ScriptDebugRunHeader
	Config  json.RawMessage `json:"config"`
	Summary json.RawMessage `json:"summary,omitempty"`
}

// ScriptDebugRun holds the full saved debug run, including editor-only evidence
// and client context.
type ScriptDebugRun struct {
	ScriptDebugRunMeta
	Evidence      json.RawMessage `json:"evidence"`
	ClientContext json.RawMessage `json:"client_context"`
}

// ScriptDebugRunStore provides persistence for saved script debug runs.
type ScriptDebugRunStore interface {
	SaveScriptDebugRun(ctx context.Context, run ScriptDebugRun) (*ScriptDebugRun, bool, error)
	ListScriptDebugRuns(ctx context.Context, projectID, scriptID, mode string, limit int) ([]ScriptDebugRunHeader, error)
	GetScriptDebugRunMeta(ctx context.Context, projectID, scriptID, runID string) (*ScriptDebugRunMeta, error)
	GetScriptDebugRunFull(ctx context.Context, projectID, scriptID, runID string) (*ScriptDebugRun, error)
	DeleteScriptDebugRun(ctx context.Context, projectID, scriptID, runID string) error
	PruneExpiredScriptDebugRuns(ctx context.Context, before time.Time) (int64, error)
}

func isValidScriptDebugRunMode(mode string) bool {
	return mode == ScriptDebugRunModeSingle || mode == ScriptDebugRunModeConcurrency
}

func normalizeScriptDebugRunForSave(run ScriptDebugRun) (ScriptDebugRun, error) {
	run.ID = strings.TrimSpace(run.ID)
	run.ProjectID = strings.TrimSpace(run.ProjectID)
	run.ScriptID = strings.TrimSpace(run.ScriptID)
	run.SourceSessionID = strings.TrimSpace(run.SourceSessionID)
	run.Name = strings.TrimSpace(run.Name)
	run.Note = strings.TrimSpace(run.Note)
	run.Mode = strings.TrimSpace(run.Mode)
	run.Outcome = strings.TrimSpace(run.Outcome)
	run.Protocol = strings.TrimSpace(run.Protocol)
	run.ScriptContentRevision = strings.TrimSpace(run.ScriptContentRevision)
	run.ScriptContentHash = strings.TrimSpace(run.ScriptContentHash)
	run.StopMode = strings.TrimSpace(run.StopMode)
	run.CreatedBy = strings.TrimSpace(run.CreatedBy)

	if run.ID == "" || run.ProjectID == "" || run.ScriptID == "" || run.SourceSessionID == "" ||
		run.Name == "" || len(run.Name) > 256 || len(run.Note) > 4096 ||
		run.Outcome == "" || len(run.CreatedBy) > 256 || !isValidScriptDebugRunMode(run.Mode) {
		return ScriptDebugRun{}, fmt.Errorf("%w: missing or invalid metadata field", ErrScriptDebugRunInvalid)
	}
	if len(run.Header) == 0 || !json.Valid(run.Header) {
		return ScriptDebugRun{}, fmt.Errorf("%w: invalid header JSON", ErrScriptDebugRunInvalid)
	}
	if len(run.Config) == 0 {
		run.Config = json.RawMessage(`{}`)
	} else if !json.Valid(run.Config) {
		return ScriptDebugRun{}, fmt.Errorf("%w: invalid config JSON", ErrScriptDebugRunInvalid)
	}
	if len(run.ClientContext) == 0 {
		run.ClientContext = json.RawMessage(`{}`)
	} else if len(run.ClientContext) > MaxSavedDebugRunClientContextBytes || !json.Valid(run.ClientContext) {
		return ScriptDebugRun{}, fmt.Errorf("%w: invalid or oversized client context JSON", ErrScriptDebugRunInvalid)
	}
	if len(run.Evidence) == 0 || len(run.Evidence) > MaxSavedDebugRunEvidenceHardCapBytes || !json.Valid(run.Evidence) {
		return ScriptDebugRun{}, fmt.Errorf("%w: invalid or oversized evidence JSON", ErrScriptDebugRunInvalid)
	}
	if run.Mode == ScriptDebugRunModeSingle {
		run.Summary = nil
		if run.VUsers <= 0 {
			run.VUsers = 1
		}
	} else {
		if run.VUsers <= 0 {
			return ScriptDebugRun{}, fmt.Errorf("%w: concurrency saved run requires positive vusers", ErrScriptDebugRunInvalid)
		}
		if len(run.Summary) > 0 {
			if len(run.Summary) > MaxSavedDebugRunSummaryBytes || !json.Valid(run.Summary) {
				return ScriptDebugRun{}, fmt.Errorf("%w: invalid or oversized summary JSON", ErrScriptDebugRunInvalid)
			}
		}
	}
	if run.EvidenceBytes <= 0 {
		run.EvidenceBytes = int64(len(run.Evidence))
	}
	if run.CreatedAt.IsZero() {
		run.CreatedAt = time.Now().UTC()
	} else {
		run.CreatedAt = run.CreatedAt.UTC()
	}
	if run.ExpiresAt.IsZero() {
		run.ExpiresAt = run.CreatedAt.Add(DefaultSavedDebugRunTTL)
	} else {
		run.ExpiresAt = run.ExpiresAt.UTC()
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = run.CreatedAt
	} else {
		run.StartedAt = run.StartedAt.UTC()
	}
	if run.CompletedAt.IsZero() {
		run.CompletedAt = run.CreatedAt
	} else {
		run.CompletedAt = run.CompletedAt.UTC()
	}
	return run, nil
}

const scriptDebugRunHeaderColumns = `id, project_id, script_id, source_session_id, name, note, mode, outcome, protocol,
	script_content_revision, script_content_hash, vusers, stop_mode, iterations, duration_ms,
	started_at, completed_at, header_json, evidence_bytes, created_by, created_at, expires_at`

func scanScriptDebugRunHeader(s rowScanner) (ScriptDebugRunHeader, error) {
	var h ScriptDebugRunHeader
	var headerRaw string
	if err := s.Scan(
		&h.ID, &h.ProjectID, &h.ScriptID, &h.SourceSessionID, &h.Name, &h.Note, &h.Mode, &h.Outcome, &h.Protocol,
		&h.ScriptContentRevision, &h.ScriptContentHash, &h.VUsers, &h.StopMode, &h.Iterations, &h.DurationMS,
		&h.StartedAt, &h.CompletedAt, &headerRaw, &h.EvidenceBytes, &h.CreatedBy, &h.CreatedAt, &h.ExpiresAt,
	); err != nil {
		return ScriptDebugRunHeader{}, err
	}
	h.StartedAt = h.StartedAt.UTC()
	h.CompletedAt = h.CompletedAt.UTC()
	h.CreatedAt = h.CreatedAt.UTC()
	h.ExpiresAt = h.ExpiresAt.UTC()
	h.Header = json.RawMessage(headerRaw)
	return h, nil
}

func scanScriptDebugRunFull(s rowScanner) (*ScriptDebugRun, error) {
	var out ScriptDebugRun
	var headerRaw, configRaw, summaryRaw, evidenceRaw, clientContextRaw string
	if err := s.Scan(
		&out.ID, &out.ProjectID, &out.ScriptID, &out.SourceSessionID, &out.Name, &out.Note, &out.Mode, &out.Outcome, &out.Protocol,
		&out.ScriptContentRevision, &out.ScriptContentHash, &out.VUsers, &out.StopMode, &out.Iterations, &out.DurationMS,
		&out.StartedAt, &out.CompletedAt, &headerRaw, &out.EvidenceBytes, &out.CreatedBy, &out.CreatedAt, &out.ExpiresAt,
		&configRaw, &summaryRaw, &evidenceRaw, &clientContextRaw,
	); err != nil {
		return nil, err
	}
	out.StartedAt = out.StartedAt.UTC()
	out.CompletedAt = out.CompletedAt.UTC()
	out.CreatedAt = out.CreatedAt.UTC()
	out.ExpiresAt = out.ExpiresAt.UTC()
	out.Header = json.RawMessage(headerRaw)
	out.Config = json.RawMessage(configRaw)
	if summaryRaw != "" {
		out.Summary = json.RawMessage(summaryRaw)
	}
	out.Evidence = json.RawMessage(evidenceRaw)
	out.ClientContext = json.RawMessage(clientContextRaw)
	return &out, nil
}

func queryScriptDebugRunFullTx(ctx context.Context, tx *storeTx, whereClause string, args ...any) (*ScriptDebugRun, error) {
	query := `SELECT ` + scriptDebugRunHeaderColumns + `, config_json, summary_json, evidence_json, client_context_json FROM script_debug_runs ` + whereClause
	out, err := scanScriptDebugRunFull(tx.QueryRowContext(ctx, query, args...))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrScriptDebugRunNotFound
		}
		return nil, err
	}
	return out, nil
}

// SaveScriptDebugRun inserts a new saved debug run or returns the existing record
// when source_session_id has already been persisted for the same project and script.
func (s *SQLiteStore) SaveScriptDebugRun(ctx context.Context, run ScriptDebugRun) (*ScriptDebugRun, bool, error) {
	normalized, err := normalizeScriptDebugRunForSave(run)
	if err != nil {
		return nil, false, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	// Key-share the owning project before locking the script row so concurrent
	// project deletion (projects FOR UPDATE -> scripts DELETE) serializes instead
	// of deadlocking on the project_id foreign key.
	if err := keyShareOwningProjectFirstContext(ctx, tx, normalized.ProjectID); err != nil {
		return nil, false, err
	}

	scriptQuery := `SELECT project_id FROM scripts WHERE id = ?`
	if tx.dialect == storeDialectPostgres {
		scriptQuery += ` FOR UPDATE`
	}
	var scriptProjectID string
	if err := tx.QueryRowContext(ctx, scriptQuery, normalized.ScriptID).Scan(&scriptProjectID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, ErrScriptDebugRunScriptNotFound
		}
		return nil, false, err
	}
	if scriptProjectID != normalized.ProjectID {
		return nil, false, ErrScriptDebugRunScriptNotFound
	}

	now := time.Now().UTC()

	// Idempotency by source_session_id precedes the per-script cap so retrying a
	// completed save on a full 20-run script still returns the saved run.
	// Expired unpruned rows are replaced rather than returned, matching read visibility.
	existing, err := queryScriptDebugRunFullTx(ctx, tx, `WHERE source_session_id = ?`, normalized.SourceSessionID)
	if err == nil {
		if existing.ProjectID != normalized.ProjectID || existing.ScriptID != normalized.ScriptID {
			return nil, false, ErrScriptDebugRunInvalid
		}
		if existing.ExpiresAt.After(now) {
			if err := tx.Commit(); err != nil {
				return nil, false, err
			}
			return existing, false, nil
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM script_debug_runs WHERE id = ?`, existing.ID); err != nil {
			return nil, false, err
		}
	} else if !errors.Is(err, ErrScriptDebugRunNotFound) {
		return nil, false, err
	}

	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM script_debug_runs WHERE script_id = ? AND expires_at > ?`, normalized.ScriptID, now).Scan(&count); err != nil {
		return nil, false, err
	}
	if count >= MaxSavedDebugRunsPerScript {
		return nil, false, ErrScriptDebugRunLimit
	}

	summaryStr := ""
	if len(normalized.Summary) > 0 {
		summaryStr = string(normalized.Summary)
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO script_debug_runs (
			id, project_id, script_id, source_session_id, name, note, mode, outcome, protocol,
			script_content_revision, script_content_hash, vusers, stop_mode, iterations, duration_ms,
			started_at, completed_at, header_json, config_json, summary_json, evidence_json, client_context_json,
			evidence_bytes, created_by, created_at, expires_at
		) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		normalized.ID, normalized.ProjectID, normalized.ScriptID, normalized.SourceSessionID,
		normalized.Name, normalized.Note, normalized.Mode, normalized.Outcome, normalized.Protocol,
		normalized.ScriptContentRevision, normalized.ScriptContentHash, normalized.VUsers,
		normalized.StopMode, normalized.Iterations, normalized.DurationMS,
		normalized.StartedAt, normalized.CompletedAt,
		string(normalized.Header), string(normalized.Config), summaryStr,
		string(normalized.Evidence), string(normalized.ClientContext),
		normalized.EvidenceBytes, normalized.CreatedBy, normalized.CreatedAt, normalized.ExpiresAt,
	); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return &normalized, true, nil
}

// ListScriptDebugRuns lists viewer-readable saved debug run headers for a script,
// newest first, capped at MaxListedSavedDebugRuns (50).
func (s *SQLiteStore) ListScriptDebugRuns(ctx context.Context, projectID, scriptID, mode string, limit int) ([]ScriptDebugRunHeader, error) {
	projectID = strings.TrimSpace(projectID)
	scriptID = strings.TrimSpace(scriptID)
	mode = strings.TrimSpace(mode)
	if projectID == "" || scriptID == "" {
		return nil, fmt.Errorf("%w: project_id and script_id are required", ErrScriptDebugRunInvalid)
	}
	if mode != "" && !isValidScriptDebugRunMode(mode) {
		return nil, fmt.Errorf("%w: invalid mode filter", ErrScriptDebugRunInvalid)
	}
	if limit <= 0 || limit > MaxListedSavedDebugRuns {
		limit = MaxListedSavedDebugRuns
	}
	now := time.Now().UTC()
	var query string
	var args []any
	if mode != "" {
		query = `SELECT ` + scriptDebugRunHeaderColumns + ` FROM script_debug_runs WHERE project_id = ? AND script_id = ? AND mode = ? AND expires_at > ? ORDER BY created_at DESC, id DESC LIMIT ?`
		args = []any{projectID, scriptID, mode, now, limit}
	} else {
		query = `SELECT ` + scriptDebugRunHeaderColumns + ` FROM script_debug_runs WHERE project_id = ? AND script_id = ? AND expires_at > ? ORDER BY created_at DESC, id DESC LIMIT ?`
		args = []any{projectID, scriptID, now, limit}
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []ScriptDebugRunHeader{}
	for rows.Next() {
		h, err := scanScriptDebugRunHeader(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// GetScriptDebugRunMeta returns header, config, and (for multi-VUser runs) summary
// without reading editor-only evidence or client context.
func (s *SQLiteStore) GetScriptDebugRunMeta(ctx context.Context, projectID, scriptID, runID string) (*ScriptDebugRunMeta, error) {
	now := time.Now().UTC()
	row := s.db.QueryRowContext(
		ctx,
		`SELECT `+scriptDebugRunHeaderColumns+`, config_json, summary_json FROM script_debug_runs WHERE project_id = ? AND script_id = ? AND id = ? AND expires_at > ?`,
		strings.TrimSpace(projectID), strings.TrimSpace(scriptID), strings.TrimSpace(runID), now,
	)
	var out ScriptDebugRunMeta
	var headerRaw, configRaw, summaryRaw string
	if err := row.Scan(
		&out.ID, &out.ProjectID, &out.ScriptID, &out.SourceSessionID, &out.Name, &out.Note, &out.Mode, &out.Outcome, &out.Protocol,
		&out.ScriptContentRevision, &out.ScriptContentHash, &out.VUsers, &out.StopMode, &out.Iterations, &out.DurationMS,
		&out.StartedAt, &out.CompletedAt, &headerRaw, &out.EvidenceBytes, &out.CreatedBy, &out.CreatedAt, &out.ExpiresAt,
		&configRaw, &summaryRaw,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrScriptDebugRunNotFound
		}
		return nil, err
	}
	out.StartedAt = out.StartedAt.UTC()
	out.CompletedAt = out.CompletedAt.UTC()
	out.CreatedAt = out.CreatedAt.UTC()
	out.ExpiresAt = out.ExpiresAt.UTC()
	out.Header = json.RawMessage(headerRaw)
	out.Config = json.RawMessage(configRaw)
	if out.Mode == ScriptDebugRunModeConcurrency && summaryRaw != "" {
		out.Summary = json.RawMessage(summaryRaw)
	}
	return &out, nil
}

// GetScriptDebugRunFull returns the complete saved run including evidence and client context.
func (s *SQLiteStore) GetScriptDebugRunFull(ctx context.Context, projectID, scriptID, runID string) (*ScriptDebugRun, error) {
	now := time.Now().UTC()
	query := `SELECT ` + scriptDebugRunHeaderColumns + `, config_json, summary_json, evidence_json, client_context_json FROM script_debug_runs WHERE project_id = ? AND script_id = ? AND id = ? AND expires_at > ?`
	out, err := scanScriptDebugRunFull(s.db.QueryRowContext(
		ctx,
		query,
		strings.TrimSpace(projectID), strings.TrimSpace(scriptID), strings.TrimSpace(runID), now,
	))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrScriptDebugRunNotFound
		}
		return nil, err
	}
	if out.Mode == ScriptDebugRunModeSingle {
		out.Summary = nil
	}
	return out, nil
}

// DeleteScriptDebugRun removes a saved debug run scoped to project and script.
func (s *SQLiteStore) DeleteScriptDebugRun(ctx context.Context, projectID, scriptID, runID string) error {
	res, err := s.db.ExecContext(
		ctx,
		`DELETE FROM script_debug_runs WHERE project_id = ? AND script_id = ? AND id = ?`,
		strings.TrimSpace(projectID), strings.TrimSpace(scriptID), strings.TrimSpace(runID),
	)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrScriptDebugRunNotFound
	}
	return nil
}

// PruneExpiredScriptDebugRuns deletes saved debug runs whose expires_at timestamp is at or before before.
func (s *SQLiteStore) PruneExpiredScriptDebugRuns(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM script_debug_runs WHERE expires_at <= ?`, before.UTC())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
