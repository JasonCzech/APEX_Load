package storage

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// partialRuntimeOverrideRow is a partial runtime override row as the
// controller stores it: override_fields in the order the editor wrote them,
// an empty protocol section that is present (an explicit "use defaults"),
// and explicit false and zero leaves that must not read back as unset.
const partialRuntimeOverrideRow = `{"http":{"follow_redirects":false,"max_retries":0,"request_timeout_ms":5000},"kafka":{},"override_fields":["http.request_timeout_ms","kafka","http.follow_redirects","http.max_retries"]}`

func canonicalRowJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode stored row: %v", err)
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode stored row: %v", err)
	}
	canonical, err := json.Marshal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	return canonical
}

func partialRuntimeOverrideRowValue(t *testing.T) any {
	t.Helper()
	var row any
	if err := json.Unmarshal([]byte(partialRuntimeOverrideRow), &row); err != nil {
		t.Fatal(err)
	}
	return row
}

// checkPartialRuntimeOverrideRowsRoundTrip saves a partial row on a scenario
// root, a scenario group, a run and a plan entry (with its schema marker),
// reads each back and requires the same JSON.
func checkPartialRuntimeOverrideRowsRoundTrip(t *testing.T, store *SQLiteStore) {
	t.Helper()
	want := canonicalRowJSON(t, partialRuntimeOverrideRowValue(t))
	script := &dsl.Script{
		ID: "script-partial-row", Name: "Checkout", Protocol: "http", Version: "1.0",
		Config:  dsl.ScriptConfig{BaseURL: "https://example.com"},
		Actions: []dsl.Action{{Name: "Home", Type: "request", Method: "GET", Target: "/"}},
	}
	if err := store.SaveScript(script); err != nil {
		t.Fatalf("SaveScript: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	scenario := &Scenario{ID: "scn-partial-row", Name: "Partial rows", Duration: "1m", RuntimeSettings: partialRuntimeOverrideRowValue(t), CreatedAt: now}
	groups := []ScenarioScript{{Order: 0, ScriptID: script.ID, VUsers: 1, RuntimeSettings: partialRuntimeOverrideRowValue(t)}}
	if err := store.SaveScenario(scenario, groups); err != nil {
		t.Fatalf("SaveScenario: %v", err)
	}
	gotScenario, gotGroups, err := store.GetScenario(scenario.ID)
	if err != nil {
		t.Fatalf("GetScenario: %v", err)
	}
	if got := canonicalRowJSON(t, gotScenario.RuntimeSettings); !bytes.Equal(got, want) {
		t.Fatalf("scenario root row = %s, want %s", got, want)
	}
	if len(gotGroups) != 1 {
		t.Fatalf("got %d groups, want 1", len(gotGroups))
	}
	if got := canonicalRowJSON(t, gotGroups[0].RuntimeSettings); !bytes.Equal(got, want) {
		t.Fatalf("scenario group row = %s, want %s", got, want)
	}

	run := &TestRecord{
		ID: "33333333-3333-4333-8333-333333333333", Name: "partial run", Status: "QUEUED", ProjectID: DefaultProjectID,
		ScenarioID: scenario.ID, StartTime: now, RuntimeSettings: partialRuntimeOverrideRowValue(t),
		Groups: []map[string]any{{"script_id": script.ID, "runtime_settings": partialRuntimeOverrideRowValue(t)}},
	}
	if err := store.SaveTest(run); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	gotRun, err := store.GetTest(run.ID)
	if err != nil {
		t.Fatalf("GetTest: %v", err)
	}
	if got := canonicalRowJSON(t, gotRun.RuntimeSettings); !bytes.Equal(got, want) {
		t.Fatalf("run root row = %s, want %s", got, want)
	}
	runGroups, ok := gotRun.Groups.([]any)
	if !ok || len(runGroups) != 1 {
		t.Fatalf("run groups = %#v", gotRun.Groups)
	}
	groupRow, _ := runGroups[0].(map[string]any)
	if got := canonicalRowJSON(t, groupRow["runtime_settings"]); !bytes.Equal(got, want) {
		t.Fatalf("run group row = %s, want %s", got, want)
	}

	const schema = 3
	plan := &ExecutionPlan{
		ID: "plan-partial-row", ProjectID: DefaultProjectID, Name: "Partial rows", RunMode: "sequential", CreatedAt: now, UpdatedAt: now,
		Entries: []ExecutionPlanEntry{{Order: 0, ScenarioID: scenario.ID, RuntimeOverrides: json.RawMessage(partialRuntimeOverrideRow), RuntimeOverridesSchema: schema}},
	}
	if err := store.SaveExecutionPlan(plan); err != nil {
		t.Fatalf("SaveExecutionPlan: %v", err)
	}
	gotPlan, err := store.GetExecutionPlan(plan.ID)
	if err != nil {
		t.Fatalf("GetExecutionPlan: %v", err)
	}
	if len(gotPlan.Entries) != 1 {
		t.Fatalf("got %d plan entries, want 1", len(gotPlan.Entries))
	}
	entry := gotPlan.Entries[0]
	if entry.RuntimeOverridesSchema != schema {
		t.Fatalf("plan entry schema marker = %d, want %d", entry.RuntimeOverridesSchema, schema)
	}
	if got := canonicalRowJSON(t, entry.RuntimeOverrides); !bytes.Equal(got, want) {
		t.Fatalf("plan entry row = %s, want %s", got, want)
	}
}

func TestPartialRuntimeOverrideRowsRoundTripThroughSQLite(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	checkPartialRuntimeOverrideRowsRoundTrip(t, store)
}
