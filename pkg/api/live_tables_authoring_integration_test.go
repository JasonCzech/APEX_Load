package api

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func TestLiveTableLoadModelValidationKeepsSnapshotChecksSeparate(t *testing.T) {
	server, scriptID, snapshotID := seedDataPoolContractServer(t)
	now := time.Now().UTC()
	if err := server.store.SaveDataPool(&storage.SharedDataPool{ID: "empty-live-seed", Name: "Empty seed", ProjectID: storage.DefaultProjectID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		binding storage.ScenarioDataPoolBinding
	}{
		{"empty", storage.ScenarioDataPoolBinding{Alias: "work", AccessMode: "live", SelectionStrategy: "lease", LiveOptions: &storage.LiveTableOptions{SeedPolicy: "empty", Columns: []string{"id"}}}},
		{"original", storage.ScenarioDataPoolBinding{Alias: "work", AccessMode: "live", LiveOptions: &storage.LiveTableOptions{SeedPolicy: "original_seed", SeedRunID: "prior-run"}}},
		{"original with stale pool witness", storage.ScenarioDataPoolBinding{PoolID: "removed-pool", Alias: "work", AccessMode: "live", LiveOptions: &storage.LiveTableOptions{SeedPolicy: "original_seed", SeedRunID: "prior-run"}}},
		{"current empty pool", storage.ScenarioDataPoolBinding{PoolID: "empty-live-seed", Alias: "work", AccessMode: "live", SelectionStrategy: "pop", LiveOptions: &storage.LiveTableOptions{Columns: []string{"id"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report, err := server.runner.ValidateScenarioLoadModel(CreateScenarioRequest{
				Name: "Live and snapshot", Duration: "1m", Groups: []CreateGroupEntry{{ScriptID: scriptID, VUsers: 3}},
				DataPools: []storage.ScenarioDataPoolBinding{tc.binding, {PoolID: snapshotID, Alias: "customers", SelectionStrategy: "unique"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			liveReady, snapshotBlocked := false, false
			for _, item := range report.Items {
				if item.Dimension != "data_pool_rows" {
					continue
				}
				if item.Group == "work" {
					if item.Status != "ready" || item.RequiredRows != 0 || item.AvailableRows != 0 {
						t.Fatalf("live binding received snapshot row-demand findings: %+v", item)
					}
					liveReady = true
				}
				if item.Status == "blocked" && strings.Contains(item.Summary, "unique") && item.RequiredRows == 3 && item.AvailableRows == 1 {
					snapshotBlocked = true
				}
			}
			if !liveReady || !snapshotBlocked {
				t.Fatalf("missing live readiness or existing snapshot underfill: %+v", report.Items)
			}
		})
	}
	// An empty reusable snapshot remains invalid; only explicit live bindings
	// can receive rows from producers after a run starts.
	_, items, _ := validateLoadModelDataPoolBindings(newDataPoolLinkResolver(server.store, storage.DefaultProjectID), []storage.ScenarioDataPoolBinding{{PoolID: "empty-live-seed", Alias: "static", AccessMode: "read_only"}})
	if len(items) != 1 || items[0].Status != "blocked" || !strings.Contains(items[0].Summary, "no rows") {
		t.Fatalf("empty snapshot lost its existing validation: %+v", items)
	}
}

func TestLiveTableExecutionPlanOverridesValidateAndConvertWithoutSeedPool(t *testing.T) {
	server, store, _, scenario := newScenarioPolicyAvailabilityFixture(t)
	service := newTestRunnerExecutionPlanService(server.runner, store)
	for _, policy := range []string{"empty", "original_seed"} {
		t.Run(policy, func(t *testing.T) {
			options := &storage.LiveTableOptions{SeedPolicy: policy, Columns: []string{"id"}}
			if policy == "original_seed" {
				options.SeedRunID = "prior-run"
			}
			plan := &storage.ExecutionPlan{Name: "Live plan", ProjectID: storage.DefaultProjectID, Entries: []storage.ExecutionPlanEntry{{ScenarioID: scenario.ID, DataPools: []storage.ScenarioDataPoolBinding{{Alias: "work", AccessMode: "live", LiveOptions: options}}}}}
			if status, message := service.Validate(plan); status != 0 {
				t.Fatalf("valid live override rejected: %d %s", status, message)
			}
			req, err := buildPlanEntryCreateRequest(plan.Name, plan.ProjectID, nil, plan.Entries[0])
			if err != nil || len(req.DataPools) != 1 || req.DataPools[0].AccessMode != "live" || req.DataPools[0].LiveOptions.SeedPolicy != policy || req.DataPools[0].SelectionStrategy != "manual" {
				t.Fatalf("live override changed during plan conversion: %+v, %v", req.DataPools, err)
			}
		})
	}
	for _, mode := range []string{"read_only", "live"} {
		plan := &storage.ExecutionPlan{Name: "Missing seed", ProjectID: storage.DefaultProjectID, Entries: []storage.ExecutionPlanEntry{{ScenarioID: scenario.ID, DataPools: []storage.ScenarioDataPoolBinding{{PoolID: "missing", Alias: "work", AccessMode: mode}}}}}
		if status, _ := service.Validate(plan); status != http.StatusBadRequest {
			t.Fatalf("%s current pool dependency was not checked: %d", mode, status)
		}
	}
}

func TestLiveTableScenarioAuthoringProjectionIncludesOptionOnlyChanges(t *testing.T) {
	server, store, _, scenario := newScenarioPolicyAvailabilityFixture(t)
	binding := storage.ScenarioDataPoolBinding{Alias: "work", AccessMode: "live", LiveOptions: &storage.LiveTableOptions{SeedPolicy: "empty", Columns: []string{"id"}}}
	save := func() {
		t.Helper()
		response := authoringAPIRequest(t, server, http.MethodPut, "/api/v1/scenarios/"+scenario.ID+"/data-pools", map[string]any{"data_pools": []storage.ScenarioDataPoolBinding{binding}}, "")
		if response.Code != http.StatusOK {
			t.Fatalf("save live binding: %d %s", response.Code, response.Body.String())
		}
	}
	save()
	first, firstTag, _ := requireScenarioAuthoringView(t, server, scenario.ID)
	if len(first.Scenario.DataPools) != 1 || first.Scenario.DataPools[0].LiveOptions == nil || first.Scenario.DataPools[0].LiveOptions.SeedPolicy != "empty" {
		t.Fatalf("canonical authoring view omitted live options: %+v", first.Scenario.DataPools)
	}
	binding.ID = first.Scenario.DataPools[0].ID
	binding.LiveOptions.EndMode, binding.LiveOptions.OutputPoolName = "save_as_new", "Retained work"
	save()
	next, nextTag, _ := requireScenarioAuthoringView(t, server, scenario.ID)
	if firstTag == nextTag || reflect.DeepEqual(first.Scenario, next.Scenario) || next.Scenario.DataPools[0].LiveOptions.EndMode != "save_as_new" {
		t.Fatal("option-only change must alter both canonical document and revision")
	}
	snapshot, err := store.GetScenarioAuthoringSnapshot(scenario.ID)
	if err != nil {
		t.Fatal(err)
	}
	projection, err := buildScenarioAuthoringProjection(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	projection.Scenario.DataPools[0].LiveOptions.Columns[0] = "mutated"
	if snapshot.DataPools[0].LiveOptions.Columns[0] != "id" {
		t.Fatal("authoring projection aliases the durable live options")
	}
}

func TestForEachLiveBindingRejectedAndReadOnlyAllowed(t *testing.T) {
	server, store, _, _ := newScenarioPolicyAvailabilityFixture(t)
	now := time.Now().UTC()
	ctx := context.Background()

	if err := store.SaveDataPool(&storage.SharedDataPool{
		ID:        "pool-foreach",
		Name:      "ForEach Users",
		ProjectID: storage.DefaultProjectID,
		Columns:   []string{"id", "name"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDataPool: %v", err)
	}
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{
		ID:        "row-foreach-1",
		PoolID:    "pool-foreach",
		Data:      map[string]string{"id": "1", "name": "Alice"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDataPoolRow: %v", err)
	}

	held, lease, err := store.TryAcquireSchedulerLeaseTerm("live-execution", "owner-foreach", now, time.Minute)
	if err != nil || !held {
		t.Fatalf("TryAcquireSchedulerLeaseTerm: held=%v err=%v", held, err)
	}
	tableDef, err := store.CreateProjectLiveTable(ctx, storage.ProjectLiveTableCreate{
		Definition: storage.ProjectLiveTableDefinition{
			ID:                "pt-foreach-users",
			ProjectID:         storage.DefaultProjectID,
			Name:              "ForEach Project Users",
			CurrentInstanceID: "inst-foreach-1",
			RetentionDays:     7,
			Config: storage.ProjectLiveTableConfig{
				Profile:     "native_queue",
				Columns:     []string{"id", "name"},
				MaxReceipts: 100,
			},
		},
		Instance: storage.ProjectLiveTableInstance{
			ID:         "inst-foreach-1",
			TableID:    "pt-foreach-users",
			ProjectID:  storage.DefaultProjectID,
			SeedDigest: "seed",
		},
		Checkpoint: []byte(`{}`),
	}, storage.LiveTableExecutionTerm{LeaseName: lease.Name, OwnerID: lease.OwnerID, Generation: lease.Generation})
	if err != nil {
		t.Fatalf("CreateProjectLiveTable: %v", err)
	}

	script := &dsl.Script{
		ID:        "script-foreach-guard",
		Name:      "ForEach Flow",
		Protocol:  "http",
		Version:   "1.0.0",
		ProjectID: storage.DefaultProjectID,
		DataSources: []dsl.DataSource{{
			Name:           "users",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "id,name\n0,Seed\n",
		}},
		Actions: []dsl.Action{{
			Name: "Loop",
			Type: "control_loop",
			Control: &dsl.ControlFlow{
				ForEach: &dsl.ForEachLoop{Source: "users", Var: "u"},
				Steps: []dsl.Action{{
					Name:   "Hit",
					Type:   "GET",
					Target: "https://example.test/{{var.u.id}}",
				}},
			},
		}},
	}
	server.runner.StoreScript(script)

	readOnlyBinding := []storage.ScenarioDataPoolBinding{{
		PoolID:            "pool-foreach",
		Alias:             "users",
		AccessMode:        "read_only",
		SelectionStrategy: "sequential",
	}}
	savedScenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:      "ForEach ReadOnly Scenario",
		ProjectID: storage.DefaultProjectID,
		Duration:  "1m",
		Groups:    []CreateGroupEntry{{Name: "Buyers", ScriptID: script.ID, VUsers: 1}},
		DataPools: readOnlyBinding,
	})
	if err != nil {
		t.Fatalf("StoreScenario(read_only) unexpected error: %v", err)
	}
	readOnlyReport, err := server.runner.ValidateScenarioLoadModel(CreateScenarioRequest{
		Name:      "ForEach ReadOnly Report",
		ProjectID: storage.DefaultProjectID,
		Duration:  "1m",
		Groups:    []CreateGroupEntry{{Name: "Buyers", ScriptID: script.ID, VUsers: 1}},
		DataPools: readOnlyBinding,
	})
	if err != nil {
		t.Fatalf("ValidateScenarioLoadModel(read_only) error: %v", err)
	}
	for _, item := range readOnlyReport.Items {
		if item.Dimension == "data_source_fit" && item.Status == "blocked" {
			t.Fatalf("unexpected blocked data_source_fit for read_only binding: %+v", item)
		}
	}
	readOnlyEff, err := server.runner.EvaluateEffectiveInputs(EffectiveInputsRequest{
		ProjectID: storage.DefaultProjectID,
		Groups:    []EffectiveInputsGroupRequest{{Name: "Buyers", ScriptID: script.ID}},
		DataPools: readOnlyBinding,
	}, store)
	if err != nil {
		t.Fatalf("EvaluateEffectiveInputs(read_only) error: %v", err)
	}
	for _, issue := range readOnlyEff.Issues {
		if issue.Code == effectiveInputsIssueLiveForEach {
			t.Fatalf("unexpected live_binding_for_each issue on read_only binding: %+v", issue)
		}
	}
	if _, err := server.runner.CreateTest(CreateTestRequest{
		Name:      "ForEach ReadOnly Run",
		ProjectID: storage.DefaultProjectID,
		Duration:  "1m",
		Groups:    []CreateGroupEntry{{Name: "Buyers", ScriptID: script.ID, VUsers: 1}},
		DataPools: readOnlyBinding,
	}); err != nil {
		t.Fatalf("CreateTest(read_only) unexpected error: %v", err)
	}

	for _, tc := range []struct {
		name    string
		binding storage.ScenarioDataPoolBinding
	}{
		{
			name: "run_scoped_live",
			binding: storage.ScenarioDataPoolBinding{
				Alias:       "users",
				AccessMode:  "live",
				LiveOptions: &storage.LiveTableOptions{SeedPolicy: "empty", Columns: []string{"id", "name"}},
			},
		},
		{
			name: "project_scoped_live",
			binding: storage.ScenarioDataPoolBinding{
				Alias:          "users",
				Scope:          "project",
				AccessMode:     "live",
				ProjectTableID: tableDef.ID,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bindings := []storage.ScenarioDataPoolBinding{tc.binding}
			if _, err := server.runner.StoreScenario(CreateScenarioRequest{
				Name:      "ForEach Live Reject " + tc.name,
				ProjectID: storage.DefaultProjectID,
				Duration:  "1m",
				Groups:    []CreateGroupEntry{{Name: "Buyers", ScriptID: script.ID, VUsers: 1}},
				DataPools: bindings,
			}); err == nil || !strings.Contains(err.Error(), "for_each") {
				t.Fatalf("StoreScenario(%s) err = %v, want for_each rejection", tc.name, err)
			}

			putResp := authoringAPIRequest(t, server, http.MethodPut, "/api/v1/scenarios/"+savedScenario.ID+"/data-pools", map[string]any{"data_pools": bindings}, "")
			if putResp.Code != http.StatusBadRequest || !strings.Contains(putResp.Body.String(), "for_each") {
				t.Fatalf("PUT data-pools(%s) = %d %s, want 400 citing for_each", tc.name, putResp.Code, putResp.Body.String())
			}

			report, err := server.runner.ValidateScenarioLoadModel(CreateScenarioRequest{
				Name:      "ForEach LoadModel " + tc.name,
				ProjectID: storage.DefaultProjectID,
				Duration:  "1m",
				Groups:    []CreateGroupEntry{{Name: "Buyers", ScriptID: script.ID, VUsers: 1}},
				DataPools: bindings,
			})
			if err != nil {
				t.Fatalf("ValidateScenarioLoadModel(%s) err = %v", tc.name, err)
			}
			var foundBlocked bool
			for _, item := range report.Items {
				if item.Dimension == "data_source_fit" && item.Status == "blocked" && strings.Contains(item.Summary, "for_each") {
					foundBlocked = true
				}
			}
			if !foundBlocked {
				t.Fatalf("ValidateScenarioLoadModel(%s) items = %+v, want blocked item citing for_each", tc.name, report.Items)
			}

			eff, err := server.runner.EvaluateEffectiveInputs(EffectiveInputsRequest{
				ProjectID: storage.DefaultProjectID,
				Groups:    []EffectiveInputsGroupRequest{{Name: "Buyers", ScriptID: script.ID}},
				DataPools: bindings,
			}, store)
			if err != nil {
				t.Fatalf("EvaluateEffectiveInputs(%s) err = %v", tc.name, err)
			}
			var foundIssue bool
			for _, issue := range eff.Issues {
				if issue.Severity == effectiveInputsSeverityError && issue.Code == effectiveInputsIssueLiveForEach && issue.Alias == "users" {
					foundIssue = true
				}
			}
			if !foundIssue {
				t.Fatalf("EvaluateEffectiveInputs(%s) issues = %+v, want %s error", tc.name, eff.Issues, effectiveInputsIssueLiveForEach)
			}

			if _, err := server.runner.CreateTest(CreateTestRequest{
				Name:      "ForEach Run Reject " + tc.name,
				ProjectID: storage.DefaultProjectID,
				Duration:  "1m",
				Groups:    []CreateGroupEntry{{Name: "Buyers", ScriptID: script.ID, VUsers: 1}},
				DataPools: bindings,
			}); err == nil || !strings.Contains(err.Error(), "for_each") {
				t.Fatalf("CreateTest(%s) err = %v, want for_each rejection", tc.name, err)
			}
		})
	}
}
