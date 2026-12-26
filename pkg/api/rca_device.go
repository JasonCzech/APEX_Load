package api

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// maxDeviceMetricsNamed bounds the metrics or labels a device limitation names.
const maxDeviceMetricsNamed = 5

// maxDeviceCells bounds the bucket sums one archive's device collector holds
// (24 bytes each). A variable so tests can reach it.
var maxDeviceCells = 1 << 19

// deviceMeasured is a metric of a device label or a hub.
type deviceMeasured struct {
	of     string
	metric int
}

// The metrics read from the steps' rows, by their place in rca.DeviceMetrics.
var deviceUITime, deviceHubRTT, deviceCommandTime = deviceMetricIndex(rca.DeviceUITime), deviceMetricIndex(rca.DeviceHubRTT), deviceMetricIndex(rca.DeviceCommandTime)

func deviceMetricIndex(name string) int {
	return slices.IndexFunc(rca.DeviceMetrics, func(m rca.DeviceMetric) bool { return m.Name == name })
}

// deviceCollector reads, in the single row pass, which actions each device ran,
// which VUsers reported each device label, and what the steps recorded of their
// time: until the next screen showed, by device, and of the way to the devices,
// by hub. A step's row names the device only when its session's record, samples
// or crash counts came with it, so a VUser's rows are taken
// to be of the device it last named, and those before it named one of the
// first.
type deviceCollector struct {
	runs map[rca.GraphRun]bool
	// vusers are the device observer VUsers, by lifetime.
	vusers map[timeAnatomyIdentity]*deviceVUser
	// labels count each label's VUsers as the device SLAs do.
	labels *metricSLADeviceSessions
	// held is how many runs wait for a VUser to name its device.
	held int
	// unplaced says some rows of a device could not be placed on one, and
	// anonymous that some named no VUser, so a label may have more than are
	// counted.
	unplaced, anonymous bool

	rows  rcaRowWindows
	cells map[deviceMeasured][]deviceCell
	// screens are the times the steps of each device took to show their screen,
	// and peer the collector of the run it is compared with; baseline says that
	// this one is the earlier of the two.
	screens  map[deviceScreen]*deviceScreenTimes
	peer     *deviceCollector
	baseline bool
	// hubTimes says, by "action/<name>" and "transaction/<name>", whether the
	// round trip to a hub is part of their time.
	hubTimes map[string]*hubTimes
	// hubs are the dependency nodes of the hubs measured.
	hubs map[string]string
	// size is how many cells are held, those of VUsers whose device is not
	// known yet included, and cut how many times were left out for the bound.
	size, cut int
	// refused are the sessions the hubs did not open.
	refused refusedSessions
	// kinds are the models of the devices driven.
	kinds *deviceKinds

	// judges are the groups' response-time targets, and targets how the steps
	// of each device did against them.
	judges  map[string]*dsl.TransactionSLAJudge
	targets map[deviceTarget]rca.TargetDevice
}

// deviceTarget is a transaction's response-time target, and a device judged by
// it.
type deviceTarget struct{ group, transaction, device string }

type deviceVUser struct {
	label   string
	pending map[rca.GraphRun]bool
	// screens are the UI times of the steps before the first that named the
	// device.
	screens map[deviceScreen]*deviceScreenTimes
	// targets are how those steps did against their targets.
	targets map[deviceTarget]rca.TargetDevice
}

func newDeviceCollector(manifest *RunArchiveManifest, summaries []IntervalSummaryRecord) *deviceCollector {
	return &deviceCollector{runs: map[rca.GraphRun]bool{}, vusers: map[timeAnatomyIdentity]*deviceVUser{}, labels: newMetricSLADeviceSessions(nil),
		rows: newRCARowWindows(manifest, summaries), cells: map[deviceMeasured][]deviceCell{}, screens: map[deviceScreen]*deviceScreenTimes{}, hubTimes: map[string]*hubTimes{}, hubs: map[string]string{}, kinds: newDeviceKinds(summaries),
		judges: transactionSLAJudgesFromManifest(manifest), targets: map[deviceTarget]rca.TargetDevice{}}
}

