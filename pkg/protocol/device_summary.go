package protocol

import (
	"cmp"
	"encoding/json"
	"maps"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// DeviceSummaryVersion is the version of a DeviceSummary's JSON on the wire
// (MetricsBatch.device_summary_json). A reader ignores a summary of another
// version: the device series is then unknown for that window, never zero.
const DeviceSummaryVersion = 1

// MaxDeviceSummaryLabels bounds the device labels a summary keeps; samples
// of a later label count under DeviceSummaryOtherLabel.
const MaxDeviceSummaryLabels = 64

// DeviceSummaryOtherLabel collects the devices past MaxDeviceSummaryLabels.
const DeviceSummaryOtherLabel = "__other__"

// DeviceSummaryUnknownLabel names samples whose device had no label.
const DeviceSummaryUnknownLabel = "unknown"

// MaxDeviceSummaryMetrics bounds the metric names one device keeps.
const MaxDeviceSummaryMetrics = 32

// MaxDeviceSummaryBytes bounds a summary's JSON on the wire.
const MaxDeviceSummaryBytes = 256 * 1024

const maxDeviceSummaryTextBytes = 256

// maxDeviceSummaryLabelBytes bounds a device label: room for the 96 runes a
// session record's label may hold (deviceprovider's maxLabelRunes) at four
// bytes each, so a multibyte label keeps its trailing device tag instead of
// two devices merging under one cut label.
const maxDeviceSummaryLabelBytes = 96 * utf8.UTFMax

// MaxDeviceSummarySessions bounds the flushed session records a summary
// keeps, and maxDeviceSessionRecordBytes the JSON of one.
const (
	MaxDeviceSummarySessions    = 32
	maxDeviceSessionRecordBytes = 8 * 1024
)

// SampleKindDeviceSamples marks a result that only carries a device
// observer's samples (ClientMetrics.Device): those taken after the virtual
// user's last step, flushed at the end of its session. It is no request:
// the metrics collector reads its samples and nothing else.
const SampleKindDeviceSamples = "device_samples"

// DeviceSampleFlusher is a protocol whose device observer can hand over the
// samples it took since the last step's result, when no step will carry
// them (the virtual user is ending). The engine calls it before Teardown;
// it returns nil when nothing is pending.
type DeviceSampleFlusher interface {
	FlushDeviceSamples() *DeviceMetrics
}

// Device event counters: what a device observer counts per device label
// besides its samples (DeviceLabelSummary.AppCrashes, AppNotResponding).
const (
	DeviceCounterAppCrashes       = "app_crashes"
	DeviceCounterAppNotResponding = "app_not_responding"
)

// DeviceSummary aggregates device observer samples over a window (a live
// interval) or a whole run, per device label. Counters are window counts
// (never running totals), so summaries of windows, groups and generators
// add up: a run's summary holds the run's totals, an interval's the
// events of that interval, and a running total is the sum of the
// intervals so far (DeviceCrashRunningTotals).
type DeviceSummary struct {
	// SampleCount is how many sample rounds the summary covers;
	// SkippedTicks how many sampling ticks took no sample (inside a step,
	// or paused after a timed-out round); DroppedSamples how many rounds
	// were lost before they reached a result.
	SampleCount    int64 `json:"sample_count"`
	SkippedTicks   int64 `json:"skipped_ticks,omitempty"`
	DroppedSamples int64 `json:"dropped_samples,omitempty"`
	// AppCrashes and AppNotResponding count the crashes and not-responding
	// events the device observers detected in the window, all devices
	// together.
	AppCrashes       int64                          `json:"app_crashes,omitempty"`
	AppNotResponding int64                          `json:"app_not_responding,omitempty"`
	Devices          map[string]*DeviceLabelSummary `json:"devices,omitempty"`
	// Sessions are the device session records that changed after a
	// virtual user's last step (a metric source dropped, the app found),
	// flushed when it ended: no step result carries them, so the run
	// report reads them here. Bounded by MaxDeviceSummarySessions.
	Sessions []DeviceSessionRecord `json:"sessions,omitempty"`
	// SessionsDropped counts the flushed session records left out: past
	// MaxDeviceSummarySessions, or shed to keep the summary within
	// MaxDeviceSummaryBytes on the wire.
	SessionsDropped int64 `json:"sessions_dropped,omitempty"`
}

// DeviceSessionRecord is one virtual user's device session record as its
// last flush carried it: the record's protocol evidence JSON
// (deviceprovider.SessionRecord), and when it was flushed.
type DeviceSessionRecord struct {
	Group   string          `json:"group"`
	VUserID int             `json:"vuser_id"`
	At      time.Time       `json:"at"`
	Record  json.RawMessage `json:"record"`
}

// DeviceLabelSummary is one device's share of a DeviceSummary.
type DeviceLabelSummary struct {
	DeviceLabel    string `json:"device_label"`
	AppPackage     string `json:"app_package,omitempty"`
	SampleCount    int64  `json:"sample_count"`
	SkippedTicks   int64  `json:"skipped_ticks,omitempty"`
	DroppedSamples int64  `json:"dropped_samples,omitempty"`
	// CrashWatch says a device observer watched this device for crashes in
	// the window, so zero crashes means none was detected rather than none
	// looked for. AppCrashes and AppNotResponding are the window's counts.
	CrashWatch       bool  `json:"crash_watch,omitempty"`
	AppCrashes       int64 `json:"app_crashes,omitempty"`
	AppNotResponding int64 `json:"app_not_responding,omitempty"`
	// NoHangWatch says an observer that watched this device cannot detect a
	// frozen app (DeviceMetrics.NoHangWatch): zero not-responding events
	// then means none was looked for (HangMeasured).
	NoHangWatch bool `json:"no_hang_watch,omitempty"`
	// NoHangPending and NoHangProved are DeviceMetrics' of the same names:
	// some result said the zero was not proven yet, and some that it was.
	NoHangPending bool `json:"no_hang_pending,omitempty"`
	NoHangProved  bool `json:"no_hang_proved,omitempty"`
	// DeviceModel is an iPad's hardware model, else empty.
	DeviceModel string                          `json:"device_model,omitempty"`
	LastAt      time.Time                       `json:"last_at,omitzero"`
	Metrics     map[string]*DeviceMetricSummary `json:"metrics,omitempty"`
}

// DeviceMetricSummary is one metric of one device: how many samples had
// it, their average and maximum, and the latest value (by the generator's
// sample time) with its source.
type DeviceMetricSummary struct {
	Count  int64     `json:"count"`
	Avg    float64   `json:"avg"`
	Max    float64   `json:"max"`
	Last   float64   `json:"last"`
	LastAt time.Time `json:"last_at,omitzero"`
	Source string    `json:"source,omitempty"`
}

func boundDeviceSummaryText(text string) string {
	return boundDeviceSummaryBytes(text, maxDeviceSummaryTextBytes)
}

func boundDeviceSummaryLabel(label string) string {
	return boundDeviceSummaryBytes(label, maxDeviceSummaryLabelBytes)
}

// DeviceSummaryLabel is the label a summary files a device's samples
// under: trimmed and bounded, DeviceSummaryUnknownLabel when empty (before
// the MaxDeviceSummaryLabels overflow).
func DeviceSummaryLabel(label string) string {
	if label = boundDeviceSummaryLabel(label); label != "" {
		return label
	}
	return DeviceSummaryUnknownLabel
}

func boundDeviceSummaryBytes(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

// device returns the label's entry, creating it (or the overflow entry
// once MaxDeviceSummaryLabels labels exist).
func (s *DeviceSummary) device(label string) *DeviceLabelSummary {
	label = DeviceSummaryLabel(label)
	if s.Devices == nil {
		s.Devices = map[string]*DeviceLabelSummary{}
	}
	if entry := s.Devices[label]; entry != nil {
		return entry
	}
	labels := len(s.Devices)
	if _, ok := s.Devices[DeviceSummaryOtherLabel]; ok {
		labels--
	}
	if labels >= MaxDeviceSummaryLabels {
		label = DeviceSummaryOtherLabel
		if entry := s.Devices[label]; entry != nil {
			return entry
		}
	}
	entry := &DeviceLabelSummary{DeviceLabel: label}
	s.Devices[label] = entry
	return entry
}

func (d *DeviceLabelSummary) metric(name string) *DeviceMetricSummary {
	if d.Metrics == nil {
		d.Metrics = map[string]*DeviceMetricSummary{}
	}
	if entry := d.Metrics[name]; entry != nil {
		return entry
	}
	if len(d.Metrics) >= MaxDeviceSummaryMetrics {
		return nil
	}
	entry := &DeviceMetricSummary{}
	d.Metrics[name] = entry
	return entry
}

func validDeviceValue(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

// AddSamples counts a device's sample rounds.
func (s *DeviceSummary) AddSamples(label, appPackage string, samples []DeviceSample) {
	if s == nil || len(samples) == 0 {
		return
	}
	device := s.device(label)
	if app := boundDeviceSummaryText(appPackage); app != "" {
		device.AppPackage = app
	}
	for _, sample := range samples {
		s.SampleCount++
		device.SampleCount++
		if sample.At.After(device.LastAt) {
			device.LastAt = sample.At
		}
		for name, value := range sample.Values {
			name = boundDeviceSummaryText(name)
			if name == "" || !validDeviceValue(value) {
				continue
			}
			metric := device.metric(name)
			if metric == nil {
				continue
			}
			metric.add(&DeviceMetricSummary{Count: 1, Avg: value, Max: value, Last: value, LastAt: sample.At, Source: boundDeviceSummaryText(sample.Sources[name])})
		}
	}
}

// AddMeasures counts a device's step measures (DeviceMetrics.Measures) into
// its metrics, as AddSamples counts sampled values, without counting them
// as sample rounds.
func (s *DeviceSummary) AddMeasures(label, appPackage string, measures []DeviceSample) {
	if s == nil || len(measures) == 0 {
		return
	}
	device := s.device(label)
	if app := boundDeviceSummaryText(appPackage); app != "" && device.AppPackage == "" {
		device.AppPackage = app
	}
	for _, measure := range measures {
		for name, value := range measure.Values {
			name = boundDeviceSummaryText(name)
			if name == "" || !validDeviceValue(value) {
				continue
			}
			if metric := device.metric(name); metric != nil {
				metric.add(&DeviceMetricSummary{Count: 1, Avg: value, Max: value, Last: value, LastAt: measure.At, Source: boundDeviceSummaryText(measure.Sources[name])})
			}
		}
	}
}

// AddCounters adds a device's skipped ticks and lost rounds.
func (s *DeviceSummary) AddCounters(label string, skipped, dropped int64) {
	if s == nil || (skipped <= 0 && dropped <= 0) {
		return
	}
	device := s.device(label)
	skipped, dropped = max(skipped, 0), max(dropped, 0)
	s.SkippedTicks += skipped
	s.DroppedSamples += dropped
	device.SkippedTicks += skipped
	device.DroppedSamples += dropped
}

// DeviceNotRespondingNotMeasured is why a device has no count of
// not-responding events (NoHangWatch).
const DeviceNotRespondingNotMeasured = "not measured on iOS"

// CrashMeasured reports that the device's crash count says something: it
// was watched for crashes, or an event was counted.
func (d *DeviceLabelSummary) CrashMeasured() bool {
	return d != nil && (d.CrashWatch || d.AppCrashes > 0 || d.AppNotResponding > 0)
}

// HangUnproven reports that zero not-responding events of the device prove
// nothing: its observer cannot detect a frozen app, or its freeze check has
// had no answered look.
func (d *DeviceLabelSummary) HangUnproven() bool {
	return d != nil && (d.NoHangWatch || d.NoHangPending && !d.NoHangProved)
}

// AddHangCheck notes what a watched device's freeze check has shown so far,
// and an iPad's model; either may be empty. It adds no device of its own.
func (s *DeviceSummary) AddHangCheck(label, model string, pending, proved bool) {
	if s == nil || (model == "" && !pending && !proved) {
		return
	}
	device := s.Devices[DeviceSummaryLabel(label)]
	if device == nil {
		return
	}
	device.NoHangPending = device.NoHangPending || pending
	device.NoHangProved = device.NoHangProved || proved
	device.DeviceModel = cmp.Or(boundDeviceSummaryText(model), device.DeviceModel)
}

// HangMeasured reports the same for its not-responding count, which an
// observer that cannot detect a frozen app leaves unmeasured.
func (d *DeviceLabelSummary) HangMeasured() bool {
	return d != nil && (d.AppNotResponding > 0 || d.CrashMeasured() && !d.HangUnproven())
}

// AddCrashCounts adds a device's crashes and not-responding events (the
// window's, never running totals) and notes that it was watched, and
// whether its observer cannot detect a frozen app (noHangWatch).
func (s *DeviceSummary) AddCrashCounts(label string, watched, noHangWatch bool, crashes, notResponding int64) {
	crashes, notResponding = max(crashes, 0), max(notResponding, 0)
	if s == nil || (!watched && crashes == 0 && notResponding == 0) {
		return
	}
	if strings.TrimSpace(label) == "" && crashes == 0 && notResponding == 0 {
		// A session with no device label and nothing counted is no device
		// to list: every Appium session that watches an app claims the
		// watch, metrics on or off.
		return
	}
	device := s.device(label)
	device.CrashWatch = device.CrashWatch || watched || crashes > 0 || notResponding > 0
	device.NoHangWatch = device.NoHangWatch || watched && noHangWatch
	s.AppCrashes += crashes
	s.AppNotResponding += notResponding
	device.AppCrashes += crashes
	device.AppNotResponding += notResponding
}

// add merges another summary of the same metric: counts add, the average
// is weighted by them, the maximum is the larger, and the latest value
// (by sample time) wins.
func (m *DeviceMetricSummary) add(other *DeviceMetricSummary) {
	if other == nil || other.Count <= 0 {
		return
	}
	if m.Count <= 0 {
		*m = *other
		return
	}
	total := m.Count + other.Count
	m.Avg = m.Avg*(float64(m.Count)/float64(total)) + other.Avg*(float64(other.Count)/float64(total))
	m.Max = max(m.Max, other.Max)
	if !other.LastAt.Before(m.LastAt) {
		m.Last, m.LastAt, m.Source = other.Last, other.LastAt, other.Source
	}
	m.Count = total
}

// MergeDeviceSummaries adds src into *dst (allocating it): counters add,
// devices merge by label (bounded as AddSamples bounds them) and each
// metric merges as DeviceMetricSummary.add says.
func MergeDeviceSummaries(dst **DeviceSummary, src *DeviceSummary) {
	if dst == nil || src == nil {
		return
	}
	if *dst == nil {
		*dst = &DeviceSummary{}
	}
	out := *dst
	out.SampleCount += max(src.SampleCount, 0)
	out.SkippedTicks += max(src.SkippedTicks, 0)
	out.DroppedSamples += max(src.DroppedSamples, 0)
	out.AppCrashes += max(src.AppCrashes, 0)
	out.AppNotResponding += max(src.AppNotResponding, 0)
	for _, label := range sortedDeviceLabels(src.Devices) {
		from := src.Devices[label]
		if from == nil {
			continue
		}
		to := out.device(label)
		if from.AppPackage != "" && (to.AppPackage == "" || !from.LastAt.Before(to.LastAt)) {
			to.AppPackage = boundDeviceSummaryText(from.AppPackage)
		}
		to.SampleCount += max(from.SampleCount, 0)
		to.SkippedTicks += max(from.SkippedTicks, 0)
		to.DroppedSamples += max(from.DroppedSamples, 0)
		to.CrashWatch = to.CrashWatch || from.CrashWatch
		to.NoHangWatch = to.NoHangWatch || from.NoHangWatch
		to.NoHangPending = to.NoHangPending || from.NoHangPending
		to.NoHangProved = to.NoHangProved || from.NoHangProved
		to.DeviceModel = cmp.Or(to.DeviceModel, boundDeviceSummaryText(from.DeviceModel))
		to.AppCrashes += max(from.AppCrashes, 0)
		to.AppNotResponding += max(from.AppNotResponding, 0)
		if from.LastAt.After(to.LastAt) {
			to.LastAt = from.LastAt
		}
		for _, name := range sortedDeviceMetricNames(from.Metrics) {
			value := from.Metrics[name]
			if value == nil || value.Count <= 0 || !validDeviceValue(value.Avg) || !validDeviceValue(value.Max) || !validDeviceValue(value.Last) {
				continue
			}
			name = boundDeviceSummaryText(name)
			if name == "" {
				continue
			}
			if metric := to.metric(name); metric != nil {
				copied := *value
				copied.Source = boundDeviceSummaryText(copied.Source)
				metric.add(&copied)
			}
		}
	}
	out.SessionsDropped += max(src.SessionsDropped, 0)
	for _, session := range src.Sessions {
		out.addSessionRecord(session)
	}
}

func sortedDeviceLabels(devices map[string]*DeviceLabelSummary) []string {
	labels := make([]string, 0, len(devices))
	for label := range devices {
		labels = append(labels, label)
	}
	// The overflow entry merges last, so a named device never folds into it
	// while there is room.
	sortStringsOtherLast(labels)
	return labels
}

func sortedDeviceMetricNames(metrics map[string]*DeviceMetricSummary) []string {
	names := make([]string, 0, len(metrics))
	for name := range metrics {
		names = append(names, name)
	}
	sortStringsOtherLast(names)
	return names
}

func sortStringsOtherLast(values []string) {
	sort.Slice(values, func(i, j int) bool {
		a, b := values[i], values[j]
		if (a == DeviceSummaryOtherLabel) != (b == DeviceSummaryOtherLabel) {
			return b == DeviceSummaryOtherLabel
		}
		return a < b
	})
}

// Empty reports a summary that covers nothing.
func (s *DeviceSummary) Empty() bool {
	return s == nil || (s.SampleCount == 0 && s.SkippedTicks == 0 && s.DroppedSamples == 0 && s.AppCrashes == 0 && s.AppNotResponding == 0 &&
		len(s.Devices) == 0 && len(s.Sessions) == 0 && s.SessionsDropped == 0)
}

// AddSession keeps a virtual user's flushed session record (its protocol
// evidence): a later one for the same virtual user replaces it; past
// MaxDeviceSummarySessions it is left out and counted (SessionsDropped);
// one over maxDeviceSessionRecordBytes is not a record and is ignored.
func (s *DeviceSummary) AddSession(group string, vuser int, at time.Time, record map[string]any) {
	if s == nil || len(record) == 0 {
		return
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return
	}
	s.addSessionRecord(DeviceSessionRecord{Group: group, VUserID: vuser, At: at, Record: raw})
}

func (s *DeviceSummary) addSessionRecord(record DeviceSessionRecord) {
	if len(record.Record) == 0 || len(record.Record) > maxDeviceSessionRecordBytes {
		return
	}
	var object map[string]any
	if json.Unmarshal(record.Record, &object) != nil || object == nil {
		return
	}
	record.Group = boundDeviceSummaryText(record.Group)
	record.Record = append(json.RawMessage(nil), record.Record...)
	for i := range s.Sessions {
		if s.Sessions[i].Group == record.Group && s.Sessions[i].VUserID == record.VUserID {
			if !record.At.Before(s.Sessions[i].At) {
				s.Sessions[i] = record
			}
			return
		}
	}
	if len(s.Sessions) < MaxDeviceSummarySessions {
		s.Sessions = append(s.Sessions, record)
		return
	}
	s.SessionsDropped++
}

// ApproxBytes estimates the summary's memory: its labels, metrics and
// flushed session records (up to MaxDeviceSummarySessions of
// maxDeviceSessionRecordBytes each).
func (s *DeviceSummary) ApproxBytes() int {
	if s == nil {
		return 0
	}
	bytes := 128
	for label, device := range s.Devices {
		bytes += len(label) + 256
		if device == nil {
			continue
		}
		bytes += len(device.AppPackage)
		for name := range device.Metrics {
			bytes += len(name) + 160
		}
	}
	for _, session := range s.Sessions {
		bytes += len(session.Group) + len(session.Record) + 96
	}
	return bytes
}

// Clone copies the summary deeply.
func (s *DeviceSummary) Clone() *DeviceSummary {
	if s == nil {
		return nil
	}
	out := *s
	if s.Devices != nil {
		out.Devices = make(map[string]*DeviceLabelSummary, len(s.Devices))
		for label, device := range s.Devices {
			if device == nil {
				continue
			}
			copied := *device
			if device.Metrics != nil {
				copied.Metrics = make(map[string]*DeviceMetricSummary, len(device.Metrics))
				for name, metric := range device.Metrics {
					if metric == nil {
						continue
					}
					value := *metric
					copied.Metrics[name] = &value
				}
			}
			out.Devices[label] = &copied
		}
	}
	if s.Sessions != nil {
		out.Sessions = make([]DeviceSessionRecord, len(s.Sessions))
		for i, session := range s.Sessions {
			out.Sessions[i] = session
			out.Sessions[i].Record = append(json.RawMessage(nil), session.Record...)
		}
	}
	return &out
}

// EncodeDeviceSummary is the summary's wire JSON and version: "" and 0 when
// there is none. A summary over MaxDeviceSummaryBytes sheds its flushed
// session records first, oldest first (counted in SessionsDropped); only
// one whose samples and counts alone are over is not sent at all.
func EncodeDeviceSummary(s *DeviceSummary) (string, uint32) {
	if s.Empty() {
		return "", 0
	}
	data, err := json.Marshal(s)
	if err != nil {
		return "", 0
	}
	if len(data) > MaxDeviceSummaryBytes && len(s.Sessions) > 0 {
		shed := s.Clone()
		sort.SliceStable(shed.Sessions, func(i, j int) bool { return shed.Sessions[i].At.Before(shed.Sessions[j].At) })
		for len(data) > MaxDeviceSummaryBytes && len(shed.Sessions) > 0 {
			// Shed about the share that is over, at least one record.
			over := len(data) - MaxDeviceSummaryBytes
			count := 1
			for removed := len(shed.Sessions[0].Record); removed < over && count < len(shed.Sessions); count++ {
				removed += len(shed.Sessions[count].Record)
			}
			shed.Sessions = shed.Sessions[count:]
			shed.SessionsDropped += int64(count)
			if data, err = json.Marshal(shed); err != nil {
				return "", 0
			}
		}
	}
	if len(data) > MaxDeviceSummaryBytes {
		return "", 0
	}
	return string(data), DeviceSummaryVersion
}

// DecodeDeviceSummary reads a summary from the wire. An absent, oversized,
// malformed or other-version summary reads as nil (unknown); what it holds
// is bounded and sanitized as a merge would.
func DecodeDeviceSummary(raw string, version uint32) *DeviceSummary {
	if raw == "" || version != DeviceSummaryVersion || len(raw) > MaxDeviceSummaryBytes {
		return nil
	}
	var decoded DeviceSummary
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return nil
	}
	return decoded.Sanitized()
}

// Sanitized is the summary as a merge into an empty one leaves it: labels
// and metrics bounded, negative counts and non-finite values dropped.
func (s *DeviceSummary) Sanitized() *DeviceSummary {
	if s == nil {
		return nil
	}
	var out *DeviceSummary
	MergeDeviceSummaries(&out, s)
	if out.Empty() {
		return nil
	}
	return out
}

// DeviceSummaryLabels lists a summary's device labels, sorted with the
// overflow entry last.
func DeviceSummaryLabels(s *DeviceSummary) []string {
	if s == nil {
		return nil
	}
	return sortedDeviceLabels(s.Devices)
}

// CompactDeviceMetrics is the copy of a result's device samples a metrics
// collector keeps: the label, app and counts bounded, each sample's values
// and sources (sources bounded), nothing else.
func CompactDeviceMetrics(d *DeviceMetrics) *DeviceMetrics {
	if d == nil {
		return nil
	}
	out := &DeviceMetrics{
		SampleCount:      d.SampleCount,
		SkippedTicks:     d.SkippedTicks,
		DroppedSamples:   d.DroppedSamples,
		TrimmedSamples:   d.TrimmedSamples,
		CrashWatch:       d.CrashWatch,
		AppCrashes:       d.AppCrashes,
		AppNotResponding: d.AppNotResponding,
		NoHangWatch:      d.NoHangWatch,
		NoHangPending:    d.NoHangPending,
		NoHangProved:     d.NoHangProved,
		DeviceModel:      boundDeviceSummaryText(d.DeviceModel),
		DeviceLabel:      boundDeviceSummaryLabel(d.DeviceLabel),
		AppPackage:       boundDeviceSummaryText(d.AppPackage),
		SessionRecord:    cloneEvidenceMap(d.SessionRecord),
		Sampler:          d.Sampler,
	}
	if len(d.Samples) > 0 {
		samples := d.Samples
		if len(samples) > MaxCarriedDeviceSamples {
			out.TrimmedSamples += len(samples) - MaxCarriedDeviceSamples
			samples = samples[len(samples)-MaxCarriedDeviceSamples:]
		}
		out.Samples = compactDeviceSamples(samples)
	}
	if len(d.Measures) > 0 {
		out.Measures = compactDeviceSamples(d.Measures[max(0, len(d.Measures)-MaxCarriedDeviceMeasures):])
	}
	return out
}

func compactDeviceSamples(samples []DeviceSample) []DeviceSample {
	out := make([]DeviceSample, len(samples))
	for i, sample := range samples {
		out[i] = DeviceSample{At: sample.At, Values: maps.Clone(sample.Values)}
		if len(sample.Sources) > 0 {
			out[i].Sources = make(map[string]string, len(sample.Sources))
			for name, source := range sample.Sources {
				out[i].Sources[name] = boundDeviceSummaryText(source)
			}
		}
	}
	return out
}

// cloneEvidenceMap copies protocol evidence deeply (maps and slices of the
// JSON shapes evidence holds).
func cloneEvidenceMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for key, value := range in {
		out[key] = cloneEvidenceValue(value)
	}
	return out
}

func cloneEvidenceValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return cloneEvidenceMap(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneEvidenceValue(item)
		}
		return out
	default:
		return value
	}
}

