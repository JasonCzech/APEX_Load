package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func fxRuntimeReviewGatedBrowserScript() *dsl.Script {
	return &dsl.Script{
		ID:       "reviewed-browser-js",
		Name:     "Reviewed browser JS",
		Protocol: "browser",
		Actions: []dsl.Action{
			{Name: "Open", Type: "browser_navigate", Target: "https://example.test"},
			{
				Name:     "Reviewed JavaScript",
				Type:     "browser_evaluate_js",
				Target:   "window.ready",
				Metadata: map[string]any{"review_required": true, "review_gate": "javascript"},
			},
		},
	}
}

func fxRuntimeReviewPolicyRow(t *testing.T) *RuntimeSettingsOverride {
	t.Helper()
	var row RuntimeSettingsOverride
	if err := json.Unmarshal([]byte(`{"browser_config":{"review_policy":{"allow_reviewed_javascript":true}},"override_fields":["browser.review_policy.allow_reviewed_javascript"]}`), &row); err != nil {
		t.Fatalf("decode override row: %v", err)
	}
	return &row
}

// The browser review policy is a runtime setting the catalog offers at
// scenario and run scope, so a group (or root) row that allows reviewed
// JavaScript unlocks the run compile, as it unlocks debug and replay. Without
// the row the gate still refuses the run.
func TestRunCompileHonorsABrowserReviewPolicyOverride(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.StoreScript(fxRuntimeReviewGatedBrowserScript())

	if _, _, err := runner.compileManagedTestGroupLocked(0, 1, CreateGroupEntry{Name: "browsers", ScriptID: "reviewed-browser-js", VUsers: 1}, nil, nil); err == nil || !strings.Contains(err.Error(), "allow_reviewed_javascript=true") {
		t.Fatalf("compile without the policy row = %v, want the review gate refusal", err)
	}

	group, _, err := runner.compileManagedTestGroupLocked(0, 1, CreateGroupEntry{
		Name: "browsers", ScriptID: "reviewed-browser-js", VUsers: 1,
		RuntimeSettings: fxRuntimeReviewPolicyRow(t),
	}, nil, nil)
	if err != nil {
		t.Fatalf("compile with a group review-policy row: %v", err)
	}
	if group.script == nil || !group.script.Config.Browser.ReviewPolicy.AllowReviewedJavaScript {
		t.Fatalf("compiled script must carry allow_reviewed_javascript=true, got %#v", group.script)
	}

	if _, _, err := runner.compileManagedTestGroupLocked(0, 1, CreateGroupEntry{Name: "browsers", ScriptID: "reviewed-browser-js", VUsers: 1}, fxRuntimeReviewPolicyRow(t), nil); err != nil {
		t.Fatalf("compile with a root review-policy row: %v", err)
	}
}
