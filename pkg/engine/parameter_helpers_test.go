package engine

import (
	"strconv"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func sourceParameterAction(function string, args ...any) dsl.Action {
	return dsl.Action{Type: "source_parameter", Name: function, Params: map[string]any{"function": function, "args": args}}
}

func TestWebParameterHelpers(t *testing.T) {
	vu := &VUser{Variables: map[string]string{"token": "abcdef", "day": "07/03/2026", "bad": "not a date"}}

	vu.handleSourceParameterAction("web_save_timestamp_param", sourceParameterAction("web_save_timestamp_param", "TS"))
	first := vu.Variables["ts"]
	if len(first) != 13 {
		t.Fatalf("timestamp = %q, want 13 digits", first)
	}
	time.Sleep(2 * time.Millisecond)
	vu.handleSourceParameterAction("web_save_timestamp_param", sourceParameterAction("web_save_timestamp_param", "TS"))
	firstValue, _ := strconv.ParseInt(first, 10, 64)
	second, _ := strconv.ParseInt(vu.Variables["ts"], 10, 64)
	if second <= firstValue {
		t.Fatalf("timestamps %d then %d, want a fresh value on each call", firstValue, second)
	}

	vu.handleSourceParameterAction("web_save_param_length", sourceParameterAction("web_save_param_length", "Token"))
	if got := vu.Variables["token_length"]; got != "6" {
		t.Fatalf("Token_Length = %q, want 6", got)
	}

	vu.Variables["city"] = "Málaga"
	codePage := sourceParameterAction("web_save_param_length", "City")
	codePage.Params["code_page"] = "windows-1252"
	vu.handleSourceParameterAction("web_save_param_length", codePage)
	if got := vu.Variables["city_length"]; got != "6" {
		t.Fatalf("City_Length = %q, want 6 Windows-1252 bytes", got)
	}

	convert := sourceParameterAction("web_convert_date_param", "Day", "SourceFormat=%d/%m/%Y", "TargetFormat=%Y-%m-%d")
	vu.handleSourceParameterAction("web_convert_date_param", convert)
	if got := vu.Variables["day"]; got != "2026-03-07" {
		t.Fatalf("Day = %q, want 2026-03-07", got)
	}
	vu.handleSourceParameterAction("web_convert_date_param", sourceParameterAction("web_convert_date_param", "Bad", "SourceFormat=%d/%m/%Y", "TargetFormat=%Y"))
	if got := vu.Variables["bad"]; got != "not a date" {
		t.Fatalf("an unparseable date must be left unchanged, got %q", got)
	}
}

// The format's specs come from the authored text: a parameter in the format
// that resolves to a value containing '%' (a URL-encoded correlated value) is
// literal text and never consumes an argument, while precision still slices
// the resolved argument and resolved argument bytes that look like a template
// are not resolved again.
func TestParamSprintfSpecsComeFromTheAuthoredFormat(t *testing.T) {
	for _, tc := range []struct {
		name, format string
		args         []any
		want         string
	}{
		{"encoded value in the format", "/a?x={{var.enc}}&id=%s", []any{"{{var.id}}"}, "/a?x=a%2Fb&id=42"},
		{"encoded value as an argument", "/a?x=%s&id=%s", []any{"{{var.enc}}", "{{var.id}}"}, "/a?x=a%2Fb&id=42"},
		{"precision slices the resolved value", "id=%.4s;%%", []any{"{{var.long}}"}, "id=ABCD;%"},
		{"resolved template text stays literal", "v=%s", []any{"{{var.tmpl}}"}, "v={{var.id}}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vu := &VUser{Variables: map[string]string{"enc": "a%2Fb", "id": "42", "long": "ABCDEFGH", "tmpl": "{{var.id}}"}}
			args := append([]any{"Out", tc.format}, tc.args...)
			vu.handleSourceParameterAction("lr_param_sprintf", sourceParameterAction("lr_param_sprintf", args...))
			if got := vu.Variables["out"]; got != tc.want {
				t.Fatalf("Out = %q, want %q", got, tc.want)
			}
		})
	}
}
