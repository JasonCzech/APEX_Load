package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// saveReservationProjects creates the projects a test's reservations name
// (a reservation's project must exist).
func saveReservationProjects(t *testing.T, store interface {
	SaveProject(*storage.Project) error
}, ids ...string) {
	t.Helper()
	now := time.Now().UTC()
	for _, id := range ids {
		if id == "" || id == storage.DefaultProjectID {
			continue
		}
		if err := store.SaveProject(&storage.Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("SaveProject(%s): %v", id, err)
		}
	}
}

// projectDeletedStore is a real store whose reservation writes find the
// project gone, as when DeleteProject commits between the handler's load
// and the write.
type projectDeletedStore struct {
	*storage.SQLiteStore
}

func projectDeletedErr() error {
	return fmt.Errorf("%w: %q", storage.ErrCapacityReservationProjectNotFound, "proj-a")
}

func (projectDeletedStore) SaveCapacityReservation(*storage.CapacityReservation) error {
	return projectDeletedErr()
}
func (projectDeletedStore) UpdateCapacityReservationDetails(*storage.CapacityReservation, bool) error {
	return projectDeletedErr()
}

// An edit that loses to its project's delete is a missing timeslot (404);
// a create keeps 400, as its own project check gives.
func TestTimeslotWriteAfterItsProjectWasDeleted(t *testing.T) {
	real, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = real.Close() })
	now := time.Now().UTC()
	if err := real.SaveProject(&storage.Project{ID: "proj-a", Name: "A", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	start := now.Add(time.Hour).Truncate(time.Second)
	if err := real.SaveCapacityReservation(&storage.CapacityReservation{ID: "slot-a", ProjectID: "proj-a", StartAt: start, EndAt: start.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: projectDeletedStore{real}, MaxConcurrent: 2, Addr: ":8080"})
	for name, request := range map[string]struct {
		method, path string
		body         any
		want         int
	}{
		"update": {http.MethodPut, "/api/v1/capacity/timeslots/slot-a", map[string]any{"start_at": start, "end_at": start.Add(2 * time.Hour)}, http.StatusNotFound},
		"create": {http.MethodPost, "/api/v1/capacity/timeslots", map[string]any{"project_id": "proj-a", "start_at": start, "end_at": start.Add(time.Hour), "timezone": "UTC"}, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			raw, _ := json.Marshal(request.body)
			req := httptest.NewRequest(request.method, request.path, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			server.mux.ServeHTTP(rec, req)
			if rec.Code != request.want {
				t.Fatalf("%s %s = %d %s, want %d", request.method, request.path, rec.Code, rec.Body.String(), request.want)
			}
		})
	}
}
