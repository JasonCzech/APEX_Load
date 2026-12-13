package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
)

const authProviderEntra = "entra"
const entraDefaultSessionSeconds = 8 * 60 * 60
const entraClientSecretEnv = "APEXLOAD_ENTRA_CLIENT_SECRET"

func canonicalEntraGUID(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	id, err := uuid.Parse(value)
	if err != nil || id == uuid.Nil || id.String() != value {
		return ""
	}
	return value
}

func isEntraAuth(settings AuthSettings) bool {
	return settings.Mode == authModeOIDC && settings.Provider == authProviderEntra
}

func normalizeEntraSettings(settings *AuthSettings) {
	settings.Provider = strings.ToLower(strings.TrimSpace(settings.Provider))
	if !isEntraAuth(*settings) {
		return
	}
	settings.ProviderName = "Microsoft Entra ID"
	settings.EntraTenantID = strings.ToLower(strings.TrimSpace(settings.EntraTenantID))
	settings.ClientID = strings.ToLower(strings.TrimSpace(settings.ClientID))
	settings.EntraCloud = strings.ToLower(strings.TrimSpace(settings.EntraCloud))
	if settings.EntraCloud == "" {
		settings.EntraCloud = "public"
	}
	settings.IssuerURL = ""
	if host := entraAuthorityHost(settings.EntraCloud); host != "" {
		settings.IssuerURL = "https://" + host + "/" + settings.EntraTenantID + "/v2.0"
	}
	settings.Scopes = []string{"openid", "profile", "email"}
	if settings.ClientSecretEnvVar == "" {
		settings.ClientSecretEnvVar = entraClientSecretEnv
	}
	if settings.SessionMaxAgeSeconds == 0 {
		settings.SessionMaxAgeSeconds = entraDefaultSessionSeconds
	}
	if settings.JITProvisioning == nil {
		value := true
		settings.JITProvisioning = &value
	}
	if settings.SingleSignOut == nil {
		value := true
		settings.SingleSignOut = &value
	}
	normalizeEntraGraphSettings(settings)
}

func entraAuthorityHost(cloud string) string {
	switch cloud {
	case "public":
		return "login.microsoftonline.com"
	case "usgov":
		return "login.microsoftonline.us"
	case "china":
		return "login.partner.microsoftonline.cn"
	default:
		return ""
	}
}

func validateEntraSettings(settings AuthSettings) error {
	if canonicalEntraGUID(settings.EntraTenantID) == "" || canonicalEntraGUID(settings.ClientID) == "" {
		return errors.New("Entra tenant and client IDs must be GUIDs")
	}
	if entraAuthorityHost(settings.EntraCloud) == "" {
		return errors.New("auth.entra_cloud must be public, usgov, or china")
	}
	if settings.SessionMaxAgeSeconds < 1 || settings.SessionMaxAgeSeconds > int(oidcSessionTTL.Seconds()) {
		return errors.New("auth.session_max_age_seconds must be between 1 and 43200")
	}
	callback, err := entraRedirectURL(settings.RedirectURL)
	if err != nil || callback.Path != oidcCallbackPath || callback.EscapedPath() != oidcCallbackPath || callback.RawQuery != "" || callback.ForceQuery {
		return errors.New("Entra callback must be an HTTPS URL ending in /api/v1/auth/callback")
	}
	logout, err := entraRedirectURL(settings.LogoutURL)
	if err != nil || !entraSameHTTPSHost(logout.Host, callback.Host) || logout.Path != "/" ||
		len(logout.Query()) != 1 || len(logout.Query()["signed_out"]) != 1 || logout.Query().Get("signed_out") != "1" {
		return errors.New("Entra logout return must be an HTTPS dashboard URL on the callback origin with ?signed_out=1")
	}
	return validateEntraGraphSettings(settings)
}

func entraRedirectURL(value string) (*url.URL, error) {
	target, err := url.Parse(value)
	if err != nil || target.Scheme != "https" || target.Hostname() == "" || target.User != nil || target.Fragment != "" || target.Opaque != "" {
		return nil, errors.New("invalid Entra redirect URL")
	}
	return target, nil
}

func entraSameHTTPSHost(left, right string) bool {
	return strings.EqualFold(strings.TrimSuffix(left, ":443"), strings.TrimSuffix(right, ":443"))
}

type entraAuthorityStore interface {
	EntraAuthority(context.Context) (string, int64, error)
}