// note adds a step's time to cells, within the bound.
func (c *deviceCollector) note(cells []deviceCell, bucket int, ms float64) []deviceCell {
	at, found := findDeviceCell(cells, bucket)
	if !found && c.size >= maxDeviceCells {
		c.cut++
		return cells
	}
	if !found {
		c.size++
		cells = slices.Insert(cells, at, deviceCell{bucket: bucket})
	}
	cells[at].count++
	cells[at].sum += ms
	return cells
}

// timed reads what a step recorded of its time. A launch's command is the app
// starting, so it says nothing of the way there; a launch's time is in the
// summaries. A hub whose round trip could not be measured is recorded as 0.
func (c *deviceCollector) timed(tx *TransactionEvent, vuser *deviceVUser) {
	timing, _ := tx.ProtocolEvidence[deviceStepEvidenceKey].(map[string]any)
	window := c.rows.index(tx)
	if timing == nil && tx.PropertyDimensions[protocol.DeviceTransitionDimension] == "" {
		return
	}
	c.hubTime(tx, timing)
	if window < 0 {
		return
	}
	bucket := int(c.rows.windows[window].start.Sub(c.rows.windows[0].start) / rca.DeviceMetrics[deviceUITime].Pool.Buckets[0])
	c.screen(tx, timing, bucket, vuser)
	hub := strings.TrimSpace(tx.DependencyTarget)
	if _, launch := tx.ProtocolEvidence[deviceLaunchEvidenceKey]; launch || hub == "" {
		return
	}
	for _, metric := range []int{deviceHubRTT, deviceCommandTime} {
		if ms := deviceEvidenceNumber(timing, rca.DeviceMetrics[metric].Name); ms != nil && *ms > 0 {
			key := deviceMeasured{hub, metric}
			c.cells[key] = c.note(c.cells[key], bucket, *ms)
			c.hubs[hub] = rca.DependencyNodeID(rca.DependencyLabel(tx.DependencyType, tx.DependencyTarget))
		}
	}
}

// judge counts how a transaction of a VUser did against its response-time
// target, as the run's own judgement does. What is past the bound, or of a VUser
// that never names its device, is of no device missed lists.
func (c *deviceCollector) judge(tx *TransactionEvent, vuser *deviceVUser) {
	group := strings.TrimSpace(tx.Group)
	of := c.judges[group]
	if of == nil {
		return
	}
	decision := of.JudgeSample(tx.BusinessTransaction, tx.ActionName, tx.Success, tx.DurationMs, tx.PropertyDimensions)
	judged := rca.TargetDevice{Judged: 1}
	switch decision.Judgement {
	case dsl.TransactionSLAMet:
	case dsl.TransactionSLAMissed:
		judged.Missed = 1
	default:
		return
	}
	key := deviceTarget{group, foldedTransaction(decision.Transaction), vuser.label}
	if vuser.label != "" {
		c.count(c.targets, key, judged)
		return
	}
	if vuser.targets == nil {
		vuser.targets = map[deviceTarget]rca.TargetDevice{}
	}
	c.count(vuser.targets, key, judged)
}

func (c *deviceCollector) count(in map[deviceTarget]rca.TargetDevice, key deviceTarget, more rca.TargetDevice) {
	sum, held := in[key]
	if !held && len(in) >= maxGraphCalls {
		return
	}
	in[key] = rca.TargetDevice{Label: key.device, Judged: sum.Judged + more.Judged, Missed: sum.Missed + more.Missed}
}

