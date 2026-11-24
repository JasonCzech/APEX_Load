package storage

import (
	"context"
	"database/sql"
	"errors"
	"github.com/google/uuid"
	"time"
)

// RCAAutoAdmission is a retry intent, not an analysis. Evidence is frozen only
// when admission succeeds. Token is the compare-delete witness: every
// attachment replaces it, so an older admission cannot acknowledge a newer one.
type RCAAutoAdmission struct {
	Version     int       `json:"version"`
	TestID      string    `json:"test_id"`
	ProjectID   string    `json:"project_id"`
	Incarnation string    `json:"incarnation"`
	StartTime   time.Time `json:"start_time"`
	EndTime     time.Time `json:"end_time"`
	Token       string    `json:"token"`
}

// rcaAutoAdmissionVersion is the only intent version this build processes; a
// row of another version is kept and skipped.
const rcaAutoAdmissionVersion = 1

// The intent row references its run, so run and project deletion remove it.
//
// Lock order on PostgreSQL is project, then run, the order project deletion
// takes (lockProjectDeletionRows): the intent and evidence writes that follow
// key-share the project row through their project_id foreign keys, so locking
// the run first would deadlock with a concurrent project delete.
func (s *SQLiteStore) rcaAutoAdmissionIdentity(tx *storeTx, id string) (*RCAAutoAdmission, error) {
	var project string
	if s.db.dialect == storeDialectSQLite {
		if _, err := tx.Exec(`UPDATE tests SET id=id WHERE id=?`, id); err != nil {
			return nil, err
		}
	} else {
		if err := tx.QueryRow(`SELECT COALESCE(NULLIF(project_id,''),?) FROM tests WHERE id=?`, DefaultProjectID, id).Scan(&project); err != nil {
			return nil, err
		}
		var locked string
		if err := tx.QueryRow(`SELECT id FROM projects WHERE id=? FOR KEY SHARE`, project).Scan(&locked); err != nil {
			return nil, err
		}
	}
	q := `SELECT id,COALESCE(NULLIF(project_id,''),?),start_time,end_time,COALESCE(initial_provenance_json,'') FROM tests WHERE id=? AND status IN ` + terminalRunStatusIn + ` AND EXISTS(SELECT 1 FROM projects p WHERE p.id=COALESCE(NULLIF(tests.project_id,''),?)) AND NOT EXISTS(SELECT 1 FROM archive_cleanup_jobs c WHERE c.test_id=tests.id)`
	if s.db.dialect == storeDialectPostgres {
		q += ` FOR UPDATE`
	}
	var in RCAAutoAdmission
	var provenance string
	var end sql.NullTime
	if err := tx.QueryRow(q, joinArgs([]any{DefaultProjectID, id}, terminalRunStatusArgs, []any{DefaultProjectID})...).Scan(&in.TestID, &in.ProjectID, &in.StartTime, &end, &provenance); err != nil {
		return nil, err
	}
	// A run moved to another project between the two reads holds no lock
	// on its new project: treat it as not admissible now; a later retry
	// takes the locks in order again.
	if project != "" && in.ProjectID != project {
		return nil, sql.ErrNoRows
	}
	incarnation, err := testRunIncarnationJSON(provenance)
	if err != nil {
		return nil, err
	}
	in.Version = rcaAutoAdmissionVersion
	in.Incarnation = incarnation
	if end.Valid {
		in.EndTime = end.Time
	}
	return &in, nil
}
func sameRCAAutoAdmission(a, b *RCAAutoAdmission) bool {
	return a.TestID == b.TestID && a.ProjectID == b.ProjectID && a.Incarnation == b.Incarnation && a.StartTime.Equal(b.StartTime) && a.EndTime.Equal(b.EndTime)
}

const rcaAutoAdmissionSelect = `SELECT test_id,project_id,incarnation,start_time,end_time,token,version FROM rca_auto_admissions`

func scanRCAAutoAdmission(row interface{ Scan(...any) error }) (*RCAAutoAdmission, error) {
	var in RCAAutoAdmission
	var end sql.NullTime
	if err := row.Scan(&in.TestID, &in.ProjectID, &in.Incarnation, &in.StartTime, &end, &in.Token, &in.Version); err != nil {
		return nil, err
	}
	if end.Valid {
		in.EndTime = end.Time
	}
	return &in, nil
}

func rcaAutoAdmissionEndTime(in *RCAAutoAdmission) any {
	if in.EndTime.IsZero() {
		return nil
	}
	return in.EndTime.UTC()
}

// storedRCAAutoAdmissionMatches reports whether the stored intent is still the
// one the caller holds: the same version, token and run identity.
func storedRCAAutoAdmissionMatches(stored, in *RCAAutoAdmission) bool {
	return stored.Version == in.Version && stored.Token == in.Token && sameRCAAutoAdmission(stored, in)
}

