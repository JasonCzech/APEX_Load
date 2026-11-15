package api

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/scrub"
)

// Every credential leaf a run seals reads back masked, never as the
// controller-reserved reference it is stored as, in both the hash form and
// the editor form; the editor form saved back restores the stored reference.
func TestSealedRuntimeOverrideLeavesNeverReadAsReservedReferences(t *testing.T) {
	const typed = "sealed-leaf-5523"
	script := &dsl.Script{Protocol: "http", Actions: []dsl.Action{{Name: "request", Type: "request", Target: "/"}}}
	inventory := loadRuntimeLeafInventory(t)
	paths := make([]string, 0, len(inventory)+2)
	for path, class := range inventory {
		if class != "plain" {
			paths = append(paths, path)
		}
	}
	paths = append(paths, "base_url", "env.API_TOKEN", "env.CALLBACK")
	sort.Strings(paths)
	sealedAny := 0
	for _, path := range paths {
		for _, value := range []string{typed, "Bearer " + typed, "https://ops:" + typed + "@leaf.example.test/"} {
			var row *RuntimeSettingsOverride
			if key, ok := strings.CutPrefix(path, "env."); ok {
				row = &RuntimeSettingsOverride{Env: map[string]string{key: value}}
			} else {
				row = runtimeOverrideRowWithLeaf(t, path, value)
			}
			if browser := row.BrowserConfig; browser != nil && browser.Session != nil {
				for index := range browser.Session.Identities {
					if browser.Session.Identities[index].Username == "" {
						browser.Session.Identities[index].Username = "svc-user"
					}
				}
			}
			protected, values, err := protectRuntimeOverrideSecrets("scenario-1", 0, script, row, false)
			if err != nil || len(values) == 0 {
				continue
			}
			sealedAny++
			for name, mask := range map[string]func(*RuntimeSettingsOverride) *RuntimeSettingsOverride{
				"maskRuntimeSettings":          maskRuntimeSettings,
				"maskRuntimeSettingsForEditor": maskRuntimeSettingsForEditor,
			} {
				out, _ := json.Marshal(mask(protected))
				if strings.Contains(string(out), runtimeOverrideSecretPrefix) || strings.Contains(string(out), typed) {
					t.Errorf("%s=%q: %s reads %s", path, value, name, out)
				}
			}
			echo := maskRuntimeSettingsForEditor(protected)
			restored, _ := json.Marshal(reconcileGroupRuntimeSecrets(echo, protected))
			stored, _ := json.Marshal(protected)
			if string(restored) != string(stored) {
				t.Errorf("%s=%q: the masked echo reconciles to %s, want the stored %s", path, value, restored, stored)
			}
		}
	}
	if sealedAny < 20 {
		t.Fatalf("sealed %d leaf values, want every credential leaf", sealedAny)
	}
}

// A signature (sig=, *signature) or qualified API key (subscription-key) in a
// base URL, proxy URL, PAC URL or browser proxy server is a credential: a run
// seals it, a read masks that query value only, and a plan refuses it typed.
// A bare code= (an OAuth callback) is not one.
func TestRuntimeOverrideURLSignatureQueriesAreCredentials(t *testing.T) {
	script := &dsl.Script{Protocol: "http", Actions: []dsl.Action{{Name: "request", Type: "request", Target: "/"}}}
	leaves := []string{"base_url", "http.proxy.url", "http.proxy.pac_url", "browser_config.proxy.server"}
	for _, leaf := range leaves {
		for _, query := range []string{"sig=sas-signature-8812", "X-Amz-Signature=sas-signature-8812", "subscription-key=sas-signature-8812"} {
			value := "https://acct.example.test/p.pac?sv=2022-11-02&" + query
			row := runtimeOverrideRowWithLeaf(t, leaf, value)
			protected, values, err := protectRuntimeOverrideSecrets("scenario-1", 0, script, row, false)
			if err != nil || len(values) != 1 {
				t.Errorf("%s ?%s: protect = (%v, %v), want it sealed", leaf, query, values, err)
				continue
			}
			if out, _ := json.Marshal(protected); strings.Contains(string(out), "sas-signature-8812") {
				t.Errorf("%s ?%s: stored %s", leaf, query, out)
			}
			masked, _ := json.Marshal(maskRuntimeSettingsForEditor(row))
			if strings.Contains(string(masked), "sas-signature-8812") || !strings.Contains(string(masked), "acct.example.test") {
				t.Errorf("%s ?%s: masked read %s, want only the query value hidden", leaf, query, masked)
			}
			if paths := executionPlanTypedCredentialPaths(row); len(paths) != 1 {
				t.Errorf("%s ?%s: plan rule = %v, want it refused typed", leaf, query, paths)
			}
		}
		row := runtimeOverrideRowWithLeaf(t, leaf, "https://app.example.test/callback?code=abc123&state=xyz")
		if _, values, err := protectRuntimeOverrideSecrets("scenario-1", 0, script, row, false); err != nil || len(values) != 0 {
			t.Errorf("%s ?code=: protect = (%v, %v), want it kept", leaf, values, err)
		}
	}
	// A masked signature echoed back restores the stored one.
	prior := "https://acct.example.test/c?sv=2022-11-02&sig=sas-signature-8812"
	echo := maskURLSecrets(prior)
	if echo == prior {
		t.Fatalf("maskURLSecrets(%q) did not mask the signature", prior)
	}
	if got := reconcileMaskedURL(echo, prior); got != prior {
		t.Fatalf("reconcileMaskedURL(%q) = %q, want %q", echo, got, prior)
	}
}

