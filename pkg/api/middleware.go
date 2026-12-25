package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/fileasset"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	RoleSystemAdmin  = "system_admin"
	RoleProjectAdmin = "project_admin"
	RoleEditor       = "editor"
	RoleViewer       = "viewer"
	RoleCIRunner     = "ci_runner"

	// DesktopCapabilityHeader is the per-launch capability header accepted by
	// desktop-mode loopback controllers. The native Wails downloader uses this
	// exported contract so the security boundary cannot drift between packages.
	DesktopCapabilityHeader = "X-APEXLoad-Desktop-Token"
	desktopCapabilityHeader = DesktopCapabilityHeader
	desktopCapabilityQuery  = "desktop_token"
)

var apiKeyRateLimitUnsetWarningLogged atomic.Bool

type authUserContextKey struct{}
type authServiceAccountContextKey struct{}
type websocketAuthSettingsContextKey struct{}
type authorizedProjectContextKey struct{}
type mutationProjectContextKey struct{}

func bindAuthorizedProjectToRequest(r *http.Request, projectID string) {
	if r == nil {
		return
	}
	projectID = normalizeProjectID(projectID)
	*r = *r.WithContext(context.WithValue(r.Context(), authorizedProjectContextKey{}, projectID))
}

// bindMutationProjectToRequest records the durable project graph a mutating
// request can affect. Unlike authorizedProjectContextKey this marker is only a
// coordination hint: it must not narrow global-admin or auth-bypass semantics.
func bindMutationProjectToRequest(r *http.Request, projectID string) {
	if r == nil {
		return
	}
	projectID = normalizeProjectID(projectID)
	if projectID == "" {
		return
	}
	*r = *r.WithContext(context.WithValue(r.Context(), mutationProjectContextKey{}, projectID))
}

func mutationProjectFromRequest(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	if projectID, ok := r.Context().Value(mutationProjectContextKey{}).(string); ok && strings.TrimSpace(projectID) != "" {
		return normalizeProjectID(projectID), true
	}
	// Project-role authorization predates the coordinator and already carries
	// an exact trusted project. Retain it as a safe compatibility fallback.
	return authorizedProjectFromRequest(r)
}

// authorizedProjectFromRequest reports the exact project resolved by the RBAC
// lookup that granted a project-scoped request. Global administrators and auth
// bypass mode intentionally have no bound project and remain unrestricted.
func authorizedProjectFromRequest(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	projectID, ok := r.Context().Value(authorizedProjectContextKey{}).(string)
	return projectID, ok && strings.TrimSpace(projectID) != ""
}

func requireAuthorizedProjectMatch(w http.ResponseWriter, r *http.Request, actualProjectID string) bool {
	expectedProjectID, scoped := authorizedProjectFromRequest(r)
	if !scoped || normalizeProjectID(actualProjectID) == expectedProjectID {
		return true
	}
	writeError(w, http.StatusForbidden, "forbidden")
	return false
}

func authorizedProjectOr(r *http.Request, fallback string) string {
	if projectID, scoped := authorizedProjectFromRequest(r); scoped {
		return projectID
	}
	fallback = strings.TrimSpace(fallback)
	if fallback == "" {
		// An absent filter means an unrestricted collection for global admins,
		// Dev Bypass, and established-provider global viewers. Normalizing the
		// empty value would silently turn it into the default project and hide
		// every other project's data.
		return ""
	}
	return normalizeProjectID(fallback)
}

// storageListProjectScope turns an optional project filter into the explicit
// scope a storage list function takes. Only an absent filter, an unrestricted
// collection (see authorizedProjectOr), becomes storage.AllProjects; storage
// rejects an empty project id rather than guess between "every project" and
// the default project. A present filter passes through unchanged, except a
// client-sent sentinel: the request boundary already refuses it
// (rejectAllProjectsSentinelQuery), and should one get here it is mapped to the
// empty id so storage fails closed instead of reading every project.
func storageListProjectScope(projectID string) string {
	switch trimmed := strings.TrimSpace(projectID); {
	case trimmed == "":
		return storage.AllProjects
	case isAllProjectsSentinel(trimmed):
		return ""
	}
	return projectID
}

type AuthenticatedUser struct {
	EntraIdentity   bool
	EntraGrants     []*storage.UserRoleBinding
	ID              string
	Subject         string
	DisplayName     string
	Email           string
	GlobalRoles     map[string]struct{}
	ProjectRoles    map[string]map[string]struct{}
	DomainRoles     map[string]map[string]struct{}
	RepositoryRoles map[string]map[string]struct{}
	// SessionScoped is true when the identity came from an OIDC session cookie carrying
	// a session epoch; SessionEpoch is that cookie's epoch. Used to enforce per-user
	// session revocation (a stale epoch is rejected). Trusted-header identities are not
	// session-scoped and are unaffected by epoch bumps.
	SessionScoped bool
	SessionEpoch  int
	// SessionExpiresAt is carried from a signed OIDC session into long-lived
	// transports so they can close when the browser session expires.
	SessionExpiresAt time.Time
	// LocalScopeBoundViewer marks identities resolved through Local Test Login.
	// The seeded global viewer role is a baseline for global UI surfaces, while
	// concrete workspace resources must still honor the persona's bindings. It
	// is intentionally internal so OIDC, trusted-header, and service-account
	// global-viewer semantics remain unchanged.
	LocalScopeBoundViewer bool
}

type AuthenticatedServiceAccount struct {
	ID          string
	Name        string
	Description string
	Scopes      []string
}

type accessRequirement struct {
	AuthenticatedOnly bool
	GlobalRoles       []string
	ProjectRoles      []string
	ProjectLookup     func(*http.Request, storage.Store) (string, int, string)
	DomainRoles       []string
	DomainLookup      func(*http.Request, storage.Store) (string, int, string)
	RepositoryRoles   []string
	RepositoryLookup  func(*http.Request, storage.Store) (string, int, string)
	// EntraScopedRead is reserved for filtered catalogs and domain metadata.
	EntraScopedRead bool
	// RequireUnrestrictedViewer marks an unfiltered project-data collection or
	// stream. Local Test Login's baseline viewer must select a bound scope; true
	// global viewers from the established auth providers remain unrestricted.
	RequireUnrestrictedViewer bool
	// ServiceAccountScope is the second-gate token scope required after RBAC grants
	// the route. Some routes compute this dynamically from the request body.
	ServiceAccountScope       string
	ServiceAccountScopeLookup func(*http.Request) string
	// RefuseServiceAccounts admits people only: a request authenticated by a
	// service account is refused whatever its scopes, and the generated API
	// docs say so instead of naming a scope.
	RefuseServiceAccounts bool
	MaxBodyBytes          int64
	// NonMultipartMaxBodyBytes, when set, replaces MaxBodyBytes for a body
	// that is not multipart/form-data. A route whose multipart reader streams
	// a large envelope part by part sets it so its JSON and raw transports,
	// which are buffered whole (the import project lookup reads a JSON body
	// before the handler does), keep a smaller envelope.
	NonMultipartMaxBodyBytes int64
	// DomainFeatureID is a second authorization gate applied after RBAC. Unlike
	// roles, global administrators do not bypass a disabled domain feature.
	DomainFeatureID string
}

