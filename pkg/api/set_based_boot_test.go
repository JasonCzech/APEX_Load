package api

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

var errSetBasedReadsDisabled = errors.New("set-based reads disabled for the per-row reference")

// perRowOnlyStore is a real store whose set-based reads fail, so boot and
// reload take the per-row path: the reference the set-based path must match.
type perRowOnlyStore struct{ *storage.SQLiteStore }

func (perRowOnlyStore) ListLatestHistoryByTestIDs([]string) (map[string][]any, error) {
	return nil, errSetBasedReadsDisabled
}
func (perRowOnlyStore) ListRunArchivesByTestIDs([]string) (map[string]*storage.RunArchiveRecord, error) {
	return nil, errSetBasedReadsDisabled
}
func (perRowOnlyStore) ListScenarioScriptsByScenarioIDs([]string) (map[string][]storage.ScenarioScript, error) {
	return nil, errSetBasedReadsDisabled
}
func (perRowOnlyStore) ListScenarioDataPoolBindingsByScenarioIDs([]string) (map[string][]storage.ScenarioDataPoolBinding, error) {
	return nil, errSetBasedReadsDisabled
}

// bootSeed sizes seedSetBasedBootStore.
type bootSeed struct {
	finishedRuns int
	scenarios    int
	// mixed adds runs and scenarios covering every hydration branch.
	mixed bool
}

var setBasedBootEpoch = time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)

