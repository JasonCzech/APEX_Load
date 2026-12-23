package schemagen

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/jasonczech/apexload/pkg/dsl"
	appiumprotocol "github.com/jasonczech/apexload/pkg/protocol/appium"
)

// The schema's choices for config.appium.timing are the protocol's, and the
// schema and the Go validator agree on each value: an editor driven by the
// schema accepts what save accepts and refuses what it refuses.
func TestAppiumTimingSchemaMirrorsValidator(t *testing.T) {
	raw, err := GenerateSchema()
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	defs, _ := doc["$defs"].(map[string]any)
	timing, _ := defs["AppiumTimingConfig"].(map[string]any)
	properties, ok := timing["properties"].(map[string]any)
	if !ok {
		t.Fatal("missing AppiumTimingConfig.properties")
	}
	// The validator and the runtime trim and fold case, so the schema
	// accepts any case and surrounding space rather than an exact enum.
	for field, values := range map[string][]string{
		"settle": append([]string{""}, appiumprotocol.ConfigSettleModes...),
		"probe":  append([]string{""}, appiumprotocol.Probes...),
	} {
		prop, _ := properties[field].(map[string]any)
		if _, exact := prop["enum"]; exact {
			t.Fatalf("AppiumTimingConfig.%s keeps an exact-case enum: %v", field, prop)
		}
		if want := enumPattern(values, true, enumFoldSpace); prop["pattern"] != want {
			t.Fatalf("AppiumTimingConfig.%s pattern = %v, want %s", field, prop["pattern"], want)
		}
	}

	schema, err := compileGeneratedSchema(t)
	if err != nil {
		t.Fatal(err)
	}
	for _, timing := range []map[string]any{
		{"settle": "auto"}, {"settle": "stable"}, {"settle": "none"}, {"settle": "ready"}, {"settle": "sometimes"},
		{"settle": "Stable"}, {"settle": " none "}, {"settle": "AUTO\t"}, {"settle": "  "}, {"settle": "st able"}, {"settle": " Ready "},
		{"probe": "source"}, {"probe": "screenshot"}, {"probe": "pixels"},
		{"probe": "Screenshot"}, {"probe": " SOURCE "}, {"probe": " Pixels "},
		{"settle": "\vstable"}, {"settle": "\u00a0none"}, {"settle": "AUTO\u0085"}, {"probe": "SOURCE\u2003"}, {"settle": "St\u0130ble"},
		{"stable_ms": 0}, {"stable_ms": 500}, {"stable_ms": 60000}, {"stable_ms": 60001}, {"stable_ms": -1},
	} {
		scriptJSON, err := json.Marshal(map[string]any{
			"name": "Device", "protocol": "appium",
			"config": map[string]any{"appium": map[string]any{
				"server_url":   "http://127.0.0.1:4723",
				"capabilities": map[string]any{"platformName": "Android"},
				"timing":       timing,
			}},
			"actions": []any{map[string]any{"name": "Shot", "type": "appium_screenshot"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var script dsl.Script
		if err := json.Unmarshal(scriptJSON, &script); err != nil {
			t.Fatal(err)
		}
		var timingIssues []string
		for _, issue := range dsl.ValidateScriptIssues(&script) {
			if strings.Contains(issue, "config.appium.timing") {
				timingIssues = append(timingIssues, issue)
			}
		}
		instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(scriptJSON))
		if err != nil {
			t.Fatal(err)
		}
		schemaErr := schema.Validate(instance)
		if (len(timingIssues) == 0) != (schemaErr == nil) {
			t.Fatalf("timing %v: validator issues %v, schema error %v; they must agree", timing, timingIssues, schemaErr)
		}
	}
}
