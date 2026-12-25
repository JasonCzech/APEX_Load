package api

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/analysis"
)

// systemSettingsService is the narrow settings domain boundary used by the HTTP
// handlers. The TestRunner adapter below preserves existing construction while
// keeping HA refresh, partial-update merging, and revision-fenced persistence out
// of the transport layer.
type systemSettingsService interface {
	Get() SystemSettings
	Update(requested SystemSettings, rawBody []byte, expectedRevision string, beforeCommit systemSettingsBeforeCommit) (systemSettingsUpdateResult, error)
}

type systemSettingsBeforeCommit func(systemSettingsUpdatePlan) error

type systemSettingsUpdatePlan struct {
	Previous  SystemSettings
	Candidate SystemSettings
	// PolicyChanged is true when any governed script-import policy changed; it
	// requires a durable audit record before the commit. The two fields below
	// say which policy moved.
	PolicyChanged                      bool
	SourceSecretMigrationChanged       bool
	RetainedCredentialTransportChanged bool
	NotificationCredentialsChanged     bool
	PreviousCredentialCount            int
	CandidateCredentialCount           int
	// MetricSLADefaultsChanged is true when the metric SLA default list
	// changed; the ids say which defaults were added, changed or removed.
	MetricSLADefaultsChanged bool
	// MetricSLADefaultsReordered is true when the defaults both lists share
	// changed their relative order, which is the order runs freeze and
	// reports list them in.
	MetricSLADefaultsReordered bool
	MetricSLADefaultIDsAdded   []string
	MetricSLADefaultIDsChanged []string
	MetricSLADefaultIDsRemoved []string
}

type systemSettingsUpdateResult struct {
	systemSettingsUpdatePlan
	Updated SystemSettings
}

// systemSettingsUpdatePayload mirrors SystemSettings for strict request
// decoding, while admitting the response-only has_api_token and url_redacted
// projections emitted for notification webhooks. Those projections are
// intentionally not part of NotificationWebhookSettings and are discarded before
// the domain service sees the request.
type systemSettingsUpdatePayload struct {
	SystemSettings
	Notifications systemSettingsUpdateNotifications `json:"notifications"`
	Confluence    systemSettingsUpdateConfluence    `json:"confluence"`
	AIAgent       systemSettingsUpdateAIAgent       `json:"ai_agent"`
	AdminSupport  systemSettingsUpdateAdminSupport  `json:"admin_support"`
	// Revision is a response projection accepted and ignored so a GET document
	// can be echoed without weakening strict unknown-field validation.
	Revision string `json:"revision,omitempty"`
	// ExpectedRevision is the body-form optimistic concurrency precondition.
	// HTTP clients should normally send the GET ETag in If-Match instead.
	ExpectedRevision string `json:"expected_revision,omitempty"`
}

type systemSettingsUpdateNotifications struct {
	Webhooks []systemSettingsUpdateWebhook `json:"webhooks,omitempty"`
}

type systemSettingsUpdateWebhook struct {
	NotificationWebhookSettings
	HasAPIToken bool `json:"has_api_token,omitempty"`
	URLRedacted bool `json:"url_redacted,omitempty"`
}

type systemSettingsUpdateConfluence struct {
	ConfluenceSystemSettings
	HasCACertPEM   bool `json:"has_ca_cert_pem,omitempty"`
	ClearCACertPEM bool `json:"clear_ca_cert_pem,omitempty"`
}

type systemSettingsUpdateAIAgent struct {
	AIAgentSettings
	HasStoredAPIKey     bool `json:"has_stored_api_key,omitempty"`
	HasEnvAPIKey        bool `json:"has_env_api_key,omitempty"`
	KeyStorageAvailable bool `json:"key_storage_available,omitempty"`
}

type systemSettingsUpdateAdminSupport struct {
	AdminSupportSettings
	ActiveSource              string `json:"active_source,omitempty"`
	HasStoredWebhookURL       bool   `json:"has_stored_webhook_url,omitempty"`
	HasEnvWebhookURL          bool   `json:"has_env_webhook_url,omitempty"`
	WebhookHost               string `json:"webhook_host,omitempty"`
	ClientSecretSource        string `json:"client_secret_source,omitempty"`
	HasStoredClientSecret     bool   `json:"has_stored_client_secret,omitempty"`
	HasEnvClientSecret        bool   `json:"has_env_client_secret,omitempty"`
	WorkloadIdentityAvailable bool   `json:"workload_identity_available,omitempty"`
	KeyStorageAvailable       bool   `json:"key_storage_available,omitempty"`
}

