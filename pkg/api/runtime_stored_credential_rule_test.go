package api

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/scrub"
)

// storedRuleLiteralRows are stored runtime rows whose literal was legal under
// the rule it was written with and is a credential only under the current,
// wider rule.
var storedRuleLiteralRows = map[string]string{
	"lower-case vendor api key header":       `{"http":{"default_headers":{"x-rapidapi-key":"rapid-literal-value"}}}`,
	"header list subscription key":           `{"http":{"default_header_list":[{"name":"ocp-apim-subscription-key","value":"apim-literal-value"}]}}`,
	"jwt assertion header":                   `{"http":{"default_headers":{"X-JWT-Assertion":"assertion-literal"}}}`,
	"grpc subscription key metadata":         `{"grpc":{"metadata":{"ocp-apim-subscription-key":"grpc-literal-value"}}}`,
	"jms env-only abbreviation property":     `{"jms":{"properties":{"GITHUB_PAT":"pat-literal-value"}}}`,
	"kafka qualified key property":           `{"kafka":{"properties":{"license_key":"license-literal"}}}`,
	"pac url query credential":               `{"http":{"proxy_mode":"pac","proxy":{"pac_url":"https://pac.example.test/p.pac?access_token=abcdef1234567"}}}`,
	"credential-shaped http username":        `{"http":{"auth":{"username":"AKIAABCDEFGHIJKLMNOP"}}}`,
	"base url subscription key query":        `{"base_url":"https://api.example.test/v1?subscription-key=apim-literal-value"}`,
	"appium unlock key capability":           `{"appium":{"capabilities":{"appium:unlockKey":"1234"}}}`,
	"env qualified key name":                 `{"env":{"LICENSE_KEY":"license-literal"}}`,
	"env abbreviation name":                  `{"env":{"GITHUB_PAT":"pat-literal-value"}}`,
	"protocol url qualified key query param": `{"appium":{"server_url":"https://hub.example.test/wd/hub?subscription-key=hub-literal"}}`,
}

func decodeStoredRuleRow(t *testing.T, raw string) *RuntimeSettingsOverride {
	t.Helper()
	var row RuntimeSettingsOverride
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return &row
}

// Repairing a stored row drops the value of whatever it seals, so it reads
// the row by the rule the row was written under: a literal legal then is
// kept, while a new save or run seals it under the current rule.
func TestStoredRuntimeRowRepairKeepsLiteralsLegalWhenWritten(t *testing.T) {
	for name, raw := range storedRuleLiteralRows {
		t.Run(name, func(t *testing.T) {
			stored := decodeStoredRuleRow(t, raw)
			repaired, values, changed, err := protectStoredRuntimeOverrideSecrets("scenario-1", 0, nil, stored)
			if err != nil {
				t.Fatalf("repair: %v", err)
			}
			if changed || len(values) != 0 || !reflect.DeepEqual(repaired, stored) {
				got, _ := json.Marshal(repaired)
				t.Fatalf("repair changed=%v values=%d row=%s, want the stored literal kept", changed, len(values), got)
			}
			fresh, freshValues, err := protectRuntimeOverrideSecrets("scenario-1", 0, &dsl.Script{}, decodeStoredRuleRow(t, raw), false)
			if err != nil {
				t.Fatalf("new save: %v", err)
			}
			if len(freshValues) != 1 {
				got, _ := json.Marshal(fresh)
				t.Fatalf("new save sealed %d values (%s), want the literal sealed under the current rule", len(freshValues), got)
			}
		})
	}
}

// A literal the stored rule already classified is still repaired.
func TestStoredRuntimeRowRepairStillSealsLiteralsOfTheStoredRule(t *testing.T) {
	stored := decodeStoredRuleRow(t, `{"http":{"default_headers":{"X-API-Key":"stored-api-key"}},"grpc":{"metadata":{"authorization":"Bearer abc"}}}`)
	repaired, _, changed, err := protectStoredRuntimeOverrideSecrets("scenario-1", 0, nil, stored)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || !runtimeOverrideExactSecretPattern.MatchString(repaired.HTTP.DefaultHeaders["X-API-Key"]) ||
		!runtimeOverrideExactSecretPattern.MatchString(repaired.GRPC.Metadata["authorization"]) {
		got, _ := json.Marshal(repaired)
		t.Fatalf("repair = %s, want the stored-rule credentials sealed", got)
	}
}

// The form library hashes took before the current rule left those literals
// as they were, so a hash recorded then (a sync link's local hash, an import
// claim's intended hash) still matches after the upgrade; reads mask them
// under the current rule.
func TestStoredRuleLibraryHashFormKeepsLiteralsLegalWhenWritten(t *testing.T) {
	for name, raw := range storedRuleLiteralRows {
		t.Run(name, func(t *testing.T) {
			if name == "credential-shaped http username" {
				// Every read has always masked a credential-shaped username.
				return
			}
			stored := decodeStoredRuleRow(t, raw)
			if got := maskRuntimeSettingsUnderStoredRule(stored); !reflect.DeepEqual(got, stored) {
				encoded, _ := json.Marshal(got)
				t.Fatalf("stored-rule projection = %s, want %s unchanged", encoded, raw)
			}
			if strings.HasPrefix(name, "env ") {
				// Test and manifest reads keep the env key rule stored rows
				// were written under.
				return
			}
			read, _ := json.Marshal(maskRuntimeSettings(stored))
			editor, _ := json.Marshal(maskRuntimeSettingsForEditor(stored))
			if !strings.Contains(string(read), scrub.Redacted) || !strings.Contains(string(editor), scrub.Redacted) {
				t.Fatalf("read projection = %s, editor projection = %s, want the literal masked", read, editor)
			}
			scenario := &StoredScenario{ID: "scenario-1", Name: "Checkout", RuntimeSettings: stored}
			recorded := hashLibraryScenarioWith(scenario, maskStoredScenarioUnderStoredRule)
			if hashLibraryScenario(scenario) == recorded {
				t.Fatal("current library hash equals the earlier form; the literal is not masked on read")
			}
			if !libraryScenarioHashMatches(scenario, recorded) {
				t.Fatal("a link hash recorded under the earlier rule no longer matches the unchanged scenario")
			}
			var server *Server
			legacyRecovery := server.libraryScenarioRequestRecoveryHashWith(
				createScenarioRequestFromStored(maskStoredScenarioUnderStoredRule(scenario)), maskRuntimeSettingsUnderStoredRule)
			if !server.libraryScenarioRecoveryHashMatches(scenario, legacyRecovery) {
				t.Fatal("an import claim hash recorded under the earlier rule no longer matches the unchanged scenario")
			}
			edited := &StoredScenario{ID: "scenario-1", Name: "Checkout v2", RuntimeSettings: stored}
			if libraryScenarioHashMatches(edited, recorded) || server.libraryScenarioRecoveryHashMatches(edited, legacyRecovery) {
				t.Fatal("an edited scenario matches the recorded hash")
			}
		})
	}
}
