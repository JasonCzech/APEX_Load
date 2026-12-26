package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// MP7.2: device SLAs (family "device") judge the device series a run's
// device observers report: the per-interval device summaries
// (protocol.DeviceSummary, one per reporting interval, per device label)
// that the archive keeps in its interval summaries and the controller
// persists as each interval row's device_json. A series is one device
// label; an SLA with no dimension judges every device and fails if any
// device does.
//
// A summary holds each metric's count, average, maximum and latest value
// per interval, never the samples themselves, so an interval counts as its
// samples (an average weighs each one) and a level's maximum is exact; no
// minimum is kept, which is why device SLAs judge avg or max only. Crashes
// and not-responding events are window counts (protocol.AddCrashCounts);
// the reader turns them into running totals from the SLA window's start,
// carried through every later interval, so the two counters are never
// sparse. Memory growth is each interval minus the device label's lowest
// known level in its first interval in the window (exact for one or two
// samples, else the lower of that interval's average and latest: see
// metricSLADeviceBase), battery drop its highest level there (the
// interval's maximum) minus each interval.
// Both are per label: a label two device sessions reported has no growth or
// drop (the archive's step rows say which VUsers reported each label).
//
// A sampled series' coverage counts from the label's first report in the
// window, so a device that joined late is judged on the span it was there;
// and to its last report only when its VUsers went on to another device or
// finished (metricSLADeviceSessions.ended). A device that went silent while
// its VUser kept running, or whose session was lost, counts to the window's
// end: a few early samples do not judge a run.

const (
	metricSLALiveDeviceUnreadMessage    = "device evidence could not be read for this refresh"
	metricSLALiveDeviceRowUnreadMessage = "a recorded device row could not be read; device SLAs are judged when the run ends"
	metricSLALiveAwaitingDeviceMessage  = "no device has reported yet: its session may still be opening, or device metrics and crash detection may be off"
	metricSLALiveDeviceRowsLostMessage  = "no device has reported in the intervals still kept; the run's earliest ones are no longer available, so the SLA is judged when the run ends"
)

// metricSLADeviceBucket is the coverage bucket of a device series: a sample
// round every 5 s by default, taken between steps, so a bucket of at least
// 30 s (and two reporting intervals) holds one unless a step or a stall ran
// that long.
func metricSLADeviceBucket(metricsIntervalSeconds int) time.Duration {
	return max(30*time.Second, 2*time.Duration(max(1, metricsIntervalSeconds))*time.Second)
}

// metricSLADeviceRow is the narrow projection of an archived interval
// summary that device evaluation needs.
type metricSLADeviceRow struct {
	Timestamp time.Time               `json:"timestamp"`
	Device    *protocol.DeviceSummary `json:"device"`
}

// metricSLADeviceSourceMetric is the stored device series a catalogue
// metric reads (counters read the label's crash counts instead).
func metricSLADeviceSourceMetric(metric string) string {
	switch metric {
	case analysis.DeviceSLAMetricMemPSS, analysis.DeviceSLAMetricMemPSSGrowth:
		return protocol.DeviceMetricMemPSSMB
	case analysis.DeviceSLAMetricCPU:
		return protocol.DeviceMetricCPUPct
	case analysis.DeviceSLAMetricBatteryDrop:
		return protocol.DeviceMetricBatteryPct
	case analysis.DeviceSLAMetricJankyFrames:
		return protocol.DeviceMetricJankyFramesPct
	}
	return ""
}

// metricSLADeviceSeries is one SLA's view of one device label.
type metricSLADeviceSeries struct {
	label string
	acc   *analysis.MetricSLASampleAccumulator
	// first is the device's base level in the window (growth and drop).
	first    float64
	hasFirst bool
	// intervals is how many reporting intervals a sampled series drew on.
	intervals int
	// total is a counter's running total since the window opened.
	total int64
}

// metricSLADeviceSpan is when a device label first and last reported.
type metricSLADeviceSpan struct{ first, last time.Time }

// metricSLADeviceSessions is what the archive's step rows say about the
// run's device sessions (finalization only; a live evaluation has none).
type metricSLADeviceSessions struct {
	sessions *archiveDeviceSessionAccumulator
	// users are the device observer VUsers that reported each label, at
	// most maxMetricSLADeviceLabelUsers of each (usersCut marks the labels
	// with more).
	users         map[string]map[deviceSessionKey]struct{}
	usersCut      map[string]bool
	usersOverflow bool
	// vusers is where each device observer VUser's step rows ended, at most
	// maxDeviceSessionAttempts of them.
	vusers map[deviceSessionKey]*metricSLADeviceVUser
	// fault says why the step rows could not be read.
	fault string
}

// metricSLADeviceVUser is a device observer VUser's latest step row and the
// latest device label its rows reported ("" when none did).
type metricSLADeviceVUser struct {
	label   string
	labelAt time.Time
	last    time.Time
	// lost is set by a row that lost the device session, never opened one or
	// got no usable answer from the device server, as against a step that
	// failed on a device still there; it holds until a row shows the device
	// again.
	lost bool
}

// maxMetricSLADeviceSessionLabels bounds the labels whose VUsers are kept,
// and maxMetricSLADeviceLabelUsers the VUsers kept of one label.
const (
	maxMetricSLADeviceSessionLabels = 4096
	maxMetricSLADeviceLabelUsers    = 64
)

func newMetricSLADeviceSessions(groups []TestGroup) *metricSLADeviceSessions {
	sessions := newArchiveDeviceSessionAccumulator()
	sessions.watchAppiumGroups(groups)
	return &metricSLADeviceSessions{sessions: sessions, users: map[string]map[deviceSessionKey]struct{}{}, usersCut: map[string]bool{}, vusers: map[deviceSessionKey]*metricSLADeviceVUser{}}
}

