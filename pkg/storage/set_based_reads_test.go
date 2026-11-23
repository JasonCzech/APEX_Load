package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// setBasedReadFixture is what seedSetBasedReadFixture wrote: the ids each
// set-based read is asked for, real ones placed past the first batch.
type setBasedReadFixture struct {
	runIDs      []string
	scenarioIDs []string
}

// seedSetBasedReadFixture writes runs whose history covers every per-row
// branch (typed rows, legacy rows only, both, none, more rows than the
// window), archive catalog rows, and scenarios with ordered scripts and
// several data-pool bindings. The id lists ask for more than two batches,
// repeat ids, and include ids with no rows.
func seedSetBasedReadFixture(t *testing.T, store *SQLiteStore) setBasedReadFixture {
	t.Helper()
	start := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	runs := []struct {
		id     string
		typed  int
		legacy int
	}{
		{"set-typed", 5, 0},
		{"set-legacy", 0, 4},
		{"set-both", 3, 2},
		{"set-none", 0, 0},
		{"set-single", 1, 0},
		{"set-long", 12, 0},
	}
	for index, run := range runs {
		if err := store.SaveTest(&TestRecord{ID: run.id, Name: run.id, Status: "COMPLETE", ProjectID: DefaultProjectID, Duration: int64(time.Minute), StartTime: start.Add(time.Duration(index) * time.Minute), TotalVUsers: 1, Groups: []any{}}); err != nil {
			t.Fatalf("SaveTest(%s): %v", run.id, err)
		}
		for row := 0; row < run.typed; row++ {
			at := start.Add(time.Duration(row) * time.Second)
			metrics := map[string]any{
				"timestamp": at, "active_vusers": row + 1, "tps": float64(row) + 0.5, "p95_ms": float64(10 * row),
				"transactions": map[string]any{"Login": map[string]any{"count": row + 1, "avg_ms": 12.5}},
			}
			if err := store.SaveHistory(run.id, at, metrics); err != nil {
				t.Fatalf("SaveHistory(%s, %d): %v", run.id, row, err)
			}
		}
		for row := 0; row < run.legacy; row++ {
			at := start.Add(time.Duration(row) * time.Second)
			if _, err := store.db.Exec(`INSERT INTO test_history (test_id, timestamp, metrics_json) VALUES (?, ?, ?)`, run.id, at, fmt.Sprintf(`{"tps":%d,"legacy":true}`, row)); err != nil {
				t.Fatalf("seed legacy history %s %d: %v", run.id, row, err)
			}
		}
	}
	for index, id := range []string{"set-typed", "set-legacy", "set-long"} {
		created := start.Add(time.Duration(index) * time.Hour)
		if err := store.SaveRunArchive(&RunArchiveRecord{
			TestID: id, RefKey: "LOC-RUN-ARCH-" + id, ArchiveBackend: "filesystem", ArchivePath: "/archives/" + id, ManifestPath: "/archives/" + id + "/manifest.json",
			ManifestSHA256: strings.Repeat("ab", 32), TransactionCount: int64(10 + index), ResourceSampleCount: int64(index), IntervalSummaryCount: int64(60 * (index + 1)),
			TrendPointJSON: fmt.Sprintf(`{"p95":%d}`, index), CreatedAt: created, CompletedAt: created.Add(time.Minute),
		}); err != nil {
			t.Fatalf("SaveRunArchive(%s): %v", id, err)
		}
	}

	for _, id := range []string{"set-script-a", "set-script-b", "set-script-c"} {
		if err := store.SaveScript(&dsl.Script{ID: id, Name: id, Protocol: "http", ProjectID: DefaultProjectID}); err != nil {
			t.Fatalf("SaveScript(%s): %v", id, err)
		}
	}
	for _, pool := range []string{"set-pool-a", "set-pool-b"} {
		if err := store.SaveDataPool(&SharedDataPool{ID: pool, Name: "Pool " + pool, ProjectID: DefaultProjectID, CreatedAt: start}); err != nil {
			t.Fatalf("SaveDataPool(%s): %v", pool, err)
		}
	}
	iterations := 3
	for index, scenario := range []struct {
		id       string
		scripts  []ScenarioScript
		bindings []ScenarioDataPoolBinding
	}{
		{"set-scenario-full", []ScenarioScript{
			{ScriptID: "set-script-c", Name: "Third", VUsers: 3, RampUp: "10s", Iterations: &iterations, Stages: []LoadStage{{Type: "ramp", Duration: "1m", TargetVUsers: 5}}, RuntimeSettings: map[string]any{"think_time": map[string]any{"mode": "ignore"}}},
			{ScriptID: "set-script-a", Name: "First", VUsers: 1, Role: "primary"},
			{ScriptID: "set-script-b", Name: "Second", VUsers: 2, StartOffset: "5s"},
		}, []ScenarioDataPoolBinding{
			{ID: "set-binding-z", PoolID: "set-pool-b", Alias: "zeta", AccessMode: "read_only", SelectionStrategy: "random"},
			{ID: "set-binding-a", PoolID: "set-pool-a", Alias: "alpha", AccessMode: "read_only", SelectionStrategy: "sequential"},
		}},
		{"set-scenario-plain", []ScenarioScript{{ScriptID: "set-script-a", Name: "Only", VUsers: 1}}, nil},
		{"set-scenario-empty", nil, nil},
	} {
		created := start.Add(time.Duration(index) * time.Minute)
		if err := store.SaveScenarioWithDataPoolBindings(&Scenario{ID: scenario.id, Name: scenario.id, Duration: "1m", CreatedAt: created, UpdatedAt: created}, scenario.scripts, scenario.bindings); err != nil {
			t.Fatalf("SaveScenarioWithDataPoolBindings(%s): %v", scenario.id, err)
		}
	}

	fixture := setBasedReadFixture{}
	for index := 0; index < 600; index++ {
		fixture.runIDs = append(fixture.runIDs, fmt.Sprintf("set-missing-%04d", index))
		fixture.scenarioIDs = append(fixture.scenarioIDs, fmt.Sprintf("set-missing-scenario-%04d", index))
	}
	for _, run := range runs {
		fixture.runIDs = append(fixture.runIDs, run.id)
	}
	fixture.runIDs = append(fixture.runIDs, "set-typed", "set-legacy")
	for index := 600; index < 1100; index++ {
		fixture.runIDs = append(fixture.runIDs, fmt.Sprintf("set-missing-%04d", index))
	}
	fixture.scenarioIDs = append(fixture.scenarioIDs, "set-scenario-full", "set-scenario-plain", "set-scenario-empty", "set-scenario-full")
	return fixture
}

