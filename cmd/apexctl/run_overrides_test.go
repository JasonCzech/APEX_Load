package main

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func writeRuntimeOverridesFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "overrides.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write overrides file: %v", err)
	}
	return path
}

func TestLoadRuntimeOverrides(t *testing.T) {
	const partial = `{"override_fields":["http.request_timeout_ms","think_time.type"],"http":{"request_timeout_ms":5000},"think_time":{"type":"none"},"pacing":{"type":"fixed"},"run_logic":{"iterations":3},"error_handling":{"continue_on_error":true},"log":{"level":"debug"},"soap":{"version":"1.2"},"env":{"REGION":"east"},"base_url":"https://preview.example.com"}`
	tests := []struct {
		name         string
		inline       string
		blankInline  bool   // --runtime-overrides given with inline as its (blank) value
		file         string // file content; "" means no file flag
		blankPath    bool   // --runtime-overrides-file given with a blank path
		stdin        string // --runtime-overrides-file - reading this
		missingFile  bool
		allowUnknown bool
		wantErr      string
		wantNotInErr []string
		wantNil      bool
		wantRaw      string
		wantUnknown  []string
		wantUnvalued []string
		wantFields   []string
		wantCredsLen int
	}{
		{name: "neither flag", wantNil: true},
		{name: "inline JSON", inline: partial, wantRaw: partial, wantFields: []string{"http.request_timeout_ms", "think_time.type"}},
		{name: "file", file: "{\n  \"override_fields\": [\"log.level\"],\n  \"log\": {\"level\": \"warn\"}\n}\n", wantRaw: `{"override_fields":["log.level"],"log":{"level":"warn"}}`, wantFields: []string{"log.level"}},
		{name: "legacy row without override_fields", inline: `{"http":{"request_timeout_ms":1}}`, wantRaw: `{"http":{"request_timeout_ms":1}}`},
		{name: "the build under test", inline: `{"override_fields":["appium.app.ref","appium.app.version","appium.app.build"],"appium":{"app":{"ref":"bs://c700","version":"4.2.0","build":"120"}}}`,
			wantRaw: `{"override_fields":["appium.app.ref","appium.app.version","appium.app.build"],"appium":{"app":{"ref":"bs://c700","version":"4.2.0","build":"120"}}}`, wantFields: []string{"appium.app.ref", "appium.app.version", "appium.app.build"}},
		{name: "invalid JSON", inline: `{"http":`, wantErr: "invalid --runtime-overrides"},
		{name: "invalid JSON in file", file: `{"http": nope}`, wantErr: "invalid --runtime-overrides-file"},
		{name: "wrong type", inline: `{"http":"fast"}`, wantErr: "http must be an object (got string)", wantNotInErr: []string{"Go struct", "cliRuntimeSettingsOverride", "cannot unmarshal"}},
		{name: "wrong type of a nested field", inline: `{"http":{"request_timeout_ms":"30s"}}`, wantErr: "http.request_timeout_ms must be a whole number (got string)", wantNotInErr: []string{"Go struct", "cliRuntimeSettingsOverride", "cannot unmarshal"}},
		{name: "invalid JSON names the offset", inline: `{"http": nope}`, wantErr: "not valid JSON at byte"},
		{name: "not an object", inline: `["http"]`, wantErr: "must be a JSON object"},
		{name: "null", inline: `null`, wantErr: "must be a JSON object"},
		{name: "trailing data", inline: `{} {}`, wantErr: "single JSON object"},
		// The controller ignores a field it does not know, so the run would
		// start without the override: every unknown path is refused.
		{name: "unknown top-level field", inline: `{"thinkTime":{"type":"none"}}`, wantErr: "fields this apexctl does not know: thinkTime"},
		{name: "unknown nested field", inline: `{"http":{"request_timeout":5000}}`, wantErr: "fields this apexctl does not know: http.request_timeout;"},
		{name: "every unknown field is listed with its path", inline: `{"override_fields":["think_time.type"],"thinktime":{"type":"none"},"think_time":{"typ":"none"},"redaction_rules":[{"patern":"x"}]}`, wantErr: "fields this apexctl does not know: redaction_rules.0.patern, think_time.typ, thinktime;"},
		{name: "field names match in any case, as the controller decodes them", inline: `{"Think_Time":{"Type":"none"}}`, wantRaw: `{"Think_Time":{"Type":"none"}}`},
		{name: "map keys are free", inline: `{"env":{"anything.goes":"x"},"kafka":{"properties":{"any.key":"v"}},"appium":{"capabilities":{"cloud:options":{"deep":{"x":1}}}}}`, wantRaw: `{"env":{"anything.goes":"x"},"kafka":{"properties":{"any.key":"v"}},"appium":{"capabilities":{"cloud:options":{"deep":{"x":1}}}}}`},
		{name: "unknown fields sent when allowed", allowUnknown: true, inline: `{"thinktime":{"type":"none"},"http":{"request_timeout":5000}}`, wantRaw: `{"thinktime":{"type":"none"},"http":{"request_timeout":5000}}`, wantUnknown: []string{"http.request_timeout", "thinktime"}},
		{name: "a listed field with no value is reported", inline: `{"override_fields":["think_time.type","http.request_timeout_ms","env.REGION","env"],"http":{"request_timeout_ms":5000},"env":{"REGION":""}}`, wantRaw: `{"override_fields":["think_time.type","http.request_timeout_ms","env.REGION","env"],"http":{"request_timeout_ms":5000},"env":{"REGION":""}}`, wantFields: []string{"think_time.type", "http.request_timeout_ms", "env.REGION", "env"}, wantUnvalued: []string{"think_time.type"}},
		// An env template has no fallback, so a listed env key needs its value
		// (the controller refuses the row on every write); "" clears it.
		{name: "a listed env key with no value is refused", inline: `{"override_fields":["env.REGION"],"env":{"region":"west"}}`, wantErr: `override_fields lists env.REGION but the runtime overrides give env no "REGION" entry; give the value (an empty string clears it)`},
		{name: "a listed field given under an alias has a value", inline: `{"override_fields":["browser_config.locale","run_logic.iterations"],"browser_config":{"locale":"fr-FR"},"iterations":2}`, wantRaw: `{"override_fields":["browser_config.locale","run_logic.iterations"],"browser_config":{"locale":"fr-FR"},"iterations":2}`, wantFields: []string{"browser_config.locale", "run_logic.iterations"}},
		{name: "UTF-8 byte-order mark", file: "\xEF\xBB\xBF{\"log\":{\"level\":\"info\"}}", wantRaw: `{"log":{"level":"info"}}`},
		{name: "UTF-16 file", file: "\xFF\xFE{\x00}\x00", wantErr: "save them as UTF-8"},
		{name: "UTF-16 big-endian file", file: "\xFE\xFF\x00{\x00}", wantErr: "save them as UTF-8"},
		{name: "oversize file", file: `{"env":{"A":"` + strings.Repeat("x", maxRuntimeOverridesBytes) + `"}}`, wantErr: "exceed"},
		{name: "oversize inline", inline: `{"env":{"A":"` + strings.Repeat("x", maxRuntimeOverridesBytes) + `"}}`, wantErr: "exceeds"},
		{name: "standard input", stdin: `{"log":{"level":"warn"}}`, wantRaw: `{"log":{"level":"warn"}}`},
		{name: "blank inline value", blankInline: true, inline: "  ", wantErr: "--runtime-overrides is empty"},
		{name: "empty inline value", blankInline: true, wantErr: "--runtime-overrides is empty"},
		{name: "blank file path", blankPath: true, wantErr: "--runtime-overrides-file needs a path"},
		{name: "blank inline value beside a file", blankInline: true, file: `{}`, wantErr: "not both"},
		{name: "missing file", missingFile: true, wantErr: "read --runtime-overrides-file"},
		{name: "both flags", inline: `{}`, file: `{}`, wantErr: "not both"},
		{name: "empty override field", inline: `{"override_fields":[" "]}`, wantErr: "override_fields cannot contain empty field paths"},
		{name: "reserved secret reference", inline: `{"env":{"TOKEN":"{{secret.APEX_RUNTIME_OVERRIDE_abc}}"}}`, wantErr: "reserved internal secret references"},
		{name: "reserved secret reference in an unknown field", inline: `{"later":"{{ secret.apex-runtime-override-x }}"}`, wantErr: "reserved internal secret references"},
		{name: "reserved secret reference in an unknown field that is allowed", allowUnknown: true, inline: `{"later":"{{ secret.apex-runtime-override-x }}"}`, wantErr: "reserved internal secret references"},
		{name: "project secret reference", inline: `{"http":{"auth":{"type":"basic","username":"svc-account","password":"{{secret.SVC_PASSWORD}}"}}}`, wantRaw: `{"http":{"auth":{"type":"basic","username":"svc-account","password":"{{secret.SVC_PASSWORD}}"}}}`, wantCredsLen: 1},
		{name: "redaction marker credential", inline: `{"soap":{"ws_security":{"username_token":{"username":"svc","password":"[REDACTED]"}}}}`, wantErr: "soap.ws_security.username_token.password is [REDACTED]"},
		{name: "redaction marker in a plain field", inline: `{"log":{"level":"[REDACTED]"}}`, wantRaw: `{"log":{"level":"[REDACTED]"}}`},
		// With override_fields the controller keeps only the listed fields
		// (mergeRuntimeSettingsPartial), so a marker in an unlisted section
		// never reaches it.
		{name: "redaction marker outside override_fields", inline: `{"override_fields":["log.level"],"log":{"level":"info"},"http":{"auth":{"password":"[REDACTED]"}}}`, wantRaw: `{"override_fields":["log.level"],"log":{"level":"info"},"http":{"auth":{"password":"[REDACTED]"}}}`, wantFields: []string{"log.level"}},
		{name: "redaction marker in an unlisted env key", inline: `{"override_fields":["env.OTHER"],"env":{"OTHER":"x","API_TOKEN":"[REDACTED]"}}`, wantRaw: `{"override_fields":["env.OTHER"],"env":{"OTHER":"x","API_TOKEN":"[REDACTED]"}}`, wantFields: []string{"env.OTHER"}},
		{name: "redaction marker in a longer dotted env key than the listed one", inline: `{"override_fields":["env.API"],"env":{"API":"x","API.TOKEN":"[REDACTED]"}}`, wantRaw: `{"override_fields":["env.API"],"env":{"API":"x","API.TOKEN":"[REDACTED]"}}`, wantFields: []string{"env.API"}},
		{name: "redaction marker under a listed section", inline: `{"override_fields":["http.auth"],"http":{"auth":{"password":"[REDACTED]"}}}`, wantErr: "http.auth.password is [REDACTED]"},
		{name: "redaction marker under a listed section, any case", inline: `{"override_fields":["config.HTTP.Auth.Password"],"http":{"auth":{"password":"[REDACTED]"}}}`, wantErr: "http.auth.password is [REDACTED]"},
		{name: "redaction marker under a listed top section", inline: `{"override_fields":["http"],"http":{"auth":{"password":"[REDACTED]"}}}`, wantErr: "http.auth.password is [REDACTED]"},
		{name: "redaction marker in env without env fields", inline: `{"override_fields":["log.level"],"log":{"level":"info"},"env":{"API_TOKEN":"[REDACTED]"}}`, wantErr: "env.API_TOKEN is [REDACTED]"},
		{name: "redaction marker in a listed browser_config section", inline: `{"override_fields":["browser_config.http_credentials"],"browser_config":{"http_credentials":{"username":"u","password":"[REDACTED]"}}}`, wantErr: "browser.http_credentials.password is [REDACTED]"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			source := runtimeOverrideSource{inline: tc.inline, inlineGiven: tc.inline != "" || tc.blankInline, allowUnknown: tc.allowUnknown}
			if tc.file != "" {
				source.path, source.pathGiven = writeRuntimeOverridesFile(t, tc.file), true
			}
			if tc.missingFile {
				source.path, source.pathGiven = filepath.Join(t.TempDir(), "absent.json"), true
			}
			if tc.blankPath {
				source.path, source.pathGiven = " ", true
			}
			if tc.stdin != "" {
				previous := runtimeOverridesStdin
				runtimeOverridesStdin = strings.NewReader(tc.stdin)
				t.Cleanup(func() { runtimeOverridesStdin = previous })
				source.path, source.pathGiven = "-", true
			}
			got, err := loadRuntimeOverrides(source)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				for _, unwanted := range tc.wantNotInErr {
					if strings.Contains(err.Error(), unwanted) {
						t.Fatalf("error = %v, want no %q", err, unwanted)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("loadRuntimeOverrides: %v", err)
			}
			if tc.wantNil {
				if got != nil {
					t.Fatalf("overrides = %#v, want nil", got)
				}
				return
			}
			if string(got.raw) != tc.wantRaw {
				t.Fatalf("raw = %s, want %s", got.raw, tc.wantRaw)
			}
			if !reflect.DeepEqual(got.unknownFields, tc.wantUnknown) {
				t.Fatalf("unknownFields = %q, want %q", got.unknownFields, tc.wantUnknown)
			}
			if !reflect.DeepEqual(got.unvaluedFields, tc.wantUnvalued) {
				t.Fatalf("unvaluedFields = %q, want %q", got.unvaluedFields, tc.wantUnvalued)
			}
			if !reflect.DeepEqual(got.parsed.OverrideFields, tc.wantFields) {
				t.Fatalf("override_fields = %#v, want %#v", got.parsed.OverrideFields, tc.wantFields)
			}
			if len(got.credentials) != tc.wantCredsLen {
				t.Fatalf("credentials = %d, want %d", len(got.credentials), tc.wantCredsLen)
			}
		})
	}
}

