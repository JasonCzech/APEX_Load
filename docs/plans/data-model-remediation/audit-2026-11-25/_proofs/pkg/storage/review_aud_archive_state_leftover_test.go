package storage

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// TestReviewAUDDeletesLeaveArchiveStateRows (audit D, low): object_archive_states
// names its script or scenario by (resource_type, resource_id), with no key,
// and no delete removes it: deleting an archived script, an archived
// scenario, or their whole project leaves the row behind for good. The test
// fails while rows remain.
func TestReviewAUDDeletesLeaveArchiveStateRows(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "archive-state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC()
	const project = "aud-archive-state"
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
	for _, id := range []string{"aud-as-s1", "aud-as-s2"} {
		if err := store.SaveScript(&dsl.Script{ID: id, Name: id, Protocol: "http", ProjectID: project}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveScenario(&Scenario{ID: "aud-as-sc", Name: "sc", ProjectID: project, Duration: "1m", CreatedAt: now, UpdatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	archive("script", "aud-as-s1")
	archive("script", "aud-as-s2")
	archive("scenario", "aud-as-sc")
	if err := store.DeleteScript("aud-as-s1"); err != nil {
		t.Fatalf("delete archived script: %v", err)
	}
	var afterScriptDelete int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM object_archive_states WHERE resource_id = 'aud-as-s1'`).Scan(&afterScriptDelete); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteProject(project); err != nil {
		t.Fatalf("delete project: %v", err)
	}
	var afterProjectDelete int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM object_archive_states`).Scan(&afterProjectDelete); err != nil {
		t.Fatal(err)
	}
	if afterScriptDelete != 0 || afterProjectDelete != 0 {
		t.Fatalf("object_archive_states rows left: %d after deleting the archived script, %d after deleting the project (want 0 and 0)", afterScriptDelete, afterProjectDelete)
	}
}
