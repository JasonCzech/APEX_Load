package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestHandleValidateScenarioLoadModelReturnsCapacityAndDataPoolFindings(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore returned error: %v", err)
	}
	defer store.Close()

	now := time.Now()
	if err := store.SaveDataPool(&storage.SharedDataPool{ID: "pool-customers", Name: "Customers", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveDataPool returned error: %v", err)
	}
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{ID: "row-1", PoolID: "pool-customers", Data: map[string]string{"email": "one@example.test"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveDataPoolRow returned error: %v", err)
	}

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	server.runner.StoreScript(&dsl.Script{
		ID:       "script-browser-validate",
		Name:     "Browser Checkout",
		Protocol: "browser",
		Version:  "1.0.0",
		Config: dsl.ScriptConfig{
			Browser: dsl.BrowserConfig{DeviceProfile: "iphone_15_pro"},
		},
		Parameters: []dsl.Parameter{{
			Name:         "email",
			DataSource:   "customers",
			Column:       "email",
			Selection:    "unique",
			OnExhaustion: "error",
		}},
		Actions: []dsl.Action{{Name: "Open", Type: "browser_navigate", Target: "https://example.test"}},
	})
	settings := server.runner.GetSystemSettings()
	settings.CapacityPlanning.Availability.ConfiguredAvailableGenerators = 1
	if _, err := server.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings returned error: %v", err)
	}

	targetTPS := 12.5
	body, _ := json.Marshal(CreateScenarioRequest{
		Name:         "Browser Validation",
		Duration:     "10m",
		ScenarioMode: "goal_oriented",
		GoalConfig:   &GoalConfig{TargetAverageTPS: &targetTPS},
		Groups: []CreateGroupEntry{{
			Name:     "browser canary",
			ScriptID: "script-browser-validate",
			Stages: []storage.LoadStage{
				{Type: "ramp_up", Duration: "1m", TargetVUsers: 30, TargetTPS: &targetTPS},
				{Type: "hold", Duration: "5m", TargetVUsers: 30, TargetTPS: &targetTPS},
			},
		}},
		DataPools: []storage.ScenarioDataPoolBinding{{
			PoolID:            "pool-customers",
			Alias:             "customers",
			AccessMode:        "read_only",
			SelectionStrategy: "unique",
		}},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scenarios/validate-load-model", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()

	server.mux.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%s", resp.Code, http.StatusOK, resp.Body.String())
	}
	var report LoadModelValidationReport
	if err := json.Unmarshal(resp.Body.Bytes(), &report); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if report.Status != "blocked" {
		t.Fatalf("status = %q, want blocked report=%#v", report.Status, report)
	}
	if report.TotalVUsers != 30 {
		t.Fatalf("total vusers = %d, want 30", report.TotalVUsers)
	}
	if report.PeakTargetTPS != 12.5 {
		t.Fatalf("peak target tps = %v, want 12.5", report.PeakTargetTPS)
	}
	if report.CapacityAdvisory == nil || !report.CapacityAdvisory.RequiresOverride {
		t.Fatalf("expected capacity advisory requiring override, got %#v", report.CapacityAdvisory)
	}
	assertLoadModelValidationItem(t, report.Items, "browser_canary", "blocked")
	assertLoadModelValidationItem(t, report.Items, "capacity", "blocked")
	assertLoadModelValidationItem(t, report.Items, "data_pool_rows", "ready")
	assertLoadModelValidationItem(t, report.Items, "data_source_fit", "blocked")
	assertLoadModelValidationItem(t, report.Items, "modeled_demand", "ready")
}

func TestVUserDrivenStagesRejectUnsupportedTargetTPS(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.StoreScript(&dsl.Script{
		ID:       "script-stage-target-tps",
		Name:     "Stage target TPS",
		Protocol: "http",
		Version:  "1.0.0",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions:  []dsl.Action{{Name: "step", Type: "request", Target: "/"}},
	})
	targetTPS := 10.0
	for _, targetVUsers := range []int{0, 5} {
		_, err := runner.CreateTest(CreateTestRequest{
			Name:     "Unsupported staged TPS",
			Duration: "1m",
			Groups: []CreateGroupEntry{{
				ScriptID: "script-stage-target-tps",
				Stages: []storage.LoadStage{{
					Type:         "hold",
					Duration:     "30s",
					TargetVUsers: targetVUsers,
					TargetTPS:    &targetTPS,
				}},
			}},
		})
		if err == nil || !strings.Contains(err.Error(), "target_tps is not supported for vuser-driven stages") {
			t.Fatalf("target_vusers=%d err=%v, want unsupported target_tps error", targetVUsers, err)
		}
	}
}

func TestVUserDrivenStageTargetTPSFollowsEffectiveWorkloadModel(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	openScript := &dsl.Script{
		ID:       "script-open-stage-tps",
		Name:     "Open stage TPS",
		Protocol: "http",
		Version:  "1.0.0",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions:  []dsl.Action{{Name: "step", Type: "request", Target: "/"}},
	}
	openScript.Config.RunLogic.WorkloadModel = "open"
	openScript.Config.Pacing.Type = "tps"
	openScript.Config.Pacing.TPS = 5
	runner.StoreScript(openScript)
	targetTPS := 10.0
	stages := []storage.LoadStage{{Type: "hold", Duration: "30s", TargetTPS: &targetTPS}}
	closedOverride := func() *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{
			OverrideFields: []string{"run_logic.workload_model"},
			RunLogic:       &dsl.RunLogicConfig{WorkloadModel: "closed"},
		}
	}

	for name, req := range map[string]CreateTestRequest{
		"group override closes an open script": {
			Name: "Closed by group override", Duration: "1m",
			Groups: []CreateGroupEntry{{ScriptID: openScript.ID, VUsers: 2, Stages: stages, RuntimeSettings: closedOverride()}},
		},
		"root override closes an open script": {
			Name: "Closed by root override", Duration: "1m", RuntimeSettings: closedOverride(),
			Groups: []CreateGroupEntry{{ScriptID: openScript.ID, VUsers: 2, Stages: stages}},
		},
	} {
		if _, err := runner.CreateTest(req); err == nil || !strings.Contains(err.Error(), "target_tps is not supported for vuser-driven stages") {
			t.Fatalf("%s: err=%v, want unsupported target_tps error", name, err)
		}
	}
	if got := effectiveGroupWorkloadModel(nil, &RuntimeSettingsOverride{OverrideFields: []string{"run_logic.workload_model"}, RunLogic: &dsl.RunLogicConfig{WorkloadModel: "open"}}, closedOverride()); got != "closed" {
		t.Fatalf("group closed over root open = %q, want closed", got)
	}
	closedScript := &dsl.Script{Config: dsl.ScriptConfig{}}
	if got := effectiveGroupWorkloadModel(closedScript, nil, &RuntimeSettingsOverride{OverrideFields: []string{"run_logic.workload_model"}, RunLogic: &dsl.RunLogicConfig{WorkloadModel: "open"}}); got != "open" {
		t.Fatalf("group open over closed script = %q, want open", got)
	}
}

