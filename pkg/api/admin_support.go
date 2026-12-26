package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jasonczech/apexload/pkg/buildinfo"
	"github.com/jasonczech/apexload/pkg/credential"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/scrub"
	"github.com/jasonczech/apexload/pkg/secretstore"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	supportBundleSchemaVersion              = "apexload.support_bundle.v1"
	maxDiagnosticBundleJSONBytes            = 65536
	maxRetainedAdminSupportRequests         = 1000
	adminSupportPrincipalRateLimit          = 6
	adminSupportPrincipalRateWindow         = 5 * time.Minute
	adminSupportGlobalRateLimit             = 30
	adminSupportGlobalRateWindow            = time.Hour
	adminSupportIdempotencyDigestKeySetting = "security.admin_support_idempotency_hmac_key.v1"
	adminSupportIdempotencyKeyDomain        = "apexload:admin-support:idempotency-key:v1"
	adminSupportIdempotencyRequestDomain    = "apexload:admin-support:idempotency-request:v1"
	adminSupportReplayPendingPollWindow     = 1500 * time.Millisecond
	adminSupportReplayPendingPollInterval   = 100 * time.Millisecond
	adminSupportReplayUnclaimedGrace        = 2 * time.Second
	maxAdminSupportIdempotencyKeyBytes      = 128
	maxAdminSupportReplayProvenanceEntries  = 1024
	adminSupportReplayProvenanceTTL         = 24 * time.Hour
	adminSupportCompletionTimeout           = 5 * time.Second

	maxSupportClientErrors       = 25
	maxSupportAPIFailures        = 25
	maxSupportAICompanionTurns   = 6
	maxSupportRecentRunErrors    = 10
	maxSupportReplayFailedEvents = 10
	maxSupportDesktopDiagBytes   = 4096

	maxSupportTitleBytes        = 640
	maxSupportTitleRunes        = 160
	maxSupportDescriptionBytes  = 16384
	maxSupportDescriptionRunes  = 4000
	maxSupportContactNoteRunes  = 256
	maxSupportPageRouteRunes    = 256
	maxSupportSurfaceRunes      = 32
	maxSupportClientMsgRunes    = 500
	maxSupportClientStackRunes  = 1024
	maxSupportCompStackRunes    = 512
	maxSupportAPIMethodRunes    = 16
	maxSupportAPIPathRunes      = 256
	maxSupportAPIReqIDRunes     = 128
	maxSupportAPIMsgRunes       = 300
	maxSupportAITurnRoleRunes   = 24
	maxSupportAITurnContentRune = 1500
)

type SupportStatusResponse struct {
	Enabled            bool   `json:"enabled"`
	Configured         bool   `json:"configured"`
	AllowAgentRequests bool   `json:"allow_agent_requests"`
	ChannelLabel       string `json:"channel_label,omitempty"`
	Guidance           string `json:"guidance,omitempty"`
}

type SupportClientErrorItem struct {
	Kind           string `json:"kind"`
	Message        string `json:"message"`
	Stack          string `json:"stack,omitempty"`
	ComponentStack string `json:"component_stack,omitempty"`
	Path           string `json:"path,omitempty"`
	Timestamp      string `json:"timestamp,omitempty"`
}

type SupportAPIFailureItem struct {
	Method    string `json:"method"`
	Path      string `json:"path"`
	Status    int    `json:"status"`
	RequestID string `json:"request_id,omitempty"`
	Message   string `json:"message,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
}

type SupportAICompanionTurn struct {
	Role      string `json:"role"`
	Content   string `json:"content"`
	Timestamp string `json:"timestamp,omitempty"`
}

type CreateSupportRequestPayload struct {
	Category           string                   `json:"category"`
	Severity           string                   `json:"severity,omitempty"`
	Source             string                   `json:"source,omitempty"`
	Surface            string                   `json:"surface,omitempty"`
	Title              string                   `json:"title"`
	Description        string                   `json:"description"`
	ContactNote        string                   `json:"contact_note,omitempty"`
	PageRoute          string                   `json:"page_route,omitempty"`
	ProjectID          string                   `json:"project_id,omitempty"`
	TestID             string                   `json:"test_id,omitempty"`
	ScriptID           string                   `json:"script_id,omitempty"`
	ReplaySessionID    string                   `json:"replay_session_id,omitempty"`
	AttachDiagnostics  *bool                    `json:"attach_diagnostics,omitempty"`
	ClientErrors       []SupportClientErrorItem `json:"client_errors,omitempty"`
	APIFailures        []SupportAPIFailureItem  `json:"api_failures,omitempty"`
	AICompanionTurns   []SupportAICompanionTurn `json:"ai_companion_turns,omitempty"`
	DesktopDiagnostics map[string]any           `json:"desktop_diagnostics,omitempty"`
}

type CreateSupportRequestResponse struct {
	ID              string    `json:"id"`
	Status          string    `json:"status"`
	DeliveryStatus  string    `json:"delivery_status"`
	DeliveryError   string    `json:"delivery_error,omitempty"`
	ChannelLabel    string    `json:"channel_label,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	TruncationNotes []string  `json:"truncation_notes,omitempty"`
}

type SupportDiagnosticBundle struct {
	SchemaVersion     string                       `json:"schema_version"`
	GeneratedAt       string                       `json:"generated_at"`
	AppBuild          SupportBundleAppBuild        `json:"app_build"`
	Reporter          SupportBundleReporter        `json:"reporter"`
	VerifiedContext   SupportBundleVerifiedContext `json:"verified_context"`
	RunDiagnostics    *SupportBundleRunDiagnostics `json:"run_diagnostics"`
	ReplayDiagnostics *SupportBundleReplayDiag     `json:"replay_diagnostics"`
	ClientReported    SupportBundleClientReported  `json:"client_reported"`
	TruncationNotes   []string                     `json:"truncation_notes"`
}

type SupportBundleAppBuild struct {
	Version   string `json:"version"`
	Commit    string `json:"commit,omitempty"`
	Surface   string `json:"surface"`
	UserAgent string `json:"user_agent,omitempty"`
}

type SupportBundleReporter struct {
	PrincipalType   string   `json:"principal_type"`
	ID              string   `json:"id,omitempty"`
	Subject         string   `json:"subject"`
	DisplayName     string   `json:"display_name,omitempty"`
	Email           string   `json:"email,omitempty"`
	ContactNote     string   `json:"contact_note,omitempty"`
	GlobalRoles     []string `json:"global_roles,omitempty"`
	DomainRoles     []string `json:"domain_roles,omitempty"`
	RepositoryRoles []string `json:"application_repository_roles,omitempty"`
	ProjectRoles    []string `json:"project_roles,omitempty"`
}

type SupportBundleVerifiedContext struct {
	PageRoute       string `json:"page_route,omitempty"`
	ProjectID       string `json:"project_id,omitempty"`
	ProjectName     string `json:"project_name,omitempty"`
	TestID          string `json:"test_id,omitempty"`
	ScriptID        string `json:"script_id,omitempty"`
	ReplaySessionID string `json:"replay_session_id,omitempty"`
}

type SupportBundleRunErrorItem struct {
	Action     string `json:"action,omitempty"`
	Group      string `json:"group,omitempty"`
	StatusCode int    `json:"status_code,omitempty"`
	Error      string `json:"error"`
	Count      int64  `json:"count"`
}

type SupportBundleRunDiagnostics struct {
	TestID              string                      `json:"test_id"`
	Name                string                      `json:"name"`
	Status              string                      `json:"status"`
	FailureReason       string                      `json:"failure_reason,omitempty"`
	TelemetryStatus     string                      `json:"telemetry_status,omitempty"`
	TelemetryConditions []string                    `json:"telemetry_conditions,omitempty"`
	RecentErrors        []SupportBundleRunErrorItem `json:"recent_errors,omitempty"`
}

type SupportBundleReplayDiag struct {
	SessionID    string   `json:"session_id"`
	Kind         string   `json:"kind"`
	ScriptID     string   `json:"script_id,omitempty"`
	Protocol     string   `json:"protocol,omitempty"`
	Status       string   `json:"status"`
	Error        string   `json:"error,omitempty"`
	FailedEvents []string `json:"failed_events,omitempty"`
}

type SupportBundleClientReported struct {
	TrustNotice        string                   `json:"trust_notice"`
	UnverifiedContext  map[string]string        `json:"unverified_context,omitempty"`
	ClientErrors       []SupportClientErrorItem `json:"client_errors"`
	APIFailures        []SupportAPIFailureItem  `json:"api_failures"`
	DesktopDiagnostics map[string]any           `json:"desktop_diagnostics,omitempty"`
	AICompanionTurns   []SupportAICompanionTurn `json:"ai_companion_turns"`
}

type AdminSupportTestWebhookRequest struct {
	ExpectedRevision string `json:"expected_revision,omitempty"`
}

type AdminSupportTestWebhookResponse struct {
	OK             bool   `json:"ok"`
	DeliveryStatus string `json:"delivery_status"`
	WebhookHost    string `json:"webhook_host,omitempty"`
}

type ListAdminSupportRequestsResponse struct {
	Requests []storage.AdminSupportRequest `json:"requests"`
	Total    int                           `json:"total"`
	Limit    int                           `json:"limit"`
	Offset   int                           `json:"offset"`
}

type AdminSupportRequestDetailResponse struct {
	Request          storage.AdminSupportRequest `json:"request"`
	DiagnosticBundle *SupportDiagnosticBundle    `json:"diagnostic_bundle,omitempty"`
}

type UpdateAdminSupportRequestPayload struct {
	ExpectedStatus string `json:"expected_status"`
	Status         string `json:"status"`
}

type adminSupportIdempotencyEntry struct {
	requestHash string
	done        chan struct{}
}

type supportReplayRedactionEntry struct {
	scripts        []*dsl.Script
	rules          []engine.RedactionRule
	secrets        []string
	runtimeSecrets map[string]string
	recordedAt     time.Time
}

type supportRunGroupRedaction struct {
	scripts        []*dsl.Script
	scriptIDToLoad string
	runtimeSecrets map[string]string
	pinnedSecrets  map[string]string
	hasPinned      bool
}

type supportRunRedactionInputs struct {
	groups                []supportRunGroupRedaction
	rules                 []engine.RedactionRule
	secrets               []string
	startedAt             *time.Time
	requiresPinnedSecrets bool
	redactionWithheld     bool
}

type adminSupportRateWindow struct {
	count   int
	resetAt time.Time
}

func newAdminSupportRequestID() string {
	var buf [12]byte
	_, _ = rand.Read(buf[:])
	return "sup_" + hex.EncodeToString(buf[:])
}

func (s *Server) adminSupportStore() (storage.AdminSupportRequestStore, bool) {
	if s == nil || s.store == nil {
		return nil, false
	}
	store, ok := s.store.(storage.AdminSupportRequestStore)
	return store, ok
}

