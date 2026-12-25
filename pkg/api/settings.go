package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/storage"
)

const systemSettingsStoreKey = "system_settings"

const systemSettingsAuthRefreshInterval = 2 * time.Second

var errSystemSettingsApplyContended = errors.New("system settings apply contended")

const redactedSecretConfiguredField = "has_api_token"

const (
	defaultTelemetrySampleAgeBudgetMs           = 2000.0
	defaultTelemetryGeneratorProcessingBudgetMs = 500.0
	defaultTelemetryTransportBudgetMs           = 500.0
	defaultTelemetryControllerFanoutBudgetMs    = 500.0
	defaultTelemetryBrowserRenderBudgetMs       = 500.0
)

type SystemSettings struct {
	// Revision is an internal opaque nonce persisted atomically with the settings
	// document. Public handlers project it as "revision" and an ETag, never as
	// "_revision".
	Revision          string                    `json:"_revision,omitempty"`
	General           GeneralSettings           `json:"general"`
	Thresholds        ThresholdSettings         `json:"thresholds"`
	CapacityPlanning  CapacityPlanningSettings  `json:"capacity_planning"`
	ArchiveRetention  ArchiveRetentionSettings  `json:"archive_retention"`
	ScheduleDefaults  ScheduleDefaultsSettings  `json:"schedule_defaults"`
	Notifications     NotificationsSettings     `json:"notifications"`
	Auth              AuthSettings              `json:"auth"`
	GitHub            GitHubSettings            `json:"github"`
	Prometheus        PrometheusSettings        `json:"prometheus"`
	OpenSearch        OpenSearchSettings        `json:"opensearch"`
	Grafana           GrafanaSettings           `json:"grafana"`
	PowerBI           PowerBISettings           `json:"powerbi"`
	Confluence        ConfluenceSystemSettings  `json:"confluence"`
	AIAgent           AIAgentSettings           `json:"ai_agent"`
	AdminSupport      AdminSupportSettings      `json:"admin_support"`
	ClientApp         ClientAppSettings         `json:"client_app"`
	ClientDownloads   ClientDownloadsSettings   `json:"client_downloads"`
	ScriptImports     ScriptImportSettings      `json:"script_imports"`
	ControllerScaling ControllerScalingSettings `json:"controller_scaling,omitzero"`
	MetricSLAs        MetricSLASettings         `json:"metric_slas"`
}

// MetricSLASettings holds the deployment-wide metric SLA defaults. A default
// selects a metric by name and unit and applies to every run that reports it;
// scenarios inherit, override or turn off each default. A run freezes the set
// in force when it starts, so editing defaults never changes a started run.
type MetricSLASettings struct {
	Defaults []analysis.MetricSLA `json:"defaults"`
}

// ControllerScalingSettings configures per-controller load thresholds and
// hysteresis used for multi-controller placement, scale-out, and scale-in.
type ControllerScalingSettings struct {
	PlacementThreshold            float64 `json:"placement_threshold"`
	ScaleOutThreshold             float64 `json:"scale_out_threshold"`
	ReleaseHysteresis             float64 `json:"release_hysteresis"`
	MaxActiveMetricStreamsPerSlot int     `json:"max_active_metric_streams_per_slot"`
	MaxHostedSessionsPerSlot      int     `json:"max_hosted_sessions_per_slot"`
	ScaleOutCooldownSeconds       int     `json:"scale_out_cooldown_seconds"`
	ScaleInCooldownSeconds        int     `json:"scale_in_cooldown_seconds"`
	MaxSlots                      int     `json:"max_slots,omitempty"`
	Standbys                      *int    `json:"standbys,omitempty"`
}

// ScriptImportSettings contains system-admin policy gates for importing
// credential material. Source migration is deliberately disabled by default;
// ordinary imports still create portable {{secret.*}} bindings.
type ScriptImportSettings struct {
	AllowSourceSecretMigration bool `json:"allow_source_secret_migration"`
	// AllowRetainedCredentialTransportEdits lets authors change the proxy and
	// TLS settings of a script that keeps imported credentials. It is off by
	// default: an editor who cannot read a retained credential could otherwise
	// route it through a proxy they control. Enable it where every editor is
	// trusted with the imported credentials (for example a test environment).
	AllowRetainedCredentialTransportEdits bool `json:"allow_retained_credential_transport_edits"`
}

// GitHubSettings is the global (admin-owned) configuration for the GitHub script
// sync integration. The OAuth client_secret is never stored here — only the name
// of the environment variable that holds it, mirroring AuthSettings. The base
// URLs default to github.com but are pointed at a self-hosted GitHub Enterprise
// Server (e.g. https://ghe.example.com/api/v3) in production.
type GitHubSettings struct {
	Enabled               bool     `json:"enabled"`
	ClientID              string   `json:"client_id,omitempty"`
	ClientSecretEnvVar    string   `json:"client_secret_env_var,omitempty"`
	AppID                 int64    `json:"app_id,omitempty"`
	AppSlug               string   `json:"app_slug,omitempty"`
	AppPrivateKeyEnvVar   string   `json:"app_private_key_env_var,omitempty"`
	AppPrivateKeyFile     string   `json:"app_private_key_file,omitempty"`
	WebhookSecretEnvVar   string   `json:"webhook_secret_env_var,omitempty"`
	PATEnvVar             string   `json:"pat_env_var,omitempty"`
	AutomationMode        string   `json:"automation_mode,omitempty"`
	ChecksEnabled         bool     `json:"checks_enabled,omitempty"`
	APIBaseURL            string   `json:"api_base_url,omitempty"` // e.g. https://ghe.example.com/api/v3
	WebBaseURL            string   `json:"web_base_url,omitempty"` // e.g. https://ghe.example.com
	CACertFile            string   `json:"ca_cert_file,omitempty"`
	TLSInsecureSkipVerify bool     `json:"tls_insecure_skip_verify,omitempty"`
	Scopes                []string `json:"scopes,omitempty"`
	DefaultRepo           string   `json:"default_repo,omitempty"`
	DefaultBranch         string   `json:"default_branch,omitempty"`
	PathTemplate          string   `json:"path_template,omitempty"`
}

type PrometheusSettings struct {
	Enabled           bool   `json:"enabled"`
	BaseURL           string `json:"base_url,omitempty"`
	TimeoutSeconds    int    `json:"timeout_seconds,omitempty"`
	BearerTokenEnvVar string `json:"bearer_token_env_var,omitempty"`
	AllowLabelValues  bool   `json:"allow_label_values"`
}

type OpenSearchSettings struct {
	Enabled           bool   `json:"enabled"`
	BaseURL           string `json:"base_url,omitempty"`
	TimeoutSeconds    int    `json:"timeout_seconds,omitempty"`
	Username          string `json:"username,omitempty"`
	PasswordEnvVar    string `json:"password_env_var,omitempty"`
	BearerTokenEnvVar string `json:"bearer_token_env_var,omitempty"`
}

func normalizeOpenSearchSettings(in OpenSearchSettings) OpenSearchSettings {
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	in.Username = strings.TrimSpace(in.Username)
	in.PasswordEnvVar = strings.TrimSpace(in.PasswordEnvVar)
	in.BearerTokenEnvVar = strings.TrimSpace(in.BearerTokenEnvVar)
	if in.TimeoutSeconds == 0 {
		in.TimeoutSeconds = 10
	}
	return in
}

func (o OpenSearchSettings) allowlistHosts() []string {
	parsed, err := url.Parse(strings.TrimSpace(o.BaseURL))
	if err != nil || parsed.Hostname() == "" {
		return nil
	}
	return []string{parsed.Hostname()}
}

func (o OpenSearchSettings) bearerToken() string {
	return strings.TrimSpace(envValue(o.BearerTokenEnvVar))
}

func (o OpenSearchSettings) password() string {
	return strings.TrimSpace(envValue(o.PasswordEnvVar))
}

type GrafanaSettings struct {
	Enabled                   bool   `json:"enabled"`
	BaseURL                   string `json:"base_url,omitempty"`
	ServiceAccountTokenEnvVar string `json:"service_account_token_env_var,omitempty"`
	TimeoutSeconds            int    `json:"timeout_seconds,omitempty"`
}

func normalizeGrafanaSettings(in GrafanaSettings) GrafanaSettings {
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	in.ServiceAccountTokenEnvVar = strings.TrimSpace(in.ServiceAccountTokenEnvVar)
	if in.TimeoutSeconds == 0 {
		in.TimeoutSeconds = 10
	}
	return in
}

func (g GrafanaSettings) token() string {
	if strings.TrimSpace(g.ServiceAccountTokenEnvVar) == "" {
		return ""
	}
	return strings.TrimSpace(envValue(g.ServiceAccountTokenEnvVar))
}

func (g GrafanaSettings) allowlistHosts() []string {
	parsed, err := url.Parse(strings.TrimSpace(g.BaseURL))
	if err != nil || parsed.Hostname() == "" {
		return nil
	}
	return []string{parsed.Hostname()}
}

type ClientAppSettings struct {
	Availability string `json:"availability"`
}

// ClientDownloadsSettings gates whether the dashboard offers downloadable client
// software (the local Recording Agent and the desktop app). When disabled, the
// header download button is hidden AND the download endpoints fail closed (403).
// It defaults to enabled — admins opt out, mirroring the user-facing wording
// "appears unless an admin has disabled it".
type ClientDownloadsSettings struct {
	Enabled bool `json:"enabled"`
}

const (
	defaultGitHubAPIBaseURL = "https://api.github.com"
	defaultGitHubWebBaseURL = "https://github.com"
	defaultGitHubBranch     = "main"
	defaultGitHubPathTmpl   = "apexload/scripts/{project}/{ref_key}.json"
	defaultGitHubAutoMode   = "app_oauth_pat"
	githubTokenKeyEnvVar    = "APEXLOAD_GITHUB_TOKEN_KEY"
	clientAppEnabled        = "enabled"
	clientAppDisabled       = "disabled"
)

func defaultGitHubSettings() GitHubSettings {
	return GitHubSettings{
		Enabled:        false,
		APIBaseURL:     defaultGitHubAPIBaseURL,
		WebBaseURL:     defaultGitHubWebBaseURL,
		AutomationMode: defaultGitHubAutoMode,
		Scopes:         []string{"repo"},
		DefaultBranch:  defaultGitHubBranch,
		PathTemplate:   defaultGitHubPathTmpl,
	}
}

func defaultPrometheusSettings() PrometheusSettings {
	baseURL := strings.TrimRight(strings.TrimSpace(envValue("APEXLOAD_PROMETHEUS_URL")), "/")
	return PrometheusSettings{
		Enabled:        baseURL != "",
		BaseURL:        baseURL,
		TimeoutSeconds: 5,
	}
}

func defaultClientAppSettings() ClientAppSettings {
	return ClientAppSettings{Availability: clientAppDisabled}
}

func defaultClientDownloadsSettings() ClientDownloadsSettings {
	return ClientDownloadsSettings{Enabled: true}
}

// normalizeClientDownloadsSettings is a no-op today (a bool has no invalid
// states) but exists for symmetry with the other settings sections and to give
// future fields a single normalization point.
func normalizeClientDownloadsSettings(in ClientDownloadsSettings) ClientDownloadsSettings {
	return in
}

func clientDownloadsEnabled(settings ClientDownloadsSettings) bool {
	return settings.Enabled
}

func normalizeClientAppSettings(in ClientAppSettings) ClientAppSettings {
	out := in
	out.Availability = strings.ToLower(strings.TrimSpace(out.Availability))
	if out.Availability == "" {
		out.Availability = clientAppDisabled
	}
	return out
}

func clientAppAvailable(settings ClientAppSettings) bool {
	return normalizeClientAppSettings(settings).Availability == clientAppEnabled
}

// normalizePrometheusSettings fills in defaults for the base URL and timeout but
// is FAITHFUL to the Enabled flag it is given — it never silently re-enables a
// disabled section. The default-enable behavior when APEXLOAD_PROMETHEUS_URL is
// set is applied only where presence can be determined: at fresh-install
// defaults (defaultPrometheusSettings) and at legacy-store migration
// (loadSystemSettings). This is what lets an admin persist Prometheus=disabled
// even while the env URL is configured.
func normalizePrometheusSettings(in PrometheusSettings) PrometheusSettings {
	defaults := defaultPrometheusSettings()
	out := in
	out.BaseURL = strings.TrimRight(strings.TrimSpace(out.BaseURL), "/")
	out.BearerTokenEnvVar = strings.TrimSpace(out.BearerTokenEnvVar)
	if out.BaseURL == "" && defaults.BaseURL != "" {
		out.BaseURL = defaults.BaseURL
	}
	if out.TimeoutSeconds == 0 {
		out.TimeoutSeconds = defaults.TimeoutSeconds
	}
	return out
}

// bearerToken resolves the Prometheus credential at request time. Only the
// environment-variable name is persisted in system settings; the secret value never
// crosses the settings API or a durable storage boundary.
func (p PrometheusSettings) bearerToken() string {
	if strings.TrimSpace(p.BearerTokenEnvVar) == "" {
		return ""
	}
	return strings.TrimSpace(envValue(p.BearerTokenEnvVar))
}

func validSecretEnvVarName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return true
	}
	for i, r := range name {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

// rawJSONHasKey reports whether the top-level JSON object in raw contains key.
// Used to distinguish an omitted section (inherit default) from an explicitly
// provided one (respect as given, including an explicit disable). Matching is
// case-insensitive to mirror encoding/json field matching: a body sent as
// {"Auth": ...} decodes into the Auth section, so it must count as present —
// an exact-only probe would silently discard the caller's block with a 200.
func rawJSONHasKey(raw string, key string) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return false
	}
	if _, ok := fields[key]; ok {
		return true
	}
	for candidate := range fields {
		if strings.EqualFold(candidate, key) {
			return true
		}
	}
	return false
}

