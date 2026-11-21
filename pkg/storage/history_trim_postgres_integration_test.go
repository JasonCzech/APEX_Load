//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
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

// TestPostgresMonitorTimestamptzRepair builds the three tables with the
// TIMESTAMP DDL the removed request-path functions used, seeds them the way Go
// wrote them (UTC wall clock, zone dropped), and opens the store with a
// non-UTC session time zone. The repair must make every column TIMESTAMPTZ and
// keep each value's UTC instant, and a second open must leave it alone.
func TestPostgresMonitorTimestamptzRepair(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("APEXLOAD_TEST_POSTGRES_URL"))
	if databaseURL == "" {
		t.Skip("APEXLOAD_TEST_POSTGRES_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	adminDB, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer adminDB.Close()
	schemaName := fmt.Sprintf("apexload_monitor_timestamptz_%d", time.Now().UnixNano())
	quotedSchema := quotePostgresIdentifier(schemaName)
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if _, err := adminDB.ExecContext(cleanup, "DROP SCHEMA "+quotedSchema+" CASCADE"); err != nil {
			t.Errorf("drop isolated schema: %v", err)
		}
	}()
	scopedURL := postgresIntegrationURLWithSearchPath(t, databaseURL, schemaName)
	parsed, err := url.Parse(scopedURL)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("timezone", "America/New_York")
	parsed.RawQuery = query.Encode()
	newYorkURL := parsed.String()

	legacyDB, err := sql.Open("pgx", newYorkURL)
	if err != nil {
		t.Fatal(err)
	}
	// The removed DDL, as rewriteSQL issued it on PostgreSQL (inline
	// references stripped; the foreign-key pass adds them at boot).
	for _, statement := range []string{
		`CREATE TABLE prometheus_connections (
			id TEXT PRIMARY KEY, project_id TEXT NOT NULL,
			name TEXT NOT NULL, revision BIGINT NOT NULL, verified_revision BIGINT NOT NULL DEFAULT 0,
			payload_json TEXT NOT NULL, created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL)`,
		`CREATE INDEX idx_prometheus_connections_project ON prometheus_connections(project_id,name,id)`,
		`CREATE TABLE appdynamics_quota_pools (resource_key TEXT PRIMARY KEY,updated_at TIMESTAMP NOT NULL)`,
		`CREATE TABLE appdynamics_quota_leases (resource_key TEXT NOT NULL,executor_id TEXT NOT NULL,expires_at TIMESTAMP NOT NULL,PRIMARY KEY(resource_key,executor_id))`,
		`CREATE INDEX idx_appdynamics_quota_expiry ON appdynamics_quota_leases(resource_key,expires_at)`,
		`INSERT INTO prometheus_connections (id, project_id, name, revision, payload_json, created_at, updated_at)
			VALUES ('prom-1', '` + DefaultProjectID + `', 'Prometheus', 1, '{}', '2026-01-02 03:04:05.123456', '2026-07-08 09:10:11')`,
		`INSERT INTO appdynamics_quota_pools (resource_key, updated_at) VALUES ('` + strings.Repeat("a", 64) + `', '2026-01-02 03:04:05')`,
		`INSERT INTO appdynamics_quota_leases (resource_key, executor_id, expires_at) VALUES ('` + strings.Repeat("a", 64) + `', 'executor-1', '2026-07-08 09:11:11')`,
	} {
		if _, err := legacyDB.ExecContext(ctx, statement); err != nil {
			legacyDB.Close()
			t.Fatalf("build legacy table: %v\n%s", err, statement)
		}
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatal(err)
	}

	type column struct{ table, name, value string }
	want := []column{
		{"prometheus_connections", "created_at", "2026-01-02T03:04:05.123456Z"},
		{"prometheus_connections", "updated_at", "2026-07-08T09:10:11Z"},
		{"appdynamics_quota_pools", "updated_at", "2026-01-02T03:04:05Z"},
		{"appdynamics_quota_leases", "expires_at", "2026-07-08T09:11:11Z"},
	}
	check := func(store *PostgresStore, label string) {
		t.Helper()
		for _, c := range want {
			var dataType string
			if err := store.db.QueryRow(`SELECT data_type FROM information_schema.columns
				WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`, c.table, c.name).Scan(&dataType); err != nil {
				t.Fatalf("%s: read %s.%s type: %v", label, c.table, c.name, err)
			}
			if dataType != "timestamp with time zone" {
				t.Fatalf("%s: %s.%s is %q, want timestamp with time zone", label, c.table, c.name, dataType)
			}
			// Formatted on the server in UTC, so neither the session zone nor
			// the driver's decoding can mask a shifted instant.
			var got string
			if err := store.db.QueryRow(`SELECT to_char(` + c.name + ` AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') FROM ` + c.table + ` WHERE ` + c.name + ` < '2026-10-01T00:00:00Z'`).Scan(&got); err != nil {
				t.Fatalf("%s: read %s.%s: %v", label, c.table, c.name, err)
			}
			expected, err := time.Parse(time.RFC3339Nano, c.value)
			if err != nil {
				t.Fatal(err)
			}
			if wantText := expected.UTC().Format("2006-01-02T15:04:05.000000Z"); got != wantText {
				t.Fatalf("%s: %s.%s = %s, want %s (values must be read as UTC)", label, c.table, c.name, got, wantText)
			}
		}
	}

	store, err := NewPostgresStore(newYorkURL, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("open store over the legacy TIMESTAMP tables: %v", err)
	}
	check(store, "first open")
	// The repaired tables still serve their writers (on another resource, so
	// the seeded rows stay as they were for the second check).
	allowed, err := store.AllocateMonitorQuota(strings.Repeat("b", 64), "executor-2", time.Now())
	if err != nil || !allowed {
		store.Close()
		t.Fatalf("allocate quota after repair = %v, %v", allowed, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := NewPostgresStore(newYorkURL, StoreConnectionOptions{}, false)
	if err != nil {
		t.Fatalf("reopen repaired store: %v", err)
	}
	defer reopened.Close()
	check(reopened, "second open")
}
