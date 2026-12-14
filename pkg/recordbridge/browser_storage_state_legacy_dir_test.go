package recordbridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Baseline Low (HA without scale-out): login states saved before the hashed
// directory form, for a project ID outside [a-z0-9-], stay listable and
// reusable in place, but never when another project maps to the legacy name.
func TestBrowserStorageStateLegacyProjectDirStaysReadable(t *testing.T) {
	exportDir := t.TempDir()
	t.Setenv("APEXLOAD_EXPORT_DIR", exportDir)
	const projectID = "Team_Alpha"
	legacyDir := "team-alpha"
	if current := browserStorageStateProjectDir(projectID); current == legacyDir {
		t.Fatalf("fixture: %q already maps to the legacy directory", projectID)
	}
	if err := os.MkdirAll(filepath.Join(exportDir, browserStorageStateDir, legacyDir), 0o755); err != nil {
		t.Fatal(err)
	}
	const file = "checkout-rec1-state.json"
	if err := os.WriteFile(filepath.Join(exportDir, browserStorageStateDir, legacyDir, file), []byte(`{"cookies":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	projectIDs := []string{projectID, "unrelated"}
	var listErr error
	svc := &Service{
		Recording: NewBrowserRecordingManager(nil),
		ListProjectIDs: func(context.Context) ([]string, error) {
			return projectIDs, listErr
		},
	}
	list := func() []browserStorageStateSummary {
		t.Helper()
		rec := httptest.NewRecorder()
		svc.HandleListBrowserRecordingStorageStates(rec, httptest.NewRequest(http.MethodGet, "/api/v1/browser-recorder/storage-states?project_id="+projectID, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
		}
		var payload struct {
			States []browserStorageStateSummary `json:"states"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		return payload.States
	}

	states := list()
	if len(states) != 1 || states[0].Path != legacyDir+"/"+file {
		t.Fatalf("states = %+v, want the legacy %s/%s", states, legacyDir, file)
	}
	if _, err := svc.confineStorageStatePathContext(context.Background(), states[0].Path, projectID); err != nil {
		t.Fatalf("legacy path is not reusable by its project: %v", err)
	}
	if _, err := svc.confineStorageStatePathContext(context.Background(), states[0].Path, "other-project"); err == nil {
		t.Fatal("legacy path is reusable from another project")
	}

	notReadable := func(label string) {
		t.Helper()
		if states := list(); len(states) != 0 {
			t.Fatalf("states %s = %+v, want none", label, states)
		}
		if _, err := svc.confineStorageStatePathContext(context.Background(), legacyDir+"/"+file, projectID); err == nil {
			t.Fatalf("the legacy directory is reusable %s", label)
		}
	}
	// Once a project owns the legacy name as its current directory, that
	// directory is its own: the non-canonical project no longer reads it.
	projectIDs = []string{projectID, legacyDir}
	notReadable("with " + legacyDir + " owned by another project")
	// Two non-canonical projects share the legacy name: neither reads it,
	// since the saved states could belong to either.
	if browserStorageStateProjectDir("team_alpha") == browserStorageStateProjectDir(projectID) || legacyStorageStateDirName("team_alpha") != legacyDir {
		t.Fatal("fixture: team_alpha must share only the legacy directory name")
	}
	projectIDs = []string{projectID, "team_alpha"}
	notReadable("when team_alpha maps to the same legacy name")
	// A listing error, or no lookup at all, keeps the directory unread.
	projectIDs, listErr = []string{projectID}, errors.New("store down")
	notReadable("when projects cannot be listed")
	listErr = nil
	svc.ListProjectIDs = nil
	notReadable("without a project lookup")
}
