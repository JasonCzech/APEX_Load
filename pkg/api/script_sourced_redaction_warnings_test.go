package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

// oversizedRetainedCredentialScript carries one retained script credential
// larger than the engine's redaction matcher bound.
func oversizedRetainedCredentialScript(redact bool) *dsl.Script {
	pin := strings.Repeat("q", (16<<20)+1)
	return &dsl.Script{
		Name:     "oversized credential",
		Protocol: "http",
		Config:   dsl.ScriptConfig{Log: dsl.LogConfig{RedactRunEvidence: &redact}},
		Metadata: &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{
			Source:    "fixture",
			Preserved: map[string]any{dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve},
		}},
		Actions: []dsl.Action{{
			Name:       "verify",
			Type:       "POST",
			Method:     "POST",
			Target:     "https://api.example.test/verify",
			HeaderList: dsl.HeaderList{{Name: "Content-Type", Value: "application/json"}},
			Body:       `{"pin":"` + pin + `"}`,
			Metadata: map[string]any{
				dsl.ImportPreservedCredentialTargetsMetadataKey: []any{map[string]any{"field": "body", "pointer": "/pin"}},
			},
		}},
	}
}

func TestLocalRunShowsDroppedScriptSourcedRedactionOnTheLiveRun(t *testing.T) {
	runner := NewTestRunner(2, NewHub(), nil)
	t.Cleanup(runner.beginShutdown)
	run := &ManagedTest{
		ID:          "local-redaction-dropped",
		Name:        "Local redaction dropped",
		ProjectID:   storage.DefaultProjectID,
		Status:      "INITIALIZING",
		Duration:    time.Second,
		DurationStr: time.Second.String(),
		Groups:      []TestGroup{{Name: "checkout", VUsers: 1}, {Name: "browse", VUsers: 1}},
		TotalVUsers: 2,
		groupSpecs: []engine.GroupConfig{
			{Name: "checkout", Script: oversizedRetainedCredentialScript(true), VUsers: 1},
			{Name: "browse", Script: oversizedRetainedCredentialScript(false), VUsers: 1},
		},
	}
	runner.tests[run.ID] = run
	if _, err := runner.buildRunEngine(run, nil); err != nil {
		t.Fatalf("buildRunEngine: %v", err)
	}
	runner.mu.RLock()
	read := cloneManagedTestForReadLocked(run)
	runner.mu.RUnlock()
	encoded, err := json.Marshal(read)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"script_sourced_redaction_dropped_groups":["checkout"]`) {
		t.Fatalf("live run status does not name the dropped group: %s", encoded[:min(len(encoded), 400)])
	}
}

func TestDistributedArchiveMergesGeneratorRedactionDropsForRunGroupsOnly(t *testing.T) {
	var fromGenerator RunArchiveManifest
	if err := json.Unmarshal([]byte(`{"test_id":"run","script_sourced_redaction_dropped_groups":["checkout","not-in-run"]}`), &fromGenerator); err != nil {
		t.Fatal(err)
	}
	test := &ManagedTest{ID: "run", CreatedAt: time.Unix(1, 0), Groups: []TestGroup{{Name: "checkout"}, {Name: "browse"}}}
	bundles := []remoteArchiveBundle{
		{target: "gen-0:9090", manifest: fromGenerator},
		{target: "gen-1:9090", manifest: RunArchiveManifest{ScriptSourcedRedactionDroppedGroups: []string{"checkout"}}},
	}
	manifest := mergeRemoteArchiveManifest(nil, test, bundles, "COMPLETE", "", test.CreatedAt)
	if got := strings.Join(manifest.ScriptSourcedRedactionDroppedGroups, ","); got != "checkout" {
		t.Fatalf("merged dropped groups = %q, want the run's own group once", got)
	}
}
