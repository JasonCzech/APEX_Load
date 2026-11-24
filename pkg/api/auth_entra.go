package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
	"golang.org/x/oauth2"
)

const (
	entraSessionCookie = "apexload_entra_session"
	entraBrowserCookie = "apexload_entra_browser"
	entraStatusCookie  = "apexload_entra_status"
)

// entraCookie returns the wire name for an Entra cookie. Whenever auth cookies
// are Secure (always in production) the name carries the __Host- prefix, which
// browsers accept only for Secure, Path=/, host-only cookies: a sibling
// subdomain therefore cannot plant its own session or browser-binding cookie
// (session fixation / login CSRF). Plain-http development keeps the bare name,
// since browsers reject __Host- cookies without Secure. All Entra cookies use
// Path=/ for the same reason.
func entraCookie(settings AuthSettings, base string) string {
	if authCookieSecure(settings) {
		return "__Host-" + base
	}
	return base
}

type entraLoginStore interface {
	SaveEntraLoginAttempt(context.Context, storage.EntraLoginAttempt) error
	ConsumeEntraLoginAttempt(context.Context, string, string, int64, time.Time) (storage.EntraLoginAttempt, error)
	CompleteEntraLogin(context.Context, storage.EntraLogin) (string, error)
	ResolveEntraSession(context.Context, storage.EntraDirectory, string, time.Time) (storage.EntraSessionResult, error)
	RevokeEntraSession(context.Context, string) error
}

type entraCookieValue struct {
	Purpose string    `json:"p"`
	Value   string    `json:"v"`
	Expires time.Time `json:"e"`
}

func entraDirectory(settings AuthSettings, generation int64) storage.EntraDirectory {
	return storage.EntraDirectory{Cloud: settings.EntraCloud, TenantID: settings.EntraTenantID, ClientID: settings.ClientID, Generation: generation, GraphEnabled: settings.GraphEnabled}
}

func entraTokenHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// readEntraCookie reads and verifies the Entra cookie with base name `name`
// (wire name per entraCookie). The signed purpose stays the base name, so a
// cookie of one kind can never be replayed as another.
func readEntraCookie(r *http.Request, settings AuthSettings, secret, name string, now time.Time) string {
	cookie, err := r.Cookie(entraCookie(settings, name))
	if err != nil || len(cookie.Value) > 1024 {
		return ""
	}
	var value entraCookieValue
	if decodeSignedCookieValue(cookie.Value, secret, &value) != nil || value.Purpose != name || !now.Before(value.Expires) {
		return ""
	}
	return value.Value
}

// setEntraCookie sets the Entra cookie with base name `name`. Entra cookies are
// always Path=/ (required by the __Host- prefix); path must be "/".
func (s *Server) setEntraCookie(w http.ResponseWriter, settings AuthSettings, secret, name, value, path string, expires time.Time) error {
	if path != "/" {
		return errors.New("Entra cookies must use Path=/")
	}
	encoded, err := encodeSignedCookieValue(entraCookieValue{Purpose: name, Value: value, Expires: expires}, secret)
	if err != nil {
		return err
	}
	s.setSignedAuthCookie(w, settings, &http.Cookie{Name: entraCookie(settings, name), Value: encoded, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Expires: expires, MaxAge: maxInt(1, int(time.Until(expires).Seconds()))})
	return nil
}

func (s *Server) clearEntraCookie(w http.ResponseWriter, settings AuthSettings, name string) {
	s.clearAuthCookie(w, settings, entraCookie(settings, name), "/")
}

// clearLegacyEntraCookies removes Entra cookies a browser still holds under
// their names and paths from before the __Host- prefix: the session at "/" and
// the browser binding and callback status at "/api/v1/auth". They are
// ignored once the prefix is in use; clearing them on sign-in and sign-out just
// stops browsers sending stale values until they expire.
func (s *Server) clearLegacyEntraCookies(w http.ResponseWriter, r *http.Request, settings AuthSettings) {
	if entraCookie(settings, entraSessionCookie) == entraSessionCookie {
		return // No prefix in use, so the current names are the legacy names.
	}
	for name, path := range map[string]string{entraSessionCookie: "/", entraBrowserCookie: "/api/v1/auth", entraStatusCookie: "/api/v1/auth"} {
		if _, err := r.Cookie(name); err == nil {
			s.clearAuthCookie(w, settings, name, path)
		}
	}
}