func sanitizeSupportControlAndBidi(raw string, allowNewlines bool) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range strings.ToValidUTF8(raw, "\uFFFD") {
		if telemetryBidiControl(r) || r == '\u2028' || r == '\u2029' || (r >= 0x80 && r <= 0x9F) {
			if allowNewlines && (r == '\u2028' || r == '\u2029') {
				b.WriteByte('\n')
			} else {
				b.WriteByte(' ')
			}
			continue
		}
		if r == '\n' && allowNewlines {
			b.WriteByte('\n')
			continue
		}
		if r == '\t' && allowNewlines {
			b.WriteByte(' ')
			continue
		}
		if unicode.IsControl(r) {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func scrubBundleString(redactor *engine.RedactionConfig, value string, maxRunes int, allowNewlines bool) string {
	cleaned := sanitizeSupportControlAndBidi(value, allowNewlines)
	if redactor != nil {
		cleaned = redactor.ScrubText(cleaned)
	}
	cleaned = scrub.Value(cleaned, scrub.Policy{})
	cleaned = strings.TrimSpace(cleaned)
	return truncateRunes(cleaned, maxRunes)
}

func scrubBundleURLOrRoute(redactor *engine.RedactionConfig, value string, maxRunes int) string {
	cleaned := sanitizeSupportControlAndBidi(value, false)
	if redactor != nil {
		cleaned = redactor.ScrubText(cleaned)
	}
	cleaned = scrub.ValueURL(cleaned, scrub.Policy{})
	cleaned = scrub.Value(cleaned, scrub.Policy{})
	cleaned = strings.TrimSpace(cleaned)
	return truncateRunes(cleaned, maxRunes)
}

const maxSupportJSONWalkDepth = 8

func scrubArbitraryJSONValue(redactor *engine.RedactionConfig, value any, depth int) any {
	if depth > maxSupportJSONWalkDepth {
		return "[TRUNCATED_DEPTH]"
	}
	switch typed := value.(type) {
	case nil, bool, float64, float32, int, int64, int32, uint, uint64, uint32, json.Number:
		return typed
	case string:
		lower := strings.ToLower(strings.TrimSpace(typed))
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			return scrubBundleURLOrRoute(redactor, typed, 512)
		}
		return scrubBundleString(redactor, typed, 512, false)
	case map[string]any:
		out := make(map[string]any, len(typed))
		for rawKey, child := range typed {
			cleanKey := scrubBundleString(redactor, rawKey, 128, false)
			if cleanKey == "" {
				continue
			}
			if credential.SensitiveName(rawKey) || credential.SensitiveEnvName(rawKey) || credential.SensitiveName(cleanKey) || credential.SensitiveEnvName(cleanKey) {
				out[cleanKey] = "[REDACTED]"
				continue
			}
			if existing, exists := out[cleanKey]; exists && existing == "[REDACTED]" {
				continue
			}
			out[cleanKey] = scrubArbitraryJSONValue(redactor, child, depth+1)
		}
		return out
	case []any:
		limit := len(typed)
		if limit > 64 {
			limit = 64
		}
		out := make([]any, 0, limit)
		for i := 0; i < limit; i++ {
			out = append(out, scrubArbitraryJSONValue(redactor, typed[i], depth+1))
		}
		return out
	default:
		// Normalize any custom typed slices/maps via JSON round-trip first, then walk strings.
		raw, err := json.Marshal(typed)
		if err != nil {
			return nil
		}
		var generic any
		if err := json.Unmarshal(raw, &generic); err != nil {
			return nil
		}
		return scrubArbitraryJSONValue(redactor, generic, depth+1)
	}
}

func scrubArbitraryJSONMap(redactor *engine.RedactionConfig, input map[string]any) map[string]any {
	if len(input) == 0 {
		return nil
	}
	walked, ok := scrubArbitraryJSONValue(redactor, input, 0).(map[string]any)
	if !ok || len(walked) == 0 {
		return nil
	}
	encoded, err := json.Marshal(walked)
	if err != nil {
		return nil
	}
	if len(encoded) > maxSupportDesktopDiagBytes {
		return map[string]any{"truncated": true}
	}
	var out map[string]any
	if err := json.Unmarshal(encoded, &out); err != nil {
		return nil
	}
	return out
}

func validateIdempotencyHeaderKey(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > maxAdminSupportIdempotencyKeyBytes {
		return "", fmt.Errorf("Idempotency-Key must not exceed %d characters", maxAdminSupportIdempotencyKeyBytes)
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x21 || trimmed[i] > 0x7E {
			return "", errors.New("Idempotency-Key must contain only visible ASCII characters")
		}
	}
	return trimmed, nil
}

func extractSingleIdempotencyHeaderKey(headers http.Header, headerName, firstValue string) (string, error) {
	values := headers.Values(headerName)
	if len(values) == 0 {
		return "", nil
	}
	if len(values) > 1 {
		return "", fmt.Errorf("at most one %s header may be supplied", headerName)
	}
	if strings.TrimSpace(firstValue) == "" {
		return "", fmt.Errorf("%s must not be empty when supplied", headerName)
	}
	return validateIdempotencyHeaderKey(firstValue)
}

func (s *Server) adminSupportIdempotencyDigests(
	ctx context.Context,
	principalKey, idempKey string,
	payload CreateSupportRequestPayload,
) (string, string, error) {
	if s == nil || s.store == nil {
		return "", "", errors.New("idempotency digest storage is unavailable")
	}
	digestKey, err := s.persistentDigestKeyContext(ctx, adminSupportIdempotencyDigestKeySetting, "admin support idempotency")
	if err != nil {
		return "", "", err
	}
	keyHash, err := directImportHMAC(digestKey, adminSupportIdempotencyKeyDomain, []string{principalKey, idempKey})
	if err != nil {
		return "", "", err
	}
	requestHash, err := directImportHMAC(digestKey, adminSupportIdempotencyRequestDomain, payload)
	if err != nil {
		return "", "", err
	}
	return keyHash, requestHash, nil
}

func (s *Server) beginAdminSupportIdempotencyInFlight(
	ctx context.Context,
	keyHash, requestHash string,
) (mismatch bool, release func(), err error) {
	if s == nil || keyHash == "" {
		return false, func() {}, nil
	}
	for {
		s.adminSupportIdempMu.Lock()
		if s.adminSupportIdempotency == nil {
			s.adminSupportIdempotency = make(map[string]*adminSupportIdempotencyEntry, 16)
		}
		if active, ok := s.adminSupportIdempotency[keyHash]; ok {
			if active.requestHash != requestHash {
				s.adminSupportIdempMu.Unlock()
				return true, nil, nil
			}
			waitCh := active.done
			s.adminSupportIdempMu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return false, nil, ctx.Err()
			}
		}

		reserved := &adminSupportIdempotencyEntry{
			requestHash: requestHash,
			done:        make(chan struct{}),
		}
		s.adminSupportIdempotency[keyHash] = reserved
		s.adminSupportIdempMu.Unlock()

		released := false
		return false, func() {
			s.adminSupportIdempMu.Lock()
			defer s.adminSupportIdempMu.Unlock()
			if released {
				return
			}
			released = true
			if s.adminSupportIdempotency[keyHash] == reserved {
				delete(s.adminSupportIdempotency, keyHash)
			}
			close(reserved.done)
		}, nil
	}
}

func responseFromStoredSupportRequest(record *storage.AdminSupportRequest, channelLabel string) CreateSupportRequestResponse {
	if record == nil {
		return CreateSupportRequestResponse{ChannelLabel: channelLabel}
	}
	var notes []string
	if parsed := parseStoredSupportDiagnosticBundle(record.DiagnosticBundleJSON); parsed != nil && len(parsed.TruncationNotes) > 0 {
		notes = append([]string(nil), parsed.TruncationNotes...)
	}
	return CreateSupportRequestResponse{
		ID:              record.ID,
		Status:          record.Status,
		DeliveryStatus:  record.DeliveryStatus,
		DeliveryError:   record.DeliveryError,
		ChannelLabel:    channelLabel,
		CreatedAt:       record.CreatedAt,
		TruncationNotes: notes,
	}
}

func (s *Server) replayStoredSupportRequest(
	ctx context.Context,
	store storage.AdminSupportRequestStore,
	settings AdminSupportSettings,
	existing *storage.AdminSupportRequest,
) CreateSupportRequestResponse {
	if existing == nil {
		return CreateSupportRequestResponse{ChannelLabel: settings.ChannelLabel}
	}
	current := existing
	if current.DeliveryStatus == storage.AdminSupportDeliveryPending {
		now := time.Now().UTC()
		staleBefore := now.Add(-adminSupportStalePendingAge)
		recoverableUnclaimed := current.DeliveryAttempts == 0 && !current.UpdatedAt.After(now.Add(-adminSupportReplayUnclaimedGrace))
		recoverableStale := current.DeliveryAttempts > 0 && !current.UpdatedAt.After(staleBefore)
		if recoverableUnclaimed || recoverableStale {
			if release, acquired := s.tryAcquireAdminSupportDeliverySlot(); acquired {
				defer release()
				if claimed, claimErr := store.ClaimAdminSupportRequestDeliveryAttempt(ctx, current.ID, current.DeliveryAttempts, staleBefore, now); claimErr == nil && claimed {
					attemptNumber := current.DeliveryAttempts + 1
					parsedBundle := parseStoredSupportDiagnosticBundle(current.DiagnosticBundleJSON)
					cardInput := buildCardInputFromSupportRecord(current, parsedBundle, settings.DashboardBaseURL, "")
					encodedCard, _, cardErr := buildAdminSupportTeamsPayload(cardInput)
					var sendErr error
					if cardErr != nil {
						sendErr = cardErr
					} else {
						sendErr = s.deliverAdminSupportTeamsPayload(ctx, settings, encodedCard, fmt.Sprintf("%s:%d", current.ID, attemptNumber))
					}
					completeNow := time.Now().UTC()
					persistCtx, persistCancel := context.WithTimeout(context.WithoutCancel(ctx), adminSupportCompletionTimeout)
					if sendErr == nil {
						if compErr := store.CompleteAdminSupportRequestDeliveryAttempt(persistCtx, current.ID, attemptNumber, storage.AdminSupportDeliveryAccepted, "", completeNow); compErr != nil {
							slog.Warn("admin support: failed to record replayed delivery acceptance", "request_id", current.ID, "err", compErr)
						}
					} else {
						errMsg := formatAdminSupportDeliveryError(sendErr)
						if compErr := store.CompleteAdminSupportRequestDeliveryAttempt(persistCtx, current.ID, attemptNumber, storage.AdminSupportDeliveryFailed, errMsg, completeNow); compErr != nil {
							slog.Warn("admin support: failed to record replayed delivery failure", "request_id", current.ID, "err", compErr)
						}
					}
					persistCancel()
					if reloaded, err := store.GetAdminSupportRequest(ctx, current.ID); err == nil && reloaded != nil {
						current = reloaded
					}
				}
			}
		} else {
			deadline := now.Add(adminSupportReplayPendingPollWindow)
			ticker := time.NewTicker(adminSupportReplayPendingPollInterval)
			defer ticker.Stop()
			for current.DeliveryStatus == storage.AdminSupportDeliveryPending && time.Now().UTC().Before(deadline) {
				select {
				case <-ctx.Done():
					return responseFromStoredSupportRequest(current, settings.ChannelLabel)
				case <-ticker.C:
					reloaded, err := store.GetAdminSupportRequest(ctx, current.ID)
					if err != nil || reloaded == nil {
						return responseFromStoredSupportRequest(current, settings.ChannelLabel)
					}
					current = reloaded
				}
			}
		}
	}
	return responseFromStoredSupportRequest(current, settings.ChannelLabel)
}

func (s *Server) hasActiveOrRetainedReplaySession(sessionID string) bool {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	if s.scriptDebug != nil {
		if _, ok := s.scriptDebug.Get(sessionID); ok {
			return true
		}
	}
	if s.browserReplay != nil {
		if _, ok := s.browserReplay.Get(sessionID); ok {
			return true
		}
	}
	return false
}

func (s *Server) recordReplaySupportRedaction(
	sessionID string,
	executed *dsl.Script,
	storedBase *dsl.Script,
	rules []engine.RedactionRule,
	variables map[string]string,
	runtimeSecrets map[string]string,
) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	var scripts []*dsl.Script
	if executed != nil {
		scripts = append(scripts, executed)
	}
	if storedBase != nil && storedBase != executed {
		scripts = append(scripts, storedBase)
	}
	var secrets []string
	for _, val := range variables {
		if strings.TrimSpace(val) != "" {
			secrets = append(secrets, val)
		}
	}
	for _, val := range runtimeSecrets {
		if strings.TrimSpace(val) != "" {
			secrets = append(secrets, val)
		}
	}
	copiedRules := append([]engine.RedactionRule(nil), rules...)
	now := time.Now().UTC()

	// Collect candidate keys first so we never call manager locks while holding adminSupportReplayProvMu.
	s.adminSupportReplayProvMu.Lock()
	var candidateKeys []string
	if len(s.adminSupportReplayProvenance) >= maxAdminSupportReplayProvenanceEntries {
		candidateKeys = make([]string, 0, len(s.adminSupportReplayProvenance))
		for k := range s.adminSupportReplayProvenance {
			if k != sessionID {
				candidateKeys = append(candidateKeys, k)
			}
		}
	}
	s.adminSupportReplayProvMu.Unlock()

	var retiredKeys []string
	for _, k := range candidateKeys {
		if !s.hasActiveOrRetainedReplaySession(k) {
			retiredKeys = append(retiredKeys, k)
		}
	}

	s.adminSupportReplayProvMu.Lock()
	defer s.adminSupportReplayProvMu.Unlock()
	if s.adminSupportReplayProvenance == nil {
		s.adminSupportReplayProvenance = make(map[string]supportReplayRedactionEntry, 16)
	}
	for _, k := range retiredKeys {
		delete(s.adminSupportReplayProvenance, k)
	}
	if len(s.adminSupportReplayProvenance) >= maxAdminSupportReplayProvenanceEntries {
		cutoff := now.Add(-adminSupportReplayProvenanceTTL)
		var oldestKey string
		var oldestTime time.Time
		for k, v := range s.adminSupportReplayProvenance {
			if v.recordedAt.Before(cutoff) {
				delete(s.adminSupportReplayProvenance, k)
				continue
			}
			if oldestKey == "" || v.recordedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.recordedAt
			}
		}
		if len(s.adminSupportReplayProvenance) >= maxAdminSupportReplayProvenanceEntries && oldestKey != "" {
			delete(s.adminSupportReplayProvenance, oldestKey)
		}
	}
	s.adminSupportReplayProvenance[sessionID] = supportReplayRedactionEntry{
		scripts:        scripts,
		rules:          copiedRules,
		secrets:        secrets,
		runtimeSecrets: cloneRuntimeSecretValues(runtimeSecrets),
		recordedAt:     now,
	}
}

