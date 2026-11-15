package dsl

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func strPtr(v string) *string { return &v }
func intPtr(v int) *int       { return &v }

func TestParameterPatchFieldsMatchCatalogOverridable(t *testing.T) {
	catalog := ParameterCatalog()
	expectedOverridable := make(map[string]bool)
	for _, f := range catalog.Fields {
		if f.Overridable {
			expectedOverridable[f.Name] = true
		}
	}

	patchType := reflect.TypeOf(ParameterPatch{})
	paramType := reflect.TypeOf(Parameter{})
	actualTags := make(map[string]bool)

	for i := 0; i < patchType.NumField(); i++ {
		pf := patchType.Field(i)
		if !pf.IsExported() {
			continue
		}
		jsonName, _, _ := strings.Cut(pf.Tag.Get("json"), ",")
		if jsonName == "" || jsonName == "-" {
			t.Fatalf("exported ParameterPatch field %s lacks json tag", pf.Name)
		}
		actualTags[jsonName] = true

		if pf.Type.Kind() != reflect.Pointer {
			t.Fatalf("ParameterPatch.%s must be a pointer, got %s", pf.Name, pf.Type)
		}
		paramField, ok := paramType.FieldByName(pf.Name)
		if !ok {
			t.Fatalf("ParameterPatch field %s missing on Parameter", pf.Name)
		}
		wantElem := paramField.Type
		if paramField.Type.Kind() == reflect.Pointer {
			// Seed is *int64 on both ParameterPatch and Parameter.
			wantElem = paramField.Type.Elem()
		}
		if pf.Type.Elem() != wantElem {
			t.Fatalf("ParameterPatch.%s points to %s, want %s (Parameter.%s is %s)", pf.Name, pf.Type.Elem(), wantElem, paramField.Name, paramField.Type)
		}
	}

	if !reflect.DeepEqual(actualTags, expectedOverridable) {
		t.Fatalf("ParameterPatch fields %v != catalog overridable fields %v", actualTags, expectedOverridable)
	}
}

func TestParameterPatchJSONNullAndAbsentInherit(t *testing.T) {
	var p ParameterPatch
	if err := json.Unmarshal([]byte(`{"min":null,"max":0}`), &p); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if p.Min != nil {
		t.Fatalf("expected Min == nil on JSON null, got %d", *p.Min)
	}
	if p.Max == nil || *p.Max != 0 {
		t.Fatalf("expected *Max == 0, got %v", p.Max)
	}
	if fields := p.Fields(); !slices.Equal(fields, []string{"max"}) {
		t.Fatalf("Fields() = %v, want [max]", fields)
	}
	if p.IsEmpty() {
		t.Fatalf("expected IsEmpty() == false")
	}

	encoded, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(encoded) != `{"max":0}` {
		t.Fatalf("marshal = %s, want {\"max\":0}", string(encoded))
	}

	// Null object and empty object both yield empty patches.
	var empty ParameterPatch
	if err := json.Unmarshal([]byte(`null`), &empty); err != nil {
		t.Fatalf("unmarshal null: %v", err)
	}
	if !empty.IsEmpty() {
		t.Fatalf("expected null unmarshal IsEmpty() == true")
	}

	// Case-variant keys (e.g. "Min") must be rejected cleanly and never populate lowercase fields.
	var caseVariant ParameterPatch
	if err := json.Unmarshal([]byte(`{"Min":5}`), &caseVariant); err != nil {
		t.Fatalf("unmarshal case variant: %v", err)
	}
	if caseVariant.Min != nil {
		t.Fatalf("expected Min == nil for rejected key Min, got %d", *caseVariant.Min)
	}
	if rej := caseVariant.Rejected(); !slices.Equal(rej, []string{"Min"}) {
		t.Fatalf("Rejected() = %v, want [Min]", rej)
	}

	// Non-object fails with JSON error.
	var bad ParameterPatch
	if err := json.Unmarshal([]byte(`[1,2]`), &bad); err == nil {
		t.Fatalf("expected error unmarshalling array into ParameterPatch")
	}
}

