package rca

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// SeriesDeviceMetric is what a mobile device's observer sampled of the app or
// the device, device/<label>/<metric>, or what its steps recorded of the way to
// it, device_harness/<hub>/<metric>. Each value is the average of a bucket's
// samples and its Count how many there were.
const (
	SeriesDeviceMetric  = "device_metric"
	SeriesDeviceHarness = "device_harness"
)

const (
	// NodeDevice is a device by its label, and EdgeRunsOn links an action to
	// the devices that ran it.
	NodeDevice = "device"
	EdgeRunsOn = "runs_on"
	// EvidenceDeviceUncalibrated is said of every level a device's use is
	// compared with.
	EvidenceDeviceUncalibrated = "the level is a starting value that no measurements of physical devices have confirmed yet"
)

// DeviceNodeID is the node of the device a label names.
func DeviceNodeID(label string) string { return NodeDevice + ":" + label }

// Device limitations, which whoever reads the evidence finds.
const (
	// LimitationDeviceMetricSparse: a metric had too few samples for a series.
	LimitationDeviceMetricSparse = "device_metric_sparse"
	// LimitationDeviceLabelShared: several sessions reported one label, so its
	// memory may be of several apps and no growth is claimed.
	LimitationDeviceLabelShared = "device_label_shared"
	// LimitationDeviceLabelsFolded: samples no single device is named for.
	LimitationDeviceLabelsFolded = "device_labels_folded"
	// LimitationDeviceHubRTTUnavailable: no step recorded a hub's round trip, so
	// its commands' time stands in for it.
	LimitationDeviceHubRTTUnavailable = "device_hub_rtt_unavailable"
	// LimitationDeviceLaunchSparse: a device launched the app too rarely.
	LimitationDeviceLaunchSparse = "device_launch_sparse"
	// Why a device's log is not shown around a symptom's onset, or not all of
	// it: its times cannot be placed on the run's, or not closely enough; it is
	// past its retention, or could not be read; or lines near the onset were
	// not kept, so that none are there does not say that none were written.
	LimitationDeviceClockUnknown    = "device_clock_unknown"
	LimitationDeviceClockErrorLarge = "device_clock_error_large"
	LimitationDeviceLogExpired      = "device_log_expired"
	LimitationDeviceLogUnreadable   = "device_log_unreadable"
	LimitationDeviceLogTruncated    = "device_log_truncated"
)

// MaxDeviceTimeLabels bounds the devices whose screen times are judged: those
// that ran the most steps.
const MaxDeviceTimeLabels = 64

// DevicePool is how a metric's samples are pooled: into the narrowest of
// Buckets, multiples of the first of DeviceMetrics', whose median holds
// Samples.
type DevicePool struct {
	Buckets []time.Duration
	Samples int64
}

var (
	deviceSamplePool = DevicePool{[]time.Duration{30 * time.Second, time.Minute, 2 * time.Minute}, 3}
	// An app is launched far more rarely than it is sampled.
	deviceLaunchPool = DevicePool{[]time.Duration{2 * time.Minute, 4 * time.Minute, 8 * time.Minute}, 5}
)

// The device metrics that whoever reads the evidence takes from the steps' rows.
const (
	DeviceUITime      = "ui_ms"
	DeviceHubRTT      = "hub_rtt_ms"
	DeviceCommandTime = "command_ms"
)

// DeviceMetric is a metric that may be a cause, and how high it must be held
// for that: at least Level, and at least Rise, and Share of it, above what it
// was before. One without a Kind is a time the device's user waited, a symptom.
type DeviceMetric struct {
	Name, Unit, Kind string
	Pool             DevicePool
	// Harness says it is of the way to the devices, by hub, and not of one.
	Harness bool
	// Level is an absolute value, 0 for none.
	Level float64
	// Rise is in the metric's unit, and Share a part of what it was before.
	// FromStart says that is the run's first bucket, not the time just before
	// the change.
	Rise, Share float64
	FromStart   bool
}