// The editor projection keeps a project-secret reference readable in every
// HTTP, SOAP and browser credential leaf, as for env and protocol leaves; the
// hash form masks it, and a controller-reserved reference is masked in both.
func TestEditorProjectionKeepsProjectSecretReferencesReadable(t *testing.T) {
	const ref = "{{secret.API_TOKEN}}"
	const reserved = "{{secret.APEX_RUNTIME_OVERRIDE_G1_ABCDEF}}"
	build := func(value string) *RuntimeSettingsOverride {
		return &RuntimeSettingsOverride{
			HTTP: &dsl.HTTPConfig{
				Auth:           dsl.AuthConfig{Type: "bearer", Username: value, Password: value, Token: value},
				Proxy:          dsl.ProxyConfig{Username: value, Password: value},
				DefaultHeaders: map[string]string{"X-Api-Key": value},
			},
			SOAP: &dsl.SOAPConfig{WSSecurity: &dsl.SOAPWSSecurityConfig{UsernameToken: &dsl.SOAPUsernameTokenConfig{
				Username: value, Password: value, PasswordType: "PasswordText",
			}}},
			BrowserConfig: &dsl.BrowserConfig{
				HTTPCredentials:    dsl.BrowserHTTPCredentials{Username: value, Password: value},
				Proxy:              dsl.BrowserProxyConfig{Username: value, Password: value},
				ClientCertificates: []dsl.BrowserClientCertificate{{Origin: "https://x.test", Passphrase: value}},
			},
		}
	}
	leaves := func(o *RuntimeSettingsOverride) map[string]string {
		return map[string]string{
			"http.auth.username":                o.HTTP.Auth.Username,
			"http.auth.password":                o.HTTP.Auth.Password,
			"http.auth.token":                   o.HTTP.Auth.Token,
			"http.proxy.username":               o.HTTP.Proxy.Username,
			"http.proxy.password":               o.HTTP.Proxy.Password,
			"http.default_headers.X-Api-Key":    o.HTTP.DefaultHeaders["X-Api-Key"],
			"soap.username":                     o.SOAP.WSSecurity.UsernameToken.Username,
			"soap.password":                     o.SOAP.WSSecurity.UsernameToken.Password,
			"browser.http_credentials.username": o.BrowserConfig.HTTPCredentials.Username,
			"browser.http_credentials.password": o.BrowserConfig.HTTPCredentials.Password,
			"browser.proxy.username":            o.BrowserConfig.Proxy.Username,
			"browser.proxy.password":            o.BrowserConfig.Proxy.Password,
			"browser.client_certificates.0":     o.BrowserConfig.ClientCertificates[0].Passphrase,
		}
	}
	stored := build(ref)
	for path, got := range leaves(maskRuntimeSettingsForEditor(stored)) {
		if got != ref {
			t.Errorf("editor %s = %q, want the readable reference", path, got)
		}
	}
	for path, got := range leaves(maskRuntimeSettings(stored)) {
		if got != scrub.Redacted {
			t.Errorf("hash form %s = %q, want it masked", path, got)
		}
	}
	for path, got := range leaves(maskRuntimeSettingsForEditor(build(reserved))) {
		if got != scrub.Redacted {
			t.Errorf("editor %s with a reserved reference = %q, want it masked", path, got)
		}
	}
	// An Authorization scheme before a reference stays readable too.
	schemed := &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{DefaultHeaders: map[string]string{"Authorization": "Bearer " + ref}}}
	if got := maskRuntimeSettingsForEditor(schemed).HTTP.DefaultHeaders["Authorization"]; got != "Bearer "+ref {
		t.Errorf("editor Authorization = %q, want the readable schemed reference", got)
	}
	// The editor read saved back stores the same references.
	echo := maskRuntimeSettingsForEditor(stored)
	reconciled := reconcileGroupRuntimeSecrets(echo, stored)
	protected, values, err := protectRuntimeOverrideSecrets("scenario-1", 0, nil, reconciled, false)
	if err != nil || len(values) != 0 {
		t.Fatalf("protect(echo) = (%v, %v), want the references kept", values, err)
	}
	want, _ := json.Marshal(stored)
	if got, _ := json.Marshal(protected); string(got) != string(want) {
		t.Fatalf("round trip = %s, want %s", got, want)
	}
}

// A run whose custom proxy URL carries a signature query is sealed whole and
// still creates: the sealed reference is checked once resolved.
func TestRunCreateAcceptsCustomProxyURLWithSignatureQuery(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	server.runner.StoreScript(httpScript("script-sig", "Buyers"))
	body := CreateTestRequest{Name: "Sig", Duration: "1m", Groups: []CreateGroupEntry{{
		Name: "Buyers", ScriptID: "script-sig", VUsers: 1,
		RuntimeSettings: &RuntimeSettingsOverride{HTTP: &dsl.HTTPConfig{
			ProxyMode: "custom",
			Proxy:     dsl.ProxyConfig{URL: "http://proxy.example.test:8080/?sig=abcdef123456"},
		}},
	}}}
	resp := authoringAPIRequest(t, server, http.MethodPost, "/api/v1/tests", body, "")
	if resp.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 body=%s", resp.Code, resp.Body.String())
	}
	if strings.Contains(resp.Body.String(), "abcdef123456") {
		t.Fatalf("run create response leaks the proxy signature: %s", resp.Body.String())
	}
}
