package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// RCAAnalysisIndex is what a completed root-cause analysis concluded, as the
// runs of a scenario are compared by. The store fills in the run's side: its
// project, scenario and start, and the analysis's revision and completion.
type RCAAnalysisIndex struct {
	AnalysisID   string
	ProjectID    string
	ScenarioID   string
	TestID       string
	Revision     int64
	RunStartedAt time.Time
	CompletedAt  time.Time

	Outcome    string
	Engine     string
	Validity   string
	Acceptance string
	// Measured is what the analysis could judge, and Workload the load its run
	// offered; both are JSON, or empty when not known.
	Measured json.RawMessage
	Workload json.RawMessage
	// Hypotheses are its conclusions, the first ranked 1.
	Hypotheses []RCAIndexedHypothesis
}

// RCAIndexedHypothesis is one hypothesis of an RCAAnalysisIndex.
type RCAIndexedHypothesis struct {
	Rank       int
	CauseKey   string
	CauseLocus string
	Hypothesis string
	Signature  string
	Title      string
	Place      string
	Confidence string
	Severity   string
}

// RCAHistoryStore compares the root-cause analyses of a scenario's runs.
type RCAHistoryStore interface {
	// CompleteRCAAnalysisIndexed is CompleteRCAAnalysisFenced with the rows the
	// analysis is compared with other runs' by, in one transaction.
	CompleteRCAAnalysisIndexed(id, owner, state string, payload []byte, now time.Time, leaseName, leaseOwner string, generation uint64, index *RCAAnalysisIndex) (bool, error)
	// IndexRCAAnalysis adds the rows of a completed analysis that has none.
	IndexRCAAnalysis(id string, index *RCAAnalysisIndex) error
	// UnindexedRCAAnalyses are the latest completed analyses of a scenario's
	// newest runs that have no rows yet.
	UnindexedRCAAnalyses(project, scenario string, limit int) ([]*RCAAnalysis, error)
	// RCAScenarioHistory is the latest completed analysis of each of a
	// scenario's runs that started no later than a moment, the newest first.
	RCAScenarioHistory(project, scenario string, until time.Time, limit int) ([]RCAAnalysisIndex, error)
	// LastGoodRCARun is the newest run of a scenario before another, by when they
	// started and then by their test IDs, whose latest completed analysis has this
	// acceptance and validity, or nil. Without a test ID it is one that started before
	// that moment.
	LastGoodRCARun(project, scenario string, before time.Time, beforeTest, acceptance, validity string) (*RCAAnalysisIndex, error)
}

const rcaIndexColumns = `analysis_id, rank, project_id, scenario_id, test_id, revision, run_started_at, completed_at, outcome, engine, validity, acceptance, measured, workload, cause_key, cause_locus, hypothesis, signature, title, place, confidence, severity`

// rcaIndexQuestions are the placeholders of one row.
var rcaIndexQuestions = strings.TrimSuffix(strings.Repeat("?, ", strings.Count(rcaIndexColumns, ",")+1), ", ")

// indexRCAAnalysisTx writes an analysis's rows from what the store has of its
// run. The caller has recorded the analysis as completed.
func indexRCAAnalysisTx(tx *storeTx, id string, index *RCAAnalysisIndex) error {
	if index == nil {
		return nil
	}
	var project, test string
	var scenario sql.NullString
	var revision int64
	var created, completed time.Time
	var submitted, started sql.NullTime
	err := tx.QueryRow(`SELECT a.project_id, a.test_id, a.revision, a.created_at, a.completed_at, t.scenario_id, t.start_time, t.started_at FROM rca_analyses a JOIN tests t ON t.id = a.test_id WHERE a.id = ? AND a.state = ?`, id, RCAStateCompleted).
		Scan(&project, &test, &revision, &created, &completed, &scenario, &submitted, &started)
	if err != nil {
		return fmt.Errorf("read the root-cause analysis to index: %w", err)
	}
	// start_time is when the run was submitted, which may be long before.
	runStarted := created
	for _, at := range []sql.NullTime{started, submitted} {
		if at.Valid && !at.Time.IsZero() {
			runStarted = at.Time
			break
		}
	}
	if strings.TrimSpace(scenario.String) == "" {
		scenario = sql.NullString{}
	}
	row := func(rank int, outcome, engine, validity, acceptance, measured, workload string, h RCAIndexedHypothesis) error {
		_, err := tx.Exec(`INSERT INTO rca_hypothesis_index(`+rcaIndexColumns+`) VALUES(`+rcaIndexQuestions+`) ON CONFLICT(analysis_id, rank) DO NOTHING`,
			id, rank, project, scenario, test, revision, runStarted.UTC(), completed.UTC(), outcome, engine, validity, acceptance, measured, workload,
			h.CauseKey, h.CauseLocus, h.Hypothesis, h.Signature, h.Title, h.Place, h.Confidence, h.Severity)
		return err
	}
	if err := row(0, index.Outcome, index.Engine, index.Validity, index.Acceptance, string(index.Measured), string(index.Workload), RCAIndexedHypothesis{}); err != nil {
		return err
	}
	for i, h := range index.Hypotheses {
		if err := row(i+1, "", "", "", "", "", "", h); err != nil {
			return err
		}
	}
	return nil
}