func (s *Server) lookupReplaySupportRedaction(sessionID string) (supportReplayRedactionEntry, bool) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return supportReplayRedactionEntry{}, false
	}
	s.adminSupportReplayProvMu.Lock()
	defer s.adminSupportReplayProvMu.Unlock()
	entry, ok := s.adminSupportReplayProvenance[sessionID]
	if !ok {
		return supportReplayRedactionEntry{}, false
	}
	if time.Since(entry.recordedAt) > adminSupportReplayProvenanceTTL {
		delete(s.adminSupportReplayProvenance, sessionID)
		return supportReplayRedactionEntry{}, false
	}
	return supportReplayRedactionEntry{
		scripts:        append([]*dsl.Script(nil), entry.scripts...),
		rules:          append([]engine.RedactionRule(nil), entry.rules...),
		secrets:        append([]string(nil), entry.secrets...),
		runtimeSecrets: cloneRuntimeSecretValues(entry.runtimeSecrets),
		recordedAt:     entry.recordedAt,
	}, true
}

func (s *runPinnedSecretState) isRetired() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.retired
}

func runMayHaveConsumedPinnedSecrets(canonical *ManagedTest) bool {
	if canonical == nil {
		return false
	}
	if canonical.StartedAt != nil || runAdoptionStatus(canonical.Status) {
		return true
	}
	switch canonical.Status {
	case "SHAKEOUT", "SHAKEOUT_REVIEW", "INITIALIZING", "STARTING":
		return true
	}
	if canonical.validatedScriptShakeoutPass != "" {
		return true
	}
	if canonical.StartAuthorization != nil && (canonical.StartAuthorization.ScriptShakeoutPass != nil || canonical.StartAuthorization.ScriptShakeout != nil) {
		return true
	}
	return false
}

func (tr *TestRunner) inspectSupportRedactionInputs(ctx context.Context, matched *ManagedTest) (supportRunRedactionInputs, bool) {
	if tr == nil || matched == nil || strings.TrimSpace(matched.ID) == "" {
		return supportRunRedactionInputs{}, false
	}
	tr.mu.RLock()
	resolvedID := matched.ID
	if mapped, ok := tr.refKeyIndex[resolvedID]; ok && mapped != "" {
		resolvedID = mapped
	}
	canonical := tr.tests[resolvedID]
	if canonical == nil {
		tr.mu.RUnlock()
		return supportRunRedactionInputs{}, false
	}
	if !sameStoredTestHistoryIdentity(canonical, matched) {
		tr.mu.RUnlock()
		return supportRunRedactionInputs{redactionWithheld: true}, true
	}
	var out supportRunRedactionInputs
	testID := canonical.ID
	rawCheckpoint := canonical.continuityCheckpoint
	out.startedAt = cloneTimePtr(canonical.StartedAt)
	out.requiresPinnedSecrets = runMayHaveConsumedPinnedSecrets(canonical)
	if canonical.RuntimeSettings != nil {
		out.rules = append(out.rules, canonical.RuntimeSettings.RedactionRules...)
	}
	for _, grp := range canonical.Groups {
		if len(grp.redactionRules) > 0 {
			out.rules = append(out.rules, grp.redactionRules...)
		} else if grp.RuntimeSettings != nil {
			out.rules = append(out.rules, grp.RuntimeSettings.RedactionRules...)
		}
	}
	if canonical.terminalGroupRuntimeTrimmed ||
		canonical.runtimeHydrationError != "" ||
		canonical.storedRuntimeSettingsError != "" ||
		(canonical.pinnedSecrets != nil && canonical.pinnedSecrets.isRetired()) {
		out.redactionWithheld = true
		tr.mu.RUnlock()
		return out, true
	}
	if len(canonical.Groups) == 0 {
		if strings.TrimSpace(canonical.ScriptID) != "" {
			out.groups = append(out.groups, supportRunGroupRedaction{
				scriptIDToLoad: strings.TrimSpace(canonical.ScriptID),
			})
		} else {
			out.redactionWithheld = true
		}
		tr.mu.RUnlock()
	} else {
		for idx, grp := range canonical.Groups {
			rtSecrets := cloneRuntimeSecretValues(grp.runtimeSecretValues)
			for _, val := range rtSecrets {
				if val != "" {
					out.secrets = append(out.secrets, val)
				}
			}
			var pinnedCopy map[string]string
			var hasPinned bool
			if canonical.pinnedSecrets != nil {
				if pinnedVals, ok := canonical.pinnedSecrets.get(idx); ok {
					hasPinned = true
					pinnedCopy = cloneRuntimeSecretValues(pinnedVals)
					for _, val := range pinnedCopy {
						if val != "" {
							out.secrets = append(out.secrets, val)
						}
					}
				}
			}
			if grp.script != nil {
				grpScripts := []*dsl.Script{grp.script}
				if grp.baseScript != nil && grp.baseScript != grp.script {
					grpScripts = append(grpScripts, grp.baseScript)
				}
				out.groups = append(out.groups, supportRunGroupRedaction{
					scripts:        grpScripts,
					runtimeSecrets: rtSecrets,
					pinnedSecrets:  pinnedCopy,
					hasPinned:      hasPinned,
				})
			} else if strings.TrimSpace(grp.ScriptID) != "" {
				out.groups = append(out.groups, supportRunGroupRedaction{
					scriptIDToLoad: strings.TrimSpace(grp.ScriptID),
					runtimeSecrets: rtSecrets,
					pinnedSecrets:  pinnedCopy,
					hasPinned:      hasPinned,
				})
			} else {
				out.redactionWithheld = true
			}
		}
		tr.mu.RUnlock()
	}

	if out.redactionWithheld {
		return out, true
	}

	anyMissingPinned := false
	for _, grp := range out.groups {
		if !grp.hasPinned {
			anyMissingPinned = true
			break
		}
	}
	if anyMissingPinned && strings.TrimSpace(rawCheckpoint) != "" {
		checkpoint, present, decodeErr := decodeRunContinuityCheckpoint(rawCheckpoint)
		if decodeErr != nil {
			var evacGuard runEvacuationCheckpoint
			if json.Unmarshal([]byte(rawCheckpoint), &evacGuard) == nil && evacGuard.Prior.Version == runContinuityCheckpointVersion {
				checkpoint, present, decodeErr = evacGuard.Prior, true, nil
			}
		}
		if decodeErr != nil {
			out.redactionWithheld = true
			return out, true
		}
		if present && (checkpoint.PinnedSecretCiphertext != "" || checkpoint.PinnedSecretKey != nil) {
			values, openErr := openRunPinnedSecrets(ctx, tr.continuityKeyWrapper, testID, checkpoint.PinnedSecretCiphertext, checkpoint.PinnedSecretKey)
			if openErr != nil {
				out.redactionWithheld = true
				return out, true
			}
			for idx := range out.groups {
				if !out.groups[idx].hasPinned {
					if pinnedVals, ok := values[idx]; ok {
						pinnedCopy := cloneRuntimeSecretValues(pinnedVals)
						out.groups[idx].pinnedSecrets = pinnedCopy
						out.groups[idx].hasPinned = true
						for _, val := range pinnedCopy {
							if val != "" {
								out.secrets = append(out.secrets, val)
							}
						}
					}
				}
			}
		}
	}
	return out, true
}

func (s *Server) allowAdminSupportRateLimit(ctx context.Context, key string, limit int, window time.Duration) (bool, error) {
	if s.cache != nil {
		allowed, _, err := s.cache.AllowRateLimit(ctx, key, limit, window)
		if err != nil {
			return false, err
		}
		return allowed, nil
	}
	now := time.Now().UTC()
	s.adminSupportRateMu.Lock()
	defer s.adminSupportRateMu.Unlock()
	if s.adminSupportRateWindows == nil {
		s.adminSupportRateWindows = make(map[string]adminSupportRateWindow, 16)
	}
	if len(s.adminSupportRateWindows) > 1024 {
		for k, w := range s.adminSupportRateWindows {
			if !now.Before(w.resetAt) {
				delete(s.adminSupportRateWindows, k)
			}
		}
	}
	w, ok := s.adminSupportRateWindows[key]
	if !ok || !now.Before(w.resetAt) {
		s.adminSupportRateWindows[key] = adminSupportRateWindow{count: 1, resetAt: now.Add(window)}
		return true, nil
	}
	if w.count >= limit {
		return false, nil
	}
	w.count++
	s.adminSupportRateWindows[key] = w
	return true, nil
}

func (s *Server) requestCanViewSupportProject(r *http.Request, projectID string) bool {
	if s == nil {
		return false
	}
	user, hasUser := AuthenticatedUserFromContext(r.Context())
	sa, hasSA := AuthenticatedServiceAccountFromContext(r.Context())
	if !hasUser && !hasSA {
		return !productionMode() && isAuthBypassMode(s.authSettingsForRequest().Mode)
	}
	if !hasUser || user == nil {
		return false
	}
	if !serviceAccountAllowsScopes(sa, []string{"read"}) {
		return false
	}
	req := viewerProjectAccess(nil)
	req.RequireUnrestrictedViewer = true
	if userHasGlobalGrantForRequirement(user, req) {
		return true
	}
	return userHasProjectOrParentRole(s.store, user, normalizeProjectID(projectID), req.ProjectRoles...)
}

func (s *Server) collectProjectSecretsAndRedaction(
	ctx context.Context,
	projectID string,
	applicationIDs []string,
	extraRules []engine.RedactionRule,
	extraSecrets []string,
) (*engine.RedactionConfig, engine.SecretResolver, map[string]engine.SecretResolver, []string, error) {
	var rules []engine.RedactionRule
	normProj := normalizeProjectID(projectID)
	if s.store != nil && strings.TrimSpace(projectID) != "" {
		proj, err := s.store.GetProject(normProj)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if proj != nil {
			rules = append(rules, proj.Settings.RedactionRules...)
		}
	}
	rules = append(rules, extraRules...)
	baseConfig, err := engine.NewRedactionConfig(rules)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	secretSet := make(map[string]struct{}, len(extraSecrets)+8)
	for _, val := range extraSecrets {
		if val != "" {
			secretSet[val] = struct{}{}
		}
	}

	collectFromStore := func(st secretstore.Store, scope string) error {
		if st == nil || strings.TrimSpace(scope) == "" {
			return nil
		}
		list, listErr := st.List(ctx, scope)
		if listErr != nil {
			return listErr
		}
		for _, meta := range list {
			val, _, getErr := st.Get(ctx, scope, meta.Name)
			if getErr != nil {
				if errors.Is(getErr, secretstore.ErrNotFound) {
					continue
				}
				return getErr
			}
			if val != "" {
				secretSet[val] = struct{}{}
			}
		}
		return nil
	}

	var defaultResolver engine.SecretResolver
	resolverByApp := make(map[string]engine.SecretResolver)

	if s.runner != nil && strings.TrimSpace(projectID) != "" {
		if err := collectFromStore(s.runner.projectSecretStore, normProj); err != nil {
			return nil, nil, nil, nil, err
		}
		defaultResolver = s.runner.secretResolverForProject(normProj)
		seenApps := make(map[string]struct{}, len(applicationIDs))
		for _, rawAppID := range applicationIDs {
			trimmedApp := strings.TrimSpace(rawAppID)
			if trimmedApp == "" {
				continue
			}
			if _, seen := seenApps[trimmedApp]; seen {
				continue
			}
			seenApps[trimmedApp] = struct{}{}
			binding := s.runner.secretBindingForScope(normProj, trimmedApp)
			if binding.Err != nil {
				return nil, nil, nil, nil, binding.Err
			}
			if binding.Refused || binding.ApplicationID == "" {
				continue
			}
			if err := collectFromStore(s.runner.applicationSecretStore, storage.ApplicationSecretScopeID(binding.ApplicationID)); err != nil {
				return nil, nil, nil, nil, err
			}
			appRes := s.runner.secretResolverForBinding(binding)
			resolverByApp[binding.ApplicationID] = appRes
		}
	}

	platformSecrets := make([]string, 0, len(secretSet))
	for val := range secretSet {
		platformSecrets = append(platformSecrets, val)
	}
	sort.Strings(platformSecrets)

	return baseConfig, defaultResolver, resolverByApp, platformSecrets, nil
}

func appendUniqueString(list []string, item string) []string {
	for _, existing := range list {
		if existing == item {
			return list
		}
	}
	return append(list, item)
}

