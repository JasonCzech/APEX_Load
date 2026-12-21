package deviceprovider

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// EvidenceKey is the ProtocolEvidence key a device session record travels
// under: on the first step result of a session, and again on the next step
// after a field changes. The run's evidence scrubber redacts any value whose
// key names a session, token or secret (pkg/engine redaction), so the key
// avoids those words; the record holds no credential.
const EvidenceKey = protocol.DeviceObserverEvidenceKey

// maxFieldRunes and maxLabelRunes bound the strings a server reports, which
// a run report shows and keys results by.
const (
	maxFieldRunes = 64
	maxLabelRunes = 96
)

// SessionRecord says which provider ran a device session and which device
// it got. It never holds a credential, a device serial number or a
// pre-signed URL. Later work packages add the app, timing, metric and
// evidence fields.
type SessionRecord struct {
	Provider string `json:"provider"`
	// ProviderRef is the provider's own id for the session. Its name avoids
	// "session" for the same reason as EvidenceKey.
	ProviderRef  string `json:"provider_ref,omitempty"`
	DashboardURL string `json:"dashboard_url,omitempty"`
	// DeviceLabel keys per-device results: model, platform and OS version,
	// from what the server reported; a missing part is left out.
	DeviceLabel     string `json:"device_label,omitempty"`
	Platform        string `json:"platform,omitempty"`
	PlatformVersion string `json:"platform_version,omitempty"`
	Model           string `json:"model,omitempty"`
	Manufacturer    string `json:"manufacturer,omitempty"`
	Screen          string `json:"screen,omitempty"`
	// AppPackage is the app the device metrics describe, and AppPackageFrom
	// where it came from: "capabilities" (appium:appPackage) or
	// "current_package" (the app in front when the session opened).
	AppPackage     string `json:"app_package,omitempty"`
	AppPackageFrom string `json:"app_package_from,omitempty"`
	// MetricSources says, for each device metric, which source the sampler
	// kept, or why the metric is unavailable (nil: metrics off).
	MetricSources map[string]MetricSource `json:"metric_sources,omitempty"`
	// CrashWatchApp is the app crash detection watches (its process name
	// must match) and CrashWatchFrom where it came from (capability,
	// script_step, opened_app, sampler, app_in_front); CrashWatchReason
	// says why no app is watched. CrashLogSource is the WebDriver log read
	// for crash and not-responding blocks (logcat), or CrashLogUnavailable
	// why none is read, in which case only a failed step's app state can
	// show a crash.
	// CrashWatchApps lists every watched app, most recent first, when the
	// script brought more than one forward (comma-separated). A log that
	// became readable again says so in CrashLogRecovered.
	CrashWatchApp       string `json:"crash_watch_app,omitempty"`
	CrashWatchFrom      string `json:"crash_watch_from,omitempty"`
	CrashWatchReason    string `json:"crash_watch_reason,omitempty"`
	CrashWatchApps      string `json:"crash_watch_apps,omitempty"`
	CrashLogSource      string `json:"crash_log_source,omitempty"`
	CrashLogUnavailable string `json:"crash_log_unavailable,omitempty"`
	CrashLogRecovered   string `json:"crash_log_recovered,omitempty"`
	// PixelsWithheld says why the session's screenshots and video stopped
	// being kept (protocol.DevicePixelsWithheld*): a secret-store value
	// reached the device. KeepPixelsAfterSecret records the script's opt-in
	// (config.appium.evidence.keep_pixels_after_sensitive_input), and
	// PixelsKeptAfterSecret the reason pixels were kept although a secret
	// reached the device under it.
	PixelsWithheld        string `json:"pixels_withheld,omitempty"`
	KeepPixelsAfterSecret bool   `json:"pixels_opt_in,omitempty"`
	PixelsKeptAfterSecret string `json:"pixels_kept_despite,omitempty"`
	// VideoUnavailable says why the session's screen stopped being
	// recorded before it ended (the recorder would not start, again and
	// again).
	VideoUnavailable string `json:"video_unavailable,omitempty"`
}

// MetricSource is how one device metric is read: the source that worked,
// whether the value is the app's or the whole device's, or the reason the
// device could not supply it.
type MetricSource struct {
	Source string `json:"source,omitempty"`
	// Scope is MetricScopeApp or MetricScopeDevice.
	Scope string `json:"scope,omitempty"`
	// Unavailable is why the metric is not sampled; set, Source names the
	// source that was dropped or failed mid-session, if any.
	Unavailable string `json:"unavailable,omitempty"`
	// Note is something to know about a kept source: its fixed caveat (for
	// getPerformanceData cpuinfo, that it is dumpsys cpuinfo's window
	// average), and whether its commands alone run over the sample round's
	// budget. AppNote says an app source has not found the app's process
	// for several samples.
	Note    string `json:"note,omitempty"`
	AppNote string `json:"app_note,omitempty"`
}

