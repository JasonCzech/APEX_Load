package storage

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func openReportDefinitionStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(t.TempDir() + "/report-definitions.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func sampleStoredReportDefinition(id, projectID, name string) *StoredReportDefinition {
	return &StoredReportDefinition{ID: id, ProjectID: projectID, Name: name, Owner: "analyst", DefinitionJSON: `{"name":"` + name + `"}`}
}

func seedReportDefinitionProject(t *testing.T, s *SQLiteStore, id string) {
	t.Helper()
	now := time.Now().UTC()
	if err := s.SaveProject(&Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("save project %s: %v", id, err)
	}
}

// exerciseReportDefinitionRevisionConflict: a create stores revision 1, an
// update at the stored revision moves it on, and a stale update or delete
// changes nothing.
func exerciseReportDefinitionRevisionConflict(t *testing.T, s *SQLiteStore) {
	t.Helper()
	seedReportDefinitionProject(t, s, "tmpl-a")
	def := sampleStoredReportDefinition("def-1", "tmpl-a", "Weekly")
	if err := s.CreateReportDefinition(def); err != nil {
		t.Fatalf("create: %v", err)
	}
	if def.Revision != 1 || def.CreatedAt.IsZero() {
		t.Fatalf("created = %+v", def)
	}
	loaded, err := s.GetReportDefinition("def-1")
	if err != nil || loaded.Name != "Weekly" || loaded.Revision != 1 || loaded.Owner != "analyst" || loaded.ProjectID != "tmpl-a" {
		t.Fatalf("get = %+v, %v", loaded, err)
	}
	edit := sampleStoredReportDefinition("def-1", "tmpl-a", "Weekly v2")
	edit.Owner = "someone else"
	if ok, err := s.UpdateReportDefinitionIfRevision(edit, 1); err != nil || !ok || edit.Revision != 2 {
		t.Fatalf("update = %v, %v, revision %d", ok, err, edit.Revision)
	}
	if edit.Owner != "analyst" {
		t.Fatalf("an update changed the owner to %q", edit.Owner)
	}
	stale := sampleStoredReportDefinition("def-1", "tmpl-a", "Stale")
	if ok, err := s.UpdateReportDefinitionIfRevision(stale, 1); err != nil || ok {
		t.Fatalf("stale update = %v, %v", ok, err)
	}
	if ok, err := s.UpdateReportDefinitionIfRevision(sampleStoredReportDefinition("missing", "tmpl-a", "X"), 1); err != nil || ok {
		t.Fatalf("update of an unknown id = %v, %v", ok, err)
	}
	var refused *ReportDefinitionRefused
	if _, err := s.UpdateReportDefinitionIfRevision(sampleStoredReportDefinition("def-1", "tmpl-a", "X"), 0); !errors.As(err, &refused) {
		t.Fatalf("update without a revision = %v", err)
	}
	if loaded, _ := s.GetReportDefinition("def-1"); loaded.Name != "Weekly v2" || loaded.Revision != 2 {
		t.Fatalf("after a stale update = %+v", loaded)
	}
	if ok, err := s.DeleteReportDefinitionIfRevision("def-1", "tmpl-a", 1); err != nil || ok {
		t.Fatalf("stale delete = %v, %v", ok, err)
	}
	if ok, err := s.DeleteReportDefinitionIfRevision("def-1", "other-project", 2); err != nil || ok {
		t.Fatalf("delete from another project = %v, %v", ok, err)
	}
	if ok, err := s.DeleteReportDefinitionIfRevision("def-1", "tmpl-a", 2); err != nil || !ok {
		t.Fatalf("delete = %v, %v", ok, err)
	}
	if _, err := s.GetReportDefinition("def-1"); !errors.Is(err, ErrReportDefinitionNotFound) {
		t.Fatalf("get after delete = %v", err)
	}
	if err := s.CreateReportDefinition(sampleStoredReportDefinition("def-x", "no-such-project", "X")); !errors.As(err, &refused) {
		t.Fatalf("create in an unknown project = %v", err)
	}
}

