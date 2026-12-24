package protocol

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// ArtifactDeviceLog is the artifact kind of a device session's log (an
// Android device's logcat), kept when config.appium.evidence.device_log is
// on (MP4.3). The protocol keeps it in a DeviceLogBuffer, the engine scrubs
// every line (engine.DeviceLogArtifactSink), and the run archive keeps it
// as a device artifact (device_log_<recording>_<seq>.txt) beside the
// session's video and screenshots, under the same editor-only download and
// retention.
const ArtifactDeviceLog = "device_log"

// MaxDeviceLogBytes bounds one device session's log (decision D-K3: 16 MiB
// per session). Past it the start and the end are kept and the middle is
// left out, with a line that says how much.
const MaxDeviceLogBytes = 16 << 20

// maxDeviceLogLineBytes bounds one log line; a longer one is cut.
const maxDeviceLogLineBytes = 16 << 10

// deviceLogMarkerReserve is room kept for the line that marks the cut.
const deviceLogMarkerReserve = 256

// DeviceLogClock is how a device log's times map to the load generator's
// clock: the device clock offset measured by bracketing one read of the
// device's time between a command's send and its answer (offset = device
// time - the command's midpoint), and the device's UTC offset, which a log
// line's local time needs. A log without a measured offset says why
// (Unavailable) and is shown without linking to the run's timeline.
type DeviceLogClock struct {
	// OffsetMs is the device clock minus the generator clock, in
	// milliseconds (nil: not measured).
	OffsetMs *int64 `json:"clock_offset_ms,omitempty"`
	// ErrorMs bounds the offset's error: half the read's round trip plus
	// half the device time's resolution.
	ErrorMs int64 `json:"clock_offset_error_ms,omitempty"`
	// RoundTripMs is the bracketing command's round trip.
	RoundTripMs int64 `json:"clock_round_trip_ms,omitempty"`
	// MeasuredAt is when the offset was measured, on the generator clock.
	MeasuredAt time.Time `json:"clock_measured_at,omitzero"`
	// DeviceUTCOffsetMinutes is the device's time zone offset when the
	// offset was measured (nil: unknown), which turns a log line's local
	// time into an instant.
	DeviceUTCOffsetMinutes *int `json:"device_utc_offset_minutes,omitempty"`
	// Source names the read that measured the offset (DeviceClockSource*).
	Source string `json:"clock_source,omitempty"`
	// Unavailable says why no offset was measured.
	Unavailable string `json:"clock_unavailable,omitempty"`
}

// The reads a device clock offset is measured with, finest first.
const (
	// DeviceClockSourceShellDate: date +%s.%N through mobile: shell (the
	// Appium server's adb_shell feature), to the nanosecond.
	DeviceClockSourceShellDate = "shell_date"
	// DeviceClockSourceDeviceTime: mobile: getDeviceTime (UiAutomator2
	// reads it with date, to the second).
	DeviceClockSourceDeviceTime = "device_time"
	// DeviceClockSourceSystemTime: the older device system_time route.
	DeviceClockSourceSystemTime = "system_time"
)

// DeviceClockSource reports a clock source a reader accepts.
func DeviceClockSource(source string) bool {
	switch source {
	case DeviceClockSourceShellDate, DeviceClockSourceDeviceTime, DeviceClockSourceSystemTime:
		return true
	}
	return false
}

// Known reports a measured offset with the device's UTC offset: what a log
// line's time needs to be placed on the generator clock.
func (c DeviceLogClock) Known() bool {
	return c.OffsetMs != nil && c.DeviceUTCOffsetMinutes != nil && !c.MeasuredAt.IsZero()
}

// DeviceLogArtifact is one device session's log as the observer read it:
// the lines it kept from the start (Head) and from the end (Tail) and what
// it left out between them. The protocol hands it over raw; the engine
// scrubs every line before the artifact leaves the virtual user
// (engine.DeviceLogArtifactSink receives only scrubbed text).
type DeviceLogArtifact struct {
	Kind        string
	DeviceLabel string
	Platform    string
	// LogType is the WebDriver log type read: logcat (Android) or syslog
	// (iOS).
	LogType string
	// App is the app the session's crash detection watched (in front when
	// the log ended); Apps are all the apps it watched, most recent first.
	App  string
	Apps []string
	// Recording names the device session (DeviceArtifact Recording) and
	// Sequence numbers its logs from 1 (a log taken while its session was
	// still open is followed by another).
	Recording string
	Sequence  int
	Clock     DeviceLogClock
	StartedAt time.Time
	EndedAt   time.Time
	Head      []string
	Tail      []string
	// OmittedLines and OmittedBytes count the lines left out between Head
	// and Tail.
	OmittedLines int64
	OmittedBytes int64
	// OmittedReason, when set, says the log was asked for but is not kept
	// (DeviceEvidenceOmitted*): the artifact carries no lines and the
	// engine only counts it.
	OmittedReason string
}

