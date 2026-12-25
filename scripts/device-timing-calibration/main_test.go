package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

const testWidth, testHeight = 160, 240

// picture draws the clock and a box whose right edge is at boxTo (parts of the
// width), as the frames program would hand it over.
func picture(at time.Time, boxTo float64) []byte {
	luma := bytes.Repeat([]byte{250}, testWidth*testHeight)
	for y := 60; y < 120; y++ {
		for x := range int(boxTo * testWidth) {
			luma[y*testWidth+x] = 40
		}
	}
	ms := uint32(at.UnixMilli())
	value := uint64(ms)<<8 | uint64(byte(ms^ms>>8^ms>>16^ms>>24)^clockSum)
	cell := testWidth / clockCells
	for i := range clockCells {
		bit := byte(value >> (clockCells - 1 - i) & 1 * 255)
		for y := testHeight - 3*cell; y < testHeight-2*cell; y++ {
			for x := i * cell; x < (i+1)*cell; x++ {
				luma[y*testWidth+x] = bit
			}
		}
	}
	return luma
}

// The change point of generated frames is found: a result that shows at once,
// one that slides in, one that never shows, one that another step brings, and
// a tap without a frame before.
func TestCalibrationMathOnSyntheticFrames(t *testing.T) {
	start := time.UnixMilli(1_798_100_000_000)
	const every = 20 * time.Millisecond
	at := func(ms int) time.Time { return start.Add(time.Duration(ms) * time.Millisecond) }
	// The box shows from 1,000 ms, is gone from 3,000 ms, slides in from
	// 5,000 to 5,400 ms and is gone from 6,200 ms.
	box := func(ms int) float64 {
		switch {
		case ms < 1000, ms >= 3000 && ms < 5000, ms >= 6200:
			return 0
		case ms >= 5000 && ms < 5400:
			return 0.5 * float64(ms-5000+20) / 400
		}
		return 0.5
	}
	var video bytes.Buffer
	_ = binary.Write(&video, binary.LittleEndian, [2]uint32{testWidth, testHeight})
	for i := range 400 {
		ms := i * int(every/time.Millisecond)
		_ = binary.Write(&video, binary.LittleEndian, int64(ms)*1000)
		video.Write(picture(at(ms), box(ms)))
	}
	line := func(name string, stamp, sent int, ui string) string {
		return fmt.Sprintf(`{"population":"action","action_name":%q,"timestamp":%q,"success":true,"protocol_evidence":{"device_step":{"sent_offset_ms":%d,"ui_resolution_ms":30%s}}}`+"\n",
			name, at(stamp).Format(time.RFC3339Nano), sent, ui)
	}
	rows := line("early", -500, 100, `,"ui_ms":50`) + // sent before the video starts
		line("show", 500, 90, `,"ui_ms":470`) + // sent at 590, shows 410 later
		line("hide", 2500, 100, `,"ui_ms":390`) + // sent at 2,600, 400 later
		line("slide", 4500, 100, `,"ui_ms":520`) + // sent at 4,600, 400 to 780 later
		line("moving", 5290, 100, `,"ui_ms":300`) + // sent at 5,390, as the slide ends
		line("cut", 5700, 100, `,"ui_ms":300`) + // sent at 5,800; the box goes only after the next command
		line("other", 6000, 100, "") + // a step without a region
		line("never", 6500, 100, `,"ui_ms":300`) +
		line("show", 7000, 100, "") + // not timed
		`{"population":"iteration","action_name":"show","timestamp":"` + at(0).Format(time.RFC3339Nano) + `","success":true}` + "\n"
	names := []string{"early", "show", "hide", "slide", "cut", "moving", "never"}
	regions := map[string]region{}
	for _, name := range names {
		regions[name] = region{0, 0.2, 1, 0.6}
	}
	steps, untimed, err := readSteps(strings.NewReader(rows), names)
	if err != nil || len(steps) != 9 || untimed["show"] != 1 {
		t.Fatalf("steps %v, untimed %v, %v", steps, untimed, err)
	}
	c := newCalibration(steps, untimed, names, regions)
	if err := readVideo(&video, c); err != nil {
		t.Fatal(err)
	}
	got := c.rows()
	for i, want := range []row{
		{Step: "early", Left: 1},
		{Step: "show", Samples: 1, Left: 1, VideoShown: 410, VideoStill: 410, UI: 470, Resolution: 30, Error: 60, ErrorP95: 60, ErrorLowest: 60, ErrorMost: 60},
		{Step: "hide", Samples: 1, VideoShown: 400, VideoStill: 400, UI: 390, Resolution: 30, Error: -10, ErrorP95: 10, ErrorLowest: -10, ErrorMost: -10},
		{Step: "slide", Samples: 1, VideoShown: 400, VideoStill: 780, UI: 520, Resolution: 30, Error: 120, ErrorP95: 120, ErrorLowest: 120, ErrorMost: 120},
		{Step: "cut", Left: 1},
		{Step: "moving", Left: 1},
		{Step: "never", Left: 1},
	} {
		if got[i] != want {
			t.Errorf("row %d:\n got %+v\nwant %+v", i, got[i], want)
		}
	}
	if c.unread != 0 || c.gaps[0] != 20 || c.gaps[len(c.gaps)-1] != 20 {
		t.Errorf("unread %d, gaps %v to %v", c.unread, c.gaps[0], c.gaps[len(c.gaps)-1])
	}
}

// A picture whose clock cannot be read is no time, and the clock's 49 days are
// resolved to the step's.
func TestReadClock(t *testing.T) {
	near := time.UnixMilli(420 << 32)
	for _, away := range []time.Duration{-time.Hour, -time.Millisecond, 0, time.Millisecond, time.Hour} {
		want := near.Add(away)
		if got, ok := readClock(picture(want, 0), testWidth, testHeight, near); !ok || !got.Equal(want) {
			t.Errorf("%s: %s, %t", want, got, ok)
		}
	}
	broken := picture(near, 0)
	for i := range broken {
		broken[i] = 255
	}
	if got, ok := readClock(broken, testWidth, testHeight, near); ok {
		t.Errorf("a white picture reads %s", got)
	}
}

func TestPercentile(t *testing.T) {
	values := make([]float64, 30)
	for i := range values {
		values[i] = float64(i + 1)
	}
	if p50, p95 := percentile(values, 0.5), percentile(values, 0.95); p50 != 15 || p95 != 29 {
		t.Errorf("p50 %v, p95 %v", p50, p95)
	}
	if !math.IsNaN(percentile(nil, 0.5)) {
		t.Error("no values have a percentile")
	}
}

func TestParseRegion(t *testing.T) {
	if got, err := parseRegion("0.05,0.4, 0.3,0.5"); err != nil || got != (region{0.05, 0.4, 0.3, 0.5}) {
		t.Errorf("%v, %v", got, err)
	}
	for _, text := range []string{"", "0,0,1", "0,0,2,1", "0.5,0,0.5,1", "a,0,1,1", "NaN,0,1,1"} {
		if got, err := parseRegion(text); err == nil {
			t.Errorf("%q: %v", text, got)
		}
	}
}