// rawJSONSectionHasKey reports whether the top-level object in raw contains
// section and that section contains key. Used where a zero value is a legal
// explicit choice (e.g. capacity_planning.headroom_pct: 0) that must be
// distinguished from a legacy blob persisted before the field existed.
// Case-insensitive like rawJSONHasKey, mirroring encoding/json matching.
func rawJSONSectionHasKey(raw string, section string, key string) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return false
	}
	sectionRaw, ok := fields[section]
	if !ok {
		for candidate, value := range fields {
			if strings.EqualFold(candidate, section) {
				sectionRaw = value
				ok = true
				break
			}
		}
	}
	if !ok {
		return false
	}
	var sectionFields map[string]json.RawMessage
	if err := json.Unmarshal(sectionRaw, &sectionFields); err != nil {
		return false
	}
	if _, ok := sectionFields[key]; ok {
		return true
	}
	for candidate := range sectionFields {
		if strings.EqualFold(candidate, key) {
			return true
		}
	}
	return false
}

func (p PrometheusSettings) allowlistHosts() []string {
	parsed, err := url.Parse(strings.TrimSpace(p.BaseURL))
	if err != nil || parsed.Hostname() == "" {
		return nil
	}
	return []string{parsed.Hostname()}
}

func normalizeGitHubSettings(in GitHubSettings) GitHubSettings {
	out := in
	out.ClientID = strings.TrimSpace(out.ClientID)
	out.ClientSecretEnvVar = strings.TrimSpace(out.ClientSecretEnvVar)
	out.AppSlug = strings.TrimSpace(out.AppSlug)
	out.AppPrivateKeyEnvVar = strings.TrimSpace(out.AppPrivateKeyEnvVar)
	out.AppPrivateKeyFile = strings.TrimSpace(out.AppPrivateKeyFile)
	out.WebhookSecretEnvVar = strings.TrimSpace(out.WebhookSecretEnvVar)
	out.PATEnvVar = strings.TrimSpace(out.PATEnvVar)
	out.AutomationMode = strings.ToLower(strings.TrimSpace(out.AutomationMode))
	out.APIBaseURL = strings.TrimRight(strings.TrimSpace(out.APIBaseURL), "/")
	out.WebBaseURL = strings.TrimRight(strings.TrimSpace(out.WebBaseURL), "/")
	out.CACertFile = strings.TrimSpace(out.CACertFile)
	out.DefaultRepo = strings.TrimSpace(out.DefaultRepo)
	out.DefaultBranch = strings.TrimSpace(out.DefaultBranch)
	out.PathTemplate = strings.TrimSpace(out.PathTemplate)
	if out.AutomationMode == "" {
		out.AutomationMode = defaultGitHubAutoMode
	}
	if out.APIBaseURL == "" {
		out.APIBaseURL = defaultGitHubAPIBaseURL
	}
	if out.WebBaseURL == "" {
		out.WebBaseURL = defaultGitHubWebBaseURL
	}
	if out.DefaultBranch == "" {
		out.DefaultBranch = defaultGitHubBranch
	}
	if out.PathTemplate == "" {
		out.PathTemplate = defaultGitHubPathTmpl
	}
	out.Scopes = normalizeGitHubScopes(out.Scopes)
	return out
}

func normalizeGitHubScopes(scopes []string) []string {
	seen := make(map[string]struct{}, len(scopes))
	out := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		trimmed := strings.ToLower(strings.TrimSpace(scope))
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return []string{"repo"}
	}
	return out
}

// clientSecret resolves the OAuth client secret from the configured environment
// variable. The secret is never persisted or serialized — only the env var name is.
func (g GitHubSettings) clientSecret() string {
	if strings.TrimSpace(g.ClientSecretEnvVar) == "" {
		return ""
	}
	return strings.TrimSpace(envValue(g.ClientSecretEnvVar))
}

// oauthConfigured reports whether the integration is enabled and the OAuth App
// client id + secret are both available (so the connect flow can run).
func (g GitHubSettings) oauthConfigured() bool {
	return g.Enabled && strings.TrimSpace(g.ClientID) != "" && g.clientSecret() != ""
}

func (g GitHubSettings) appPrivateKey() string {
	if strings.TrimSpace(g.AppPrivateKeyEnvVar) != "" {
		if value := strings.TrimSpace(envValue(g.AppPrivateKeyEnvVar)); value != "" {
			return value
		}
	}
	if strings.TrimSpace(g.AppPrivateKeyFile) != "" {
		return strings.TrimSpace(g.AppPrivateKeyFile)
	}
	return ""
}

func (g GitHubSettings) appConfigured() bool {
	return g.Enabled && g.AppID > 0 && strings.TrimSpace(g.appPrivateKey()) != ""
}

func (g GitHubSettings) webhookSecret() string {
	if strings.TrimSpace(g.WebhookSecretEnvVar) == "" {
		return ""
	}
	return strings.TrimSpace(envValue(g.WebhookSecretEnvVar))
}

func (g GitHubSettings) validatedWebhookSecret() (string, error) {
	envVar := strings.TrimSpace(g.WebhookSecretEnvVar)
	if envVar == "" {
		return "", errors.New("github webhook secret environment variable is not configured")
	}
	secret := g.webhookSecret()
	if secret == "" {
		return "", fmt.Errorf("github webhook secret environment variable %q is empty", envVar)
	}
	if productionMode() && len([]byte(secret)) < productionSecretMinBytes {
		return "", fmt.Errorf("github webhook secret environment variable %q must contain at least %d bytes in production", envVar, productionSecretMinBytes)
	}
	return secret, nil
}

func (g GitHubSettings) webhookConfigured() bool {
	if !g.Enabled {
		return false
	}
	_, err := g.validatedWebhookSecret()
	return err == nil
}

func (g GitHubSettings) patToken() string {
	if strings.TrimSpace(g.PATEnvVar) == "" {
		return ""
	}
	return strings.TrimSpace(envValue(g.PATEnvVar))
}

func (g GitHubSettings) patConfigured() bool {
	return g.Enabled && g.patToken() != ""
}

// allowlistHosts returns the hostnames (no port) of the configured GitHub
// endpoints, used to seed the host-scoped SSRF egress allowance so a private
// GHES host can be reached without opening general private egress.
func (g GitHubSettings) allowlistHosts() []string {
	hosts := make([]string, 0, 2)
	for _, raw := range []string{g.APIBaseURL, g.WebBaseURL} {
		if parsed, err := url.Parse(strings.TrimSpace(raw)); err == nil && parsed.Hostname() != "" {
			hosts = append(hosts, parsed.Hostname())
		}
	}
	return hosts
}

type GeneralSettings struct {
	APIEndpoint                  string `json:"api_endpoint"`
	MaxConcurrentTests           int    `json:"max_concurrent_tests"`
	MetricsIntervalSeconds       int    `json:"metrics_interval_seconds"`
	UsageSnapshotIntervalSeconds int    `json:"usage_snapshot_interval_seconds,omitempty"`
}

type ThresholdSettings struct {
	// MaxErrorRatePct changes run state: a breach requests an automatic stop in
	// addition to the live alert. MaxP99LatencyMs can also stop a run, but only
	// when the opt-in P99LatencyStopConsecutiveSamples below is set; the
	// remaining SLA thresholds raise live threshold_alert events (and
	// notification webhooks) without ever stopping a run.
	MaxErrorRatePct *float64 `json:"max_error_rate_pct,omitempty"`
	MaxP99LatencyMs *float64 `json:"max_p99_latency_ms,omitempty"`
	// P99LatencyStopConsecutiveSamples auto-stops a run after this many
	// consecutive metrics evaluations with P99 above max_p99_latency_ms.
	// Evaluation cadence is one per general.metrics_interval_seconds on local
	// runs but a fixed ~1s on distributed runs (the distributed publish gate),
	// so with a non-default interval the sustained window differs per backend.
	// nil or 0 disables the auto-stop and keeps the P99 threshold alert-only.
	// Paused/baseline windows report non-breaching samples and naturally reset
	// the streak.
	P99LatencyStopConsecutiveSamples *int `json:"p99_latency_stop_consecutive_samples,omitempty"`
	// PhaseLatency are phase-aware latency thresholds (for example connect
	// P95 above 500 ms), alert-only unless a rule sets its stop sample count.
	// Unknown phase data never breaches one.
	PhaseLatency             []PhaseLatencyThreshold `json:"phase_latency,omitempty"`
	MaxAvgServerProcessingMs *float64                `json:"max_avg_server_processing_ms,omitempty"`
	MaxAvgTransferMs         *float64                `json:"max_avg_transfer_ms,omitempty"`
	// The five telemetry budgets are tri-state: omitted/nil means "default
	// budget" (backfilled by normalizeThresholdSettings), an explicit 0 disables
	// that budget's diagnostics, and a positive value is a custom budget.
	MaxTelemetrySampleAgeMs        *float64 `json:"max_telemetry_sample_age_ms,omitempty"`
	MaxTelemetryGeneratorLagMs     *float64 `json:"max_telemetry_generator_lag_ms,omitempty"`
	MaxTelemetryTransportLagMs     *float64 `json:"max_telemetry_transport_lag_ms,omitempty"`
	MaxTelemetryControllerFanoutMs *float64 `json:"max_telemetry_controller_fanout_ms,omitempty"`
	MaxTelemetryBrowserRenderLagMs *float64 `json:"max_telemetry_browser_render_lag_ms,omitempty"`
	// The fleet slot floors affect fleet alerts (and their webhooks) only. The
	// per-generator capacity_state badge is a relative heuristic (20% of that
	// generator's own capacity, or the generator's self-reported state) so it
	// stays meaningful across heterogeneous generator sizes; these absolute
	// floors deliberately do not rewrite it. When both are set, saturated must
	// be strictly below constrained or the constrained tier is unreachable.
	FleetConstrainedAvailableSlots *int `json:"fleet_constrained_available_slots,omitempty"`
	FleetSaturatedAvailableSlots   *int `json:"fleet_saturated_available_slots,omitempty"`
}

type CapacityPlanningSettings struct {
	PodReservationsEnabled bool                      `json:"pod_reservations_enabled"`
	HeadroomPct            float64                   `json:"headroom_pct"`
	Generator              GeneratorCapacitySettings `json:"generator"`
	Availability           AvailabilitySettings      `json:"availability"`
	Reservations           []CapacityReservation     `json:"reservations,omitempty"`
}

type GeneratorCapacitySettings struct {
	CPUCores    float64 `json:"cpu_cores"`
	MemoryMB    int     `json:"memory_mb"`
	NetworkMbps float64 `json:"network_mbps"`
	MaxVUsers   int     `json:"max_vusers"`
}

type AvailabilitySettings struct {
	Source                        string `json:"source"`
	ConfiguredAvailableGenerators int    `json:"configured_available_generators"`
}

type CapacityReservation struct {
	ProjectID          string `json:"project_id"`
	ReservedGenerators int    `json:"reserved_generators"`
	// PoolID scopes a reservation to one fleet pool's capacity envelope instead of
	// the global pool. Empty (the default) means a global reservation, unchanged.
	// Pool-scoped reservations are excluded from the global reservation math and
	// enforced separately against the pool's member capacity.
	PoolID string `json:"pool_id,omitempty"`
	// StartsAt/EndsAt make a reservation a timeslot: it is only active within the
	// window. Either bound may be nil for an open-ended window; both nil means the
	// reservation is always active (backward compatible).
	StartsAt *time.Time `json:"starts_at,omitempty"`
	EndsAt   *time.Time `json:"ends_at,omitempty"`
}

type ArchiveRetentionSettings struct {
	Enabled              bool                     `json:"enabled"`
	DefaultRetentionDays int                      `json:"default_retention_days"`
	Policies             []ArchiveRetentionPolicy `json:"policies,omitempty"`
	// HARRetentionDays governs scrubbed browser HAR diagnostic artifacts
	// (har_capture policies). HAR-with-bodies is the most sensitive artifact
	// class, so it defaults shorter than run archives (7 days).
	HARRetentionDays int `json:"har_retention_days,omitempty"`
	// DeviceEvidenceRetentionDays is how many days after a run its device
	// screen recordings, screenshots and device logs are served and kept
	// (0 = 7 days, -1 = as long as the archive). They can show personal
	// data, so they are then deleted from the archive, whether or not
	// Enabled is set. A compliance policy that keeps the run longer keeps
	// them too.
	DeviceEvidenceRetentionDays int `json:"device_evidence_retention_days,omitempty"`
	// HARArtifactDir is where runtime HAR artifacts are swept from. Empty uses
	// the OS temp directory, the browser protocol's default artifact location.
	HARArtifactDir string `json:"har_artifact_dir,omitempty"`
}

type ArchiveRetentionPolicy struct {
	Name            string `json:"name,omitempty"`
	ProjectID       string `json:"project_id,omitempty"`
	ReleaseID       string `json:"release_id,omitempty"`
	RunStatus       string `json:"run_status,omitempty"`
	RunType         string `json:"run_type,omitempty"`
	ArtifactType    string `json:"artifact_type,omitempty"`
	ComplianceClass string `json:"compliance_class,omitempty"`
	Reason          string `json:"reason,omitempty"`
	RetentionDays   int    `json:"retention_days"`
}

type ScheduleDefaultsSettings struct {
	ApprovalPolicy        string `json:"approval_policy,omitempty"`
	MissedRunPolicy       string `json:"missed_run_policy,omitempty"`
	BlackoutStartTime     string `json:"blackout_start_time,omitempty"`
	BlackoutEndTime       string `json:"blackout_end_time,omitempty"`
	AvailabilityStartTime string `json:"availability_start_time,omitempty"`
	AvailabilityEndTime   string `json:"availability_end_time,omitempty"`
}