// shared reports a label two or more device observer VUsers reported (or
// one the bound left untracked).
func (d *metricSLADeviceSessions) shared(label string) bool {
	users, seen := d.users[label]
	if !seen {
		return d.usersOverflow
	}
	return len(users) > 1
}

// unopened names the device observer VUsers whose session never opened,
// and counts any the session accumulator could not list. The session of a
// group's shared init is left out.
func (d *metricSLADeviceSessions) unopened() (names []string, more int) {
	list, omitted := d.sessions.unopened()
	for _, u := range list {
		if u.VUserID < 0 {
			// The group's shared init is no device observer of it: when its
			// session does not open, the run's own reason says so.
			continue
		}
		if u.DeviceSelector != nil {
			names = append(names, fmt.Sprintf("%s device %d", u.Group, u.DeviceSelector.Index))
		} else {
			names = append(names, fmt.Sprintf("%s VUser %d", u.Group, u.VUserID))
		}
	}
	return names, omitted
}

// silent are the device observer VUsers whose session opened but whose
// device no summary holds (reported): neither the label on their step rows
// nor their session record's. Their device metrics were off (or had no
// source) and nothing was watched for crashes.
func (d *metricSLADeviceSessions) silent(reported func(label string) bool) []deviceSessionKey {
	var keys []deviceSessionKey
	for key, vuser := range d.vusers {
		if vuser.label != "" && reported(vuser.label) {
			continue
		}
		row, recorded := d.sessions.rows[key]
		if attempt := d.sessions.attempts[key]; !recorded && (attempt == nil || !attempt.opened) {
			// Its session never opened: unopened lists it.
			continue
		}
		if recorded && reported(protocol.DeviceSummaryLabel(row.record.DeviceLabel)) {
			continue
		}
		keys = append(keys, key)
	}
	sortDeviceSessionKeys(keys)
	return keys
}

// recordedOn are the VUsers whose latest session record names a label.
func (d *metricSLADeviceSessions) recordedOn(label string) []deviceSessionKey {
	var keys []deviceSessionKey
	for key, row := range d.sessions.rows {
		if protocol.DeviceSummaryLabel(row.record.DeviceLabel) == label {
			keys = append(keys, key)
		}
	}
	sortDeviceSessionKeys(keys)
	return keys
}

func sortDeviceSessionKeys(keys []deviceSessionKey) {
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].group != keys[j].group {
			return keys[i].group < keys[j].group
		}
		return keys[i].vuser < keys[j].vuser
	})
}

// freezeUnavailable is why the sessions recorded on a label could not tell
// whether the app had frozen, each reason once and at most two of them.
func (d *metricSLADeviceSessions) freezeUnavailable(label string) string {
	if d == nil {
		return ""
	}
	var reasons []string
	for _, key := range d.recordedOn(label) {
		if reason := d.sessions.rows[key].record.FreezeCheckUnavailable; reason != "" && len(reasons) < 2 && !slices.Contains(reasons, reason) {
			reasons = append(reasons, reason)
		}
	}
	return strings.Join(reasons, "; ")
}

// metricSLADeviceHangText is metricSLADeviceHangNotMeasured with the sessions'
// own reason, when they gave one.
func metricSLADeviceHangText(reason string) string {
	return deviceNotRespondingText(reason) + strings.TrimPrefix(metricSLADeviceHangNotMeasured, protocol.DeviceNotRespondingNotMeasured)
}

// noCrashCount is why the VUsers' sessions gave no crash count, as their
// records say, each reason once and at most two of them; otherwise stands in
// for a record that gives none.
func (d *metricSLADeviceSessions) noCrashCount(keys []deviceSessionKey, otherwise string) string {
	var reasons []string
	for _, key := range keys {
		reason := strings.TrimSpace(d.sessions.crashWatchReason(key.group, key.vuser))
		if reason == "" {
			reason = otherwise
		}
		if !slices.Contains(reasons, reason) {
			reasons = append(reasons, reason)
		}
	}
	switch len(reasons) {
	case 0:
		return otherwise
	case 1, 2:
		return strings.Join(reasons, "; ")
	}
	return fmt.Sprintf("%s; %s; and %d more", reasons[0], reasons[1], len(reasons)-2)
}

// ended reports that a label's last report closes the time it was there:
// each VUser that reported it went on to another device, or wrote its last
// step row no later than slack after that report without losing the device
// (its last steps may fail, and data that runs out ends a VUser on a failed
// row). Otherwise the device went silent (a lost session, a dead device
// server, a stopped sampler).
func (d *metricSLADeviceSessions) ended(label string, last time.Time, slack time.Duration) bool {
	users := d.users[label]
	if d.fault != "" || len(users) == 0 || d.usersCut[label] {
		return false
	}
	for key := range users {
		vuser := d.vusers[key]
		if vuser == nil {
			return false
		}
		if vuser.label != label {
			continue
		}
		if vuser.lost || vuser.last.After(last.Add(slack)) {
			return false
		}
	}
	return true
}

// noteRow keeps where a device observer VUser's step rows have got to.
func (d *metricSLADeviceSessions) noteRow(key deviceSessionKey, at time.Time, lost, seen bool, label string) {
	vuser := d.vusers[key]
	if vuser == nil {
		if len(d.vusers) >= maxDeviceSessionAttempts {
			return
		}
		vuser = &metricSLADeviceVUser{}
		d.vusers[key] = vuser
	}
	if !at.Before(vuser.last) {
		vuser.last = at
		vuser.lost = lost || vuser.lost && !seen
	}
	if label == "" {
		return
	}
	if !at.Before(vuser.labelAt) {
		vuser.label, vuser.labelAt = label, at
	}
	d.noteLabel(label, key)
}

