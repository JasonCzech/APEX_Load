package storage

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
)

const (
	// MaxRCAVerdictsPerAnalysis bounds the verdicts one analysis keeps, those
	// superseded included.
	MaxRCAVerdictsPerAnalysis = 200
	// MaxRCAVerdictsPerAuthor bounds those of one author, so that nobody uses up
	// an analysis's.
	MaxRCAVerdictsPerAuthor = 50
	// MaxRCAAcceptedCausesPerProject bounds the causes a project has accepted,
	// those that lapsed included.
	MaxRCAAcceptedCausesPerProject = 500

	maxRCAVerdictName = 512
	maxRCAVerdictText = 4 << 10
)

// What an analyst says of a hypothesis, or of an analysis as a whole.
const (
	RCAVerdictConfirmed = "confirmed"
	// RCAVerdictRejected on an analysis as a whole says that none of its
	// hypotheses was right.
	RCAVerdictRejected = "rejected"
	// RCAVerdictActualCause names the cause that it was instead.
	RCAVerdictActualCause = "actual_cause"
)

var (
	// ErrRCAVerdictLimit means an analysis already holds the most verdicts it
	// keeps, of the author or in all.
	ErrRCAVerdictLimit = errors.New("analysis verdict limit reached")
	// ErrRCAAcceptedCauseLimit means a project has accepted the most causes it may.
	ErrRCAAcceptedCauseLimit = errors.New("accepted cause limit reached; remove one that lapsed")
)

// RCAVerdict is what an analyst said of a hypothesis, or of an analysis as a
// whole when Hypothesis is empty. It is stored apart from the analysis and never
// changes it.
type RCAVerdict struct {
	ID         string
	ProjectID  string
	TestID     string
	AnalysisID string
	// Hypothesis to Engine are what was judged: the hypothesis's ID, the cause it
	// names and where, and the evidence and engine of the analysis.
	Hypothesis     string
	CauseKey       string
	CauseLocus     string
	Signature      string
	Place          string
	EvidenceDigest string
	Engine         string

	Verdict         string
	ActualSignature string
	ActualCause     string
	FaultStart      *time.Time
	FaultEnd        *time.Time
	Note            string

	CreatedAt  time.Time
	CreatedBy  string
	AuthorKind string
	AuthorName string
	// SupersededAt is when the author's next verdict took this one's place.
	SupersededAt *time.Time
}

// RCAProjectVerdict is a verdict that stands and the run it is of.
type RCAProjectVerdict struct {
	RCAVerdict
	Revision int64
	// HasArchive says that the run's archive is still kept.
	HasArchive bool
}

// RCAAcceptedCause is a cause that a project has accepted until ExpiresAt.
type RCAAcceptedCause struct {
	ProjectID  string
	CauseKey   string
	Signature  string
	Place      string
	Reason     string
	CreatedAt  time.Time
	CreatedBy  string
	AuthorName string
	ExpiresAt  time.Time
}

// RCAVerdictStore keeps what analysts say of root-cause analyses.
type RCAVerdictStore interface {
	// CreateRCAVerdict stores a verdict on an existing analysis in place of the
	// author's earlier ones that it contradicts, which stay as history. It returns
	// ErrRCAVerdictLimit when the analysis holds the most it keeps, of the author
	// or in all.
	CreateRCAVerdict(RCAVerdict) (*RCAVerdict, error)
	// ListRCAVerdicts are an analysis's verdicts, the oldest first.
	ListRCAVerdicts(project, test, analysis string) ([]RCAVerdict, error)
	// CurrentRCAVerdicts are the verdicts of a project that stand, the newest
	// first.
	CurrentRCAVerdicts(project string, limit int) ([]RCAProjectVerdict, error)

	// AcceptRCACause accepts a cause, or replaces how it was accepted.
	AcceptRCACause(RCAAcceptedCause) (*RCAAcceptedCause, error)
	// RemoveRCAAcceptedCause reports whether there was one to remove.
	RemoveRCAAcceptedCause(project, causeKey string) (bool, error)
	// ListRCAAcceptedCauses are the causes a project has accepted, those that
	// lapsed included, the first to lapse first.
	ListRCAAcceptedCauses(project string) ([]RCAAcceptedCause, error)
	// FindRCACause is a cause as the project's newest indexed analysis that found
	// it names it, or nil.
	FindRCACause(project, causeKey string) (*RCAIndexedHypothesis, error)
}