type requestProjectLookup func(*http.Request) (string, int, string)

type requestCoordinationStore interface {
	RateLimitStore
	IdempotencyStore
}

type authResolution struct {
	User            *AuthenticatedUser
	ServiceAccount  *AuthenticatedServiceAccount
	AuthSettings    *AuthSettings
	EntraGeneration int64
}

// authAuditRecorder records authentication/authorization events (denials and
// trusted-header logins) for the audit log. *Server implements it; it is optional so
// the middleware and its tests work without one.
type authAuditRecorder interface {
	recordAuthDenial(r *http.Request, resolution authResolution, status int, reason string)
	recordAuthLogin(r *http.Request, resolution authResolution)
}

type authMiddlewareOptions struct {
	recorder            authAuditRecorder
	localAuthGeneration func() string
	debugAuthSettings   func(context.Context) (AuthSettings, error)
	rateLimitFallback   localRateLimitFunc
}

type authMiddlewareOption func(*authMiddlewareOptions)

// localRateLimitFunc meters key on this controller after the shared cache
// failed with cause (Server.allowLocalRateLimit).
type localRateLimitFunc func(ctx context.Context, limiter, key string, limit int, window time.Duration, cause error) (bool, int, error)

// withRateLimitFallback lets a run stop by a service account be metered on
// this controller while the shared rate-limit store is unreachable (HA-09).
func withRateLimitFallback(fallback localRateLimitFunc) authMiddlewareOption {
	return func(o *authMiddlewareOptions) { o.rateLimitFallback = fallback }
}

func withAuthAuditRecorder(recorder authAuditRecorder) authMiddlewareOption {
	return func(o *authMiddlewareOptions) { o.recorder = recorder }
}

func withLocalAuthGeneration(generation func() string) authMiddlewareOption {
	return func(o *authMiddlewareOptions) { o.localAuthGeneration = generation }
}

func withDebugAuthSettings(settings func(context.Context) (AuthSettings, error)) authMiddlewareOption {
	return func(o *authMiddlewareOptions) { o.debugAuthSettings = settings }
}

// These routes can return live debugger values, including resolved credentials.
// They need a fresh durable authorization policy before resolving the caller.
func isRawScriptDebugRequest(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	segments, _, ok := splitEscapedPathString(r.URL.EscapedPath())
	if !ok {
		path := r.URL.Path
		return strings.HasPrefix(path, "/api/v1/script-debug/sessions/") || strings.HasPrefix(path, "/api/v1/replay/sessions/")
	}
	if len(segments) >= 5 && segments[0] == "api" && segments[1] == "v1" &&
		(segments[2] == "script-debug" || segments[2] == "replay") && segments[3] == "sessions" {
		return true
	}
	if r.Method == http.MethodPost && len(segments) >= 5 && segments[0] == "api" && segments[1] == "v1" && segments[2] == "scripts" {
		if len(segments) == 5 && (segments[3] == "debug" || segments[3] == "replay") && segments[4] == "sessions" {
			return true
		}
		if len(segments) == 6 && (segments[4] == "debug" || segments[4] == "replay") && segments[5] == "sessions" {
			return true
		}
	}
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && len(segments) == 8 &&
		segments[0] == "api" && segments[1] == "v1" && segments[2] == "scripts" &&
		segments[4] == "debug" && segments[5] == "runs" &&
		(segments[7] == "evidence" || segments[7] == "export") {
		return true
	}
	return false
}

func (o authMiddlewareOptions) requestSettings(r *http.Request, fallback func() AuthSettings, store storage.Store) (AuthSettings, error) {
	if o.debugAuthSettings != nil && isRawScriptDebugRequest(r) {
		return o.debugAuthSettings(r.Context())
	}
	settings := normalizeAuthSettings(fallback())
	if productionMode() && isAuthBypassMode(settings.Mode) {
		// A stale cache can still hold the pre-activation default. Check the
		// durable authority before admitting any request through that branch.
		durable, _, err := resolveEntraAuthority(r.Context(), settings, store)
		return durable, err
	}
	return settings, nil
}

func (o authMiddlewareOptions) resolveRequestAuth(r *http.Request, settings AuthSettings, store storage.Store) (authResolution, error) {
	if o.localAuthGeneration == nil {
		return resolveRequestAuth(r, settings, store)
	}
	return resolveRequestAuth(r, settings, store, o.localAuthGeneration())
}

