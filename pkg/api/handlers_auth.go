package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
)

type AuthUserSummary struct {
	ID              string              `json:"id,omitempty"`
	Subject         string              `json:"subject"`
	DisplayName     string              `json:"display_name,omitempty"`
	Email           string              `json:"email,omitempty"`
	GlobalRoles     []string            `json:"global_roles,omitempty"`
	ProjectRoles    map[string][]string `json:"project_roles,omitempty"`
	DomainRoles     map[string][]string `json:"domain_roles,omitempty"`
	RepositoryRoles map[string][]string `json:"application_repository_roles,omitempty"`
}

type AuthStatusResponse struct {
	Provider          string           `json:"provider,omitempty"`
	GraphEnabled      bool             `json:"graph_enabled,omitempty"`
	AutoRedirect      bool             `json:"auto_redirect,omitempty"`
	Enabled           bool             `json:"enabled"`
	Mode              string           `json:"mode"`
	ProviderName      string           `json:"provider_name,omitempty"`
	LoginURL          string           `json:"login_url,omitempty"`
	LogoutURL         string           `json:"logout_url,omitempty"`
	LogoutCSRF        string           `json:"logout_csrf_token,omitempty"`
	Authenticated     bool             `json:"authenticated"`
	SessionStatus     string           `json:"session_status,omitempty"`
	SessionExpiresAt  string           `json:"session_expires_at,omitempty"`
	SessionTTLSeconds int64            `json:"session_ttl_seconds,omitempty"`
	User              *AuthUserSummary `json:"user,omitempty"`
	DevViewMode       string           `json:"dev_view_mode,omitempty"`
	Simulated         bool             `json:"simulated,omitempty"`
}

type AuthLogoutResponse struct {
	RedirectURL string `json:"redirect_url"`
}

type AuthDiagnosticsCheck struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Status  string `json:"status"`
	Summary string `json:"summary"`
	Detail  string `json:"detail,omitempty"`
}

type AuthDiagnosticsResponse struct {
	Enabled       bool                   `json:"enabled"`
	Mode          string                 `json:"mode"`
	ProviderName  string                 `json:"provider_name,omitempty"`
	ProviderModel string                 `json:"provider_model"`
	Ready         bool                   `json:"ready"`
	Summary       string                 `json:"summary"`
	Checks        []AuthDiagnosticsCheck `json:"checks"`
}

type AuthRoleDefinition struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Scope        string   `json:"scope"`
	Description  string   `json:"description"`
	Capabilities []string `json:"capabilities,omitempty"`
}

type AuthRoleCatalogResponse struct {
	ProviderModel string               `json:"provider_model"`
	Roles         []AuthRoleDefinition `json:"roles"`
}

type AuthAccessOperation struct {
	ID              string   `json:"id"`
	Label           string   `json:"label"`
	GlobalRoles     []string `json:"global_roles,omitempty"`
	ProjectRoles    []string `json:"project_roles,omitempty"`
	DomainRoles     []string `json:"domain_roles,omitempty"`
	RepositoryRoles []string `json:"application_repository_roles,omitempty"`
	// RequireUnrestrictedViewer mirrors the routes' unrestrictedViewerGlobalAccess:
	// Local Test Login's seeded, scope-bound viewer binding does not grant it.
	RequireUnrestrictedViewer bool `json:"-"`
}

type AuthAccessResource struct {
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	Description string                `json:"description"`
	Operations  []AuthAccessOperation `json:"operations"`
}

type AuthAccessMatrixResponse struct {
	Version   string               `json:"version"`
	Resources []AuthAccessResource `json:"resources"`
}

type AuthEffectiveAccessOperation struct {
	ID                 string   `json:"id"`
	Label              string   `json:"label"`
	Allowed            bool     `json:"allowed"`
	GrantSource        string   `json:"grant_source,omitempty"`
	GrantSourceDetails []string `json:"grant_source_details,omitempty"`
}

type AuthEffectiveAccessResource struct {
	ID          string                         `json:"id"`
	Name        string                         `json:"name"`
	Description string                         `json:"description"`
	Operations  []AuthEffectiveAccessOperation `json:"operations"`
}

type AuthEffectiveAccessResponse struct {
	Enabled       bool                          `json:"enabled"`
	Authenticated bool                          `json:"authenticated"`
	ProjectID     string                        `json:"project_id,omitempty"`
	DomainID      string                        `json:"domain_id,omitempty"`
	RepositoryID  string                        `json:"application_repository_id,omitempty"`
	Resources     []AuthEffectiveAccessResource `json:"resources"`
	DevViewMode   string                        `json:"dev_view_mode,omitempty"`
	Simulated     bool                          `json:"simulated,omitempty"`
	// Simulator-only fields (admin "what can principal X do in scope Y" view).
	PrincipalType         string `json:"principal_type,omitempty"`
	PrincipalID           string `json:"principal_id,omitempty"`
	PrincipalName         string `json:"principal_name,omitempty"`
	ScopesNarrowApiAccess bool   `json:"scopes_narrow_api_access,omitempty"`
}

type AuthServiceAccountRequest struct {
	Name                 string              `json:"name"`
	Description          string              `json:"description,omitempty"`
	OwnerID              string              `json:"owner_id,omitempty"`
	ContactEmail         string              `json:"contact_email,omitempty"`
	GlobalRoles          []string            `json:"global_roles,omitempty"`
	ProjectRoles         map[string][]string `json:"project_roles,omitempty"`
	DomainRoles          map[string][]string `json:"domain_roles,omitempty"`
	RepositoryRoles      map[string][]string `json:"application_repository_roles,omitempty"`
	Scopes               []string            `json:"scopes,omitempty"`
	ExpiresAt            string              `json:"expires_at,omitempty"`
	RotationIntervalDays int                 `json:"rotation_interval_days,omitempty"`
}

// AuthServiceAccountUpdateRequest is a partial update: a nil field is left unchanged.
// Role/scope maps and slices, when present (non-nil), replace the stored set. This lets
// an admin tighten an over-scoped key in place instead of deleting and re-issuing it.
type AuthServiceAccountUpdateRequest struct {
	Name                 *string              `json:"name,omitempty"`
	Description          *string              `json:"description,omitempty"`
	OwnerID              *string              `json:"owner_id,omitempty"`
	ContactEmail         *string              `json:"contact_email,omitempty"`
	Active               *bool                `json:"active,omitempty"`
	GlobalRoles          *[]string            `json:"global_roles,omitempty"`
	ProjectRoles         *map[string][]string `json:"project_roles,omitempty"`
	DomainRoles          *map[string][]string `json:"domain_roles,omitempty"`
	RepositoryRoles      *map[string][]string `json:"application_repository_roles,omitempty"`
	Scopes               *[]string            `json:"scopes,omitempty"`
	ExpiresAt            *string              `json:"expires_at,omitempty"`
	RotationIntervalDays *int                 `json:"rotation_interval_days,omitempty"`
}

type AuthServiceAccountCreateResponse struct {
	ServiceAccount *storage.ServiceAccount `json:"service_account"`
	APIKey         string                  `json:"api_key"`
}

type AuthServiceAccountListResponse struct {
	ServiceAccounts []*storage.ServiceAccount `json:"service_accounts"`
	Count           int                       `json:"count"`
}

type AuthAuditEventListResponse struct {
	Events []*storage.AuditEvent `json:"events"`
	Count  int                   `json:"count"`
	Limit  int                   `json:"limit"`
	Offset int                   `json:"offset"`
}

type AuthUserRequest struct {
	Subject     string `json:"subject"`
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Active      *bool  `json:"active,omitempty"`
}

type AuthUserPatchRequest struct {
	Subject     string  `json:"subject,omitempty"`
	Email       *string `json:"email,omitempty"`
	DisplayName *string `json:"display_name,omitempty"`
	Active      *bool   `json:"active,omitempty"`
}

type AuthUserBindingRequest struct {
	ScopeType string `json:"scope_type"`
	ScopeID   string `json:"scope_id,omitempty"`
	Role      string `json:"role"`
}

type AuthUserOnboardRequest struct {
	EntraObjectID     string                   `json:"entra_object_id,omitempty"`
	RestoreOffboarded bool                     `json:"restore_offboarded,omitempty"`
	Subject           string                   `json:"subject"`
	Email             string                   `json:"email,omitempty"`
	DisplayName       string                   `json:"display_name,omitempty"`
	Active            *bool                    `json:"active,omitempty"`
	Bindings          []AuthUserBindingRequest `json:"bindings"`
}

type AuthUserListResponse struct {
	Users []*storage.User `json:"users"`
	Count int             `json:"count"`
	// Total is the number of users matching the filter across all pages (vs Count, the
	// number returned in this page). HasMore indicates more pages beyond this offset.
	Total   int  `json:"total"`
	Limit   int  `json:"limit"`
	Offset  int  `json:"offset"`
	HasMore bool `json:"has_more"`
}

type AuthUserActivityResponse struct {
	HasMore   bool                    `json:"has_more"`
	UsageRuns []AccessUsageRun        `json:"usage_runs,omitempty"`
	Events    []*storage.AuditEvent   `json:"events"`
	Usage     UsageAccountingResponse `json:"usage"`
	Count     int                     `json:"count"`
	Limit     int                     `json:"limit"`
	Offset    int                     `json:"offset"`
}

var authRoleCatalog = []AuthRoleDefinition{
	{
		ID:          RoleSystemAdmin,
		Name:        "System Admin",
		Scope:       "global",
		Description: "Full platform administration across settings, projects, and executions.",
		Capabilities: []string{
			"Manage global settings",
			"Create and delete projects",
			"Read and mutate all test assets",
		},
	},
	{
		ID:          RoleProjectAdmin,
		Name:        "Project Admin",
		Scope:       "global_or_project",
		Description: "Govern a project's assets, quotas, and execution lifecycle.",
		Capabilities: []string{
			"Manage project governance",
			"Edit scripts and scenarios",
			"Start, stop, and delete project tests",
		},
	},
	{
		ID:          RoleEditor,
		Name:        "Editor",
		Scope:       "global_or_project",
		Description: "Create and modify scripts, scenarios, and active executions without governance controls.",
		Capabilities: []string{
			"Create and edit scripts",
			"Launch and control tests",
			"Use draft replay tooling",
		},
	},
	{
		ID:          RoleViewer,
		Name:        "Viewer",
		Scope:       "global_or_project",
		Description: "Read-only access to dashboards, archives, and project-scoped monitoring surfaces.",
		Capabilities: []string{
			"View dashboards and results",
			"Read scripts and scenarios",
			"Access project-scoped live telemetry",
		},
	},
	{
		ID:          RoleCIRunner,
		Name:        "CI Runner",
		Scope:       "project",
		Description: "Least-privilege identity for policy-controlled CI execution and result reads.",
		Capabilities: []string{
			"Create policy-controlled CI runs",
			"Read CI run status and evidence",
			"Abort its controller-backed CI runs",
		},
	},
}

var authAccessMatrix = []AuthAccessResource{
	{
		ID:          "system_configuration",
		Name:        "System Configuration",
		Description: "Controller-wide settings, infrastructure inventory, usage accounting, and global observer surfaces.",
		Operations: []AuthAccessOperation{
			{ID: "view_system", Label: "View settings, inventory, and usage accounting", GlobalRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin, RoleSystemAdmin}},
			{ID: "manage_system", Label: "Update system settings, generator drain state, and restart controls", GlobalRoles: []string{RoleSystemAdmin}},
			// These live under system_configuration rather than
			// domains_and_application_repository because a deployment target
			// names infrastructure, and this is the resource the dashboard's
			// infrastructure gates already read.
			{ID: "view_deployment_targets", Label: "View per-domain deployment targets", GlobalRoles: []string{RoleSystemAdmin}},
			{ID: "manage_deployment_targets", Label: "Choose the cloud a domain's fleet pools deploy into", GlobalRoles: []string{RoleSystemAdmin}},
			// The controller-wide observer surfaces (schedule health, platform
			// graphs, fleet capacity, usage) need a viewer of the whole
			// deployment; the dashboard reads this before asking for them.
			{ID: "view_global_observers", Label: "View controller-wide schedule health, platform graphs, capacity and usage", GlobalRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, RequireUnrestrictedViewer: true},
		},
	},
	{
		ID:          "domains_and_application_repository",
		Name:        "Domains and Application Repository",
		Description: "Domain tenancy, repository categories, project creation, and project-scoped release organization.",
		Operations: []AuthAccessOperation{
			{ID: "view_domains", Label: "View assigned domains", GlobalRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, DomainRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin}},
			{ID: "manage_domains", Label: "Create, update, and delete domains", GlobalRoles: []string{RoleSystemAdmin}},
			{ID: "view_application_repository", Label: "View application repository categories, projects, and releases", GlobalRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, DomainRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin}, RepositoryRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin}},
			{ID: "manage_application_repository", Label: "Update repository metadata and categories", GlobalRoles: []string{RoleProjectAdmin, RoleSystemAdmin}, DomainRoles: []string{RoleProjectAdmin}, RepositoryRoles: []string{RoleProjectAdmin}},
			{ID: "manage_repository_projects", Label: "Create and organize projects in the repository", GlobalRoles: []string{RoleProjectAdmin, RoleSystemAdmin}, DomainRoles: []string{RoleEditor, RoleProjectAdmin}, RepositoryRoles: []string{RoleEditor, RoleProjectAdmin}},
			{ID: "manage_repository_releases", Label: "Create and organize releases under repository projects", GlobalRoles: []string{RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, DomainRoles: []string{RoleEditor, RoleProjectAdmin}, RepositoryRoles: []string{RoleEditor, RoleProjectAdmin}, ProjectRoles: []string{RoleEditor, RoleProjectAdmin}},
		},
	},
	{
		ID:          "projects_and_folders",
		Name:        "Projects and Folders",
		Description: "Project governance defaults and result-folder organization.",
		Operations: []AuthAccessOperation{
			{ID: "view_projects", Label: "View projects and project details", GlobalRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin}},
			{ID: "manage_projects", Label: "Create, update, delete projects and folders", GlobalRoles: []string{RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleProjectAdmin}},
		},
	},
	{
		ID:          "applications_and_releases",
		Name:        "Applications and Releases",
		Description: "Application inventory and release context used to organize test history.",
		Operations: []AuthAccessOperation{
			{ID: "view_applications", Label: "View applications and releases", GlobalRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin}},
			{ID: "manage_applications", Label: "Create, update, archive, and delete applications or releases", GlobalRoles: []string{RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleEditor, RoleProjectAdmin}},
		},
	},
	{
		ID:          "scripts_and_imports",
		Name:        "Scripts, Imports, and Replay",
		Description: "Script CRUD, validation, exports, protocol imports, and replay tooling.",
		Operations: []AuthAccessOperation{
			{ID: "view_scripts", Label: "View, validate, and export scripts", GlobalRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin}},
			{ID: "manage_scripts", Label: "Create, edit, move, import, and replay scripts", GlobalRoles: []string{RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleEditor, RoleProjectAdmin}},
			{ID: "create_script_folders", Label: "Create script-library folders", GlobalRoles: []string{RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleEditor, RoleProjectAdmin}},
		},
	},
	{
		ID:          "tests_and_scenarios",
		Name:        "Tests and Scenarios",
		Description: "Scenario definitions, queued runs, live controls, archives, and comparison baselines.",
		Operations: []AuthAccessOperation{
			{ID: "view_tests", Label: "View scenarios, tests, metrics, and archives", GlobalRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin}},
			{ID: "manage_tests", Label: "Create, start, stop, pause, move, scale, and delete tests or scenarios", GlobalRoles: []string{RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleEditor, RoleProjectAdmin}},
		},
	},
	{
		ID:          "data_pools",
		Name:        "Shared Data Pools",
		Description: "Reusable project data sets and row-level mutations for scenario execution.",
		Operations: []AuthAccessOperation{
			{ID: "view_data_pools", Label: "View data pools and rows", GlobalRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin}},
			{ID: "manage_data_pools", Label: "Create, update, and delete data pools or rows", GlobalRoles: []string{RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleEditor, RoleProjectAdmin}},
		},
	},
	{
		ID:          "recorder_and_browser_replay",
		Name:        "Recorder and Browser Replay",
		Description: "Project-scoped recorder sessions, replay sessions, and related control endpoints.",
		Operations: []AuthAccessOperation{
			{ID: "view_replay", Label: "Monitor recorder or browser replay sessions", GlobalRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleViewer, RoleEditor, RoleProjectAdmin}},
			{ID: "manage_replay", Label: "Create or control recorder and browser replay sessions", GlobalRoles: []string{RoleEditor, RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleEditor, RoleProjectAdmin}},
		},
	},
	{
		ID:          "identity_and_audit",
		Name:        "Identity, Service Accounts, and Audit",
		Description: "Service-account API keys, auth troubleshooting, and governance audit history.",
		Operations: []AuthAccessOperation{
			{ID: "view_auth_diagnostics", Label: "View auth diagnostics", GlobalRoles: []string{RoleSystemAdmin}},
			{ID: "view_audit", Label: "View audit events", GlobalRoles: []string{RoleSystemAdmin}},
			{ID: "view_user_activity", Label: "View user activity and usage attribution", GlobalRoles: []string{RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleProjectAdmin}, DomainRoles: []string{RoleProjectAdmin}, RepositoryRoles: []string{RoleProjectAdmin}},
			{ID: "manage_users", Label: "Onboard users and manage user lifecycle", GlobalRoles: []string{RoleSystemAdmin}},
			{ID: "manage_user_bindings", Label: "Manage delegated role bindings", GlobalRoles: []string{RoleProjectAdmin, RoleSystemAdmin}, ProjectRoles: []string{RoleProjectAdmin}, DomainRoles: []string{RoleProjectAdmin}, RepositoryRoles: []string{RoleProjectAdmin}},
			{ID: "manage_service_accounts", Label: "Create, disable, rotate, and delete service-account API keys", GlobalRoles: []string{RoleSystemAdmin}},
		},
	},
}

