package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func storeTwoGroupApplyScenario(t *testing.T, server *Server, kafkaTarget bool) *StoredScenario {
	t.Helper()
	server.runner.StoreScript(httpScript("apply-src", "Source"))
	target := httpScript("apply-tgt", "Target")
	if kafkaTarget {
		target = &dsl.Script{
			ID: "apply-tgt", Name: "Target", Protocol: "kafka", Version: "1.0",
			Config:  dsl.ScriptConfig{Kafka: dsl.KafkaConfig{Brokers: []string{"broker:9092"}, Topic: "orders", Mock: true}},
			Actions: []dsl.Action{{Name: "Send", Type: "kafka_produce", Target: "orders"}},
		}
	}
	if stored := server.runner.StoreScript(target); stored == nil {
		t.Fatal("StoreScript(target) returned nil")
	}
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name:     "Apply validation",
		Duration: "1m",
		Groups: []CreateGroupEntry{
			{Name: "Source", ScriptID: "apply-src", VUsers: 1, RuntimeSettings: &RuntimeSettingsOverride{
				Pacing: &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 1200},
				HTTP:   &dsl.HTTPConfig{RequestTimeoutMs: 4000},
			}},
			{Name: "Target", ScriptID: "apply-tgt", VUsers: 1},
		},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	return scenario
}

func TestApplyScenarioRuntimeToGroupsNoOpLeavesScenarioUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name        string
		kafka       bool
		targets     []int
		fields      []string
		wantSkipped bool
	}{
		{name: "target is the source", targets: []int{0}, fields: []string{"pacing"}},
		{name: "every field skipped", kafka: true, targets: []int{1}, fields: []string{"http"}, wantSkipped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newRuntimeOverrideTestServer(t)
			scenario := storeTwoGroupApplyScenario(t, server, tc.kafka)
			before := server.runner.scenarios[scenario.ID].UpdatedAt
			revisionBefore := server.runner.contentRevision

			resp, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: tc.targets, Fields: tc.fields})
			if err != nil || !ok {
				t.Fatalf("apply: ok=%v err=%v", ok, err)
			}
			if resp.Applied != 0 || resp.Scenario == nil {
				t.Fatalf("response = %#v, want applied=0 with the scenario", resp)
			}
			if tc.wantSkipped && (len(resp.Skipped) != 1 || !slices.Equal(resp.Skipped[0].Fields, []string{"http"})) {
				t.Fatalf("skipped = %#v, want http skipped for the kafka target", resp.Skipped)
			}
			if after := server.runner.scenarios[scenario.ID].UpdatedAt; !after.Equal(before) || server.runner.contentRevision != revisionBefore {
				t.Fatalf("no-op apply rewrote the scenario: updated_at %v -> %v, content revision %d -> %d", before, after, revisionBefore, server.runner.contentRevision)
			}
		})
	}
}

func TestApplyScenarioRuntimeToGroupsRejectsUnknownAndUncopyableFields(t *testing.T) {
	for _, field := range []string{"not_a_field", "env", "redaction_rules"} {
		t.Run(field, func(t *testing.T) {
			server, _ := newRuntimeOverrideTestServer(t)
			scenario := storeTwoGroupApplyScenario(t, server, false)
			before := server.runner.scenarios[scenario.ID].UpdatedAt
			_, ok, err := server.runner.ApplyScenarioRuntimeToGroups(scenario.ID, ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"pacing", field}})
			if err == nil || !ok {
				t.Fatalf("apply with %q: ok=%v err=%v, want an error", field, ok, err)
			}
			current := server.runner.scenarios[scenario.ID]
			if !current.UpdatedAt.Equal(before) || current.Scripts[1].RuntimeSettings != nil {
				t.Fatalf("refused apply changed the scenario: %#v", current.Scripts[1].RuntimeSettings)
			}
		})
	}
}

func TestApplyScenarioRuntimeToGroupsAuditNamesTargetsFieldsAndSkips(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()
	scenario := storeTwoGroupApplyScenario(t, server, true)

	post := func(body ApplyRuntimeToGroupsRequest) int {
		payload, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/scenarios/"+scenario.ID+"/runtime/apply-to-groups", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		return resp.Code
	}
	if code := post(ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"pacing", "http"}}); code != http.StatusOK {
		t.Fatalf("apply status = %d, want 200", code)
	}
	if code := post(ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"env"}}); code != http.StatusBadRequest {
		t.Fatalf("apply env status = %d, want 400", code)
	}

	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: "scenario.runtime.apply_to_groups", Limit: 10})
	if err != nil {
		t.Fatalf("ListAuditEvents: %v", err)
	}
	var success, failed map[string]any
	for _, event := range events {
		details := event.Details
		switch event.Status {
		case "success":
			success = details
		case "failed":
			failed = details
		}
	}
	if success == nil || failed == nil {
		t.Fatalf("audit events = %#v, want one success and one failed", events)
	}
	encoded, _ := json.Marshal(success)
	for _, want := range []string{`"target_groups":[1]`, `"fields":["pacing","http"]`, `"skipped":[`, `"applied":1`} {
		if !bytes.Contains(encoded, []byte(want)) {
			t.Fatalf("success audit details %s missing %s", encoded, want)
		}
	}
	if bytes.Contains(encoded, []byte("1200")) || bytes.Contains(encoded, []byte("4000")) {
		t.Fatalf("success audit details carry setting values: %s", encoded)
	}
	if failed["reason"] != "invalid_request" {
		t.Fatalf("failed audit details = %#v, want reason invalid_request", failed)
	}
}