// countDataStatements counts query and query_row statements while run runs.
func countDataStatements(t *testing.T, run func()) []string {
	t.Helper()
	var mu sync.Mutex
	var statements []string
	previous := SetQueryObserver(func(event QueryEvent) {
		if event.Operation != QueryOperationQuery && event.Operation != QueryOperationQueryRow {
			return
		}
		mu.Lock()
		statements = append(statements, event.Statement)
		mu.Unlock()
	})
	defer SetQueryObserver(previous)
	run()
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), statements...)
}

func TestSetBasedReadsMatchPerRowReadsSQLite(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "set-based.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	exerciseSetBasedReadsMatchPerRowReads(t, store)
}

func exerciseSetBasedReadsMatchPerRowReads(t *testing.T, store *SQLiteStore) {
	fixture := seedSetBasedReadFixture(t, store)
	distinctRuns := 1100 + 6
	runBatches := (distinctRuns + setBasedReadBatchSize - 1) / setBasedReadBatchSize

	t.Run("newest history point", func(t *testing.T) {
		var batched map[string][]any
		var batchErr error
		statements := countDataStatements(t, func() {
			batched, batchErr = store.ListLatestHistoryByTestIDs(fixture.runIDs)
		})
		if batchErr != nil {
			t.Fatal(batchErr)
		}
		// One typed read per batch, then one legacy read per batch of the
		// runs that had no typed rows (all but the four with typed rows).
		legacyBatches := (distinctRuns - 4 + setBasedReadBatchSize - 1) / setBasedReadBatchSize
		if want := runBatches + legacyBatches; len(statements) != want {
			t.Fatalf("set-based history read ran %d statements, want %d:\n%s", len(statements), want, strings.Join(statements, "\n"))
		}
		for _, id := range fixture.runIDs {
			perRow, err := store.GetHistoryLimit(id, 1)
			if err != nil {
				t.Fatalf("GetHistoryLimit(%s, 1): %v", id, err)
			}
			got := batched[id]
			if len(perRow) == 0 && len(got) == 0 {
				continue
			}
			if !reflect.DeepEqual(got, perRow) {
				t.Fatalf("run %s: set-based newest point\n%#v\nper-row newest point\n%#v", id, got, perRow)
			}
		}
		for _, id := range []string{"set-typed", "set-legacy", "set-both", "set-single", "set-long"} {
			if len(batched[id]) != 1 {
				t.Fatalf("run %s read %d points, want its newest", id, len(batched[id]))
			}
		}
		if _, ok := batched["set-none"]; ok {
			t.Fatal("a run without history is present in the set-based result")
		}
	})

	t.Run("archives", func(t *testing.T) {
		var batched map[string]*RunArchiveRecord
		var batchErr error
		statements := countDataStatements(t, func() { batched, batchErr = store.ListRunArchivesByTestIDs(fixture.runIDs) })
		if batchErr != nil {
			t.Fatal(batchErr)
		}
		if len(statements) != runBatches {
			t.Fatalf("set-based archive read ran %d statements, want %d", len(statements), runBatches)
		}
		found := 0
		for _, id := range fixture.runIDs {
			perRow, err := store.GetRunArchive(id)
			if errors.Is(err, sql.ErrNoRows) {
				if record, ok := batched[id]; ok {
					t.Fatalf("run %s has no archive but the set-based read returned %#v", id, record)
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			found++
			if !reflect.DeepEqual(batched[id], perRow) {
				t.Fatalf("run %s: set-based archive %#v, per-row %#v", id, batched[id], perRow)
			}
		}
		if found != 5 || len(batched) != 3 { // set-typed and set-legacy are asked for twice
			t.Fatalf("found %d archive reads and %d set-based rows, want 5 and 3", found, len(batched))
		}
	})

	t.Run("scenario scripts and bindings", func(t *testing.T) {
		var scripts map[string][]ScenarioScript
		var bindings map[string][]ScenarioDataPoolBinding
		var scriptsErr, bindingsErr error
		statements := countDataStatements(t, func() {
			scripts, scriptsErr = store.ListScenarioScriptsByScenarioIDs(fixture.scenarioIDs)
			bindings, bindingsErr = store.ListScenarioDataPoolBindingsByScenarioIDs(fixture.scenarioIDs)
		})
		if scriptsErr != nil || bindingsErr != nil {
			t.Fatal(scriptsErr, bindingsErr)
		}
		scenarioBatches := (603 + setBasedReadBatchSize - 1) / setBasedReadBatchSize
		if len(statements) != 2*scenarioBatches {
			t.Fatalf("set-based scenario reads ran %d statements, want %d", len(statements), 2*scenarioBatches)
		}
		for _, id := range fixture.scenarioIDs {
			_, perRowScripts, err := store.GetScenario(id)
			if errors.Is(err, sql.ErrNoRows) {
				perRowScripts = nil
			} else if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(scripts[id], perRowScripts) {
				t.Fatalf("scenario %s: set-based scripts %#v, per-row %#v", id, scripts[id], perRowScripts)
			}
			perRowBindings, err := store.ListScenarioDataPoolBindings(id)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(bindings[id], perRowBindings) {
				t.Fatalf("scenario %s: set-based bindings %#v, per-row %#v", id, bindings[id], perRowBindings)
			}
		}
		if got := scripts["set-scenario-full"]; len(got) != 3 || got[0].Name != "Third" || got[2].Name != "Second" {
			t.Fatalf("scripts lost their sort order: %#v", got)
		}
		if got := bindings["set-scenario-full"]; len(got) != 2 || got[0].Alias != "alpha" || got[1].PoolName != "Pool set-pool-b" {
			t.Fatalf("bindings lost their alias order or pool name: %#v", got)
		}
		if _, ok := scripts["set-scenario-empty"]; ok {
			t.Fatal("a scenario without scripts is present in the set-based result")
		}
	})

	t.Run("empty id sets read nothing", func(t *testing.T) {
		statements := countDataStatements(t, func() {
			if history, err := store.ListLatestHistoryByTestIDs(nil); err != nil || len(history) != 0 {
				t.Fatalf("history = %v, %v", history, err)
			}
			if archives, err := store.ListRunArchivesByTestIDs([]string{}); err != nil || len(archives) != 0 {
				t.Fatalf("archives = %v, %v", archives, err)
			}
			if scripts, err := store.ListScenarioScriptsByScenarioIDs(nil); err != nil || len(scripts) != 0 {
				t.Fatalf("scripts = %v, %v", scripts, err)
			}
			if bindings, err := store.ListScenarioDataPoolBindingsByScenarioIDs(nil); err != nil || len(bindings) != 0 {
				t.Fatalf("bindings = %v, %v", bindings, err)
			}
		})
		if len(statements) != 0 {
			t.Fatalf("empty reads ran %d statements", len(statements))
		}
	})
}

// Rows that tie on the newest timestamp resolve to the row the per-row read
// returns.
func TestSetBasedHistoryMatchesPerRowOnTimestampTies(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "ties.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	exerciseLatestHistoryTies(t, store)
}

func exerciseLatestHistoryTies(t *testing.T, store *SQLiteStore) {
	saveHistoryTrimTestRun(t, store, "tie-run")
	newest := historyTrimTestStart.Add(2 * time.Second)
	for index, at := range []time.Time{historyTrimTestStart, historyTrimTestStart.Add(time.Second), newest, newest, newest} {
		if err := store.SaveHistory("tie-run", at, map[string]any{"timestamp": at, "tps": float64(10 + index)}); err != nil {
			t.Fatal(err)
		}
	}
	if got := historyRowCount(t, store, "test_interval_summaries", "tie-run"); got != 5 {
		t.Fatalf("the run holds %d rows, want 5 with three tied at the newest timestamp", got)
	}
	batched, err := store.ListLatestHistoryByTestIDs([]string{"tie-run"})
	if err != nil {
		t.Fatal(err)
	}
	perRow, err := store.GetHistoryLimit("tie-run", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(perRow) != 1 || !reflect.DeepEqual(batched["tie-run"], perRow) {
		t.Fatalf("tied newest rows: set-based %#v, per-row %#v", batched["tie-run"], perRow)
	}
}

// seedLongHistoryRuns writes runs finished with rows interval rows each, in
// one transaction per run, carrying every column the typed scan requires.
func seedLongHistoryRuns(t *testing.T, store *SQLiteStore, prefix string, runs, rows int) []string {
	t.Helper()
	start := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	ids := make([]string, 0, runs)
	for run := 0; run < runs; run++ {
		id := fmt.Sprintf("%s-%03d", prefix, run)
		ids = append(ids, id)
		if err := store.SaveTest(&TestRecord{ID: id, Name: id, Status: "COMPLETE", ProjectID: DefaultProjectID, Duration: int64(time.Hour), StartTime: start, TotalVUsers: 1, Groups: []any{}}); err != nil {
			t.Fatal(err)
		}
		tx, err := store.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		for row := 0; row < rows; row++ {
			if _, err := tx.Exec(`INSERT INTO test_interval_summaries (test_id, schema_version, timestamp, active_vusers, tps, avg_response_ms, error_pct, total_transactions, total_errors, p50_ms, p90_ms, p95_ms, p99_ms)
				VALUES (?, ?, ?, ?, ?, 1, 0, ?, 0, 1, 2, 3, 4)`, id, intervalSummarySchemaVersionV1, start.Add(time.Duration(row)*time.Second), row, float64(row), row); err != nil {
				tx.Rollback()
				t.Fatalf("seed %s row %d: %v", id, row, err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	return ids
}

func TestLatestHistoryReadProbesEachRunOnceSQLite(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "long-history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	exerciseLatestHistoryReadProbesEachRunOnce(t, store)
}

// exerciseLatestHistoryReadProbesEachRunOnce reads the newest point of runs
// that retain a full window (3,700 rows) next to short runs, requires the
// per-row result, and requires a plan that probes the index once per run
// rather than reading every retained row: on SQLite a correlated probe of
// idx_test_interval_summaries_test_time that needs no sort and a rowid
// lookup of the chosen row; on PostgreSQL, measured by EXPLAIN ANALYZE, at
// most one interval row read per run.
func exerciseLatestHistoryReadProbesEachRunOnce(t *testing.T, store *SQLiteStore) {
	ids := append(seedLongHistoryRuns(t, store, "long", 3, maxPersistedTestHistoryPoints+100), seedLongHistoryRuns(t, store, "short", 40, 60)...)
	batched, err := store.ListLatestHistoryByTestIDs(ids)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		perRow, err := store.GetHistoryLimit(id, 1)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(batched[id], perRow) {
			t.Fatalf("run %s: set-based %#v, per-row %#v", id, batched[id], perRow)
		}
	}
	if record, ok := batched["long-000"][0].(IntervalSummaryRecord); !ok || record.ActiveVUsers != maxPersistedTestHistoryPoints+99 {
		t.Fatalf("long run's newest point = %#v", batched["long-000"])
	}

	query := latestHistoryQuery(store.db.dialect, "test_interval_summaries", typedHistoryColumns, len(ids))
	args := make([]any, len(ids))
	for index, id := range ids {
		args[index] = id
	}
	assertQueryUsesIndex(t, store, query, args, "idx_test_interval_summaries_test_time")
	assertQueryAvoidsSort(t, store, query, args)
	if store.db.dialect == storeDialectPostgres {
		read := postgresRowsReadFrom(t, store, query, args, "test_interval_summaries")
		if read > int64(len(ids)) {
			t.Fatalf("the newest-point read of %d runs read %d interval rows; it must probe each run once, not scan its retained rows", len(ids), read)
		}
		return
	}
	plan, err := explainStorageQuery(store, query, args)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(plan.sqliteDetails, "\n")
	for _, want := range []string{"CORRELATED SCALAR SUBQUERY", "SEARCH probe USING COVERING INDEX idx_test_interval_summaries_test_time (test_id=?)", "SEARCH h USING INTEGER PRIMARY KEY (rowid=?)"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("plan lacks %q; it must probe each run's newest row and look that row up:\n%s", want, joined)
		}
	}
}

// postgresRowsReadFrom runs query under EXPLAIN ANALYZE and returns the rows
// its scan nodes on table returned, summed over loops.
func postgresRowsReadFrom(t *testing.T, store *SQLiteStore, query string, args []any, table string) int64 {
	t.Helper()
	var raw string
	if err := store.db.QueryRow(`EXPLAIN (ANALYZE, FORMAT JSON) `+query, args...).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	type node struct {
		RelationName string  `json:"Relation Name"`
		ActualRows   float64 `json:"Actual Rows"`
		ActualLoops  float64 `json:"Actual Loops"`
		Plans        []node  `json:"Plans"`
	}
	var explained []struct {
		Plan node `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &explained); err != nil || len(explained) != 1 {
		t.Fatalf("decode EXPLAIN ANALYZE (%v): %s", err, raw)
	}
	var total float64
	var walk func(node)
	walk = func(n node) {
		if n.RelationName == table {
			total += n.ActualRows * n.ActualLoops
		}
		for _, child := range n.Plans {
			walk(child)
		}
	}
	walk(explained[0].Plan)
	return int64(total)
}
