package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func storeTimeslotReferenceScenario(t *testing.T, server *Server, projectID string) *StoredScenario {
	t.Helper()
	if _, err := server.runner.StoreScriptDurable(&dsl.Script{
		ID: "script-slotref-" + projectID, Name: "Slot reference", ProjectID: projectID, Protocol: "http", Version: "1.0.0",
		Config:  dsl.ScriptConfig{BaseURL: "https://slotref.example.test"},
		Actions: []dsl.Action{{Name: "step", Type: "request", Target: "/"}},
	}); err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Slot reference " + projectID, Duration: "10m", ProjectID: projectID,
		Groups: []CreateGroupEntry{{Name: "g", ScriptID: "script-slotref-" + projectID, VUsers: 1}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	return scenario
}

// TestScenarioScheduleRefusesAnotherProjectsTimeslot: a schedule may name
// only its own project's reservation. Before the check, project A's schedule
// could hold project B's reservation, and the NO ACTION key then blocked B's
// reservation delete and B's project delete.
func TestScenarioScheduleRefusesAnotherProjectsTimeslot(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "slot-cross.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	saveReservationProjects(t, store, "proj-a", "proj-b")
	now := time.Now().UTC().Truncate(time.Second)
	scenario := &storage.Scenario{ID: "scenario-a", Name: "A", Duration: "1m", ProjectID: "proj-a", CreatedAt: now, UpdatedAt: now}
	if err := store.SaveScenario(scenario, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveCapacityReservation(&storage.CapacityReservation{ID: "slot-b", ProjectID: "proj-b", StartAt: now.Add(time.Hour), EndAt: now.Add(2 * time.Hour), ApprovalState: "pending"}); err != nil {
		t.Fatal(err)
	}
	runner := NewTestRunner(1, NewHub(), store)
	_, err = runner.CreateScenarioSchedule(scenario.ID, CreateScenarioScheduleRequest{Name: "nightly", CronExpr: "0 2 * * *", TimeslotID: "slot-b"})
	if !errors.Is(err, storage.ErrScheduleTimeslotInvalid) {
		t.Fatalf("schedule in proj-a naming proj-b's timeslot = %v, want ErrScheduleTimeslotInvalid", err)
	}
	if err := store.DeleteCapacityReservation("slot-b"); err != nil {
		t.Errorf("proj-b cannot delete its own reservation: %v", err)
	}
	if err := store.DeleteProject("proj-b"); err != nil {
		t.Errorf("DeleteProject(proj-b) = %v", err)
	}
}

// TestScenarioScheduleUnknownTimeslotAnswersNamed400: an unknown timeslot is
// a named validation error, never the driver's foreign-key text.
func TestScenarioScheduleUnknownTimeslotAnswersNamed400(t *testing.T) {
	server, _ := newTimeslotServer(t)
	scenario := storeTimeslotReferenceScenario(t, server, "proj-a")
	rec := timeslotRequest(t, server, http.MethodPost, "/api/v1/scenarios/"+scenario.ID+"/schedules", map[string]any{
		"name": "s", "cron_expr": "0 * * * *", "timeslot_id": "ts-does-not-exist",
	})
	body := rec.Body.String()
	if rec.Code != http.StatusBadRequest || !strings.Contains(body, "timeslot") || strings.Contains(body, "FOREIGN KEY") || strings.Contains(body, "constraint") {
		t.Fatalf("unknown timeslot = %d %s, want a named 400", rec.Code, body)
	}
}

// TestWriteErrorMapsReferenceConflictOnClientErrors: a foreign-key refusal
// passed on as a client error answers 409 with the sanitized sentinel; on an
// internal (5xx) path it stays a 500 with no driver text in the body.
func TestWriteErrorMapsReferenceConflictOnClientErrors(t *testing.T) {
	refusal := fmt.Sprintf("%s: constraint failed: FOREIGN KEY constraint failed (787)", storage.ErrReferenceConflict)
	for _, tc := range []struct {
		status, want int
	}{
		{http.StatusBadRequest, http.StatusConflict},
		{http.StatusUnprocessableEntity, http.StatusConflict},
		{http.StatusInternalServerError, http.StatusInternalServerError},
	} {
		rec := httptest.NewRecorder()
		writeError(rec, tc.status, refusal)
		body := rec.Body.String()
		if rec.Code != tc.want || strings.Contains(body, "FOREIGN KEY") {
			t.Errorf("writeError(%d) = %d %s, want %d without driver text", tc.status, rec.Code, body, tc.want)
		}
		if tc.want == http.StatusConflict && !strings.Contains(body, storage.ErrReferenceConflict.Error()) {
			t.Errorf("writeError(%d) body %s lacks the sentinel", tc.status, body)
		}
	}
}

// TestDeleteCapacityReservationNamesReferencingSchedulesAndPlans: deleting a
// reservation that a schedule and a plan still use answers 409 naming them.
func TestDeleteCapacityReservationNamesReferencingSchedulesAndPlans(t *testing.T) {
	server, store := newTimeslotServer(t)
	now := time.Now().UTC().Truncate(time.Second)
	if err := store.SaveCapacityReservation(&storage.CapacityReservation{ID: "ts-held", ProjectID: "proj-a", StartAt: now.Add(time.Hour), EndAt: now.Add(2 * time.Hour), ApprovalState: "pending"}); err != nil {
		t.Fatal(err)
	}
	scenario := storeTimeslotReferenceScenario(t, server, "proj-a")
	if _, err := server.runner.CreateScenarioSchedule(scenario.ID, CreateScenarioScheduleRequest{Name: "Nightly booking", CronExpr: "0 2 * * *", TimeslotID: "ts-held"}); err != nil {
		t.Fatalf("CreateScenarioSchedule: %v", err)
	}
	slot := "ts-held"
	if err := store.SaveExecutionPlan(&storage.ExecutionPlan{ID: "plan-held", ProjectID: "proj-a", Name: "Booked plan", RunMode: "sequential", TimeslotID: &slot, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	rec := timeslotRequest(t, server, http.MethodDelete, "/api/v1/capacity/timeslots/ts-held", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete referenced reservation = %d %s, want 409", rec.Code, rec.Body.String())
	}
	var body struct {
		Error      string                                 `json:"error"`
		References []storage.CapacityReservationReference `json:"references"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, reference := range body.References {
		kinds[reference.Kind] = reference.Name
	}
	if len(body.References) != 2 || kinds["scenario_schedule"] != "Nightly booking" || kinds["execution_plan"] != "Booked plan" ||
		!strings.Contains(body.Error, "Nightly booking") || !strings.Contains(body.Error, "Booked plan") {
		t.Fatalf("409 body = %+v, want the schedule and plan named", body)
	}
}
