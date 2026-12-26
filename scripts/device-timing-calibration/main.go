// Command device-timing-calibration compares the UI time that APEX reports for
// a step with a video of the same screen. See README.md.
package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The fixture app's clock (scripts/ios-fixture-app, -clock 1): one row of
// cells across the screen, three cells above its bottom edge.
const (
	clockCells = 40
	clockSum   = 0xA5
)

const (
	// changedPixel is how much a pixel's brightness must differ to count as
	// changed: more than what the video's compression does to a still one.
	changedPixel = 24
	// changedPart is the part of a region that must have changed for its next
	// content to show.
	changedPart = 0.01
	// movingPart is the part that must differ from the frame before for the
	// region to be moving still, and movingPixels the fewest pixels: in a small
	// region the video's compression changes one or two of a still picture.
	movingPart   = 0.001
	movingPixels = 8
	// stillBefore is how long before a step's command its region must have been
	// still, or the end of the previous animation would pass for its result.
	stillBefore = 150 * time.Millisecond
	// maxAfter is how long after a step's end the screen may go on moving.
	maxAfter = 3 * time.Second
)

// region is a part of the screen, in parts of its width and height.
type region struct{ left, top, right, bottom float64 }

// frame is one picture of the video with the wall time its clock shows.
type frame struct {
	at    time.Time
	luma  []byte
	video time.Duration
}

// step is one step of the run whose command was sent. Each ends the time in
// which the screen of the one before is looked at; only those with a region
// and a UI time are compared.
type step struct {
	name       string
	compared   bool
	sent       time.Time
	ui         time.Duration
	resolution time.Duration
}

// measured is what the video shows for a step, counted from its command.
type measured struct{ shown, still time.Duration }

// readClock reads the wall time out of a frame; near resolves the 49 days
// after which the clock starts again.
func readClock(luma []byte, width, height int, near time.Time) (time.Time, bool) {
	cell := float64(width) / clockCells
	y := int(float64(height) - 2.5*cell)
	if y < 0 || y >= height {
		return time.Time{}, false
	}
	var value uint64
	for i := range clockCells {
		value <<= 1
		if luma[y*width+int((float64(i)+0.5)*cell)] > 127 {
			value |= 1
		}
	}
	ms := uint32(value >> 8)
	if byte(ms^ms>>8^ms>>16^ms>>24)^clockSum != byte(value) {
		return time.Time{}, false
	}
	const wrap = int64(1) << 32
	full := near.UnixMilli() - near.UnixMilli()%wrap + int64(ms)
	switch away := full - near.UnixMilli(); {
	case away > wrap/2:
		full -= wrap
	case away < -wrap/2:
		full += wrap
	}
	return time.UnixMilli(full), true
}

// changed counts the region's pixels that differ between two frames, and all
// of them.
func changed(a, b []byte, width, height int, in region) (differ, all int) {
	left, right := int(in.left*float64(width)), int(in.right*float64(width))
	top, bottom := int(in.top*float64(height)), int(in.bottom*float64(height))
	for y := top; y < bottom; y++ {
		for x := left; x < right; x++ {
			if d := int(a[y*width+x]) - int(b[y*width+x]); d > changedPixel || d < -changedPixel {
				differ++
			}
		}
	}
	return differ, max(1, (right-left)*(bottom-top))
}

// measure finds when the region first showed something else than before the
// step's command, and when it then stopped changing. frames are those from
// stillBefore before the command to the next step's.
func measure(frames []frame, width, height int, in region, sent time.Time) (measured, error) {
	base := -1
	for i := range frames {
		if frames[i].at.After(sent) {
			break
		}
		base = i
	}
	if base < 0 {
		return measured{}, errors.New("no frame before the command")
	}
	moved := func(i int) bool {
		differ, all := changed(frames[i-1].luma, frames[i].luma, width, height, in)
		return float64(differ) >= max(movingPixels, movingPart*float64(all))
	}
	for i := 1; i <= base; i++ {
		if moved(i) {
			return measured{}, errors.New("the region still moved when the command was sent")
		}
	}
	before, shown := frames[base].luma, -1
	last := 0
	for i := base + 1; i < len(frames); i++ {
		if shown < 0 {
			if differ, all := changed(before, frames[i].luma, width, height, in); float64(differ) < changedPart*float64(all) {
				continue
			}
			shown = i
		}
		if moved(i) {
			last = i
		}
	}
	if shown < 0 {
		return measured{}, errors.New("the region did not change")
	}
	return measured{shown: frames[shown].at.Sub(sent), still: frames[max(shown, last)].at.Sub(sent)}, nil
}