func (s *Server) handleGetAuthStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	settings, generation, authorityErr := resolveEntraAuthority(r.Context(), s.authSettingsForRequest(), s.store)
	if authorityErr != nil {
		writeError(w, http.StatusServiceUnavailable, "authentication is unavailable")
		return
	}
	loginURL, logoutURL := authStatusURLs(settings)
	response := AuthStatusResponse{
		Enabled:      !isAuthBypassMode(settings.Mode),
		Mode:         settings.Mode,
		ProviderName: settings.ProviderName,
		LoginURL:     loginURL,
		LogoutURL:    logoutURL,
	}

	if isEntraAuth(settings) {
		response.Provider, response.AutoRedirect, response.GraphEnabled = authProviderEntra, settings.AutoRedirect, settings.GraphEnabled
		resolution, handle, err := resolveEntraSession(r, settings, generation, s.store)
		if err != nil {
			response.SessionStatus = "unavailable"
			writeJSON(w, http.StatusOK, response)
			return
		}
		response.SessionStatus = resolution.Status
		if user := authenticatedEntraUser(resolution); user != nil {
			response.Authenticated = true
			response.User = authUserSummary(user)
		}
		if callbackStatus := s.consumeEntraCallbackStatus(w, r, settings); callbackStatus != "" && !response.Authenticated {
			response.SessionStatus = callbackStatus
		}
		if !resolution.ExpiresAt.IsZero() {
			response.SessionExpiresAt = resolution.ExpiresAt.Format(time.RFC3339)
			response.SessionTTLSeconds = max(0, int64(time.Until(resolution.ExpiresAt).Seconds()))
		}
		if handle != "" {
			csrfIdentity := &AuthenticatedUser{Subject: "entra-session:" + entraTokenHash(handle)}
			response.LogoutCSRF, _ = issueOIDCLogoutCSRFToken(csrfIdentity, settings)
		}
		writeJSON(w, http.StatusOK, response)
		return
	}

	if isAuthBypassMode(settings.Mode) {
		if mode, ok := devPreviewModeForRequest(settings, r); ok {
			response.DevViewMode = mode
			response.Simulated = true
			if user := devPreviewUserForRequest(r, mode); user != nil {
				response.Authenticated = true
				response.User = authUserSummary(user)
			}
		}
		writeJSON(w, http.StatusOK, response)
		return
	}

	if settings.Mode == authModeLocal {
		sessionResolution := resolveLocalSession(r, s.store, s.activeLocalAuthGeneration())
		response.SessionStatus = sessionResolution.Status
		if sessionResolution.Session != nil && !sessionResolution.Session.ExpiresAt.IsZero() {
			response.SessionExpiresAt = sessionResolution.Session.ExpiresAt.UTC().Format(time.RFC3339)
			if ttl := int64(time.Until(sessionResolution.Session.ExpiresAt).Seconds()); ttl > 0 {
				response.SessionTTLSeconds = ttl
			}
		}
		// A stale cookie still needs a CSRF-bound way to clear itself. Logout is
		// idempotent by token hash, so this is safe even when expiry cleanup has
		// already removed the persisted session row.
		if sessionResolution.Token != "" {
			response.LogoutCSRF = localLogoutCSRFToken(sessionResolution.Token)
		}
		if sessionResolution.User != nil {
			response.Authenticated = true
			response.User = authUserSummary(sessionResolution.User)
		}
		writeJSON(w, http.StatusOK, response)
		return
	}

	if settings.Mode == authModeOIDC {
		sessionResolution := resolveOIDCSession(r, settings, generation)
		response.SessionStatus = sessionResolution.Status
		if !sessionResolution.Session.ExpiresAt.IsZero() {
			response.SessionExpiresAt = sessionResolution.Session.ExpiresAt.Format(time.RFC3339)
			if ttl := int64(time.Until(sessionResolution.Session.ExpiresAt).Seconds()); ttl > 0 {
				response.SessionTTLSeconds = ttl
			}
		}
		if sessionResolution.User == nil {
			if sessionResolution.Status == "revoked" {
				logoutIdentity := &AuthenticatedUser{Subject: sessionResolution.Session.Subject}
				response.LogoutCSRF, _ = issueOIDCLogoutCSRFToken(logoutIdentity, settings)
			}
			writeJSON(w, http.StatusOK, response)
			return
		}
		localUser, err := applyLocalUserBindingsAtGeneration(r.Context(), sessionResolution.User, s.store, &generation)
		if err != nil {
			response.SessionStatus = oidcLocalAuthStatus(err)
			if csrfToken, csrfErr := issueOIDCLogoutCSRFToken(sessionResolution.User, settings); csrfErr == nil {
				response.LogoutCSRF = csrfToken
			}
			writeJSON(w, http.StatusOK, response)
			return
		}
		response.Authenticated = true
		response.User = authUserSummary(localUser)
		if csrfToken, err := issueOIDCLogoutCSRFToken(localUser, settings); err == nil {
			response.LogoutCSRF = csrfToken
		}
		writeJSON(w, http.StatusOK, response)
		return
	}

	resolution, err := resolveRequestAuth(r, settings, s.store, s.activeLocalAuthGeneration())
	if err != nil {
		writeJSON(w, http.StatusOK, response)
		return
	}

	response.Authenticated = true
	response.User = authUserSummary(resolution.User)
	writeJSON(w, http.StatusOK, response)
}

func oidcLocalAuthStatus(err error) string {
	if err == nil {
		return "active"
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "not onboarded"):
		return "not_onboarded"
	case strings.Contains(message, "disabled"):
		return "disabled"
	case strings.Contains(message, "revoked"):
		return "revoked"
	default:
		return "blocked"
	}
}

func (s *Server) handleGetAuthDiagnostics(w http.ResponseWriter, r *http.Request) {
	settings, generation, authorityErr := resolveEntraAuthority(r.Context(), s.authSettingsForRequest(), s.store)
	if authorityErr != nil {
		writeError(w, http.StatusServiceUnavailable, "authentication is unavailable")
		return
	}
	// Require a system admin in every non-bypass mode (OIDC and trusted-headers).
	// Previously only trusted-headers was gated, so OIDC/dev callers could read
	// the diagnostics (issuer/redirect URLs, scopes, secret env-var names) and
	// trigger the controller's outbound OIDC discovery probe unauthenticated.
	// resolveRequestAuth resolves the correct identity per mode (OIDC session,
	// trusted headers, or API key). Bypass modes (dev/disabled) stay open for
	// local development.
	if !isAuthBypassMode(settings.Mode) {
		resolution, err := resolveRequestAuth(r, settings, s.store, s.activeLocalAuthGeneration())
		if err != nil {
			writeError(w, http.StatusUnauthorized, err.Error())
			return
		}
		if resolution.User == nil || !resolution.User.hasGlobalRole(RoleSystemAdmin) {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
	}
	writeJSON(w, http.StatusOK, buildAuthDiagnosticsResponse(r, settings, generation, s.store))
}

func (s *Server) handleGetAuthRoleCatalog(w http.ResponseWriter, _ *http.Request) {
	providerModel := authProviderModel(s.authSettingsForRequest())
	writeJSON(w, http.StatusOK, AuthRoleCatalogResponse{
		ProviderModel: providerModel,
		Roles:         authRoleCatalog,
	})
}

func buildAuthDiagnosticsResponse(r *http.Request, settings AuthSettings, generation int64, store storage.Store) AuthDiagnosticsResponse {
	response := AuthDiagnosticsResponse{
		Enabled:       !isAuthBypassMode(settings.Mode),
		Mode:          settings.Mode,
		ProviderName:  settings.ProviderName,
		ProviderModel: authProviderModel(settings),
		Checks:        make([]AuthDiagnosticsCheck, 0, 8),
	}

	switch settings.Mode {
	case authModeLocal:
		resolution := resolveLocalSession(r, store)
		status := "warn"
		summary := "No active local test session is present."
		detail := "Use one of the four seeded test accounts on the sign-in page."
		if resolution.User != nil {
			status = "pass"
			summary = "The current local test session is active."
			detail = resolution.User.Subject
		}
		response.Checks = append(response.Checks,
			AuthDiagnosticsCheck{ID: "local_test_mode", Label: "Local Test Login", Status: "info", Summary: "Fixed non-production test credentials are enabled.", Detail: "This mode is rejected by the production authentication posture."},
			AuthDiagnosticsCheck{ID: "current_session", Label: "Current Session", Status: status, Summary: summary, Detail: detail},
		)
	case authModeTrustedHeaders:
		response.Checks = append(response.Checks,
			buildTrustedHeaderConfiguredCheck("subject_header", "Subject Header", settings.UserHeader != "", settings.UserHeader, "APEX Load needs a subject header to resolve the authenticated user."),
			buildTrustedHeaderConfiguredCheck("role_headers", "Role Header Mapping", settings.RolesHeader != "" || settings.ProjectRolesHeader != "", strings.TrimSpace(settings.RolesHeader)+" | "+strings.TrimSpace(settings.ProjectRolesHeader), "Configure at least one global or project role header so RBAC can grant access."),
			buildTrustedProxyGateCheck(settings),
			buildOptionalOperatorCheck("provider_label", "Provider Label", settings.ProviderName, "Add a provider label so the sign-in gate points operators at the right upstream gateway."),
			buildOptionalOperatorCheck("login_url", "Login Entry Point", settings.LoginURL, "Set an upstream login URL so blocked users have a clear path back into the authenticating gateway."),
		)
		if resolution, err := resolveRequestAuth(r, settings, store); err == nil && resolution.User != nil {
			response.Checks = append(response.Checks, AuthDiagnosticsCheck{
				ID:      "current_request_identity",
				Label:   "Current Request Identity",
				Status:  "pass",
				Summary: "Trusted headers authenticated the current request.",
				Detail:  resolution.User.Subject,
			})
		} else {
			response.Checks = append(response.Checks, AuthDiagnosticsCheck{
				ID:      "current_request_identity",
				Label:   "Current Request Identity",
				Status:  "warn",
				Summary: "No authenticated identity reached APEX Load on the current request.",
				Detail:  "Open the dashboard through the authenticating gateway and verify the configured subject and role headers are forwarded.",
			})
		}
	case authModeOIDC:
		response.Checks = append(response.Checks,
			buildRequiredURLCheck("issuer_url", "Issuer URL", settings.IssuerURL),
			buildRequiredURLCheck("redirect_url", "Redirect URL", settings.RedirectURL),
			buildEnvVarCheck("client_secret_env", "Client Secret Environment Variable", settings.ClientSecretEnvVar),
			buildEnvVarCheck("session_secret_env", "Session Secret Environment Variable", settings.SessionSecretEnvVar),
			buildScopesCheck(settings.Scopes),
			buildOptionalOperatorCheck("provider_label", "Provider Label", settings.ProviderName, "Add a provider label so the dashboard sign-in flow names the IdP clearly for operators."),
		)
		response.Checks = append(response.Checks, buildOIDCDiscoveryCheck(r.Context(), settings))
		if isEntraAuth(settings) {
			response.Checks = append(response.Checks, buildEntraDiagnosticsChecks(r, settings, store)...)
			break
		}
		sessionResolution := resolveOIDCSession(r, settings, generation)
		if sessionResolution.User != nil {
			response.Checks = append(response.Checks, AuthDiagnosticsCheck{
				ID:      "current_session",
				Label:   "Current Session",
				Status:  "pass",
				Summary: "APEX Load has an active signed OIDC session for the current request.",
				Detail:  sessionResolution.User.Subject,
			})
		} else if sessionResolution.Status == "expired" {
			response.Checks = append(response.Checks, AuthDiagnosticsCheck{
				ID:      "current_session",
				Label:   "Current Session",
				Status:  "warn",
				Summary: "The local APEX Load OIDC session has expired.",
				Detail:  "Sign in again through the native OIDC flow.",
			})
		} else if sessionResolution.Status == "invalid" {
			response.Checks = append(response.Checks, AuthDiagnosticsCheck{
				ID:      "current_session",
				Label:   "Current Session",
				Status:  "warn",
				Summary: "APEX Load could not verify the local OIDC session cookie.",
				Detail:  "Clear the browser session cookie and sign in again.",
			})
		} else {
			response.Checks = append(response.Checks, AuthDiagnosticsCheck{
				ID:      "current_session",
				Label:   "Current Session",
				Status:  "warn",
				Summary: "No active APEX Load OIDC session is present on the current request.",
				Detail:  "Use the native OIDC login flow after the issuer, redirect URL, and secret environment variables are configured.",
			})
		}
	default:
		response.Checks = append(response.Checks,
			AuthDiagnosticsCheck{
				ID:      "development_bypass",
				Label:   "Development Bypass",
				Status:  "info",
				Summary: "APEX Load is running with local auth bypass enabled.",
				Detail:  "All requests are allowed locally until you switch to Trusted Headers or Native OIDC.",
			},
		)
	}

	response.Ready = authDiagnosticsReady(response.Checks)
	response.Summary = buildAuthDiagnosticsSummary(response.Mode, response.Ready, response.Checks)
	return response
}

func (s *Server) handleGetAuthAccessMatrix(w http.ResponseWriter, _ *http.Request) {
	version := "trusted_headers_v1"
	mode := s.authSettingsForRequest().Mode
	if mode == authModeOIDC || mode == authModeLocal {
		version = "rbac_v1"
	}
	writeJSON(w, http.StatusOK, AuthAccessMatrixResponse{
		Version:   version,
		Resources: authAccessMatrix,
	})
}

// AuthPolicyResponse is the union of the role catalog and the access matrix. It lets the
// dashboard fetch the static RBAC policy in one request instead of two; the split
// /auth/roles and /auth/access-matrix endpoints are kept for API parity.
type AuthPolicyResponse struct {
	ProviderModel string               `json:"provider_model"`
	Version       string               `json:"version"`
	Roles         []AuthRoleDefinition `json:"roles"`
	Resources     []AuthAccessResource `json:"resources"`
}

func (s *Server) handleGetAuthPolicy(w http.ResponseWriter, _ *http.Request) {
	settings := s.authSettingsForRequest()
	providerModel := authProviderModel(settings)
	version := "trusted_headers_v1"
	if settings.Mode == authModeOIDC || settings.Mode == authModeLocal {
		version = "rbac_v1"
	}
	writeJSON(w, http.StatusOK, AuthPolicyResponse{
		ProviderModel: providerModel,
		Version:       version,
		Roles:         authRoleCatalog,
		Resources:     authAccessMatrix,
	})
}

func (s *Server) handleGetAuthEffectiveAccess(w http.ResponseWriter, r *http.Request) {
	settings := s.authSettingsForRequest()
	projectID := normalizeProjectID(strings.TrimSpace(r.URL.Query().Get("project_id")))
	requestedDomainID := strings.TrimSpace(r.URL.Query().Get("domain_id"))
	domainID := normalizeDomainID(requestedDomainID)
	repositoryID := strings.TrimSpace(r.URL.Query().Get("application_repository_id"))
	response := AuthEffectiveAccessResponse{
		Enabled:      !isAuthBypassMode(settings.Mode),
		ProjectID:    projectID,
		DomainID:     domainID,
		RepositoryID: repositoryID,
	}

	if isAuthBypassMode(settings.Mode) {
		if mode, ok := devPreviewModeForRequest(settings, r); ok {
			response.DevViewMode = mode
			response.Simulated = true
			if user := devPreviewUserForRequest(r, mode); user != nil {
				response.Authenticated = true
				response.Resources = buildUserEffectiveAccess(s.store, authAccessMatrix, user, projectID, domainID, repositoryID)
				writeJSON(w, http.StatusOK, response)
				return
			}
		}
		response.Resources = buildDevModeEffectiveAccess(authAccessMatrix)
		writeJSON(w, http.StatusOK, response)
		return
	}

	resolution, err := resolveRequestAuth(r, settings, s.store, s.activeLocalAuthGeneration())
	if err != nil {
		response.Resources = buildDeniedEffectiveAccess(authAccessMatrix)
		writeJSON(w, http.StatusOK, response)
		return
	}

	response.Authenticated = true
	response.DomainID = effectiveAccessDomainID(s.store, resolution.User, requestedDomainID, repositoryID, projectID)
	response.Resources = buildUserEffectiveAccess(s.store, authAccessMatrix, resolution.User, projectID, response.DomainID, repositoryID)
	writeJSON(w, http.StatusOK, response)
}

// handleGetAuthEffectiveAccessForPrincipal answers "what can principal X do in scope Y?"
// for an arbitrary user or service account — the admin effective-access simulator. Unlike
// GET /auth/effective-access, which only ever reports for the caller, this is gated to
// user-lifecycle admins. It reports role-derived access only; a service account's API
// scopes are a separate second gate (serviceAccountAllowsRequest) that further narrows
// what its key can actually call, surfaced to the UI via ScopesNarrowApiAccess.
func (s *Server) handleGetAuthEffectiveAccessForPrincipal(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	if !s.currentRequestCanManageUserLifecycle(r) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	visibility := s.newUserVisibilityResolver(r)
	directory, err := visibility.activeDirectory()
	if err != nil {
		writeAdmittedAuthAuthorityError(w, err)
		return
	}
	principalType := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("principal_type")))
	principalID := strings.TrimSpace(r.URL.Query().Get("principal_id"))
	if principalID == "" {
		writeError(w, http.StatusBadRequest, "principal_id is required")
		return
	}
	projectID := normalizeProjectID(strings.TrimSpace(r.URL.Query().Get("project_id")))
	requestedDomainID := strings.TrimSpace(r.URL.Query().Get("domain_id"))
	repositoryID := strings.TrimSpace(r.URL.Query().Get("application_repository_id"))

	response := AuthEffectiveAccessResponse{
		Enabled:       true,
		Authenticated: true,
		Simulated:     true,
		ProjectID:     projectID,
		RepositoryID:  repositoryID,
		PrincipalType: principalType,
		PrincipalID:   principalID,
	}

	var principal *AuthenticatedUser
	switch principalType {
	case "user":
		user, err := s.store.GetUser(principalID)
		if err != nil || user == nil {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		if user.IdentityProvider == authProviderEntra || directory.Generation != 0 {
			if user.Active && entraUserMatchesDirectory(user, directory) {
				user.Bindings = append(user.Bindings, visibility.directoryBindings(user)...)
			} else {
				user.Bindings = nil
			}
		}
		principal = authenticatedUserFromStoredUser(user)
		principal.LocalScopeBoundViewer = strings.HasPrefix(strings.ToLower(strings.TrimSpace(user.Subject)), reservedLocalAuthSubjectPrefix)
		response.PrincipalName = firstNonEmpty(user.DisplayName, user.Subject)
	case "service_account":
		account, err := s.store.GetServiceAccount(principalID)
		if err != nil || account == nil {
			writeError(w, http.StatusNotFound, "service account not found")
			return
		}
		principal = authenticatedUserFromServiceAccount(account)
		response.PrincipalName = account.Name
		response.ScopesNarrowApiAccess = len(account.Scopes) > 0
	default:
		writeError(w, http.StatusBadRequest, "principal_type must be 'user' or 'service_account'")
		return
	}

	response.DomainID = effectiveAccessDomainID(s.store, principal, requestedDomainID, repositoryID, projectID)
	response.Resources = buildUserEffectiveAccess(s.store, authAccessMatrix, principal, projectID, response.DomainID, repositoryID)
	writeJSON(w, http.StatusOK, response)
}