const rcaVerdictColumns = `id, project_id, test_id, analysis_id, hypothesis, cause_key, cause_locus, signature, place, evidence_digest, engine, verdict, actual_signature, actual_cause, fault_start, fault_end, note, created_at, created_by, author_kind, author_name, superseded_at`

var rcaVerdictQuestions = strings.TrimSuffix(strings.Repeat("?, ", strings.Count(rcaVerdictColumns, ",")+1), ", ")

func (v RCAVerdict) valid() bool {
	switch v.Verdict {
	case RCAVerdictConfirmed:
		if v.Hypothesis == "" || v.ActualSignature != "" || v.ActualCause != "" {
			return false
		}
	case RCAVerdictRejected:
		if v.ActualSignature != "" || v.ActualCause != "" {
			return false
		}
	case RCAVerdictActualCause:
		if v.ActualSignature == "" && v.ActualCause == "" {
			return false
		}
	default:
		return false
	}
	for _, name := range []string{v.Hypothesis, v.CauseKey, v.CauseLocus, v.Signature, v.Place, v.EvidenceDigest, v.Engine, v.ActualSignature, v.CreatedBy, v.AuthorKind, v.AuthorName} {
		if len(name) > maxRCAVerdictName {
			return false
		}
	}
	return v.CreatedBy != "" && len(v.ActualCause) <= maxRCAVerdictText && len(v.Note) <= maxRCAVerdictText &&
		(v.FaultEnd == nil || v.FaultStart != nil && v.FaultEnd.After(*v.FaultStart))
}

func storedTimePtr(at *time.Time) *time.Time {
	if at == nil || at.IsZero() {
		return nil
	}
	stored := at.UTC().Truncate(time.Microsecond)
	return &stored
}

// insertRCAVerdictTx stores a verdict. One that stands takes the place of the
// author's earlier ones on the same subject, and of those it contradicts: that
// none was right and that one was cannot both stand.
func insertRCAVerdictTx(tx *storeTx, v *RCAVerdict) error {
	if v.SupersededAt == nil {
		if _, err := tx.Exec(`UPDATE rca_verdicts SET superseded_at = ? WHERE analysis_id = ? AND created_by = ? AND superseded_at IS NULL
			AND (hypothesis = ? OR (? = '' AND verdict = ?) OR (? = ? AND hypothesis = ''))`,
			v.CreatedAt, v.AnalysisID, v.CreatedBy, v.Hypothesis, v.Hypothesis, RCAVerdictConfirmed, v.Verdict, RCAVerdictConfirmed); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`INSERT INTO rca_verdicts(`+rcaVerdictColumns+`) VALUES(`+rcaVerdictQuestions+`)`,
		v.ID, v.ProjectID, v.TestID, v.AnalysisID, v.Hypothesis, v.CauseKey, v.CauseLocus, v.Signature, v.Place, v.EvidenceDigest, v.Engine, v.Verdict, v.ActualSignature, v.ActualCause,
		v.FaultStart, v.FaultEnd, v.Note, v.CreatedAt, v.CreatedBy, v.AuthorKind, v.AuthorName, v.SupersededAt)
	return err
}

