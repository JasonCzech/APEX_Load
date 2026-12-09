package api

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// websocketAuthorizer snapshots the authenticated transport identity and
// returns a cheap periodic revalidation closure. Long-lived sockets otherwise
// outlive user disablement, session epoch changes, project-role removal, API-key
// rotation, and credential expiry.
func (s *Server) websocketAuthorizer(r *http.Request, projectID string) func() bool {
	authorize := s.websocketScopedAuthorizer(r)
	return func() bool { return authorize(projectID, false) }
}

// websocketScopedAuthorizer revalidates the transport identity against the
// event's project. Debugger events carry raw session data and require editor
// access even on a global viewer socket.
func (s *Server) websocketScopedAuthorizer(r *http.Request) func(string, bool) bool {
	authorize := s.websocketBoundedScopedAuthorizer(r)
	return func(projectID string, requireEditor bool) bool {
		return authorize(context.Background(), projectID, requireEditor, requireEditor)
	}
}

// Entra deliveries recheck the durable session and grants. Hosted legacy
// sessions also check for an Entra cutover before sending the next frame.
func (s *Server) websocketDeliveryAuthorizer(r *http.Request, projectID string, authorize func(context.Context, string, bool, bool) bool) func(context.Context) bool {
	var detailedAuthorize func(context.Context, string, bool, bool) (bool, bool)
	if authorize != nil {
		detailedAuthorize = func(ctx context.Context, proj string, requireEditor, bounded bool) (bool, bool) {
			return authorize(ctx, proj, requireEditor, bounded), false
		}
	}
	detailed := s.websocketDeliveryAuthorizerDetailed(r, projectID, detailedAuthorize)
	if detailed == nil {
		return nil
	}
	return func(ctx context.Context) bool {
		ok, _ := detailed(ctx)
		return ok
	}
}

func (s *Server) websocketDeliveryAuthorizerDetailed(r *http.Request, projectID string, authorize func(context.Context, string, bool, bool) (bool, bool)) func(context.Context) (bool, bool) {
	user, _ := AuthenticatedUserFromContext(r.Context())
	if user == nil {
		return nil
	}
	if user.EntraIdentity {
		if authorize == nil {
			return nil
		}
		return func(ctx context.Context) (bool, bool) { return authorize(ctx, projectID, false, true) }
	}
	generation, admitted := r.Context().Value(entraGenerationContextKey{}).(int64)
	store, supported := s.store.(entraAuthorityStore)
	if !productionMode() || !admitted || !supported {
		return nil
	}
	return func(parent context.Context) (bool, bool) {
		ctx, cancel := websocketDeliveryAuthContext(parent, true)
		defer cancel()
		_, currentGeneration, err := store.EntraAuthority(ctx)
		if err != nil || ctx.Err() != nil {
			return false, true
		}
		return currentGeneration == generation, false
	}
}

func isTransientWSStoreAuthError(ctx context.Context, err error) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return err != nil && !errors.Is(err, sql.ErrNoRows)
}

// websocketBoundedScopedAuthorizer also supports a bounded viewer-level check
// before the HTTP upgrade, when the original request can still be canceled.
func (s *Server) websocketBoundedScopedAuthorizer(r *http.Request) func(context.Context, string, bool, bool) bool {
	detailed := s.websocketBoundedScopedAuthorizerDetailed(r)
	return func(ctx context.Context, projectID string, requireEditor, bounded bool) bool {
		ok, _ := detailed(ctx, projectID, requireEditor, bounded)
		return ok
	}
}