// readSteps reads the steps out of a run's transactions.jsonl, and counts
// those of the names that have no UI time.
func readSteps(r io.Reader, names []string) ([]step, map[string]int, error) {
	var steps []step
	untimed := map[string]int{}
	lines := bufio.NewReader(r)
	for {
		line, err := lines.ReadBytes('\n')
		if len(line) > 1 {
			var row struct {
				Population string    `json:"population"`
				Timestamp  time.Time `json:"timestamp"`
				Name       string    `json:"action_name"`
				Success    bool      `json:"success"`
				Evidence   struct {
					Step struct {
						Sent       *float64 `json:"sent_offset_ms"`
						UI         *float64 `json:"ui_ms"`
						Resolution float64  `json:"ui_resolution_ms"`
					} `json:"device_step"`
				} `json:"protocol_evidence"`
			}
			if err := json.Unmarshal(line, &row); err != nil {
				return nil, nil, fmt.Errorf("transactions: %w", err)
			}
			if row.Population == "" || row.Population == "action" {
				timing, named := row.Evidence.Step, slices.Contains(names, row.Name)
				s := step{name: row.Name, compared: named && row.Success && timing.Sent != nil && timing.UI != nil}
				if s.compared {
					s.ui, s.resolution = ms(*timing.UI), ms(timing.Resolution)
				} else if named {
					untimed[row.Name]++
				}
				if timing.Sent != nil {
					s.sent = row.Timestamp.Add(ms(*timing.Sent))
					steps = append(steps, s)
				}
			}
		}
		if errors.Is(err, io.EOF) {
			slices.SortFunc(steps, func(a, b step) int { return a.sent.Compare(b.sent) })
			return steps, untimed, nil
		}
		if err != nil {
			return nil, nil, err
		}
	}
}

func ms(value float64) time.Duration { return time.Duration(value * float64(time.Millisecond)) }

// percentile is the nearest-rank percentile of sorted values.
func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return math.NaN()
	}
	return sorted[min(len(sorted)-1, max(0, int(math.Ceil(p*float64(len(sorted))))-1))]
}

// row is one line of the result, in milliseconds. An error above zero means
// that APEX reported a later time than the video shows.
type row struct {
	Step        string  `json:"step"`
	Samples     int     `json:"samples"`
	Left        int     `json:"left_out"`
	VideoShown  float64 `json:"video_shown_ms"`
	VideoStill  float64 `json:"video_still_ms"`
	UI          float64 `json:"ui_ms"`
	Resolution  float64 `json:"ui_resolution_ms"`
	Error       float64 `json:"error_median_ms"`
	ErrorP95    float64 `json:"error_p95_absolute_ms"`
	ErrorLowest float64 `json:"error_lowest_ms"`
	ErrorMost   float64 `json:"error_highest_ms"`
}

// sampleRow is one compared step in the JSON output.
type sampleRow struct {
	Step       string    `json:"step"`
	Sent       time.Time `json:"sent"`
	VideoShown float64   `json:"video_shown_ms"`
	VideoStill float64   `json:"video_still_ms"`
	UI         float64   `json:"ui_ms"`
	Resolution float64   `json:"ui_resolution_ms"`
}

// calibration gathers the samples of a run.
type calibration struct {
	steps   []step
	regions map[string]region
	names   []string
	left    map[string]int
	samples map[string][][5]float64
	// kept are the frames from stillBefore before the current step's command.
	kept          []frame
	next          int
	width, height int
	gaps          []float64
	previous      time.Time
	each          []sampleRow
	// total counts the frames from the first one with a readable clock,
	// unread those of them without one, and repeated those that show the
	// time of the one before: the app drew nothing new.
	total, unread, repeated int
	// offsets are the clock's times less the current video's own.
	offsets []int64
	why     map[string]int
}

func newCalibration(steps []step, untimed map[string]int, names []string, regions map[string]region) *calibration {
	return &calibration{steps: steps, names: names, regions: regions, left: untimed, samples: map[string][][5]float64{}, why: map[string]int{}}
}

// add takes the video's next frame. A step is measured once the frames up to
// the next step's command are there.
func (c *calibration) add(video time.Duration, luma []byte) {
	if len(c.steps) == 0 {
		return
	}
	at, ok := readClock(luma, c.width, c.height, c.steps[0].sent)
	if !ok && c.total == 0 {
		return
	}
	c.total++
	if !ok {
		c.unread++
		return
	}
	c.offsets = append(c.offsets, at.Add(-video).UnixMicro())
	if !c.previous.IsZero() && !at.After(c.previous) {
		c.repeated++
		return
	}
	if !c.previous.IsZero() {
		c.gaps = append(c.gaps, float64(at.Sub(c.previous))/1e6)
	}
	c.previous = at
	for c.next < len(c.steps) && at.After(c.end(c.next)) {
		c.finish()
	}
	if c.next == len(c.steps) {
		c.kept = nil
		return
	}
	c.kept = append(c.kept, frame{at: at, luma: luma, video: video})
	c.forget(c.steps[c.next].sent)
}