func (s *SQLiteStore) CreateRCAVerdict(v RCAVerdict) (*RCAVerdict, error) {
	v.ProjectID, v.CreatedBy = normalizeProjectID(v.ProjectID), strings.TrimSpace(v.CreatedBy)
	if v.ID == "" || v.TestID == "" || v.AnalysisID == "" || !v.valid() {
		return nil, errors.New("invalid root-cause verdict")
	}
	if v.CreatedAt.IsZero() {
		v.CreatedAt = time.Now()
	}
	v.CreatedAt = v.CreatedAt.UTC().Truncate(time.Microsecond)
	v.FaultStart, v.FaultEnd, v.SupersededAt = storedTimePtr(v.FaultStart), storedTimePtr(v.FaultEnd), nil
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := lockRCARunTx(tx, v.ProjectID, v.TestID); err != nil {
		return nil, err
	}
	var owner string
	if err := tx.QueryRow(`SELECT test_id FROM rca_analyses WHERE id = ? AND project_id = ?`, v.AnalysisID, v.ProjectID).Scan(&owner); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if owner != v.TestID {
		return nil, errors.New("root-cause analysis not found")
	}
	var n, own int
	if err := tx.QueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN created_by = ? THEN 1 ELSE 0 END), 0) FROM rca_verdicts WHERE analysis_id = ?`, v.CreatedBy, v.AnalysisID).Scan(&n, &own); err != nil {
		return nil, err
	}
	if n >= MaxRCAVerdictsPerAnalysis || own >= MaxRCAVerdictsPerAuthor {
		return nil, ErrRCAVerdictLimit
	}
	if err := insertRCAVerdictTx(tx, &v); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &v, nil
}

// importRCAVerdictsTx stores the verdicts an imported analysis came with. Ones
// that are not whole are left out.
func importRCAVerdictsTx(tx *storeTx, project, test, analysis string, fallback time.Time, verdicts []RCAVerdict) error {
	stored := 0
	for _, v := range verdicts {
		if stored >= MaxRCAVerdictsPerAnalysis {
			return nil
		}
		v.ID, v.ProjectID, v.TestID, v.AnalysisID = uuid.NewString(), project, test, analysis
		v.CreatedBy = boundedtext.TruncateUTF8(strings.TrimSpace(v.CreatedBy), maxRCAVerdictName)
		if !v.valid() {
			continue
		}
		if v.CreatedAt.IsZero() {
			v.CreatedAt = fallback
		}
		v.CreatedAt = v.CreatedAt.UTC().Truncate(time.Microsecond)
		v.FaultStart, v.FaultEnd, v.SupersededAt = storedTimePtr(v.FaultStart), storedTimePtr(v.FaultEnd), storedTimePtr(v.SupersededAt)
		if err := insertRCAVerdictTx(tx, &v); err != nil {
			return err
		}
		stored++
	}
	return nil
}

// rcaVerdictInto are the places a row's verdict columns are read into, and what
// completes the verdict after that.
func rcaVerdictInto(v *RCAVerdict) (into []any, done func()) {
	var start, end, superseded sql.NullTime
	into = []any{&v.ID, &v.ProjectID, &v.TestID, &v.AnalysisID, &v.Hypothesis, &v.CauseKey, &v.CauseLocus, &v.Signature, &v.Place, &v.EvidenceDigest, &v.Engine, &v.Verdict, &v.ActualSignature, &v.ActualCause,
		&start, &end, &v.Note, &v.CreatedAt, &v.CreatedBy, &v.AuthorKind, &v.AuthorName, &superseded}
	return into, func() {
		v.CreatedAt = v.CreatedAt.UTC()
		for _, at := range []struct {
			from sql.NullTime
			to   **time.Time
		}{{start, &v.FaultStart}, {end, &v.FaultEnd}, {superseded, &v.SupersededAt}} {
			if at.from.Valid {
				utc := at.from.Time.UTC()
				*at.to = &utc
			}
		}
	}
}

func (s *SQLiteStore) ListRCAVerdicts(project, test, analysis string) ([]RCAVerdict, error) {
	rows, err := s.db.Query(`SELECT `+rcaVerdictColumns+` FROM rca_verdicts WHERE project_id = ? AND test_id = ? AND analysis_id = ? ORDER BY created_at, id`, normalizeProjectID(project), test, analysis)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RCAVerdict{}
	for rows.Next() {
		var v RCAVerdict
		into, done := rcaVerdictInto(&v)
		if err := rows.Scan(into...); err != nil {
			return nil, err
		}
		done()
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) CurrentRCAVerdicts(project string, limit int) ([]RCAProjectVerdict, error) {
	rows, err := s.db.Query(`SELECT v.`+strings.ReplaceAll(rcaVerdictColumns, ", ", ", v.")+`, a.revision,
			CASE WHEN EXISTS (SELECT 1 FROM run_archives r WHERE r.test_id = v.test_id) THEN 1 ELSE 0 END
		FROM rca_verdicts v JOIN rca_analyses a ON a.id = v.analysis_id
		WHERE v.project_id = ? AND v.superseded_at IS NULL ORDER BY v.created_at DESC, v.id LIMIT ?`, normalizeProjectID(project), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RCAProjectVerdict{}
	for rows.Next() {
		var v RCAProjectVerdict
		var archived int
		into, done := rcaVerdictInto(&v.RCAVerdict)
		if err := rows.Scan(append(into, &v.Revision, &archived)...); err != nil {
			return nil, err
		}
		done()
		v.HasArchive = archived == 1
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) AcceptRCACause(c RCAAcceptedCause) (*RCAAcceptedCause, error) {
	c.ProjectID, c.CreatedBy, c.Reason = normalizeProjectID(c.ProjectID), strings.TrimSpace(c.CreatedBy), strings.TrimSpace(c.Reason)
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now()
	}
	c.CreatedAt, c.ExpiresAt = c.CreatedAt.UTC().Truncate(time.Microsecond), c.ExpiresAt.UTC().Truncate(time.Microsecond)
	if c.CauseKey == "" || c.Reason == "" || len(c.Reason) > maxRCAVerdictText || c.CreatedBy == "" || !c.ExpiresAt.After(c.CreatedAt) {
		return nil, errors.New("invalid accepted cause")
	}
	for _, name := range []string{c.CauseKey, c.Signature, c.Place, c.CreatedBy, c.AuthorName} {
		if len(name) > maxRCAVerdictName {
			return nil, errors.New("invalid accepted cause")
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := lockProjectForOwnedMutation(tx, c.ProjectID); err != nil {
		return nil, err
	}
	var others int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM rca_accepted_causes WHERE project_id = ? AND cause_key <> ?`, c.ProjectID, c.CauseKey).Scan(&others); err != nil {
		return nil, err
	}
	if others >= MaxRCAAcceptedCausesPerProject {
		return nil, ErrRCAAcceptedCauseLimit
	}
	if _, err := tx.Exec(`INSERT INTO rca_accepted_causes(project_id, cause_key, signature, place, reason, created_at, created_by, author_name, expires_at) VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(project_id, cause_key) DO UPDATE SET signature = excluded.signature, place = excluded.place, reason = excluded.reason, created_at = excluded.created_at, created_by = excluded.created_by, author_name = excluded.author_name, expires_at = excluded.expires_at`,
		c.ProjectID, c.CauseKey, c.Signature, c.Place, c.Reason, c.CreatedAt, c.CreatedBy, c.AuthorName, c.ExpiresAt); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *SQLiteStore) RemoveRCAAcceptedCause(project, causeKey string) (bool, error) {
	result, err := s.db.Exec(`DELETE FROM rca_accepted_causes WHERE project_id = ? AND cause_key = ?`, normalizeProjectID(project), causeKey)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

func (s *SQLiteStore) ListRCAAcceptedCauses(project string) ([]RCAAcceptedCause, error) {
	rows, err := s.db.Query(`SELECT project_id, cause_key, signature, place, reason, created_at, created_by, author_name, expires_at FROM rca_accepted_causes WHERE project_id = ? ORDER BY expires_at, cause_key`, normalizeProjectID(project))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RCAAcceptedCause{}
	for rows.Next() {
		var c RCAAcceptedCause
		if err := rows.Scan(&c.ProjectID, &c.CauseKey, &c.Signature, &c.Place, &c.Reason, &c.CreatedAt, &c.CreatedBy, &c.AuthorName, &c.ExpiresAt); err != nil {
			return nil, err
		}
		c.CreatedAt, c.ExpiresAt = c.CreatedAt.UTC(), c.ExpiresAt.UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) FindRCACause(project, causeKey string) (*RCAIndexedHypothesis, error) {
	if strings.TrimSpace(causeKey) == "" {
		return nil, nil
	}
	found, err := s.rcaIndexRows(`SELECT `+rcaIndexColumns+` FROM rca_hypothesis_index WHERE project_id = ? AND rank > 0 AND cause_key = ? ORDER BY completed_at DESC, analysis_id LIMIT 1`, normalizeProjectID(project), causeKey)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0].hypothesis, nil
}