func authMiddleware(settings func() AuthSettings, store storage.Store, coordination requestCoordinationStore, opts ...authMiddlewareOption) func(http.Handler) http.Handler {
	options := authMiddlewareOptions{}
	for _, opt := range opts {
		opt(&options)
	}
	recordDenial := func(r *http.Request, resolution authResolution, status int, reason string) {
		if options.recorder != nil {
			options.recorder.recordAuthDenial(r, resolution, status, reason)
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			protected := strings.HasPrefix(r.URL.Path, "/api/v1/") || r.URL.Path == "/metrics"
			if r.Method == http.MethodOptions || !protected {
				next.ServeHTTP(w, r)
				return
			}

			requirement, ok := accessRequirementForRequest(r)
			if !ok {
				// Fail closed: a request that reached the auth middleware (an auth()-wrapped
				// route) but has no catalog entry is a configuration bug. Denying is safe —
				// TestGenericAuthAPIRoutesDeclareAccessRequirement guarantees every auth-wrapped
				// /api/v1/ route is cataloged, so this only rejects unknown/forgotten paths
				// rather than serving them without an access check.
				recordDenial(r, authResolution{}, http.StatusForbidden, "no_access_policy")
				writeError(w, http.StatusForbidden, "no access policy is configured for this route")
				return
			}

			current, settingsErr := options.requestSettings(r, settings, store)
			if settingsErr != nil {
				// Do not write an audit event through the same unavailable store:
				// that would defeat the bounded admission on this failure path.
				writeError(w, http.StatusServiceUnavailable, "authentication settings unavailable")
				return
			}
			websocketRequest := r.Method == http.MethodGet && (r.URL.Path == "/api/v1/ws" ||
				routePathTemplateMatches("/api/v1/tests/{id}/stream", r.URL.Path))
			if websocketRequest {
				// The WebSocket must be bound to the same provider configuration
				// that authenticated its upgrade, even if settings change between
				// this middleware and the handler constructing its authorizer.
				r = r.WithContext(context.WithValue(r.Context(), websocketAuthSettingsContextKey{}, current))
			}
			if resolution, _, ok := devPreviewResolutionForRequest(current, r); ok {
				if resolution.User != nil {
					grantLargeUploadWindow(w, r)
				}
				if authorizeAccessRequirement(w, r, store, resolution, requirement) {
					next.ServeHTTP(w, withAuthenticatedContext(r, resolution))
				}
				return
			}
			if isAuthBypassMode(current.Mode) {
				// Authentication is off, so every caller is as identified as
				// this controller ever requires.
				grantLargeUploadWindow(w, r)
				bindMutationRequirementProjectBestEffort(r, store, requirement)
				if !domainFeatureAllowsRequest(w, r, store, requirement) {
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			resolution, err := options.resolveRequestAuth(r, current, store)
			if err != nil {
				recordDenial(r, authResolution{}, http.StatusUnauthorized, err.Error())
				writeError(w, http.StatusUnauthorized, err.Error())
				return
			}
			if websocketRequest && resolution.AuthSettings != nil {
				r = r.WithContext(context.WithValue(r.Context(), websocketAuthSettingsContextKey{}, *resolution.AuthSettings))
			}
			if !enforceServiceAccountRateLimit(w, r, coordination, resolution.ServiceAccount, options.rateLimitFallback) {
				return
			}
			if resolution.User != nil {
				grantLargeUploadWindow(w, r)
			}
			if authorizeAccessRequirement(w, r, store, resolution, requirement) {
				reservation, ok := enforceIdempotencyKey(w, r, coordination, resolution)
				if !ok {
					return
				}
				serveReservedMutation(w, withAuthenticatedContext(r, resolution), coordination, reservation, next)
				if options.recorder != nil && current.Mode == authModeTrustedHeaders && !ownerMismatchIntercepted(w, r) {
					options.recorder.recordAuthLogin(r, resolution)
				}
				return
			}
			// authorizeAccessRequirement already wrote the response; mirror its
			// status (401 when unauthenticated, otherwise 403) for the audit trail.
			deniedStatus := http.StatusForbidden
			if resolution.User == nil {
				deniedStatus = http.StatusUnauthorized
			}
			recordDenial(r, resolution, deniedStatus, "authorization_denied")
		})
	}
}

func projectScopedAuthMiddleware(settings func() AuthSettings, store storage.Store, coordination requestCoordinationStore, globalRoles []string, projectRoles []string, projectLookup requestProjectLookup, opts ...authMiddlewareOption) func(http.Handler) http.Handler {
	options := authMiddlewareOptions{}
	for _, opt := range opts {
		opt(&options)
	}
	recordDenial := func(r *http.Request, resolution authResolution, status int, reason string) {
		if options.recorder != nil {
			options.recorder.recordAuthDenial(r, resolution, status, reason)
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			current, settingsErr := options.requestSettings(r, settings, store)
			if settingsErr != nil {
				// This is a service failure, not an authorization denial. Avoid an
				// unbounded audit write to the store whose admission just failed.
				writeError(w, http.StatusServiceUnavailable, "authentication settings unavailable")
				return
			}
			websocketRequest := r.Method == http.MethodGet && (r.URL.Path == "/api/v1/ws" ||
				routePathTemplateMatches("/api/v1/tests/{id}/stream", r.URL.Path) ||
				routePathTemplateMatches("/api/v1/script-debug/sessions/{session_id}/events", r.URL.Path) ||
				routePathTemplateMatches("/api/v1/replay/sessions/{session_id}/events", r.URL.Path))
			if websocketRequest {
				r = r.WithContext(context.WithValue(r.Context(), websocketAuthSettingsContextKey{}, current))
			}
			requirement := accessRequirement{
				GlobalRoles:  globalRoles,
				ProjectRoles: projectRoles,
			}
			if projectLookup != nil {
				requirement.ProjectLookup = func(r *http.Request, _ storage.Store) (string, int, string) {
					return projectLookup(r)
				}
			}
			if resolution, _, ok := devPreviewResolutionForRequest(current, r); ok {
				if resolution.User != nil {
					grantLargeUploadWindow(w, r)
				}
				if authorizeAccessRequirement(w, r, store, resolution, requirement) {
					next.ServeHTTP(w, withAuthenticatedContext(r, resolution))
				} else {
					recordDenial(r, resolution, http.StatusForbidden, "authorization_denied")
				}
				return
			}
			if isAuthBypassMode(current.Mode) {
				// Authentication is off, so every caller is as identified as
				// this controller ever requires.
				grantLargeUploadWindow(w, r)
				bindMutationRequirementProjectBestEffort(r, store, requirement)
				next.ServeHTTP(w, r)
				return
			}

			resolution, err := options.resolveRequestAuth(r, current, store)
			if err != nil {
				recordDenial(r, authResolution{}, http.StatusUnauthorized, err.Error())
				writeError(w, http.StatusUnauthorized, err.Error())
				return
			}
			if websocketRequest && resolution.AuthSettings != nil {
				r = r.WithContext(context.WithValue(r.Context(), websocketAuthSettingsContextKey{}, *resolution.AuthSettings))
			}
			if !enforceServiceAccountRateLimit(w, r, coordination, resolution.ServiceAccount, options.rateLimitFallback) {
				return
			}
			if resolution.User != nil {
				grantLargeUploadWindow(w, r)
			}
			if authorizeAccessRequirement(w, r, store, resolution, requirement) {
				reservation, ok := enforceIdempotencyKey(w, r, coordination, resolution)
				if !ok {
					return
				}
				serveReservedMutation(w, withAuthenticatedContext(r, resolution), coordination, reservation, next)
			} else {
				deniedStatus := http.StatusForbidden
				if resolution.User == nil {
					deniedStatus = http.StatusUnauthorized
				}
				recordDenial(r, resolution, deniedStatus, "authorization_denied")
			}
		})
	}
}

func ownerMismatchIntercepted(w http.ResponseWriter, r *http.Request) bool {
	if r != nil {
		if state := ownerRouteAttemptStateFromContext(r.Context()); state != nil && state.mismatchCaught {
			return true
		}
	}
	return w != nil && w.Header().Get(ownerMismatchHeader) == "1"
}

