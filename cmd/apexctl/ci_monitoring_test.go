package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestAppDynamicsCIMonitorConfigurationIsExplicitBoundedAndIdentified(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "")
	folder := t.TempDir()
	bindingFile, rulesFile := filepath.Join(folder, "bindings.json"), filepath.Join(folder, "rules.json")
	rule := `[{"source_id":"apm","metric":"calls","unit":"count","statistic":"sum","comparator":"lte","threshold":10}]`
	if err := os.WriteFile(rulesFile, []byte(rule), 0600); err != nil {
		t.Fatal(err)
	}
	if bindings, rules, err := loadCIMonitorConfiguration(context.Background(), "", ""); err != nil || bindings != nil || rules != nil {
		t.Fatal("omitted monitor files do not preserve inheritance", err)
	}
	for _, tc := range []struct {
		bindings  string
		wantError bool
	}{
		{`[]`, false},
		{`[{"source_id":"apm","required":true}]`, false},
		{`null`, true},
		{`[{"source_id":"apm","credential":"raw"}]`, true},
		{`[{"source_id":"apm"},{"source_id":"apm"}]`, true},
		{`[] {}`, true},
	} {
		if err := os.WriteFile(bindingFile, []byte(tc.bindings), 0600); err != nil {
			t.Fatal(err)
		}
		bindings, _, err := loadCIMonitorConfiguration(context.Background(), bindingFile, "")
		if (err != nil) != tc.wantError {
			t.Fatalf("bindings %s: %v", tc.bindings, err)
		}
		if !tc.wantError && bindings == nil {
			t.Fatal("explicit binding array became omitted")
		}
	}
	if err := os.WriteFile(bindingFile, []byte(`[{"source_id":"apm"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	bindings, rules, err := loadCIMonitorConfiguration(context.Background(), bindingFile, rulesFile)
	if err != nil || len(rules) != 1 || bindings == nil {
		t.Fatal("configured metric rules unavailable", err)
	}
	if _, _, err = loadCIMonitorConfiguration(context.Background(), "", rulesFile); err == nil {
		t.Fatal("unbound criterion accepted")
	}
	request := CIRunRequest{ScriptID: "script", MonitorBindings: bindings, Goals: CIGoals{MonitorRules: rules}}
	identity := deriveCIIdempotencyKey(request)
	changed := request
	changed.MonitorBindings = &[]storage.MonitorBinding{}
	if deriveCIIdempotencyKey(changed) == identity {
		t.Fatal("binding change reused CI idempotency identity")
	}
	body, _ := json.Marshal(request)
	var decoded CIRunRequest
	if json.Unmarshal(body, &decoded) != nil || decoded.MonitorBindings == nil || len(decoded.Goals.MonitorRules) != 1 {
		t.Fatal("controller CI wire contract loses monitoring configuration")
	}
	local := defaultCIArgs()
	local.executionMode = "local"
	local.scriptPath = "script.json"
	local.publishCheck = false
	local.monitorBindingsFile = bindingFile
	if validateCIArgs(local) == nil {
		t.Fatal("standalone engine CI accepted managed monitor selection")
	}
}

func TestAppDynamicsCIPendingReconciliationAfterEveryTerminalLoadStatus(t *testing.T) {
	for _, status := range []string{"COMPLETE", "FAILED", "ABORTED"} {
		t.Run(status, func(t *testing.T) {
			response := &CIRunResponse{SchemaVersion: ciSchemaVersion, TestID: "run", Status: status, Outcome: "monitoring_pending", MonitoringStatus: "pending"}
			if err := validateCIRunAPIResponse(response, "run"); err != nil {
				t.Fatalf("valid delayed evidence response rejected: %v", err)
			}
			if isTerminalCIResponse(response) {
				t.Fatal("CLI stopped polling before reconciliation finished")
			}
		})
	}
	for _, status := range []string{"QUEUED", "RUNNING", "PAUSED"} {
		response := &CIRunResponse{SchemaVersion: ciSchemaVersion, TestID: "run", Status: status, Outcome: "monitoring_pending"}
		if err := validateCIRunAPIResponse(response, "run"); err == nil {
			t.Fatalf("reconciliation before terminal load status %s accepted", status)
		}
	}
}

func TestCIMetricSLAsFileFlag(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "")
	if layer, err := loadCIMetricSLAs(context.Background(), ""); err != nil || layer != nil {
		t.Fatal("omitted metric SLA file must stay nil", err)
	}
	file := filepath.Join(t.TempDir(), "metric-slas.json")
	for _, tc := range []struct {
		body      string
		wantError bool
	}{
		{`{"overrides":{"route-latency":{"threshold":250}},"additional":[{"id":"cpu","family":"monitor","metric":"cpu_usage","unit":"percent","statistic":"max","comparator":"lt","threshold":80,"severity":"fail","enabled":true}]}`, false},
		{`{}`, false},
		{`[]`, true},
		{`{"extra_slas":[]}`, true}, // an unknown key (for example a mistyped "additional")
		{`{"additional":[{"id":"cpu","family":"monitor","metric":"cpu_usage","unit":"percent","statistic":"p99","comparator":"lt","threshold":80,"severity":"fail","enabled":true}]}`, true},
		{`{"additional":[{"id":"cpu","family":"monitor","metric":"cpu_usage","unit":"percent","statistic":"max","comparator":"lt","threshold":80,"severity":"fail","Enabled":true}]}`, false},
		{`{"additional":[{"id":"cpu","family":"monitor","metric":"cpu_usage","unit":"percent","statistic":"max","comparator":"lt","threshold":80,"severity":"fail"}]}`, true},
		{`{} {}`, true},
		{`null`, true},
		{`  `, true},
	} {
		if err := os.WriteFile(file, []byte(tc.body), 0600); err != nil {
			t.Fatal(err)
		}
		layer, err := loadCIMetricSLAs(context.Background(), file)
		if (err != nil) != tc.wantError {
			t.Fatalf("%s: %v", tc.body, err)
		}
		if !tc.wantError && layer == nil {
			t.Fatalf("%s: explicit layer became nil", tc.body)
		}
	}
	if err := os.WriteFile(file, []byte(`{"overrides":{"route-latency":{"threshold":250}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	layer, err := loadCIMetricSLAs(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	request := CIRunRequest{ScriptID: "script", Goals: CIGoals{MetricSLAs: layer}}
	body, _ := json.Marshal(request.Goals)
	if !strings.Contains(string(body), `"metric_slas":{"overrides":{"route-latency":{"threshold":250}}}`) {
		t.Fatalf("goals body %s", body)
	}
	if deriveCIIdempotencyKey(request) == deriveCIIdempotencyKey(CIRunRequest{ScriptID: "script"}) {
		t.Fatal("metric SLAs must change the derived idempotency key")
	}
}