// DeviceMetrics are those metrics with their starting values. cpu_pct is the
// app's share of the whole device, not how busy the device was. Cold and warm
// launches are measured apart, and ui_ms is of the steps that led to one screen.
// Where hub_rtt_ms is known it was taken out of these times already.
var DeviceMetrics = []DeviceMetric{
	{Name: "cpu_pct", Unit: "%", Kind: signatures.KindDeviceCPU, Pool: deviceSamplePool, Level: 70},
	{Name: "mem_pss_mb", Unit: "MiB", Kind: signatures.KindDeviceMemory, Pool: deviceSamplePool, Rise: 100, Share: 0.2, FromStart: true},
	{Name: "battery_temp_c", Unit: "°C", Kind: signatures.KindDeviceTemperature, Pool: deviceSamplePool, Level: 40, Rise: 3},
	{Name: "janky_frames_pct", Unit: "%", Kind: signatures.KindDeviceJank, Pool: deviceSamplePool, Rise: 10},
	{Name: "frame_p90_ms", Unit: "ms", Kind: signatures.KindDeviceJank, Pool: deviceSamplePool, Level: 32},
	{Name: "launch_cold_ms", Unit: "ms", Pool: deviceLaunchPool},
	{Name: "launch_warm_ms", Unit: "ms", Pool: deviceLaunchPool},
	{Name: DeviceUITime, Unit: "ms", Pool: deviceSamplePool},
	{Name: DeviceHubRTT, Unit: "ms", Kind: signatures.KindDeviceHarness, Pool: deviceSamplePool, Harness: true, Rise: 50, Share: 0.2},
	{Name: DeviceCommandTime, Unit: "ms", Kind: signatures.KindDeviceHarness, Pool: deviceSamplePool, Harness: true, Rise: 50, Share: 0.2},
}

// Sampled reports whether the metric is one the devices' observer samples, and
// not what a step measured.
func (m DeviceMetric) Sampled() bool { return m.Kind != "" && !m.Harness }

// SeriesID is the metric's series of a device, or of a hub.
func (m DeviceMetric) SeriesID(of string) string {
	if m.Harness {
		return SeriesDeviceHarness + "/" + of + "/" + m.Name
	}
	return SeriesDevice + "/" + of + "/" + m.Name
}

// deviceMetricOf splits a device metric series' ID; ok is false for any other
// series, a device's crash counts included.
func deviceMetricOf(id string) (of string, metric DeviceMetric, ok bool) {
	first, last := strings.Index(id, "/"), strings.LastIndex(id, "/")
	if first < 0 || first == last {
		return "", DeviceMetric{}, false
	}
	of = id[first+1 : last]
	i := slices.IndexFunc(DeviceMetrics, func(m DeviceMetric) bool { return m.SeriesID(of) == id })
	if i < 0 {
		return "", DeviceMetric{}, false
	}
	return of, DeviceMetrics[i], true
}

// DeviceSeries reports whether a series is of a device metric.
func DeviceSeries(id string) bool {
	_, _, ok := deviceMetricOf(id)
	return ok
}

// bar is the level a change of the metric must hold to be a cause.
func (m DeviceMetric) bar(s Series, a Anomaly) float64 {
	if m.Rise == 0 {
		return m.Level
	}
	before := a.from
	if m.FromStart {
		if i := slices.IndexFunc(s.Points, func(p SeriesPoint) bool { return usableForSeries(s, p) }); i >= 0 {
			before = s.Points[i].Value
		}
	}
	return max(m.Level, before+max(m.Rise, m.Share*before))
}

func (m DeviceMetric) amount(value float64) string {
	if m.Unit == "%" {
		return fmt.Sprintf("%.0f%%", value)
	}
	return fmt.Sprintf("%.0f %s", value, m.Unit)
}

