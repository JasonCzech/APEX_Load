package api

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func fxRuntimeMixedProtocolCaptureServer(t *testing.T) (*Server, []CreateGroupEntry) {
	t.Helper()
	server, store := newRuntimeOverrideTestServer(t)
	projectID := normalizeProjectID("")
	project, err := store.GetProject(projectID)
	if err != nil || project == nil {
		project = &storage.Project{ID: projectID, Name: "Default"}
	}
	project.Settings.Features.SuccessfulMessageDetail = true
	if err := store.SaveProject(project); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	server.runner.StoreScript(httpScript("capture-http", "HTTP"))
	kafka := &dsl.Script{
		ID: "capture-kafka", Name: "Kafka", Protocol: "kafka", Version: "1.0",
		Config:  dsl.ScriptConfig{Kafka: dsl.KafkaConfig{Brokers: []string{"broker:9092"}, Topic: "orders", Mock: true}},
		Actions: []dsl.Action{{Name: "Send", Type: "kafka_produce", Target: "orders"}},
	}
	if stored := server.runner.StoreScript(kafka); stored == nil {
		t.Fatal("StoreScript(kafka) returned nil")
	}
	return server, []CreateGroupEntry{
		{Name: "HTTP", ScriptID: "capture-http", VUsers: 1},
		{Name: "Kafka", ScriptID: "capture-kafka", VUsers: 1},
	}
}

func fxRuntimeSampledCaptureRow() *RuntimeSettingsOverride {
	return &RuntimeSettingsOverride{
		Results:        &dsl.ResultsConfig{MessageDetail: &dsl.MessageDetailConfig{Mode: "sampled", SampleRate: 0.1}},
		OverrideFields: []string{"results.message_detail.mode", "results.message_detail.sample_rate"},
	}
}

// A scenario root's sampled exchange capture applies to every group that can
// capture: the HTTP group captures and the Kafka group keeps its own setting,
// instead of the whole scenario being refused. A group row that sets sampled
// capture on the Kafka group itself is still refused.
func TestRootSampledCaptureAppliesOnlyToGroupsThatCanCapture(t *testing.T) {
	server, groups := fxRuntimeMixedProtocolCaptureServer(t)
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Root capture", Duration: "1m", Groups: groups,
		RuntimeSettings: fxRuntimeSampledCaptureRow(),
	})
	if err != nil {
		t.Fatalf("root sampled capture on a mixed http+kafka scenario refused: %v", err)
	}
	test, err := server.runner.CreateTest(CreateTestRequest{Name: "Root capture run", Duration: "1m", ScenarioID: scenario.ID})
	if err != nil {
		t.Fatalf("CreateTest from the scenario: %v", err)
	}
	server.runner.mu.RLock()
	created := server.runner.tests[test.ID]
	httpDetail := created.Groups[0].script.Config.Results.MessageDetail
	kafkaDetail := created.Groups[1].script.Config.Results.MessageDetail
	server.runner.mu.RUnlock()
	if httpDetail == nil || httpDetail.Mode != "sampled" {
		t.Fatalf("HTTP group capture = %#v, want the root's sampled capture", httpDetail)
	}
	if kafkaDetail != nil && strings.EqualFold(kafkaDetail.Mode, "sampled") {
		t.Fatalf("Kafka group capture = %#v, want the root's sampled capture left out", kafkaDetail)
	}

	explicit := append([]CreateGroupEntry(nil), groups...)
	explicit[1].RuntimeSettings = fxRuntimeSampledCaptureRow()
	if _, err := server.runner.StoreScenario(CreateScenarioRequest{Name: "Group capture", Duration: "1m", Groups: explicit}); err == nil || !strings.Contains(err.Error(), "message_detail") {
		t.Fatalf("Kafka group row with sampled capture = %v, want it refused", err)
	}
}