func TestParseRunArgsRuntimeOverridesFlags(t *testing.T) {
	file := writeRuntimeOverridesFile(t, `{"override_fields":["env.REGION"],"env":{"REGION":"east"}}`)
	api := []string{"--script", "s.json", "--api", "http://localhost:8080"}
	tests := []struct {
		name    string
		args    []string
		wantErr string
		wantRaw string
	}{
		{name: "inline", args: append(append([]string{}, api...), "--runtime-overrides", `{"log":{"level":"info"}}`), wantRaw: `{"log":{"level":"info"}}`},
		{name: "file", args: append(append([]string{}, api...), "--runtime-overrides-file", file), wantRaw: `{"override_fields":["env.REGION"],"env":{"REGION":"east"}}`},
		{name: "requires api", args: []string{"--script", "s.json", "--runtime-overrides", `{}`}, wantErr: "--runtime-overrides requires --api"},
		{name: "env flag on another key combines", args: append(append([]string{}, api...), "--env", "TENANT=t1", "--runtime-overrides-file", file), wantRaw: `{"override_fields":["env.REGION"],"env":{"REGION":"east"}}`},
		{name: "env flag with the same value", args: append(append([]string{}, api...), "--env", "REGION=east", "--runtime-overrides-file", file), wantRaw: `{"override_fields":["env.REGION"],"env":{"REGION":"east"}}`},
		{name: "env flag with another value", args: append(append([]string{}, api...), "--env", "REGION=west", "--runtime-overrides-file", file), wantErr: "--env REGION and env.REGION in the runtime overrides differ"},
		{name: "base-url without base_url combines", args: append(append([]string{}, api...), "--base-url", "https://a.example.com", "--runtime-overrides", `{"log":{"level":"info"}}`), wantRaw: `{"log":{"level":"info"}}`},
		{name: "base-url with the same base_url", args: append(append([]string{}, api...), "--base-url", "https://a.example.com", "--runtime-overrides", `{"base_url":"https://a.example.com"}`), wantRaw: `{"base_url":"https://a.example.com"}`},
		{name: "base-url with another base_url", args: append(append([]string{}, api...), "--base-url", "https://a.example.com", "--runtime-overrides", `{"base_url":"https://b.example.com"}`), wantErr: "--base-url and base_url in the runtime overrides differ"},
		{name: "invalid JSON", args: append(append([]string{}, api...), "--runtime-overrides", `{`), wantErr: "invalid --runtime-overrides"},
		// A given flag counts whatever its value: blank is refused, not read
		// as "no overrides", and a repeat is refused, not last-wins.
		{name: "blank inline value", args: append(append([]string{}, api...), "--runtime-overrides", ""), wantErr: "--runtime-overrides is empty"},
		{name: "whitespace inline value", args: append(append([]string{}, api...), "--runtime-overrides", "  "), wantErr: "--runtime-overrides is empty"},
		{name: "blank file path", args: append(append([]string{}, api...), "--runtime-overrides-file", ""), wantErr: "--runtime-overrides-file needs a path"},
		{name: "blank inline value beside a file", args: append(append([]string{}, api...), "--runtime-overrides", "", "--runtime-overrides-file", file), wantErr: "not both"},
		{name: "repeated inline flag", args: append(append([]string{}, api...), "--runtime-overrides", `{}`, "--runtime-overrides", `{"log":{"level":"info"}}`), wantErr: "once"},
		{name: "repeated file flag", args: append(append([]string{}, api...), "--runtime-overrides-file", file, "--runtime-overrides-file", file), wantErr: "once"},
		{name: "unknown field", args: append(append([]string{}, api...), "--runtime-overrides", `{"thinktime":{"type":"none"}}`), wantErr: "fields this apexctl does not know: thinktime"},
		{name: "unknown field allowed", args: append(append([]string{}, api...), "--allow-unknown-runtime-overrides", "--runtime-overrides", `{"thinktime":{"type":"none"}}`), wantRaw: `{"thinktime":{"type":"none"}}`},
		// override_fields decides what the controller keeps, so only kept
		// env keys and a kept base_url can conflict with the flags.
		{name: "env flag beside an env key outside override_fields", args: append(append([]string{}, api...), "--env", "REGION=west", "--runtime-overrides", `{"override_fields":["env.OTHER"],"env":{"REGION":"east","OTHER":"x"}}`), wantRaw: `{"override_fields":["env.OTHER"],"env":{"REGION":"east","OTHER":"x"}}`},
		// Env given without any env field is kept whole (the controller adds
		// an implicit "env" field), so it still conflicts.
		{name: "env flag beside env kept implicitly", args: append(append([]string{}, api...), "--env", "REGION=west", "--runtime-overrides", `{"override_fields":["log.level"],"log":{"level":"info"},"env":{"REGION":"east"}}`), wantErr: "--env REGION and env.REGION in the runtime overrides differ"},
		{name: "env flag beside an env key under env", args: append(append([]string{}, api...), "--env", "REGION=west", "--runtime-overrides", `{"override_fields":["env"],"env":{"REGION":"east"}}`), wantErr: "--env REGION and env.REGION in the runtime overrides differ"},
		{name: "base-url beside base_url outside override_fields", args: append(append([]string{}, api...), "--base-url", "https://a.example.com", "--runtime-overrides", `{"override_fields":["log.level"],"log":{"level":"info"},"base_url":"https://b.example.com"}`), wantRaw: `{"override_fields":["log.level"],"log":{"level":"info"},"base_url":"https://b.example.com"}`},
		{name: "base-url beside a listed base_url", args: append(append([]string{}, api...), "--base-url", "https://a.example.com", "--runtime-overrides", `{"override_fields":["config.base_url"],"base_url":"https://b.example.com"}`), wantErr: "--base-url and base_url in the runtime overrides differ"},
		// A listed field with no value is still kept: the controller copies
		// the empty value (applyConfigOverrideField), so it conflicts with a
		// flag that sets one. A listed env key needs its value; an empty one
		// conflicts the same way.
		{name: "base-url beside a listed empty base_url", args: append(append([]string{}, api...), "--base-url", "https://a.example.com", "--runtime-overrides", `{"override_fields":["base_url"]}`), wantErr: "--base-url and base_url in the runtime overrides differ"},
		{name: "listed empty base_url without base-url", args: append(append([]string{}, api...), "--runtime-overrides", `{"override_fields":["base_url"]}`), wantRaw: `{"override_fields":["base_url"]}`},
		{name: "env flag beside a listed env key with no value", args: append(append([]string{}, api...), "--env", "REGION=west", "--runtime-overrides", `{"override_fields":["env.REGION"]}`), wantErr: `override_fields lists env.REGION but the runtime overrides give env no "REGION" entry`},
		{name: "env flag beside a listed empty env key", args: append(append([]string{}, api...), "--env", "REGION=west", "--runtime-overrides", `{"override_fields":["env.REGION"],"env":{"REGION":""}}`), wantErr: "--env REGION and env.REGION in the runtime overrides differ"},
		{name: "empty env flag beside a listed empty env key", args: append(append([]string{}, api...), "--env", "REGION=", "--runtime-overrides", `{"override_fields":["env.REGION"],"env":{"REGION":""}}`), wantRaw: `{"override_fields":["env.REGION"],"env":{"REGION":""}}`},
		// A listed whole env with no env map applies nothing.
		{name: "env flag beside a listed empty env", args: append(append([]string{}, api...), "--env", "REGION=west", "--runtime-overrides", `{"override_fields":["env"]}`), wantRaw: `{"override_fields":["env"]}`},
		// Without override_fields an empty base_url leaves the script's.
		{name: "base-url beside an empty v1 base_url", args: append(append([]string{}, api...), "--base-url", "https://a.example.com", "--runtime-overrides", `{"base_url":""}`), wantRaw: `{"base_url":""}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseRunArgs(tc.args)
			if tc.wantErr != "" {
				if got.err == nil || !strings.Contains(got.err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", got.err, tc.wantErr)
				}
				if got.runtimeOverrides != nil {
					t.Fatal("refused overrides were kept")
				}
				return
			}
			if got.err != nil {
				t.Fatalf("parseRunArgs: %v", got.err)
			}
			if got.runtimeOverrides == nil || string(got.runtimeOverrides.raw) != tc.wantRaw {
				t.Fatalf("overrides = %#v, want raw %s", got.runtimeOverrides, tc.wantRaw)
			}
		})
	}
}

func TestRuntimeOverrideCredentialsAreNotPrinted(t *testing.T) {
	overrides, err := parseRuntimeOverridesJSON([]byte(`{
		"env": {"API_TOKEN": "tok-env-7731", "REGION": "east-region-value"},
		"base_url": "https://svc:url-pass-5521@api.example.com",
		"http": {
			"auth": {"type": "basic", "username": "svc-user-1188", "password": "http-pass-9921"},
			"default_headers": {"Authorization": "Bearer hdr-bearer-6610", "X-Trace": "trace-value-1"}
		},
		"soap": {"ws_security": {"username_token": {"username": "soap-user-4471", "password": "soap-pass-3390", "password_type": "PasswordText"}}}
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	rc, err := withRuntimeOverrideCredentialRedaction(nil, overrides)
	if err != nil {
		t.Fatalf("register credentials: %v", err)
	}
	output := scrubCLIText("controller said: tok-env-7731 url-pass-5521 svc-user-1188 http-pass-9921 hdr-bearer-6610 soap-user-4471 soap-pass-3390 east-region-value trace-value-1", rc)
	for _, secret := range []string{"tok-env-7731", "url-pass-5521", "svc-user-1188", "http-pass-9921", "hdr-bearer-6610", "soap-user-4471", "soap-pass-3390"} {
		if strings.Contains(output, secret) {
			t.Fatalf("credential %q printed: %s", secret, output)
		}
	}
	// Values that are not credentials stay readable, as for --env.
	for _, plain := range []string{"east-region-value", "trace-value-1"} {
		if !strings.Contains(output, plain) {
			t.Fatalf("plain value %q was scrubbed: %s", plain, output)
		}
	}
}

func TestRuntimeOverridesAreSentOnTheCreateTestRequestOnly(t *testing.T) {
	type seen struct {
		method string
		path   string
		body   map[string]json.RawMessage
	}
	var requests []seen
	redirected := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(body, &fields)
		requests = append(requests, seen{method: r.Method, path: r.URL.Path, body: fields})
		switch {
		case r.URL.Path == "/apex/api/v1/tests" && !redirected:
			// A same-origin 307 replays the create with its body.
			redirected = true
			http.Redirect(w, r, "/apex/api/v1/moved-tests", http.StatusTemporaryRedirect)
		case r.URL.Path == "/apex/api/v1/tests" || r.URL.Path == "/apex/api/v1/moved-tests":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"test-1","runtime_settings":` + string(fields["runtime_settings"]) + `}`))
		default:
			_, _ = w.Write([]byte(`{"id":"script-1"}`))
		}
	}))
	defer server.Close()

	overrides, err := parseRuntimeOverridesJSON([]byte(`{"override_fields":["http.request_timeout_ms"], "http":{"request_timeout_ms":2500}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	client := NewApiClientWithAuth(server.URL+"/apex/", "", "")
	client.RuntimeSettings = overrides.raw
	if _, err := client.uploadScript("s.json", []byte(`{"script":{"name":"s"}}`)); err != nil {
		t.Fatalf("upload: %v", err)
	}
	testID, err := client.createTestContext(context.Background(), "script-1", 2, "1m", "0s", nil)
	if err != nil || testID != "test-1" {
		t.Fatalf("create test = %q, %v", testID, err)
	}

	if len(requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(requests))
	}
	want := `{"override_fields":["http.request_timeout_ms"],"http":{"request_timeout_ms":2500}}`
	if _, ok := requests[0].body["runtime_settings"]; ok {
		t.Fatalf("script upload carried runtime_settings: %s", requests[0].path)
	}
	for _, request := range requests[1:] {
		if got := string(request.body["runtime_settings"]); got != want {
			t.Fatalf("create-test %s runtime_settings = %s, want %s", request.path, got, want)
		}
		if got := string(request.body["script_id"]); got != `"script-1"` {
			t.Fatalf("create-test %s script_id = %s; the request fields were not kept", request.path, got)
		}
	}
	if requests[2].path != "/apex/api/v1/moved-tests" {
		t.Fatalf("redirected create path = %s", requests[2].path)
	}
}

func TestCreateTestWithoutRuntimeOverridesSendsNoRuntimeSettings(t *testing.T) {
	var body map[string]json.RawMessage
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"test-1"}`))
	}))
	defer server.Close()
	client := NewApiClientWithAuth(server.URL, "", "")
	if _, err := client.createTestContext(context.Background(), "script-1", 1, "1m", "0s", nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, ok := body["runtime_settings"]; ok {
		t.Fatalf("create-test without overrides sent runtime_settings: %s", body["runtime_settings"])
	}
}

// A controller that does not report the overrides back on the created run
// (one built before override_fields, or without a section the overrides
// set) would run with other settings than asked: the queued run is deleted
// and the create is a configuration error naming the upgrade. A controller
// that reports them back, masked and canonicalized, is confirmed.
func TestCreateTestConfirmsTheControllerHonoredRuntimeOverrides(t *testing.T) {
	const partial = `{"override_fields":["http.request_timeout_ms"],"http":{"request_timeout_ms":5000}}`
	const v1 = `{"log":{"level":"info"},"kafka":{"brokers":["k.example:9092"],"sasl_password":"kpw-1"},"think_time":{},"iterations":0}`
	tests := []struct {
		name    string
		sent    string
		echoed  string // the create response's runtime_settings; "" omits it
		wantErr string
	}{
		{name: "partial overrides without override_fields in the response", sent: partial, echoed: `{"http":{"request_timeout_ms":5000}}`, wantErr: "reported no override_fields"},
		{name: "partial overrides without runtime_settings in the response", sent: partial, wantErr: "reported no override_fields"},
		{name: "partial overrides echoed canonicalized", sent: partial, echoed: `{"override_fields":["http.request_timeout_ms","env"],"http":{"request_timeout_ms":5000}}`},
		{name: "v1 section dropped", sent: v1, echoed: `{"log":{"level":"info"}}`, wantErr: "did not report kafka"},
		{name: "v1 sections echoed with masked values", sent: v1, echoed: `{"log":{"level":"info"},"kafka":{"brokers":["k.example:9092"],"sasl_password":"[REDACTED]"}}`},
		{name: "v1 legacy alias reported under its section", sent: `{"log_level":"debug","browser":{"headless":true}}`, echoed: `{"log":{"level":"debug"},"browser_config":{"headless":true}}`},
		{name: "unknown sent field is not expected back", sent: `{"later":{"x":1},"log":{"level":"info"}}`, echoed: `{"log":{"level":"info"}}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			deleted := ""
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tests":
					w.WriteHeader(http.StatusCreated)
					response := `{"id":"test-9"`
					if tc.echoed != "" {
						response += `,"runtime_settings":` + tc.echoed
					}
					_, _ = w.Write([]byte(response + `}`))
				case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/tests/test-9":
					deleted = r.URL.Path
					w.WriteHeader(http.StatusNoContent)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			client := NewApiClientWithAuth(server.URL, "", "")
			client.RuntimeSettings = json.RawMessage(tc.sent)
			testID, err := client.createTestContext(context.Background(), "script-1", 1, "1m", "0s", nil)
			if tc.wantErr == "" {
				if err != nil || testID != "test-9" || deleted != "" {
					t.Fatalf("create = %q, %v (deleted %q), want the run confirmed", testID, err, deleted)
				}
				return
			}
			var configurationErr *cliConfigurationError
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "upgrade the controller") || !errors.As(err, &configurationErr) {
				t.Fatalf("create err = %v, want a configuration error with %q", err, tc.wantErr)
			}
			if deleted == "" {
				t.Fatal("the unconfirmed queued run was not deleted")
			}
		})
	}
}