func (d *metricSLADeviceSessions) noteLabel(label string, key deviceSessionKey) {
	users := d.users[label]
	if users == nil {
		if len(d.users) >= maxMetricSLADeviceSessionLabels {
			d.usersOverflow = true
			return
		}
		users = map[deviceSessionKey]struct{}{}
		d.users[label] = users
	}
	if _, seen := users[key]; seen {
		return
	}
	if len(users) >= maxMetricSLADeviceLabelUsers {
		d.usersCut[label] = true
		return
	}
	users[key] = struct{}{}
}

// metricSLADeviceEvidence accumulates a run's device series for every
// device SLA, without retaining the summaries themselves.
type metricSLADeviceEvidence struct {
	slas []analysis.ResolvedMetricSLA
	// observers is set when the run has a device observer (Appium) group.
	observers   bool
	from, until []time.Time
	ok          []bool
	bucket      time.Duration
	// rows[i] marks every reporting interval inside SLA i's window: a
	// counter's running total covers every interval once it is known.
	rows   []*analysis.MetricSLASampleAccumulator
	series []map[string]*metricSLADeviceSeries
	order  [][]string
	// overflow[i] marks an SLA that matched more devices than one SLA may
	// judge.
	overflow []bool
	// labels are the device labels that reported anything in the run, with
	// the span they reported over; past metricSLADeviceLabelBound only the
	// labels an SLA filter names are kept (labelsOverflow notes the rest).
	// sourced holds, per stored metric (and "crash_watch" for the
	// counters), the labels that reported it at any time.
	labels         map[string]*metricSLADeviceSpan
	labelsOverflow bool
	wanted         map[string]bool
	sourced        map[string]map[string]bool
	// sessions, when read, say which labels several VUsers shared and
	// which device sessions never opened.
	sessions *metricSLADeviceSessions
	// fault is set when the evidence could not be read; every SLA is then
	// not evaluated rather than judged on part of it.
	fault string
	// liveUntil is set only for a provisional evaluation of an active run:
	// series are judged on the evidence up to it.
	liveUntil time.Time
}

// metricSLADeviceCrashWatch is the sourced key of the crash counters.
const metricSLADeviceCrashWatch = "\x00crash_watch"

// metricSLADeviceNoHangWatch is the sourced key of the labels whose
// observer could not detect a frozen app (protocol.DeviceLabelSummary
// NoHangWatch): their not-responding count is not measured.
const metricSLADeviceNoHangWatch = "\x00no_hang_watch"

// metricSLADeviceHangPending and metricSLADeviceHangProved are the sourced
// keys of the labels whose freeze check said its zero was not proven yet, and
// that it was.
const (
	metricSLADeviceHangPending = "\x00no_hang_pending"
	metricSLADeviceHangProved  = "\x00no_hang_proved"
	// metricSLADeviceModelIPad is the sourced key of the labels whose
	// results named an iPad's model.
	metricSLADeviceModelIPad = "\x00ipad"
)

// metricSLADeviceHangPendingText is an unjudged not-responding series of an
// active run whose freeze check has had no answered look.
const metricSLADeviceHangPendingText = "not measured yet: no look at the app's screen has been answered with the freeze check on, so zero events prove nothing so far"

// metricSLADeviceHangNotMeasured is an unjudged not-responding series of
// such a label.
const metricSLADeviceHangNotMeasured = protocol.DeviceNotRespondingNotMeasured + ": the freeze check was off or could not tell for part of the run, so zero events prove nothing; see \"App stopped or frozen on an iPad\" in the guide, or limit the SLA to another device with device_label"

// metricSLADeviceLabelBound bounds the device labels the reader remembers
// (a summary keeps 64 plus the overflow label; renewals onto other devices
// can add more over a run).
const metricSLADeviceLabelBound = 4 * protocol.MaxDeviceSummaryLabels

func newMetricSLADeviceEvidence(slas []analysis.ResolvedMetricSLA, observers bool, start, end time.Time, bucket time.Duration) *metricSLADeviceEvidence {
	e := &metricSLADeviceEvidence{slas: slas, observers: observers, bucket: bucket, labels: map[string]*metricSLADeviceSpan{}, wanted: map[string]bool{}, sourced: map[string]map[string]bool{}}
	for _, sla := range slas {
		if label, filtered := sla.Dimensions[analysis.DeviceMetricSLADimension]; filtered {
			e.wanted[label] = true
		}
		from, until, ok := analysis.MetricSLAWindow(sla.MetricSLA, start, end)
		e.from = append(e.from, from)
		e.until = append(e.until, until)
		e.ok = append(e.ok, ok)
		e.rows = append(e.rows, analysis.NewMetricSLASampleAccumulator(from, until, bucket))
		e.series = append(e.series, map[string]*metricSLADeviceSeries{})
		e.order = append(e.order, nil)
		e.overflow = append(e.overflow, false)
	}
	return e
}

func (e *metricSLADeviceEvidence) noteSourced(key, label string) {
	set := e.sourced[key]
	if set == nil {
		set = map[string]bool{}
		e.sourced[key] = set
	}
	if len(set) < metricSLADeviceLabelBound || e.wanted[label] {
		set[label] = true
	}
}

// notePresent records that a label reported at a time.
func (e *metricSLADeviceEvidence) notePresent(label string, at time.Time) {
	span := e.labels[label]
	if span == nil {
		if len(e.labels) >= metricSLADeviceLabelBound && !e.wanted[label] {
			e.labelsOverflow = true
			return
		}
		e.labels[label] = &metricSLADeviceSpan{first: at, last: at}
		return
	}
	if at.Before(span.first) {
		span.first = at
	}
	if at.After(span.last) {
		span.last = at
	}
}

