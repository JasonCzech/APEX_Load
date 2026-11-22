package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	maxTeamsAdaptiveCardBytes           = 22528 // 22 KiB hard ceiling (Teams Workflows rejects > ~28 KB)
	adminSupportDeliveryTotalTimeout    = 12 * time.Second
	adminSupportWebhookAttemptTimeout   = 8 * time.Second
	adminSupportMaxConcurrentDeliveries = 4
	adminSupportStalePendingAge         = 30 * time.Second
	adminSupportDeliveryErrorMaxBytes   = 300
)

type adminSupportCardInput struct {
	RequestID             string
	Category              string
	Severity              string
	Source                string
	Surface               string
	Title                 string
	Description           string
	ReporterLabel         string
	ReporterEmail         string
	ContactNote           string
	VerifiedProjectName   string
	VerifiedProjectID     string
	VerifiedTestID        string
	VerifiedScriptID      string
	VerifiedPageRoute     string
	ClientErrorCount      int
	APIFailureCount       int
	RunErrorCount         int
	HasReplayDiagnostics  bool
	HasDesktopDiagnostics bool
	AICompanionTurnCount  int
	DashboardBaseURL      string
	CreatedAt             time.Time
	IsTestCard            bool
}

func isValidTeamsChatEmail(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 254 || containsControlChars(trimmed) || strings.ContainsAny(trimmed, " \t<>") {
		return false
	}
	parsed, err := mail.ParseAddress(trimmed)
	if err != nil || parsed == nil {
		return false
	}
	return strings.EqualFold(parsed.Address, trimmed) && strings.Contains(parsed.Address, "@")
}

func adminSupportCardStyle(category, severity string) string {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case storage.AdminSupportSeverityBlocking:
		return "attention"
	case storage.AdminSupportSeverityHigh:
		return "warning"
	default:
		if strings.EqualFold(strings.TrimSpace(category), storage.AdminSupportCategoryBug) {
			return "warning"
		}
		return "emphasis"
	}
}

func adminSupportHeaderTitle(input adminSupportCardInput) string {
	if input.IsTestCard {
		return "APEX Load Admin Support · Test Card"
	}
	categoryLabel := "Assistance Request"
	if strings.EqualFold(strings.TrimSpace(input.Category), storage.AdminSupportCategoryBug) {
		categoryLabel = "Bug Report"
	}
	severityLabel := strings.ToUpper(strings.TrimSpace(input.Severity))
	if severityLabel == "" {
		severityLabel = "NORMAL"
	}
	return fmt.Sprintf("APEX Load %s · %s", categoryLabel, severityLabel)
}

func adminSupportSourceLabel(source, surface string) string {
	var base string
	switch strings.ToLower(strings.TrimSpace(source)) {
	case storage.AdminSupportSourceAICompanion:
		base = "AI Companion escalation"
	case storage.AdminSupportSourceMCP:
		base = "MCP Agent"
	case storage.AdminSupportSourceAgentAPI:
		base = "Agent API"
	default:
		base = "Operator UI"
	}
	if s := strings.TrimSpace(surface); s != "" {
		return fmt.Sprintf("%s (%s)", base, s)
	}
	return base
}

func adminSupportBundleSummaryLine(input adminSupportCardInput) string {
	if input.IsTestCard {
		return "Stored in APEX Load bundle (admin-only): verification card — no diagnostic logs are ever posted to Microsoft Teams."
	}
	var parts []string
	addPlural := func(count int, singular, plural string) {
		if count <= 0 {
			return
		}
		if count == 1 {
			parts = append(parts, fmt.Sprintf("1 %s", singular))
		} else {
			parts = append(parts, fmt.Sprintf("%d %s", count, plural))
		}
	}
	addPlural(input.ClientErrorCount, "client error", "client errors")
	addPlural(input.APIFailureCount, "API failure", "API failures")
	addPlural(input.RunErrorCount, "run error pattern", "run error patterns")
	if input.HasReplayDiagnostics {
		parts = append(parts, "replay diagnostics")
	}
	if input.HasDesktopDiagnostics {
		parts = append(parts, "desktop diagnostics")
	}
	addPlural(input.AICompanionTurnCount, "AI companion turn", "AI companion turns")

	if len(parts) == 0 {
		return "Stored in APEX Load bundle (admin-only): request metadata only (no log text posted to Teams)."
	}
	return "Stored in APEX Load bundle (admin-only): " + strings.Join(parts, ", ")
}

