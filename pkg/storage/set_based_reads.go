package storage

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Set-based reads for controller boot and HA reload. Each one returns, for a
// set of ids, exactly what its per-row counterpart returns for each id, in one
// statement per setBasedReadBatchSize ids instead of one or more per id.
// Statements stay below SQLite's bound-parameter ceiling and are equally
// usable on PostgreSQL through the dialect rewrite.
//
// Ids are matched exactly, as the per-row reads match them; duplicates are
// read once. An id with no rows is absent from the result.

const setBasedReadBatchSize = 500

// forEachIDBatch calls read with each batch of at most setBasedReadBatchSize
// distinct ids, in first-seen order, together with the batch as statement
// arguments and its IN-list placeholders.
func forEachIDBatch(ids []string, read func(batch []string, args []any, placeholders string) error) error {
	unique := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	for start := 0; start < len(unique); start += setBasedReadBatchSize {
		batch := unique[start:min(start+setBasedReadBatchSize, len(unique))]
		args := make([]any, len(batch))
		for index, id := range batch {
			args[index] = id
		}
		if err := read(batch, args, capacityBindingPlaceholders(len(batch))); err != nil {
			return err
		}
	}
	return nil
}

// ListScenarioScriptsByScenarioIDs returns each scenario's scripts as the
// scripts half of GetScenario returns them (listScenarioScriptsReader): in
// sort_order.
func (s *SQLiteStore) ListScenarioScriptsByScenarioIDs(scenarioIDs []string) (map[string][]ScenarioScript, error) {
	out := make(map[string][]ScenarioScript)
	err := forEachIDBatch(scenarioIDs, func(_ []string, args []any, placeholders string) error {
		rows, err := s.db.Query(`SELECT `+scenarioScriptColumns+` FROM scenario_scripts WHERE scenario_id IN (`+placeholders+`) ORDER BY scenario_id, sort_order ASC`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			script, err := scanScenarioScriptRow(rows)
			if err != nil {
				return err
			}
			out[script.ScenarioID] = append(out[script.ScenarioID], script)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListScenarioDataPoolBindingsByScenarioIDs returns each scenario's data-pool
// bindings as ListScenarioDataPoolBindings returns them: by alias.
func (s *SQLiteStore) ListScenarioDataPoolBindingsByScenarioIDs(scenarioIDs []string) (map[string][]ScenarioDataPoolBinding, error) {
	out := make(map[string][]ScenarioDataPoolBinding)
	err := forEachIDBatch(scenarioIDs, func(_ []string, args []any, placeholders string) error {
		rows, err := s.db.Query(`SELECT `+scenarioDataPoolBindingColumns+`
			FROM scenario_data_pool_bindings b
			LEFT JOIN shared_data_pools p ON p.id = b.pool_id
			WHERE b.scenario_id IN (`+placeholders+`)
			ORDER BY b.scenario_id, b.alias ASC`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			binding, err := scanScenarioDataPoolBindingRow(rows)
			if err != nil {
				return err
			}
			out[binding.ScenarioID] = append(out[binding.ScenarioID], binding)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListRunArchivesByTestIDs returns the catalog row GetRunArchive returns for
// each run that has one.
func (s *SQLiteStore) ListRunArchivesByTestIDs(testIDs []string) (map[string]*RunArchiveRecord, error) {
	out := make(map[string]*RunArchiveRecord)
	err := forEachIDBatch(testIDs, func(_ []string, args []any, placeholders string) error {
		rows, err := s.db.Query(`SELECT `+runArchiveColumns+` FROM run_archives WHERE test_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			record, err := scanRunArchiveRecord(rows)
			if err != nil {
				return err
			}
			out[record.TestID] = record
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListLatestHistoryByTestIDs returns, for each run, what GetHistoryLimit(id,
// 1) returns: its newest typed interval row or, for a run with no typed rows,
// its newest legacy test_history point, as a one-element slice.
//
// Each run's row is chosen exactly as the per-row read chooses it, by the
// same "WHERE test_id = ? ORDER BY timestamp DESC LIMIT 1" probe of the
// (test_id, timestamp) index, once per id in the batch (latestHistoryQuery).
// A run's older rows are never read, so the cost is one index probe per run
// however many rows the run retains, and rows that tie on the newest
// timestamp resolve to the same row as the per-row read.
func (s *SQLiteStore) ListLatestHistoryByTestIDs(testIDs []string) (map[string][]any, error) {
	out := make(map[string][]any)
	var legacy []string
	err := forEachIDBatch(testIDs, func(batch []string, args []any, _ string) error {
		rows, err := s.db.Query(latestHistoryQuery(s.db.dialect, "test_interval_summaries", typedHistoryColumns, len(batch)), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var testID string
			record, err := scanTypedHistoryRecord(rows, &testID)
			if err != nil {
				return err
			}
			out[testID] = []any{record}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range batch {
			if _, ok := out[id]; !ok {
				legacy = append(legacy, id)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = forEachIDBatch(legacy, func(batch []string, args []any, _ string) error {
		rows, err := s.db.Query(latestHistoryQuery(s.db.dialect, "test_history", []string{"metrics_json"}, len(batch)), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var testID, metricsJSON string
			if err := rows.Scan(&testID, &metricsJSON); err != nil {
				return err
			}
			var metrics any
			if err := json.Unmarshal([]byte(metricsJSON), &metrics); err != nil {
				return fmt.Errorf("decode test %s history metrics: %w", testID, err)
			}
			out[testID] = []any{metrics}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// latestHistoryQuery selects test_id and columns of the newest row of table
// for each of count ids bound as arguments. The id list drives the read:
// every id costs one "test_id = ? ORDER BY timestamp DESC LIMIT 1" probe of
// the table's (test_id, timestamp) index, the per-row read's own plan, so
// neither planner aggregates over a run's retained rows. PostgreSQL runs the
// probe as a LATERAL subquery; SQLite, which has no LATERAL, runs it as a
// correlated subquery that picks the row's rowid.
func latestHistoryQuery(dialect storeDialect, table string, columns []string, count int) string {
	ids := `(VALUES ` + strings.TrimSuffix(strings.Repeat(`(?), `, count), `, `) + `) AS ids`
	if dialect == storeDialectPostgres {
		return `SELECT ids.column1, ` + qualifiedColumns("latest", columns) + ` FROM ` + ids + `
			CROSS JOIN LATERAL (SELECT ` + strings.Join(columns, ", ") + ` FROM ` + table + ` probe
				WHERE probe.test_id = ids.column1 ORDER BY probe.timestamp DESC LIMIT 1) AS latest`
	}
	return `SELECT h.test_id, ` + qualifiedColumns("h", columns) + ` FROM ` + table + ` h
		WHERE h.rowid IN (SELECT (SELECT probe.rowid FROM ` + table + ` probe
			WHERE probe.test_id = ids.column1 ORDER BY probe.timestamp DESC LIMIT 1) FROM ` + ids + `)`
}

// qualifiedColumns joins columns for a SELECT list, each prefixed with
// qualifier and a dot.
func qualifiedColumns(qualifier string, columns []string) string {
	qualified := make([]string, len(columns))
	for index, column := range columns {
		qualified[index] = qualifier + "." + column
	}
	return strings.Join(qualified, ", ")
}