func (s *Server) consumeEntraCallbackStatus(w http.ResponseWriter, r *http.Request, settings AuthSettings) string {
	if _, err := r.Cookie(entraCookie(settings, entraStatusCookie)); err != nil {
		return ""
	}
	s.clearEntraCookie(w, settings, entraStatusCookie)
	secret, err := authSessionSecret(settings)
	if err != nil {
		return ""
	}
	return readEntraCookie(r, settings, secret, entraStatusCookie, time.Now().UTC())
}

func (s *Server) handleEntraLogin(w http.ResponseWriter, r *http.Request, settings AuthSettings, generation int64) {
	store, ok := s.store.(entraLoginStore)
	if !ok || s.desktopMode {
		writeError(w, http.StatusServiceUnavailable, "Entra sign-in is unavailable")
		return
	}
	if !s.allowOIDCLoginAttempt(w, r, settings) {
		return
	}
	runtime, err := s.cachedOIDCRuntime(r.Context(), settings)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Microsoft sign-in is unavailable")
		return
	}
	state, err := randomToken(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not start sign-in")
		return
	}
	nonce, err := randomToken(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not start sign-in")
		return
	}
	// Reuse this browser's existing binding secret when one is still valid, so
	// two sign-ins started in the same browser (two tabs, or a repeated
	// auto-redirect) stay bound to the same browser instead of the second one
	// overwriting the cookie and invalidating the first. State and nonce remain
	// unique per attempt.
	now := time.Now().UTC()
	browser := readEntraCookie(r, settings, runtime.sessionSecret, entraBrowserCookie, now)
	if browser == "" {
		browser, err = randomToken(32)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not start sign-in")
			return
		}
	}
	verifier := oauth2.GenerateVerifier()
	expires := now.Add(oidcStateTTL)
	err = store.SaveEntraLoginAttempt(r.Context(), storage.EntraLoginAttempt{StateHash: entraTokenHash(state),
		BrowserHash: entraTokenHash(browser), Nonce: nonce, Verifier: verifier, ReturnTo: sanitizeReturnTo(r.URL.Query().Get("return_to")),
		Generation: generation, ExpiresAt: expires})
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "could not store sign-in request")
		return
	}
	if err := s.setEntraCookie(w, settings, runtime.sessionSecret, entraBrowserCookie, browser, "/", expires); err != nil {
		writeError(w, http.StatusInternalServerError, "could not start sign-in")
		return
	}
	writeAuthNavigation(w, r, runtime.oauth2Config.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)))
}

func (s *Server) handleEntraCallback(w http.ResponseWriter, r *http.Request, settings AuthSettings, generation int64) {
	store, ok := s.store.(entraLoginStore)
	if !ok || s.desktopMode {
		writeError(w, http.StatusServiceUnavailable, "Entra sign-in is unavailable")
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Entra callback requires GET")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	secret, err := authSessionSecret(settings)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "Entra sign-in is unavailable")
		return
	}
	fail := func(reason string, audit bool) {
		if audit {
			s.recordOIDCCallbackFailure(r, reason, nil)
		}
		if err := s.setEntraCookie(w, settings, secret, entraStatusCookie, reason, "/", time.Now().UTC().Add(2*time.Minute)); err != nil {
			writeError(w, http.StatusInternalServerError, "could not finish sign-in")
			return
		}
		http.Redirect(w, r, defaultOIDCReturnTo, http.StatusSeeOther)
	}
	now := time.Now().UTC()
	state := r.URL.Query().Get("state")
	browser := readEntraCookie(r, settings, secret, entraBrowserCookie, now)
	if len(state) != 43 || browser == "" {
		fail("invalid", true)
		return
	}
	attempt, err := store.ConsumeEntraLoginAttempt(r.Context(), entraTokenHash(state), entraTokenHash(browser), generation, now)
	if err != nil {
		fail("invalid", true)
		return
	}
	// The browser binding cookie is deliberately not cleared here: another
	// sign-in started in this browser may still be pending on the same binding.
	// It expires with the attempt TTL and authorizes nothing on its own; every
	// attempt it binds is single-use and consumed above.
	code := r.URL.Query().Get("code")
	if code == "" || len(code) > 16384 {
		fail("invalid", true)
		return
	}
	runtime, err := s.cachedOIDCRuntime(r.Context(), settings)
	if err != nil {
		fail("unavailable", true)
		return
	}
	token, err := runtime.exchange(r.Context(), code, oauth2.VerifierOption(attempt.Verifier))
	if err != nil {
		fail("invalid", true)
		return
	}
	raw, _ := token.Extra("id_token").(string)
	idToken, err := runtime.verifier.Verify(r.Context(), raw)
	if err != nil || subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(attempt.Nonce)) != 1 {
		fail("invalid", true)
		return
	}
	now = time.Now().UTC()
	login, err := entraVerifiedLogin(idToken, settings, generation, attempt.Sequence, now)
	if err != nil {
		fail("invalid", true)
		return
	}
	handle, err := randomToken(32)
	if err != nil {
		fail("unavailable", true)
		return
	}
	if settings.GraphEnabled {
		s.observeEntraGraphLogin(r.Context(), settings, &login)
	}
	login.SessionHash = entraTokenHash(handle)
	status, err := store.CompleteEntraLogin(r.Context(), login)
	if err != nil {
		fail("unavailable", true)
		return
	}
	if status != "active" {
		fail(status, false)
		return
	}
	if err := s.setEntraCookie(w, settings, secret, entraSessionCookie, handle, "/", login.ExpiresAt); err != nil {
		fail("unavailable", true)
		return
	}
	s.clearEntraCookie(w, settings, entraStatusCookie)
	s.clearLegacyEntraCookies(w, r, settings)
	http.Redirect(w, r, sanitizeReturnTo(attempt.ReturnTo), http.StatusSeeOther)
}

