package deviceprovider

import (
	"crypto/sha256"
	"encoding/hex"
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

// deviceTagPrefix is hashed ahead of the udid for a device tag, so the tag
// is not the plain SHA-256 of a serial.
const deviceTagPrefix = "apexload-device-label:"

// deviceTagBytes is how much of the SHA-256 a device tag keeps: 3 bytes, 6
// hex characters (24 bits); two devices can, rarely, share one. The udid is
// not stored and a long one cannot be recovered from its tag, but one from a
// small, predictable set (emulator-5554, a wireless adb ip:port) can be
// guessed by hashing the candidates. An emulator serial is unique only on
// its host, so the first emulator on every Appium host shares a tag; a
// wireless adb serial changes port on reconnect, and the tag with it.
const deviceTagBytes = 3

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
	// from what the server reported, a missing part left out, then DeviceTag
	// when there is one, so two devices of one model and OS version (two
	// emulators of one image, two phones of one model) keep apart; with
	// none of model, platform and version reported it starts "device".
	DeviceLabel     string `json:"device_label,omitempty"`
	Platform        string `json:"platform,omitempty"`
	PlatformVersion string `json:"platform_version,omitempty"`
	Model           string `json:"model,omitempty"`
	Manufacturer    string `json:"manufacturer,omitempty"`
	Screen          string `json:"screen,omitempty"`
	// DeviceTag names one device without its serial: the first 6 hex
	// characters of SHA-256 over deviceTagPrefix and the udid the server
	// reported; empty when it reported none. See deviceTagBytes for what
	// it does and does not hide.
	DeviceTag string `json:"device_tag,omitempty"`
}

// DescribeDevice reads the device from the capabilities an Appium server
// answered with; a capability may carry the appium: prefix. The model comes
// only from deviceModel. deviceName is never read: drivers set it to the
// device serial (the adb serial on Android, often the UDID on iOS) or to a
// personal name such as "Jane's iPhone", so a server that reports no model
// leaves Model empty. The device is named by a short tag of its udid
// (DeviceTag) whenever the server reports one; the udid itself is never
// kept. Nothing missing is guessed.
func DescribeDevice(returned map[string]any) SessionRecord {
	record := SessionRecord{
		Platform:        platformLabel(capabilityString(returned, "platformName")),
		PlatformVersion: capabilityString(returned, "platformVersion"),
		Model:           capabilityString(returned, "deviceModel"),
		Manufacturer:    capabilityString(returned, "deviceManufacturer"),
		Screen:          capabilityString(returned, "deviceScreenSize"),
	}
	record.DeviceTag = deviceTag(returned)
	record.DeviceLabel = deviceLabel(record)
	return record
}

// deviceTag is the short tag of the device's udid, or empty when the server
// reported none. The deviceUDID the server resolved wins over the udid,
// which may only echo what the script asked for; a blank or "auto" value
// names no device.
func deviceTag(returned map[string]any) string {
	for _, key := range []string{"deviceUDID", "appium:deviceUDID", "udid", "appium:udid"} {
		udid, _ := returned[key].(string)
		if udid = strings.TrimSpace(udid); udid != "" && !strings.EqualFold(udid, "auto") {
			sum := sha256.Sum256([]byte(deviceTagPrefix + udid))
			return hex.EncodeToString(sum[:deviceTagBytes])
		}
	}
	return ""
}

// validDeviceTag accepts a tag as deviceTag writes it: 6 lowercase hex
// characters.
func validDeviceTag(tag string) bool {
	if len(tag) != 2*deviceTagBytes {
		return false
	}
	for _, char := range tag {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

// deviceLabel is "<model> · <platform> <version> · <tag>", from the parts
// present; "device" stands in when none of model, platform and version is.
// A long label is cut ahead of the tag, never through it.
func deviceLabel(record SessionRecord) string {
	system := strings.TrimSpace(record.Platform + " " + record.PlatformVersion)
	parts := make([]string, 0, 2)
	for _, part := range []string{record.Model, system} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "device")
	}
	label := strings.Join(parts, " · ")
	if record.DeviceTag != "" {
		suffix := " · " + record.DeviceTag
		return truncateRunes(label, maxLabelRunes-utf8.RuneCountInString(suffix)) + suffix
	}
	return truncateRunes(label, maxLabelRunes)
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
		"device_tag":       r.DeviceTag,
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
	if tag, _ := fields["device_tag"].(string); validDeviceTag(tag) {
		record.DeviceTag = tag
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

// Equal reports whether two records hold the same fields, the device tag
// included, so a renewal onto another device of the same model and OS
// version is a change.
func (r SessionRecord) Equal(other SessionRecord) bool {
	return maps.Equal(r.Evidence(), other.Evidence())
}