func (s *Server) websocketBoundedScopedAuthorizerDetailed(r *http.Request) func(context.Context, string, bool, bool) (bool, bool) {
	if s == nil || r == nil {
		return func(context.Context, string, bool, bool) (bool, bool) { return false, false }
	}
	settings, admitted := r.Context().Value(websocketAuthSettingsContextKey{}).(AuthSettings)
	if !admitted {
		settings = s.authSettingsForRequest()
	}
	generation, generationAdmitted := r.Context().Value(entraGenerationContextKey{}).(int64)
	// A connection is authenticated under the settings active at upgrade. A
	// live provider change must not let that old identity (or an old bypass
	// socket) receive credentials under the replacement provider. Once a change
	// has been observed, the old socket stays revoked even if settings revert.
	var settingsRevoked atomic.Bool
	settingsCurrent := func(ctx context.Context, bounded bool) (bool, bool) {
		if settingsRevoked.Load() {
			return false, false
		}
		var current AuthSettings
		if bounded {
			var err error
			current, err = s.websocketDurableAuthSettingsContext(ctx)
			if err != nil {
				// Do not disclose raw debugger data while the authority cannot be
				// read. A transient failure may recover without revoking the socket.
				return false, true
			}
		} else {
			current = s.authSettingsForRequest()
		}
		if productionMode() {
			durable, currentGeneration, err := resolveEntraAuthority(ctx, current, s.store)
			if err != nil {
				return false, true
			}
			if generationAdmitted && currentGeneration != generation {
				settingsRevoked.Store(true)
				return false, false
			}
			current = durable
		}

		if !reflect.DeepEqual(settings, current) {
			settingsRevoked.Store(true)
			return false, false
		}
		return true, false
	}
	if resolution, _, ok := devPreviewResolutionForRequest(settings, r); ok {
		return func(parent context.Context, projectID string, requireEditor, bounded bool) (bool, bool) {
			ctx, cancel := websocketDeliveryAuthContext(parent, bounded)
			defer cancel()
			if ok, transient := settingsCurrent(ctx, bounded); !ok {
				return false, transient
			}
			allowed, roleErr := websocketUserProjectRoleChecked(s.store, resolution.User, projectID, requireEditor)
			if ctx.Err() != nil {
				return false, true
			}
			if !allowed && roleErr != nil {
				return false, isTransientWSStoreAuthError(ctx, roleErr)
			}
			return allowed, false
		}
	}
	if isAuthBypassMode(settings.Mode) {
		return func(parent context.Context, _ string, _, bounded bool) (bool, bool) {
			ctx, cancel := websocketDeliveryAuthContext(parent, bounded)
			defer cancel()
			if ok, transient := settingsCurrent(ctx, bounded); !ok {
				return false, transient
			}
			if ctx.Err() != nil {
				return false, true
			}
			return true, false
		}
	}
	user, _ := AuthenticatedUserFromContext(r.Context())
	account, _ := AuthenticatedServiceAccountFromContext(r.Context())
	if user == nil {
		return func(context.Context, string, bool, bool) (bool, bool) { return false, false }
	}

	if user.EntraIdentity {
		return func(parent context.Context, projectID string, requireEditor, bounded bool) (bool, bool) {
			ctx, cancel := websocketDeliveryAuthContext(parent, bounded)
			defer cancel()
			current, err := s.revalidateEntraRequest(r.WithContext(ctx), settings)
			if err != nil {
				if isTransientWSStoreAuthError(ctx, nil) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
					return false, true
				}
				return false, false
			}
			if current == nil || current.ID != user.ID {
				return false, false
			}
			store := s.store
			if bounded && store != nil {
				authority, ok := store.(browserResourceContextAuthStore)
				if !ok {
					return false, false
				}
				store = &browserResourceFinalAuthStore{Store: store, ctx: ctx, authority: authority}
			}
			allowed, roleErr := websocketUserProjectRoleChecked(store, current, projectID, requireEditor)
			if ctx.Err() != nil {
				return false, true
			}
			if !allowed && roleErr != nil {
				return false, isTransientWSStoreAuthError(ctx, roleErr)
			}
			return allowed, false
		}
	}

	snapshot := *user
	initialKeyHash := ""
	localSessionHash := ""
	localSessionGeneration := ""
	if account != nil && s.store != nil {
		var stored *storage.ServiceAccount
		var err, ctxErr error
		if store, ok := s.store.(browserResourceContextAuthStore); ok {
			ctx, cancel := context.WithTimeout(r.Context(), defaultCacheWriteTimeout)
			stored, err = store.GetServiceAccountContext(ctx, account.ID)
			ctxErr = ctx.Err()
			cancel()
		} else {
			// Compatibility for legacy stores on ordinary streams. Raw debugger
			// delivery independently requires the contextual authority surface.
			stored, err = s.store.GetServiceAccount(account.ID)
		}
		if err != nil || ctxErr != nil || stored == nil {
			return func(context.Context, string, bool, bool) (bool, bool) { return false, false }
		}
		// Bind this socket to the credential that authenticated its transport.
		// Rotation can occur between middleware admission and this snapshot.
		presented := extractAPIKey(r)
		if strings.TrimSpace(presented) == "" {
			return func(context.Context, string, bool, bool) (bool, bool) { return false, false }
		}
		initialKeyHash = hashAPIKey(presented)
		if subtle.ConstantTimeCompare([]byte(stored.KeyHash), []byte(initialKeyHash)) != 1 {
			return func(context.Context, string, bool, bool) (bool, bool) { return false, false }
		}
	} else if settings.Mode == authModeLocal && snapshot.SessionScoped {
		cookie, err := r.Cookie(localSessionCookieName)
		if err != nil || strings.TrimSpace(cookie.Value) == "" {
			return func(context.Context, string, bool, bool) (bool, bool) { return false, false }
		}
		var generation string
		var ctxErr error
		if localStore, ok := s.store.(browserResourceContextAuthStore); ok {
			ctx, cancel := context.WithTimeout(r.Context(), defaultCacheWriteTimeout)
			generation, err = localStore.GetLocalAuthGenerationContext(ctx)
			ctxErr = ctx.Err()
			cancel()
		} else if localStore, ok := s.store.(localAuthStore); ok {
			generation, err = localStore.GetLocalAuthGeneration()
		} else {
			return func(context.Context, string, bool, bool) (bool, bool) { return false, false }
		}
		expectedGeneration := s.activeLocalAuthGeneration()
		if err != nil || ctxErr != nil || strings.TrimSpace(generation) == "" || strings.TrimSpace(expectedGeneration) == "" ||
			subtle.ConstantTimeCompare([]byte(generation), []byte(expectedGeneration)) != 1 {
			return func(context.Context, string, bool, bool) (bool, bool) { return false, false }
		}
		localSessionGeneration = expectedGeneration
		localSessionHash = localSessionTokenHashForGeneration(generation, cookie.Value)
	}

	return func(parent context.Context, projectID string, requireEditor, bounded bool) (bool, bool) {
		ctx, cancel := websocketDeliveryAuthContext(parent, bounded)
		defer cancel()
		if ok, transient := settingsCurrent(ctx, bounded); !ok {
			return false, transient
		}
		store := s.store
		if bounded && store != nil {
			authority, ok := store.(browserResourceContextAuthStore)
			if !ok {
				return false, false
			}
			local, _ := store.(localAuthStore)
			store = &browserResourceFinalAuthStore{Store: store, localAuthStore: local, ctx: ctx, authority: authority}
		}
		now := time.Now().UTC()
		if snapshot.SessionScoped && !snapshot.SessionExpiresAt.IsZero() && !now.Before(snapshot.SessionExpiresAt) {
			return false, false
		}

		current := &snapshot
		var accountExpiresAt *time.Time
		var localSessionExpiresAt time.Time
		if store != nil && account != nil {
			stored, err := store.GetServiceAccount(account.ID)
			if err != nil {
				return false, isTransientWSStoreAuthError(ctx, err)
			}
			if stored == nil || !stored.Active || (stored.ExpiresAt != nil && !now.Before(stored.ExpiresAt.UTC())) {
				return false, false
			}
			if initialKeyHash == "" || subtle.ConstantTimeCompare([]byte(stored.KeyHash), []byte(initialKeyHash)) != 1 {
				return false, false
			}
			accountExpiresAt = stored.ExpiresAt
			currentAccount := &AuthenticatedServiceAccount{
				ID:          stored.ID,
				Name:        stored.Name,
				Description: stored.Description,
				Scopes:      normalizeAuthenticatedServiceAccountScopes(stored.Scopes),
			}
			if !serviceAccountAllowsRequest(currentAccount, r) {
				return false, false
			}
			current = authenticatedUserFromServiceAccount(stored)
		} else if store != nil && strings.TrimSpace(snapshot.Subject) != "" && strings.TrimSpace(snapshot.ID) == "" && !productionMode() &&
			((settings.Mode == authModeTrustedHeaders && !snapshot.SessionScoped) ||
				(settings.Mode == authModeOIDC && snapshot.SessionScoped && !snapshot.SessionExpiresAt.IsZero())) {
			// Development bootstrap permits an upstream identity only while the
			// local user store is empty. A signed OIDC session also needs a real
			// expiry, checked above. Recheck the empty store on every delivery so
			// onboarding closes the bootstrap window immediately.
			if bounded {
				presence, ok := s.store.(interface {
					HasUsersContext(context.Context) (bool, error)
				})
				if !ok {
					return false, false
				}
				hasUsers, err := presence.HasUsersContext(ctx)
				if err != nil {
					return false, isTransientWSStoreAuthError(ctx, err)
				}
				if hasUsers {
					return false, false
				}
			} else {
				users, err := store.ListUsers(storage.UserFilter{Limit: 1})
				if err != nil {
					return false, isTransientWSStoreAuthError(ctx, err)
				}
				if len(users) != 0 {
					return false, false
				}
			}
		} else if store != nil && strings.TrimSpace(snapshot.Subject) != "" {
			stored, err := store.GetUserBySubject(snapshot.Subject)
			if err != nil {
				return false, isTransientWSStoreAuthError(ctx, err)
			}
			if stored == nil || !stored.Active {
				return false, false
			}
			// Subjects can be renamed and reused. An existing connection belongs
			// to the original durable identity, never its subject's replacement.
			if strings.TrimSpace(snapshot.ID) == "" || strings.TrimSpace(stored.ID) != strings.TrimSpace(snapshot.ID) {
				return false, false
			}
			if snapshot.SessionScoped && snapshot.SessionEpoch < stored.SessionEpoch {
				return false, false
			}
			current = authenticatedUserFromStoredUser(stored)
			current.LocalScopeBoundViewer = snapshot.LocalScopeBoundViewer
		}
		if localSessionHash != "" {
			localStore := store.(localAuthStore)
			session, err := localStore.GetLocalAuthSessionByTokenHashForGeneration(localSessionGeneration, localSessionHash)
			if err != nil {
				return false, isTransientWSStoreAuthError(ctx, err)
			}
			if session == nil || !now.Before(session.ExpiresAt.UTC()) {
				return false, false
			}
			if strings.TrimSpace(session.UserID) != strings.TrimSpace(snapshot.ID) || session.SessionEpoch != snapshot.SessionEpoch {
				return false, false
			}
			localSessionExpiresAt = session.ExpiresAt
		}

		allowed, roleErr := websocketUserProjectRoleChecked(store, current, projectID, requireEditor)
		// Store and parent-scope lookups may have taken most of the deadline.
		// Do not authorize on an expiry observed before those reads completed.
		now = time.Now().UTC()
		if (snapshot.SessionScoped && !snapshot.SessionExpiresAt.IsZero() && !now.Before(snapshot.SessionExpiresAt)) ||
			(accountExpiresAt != nil && !now.Before(accountExpiresAt.UTC())) ||
			(!localSessionExpiresAt.IsZero() && !now.Before(localSessionExpiresAt.UTC())) {
			return false, false
		}
		if ctx.Err() != nil {
			return false, true
		}
		if !allowed && roleErr != nil {
			return false, isTransientWSStoreAuthError(ctx, roleErr)
		}
		return allowed, false
	}
}