// missed lists the devices that missed a response-time target most, and counts
// the misses that are of none of them.
func (c *deviceCollector) missed(r TransactionResponseTimeSLAResult) ([]rca.TargetDevice, int64) {
	if c == nil || r.MissedCount == 0 {
		return nil, 0
	}
	var out []rca.TargetDevice
	for key, device := range c.targets {
		if key.group == strings.TrimSpace(r.Group) && key.transaction == foldedTransaction(r.Transaction) && device.Missed > 0 {
			out = append(out, device)
		}
	}
	if len(out) == 0 {
		return nil, 0
	}
	slices.SortFunc(out, func(a, b rca.TargetDevice) int {
		return cmp.Or(cmp.Compare(b.Missed, a.Missed), cmp.Compare(a.Judged, b.Judged), cmp.Compare(a.Label, b.Label))
	})
	out = out[:min(len(out), rca.MaxTargetDevices)]
	elsewhere := r.MissedCount
	for _, device := range out {
		elsewhere -= device.Missed
	}
	return out, max(0, elsewhere)
}

// name gives a VUser its device, and that what came before it was named.
func (c *deviceCollector) name(vuser *deviceVUser, label string) {
	vuser.label = label
	for run := range vuser.pending {
		run.Device = label
		c.ran(run)
	}
	c.held -= len(vuser.pending)
	clear(vuser.pending)
	for key, judged := range vuser.targets {
		key.device = label
		c.count(c.targets, key, judged)
	}
	vuser.targets = nil
	c.screensOf(vuser)
}

func (c *deviceCollector) add(tx *TransactionEvent) {
	if deviceSessionFailure(tx) {
		c.refused.add(tx, c.failedIn(tx))
		return
	}
	if tx.ActionName == metricSLADeviceSessionAction {
		c.refused.named++
	}
	var opened string
	if record, has := tx.ProtocolEvidence[deviceprovider.EvidenceKey]; has {
		opened = c.kinds.add(tx.Group, tx.VUserID, record)
	}
	device := deviceMetricsOf(tx)
	observed := device != nil || strings.EqualFold(strings.TrimSpace(tx.DependencyType), "appium")
	if !observed && len(c.vusers) == 0 {
		return
	}
	identity, quality := timeAnatomyIdentityOf(tx.Group, tx.VUserID, tx.VUserLifetime)
	action := tx.ActionName != "" && eventPopulation(tx.Population, tx.BusinessTransaction, tx.DependencyType) == "action"
	if quality == timeAnatomyIdentityNone {
		if action {
			c.timed(tx, nil)
		}
		c.unplaced, c.anonymous = c.unplaced || observed, c.anonymous || observed
		return
	}
	vuser := c.vusers[identity]
	if vuser == nil {
		if !observed {
			return
		}
		if len(c.vusers) >= maxDeviceSessionAttempts {
			if action {
				c.timed(tx, nil)
			}
			c.unplaced, c.anonymous = true, true
			return
		}
		vuser = &deviceVUser{pending: map[rca.GraphRun]bool{}}
		c.vusers[identity] = vuser
	}
	// A session's record names its device too, where no sample, launch or crash
	// watch does.
	if device != nil && strings.TrimSpace(device.DeviceLabel) != "" {
		opened = protocol.DeviceSummaryLabel(device.DeviceLabel)
	}
	if opened != "" {
		c.name(vuser, opened)
		c.labels.noteLabel(vuser.label, deviceSessionKey{group: tx.Group, vuser: tx.VUserID})
	}
	c.judge(tx, vuser)
	if !action {
		return
	}
	c.timed(tx, vuser)
	run := rca.GraphRun{Transaction: tx.SourceTransaction, Action: tx.ActionName, Device: vuser.label}
	switch {
	case run.Device != "":
		c.ran(run)
	case vuser.pending[run]:
	case c.held >= maxGraphCalls:
		c.unplaced = true
	default:
		vuser.pending[run] = true
		c.held++
	}
}

func (c *deviceCollector) ran(run rca.GraphRun) {
	if c.runs[run] {
		return
	}
	if len(c.runs) >= maxGraphCalls {
		c.unplaced = true
		return
	}
	c.runs[run] = true
}

