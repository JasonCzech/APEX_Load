package api

import (
	"bytes"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// countingContentStore counts the library reads an HA read refresh issues
// against a real SQLite store. Embedding the store forwards every other
// method, including the SchedulerContentVersion and
// ScenarioDataPoolNamesVersion probes the refresh checks first.
type countingContentStore struct {
	*storage.SQLiteStore
	mu            sync.Mutex
	scriptLists   int
	scenarioLists int
	// afterScriptList and afterScheduleList, when set, run once right after
	// the next such read returns: a write from another replica that lands
	// after the reload has read the rows it changes, while the reload is still
	// building its snapshot. A schedule read is the last read of a scenario
	// reload: ListAllScenarioSchedules on the set-based path,
	// ListScenarioSchedules on the per-row one and in single-scenario reads.
	afterScriptList   func()
	afterScheduleList func()
	// afterScriptGet runs once right after the next single-row GetScript
	// returns, while a detached durable read holds no runner lock.
	afterScriptGet func()
	// afterScheduleGet runs once right after the next single-row
	// GetScenarioSchedule returns.
	afterScheduleGet func()
}

func (s *countingContentStore) GetScenarioSchedule(id string) (*storage.ScenarioSchedule, error) {
	schedule, err := s.SQLiteStore.GetScenarioSchedule(id)
	s.mu.Lock()
	hook := s.afterScheduleGet
	s.afterScheduleGet = nil
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	return schedule, err
}

func (s *countingContentStore) GetScript(id string) (*dsl.Script, error) {
	script, err := s.SQLiteStore.GetScript(id)
	s.mu.Lock()
	hook := s.afterScriptGet
	s.afterScriptGet = nil
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	return script, err
}

func (s *countingContentStore) ListScenarioSchedules(scenarioID string) ([]*storage.ScenarioSchedule, error) {
	schedules, err := s.SQLiteStore.ListScenarioSchedules(scenarioID)
	s.mu.Lock()
	hook := s.afterScheduleList
	s.afterScheduleList = nil
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	return schedules, err
}

func (s *countingContentStore) ListAllScenarioSchedules() ([]*storage.ScenarioSchedule, error) {
	schedules, err := s.SQLiteStore.ListAllScenarioSchedules()
	s.mu.Lock()
	hook := s.afterScheduleList
	s.afterScheduleList = nil
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	return schedules, err
}

func (s *countingContentStore) ListScripts(projectID string, folderID *string) ([]*dsl.Script, error) {
	scripts, err := s.SQLiteStore.ListScripts(projectID, folderID)
	s.mu.Lock()
	s.scriptLists++
	hook := s.afterScriptList
	s.afterScriptList = nil
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	return scripts, err
}

func (s *countingContentStore) ListScenarios() ([]*storage.Scenario, error) {
	scenarios, err := s.SQLiteStore.ListScenarios()
	s.mu.Lock()
	s.scenarioLists++
	s.mu.Unlock()
	return scenarios, err
}

func (s *countingContentStore) counts() (scripts, scenarios int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scriptLists, s.scenarioLists
}

// unversionedScriptStore and unversionedScenarioStore expose only the runner's
// persistence interfaces, hiding both content probes like an older or custom
// store.
type unversionedScriptStore struct{ scriptPersistence }
type unversionedScenarioStore struct{ scenarioPersistence }

type contentRefreshFixture struct {
	store  *countingContentStore
	runner *TestRunner
	// replica is a second connection to the same database, standing in for
	// another controller replica writing rows this one has cached.
	replica *sql.DB
	// rebind adapts exec's ?-placeholders to the replica's driver.
	rebind func(string) string
}

const (
	contentFixtureScript   = "content-script"
	contentFixtureScenario = "content-scenario"
	contentFixtureSchedule = "content-schedule"
	contentFixturePool     = "content-pool"
	contentFixtureBinding  = "content-binding"
)

// contentRefreshBase opens the fixture's store and a second connection to
// the same database (another replica); rebind adapts a ?-placeholder query to
// that connection's driver (nil: unchanged).
type contentRefreshBase func(t *testing.T) (base *storage.SQLiteStore, replica *sql.DB, rebind func(string) string)

func openContentRefreshSQLite(t *testing.T) (*storage.SQLiteStore, *sql.DB, func(string) string) {
	t.Helper()
	base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { base.Close() })
	replica, err := sql.Open("sqlite", base.BackendInfo().DSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { replica.Close() })
	return base, replica, nil
}

func newContentRefreshFixture(t *testing.T) *contentRefreshFixture {
	t.Helper()
	return newContentRefreshFixtureOn(t, openContentRefreshSQLite)
}

