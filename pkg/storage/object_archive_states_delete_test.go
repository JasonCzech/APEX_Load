package storage

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// object_archive_states names its script or scenario by (resource_type,
// resource_id), with no key: deleting an archived script, an archived
// scenario, or their whole project removes its rows too.
func TestDeletesRemoveObjectArchiveStateRows(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "archive-state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC()
	const project = "archive-state"
	if err := store.SaveProject(&Project{ID: project, Name: project, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	archive := func(kind, id string) {
		t.Helper()
		table := map[string]string{"script": "scripts", "scenario": "scenarios"}[kind]
		var updated time.Time
		if err := store.db.QueryRow(`SELECT updated_at FROM `+table+` WHERE id = ?`, id).Scan(&updated); err != nil {
			t.Fatal(err)
		}
		if changed, err := store.SetObjectArchived(kind, id, updated, true); err != nil || !changed {
			t.Fatalf("archive %s %s: %v, %v", kind, id, changed, err)
		}
	}
	rowsFor := func(id string) int {
		t.Helper()
		var n int
		if err := store.db.QueryRow(`SELECT COUNT(*) FROM object_archive_states WHERE resource_id = ?`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, id := range []string{"as-s1", "as-s2"} {
		if err := store.SaveScript(&dsl.Script{ID: id, Name: id, Protocol: "http", ProjectID: project}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"as-sc1", "as-sc2"} {
		if err := store.SaveScenario(&Scenario{ID: id, Name: id, ProjectID: project, Duration: "1m", CreatedAt: now, UpdatedAt: now}, nil); err != nil {
			t.Fatal(err)
		}
	}
	archive("script", "as-s1")
	archive("script", "as-s2")
	archive("scenario", "as-sc1")
	archive("scenario", "as-sc2")
	if err := store.DeleteScript("as-s1"); err != nil {
		t.Fatalf("delete archived script: %v", err)
	}
	if n := rowsFor("as-s1"); n != 0 {
		t.Fatalf("%d archive state rows left after deleting the archived script", n)
	}
	if err := store.DeleteScenario("as-sc1"); err != nil {
		t.Fatalf("delete archived scenario: %v", err)
	}
	if n := rowsFor("as-sc1"); n != 0 {
		t.Fatalf("%d archive state rows left after deleting the archived scenario", n)
	}
	if err := store.DeleteProject(project); err != nil {
		t.Fatalf("delete project: %v", err)
	}
	var left int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM object_archive_states`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("%d archive state rows left after deleting the project", left)
	}
}