// end is until when a step's screen is looked at.
func (c *calibration) end(i int) time.Time {
	end := c.steps[i].sent.Add(c.steps[i].ui + maxAfter)
	if i+1 < len(c.steps) && c.steps[i+1].sent.Before(end) {
		end = c.steps[i+1].sent
	}
	return end
}

// forget drops the frames that a command sent then does not need: all but the
// last one that is stillBefore or more before it, and those after it.
func (c *calibration) forget(sent time.Time) {
	from := 0
	for i, f := range c.kept {
		if f.at.After(sent.Add(-stillBefore)) {
			break
		}
		from = i
	}
	c.kept = slices.Delete(c.kept, 0, from)
}

func (c *calibration) finish() {
	s := c.steps[c.next]
	c.next++
	kept := slices.Clone(c.kept)
	if c.next < len(c.steps) {
		c.forget(c.steps[c.next].sent)
	}
	if !s.compared {
		return
	}
	seen, err := measure(kept, c.width, c.height, c.regions[s.name], s.sent)
	if err != nil {
		c.left[s.name]++
		c.why[s.name+": "+err.Error()]++
		return
	}
	f := func(d time.Duration) float64 { return float64(d) / 1e6 }
	c.each = append(c.each, sampleRow{s.name, s.sent, f(seen.shown), f(seen.still), f(s.ui), f(s.resolution)})
	c.samples[s.name] = append(c.samples[s.name], [5]float64{f(seen.shown), f(seen.still), f(s.ui), f(s.resolution), f(s.ui - seen.shown)})
}

func (c *calibration) rows() []row {
	for c.next < len(c.steps) {
		c.finish()
	}
	var rows []row
	for _, name := range c.names {
		column := func(i int, of func(float64) float64) []float64 {
			var values []float64
			for _, sample := range c.samples[name] {
				values = append(values, of(sample[i]))
			}
			slices.Sort(values)
			return values
		}
		same := func(v float64) float64 { return v }
		r := row{Step: name, Samples: len(c.samples[name]), Left: c.left[name]}
		if r.Samples > 0 {
			errs := column(4, same)
			r.VideoShown, r.VideoStill = percentile(column(0, same), 0.5), percentile(column(1, same), 0.5)
			r.UI, r.Resolution = percentile(column(2, same), 0.5), percentile(column(3, same), 0.5)
			r.Error, r.ErrorP95 = percentile(errs, 0.5), percentile(column(4, math.Abs), 0.95)
			r.ErrorLowest, r.ErrorMost = errs[0], errs[len(errs)-1]
		}
		rows = append(rows, r)
	}
	return rows
}

// readVideo passes the frames that the frames program writes to add.
func readVideo(r io.Reader, c *calibration) error {
	in := bufio.NewReaderSize(r, 1<<20)
	var size [2]uint32
	if err := binary.Read(in, binary.LittleEndian, &size); err != nil {
		return fmt.Errorf("no video: %w", err)
	}
	c.width, c.height = int(size[0]), int(size[1])
	if c.width < 2*clockCells || c.height < c.width/4 || c.width > 8192 || c.height > 8192 {
		return fmt.Errorf("a picture of %d x %d cannot be read", c.width, c.height)
	}
	for {
		var at int64
		if err := binary.Read(in, binary.LittleEndian, &at); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		luma := make([]byte, c.width*c.height)
		if _, err := io.ReadFull(in, luma); err != nil {
			return fmt.Errorf("the video is cut off: %w", err)
		}
		c.add(time.Duration(at)*time.Microsecond, luma)
	}
}

// readFile adds a video's frames, and returns the wall time of its time 0 by
// the clock, empty without a readable frame.
func readFile(frames, video string, width int, c *calibration) (string, error) {
	c.offsets = nil
	reader := exec.Command(frames, video, strconv.Itoa(width)) // #nosec G204 -- a developer's own program and file
	reader.Stderr = os.Stderr
	pipe, err := reader.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := reader.Start(); err != nil {
		return "", err
	}
	readErr := readVideo(pipe, c)
	if readErr != nil {
		_ = reader.Process.Kill()
	}
	if err := reader.Wait(); err != nil && readErr == nil {
		readErr = err
	}
	if readErr != nil || len(c.offsets) == 0 {
		return "", readErr
	}
	slices.Sort(c.offsets)
	return time.UnixMicro(c.offsets[len(c.offsets)/2]).UTC().Format("2006-01-02T15:04:05.000Z"), nil
}

