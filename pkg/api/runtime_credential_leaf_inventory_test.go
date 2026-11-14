package api

import (
	"encoding/json"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// runtimeStringLeafPaths lists the string leaves of a config struct by JSON
// path: nested structs and pointers are walked, a slice contributes its
// first element ("0"). Maps are left out: their keys are classified by the
// header and env name rules (testdata/runtime_credential_vectors.json).
func runtimeStringLeafPaths(prefix string, typ reflect.Type) []string {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	switch typ.Kind() {
	case reflect.String:
		return []string{prefix}
	case reflect.Slice, reflect.Array:
		return runtimeStringLeafPaths(prefix+".0", typ.Elem())
	case reflect.Struct:
		var out []string
		for index := 0; index < typ.NumField(); index++ {
			field := typ.Field(index)
			if !field.IsExported() {
				continue
			}
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name == "-" {
				continue
			}
			if name == "" || field.Anonymous {
				out = append(out, runtimeStringLeafPaths(prefix, field.Type)...)
				continue
			}
			out = append(out, runtimeStringLeafPaths(prefix+"."+name, field.Type)...)
		}
		return out
	}
	return nil
}

// runtimeOverrideRowWithLeaf builds a row holding value at a JSON path.
func runtimeOverrideRowWithLeaf(t *testing.T, path, value string) *RuntimeSettingsOverride {
	t.Helper()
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
	var overrides *RuntimeSettingsOverride
	if err := json.Unmarshal(raw, &overrides); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return overrides
}

// runtimeLeafClasses names how the run-side protect pass (sealed), the
// masked read (masked) and the plan write rule (plan) treat a typed value
// and a URL with literal userinfo at a leaf. Only these combinations are
// coherent: plan refuses exactly what a run seals and a read masks, except
// for usernames, which a run seals and a read masks as identities while a
// plan may hold them typed (they are not credentials, decision 8).
var runtimeLeafClasses = map[[6]bool]string{
	{true, true, true, true, true, true}:       "secret",
	{false, false, false, true, true, true}:    "url",
	{true, true, false, true, true, false}:     "identity",
	{false, false, false, true, true, false}:   "shaped_identity",
	{false, false, false, false, false, false}: "plain",
}

// Every string leaf of the HTTP, SOAP and browser sections is classified,
// and the run-side protect pass, the masked read and the plan write rule
// agree on it. A new string field fails here until it is listed in
// runtimeLeafInventory with the class all three give it.
func TestRuntimeOverrideStringLeavesAreClassifiedAlike(t *testing.T) {
	const typed = "typed-leaf-4471"
	script := &dsl.Script{Protocol: "http", Actions: []dsl.Action{{Name: "request", Type: "request", Target: "/"}}}
	var paths []string
	paths = append(paths, runtimeStringLeafPaths("http", reflect.TypeOf(dsl.HTTPConfig{}))...)
	paths = append(paths, runtimeStringLeafPaths("soap", reflect.TypeOf(dsl.SOAPConfig{}))...)
	paths = append(paths, runtimeStringLeafPaths("browser_config", reflect.TypeOf(dsl.BrowserConfig{}))...)
	sort.Strings(paths)
	classify := func(path, value string) (sealed, masked, planned bool) {
		overrides := runtimeOverrideRowWithLeaf(t, path, value)
		_, values, err := protectRuntimeOverrideSecrets("test-id", -1, script, overrides, false)
		sealed = err != nil || len(values) > 0
		out, _ := json.Marshal(maskRuntimeSettings(overrides))
		masked = !strings.Contains(string(out), typed)
		planned = len(executionPlanTypedCredentialPaths(overrides)) > 0
		return sealed, masked, planned
	}
	got := map[string]string{}
	for _, path := range paths {
		plainSealed, plainMasked, plainPlanned := classify(path, typed)
		urlSealed, urlMasked, urlPlanned := classify(path, "https://ops:"+typed+"@leaf.example.test/")
		class, ok := runtimeLeafClasses[[6]bool{plainSealed, plainMasked, plainPlanned, urlSealed, urlMasked, urlPlanned}]
		if !ok {
			t.Errorf("%s: consumers disagree (typed: sealed=%v masked=%v plan=%v; url: sealed=%v masked=%v plan=%v)",
				path, plainSealed, plainMasked, plainPlanned, urlSealed, urlMasked, urlPlanned)
			continue
		}
		got[path] = class
	}
	if testing.Verbose() {
		keys := make([]string, 0, len(got))
		for path := range got {
			keys = append(keys, path)
		}
		sort.Strings(keys)
		for _, path := range keys {
			t.Logf("INV\t%q: %q,", path, got[path])
		}
	}
	want := runtimeLeafInventory
	for path, class := range got {
		if want[path] != class {
			t.Errorf("%s: classified %q, inventory lists %q", path, class, want[path])
		}
	}
	for path := range want {
		if _, ok := got[path]; !ok {
			t.Errorf("%s: listed in the inventory but no longer a string leaf", path)
		}
	}
	if len(got) < 20 {
		t.Fatalf("walked %d leaves, want the HTTP, SOAP and browser string leaves", len(got))
	}
}

// runtimeLeafInventory is every HTTP, SOAP and browser string leaf with its
// class (runtimeLeafClasses). Header values (http.default_header_list.0.value)
// classify as url here because the walk's header has no name; header names
// are pinned by the shared vectors.
var runtimeLeafInventory = map[string]string{
	"browser_config.capture_screenshots":                "plain",
	"browser_config.client_certificates.0.cert_path":    "plain",
	"browser_config.client_certificates.0.key_path":     "plain",
	"browser_config.client_certificates.0.origin":       "plain",
	"browser_config.client_certificates.0.passphrase":   "secret",
	"browser_config.client_certificates.0.pfx_path":     "plain",
	"browser_config.device_profile":                     "plain",
	"browser_config.download_resources":                 "plain",
	"browser_config.engine":                             "plain",
	"browser_config.har_artifact_dir":                   "plain",
	"browser_config.har_capture":                        "plain",
	"browser_config.har_capture_policy":                 "plain",
	"browser_config.http_credentials.origin":            "plain",
	"browser_config.http_credentials.password":          "secret",
	"browser_config.http_credentials.send":              "plain",
	"browser_config.http_credentials.username":          "identity",
	"browser_config.locale":                             "plain",
	"browser_config.orientation":                        "plain",
	"browser_config.proxy.bypass":                       "plain",
	"browser_config.proxy.password":                     "secret",
	"browser_config.proxy.server":                       "url",
	"browser_config.proxy.username":                     "identity",
	"browser_config.quic":                               "plain",
	"browser_config.session.identities.0.password":      "secret",
	"browser_config.session.identities.0.storage_state": "secret",
	"browser_config.session.identities.0.username":      "plain",
	"browser_config.session.jwt.audience":               "plain",
	"browser_config.session.jwt.client_id":              "plain",
	"browser_config.session.jwt.login_url":              "plain",
	"browser_config.session.jwt.private_key":            "secret",
	"browser_config.session.jwt.start_url":              "plain",
	"browser_config.session.preflight_url":              "plain",
	"browser_config.session.strategy":                   "plain",
	"browser_config.storage_state":                      "secret",
	"browser_config.system_language":                    "plain",
	"browser_config.timezone":                           "plain",
	"browser_config.user_agent":                         "plain",
	"http.accept_encoding":                              "plain",
	"http.accept_language":                              "plain",
	"http.aura_recorded_failures":                       "plain",
	"http.auth.domain":                                  "plain",
	"http.auth.hosts.0":                                 "plain",
	"http.auth.password":                                "secret",
	"http.auth.token":                                   "secret",
	"http.auth.type":                                    "plain",
	"http.auth.username":                                "shaped_identity",
	"http.cache_excluded_mime_types.0":                  "plain",
	"http.default_header_list.0.name":                   "plain",
	"http.default_header_list.0.value":                  "url",
	"http.html_excluded_mime_types.0":                   "plain",
	"http.html_parse_mode":                              "plain",
	"http.ip_version":                                   "plain",
	"http.proxy.no_proxy.0":                             "plain",
	"http.proxy.pac_url":                                "url",
	"http.proxy.password":                               "secret",
	"http.proxy.url":                                    "url",
	"http.proxy.username":                               "identity",
	"http.proxy_mode":                                   "plain",
	"http.quic.alt_svc_cache":                           "plain",
	"http.tls.ca_cert_file":                             "plain",
	"http.tls.client_cert_file":                         "plain",
	"http.tls.client_key_file":                          "plain",
	"http.tls.max_version":                              "plain",
	"http.tls.min_version":                              "plain",
	"http.user_agent":                                   "plain",
	"http.version":                                      "plain",
	"soap.version":                                      "plain",
	"soap.ws_security.username_token.password":          "secret",
	"soap.ws_security.username_token.password_type":     "plain",
	"soap.ws_security.username_token.username":          "shaped_identity",
}

// A PAC file URL's credentials are sealed at run, masked on read and
// restored from the stored value when the masked read is saved back.
func TestRuntimeOverridePACURLCredentialsRoundTrip(t *testing.T) {
	const stored = "https://ops:pac-secret-7731@pac.example.test/proxy.pac"
	script := &dsl.Script{Protocol: "http", Actions: []dsl.Action{{Name: "request", Type: "request", Target: "/"}}}
	overrides := &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{Proxy: dsl.ProxyConfig{PACURL: stored}}}
	protected, values, err := protectRuntimeOverrideSecrets("test-id", -1, script, overrides, false)
	if err != nil || len(values) != 1 || strings.Contains(protected.HTTP.Proxy.PACURL, "pac-secret-7731") {
		t.Fatalf("protect = (%q, %v, %v), want the PAC URL sealed", protected.HTTP.Proxy.PACURL, values, err)
	}
	masked := maskRuntimeSettings(overrides).HTTP.Proxy.PACURL
	if strings.Contains(masked, "pac-secret-7731") {
		t.Fatalf("masked PAC URL = %q", masked)
	}
	echo := &dsl.HTTPConfig{Proxy: dsl.ProxyConfig{PACURL: masked}}
	reconcileHTTPSecrets(echo, overrides.HTTP)
	if echo.Proxy.PACURL != stored {
		t.Fatalf("reconciled PAC URL = %q, want the stored value", echo.Proxy.PACURL)
	}
}