type AuthSettings struct {
	Provider                 string   `json:"provider,omitempty"`
	EntraTenantID            string   `json:"entra_tenant_id,omitempty"`
	EntraCloud               string   `json:"entra_cloud,omitempty"`
	SessionMaxAgeSeconds     int      `json:"session_max_age_seconds,omitempty"`
	AutoRedirect             bool     `json:"auto_redirect,omitempty"`
	JITProvisioning          *bool    `json:"jit_provisioning,omitempty"`
	SingleSignOut            *bool    `json:"single_sign_out,omitempty"`
	GraphEnabled             bool     `json:"graph_enabled,omitempty"`
	GraphSyncIntervalSeconds *int     `json:"graph_sync_interval_seconds,omitempty"`
	GraphCredentialType      string   `json:"graph_credential_type,omitempty"`
	GraphClientID            string   `json:"graph_client_id,omitempty"`
	GraphClientSecretEnvVar  string   `json:"graph_client_secret_env_var,omitempty"`
	Mode                     string   `json:"mode"`
	ProviderName             string   `json:"provider_name,omitempty"`
	LoginURL                 string   `json:"login_url,omitempty"`
	LogoutURL                string   `json:"logout_url,omitempty"`
	IssuerURL                string   `json:"issuer_url,omitempty"`
	ClientID                 string   `json:"client_id,omitempty"`
	ClientSecretEnvVar       string   `json:"client_secret_env_var,omitempty"`
	RedirectURL              string   `json:"redirect_url,omitempty"`
	Scopes                   []string `json:"scopes,omitempty"`
	RolesClaim               string   `json:"roles_claim,omitempty"`
	ProjectRolesClaim        string   `json:"project_roles_claim,omitempty"`
	DomainRolesClaim         string   `json:"domain_roles_claim,omitempty"`
	RepositoryRolesClaim     string   `json:"application_repository_roles_claim,omitempty"`
	SessionSecretEnvVar      string   `json:"session_secret_env_var,omitempty"`
	UserHeader               string   `json:"user_header,omitempty"`
	NameHeader               string   `json:"name_header,omitempty"`
	EmailHeader              string   `json:"email_header,omitempty"`
	RolesHeader              string   `json:"roles_header,omitempty"`
	ProjectRolesHeader       string   `json:"project_roles_header,omitempty"`
	DomainRolesHeader        string   `json:"domain_roles_header,omitempty"`
	RepositoryRolesHeader    string   `json:"application_repository_roles_header,omitempty"`
	// Trusted-proxy gate for trusted_headers mode (defense-in-depth against header
	// spoofing if the controller port is ever reachable directly). Identity headers are
	// honored only when the request arrives from a TrustedProxyCIDRs source OR carries a
	// constant-time-matching shared secret (env-var name in TrustedProxySecretEnvVar,
	// header X-APEXLoad-Proxy-Secret). In production at least one must be configured.
	TrustedProxyCIDRs        []string `json:"trusted_proxy_cidrs,omitempty"`
	TrustedProxySecretEnvVar string   `json:"trusted_proxy_secret_env_var,omitempty"`
}

const (
	capacityAvailabilityConfigured         = "configured"
	capacityAvailabilityConfiguredPlusLive = "configured_plus_live"
	authModeDev                            = "dev"
	authModeDisabled                       = "disabled"
	authModeLocal                          = "local"
	authModeTrustedHeaders                 = "trusted_headers"
	authModeOIDC                           = "oidc"
)

func defaultAuthSettings() AuthSettings {
	return AuthSettings{
		Mode:                  authModeDev,
		Scopes:                []string{"openid", "profile", "email"},
		RolesClaim:            "roles",
		ProjectRolesClaim:     "project_roles",
		DomainRolesClaim:      "domain_roles",
		RepositoryRolesClaim:  "application_repository_roles",
		SessionSecretEnvVar:   "APEXLOAD_AUTH_SESSION_SECRET",
		UserHeader:            "X-Auth-Request-User",
		NameHeader:            "X-Auth-Request-Name",
		EmailHeader:           "X-Auth-Request-Email",
		RolesHeader:           "X-APEXLoad-Roles",
		ProjectRolesHeader:    "X-APEXLoad-Project-Roles",
		DomainRolesHeader:     "X-APEXLoad-Domain-Roles",
		RepositoryRolesHeader: "X-APEXLoad-Application-Repository-Roles",
	}
}

func normalizeAuthSettings(in AuthSettings) AuthSettings {
	defaults := defaultAuthSettings()
	out := in
	out.Mode = strings.TrimSpace(out.Mode)
	out.ProviderName = strings.TrimSpace(out.ProviderName)
	out.LoginURL = strings.TrimSpace(out.LoginURL)
	out.LogoutURL = strings.TrimSpace(out.LogoutURL)
	out.IssuerURL = strings.TrimSpace(out.IssuerURL)
	out.ClientID = strings.TrimSpace(out.ClientID)
	out.ClientSecretEnvVar = strings.TrimSpace(out.ClientSecretEnvVar)
	out.RedirectURL = strings.TrimSpace(out.RedirectURL)
	out.RolesClaim = strings.TrimSpace(out.RolesClaim)
	out.ProjectRolesClaim = strings.TrimSpace(out.ProjectRolesClaim)
	out.DomainRolesClaim = strings.TrimSpace(out.DomainRolesClaim)
	out.RepositoryRolesClaim = strings.TrimSpace(out.RepositoryRolesClaim)
	out.SessionSecretEnvVar = strings.TrimSpace(out.SessionSecretEnvVar)
	out.TrustedProxyCIDRs = normalizeTrustedProxyCIDRs(out.TrustedProxyCIDRs)
	out.TrustedProxySecretEnvVar = strings.TrimSpace(out.TrustedProxySecretEnvVar)
	out.Scopes = normalizeAuthScopes(out.Scopes)
	if isAuthBypassMode(out.Mode) {
		out.Mode = defaults.Mode
	}
	if len(out.Scopes) == 0 {
		out.Scopes = append([]string(nil), defaults.Scopes...)
	}
	if out.RolesClaim == "" {
		out.RolesClaim = defaults.RolesClaim
	}
	if out.ProjectRolesClaim == "" {
		out.ProjectRolesClaim = defaults.ProjectRolesClaim
	}
	if out.DomainRolesClaim == "" {
		out.DomainRolesClaim = defaults.DomainRolesClaim
	}
	if out.RepositoryRolesClaim == "" {
		out.RepositoryRolesClaim = defaults.RepositoryRolesClaim
	}
	if out.SessionSecretEnvVar == "" {
		out.SessionSecretEnvVar = defaults.SessionSecretEnvVar
	}
	if out.UserHeader == "" {
		out.UserHeader = defaults.UserHeader
	}
	if out.NameHeader == "" {
		out.NameHeader = defaults.NameHeader
	}
	if out.EmailHeader == "" {
		out.EmailHeader = defaults.EmailHeader
	}
	if out.RolesHeader == "" {
		out.RolesHeader = defaults.RolesHeader
	}
	if out.ProjectRolesHeader == "" {
		out.ProjectRolesHeader = defaults.ProjectRolesHeader
	}
	if out.DomainRolesHeader == "" {
		out.DomainRolesHeader = defaults.DomainRolesHeader
	}
	if out.RepositoryRolesHeader == "" {
		out.RepositoryRolesHeader = defaults.RepositoryRolesHeader
	}
	normalizeEntraSettings(&out)
	return out
}

func isAuthBypassMode(mode string) bool {
	switch strings.TrimSpace(mode) {
	case "", authModeDev, authModeDisabled:
		return true
	default:
		return false
	}
}

func defaultSystemSettings(maxConcurrent int) SystemSettings {
	if maxConcurrent <= 0 {
		maxConcurrent = 10
	}
	return SystemSettings{
		General: GeneralSettings{
			APIEndpoint:                  ":8080",
			MaxConcurrentTests:           maxConcurrent,
			MetricsIntervalSeconds:       1,
			UsageSnapshotIntervalSeconds: 0,
		},
		Thresholds: defaultThresholdSettings(),
		CapacityPlanning: CapacityPlanningSettings{
			HeadroomPct: 20,
			Generator: GeneratorCapacitySettings{
				CPUCores:    4,
				MemoryMB:    8192,
				NetworkMbps: 1000,
				MaxVUsers:   10000,
			},
			Availability: AvailabilitySettings{
				Source:                        capacityAvailabilityConfigured,
				ConfiguredAvailableGenerators: 1,
			},
		},
		ArchiveRetention: ArchiveRetentionSettings{
			Enabled:              false,
			DefaultRetentionDays: 90,
		},
		ScheduleDefaults:  defaultScheduleDefaultsSettings(),
		Notifications:     NotificationsSettings{},
		Auth:              defaultAuthSettings(),
		GitHub:            defaultGitHubSettings(),
		Prometheus:        defaultPrometheusSettings(),
		OpenSearch:        normalizeOpenSearchSettings(OpenSearchSettings{}),
		Grafana:           normalizeGrafanaSettings(GrafanaSettings{}),
		PowerBI:           defaultPowerBISettings(),
		Confluence:        defaultConfluenceSystemSettings(),
		AIAgent:           defaultAIAgentSettings(),
		AdminSupport:      defaultAdminSupportSettings(),
		ClientApp:         defaultClientAppSettings(),
		ClientDownloads:   defaultClientDownloadsSettings(),
		ScriptImports:     ScriptImportSettings{},
		ControllerScaling: defaultControllerScalingSettings(),
		MetricSLAs:        MetricSLASettings{Defaults: []analysis.MetricSLA{}},
	}
}

func defaultControllerScalingSettings() ControllerScalingSettings {
	return ControllerScalingSettings{
		PlacementThreshold:            0.75,
		ScaleOutThreshold:             0.80,
		ReleaseHysteresis:             0.10,
		MaxActiveMetricStreamsPerSlot: 64,
		MaxHostedSessionsPerSlot:      32,
		ScaleOutCooldownSeconds:       60,
		ScaleInCooldownSeconds:        300,
	}
}

func cloneSystemSettings(in SystemSettings) SystemSettings {
	out := in
	if in.Thresholds.MaxErrorRatePct != nil {
		v := *in.Thresholds.MaxErrorRatePct
		out.Thresholds.MaxErrorRatePct = &v
	}
	if in.Thresholds.MaxP99LatencyMs != nil {
		v := *in.Thresholds.MaxP99LatencyMs
		out.Thresholds.MaxP99LatencyMs = &v
	}
	if in.Thresholds.P99LatencyStopConsecutiveSamples != nil {
		v := *in.Thresholds.P99LatencyStopConsecutiveSamples
		out.Thresholds.P99LatencyStopConsecutiveSamples = &v
	}
	if in.Thresholds.MaxAvgServerProcessingMs != nil {
		v := *in.Thresholds.MaxAvgServerProcessingMs
		out.Thresholds.MaxAvgServerProcessingMs = &v
	}
	if in.Thresholds.MaxAvgTransferMs != nil {
		v := *in.Thresholds.MaxAvgTransferMs
		out.Thresholds.MaxAvgTransferMs = &v
	}
	if in.Thresholds.MaxTelemetrySampleAgeMs != nil {
		v := *in.Thresholds.MaxTelemetrySampleAgeMs
		out.Thresholds.MaxTelemetrySampleAgeMs = &v
	}
	if in.Thresholds.MaxTelemetryGeneratorLagMs != nil {
		v := *in.Thresholds.MaxTelemetryGeneratorLagMs
		out.Thresholds.MaxTelemetryGeneratorLagMs = &v
	}
	if in.Thresholds.MaxTelemetryTransportLagMs != nil {
		v := *in.Thresholds.MaxTelemetryTransportLagMs
		out.Thresholds.MaxTelemetryTransportLagMs = &v
	}
	if in.Thresholds.MaxTelemetryControllerFanoutMs != nil {
		v := *in.Thresholds.MaxTelemetryControllerFanoutMs
		out.Thresholds.MaxTelemetryControllerFanoutMs = &v
	}
	if in.Thresholds.MaxTelemetryBrowserRenderLagMs != nil {
		v := *in.Thresholds.MaxTelemetryBrowserRenderLagMs
		out.Thresholds.MaxTelemetryBrowserRenderLagMs = &v
	}
	if in.Thresholds.FleetConstrainedAvailableSlots != nil {
		v := *in.Thresholds.FleetConstrainedAvailableSlots
		out.Thresholds.FleetConstrainedAvailableSlots = &v
	}
	if in.Thresholds.FleetSaturatedAvailableSlots != nil {
		v := *in.Thresholds.FleetSaturatedAvailableSlots
		out.Thresholds.FleetSaturatedAvailableSlots = &v
	}
	out.Thresholds.PhaseLatency = clonePhaseLatencyThresholds(in.Thresholds.PhaseLatency)
	out.Notifications = cloneNotificationsSettings(in.Notifications)
	if in.CapacityPlanning.Reservations != nil {
		out.CapacityPlanning.Reservations = append([]CapacityReservation(nil), in.CapacityPlanning.Reservations...)
	}
	if in.ArchiveRetention.Policies != nil {
		out.ArchiveRetention.Policies = append([]ArchiveRetentionPolicy(nil), in.ArchiveRetention.Policies...)
	}
	out.ScheduleDefaults = in.ScheduleDefaults
	out.Auth = in.Auth
	if in.Auth.Scopes != nil {
		out.Auth.Scopes = append([]string(nil), in.Auth.Scopes...)
	}
	if in.Auth.TrustedProxyCIDRs != nil {
		out.Auth.TrustedProxyCIDRs = append([]string(nil), in.Auth.TrustedProxyCIDRs...)
	}
	out.GitHub = in.GitHub
	if in.GitHub.Scopes != nil {
		out.GitHub.Scopes = append([]string(nil), in.GitHub.Scopes...)
	}
	out.Prometheus = in.Prometheus
	out.OpenSearch = in.OpenSearch
	out.Grafana = in.Grafana
	out.PowerBI = in.PowerBI
	out.Confluence = cloneConfluenceSystemSettings(in.Confluence)
	out.AIAgent = cloneAIAgentSettings(in.AIAgent)
	out.AdminSupport = cloneAdminSupportSettings(in.AdminSupport)
	out.ClientApp = in.ClientApp
	out.ClientDownloads = in.ClientDownloads
	out.ScriptImports = in.ScriptImports
	out.ControllerScaling = cloneControllerScalingSettings(in.ControllerScaling)
	out.MetricSLAs = cloneMetricSLASettings(in.MetricSLAs)
	return out
}