func enforceServiceAccountRateLimit(w http.ResponseWriter, r *http.Request, store RateLimitStore, account *AuthenticatedServiceAccount, fallback localRateLimitFunc) bool {
	if store == nil || account == nil {
		return true
	}
	if r != nil {
		if _, isPeer := verifiedPeerFromContext(r.Context()); isPeer {
			return true
		}
		if state := ownerRouteAttemptStateFromContext(r.Context()); state != nil && state.rateLimitChecked {
			applyOwnerRouteRateLimitHeaders(w.Header(), state)
			return true
		}
	}
	limit := configuredAPIKeyRateLimitPerMinute()
	if limit <= 0 {
		return true
	}
	key := "service-account:" + account.ID
	allowed, remaining, err := store.AllowRateLimit(r.Context(), key, limit, time.Minute)
	if err != nil && fallback != nil && r.Context().Err() == nil && isRunStopRequest(r) {
		// A run must stay stoppable while Redis/Valkey is down (HA-09): its
		// stop is metered by this controller alone until the store returns.
		allowed, remaining, err = fallback(r.Context(), "service_account_run_stop", key, limit, time.Minute, err)
	}
	if err != nil {
		logCacheUnavailable("service_account_rate_limit", "service account rate-limit check failed", "service_account_id", account.ID, "err", err)
		writeError(w, http.StatusServiceUnavailable, "service account rate-limit store unavailable")
		return false
	}
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
	if !allowed {
		writeError(w, http.StatusTooManyRequests, "service account rate limit exceeded")
		return false
	}
	if r != nil {
		if state := ownerRouteAttemptStateFromContext(r.Context()); state != nil {
			state.rateLimitChecked = true
			state.rateLimitHeader = strconv.Itoa(limit)
			state.rateRemainHeader = strconv.Itoa(remaining)
		}
	}
	return true
}

type idempotencyReservation struct {
	key        string
	ownerToken string
}

func enforceIdempotencyKey(w http.ResponseWriter, r *http.Request, store IdempotencyStore, resolution authResolution) (*idempotencyReservation, bool) {
	if store == nil || !isMutatingMethod(r.Method) {
		return nil, true
	}
	// These creates own durable idempotency contracts: the same key returns the
	// committed resource rather than the generic mutation layer's duplicate-key
	// conflict.
	if r.Method == http.MethodPost && (r.URL.Path == "/api/v1/ci/runs" ||
		r.URL.Path == "/api/v1/scripts" || r.URL.Path == "/api/v1/scenarios" || r.URL.Path == "/api/v1/tests" ||
		r.URL.Path == "/api/v1/support/requests" ||
		r.URL.Path == "/api/v1/analysis/evaluations" ||
		r.URL.Path == "/api/v1/scripts/import/jmeter/save" ||
		(strings.HasPrefix(r.URL.Path, "/api/v1/browser-recorder/sessions/") &&
			strings.HasSuffix(r.URL.Path, "/convert"))) {
		return nil, true
	}
	// A run stop or abort is idempotent on its run: repeating one on a
	// stopping or ended run changes nothing and answers 200 with the run's
	// status (a plan run stop answers 409 once every test of the plan run has
	// ended, as this layer would for a repeated key), which a retry needs more
	// than this layer's 409. Skipping the reservation also keeps a run
	// stoppable while Redis/Valkey is down (HA-09), without waiting out the
	// cache timeout first.
	if isRunStopRequest(r) {
		return nil, true
	}
	rawKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if rawKey == "" {
		return nil, true
	}
	actor := authResolutionActor(resolution)
	if actor == "" {
		actor = "anonymous"
	}
	scope := strings.Join([]string{actor, r.Method, r.URL.Path, rawKey}, "|")
	ownerToken := uuid.NewString()
	reserved, err := store.ReserveIdempotencyKey(r.Context(), scope, ownerToken, configuredIdempotencyKeyTTL())
	if err != nil {
		logCacheUnavailable("idempotency_reservation", "idempotency-key reservation failed", "actor", actor, "path", r.URL.Path, "err", err)
		writeError(w, http.StatusServiceUnavailable, "idempotency store unavailable")
		return nil, false
	}
	if !reserved {
		writeError(w, http.StatusConflict, "duplicate idempotency key")
		return nil, false
	}
	return &idempotencyReservation{key: scope, ownerToken: ownerToken}, true
}

// runStopRoutePatterns are the routes that stop or abort a test run: the
// test's own stop and abort, the CI abort, a linked remote run's stop and
// abort, and an execution-plan run's stop. Each is idempotent on its run, so
// none needs the shared cache. (A plan run stop only moves the plan run to
// stopped, marking its pending entries skipped, and stops or aborts its tests
// that have not ended; repeating it changes nothing new.)
var runStopRoutePatterns = []string{
	"/api/v1/tests/{id}/stop",
	"/api/v1/tests/{id}/abort",
	"/api/v1/ci/runs/{id}/abort",
	"/api/v1/remotes/{id}/runs/{remote_test_id}/stop",
	"/api/v1/remotes/{id}/runs/{remote_test_id}/abort",
	"/api/v1/execution-plans/{id}/runs/{runId}/stop",
}

// isRunStopRequest reports whether r stops or aborts a run, the requests that
// are served without the shared cache when Redis/Valkey is unreachable: they
// reserve no Idempotency-Key, and a service account's rate limit for them is
// metered by this controller alone while the shared store is down.
func isRunStopRequest(r *http.Request) bool {
	if r == nil || r.Method != http.MethodPost || r.URL == nil {
		return false
	}
	for _, pattern := range runStopRoutePatterns {
		if routePathTemplateMatches(pattern, r.URL.Path) {
			return true
		}
	}
	return false
}

func serveReservedMutation(w http.ResponseWriter, r *http.Request, store IdempotencyStore, reservation *idempotencyReservation, next http.Handler) {
	if reservation == nil {
		next.ServeHTTP(w, r)
		return
	}
	rw := &responseWriter{ResponseWriter: w, status: http.StatusOK}
	completed := false
	defer func() {
		// The access logger answers a handler panic with a 500, so release the
		// key like any other failed mutation. A panic after a success status was
		// sent may follow a committed write; keep that reservation.
		if !completed && (!rw.wrote || rw.status >= http.StatusBadRequest) {
			releaseIdempotencyReservation(r, store, reservation, http.StatusInternalServerError)
		}
	}()
	next.ServeHTTP(rw, r)
	completed = true
	if rw.status < http.StatusBadRequest {
		return
	}
	releaseIdempotencyReservation(r, store, reservation, rw.status)
}