// list returns the actions each device ran, and whether some rows of a device
// could not be placed on one.
func (c *deviceCollector) list() ([]rca.GraphRun, bool) {
	runs := slices.SortedFunc(maps.Keys(c.runs), func(a, b rca.GraphRun) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.Transaction, b.Transaction), cmp.Compare(a.Action, b.Action))
	})
	return runs, c.unplaced || c.held > 0
}

// oneSession reports whether a label's samples are known to be of one VUser's
// session, so that its memory is one app's.
func (c *deviceCollector) oneSession(label string) bool {
	return c != nil && !c.anonymous && len(c.labels.users[label]) == 1 && !c.labels.shared(label)
}

// sharedLabels lists the labels that several VUsers' sessions reported and that
// name a kind of device, not one: a server that returns no serial gives none.
func (c *deviceCollector) sharedLabels() []string {
	var out []string
	for label := range c.labels.users {
		if c.labels.shared(label) && !c.kinds.tagged(label) {
			out = append(out, label)
		}
	}
	slices.Sort(out)
	return out
}

// deviceCell is a device metric's samples in one of the narrowest buckets.
type deviceCell struct {
	bucket int
	count  int64
	sum    float64
}

// findDeviceCell is where a bucket's cell is, or goes.
func findDeviceCell(cells []deviceCell, bucket int) (at int, found bool) {
	return slices.BinarySearchFunc(cells, bucket, func(c deviceCell, b int) int { return cmp.Compare(c.bucket, b) })
}

// deviceCells joins cells of adjacent buckets, every wide of them.
func deviceCells(cells []deviceCell, wide int) []deviceCell {
	var out []deviceCell
	for _, c := range cells {
		c.bucket /= wide
		if n := len(out); n > 0 && out[n-1].bucket == c.bucket {
			out[n-1].count += c.count
			out[n-1].sum += c.sum
			continue
		}
		out = append(out, c)
	}
	return out
}

// medianDeviceSamples is how many samples the median bucket held, from the
// first that held one to the last.
func medianDeviceSamples(cells []deviceCell) int64 {
	if len(cells) == 0 {
		return 0
	}
	counts := make([]int64, cells[len(cells)-1].bucket-cells[0].bucket+1)
	for _, c := range cells {
		counts[c.bucket-cells[0].bucket] = c.count
	}
	slices.Sort(counts)
	return counts[(len(counts)-1)/2]
}