// needsSessions reports an SLA the archive's step rows inform: a sampled
// metric (when its device left, and a label two sessions shared), a
// not-responding SLA (why a session could not tell) and a scenario's own
// unfiltered fail SLA (a device session that never opened, or never
// reported).
func (e *metricSLADeviceEvidence) needsSessions() bool {
	for _, sla := range e.slas {
		if !analysis.IsDeviceCounterMetric(sla.Metric) || sla.Metric == analysis.DeviceSLAMetricAppNotResponding || metricSLADeviceStrict(sla) && len(sla.Dimensions) == 0 {
			return true
		}
	}
	return false
}

// metricSLADeviceStrict is an SLA for which a device it cannot judge makes
// the run incomplete: a scenario's own fail SLA. A system default or a
// scenario override ignores what it cannot match (metricSLAEmptyStatus):
// a device without a source for the metric (iOS samples only battery_pct)
// or a session that never opened.
func metricSLADeviceStrict(sla analysis.ResolvedMetricSLA) bool {
	return sla.Provenance == analysis.MetricSLAProvenanceScenario && sla.Severity == analysis.MetricSLASeverityFail
}

// seriesFor returns SLA i's series of a label, opening it when the SLA's
// bound allows.
func (e *metricSLADeviceEvidence) seriesFor(i int, label string) *metricSLADeviceSeries {
	if series := e.series[i][label]; series != nil {
		return series
	}
	if len(e.series[i]) >= analysis.MaxMetricSLASeriesPerSLA {
		e.overflow[i] = true
		return nil
	}
	from := e.from[i]
	if span := e.labels[label]; span != nil && span.first.After(from) && !analysis.IsDeviceCounterMetric(e.slas[i].Metric) {
		// A sampled series counts its coverage from the device's first
		// report (a counter's covers every interval of the window).
		from = span.first
	}
	series := &metricSLADeviceSeries{label: label, acc: analysis.NewMetricSLASampleAccumulator(from, e.until[i], e.bucket)}
	e.series[i][label] = series
	e.order[i] = append(e.order[i], label)
	return series
}

// addRow feeds one reporting interval (with or without a device summary),
// in time order.
func (e *metricSLADeviceEvidence) addRow(row metricSLADeviceRow) {
	at := row.Timestamp
	if at.IsZero() {
		return
	}
	var labels []string
	if row.Device != nil {
		labels = protocol.DeviceSummaryLabels(row.Device)
		for _, label := range labels {
			device := row.Device.Devices[label]
			if device == nil {
				continue
			}
			e.notePresent(label, at)
			if device.CrashMeasured() {
				e.noteSourced(metricSLADeviceCrashWatch, label)
			}
			if device.NoHangWatch {
				e.noteSourced(metricSLADeviceNoHangWatch, label)
			}
			if device.NoHangPending {
				e.noteSourced(metricSLADeviceHangPending, label)
			}
			if device.NoHangProved {
				e.noteSourced(metricSLADeviceHangProved, label)
			}
			if device.DeviceModel != "" {
				e.noteSourced(metricSLADeviceModelIPad, label)
			}
			for name, metric := range device.Metrics {
				if metric != nil && metric.Count > 0 {
					e.noteSourced(name, label)
				}
			}
		}
	}
	for i, sla := range e.slas {
		inWindow := e.ok[i] && !at.Before(e.from[i]) && !at.After(e.until[i])
		if inWindow {
			e.rows[i].MarkCovered(at)
		}
		counter := analysis.IsDeviceCounterMetric(sla.Metric)
		for _, label := range labels {
			device := row.Device.Devices[label]
			if device == nil || !analysis.MetricSLADimensionsMatch(sla.Dimensions, map[string]string{analysis.DeviceMetricSLADimension: label}) {
				continue
			}
			if counter {
				if !device.CrashMeasured() {
					continue
				}
				// A device watched before the window opens has a series
				// from then on, so it counts from zero inside the window.
				series := e.seriesFor(i, label)
				if series != nil && inWindow {
					count := device.AppCrashes
					if sla.Metric == analysis.DeviceSLAMetricAppNotResponding {
						count = device.AppNotResponding
					}
					series.total += max(count, 0)
				}
				continue
			}
			if !inWindow {
				continue
			}
			metric := device.Metrics[metricSLADeviceSourceMetric(sla.Metric)]
			if metric == nil || metric.Count <= 0 {
				continue
			}
			series := e.seriesFor(i, label)
			if series == nil {
				continue
			}
			series.intervals++
			low := min(metric.Avg, metric.Last)
			switch sla.Metric {
			case analysis.DeviceSLAMetricMemPSSGrowth:
				if !series.hasFirst {
					series.first, series.hasFirst = metricSLADeviceBase(metric), true
				}
				series.acc.AddAggregate(at, metric.Count, metric.Avg-series.first, low-series.first, metric.Max-series.first)
			case analysis.DeviceSLAMetricBatteryDrop:
				if !series.hasFirst {
					// The first interval's highest level, so a drop is
					// never understated.
					series.first, series.hasFirst = metric.Max, true
				}
				series.acc.AddAggregate(at, metric.Count, series.first-metric.Avg, series.first-metric.Max, series.first-low)
			default:
				series.acc.AddAggregate(at, metric.Count, metric.Avg, low, metric.Max)
			}
		}
		if counter && inWindow {
			// The running totals carry through every interval, reported
			// by the device or not.
			for _, label := range e.order[i] {
				series := e.series[i][label]
				series.acc.Add(at, float64(series.total))
			}
		}
	}
}