func releaseIdempotencyReservation(r *http.Request, store IdempotencyStore, reservation *idempotencyReservation, status int) {
	// Handlers commonly observe request cancellation while producing an error
	// response. Releasing through that canceled context would leave the key
	// reserved for its full TTL, so detach cancellation but retain a short bound.
	// Durable idempotent-create endpoints bypass this generic reservation layer;
	// keeping a generic 5xx reservation would only make a same-key retry
	// impossible because this layer stores no committed response to replay.
	releaseCtx, cancelRelease := context.WithTimeout(context.WithoutCancel(r.Context()), defaultCacheWriteTimeout)
	defer cancelRelease()
	released, err := store.ReleaseIdempotencyKey(releaseCtx, reservation.key, reservation.ownerToken)
	if err != nil {
		slog.Warn("idempotency-key release failed", "path", r.URL.Path, "status", status, "err", err)
	} else if !released {
		slog.Warn("idempotency-key reservation ownership changed before release", "path", r.URL.Path, "status", status)
	}
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func configuredIdempotencyKeyTTL() time.Duration {
	return firstConfiguredDuration(15*time.Minute, "APEXLOAD_IDEMPOTENCY_KEY_TTL", "APEXLOAD_IDEMPOTENCY_KEY_TTL_SECONDS")
}

func configuredAPIKeyRateLimitPerMinute() int {
	raw := strings.TrimSpace(os.Getenv("APEXLOAD_API_KEY_RATE_LIMIT_PER_MINUTE"))
	if raw == "" {
		if productionMode() && apiKeyRateLimitUnsetWarningLogged.CompareAndSwap(false, true) {
			slog.Warn("APEXLOAD_API_KEY_RATE_LIMIT_PER_MINUTE is unset in production; service-account API keys are not rate limited")
		}
		return 0
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 0 {
		return 0
	}
	return limit
}

func authorizeAccessRequirement(w http.ResponseWriter, r *http.Request, store storage.Store, resolution authResolution, requirement accessRequirement) bool {
	user := resolution.User
	if user == nil {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return false
	}

	if userHasGlobalGrantForRequirement(user, requirement) {
		bindMutationRequirementProjectBestEffort(r, store, requirement)
		return grantIfScopeAllows(w, r, store, resolution, requirement)
	}

	if requirement.AuthenticatedOnly {
		bindMutationRequirementProjectBestEffort(r, store, requirement)
		return grantIfScopeAllows(w, r, store, resolution, requirement)
	}
	if user.EntraIdentity && requirement.EntraScopedRead {
		if requirement.DomainLookup == nil {
			return grantIfScopeAllows(w, r, store, resolution, requirement)
		}
		domainID, status, _ := requirement.DomainLookup(r, store)
		if status == 0 && userCanSeeEntraDomainContainer(store, user, domainID) {
			return grantIfScopeAllows(w, r, store, resolution, requirement)
		}
	}

	if requirement.ProjectLookup != nil {
		projectID, projectResolved, ok := resolveRequirementProject(w, r, store, requirement)
		if !ok {
			return false
		}
		if !projectResolved {
			writeError(w, http.StatusForbidden, "forbidden")
			return false
		}
		bindMutationProjectToRequest(r, projectID)
		if userHasProjectOrParentRole(store, user, projectID, requirement.ProjectRoles...) {
			allowed := grantIfScopeAllows(w, r, store, resolution, requirement)
			if allowed {
				bindAuthorizedProjectToRequest(r, projectID)
			}
			return allowed
		}
	}

	if requirement.DomainLookup != nil {
		domainID, status, msg := requirement.DomainLookup(r, store)
		if status != 0 {
			status, msg = scopedLookupFailureResponse(status, msg)
			writeError(w, status, msg)
			return false
		}
		if user.hasDomainRole(domainID, requirement.DomainRoles...) {
			return grantIfScopeAllows(w, r, store, resolution, requirement)
		}
	}

	if requirement.RepositoryLookup != nil {
		repositoryID, status, msg := requirement.RepositoryLookup(r, store)
		if status != 0 {
			status, msg = scopedLookupFailureResponse(status, msg)
			writeError(w, status, msg)
			return false
		}
		if user.hasRepositoryRole(repositoryID, requirement.RepositoryRoles...) {
			return grantIfScopeAllows(w, r, store, resolution, requirement)
		}
	}

	writeError(w, http.StatusForbidden, "forbidden")
	return false
}

// userHasGlobalGrantForRequirement treats Local Test Login's seeded global
// viewer binding as permission to use global read-only surfaces, not as an
// escape hatch around a concrete project/domain/repository lookup. Stronger
// local roles and every established provider's global roles remain genuinely
// global.
func userHasGlobalGrantForRequirement(user *AuthenticatedUser, requirement accessRequirement) bool {
	if user == nil || len(requirement.GlobalRoles) == 0 {
		return false
	}
	scopedLocalViewer := user.LocalScopeBoundViewer && (requirement.ProjectLookup != nil || requirement.DomainLookup != nil || requirement.RepositoryLookup != nil || requirement.RequireUnrestrictedViewer)
	for _, role := range requirement.GlobalRoles {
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

// userHasProjectOrParentRole resolves the effective role for a project. Local
// Test Login domain and application-repository bindings intentionally cover
// their child projects; without this inheritance the domainadmin persona can
// see a project's row in a filtered collection but receives a 403 when opening
// that same project. Established providers retain their prior resolution rules.
func userHasProjectOrParentRole(store storage.Store, user *AuthenticatedUser, projectID string, roles ...string) bool {
	_, ok := userProjectRoleGrantSource(store, user, projectID, roles...)
	return ok
}

// userProjectRoleGrantSource is the source-reporting form of
// userHasProjectOrParentRole. Direct project bindings always retain their
// established meaning. Parent-scope inheritance is deliberately limited to
// Local Test Login identities so adding the test personas cannot alter OIDC,
// trusted-header, or service-account authorization semantics.
func userProjectRoleGrantSource(store storage.Store, user *AuthenticatedUser, projectID string, roles ...string) (string, bool) {
	source, ok, _ := userProjectRoleGrantSourceChecked(store, user, projectID, roles...)
	return source, ok
}

// userProjectRoleGrantSourceChecked is userProjectRoleGrantSource that also
// returns, when no grant was found, the store failure (other than a missing
// row) that kept a parent-scope grant from being checked. The grant decision
// is the same.
func userProjectRoleGrantSourceChecked(store storage.Store, user *AuthenticatedUser, projectID string, roles ...string) (string, bool, error) {
	if user == nil || len(roles) == 0 {
		return "", false, nil
	}
	projectID = normalizeProjectID(projectID)
	if user.hasProjectRole(projectID, roles...) {
		return "project", true, nil
	}
	if store == nil || (!user.LocalScopeBoundViewer && !user.EntraIdentity) {
		return "", false, nil
	}
	project, err := store.GetProject(projectID)
	if err != nil || project == nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return "", false, err
	}
	domainID := normalizeDomainID(project.DomainID)
	if user.hasDomainRole(domainID, roles...) {
		return "domain", true, nil
	}
	repositoryID, err := repositoryIDForProjectChecked(store, project)
	if user.hasRepositoryRole(repositoryID, roles...) {
		return "application_repository", true, nil
	}
	return "", false, err
}

func resolveRequirementProject(w http.ResponseWriter, r *http.Request, store storage.Store, requirement accessRequirement) (string, bool, bool) {
	if requirement.ProjectLookup == nil {
		return "", false, true
	}
	projectID, status, msg := requirement.ProjectLookup(r, store)
	if status != 0 {
		status, msg = scopedLookupFailureResponse(status, msg)
		writeError(w, status, msg)
		return "", false, false
	}
	// Every query, body, form and path resolver funnels through here, so the
	// list sentinel is refused once for project-scoped principals.
	if isAllProjectsSentinel(projectID) {
		writeError(w, http.StatusBadRequest, allProjectsSentinelRejection)
		return "", false, false
	}
	return normalizeProjectID(projectID), true, true
}

func bindMutationRequirementProjectBestEffort(r *http.Request, store storage.Store, requirement accessRequirement) {
	// The binding exists solely for the project mutation coordinator. Resolving
	// it on reads adds storage I/O to every globally-authorized GET and can make
	// an otherwise independent read fail inside a best-effort side path.
	if r == nil || store == nil || !projectMutationAdmissionRequested(r) || !isMutatingHTTPMethod(r.Method) || requirement.ProjectLookup == nil {
		return
	}
	projectID, status, _ := requirement.ProjectLookup(r, store)
	if status == 0 {
		bindMutationProjectToRequest(r, projectID)
	}
}

func scopedLookupFailureResponse(status int, msg string) (int, string) {
	if status == http.StatusNotFound {
		return http.StatusForbidden, "forbidden"
	}
	return status, msg
}

// grantIfScopeAllows authorizes a request whose RBAC role check has already
// passed, enforcing that any service-account token scope permits the operation.
// It writes a 403 and returns false when the scope disallows the request.
func grantIfScopeAllows(w http.ResponseWriter, r *http.Request, store storage.Store, resolution authResolution, requirement accessRequirement) bool {
	// Only a service account carries token scopes. Computing them for a person
	// costs route resolutions and, for library imports, extra bundle decodes.
	if resolution.ServiceAccount != nil && requirement.RefuseServiceAccounts {
		writeError(w, http.StatusForbidden, "service accounts cannot use this operation")
		return false
	}
	if resolution.ServiceAccount != nil && !serviceAccountAllowsScopes(resolution.ServiceAccount, scopesForRequirement(r, requirement)) {
		writeError(w, http.StatusForbidden, "service account token scope does not allow this operation")
		return false
	}
	if !domainFeatureAllowsRequest(w, r, store, requirement) {
		return false
	}
	return true
}

// scopesForRequirement is what a service account must hold for requirement
// on r: the route's scopes, and the requirement's own static scope. They are
// the same when the middleware checks a route against its own requirement. A
// handler that re-checks access with another requirement (copying a table's
// rows also needs the read scope, say) is held to that scope as well; matching
// the route alone would let the requirement's scope pass unchecked.
//
// A request built only to carry a check (no route matches it) is held to the
// requirement's scope alone: the route fallback would invent a "write" scope.
func scopesForRequirement(r *http.Request, requirement accessRequirement) []string {
	scope := strings.TrimSpace(requirement.ServiceAccountScope)
	if scope != "" && requirement.ServiceAccountScopeLookup == nil {
		if _, routed := accessRequirementForRequest(r); !routed {
			return []string{scope}
		}
	}
	required := requiredServiceAccountScopes(r)
	if scope == "" || requirement.ServiceAccountScopeLookup != nil || slices.Contains(required, scope) {
		return required
	}
	return append(append([]string(nil), required...), scope)
}

func decodeRequestBody(r *http.Request, target any) error {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	if len(bytes.TrimSpace(body)) == 0 {
		return io.EOF
	}
	return json.Unmarshal(body, target)
}

func corsMiddleware(allowedOrigins []string, authSettings ...func(context.Context) AuthSettings) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := strings.TrimSpace(r.Header.Get("Origin"))
			var auth *AuthSettings
			// The auth settings are only consulted for the trusted-proxy scheme
			// override inside evaluateOriginPolicyWithAuth, which returns before
			// reading them when the request carries no Origin; every decision below
			// is likewise gated on origin != "". Resolving them regardless is not
			// just waste: the accessor takes the runner lock, and the runner holds
			// that lock across durable writes that stall for minutes during a
			// managed-database failover. That made the Kubernetes liveness probe -
			// an httpGet, which sends no Origin - queue behind the stall and get the
			// replica killed ~43s in, long before the run-driver panic backstop's
			// durable-write extension could ride the failover out.
			if origin != "" && len(authSettings) > 0 && authSettings[0] != nil {
				settings := authSettings[0](r.Context())
				auth = &settings
			}
			originPolicy := applyCORSOriginHeadersWithAuth(w, r, allowedOrigins, auth)
			originIsAllowed := originPolicy.allowed

			// Only ever reflect an Origin we have explicitly validated. When no
			// allow-list is configured this permits same-origin requests only —
			// never an arbitrary reflected origin.
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, If-Match, Idempotency-Key, X-APEX-Authoring-Receipt-Version, X-Request-ID, X-APEXLoad-API-Key, X-APEXLoad-CSRF-Token, X-APEXLoad-Dev-View, X-APEXLoad-Dev-Project-ID, X-APEXLoad-Deployment-Lease-Token, "+desktopCapabilityHeader)
			w.Header().Set("Access-Control-Max-Age", "86400")

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			// A wildcard CORS grant is deliberately non-credentialed. Browsers can
			// still send ambient cookies before rejecting a wildcard response in
			// credentials mode, so reject those actual requests server-side too.
			if origin != "" && originPolicy.wildcard && strings.TrimSpace(r.Header.Get("Cookie")) != "" {
				writeError(w, http.StatusForbidden, "credentialed requests require an explicit allowed origin")
				return
			}
			// CORS response headers only prevent a browser from exposing a
			// response; they do not prevent a simple cross-origin request from
			// mutating server state. SameSite=Lax cookies are also still sent
			// between sibling origins in the same site. Reject such requests at
			// the server boundary while continuing to permit clients that do not
			// send Origin and explicitly allow-listed desktop/browser origins.
			if origin != "" && !originIsAllowed && !isSafeRequestMethod(r.Method) {
				writeError(w, http.StatusForbidden, "request origin is not allowed")
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func applyCORSOriginHeaders(w http.ResponseWriter, r *http.Request, allowedOrigins []string) originPolicyDecision {
	return applyCORSOriginHeadersWithAuth(w, r, allowedOrigins, nil)
}

func applyCORSOriginHeadersWithAuth(w http.ResponseWriter, r *http.Request, allowedOrigins []string, auth *AuthSettings) originPolicyDecision {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	decision := evaluateOriginPolicyWithAuth(allowedOrigins, r, auth)
	if origin == "" {
		return decision
	}
	appendVaryOriginOnce(w.Header())
	if !decision.allowed {
		return decision
	}
	w.Header().Set("Access-Control-Expose-Headers", "X-APEXLOAD-Audit-Status, ETag, X-APEX-Script-Save-Mode, X-APEX-Scenario-Save-Mode, X-APEX-Original-Content-Revision, Idempotent-Replayed, X-APEX-Authoring-Receipt-Version, X-Request-ID, X-APEXLoad-Replay-Durability")
	if decision.wildcard {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Del("Access-Control-Allow-Credentials")
		return decision
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Access-Control-Allow-Credentials", "true")
	return decision
}

func appendVaryOriginOnce(h http.Header) {
	if h == nil {
		return
	}
	for _, existing := range h.Values("Vary") {
		for _, tok := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "Origin") {
				return
			}
		}
	}
	h.Add("Vary", "Origin")
}

// desktopCapabilityMiddleware protects the full desktop REST/WebSocket surface
// from other local processes. CORS is not an authentication boundary: native
// clients can omit or forge Origin, so desktop mode requires a per-launch secret
// in a request header or (for WebSocket handshakes, whose browser API cannot
// set headers) a query parameter. Additional in-memory validators support the
// system-browser handoff's port-scoped session capability.
func desktopCapabilityMiddleware(capability string, allowedOrigins []string, additionalValidators ...func(string) bool) func(http.Handler) http.Handler {
	capability = strings.TrimSpace(capability)
	return func(next http.Handler) http.Handler {
		if capability == "" {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			protected := strings.HasPrefix(r.URL.Path, "/api/v1/") || r.URL.Path == "/metrics"
			// OAuth provider GET callbacks are top-level browser navigations and
			// cannot attach the sessionStorage-backed desktop header. They render
			// only a no-mutation landing page; its POST finalization is protected by
			// the originating tab capability and capability-bound server-side state.
			callback := r.Method == http.MethodGet && (r.URL.Path == "/api/v1/auth/callback" || r.URL.Path == "/api/v1/integrations/github/callback")
			if r.Method == http.MethodOptions || !protected || callback {
				next.ServeHTTP(w, r)
				return
			}

			provided := strings.TrimSpace(r.Header.Get(desktopCapabilityHeader))
			if provided == "" && strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
				provided = strings.TrimSpace(r.URL.Query().Get(desktopCapabilityQuery))
			}
			valid := subtle.ConstantTimeCompare([]byte(provided), []byte(capability)) == 1
			if !valid && provided != "" {
				for _, validate := range additionalValidators {
					if validate != nil && validate(provided) {
						valid = true
						break
					}
				}
			}
			if !valid {
				// Unauthorized desktop responses still need CORS headers so the trusted
				// renderer can surface a useful error instead of an opaque fetch failure.
				applyCORSOriginHeaders(w, r, allowedOrigins)
				writeError(w, http.StatusUnauthorized, "desktop API capability is missing or invalid")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func isSafeRequestMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// harImportMaxFileBytes is the largest HAR (or Salesforce HAR) capture the
// importer accepts, uploaded as is or decompressed from a .zip. The limit is
// per capture: harImportMaxBodyBytes fits a baseline and a comparison capture
// at the limit, plus headroom for multipart framing and sibling form fields,
// and the HAR reader holds each file part to harImportMaxFileBytes itself.
// harSingleCaptureMaxBodyBytes fits one capture: it is the Salesforce
// importer's envelope, which converts one capture, and the HAR import's
// envelope for JSON and raw uploads, which are buffered whole rather than
// streamed.
const harImportMaxFileBytes int64 = 300 << 20

// defaultMaxRequestBodyBytes is the conservative backstop for ordinary JSON
// mutations. Routes that intentionally accept larger imports must opt in via
// accessRequirement.MaxBodyBytes; otherwise a small CRUD request must not be
// allowed to make the server parse or buffer an import-sized payload.
const (
	k6ImportMaxBodyBytes                int64 = 10 << 20
	recorderImportMaxBodyBytes          int64 = 10 << 20
	oracleReviewImportMaxBodyBytes      int64 = 10 << 20
	webAPIImportMaxBodyBytes            int64 = 20 << 20
	harImportMaxBodyBytes               int64 = 2*harImportMaxFileBytes + (1 << 20)
	harSingleCaptureMaxBodyBytes        int64 = harImportMaxFileBytes + (1 << 20)
	salesforceImportMaxBodyBytes        int64 = harSingleCaptureMaxBodyBytes
	importAssetMaxBodyBytes             int64 = 50 << 20
	jmeterImportMaxBodyBytes            int64 = 50 << 20
	enterpriseArchiveImportMaxBodyBytes int64 = 100 << 20
	// Commit payloads contain expanded JSON DSL rather than the compact source
	// upload. Multi-plan archives can legitimately grow while XML/ZIP constructs
	// are normalized, so their authenticated save routes need explicit limits
	// above the ordinary 8 MiB CRUD envelope.
	webAPIImportCommitMaxBodyBytes          int64 = 64 << 20
	jmeterImportSaveMaxBodyBytes            int64 = 128 << 20
	enterpriseArchiveImportSaveMaxBodyBytes int64 = 256 << 20
	// defaultJavaClasspathUploadMaxBytes bounds a single user-uploaded Java
	// Vuser classpath JAR (env-overridable at the handler via
	// javaClasspathUploadMaxBytes). javaClasspathUploadMaxBodyBytes is the
	// transport ceiling: the JAR cap plus multipart framing headroom, so the
	// body limiter does not truncate a valid upload before the handler's own
	// streaming cap runs.
	defaultJavaClasspathUploadMaxBytes int64 = 256 << 20
	javaClasspathUploadMaxBodyBytes    int64 = defaultJavaClasspathUploadMaxBytes + (32 << 20)
	// deviceAppUploadMaxBodyBytes is the largest app file a script may name
	// for its device cloud, plus multipart framing.
	deviceAppUploadMaxBodyBytes int64 = fileasset.MaxAppBytes + (32 << 20)
	// Bruno authorization resolves project scope from the query string without
	// pre-reading the upload. Keep the transport ceiling aligned with the
	// default compressed upload quota plus JSON/multipart framing.
	brunoImportMaxBodyBytes int64 = (256 << 20) + (16 << 20)
	// A Grafana dashboard JSON is a single document with a bounded panel count
	// (grafana.MaxPanels); it is nowhere near script-import scale.
	grafanaDashboardImportMaxBodyBytes int64 = 8 << 20
	// dataPoolCSVImportMaxBodyBytes accommodates the engine-capped user-data
	// CSV plus the bounded metadata/status/formula-guard envelope emitted by an
	// APEX export and multipart framing. Ordinary CSV remains capped at the
	// engine's fileasset.MaxBytes in the handler.
	dataPoolCSVImportMaxBodyBytes int64 = dataPoolMaxMarkedCSVBytes + (4 << 20)
	defaultMaxRequestBodyBytes    int64 = 8 << 20
	// Library bundle JSON can carry many scripts/results in one transfer. Keep
	// its historical envelope explicit rather than inheriting the CRUD default.
	libraryBundleImportMaxBodyBytes int64 = 128 << 20
	// libraryArchiveImportMaxBodyBytes accommodates the streamed result archive
	// (defaultLibraryArchiveMaxBytes, 512 MiB) plus the bundle JSON part and
	// multipart framing, so the body limiter does not truncate large archives
	// before the handler's own 512 MiB cap can run.
	libraryArchiveImportMaxBodyBytes int64 = defaultLibraryArchiveMaxBytes + (32 << 20)
)

// largeUploadReadWindow bounds how long an authenticated request on a route
// that accepts more than the ordinary request body may take to send it. The
// server's 15 s ReadTimeout covers the whole body, so a 175 MB capture pair
// arriving slower than about 12 MB/s would otherwise fail with an i/o
// timeout; the window keeps a large upload finite without holding small
// requests to it. It is granted only once the caller is authenticated
// (grantLargeUploadWindow), so an anonymous client cannot hold a connection
// past ReadTimeout by trickling a body. largeUploadWriteGrace keeps an error
// found at the end of such an upload writable.
var largeUploadReadWindow = 5 * time.Minute

// largeUploadWriteGrace is a variable only so tests can scale it down.
var largeUploadWriteGrace = 10 * time.Second

// bodyLimitMiddleware caps request body size as a defense against memory-
// exhaustion DoS on handlers that decode the body without their own limit.
func bodyLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Limit only methods that carry a body; leave GET/HEAD (incl. the
		// WebSocket upgrade, which hijacks the connection) untouched.
		if r.Body != nil && isMutatingMethod(r.Method) {
			r.Body = http.MaxBytesReader(w, r.Body, requestMaxBodyBytes(r))
		}
		next.ServeHTTP(w, r)
	})
}

// grantLargeUploadWindow extends the read deadline of a request on a
// large-upload route (one whose body limit exceeds
// defaultMaxRequestBodyBytes). The auth middlewares call it once the caller
// is authenticated and before authorization, whose project lookup may read
// the whole body; anonymous requests keep the server's ReadTimeout.
func grantLargeUploadWindow(w http.ResponseWriter, r *http.Request) {
	if r.Body != nil && isMutatingMethod(r.Method) && requestMaxBodyBytes(r) > defaultMaxRequestBodyBytes {
		extendLargeUploadDeadlines(w, r)
	}
	if isLongSyncExecutionRequest(r) {
		extendLongSyncWriteDeadline(w, r)
	}
}

// extendLargeUploadDeadlines gives a request largeUploadReadWindow to deliver
// its body, keeping a shorter deadline the caller already set. Handlers that
// then process the upload for long extend the write deadline again (see
// harImportProcessingRequest).
func extendLargeUploadDeadlines(w http.ResponseWriter, r *http.Request) {
	deadline := time.Now().Add(largeUploadReadWindow)
	if callerDeadline, ok := r.Context().Deadline(); ok && callerDeadline.Before(deadline) {
		deadline = callerDeadline
	}
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline.Add(largeUploadWriteGrace))
}

func isMultipartFormDataContentType(headerValue string) bool {
	if strings.TrimSpace(headerValue) == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(headerValue)
	if err == nil {
		return strings.EqualFold(mediaType, "multipart/form-data")
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(headerValue)), "multipart/form-data")
}

func requestMaxBodyBytes(r *http.Request) int64 {
	limit := defaultMaxRequestBodyBytes
	if r != nil && r.Method == http.MethodPost && r.URL != nil &&
		routePathTemplateMatches("/api/v1/monitoring/collectors/{id}/heartbeat", r.URL.Path) {
		return maxCollectorHeartbeatBytes
	}
	if r != nil && r.Method == http.MethodPost && r.URL != nil && strings.HasPrefix(r.URL.Path, "/internal/v1/commands/") {
		cmd := strings.TrimPrefix(r.URL.Path, "/internal/v1/commands/")
		return internalPeerCommandMaxBodyBytes(cmd)
	}
	// An explicit per-route MaxBodyBytes is authoritative — it may tighten the
	// default (most import routes) OR raise it for a route that legitimately needs
	// a larger body (e.g. streamed library archive imports up to ~512 MiB).
	// Per-route limits are code-defined constants, not attacker-controlled.
	if requirement, ok := accessRequirementForRequest(r); ok && requirement.MaxBodyBytes > 0 {
		limit = requirement.MaxBodyBytes
		multipart := isMultipartFormDataContentType(r.Header.Get("Content-Type"))
		if r.URL != nil && r.URL.Path == "/api/v1/tests/import" && multipart {
			limit = runDatasetImportRequestMaxBodyBytes()
		}
		if requirement.NonMultipartMaxBodyBytes > 0 && !multipart {
			limit = requirement.NonMultipartMaxBodyBytes
		}
	}
	return limit
}

// securityHeadersMiddleware applies baseline security response headers to every
// response (API, dashboard, and WebSocket handshakes). HSTS is only emitted on
// requests that arrived over TLS (directly or via a TLS-terminating proxy).
func securityHeadersMiddleware(next http.Handler) http.Handler {
	// The bundled dashboard loads the Inter webfont from Google Fonts; allow
	// those specific origins for stylesheet and font fetches.
	csp := "default-src 'self'; " +
		"script-src 'self' " + LightDashboardScriptCSPSource() + "; " +
		"style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; " +
		"img-src 'self' data: blob:; " +
		// Device video is played from a blob: address when the page has to
		// fetch the clip itself (the desktop workspace opened in a browser).
		"media-src 'self' blob:; " +
		"font-src 'self' data: https://fonts.gstatic.com; " +
		"connect-src 'self' ws: wss: http://127.0.0.1:* http://localhost:* ws://127.0.0.1:* ws://localhost:*; " +
		"worker-src 'self' blob:; " +
		"object-src 'none'; " +
		"base-uri 'self'; " +
		"form-action 'self'; " +
		"frame-ancestors 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", csp)
		if requestDirectOrPeerTLS(r) || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

type responseWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (rw *responseWriter) Unwrap() http.ResponseWriter { return rw.ResponseWriter }

func (rw *responseWriter) WriteHeader(code int) {
	if !rw.wrote {
		rw.status = code
		rw.wrote = true
	}
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriter) Write(b []byte) (int, error) {
	if !rw.wrote {
		rw.wrote = true
	}
	return rw.ResponseWriter.Write(b)
}

func (rw *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := rw.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("upstream ResponseWriter does not implement http.Hijacker")
	}
	return h.Hijack()
}

func (rw *responseWriter) Flush() {
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		// A flush commits the response: net/http sends the status line (200
		// unless WriteHeader set one) even when nothing was written.
		rw.wrote = true
		f.Flush()
	}
}
