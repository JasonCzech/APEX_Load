package storage

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// Review round 14: a placement check's deterministic refusals (a missing
// parent, a scenario in another project) match ErrPlacementRefused, so
// admission tells them apart from a storage failure that may pass. Their
// messages are unchanged, and a missing project still matches its own marker.
func TestPlacementRefusalsMatchErrPlacementRefused(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "placement.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.SaveScenario(&Scenario{ID: "scenario-a", Name: "Scenario", Duration: "2m", CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	mismatch := validateScenarioProjectPlacement(tx, "scenario-a", "other-project", "run monitors")
	if !errors.Is(mismatch, ErrPlacementRefused) || mismatch.Error() != `run monitors scenario "scenario-a" belongs to project "`+DefaultProjectID+`", not "other-project"` {
		t.Fatalf("scenario in another project = %v, want an ErrPlacementRefused with its message", mismatch)
	}
	missing := validateScenarioProjectPlacement(tx, "scenario-missing", DefaultProjectID, "run monitors")
	if !errors.Is(missing, ErrPlacementRefused) || missing.Error() != "run monitors scenario not found: scenario-missing" {
		t.Fatalf("missing scenario = %v, want an ErrPlacementRefused with its message", missing)
	}
	project := lockRequiredPlacementParent(tx, `UPDATE projects SET updated_at = updated_at WHERE id = ?`, "project-missing", "run", "project")
	if !errors.Is(project, ErrPlacementRefused) || !errors.Is(project, errPlacementProjectNotFound) {
		t.Fatalf("missing project = %v, want both markers", project)
	}
	if err := validateScenarioProjectPlacement(tx, "scenario-a", DefaultProjectID, "run monitors"); err != nil {
		t.Fatalf("scenario in its project = %v", err)
	}
}