func (s *Server) resolveReporterIdentity(r *http.Request, verifiedProjectID string) (reporterType string, bundleReporter SupportBundleReporter, actorLabel string) {
	user, hasUser := AuthenticatedUserFromContext(r.Context())
	sa, hasSA := AuthenticatedServiceAccountFromContext(r.Context())

	extractRoles := func(u *AuthenticatedUser) (globalRoles, domainRoles, repoRoles, projectRoles []string) {
		if u == nil {
			return nil, nil, nil, nil
		}
		for role := range u.GlobalRoles {
			globalRoles = append(globalRoles, role)
		}
		if verifiedProjectID != "" {
			normProj := normalizeProjectID(verifiedProjectID)
			if u.ProjectRoles != nil {
				for role := range u.ProjectRoles[normProj] {
					projectRoles = append(projectRoles, role)
				}
			}
			if (u.LocalScopeBoundViewer || u.EntraIdentity) && s != nil && s.store != nil && (len(u.DomainRoles) > 0 || len(u.RepositoryRoles) > 0) {
				if proj, err := s.store.GetProject(normProj); err == nil && proj != nil {
					if domID := normalizeDomainID(proj.DomainID); domID != "" && u.DomainRoles != nil {
						for role := range u.DomainRoles[domID] {
							domainRoles = append(domainRoles, role)
						}
					}
					if len(u.RepositoryRoles) > 0 {
						if repoID := repositoryIDForProject(s.store, proj); repoID != "" {
							for role := range u.RepositoryRoles[repoID] {
								repoRoles = append(repoRoles, role)
							}
						}
					}
				}
			}
		}
		sort.Strings(globalRoles)
		sort.Strings(domainRoles)
		sort.Strings(repoRoles)
		sort.Strings(projectRoles)
		return globalRoles, domainRoles, repoRoles, projectRoles
	}

	if hasSA && sa != nil {
		globalRoles, domainRoles, repoRoles, projectRoles := extractRoles(user)
		email := ""
		if s != nil && s.store != nil {
			if storedSA, err := s.store.GetServiceAccount(sa.ID); err == nil && storedSA != nil {
				email = strings.TrimSpace(storedSA.ContactEmail)
			}
		}
		subject := "service_account:" + sa.Name
		displayName := strings.TrimSpace(sa.Name)
		label := subject
		if displayName != "" {
			label = fmt.Sprintf("%s (%s)", displayName, subject)
		}
		return storage.AdminSupportReporterServiceAccount, SupportBundleReporter{
			PrincipalType:   storage.AdminSupportReporterServiceAccount,
			ID:              sa.ID,
			Subject:         subject,
			DisplayName:     displayName,
			Email:           email,
			GlobalRoles:     globalRoles,
			DomainRoles:     domainRoles,
			RepositoryRoles: repoRoles,
			ProjectRoles:    projectRoles,
		}, label
	}

	if hasUser && user != nil {
		globalRoles, domainRoles, repoRoles, projectRoles := extractRoles(user)
		subject := strings.TrimSpace(user.Subject)
		if subject == "" {
			subject = user.ID
		}
		displayName := strings.TrimSpace(user.DisplayName)
		label := subject
		if displayName != "" && displayName != subject {
			label = fmt.Sprintf("%s (%s)", displayName, subject)
		}
		return storage.AdminSupportReporterUser, SupportBundleReporter{
			PrincipalType:   storage.AdminSupportReporterUser,
			ID:              user.ID,
			Subject:         subject,
			DisplayName:     displayName,
			Email:           strings.TrimSpace(user.Email),
			GlobalRoles:     globalRoles,
			DomainRoles:     domainRoles,
			RepositoryRoles: repoRoles,
			ProjectRoles:    projectRoles,
		}, label
	}

	return storage.AdminSupportReporterDevMode, SupportBundleReporter{
		PrincipalType: storage.AdminSupportReporterDevMode,
		Subject:       "dev-bypass",
		DisplayName:   "Local Dev Operator",
		GlobalRoles:   []string{RoleSystemAdmin},
	}, "Local Dev Operator (dev-bypass)"
}

// OpenAPI-Responses: 200
func (s *Server) handleGetSupportStatus(w http.ResponseWriter, r *http.Request) {
	settings := normalizeAdminSupportSettings(s.systemSettingsDomainService().Get().AdminSupport)
	proj := s.projectAdminSupportCredentialStatus(r.Context(), settings)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, SupportStatusResponse{
		Enabled:            settings.Enabled,
		Configured:         proj.ReadyForDelivery,
		AllowAgentRequests: settings.AllowAgentRequests,
		ChannelLabel:       settings.ChannelLabel,
		Guidance:           settings.Guidance,
	})
}

// OpenAPI-Responses: 201, 400, 403, 409, 429, 503
func (s *Server) handleCreateSupportRequest(w http.ResponseWriter, r *http.Request) {
	store, ok := s.adminSupportStore()
	if !ok {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "support request storage is unavailable", nil)
		return
	}

	var payload CreateSupportRequestPayload
	if !decodeStrictJSONBody(w, r, &payload) {
		return
	}

	idempHeader, err := extractSingleIdempotencyHeaderKey(r.Header, "Idempotency-Key", r.Header.Get("Idempotency-Key"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	settings := normalizeAdminSupportSettings(s.systemSettingsDomainService().Get().AdminSupport)
	proj := s.projectAdminSupportCredentialStatus(r.Context(), settings)
	if !settings.Enabled || !proj.ReadyForDelivery {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "Administrator support channel is not enabled or not fully configured.", nil)
		return
	}

	category := strings.ToLower(strings.TrimSpace(payload.Category))
	if !storage.IsValidAdminSupportCategory(category) {
		writeError(w, http.StatusBadRequest, "category must be 'assistance' or 'bug'")
		return
	}
	severity := strings.ToLower(strings.TrimSpace(payload.Severity))
	if severity == "" {
		severity = storage.AdminSupportSeverityNormal
	}
	if !storage.IsValidAdminSupportSeverity(severity) {
		writeError(w, http.StatusBadRequest, "severity must be 'normal', 'high', or 'blocking'")
		return
	}

	_, hasSA := AuthenticatedServiceAccountFromContext(r.Context())
	source := strings.ToLower(strings.TrimSpace(payload.Source))
	if source == "" {
		if hasSA {
			source = storage.AdminSupportSourceAgentAPI
		} else {
			source = storage.AdminSupportSourceOperatorUI
		}
	}
	if !storage.IsValidAdminSupportSource(source) {
		writeError(w, http.StatusBadRequest, "source must be one of operator_ui, ai_companion, agent_api, mcp")
		return
	}
	if hasSA && source != storage.AdminSupportSourceMCP {
		source = storage.AdminSupportSourceAgentAPI
	}

	if hasSA || source == storage.AdminSupportSourceAgentAPI || source == storage.AdminSupportSourceMCP {
		if !settings.AllowAgentRequests {
			writeError(w, http.StatusForbidden, "Administrator support requests from AI and MCP agents are disabled; a system administrator can enable them under Settings -> Admin support channel.")
			return
		}
	}

	rawTitle := strings.TrimSpace(sanitizeSupportControlAndBidi(payload.Title, false))
	rawDesc := strings.TrimSpace(sanitizeSupportControlAndBidi(payload.Description, true))
	if rawTitle == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	if len(rawTitle) > maxSupportTitleBytes || len([]rune(rawTitle)) > maxSupportTitleRunes {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("title must not exceed %d characters", maxSupportTitleRunes))
		return
	}
	if rawDesc == "" {
		writeError(w, http.StatusBadRequest, "description is required")
		return
	}
	if len(rawDesc) > maxSupportDescriptionBytes || len([]rune(rawDesc)) > maxSupportDescriptionRunes {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("description must not exceed %d characters", maxSupportDescriptionRunes))
		return
	}
	if len(payload.ClientErrors) > maxSupportClientErrors {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("client_errors must contain at most %d items", maxSupportClientErrors))
		return
	}
	if len(payload.APIFailures) > maxSupportAPIFailures {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("api_failures must contain at most %d items", maxSupportAPIFailures))
		return
	}
	if len(payload.AICompanionTurns) > maxSupportAICompanionTurns {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("ai_companion_turns must contain at most %d items", maxSupportAICompanionTurns))
		return
	}

	reporterType, prelimReporter, _ := s.resolveReporterIdentity(r, "")
	principalKey := reporterType + ":" + prelimReporter.Subject

	now := time.Now().UTC()
	var idempKeyHash, idempRequestHash string
	if idempHeader != "" {
		var digestErr error
		idempKeyHash, idempRequestHash, digestErr = s.adminSupportIdempotencyDigests(r.Context(), principalKey, idempHeader, payload)
		if digestErr != nil {
			writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "support request idempotency is temporarily unavailable", digestErr)
			return
		}
		mismatch, releaseInFlight, waitErr := s.beginAdminSupportIdempotencyInFlight(r.Context(), idempKeyHash, idempRequestHash)
		if waitErr != nil {
			writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "support request canceled while awaiting duplicate submission", waitErr)
			return
		}
		if mismatch {
			writeError(w, http.StatusConflict, "Idempotency-Key was already used with a different support request payload")
			return
		}
		defer releaseInFlight()

		existing, lookupErr := store.GetAdminSupportRequestByIdempotencyKey(r.Context(), idempKeyHash)
		if lookupErr != nil && !errors.Is(lookupErr, storage.ErrAdminSupportRequestNotFound) {
			writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "failed to verify support request idempotency", lookupErr)
			return
		}
		if existing != nil {
			if existing.IdempotencyRequestHash != idempRequestHash {
				writeError(w, http.StatusConflict, "Idempotency-Key was already used with a different support request payload")
				return
			}
			replayed := s.replayStoredSupportRequest(r.Context(), store, settings, existing)
			w.Header().Set("Idempotent-Replayed", "true")
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusCreated, replayed)
			return
		}
	}

	allowedActor, err := s.allowAdminSupportRateLimit(r.Context(), "admin-support:actor:"+principalKey, adminSupportPrincipalRateLimit, adminSupportPrincipalRateWindow)
	if err != nil {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "support request rate limiter is temporarily unavailable", err)
		return
	}
	if !allowedActor {
		w.Header().Set("Retry-After", strconv.Itoa(int(adminSupportPrincipalRateWindow/time.Second)))
		writeError(w, http.StatusTooManyRequests, "support request rate limit exceeded; wait a few minutes before submitting another request")
		return
	}

	allowedGlobal, err := s.allowAdminSupportRateLimit(r.Context(), "admin-support:global", adminSupportGlobalRateLimit, adminSupportGlobalRateWindow)
	if err != nil {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "support request rate limiter is temporarily unavailable", err)
		return
	}
	if !allowedGlobal {
		w.Header().Set("Retry-After", strconv.Itoa(int(adminSupportGlobalRateWindow/time.Second)))
		writeError(w, http.StatusTooManyRequests, "deployment support request rate limit exceeded; try again shortly")
		return
	}

	attachDiagnostics := true
	if payload.AttachDiagnostics != nil {
		attachDiagnostics = *payload.AttachDiagnostics
	}

	bundle, verifiedProjectID, verifiedTestID, verifiedScriptID, finalRedactor, actorLabel, bundleErr := s.buildSupportDiagnosticBundle(r, payload, attachDiagnostics, now)
	if bundleErr != nil {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "forced credential redaction is temporarily unavailable", bundleErr)
		return
	}

	cleanTitle := scrubBundleString(finalRedactor, rawTitle, maxSupportTitleRunes, false)
	cleanDesc := scrubBundleString(finalRedactor, rawDesc, maxSupportDescriptionRunes, true)
	cleanContactNote := scrubBundleString(finalRedactor, payload.ContactNote, maxSupportContactNoteRunes, false)
	cleanPageRoute := scrubBundleURLOrRoute(finalRedactor, payload.PageRoute, maxSupportPageRouteRunes)
	bundle.Reporter.ContactNote = cleanContactNote
	bundle.VerifiedContext.PageRoute = cleanPageRoute

	bundleJSONBytes, truncationNotes, err := marshalBoundedSupportBundle(&bundle)
	if err != nil {
		writeAdminSupportPublicServerError(w, http.StatusInternalServerError, "failed to encode support diagnostic bundle", err)
		return
	}

	retentionCutoff := now.Add(-time.Duration(settings.RetentionDays) * 24 * time.Hour)
	_, _ = store.PruneAdminSupportRequests(r.Context(), retentionCutoff, maxRetainedAdminSupportRequests-1)

	reqID := newAdminSupportRequestID()
	record := &storage.AdminSupportRequest{
		ID:                     reqID,
		Category:               category,
		Severity:               severity,
		Source:                 source,
		Status:                 storage.AdminSupportStatusOpen,
		DeliveryStatus:         storage.AdminSupportDeliveryPending,
		DeliveryAttempts:       0,
		ReporterType:           bundle.Reporter.PrincipalType,
		ReporterID:             bundle.Reporter.ID,
		ReporterSubject:        bundle.Reporter.Subject,
		ReporterDisplayName:    bundle.Reporter.DisplayName,
		ReporterEmail:          bundle.Reporter.Email,
		ReporterContactNote:    cleanContactNote,
		ProjectID:              verifiedProjectID,
		TestID:                 verifiedTestID,
		ScriptID:               verifiedScriptID,
		PageRoute:              cleanPageRoute,
		Title:                  cleanTitle,
		Description:            cleanDesc,
		DiagnosticBundleJSON:   string(bundleJSONBytes),
		IdempotencyKeyHash:     idempKeyHash,
		IdempotencyRequestHash: idempRequestHash,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	persisted, created, err := store.CreateOrGetAdminSupportRequest(r.Context(), record)
	if errors.Is(err, storage.ErrAdminSupportIdempotencyConflict) {
		writeError(w, http.StatusConflict, "Idempotency-Key was already used with a different support request payload")
		return
	}
	if err != nil {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "failed to persist support request", err)
		return
	}
	if !created {
		replayed := s.replayStoredSupportRequest(r.Context(), store, settings, persisted)
		w.Header().Set("Idempotent-Replayed", "true")
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusCreated, replayed)
		return
	}
	record = persisted
	reqID = record.ID

	deliveryStatus := storage.AdminSupportDeliveryPending
	deliveryError := ""

	if release, acquired := s.tryAcquireAdminSupportDeliverySlot(); acquired {
		defer release()
		if claimed, claimErr := store.ClaimAdminSupportRequestDeliveryAttempt(r.Context(), reqID, 0, now, now); claimErr == nil && claimed {
			cardInput := buildCardInputFromSupportRecord(record, &bundle, settings.DashboardBaseURL, actorLabel)
			encodedCard, _, cardErr := buildAdminSupportTeamsPayload(cardInput)
			var sendErr error
			if cardErr != nil {
				sendErr = cardErr
			} else {
				sendErr = s.deliverAdminSupportTeamsPayload(r.Context(), settings, encodedCard, reqID+":1")
			}
			completeNow := time.Now().UTC()
			persistCtx, persistCancel := context.WithTimeout(context.WithoutCancel(r.Context()), adminSupportCompletionTimeout)
			if sendErr == nil {
				deliveryStatus = storage.AdminSupportDeliveryAccepted
				if compErr := store.CompleteAdminSupportRequestDeliveryAttempt(persistCtx, reqID, 1, deliveryStatus, "", completeNow); compErr != nil {
					slog.Warn("admin support: failed to record accepted delivery attempt", "request_id", reqID, "err", compErr)
				}
			} else {
				deliveryStatus = storage.AdminSupportDeliveryFailed
				deliveryError = formatAdminSupportDeliveryError(sendErr)
				if compErr := store.CompleteAdminSupportRequestDeliveryAttempt(persistCtx, reqID, 1, deliveryStatus, deliveryError, completeNow); compErr != nil {
					slog.Warn("admin support: failed to record failed delivery attempt", "request_id", reqID, "err", compErr)
				}
			}
			persistCancel()
		} else if reloaded, reloadErr := store.GetAdminSupportRequest(r.Context(), reqID); reloadErr == nil && reloaded != nil {
			deliveryStatus = reloaded.DeliveryStatus
			deliveryError = reloaded.DeliveryError
		}
	}

	s.recordAuditEvent(r, "support.request.create", "success", "admin_support_request", reqID, verifiedProjectID, map[string]any{
		"category":        category,
		"severity":        severity,
		"source":          source,
		"delivery_status": deliveryStatus,
	})

	resp := CreateSupportRequestResponse{
		ID:              reqID,
		Status:          record.Status,
		DeliveryStatus:  deliveryStatus,
		DeliveryError:   deliveryError,
		ChannelLabel:    settings.ChannelLabel,
		CreatedAt:       record.CreatedAt,
		TruncationNotes: truncationNotes,
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, resp)
}

