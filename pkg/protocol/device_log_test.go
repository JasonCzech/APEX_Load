package protocol

import (
	"fmt"
	"strings"
	"testing"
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
