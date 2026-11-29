package api

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// runtimeOverrideProbe builds a RuntimeSettingsOverride holding value at the
// catalog path, plus the activation fields that make a section's username a
// credential (an auth type or a password beside it).
func runtimeOverrideProbe(t *testing.T, catalogPath string, value any, activate bool) *RuntimeSettingsOverride {
	t.Helper()
	root := map[string]any{}
	if activate {
		root = map[string]any{
			"http":      map[string]any{"auth": map[string]any{"type": "basic"}},
			"soap":      map[string]any{"ws_security": map[string]any{"username_token": map[string]any{"password_type": "PasswordText"}}},
			"kafka":     map[string]any{"sasl_mechanism": "PLAIN"},
			"jms":       map[string]any{"password": "probe-password"},
			"network":   map[string]any{"password": "probe-password"},
			"appium":    map[string]any{},
			"eventhubs": map[string]any{},
		}
	}
	setJSONPath(root, runtimeOverrideJSONPath(catalogPath), value)
	raw, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	var override RuntimeSettingsOverride
	if err := json.Unmarshal(raw, &override); err != nil {
		t.Fatalf("%s: %v", catalogPath, err)
	}
	return &override
}

func runtimeOverrideJSONPath(catalogPath string) []string {
	parts := strings.Split(strings.TrimPrefix(catalogPath, "config."), ".")
	if parts[0] == "browser" {
		parts[0] = "browser_config"
	}
	return parts
}

func setJSONPath(root map[string]any, parts []string, value any) {
	node := root
	for _, part := range parts[:len(parts)-1] {
		next, ok := node[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			node[part] = next
		}
		node = next
	}
	node[parts[len(parts)-1]] = value
}

func getJSONPath(t *testing.T, override *RuntimeSettingsOverride, parts []string) any {
	t.Helper()
	raw, err := json.Marshal(override)
	if err != nil {
		t.Fatal(err)
	}
	var node any
	if err := json.Unmarshal(raw, &node); err != nil {
		t.Fatal(err)
	}
	for _, part := range parts {
		object, ok := node.(map[string]any)
		if !ok {
			return nil
		}
		node = object[part]
	}
	return node
}

// sealedByLifecycle reports whether protectRuntimeOverrideSecrets moves the
// probe value at the path into the secret store.
func sealedByLifecycle(t *testing.T, catalogPath string, value any, activate bool) bool {
	t.Helper()
	probe := runtimeOverrideProbe(t, catalogPath, value, activate)
	parts := runtimeOverrideJSONPath(catalogPath)
	before := getJSONPath(t, probe, parts)
	if before == nil {
		t.Fatalf("%s: probe value did not land in the override", catalogPath)
	}
	protected, _, err := protectRuntimeOverrideSecrets("scenario", 0, nil, probe, false)
	if err != nil || protected == nil {
		return false // refused, not sealed
	}
	after := getJSONPath(t, protected, parts)
	return !reflect.DeepEqual(before, after) && strings.Contains(sealedProbeJSON(t, after), "{{secret.")
}

func sealedProbeJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The catalog's sealed marker states what the runtime override lifecycle does
// with a typed value: every scenario-scoped string, list or map row is probed
// with a plain literal (sealed => always) and with credential-shaped values,
// alone and beside an active auth (sealed => conditional).
func TestConfigCatalogSealedMarkerMatchesRuntimeOverrideLifecycle(t *testing.T) {
	const plain = "plain-probe-value"
	const bearer = "Bearer probeToken1234567890abcdef"
	const userinfoURL = "https://probe-user:Hunter2Plain@probe.example.test/x"
	probes := 0
	for _, entry := range dsl.ConfigCatalogForFilter("", dsl.ConfigScopeScenario) {
		var plainValue any
		var shaped []any
		switch entry.Type {
		case dsl.ConfigFieldTypeString:
			plainValue, shaped = plain, []any{bearer, userinfoURL}
		case dsl.ConfigFieldTypeStringList:
			plainValue, shaped = []any{plain}, []any{[]any{userinfoURL}, []any{"probe-user:Hunter2Plain@probe.example.test:9092"}}
		case dsl.ConfigFieldTypeKeyValueMap, dsl.ConfigFieldTypeObject:
			if entry.Path == "config.transaction_sla.transactions" {
				plainValue = map[string]any{"probe": map[string]any{"threshold_ms": 500.0, "required_met_pct": 95.0}}
				shaped = nil
			} else {
				plainValue, shaped = map[string]any{"probe": plain}, []any{map[string]any{"Authorization": bearer}, map[string]any{"password": "Hunter2Plain"}}
			}
		default:
			continue // selects, numbers, booleans and object lists carry no sealed leaf of their own
		}
		probes++
		want := ""
		if sealedByLifecycle(t, entry.Path, plainValue, false) {
			want = dsl.ConfigSealedAlways
		} else {
			conditional := sealedByLifecycle(t, entry.Path, plainValue, true)
			for _, value := range shaped {
				conditional = conditional || sealedByLifecycle(t, entry.Path, value, false) || sealedByLifecycle(t, entry.Path, value, true)
			}
			if conditional {
				want = dsl.ConfigSealedConditional
			}
		}
		if entry.Sealed != want {
			t.Errorf("%s: catalog sealed=%q, lifecycle behaves as %q", entry.Path, entry.Sealed, want)
		}
	}
	if probes < 50 {
		t.Fatalf("probed only %d rows", probes)
	}
	// Rows outside the probe set never carry the marker.
	for _, entry := range dsl.ConfigCatalog() {
		switch entry.Type {
		case dsl.ConfigFieldTypeString, dsl.ConfigFieldTypeStringList, dsl.ConfigFieldTypeKeyValueMap, dsl.ConfigFieldTypeObject:
		default:
			if entry.Sealed != "" {
				t.Errorf("%s: %s row carries sealed=%q", entry.Path, entry.Type, entry.Sealed)
			}
		}
	}
}