func TestCreateTestRequestFromScenarioPreservesStages(t *testing.T) {
	stage := storage.LoadStage{Type: "ramp_up", Duration: "30s", TargetVUsers: 20}
	req := createTestRequestFromScenario(CreateTestRequest{}, &StoredScenario{
		Name:     "Staged",
		Duration: "5m",
		Scripts: []ScenarioScriptRef{{
			Name:     "buyers",
			ScriptID: "script-staged",
			VUsers:   20,
			Stages:   []storage.LoadStage{stage},
		}},
	})
	if len(req.Groups) != 1 || len(req.Groups[0].Stages) != 1 {
		t.Fatalf("groups = %#v, want scenario stages preserved", req.Groups)
	}
	if req.Groups[0].Stages[0].Duration != "30s" {
		t.Fatalf("stage duration = %q, want 30s", req.Groups[0].Stages[0].Duration)
	}
}

func TestValidateScenarioLoadModelReportsRendezvousReadiness(t *testing.T) {
	server := NewServer(ServerConfig{MaxConcurrent: 2, Addr: ":8080"})
	server.runner.StoreScript(&dsl.Script{
		ID:       "script-rendezvous-validate",
		Name:     "Rendezvous Checkout",
		Protocol: "http",
		Version:  "1.0.0",
		Actions: []dsl.Action{
			{Name: "Sync buyers", Type: "rendezvous", Params: map[string]any{"count": 5, "timeout_ms": 1000}},
			{Name: "Checkout", Type: "request", Target: "/checkout"},
		},
	})

	report, err := server.runner.ValidateScenarioLoadModel(CreateScenarioRequest{
		Name:     "Rendezvous Spike",
		Duration: "2m",
		Groups: []CreateGroupEntry{{
			Name:     "buyers",
			ScriptID: "script-rendezvous-validate",
			VUsers:   5,
		}},
	})
	if err != nil {
		t.Fatalf("ValidateScenarioLoadModel returned error: %v", err)
	}
	assertLoadModelValidationItem(t, report.Items, "rendezvous", "ready")
}