// exerciseReportDefinitionNameUniquePerProject: one name once per project,
// on create and on rename; another project may use it; the per-project
// limit holds.
func exerciseReportDefinitionNameUniquePerProject(t *testing.T, s *SQLiteStore) {
	t.Helper()
	seedReportDefinitionProject(t, s, "tmpl-b")
	seedReportDefinitionProject(t, s, "tmpl-c")
	if err := s.CreateReportDefinition(sampleStoredReportDefinition("u-1", "tmpl-b", "Release")); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateReportDefinition(sampleStoredReportDefinition("u-2", "tmpl-b", "Release")); !errors.Is(err, ErrReportDefinitionNameTaken) {
		t.Fatalf("duplicate name = %v", err)
	}
	if err := s.CreateReportDefinition(sampleStoredReportDefinition("u-2b", "tmpl-b", " RELEASE ")); !errors.Is(err, ErrReportDefinitionNameTaken) {
		t.Fatalf("the same name in another case = %v", err)
	}
	if err := s.CreateReportDefinition(sampleStoredReportDefinition("u-3", "tmpl-c", "Release")); err != nil {
		t.Fatalf("same name in another project = %v", err)
	}
	if err := s.CreateReportDefinition(sampleStoredReportDefinition("u-4", "tmpl-b", "Nightly")); err != nil {
		t.Fatal(err)
	}
	rename := sampleStoredReportDefinition("u-4", "tmpl-b", "Release")
	if _, err := s.UpdateReportDefinitionIfRevision(rename, 1); !errors.Is(err, ErrReportDefinitionNameTaken) {
		t.Fatalf("rename onto a taken name = %v", err)
	}
	list, err := s.ListReportDefinitions("tmpl-b")
	if err != nil || len(list) != 2 || list[0].Name != "Nightly" || list[1].Name != "Release" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	for index := len(list); index < MaxReportDefinitionsPerProject; index++ {
		if err := s.CreateReportDefinition(sampleStoredReportDefinition(fmt.Sprintf("fill-%d", index), "tmpl-b", fmt.Sprintf("Fill %02d", index))); err != nil {
			t.Fatalf("fill %d: %v", index, err)
		}
	}
	var refused *ReportDefinitionRefused
	if err := s.CreateReportDefinition(sampleStoredReportDefinition("over", "tmpl-b", "One too many")); !errors.As(err, &refused) {
		t.Fatalf("template %d = %v", MaxReportDefinitionsPerProject+1, err)
	}
	if err := s.CreateReportDefinition(sampleStoredReportDefinition("other-ok", "tmpl-c", "Another")); err != nil {
		t.Fatalf("another project is not limited by this one: %v", err)
	}
}

// exerciseReportDefinitionsDeletedWithProject: a project's templates go with
// it; another project's stay.
func exerciseReportDefinitionsDeletedWithProject(t *testing.T, s *SQLiteStore) {
	t.Helper()
	seedReportDefinitionProject(t, s, "tmpl-gone")
	seedReportDefinitionProject(t, s, "tmpl-kept")
	if err := s.CreateReportDefinition(sampleStoredReportDefinition("gone-1", "tmpl-gone", "A")); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateReportDefinition(sampleStoredReportDefinition("kept-1", "tmpl-kept", "A")); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProject("tmpl-gone"); err != nil {
		t.Fatalf("delete project: %v", err)
	}
	if _, err := s.GetReportDefinition("gone-1"); !errors.Is(err, ErrReportDefinitionNotFound) {
		t.Fatalf("template of a deleted project = %v", err)
	}
	if _, err := s.GetReportDefinition("kept-1"); err != nil {
		t.Fatalf("another project's template = %v", err)
	}
}

func TestReportDefinitionRevisionConflict(t *testing.T) {
	exerciseReportDefinitionRevisionConflict(t, openReportDefinitionStore(t))
}

func TestReportDefinitionNameUniquePerProject(t *testing.T) {
	exerciseReportDefinitionNameUniquePerProject(t, openReportDefinitionStore(t))
}

func TestReportDefinitionsDeletedWithProject(t *testing.T) {
	exerciseReportDefinitionsDeletedWithProject(t, openReportDefinitionStore(t))
}
