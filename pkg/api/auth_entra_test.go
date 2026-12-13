package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/gorilla/websocket"
	"github.com/jasonczech/apexload/pkg/storage"
	"golang.org/x/oauth2"
)

const entraTestTenant = "25eba706-c5ec-4b83-9496-535256cd7bfa"
const entraTestClient = "e1f1ba07-d1ad-4a40-8040-4d3d913e7ad4"
const entraTestUser = "19381fc7-e92c-474e-ba05-646af0da6781"
const entraTestGroup = "0e880dcc-fe2d-4458-81a9-8c2eb8d0eaa3"

func TestEntraHostedOIDCPKCEAdmissionAndLogout(t *testing.T) {
	t.Setenv("APEXLOAD_ENV", "production")
	t.Setenv("APEXLOAD_ENTRA_TENANT_ID", entraTestTenant)
	t.Setenv("APEXLOAD_ENTRA_CLIENT_ID", entraTestClient)
	t.Setenv("APEXLOAD_ENTRA_CLIENT_SECRET", "test-client-secret")
	t.Setenv("APEXLOAD_AUTH_SESSION_SECRET", strings.Repeat("s", 32))
	t.Setenv("APEXLOAD_ENTRA_REDIRECT_URL", "https://apexload.test/api/v1/auth/callback")
	t.Setenv("APEXLOAD_ENTRA_LOGOUT_URL", "https://apexload.test/?signed_out=1")
	t.Setenv("APEXLOAD_ENTRA_ADMIN_GROUP_ID", entraTestGroup)
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server := NewServer(ServerConfig{Store: store, MaxConcurrent: 2})
	staleReplica := NewServer(ServerConfig{Store: store, MaxConcurrent: 2})
	ctx := context.Background()
	if err := server.seedEntraSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if err := server.refreshReadinessSettingsForStartup(); err != nil {
		t.Fatal(err)
	}
	settings := server.authSettingsForRequest()
	if !isEntraAuth(settings) || settings.SessionMaxAgeSeconds != 28800 {
		t.Fatalf("Entra settings did not activate: %+v", settings)
	}
	provider := newFakeOIDCProvider(t)
	defer provider.Close()
	provider.clientID = entraTestClient
	provider.extraClaims = map[string]any{"tid": entraTestTenant, "oid": entraTestUser, "groups": []string{entraTestGroup}}
	mock := settings
	mock.Provider, mock.IssuerURL = "", provider.Issuer
	runtime, err := newOIDCRuntime(ctx, mock)
	if err != nil {
		t.Fatal(err)
	}
	runtime.logoutURL = "https://login.microsoftonline.com/" + entraTestTenant + "/oauth2/v2.0/logout"
	server.oidcRuntime, server.oidcRuntimeKey = runtime, oidcRuntimeConfigurationKey(settings)
	staleReplica.oidcRuntime, staleReplica.oidcRuntimeKey = runtime, server.oidcRuntimeKey
	login := httptest.NewRecorder()
	server.mux.ServeHTTP(login, httptest.NewRequest(http.MethodGet, "/api/v1/auth/login?return_to=%2F%23%2Faccess", nil))
	if login.Code != http.StatusFound {
		t.Fatalf("login = %d %s", login.Code, login.Body.String())
	}
	authorization, err := url.Parse(login.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	query := authorization.Query()
	if query.Get("code_challenge_method") != "S256" {
		t.Fatalf("PKCE authorization query = %v", query)
	}
	provider.checkVerifier = func(verifier string) {
		if verifier == "" || oauth2.S256ChallengeFromVerifier(verifier) != query.Get("code_challenge") {
			t.Error("token exchange used the wrong PKCE verifier")
		}
	}
	attempt := findResponseCookie(t, login.Result().Cookies(), entraCookie(settings, entraBrowserCookie))
	callbackPath := oidcCallbackURL(query.Get("nonce"), query.Get("state"))
	callbackRequest := httptest.NewRequest(http.MethodGet, callbackPath, nil)
	callbackRequest.AddCookie(attempt)
	callback := httptest.NewRecorder()
	staleReplica.mux.ServeHTTP(callback, callbackRequest)
	if callback.Code != http.StatusSeeOther || callback.Header().Get("Location") != "/#/access" {
		t.Fatalf("callback = %d %s %s", callback.Code, callback.Header().Get("Location"), callback.Body.String())
	}
	session := findResponseCookie(t, callback.Result().Cookies(), entraCookie(settings, entraSessionCookie))
	statusRequest := func(extra ...*http.Cookie) (AuthStatusResponse, []*http.Cookie) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.AddCookie(session)
		for _, cookie := range extra {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		staleReplica.mux.ServeHTTP(rec, req)
		var state AuthStatusResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
			t.Fatal(err)
		}
		return state, rec.Result().Cookies()
	}
	state, _ := statusRequest()
	if !state.Authenticated || state.User.Subject != "entra:"+entraTestTenant+":"+entraTestUser || state.SessionTTLSeconds < 28700 || state.LogoutCSRF == "" {
		t.Fatalf("active state = %+v", state)
	}
	replayMarker := func() *http.Cookie {
		replay := httptest.NewRecorder()
		server.mux.ServeHTTP(replay, callbackRequest)
		for _, cookie := range replay.Result().Cookies() {
			if cookie.Name == entraCookie(settings, entraSessionCookie) && cookie.MaxAge > 0 {
				t.Fatal("replayed callback created a session")
			}
		}
		return findResponseCookie(t, replay.Result().Cookies(), entraCookie(settings, entraStatusCookie))
	}
	checkMarkerCleared := func(cookies []*http.Cookie) {
		cleared := findResponseCookie(t, cookies, entraCookie(settings, entraStatusCookie))
		if cleared.MaxAge >= 0 || cleared.Value != "" || cleared.Path != "/" || !cleared.Secure {
			t.Fatalf("callback marker was not cleared: %v", cleared)
		}
	}
	active, cookies := statusRequest(replayMarker())
	if !active.Authenticated || active.SessionStatus != "active" {
		t.Fatalf("callback denial masked an active session: %+v", active)
	}
	checkMarkerCleared(cookies)
	socketRequest := httptest.NewRequest(http.MethodGet, "/api/v1/ws", nil)
	socketRequest.AddCookie(session)
	var authorizeDelivery func(context.Context, string, bool, bool) bool
	admission := authMiddleware(defaultAuthSettings, store, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorizeDelivery = staleReplica.websocketBoundedScopedAuthorizer(r)
		w.WriteHeader(http.StatusNoContent)
	}))
	unauthenticated := httptest.NewRecorder()
	admission.ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodGet, "/api/v1/ws", nil))
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("stale pre-activation settings admitted an unauthenticated socket: %d", unauthenticated.Code)
	}
	upgraded := httptest.NewRecorder()
	admission.ServeHTTP(upgraded, socketRequest)
	if upgraded.Code != http.StatusNoContent || authorizeDelivery == nil || !authorizeDelivery(ctx, "", false, true) {
		t.Fatalf("active session cannot receive a protected delivery: %d %s", upgraded.Code, upgraded.Body.String())
	}

	const testID = "entra-delivery-test"
	const projectID = storage.DefaultProjectID
	staleReplica.runner.mu.Lock()
	staleReplica.runner.tests[testID] = &ManagedTest{ID: testID, ProjectID: projectID}
	staleReplica.runner.mu.Unlock()
	go staleReplica.hub.Run()
	defer staleReplica.hub.Stop()
	httpServer := httptest.NewServer(staleReplica.mux)
	defer httpServer.Close()
	sockets := make(map[string]*websocket.Conn)
	for _, path := range []string{"/api/v1/ws?project_id=" + projectID, "/api/v1/tests/" + testID + "/stream"} {
		headers := http.Header{"Cookie": {session.Name + "=" + session.Value}}
		conn, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpServer.URL, "http")+path, headers)
		if err != nil {
			if response != nil {
				response.Body.Close()
			}
			t.Fatalf("open %s: %v", path, err)
		}
		defer conn.Close()
		sockets[path] = conn
	}
	waitForHubClientCount(t, staleReplica.hub, len(sockets))
	staleReplica.hub.BroadcastScopedJSON(testID, projectID, map[string]string{"type": "before_logout"})
	for path, conn := range sockets {
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, payload, err := conn.ReadMessage(); err != nil || !strings.Contains(string(payload), "before_logout") {
			t.Fatalf("active %s read = %s, %v", path, payload, err)
		}
	}

	logoutRequest := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	logoutRequest.AddCookie(session)
	logoutRequest.Header.Set("X-APEXLoad-CSRF-Token", state.LogoutCSRF)
	logout := httptest.NewRecorder()
	server.mux.ServeHTTP(logout, logoutRequest)
	revoked, _ := statusRequest()
	if logout.Code != http.StatusOK || !strings.Contains(logout.Body.String(), "post_logout_redirect_uri") || revoked.Authenticated || revoked.SessionStatus != "revoked" {
		t.Fatalf("logout = %d %s", logout.Code, logout.Body.String())
	}
	denied, cookies := statusRequest(replayMarker())
	if denied.Authenticated || denied.SessionStatus != "invalid" {
		t.Fatalf("revoked session masked callback denial: %+v", denied)
	}
	checkMarkerCleared(cookies)
	if authorizeDelivery(ctx, "", false, true) {
		t.Fatal("a socket retained access after local session revocation")
	}
	staleReplica.hub.BroadcastScopedJSON(testID, projectID, map[string]string{"type": "after_logout"})
	for path, conn := range sockets {
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, payload, err := conn.ReadMessage(); !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
			t.Fatalf("revoked %s read = %s, %v; want policy close before delivery", path, payload, err)
		}
	}
}

