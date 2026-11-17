package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// A requirement checked outside its own route carries the scope it needs, and
// a service account is held to it as well as to the route's scope. Matching
// the route alone let a write-only account pass a re-check meant to require
// the read scope.
func TestAuthorizeAccessRequirementHoldsServiceAccountsToTheRequirementScope(t *testing.T) {
	store, err := storage.NewSQLiteStore(t.TempDir() + "/scope.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	user := &AuthenticatedUser{Subject: "svc", GlobalRoles: map[string]struct{}{RoleSystemAdmin: {}}}
	readRequirement := withServiceAccountScope(viewerGlobalAccess(), "read")
	// A write route: the middleware's own requirement asks for scripts:write.
	route := func() *http.Request {
		return httptest.NewRequest(http.MethodPost, "/api/v1/projects/p/live-tables/t/save-as-pool", nil)
	}
	for _, tc := range []struct {
		name   string
		scopes []string
		want   bool
	}{
		{"route scope only", []string{"scripts:write"}, false},
		{"requirement scope only", []string{"read"}, false},
		{"both scopes", []string{"scripts:write", "read"}, true},
		{"wildcard", []string{"*"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			resolution := authResolution{User: user, ServiceAccount: &AuthenticatedServiceAccount{ID: tc.name, Scopes: tc.scopes}}
			if got := authorizeAccessRequirement(response, route(), store, resolution, readRequirement); got != tc.want {
				t.Fatalf("allowed = %v (%d %s), want %v", got, response.Code, response.Body.String(), tc.want)
			}
		})
	}
	// A person signed in (no service account) is not held to token scopes.
	if !authorizeAccessRequirement(httptest.NewRecorder(), route(), store, authResolution{User: user}, readRequirement) {
		t.Fatal("a user without a service account was refused")
	}
	// A request built only to carry a check matches no route: it is held to the
	// requirement's scope alone, not to the route fallback's invented "write".
	synthetic := httptest.NewRequest(http.MethodPost, "/", nil)
	for scopes, want := range map[string]bool{"read": true, "write": false, "scripts:write": false} {
		resolution := authResolution{User: user, ServiceAccount: &AuthenticatedServiceAccount{ID: scopes, Scopes: []string{scopes}}}
		if got := authorizeAccessRequirement(httptest.NewRecorder(), synthetic, store, resolution, readRequirement); got != want {
			t.Fatalf("synthetic check with %s = %v, want %v", scopes, got, want)
		}
	}
	// The middleware checking a route against its own requirement is unchanged.
	if got := scopesForRequirement(route(), withServiceAccountScope(viewerGlobalAccess(), "scripts:write")); len(got) != 1 || got[0] != "scripts:write" {
		t.Fatalf("route's own requirement scopes = %v, want [scripts:write]", got)
	}
}
