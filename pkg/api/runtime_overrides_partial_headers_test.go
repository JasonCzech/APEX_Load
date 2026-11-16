package api

import (
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/protocol/httpcontract"
)

// effectiveDefaultHeaders resolves the script's default headers the way the
// HTTP transport does: typed user_agent fills the map, then the ordered list
// shadows same-named map entries.
func effectiveDefaultHeaders(t *testing.T, script *dsl.Script) protocol.HeaderList {
	t.Helper()
	defaults := httpcontract.DefaultHeaders(map[string]any{
		"default_headers": script.Config.HTTP.DefaultHeaders,
		"user_agent":      script.Config.HTTP.UserAgent,
	})
	list := make(protocol.HeaderList, 0, len(script.Config.HTTP.DefaultHeaderList))
	for _, header := range script.Config.HTTP.DefaultHeaderList {
		list = append(list, protocol.HeaderEntry{Name: header.Name, Value: header.Value, Enabled: header.Enabled})
	}
	effective, issues := httpcontract.EffectiveAuthoredHeaderList(defaults, list, nil, nil)
	if len(issues) > 0 {
		t.Fatalf("effective header issues = %v (map=%v list=%v)", issues, script.Config.HTTP.DefaultHeaders, script.Config.HTTP.DefaultHeaderList)
	}
	return effective
}

func assertNoHeaderValidationIssues(t *testing.T, script *dsl.Script) {
	t.Helper()
	script.Config.BaseURL = "https://api.example.test"
	script.Actions = []dsl.Action{{Name: "get", Type: "GET", Method: "GET", Target: "/"}}
	if issues := dsl.ValidateScriptIssues(script); len(issues) > 0 {
		t.Fatalf("validation issues = %v", issues)
	}
}

func headerValuesNamed(headers protocol.HeaderList, name string) []string {
	var values []string
	for _, header := range headers {
		if strings.EqualFold(header.Name, name) {
			values = append(values, header.Value)
		}
	}
	return values
}

func TestPartialHeaderOverrideReplacesOrderedListEntry(t *testing.T) {
	script := &dsl.Script{Name: "s", Protocol: "http"}
	disabled := false
	script.Config.HTTP.DefaultHeaderList = dsl.HeaderList{
		{Name: "X-First", Value: "1"},
		{Name: "x-env", Value: "prod"},
		{Name: "X-ENV", Value: "old", Enabled: &disabled},
		{Name: "X-Last", Value: "2"},
	}
	overrides := &RuntimeSettingsOverride{
		OverrideFields: []string{"http.default_headers.X-Env"},
		HTTP:           &dsl.HTTPConfig{DefaultHeaders: map[string]string{"X-Env": "qa"}},
	}
	if err := applyRuntimeOverrides(script, overrides); err != nil {
		t.Fatalf("applyRuntimeOverrides: %v", err)
	}
	effective := effectiveDefaultHeaders(t, script)
	if got := headerValuesNamed(effective, "X-Env"); len(got) != 1 || got[0] != "qa" {
		t.Fatalf("X-Env values sent = %v, want exactly [qa]; list=%v map=%v", got, script.Config.HTTP.DefaultHeaderList, script.Config.HTTP.DefaultHeaders)
	}
	var order []string
	for _, header := range script.Config.HTTP.DefaultHeaderList {
		order = append(order, header.Name)
	}
	if strings.Join(order, ",") != "X-First,x-env,X-Last" {
		t.Fatalf("list order = %v, want the overridden entry kept in place and the duplicate dropped", order)
	}
	assertNoHeaderValidationIssues(t, script)
}

func TestPartialHeaderOverrideCaseVariantMapKeyReplaces(t *testing.T) {
	script := &dsl.Script{Name: "s", Protocol: "http"}
	script.Config.HTTP.DefaultHeaders = map[string]string{"Content-Type": "a", "X-Keep": "1"}
	overrides := &RuntimeSettingsOverride{
		OverrideFields: []string{"http.default_headers.content-type"},
		HTTP:           &dsl.HTTPConfig{DefaultHeaders: map[string]string{"content-type": "b"}},
	}
	if err := applyRuntimeOverrides(script, overrides); err != nil {
		t.Fatalf("applyRuntimeOverrides: %v", err)
	}
	effective := effectiveDefaultHeaders(t, script)
	if got := headerValuesNamed(effective, "Content-Type"); len(got) != 1 || got[0] != "b" {
		t.Fatalf("Content-Type values = %v, want exactly [b]; map=%v", got, script.Config.HTTP.DefaultHeaders)
	}
	if got := headerValuesNamed(effective, "X-Keep"); len(got) != 1 {
		t.Fatalf("unlisted header X-Keep = %v, want it kept", got)
	}
	assertNoHeaderValidationIssues(t, script)
}