// Overrides with override_fields are checked against the capabilities the
// controller advertises before the script is uploaded.
func TestRunPreparedTestChecksPartialOverrideCapabilityBeforeUpload(t *testing.T) {
	tests := []struct {
		name       string
		settings   string
		catalog    int    // catalog status
		catalogDoc string // catalog body for 200
		wantErr    string
		wantUpload bool
	}{
		{name: "catalog without the capability", settings: `{"override_fields":["log.level"],"log":{"level":"info"}}`, catalog: http.StatusOK, catalogDoc: `{"groups":[],"fields":[]}`, wantErr: "runtime_overrides_partial"},
		{name: "controller without a catalog", settings: `{"override_fields":["log.level"],"log":{"level":"info"}}`, catalog: http.StatusNotFound, wantErr: "predates override_fields"},
		{name: "catalog with the capability", settings: `{"override_fields":["log.level"],"log":{"level":"info"}}`, catalog: http.StatusOK, catalogDoc: `{"capabilities":["runtime_overrides_partial"]}`, wantUpload: true},
		{name: "catalog the key may not read", settings: `{"override_fields":["log.level"],"log":{"level":"info"}}`, catalog: http.StatusForbidden, wantUpload: true},
		{name: "v1 overrides need no capability", settings: `{"log":{"level":"info"}}`, catalog: http.StatusNotFound, wantUpload: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			uploaded := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/api/v1/dsl/config-catalog":
					w.WriteHeader(tc.catalog)
					_, _ = w.Write([]byte(tc.catalogDoc))
				case r.Method == http.MethodPost && r.URL.Path == "/api/v1/scripts":
					uploaded = true
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(`{"id":"script-1"}`))
				default:
					// Stop after the upload: the create answers a controller failure.
					http.Error(w, "stop", http.StatusInternalServerError)
				}
			}))
			defer server.Close()
			client := NewApiClientWithAuth(server.URL, "", "")
			client.RuntimeSettings = json.RawMessage(tc.settings)
			_, err := client.RunPreparedTest("s.json", []byte(`{"script":{"name":"s"}}`), 1, "1m", "0s", "json", nil)
			if uploaded != tc.wantUpload {
				t.Fatalf("uploaded = %v, want %v (err %v)", uploaded, tc.wantUpload, err)
			}
			if tc.wantErr != "" {
				var configurationErr *cliConfigurationError
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !errors.As(err, &configurationErr) {
					t.Fatalf("err = %v, want a configuration error with %q", err, tc.wantErr)
				}
			}
		})
	}
}

