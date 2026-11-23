package storage

// SQLite store — correlation rulesets. Rules are persisted inline as JSON. The
// same SQL serves the PostgreSQL backend via rewriteSQL.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	// Correlation-ruleset writes are already constrained by the 256 KiB API
	// body limit. Enforce the same byte ceiling in storage so internal callers
	// and legacy rows cannot bypass it.
	maxCorrelationRulesetRulesJSONSize = 256 << 10
	// Detection can produce at most 4096 candidates per analysis. A larger
	// ruleset cannot be produced by the bounded engine and would make apply's
	// rule/suggestion matching path needlessly expensive.
	maxCorrelationRulesetRules          = 4096
	correlationRulesetProjectionVersion = 1
)

func correlationRulesetJSONByteLengthSQL(dialect storeDialect, column string) string {
	if dialect == storeDialectPostgres {
		return fmt.Sprintf("OCTET_LENGTH(COALESCE(%s, ''))", column)
	}
	return fmt.Sprintf("LENGTH(CAST(COALESCE(%s, '') AS BLOB))", column)
}

func marshalCorrelationRulesetRules(rules []CorrelationRule) ([]byte, error) {
	if len(rules) > maxCorrelationRulesetRules {
		return nil, fmt.Errorf("correlation ruleset has %d rules; maximum is %d", len(rules), maxCorrelationRulesetRules)
	}
	// Bound caller-owned string material before json.Marshal allocates its
	// escaped output. The serialized form is never smaller than the combined
	// bytes of these values; structural bytes and escaping are checked against
	// the exact limit after marshal. This keeps an internal caller from forcing
	// an arbitrarily large temporary allocation only to be rejected afterward.
	remaining := maxCorrelationRulesetRulesJSONSize
	for _, rule := range rules {
		for _, value := range []string{rule.Name, rule.RuleID, rule.Source, rule.ExtractType, rule.Expression} {
			if len(value) > remaining {
				return nil, fmt.Errorf("correlation ruleset rules exceed %d bytes", maxCorrelationRulesetRulesJSONSize)
			}
			remaining -= len(value)
		}
	}
	payload, err := json.Marshal(rules)
	if err != nil {
		return nil, fmt.Errorf("marshal correlation ruleset rules: %w", err)
	}
	if len(payload) > maxCorrelationRulesetRulesJSONSize {
		return nil, fmt.Errorf("correlation ruleset rules exceed %d bytes", maxCorrelationRulesetRulesJSONSize)
	}
	return payload, nil
}

func correlationRulesetTimestamp(value time.Time) time.Time {
	return value.UTC().Truncate(time.Microsecond)
}

func nextCorrelationRulesetTimestamp(now, current time.Time) time.Time {
	next := correlationRulesetTimestamp(now)
	if !current.IsZero() && !next.After(current) {
		next = correlationRulesetTimestamp(current).Add(time.Microsecond)
	}
	return next
}

// decodeCorrelationRulesetRules streams the bounded rules array rather than
// unmarshalling directly into a caller-controlled-length slice. This matters
// for compact inputs such as thousands of empty objects, where a small JSON
// blob can otherwise trigger a much larger allocation.
func decodeCorrelationRulesetRules(payload string) ([]CorrelationRule, error) {
	payload = strings.TrimSpace(payload)
	if payload == "" || payload == "null" {
		return []CorrelationRule{}, nil
	}
	if len(payload) > maxCorrelationRulesetRulesJSONSize {
		return nil, fmt.Errorf("correlation ruleset rules exceed %d bytes", maxCorrelationRulesetRulesJSONSize)
	}
	decoder := json.NewDecoder(strings.NewReader(payload))
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	open, ok := token.(json.Delim)
	if !ok || open != '[' {
		return nil, errors.New("correlation ruleset rules must be a JSON array")
	}
	rules := make([]CorrelationRule, 0, min(maxCorrelationRulesetRules, 64))
	for decoder.More() {
		if len(rules) >= maxCorrelationRulesetRules {
			return nil, fmt.Errorf("correlation ruleset has more than %d rules", maxCorrelationRulesetRules)
		}
		var rule CorrelationRule
		if err := decoder.Decode(&rule); err != nil {
			return nil, err
		}
		// json:"-" on SampleValue is the read-boundary guarantee for legacy
		// rows; keep this assignment explicit so a future tag change cannot
		// accidentally re-expose an already-decoded value.
		rule.SampleValue = ""
		rules = append(rules, rule)
	}
	token, err = decoder.Token()
	if err != nil {
		return nil, err
	}
	close, ok := token.(json.Delim)
	if !ok || close != ']' {
		return nil, errors.New("correlation ruleset rules must end with a JSON array delimiter")
	}
	var trailing struct{}
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("correlation ruleset rules contain trailing JSON")
		}
		return nil, err
	}
	return rules, nil
}