func (s *SQLiteStore) EnsureRCAAutoAdmission(ctx context.Context, id string) (*RCAAutoAdmission, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	in, err := s.rcaAutoAdmissionIdentity(tx, id)
	if err != nil {
		return nil, err
	}
	var version int
	err = tx.QueryRow(`SELECT version FROM rca_auto_admissions WHERE test_id=?`, in.TestID).Scan(&version)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil && version != rcaAutoAdmissionVersion {
		return nil, errors.New("unsupported RCA auto-admission intent")
	}
	// Each attachment replaces the acknowledgement token, even for the same
	// incarnation: an older admission must not acknowledge a newer refresh.
	in.Token = uuid.NewString()
	if _, err = tx.Exec(`INSERT INTO rca_auto_admissions(test_id,project_id,incarnation,start_time,end_time,token,version) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(test_id) DO UPDATE SET project_id=excluded.project_id,incarnation=excluded.incarnation,start_time=excluded.start_time,end_time=excluded.end_time,token=excluded.token,version=excluded.version`,
		in.TestID, in.ProjectID, in.Incarnation, in.StartTime.UTC(), rcaAutoAdmissionEndTime(in), in.Token, in.Version); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return in, nil
}

// ListRCAAutoAdmissions is a keyset scan on the run id. The returned cursor
// includes unsupported records, so they cannot starve later runs.
func (s *SQLiteStore) ListRCAAutoAdmissions(ctx context.Context, after string, limit int) ([]RCAAutoAdmission, string, error) {
	if limit < 1 || limit > 32 {
		return nil, "", errors.New("invalid RCA admission scan limit")
	}
	rows, err := s.db.QueryContext(ctx, rcaAutoAdmissionSelect+` WHERE test_id>? ORDER BY test_id LIMIT ?`, after, limit)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []RCAAutoAdmission
	next := ""
	for rows.Next() {
		in, err := scanRCAAutoAdmission(rows)
		if err != nil {
			return nil, "", err
		}
		next = in.TestID
		if in.Version != rcaAutoAdmissionVersion || in.Token == "" {
			continue
		}
		out = append(out, *in)
	}
	return out, next, rows.Err()
}

func (s *SQLiteStore) loadRCAAutoAdmissionTx(tx *storeTx, testID string) (*RCAAutoAdmission, error) {
	return scanRCAAutoAdmission(tx.QueryRow(rcaAutoAdmissionSelect+` WHERE test_id=?`, testID))
}

func (s *SQLiteStore) RCAAutoAdmissionCurrent(ctx context.Context, in RCAAutoAdmission) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	current, err := s.rcaAutoAdmissionIdentity(tx, in.TestID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	stored, err := s.loadRCAAutoAdmissionTx(tx, in.TestID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return sameRCAAutoAdmission(current, &in) && storedRCAAutoAdmissionMatches(stored, &in), tx.Commit()
}
func (s *SQLiteStore) FinishRCAAutoAdmission(ctx context.Context, in RCAAutoAdmission) error {
	if in.TestID == "" || in.Token == "" {
		return errors.New("invalid RCA admission completion")
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM rca_auto_admissions WHERE test_id=? AND token=?`, in.TestID, in.Token)
	return err
}

// ErrRCAAutoAdmissionSuperseded refuses publication from a stale retry observer.
var ErrRCAAutoAdmissionSuperseded = errors.New("RCA automatic admission was superseded")

func (s *SQLiteStore) lockRCAAutoAdmissionTx(tx *storeTx, in *RCAAutoAdmission) error {
	if in == nil {
		return nil
	}
	current, err := s.rcaAutoAdmissionIdentity(tx, in.TestID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRCAAutoAdmissionSuperseded
	}
	if err != nil {
		return err
	}
	stored, err := s.loadRCAAutoAdmissionTx(tx, in.TestID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRCAAutoAdmissionSuperseded
	}
	if err != nil {
		return err
	}
	if in.Token == "" || !sameRCAAutoAdmission(current, in) || !storedRCAAutoAdmissionMatches(stored, in) {
		return ErrRCAAutoAdmissionSuperseded
	}
	return nil
}
func (s *SQLiteStore) AppendRCAEvidenceForAutoAdmission(ctx context.Context, in RCAAutoAdmission, payload []byte, now time.Time, reuse func(*RCAEvidenceRevision) bool) (*RCAEvidenceRevision, error) {
	return s.appendRCAEvidenceRevision(ctx, in.ProjectID, in.TestID, payload, now, reuse, &in)
}
func (s *SQLiteStore) CreateRCAAnalysisForAutoAdmission(ctx context.Context, in RCAAutoAdmission, digest string, payload []byte, now time.Time) (*RCAAnalysis, bool, error) {
	return s.createRCAAnalysisWithOrigin(ctx, in.ProjectID, in.TestID, digest, RCAOriginAutomatic, payload, now, &in)
}