func TestPartialHeaderOverrideWithoutValueRemovesHeaderFromBothForms(t *testing.T) {
	script := &dsl.Script{Name: "s", Protocol: "http"}
	script.Config.HTTP.DefaultHeaderList = dsl.HeaderList{{Name: "Authorization", Value: "Bearer script"}, {Name: "X-Keep", Value: "1"}}
	script.Config.HTTP.DefaultHeaders = map[string]string{"authorization": "legacy"}
	overrides := &RuntimeSettingsOverride{OverrideFields: []string{"http.default_headers.Authorization"}}
	if err := applyRuntimeOverrides(script, overrides); err != nil {
		t.Fatalf("applyRuntimeOverrides: %v", err)
	}
	effective := effectiveDefaultHeaders(t, script)
	if got := headerValuesNamed(effective, "Authorization"); len(got) != 0 {
		t.Fatalf("Authorization values = %v, want the header removed", got)
	}
	if got := headerValuesNamed(effective, "X-Keep"); len(got) != 1 {
		t.Fatalf("X-Keep = %v, want it kept", got)
	}
}

func TestPartialUserAgentOverrideWinsOverDefaultHeaderCopies(t *testing.T) {
	for name, configure := range map[string]func(*dsl.HTTPConfig){
		"ordered list": func(http *dsl.HTTPConfig) {
			http.DefaultHeaderList = dsl.HeaderList{{Name: "User-Agent", Value: "RecordedUA/1.0"}}
		},
		"legacy map": func(http *dsl.HTTPConfig) {
			http.DefaultHeaders = map[string]string{"user-agent": "RecordedUA/1.0"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			script := &dsl.Script{Name: "s", Protocol: "http"}
			configure(&script.Config.HTTP)
			overrides := &RuntimeSettingsOverride{
				OverrideFields: []string{"http.user_agent"},
				HTTP:           &dsl.HTTPConfig{UserAgent: "DebugUA/2.0"},
			}
			if err := applyRuntimeOverrides(script, overrides); err != nil {
				t.Fatalf("applyRuntimeOverrides: %v", err)
			}
			if got := headerValuesNamed(effectiveDefaultHeaders(t, script), "User-Agent"); len(got) != 1 || got[0] != "DebugUA/2.0" {
				t.Fatalf("User-Agent values = %v, want exactly [DebugUA/2.0]", got)
			}
		})
	}
}

func TestV1HTTPOverrideKeepsWholeSectionSemanticsForHeaders(t *testing.T) {
	script := &dsl.Script{Name: "s", Protocol: "http"}
	script.Config.HTTP.DefaultHeaderList = dsl.HeaderList{{Name: "X-Env", Value: "prod"}}
	overrides := &RuntimeSettingsOverride{
		HTTP: &dsl.HTTPConfig{DefaultHeaders: map[string]string{"X-Env": "qa"}},
	}
	if err := applyRuntimeOverrides(script, overrides); err != nil {
		t.Fatalf("applyRuntimeOverrides: %v", err)
	}
	if len(script.Config.HTTP.DefaultHeaderList) != 0 || script.Config.HTTP.DefaultHeaders["X-Env"] != "qa" {
		t.Fatalf("v1 http row: list=%v map=%v, want the whole section replaced", script.Config.HTTP.DefaultHeaderList, script.Config.HTTP.DefaultHeaders)
	}
}

// A whole default_headers map override carrying two case-variant keys of one
// header is ambiguous: both keys are kept (and any script copy of the header
// dropped, from the map and the ordered list alike) so script validation
// refuses the run naming the collision, instead of the keys deleting each
// other and the header silently disappearing.
func TestPartialWholeHeaderMapOverrideKeepsCaseVariantKeysForValidation(t *testing.T) {
	for _, withList := range []bool{false, true} {
		script := &dsl.Script{Name: "s", Protocol: "http"}
		script.Config.HTTP.DefaultHeaders = map[string]string{"X-ENV": "script", "X-Keep": "1"}
		if withList {
			script.Config.HTTP.DefaultHeaderList = dsl.HeaderList{{Name: "x-Env", Value: "listed"}}
		}
		overrides := &RuntimeSettingsOverride{
			OverrideFields: []string{"http.default_headers"},
			HTTP:           &dsl.HTTPConfig{DefaultHeaders: map[string]string{"X-Env": "a", "x-env": "b"}},
		}
		if err := applyRuntimeOverrides(script, overrides); err != nil {
			t.Fatalf("withList=%v applyRuntimeOverrides: %v", withList, err)
		}
		got := script.Config.HTTP.DefaultHeaders
		if got["X-Env"] != "a" || got["x-env"] != "b" {
			t.Fatalf("withList=%v map = %v, want both override keys kept", withList, got)
		}
		if _, ok := got["X-ENV"]; ok {
			t.Fatalf("withList=%v map = %v, want the script's copy dropped", withList, got)
		}
		if len(script.Config.HTTP.DefaultHeaderList) != 0 {
			t.Fatalf("withList=%v list = %v, want the script's listed copy dropped", withList, script.Config.HTTP.DefaultHeaderList)
		}
		script.Config.BaseURL = "https://api.example.test"
		script.Actions = []dsl.Action{{Name: "get", Type: "GET", Method: "GET", Target: "/"}}
		issues := strings.Join(dsl.ValidateScriptIssues(script), "; ")
		if !strings.Contains(issues, "config.http.default_headers") {
			t.Fatalf("withList=%v validation issues = %q, want the case-variant collision refused", withList, issues)
		}
	}
}
