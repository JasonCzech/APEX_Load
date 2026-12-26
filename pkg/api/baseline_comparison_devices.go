package api

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// MP7.2: device rows of a baseline comparison. Each run's rows come from its
// run report's device experience (MP7.1, archive_device_experience.go), so a
// comparison reads the same figures the report shows rather than computing
// them again. The figures cover each whole run, not the selected stable load
// windows: a device observer runs beside the load, one step at a time.

// Device regression metrics (baselineRegressionMetrics).
const (
	baselineDeviceUIP90Metric     = "device_ui_p90"
	baselineDeviceLaunchP90Metric = "device_launch_p90"
)

// baselineDeviceMinSamples is how many UI times (launch times) each side of
// a device step needs before a regression verdict, as transactions need 100
// successful samples.
const baselineDeviceMinSamples = 100

// maxBaselineDeviceRows bounds a comparison's device rows (the report keeps
// at most deviceExperienceMaxTimings step rows per run).
const maxBaselineDeviceRows = 2048

const (
	// baselineIncompleteCoverage and baselineRunNotComplete qualify every row
	// against a baseline.
	baselineIncompleteCoverage = "Incomplete archive source coverage"
	baselineRunNotComplete     = "Baseline run did not complete"
	// baselineDeviceRunsDiffer stands for those, and the setup differences, in
	// a device finding: they are the same for every device and step.
	baselineDeviceRunsDiffer    = "the runs' setup or coverage differs"
	baselineDeviceUnmatched     = "Device or step absent from one run: listed, not part of the regression verdict"
	baselineDeviceTooFewSamples = "Fewer than 100 device UI samples"
	// baselineDeviceUnmatchedShared qualifies a row whose device label the
	// other run has too, but on other VUsers, when the label names several
	// devices: which of them is the same device is not known.
	baselineDeviceUnmatchedShared = "Device label shared by several devices, and its group and VUser are absent from one run: listed, not part of the regression verdict"
	// baselineDeviceMixedSteps and baselineDeviceMixedRun start the
	// qualification of a row whose VUser drove more than one device
	// (baselineDeviceMixed).
	baselineDeviceMixedSteps = "Step times mix devices"
	baselineDeviceMixedRun   = "Whole-run figures mix devices"
	// baselineDeviceMixedLaunches starts the qualification of a launch row
	// whose P90 cannot be laid to one launch mode (baselineDeviceLaunchMix).
	baselineDeviceMixedLaunches = "Launch times mix cold and warm launches"
	// maxBaselineDeviceLaunchMinorPct is the share of the rarer launch mode a
	// row may hold and still be judged: a P90 is decided by the slowest 10%
	// of launches, so well under that.
	maxBaselineDeviceLaunchMinorPct = 5
	// maxBaselineDeviceMixedLabels bounds the labels a qualification names.
	maxBaselineDeviceMixedLabels = 5
	// baselineDeviceFailedRose starts the qualification of a step row whose
	// share of failed runs rose clearly against the baseline's
	// (baselineDeviceFailedRise).
	baselineDeviceFailedRose = "More runs failed than in the baseline"
	// baselineDeviceMinExtraFailed is how many more failed runs than the
	// baseline's share would give make a rise clear, so that one or two
	// stray failures of a short run do not.
	baselineDeviceMinExtraFailed = 3
	// baselineDeviceUntimedRose starts the qualification of a step row whose
	// share of runs that failed or could not be timed rose clearly, though
	// its failures alone did not.
	baselineDeviceUntimedRose = "More runs failed or were not timed than in the baseline"
	// baselineDeviceBaselineLost starts the qualification of a step row whose
	// baseline lost clearly more runs (failed or not timed): its P90 lacks
	// them, so a slower current P90 they could explain is not judged.
	baselineDeviceBaselineLost = "The baseline had more runs that failed or were not timed"
	// baselineDeviceNothingMeasured, baselineDevicesUnopened and
	// baselineDeviceRunsMissing start the reasons of
	// holdBaselineForMissingDeviceRuns. The dashboard's advice reads them.
	baselineDeviceNothingMeasured = "Nothing was measured on the devices of a group in the current run"
	baselineDevicesUnopened       = "More devices never opened a session than in the baseline"
	baselineDeviceRunsMissing     = "Fewer runs were measured than in the baseline"
)

func isBaselineDeviceMetric(metric string) bool {
	return metric == baselineDeviceUIP90Metric || metric == baselineDeviceLaunchP90Metric
}

// baselineDeviceEntry is one device and step of a run (step "" is the
// device's whole run).
type baselineDeviceEntry struct {
	label, group string
	vuser        int
	step         string
	// mixed are the other devices the VUser drove (a session renewed on
	// another device, parallel branches): its figures cover those too.
	mixed []string
	// device is the row's device in the run report, for its conditions.
	device DeviceExperienceDevice
	m      *BaselineMeasurement
}

// baselineDeviceKey pairs device rows across runs: the device label, and
// the group and VUser only when the label cannot name one device.
type baselineDeviceKey struct {
	label, group string
	vuser        int
	step         string
}

// baselineDeviceMeasurements turns a report's device experience into
// device entries; mapGroup applies the comparison's group mappings.
func baselineDeviceMeasurements(experience *RunArchiveDeviceExperience, mapGroup func(string) string) []baselineDeviceEntry {
	if experience == nil {
		return nil
	}
	if mapGroup == nil {
		mapGroup = func(group string) string { return group }
	}
	devices := map[string]DeviceExperienceDevice{}
	mixed := map[string][]string{}
	labelUsers := map[string]int{}
	for _, device := range experience.Devices {
		devices[device.SessionKey] = device
		label := strings.TrimSpace(device.DeviceLabel)
		others := baselineDeviceOtherLabels(device, label)
		mixed[device.SessionKey] = others
		if label != "" {
			labelUsers[label]++
		}
		for _, other := range others {
			labelUsers[other]++
		}
	}
	var out []baselineDeviceEntry
	stepRow := map[string]bool{}
	for _, timing := range experience.Timings {
		d, known := devices[timing.SessionKey]
		if !known {
			d = DeviceExperienceDevice{Name: timing.Device}
		}
		seen := timing.SessionKey + "\x00" + timing.Step
		if stepRow[seen] {
			continue
		}
		stepRow[seen] = true
		samples := max(timing.Count-timing.Failed-timing.NoUITime, 0)
		launch := timing.Launch || timing.LaunchCold+timing.LaunchWarm > 0
		group := mapGroup(d.Group)
		device := &BaselineDeviceMeasurement{Device: timing.Device, DeviceLabel: strings.TrimSpace(d.DeviceLabel), DeviceKind: d.DeviceKind, Group: group, VUserID: d.VUserID, Step: timing.Step, Runs: timing.Count, Failed: timing.Failed, ReadyBeforeTap: timing.ReadyBeforeTap, UISamples: samples, Launch: launch, LaunchCold: timing.LaunchColdTimed, LaunchWarm: timing.LaunchWarmTimed, IdleWaitSamples: timing.IdleWaitIncluded, Unavailable: timing.UIUnavailable}
		// Only the figures a device step has: no mean, minimum, maximum or
		// P99 (LAB-2), and no percentile without a UI time.
		m := &BaselineMeasurement{Samples: samples, Successes: timing.Count - timing.Failed, Errors: timing.Failed, CoveragePct: 100, Instances: 1, Device: device,
			AvailableStatistics: []string{"samples", "successes", "errors", "error_pct"}}
		if timing.Count > 0 {
			m.ErrorPct = 100 * float64(timing.Failed) / float64(timing.Count)
		}
		if timing.UIP90Ms != nil {
			p90 := *timing.UIP90Ms
			m.P90 = p90
			m.AvailableStatistics = append(m.AvailableStatistics, "p90")
			if launch {
				device.LaunchP90Ms = &p90
			} else {
				device.UIP90Ms = &p90
			}
		}
		if timing.UIP50Ms != nil {
			m.P50 = *timing.UIP50Ms
			m.AvailableStatistics = append(m.AvailableStatistics, "p50")
		}
		if timing.UIP95Ms != nil {
			m.P95 = *timing.UIP95Ms
			m.AvailableStatistics = append(m.AvailableStatistics, "p95")
		}
		out = append(out, baselineDeviceEntry{label: device.DeviceLabel, group: group, vuser: d.VUserID, step: timing.Step, mixed: mixed[timing.SessionKey], device: d, m: m})
	}
	memory := map[string]*float64{}
	for _, resource := range experience.Resources {
		if resource.MemoryMax.Value != nil {
			v := *resource.MemoryMax.Value
			memory[strings.TrimSpace(resource.DeviceLabel)] = &v
		}
	}
	for _, d := range experience.Devices {
		group := mapGroup(d.Group)
		label := strings.TrimSpace(d.DeviceLabel)
		device := &BaselineDeviceMeasurement{Device: d.Name, DeviceLabel: label, DeviceKind: d.DeviceKind, Group: group, VUserID: d.VUserID, Runs: d.Steps, Failed: d.FailedSteps}
		if label != "" && memory[label] != nil {
			// Memory is kept per device label, over every VUser on it.
			device.MemoryMaxMB, device.MemoryLabelShared = memory[label], labelUsers[label] > 1
		}
		if d.Crashes != nil {
			v := *d.Crashes
			device.Crashes = &v
		}
		if d.NotResponding != nil {
			v := *d.NotResponding
			device.NotResponding = &v
		}
		device.NotRespondingUnavailable = d.NotRespondingUnavailable
		if !d.Started {
			device.Unavailable = "the device session never opened"
			if reason := plainDeviceFailureReason(d); reason != "" {
				device.Unavailable += ": " + reason
			}
		} else if d.CrashesUnavailable != "" {
			device.Unavailable = d.CrashesUnavailable
		}
		// The whole-run row's figures are its device measures; it has no
		// latency statistics at all (LAB-2).
		m := &BaselineMeasurement{Samples: d.Steps, Successes: d.Steps - d.FailedSteps, Errors: d.FailedSteps, CoveragePct: 100, Instances: 1, Device: device,
			AvailableStatistics: []string{"samples", "successes", "errors", "error_pct"}}
		if d.Steps > 0 {
			m.ErrorPct = 100 * float64(d.FailedSteps) / float64(d.Steps)
		}
		out = append(out, baselineDeviceEntry{label: label, group: group, vuser: d.VUserID, mixed: mixed[d.SessionKey], device: d, m: m})
	}
	return out
}