func TestApplyRuntimeOverridesSkipsSectionsOwnedByAnotherProtocol(t *testing.T) {
	for _, tc := range []struct {
		name      string
		overrides *RuntimeSettingsOverride
	}{
		{"v1 row", &RuntimeSettingsOverride{
			Pacing: &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 900},
			SOAP:   &dsl.SOAPConfig{Version: "1.2"},
			Kafka:  &dsl.KafkaConfig{Topic: "orders"},
		}},
		{"partial row", &RuntimeSettingsOverride{
			Pacing:         &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 900},
			SOAP:           &dsl.SOAPConfig{Version: "1.2"},
			Kafka:          &dsl.KafkaConfig{Topic: "orders"},
			OverrideFields: []string{"pacing.type", "pacing.delay_ms", "soap.version", "kafka.topic"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := httpScript("compile-skip", "Compile skip")
			original := cloneRuntimeSettings(tc.overrides)
			if err := applyRuntimeOverrides(script, tc.overrides); err != nil {
				t.Fatalf("applyRuntimeOverrides: %v", err)
			}
			if script.Config.Pacing.DelayMs != 900 {
				t.Fatalf("pacing = %#v, want the override applied", script.Config.Pacing)
			}
			if script.Config.SOAP.Version != "" || script.Config.Kafka.Topic != "" {
				t.Fatalf("http script compiled sections of another protocol: soap=%#v kafka=%#v", script.Config.SOAP, script.Config.Kafka)
			}
			if tc.overrides.SOAP == nil || tc.overrides.Kafka == nil || !slices.Equal(tc.overrides.OverrideFields, original.OverrideFields) {
				t.Fatalf("the row itself was modified: %#v", tc.overrides)
			}
		})
	}

	// Only a partial row's leftover paths: nothing applies, and the row must
	// not turn into a v1 row that applies a residual section whole.
	script := httpScript("compile-skip-only", "Compile skip only")
	script.Config.Pacing = dsl.PacingConfig{Type: "fixed_delay", DelayMs: 300}
	if err := applyRuntimeOverrides(script, &RuntimeSettingsOverride{
		Pacing:         &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 900},
		Kafka:          &dsl.KafkaConfig{Topic: "orders"},
		OverrideFields: []string{"kafka.topic"},
	}); err != nil {
		t.Fatalf("applyRuntimeOverrides: %v", err)
	}
	if script.Config.Pacing.DelayMs != 300 || script.Config.Kafka.Topic != "" {
		t.Fatalf("compiled config = pacing %#v kafka %#v, want the script's pacing and no kafka", script.Config.Pacing, script.Config.Kafka)
	}

	// The section still applies to its own protocol.
	kafka := &dsl.Script{ID: "kafka-own", Protocol: "kafka", Config: dsl.ScriptConfig{Kafka: dsl.KafkaConfig{Topic: "a"}}}
	if err := applyRuntimeOverrides(kafka, &RuntimeSettingsOverride{Kafka: &dsl.KafkaConfig{Topic: "orders"}}); err != nil {
		t.Fatalf("applyRuntimeOverrides(kafka): %v", err)
	}
	if kafka.Config.Kafka.Topic != "orders" {
		t.Fatalf("kafka script topic = %q, want the override", kafka.Config.Kafka.Topic)
	}
}

// scenarioApplyStoreFailure fails every scenario content write.
type scenarioApplyStoreFailure struct {
	SQLiteStore *storage.SQLiteStore
}

func (*scenarioApplyStoreFailure) SaveScenario(*storage.Scenario, []storage.ScenarioScript) error {
	return errors.New("disk I/O error")
}

func (*scenarioApplyStoreFailure) UpdateScenarioWithDataPoolBindingsIfUnchanged(*storage.Scenario, []storage.ScenarioScript, []storage.ScenarioDataPoolBinding, time.Time) (bool, error) {
	return false, errors.New("disk I/O error")
}

func (*scenarioApplyStoreFailure) UpdateScenarioWithDataPoolBindingsGuarded(*storage.Scenario, []storage.ScenarioScript, []storage.ScenarioDataPoolBinding, time.Time, storage.ScenarioWriterGuard) (bool, string, error) {
	return false, "", errors.New("disk I/O error")
}

// A store failure while apply-to-groups persists is a server failure, not a
// bad request, and its detail stays in the server log.
func TestApplyScenarioRuntimeToGroupsStoreFailureIsAServerError(t *testing.T) {
	server, store := newRuntimeOverrideTestServer(t)
	scenario := storeTwoGroupApplyScenario(t, server, false)
	sqlite, ok := store.(*storage.SQLiteStore)
	if !ok {
		t.Fatalf("store is %T, want *storage.SQLiteStore", store)
	}
	server.runner.scenarioStore = sqliteOverlay(&scenarioApplyStoreFailure{SQLiteStore: sqlite})
	body, _ := json.Marshal(ApplyRuntimeToGroupsRequest{SourceGroup: 0, TargetGroups: []int{1}, Fields: []string{"pacing"}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scenarios/"+scenario.ID+"/runtime/apply-to-groups", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	server.mux.ServeHTTP(rec, req)
	server.runner.scenarioStore = sqlite
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("apply with a failing store = %d, want 500; body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "disk I/O") {
		t.Fatalf("500 body leaks the store error: %s", rec.Body.String())
	}
	events, err := sqlite.ListAuditEvents(storage.AuditEventFilter{ResourceType: "scenario", ResourceID: scenario.ID, Action: "scenario.runtime.apply_to_groups", Status: "failed", Limit: 10})
	if err != nil || len(events) != 1 || events[0].Details["reason"] != "store_failure" {
		t.Fatalf("failed audit = %#v (%v), want one store_failure row", events, err)
	}
}