// seedSetBasedBootStore writes finished runs (one typed interval row each, an
// archive catalog row on every other one) and scenarios (two ordered scripts
// and two data-pool bindings each). With mixed it adds active runs with a
// history window, a legacy-history run, a run without history, a run past
// the window, and a scenario with schedules and no bindings. Each finished
// run records the terminal summary a controller writes when it fails an
// interrupted run: its newest stored point (WP5.3).
func seedSetBasedBootStore(t *testing.T, store *storage.SQLiteStore, seed bootSeed) {
	t.Helper()
	saveRun := func(id, status string, index int) {
		t.Helper()
		started := setBasedBootEpoch.Add(time.Duration(index) * time.Minute)
		record := &storage.TestRecord{ID: id, Name: "Run " + id, Status: status, ProjectID: storage.DefaultProjectID, Duration: int64(time.Minute), StartTime: started, TotalVUsers: 2, Groups: []any{}}
		if isTerminalTestStatus(status) {
			ended := started.Add(time.Minute)
			record.EndTime = &ended
		}
		if err := store.SaveTest(record); err != nil {
			t.Fatalf("SaveTest(%s): %v", id, err)
		}
	}
	saveHistory := func(id string, rows int) {
		t.Helper()
		for row := 0; row < rows; row++ {
			at := setBasedBootEpoch.Add(time.Duration(row) * time.Second)
			metrics := map[string]any{
				"timestamp": at, "active_vusers": row + 1, "tps": float64(row) + 1.5, "p95_ms": float64(20 + row), "total_transactions": 10 * (row + 1),
				"transactions": map[string]any{"Checkout": map[string]any{"count": row + 1, "avg_ms": 30.5}},
			}
			if err := store.SaveHistory(id, at, metrics); err != nil {
				t.Fatalf("SaveHistory(%s, %d): %v", id, row, err)
			}
		}
	}
	// finishRun records a finished run's terminal summary, built from its
	// newest stored point, as the terminal write records it.
	summarizer := &TestRunner{historyStore: store}
	finishRun := func(id string) {
		t.Helper()
		summary, err := summarizer.storedTerminalRunSummaryJSON(id)
		if err != nil {
			t.Fatalf("summarize %s: %v", id, err)
		}
		record, err := store.GetTest(id)
		if err != nil {
			t.Fatal(err)
		}
		record.TerminalSummaryJSON = summary
		if err := store.SaveTest(record); err != nil {
			t.Fatalf("SaveTest(%s) with its summary: %v", id, err)
		}
	}
	saveArchive := func(id string, index int) {
		t.Helper()
		created := setBasedBootEpoch.Add(time.Duration(index) * time.Hour)
		if err := store.SaveRunArchive(&storage.RunArchiveRecord{
			TestID: id, ArchiveBackend: archiveBackendFilesystem, ArchivePath: "/missing/" + id, ManifestPath: "/missing/" + id + "/manifest.json",
			TransactionCount: int64(index), IntervalSummaryCount: 1, CreatedAt: created, CompletedAt: created.Add(time.Minute),
		}); err != nil {
			t.Fatalf("SaveRunArchive(%s): %v", id, err)
		}
	}
	for index := 0; index < seed.finishedRuns; index++ {
		id := fmt.Sprintf("boot-run-%04d", index)
		saveRun(id, []string{"COMPLETE", "FAILED", "ABORTED"}[index%3], index)
		saveHistory(id, 1)
		finishRun(id)
		if index%2 == 0 {
			saveArchive(id, index)
		}
	}
	if seed.mixed {
		base := seed.finishedRuns
		saveRun("boot-active-running", "RUNNING", base+1)
		saveHistory("boot-active-running", 7)
		saveRun("boot-active-queued", "QUEUED", base+2)
		saveRun("boot-active-paused", "PAUSED", base+3)
		saveHistory("boot-active-paused", 3)
		saveRun("boot-finished-many", "COMPLETE", base+4)
		saveHistory("boot-finished-many", 9)
		finishRun("boot-finished-many")
		saveArchive("boot-finished-many", base+4)
		saveRun("boot-finished-none", "FAILED", base+5)
		finishRun("boot-finished-none")
		saveRun("boot-finished-legacy", "COMPLETE", base+6)
		saveLegacyHistoryForBootTest(t, store, "boot-finished-legacy", 4)
		finishRun("boot-finished-legacy")
	}

	if err := store.SaveScript(&dsl.Script{ID: "boot-script-a", Name: "Login", Protocol: "http", ProjectID: storage.DefaultProjectID}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveScript(&dsl.Script{ID: "boot-script-b", Name: "Browse", Protocol: "http", ProjectID: storage.DefaultProjectID}); err != nil {
		t.Fatal(err)
	}
	for _, pool := range []string{"boot-pool-a", "boot-pool-b"} {
		if err := store.SaveDataPool(&storage.SharedDataPool{ID: pool, Name: "Pool " + pool, ProjectID: storage.DefaultProjectID, CreatedAt: setBasedBootEpoch, UpdatedAt: setBasedBootEpoch}); err != nil {
			t.Fatal(err)
		}
	}
	saveScenario := func(id string, index int, bindings []storage.ScenarioDataPoolBinding) {
		t.Helper()
		at := setBasedBootEpoch.Add(time.Duration(index) * time.Second)
		if err := store.SaveScenarioWithDataPoolBindings(&storage.Scenario{ID: id, Name: "Scenario " + id, Duration: "1m", CreatedAt: at, UpdatedAt: at},
			[]storage.ScenarioScript{{ScriptID: "boot-script-b", Name: "Browse", VUsers: 2}, {ScriptID: "boot-script-a", Name: "Login", VUsers: 1, RampUp: "5s"}}, bindings); err != nil {
			t.Fatalf("SaveScenarioWithDataPoolBindings(%s): %v", id, err)
		}
	}
	for index := 0; index < seed.scenarios; index++ {
		id := fmt.Sprintf("boot-scenario-%04d", index)
		saveScenario(id, index, []storage.ScenarioDataPoolBinding{
			{ID: id + "-z", PoolID: "boot-pool-b", Alias: "zulu", AccessMode: "read_only", SelectionStrategy: "random"},
			{ID: id + "-a", PoolID: "boot-pool-a", Alias: "alpha", AccessMode: "read_only", SelectionStrategy: "sequential"},
		})
	}
	if seed.mixed {
		saveScenario("boot-scenario-scheduled", seed.scenarios, nil)
		for index, name := range []string{"Nightly", "Hourly"} {
			at := setBasedBootEpoch.Add(time.Duration(index) * time.Hour)
			if err := store.SaveScenarioSchedule(&storage.ScenarioSchedule{
				ID: fmt.Sprintf("boot-schedule-%d", index), ScenarioID: "boot-scenario-scheduled", ProjectID: storage.DefaultProjectID,
				Name: name, CronExpr: "0 * * * *", Timezone: "UTC", Enabled: false, CreatedAt: at, UpdatedAt: at,
			}); err != nil {
				t.Fatalf("SaveScenarioSchedule(%s): %v", name, err)
			}
		}
	}
}

// openSetBasedBootSQLite opens a fresh SQLite store for the boot tests.
func openSetBasedBootSQLite(t *testing.T) *storage.SQLiteStore {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "boot.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

// bootFollower boots a runner on store as an HA follower, so startup does not
// reconcile (and rewrite) active runs.
func bootFollower(store storage.Store, leaseStore executionLeaseStore) *TestRunner {
	return NewTestRunner(2, NewHub(), store, WithExecutionLeadership(newExecutionLeadership(leaseStore, "set-based-boot-follower")))
}

// countBootStatements counts the query and query_row statements run issues.
func countBootStatements(t *testing.T, run func()) map[string]int {
	t.Helper()
	var mu sync.Mutex
	counts := map[string]int{}
	previous := storage.SetQueryObserver(func(event storage.QueryEvent) {
		if event.Operation != storage.QueryOperationQuery && event.Operation != storage.QueryOperationQueryRow {
			return
		}
		// The observer is process-wide: background loops of other tests'
		// servers (analysis import recovery and the like) are not this boot.
		// The runtime-credential recovery sweep is a timer of every runner
		// (this test's earlier ones and other tests' that were never shut
		// down); it fires whenever it is due, so it lands in a measurement by
		// chance (a larger seed measures longer). It is one statement per
		// sweep, independent of the run count.
		if strings.Contains(event.Statement, "analysis_") || strings.Contains(event.Statement, "runtime_secret_provisioning_attempts") {
			return
		}
		mu.Lock()
		counts[event.Statement]++
		mu.Unlock()
	})
	defer storage.SetQueryObserver(previous)
	run()
	mu.Lock()
	defer mu.Unlock()
	out := make(map[string]int, len(counts))
	for statement, count := range counts {
		out[statement] = count
	}
	return out
}

func totalStatements(counts map[string]int) int {
	total := 0
	for _, count := range counts {
		total += count
	}
	return total
}

// statementGrowth lists the statements run more often at the larger size.
func statementGrowth(small, large map[string]int) string {
	var lines []string
	for statement, count := range large {
		if count != small[statement] {
			lines = append(lines, fmt.Sprintf("%d -> %d: %.160s", small[statement], count, strings.Join(strings.Fields(statement), " ")))
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func batchesOf(n int) int { return (n + storedHydrationBatchSize - 1) / storedHydrationBatchSize }

// bootStatementCounts are the statements one size's boot and reloads issued.
type bootStatementCounts struct {
	boot, testReload, scenarioReload map[string]int
}

// measureBootStatements seeds a fresh store, boots a follower on it, then
// empties the follower's run and scenario caches and reloads them, so every
// listed row is hydrated again.
func measureBootStatements(t *testing.T, open func(*testing.T) *storage.SQLiteStore, wrap func(*storage.SQLiteStore) storage.Store, seed bootSeed) bootStatementCounts {
	t.Helper()
	store := open(t)
	seedSetBasedBootStore(t, store, seed)
	// A first boot settles any startup backfill or repair, so the measured
	// boot reads a current database. Its background recovery sweep is
	// stopped so it cannot fire inside the measurements.
	warmup := bootFollower(wrap(store), store)
	warmup.stopRuntimeOverrideSecretAttemptReconciliation()
	var runner *TestRunner
	counts := bootStatementCounts{}
	counts.boot = countBootStatements(t, func() { runner = bootFollower(wrap(store), store) })
	runner.stopRuntimeOverrideSecretAttemptReconciliation()
	runner.mu.Lock()
	runner.tests = map[string]*ManagedTest{}
	runner.mu.Unlock()
	counts.testReload = countBootStatements(t, func() {
		if err := runner.reloadStoredTests(); err != nil {
			t.Fatalf("reloadStoredTests: %v", err)
		}
	})
	counts.scenarioReload = countBootStatements(t, func() {
		if err := runner.reloadStoredScenarios(); err != nil {
			t.Fatalf("reloadStoredScenarios: %v", err)
		}
	})
	return counts
}

func TestBootQueryCountIsIndependentOfRunCount(t *testing.T) {
	exerciseBootQueryCountIsIndependentOfRunCount(t, openSetBasedBootSQLite)
}

func exerciseBootQueryCountIsIndependentOfRunCount(t *testing.T, open func(*testing.T) *storage.SQLiteStore) {
	const small, large = 10, 1000
	setBased := func(store *storage.SQLiteStore) storage.Store { return store }
	perRow := func(store *storage.SQLiteStore) storage.Store { return perRowOnlyStore{store} }
	// Both sizes add the same six mixed runs, three of them active. An active
	// run reads its live window per row (the typed read, plus the legacy
	// fallback for a run without typed rows) whatever the run count, so those
	// statements are the same at both sizes.
	const mixedRuns = 6
	smallCounts := measureBootStatements(t, open, setBased, bootSeed{finishedRuns: small, mixed: true})
	largeCounts := measureBootStatements(t, open, setBased, bootSeed{finishedRuns: large, mixed: true})
	// Each further batch of finished runs reads its archive catalog rows: one
	// statement. A finished run reads no history (its summary is in its row),
	// so only the batch holding the unfinished runs reads newest points.
	const perBatch = 1
	extraBatches := batchesOf(large+mixedRuns) - batchesOf(small+mixedRuns)
	for _, phase := range []struct {
		name         string
		small, large map[string]int
	}{
		{"boot", smallCounts.boot, largeCounts.boot},
		{"test reload", smallCounts.testReload, largeCounts.testReload},
	} {
		got, want := totalStatements(phase.large)-totalStatements(phase.small), extraBatches*perBatch
		t.Logf("%s: %d statements at %d runs, %d at %d runs", phase.name, totalStatements(phase.small), small, totalStatements(phase.large), large)
		if got != want {
			t.Errorf("%s ran %d more statements at %d runs than at %d, want %d (one batch of %d more runs):\n%s",
				phase.name, got, large, small, want, storedHydrationBatchSize, statementGrowth(phase.small, phase.large))
		}
	}
	if t.Failed() || testing.Short() {
		return
	}
	// The per-row reference grows with every run; recorded for the report.
	perRowSmall := measureBootStatements(t, open, perRow, bootSeed{finishedRuns: small, mixed: true})
	perRowLarge := measureBootStatements(t, open, perRow, bootSeed{finishedRuns: large, mixed: true})
	t.Logf("per-row boot: %d statements at %d runs, %d at %d runs; per-row test reload: %d and %d",
		totalStatements(perRowSmall.boot), small, totalStatements(perRowLarge.boot), large,
		totalStatements(perRowSmall.testReload), totalStatements(perRowLarge.testReload))
}

func TestScenarioLoadQueryCountIsIndependentOfScenarioCount(t *testing.T) {
	exerciseScenarioLoadQueryCount(t, openSetBasedBootSQLite)
}

func exerciseScenarioLoadQueryCount(t *testing.T, open func(*testing.T) *storage.SQLiteStore) {
	const small, large = 10, 600
	setBased := func(store *storage.SQLiteStore) storage.Store { return store }
	smallCounts := measureBootStatements(t, open, setBased, bootSeed{scenarios: small})
	largeCounts := measureBootStatements(t, open, setBased, bootSeed{scenarios: large})
	// Each further batch of scenarios reads their scripts and their bindings.
	want := (batchesOf(large) - batchesOf(small)) * 2
	for _, phase := range []struct {
		name         string
		small, large map[string]int
	}{
		{"boot", smallCounts.boot, largeCounts.boot},
		{"scenario reload", smallCounts.scenarioReload, largeCounts.scenarioReload},
	} {
		t.Logf("%s: %d statements at %d scenarios, %d at %d scenarios", phase.name, totalStatements(phase.small), small, totalStatements(phase.large), large)
		if got := totalStatements(phase.large) - totalStatements(phase.small); got != want {
			t.Errorf("%s ran %d more statements at %d scenarios than at %d, want %d:\n%s", phase.name, got, large, small, want, statementGrowth(phase.small, phase.large))
		}
	}
	if t.Failed() || testing.Short() {
		return
	}
	perRow := func(store *storage.SQLiteStore) storage.Store { return perRowOnlyStore{store} }
	perRowSmall := measureBootStatements(t, open, perRow, bootSeed{scenarios: small})
	perRowLarge := measureBootStatements(t, open, perRow, bootSeed{scenarios: large})
	t.Logf("per-row boot: %d statements at %d scenarios, %d at %d; per-row scenario reload: %d and %d",
		totalStatements(perRowSmall.boot), small, totalStatements(perRowLarge.boot), large,
		totalStatements(perRowSmall.scenarioReload), totalStatements(perRowLarge.scenarioReload))
}

// saveLegacyHistoryForBootTest writes pre-typed history rows, which only the
// test_history fallback of a history read returns. No store method writes
// them any more, so they go through a second connection.
func saveLegacyHistoryForBootTest(t *testing.T, store *storage.SQLiteStore, testID string, rows int) {
	t.Helper()
	info := store.BackendInfo()
	driver, insert := "sqlite", `INSERT INTO test_history (test_id, timestamp, metrics_json) VALUES (?, ?, ?)`
	if info.Type == "postgres" {
		driver, insert = "pgx", `INSERT INTO test_history (test_id, timestamp, metrics_json) VALUES ($1, $2, $3)`
	}
	db, err := sql.Open(driver, info.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for row := 0; row < rows; row++ {
		at := setBasedBootEpoch.Add(time.Duration(row) * time.Second)
		if _, err := db.Exec(insert, testID, at, fmt.Sprintf(`{"tps":%d,"active_vusers":%d}`, row+1, row+2)); err != nil {
			t.Fatalf("seed legacy history %s %d: %v", testID, row, err)
		}
	}
}

// bootedState is the part of a runner that boot and reload fill from storage.
type bootedState struct {
	tests     map[string]*ManagedTest
	scenarios map[string]*StoredScenario
	archives  map[string]*storage.RunArchiveRecord
}

func captureBootedState(runner *TestRunner) bootedState {
	runner.mu.RLock()
	defer runner.mu.RUnlock()
	state := bootedState{tests: map[string]*ManagedTest{}, scenarios: map[string]*StoredScenario{}, archives: map[string]*storage.RunArchiveRecord{}}
	for id, test := range runner.tests {
		state.tests[id] = test
	}
	for id, scenario := range runner.scenarios {
		state.scenarios[id] = scenario
	}
	for id, archive := range runner.archives {
		state.archives[id] = archive
	}
	return state
}

// structFieldDiffs compares two structs field by field, unexported fields
// included, and names the fields that differ.
func structFieldDiffs(want, got any) []string {
	wantValue, gotValue := reflect.ValueOf(want), reflect.ValueOf(got)
	if wantValue.Kind() == reflect.Pointer {
		if wantValue.IsNil() || gotValue.IsNil() {
			if wantValue.IsNil() != gotValue.IsNil() {
				return []string{"<nil>"}
			}
			return nil
		}
		wantValue, gotValue = wantValue.Elem(), gotValue.Elem()
	}
	// Copy into addressable values so unexported fields can be read.
	wantCopy, gotCopy := reflect.New(wantValue.Type()).Elem(), reflect.New(gotValue.Type()).Elem()
	wantCopy.Set(wantValue)
	gotCopy.Set(gotValue)
	var diffs []string
	for index := 0; index < wantCopy.NumField(); index++ {
		field := wantCopy.Type().Field(index)
		wantField := reflect.NewAt(field.Type, unsafe.Pointer(wantCopy.Field(index).UnsafeAddr())).Elem().Interface()
		gotField := reflect.NewAt(field.Type, unsafe.Pointer(gotCopy.Field(index).UnsafeAddr())).Elem().Interface()
		if !reflect.DeepEqual(wantField, gotField) {
			diffs = append(diffs, fmt.Sprintf("%s: per-row %#v, set-based %#v", field.Name, wantField, gotField))
		}
	}
	return diffs
}

// assertBootedStatesEqual requires the set-based state to equal the per-row
// state for every run, scenario and archive, field by field.
func assertBootedStatesEqual(t *testing.T, label string, perRow, setBased bootedState) {
	t.Helper()
	for _, kind := range []struct {
		name      string
		want, got map[string]any
	}{
		{"run", anyMap(perRow.tests), anyMap(setBased.tests)},
		{"scenario", anyMap(perRow.scenarios), anyMap(setBased.scenarios)},
		{"archive", anyMap(perRow.archives), anyMap(setBased.archives)},
	} {
		if len(kind.want) != len(kind.got) {
			t.Fatalf("%s: per-row loaded %d %ss, set-based %d", label, len(kind.want), kind.name, len(kind.got))
		}
		for id, want := range kind.want {
			got, ok := kind.got[id]
			if !ok {
				t.Fatalf("%s: set-based state has no %s %s", label, kind.name, id)
			}
			if diffs := structFieldDiffs(want, got); len(diffs) > 0 {
				t.Fatalf("%s: %s %s differs:\n%s", label, kind.name, id, strings.Join(diffs, "\n"))
			}
		}
	}
}

func anyMap[V any](in map[string]V) map[string]any {
	out := make(map[string]any, len(in))
	for id, value := range in {
		out[id] = value
	}
	return out
}

func TestSetBasedBootAndReloadMatchPerRowReads(t *testing.T) {
	exerciseSetBasedBootAndReloadMatchPerRowReads(t, openSetBasedBootSQLite(t))
}

// exerciseSetBasedBootAndReloadMatchPerRowReads boots a follower twice on the
// same store, once per path, and compares what each loaded; then empties both
// caches, reloads them, and compares again. The fixture spans more than one
// hydration batch.
func exerciseSetBasedBootAndReloadMatchPerRowReads(t *testing.T, store *storage.SQLiteStore) {
	seedSetBasedBootStore(t, store, bootSeed{finishedRuns: storedHydrationBatchSize + 20, scenarios: 3, mixed: true})
	_ = bootFollower(store, store) // settle startup backfills and repairs
	perRowRunner := bootFollower(perRowOnlyStore{store}, store)
	setBasedRunner := bootFollower(store, store)
	perRow, setBased := captureBootedState(perRowRunner), captureBootedState(setBasedRunner)
	assertBootedStatesEqual(t, "boot", perRow, setBased)

	// Every branch was loaded: a typed window for an active run, the stored
	// summary of a finished run with several points and of the legacy-history
	// run, and the scenario parts in order.
	if got := len(setBased.tests["boot-active-running"].History); got != 7 {
		t.Fatalf("active run loaded %d history points, want its 7", got)
	}
	if many := setBased.tests["boot-finished-many"]; len(many.History) != 1 || many.LiveMetrics == nil || many.LiveMetrics.ActiveVUsers != 9 {
		t.Fatalf("finished run did not load its newest point: %#v", many.History)
	}
	if legacy := setBased.tests["boot-finished-legacy"]; legacy.LiveMetrics == nil || legacy.LiveMetrics.TPS != 4 {
		t.Fatalf("legacy-history run did not load its newest legacy point: %#v", legacy.LiveMetrics)
	}
	if none := setBased.tests["boot-finished-none"]; none.LiveMetrics != nil || len(none.History) != 0 {
		t.Fatalf("run without history loaded %#v", none.History)
	}
	if scenario := setBased.scenarios["boot-scenario-0001"]; len(scenario.Scripts) != 2 || scenario.Scripts[0].ScriptID != "boot-script-b" ||
		len(scenario.DataPools) != 2 || scenario.DataPools[0].Alias != "alpha" || scenario.DataPools[1].PoolName != "Pool boot-pool-b" {
		t.Fatalf("scenario parts lost their order: %#v", scenario)
	}
	if scheduled := setBased.scenarios["boot-scenario-scheduled"]; len(scheduled.Schedules) != 2 || scheduled.Schedules[0].Name != "Nightly" || scheduled.DataPools != nil {
		t.Fatalf("scheduled scenario: %#v", scheduled)
	}

	// The set-based archive reads saw what the per-row reads see; the catalog
	// rows point at no archive files, so neither path attaches them.
	prefetch := setBasedRunner.prefetchStoredRunHydration(mustListTests(t, store))
	for _, record := range mustListTests(t, store) {
		want, wantFound, err := setBasedRunner.loadRunArchiveFromStore(record.ID)
		if err != nil {
			t.Fatal(err)
		}
		got, covered := prefetch.archiveFor(record.ID)
		if !covered || (got != nil) != wantFound || !reflect.DeepEqual(got, want) {
			t.Fatalf("run %s: set-based archive %#v (covered %v), per-row %#v", record.ID, got, covered, want)
		}
	}

	for _, runner := range []*TestRunner{perRowRunner, setBasedRunner} {
		runner.mu.Lock()
		runner.tests = map[string]*ManagedTest{}
		runner.scenarios = map[string]*StoredScenario{}
		runner.archives = map[string]*storage.RunArchiveRecord{}
		runner.mu.Unlock()
		if err := runner.reloadStoredTests(); err != nil {
			t.Fatalf("reloadStoredTests: %v", err)
		}
		if err := runner.reloadStoredScenarios(); err != nil {
			t.Fatalf("reloadStoredScenarios: %v", err)
		}
	}
	assertBootedStatesEqual(t, "reload", captureBootedState(perRowRunner), captureBootedState(setBasedRunner))
}

func mustListTests(t *testing.T, store *storage.SQLiteStore) []*storage.TestRecord {
	t.Helper()
	records, err := store.ListTests(storage.AllProjects, nil)
	if err != nil {
		t.Fatal(err)
	}
	return records
}

// A leader boot fails interrupted active runs before it loads their history,
// so a run prefetched as active loads as finished: from the prefetched window,
// exactly as the per-row read of its newest point. Each path boots its own,
// identically seeded store, since the leader rewrites the runs it fails.
func TestSetBasedLeaderBootMatchesPerRowReads(t *testing.T) {
	boot := func(wrap func(*storage.SQLiteStore) storage.Store) (bootedState, map[string]int) {
		store := openSetBasedBootSQLite(t)
		seedSetBasedBootStore(t, store, bootSeed{finishedRuns: 4, scenarios: 1, mixed: true})
		var runner *TestRunner
		counts := countBootStatements(t, func() { runner = NewTestRunner(2, NewHub(), wrap(store)) })
		return captureBootedState(runner), counts
	}
	perRow, _ := boot(func(store *storage.SQLiteStore) storage.Store { return perRowOnlyStore{store} })
	setBased, counts := boot(func(store *storage.SQLiteStore) storage.Store { return store })
	for _, id := range []string{"boot-active-running", "boot-active-paused"} {
		for _, state := range []bootedState{perRow, setBased} {
			test := state.tests[id]
			if !isTerminalTestStatus(test.Status) || test.EndedAt == nil {
				t.Fatalf("leader boot left %s %s", id, test.Status)
			}
			// The failure time is the boot's clock.
			test.EndedAt = nil
		}
	}
	// Saving a schedule stamps its scenario with the seeding clock, which
	// differs between the two stores; scenarios are compared on one store in
	// TestSetBasedBootAndReloadMatchPerRowReads.
	perRow.scenarios, setBased.scenarios = nil, nil
	assertBootedStatesEqual(t, "leader boot", perRow, setBased)
	if running := setBased.tests["boot-active-running"]; running.LiveMetrics == nil || running.LiveMetrics.ActiveVUsers != 7 || len(running.History) != 1 {
		t.Fatalf("failed run did not keep its newest point: %#v", running.History)
	}
	// Only a run still active after boot reads its window per row; the runs
	// boot failed loaded their newest point from the prefetch.
	stillActive := 0
	for _, test := range setBased.tests {
		if !isTerminalTestStatus(test.Status) {
			stillActive++
		}
	}
	perRowReads := 0
	for statement, count := range counts {
		if strings.Contains(statement, "FROM test_interval_summaries WHERE test_id = ?") {
			perRowReads += count
		}
	}
	if stillActive != 1 || perRowReads != stillActive {
		t.Fatalf("leader boot read %d history windows per row for %d runs still active, want one each", perRowReads, stillActive)
	}
}

func TestStoredRunPrefetchServesOnlyNewestPointsOnce(t *testing.T) {
	prefetch := &storedRunPrefetch{newest: map[string][]any{
		"finished": {"newest"},
		"active":   {"active-newest"},
		"empty":    nil,
	}}
	if got, ok := prefetch.takeHistory("finished", 1); !ok || !reflect.DeepEqual(got, []any{"newest"}) {
		t.Fatalf("newest point = %v, %v", got, ok)
	}
	if _, ok := prefetch.takeHistory("finished", 1); ok {
		t.Fatal("a taken point was served twice")
	}
	if _, ok := prefetch.takeHistory("active", maxManagedTestHistory); ok {
		t.Fatal("a newest point served a window read")
	}
	if _, ok := prefetch.newest["active"]; ok {
		t.Fatal("the window read left the run's point in the prefetch")
	}
	if got, ok := prefetch.takeHistory("empty", 1); !ok || got != nil {
		t.Fatalf("a covered run without history = %v, %v; want covered and empty", got, ok)
	}
	if held := prefetch.heldHistoryPoints(); held != 0 {
		t.Fatalf("prefetch still holds %d points after every run took its own", held)
	}
	for _, read := range []struct {
		prefetch *storedRunPrefetch
		id       string
	}{{nil, "finished"}, {prefetch, "unknown"}} {
		if _, ok := read.prefetch.takeHistory(read.id, 1); ok {
			t.Fatalf("takeHistory(%q) on %v was served", read.id, read.prefetch)
		}
	}
	if _, ok := (*storedRunPrefetch)(nil).archiveFor("active"); ok {
		t.Fatal("a nil prefetch served an archive read")
	}
	covered := &storedRunPrefetch{archives: map[string]*storage.RunArchiveRecord{}, archiveCovered: map[string]struct{}{"none": {}}}
	if record, ok := covered.archiveFor("none"); !ok || record != nil {
		t.Fatalf("a covered run without a catalog row = %v, %v", record, ok)
	}
	if _, ok := covered.archiveFor("other"); ok {
		t.Fatal("an uncovered run was served")
	}
}

// A batch's prefetch holds at most one decoded history point per run, active
// runs with a long window included: their windows are read per row at their
// turn, not held for the whole batch.
func TestStoredRunPrefetchHoldsAtMostOnePointPerRun(t *testing.T) {
	store := openSetBasedBootSQLite(t)
	seedSetBasedBootStore(t, store, bootSeed{finishedRuns: 4, mixed: true})
	runner := bootFollower(store, store)
	records := mustListTests(t, store)
	prefetch := runner.prefetchStoredRunHydration(records)
	withHistory := 0
	for id, entries := range prefetch.newest {
		if len(entries) > 1 {
			t.Fatalf("prefetch holds %d points for run %s", len(entries), id)
		}
		withHistory += len(entries)
	}
	// Only unfinished runs are covered, a finished run reads its summary from
	// its row; every one but the queued run without rows has a point.
	unfinished := 0
	for _, record := range records {
		if !isTerminalTestStatus(record.Status) {
			unfinished++
		}
	}
	if unfinished != 3 || len(prefetch.newest) != unfinished || withHistory != unfinished-1 || prefetch.heldHistoryPoints() != withHistory {
		t.Fatalf("prefetch covers %d of %d unfinished runs with %d points", len(prefetch.newest), unfinished, withHistory)
	}
	if running := prefetch.newest["boot-active-running"]; len(running) != 1 {
		t.Fatalf("active run's prefetched history = %d points, want only its newest", len(running))
	}
}

// When boot's legacy runtime repair rewrites a scenario, the rewrite saves
// the bindings again, and boot loads them as rewritten, as the per-row boot
// always read them after the repair.
func TestSetBasedBootReadsBindingsAgainAfterLegacyRepairWrites(t *testing.T) {
	store := openSetBasedBootSQLite(t)
	seedSetBasedBootStore(t, store, bootSeed{scenarios: 1})
	const scenarioID = "boot-scenario-0000"
	scenario, scripts, err := store.GetScenario(scenarioID)
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := store.ListScenarioDataPoolBindings(scenarioID)
	if err != nil || len(bindings) != 2 {
		t.Fatalf("bindings = %#v, %v", bindings, err)
	}
	scripts[0].RuntimeSettings = &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{Auth: dsl.AuthConfig{Password: "[REDACTED]"}}}
	if ok, err := store.UpdateScenarioWithDataPoolBindingsIfUnchanged(scenario, scripts, bindings, scenario.UpdatedAt); err != nil || !ok {
		t.Fatalf("store the legacy sentinel row: %v, %v", ok, err)
	}
	before, err := store.ListScenarioDataPoolBindings(scenarioID)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond) // the repair's binding rewrite stamps a later time

	runner := bootFollower(store, store)
	_, repairedScripts, err := store.GetScenario(scenarioID)
	if err != nil {
		t.Fatal(err)
	}
	if payload := fmt.Sprintf("%v", repairedScripts[0].RuntimeSettings); strings.Contains(payload, "[REDACTED]") {
		t.Fatalf("boot did not repair the sentinel row: %s", payload)
	}
	after, err := store.ListScenarioDataPoolBindings(scenarioID)
	if err != nil {
		t.Fatal(err)
	}
	if after[0].UpdatedAt.Equal(before[0].UpdatedAt) {
		t.Fatal("the repair did not rewrite the bindings; the test does not reach the re-read")
	}
	runner.mu.RLock()
	loaded := runner.scenarios[scenarioID].DataPools
	runner.mu.RUnlock()
	if !reflect.DeepEqual(loaded, after) {
		t.Fatalf("boot loaded bindings %#v, want the rewritten rows %#v", loaded, after)
	}
}