// Legacy stores can retain their established ordinary WebSocket behavior, but
// cannot pass the separate bounded checks for raw debugger events.
func (s *Server) websocketSupportsBoundedAuth() bool {
	if s.runner != nil && s.runner.settingsStore != nil {
		if _, ok := s.runner.settingsStore.(contextualSettingsPersistence); !ok {
			return false
		}
	}
	if s.store != nil {
		if _, ok := s.store.(browserResourceContextAuthStore); !ok {
			return false
		}
		if _, ok := s.store.(interface {
			HasUsersContext(context.Context) (bool, error)
		}); !ok {
			return false
		}
	}
	return true
}

func websocketDeliveryAuthContext(parent context.Context, bounded bool) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if bounded {
		return context.WithTimeout(parent, defaultCacheWriteTimeout)
	}
	return parent, func() {}
}

// websocketDurableAuthSettings bypasses the regular settings refresh throttle
// for raw debugger messages. A failed or uncancellable shared-store read must
// not authorize disclosure using a stale replica's settings cache.
func (s *Server) websocketDurableAuthSettings(parent context.Context) (AuthSettings, error) {
	ctx, cancel := context.WithTimeout(parent, defaultCacheWriteTimeout)
	defer cancel()
	return s.websocketDurableAuthSettingsContext(ctx)
}

