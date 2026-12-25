package api

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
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
	// them, so a slower current P90 is not judged.
	baselineDeviceBaselineLost = "The baseline had more runs that failed or were not timed"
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
			if d.FailureReason != "" {
				device.Unavailable += ": " + d.FailureReason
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
// lost clearly more runs, failed or not timed ("" when it did not).
func baselineDeviceBaselineLostMore(current, baseline *BaselineMeasurement, points float64) string {
	a, b, ok := baselineDeviceStepPair(current, baseline)
	if !ok {
		return ""
	}
	lostA, lostB := a.Failed+baselineDeviceNotTimed(a), b.Failed+baselineDeviceNotTimed(b)
	if !baselineDeviceClearlyMore(lostB, b.Runs, lostA, a.Runs, points) && !baselineDeviceClearlyMore(b.Failed, b.Runs, a.Failed, a.Runs, points) {
		return ""
	}
	return fmt.Sprintf("%s: %s against %s in the current run. A slower P90 is not judged, as the baseline's leaves those runs out", baselineDeviceBaselineLost, baselineDeviceShare(lostB, b.Runs), baselineDeviceShare(lostA, a.Runs))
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
			return fmt.Sprintf("%s, VUser %d", key.group, key.vuser)
		}
		return fmt.Sprintf("%s (%s, VUser %d)", key.label, key.group, key.vuser)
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
// pass either: its P90 leaves the failed runs out. It can still regress.
func evaluateBaselineDeviceRegression(s *BaselineComparisonSnapshot, metrics []string, v *BaselineRegressionVerdict) {
	type pair struct{ baseline, metric string }
	judged := map[pair]bool{}
	for _, row := range s.Devices {
		if row.Current == nil || row.Current.Device == nil || row.Current.Device.Step == "" {
			continue
		}
		if len(s.Request.RegressionIdentities) > 0 && !slices.Contains(s.Request.RegressionIdentities, row.Name) {
			continue
		}
		if len(s.Request.RegressionProtocols) > 0 && !slices.Contains(s.Request.RegressionProtocols, row.Protocol) {
			continue
		}
		// Groups select the device observer group, as they select a
		// transaction's workload group.
		if len(s.Request.RegressionGroups) > 0 && !slices.Contains(s.Request.RegressionGroups, row.Group) {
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
				delta := current - baseline
				pct, absolute := s.Policy.LatencyPct, s.Policy.LatencyMs
				if baseline == 0 && absolute == 0 {
					e.Reason = "Baseline zero requires an absolute threshold"
					v.Unavailable++
					v.Evidence = append(v.Evidence, e)
					continue
				}
				regression := delta > 0 && delta >= absolute && (pct == 0 || baseline == 0 || 100*delta/math.Abs(baseline) >= pct)
				e.Current, e.Baseline = &current, &baseline
				// A slower time against a baseline that lost more runs says
				// nothing; an equal or faster one is still no regression.
				if regression && lost != "" {
					e.Status, e.Reason = "not_evaluated", lost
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
				}
				v.Evidence = append(v.Evidence, e)
			}
		}
	}
	// A requested device metric that no row compared with a baseline is not
	// a pass against that baseline, whatever the others gave.
	currentRows := slices.ContainsFunc(s.Devices, func(row BaselineComparisonRow) bool { return row.Current != nil })
	for _, b := range s.Baselines {
		baselineRows := slices.ContainsFunc(s.Devices, func(row BaselineComparisonRow) bool { return row.Baselines[b.ID].Measurement != nil })
		for _, metric := range metrics {
			if !isBaselineDeviceMetric(metric) || judged[pair{b.ID, metric}] {
				continue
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
			// Likewise a step faster than a baseline that lost more runs.
			limits := slices.DeleteFunc(slices.Clone(cell.Qualification), func(q string) bool {
				return q == rose && *cell.Delta > 0 || strings.HasPrefix(q, baselineDeviceBaselineLost) && *cell.Delta < 0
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