// DeviceLogArtifactProvider hands over the logs of the device sessions a
// protocol closed (and of the one still open, which then starts a new log),
// each once.
type DeviceLogArtifactProvider interface {
	TakeDeviceLogArtifacts() []DeviceLogArtifact
}

// ClosedDeviceLogArtifactProvider hands over only the logs of the device
// sessions a protocol closed (a renewal replaced them), each once, so a
// virtual user whose session is renewed many times does not hold every
// closed session's log until it ends.
type ClosedDeviceLogArtifactProvider interface {
	TakeClosedDeviceLogArtifacts() []DeviceLogArtifact
}

// DeviceLogInfo describes a kept device log in the run archive's device
// sessions (DeviceEvidenceArtifactEntry Log).
type DeviceLogInfo struct {
	Platform string   `json:"platform,omitempty"`
	LogType  string   `json:"log_type,omitempty"`
	App      string   `json:"app,omitempty"`
	Apps     []string `json:"apps,omitempty"`
	// Lines counts the file's lines, the marker lines included.
	Lines int64 `json:"lines"`
	// OmittedLines and OmittedBytes count what the size bound left out (a
	// marker line in the file says where).
	OmittedLines int64 `json:"omitted_lines,omitempty"`
	OmittedBytes int64 `json:"omitted_bytes,omitempty"`
	DeviceLogClock
}

// Bounds of a DeviceLogInfo a reader accepts.
const (
	maxDeviceLogInfoApps      = 8
	maxDeviceLogInfoTextRunes = 256
	// maxDeviceClockOffsetMs bounds a believable device clock offset
	// (ten years).
	maxDeviceClockOffsetMs = int64(10 * 366 * 24 * time.Hour / time.Millisecond)
)

// Clean returns the info with its text bounded and implausible values
// dropped, for a reader that did not write it (a distributed merge, the
// log route).
func (i DeviceLogInfo) Clean() DeviceLogInfo {
	bound := func(text string) string {
		text = strings.ToValidUTF8(strings.TrimSpace(text), "")
		if runes := []rune(text); len(runes) > maxDeviceLogInfoTextRunes {
			text = string(runes[:maxDeviceLogInfoTextRunes])
		}
		return text
	}
	out := DeviceLogInfo{Platform: bound(i.Platform), LogType: bound(i.LogType), App: bound(i.App), Lines: max(i.Lines, 0), OmittedLines: max(i.OmittedLines, 0), OmittedBytes: max(i.OmittedBytes, 0)}
	for _, app := range i.Apps {
		if app = bound(app); app != "" && len(out.Apps) < maxDeviceLogInfoApps {
			out.Apps = append(out.Apps, app)
		}
	}
	out.Unavailable = bound(i.Unavailable)
	if offset := i.OffsetMs; offset != nil && *offset >= -maxDeviceClockOffsetMs && *offset <= maxDeviceClockOffsetMs {
		value := *offset
		out.OffsetMs = &value
		out.ErrorMs = min(max(i.ErrorMs, 0), maxDeviceClockOffsetMs)
		out.RoundTripMs = min(max(i.RoundTripMs, 0), maxDeviceClockOffsetMs)
		out.MeasuredAt = i.MeasuredAt.UTC()
		if DeviceClockSource(i.Source) {
			out.Source = i.Source
		}
		if zone := i.DeviceUTCOffsetMinutes; zone != nil && *zone >= -18*60 && *zone <= 18*60 {
			value := *zone
			out.DeviceUTCOffsetMinutes = &value
		}
	}
	return out
}

// deviceLogMarkerLine matches the lines a device log's writer adds itself
// (never a device line): where the size bound left lines out, where the
// log could not be read for a while, where the device session was lost,
// and where the server's log buffer was full when it was read.
var deviceLogMarkerLine = regexp.MustCompile(`^… (?:\d+ lines \(\d+ bytes\) left out here: the device log reached its .* limit, so its start and its end are kept|the device log could not be read from \S+ to \S+; lines the device logged meanwhile may be missing|the device session was lost at \S+; lines the device logged after \S+ may be missing|the server's device log buffer was full when it was read at \S+; lines the device logged since \S+ may be missing) …$`)