// Registering the override credentials for redaction can fail (the value
// limits); apexctl then refuses instead of printing them unscrubbed.
func TestRuntimeOverrideCredentialRegistrationFailureIsAnError(t *testing.T) {
	credentials := make([]string, 0, 101_100)
	for i := 0; i < cap(credentials); i++ {
		credentials = append(credentials, "override-credential-"+strconv.Itoa(i))
	}
	if _, err := withRuntimeOverrideCredentialRedaction(nil, &cliRuntimeOverrides{credentials: credentials}); err == nil || !strings.Contains(err.Error(), "cannot be kept out of apexctl output") {
		t.Fatalf("register over the limit = %v, want an error", err)
	}
	rc, err := withRuntimeOverrideCredentialRedaction(nil, &cliRuntimeOverrides{credentials: []string{"override-credential-1"}})
	if err != nil || strings.Contains(scrubCLIText("x override-credential-1 y", rc), "override-credential-1") {
		t.Fatalf("register one credential = %v", err)
	}
	if rc, err := withRuntimeOverrideCredentialRedaction(nil, nil); rc != nil || err != nil {
		t.Fatalf("no overrides = %v, %v; want nil, nil", rc, err)
	}
}

// The CLI cannot import pkg/api, so it keeps a copy of the controller's
// override types; this keeps their JSON field sets equal.
func TestCLIRuntimeSettingsOverrideMirrorsControllerFields(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filepath.Join("..", "..", "pkg", "api", "runner.go"), nil, 0)
	if err != nil {
		t.Fatalf("parse pkg/api/runner.go: %v", err)
	}
	controller := map[string][]string{}
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.TypeSpec)
		if !ok {
			return true
		}
		structType, ok := spec.Type.(*ast.StructType)
		if !ok {
			return true
		}
		var tags []string
		for _, field := range structType.Fields.List {
			if field.Tag == nil {
				continue
			}
			raw, err := strconv.Unquote(field.Tag.Value)
			if err != nil {
				t.Fatalf("tag %s: %v", field.Tag.Value, err)
			}
			if name := strings.Split(reflect.StructTag(raw).Get("json"), ",")[0]; name != "" && name != "-" {
				tags = append(tags, name)
			}
		}
		sort.Strings(tags)
		controller[spec.Name.Name] = tags
		return true
	})
	for controllerType, mirror := range map[string]any{
		"RuntimeSettingsOverride":  cliRuntimeSettingsOverride{},
		"RuntimeJavaVuserOverride": cliRuntimeJavaVuserOverride{},
		"RuntimeBrowserOverride":   cliRuntimeBrowserOverride{},
	} {
		want, ok := controller[controllerType]
		if !ok {
			t.Fatalf("pkg/api/runner.go has no %s", controllerType)
		}
		mirrorType := reflect.TypeOf(mirror)
		var got []string
		for i := 0; i < mirrorType.NumField(); i++ {
			got = append(got, strings.Split(mirrorType.Field(i).Tag.Get("json"), ",")[0])
		}
		sort.Strings(got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s JSON fields = %v, controller %s = %v", mirrorType.Name(), got, controllerType, want)
		}
	}
}

// Every credential class the controller turns into a platform secret
// (pkg/api sensitiveEnvKey, sensitiveEnvValue, maskURLSecrets) is kept out
// of CLI output, including the secret part of a value echoed on its own.
func TestRuntimeOverrideCredentialClassesMatchController(t *testing.T) {
	tests := []struct {
		name      string
		overrides string
		hidden    []string
		shown     []string
	}{
		{name: "scheme-less userinfo in env", overrides: `{"env":{"PEER":"peeru:peerpass-4410@host.example"}}`, hidden: []string{"peeru:peerpass-4410@host.example", "peerpass-4410"}},
		{name: "access key id in env", overrides: `{"env":{"AWS":"AKIAABCDEFGHIJKLMNOP"}}`, hidden: []string{"AKIAABCDEFGHIJKLMNOP"}},
		{name: "session key id in env", overrides: `{"env":{"AWS":"ASIAABCDEFGHIJKLMNOP"}}`, hidden: []string{"ASIAABCDEFGHIJKLMNOP"}},
		{name: "signed URL in env", overrides: `{"env":{"SAS":"https://acct.blob.example/c?sv=1&sig=sigval-5521"}}`, hidden: []string{"sigval-5521"}},
		{name: "signature query parameter in env", overrides: `{"env":{"SIGNED":"https://x.example/o?X-Amz-Signature=amzsig-6620"}}`, hidden: []string{"amzsig-6620"}},
		{name: "sensitive query parameter in env", overrides: `{"env":{"FEED":"https://x.example/feed?token=qtok-7781"}}`, hidden: []string{"qtok-7781"}},
		{name: "account key connection string in env", overrides: `{"env":{"STORE":"DefaultEndpointsProtocol=https;AccountName=acct;AccountKey=acctkey-8890;"}}`, hidden: []string{"acctkey-8890"}, shown: []string{"acct;"}},
		{name: "shared access key connection string in env", overrides: `{"env":{"BUS":"Endpoint=sb://bus.example/;SharedAccessKeyName=root;SharedAccessKey=sakey-9901"}}`, hidden: []string{"sakey-9901"}},
		{name: "database URL key with a plain value", overrides: `{"env":{"DATABASE_URL":"orders-db-host-1101"}}`, hidden: []string{"orders-db-host-1101"}},
		{name: "DSN key suffix with a plain value", overrides: `{"env":{"ORDERS_DSN":"orders-dsn-value-1202"}}`, hidden: []string{"orders-dsn-value-1202"}},
		{name: "connection string key with a plain value", overrides: `{"env":{"CONNECTION_STRING":"conn-value-1303"}}`, hidden: []string{"conn-value-1303"}},
		{name: "plain env values stay readable", overrides: `{"env":{"REGION":"east-1404","CONTACT":"ops@example.com","MAIL":"mailto:ops:team@example.com"}}`, shown: []string{"east-1404", "ops@example.com", "mailto:ops:team@example.com"}},
		{name: "scheme-less userinfo in a default header", overrides: `{"http":{"default_headers":{"X-Upstream":"hdru:hdrpass-1505@up.example"}}}`, hidden: []string{"hdrpass-1505"}},
		{name: "access key id in a default header list entry", overrides: `{"http":{"default_header_list":[{"name":"X-Key","value":"AKIAQRSTUVWXYZ123456"}]}}`, hidden: []string{"AKIAQRSTUVWXYZ123456"}},
		{name: "signed URL in a default header", overrides: `{"http":{"default_headers":{"X-Callback":"https://cb.example/x?sig=hdrsig-1606"}}}`, hidden: []string{"hdrsig-1606"}},
		{name: "access key id as a SOAP username", overrides: `{"soap":{"ws_security":{"username_token":{"username":"AKIASOAPUSERNAME0001"}}}}`, hidden: []string{"AKIASOAPUSERNAME0001"}},
		{name: "scheme-less userinfo in base_url", overrides: `{"base_url":"baseu:basepass-1707@api.example"}`, hidden: []string{"basepass-1707"}},
		{name: "credential query value in base_url", overrides: `{"base_url":"https://api.example/?token=basetok-1808"}`, hidden: []string{"basetok-1808"}},
		{name: "credential fragment value in base_url", overrides: `{"base_url":"https://api.example/#access_token=basefrag-1818"}`, hidden: []string{"basefrag-1818"}},
		{name: "proxy URL password", overrides: `{"http":{"proxy":{"url":"http://pu:proxypass-1909@proxy.example:3128"}}}`, hidden: []string{"proxypass-1909"}},
		{name: "kafka SASL password and active username", overrides: `{"kafka":{"sasl_mechanism":"plain","sasl_username":"kuser-2001","sasl_password":"kpass-2002"}}`, hidden: []string{"kuser-2001", "kpass-2002"}},
		{name: "kafka OAuth client secret", overrides: `{"kafka":{"oauth":{"mode":"client_credentials","token_url":"","client_id":"cid-2101","client_secret":"oauth-2102"}}}`, hidden: []string{"oauth-2102"}, shown: []string{"cid-2101"}},
		{name: "kafka broker userinfo and credential property", overrides: `{"kafka":{"brokers":["bu:bpass-2201@k.example:9092"],"properties":{"ssl.key.password":"keypass-2202","acks":"all-2203"}}}`, hidden: []string{"bpass-2201", "keypass-2202"}, shown: []string{"all-2203"}},
		{name: "jms password", overrides: `{"jms":{"username":"juser-2301","password":"jpass-2302"}}`, hidden: []string{"juser-2301", "jpass-2302"}},
		{name: "event hubs connection string", overrides: `{"eventhubs":{"connection_string":"Endpoint=sb://ns/;SharedAccessKey=ehkey-2401"}}`, hidden: []string{"ehkey-2401"}},
		{name: "database DSN", overrides: `{"database":{"driver":"postgres","dsn":"postgres://app:dbpass-2501@db.example/app"}}`, hidden: []string{"dbpass-2501"}},
		{name: "network password", overrides: `{"network":{"username":"nuser-2601","password":"npass-2602"}}`, hidden: []string{"nuser-2601", "npass-2602"}},
		{name: "gRPC authorization metadata", overrides: `{"grpc":{"metadata":{"authorization":"Bearer gtok-2701","x-tenant":"east-2702"}}}`, hidden: []string{"gtok-2701"}, shown: []string{"east-2702"}},
		{name: "appium hub userinfo and capability key", overrides: `{"appium":{"server_url":"https://au:apass-2801@hub.example/wd/hub","capabilities":{"cloud:options":{"accessKey":"akey-2802"}}}}`, hidden: []string{"apass-2801", "akey-2802"}},
		{name: "kafka OAuth token URL credential query", overrides: `{"kafka":{"oauth":{"mode":"client_credentials","token_url":"https://idp.example/token?client_secret=tokq-3101","client_id":"cid-3100"}}}`, hidden: []string{"tokq-3101"}, shown: []string{"cid-3100"}},
		{name: "kafka JAAS property password", overrides: `{"kafka":{"properties":{"sasl.jaas.config":"org.apache.kafka.common.security.plain.PlainLoginModule required username=\"ju-3109\" password=\"jaaspw-3102\";"}}}`, hidden: []string{"jaaspw-3102"}},
		{name: "jms property URL userinfo", overrides: `{"jms":{"properties":{"failover.uri":"failover:(tcp://fu:fpass-3103@b1.example:61616)"}}}`, hidden: []string{"fpass-3103"}},
		{name: "app download link", overrides: `{"appium":{"app":{"ref":"https://ci:apppw-2807@builds.example/shop.apk","version":"4.2.0"}}}`, hidden: []string{"apppw-2807"}, shown: []string{"4.2.0"}},
		{name: "appium device-cloud key capabilities", overrides: `{"appium":{"capabilities":{"browserstack.user":"bsu-2804","browserstack.key":"bskey-2803","testobject_api_key":"tokey-2805","appium:keyboard":"hwkb-2806"}}}`, hidden: []string{"bskey-2803", "tokey-2805"}, shown: []string{"bsu-2804", "hwkb-2806"}},
		{name: "appium capability credential text", overrides: `{"appium":{"capabilities":{"options":{"login":"user=cu-3110 password=cappw-3104"}}}}`, hidden: []string{"cappw-3104"}},
		{name: "browser session state and credentials", overrides: `{"browser_config":{"storage_state":"state-3201","session":{"identities":[{"username":"obs-3200","password":"idpw-3202","storage_state":"idstate-3203"}],"jwt":{"login_url":"https://l.example","client_id":"cid","private_key":"jwtkey-3204"}}}}`, hidden: []string{"state-3201", "idpw-3202", "idstate-3203", "jwtkey-3204"}, shown: []string{"obs-3200"}},
		{name: "network address userinfo", overrides: `{"network":{"address":"smtp://mu:netpw-3105@mail.example:25"}}`, hidden: []string{"netpw-3105"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			overrides, err := parseRuntimeOverridesJSON([]byte(tc.overrides))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			rc, err := withRuntimeOverrideCredentialRedaction(nil, overrides)
			if err != nil {
				t.Fatalf("register credentials: %v", err)
			}
			for _, secret := range tc.hidden {
				if output := scrubCLIText("err: "+secret+" end", rc); strings.Contains(output, secret) {
					t.Fatalf("credential %q printed: %s", secret, output)
				}
			}
			for _, plain := range tc.shown {
				if output := scrubCLIText("err: "+plain+" end", rc); !strings.Contains(output, plain) {
					t.Fatalf("plain value %q was scrubbed: %s", plain, output)
				}
			}
		})
	}
}