func parseRegion(text string) (region, error) {
	parts := strings.Split(text, ",")
	if len(parts) != 4 {
		return region{}, fmt.Errorf("region %q: want left,top,right,bottom", text)
	}
	var v [4]float64
	for i, part := range parts {
		value, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil || !(value >= 0 && value <= 1) {
			return region{}, fmt.Errorf("region %q: want parts of the screen from 0 to 1", text)
		}
		v[i] = value
	}
	if v[0] >= v[2] || v[1] >= v[3] {
		return region{}, fmt.Errorf("region %q is empty", text)
	}
	return region{v[0], v[1], v[2], v[3]}, nil
}

func run() error {
	frames := flag.String("frames", "", "the program built from frames.swift")
	var videos []string
	flag.Func("video", "a screen recording (repeat for the clips of one run, in their order)", func(path string) error {
		videos = append(videos, path)
		return nil
	})
	transactions := flag.String("transactions", "", "transactions.jsonl of the run's archive")
	asJSON := flag.Bool("json", false, "print JSON instead of a table")
	width := flag.Int("width", 410, "width in pixels the video is read at")
	var names []string
	regions := map[string]region{}
	flag.Func("step", "`name=left,top,right,bottom`: a step and where its result shows, in parts of the screen from 0 to 1 (repeat for each step)", func(text string) error {
		name, where, ok := strings.Cut(text, "=")
		if !ok || name == "" {
			return errors.New("want name=left,top,right,bottom")
		}
		in, err := parseRegion(where)
		if err != nil {
			return err
		}
		if _, dup := regions[name]; !dup {
			names = append(names, name)
		}
		regions[name] = in
		return nil
	})
	flag.Parse()
	if *frames == "" || len(videos) == 0 || *transactions == "" || len(names) == 0 {
		return errors.New("-frames, -video, -transactions and at least one -step are required; see README.md")
	}
	file, err := os.Open(*transactions)
	if err != nil {
		return err
	}
	defer file.Close()
	steps, untimed, err := readSteps(file, names)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(steps, func(s step) bool { return s.compared }) {
		return errors.New("the run has no timed step of these names")
	}
	c := newCalibration(steps, untimed, names, regions)
	var starts []string
	for _, video := range videos {
		start, err := readFile(*frames, video, *width, c)
		if err != nil {
			return fmt.Errorf("%s: %w", video, err)
		}
		starts = append(starts, start)
	}
	if len(c.gaps) == 0 {
		return fmt.Errorf("no two of the %d frames show a readable clock: start the app with -clock 1", c.total)
	}
	rows := c.rows()
	slices.Sort(c.gaps)
	interval := percentile(c.gaps, 0.5)
	for _, why := range slices.Sorted(mapKeys(c.why)) {
		fmt.Fprintf(os.Stderr, "left out %d: %s\n", c.why[why], why)
	}
	if *asJSON {
		out := json.NewEncoder(os.Stdout)
		out.SetIndent("", "  ")
		return out.Encode(map[string]any{"frames": c.total, "frames_without_time": c.unread, "frames_repeated": c.repeated, "frame_interval_ms": interval, "video_starts": starts, "steps": rows, "samples": c.each})
	}
	fmt.Printf("%d frames, %d without a readable time, %d repeated, one every %.1f ms (median)\n\n", c.total, c.unread, c.repeated, interval)
	fmt.Printf("Video starts by the clock: %s\n\n", strings.Join(starts, ", "))
	fmt.Println("| Step | Samples | Left out | Shown in the video | Still in the video | UI time | Its resolution | Error, median | Error, P95 of its size | Error, lowest to highest |")
	fmt.Println("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |")
	for _, r := range rows {
		if r.Samples == 0 {
			fmt.Printf("| %s | 0 | %d | | | | | | | |\n", r.Step, r.Left)
			continue
		}
		fmt.Printf("| %s | %d | %d | %.0f ms | %.0f ms | %.0f ms | %.0f ms | %+.0f ms | %.0f ms | %+.0f to %+.0f ms |\n",
			r.Step, r.Samples, r.Left, r.VideoShown, r.VideoStill, r.UI, r.Resolution, r.Error, r.ErrorP95, r.ErrorLowest, r.ErrorMost)
	}
	return nil
}

func mapKeys(m map[string]int) func(func(string) bool) {
	return func(yield func(string) bool) {
		for key := range m {
			if !yield(key) {
				return
			}
		}
	}
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "device-timing-calibration:", err)
		os.Exit(1)
	}
}
