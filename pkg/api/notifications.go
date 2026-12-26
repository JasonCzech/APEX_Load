package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

const (
	notificationFormatSlack            = "slack"
	notificationFormatTeams            = "teams"
	notificationFormatDynatrace        = "dynatrace"
	notificationFormatGrafana          = "grafana"
	notificationsAllowInsecureHTTPEnv  = "APEXLOAD_NOTIFICATIONS_ALLOW_INSECURE_HTTP"
	redactedWebhookURLField            = "url_redacted"
	maxNotificationWebhooks            = 64
	maxNotificationDeliveries          = 16
	maxNotificationPerDestination      = 2
	notificationDestinationStripes     = 64
	maxNotificationNameBytes           = 256
	maxNotificationURLBytes            = 4 << 10
	maxNotificationAPITokenBytes       = 16 << 10
	maxNotificationEntitySelectorBytes = 4 << 10
	maxNotificationEvents              = 64
	maxNotificationEventBytes          = 128
)

var supportedNotificationEvents = map[string]struct{}{
	"test_created":  {},
	"test_pending":  {},
	"test_started":  {},
	"test_stopping": {},
	"test_paused":   {},
	"test_resumed":  {},
	"test_failed":   {},
	"test_complete": {},
	// A run that ended ABORTED, by a user or by the controller (its
	// aborted_by condition says which; test_aborted_notification.go).
	notificationEventTestAborted: {},

	"telemetry_degraded":  {},
	"telemetry_breached":  {},
	"telemetry_recovered": {},

	"threshold_alert": {},

	"browser_finding":          {},
	"browser_finding_resolved": {},

	"telemetry_acceptance": {},

	notificationEventRCAAnalysisCompleted: {},
	notificationEventRunValidity:          {},

	"load_phase": {},

	"fleet_alert":                {},
	"fleet_alert_acknowledged":   {},
	"fleet_alert_unacknowledged": {},
	"fleet_degraded":             {},
}

var notificationDeliveryFailuresTotal atomic.Int64
var notificationDeliveryDroppedTotal atomic.Int64

type NotificationsSettings struct {
	Webhooks []NotificationWebhookSettings `json:"webhooks,omitempty"`
}

type NotificationWebhookSettings struct {
	Name           string   `json:"name,omitempty"`
	Enabled        bool     `json:"enabled"`
	URL            string   `json:"url"`
	Format         string   `json:"format"`
	Events         []string `json:"events,omitempty"`
	APIToken       string   `json:"api_token,omitempty"`
	EntitySelector string   `json:"entity_selector,omitempty"`
	TimeoutMinutes int      `json:"timeout_minutes,omitempty"`
}

type NotificationEvent struct {
	// Durable identities distinguish assessment revisions while leaving old keys unchanged.
	durableIdentity string
	Type            string    `json:"type"`
	TestID          string    `json:"test_id"`
	ProjectID       string    `json:"project_id,omitempty"`
	TestName        string    `json:"test_name"`
	Status          string    `json:"status"`
	Severity        string    `json:"severity,omitempty"`
	Summary         string    `json:"summary,omitempty"`
	Conditions      []string  `json:"conditions,omitempty"`
	Timestamp       time.Time `json:"timestamp"`
	// Links are absolute, and absent when the controller does not know its
	// public address.
	Links *NotificationLinks `json:"links,omitempty"`
}

// NotificationLinks open what an event is about in the dashboard.
type NotificationLinks struct {
	// RootCause is the run's root cause, at the hypothesis the event leads with.
	RootCause string `json:"root_cause,omitempty"`
}

// notificationLinkText names NotificationLinks.RootCause.
const notificationLinkText = "Open the root cause"

func (e NotificationEvent) rootCauseLink() string {
	if e.Links == nil {
		return ""
	}
	return e.Links.RootCause
}

type notificationDispatcher struct {
	historyMu        sync.Mutex
	history          []NotificationDelivery
	client           *http.Client
	deliverySlots    chan struct{}
	destinationSlots []chan struct{}
	// lifecycleMu orders admission against Shutdown: a delivery is counted
	// in inflight only while closing is false, so no Add can race the Wait
	// that Shutdown starts after setting closing.
	lifecycleMu sync.Mutex
	closing     bool
	inflight    sync.WaitGroup
	// pending counts admitted deliveries (retries included) not yet finished.
	pending atomic.Int64
	// ctx carries every delivery's requests and retry waits; cancel ends them
	// once Shutdown's drain deadline passes.
	ctx    context.Context
	cancel context.CancelFunc
}