// Metric scopes: a value for the app under test, or for the whole device.
const (
	MetricScopeApp    = "app"
	MetricScopeDevice = "device"
)

// maxReasonRunes bounds an unavailable reason.
const maxReasonRunes = 240

// DescribeDevice reads the device from the capabilities an Appium server
// answered with. Servers report the model as deviceModel (Android) or only
// a deviceName (iOS simulators); a capability may carry the appium: prefix.
// Nothing missing is guessed.
func DescribeDevice(returned map[string]any) SessionRecord {
	record := SessionRecord{
		Platform:        platformLabel(capabilityString(returned, "platformName")),
		PlatformVersion: capabilityString(returned, "platformVersion"),
		Model:           capabilityString(returned, "deviceModel"),
		Manufacturer:    capabilityString(returned, "deviceManufacturer"),
		Screen:          capabilityString(returned, "deviceScreenSize"),
	}
	if record.Model == "" {
		record.Model = capabilityString(returned, "deviceName")
	}
	record.DeviceLabel = deviceLabel(record)
	return record
}

// deviceLabel is "<model> · <platform> <version>", from the parts present.
func deviceLabel(record SessionRecord) string {
	system := strings.TrimSpace(record.Platform + " " + record.PlatformVersion)
	parts := make([]string, 0, 2)
	for _, part := range []string{record.Model, system} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return truncateRunes(strings.Join(parts, " · "), maxLabelRunes)
}

func platformLabel(name string) string {
	switch strings.ToLower(name) {
	case "android":
		return "Android"
	case "ios":
		return "iOS"
	case "tvos":
		return "tvOS"
	}
	return name
}

// capabilityString reads a string (or number) capability, with or without
// the appium: prefix, cleaned of control characters and bounded.
func capabilityString(capabilities map[string]any, name string) string {
	for _, key := range []string{name, "appium:" + name} {
		value, ok := capabilities[key]
		if !ok || value == nil {
			continue
		}
		var text string
		switch typed := value.(type) {
		case string:
			text = typed
		case float64, int, int64, int32:
			text = fmt.Sprint(typed)
		default:
			continue
		}
		if cleaned := cleanField(text); cleaned != "" {
			return cleaned
		}
	}
	return ""
}

func cleanField(text string) string {
	return cleanFieldTo(text, maxFieldRunes)
}

func cleanFieldTo(text string, limit int) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	return truncateRunes(strings.Join(strings.Fields(cleaned), " "), limit)
}

func truncateRunes(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return strings.TrimSpace(string(runes[:limit-1])) + "…"
}

// Evidence is the record as a ProtocolEvidence value: a plain map with the
// fields that are set.
func (r SessionRecord) Evidence() map[string]any {
	out := map[string]any{"provider": r.Provider}
	for key, value := range map[string]string{
		"app_package":           r.AppPackage,
		"app_package_from":      r.AppPackageFrom,
		"provider_ref":          r.ProviderRef,
		"dashboard_url":         r.DashboardURL,
		"device_label":          r.DeviceLabel,
		"platform":              r.Platform,
		"platform_version":      r.PlatformVersion,
		"model":                 r.Model,
		"manufacturer":          r.Manufacturer,
		"screen":                r.Screen,
		"crash_watch_app":       r.CrashWatchApp,
		"crash_watch_from":      r.CrashWatchFrom,
		"crash_watch_reason":    r.CrashWatchReason,
		"crash_watch_apps":      r.CrashWatchApps,
		"crash_log_recovered":   r.CrashLogRecovered,
		"crash_log_source":      r.CrashLogSource,
		"crash_log_unavailable": r.CrashLogUnavailable,
		"pixels_withheld":       r.PixelsWithheld,
		"pixels_kept_despite":   r.PixelsKeptAfterSecret,
		"video_unavailable":     r.VideoUnavailable,
	} {
		if value != "" {
			out[key] = value
		}
	}
	if r.KeepPixelsAfterSecret {
		out["pixels_opt_in"] = true
	}
	if len(r.MetricSources) > 0 {
		sources := make(map[string]any, len(r.MetricSources))
		for metric, source := range r.MetricSources {
			entry := map[string]any{}
			for key, value := range map[string]string{"source": source.Source, "scope": source.Scope, "unavailable": source.Unavailable, "note": source.Note, "app_note": source.AppNote} {
				if value != "" {
					entry[key] = value
				}
			}
			sources[metric] = entry
		}
		out["metric_sources"] = sources
	}
	return out
}