// baselineDeviceOtherLabels are the devices a VUser drove besides the one
// its rows are labelled with, by renewal or by parallel branches. An iOS
// device's label ends in its tag, so another label with that end is the same
// device's.
func baselineDeviceOtherLabels(device DeviceExperienceDevice, label string) []string {
	var out []string
	sameDevice := func(other string) bool {
		return other == label || device.DeviceTag != "" && ownIOSDevice(device) && strings.HasSuffix(other, " · "+device.DeviceTag)
	}
	for _, other := range slices.Concat(device.OtherLabels, device.ParallelLabels) {
		if other = strings.TrimSpace(other); other != "" && !sameDevice(other) && !slices.Contains(out, other) {
			out = append(out, other)
		}
	}
	return out
}

// baselineDeviceMixed qualifies a pair of rows of which a side's VUser also
// drove other devices ("" when neither did): its figures cannot tell the
// labelled device's from the others', so a change can be the phone's.
func baselineDeviceMixed(step string, current, baseline []string) string {
	var sides []string
	for _, side := range []struct {
		name   string
		labels []string
	}{{"the current run", current}, {"the baseline", baseline}} {
		if len(side.labels) == 0 {
			continue
		}
		labels := strings.Join(side.labels[:min(len(side.labels), maxBaselineDeviceMixedLabels)], ", ")
		if more := len(side.labels) - maxBaselineDeviceMixedLabels; more > 0 {
			labels += fmt.Sprintf(" and %d more", more)
		}
		sides = append(sides, "in "+side.name+" its VUser also drove "+labels)
	}
	if len(sides) == 0 {
		return ""
	}
	prefix := baselineDeviceMixedSteps
	if step == "" {
		prefix = baselineDeviceMixedRun
	}
	return prefix + ": " + strings.Join(sides, "; ")
}

// baselineDeviceLaunchMix qualifies a pair of launch rows whose P90s stand
// for different launch modes ("" when they do not): the OS decides whether a
// launch is cold or warm, and a cold one takes several times as long, so a
// different mix moves the P90 though neither launch time changed.
func baselineDeviceLaunchMix(current, baseline *BaselineMeasurement) string {
	if baselineDevicePairMetric(current, baseline) != baselineDeviceLaunchP90Metric {
		return ""
	}
	mixed := false
	var coldMain []bool
	var sides []string
	for i, m := range []*BaselineMeasurement{current, baseline} {
		cold, warm := m.Device.LaunchCold, m.Device.LaunchWarm
		if cold+warm <= 0 {
			continue
		}
		mixed = mixed || 100*min(cold, warm) > maxBaselineDeviceLaunchMinorPct*(cold+warm)
		coldMain = append(coldMain, cold > warm)
		sides = append(sides, fmt.Sprintf("%s %d cold and %d warm", []string{"the current run has", "the baseline has"}[i], cold, warm))
	}
	if !mixed && (len(coldMain) < 2 || coldMain[0] == coldMain[1]) {
		return ""
	}
	return baselineDeviceMixedLaunches + ": " + strings.Join(sides, ", ")
}

// baselineDeviceFailedRise qualifies a pair of step rows whose share of
// failed runs rose clearly ("" when it did not): by the policy's error-rate
// threshold (percentage points) or more, and by at least
// baselineDeviceMinExtraFailed runs. A device step's times cover only the
// runs that succeeded, so the slowest screens (the time-outs) are missing
// from them.
func baselineDeviceFailedRise(current, baseline *BaselineMeasurement, points float64) string {
	a, b, ok := baselineDeviceStepPair(current, baseline)
	if !ok || !baselineDeviceClearlyMore(a.Failed, a.Runs, b.Failed, b.Runs, points) {
		return ""
	}
	return fmt.Sprintf("%s: %s against %s. The times cover only the runs that succeeded", baselineDeviceFailedRose, baselineDeviceShare(a.Failed, a.Runs), baselineDeviceShare(b.Failed, b.Runs))
}

// baselineDeviceUntimedRise is baselineDeviceFailedRise for the runs that
// failed or could not be timed ("" when the failures alone already rose): a
// run that is not timed because a look at the screen was slow, or the screen
// could not be read, is often a slow one.
func baselineDeviceUntimedRise(current, baseline *BaselineMeasurement, points float64) string {
	a, b, ok := baselineDeviceStepPair(current, baseline)
	if !ok || baselineDeviceFailedRise(current, baseline, points) != "" || baselineDeviceNotTimed(a) <= 0 {
		return ""
	}
	lostA, lostB := a.Failed+baselineDeviceNotTimed(a), b.Failed+baselineDeviceNotTimed(b)
	if !baselineDeviceClearlyMore(lostA, a.Runs, lostB, b.Runs, points) {
		return ""
	}
	return fmt.Sprintf("%s: %s against %s. The times leave these runs out", baselineDeviceUntimedRose, baselineDeviceShare(lostA, a.Runs), baselineDeviceShare(lostB, b.Runs))
}

// baselineDeviceBaselineLostMore qualifies a pair of step rows whose baseline
// lost clearly more runs, failed or not timed ("" when it did not). Whether
// they hold back a slower P90 is baselineDeviceLossExplains.
func baselineDeviceBaselineLostMore(current, baseline *BaselineMeasurement, points float64) string {
	a, b, ok := baselineDeviceStepPair(current, baseline)
	if !ok {
		return ""
	}
	lostA, lostB := a.Failed+baselineDeviceNotTimed(a), b.Failed+baselineDeviceNotTimed(b)
	if !baselineDeviceClearlyMore(lostB, b.Runs, lostA, a.Runs, points) {
		return ""
	}
	return fmt.Sprintf("%s: %s against %s in the current run. The baseline's P90 leaves those runs out", baselineDeviceBaselineLost, baselineDeviceShare(lostB, b.Runs), baselineDeviceShare(lostA, a.Runs))
}