func newNotificationDispatcher(client *http.Client) *notificationDispatcher {
	if client == nil {
		client = newSSRFSafeHTTPClient(5 * time.Second)
	}
	destinationSlots := make([]chan struct{}, notificationDestinationStripes)
	for i := range destinationSlots {
		destinationSlots[i] = make(chan struct{}, maxNotificationPerDestination)
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &notificationDispatcher{
		client:           client,
		deliverySlots:    make(chan struct{}, maxNotificationDeliveries),
		destinationSlots: destinationSlots,
		ctx:              ctx,
		cancel:           cancel,
	}
}

func cloneNotificationsSettings(in NotificationsSettings) NotificationsSettings {
	if len(in.Webhooks) == 0 {
		return NotificationsSettings{}
	}
	out := NotificationsSettings{Webhooks: make([]NotificationWebhookSettings, 0, len(in.Webhooks))}
	for _, webhook := range in.Webhooks {
		copied := webhook
		if len(webhook.Events) > 0 {
			copied.Events = append([]string(nil), webhook.Events...)
		}
		out.Webhooks = append(out.Webhooks, copied)
	}
	return out
}

func validateNotificationsSettings(settings NotificationsSettings) error {
	if len(settings.Webhooks) > maxNotificationWebhooks {
		return fmt.Errorf("notifications.webhooks contains %d entries, limit is %d", len(settings.Webhooks), maxNotificationWebhooks)
	}
	for index, webhook := range settings.Webhooks {
		prefix := fmt.Sprintf("notifications.webhooks[%d]", index)
		if len(webhook.Name) > maxNotificationNameBytes {
			return fmt.Errorf("%s.name exceeds %d bytes", prefix, maxNotificationNameBytes)
		}
		if len(webhook.URL) > maxNotificationURLBytes {
			return fmt.Errorf("%s.url exceeds %d bytes", prefix, maxNotificationURLBytes)
		}
		if len(webhook.APIToken) > maxNotificationAPITokenBytes {
			return fmt.Errorf("%s.api_token exceeds %d bytes", prefix, maxNotificationAPITokenBytes)
		}
		if len(webhook.EntitySelector) > maxNotificationEntitySelectorBytes {
			return fmt.Errorf("%s.entity_selector exceeds %d bytes", prefix, maxNotificationEntitySelectorBytes)
		}
		if len(webhook.Events) > maxNotificationEvents {
			return fmt.Errorf("%s.events contains %d entries, limit is %d", prefix, len(webhook.Events), maxNotificationEvents)
		}
		parsedURL, err := url.ParseRequestURI(webhook.URL)
		if err != nil || parsedURL == nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
			return fmt.Errorf("%s.url must be a valid http or https URL", prefix)
		}
		if containsRedactedWebhookURLPlaceholder(webhook.URL, parsedURL) {
			return fmt.Errorf("%s.url must not contain a redacted placeholder URL", prefix)
		}
		if err := validateOutboundURL(webhook.URL); err != nil {
			return fmt.Errorf("%s.url is not an allowed destination: %w", prefix, err)
		}
		if err := validateCredentialTransportURL(prefix+".url", webhook.URL, notificationsAllowInsecureHTTPEnv); err != nil {
			return err
		}
		switch webhook.Format {
		case notificationFormatSlack, notificationFormatTeams, notificationFormatDynatrace, notificationFormatGrafana, notificationFormatCloudEvents:
		default:
			return fmt.Errorf("%s.format must be one of %q, %q, %q, %q or %q", prefix, notificationFormatSlack, notificationFormatTeams, notificationFormatDynatrace, notificationFormatGrafana, notificationFormatCloudEvents)
		}
		if webhook.Format == notificationFormatGrafana && strings.TrimSpace(webhook.APIToken) == "" {
			return fmt.Errorf("%s.api_token is required for Grafana webhooks", prefix)
		}
		if webhook.Format == notificationFormatDynatrace {
			if strings.TrimSpace(webhook.APIToken) == "" {
				return fmt.Errorf("%s.api_token is required for Dynatrace webhooks", prefix)
			}
			if webhook.TimeoutMinutes < 0 || webhook.TimeoutMinutes > 360 {
				return fmt.Errorf("%s.timeout_minutes must be between 0 and 360", prefix)
			}
		}
		for _, eventType := range webhook.Events {
			if len(eventType) > maxNotificationEventBytes {
				return fmt.Errorf("%s.events contains a value exceeding %d bytes", prefix, maxNotificationEventBytes)
			}
			if _, ok := supportedNotificationEvents[eventType]; !ok {
				return fmt.Errorf("%s.events contains unsupported event %q", prefix, eventType)
			}
		}
	}
	return nil
}