// IsDeviceLogMarker reports a line the log's writer added: the size
// bound's cut, a gap in the reading (DeviceLogGapMarker), a lost session
// (DeviceLogSessionLostMarker) or a full server buffer
// (DeviceLogBufferFullMarker).
func IsDeviceLogMarker(line string) bool {
	return strings.HasPrefix(line, "… ") && deviceLogMarkerLine.MatchString(line)
}

// DeviceLogGapMarker is the line a device log gets where it could not be
// read from one moment to another (generator clock), so what the device
// logged meanwhile is missing.
func DeviceLogGapMarker(from, to time.Time) string {
	return fmt.Sprintf("… the device log could not be read from %s to %s; lines the device logged meanwhile may be missing …", from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339))
}

// DeviceLogSessionLostMarker is the last line of a device session's log
// when the session was lost: lines logged after the log's last read
// (generator clock) were not read in this session.
func DeviceLogSessionLostMarker(at, lastRead time.Time) string {
	return fmt.Sprintf("… the device session was lost at %s; lines the device logged after %s may be missing …", at.UTC().Format(time.RFC3339), lastRead.UTC().Format(time.RFC3339))
}

// DeviceLogBufferFullMarker is the line before a read that returned as
// many lines as the server's log buffer holds: lines the device logged
// since the previous read (generator clock) may have been dropped by the
// server before this read.
func DeviceLogBufferFullMarker(at, previousRead time.Time) string {
	return fmt.Sprintf("… the server's device log buffer was full when it was read at %s; lines the device logged since %s may be missing …", at.UTC().Format(time.RFC3339), previousRead.UTC().Format(time.RFC3339))
}

// DeviceLogLine is one device log line read by its platform's format:
// Android logcat threadtime ("12-20 10:26:10.403 29038 29038 E
// AndroidRuntime: FATAL EXCEPTION: main") or the iOS syslog ("Dec 20
// 10:26:10 iPhone MyApp(UIKitCore)[1234] <Error>: message"; unverified on
// real devices). A line in neither format is not Parsed: it is shown raw,
// with no level or time.
type DeviceLogLine struct {
	Parsed bool
	// Month, Day, Hour, Minute, Second and Nanos are the line's local time
	// on the device (no year and no zone: DeviceLogClock places it).
	Month, Day, Hour, Minute, Second, Nanos int
	// Level is one of V, D, I, W, E, F ("" when the line names none).
	Level   string
	PID     string
	TID     string
	Tag     string
	Process string
	Message string
}

var (
	// androidThreadtimeLine's last group is "tag: message"; the tag can
	// hold colons (WifiClientModeImpl[9154:wlan0]), so splitLogcatTag
	// splits it.
	androidThreadtimeLine = regexp.MustCompile(`^(\d\d)-(\d\d)\s+(\d\d):(\d\d):(\d\d)\.(\d{1,9})\s+(\d+)\s+(\d+)\s+([VDIWEFAS])\s+(.*:.*)$`)
	iosSyslogLine         = regexp.MustCompile(`^(Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\s+(\d{1,2})\s+(\d\d):(\d\d):(\d\d)(?:\.(\d{1,9}))?\s+\S+\s+([^\[\]<>]+?)(?:\(([^()]*)\))?\[(\d+)\](?:\s*<(\w+)>)?:\s?(.*)$`)
	syslogMonths          = map[string]int{"Jan": 1, "Feb": 2, "Mar": 3, "Apr": 4, "May": 5, "Jun": 6, "Jul": 7, "Aug": 8, "Sep": 9, "Oct": 10, "Nov": 11, "Dec": 12}
)

// iosSyslogLevel maps an iOS syslog level to the logcat letters.
func iosSyslogLevel(level string) string {
	switch strings.ToLower(level) {
	case "debug":
		return "D"
	case "info", "notice":
		return "I"
	case "warning", "warn":
		return "W"
	case "error", "err":
		return "E"
	case "fault", "critical", "crit", "alert", "emergency", "emerg":
		return "F"
	}
	return ""
}

