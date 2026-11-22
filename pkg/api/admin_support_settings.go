package api

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	adminSupportEntraAuthClientSecret     = "client_secret"
	adminSupportEntraAuthWorkloadIdentity = "workload_identity"

	defaultAdminSupportAuthBaseURL   = "https://login.microsoftonline.com"
	defaultAdminSupportScope         = "https://service.flow.microsoft.com/.default"
	defaultAdminSupportRetentionDays = 30
	minAdminSupportRetentionDays     = 1
	maxAdminSupportRetentionDays     = 365

	maxAdminSupportChannelLabelRunes = 120
	maxAdminSupportGuidanceRunes     = 500
	maxAdminSupportDashboardURLBytes = 512
	maxAdminSupportScopeBytes        = 256
	maxAdminSupportAuthBaseURLBytes  = 256

	adminSupportAllowCustomHostsEnv = "APEXLOAD_ADMIN_SUPPORT_ALLOW_CUSTOM_HOSTS"
)

var adminSupportGUIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// allowedAdminSupportAuthorityHosts restricts where Microsoft Entra client
// secrets may be exchanged for bearer tokens, preventing credential
// exfiltration to non-Microsoft endpoints.
var allowedAdminSupportAuthorityHosts = map[string]struct{}{
	"login.microsoftonline.com":        {},
	"login.microsoftonline.us":         {},
	"login.partner.microsoftonline.cn": {},
	"login.chinacloudapi.cn":           {},
}

// allowedAdminSupportWebhookHostSuffixes restricts where minted Microsoft Entra
// bearer tokens may be sent, covering Workflows for Microsoft Teams / Power
// Automate HTTP triggers across public and sovereign Azure clouds.
var allowedAdminSupportWebhookHostSuffixes = []string{
	".api.powerplatform.com",
	".logic.azure.com",
	".api.gov.powerplatform.microsoft.us",
	".api.high.powerplatform.microsoft.us",
	".high.api.bap.microsoft.us",
	".api.appsplatform.us",
	".api.bap.appsplatform.us",
	".logic.azure.us",
	".api.powerplatform.partner.microsoftonline.cn",
	".api.bap.partner.microsoftonline.cn",
	".logic.azure.cn",
}

// AdminSupportSettings configures the dedicated administrator Microsoft Teams
// support channel and triage inbox. Neither the webhook URL nor the Entra
// client secret is ever persisted inside SystemSettings; both are stored via
// pkg/keywrap under admin_support_credentials or read from explicit APEXLOAD_
// environment variables.
type AdminSupportSettings struct {
	Enabled            bool   `json:"enabled"`
	ChannelLabel       string `json:"channel_label,omitempty"`
	Guidance           string `json:"guidance,omitempty"`
	DashboardBaseURL   string `json:"dashboard_base_url,omitempty"`
	EntraAuthMode      string `json:"entra_auth_mode,omitempty"`
	TenantID           string `json:"tenant_id,omitempty"`
	ClientID           string `json:"client_id,omitempty"`
	AuthBaseURL        string `json:"auth_base_url,omitempty"`
	Scope              string `json:"scope,omitempty"`
	ClientSecretEnvVar string `json:"client_secret_env_var,omitempty"`
	WebhookURLEnvVar   string `json:"webhook_url_env_var,omitempty"`
	AllowAgentRequests bool   `json:"allow_agent_requests"`
	RetentionDays      int    `json:"retention_days,omitempty"`
}

func defaultAdminSupportSettings() AdminSupportSettings {
	return AdminSupportSettings{
		Enabled:            false,
		EntraAuthMode:      adminSupportEntraAuthClientSecret,
		AuthBaseURL:        defaultAdminSupportAuthBaseURL,
		Scope:              defaultAdminSupportScope,
		AllowAgentRequests: false,
		RetentionDays:      defaultAdminSupportRetentionDays,
	}
}

func cloneAdminSupportSettings(in AdminSupportSettings) AdminSupportSettings {
	return in
}

func normalizeAdminSupportEntraAuthMode(mode string) string {
	normalized := strings.ToLower(strings.TrimSpace(mode))
	normalized = strings.ReplaceAll(normalized, "-", "_")
	return normalized
}

