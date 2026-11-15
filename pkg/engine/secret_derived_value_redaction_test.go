package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

var secretDerivedRedactionModes = []struct {
	name       string
	redact     bool
	unredacted bool
}{
	{name: "setting-off", redact: false},
	{name: "setting-on", redact: true},
	{name: "unredacted-debug", unredacted: true},
}

func secretDerivedSliceScript(target, source string, length int, redact bool) *dsl.Script {
	return setRunEvidenceRedaction(&dsl.Script{
		Name: "derived", Protocol: scopeHTTPProtocol,
		Config: dsl.ScriptConfig{ErrorHandling: dsl.ErrorHandlingConfig{ContinueOnError: dsl.ContinueOnErrorValue(true)}},
		Actions: []dsl.Action{
			{Name: "Slice", Type: "source_parameter", Params: map[string]any{"function": "lr_save_var", "args": []any{source, fmt.Sprint(length), "0", "part"}}},
			{Name: "Get", Type: "GET", Target: target + "/p", Headers: map[string]string{"X-Api-Key": "{{var.part}}"}},
		},
	}, redact)
}

// A slice of a secret-store value is wholly derived from it: lr_save_var over
// {{secret.*}} sent in a sensitively named header stays hidden in every mode,
// including the unredacted debugger, while the same slice of a script literal
// follows config.log.redact_run_evidence (visible with it off).
func TestReplaySecretDerivedSourceVariableStaysRedacted(t *testing.T) {
	registerScriptRequestScope()
	const platformToken = "PLATTOKEN-AAAA-BBBB-CCCC-9931"
	const prefix = "PLATTOKEN-AAAA-BBBB"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	for _, mode := range secretDerivedRedactionModes {
		t.Run(mode.name, func(t *testing.T) {
			script := secretDerivedSliceScript(server.URL, "{{secret.tok}}", len(prefix), mode.redact)
			report, err := ReplayScript(context.Background(), script, platformDerivedReplayOptions("derived-"+mode.name, mode.unredacted, map[string]string{"tok": platformToken}))
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), prefix) {
				t.Fatalf("slice of a secret-store value published: %s", encoded)
			}
		})
	}

	const literal = "SCRIPTLIT-AAAA-BBBB-CCCC-4410"
	const literalPrefix = "SCRIPTLIT-AAAA-BBBB"
	script := secretDerivedSliceScript(server.URL, literal, len(literalPrefix), false)
	report, err := ReplayScript(context.Background(), script, platformDerivedReplayOptions("derived-literal", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), literalPrefix) {
		t.Fatalf("slice of a script literal hidden with redact_run_evidence off: %s", encoded)
	}
}

// lr_param_sprintf formats resolved values, as LoadRunner does: a precision
// slice of a secret-store value (%.Ns) is derived from it and stays hidden in
// every mode, while the same slice of a script literal follows
// config.log.redact_run_evidence (visible with it off).
func TestReplaySecretDerivedSprintfSliceStaysRedacted(t *testing.T) {
	registerScriptRequestScope()
	const platformToken = "PLATTOKEN-DDDD-EEEE-FFFF-9932"
	const prefix = "PLATTOKEN-DDDD-EEEE"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	sprintfScript := func(source string, redact bool) *dsl.Script {
		script := secretDerivedSliceScript(server.URL, source, 0, redact)
		script.Actions[0] = dsl.Action{Name: "Format", Type: "source_parameter", Params: map[string]any{"function": "lr_param_sprintf", "args": []any{"part", fmt.Sprintf("%%.%ds", len(prefix)), source}}}
		return script
	}
	for _, mode := range secretDerivedRedactionModes {
		t.Run(mode.name, func(t *testing.T) {
			report, err := ReplayScript(context.Background(), sprintfScript("{{secret.tok}}", mode.redact), platformDerivedReplayOptions("sprintf-"+mode.name, mode.unredacted, map[string]string{"tok": platformToken}))
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), prefix) {
				t.Fatalf("formatted slice of a secret-store value published: %s", encoded)
			}
		})
	}

	const literal = "SCRIPTLIT-DDDD-EEEE-FFFF-4411"
	const literalPrefix = "SCRIPTLIT-DDDD-EEEE"
	report, err := ReplayScript(context.Background(), sprintfScript(literal, false), platformDerivedReplayOptions("sprintf-literal", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), literalPrefix) || strings.Contains(string(encoded), literal) {
		t.Fatalf("formatted slice of a script literal not sent as the slice with redact_run_evidence off: %s", encoded)
	}
}

// lr_param_sprintf and web_convert_param register what they derive from an
// input carrying a secret-store value; from a literal they register nothing.
func TestSourceFormattingActionsRegisterSecretDerivedValues(t *testing.T) {
	const platform = "PLAT<FORM>&DERIVED-6612"
	config, err := WithSecretValueRedactionChecked(nil, []string{platform})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, variable string
		action         dsl.Action
		want           string
	}{
		{"sprintf slice", "part", dsl.Action{Type: "source_parameter", Params: map[string]any{"function": "lr_param_sprintf", "args": []any{"part", "id=%.12s", "{{var.tok}}"}}}, "id=PLAT<FORM>&D"},
		{"html conversion", "html", dsl.Action{Type: "source_parameter", Params: map[string]any{"function": "web_convert_param", "args": []any{"html", "SourceString={{var.tok}}", "SourceEncoding=PLAIN", "TargetEncoding=HTML"}}}, "PLAT&lt;FORM&gt;&amp;DERIVED-6612"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vu := &VUser{RedactionConfig: config, Script: &dsl.Script{Name: "derived"}, Variables: map[string]string{"tok": platform}}
			vu.handleSourceParameterAction(tc.action.Params["function"].(string), tc.action)
			if got := vu.Variables[tc.variable]; got != tc.want {
				t.Fatalf("%s = %q, want %q", tc.variable, got, tc.want)
			}
			if got := scrubRuntimeSecretText("value: "+tc.want, vu.RedactionConfig); strings.Contains(got, tc.want) {
				t.Fatalf("derived value not registered: %q", got)
			}

			literal := &VUser{RedactionConfig: config, Script: &dsl.Script{Name: "derived"}, Variables: map[string]string{"tok": "script-literal-value-77"}}
			literal.handleSourceParameterAction(tc.action.Params["function"].(string), tc.action)
			derived := literal.Variables[tc.variable]
			if got := scrubRuntimeSecretText(derived, literal.RedactionConfig); got != derived {
				t.Fatalf("value derived from a literal registered: %q", got)
			}
		})
	}
}