func truncateEscapedCardText(escaped string, maxBytes int) string {
	truncated := boundedtext.TruncateUTF8(escaped, maxBytes)
	trailingBackslashes := 0
	for i := len(truncated) - 1; i >= 0 && truncated[i] == '\\'; i-- {
		trailingBackslashes++
	}
	if trailingBackslashes%2 == 1 {
		return truncated[:len(truncated)-1]
	}
	return truncated
}

// buildAdminSupportTeamsPayload builds a summary-only Adaptive Card v1.4
// envelope with zero log/error text (D1) and enforces a strict <= 22 KiB
// marshalled JSON byte cap (R17).
func buildAdminSupportTeamsPayload(input adminSupportCardInput) ([]byte, map[string]any, error) {
	headerText := escapeAdaptiveCardText(adminSupportHeaderTitle(input))
	summaryLine := truncateEscapedCardText(escapeAdaptiveCardText(adminSupportBundleSummaryLine(input)), 256)

	var rawFacts []struct{ title, value string }
	addFact := func(title, val string) {
		cleaned := strings.TrimSpace(escapeAdaptiveCardText(val))
		if cleaned != "" {
			rawFacts = append(rawFacts, struct{ title, value string }{title: title, value: cleaned})
		}
	}

	addFact("Reporter", input.ReporterLabel)

	var contactParts []string
	if strings.TrimSpace(input.ReporterEmail) != "" {
		contactParts = append(contactParts, strings.TrimSpace(input.ReporterEmail))
	}
	if strings.TrimSpace(input.ContactNote) != "" {
		contactParts = append(contactParts, strings.TrimSpace(input.ContactNote))
	}
	if len(contactParts) > 0 {
		addFact("Contact", strings.Join(contactParts, " · "))
	}

	addFact("Source", adminSupportSourceLabel(input.Source, input.Surface))

	var contextParts []string
	if pName := strings.TrimSpace(input.VerifiedProjectName); pName != "" {
		contextParts = append(contextParts, "Project: "+pName)
	} else if pID := strings.TrimSpace(input.VerifiedProjectID); pID != "" {
		contextParts = append(contextParts, "Project: "+pID)
	}
	if tID := strings.TrimSpace(input.VerifiedTestID); tID != "" {
		contextParts = append(contextParts, "Run: "+tID)
	}
	if sID := strings.TrimSpace(input.VerifiedScriptID); sID != "" {
		contextParts = append(contextParts, "Script: "+sID)
	}
	if route := strings.TrimSpace(input.VerifiedPageRoute); route != "" {
		contextParts = append(contextParts, "Route: "+route)
	}
	if len(contextParts) > 0 {
		addFact("Verified context", strings.Join(contextParts, " · "))
	}

	ts := input.CreatedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	} else {
		ts = ts.UTC()
	}
	if strings.TrimSpace(input.RequestID) != "" {
		addFact("Request ID", fmt.Sprintf("%s · %s", strings.TrimSpace(input.RequestID), ts.Format(time.RFC3339)))
	}

	var actions []map[string]any
	baseURL := strings.TrimRight(strings.TrimSpace(input.DashboardBaseURL), "/")
	if baseURL != "" {
		deepLink := baseURL + "/#/settings?setting=admin-support"
		if strings.TrimSpace(input.RequestID) != "" && !input.IsTestCard {
			deepLink += "&resourceId=" + url.QueryEscape(strings.TrimSpace(input.RequestID))
		}
		if len(deepLink) <= 1024 {
			title := "Open diagnostic bundle in APEX Load"
			if input.IsTestCard {
				title = "Open Admin support channel in APEX Load"
			}
			actions = append(actions, map[string]any{
				"type":  "Action.OpenUrl",
				"title": title,
				"url":   deepLink,
			})
		}
	}
	if isValidTeamsChatEmail(input.ReporterEmail) {
		chatURL := "https://teams.microsoft.com/l/chat/0/0?users=" + url.QueryEscape(strings.TrimSpace(input.ReporterEmail))
		if len(chatURL) <= 1024 {
			actions = append(actions, map[string]any{
				"type":  "Action.OpenUrl",
				"title": "Message reporter in Teams",
				"url":   chatURL,
			})
		}
	}

	escapedTitle := escapeAdaptiveCardText(input.Title)
	escapedDesc := escapeAdaptiveCardText(input.Description)

	titleCap := 640
	factCap := 512
	descCap := 8192
	const truncatedSuffix = "… [see full request in APEX Load]"

	assemble := func(tCap, fCap, dCap int) map[string]any {
		cardTitle := truncateEscapedCardText(escapedTitle, tCap)
		var cardDesc string
		if len(escapedDesc) <= dCap {
			cardDesc = escapedDesc
		} else if dCap <= len(truncatedSuffix) {
			cardDesc = truncatedSuffix
		} else {
			cardDesc = truncateEscapedCardText(escapedDesc, dCap-len(truncatedSuffix)) + truncatedSuffix
		}

		facts := make([]map[string]string, 0, len(rawFacts))
		for _, f := range rawFacts {
			facts = append(facts, map[string]string{
				"title": f.title,
				"value": truncateEscapedCardText(f.value, fCap),
			})
		}

		body := []any{
			map[string]any{
				"type":  "Container",
				"style": adminSupportCardStyle(input.Category, input.Severity),
				"bleed": true,
				"items": []any{
					map[string]any{
						"type":   "TextBlock",
						"text":   headerText,
						"weight": "Bolder",
						"size":   "Medium",
						"wrap":   true,
					},
					map[string]any{
						"type":    "TextBlock",
						"text":    cardTitle,
						"weight":  "Bolder",
						"wrap":    true,
						"spacing": "Small",
					},
				},
			},
		}
		if len(facts) > 0 {
			body = append(body, map[string]any{
				"type":  "FactSet",
				"facts": facts,
			})
		}
		body = append(body,
			map[string]any{
				"type":      "TextBlock",
				"text":      cardDesc,
				"wrap":      true,
				"separator": true,
			},
			map[string]any{
				"type":      "TextBlock",
				"text":      summaryLine,
				"isSubtle":  true,
				"size":      "Small",
				"wrap":      true,
				"separator": true,
			},
		)

		card := map[string]any{
			"$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
			"type":    "AdaptiveCard",
			"version": "1.4",
			"msteams": map[string]any{"width": "Full"},
			"body":    body,
		}
		if len(actions) > 0 {
			card["actions"] = actions
		}
		return map[string]any{
			"type": "message",
			"attachments": []any{
				map[string]any{
					"contentType": "application/vnd.microsoft.card.adaptive",
					"contentUrl":  nil,
					"content":     card,
				},
			},
		}
	}

	for step := 0; step < 24; step++ {
		payload := assemble(titleCap, factCap, descCap)
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, nil, fmt.Errorf("encode admin support Teams Adaptive Card: %w", err)
		}
		if len(encoded) <= maxTeamsAdaptiveCardBytes {
			return encoded, payload, nil
		}
		if descCap > len(truncatedSuffix) {
			next := descCap/2 - 128
			if next < len(truncatedSuffix) {
				next = len(truncatedSuffix)
			}
			descCap = next
			continue
		}
		if factCap > 64 {
			factCap = factCap / 2
			if factCap < 64 {
				factCap = 64
			}
		}
		if titleCap > 96 {
			titleCap = titleCap / 2
			if titleCap < 96 {
				titleCap = 96
			}
		}
	}

	payload := assemble(96, 64, len(truncatedSuffix))
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	if len(encoded) > maxTeamsAdaptiveCardBytes {
		return nil, nil, fmt.Errorf("admin support Teams Adaptive Card exceeds %d byte cap", maxTeamsAdaptiveCardBytes)
	}
	return encoded, payload, nil
}