type decodedSystemSettingsUpdate struct {
	Settings             SystemSettings
	ExpectedRevision     string
	ClearConfluenceCAPEM bool
}

func decodeSystemSettingsUpdate(body []byte) (decodedSystemSettingsUpdate, error) {
	var payload systemSettingsUpdatePayload
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return decodedSystemSettingsUpdate{}, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return decodedSystemSettingsUpdate{}, fmt.Errorf("request body must contain a single JSON value")
		}
		return decodedSystemSettingsUpdate{}, err
	}

	settings := payload.SystemSettings
	// Never trust the internal persistence projection from a client. Every
	// accepted update receives a fresh cryptographically random revision.
	settings.Revision = ""
	settings.Confluence = payload.Confluence.ConfluenceSystemSettings
	settings.AIAgent = payload.AIAgent.AIAgentSettings
	settings.AdminSupport = payload.AdminSupport.AdminSupportSettings
	settings.Notifications.Webhooks = make([]NotificationWebhookSettings, len(payload.Notifications.Webhooks))
	for i := range payload.Notifications.Webhooks {
		settings.Notifications.Webhooks[i] = payload.Notifications.Webhooks[i].NotificationWebhookSettings
	}
	return decodedSystemSettingsUpdate{
		Settings:             settings,
		ExpectedRevision:     strings.TrimSpace(payload.ExpectedRevision),
		ClearConfluenceCAPEM: payload.Confluence.ClearCACertPEM,
	}, nil
}

