package api

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/scrub"
	"github.com/jasonczech/apexload/pkg/storage"
)

func hasEffectiveIssue(issues []EffectiveInputsIssue, code, severity string) (EffectiveInputsIssue, bool) {
	for _, issue := range issues {
		if issue.Code == code && (severity == "" || issue.Severity == severity) {
			return issue, true
		}
	}
	return EffectiveInputsIssue{}, false
}

func TestEvaluateEffectiveInputsLayeredOverridesAndAttribution(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	script := &dsl.Script{
		ID:       "script-layered",
		Name:     "Checkout",
		Protocol: "http",
		Version:  "1.0.0",
		Parameters: []dsl.Parameter{
			{
				Name:      "user",
				Type:      "list",
				Values:    []string{"base-a", "base-b"},
				Selection: "sequential",
				Update:    "each_iteration",
			},
			{
				Name:      "region",
				Type:      "list",
				Values:    []string{"us-east"},
				Selection: "sequential",
				Update:    "once",
			},
		},
		Actions: []dsl.Action{{
			Name:   "Get",
			Type:   "GET",
			Target: "https://example.test/api/{{param.user}}/{{param.region}}",
		}},
	}
	runner.StoreScript(script)

	scenario, err := runner.StoreScenario(CreateScenarioRequest{
		Name:     "Checkout Scenario",
		Duration: "1m",
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: "script-layered",
			VUsers:   2,
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"user": {
					Selection: patchStrPtr("random"),
					Values:    &[]string{"scn-1", "scn-2"},
				},
			},
		}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}

	resp, err := runner.EvaluateEffectiveInputs(EffectiveInputsRequest{
		ScenarioID: scenario.ID,
		PlanEntry: &EffectiveInputsLayer{
			ParameterOverrides: map[string]map[string]dsl.ParameterPatch{
				"Buyers": {
					"user": {
						Selection: patchStrPtr("unique"),
						Update:    patchStrPtr("each_occurrence"),
					},
				},
			},
		},
		Run: &EffectiveInputsLayer{
			ParameterOverrides: map[string]map[string]dsl.ParameterPatch{
				"Buyers": {
					"user": {
						Update: patchStrPtr("once"),
					},
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("EvaluateEffectiveInputs: %v", err)
	}
	if len(resp.Issues) != 0 {
		t.Fatalf("Issues = %+v, want none", resp.Issues)
	}
	if resp.Fingerprint == "" || !strings.HasPrefix(resp.Fingerprint, "sha256:") {
		t.Fatalf("Fingerprint = %q, want sha256:*", resp.Fingerprint)
	}
	if len(resp.Groups) != 1 {
		t.Fatalf("len(Groups) = %d, want 1", len(resp.Groups))
	}
	grp := resp.Groups[0]
	if grp.Name != "Buyers" || grp.ScriptID != "script-layered" || grp.Revision != "" {
		t.Fatalf("unexpected group metadata: %+v", grp)
	}
	if len(grp.Parameters) != 2 {
		t.Fatalf("len(Parameters) = %d, want 2", len(grp.Parameters))
	}
	userParam := grp.Parameters[0]
	if userParam.Script == nil || userParam.Script.Selection != "sequential" || !reflect.DeepEqual(userParam.Script.Values, []string{"base-a", "base-b"}) {
		t.Fatalf("userParam.Script = %+v, want baseline script values", userParam.Script)
	}
	if userParam.Effective.Selection != "unique" || userParam.Effective.Update != "once" || !reflect.DeepEqual(userParam.Effective.Values, []string{"scn-1", "scn-2"}) {
		t.Fatalf("userParam.Effective = %+v, unexpected merged fields", userParam.Effective)
	}
	wantFields := map[string]string{
		"values":    "scenario",
		"selection": "plan_entry",
		"update":    "run",
	}
	if !reflect.DeepEqual(userParam.OverriddenFields, wantFields) {
		t.Fatalf("OverriddenFields = %+v, want %+v", userParam.OverriddenFields, wantFields)
	}
	if len(grp.Parameters[1].OverriddenFields) != 0 {
		t.Fatalf("region parameter OverriddenFields = %+v, want nil/empty", grp.Parameters[1].OverriddenFields)
	}
}

func TestEvaluateEffectiveInputsDataNeedsAndIssues(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{
		ID:        "other-project",
		Name:      "Other Project",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveProject(other-project): %v", err)
	}
	archivedAt := now
	for _, pool := range []*storage.SharedDataPool{
		{
			ID:        "pool-accounts",
			ProjectID: storage.DefaultProjectID,
			Name:      "Accounts Pool",
			Columns:   []string{"username", "tier"},
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:         "pool-archived",
			ProjectID:  storage.DefaultProjectID,
			Name:       "Archived Pool",
			Columns:    []string{"id"},
			ArchivedAt: &archivedAt,
			CreatedAt:  now,
			UpdatedAt:  now,
		},
		{
			ID:        "pool-foreign",
			ProjectID: "other-project",
			Name:      "Foreign Pool",
			Columns:   []string{"id"},
			CreatedAt: now,
			UpdatedAt: now,
		},
	} {
		if err := store.SaveDataPool(pool); err != nil {
			t.Fatalf("SaveDataPool(%s): %v", pool.ID, err)
		}
	}
	if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{
		ID:        "row-acc-1",
		PoolID:    "pool-accounts",
		Data:      map[string]string{"username": "u1", "tier": "gold"},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveDataPoolRow: %v", err)
	}

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 1, Addr: ":0"})
	server.runner.StoreScript(&dsl.Script{
		ID:       "script-data",
		Name:     "Data Flow",
		Protocol: "http",
		Version:  "1.0.0",
		DataSources: []dsl.DataSource{
			{
				Name:           "accounts",
				Type:           "csv",
				Strategy:       "sequential",
				FirstRowHeader: true,
				InlineData:     "username,email\nalice,alice@example.test\n",
			},
			{
				Name: "certs",
				Type: "file",
				Path: "/tmp/cert.pem",
			},
		},
		Parameters: []dsl.Parameter{
			{
				Name:       "acc_name",
				Type:       "file",
				DataSource: "live_events",
				Column:     "event_id",
			},
			{
				Name:      "token_param",
				Type:      "list",
				Values:    []string{"Bearer supersecret-token-value-123456"},
				Selection: "sequential",
				Update:    "once",
			},
		},
		Actions: []dsl.Action{{
			Name:   "Call",
			Type:   "GET",
			Target: "https://example.test/{{data.accounts.username}}/{{data.accounts.email}}/{{data.unmatched.id}}/{{data.extra_pool.id}}?tok={{param.token_param}}&c={{file.certs}}",
		}},
	})

	resp, err := server.runner.EvaluateEffectiveInputs(EffectiveInputsRequest{
		ProjectID: storage.DefaultProjectID,
		Groups: []EffectiveInputsGroupRequest{{
			Name:     "Workers",
			ScriptID: "script-data",
		}},
		// Scenario data bindings are retired: the plan entry layer binds.
		PlanEntry: &EffectiveInputsLayer{
			DataPools: []storage.ScenarioDataPoolBinding{
				{
					Alias:             "accounts",
					PoolID:            "pool-accounts",
					AccessMode:        "read_only",
					SelectionStrategy: "unique",
				},
				{
					Alias:             "certs",
					PoolID:            "pool-accounts",
					AccessMode:        "read_only",
					SelectionStrategy: "sequential",
				},
				{
					Alias:      "live_events",
					PoolID:     "pool-accounts",
					AccessMode: "live",
					LiveOptions: &storage.LiveTableOptions{
						Columns: []string{"event_id"},
					},
				},
			},
			ParameterOverrides: map[string]map[string]dsl.ParameterPatch{
				"MissingGroup": {
					"acc_name": {Update: patchStrPtr("once")},
				},
			},
		},
		Run: &EffectiveInputsLayer{
			DataPools: []storage.ScenarioDataPoolBinding{
				{
					Alias:      "extra_pool",
					PoolID:     "pool-archived",
					AccessMode: "read_only",
				},
				{
					Alias:      "foreign_alias",
					PoolID:     "pool-foreign",
					AccessMode: "read_only",
				},
			},
		},
	}, store)
	if err != nil {
		t.Fatalf("EvaluateEffectiveInputs: %v", err)
	}

	if len(resp.Groups) != 1 {
		t.Fatalf("len(Groups) = %d, want 1", len(resp.Groups))
	}
	grp := resp.Groups[0]
	byAlias := make(map[string]EffectiveDataNeed, len(grp.Data))
	for _, need := range grp.Data {
		byAlias[need.Alias] = need
	}
	accNeed, ok := byAlias["accounts"]
	if !ok || accNeed.Source != "data_pool" || !accNeed.ReplacesScriptSource || accNeed.PoolName != "Accounts Pool" || accNeed.Layer != "plan_entry" {
		t.Fatalf("accounts data need = %+v, want replaced plan entry data_pool", accNeed)
	}
	if !reflect.DeepEqual(accNeed.AvailableColumns, []string{"tier", "username"}) {
		t.Fatalf("accounts AvailableColumns = %v, want [tier username]", accNeed.AvailableColumns)
	}
	if _, ok := byAlias["certs"]; ok {
		t.Fatalf("file data source certs should be omitted from group data needs: %+v", byAlias["certs"])
	}
	if _, ok := byAlias["foreign_alias"]; ok {
		t.Fatalf("unreferenced binding foreign_alias should be omitted from group data needs: %+v", byAlias["foreign_alias"])
	}
	if unmNeed, ok := byAlias["unmatched"]; !ok || unmNeed.Source != "missing" {
		t.Fatalf("unmatched data need = %+v, want missing source", unmNeed)
	}

	// Verify disclosure protection matches projectTestGroupParameters (no extra second mask).
	foundSecret := false
	for _, param := range grp.Parameters {
		if param.Name == "token_param" {
			foundSecret = true
			for _, v := range param.Effective.Values {
				if strings.Contains(v, "supersecret") || (v != maskedScriptSecret && v != "Bearer "+maskedScriptSecret) {
					t.Fatalf("token_param leaked/mismatched value %q, want %q or %q", v, maskedScriptSecret, "Bearer "+maskedScriptSecret)
				}
			}
		}
	}
	if !foundSecret {
		t.Fatalf("token_param missing from %+v", grp.Parameters)
	}

	// Check expected actionable issues.
	if _, ok := hasEffectiveIssue(resp.Issues, effectiveInputsIssueFileSrc, effectiveInputsSeverityError); !ok {
		t.Fatalf("missing %s error in %+v", effectiveInputsIssueFileSrc, resp.Issues)
	}
	if _, ok := hasEffectiveIssue(resp.Issues, effectiveInputsIssueLiveParam, effectiveInputsSeverityError); !ok {
		t.Fatalf("missing %s error in %+v", effectiveInputsIssueLiveParam, resp.Issues)
	}
	if _, ok := hasEffectiveIssue(resp.Issues, effectiveInputsIssueMissCol, effectiveInputsSeverityError); !ok {
		t.Fatalf("missing %s error (accounts.email) in %+v", effectiveInputsIssueMissCol, resp.Issues)
	}
	if _, ok := hasEffectiveIssue(resp.Issues, effectiveInputsIssueGroup, effectiveInputsSeverityError); !ok {
		t.Fatalf("missing %s error for MissingGroup in %+v", effectiveInputsIssueGroup, resp.Issues)
	}
	var sawArchived, sawForeign bool
	for _, issue := range resp.Issues {
		if strings.Contains(issue.Message, "is archived") {
			sawArchived = true
		}
		// Another project's data pool is answered as a missing one, so a
		// viewer cannot learn which pool ids exist elsewhere.
		if issue.Message == `data pool "pool-foreign" was not found` {
			sawForeign = true
		}
		if strings.Contains(issue.Message, "does not belong to project") {
			t.Fatalf("a cross-project pool is told apart from a missing one: %+v", issue)
		}
	}
	if !sawArchived || !sawForeign {
		t.Fatalf("expected archived & cross-project (as missing) pool issues, got %+v", resp.Issues)
	}
}

func TestEvaluateEffectiveInputsMissingScriptAndJavaVuserGate(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	javaScript := combinedJavaVuserGovernanceDraft(storage.DefaultProjectID)
	javaScript.ID = "script-java"
	javaScript.Name = "Approved Java"
	javaScript.Parameters = []dsl.Parameter{
		{Name: "item", Type: "list", Values: []string{"one"}},
	}
	stampJavaVuserAuthoringApproval(javaScript, "session-java-1")
	if _, err := runner.storeScriptDurableForRestore(javaScript); err != nil {
		t.Fatalf("storeScriptDurableForRestore: %v", err)
	}

	resp, err := runner.EvaluateEffectiveInputs(EffectiveInputsRequest{
		Groups: []EffectiveInputsGroupRequest{
			{
				Name:     "Missing",
				ScriptID: "does-not-exist",
			},
			{
				Name:     "JavaGroup",
				ScriptID: "script-java",
				ParameterOverrides: map[string]dsl.ParameterPatch{
					"item": {Selection: patchStrPtr("random")},
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("EvaluateEffectiveInputs: %v", err)
	}
	if len(resp.Groups) != 2 {
		t.Fatalf("len(Groups) = %d, want 2", len(resp.Groups))
	}
	if iss, ok := hasEffectiveIssue(resp.Issues, effectiveInputsIssueScript, effectiveInputsSeverityError); !ok || iss.Group != "Missing" {
		t.Fatalf("missing script_unavailable issue in %+v", resp.Issues)
	}
	if iss, ok := hasEffectiveIssue(resp.Issues, effectiveInputsIssueJavaVuser, effectiveInputsSeverityError); !ok || iss.Group != "JavaGroup" {
		t.Fatalf("missing java_vuser_approval issue in %+v", resp.Issues)
	}
}

func TestEvaluateEffectiveInputsMissingProjectLiveTableError(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	// Seed an existing project live table as well to test column discovery from table.Config.Columns.
	ctx := context.Background()
	held, lease, err := store.TryAcquireSchedulerLeaseTerm("live-execution", "owner-test", time.Now().UTC(), time.Minute)
	if err != nil || !held {
		t.Fatalf("TryAcquireSchedulerLeaseTerm: held=%v err=%v", held, err)
	}
	tableDef, err := store.CreateProjectLiveTable(ctx, storage.ProjectLiveTableCreate{
		Definition: storage.ProjectLiveTableDefinition{
			ID:                "pt-users",
			ProjectID:         storage.DefaultProjectID,
			Name:              "Project Users",
			CurrentInstanceID: "inst-pt-1",
			RetentionDays:     7,
			Config: storage.ProjectLiveTableConfig{
				Profile:     "native_queue",
				Columns:     []string{"email", "role"},
				MaxReceipts: 100,
			},
		},
		Instance: storage.ProjectLiveTableInstance{
			ID:         "inst-pt-1",
			TableID:    "pt-users",
			ProjectID:  storage.DefaultProjectID,
			SeedDigest: "seed",
		},
		Checkpoint: []byte(`{}`),
	}, storage.LiveTableExecutionTerm{LeaseName: lease.Name, OwnerID: lease.OwnerID, Generation: lease.Generation})
	if err != nil {
		t.Fatalf("CreateProjectLiveTable: %v", err)
	}

	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 1, Addr: ":0"})
	server.runner.StoreScript(&dsl.Script{
		ID:       "script-pt",
		Name:     "PT Flow",
		Protocol: "http",
		Version:  "1.0.0",
		Actions: []dsl.Action{{
			Name:   "Call",
			Type:   "GET",
			Target: "https://example.test/{{data.pt_good.email}}/{{data.pt_good.missing_col}}",
		}},
	})

	resp, err := server.runner.EvaluateEffectiveInputs(EffectiveInputsRequest{
		ProjectID: storage.DefaultProjectID,
		Groups: []EffectiveInputsGroupRequest{{
			Name:     "PT",
			ScriptID: "script-pt",
		}},
		Run: &EffectiveInputsLayer{DataPools: []storage.ScenarioDataPoolBinding{
			{
				Alias:          "pt_good",
				Scope:          "project",
				AccessMode:     "live",
				ProjectTableID: tableDef.ID,
			},
			{
				Alias:          "pt_missing",
				Scope:          "project",
				AccessMode:     "live",
				ProjectTableID: "pt-does-not-exist",
			},
		}},
	}, store)
	if err != nil {
		t.Fatalf("EvaluateEffectiveInputs: %v", err)
	}
	var sawProjectTableNeed, sawMissingPT, sawMissingColWarn bool
	for _, need := range resp.Groups[0].Data {
		if need.Alias == "pt_good" && need.Source == "project_table" && need.PoolName == "Project Users" &&
			reflect.DeepEqual(need.AvailableColumns, []string{"email", "role"}) {
			sawProjectTableNeed = true
		}
	}
	for _, issue := range resp.Issues {
		if issue.Code == effectiveInputsIssueInvalid && issue.Severity == effectiveInputsSeverityError && strings.Contains(issue.Message, "pt-does-not-exist") {
			sawMissingPT = true
		}
		if issue.Code == effectiveInputsIssueMissCol && issue.Severity == effectiveInputsSeverityWarning && strings.Contains(issue.Message, "missing_col") {
			sawMissingColWarn = true
		}
	}
	if !sawProjectTableNeed || !sawMissingPT || !sawMissingColWarn {
		t.Fatalf("sawProjectTableNeed=%v sawMissingPT=%v sawMissingColWarn=%v; groups=%+v issues=%+v",
			sawProjectTableNeed, sawMissingPT, sawMissingColWarn, resp.Groups, resp.Issues)
	}
}

func TestGetTestEffectiveInputsQueuedVsFrozenSnapshot(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.StoreScript(httpScriptWithUserParam("script-run", "RunFlow"))

	test, err := runner.CreateTest(CreateTestRequest{
		Name:      "Queued Run",
		ProjectID: storage.DefaultProjectID,
		Duration:  "1m",
		Groups: []CreateGroupEntry{{
			Name:     "Load",
			ScriptID: "script-run",
			VUsers:   1,
			ParameterOverrides: map[string]dsl.ParameterPatch{
				"user": {Selection: patchStrPtr("random")},
			},
		}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}

	queuedResp, err := runner.GetTestEffectiveInputs(test.ID, nil)
	if err != nil {
		t.Fatalf("GetTestEffectiveInputs queued: %v", err)
	}
	if !queuedResp.Editable || queuedResp.Snapshot {
		t.Fatalf("queued response flags = (Editable=%v, Snapshot=%v), want (true, false)", queuedResp.Editable, queuedResp.Snapshot)
	}
	if len(queuedResp.Groups) != 1 || len(queuedResp.Groups[0].Parameters) != 1 {
		t.Fatalf("unexpected queued groups: %+v", queuedResp.Groups)
	}
	if !reflect.DeepEqual(queuedResp.Groups[0].Parameters[0].OverriddenFields, map[string]string{"selection": "run"}) {
		t.Fatalf("OverriddenFields = %+v, want selection=run", queuedResp.Groups[0].Parameters[0].OverriddenFields)
	}

	// Simulate started/completed test with frozen snapshot and a secret value that must stay masked.
	runner.mu.Lock()
	managed := runner.tests[test.ID]
	managed.Status = "completed"
	managed.initialArchiveProvenance = &RunArchiveProvenance{
		Inputs: &RunInputsSnapshot{
			CapturedAt: time.Now().UTC(),
			Groups: []EffectiveInputsGroup{{
				Name:       "Load",
				GroupIndex: 0,
				ScriptID:   "script-run",
				Data:       []EffectiveDataNeed{},
				Parameters: []EffectiveParameter{{
					Name: "api_key",
					Effective: dsl.Parameter{
						Name:   "api_key",
						Type:   "list",
						Values: []string{"raw-secret-api-key-value"},
					},
				}},
			}},
		},
	}
	runner.mu.Unlock()

	frozenResp, err := runner.GetTestEffectiveInputs(test.ID, nil)
	if err != nil {
		t.Fatalf("GetTestEffectiveInputs frozen: %v", err)
	}
	if frozenResp.Editable || !frozenResp.Snapshot {
		t.Fatalf("frozen response flags = (Editable=%v, Snapshot=%v), want (false, true)", frozenResp.Editable, frozenResp.Snapshot)
	}
	if gotVal := frozenResp.Groups[0].Parameters[0].Effective.Values[0]; gotVal != scrub.Redacted {
		t.Fatalf("frozen snapshot leaked secret %q, want %q", gotVal, scrub.Redacted)
	}

	// Trimmed terminal run without a retained snapshot returns errTestInputsUnavailable.
	runner.mu.Lock()
	managed.initialArchiveProvenance = nil
	managed.Groups[0].script = nil
	managed.Groups[0].baseScript = nil
	runner.mu.Unlock()
	if _, err := runner.GetTestEffectiveInputs(test.ID, nil); !errors.Is(err, errTestInputsUnavailable) {
		t.Fatalf("trimmed terminal run err = %v, want errTestInputsUnavailable", err)
	}

	if _, err := runner.GetTestEffectiveInputs("missing-test-id", nil); !errors.Is(err, errTestGroupSettingsTestNotFound) {
		t.Fatalf("missing test err = %v, want errTestGroupSettingsTestNotFound", err)
	}
}

func TestDelegateParityValidateOverridesBindingsAndPlanEntry(t *testing.T) {
	script := &dsl.Script{
		ID:       "script-delegate",
		Name:     "Delegate",
		Protocol: "http",
		Version:  "1.0.0",
		DataSources: []dsl.DataSource{{
			Name:           "users",
			Type:           "csv",
			FirstRowHeader: true,
			InlineData:     "id\n1\n",
		}, {
			Name: "cert_file",
			Type: "file",
			Path: "/tmp/cert.pem",
		}},
		Parameters: []dsl.Parameter{{
			Name:      "user",
			Type:      "list",
			Values:    []string{"a", "b"},
			Selection: "sequential",
		}, {
			Name:      "list_param",
			Type:      "list",
			Values:    []string{"x"},
			Selection: "sequential",
		}},
		Actions: []dsl.Action{{
			Name:   "Hit",
			Type:   "GET",
			Target: "https://example.test/{{data.users.missing_col}}?u={{param.user}}",
		}},
	}

	warnings, err := validateGroupParameterOverridesForSave(0, "G1", script, map[string]dsl.ParameterPatch{
		"stale": {Selection: patchStrPtr("random")},
	}, nil)
	if err != nil {
		t.Fatalf("validateGroupParameterOverridesForSave unknown warning failed: %v", err)
	}
	if len(warnings) != 1 || warnings[0].Code != dsl.ParameterPatchUnknownParameter {
		t.Fatalf("warnings = %+v, want 1 unknown_parameter warning", warnings)
	}

	if _, err := validateGroupParameterOverridesForSave(0, "G1", script, map[string]dsl.ParameterPatch{
		"user": {Selection: patchStrPtr("bogus-mode")},
	}, nil); err == nil {
		t.Fatalf("expected invalid selection override to fail")
	}

	_, err = checkScenarioBindingReplacement(nil, storage.DefaultProjectID, "G1", script, script.Parameters, []storage.ScenarioDataPoolBinding{{
		Alias:      "cert_file",
		PoolID:     "pool-1",
		AccessMode: "read_only",
	}})
	if err == nil || !strings.Contains(err.Error(), "cannot replace script data source") {
		t.Fatalf("expected file data source replacement error, got %v", err)
	}

	// Also verify boundRunInputsSnapshot JSON shape marshals cleanly when Truncated=false.
	snap := boundRunInputsSnapshot(&RunInputsSnapshot{
		CapturedAt: time.Unix(1700000000, 0).UTC(),
		Groups: []EffectiveInputsGroup{{
			Name:       "G1",
			Data:       []EffectiveDataNeed{},
			Parameters: []EffectiveParameter{},
		}},
	})
	if raw, mErr := json.Marshal(snap); mErr != nil || !strings.Contains(string(raw), `"captured_at"`) {
		t.Fatalf("unexpected RunInputsSnapshot marshal: raw=%s err=%v", raw, mErr)
	}
}

func TestEffectiveInputsPlanLayerBindingSuppliesTheName(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/apexload.db")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	runner := NewTestRunner(1, NewHub(), store)
	script := &dsl.Script{
		ID:        "script-layer-override",
		ProjectID: storage.DefaultProjectID,
		Name:      "LayerOverride",
		Version:   "1",
		Protocol:  "http",
		Actions: []dsl.Action{{
			Name:   "Hit",
			Type:   "GET",
			Target: "https://example.test/{{data.users.id}}",
		}},
	}
	runner.StoreScript(script)

	now := time.Now().UTC()
	for _, p := range []struct {
		id, name, colVal string
	}{
		{"pool-scn", "Scenario Users", "scn-1"},
		{"pool-plan", "Plan Users", "plan-1"},
	} {
		if err := store.SaveDataPool(&storage.SharedDataPool{
			ID:        p.id,
			ProjectID: storage.DefaultProjectID,
			Name:      p.name,
			Schema:    map[string]string{"id": "string"},
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("SaveDataPool(%s): %v", p.id, err)
		}
		if err := store.SaveDataPoolRow(&storage.SharedDataPoolRow{
			ID:        p.id + "-row",
			PoolID:    p.id,
			Data:      map[string]string{"id": p.colVal},
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("SaveDataPoolRow(%s): %v", p.id, err)
		}
	}

	// Scenario data bindings are retired: a scenario carrying one is refused.
	if _, err := runner.StoreScenario(CreateScenarioRequest{
		Name: "Refused", Duration: "1m",
		Groups:    []CreateGroupEntry{{Name: "Buyers", ScriptID: script.ID, VUsers: 1}},
		DataPools: []storage.ScenarioDataPoolBinding{{Alias: "users", PoolID: "pool-scn", AccessMode: "read_only", SelectionStrategy: "sequential"}},
	}); !errors.Is(err, errScenarioDataBindingsRetired) {
		t.Fatalf("StoreScenario with bindings: %v, want errScenarioDataBindingsRetired", err)
	}
	scn, err := runner.StoreScenario(CreateScenarioRequest{
		Name:     "ScenarioWithPool",
		Duration: "1m",
		Groups:   []CreateGroupEntry{{Name: "Buyers", ScriptID: script.ID, VUsers: 1}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}

	resp, err := runner.EvaluateEffectiveInputs(EffectiveInputsRequest{
		ProjectID:  storage.DefaultProjectID,
		ScenarioID: scn.ID,
		PlanEntry: &EffectiveInputsLayer{
			DataPools: []storage.ScenarioDataPoolBinding{{
				Alias:             "users",
				PoolID:            "pool-plan",
				AccessMode:        "read_only",
				SelectionStrategy: "random",
			}},
		},
	}, store)
	if err != nil {
		t.Fatalf("EvaluateEffectiveInputs(plan override): %v", err)
	}
	if len(resp.Groups) != 1 || len(resp.Groups[0].Data) != 1 {
		t.Fatalf("unexpected groups/data: %+v", resp.Groups)
	}
	need := resp.Groups[0].Data[0]
	if need.Layer != "plan_entry" || need.PoolID != "pool-plan" || need.PoolName != "Plan Users" || need.Strategy != "random" {
		t.Fatalf("need = %+v, want plan_entry pool-plan Plan Users random", need)
	}

	// Without the plan entry's binding nothing supplies the name.
	clearedResp, err := runner.EvaluateEffectiveInputs(EffectiveInputsRequest{
		ProjectID:  storage.DefaultProjectID,
		ScenarioID: scn.ID,
		DataPools:  []storage.ScenarioDataPoolBinding{},
	}, store)
	if err != nil {
		t.Fatalf("EvaluateEffectiveInputs(empty data_pools): %v", err)
	}
	if len(clearedResp.Groups) != 1 || len(clearedResp.Groups[0].Data) != 1 || clearedResp.Groups[0].Data[0].Source != "missing" {
		t.Fatalf("clearedResp.Groups = %+v, want source=missing", clearedResp.Groups)
	}
}

// The frozen inputs snapshot (after start) should show the same script
// parameter values the pre-start editable view shows; it must not hide a
// non-credential script value by the wider runtime env-name rule.
func TestFrozenInputsSnapshotMatchesPreStartProjection(t *testing.T) {
	const rawURL = "postgres://db.internal:5432/app"
	const rawPAT = "plain-literal"
	runner := NewTestRunner(1, NewHub(), nil)
	script := httpScript("script-frozen-inputs", "FrozenInputsFlow")
	script.Parameters = []dsl.Parameter{
		{Name: "database_url", Type: "list", Values: []string{rawURL}, Selection: "sequential", Update: "each_iteration"},
		{Name: "GITHUB_PAT", Type: "list", Values: []string{rawPAT}, Selection: "sequential", Update: "each_iteration"},
	}
	runner.StoreScript(script)

	test, err := runner.CreateTest(CreateTestRequest{
		Name:      "Frozen inputs run",
		ProjectID: storage.DefaultProjectID,
		Duration:  "1m",
		Groups:    []CreateGroupEntry{{Name: "Load", ScriptID: "script-frozen-inputs", VUsers: 1}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}

	pre, err := runner.GetTestEffectiveInputs(test.ID, nil)
	if err != nil {
		t.Fatalf("pre-start GetTestEffectiveInputs: %v", err)
	}
	preVals := map[string]string{}
	for _, p := range pre.Groups[0].Parameters {
		if len(p.Effective.Values) > 0 {
			preVals[p.Name] = p.Effective.Values[0]
		}
	}
	t.Logf("pre-start (editable=%v) values: %v", pre.Editable, preVals)

	// Capture the frozen snapshot the way admission does: the real builder,
	// then the provenance mask applied before persisting.
	runner.mu.RLock()
	managed := runner.tests[test.ID]
	groups := cloneTestGroupInputSnapshotsLocked(managed.Groups)
	projectID, scenarioID := managed.ProjectID, managed.ScenarioID
	dataPools := cloneScenarioDataPoolBindings(managed.DataPools)
	scenarioPools := cloneScenarioDataPoolBindings(managed.scenarioDataPools)
	runner.mu.RUnlock()
	inputs := runner.boundRunInputsSnapshotFromParts(projectID, scenarioID, groups, dataPools, scenarioPools)
	if inputs == nil {
		t.Fatalf("boundRunInputsSnapshotFromParts returned nil")
	}
	provenance := maskRunArchiveProvenance(RunArchiveProvenance{Inputs: inputs})

	runner.mu.Lock()
	managed.Status = "completed"
	managed.initialArchiveProvenance = &provenance
	runner.mu.Unlock()

	frozen, err := runner.GetTestEffectiveInputs(test.ID, nil)
	if err != nil {
		t.Fatalf("frozen GetTestEffectiveInputs: %v", err)
	}
	if !frozen.Snapshot {
		t.Fatalf("expected frozen snapshot response")
	}
	frozenVals := map[string]string{}
	for _, p := range frozen.Groups[0].Parameters {
		if len(p.Effective.Values) > 0 {
			frozenVals[p.Name] = p.Effective.Values[0]
		}
	}
	t.Logf("frozen snapshot values: %v", frozenVals)
	for name, preVal := range preVals {
		if frozenVals[name] != preVal {
			t.Errorf("parameter %q: pre-start view shows %q but frozen snapshot shows %q", name, preVal, frozenVals[name])
		}
	}
}

// A value the editable projection already projected stays as it is in the
// frozen snapshot, and a value shaped like a credential is projected the
// same way, keeping its authentication scheme.
func TestMaskEffectiveParameterValuesKeepsProjectedValues(t *testing.T) {
	param := dsl.Parameter{Name: "greeting", Type: "list", Values: []string{
		"Bearer " + maskedScriptSecret,
		"Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		"plain",
	}}
	maskEffectiveParameterValues(&param)
	if param.Values[0] != "Bearer "+maskedScriptSecret {
		t.Fatalf("projected value = %q, want it kept", param.Values[0])
	}
	if param.Values[1] != "Bearer "+maskedScriptSecret {
		t.Fatalf("token value = %q, want %q", param.Values[1], "Bearer "+maskedScriptSecret)
	}
	if param.Values[2] != "plain" {
		t.Fatalf("plain value = %q, want it kept", param.Values[2])
	}
}

func TestScriptDataSourceColumnsPrefersInlineHeaderOverStaleColumns(t *testing.T) {
	inlineHeaderWithStaleCols := dsl.DataSource{
		Name:           "merged_parameters",
		Type:           "csv",
		FirstRowHeader: true,
		Columns:        []string{"stale_a", "stale_b"},
		InlineData:     "username,region\nalice,US\nbob,CA\n",
	}
	got := scriptDataSourceColumns(inlineHeaderWithStaleCols)
	if len(got) != 2 || got[0] != "username" || got[1] != "region" {
		t.Fatalf("scriptDataSourceColumns(inlineHeaderWithStaleCols) = %#v, want [username region]", got)
	}

	externalWithDeclaredCols := dsl.DataSource{
		Name:           "external_users",
		Type:           "csv",
		Path:           "users.csv",
		FirstRowHeader: true,
		Columns:        []string{"declared_a", "declared_b"},
	}
	gotExternal := scriptDataSourceColumns(externalWithDeclaredCols)
	if len(gotExternal) != 2 || gotExternal[0] != "declared_a" || gotExternal[1] != "declared_b" {
		t.Fatalf("scriptDataSourceColumns(externalWithDeclaredCols) = %#v, want [declared_a declared_b]", gotExternal)
	}
}

func TestValidateBoundParameterColumnsSkipsValuesOverriddenParameters(t *testing.T) {
	params := []dsl.Parameter{
		{Name: "overridden_file", Type: "file", Values: []string{"v1"}, DataSource: "live_orders", Column: "missing"},
		{Name: "overridden_list", Type: "list", Values: []string{"v2"}, DataSource: "shared_users", Column: "missing"},
	}
	bindings := []storage.ScenarioDataPoolBinding{{
		Alias:      "live_orders",
		PoolID:     "pool-live",
		AccessMode: "live",
	}}
	shared := []dsl.DataSource{{
		Name:    "shared_users",
		Type:    "csv",
		Columns: []string{"username"},
	}}
	if err := validateBoundParameterColumns(params, bindings, shared); err != nil {
		t.Fatalf("validateBoundParameterColumns falsely rejected Values-overridden parameter: %v", err)
	}
}
