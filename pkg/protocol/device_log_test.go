package protocol

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestDeviceLogCapKeepsHeadAndTail(t *testing.T) {
	const limit = 4096
	buffer := NewDeviceLogBuffer(limit)
	const lines = 1000
	for i := range lines {
		buffer.Add(fmt.Sprintf("12-20 10:26:%02d.000 100 100 I Synthetic: line %04d", i%60, i))
	}
	head, tail, omittedLines, omittedBytes := buffer.Take()
	if len(head) == 0 || len(tail) == 0 || omittedLines == 0 || omittedBytes == 0 {
		t.Fatalf("head %d, tail %d, omitted %d/%d", len(head), len(tail), omittedLines, omittedBytes)
	}
	if !strings.HasSuffix(head[0], "line 0000") || !strings.HasSuffix(tail[len(tail)-1], fmt.Sprintf("line %04d", lines-1)) {
		t.Fatalf("first %q, last %q", head[0], tail[len(tail)-1])
	}
	if int64(len(head)+len(tail))+omittedLines != lines {
		t.Fatalf("%d + %d + %d lines of %d", len(head), len(tail), omittedLines, lines)
	}
	// The kept lines are contiguous at each end.
	if !strings.HasSuffix(tail[0], fmt.Sprintf("line %04d", len(head)+int(omittedLines))) {
		t.Fatalf("tail starts at %q", tail[0])
	}
	text, composedLines, _ := ComposeDeviceLog(head, tail, omittedLines, omittedBytes, limit)
	if len(text) > limit || composedLines != omittedLines {
		t.Fatalf("%d bytes of %d, %d lines left out", len(text), limit, composedLines)
	}
	if !strings.Contains(string(text), fmt.Sprintf("… %d lines (%d bytes) left out here: the device log reached its 4096 bytes limit", omittedLines, omittedBytes)) {
		t.Fatalf("no marker in %q", text)
	}
	// Lines grown by scrubbing are cut again, from the middle.
	grown := make([]string, len(head))
	for i, line := range head {
		grown[i] = line + strings.Repeat("x", 40)
	}
	text, composedLines, _ = ComposeDeviceLog(grown, tail, omittedLines, omittedBytes, limit)
	if len(text) > limit || composedLines <= omittedLines || !strings.HasPrefix(string(text), grown[0]) || !strings.HasSuffix(string(text), tail[len(tail)-1]+"\n") {
		t.Fatalf("re-bounded: %d bytes, %d lines left out", len(text), composedLines)
	}
	// A log within the bound has no marker.
	small := NewDeviceLogBuffer(limit)
	small.Add("one")
	small.Add("two")
	head, tail, omittedLines, omittedBytes = small.Take()
	if text, _, _ := ComposeDeviceLog(head, tail, omittedLines, omittedBytes, limit); string(text) != "one\ntwo\n" {
		t.Fatalf("small log %q", text)
	}
	// The default bound is 16 MiB, and a long line is cut.
	if NewDeviceLogBuffer(0).limit != MaxDeviceLogBytes || MaxDeviceLogBytes != 16<<20 {
		t.Fatal("default bound")
	}
	long := NewDeviceLogBuffer(0)
	long.Add(strings.Repeat("y", 2*maxDeviceLogLineBytes))
	if head, _, _, _ := long.Take(); len(head) != 1 || len(head[0]) > maxDeviceLogLineBytes+8 {
		t.Fatalf("long line kept at %d bytes", len(head[0]))
	}
}