// ParseDeviceLogLine reads a line by platform ("android", "ios"; any other
// tries both).
func ParseDeviceLogLine(line, platform string) DeviceLogLine {
	platform = strings.ToLower(strings.TrimSpace(platform))
	if platform != "ios" {
		if match := androidThreadtimeLine.FindStringSubmatch(line); match != nil {
			tag, message := splitLogcatTag(match[10])
			out := DeviceLogLine{Parsed: true, PID: match[7], TID: match[8], Level: match[9], Tag: tag, Message: message}
			out.Month, out.Day = atoiDigits(match[1]), atoiDigits(match[2])
			out.Hour, out.Minute, out.Second = atoiDigits(match[3]), atoiDigits(match[4]), atoiDigits(match[5])
			out.Nanos = fractionNanos(match[6])
			switch out.Level {
			case "A":
				out.Level = "F"
			case "S":
				out.Level = ""
			}
			return out
		}
		if platform == "android" {
			return DeviceLogLine{}
		}
	}
	if match := iosSyslogLine.FindStringSubmatch(line); match != nil {
		out := DeviceLogLine{Parsed: true, Process: strings.TrimSpace(match[7]), Tag: match[8], PID: match[9], Level: iosSyslogLevel(match[10]), Message: match[11]}
		out.Month, out.Day = syslogMonths[match[1]], atoiDigits(match[2])
		out.Hour, out.Minute, out.Second = atoiDigits(match[3]), atoiDigits(match[4]), atoiDigits(match[5])
		out.Nanos = fractionNanos(match[6])
		return out
	}
	return DeviceLogLine{}
}

// splitLogcatTag splits a threadtime line's "tag: message": logcat writes
// the tag, a colon and a space, so the tag ends at the first ": " (a tag
// may hold colons of its own, as WifiClientModeImpl[9154:wlan0] does), or
// at a colon that ends the line; a line with neither splits at its first
// colon.
func splitLogcatTag(rest string) (tag, message string) {
	if at := strings.Index(rest, ": "); at >= 0 {
		return strings.TrimSpace(rest[:at]), rest[at+2:]
	}
	if trimmed, found := strings.CutSuffix(rest, ":"); found {
		return strings.TrimSpace(trimmed), ""
	}
	tag, message, _ = strings.Cut(rest, ":")
	return strings.TrimSpace(tag), message
}

func atoiDigits(digits string) int {
	n := 0
	for _, digit := range digits {
		n = n*10 + int(digit-'0')
	}
	return n
}

// fractionNanos reads a decimal fraction of a second as nanoseconds.
func fractionNanos(fraction string) int {
	if fraction == "" {
		return 0
	}
	fraction = (fraction + "000000000")[:9]
	return atoiDigits(fraction)
}

// DeviceInstant places a parsed line's local time: in the device's zone,
// in the year that puts it nearest the device's time when the offset was
// measured (a log has no year, and a run can cross New Year). It needs a
// Known clock and a parsed line with a valid date.
func (c DeviceLogClock) DeviceInstant(line DeviceLogLine) (time.Time, bool) {
	if !c.Known() || !line.Parsed || line.Month < 1 || line.Month > 12 || line.Day < 1 || line.Day > 31 || line.Hour > 23 || line.Minute > 59 || line.Second > 60 {
		return time.Time{}, false
	}
	zone := time.FixedZone("device", *c.DeviceUTCOffsetMinutes*60)
	reference := c.MeasuredAt.Add(time.Duration(*c.OffsetMs) * time.Millisecond).In(zone)
	var best time.Time
	for year := reference.Year() - 1; year <= reference.Year()+1; year++ {
		candidate := time.Date(year, time.Month(line.Month), line.Day, line.Hour, line.Minute, line.Second, line.Nanos, zone)
		if candidate.Day() != line.Day {
			// 29 February in a year without it.
			continue
		}
		if best.IsZero() || absTimeDiff(candidate, reference) < absTimeDiff(best, reference) {
			best = candidate
		}
	}
	return best, !best.IsZero()
}

// GeneratorTime is a device instant on the load generator's clock.
func (c DeviceLogClock) GeneratorTime(device time.Time) time.Time {
	if c.OffsetMs == nil {
		return device
	}
	return device.Add(-time.Duration(*c.OffsetMs) * time.Millisecond)
}

func absTimeDiff(a, b time.Time) time.Duration {
	if d := a.Sub(b); d >= 0 {
		return d
	}
	return b.Sub(a)
}

// DeviceLogBuffer keeps a log within a byte bound: lines from the start
// until half the bound is used, then the latest lines in the rest. Lines
// that fall out of the end's window are counted, not kept.
type DeviceLogBuffer struct {
	limit     int
	head      []string
	headBytes int
	headFull  bool
	tail      []string
	tailStart int
	tailBytes int
	omitted   int64
	omittedB  int64
}

// NewDeviceLogBuffer returns a buffer that keeps at most limit bytes
// (MaxDeviceLogBytes when limit is 0 or less).
func NewDeviceLogBuffer(limit int) *DeviceLogBuffer {
	if limit <= 0 {
		limit = MaxDeviceLogBytes
	}
	return &DeviceLogBuffer{limit: max(limit, 2*deviceLogMarkerReserve)}
}

func deviceLogLineSize(line string) int { return len(line) + 1 }