func (s *Server) tryAcquireAdminSupportDeliverySlot() (func(), bool) {
	if s == nil {
		return func() {}, true
	}
	s.adminSupportDeliverySlotsOnce.Do(func() {
		s.adminSupportDeliverySlots = make(chan struct{}, adminSupportMaxConcurrentDeliveries)
	})
	select {
	case s.adminSupportDeliverySlots <- struct{}{}:
		return func() { <-s.adminSupportDeliverySlots }, true
	default:
		return nil, false
	}
}

var adminSupportEmbeddedURLPattern = regexp.MustCompile(`https?://[^\s"'<>]+`)

func unwrapAdminSupportTransportError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr != nil && urlErr.Err != nil {
		return urlErr.Err
	}
	return err
}

func formatAdminSupportDeliveryError(err error) string {
	if err == nil {
		return ""
	}
	withoutURLs := adminSupportEmbeddedURLPattern.ReplaceAllString(err.Error(), "[REDACTED_URL]")
	scrubbed := strings.TrimSpace(scrubClientErrorMessage(withoutURLs))
	scrubbed = adminSupportEmbeddedURLPattern.ReplaceAllString(scrubbed, "[REDACTED_URL]")
	return boundedtext.TruncateUTF8(scrubbed, adminSupportDeliveryErrorMaxBytes)
}

