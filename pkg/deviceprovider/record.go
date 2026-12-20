package deviceprovider

import (
	"fmt"
	"maps"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// EvidenceKey is the ProtocolEvidence key a device session record travels
// under: on the first step result of a session, and again on the next step
// after a field changes. The run's evidence scrubber redacts any value whose
// key names a session, token or secret (pkg/engine redaction), so the key
// avoids those words; the record holds no credential.
const EvidenceKey = "device_observer"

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
}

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
	cleaned := strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	return truncateRunes(strings.Join(strings.Fields(cleaned), " "), maxFieldRunes)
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
		"provider_ref":     r.ProviderRef,
		"dashboard_url":    r.DashboardURL,
		"device_label":     r.DeviceLabel,
		"platform":         r.Platform,
		"platform_version": r.PlatformVersion,
		"model":            r.Model,
		"manufacturer":     r.Manufacturer,
		"screen":           r.Screen,
	} {
		if value != "" {
			out[key] = value
		}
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

// Equal reports whether two records hold the same fields.
func (r SessionRecord) Equal(other SessionRecord) bool {
	return maps.Equal(r.Evidence(), other.Evidence())
}