// metricSLADeviceBase is the lowest level a device's first interval is known
// to reach, the base growth is measured from. A summary keeps the average,
// maximum and latest value: two samples give the lower one exactly
// (whichever came first); with more, the lower of the average and the
// latest stands in, which can sit above the true lowest.
func metricSLADeviceBase(metric *protocol.DeviceMetricSummary) float64 {
	low := min(metric.Avg, metric.Last)
	if metric.Count == 2 {
		low = min(low, 2*metric.Avg-metric.Max)
	}
	return low
}

// labelsMatching are the reporting device labels an SLA's filter admits,
// sorted.
func (e *metricSLADeviceEvidence) labelsMatching(sla analysis.MetricSLA) []string {
	var out []string
	for label := range e.labels {
		if analysis.MetricSLADimensionsMatch(sla.Dimensions, map[string]string{analysis.DeviceMetricSLADimension: label}) {
			out = append(out, label)
		}
	}
	sort.Strings(out)
	return out
}

// sourcedOn reports whether a label reported the SLA's stored series at any
// time in the run.
func (e *metricSLADeviceEvidence) sourcedOn(sla analysis.MetricSLA, label string) bool {
	key := metricSLADeviceSourceMetric(sla.Metric)
	if analysis.IsDeviceCounterMetric(sla.Metric) {
		key = metricSLADeviceCrashWatch
	}
	return e.sourced[key][label]
}

// sourceText is why a device that reported has no series of the SLA's
// metric.
func (e *metricSLADeviceEvidence) sourceText(metric, label string) string {
	if !analysis.IsDeviceCounterMetric(metric) {
		return "the device observer sampled no " + metricSLADeviceSourceMetric(metric) + " on this device (no source)"
	}
	why := "crash detection was off, or never saw its app in front (iOS)"
	if e.sessions != nil {
		why = e.sessions.noCrashCount(e.sessions.recordedOn(label), why)
	}
	return "this device gave no crash count: " + why
}

// nothingReported is why no device reported anything in the run.
func (e *metricSLADeviceEvidence) nothingReported(metric string) string {
	const message = "no device reported device metrics or crash counts in this run: "
	why := "the observer's device metrics and crash detection were off, or never saw the app in front (iOS)"
	if e.sessions != nil && e.sessions.fault == "" && analysis.IsDeviceCounterMetric(metric) {
		if opened := e.sessions.silent(func(string) bool { return false }); len(opened) > 0 {
			why = e.sessions.noCrashCount(opened, why)
			if names, more := e.sessions.unopened(); len(names) > 0 || more > 0 {
				why = "a device session never opened; " + why
			}
			return message + why
		}
	}
	return message + "the device session never opened, or " + why
}

// results judges every device SLA (spec MP7.2). A scenario's own fail SLA
// that cannot judge a device leaves an unjudged series, so the run is
// incomplete rather than passed: no device observer, no device reported, a
// filter's label absent, a device without a source for the metric, a device
// session that never opened. A system default or scenario override ignores
// what it cannot match (metricSLAEmptyStatus), and a warning never makes a
// run incomplete.
func (e *metricSLADeviceEvidence) results(budget *analysis.MetricSLASeriesBudget) []analysis.MetricSLAResult {
	out := make([]analysis.MetricSLAResult, 0, len(e.slas))
	for i, sla := range e.slas {
		out = append(out, e.result(i, sla, budget))
	}
	return out
}

