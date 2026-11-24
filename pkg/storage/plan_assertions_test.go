package storage

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// Plan assertions for storage tests (data-model remediation WP0.2). Queries
// use the store's own dialect (`?` placeholders, rewritten for PostgreSQL by
// storeDB), so a test can pass the exact statement a store method runs.
//
// SQLite reads EXPLAIN QUERY PLAN detail text. PostgreSQL plans the query
// once to collect every relation in the plan tree (CTE bodies, subplans and
// comma joins included), runs ANALYZE on those, then reads EXPLAIN (FORMAT
// JSON) again and walks the tree. PostgreSQL legitimately chooses a sequential scan, or a scan
// plus sort, when a table is small enough that the index costs more, even
// though the index exists. Run these assertions against the seeded scale
// fixture (scale_fixture_test.go), never against a nearly empty schema, or a
// PostgreSQL pass or fail says nothing about the query at production volume.

// assertQueryUsesIndex fails tb unless the plan for query reads indexName
// (an index scan, index-only scan, bitmap index scan, or SQLite's
// "USING [COVERING] INDEX").
func assertQueryUsesIndex(tb testing.TB, store *SQLiteStore, query string, args []any, indexName string) {
	tb.Helper()
	plan, err := explainStorageQuery(store, query, args)
	if err != nil {
		tb.Fatalf("explain query: %v\nquery: %s", err, query)
		return
	}
	if !plan.usesIndex(indexName) {
		tb.Fatalf("query plan does not use index %s\nquery: %s\nplan:\n%s", indexName, query, plan.text)
	}
}

// assertQueryAvoidsSort fails tb when the plan for query sorts rows itself:
// a PostgreSQL Sort or Incremental Sort node, or a SQLite temporary B-tree
// (USE TEMP B-TREE FOR ORDER BY / GROUP BY / DISTINCT). Use it where an index
// is expected to deliver the order.
func assertQueryAvoidsSort(tb testing.TB, store *SQLiteStore, query string, args []any) {
	tb.Helper()
	plan, err := explainStorageQuery(store, query, args)
	if err != nil {
		tb.Fatalf("explain query: %v\nquery: %s", err, query)
		return
	}
	if sort := plan.sortStep(); sort != "" {
		tb.Fatalf("query plan sorts (%s)\nquery: %s\nplan:\n%s", sort, query, plan.text)
	}
}

// assertQueryAvoidsSortOutsideSubplans is assertQueryAvoidsSort for a
// PostgreSQL plan that may sort inside a SubPlan or InitPlan, such as a
// correlated LIMIT 1 lookup per returned row, but not in the scan that
// produces the rows. On SQLite it is assertQueryAvoidsSort.
func assertQueryAvoidsSortOutsideSubplans(tb testing.TB, store *SQLiteStore, query string, args []any) {
	tb.Helper()
	plan, err := explainStorageQuery(store, query, args)
	if err != nil {
		tb.Fatalf("explain query: %v\nquery: %s", err, query)
		return
	}
	if sort := plan.sortStepOutsideSubplans(); sort != "" {
		tb.Fatalf("query plan sorts outside its subplans (%s)\nquery: %s\nplan:\n%s", sort, query, plan.text)
	}
}

// storageQueryPlan is one explained statement.
type storageQueryPlan struct {
	dialect storeDialect
	// sqliteDetails are the EXPLAIN QUERY PLAN detail lines.
	sqliteDetails []string
	// postgresNodes are the plan nodes in depth-first order.
	postgresNodes []postgresPlanNode
	// text is a readable rendering for failure messages.
	text string
	// analyzed are the tables ANALYZE refreshed first (PostgreSQL only).
	analyzed []string
}

type postgresPlanNode struct {
	NodeType           string             `json:"Node Type"`
	IndexName          string             `json:"Index Name"`
	RelationName       string             `json:"Relation Name"`
	ParentRelationship string             `json:"Parent Relationship"`
	Plans              []postgresPlanNode `json:"Plans"`
	depth              int
	// inSubplan is set for a node of a SubPlan or InitPlan, at any depth.
	inSubplan bool
}

