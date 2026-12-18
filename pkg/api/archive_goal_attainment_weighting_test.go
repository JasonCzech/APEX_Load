package api

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
	"time"
)

// A run's last interval can be a few milliseconds long, with a rate over
// those milliseconds far above the run's. It must weigh what it covers: a
// 5 s run averaging 58.1 of 60 TPS is on target, not at 74.9 and over.
func TestGoalAttainmentWeighsIntervalsByTheirLength(t *testing.T) {
	start := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	var summaries []IntervalSummaryRecord
	for second := 1; second <= 5; second++ {
		summaries = append(summaries, IntervalSummaryRecord{
			Timestamp: start.Add(time.Duration(second) * time.Second), TPS: 58.1, TargetTPS: 60, SampleWindowSeconds: 1,
			Groups: map[string]*GroupLiveMetrics{"shop": {TPS: 58.1, TargetTPS: 60}},
		})
	}
	summaries = append(summaries, IntervalSummaryRecord{
		Timestamp: start.Add(5030 * time.Millisecond), TPS: 159, TargetTPS: 60, SampleWindowSeconds: 0.03,
		Groups: map[string]*GroupLiveMetrics{"shop": {TPS: 159, TargetTPS: 60}},
	})
	attainment := buildRunArchiveGoalAttainment(summaries, nil)
	if attainment == nil {
		t.Fatal("no attainment")
	}
	want := (58.1*5 + 159*0.03) / 5.03
	if math.Abs(attainment.AchievedAverageTPS-want) > 1e-9 || math.Abs(attainment.TargetAverageTPS-60) > 1e-9 {
		t.Fatalf("achieved %v of %v, want %v of 60", attainment.AchievedAverageTPS, attainment.TargetAverageTPS, want)
	}
	if attainment.Windows != 1 || attainment.WithinWindows != 1 || attainment.OverWindows != 0 {
		t.Fatalf("windows = %+v, want one window on target", attainment)
	}
	shop := attainment.ByGroup["shop"]
	if math.Abs(shop.AchievedAverageTPS-want) > 1e-9 || shop.WithinWindows != 1 || shop.OverWindows != 0 {
		t.Fatalf("shop = %+v, want %v on target", shop, want)
	}
}

// An archive written before intervals recorded their window weighs its
// evenly spaced intervals the same as each other, as it always did, and an
// interval that came early weighs only the time it can cover.
func TestGoalAttainmentWeighsIntervalsWithoutAWindow(t *testing.T) {
	start := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	var summaries []IntervalSummaryRecord
	for second := 0; second < 8; second++ {
		tps := 40.0
		if second%2 == 1 {
			tps = 60
		}
		summaries = append(summaries, IntervalSummaryRecord{Timestamp: start.Add(time.Duration(second) * time.Second), TPS: tps, TargetTPS: 50})
	}
	attainment := buildRunArchiveGoalAttainment(summaries, nil)
	if attainment == nil || math.Abs(attainment.AchievedAverageTPS-50) > 1e-9 || attainment.WithinWindows != 1 {
		t.Fatalf("attainment = %+v, want the plain mean 50 on target", attainment)
	}
	summaries = append(summaries, IntervalSummaryRecord{Timestamp: start.Add(7100 * time.Millisecond), TPS: 100, TargetTPS: 50})
	attainment = buildRunArchiveGoalAttainment(summaries, nil)
	want := (50*8 + 100*0.1) / 8.1
	if math.Abs(attainment.AchievedAverageTPS-want) > 1e-9 || attainment.OverWindows != 0 {
		t.Fatalf("attainment = %+v, want %v with the early interval weighing 0.1 s", attainment, want)
	}
	seconds := goalIntervalSeconds([]IntervalSummaryRecord{{}, {}})
	if seconds[0] != 1 || seconds[1] != 1 {
		t.Fatalf("seconds = %v, want equal weights with nothing to go on", seconds)
	}
}