// DeviceCrashTotals is one device's crashes and not-responding events so
// far in a run.
type DeviceCrashTotals struct {
	AppCrashes       int64
	AppNotResponding int64
}

// DeviceCrashRunningTotals turns window summaries, in time order, into
// running totals: for each window, every device label watched for crashes
// in it or before, with its crashes and not-responding events up to the
// window's end. A window without a summary (nil) keeps the totals so far; a
// label not yet watched has no entry. Window counts merge across
// generators; running totals are derived here, after the merge. The device
// crash SLAs keep their own totals (they start at the SLA's window and
// read rows one at a time); nothing outside tests calls this.
func DeviceCrashRunningTotals(windows []*DeviceSummary) []map[string]DeviceCrashTotals {
	return deviceCrashCounts(windows, true)
}

// DeviceCrashWindowCounts turns window summaries, in time order, into each
// window's own counts: every device label watched for crashes in it or
// before, with the crashes and not-responding events counted in that
// window (0 when none, and for a window without a summary). Root-cause
// analysis reads these as event series.
func DeviceCrashWindowCounts(windows []*DeviceSummary) []map[string]DeviceCrashTotals {
	return deviceCrashCounts(windows, false)
}

func deviceCrashCounts(windows []*DeviceSummary, running bool) []map[string]DeviceCrashTotals {
	out := make([]map[string]DeviceCrashTotals, len(windows))
	totals := map[string]DeviceCrashTotals{}
	for i, window := range windows {
		if !running {
			for label := range totals {
				totals[label] = DeviceCrashTotals{}
			}
		}
		if window != nil {
			for label, device := range window.Devices {
				if !device.CrashMeasured() {
					continue
				}
				total := totals[label]
				total.AppCrashes += max(device.AppCrashes, 0)
				total.AppNotResponding += max(device.AppNotResponding, 0)
				totals[label] = total
			}
		}
		out[i] = maps.Clone(totals)
	}
	return out
}