func buildCardInputFromSupportRecord(record *storage.AdminSupportRequest, bundle *SupportDiagnosticBundle, dashboardBaseURL, fallbackReporterLabel string) adminSupportCardInput {
	reporterLabel := fallbackReporterLabel
	if reporterLabel == "" {
		if record.ReporterDisplayName != "" && record.ReporterDisplayName != record.ReporterSubject {
			reporterLabel = fmt.Sprintf("%s (%s)", record.ReporterDisplayName, record.ReporterSubject)
		} else {
			reporterLabel = record.ReporterSubject
		}
	}
	in := adminSupportCardInput{
		RequestID:         record.ID,
		Category:          record.Category,
		Severity:          record.Severity,
		Source:            record.Source,
		Title:             record.Title,
		Description:       record.Description,
		ReporterLabel:     reporterLabel,
		ReporterEmail:     record.ReporterEmail,
		ContactNote:       record.ReporterContactNote,
		VerifiedProjectID: record.ProjectID,
		VerifiedTestID:    record.TestID,
		VerifiedScriptID:  record.ScriptID,
		VerifiedPageRoute: record.PageRoute,
		DashboardBaseURL:  dashboardBaseURL,
		CreatedAt:         record.CreatedAt,
	}
	if bundle != nil {
		in.Surface = bundle.AppBuild.Surface
		in.VerifiedProjectName = bundle.VerifiedContext.ProjectName
		in.ClientErrorCount = len(bundle.ClientReported.ClientErrors)
		in.APIFailureCount = len(bundle.ClientReported.APIFailures)
		if bundle.RunDiagnostics != nil {
			in.RunErrorCount = len(bundle.RunDiagnostics.RecentErrors)
		}
		in.HasReplayDiagnostics = bundle.ReplayDiagnostics != nil
		in.HasDesktopDiagnostics = len(bundle.ClientReported.DesktopDiagnostics) > 0
		in.AICompanionTurnCount = len(bundle.ClientReported.AICompanionTurns)
	}
	return in
}

