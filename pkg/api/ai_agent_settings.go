package api

import (
	"fmt"
	"math"
	"net"
	"net/url"
	"strings"
	"unicode/utf8"
)

const (
	aiAgentProviderOpenAICompatible = "openai_compatible"
	aiAgentProviderAnthropic        = "anthropic"
	aiAgentProviderGemini           = "gemini"
	defaultOpenAICompatibleBaseURL  = "https://api.openai.com/v1"
	defaultAnthropicBaseURL         = "https://api.anthropic.com/v1"
	defaultGeminiBaseURL            = "https://generativelanguage.googleapis.com/v1beta"
	aiAgentAllowInsecureHTTPEnv     = "APEXLOAD_AI_AGENT_ALLOW_INSECURE_HTTP"
	maxAIAgentSystemPromptRunes     = 4000
	maxAIAgentModelRunes            = 256
	maxAIAgentCACertFileRunes       = 1024
	aiAgentMinTimeoutSeconds        = 1
	aiAgentMaxTimeoutSeconds        = 120
	aiAgentDefaultTimeoutSeconds    = 30
	aiAgentMinMaxTokens             = 64
	aiAgentMaxMaxTokens             = 8192
	aiAgentDefaultMaxTokens         = 2048
)

// AIAgentSettings is the global (system-admin-owned) configuration for the
// Runtime settings LLM companion agent. Any API key is stored either via a
// controller environment variable named in APIKeyEnvVar or separately wrapped
// with pkg/keywrap under ai_agent_credentials — never inside SystemSettings.
type AIAgentSettings struct {
	Enabled        bool     `json:"enabled"`
	Provider       string   `json:"provider,omitempty"`
	BaseURL        string   `json:"base_url,omitempty"`
	Model          string   `json:"model,omitempty"`
	APIKeyEnvVar   string   `json:"api_key_env_var,omitempty"`
	CACertFile     string   `json:"ca_cert_file,omitempty"`
	SystemPrompt   string   `json:"system_prompt,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
	MaxTokens      int      `json:"max_tokens,omitempty"`
	Temperature    *float64 `json:"temperature,omitempty"`
}

func defaultAIAgentSettings() AIAgentSettings {
	return AIAgentSettings{
		Enabled:        false,
		Provider:       aiAgentProviderOpenAICompatible,
		BaseURL:        defaultOpenAICompatibleBaseURL,
		TimeoutSeconds: aiAgentDefaultTimeoutSeconds,
		MaxTokens:      aiAgentDefaultMaxTokens,
	}
}

func normalizeAIAgentProvider(provider string) string {
	provider = strings.ToLower(strings.TrimSpace(provider))
	provider = strings.ReplaceAll(provider, "-", "_")
	return provider
}

func isSupportedAIAgentProvider(provider string) bool {
	switch normalizeAIAgentProvider(provider) {
	case aiAgentProviderOpenAICompatible, aiAgentProviderAnthropic, aiAgentProviderGemini:
		return true
	default:
		return false
	}
}

func defaultBaseURLForAIAgentProvider(provider string) string {
	switch normalizeAIAgentProvider(provider) {
	case aiAgentProviderOpenAICompatible:
		return defaultOpenAICompatibleBaseURL
	case aiAgentProviderAnthropic:
		return defaultAnthropicBaseURL
	case aiAgentProviderGemini:
		return defaultGeminiBaseURL
	default:
		return ""
	}
}

func cloneAIAgentSettings(in AIAgentSettings) AIAgentSettings {
	out := in
	if in.Temperature != nil {
		v := *in.Temperature
		out.Temperature = &v
	}
	return out
}

func normalizeAIAgentSettings(in AIAgentSettings) AIAgentSettings {
	defaults := defaultAIAgentSettings()
	out := cloneAIAgentSettings(in)
	out.Provider = normalizeAIAgentProvider(out.Provider)
	if out.Provider == "" {
		out.Provider = defaults.Provider
	}
	out.BaseURL = strings.TrimRight(strings.TrimSpace(out.BaseURL), "/")
	if out.BaseURL == "" {
		out.BaseURL = defaultBaseURLForAIAgentProvider(out.Provider)
	}
	out.Model = strings.TrimSpace(out.Model)
	out.APIKeyEnvVar = strings.TrimSpace(out.APIKeyEnvVar)
	out.CACertFile = strings.TrimSpace(out.CACertFile)
	out.SystemPrompt = strings.TrimSpace(out.SystemPrompt)
	if out.TimeoutSeconds == 0 {
		out.TimeoutSeconds = defaults.TimeoutSeconds
	}
	if out.MaxTokens == 0 {
		out.MaxTokens = defaults.MaxTokens
	}
	return out
}

func (a AIAgentSettings) allowlistHosts() []string {
	parsed, err := url.Parse(strings.TrimSpace(a.BaseURL))
	if err != nil || parsed.Hostname() == "" {
		return nil
	}
	return []string{parsed.Hostname()}
}

func (a AIAgentSettings) envAPIKey() string {
	name := strings.TrimSpace(a.APIKeyEnvVar)
	if name == "" || !strings.HasPrefix(name, "APEXLOAD_") || !validSecretEnvVarName(name) {
		return ""
	}
	return strings.TrimSpace(envValue(name))
}

func (a AIAgentSettings) hasEnvAPIKey() bool {
	return a.envAPIKey() != ""
}

func containsControlChars(s string) bool {
	for _, r := range s {
		if r == '\x00' || r == '\r' || r == '\n' {
			return true
		}
	}
	return false
}

func isAIAgentBlockedMetadataHost(host string) bool {
	normalized := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if normalized == "" {
		return false
	}
	// "metadata" is the GCE short name that the instance's DNS search path
	// resolves to the metadata server.
	if normalized == "metadata" || normalized == "metadata.google.internal" || normalized == "metadata.goog" {
		return true
	}
	// A zoned IPv6 literal (fe80::1%eth0) does not parse until the zone is
	// stripped; the zone never makes a link-local address acceptable.
	if zone := strings.IndexByte(normalized, '%'); zone >= 0 {
		normalized = normalized[:zone]
	}
	if ip := net.ParseIP(normalized); ip != nil {
		return isAIAgentBlockedMetadataIP(ip)
	}
	return false
}

// isAIAgentBlockedMetadataIP reports whether a (resolved) address is a
// link-local or cloud metadata endpoint. Private ranges stay allowed so an
// operator can point the agent at an internal model gateway.
func isAIAgentBlockedMetadataIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.Equal(net.ParseIP("fd00:ec2::254"))
}

func validateAIAgentEndpointSyntax(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("ai_agent.base_url must be a valid http(s) URL")
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return nil, fmt.Errorf("ai_agent.base_url scheme must be http or https")
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("ai_agent.base_url must not contain userinfo credentials")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("ai_agent.base_url must not contain a query string or fragment")
	}
	host := parsed.Hostname()
	if host == "" {
		return nil, fmt.Errorf("ai_agent.base_url must include a hostname")
	}
	if isAIAgentBlockedMetadataHost(host) {
		return nil, fmt.Errorf("ai_agent.base_url must not target a link-local or metadata host")
	}
	allow := map[string]struct{}{strings.ToLower(host): {}}
	if err := validateOutboundURLAllowingHosts(parsed.String(), allow); err != nil {
		return nil, fmt.Errorf("ai_agent.base_url %w", err)
	}
	return parsed, nil
}

func validateAIAgentTransportURL(settings AIAgentSettings) error {
	settings = normalizeAIAgentSettings(settings)
	parsed, err := validateAIAgentEndpointSyntax(settings.BaseURL)
	if err != nil {
		return err
	}
	if productionMode() && !strings.EqualFold(parsed.Scheme, "https") && !envBool(aiAgentAllowInsecureHTTPEnv) {
		return fmt.Errorf("ai_agent.base_url must use https in production; set %s=true only for isolated development", aiAgentAllowInsecureHTTPEnv)
	}
	return nil
}

func validateAIAgentSettings(settings AIAgentSettings) error {
	settings = normalizeAIAgentSettings(settings)
	if !isSupportedAIAgentProvider(settings.Provider) {
		return fmt.Errorf("ai_agent.provider must be one of %q, %q, or %q", aiAgentProviderOpenAICompatible, aiAgentProviderAnthropic, aiAgentProviderGemini)
	}
	if settings.TimeoutSeconds < aiAgentMinTimeoutSeconds || settings.TimeoutSeconds > aiAgentMaxTimeoutSeconds {
		return fmt.Errorf("ai_agent.timeout_seconds must be between %d and %d", aiAgentMinTimeoutSeconds, aiAgentMaxTimeoutSeconds)
	}
	if settings.MaxTokens < aiAgentMinMaxTokens || settings.MaxTokens > aiAgentMaxMaxTokens {
		return fmt.Errorf("ai_agent.max_tokens must be between %d and %d", aiAgentMinMaxTokens, aiAgentMaxMaxTokens)
	}
	if settings.Temperature != nil {
		maxTemp := 2.0
		if settings.Provider == aiAgentProviderAnthropic {
			maxTemp = 1.0
		}
		t := *settings.Temperature
		if math.IsNaN(t) || math.IsInf(t, 0) || t < 0 || t > maxTemp {
			return fmt.Errorf("ai_agent.temperature must be between 0 and %g", maxTemp)
		}
	}
	if settings.APIKeyEnvVar != "" {
		if !validSecretEnvVarName(settings.APIKeyEnvVar) || !strings.HasPrefix(settings.APIKeyEnvVar, "APEXLOAD_") {
			return fmt.Errorf("ai_agent.api_key_env_var must be a valid environment variable name starting with APEXLOAD_")
		}
	}
	if containsControlChars(settings.Model) || utf8.RuneCountInString(settings.Model) > maxAIAgentModelRunes {
		return fmt.Errorf("ai_agent.model is invalid or exceeds %d characters", maxAIAgentModelRunes)
	}
	if containsControlChars(settings.CACertFile) || utf8.RuneCountInString(settings.CACertFile) > maxAIAgentCACertFileRunes {
		return fmt.Errorf("ai_agent.ca_cert_file is invalid")
	}
	if utf8.RuneCountInString(settings.SystemPrompt) > maxAIAgentSystemPromptRunes {
		return fmt.Errorf("ai_agent.system_prompt must not exceed %d characters", maxAIAgentSystemPromptRunes)
	}
	parsed, err := validateAIAgentEndpointSyntax(settings.BaseURL)
	if err != nil {
		return err
	}
	if !settings.Enabled {
		return nil
	}
	if settings.Model == "" {
		return fmt.Errorf("ai_agent.model is required when ai_agent is enabled")
	}
	if productionMode() && !strings.EqualFold(parsed.Scheme, "https") && !envBool(aiAgentAllowInsecureHTTPEnv) {
		return fmt.Errorf("ai_agent.base_url must use https in production; set %s=true only for isolated development", aiAgentAllowInsecureHTTPEnv)
	}
	return nil
}