// baselineDeviceLossExplains reports whether the runs the baseline lost beyond
// the current run's share could explain the current run's slower P90. They are
// taken at their worst, slower than every timed run, which moves the
// baseline's P90 up among its timed runs, to its P95 at most when they are
// few: a current P90 that is still a regression against that P95 is no
// artefact of the loss. With more of them (or without a P95) how slow the runs
// were is not known, so the loss may explain any slowdown.
func baselineDeviceLossExplains(current, baseline *BaselineMeasurement, metric string, policy BaselineComparisonPolicy) bool {
	a, b, ok := baselineDeviceStepPair(current, baseline)
	now, before := baselineDeviceP90(current, metric), baselineDeviceP90(baseline, metric)
	if !ok || now == nil || before == nil || b.UISamples <= 0 || !slices.Contains(baseline.AvailableStatistics, "p95") {
		return true
	}
	lostA, lostB := float64(a.Failed+baselineDeviceNotTimed(a)), float64(b.Failed+baselineDeviceNotTimed(b))
	extra := max(lostB-lostA*float64(b.Runs)/float64(a.Runs), 0)
	rank := 0.9 * (float64(b.UISamples) + extra) / float64(b.UISamples)
	return rank > 0.95 || !baselineDeviceSlower(*now, max(*before, baseline.P95), policy)
}

// baselineDeviceSlower reports a time that is a regression against another by
// the policy's latency thresholds.
func baselineDeviceSlower(current, baseline float64, policy BaselineComparisonPolicy) bool {
	delta := current - baseline
	return delta > 0 && delta >= policy.LatencyMs && (policy.LatencyPct == 0 || baseline == 0 || 100*delta/math.Abs(baseline) >= policy.LatencyPct)
}

func baselineDeviceStepPair(current, baseline *BaselineMeasurement) (a, b *BaselineDeviceMeasurement, ok bool) {
	if current == nil || current.Device == nil || current.Device.Step == "" || baseline == nil || baseline.Device == nil {
		return nil, nil, false
	}
	a, b = current.Device, baseline.Device
	return a, b, a.Runs > 0 && b.Runs > 0
}

// baselineDeviceNotTimed counts a step row's successful runs with no UI time,
// but for those whose screen was already there before the command. A row
// with no UI time at all (a command-only step) has none.
func baselineDeviceNotTimed(d *BaselineDeviceMeasurement) int64 {
	if d.UIP90Ms == nil && d.LaunchP90Ms == nil && d.UISamples == 0 && d.Unavailable == deviceExperienceCommandOnly {
		return 0
	}
	return max(d.Runs-d.Failed-d.UISamples-d.ReadyBeforeTap, 0)
}

// baselineDeviceClearlyMore reports a share a/aRuns clearly above b/bRuns: by
// points percentage points or more and by at least
// baselineDeviceMinExtraFailed runs.
func baselineDeviceClearlyMore(a, aRuns, b, bRuns int64, points float64) bool {
	// The difference of the two shares over the product of the run counts.
	over := float64(a)*float64(bRuns) - float64(b)*float64(aRuns)
	return over > 0 && 100*over/(float64(aRuns)*float64(bRuns)) >= points && over >= baselineDeviceMinExtraFailed*float64(bRuns)
}

func baselineDeviceShare(count, runs int64) string {
	return fmt.Sprintf("%d of %d (%.1f%%)", count, runs, 100*float64(count)/float64(runs))
}

// baselineDeviceWarnings names what a run report's device bounds left out.
func baselineDeviceWarnings(experience *RunArchiveDeviceExperience) []string {
	if experience == nil {
		return nil
	}
	var out []string
	if experience.DevicesOmitted > 0 {
		out = append(out, fmt.Sprintf("%d device observer VUsers are left out of the run report, which lists %d, and are not compared", experience.DevicesOmitted, len(experience.Devices)))
	}
	if experience.TimingsOmittedRuns > 0 {
		out = append(out, fmt.Sprintf("Device step rows past the run report's bound (%d step runs) are not compared; those steps read as absent from one run", experience.TimingsOmittedRuns))
	}
	for _, remainder := range experience.UnattributedCrashes {
		if counts := deviceExperienceCrashText(remainder.Crashes, remainder.NotResponding); counts != "" {
			out = append(out, fmt.Sprintf("Device label %s: %s could not be attributed to one device; the whole-run counts leave them out", remainder.DeviceLabel, counts))
		}
	}
	return out
}

// baselineDeviceP90 is a device step's P90 for a regression metric: the UI
// time of an ordinary step, the launch time of a launch step.
func baselineDeviceP90(m *BaselineMeasurement, metric string) *float64 {
	if m == nil || m.Device == nil || m.Device.Step == "" {
		return nil
	}
	if metric == baselineDeviceLaunchP90Metric {
		return m.Device.LaunchP90Ms
	}
	return m.Device.UIP90Ms
}

// baselineDevicePairMetric is the regression metric of a pair of step rows:
// a step is a launch step when either run says so, as a run whose every
// launch failed before it was counted may not.
func baselineDevicePairMetric(a, b *BaselineMeasurement) string {
	for _, m := range []*BaselineMeasurement{a, b} {
		if m != nil && m.Device != nil && m.Device.Launch {
			return baselineDeviceLaunchP90Metric
		}
	}
	return baselineDeviceUIP90Metric
}