func entraVerifiedLogin(token *oidc.IDToken, settings AuthSettings, generation, sequence int64, now time.Time) (storage.EntraLogin, error) {
	var claims map[string]any
	if err := token.Claims(&claims); err != nil {
		return storage.EntraLogin{}, err
	}
	tid, oid := canonicalEntraGUID(stringClaim(claims["tid"])), canonicalEntraGUID(stringClaim(claims["oid"]))
	if tid == "" || tid != settings.EntraTenantID || oid == "" || strings.TrimSpace(token.Subject) == "" ||
		token.IssuedAt.IsZero() || token.IssuedAt.After(now.Add(time.Minute)) {
		return storage.EntraLogin{}, errors.New("invalid Entra principal claims")
	}
	// An ID token with several audiences must name this confidential client as
	// the authorized party. A v2 Entra user token normally has one audience.
	if len(token.Audience) > 1 && stringClaim(claims["azp"]) != settings.ClientID {
		return storage.EntraLogin{}, errors.New("invalid Entra authorized party")
	}
	expires := now.Add(time.Duration(settings.SessionMaxAgeSeconds) * time.Second)
	groupIDs, complete := entraClaimIDs(claims["groups"], true)
	claimNames, _ := claims["_claim_names"].(map[string]any)
	if _, overage := claimNames["groups"]; overage || claims["hasgroups"] == true {
		complete, groupIDs = false, nil
	}
	roles, rolesComplete := entraClaimIDs(claims["roles"], false)
	subject := "entra:" + tid + ":" + oid
	pinned := strings.TrimSpace(os.Getenv("APEXLOAD_BOOTSTRAP_SUBJECT"))
	return storage.EntraLogin{Directory: entraDirectory(settings, generation), UserID: uuid.NewString(),
		Subject: subject, ObjectID: oid, UPN: strings.TrimSpace(firstNonEmpty(stringClaim(claims["preferred_username"]), stringClaim(claims["upn"]))),
		Name: strings.TrimSpace(stringClaim(claims["name"])), Email: strings.TrimSpace(stringClaim(claims["email"])),
		AllowJIT:  settings.JITProvisioning != nil && *settings.JITProvisioning,
		Bootstrap: productionMode() && bootstrapAdminEnabled() && (canonicalEntraGUID(pinned) == oid || pinned == subject),
		Now:       now, ExpiresAt: expires, Observations: []storage.EntraObservation{
			{Kind: "token_group", ExternalIDs: groupIDs, Available: complete, IssuedAt: token.IssuedAt, Sequence: sequence, ExpiresAt: expires},
			{Kind: "token_app_role", ExternalIDs: roles, Available: rolesComplete, IssuedAt: token.IssuedAt, Sequence: sequence, ExpiresAt: expires},
		}}, nil
}

