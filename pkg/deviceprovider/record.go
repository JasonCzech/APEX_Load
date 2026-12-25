package deviceprovider

import (
	"fmt"
	"maps"
	"net/url"
	"regexp"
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

// VideoCleanUpPrefix begins every VideoCleanUp of a session record; the run
// report puts those notes before a device's other ones.
const VideoCleanUpPrefix = "video lost, clean-up needed on the iPad: "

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
	// none of model, platform and version reported it starts "device". What
	// an iOS device answers later (Model, PlatformVersion) does not change it.
	DeviceLabel     string `json:"device_label,omitempty"`
	Platform        string `json:"platform,omitempty"`
	PlatformVersion string `json:"platform_version,omitempty"`
	Model           string `json:"model,omitempty"`
	Manufacturer    string `json:"manufacturer,omitempty"`
	Screen          string `json:"screen,omitempty"`
	// AppPackage is the app the device metrics describe, and AppPackageFrom
	// where it came from: "capabilities" (appium:appPackage), "app_id"
	// (config.appium.app.id) or "current_package" (the app in front when the session opened).
	AppPackage     string `json:"app_package,omitempty"`
	AppPackageFrom string `json:"app_package_from,omitempty"`
	// AppID, AppVersion and AppBuild name the build of the app the session
	// opened, and AppSource where the version and build came from
	// (AppSource*). A session that names no app has none of them.
	AppID      string `json:"app_id,omitempty"`
	AppVersion string `json:"app_version,omitempty"`
	AppBuild   string `json:"app_build,omitempty"`
	AppSource  string `json:"app_source,omitempty"`
	// MetricSources says, for each device metric, which source the sampler
	// kept, or why the metric is unavailable (nil: metrics off).
	MetricSources map[string]MetricSource `json:"metric_sources,omitempty"`
	// CrashWatchApp is the app crash detection watches (its process name
	// must match) and CrashWatchFrom where it came from (capability,
	// app_id, script_step, opened_app, sampler, app_in_front); CrashWatchReason
	// says why no app is watched, or on iOS why CrashWatchApp's crashes would
	// not be noticed. CrashLogSource is the WebDriver log read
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
	// FreezeCheckUnavailable says, for an iOS script that asked for the
	// freeze check, why zero not-responding events is not measured: the first
	// cause the session's virtual user met, as one fixed sentence.
	FreezeCheckUnavailable string `json:"freeze_check_unavailable,omitempty"`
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
	// VideoRecordings counts the recordings an iPad on its own Appium server
	// started in the session, so that files found on it can be explained.
	// VideoCleanUp says that one was lost and may still be on it, and why.
	VideoRecordings int    `json:"video_recordings,omitempty"`
	VideoCleanUp    string `json:"video_cleanup,omitempty"`
	// DeviceTag names one device without its serial: the first 6 hex
	// characters of SHA-256 over deviceTagPrefix and the udid the server
	// reported; empty when it reported none. See deviceTagBytes for what
	// it does and does not hide.
	DeviceTag string `json:"device_tag,omitempty"`
	// DeviceIndex is the 1-based position of the session's entry in
	// config.appium.devices and DeviceCount the list's length; both are 0
	// for a session of a script without a list.
	DeviceIndex int `json:"device_index,omitempty"`
	DeviceCount int `json:"device_count,omitempty"`
	// DeviceEmulator says, for a session of a list with more than one entry,
	// that the udid behind DeviceTag is an emulator's serial. That is unique
	// only on its host, so the label ends in the entry's position too.
	DeviceEmulator bool `json:"device_emulator,omitempty"`
	// DeviceKind says whether an iOS session ran on a real device or a
	// simulator (DeviceKind*). Like the fields below it is empty, which is
	// unknown, for Android, a device cloud and an older generator.
	DeviceKind DeviceKind `json:"device_kind,omitempty"`
	// WindowSize is the size of the iOS session's window in points
	// ("820x1180"), and Orientation "portrait" or "landscape", both as the
	// session opened.
	WindowSize  string `json:"window_size,omitempty"`
	Orientation string `json:"orientation,omitempty"`
	// ThermalStart and ThermalEnd are the device's thermal state ("nominal",
	// "fair", "serious" or "critical") at the start and the end of its
	// virtual user. After a renewal on the same device the first known start
	// stays, unless the device was serious or critical, and hotter, at the
	// renewal. A session that was lost has no end reading.
	ThermalStart string `json:"thermal_start,omitempty"`
	ThermalEnd   string `json:"thermal_end,omitempty"`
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
	record.DeviceTag = DeviceTag(ReportedUDID(returned))
	record.DeviceLabel = deviceLabel(record)
	return record
}

