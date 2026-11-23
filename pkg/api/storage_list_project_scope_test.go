package api

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// projectScopeRecordingStore records the project argument of the time-window
// list reads that admission and the run calendar make.
type projectScopeRecordingStore struct {
	*storage.SQLiteStore
	mu     sync.Mutex
	scopes map[string][]string
}

func (s *projectScopeRecordingStore) record(method, projectID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scopes[method] = append(s.scopes[method], projectID)
}

func (s *projectScopeRecordingStore) take() map[string][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.scopes
	s.scopes = map[string][]string{}
	return out
}

func (s *projectScopeRecordingStore) ListScenarioScheduleOccurrencesByTimeRange(projectID string, from, to time.Time) ([]*storage.ScenarioScheduleOccurrence, error) {
	s.record("scenario_occurrences", projectID)
	return s.SQLiteStore.ListScenarioScheduleOccurrencesByTimeRange(projectID, from, to)
}

func (s *projectScopeRecordingStore) ListExecutionPlanScheduleOccurrencesByTimeRange(projectID string, from, to time.Time) ([]*storage.ExecutionPlanScheduleOccurrence, error) {
	s.record("plan_occurrences", projectID)
	return s.SQLiteStore.ListExecutionPlanScheduleOccurrencesByTimeRange(projectID, from, to)
}

func (s *projectScopeRecordingStore) ListCapacityReservationsByTimeRange(projectID string, from, to time.Time) ([]*storage.CapacityReservation, error) {
	s.record("reservations", projectID)
	return s.SQLiteStore.ListCapacityReservationsByTimeRange(projectID, from, to)
}

func TestStorageListProjectScopeMapsAbsentFilterToAllProjects(t *testing.T) {
	for input, want := range map[string]string{"": storage.AllProjects, "  ": storage.AllProjects, "project-a": "project-a", storage.DefaultProjectID: storage.DefaultProjectID} {
		if got := storageListProjectScope(input); got != want {
			t.Fatalf("storageListProjectScope(%q) = %q, want %q", input, got, want)
		}
	}
}

// Launch-window evidence and the unfiltered run calendar read every project's
// occurrences and reservations. Before the explicit scope, the occurrence
// windows turned the empty id into the default project, so this evidence
// silently held only the default project's occurrences.
func TestLaunchEvidenceAndRunCalendarReadEveryProject(t *testing.T) {
	base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	store := &projectScopeRecordingStore{SQLiteStore: base, scopes: map[string][]string{}}
	runner := NewTestRunner(10, NewHub(), store)
	t.Cleanup(runner.beginShutdown)
	store.take()

	now := time.Now().UTC()
	evidence := runner.loadLaunchWindowEvidence(LaunchWindow{StartAt: now, EndAt: now.Add(time.Hour)})
	if evidence.occurrenceErr != nil || evidence.reservationErr != nil {
		t.Fatalf("launch evidence errors: occurrences %v, reservations %v", evidence.occurrenceErr, evidence.reservationErr)
	}
	assertRecordedScopes(t, store.take(), storage.AllProjects, "scenario_occurrences", "reservations")

	runner.runCalendarSnapshot("", now, now.Add(time.Hour))
	runner.buildRunCalendarCapacity(now, now.Add(time.Hour), "", "UTC")
	assertRecordedScopes(t, store.take(), storage.AllProjects, "scenario_occurrences", "plan_occurrences", "reservations")

	runner.runCalendarSnapshot("project-a", now, now.Add(time.Hour))
	runner.buildRunCalendarCapacity(now, now.Add(time.Hour), "project-a", "UTC")
	assertRecordedScopes(t, store.take(), "project-a", "scenario_occurrences", "plan_occurrences", "reservations")
}

func assertRecordedScopes(t *testing.T, got map[string][]string, want string, methods ...string) {
	t.Helper()
	for _, method := range methods {
		scopes := got[method]
		if len(scopes) == 0 {
			t.Fatalf("%s was not read; recorded %v", method, got)
		}
		for _, scope := range scopes {
			if scope != want {
				t.Fatalf("%s read project scope %q, want %q (all recorded: %v)", method, scope, want, got)
			}
		}
	}
}