// Dispatch submits an event to every enabled matching webhook and reports
// whether at least one delivery was admitted by the bounded executor.
func (d *notificationDispatcher) Dispatch(settings NotificationsSettings, event NotificationEvent) bool {
	return d.DispatchObserved(settings, event, nil)
}

// DispatchObserved is Dispatch that also reports each matching webhook's
// outcome: pending once admitted, then delivered or failed, or dropped or
// failed when it never leaves the controller.
func (d *notificationDispatcher) DispatchObserved(settings NotificationsSettings, event NotificationEvent, observe func(NotificationWebhookSettings, string)) bool {
	if d == nil {
		return false
	}
	report := func(webhook NotificationWebhookSettings, status string) {
		if observe != nil {
			observe(webhook, status)
		}
	}
	admitted := false
	for _, webhook := range settings.Webhooks {
		if !webhook.Enabled || !notificationWebhookMatchesEvent(webhook, event.Type) {
			continue
		}
		payload, err := buildNotificationPayloadForWebhook(webhook, event)
		if err != nil {
			slog.Warn("notification payload build failed", "event", event.Type, "format", webhook.Format, "err", err)
			report(webhook, phaseDeliveryFailed)
			continue
		}
		// Pending is recorded before the delivery goroutine can finish.
		report(webhook, phaseDeliveryPending)
		if !d.tryDispatch(webhook, payload, notificationDedupeKey(webhook, event), observe) {
			notificationDeliveryDroppedTotal.Add(1)
			slog.Warn("notification delivery dropped by bounded dispatcher", "event", event.Type, "webhook", webhook.Name)
			report(webhook, phaseDeliveryDropped)
			continue
		}
		admitted = true
	}
	return admitted
}

// tryDispatch is a zero-backlog bounded executor. It admits at most a fixed
// number of deliveries process-wide per dispatcher and a smaller fixed number
// per destination stripe. Saturation is observable and drops the new delivery
// instead of retaining an unbounded goroutine/queue while a webhook is slow.
func (d *notificationDispatcher) tryDispatch(webhook NotificationWebhookSettings, payload any, dedupeKey string, observe func(NotificationWebhookSettings, string)) bool {
	if d == nil || d.deliverySlots == nil || len(d.destinationSlots) == 0 {
		return false
	}
	// Every step below is non-blocking, so holding the lifecycle lock across
	// admission costs nothing and keeps Shutdown from missing a delivery.
	d.lifecycleMu.Lock()
	defer d.lifecycleMu.Unlock()
	if d.closing {
		return false
	}
	select {
	case d.deliverySlots <- struct{}{}:
	default:
		return false
	}
	destination := d.destinationSlots[notificationDestinationStripe(webhook.URL, len(d.destinationSlots))]
	select {
	case destination <- struct{}{}:
	default:
		<-d.deliverySlots
		return false
	}
	d.inflight.Add(1)
	d.pending.Add(1)
	go func() {
		defer func() {
			<-destination
			<-d.deliverySlots
			d.pending.Add(-1)
			d.inflight.Done()
		}()
		d.postJSON(webhook, payload, dedupeKey, observe)
	}()
	return true
}

func notificationDestinationStripe(rawURL string, stripes int) int {
	if stripes <= 1 {
		return 0
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(strings.TrimSpace(rawURL)))
	return int(hash.Sum32() % uint32(stripes))
}