func (s *Server) websocketDurableAuthSettingsContext(ctx context.Context) (AuthSettings, error) {
	if s.runner == nil {
		return normalizeAuthSettings(AuthSettings{}), nil
	}
	if s.runner.settingsStore == nil {
		// An in-memory runner has no durable read; avoid an unbounded lock wait
		// if a concurrent settings update is stalled.
		for !s.runner.mu.TryRLock() {
			timer := time.NewTimer(time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return AuthSettings{}, ctx.Err()
			case <-timer.C:
			}
		}
		settings := normalizeAuthSettings(s.runner.settings.Auth)
		s.runner.mu.RUnlock()
		return s.authSettingsForRuntime(settings), nil
	}
	store, ok := s.runner.settingsStore.(contextualSettingsPersistence)
	if !ok {
		return AuthSettings{}, errors.New("settings store cannot perform a bounded read")
	}
	raw, err := store.GetSettingContext(ctx, systemSettingsStoreKey)
	if err != nil || ctx.Err() != nil {
		if err == nil {
			err = ctx.Err()
		}
		return AuthSettings{}, err
	}
	persisted := defaultSystemSettings(s.runner.defaultMaxTests)
	if strings.TrimSpace(raw) != "" {
		var err error
		persisted, err = systemSettingsFromStoredValue(raw, persisted)
		if err != nil {
			return AuthSettings{}, err
		}
	}
	if err := validateSystemSettings(persisted); err != nil {
		return AuthSettings{}, err
	}
	if err := ctx.Err(); err != nil {
		return AuthSettings{}, err
	}
	return s.authSettingsForRuntime(persisted.Auth), nil
}