// IndexRCAAnalysis adds the rows of a completed analysis that has none. One that
// another request indexed first stays as it is.
func (s *SQLiteStore) IndexRCAAnalysis(id string, index *RCAAnalysisIndex) error {
	if strings.TrimSpace(id) == "" || index == nil {
		return errors.New("invalid root-cause analysis index")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := indexRCAAnalysisTx(tx, id, index); err != nil {
		return err
	}
	return tx.Commit()
}

// UnindexedRCAAnalyses are the latest completed analyses of a scenario's newest
// runs that have no rows yet.
func (s *SQLiteStore) UnindexedRCAAnalyses(project, scenario string, limit int) ([]*RCAAnalysis, error) {
	project, scenario = strings.TrimSpace(project), strings.TrimSpace(scenario)
	if project == "" || scenario == "" || limit <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT a.id, a.project_id, a.test_id, a.revision, a.state, a.created_at, a.completed_at, a.input_digest, a.origin, a.payload
		FROM rca_analyses a JOIN tests t ON t.id = a.test_id
		WHERE a.project_id = ? AND t.scenario_id = ? AND a.state = ?
			AND NOT EXISTS (SELECT 1 FROM rca_analyses n WHERE n.test_id = a.test_id AND n.state = ? AND n.revision > a.revision)
			AND NOT EXISTS (SELECT 1 FROM rca_hypothesis_index x WHERE x.analysis_id = a.id)
		ORDER BY a.completed_at DESC, a.id LIMIT ?`, project, scenario, RCAStateCompleted, RCAStateCompleted, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*RCAAnalysis
	for rows.Next() {
		var a RCAAnalysis
		var completed sql.NullTime
		var payload string
		if err := rows.Scan(&a.ID, &a.ProjectID, &a.TestID, &a.Revision, &a.State, &a.CreatedAt, &completed, &a.InputDigest, &a.Origin, &payload); err != nil {
			return nil, err
		}
		if completed.Valid {
			a.CompletedAt = &completed.Time
		}
		a.Payload = json.RawMessage(payload)
		out = append(out, &a)
	}
	return out, rows.Err()
}

// RCAScenarioHistory is the latest completed analysis of each of a scenario's
// runs that started no later than until, the newest run first.
func (s *SQLiteStore) RCAScenarioHistory(project, scenario string, until time.Time, limit int) ([]RCAAnalysisIndex, error) {
	project, scenario = strings.TrimSpace(project), strings.TrimSpace(scenario)
	if project == "" || scenario == "" || limit <= 0 {
		return nil, nil
	}
	headers, err := s.rcaIndexRows(`SELECT `+rcaIndexColumns+` FROM rca_hypothesis_index h
		WHERE project_id = ? AND scenario_id = ? AND rank = 0 AND run_started_at <= ?
			AND NOT EXISTS (SELECT 1 FROM rca_hypothesis_index n WHERE n.test_id = h.test_id AND n.rank = 0 AND n.revision > h.revision)
		ORDER BY run_started_at DESC, test_id DESC LIMIT ?`, project, scenario, until.UTC(), limit)
	if err != nil || len(headers) == 0 {
		return nil, err
	}
	at, ids := map[string]int{}, make([]any, 0, len(headers))
	out := make([]RCAAnalysisIndex, 0, len(headers))
	for _, h := range headers {
		at[h.AnalysisID] = len(out)
		ids, out = append(ids, h.AnalysisID), append(out, h.RCAAnalysisIndex)
	}
	for some := range slices.Chunk(ids, 200) {
		causes, err := s.rcaIndexRows(`SELECT `+rcaIndexColumns+` FROM rca_hypothesis_index WHERE rank > 0 AND analysis_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(some)), ",")+`) ORDER BY analysis_id, rank`, some...)
		if err != nil {
			return nil, err
		}
		for _, c := range causes {
			into := &out[at[c.AnalysisID]]
			into.Hypotheses = append(into.Hypotheses, c.hypothesis)
		}
	}
	return out, nil
}

// LastGoodRCARun is the newest run of a scenario before another, by when they
// started and then by their test IDs, whose latest completed analysis has this
// acceptance and validity, or nil. Without a test ID it is one that started before
// that moment.
func (s *SQLiteStore) LastGoodRCARun(project, scenario string, before time.Time, beforeTest, acceptance, validity string) (*RCAAnalysisIndex, error) {
	found, err := s.rcaIndexRows(`SELECT `+rcaIndexColumns+` FROM rca_hypothesis_index h
		WHERE project_id = ? AND scenario_id = ? AND rank = 0 AND (run_started_at < ? OR run_started_at = ? AND test_id < ?) AND acceptance = ? AND validity = ?
			AND NOT EXISTS (SELECT 1 FROM rca_hypothesis_index n WHERE n.test_id = h.test_id AND n.rank = 0 AND n.revision > h.revision)
		ORDER BY run_started_at DESC, test_id DESC LIMIT 1`, strings.TrimSpace(project), strings.TrimSpace(scenario), before.UTC(), before.UTC(), beforeTest, acceptance, validity)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0].RCAAnalysisIndex, nil
}

type rcaIndexRow struct {
	RCAAnalysisIndex
	hypothesis RCAIndexedHypothesis
}

func (s *SQLiteStore) rcaIndexRows(query string, args ...any) ([]rcaIndexRow, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []rcaIndexRow
	for rows.Next() {
		var r rcaIndexRow
		var scenario sql.NullString
		var measured, workload string
		h := &r.hypothesis
		if err := rows.Scan(&r.AnalysisID, &h.Rank, &r.ProjectID, &scenario, &r.TestID, &r.Revision, &r.RunStartedAt, &r.CompletedAt, &r.Outcome, &r.Engine, &r.Validity, &r.Acceptance, &measured, &workload,
			&h.CauseKey, &h.CauseLocus, &h.Hypothesis, &h.Signature, &h.Title, &h.Place, &h.Confidence, &h.Severity); err != nil {
			return nil, err
		}
		r.ScenarioID, r.RunStartedAt, r.CompletedAt = scenario.String, r.RunStartedAt.UTC(), r.CompletedAt.UTC()
		if measured != "" {
			r.Measured = json.RawMessage(measured)
		}
		if workload != "" {
			r.Workload = json.RawMessage(workload)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