// deviceFit is how far a rise of a device metric can explain a symptom. One
// rule serves every metric: the rise counts from when it first held the
// metric's bar, which the returned anomaly's onset is moved to, so a level
// passed only after the symptom began follows it. A rise that never held the
// bar in the symptom's time, or was over before the symptom, is slight. One
// that already held it before windowStart was no news when the symptom began.
// devices are how many ran what the symptom, of a kind, is about, and screens
// how their own times moved.
func deviceFit(a, symptom Anomaly, s Series, kind string, devices int, screens signatures.Availability, windowStart time.Time, params Params) (dependencyFit, Anomaly) {
	label, m, ok := deviceMetricOf(s.ID)
	if !ok {
		return dependencyFit{ceiling: ConfidenceLow, reason: s.ID + " has no level to compare it with"}, a
	}
	name := m.Name + " of " + label
	if a.End.Before(symptom.Onset.Add(-a.OnsetUncertainty - symptom.OnsetUncertainty)) {
		return dependencyFit{slight: true, reason: fmt.Sprintf("%s was back to normal %s before the symptom began", name, symptom.Onset.Sub(a.End).Round(time.Second))}, a
	}
	bar := m.bar(s, a)
	passed, highest, held := heldFrom(s, bar, a.Onset, symptom.End, params.Detect.ConfirmBuckets)
	if !held {
		if reached := a.from + a.Effect; math.IsInf(highest, -1) && reached >= bar {
			return dependencyFit{ceiling: ConfidenceLow, reason: fmt.Sprintf("%s reached %s, but too little of it was measured to say that it held", name, m.amount(reached))}, a
		} else if math.IsInf(highest, -1) {
			highest = reached
		}
		return dependencyFit{slight: true, reason: fmt.Sprintf("%s held at most %s during the symptom, below the %s that is taken to matter (%s)", name, m.amount(highest), m.amount(bar), EvidenceDeviceUncalibrated)}, a
	}
	if passed.After(a.Onset) {
		a.Onset = passed
	}
	fit := dependencyFit{ceiling: ConfidenceHigh, note: fmt.Sprintf("%s held at least %s; %s", name, m.amount(bar), EvidenceDeviceUncalibrated)}
	switch {
	case a.Onset.Before(windowStart):
		fit = fit.capped(ConfidenceLow, fmt.Sprintf("%s had held that level for %s before the symptom began, so it does not say why it began then", name, symptom.Onset.Sub(a.Onset).Round(time.Second)))
	case m.Kind == signatures.KindDeviceJank && onsetOrder(a, symptom) == signatures.Unordered:
		fit = fit.capped(ConfidenceLow, name+" rose at the same time as the symptom, so it may be its effect")
	case m.Harness:
		if ceiling, reason := harnessCeiling(m.Name == DeviceHubRTT, screens); ceiling != ConfidenceHigh {
			fit = fit.capped(ceiling, reason)
		}
		if kind == signatures.KindLatency && a.Effect*DependencyAssumedCalls < symptom.Effect*DependencyMaterialShare {
			fit = fit.capped(ConfidenceLow, fmt.Sprintf("%s rose by %s against the symptom's %s, too little to explain it unless it was waited for many times", name, millis(a.Effect), millis(symptom.Effect)))
		}
	case devices > 1:
		fit = fit.capped(ConfidenceMedium, deviceUnknown(devices))
	case s.MissingShare > 0:
		fit = fit.capped(ConfidenceMedium, fmt.Sprintf("%.0f%% of the samples of %s are missing", s.MissingShare*100, label))
	}
	return fit, a
}

// refusedSessions caps what a hub that did not open sessions can explain: the
// steps are of the sessions that did open.
func refusedSessions(s Series) (ceiling, reason string) {
	return ConfidenceLow, s.ID + " counts sessions that did not open, and nothing shows how that reached the steps of those that did"
}

// hubEvents reports whether a series is of the sessions a hub did not open.
func hubEvents(s Series) bool {
	return s.Kind == SeriesEvent && measures(s) == signatures.KindDeviceHarness
}

// harnessCeiling is how sure a slower way to the devices may be the cause, by
// whether the round trip itself was measured or only the commands' time, which
// holds the device's work too, and by how the time the devices took to show
// their screens moved. Steps that were timed no further than their command say
// nothing of that.
func harnessCeiling(roundTrip bool, screens signatures.Availability) (ceiling, reason string) {
	flat := screens.Any && !screens.Up && !screens.Unjudged
	switch {
	case screens.Up && roundTrip:
		return ConfidenceLow, "the devices took longer to show their screens too, and the round trip to their hub is not part of that time"
	case screens.Up:
		return ConfidenceLow, "the devices took longer to show their screens too, and no round trip to their hub was measured to tell the two apart"
	case flat && roundTrip:
		return ConfidenceHigh, ""
	case flat:
		return ConfidenceMedium, "the time of the commands holds what the devices took to carry them out, and no round trip to their hub was measured"
	case roundTrip:
		return ConfidenceMedium, "nothing shows whether the devices took longer to show their screens as well"
	}
	return ConfidenceLow, "neither the round trip to the devices' hub nor the time their screens took was measured, and the time of the commands may be the app's"
}

func deviceUnknown(devices int) string {
	return fmt.Sprintf("%d devices ran what the symptom is about, and its results do not say which of them it came from", devices)
}