// entraAuthorityReadError is the store's failure to read the durable Entra
// authority, as resolveEntraAuthority returns it (its message and chain kept),
// told apart from the authority's own answers (not activated, reset).
type entraAuthorityReadError struct{ error }

func (e entraAuthorityReadError) Unwrap() error { return e.error }

// resolveEntraAuthority uses durable settings for hosted auth. It also
// prevents a stale replica from serving its previous interactive provider.
func resolveEntraAuthority(ctx context.Context, settings AuthSettings, store any) (AuthSettings, int64, error) {
	authority, ok := store.(entraAuthorityStore)
	if !ok {
		if isEntraAuth(settings) {
			return settings, 0, errors.New("Entra authentication storage is unavailable")
		}
		return settings, 0, nil
	}
	ctx, cancel := context.WithTimeout(ctx, defaultCacheWriteTimeout)
	defer cancel()
	raw, generation, err := authority.EntraAuthority(ctx)
	if err != nil {
		return settings, generation, entraAuthorityReadError{err}
	}
	if generation == 0 {
		if isEntraAuth(settings) {
			err = errors.New("Entra authentication has not been activated")
		}
		return settings, generation, err
	}
	var durable AuthSettings
	if err := json.Unmarshal([]byte(raw), &durable); err != nil {
		return settings, 0, err
	}
	durable = normalizeAuthSettings(durable)
	// A previous Entra activation still supplies the generation for governed
	// writes. Between legacy modes, the controller's restart gate determines
	// whether Local Test Login is active.
	if !productionMode() && !isEntraAuth(durable) && !isEntraAuth(settings) &&
		(settings.Mode == authModeLocal || durable.Mode == authModeLocal) {
		return settings, generation, nil
	}
	if productionMode() && isAuthBypassMode(durable.Mode) {
		return settings, generation, errors.New("durable authentication settings were reset")
	}
	return durable, generation, nil
}

type entraSeedStore interface {
	GetSettingContext(context.Context, string) (string, error)
	EntraSettingsSeeded(context.Context) (bool, error)
	SeedEntraSettings(context.Context, string, string, *storage.DirectoryRoleMapping, *storage.AuditEvent) (bool, error)
}

func (s *Server) seedEntraSettings(ctx context.Context) error {
	tenant := strings.TrimSpace(os.Getenv("APEXLOAD_ENTRA_TENANT_ID"))
	client := strings.TrimSpace(os.Getenv("APEXLOAD_ENTRA_CLIENT_ID"))
	redirect := strings.TrimSpace(os.Getenv("APEXLOAD_ENTRA_REDIRECT_URL"))
	logout := strings.TrimSpace(os.Getenv("APEXLOAD_ENTRA_LOGOUT_URL"))
	cloud := strings.TrimSpace(os.Getenv("APEXLOAD_ENTRA_CLOUD"))
	adminGroup := strings.TrimSpace(os.Getenv("APEXLOAD_ENTRA_ADMIN_GROUP_ID"))
	if tenant == "" && client == "" && redirect == "" && logout == "" && cloud == "" && adminGroup == "" {
		return nil
	}
	store, ok := s.store.(entraSeedStore)
	if !ok {
		return errors.New("Entra initialization requires durable storage")
	}
	raw, err := store.GetSettingContext(ctx, systemSettingsStoreKey)
	if err != nil {
		return err
	}
	settings := defaultSystemSettings(s.runner.defaultMaxTests)
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &settings); err != nil {
			return err
		}
		settings = normalizeLoadedSystemSettings(settings, raw, s.runner.defaultMaxTests)
	}
	if !reflect.DeepEqual(normalizeAuthSettings(settings.Auth), normalizeAuthSettings(defaultAuthSettings())) {
		return nil
	}
	seeded, err := store.EntraSettingsSeeded(ctx)
	if err != nil || seeded {
		return err
	}
	next := settings.Auth
	next.Mode = authModeOIDC
	next.Provider = authProviderEntra
	next.EntraTenantID, next.ClientID, next.EntraCloud = tenant, client, cloud
	next.RedirectURL, next.LogoutURL = redirect, logout
	settings.Auth = normalizeAuthSettings(next)
	if err := validateAuthSettings(settings.Auth); err != nil {
		return fmt.Errorf("initialize Entra settings: %w", err)
	}
	if err := validateEntraStartupSecrets(settings.Auth); err != nil {
		return err
	}
	var mapping *storage.DirectoryRoleMapping
	if adminGroup != "" {
		externalID := canonicalEntraGUID(adminGroup)
		if externalID == "" {
			return errors.New("APEXLOAD_ENTRA_ADMIN_GROUP_ID must be a GUID")
		}
		mapping = &storage.DirectoryRoleMapping{
			ID: uuid.NewString(), Cloud: settings.Auth.EntraCloud, TenantID: settings.Auth.EntraTenantID,
			SourceType: "group", ExternalID: externalID, DisplayName: "Initial Entra administrators",
			Grants: []storage.DirectoryRoleGrant{{ID: uuid.NewString(), ScopeType: "global", Role: RoleSystemAdmin}},
		}
	}
	settings.Revision, err = newSystemSettingsRevision()
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	audit := &storage.AuditEvent{ID: uuid.NewString(), Action: "auth.settings.seeded_from_env", ActorType: "system",
		ResourceType: "system_settings", ResourceID: "global", Status: "success", CreatedAt: time.Now().UTC()}
	if mapping != nil {
		audit.Details = map[string]any{"initial_admin_mapping_id": mapping.ID}
	}
	_, err = store.SeedEntraSettings(ctx, raw, string(encoded), mapping, audit)
	return err
}