// boundDeviceLogLine cuts a line at maxDeviceLogLineBytes, on a rune start.
func boundDeviceLogLine(line string) string {
	line = strings.TrimRight(line, "\r\n")
	if len(line) <= maxDeviceLogLineBytes {
		return line
	}
	cut := maxDeviceLogLineBytes
	for cut > 0 && !utf8.RuneStart(line[cut]) {
		cut--
	}
	return line[:cut] + " …"
}

// Add appends one line.
func (b *DeviceLogBuffer) Add(line string) {
	if b == nil {
		return
	}
	line = boundDeviceLogLine(line)
	size := deviceLogLineSize(line)
	headLimit := (b.limit - deviceLogMarkerReserve) / 2
	if !b.headFull {
		if b.headBytes+size <= headLimit {
			b.head = append(b.head, line)
			b.headBytes += size
			return
		}
		b.headFull = true
	}
	tailLimit := b.limit - deviceLogMarkerReserve - headLimit
	b.tail = append(b.tail, line)
	b.tailBytes += size
	for b.tailBytes > tailLimit && b.tailStart < len(b.tail) {
		dropped := b.tail[b.tailStart]
		b.tail[b.tailStart] = ""
		b.tailStart++
		b.tailBytes -= deviceLogLineSize(dropped)
		b.omitted++
		b.omittedB += int64(deviceLogLineSize(dropped))
	}
	if b.tailStart > 1024 && b.tailStart*2 > len(b.tail) {
		b.tail = append([]string(nil), b.tail[b.tailStart:]...)
		b.tailStart = 0
	}
}

// Len is how many lines the buffer holds.
func (b *DeviceLogBuffer) Len() int {
	if b == nil {
		return 0
	}
	return len(b.head) + len(b.tail) - b.tailStart
}

// Take returns what the buffer holds (the start, the end and what was left
// out between them) and empties it.
func (b *DeviceLogBuffer) Take() (head, tail []string, omittedLines, omittedBytes int64) {
	if b == nil {
		return nil, nil, 0, 0
	}
	head, tail = b.head, append([]string(nil), b.tail[b.tailStart:]...)
	omittedLines, omittedBytes = b.omitted, b.omittedB
	*b = DeviceLogBuffer{limit: b.limit}
	return head, tail, omittedLines, omittedBytes
}

// ComposeDeviceLog writes a log's text from its start and end: the start's
// lines, a line saying what was left out when anything was, then the end's
// lines, within limit bytes (MaxDeviceLogBytes when limit is 0 or less).
// Lines that no longer fit (scrubbing can lengthen a line) are cut from the
// end of the start and the start of the end, and counted with the rest. It
// returns the text and the lines and bytes left out in all.
func ComposeDeviceLog(head, tail []string, omittedLines, omittedBytes int64, limit int) ([]byte, int64, int64) {
	if limit <= 0 {
		limit = MaxDeviceLogBytes
	}
	budget := max(limit-deviceLogMarkerReserve, 0)
	size := func(lines []string) int {
		total := 0
		for _, line := range lines {
			total += deviceLogLineSize(boundDeviceLogLine(line))
		}
		return total
	}
	headBytes, tailBytes := size(head), size(tail)
	for headBytes+tailBytes > budget && (len(head) > 0 || len(tail) > 0) {
		// Cut from the larger side, so both the start and the end stay.
		if len(head) > 0 && (headBytes >= tailBytes || len(tail) == 0) {
			dropped := deviceLogLineSize(boundDeviceLogLine(head[len(head)-1]))
			head = head[:len(head)-1]
			headBytes -= dropped
			omittedLines++
			omittedBytes += int64(dropped)
			continue
		}
		dropped := deviceLogLineSize(boundDeviceLogLine(tail[0]))
		tail = tail[1:]
		tailBytes -= dropped
		omittedLines++
		omittedBytes += int64(dropped)
	}
	var out strings.Builder
	out.Grow(headBytes + tailBytes + deviceLogMarkerReserve)
	for _, line := range head {
		out.WriteString(boundDeviceLogLine(line))
		out.WriteByte('\n')
	}
	if omittedLines > 0 {
		bound := fmt.Sprintf("%d bytes", limit)
		if limit%(1<<20) == 0 {
			bound = fmt.Sprintf("%d MiB", limit>>20)
		}
		fmt.Fprintf(&out, "… %d lines (%d bytes) left out here: the device log reached its %s limit, so its start and its end are kept …\n", omittedLines, omittedBytes, bound)
	}
	for _, line := range tail {
		out.WriteString(boundDeviceLogLine(line))
		out.WriteByte('\n')
	}
	return []byte(out.String()), omittedLines, omittedBytes
}