func (p storageQueryPlan) usesIndex(indexName string) bool {
	if p.dialect == storeDialectPostgres {
		for _, node := range p.postgresNodes {
			if node.IndexName == indexName {
				return true
			}
		}
		return false
	}
	pattern := regexp.MustCompile(`USING (COVERING )?INDEX ` + regexp.QuoteMeta(indexName) + `( |$)`)
	for _, detail := range p.sqliteDetails {
		if pattern.MatchString(detail) {
			return true
		}
	}
	return false
}

func (p storageQueryPlan) sortStep() string {
	return p.sortStepWhere(func(postgresPlanNode) bool { return true })
}

// sortStepOutsideSubplans is sortStep ignoring PostgreSQL sorts inside a
// SubPlan or InitPlan.
func (p storageQueryPlan) sortStepOutsideSubplans() string {
	return p.sortStepWhere(func(node postgresPlanNode) bool { return !node.inSubplan })
}

func (p storageQueryPlan) sortStepWhere(counts func(postgresPlanNode) bool) string {
	if p.dialect == storeDialectPostgres {
		for _, node := range p.postgresNodes {
			if (node.NodeType == "Sort" || node.NodeType == "Incremental Sort") && counts(node) {
				return node.NodeType
			}
		}
		return ""
	}
	for _, detail := range p.sqliteDetails {
		if strings.Contains(detail, "USE TEMP B-TREE") {
			return detail
		}
	}
	return ""
}

// explainPostgres returns the plan nodes of query in depth-first order. The
// tree includes InitPlan, SubPlan and CTE bodies, which EXPLAIN lists under
// "Plans" like any other child.
func explainPostgres(store *SQLiteStore, query string, args []any) ([]postgresPlanNode, string, error) {
	var raw string
	if err := store.db.QueryRow(`EXPLAIN (FORMAT JSON) `+query, args...).Scan(&raw); err != nil {
		return nil, "", err
	}
	var explained []struct {
		Plan postgresPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &explained); err != nil || len(explained) != 1 {
		return nil, "", fmt.Errorf("decode EXPLAIN JSON (%v): %s", err, raw)
	}
	var nodes []postgresPlanNode
	var lines []string
	var walk func(node postgresPlanNode, depth int, inSubplan bool)
	walk = func(node postgresPlanNode, depth int, inSubplan bool) {
		node.depth = depth
		node.inSubplan = inSubplan || node.ParentRelationship == "SubPlan" || node.ParentRelationship == "InitPlan"
		nodes = append(nodes, node)
		line := strings.Repeat("  ", depth) + node.NodeType
		if node.RelationName != "" {
			line += " on " + node.RelationName
		}
		if node.IndexName != "" {
			line += " using " + node.IndexName
		}
		lines = append(lines, line)
		for _, child := range node.Plans {
			walk(child, depth+1, node.inSubplan)
		}
	}
	walk(explained[0].Plan, 0, false)
	return nodes, strings.Join(lines, "\n"), nil
}

// planRelations lists, sorted and once each, every table a plan reads or
// writes: the "Relation Name" of its scan and modify nodes.
func planRelations(nodes []postgresPlanNode) []string {
	seen := map[string]bool{}
	var relations []string
	for _, node := range nodes {
		if node.RelationName != "" && !seen[node.RelationName] {
			seen[node.RelationName] = true
			relations = append(relations, node.RelationName)
		}
	}
	slices.Sort(relations)
	return relations
}

func explainStorageQuery(store *SQLiteStore, query string, args []any) (storageQueryPlan, error) {
	plan := storageQueryPlan{dialect: store.db.dialect}
	if store.db.dialect == storeDialectPostgres {
		// Plan once to learn which tables the statement touches (the
		// planner resolves CTE names, comma joins and subqueries that no
		// text match can), refresh their statistics, then plan again for
		// the assertion.
		nodes, _, err := explainPostgres(store, query, args)
		if err != nil {
			return plan, err
		}
		plan.analyzed = planRelations(nodes)
		for _, table := range plan.analyzed {
			if _, err := store.db.Exec(`ANALYZE ` + quotePostgresIdentifier(table)); err != nil {
				return plan, fmt.Errorf("analyze %s: %w", table, err)
			}
		}
		if plan.postgresNodes, plan.text, err = explainPostgres(store, query, args); err != nil {
			return plan, err
		}
		return plan, nil
	}
	rows, err := store.db.Query(`EXPLAIN QUERY PLAN `+query, args...)
	if err != nil {
		return plan, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			return plan, err
		}
		plan.sqliteDetails = append(plan.sqliteDetails, detail)
	}
	if err := rows.Err(); err != nil {
		return plan, err
	}
	plan.text = strings.Join(plan.sqliteDetails, "\n")
	return plan, nil
}