// Paused time is not a missed goal: a 30 s run that delivered its 60 TPS and
// was paused for 20 s of it is on target, as the live goal window had it.
func TestGoalAttainmentLeavesOutPausedIntervals(t *testing.T) {
	start := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	var summaries []IntervalSummaryRecord
	active := 0.0
	for second := 0; second < 30; second++ {
		paused := second >= 5 && second < 25
		tps := 60.0
		if paused {
			tps = 0
		} else {
			active++
		}
		clock := active
		summaries = append(summaries, IntervalSummaryRecord{
			Timestamp: start.Add(time.Duration(second) * time.Second), TPS: tps, TargetTPS: 60, SampleWindowSeconds: 1,
			ActiveRuntimeSeconds: &clock,
			Groups:               map[string]*GroupLiveMetrics{"shop": {TPS: tps, TargetTPS: 60}},
		})
	}
	attainment := buildRunArchiveGoalAttainment(summaries, nil)
	if attainment == nil {
		t.Fatal("no attainment")
	}
	if math.Abs(attainment.AchievedAverageTPS-60) > 1e-9 || attainment.Windows != 2 || attainment.WithinWindows != 2 || attainment.UnderWindows != 0 {
		t.Fatalf("attainment = %+v, want 60 of 60 in the two windows the run was running", attainment)
	}
	if shop := attainment.ByGroup["shop"]; math.Abs(shop.AchievedAverageTPS-60) > 1e-9 || shop.UnderWindows != 0 || shop.Windows != 2 {
		t.Fatalf("shop = %+v, want 60 of 60 in two windows", shop)
	}
	// The report's chart shades by the same rule: its points carry the sample
	// window and the active clock, and keep them through the JSON a report is
	// copied and served by.
	var points []RunArchiveSummaryPoint
	for _, summary := range summaries {
		points = append(points, RunArchiveSummaryPoint{Timestamp: summary.Timestamp, TPS: summary.TPS, TargetTPS: summary.TargetTPS,
			SampleWindowSeconds: summary.SampleWindowSeconds, ActiveRuntimeSeconds: summary.ActiveRuntimeSeconds})
	}
	encoded, err := json.Marshal(points)
	if err != nil {
		t.Fatal(err)
	}
	points = nil
	if err := json.Unmarshal(encoded, &points); err != nil {
		t.Fatal(err)
	}
	if spans := reportGoalOffTargetSpans(points, attainment.TolerancePct); len(spans) != 0 {
		t.Fatalf("chart shades %+v, want nothing: the run delivered its target whenever it was running", spans)
	}
	// A report saved before points carried the clock still shades the pause.
	for index := range points {
		points[index].ActiveRuntimeSeconds = nil
	}
	if spans := reportGoalOffTargetSpans(points, attainment.TolerancePct); len(spans) == 0 {
		t.Fatal("setup: without the active clock the paused stretch should read under target")
	}

	// A running interval's clock is read a little late or early; that is not
	// a pause.
	for index := range summaries {
		clock := float64(index) + 1
		if index%2 == 1 {
			clock -= 0.2
		}
		summaries[index].ActiveRuntimeSeconds = &clock
		summaries[index].TPS = 60
		summaries[index].Groups = nil
	}
	if attainment = buildRunArchiveGoalAttainment(summaries, nil); attainment.Windows != 3 || attainment.WithinWindows != 3 {
		t.Fatalf("attainment = %+v, want all three windows judged", attainment)
	}
}

// The active clock is read when an interval is published, not at its
// timestamp. A run that was never paused, with every other interval published
// 0.6 s late, has intervals whose clock advanced by 0.4 s; none of them is a
// pause, and none may be left out.
func TestGoalAttainmentDoesNotReadPublishJitterAsAPause(t *testing.T) {
	start := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	var summaries []IntervalSummaryRecord
	for second := 0; second < 30; second++ {
		clock, tps := float64(second)+1, 70.0
		if second%2 == 0 {
			clock += 0.6
			tps = 50
		}
		summaries = append(summaries, IntervalSummaryRecord{
			Timestamp: start.Add(time.Duration(second) * time.Second), TPS: tps, TargetTPS: 60, SampleWindowSeconds: 1,
			ActiveRuntimeSeconds: &clock,
		})
	}
	seconds := goalIntervalSeconds(summaries)
	if paused := goalPausedIntervals(summaries, seconds); slices.Contains(paused, true) {
		t.Fatalf("paused = %v, want no interval of a run that was never paused", paused)
	}
	attainment := buildRunArchiveGoalAttainment(summaries, nil)
	if attainment == nil || attainment.Windows != 3 || attainment.WithinWindows != 3 || math.Abs(attainment.AchievedAverageTPS-60) > 1e-9 {
		t.Fatalf("attainment = %+v, want all thirty intervals judged: 60 of 60 in three windows", attainment)
	}

	// A controller that stalls and catches up publishes several intervals at
	// once, none advancing the clock; that is not a pause either.
	for index := range summaries {
		clock := float64(index) + 1
		if index >= 10 && index < 15 {
			clock = 15
		}
		summaries[index].ActiveRuntimeSeconds = &clock
	}
	if paused := goalPausedIntervals(summaries, seconds); slices.Contains(paused, true) {
		t.Fatalf("paused = %v, want no interval of a run whose publishes stalled and caught up", paused)
	}
}