func newContentRefreshFixtureOn(t *testing.T, open contentRefreshBase) *contentRefreshFixture {
	t.Helper()
	base, replica, rebind := open(t)
	now := time.Now().UTC()
	if err := base.SaveScript(&dsl.Script{ID: contentFixtureScript, Name: "Checkout", Protocol: "http", ProjectID: storage.DefaultProjectID}); err != nil {
		t.Fatal(err)
	}
	if err := base.SaveScenario(&storage.Scenario{ID: contentFixtureScenario, Name: "Peak", Duration: "1m", CreatedAt: now, UpdatedAt: now},
		[]storage.ScenarioScript{{ScriptID: contentFixtureScript, VUsers: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := base.SaveScenarioSchedule(&storage.ScenarioSchedule{
		ID: contentFixtureSchedule, ScenarioID: contentFixtureScenario, ProjectID: storage.DefaultProjectID,
		Name: "Nightly", CronExpr: "0 * * * *", Timezone: "UTC", Enabled: true, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := base.SaveDataPool(&storage.SharedDataPool{ID: contentFixturePool, Name: "Customers", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := base.SaveScenarioDataPoolBindings(contentFixtureScenario, []storage.ScenarioDataPoolBinding{{
		ID: contentFixtureBinding, ScenarioID: contentFixtureScenario, PoolID: contentFixturePool,
		Alias: "customers", AccessMode: "read_only", SelectionStrategy: "sequential",
	}}); err != nil {
		t.Fatal(err)
	}
	store := &countingContentStore{SQLiteStore: base}
	runner := &TestRunner{
		scripts:            map[string]*StoredScript{},
		scenarios:          map[string]*StoredScenario{},
		refKeyIndex:        map[string]string{},
		privateCISnapshots: map[string]int{},
		scriptStore:        store,
		scenarioStore:      store,
		leadership:         &executionLeadership{},
	}
	return &contentRefreshFixture{store: store, runner: runner, replica: replica, rebind: rebind}
}

func (f *contentRefreshFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if f.rebind != nil {
		query = f.rebind(query)
	}
	result, err := f.replica.Exec(query, args...)
	if err != nil {
		t.Fatalf("replica write %q: %v", query, err)
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		t.Fatalf("replica write %q affected %d rows (err %v), want 1", query, affected, err)
	}
}

func (f *contentRefreshFixture) assertCounts(t *testing.T, label string, scripts, scenarios int) {
	t.Helper()
	if gotScripts, gotScenarios := f.store.counts(); gotScripts != scripts || gotScenarios != scenarios {
		t.Fatalf("%s: library reads = scripts:%d scenarios:%d, want scripts:%d scenarios:%d", label, gotScripts, gotScenarios, scripts, scenarios)
	}
}

func (f *contentRefreshFixture) cachedScript(t *testing.T) *StoredScript {
	t.Helper()
	f.runner.mu.RLock()
	defer f.runner.mu.RUnlock()
	script := f.runner.scripts[contentFixtureScript]
	if script == nil {
		t.Fatalf("script %s is not cached", contentFixtureScript)
	}
	return script
}

func (f *contentRefreshFixture) cachedScenario(t *testing.T) *StoredScenario {
	t.Helper()
	f.runner.mu.RLock()
	defer f.runner.mu.RUnlock()
	scenario := f.runner.scenarios[contentFixtureScenario]
	if scenario == nil {
		t.Fatalf("scenario %s is not cached", contentFixtureScenario)
	}
	return scenario
}

func TestContentRefreshSkipsReloadWhenTokenUnchanged(t *testing.T) {
	exerciseContentRefreshSkipsReloadWhenTokenUnchanged(t, openContentRefreshSQLite)
}

func exerciseContentRefreshSkipsReloadWhenTokenUnchanged(t *testing.T, open contentRefreshBase) {
	t.Helper()
	f := newContentRefreshFixtureOn(t, open)

	f.runner.refreshScriptsForHARead(true)
	f.assertCounts(t, "first script refresh", 1, 0)
	for range 3 {
		f.runner.refreshScriptsForHARead(true)
	}
	f.assertCounts(t, "forced script refreshes with an unchanged token", 1, 0)

	f.runner.refreshScenariosForHARead(true)
	f.assertCounts(t, "first scenario refresh", 2, 1)
	for range 3 {
		f.runner.refreshScenariosForHARead(true)
		f.runner.refreshScriptsForHARead(true)
	}
	f.assertCounts(t, "forced refreshes with an unchanged token", 2, 1)
	if scenario := f.cachedScenario(t); len(scenario.DataPools) != 1 || scenario.DataPools[0].PoolName != "Customers" || len(scenario.Schedules) != 1 {
		t.Fatalf("token-skipped refresh lost cached scenario state: %#v", scenario)
	}
}

func TestContentRefreshWithoutTokenKeepsUnconditionalReload(t *testing.T) {
	exerciseContentRefreshWithoutTokenKeepsUnconditionalReload(t, openContentRefreshSQLite)
}

func exerciseContentRefreshWithoutTokenKeepsUnconditionalReload(t *testing.T, open contentRefreshBase) {
	t.Helper()
	f := newContentRefreshFixtureOn(t, open)
	f.runner.scriptStore = unversionedScriptStore{f.store}
	f.runner.scenarioStore = unversionedScenarioStore{f.store}

	f.runner.refreshScriptsForHARead(true)
	f.runner.refreshScriptsForHARead(true)
	f.assertCounts(t, "forced script refreshes without a token", 2, 0)
	f.runner.refreshScenariosForHARead(true)
	f.runner.refreshScenariosForHARead(true)
	f.assertCounts(t, "forced scenario refreshes without a token", 4, 2)
}

// Each table the two reloads read gets one case: a write by another replica
// must make the next forced refresh reload and install the new value.
func TestContentRefreshReloadsAfterEachCoveredTableChanges(t *testing.T) {
	exerciseContentRefreshReloadsAfterEachCoveredTableChanges(t, openContentRefreshSQLite)
}

func exerciseContentRefreshReloadsAfterEachCoveredTableChanges(t *testing.T, open contentRefreshBase) {
	t.Helper()
	cases := []struct {
		name  string
		write func(t *testing.T, f *contentRefreshFixture)
		check func(t *testing.T, f *contentRefreshFixture)
	}{
		{
			name: "scripts",
			write: func(t *testing.T, f *contentRefreshFixture) {
				f.exec(t, `UPDATE scripts SET name = 'Checkout v2' WHERE id = ?`, contentFixtureScript)
			},
			check: func(t *testing.T, f *contentRefreshFixture) {
				if got := f.cachedScript(t).Name; got != "Checkout v2" {
					t.Fatalf("cached script name = %q, want the replica's rename", got)
				}
				if got := f.cachedScenario(t).Scripts[0].ScriptName; got != "Checkout v2" {
					t.Fatalf("cached scenario group script name = %q, want the replica's rename", got)
				}
			},
		},
		{
			name: "object_archive_states (script)",
			write: func(t *testing.T, f *contentRefreshFixture) {
				script, err := f.store.GetScript(contentFixtureScript)
				if err != nil {
					t.Fatal(err)
				}
				if changed, err := f.store.SetObjectArchived("script", contentFixtureScript, script.UpdatedAt, true); err != nil || !changed {
					t.Fatalf("archive script: changed=%v err=%v", changed, err)
				}
			},
			check: func(t *testing.T, f *contentRefreshFixture) {
				if script := f.cachedScript(t); script.Script == nil || script.Script.ArchivedAt == nil {
					t.Fatal("cached script is not archived after the replica archived it")
				}
			},
		},
		{
			name: "scenarios",
			write: func(t *testing.T, f *contentRefreshFixture) {
				f.exec(t, `UPDATE scenarios SET name = 'Peak v2' WHERE id = ?`, contentFixtureScenario)
			},
			check: func(t *testing.T, f *contentRefreshFixture) {
				if got := f.cachedScenario(t).Name; got != "Peak v2" {
					t.Fatalf("cached scenario name = %q, want the replica's rename", got)
				}
			},
		},
		{
			name: "object_archive_states (scenario)",
			write: func(t *testing.T, f *contentRefreshFixture) {
				scenario, _, err := f.store.GetScenario(contentFixtureScenario)
				if err != nil {
					t.Fatal(err)
				}
				if changed, err := f.store.SetObjectArchived("scenario", contentFixtureScenario, scenario.UpdatedAt, true); err != nil || !changed {
					t.Fatalf("archive scenario: changed=%v err=%v", changed, err)
				}
			},
			check: func(t *testing.T, f *contentRefreshFixture) {
				if f.cachedScenario(t).ArchivedAt == nil {
					t.Fatal("cached scenario is not archived after the replica archived it")
				}
			},
		},
		{
			name: "scenario_scripts",
			write: func(t *testing.T, f *contentRefreshFixture) {
				f.exec(t, `UPDATE scenario_scripts SET vusers = 7 WHERE scenario_id = ?`, contentFixtureScenario)
			},
			check: func(t *testing.T, f *contentRefreshFixture) {
				if got := f.cachedScenario(t).Scripts[0].VUsers; got != 7 {
					t.Fatalf("cached group vusers = %d, want the replica's 7", got)
				}
			},
		},
		{
			name: "scenario_schedules",
			write: func(t *testing.T, f *contentRefreshFixture) {
				f.exec(t, `UPDATE scenario_schedules SET name = 'Nightly v2' WHERE id = ?`, contentFixtureSchedule)
			},
			check: func(t *testing.T, f *contentRefreshFixture) {
				if schedules := f.cachedScenario(t).Schedules; len(schedules) != 1 || schedules[0].Name != "Nightly v2" {
					t.Fatalf("cached schedules = %#v, want the replica's rename", schedules)
				}
			},
		},
		{
			name: "scenario_data_pool_bindings",
			write: func(t *testing.T, f *contentRefreshFixture) {
				f.exec(t, `UPDATE scenario_data_pool_bindings SET alias = 'buyers' WHERE id = ?`, contentFixtureBinding)
			},
			check: func(t *testing.T, f *contentRefreshFixture) {
				if pools := f.cachedScenario(t).DataPools; len(pools) != 1 || pools[0].Alias != "buyers" {
					t.Fatalf("cached data pools = %#v, want the replica's alias", pools)
				}
			},
		},
		{
			// Not a scheduler-content table: covered by the data-pool names
			// version instead.
			name: "shared_data_pools name",
			write: func(t *testing.T, f *contentRefreshFixture) {
				pool, err := f.store.GetDataPool(contentFixturePool)
				if err != nil {
					t.Fatal(err)
				}
				expected := pool.UpdatedAt
				pool.Name = "Buyers"
				if updated, err := f.store.UpdateDataPoolIfUnchanged(pool, expected); err != nil || !updated {
					t.Fatalf("rename pool: updated=%v err=%v", updated, err)
				}
			},
			check: func(t *testing.T, f *contentRefreshFixture) {
				if pools := f.cachedScenario(t).DataPools; len(pools) != 1 || pools[0].PoolName != "Buyers" {
					t.Fatalf("cached data pools = %#v, want the replica's pool rename", pools)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newContentRefreshFixtureOn(t, open)
			f.runner.refreshScriptsForHARead(true)
			f.runner.refreshScenariosForHARead(true)
			f.runner.refreshScriptsForHARead(true)
			f.runner.refreshScenariosForHARead(true)
			f.assertCounts(t, "primed", 2, 1)

			tc.write(t, f)

			f.runner.refreshScenariosForHARead(true)
			f.assertCounts(t, "scenario refresh after the write", 3, 2)
			tc.check(t, f)
			// The scenario refresh reloaded scripts too and recorded both
			// tokens, so neither read path reloads again.
			f.runner.refreshScriptsForHARead(true)
			f.runner.refreshScenariosForHARead(true)
			f.assertCounts(t, "settled", 3, 2)
		})
	}
}

// The script read path on its own, without a scenario refresh in between,
// reloads after each table it reads changes.
func TestScriptContentRefreshReloadsAfterScriptTablesChange(t *testing.T) {
	exerciseScriptContentRefreshReloadsAfterScriptTablesChange(t, openContentRefreshSQLite)
}

func exerciseScriptContentRefreshReloadsAfterScriptTablesChange(t *testing.T, open contentRefreshBase) {
	t.Helper()
	cases := []struct {
		name  string
		write func(t *testing.T, f *contentRefreshFixture)
	}{
		{"scripts", func(t *testing.T, f *contentRefreshFixture) {
			f.exec(t, `UPDATE scripts SET name = 'Checkout v2' WHERE id = ?`, contentFixtureScript)
		}},
		{"object_archive_states", func(t *testing.T, f *contentRefreshFixture) {
			script, err := f.store.GetScript(contentFixtureScript)
			if err != nil {
				t.Fatal(err)
			}
			if changed, err := f.store.SetObjectArchived("script", contentFixtureScript, script.UpdatedAt, true); err != nil || !changed {
				t.Fatalf("archive script: changed=%v err=%v", changed, err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newContentRefreshFixtureOn(t, open)
			f.runner.refreshScriptsForHARead(true)
			f.runner.refreshScriptsForHARead(true)
			f.assertCounts(t, "primed", 1, 0)
			tc.write(t, f)
			f.runner.refreshScriptsForHARead(true)
			f.runner.refreshScriptsForHARead(true)
			f.assertCounts(t, "after the write", 2, 0)
		})
	}
}

// A forced call skips the staleness window and checks the token: it reloads
// right after another replica's write even inside the window an unforced
// refresh just opened, and it does not reload while the token is unchanged.
func TestContentRefreshForcedCallChecksTokenWithinWindow(t *testing.T) {
	exerciseContentRefreshForcedCallChecksTokenWithinWindow(t, openContentRefreshSQLite)
}

func exerciseContentRefreshForcedCallChecksTokenWithinWindow(t *testing.T, open contentRefreshBase) {
	t.Helper()
	f := newContentRefreshFixtureOn(t, open)
	f.runner.refreshScriptsForHARead()
	f.runner.refreshScenariosForHARead()
	f.assertCounts(t, "first unforced refreshes", 2, 1)

	f.exec(t, `UPDATE scenarios SET name = 'Peak v2' WHERE id = ?`, contentFixtureScenario)
	f.exec(t, `UPDATE scripts SET name = 'Checkout v2' WHERE id = ?`, contentFixtureScript)

	f.runner.refreshScenariosForHARead(true)
	f.assertCounts(t, "forced scenario refresh after the write", 3, 2)
	if got := f.cachedScenario(t).Name; got != "Peak v2" {
		t.Fatalf("forced refresh did not install the replica's write: scenario name %q", got)
	}
	f.runner.refreshScriptsForHARead(true)
	f.runner.refreshScenariosForHARead(true)
	f.assertCounts(t, "forced refreshes reuse the token the scenario refresh applied", 3, 2)
	if got := f.cachedScript(t).Name; got != "Checkout v2" {
		t.Fatalf("script cache name = %q, want the replica's rename", got)
	}
}

// A caller that knows the cache disagrees with the durable rows forgets the
// token, so its forced refresh reloads although no tracked table changed.
func TestContentRefreshAfterDurableMismatchReloadsWithUnchangedToken(t *testing.T) {
	exerciseContentRefreshAfterDurableMismatchReloadsWithUnchangedToken(t, openContentRefreshSQLite)
}

func exerciseContentRefreshAfterDurableMismatchReloadsWithUnchangedToken(t *testing.T, open contentRefreshBase) {
	t.Helper()
	f := newContentRefreshFixtureOn(t, open)
	f.runner.refreshScenariosForHARead(true)
	f.runner.refreshScenariosForHARead(true)
	f.assertCounts(t, "primed", 1, 1)

	// A local write whose commit rolled back left a value in the cache that
	// the database never stored; no trigger fired.
	f.runner.mu.Lock()
	f.runner.scenarios[contentFixtureScenario].Name = "never committed"
	f.runner.mu.Unlock()

	f.runner.refreshScenariosAfterDurableMismatch()
	f.assertCounts(t, "mismatch refresh", 2, 2)
	if got := f.cachedScenario(t).Name; got != "Peak" {
		t.Fatalf("mismatch refresh kept the uncommitted value: scenario name %q", got)
	}
	f.runner.refreshScenariosForHARead(true)
	f.assertCounts(t, "forced refresh after the mismatch reload", 2, 2)
}

// A write that commits while a reload is building its snapshot may be missing
// from that snapshot. The applied token is the one read before the reload, so
// the next refresh sees the newer token and reloads instead of serving the
// snapshot that missed the write.
func TestContentRefreshPicksUpWriteLandingDuringReload(t *testing.T) {
	t.Run("scripts", func(t *testing.T) {
		f := newContentRefreshFixture(t)
		f.store.mu.Lock()
		f.store.afterScriptList = func() {
			f.exec(t, `UPDATE scripts SET name = 'Checkout v2' WHERE id = ?`, contentFixtureScript)
		}
		f.store.mu.Unlock()
		f.runner.refreshScriptsForHARead(true)
		if got := f.cachedScript(t).Name; got != "Checkout" {
			t.Fatalf("first reload snapshot = %q, want the pre-write name", got)
		}
		f.runner.refreshScriptsForHARead(true)
		f.assertCounts(t, "refresh after the write that raced the reload", 2, 0)
		if got := f.cachedScript(t).Name; got != "Checkout v2" {
			t.Fatalf("cached script name = %q, want the write that raced the reload", got)
		}
		f.runner.refreshScriptsForHARead(true)
		f.assertCounts(t, "settled", 2, 0)
	})
	t.Run("scenarios", func(t *testing.T) {
		f := newContentRefreshFixture(t)
		f.store.mu.Lock()
		f.store.afterScheduleList = func() {
			f.exec(t, `UPDATE scenarios SET name = 'Peak v2' WHERE id = ?`, contentFixtureScenario)
		}
		f.store.mu.Unlock()
		f.runner.refreshScenariosForHARead(true)
		if got := f.cachedScenario(t).Name; got != "Peak" {
			t.Fatalf("first reload snapshot = %q, want the pre-write name", got)
		}
		f.runner.refreshScenariosForHARead(true)
		f.assertCounts(t, "refresh after the write that raced the reload", 2, 2)
		if got := f.cachedScenario(t).Name; got != "Peak v2" {
			t.Fatalf("cached scenario name = %q, want the write that raced the reload", got)
		}
		f.runner.refreshScenariosForHARead(true)
		f.assertCounts(t, "settled", 2, 2)
	})
	t.Run("pool rename", func(t *testing.T) {
		f := newContentRefreshFixture(t)
		f.store.mu.Lock()
		f.store.afterScheduleList = func() {
			f.exec(t, `UPDATE shared_data_pools SET name = 'Buyers', updated_at = ? WHERE id = ?`, time.Now().UTC().Add(time.Second), contentFixturePool)
		}
		f.store.mu.Unlock()
		f.runner.refreshScenariosForHARead(true)
		if pools := f.cachedScenario(t).DataPools; len(pools) != 1 || pools[0].PoolName != "Customers" {
			t.Fatalf("first reload snapshot data pools = %#v, want the pre-rename name", pools)
		}
		f.runner.refreshScenariosForHARead(true)
		f.assertCounts(t, "refresh after the rename that raced the reload", 2, 2)
		if pools := f.cachedScenario(t).DataPools; len(pools) != 1 || pools[0].PoolName != "Buyers" {
			t.Fatalf("cached data pools = %#v, want the rename that raced the reload", pools)
		}
	})
}

// The scenario refresh records the script read path's token only when both
// paths check the same store; a token from another store says nothing about
// what the script path would read.
func TestScenarioRefreshRecordsScriptTokenOnlyForSharedStore(t *testing.T) {
	f := newContentRefreshFixture(t)
	scriptStore := &countingContentStore{SQLiteStore: f.store.SQLiteStore}
	f.runner.scriptStore = scriptStore
	f.runner.refreshScenariosForHARead(true)
	if scripts, _ := scriptStore.counts(); scripts != 1 {
		t.Fatalf("scenario refresh script reads = %d, want 1", scripts)
	}
	f.runner.refreshScriptsForHARead(true)
	if scripts, _ := scriptStore.counts(); scripts != 2 {
		t.Fatalf("script refresh after a scenario refresh on another store: script reads = %d, want its own reload", scripts)
	}
	f.runner.refreshScriptsForHARead(true)
	if scripts, _ := scriptStore.counts(); scripts != 2 {
		t.Fatalf("script refresh with its own token recorded: script reads = %d, want no reload", scripts)
	}
}

// A detached single-row durable read must not publish its row over a full
// reload that installed while it was reading: the reload may hold a newer row
// and has recorded the content token for it, so nothing would reload over the
// older row afterwards. It reads the row again and publishes that.
func TestDurableScriptReadDoesNotPublishOverConcurrentReload(t *testing.T) {
	f := newContentRefreshFixture(t)
	f.runner.refreshScriptsForHARead(true)
	f.store.mu.Lock()
	f.store.afterScriptGet = func() {
		f.exec(t, `UPDATE scripts SET name = 'Checkout v2' WHERE id = ?`, contentFixtureScript)
		f.runner.refreshScriptsForHARead(true)
	}
	f.store.mu.Unlock()

	read, ok, err := f.runner.GetScriptDurable(contentFixtureScript)
	if err != nil || !ok || read == nil {
		t.Fatalf("GetScriptDurable = %#v, %v, %v", read, ok, err)
	}
	if read.Name != "Checkout v2" {
		t.Fatalf("durable read returned %q, want the row it read again after the reload", read.Name)
	}
	f.assertCounts(t, "durable read raced by a reload", 2, 0)
	if got := f.cachedScript(t).Name; got != "Checkout v2" {
		t.Fatalf("cached script name = %q after the durable read, want the reload's newer row", got)
	}
	f.runner.refreshScriptsForHARead(true)
	if got := f.cachedScript(t).Name; got != "Checkout v2" {
		t.Fatalf("cached script name = %q after a later refresh, want the newer row", got)
	}
}

// The scheduler sweep caches its own content token, so the same race would
// leave the sweep's view stale; the publish-side guard covers it too.
func TestDurableScriptReadDoesNotPublishOverConcurrentSchedulerSweep(t *testing.T) {
	f := newContentRefreshFixture(t)
	if err := f.runner.refreshSchedulerContentForHASweep(); err != nil {
		t.Fatal(err)
	}
	f.store.mu.Lock()
	f.store.afterScriptGet = func() {
		f.exec(t, `UPDATE scripts SET name = 'Checkout v2' WHERE id = ?`, contentFixtureScript)
		if err := f.runner.refreshSchedulerContentForHASweep(); err != nil {
			t.Error(err)
		}
	}
	f.store.mu.Unlock()

	if _, _, err := f.runner.GetScriptDurable(contentFixtureScript); err != nil {
		t.Fatal(err)
	}
	if !f.runner.schedulerContentKnown {
		t.Fatal("the racing sweep did not cache its token; the probe did not exercise the race")
	}
	if got := f.cachedScript(t).Name; got != "Checkout v2" {
		t.Fatalf("cached script name = %q after the durable read, want the sweep's newer row", got)
	}
	if err := f.runner.refreshSchedulerContentForHASweep(); err != nil {
		t.Fatal(err)
	}
	if got := f.cachedScript(t).Name; got != "Checkout v2" {
		t.Fatalf("cached script name = %q after a later sweep, want the newer row", got)
	}
}

func TestArchivedScenarioRefreshDoesNotPublishOverConcurrentReload(t *testing.T) {
	f := newContentRefreshFixture(t)
	f.runner.refreshScenariosForHARead(true)
	f.store.mu.Lock()
	f.store.afterScheduleList = func() {
		f.exec(t, `UPDATE scenarios SET name = 'Peak v2' WHERE id = ?`, contentFixtureScenario)
		f.runner.refreshScenariosForHARead(true)
	}
	f.store.mu.Unlock()

	read, err := f.runner.refreshArchivedScenario(contentFixtureScenario)
	if err != nil || read == nil {
		t.Fatalf("refreshArchivedScenario = %#v, %v", read, err)
	}
	if read.Name != "Peak v2" {
		t.Fatalf("single-scenario refresh returned %q, want the row it read again after the reload", read.Name)
	}
	f.assertCounts(t, "single-scenario refresh raced by a reload", 2, 2)
	if got := f.cachedScenario(t).Name; got != "Peak v2" {
		t.Fatalf("cached scenario name = %q after the single-scenario refresh, want the reload's newer row", got)
	}
	f.runner.refreshScenariosForHARead(true)
	if got := f.cachedScenario(t).Name; got != "Peak v2" {
		t.Fatalf("cached scenario name = %q after a later refresh, want the newer row", got)
	}
}

// On a single controller nothing reloads after archive/restore or an import
// commit, so the durable read is the only thing that makes the cache match.
// A scenario-only reload (every ListScenarios with import publication runs
// one) must not stop the script publish.
func TestDurableScriptReadPublishesDespiteConcurrentScenarioReload(t *testing.T) {
	f := newContentRefreshFixture(t)
	f.runner.leadership = nil
	if err := f.runner.reloadStoredScripts(); err != nil {
		t.Fatal(err)
	}
	if err := f.runner.reloadStoredScenarios(); err != nil {
		t.Fatal(err)
	}
	script, err := f.store.GetScript(contentFixtureScript)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := f.store.SetObjectArchived("script", contentFixtureScript, script.UpdatedAt, true); err != nil || !changed {
		t.Fatalf("archive script: changed=%v err=%v", changed, err)
	}
	f.store.mu.Lock()
	f.store.afterScriptGet = func() {
		if err := f.runner.reloadStoredScenarios(); err != nil {
			t.Error(err)
		}
	}
	f.store.mu.Unlock()

	read, ok, err := f.runner.GetScriptDurable(contentFixtureScript)
	if err != nil || !ok || read == nil || read.Script == nil || read.Script.ArchivedAt == nil {
		t.Fatalf("GetScriptDurable = %#v, %v, %v; want the archived row", read, ok, err)
	}
	if cached := f.cachedScript(t); cached.Script == nil || cached.Script.ArchivedAt == nil {
		t.Fatal("cached script is not archived after the durable read; a scenario reload suppressed the script publish")
	}
}

// Same kind on a single controller: a script reload whose list ran before the
// archive committed installs while the durable read is reading. The durable
// read must read again and publish the archived row rather than leave the
// reload's pre-archive snapshot in place with nothing left to fix it.
func TestDurableScriptReadRereadsAfterSameKindReloadInstalls(t *testing.T) {
	f := newContentRefreshFixture(t)
	f.runner.leadership = nil
	if err := f.runner.reloadStoredScripts(); err != nil {
		t.Fatal(err)
	}
	listed := make(chan struct{})
	release := make(chan struct{})
	reloaded := make(chan error, 1)
	f.store.mu.Lock()
	f.store.afterScriptList = func() {
		close(listed)
		<-release
	}
	f.store.mu.Unlock()
	go func() { reloaded <- f.runner.reloadStoredScripts() }()
	<-listed // the reload holds a pre-archive snapshot

	script, err := f.store.GetScript(contentFixtureScript)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := f.store.SetObjectArchived("script", contentFixtureScript, script.UpdatedAt, true); err != nil || !changed {
		t.Fatalf("archive script: changed=%v err=%v", changed, err)
	}
	var reloadErr error
	f.store.mu.Lock()
	f.store.afterScriptGet = func() {
		// Let the stale reload install while the durable read is detached.
		close(release)
		reloadErr = <-reloaded
	}
	f.store.mu.Unlock()

	if _, _, err := f.runner.GetScriptDurable(contentFixtureScript); err != nil {
		t.Fatal(err)
	}
	if reloadErr != nil {
		t.Fatal(reloadErr)
	}
	if cached := f.cachedScript(t); cached.Script == nil || cached.Script.ArchivedAt == nil {
		t.Fatal("cached script lost the archive: the stale reload's snapshot was left in place")
	}
}

// bumpContentRevision stands in for an unrelated local content mutation
// publishing while a detached read is in flight.
func bumpContentRevision(runner *TestRunner) {
	runner.mu.Lock()
	runner.contentRevision++
	runner.mu.Unlock()
}

// After an attempt was interrupted by a same-kind install, the cache may hold
// the reload's pre-archive row. A local mutation fencing the next attempt must
// not end the refresh there; the read after it publishes the archived row.
func TestDurableScriptReadContinuesAfterLocalMutationFollowingInterruptedAttempt(t *testing.T) {
	f := newContentRefreshFixture(t)
	f.runner.leadership = nil
	if err := f.runner.reloadStoredScripts(); err != nil {
		t.Fatal(err)
	}
	listed := make(chan struct{})
	release := make(chan struct{})
	reloaded := make(chan error, 1)
	f.store.mu.Lock()
	f.store.afterScriptList = func() {
		close(listed)
		<-release
	}
	f.store.mu.Unlock()
	go func() { reloaded <- f.runner.reloadStoredScripts() }()
	<-listed

	script, err := f.store.GetScript(contentFixtureScript)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := f.store.SetObjectArchived("script", contentFixtureScript, script.UpdatedAt, true); err != nil || !changed {
		t.Fatalf("archive script: changed=%v err=%v", changed, err)
	}
	var reloadErr error
	reads := 0
	f.store.mu.Lock()
	f.store.afterScriptGet = func() {
		reads++
		// Attempt 1: the stale reload installs its pre-archive snapshot.
		close(release)
		reloadErr = <-reloaded
		f.store.mu.Lock()
		f.store.afterScriptGet = func() {
			reads++
			// Attempt 2: an unrelated local mutation fences this read.
			bumpContentRevision(f.runner)
			f.store.mu.Lock()
			f.store.afterScriptGet = func() { reads++ }
			f.store.mu.Unlock()
		}
		f.store.mu.Unlock()
	}
	f.store.mu.Unlock()

	if _, _, err := f.runner.GetScriptDurable(contentFixtureScript); err != nil {
		t.Fatal(err)
	}
	if reloadErr != nil {
		t.Fatal(reloadErr)
	}
	if reads != 3 {
		t.Fatalf("durable read attempts = %d, want 3", reads)
	}
	if cached := f.cachedScript(t); cached.Script == nil || cached.Script.ArchivedAt == nil {
		t.Fatal("cached script kept the stale reload's pre-archive row after a local mutation fenced the re-read")
	}
}

func TestArchivedScenarioRefreshContinuesAfterLocalMutationFollowingInterruptedAttempt(t *testing.T) {
	f := newContentRefreshFixture(t)
	f.runner.leadership = nil
	if err := f.runner.reloadStoredScripts(); err != nil {
		t.Fatal(err)
	}
	if err := f.runner.reloadStoredScenarios(); err != nil {
		t.Fatal(err)
	}
	// Park a scenario reload after its last read, so it holds a pre-archive
	// snapshot.
	listed := make(chan struct{})
	release := make(chan struct{})
	reloaded := make(chan error, 1)
	f.store.mu.Lock()
	f.store.afterScheduleList = func() {
		close(listed)
		<-release
	}
	f.store.mu.Unlock()
	go func() { reloaded <- f.runner.reloadStoredScenarios() }()
	<-listed

	scenario, _, err := f.store.GetScenario(contentFixtureScenario)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := f.store.SetObjectArchived("scenario", contentFixtureScenario, scenario.UpdatedAt, true); err != nil || !changed {
		t.Fatalf("archive scenario: changed=%v err=%v", changed, err)
	}
	var reloadErr error
	reads := 0
	f.store.mu.Lock()
	f.store.afterScheduleList = func() {
		reads++
		close(release)
		reloadErr = <-reloaded
		f.store.mu.Lock()
		f.store.afterScheduleList = func() {
			reads++
			bumpContentRevision(f.runner)
			f.store.mu.Lock()
			f.store.afterScheduleList = func() { reads++ }
			f.store.mu.Unlock()
		}
		f.store.mu.Unlock()
	}
	f.store.mu.Unlock()

	if _, err := f.runner.refreshArchivedScenario(contentFixtureScenario); err != nil {
		t.Fatal(err)
	}
	if reloadErr != nil {
		t.Fatal(reloadErr)
	}
	if reads != 3 {
		t.Fatalf("single-scenario refresh attempts = %d, want 3", reads)
	}
	if f.cachedScenario(t).ArchivedAt == nil {
		t.Fatal("cached scenario kept the stale reload's pre-archive row after a local mutation fenced the re-read")
	}
}

// A reload installing during every read exhausts the bounded attempts. The
// read then gives up without publishing, and the cache keeps the newest
// reload's row, which is newer than anything the read saw.
func TestDurableScriptReadGivesUpAfterBoundedAttempts(t *testing.T) {
	f := newContentRefreshFixture(t)
	f.runner.refreshScriptsForHARead(true)
	reads := 0
	var hook func()
	hook = func() {
		reads++
		f.exec(t, `UPDATE scripts SET name = ? WHERE id = ?`, fmt.Sprintf("Checkout v%d", reads+1), contentFixtureScript)
		f.runner.refreshScriptsForHARead(true)
		if reads < 10 { // a runaway loop stops here instead of hanging
			f.store.mu.Lock()
			f.store.afterScriptGet = hook
			f.store.mu.Unlock()
		}
	}
	f.store.mu.Lock()
	f.store.afterScriptGet = hook
	f.store.mu.Unlock()

	read, ok, err := f.runner.GetScriptDurable(contentFixtureScript)
	if err != nil || !ok || read == nil {
		t.Fatalf("GetScriptDurable = %#v, %v, %v", read, ok, err)
	}
	f.store.mu.Lock()
	f.store.afterScriptGet = nil
	f.store.mu.Unlock()
	if reads != durableSingleRowPublishAttempts {
		t.Fatalf("durable read attempts = %d, want the bound %d", reads, durableSingleRowPublishAttempts)
	}
	newest := fmt.Sprintf("Checkout v%d", reads+1)
	if read.Name != fmt.Sprintf("Checkout v%d", reads) {
		t.Fatalf("durable read returned %q, want the row its last attempt read", read.Name)
	}
	if got := f.cachedScript(t).Name; got != newest {
		t.Fatalf("cached script name = %q after giving up, want the newest reload's %q", got, newest)
	}
	f.runner.refreshScriptsForHARead(true)
	if got := f.cachedScript(t).Name; got != newest {
		t.Fatalf("cached script name = %q after a later refresh, want %q", got, newest)
	}
}

// syncScenarioScheduleLifecycleForTest orders states by revision, but sweep
// saves write a new state at the same revision. A reload that installs such a
// state while the lifecycle is read must not be overwritten by the older read.
func TestScheduleLifecycleSyncDoesNotPublishOverSameRevisionReload(t *testing.T) {
	f := newContentRefreshFixture(t)
	now := time.Now().UTC()
	if err := f.store.SaveTest(&storage.TestRecord{ID: "content-test", Name: "Nightly run", Status: "completed", ProjectID: storage.DefaultProjectID, ScenarioID: contentFixtureScenario}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveScenarioScheduleOccurrence(&storage.ScenarioScheduleOccurrence{
		ID: "content-occurrence", ScheduleID: contentFixtureSchedule, ScenarioID: contentFixtureScenario,
		ScheduleRevision: 1, PlannedAt: now.Add(-time.Minute), MaterializedAt: &now, Status: "materialized",
		ReasonCode: "started", TestID: "content-test", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	f.runner.refreshScenariosForHARead(true)
	f.store.mu.Lock()
	f.store.afterScheduleGet = func() {
		// A same-revision state change, as a sweep save writes, then an HA
		// refresh that installs it and records the token.
		f.exec(t, `UPDATE scenario_schedules SET name = 'Nightly v2' WHERE id = ?`, contentFixtureSchedule)
		f.runner.refreshScenariosForHARead(true)
	}
	f.store.mu.Unlock()

	if err := f.runner.syncScenarioScheduleLifecycleForTest("content-test"); err != nil {
		t.Fatal(err)
	}
	if schedules := f.cachedScenario(t).Schedules; len(schedules) != 1 || schedules[0].Name != "Nightly v2" {
		t.Fatalf("cached schedules = %#v, want the same-revision state the reload installed", schedules)
	}
	f.runner.refreshScenariosForHARead(true)
	if schedules := f.cachedScenario(t).Schedules; len(schedules) != 1 || schedules[0].Name != "Nightly v2" {
		t.Fatalf("cached schedules after a later refresh = %#v, want the newer state", schedules)
	}
}

// A schedule create whose cache append lands after a reload installed a
// snapshot without it may be resurrecting a schedule another replica deleted.
// The append drops the scenario tokens so the next HA refresh and scheduler
// sweep rebuild from the database instead of keeping the phantom.
func TestScheduleCreateAfterReloadInstallDropsContentTokens(t *testing.T) {
	phantom := &storage.ScenarioSchedule{
		ID: "content-phantom", ScenarioID: contentFixtureScenario, ProjectID: storage.DefaultProjectID,
		Revision: 1, Name: "Deleted elsewhere", CronExpr: "0 * * * *", Timezone: "UTC", Enabled: true,
	}
	hasPhantom := func(f *contentRefreshFixture) bool {
		for _, schedule := range f.cachedScenario(t).Schedules {
			if schedule != nil && schedule.ID == phantom.ID {
				return true
			}
		}
		return false
	}
	appendAfterInstall := func(t *testing.T, f *contentRefreshFixture, install func()) {
		t.Helper()
		f.runner.mu.Lock()
		fence, err := f.runner.captureScenarioScheduleMemoryFenceLocked(contentFixtureScenario, phantom.ID)
		f.runner.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		// The create committed and another replica deleted it again; this
		// replica then installs a post-delete snapshot and records its token.
		f.exec(t, `UPDATE scenarios SET name = 'Peak v2' WHERE id = ?`, contentFixtureScenario)
		install()
		f.runner.mu.Lock()
		err = f.runner.installScenarioScheduleAfterPersistenceLocked(cloneScenarioSchedule(phantom), fence)
		f.runner.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if !hasPhantom(f) {
			t.Fatal("the create's append did not land; the probe did not exercise the race")
		}
	}
	t.Run("HA read refresh", func(t *testing.T) {
		f := newContentRefreshFixture(t)
		f.runner.refreshScenariosForHARead(true)
		appendAfterInstall(t, f, func() { f.runner.refreshScenariosForHARead(true) })
		f.runner.refreshScenariosForHARead(true)
		if hasPhantom(f) {
			t.Fatal("the phantom schedule survived the next HA refresh")
		}
	})
	t.Run("scheduler sweep", func(t *testing.T) {
		f := newContentRefreshFixture(t)
		if err := f.runner.refreshSchedulerContentForHASweep(); err != nil {
			t.Fatal(err)
		}
		appendAfterInstall(t, f, func() {
			if err := f.runner.refreshSchedulerContentForHASweep(); err != nil {
				t.Fatal(err)
			}
		})
		if err := f.runner.refreshSchedulerContentForHASweep(); err != nil {
			t.Fatal(err)
		}
		if hasPhantom(f) {
			t.Fatal("the phantom schedule survived the next scheduler sweep")
		}
	})
}

// Without a racing reload the single-row paths still publish what they read.
func TestDurableSingleRowReadsPublishWithoutConcurrentReload(t *testing.T) {
	f := newContentRefreshFixture(t)
	f.runner.refreshScenariosForHARead(true)
	f.exec(t, `UPDATE scripts SET name = 'Checkout v2' WHERE id = ?`, contentFixtureScript)
	f.exec(t, `UPDATE scenarios SET name = 'Peak v2' WHERE id = ?`, contentFixtureScenario)
	if _, _, err := f.runner.GetScriptDurable(contentFixtureScript); err != nil {
		t.Fatal(err)
	}
	if _, err := f.runner.refreshArchivedScenario(contentFixtureScenario); err != nil {
		t.Fatal(err)
	}
	if got := f.cachedScript(t).Name; got != "Checkout v2" {
		t.Fatalf("durable script read did not publish: cached name %q", got)
	}
	if got := f.cachedScenario(t).Name; got != "Peak v2" {
		t.Fatalf("single-scenario refresh did not publish: cached name %q", got)
	}
}

// A lost data-pool compare-and-swap proves the cached scenario disagrees with
// the stored row even when no tracked table changed, so the 409 path must
// rebuild the cache instead of trusting the unchanged content token; otherwise
// every retry the response asks for would hit the same 409.
func TestUpdateScenarioDataPoolsConflictRebuildsCacheWithUnchangedToken(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	now := time.Now().UTC()
	script := &dsl.Script{
		ID: "pool-conflict-script", Name: "Checkout", Protocol: "http", Version: "1.0.0", ProjectID: storage.DefaultProjectID,
		Config: dsl.ScriptConfig{BaseURL: "https://example.test"}, Actions: []dsl.Action{{Name: "Open", Type: "GET", Target: "/"}},
	}
	if err := store.SaveScript(script); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveScenario(&storage.Scenario{ID: "pool-conflict-scenario", Name: "Peak", Duration: "1m", CreatedAt: now, UpdatedAt: now},
		[]storage.ScenarioScript{{ScenarioID: "pool-conflict-scenario", ScriptID: script.ID, VUsers: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-conflict-pool", Name: "Customers", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	server.runner.leadership = &executionLeadership{now: time.Now}
	// With direct-import publication configured, GetScenario revalidates the
	// cached updated_at against the stored row and hides a mismatch as a 404
	// before the handler reaches its compare-and-swap. Turn it off so the
	// handler acts on the cached value, as it does on stores without it.
	server.runner.importPublicationMu.Lock()
	server.runner.importPublicationSnapshot = nil
	server.runner.importPublicationMu.Unlock()
	// Cache the scenario and record the content token it was built from.
	server.runner.refreshScenariosForHARead(true)
	durable, _, err := store.GetScenario("pool-conflict-scenario")
	if err != nil {
		t.Fatal(err)
	}
	// A cached clock that differs from the stored one with no database write:
	// the content token is unchanged.
	server.runner.mu.Lock()
	server.runner.scenarios["pool-conflict-scenario"].UpdatedAt = durable.UpdatedAt.Add(-time.Second)
	server.runner.mu.Unlock()

	body := bytes.NewBufferString(`{"data_pools":[{"pool_id":"pool-conflict-pool","alias":"customers","access_mode":"read_only","selection_strategy":"sequential"}]}`)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/scenarios/pool-conflict-scenario/data-pools", body)
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusConflict {
		t.Fatalf("status = %d body=%s, want 409 from the lost compare-and-swap", resp.Code, resp.Body.String())
	}
	server.runner.mu.RLock()
	cached := server.runner.scenarios["pool-conflict-scenario"].UpdatedAt
	server.runner.mu.RUnlock()
	if !cached.Equal(durable.UpdatedAt) {
		t.Fatalf("cached updated_at after the 409 = %s, want the durable %s", cached, durable.UpdatedAt)
	}
}

// forget must win over a reload that read its token before forget ran.
func TestHAContentTokenForgetDefeatsInFlightRecord(t *testing.T) {
	var token haContentToken
	generation := token.begin()
	token.forget()
	token.record(generation, "v1")
	if token.current("v1") {
		t.Fatal("a reload that began before forget recorded its token afterwards")
	}
	token.record(token.begin(), "v1")
	if !token.current("v1") {
		t.Fatal("a reload that began after forget did not record its token")
	}
}