func TestApplyParameterPatchesIssues(t *testing.T) {
	input := []Parameter{
		{Name: "user", Type: "list", Values: []string{"a"}},
		{Name: "id", Type: "uuid"},
	}

	var typePatch ParameterPatch
	if err := json.Unmarshal([]byte(`{"type":"file","colour":"red"}`), &typePatch); err != nil {
		t.Fatalf("unmarshal typePatch: %v", err)
	}

	patches := map[string]ParameterPatch{
		"USER": {Selection: strPtr("random")},
		"gone": {Selection: strPtr("unique")},
		"id":   {Min: intPtr(1)},
	}
	patched, issues := ApplyParameterPatches(input, patches)
	if patched[0].Selection != "random" {
		t.Fatalf("patched[0].Selection = %q, want random", patched[0].Selection)
	}
	if input[0].Selection != "" {
		t.Fatalf("input mutated: input[0].Selection = %q", input[0].Selection)
	}

	_, typeIssues := ApplyParameterPatches(input, map[string]ParameterPatch{
		"user": typePatch,
	})
	allIssues := append(issues, typeIssues...)

	findIssue := func(param, code string) (ParameterPatchIssue, bool) {
		for _, iss := range allIssues {
			if iss.Parameter == param && iss.Code == code {
				return iss, true
			}
		}
		return ParameterPatchIssue{}, false
	}
	if iss, ok := findIssue("gone", ParameterPatchUnknownParameter); !ok || iss.Parameter != "gone" {
		t.Fatalf("missing unknown_parameter issue for gone: %+v", allIssues)
	}
	if iss, ok := findIssue("id", ParameterPatchFieldNotApplicable); !ok || iss.Field != "min" {
		t.Fatalf("missing field_not_applicable_to_type issue for id.min: %+v", allIssues)
	}
	if iss, ok := findIssue("user", ParameterPatchFieldNotOverridable); !ok || iss.Field != "type" {
		t.Fatalf("missing field_not_overridable issue for user.type: %+v", allIssues)
	}
	if iss, ok := findIssue("user", ParameterPatchUnknownField); !ok || iss.Field != "colour" {
		t.Fatalf("missing unknown_field issue for user.colour: %+v", allIssues)
	}

	// Duplicate keys folding to the same parameter.
	_, dupIssues := ApplyParameterPatches(input, map[string]ParameterPatch{
		"user":  {Selection: strPtr("random")},
		" USER": {Selection: strPtr("unique")},
	})
	if _, ok := findIssueIn(dupIssues, "user", ParameterPatchDuplicateParameter); !ok {
		t.Fatalf("expected duplicate_parameter issue, got %+v", dupIssues)
	}
}

func findIssueIn(issues []ParameterPatchIssue, param, code string) (ParameterPatchIssue, bool) {
	for _, iss := range issues {
		if iss.Parameter == param && iss.Code == code {
			return iss, true
		}
	}
	return ParameterPatchIssue{}, false
}