func effectiveAccessDomainID(store storage.Store, user *AuthenticatedUser, domainID, repositoryID, projectID string) string {
	if user == nil || !user.EntraIdentity || domainID != "" || (repositoryID == "" && projectID == "") {
		return normalizeDomainID(domainID)
	}
	if store != nil {
		if repositoryID != "" {
			if repository, err := findApplicationRepositoryByID(store, repositoryID); err == nil && repository != nil {
				return normalizeDomainID(repository.DomainID)
			}
		} else if project, err := store.GetProject(normalizeProjectID(projectID)); err == nil && project != nil {
			// Evaluate container reads (view_domains, view_application_repository)
			// against the project's own domain, matching route authorization,
			// rather than defaulting to the default domain.
			return normalizeDomainID(project.DomainID)
		}
	}
	// An unknown repository or project does not refer to the default domain.
	return ""
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	if !s.currentRequestCanReadUsers(r) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	filter := storage.UserFilter{Query: strings.TrimSpace(r.URL.Query().Get("q")), Limit: queryInt(r, "limit", 100), Offset: queryInt(r, "offset", 0)}
	filter.Role = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("role")))
	if domainID := strings.TrimSpace(r.URL.Query().Get("domain_id")); domainID != "" {
		filter.DomainID = normalizeDomainID(domainID)
	}
	if projectID := strings.TrimSpace(r.URL.Query().Get("project_id")); projectID != "" {
		filter.ProjectID = normalizeProjectID(projectID)
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("active")); raw != "" {
		active := raw == "true" || raw == "1"
		filter.Active = &active
	}
	users, total, err := s.listVisibleUsersForRequest(r, filter)
	if err != nil {
		if errors.Is(err, storage.ErrEntraGenerationChanged) {
			writeAdmittedAuthAuthorityError(w, err)
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if filter.Limit <= 0 {
		filter.Limit = 100
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	writeJSON(w, http.StatusOK, AuthUserListResponse{
		Users:   users,
		Count:   len(users),
		Total:   total,
		Limit:   filter.Limit,
		Offset:  filter.Offset,
		HasMore: filter.Offset+len(users) < total,
	})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var req AuthUserRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	subject := strings.TrimSpace(req.Subject)
	if isReservedEntraSubject(subject) {
		writeError(w, http.StatusBadRequest, "Entra identities must be onboarded by object ID")
		return
	}

	if subject == "" {
		writeError(w, http.StatusBadRequest, "subject is required")
		return
	}
	if !s.currentRequestCanManageUserLifecycle(r) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	settings, generation, err := s.authAuthorityForAdmittedRequest(r)
	if err != nil {
		writeAdmittedAuthAuthorityError(w, err)
		return
	}
	if existing, err := s.store.GetUserBySubject(subject); err == nil && existing != nil {
		writeError(w, http.StatusConflict, "a user with this subject already exists")
		return
	}
	now := time.Now().UTC()
	active := true
	if req.Active != nil {
		active = *req.Active
	}
	user := &storage.User{ID: uuid.New().String(), Subject: subject, Email: strings.TrimSpace(req.Email), DisplayName: strings.TrimSpace(req.DisplayName), Active: active, CreatedAt: now, UpdatedAt: now}
	if !active {
		user.DisabledAt = &now
	}
	if store, ok := s.store.(legacyUserMutationStore); ok {
		err = store.SaveUserAtAuthGeneration(r.Context(), generation, isEntraAuth(settings), user)
	} else {
		err = s.store.SaveUser(user)
	}
	if err != nil {
		if rejectChangedUserAuthority(w, err) {
			return
		}
		if s.writeUserSubjectPersistenceError(w, subject, user.ID, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordAuditEvent(r, "auth.user.create", "success", "user", user.ID, "", map[string]any{"subject": user.Subject})
	writeJSON(w, http.StatusCreated, user)
}

type userOnboardingStore interface {
	SaveUserWithRoleBindings(user *storage.User, bindings []*storage.UserRoleBinding) error
}

type legacyUserMutationStore interface {
	SaveUserAtAuthGeneration(context.Context, int64, bool, *storage.User) error
	SaveLegacyUserWithRoleBindings(context.Context, int64, *storage.User, []*storage.UserRoleBinding) error
	UpdateLegacyUserIfUnchanged(context.Context, int64, *storage.User, *storage.User) (bool, error)
	UpdateLegacyUserActive(context.Context, int64, string, bool, time.Time) (bool, error)
	DeleteLegacyUser(context.Context, int64, string) (bool, error)
	BumpLegacyUserSessionEpoch(context.Context, int64, string, time.Time) (int, error)
	SaveLegacyUserRoleBinding(context.Context, int64, *storage.UserRoleBinding) error
	DeleteLegacyUserRoleBinding(context.Context, int64, string) (bool, error)
}

func rejectChangedUserAuthority(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, storage.ErrEntraGenerationChanged) {
		return false
	}
	writeAdmittedAuthAuthorityError(w, err)
	return true
}

type guardedAuthMutationStore interface {
	UpdateUserGuardLastAdmin(user *storage.User) (bool, error)
	UpdateUserActiveGuardLastAdmin(id string, active bool, updatedAt time.Time) (bool, error)
	DeleteUserGuardLastAdmin(id string) (bool, error)
	DeleteUserRoleBindingGuardLastAdmin(id string) (bool, error)
}

func isUserSubjectConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "users.subject") ||
		(strings.Contains(msg, "subject") && strings.Contains(msg, "unique")) ||
		(strings.Contains(msg, "subject") && strings.Contains(msg, "duplicate key"))
}

func isSQLiteBusyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "sqlite_busy") || strings.Contains(msg, "database is locked")
}

// writeUserSubjectPersistenceError maps a SaveUser failure to a client response.
// A genuine unique-subject violation is a 409. A transient SQLITE_BUSY is
// disambiguated by polling GetUserBySubject: a 409 is only reported if the
// subject is now held by a DIFFERENT user (another request won the create race).
// excludeID is the id of the user being written; on an update whose subject is
// unchanged, the user's own row already exists under that subject, so excluding
// it prevents a transient lock from being reported as a bogus duplicate 409.
func (s *Server) writeUserSubjectPersistenceError(w http.ResponseWriter, subject string, excludeID string, err error) bool {
	if isUserSubjectConflict(err) {
		writeError(w, http.StatusConflict, "a user with this subject already exists")
		return true
	}
	if !isSQLiteBusyError(err) || s.store == nil {
		return false
	}
	for i := 0; i < 5; i++ {
		time.Sleep(time.Duration(i+1) * 10 * time.Millisecond)
		if existing, lookupErr := s.store.GetUserBySubject(subject); lookupErr == nil && existing != nil && existing.ID != excludeID {
			writeError(w, http.StatusConflict, "a user with this subject already exists")
			return true
		}
	}
	return false
}