// An interval the target changed in records only the target at its end. A
// run that delivers each target exactly must not read as under after a step
// up, nor as over after a step down; the interval is judged against the band
// between the two targets, and still counts in the averages.
func TestGoalAttainmentJudgesAMovedTargetAgainstItsBand(t *testing.T) {
	start := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	build := func(targets, delivered []float64) *RunArchiveGoalAttainment {
		var summaries []IntervalSummaryRecord
		for index := range targets {
			summaries = append(summaries, IntervalSummaryRecord{
				Timestamp: start.Add(time.Duration(index) * 5 * time.Second), TPS: delivered[index], TargetTPS: targets[index], SampleWindowSeconds: 5,
				Groups: map[string]*GroupLiveMetrics{"shop": {TPS: delivered[index], TargetTPS: targets[index]}},
			})
		}
		return buildRunArchiveGoalAttainment(summaries, nil)
	}
	// The step lands inside the fourth interval, which ran at 20 TPS for
	// part of it and 80 for the rest.
	up := build([]float64{20, 20, 20, 80, 80, 80}, []float64{20, 20, 20, 50, 80, 80})
	if up == nil || up.UnderWindows != 0 || up.OverWindows != 0 || up.WithinWindows != 3 || up.WorstShortfallPct != 0 {
		t.Fatalf("step up = %+v, want three windows on target", up)
	}
	if want := (20*3 + 50 + 80*2) / 6.0; math.Abs(up.AchievedAverageTPS-want) > 1e-9 || math.Abs(up.TargetAverageTPS-want) > 1e-9 {
		t.Fatalf("step up averages %v of %v, want %v of %v", up.AchievedAverageTPS, up.TargetAverageTPS, want, want)
	}
	if shop := up.ByGroup["shop"]; shop.UnderWindows != 0 || shop.WithinWindows != 3 {
		t.Fatalf("step up shop = %+v, want three windows on target", shop)
	}
	down := build([]float64{80, 80, 80, 30, 30, 30}, []float64{80, 80, 80, 50, 30, 30})
	if down == nil || down.OverWindows != 0 || down.UnderWindows != 0 || down.WithinWindows != 3 || down.PeakOvershootPct != 0 {
		t.Fatalf("step down = %+v, want three windows on target", down)
	}

	// Outside the band is still off target: 15 TPS in the interval of a step
	// from 20 to 80 is under even its lower end.
	if short := build([]float64{20, 20, 20, 80, 80, 80}, []float64{20, 20, 10, 15, 80, 80}); short == nil || short.UnderWindows != 1 || short.WithinWindows != 2 {
		t.Fatalf("short of the band = %+v, want the step's window under", short)
	}

	// A ramp moves its target in every interval. One that delivers half of
	// what it is asked is under in every window, and its averages are the
	// whole run's.
	var ramp, half []float64
	for target, index := 20.0, 0; index < 12; target, index = target*1.3, index+1 {
		ramp = append(ramp, target)
		half = append(half, target/2)
	}
	halved := build(ramp, half)
	if halved == nil || halved.Windows != 6 || halved.UnderWindows != 6 {
		t.Fatalf("halved ramp = %+v, want all six windows under", halved)
	}
	sum := 0.0
	for _, tps := range half {
		sum += tps
	}
	if want := sum / float64(len(half)); math.Abs(halved.AchievedAverageTPS-want) > 1e-9 || !(halved.TargetAverageTPS > want*1.5) {
		t.Fatalf("halved ramp averages %v of %v, want %v achieved over the whole ramp", halved.AchievedAverageTPS, halved.TargetAverageTPS, want)
	}

	// A profile's curve moves its target a little every interval; those
	// intervals are judged too.
	var targets, delivered []float64
	for index := 0; index < 12; index++ {
		targets = append(targets, 100+float64(index))
		delivered = append(delivered, 100+float64(index))
	}
	if curve := build(targets, delivered); curve == nil || curve.Windows != 6 || curve.WithinWindows != 6 {
		t.Fatalf("curve = %+v, want all six windows judged on target", curve)
	}
}