// The protocol free-text and URL leaves the controller protects carry
// credentials for the service-account warning too, and a reference-only
// JAAS template carries none.
func TestRuntimeOverrideProtocolFreeTextCredentials(t *testing.T) {
	for name, raw := range map[string]string{
		"jaas password":    `{"kafka":{"properties":{"sasl.jaas.config":"PlainLoginModule required username=\"u\" password=\"jaaspw-3102\";"}}}`,
		"token url secret": `{"kafka":{"oauth":{"token_url":"https://idp.example/token?client_secret=tokq-3101"}}}`,
		"network address":  `{"network":{"address":"smtp://mu:netpw-3105@mail.example:25"}}`,
	} {
		overrides, err := parseRuntimeOverridesJSON([]byte(raw))
		if err != nil {
			t.Fatalf("%s: parse: %v", name, err)
		}
		if got := runtimeOverrideServiceAccountWarning(runArgs{apiKey: "k", runtimeOverrides: overrides}); got == "" {
			t.Errorf("%s: no service-account warning", name)
		}
	}
	for name, raw := range map[string]string{
		"jaas reference":   `{"kafka":{"properties":{"sasl.jaas.config":"PlainLoginModule required username=\"u\" password=\"{{secret.JAAS_PW}}\";"}}}`,
		"plain property":   `{"kafka":{"properties":{"acks":"all"}}}`,
		"plain address":    `{"network":{"address":"mail.example:25"}}`,
		"plain token url":  `{"kafka":{"oauth":{"token_url":"https://idp.example/token"}}}`,
		"failover no user": `{"jms":{"properties":{"failover.uri":"failover:(tcp://b1.example:61616)"}}}`,
	} {
		overrides, err := parseRuntimeOverridesJSON([]byte(raw))
		if err != nil {
			t.Fatalf("%s: parse: %v", name, err)
		}
		if len(overrides.credentials) != 0 {
			t.Errorf("%s: credentials = %q, want none", name, overrides.credentials)
		}
	}
}

// Every native protocol credential leaf the controller classifies
// (stringLeaf/stringMapLeaves/anyMapLeaves in runtimeProtocolCredentialLeaves)
// has a CLI entry at the same path, so a new controller leaf cannot be missed
// by the CLI's output redaction.
func TestRuntimeOverrideProtocolCredentialPathsMatchController(t *testing.T) {
	controller, err := os.ReadFile(filepath.Join("..", "..", "pkg", "api", "runtime_protocol_sections.go"))
	if err != nil {
		t.Fatalf("read controller leaves: %v", err)
	}
	cli, err := os.ReadFile("run_overrides.go")
	if err != nil {
		t.Fatalf("read CLI entries: %v", err)
	}
	leaf := regexp.MustCompile(`(?:stringLeaf|stringMapLeaves|anyMapLeaves)\("([a-z_.]+)"(?:\s*\+[^,]*)?,\s*(runtimeCredential\w+)?`)
	matches := leaf.FindAllStringSubmatch(string(controller), -1)
	if len(matches) < 15 {
		t.Fatalf("found %d controller leaves; the pattern no longer matches runtimeProtocolCredentialLeaves", len(matches))
	}
	for _, match := range matches {
		path, kind := strings.TrimSuffix(match[1], "."), match[2]
		if kind == "runtimeCredentialSecretName" {
			// A secret-name field holds a name; the controller refuses a
			// literal there, so there is no value to scrub.
			continue
		}
		if !strings.Contains(string(cli), `"`+path) {
			t.Errorf("controller credential leaf %s (%s) has no CLI entry", path, kind)
		}
	}
}

