package storage

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// TestReviewAUDRunSavesBumpTheContentToken (audit D, finding: WP5.1 gate).
// The scheduler content revision is the token WP5.1's follower refresh of
// scripts and scenarios is gated on. Every full save of a run that has a
// scenario takes a lock-only no-op UPDATE of the scenario row
// (validateScenarioProjectPlacement), and the content triggers bump the
// revision for any UPDATE, changed or not. So saving a run, which changes no
// script and no scenario, moves the token and every follower reloads every
// script and scenario. The test fails while that holds.
func TestReviewAUDRunSavesBumpTheContentToken(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "token.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	audRunSavesBumpTheContentToken(t, store)
}

func audRunSavesBumpTheContentToken(t *testing.T, store *SQLiteStore) {
	now := time.Now().UTC()
	if err := store.SaveScript(&dsl.Script{ID: "aud-tok-script", Name: "s", Protocol: "http", ProjectID: DefaultProjectID}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveScenario(&Scenario{ID: "aud-tok-scenario", Name: "sc", ProjectID: DefaultProjectID, Duration: "1m", CreatedAt: now, UpdatedAt: now},
		[]ScenarioScript{{ScriptID: "aud-tok-script", Name: "s", VUsers: 1}}); err != nil {
		t.Fatal(err)
	}
	run := &TestRecord{ID: "aud-tok-run", Name: "run", ProjectID: DefaultProjectID, ScenarioID: "aud-tok-scenario", Status: "RUNNING", StartTime: now, Groups: []any{}}
	if err := store.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	token := func() string {
		v, err := store.SchedulerContentVersion()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	admission := func() int64 {
		v, err := store.StartAdmissionRevision()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	beforeToken, beforeAdmission := token(), admission()
	// A later save of the same run: a status change, nothing authored.
	run.Status = "STOPPING"
	if err := store.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	afterToken, afterAdmission := token(), admission()
	if afterToken != beforeToken || afterAdmission != beforeAdmission {
		t.Fatalf("saving a run moved the script/scenario content token %s -> %s and the start admission revision %d -> %d; no script, scenario, schedule or binding changed",
			beforeToken, afterToken, beforeAdmission, afterAdmission)
	}
}
