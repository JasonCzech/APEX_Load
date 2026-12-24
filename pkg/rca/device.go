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
// the device: device/<label>/<metric>. Each value is the average of a bucket's
// samples and its Count how many there were.
const SeriesDeviceMetric = "device_metric"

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
)

// DeviceBuckets are the widths a device metric's buckets may have, and
// DeviceBucketSamples how many samples the median bucket must hold: the
// narrowest that does is used.
var DeviceBuckets = []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute}

const DeviceBucketSamples = 3

// DeviceMetric is a metric that may be a cause, and how high it must be held
// for that: at least Level, and at least Rise, and Share of it, above what it
// was before.
type DeviceMetric struct {
	Name, Unit, Kind string
	// Level is an absolute value, 0 for none.
	Level float64
	// Rise is in the metric's unit, and Share a part of what it was before.
	// FromStart says that is the run's first bucket, not the time just before
	// the change.
	Rise, Share float64
	FromStart   bool
}

// DeviceMetrics are those metrics with their starting values. cpu_pct is the
// app's share of the whole device, not how busy the device was.
var DeviceMetrics = []DeviceMetric{
	{Name: "cpu_pct", Unit: "%", Kind: signatures.KindDeviceCPU, Level: 70},
	{Name: "mem_pss_mb", Unit: "MiB", Kind: signatures.KindDeviceMemory, Rise: 100, Share: 0.2, FromStart: true},
	{Name: "battery_temp_c", Unit: "°C", Kind: signatures.KindDeviceTemperature, Level: 40, Rise: 3},
	{Name: "janky_frames_pct", Unit: "%", Kind: signatures.KindDeviceJank, Rise: 10},
	{Name: "frame_p90_ms", Unit: "ms", Kind: signatures.KindDeviceJank, Level: 32},
}

// deviceMetricOf splits a device metric series' ID; ok is false for any other
// series, a device's crash counts included.
func deviceMetricOf(id string) (label string, metric DeviceMetric, ok bool) {
	name, ok := strings.CutPrefix(id, SeriesDevice+"/")
	at := strings.LastIndex(name, "/")
	if !ok || at < 0 {
		return "", DeviceMetric{}, false
	}
	i := slices.IndexFunc(DeviceMetrics, func(m DeviceMetric) bool { return m.Name == name[at+1:] })
	if i < 0 {
		return "", DeviceMetric{}, false
	}
	return name[:at], DeviceMetrics[i], true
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
// devices are how many ran what the symptom is about.
func deviceFit(a, symptom Anomaly, s Series, devices int, windowStart time.Time, params Params) (dependencyFit, Anomaly) {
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
	case devices > 1:
		fit = fit.capped(ConfidenceMedium, deviceUnknown(devices))
	}
	return fit, a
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
// none of what the symptom is about: every device row was placed, and this
// device's were of something else.
func (w symptomWalk) excludesDevice(s Series, connected bool) bool {
	m := w.graph.calls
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
	_, _, sampled := deviceMetricOf(id)
	return strings.HasPrefix(id, SeriesDevice+"/") && !sampled
}