func TestRuntimeOverrideServiceAccountWarning(t *testing.T) {
	withCredential, err := parseRuntimeOverridesJSON([]byte(`{"http":{"auth":{"type":"basic","username":"svc","password":"pw-2020"}}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	referencesOnly, err := parseRuntimeOverridesJSON([]byte(`{"http":{"auth":{"type":"basic","username":"{{secret.SVC_USER}}","password":"{{secret.SVC_PASSWORD}}"}}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := runtimeOverrideServiceAccountWarning(runArgs{apiKey: "k", runtimeOverrides: withCredential}); !strings.Contains(got, "{{secret.NAME}}") {
		t.Fatalf("API key with a credential literal: warning = %q", got)
	}
	for name, args := range map[string]runArgs{
		"bearer token":    {bearerToken: "b", runtimeOverrides: withCredential},
		"references only": {apiKey: "k", runtimeOverrides: referencesOnly},
		"no overrides":    {apiKey: "k"},
	} {
		if got := runtimeOverrideServiceAccountWarning(args); got != "" {
			t.Fatalf("%s: warning = %q, want none", name, got)
		}
	}
}

// TestRunTestSendsRuntimeOverridesAndScrubsTheirCredentials drives the real
// `apexctl run --api` path in a child process against a controller that
// echoes an override credential in its create-test refusal.
func TestRunTestSendsRuntimeOverridesAndScrubsTheirCredentials(t *testing.T) {
	if raw := os.Getenv("APEXLOAD_TEST_RUN_RUNTIME_OVERRIDES_ARGS"); raw != "" {
		var args []string
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			t.Fatalf("child args: %v", err)
		}
		os.Args = append([]string{"apexctl", "run"}, args...)
		runTest()
		return
	}
	const credential = "http-pass-9921"
	var createBody map[string]json.RawMessage
	creates := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/scripts":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"script-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/dsl/config-catalog":
			_, _ = w.Write([]byte(`{"capabilities":["runtime_overrides_partial"]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tests":
			creates++
			_ = json.Unmarshal(body, &createBody)
			http.Error(w, "runtime override rejected: "+credential+" at http.auth", http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	script := writeTempScript(t, `{"name":"overrides","protocol":"http","config":{"base_url":"https://example.com"},"actions":[{"name":"home","type":"request","method":"GET","target":"/"}]}`)
	junit := filepath.Join(t.TempDir(), "results.xml")
	overrides := `{"override_fields":["http.auth"],"http":{"auth":{"type":"basic","username":"svc","password":"` + credential + `"}}}`
	args, _ := json.Marshal([]string{"--api", server.URL, "--script", script, "--vusers", "1", "--duration", "1s", "--format", "json", "--junit", junit, "--runtime-overrides", overrides})
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunTestSendsRuntimeOverridesAndScrubsTheirCredentials$")
	cmd.Env = append(os.Environ(),
		"APEXLOAD_TEST_RUN_RUNTIME_OVERRIDES_ARGS="+string(args),
		"APEXLOAD_API_KEY=ci-key",
		"APEXLOAD_BEARER_TOKEN=",
	)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil {
		t.Fatalf("run succeeded although the controller refused the create\nstdout: %s\nstderr: %s", stdout.String(), stderr.String())
	}
	if creates != 1 {
		t.Fatalf("create-test requests = %d, want 1\nstderr: %s", creates, stderr.String())
	}
	var sent map[string]any
	if err := json.Unmarshal(createBody["runtime_settings"], &sent); err != nil {
		t.Fatalf("create-test runtime_settings = %s: %v", createBody["runtime_settings"], err)
	}
	var want map[string]any
	_ = json.Unmarshal([]byte(overrides), &want)
	if !reflect.DeepEqual(sent, want) {
		t.Fatalf("create-test runtime_settings = %v, want %v", sent, want)
	}
	junitXML, err := os.ReadFile(junit)
	if err != nil {
		t.Fatalf("read JUnit: %v\nstderr: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "runtime override rejected") || !strings.Contains(string(junitXML), "runtime override rejected") {
		t.Fatalf("controller refusal missing from output\nstdout: %s\njunit: %s", stdout.String(), junitXML)
	}
	for name, output := range map[string]string{"stdout": stdout.String(), "stderr": stderr.String(), "junit": string(junitXML)} {
		if strings.Contains(output, credential) {
			t.Fatalf("%s printed the override credential: %s", name, output)
		}
	}
	if !strings.Contains(stderr.String(), "{{secret.NAME}}") {
		t.Fatalf("stderr lacks the service-account warning: %s", stderr.String())
	}
}

// TestRuntimeOverrideCreateRefusalClassifiesEveryControllerRefusal pins the
// create-test refusals the controller returns for runtime override values
// (bodies as pkg/api's TestCreateTestRefusesInvalidRuntimeSettingsValues
// pins them): each is a configuration error, exit 2. A refusal that a retry
// or another account can clear keeps its usual classification.
func TestRuntimeOverrideCreateRefusalClassifiesEveryControllerRefusal(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{"pacing type", http.StatusBadRequest, `{"error":"group[0]: config.pacing.type must be none, fixed_delay, random_delay, fixed_interval, random_interval, tps, or quota"}`, true},
		{"think time type", http.StatusBadRequest, `{"error":"group[0]: config.think_time.type must be none, fixed, recorded, random_percentage, gaussian, normal, uniform, or exponential"}`, true},
		{"blank base url", http.StatusBadRequest, `{"error":"group[0]: config.base_url is empty"}`, true},
		{"negative iterations", http.StatusBadRequest, `{"error":"group[0]: config.run_logic.iterations must be zero or greater"}`, true},
		{"request timeout range", http.StatusBadRequest, `{"error":"group[0]: config.http.request_timeout_ms must be between 0 and 3600000"}`, true},
		{"operator-only quic key", http.StatusBadRequest, `{"error":"group[0]: config.http.quic.max_stream_receive_window is not a script setting: QUIC receive windows, header limits, stream budgets and packet sizing are operator controls (APEXLOAD_QUIC_*)"}`, true},
		{"redaction rule without pattern", http.StatusBadRequest, `{"error":"group[0]: build redaction config: redaction rule[0] pattern is required"}`, true},
		{"redaction rule pattern syntax", http.StatusBadRequest, `{"error":"group[0]: build redaction config: redaction rule[0] \"(\": error parsing regexp: missing closing ): ` + "`(`" + `"}`, true},
		{"reserved secret reference", http.StatusBadRequest, `{"error":"run runtime settings env.X cannot author reserved internal secret references; keep masked credentials as [REDACTED] or use a configured project secret with a non-reserved name"}`, true},
		{"reserved secret reference, unattributed", http.StatusBadRequest, `{"error":"runtime settings cannot author reserved internal secret references; keep masked credentials as [REDACTED] or use a configured project secret with a non-reserved name"}`, true},
		{"unknown runtime settings key", http.StatusBadRequest, `{"error":"unknown runtime settings key runtime_settings.http.request_timeout: no runtime setting has that name at that place; remove it or correct its name"}`, true},
		{"unknown override field", http.StatusBadRequest, `{"error":"invalid override_fields: unknown runtime override field \"http.nope\""}`, true},
		{"redaction sentinel", http.StatusBadRequest, `{"error":"group[0]: protect root runtime credentials: runtime override http.auth.password contains a redaction sentinel; enter or clear the credential"}`, true},
		{"literal mixed with a reference", http.StatusBadRequest, `{"error":"runtime override http.auth.token mixes literal material with a secret reference; enter only {{secret.NAME}} references (with at most a scheme such as Bearer, cookie names or URL parts around them) or a typed value"}`, true},
		{"too many override paths", http.StatusBadRequest, `{"error":"run runtime_settings: override_fields lists 1001 paths; at most 1000 are allowed per row"}`, true},
		{"service account typed credential", http.StatusForbidden, `{"error":"service accounts cannot create project secrets from runtime credentials; configure the secret with an authorized human user and reference it with {{secret.NAME}}"}`, true},
		{"quota retry", http.StatusBadRequest, `{"error":"project quota evidence changed or is unavailable; retry test creation"}`, false},
		{"missing permission", http.StatusForbidden, `{"error":"forbidden"}`, false},
		{"controller failure", http.StatusInternalServerError, `{"error":"group[0]: config.base_url is empty"}`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := runtimeOverrideCreateRefusal(tc.status, tc.body); got != tc.want {
				t.Fatalf("runtimeOverrideCreateRefusal(%d, %s) = %v, want %v", tc.status, tc.body, got, tc.want)
			}
		})
	}
}

// TestRunTestRuntimeOverrideCreateRefusalIsConfigurationError drives the real
// `apexctl run --api` path in a child process: a controller that refuses the
// runtime overrides themselves (a service account's typed credential: 403; an
// unknown override field: 400) refuses the operator's configuration, so the
// run exits 2 and the script uploaded for it is deleted. Any other refusal of
// the same request (a quota retry, a missing permission) keeps its usual
// classification, with or without overrides.
func TestRunTestRuntimeOverrideCreateRefusalIsConfigurationError(t *testing.T) {
	if raw := os.Getenv("APEXLOAD_TEST_RUN_RUNTIME_OVERRIDES_REFUSAL_ARGS"); raw != "" {
		var args []string
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			t.Fatalf("child args: %v", err)
		}
		os.Args = append([]string{"apexctl", "run"}, args...)
		runTest()
		return
	}
	const serviceAccount = "service accounts cannot create project secrets from runtime credentials; configure the secret with an authorized human user and reference it with {{secret.NAME}}"
	tests := []struct {
		name          string
		status        int
		body          string
		overrides     string
		format        string
		wantCode      int
		wantDeleted   bool
		deleteRefused bool
	}{
		{name: "service account credential refused", status: http.StatusForbidden, body: serviceAccount, overrides: `{"http":{"auth":{"type":"basic","username":"u","password":"p-77"}}}`, format: "json", wantCode: exitCodeUsageOrConfiguration, wantDeleted: true},
		{name: "service account credential refused, text output", status: http.StatusForbidden, body: serviceAccount, overrides: `{"http":{"auth":{"type":"basic","username":"u","password":"p-77"}}}`, format: "text", wantCode: exitCodeUsageOrConfiguration, wantDeleted: true},
		{name: "unknown override field refused", status: http.StatusBadRequest, body: `unknown runtime override field "http.nope"`, overrides: `{"override_fields":["http.nope"]}`, format: "json", wantCode: exitCodeUsageOrConfiguration, wantDeleted: true},
		{name: "override refusal whose script cannot be deleted", status: http.StatusBadRequest, body: `run runtime_settings: override_fields lists 1001 paths; at most 1000 are allowed per row`, overrides: `{"log":{"level":"info"}}`, format: "json", wantCode: exitCodeUsageOrConfiguration, wantDeleted: true, deleteRefused: true},
		{name: "override value refused by script validation", status: http.StatusBadRequest, body: `{"error":"group[0]: config.pacing.type must be none, fixed_delay, random_delay, fixed_interval, random_interval, tps, or quota"}`, overrides: `{"pacing":{"type":"fixed"}}`, format: "json", wantCode: exitCodeUsageOrConfiguration, wantDeleted: true},
		{name: "override redaction rule refused", status: http.StatusBadRequest, body: `{"error":"group[0]: build redaction config: redaction rule[0] pattern is required"}`, overrides: `{"redaction_rules":[{"name":"r"}]}`, format: "text", wantCode: exitCodeUsageOrConfiguration, wantDeleted: true},
		{name: "retryable quota refusal with overrides", status: http.StatusBadRequest, body: "project quota evidence changed or is unavailable; retry test creation", overrides: `{"log":{"level":"info"}}`, format: "json", wantCode: exitCodeControllerOrTransport},
		{name: "permission refusal with overrides", status: http.StatusForbidden, body: "forbidden", overrides: `{"log":{"level":"info"}}`, format: "json", wantCode: exitCodeControllerOrTransport},
		{name: "controller failure stays a controller failure", status: http.StatusInternalServerError, body: "runtime override store unavailable", overrides: `{"log":{"level":"info"}}`, format: "json", wantCode: exitCodeControllerOrTransport},
		{name: "refusal without runtime overrides keeps its classification", status: http.StatusForbidden, body: serviceAccount, format: "json", wantCode: exitCodeControllerOrTransport},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			deleted := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/dsl/config-catalog":
					_, _ = w.Write([]byte(`{"capabilities":["runtime_overrides_partial"]}`))
				case r.Method == http.MethodPost && r.URL.Path == "/api/v1/scripts":
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(`{"id":"script-1"}`))
				case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tests":
					http.Error(w, tc.body, tc.status)
				case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/scripts/script-1":
					deleted = true
					if tc.deleteRefused {
						http.Error(w, "forbidden", http.StatusForbidden)
						return
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			script := writeTempScript(t, `{"name":"overrides","protocol":"http","config":{"base_url":"https://example.com"},"actions":[{"name":"home","type":"request","method":"GET","target":"/"}]}`)
			argv := []string{"--api", server.URL, "--script", script, "--vusers", "1", "--duration", "1s", "--format", tc.format}
			if tc.overrides != "" {
				argv = append(argv, "--runtime-overrides", tc.overrides)
			}
			args, _ := json.Marshal(argv)
			cmd := exec.Command(os.Args[0], "-test.run=^TestRunTestRuntimeOverrideCreateRefusalIsConfigurationError$")
			cmd.Env = append(os.Environ(),
				"APEXLOAD_TEST_RUN_RUNTIME_OVERRIDES_REFUSAL_ARGS="+string(args),
				"APEXLOAD_API_KEY=ci-key",
				"APEXLOAD_BEARER_TOKEN=",
			)
			var stdout, stderr strings.Builder
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("run err = %v, want an exit status\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
			}
			if code := exitErr.ExitCode(); code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d\nstdout: %s\nstderr: %s", code, tc.wantCode, stdout.String(), stderr.String())
			}
			if deleted != tc.wantDeleted {
				t.Fatalf("uploaded script deleted = %v, want %v\nstdout: %s", deleted, tc.wantDeleted, stdout.String())
			}
			if tc.deleteRefused && !strings.Contains(stdout.String()+stderr.String(), "script-1, could not be deleted") {
				t.Fatalf("output does not name the script left behind\nstdout: %s\nstderr: %s", stdout.String(), stderr.String())
			}
			if strings.Contains(stdout.String()+stderr.String(), "p-77") {
				t.Fatalf("output printed the override credential\nstdout: %s\nstderr: %s", stdout.String(), stderr.String())
			}
		})
	}
}

// TestRunTestWarnsAboutUnknownAndUnvaluedOverrideFields drives `apexctl run
// --api` in a child process: a field this apexctl does not know is refused
// before anything is sent, unless allowed, when each one is warned about; a
// listed field with no value is warned about and the request is still sent.
func TestRunTestWarnsAboutUnknownAndUnvaluedOverrideFields(t *testing.T) {
	if raw := os.Getenv("APEXLOAD_TEST_RUN_RUNTIME_OVERRIDES_WARNING_ARGS"); raw != "" {
		var args []string
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			t.Fatalf("child args: %v", err)
		}
		os.Args = append([]string{"apexctl", "run"}, args...)
		runTest()
		return
	}
	tests := []struct {
		name        string
		flags       []string
		wantCode    int
		wantRequest bool
		wantStderr  []string
	}{
		{name: "unknown field refused before upload", flags: []string{"--runtime-overrides", `{"thinktime":{"type":"none"},"http":{"request_timeout":5000}}`}, wantCode: exitCodeUsageOrConfiguration, wantStderr: []string{"http.request_timeout, thinktime"}},
		{name: "unknown fields allowed", flags: []string{"--allow-unknown-runtime-overrides", "--runtime-overrides", `{"thinktime":{"type":"none"},"http":{"request_timeout":5000}}`}, wantCode: exitCodeControllerOrTransport, wantRequest: true, wantStderr: []string{"field thinktime is not one this apexctl knows", "field http.request_timeout is not one this apexctl knows", "a controller that does not know it refuses the run (exit 2)"}},
		{name: "listed field with no value", flags: []string{"--runtime-overrides", `{"override_fields":["think_time.type"]}`}, wantCode: exitCodeControllerOrTransport, wantRequest: true, wantStderr: []string{"override_fields lists think_time.type, which the runtime overrides give no value; the run clears it"}},
		{name: "listed websocket.reconnect with no value", flags: []string{"--runtime-overrides", `{"override_fields":["config.websocket.reconnect"]}`}, wantCode: exitCodeControllerOrTransport, wantRequest: true, wantStderr: []string{"override_fields lists websocket.reconnect, which the runtime overrides give no value; the run turns WebSocket reconnect off"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				requests++
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/dsl/config-catalog":
					_, _ = w.Write([]byte(`{"capabilities":["runtime_overrides_partial"]}`))
				case r.Method == http.MethodPost && r.URL.Path == "/api/v1/scripts":
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(`{"id":"script-1"}`))
				default:
					http.Error(w, "stop", http.StatusInternalServerError)
				}
			}))
			defer server.Close()
			script := writeTempScript(t, `{"name":"overrides","protocol":"http","config":{"base_url":"https://example.com"},"actions":[{"name":"home","type":"request","method":"GET","target":"/"}]}`)
			args, _ := json.Marshal(append([]string{"--api", server.URL, "--script", script, "--vusers", "1", "--duration", "1s", "--format", "json"}, tc.flags...))
			cmd := exec.Command(os.Args[0], "-test.run=^TestRunTestWarnsAboutUnknownAndUnvaluedOverrideFields$")
			cmd.Env = append(os.Environ(), "APEXLOAD_TEST_RUN_RUNTIME_OVERRIDES_WARNING_ARGS="+string(args), "APEXLOAD_API_KEY=", "APEXLOAD_BEARER_TOKEN=")
			var stdout, stderr strings.Builder
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != tc.wantCode {
				t.Fatalf("run err = %v, want exit %d\nstdout: %s\nstderr: %s", err, tc.wantCode, stdout.String(), stderr.String())
			}
			if (requests > 0) != tc.wantRequest {
				t.Fatalf("controller requests = %d, want any = %v\nstderr: %s", requests, tc.wantRequest, stderr.String())
			}
			for _, want := range tc.wantStderr {
				if !strings.Contains(stderr.String(), want) {
					t.Fatalf("stderr lacks %q:\n%s", want, stderr.String())
				}
			}
		})
	}
}