// Re-assigning a variable from a value that carries no platform value drops
// the earlier secret-derived registration, and a slice shorter than the
// minimum is never registered (it would shred unrelated evidence).
func TestSecretDerivedValueRegistrationIsBoundedAndReplaced(t *testing.T) {
	const platform = "PLATFORM-DERIVED-SOURCE-7781"
	config, err := WithSecretValueRedactionChecked(nil, []string{platform})
	if err != nil {
		t.Fatal(err)
	}
	vu := &VUser{RedactionConfig: config, Script: &dsl.Script{Name: "derived"}}
	vu.registerSecretDerivedValues("var:part", platform, []string{"PLATFORM-DER", "PLA"})
	if got := scrubRuntimeSecretText("key=PLATFORM-DER", vu.RedactionConfig); strings.Contains(got, "PLATFORM-DER") {
		t.Fatalf("secret-derived slice not registered: %q", got)
	}
	if got := scrubRuntimeSecretText("PLAN", vu.RedactionConfig); got != "PLAN" {
		t.Fatalf("short slice registered: %q", got)
	}
	vu.registerSecretDerivedValues("var:part", "plain-literal-value", []string{"plain-literal"})
	if got := scrubRuntimeSecretText("key=PLATFORM-DER", vu.RedactionConfig); !strings.Contains(got, "PLATFORM-DER") {
		t.Fatalf("stale secret-derived slice kept after re-assignment: %q", got)
	}
	if got := scrubRuntimeSecretText("plain-literal", vu.RedactionConfig); got != "plain-literal" {
		t.Fatalf("value derived from a literal registered: %q", got)
	}
}

// native_javascript outputs computed from an input that carried a secret-store
// value are registered as platform-managed; outputs from literal inputs are not.
func TestNativeJavaScriptOutputsFromSecretInputsAreRegistered(t *testing.T) {
	const platform = "PLATFORM-JS-INPUT-5521"
	config, err := WithSecretValueRedactionChecked(nil, []string{platform})
	if err != nil {
		t.Fatal(err)
	}
	vu := &VUser{RedactionConfig: config, Script: &dsl.Script{Name: "js"}, Variables: map[string]string{}}
	inputs, _ := json.Marshal(map[string]any{"token": platform})
	if err := vu.applyNativeJavaScriptOutput("out", inputs, json.RawMessage(`{"head":"PLATFORM-JS","n":7}`)); err != nil {
		t.Fatal(err)
	}
	if vu.Variables["out.head"] != "PLATFORM-JS" {
		t.Fatalf("output not merged: %v", vu.Variables)
	}
	if got := scrubRuntimeSecretText("X-Api-Key: PLATFORM-JS", vu.RedactionConfig); strings.Contains(got, "PLATFORM-JS") {
		t.Fatalf("output derived from a secret input not registered: %q", got)
	}

	literal := &VUser{RedactionConfig: config, Script: &dsl.Script{Name: "js"}, Variables: map[string]string{}}
	inputs, _ = json.Marshal(map[string]any{"token": "script-literal-input"})
	if err := literal.applyNativeJavaScriptOutput("out", inputs, json.RawMessage(`{"head":"script-literal"}`)); err != nil {
		t.Fatal(err)
	}
	if got := scrubRuntimeSecretText("script-literal", literal.RedactionConfig); got != "script-literal" {
		t.Fatalf("output from a literal input registered: %q", got)
	}
}

// A secret-store value holding a character JSON escapes (<, >, &, " or \)
// still marks the outputs as derived: the carrier check reads the resolved
// input strings, not their JSON encoding.
func TestNativeJavaScriptOutputsFromSecretInputsWithJSONEscapedCharactersAreRegistered(t *testing.T) {
	for _, platform := range []string{`PLAT<FORM>JS-INPUT-5521`, `PLAT"FORMJS-INPUT-5521`, `PLAT&FORMJS-INPUT-5521`, `PLAT\FORMJS-INPUT-5521`} {
		config, err := WithSecretValueRedactionChecked(nil, []string{platform})
		if err != nil {
			t.Fatal(err)
		}
		vu := &VUser{RedactionConfig: config, Script: &dsl.Script{Name: "js"}, Variables: map[string]string{}}
		inputs, _ := json.Marshal(map[string]any{"nested": map[string]any{"list": []any{"x", platform}}})
		if err := vu.applyNativeJavaScriptOutput("out", inputs, json.RawMessage(`{"head":"PLATDERIVEDXX"}`)); err != nil {
			t.Fatal(err)
		}
		if got := scrubRuntimeSecretText("X-Api-Key: PLATDERIVEDXX", vu.RedactionConfig); strings.Contains(got, "PLATDERIVEDXX") {
			t.Errorf("secret %q: output derived from a secret input not registered: %q", platform, got)
		}
	}
}
