package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
)

const (
	adminSupportCredentialsSettingKey = "admin_support_credentials"
	maxAdminSupportClientSecretBytes  = 4096
	maxAdminSupportCachedTokens       = 16
	adminSupportTokenRenewalSkew      = 2 * time.Minute
	adminSupportTokenAttemptTimeout   = 8 * time.Second
)

var (
	errAdminSupportKeyStorageUnavailable = errors.New("stored admin support credential encryption is unavailable")
	errAdminSupportCredentialUnusable    = errors.New("stored admin support credential cannot be decrypted for the active configuration; re-save or clear it")
	errAdminSupportWebhookMissing        = errors.New("admin support Teams Workflows webhook URL is not configured")
	errAdminSupportEntraSecretMissing    = errors.New("admin support Microsoft Entra client secret is not configured")
	errAdminSupportWorkloadIdentityUnset = errors.New("AKS workload identity federated token file (AZURE_FEDERATED_TOKEN_FILE) is not mounted on the controller")
)

type storedAdminSupportSealedValue struct {
	WebhookHost string    `json:"webhook_host,omitempty"`
	TenantID    string    `json:"tenant_id,omitempty"`
	ClientID    string    `json:"client_id,omitempty"`
	AuthBaseURL string    `json:"auth_base_url,omitempty"`
	Ciphertext  string    `json:"ciphertext"`
	WrappedKey  string    `json:"wrapped_key"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type storedAdminSupportCredentials struct {
	Webhook      *storedAdminSupportSealedValue `json:"webhook,omitempty"`
	ClientSecret *storedAdminSupportSealedValue `json:"client_secret,omitempty"`
}

type AdminSupportCredentialsPutRequest struct {
	WebhookURL   *string `json:"webhook_url,omitempty"`
	ClientSecret *string `json:"client_secret,omitempty"`
}

type AdminSupportCredentialsResponse struct {
	OK                    bool       `json:"ok"`
	HasStoredWebhookURL   bool       `json:"has_stored_webhook_url"`
	HasStoredClientSecret bool       `json:"has_stored_client_secret"`
	WebhookHost           string     `json:"webhook_host,omitempty"`
	UpdatedAt             *time.Time `json:"updated_at,omitempty"`
}

type adminSupportCachedToken struct {
	accessToken string
	expiresAt   time.Time
}

func adminSupportWebhookAAD() []byte {
	return []byte("apexload:admin-support:webhook-url:v1")
}

func adminSupportClientSecretAAD(tenantID, clientID, authBaseURL string) []byte {
	return []byte(
		"apexload:admin-support:entra-client-secret:v1:" +
			strings.ToLower(strings.TrimSpace(tenantID)) + ":" +
			strings.ToLower(strings.TrimSpace(clientID)) + ":" +
			strings.TrimRight(strings.ToLower(strings.TrimSpace(authBaseURL)), "/"),
	)
}

func (s *Server) adminSupportKeyStorageAvailable() bool {
	return s != nil && s.store != nil && s.clusterSecretWrapper != nil
}

func adminSupportWorkloadIdentityAvailable() bool {
	tokenFile := strings.TrimSpace(envValue("AZURE_FEDERATED_TOKEN_FILE"))
	if tokenFile == "" {
		return false
	}
	info, err := os.Stat(tokenFile)
	return err == nil && !info.IsDir()
}

func (s *Server) loadStoredAdminSupportCredentials(ctx context.Context) (*storedAdminSupportCredentials, error) {
	if s == nil || s.store == nil {
		return nil, errAdminSupportKeyStorageUnavailable
	}
	var raw string
	var err error
	if contextual, ok := s.store.(interface {
		GetSettingContext(context.Context, string) (string, error)
	}); ok {
		raw, err = contextual.GetSettingContext(ctx, adminSupportCredentialsSettingKey)
	} else {
		raw, err = s.store.GetSetting(adminSupportCredentialsSettingKey)
	}
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw) == "" {
		return &storedAdminSupportCredentials{}, nil
	}
	var record storedAdminSupportCredentials
	if err := json.Unmarshal([]byte(raw), &record); err != nil {
		return nil, errAdminSupportCredentialUnusable
	}
	return &record, nil
}

func (s *Server) saveStoredAdminSupportCredentials(ctx context.Context, record *storedAdminSupportCredentials) error {
	if s == nil || s.store == nil {
		return errAdminSupportKeyStorageUnavailable
	}
	if record == nil || (record.Webhook == nil && record.ClientSecret == nil) {
		if contextual, ok := s.store.(interface {
			DeleteSettingContext(context.Context, string) error
		}); ok {
			return contextual.DeleteSettingContext(ctx, adminSupportCredentialsSettingKey)
		}
		if deleter, ok := s.store.(interface {
			DeleteSetting(string) error
		}); ok {
			return deleter.DeleteSetting(adminSupportCredentialsSettingKey)
		}
		return s.store.SaveSetting(adminSupportCredentialsSettingKey, "")
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if contextual, ok := s.store.(interface {
		SaveSettingContext(context.Context, string, string) error
	}); ok {
		return contextual.SaveSettingContext(ctx, adminSupportCredentialsSettingKey, string(encoded))
	}
	return s.store.SaveSetting(adminSupportCredentialsSettingKey, string(encoded))
}

func storedAdminSupportWebhookValid(entry *storedAdminSupportSealedValue) bool {
	return entry != nil && strings.TrimSpace(entry.Ciphertext) != "" && strings.TrimSpace(entry.WrappedKey) != ""
}

func storedAdminSupportClientSecretMatches(entry *storedAdminSupportSealedValue, settings AdminSupportSettings) bool {
	if entry == nil || strings.TrimSpace(entry.Ciphertext) == "" || strings.TrimSpace(entry.WrappedKey) == "" {
		return false
	}
	normalized := normalizeAdminSupportSettings(settings)
	if normalized.TenantID == "" || normalized.ClientID == "" {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(entry.TenantID), normalized.TenantID) &&
		strings.EqualFold(strings.TrimSpace(entry.ClientID), normalized.ClientID) &&
		strings.EqualFold(strings.TrimRight(strings.TrimSpace(entry.AuthBaseURL), "/"), normalized.AuthBaseURL)
}

type adminSupportCredentialStatusProjection struct {
	ActiveWebhookSource       string
	HasStoredWebhookURL       bool
	HasEnvWebhookURL          bool
	WebhookHost               string
	ActiveClientSecretSource  string
	HasStoredClientSecret     bool
	HasEnvClientSecret        bool
	WorkloadIdentityAvailable bool
	KeyStorageAvailable       bool
	ReadyForDelivery          bool
}

func (s *Server) projectAdminSupportCredentialStatus(ctx context.Context, raw AdminSupportSettings) adminSupportCredentialStatusProjection {
	settings := normalizeAdminSupportSettings(raw)
	proj := adminSupportCredentialStatusProjection{
		ActiveWebhookSource:       "none",
		ActiveClientSecretSource:  "none",
		WorkloadIdentityAvailable: adminSupportWorkloadIdentityAvailable(),
		KeyStorageAvailable:       s.adminSupportKeyStorageAvailable(),
	}

	var record *storedAdminSupportCredentials
	if proj.KeyStorageAvailable {
		loaded, err := s.loadStoredAdminSupportCredentials(ctx)
		if err == nil {
			record = loaded
		}
	}

	if record != nil && storedAdminSupportWebhookValid(record.Webhook) {
		proj.HasStoredWebhookURL = true
		proj.ActiveWebhookSource = "stored"
		proj.WebhookHost = record.Webhook.WebhookHost
	}
	if envURL := settings.envWebhookURL(); envURL != "" {
		if _, host, err := validateAdminSupportWebhookURL("admin_support.webhook_url_env_var", envURL); err == nil {
			proj.HasEnvWebhookURL = true
			if proj.ActiveWebhookSource == "none" {
				proj.ActiveWebhookSource = "env"
				proj.WebhookHost = host
			}
		}
	}

	if record != nil && storedAdminSupportClientSecretMatches(record.ClientSecret, settings) {
		proj.HasStoredClientSecret = true
	}
	if settings.envClientSecret() != "" {
		proj.HasEnvClientSecret = true
	}

	switch settings.EntraAuthMode {
	case adminSupportEntraAuthWorkloadIdentity:
		if proj.WorkloadIdentityAvailable {
			proj.ActiveClientSecretSource = "workload_identity"
		}
	default:
		if proj.HasStoredClientSecret {
			proj.ActiveClientSecretSource = "stored"
		} else if proj.HasEnvClientSecret {
			proj.ActiveClientSecretSource = "env"
		}
	}

	settingsValid := validateAdminSupportSettings(settings) == nil &&
		validateAdminSupportSettingsUpdateRules(settings) == nil &&
		settings.DashboardBaseURL != "" &&
		settings.TenantID != "" &&
		settings.ClientID != ""
	authReady := false
	if settings.EntraAuthMode == adminSupportEntraAuthWorkloadIdentity {
		authReady = proj.WorkloadIdentityAvailable
	} else {
		authReady = proj.ActiveClientSecretSource == "stored" || proj.ActiveClientSecretSource == "env"
	}
	proj.ReadyForDelivery = settingsValid && proj.ActiveWebhookSource != "none" && authReady
	return proj
}

func (s *Server) resolveAdminSupportWebhookURL(ctx context.Context, raw AdminSupportSettings) (webhookURL string, source string, webhookHost string, err error) {
	settings := normalizeAdminSupportSettings(raw)
	record, loadErr := s.loadStoredAdminSupportCredentials(ctx)
	if loadErr != nil && !errors.Is(loadErr, errAdminSupportKeyStorageUnavailable) {
		return "", "", "", errAdminSupportCredentialUnusable
	}
	if record != nil && storedAdminSupportWebhookValid(record.Webhook) {
		if s.clusterSecretWrapper != nil {
			plaintext, openErr := openCredentialEnvelope(
				ctx,
				s.clusterSecretWrapper,
				adminSupportWebhookAAD(),
				"admin support webhook url",
				record.Webhook.Ciphertext,
				record.Webhook.WrappedKey,
			)
			if openErr != nil {
				return "", "", "", errAdminSupportCredentialUnusable
			}
			_, host, valErr := validateAdminSupportWebhookURL("webhook_url", plaintext)
			if valErr != nil {
				return "", "", "", valErr
			}
			return strings.TrimSpace(plaintext), "stored", host, nil
		}
	}
	if envURL := settings.envWebhookURL(); envURL != "" {
		_, host, valErr := validateAdminSupportWebhookURL("admin_support.webhook_url_env_var", envURL)
		if valErr != nil {
			return "", "", "", valErr
		}
		return envURL, "env", host, nil
	}
	if record != nil && storedAdminSupportWebhookValid(record.Webhook) && s.clusterSecretWrapper == nil {
		return "", "", "", errAdminSupportKeyStorageUnavailable
	}
	return "", "", "", errAdminSupportWebhookMissing
}

func (s *Server) resolveAdminSupportClientSecret(ctx context.Context, raw AdminSupportSettings) (secret string, source string, err error) {
	settings := normalizeAdminSupportSettings(raw)
	record, loadErr := s.loadStoredAdminSupportCredentials(ctx)
	if loadErr != nil && !errors.Is(loadErr, errAdminSupportKeyStorageUnavailable) {
		return "", "", errAdminSupportCredentialUnusable
	}
	if record != nil && storedAdminSupportClientSecretMatches(record.ClientSecret, settings) {
		if s.clusterSecretWrapper != nil {
			plaintext, openErr := openCredentialEnvelope(
				ctx,
				s.clusterSecretWrapper,
				adminSupportClientSecretAAD(settings.TenantID, settings.ClientID, settings.AuthBaseURL),
				"admin support entra client secret",
				record.ClientSecret.Ciphertext,
				record.ClientSecret.WrappedKey,
			)
			if openErr != nil {
				return "", "", errAdminSupportCredentialUnusable
			}
			if trimmed := strings.TrimSpace(plaintext); trimmed != "" {
				return trimmed, "stored", nil
			}
		}
	}
	if envSecret := settings.envClientSecret(); envSecret != "" {
		return envSecret, "env", nil
	}
	if record != nil && storedAdminSupportClientSecretMatches(record.ClientSecret, settings) && s.clusterSecretWrapper == nil {
		return "", "", errAdminSupportKeyStorageUnavailable
	}
	return "", "", errAdminSupportEntraSecretMissing
}

func writeAdminSupportPublicServerError(w http.ResponseWriter, status int, publicMessage string, cause error) {
	ref := logServerError(w, status, cause)
	writeJSON(w, status, map[string]string{
		"error": scrubClientErrorMessage(publicMessage),
		"ref":   ref,
	})
}

// OpenAPI-Responses: 200, 400, 503
func (s *Server) handlePutAdminSupportCredentials(w http.ResponseWriter, r *http.Request) {
	var req AdminSupportCredentialsPutRequest
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	hasWebhookField := req.WebhookURL != nil && strings.TrimSpace(*req.WebhookURL) != ""
	hasSecretField := req.ClientSecret != nil && strings.TrimSpace(*req.ClientSecret) != ""
	if !hasWebhookField && !hasSecretField {
		writeError(w, http.StatusBadRequest, "at least one of webhook_url or client_secret must be provided")
		return
	}
	if !s.adminSupportKeyStorageAvailable() {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "controller key wrapping is unavailable; configure a key-wrapping master key or use APEXLOAD_ environment variables", errAdminSupportKeyStorageUnavailable)
		return
	}

	settings := normalizeAdminSupportSettings(s.systemSettingsDomainService().Get().AdminSupport)

	var validatedWebhookURL, validatedWebhookHost string
	if hasWebhookField {
		rawURL := strings.TrimSpace(*req.WebhookURL)
		_, host, err := validateAdminSupportWebhookURL("webhook_url", rawURL)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		validatedWebhookURL = rawURL
		validatedWebhookHost = host
	}

	var validatedSecret string
	if hasSecretField {
		rawSecret := strings.TrimSpace(*req.ClientSecret)
		if len(rawSecret) > maxAdminSupportClientSecretBytes || containsControlChars(rawSecret) {
			writeError(w, http.StatusBadRequest, "client_secret must be a single-line string within 4096 bytes")
			return
		}
		if settings.TenantID == "" || settings.ClientID == "" || !adminSupportGUIDPattern.MatchString(settings.TenantID) || !adminSupportGUIDPattern.MatchString(settings.ClientID) {
			writeError(w, http.StatusBadRequest, "save valid admin_support.tenant_id and admin_support.client_id in system settings before storing a Microsoft Entra client_secret")
			return
		}
		if err := validateAdminSupportAuthorityURL(settings.AuthBaseURL); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		validatedSecret = rawSecret
	}

	s.adminSupportCredMu.Lock()
	defer s.adminSupportCredMu.Unlock()

	existing, err := s.loadStoredAdminSupportCredentials(r.Context())
	if err != nil {
		if errors.Is(err, errAdminSupportCredentialUnusable) {
			// Allow overwriting a corrupt record when replacing it.
			existing = &storedAdminSupportCredentials{}
		} else {
			writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "failed to read stored admin support credentials", err)
			return
		}
	}
	now := time.Now().UTC()

	var updatedFields []string
	if hasWebhookField {
		ciphertext, wrappedKey, sealErr := sealCredentialEnvelope(
			r.Context(),
			s.clusterSecretWrapper,
			adminSupportWebhookAAD(),
			"admin support webhook url",
			validatedWebhookURL,
		)
		if sealErr != nil {
			writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "failed to seal admin support webhook URL", sealErr)
			return
		}
		existing.Webhook = &storedAdminSupportSealedValue{
			WebhookHost: validatedWebhookHost,
			Ciphertext:  ciphertext,
			WrappedKey:  wrappedKey,
			UpdatedAt:   now,
		}
		updatedFields = append(updatedFields, "webhook_url")
	}
	if hasSecretField {
		ciphertext, wrappedKey, sealErr := sealCredentialEnvelope(
			r.Context(),
			s.clusterSecretWrapper,
			adminSupportClientSecretAAD(settings.TenantID, settings.ClientID, settings.AuthBaseURL),
			"admin support entra client secret",
			validatedSecret,
		)
		if sealErr != nil {
			writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "failed to seal admin support Microsoft Entra client secret", sealErr)
			return
		}
		existing.ClientSecret = &storedAdminSupportSealedValue{
			TenantID:    settings.TenantID,
			ClientID:    settings.ClientID,
			AuthBaseURL: settings.AuthBaseURL,
			Ciphertext:  ciphertext,
			WrappedKey:  wrappedKey,
			UpdatedAt:   now,
		}
		updatedFields = append(updatedFields, "client_secret")
		s.clearAllAdminSupportTokens()
	}

	if err := s.saveStoredAdminSupportCredentials(r.Context(), existing); err != nil {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "failed to save admin support credentials", err)
		return
	}

	webhookHost := ""
	if existing.Webhook != nil {
		webhookHost = existing.Webhook.WebhookHost
	}
	s.recordAuditEvent(r, "admin_support.credentials.update", "success", "admin_support_credentials", "global", "", map[string]any{
		"updated_fields": updatedFields,
		"webhook_host":   webhookHost,
	})
	writeJSON(w, http.StatusOK, AdminSupportCredentialsResponse{
		OK:                    true,
		HasStoredWebhookURL:   storedAdminSupportWebhookValid(existing.Webhook),
		HasStoredClientSecret: storedAdminSupportClientSecretMatches(existing.ClientSecret, settings),
		WebhookHost:           webhookHost,
		UpdatedAt:             &now,
	})
}

// OpenAPI-Responses: 200, 400, 503
func (s *Server) handleDeleteAdminSupportCredentials(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.store == nil {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "storage is unavailable", nil)
		return
	}
	target := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("target")))
	if target == "" {
		target = "all"
	}
	switch target {
	case "all", "webhook_url", "client_secret":
	default:
		writeError(w, http.StatusBadRequest, "target must be one of all, webhook_url, client_secret")
		return
	}

	s.adminSupportCredMu.Lock()
	defer s.adminSupportCredMu.Unlock()

	existing, err := s.loadStoredAdminSupportCredentials(r.Context())
	if err != nil {
		if errors.Is(err, errAdminSupportCredentialUnusable) {
			existing = &storedAdminSupportCredentials{}
		} else {
			writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "failed to read stored admin support credentials", err)
			return
		}
	}
	switch target {
	case "all":
		existing.Webhook = nil
		existing.ClientSecret = nil
		s.clearAllAdminSupportTokens()
	case "webhook_url":
		existing.Webhook = nil
	case "client_secret":
		existing.ClientSecret = nil
		s.clearAllAdminSupportTokens()
	}
	if err := s.saveStoredAdminSupportCredentials(r.Context(), existing); err != nil {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "failed to delete stored admin support credentials", err)
		return
	}

	settings := normalizeAdminSupportSettings(s.systemSettingsDomainService().Get().AdminSupport)
	webhookHost := ""
	if existing.Webhook != nil {
		webhookHost = existing.Webhook.WebhookHost
	}
	s.recordAuditEvent(r, "admin_support.credentials.delete", "success", "admin_support_credentials", "global", "", map[string]any{
		"target": target,
	})
	writeJSON(w, http.StatusOK, AdminSupportCredentialsResponse{
		OK:                    true,
		HasStoredWebhookURL:   storedAdminSupportWebhookValid(existing.Webhook),
		HasStoredClientSecret: storedAdminSupportClientSecretMatches(existing.ClientSecret, settings),
		WebhookHost:           webhookHost,
	})
}

func newAdminSupportNoRedirectHTTPClient(timeout time.Duration) *http.Client {
	client := newSSRFSafeHTTPClient("admin_support", timeout)
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return client
}

func (s *Server) newAdminSupportHTTPClient(timeout time.Duration) *http.Client {
	if s != nil && s.adminSupportHTTPClient != nil {
		return s.adminSupportHTTPClient(timeout)
	}
	return newAdminSupportNoRedirectHTTPClient(timeout)
}

func adminSupportTokenCacheKey(settings AdminSupportSettings, secretIdentity string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		settings.EntraAuthMode,
		settings.AuthBaseURL,
		settings.TenantID,
		settings.ClientID,
		settings.Scope,
		secretIdentity,
	}, "\x00")))
	return hex.EncodeToString(sum[:])
}

func (s *Server) clearAllAdminSupportTokens() {
	if s == nil {
		return
	}
	s.adminSupportTokenMu.Lock()
	defer s.adminSupportTokenMu.Unlock()
	clear(s.adminSupportTokens)
}

func (s *Server) invalidateAdminSupportToken(cacheKey string) {
	if s == nil || cacheKey == "" {
		return
	}
	s.adminSupportTokenMu.Lock()
	defer s.adminSupportTokenMu.Unlock()
	delete(s.adminSupportTokens, cacheKey)
}

func (s *Server) getCachedAdminSupportToken(cacheKey string, now time.Time) (string, bool) {
	if s == nil || cacheKey == "" {
		return "", false
	}
	s.adminSupportTokenMu.Lock()
	defer s.adminSupportTokenMu.Unlock()
	entry, ok := s.adminSupportTokens[cacheKey]
	if !ok || entry.accessToken == "" || !now.Before(entry.expiresAt) {
		return "", false
	}
	return entry.accessToken, true
}

func (s *Server) putCachedAdminSupportToken(cacheKey, token string, expiresAt, now time.Time) {
	if s == nil || cacheKey == "" || token == "" || !now.Before(expiresAt) {
		return
	}
	s.adminSupportTokenMu.Lock()
	defer s.adminSupportTokenMu.Unlock()
	if s.adminSupportTokens == nil {
		s.adminSupportTokens = make(map[string]adminSupportCachedToken, 4)
	}
	if len(s.adminSupportTokens) >= maxAdminSupportCachedTokens {
		for k, v := range s.adminSupportTokens {
			if !now.Before(v.expiresAt) {
				delete(s.adminSupportTokens, k)
			}
		}
		if len(s.adminSupportTokens) >= maxAdminSupportCachedTokens {
			clear(s.adminSupportTokens)
		}
	}
	s.adminSupportTokens[cacheKey] = adminSupportCachedToken{
		accessToken: token,
		expiresAt:   expiresAt,
	}
}

func adminSupportCloudConfiguration(authBaseURL string) cloud.Configuration {
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(authBaseURL), "/"))
	if err != nil || parsed == nil {
		return cloud.AzurePublic
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "login.microsoftonline.us":
		return cloud.AzureGovernment
	case "login.partner.microsoftonline.cn", "login.chinacloudapi.cn":
		return cloud.AzureChina
	case "login.microsoftonline.com":
		return cloud.AzurePublic
	default:
		return cloud.Configuration{
			ActiveDirectoryAuthorityHost: strings.TrimRight(strings.TrimSpace(authBaseURL), "/") + "/",
		}
	}
}

func sanitizeAdminSupportEntraError(err error, settings AdminSupportSettings) string {
	if err == nil {
		return ""
	}
	msg := adminSupportEmbeddedURLPattern.ReplaceAllString(unwrapAdminSupportTransportError(err).Error(), "[REDACTED_URL]")
	for _, id := range []string{settings.TenantID, settings.ClientID} {
		trimmed := strings.TrimSpace(id)
		if trimmed != "" {
			msg = strings.ReplaceAll(msg, trimmed, "[REDACTED]")
			msg = strings.ReplaceAll(msg, strings.ToLower(trimmed), "[REDACTED]")
			msg = strings.ReplaceAll(msg, strings.ToUpper(trimmed), "[REDACTED]")
		}
	}
	return msg
}

func (s *Server) acquireAdminSupportBearerToken(ctx context.Context, raw AdminSupportSettings) (token string, cacheKey string, err error) {
	settings := normalizeAdminSupportSettings(raw)
	if err := validateAdminSupportAuthorityURL(settings.AuthBaseURL); err != nil {
		return "", "", err
	}
	if err := validateAdminSupportScope(settings.Scope); err != nil {
		return "", "", err
	}
	if settings.TenantID == "" || !adminSupportGUIDPattern.MatchString(settings.TenantID) {
		return "", "", errors.New("admin_support.tenant_id is not configured")
	}
	if settings.ClientID == "" || !adminSupportGUIDPattern.MatchString(settings.ClientID) {
		return "", "", errors.New("admin_support.client_id is not configured")
	}

	now := time.Now().UTC()
	if settings.EntraAuthMode == adminSupportEntraAuthWorkloadIdentity {
		tokenFile := strings.TrimSpace(envValue("AZURE_FEDERATED_TOKEN_FILE"))
		if tokenFile == "" {
			return "", "", errAdminSupportWorkloadIdentityUnset
		}
		if info, statErr := os.Stat(tokenFile); statErr != nil || info.IsDir() {
			return "", "", errAdminSupportWorkloadIdentityUnset
		}
		key := adminSupportTokenCacheKey(settings, "wi:"+tokenFile)
		if cached, ok := s.getCachedAdminSupportToken(key, now); ok {
			return cached, key, nil
		}
		httpClient := s.newAdminSupportHTTPClient(adminSupportTokenAttemptTimeout)
		cred, credErr := azidentity.NewWorkloadIdentityCredential(&azidentity.WorkloadIdentityCredentialOptions{
			ClientOptions: azcore.ClientOptions{
				Cloud:     adminSupportCloudConfiguration(settings.AuthBaseURL),
				Transport: httpClient,
			},
			DisableInstanceDiscovery: adminSupportAllowsCustomLoopbackHosts(),
			TenantID:                 settings.TenantID,
			ClientID:                 settings.ClientID,
			TokenFilePath:            tokenFile,
		})
		if credErr != nil {
			return "", "", fmt.Errorf("initialize Microsoft Entra workload identity: %s", sanitizeAdminSupportEntraError(credErr, settings))
		}
		tokenCtx, cancel := context.WithTimeout(ctx, adminSupportTokenAttemptTimeout)
		defer cancel()
		accessToken, tokErr := cred.GetToken(tokenCtx, policy.TokenRequestOptions{
			Scopes: []string{settings.Scope},
		})
		if tokErr != nil {
			return "", "", fmt.Errorf("acquire Microsoft Entra workload identity token: %s", sanitizeAdminSupportEntraError(tokErr, settings))
		}
		if strings.TrimSpace(accessToken.Token) == "" {
			return "", "", errors.New("Microsoft Entra returned an empty access token")
		}
		ttl := accessToken.ExpiresOn.UTC().Sub(now)
		if ttl > 15*time.Second {
			expiresAt := accessToken.ExpiresOn.UTC().Add(-adminSupportTokenRenewalSkew)
			if ttl <= adminSupportTokenRenewalSkew {
				expiresAt = now.Add(ttl / 2)
			}
			s.putCachedAdminSupportToken(key, accessToken.Token, expiresAt, now)
		}
		return accessToken.Token, key, nil
	}

	clientSecret, _, secErr := s.resolveAdminSupportClientSecret(ctx, settings)
	if secErr != nil {
		return "", "", secErr
	}
	secretDigest := sha256.Sum256([]byte(clientSecret))
	key := adminSupportTokenCacheKey(settings, "cs:"+hex.EncodeToString(secretDigest[:]))
	if cached, ok := s.getCachedAdminSupportToken(key, now); ok {
		return cached, key, nil
	}

	tokenEndpoint := settings.AuthBaseURL + "/" + url.PathEscape(settings.TenantID) + "/oauth2/v2.0/token"
	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	form.Set("client_id", settings.ClientID)
	form.Set("client_secret", clientSecret)
	form.Set("scope", settings.Scope)

	tokenCtx, cancel := context.WithTimeout(ctx, adminSupportTokenAttemptTimeout)
	defer cancel()
	req, reqErr := http.NewRequestWithContext(tokenCtx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if reqErr != nil {
		return "", "", fmt.Errorf("build Microsoft Entra token request: %s", sanitizeAdminSupportEntraError(reqErr, settings))
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	httpClient := s.newAdminSupportHTTPClient(adminSupportTokenAttemptTimeout)
	resp, doErr := httpClient.Do(req)
	if doErr != nil {
		return "", "", fmt.Errorf("Microsoft Entra token request failed: %s", sanitizeAdminSupportEntraError(doErr, settings))
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("Microsoft Entra token endpoint returned HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", "", fmt.Errorf("decode Microsoft Entra token response: %w", err)
	}
	accessToken := strings.TrimSpace(parsed.AccessToken)
	if accessToken == "" {
		return "", "", errors.New("Microsoft Entra token response omitted access_token")
	}
	ttl := time.Duration(parsed.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if ttl > 15*time.Second {
		expiresAt := now.Add(ttl - adminSupportTokenRenewalSkew)
		if ttl <= adminSupportTokenRenewalSkew {
			expiresAt = now.Add(ttl / 2)
		}
		s.putCachedAdminSupportToken(key, accessToken, expiresAt, now)
	}
	return accessToken, key, nil
}