// runtimeLeafRow builds an override JSON row holding value at a JSON path
// (a numeric segment is a list index).
func runtimeLeafRow(path, value string) []byte {
	segments := strings.Split(path, ".")
	var leaf any = value
	for index := len(segments) - 1; index >= 0; index-- {
		if _, err := strconv.Atoi(segments[index]); err == nil {
			leaf = []any{leaf}
			continue
		}
		leaf = map[string]any{segments[index]: leaf}
	}
	raw, _ := json.Marshal(leaf)
	return raw
}

// The CLI lists a typed value or a URL with literal userinfo at exactly the
// HTTP, SOAP and browser leaves the controller seals for a run, by the
// controller's leaf inventory (pkg/api/testdata/runtime_credential_leaves.json):
// a typed value at a secret or identity leaf, a credentialed URL at any leaf
// but a plain one.
func TestRuntimeOverrideCredentialsMatchControllerLeafInventory(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "pkg", "api", "testdata", "runtime_credential_leaves.json"))
	if err != nil {
		t.Fatal(err)
	}
	var inventory struct {
		Leaves         map[string]string `json:"leaves"`
		CatalogSecrets []string          `json:"catalog_secrets"`
	}
	if err := json.Unmarshal(raw, &inventory); err != nil || len(inventory.Leaves) < 20 || len(inventory.CatalogSecrets) < 10 {
		t.Fatalf("decode leaf inventory: %v (%d leaves, %d catalog secrets)", err, len(inventory.Leaves), len(inventory.CatalogSecrets))
	}
	const typed = "typed-leaf-4471"
	// Every config catalog field flagged Secret (any section) is a credential
	// the CLI lists when typed.
	for _, path := range inventory.CatalogSecrets {
		overrides, err := parseRuntimeOverridesJSON(runtimeLeafRow(path, typed))
		if err != nil {
			t.Errorf("%s: a typed catalog secret is refused instead of listed: %v", path, err)
			continue
		}
		listed := false
		for _, credential := range overrides.credentials {
			listed = listed || strings.Contains(credential, typed)
		}
		if !listed {
			t.Errorf("%s: catalog secret typed value not listed as a credential", path)
		}
	}
	for path, class := range inventory.Leaves {
		for _, value := range []string{typed, "https://ops:" + typed + "@leaf.example.test/"} {
			overrides, err := parseRuntimeOverridesJSON(runtimeLeafRow(path, value))
			if err != nil {
				// apexctl sends run overrides only (apexctl run), and for a
				// run the controller seals a typed value at every inventoried
				// leaf; the refusal of typed credentials applies to execution
				// plan overrides alone, which the CLI never builds. So the CLI
				// must list such a value, never refuse it. A CLI path that
				// builds plan overrides needs its own parity test.
				t.Errorf("%s (%s) = %q: refused instead of listed: %v", path, class, value, err)
				continue
			}
			listed := false
			for _, credential := range overrides.credentials {
				if strings.Contains(credential, typed) {
					listed = true
				}
			}
			want := class == "secret" || class == "identity"
			if value != typed {
				want = class != "plain"
			}
			if listed != want {
				t.Errorf("%s (%s) = %q: listed %v, want %v", path, class, value, listed, want)
			}
		}
	}
}

// The CLI lists a credential for exactly the shared vector rows the
// controller seals or refuses (pkg/api/testdata/runtime_credential_vectors.json):
// a row of references only carries none, so no false service-account warning.
func TestRuntimeOverrideCredentialsMatchSharedVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "pkg", "api", "testdata", "runtime_credential_vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		PlanRows []struct {
			Name       string          `json:"name"`
			TypedPaths []string        `json:"typed_paths"`
			CLI        *bool           `json:"cli"`
			Row        json.RawMessage `json:"row"`
		} `json:"plan_rows"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil || len(vectors.PlanRows) == 0 {
		t.Fatalf("decode vectors: %v", err)
	}
	for _, vector := range vectors.PlanRows {
		if vector.CLI != nil && !*vector.CLI {
			continue
		}
		t.Run(vector.Name, func(t *testing.T) {
			overrides, err := parseRuntimeOverridesJSON(vector.Row)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			warning := runtimeOverrideServiceAccountWarning(runArgs{apiKey: "k", runtimeOverrides: overrides})
			if len(vector.TypedPaths) == 0 && (len(overrides.credentials) != 0 || warning != "") {
				t.Fatalf("reference-only row listed credentials %q (warning %q)", overrides.credentials, warning)
			}
			if len(vector.TypedPaths) > 0 && (len(overrides.credentials) == 0 || warning == "") {
				t.Fatalf("credential row %v listed no credential", vector.TypedPaths)
			}
		})
	}
}

// The CLI classifies env names as the controller's sensitiveEnvKey does
// (pkg/api/testdata/runtime_credential_vectors.json env_names).
func TestRuntimeOverrideEnvNamesMatchSharedVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "pkg", "api", "testdata", "runtime_credential_vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		EnvNames []struct {
			Name      string `json:"name"`
			Sensitive bool   `json:"sensitive"`
		} `json:"env_names"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil || len(vectors.EnvNames) == 0 {
		t.Fatalf("decode vectors: %v", err)
	}
	for _, vector := range vectors.EnvNames {
		if got := cliSensitiveEnvKey(vector.Name); got != vector.Sensitive {
			t.Errorf("cliSensitiveEnvKey(%q) = %v, want %v", vector.Name, got, vector.Sensitive)
		}
	}
}