func TestEntraRejectsOtherEndpointClouds(t *testing.T) {
	for _, endpoint := range []string{"http://login.microsoftonline.com/oauth2/v2.0/token", "https://login.microsoftonline.us/oauth2/v2.0/token", "https://login.microsoftonline.com.example.test/token"} {
		if err := validateEntraProviderEndpoint("public", endpoint); err == nil {
			t.Errorf("accepted %s", endpoint)
		}
	}
}

type entraTestGraphCredential struct{}

func (entraTestGraphCredential) GetToken(_ context.Context, _ policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "fake-graph-bearer", ExpiresOn: time.Now().Add(time.Hour)}, nil
}

func TestEntraGraphMembershipRequiresACompleteResult(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		code   string
	}{
		{name: "complete empty", status: 200, body: `{"value":[]}`},
		{name: "complete", status: 200, body: `{"value":["` + entraTestGroup + `"]}`},
		{name: "partial", status: 200, body: `{"value":[],"@odata.nextLink":"https://example.test/next"}`, code: "invalid_response"},
		{name: "corrupt", status: 200, body: `{"value":["not-an-id"]}`, code: "invalid_response"},
		{name: "throttled", status: 429, code: "throttled"},
		{name: "permission", status: 403, code: "permission_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1.0/users/"+entraTestUser+"/getMemberGroups" || r.Header.Get("Authorization") != "Bearer fake-graph-bearer" {
					t.Errorf("unexpected Graph request: %s %s", r.Method, r.URL.Path)
				}
				var input struct {
					SecurityOnly bool `json:"securityEnabledOnly"`
				}
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil || !input.SecurityOnly {
					t.Errorf("did not limit membership to security groups: %+v, %v", input, err)
				}
				w.Header().Set("Retry-After", "120")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			client := &entraGraphClient{base: srv.URL, http: srv.Client(), credential: entraTestGraphCredential{}}
			groups, err := client.groups(context.Background(), entraTestUser)
			if tc.code == "" {
				if err != nil || groups == nil {
					t.Fatalf("complete response = %v, %v", groups, err)
				}
				return
			}
			var graphErr *entraGraphError
			if !errors.As(err, &graphErr) || graphErr.code != tc.code || groups != nil {
				t.Fatalf("result = %v, %v; want %s", groups, err, tc.code)
			}
			if tc.code == "throttled" && graphErr.retry != 2*time.Minute {
				t.Fatalf("retry delay = %v", graphErr.retry)
			}
		})
	}
}