// Shutdown stops admitting deliveries and waits for the admitted ones,
// retries included, to finish. When ctx ends first it cancels the deliveries
// still in flight and returns how many there were, without waiting for their
// goroutines to exit (cancellation aborts their request or retry wait
// promptly). It is safe to call more than once and concurrently with
// Dispatch; a nil ctx cancels at once.
func (d *notificationDispatcher) Shutdown(ctx context.Context) int {
	if d == nil {
		return 0
	}
	d.lifecycleMu.Lock()
	d.closing = true
	d.lifecycleMu.Unlock()
	drained := make(chan struct{})
	go func() {
		d.inflight.Wait()
		close(drained)
	}()
	var expired <-chan struct{}
	if ctx != nil {
		expired = ctx.Done()
	} else {
		closedNow := make(chan struct{})
		close(closedNow)
		expired = closedNow
	}
	select {
	case <-drained:
		return 0
	case <-expired:
	}
	select {
	case <-drained:
		return 0
	default:
	}
	cancelled := int(d.pending.Load())
	if d.cancel != nil {
		d.cancel()
	}
	return cancelled
}

// Close stops admitting deliveries and cancels the ones in flight at once.
// Graceful shutdown uses shutdownNotifications, which lets them finish first.
func (d *notificationDispatcher) Close() {
	if d == nil {
		return
	}
	expired, cancel := context.WithCancel(context.Background())
	cancel()
	d.Shutdown(expired)
}

const (
	// shutdownNotificationDrainWait caps how long a controller shutdown waits
	// for admitted webhook deliveries (a test_aborted sent by the stop pass,
	// for one). A slow but healthy endpoint answers well within it; a hung one
	// would otherwise hold the pod in Terminating for the client's three
	// attempts (up to about 19 s).
	shutdownNotificationDrainWait = 10 * time.Second
	// shutdownNotificationDrainReserve is left on the shutdown deadline for
	// the teardown steps after the drain.
	shutdownNotificationDrainReserve = 2 * time.Second
)

// shutdownNotifications drains d within the shutdown deadline (capped by
// shutdownNotificationDrainWait, leaving shutdownNotificationDrainReserve),
// then cancels what is left and logs how many deliveries that dropped.
func shutdownNotifications(ctx context.Context, d *notificationDispatcher) {
	if d == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	waitUntil := time.Now().Add(shutdownNotificationDrainWait)
	if deadline, ok := ctx.Deadline(); ok {
		waitUntil = minTime(waitUntil, deadline.Add(-shutdownNotificationDrainReserve))
	}
	waitCtx, cancel := context.WithDeadline(ctx, waitUntil)
	defer cancel()
	started := time.Now()
	if cancelled := d.Shutdown(waitCtx); cancelled > 0 {
		slog.Warn("notification deliveries cancelled at the shutdown deadline", "deliveries", cancelled, "waited", time.Since(started).Round(time.Millisecond))
	}
}

// notificationFormatUsesToken reports whether a format authenticates with the
// webhook's write-only API token.
func notificationFormatUsesToken(format string) bool {
	return format == notificationFormatDynatrace || format == notificationFormatGrafana
}

func notificationWebhookMatchesEvent(webhook NotificationWebhookSettings, eventType string) bool {
	if len(webhook.Events) == 0 {
		return true
	}
	for _, configured := range webhook.Events {
		if configured == eventType {
			return true
		}
	}
	return false
}

func buildNotificationPayload(format string, event NotificationEvent) (any, error) {
	return buildNotificationPayloadForWebhook(NotificationWebhookSettings{Format: format}, event)
}

func buildNotificationPayloadForWebhook(webhook NotificationWebhookSettings, event NotificationEvent) (any, error) {
	format := webhook.Format
	switch format {
	case notificationFormatSlack:
		return buildSlackNotificationPayload(event), nil
	case notificationFormatTeams:
		return buildTeamsNotificationPayload(event), nil
	case notificationFormatDynatrace:
		return buildDynatraceNotificationPayload(webhook, event), nil
	case notificationFormatGrafana:
		return buildGrafanaNotificationPayload(event), nil
	case notificationFormatCloudEvents:
		return buildCloudEventNotificationPayload(webhook, event), nil
	default:
		return nil, fmt.Errorf("unsupported notification format %q", format)
	}
}