// The CLI classifies free-text protocol values and env value shapes as the
// controller does, and lists a nested literal for scrubbing.
func TestRuntimeOverrideFreeTextMatchesSharedVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "pkg", "api", "testdata", "runtime_credential_vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		FreeText []struct {
			Key        string `json:"key"`
			Value      string `json:"value"`
			Capability bool   `json:"capability"`
			Carries    bool   `json:"carries"`
			Literal    string `json:"literal"`
		} `json:"free_text"`
		EnvValues []struct {
			Value     string `json:"value"`
			Sensitive bool   `json:"sensitive"`
		} `json:"env_values"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil || len(vectors.FreeText) == 0 || len(vectors.EnvValues) == 0 {
		t.Fatalf("decode vectors: %v", err)
	}
	for _, vector := range vectors.FreeText {
		bearing := cliFreeTextSecretBearing(vector.Key, vector.Value)
		if vector.Capability {
			bearing = bearing || cliCredentialCapabilityKey(vector.Key) && !cliRuntimeOverrideExactSecretPattern.MatchString(strings.TrimSpace(vector.Value))
		}
		if bearing != vector.Carries {
			t.Errorf("free text (%q, %q, capability=%v) = %v, want %v", vector.Key, vector.Value, vector.Capability, bearing, vector.Carries)
		}
		if vector.Literal != "" && !slices.Contains(cliFreeTextCredentialParts(vector.Value), vector.Literal) {
			t.Errorf("free text %q: literal %q not listed for scrubbing (got %q)", vector.Value, vector.Literal, cliFreeTextCredentialParts(vector.Value))
		}
	}
	for _, vector := range vectors.EnvValues {
		if got := cliSensitiveValue(vector.Value); got != vector.Sensitive {
			t.Errorf("cliSensitiveValue(%q) = %v, want %v", vector.Value, got, vector.Sensitive)
		}
	}
}

// A signed (sig=) URL in any native protocol URL leaf is scrubbed and warned
// about, as the controller seals it; a URL whose credentials are all
// references is not.
func TestRuntimeOverrideProtocolURLLeavesMatchController(t *testing.T) {
	const signed = "https://acct.blob.example/c?sv=2022-11-02&sig=sigleaf-4401"
	for name, raw := range map[string]string{
		"eventhubs checkpoint": `{"eventhubs":{"checkpoint_container_url":"` + signed + `"}}`,
		"schema registry":      `{"kafka":{"schema_registry_url":"` + signed + `"}}`,
		"oauth token url":      `{"kafka":{"oauth":{"token_url":"` + signed + `"}}}`,
		"kafka broker":         `{"kafka":{"brokers":["` + signed + `"]}}`,
		"jms broker":           `{"jms":{"broker_url":"` + signed + `"}}`,
		"network address":      `{"network":{"address":"` + signed + `"}}`,
		"appium hub":           `{"appium":{"server_url":"` + signed + `"}}`,
		"app reference":        `{"appium":{"app":{"ref":"` + signed + `"}}}`,
	} {
		overrides, err := parseRuntimeOverridesJSON([]byte(raw))
		if err != nil {
			t.Fatalf("%s: parse: %v", name, err)
		}
		rc, err := withRuntimeOverrideCredentialRedaction(nil, overrides)
		if err != nil {
			t.Fatalf("%s: register credentials: %v", name, err)
		}
		if output := scrubCLIText("err: "+signed+" end", rc); strings.Contains(output, "sigleaf-4401") {
			t.Errorf("%s: signature printed: %s", name, output)
		}
		if runtimeOverrideServiceAccountWarning(runArgs{apiKey: "k", runtimeOverrides: overrides}) == "" {
			t.Errorf("%s: no service-account warning", name)
		}
	}
	for name, raw := range map[string]string{
		"appium reference userinfo":   `{"appium":{"server_url":"https://{{secret.HUB_USER}}:{{secret.HUB_KEY}}@hub.example/wd/hub"}}`,
		"schema registry reference":   `{"kafka":{"schema_registry_url":"https://{{secret.SR_USER}}:{{secret.SR_PASS}}@sr.example"}}`,
		"jms broker reference":        `{"jms":{"broker_url":"amqps://{{secret.JMS_USER}}:{{secret.JMS_PASS}}@b.example:5671"}}`,
		"query reference":             `{"appium":{"server_url":"https://hub.example/wd/hub?token={{secret.SAS}}"}}`,
		"signature reference":         `{"eventhubs":{"checkpoint_container_url":"https://acct.blob.example/c?sv=1&sig={{secret.SAS_SIG}}"}}`,
		"base url reference userinfo": `{"base_url":"https://{{secret.U}}:{{secret.P}}@api.example"}`,
	} {
		overrides, err := parseRuntimeOverridesJSON([]byte(raw))
		if err != nil {
			t.Fatalf("%s: parse: %v", name, err)
		}
		if len(overrides.credentials) != 0 {
			t.Errorf("%s: credentials = %q, want none", name, overrides.credentials)
		}
		if got := runtimeOverrideServiceAccountWarning(runArgs{apiKey: "k", runtimeOverrides: overrides}); got != "" {
			t.Errorf("%s: false service-account warning", name)
		}
	}
}

// The CLI canonicalizes every shared override_fields vector as the controller
// does (pkg/api/testdata/runtime_override_field_paths.json, which has a
// mixed-case key for every map-typed override field).
func TestCLICanonicalOverrideFieldMatchesControllerVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "pkg", "api", "testdata", "runtime_override_field_paths.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Paths []struct{ Raw, Want string } `json:"paths"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil || len(vectors.Paths) == 0 {
		t.Fatalf("decode override field path vectors: %v", err)
	}
	for _, vector := range vectors.Paths {
		if got := cliCanonicalOverrideField(vector.Raw); got != vector.Want {
			t.Errorf("cliCanonicalOverrideField(%q) = %q, want the controller's %q", vector.Raw, got, vector.Want)
		}
	}
}

// Past a map-typed field the rest of an override_fields path is the map key
// and keeps its case, as the controller keeps it.
func TestCLICanonicalOverrideFieldKeepsMapKeyCase(t *testing.T) {
	for raw, want := range map[string]string{
		"grpc.metadata.Authorization":          "grpc.metadata.Authorization",
		"GRPC.Metadata.Authorization":          "grpc.metadata.Authorization",
		"kafka.properties.SSL.Key.Password":    "kafka.properties.SSL.Key.Password",
		"jms.properties.Solace_JMS_Password":   "jms.properties.Solace_JMS_Password",
		"appium.capabilities.appium:unlockKey": "appium.capabilities.appium:unlockKey",
		"http.default_headers.X-Api-Key":       "http.default_headers.X-Api-Key",
		"config.HTTP.Auth.Password":            "http.auth.password",
		"browser_config.proxy.Password":        "browser.proxy.password",
		"env.Api_Token":                        "env.Api_Token",
	} {
		if got := cliCanonicalOverrideField(raw); got != want {
			t.Errorf("cliCanonicalOverrideField(%q) = %q, want %q", raw, got, want)
		}
	}
	// So a masked value under a listed metadata key is refused by the CLI.
	_, err := parseRuntimeOverridesJSON([]byte(`{"grpc":{"metadata":{"Authorization":"[REDACTED]"}},"override_fields":["grpc.metadata.Authorization"]}`))
	if err == nil || !strings.Contains(err.Error(), "grpc.metadata.Authorization") {
		t.Fatalf("masked metadata value = %v, want the CLI refusal naming the path", err)
	}
}

// A masked value copied from the dashboard under a listed mixed-case map key
// is refused before the script upload, as the controller refuses it after.
// (A JAAS config is free text, a credential only when it carries one, so a
// bare [REDACTED] there is a plain value to the controller and to the CLI.)
func TestRuntimeOverrideRedactedMapKeyValuesAreRefusedBeforeUpload(t *testing.T) {
	for _, row := range []string{
		`{"override_fields":["grpc.metadata.Authorization"],"grpc":{"metadata":{"Authorization":"[REDACTED]"}}}`,
		`{"override_fields":["kafka.properties.SSL.Key.Password"],"kafka":{"properties":{"SSL.Key.Password":"[REDACTED]"}}}`,
		`{"override_fields":["appium.capabilities.appium:accessKey"],"appium":{"capabilities":{"appium:accessKey":"[REDACTED]"}}}`,
		`{"override_fields":["GRPC.Metadata.X-Api-Key"],"grpc":{"metadata":{"X-Api-Key":"[REDACTED]"}}}`,
	} {
		if _, err := parseRuntimeOverridesJSON([]byte(row)); err == nil || !strings.Contains(err.Error(), "is [REDACTED]") {
			t.Errorf("%s: err = %v, want the [REDACTED] refusal", row, err)
		}
	}
	if _, err := parseRuntimeOverridesJSON([]byte(`{"override_fields":["kafka.properties.Sasl.Jaas.Config"],"kafka":{"properties":{"Sasl.Jaas.Config":"[REDACTED]"}}}`)); err != nil {
		t.Errorf("a bare [REDACTED] JAAS config: err = %v, want a plain value", err)
	}
}

// TestRunTestReportsIgnoredRuntimeOverrideFields drives `apexctl run --api`
// in a child process. The controller accepts the create (201) and names, in
// ignored_runtime_fields, the value the partial row held at a path its
// override_fields do not list (the docs/RUNTIME_SETTINGS_PARITY.md example).
// apexctl warns about each path once and still starts the run.
func TestRunTestReportsIgnoredRuntimeOverrideFields(t *testing.T) {
	if raw := os.Getenv("APEXLOAD_TEST_RUN_IGNORED_RUNTIME_FIELDS_ARGS"); raw != "" {
		var args []string
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			t.Fatalf("child args: %v", err)
		}
		os.Args = append([]string{"apexctl", "run"}, args...)
		runTest()
		return
	}
	const ignored = "runtime_settings.http.request_timeout_ms"
	creates, starts := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/dsl/config-catalog":
			_, _ = w.Write([]byte(`{"capabilities":["runtime_overrides_partial"]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/scripts":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"script-1"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tests":
			creates++
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"t1","status":"pending","runtime_settings":{"override_fields":["think_time.type"],"think_time":{"type":"none"}},"ignored_runtime_fields":["` + ignored + `","` + ignored + `"]}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/tests/t1"):
			starts++
			http.Error(w, "stop", http.StatusInternalServerError)
		default:
			http.Error(w, "stop", http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	script := writeTempScript(t, `{"name":"overrides","protocol":"http","config":{"base_url":"https://example.com"},"actions":[{"name":"home","type":"request","method":"GET","target":"/"}]}`)
	overrides := `{"override_fields":["think_time.type"],"think_time":{"type":"none"},"http":{"request_timeout_ms":5000}}`
	args, _ := json.Marshal([]string{"--api", server.URL, "--script", script, "--vusers", "1", "--duration", "1s", "--format", "text", "--runtime-overrides", overrides})
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunTestReportsIgnoredRuntimeOverrideFields$")
	cmd.Env = append(os.Environ(), "APEXLOAD_TEST_RUN_IGNORED_RUNTIME_FIELDS_ARGS="+string(args), "APEXLOAD_API_KEY=", "APEXLOAD_BEARER_TOKEN=")
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	_ = cmd.Run()
	if creates != 1 || starts == 0 {
		t.Fatalf("creates = %d, start-stage requests = %d, want the created run started\nstdout: %s\nstderr: %s", creates, starts, stdout.String(), stderr.String())
	}
	want := "warning: the controller ignored the --runtime-overrides value at " + ignored
	if got := strings.Count(stderr.String(), want); got != 1 {
		t.Fatalf("stderr reports %q %d times, want once:\n%s", want, got, stderr.String())
	}
}