// RecordFromEvidence reads a record back from a ProtocolEvidence value,
// cleaning and bounding each field again, since evidence crosses process
// boundaries. ok is false when the value is not a device session record.
func RecordFromEvidence(value any) (SessionRecord, bool) {
	fields, isMap := value.(map[string]any)
	if !isMap {
		return SessionRecord{}, false
	}
	read := func(key string) string {
		text, _ := fields[key].(string)
		return cleanField(text)
	}
	record := SessionRecord{
		Provider:        read("provider"),
		ProviderRef:     read("provider_ref"),
		Platform:        read("platform"),
		PlatformVersion: read("platform_version"),
		Model:           read("model"),
		Manufacturer:    read("manufacturer"),
		Screen:          read("screen"),
		AppPackage:      read("app_package"),
		AppPackageFrom:  read("app_package_from"),
		MetricSources:   metricSourcesFromEvidence(fields["metric_sources"]),
		CrashWatchApp:   read("crash_watch_app"),
		CrashWatchFrom:  read("crash_watch_from"),
		CrashLogSource:  read("crash_log_source"),
		PixelsWithheld:  read("pixels_withheld"),
	}
	record.PixelsKeptAfterSecret = read("pixels_kept_despite")
	record.KeepPixelsAfterSecret, _ = fields["pixels_opt_in"].(bool)
	if text, _ := fields["crash_log_unavailable"].(string); text != "" {
		record.CrashLogUnavailable = cleanFieldTo(text, maxReasonRunes)
	}
	if text, _ := fields["video_unavailable"].(string); text != "" {
		record.VideoUnavailable = cleanFieldTo(text, maxReasonRunes)
	}
	if text, _ := fields["crash_watch_reason"].(string); text != "" {
		record.CrashWatchReason = cleanFieldTo(text, maxReasonRunes)
	}
	if text, _ := fields["crash_watch_apps"].(string); text != "" {
		record.CrashWatchApps = cleanFieldTo(text, maxReasonRunes)
	}
	if text, _ := fields["crash_log_recovered"].(string); text != "" {
		record.CrashLogRecovered = cleanFieldTo(text, maxReasonRunes)
	}
	if _, known := registry[record.Provider]; !known {
		return SessionRecord{}, false
	}
	if raw, _ := fields["dashboard_url"].(string); safeDashboardURL(raw) {
		record.DashboardURL = raw
	}
	record.DeviceLabel = deviceLabel(record)
	return record, true
}

// safeDashboardURL accepts a bounded https link to the provider with a host
// and no user info or control or space characters.
func safeDashboardURL(raw string) bool {
	if len(raw) > 512 || strings.IndexFunc(raw, func(r rune) bool { return r <= ' ' || r == 0x7f || unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return false
	}
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil
}

// metricSourcesFromEvidence reads metric_sources back: known metric names
// only, each field cleaned and bounded.
func metricSourcesFromEvidence(value any) map[string]MetricSource {
	entries, isMap := value.(map[string]any)
	if !isMap {
		return nil
	}
	out := map[string]MetricSource{}
	for metric, raw := range entries {
		if !slices.Contains(protocol.DeviceMetricNames, metric) {
			continue
		}
		fields, _ := raw.(map[string]any)
		read := func(key string, limit int) string {
			text, _ := fields[key].(string)
			return cleanFieldTo(text, limit)
		}
		source := MetricSource{Source: read("source", maxFieldRunes), Scope: read("scope", maxFieldRunes), Unavailable: read("unavailable", maxReasonRunes), Note: read("note", maxReasonRunes), AppNote: read("app_note", maxReasonRunes)}
		if source.Scope != MetricScopeApp && source.Scope != MetricScopeDevice {
			source.Scope = ""
		}
		out[metric] = source
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Equal reports whether two records hold the same fields.
func (r SessionRecord) Equal(other SessionRecord) bool {
	flat := func(record SessionRecord) map[string]any {
		evidence := record.Evidence()
		delete(evidence, "metric_sources")
		return evidence
	}
	return maps.Equal(flat(r), flat(other)) && maps.Equal(r.MetricSources, other.MetricSources)
}