func (e *metricSLADeviceEvidence) result(i int, sla analysis.ResolvedMetricSLA, budget *analysis.MetricSLASeriesBudget) analysis.MetricSLAResult {
	notEvaluated := func(message string) analysis.MetricSLAResult {
		return analysis.MetricSLAResult{SLA: sla, Unit: sla.Unit, Status: analysis.MetricSLAStatusNotEvaluated, Message: message}
	}
	empty := func(message string) analysis.MetricSLAResult {
		status, message := metricSLAEmptyStatus(sla, message)
		return analysis.MetricSLAResult{SLA: sla, Unit: sla.Unit, Status: status, Message: message}
	}
	if !e.observers {
		return empty(analysis.MetricSLANoDeviceObserverMessage)
	}
	if e.fault != "" {
		return notEvaluated(e.fault)
	}
	if !e.ok[i] {
		return notEvaluated(metricSLAWindowMissMessage)
	}
	_, filtered := sla.Dimensions[analysis.DeviceMetricSLADimension]
	if e.overflow[i] || e.labelsOverflow && !filtered {
		return analysis.MetricSLATooManySeriesResult(sla)
	}
	strict := metricSLADeviceStrict(sla)
	growth := sla.Metric == analysis.DeviceSLAMetricMemPSSGrowth || sla.Metric == analysis.DeviceSLAMetricBatteryDrop
	if len(e.labels) == 0 {
		return empty(e.nothingReported(sla.Metric))
	}
	matching := e.labelsMatching(sla.MetricSLA)
	if len(matching) == 0 {
		return empty("no device matching the SLA's device_label filter reported in this run")
	}
	series := make([]analysis.MetricSLASeriesResult, 0, len(matching)+2)
	// skipped is why an SLA that ignores what it cannot judge left the last
	// device out.
	skipped := ""
	// notMeasured counts the devices whose not-responding events the
	// observer cannot detect, and why are their sessions' own reasons.
	notMeasured := 0
	// waiting counts those of them whose freeze check of an active run has
	// had no answered look yet.
	waiting := 0
	var why []string
	// leftOut counts the other devices an SLA that ignores what it cannot
	// judge passed over, and leftWhy their reasons.
	leftOut := 0
	var leftWhy []string
	leave := func(reason string) {
		leftOut++
		if !slices.Contains(leftWhy, reason) {
			leftWhy = append(leftWhy, reason)
		}
	}
	for _, label := range matching {
		dimensions := map[string]string{analysis.DeviceMetricSLADimension: label}
		s := e.series[i][label]
		if s == nil {
			if !strict {
				// Not judged on this device: a warning never makes the run
				// incomplete, and a default ignores what it cannot match.
				if e.sourcedOn(sla.MetricSLA, label) {
					leave(metricSLADeviceNoSamples)
				} else {
					leave(e.sourceText(sla.Metric, label))
				}
				continue
			}
			message := metricSLADeviceNoSamples
			if !e.sourcedOn(sla.MetricSLA, label) {
				message = e.sourceText(sla.Metric, label)
			}
			series = append(series, analysis.MetricSLASeriesResult{SourceName: e.seriesName(label), Dimensions: dimensions, Status: analysis.MetricSLAStatusNotEvaluated, Message: message})
			continue
		}
		var result analysis.MetricSLASeriesResult
		acc := s.acc
		until := e.until[i]
		if analysis.IsDeviceCounterMetric(sla.Metric) {
			// A running total covers every interval up to it: the counts
			// of a session's first result hold every event since it began.
			acc.MergeCoverage(e.rows[i])
		} else if span := e.labels[label]; span != nil && span.last.Before(until) && e.sessions != nil && e.sessions.ended(label, span.last, 2*e.bucket) {
			// The device's VUsers moved on or finished: the series is
			// judged over the span the device was there.
			until = span.last
		}
		if !e.liveUntil.IsZero() && e.liveUntil.Before(until) {
			until = e.liveUntil
		}
		if until.Before(e.until[i]) {
			acc = acc.WithUntil(until)
		}
		unjudged, hang := "", false
		// Such a device still fails on events counted on it (its label's
		// other sessions may detect them), but never passes.
		cannot := e.sourced[metricSLADeviceNoHangWatch][label]
		unproven := e.sourced[metricSLADeviceHangPending][label] && !e.sourced[metricSLADeviceHangProved][label]
		noHangWatch := sla.Metric == analysis.DeviceSLAMetricAppNotResponding && (cannot || unproven)
		switch {
		case noHangWatch && s.total == 0:
			hang = true
		case s.acc.Samples() == 0:
			// A device first watched after the window closed.
			unjudged = metricSLADeviceNoSamples
		case growth && label == protocol.DeviceSummaryOtherLabel:
			unjudged = "devices past the summary's label bound share one series, so its change cannot be derived"
		case growth && e.sessions != nil && e.sessions.fault != "":
			unjudged = e.sessions.fault
		case growth && e.sessions != nil && e.sessions.shared(label):
			unjudged = "two or more device sessions reported this device label, so its change cannot be derived: run each device with one virtual user"
		case growth && s.intervals < 2:
			unjudged = "the device reported this metric in one interval only, so there is no change to measure"
		default:
			result = analysis.JudgeMetricSLASamples(sla.MetricSLA, acc)
			if noHangWatch && result.Status == analysis.MetricSLAStatusPass {
				hang = true
			}
		}
		if hang {
			reason := e.sessions.freezeUnavailable(label)
			if reason != "" && !slices.Contains(why, reason) {
				why = append(why, reason)
			}
			unjudged = metricSLADeviceHangText(reason)
			if !cannot && !e.liveUntil.IsZero() {
				unjudged = metricSLADeviceHangPendingText
				waiting++
			}
			notMeasured++
		}
		if unjudged != "" {
			if !strict {
				skipped = unjudged
				if !hang {
					leave(unjudged)
				}
				continue
			}
			result = analysis.MetricSLASeriesResult{Status: analysis.MetricSLAStatusNotEvaluated, Message: unjudged}
		}
		result.Dimensions = dimensions
		result.SourceName = e.seriesName(label)
		series = append(series, result)
	}
	var missing []analysis.MetricSLASeriesResult
	if strict && !filtered && e.sessions != nil {
		missing = e.missingDevices(sla.Metric)
	}
	if len(missing) > 0 && len(series) <= analysis.MaxMetricSLASeriesPerSLA && len(series)+len(missing) > analysis.MaxMetricSLASeriesPerSLA {
		// The devices that reported fill the SLA's bound: they are judged,
		// and the missing ones keep it from passing.
		if !budget.Take(len(series)) {
			return analysis.MetricSLAOverBudgetResult(sla)
		}
		result := analysis.FoldMetricSLAResult(sla, series, analysis.MetricSLAStatusNotEvaluated, missing[0].Message)
		result.SeriesNotEvaluated += len(missing)
		if result.Status == analysis.MetricSLAStatusPass {
			result.Status, result.Message = analysis.MetricSLAStatusNotEvaluated, missing[0].Message
		}
		return result
	}
	series = append(series, missing...)
	if len(series) > 0 && !budget.Take(len(series)) {
		return analysis.MetricSLAOverBudgetResult(sla)
	}
	// Only an SLA that ignores unjudged devices can be left with no series:
	// every device lacked a source for the metric, or its change could not
	// be derived.
	emptyMessage := fmt.Sprintf("no device in this run reported %s in the SLA window (%d devices reported)", sla.Metric, len(matching))
	if skipped != "" {
		emptyMessage = fmt.Sprintf("no device in this run could be judged for %s: %s", sla.Metric, skipped)
	}
	result := analysis.FoldMetricSLAResult(sla, series, analysis.MetricSLAStatusNotApplicable, emptyMessage)
	// One reason stands for all the devices only when they gave the same one.
	reason := ""
	if len(why) == 1 {
		reason = why[0]
	}
	switch {
	case notMeasured == 0:
	case waiting == notMeasured && result.Status == analysis.MetricSLAStatusNotEvaluated && result.SeriesNotEvaluated == notMeasured:
		result.Message = fmt.Sprintf("%s: %s", reportCountNoun(int64(notMeasured), "device", "devices"), metricSLADeviceHangPendingText)
	case waiting == notMeasured && result.Status == analysis.MetricSLAStatusPass:
		result.Message += fmt.Sprintf("; %s left out: %s", reportCountNoun(int64(notMeasured), "device", "devices"), metricSLADeviceHangPendingText)
	case result.Status == analysis.MetricSLAStatusNotEvaluated && result.SeriesNotEvaluated == notMeasured:
		result.Message = fmt.Sprintf("%s: %s", reportCountNoun(int64(notMeasured), "device", "devices"), metricSLADeviceHangText(reason))
	case result.Status == analysis.MetricSLAStatusPass:
		// Only a warning or a default leaves such a device out of the rest.
		result.Message += fmt.Sprintf("; %s left out: %s", reportCountNoun(int64(notMeasured), "device", "devices"), deviceNotRespondingText(reason))
	}
	if leftOut > 0 && result.Status == analysis.MetricSLAStatusPass {
		result.Message += fmt.Sprintf("; %s left out: %s", reportCountNoun(int64(leftOut), "device", "devices"), strings.Join(leftWhy[:min(len(leftWhy), 3)], "; "))
	}
	return result
}