// WithDeviceOf fills in the model and OS version from another session's
// record when both ran on the same device (one device tag). A server that
// names no device udid gives no tag, so nothing says the device is the same.
func (r SessionRecord) WithDeviceOf(other SessionRecord) SessionRecord {
	if r.DeviceTag == "" || r.DeviceTag != other.DeviceTag {
		return r
	}
	return r.fillDevice(other.Model, other.PlatformVersion)
}

// WithDeviceEntry says which entry of the device list the session opened,
// and relabels the device. The record's device is what the server returned:
// nothing of the entry but its position is kept.
func (r SessionRecord) WithDeviceEntry(entry DeviceEntry, returned map[string]any) SessionRecord {
	if entry.Index > 0 {
		r.DeviceIndex, r.DeviceCount = entry.Index, entry.Count
		r.DeviceEmulator = entry.Count > 1 && IsEmulatorSerial(ReportedUDID(returned))
		r.DeviceLabel = deviceLabel(r)
	}
	return r
}

// fillDevice sets the device model and OS version from the provider's API
// where the session's own answer named none, and relabels the device.
func (r SessionRecord) fillDevice(model, platformVersion string) SessionRecord {
	if r.Model == "" {
		r.Model = cleanField(model)
	}
	if r.PlatformVersion == "" {
		r.PlatformVersion = cleanField(platformVersion)
	}
	r.DeviceLabel = deviceLabel(r)
	return r
}

// providerDashboardURL keeps a provider's session link when it is https on
// the provider's own domain, without its query and fragment, which may hold
// an access token.
func providerDashboardURL(raw, domain string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.User != nil {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if host != domain && !strings.HasSuffix(host, "."+domain) {
		return ""
	}
	parsed.RawQuery, parsed.Fragment, parsed.RawFragment, parsed.ForceQuery = "", "", "", false
	if link := parsed.String(); safeDashboardURL(link) {
		return link
	}
	return ""
}

// ReportedUDIDs are the udids in the capabilities a server answered with.
// The deviceUDID it resolved comes before the udid, which may only echo what
// the script asked for; a blank or "auto" value names no device.
func ReportedUDIDs(returned map[string]any) []string {
	var udids []string
	for _, key := range []string{"deviceUDID", "appium:deviceUDID", "udid", "appium:udid"} {
		if udid, _ := returned[key].(string); DeviceTag(udid) != "" {
			udids = append(udids, strings.TrimSpace(udid))
		}
	}
	return udids
}

// ReportedUDID is the udid of the device a session got, or empty when the
// server reported none.
func ReportedUDID(returned map[string]any) string {
	if udids := ReportedUDIDs(returned); len(udids) > 0 {
		return udids[0]
	}
	return ""
}

var emulatorSerial = regexp.MustCompile(`^emulator-[0-9]+$`)

// IsEmulatorSerial reports the serial adb gives an Android emulator, such as
// emulator-5554: the first one on every host has the same.
func IsEmulatorSerial(udid string) bool {
	return emulatorSerial.MatchString(strings.TrimSpace(udid))
}

// validDeviceTag accepts a tag as DeviceTag writes it: 6 lowercase hex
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
// Without a tag that is the device's alone (none, or an emulator's), a
// session of a device list with more than one entry ends in its entry's
// position, "#2": two devices of one model would else share one label. A long
// label is cut ahead of its end, never through it.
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
	suffix := labelSuffix(record)
	return truncateRunes(label, maxLabelRunes-utf8.RuneCountInString(suffix)) + suffix
}