func normalizeAdminSupportSettings(in AdminSupportSettings) AdminSupportSettings {
	defaults := defaultAdminSupportSettings()
	out := cloneAdminSupportSettings(in)
	out.ChannelLabel = strings.TrimSpace(out.ChannelLabel)
	out.Guidance = strings.TrimSpace(out.Guidance)
	out.DashboardBaseURL = strings.TrimRight(strings.TrimSpace(out.DashboardBaseURL), "/")
	out.EntraAuthMode = normalizeAdminSupportEntraAuthMode(out.EntraAuthMode)
	if out.EntraAuthMode == "" {
		out.EntraAuthMode = defaults.EntraAuthMode
	}
	out.TenantID = strings.ToLower(strings.TrimSpace(out.TenantID))
	out.ClientID = strings.ToLower(strings.TrimSpace(out.ClientID))
	out.AuthBaseURL = strings.TrimRight(strings.TrimSpace(out.AuthBaseURL), "/")
	if out.AuthBaseURL == "" {
		out.AuthBaseURL = defaults.AuthBaseURL
	}
	out.Scope = strings.TrimSpace(out.Scope)
	if out.Scope == "" {
		out.Scope = defaults.Scope
	}
	out.ClientSecretEnvVar = strings.TrimSpace(out.ClientSecretEnvVar)
	out.WebhookURLEnvVar = strings.TrimSpace(out.WebhookURLEnvVar)
	if out.RetentionDays == 0 {
		out.RetentionDays = defaults.RetentionDays
	}
	return out
}

func adminSupportAllowsCustomLoopbackHosts() bool {
	return !productionMode() && envBool(adminSupportAllowCustomHostsEnv)
}

func isLoopbackHost(host string) bool {
	normalized := strings.ToLower(strings.TrimSpace(host))
	if normalized == "localhost" {
		return true
	}
	ip := net.ParseIP(normalized)
	return ip != nil && ip.IsLoopback()
}

func validateAdminSupportAuthorityURLSyntax(raw string) error {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return fmt.Errorf("admin_support.auth_base_url is required")
	}
	if len(trimmed) > maxAdminSupportAuthBaseURLBytes || containsControlChars(trimmed) {
		return fmt.Errorf("admin_support.auth_base_url must be a valid single-line URL within %d bytes", maxAdminSupportAuthBaseURLBytes)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return fmt.Errorf("admin_support.auth_base_url must be a valid URL")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || strings.Trim(parsed.Path, "/") != "" {
		return fmt.Errorf("admin_support.auth_base_url must be a bare origin URL without path, query, fragment, or userinfo")
	}
	host := strings.ToLower(parsed.Hostname())
	if isLoopbackHost(host) {
		if parsed.Scheme != "https" && parsed.Scheme != "http" {
			return fmt.Errorf("admin_support.auth_base_url must use https")
		}
		return nil
	}
	if parsed.Scheme != "https" {
		return fmt.Errorf("admin_support.auth_base_url must use https")
	}
	if _, ok := allowedAdminSupportAuthorityHosts[host]; !ok {
		return fmt.Errorf("admin_support.auth_base_url host %q is not an allowed Microsoft Entra authority endpoint", host)
	}
	return nil
}

func validateAdminSupportAuthorityURL(raw string) error {
	if err := validateAdminSupportAuthorityURLSyntax(raw); err != nil {
		return err
	}
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	parsed, _ := url.Parse(trimmed)
	host := strings.ToLower(parsed.Hostname())
	if isLoopbackHost(host) {
		if !adminSupportAllowsCustomLoopbackHosts() {
			return fmt.Errorf("admin_support.auth_base_url host %q is not an allowed Microsoft Entra authority endpoint", host)
		}
		return validateCredentialTransportURL("admin_support.auth_base_url", trimmed, notificationsAllowInsecureHTTPEnv)
	}
	return nil
}

