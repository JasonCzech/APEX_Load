package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// An absent optional claim must read as "" — fmt.Sprint(nil) produced the
// literal "<nil>", which was persisted as users' email and UPN.
func TestStringClaimTreatsMissingAndStructuredClaimsAsEmpty(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
		want  string
	}{
		{"missing", nil, ""},
		{"string", "alice@example.com", "alice@example.com"},
		{"json number", json.Number("42"), "42"},
		{"float", float64(7), "7"},
		{"bool", true, ""},
		{"array", []any{"a", "b"}, ""},
		{"object", map[string]any{"a": 1}, ""},
	} {
		if got := stringClaim(tc.value); got != tc.want {
			t.Errorf("%s: stringClaim(%v) = %q, want %q", tc.name, tc.value, got, tc.want)
		}
	}
}

func TestSanitizeReturnToRejectsOversizedPaths(t *testing.T) {
	if got := sanitizeReturnTo("/#/access?tab=users"); got != "/#/access?tab=users" {
		t.Fatalf("ordinary path = %q", got)
	}
	if got := sanitizeReturnTo("/" + strings.Repeat("a", maxReturnToLength)); got != defaultOIDCReturnTo {
		t.Fatalf("oversized return_to was accepted (%d bytes)", len(got))
	}
}

func TestLoginRateLimitClientIPTrustsForwardedForOnlyFromTrustedProxies(t *testing.T) {
	settings := AuthSettings{TrustedProxyCIDRs: []string{"10.0.0.0/8"}}
	request := func(remote, forwarded string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/auth/login", nil)
		r.RemoteAddr = remote
		if forwarded != "" {
			r.Header.Set("X-Forwarded-For", forwarded)
		}
		return r
	}
	for _, tc := range []struct {
		name, remote, forwarded, want string
		settings                      AuthSettings
	}{
		{"direct client ignores header", "203.0.113.9:4000", "198.51.100.1", "203.0.113.9", settings},
		{"trusted proxy uses client hop", "10.1.2.3:4000", "198.51.100.1", "198.51.100.1", settings},
		{"right-most untrusted hop wins over spoofed left", "10.1.2.3:4000", "6.6.6.6, 198.51.100.1, 10.9.9.9", "198.51.100.1", settings},
		{"no proxies configured uses peer", "10.1.2.3:4000", "198.51.100.1", "10.1.2.3", AuthSettings{}},
		{"trusted proxy without header uses peer", "10.1.2.3:4000", "", "10.1.2.3", settings},
		{"malformed hop falls back to peer", "10.1.2.3:4000", "not-an-ip", "10.1.2.3", settings},
		{"hop with port (Application Gateway)", "10.1.2.3:4000", "198.51.100.1:51234", "198.51.100.1", settings},
		{"bracketed IPv6 hop with port", "10.1.2.3:4000", "[2001:db8::1]:443", "2001:db8::1", settings},
	} {
		if got := loginRateLimitClientIP(request(tc.remote, tc.forwarded), tc.settings); got == nil || got.String() != tc.want {
			t.Errorf("%s: client = %v, want %s", tc.name, got, tc.want)
		}
	}
}

func TestServiceAccountCannotOutliveExpiringCaller(t *testing.T) {
	now := time.Now().UTC()
	ceiling := now.Add(time.Hour)
	before, after := now.Add(30*time.Minute), now.Add(2*time.Hour)
	if serviceAccountOutlivesCaller(nil, nil) || serviceAccountOutlivesCaller(&after, nil) {
		t.Fatal("a non-expiring caller was constrained")
	}
	if !serviceAccountOutlivesCaller(nil, &ceiling) {
		t.Fatal("an expiring caller could create a non-expiring account")
	}
	if !serviceAccountOutlivesCaller(&after, &ceiling) {
		t.Fatal("an expiring caller could create a longer-lived account")
	}
	if serviceAccountOutlivesCaller(&before, &ceiling) || serviceAccountOutlivesCaller(&ceiling, &ceiling) {
		t.Fatal("an account within the caller's lifetime was rejected")
	}
}

func TestEntraCookieNameUsesHostPrefixWhenSecure(t *testing.T) {
	secure := AuthSettings{RedirectURL: "https://apex.example.com/api/v1/auth/callback"}
	plain := AuthSettings{RedirectURL: "http://localhost:8080/api/v1/auth/callback"}
	if got := entraCookie(secure, entraSessionCookie); got != "__Host-"+entraSessionCookie {
		t.Fatalf("secure cookie name = %q", got)
	}
	if !productionMode() {
		if got := entraCookie(plain, entraSessionCookie); got != entraSessionCookie {
			t.Fatalf("plain-http cookie name = %q", got)
		}
	}
	recorder := httptest.NewRecorder()
	if err := (&Server{}).setEntraCookie(recorder, secure, strings.Repeat("s", 32), entraBrowserCookie, "v", "/api/v1/auth", time.Now().Add(time.Minute)); err == nil {
		t.Fatal("a non-root Entra cookie path was accepted")
	}
}

func TestEntraGraphPermanentErrorsBackOffLonger(t *testing.T) {
	for _, code := range []string{"permission_denied", "invalid_object_id"} {
		if !entraGraphPermanentError(code) {
			t.Errorf("%s should back off for %s", code, entraGraphPermanentRetry)
		}
	}
	// Shared-token failures pause refresh app-wide for a minute instead.
	for _, code := range []string{"throttled", "unavailable", "invalid_response", "credential_unavailable"} {
		if entraGraphPermanentError(code) {
			t.Errorf("%s is transient", code)
		}
	}
}

func TestGraphRetryAfterIsCapped(t *testing.T) {
	if got := graphRetryAfter("86400"); got != maxGraphRetryAfter {
		t.Fatalf("Retry-After of a day = %s, want cap %s", got, maxGraphRetryAfter)
	}
	if got := graphRetryAfter("30"); got != 30*time.Second {
		t.Fatalf("Retry-After 30 = %s", got)
	}
	if got := graphRetryAfter(""); got != time.Minute {
		t.Fatalf("missing Retry-After = %s", got)
	}
}

func TestServiceAccountPureDeactivationIsTheOnlyExemptUpdate(t *testing.T) {
	no, yes := false, true
	never := ""
	if !serviceAccountUpdateIsPureDeactivation(AuthServiceAccountUpdateRequest{Active: &no}) {
		t.Fatal("a pure deactivation was not exempt")
	}
	for name, req := range map[string]AuthServiceAccountUpdateRequest{
		"activation":           {Active: &yes},
		"deactivate and roles": {Active: &no, GlobalRoles: &[]string{RoleSystemAdmin}},
		"deactivate and never": {Active: &no, ExpiresAt: &never},
		"roles only":           {GlobalRoles: &[]string{RoleViewer}},
	} {
		if serviceAccountUpdateIsPureDeactivation(req) {
			t.Errorf("%s was exempt from the outlive rule", name)
		}
	}
}
