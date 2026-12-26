package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
)

// ThresholdEvaluationRecord captures the persisted threshold_evaluations row
// for a single run so portable dataset exports preserve threshold coverage.
type ThresholdEvaluationRecord struct {
	TestID      string    `json:"test_id"`
	ProjectID   string    `json:"project_id"`
	EvaluatedAt time.Time `json:"evaluated_at"`
	Covered     bool      `json:"covered"`
}

// GetThresholdEvaluation returns the threshold evaluation record for a run,
// or (nil, nil) when no evaluation was recorded.
func (s *SQLiteStore) GetThresholdEvaluation(testID string) (*ThresholdEvaluationRecord, error) {
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return nil, nil
	}
	var rec ThresholdEvaluationRecord
	var covered int64
	err := s.db.QueryRow(`SELECT test_id, project_id, evaluated_at, covered FROM threshold_evaluations WHERE test_id = ?`, testID).
		Scan(&rec.TestID, &rec.ProjectID, &rec.EvaluatedAt, &covered)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec.EvaluatedAt = rec.EvaluatedAt.UTC()
	rec.Covered = covered != 0
	return &rec, nil
}

// ListThresholdIncidentsForTest returns every threshold incident recorded for
// a single run in chronological order.
func (s *SQLiteStore) ListThresholdIncidentsForTest(projectID, testID string) ([]ThresholdIncident, error) {
	projectID = normalizeProjectID(projectID)
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return []ThresholdIncident{}, nil
	}
	rows, err := s.db.Query(thresholdIncidentSelect+` WHERE i.project_id=? AND i.test_id=? ORDER BY i.first_seen_at ASC, i.id ASC`,
		joinArgs(thresholdClosingRunStatusArgs, []any{projectID, testID})...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ThresholdIncident{}
	for rows.Next() {
		item, scanErr := scanThresholdIncident(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		result = append(result, *item)
	}
	return result, rows.Err()
}

// RestoreThresholdEvaluationAndIncidents restores historical threshold
// evaluation and resolved incident records onto an imported terminal run.
func (s *SQLiteStore) RestoreThresholdEvaluationAndIncidents(projectID, testID, testName string, eval *ThresholdEvaluationRecord, incidents []ThresholdIncident) error {
	projectID = normalizeProjectID(projectID)
	testID = strings.TrimSpace(testID)
	if projectID == "" || testID == "" {
		return errors.New("project id and test id are required")
	}
	if eval == nil && len(incidents) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := lockProjectForOwnedMutation(tx, projectID); err != nil {
		return err
	}
	var owner string
	if err := tx.QueryRow(`SELECT project_id FROM tests WHERE id = ?`, testID).Scan(&owner); err != nil {
		return err
	}
	if normalizeProjectID(owner) != projectID {
		return errors.New("test belongs to another project")
	}
	if eval != nil && !eval.EvaluatedAt.IsZero() {
		coverage := 0
		if eval.Covered {
			coverage = 1
		}
		if _, err := tx.Exec(`INSERT INTO threshold_evaluations(test_id, project_id, evaluated_at, covered) VALUES (?, ?, ?, ?)
			ON CONFLICT(test_id) DO NOTHING`, testID, projectID, eval.EvaluatedAt.UTC().Truncate(time.Microsecond), coverage); err != nil {
			return err
		}
	}
	fallbackName := strings.TrimSpace(testName)
	for _, incident := range incidents {
		key := strings.TrimSpace(incident.Key)
		if key == "" || incident.FirstSeenAt.IsZero() || incident.LastSeenAt.IsZero() {
			continue
		}
		payloadMap := incident.Payload
		if payloadMap == nil {
			payloadMap = map[string]any{}
		}
		payload, err := json.Marshal(payloadMap)
		if err != nil {
			return fmt.Errorf("marshal threshold incident payload: %w", err)
		}
		severity := "warning"
		if incident.Severity == "danger" {
			severity = "danger"
		}
		firstSeen := incident.FirstSeenAt.UTC().Truncate(time.Microsecond)
		lastSeen := incident.LastSeenAt.UTC().Truncate(time.Microsecond)
		resolvedAt := lastSeen
		if incident.ResolvedAt != nil && !incident.ResolvedAt.IsZero() {
			resolvedAt = incident.ResolvedAt.UTC().Truncate(time.Microsecond)
		}
		var acknowledgedAt any
		acknowledgedBy := strings.TrimSpace(incident.AcknowledgedBy)
		if incident.AcknowledgedAt != nil && !incident.AcknowledgedAt.IsZero() {
			acknowledgedAt = incident.AcknowledgedAt.UTC().Truncate(time.Microsecond)
		} else {
			acknowledgedBy = ""
		}
		rowName := fallbackName
		if rowName == "" {
			rowName = strings.TrimSpace(incident.TestName)
		}
		if rowName == "" {
			rowName = testID
		}
		if _, err := tx.Exec(`INSERT INTO threshold_incidents(id, project_id, test_id, test_name, incident_key, severity, payload_json, active, first_seen_at, last_seen_at, resolved_at, acknowledged_by, acknowledged_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, FALSE, ?, ?, ?, ?, ?)`,
			uuid.NewString(), projectID, testID, rowName, key, severity, string(payload), firstSeen, lastSeen, resolvedAt, acknowledgedBy, acknowledgedAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ImportCompletedRCAAnalysis inserts a pre-computed completed root-cause
// analysis, its verdicts and its bounded critiques onto an imported run with fresh IDs and a
// monotonic revision, without requiring a live worker lease.
func (s *SQLiteStore) ImportCompletedRCAAnalysis(analysis *RCAAnalysis, critiques []RCACritique) error {
	if analysis == nil {
		return errors.New("root-cause analysis is required")
	}
	project := normalizeProjectID(analysis.ProjectID)
	test := strings.TrimSpace(analysis.TestID)
	if project == "" || test == "" || analysis.State != RCAStateCompleted || !validRCADigest(analysis.InputDigest) || !validRCAPayload(analysis.Payload) {
		return errors.New("invalid completed root-cause analysis")
	}
	origin := analysis.Origin
	if origin != RCAOriginAutomatic {
		origin = RCAOriginRequested
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockRCARunTx(tx, project, test); err != nil {
		return err
	}
	var live int64
	if err := tx.QueryRow(`SELECT COUNT(*) FROM rca_analyses WHERE test_id = ? AND state IN (?, ?, ?)`, append([]any{test}, rcaLiveStates...)...).Scan(&live); err != nil {
		return err
	}
	if live >= MaxRCARevisionsPerRun {
		return ErrRCALimit
	}
	var latest int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(revision), 0) FROM rca_analyses WHERE test_id = ?`, test).Scan(&latest); err != nil {
		return err
	}
	createdAt := analysis.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now()
	}
	createdAt = createdAt.UTC().Truncate(time.Microsecond)
	completedAt := createdAt
	if analysis.CompletedAt != nil && !analysis.CompletedAt.IsZero() {
		completedAt = analysis.CompletedAt.UTC().Truncate(time.Microsecond)
	}
	analysisID := uuid.NewString()
	revision := latest + 1
	if _, err := tx.Exec(`INSERT INTO rca_analyses(id, project_id, test_id, revision, state, created_at, completed_at, input_digest, payload, owner, origin)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?)`,
		analysisID, project, test, revision, RCAStateCompleted, createdAt, completedAt, analysis.InputDigest, string(analysis.Payload), origin); err != nil {
		return err
	}
	if err := indexRCAAnalysisTx(tx, analysisID, analysis.Index); err != nil {
		return err
	}
	if err := importRCAVerdictsTx(tx, project, test, analysisID, createdAt, analysis.Verdicts); err != nil {
		return err
	}
	insertedCritiques := 0
	for _, critique := range critiques {
		if insertedCritiques >= MaxRCACritiquesPerAnalysis {
			break
		}
		if !json.Valid(critique.Payload) || len(critique.Payload) > 64<<10 {
			continue
		}
		critiqueAt := critique.CreatedAt
		if critiqueAt.IsZero() {
			critiqueAt = createdAt
		}
		critiqueAt = critiqueAt.UTC().Truncate(time.Microsecond)
		createdBy := boundedtext.TruncateUTF8(strings.TrimSpace(critique.CreatedBy), 256)
		if _, err := tx.Exec(`INSERT INTO rca_critiques(id, project_id, test_id, analysis_id, created_at, created_by, payload)
			VALUES(?, ?, ?, ?, ?, ?, ?)`,
			uuid.NewString(), project, test, analysisID, critiqueAt, createdBy, string(critique.Payload)); err != nil {
			return err
		}
		insertedCritiques++
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	analysis.ID = analysisID
	analysis.ProjectID = project
	analysis.TestID = test
	analysis.Revision = revision
	analysis.Origin = origin
	analysis.CreatedAt = createdAt
	analysis.CompletedAt = &completedAt
	return nil
}

// RestoreTelemetryPolicySegments persists historical telemetry policy change
// segments onto an imported run in sequence order without requiring an active
// execution lease.
func (s *SQLiteStore) RestoreTelemetryPolicySegments(testID string, segments []TelemetryPolicySegment) error {
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return errors.New("test id is required")
	}
	if len(segments) == 0 {
		return nil
	}
	ordered := append([]TelemetryPolicySegment(nil), segments...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Sequence < ordered[j].Sequence
	})
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM tests WHERE id = ?`, testID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return sql.ErrNoRows
	}
	var latest sql.NullInt64
	if err := tx.QueryRow(`SELECT MAX(sequence) FROM test_telemetry_policy_segments WHERE test_id = ?`, testID).Scan(&latest); err != nil {
		return err
	}
	current := int64(1)
	if latest.Valid && latest.Int64 > current {
		current = latest.Int64
	}
	seenRequestIDs := make(map[string]struct{}, len(ordered))
	for _, seg := range ordered {
		if seg.EffectiveAt.IsZero() || len(seg.Receipt) == 0 || !json.Valid(seg.Receipt) {
			continue
		}
		seq := seg.Sequence
		if seq <= current {
			seq = current + 1
		}
		current = seq
		reqID := strings.TrimSpace(seg.RequestID)
		if reqID == "" {
			reqID = uuid.NewString()
		}
		if _, dup := seenRequestIDs[reqID]; dup {
			reqID = uuid.NewString()
		}
		seenRequestIDs[reqID] = struct{}{}
		effectiveAt := seg.EffectiveAt.UTC().Truncate(time.Microsecond)
		createdAt := seg.CreatedAt
		if createdAt.IsZero() {
			createdAt = effectiveAt
		}
		createdAt = createdAt.UTC().Truncate(time.Microsecond)
		source := strings.TrimSpace(seg.Source)
		if source == "" {
			source = "run_selection"
		}
		if _, err := tx.Exec(`INSERT INTO test_telemetry_policy_segments (test_id, sequence, effective_at, receipt_json, source, policy_id, request_id, requested_by_subject, requested_by_display_name, created_at)
			VALUES (?, ?, ?, ?, ?, NULL, ?, NULL, NULL, ?) ON CONFLICT(test_id, sequence) DO NOTHING`,
			testID, seq, effectiveAt, string(seg.Receipt), source, reqID, createdAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}