// planAssertionRecorder stands in for testing.TB in the helpers' self-tests:
// it records a failure instead of stopping the test, so a self-test can prove
// a helper fails when it should.
type planAssertionRecorder struct {
	testing.TB
	failures []string
}

func (r *planAssertionRecorder) Helper() {}

func (r *planAssertionRecorder) Fatalf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

// checkPlanAssertionHelpers proves each helper passes on a plan that has the
// property and fails on one that lacks it. It runs on the seeded fixture so
// PostgreSQL plans reflect volume.
func checkPlanAssertionHelpers(t *testing.T, f *scaleFixture) {
	t.Helper()
	store := f.store
	runID := f.seed.Running.ID
	intervalsByRun := `SELECT timestamp, tps FROM test_interval_summaries WHERE test_id = ? ORDER BY timestamp`
	cases := []struct {
		name        string
		check       func(tb testing.TB)
		wantFailure string
	}{
		{
			name: "uses index: interval rows by run",
			check: func(tb testing.TB) {
				assertQueryUsesIndex(tb, store, intervalsByRun, []any{runID}, "idx_test_interval_summaries_test_time")
			},
		},
		{
			name: "uses index: audit retention range",
			check: func(tb testing.TB) {
				assertQueryUsesIndex(tb, store, `SELECT id FROM audit_events WHERE created_at < ?`, []any{f.seed.Epoch.Add(-729 * 24 * time.Hour)}, "idx_audit_events_created")
			},
		},
		{
			// tests has no index leading on project_id (WP2.4 adds one).
			name: "uses index fails: unindexed predicate",
			check: func(tb testing.TB) {
				assertQueryUsesIndex(tb, store, `SELECT id FROM tests WHERE project_id = ?`, []any{f.seed.LargestProject.ID}, "idx_tests_ref_key")
			},
			wantFailure: "does not use index idx_tests_ref_key",
		},
		{
			name: "uses index fails: index name the plan does not read",
			check: func(tb testing.TB) {
				assertQueryUsesIndex(tb, store, intervalsByRun, []any{runID}, "idx_test_interval_summaries_test")
			},
			wantFailure: "does not use index idx_test_interval_summaries_test",
		},
		{
			// The newest interval of a run: the index delivers the order, so
			// neither planner sorts. (Reading all 3,600 rows of the run in
			// order, PostgreSQL rightly prefers a bitmap scan plus a sort of
			// physically clustered rows, which is why the helpers need volume.)
			name: "avoids sort: index delivers the order",
			check: func(tb testing.TB) {
				assertQueryAvoidsSort(tb, store, `SELECT timestamp FROM test_interval_summaries WHERE test_id = ? ORDER BY timestamp DESC LIMIT 1`, []any{runID})
			},
		},
		{
			// tests has no index on name, so ordering by it must sort.
			name: "avoids sort fails: ordering no index provides",
			check: func(tb testing.TB) {
				assertQueryAvoidsSort(tb, store, `SELECT id, name FROM tests ORDER BY name`, nil)
			},
			wantFailure: "query plan sorts",
		},
		{
			name: "avoids sort outside subplans fails: ordering no index provides",
			check: func(tb testing.TB) {
				assertQueryAvoidsSortOutsideSubplans(tb, store, `SELECT id, name FROM tests ORDER BY name`, nil)
			},
			wantFailure: "query plan sorts outside its subplans",
		},
		{
			name: "fails on a statement that cannot be explained",
			check: func(tb testing.TB) {
				assertQueryUsesIndex(tb, store, `SELECT id FROM no_such_table_scale_fixture`, nil, "idx_tests_ref_key")
			},
			wantFailure: "explain query",
		},
		{
			// A CTE name is not a table: a text match on FROM would try to
			// ANALYZE "recent" and fail.
			name: "uses index: CTE over interval rows",
			check: func(tb testing.TB) {
				assertQueryUsesIndex(tb, store, cteQuery, []any{runID}, "idx_test_interval_summaries_test_time")
			},
		},
		{
			// DO UPDATE SET is not an UPDATE target.
			name: "avoids sort: upsert",
			check: func(tb testing.TB) {
				assertQueryAvoidsSort(tb, store, upsertQuery, []any{"scale-fixture-plan", "v", f.seed.Epoch})
			},
		},
		{
			// A comma join names its second table after a comma, not FROM/JOIN.
			name: "uses index: comma join",
			check: func(tb testing.TB) {
				assertQueryUsesIndex(tb, store, commaJoinQuery, []any{runID}, "idx_test_interval_summaries_test_time")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &planAssertionRecorder{TB: t}
			tc.check(recorder)
			switch {
			case tc.wantFailure == "" && len(recorder.failures) > 0:
				t.Fatalf("helper failed on a plan that has the property:\n%s", strings.Join(recorder.failures, "\n"))
			case tc.wantFailure != "" && len(recorder.failures) == 0:
				t.Fatalf("helper passed; want a failure containing %q", tc.wantFailure)
			case tc.wantFailure != "" && !strings.Contains(recorder.failures[0], tc.wantFailure):
				t.Fatalf("helper failure = %q, want it to contain %q", recorder.failures[0], tc.wantFailure)
			}
		})
	}
	if store.db.dialect != storeDialectPostgres {
		return
	}
	// A sort inside a correlated subquery counts for assertQueryAvoidsSort
	// but not for assertQueryAvoidsSortOutsideSubplans.
	t.Run("avoids sort outside subplans: sort inside a SubPlan", func(t *testing.T) {
		query := `SELECT id, (SELECT s.name FROM scripts s WHERE s.project_id = tests.project_id ORDER BY s.name LIMIT 1) FROM tests WHERE id = ?`
		strict := &planAssertionRecorder{TB: t}
		assertQueryAvoidsSort(strict, store, query, []any{runID})
		if len(strict.failures) == 0 {
			t.Fatal("assertQueryAvoidsSort passed a plan whose subplan sorts")
		}
		outside := &planAssertionRecorder{TB: t}
		assertQueryAvoidsSortOutsideSubplans(outside, store, query, []any{runID})
		if len(outside.failures) > 0 {
			t.Fatalf("assertQueryAvoidsSortOutsideSubplans failed on a sort inside a subplan:\n%s", strings.Join(outside.failures, "\n"))
		}
	})
	// PostgreSQL refreshes statistics for exactly the tables in the plan.
	// Each of these defeats a FROM/JOIN/UPDATE/INTO text match: the CTE
	// name, the comma-joined table, DO UPDATE SET, EXTRACT(... FROM col) and
	// IS DISTINCT FROM.
	for _, tc := range []struct {
		name  string
		query string
		args  []any
		want  []string
	}{
		{"CTE", cteQuery, []any{runID}, []string{"test_interval_summaries"}},
		{"upsert", upsertQuery, []any{"scale-fixture-plan", "v", f.seed.Epoch}, []string{"app_settings"}},
		{"comma join", commaJoinQuery, []any{runID}, []string{"test_interval_summaries", "tests"}},
		{"EXTRACT and IS DISTINCT FROM", `SELECT id FROM tests WHERE EXTRACT(EPOCH FROM start_time) > ? AND name IS DISTINCT FROM ?`, []any{1, "x"}, []string{"tests"}},
		{"scalar subquery", `SELECT id, (SELECT COUNT(*) FROM audit_events a WHERE a.resource_id = tests.id) FROM tests WHERE id = ?`, []any{runID}, []string{"audit_events", "tests"}},
	} {
		t.Run("analyzes plan relations: "+tc.name, func(t *testing.T) {
			plan, err := explainStorageQuery(store, tc.query, tc.args)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(plan.analyzed, tc.want) {
				t.Fatalf("analyzed %v, want %v\nplan:\n%s", plan.analyzed, tc.want, plan.text)
			}
		})
	}
}

const (
	cteQuery       = `WITH recent AS (SELECT test_id, timestamp FROM test_interval_summaries WHERE test_id = ?) SELECT COUNT(*) FROM recent`
	upsertQuery    = `INSERT INTO app_settings (key, value, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`
	commaJoinQuery = `SELECT t.id, i.timestamp FROM tests t, test_interval_summaries i WHERE i.test_id = t.id AND t.id = ?`
)