func (s *Server) buildSupportDiagnosticBundle(
	r *http.Request,
	payload CreateSupportRequestPayload,
	attachDiagnostics bool,
	now time.Time,
) (SupportDiagnosticBundle, string, string, string, *engine.RedactionConfig, string, error) {
	ctx := r.Context()
	rawUnverified := make(map[string]string)
	var truncationNotes []string

	var verifiedProjectID, verifiedProjectName, verifiedTestID, verifiedScriptID, verifiedReplaySessionID string
	var matchedTest *ManagedTest
	var matchedTestStoredFallback bool
	var matchedScript *dsl.Script
	var matchedDebugSession *ScriptDebugSession
	var matchedBrowserReplay *BrowserReplaySessionResponse

	markUnavailable := func(field, rawValue string) {
		rawUnverified[field] = rawValue
		truncationNotes = appendUniqueString(truncationNotes, "server_resource_context_unavailable")
	}

	loadSupportProject := func(normProj string) (*storage.Project, error) {
		if s.store == nil || strings.TrimSpace(normProj) == "" {
			return nil, nil
		}
		proj, err := s.store.GetProject(normProj)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return proj, nil
	}

	// 1. Verify project_id if supplied.
	if rawProj := strings.TrimSpace(payload.ProjectID); rawProj != "" {
		normProj := normalizeProjectID(rawProj)
		proj, err := loadSupportProject(normProj)
		if err != nil {
			return SupportDiagnosticBundle{}, "", "", "", nil, "", err
		}
		if proj == nil || !s.requestCanViewSupportProject(r, normProj) {
			markUnavailable("project_id", rawProj)
		} else {
			verifiedProjectID = proj.ID
			verifiedProjectName = proj.Name
		}
	}

	// 2. Verify test_id if supplied.
	if rawTest := strings.TrimSpace(payload.TestID); rawTest != "" {
		var testCandidate *ManagedTest
		fromStoreFallback := false
		if s.runner != nil {
			if live, ok := s.runner.GetTest(rawTest); ok && live != nil {
				testCandidate = live
			}
		}
		var testProjID string
		if testCandidate != nil {
			testProjID = normalizeProjectID(testCandidate.ProjectID)
		} else if s.store != nil {
			storedTest, err := s.store.GetTest(rawTest)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return SupportDiagnosticBundle{}, "", "", "", nil, "", err
			}
			if storedTest != nil {
				testProjID = normalizeProjectID(storedTest.ProjectID)
				fromStoreFallback = true
				testCandidate = &ManagedTest{
					ID:            storedTest.ID,
					Name:          storedTest.Name,
					Status:        storedTest.Status,
					ProjectID:     storedTest.ProjectID,
					ApplicationID: storedTest.ApplicationID,
					ReleaseID:     storedTest.ReleaseID,
					Error:         storedTest.Error,
				}
			}
		}
		if testCandidate == nil || testProjID == "" || !s.requestCanViewSupportProject(r, testProjID) || (verifiedProjectID != "" && normalizeProjectID(verifiedProjectID) != testProjID) {
			markUnavailable("test_id", rawTest)
		} else if verifiedProjectID == "" {
			proj, projErr := loadSupportProject(testProjID)
			if projErr != nil {
				return SupportDiagnosticBundle{}, "", "", "", nil, "", projErr
			}
			if proj == nil {
				markUnavailable("test_id", rawTest)
			} else {
				verifiedProjectID = proj.ID
				verifiedProjectName = proj.Name
				verifiedTestID = testCandidate.ID
				matchedTest = testCandidate
				matchedTestStoredFallback = fromStoreFallback
			}
		} else {
			verifiedTestID = testCandidate.ID
			matchedTest = testCandidate
			matchedTestStoredFallback = fromStoreFallback
		}
	}

	// 3. Verify script_id if supplied.
	if rawScript := strings.TrimSpace(payload.ScriptID); rawScript != "" {
		var scriptCandidate *dsl.Script
		if s.store != nil {
			loaded, err := s.store.GetScript(rawScript)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return SupportDiagnosticBundle{}, "", "", "", nil, "", err
			}
			if loaded != nil {
				scriptCandidate = loaded
			}
		}
		var scriptProjID string
		if scriptCandidate != nil {
			scriptProjID = normalizeProjectID(scriptCandidate.ProjectID)
		}
		if scriptCandidate == nil || scriptProjID == "" || !s.requestCanViewSupportProject(r, scriptProjID) || (verifiedProjectID != "" && normalizeProjectID(verifiedProjectID) != scriptProjID) {
			markUnavailable("script_id", rawScript)
		} else if verifiedProjectID == "" {
			proj, projErr := loadSupportProject(scriptProjID)
			if projErr != nil {
				return SupportDiagnosticBundle{}, "", "", "", nil, "", projErr
			}
			if proj == nil {
				markUnavailable("script_id", rawScript)
			} else {
				verifiedProjectID = proj.ID
				verifiedProjectName = proj.Name
				verifiedScriptID = scriptCandidate.ID
				matchedScript = scriptCandidate
			}
		} else {
			verifiedScriptID = scriptCandidate.ID
			matchedScript = scriptCandidate
		}
	}

	// 4. Verify replay_session_id if supplied.
	if rawSession := strings.TrimSpace(payload.ReplaySessionID); rawSession != "" {
		matched := false
		if s.scriptDebug != nil {
			if sess, ok := s.scriptDebug.Get(rawSession); ok && sess != nil {
				sessProj := normalizeProjectID(sess.ProjectID)
				if sessProj != "" && s.requestCanViewSupportProject(r, sessProj) && (verifiedProjectID == "" || normalizeProjectID(verifiedProjectID) == sessProj) {
					if verifiedProjectID == "" {
						proj, projErr := loadSupportProject(sessProj)
						if projErr != nil {
							return SupportDiagnosticBundle{}, "", "", "", nil, "", projErr
						}
						if proj != nil {
							verifiedProjectID = proj.ID
							verifiedProjectName = proj.Name
							matched = true
							verifiedReplaySessionID = sess.ID
							matchedDebugSession = sess
						}
					} else {
						matched = true
						verifiedReplaySessionID = sess.ID
						matchedDebugSession = sess
					}
				}
			}
		}
		if !matched && s.browserReplay != nil {
			if bSess, ok := s.browserReplay.Get(rawSession); ok && bSess != nil {
				sessProj := normalizeProjectID(bSess.ProjectID)
				if sessProj != "" && s.requestCanViewSupportProject(r, sessProj) && (verifiedProjectID == "" || normalizeProjectID(verifiedProjectID) == sessProj) {
					if verifiedProjectID == "" {
						proj, projErr := loadSupportProject(sessProj)
						if projErr != nil {
							return SupportDiagnosticBundle{}, "", "", "", nil, "", projErr
						}
						if proj != nil {
							verifiedProjectID = proj.ID
							verifiedProjectName = proj.Name
							matched = true
							verifiedReplaySessionID = bSess.ID
							matchedBrowserReplay = &BrowserReplaySessionResponse{Session: bSess}
						}
					} else {
						matched = true
						verifiedReplaySessionID = bSess.ID
						matchedBrowserReplay = &BrowserReplaySessionResponse{Session: bSess}
					}
				}
			}
		}
		if !matched {
			markUnavailable("replay_session_id", rawSession)
		}
	}

	_, reporter, actorLabel := s.resolveReporterIdentity(r, verifiedProjectID)

	build := buildinfo.Get()
	surface := strings.TrimSpace(payload.Surface)
	if surface == "" {
		surface = "web"
	}

	bundle := SupportDiagnosticBundle{
		SchemaVersion: supportBundleSchemaVersion,
		GeneratedAt:   now.Format(time.RFC3339),
		AppBuild: SupportBundleAppBuild{
			Version:   build.DisplayVersion,
			Commit:    build.Commit,
			Surface:   scrubBundleString(nil, surface, maxSupportSurfaceRunes, false),
			UserAgent: scrubBundleString(nil, r.UserAgent(), 256, false),
		},
		Reporter: reporter,
		VerifiedContext: SupportBundleVerifiedContext{
			ProjectID:       verifiedProjectID,
			ProjectName:     verifiedProjectName,
			TestID:          verifiedTestID,
			ScriptID:        verifiedScriptID,
			ReplaySessionID: verifiedReplaySessionID,
		},
		ClientReported: SupportBundleClientReported{
			TrustNotice:      "Submitted by the client browser or agent; not independently verified by the controller.",
			ClientErrors:     []SupportClientErrorItem{},
			APIFailures:      []SupportAPIFailureItem{},
			AICompanionTurns: []SupportAICompanionTurn{},
		},
		TruncationNotes: truncationNotes,
	}

	applyScrubbedUnverified := func(redactor *engine.RedactionConfig) {
		if len(rawUnverified) == 0 {
			return
		}
		scrubbedMap := make(map[string]string, len(rawUnverified))
		for k, rawVal := range rawUnverified {
			scrubbedMap[k] = scrubBundleString(redactor, rawVal, 128, false)
		}
		bundle.ClientReported.UnverifiedContext = scrubbedMap
	}

	// Always build a baseline project/application redactor whenever a project is verified,
	// so caller-supplied Title/Description/ContactNote/PageRoute and client_reported fields
	// still enforce project RedactionRules and project/application secrets even if
	// attachDiagnostics is false or run/replay redaction fails closed.
	var forcedRedactor *engine.RedactionConfig
	var baselineAppIDs []string
	if matchedTest != nil {
		if runAppID := runSecretApplicationID(matchedTest); runAppID != "" {
			baselineAppIDs = append(baselineAppIDs, runAppID)
		}
	}
	if matchedScript != nil && s.runner != nil {
		scriptBinding := s.runner.secretBindingForScript(matchedScript)
		if scriptBinding.Err != nil {
			return bundle, "", "", "", nil, "", scriptBinding.Err
		}
		if !scriptBinding.Refused && scriptBinding.ApplicationID != "" {
			baselineAppIDs = append(baselineAppIDs, scriptBinding.ApplicationID)
		}
	}
	var provBaselineRules []engine.RedactionRule
	var provBaselineSecrets []string
	if s.runner != nil {
		var provScripts []*dsl.Script
		if matchedDebugSession != nil {
			if prov, ok := s.lookupReplaySupportRedaction(matchedDebugSession.ID); ok {
				provScripts = append(provScripts, prov.scripts...)
				provBaselineRules = append(provBaselineRules, prov.rules...)
				provBaselineSecrets = append(provBaselineSecrets, prov.secrets...)
			}
		}
		if matchedBrowserReplay != nil && matchedBrowserReplay.Session != nil {
			if prov, ok := s.lookupReplaySupportRedaction(matchedBrowserReplay.Session.ID); ok {
				provScripts = append(provScripts, prov.scripts...)
				provBaselineRules = append(provBaselineRules, prov.rules...)
				provBaselineSecrets = append(provBaselineSecrets, prov.secrets...)
			}
		}
		for _, sc := range provScripts {
			if sc == nil {
				continue
			}
			b := s.runner.secretBindingForScript(sc)
			if b.Err != nil {
				return bundle, "", "", "", nil, "", b.Err
			}
			if !b.Refused && b.ApplicationID != "" {
				baselineAppIDs = append(baselineAppIDs, b.ApplicationID)
			}
		}
	}
	if s.runner != nil && s.store != nil {
		var replayScriptIDs []string
		if matchedDebugSession != nil && strings.TrimSpace(matchedDebugSession.ScriptID) != "" {
			replayScriptIDs = append(replayScriptIDs, strings.TrimSpace(matchedDebugSession.ScriptID))
		}
		if matchedBrowserReplay != nil && matchedBrowserReplay.Session != nil && strings.TrimSpace(matchedBrowserReplay.Session.ScriptID) != "" {
			replayScriptIDs = append(replayScriptIDs, strings.TrimSpace(matchedBrowserReplay.Session.ScriptID))
		}
		for _, rsID := range replayScriptIDs {
			loaded, err := s.store.GetScript(rsID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return bundle, "", "", "", nil, "", err
			}
			if loaded != nil {
				b := s.runner.secretBindingForScript(loaded)
				if b.Err != nil {
					return bundle, "", "", "", nil, "", b.Err
				}
				if !b.Refused && b.ApplicationID != "" {
					baselineAppIDs = append(baselineAppIDs, b.ApplicationID)
				}
			}
		}
	}
	// Extend forced redaction config with run/script/replay runtime provenance.
	// Withhold run_diagnostics and replay_diagnostics independently so a terminal-trimmed
	// run never prevents redacting caller/client text or attaching valid replay diagnostics.
	runRedactionWithheld := false
	replayRedactionWithheld := false

	if verifiedProjectID != "" || matchedTest != nil || matchedScript != nil || matchedDebugSession != nil || matchedBrowserReplay != nil {
		type scopedScriptSource string
		const (
			scopedScriptSourceExplicit scopedScriptSource = "explicit_script"
			scopedScriptSourceRun      scopedScriptSource = "run"
			scopedScriptSourceReplay   scopedScriptSource = "replay"
		)
		type scopedScript struct {
			script         *dsl.Script
			source         scopedScriptSource
			appID          string
			refusedBinding bool
			runtimeSecrets map[string]string
			pinnedSecrets  map[string]string
			hasPinned      bool
		}
		var scopedScripts []scopedScript
		extraRules := append([]engine.RedactionRule(nil), provBaselineRules...)
		extraSecrets := append([]string(nil), provBaselineSecrets...)
		allAppIDs := append([]string(nil), baselineAppIDs...)

		if matchedScript != nil {
			appID := ""
			refused := false
			if s.runner != nil {
				b := s.runner.secretBindingForScript(matchedScript)
				if b.Err != nil {
					return bundle, "", "", "", nil, "", b.Err
				}
				refused = b.Refused
				if !b.Refused && b.ApplicationID != "" {
					appID = b.ApplicationID
					allAppIDs = append(allAppIDs, appID)
				}
			}
			scopedScripts = append(scopedScripts, scopedScript{
				script:         matchedScript,
				source:         scopedScriptSourceExplicit,
				appID:          appID,
				refusedBinding: refused,
			})
		}

		if matchedTest != nil {
			runAppID := runSecretApplicationID(matchedTest)
			var runBinding scriptSecretBinding
			if s.runner != nil && runAppID != "" {
				runBinding = s.runner.secretBindingForScope(verifiedProjectID, runAppID)
				if runBinding.Err != nil {
					runRedactionWithheld = true
				} else if !runBinding.Refused && runBinding.ApplicationID != "" {
					allAppIDs = append(allAppIDs, runBinding.ApplicationID)
				}
			}
			if matchedTestStoredFallback || s.runner == nil {
				// Durable TestRecord fallback no longer carries pinned secrets or runtime override secrets.
				runRedactionWithheld = true
			} else {
				runInputs, found := s.runner.inspectSupportRedactionInputs(ctx, matchedTest)
				if found {
					extraRules = append(extraRules, runInputs.rules...)
					extraSecrets = append(extraSecrets, runInputs.secrets...)
				}
				if !found || runInputs.redactionWithheld {
					runRedactionWithheld = true
				} else {
					for _, grp := range runInputs.groups {
						if runBinding.Refused && !grp.hasPinned {
							runRedactionWithheld = true
						}
						var grpScripts []*dsl.Script
						if len(grp.scripts) > 0 {
							for _, sc := range grp.scripts {
								if sc == nil {
									runRedactionWithheld = true
									continue
								}
								grpScripts = append(grpScripts, sc)
							}
						} else if grp.scriptIDToLoad != "" {
							if s.store == nil {
								runRedactionWithheld = true
								continue
							}
							loaded, err := s.store.GetScript(grp.scriptIDToLoad)
							if err != nil || loaded == nil {
								runRedactionWithheld = true
								continue
							}
							if runInputs.startedAt != nil && !loaded.UpdatedAt.IsZero() && loaded.UpdatedAt.After(*runInputs.startedAt) {
								runRedactionWithheld = true
							}
							grpScripts = append(grpScripts, loaded)
						} else {
							runRedactionWithheld = true
						}
						if runInputs.requiresPinnedSecrets && !grp.hasPinned {
							for _, sc := range grpScripts {
								refs, refErr := engine.ReferencedSecretResolutionKeys(sc)
								if refErr != nil {
									runRedactionWithheld = true
									break
								}
								missingPin := false
								for _, ref := range refs {
									if _, inRuntime := grp.runtimeSecrets[ref]; !inRuntime {
										missingPin = true
										break
									}
								}
								if missingPin {
									runRedactionWithheld = true
									break
								}
							}
						}
						for _, sc := range grpScripts {
							scopedScripts = append(scopedScripts, scopedScript{
								script:         sc,
								source:         scopedScriptSourceRun,
								appID:          runBinding.ApplicationID,
								refusedBinding: runBinding.Refused,
								runtimeSecrets: grp.runtimeSecrets,
								pinnedSecrets:  grp.pinnedSecrets,
								hasPinned:      grp.hasPinned,
							})
						}
					}
				}
			}
		}

		addReplayScopedScript := func(sc *dsl.Script, rtSecrets map[string]string, required bool) error {
			if sc == nil {
				if required {
					replayRedactionWithheld = true
				}
				return nil
			}
			appID := ""
			refused := false
			if s.runner != nil {
				b := s.runner.secretBindingForScript(sc)
				if b.Err != nil {
					return b.Err
				}
				if b.Refused {
					refused = true
					replayRedactionWithheld = true
				} else if b.ApplicationID != "" {
					appID = b.ApplicationID
					allAppIDs = append(allAppIDs, appID)
				}
			}
			scopedScripts = append(scopedScripts, scopedScript{
				script:         sc,
				source:         scopedScriptSourceReplay,
				appID:          appID,
				refusedBinding: refused,
				runtimeSecrets: rtSecrets,
			})
			return nil
		}

		if matchedDebugSession != nil {
			if matchedDebugSession.RuntimeEvidenceUnavailable || (matchedDebugSession.FinalReport != nil && matchedDebugSession.FinalReport.RuntimeEvidenceUnavailable) {
				replayRedactionWithheld = true
			}
			prov, ok := s.lookupReplaySupportRedaction(matchedDebugSession.ID)
			if !ok || len(prov.scripts) == 0 {
				// Never trust store.GetScript alone without session provenance (unsaved edits/variables/overrides).
				replayRedactionWithheld = true
			}
			var rtSecrets map[string]string
			if ok {
				rtSecrets = prov.runtimeSecrets
				for _, sc := range prov.scripts {
					if err := addReplayScopedScript(sc, prov.runtimeSecrets, true); err != nil {
						return bundle, "", "", "", nil, "", err
					}
				}
			}
			if strings.TrimSpace(matchedDebugSession.ScriptID) != "" && s.store != nil {
				loaded, err := s.store.GetScript(matchedDebugSession.ScriptID)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					replayRedactionWithheld = true
				} else if err == nil && loaded == nil {
					replayRedactionWithheld = true
				} else if loaded != nil {
					if bindErr := addReplayScopedScript(loaded, rtSecrets, false); bindErr != nil {
						return bundle, "", "", "", nil, "", bindErr
					}
				}
			}
		}
		if matchedBrowserReplay != nil && matchedBrowserReplay.Session != nil {
			bSess := matchedBrowserReplay.Session
			if bSess.FinalReport != nil && bSess.FinalReport.RuntimeEvidenceUnavailable {
				replayRedactionWithheld = true
			}
			prov, ok := s.lookupReplaySupportRedaction(bSess.ID)
			if !ok || len(prov.scripts) == 0 {
				// Never trust store.GetScript alone without session provenance (unsaved edits/variables/overrides).
				replayRedactionWithheld = true
			}
			var rtSecrets map[string]string
			if ok {
				rtSecrets = prov.runtimeSecrets
				for _, sc := range prov.scripts {
					if err := addReplayScopedScript(sc, prov.runtimeSecrets, true); err != nil {
						return bundle, "", "", "", nil, "", err
					}
				}
			}
			if strings.TrimSpace(bSess.ScriptID) != "" && s.store != nil {
				loaded, err := s.store.GetScript(bSess.ScriptID)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					replayRedactionWithheld = true
				} else if err == nil && loaded == nil {
					replayRedactionWithheld = true
				} else if loaded != nil {
					if bindErr := addReplayScopedScript(loaded, rtSecrets, false); bindErr != nil {
						return bundle, "", "", "", nil, "", bindErr
					}
				}
			}
		}

		baseCfg, defaultResolver, resolverByApp, platformSecrets, secErr := s.collectProjectSecretsAndRedaction(ctx, verifiedProjectID, allAppIDs, extraRules, extraSecrets)
		if secErr != nil {
			return bundle, "", "", "", nil, "", secErr
		}
		built, buildErr := engine.BuildForcedSupportBundleRedaction(baseCfg, nil, defaultResolver, platformSecrets)
		if buildErr != nil {
			return bundle, "", "", "", nil, "", buildErr
		}
		emptySecretResolver := engine.SecretResolverFunc(func(string) (string, bool) { return "", false })
		for _, item := range scopedScripts {
			var liveStoreRes engine.SecretResolver
			if item.refusedBinding {
				liveStoreRes = emptySecretResolver
			} else if s.runner != nil && item.appID != "" {
				specific, ok := resolverByApp[item.appID]
				if !ok {
					switch item.source {
					case scopedScriptSourceExplicit:
						return bundle, "", "", "", nil, "", fmt.Errorf("missing application secret resolver for %s", item.appID)
					case scopedScriptSourceRun:
						if !item.hasPinned {
							runRedactionWithheld = true
						}
						liveStoreRes = emptySecretResolver
					case scopedScriptSourceReplay:
						replayRedactionWithheld = true
						liveStoreRes = emptySecretResolver
					}
				} else {
					liveStoreRes = specific
				}
			} else {
				liveStoreRes = defaultResolver
			}

			baseRes := liveStoreRes
			if item.hasPinned {
				pinnedMap := item.pinnedSecrets
				baseRes = engine.SecretResolverFunc(func(name string) (string, bool) {
					val, ok := pinnedMap[strings.TrimSpace(name)]
					if !ok {
						val, ok = pinnedMap[name]
					}
					return val, ok
				})
			}
			scriptRes := overlayRuntimeSecretResolver(item.runtimeSecrets, baseRes)
			nextCfg, scErr := engine.BuildForcedSupportBundleRedaction(built, []*dsl.Script{item.script}, scriptRes, nil)
			if scErr != nil {
				switch item.source {
				case scopedScriptSourceExplicit:
					return bundle, "", "", "", nil, "", scErr
				case scopedScriptSourceRun:
					runRedactionWithheld = true
					continue
				case scopedScriptSourceReplay:
					replayRedactionWithheld = true
					continue
				}
			}
			built = nextCfg
			if item.hasPinned && liveStoreRes != nil && !item.refusedBinding {
				nextLive, liveErr := engine.BuildForcedSupportBundleRedaction(built, []*dsl.Script{item.script}, overlayRuntimeSecretResolver(item.runtimeSecrets, liveStoreRes), nil)
				if liveErr != nil {
					return bundle, "", "", "", nil, "", liveErr
				}
				built = nextLive
			}
		}
		forcedRedactor = built
	}

	if !attachDiagnostics {
		applyScrubbedUnverified(forcedRedactor)
		bundle.TruncationNotes = appendUniqueString(bundle.TruncationNotes, "diagnostics_omitted_by_reporter")
		return bundle, verifiedProjectID, verifiedTestID, verifiedScriptID, forcedRedactor, actorLabel, nil
	}

	if (matchedTest != nil && runRedactionWithheld) || ((matchedDebugSession != nil || matchedBrowserReplay != nil) && replayRedactionWithheld) {
		bundle.TruncationNotes = appendUniqueString(bundle.TruncationNotes, "server_diagnostics_withheld: forced credential redaction unavailable")
	}

	if matchedTest != nil && !runRedactionWithheld {
		runDiag := &SupportBundleRunDiagnostics{
			TestID:        matchedTest.ID,
			Name:          scrubBundleString(forcedRedactor, matchedTest.Name, 160, false),
			Status:        scrubBundleString(forcedRedactor, matchedTest.Status, 48, false),
			FailureReason: scrubBundleString(forcedRedactor, matchedTest.Error, 500, false),
		}
		if matchedTest.TelemetryHealth != nil {
			runDiag.TelemetryStatus = scrubBundleString(forcedRedactor, matchedTest.TelemetryHealth.Status, 48, false)
			for _, cond := range matchedTest.TelemetryHealth.Conditions {
				if cleaned := scrubBundleString(forcedRedactor, cond, 120, false); cleaned != "" {
					runDiag.TelemetryConditions = append(runDiag.TelemetryConditions, cleaned)
				}
			}
		}
		if matchedTest.LiveMetrics != nil && len(matchedTest.LiveMetrics.ErrorPatterns) > 0 {
			limit := len(matchedTest.LiveMetrics.ErrorPatterns)
			if limit > maxSupportRecentRunErrors {
				limit = maxSupportRecentRunErrors
			}
			for _, pat := range matchedTest.LiveMetrics.ErrorPatterns[:limit] {
				actionName := ""
				if len(pat.Actions) > 0 {
					actionName = scrubBundleString(forcedRedactor, pat.Actions[0], 120, false)
				}
				groupName := ""
				if len(pat.AffectedGroups) > 0 {
					groupName = scrubBundleString(forcedRedactor, pat.AffectedGroups[0], 120, false)
				}
				runDiag.RecentErrors = append(runDiag.RecentErrors, SupportBundleRunErrorItem{
					Action:     actionName,
					Group:      groupName,
					StatusCode: pat.StatusCode,
					Error:      scrubBundleString(forcedRedactor, pat.Sample, 300, false),
					Count:      pat.Count,
				})
			}
		}
		bundle.RunDiagnostics = runDiag
	}

	if !replayRedactionWithheld {
		if matchedDebugSession != nil {
			diag := &SupportBundleReplayDiag{
				SessionID: matchedDebugSession.ID,
				Kind:      "script_debug",
				ScriptID:  matchedDebugSession.ScriptID,
				Protocol:  scrubBundleString(forcedRedactor, matchedDebugSession.Protocol, 48, false),
				Status:    scrubBundleString(forcedRedactor, matchedDebugSession.Status, 48, false),
			}
			// A driver's words can name the device: a device script's session
			// gives APEX's own reasons, as a run's error list does.
			device := strings.EqualFold(strings.TrimSpace(matchedDebugSession.Protocol), "appium")
			sessionError := matchedDebugSession.Error
			if device {
				sessionError = plainDeviceDebugError(sessionError)
			}
			diag.Error = scrubBundleString(forcedRedactor, sessionError, 400, false)
			debugEvents := matchedDebugSession.Events
			if len(debugEvents) == 0 && matchedDebugSession.FinalReport != nil {
				debugEvents = matchedDebugSession.FinalReport.Events
			}
			for _, ev := range debugEvents {
				if ev.Success && strings.TrimSpace(ev.ErrorMessage) == "" {
					continue
				}
				errMsg := strings.TrimSpace(ev.ErrorMessage)
				if device {
					errMsg = plainDeviceDebugStepError(errMsg)
				}
				if errMsg == "" {
					errMsg = fmt.Sprintf("HTTP %d", ev.StatusCode)
				}
				summary := fmt.Sprintf("%s: %s", ev.ActionName, errMsg)
				diag.FailedEvents = append(diag.FailedEvents, scrubBundleString(forcedRedactor, summary, 300, false))
				if len(diag.FailedEvents) >= maxSupportReplayFailedEvents {
					break
				}
			}
			bundle.ReplayDiagnostics = diag
		} else if matchedBrowserReplay != nil && matchedBrowserReplay.Session != nil {
			bSess := matchedBrowserReplay.Session
			diag := &SupportBundleReplayDiag{
				SessionID: bSess.ID,
				Kind:      "browser_replay",
				ScriptID:  bSess.ScriptID,
				Protocol:  scrubBundleString(forcedRedactor, bSess.Protocol, 48, false),
				Status:    scrubBundleString(forcedRedactor, bSess.Status, 48, false),
				Error:     scrubBundleString(forcedRedactor, bSess.Error, 400, false),
			}
			browserEvents := bSess.Events
			if len(browserEvents) == 0 && bSess.FinalReport != nil {
				browserEvents = bSess.FinalReport.Events
			}
			for _, ev := range browserEvents {
				if ev.Success && strings.TrimSpace(ev.ErrorMessage) == "" {
					continue
				}
				errMsg := strings.TrimSpace(ev.ErrorMessage)
				if errMsg == "" {
					errMsg = fmt.Sprintf("HTTP %d", ev.StatusCode)
				}
				summary := fmt.Sprintf("%s: %s", ev.ActionName, errMsg)
				diag.FailedEvents = append(diag.FailedEvents, scrubBundleString(forcedRedactor, summary, 300, false))
				if len(diag.FailedEvents) >= maxSupportReplayFailedEvents {
					break
				}
			}
			bundle.ReplayDiagnostics = diag
		}
	}

	// Scrub client-reported arrays unconditionally as well.
	for _, ce := range payload.ClientErrors {
		bundle.ClientReported.ClientErrors = append(bundle.ClientReported.ClientErrors, SupportClientErrorItem{
			Kind:           scrubBundleString(forcedRedactor, ce.Kind, 32, false),
			Message:        scrubBundleString(forcedRedactor, ce.Message, maxSupportClientMsgRunes, false),
			Stack:          scrubBundleString(forcedRedactor, ce.Stack, maxSupportClientStackRunes, true),
			ComponentStack: scrubBundleString(forcedRedactor, ce.ComponentStack, maxSupportCompStackRunes, true),
			Path:           scrubBundleURLOrRoute(forcedRedactor, ce.Path, maxSupportPageRouteRunes),
			Timestamp:      scrubBundleString(nil, ce.Timestamp, 48, false),
		})
	}
	for _, af := range payload.APIFailures {
		bundle.ClientReported.APIFailures = append(bundle.ClientReported.APIFailures, SupportAPIFailureItem{
			Method:    scrubBundleString(nil, af.Method, maxSupportAPIMethodRunes, false),
			Path:      scrubBundleURLOrRoute(forcedRedactor, af.Path, maxSupportAPIPathRunes),
			Status:    af.Status,
			RequestID: scrubBundleString(nil, af.RequestID, maxSupportAPIReqIDRunes, false),
			Message:   scrubBundleString(forcedRedactor, af.Message, maxSupportAPIMsgRunes, false),
			Timestamp: scrubBundleString(nil, af.Timestamp, 48, false),
		})
	}
	for _, turn := range payload.AICompanionTurns {
		bundle.ClientReported.AICompanionTurns = append(bundle.ClientReported.AICompanionTurns, SupportAICompanionTurn{
			Role:      scrubBundleString(nil, turn.Role, maxSupportAITurnRoleRunes, false),
			Content:   scrubBundleString(forcedRedactor, turn.Content, maxSupportAITurnContentRune, true),
			Timestamp: scrubBundleString(nil, turn.Timestamp, 48, false),
		})
	}
	if len(payload.DesktopDiagnostics) > 0 {
		bundle.ClientReported.DesktopDiagnostics = scrubArbitraryJSONMap(forcedRedactor, payload.DesktopDiagnostics)
	}
	applyScrubbedUnverified(forcedRedactor)

	return bundle, verifiedProjectID, verifiedTestID, verifiedScriptID, forcedRedactor, actorLabel, nil
}

