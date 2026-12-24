package schemagen

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
)

// The schema accepts the device providers the validator accepts: every
// registered name and empty for the default, in any case and with
// surrounding ASCII space, since deviceprovider.Lookup trims those and folds
// ASCII case; a vertical tab, a no-break space or a non-ASCII letter that
// Unicode folds to an ASCII one ("İ" to "i") is refused by both.
func TestAppiumProviderSchemaMirrorsRegistry(t *testing.T) {
	raw, err := GenerateSchema()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), enumFoldKeyword) {
		t.Fatalf("the schema still carries the %s marker", enumFoldKeyword)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	defs, _ := doc["$defs"].(map[string]any)
	provider, _ := defs["AppiumProviderConfig"].(map[string]any)
	properties, _ := provider["properties"].(map[string]any)
	name, ok := properties["name"].(map[string]any)
	if !ok {
		t.Fatal("missing AppiumProviderConfig.properties.name")
	}
	if _, exact := name["enum"]; exact {
		t.Fatalf("AppiumProviderConfig.name keeps an exact-case enum: %v", name)
	}
	want := enumPattern(append([]string{""}, deviceprovider.Names()...), true, enumFoldSpace)
	if name["pattern"] != want {
		t.Fatalf("AppiumProviderConfig.name pattern = %v, want %s (deviceprovider.Names)", name["pattern"], want)
	}
	// An ECMA-262 validator reads the pattern too, so it must not depend on
	// what that dialect's \s means (it adds the vertical tab and Unicode
	// space).
	if strings.Contains(want, `\s`) {
		t.Fatalf("the pattern %s uses \\s, which an ECMA-262 validator widens", want)
	}

	schema, err := compileGeneratedSchema(t)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"generic", "local", "", "Local", " local ", "GENERIC", "  ", "devicefarm-x", "loc al", "local2",
		"\tlocal\r\n", "\flocal", "\vlocal", "local\v", "\u00a0local", "local\u00a0", "\u0085local", "\u2003local", "GENERİC", "generİc"} {
		_, lookupErr := deviceprovider.Lookup(value)
		script := map[string]any{
			"name": "Device", "protocol": "appium",
			"config":  map[string]any{"appium": map[string]any{"provider": map[string]any{"name": value}}},
			"actions": []any{map[string]any{"name": "Shot", "type": "appium_screenshot"}},
		}
		if schemaErr := schema.Validate(script); (schemaErr == nil) != (lookupErr == nil) {
			t.Fatalf("provider %q: schema error %v, Lookup error %v; they must agree", value, schemaErr, lookupErr)
		}
	}
	// Only ASCII space is trimmed: a vertical tab or a no-break space is a
	// different name.
	for _, value := range []string{"\vlocal", "local\u00a0"} {
		if _, err := deviceprovider.Lookup(value); err == nil {
			t.Fatalf("Lookup accepted %q", value)
		}
	}
}