func (s *SQLiteStore) SaveCorrelationRuleset(ruleset *CorrelationRuleset) error {
	if ruleset == nil {
		return fmt.Errorf("correlation ruleset is required")
	}
	if strings.TrimSpace(ruleset.ID) == "" {
		return errors.New("correlation ruleset id is required")
	}
	if strings.TrimSpace(ruleset.Name) == "" {
		return errors.New("correlation ruleset name is required")
	}
	ruleset.ProjectID = normalizeProjectID(ruleset.ProjectID)
	now := correlationRulesetTimestamp(time.Now())
	if ruleset.CreatedAt.IsZero() {
		ruleset.CreatedAt = now
	} else {
		ruleset.CreatedAt = correlationRulesetTimestamp(ruleset.CreatedAt)
	}
	ruleset.UpdatedAt = now
	if ruleset.Rules == nil {
		ruleset.Rules = []CorrelationRule{}
	}
	rulesJSON, err := marshalCorrelationRulesetRules(ruleset.Rules)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if ruleset.ProjectID, err = lockProjectForOwnedMutation(tx, ruleset.ProjectID); err != nil {
		return err
	}
	var currentProjectID string
	var currentUpdatedAt time.Time
	err = tx.QueryRow(`SELECT COALESCE(project_id, ''), updated_at FROM correlation_rulesets WHERE id = ?`, ruleset.ID).Scan(&currentProjectID, &currentUpdatedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && normalizeProjectID(currentProjectID) != ruleset.ProjectID {
		return fmt.Errorf("correlation ruleset %q belongs to another project", ruleset.ID)
	}
	if err == nil {
		ruleset.UpdatedAt = nextCorrelationRulesetTimestamp(time.Now(), currentUpdatedAt)
	}
	result, err := tx.Exec(`INSERT INTO correlation_rulesets (
			id, project_id, name, description, source, rules_json,
			rules_projection_version, rules_projected_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, description=excluded.description,
			source=excluded.source, rules_json=excluded.rules_json,
			rules_projection_version=excluded.rules_projection_version,
			rules_projected_at=excluded.rules_projected_at,
			updated_at=excluded.updated_at
		WHERE COALESCE(NULLIF(correlation_rulesets.project_id, ''), ?) = excluded.project_id`,
		ruleset.ID, ruleset.ProjectID, ruleset.Name, ruleset.Description, ruleset.Source,
		string(rulesJSON), correlationRulesetProjectionVersion, ruleset.UpdatedAt,
		ruleset.CreatedAt, ruleset.UpdatedAt, DefaultProjectID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("correlation ruleset %q belongs to another project", ruleset.ID)
	}
	return tx.Commit()
}

// UpdateCorrelationRulesetIfUnchanged replaces editor-owned ruleset fields
// only when the durable updated_at value still matches the caller's snapshot.
// ProjectID is an immutable authorization boundary and is never rewritten.
func (s *SQLiteStore) UpdateCorrelationRulesetIfUnchanged(ruleset *CorrelationRuleset, expectedUpdatedAt time.Time) (bool, error) {
	if ruleset == nil || strings.TrimSpace(ruleset.ID) == "" {
		return false, errors.New("correlation ruleset id is required")
	}
	if strings.TrimSpace(ruleset.Name) == "" {
		return false, errors.New("correlation ruleset name is required")
	}
	if expectedUpdatedAt.IsZero() {
		return false, errors.New("expected correlation ruleset updated_at is required")
	}
	if ruleset.Rules == nil {
		ruleset.Rules = []CorrelationRule{}
	}
	rulesJSON, err := marshalCorrelationRulesetRules(ruleset.Rules)
	if err != nil {
		return false, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var currentProjectID string
	var currentUpdatedAt time.Time
	var currentUpdatedRaw string
	currentQuery := `SELECT COALESCE(project_id, ''), updated_at, CAST(updated_at AS TEXT) FROM correlation_rulesets WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		currentQuery += ` FOR UPDATE`
	}
	if err := tx.QueryRow(currentQuery, ruleset.ID).Scan(&currentProjectID, &currentUpdatedAt, &currentUpdatedRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if normalizeProjectID(currentProjectID) != normalizeProjectID(ruleset.ProjectID) || !currentUpdatedAt.Equal(expectedUpdatedAt) {
		return false, nil
	}
	ruleset.ProjectID = normalizeProjectID(currentProjectID)
	ruleset.UpdatedAt = nextCorrelationRulesetTimestamp(time.Now(), currentUpdatedAt)
	result, err := tx.Exec(`UPDATE correlation_rulesets
		SET name = ?, description = ?, source = ?, rules_json = ?,
			rules_projection_version = ?,
			rules_projected_at = ?,
			updated_at = ?
		WHERE id = ?
			AND COALESCE(NULLIF(project_id, ''), ?) = ?
			AND CAST(updated_at AS TEXT) = ?`,
		ruleset.Name, ruleset.Description, ruleset.Source, string(rulesJSON),
		correlationRulesetProjectionVersion, ruleset.UpdatedAt, ruleset.UpdatedAt,
		ruleset.ID, DefaultProjectID, ruleset.ProjectID, currentUpdatedRaw)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return false, err
	}
	return true, tx.Commit()
}

func correlationRulesetSelect(dialect storeDialect) string {
	byteLengthSQL := correlationRulesetJSONByteLengthSQL(dialect, "rules_json")
	return fmt.Sprintf(`SELECT id, COALESCE(project_id, ''), name, COALESCE(description, ''),
		COALESCE(source, ''),
		CASE WHEN %s > %d THEN '' ELSE COALESCE(rules_json, '') END,
		CASE WHEN %s > %d THEN 1 ELSE 0 END,
		COALESCE(rules_projection_version, 0),
		CASE WHEN rules_projected_at IS NOT NULL
				AND rules_projected_at = updated_at
			THEN 1 ELSE 0 END,
		created_at, updated_at FROM correlation_rulesets`,
		byteLengthSQL, maxCorrelationRulesetRulesJSONSize,
		byteLengthSQL, maxCorrelationRulesetRulesJSONSize)
}

func scanCorrelationRuleset(row capacityRowScanner) (*CorrelationRuleset, error) {
	var ruleset CorrelationRuleset
	var rulesJSON string
	var rulesJSONOversized int
	var projectionVersion int
	var projectionCurrent int
	if err := row.Scan(&ruleset.ID, &ruleset.ProjectID, &ruleset.Name, &ruleset.Description,
		&ruleset.Source, &rulesJSON, &rulesJSONOversized, &projectionVersion, &projectionCurrent,
		&ruleset.CreatedAt, &ruleset.UpdatedAt); err != nil {
		return nil, err
	}
	if projectionVersion != correlationRulesetProjectionVersion {
		return nil, fmt.Errorf(
			"correlation ruleset %q rules projection version %d is unsupported",
			ruleset.ID,
			projectionVersion,
		)
	}
	if projectionCurrent == 0 {
		return nil, fmt.Errorf("correlation ruleset %q rules projection is stale", ruleset.ID)
	}
	if rulesJSONOversized != 0 {
		return nil, fmt.Errorf("correlation ruleset %q rules exceed %d bytes", ruleset.ID, maxCorrelationRulesetRulesJSONSize)
	}
	rules, err := decodeCorrelationRulesetRules(rulesJSON)
	if err != nil {
		return nil, fmt.Errorf("decode correlation ruleset %q rules: %w", ruleset.ID, err)
	}
	ruleset.Rules = rules
	return &ruleset, nil
}

func (s *SQLiteStore) GetCorrelationRuleset(id string) (*CorrelationRuleset, error) {
	return scanCorrelationRuleset(s.db.QueryRow(correlationRulesetSelect(s.db.dialect)+` WHERE id = ?`, id))
}

func (s *SQLiteStore) ListCorrelationRulesets(projectID string, limit int, offset int) ([]*CorrelationRuleset, error) {
	projectFilter, allProjects, err := resolveListProjectScope(projectID)
	if err != nil {
		return nil, err
	}
	query := correlationRulesetSelect(s.db.dialect)
	args := []any{}
	if !allProjects {
		query += ` WHERE project_id = ?`
		args = append(args, normalizeProjectID(projectFilter))
	}
	query += ` ORDER BY created_at DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
		if offset > 0 {
			query += ` OFFSET ?`
			args = append(args, offset)
		}
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rulesets := make([]*CorrelationRuleset, 0)
	for rows.Next() {
		ruleset, err := scanCorrelationRuleset(rows)
		if err != nil {
			return nil, err
		}
		rulesets = append(rulesets, ruleset)
	}
	return rulesets, rows.Err()
}

func (s *SQLiteStore) DeleteCorrelationRuleset(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("correlation ruleset id is required")
	}
	var projectID string
	var updatedAt time.Time
	err := s.db.QueryRow(`SELECT COALESCE(project_id, ''), updated_at
		FROM correlation_rulesets WHERE id = ?`, id).Scan(&projectID, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	deleted, err := s.DeleteCorrelationRulesetIfUnchanged(id, projectID, updatedAt)
	if err != nil {
		return err
	}
	if !deleted {
		return fmt.Errorf("correlation ruleset %q changed while deletion was in flight", id)
	}
	return nil
}

// DeleteCorrelationRulesetIfUnchanged removes only the authorized durable row
// version. The row lock prevents a same-ID replacement in another project from
// slipping between authorization and deletion on PostgreSQL; SQLite's
// single-connection transaction provides the equivalent serialization.
func (s *SQLiteStore) DeleteCorrelationRulesetIfUnchanged(id, expectedProjectID string, expectedUpdatedAt time.Time) (bool, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, errors.New("correlation ruleset id is required")
	}
	expectedProjectID = normalizeProjectID(expectedProjectID)
	if expectedUpdatedAt.IsZero() {
		return false, errors.New("expected correlation ruleset updated_at is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	query := `SELECT COALESCE(project_id, ''), updated_at, CAST(updated_at AS TEXT)
		FROM correlation_rulesets WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	var projectID string
	var updatedAt time.Time
	var updatedAtRaw string
	if err := tx.QueryRow(query, id).Scan(&projectID, &updatedAt, &updatedAtRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if normalizeProjectID(projectID) != expectedProjectID || !updatedAt.Equal(expectedUpdatedAt) {
		return false, nil
	}
	result, err := tx.Exec(`DELETE FROM correlation_rulesets
		WHERE id = ?
			AND COALESCE(NULLIF(project_id, ''), ?) = ?
			AND CAST(updated_at AS TEXT) = ?`,
		id, DefaultProjectID, expectedProjectID, updatedAtRaw)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return false, err
	}
	return true, tx.Commit()
}