func validateAdminSupportScope(scope string) error {
	trimmed := strings.TrimSpace(scope)
	if trimmed == "" || len(trimmed) > maxAdminSupportScopeBytes || containsControlChars(trimmed) || strings.ContainsAny(trimmed, " \t") {
		return fmt.Errorf("admin_support.scope must be a single Microsoft Entra .default scope URI within %d bytes", maxAdminSupportScopeBytes)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("admin_support.scope must be an https Microsoft Entra resource scope ending in /.default")
	}
	if !strings.HasSuffix(parsed.Path, "/.default") {
		return fmt.Errorf("admin_support.scope must end with /.default")
	}
	return nil
}

func validateAdminSupportDashboardBaseURL(raw string, required bool) error {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		if required {
			return fmt.Errorf("admin_support.dashboard_base_url is required when admin_support.enabled is true")
		}
		return nil
	}
	if len(trimmed) > maxAdminSupportDashboardURLBytes || containsControlChars(trimmed) {
		return fmt.Errorf("admin_support.dashboard_base_url must be within %d bytes and contain no control characters", maxAdminSupportDashboardURLBytes)
	}
	parsed, err := url.ParseRequestURI(trimmed)
	if err != nil || parsed == nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" {
		return fmt.Errorf("admin_support.dashboard_base_url must be a valid http or https URL")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("admin_support.dashboard_base_url must not contain userinfo, query parameters, or fragments")
	}
	return nil
}

func validateAdminSupportSettingsUpdateRules(raw AdminSupportSettings) error {
	settings := normalizeAdminSupportSettings(raw)
	if err := validateAdminSupportAuthorityURL(settings.AuthBaseURL); err != nil {
		return err
	}
	if settings.DashboardBaseURL != "" && productionMode() {
		parsed, err := url.ParseRequestURI(settings.DashboardBaseURL)
		if err == nil && parsed != nil && parsed.Scheme != "https" {
			return fmt.Errorf("admin_support.dashboard_base_url must use https in production")
		}
	}
	return nil
}

func isAllowedAdminSupportWebhookHost(host string) bool {
	normalized := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if normalized == "" {
		return false
	}
	for _, suffix := range allowedAdminSupportWebhookHostSuffixes {
		if strings.HasSuffix(normalized, suffix) && len(normalized) > len(suffix) {
			return true
		}
	}
	return false
}

func validateAdminSupportWebhookURL(fieldName, raw string) (*url.URL, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, "", fmt.Errorf("%s is required", fieldName)
	}
	if len(trimmed) > maxNotificationURLBytes || containsControlChars(trimmed) {
		return nil, "", fmt.Errorf("%s must be a single-line URL within %d bytes", fieldName, maxNotificationURLBytes)
	}
	parsedURL, err := url.ParseRequestURI(trimmed)
	if err != nil || parsedURL == nil || (parsedURL.Scheme != "https" && parsedURL.Scheme != "http") || parsedURL.Hostname() == "" {
		return nil, "", fmt.Errorf("%s must be a valid https Teams Workflows URL", fieldName)
	}
	if parsedURL.User != nil || parsedURL.Fragment != "" {
		return nil, "", fmt.Errorf("%s must not include URL userinfo or fragments", fieldName)
	}
	if containsRedactedWebhookURLPlaceholder(trimmed, parsedURL) {
		return nil, "", fmt.Errorf("%s must not contain a redacted placeholder URL", fieldName)
	}
	if err := validateOutboundURL(trimmed); err != nil {
		return nil, "", fmt.Errorf("%s is not an allowed destination: %w", fieldName, err)
	}
	if err := validateCredentialTransportURL(fieldName, trimmed, notificationsAllowInsecureHTTPEnv); err != nil {
		return nil, "", err
	}
	host := strings.ToLower(parsedURL.Hostname())
	if !(adminSupportAllowsCustomLoopbackHosts() && isLoopbackHost(host)) {
		if parsedURL.Scheme != "https" {
			return nil, "", fmt.Errorf("%s must use https", fieldName)
		}
		if !isAllowedAdminSupportWebhookHost(host) {
			return nil, "", fmt.Errorf("%s host %q must be a Microsoft Teams Workflows / Power Automate endpoint (*.api.powerplatform.com or *.logic.azure.com)", fieldName, host)
		}
	}
	webhookHost := parsedURL.Scheme + "://" + parsedURL.Host
	return parsedURL, webhookHost, nil
}