func marshalBoundedSupportBundle(bundle *SupportDiagnosticBundle) ([]byte, []string, error) {
	if bundle.TruncationNotes == nil {
		bundle.TruncationNotes = []string{}
	}
	for step := 0; step < 256; step++ {
		encoded, err := json.Marshal(bundle)
		if err != nil {
			return nil, nil, err
		}
		if len(encoded) <= maxDiagnosticBundleJSONBytes {
			return encoded, bundle.TruncationNotes, nil
		}
		bundle.TruncationNotes = appendUniqueString(bundle.TruncationNotes, "bundle_trimmed_to_64kib")
		switch {
		case len(bundle.ClientReported.AICompanionTurns) > 0:
			bundle.ClientReported.AICompanionTurns = bundle.ClientReported.AICompanionTurns[1:]
		case len(bundle.ClientReported.ClientErrors) > 0:
			bundle.ClientReported.ClientErrors = bundle.ClientReported.ClientErrors[1:]
		case len(bundle.ClientReported.APIFailures) > 0:
			bundle.ClientReported.APIFailures = bundle.ClientReported.APIFailures[1:]
		case bundle.ClientReported.DesktopDiagnostics != nil:
			bundle.ClientReported.DesktopDiagnostics = nil
		case bundle.RunDiagnostics != nil && len(bundle.RunDiagnostics.RecentErrors) > 0:
			bundle.RunDiagnostics.RecentErrors = bundle.RunDiagnostics.RecentErrors[:len(bundle.RunDiagnostics.RecentErrors)-1]
		case bundle.ReplayDiagnostics != nil && len(bundle.ReplayDiagnostics.FailedEvents) > 0:
			bundle.ReplayDiagnostics.FailedEvents = bundle.ReplayDiagnostics.FailedEvents[:len(bundle.ReplayDiagnostics.FailedEvents)-1]
		case bundle.RunDiagnostics != nil || bundle.ReplayDiagnostics != nil:
			bundle.RunDiagnostics = nil
			bundle.ReplayDiagnostics = nil
		case len(bundle.ClientReported.UnverifiedContext) > 0:
			bundle.ClientReported.UnverifiedContext = nil
		default:
			step = 256
		}
	}
	encoded, err := json.Marshal(bundle)
	if err != nil {
		return nil, nil, err
	}
	if len(encoded) > maxDiagnosticBundleJSONBytes {
		return nil, nil, errors.New("support diagnostic bundle exceeds 64 KiB after trimming")
	}
	return encoded, bundle.TruncationNotes, nil
}

