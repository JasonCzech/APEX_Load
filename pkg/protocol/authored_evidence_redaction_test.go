package protocol

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/scrub"
)

func TestAuthoredEvidenceRedactorFollowsRunEvidenceSetting(t *testing.T) {
	const (
		literal  = "lit-authored-9301"
		platform = "platform-secret-9302"
	)
	full := func(value string) string { return "full(" + value + ")" }
	exact := func(value string) string { return strings.ReplaceAll(value, platform, "[SECRET]") }
	action := &Action{
		Headers:         map[string]string{"Authorization": "Bearer " + literal, "X-Trace": "t-" + literal},
		RedactedHeaders: map[string]string{"X-Api-Key": platform},
	}
	params := map[string]any{
		"password": literal,
		"api_key":  42,
		"nested":   map[string]any{"client_secret": literal, "note": literal, "token": []any{literal}},
		"list":     []any{literal, map[string]any{"secret": literal}},
		"strings":  []string{literal},
	}

	cases := []struct {
		name        string
		retain      bool
		wantHeaders map[string]string
		wantParams  map[string]any
	}{
		{
			name:   "setting on scrubs every authored value",
			retain: false,
			wantHeaders: map[string]string{
				"Authorization": scrub.Redacted,
				"X-Trace":       "full(t-" + literal + ")",
				"X-Api-Key":     scrub.Redacted,
			},
			wantParams: map[string]any{
				"password": scrub.Redacted,
				"api_key":  scrub.Redacted,
				"nested":   map[string]any{"client_secret": scrub.Redacted, "note": "full(" + literal + ")", "token": scrub.Redacted},
				"list":     []any{"full(" + literal + ")", map[string]any{"secret": scrub.Redacted}},
				"strings":  []string{"full(" + literal + ")"},
			},
		},
		{
			name:   "setting off keeps authored literals and masks exact platform values",
			retain: true,
			wantHeaders: map[string]string{
				"Authorization": "Bearer " + literal,
				"X-Trace":       "t-" + literal,
				"X-Api-Key":     scrub.Redacted,
			},
			wantParams: map[string]any{
				"password": literal,
				"api_key":  42,
				"nested":   map[string]any{"client_secret": literal, "note": literal, "token": []any{literal}},
				"list":     []any{literal, map[string]any{"secret": literal}},
				"strings":  []string{literal},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			redactor := AuthoredEvidenceRedactor{Retain: tc.retain, Full: full, Authored: exact}
			if got := redactor.Headers(action); !reflect.DeepEqual(got, tc.wantHeaders) {
				t.Fatalf("headers = %#v, want %#v", got, tc.wantHeaders)
			}
			if got := redactor.Params(nil, params); !reflect.DeepEqual(got, tc.wantParams) {
				t.Fatalf("params = %#v, want %#v", got, tc.wantParams)
			}
		})
	}
}

func TestAuthoredEvidenceRedactorPrefersRedactedParamsAndBoundsDepth(t *testing.T) {
	redactor := AuthoredEvidenceRedactor{Retain: true}
	got := redactor.Params(map[string]any{"q": "redacted"}, map[string]any{"q": "raw"})
	if !reflect.DeepEqual(got, map[string]any{"q": "redacted"}) {
		t.Fatalf("params = %#v, want the redacted copy", got)
	}
	if redactor.Params(nil, nil) != nil || redactor.Headers(nil) != nil || redactor.Headers(&Action{}) != nil {
		t.Fatal("empty input must produce nil")
	}
	var deep any = "leaf"
	for range maxAuthoredParamDepth + 2 {
		deep = []any{deep}
	}
	walked := redactor.Params(nil, map[string]any{"deep": deep})["deep"]
	for range maxAuthoredParamDepth + 1 {
		walked = walked.([]any)[0]
	}
	if walked != scrub.Redacted {
		t.Fatalf("value past the depth bound = %#v, want %q", walked, scrub.Redacted)
	}
}
