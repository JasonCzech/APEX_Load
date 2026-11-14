package api

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// runtimeOverrideZeroLeafKind names the zero value the partial apply copies for
// a listed leaf whose row carries no value: Go's omitempty drops 0, false, ""
// and empty lists or maps on store while override_fields keeps the path, so the
// dashboard reads that listed-without-value path as this zero
// (dashboard/src/components/runtimeOverrideZeroLeaves.json).
func runtimeOverrideZeroLeafKind(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Bool:
		return "bool"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "number"
	case reflect.String:
		return "string"
	case reflect.Slice, reflect.Array:
		return "list"
	case reflect.Map:
		return "map"
	}
	return ""
}

// runtimeOverrideZeroLeaves lists every override path that names a plain (not
// pointer) leaf reached through value structs only. A listed pointer leaf with
// no value copies nil (not set), and a leaf under a pointer block that neither
// layer carries keeps the block absent (applyConfigOverrideField), so neither
// reads as an explicit zero.
func runtimeOverrideZeroLeaves(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	var walk func(prefix string, typ reflect.Type)
	walk = func(prefix string, typ reflect.Type) {
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			name := jsonTagName(field)
			if field.PkgPath != "" || name == "" {
				continue
			}
			path := prefix + "." + name
			if field.Type.Kind() == reflect.Pointer {
				continue
			}
			if field.Type.Kind() == reflect.Struct {
				walk(path, field.Type)
				continue
			}
			kind := runtimeOverrideZeroLeafKind(field.Type)
			if kind == "" {
				t.Fatalf("%s: unhandled leaf type %s", path, field.Type)
			}
			out[path] = kind
		}
	}
	cfgType := reflect.TypeOf(dsl.ScriptConfig{})
	for section := range allowedScriptConfigOverrideSections {
		field, ok := findStructFieldByJSONTag(cfgType, section)
		if !ok {
			t.Fatalf("dsl.ScriptConfig has no %q section", section)
		}
		switch {
		case field.Type.Kind() == reflect.Pointer:
			continue
		case field.Type.Kind() == reflect.Struct:
			walk(section, field.Type)
		default:
			out[section] = runtimeOverrideZeroLeafKind(field.Type)
		}
	}
	walk("java_vuser", reflect.TypeOf(RuntimeJavaVuserOverride{}))
	for path := range out {
		if canonical, err := normalizeOneRuntimeOverrideField(path); err != nil || canonical != path {
			t.Fatalf("zero leaf %q does not normalize to itself: %q, %v", path, canonical, err)
		}
	}
	return out
}

// TestRuntimeOverrideZeroLeavesFixtureIsFresh keeps the dashboard's zero-leaf
// table equal to the Go types. Set APEXLOAD_UPDATE_RUNTIME_OVERRIDE_FIXTURES=1
// to rewrite it.
func TestRuntimeOverrideZeroLeavesFixtureIsFresh(t *testing.T) {
	leaves := runtimeOverrideZeroLeaves(t)
	for _, want := range []struct{ path, kind string }{
		{"error_handling.max_retries", "number"},
		{"web_runtime.data_formatting.auto_detect", "bool"},
		{"http.default_header_list", "list"},
		{"kafka.mock", "bool"},
		{"grpc.timeout_ms", "number"},
		{"java_vuser.startup_timeout_ms", "number"},
		{"base_url", "string"},
	} {
		if leaves[want.path] != want.kind {
			t.Errorf("zero leaf %s = %q, want %q", want.path, leaves[want.path], want.kind)
		}
	}
	for _, pointer := range []string{"http.keep_alive", "error_handling.continue_on_error", "soap.fault_handling.fail_on_fault", "kafka.oauth.token_url", "browser_emulation.mode", "java_vuser.use_xbootclasspath"} {
		if _, ok := leaves[pointer]; ok {
			t.Errorf("%s is reached through a pointer and must not read as an explicit zero", pointer)
		}
	}
	encoded, err := json.MarshalIndent(leaves, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	encoded = append(encoded, '\n')
	writeOrCompareRuntimeOverrideFixture(t, "runtimeOverrideZeroLeaves.json", encoded)
}

func writeOrCompareRuntimeOverrideFixture(t *testing.T, name string, encoded []byte) {
	t.Helper()
	path := filepath.Join("..", "..", "dashboard", "src", "components", name)
	if os.Getenv("APEXLOAD_UPDATE_RUNTIME_OVERRIDE_FIXTURES") == "1" {
		if err := os.WriteFile(path, encoded, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v (set APEXLOAD_UPDATE_RUNTIME_OVERRIDE_FIXTURES=1 to write it)", path, err)
	}
	if !bytes.Equal(current, encoded) {
		t.Fatalf("%s is stale; set APEXLOAD_UPDATE_RUNTIME_OVERRIDE_FIXTURES=1 and rerun", path)
	}
}