func validateAdminSupportSettings(raw AdminSupportSettings) error {
	settings := normalizeAdminSupportSettings(raw)

	if utf8.RuneCountInString(settings.ChannelLabel) > maxAdminSupportChannelLabelRunes || containsControlChars(settings.ChannelLabel) {
		return fmt.Errorf("admin_support.channel_label must be single-line and at most %d characters", maxAdminSupportChannelLabelRunes)
	}
	if utf8.RuneCountInString(settings.Guidance) > maxAdminSupportGuidanceRunes {
		return fmt.Errorf("admin_support.guidance must be at most %d characters", maxAdminSupportGuidanceRunes)
	}
	if err := validateAdminSupportDashboardBaseURL(settings.DashboardBaseURL, settings.Enabled); err != nil {
		return err
	}

	switch settings.EntraAuthMode {
	case adminSupportEntraAuthClientSecret, adminSupportEntraAuthWorkloadIdentity:
	default:
		return fmt.Errorf("admin_support.entra_auth_mode must be %q or %q", adminSupportEntraAuthClientSecret, adminSupportEntraAuthWorkloadIdentity)
	}

	if settings.TenantID != "" && !adminSupportGUIDPattern.MatchString(settings.TenantID) {
		return fmt.Errorf("admin_support.tenant_id must be a canonical Microsoft Entra tenant GUID")
	}
	if settings.ClientID != "" && !adminSupportGUIDPattern.MatchString(settings.ClientID) {
		return fmt.Errorf("admin_support.client_id must be a canonical Microsoft Entra client (application) GUID")
	}
	if settings.Enabled {
		if settings.TenantID == "" {
			return fmt.Errorf("admin_support.tenant_id is required when admin_support.enabled is true")
		}
		if settings.ClientID == "" {
			return fmt.Errorf("admin_support.client_id is required when admin_support.enabled is true")
		}
	}

	if err := validateAdminSupportAuthorityURLSyntax(settings.AuthBaseURL); err != nil {
		return err
	}
	if err := validateAdminSupportScope(settings.Scope); err != nil {
		return err
	}

	if settings.ClientSecretEnvVar != "" {
		if !strings.HasPrefix(settings.ClientSecretEnvVar, "APEXLOAD_") || !validSecretEnvVarName(settings.ClientSecretEnvVar) {
			return fmt.Errorf("admin_support.client_secret_env_var must be a valid APEXLOAD_ environment variable name")
		}
	}
	if settings.WebhookURLEnvVar != "" {
		if !strings.HasPrefix(settings.WebhookURLEnvVar, "APEXLOAD_") || !validSecretEnvVarName(settings.WebhookURLEnvVar) {
			return fmt.Errorf("admin_support.webhook_url_env_var must be a valid APEXLOAD_ environment variable name")
		}
	}

	if settings.RetentionDays < minAdminSupportRetentionDays || settings.RetentionDays > maxAdminSupportRetentionDays {
		return fmt.Errorf("admin_support.retention_days must be between %d and %d", minAdminSupportRetentionDays, maxAdminSupportRetentionDays)
	}
	return nil
}

func (a AdminSupportSettings) envWebhookURL() string {
	name := strings.TrimSpace(a.WebhookURLEnvVar)
	if name == "" || !strings.HasPrefix(name, "APEXLOAD_") || !validSecretEnvVarName(name) {
		return ""
	}
	return strings.TrimSpace(envValue(name))
}

func (a AdminSupportSettings) envClientSecret() string {
	name := strings.TrimSpace(a.ClientSecretEnvVar)
	if name == "" || !strings.HasPrefix(name, "APEXLOAD_") || !validSecretEnvVarName(name) {
		return ""
	}
	return strings.TrimSpace(envValue(name))
}

func redactAdminSupportSettingsInResponse(response map[string]any) {
	section, ok := response["admin_support"].(map[string]any)
	if !ok {
		return
	}
	section["tenant_id"] = ""
	section["client_id"] = ""
	section["client_secret_env_var"] = ""
	section["webhook_url_env_var"] = ""
	section["webhook_host"] = ""
}