// compareBaselineDevices pairs the runs' device rows by device label and
// step. A label two devices share in the current run or in a baseline, or a
// device without one, pairs with that baseline by label, group and VUser
// instead, so the same device pairs with itself however many others share
// its name; another baseline's rows do not change that. An iOS device pairs by
// its tag, under the current run's label (baselineDevicesByTag). Rows are
// sorted by device, the whole-run row first, then by step.
// A step whose failed share rose by failedPoints or more says so
// (baselineDeviceFailedRise).
func compareBaselineDevices(current *baselineComparisonRun, baselines []*baselineComparisonRun, qualifications map[string][]string, failedPoints float64) ([]BaselineComparisonRow, bool) {
	runs := append([]*baselineComparisonRun{current}, baselines...)
	devices := baselineDevicesByTag(runs)
	type user struct {
		group string
		vuser int
	}
	// shared are the labels that name several devices in some run: their
	// rows also carry the group and VUser.
	shared := map[string]bool{"": true}
	labelUsers := make([]map[string]map[user]bool, len(runs))
	for i := range runs {
		users := map[string]map[user]bool{}
		labelUsers[i] = users
		for _, entry := range devices[i] {
			if users[entry.label] == nil {
				users[entry.label] = map[user]bool{}
			}
			users[entry.label][user{entry.group, entry.vuser}] = true
		}
		for label, set := range users {
			if len(set) > 1 {
				shared[label] = true
			}
		}
	}
	// onePerSide reports a label that names one device in the current run
	// and one in run i: the two are the same device, whatever their VUsers.
	onePerSide := func(i int, label string) bool {
		return label != "" && len(labelUsers[0][label]) == 1 && len(labelUsers[i][label]) == 1
	}
	keyOf := func(i int, entry baselineDeviceEntry) baselineDeviceKey {
		if !shared[entry.label] {
			return baselineDeviceKey{label: entry.label, step: entry.step}
		}
		key := baselineDeviceKey{label: entry.label, group: entry.group, vuser: entry.vuser, step: entry.step}
		if i > 0 && onePerSide(i, entry.label) {
			for u := range labelUsers[0][entry.label] {
				key.group, key.vuser = u.group, u.vuser
			}
		}
		return key
	}
	// unmatched says why a row has no figures on one side of a pair: run is
	// the side without them.
	unmatched := func(key baselineDeviceKey, i, run int) string {
		if why := runs[run].identity.DevicesUnavailable; why != "" {
			side := "The baseline's "
			if run == 0 {
				side = "The current run's "
			}
			return side + why + ": listed, not part of the regression verdict"
		}
		if key.label != "" && shared[key.label] && !onePerSide(i, key.label) && len(labelUsers[run][key.label]) > 0 && !labelUsers[run][key.label][user{key.group, key.vuser}] {
			return baselineDeviceUnmatchedShared
		}
		return baselineDeviceUnmatched
	}
	byRun := make([]map[baselineDeviceKey]baselineDeviceEntry, len(runs))
	keys := map[baselineDeviceKey]baselineDeviceEntry{}
	for i := range runs {
		byRun[i] = map[baselineDeviceKey]baselineDeviceEntry{}
		for _, entry := range devices[i] {
			key := keyOf(i, entry)
			if _, seen := byRun[i][key]; seen {
				continue
			}
			byRun[i][key] = entry
			if _, seen := keys[key]; !seen {
				keys[key] = entry
			}
		}
	}
	if len(keys) == 0 {
		return nil, false
	}
	deviceName := func(key baselineDeviceKey) string {
		switch {
		case !shared[key.label]:
			return key.label
		case key.label == "":
			return fmt.Sprintf("%s, %s", key.group, deviceVUserName(key.vuser, true))
		}
		return fmt.Sprintf("%s (%s, %s)", key.label, key.group, deviceVUserName(key.vuser, true))
	}
	ordered := make([]baselineDeviceKey, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	sort.Slice(ordered, func(i, j int) bool {
		a, b := deviceName(ordered[i]), deviceName(ordered[j])
		if a != b {
			return a < b
		}
		return ordered[i].step < ordered[j].step
	})
	truncated := false
	if len(ordered) > maxBaselineDeviceRows {
		ordered, truncated = ordered[:maxBaselineDeviceRows], true
	}
	rows := make([]BaselineComparisonRow, 0, len(ordered))
	for _, key := range ordered {
		name, unit, source := key.step, "ms", "device"
		if key.step == "" {
			name, unit, source = "Whole run", "", "device_run"
		}
		row := BaselineComparisonRow{ID: "device/" + strconv.Itoa(len(rows)), Name: name, Group: keys[key].group, Device: deviceTitle(deviceName(key), keys[key].device.Model), Protocol: "appium", Source: source, Unit: unit, Baselines: map[string]BaselineComparisonCell{}}
		if entry, ok := byRun[0][key]; ok {
			row.Current, row.Group = entry.m, entry.group
		}
		for i, b := range baselines {
			cell := BaselineComparisonCell{Qualification: append([]string{}, qualifications[b.identity.ID]...)}
			if entry, ok := byRun[i+1][key]; ok {
				cell.Measurement = entry.m
			}
			switch {
			case row.Current == nil:
				cell.Qualification = append(cell.Qualification, unmatched(key, i+1, 0))
			case cell.Measurement == nil:
				cell.Qualification = append(cell.Qualification, unmatched(key, i+1, i+1))
			case key.step != "":
				metric := baselineDevicePairMetric(row.Current, cell.Measurement)
				if x, y := baselineDeviceP90(row.Current, metric), baselineDeviceP90(cell.Measurement, metric); x != nil && y != nil {
					cell.Delta, cell.DeltaPct = baselineDelta(*x, *y)
				}
				if !baselineDeviceCommandOnly(row.Current, cell.Measurement) && (row.Current.Samples < baselineDeviceMinSamples || cell.Measurement.Samples < baselineDeviceMinSamples) {
					cell.Qualification = append(cell.Qualification, baselineDeviceTooFewSamples)
				}
			}
			if row.Current != nil && cell.Measurement != nil {
				for _, rise := range []func(*BaselineMeasurement, *BaselineMeasurement, float64) string{baselineDeviceFailedRise, baselineDeviceUntimedRise, baselineDeviceBaselineLostMore} {
					if note := rise(row.Current, cell.Measurement, failedPoints); note != "" {
						cell.Qualification = append(cell.Qualification, note)
					}
				}
				if note := baselineDeviceLaunchMix(row.Current, cell.Measurement); note != "" {
					cell.Qualification = append(cell.Qualification, note)
				}
				if note := baselineIdleWaitOneSided(row.Current.Device.IdleWaitSamples, cell.Measurement.Device.IdleWaitSamples); note != "" {
					cell.Qualification = append(cell.Qualification, note)
				}
				if note := baselineDeviceConditionsQualification(byRun[0][key].device, byRun[i+1][key].device); note != "" {
					cell.Qualification = append(cell.Qualification, note)
				}
				if note := baselineDeviceMixed(key.step, byRun[0][key].mixed, byRun[i+1][key].mixed); note != "" {
					cell.Qualification = append(cell.Qualification, note)
				}
			}
			row.Baselines[b.identity.ID] = cell
		}
		rows = append(rows, row)
	}
	return rows, truncated
}

// baselineDeviceCommandOnly reports a step neither run timed on screen
// because one of them never settles on a screen (a command-only step): it
// has no UI time to compare, which is not a shortfall of samples. A launch
// step always waits for its screen, so it is never one.
func baselineDeviceCommandOnly(a, b *BaselineMeasurement) bool {
	if baselineDevicePairMetric(a, b) == baselineDeviceLaunchP90Metric {
		return false
	}
	noUI := func(m *BaselineMeasurement) bool {
		return m == nil || m.Device == nil || m.Device.UIP90Ms == nil && m.Device.LaunchP90Ms == nil
	}
	commandOnly := func(m *BaselineMeasurement) bool {
		return m != nil && m.Device != nil && m.Device.Unavailable == deviceExperienceCommandOnly
	}
	return noUI(a) && noUI(b) && (commandOnly(a) || commandOnly(b))
}

// baselineRunWideQualifications are the qualifications every row against a
// baseline has: its setup differences and the two on the run itself. Device
// rows state them once, and keep only their own.
func baselineRunWideQualifications(s *BaselineComparisonSnapshot, baselineID string) []string {
	out := []string{baselineIncompleteCoverage, baselineRunNotComplete}
	for _, d := range s.Setup {
		if d.BaselineID == baselineID && d.Status != "match" {
			out = append(out, d.Field+" "+d.Status)
		}
	}
	return out
}

// baselineDeviceOwnQualifications are a device cell's qualifications without
// the run-wide ones, and those it has of them.
func baselineDeviceOwnQualifications(s *BaselineComparisonSnapshot, baselineID string, qualifications []string) (own, runWide []string) {
	all := baselineRunWideQualifications(s, baselineID)
	for _, q := range qualifications {
		if slices.Contains(all, q) {
			runWide = append(runWide, q)
		} else {
			own = append(own, q)
		}
	}
	return own, runWide
}

// baselineDeviceRunWideLines state each baseline's run-wide qualifications of
// the device rows once.
func baselineDeviceRunWideLines(s *BaselineComparisonSnapshot) []string {
	var lines []string
	for _, b := range s.Baselines {
		var found []string
		for _, row := range s.Devices {
			_, runWide := baselineDeviceOwnQualifications(s, b.ID, row.Baselines[b.ID].Qualification)
			for _, q := range runWide {
				if !slices.Contains(found, q) {
					found = append(found, q)
				}
			}
		}
		if len(found) > 0 {
			lines = append(lines, "All device rows against baseline "+b.ID+": "+strings.Join(found, "; ")+".")
		}
	}
	return lines
}

// evaluateBaselineDeviceRegression adds the device step rows' evidence for
// the requested device metrics. A row only one run has is left out, and so
// is a command-only step (no UI time to compare). A side with fewer than
// 100 UI times is "too few samples", which keeps the verdict from passing,
// as missing transaction evidence does; so does a launch step with no launch
// time on one side, a row that mixes devices or launch modes, one of which
// only one side's times may include the driver's idle wait, one whose iPad was
// not in comparable conditions (baselineDeviceConditionsQualification), and,
// for each baseline, a requested device metric that no row compared with it.
// A row whose failed share rose clearly (baselineDeviceFailedRise) does not
// pass either: its P90 leaves the failed runs out. It can still regress. A
// slower P90 against a baseline that lost clearly more runs is judged only when
// those runs could not explain it (baselineDeviceLossExplains).
func evaluateBaselineDeviceRegression(s *BaselineComparisonSnapshot, metrics []string, v *BaselineRegressionVerdict) {
	type pair struct{ baseline, metric string }
	judged := map[pair]bool{}
	for _, row := range s.Devices {
		if row.Current == nil || row.Current.Device == nil || row.Current.Device.Step == "" {
			continue
		}
		// Groups select the device observer group, as they select a
		// transaction's workload group.
		if !baselineRegressionSelects(s.Request, row) {
			continue
		}
		for _, b := range s.Baselines {
			cell := row.Baselines[b.ID]
			if cell.Measurement == nil || cell.Measurement.Device == nil {
				continue
			}
			if baselineDeviceCommandOnly(row.Current, cell.Measurement) {
				// It has no time to compare, but more failed runs than in the
				// baseline do not pass.
				for _, q := range cell.Qualification {
					if metric := baselineDevicePairMetric(row.Current, cell.Measurement); strings.HasPrefix(q, baselineDeviceFailedRose) && slices.Contains(metrics, metric) {
						v.Unavailable++
						v.Evidence = append(v.Evidence, BaselineRegressionEvidence{RowID: row.ID, BaselineID: b.ID, Metric: metric, Status: "not_evaluated", Reason: q})
					}
				}
				continue
			}
			for _, metric := range metrics {
				if metric != baselineDevicePairMetric(row.Current, cell.Measurement) {
					// Launch time judges launch steps, UI time the others.
					continue
				}
				judged[pair{b.ID, metric}] = true
				e := BaselineRegressionEvidence{RowID: row.ID, BaselineID: b.ID, Metric: metric, Status: "not_evaluated"}
				a, base := baselineDeviceP90(row.Current, metric), baselineDeviceP90(cell.Measurement, metric)
				qualified, mixed, failed, lost := s.Current.Status != "COMPLETE" || b.Status != "COMPLETE", "", "", ""
				for _, q := range cell.Qualification {
					switch {
					case q == baselineDeviceTooFewSamples:
					case strings.HasPrefix(q, baselineDeviceFailedRose), strings.HasPrefix(q, baselineDeviceUntimedRose):
						failed = q
					case strings.HasPrefix(q, baselineDeviceBaselineLost):
						lost = q
					case strings.HasPrefix(q, baselineDeviceMixedSteps), strings.HasPrefix(q, baselineDeviceMixedLaunches), strings.HasPrefix(q, baselineIdleWaitOneSide), strings.HasPrefix(q, baselineDeviceConditionsDiffer):
						mixed = q
					default:
						qualified = true
					}
				}
				for _, d := range s.Setup {
					if d.BaselineID == b.ID && d.Status != "match" {
						qualified = true
					}
				}
				switch {
				case a == nil || base == nil:
					e.Reason = "No device UI time on one side"
					if metric == baselineDeviceLaunchP90Metric {
						e.Reason = "No app launch time on one side"
					}
					for _, side := range []*BaselineMeasurement{row.Current, cell.Measurement} {
						if side.Device.Unavailable != "" && baselineDeviceP90(side, metric) == nil {
							e.Reason += ": " + side.Device.Unavailable
							break
						}
					}
				case row.Current.Samples < baselineDeviceMinSamples || cell.Measurement.Samples < baselineDeviceMinSamples:
					e.Reason = fmt.Sprintf("Too few samples: %d and %d device UI times (%d needed on each side)", row.Current.Samples, cell.Measurement.Samples, baselineDeviceMinSamples)
				case qualified:
					e.Reason = "Incompatible run status or setup"
				case mixed != "":
					e.Reason = mixed
				}
				if e.Reason != "" {
					if failed != "" {
						e.Reason = failed + ". " + e.Reason
					}
					v.Unavailable++
					v.Evidence = append(v.Evidence, e)
					continue
				}
				current, baseline := *a, *base
				if baseline == 0 && s.Policy.LatencyMs == 0 {
					e.Reason = "Baseline zero requires an absolute threshold"
					v.Unavailable++
					v.Evidence = append(v.Evidence, e)
					continue
				}
				regression := baselineDeviceSlower(current, baseline, s.Policy)
				e.Current, e.Baseline = &current, &baseline
				// A slower time says nothing when the runs a baseline lost
				// could explain it; an equal or faster one is still no
				// regression.
				if regression && lost != "" && baselineDeviceLossExplains(row.Current, cell.Measurement, metric, s.Policy) {
					e.Status, e.Reason = "not_evaluated", lost+", so a slower P90 is not judged"
					if failed != "" {
						e.Reason = failed + ". " + e.Reason
					}
					v.Unavailable++
					v.Evidence = append(v.Evidence, e)
					continue
				}
				if !regression && failed != "" {
					e.Status, e.Reason = "not_evaluated", failed
					v.Unavailable++
					v.Evidence = append(v.Evidence, e)
					continue
				}
				e.Status = "passed"
				v.Evaluated++
				if regression {
					e.Status = "regressed"
					v.Status = "regressed"
					if lost != "" {
						e.Reason = lost + ", but they are too few to explain the slower P90"
					}
				}
				v.Evidence = append(v.Evidence, e)
			}
		}
	}
	holdBaselineTimesForLostDeviceRuns(s, metrics, v)
	holdBaselineForMissingDeviceRuns(s, metrics, v)
	// A requested device metric that no row compared with a baseline is not
	// a pass against that baseline, whatever the others gave.
	currentRows := slices.ContainsFunc(s.Devices, func(row BaselineComparisonRow) bool { return row.Current != nil })
	for _, b := range s.Baselines {
		baselineRows := slices.ContainsFunc(s.Devices, func(row BaselineComparisonRow) bool { return row.Baselines[b.ID].Measurement != nil })
		for _, metric := range metrics {
			if !isBaselineDeviceMetric(metric) || judged[pair{b.ID, metric}] {
				continue
			}
			if slices.ContainsFunc(v.Evidence, func(e BaselineRegressionEvidence) bool {
				return e.RowID == "" && e.BaselineID == b.ID && e.Metric == metric
			}) {
				continue // held for a group that measured nothing
			}
			reason := "No selected device step is in both runs with a UI time to compare"
			if metric == baselineDeviceLaunchP90Metric {
				reason = "No selected app launch step is in both runs"
			}
			switch {
			case s.Current.DevicesUnavailable != "":
				reason += ": the current run's " + s.Current.DevicesUnavailable
			case b.DevicesUnavailable != "":
				reason += ": the baseline's " + b.DevicesUnavailable
			case !currentRows && !baselineRows:
				reason = "No device observer rows in the compared runs"
			case !baselineRows:
				reason += ": the baseline has no device observer rows"
			case !currentRows:
				reason += ": the current run has no device observer rows"
			}
			v.Unavailable++
			v.Evidence = append(v.Evidence, BaselineRegressionEvidence{BaselineID: b.ID, Metric: metric, Status: "not_evaluated", Reason: reason})
		}
	}
}

// baselineDeviceStep is a device step of a group, or a transaction of it, over
// all the group's devices. A transaction may be named like one of its steps.
type baselineDeviceStep struct {
	group, step string
	transaction bool
}

// baselineDeviceStepRuns are its runs: failed ones, and successful ones whose
// time is not known. The response times leave both out. The already ones are a
// step's successful runs without a time because its screen was already there.
// The lifecycle ones are runs of the script's init and teardown, which also run
// again after a session renewal, so their number says nothing of what was
// measured.
type baselineDeviceStepRuns struct{ runs, failed, untimed, already, lifecycle int64 }

// maxBaselineDeviceSteps bounds the steps and transactions a run counts by
// name; the runs of further ones count together, under no name.
const maxBaselineDeviceSteps = 2048

// countDeviceRun counts a device step's own row, or its transaction's. It reads
// the archive's rows and not the run report's device rows, so that neither the
// report's bounds nor a report that cannot be read hides a run. A successful
// run counts as not timed when it is tagged so, as the response times go by
// that tag, and its screen was not already there. A transaction's row does not
// say that, so such a run counts as not timed there. A launch without a launch
// time has no tag: the response times include it. A row the engine wrote itself
// (baselineDeviceEngineRow) is no step: it is counted apart, and engineRow is
// true.
func (r *baselineComparisonRun) countDeviceRun(tx *TransactionEvent, group string) (engineRow bool) {
	faults := r.deviceGroupFaults(group)
	row := baselineDeviceEngineRow(tx)
	rows := &faults.own
	if tx.VUserID < 0 {
		rows = &faults.shared
	} else {
		faults.opened[tx.VUserID] = faults.opened[tx.VUserID] || row != baselineDeviceRowUnopened
	}
	switch row {
	case baselineDeviceRowUnopened:
		rows.unopened++
		return true
	case baselineDeviceRowLost:
		rows.lost++
		return true
	case baselineDeviceRowNoData:
		rows.noData++
		return true
	}
	lifecycle := tx.Phase == "init" || tx.Phase == "teardown"
	transaction := tx.BusinessTransaction || tx.Population == "transaction"
	switch {
	case lifecycle:
		faults.lifecycle = true
		if tx.Phase == "init" && !tx.Success {
			rows.failedInit++
		}
	case tx.VUserID >= 0 && (tx.Success || !transaction):
		// A failed transaction alone shows no measurement: one that a failed
		// init step left open is closed, as failed, when its virtual user
		// ends. When a step ran in it, that step has its own row.
		faults.measured = true
	}
	key := baselineDeviceStep{group: group, step: tx.ActionName}
	if transaction {
		key.step, key.transaction = cmp.Or(tx.SourceTransaction, tx.ActionName), true
	}
	if r.deviceRuns[key] == nil {
		if r.deviceRuns == nil {
			r.deviceRuns = map[baselineDeviceStep]*baselineDeviceStepRuns{}
		}
		if len(r.deviceRuns) >= maxBaselineDeviceSteps {
			key.step = ""
		}
		if r.deviceRuns[key] == nil {
			r.deviceRuns[key] = &baselineDeviceStepRuns{}
		}
	}
	count := r.deviceRuns[key]
	count.runs++
	if lifecycle {
		count.lifecycle++
	}
	switch {
	case !tx.Success:
		count.failed++
	case !protocol.DeviceRowNotTimed(tx.PropertyDimensions):
	case protocol.DeviceStepMark(tx.ProtocolEvidence, protocol.DeviceStepReadyBeforeTapKey):
		count.already++
	default:
		count.untimed++
	}
	return false
}

// The rows of a device group that the engine writes itself, only when
// something failed: the session of a virtual user did not open, a lost one
// could not be opened again, or its data ran out.
const (
	baselineDeviceRowUnopened = metricSLADeviceSessionAction
	baselineDeviceRowLost     = "session renewal"
	baselineDeviceRowNoData   = "data source"
)

// baselineDeviceEngineRow is which of those a row is ("" is a row of the
// script). A script's step can have such a name, but its row names the device
// server it ran against, or took time.
func baselineDeviceEngineRow(tx *TransactionEvent) string {
	if tx.Success || tx.BusinessTransaction || tx.Population == "transaction" || tx.DurationMs != 0 {
		return ""
	}
	switch tx.ActionName {
	case baselineDeviceRowUnopened:
		if tx.Phase == "init" {
			return baselineDeviceRowUnopened
		}
	case baselineDeviceRowLost:
		if strings.HasPrefix(tx.ErrorMessage, protocol.SessionLostPrefix) || strings.HasPrefix(tx.ErrorMessage, engine.DeviceNotReopened) {
			return baselineDeviceRowLost
		}
	case baselineDeviceRowNoData:
		if tx.DependencyType == "" {
			return baselineDeviceRowNoData
		}
	}
	return ""
}

// baselineDeviceFaultRows count the engine's own rows, and the failed rows of
// init, which end their virtual user (or the group, in its shared init). Those
// are rows of the script, so text does not name them.
type baselineDeviceFaultRows struct{ unopened, lost, noData, failedInit int64 }

// baselineDeviceFaults are what the engine's own rows say of a device group,
// and which of its virtual users have a row that shows an opened session. The
// shared rows are of the session of the group's shared init (a VUser below 0),
// which is no device of the group. A group has measured when a virtual user of
// it has a row of the script outside init and teardown, other than a failed
// transaction's alone; lifecycle says that it has rows of those two.
type baselineDeviceFaults struct {
	own, shared baselineDeviceFaultRows
	opened      map[int]bool
	measured    bool
	lifecycle   bool
}

// nothingMeasured says how the group measured nothing ("" when it measured). A
// script may have steps in init and teardown only: when its init steps passed
// and the engine wrote no row of its own, that is no failure, and the group is
// judged by the rows it has.
func (f *baselineDeviceFaults) nothingMeasured() string {
	happened := f.text()
	failedInit := f.own.failedInit + f.shared.failedInit
	switch {
	case f.measured:
		return ""
	case !f.lifecycle:
		if happened != "" {
			return "where " + happened
		}
		return "which has no recorded step"
	case failedInit == 0 && happened == "":
		return ""
	}
	what := "where only init or teardown steps ran"
	if failedInit > 0 {
		what += ", and an init step failed (" + reportCountNoun(failedInit, "time", "times") + ")"
	}
	if happened != "" {
		what += ", and " + happened
	}
	return what
}

// deviceGroupFaults is the group's record, made when it has none.
func (r *baselineComparisonRun) deviceGroupFaults(group string) *baselineDeviceFaults {
	if r.deviceFaults[group] == nil {
		if r.deviceFaults == nil {
			r.deviceFaults = map[string]*baselineDeviceFaults{}
		}
		r.deviceFaults[group] = &baselineDeviceFaults{opened: map[int]bool{}}
	}
	return r.deviceFaults[group]
}

// neverOpened is how many of the group's virtual users never had a session.
func (f *baselineDeviceFaults) neverOpened() (count, users int64) {
	for _, opened := range f.opened {
		if !opened {
			count++
		}
	}
	return count, int64(len(f.opened))
}

// text says what happened ("" when nothing did).
func (f baselineDeviceFaultRows) text() string {
	var parts []string
	add := func(count int64, what string) {
		if count > 0 {
			parts = append(parts, what+" ("+reportCountNoun(count, "time", "times")+")")
		}
	}
	add(f.unopened, "a device session did not open")
	add(f.lost, "a lost device session could not be opened again")
	add(f.noData, "a virtual user's data could not be loaded")
	return strings.Join(parts, ", and ")
}

// text says what happened to the group's virtual users and to its shared init
// ("" when nothing did).
func (f *baselineDeviceFaults) text() string {
	parts := make([]string, 0, 2)
	if own := f.own.text(); own != "" {
		parts = append(parts, own)
	}
	if shared := f.shared.text(); shared != "" {
		parts = append(parts, "in the group's shared init "+shared)
	}
	return strings.Join(parts, ", and ")
}

// missingRunsText says what can have cost the group runs ("" when nothing did):
// what text says, and init steps that failed. The shared init counts only when
// asked for.
func (f *baselineDeviceFaults) missingRunsText(shared bool) string {
	var parts []string
	add := func(rows baselineDeviceFaultRows, where, step string) {
		var what []string
		if rows.failedInit > 0 {
			what = append(what, step+" failed ("+reportCountNoun(rows.failedInit, "time", "times")+")")
		}
		if text := rows.text(); text != "" {
			what = append(what, text)
		}
		if len(what) > 0 {
			parts = append(parts, where+strings.Join(what, ", and "))
		}
	}
	add(f.own, "", "an init step")
	if shared {
		add(f.shared, "in the group's shared init ", "a step")
	}
	return strings.Join(parts, ", and ")
}

// deviceFaultWarnings name, per group, the engine's rows that the
// comparison's rows leave out.
func (r *baselineComparisonRun) deviceFaultWarnings() []string {
	var out []string
	for _, group := range slices.Sorted(maps.Keys(r.deviceFaults)) {
		if text := r.deviceFaults[group].text(); text != "" {
			out = append(out, "Device group "+group+": "+text+". These are not steps of the script, so no row compares them")
		}
	}
	return out
}

// baselineUnmatchedStepLost says that a step the baseline does not have under
// its name (a new or renamed one) clearly lost runs ("" when it did not), by
// the limits of baselineTimesLostRise against a baseline that lost none.
func baselineUnmatchedStepLost(step baselineDeviceStep, current *baselineDeviceStepRuns, points float64) string {
	if current == nil || current.runs <= 0 {
		return ""
	}
	lost := current.failed + current.untimed
	if !baselineDeviceClearlyMore(lost, current.runs, 0, current.runs, points) {
		return ""
	}
	name := "step " + step.step
	if step.step == "" {
		name = "the other steps"
	}
	return fmt.Sprintf("Runs failed or were not timed in a step that the baseline does not have by that name: %s, for %s on all devices of group %s. The step is new or was renamed, so the baseline's share is not known. The response times leave these runs out", baselineDeviceShare(lost, current.runs), name, step.group)
}

// withoutAlready is a transaction's runs with as few not timed as there can be
// when the screens of already runs of its group were already there.
func (r *baselineDeviceStepRuns) withoutAlready(already int64) *baselineDeviceStepRuns {
	if r == nil {
		return nil
	}
	fewest := *r
	fewest.untimed = max(r.untimed-already, 0)
	return &fewest
}

// baselineTimesLostPoints is how many percentage points more lost runs hold
// back a response-time metric: twice the policy's error-rate threshold, so that
// a few stray runs of one device do not hold back a whole group. A P99 can
// change with a single point, so it has the plain threshold.
func baselineTimesLostPoints(metric string, policy BaselineComparisonPolicy) float64 {
	if metric == "successful_p99" {
		return policy.ErrorPoints
	}
	return 2 * policy.ErrorPoints
}

// baselineTimesLostRise says that the runs left out of the response times rose
// clearly over all devices ("" when they did not): by points or more, and by at
// least baselineDeviceMinExtraFailed runs.
func baselineTimesLostRise(step baselineDeviceStep, current, baseline *baselineDeviceStepRuns, points float64) string {
	if current == nil || baseline == nil || current.runs <= 0 || baseline.runs <= 0 {
		return ""
	}
	rose, a, b := baselineDeviceFailedRose, current.failed, baseline.failed
	if !baselineDeviceClearlyMore(a, current.runs, b, baseline.runs, points) {
		rose, a, b = baselineDeviceUntimedRose, a+current.untimed, b+baseline.untimed
		if !baselineDeviceClearlyMore(a, current.runs, b, baseline.runs, points) {
			return ""
		}
	}
	name := "step " + step.step
	if step.step == "" {
		name = "the other steps"
	}
	if step.transaction {
		name = "transaction " + step.step
	}
	return fmt.Sprintf("%s: %s against %s, for %s on all devices of group %s. The response times leave these runs out", rose, baselineDeviceShare(a, current.runs), baselineDeviceShare(b, baseline.runs), name, step.group)
}

// holdBaselineTimesForLostDeviceRuns keeps the transaction response times
// (successful_p95 among the default metrics) from passing when a device step
// or a judged transaction lost clearly more runs than in the baseline
// (baselineTimesLostRise): those times leave such runs out, and no other
// default metric counts an untimed one. A transaction's own runs show losses
// spread over many steps, or hidden in a step that runs far more often; they
// are named only when no step of the group is. Of chosen steps only their own
// runs count. Chosen transactions are held by any step of their group, but only
// when one of them lost clearly more runs itself: a step's row does not say
// which transaction held it. A transaction cannot tell a run whose screen was
// already there from a lost one, so the group's number of such step runs bounds
// its losses: it is held when even its fewest rose against the baseline's most,
// let go when even its most did not rise against the baseline's fewest, and
// otherwise the steps decide, all of the group's. Then a step that the baseline
// does not have by name holds it too when it clearly lost runs
// (baselineUnmatchedStepLost), whatever a step only the baseline has lost: the
// two may be one renamed step or not. A step only the baseline has holds
// nothing by itself, as the current times leave none of its runs out. The counts
// are the whole run's, over all devices of the group, so another iPad in the
// baseline changes nothing. Only device rows are held: a mapping can give an
// HTTP group the name. The evidence names no row.
func holdBaselineTimesForLostDeviceRuns(s *BaselineComparisonSnapshot, metrics []string, v *BaselineRegressionVerdict) {
	anyIdentity := s.Request
	anyIdentity.RegressionIdentities = nil
	transactions := s.Request.Population == "transaction"
	chosenTransactions := transactions && len(s.Request.RegressionIdentities) > 0
	for _, b := range s.Baselines {
		current, baseline := s.deviceRuns[s.Current.ID], s.deviceRuns[b.ID]
		steps := slices.SortedFunc(maps.Keys(current), func(x, y baselineDeviceStep) int {
			return cmp.Or(cmp.Compare(x.group, y.group), cmp.Compare(x.step, y.step))
		})
		// Each group's step runs whose screen was already there.
		alreadyIn := func(of map[baselineDeviceStep]*baselineDeviceStepRuns) map[string]int64 {
			already := map[string]int64{}
			for step, runs := range of {
				already[step.group] += runs.already
			}
			return already
		}
		currentAlready, baselineAlready := alreadyIn(current), alreadyIn(baseline)
		for _, metric := range metrics {
			if metric != "successful_mean" && metric != "successful_p95" && metric != "successful_p99" {
				continue
			}
			points := baselineTimesLostPoints(metric, s.Policy)
			hold := func(reason string) {
				v.Unavailable++
				v.Evidence = append(v.Evidence, BaselineRegressionEvidence{BaselineID: b.ID, Metric: metric, Status: "not_evaluated", Reason: reason})
			}
			lost := map[string]bool{}    // the groups whose steps hold the chosen transactions
			unclear := map[string]bool{} // the groups whose steps decide
			var own []baselineDeviceStep
			ownRose := map[baselineDeviceStep]string{}
			for _, row := range s.Transactions {
				if !transactions || !baselineRegressionSelects(s.Request, row) || !strings.EqualFold(strings.TrimSpace(row.Protocol), "appium") {
					continue
				}
				runs := func(of map[baselineDeviceStep]*baselineDeviceStepRuns) *baselineDeviceStepRuns {
					return cmp.Or(of[baselineDeviceStep{row.Group, row.Name, true}], of[baselineDeviceStep{row.Group, "", true}])
				}
				key := baselineDeviceStep{row.Group, row.Name, true}
				a, b, x, y := runs(current), runs(baseline), currentAlready[row.Group], baselineAlready[row.Group]
				if x+y > 0 && (a == nil || b == nil || baselineTimesLostRise(key, a, b.withoutAlready(y), points) != "") {
					// It may have lost more: the steps decide.
					lost[row.Group], unclear[row.Group] = true, true
				}
				// A transaction has a row for each load window.
				if rose := baselineTimesLostRise(key, a.withoutAlready(x), b, points); rose != "" && ownRose[key] == "" {
					lost[row.Group], ownRose[key] = true, rose
					own = append(own, key)
				}
			}
			named := map[string]bool{} // the groups with a step that lost more runs
			for _, step := range steps {
				row := BaselineComparisonRow{Name: step.step, Group: step.group, Protocol: "appium"}
				selected := baselineRegressionSelects(s.Request, row)
				if chosenTransactions {
					selected = lost[step.group] && baselineRegressionSelects(anyIdentity, row)
				}
				if step.transaction || !selected {
					continue
				}
				rose := baselineTimesLostRise(step, current[step], baseline[step], points)
				if baseline[step] == nil && unclear[step.group] {
					rose = baselineUnmatchedStepLost(step, current[step], points)
				}
				if rose != "" {
					named[step.group] = true
					hold(rose)
				}
			}
			for _, key := range own {
				if !named[key.group] {
					hold(ownRose[key])
				}
			}
		}
	}
}

// baselineDeviceGroupSelected says whether the verdict is about a device group
// that measured nothing. It is when the acceptance groups name it. Otherwise
// chosen steps or transactions are not known to be the group's then, unless the
// baseline has them, so one that no compared row has may be; one that only
// other groups have is theirs.
func baselineDeviceGroupSelected(s *BaselineComparisonSnapshot, group string) bool {
	anyIdentity := s.Request
	anyIdentity.RegressionIdentities = nil
	if !baselineRegressionSelects(anyIdentity, BaselineComparisonRow{Group: group, Protocol: "appium"}) {
		return false
	}
	if len(s.Request.RegressionIdentities) == 0 || slices.Contains(s.Request.RegressionGroups, group) {
		return true
	}
	return slices.ContainsFunc(s.Request.RegressionIdentities, func(name string) bool {
		elsewhere := false
		for _, rows := range [][]BaselineComparisonRow{s.Transactions, s.Devices} {
			for _, row := range rows {
				if row.Name != name {
					continue
				}
				if row.Group == group {
					return true
				}
				elsewhere = true
			}
		}
		return !elsewhere
	})
}

// holdBaselineForMissingDeviceRuns keeps a verdict from passing when devices of
// a judged group measured nothing, or clearly less because their session or an
// init step failed or their data ran out. Such a gap leaves no step row: there
// is one row for each failed attempt, however many runs it cost. So the attempts
// hold nothing by themselves.
//
// A group whose devices measured nothing in the current run holds every metric,
// whatever the baseline did: no row stands for it when the baseline measured
// nothing either. Init and teardown steps measure nothing, but a script that has
// no others is not held for that alone (nothingMeasured). Otherwise only the
// response times and the error rate are held, as the throughput judges fewer
// runs itself: when clearly more of the group's
// devices than in the baseline never opened a session, or when it has such rows
// and what is judged ran clearly less often, by the limits of
// baselineTimesLostRise. A row of the shared init counts for that
// only when fewer devices than in the baseline have rows (a generator whose
// shared init failed starts none). What is judged is compared over the steps
// (transactions) both runs have, so that a new or removed one is not taken for
// missing runs, and without the runs of init and teardown. The evidence names no
// row.
func holdBaselineForMissingDeviceRuns(s *BaselineComparisonSnapshot, metrics []string, v *BaselineRegressionVerdict) {
	transactions := s.Request.Population == "transaction"
	currentFaults := s.deviceFaults[s.Current.ID]
	for _, b := range s.Baselines {
		current, baseline := s.deviceRuns[s.Current.ID], s.deviceRuns[b.ID]
		for _, group := range slices.Sorted(maps.Keys(currentFaults)) {
			faults := currentFaults[group]
			hold := func(metric, reason string) {
				v.Unavailable++
				v.Evidence = append(v.Evidence, BaselineRegressionEvidence{BaselineID: b.ID, Metric: metric, Status: "not_evaluated", Reason: reason})
			}
			if nothing := faults.nothingMeasured(); nothing != "" {
				if baselineDeviceGroupSelected(s, group) {
					for _, metric := range metrics {
						hold(metric, baselineDeviceNothingMeasured+": group "+group+", "+nothing)
					}
				}
				continue
			}
			never, users := faults.neverOpened()
			var neverBefore, usersBefore int64
			if before := s.deviceFaults[b.ID][group]; before != nil {
				neverBefore, usersBefore = before.neverOpened()
			}
			happened := faults.missingRunsText(false)
			if happened == "" && users < usersBefore {
				happened = faults.missingRunsText(true)
			}
			if happened == "" {
				continue
			}
			judged := func(step baselineDeviceStep) bool {
				return step.group == group && step.transaction == transactions && baselineRegressionSelects(s.Request, BaselineComparisonRow{Name: step.step, Group: group, Protocol: "appium"})
			}
			var ran, ranBefore, all, allBefore int64
			selected := false
			for step, runs := range current {
				if judged(step) {
					selected = true
					all += runs.runs - runs.lifecycle
				}
			}
			for step, runs := range baseline {
				if !judged(step) {
					continue
				}
				selected = true
				allBefore += runs.runs - runs.lifecycle
				if now := current[step]; now != nil {
					ran += now.runs - now.lifecycle
					ranBefore += runs.runs - runs.lifecycle
				}
			}
			if !selected {
				continue
			}
			if ranBefore == 0 {
				ran, ranBefore = all, allBefore
			}
			for _, metric := range metrics {
				what := "response times leave"
				switch metric {
				case "successful_mean", "successful_p95", "successful_p99":
				case "error_rate_pct":
					what = "error rate leaves"
				default:
					continue
				}
				points := baselineTimesLostPoints(metric, s.Policy)
				// One device is a whole device: no least number of them.
				if over := never*usersBefore - neverBefore*users; over > 0 && 100*float64(over)/float64(users*usersBefore) >= points {
					hold(metric, fmt.Sprintf("%s: %s against %s, in group %s. The %s their runs out", baselineDevicesUnopened, baselineDeviceShare(never, users), baselineDeviceShare(neverBefore, usersBefore), group, what))
				} else if missing := ranBefore - ran; ranBefore > 0 && baselineDeviceClearlyMore(missing, ranBefore, 0, ranBefore, points) {
					hold(metric, fmt.Sprintf("%s: %d against %d (%.1f%% fewer), on all devices of group %s. In the current run %s. The %s these runs out", baselineDeviceRunsMissing, ran, ranBefore, 100*float64(missing)/float64(ranBefore), group, happened, what))
				}
			}
		}
	}
}

// baselineDeviceFindings lists device step times that changed past the
// latency thresholds, as transaction findings do, and device steps whose
// failed share rose clearly (baselineDeviceFailedRise).
func baselineDeviceFindings(out *BaselineComparisonSnapshot) []BaselineComparisonFinding {
	var findings []BaselineComparisonFinding
	for _, row := range out.Devices {
		if row.Current == nil || row.Current.Device == nil || row.Current.Device.Step == "" {
			continue
		}
		for _, b := range out.Baselines {
			cell, ok := row.Baselines[b.ID]
			if !ok || cell.Measurement == nil {
				continue
			}
			rose := cmp.Or(baselineDeviceFailedRise(row.Current, cell.Measurement, out.Policy.ErrorPoints), baselineDeviceUntimedRise(row.Current, cell.Measurement, out.Policy.ErrorPoints))
			if rose != "" {
				// What holds back a step's times does not hold back its
				// failed share.
				status := "changed"
				if slices.ContainsFunc(cell.Qualification, func(q string) bool {
					return q != rose && q != baselineDeviceTooFewSamples && !strings.HasPrefix(q, baselineDeviceBaselineLost) && !baselineTimesOnly(q)
				}) {
					status = "unverified"
				}
				metric := "device failed runs"
				if strings.HasPrefix(rose, baselineDeviceUntimedRose) {
					metric = "device runs not timed"
				}
				findings = append(findings, BaselineComparisonFinding{BaselineID: b.ID, RowID: row.ID, Category: "device", Metric: metric, Message: fmt.Sprintf("%s / %s: %s", row.Device, row.Name, rose), Status: status})
			}
			if cell.Delta == nil {
				continue
			}
			changed := math.Abs(*cell.Delta) >= out.Policy.LatencyMs && *cell.Delta != 0 && (cell.DeltaPct == nil || math.Abs(*cell.DeltaPct) >= out.Policy.LatencyPct)
			if !changed {
				continue
			}
			metric := "device UI P90"
			if baselineDevicePairMetric(row.Current, cell.Measurement) == baselineDeviceLaunchP90Metric {
				metric = "device launch P90"
			}
			change := fmt.Sprintf("%+v ms", comparisonNumber(*cell.Delta))
			if cell.DeltaPct != nil {
				change += fmt.Sprintf(" (%+.1f%%)", *cell.DeltaPct)
			}
			status := "changed"
			message := fmt.Sprintf("%s / %s: %s %s", row.Device, row.Name, metric, change)
			// A step that got slower although its slowest runs are missing
			// got slower; one that got faster may only have lost them.
			// Likewise a step faster than a baseline that lost more runs, or
			// slower than those could explain.
			limits := slices.DeleteFunc(slices.Clone(cell.Qualification), func(q string) bool {
				return q == rose && *cell.Delta > 0 || strings.HasPrefix(q, baselineDeviceBaselineLost) && (*cell.Delta < 0 || !baselineDeviceLossExplains(row.Current, cell.Measurement, baselineDevicePairMetric(row.Current, cell.Measurement), out.Policy))
			})
			if len(limits) > 0 {
				status = "unverified"
				own, runWide := baselineDeviceOwnQualifications(out, b.ID, limits)
				if len(runWide) > 0 {
					own = append([]string{baselineDeviceRunsDiffer}, own...)
				}
				message += "; limited comparability (" + strings.Join(own, "; ") + ")"
			}
			findings = append(findings, BaselineComparisonFinding{BaselineID: b.ID, RowID: row.ID, Category: "device", Metric: metric, Message: message, Status: status})
		}
	}
	return findings
}
