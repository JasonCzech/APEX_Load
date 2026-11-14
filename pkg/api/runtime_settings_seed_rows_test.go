package api

import (
	"reflect"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// errorHandlingSetsOnlyFlags reports whether a seeded error_handling section
// sets nothing but continue_on_error / snapshot_on_error.
func errorHandlingSetsOnlyFlags(eh *dsl.ErrorHandlingConfig) bool {
	if eh == nil {
		return false
	}
	rest := *eh
	rest.ContinueOnError = nil
	rest.SnapshotOnError = false
	return reflect.DeepEqual(rest, dsl.ErrorHandlingConfig{})
}

func seedRowScript() *dsl.Script {
	script := presetValidationScript()
	script.Config.ErrorHandling = dsl.ErrorHandlingConfig{MaxRetries: 3, RetryOn: []string{"5xx"}, RetryDelayMs: 200}
	return script
}

// TestFlagOnlyErrorHandlingSeedsKeepScriptRetryPolicy pins the starter
// templates and runtime profile presets whose error_handling sets only the two
// flags: they are partial rows, so applying one keeps each script's retry
// policy, and the row lists every other field it sets (it applies the same as
// the whole-section row everywhere else).
func TestFlagOnlyErrorHandlingSeedsKeepScriptRetryPolicy(t *testing.T) {
	rows := map[string]*RuntimeSettingsOverride{}
	for _, template := range loadModelTemplates() {
		rows["template "+template.ID] = template.Scenario.RuntimeSettings
	}
	for _, preset := range runtimeSettingsProfilePresets() {
		rows["preset "+preset.ID] = preset.RuntimeSettings
	}
	checked := 0
	for name, row := range rows {
		if row == nil || !errorHandlingSetsOnlyFlags(row.ErrorHandling) {
			continue
		}
		checked++
		t.Run(name, func(t *testing.T) {
			if len(row.OverrideFields) == 0 {
				t.Fatalf("flags-only error_handling seeded as a whole-section row: %+v", row.ErrorHandling)
			}
			partial := seedRowScript()
			if err := applyRuntimeOverrides(partial, cloneRuntimeSettingsOverride(row)); err != nil {
				t.Fatalf("apply partial row: %v", err)
			}
			got := partial.Config.ErrorHandling
			if got.MaxRetries != 3 || got.RetryDelayMs != 200 || !reflect.DeepEqual(got.RetryOn, []string{"5xx"}) {
				t.Fatalf("script retry policy not kept: %+v", got)
			}
			if got.SnapshotOnError != row.ErrorHandling.SnapshotOnError {
				t.Fatalf("snapshot_on_error = %v, want %v", got.SnapshotOnError, row.ErrorHandling.SnapshotOnError)
			}
			if row.ErrorHandling.ContinueOnError != nil && (got.ContinueOnError == nil || *got.ContinueOnError != *row.ErrorHandling.ContinueOnError) {
				t.Fatalf("continue_on_error = %v, want %v", got.ContinueOnError, *row.ErrorHandling.ContinueOnError)
			}

			whole := cloneRuntimeSettingsOverride(row)
			whole.OverrideFields = nil
			legacy := seedRowScript()
			if err := applyRuntimeOverrides(legacy, whole); err != nil {
				t.Fatalf("apply whole-section row: %v", err)
			}
			legacy.Config.ErrorHandling.MaxRetries = 3
			legacy.Config.ErrorHandling.RetryDelayMs = 200
			legacy.Config.ErrorHandling.RetryOn = []string{"5xx"}
			if !reflect.DeepEqual(partial.Config, legacy.Config) {
				t.Fatalf("partial row applies differently from the whole-section row outside the retry policy:\npartial %+v\nwhole   %+v", partial.Config, legacy.Config)
			}
		})
	}
	if checked == 0 {
		t.Fatal("no flags-only seed row found")
	}
}
