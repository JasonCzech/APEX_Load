package api

import (
	"bytes"
	"encoding/json"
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

// scenarioDeletedStore is a real store whose writes that name a scenario
// fail as if the scenario was deleted while they waited.
type scenarioDeletedStore struct {
	*storage.SQLiteStore
}

func scenarioDeletedErr() error {
	return fmt.Errorf("%w: legacy-raced", storage.ErrScenarioDeletedConcurrently)
}

func (scenarioDeletedStore) CreateScenarioDraft(*storage.ScenarioDraft) error {
	return scenarioDeletedErr()
}
func (scenarioDeletedStore) UpdateScenarioDraftIfRevision(*storage.ScenarioDraft, int64) (bool, error) {
	return false, scenarioDeletedErr()
}
func (scenarioDeletedStore) SaveCapacityReservation(*storage.CapacityReservation) error {
	return scenarioDeletedErr()
}
func (scenarioDeletedStore) UpdateCapacityReservationDetails(*storage.CapacityReservation, bool) error {
	return scenarioDeletedErr()
}
func (scenarioDeletedStore) SaveExternalResultImport(*storage.ExternalResultImport) error {
	return scenarioDeletedErr()
}
func (scenarioDeletedStore) SaveExecutionPlan(*storage.ExecutionPlan) error {
	return scenarioDeletedErr()
}
func (scenarioDeletedStore) CreateExecutionPlanIfAbsent(*storage.ExecutionPlan) (bool, error) {
	return false, scenarioDeletedErr()
}
func (scenarioDeletedStore) CreateExecutionPlanIfAbsentAndLeaseTermHeld(*storage.ExecutionPlan, string, string, uint64) (bool, error) {
	return false, scenarioDeletedErr()
}
func (scenarioDeletedStore) CompareAndSwapExecutionPlan(*storage.ExecutionPlan, int64) (bool, error) {
	return false, scenarioDeletedErr()
}
func (scenarioDeletedStore) CompareAndSwapExecutionPlanIfLeaseTermHeld(*storage.ExecutionPlan, int64, string, string, uint64) (bool, error) {
	return false, scenarioDeletedErr()
}
func (scenarioDeletedStore) CreateScenarioScheduleIfAbsent(*storage.ScenarioSchedule) (bool, error) {
	return false, scenarioDeletedErr()
}
func (scenarioDeletedStore) CreateScenarioScheduleIfAbsentAndLeaseTermHeld(*storage.ScenarioSchedule, string, string, uint64) (bool, error) {
	return false, scenarioDeletedErr()
}
func (scenarioDeletedStore) UpdateScenarioScheduleIfRevision(*storage.ScenarioSchedule, int) (bool, error) {
	return false, scenarioDeletedErr()
}
func (scenarioDeletedStore) UpdateScenarioScheduleIfRevisionAndLeaseTermHeld(*storage.ScenarioSchedule, int, string, string, uint64) (bool, error) {
	return false, scenarioDeletedErr()
}
func (scenarioDeletedStore) SaveScenarioScheduleWithApproval(*storage.ScenarioSchedule, *storage.ScenarioScheduleApproval, int) (bool, error) {
	return false, scenarioDeletedErr()
}

// Drafts, execution plans, timeslots, external result imports and scenario
// schedules answer a create or update whose scenario was deleted while it
// waited with 409 and the body code scenario_deleted.
func TestScenarioDeletedWhileSavingIsA409FromEveryHandler(t *testing.T) {
	real, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = real.Close() })
	now := time.Now().UTC()
	if err := real.SaveProject(&storage.Project{ID: "proj-a", Name: "A", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := real.SaveApplication(&storage.Application{ID: "app-a", ProjectID: "proj-a", Name: "A", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := real.SaveRelease(&storage.Release{ID: "rel-a", ApplicationID: "app-a", ProjectID: "proj-a", Name: "A", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	// Rows the updates find: a draft, a plan, a timeslot, a scenario and
	// its schedule.
	draft := &storage.ScenarioDraft{ID: "draft-a", ProjectID: "proj-a", Name: "d", Document: `{"version":3}`}
	if err := real.CreateScenarioDraft(draft); err != nil {
		t.Fatal(err)
	}
	if _, err := real.CreateExecutionPlanIfAbsent(&storage.ExecutionPlan{ID: "plan-a", ProjectID: "proj-a", Name: "p"}); err != nil {
		t.Fatal(err)
	}
	start := now.Add(time.Hour).Truncate(time.Second)
	if err := real.SaveCapacityReservation(&storage.CapacityReservation{ID: "slot-a", ProjectID: "proj-a", StartAt: start, EndAt: start.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := real.SaveScript(&dsl.Script{ID: "script-a", ProjectID: "proj-a", Name: "s", Protocol: "http", Version: "1.0.0",
		Actions: []dsl.Action{{Name: "step", Type: "request", Target: "/"}}}); err != nil {
		t.Fatal(err)
	}
	if err := real.SaveScenario(&storage.Scenario{ID: "scenario-a", Name: "Scenario A", Duration: "2m", CreatedAt: now},
		[]storage.ScenarioScript{{ScriptID: "script-a", VUsers: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := real.SaveScenarioSchedule(&storage.ScenarioSchedule{ID: "schedule-a", ScenarioID: "scenario-a", ProjectID: "proj-a",
		Name: "s", CronExpr: "0 9 * * *", Enabled: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: scenarioDeletedStore{real}, MaxConcurrent: 2, Addr: ":8080"})
	for name, request := range map[string]struct {
		method, path string
		body         any
	}{
		"draft create":           {http.MethodPost, "/api/v1/projects/proj-a/scenario-drafts", map[string]any{"name": "d", "document": map[string]any{"version": 3}}},
		"draft update":           {http.MethodPut, "/api/v1/projects/proj-a/scenario-drafts/draft-a", map[string]any{"name": "d2", "document": map[string]any{"version": 3}, "revision": 1}},
		"execution plan create":  {http.MethodPost, "/api/v1/execution-plans", map[string]any{"project_id": "proj-a", "name": "p", "entries": []map[string]any{{"order": 0, "scenario_id": "scn-1"}}}},
		"execution plan update":  {http.MethodPut, "/api/v1/execution-plans/plan-a", map[string]any{"name": "p2", "revision": 1, "entries": []map[string]any{{"order": 0, "scenario_id": "scn-1"}}}},
		"timeslot create":        {http.MethodPost, "/api/v1/capacity/timeslots", map[string]any{"project_id": "proj-a", "start_at": start, "end_at": start.Add(time.Hour), "timezone": "UTC"}},
		"timeslot update":        {http.MethodPut, "/api/v1/capacity/timeslots/slot-a", map[string]any{"start_at": start, "end_at": start.Add(2 * time.Hour)}},
		"external result import": {http.MethodPost, "/api/v1/results/import", map[string]any{"provider": "k6", "name": "i", "project_id": "proj-a", "release_id": "rel-a", "result": map[string]any{"metrics": map[string]any{"http_reqs": map[string]any{"count": 1}}}}},
		"schedule create":        {http.MethodPost, "/api/v1/scenarios/scenario-a/schedules", map[string]any{"name": "Nightly", "cron_expr": "*/10 * * * *"}},
		"schedule update":        {http.MethodPut, "/api/v1/scenarios/scenario-a/schedules/schedule-a", map[string]any{"name": "Renamed", "cron_expr": "*/15 * * * *", "expected_revision": 1}},
	} {
		t.Run(name, func(t *testing.T) {
			raw, _ := json.Marshal(request.body)
			req := httptest.NewRequest(request.method, request.path, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			server.mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), scenarioDeletedWhileSaving) || !strings.Contains(rec.Body.String(), `"code":"scenario_deleted"`) {
				t.Fatalf("%s %s = %d %s, want 409", request.method, request.path, rec.Code, rec.Body.String())
			}
		})
	}
}
