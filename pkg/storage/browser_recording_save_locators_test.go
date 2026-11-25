package storage

import (
	"path/filepath"
	"testing"
)

func exerciseBrowserRecordingSaveLocators(t *testing.T, s *SQLiteStore) {
	t.Helper()
	project := &Project{ID: "locator-project", Name: "Locator project"}
	if err := s.SaveProject(project); err != nil {
		t.Fatal(err)
	}
	staged := BrowserRecordingSaveLocator{RecordingID: "rec-1", ProjectID: project.ID, State: BrowserRecordingSaveLocatorStaged, LocatorJSON: `{"state":"staged"}`}
	if raw, err := s.GetBrowserRecordingSaveLocator("rec-1"); err != nil || raw != "" {
		t.Fatalf("absent locator = %q, %v", raw, err)
	}
	if ok, err := s.CompareAndSwapBrowserRecordingSaveLocator(staged, ""); err != nil || !ok {
		t.Fatalf("create = %v, %v", ok, err)
	}
	if ok, err := s.CompareAndSwapBrowserRecordingSaveLocator(staged, ""); err != nil || ok {
		t.Fatalf("a second create wrote: %v, %v", ok, err)
	}
	published := staged
	published.State, published.LocatorJSON = BrowserRecordingSaveLocatorPublished, `{"state":"published"}`
	if ok, err := s.CompareAndSwapBrowserRecordingSaveLocator(published, `{"state":"other"}`); err != nil || ok {
		t.Fatalf("a stale swap wrote: %v, %v", ok, err)
	}
	moved := published
	moved.ProjectID = DefaultProjectID
	if ok, err := s.CompareAndSwapBrowserRecordingSaveLocator(moved, staged.LocatorJSON); err != nil || ok {
		t.Fatalf("a swap moved the locator to another project: %v, %v", ok, err)
	}
	if ok, err := s.CompareAndSwapBrowserRecordingSaveLocator(published, staged.LocatorJSON); err != nil || !ok {
		t.Fatalf("publish = %v, %v", ok, err)
	}
	if raw, err := s.GetBrowserRecordingSaveLocator("rec-1"); err != nil || raw != published.LocatorJSON {
		t.Fatalf("published locator = %q, %v", raw, err)
	}
	if ok, err := s.DeleteBrowserRecordingSaveLocator("rec-1", staged.LocatorJSON); err != nil || ok {
		t.Fatalf("a stale delete removed the row: %v, %v", ok, err)
	}
	if ok, err := s.DeleteBrowserRecordingSaveLocator("rec-1", published.LocatorJSON); err != nil || !ok {
		t.Fatalf("delete = %v, %v", ok, err)
	}
	// A cleared locator is gone, so the recording can be saved again.
	if ok, err := s.CompareAndSwapBrowserRecordingSaveLocator(staged, ""); err != nil || !ok {
		t.Fatalf("re-create after delete = %v, %v", ok, err)
	}
	if err := s.DeleteProject(project.ID); err != nil {
		t.Fatal(err)
	}
	if raw, err := s.GetBrowserRecordingSaveLocator("rec-1"); err != nil || raw != "" {
		t.Fatalf("the locator outlived its project: %q, %v", raw, err)
	}
}

// TestBrowserRecordingSaveLocators: create only when absent, swap and delete
// only against the exact stored encoding, never across projects, and the
// row goes with its project.
func TestBrowserRecordingSaveLocators(t *testing.T) {
	s, err := NewSQLiteStore(filepath.Join(t.TempDir(), "locators.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	exerciseBrowserRecordingSaveLocators(t, s)
}