func TestValidateScenarioLoadModelFlagsOpenOnlySettingsOnClosedWorkload(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	script := &dsl.Script{
		ID:       "script-closed-arrival",
		Name:     "Closed arrival",
		Protocol: "http",
		Version:  "1.0.0",
		Config:   dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions:  []dsl.Action{{Name: "step", Type: "GET", Target: "/"}},
	}
	script.Config.Pacing.Type = "tps"
	script.Config.Pacing.TPS = 10
	runner.StoreScript(script)

	report, err := runner.ValidateScenarioLoadModel(CreateScenarioRequest{
		Name:     "Closed with arrival leftovers",
		Duration: "5m",
		Groups: []CreateGroupEntry{{
			Name:     "buyers",
			ScriptID: script.ID,
			VUsers:   2,
			RuntimeSettings: &RuntimeSettingsOverride{
				OverrideFields: []string{"pacing.arrival_process", "run_logic.max_in_flight"},
				Pacing:         &dsl.PacingConfig{Type: "tps", TPS: 10, ArrivalProcess: "poisson"},
				RunLogic:       &dsl.RunLogicConfig{MaxInFlight: 5},
			},
		}},
	})
	if err != nil {
		t.Fatalf("ValidateScenarioLoadModel: %v", err)
	}
	assertLoadModelValidationItem(t, report.Items, "workload_settings", "needs_review")
	for _, item := range report.Items {
		if item.Dimension != "workload_settings" {
			continue
		}
		if item.Group != "buyers" || !strings.Contains(item.Summary, "config.pacing.arrival_process") || !strings.Contains(item.Summary, "config.run_logic.max_in_flight") {
			t.Fatalf("workload_settings item = %#v, want buyers naming the ignored fields", item)
		}
	}
	if report.Status == "blocked" {
		t.Fatalf("ignored open-workload settings must not block: %#v", report.Items)
	}
}

func assertLoadModelValidationItem(t *testing.T, items []LoadModelValidationItem, dimension string, status string) {
	t.Helper()
	for _, item := range items {
		if item.Dimension == dimension && item.Status == status {
			return
		}
	}
	t.Fatalf("items = %#v, want dimension %q with status %q", items, dimension, status)
}

func TestValidateScenarioLoadModelReportsReplacedSourceAndColumnGap(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC()
	if err := store.SaveDataPool(&storage.SharedDataPool{
		ID:        "pool-users",
		Name:      "Users",
		Columns:   []string{"id"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDataPool: %v", err)
	}
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{
		ID:        "row-1",
		PoolID:    "pool-users",
		Data:      map[string]string{"id": "1"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDataPoolRow: %v", err)
	}

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2, Addr: ":8080"})
	server.runner.StoreScript(&dsl.Script{
		ID:       "script-replace-col-gap",
		Name:     "Users Reader",
		Protocol: "http",
		Version:  "1.0.0",
		DataSources: []dsl.DataSource{{
			Name:           "users",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "email\nx@example.test\n",
		}},
		Actions: []dsl.Action{{Name: "Open", Type: "GET", Target: "/?e={{data.users.email}}"}},
	})

	req := CreateScenarioRequest{
		Name:     "Column gap validation",
		Duration: "1m",
		DataPools: []storage.ScenarioDataPoolBinding{{
			PoolID:            "pool-users",
			Alias:             "users",
			AccessMode:        "read_only",
			SelectionStrategy: "sequential",
		}},
		Groups: []CreateGroupEntry{{Name: "buyers", ScriptID: "script-replace-col-gap", VUsers: 1}},
	}
	report, err := server.runner.ValidateScenarioLoadModel(req)
	if err != nil {
		t.Fatalf("ValidateScenarioLoadModel: %v", err)
	}
	var foundBlocked bool
	for _, item := range report.Items {
		if item.Dimension == "data_source_fit" && item.Status == "blocked" && strings.Contains(item.Summary, `replaces script data source "users" but has no column "email"`) {
			foundBlocked = true
		}
		if strings.Contains(item.Summary, "duplicate data source") || strings.Contains(item.Summary, "duplicate name") {
			t.Fatalf("unexpected duplicate data source item: %#v", item)
		}
	}
	if !foundBlocked {
		t.Fatalf("report items = %#v, want blocked data_source_fit item for missing column", report.Items)
	}

	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{
		ID:        "row-2",
		PoolID:    "pool-users",
		Data:      map[string]string{"id": "2", "email": "b@example.test"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDataPoolRow second row: %v", err)
	}
	reportAfter, err := server.runner.ValidateScenarioLoadModel(req)
	if err != nil {
		t.Fatalf("ValidateScenarioLoadModel after adding column: %v", err)
	}
	for _, item := range reportAfter.Items {
		if item.Dimension == "data_source_fit" && item.Status == "blocked" {
			t.Fatalf("unexpected blocked data_source_fit item after adding column: %#v", item)
		}
		if strings.Contains(item.Summary, "duplicate data source") || strings.Contains(item.Summary, "duplicate name") {
			t.Fatalf("unexpected duplicate data source item after adding column: %#v", item)
		}
	}
}