func decodedClearConfluenceCAPEM(rawBody []byte) bool {
	if len(rawBody) == 0 {
		return false
	}
	var payload struct {
		Confluence struct {
			ClearCACertPEM bool `json:"clear_ca_cert_pem"`
		} `json:"confluence"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		return false
	}
	return payload.Confluence.ClearCACertPEM
}

const systemSettingsRevisionPrefix = "ss-"

// systemSettingsRevision returns the nonce persisted atomically with the
// settings document. Legacy documents predate that field, so they receive a
// deterministic hash of the redacted representation until their first write
// persists a random nonce. No revision is ever derived from secret material.
func systemSettingsRevision(settings SystemSettings) string {
	if validSystemSettingsRevision(settings.Revision) {
		return settings.Revision
	}
	redacted := redactedSystemSettingsResponse(settings)
	redactNotificationWebhookURLsInResponse(redacted)
	redactConfluenceSettingsInResponse(redacted)
	redactAdminSupportSettingsInResponse(redacted)
	encoded, err := json.Marshal(redacted)
	if err != nil {
		// SystemSettings contains no unsupported JSON values. Keep a stable,
		// disclosure-safe fallback if that invariant is ever broken.
		return systemSettingsRevisionPrefix + fmt.Sprintf("%x", sha256.Sum256(nil))
	}
	return systemSettingsRevisionPrefix + fmt.Sprintf("%x", sha256.Sum256(encoded))
}

func newSystemSettingsRevision() (string, error) {
	var random [sha256.Size]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return systemSettingsRevisionPrefix + hex.EncodeToString(random[:]), nil
}

func systemSettingsETag(revision string) string {
	return strconv.Quote(strings.TrimSpace(revision))
}

func parseSystemSettingsIfMatch(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if value == "*" || strings.HasPrefix(value, "W/") || strings.Contains(value, ",") {
		return "", fmt.Errorf("If-Match must contain one strong system-settings ETag")
	}
	revision, err := strconv.Unquote(value)
	if err != nil || !validSystemSettingsRevision(revision) {
		return "", fmt.Errorf("If-Match must contain the quoted ETag returned by GET /api/v1/system/settings")
	}
	return revision, nil
}

func validSystemSettingsRevision(revision string) bool {
	revision = strings.TrimSpace(revision)
	if len(revision) != len(systemSettingsRevisionPrefix)+sha256.Size*2 ||
		!strings.HasPrefix(revision, systemSettingsRevisionPrefix) {
		return false
	}
	for _, char := range revision[len(systemSettingsRevisionPrefix):] {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

// systemSettingsBeforeCommitError distinguishes an audit/precondition failure
// from validation, persistence, and optimistic-concurrency failures returned by
// TestRunner.
type systemSettingsBeforeCommitError struct {
	err error
}

func (e *systemSettingsBeforeCommitError) Error() string {
	return fmt.Sprintf("system settings pre-commit check: %v", e.err)
}

func (e *systemSettingsBeforeCommitError) Unwrap() error {
	return e.err
}

type testRunnerSystemSettingsService struct {
	runner *TestRunner
}

func newTestRunnerSystemSettingsService(runner *TestRunner) systemSettingsService {
	return &testRunnerSystemSettingsService{runner: runner}
}

func (s *testRunnerSystemSettingsService) Get() SystemSettings {
	return s.runner.GetSystemSettingsDurable()
}

func (s *testRunnerSystemSettingsService) Update(requested SystemSettings, rawBody []byte, expectedRevision string, beforeCommit systemSettingsBeforeCommit) (systemSettingsUpdateResult, error) {
	// Settings PUT is a read-modify-write operation. Force the durable refresh so
	// a stale HA replica cannot merge against, then overwrite, a newer snapshot.
	s.runner.refreshSystemSettingsFromStore(true)
	current, internalRevision := s.runner.systemSettingsSnapshot()
	if systemSettingsRevision(current) != strings.TrimSpace(expectedRevision) {
		return systemSettingsUpdateResult{}, errSystemSettingsConflict
	}
	candidate := mergeOmittedSystemSettingsSections(requested, current, rawBody)
	candidate = preserveWriteOnlySystemSettingsSecrets(candidate, current)
	if !decodedClearConfluenceCAPEM(rawBody) && strings.TrimSpace(candidate.Confluence.CACertPEM) == "" && strings.TrimSpace(current.Confluence.CACertPEM) != "" {
		candidate.Confluence.CACertPEM = current.Confluence.CACertPEM
	}
	if rawJSONHasKey(string(rawBody), "controller_scaling") {
		candidate.ControllerScaling = normalizeControllerScalingSettings(candidate.ControllerScaling, string(rawBody))
		if err := validateControllerScalingSettings(candidate.ControllerScaling); err != nil {
			return systemSettingsUpdateResult{}, err
		}
	}
	if rawJSONHasKey(string(rawBody), "metric_slas") {
		prepared, err := prepareMetricSLADefaultsUpdate(candidate.MetricSLAs.Defaults, current.MetricSLAs)
		if err != nil {
			return systemSettingsUpdateResult{}, err
		}
		candidate.MetricSLAs = prepared
	}
	added, changed, removed := diffMetricSLADefaults(current.MetricSLAs.Defaults, candidate.MetricSLAs.Defaults)
	reordered := metricSLADefaultsReordered(current.MetricSLAs.Defaults, candidate.MetricSLAs.Defaults)
	previousCredentialCount := systemSettingsNotificationCredentialCount(current.Notifications)
	candidateCredentialCount := systemSettingsNotificationCredentialCount(candidate.Notifications)

	result := systemSettingsUpdateResult{systemSettingsUpdatePlan: systemSettingsUpdatePlan{
		Previous:                           current,
		Candidate:                          candidate,
		PolicyChanged:                      current.ScriptImports != candidate.ScriptImports,
		SourceSecretMigrationChanged:       current.ScriptImports.AllowSourceSecretMigration != candidate.ScriptImports.AllowSourceSecretMigration,
		RetainedCredentialTransportChanged: current.ScriptImports.AllowRetainedCredentialTransportEdits != candidate.ScriptImports.AllowRetainedCredentialTransportEdits,
		NotificationCredentialsChanged:     systemSettingsNotificationCredentialsChanged(current.Notifications, candidate.Notifications),
		PreviousCredentialCount:            previousCredentialCount,
		CandidateCredentialCount:           candidateCredentialCount,
		MetricSLADefaultsChanged:           len(added)+len(changed)+len(removed) > 0 || reordered,
		MetricSLADefaultsReordered:         reordered,
		MetricSLADefaultIDsAdded:           added,
		MetricSLADefaultIDsChanged:         changed,
		MetricSLADefaultIDsRemoved:         removed,
	}}
	if beforeCommit != nil {
		if err := beforeCommit(result.systemSettingsUpdatePlan); err != nil {
			return result, &systemSettingsBeforeCommitError{err: err}
		}
	}

	updated, err := s.runner.updateSystemSettings(candidate, internalRevision, true)
	if err != nil {
		return result, err
	}
	result.Updated = updated
	return result, nil
}

func systemSettingsNotificationCredentialCount(settings NotificationsSettings) int {
	count := 0
	for _, webhook := range settings.Webhooks {
		if strings.TrimSpace(webhook.APIToken) != "" {
			count++
		}
	}
	return count
}

// systemSettingsNotificationCredentialsChanged compares credentials as an
// order-independent multiset. Only a one-way token digest is retained in the
// temporary comparison key; neither the update plan nor any audit detail ever
// contains credential material.
func systemSettingsNotificationCredentialsChanged(previous, candidate NotificationsSettings) bool {
	fingerprint := func(settings NotificationsSettings) map[string]int {
		out := make(map[string]int)
		for _, webhook := range settings.Webhooks {
			if strings.TrimSpace(webhook.APIToken) == "" {
				continue
			}
			tokenDigest := sha256.Sum256([]byte(webhook.APIToken))
			key := notificationWebhookStableIdentity(webhook) + "\x00" + hex.EncodeToString(tokenDigest[:])
			out[key]++
		}
		return out
	}
	previousFingerprint := fingerprint(previous)
	candidateFingerprint := fingerprint(candidate)
	if len(previousFingerprint) != len(candidateFingerprint) {
		return true
	}
	for key, count := range previousFingerprint {
		if candidateFingerprint[key] != count {
			return true
		}
	}
	return false
}

// deviceRetentionDaysSent reports a body whose archive_retention section gives
// device_evidence_retention_days a value.
func deviceRetentionDaysSent(rawBody []byte) bool {
	var body map[string]json.RawMessage
	if json.Unmarshal(rawBody, &body) != nil {
		return false
	}
	for name, section := range body {
		if !strings.EqualFold(name, "archive_retention") {
			continue
		}
		var fields map[string]any
		if json.Unmarshal(section, &fields) != nil {
			return false
		}
		for field, value := range fields {
			if strings.EqualFold(field, "device_evidence_retention_days") {
				return value != nil
			}
		}
	}
	return false
}

// mergeOmittedSystemSettingsSections gives the monolithic PUT
// "replace the sections you sent" semantics: every top-level section the raw
// body omits is carried over from the stored settings. A client that omits a
// section (e.g. one predating the feature) must not zero out its stored
// configuration — for several sections the zero values normalize to defaults
// and validate clean, so without these merges the wipe would be silent
// (omitted thresholds discarded the SLA/fleet thresholds and disabled the
// error-rate auto-stop; omitted notifications deleted every webhook). To reset
// a section, send it explicitly (e.g. "thresholds": {}).
// TestMergeOmittedSystemSettingsSectionsIsComplete fails when a new
// SystemSettings section is added without a merge entry here.
func mergeOmittedSystemSettingsSections(requested SystemSettings, current SystemSettings, rawBody []byte) SystemSettings {
	merged := cloneSystemSettings(requested)
	raw := string(rawBody)
	if !rawJSONHasKey(raw, "general") {
		merged.General = current.General
	}
	if !rawJSONHasKey(raw, "thresholds") {
		merged.Thresholds = current.Thresholds
	}
	if !rawJSONHasKey(raw, "capacity_planning") {
		merged.CapacityPlanning = current.CapacityPlanning
	}
	if !rawJSONHasKey(raw, "archive_retention") {
		merged.ArchiveRetention = current.ArchiveRetention
	} else if !deviceRetentionDaysSent(rawBody) {
		// Device files past this window are deleted for good, so a client
		// that leaves the field out must not reset it to the default.
		merged.ArchiveRetention.DeviceEvidenceRetentionDays = current.ArchiveRetention.DeviceEvidenceRetentionDays
	}
	if !rawJSONHasKey(raw, "schedule_defaults") {
		merged.ScheduleDefaults = current.ScheduleDefaults
	}
	if !rawJSONHasKey(raw, "notifications") {
		merged.Notifications = current.Notifications
	}
	if !rawJSONHasKey(raw, "auth") {
		merged.Auth = current.Auth
	}
	if !rawJSONHasKey(raw, "github") {
		merged.GitHub = current.GitHub
	}
	if !rawJSONHasKey(raw, "prometheus") {
		merged.Prometheus = current.Prometheus
	}
	if !rawJSONHasKey(raw, "opensearch") {
		merged.OpenSearch = current.OpenSearch
	}
	if !rawJSONHasKey(raw, "client_app") {
		merged.ClientApp = current.ClientApp
	}
	if !rawJSONHasKey(raw, "client_downloads") {
		merged.ClientDownloads = current.ClientDownloads
	}
	if !rawJSONHasKey(raw, "script_imports") {
		merged.ScriptImports = current.ScriptImports
	}
	if !rawJSONHasKey(raw, "powerbi") {
		merged.PowerBI = current.PowerBI
	}
	if !rawJSONHasKey(raw, "confluence") {
		merged.Confluence = cloneConfluenceSystemSettings(current.Confluence)
	}
	if !rawJSONHasKey(raw, "ai_agent") {
		merged.AIAgent = cloneAIAgentSettings(current.AIAgent)
	}
	if !rawJSONHasKey(raw, "admin_support") {
		merged.AdminSupport = cloneAdminSupportSettings(current.AdminSupport)
	}
	if !rawJSONHasKey(raw, "grafana") {
		merged.Grafana = current.Grafana
	}
	if !rawJSONHasKey(raw, "controller_scaling") {
		merged.ControllerScaling = cloneControllerScalingSettings(current.ControllerScaling)
	}
	if !rawJSONHasKey(raw, "metric_slas") {
		merged.MetricSLAs = cloneMetricSLASettings(current.MetricSLAs)
	}
	return merged
}

// prepareMetricSLADefaultsUpdate mints an id for each new default sent
// without one. Ids a client supplies are kept as given; the write-time rules
// (validateMetricSLADefaultsUpdate) judge them, including the identity lock.
// The id of a removed default may be used again: scenario overrides written
// for the removed default then apply to the new one (documented for
// administrators).
func prepareMetricSLADefaultsUpdate(requested []analysis.MetricSLA, current MetricSLASettings) (MetricSLASettings, error) {
	taken := make(map[string]bool, len(requested)+len(current.Defaults))
	for _, sla := range current.Defaults {
		taken[sla.ID] = true
	}
	for _, sla := range requested {
		taken[sla.ID] = true
	}
	out := MetricSLASettings{Defaults: analysis.CloneMetricSLAs(requested)}
	if out.Defaults == nil {
		out.Defaults = []analysis.MetricSLA{}
	}
	for i := range out.Defaults {
		if strings.TrimSpace(out.Defaults[i].ID) != "" {
			continue
		}
		id, err := newMetricSLADefaultID(taken)
		if err != nil {
			return MetricSLASettings{}, err
		}
		out.Defaults[i].ID = id
		taken[id] = true
	}
	return out, nil
}

func newMetricSLADefaultID(taken map[string]bool) (string, error) {
	for attempt := 0; attempt < 8; attempt++ {
		var buf [6]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return "", fmt.Errorf("mint metric SLA id: %w", err)
		}
		id := "sla-" + hex.EncodeToString(buf[:])
		if !taken[id] {
			return id, nil
		}
	}
	return "", fmt.Errorf("mint metric SLA id: no free id")
}

// canonicalMetricSLAForDiff treats an empty dimension map like an absent one,
// as they encode the same SLA.
func canonicalMetricSLAForDiff(sla analysis.MetricSLA) analysis.MetricSLA {
	out := analysis.CloneMetricSLA(sla)
	if len(out.Dimensions) == 0 {
		out.Dimensions = nil
	}
	return out
}

// diffMetricSLADefaults reports which default ids were added, changed or
// removed, for the settings audit record.
func diffMetricSLADefaults(previous, candidate []analysis.MetricSLA) (added, changed, removed []string) {
	before := make(map[string]analysis.MetricSLA, len(previous))
	for _, sla := range previous {
		before[sla.ID] = canonicalMetricSLAForDiff(sla)
	}
	seen := make(map[string]bool, len(candidate))
	for _, sla := range candidate {
		seen[sla.ID] = true
		old, ok := before[sla.ID]
		switch {
		case !ok:
			added = append(added, sla.ID)
		case !reflect.DeepEqual(old, canonicalMetricSLAForDiff(sla)):
			changed = append(changed, sla.ID)
		}
	}
	for _, sla := range previous {
		if !seen[sla.ID] {
			removed = append(removed, sla.ID)
		}
	}
	return added, changed, removed
}

// metricSLADefaultsReordered reports whether the defaults present before and
// after an update changed their relative order.
func metricSLADefaultsReordered(previous, candidate []analysis.MetricSLA) bool {
	after := make(map[string]bool, len(candidate))
	for _, sla := range candidate {
		after[sla.ID] = true
	}
	before := make(map[string]bool, len(previous))
	var kept []string
	for _, sla := range previous {
		before[sla.ID] = true
		if after[sla.ID] {
			kept = append(kept, sla.ID)
		}
	}
	next := 0
	for _, sla := range candidate {
		if !before[sla.ID] {
			continue
		}
		if next >= len(kept) || kept[next] != sla.ID {
			return true
		}
		next++
	}
	return false
}

func (s *Server) systemSettingsDomainService() systemSettingsService {
	if s.settingsService != nil {
		if adapter, ok := s.settingsService.(*testRunnerSystemSettingsService); ok && adapter.runner != s.runner {
			// A few focused internal tests historically replace Server.runner after
			// construction. Keep that compatibility without changing production
			// constructor behavior or overriding an explicitly injected test service.
			return newTestRunnerSystemSettingsService(s.runner)
		}
		return s.settingsService
	}
	// Preserve compatibility for focused tests and internal callers that build a
	// Server literal with only the historical runner field.
	return newTestRunnerSystemSettingsService(s.runner)
}