func (s *Server) handleOnboardUser(w http.ResponseWriter, r *http.Request) {
	if !s.currentRequestCanManageUserLifecycle(r) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	onboardingStore, ok := s.store.(userOnboardingStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "transactional user onboarding is not supported by this storage backend")
		return
	}
	settings, generation, authorityErr := s.authAuthorityForAdmittedRequest(r)
	if authorityErr != nil {
		writeAdmittedAuthAuthorityError(w, authorityErr)
		return
	}
	var req AuthUserOnboardRequest
	if isEntraAuth(settings) {
		if !decodeEntraMutationJSON(w, r, &req) {
			return
		}
		s.onboardEntraUser(w, r, settings, generation, req)
		return
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.EntraObjectID != "" || req.RestoreOffboarded {
		writeError(w, http.StatusBadRequest, "Entra onboarding requires Entra authentication")
		return
	}

	subject := strings.TrimSpace(req.Subject)
	if isReservedEntraSubject(subject) {
		writeError(w, http.StatusBadRequest, "Entra identities must be onboarded by object ID")
		return
	}

	if subject == "" {
		writeError(w, http.StatusBadRequest, "subject is required")
		return
	}
	if len(req.Bindings) == 0 {
		writeError(w, http.StatusBadRequest, "at least one initial binding is required")
		return
	}
	if existing, err := s.store.GetUserBySubject(subject); err == nil && existing != nil {
		writeError(w, http.StatusConflict, "a user with this subject already exists")
		return
	}
	now := time.Now().UTC()
	active := true
	if req.Active != nil {
		active = *req.Active
	}
	user := &storage.User{ID: uuid.New().String(), Subject: subject, Email: strings.TrimSpace(req.Email), DisplayName: strings.TrimSpace(req.DisplayName), Active: active, CreatedAt: now, UpdatedAt: now}
	if !active {
		user.DisabledAt = &now
	}
	bindings := make([]*storage.UserRoleBinding, 0, len(req.Bindings))
	for _, bindingReq := range req.Bindings {
		binding := normalizeUserBindingRequest(user.ID, bindingReq)
		if binding.Role == "" || binding.ScopeType == "" {
			writeError(w, http.StatusBadRequest, "scope_type and role are required")
			return
		}
		if !isCanonicalRole(binding.Role) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported role %q (expected one of viewer, editor, project_admin, system_admin)", binding.Role))
			return
		}
		if status, message := validateUserBindingScope(s.store, bindingReq, binding); status != 0 {
			writeError(w, status, message)
			return
		}
		if !s.canManageUserBinding(r, binding) {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		binding.ID = uuid.New().String()
		binding.CreatedAt = now
		binding.UpdatedAt = now
		bindings = append(bindings, binding)
	}
	var err error
	if store, ok := s.store.(legacyUserMutationStore); ok {
		err = store.SaveLegacyUserWithRoleBindings(r.Context(), generation, user, bindings)
	} else {
		err = onboardingStore.SaveUserWithRoleBindings(user, bindings)
	}
	if err != nil {
		if rejectChangedUserAuthority(w, err) {
			return
		}
		if errors.Is(err, storage.ErrRoleScopeNotFound) {
			writeError(w, http.StatusConflict, "a requested role scope was deleted while the user was being onboarded; reload and retry")
			return
		}
		if s.writeUserSubjectPersistenceError(w, subject, user.ID, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	user.Bindings = bindings
	if reloaded, err := s.store.GetUser(user.ID); err == nil && reloaded != nil {
		user = reloaded
	}
	s.recordAuditEvent(r, "auth.user.onboard", "success", "user", user.ID, "", map[string]any{"subject": user.Subject, "binding_count": len(bindings)})
	writeJSON(w, http.StatusCreated, user)
}

func (s *Server) handleGetUser(w http.ResponseWriter, r *http.Request) {
	if !s.currentRequestCanReadUsers(r) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	visibility := s.newUserVisibilityResolver(r)
	if _, err := visibility.activeDirectory(); err != nil {
		writeAdmittedAuthAuthorityError(w, err)
		return
	}
	user, ok := s.loadUserForRequest(w, r)
	if !ok {
		return
	}
	if !visibility.userVisible(user) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	writeJSON(w, http.StatusOK, visibility.visibleUser(user))
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	user, ok := s.loadUserForRequest(w, r)
	if !ok {
		return
	}
	if !s.currentRequestCanManageUserLifecycle(r) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var req AuthUserPatchRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	authority, ok := s.userWriteAuthority(w, r)
	if !ok {
		return
	}
	expected := *user
	expected.DisabledAt = cloneTimePtr(user.DisabledAt)
	deactivating := req.Active != nil && !*req.Active && user.Active
	if deactivating && !s.guardSystemAdminLockout(w, r, user, "disable", authority.entra()) {
		return
	}
	// Run ALL validation (including the subject-change checks) BEFORE persisting
	// anything, so a request that ultimately 4xx/5xxs does not leave a partial
	// mutation. Previously the atomic deactivation was committed first, so a
	// {active:false, subject:"taken"} request disabled the user and then returned
	// 409 for the subject conflict.
	if nextSubject := strings.TrimSpace(req.Subject); nextSubject != "" && nextSubject != strings.TrimSpace(user.Subject) {
		if isReservedEntraSubject(nextSubject) || user.IdentityProvider == authProviderEntra {
			writeError(w, http.StatusBadRequest, "Entra identity subjects are immutable")
			return
		}

		if s.isSelfRequest(r, user) {
			writeError(w, http.StatusConflict, "you cannot rename your own account subject")
			return
		}
		if !authority.entra() && userHasActiveGlobalSystemAdmin(user) && s.wouldOrphanSystemAdmins(user) {
			writeError(w, http.StatusConflict, "cannot rename the last active system administrator subject")
			return
		}
		if existing, err := s.store.GetUserBySubject(nextSubject); err == nil && existing != nil && existing.ID != user.ID {
			writeError(w, http.StatusConflict, "a user with this subject already exists")
			return
		}
		user.Subject = nextSubject
	}
	if req.Email != nil {
		user.Email = strings.TrimSpace(*req.Email)
	} else if !authority.entra() && user.IdentityProvider != authProviderEntra {
		user.Email = ""
	}
	if req.DisplayName != nil {
		user.DisplayName = strings.TrimSpace(*req.DisplayName)
	} else if !authority.entra() && user.IdentityProvider != authProviderEntra {
		user.DisplayName = ""
	}
	user.UpdatedAt = time.Now().UTC()
	if req.Active != nil {
		user.Active = *req.Active
		if !user.Active {
			now := user.UpdatedAt
			user.DisabledAt = &now
		} else {
			user.DisabledAt = nil
		}
	}
	if authority.entra() {
		s.writeEntraUserLifecycle(w, r, authority, storage.EntraUserLifecycleMutation{
			Action: storage.EntraUserUpdate, UserID: user.ID, Profile: user, Expected: &expected,
		})
		return
	}
	var updated bool
	var err error
	if store, ok := s.store.(legacyUserMutationStore); ok {
		updated, err = store.UpdateLegacyUserIfUnchanged(r.Context(), authority.directory.Generation, user, &expected)
	} else if updater, ok := s.store.(interface {
		UpdateUserGuardLastAdminIfUnchanged(*storage.User, *storage.User) (bool, error)
	}); ok {
		updated, err = updater.UpdateUserGuardLastAdminIfUnchanged(user, &expected)
	} else {
		writeError(w, http.StatusNotImplemented, "optimistic user updates are not supported by this storage backend")
		return
	}
	if err != nil {
		if rejectChangedUserAuthority(w, err) {
			return
		}
		if errors.Is(err, storage.ErrUserConcurrentChange) {
			writeError(w, http.StatusConflict, "user changed while the update was in flight; reload and retry")
			return
		}
		if s.writeUserSubjectPersistenceError(w, user.Subject, user.ID, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !updated {
		writeError(w, http.StatusConflict, "cannot update the last active system administrator")
		return
	}
	s.recordAuditEvent(r, "auth.user.update", "success", "user", user.ID, "", map[string]any{"subject": user.Subject})
	writeJSON(w, http.StatusOK, user)
}

func (s *Server) handleCreateUserBinding(w http.ResponseWriter, r *http.Request) {
	user, ok := s.loadUserForRequest(w, r)
	if !ok {
		return
	}
	var req AuthUserBindingRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	binding := normalizeUserBindingRequest(user.ID, req)
	if binding.Role == "" || binding.ScopeType == "" {
		writeError(w, http.StatusBadRequest, "scope_type and role are required")
		return
	}
	if !isCanonicalRole(binding.Role) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported role %q (expected one of viewer, editor, project_admin, system_admin)", binding.Role))
		return
	}
	if status, message := validateUserBindingScope(s.store, req, binding); status != 0 {
		writeError(w, status, message)
		return
	}
	if !s.canManageUserBinding(r, binding) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	authority, ok := s.userWriteAuthority(w, r)
	if !ok {
		return
	}
	if authority.entra() {
		store, ok := s.store.(entraUserWriteStore)
		if !ok {
			writeError(w, http.StatusServiceUnavailable, "Entra binding storage unavailable")
			return
		}
		grants, ok := normalizeDirectoryGrants(w, []directoryGrantRequest{directoryGrantRequest(req)})
		if !ok {
			return
		}
		result, err := s.mutateEntraDirectBindings(r, store, authority.settings, authority.directory, user.ID, grants, nil)
		if err != nil {
			writeDirectoryMutationError(w, err)
			return
		}
		for _, grant := range result {
			if grant.ScopeType == binding.ScopeType && grant.ScopeID == binding.ScopeID && grant.Role == binding.Role {
				binding.ID = grant.ID
				status := http.StatusCreated
				if grant.ID != grants[0].ID {
					status = http.StatusOK
				}
				writeJSON(w, status, binding)
				return
			}
		}
		writeError(w, http.StatusServiceUnavailable, "saved binding could not be read")
		return
	}
	if user.IdentityProvider == authProviderEntra {
		writeError(w, http.StatusConflict, "Entra directory is not configured")
		return
	}

	// The storage upsert keys on (user_id, scope_type, scope_id, role) and does NOT
	// change an existing row's id/created_at. So preserve the existing identity when the
	// grant already exists (a no-op re-grant), mint a fresh one otherwise, and report
	// 200 vs 201 honestly instead of always returning a brand-new (non-canonical) id.
	now := time.Now().UTC()
	existing := findMatchingBinding(user.Bindings, binding)
	if existing != nil {
		binding.ID = existing.ID
		binding.CreatedAt = existing.CreatedAt
	} else {
		binding.ID = uuid.New().String()
		binding.CreatedAt = now
	}
	binding.UpdatedAt = now
	var err error
	if store, ok := s.store.(legacyUserMutationStore); ok {
		err = store.SaveLegacyUserRoleBinding(r.Context(), authority.directory.Generation, binding)
	} else {
		err = s.store.SaveUserRoleBinding(binding)
	}
	if err != nil {
		if rejectChangedUserAuthority(w, err) {
			return
		}
		if errors.Is(err, storage.ErrUserNotFound) {
			writeError(w, http.StatusConflict, "user was deleted while the binding was being saved")
			return
		}
		if errors.Is(err, storage.ErrRoleScopeNotFound) {
			writeError(w, http.StatusConflict, "role scope was deleted while the binding was being saved; reload and retry")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Return the authoritative stored row so the client never receives an id that does
	// not match persisted state.
	stored := binding
	if refreshed, err := s.store.ListUserRoleBindings(user.ID); err == nil {
		if match := findMatchingBinding(refreshed, binding); match != nil {
			stored = match
		}
	}
	status := http.StatusCreated
	if existing != nil {
		status = http.StatusOK
	}
	s.recordAuditEvent(r, "auth.user.binding.create", "success", "user", user.ID, projectIDForBinding(binding), map[string]any{"subject": user.Subject, "scope_type": binding.ScopeType, "scope_id": binding.ScopeID, "role": binding.Role})
	writeJSON(w, status, stored)
}

func findMatchingBinding(bindings []*storage.UserRoleBinding, target *storage.UserRoleBinding) *storage.UserRoleBinding {
	if target == nil {
		return nil
	}
	for _, candidate := range bindings {
		if candidate == nil {
			continue
		}
		if candidate.ScopeType == target.ScopeType && candidate.ScopeID == target.ScopeID && strings.EqualFold(candidate.Role, target.Role) {
			return candidate
		}
	}
	return nil
}

func (s *Server) handleDeleteUserBinding(w http.ResponseWriter, r *http.Request) {
	user, ok := s.loadUserForRequest(w, r)
	if !ok {
		return
	}
	bindingID := strings.TrimSpace(r.PathValue("binding_id"))
	var binding *storage.UserRoleBinding
	for _, candidate := range user.Bindings {
		if candidate.ID == bindingID {
			binding = candidate
			break
		}
	}
	if binding == nil {
		writeError(w, http.StatusNotFound, "binding not found")
		return
	}
	if !s.canManageUserBinding(r, binding) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	authority, ok := s.userWriteAuthority(w, r)
	if !ok {
		return
	}
	if authority.entra() {
		store, ok := s.store.(entraUserWriteStore)
		if !ok {
			writeError(w, http.StatusServiceUnavailable, "Entra binding storage unavailable")
			return
		}
		if _, err := s.mutateEntraDirectBindings(r, store, authority.settings, authority.directory, user.ID, nil, []string{bindingID}); err != nil {
			writeDirectoryMutationError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"deleted": bindingID})
		return
	}
	if user.IdentityProvider == authProviderEntra {
		writeError(w, http.StatusConflict, "Entra directory is not configured")
		return
	}

	if binding.ScopeType == "global" && strings.EqualFold(strings.TrimSpace(binding.Role), RoleSystemAdmin) &&
		!s.guardSystemAdminLockout(w, r, user, "revoke", false) {
		return
	}
	legacyStore, fenced := s.store.(legacyUserMutationStore)
	guardedStore, guarded := s.store.(guardedAuthMutationStore)
	if fenced || guarded {
		var deleted bool
		var err error
		if fenced {
			deleted, err = legacyStore.DeleteLegacyUserRoleBinding(r.Context(), authority.directory.Generation, bindingID)
		} else {
			deleted, err = guardedStore.DeleteUserRoleBindingGuardLastAdmin(bindingID)
		}
		if err != nil {
			if rejectChangedUserAuthority(w, err) {
				return
			}
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !deleted {
			writeError(w, http.StatusConflict, "cannot remove the last active system administrator grant")
			return
		}
		s.recordAuditEvent(r, "auth.user.binding.delete", "success", "user", user.ID, projectIDForBinding(binding), map[string]any{"subject": user.Subject, "scope_type": binding.ScopeType, "scope_id": binding.ScopeID, "role": binding.Role})
		writeJSON(w, http.StatusOK, map[string]string{"deleted": bindingID})
		return
	}
	if err := s.store.DeleteUserRoleBinding(bindingID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordAuditEvent(r, "auth.user.binding.delete", "success", "user", user.ID, projectIDForBinding(binding), map[string]any{"subject": user.Subject, "scope_type": binding.ScopeType, "scope_id": binding.ScopeID, "role": binding.Role})
	writeJSON(w, http.StatusOK, map[string]string{"deleted": bindingID})
}

func (s *Server) handleRevokeUserSessions(w http.ResponseWriter, r *http.Request) {
	user, ok := s.loadUserForRequest(w, r)
	if !ok {
		return
	}
	if !s.currentRequestCanManageUserLifecycle(r) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	authority, ok := s.userWriteAuthority(w, r)
	if !ok {
		return
	}
	if authority.entra() {
		s.writeEntraUserLifecycle(w, r, authority, storage.EntraUserLifecycleMutation{Action: storage.EntraUserRevokeSessions, UserID: user.ID})
		return
	}
	updatedAt := time.Now().UTC()
	var epoch int
	var err error
	if store, ok := s.store.(legacyUserMutationStore); ok {
		epoch, err = store.BumpLegacyUserSessionEpoch(r.Context(), authority.directory.Generation, user.ID, updatedAt)
	} else {
		epoch, err = s.store.BumpUserSessionEpoch(user.ID, updatedAt)
	}
	if err != nil {
		if rejectChangedUserAuthority(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	user.SessionEpoch = epoch
	user.UpdatedAt = updatedAt
	s.recordAuditEvent(r, "auth.user.sessions.revoke", "success", "user", user.ID, "", map[string]any{"subject": user.Subject, "session_epoch": epoch})
	writeJSON(w, http.StatusOK, user)
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	user, ok := s.loadUserForRequest(w, r)
	if !ok {
		return
	}
	if !s.currentRequestCanManageUserLifecycle(r) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	authority, ok := s.userWriteAuthority(w, r)
	if !ok {
		return
	}
	// Hard delete removes the user and (explicitly) their role bindings. Guard against
	// self-deletion and deleting the last system administrator, same as disable. For an
	// audit-trail-preserving lifecycle, prefer disable; this is the GDPR/offboarding path.
	if !s.guardSystemAdminLockout(w, r, user, "delete", authority.entra()) {
		return
	}
	if authority.entra() {
		s.writeEntraUserLifecycle(w, r, authority, storage.EntraUserLifecycleMutation{Action: storage.EntraUserDelete, UserID: user.ID})
		return
	}
	legacyStore, fenced := s.store.(legacyUserMutationStore)
	guardedStore, guarded := s.store.(guardedAuthMutationStore)
	if fenced || guarded {
		var deleted bool
		var err error
		if fenced {
			deleted, err = legacyStore.DeleteLegacyUser(r.Context(), authority.directory.Generation, user.ID)
		} else {
			deleted, err = guardedStore.DeleteUserGuardLastAdmin(user.ID)
		}
		if err != nil {
			if rejectChangedUserAuthority(w, err) {
				return
			}
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !deleted {
			writeError(w, http.StatusConflict, "cannot delete the last active system administrator")
			return
		}
		s.recordAuditEvent(r, "auth.user.delete", "success", "user", user.ID, "", map[string]any{"subject": user.Subject})
		writeJSON(w, http.StatusOK, map[string]string{"deleted": user.ID})
		return
	}
	if ghStore, ok := s.store.(storage.GitHubConnectionStore); ok {
		seenKeys := map[string]struct{}{}
		for _, key := range []string{user.Subject, user.ID} {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			if _, seen := seenKeys[key]; seen {
				continue
			}
			seenKeys[key] = struct{}{}
			if err := ghStore.DeleteGitHubConnection(key); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
	}
	if err := s.store.DeleteUser(user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordAuditEvent(r, "auth.user.delete", "success", "user", user.ID, "", map[string]any{"subject": user.Subject})
	writeJSON(w, http.StatusOK, map[string]string{"deleted": user.ID})
}

func (s *Server) handleDisableUser(w http.ResponseWriter, r *http.Request) {
	s.setUserActive(w, r, false)
}

func (s *Server) handleEnableUser(w http.ResponseWriter, r *http.Request) {
	s.setUserActive(w, r, true)
}

func (s *Server) setUserActive(w http.ResponseWriter, r *http.Request, active bool) {
	user, ok := s.loadUserForRequest(w, r)
	if !ok {
		return
	}
	if !s.currentRequestCanManageUserLifecycle(r) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	authority, ok := s.userWriteAuthority(w, r)
	if !ok {
		return
	}
	if !active && !s.guardSystemAdminLockout(w, r, user, "disable", authority.entra()) {
		return
	}
	if authority.entra() {
		action := storage.EntraUserDisable
		if active {
			action = storage.EntraUserEnable
		}
		s.writeEntraUserLifecycle(w, r, authority, storage.EntraUserLifecycleMutation{Action: action, UserID: user.ID})
		return
	}
	updatedAt := time.Now().UTC()
	legacyStore, fenced := s.store.(legacyUserMutationStore)
	guardedStore, guarded := s.store.(guardedAuthMutationStore)
	if fenced || (guarded && !active) {
		var updated bool
		var err error
		if fenced {
			updated, err = legacyStore.UpdateLegacyUserActive(r.Context(), authority.directory.Generation, user.ID, active, updatedAt)
		} else {
			updated, err = guardedStore.UpdateUserActiveGuardLastAdmin(user.ID, active, updatedAt)
		}
		if err != nil {
			if rejectChangedUserAuthority(w, err) {
				return
			}
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !updated {
			writeError(w, http.StatusConflict, "cannot disable the last active system administrator")
			return
		}
	} else if err := s.store.UpdateUserActive(user.ID, active, updatedAt); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	user.Active = active
	user.UpdatedAt = updatedAt
	if !active {
		user.DisabledAt = &updatedAt
	} else {
		user.DisabledAt = nil
	}
	action := "auth.user.enable"
	if !active {
		action = "auth.user.disable"
	}
	s.recordAuditEvent(r, action, "success", "user", user.ID, "", map[string]any{"subject": user.Subject})
	writeJSON(w, http.StatusOK, user)
}

// guardSystemAdminLockout blocks a destructive change (action is "disable" or "revoke")
// that would either (a) target the caller's own account/grant, or (b) leave the platform
// with zero active system administrators. It writes a 409 and returns false when blocked.
func (s *Server) guardSystemAdminLockout(w http.ResponseWriter, r *http.Request, target *storage.User, action string, entra bool) bool {
	// noun describes what the destructive action removes, for the 409 messages.
	selfMsg, orphanMsg := "you cannot disable your own account", "cannot disable the last active system administrator"
	switch action {
	case "revoke":
		selfMsg, orphanMsg = "you cannot remove your own system administrator grant", "cannot remove the last active system administrator grant"
	case "delete":
		selfMsg, orphanMsg = "you cannot delete your own account", "cannot delete the last active system administrator"
	}
	if s.isSelfRequest(r, target) {
		writeError(w, http.StatusConflict, selfMsg)
		return false
	}
	if !entra && s.wouldOrphanSystemAdmins(target) {
		writeError(w, http.StatusConflict, orphanMsg)
		return false
	}
	return true
}

type authUserWriteAuthority struct {
	settings  AuthSettings
	directory storage.EntraDirectory
}

func (a authUserWriteAuthority) entra() bool {
	return isEntraAuth(a.settings)
}

func (s *Server) userWriteAuthority(w http.ResponseWriter, r *http.Request) (authUserWriteAuthority, bool) {
	settings, generation, err := s.authAuthorityForAdmittedRequest(r)
	if err != nil {
		writeAdmittedAuthAuthorityError(w, err)
		return authUserWriteAuthority{}, false
	}
	return authUserWriteAuthority{settings: settings, directory: entraDirectory(settings, generation)}, true
}

func (s *Server) writeEntraUserLifecycle(w http.ResponseWriter, r *http.Request, authority authUserWriteAuthority, mutation storage.EntraUserLifecycleMutation) {
	store, ok := s.store.(interface {
		MutateEntraUserLifecycle(context.Context, storage.EntraUserLifecycleMutation) error
	})
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "Entra lifecycle storage unavailable")
		return
	}
	now := time.Now().UTC()
	mutation.Directory = authority.directory
	mutation.Actor = s.directoryActor(r, authority.settings, now)
	mutation.Event = directoryAuditEvent(r, "auth.user."+string(mutation.Action), "user", mutation.UserID, now)
	if err := store.MutateEntraUserLifecycle(r.Context(), mutation); err != nil {
		switch {
		case errors.Is(err, storage.ErrUserConcurrentChange):
			writeError(w, http.StatusConflict, "user changed while the update was in flight; reload and retry")
		case errors.Is(err, storage.ErrReservedEntraIdentity):
			writeError(w, http.StatusBadRequest, "Entra identity subjects are immutable")
		default:
			writeDirectoryMutationError(w, err)
		}
		return
	}
	if mutation.Action == storage.EntraUserDelete {
		writeJSON(w, http.StatusOK, map[string]string{"deleted": mutation.UserID})
		return
	}
	user, err := s.store.GetUser(mutation.UserID)
	if err != nil {
		writeDirectoryMutationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, user)
}

func (s *Server) isSelfRequest(r *http.Request, target *storage.User) bool {
	if target == nil {
		return false
	}
	user, ok := AuthenticatedUserFromContext(r.Context())
	if !ok || user == nil {
		return false
	}
	if user.ID != "" && user.ID == target.ID {
		return true
	}
	subject := strings.TrimSpace(user.Subject)
	return subject != "" && strings.EqualFold(subject, strings.TrimSpace(target.Subject))
}

func userHasActiveGlobalSystemAdmin(user *storage.User) bool {
	if user == nil || !user.Active {
		return false
	}
	for _, binding := range user.Bindings {
		if binding == nil {
			continue
		}
		if strings.TrimSpace(binding.ScopeType) == "global" && strings.EqualFold(strings.TrimSpace(binding.Role), RoleSystemAdmin) {
			return true
		}
	}
	return false
}

// wouldOrphanSystemAdmins reports whether removing the target's global system-admin
// access (by disabling them or deleting their global admin binding) would leave the
// platform with zero active system administrators.
func (s *Server) wouldOrphanSystemAdmins(target *storage.User) bool {
	if s.store == nil || !userHasActiveGlobalSystemAdmin(target) {
		return false
	}
	count, err := s.store.CountActiveGlobalRoleHolders(RoleSystemAdmin)
	if err != nil {
		// Be conservative: if we cannot confirm another admin exists, block the
		// destructive change rather than risk a permanent lockout.
		return true
	}
	return count <= 1
}

func (s *Server) loadUserForRequest(w http.ResponseWriter, r *http.Request) (*storage.User, bool) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return nil, false
	}
	user, err := s.store.GetUser(strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return nil, false
	}
	return user, true
}

func queryInt(r *http.Request, key string, fallback int) int {
	value := fallback
	if raw := strings.TrimSpace(r.URL.Query().Get(key)); raw != "" {
		if _, err := fmt.Sscanf(raw, "%d", &value); err != nil {
			return fallback
		}
	}
	return value
}

func isCanonicalRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case RoleViewer, RoleEditor, RoleProjectAdmin, RoleSystemAdmin, RoleCIRunner:
		return true
	default:
		return false
	}
}

func normalizeUserBindingRequest(userID string, req AuthUserBindingRequest) *storage.UserRoleBinding {
	scopeType := strings.TrimSpace(req.ScopeType)
	scopeID := strings.TrimSpace(req.ScopeID)
	role := strings.ToLower(strings.TrimSpace(req.Role))
	switch scopeType {
	case "global":
		scopeID = ""
	case "project":
		scopeID = normalizeProjectID(scopeID)
	case "domain":
		scopeID = normalizeDomainID(scopeID)
	case "application_repository":
		// keep explicit repository id
	default:
		scopeType = ""
	}
	return &storage.UserRoleBinding{UserID: userID, ScopeType: scopeType, ScopeID: scopeID, Role: role}
}

func validateUserBindingScope(store storage.Store, req AuthUserBindingRequest, binding *storage.UserRoleBinding) (int, string) {
	if binding == nil || binding.ScopeType == "" {
		return http.StatusBadRequest, "scope_type and role are required"
	}
	rawScopeID := strings.TrimSpace(req.ScopeID)
	switch binding.ScopeType {
	case "global":
		return 0, ""
	case "project":
		if rawScopeID == "" {
			return http.StatusBadRequest, "project scope_id is required"
		}
		if store == nil {
			return http.StatusServiceUnavailable, "storage is not configured"
		}
		if _, err := store.GetProject(binding.ScopeID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return http.StatusBadRequest, "project scope_id does not exist"
			}
			return http.StatusInternalServerError, err.Error()
		}
	case "domain":
		if rawScopeID == "" {
			return http.StatusBadRequest, "domain scope_id is required"
		}
		if store == nil {
			return http.StatusServiceUnavailable, "storage is not configured"
		}
		if _, err := store.GetDomain(binding.ScopeID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return http.StatusBadRequest, "domain scope_id does not exist"
			}
			return http.StatusInternalServerError, err.Error()
		}
	case "application_repository":
		if rawScopeID == "" {
			return http.StatusBadRequest, "application_repository scope_id is required"
		}
		if store == nil {
			return http.StatusServiceUnavailable, "storage is not configured"
		}
		found, status, message := applicationRepositoryScopeExists(store, binding.ScopeID)
		if status != 0 {
			return status, message
		}
		if !found {
			return http.StatusBadRequest, "application_repository scope_id does not exist"
		}
	default:
		return http.StatusBadRequest, "scope_type and role are required"
	}
	return 0, ""
}

func applicationRepositoryScopeExists(store storage.Store, repositoryID string) (bool, int, string) {
	repository, err := findApplicationRepositoryByID(store, repositoryID)
	if err != nil {
		return false, http.StatusInternalServerError, err.Error()
	}
	return repository != nil, 0, ""
}

func findApplicationRepositoryByID(store storage.Store, repositoryID string) (*storage.ApplicationRepository, error) {
	repositoryID = strings.TrimSpace(repositoryID)
	domains, err := store.ListDomains()
	if err != nil {
		return nil, err
	}
	for _, domain := range domains {
		if domain == nil {
			continue
		}
		repository, err := store.GetApplicationRepository(domain.ID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, err
		}
		if repository != nil && strings.TrimSpace(repository.ID) == repositoryID {
			return repository, nil
		}
	}
	return nil, nil
}

func (s *Server) currentRequestCanManageUserLifecycle(r *http.Request) bool {
	if isAuthBypassMode(s.authSettingsForRequest().Mode) {
		return true
	}
	return currentUserCanManageUserLifecycle(r)
}

func (s *Server) currentRequestCanReadUsers(r *http.Request) bool {
	if isAuthBypassMode(s.authSettingsForRequest().Mode) {
		return true
	}
	return currentUserCanManageUserLifecycle(r) || currentUserCanManageUserBindings(r, s.store)
}

func (s *Server) currentRequestCanViewUserActivity(r *http.Request) bool {
	if isAuthBypassMode(s.authSettingsForRequest().Mode) {
		return true
	}
	return currentUserCanViewUserActivity(r, s.store)
}

func (s *Server) canManageUserBinding(r *http.Request, binding *storage.UserRoleBinding) bool {
	if isAuthBypassMode(s.authSettingsForRequest().Mode) {
		return true
	}
	return canManageBinding(r, s.store, binding)
}

func currentUserCanManageUserLifecycle(r *http.Request) bool {
	user, ok := AuthenticatedUserFromContext(r.Context())
	if !ok || user == nil {
		return false
	}
	return user.hasGlobalRole(RoleSystemAdmin)
}

func currentUserCanViewUserActivity(r *http.Request, store storage.Store) bool {
	user, ok := AuthenticatedUserFromContext(r.Context())
	if !ok || user == nil {
		return false
	}
	return user.hasGlobalRole(RoleSystemAdmin, RoleProjectAdmin) || hasAnyScopedProjectAdmin(user, store)
}

func currentUserCanManageUserBindings(r *http.Request, store storage.Store) bool {
	user, ok := AuthenticatedUserFromContext(r.Context())
	if !ok || user == nil {
		return false
	}
	return user.hasGlobalRole(RoleSystemAdmin, RoleProjectAdmin) || hasAnyScopedProjectAdmin(user, store)
}

func canManageBinding(r *http.Request, store storage.Store, binding *storage.UserRoleBinding) bool {
	return canManageBindingWithProjectScopes(r, store, binding, nil)
}

func canManageBindingWithProjectScopes(r *http.Request, store storage.Store, binding *storage.UserRoleBinding, scopes map[string]storage.EntraUserProjectScope) bool {
	user, ok := AuthenticatedUserFromContext(r.Context())
	if !ok || user == nil || binding == nil {
		return false
	}
	if user.hasGlobalRole(RoleSystemAdmin) {
		return true
	}
	if binding.Role == RoleSystemAdmin || binding.ScopeType == "global" {
		return false
	}
	if user.hasGlobalRole(RoleProjectAdmin) {
		return true
	}
	switch binding.ScopeType {
	case "project":
		if user.hasProjectRole(binding.ScopeID, RoleProjectAdmin) {
			return true
		}
		if scopes != nil {
			scope, found := scopes[binding.ScopeID]
			return found && (user.hasDomainRole(scope.DomainID, RoleProjectAdmin) || user.hasRepositoryRole(scope.RepositoryID, RoleProjectAdmin))
		}
		if store != nil {
			if project, err := store.GetProject(binding.ScopeID); err == nil && project != nil {
				return user.hasDomainRole(project.DomainID, RoleProjectAdmin) ||
					user.hasRepositoryRole(repositoryIDForProject(store, project), RoleProjectAdmin)
			}
		}
		return false
	case "domain":
		return user.hasDomainRole(binding.ScopeID, RoleProjectAdmin)
	case "application_repository":
		return user.hasRepositoryRole(binding.ScopeID, RoleProjectAdmin)
	}
	return false
}

// repositoryIDForProject resolves the repository that owns a project's
// category. The category is authoritative when present; the domain repository
// fallback keeps legacy projects without category placement manageable.
func repositoryIDForProject(store storage.Store, project *storage.Project) string {
	id, _ := repositoryIDForProjectChecked(store, project)
	return id
}

// repositoryIDForProjectChecked is repositoryIDForProject that also returns
// the first store failure (other than a missing row) among its reads; the id
// is the same.
func repositoryIDForProjectChecked(store storage.Store, project *storage.Project) (string, error) {
	if store == nil || project == nil {
		return "", nil
	}
	var failure error
	note := func(err error) {
		if err != nil && failure == nil && !errors.Is(err, sql.ErrNoRows) {
			failure = err
		}
	}
	if categoryID := strings.TrimSpace(project.CategoryID); categoryID != "" {
		category, err := store.GetRepositoryCategory(categoryID)
		if err == nil && category != nil {
			return strings.TrimSpace(category.RepositoryID), nil
		}
		note(err)
	}
	repository, err := store.GetApplicationRepository(normalizeDomainID(project.DomainID))
	if err == nil && repository != nil {
		return strings.TrimSpace(repository.ID), failure
	}
	note(err)
	return "", failure
}

// administeredProjectScope returns the set of project IDs whose user-activity and
// usage the current caller may read, plus whether the caller has unrestricted (global)
// visibility. Global system_admin / project_admin (and auth-bypass mode) see everything;
// scoped admins are limited to projects they administer directly, via their domain, or
// via that domain's application repository — mirroring canManageBinding's project logic.
// This is the load-bearing guard against a single-scope admin reading the whole tenant's
// audit trail and usage through /auth/user-activity.
func (s *Server) administeredProjectScope(r *http.Request) (map[string]struct{}, bool) {
	if isAuthBypassMode(s.authSettingsForRequest().Mode) {
		return nil, true
	}
	user, ok := AuthenticatedUserFromContext(r.Context())
	if !ok || user == nil {
		return map[string]struct{}{}, false
	}
	if user.hasGlobalRole(RoleSystemAdmin, RoleProjectAdmin) {
		return nil, true
	}
	scope := map[string]struct{}{}
	if s.store == nil {
		return scope, false
	}
	projects, err := s.store.ListProjects()
	if err != nil {
		return scope, false
	}
	for _, project := range projects {
		if project == nil {
			continue
		}
		pid := normalizeProjectID(project.ID)
		if user.hasProjectRole(pid, RoleProjectAdmin) ||
			user.hasDomainRole(project.DomainID, RoleProjectAdmin) ||
			user.hasRepositoryRole(repositoryIDForProject(s.store, project), RoleProjectAdmin) {
			scope[pid] = struct{}{}
		}
	}
	return scope, false
}

// applyActivityScope constrains an audit/usage filter to the caller's administered
// project set when they lack global visibility. It returns false (after writing a 403)
// if the caller explicitly requested a project_id outside their scope.
func applyActivityScope(w http.ResponseWriter, filter *storage.AuditEventFilter, scope map[string]struct{}) bool {
	if filter.ProjectID != "" {
		if _, ok := scope[normalizeProjectID(filter.ProjectID)]; !ok {
			writeError(w, http.StatusForbidden, "forbidden")
			return false
		}
		return true
	}
	ids := make([]string, 0, len(scope))
	for id := range scope {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	filter.ProjectIDs = ids
	return true
}

func hasAnyScopedProjectAdmin(user *AuthenticatedUser, store storage.Store) bool {
	for _, roles := range user.ProjectRoles {
		if _, ok := roles[RoleProjectAdmin]; ok {
			return true
		}
	}
	for _, roles := range user.DomainRoles {
		if _, ok := roles[RoleProjectAdmin]; ok {
			return true
		}
	}
	for _, roles := range user.RepositoryRoles {
		if _, ok := roles[RoleProjectAdmin]; ok {
			return true
		}
	}
	return false
}

// userBindingScopeKey identifies the only binding fields canManageBinding
// actually reads. Two bindings with the same triple always get the same answer
// for a given caller, so the answer is safe to memoize per request.
type userBindingScopeKey struct {
	role      string
	scopeType string
	scopeID   string
}

// userVisibilityResolver memoizes the request-scoped inputs to user/binding
// visibility for the duration of one listing.
//
// canManageBinding's answer depends only on the authenticated caller (fixed for
// the request) and the binding's (role, scope_type, scope_id) triple, but
// resolving a project-scoped binding costs up to three store reads
// (GetProject + GetRepositoryCategory/GetApplicationRepository) and every
// entry point first deep-clones the whole system-settings snapshot via
// GetSystemSettings to probe auth-bypass mode. A scoped admin listing users
// therefore paid that per binding per user — and paid it twice, once to decide
// whether the user is visible at all and again to filter the bindings on the
// way out. Caching turns the fan-out into one settings read plus one store
// resolution per distinct scope.
type userVisibilityResolver struct {
	server  *Server
	request *http.Request

	bypassKnown bool
	bypass      bool

	lifecycleKnown bool
	lifecycle      bool

	unrestrictedKnown bool
	unrestricted      bool

	bindingDecisions map[userBindingScopeKey]bool
	directoryKnown   bool
	directory        storage.EntraDirectory
	directoryErr     error
	directoryTime    time.Time
	directoryByUser  map[string][]*storage.UserRoleBinding
	// A non-nil map means the current page includes grants and project scopes
	// read together. Use those values without opening another store query.
	projectScopes map[string]storage.EntraUserProjectScope
}

func (s *Server) newUserVisibilityResolver(r *http.Request) *userVisibilityResolver {
	return &userVisibilityResolver{server: s, request: r}
}

func (v *userVisibilityResolver) authBypass() bool {
	if !v.bypassKnown {
		v.bypass = isAuthBypassMode(v.server.authSettingsForRequest().Mode)
		v.bypassKnown = true
	}
	return v.bypass
}

func (v *userVisibilityResolver) canManageBinding(binding *storage.UserRoleBinding) bool {
	if v.authBypass() {
		return true
	}
	if binding == nil {
		return false
	}
	key := userBindingScopeKey{role: binding.Role, scopeType: binding.ScopeType, scopeID: binding.ScopeID}
	if decision, cached := v.bindingDecisions[key]; cached {
		return decision
	}
	decision := canManageBindingWithProjectScopes(v.request, v.server.store, binding, v.projectScopes)
	if v.bindingDecisions == nil {
		v.bindingDecisions = make(map[userBindingScopeKey]bool)
	}
	v.bindingDecisions[key] = decision
	return decision
}

func (v *userVisibilityResolver) canManageUserLifecycle() bool {
	if !v.lifecycleKnown {
		v.lifecycle = v.authBypass() || currentUserCanManageUserLifecycle(v.request)
		v.lifecycleKnown = true
	}
	return v.lifecycle
}

func (v *userVisibilityResolver) unrestrictedVisibility() bool {
	if !v.unrestrictedKnown {
		v.unrestricted = v.resolveUnrestrictedVisibility()
		v.unrestrictedKnown = true
	}
	return v.unrestricted
}

func (v *userVisibilityResolver) resolveUnrestrictedVisibility() bool {
	if v.authBypass() {
		return true
	}
	user, ok := AuthenticatedUserFromContext(v.request.Context())
	if !ok || user == nil {
		return false
	}
	return user.hasGlobalRole(RoleSystemAdmin, RoleProjectAdmin)
}

func (v *userVisibilityResolver) userVisible(user *storage.User) bool {
	if user == nil {
		return false
	}
	if v.unrestrictedVisibility() {
		return true
	}
	for _, binding := range append(slices.Clone(user.Bindings), v.directoryBindings(user)...) {
		if v.canManageBinding(binding) {
			return true
		}
	}
	return false
}

func (v *userVisibilityResolver) visibleUser(user *storage.User) *storage.User {
	if user == nil {
		return nil
	}
	clone := *user
	clone.DirectoryBindings = v.visibleBindings(v.directoryBindings(user))
	if v.canManageUserLifecycle() {
		clone.Bindings = append([]*storage.UserRoleBinding(nil), user.Bindings...)
		return &clone
	}
	clone.Bindings = v.visibleBindings(user.Bindings)
	return &clone
}

func (v *userVisibilityResolver) directoryBindings(user *storage.User) []*storage.UserRoleBinding {
	if user.IdentityProvider != authProviderEntra {
		return nil
	}
	if v.projectScopes != nil {
		return user.DirectoryBindings
	}
	if bindings, found := v.directoryByUser[user.ID]; found {
		return bindings
	}
	directory, err := v.activeDirectory()
	store, ok := v.server.store.(interface {
		EntraUserBindings(context.Context, storage.EntraDirectory, string, time.Time) ([]*storage.UserRoleBinding, error)
	})
	if err != nil || !ok || !entraUserMatchesDirectory(user, directory) {
		return nil
	}
	grants, err := store.EntraUserBindings(v.request.Context(), directory, user.ID, v.directoryTime)
	if err != nil {
		return nil
	}
	if v.directoryByUser == nil {
		v.directoryByUser = make(map[string][]*storage.UserRoleBinding)
	}
	v.directoryByUser[user.ID] = nil
	for _, grant := range grants {
		if grant.MappingID != "" {
			v.directoryByUser[user.ID] = append(v.directoryByUser[user.ID], grant)
		}
	}
	return v.directoryByUser[user.ID]
}

func (v *userVisibilityResolver) activeDirectory() (storage.EntraDirectory, error) {
	if !v.directoryKnown {
		v.directoryKnown = true
		settings, generation, err := v.server.authAuthorityForAdmittedRequest(v.request)
		v.directoryErr = err
		if err == nil && isEntraAuth(settings) {
			v.directory = entraDirectory(settings, generation)
			v.directoryTime = time.Now().UTC()
		}
	}
	return v.directory, v.directoryErr
}

func entraUserMatchesDirectory(user *storage.User, directory storage.EntraDirectory) bool {
	return user != nil && directory.Generation != 0 && user.IdentityProvider == authProviderEntra &&
		user.EntraTenantID == directory.TenantID && user.EntraCloud == directory.Cloud
}

func (v *userVisibilityResolver) loadDirectoryBindings(users []*storage.User, directory storage.EntraDirectory) error {
	if directory.Generation == 0 {
		return nil
	}
	v.directoryByUser = nil
	var ids []string
	for _, user := range users {
		if entraUserMatchesDirectory(user, directory) {
			ids = append(ids, user.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	store, ok := v.server.store.(interface {
		EntraDirectoryBindingsForUsers(context.Context, storage.EntraDirectory, []string, time.Time) (map[string][]*storage.UserRoleBinding, error)
	})
	if !ok {
		return errors.New("Entra directory storage is unavailable")
	}
	ctx, cancel := context.WithTimeout(v.request.Context(), defaultCacheWriteTimeout)
	defer cancel()
	bindings, err := store.EntraDirectoryBindingsForUsers(ctx, directory, ids, v.directoryTime)
	if err != nil {
		return errors.New("Entra directory grants are unavailable")
	}
	v.directoryByUser = bindings
	return nil
}

func (v *userVisibilityResolver) visibleBindings(bindings []*storage.UserRoleBinding) []*storage.UserRoleBinding {
	visible := make([]*storage.UserRoleBinding, 0, len(bindings))
	for _, binding := range bindings {
		if v.canManageBinding(binding) {
			visible = append(visible, binding)
		}
	}
	return visible
}

func (s *Server) visibleUsersForRequest(r *http.Request, users []*storage.User) []*storage.User {
	return s.newUserVisibilityResolver(r).visibleUsers(users)
}

func (v *userVisibilityResolver) visibleUsers(users []*storage.User) []*storage.User {
	out := make([]*storage.User, 0, len(users))
	for _, user := range users {
		out = append(out, v.visibleUser(user))
	}
	return out
}

func (s *Server) listVisibleUsersForRequest(r *http.Request, filter storage.UserFilter) ([]*storage.User, int, error) {
	resolver := s.newUserVisibilityResolver(r)
	directory, err := resolver.activeDirectory()
	if err != nil {
		if errors.Is(err, storage.ErrEntraGenerationChanged) {
			return nil, 0, err
		}
		return nil, 0, errors.New("Entra directory is unavailable")
	}
	filterVisibleGrants := directory.Generation != 0 && (filter.Query != "" || filter.Role != "" || filter.DomainID != "" || filter.ProjectID != "")
	if resolver.unrestrictedVisibility() && !filterVisibleGrants {
		users, err := s.store.ListUsers(filter)
		if err != nil {
			return nil, 0, err
		}
		if err := resolver.loadDirectoryBindings(users, directory); err != nil {
			return nil, 0, err
		}
		total, err := s.store.CountUsers(filter)
		if err != nil {
			total = len(users)
		}
		return resolver.visibleUsers(users), total, nil
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	pageFilter := filter
	pageFilter.Limit = 200
	pageFilter.Offset = 0
	var matchesVisibleGrants func(*storage.User) bool
	if filterVisibleGrants {
		matchesVisibleGrants, err = entraVisibleUserSearch(filter, func(projectID string) string {
			return resolver.projectScopes[projectID].DomainID
		})
		if err != nil {
			return nil, 0, err
		}
	}

	total := 0
	visible := make([]*storage.User, 0, min(limit, pageFilter.Limit))
	processPage := func(page []*storage.User) {
		for _, user := range page {
			if !resolver.userVisible(user) {
				continue
			}
			var projected *storage.User
			if matchesVisibleGrants != nil {
				projected = resolver.visibleUser(user)
				if !matchesVisibleGrants(projected) {
					continue
				}
			}
			total++
			if total <= offset || len(visible) >= limit {
				continue
			}
			if projected == nil {
				projected = resolver.visibleUser(user)
			}
			visible = append(visible, projected)
		}
	}
	if directory.Generation != 0 {
		store, ok := s.store.(interface {
			VisitEntraUserPages(context.Context, storage.EntraDirectory, time.Time, *bool, func(storage.EntraUserPage) error) error
		})
		if !ok {
			return nil, 0, errors.New("Entra directory storage is unavailable")
		}
		// A stable snapshot keeps logins and directory grant changes from moving
		// matches across internal pages while calculating the visible total.
		ctx, cancel := context.WithTimeout(r.Context(), apiServerWriteTimeout)
		defer cancel()
		if err := store.VisitEntraUserPages(ctx, directory, resolver.directoryTime, filter.Active, func(page storage.EntraUserPage) error {
			resolver.projectScopes = page.ProjectScopes
			processPage(page.Users)
			return ctx.Err()
		}); err != nil {
			return nil, 0, err
		}
		return visible, total, nil
	}
	for {
		if err := r.Context().Err(); err != nil {
			return nil, 0, err
		}
		page, err := s.store.ListUsers(pageFilter)
		if err != nil {
			return nil, 0, err
		}
		processPage(page)
		if len(page) < pageFilter.Limit {
			break
		}
		pageFilter.Offset += len(page)
	}
	return visible, total, nil
}

func entraVisibleUserSearch(filter storage.UserFilter, projectDomain func(string) string) (func(*storage.User) bool, error) {
	var query *regexp.Regexp
	if filter.Query != "" {
		// Match the SQL LIKE substring search, including its two wildcards.
		pattern := strings.NewReplacer("%", ".*", "_", ".").Replace(regexp.QuoteMeta(strings.ToLower(filter.Query)))
		var err error
		query, err = regexp.Compile("(?s)" + pattern)
		if err != nil {
			return nil, errors.New("invalid user search query")
		}
	}
	matchesQuery := func(value string) bool { return query == nil || query.MatchString(strings.ToLower(value)) }
	return func(user *storage.User) bool {
		textMatch := matchesQuery(user.Subject) || matchesQuery(user.Email) || matchesQuery(user.DisplayName)
		roleMatch, projectMatch, domainMatch := filter.Role == "", filter.ProjectID == "", filter.DomainID == ""
		for _, bindings := range [2][]*storage.UserRoleBinding{user.Bindings, user.DirectoryBindings} {
			for _, binding := range bindings {
				scopeType := strings.ToLower(strings.TrimSpace(binding.ScopeType))
				textMatch = textMatch || matchesQuery(binding.Role) || matchesQuery(binding.ScopeType) || matchesQuery(binding.ScopeID)
				roleMatch = roleMatch || strings.ToLower(strings.TrimSpace(binding.Role)) == filter.Role
				projectMatch = projectMatch || scopeType == "project" && binding.ScopeID == filter.ProjectID
				domainMatch = domainMatch || scopeType == "domain" && binding.ScopeID == filter.DomainID || scopeType == "project" && projectDomain(binding.ScopeID) == filter.DomainID
			}
		}
		return textMatch && roleMatch && projectMatch && domainMatch
	}, nil
}

func (s *Server) requestHasUnrestrictedUserVisibility(r *http.Request) bool {
	return s.newUserVisibilityResolver(r).unrestrictedVisibility()
}

func (s *Server) visibleUserBindingsForRequest(r *http.Request, bindings []*storage.UserRoleBinding) []*storage.UserRoleBinding {
	return s.newUserVisibilityResolver(r).visibleBindings(bindings)
}

func projectIDForBinding(binding *storage.UserRoleBinding) string {
	if binding != nil && binding.ScopeType == "project" {
		return binding.ScopeID
	}
	return ""
}

func (s *Server) handleGetUserActivity(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	if !s.currentRequestCanViewUserActivity(r) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	filter, ok := parseAuditEventFilter(w, r, 50)
	if !ok {
		return
	}
	scope, all := s.administeredProjectScope(r)
	if !all && !applyActivityScope(w, &filter, scope) {
		return
	}
	if filter.Limit > 1000 {
		filter.Limit = 1000
	}
	if !validateAccessActivityDates(w, r, filter) {
		return
	}
	tests, err := s.accessUsageTests(filter, scope, all)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "unable to load usage scope")
		return
	}
	usage := usageAccountingFromTests(filter.ProjectID, tests)
	response := AuthUserActivityResponse{Usage: usage, Limit: filter.Limit, Offset: filter.Offset, Events: []*storage.AuditEvent{}}
	if r.URL.Query().Get("report") == "usage" {
		start := min(filter.Offset, len(tests))
		end := start + min(filter.Limit, len(tests)-start)
		for i := start; i < end; i++ {
			test := tests[i]
			response.UsageRuns = append(response.UsageRuns, AccessUsageRun{ID: test.ID, Name: test.Name, ProjectID: normalizeProjectID(test.ProjectID), Actor: usageActorKey(test), CreatedAt: test.CreatedAt, Status: test.Status})
		}
		response.Count = len(response.UsageRuns)
		response.HasMore = end < len(tests)
	} else {
		// A lookahead row avoids mistaking a full final page for more history.
		query := filter
		query.Limit++
		events, err := s.store.ListAuditEvents(query)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		response.HasMore = len(events) > filter.Limit
		if response.HasMore {
			events = events[:filter.Limit]
		}
		response.Events, response.Count = events, len(events)
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleExportUserActivity(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	if !s.currentRequestCanViewUserActivity(r) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	filter, ok := parseAuditEventFilter(w, r, 1000)
	if !ok {
		return
	}
	if scope, all := s.administeredProjectScope(r); !all && !applyActivityScope(w, &filter, scope) {
		return
	}
	if !validateAccessActivityDates(w, r, filter) {
		return
	}
	if r.URL.Query().Get("all") == "true" {
		s.exportAllAccessEvents(w, r, filter)
		return
	}
	events, err := s.store.ListAuditEvents(filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="apexload-user-activity.csv"`)
	writer := csv.NewWriter(w)
	if err := writer.Write([]string{"id", "created_at", "action", "status", "actor_type", "actor_subject", "actor_display_name", "domain_id", "project_id", "resource_type", "resource_id"}); err != nil {
		return
	}
	for _, event := range events {
		if err := writer.Write(spreadsheetSafeCSVRow([]string{event.ID, event.CreatedAt.UTC().Format(time.RFC3339), event.Action, event.Status, event.ActorType, event.ActorSubject, event.ActorDisplayName, event.DomainID, event.ProjectID, event.ResourceType, event.ResourceID})); err != nil {
			return
		}
	}
	writer.Flush()
	if writer.Error() != nil {
		return
	}
}

func (s *Server) handleListServiceAccounts(w http.ResponseWriter, _ *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	accounts, err := s.store.ListServiceAccounts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, AuthServiceAccountListResponse{ServiceAccounts: accounts, Count: len(accounts)})
}

// errServiceAccountOutlivesCaller is returned when an expiring service-account
// caller tries to create, rotate or edit a service account that would remain
// valid after the caller's own key expires.
const errServiceAccountOutlivesCaller = "a service account with an expiry cannot create, rotate or edit a service account that outlives it"

// serviceAccountCallerExpiry returns the expiry of the calling service account,
// or nil when the caller is a human or a non-expiring service account. A
// time-limited key (notably the one-hour offline-recovery key) must not be able
// to mint or revive a longer-lived credential, or its time limit is moot.
func (s *Server) serviceAccountCallerExpiry(r *http.Request) (*time.Time, error) {
	caller, ok := AuthenticatedServiceAccountFromContext(r.Context())
	if !ok || caller == nil || strings.TrimSpace(caller.ID) == "" {
		return nil, nil
	}
	account, err := s.store.GetServiceAccount(caller.ID)
	if err != nil {
		return nil, err
	}
	return account.ExpiresAt, nil
}

// serviceAccountOutlivesCaller reports whether a target account would stay
// valid after the caller's expiry (a nil target expiry never expires).
func serviceAccountOutlivesCaller(target *time.Time, ceiling *time.Time) bool {
	return ceiling != nil && (target == nil || target.After(*ceiling))
}

// serviceAccountUpdateIsPureDeactivation reports whether an update only sets
// active=false.
func serviceAccountUpdateIsPureDeactivation(req AuthServiceAccountUpdateRequest) bool {
	return req.Active != nil && !*req.Active &&
		req.Name == nil && req.Description == nil && req.OwnerID == nil && req.ContactEmail == nil &&
		req.GlobalRoles == nil && req.ProjectRoles == nil && req.DomainRoles == nil && req.RepositoryRoles == nil &&
		req.Scopes == nil && req.ExpiresAt == nil && req.RotationIntervalDays == nil
}

// rejectServiceAccountOutlivingCaller writes a 403 and returns true when the
// caller is an expiring service account and target would outlive it.
func (s *Server) rejectServiceAccountOutlivingCaller(w http.ResponseWriter, r *http.Request, target *time.Time) bool {
	ceiling, err := s.serviceAccountCallerExpiry(r)
	if err != nil {
		writeError(w, http.StatusForbidden, "could not verify the calling service account")
		return true
	}
	if serviceAccountOutlivesCaller(target, ceiling) {
		writeError(w, http.StatusForbidden, errServiceAccountOutlivesCaller)
		return true
	}
	return false
}

func (s *Server) handleCreateServiceAccount(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	var req AuthServiceAccountRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	account, apiKey, err := buildServiceAccount(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.rejectServiceAccountOutlivingCaller(w, r, account.ExpiresAt) {
		return
	}
	if err := s.store.SaveServiceAccount(account); err != nil {
		if errors.Is(err, storage.ErrRoleScopeNotFound) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordAuditEvent(r, "auth.service_account.create", "success", "service_account", account.ID, "", map[string]any{"name": account.Name})
	writeJSON(w, http.StatusCreated, AuthServiceAccountCreateResponse{ServiceAccount: account, APIKey: apiKey})
}

func (s *Server) handleUpdateServiceAccount(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "service account id is required")
		return
	}
	account, err := s.store.GetServiceAccount(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "service account not found")
		return
	}
	var req AuthServiceAccountUpdateRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	before := serviceAccountAuditSummary(account)
	expectedUpdatedAt := account.UpdatedAt
	if !applyServiceAccountUpdate(w, account, req) {
		return
	}
	// Checked on the resulting account, so an expiring caller can neither extend
	// an account past its own expiry nor re-permission or re-enable a
	// longer-lived one. A pure deactivation grants nothing, so it is exempt: the
	// recovery key can still disable a compromised key. Any other field in the
	// same request (roles, scopes, expiry…) keeps the check, so permissions
	// cannot be staged on a disabled account for a later re-enable.
	if !serviceAccountUpdateIsPureDeactivation(req) && s.rejectServiceAccountOutlivingCaller(w, r, account.ExpiresAt) {
		return
	}
	account.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
	if account.RotationIntervalDays > 0 {
		anchor := account.CreatedAt
		if account.KeyRotatedAt != nil {
			anchor = *account.KeyRotatedAt
		}
		due := anchor.AddDate(0, 0, account.RotationIntervalDays)
		account.RotationDueAt = &due
	} else {
		account.RotationDueAt = nil
	}
	updated, err := s.store.UpdateServiceAccountMetadata(account, expectedUpdatedAt)
	if err != nil {
		if errors.Is(err, storage.ErrRoleScopeNotFound) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !updated {
		writeError(w, http.StatusConflict, "service account changed or was deleted; reload and retry")
		return
	}
	s.recordAuditEvent(r, "auth.service_account.update", "success", "service_account", account.ID, "", map[string]any{"before": before, "after": serviceAccountAuditSummary(account)})
	writeJSON(w, http.StatusOK, account)
}

// applyServiceAccountUpdate mutates account with the provided (non-nil) fields,
// re-running the shared role/scope normalizers so the same validation as creation
// applies. It writes a 400 and returns false on invalid input; the key material is
// never touched (metadata/permission edits keep the existing API key).
func applyServiceAccountUpdate(w http.ResponseWriter, account *storage.ServiceAccount, req AuthServiceAccountUpdateRequest) bool {
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			writeError(w, http.StatusBadRequest, "service account name cannot be empty")
			return false
		}
		account.Name = name
	}
	if req.Description != nil {
		account.Description = strings.TrimSpace(*req.Description)
	}
	if req.OwnerID != nil {
		owner := strings.TrimSpace(*req.OwnerID)
		if err := validateServiceAccountMetadata(owner, ""); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return false
		}
		account.OwnerID = owner
	}
	if req.ContactEmail != nil {
		contact := strings.TrimSpace(*req.ContactEmail)
		if err := validateServiceAccountMetadata("", contact); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return false
		}
		account.ContactEmail = contact
	}
	if req.Active != nil {
		account.Active = *req.Active
	}
	if req.GlobalRoles != nil || req.ProjectRoles != nil || req.DomainRoles != nil || req.RepositoryRoles != nil {
		global := account.GlobalRoles
		if req.GlobalRoles != nil {
			global = *req.GlobalRoles
		}
		project := account.ProjectRoles
		if req.ProjectRoles != nil {
			project = *req.ProjectRoles
		}
		domain := account.DomainRoles
		if req.DomainRoles != nil {
			domain = *req.DomainRoles
		}
		repository := account.RepositoryRoles
		if req.RepositoryRoles != nil {
			repository = *req.RepositoryRoles
		}
		normalizedGlobal, normalizedProject, normalizedDomain, normalizedRepository, err := normalizeServiceAccountRoles(global, project, domain, repository)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return false
		}
		account.GlobalRoles, account.ProjectRoles, account.DomainRoles, account.RepositoryRoles = normalizedGlobal, normalizedProject, normalizedDomain, normalizedRepository
	}
	if req.Scopes != nil {
		scopes, err := normalizeServiceAccountScopes(*req.Scopes)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return false
		}
		account.Scopes = scopes
	}
	if req.ExpiresAt != nil {
		raw := strings.TrimSpace(*req.ExpiresAt)
		if raw == "" {
			account.ExpiresAt = nil
		} else {
			parsed, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				writeError(w, http.StatusBadRequest, "service account expires_at must be an RFC3339 timestamp")
				return false
			}
			parsed = parsed.UTC()
			if !parsed.After(time.Now().UTC()) {
				writeError(w, http.StatusBadRequest, "service account expires_at must be in the future")
				return false
			}
			account.ExpiresAt = &parsed
		}
	}
	if req.RotationIntervalDays != nil {
		if *req.RotationIntervalDays < 0 {
			writeError(w, http.StatusBadRequest, "service account rotation_interval_days must be zero or greater")
			return false
		}
		account.RotationIntervalDays = *req.RotationIntervalDays
	}
	if err := validateCIRunnerServiceAccount(account); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

// validateCIRunnerServiceAccount makes the GHES API-key fallback a narrowly
// scoped credential rather than another general automation key. The role is
// project-only, is bound to one project, expires, and carries exactly the two
// scopes exposed by the CI API.
func validateCIRunnerServiceAccount(account *storage.ServiceAccount) error {
	if account == nil {
		return nil
	}
	ciProjects := make([]string, 0, 1)
	for projectID, roles := range account.ProjectRoles {
		for _, role := range roles {
			if role == RoleCIRunner {
				ciProjects = append(ciProjects, projectID)
				break
			}
		}
	}
	if len(ciProjects) == 0 {
		return nil
	}
	if len(ciProjects) != 1 || len(account.ProjectRoles) != 1 || len(account.ProjectRoles[ciProjects[0]]) != 1 {
		return fmt.Errorf("ci_runner service accounts must be bound only to one project with no additional project roles")
	}
	if len(account.GlobalRoles) != 0 || len(account.DomainRoles) != 0 || len(account.RepositoryRoles) != 0 {
		return fmt.Errorf("ci_runner service accounts cannot have global, domain, or application repository roles")
	}
	if account.ExpiresAt == nil || !account.ExpiresAt.After(time.Now().UTC()) {
		return fmt.Errorf("ci_runner service accounts require a future expires_at")
	}
	if len(account.Scopes) != 2 || !stringSetContains(account.Scopes, "tests:run", false) || !stringSetContains(account.Scopes, "results:read", false) {
		return fmt.Errorf("ci_runner service accounts require exactly tests:run and results:read scopes")
	}
	return nil
}

func serviceAccountAuditSummary(account *storage.ServiceAccount) map[string]any {
	if account == nil {
		return nil
	}
	summary := map[string]any{
		"name":         account.Name,
		"active":       account.Active,
		"global_roles": account.GlobalRoles,
		"scopes":       account.Scopes,
	}
	if account.OwnerID != "" {
		summary["owner_id"] = account.OwnerID
	}
	if account.ContactEmail != "" {
		summary["contact_email"] = account.ContactEmail
	}
	if account.ExpiresAt != nil {
		summary["expires_at"] = account.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return summary
}

func (s *Server) handleRotateServiceAccount(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "service account id is required")
		return
	}
	account, err := s.store.GetServiceAccount(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "service account not found")
		return
	}
	// Rotating returns the new key, so an expiring caller must not obtain the
	// key of an account that outlives it.
	if s.rejectServiceAccountOutlivingCaller(w, r, account.ExpiresAt) {
		return
	}
	apiKey, err := generateAPIKey()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Stored at microseconds; the dashboard compares the returned account with
	// the listed one.
	updatedAt := time.Now().UTC().Truncate(time.Microsecond)
	hashedKey := hashAPIKey(apiKey)
	rotator, ok := s.store.(interface {
		RotateServiceAccountKeyIfUnchanged(id, keyHash string, expectedUpdatedAt, updatedAt time.Time) (bool, error)
	})
	if !ok {
		writeError(w, http.StatusNotImplemented, "optimistic service account key rotation is not supported by this storage backend")
		return
	}
	rotated, err := rotator.RotateServiceAccountKeyIfUnchanged(account.ID, hashedKey, account.UpdatedAt, updatedAt)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !rotated {
		writeError(w, http.StatusConflict, "service account changed or was deleted; reload and retry rotation")
		return
	}
	account.KeyHash = hashedKey
	account.UpdatedAt = updatedAt
	account.KeyRotatedAt = &updatedAt
	if account.RotationIntervalDays > 0 {
		due := updatedAt.AddDate(0, 0, account.RotationIntervalDays)
		account.RotationDueAt = &due
	}
	s.recordAuditEvent(r, "auth.service_account.rotate", "success", "service_account", account.ID, "", map[string]any{"name": account.Name})
	writeJSON(w, http.StatusOK, AuthServiceAccountCreateResponse{ServiceAccount: account, APIKey: apiKey})
}

func (s *Server) handleDeleteServiceAccount(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	id := r.PathValue("id")
	if strings.TrimSpace(id) == "" {
		writeError(w, http.StatusBadRequest, "service account id is required")
		return
	}
	if err := s.store.DeleteServiceAccount(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordAuditEvent(r, "auth.service_account.delete", "success", "service_account", id, "", nil)
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
}

func (s *Server) handleListAuditEvents(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	filter, ok := parseAuditEventFilter(w, r, 50)
	if !ok {
		return
	}
	events, err := s.store.ListAuditEvents(filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, AuthAuditEventListResponse{Events: events, Count: len(events), Limit: filter.Limit, Offset: filter.Offset})
}

func (s *Server) handleExportAuditEvents(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	filter, ok := parseAuditEventFilter(w, r, 1000)
	if !ok {
		return
	}
	events, err := s.store.ListAuditEvents(filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="apexload-audit-events.csv"`)
	writer := csv.NewWriter(w)
	if err := writer.Write([]string{"id", "created_at", "action", "status", "actor_type", "actor_subject", "actor_display_name", "domain_id", "project_id", "resource_type", "resource_id", "details_json"}); err != nil {
		return
	}
	for _, event := range events {
		details := ""
		if len(event.Details) > 0 {
			if encoded, err := json.Marshal(event.Details); err == nil {
				details = string(encoded)
			}
		}
		record := []string{
			event.ID,
			event.CreatedAt.UTC().Format(time.RFC3339),
			event.Action,
			event.Status,
			event.ActorType,
			event.ActorSubject,
			event.ActorDisplayName,
			event.DomainID,
			event.ProjectID,
			event.ResourceType,
			event.ResourceID,
			details,
		}
		if err := writer.Write(spreadsheetSafeCSVRow(record)); err != nil {
			return
		}
	}
	writer.Flush()
}

// spreadsheetSafeCSVRow prevents values controlled by identities, resource
// names, or audit metadata from becoming formulas when an administrator opens
// an export in spreadsheet software. The leading apostrophe is the conventional
// spreadsheet escape and leaves the original value visible.
func spreadsheetSafeCSVRow(row []string) []string {
	safe := make([]string, len(row))
	for index, value := range row {
		safe[index] = spreadsheetSafeCSVCell(value)
	}
	return safe
}

func spreadsheetSafeCSVCell(value string) string {
	trimmed := strings.TrimLeftFunc(value, func(char rune) bool {
		return unicode.IsSpace(char) || char == '\ufeff'
	})
	if trimmed == "" {
		return value
	}
	switch trimmed[0] {
	case '=', '+', '-', '@':
		return "'" + value
	default:
		return value
	}
}

func parseAuditEventFilter(w http.ResponseWriter, r *http.Request, defaultLimit int) (storage.AuditEventFilter, bool) {
	category := r.URL.Query().Get("category")
	if category != "" && category != "fleet" {
		writeError(w, http.StatusBadRequest, "invalid audit category")
		return storage.AuditEventFilter{}, false
	}
	limit := defaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if _, err := fmt.Sscanf(raw, "%d", &limit); err != nil || limit <= 0 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return storage.AuditEventFilter{}, false
		}
	}
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		if _, err := fmt.Sscanf(raw, "%d", &offset); err != nil || offset < 0 {
			writeError(w, http.StatusBadRequest, "offset must be a non-negative integer")
			return storage.AuditEventFilter{}, false
		}
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectID != "" {
		projectID = normalizeProjectID(projectID)
	}
	domainID := strings.TrimSpace(r.URL.Query().Get("domain_id"))
	if domainID != "" {
		domainID = normalizeDomainID(domainID)
	}
	return storage.AuditEventFilter{
		Limit:         limit,
		FleetOnly:     category == "fleet",
		Offset:        offset,
		Action:        strings.TrimSpace(r.URL.Query().Get("action")),
		ActorType:     strings.TrimSpace(r.URL.Query().Get("actor_type")),
		ActorSubject:  strings.TrimSpace(r.URL.Query().Get("actor_subject")),
		ProjectID:     projectID,
		DomainID:      domainID,
		ResourceType:  strings.TrimSpace(r.URL.Query().Get("resource_type")),
		ResourceID:    strings.TrimSpace(r.URL.Query().Get("resource_id")),
		Status:        strings.TrimSpace(r.URL.Query().Get("status")),
		CreatedAfter:  parseOptionalQueryTime(r.URL.Query().Get("created_after")),
		CreatedBefore: parseOptionalQueryTime(r.URL.Query().Get("created_before")),
		// after is a keyset cursor, the id of the last event of the previous
		// page; offset, if also given, counts from it.
		AfterID: strings.TrimSpace(r.URL.Query().Get("after")),
	}, true
}

func parseOptionalQueryTime(value string) *time.Time {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		return nil
	}
	return &parsed
}

// maxServiceAccountMetadataLen bounds the free-form owner/contact fields so a caller
// cannot bloat storage or audit logs with an oversized value.
const maxServiceAccountMetadataLen = 256

func validateServiceAccountMetadata(ownerID, contactEmail string) error {
	if len(ownerID) > maxServiceAccountMetadataLen {
		return fmt.Errorf("service account owner_id must be at most %d characters", maxServiceAccountMetadataLen)
	}
	if len(contactEmail) > maxServiceAccountMetadataLen {
		return fmt.Errorf("service account contact_email must be at most %d characters", maxServiceAccountMetadataLen)
	}
	return nil
}

func buildServiceAccount(req AuthServiceAccountRequest) (*storage.ServiceAccount, string, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, "", fmt.Errorf("service account name is required")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	contactEmail := strings.TrimSpace(req.ContactEmail)
	if err := validateServiceAccountMetadata(ownerID, contactEmail); err != nil {
		return nil, "", err
	}
	globalRoles, projectRoles, domainRoles, repositoryRoles, err := normalizeServiceAccountRoles(req.GlobalRoles, req.ProjectRoles, req.DomainRoles, req.RepositoryRoles)
	if err != nil {
		return nil, "", err
	}
	scopes, err := normalizeServiceAccountScopes(req.Scopes)
	if err != nil {
		return nil, "", err
	}
	var expiresAt *time.Time
	if raw := strings.TrimSpace(req.ExpiresAt); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return nil, "", fmt.Errorf("service account expires_at must be an RFC3339 timestamp")
		}
		parsed = parsed.UTC()
		if !parsed.After(time.Now().UTC()) {
			return nil, "", fmt.Errorf("service account expires_at must be in the future")
		}
		expiresAt = &parsed
	}
	rotationIntervalDays := req.RotationIntervalDays
	if rotationIntervalDays < 0 {
		return nil, "", fmt.Errorf("service account rotation_interval_days must be zero or greater")
	}
	if rotationIntervalDays == 0 {
		rotationIntervalDays = 90
	}
	apiKey, err := generateAPIKey()
	if err != nil {
		return nil, "", err
	}
	// Stored at microseconds; the dashboard compares the returned account with
	// the listed one.
	now := time.Now().UTC().Truncate(time.Microsecond)
	account := &storage.ServiceAccount{
		ID:                   uuid.New().String(),
		Name:                 name,
		Description:          strings.TrimSpace(req.Description),
		OwnerID:              ownerID,
		ContactEmail:         contactEmail,
		KeyHash:              hashAPIKey(apiKey),
		Active:               true,
		GlobalRoles:          globalRoles,
		ProjectRoles:         projectRoles,
		DomainRoles:          domainRoles,
		RepositoryRoles:      repositoryRoles,
		Scopes:               scopes,
		CreatedAt:            now,
		UpdatedAt:            now,
		ExpiresAt:            expiresAt,
		KeyRotatedAt:         &now,
		RotationIntervalDays: rotationIntervalDays,
	}
	if err := validateCIRunnerServiceAccount(account); err != nil {
		return nil, "", err
	}
	due := now.AddDate(0, 0, rotationIntervalDays)
	account.RotationDueAt = &due
	return account, apiKey, nil
}

func normalizeServiceAccountScopes(scopes []string) ([]string, error) {
	allowed := map[string]struct{}{
		"*":                                {},
		"automation:*":                     {},
		"read":                             {},
		"write":                            {},
		"tests:run":                        {},
		"scripts:write":                    {},
		"results:read":                     {},
		"results:write":                    {},
		"system:read":                      {},
		"settings:manage":                  {},
		"deployments:manage":               {},
		deploymentActiveTestsOverrideScope: {},
		"service_accounts:manage":          {},
		"audit:read":                       {},
	}
	if len(scopes) == 0 {
		return nil, fmt.Errorf("at least one service account scope is required")
	}
	set := make(map[string]struct{})
	out := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		for _, token := range strings.FieldsFunc(scope, func(r rune) bool {
			return r == ',' || r == '|' || r == ' ' || r == '\t' || r == '\n'
		}) {
			normalized := strings.ToLower(strings.TrimSpace(token))
			if normalized == "" {
				continue
			}
			if _, ok := allowed[normalized]; !ok {
				return nil, fmt.Errorf("unsupported service account scope %q", normalized)
			}
			if _, exists := set[normalized]; !exists {
				set[normalized] = struct{}{}
				out = append(out, normalized)
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("at least one service account scope is required")
	}
	return out, nil
}

func normalizeServiceAccountRoles(globalRoles []string, projectRoles map[string][]string, domainRoles map[string][]string, repositoryRoles map[string][]string) ([]string, map[string][]string, map[string][]string, map[string][]string, error) {
	allowed := map[string]struct{}{
		RoleSystemAdmin:  {},
		RoleProjectAdmin: {},
		RoleEditor:       {},
		RoleViewer:       {},
		RoleCIRunner:     {},
	}
	normalizeRoles := func(roles []string) ([]string, error) {
		set := make(map[string]struct{})
		for _, role := range roles {
			normalized := strings.ToLower(strings.TrimSpace(role))
			if normalized == "" {
				continue
			}
			if _, ok := allowed[normalized]; !ok {
				return nil, fmt.Errorf("unsupported role %q", normalized)
			}
			set[normalized] = struct{}{}
		}
		out := make([]string, 0, len(set))
		for role := range set {
			out = append(out, role)
		}
		sort.Strings(out)
		return out, nil
	}
	normalizedGlobal, err := normalizeRoles(globalRoles)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	normalizeScopedRoles := func(input map[string][]string, normalizeScope func(string) string) (map[string][]string, error) {
		normalized := make(map[string][]string)
		for scopeID, roles := range input {
			normalizedScopeID := normalizeScope(scopeID)
			if normalizedScopeID == "" {
				continue
			}
			normalizedRoleList, err := normalizeRoles(roles)
			if err != nil {
				return nil, err
			}
			if len(normalizedRoleList) > 0 {
				normalized[normalizedScopeID] = normalizedRoleList
			}
		}
		return normalized, nil
	}
	normalizedProjects, err := normalizeScopedRoles(projectRoles, normalizeProjectID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	normalizedDomains, err := normalizeScopedRoles(domainRoles, normalizeDomainID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	normalizedRepositories, err := normalizeScopedRoles(repositoryRoles, strings.TrimSpace)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return normalizedGlobal, normalizedProjects, normalizedDomains, normalizedRepositories, nil
}

func generateAPIKey() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("failed to generate api key: %w", err)
	}
	return "srk_" + hex.EncodeToString(buf), nil
}

func buildDevModeEffectiveAccess(resources []AuthAccessResource) []AuthEffectiveAccessResource {
	out := make([]AuthEffectiveAccessResource, 0, len(resources))
	for _, resource := range resources {
		entry := AuthEffectiveAccessResource{
			ID:          resource.ID,
			Name:        resource.Name,
			Description: resource.Description,
			Operations:  make([]AuthEffectiveAccessOperation, 0, len(resource.Operations)),
		}
		for _, operation := range resource.Operations {
			entry.Operations = append(entry.Operations, AuthEffectiveAccessOperation{
				ID:          operation.ID,
				Label:       operation.Label,
				Allowed:     true,
				GrantSource: "dev_mode",
			})
		}
		out = append(out, entry)
	}
	return out
}

func buildDeniedEffectiveAccess(resources []AuthAccessResource) []AuthEffectiveAccessResource {
	out := make([]AuthEffectiveAccessResource, 0, len(resources))
	for _, resource := range resources {
		entry := AuthEffectiveAccessResource{
			ID:          resource.ID,
			Name:        resource.Name,
			Description: resource.Description,
			Operations:  make([]AuthEffectiveAccessOperation, 0, len(resource.Operations)),
		}
		for _, operation := range resource.Operations {
			entry.Operations = append(entry.Operations, AuthEffectiveAccessOperation{
				ID:      operation.ID,
				Label:   operation.Label,
				Allowed: false,
			})
		}
		out = append(out, entry)
	}
	return out
}

func buildUserEffectiveAccess(store storage.Store, resources []AuthAccessResource, user *AuthenticatedUser, projectID string, domainID string, repositoryID string) []AuthEffectiveAccessResource {
	var projectDomain, projectRepository string
	if user.EntraIdentity && projectID != "" && store != nil {
		if project, err := store.GetProject(projectID); err == nil && project != nil {
			projectDomain = normalizeDomainID(project.DomainID)
			projectRepository = repositoryIDForProject(store, project)
		}
	}
	var containerScope, containerScopeID string
	if user.EntraIdentity {
		containerScope, containerScopeID = entraDomainContainerGrantSource(store, user, domainID)
	}
	out := make([]AuthEffectiveAccessResource, 0, len(resources))
	for _, resource := range resources {
		entry := AuthEffectiveAccessResource{
			ID:          resource.ID,
			Name:        resource.Name,
			Description: resource.Description,
			Operations:  make([]AuthEffectiveAccessOperation, 0, len(resource.Operations)),
		}
		for _, operation := range resource.Operations {
			allowed := false
			grantSource := ""
			entraContainerRead := user.EntraIdentity && (operation.ID == "view_domains" || operation.ID == "view_application_repository")
			scopedLocalViewer := user.LocalScopeBoundViewer && (operation.RequireUnrestrictedViewer || (projectID != "" && len(operation.ProjectRoles) > 0) ||
				(domainID != "" && len(operation.DomainRoles) > 0) ||
				(repositoryID != "" && len(operation.RepositoryRoles) > 0))
			if len(operation.GlobalRoles) > 0 && userHasEffectiveGlobalRole(user, operation.GlobalRoles, scopedLocalViewer) {
				allowed = true
				grantSource = "global"
			} else if entraContainerRead {
				allowed = containerScope != ""
				grantSource = containerScope
			} else if projectGrantSource, ok := userProjectRoleGrantSource(store, user, projectID, operation.ProjectRoles...); projectID != "" && len(operation.ProjectRoles) > 0 && ok {
				allowed = true
				grantSource = projectGrantSource
			} else if domainID != "" && len(operation.DomainRoles) > 0 && user.hasDomainRole(domainID, operation.DomainRoles...) {
				allowed = true
				grantSource = "domain"
			} else if repositoryID != "" && len(operation.RepositoryRoles) > 0 && user.hasRepositoryRole(repositoryID, operation.RepositoryRoles...) {
				allowed = true
				grantSource = "application_repository"
			}
			var details []string
			switch {
			case grantSource == "global":
				details = entraGrantSourceDetails(user, grantSource, "", operation.GlobalRoles)
			case entraContainerRead && allowed:
				details = entraGrantSourceDetails(user, grantSource, containerScopeID, []string{RoleViewer, RoleEditor, RoleProjectAdmin})
			case grantSource == "project":
				details = entraGrantSourceDetails(user, grantSource, projectID, operation.ProjectRoles)
			case grantSource == "domain":
				if projectDomain != "" && user.hasDomainRole(projectDomain, operation.ProjectRoles...) {
					details = entraGrantSourceDetails(user, grantSource, projectDomain, operation.ProjectRoles)
				} else {
					details = entraGrantSourceDetails(user, grantSource, domainID, operation.DomainRoles)
				}
			case grantSource == "application_repository":
				if projectRepository != "" && user.hasRepositoryRole(projectRepository, operation.ProjectRoles...) {
					details = entraGrantSourceDetails(user, grantSource, projectRepository, operation.ProjectRoles)
				} else {
					details = entraGrantSourceDetails(user, grantSource, repositoryID, operation.RepositoryRoles)
				}
			}
			entry.Operations = append(entry.Operations, AuthEffectiveAccessOperation{
				ID:                 operation.ID,
				Label:              operation.Label,
				Allowed:            allowed,
				GrantSource:        grantSource,
				GrantSourceDetails: details,
			})
		}
		out = append(out, entry)
	}
	return out
}

func entraGrantSourceDetails(user *AuthenticatedUser, scope, id string, roles []string) []string {
	var details []string
	for _, grant := range user.EntraGrants {
		if grant == nil || grant.ScopeType != scope || grant.ScopeID != id || !slices.Contains(roles, grant.Role) {
			continue
		}
		label := "Direct binding"
		if grant.MappingID != "" {
			kind := "security group"
			if grant.SourceType == "app_role" {
				kind = "app role"
			}
			label = "Entra " + kind + " " + firstNonEmpty(grant.SourceName, grant.ExternalID)
		}
		details = append(details, label)
	}
	slices.Sort(details)
	return slices.Compact(details)
}

// userHasEffectiveGlobalRole mirrors request authorization's treatment of the
// Local Test Login baseline viewer. Once effective access is being evaluated
// for a concrete scope, that viewer binding must not hide the domain,
// repository, or project binding that actually grants access. Stronger global
// roles and every established provider retain their existing behavior.
func userHasEffectiveGlobalRole(user *AuthenticatedUser, roles []string, scopedLocalViewer bool) bool {
	if user == nil {
		return false
	}
	for _, role := range roles {
		role = strings.ToLower(strings.TrimSpace(role))
		if scopedLocalViewer && role == RoleViewer {
			continue
		}
		if user.hasGlobalRole(role) {
			return true
		}
	}
	return false
}

func authUserSummary(user *AuthenticatedUser) *AuthUserSummary {
	if user == nil {
		return nil
	}

	projectRoles := make(map[string][]string, len(user.ProjectRoles))
	for projectID, roles := range user.ProjectRoles {
		projectRoles[projectID] = sortedRoles(roles)
	}
	domainRoles := make(map[string][]string, len(user.DomainRoles))
	for domainID, roles := range user.DomainRoles {
		domainRoles[domainID] = sortedRoles(roles)
	}
	repositoryRoles := make(map[string][]string, len(user.RepositoryRoles))
	for repositoryID, roles := range user.RepositoryRoles {
		repositoryRoles[repositoryID] = sortedRoles(roles)
	}

	return &AuthUserSummary{
		ID:              user.ID,
		Subject:         user.Subject,
		DisplayName:     user.DisplayName,
		Email:           user.Email,
		GlobalRoles:     sortedRoles(user.GlobalRoles),
		ProjectRoles:    projectRoles,
		DomainRoles:     domainRoles,
		RepositoryRoles: repositoryRoles,
	}
}

func sortedRoles(roles map[string]struct{}) []string {
	if len(roles) == 0 {
		return nil
	}
	out := make([]string, 0, len(roles))
	for role := range roles {
		out = append(out, role)
	}
	sort.Strings(out)
	return out
}

func authProviderModel(settings AuthSettings) string {
	if isEntraAuth(settings) {
		return "microsoft_entra"
	}
	if settings.Mode == authModeLocal {
		return "local_test_accounts"
	}
	switch settings.Mode {
	case authModeOIDC:
		return "native_oidc"
	case authModeTrustedHeaders:
		return "upstream_gateway"
	default:
		return "development_bypass"
	}
}

func buildTrustedHeaderConfiguredCheck(id string, label string, configured bool, configuredValue string, remediation string) AuthDiagnosticsCheck {
	if configured {
		return AuthDiagnosticsCheck{
			ID:      id,
			Label:   label,
			Status:  "pass",
			Summary: "Configured",
			Detail:  strings.TrimSpace(configuredValue),
		}
	}
	return AuthDiagnosticsCheck{
		ID:      id,
		Label:   label,
		Status:  "fail",
		Summary: "Missing required header mapping.",
		Detail:  remediation,
	}
}

func buildTrustedProxyGateCheck(settings AuthSettings) AuthDiagnosticsCheck {
	const id, label = "trusted_proxy_gate", "Trusted Proxy Gate"
	if trustedProxyGateConfigured(settings) {
		details := make([]string, 0, 2)
		cidrs := make([]string, 0, len(settings.TrustedProxyCIDRs))
		for _, cidr := range settings.TrustedProxyCIDRs {
			if trimmed := strings.TrimSpace(cidr); trimmed != "" {
				cidrs = append(cidrs, trimmed)
			}
		}
		if len(cidrs) > 0 {
			details = append(details, "CIDRs: "+strings.Join(cidrs, ", "))
		}
		if env := strings.TrimSpace(settings.TrustedProxySecretEnvVar); env != "" {
			if _, err := trustedProxySharedSecret(settings); err != nil {
				return AuthDiagnosticsCheck{ID: id, Label: label, Status: "fail", Summary: "Shared-secret configuration is invalid.", Detail: err.Error()}
			}
			details = append(details, "shared secret env "+env+" set")
		}
		return AuthDiagnosticsCheck{ID: id, Label: label, Status: "pass", Summary: "Configured", Detail: strings.Join(details, "; ")}
	}
	if productionMode() {
		return AuthDiagnosticsCheck{ID: id, Label: label, Status: "fail", Summary: "No trusted-proxy allowlist or shared secret; forwarded identity headers are trusted from any source.", Detail: "Set auth.trusted_proxy_cidrs or auth.trusted_proxy_secret_env_var."}
	}
	return AuthDiagnosticsCheck{ID: id, Label: label, Status: "warn", Summary: "No trusted-proxy gate; forwarded identity headers are trusted from any source.", Detail: "Configure auth.trusted_proxy_cidrs or auth.trusted_proxy_secret_env_var before production."}
}

func buildOptionalOperatorCheck(id string, label string, value string, remediation string) AuthDiagnosticsCheck {
	trimmed := strings.TrimSpace(value)
	if trimmed != "" {
		return AuthDiagnosticsCheck{
			ID:      id,
			Label:   label,
			Status:  "pass",
			Summary: "Configured",
			Detail:  trimmed,
		}
	}
	return AuthDiagnosticsCheck{
		ID:      id,
		Label:   label,
		Status:  "warn",
		Summary: "Not configured.",
		Detail:  remediation,
	}
}

func buildRequiredURLCheck(id string, label string, value string) AuthDiagnosticsCheck {
	if err := validateRequiredAuthURL(strings.TrimSpace(id), value); err != nil {
		return AuthDiagnosticsCheck{
			ID:      id,
			Label:   label,
			Status:  "fail",
			Summary: err.Error(),
		}
	}
	return AuthDiagnosticsCheck{
		ID:      id,
		Label:   label,
		Status:  "pass",
		Summary: "Configured",
		Detail:  strings.TrimSpace(value),
	}
}

func buildEnvVarCheck(id string, label string, envVar string) AuthDiagnosticsCheck {
	trimmed := strings.TrimSpace(envVar)
	if trimmed == "" {
		return AuthDiagnosticsCheck{
			ID:      id,
			Label:   label,
			Status:  "fail",
			Summary: "Environment variable name is not configured.",
		}
	}
	if _, ok := os.LookupEnv(trimmed); !ok {
		return AuthDiagnosticsCheck{
			ID:      id,
			Label:   label,
			Status:  "fail",
			Summary: "Environment variable is not set on the controller.",
			Detail:  trimmed,
		}
	}
	return AuthDiagnosticsCheck{
		ID:      id,
		Label:   label,
		Status:  "pass",
		Summary: "Environment variable is available to the controller.",
		Detail:  trimmed,
	}
}

func buildScopesCheck(scopes []string) AuthDiagnosticsCheck {
	normalized := normalizeAuthScopes(scopes)
	if len(normalized) == 0 {
		return AuthDiagnosticsCheck{
			ID:      "scopes",
			Label:   "Requested Scopes",
			Status:  "fail",
			Summary: "At least one OIDC scope is required.",
		}
	}
	return AuthDiagnosticsCheck{
		ID:      "scopes",
		Label:   "Requested Scopes",
		Status:  "pass",
		Summary: "Configured",
		Detail:  strings.Join(normalized, ", "),
	}
}

func buildOIDCDiscoveryCheck(ctx context.Context, settings AuthSettings) AuthDiagnosticsCheck {
	if err := validateRequiredAuthURL("issuer_url", settings.IssuerURL); err != nil {
		return AuthDiagnosticsCheck{
			ID:      "issuer_discovery",
			Label:   "OIDC Discovery",
			Status:  "fail",
			Summary: "Issuer discovery is blocked until the issuer URL is valid.",
			Detail:  err.Error(),
		}
	}

	discoveryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := newOIDCProvider(discoveryCtx, settings.IssuerURL); err != nil {
		return AuthDiagnosticsCheck{
			ID:      "issuer_discovery",
			Label:   "OIDC Discovery",
			Status:  "fail",
			Summary: "APEX Load could not reach the issuer discovery document.",
			Detail:  err.Error(),
		}
	}

	return AuthDiagnosticsCheck{
		ID:      "issuer_discovery",
		Label:   "OIDC Discovery",
		Status:  "pass",
		Summary: "Issuer discovery succeeded.",
		Detail:  strings.TrimSpace(settings.IssuerURL),
	}
}

func authDiagnosticsReady(checks []AuthDiagnosticsCheck) bool {
	for _, check := range checks {
		if check.Status == "fail" {
			return false
		}
	}
	return true
}

func buildAuthDiagnosticsSummary(mode string, ready bool, checks []AuthDiagnosticsCheck) string {
	failed := 0
	warned := 0
	for _, check := range checks {
		switch check.Status {
		case "fail":
			failed++
		case "warn":
			warned++
		}
	}

	if isAuthBypassMode(mode) {
		return "Development bypass is active. Switch to Trusted Headers or Native OIDC before production use."
	}
	if ready {
		if warned > 0 {
			return fmt.Sprintf("Auth mode is ready with %d advisory check(s) still worth reviewing.", warned)
		}
		return "Auth mode is ready."
	}
	return fmt.Sprintf("Auth mode is not ready yet. Resolve %d failing check(s) before relying on this configuration.", failed)
}