// notificationMarkup writes what people and targets named so that neither Slack's
// markup nor HTML reads it as a mention, a link or a tag.
var notificationMarkup = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func buildSlackNotificationPayload(event NotificationEvent) map[string]any {
	title := fmt.Sprintf("APEX Load %s", humanizeNotificationEvent(event.Type))
	blocks := []map[string]any{
		{
			"type": "header",
			"text": map[string]any{
				"type":  "plain_text",
				"text":  title,
				"emoji": true,
			},
		},
		{
			"type":   "section",
			"fields": notificationSlackFields(event),
		},
	}
	if link := event.rootCauseLink(); link != "" {
		// Slack reads &, < and > in a link as its own.
		link = strings.NewReplacer("&", "&amp;", "<", "%3C", ">", "%3E", "|", "%7C").Replace(link)
		blocks = append(blocks, map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": "<" + link + "|" + notificationLinkText + ">"}})
	}
	return map[string]any{
		"text": notificationMarkup.Replace(fmt.Sprintf("%s: %s (%s)", title, event.TestName, event.Status)),
		"blocks": append(blocks, map[string]any{
			"type": "context",
			"elements": []map[string]any{{
				"type": "mrkdwn",
				"text": fmt.Sprintf("Event: `%s` at %s", event.Type, event.Timestamp.UTC().Format(time.RFC3339)),
			}},
		}),
	}
}

// readableConditions are the event's conditions for a message people read: without
// the codes of the validity reasons, which the summary says in words, and without
// the link when the message has one of its own.
func (event NotificationEvent) readableConditions() []string {
	linked := event.rootCauseLink() != ""
	var out []string
	for _, condition := range event.Conditions {
		if event.Type == notificationEventRunValidity && strings.HasPrefix(condition, rcaReasonCondition) || linked && strings.HasPrefix(condition, rcaReportCondition) {
			continue
		}
		out = append(out, condition)
	}
	return out
}

func notificationSlackFields(event NotificationEvent) []map[string]any {
	fields := []map[string]any{
		{"type": "mrkdwn", "text": fmt.Sprintf("*Test*\n%s", notificationMarkup.Replace(event.TestName))},
		{"type": "mrkdwn", "text": fmt.Sprintf("*Status*\n%s", notificationMarkup.Replace(event.Status))},
		{"type": "mrkdwn", "text": fmt.Sprintf("*Test ID*\n%s", notificationMarkup.Replace(event.TestID))},
		{"type": "mrkdwn", "text": fmt.Sprintf("*Project*\n%s", notificationMarkup.Replace(fallbackNotificationValue(event.ProjectID)))},
	}
	if strings.TrimSpace(event.Severity) != "" {
		fields = append(fields, map[string]any{"type": "mrkdwn", "text": fmt.Sprintf("*Severity*\n%s", notificationMarkup.Replace(event.Severity))})
	}
	if strings.TrimSpace(event.Summary) != "" {
		fields = append(fields, map[string]any{"type": "mrkdwn", "text": fmt.Sprintf("*Summary*\n%s", notificationMarkup.Replace(event.Summary))})
	}
	if conditions := event.readableConditions(); len(conditions) > 0 {
		fields = append(fields, map[string]any{"type": "mrkdwn", "text": fmt.Sprintf("*Conditions*\n%s", notificationMarkup.Replace(strings.Join(conditions, ", ")))})
	}
	return fields
}

func containsRedactedWebhookURLPlaceholder(rawURL string, parsedURL *url.URL) bool {
	hasPlaceholder := func(candidate string) bool {
		lower := strings.ToLower(candidate)
		return strings.Contains(lower, "[redacted]") || strings.Contains(lower, "[redacted-url]")
	}
	if hasPlaceholder(rawURL) {
		return true
	}
	if unescaped, err := url.PathUnescape(rawURL); err == nil && hasPlaceholder(unescaped) {
		return true
	}
	if parsedURL != nil {
		if hasPlaceholder(parsedURL.Path) || hasPlaceholder(parsedURL.RawQuery) || hasPlaceholder(parsedURL.Fragment) {
			return true
		}
		if queryUnescaped, err := url.QueryUnescape(parsedURL.RawQuery); err == nil && hasPlaceholder(queryUnescaped) {
			return true
		}
	}
	return false
}

func escapeAdaptiveCardText(value string) string {
	value = strings.ToValidUTF8(value, "\uFFFD")
	var out strings.Builder
	out.Grow(len(value))
	for _, r := range value {
		if unicode.IsControl(r) || telemetryBidiControl(r) || r == '\u2028' || r == '\u2029' {
			out.WriteByte(' ')
			continue
		}
		switch r {
		case '\\', '[', ']', '(', ')', '<', '>':
			out.WriteByte('\\')
			out.WriteRune(r)
		default:
			out.WriteRune(r)
		}
	}
	return strings.TrimSpace(out.String())
}

func buildTeamsNotificationPayload(event NotificationEvent) map[string]any {
	title := escapeAdaptiveCardText(fmt.Sprintf("APEX Load %s", humanizeNotificationEvent(event.Type)))
	card := map[string]any{
		"$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
		"type":    "AdaptiveCard",
		"version": "1.4",
		"msteams": map[string]any{"width": "Full"},
		"body": []map[string]any{
			{"type": "TextBlock", "weight": "Bolder", "size": "Medium", "wrap": true, "text": title},
			{"type": "FactSet", "facts": notificationTeamsFacts(event)},
		},
	}
	if link := event.rootCauseLink(); link != "" {
		card["actions"] = []map[string]any{{"type": "Action.OpenUrl", "title": notificationLinkText, "url": link}}
	}
	return map[string]any{
		"type": "message",
		"attachments": []map[string]any{{
			"contentType": "application/vnd.microsoft.card.adaptive",
			"contentUrl":  nil,
			"content":     card,
		}},
	}
}

func notificationTeamsFacts(event NotificationEvent) []map[string]any {
	facts := []map[string]any{
		{"title": "Test", "value": escapeAdaptiveCardText(event.TestName)},
		{"title": "Status", "value": escapeAdaptiveCardText(event.Status)},
		{"title": "Test ID", "value": escapeAdaptiveCardText(event.TestID)},
		{"title": "Project", "value": escapeAdaptiveCardText(fallbackNotificationValue(event.ProjectID))},
		{"title": "Event", "value": escapeAdaptiveCardText(event.Type)},
		{"title": "Timestamp", "value": event.Timestamp.UTC().Format(time.RFC3339)},
	}
	if severity := escapeAdaptiveCardText(event.Severity); severity != "" {
		facts = append(facts, map[string]any{"title": "Severity", "value": severity})
	}
	if summary := escapeAdaptiveCardText(event.Summary); summary != "" {
		facts = append(facts, map[string]any{"title": "Summary", "value": summary})
	}
	if readable := event.readableConditions(); len(readable) > 0 {
		if conditions := escapeAdaptiveCardText(strings.Join(readable, ", ")); conditions != "" {
			facts = append(facts, map[string]any{"title": "Conditions", "value": conditions})
		}
	}
	return facts
}

func buildDynatraceNotificationPayload(webhook NotificationWebhookSettings, event NotificationEvent) map[string]any {
	eventType := "CUSTOM_INFO"
	if event.Type == notificationEventLoadPhase {
		// A load step is context for the monitored entities, not an incident.
		eventType = "CUSTOM_ANNOTATION"
	} else if event.Type == "test_failed" || event.Type == "telemetry_breached" ||
		((event.Type == "fleet_alert" || event.Type == "threshold_alert" || event.Type == "telemetry_acceptance" || event.Type == notificationEventRunValidity) && strings.EqualFold(event.Severity, "danger")) {
		// A failed telemetry acceptance verdict is an error; an
		// inconclusive one is an alert.
		eventType = "ERROR_EVENT"
	} else if event.Type == "telemetry_degraded" || event.Type == "fleet_alert" || event.Type == "fleet_degraded" || event.Type == "threshold_alert" || event.Type == "telemetry_acceptance" || event.Type == notificationEventRunValidity ||
		(event.Type == notificationEventTestAborted && strings.EqualFold(event.Severity, "warning")) {
		// A run the controller aborted (shutdown, failover) is an alert; one
		// a user stopped is information.
		eventType = "CUSTOM_ALERT"
	}
	payload := map[string]any{
		"eventType": eventType,
		"title":     fmt.Sprintf("APEX Load %s: %s", humanizeNotificationEvent(event.Type), event.TestName),
		"startTime": event.Timestamp.UTC().UnixMilli(),
		"properties": map[string]string{
			"Tool":                "APEX Load",
			"apexload.event_type": event.Type,
			"apexload.project_id": fallbackNotificationValue(event.ProjectID),
			"apexload.status":     event.Status,
			"apexload.test_id":    event.TestID,
			"apexload.test_name":  event.TestName,
		},
	}
	properties := payload["properties"].(map[string]string)
	properties["apexload.idempotency_key"] = notificationDedupeKey(webhook, event)
	if strings.TrimSpace(event.Severity) != "" {
		properties["apexload.severity"] = event.Severity
	}
	if strings.TrimSpace(event.Summary) != "" {
		properties["apexload.summary"] = event.Summary
	}
	if len(event.Conditions) > 0 {
		properties["apexload.conditions"] = strings.Join(event.Conditions, ",")
	}
	if link := event.rootCauseLink(); link != "" {
		properties["apexload.root_cause_url"] = link
	}
	if selector := strings.TrimSpace(webhook.EntitySelector); selector != "" {
		payload["entitySelector"] = selector
	}
	if webhook.TimeoutMinutes > 0 {
		payload["timeout"] = webhook.TimeoutMinutes
	}
	return payload
}

// buildGrafanaNotificationPayload is a Grafana annotation (POST
// /api/annotations) tagged apexload and run:<id> so dashboards can overlay a
// run's events by tag.
func buildGrafanaNotificationPayload(event NotificationEvent) map[string]any {
	tags := []string{"apexload", "run:" + event.TestID, "event:" + event.Type}
	if event.Type == notificationEventLoadPhase && strings.TrimSpace(event.Status) != "" {
		tags = append(tags, "phase:"+event.Status)
	}
	// Root-cause events tag their outcome or verdict, so a dashboard can
	// overlay only the runs whose cause was found, or only invalid runs.
	if event.Type == notificationEventRCAAnalysisCompleted && strings.TrimSpace(event.Status) != "" {
		tags = append(tags, "rca:"+event.Status)
	}
	if event.Type == notificationEventRunValidity && strings.TrimSpace(event.Status) != "" {
		tags = append(tags, "validity:"+event.Status)
	}
	if event.Type == notificationEventTestAborted {
		for _, condition := range event.Conditions {
			if origin, ok := strings.CutPrefix(condition, "aborted_by="); ok {
				tags = append(tags, "aborted_by:"+origin)
			}
		}
	}
	text := fmt.Sprintf("APEX Load %s: %s", humanizeNotificationEvent(event.Type), fallbackNotificationValue(event.TestName))
	if strings.TrimSpace(event.Summary) != "" {
		text += " — " + event.Summary
	}
	// Grafana shows an annotation's text as sanitized HTML.
	text = notificationMarkup.Replace(text)
	if link := event.rootCauseLink(); link != "" {
		text += ` <a href="` + html.EscapeString(link) + `">` + notificationLinkText + `</a>`
	}
	return map[string]any{"time": event.Timestamp.UTC().UnixMilli(), "tags": tags, "text": text}
}

func notificationDedupeKey(webhook NotificationWebhookSettings, event NotificationEvent) string {
	parts := []string{
		strings.TrimSpace(webhook.Name),
		strings.TrimSpace(webhook.URL),
		strings.TrimSpace(event.Type),
		strings.TrimSpace(event.TestID),
		// Status disambiguates events sharing Type+TestID+Timestamp: a single
		// threshold_alert routing pass can emit several breaches (distinct
		// metrics or transactions) stamped with the same instant, and each must
		// keep its own idempotency key for receiver-side dedupe.
		strings.TrimSpace(event.Status),
		strings.TrimSpace(event.Summary),
		event.Timestamp.UTC().Format(time.RFC3339Nano),
	}
	if event.durableIdentity != "" {
		parts = append(parts, event.durableIdentity)
	}
	// The key is sent as an HTTP header and a Dynatrace property. Hash the
	// canonical identity so user-influenced names/summaries cannot inject
	// control bytes, exceed intermediary header limits, or disclose webhook
	// configuration while still preserving event-level uniqueness.
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\x00"))))
}

// notificationEventTitles name the events whose words do not title well by
// themselves.
var notificationEventTitles = map[string]string{
	notificationEventRCAAnalysisCompleted: "Root-Cause Analysis Completed",
	notificationEventRunValidity:          "Run Validity",
}

func humanizeNotificationEvent(eventType string) string {
	if title, ok := notificationEventTitles[strings.TrimSpace(eventType)]; ok {
		return title
	}
	parts := strings.Split(strings.TrimSpace(eventType), "_")
	for index, part := range parts {
		if part == "" {
			continue
		}
		parts[index] = strings.ToUpper(part[:1]) + part[1:]
	}
	return strings.Join(parts, " ")
}

func fallbackNotificationValue(value string) string {
	if strings.TrimSpace(value) == "" {
		return "Unassigned"
	}
	return value
}

func (d *notificationDispatcher) postJSON(webhook NotificationWebhookSettings, payload any, dedupeKey string, observe func(NotificationWebhookSettings, string)) {
	status := "failed"
	defer func() {
		d.recordDelivery(webhook, status)
		if observe != nil {
			observe(webhook, status)
		}
	}()
	if err := validateCredentialTransportURL("notification webhook URL", webhook.URL, notificationsAllowInsecureHTTPEnv); err != nil {
		slog.Warn("notification delivery rejected", "format", webhook.Format, "url", redactURL(webhook.URL), "err", err)
		notificationDeliveryFailuresTotal.Add(1)
		return
	}
	body, err := json.Marshal(payload)
	if err != nil {
		slog.Warn("notification marshal failed", "format", webhook.Format, "url", redactURL(webhook.URL), "err", err)
		notificationDeliveryFailuresTotal.Add(1)
		return
	}
	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		ctx := d.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhook.URL, bytes.NewReader(body))
		if err != nil {
			slog.Warn("notification request build failed", "format", webhook.Format, "url", redactURL(webhook.URL), "err", err)
			notificationDeliveryFailuresTotal.Add(1)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		if webhook.Format == notificationFormatCloudEvents {
			req.Header.Set("Content-Type", "application/cloudevents+json; charset=utf-8")
		}
		if dedupeKey != "" {
			req.Header.Set("X-APEXLoad-Notification-Key", dedupeKey)
		}
		if webhook.Format == notificationFormatDynatrace && strings.TrimSpace(webhook.APIToken) != "" {
			req.Header.Set("Authorization", "Api-Token "+strings.TrimSpace(webhook.APIToken))
		}
		if webhook.Format == notificationFormatGrafana && strings.TrimSpace(webhook.APIToken) != "" {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(webhook.APIToken))
		}
		resp, err := d.client.Do(req)
		if err == nil && resp != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			status = "delivered"
			_ = resp.Body.Close()
			return
		}
		retryable := err != nil || (resp != nil && retryableNotificationStatus(resp.StatusCode))
		if !retryable || attempt == maxAttempts {
			if err != nil {
				slog.Warn("notification delivery failed", "format", webhook.Format, "url", redactURL(webhook.URL), "attempt", attempt, "err", err)
			} else if resp != nil {
				slog.Warn("notification delivery returned error status", "format", webhook.Format, "url", redactURL(webhook.URL), "attempt", attempt, "status", resp.StatusCode)
			}
			notificationDeliveryFailuresTotal.Add(1)
			if resp != nil {
				_ = resp.Body.Close()
			}
			return
		}
		delay := notificationRetryDelay(resp, attempt)
		if resp != nil {
			_ = resp.Body.Close()
		}
		if d.ctx == nil {
			time.Sleep(delay)
			continue
		}
		select {
		case <-time.After(delay):
		case <-d.ctx.Done():
			return
		}
	}
}

func retryableNotificationStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= http.StatusInternalServerError
}

func notificationRetryDelay(resp *http.Response, attempt int) time.Duration {
	if resp != nil {
		if retryAfter := strings.TrimSpace(resp.Header.Get("Retry-After")); retryAfter != "" {
			if seconds, err := time.ParseDuration(retryAfter + "s"); err == nil && seconds > 0 {
				return minDuration(seconds, 2*time.Second)
			}
			if when, err := http.ParseTime(retryAfter); err == nil {
				delay := time.Until(when)
				if delay > 0 {
					return minDuration(delay, 2*time.Second)
				}
			}
		}
	}
	base := time.Duration(100*(1<<(attempt-1))) * time.Millisecond
	jitter := time.Duration(time.Now().UnixNano()%50) * time.Millisecond
	return base + jitter
}

func notificationDeliveryFailures() int64 {
	return notificationDeliveryFailuresTotal.Load()
}

func minDuration(left, right time.Duration) time.Duration {
	if left < right {
		return left
	}
	return right
}