// OpenAPI-Responses: 200, 400, 409, 502, 503
func (s *Server) handleTestAdminSupportWebhook(w http.ResponseWriter, r *http.Request) {
	var req AdminSupportTestWebhookRequest
	if !decodeOptionalJSONBody(w, r, &req) {
		return
	}

	fullSettings := s.systemSettingsDomainService().Get()
	if expected := strings.TrimSpace(req.ExpectedRevision); expected != "" {
		currentRev := systemSettingsRevision(fullSettings)
		if expected != currentRev {
			writeError(w, http.StatusConflict, "system settings were modified concurrently; refresh Settings before testing")
			return
		}
	}

	settings := normalizeAdminSupportSettings(fullSettings.AdminSupport)
	if !settings.Enabled {
		writeError(w, http.StatusConflict, "Enable the admin support channel and save Settings before sending a test card.")
		return
	}
	proj := s.projectAdminSupportCredentialStatus(r.Context(), settings)
	if !proj.ReadyForDelivery {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "Admin support channel credentials or Microsoft Entra settings are incomplete.", nil)
		return
	}

	_, reporter, actorLabel := s.resolveReporterIdentity(r, "")
	now := time.Now().UTC()
	cardInput := adminSupportCardInput{
		RequestID:        "test_" + now.Format("20060102T150405Z"),
		Category:         storage.AdminSupportCategoryAssistance,
		Severity:         storage.AdminSupportSeverityNormal,
		Source:           storage.AdminSupportSourceOperatorUI,
		Surface:          "settings-test",
		Title:            "Admin support channel connectivity check",
		Description:      "This verification card confirms Microsoft Entra bearer authentication and Teams Workflows webhook delivery from APEX Load.",
		ReporterLabel:    actorLabel,
		ReporterEmail:    reporter.Email,
		DashboardBaseURL: settings.DashboardBaseURL,
		CreatedAt:        now,
		IsTestCard:       true,
	}
	encodedCard, _, err := buildAdminSupportTeamsPayload(cardInput)
	if err != nil {
		writeAdminSupportPublicServerError(w, http.StatusInternalServerError, "failed to build test Adaptive Card", err)
		return
	}

	release, acquired := s.tryAcquireAdminSupportDeliverySlot()
	if !acquired {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "all admin support webhook delivery workers are currently busy; retry in a moment", nil)
		return
	}
	defer release()

	if err := s.deliverAdminSupportTeamsPayload(r.Context(), settings, encodedCard, cardInput.RequestID); err != nil {
		errMsg := formatAdminSupportDeliveryError(err)
		s.recordAuditEvent(r, "support.webhook.test", "failure", "admin_support", "global", "", map[string]any{
			"error":        errMsg,
			"webhook_host": proj.WebhookHost,
		})
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error": "Microsoft Teams Workflows test delivery failed: " + errMsg,
		})
		return
	}

	s.recordAuditEvent(r, "support.webhook.test", "success", "admin_support", "global", "", map[string]any{
		"webhook_host": proj.WebhookHost,
	})
	writeJSON(w, http.StatusOK, AdminSupportTestWebhookResponse{
		OK:             true,
		DeliveryStatus: storage.AdminSupportDeliveryAccepted,
		WebhookHost:    proj.WebhookHost,
	})
}

// OpenAPI-Responses: 200, 400, 503
func (s *Server) handleListAdminSupportRequests(w http.ResponseWriter, r *http.Request) {
	store, ok := s.adminSupportStore()
	if !ok {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "support request storage is unavailable", nil)
		return
	}

	filter := storage.AdminSupportRequestFilter{
		Status:         strings.TrimSpace(r.URL.Query().Get("status")),
		DeliveryStatus: strings.TrimSpace(r.URL.Query().Get("delivery_status")),
		Limit:          50,
	}
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > 200 {
			writeError(w, http.StatusBadRequest, "limit must be an integer between 1 and 200")
			return
		}
		filter.Limit = parsed
	}
	if rawOffset := strings.TrimSpace(r.URL.Query().Get("offset")); rawOffset != "" {
		parsed, err := strconv.Atoi(rawOffset)
		if err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, "offset must be a non-negative integer")
			return
		}
		filter.Offset = parsed
	}

	items, total, err := store.ListAdminSupportRequests(r.Context(), filter)
	if err != nil {
		if strings.Contains(err.Error(), "invalid admin support") {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "failed to list admin support requests", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, ListAdminSupportRequestsResponse{
		Requests: items,
		Total:    total,
		Limit:    filter.Limit,
		Offset:   filter.Offset,
	})
}

func parseStoredSupportDiagnosticBundle(raw string) *SupportDiagnosticBundle {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var b SupportDiagnosticBundle
	if err := json.Unmarshal([]byte(raw), &b); err == nil && b.SchemaVersion != "" {
		return &b
	}
	return nil
}

// OpenAPI-Responses: 200, 404, 503
func (s *Server) handleGetAdminSupportRequest(w http.ResponseWriter, r *http.Request) {
	store, ok := s.adminSupportStore()
	if !ok {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "support request storage is unavailable", nil)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	record, err := store.GetAdminSupportRequest(r.Context(), id)
	if errors.Is(err, storage.ErrAdminSupportRequestNotFound) {
		writeError(w, http.StatusNotFound, "support request not found")
		return
	}
	if err != nil {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "failed to load support request", err)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, AdminSupportRequestDetailResponse{
		Request:          *record,
		DiagnosticBundle: parseStoredSupportDiagnosticBundle(record.DiagnosticBundleJSON),
	})
}

// OpenAPI-Responses: 200, 400, 404, 409, 503
func (s *Server) handleUpdateAdminSupportRequest(w http.ResponseWriter, r *http.Request) {
	store, ok := s.adminSupportStore()
	if !ok {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "support request storage is unavailable", nil)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var payload UpdateAdminSupportRequestPayload
	if !decodeStrictJSONBody(w, r, &payload) {
		return
	}

	_, reporter, _ := s.resolveReporterIdentity(r, "")
	updatedBy := strings.TrimSpace(reporter.DisplayName)
	if updatedBy == "" {
		updatedBy = reporter.Subject
	}

	now := time.Now().UTC()
	updated, matched, err := store.UpdateAdminSupportRequestStatusCAS(
		r.Context(),
		id,
		strings.ToLower(strings.TrimSpace(payload.ExpectedStatus)),
		strings.ToLower(strings.TrimSpace(payload.Status)),
		updatedBy,
		now,
	)
	if errors.Is(err, storage.ErrInvalidAdminSupportTransition) {
		writeError(w, http.StatusBadRequest, "invalid status transition; allowed transitions are open->acknowledged, open->resolved, acknowledged->resolved, and resolved->open")
		return
	}
	if errors.Is(err, storage.ErrAdminSupportRequestNotFound) {
		writeError(w, http.StatusNotFound, "support request not found")
		return
	}
	if err != nil {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "failed to update support request status", err)
		return
	}
	if !matched {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":          "support request status changed concurrently",
			"current_status": updated.Status,
			"request":        updated,
		})
		return
	}

	s.recordAuditEvent(r, "support.request.status_update", "success", "admin_support_request", id, updated.ProjectID, map[string]any{
		"previous_status": strings.ToLower(strings.TrimSpace(payload.ExpectedStatus)),
		"status":          updated.Status,
	})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, AdminSupportRequestDetailResponse{
		Request:          *updated,
		DiagnosticBundle: parseStoredSupportDiagnosticBundle(updated.DiagnosticBundleJSON),
	})
}

// OpenAPI-Responses: 200, 400, 404, 409, 502, 503
func (s *Server) handleRetryAdminSupportDelivery(w http.ResponseWriter, r *http.Request) {
	store, ok := s.adminSupportStore()
	if !ok {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "support request storage is unavailable", nil)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var empty struct{}
	if !decodeOptionalJSONBody(w, r, &empty) {
		return
	}

	settings := normalizeAdminSupportSettings(s.systemSettingsDomainService().Get().AdminSupport)
	proj := s.projectAdminSupportCredentialStatus(r.Context(), settings)
	if !settings.Enabled || !proj.ReadyForDelivery {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "Administrator support channel is not enabled or not fully configured.", nil)
		return
	}

	record, err := store.GetAdminSupportRequest(r.Context(), id)
	if errors.Is(err, storage.ErrAdminSupportRequestNotFound) {
		writeError(w, http.StatusNotFound, "support request not found")
		return
	}
	if err != nil {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "failed to load support request", err)
		return
	}
	if record.DeliveryStatus == storage.AdminSupportDeliveryAccepted {
		writeError(w, http.StatusConflict, "support request card has already been accepted by Microsoft Teams Workflows")
		return
	}

	now := time.Now().UTC()
	staleBefore := now.Add(-adminSupportStalePendingAge)
	if record.DeliveryStatus == storage.AdminSupportDeliveryPending && record.DeliveryAttempts > 0 && record.UpdatedAt.After(staleBefore) {
		writeError(w, http.StatusConflict, "support request delivery is currently in progress; wait 30 seconds before retrying")
		return
	}

	release, acquired := s.tryAcquireAdminSupportDeliverySlot()
	if !acquired {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "all admin support webhook delivery workers are currently busy; retry in a moment", nil)
		return
	}
	defer release()

	claimed, err := store.ClaimAdminSupportRequestDeliveryAttempt(r.Context(), id, record.DeliveryAttempts, staleBefore, now)
	if err != nil {
		writeAdminSupportPublicServerError(w, http.StatusServiceUnavailable, "failed to claim delivery retry", err)
		return
	}
	if !claimed {
		writeError(w, http.StatusConflict, "support request delivery state changed concurrently")
		return
	}

	attemptNumber := record.DeliveryAttempts + 1
	parsedBundle := parseStoredSupportDiagnosticBundle(record.DiagnosticBundleJSON)

	cardInput := buildCardInputFromSupportRecord(record, parsedBundle, settings.DashboardBaseURL, "")
	encodedCard, _, cardErr := buildAdminSupportTeamsPayload(cardInput)
	var sendErr error
	if cardErr != nil {
		sendErr = cardErr
	} else {
		sendErr = s.deliverAdminSupportTeamsPayload(r.Context(), settings, encodedCard, fmt.Sprintf("%s:%d", id, attemptNumber))
	}

	completeNow := time.Now().UTC()
	persistCtx, persistCancel := context.WithTimeout(context.WithoutCancel(r.Context()), adminSupportCompletionTimeout)
	defer persistCancel()
	if sendErr != nil {
		errMsg := formatAdminSupportDeliveryError(sendErr)
		if compErr := store.CompleteAdminSupportRequestDeliveryAttempt(persistCtx, id, attemptNumber, storage.AdminSupportDeliveryFailed, errMsg, completeNow); compErr != nil {
			slog.Warn("admin support: failed to record retry delivery failure", "request_id", id, "err", compErr)
		}
		updated, _ := store.GetAdminSupportRequest(persistCtx, id)
		s.recordAuditEvent(r, "support.request.retry_delivery", "failure", "admin_support_request", id, record.ProjectID, map[string]any{
			"attempt": attemptNumber,
			"error":   errMsg,
		})
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":   "Microsoft Teams Workflows delivery retry failed: " + errMsg,
			"request": updated,
		})
		return
	}

	if compErr := store.CompleteAdminSupportRequestDeliveryAttempt(persistCtx, id, attemptNumber, storage.AdminSupportDeliveryAccepted, "", completeNow); compErr != nil {
		slog.Warn("admin support: failed to record retry delivery acceptance", "request_id", id, "err", compErr)
	}
	updated, getErr := store.GetAdminSupportRequest(persistCtx, id)
	if getErr != nil {
		updated = record
		updated.DeliveryStatus = storage.AdminSupportDeliveryAccepted
		updated.DeliveryAttempts = attemptNumber
		updated.DeliveryError = ""
		updated.UpdatedAt = completeNow
	}
	s.recordAuditEvent(r, "support.request.retry_delivery", "success", "admin_support_request", id, record.ProjectID, map[string]any{
		"attempt": attemptNumber,
	})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, AdminSupportRequestDetailResponse{
		Request:          *updated,
		DiagnosticBundle: parsedBundle,
	})
}