// The live history holds an hour of one-second rows. A 90 minute distributed
// run must still get its first half hour's targets, or a bad first half hour
// is not judged and the run scores as if it had not happened.
func TestRemoteArchiveTargetHistoryCoversRowsTheLiveHistoryDropped(t *testing.T) {
	start := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	const rows = 90 * 60
	targetAt := func(second int) float64 {
		if second < 10*60 {
			return 100
		}
		return 200
	}
	test := &ManagedTest{ID: "long-run", executionBackend: &distributedExecutionBackend{}}
	for second := 0; second < rows; second++ {
		target := targetAt(second)
		live := &LiveMetrics{
			Timestamp: start.Add(time.Duration(second) * time.Second), TargetTPS: target, ActiveRuntimeSeconds: float64(second + 1),
			GroupMetrics: map[string]*GroupLiveMetrics{"shop": {Name: "shop", TargetTPS: target}},
		}
		if !appendManagedTestHistoryWithLimits(test, live, maxManagedTestHistory, maxManagedTestHistoryBytes) {
			t.Fatalf("row %d was not appended", second)
		}
	}
	if len(test.History) != maxManagedTestHistory {
		t.Fatalf("history holds %d rows, want the %d row bound", len(test.History), maxManagedTestHistory)
	}
	if spans := len(test.archiveTargetLog.spans); spans != 2 {
		t.Fatalf("target log holds %d spans, want one per target", spans)
	}
	history := snapshotRemoteArchiveTargetHistory(nil, test)
	var summaries []IntervalSummaryRecord
	for second := 0; second < rows; second++ {
		target := targetAt(second)
		tps := target
		if second < 30*60 {
			// The first half hour delivers half of what was asked.
			tps = target / 2
		}
		// A generator's row is stamped a little off the controller's.
		record := IntervalSummaryRecord{
			Timestamp: start.Add(time.Duration(second)*time.Second + 120*time.Millisecond), TPS: tps, SampleWindowSeconds: 1,
			Groups: map[string]*GroupLiveMetrics{"shop": {Name: "shop", TPS: tps}},
		}
		applyRemoteArchiveTargetSnapshot(&record, history)
		if record.TargetTPS != target || record.Groups["shop"].TargetTPS != target {
			t.Fatalf("row %d has target %v (shop %v), want %v", second, record.TargetTPS, record.Groups["shop"].TargetTPS, target)
		}
		if record.ActiveRuntimeSeconds != nil {
			t.Fatalf("row %d has active clock %v, want none in a run that was never paused", second, *record.ActiveRuntimeSeconds)
		}
		summaries = append(summaries, record)
	}
	attainment := buildRunArchiveGoalAttainment(summaries, nil)
	if attainment == nil {
		t.Fatal("no attainment")
	}
	// Every window of the first half hour is under, the one the target
	// steps in included.
	if attainment.Windows != rows/10 || attainment.UnderWindows != 30*6 || attainment.WithinWindows != 60*6 {
		t.Fatalf("attainment = %+v, want %d windows with the first %d under", attainment, rows/10, 30*6)
	}
}