func websocketUserProjectRoleChecked(store storage.Store, user *AuthenticatedUser, projectID string, requireEditor bool) (bool, error) {
	if requireEditor {
		return websocketUserCanEditProjectChecked(store, user, projectID)
	}
	return websocketUserCanViewProjectChecked(store, user, projectID)
}

func (s *Server) websocketUserCanEditProject(user *AuthenticatedUser, projectID string) bool {
	return websocketUserCanEditProject(s.store, user, projectID)
}

func websocketUserCanEditProject(store storage.Store, user *AuthenticatedUser, projectID string) bool {
	allowed, _ := websocketUserCanEditProjectChecked(store, user, projectID)
	return allowed
}

func websocketUserCanEditProjectChecked(store storage.Store, user *AuthenticatedUser, projectID string) (bool, error) {
	if user == nil {
		return false, nil
	}
	if user.hasGlobalRole(RoleEditor, RoleProjectAdmin, RoleSystemAdmin) {
		return true, nil
	}
	if strings.TrimSpace(projectID) == "" {
		return false, nil
	}
	_, ok, err := userProjectRoleGrantSourceChecked(store, user, projectID, RoleEditor, RoleProjectAdmin)
	return ok, err
}

func (s *Server) websocketUserCanViewProject(user *AuthenticatedUser, projectID string) bool {
	return websocketUserCanViewProject(s.store, user, projectID)
}

func websocketUserCanViewProject(store storage.Store, user *AuthenticatedUser, projectID string) bool {
	allowed, _ := websocketUserCanViewProjectChecked(store, user, projectID)
	return allowed
}

func websocketUserCanViewProjectChecked(store storage.Store, user *AuthenticatedUser, projectID string) (bool, error) {
	if user == nil {
		return false, nil
	}
	// Local Test Login's baseline viewer is scope-bound, just as it is for HTTP
	// resource routes. Established providers retain genuinely global viewers.
	if user.hasGlobalRole(RoleEditor, RoleProjectAdmin, RoleSystemAdmin) || (user.hasGlobalRole(RoleViewer) && !user.LocalScopeBoundViewer) {
		return true, nil
	}
	if strings.TrimSpace(projectID) == "" {
		return false, nil
	}
	_, ok, err := userProjectRoleGrantSourceChecked(store, user, projectID, RoleViewer, RoleEditor, RoleProjectAdmin)
	return ok, err
}

// Compile-time documentation of the store surface used by websocket
// revalidation. storage.Store already supplies these methods; keeping the
// assertion close to the feature makes accidental interface erosion obvious.
var _ interface {
	GetUserBySubject(string) (*storage.User, error)
	GetServiceAccount(string) (*storage.ServiceAccount, error)
} = (storage.Store)(nil)