// heldFrom is when a series first held a level between two times: the first
// bucket at it whose n buckets' median, itself included, is. It also returns
// the highest median, for one that never did; -Inf without n buckets.
func heldFrom(s Series, level float64, from, to time.Time, n int) (at time.Time, highest float64, held bool) {
	highest = math.Inf(-1)
	points := usableBetween(s, from, to)
	for i := n; i <= len(points); i++ {
		median := medianOf(pointValues(points[i-n : i]))
		highest = max(highest, median)
		if median >= level && points[i-n].Value >= level {
			return points[i-n].At, highest, true
		}
	}
	return time.Time{}, highest, false
}

// GraphRun is an action a device ran, of a transaction when the row named one.
type GraphRun struct{ Transaction, Action, Device string }

// runOn adds the devices and the actions they ran. A device's evidence is then
// connected to those actions' symptoms.
func (b *graphBuilder) runOn(runs []GraphRun) {
	for _, r := range runs {
		if r.Action == "" || r.Device == "" {
			continue
		}
		action := b.node(GraphNode{ID: ActionNodeID(r.Action), Kind: NodeAction, Label: r.Action}).ID
		device := b.node(GraphNode{ID: DeviceNodeID(r.Device), Kind: NodeDevice, Label: r.Device}).ID
		b.edge(GraphEdge{Kind: EdgeRunsOn, From: action, To: device, Confidence: ConfidenceExplicit, Provenance: ProvenanceArchiveRows, Used: true})
	}
}

// DevicesOfSeries lists the labels of the devices a series is about: the one it
// is of, or those that ran the transaction or action it is of.
func DevicesOfSeries(id string, runs []GraphRun) []string {
	nodes := seriesNodes(Series{ID: id})
	var out []string
	for _, node := range nodes {
		if label, ok := strings.CutPrefix(node, NodeDevice+":"); ok {
			out = append(out, label)
		}
	}
	for _, r := range runs {
		if r.Device != "" && (slices.Contains(nodes, ActionNodeID(r.Action)) || r.Transaction != "" && slices.Contains(nodes, TransactionNodeID(r.Transaction))) {
			out = append(out, r.Device)
		}
	}
	return uniqueSorted(out)
}

// devicesOf lists the devices that ran an action of a transaction, those of
// rows that named none included; transaction "" is every one that ran it.
func (m *callMembership) devicesOf(transaction, action string) []string {
	var out []string
	for _, r := range m.runs[action] {
		if transaction == "" || r.Transaction == "" || r.Transaction == transaction {
			out = append(out, DeviceNodeID(r.Device))
		}
	}
	return uniqueSorted(out)
}

// excludesDevice reports whether evidence is of a device known to have run
// none of what the symptom is about: the symptom is another device's, or every
// device row was placed, and this device's were of something else. The same
// holds of a hub that no call of the symptom went to.
func (w symptomWalk) excludesDevice(s Series, connected bool) bool {
	m := w.graph.calls
	if !connected && strings.HasPrefix(s.ID, SeriesDeviceHarness+"/") {
		return len(w.dependencies) > 0 && !w.placementUnknown()
	}
	if !connected && strings.HasPrefix(s.ID, SeriesDevice+"/") && slices.ContainsFunc(w.start, func(id string) bool { return strings.HasPrefix(id, NodeDevice+":") }) {
		return true
	}
	if connected || m == nil || m.devicesIncomplete || !strings.HasPrefix(s.ID, SeriesDevice+"/") {
		return false
	}
	return slices.ContainsFunc(seriesNodes(s), func(id string) bool { return m.devices[id] })
}

// reachedDevices counts the devices among a symptom's nodes.
func reachedDevices(reached map[string]bool) int {
	n := 0
	for id := range reached {
		if strings.HasPrefix(id, NodeDevice+":") {
			n++
		}
	}
	return n
}

// deviceBeside is how a device's CPU and frames moved around the symptom,
// beside its temperature.
func deviceBeside(s Series, series []Series, moved map[string]signatures.Availability) signatures.Availability {
	var out signatures.Availability
	label, _, _ := deviceMetricOf(s.ID)
	for _, other := range series {
		of, m, ok := deviceMetricOf(other.ID)
		state, judged := moved[other.ID]
		if ok && judged && of == label && (m.Kind == signatures.KindDeviceCPU || m.Kind == signatures.KindDeviceJank) {
			addMovement(&out, state)
		}
	}
	return out
}

// deviceEvents reports whether a series is of a device's crashes.
func deviceEvents(id string) bool {
	return strings.HasPrefix(id, SeriesDevice+"/") && !DeviceSeries(id)
}