// A span of the target log covers the rows it was built from and no others:
// a stretch the controller published nothing in gets no target.
func TestRemoteArchiveTargetLogDoesNotBridgeMissingRows(t *testing.T) {
	start := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	test := &ManagedTest{ID: "gap", executionBackend: &distributedExecutionBackend{}}
	record := func(second int, active float64) {
		recordRemoteArchiveTarget(test, &LiveMetrics{Timestamp: start.Add(time.Duration(second) * time.Second), TargetTPS: 50, ActiveRuntimeSeconds: active})
	}
	for second := 0; second < 5; second++ {
		record(second, float64(second+1))
	}
	for second := 20; second < 25; second++ {
		record(second, float64(second+1))
	}
	// Paused from 25 to 29: the clock stands still.
	for second := 25; second < 30; second++ {
		record(second, 25)
	}
	if spans := len(test.archiveTargetLog.spans); spans != 3 {
		t.Fatalf("target log holds %d spans, want 3 (two running stretches and a pause)", spans)
	}
	test.CumulativePause = 5 * time.Second
	history := snapshotRemoteArchiveTargetHistory(nil, test)
	apply := func(second int) IntervalSummaryRecord {
		row := IntervalSummaryRecord{Timestamp: start.Add(time.Duration(second) * time.Second), TPS: 50, SampleWindowSeconds: 1}
		applyRemoteArchiveTargetSnapshot(&row, history)
		return row
	}
	if row := apply(3); row.TargetTPS != 50 {
		t.Fatalf("row inside a span has target %v, want 50", row.TargetTPS)
	}
	if row := apply(12); row.TargetTPS != 0 {
		t.Fatalf("row in the unpublished stretch has target %v, want none", row.TargetTPS)
	}
	var summaries []IntervalSummaryRecord
	for second := 20; second < 30; second++ {
		row := apply(second)
		if second >= 25 {
			row.TPS = 0
		}
		summaries = append(summaries, row)
	}
	attainment := buildRunArchiveGoalAttainment(summaries, nil)
	if attainment == nil || math.Abs(attainment.AchievedAverageTPS-50) > 1e-9 || attainment.UnderWindows != 0 {
		t.Fatalf("attainment = %+v, want the paused rows left out and 50 of 50", attainment)
	}
}

// The chart shades the windows the attainment counts as off target: a short
// last interval and the interval a target steps in must not shade a window
// the summary calls on target.
func TestGoalAttainmentChartShadingAgreesWithTheSummary(t *testing.T) {
	start := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	var summaries []IntervalSummaryRecord
	add := func(at time.Duration, window, tps, target float64) {
		summaries = append(summaries, IntervalSummaryRecord{Timestamp: start.Add(at), TPS: tps, TargetTPS: target, SampleWindowSeconds: window})
	}
	// 20 TPS delivered for 15 s, a step to 80 inside the next interval, 80
	// delivered for 10 s, then 60 (25 % short) for 10 s and a last interval
	// of 30 ms at a high momentary rate.
	for _, row := range []struct{ tps, target float64 }{{20, 20}, {20, 20}, {20, 20}, {50, 80}, {80, 80}, {80, 80}, {60, 80}, {60, 80}} {
		add(time.Duration(len(summaries))*5*time.Second, 5, row.tps, row.target)
	}
	add(35*time.Second+30*time.Millisecond, 0.03, 400, 80)

	attainment := buildRunArchiveGoalAttainment(summaries, nil)
	if attainment == nil || attainment.Windows != 4 || attainment.WithinWindows != 3 || attainment.UnderWindows != 1 || attainment.OverWindows != 0 {
		t.Fatalf("attainment = %+v, want three windows on target and the last under", attainment)
	}
	var points []RunArchiveSummaryPoint
	for _, summary := range summaries {
		points = append(points, RunArchiveSummaryPoint{Timestamp: summary.Timestamp, TPS: summary.TPS, TargetTPS: summary.TargetTPS})
	}
	verdicts := reportGoalPointVerdicts(points, attainment.TolerancePct)
	if want := []int{0, 0, 0, 0, 0, 0, -1, -1, -1}; !slices.Equal(verdicts, want) {
		t.Fatalf("verdicts = %v, want %v: only the last window under target", verdicts, want)
	}
	spans := reportGoalOffTargetSpans(points, attainment.TolerancePct)
	if len(spans) != 1 || spans[0].verdict != -1 || int64(len(spans)) != attainment.UnderWindows+attainment.OverWindows {
		t.Fatalf("spans = %+v, want the one window the summary counts as under", spans)
	}
}

