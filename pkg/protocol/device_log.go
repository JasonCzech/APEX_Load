package protocol

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// ArtifactDeviceLog is the artifact kind of a device session's log (an
// Android device's logcat). Nothing keeps one yet: the bounded buffer is
// ready for MP4.3, which adds the config key and the archive storage.
const ArtifactDeviceLog = "device_log"

// MaxDeviceLogBytes bounds one device session's log (decision D-K3: 16 MiB
// per session). Past it the start and the end are kept and the middle is
// left out, with a line that says how much.
const MaxDeviceLogBytes = 16 << 20

// maxDeviceLogLineBytes bounds one log line; a longer one is cut.
const maxDeviceLogLineBytes = 16 << 10

// deviceLogMarkerReserve is room kept for the line that marks the cut.
const deviceLogMarkerReserve = 256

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
	// App is the app the session's crash detection watched.
	App       string
	StartedAt time.Time
	EndedAt   time.Time
	Head      []string
	Tail      []string
	// OmittedLines and OmittedBytes count the lines left out between Head
	// and Tail.
	OmittedLines int64
	OmittedBytes int64
}

// DeviceLogArtifactProvider hands over the logs of the device sessions a
// protocol closed (and of the one still open, which then starts a new log),
// each once.
type DeviceLogArtifactProvider interface {
	TakeDeviceLogArtifacts() []DeviceLogArtifact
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