// seriesName is "iPad" for a label that does not say it is one, when its
// sessions recorded an iPad's model: the label ("iOS 26.1 · tag") stays the
// series' dimension.
func (e *metricSLADeviceEvidence) seriesName(label string) string {
	// The results say the model of an iPad, also while the run is active.
	if e.sourced[metricSLADeviceModelIPad][label] && !strings.Contains(strings.ToLower(label), "ipad") {
		return "iPad"
	}
	if e.sessions == nil {
		return ""
	}
	for _, key := range e.sessions.recordedOn(label) {
		if model := e.sessions.sessions.rows[key].record.Model; deviceTitle(label, model) != label {
			return "iPad"
		}
	}
	return ""
}

// metricSLADeviceNoSamples is a device series with nothing in the window.
const metricSLADeviceNoSamples = "no samples in the SLA window"

// missingDevices are the unjudged entries of a strict SLA for the device
// observer VUsers no summary label stands for: those whose session never
// opened, and those that opened one but reported nothing.
func (e *metricSLADeviceEvidence) missingDevices(metric string) []analysis.MetricSLASeriesResult {
	entry := func(name, message string) analysis.MetricSLASeriesResult {
		return analysis.MetricSLASeriesResult{SourceName: name, Status: analysis.MetricSLAStatusNotEvaluated, Message: message}
	}
	if e.sessions.fault != "" {
		return []analysis.MetricSLASeriesResult{entry("Device sessions", e.sessions.fault)}
	}
	list := func(names []string, more int) string {
		shown := min(len(names), 5)
		text := strings.Join(names[:shown], ", ")
		if rest := len(names) - shown + more; rest > 0 {
			text += fmt.Sprintf(" and %d more", rest)
		}
		return strings.TrimSpace(text)
	}
	// Past a summary's label bound a device reports as __other__.
	reported := func(label string) bool {
		return e.labels[label] != nil || e.labels[protocol.DeviceSummaryOtherLabel] != nil
	}
	var out []analysis.MetricSLASeriesResult
	if names, more := e.sessions.unopened(); len(names) > 0 || more > 0 {
		out = append(out, entry("Devices that never opened", fmt.Sprintf("the device session never opened for %s, so that device was not judged", list(names, more))))
	}
	if keys := e.sessions.silent(reported); len(keys) > 0 {
		names := make([]string, 0, len(keys))
		for _, key := range keys {
			names = append(names, key.group+" "+deviceVUserName(key.vuser, true))
		}
		why := "device metrics and crash detection were off, had no app to follow, or never saw it in front (iOS)"
		if analysis.IsDeviceCounterMetric(metric) {
			why = e.sessions.noCrashCount(keys, why)
		}
		out = append(out, entry("Devices that reported nothing", fmt.Sprintf("no device metrics or crash counts came from %s (%s), so that device was not judged", list(names, 0), why)))
	}
	return out
}

// runHasDeviceObserver reports a group of the device observer protocol.
func runHasDeviceObserver(groups []TestGroup) bool {
	for _, group := range groups {
		if strings.EqualFold(strings.TrimSpace(group.Protocol), "appium") {
			return true
		}
	}
	return false
}

// readMetricSLADeviceEvidence streams the archive's interval summaries into
// the device evidence. The file is opened by the in-memory manifest's name:
// finalization has not yet written the manifest that names it to disk.
func readMetricSLADeviceEvidence(ctx context.Context, archivePath string, manifest *RunArchiveManifest, evidence *metricSLADeviceEvidence) error {
	if manifest.IntervalSummariesFile == "" || manifest.IntervalSummaryCount == 0 {
		return nil
	}
	file, _, err := openArchiveArtifactForRead(archivePath, manifest.IntervalSummariesFile)
	if err != nil {
		return err
	}
	defer file.Close()
	scanner := newArchiveJSONLScanner(file)
	var count int64
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		count++
		if count > manifest.IntervalSummaryCount {
			evidence.fault = "archived interval summaries exceed the manifest count; device SLAs were not judged"
			return nil
		}
		var row metricSLADeviceRow
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			evidence.fault = "an archived interval summary could not be read; device SLAs were not judged"
			return nil
		}
		if evidence.sessions != nil && row.Device != nil {
			// Session records flushed at a VUser's end, which no step row
			// carries.
			evidence.sessions.sessions.mergeFlushed(row.Device)
		}
		row.Device = row.Device.Sanitized()
		evidence.addRow(row)
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			evidence.fault = "an archived interval summary is too large to read; device SLAs were not judged"
			return nil
		}
		return err
	}
	return nil
}