func cloneControllerScalingSettings(in ControllerScalingSettings) ControllerScalingSettings {
	out := in
	if in.Standbys != nil {
		v := *in.Standbys
		out.Standbys = &v
	}
	return out
}

// normalizeLoadedSystemSettings backfills zero values left by blobs persisted
// before a field existed. raw is the stored JSON the settings were decoded
// from; pass "" when there is no raw form, which keeps the legacy
// backfill-every-zero behavior.
func normalizeLoadedSystemSettings(in SystemSettings, raw string, defaultMaxConcurrent int) SystemSettings {
	defaults := defaultSystemSettings(defaultMaxConcurrent)
	out := cloneSystemSettings(in)

	if out.General.APIEndpoint == "" {
		out.General.APIEndpoint = defaults.General.APIEndpoint
	}
	if out.General.MaxConcurrentTests == 0 {
		out.General.MaxConcurrentTests = defaults.General.MaxConcurrentTests
	}
	if out.General.MetricsIntervalSeconds == 0 {
		out.General.MetricsIntervalSeconds = defaults.General.MetricsIntervalSeconds
	}
	// 0 headroom is a legal explicit choice (validation accepts it and the
	// advisory math handles it), so only backfill when the stored blob predates
	// the field. Every current write always serializes the key (no omitempty).
	if out.CapacityPlanning.HeadroomPct == 0 && !rawJSONSectionHasKey(raw, "capacity_planning", "headroom_pct") {
		out.CapacityPlanning.HeadroomPct = defaults.CapacityPlanning.HeadroomPct
	}
	if out.CapacityPlanning.Generator.CPUCores == 0 {
		out.CapacityPlanning.Generator.CPUCores = defaults.CapacityPlanning.Generator.CPUCores
	}
	if out.CapacityPlanning.Generator.MemoryMB == 0 {
		out.CapacityPlanning.Generator.MemoryMB = defaults.CapacityPlanning.Generator.MemoryMB
	}
	if out.CapacityPlanning.Generator.NetworkMbps == 0 {
		out.CapacityPlanning.Generator.NetworkMbps = defaults.CapacityPlanning.Generator.NetworkMbps
	}
	if out.CapacityPlanning.Generator.MaxVUsers == 0 {
		out.CapacityPlanning.Generator.MaxVUsers = defaults.CapacityPlanning.Generator.MaxVUsers
	}
	if out.CapacityPlanning.Availability.Source == "" {
		out.CapacityPlanning.Availability.Source = defaults.CapacityPlanning.Availability.Source
	}
	if out.CapacityPlanning.Availability.ConfiguredAvailableGenerators == 0 {
		out.CapacityPlanning.Availability.ConfiguredAvailableGenerators = defaults.CapacityPlanning.Availability.ConfiguredAvailableGenerators
	}
	out.ArchiveRetention = normalizeArchiveRetentionSettings(out.ArchiveRetention)
	out.ScheduleDefaults = normalizeScheduleDefaultsSettings(out.ScheduleDefaults)
	out.CapacityPlanning.Reservations = normalizeCapacityReservations(out.CapacityPlanning.Reservations)
	out.Thresholds = normalizeThresholdSettings(out.Thresholds)
	out.Notifications = cloneNotificationsSettings(out.Notifications)
	out.Auth = normalizeAuthSettings(out.Auth)
	out.GitHub = normalizeGitHubSettings(out.GitHub)
	out.Prometheus = normalizePrometheusSettings(out.Prometheus)
	out.OpenSearch = normalizeOpenSearchSettings(out.OpenSearch)
	out.Grafana = normalizeGrafanaSettings(out.Grafana)
	out.PowerBI = normalizePowerBISettings(out.PowerBI)
	out.Confluence = normalizeConfluenceSystemSettings(out.Confluence, raw == "" || rawJSONHasKey(raw, "confluence"))
	out.AIAgent = normalizeAIAgentSettings(out.AIAgent)
	out.AdminSupport = normalizeAdminSupportSettings(out.AdminSupport)
	out.ClientApp = normalizeClientAppSettings(out.ClientApp)
	out.ClientDownloads = normalizeClientDownloadsSettings(out.ClientDownloads)
	out.ControllerScaling = normalizeControllerScalingSettings(out.ControllerScaling, raw)
	out.MetricSLAs = normalizeLoadedMetricSLASettings(out.MetricSLAs)

	return out
}

func cloneMetricSLASettings(in MetricSLASettings) MetricSLASettings {
	return MetricSLASettings{Defaults: analysis.CloneMetricSLAs(in.Defaults)}
}

// normalizeLoadedMetricSLASettings bounds a stored defaults list without ever
// failing: a structurally invalid, duplicate or over-limit entry (for example
// from a hand-edited blob) is dropped so the rest of the settings still load.
// Write-time validation rejects such entries instead of dropping them.
func normalizeLoadedMetricSLASettings(in MetricSLASettings) MetricSLASettings {
	out := MetricSLASettings{Defaults: make([]analysis.MetricSLA, 0, len(in.Defaults))}
	seen := make(map[string]bool, len(in.Defaults))
	for _, sla := range in.Defaults {
		if seen[sla.ID] || len(out.Defaults) >= analysis.MaxMetricSLADefaults || sla.Validate(analysis.MetricSLAScopeSystemDefault) != nil {
			continue
		}
		seen[sla.ID] = true
		out.Defaults = append(out.Defaults, analysis.CloneMetricSLA(sla))
	}
	return out
}

// normalizeMetricSLASettingsForUpdate is the write-side counterpart: it only
// canonicalises (a missing list becomes an empty one, entries are copied);
// anything out of bounds is rejected by validateMetricSLADefaultsUpdate
// rather than dropped.
func normalizeMetricSLASettingsForUpdate(in MetricSLASettings) MetricSLASettings {
	out := cloneMetricSLASettings(in)
	if out.Defaults == nil {
		out.Defaults = []analysis.MetricSLA{}
	}
	return out
}

// validateMetricSLADefaultsUpdate holds every write-time rule of the metric
// SLA defaults: shape, list limit, unique ids, no source pin, and the
// identity lock against the stored list. A stored default keeps its family,
// metric and unit, because scenario overrides refer to defaults by id and
// must not start applying to a different metric while the default exists.
// To judge another metric, add a new default and remove the old one.
func validateMetricSLADefaultsUpdate(candidate, stored []analysis.MetricSLA) error {
	if err := analysis.ValidateMetricSLADefaults(candidate); err != nil {
		return fmt.Errorf("metric_slas.%w", err)
	}
	previous := make(map[string]analysis.MetricSLA, len(stored))
	for _, sla := range stored {
		previous[sla.ID] = sla
	}
	for i, sla := range candidate {
		if old, ok := previous[sla.ID]; ok && (old.Family != sla.Family || old.Metric != sla.Metric || old.Unit != sla.Unit) {
			return fmt.Errorf("metric_slas.defaults[%d]: the metric of an existing default cannot change; add a new default and remove %q instead", i, sla.ID)
		}
	}
	return nil
}

func normalizeControllerScalingSettings(in ControllerScalingSettings, raw string) ControllerScalingSettings {
	defaults := defaultControllerScalingSettings()
	out := in
	if out.PlacementThreshold == 0 && !rawJSONSectionHasKey(raw, "controller_scaling", "placement_threshold") {
		out.PlacementThreshold = defaults.PlacementThreshold
	}
	if out.ScaleOutThreshold == 0 && !rawJSONSectionHasKey(raw, "controller_scaling", "scale_out_threshold") {
		out.ScaleOutThreshold = defaults.ScaleOutThreshold
	}
	if out.ReleaseHysteresis == 0 && !rawJSONSectionHasKey(raw, "controller_scaling", "release_hysteresis") {
		out.ReleaseHysteresis = defaults.ReleaseHysteresis
	}
	if out.MaxActiveMetricStreamsPerSlot == 0 && !rawJSONSectionHasKey(raw, "controller_scaling", "max_active_metric_streams_per_slot") {
		out.MaxActiveMetricStreamsPerSlot = defaults.MaxActiveMetricStreamsPerSlot
	}
	if out.MaxHostedSessionsPerSlot == 0 && !rawJSONSectionHasKey(raw, "controller_scaling", "max_hosted_sessions_per_slot") {
		out.MaxHostedSessionsPerSlot = defaults.MaxHostedSessionsPerSlot
	}
	if out.ScaleOutCooldownSeconds == 0 && !rawJSONSectionHasKey(raw, "controller_scaling", "scale_out_cooldown_seconds") {
		out.ScaleOutCooldownSeconds = defaults.ScaleOutCooldownSeconds
	}
	if out.ScaleInCooldownSeconds == 0 && !rawJSONSectionHasKey(raw, "controller_scaling", "scale_in_cooldown_seconds") {
		out.ScaleInCooldownSeconds = defaults.ScaleInCooldownSeconds
	}
	if out.MaxSlots == 0 && rawJSONSectionHasKey(raw, "controller_scaling", "max_slots") {
		out.MaxSlots = -1
	}
	return out
}