// Only a run whose archive is merged from its generators' reads the target
// log, so a local run keeps none, and a copy of a run made for a reader does
// not carry it.
func TestRemoteArchiveTargetLogIsKeptOnlyForRunsThatReadIt(t *testing.T) {
	start := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	for name, backend := range map[string]testExecutionBackend{"unstarted": nil, "local": localExecutionBackend{}} {
		test := &ManagedTest{ID: name, executionBackend: backend}
		appendManagedTestHistoryWithLimits(test, &LiveMetrics{Timestamp: start, TargetTPS: 50}, maxManagedTestHistory, maxManagedTestHistoryBytes)
		if len(test.History) != 1 || test.archiveTargetLog != nil {
			t.Fatalf("%s run: history %d rows, target log %v, want a row and no log", name, len(test.History), test.archiveTargetLog)
		}
	}
	test := &ManagedTest{ID: "distributed", executionBackend: &distributedExecutionBackend{}}
	appendManagedTestHistoryWithLimits(test, &LiveMetrics{Timestamp: start, TargetTPS: 50}, maxManagedTestHistory, maxManagedTestHistoryBytes)
	if test.archiveTargetLog == nil || len(test.archiveTargetLog.spans) != 1 {
		t.Fatalf("distributed run: target log %v, want one span", test.archiveTargetLog)
	}
	if cloned := cloneManagedTestFieldsLocked(test); cloned.archiveTargetLog != nil {
		t.Fatal("a copy of the run carries its target log")
	}

	// A never-paused run whose rows are published late and on time by turns
	// keeps one span, not one a row.
	jittered := &ManagedTest{ID: "jittered", executionBackend: &distributedExecutionBackend{}}
	for second := 0; second < 60; second++ {
		clock := float64(second) + 1
		if second%2 == 0 {
			clock += 0.6
		}
		recordRemoteArchiveTarget(jittered, &LiveMetrics{Timestamp: start.Add(time.Duration(second) * time.Second), TargetTPS: 50, ActiveRuntimeSeconds: clock})
	}
	if spans := len(jittered.archiveTargetLog.spans); spans != 1 {
		t.Fatalf("jittered run: %d spans, want 1", spans)
	}
}

// A target that swings every interval has a band as wide as its swing: a run
// delivering the low end throughout passed every window. Such a window is
// judged against the middle of the band, in the summary and on the chart.
func TestGoalAttainmentDoesNotExcuseAMissUnderASwingingTarget(t *testing.T) {
	start := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	var summaries []IntervalSummaryRecord
	var points []RunArchiveSummaryPoint
	for _, period := range []int{1, 2, 3} {
		summaries, points = nil, nil
		for second := 0; second < 60; second++ {
			target := 20.0
			if second/period%2 == 1 {
				target = 80
			}
			at := start.Add(time.Duration(second) * time.Second)
			summaries = append(summaries, IntervalSummaryRecord{Timestamp: at, TPS: 32, TargetTPS: target, SampleWindowSeconds: 1})
			points = append(points, RunArchiveSummaryPoint{Timestamp: at, TPS: 32, TargetTPS: target, SampleWindowSeconds: 1})
		}
		attainment := buildRunArchiveGoalAttainment(summaries, nil)
		if attainment == nil || attainment.Windows != 6 || attainment.UnderWindows != 6 {
			t.Fatalf("swinging every %d s: attainment = %+v, want all six windows under: 32 TPS against a target averaging 50", period, attainment)
		}
		if spans := reportGoalOffTargetSpans(points, attainment.TolerancePct); len(spans) == 0 {
			t.Fatalf("swinging every %d s: the chart shades nothing for a run far under its target", period)
		}
	}
	// A single step is excused whatever the cadence, measured sample windows
	// that are not exact included.
	// A run's target is its groups' summed in no fixed order, so it differs in
	// its last digit between intervals without having changed: that is not a
	// second move.
	for _, cadence := range []float64{1, 4, 5.002, 6, 7.5} {
		summaries, points = nil, nil
		for index := 0; index < 12; index++ {
			target, tps := 20.0, 20.0
			switch {
			case index == 6:
				target, tps = 80, 50
			case index > 6:
				target, tps = 80, 80
			}
			if index%2 == 1 {
				target = math.Nextafter(target, target+1)
			}
			at := start.Add(time.Duration(float64(index) * cadence * float64(time.Second)))
			summaries = append(summaries, IntervalSummaryRecord{Timestamp: at, TPS: tps, TargetTPS: target, SampleWindowSeconds: cadence})
			points = append(points, RunArchiveSummaryPoint{Timestamp: at, TPS: tps, TargetTPS: target, SampleWindowSeconds: cadence})
		}
		attainment := buildRunArchiveGoalAttainment(summaries, nil)
		if attainment == nil || attainment.UnderWindows != 0 || attainment.OverWindows != 0 {
			t.Fatalf("a single step at a %.3f s cadence: attainment = %+v, want every window on target", cadence, attainment)
		}
		if spans := reportGoalOffTargetSpans(points, attainment.TolerancePct); len(spans) != 0 {
			t.Fatalf("a single step at a %.3f s cadence: the chart shades %+v, want nothing", cadence, spans)
		}
	}
}
