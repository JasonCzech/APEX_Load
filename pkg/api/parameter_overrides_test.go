package api

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/scrub"
	"github.com/jasonczech/apexload/pkg/storage"
)

func patchStrPtr(v string) *string { return &v }
func patchIntPtr(v int) *int       { return &v }

func TestNormalizeParameterOverridesCapsAndKeys(t *testing.T) {
	if got, err := normalizeParameterOverrides("group[0]", map[string]dsl.ParameterPatch{}); err != nil || got != nil {
		t.Fatalf("empty map normalize = (%v, %v), want (nil, nil)", got, err)
	}

	tooMany := make(map[string]dsl.ParameterPatch, maxParameterOverridesPerGroup+1)
	for i := 0; i < maxParameterOverridesPerGroup+1; i++ {
		tooMany[fmt.Sprintf("p_%03d", i)] = dsl.ParameterPatch{Min: patchIntPtr(i)}
	}
	if _, err := normalizeParameterOverrides("group[0]", tooMany); err == nil || !strings.Contains(err.Error(), "at most 256") {
		t.Fatalf("257 params error = %v, want error containing 'at most 256'", err)
	}

	var decoded map[string]dsl.ParameterPatch
	if err := json.Unmarshal([]byte(`{"a":{},"b":{"min":1}}`), &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	cleaned, err := normalizeParameterOverrides("group[0]", decoded)
	if err != nil {
		t.Fatalf("normalizeParameterOverrides({a:{}, b:{min:1}}): %v", err)
	}
	if len(cleaned) != 1 || cleaned["b"].Min == nil || *cleaned["b"].Min != 1 {
		t.Fatalf("cleaned = %+v, want only b with min=1", cleaned)
	}
	if _, exists := cleaned["a"]; exists {
		t.Fatalf("expected empty patch for 'a' to be dropped: %+v", cleaned)
	}

	dup := map[string]dsl.ParameterPatch{
		"A": {Min: patchIntPtr(1)},
		"a": {Max: patchIntPtr(2)},
	}
	if _, err := normalizeParameterOverrides("group[0]", dup); err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Fatalf("duplicate key error = %v, want 'more than once'", err)
	}

	tooManyValues := make([]string, maxParameterOverrideValues+1)
	for i := range tooManyValues {
		tooManyValues[i] = "x"
	}
	if _, err := normalizeParameterOverrides("group[0]", map[string]dsl.ParameterPatch{
		"items": {Values: &tooManyValues},
	}); err == nil || !strings.Contains(err.Error(), "use a data pool for larger lists") {
		t.Fatalf("10001 values error = %v, want values limit error", err)
	}

	redactedValues := []string{"ok", "[REDACTED]"}
	if _, err := normalizeParameterOverrides("group[0]", map[string]dsl.ParameterPatch{
		"items": {Values: &redactedValues},
	}); err == nil || !strings.Contains(err.Error(), "masked placeholder") {
		t.Fatalf("redacted value error = %v, want masked placeholder error", err)
	}
}