func validateSystemSettings(settings SystemSettings) error {
	settings.ArchiveRetention = normalizeArchiveRetentionSettings(settings.ArchiveRetention)
	if settings.General.APIEndpoint == "" {
		return fmt.Errorf("general.api_endpoint is required")
	}
	if settings.General.MaxConcurrentTests < 1 {
		return fmt.Errorf("general.max_concurrent_tests must be >= 1")
	}
	if settings.General.MaxConcurrentTests > maxCapacityUnit {
		return fmt.Errorf("general.max_concurrent_tests must not exceed %d", maxCapacityUnit)
	}
	if settings.General.MetricsIntervalSeconds < 1 {
		return fmt.Errorf("general.metrics_interval_seconds must be >= 1")
	}
	if _, ok := checkedDuration(settings.General.MetricsIntervalSeconds, time.Second); !ok {
		return fmt.Errorf("general.metrics_interval_seconds is too large")
	}
	if settings.General.UsageSnapshotIntervalSeconds < 0 {
		return fmt.Errorf("general.usage_snapshot_interval_seconds must be >= 0")
	}
	if _, ok := checkedDuration(settings.General.UsageSnapshotIntervalSeconds, time.Second); !ok {
		return fmt.Errorf("general.usage_snapshot_interval_seconds is too large")
	}
	if settings.Thresholds.MaxErrorRatePct != nil {
		if *settings.Thresholds.MaxErrorRatePct < 0 || *settings.Thresholds.MaxErrorRatePct > 100 {
			return fmt.Errorf("thresholds.max_error_rate_pct must be between 0 and 100")
		}
	}
	if settings.Thresholds.MaxP99LatencyMs != nil {
		if *settings.Thresholds.MaxP99LatencyMs <= 0 {
			return fmt.Errorf("thresholds.max_p99_latency_ms must be > 0")
		}
	}
	if err := validateOptionalNonNegativeIntThreshold("thresholds.p99_latency_stop_consecutive_samples", settings.Thresholds.P99LatencyStopConsecutiveSamples); err != nil {
		return err
	}
	if settings.Thresholds.MaxAvgServerProcessingMs != nil {
		if *settings.Thresholds.MaxAvgServerProcessingMs <= 0 {
			return fmt.Errorf("thresholds.max_avg_server_processing_ms must be > 0")
		}
	}
	if settings.Thresholds.MaxAvgTransferMs != nil {
		if *settings.Thresholds.MaxAvgTransferMs <= 0 {
			return fmt.Errorf("thresholds.max_avg_transfer_ms must be > 0")
		}
	}
	if err := validateOptionalTelemetryBudget("thresholds.max_telemetry_sample_age_ms", settings.Thresholds.MaxTelemetrySampleAgeMs); err != nil {
		return err
	}
	if err := validateOptionalTelemetryBudget("thresholds.max_telemetry_generator_lag_ms", settings.Thresholds.MaxTelemetryGeneratorLagMs); err != nil {
		return err
	}
	if err := validateOptionalTelemetryBudget("thresholds.max_telemetry_transport_lag_ms", settings.Thresholds.MaxTelemetryTransportLagMs); err != nil {
		return err
	}
	if err := validateOptionalTelemetryBudget("thresholds.max_telemetry_controller_fanout_ms", settings.Thresholds.MaxTelemetryControllerFanoutMs); err != nil {
		return err
	}
	if err := validateOptionalTelemetryBudget("thresholds.max_telemetry_browser_render_lag_ms", settings.Thresholds.MaxTelemetryBrowserRenderLagMs); err != nil {
		return err
	}
	if err := validateOptionalNonNegativeIntThreshold("thresholds.fleet_constrained_available_slots", settings.Thresholds.FleetConstrainedAvailableSlots); err != nil {
		return err
	}
	if err := validateOptionalNonNegativeIntThreshold("thresholds.fleet_saturated_available_slots", settings.Thresholds.FleetSaturatedAvailableSlots); err != nil {
		return err
	}
	if settings.CapacityPlanning.HeadroomPct < 0 || settings.CapacityPlanning.HeadroomPct >= 100 {
		return fmt.Errorf("capacity_planning.headroom_pct must be between 0 and 100")
	}
	if settings.CapacityPlanning.Generator.CPUCores <= 0 {
		return fmt.Errorf("capacity_planning.generator.cpu_cores must be > 0")
	}
	if settings.CapacityPlanning.Generator.MemoryMB <= 0 {
		return fmt.Errorf("capacity_planning.generator.memory_mb must be > 0")
	}
	if settings.CapacityPlanning.Generator.NetworkMbps <= 0 {
		return fmt.Errorf("capacity_planning.generator.network_mbps must be > 0")
	}
	if settings.CapacityPlanning.Generator.MaxVUsers <= 0 {
		return fmt.Errorf("capacity_planning.generator.max_vusers must be > 0")
	}
	if settings.CapacityPlanning.Generator.MaxVUsers > maxCapacityUnit {
		return fmt.Errorf("capacity_planning.generator.max_vusers must not exceed %d", maxCapacityUnit)
	}
	if settings.CapacityPlanning.Availability.ConfiguredAvailableGenerators <= 0 {
		return fmt.Errorf("capacity_planning.availability.configured_available_generators must be > 0")
	}
	if settings.CapacityPlanning.Availability.ConfiguredAvailableGenerators > maxCapacityUnit {
		return fmt.Errorf("capacity_planning.availability.configured_available_generators must not exceed %d", maxCapacityUnit)
	}
	switch settings.CapacityPlanning.Availability.Source {
	case capacityAvailabilityConfigured, capacityAvailabilityConfiguredPlusLive:
	default:
		return fmt.Errorf("capacity_planning.availability.source must be one of %q or %q", capacityAvailabilityConfigured, capacityAvailabilityConfiguredPlusLive)
	}
	totalReserved := 0
	for _, reservation := range settings.CapacityPlanning.Reservations {
		if reservation.ReservedGenerators < 0 {
			return fmt.Errorf("capacity_planning.reservations.reserved_generators must be greater than or equal to 0")
		}
		if reservation.ReservedGenerators > maxCapacityUnit {
			return fmt.Errorf("capacity_planning.reservations.reserved_generators must not exceed %d", maxCapacityUnit)
		}
		if reservation.StartsAt != nil && reservation.EndsAt != nil && reservation.EndsAt.Before(*reservation.StartsAt) {
			return fmt.Errorf("capacity_planning.reservations.ends_at must not be before starts_at")
		}
		// Pool-scoped reservations are bounded by their fleet pool's member envelope
		// (enforced at admission), not the global configured pool, so they are
		// excluded from this global capacity sum.
		if strings.TrimSpace(reservation.PoolID) != "" {
			continue
		}
		if strings.TrimSpace(reservation.ProjectID) == "" || reservation.ReservedGenerators == 0 {
			continue
		}
		// Only always-active reservations are summed against total capacity here.
		// Time-windowed reservations may legitimately oversubscribe across
		// non-overlapping windows; the admission path clamps active reservations
		// to available capacity at runtime.
		if reservation.StartsAt == nil && reservation.EndsAt == nil {
			available := settings.CapacityPlanning.Availability.ConfiguredAvailableGenerators
			if nonNegativeSumExceedsLimit(totalReserved, reservation.ReservedGenerators, available) {
				return fmt.Errorf("capacity_planning.reservations cannot exceed configured available generators")
			}
			totalReserved += reservation.ReservedGenerators
		}
	}
	if totalReserved > settings.CapacityPlanning.Availability.ConfiguredAvailableGenerators {
		return fmt.Errorf("capacity_planning.reservations cannot exceed configured available generators")
	}
	if err := validateNotificationsSettings(settings.Notifications); err != nil {
		return err
	}
	if err := validateArchiveRetentionSettings(settings.ArchiveRetention); err != nil {
		return err
	}
	if err := validateScheduleDefaultsSettings(settings.ScheduleDefaults); err != nil {
		return err
	}
	if err := validateAuthSettings(settings.Auth); err != nil {
		return err
	}
	if err := validateGitHubSettings(settings.GitHub); err != nil {
		return err
	}
	if err := validatePrometheusSettings(settings.Prometheus); err != nil {
		return err
	}
	if err := validateOpenSearchSettings(settings.OpenSearch); err != nil {
		return err
	}
	if err := validateGrafanaSettings(settings.Grafana); err != nil {
		return err
	}
	if err := validatePowerBISettings(settings.PowerBI); err != nil {
		return err
	}
	if err := validateConfluenceSystemSettings(settings.Confluence); err != nil {
		return err
	}
	if err := validateAIAgentSettings(settings.AIAgent); err != nil {
		return err
	}
	if err := validateAdminSupportSettings(settings.AdminSupport); err != nil {
		return err
	}
	if err := validateClientAppSettings(settings.ClientApp); err != nil {
		return err
	}
	if settings.ControllerScaling != (ControllerScalingSettings{}) {
		if err := validateControllerScalingSettings(settings.ControllerScaling); err != nil {
			return err
		}
	}
	return nil
}

func validateControllerScalingSettings(settings ControllerScalingSettings) error {
	if !(settings.PlacementThreshold > 0 && settings.PlacementThreshold <= 1) {
		return fmt.Errorf("controller_scaling.placement_threshold must be > 0 and <= 1")
	}
	if !(settings.ScaleOutThreshold >= settings.PlacementThreshold && settings.ScaleOutThreshold <= 1) {
		return fmt.Errorf("controller_scaling.scale_out_threshold must be >= placement_threshold and <= 1")
	}
	if !(settings.ReleaseHysteresis >= 0.01 && settings.ReleaseHysteresis < settings.PlacementThreshold) {
		return fmt.Errorf("controller_scaling.release_hysteresis must be >= 0.01 and < placement_threshold")
	}
	if settings.MaxActiveMetricStreamsPerSlot < 1 || settings.MaxActiveMetricStreamsPerSlot > maxCapacityUnit {
		return fmt.Errorf("controller_scaling.max_active_metric_streams_per_slot must be between 1 and %d", maxCapacityUnit)
	}
	if settings.MaxHostedSessionsPerSlot < 1 || settings.MaxHostedSessionsPerSlot > maxCapacityUnit {
		return fmt.Errorf("controller_scaling.max_hosted_sessions_per_slot must be between 1 and %d", maxCapacityUnit)
	}
	if settings.ScaleOutCooldownSeconds < 0 || settings.ScaleOutCooldownSeconds > 86400 {
		return fmt.Errorf("controller_scaling.scale_out_cooldown_seconds must be between 0 and 86400")
	}
	if settings.ScaleInCooldownSeconds < 0 || settings.ScaleInCooldownSeconds > 86400 {
		return fmt.Errorf("controller_scaling.scale_in_cooldown_seconds must be between 0 and 86400")
	}
	if settings.MaxSlots != 0 && (settings.MaxSlots < 1 || settings.MaxSlots > 64) {
		return fmt.Errorf("controller_scaling.max_slots must be between 1 and 64")
	}
	if settings.Standbys != nil && (*settings.Standbys < 0 || *settings.Standbys > 64) {
		return fmt.Errorf("controller_scaling.standbys must be between 0 and 64")
	}
	return nil
}

// validateSystemSettingsUpdateRules enforces rules that are write-time only.
// They must NOT live in validateSystemSettings: that function also gates the
// load, HA-refresh, and capacity-fence paths, where a pre-existing blob that
// fails validation is silently replaced with defaults (loadSystemSettings) or
// bricks every subsequent fenced settings write (systemSettingsFromStoredValue).
// Mirrors the validateReservationPools precedent.
func validateSystemSettingsUpdateRules(settings SystemSettings, storedMetricSLADefaults []analysis.MetricSLA) error {
	if isEntraAuth(settings.Auth) {
		if err := validateEntraStartupSecrets(settings.Auth); err != nil {
			return err
		}
	}
	// An inverted fleet pair makes the constrained alert tier unreachable: the
	// saturated floor is evaluated first, so any generator at or below the
	// constrained floor would already have matched saturated.
	if t := settings.Thresholds; t.FleetSaturatedAvailableSlots != nil && t.FleetConstrainedAvailableSlots != nil &&
		*t.FleetSaturatedAvailableSlots >= *t.FleetConstrainedAvailableSlots {
		return fmt.Errorf("thresholds.fleet_saturated_available_slots must be less than thresholds.fleet_constrained_available_slots")
	}
	// The sustained-P99 stop counter is meaningless without a P99 level to
	// breach; a hand-edited blob with only the counter must still load.
	if t := settings.Thresholds; t.P99LatencyStopConsecutiveSamples != nil && *t.P99LatencyStopConsecutiveSamples > 0 && t.MaxP99LatencyMs == nil {
		return fmt.Errorf("thresholds.p99_latency_stop_consecutive_samples requires thresholds.max_p99_latency_ms")
	}
	if err := validatePhaseLatencyThresholds(settings.Thresholds.PhaseLatency); err != nil {
		return err
	}
	// An empty project would be stored inert (skipped from every capacity sum and
	// dropped on the next load), silently reserving nothing.
	for index, reservation := range settings.CapacityPlanning.Reservations {
		if strings.TrimSpace(reservation.ProjectID) == "" {
			return fmt.Errorf("capacity_planning.reservations[%d].project_id is required", index)
		}
	}
	if err := validateAdminSupportSettingsUpdateRules(settings.AdminSupport); err != nil {
		return err
	}
	return validateMetricSLADefaultsUpdate(settings.MetricSLAs.Defaults, storedMetricSLADefaults)
}

func validateGrafanaSettings(settings GrafanaSettings) error {
	settings = normalizeGrafanaSettings(settings)
	if settings.TimeoutSeconds <= 0 || settings.TimeoutSeconds > 60 {
		return fmt.Errorf("grafana.timeout_seconds must be between 1 and 60")
	}
	if !validSecretEnvVarName(settings.ServiceAccountTokenEnvVar) {
		return fmt.Errorf("grafana.service_account_token_env_var must be a valid environment variable name")
	}
	if !settings.Enabled {
		return nil
	}
	if settings.BaseURL == "" || settings.ServiceAccountTokenEnvVar == "" {
		return fmt.Errorf("grafana.base_url and grafana.service_account_token_env_var are required when grafana is enabled")
	}
	allow := map[string]struct{}{}
	for _, host := range settings.allowlistHosts() {
		allow[strings.ToLower(host)] = struct{}{}
	}
	if err := validateOutboundURLAllowingHosts(settings.BaseURL, allow); err != nil {
		return fmt.Errorf("grafana.base_url %w", err)
	}
	if productionMode() {
		parsed, _ := url.Parse(settings.BaseURL)
		if parsed == nil || parsed.Scheme != "https" {
			return fmt.Errorf("grafana.base_url must use https in production")
		}
	}
	return nil
}

func validateClientAppSettings(settings ClientAppSettings) error {
	switch normalizeClientAppSettings(settings).Availability {
	case clientAppEnabled, clientAppDisabled:
		return nil
	default:
		return fmt.Errorf("client_app.availability must be one of %q or %q", clientAppEnabled, clientAppDisabled)
	}
}

func validatePrometheusSettings(settings PrometheusSettings) error {
	normalized := normalizePrometheusSettings(settings)
	if !validSecretEnvVarName(normalized.BearerTokenEnvVar) {
		return fmt.Errorf("prometheus.bearer_token_env_var must be a valid environment variable name")
	}
	if normalized.TimeoutSeconds <= 0 {
		return fmt.Errorf("prometheus.timeout_seconds must be > 0")
	}
	if normalized.TimeoutSeconds > 60 {
		return fmt.Errorf("prometheus.timeout_seconds must be <= 60")
	}
	if !normalized.Enabled && strings.TrimSpace(normalized.BaseURL) == "" {
		return nil
	}
	if strings.TrimSpace(normalized.BaseURL) == "" {
		if normalized.Enabled {
			return fmt.Errorf("prometheus.base_url is required when prometheus is enabled")
		}
		return nil
	}
	allow := map[string]struct{}{}
	for _, host := range normalized.allowlistHosts() {
		allow[strings.ToLower(host)] = struct{}{}
	}
	if err := validateOutboundURLAllowingHosts(normalized.BaseURL, allow); err != nil {
		return fmt.Errorf("prometheus.base_url %w", err)
	}
	if normalized.BearerTokenEnvVar != "" && productionMode() {
		parsed, _ := url.Parse(normalized.BaseURL)
		if parsed == nil || !strings.EqualFold(parsed.Scheme, "https") {
			return fmt.Errorf("prometheus.base_url must use https when bearer authentication is configured in production")
		}
	}
	return nil
}

func validateOpenSearchSettings(settings OpenSearchSettings) error {
	normalized := normalizeOpenSearchSettings(settings)
	if !validSecretEnvVarName(normalized.PasswordEnvVar) || !validSecretEnvVarName(normalized.BearerTokenEnvVar) {
		return fmt.Errorf("opensearch credential environment-variable names are invalid")
	}
	if normalized.TimeoutSeconds <= 0 || normalized.TimeoutSeconds > 60 {
		return fmt.Errorf("opensearch.timeout_seconds must be between 1 and 60")
	}
	if normalized.Username != "" && normalized.PasswordEnvVar == "" {
		return fmt.Errorf("opensearch.password_env_var is required when username is configured")
	}
	if normalized.PasswordEnvVar != "" && normalized.Username == "" {
		return fmt.Errorf("opensearch.username is required when password_env_var is configured")
	}
	if normalized.BearerTokenEnvVar != "" && normalized.Username != "" {
		return fmt.Errorf("opensearch basic and bearer authentication are mutually exclusive")
	}
	if !normalized.Enabled && normalized.BaseURL == "" {
		return nil
	}
	if normalized.BaseURL == "" {
		return fmt.Errorf("opensearch.base_url is required when opensearch is enabled")
	}
	allow := map[string]struct{}{}
	for _, host := range normalized.allowlistHosts() {
		allow[strings.ToLower(host)] = struct{}{}
	}
	if err := validateOutboundURLAllowingHosts(normalized.BaseURL, allow); err != nil {
		return fmt.Errorf("opensearch.base_url %w", err)
	}
	if productionMode() && (normalized.Username != "" || normalized.BearerTokenEnvVar != "") {
		parsed, _ := url.Parse(normalized.BaseURL)
		if parsed == nil || !strings.EqualFold(parsed.Scheme, "https") {
			return fmt.Errorf("opensearch.base_url must use https when authentication is configured in production")
		}
	}
	return nil
}