func TestEntraProjectVisibilityUsesGrantsRatherThanParentContainer(t *testing.T) {
	db, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "scopes.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC()
	for _, id := range []string{"retail", "operations", "unassigned"} {
		if err := db.CreateDomainHierarchy(&storage.Domain{ID: id, Name: id},
			&storage.ApplicationRepository{ID: id + "-repo", DomainID: id, Name: id},
			&storage.RepositoryCategory{ID: id + "-category", DomainID: id, RepositoryID: id + "-repo", Name: id}); err != nil {
			t.Fatal(err)
		}
	}
	for project, domain := range map[string]string{"checkout": "retail", "returns": "retail", "billing": "operations", "payroll": "operations", "hidden": "unassigned"} {
		if err := db.SaveProject(&storage.Project{ID: project, DomainID: domain, CategoryID: domain + "-category", Name: project, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	user := &AuthenticatedUser{EntraIdentity: true, DomainRoles: map[string]map[string]struct{}{"retail": {RoleEditor: {}}},
		ProjectRoles: map[string]map[string]struct{}{"billing": {RoleViewer: {}}},
		EntraGrants: []*storage.UserRoleBinding{{ScopeType: "project", ScopeID: "billing", Role: RoleViewer,
			MappingID: "billing-group", SourceType: "group", SourceName: "Billing readers"}}}
	request := withAuthenticatedContext(httptest.NewRequest(http.MethodGet, "/api/v1/projects", nil), authResolution{User: user})
	server := NewServer(ServerConfig{Store: db})
	settings := server.runner.GetSystemSettings()
	settings.Auth = normalizeAuthSettings(AuthSettings{Mode: authModeTrustedHeaders})
	if _, err := server.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatal(err)
	}
	domains, projects, unrestricted, err := server.visibleScopeForRequest(request, nil)
	if err != nil || unrestricted {
		t.Fatalf("visibility = %v %v", unrestricted, err)
	}
	for _, id := range []string{"checkout", "returns", "billing"} {
		if _, ok := projects[id]; !ok || !userHasProjectOrParentRole(db, user, id, RoleEditor, RoleViewer) {
			t.Errorf("missing visible project %s", id)
		}
	}
	for _, id := range []string{"payroll", "hidden"} {
		if _, ok := projects[id]; ok || userHasProjectOrParentRole(db, user, id, RoleEditor, RoleViewer) {
			t.Errorf("leaked project %s", id)
		}
	}
	if _, ok := domains["operations"]; !ok {
		t.Fatal("visible project lost its parent navigation container")
	}
	if _, ok := domains["unassigned"]; ok {
		t.Fatal("unassigned domain is visible")
	}
	for _, path := range []string{"/api/v1/projects", "/api/v1/domains", "/api/v1/applications"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		requirement, ok := accessRequirementForRequest(req)
		if !ok || !authorizeAccessRequirement(httptest.NewRecorder(), req, db, authResolution{User: user}, requirement) {
			t.Errorf("scoped Entra user cannot list %s", path)
		}
		legacy := *user
		legacy.EntraIdentity = false
		if authorizeAccessRequirement(httptest.NewRecorder(), req, db, authResolution{User: &legacy}, requirement) {
			t.Errorf("legacy scoped user gained access to %s", path)
		}
	}
	for _, domain := range []string{"operations", "unassigned"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/domains/"+domain+"/application-repository", nil)
		req.SetPathValue("id", domain)
		requirement, ok := accessRequirementForRequest(req)
		if !ok || authorizeAccessRequirement(httptest.NewRecorder(), req, db, authResolution{User: user}, requirement) != (domain == "operations") {
			t.Errorf("unexpected parent container access for %s", domain)
		}
	}
	for _, tc := range []struct {
		project, domain               string
		canReadProject, canReadParent bool
	}{
		{project: "billing", domain: "operations", canReadProject: true, canReadParent: true},
		{project: "payroll", domain: "operations", canReadParent: true},
		{project: "hidden", domain: "unassigned"},
	} {
		t.Run(tc.project, func(t *testing.T) {
			results := buildUserEffectiveAccess(db, authAccessMatrix, user, tc.project, tc.domain, tc.domain+"-repo")
			operations := make(map[string]AuthEffectiveAccessOperation)
			for _, resource := range results {
				for _, operation := range resource.Operations {
					operations[operation.ID] = operation
				}
			}
			if got := operations["view_projects"]; got.Allowed != tc.canReadProject {
				t.Errorf("simulated project access = %#v", got)
			}
			for _, id := range []string{"view_domains", "view_application_repository"} {
				got := operations[id]
				if got.Allowed != tc.canReadParent || (got.Allowed && (got.GrantSource != "project" ||
					len(got.GrantSourceDetails) != 1 || got.GrantSourceDetails[0] != "Entra security group Billing readers")) {
					t.Errorf("simulated parent access = %#v", got)
				}
			}
		})
	}
}