type entraProfileRepairStore interface {
	RepairEntraProfilePlaceholders(context.Context) (int64, error)
}

// repairEntraProfilePlaceholders clears "<nil>" profile values an earlier
// release stored for absent optional claims. Best-effort: a failure is logged
// and never blocks startup, and sign-in self-heals the same columns.
func (s *Server) repairEntraProfilePlaceholders(ctx context.Context) {
	store, ok := s.store.(entraProfileRepairStore)
	if !ok {
		return
	}
	repaired, err := store.RepairEntraProfilePlaceholders(ctx)
	if err != nil {
		slog.Warn("failed to repair Entra user profile placeholders", "error", err)
		return
	}
	if repaired > 0 {
		slog.Info("repaired Entra user profile placeholders", "columns_cleared", repaired)
	}
}

func validateEntraStartupSecrets(settings AuthSettings) error {
	if strings.TrimSpace(os.Getenv(settings.ClientSecretEnvVar)) == "" {
		return fmt.Errorf("Entra client secret environment variable %q is required", settings.ClientSecretEnvVar)
	}
	_, err := authSessionSecret(settings)
	return err
}

func buildEntraDiagnosticsChecks(r *http.Request, settings AuthSettings, store storage.Store) []AuthDiagnosticsCheck {
	check := AuthDiagnosticsCheck{ID: "entra_admin_access", Label: "Interactive administrators", Status: "warn",
		Summary: "No reachable interactive administrator is recorded."}
	if store != nil {
		count, err := store.CountActiveGlobalRoleHolders(RoleSystemAdmin)
		switch {
		case err != nil:
			check.Summary = "Administrator access could not be counted."
		case count > 0:
			check.Status = "pass"
			check.Summary = fmt.Sprintf("%d interactive administrators have current access.", count)
		}
	}
	checks := []AuthDiagnosticsCheck{check}
	settings, generation, err := resolveEntraAuthority(r.Context(), settings, store)
	if err != nil {
		return checks
	}
	session, _, err := resolveEntraSession(r, settings, generation, store)
	if err == nil && session.User != nil {
		checks = append(checks, AuthDiagnosticsCheck{ID: "current_session", Label: "Current session", Status: "pass", Summary: "The current Entra session is active."})
	}
	if settings.GraphEnabled {
		graph := AuthDiagnosticsCheck{ID: "entra_graph", Label: "Microsoft Graph", Status: "info", Summary: "Graph group refresh is enabled."}
		if source, ok := store.(entraGraphStore); ok {
			status, err := source.EntraGraphSyncStatus(r.Context(), entraDirectory(settings, generation), time.Now().UTC())
			if err != nil || status.Failed > 0 || status.Stale > 0 {
				graph.Status = "warn"
				graph.Summary = fmt.Sprintf("Graph refresh has %d failed and %d stale observations.", status.Failed, status.Stale)
				if status.PermissionFailures > 0 {
					graph.Detail = "Verify the configured Graph application permissions and tenant admin consent."
				}
			}
		}
		checks = append(checks, graph)
	}
	return checks
}