func validateGitHubSettings(settings GitHubSettings) error {
	if !settings.Enabled {
		return nil
	}
	if strings.TrimSpace(settings.ClientID) == "" && settings.AppID <= 0 && strings.TrimSpace(settings.PATEnvVar) == "" {
		return fmt.Errorf("github requires at least oauth, app, or PAT configuration when enabled")
	}
	if strings.TrimSpace(settings.ClientID) != "" && strings.TrimSpace(settings.ClientSecretEnvVar) == "" {
		return fmt.Errorf("github.client_secret_env_var is required when github.client_id is set")
	}
	if settings.AppID > 0 && strings.TrimSpace(settings.AppPrivateKeyEnvVar) == "" && strings.TrimSpace(settings.AppPrivateKeyFile) == "" {
		return fmt.Errorf("github.app_private_key_env_var or github.app_private_key_file is required when github.app_id is set")
	}
	switch strings.ToLower(strings.TrimSpace(settings.AutomationMode)) {
	case "", defaultGitHubAutoMode, "app", "oauth", "pat":
	default:
		return fmt.Errorf("github.automation_mode must be one of app_oauth_pat, app, oauth, or pat")
	}
	for label, raw := range map[string]string{"github.api_base_url": settings.APIBaseURL, "github.web_base_url": settings.WebBaseURL} {
		if err := validateCredentialTransportURL(label, raw, githubAllowInsecureHTTPEnv); err != nil {
			return err
		}
	}
	if !trustedGitHubAPIURL(settings.WebBaseURL, settings.APIBaseURL) {
		return fmt.Errorf("github.api_base_url must belong to github.web_base_url")
	}
	return nil
}

func defaultThresholdSettings() ThresholdSettings {
	return ThresholdSettings{
		MaxTelemetrySampleAgeMs:        float64Setting(defaultTelemetrySampleAgeBudgetMs),
		MaxTelemetryGeneratorLagMs:     float64Setting(defaultTelemetryGeneratorProcessingBudgetMs),
		MaxTelemetryTransportLagMs:     float64Setting(defaultTelemetryTransportBudgetMs),
		MaxTelemetryControllerFanoutMs: float64Setting(defaultTelemetryControllerFanoutBudgetMs),
		MaxTelemetryBrowserRenderLagMs: float64Setting(defaultTelemetryBrowserRenderBudgetMs),
	}
}

func normalizeThresholdSettings(in ThresholdSettings) ThresholdSettings {
	defaults := defaultThresholdSettings()
	out := in
	if out.MaxTelemetrySampleAgeMs == nil {
		out.MaxTelemetrySampleAgeMs = defaults.MaxTelemetrySampleAgeMs
	}
	if out.MaxTelemetryGeneratorLagMs == nil {
		out.MaxTelemetryGeneratorLagMs = defaults.MaxTelemetryGeneratorLagMs
	}
	if out.MaxTelemetryTransportLagMs == nil {
		out.MaxTelemetryTransportLagMs = defaults.MaxTelemetryTransportLagMs
	}
	if out.MaxTelemetryControllerFanoutMs == nil {
		out.MaxTelemetryControllerFanoutMs = defaults.MaxTelemetryControllerFanoutMs
	}
	if out.MaxTelemetryBrowserRenderLagMs == nil {
		out.MaxTelemetryBrowserRenderLagMs = defaults.MaxTelemetryBrowserRenderLagMs
	}
	return cloneThresholdSettings(out)
}

func cloneThresholdSettings(in ThresholdSettings) ThresholdSettings {
	out := in
	if in.MaxErrorRatePct != nil {
		v := *in.MaxErrorRatePct
		out.MaxErrorRatePct = &v
	}
	if in.MaxP99LatencyMs != nil {
		v := *in.MaxP99LatencyMs
		out.MaxP99LatencyMs = &v
	}
	if in.P99LatencyStopConsecutiveSamples != nil {
		v := *in.P99LatencyStopConsecutiveSamples
		out.P99LatencyStopConsecutiveSamples = &v
	}
	if in.MaxAvgServerProcessingMs != nil {
		v := *in.MaxAvgServerProcessingMs
		out.MaxAvgServerProcessingMs = &v
	}
	if in.MaxAvgTransferMs != nil {
		v := *in.MaxAvgTransferMs
		out.MaxAvgTransferMs = &v
	}
	if in.MaxTelemetrySampleAgeMs != nil {
		v := *in.MaxTelemetrySampleAgeMs
		out.MaxTelemetrySampleAgeMs = &v
	}
	if in.MaxTelemetryGeneratorLagMs != nil {
		v := *in.MaxTelemetryGeneratorLagMs
		out.MaxTelemetryGeneratorLagMs = &v
	}
	if in.MaxTelemetryTransportLagMs != nil {
		v := *in.MaxTelemetryTransportLagMs
		out.MaxTelemetryTransportLagMs = &v
	}
	if in.MaxTelemetryControllerFanoutMs != nil {
		v := *in.MaxTelemetryControllerFanoutMs
		out.MaxTelemetryControllerFanoutMs = &v
	}
	if in.MaxTelemetryBrowserRenderLagMs != nil {
		v := *in.MaxTelemetryBrowserRenderLagMs
		out.MaxTelemetryBrowserRenderLagMs = &v
	}
	if in.FleetConstrainedAvailableSlots != nil {
		v := *in.FleetConstrainedAvailableSlots
		out.FleetConstrainedAvailableSlots = &v
	}
	if in.FleetSaturatedAvailableSlots != nil {
		v := *in.FleetSaturatedAvailableSlots
		out.FleetSaturatedAvailableSlots = &v
	}
	out.PhaseLatency = clonePhaseLatencyThresholds(in.PhaseLatency)
	return out
}

func float64Setting(value float64) *float64 {
	v := value
	return &v
}

func validateOptionalPositiveThreshold(field string, value *float64) error {
	if value != nil && *value <= 0 {
		return fmt.Errorf("%s must be > 0", field)
	}
	return nil
}

// validateOptionalTelemetryBudget admits the budgets' tri-state contract:
// nil (default budget), 0 (budget disabled), or a positive custom budget.
func validateOptionalTelemetryBudget(field string, value *float64) error {
	if value != nil && *value < 0 {
		return fmt.Errorf("%s must be >= 0 (0 disables this telemetry budget)", field)
	}
	return nil
}

func validateOptionalNonNegativeIntThreshold(field string, value *int) error {
	if value != nil && *value < 0 {
		return fmt.Errorf("%s must be >= 0", field)
	}
	return nil
}

func normalizeCapacityReservations(reservations []CapacityReservation) []CapacityReservation {
	out := make([]CapacityReservation, 0, len(reservations))
	for _, reservation := range reservations {
		rawProjectID := strings.TrimSpace(reservation.ProjectID)
		if rawProjectID == "" || reservation.ReservedGenerators == 0 {
			continue
		}
		// Drop reservations with an inverted window (ends before it starts); they
		// can never be active and would otherwise silently reserve nothing.
		if reservation.StartsAt != nil && reservation.EndsAt != nil && reservation.EndsAt.Before(*reservation.StartsAt) {
			continue
		}
		out = append(out, CapacityReservation{
			ProjectID:          normalizeProjectID(rawProjectID),
			ReservedGenerators: reservation.ReservedGenerators,
			PoolID:             strings.TrimSpace(reservation.PoolID),
			StartsAt:           reservation.StartsAt,
			EndsAt:             reservation.EndsAt,
		})
	}
	return out
}

// reservationActiveAt reports whether a reservation's timeslot is active at the
// given instant. Open-ended bounds are treated as unbounded.
func reservationActiveAt(reservation CapacityReservation, now time.Time) bool {
	if reservation.StartsAt != nil && now.Before(*reservation.StartsAt) {
		return false
	}
	if reservation.EndsAt != nil && now.After(*reservation.EndsAt) {
		return false
	}
	return true
}

func normalizeArchiveRetentionPolicies(policies []ArchiveRetentionPolicy) []ArchiveRetentionPolicy {
	out := make([]ArchiveRetentionPolicy, 0, len(policies))
	for _, policy := range policies {
		normalized := ArchiveRetentionPolicy{
			Name:            strings.TrimSpace(policy.Name),
			ProjectID:       strings.TrimSpace(policy.ProjectID),
			ReleaseID:       strings.TrimSpace(policy.ReleaseID),
			RunStatus:       strings.ToUpper(strings.TrimSpace(policy.RunStatus)),
			RunType:         strings.TrimSpace(policy.RunType),
			ArtifactType:    strings.TrimSpace(policy.ArtifactType),
			ComplianceClass: strings.TrimSpace(policy.ComplianceClass),
			Reason:          strings.TrimSpace(policy.Reason),
			RetentionDays:   policy.RetentionDays,
		}
		if normalized.ArtifactType == "" {
			normalized.ArtifactType = "bundle"
		}
		if normalized.ComplianceClass == "" {
			normalized.ComplianceClass = "standard"
		}
		if normalized.Reason == "" {
			normalized.Reason = "expired_by_policy"
		}
		out = append(out, normalized)
	}
	return out
}

func normalizeArchiveRetentionSettings(settings ArchiveRetentionSettings) ArchiveRetentionSettings {
	if settings.DefaultRetentionDays == 0 {
		settings.DefaultRetentionDays = defaultSystemSettings(0).ArchiveRetention.DefaultRetentionDays
	}
	settings.Policies = normalizeArchiveRetentionPolicies(settings.Policies)
	return settings
}

func validateArchiveRetentionSettings(settings ArchiveRetentionSettings) error {
	if settings.DefaultRetentionDays < 1 {
		return fmt.Errorf("archive_retention.default_retention_days must be greater than 0")
	}
	if _, ok := checkedDuration(settings.DefaultRetentionDays, 24*time.Hour); !ok {
		return fmt.Errorf("archive_retention.default_retention_days is too large")
	}
	if settings.HARRetentionDays < 0 {
		return fmt.Errorf("archive_retention.har_retention_days must be greater than or equal to 0")
	}
	if _, ok := checkedDuration(settings.HARRetentionDays, 24*time.Hour); !ok {
		return fmt.Errorf("archive_retention.har_retention_days is too large")
	}
	if settings.DeviceEvidenceRetentionDays < keepDeviceEvidence {
		return fmt.Errorf("archive_retention.device_evidence_retention_days must be a number of days, 0 for the default, or -1 to keep the files")
	}
	if _, ok := checkedDuration(max(settings.DeviceEvidenceRetentionDays, 0), 24*time.Hour); !ok {
		return fmt.Errorf("archive_retention.device_evidence_retention_days is too large")
	}
	for index, policy := range settings.Policies {
		if policy.RetentionDays < 1 {
			return fmt.Errorf("archive_retention.policies[%d].retention_days must be greater than 0", index)
		}
		if _, ok := checkedDuration(policy.RetentionDays, 24*time.Hour); !ok {
			return fmt.Errorf("archive_retention.policies[%d].retention_days is too large", index)
		}
	}
	return nil
}

func defaultScheduleDefaultsSettings() ScheduleDefaultsSettings {
	return ScheduleDefaultsSettings{
		ApprovalPolicy:  "auto",
		MissedRunPolicy: "skip",
	}
}

func normalizeScheduleDefaultsSettings(settings ScheduleDefaultsSettings) ScheduleDefaultsSettings {
	return ScheduleDefaultsSettings{
		ApprovalPolicy:        normalizeScenarioScheduleApprovalPolicy(settings.ApprovalPolicy),
		MissedRunPolicy:       normalizeScenarioScheduleMissedRunPolicy(settings.MissedRunPolicy),
		BlackoutStartTime:     strings.TrimSpace(settings.BlackoutStartTime),
		BlackoutEndTime:       strings.TrimSpace(settings.BlackoutEndTime),
		AvailabilityStartTime: strings.TrimSpace(settings.AvailabilityStartTime),
		AvailabilityEndTime:   strings.TrimSpace(settings.AvailabilityEndTime),
	}
}

func validateScheduleDefaultsSettings(settings ScheduleDefaultsSettings) error {
	switch strings.ToLower(strings.TrimSpace(settings.ApprovalPolicy)) {
	case "", "auto", "manual", "manual_review", "high_cost", "off_hours", "production", "quota_burst":
	default:
		return fmt.Errorf("schedule_defaults.approval_policy is invalid")
	}
	switch strings.ToLower(strings.TrimSpace(settings.MissedRunPolicy)) {
	case "", "skip", "catch_up_once", "catch_up_all", "require_operator_decision":
	default:
		return fmt.Errorf("schedule_defaults.missed_run_policy is invalid")
	}
	if err := validateScheduleDefaultTimePair("blackout", settings.BlackoutStartTime, settings.BlackoutEndTime); err != nil {
		return err
	}
	if err := validateScheduleDefaultTimePair("availability", settings.AvailabilityStartTime, settings.AvailabilityEndTime); err != nil {
		return err
	}
	return nil
}

