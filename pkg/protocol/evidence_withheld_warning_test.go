package protocol

import (
	"reflect"
	"testing"
)

// Evidence-withheld warning codes reach stored evidence without changing the
// adapter's map, once each, and other warning codes are left to the adapter.
func TestWithEvidenceWithheldWarningsCopiesAndDeduplicates(t *testing.T) {
	result := &Result{WarningCodes: []string{WarningBrowserHARUnavailableRuntimeSecrets, "browser_network_tasks_dropped", WarningBrowserScreenshotUnavailableRuntimeSecrets}}
	if got := WithEvidenceWithheldWarnings(nil, result); !reflect.DeepEqual(got["warnings"], []string{WarningBrowserHARUnavailableRuntimeSecrets, WarningBrowserScreenshotUnavailableRuntimeSecrets}) {
		t.Fatalf("nil evidence: %v", got)
	}
	source := map[string]any{"aura_actions": 1, "warnings": []any{WarningBrowserHARUnavailableRuntimeSecrets}}
	got := WithEvidenceWithheldWarnings(source, result)
	if !reflect.DeepEqual(got["warnings"], []string{WarningBrowserHARUnavailableRuntimeSecrets, WarningBrowserScreenshotUnavailableRuntimeSecrets}) || got["aura_actions"] != 1 {
		t.Fatalf("merged evidence: %v", got)
	}
	if len(source["warnings"].([]any)) != 1 {
		t.Fatalf("source map changed: %v", source)
	}
	if got := WithEvidenceWithheldWarnings(nil, &Result{WarningCodes: []string{"browser_network_tasks_dropped"}}); got != nil {
		t.Fatalf("unrelated warnings stored: %v", got)
	}
}