// labelSuffix is the end of a device label that tells one device from
// another: its tag, and its entry's position where the tag does not.
func labelSuffix(record SessionRecord) string {
	suffix := ""
	if record.DeviceTag != "" {
		suffix = " · " + record.DeviceTag
	}
	if record.DeviceCount > 1 && (record.DeviceTag == "" || record.DeviceEmulator) {
		suffix += fmt.Sprintf(" · #%d", record.DeviceIndex)
	}
	return suffix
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
		"freeze_check_unavailable": r.FreezeCheckUnavailable,
		"app_package":              r.AppPackage,
		"app_package_from":         r.AppPackageFrom,
		"app_id":                   r.AppID,
		"app_version":              r.AppVersion,
		"app_build":                r.AppBuild,
		"app_source":               r.AppSource,
		"provider_ref":             r.ProviderRef,
		"dashboard_url":            r.DashboardURL,
		"device_label":             r.DeviceLabel,
		"platform":                 r.Platform,
		"platform_version":         r.PlatformVersion,
		"model":                    r.Model,
		"manufacturer":             r.Manufacturer,
		"screen":                   r.Screen,
		"crash_watch_app":          r.CrashWatchApp,
		"crash_watch_from":         r.CrashWatchFrom,
		"crash_watch_reason":       r.CrashWatchReason,
		"crash_watch_apps":         r.CrashWatchApps,
		"crash_log_recovered":      r.CrashLogRecovered,
		"crash_log_source":         r.CrashLogSource,
		"crash_log_unavailable":    r.CrashLogUnavailable,
		"pixels_withheld":          r.PixelsWithheld,
		"pixels_kept_despite":      r.PixelsKeptAfterSecret,
		"video_unavailable":        r.VideoUnavailable,
		"video_cleanup":            r.VideoCleanUp,
		"device_tag":               r.DeviceTag,
		"device_kind":              string(r.DeviceKind),
		"window_size":              r.WindowSize,
		"orientation":              r.Orientation,
		"thermal_start":            r.ThermalStart,
		"thermal_end":              r.ThermalEnd,
	} {
		if value != "" {
			out[key] = value
		}
	}
	if r.VideoRecordings > 0 {
		out["video_recordings"] = r.VideoRecordings
	}
	if r.KeepPixelsAfterSecret {
		out["pixels_opt_in"] = true
	}
	if r.DeviceIndex > 0 {
		out["device_index"], out["device_count"] = r.DeviceIndex, r.DeviceCount
		if r.DeviceEmulator {
			out["device_emulator"] = true
		}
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
		DeviceKind:      deviceKind(read("device_kind")),
		WindowSize:      windowSize(read("window_size")),
		Orientation:     orientation(read("orientation")),
		ThermalStart:    thermalState(read("thermal_start")),
		ThermalEnd:      thermalState(read("thermal_end")),
	}
	if id, _ := fields["app_id"].(string); id != "" {
		record.AppID = cleanFieldTo(id, MaxAppIDRunes)
	}
	if record.AppSource = appSource(read("app_source")); record.AppSource != "" {
		record.AppVersion, record.AppBuild = read("app_version"), read("app_build")
	}
	record.PixelsKeptAfterSecret = read("pixels_kept_despite")
	record.KeepPixelsAfterSecret, _ = fields["pixels_opt_in"].(bool)
	if text, _ := fields["crash_log_unavailable"].(string); text != "" {
		record.CrashLogUnavailable = cleanFieldTo(text, maxReasonRunes)
	}
	if text, _ := fields["freeze_check_unavailable"].(string); text != "" {
		record.FreezeCheckUnavailable = cleanFieldTo(text, maxReasonRunes)
	}
	if text, _ := fields["video_unavailable"].(string); text != "" {
		record.VideoUnavailable = cleanFieldTo(text, maxReasonRunes)
	}
	if text, _ := fields["video_cleanup"].(string); text != "" {
		record.VideoCleanUp = cleanFieldTo(text, maxReasonRunes)
	}
	if count, ok := wholeNumber(fields["video_recordings"]); ok && count > 0 {
		record.VideoRecordings = count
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
	if tag, _ := fields["device_tag"].(string); validDeviceTag(tag) {
		record.DeviceTag = tag
	}
	if index, count, ok := entryPosition(fields["device_index"], fields["device_count"]); ok {
		record.DeviceIndex, record.DeviceCount = index, count
		record.DeviceEmulator, _ = fields["device_emulator"].(bool)
	}
	record.DeviceLabel = deviceLabel(record)
	if label, _ := fields["device_label"].(string); record.DeviceKind != "" {
		record.DeviceLabel = labelFromEvidence(record, label)
	}
	return record, true
}

// labelFromEvidence is the label an iOS record was sent with, which its own
// fields do not give: they hold what the device answered after it was named.
// One that does not end as this record's label does is not taken.
func labelFromEvidence(record SessionRecord, sent string) string {
	sent = cleanFieldTo(sent, maxLabelRunes)
	if suffix := labelSuffix(record); sent != "" && strings.HasSuffix(sent, suffix) && len(sent) > len(suffix) {
		return sent
	}
	return record.DeviceLabel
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

// Equal reports whether two records hold the same fields, the device tag
// included, so a renewal onto another device of the same model and OS
// version is a change.
func (r SessionRecord) Equal(other SessionRecord) bool {
	flat := func(record SessionRecord) map[string]any {
		evidence := record.Evidence()
		delete(evidence, "metric_sources")
		return evidence
	}
	return maps.Equal(flat(r), flat(other)) && maps.Equal(r.MetricSources, other.MetricSources)
}