// addDeviceMetricSeries adds, per device label, what its observer sampled of
// the app's CPU share, memory and frames and the battery's temperature: the
// average of each bucket's samples, weighted by how many there were, on the
// narrowest buckets whose median holds enough (rca.DevicePool). Samples are
// archived with the step after them, so a value can be late by one step but
// never early. No growth is claimed of a label several sessions reported, and
// labels that stand for no single device are left out.
//
// The times its launches and steps took are symptoms, and the time to reach the
// devices through each hub a cause. That is the hub's round trip where steps
// recorded it. Elsewhere the time of the steps' commands stands in for it, which
// is detail beside a round trip: what it has over it, the device or the app
// took.
func addDeviceMetricSeries(reader *rcaSeriesReader, manifest *RunArchiveManifest, summaries []IntervalSummaryRecord, devices *deviceCollector) []rca.Limitation {
	windows := archiveIntervalWindows(summaries)
	if reader == nil || len(windows) == 0 {
		return nil
	}
	origin := windows[0].start
	cells := map[deviceMeasured][]deviceCell{}
	folded := map[string]bool{}
	missing := deviceSampleTotals(summaries)
	widths := make([]time.Duration, 0, len(windows))
	for _, w := range windows {
		widths = append(widths, w.end.Sub(w.start))
		summary := summaries[w.summary].Device
		if summary == nil {
			continue
		}
		for label, device := range summary.Devices {
			if device == nil {
				continue
			}
			for i, m := range rca.DeviceMetrics {
				found := device.Metrics[m.Name]
				if found == nil || found.Count <= 0 || !finiteNonNegative(found.Avg) {
					continue
				}
				if label == protocol.DeviceSummaryOtherLabel || label == protocol.DeviceSummaryUnknownLabel {
					folded[label] = true
					continue
				}
				key, bucket := deviceMeasured{label, i}, int(w.start.Sub(origin)/m.Pool.Buckets[0])
				of := cells[key]
				if n := len(of); n == 0 || of[n-1].bucket != bucket {
					of = append(of, deviceCell{bucket: bucket})
				}
				last := &of[len(of)-1]
				last.count += found.Count
				last.sum += found.Avg * float64(found.Count)
				cells[key] = of
			}
		}
	}
	slices.Sort(widths)
	width := widths[len(widths)/2]
	file := "interval_summaries.jsonl"
	if manifest != nil && manifest.IntervalSummariesFile != "" {
		file = manifest.IntervalSummariesFile
	}
	var out []rca.Limitation
	rowsFile := "transactions.jsonl"
	if manifest != nil && manifest.TransactionsFile != "" {
		rowsFile = manifest.TransactionsFile
	}
	// elsewhere are the devices that ran no step the other run did.
	var elsewhere map[string]bool
	if devices != nil {
		var cut int
		var screens map[deviceMeasured][]deviceCell
		screens, elsewhere, cut = devices.screenCells()
		maps.Copy(cells, devices.cells)
		maps.Copy(cells, screens)
		if cut > 0 {
			out = append(out, rca.Limitation{Code: limitationDetectionEvidenceCut, Detail: fmt.Sprintf("the time until their screens showed was judged for the %d devices that ran the most steps, and not for %d more", rca.MaxDeviceTimeLabels, cut)})
		}
		if devices.cut > 0 {
			out = append(out, rca.Limitation{Code: limitationDetectionEvidenceCut, Detail: fmt.Sprintf("%d device step times were left out, to stay within the collector's memory bound", devices.cut)})
		}
	}
	if devices != nil {
		out = append(out, devices.refused.addSeries(reader, devices.rows.windows, devices.rows.base, rowsFile)...)
	}
	var sparse, launches, shared, unmeasured []string
	ambiguous := map[string]bool{}
	if devices != nil {
		for _, label := range devices.sharedLabels() {
			ambiguous[label] = true
		}
	}
	mixed := map[string]bool{}
	trips := map[string]bool{}
	for _, key := range slices.SortedFunc(maps.Keys(cells), func(a, b deviceMeasured) int {
		return cmp.Or(cmp.Compare(a.of, b.of), cmp.Compare(a.metric, b.metric))
	}) {
		m := rca.DeviceMetrics[key.metric]
		if m.Sampled() && ambiguous[key.of] {
			mixed[key.of] = true
		}
		if m.Kind == signatures.KindDeviceMemory && !devices.oneSession(key.of) {
			shared = append(shared, key.of)
			continue
		}
		var bucket time.Duration
		var points []deviceCell
		for _, candidate := range m.Pool.Buckets {
			if candidate < width {
				continue
			}
			if joined := deviceCells(cells[key], int(candidate/m.Pool.Buckets[0])); medianDeviceSamples(joined) >= m.Pool.Samples {
				bucket, points = candidate, joined
				break
			}
		}
		if len(points) == 0 {
			if name := m.Name + " of " + key.of; m.Kind == "" && key.metric != deviceUITime {
				launches = append(launches, name)
			} else {
				sparse = append(sparse, name)
			}
			continue
		}
		template := &rca.Series{ID: m.SeriesID(key.of), Kind: rca.SeriesDeviceMetric, Role: rca.RoleCause, Measures: m.Kind, Unit: m.Unit,
			Observation: rca.ObservationInterval, Bucket: bucket, Evidence: rca.EvidenceRef{Kind: "interval", Locator: file + "#device=" + key.of}}
		if m.Kind == "" {
			template.Kind, template.Role = rca.SeriesLatency, rca.RoleSymptom
		}
		if share := missing[key.of].missingShare(); share > rca.DefaultValidityRules.DeviceSamplesMissing && m.Sampled() {
			template.MissingShare = share
		}
		if key.metric == deviceUITime {
			if elsewhere[key.of] && devices.baseline {
				continue
			} else if elsewhere[key.of] {
				template.Contract = deviceContractOwnScreens
			}
			template.Evidence = rca.EvidenceRef{Kind: "archive_row", Locator: rowsFile + "#device=" + key.of}
		}
		if m.Harness {
			template.Nodes = []string{devices.hubs[key.of]}
			template.Evidence = rca.EvidenceRef{Kind: "archive_row", Locator: rowsFile + "#hub=" + key.of}
			switch {
			case key.metric == deviceHubRTT:
				trips[key.of] = true
			case trips[key.of]:
				template.Role = rca.RoleDetail
			default:
				unmeasured = append(unmeasured, key.of)
			}
		}
		at := points[0].bucket
		for _, p := range points {
			for ; at < p.bucket; at++ {
				reader.add(template, rca.SeriesPoint{At: origin.Add(time.Duration(at) * bucket)})
			}
			reader.add(template, rca.SeriesPoint{At: origin.Add(time.Duration(at) * bucket), Value: p.sum / float64(p.count), Valid: true, Count: int32(min(p.count, 1<<31-1))})
			at++
		}
	}
	few := func(code, what string, names []string, pool rca.DevicePool, of string) {
		if len(names) > 0 {
			out = append(out, rca.Limitation{Code: code, Detail: fmt.Sprintf("%d %s were not judged: their buckets, even of %s, mostly held fewer than %d %s (%s)", len(names), what, pool.Buckets[len(pool.Buckets)-1], pool.Samples, of, namedSome(names))})
		}
	}
	few(rca.LimitationDeviceMetricSparse, "device metrics", sparse, rca.DeviceMetrics[deviceUITime].Pool, "samples")
	few(rca.LimitationDeviceLaunchSparse, "devices' launch times", launches, rca.DeviceMetrics[deviceMetricIndex(protocol.DeviceMetricLaunchColdMs)].Pool, "launches")
	if len(unmeasured) > 0 {
		out = append(out, rca.Limitation{Code: rca.LimitationDeviceHubRTTUnavailable, Detail: fmt.Sprintf("the round trip to %d device hubs was not measured often enough to judge, so the time of the steps' commands, which holds what the devices took too, stands in for it: only steps timed until their screen was ready, with the hub correction on, record it (%s)", len(unmeasured), namedSome(unmeasured))})
	}
	if len(shared) > 0 {
		out = append(out, rca.Limitation{Code: rca.LimitationDeviceLabelShared, Detail: fmt.Sprintf("%d device labels were not checked for memory growth: several VUsers reported each, or the rows do not say how many did, so its samples may be of several apps (%s)", len(shared), namedSome(shared))})
	}
	if len(mixed) > 0 {
		out = append(out, rca.Limitation{Code: rca.LimitationDeviceLabelShared, Detail: fmt.Sprintf("%d device labels were each reported by several VUsers' sessions and name no single device, so their CPU, frames and temperature are averages that may be of several, and explain a symptom with medium confidence at most (%s)", len(mixed), namedSome(slices.Sorted(maps.Keys(mixed))))})
	}
	var gaps []string
	for _, label := range slices.Sorted(maps.Keys(missing)) {
		if share := missing[label].missingShare(); share > rca.DefaultValidityRules.DeviceSamplesMissing {
			gaps = append(gaps, fmt.Sprintf("%.0f%% of %s", share*100, label))
		}
	}
	if len(gaps) > 0 {
		out = append(out, rca.Limitation{Code: rca.RuleDeviceSamplesMissing, Detail: fmt.Sprintf("more than %.0f%% of the samples due of %s were not taken or were lost, so a rise in what they sampled supports medium confidence at most and no rise says nothing (%s)", rca.DefaultValidityRules.DeviceSamplesMissing*100, reportCountNoun(int64(len(gaps)), "device", "devices"), namedSome(gaps))})
	}
	if devices != nil {
		var ios []string
		for _, label := range slices.Sorted(maps.Keys(devices.named())) {
			if iosDevice(label) && !slices.ContainsFunc(rca.DeviceMetrics, func(m rca.DeviceMetric) bool {
				return m.Sampled() && len(cells[deviceMeasured{label, deviceMetricIndex(m.Name)}]) > 0
			}) {
				ios = append(ios, label)
			}
		}
		if len(ios) > 0 {
			out = append(out, rca.Limitation{Code: rca.LimitationDeviceMetricsIOS, Detail: fmt.Sprintf("the app's CPU, memory and late frames, the battery's temperature and hangs of the app are not available on iOS, and an app crash there shows only when a step fails with the app gone, so none of these is ruled out for %s (%s)", reportCountNoun(int64(len(ios)), "device", "devices"), namedSome(ios))})
		}
	}
	if len(folded) > 0 {
		out = append(out, rca.Limitation{Code: rca.LimitationDeviceLabelsFolded, Detail: fmt.Sprintf("samples of devices without a label, or past the %d labels an interval keeps, were not judged: they are of no single device", protocol.MaxDeviceSummaryLabels)})
	}
	return out
}