func (s *Server) deliverAdminSupportTeamsPayload(ctx context.Context, rawSettings AdminSupportSettings, encodedPayload []byte, idempotencySeed string) error {
	settings := normalizeAdminSupportSettings(rawSettings)
	deliveryCtx, cancel := context.WithTimeout(ctx, adminSupportDeliveryTotalTimeout)
	defer cancel()

	webhookURL, _, _, err := s.resolveAdminSupportWebhookURL(deliveryCtx, settings)
	if err != nil {
		return err
	}

	idempDigest := sha256.Sum256([]byte("apexload:admin-support-delivery:" + idempotencySeed))
	idempHeader := hex.EncodeToString(idempDigest[:])
	httpClient := s.newAdminSupportHTTPClient(adminSupportWebhookAttemptTimeout)

	const maxAttempts = 2
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		bearerToken, cacheKey, tokErr := s.acquireAdminSupportBearerToken(deliveryCtx, settings)
		if tokErr != nil {
			return tokErr
		}

		attemptCtx, attemptCancel := context.WithTimeout(deliveryCtx, adminSupportWebhookAttemptTimeout)
		req, reqErr := http.NewRequestWithContext(attemptCtx, http.MethodPost, webhookURL, bytes.NewReader(encodedPayload))
		if reqErr != nil {
			attemptCancel()
			return fmt.Errorf("build Teams Workflows request: %w", reqErr)
		}
		req.Header.Set("Authorization", "Bearer "+bearerToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", idempHeader)

		resp, doErr := httpClient.Do(req)
		if doErr != nil {
			attemptCancel()
			if attempt == maxAttempts || deliveryCtx.Err() != nil {
				return fmt.Errorf("Teams Workflows webhook request failed: %w", unwrapAdminSupportTransportError(doErr))
			}
			sleepWithContext(deliveryCtx, 400*time.Millisecond)
			continue
		}

		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		attemptCancel()

		if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
			return nil
		}

		if resp.StatusCode == http.StatusUnauthorized {
			s.invalidateAdminSupportToken(cacheKey)
			if attempt < maxAttempts && deliveryCtx.Err() == nil {
				continue
			}
		}

		retryable := resp.StatusCode == http.StatusTooManyRequests ||
			resp.StatusCode == http.StatusBadGateway ||
			resp.StatusCode == http.StatusServiceUnavailable ||
			resp.StatusCode == http.StatusGatewayTimeout
		if retryable && attempt < maxAttempts {
			if deadline, ok := deliveryCtx.Deadline(); ok && time.Until(deadline) > 1500*time.Millisecond {
				delay := notificationRetryDelay(resp, attempt)
				if delay > 600*time.Millisecond {
					delay = 600 * time.Millisecond
				}
				sleepWithContext(deliveryCtx, delay)
				continue
			}
		}

		trimmedSnippet := strings.TrimSpace(string(respBody))
		if trimmedSnippet != "" {
			return fmt.Errorf("Teams Workflows webhook returned HTTP %d: %s", resp.StatusCode, boundedtext.TruncateUTF8(scrubClientErrorMessage(trimmedSnippet), 180))
		}
		return fmt.Errorf("Teams Workflows webhook returned HTTP %d", resp.StatusCode)
	}
	return fmt.Errorf("Teams Workflows webhook delivery attempts exhausted")
}