// metricSLADeviceTransaction is the narrow projection of an archived step
// row that the device sessions need.
type metricSLADeviceTransaction struct {
	Timestamp           time.Time                  `json:"timestamp"`
	Group               string                     `json:"group"`
	VUserID             int                        `json:"vuser_id"`
	ActionName          string                     `json:"action_name"`
	Population          string                     `json:"population"`
	BusinessTransaction bool                       `json:"business_transaction"`
	Success             bool                       `json:"success"`
	ErrorMessage        string                     `json:"error_message"`
	ErrorClass          string                     `json:"error_class"`
	ProtocolEvidence    map[string]json.RawMessage `json:"protocol_evidence"`
	ClientMetrics       *struct {
		Device *struct {
			DeviceLabel string `json:"device_label"`
		} `json:"device"`
	} `json:"client_metrics"`
}

// lostDevice reports a row that ended or never opened a device session, or
// whose last command got no usable answer from the device server (noAnswer,
// as the observer recorded it: its error text cannot tell a dead server from
// a slow screen).
func (row *metricSLADeviceTransaction) lostDevice(noAnswer bool) bool {
	return !row.Success && (noAnswer || strings.Contains(row.ErrorMessage, protocol.SessionLostPrefix) || engine.ClassifyRowError(0, row.ErrorMessage, row.ErrorClass, false) == engine.ErrorClassSessionLost || row.ActionName == metricSLADeviceSessionAction)
}

// deviceStep reports whether the row is a device step's, and whether that
// step's last command got no usable answer.
func (row *metricSLADeviceTransaction) deviceStep() (step, noAnswer bool) {
	raw, step := row.ProtocolEvidence[deviceStepEvidenceKey]
	if !step {
		return false, false
	}
	var evidence map[string]json.RawMessage
	_ = json.Unmarshal(raw, &evidence)
	return true, string(evidence[protocol.DeviceStepNoAnswerKey]) == "true"
}

// metricSLADeviceSessionAction names the failed row the engine writes when a
// device observer VUser's session does not open
// (engine.deviceSessionInitFailureAction).
const metricSLADeviceSessionAction = "Device session"

// readMetricSLADeviceSessions streams the archive's step rows of the device
// observer groups: which VUsers reported each device label, and which
// VUsers' sessions never opened (as the run report lists them). A row that
// cannot be read leaves the sessions unknown (sessions.fault), not the
// SLAs unjudged: a breach still stands.
func readMetricSLADeviceSessions(ctx context.Context, archivePath string, manifest *RunArchiveManifest, sessions *metricSLADeviceSessions) error {
	if manifest.TransactionsFile == "" {
		sessions.fault = "the run's step rows were not archived, so device sessions are unknown"
		return nil
	}
	file, _, err := openArchiveArtifactForRead(archivePath, manifest.TransactionsFile)
	if err != nil {
		return err
	}
	defer file.Close()
	scanner := newArchiveJSONLScanner(file)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Most rows of a run are its load groups': their group alone is
		// decoded.
		var head struct {
			Group string `json:"group"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &head); err != nil {
			sessions.fault = "a step row could not be read, so device sessions are unknown"
			return nil
		}
		if _, appium := sessions.sessions.appiumGroups[head.Group]; !appium {
			continue
		}
		var row metricSLADeviceTransaction
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			sessions.fault = "a step row could not be read, so device sessions are unknown"
			return nil
		}
		tx := TransactionEvent{Timestamp: row.Timestamp, Group: row.Group, VUserID: row.VUserID, Population: row.Population,
			BusinessTransaction: row.BusinessTransaction, Success: row.Success, ErrorMessage: row.ErrorMessage}
		if len(row.ProtocolEvidence) > 0 {
			tx.ProtocolEvidence = map[string]any{}
			if _, reached := row.ProtocolEvidence[deviceStepEvidenceKey]; reached {
				tx.ProtocolEvidence[deviceStepEvidenceKey] = true
			}
			for _, key := range []string{deviceprovider.EvidenceKey, deviceprovider.SelectorEvidenceKey} {
				var record any
				if raw, ok := row.ProtocolEvidence[key]; ok && json.Unmarshal(raw, &record) == nil {
					tx.ProtocolEvidence[key] = record
				}
			}
		}
		sessions.sessions.merge(tx)
		if row.BusinessTransaction || row.Population == "transaction" {
			continue
		}
		label := ""
		if row.ClientMetrics != nil && row.ClientMetrics.Device != nil {
			label = protocol.DeviceSummaryLabel(row.ClientMetrics.Device.DeviceLabel)
		}
		step, noAnswer := row.deviceStep()
		if row.VUserID < 0 && row.ActionName == metricSLADeviceSessionAction && !step && label == "" {
			// The group's shared init opened no session. That is no device
			// going silent, although a shared session of the same id (another
			// generator's) can have reported one.
			continue
		}
		lost := row.lostDevice(noAnswer)
		sessions.noteRow(deviceSessionKey{group: row.Group, vuser: row.VUserID}, row.Timestamp, lost, label != "" || step && !lost, label)
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			sessions.fault = "a step row is too large to read, so device sessions are unknown"
			return nil
		}
		return err
	}
	return nil
}