func TestApplyParameterPatchLayersRecordsWinningLayer(t *testing.T) {
	seed := int64(42)
	input := []Parameter{
		{Name: "user", Type: "list", Values: []string{"a", "b"}, Seed: &seed},
	}
	newVals := []string{"c", "d"}
	layers := []ParameterPatchLayer{
		{
			Name: "scenario",
			Patches: map[string]ParameterPatch{
				"USER": {
					Selection: strPtr("random"),
					Update:    strPtr("once"),
					Values:    &newVals,
				},
			},
		},
		{
			Name: "run",
			Patches: map[string]ParameterPatch{
				"user": {
					Selection: strPtr("unique"),
				},
			},
		},
	}

	res := ApplyParameterPatchLayers(input, layers)
	if len(res.Issues) != 0 {
		t.Fatalf("unexpected issues: %+v", res.Issues)
	}
	if res.Parameters[0].Selection != "unique" {
		t.Fatalf("Selection = %q, want unique", res.Parameters[0].Selection)
	}
	if res.Parameters[0].Update != "once" {
		t.Fatalf("Update = %q, want once", res.Parameters[0].Update)
	}
	if !slices.Equal(res.Parameters[0].Values, []string{"c", "d"}) {
		t.Fatalf("Values = %v, want [c d]", res.Parameters[0].Values)
	}

	wantSources := map[string]string{
		"selection": "run",
		"update":    "scenario",
		"values":    "scenario",
	}
	if !reflect.DeepEqual(res.Sources["user"], wantSources) {
		t.Fatalf("Sources[user] = %v, want %v", res.Sources["user"], wantSources)
	}
	mergedUser := res.Merged["user"]
	if mergedUser.Selection == nil || *mergedUser.Selection != "unique" || mergedUser.Update == nil || *mergedUser.Update != "once" {
		t.Fatalf("Merged[user] = %+v, unexpected", mergedUser)
	}

	// Mutating output or original slices must not alias across input, layers, or result.
	res.Parameters[0].Values[0] = "mutated"
	*res.Parameters[0].Seed = 99
	if input[0].Values[0] != "a" || *input[0].Seed != 42 {
		t.Fatalf("input mutated by modifying output")
	}
	if newVals[0] != "c" || (*res.Merged["user"].Values)[0] != "c" {
		t.Fatalf("layer or Merged values aliased output")
	}

	// CloneParameterPatches must handle nil, empty map, and deep-copy values.
	if CloneParameterPatches(nil) != nil {
		t.Fatalf("expected nil -> nil")
	}
	emptyCloned := CloneParameterPatches(map[string]ParameterPatch{})
	if emptyCloned == nil || len(emptyCloned) != 0 {
		t.Fatalf("expected empty non-nil map")
	}
	cloned := CloneParameterPatches(res.Merged)
	(*cloned["user"].Values)[0] = "cloned_mut"
	if (*res.Merged["user"].Values)[0] != "c" {
		t.Fatalf("CloneParameterPatches aliased Values")
	}

	// No applied layers still returns non-nil empty maps.
	noop := ApplyParameterPatchLayers(input, nil)
	if noop.Merged == nil || noop.Sources == nil || len(noop.Merged) != 0 || len(noop.Sources) != 0 {
		t.Fatalf("expected non-nil empty maps on noop, got %+v", noop)
	}
}

func TestParameterPatchNullAndCaseRejectedKeys(t *testing.T) {
	var nullOnly ParameterPatch
	if err := json.Unmarshal([]byte(`{"type":null,"TYPE":null,"Selection":null,"unknown":null,"selection":"random"}`), &nullOnly); err != nil {
		t.Fatalf("unmarshal nullOnly: %v", err)
	}
	if len(nullOnly.Rejected()) != 0 {
		t.Fatalf("Rejected() = %v, want empty when unknown/non-overridable keys are null", nullOnly.Rejected())
	}
	if nullOnly.Selection == nil || *nullOnly.Selection != "random" {
		t.Fatalf("Selection = %v, want random", nullOnly.Selection)
	}
	if err := nullOnly.ValidateRejectedKeys(); err != nil {
		t.Fatalf("ValidateRejectedKeys(nullOnly) = %v, want nil", err)
	}

	var upperType ParameterPatch
	if err := json.Unmarshal([]byte(`{"TYPE":"file"}`), &upperType); err != nil {
		t.Fatalf("unmarshal upperType: %v", err)
	}
	if err := upperType.ValidateRejectedKeys(); err == nil || !strings.Contains(err.Error(), "TYPE cannot be overridden") {
		t.Fatalf("ValidateRejectedKeys(TYPE) = %v, want 'TYPE cannot be overridden'", err)
	}
	_, issues := ApplyParameterPatches([]Parameter{{Name: "user", Type: "list", Values: []string{"a"}}}, map[string]ParameterPatch{
		"user": upperType,
	})
	if iss, ok := findIssueIn(issues, "user", ParameterPatchFieldNotOverridable); !ok || iss.Field != "TYPE" {
		t.Fatalf("expected field_not_overridable for TYPE, got %+v", issues)
	}

	var bogus ParameterPatch
	if err := json.Unmarshal([]byte(`{"bogus":"x"}`), &bogus); err != nil {
		t.Fatalf("unmarshal bogus: %v", err)
	}
	if err := bogus.ValidateRejectedKeys(); err == nil || !strings.Contains(err.Error(), "bogus is not a parameter field") {
		t.Fatalf("ValidateRejectedKeys(bogus) = %v, want 'bogus is not a parameter field'", err)
	}
}