func entraClaimIDs(raw any, group bool) ([]string, bool) {
	if raw == nil {
		return nil, true
	}
	items, ok := raw.([]any)
	if !ok || len(items) > 200 {
		return nil, false
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		value, ok := item.(string)
		if !ok || value == "" || len(value) > 256 {
			return nil, false
		}
		if group {
			value = canonicalEntraGUID(value)
			if value == "" {
				return nil, false
			}
		}
		out = append(out, value)
	}
	return out, true
}

func resolveEntraSession(r *http.Request, settings AuthSettings, generation int64, store any) (storage.EntraSessionResult, string, error) {
	authority, ok := store.(entraLoginStore)
	if !ok {
		return storage.EntraSessionResult{}, "", errors.New("Entra session storage unavailable")
	}
	secret, err := authSessionSecret(settings)
	if err != nil {
		return storage.EntraSessionResult{}, "", err
	}
	now := time.Now().UTC()
	value := readEntraCookie(r, settings, secret, entraSessionCookie, now)
	if value == "" {
		status := "missing"
		if _, err := r.Cookie(entraCookie(settings, entraSessionCookie)); err == nil {
			status = "invalid"
		}
		return storage.EntraSessionResult{Status: status}, "", nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), defaultCacheWriteTimeout)
	defer cancel()
	resolution, err := authority.ResolveEntraSession(ctx, entraDirectory(settings, generation), entraTokenHash(value), now)
	return resolution, value, err
}

func authenticatedEntraUser(result storage.EntraSessionResult) *AuthenticatedUser {
	if result.User == nil {
		return nil
	}
	user := authenticatedUserFromStoredUser(result.User)
	user.EntraIdentity, user.SessionScoped = true, true
	user.SessionEpoch, user.SessionExpiresAt = result.User.SessionEpoch, result.ExpiresAt
	return user
}

func (s *Server) handleEntraLogout(w http.ResponseWriter, r *http.Request, settings AuthSettings) {
	store, ok := s.store.(entraLoginStore)
	secret, err := authSessionSecret(settings)
	if !ok || err != nil {
		writeError(w, http.StatusServiceUnavailable, "Entra sign-out is unavailable")
		return
	}
	handle := readEntraCookie(r, settings, secret, entraSessionCookie, time.Now().UTC())
	if handle == "" {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	csrfIdentity := &AuthenticatedUser{Subject: "entra-session:" + entraTokenHash(handle)}
	if err := validateOIDCLogoutCSRFToken(r, csrfIdentity, settings); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if err := store.RevokeEntraSession(r.Context(), entraTokenHash(handle)); err != nil {
		writeError(w, http.StatusServiceUnavailable, "could not revoke Entra session")
		return
	}
	s.clearEntraCookie(w, settings, entraSessionCookie)
	s.clearEntraCookie(w, settings, entraBrowserCookie)
	s.clearEntraCookie(w, settings, entraStatusCookie)
	s.clearLegacyEntraCookies(w, r, settings)
	s.recordAuditEvent(r, "auth.oidc.logout", "success", "auth_session", "", "", nil)
	destination := "/?signed_out=1"
	if settings.SingleSignOut != nil && *settings.SingleSignOut {
		if runtime, err := s.cachedOIDCRuntime(r.Context(), settings); err == nil && runtime.logoutURL != "" {
			target, _ := url.Parse(runtime.logoutURL)
			query := target.Query()
			query.Set("post_logout_redirect_uri", settings.LogoutURL)
			target.RawQuery = query.Encode()
			destination = target.String()
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, AuthLogoutResponse{RedirectURL: destination})
}

func validateEntraProviderEndpoint(cloud, raw string) error {
	target, err := entraRedirectURL(raw)
	if err != nil || target.Port() != "" {
		return errors.New("Entra endpoint must use the configured Microsoft cloud")
	}
	host := strings.ToLower(target.Hostname())
	if host != entraAuthorityHost(cloud) && !(cloud == "china" && host == "login.chinacloudapi.cn") {
		return errors.New("Entra endpoint must use the configured Microsoft cloud")
	}
	return nil
}

func (s *Server) revalidateEntraRequest(r *http.Request, settings AuthSettings) (*AuthenticatedUser, error) {
	durable, generation, err := resolveEntraAuthority(r.Context(), settings, s.store)
	if err != nil || !isEntraAuth(durable) {
		return nil, err
	}
	result, _, err := resolveEntraSession(r, durable, generation, s.store)
	return authenticatedEntraUser(result), err
}