func TestParseDeviceLogLinePerPlatform(t *testing.T) {
	android := ParseDeviceLogLine("12-20 10:26:01.123  4321  4330 E AndroidRuntime: FATAL EXCEPTION: main", "Android")
	if !android.Parsed || android.Month != 12 || android.Day != 20 || android.Hour != 10 || android.Second != 1 || android.Nanos != 123_000_000 ||
		android.PID != "4321" || android.TID != "4330" || android.Level != "E" || android.Tag != "AndroidRuntime" || android.Message != "FATAL EXCEPTION: main" {
		t.Fatalf("android = %+v", android)
	}
	// Assert reads as fatal; silent as no level.
	if line := ParseDeviceLogLine("01-02 03:04:05.000 1 2 A libc: abort", "android"); line.Level != "F" {
		t.Fatalf("assert level = %q", line.Level)
	}
	ios := ParseDeviceLogLine("Dec 20 10:26:01.5 iPhone SpringBoard(FrontBoard)[57] <Error>: scene failed", "iOS")
	if !ios.Parsed || ios.Month != 12 || ios.Day != 20 || ios.Nanos != 500_000_000 || ios.Process != "SpringBoard" || ios.Tag != "FrontBoard" ||
		ios.PID != "57" || ios.Level != "E" || ios.Message != "scene failed" {
		t.Fatalf("ios = %+v", ios)
	}
	if line := ParseDeviceLogLine("Dec  2 09:00:00 iPhone MyApp[812] <Notice>: hello", "iOS"); !line.Parsed || line.Level != "I" || line.Process != "MyApp" || line.Day != 2 {
		t.Fatalf("ios notice = %+v", line)
	}
	// A tag may hold colons: it ends at the first ": " (lab, Android 16).
	if line := ParseDeviceLogLine("12-22 10:31:07.412  1542  2210 D WifiClientModeImpl[9154:wlan0]: updateLink…", "android"); !line.Parsed ||
		line.Tag != "WifiClientModeImpl[9154:wlan0]" || line.Message != "updateLink…" || line.Level != "D" {
		t.Fatalf("a tag with a colon = %+v", line)
	}
	for raw, want := range map[string][2]string{
		"12-22 10:31:07.412 1 2 I Tag:":           {"Tag", ""},
		"12-22 10:31:07.412 1 2 I Tag:no space":   {"Tag", "no space"},
		"12-22 10:31:07.412 1 2 I Tag : spaced":   {"Tag", "spaced"},
		"12-22 10:31:07.412 1 2 I Tag: a: b: c":   {"Tag", "a: b: c"},
		"12-22 10:31:07.412 1 2 I a:b:c: message": {"a:b:c", "message"},
	} {
		if line := ParseDeviceLogLine(raw, "android"); !line.Parsed || line.Tag != want[0] || line.Message != want[1] {
			t.Errorf("%q = tag %q message %q", raw, line.Tag, line.Message)
		}
	}
	if line := ParseDeviceLogLine("12-22 10:31:07.412 1 2 I no colon at all", "android"); line.Parsed {
		t.Fatalf("a line with no tag parsed: %+v", line)
	}
	// A platform not named tries both formats.
	if line := ParseDeviceLogLine("12-20 10:26:01.123 1 1 W Tag: m", ""); !line.Parsed || line.Level != "W" {
		t.Fatalf("unnamed platform = %+v", line)
	}
	for _, raw := range []string{"", "--------- beginning of crash", "\tat com.example.Main.run(Main.java:10)", strings.Repeat("x", 20000), "99-99 99:99:99.000 1 1 I T: m"} {
		line := ParseDeviceLogLine(raw, "Android")
		if line.Parsed {
			if _, ok := (DeviceLogClock{}).DeviceInstant(line); ok {
				t.Fatalf("%q placed without a clock", raw)
			}
		}
		if raw != "99-99 99:99:99.000 1 1 I T: m" && line.Parsed {
			t.Fatalf("%q parsed as %+v", raw, line)
		}
	}
}