// deviceSamples is how many of the sample rounds due were kept and are missing.
type deviceSamples struct{ kept, missing int64 }

func (s deviceSamples) missingShare() float64 { return rca.MissingShare(s.kept, s.missing) }

// deviceSampleTotals counts the sample rounds of each device label over the run.
// Long steps leave some out, so no shorter stretch is judged. A device that gave
// none of the metrics evidence is read from (an iOS one has only its battery's
// charge) is left out: nothing rests on its samples.
func deviceSampleTotals(summaries []IntervalSummaryRecord) map[string]deviceSamples {
	out, used := map[string]deviceSamples{}, map[string]bool{}
	for _, summary := range summaries {
		if summary.Device == nil {
			continue
		}
		for label, device := range summary.Device.Devices {
			if device == nil {
				continue
			}
			total := out[label]
			total.kept += device.SampleCount
			total.missing += device.SkippedTicks + device.DroppedSamples
			out[label] = total
			used[label] = used[label] || slices.ContainsFunc(rca.DeviceMetrics, func(m rca.DeviceMetric) bool {
				found := device.Metrics[m.Name]
				return m.Sampled() && found != nil && found.Count > 0
			})
		}
	}
	maps.DeleteFunc(out, func(label string, total deviceSamples) bool {
		return !used[label] && (total.kept > 0 || iosDevice(label))
	})
	return out
}

// iosDevice reports whether a device label is of an iOS device: a label holds
// the platform and its version between the model and the tag
// (deviceprovider.SessionRecord.DeviceLabel).
func iosDevice(label string) bool {
	return slices.ContainsFunc(strings.Split(label, " · "), func(part string) bool { return part == "iOS" || strings.HasPrefix(part, "iOS ") })
}

// platforms reports whether the run drove iOS devices, and any others.
func (c *deviceCollector) platforms() (ios, others bool) {
	if c == nil {
		return false, false
	}
	for label := range c.named() {
		ios, others = ios || iosDevice(label), others || !iosDevice(label)
	}
	return ios, others
}

// named are the labels of the devices driven, from the session records and the
// steps' rows.
func (c *deviceCollector) named() map[string]bool {
	out := map[string]bool{}
	for _, session := range c.kinds.sessions {
		out[session.labels[len(session.labels)-1]] = true
	}
	for _, vuser := range c.vusers {
		if vuser.label != "" {
			out[vuser.label] = true
		}
	}
	return out
}

func namedSome(names []string) string {
	if len(names) <= maxDeviceMetricsNamed {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:maxDeviceMetricsNamed], ", "), len(names)-maxDeviceMetricsNamed)
}
