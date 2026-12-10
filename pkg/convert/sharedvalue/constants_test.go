package sharedvalue

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestConstantParameterBindingHonorsColumnRowCounts(t *testing.T) {
	t.Parallel()

	// A 0-row column inside a 1-row CSV is not a constant binding.
	zeroRowScript := &dsl.Script{
		Name: "zero-col",
		DataSources: []dsl.DataSource{{
			Name:            "vars",
			Type:            "csv",
			FirstRowHeader:  true,
			InlineData:      "tenant,empty_col\nacme,\n",
			ColumnRowCounts: map[string]int{"tenant": 1, "empty_col": 0},
		}},
		Parameters: []dsl.Parameter{
			{Name: "tenant", Type: "file", DataSource: "vars", Column: "tenant"},
			{Name: "empty_col", Type: "file", DataSource: "vars", Column: "empty_col"},
		},
	}
	if binding, ok := constantParameterBinding(zeroRowScript, zeroRowScript.Parameters[0]); !ok || binding.value != "acme" {
		t.Fatalf("tenant binding = %+v/%v, want acme/true", binding, ok)
	}
	if binding, ok := constantParameterBinding(zeroRowScript, zeroRowScript.Parameters[1]); ok {
		t.Fatalf("empty_col binding = %+v/true, want false for 0-row column", binding)
	}

	// A 1-row column inside a multi-row jagged CSV qualifies and rewrites row 0 cleanly.
	jaggedScript := &dsl.Script{
		Name: "jagged-const",
		DataSources: []dsl.DataSource{{
			Name:            "merged",
			Type:            "csv",
			FirstRowHeader:  true,
			InlineData:      "username,env\nalice,staging\nbob,\ncarol,\n",
			ColumnRowCounts: map[string]int{"username": 3, "env": 1},
		}},
		Parameters: []dsl.Parameter{
			{Name: "username", Type: "file", DataSource: "merged", Column: "username"},
			{Name: "env", Type: "file", DataSource: "merged", Column: "env"},
		},
	}
	if _, ok := constantParameterBinding(jaggedScript, jaggedScript.Parameters[0]); ok {
		t.Fatal("3-row username column must not be classified as constant")
	}
	envBinding, ok := constantParameterBinding(jaggedScript, jaggedScript.Parameters[1])
	if !ok || envBinding.value != "staging" {
		t.Fatalf("env binding = %+v/%v, want staging/true", envBinding, ok)
	}
	before, changed := writeConstantBinding(jaggedScript, &jaggedScript.Parameters[1], envBinding, "production")
	if !changed || before != "staging" {
		t.Fatalf("writeConstantBinding = (%q, %v), want (staging, true)", before, changed)
	}
	if got, ok := constantParameterBinding(jaggedScript, jaggedScript.Parameters[1]); !ok || got.value != "production" {
		t.Fatalf("updated env binding = %+v/%v, want production/true", got, ok)
	}
}
