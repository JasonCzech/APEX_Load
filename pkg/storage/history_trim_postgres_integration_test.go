//go:build postgres_integration

package storage

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPostgresTrimPersistedHistoryOnlyTouchesItsOwnRun(t *testing.T) {
	checkTrimPersistedHistoryOnlyTouchesItsOwnRun(t, newPostgresLiveTableTestStore(t).SQLiteStore)
}

// The PostgreSQL planner reads both levels of the trim from the
// (test_id, timestamp) index once the table holds many runs.
func TestPostgresTrimPersistedHistoryUsesRunTimeIndex(t *testing.T) {
	store := newPostgresLiveTableTestStore(t).SQLiteStore
	seedPostgresPlanRuns(t, store)
	indexes := map[string]string{
		"test_interval_summaries": "idx_test_interval_summaries_test_time",
		"test_history":            "idx_test_history_test_time",
	}
	for table, index := range indexes {
		if uses := postgresPlanIndexUses(t, store, table, index, persistedHistoryTrimQueries[table], "plan-07", "plan-07", 99); uses != 2 {
			t.Fatalf("%s trim uses %s %d times, want 2 (outer range and cutoff)", table, index, uses)
		}
	}
}

// seedPostgresPlanRuns gives 40 runs 200 interval rows each with native
// evidence, so a run is a small slice of the table, and analyzes it.
func seedPostgresPlanRuns(t *testing.T, store *SQLiteStore) {
	t.Helper()
	const runs, rowsPerRun = 40, 200
	for run := 0; run < runs; run++ {
		saveHistoryTrimTestRun(t, store, fmt.Sprintf("plan-%02d", run))
	}
	if _, err := store.db.Exec(`INSERT INTO test_interval_summaries (test_id, schema_version, timestamp, native_evidence_json)
		SELECT 'plan-' || lpad(r::text, 2, '0'), ?, ?::timestamptz + make_interval(secs => s), '{"version":2}'
		FROM generate_series(0, ?) AS r, generate_series(1, ?) AS s`, intervalSummarySchemaVersionV1, historyTrimTestStart, runs-1, rowsPerRun); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO test_history (test_id, timestamp, metrics_json)
		SELECT 'plan-' || lpad(r::text, 2, '0'), ?::timestamptz + make_interval(secs => s), '{}'
		FROM generate_series(0, ?) AS r, generate_series(1, ?) AS s`, historyTrimTestStart, runs-1, rowsPerRun); err != nil {
		t.Fatal(err)
	}
	for _, table := range historyTrimTables {
		if _, err := store.db.Exec(`ANALYZE ` + table); err != nil {
			t.Fatal(err)
		}
	}
}

// postgresPlanIndexUses explains query and counts the plan nodes that read
// index. It fails on a sequential scan of table or on a sort node.
func postgresPlanIndexUses(t *testing.T, store *SQLiteStore, table, index, query string, args ...any) int {
	t.Helper()
	var raw string
	if err := store.db.QueryRow(`EXPLAIN (FORMAT JSON) `+query, args...).Scan(&raw); err != nil {
		t.Fatalf("explain %s: %v", table, err)
	}
	var plans []struct {
		Plan map[string]any `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &plans); err != nil || len(plans) != 1 {
		t.Fatalf("decode %s plan: %v %s", table, err, raw)
	}
	uses := 0
	var steps []string
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		nodeType, _ := node["Node Type"].(string)
		relation, _ := node["Relation Name"].(string)
		if relation == table && nodeType == "Seq Scan" {
			t.Fatalf("%s plan scans the table: %s", table, raw)
		}
		if nodeType == "Sort" {
			t.Fatalf("%s plan sorts instead of reading the index in order: %s", table, raw)
		}
		step := nodeType
		if name, _ := node["Index Name"].(string); name != "" {
			step += " " + name
			if direction, _ := node["Scan Direction"].(string); direction != "" {
				step += " " + direction
			}
			if name == index {
				uses++
			}
		}
		steps = append(steps, step)
		children, _ := node["Plans"].([]any)
		for _, child := range children {
			if childNode, ok := child.(map[string]any); ok {
				walk(childNode)
			}
		}
	}
	walk(plans[0].Plan)
	t.Logf("%s plan: %s", table, strings.Join(steps, " | "))
	return uses
}

func TestPostgresHistoryReadersSeeTheRetainedWindow(t *testing.T) {
	checkHistoryReadersSeeTheRetainedWindow(t, newPostgresLiveTableTestStore(t).SQLiteStore)
}

// The cutoff lookup and the windowed evidence pages read the run/time index in
// order on PostgreSQL too.
func TestPostgresHistoryWindowReadsUseRunTimeIndex(t *testing.T) {
	store := newPostgresLiveTableTestStore(t).SQLiteStore
	seedPostgresPlanRuns(t, store)
	const table, index = "test_interval_summaries", "idx_test_interval_summaries_test_time"
	at := historyTrimTestStart.Add(50 * time.Second)
	for name, plan := range map[string]struct {
		query string
		args  []any
	}{
		"cutoff":           {persistedHistoryCutoffQueries[table], []any{"plan-07", 99}},
		"windowed page":    {nativeEvidencePageQuery(true, false), []any{"plan-07", at, nativeEvidencePageSize, 0}},
		"windowed resumed": {nativeEvidencePageQuery(true, true), []any{"plan-07", at, at.Add(time.Minute), nativeEvidencePageSize, 0}},
	} {
		if uses := postgresPlanIndexUses(t, store, table, index, plan.query, plan.args...); uses != 1 {
			t.Fatalf("%s uses %s %d times, want 1", name, index, uses)
		}
	}
}

func TestPostgresFreshSchemaHasMonitorPollIndexes(t *testing.T) {
	store := newPostgresLiveTableTestStore(t).SQLiteStore
	for index, table := range map[string]string{
		"idx_dynatrace_operations_poll":    "dynatrace_operations",
		"idx_appdynamics_inspections_poll": "appdynamics_inspections",
	} {
		var owner string
		if err := store.db.QueryRow(`SELECT tablename FROM pg_indexes WHERE schemaname = current_schema() AND indexname = ?`, index).Scan(&owner); err != nil {
			t.Fatalf("index %s on a fresh database: %v", index, err)
		}
		if owner != table {
			t.Fatalf("index %s is on %s, want %s", index, owner, table)
		}
	}
}