func TestDeviceLogClockPlacesLinesOnTheGeneratorClock(t *testing.T) {
	offset, zone := int64(1500), -300 // device 1.5 s ahead, UTC-5
	measured := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	clock := DeviceLogClock{OffsetMs: &offset, DeviceUTCOffsetMinutes: &zone, MeasuredAt: measured}
	line := ParseDeviceLogLine("12-20 10:00:03.500 1 1 I T: m", "Android")
	device, ok := clock.DeviceInstant(line)
	if !ok || !device.Equal(time.Date(2026, 12, 20, 15, 0, 3, 500_000_000, time.UTC)) {
		t.Fatalf("device instant = %v %v", device, ok)
	}
	if at := clock.GeneratorTime(device); !at.Equal(time.Date(2026, 12, 20, 15, 0, 2, 0, time.UTC)) {
		t.Fatalf("generator time = %v", at)
	}
	// A run across New Year: a line of 31 December is last year's.
	newYear := DeviceLogClock{OffsetMs: &offset, DeviceUTCOffsetMinutes: &zone, MeasuredAt: time.Date(2027, 1, 1, 5, 0, 30, 0, time.UTC)}
	if device, ok := newYear.DeviceInstant(ParseDeviceLogLine("12-31 23:59:59.000 1 1 I T: m", "Android")); !ok || device.Year() != 2026 {
		t.Fatalf("new year = %v %v", device, ok)
	}
	// 29 February is placed only in a leap year.
	leap := DeviceLogClock{OffsetMs: &offset, DeviceUTCOffsetMinutes: &zone, MeasuredAt: time.Date(2028, 2, 29, 12, 0, 0, 0, time.UTC)}
	if device, ok := leap.DeviceInstant(ParseDeviceLogLine("02-29 07:00:00.000 1 1 I T: m", "Android")); !ok || device.Year() != 2028 {
		t.Fatalf("leap day = %v %v", device, ok)
	}
	// No offset, or no zone: nothing is placed.
	for _, unknown := range []DeviceLogClock{{DeviceUTCOffsetMinutes: &zone, MeasuredAt: measured}, {OffsetMs: &offset, MeasuredAt: measured}, {Unavailable: "no device time"}} {
		if _, ok := unknown.DeviceInstant(line); ok || unknown.Known() {
			t.Fatalf("%+v placed a line", unknown)
		}
	}
}

func TestDeviceLogMarkersAndInfoBounds(t *testing.T) {
	text, _, _ := ComposeDeviceLog([]string{"a"}, []string{"b"}, 5, 50, 4096)
	marker := strings.Split(string(text), "\n")[1]
	if !IsDeviceLogMarker(marker) {
		t.Fatalf("cut marker %q not recognised", marker)
	}
	gap := DeviceLogGapMarker(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC), time.Date(2026, 12, 20, 10, 1, 0, 0, time.UTC))
	if !IsDeviceLogMarker(gap) || IsDeviceLogMarker("12-20 10:00:00.000 1 1 I T: "+gap) || IsDeviceLogMarker("… anything else …") {
		t.Fatalf("gap marker %q", gap)
	}
	far, zone := int64(20*365*24*3600*1000), 24*60
	apps := make([]string, 20)
	for i := range apps {
		apps[i] = fmt.Sprintf("com.example.app%d", i)
	}
	info := DeviceLogInfo{Platform: strings.Repeat("p", 400), Apps: apps, DeviceLogClock: DeviceLogClock{OffsetMs: &far, DeviceUTCOffsetMinutes: &zone, MeasuredAt: time.Now()}}.Clean()
	if len([]rune(info.Platform)) > 256 || len(info.Apps) > 8 || info.OffsetMs != nil || info.DeviceUTCOffsetMinutes != nil {
		t.Fatalf("cleaned info = %+v", info)
	}
	near := int64(1500)
	if kept := (DeviceLogInfo{DeviceLogClock: DeviceLogClock{OffsetMs: &near, Source: DeviceClockSourceShellDate}}).Clean(); kept.Source != DeviceClockSourceShellDate {
		t.Fatalf("a known clock source was dropped: %+v", kept)
	}
	if forged := (DeviceLogInfo{DeviceLogClock: DeviceLogClock{OffsetMs: &near, Source: "<script>"}}).Clean(); forged.Source != "" {
		t.Fatalf("an unknown clock source was kept: %+v", forged)
	}
}

// Each marker the writer adds is recognised; a device line quoting one is
// no marker.
func TestDeviceLogMarkerKinds(t *testing.T) {
	from, to := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC), time.Date(2026, 12, 20, 10, 5, 0, 0, time.UTC)
	for _, line := range []string{DeviceLogGapMarker(from, to), DeviceLogSessionLostMarker(to, from), DeviceLogBufferFullMarker(to, from)} {
		if !IsDeviceLogMarker(line) || !strings.Contains(line, from.Format(time.RFC3339)) {
			t.Fatalf("%q is no marker", line)
		}
		if IsDeviceLogMarker("12-20 10:00:00.000 1 1 I T: " + line) {
			t.Fatalf("a quoted %q was taken for a marker", line)
		}
	}
}