func validateScheduleDefaultTimePair(label string, start string, end string) error {
	start = strings.TrimSpace(start)
	end = strings.TrimSpace(end)
	if (start == "") != (end == "") {
		return fmt.Errorf("schedule_defaults.%s window requires both start and end times", label)
	}
	for _, item := range []struct {
		field string
		value string
	}{
		{field: "start_time", value: start},
		{field: "end_time", value: end},
	} {
		if item.value == "" {
			continue
		}
		if !validScheduleDefaultClock(item.value) {
			return fmt.Errorf("schedule_defaults.%s_%s must use HH:MM", label, item.field)
		}
	}
	return nil
}

func validScheduleDefaultClock(value string) bool {
	parts := strings.Split(value, ":")
	if len(parts) != 2 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return false
	}
	hour := -1
	minute := -1
	if _, err := fmt.Sscanf(value, "%02d:%02d", &hour, &minute); err != nil {
		return false
	}
	return hour >= 0 && hour <= 23 && minute >= 0 && minute <= 59
}

func validateAuthSettings(settings AuthSettings) error {
	mode := strings.TrimSpace(settings.Mode)
	if mode == authModeDisabled {
		mode = authModeDev
	}

	if productionMode() && isAuthBypassMode(mode) {
		return fmt.Errorf("auth.mode %q bypasses authentication and is not permitted in production; set auth.mode to %q or %q (or unset APEXLOAD_ENV/APEXLOAD_REQUIRE_AUTH)", strings.TrimSpace(settings.Mode), authModeOIDC, authModeTrustedHeaders)
	}

	if settings.Provider != "" && (settings.Provider != authProviderEntra || mode != authModeOIDC) {
		return errors.New("auth.provider must be empty or entra in OIDC mode")
	}
	if isEntraAuth(settings) {
		return validateEntraSettings(settings)
	}

	switch mode {
	case "", authModeDev:
		return nil
	case authModeLocal:
		if productionMode() {
			return fmt.Errorf("auth.mode %q uses fixed non-production credentials and is not permitted in production", authModeLocal)
		}
		return nil
	case authModeTrustedHeaders:
		if settings.UserHeader == "" {
			return fmt.Errorf("auth.user_header is required when auth.mode=%q", authModeTrustedHeaders)
		}
		if settings.RolesHeader == "" && settings.ProjectRolesHeader == "" {
			return fmt.Errorf("auth.roles_header or auth.project_roles_header is required when auth.mode=%q", authModeTrustedHeaders)
		}
		if err := validateOptionalAuthURL("login_url", settings.LoginURL); err != nil {
			return err
		}
		if err := validateOptionalAuthURL("logout_url", settings.LogoutURL); err != nil {
			return err
		}
		if err := validateTrustedProxyCIDRs(settings.TrustedProxyCIDRs); err != nil {
			return err
		}
		if productionMode() && strings.TrimSpace(settings.TrustedProxySecretEnvVar) != "" {
			if _, err := trustedProxySharedSecret(settings); err != nil {
				return err
			}
		}
		return nil
	case authModeOIDC:
		if settings.IssuerURL == "" {
			return fmt.Errorf("auth.issuer_url is required when auth.mode=%q", authModeOIDC)
		}
		if settings.ClientID == "" {
			return fmt.Errorf("auth.client_id is required when auth.mode=%q", authModeOIDC)
		}
		if settings.ClientSecretEnvVar == "" {
			return fmt.Errorf("auth.client_secret_env_var is required when auth.mode=%q", authModeOIDC)
		}
		if settings.RedirectURL == "" {
			return fmt.Errorf("auth.redirect_url is required when auth.mode=%q", authModeOIDC)
		}
		if settings.SessionSecretEnvVar == "" {
			return fmt.Errorf("auth.session_secret_env_var is required when auth.mode=%q", authModeOIDC)
		}
		if err := validateRequiredAuthURL("issuer_url", settings.IssuerURL); err != nil {
			return err
		}
		if err := validateRequiredAuthURL("redirect_url", settings.RedirectURL); err != nil {
			return err
		}
		if err := validateOIDCSecureURL("issuer URL", settings.IssuerURL); err != nil {
			return err
		}
		if err := validateOIDCSecureURL("redirect URL", settings.RedirectURL); err != nil {
			return err
		}
		if err := validateOptionalAuthURL("login_url", settings.LoginURL); err != nil {
			return err
		}
		if err := validateOptionalAuthURL("logout_url", settings.LogoutURL); err != nil {
			return err
		}
		if len(normalizeAuthScopes(settings.Scopes)) == 0 {
			return fmt.Errorf("auth.scopes must contain at least one scope when auth.mode=%q", authModeOIDC)
		}
		return nil
	default:
		return fmt.Errorf("auth.mode must be one of %q, %q, %q, or %q", authModeDev, authModeLocal, authModeTrustedHeaders, authModeOIDC)
	}
}

func normalizeTrustedProxyCIDRs(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func validateTrustedProxyCIDRs(values []string) error {
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		if net.ParseIP(value) != nil {
			continue
		}
		if _, _, err := net.ParseCIDR(value); err != nil {
			return fmt.Errorf("auth.trusted_proxy_cidrs contains invalid IP address or CIDR %q", value)
		}
	}
	return nil
}

func normalizeAuthScopes(scopes []string) []string {
	if len(scopes) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(scopes))
	out := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		trimmed := strings.TrimSpace(scope)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func validateRequiredAuthURL(field string, value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fmt.Errorf("auth.%s is required", field)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return fmt.Errorf("auth.%s must be an absolute http(s) URL", field)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("auth.%s must be an absolute http(s) URL", field)
	}
	return nil
}

func validateOptionalAuthURL(field string, value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "/") {
		return nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return fmt.Errorf("auth.%s must be an absolute http(s) URL or absolute path", field)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("auth.%s must be an absolute http(s) URL or absolute path", field)
	}
	return nil
}

func (tr *TestRunner) loadSystemSettings(defaultMaxConcurrent int) {
	tr.settings = defaultSystemSettings(defaultMaxConcurrent)
	tr.allowRetainedCredentialTransportEdits.Store(false)
	defer tr.setNotificationSettings(tr.settings.Notifications)
	if tr.settingsStore == nil {
		tr.maxTests = tr.settings.General.MaxConcurrentTests
		return
	}

	raw, err := tr.settingsStore.GetSetting(systemSettingsStoreKey)
	if err != nil || raw == "" {
		tr.maxTests = tr.settings.General.MaxConcurrentTests
		return
	}

	var loaded SystemSettings
	if err := json.Unmarshal([]byte(raw), &loaded); err != nil {
		tr.maxTests = tr.settings.General.MaxConcurrentTests
		return
	}
	// Migration: a settings blob persisted before the Prometheus section existed
	// has no "prometheus" key, so it unmarshals to the zero value. Seed it from
	// the env-derived defaults (which default-enable when APEXLOAD_PROMETHEUS_URL
	// is set) so legacy installs still light up the graph pack. A blob that DOES
	// carry the section is taken as the admin's explicit choice — including an
	// explicit disable.
	if !rawJSONHasKey(raw, "prometheus") {
		loaded.Prometheus = defaultPrometheusSettings()
	}
	// Migration: a blob persisted before client_downloads existed has no key, so
	// it unmarshals to {Enabled:false}. Seed the enabled default so existing
	// installs keep offering client software; a blob that carries the section is
	// the admin's explicit choice (including an explicit disable).
	if !rawJSONHasKey(raw, "client_downloads") {
		loaded.ClientDownloads = defaultClientDownloadsSettings()
	}
	loaded = normalizeLoadedSystemSettings(loaded, raw, defaultMaxConcurrent)
	if err := validateLoadedSystemSettings(loaded, raw); err != nil {
		tr.maxTests = tr.settings.General.MaxConcurrentTests
		return
	}
	tr.settings = cloneSystemSettings(loaded)
	tr.allowRetainedCredentialTransportEdits.Store(loaded.ScriptImports.AllowRetainedCredentialTransportEdits)
	tr.maxTests = tr.settings.General.MaxConcurrentTests
	tr.systemSettingsRaw = raw
}

func (tr *TestRunner) GetSystemSettings() SystemSettings {
	tr.refreshSystemSettingsFromStore(false)
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	return cloneSystemSettings(tr.settings)
}

// GetSystemSettingsDurable forces a store refresh before returning settings so
// settings reads, diagnostics, and credential operations on any HA replica do
// not observe the 2-second auth-middleware throttle window.
func (tr *TestRunner) GetSystemSettingsDurable() SystemSettings {
	tr.refreshSystemSettingsFromStore(true)
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	return cloneSystemSettings(tr.settings)
}

// systemSettingsFromStoredValue decodes the durable value observed inside a
// capacity-fenced transaction. It mirrors the HA refresh compatibility defaults
// so the transaction evaluates exactly the settings snapshot that will govern
// admission after it commits.
func systemSettingsFromStoredValue(raw string, fallback SystemSettings) (SystemSettings, error) {
	if strings.TrimSpace(raw) == "" {
		return cloneSystemSettings(fallback), nil
	}
	var loaded SystemSettings
	if err := json.Unmarshal([]byte(raw), &loaded); err != nil {
		return SystemSettings{}, fmt.Errorf("decode durable system settings: %w", err)
	}
	if !rawJSONHasKey(raw, "prometheus") {
		loaded.Prometheus = defaultPrometheusSettings()
	}
	if !rawJSONHasKey(raw, "client_downloads") {
		loaded.ClientDownloads = defaultClientDownloadsSettings()
	}
	loaded = normalizeLoadedSystemSettings(loaded, raw, fallback.General.MaxConcurrentTests)
	if err := validateLoadedSystemSettings(loaded, raw); err != nil {
		return SystemSettings{}, fmt.Errorf("validate durable system settings: %w", err)
	}
	return loaded, nil
}

func (tr *TestRunner) systemSettingsSnapshot() (SystemSettings, uint64) {
	tr.settingsRefreshMu.Lock()
	defer tr.settingsRefreshMu.Unlock()
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	return cloneSystemSettings(tr.settings), tr.settingsRevision
}

// refreshSystemSettingsFromStore keeps the complete settings snapshot
// consistent across HA replicas. force bypasses the short read throttle and is
// used before read-modify-write updates so stale replicas cannot overwrite a
// newer shared value.
func (tr *TestRunner) refreshSystemSettingsFromStore(force bool) {
	_ = tr.refreshSystemSettingsFromStoreContext(context.Background(), force)
}

// refreshSystemSettingsFromStoreContext coalesces durable reads across normal
// auth/settings callers and the lifecycle-owned readiness cadence. Production
// SQLite/PostgreSQL stores honor ctx; legacy stores retain the context-free path
// only for their existing synchronous callers and are never polled by the
// readiness cadence.
func (tr *TestRunner) refreshSystemSettingsFromStoreContext(ctx context.Context, force bool) error {
	return tr.refreshSystemSettingsFromStoreContextMode(ctx, force, false, false)
}

// refreshSystemSettingsFromStoreContextOpportunistic is reserved for the
// lifecycle-owned readiness startup/cadence path. It never waits for runner.mu;
// if a writer owns that lock, the writer's own publication wins and the cadence
// retries later.
func (tr *TestRunner) refreshSystemSettingsFromStoreContextOpportunistic(ctx context.Context, force bool) error {
	return tr.refreshSystemSettingsFromStoreContextMode(ctx, force, true, false)
}

func (tr *TestRunner) refreshSystemSettingsFromStoreContextStartup(ctx context.Context) error {
	return tr.refreshSystemSettingsFromStoreContextMode(ctx, true, true, true)
}

func (tr *TestRunner) refreshSystemSettingsFromStoreContextMode(ctx context.Context, force bool, opportunistic bool, retryContention bool) error {
	if tr == nil || tr.settingsStore == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		tr.settingsRefreshMu.Lock()
		now := time.Now()
		if inFlight := tr.settingsRefreshInFlight; inFlight != nil {
			tr.settingsRefreshMu.Unlock()
			if !force {
				return nil
			}
			select {
			case <-inFlight:
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if !force && !tr.settingsAuthRefreshAt.IsZero() && now.Sub(tr.settingsAuthRefreshAt) < systemSettingsAuthRefreshInterval {
			tr.settingsRefreshMu.Unlock()
			return nil
		}
		previousRefreshAt := tr.settingsAuthRefreshAt
		tr.settingsAuthRefreshAt = now
		revision := tr.settingsRevision
		done := make(chan struct{})
		tr.settingsRefreshInFlight = done
		tr.settingsRefreshMu.Unlock()

		var raw string
		var err error
		if contextual, ok := tr.settingsStore.(contextualSettingsPersistence); ok {
			raw, err = contextual.GetSettingContext(ctx, systemSettingsStoreKey)
		} else if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		} else {
			raw, err = tr.settingsStore.GetSetting(systemSettingsStoreKey)
		}
		var loaded SystemSettings
		if err == nil {
			if strings.TrimSpace(raw) == "" {
				// Deleting the durable settings row is the canonical reset-to-defaults
				// operation. Apply that reset coherently so the admission seqlock can
				// converge instead of comparing empty durable state to a stale cache.
				loaded = defaultSystemSettings(tr.defaultMaxTests)
			} else if decodeErr := json.Unmarshal([]byte(raw), &loaded); decodeErr != nil {
				err = decodeErr
			} else {
				if !rawJSONHasKey(raw, "prometheus") {
					loaded.Prometheus = defaultPrometheusSettings()
				}
				if !rawJSONHasKey(raw, "client_downloads") {
					loaded.ClientDownloads = defaultClientDownloadsSettings()
				}
				if !rawJSONHasKey(raw, "confluence") {
					loaded.Confluence = defaultConfluenceSystemSettings()
				}
				loaded = normalizeLoadedSystemSettings(loaded, raw, tr.defaultMaxTests)
			}
		}
		if err == nil {
			err = validateLoadedSystemSettings(loaded, raw)
		}

		installed := false
		reservationsDisabled := false
		maxConcurrentIncreased := false
		hasPendingTests := false
		tr.settingsRefreshMu.Lock()
		if err == nil && tr.settingsRevision == revision {
			locked := true
			if opportunistic {
				locked = tr.mu.TryLock()
			retryApply:
				for !locked && retryContention && ctx.Err() == nil {
					timer := time.NewTimer(time.Millisecond)
					select {
					case <-ctx.Done():
						timer.Stop()
						break retryApply
					case <-timer.C:
					}
					locked = tr.mu.TryLock()
				}
			} else {
				tr.mu.Lock()
			}
			if locked {
				// loaded is exclusively owned by this refresh. Assigning it is O(1)
				// under mu and avoids cloning unbounded settings slices while writers
				// are excluded.
				reservationsDisabled = tr.settings.CapacityPlanning.PodReservationsEnabled && !loaded.CapacityPlanning.PodReservationsEnabled
				maxConcurrentIncreased = loaded.General.MaxConcurrentTests > tr.settings.General.MaxConcurrentTests
				hasPendingTests = tr.hasPendingTestsLocked()
				tr.settings = loaded
				tr.allowRetainedCredentialTransportEdits.Store(loaded.ScriptImports.AllowRetainedCredentialTransportEdits)
				tr.maxTests = loaded.General.MaxConcurrentTests
				tr.invalidateCapacityAdvisoryCacheLocked()
				tr.publishRuntimeReadinessLocked(time.Now().UTC())
				tr.mu.Unlock()
				if tr.systemSettingsRaw != raw {
					tr.settingsRevision++
				}
				tr.systemSettingsRaw = raw
				installed = true
			} else {
				// An opportunistic readiness refresh must not suppress the next
				// attempt merely because runner.mu was momentarily held.
				tr.settingsAuthRefreshAt = previousRefreshAt
				if ctxErr := ctx.Err(); ctxErr != nil {
					err = ctxErr
				} else {
					err = errSystemSettingsApplyContended
				}
			}
		}
		tr.settingsRefreshInFlight = nil
		close(done)
		tr.settingsRefreshMu.Unlock()
		if installed {
			tr.setNotificationSettings(loaded.Notifications)
			if hasPendingTests && (reservationsDisabled || maxConcurrentIncreased) {
				go tr.promotePendingTests()
			}
		}
		return err
	}
}

