package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// runtimeOverrideFieldPathVectors is testdata/runtime_override_field_paths.json.
func runtimeOverrideFieldPathVectors(t *testing.T) []struct{ Raw, Want string } {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "runtime_override_field_paths.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Paths []struct{ Raw, Want string } `json:"paths"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil || len(vectors.Paths) == 0 {
		t.Fatalf("decode override field path vectors: %v", err)
	}
	return vectors.Paths
}

// overridableConfigMapPaths lists the map-typed fields reachable through
// struct fields of each section an override may set.
func overridableConfigMapPaths() []string {
	var out []string
	var walk func(rt reflect.Type, prefix string)
	walk = func(rt reflect.Type, prefix string) {
		for i := 0; i < rt.NumField(); i++ {
			field := rt.Field(i)
			name := jsonTagName(field)
			if field.PkgPath != "" || name == "" || (prefix == "" && !allowedScriptConfigOverrideSections[name]) {
				continue
			}
			path := name
			if prefix != "" {
				path = prefix + "." + name
			}
			fieldType := field.Type
			for fieldType.Kind() == reflect.Pointer {
				fieldType = fieldType.Elem()
			}
			switch fieldType.Kind() {
			case reflect.Map:
				out = append(out, path)
			case reflect.Struct:
				walk(fieldType, path)
			}
		}
	}
	walk(reflect.TypeOf(dsl.ScriptConfig{}), "")
	return out
}

// The controller stores each shared vector's canonical path, and every
// map-typed override field has a vector with a mixed-case key, so apexctl's
// copy of the rule (checked against the same file) keeps map-key case
// wherever the controller does.
func TestRuntimeOverrideFieldPathVectorsMatchController(t *testing.T) {
	vectors := runtimeOverrideFieldPathVectors(t)
	for _, vector := range vectors {
		got, err := normalizeOneRuntimeOverrideField(vector.Raw)
		if err != nil || got != vector.Want {
			t.Errorf("normalizeOneRuntimeOverrideField(%q) = %q, %v; want %q", vector.Raw, got, err, vector.Want)
		}
	}
	mapPaths := overridableConfigMapPaths()
	if len(mapPaths) < 5 {
		t.Fatalf("found %d map-typed override fields: %v", len(mapPaths), mapPaths)
	}
	for _, mapPath := range mapPaths {
		covered := slices.ContainsFunc(vectors, func(vector struct{ Raw, Want string }) bool {
			key, ok := strings.CutPrefix(vector.Want, mapPath+".")
			return ok && key != strings.ToLower(key)
		})
		if !covered {
			t.Errorf("map field %s has no vector with a mixed-case key in testdata/runtime_override_field_paths.json", mapPath)
		}
	}
}