func TestScenarioGroupParameterOverridesSurviveStoredRefRoundTrip(t *testing.T) {
	vals := []string{"alpha", "beta"}
	original := &StoredScenario{
		ID:       "scn-1",
		Name:     "Checkout",
		Duration: "1m",
		Scripts: []ScenarioScriptRef{
			{
				ScriptID: "script-1",
				Name:     "Buyers",
				VUsers:   10,
				ParameterOverrides: map[string]dsl.ParameterPatch{
					"user": {
						Selection: patchStrPtr("random"),
						Values:    &vals,
					},
				},
			},
		},
	}

	storageScripts := storedScenarioRefsToStorage(original)
	runner := NewTestRunner(1, NewHub(), nil)
	runner.mu.Lock()
	rebuilt := runner.buildStoredScenarioFromPartsLocked(&storage.Scenario{
		ID:       original.ID,
		Name:     original.Name,
		Duration: original.Duration,
	}, storageScripts, nil, nil)
	runner.mu.Unlock()

	if len(rebuilt.Scripts) != 1 {
		t.Fatalf("rebuilt script count = %d, want 1", len(rebuilt.Scripts))
	}
	if !reflect.DeepEqual(rebuilt.Scripts[0].ParameterOverrides, original.Scripts[0].ParameterOverrides) {
		t.Fatalf("rebuilt ParameterOverrides = %#v, want %#v", rebuilt.Scripts[0].ParameterOverrides, original.Scripts[0].ParameterOverrides)
	}

	cloned := cloneScenarioScriptRefs(rebuilt.Scripts)
	*cloned[0].ParameterOverrides["user"].Selection = "unique"
	(*cloned[0].ParameterOverrides["user"].Values)[0] = "mutated"
	cloned[0].ParameterOverrides["extra"] = dsl.ParameterPatch{Min: patchIntPtr(5)}

	if *rebuilt.Scripts[0].ParameterOverrides["user"].Selection != "random" {
		t.Fatalf("mutating clone Selection leaked into rebuilt ref: %q", *rebuilt.Scripts[0].ParameterOverrides["user"].Selection)
	}
	if (*rebuilt.Scripts[0].ParameterOverrides["user"].Values)[0] != "alpha" {
		t.Fatalf("mutating clone Values leaked into rebuilt ref: %v", *rebuilt.Scripts[0].ParameterOverrides["user"].Values)
	}
	if _, leaked := rebuilt.Scripts[0].ParameterOverrides["extra"]; leaked {
		t.Fatalf("mutating clone map keys leaked into rebuilt ref")
	}
}

func TestNormalizeParameterOverridesValidatesStringsAndRejectedKeys(t *testing.T) {
	var nullType map[string]dsl.ParameterPatch
	if err := json.Unmarshal([]byte(`{"user":{"type":null}}`), &nullType); err != nil {
		t.Fatalf("Unmarshal nullType: %v", err)
	}
	if cleaned, err := normalizeParameterOverrides("group[0]", nullType); err != nil || cleaned != nil {
		t.Fatalf("normalize null type = (%+v, %v), want (nil, nil)", cleaned, err)
	}

	var upperType map[string]dsl.ParameterPatch
	if err := json.Unmarshal([]byte(`{"user":{"TYPE":"file"}}`), &upperType); err != nil {
		t.Fatalf("Unmarshal upperType: %v", err)
	}
	if _, err := normalizeParameterOverrides("group[0]", upperType); err == nil || !strings.Contains(err.Error(), "TYPE cannot be overridden") {
		t.Fatalf("upperType error = %v, want TYPE cannot be overridden", err)
	}

	oversized := strings.Repeat("a", maxParameterOverrideStringBytes+1)
	if _, err := normalizeParameterOverrides("group[0]", map[string]dsl.ParameterPatch{
		"ts": {Format: patchStrPtr(oversized)},
	}); err == nil || !strings.Contains(err.Error(), "exceeds the") {
		t.Fatalf("oversized *string field error = %v, want size limit error", err)
	}
	if _, err := normalizeParameterOverrides("group[0]", map[string]dsl.ParameterPatch{
		"items": {Values: &[]string{oversized}},
	}); err == nil || !strings.Contains(err.Error(), "exceeds the") {
		t.Fatalf("oversized Values element error = %v, want size limit error", err)
	}

	atLimit := strings.Repeat("a", maxParameterOverrideStringBytes)
	if cleaned, err := normalizeParameterOverrides("group[0]", map[string]dsl.ParameterPatch{
		"ts": {Format: patchStrPtr(atLimit)},
	}); err != nil || cleaned["ts"].Format == nil || len(*cleaned["ts"].Format) != maxParameterOverrideStringBytes {
		t.Fatalf("at-limit *string field = (%+v, %v), want accepted", cleaned, err)
	}

	if _, err := normalizeParameterOverrides("group[0]", map[string]dsl.ParameterPatch{
		"ts": {Format: patchStrPtr("Bearer " + maskedScriptSecret)},
	}); err == nil || !strings.Contains(err.Error(), "masked placeholder") {
		t.Fatalf("masked *string field error = %v, want masked placeholder", err)
	}
	if _, err := normalizeParameterOverrides("group[0]", map[string]dsl.ParameterPatch{
		"items": {Values: &[]string{"prefix " + scrub.Redacted}},
	}); err == nil || !strings.Contains(err.Error(), "masked placeholder") {
		t.Fatalf("scrub.Redacted Values element error = %v, want masked placeholder", err)
	}
}
