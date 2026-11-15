package api

import (
	"encoding/json"
	"os"
	"path/filepath"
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
// for plain usernames, which a run seals and a read masks as identities while
// a plan may hold them typed (they are not credentials, decision 8). A
// credential-shaped username (the URL probe) must be a reference in a plan
// too, so a shaped identity reads like a url leaf on these probes
// (runtimeLeafClassEquivalent).
var runtimeLeafClasses = map[[6]bool]string{
	{true, true, true, true, true, true}:       "secret",
	{false, false, false, true, true, true}:    "url",
	{true, true, false, true, true, true}:      "identity",
	{false, false, false, false, false, false}: "plain",
}

// runtimeLeafClassEquivalent reports whether the inventory's class for a leaf
// matches the class the probes derived: a shaped identity (sealed only when
// credential-shaped) answers both probes exactly like a url leaf.
func runtimeLeafClassEquivalent(inventory, derived string) bool {
	return inventory == derived || inventory == "shaped_identity" && derived == "url"
}

// Every string leaf of the HTTP, SOAP and browser sections is classified,
// and the run-side protect pass, the masked read and the plan write rule
// agree on it. A new string field fails here until it is listed in
// testdata/runtime_credential_leaves.json with the class all three give it,
// and a masked read saved back restores the stored value.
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
		// The editor echoes its masked read back on save; reconcile must
		// restore the stored value from it, or the save would drop it. A
		// session identity's mask is restored by its username, so the echo
		// row names one.
		prior := cloneRuntimeSettings(overrides)
		if browser := prior.BrowserConfig; browser != nil && browser.Session != nil {
			for index := range browser.Session.Identities {
				if browser.Session.Identities[index].Username == "" {
					browser.Session.Identities[index].Username = "svc-user"
				}
			}
		}
		echo := maskRuntimeSettingsForEditor(prior)
		if editorOut, _ := json.Marshal(echo); !strings.Contains(string(editorOut), typed) {
			restored, _ := json.Marshal(reconcileGroupRuntimeSecrets(echo, prior))
			stored, _ := json.Marshal(prior)
			if string(restored) != string(stored) {
				t.Errorf("%s: a masked echo reconciles to %s, want the stored %s", path, restored, stored)
			}
		}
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
	want := loadRuntimeLeafInventory(t)
	for path, class := range got {
		if !runtimeLeafClassEquivalent(want[path], class) {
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

// loadRuntimeLeafInventory reads every HTTP, SOAP and browser string leaf
// with its class (runtimeLeafClasses) from testdata/runtime_credential_leaves.json,
// the inventory cmd/apexctl and the dashboard check their rules against.
func loadRuntimeLeafInventory(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "runtime_credential_leaves.json"))
	if err != nil {
		t.Fatal(err)
	}
	var inventory struct {
		Leaves map[string]string `json:"leaves"`
	}
	if err := json.Unmarshal(raw, &inventory); err != nil {
		t.Fatal(err)
	}
	return inventory.Leaves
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
	reconcileHTTPSecrets(echo, overrides.HTTP, nil)
	if echo.Proxy.PACURL != stored {
		t.Fatalf("reconciled PAC URL = %q, want the stored value", echo.Proxy.PACURL)
	}
}