func validateLoadedSystemSettings(loaded SystemSettings, raw string) error {
	if err := validateSystemSettings(loaded); err != nil {
		return err
	}
	if rawJSONHasKey(raw, "controller_scaling") {
		if err := validateControllerScalingSettings(loaded.ControllerScaling); err != nil {
			return err
		}
	}
	return nil
}

func redactedSystemSettingsResponse(settings SystemSettings) map[string]any {
	if settings.ControllerScaling == (ControllerScalingSettings{}) {
		settings.ControllerScaling = defaultControllerScalingSettings()
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		return map[string]any{}
	}
	var response map[string]any
	if err := json.Unmarshal(encoded, &response); err != nil {
		return map[string]any{}
	}
	delete(response, "_revision")
	notifications, _ := response["notifications"].(map[string]any)
	webhooks, _ := notifications["webhooks"].([]any)
	for _, item := range webhooks {
		webhook, ok := item.(map[string]any)
		if !ok {
			continue
		}
		apiToken, _ := webhook["api_token"].(string)
		if strings.TrimSpace(apiToken) != "" {
			webhook[redactedSecretConfiguredField] = true
		}
		webhook["api_token"] = ""
	}
	if confluence, ok := response["confluence"].(map[string]any); ok {
		caPEM, _ := confluence["ca_cert_pem"].(string)
		if strings.TrimSpace(caPEM) != "" {
			confluence["has_ca_cert_pem"] = true
		}
		confluence["ca_cert_pem"] = ""
	}
	return response
}

func preserveWriteOnlySystemSettingsSecrets(next SystemSettings, current SystemSettings) SystemSettings {
	out := cloneSystemSettings(next)
	type tokenCandidate struct {
		count int
		token string
	}
	currentTokens := make(map[string]tokenCandidate, len(current.Notifications.Webhooks))
	for _, webhook := range current.Notifications.Webhooks {
		if !notificationFormatUsesToken(webhook.Format) {
			continue
		}
		identity := notificationWebhookStableIdentity(webhook)
		candidate := currentTokens[identity]
		candidate.count++
		if strings.TrimSpace(webhook.APIToken) != "" {
			candidate.token = webhook.APIToken
		}
		currentTokens[identity] = candidate
	}
	nextCounts := make(map[string]int, len(out.Notifications.Webhooks))
	for _, webhook := range out.Notifications.Webhooks {
		if notificationFormatUsesToken(webhook.Format) {
			nextCounts[notificationWebhookStableIdentity(webhook)]++
		}
	}
	for index := range out.Notifications.Webhooks {
		webhook := &out.Notifications.Webhooks[index]
		if !notificationFormatUsesToken(webhook.Format) || strings.TrimSpace(webhook.APIToken) != "" {
			continue
		}
		identity := notificationWebhookStableIdentity(*webhook)
		candidate := currentTokens[identity]
		// A display-name edit must not discard a write-only token, but format+URL
		// is safe as a stable identity only when it names exactly one webhook on
		// each side. Duplicate endpoints fail closed instead of letting a reorder
		// or rename move one integration's token onto another.
		if candidate.count == 1 && nextCounts[identity] == 1 {
			webhook.APIToken = candidate.token
		}
	}
	return out
}

func notificationWebhookStableIdentity(webhook NotificationWebhookSettings) string {
	return strings.Join([]string{
		strings.ToLower(strings.TrimSpace(webhook.Format)),
		strings.TrimSpace(webhook.URL),
	}, "\x00")
}

func (tr *TestRunner) setNotificationSettings(settings NotificationsSettings) {
	if tr == nil {
		return
	}
	tr.notifications.Store(cloneNotificationsSettings(settings))
}

func (tr *TestRunner) currentNotificationSettings() NotificationsSettings {
	if tr == nil {
		return NotificationsSettings{}
	}
	stored := tr.notifications.Load()
	if stored == nil {
		return NotificationsSettings{}
	}
	settings, ok := stored.(NotificationsSettings)
	if !ok {
		return NotificationsSettings{}
	}
	return cloneNotificationsSettings(settings)
}

var errSystemSettingsConflict = errors.New("system settings changed concurrently; refresh and retry")

func (tr *TestRunner) UpdateSystemSettings(settings SystemSettings) (SystemSettings, error) {
	return tr.updateSystemSettings(settings, 0, false)
}

func (tr *TestRunner) updateSystemSettings(settings SystemSettings, expectedRevision uint64, enforceRevision bool) (SystemSettings, error) {
	normalized := cloneSystemSettings(settings)
	normalized.Thresholds = normalizeThresholdSettings(normalized.Thresholds)
	normalized.ArchiveRetention = normalizeArchiveRetentionSettings(normalized.ArchiveRetention)
	normalized.Auth = normalizeAuthSettings(normalized.Auth)
	normalized.Prometheus = normalizePrometheusSettings(normalized.Prometheus)
	normalized.OpenSearch = normalizeOpenSearchSettings(normalized.OpenSearch)
	normalized.Grafana = normalizeGrafanaSettings(normalized.Grafana)
	normalized.PowerBI = normalizePowerBISettings(normalized.PowerBI)
	normalized.Confluence = normalizeConfluenceSystemSettings(normalized.Confluence, true)
	normalized.AIAgent = normalizeAIAgentSettings(normalized.AIAgent)
	normalized.AdminSupport = normalizeAdminSupportSettings(normalized.AdminSupport)
	normalized.ClientApp = normalizeClientAppSettings(normalized.ClientApp)
	normalized.ClientDownloads = normalizeClientDownloadsSettings(normalized.ClientDownloads)
	if normalized.ControllerScaling == (ControllerScalingSettings{}) {
		normalized.ControllerScaling = defaultControllerScalingSettings()
	}
	normalized.MetricSLAs = normalizeMetricSLASettingsForUpdate(normalized.MetricSLAs)
	if err := validateSystemSettings(normalized); err != nil {
		return SystemSettings{}, err
	}
	if normalized.Auth.Mode == authModeLocal && (tr.durableExecutionFence || tr.scaleOutEnabled) {
		return SystemSettings{}, fmt.Errorf("auth.mode %q uses single-controller test sessions and is not permitted when multi-controller HA or scale-out is enabled", authModeLocal)
	}
	tr.mu.RLock()
	storedMetricSLADefaults := analysis.CloneMetricSLAs(tr.settings.MetricSLAs.Defaults)
	tr.mu.RUnlock()
	if err := validateSystemSettingsUpdateRules(normalized, storedMetricSLADefaults); err != nil {
		return SystemSettings{}, err
	}
	// Reject a pool-scoped reservation that points at a fleet pool which does not
	// exist (write-time only — load-time validation must tolerate a pool deleted
	// after the reservation was created).
	if err := tr.validateReservationPools(normalized); err != nil {
		return SystemSettings{}, err
	}
	// Canonicalize reservations before persisting so the on-disk shape matches
	// what every load path produces (normalizeLoadedSystemSettings applies the
	// same pass on restart). Runs after validation on purpose: rejection sees the
	// caller's literal rows, and the overbooking fence normalizes both sides
	// internally so this cannot change its admission math.
	normalized.CapacityPlanning.Reservations = normalizeCapacityReservations(normalized.CapacityPlanning.Reservations)

	normalized = cloneSystemSettings(normalized)
	revision, err := newSystemSettingsRevision()
	if err != nil {
		return SystemSettings{}, fmt.Errorf("generate settings revision: %w", err)
	}
	normalized.Revision = revision
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return SystemSettings{}, fmt.Errorf("encode settings: %w", err)
	}

	// Serialize writers, but do not hold the refresh mutex across storage I/O:
	// authentication reads use that mutex to coordinate their periodic refresh.
	// A generation check in refreshSystemSettingsFromStore prevents a stale read
	// that overlaps this write from installing afterward.
	tr.settingsWriteMu.Lock()
	defer tr.settingsWriteMu.Unlock()
	tr.settingsRefreshMu.Lock()
	if enforceRevision && tr.settingsRevision != expectedRevision {
		tr.settingsRefreshMu.Unlock()
		return SystemSettings{}, errSystemSettingsConflict
	}
	expectedRaw := tr.systemSettingsRaw
	tr.mu.RLock()
	currentFallback := cloneSystemSettings(tr.settings)
	tr.mu.RUnlock()
	tr.settingsRefreshMu.Unlock()
	if tr.settingsStore != nil {
		encodedString := string(encoded)
		if fenced, ok := tr.settingsStore.(capacityFencedSettingsCompareAndSwapper); ok {
			poolEnvelopes, snapshotErr := tr.PoolGeneratorEnvelopeSnapshot()
			if snapshotErr != nil {
				return SystemSettings{}, fmt.Errorf("resolve fleet capacity: %w", snapshotErr)
			}
			updated, err := fenced.CompareAndSwapSettingWithCapacityFence(
				systemSettingsStoreKey,
				expectedRaw,
				encodedString,
				time.Now().UTC(),
				func(current string, approved []*storage.CapacityReservation) error {
					before, err := systemSettingsFromStoredValue(current, currentFallback)
					if err != nil {
						return err
					}
					if conflict := capacityChangeOverbookingConflict(before, normalized, approved, approved, poolEnvelopes); conflict != "" {
						return fmt.Errorf("capacity_planning update rejected: %s", conflict)
					}
					return nil
				},
			)
			if err != nil {
				return SystemSettings{}, fmt.Errorf("persist settings: %w", err)
			}
			if !updated {
				return SystemSettings{}, errSystemSettingsConflict
			}
		} else if cas, ok := tr.settingsStore.(settingsCompareAndSwapper); ok {
			updated, err := cas.CompareAndSwapSetting(systemSettingsStoreKey, expectedRaw, encodedString)
			if err != nil {
				return SystemSettings{}, fmt.Errorf("persist settings: %w", err)
			}
			if !updated {
				return SystemSettings{}, errSystemSettingsConflict
			}
		} else if err := tr.settingsStore.SaveSetting(systemSettingsStoreKey, encodedString); err != nil {
			return SystemSettings{}, fmt.Errorf("persist settings: %w", err)
		}
	}

	tr.settingsRefreshMu.Lock()
	tr.settingsRevision++
	if tr.settingsStore != nil {
		tr.systemSettingsRaw = string(encoded)
	}
	hasPendingTests := false
	tr.mu.Lock()
	tr.settings = normalized
	tr.allowRetainedCredentialTransportEdits.Store(normalized.ScriptImports.AllowRetainedCredentialTransportEdits)
	tr.maxTests = normalized.General.MaxConcurrentTests
	// Capacity advisories are derived from settings (generator specs, headroom,
	// configured reservations), so a settings change must invalidate the cache.
	tr.invalidateCapacityAdvisoryCacheLocked()
	tr.publishRuntimeReadinessLocked(time.Now().UTC())
	hasPendingTests = tr.hasPendingTestsLocked()
	tr.mu.Unlock()
	tr.settingsAuthRefreshAt = time.Now()
	tr.setNotificationSettings(normalized.Notifications)
	tr.settingsRefreshMu.Unlock()
	if hasPendingTests && ((currentFallback.CapacityPlanning.PodReservationsEnabled && !normalized.CapacityPlanning.PodReservationsEnabled) ||
		normalized.General.MaxConcurrentTests > currentFallback.General.MaxConcurrentTests) {
		// Disabling reservations or raising global concurrency lets queued runs
		// proceed without waiting for another test completion.
		go tr.promotePendingTests()
	}

	return normalized, nil
}

func (tr *TestRunner) hasPendingTestsLocked() bool {
	for _, candidate := range tr.tests {
		if candidate != nil && candidate.Status == "PENDING" {
			return true
		}
	}
	return false
}
