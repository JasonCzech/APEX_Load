package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/scrub"
)

// The draft estimate returns its compiled groups like every other read of a
// run or scenario row: masked, so no sealed reserved name or stored literal
// credential reaches the caller.
func TestDraftEstimateMasksGroupRuntimeSettings(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-a", "A"))
	scenario, err := server.runner.StoreScenario(CreateScenarioRequest{
		Name: "Estimate", Duration: "1m", ScenarioMode: "vuser_driven",
		Groups: []CreateGroupEntry{{Name: "A", ScriptID: "script-a", VUsers: 1, RuntimeSettings: basicAuthRuntime("svc", "estimate-pw-1")}},
	})
	if err != nil {
		t.Fatalf("StoreScenario: %v", err)
	}
	estimate, err := server.runner.EstimateDraftCapacity(CreateTestRequest{ScenarioID: scenario.ID})
	if err != nil {
		t.Fatalf("EstimateDraftCapacity: %v", err)
	}
	encoded, err := json.Marshal(estimate)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), runtimeOverrideSecretPrefix) || strings.Contains(string(encoded), "estimate-pw-1") {
		t.Fatalf("estimate discloses the stored credential: %s", encoded)
	}
	if len(estimate.Groups) != 1 || estimate.Groups[0].RuntimeSettings == nil || estimate.Groups[0].RuntimeSettings.HTTP.Auth.Password != scrub.Redacted {
		t.Fatalf("estimate groups = %s, want the masked password", encoded)
	}
}
