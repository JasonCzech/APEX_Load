package storage

import (
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// An archived auto scenario is not linked to: a later scripts-only run of
// that name is created without a scenario. A queued run already linked to it
// still passes the start's source check (it did not choose the scenario).
func TestArchivedScriptsOnlyScenarioDoesNotBlockRuns(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	scriptID := seedScriptsOnlyProject(t, store, "so-arch")
	now := time.Now().UTC()
	first := &TestRecord{ID: "so-arch-1", Name: "Smoke", ProjectID: "so-arch", Status: "QUEUED", StartTime: now, Groups: scriptsOnlyGroups(scriptID)}
	if created, err := store.CreateTestIfAbsent(first); err != nil || !created {
		t.Fatalf("first create = %v, %v", created, err)
	}
	scenario, _, err := store.GetScenario(first.ScenarioID)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := store.SetObjectArchived("scenario", scenario.ID, scenario.UpdatedAt, true); err != nil || !changed {
		t.Fatalf("archive the auto scenario = %v, %v", changed, err)
	}
	second := &TestRecord{ID: "so-arch-2", Name: "Smoke", ProjectID: "so-arch", Status: "QUEUED", StartTime: now.Add(time.Second), Groups: scriptsOnlyGroups(scriptID)}
	if created, err := store.CreateTestIfAbsent(second); err != nil || !created {
		t.Fatalf("scripts-only run after its name's auto scenario was archived: created=%v err=%v", created, err)
	}
	if second.ScenarioID != "" {
		t.Fatalf("the new run was linked to the archived scenario %q", second.ScenarioID)
	}
	stored, err := store.GetTest(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := ensureTestSourcesActiveTx(tx, stored); err != nil {
		t.Fatalf("the queued run linked to its archived auto scenario cannot start: %v", err)
	}
	if !stored.ScenarioAutoAssigned {
		t.Fatal("the linked run does not record that its scenario was auto-assigned")
	}
	chose := *stored
	chose.ScenarioAutoAssigned = false
	if err := ensureTestSourcesActiveTx(tx, &chose); err == nil {
		t.Fatal("a run that chose the archived scenario passed the source check")
	}
}

// A failed create restores the caller's record, so the retry links again.
func TestRetryAfterARolledBackCreateLinksAgain(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	scriptID := seedScriptsOnlyProject(t, store, "so-retry")
	if _, err := store.db.Exec(`CREATE TRIGGER so_fail_once BEFORE INSERT ON tests WHEN NEW.id = 'so-retry-run' BEGIN SELECT RAISE(ABORT, 'transient'); END`); err != nil {
		t.Fatal(err)
	}
	record := &TestRecord{ID: "so-retry-run", Name: "Retry smoke", ProjectID: "so-retry", Status: "QUEUED", StartTime: time.Now().UTC(), Groups: scriptsOnlyGroups(scriptID)}
	if _, err := store.CreateTestIfAbsent(record); err == nil {
		t.Fatal("the first attempt should fail")
	}
	if record.ScenarioID != "" {
		t.Fatalf("the failed attempt left ScenarioID %q on the record", record.ScenarioID)
	}
	if _, err := store.db.Exec(`DROP TRIGGER so_fail_once`); err != nil {
		t.Fatal(err)
	}
	if created, err := store.CreateTestIfAbsent(record); err != nil || !created {
		t.Fatalf("retry of the same record = %v, %v", created, err)
	}
	// A record still carrying the ID of a scenario that does not exist (a
	// caller that kept a copy) is linked again too.
	copied := &TestRecord{ID: "so-retry-run-2", Name: "Other smoke", ProjectID: "so-retry", Status: "QUEUED", StartTime: time.Now().UTC(), Groups: scriptsOnlyGroups(scriptID)}
	copied.ScenarioID, copied.ScenarioAutoAssigned = scriptsOnlyRunScenarioID(copied), true
	if created, err := store.CreateTestIfAbsent(copied); err != nil || !created {
		t.Fatalf("create with a phantom auto scenario ID = %v, %v", created, err)
	}
	if _, _, err := store.GetScenario(copied.ScenarioID); err != nil {
		t.Fatalf("the phantom scenario was not created: %v", err)
	}
}

// A later scripts-only run of the same name links to the existing scenario
// as it is: its groups are not added.
func TestLaterScriptsOnlyRunLeavesTheScenarioGroupsAlone(t *testing.T) {
	store := openSchemaLintSQLiteStore(t)
	scriptID := seedScriptsOnlyProject(t, store, "so-grow")
	if err := store.SaveScript(&dsl.Script{ID: "so-grow-other", Name: "Other", ProjectID: "so-grow"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	first := &TestRecord{ID: "so-grow-1", Name: "Smoke", ProjectID: "so-grow", Status: "QUEUED", StartTime: now, Groups: scriptsOnlyGroups(scriptID)}
	if err := store.SaveTest(first); err != nil {
		t.Fatal(err)
	}
	_, before, err := store.GetScenario(first.ScenarioID)
	if err != nil {
		t.Fatal(err)
	}
	second := &TestRecord{ID: "so-grow-2", Name: "Smoke", ProjectID: "so-grow", Status: "QUEUED", StartTime: now, Groups: []any{
		map[string]any{"name": "a", "script_id": "so-grow-other", "vusers": 9},
		map[string]any{"name": "b", "script_id": "so-grow-other", "vusers": 9},
	}}
	if err := store.SaveTest(second); err != nil {
		t.Fatal(err)
	}
	_, after, err := store.GetScenario(first.ScenarioID)
	if err != nil {
		t.Fatal(err)
	}
	if second.ScenarioID != first.ScenarioID || len(after) != len(before) {
		t.Fatalf("run 2 (scenario %q) changed the scenario's groups from %+v to %+v", second.ScenarioID, before, after)
	}
}
