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
	"time"
	"unicode"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// MP7.1: the run report's "Device experience" section. The report already
// carries the device sessions (device_sessions, device_sessions_unopened)
// and the device metrics per device label (device_metrics); this file adds
// what a reader needs to judge the app on each device: per device the steps
// it ran and failed, its crashes and not-responding events and the evidence
// kept; per device and step the UI time percentiles and the share within
// the transition target; per device label the resource figures; and per
// device the UI time over the run against the active VUsers. Every figure
// covers the whole run (a scoped report says so). A value with no source is
// "not available" with the reason, never blank or zero.
//
// MP5.2 (network latency per step) adds its columns to the timing rows:
// DeviceExperienceTiming is where they go, read from the same step rows.

const (
	// deviceExperienceMaxTimings bounds the device × step rows the report
	// keeps (a digest each); steps past it are counted, not timed.
	deviceExperienceMaxTimings = 512
	// deviceExperienceTimingExactLimit is how many UI times a row keeps
	// exact before its percentiles come from a sketch.
	deviceExperienceTimingExactLimit = 256
	// deviceExperienceMaxCharts bounds the devices drawn as charts.
	deviceExperienceMaxCharts = 20
	// deviceExperienceChartPoints bounds the points of one device's chart.
	deviceExperienceChartPoints = 120
	// deviceExperienceMaxBuckets bounds one device's step buckets while the
	// report reads the run; past it the bucket widens.
	deviceExperienceMaxBuckets = 2048
	// deviceExperiencePrintedTimings is how many timing rows the PDF and
	// the deck print (the slowest by P95); the CSV writes every row.
	deviceExperiencePrintedTimings = 50
	// deviceExperienceMaxFiles bounds the evidence file names listed per
	// device (videos and logs).
	deviceExperienceMaxFiles = 12
	// deviceExperienceMaxNetworks bounds the network profiles listed per
	// device.
	deviceExperienceMaxNetworks = 4
	// deviceExperienceMaxLabels bounds the device labels followed per
	// recording (rows of an older archive have none, so one "recording"
	// holds all of a VUser's rows).
	deviceExperienceMaxLabels = 4
	// deviceExperienceMaxRecordings bounds the device sessions (recordings)
	// followed per VUser: a renewal opens a new one, and so does each
	// parallel branch; past it the rows share one.
	deviceExperienceMaxRecordings = 32
	// deviceExperienceMaxPendingSteps bounds the steps whose failures a
	// VUser holds before its session reaches a device.
	deviceExperienceMaxPendingSteps = 8
	// deviceExperienceMaxCrashLabels bounds the device labels a VUser's
	// crashes are counted under (one per session at most, each renewal
	// and parallel branch included).
	deviceExperienceMaxCrashLabels = deviceExperienceMaxRecordings * deviceExperienceMaxLabels
	// deviceExperienceMaxFirstSampleLabels bounds the device labels whose
	// first sample the report keeps (as protocol.DeviceSummary bounds its
	// labels).
	deviceExperienceMaxFirstSampleLabels = 64

	// deviceAppBuildUnavailable is why the app version and build are not
	// shown for a session record without them (an older generator's, or a
	// session that never opened), deviceAppBuildUnknown for one whose
	// provider, device and script named none.
	deviceAppBuildUnavailable = "app build not recorded"
	deviceAppBuildUnknown     = "the app's version is not known"
)

// RunArchiveDeviceExperience is the report's device experience: the rows
// its three tables and its charts show.
type RunArchiveDeviceExperience struct {
	Devices []DeviceExperienceDevice `json:"devices"`
	// DeviceNotes say which iOS devices were simulators or not confirmed, and
	// which iPads were hot. None for a run that did not record it.
	DeviceNotes []string `json:"device_notes,omitempty"`
	// AppWarnings name the apps the devices ran in more than one build.
	AppWarnings []string `json:"app_warnings,omitempty"`
	// AvailabilityNotes say what the check of the groups' devices before
	// the run could not tell.
	AvailabilityNotes []string `json:"availability_notes,omitempty"`
	// EvidenceDeletedAt is when the run's device video, screenshots and logs
	// were deleted, at the end of their retention.
	EvidenceDeletedAt time.Time `json:"evidence_deleted_at,omitzero"`
	// TimingNotes say which step runs were not timed and which times may
	// include the driver's wait for a still app.
	TimingNotes []string `json:"timing_notes,omitempty"`
	// IdleWaitSteps counts the step runs whose time to their next screen may
	// include the driver's wait for a still app.
	IdleWaitSteps int64 `json:"idle_wait_steps,omitempty"`
	// DevicesOmitted counts the device VUsers the report could not list
	// (past the device session and unopened VUser bounds).
	DevicesOmitted int                      `json:"devices_omitted,omitempty"`
	Timings        []DeviceExperienceTiming `json:"timings,omitempty"`
	// TimingsOmittedRuns counts the runs of the device × step rows past
	// deviceExperienceMaxTimings, which no row times.
	TimingsOmittedRuns int64                      `json:"timings_omitted_runs,omitempty"`
	Resources          []DeviceExperienceResource `json:"resources,omitempty"`
	// ResourcesUnavailable says why no device has resource figures.
	ResourcesUnavailable string                  `json:"resources_unavailable,omitempty"`
	Charts               []DeviceExperienceChart `json:"charts,omitempty"`
	// ChartsOmitted counts the listed devices with UI times that have no
	// chart: charts go to the first deviceExperienceMaxCharts devices to
	// report a UI time in the run.
	ChartsOmitted int `json:"charts_omitted,omitempty"`
	// UnattributedCrashes are the crashes and not-responding events the
	// device metrics count on a device label beyond what its devices' steps
	// name (found after a last step or between sessions), when more than
	// one listed device used the label, so no row can take them.
	UnattributedCrashes []DeviceExperienceCrashRemainder `json:"unattributed_crashes,omitempty"`
}

// DeviceExperienceCrashRemainder is one device label's crashes and
// not-responding events that no step named.
type DeviceExperienceCrashRemainder struct {
	DeviceLabel   string `json:"device_label"`
	Crashes       int64  `json:"crashes,omitempty"`
	NotResponding int64  `json:"not_responding,omitempty"`
	// WithUnlisted is set when device VUsers past the report's device
	// bound also used the label: the count then includes what their steps
	// named.
	WithUnlisted bool `json:"with_unlisted,omitempty"`
}

// DeviceExperienceDevice is one device observer VUser: its session (the
// latest when it was renewed) and what it ran.
type DeviceExperienceDevice struct {
	// Name is the row's name in every table: the device label, with the
	// group and VUser when another row shares it or there is no label.
	Name       string `json:"name"`
	SessionKey string `json:"session_key"`
	Group      string `json:"group"`
	VUserID    int    `json:"vuser_id"`
	// Started is false for a VUser whose session never opened;
	// FailureReason is then its first error.
	Started       bool   `json:"started"`
	FailureReason string `json:"failure_reason,omitempty"`
	// FailureReasonPlain is why that session did not open in APEX's own
	// words, without any of the driver's or the device's. Empty when no
	// error was recorded.
	FailureReasonPlain string `json:"failure_reason_plain,omitempty"`
	Provider           string `json:"provider,omitempty"`
	DashboardURL       string `json:"dashboard_url,omitempty"`
	DeviceLabel        string `json:"device_label,omitempty"`
	Model              string `json:"model,omitempty"`
	OS                 string `json:"os,omitempty"`
	// DeviceTag, DeviceKind, WindowSize, Orientation, ThermalStart and
	// ThermalEnd are the DeviceSession fields; all but the tag are an iOS
	// device's only, and empty is unknown.
	DeviceTag    string `json:"device_tag,omitempty"`
	DeviceKind   string `json:"device_kind,omitempty"`
	WindowSize   string `json:"window_size,omitempty"`
	Orientation  string `json:"orientation,omitempty"`
	ThermalStart string `json:"thermal_start,omitempty"`
	ThermalEnd   string `json:"thermal_end,omitempty"`
	AppPackage   string `json:"app_package,omitempty"`
	// AppID, AppVersion and AppBuild name the app build the session opened;
	// AppSource says where the version and build came from ("provider",
	// "device" or "declared"). AppBuildUnavailable says why neither is shown.
	AppID               string `json:"app_id,omitempty"`
	AppVersion          string `json:"app_version,omitempty"`
	AppBuild            string `json:"app_build,omitempty"`
	AppSource           string `json:"app_source,omitempty"`
	AppBuildUnavailable string `json:"app_build_unavailable,omitempty"`
	// Networks are the network profiles applied to the device's steps;
	// NetworkUnavailable says why there are none.
	Networks           []string `json:"networks,omitempty"`
	NetworkUnavailable string   `json:"network_unavailable,omitempty"`
	// OtherLabels are the other devices the VUser's steps reported when a
	// renewed session landed on another device; ParallelLabels those its
	// parallel branches drove at the same time (each opens a session of
	// its own). The row's counts include every one of its sessions.
	OtherLabels    []string  `json:"other_labels,omitempty"`
	ParallelLabels []string  `json:"parallel_labels,omitempty"`
	Steps          int64     `json:"steps"`
	FailedSteps    int64     `json:"failed_steps"`
	FirstStepAt    time.Time `json:"first_step_at,omitzero"`
	LastStepAt     time.Time `json:"last_step_at,omitzero"`
	// Crashes and NotResponding are the app crashes and not-responding
	// events crash detection found; CrashesUnavailable says why there are
	// no counts (detection was off), NotRespondingUnavailable why only
	// NotResponding is missing (an iOS session without a freeze check).
	// CrashesFromMetrics and
	// NotRespondingFromMetrics are the part of them no step named (found
	// after the last step or between sessions), taken from the device
	// metrics of the device only this row used.
	Crashes                  *int64 `json:"crashes,omitempty"`
	NotResponding            *int64 `json:"not_responding,omitempty"`
	CrashesUnavailable       string `json:"crashes_unavailable,omitempty"`
	NotRespondingUnavailable string `json:"not_responding_unavailable,omitempty"`
	CrashesFromMetrics       int64  `json:"crashes_from_metrics,omitempty"`
	// CrashesClosedFromOutside counts, among Crashes, the app being closed by
	// something else than itself (ClosedFromOutside on the step).
	CrashesClosedFromOutside int64                    `json:"crashes_closed_from_outside,omitempty"`
	NotRespondingFromMetrics int64                    `json:"not_responding_from_metrics,omitempty"`
	Evidence                 DeviceExperienceEvidence `json:"evidence"`
	// PixelsNote says why the device's screenshots and video were not kept:
	// a secret-store value reached the device. Empty when none did.
	PixelsNote string `json:"pixels_note,omitempty"`
	// VideoRecording is "on" or "off" as far as the run tells whether the
	// screen of an iPad on its own Appium server was recorded, else empty. A
	// run comparison reads it from the stored report.
	VideoRecording string `json:"video_recording,omitempty"`

	// labelCrashes are Crashes and NotResponding by the device label of the
	// rows that counted them (before the device metrics add any), so a
	// label several rows used can be reconciled on its own;
	// labelCrashesPartial is set when the session followed more labels than
	// deviceExperienceMaxCrashLabels and some went uncounted by label.
	labelCrashes        map[string]deviceExperienceCrashCount
	labelCrashesPartial bool
	// noHangWatch withdraws a NotResponding of zero once the device metrics
	// are reconciled, and freezeUnavailable is why its session said the check
	// could not run.
	noHangWatch       bool
	freezeUnavailable string
}

// deviceExperienceCrashCount is a count of crashes and not-responding
// events.
type deviceExperienceCrashCount struct {
	crashes, notResponding int64
}

// DeviceExperienceEvidence is the evidence a device's sessions kept and
// left out.
type DeviceExperienceEvidence struct {
	Videos      int                        `json:"videos"`
	Screenshots int                        `json:"screenshots"`
	Logs        int                        `json:"logs"`
	Omitted     []DeviceExperienceOmission `json:"omitted,omitempty"`
	// Files are the kept videos and logs by name (download needs editor
	// access); FilesOmitted counts those past deviceExperienceMaxFiles or
	// past what one report builder table cell holds (512 bytes).
	Files        []DeviceExperienceFile `json:"files,omitempty"`
	FilesOmitted int                    `json:"files_omitted,omitempty"`
	// Unavailable says why the evidence is not known (none was kept for
	// the run, or its index could not be read).
	Unavailable string `json:"unavailable,omitempty"`
	// VideoNotes say, for an iPad on its own Appium server, that a lost
	// recording may still be on it (and then how many it took), and why it
	// was not recorded or no longer.
	VideoNotes []string `json:"video_notes,omitempty"`
}

// DeviceExperienceOmission counts the artifacts of one kind left out for
// one reason.
type DeviceExperienceOmission struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	Count  int64  `json:"count"`
}

// DeviceExperienceFile is one kept video or log.
type DeviceExperienceFile struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// deviceExperienceCommandOnly is a timing row's UIUnavailable for a step
// none of whose successful runs settled on a screen.
const deviceExperienceCommandOnly = "no run settled on a screen (a command-only step)"

// deviceExperienceReadyBefore is why a step none of whose successful runs
// was timed has no UI time, and deviceExperienceReadyBeforeTarget why no
// target judged it.
const (
	deviceExperienceReadyBefore       = "its screen was already there before the command"
	deviceExperienceReadyBeforeTarget = "no run was judged (" + deviceExperienceReadyBefore + ")"
	// deviceExperienceNotTimedTarget is the same where a run was left in
	// doubt, so that when its screen came is not known (the reason why it has
	// no UI time is dsl.TransactionSLANotTimedReason).
	deviceExperienceNotTimedTarget = "no run was judged (" + dsl.TransactionSLANotTimedReason + ")"
)

// DeviceExperienceTiming is one device and step: its UI times and the share
// within the transition target.
type DeviceExperienceTiming struct {
	Device     string `json:"device"`
	SessionKey string `json:"session_key"`
	Step       string `json:"step"`
	// Count is the step's runs, Failed the failed ones among them and TimedOut
	// those of them that are classed as timeouts (engine.ClassifyError);
	// NoUITime
	// the successful runs with no UI time (a command-only step, one that did
	// not settle on a screen, a launch whose time was not measured, a
	// screen that came at an unknown time, one already there before the
	// command). ReadyBeforeTap is how many of the NoUITime runs are of that
	// last kind.
	Count          int64 `json:"count"`
	Failed         int64 `json:"failed"`
	TimedOut       int64 `json:"timed_out,omitempty"`
	NoUITime       int64 `json:"no_ui_time,omitempty"`
	ReadyBeforeTap int64 `json:"ready_before_tap,omitempty"`
	// UI time percentiles over the successful runs that have one (a launch
	// step's is its launch time); UIUnavailable says why there are none.
	UIP50Ms           *float64 `json:"ui_p50_ms,omitempty"`
	UIP90Ms           *float64 `json:"ui_p90_ms,omitempty"`
	UIP95Ms           *float64 `json:"ui_p95_ms,omitempty"`
	PercentileQuality string   `json:"percentile_quality,omitempty"`
	UIUnavailable     string   `json:"ui_unavailable,omitempty"`
	// Command percentiles are the time the command itself took (the tap, the
	// launch) over the same runs as the UI time, so that a slow step can be
	// laid to the app or to the command.
	CommandP50Ms *float64 `json:"command_p50_ms,omitempty"`
	CommandP90Ms *float64 `json:"command_p90_ms,omitempty"`
	// IdleWaitIncluded is how many runs behind the percentiles may include
	// the driver's wait for the app to be still.
	IdleWaitIncluded int64 `json:"idle_wait_included,omitempty"`
	// WithinTargetPct is the share of the step's judged runs within the
	// response-time target (the Appium built-in judges single screen
	// transitions), TargetMs the target when one threshold applies;
	// TargetUnavailable says why there is no share, or, with a share, why
	// there is no single target (it varied).
	WithinTargetPct   *float64 `json:"within_target_pct,omitempty"`
	Judged            int64    `json:"judged,omitempty"`
	TargetMs          *float64 `json:"target_ms,omitempty"`
	TargetUnavailable string   `json:"target_unavailable,omitempty"`
	// LaunchCold and LaunchWarm count a launch step's successful runs by
	// the mode they counted as.
	LaunchCold int64 `json:"launch_cold,omitempty"`
	LaunchWarm int64 `json:"launch_warm,omitempty"`
	// LaunchColdTimed and LaunchWarmTimed count those of them with a launch
	// time: the launches the percentiles cover.
	LaunchColdTimed int64 `json:"launch_cold_timed,omitempty"`
	LaunchWarmTimed int64 `json:"launch_warm_timed,omitempty"`
	// Launch marks an app launch step: a run of it carried launch evidence,
	// which a failed launch does too, in neither count above.
	Launch bool `json:"launch,omitempty"`
}

// DeviceExperienceResource is one device label's resource figures.
type DeviceExperienceResource struct {
	Device      string `json:"device"`
	DeviceLabel string `json:"device_label"`
	AppPackage  string `json:"app_package,omitempty"`
	Samples     int64  `json:"samples"`
	// The figures: CPU average and maximum (%), memory maximum and growth
	// (MB, last sample minus first), battery drop (points, first minus
	// last) and janky-frame share (%), each with its source.
	CPUAvg      DeviceExperienceValue     `json:"cpu_avg"`
	CPUMax      DeviceExperienceValue     `json:"cpu_max"`
	MemoryMax   DeviceExperienceValue     `json:"memory_max"`
	MemoryGrow  DeviceExperienceValue     `json:"memory_growth"`
	BatteryDrop DeviceExperienceValue     `json:"battery_drop"`
	JankyPct    DeviceExperienceValue     `json:"janky_pct"`
	Sources     []DeviceMetricSourceLabel `json:"sources,omitempty"`
}

// DeviceExperienceValue is a figure or why it is not available.
type DeviceExperienceValue struct {
	Value       *float64 `json:"value,omitempty"`
	Unavailable string   `json:"unavailable,omitempty"`
}

// DeviceMetricSourceLabel names where one metric came from.
type DeviceMetricSourceLabel struct {
	Metric string `json:"metric"`
	Source string `json:"source,omitempty"`
	Scope  string `json:"scope,omitempty"`
	// Unavailable says why the metric was not sampled.
	Unavailable string `json:"unavailable,omitempty"`
}

// DeviceExperienceChart is one device's UI time over the run against the
// active VUsers.
type DeviceExperienceChart struct {
	Device     string                       `json:"device"`
	SessionKey string                       `json:"session_key"`
	Points     []DeviceExperienceChartPoint `json:"points"`
}

// DeviceExperienceChartPoint is one stretch of the run: its start, the
// slowest UI time of the device's steps in it (absent when none ran; the
// slowest, not the mean, so a slow run beside a fast one in the same
// stretch still shows), how many steps with a UI time it holds and the
// peak active VUsers (absent when the run has no interval summaries).
type DeviceExperienceChartPoint struct {
	At           time.Time `json:"at"`
	UIMaxMs      *float64  `json:"ui_max_ms,omitempty"`
	Steps        int64     `json:"steps,omitempty"`
	ActiveVUsers *int64    `json:"active_vusers,omitempty"`
}

// deviceResourceMetrics are the device metrics the resources table reads.
var deviceResourceMetrics = []struct{ name, label string }{
	{protocol.DeviceMetricCPUPct, "CPU"},
	{protocol.DeviceMetricMemPSSMB, "Memory"},
	{protocol.DeviceMetricBatteryPct, "Battery"},
	{protocol.DeviceMetricJankyFramesPct, "Janky frames"},
}

type deviceExperienceTimingKey struct {
	session deviceSessionKey
	step    string
}

type deviceExperienceTimingAcc struct {
	order               int
	count, failed, noUI int64
	// timedOut counts the failed runs classed as timeouts.
	timedOut int64
	// command holds the command times of the runs in ui.
	command *archiveQuantileAccumulator
	// unmeasured counts the successful launches that give no launch time
	// (deviceExperienceLaunchUnmeasured), and unmeasuredWhy says why the
	// latest did not.
	unmeasured    int64
	unmeasuredWhy string
	// readyBefore counts the successful runs whose screen was already
	// there before the command.
	readyBefore int64
	// inDoubt counts those whose screen came at an unknown time.
	inDoubt int64
	// idleWait counts the runs in ui whose time may include the driver's
	// idle wait.
	idleWait int64
	// launch is set once a run, failed or not, carried launch evidence.
	launch               bool
	ui                   *archiveQuantileAccumulator
	cold, warm           int64
	coldTimed, warmTimed int64
	met, missed          int64
	thresholdLo, thresHi float64
}

// deviceExperienceBucket holds the UI times of a session's steps in one
// bucket: how many, the slowest and when the slowest ran (the bucket joins
// the chart's stretch that time falls in, so a widened bucket across a
// stretch's start still draws its slowest run where it ran).
type deviceExperienceBucket struct {
	max   float64
	n     int64
	maxAt time.Time
}

// add merges a UI time (or another bucket's slowest) into the bucket.
func (b *deviceExperienceBucket) add(value float64, n int64, at time.Time) {
	if b.n == 0 || value > b.max || (value == b.max && at.Before(b.maxAt)) {
		b.max, b.maxAt = value, at
	}
	b.n += n
}

type deviceExperienceSessionAcc struct {
	// closedFromOutside counts the crashes that were the app being closed.
	closedFromOutside int64
	steps, failed     int64
	first, last       time.Time
	networks          []string
	crashWatch        bool
	// noHangWatch is set when an observer of the VUser could not detect a
	// frozen app: zero not-responding events are then not measured.
	noHangWatch bool
	// hangPending and hangProved are the rows' no_hang_pending and
	// no_hang_proved: pending alone means the zero was never proven.
	hangPending, hangProved bool
	// crashes and notResponding count the events of each of the VUser's
	// device sessions (recordings): the events its first row names, then
	// what its observer's running totals grew by. The totals belong to the
	// protocol instance, which outlives a renewal, and each parallel branch
	// has its own, so they are never compared across recordings.
	crashes, notResponding int64
	// labelCrashes splits crashes and notResponding by the device label of
	// the row that counted them (at most deviceExperienceMaxCrashLabels;
	// labelCrashesPartial notes any more).
	labelCrashes        map[string]deviceExperienceCrashCount
	labelCrashesPartial bool
	recordings          map[string]*deviceExperienceRecording
	// buckets hold the session's UI times per bucketWidth milliseconds while
	// the session has a chart; nil past deviceExperienceMaxCharts.
	buckets     map[int64]*deviceExperienceBucket
	bucketWidth int64
	// reached is set once a row shows the session reached a device; until
	// then its failures wait in pending (by step) and open no timing row.
	reached      bool
	pending      map[string]int64
	pendingOrder []string
	// pendingTimedOut are those of the pending failures that are timeouts.
	pendingTimedOut map[string]int64
}

// deviceExperienceRecording is one device session of a VUser (its
// recording, new at each renewal and per parallel branch): the devices its
// rows reported, when it ran, and its crash totals so far.
type deviceExperienceRecording struct {
	labels                       []string
	first, last                  time.Time
	seen                         bool
	maxCrashes, maxNotResponding int64
}

type deviceExperienceFirstSample struct {
	at    time.Time
	value float64
}

// archiveDeviceExperienceAccumulator reads the step rows of the run's
// device observers while the report reads the transactions.
type archiveDeviceExperienceAccumulator struct {
	appiumGroups   map[string]struct{}
	judges         map[string]*dsl.TransactionSLAJudge
	sessions       map[deviceSessionKey]*deviceExperienceSessionAcc
	charted        int
	timings        map[deviceExperienceTimingKey]*deviceExperienceTimingAcc
	timingsOmitted int64
	// unlisted reports a VUser the report's device sessions leave out (past
	// their bound): its rows take no timing row or chart, which belong to
	// the listed devices.
	unlisted func(deviceSessionKey) bool
	// unlistedLabels are the device labels unlisted VUsers used (their
	// steps' crashes are not counted, so no listed row may take a remainder
	// on them).
	unlistedLabels         map[string]struct{}
	unlistedLabelsOverflow bool
	// first holds each device label's first sample of the metrics whose
	// change the table states (memory, battery).
	first map[string]map[string]deviceExperienceFirstSample
	// idleSettled and idleCommands count the step runs whose time may
	// include the driver's idle wait: those timed until their screen, and
	// those that only time their command.
	idleSettled, idleCommands int64
}

func newArchiveDeviceExperienceAccumulator(groups []TestGroup, judges map[string]*dsl.TransactionSLAJudge) *archiveDeviceExperienceAccumulator {
	acc := &archiveDeviceExperienceAccumulator{
		appiumGroups: map[string]struct{}{},
		judges:       judges,
		sessions:     map[deviceSessionKey]*deviceExperienceSessionAcc{},
		timings:      map[deviceExperienceTimingKey]*deviceExperienceTimingAcc{},
		first:        map[string]map[string]deviceExperienceFirstSample{},
	}
	for _, group := range groups {
		if strings.EqualFold(strings.TrimSpace(group.Protocol), "appium") {
			acc.appiumGroups[group.Name] = struct{}{}
		}
	}
	return acc
}

// merge reads one row: a device step (the step's own row) feeds its
// device's counts, its timing row and its chart; the step's business row
// is what the response-time target judges.
func (a *archiveDeviceExperienceAccumulator) merge(tx *TransactionEvent) {
	if a == nil || tx == nil {
		return
	}
	_, appium := a.appiumGroups[tx.Group]
	_, hasStep := tx.ProtocolEvidence[deviceStepEvidenceKey]
	if !appium && !hasStep {
		return
	}
	key := deviceSessionKey{group: tx.Group, vuser: tx.VUserID}
	if a.unlisted != nil && a.unlisted(key) {
		// Its device's first samples still count: the resources table is
		// per device label, over every VUser. The devices it used are noted,
		// so no listed row takes the crashes its steps named.
		if !tx.BusinessTransaction && tx.Population != "transaction" {
			a.sampleFirst(tx)
			a.noteUnlistedLabel(tx)
		}
		return
	}
	if tx.BusinessTransaction || tx.Population == "transaction" {
		a.judge(key, tx)
		return
	}
	session := a.sessions[key]
	if session == nil {
		if len(a.sessions) >= maxDeviceSessionAttempts {
			return
		}
		session = &deviceExperienceSessionAcc{}
		a.sessions[key] = session
	}
	a.sampleFirst(tx)
	session.steps++
	if !tx.Success {
		session.failed++
	}
	if at := tx.Timestamp; !at.IsZero() {
		if session.first.IsZero() || at.Before(session.first) {
			session.first = at
		}
		if at.After(session.last) {
			session.last = at
		}
	}
	if profile := strings.TrimSpace(tx.NetworkProfile); profile != "" && !slices.Contains(session.networks, profile) && len(session.networks) < deviceExperienceMaxNetworks {
		session.networks = append(session.networks, profile)
	}
	row := deviceStepRowOf(tx)
	if device := deviceMetricsOf(tx); device != nil {
		recording := session.recording(row.Recording)
		if label := strings.TrimSpace(device.DeviceLabel); label != "" && !slices.Contains(recording.labels, label) && len(recording.labels) < deviceExperienceMaxLabels {
			recording.labels = append(recording.labels, label)
		}
		if at := tx.Timestamp; !at.IsZero() {
			if recording.first.IsZero() || at.Before(recording.first) {
				recording.first = at
			}
			if at.After(recording.last) {
				recording.last = at
			}
		}
		if device.CrashWatch {
			session.crashWatch = true
			session.noHangWatch = session.noHangWatch || device.NoHangWatch
			session.hangPending = session.hangPending || device.NoHangPending
			session.hangProved = session.hangProved || device.NoHangProved
			crashes, notResponding := int64(device.AppCrashes), int64(device.AppNotResponding)
			var added deviceExperienceCrashCount
			if !recording.seen {
				// The recording's first row: its totals may hold the
				// instance's earlier sessions, so only the events it names
				// are new.
				recording.seen = true
				added.crashes, added.notResponding = deviceExperienceRowCrashEvents(tx)
				recording.maxCrashes, recording.maxNotResponding = crashes, notResponding
			} else {
				added.crashes, added.notResponding = max(crashes-recording.maxCrashes, 0), max(notResponding-recording.maxNotResponding, 0)
				recording.maxCrashes = max(recording.maxCrashes, crashes)
				recording.maxNotResponding = max(recording.maxNotResponding, notResponding)
			}
			session.crashes += added.crashes
			if added.crashes > 0 && deviceExperienceClosedFromOutside(tx) {
				session.closedFromOutside++
			}
			session.notResponding += added.notResponding
			session.countCrashes(strings.TrimSpace(device.DeviceLabel), added)
		}
	}

	if !session.reached && !hasStep && row.Launch == nil && !tx.Success {
		// The session has not reached a device (its open failed so far):
		// the failure waits, and opens a timing row only once it does. A
		// launch that failed before its start command has no step timing,
		// but its evidence shows an open session.
		session.hold(tx.ActionName, deviceStepTimedOut(tx))
		return
	}
	if !session.reached {
		session.reached = true
		for _, step := range session.pendingOrder {
			if timing := a.timing(deviceExperienceTimingKey{session: key, step: step}, true, session.pending[step]); timing != nil {
				timing.count += session.pending[step]
				timing.failed += session.pending[step]
				timing.timedOut += session.pendingTimedOut[step]
			}
		}
		session.pending, session.pendingOrder, session.pendingTimedOut = nil, nil, nil
	}

	// A launch step's time is its launch time, decided from the launch
	// evidence first: the step also settles on its ready element, so its
	// ui_ms is set even when the protocol counted no launch time, and then
	// the step gives none, as the device metrics count none.
	value := row.UIMs
	unmeasured := ""
	if row.Launch != nil {
		unmeasured = deviceExperienceLaunchUnmeasured(tx)
		switch {
		case unmeasured != "":
			value = nil
		case row.Launch.LaunchMs != nil:
			value = row.Launch.LaunchMs
		}
	}
	if row.IdleWaitIncluded && !row.ReadyBeforeTap {
		switch {
		case row.Settle == "none":
			a.idleCommands++
		case row.Settle != "" || row.Transition != "":
			// A step that failed waiting for its screen names no settle
			// mode, but it is tagged a transition.
			a.idleSettled++
		}
	}
	timing := a.timing(deviceExperienceTimingKey{session: key, step: tx.ActionName}, true, 1)
	if timing == nil {
		return
	}
	timing.count++
	timing.launch = timing.launch || row.Launch != nil
	if !tx.Success {
		timing.failed++
		if deviceStepTimedOut(tx) {
			timing.timedOut++
		}
		return
	}
	timed := value != nil && *value >= 0
	if row.Launch != nil {
		switch strings.ToLower(cmp.Or(row.Launch.CountedAs, row.Launch.Mode)) {
		case "cold":
			timing.cold++
			if timed {
				timing.coldTimed++
			}
		case "warm":
			timing.warm++
			if timed {
				timing.warmTimed++
			}
		}
	}
	if !timed {
		timing.noUI++
		if unmeasured != "" {
			timing.unmeasured++
			timing.unmeasuredWhy = unmeasured
		}
		if row.ReadyBeforeTap {
			timing.readyBefore++
		} else if row.Settle != "" && row.Settle != "none" && protocol.DeviceStepMark(tx.ProtocolEvidence, protocol.DeviceStepReadyCheckUnavailableKey) {
			timing.inDoubt++
		}
		return
	}
	timing.ui.Add(*value)
	if row.CommandMs != nil && *row.CommandMs >= 0 {
		if timing.command == nil {
			timing.command = &archiveQuantileAccumulator{exactLimit: deviceExperienceTimingExactLimit}
		}
		timing.command.Add(*row.CommandMs)
	}
	if row.IdleWaitIncluded {
		timing.idleWait++
	}
	a.chart(session, tx.Timestamp, *value)
}

// recording is the VUser's device session a row belongs to, by its
// recording name (rows of an older archive have none and share one);
// past deviceExperienceMaxRecordings the rest share one.
func (s *deviceExperienceSessionAcc) recording(name string) *deviceExperienceRecording {
	if s.recordings == nil {
		s.recordings = map[string]*deviceExperienceRecording{}
	}
	if recording := s.recordings[name]; recording != nil {
		return recording
	}
	if len(s.recordings) >= deviceExperienceMaxRecordings {
		name = "\x00more"
		if recording := s.recordings[name]; recording != nil {
			return recording
		}
	}
	recording := &deviceExperienceRecording{}
	s.recordings[name] = recording
	return recording
}

// countCrashes adds a row's crashes and not-responding events under its
// device label.
func (s *deviceExperienceSessionAcc) countCrashes(label string, added deviceExperienceCrashCount) {
	if added.crashes == 0 && added.notResponding == 0 {
		return
	}
	if s.labelCrashes == nil {
		s.labelCrashes = map[string]deviceExperienceCrashCount{}
	}
	count, seen := s.labelCrashes[label]
	if !seen && len(s.labelCrashes) >= deviceExperienceMaxCrashLabels {
		s.labelCrashesPartial = true
		return
	}
	count.crashes += added.crashes
	count.notResponding += added.notResponding
	s.labelCrashes[label] = count
}

// hold keeps a failure of a session that has not reached a device, by
// step (at most deviceExperienceMaxPendingSteps steps).
func (s *deviceExperienceSessionAcc) hold(step string, timedOut bool) {
	if s.pending == nil {
		s.pending = map[string]int64{}
	}
	if _, seen := s.pending[step]; !seen {
		if len(s.pendingOrder) >= deviceExperienceMaxPendingSteps {
			return
		}
		s.pendingOrder = append(s.pendingOrder, step)
	}
	s.pending[step]++
	if timedOut {
		if s.pendingTimedOut == nil {
			s.pendingTimedOut = map[string]int64{}
		}
		s.pendingTimedOut[step]++
	}
}

// deviceStepTimedOut reports a failed step classed as a timeout, as the run's
// error breakdown classes it: a lost session or a crashed app is not one,
// whatever its text says.
func deviceStepTimedOut(tx *TransactionEvent) bool {
	return !tx.Success && engine.ClassifyError(tx.StatusCode, tx.ErrorMessage, false) == engine.ErrorClassTimeout
}

// deviceExperienceRowCrashEvents counts the crash and not-responding events
// a step row names (its own and a background app's), by the kind of the
// first event each names.
func deviceExperienceRowCrashEvents(tx *TransactionEvent) (crashes, notResponding int64) {
	for _, key := range []string{deviceCrashEvidenceKey, deviceBackgroundCrashEvidenceKey} {
		excerpt, ok := tx.ProtocolEvidence[key].(map[string]any)
		if !ok {
			continue
		}
		events := int64(1)
		if n := deviceEvidenceNumber(excerpt, "events"); n != nil && *n >= 1 && *n <= 1e6 {
			events = int64(*n)
		}
		if kind, _ := excerpt["kind"].(string); kind == "app_not_responding" {
			notResponding += events
		} else {
			crashes += events
		}
	}
	return crashes, notResponding
}

// deviceExperienceClosedFromOutside reports a step row whose crash is the app
// having been closed from outside.
func deviceExperienceClosedFromOutside(tx *TransactionEvent) bool {
	excerpt, _ := tx.ProtocolEvidence[deviceCrashEvidenceKey].(map[string]any)
	closed, _ := excerpt["closed_from_outside"].(bool)
	return closed
}

// deviceExperienceLaunchUnmeasured is why the protocol did not count a
// launch's time ("" when it did): am waited out its own limit (os_status),
// so the step's time is am's wait and not the app's launch, or an iOS app
// may have been in front before a warm launch (not_counted).
func deviceExperienceLaunchUnmeasured(tx *TransactionEvent) string {
	launch, _ := tx.ProtocolEvidence[deviceLaunchEvidenceKey].(map[string]any)
	if status, _ := launch["os_status"].(string); strings.TrimSpace(status) != "" {
		return "am waited out its own limit"
	}
	if why, _ := launch["not_counted"].(string); strings.TrimSpace(why) != "" {
		return "the app's state could not be read before a warm launch"
	}
	return ""
}

// timing is the device × step row, created when create is set and the
// bound allows (the runs of a row past it are counted in timingsOmitted).
func (a *archiveDeviceExperienceAccumulator) timing(key deviceExperienceTimingKey, create bool, runs int64) *deviceExperienceTimingAcc {
	if timing := a.timings[key]; timing != nil {
		return timing
	}
	if !create {
		return nil
	}
	if len(a.timings) >= deviceExperienceMaxTimings {
		a.timingsOmitted += runs
		return nil
	}
	timing := &deviceExperienceTimingAcc{order: len(a.timings), ui: &archiveQuantileAccumulator{exactLimit: deviceExperienceTimingExactLimit}, thresholdLo: math.Inf(1), thresHi: math.Inf(-1)}
	a.timings[key] = timing
	return timing
}

// judge counts a step's business row against its group's response-time
// target, on the timing row its step row opened.
func (a *archiveDeviceExperienceAccumulator) judge(key deviceSessionKey, tx *TransactionEvent) {
	judge := a.judges[tx.Group]
	if judge == nil {
		return
	}
	timing := a.timing(deviceExperienceTimingKey{session: key, step: tx.ActionName}, false, 0)
	if timing == nil {
		return
	}
	decision := judge.JudgeSample(tx.BusinessTransaction, tx.ActionName, tx.Success, tx.DurationMs, tx.PropertyDimensions)
	switch decision.Judgement {
	case dsl.TransactionSLAMet:
		timing.met++
	case dsl.TransactionSLAMissed:
		timing.missed++
	default:
		return
	}
	timing.thresholdLo = math.Min(timing.thresholdLo, decision.ThresholdMs)
	timing.thresHi = math.Max(timing.thresHi, decision.ThresholdMs)
}

// chart adds a UI time to the session's buckets, widening them past the
// bound.
func (a *archiveDeviceExperienceAccumulator) chart(session *deviceExperienceSessionAcc, at time.Time, value float64) {
	if at.IsZero() {
		return
	}
	if session.buckets == nil {
		if a.charted >= deviceExperienceMaxCharts {
			return
		}
		a.charted++
		session.buckets, session.bucketWidth = map[int64]*deviceExperienceBucket{}, 1
	}
	// Millisecond buckets: a whole-second bucket would put two steps on
	// either side of a stretch's start (the interval summaries' times are
	// not on whole seconds) into one stretch, the faster one unseen.
	slot := at.UnixMilli() / session.bucketWidth
	bucket := session.buckets[slot]
	if bucket == nil {
		for len(session.buckets) >= deviceExperienceMaxBuckets {
			widened := make(map[int64]*deviceExperienceBucket, len(session.buckets)/2+1)
			for key, old := range session.buckets {
				merged := widened[key/2]
				if merged == nil {
					merged = &deviceExperienceBucket{}
					widened[key/2] = merged
				}
				merged.add(old.max, old.n, old.maxAt)
			}
			session.buckets, session.bucketWidth = widened, session.bucketWidth*2
			slot = at.UnixMilli() / session.bucketWidth
		}
		if bucket = session.buckets[slot]; bucket == nil {
			bucket = &deviceExperienceBucket{}
			session.buckets[slot] = bucket
		}
	}
	bucket.add(value, 1, at)
}

// noteUnlistedLabel keeps a device label an unlisted VUser used (at most
// deviceExperienceMaxFirstSampleLabels; past it every label counts as
// possibly used by one).
func (a *archiveDeviceExperienceAccumulator) noteUnlistedLabel(tx *TransactionEvent) {
	device := deviceMetricsOf(tx)
	if device == nil {
		return
	}
	label := strings.TrimSpace(device.DeviceLabel)
	if _, seen := a.unlistedLabels[label]; seen || label == "" {
		return
	}
	if len(a.unlistedLabels) >= deviceExperienceMaxFirstSampleLabels {
		a.unlistedLabelsOverflow = true
		return
	}
	if a.unlistedLabels == nil {
		a.unlistedLabels = map[string]struct{}{}
	}
	a.unlistedLabels[label] = struct{}{}
}

// usedByUnlisted reports a device label an unlisted VUser may have used.
func (a *archiveDeviceExperienceAccumulator) usedByUnlisted(label string) bool {
	_, seen := a.unlistedLabels[label]
	return seen || a.unlistedLabelsOverflow
}

// sampleFirst keeps each device label's earliest memory and battery sample.
func (a *archiveDeviceExperienceAccumulator) sampleFirst(tx *TransactionEvent) {
	device := deviceMetricsOf(tx)
	if device == nil || len(device.Samples) == 0 {
		return
	}
	label := strings.TrimSpace(device.DeviceLabel)
	if label == "" {
		label = protocol.DeviceSummaryUnknownLabel
	}
	firsts := a.first[label]
	if firsts == nil {
		if len(a.first) >= deviceExperienceMaxFirstSampleLabels {
			return
		}
		firsts = map[string]deviceExperienceFirstSample{}
		a.first[label] = firsts
	}
	for _, sample := range device.Samples {
		if sample.At.IsZero() {
			continue
		}
		for _, name := range []string{protocol.DeviceMetricMemPSSMB, protocol.DeviceMetricBatteryPct} {
			value, ok := sample.Values[name]
			if !ok || math.IsNaN(value) || math.IsInf(value, 0) {
				continue
			}
			if current, seen := firsts[name]; !seen || sample.At.Before(current.at) {
				firsts[name] = deviceExperienceFirstSample{at: sample.At, value: value}
			}
		}
	}
}

func deviceMetricsOf(tx *TransactionEvent) *protocol.DeviceMetrics {
	if tx == nil || tx.ClientMetrics == nil {
		return nil
	}
	return tx.ClientMetrics.Device
}

// deviceExperienceInputs are what the finalize step joins the step rows
// with: the report's sessions and metrics, and the evidence index.
type deviceExperienceInputs struct {
	sessions         []DeviceSession
	sessionsOmitted  int
	unopened         []DeviceSessionUnopened
	unopenedOmitted  int
	metrics          *protocol.DeviceSummary
	timeline         []RunArchiveSummaryPoint
	evidence         []protocol.DeviceEvidenceSession
	evidenceNote     string
	crashWatchReason func(group string, vuser int) string
}

// result joins the step rows with the report's device sessions and
// metrics. A report with no device session (opened or not) has none.
func (a *archiveDeviceExperienceAccumulator) result(in deviceExperienceInputs) *RunArchiveDeviceExperience {
	if len(in.sessions) == 0 && len(in.unopened) == 0 {
		return nil
	}
	out := &RunArchiveDeviceExperience{DevicesOmitted: in.sessionsOmitted + in.unopenedOmitted}
	evidence := deviceExperienceEvidenceBySession(in.evidence)
	type entry struct {
		key     deviceSessionKey
		session *DeviceSession
		failure *DeviceSessionUnopened
	}
	entries := make([]entry, 0, len(in.sessions)+len(in.unopened))
	for i := range in.sessions {
		entries = append(entries, entry{key: deviceSessionKey{group: in.sessions[i].Group, vuser: in.sessions[i].VUserID}, session: &in.sessions[i]})
	}
	for i := range in.unopened {
		entries = append(entries, entry{key: deviceSessionKey{group: in.unopened[i].Group, vuser: in.unopened[i].VUserID}, failure: &in.unopened[i]})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].key.group != entries[j].key.group {
			return entries[i].key.group < entries[j].key.group
		}
		return entries[i].key.vuser < entries[j].key.vuser
	})
	// A row is named by its device; rows sharing a device (or with none)
	// add their group and VUser. A device of a list that never opened is
	// named by its place in the list.
	base := make([]string, len(entries))
	uses := map[string]int{}
	for i, e := range entries {
		if e.session != nil {
			base[i] = strings.TrimSpace(cmp.Or(e.session.DeviceLabel, e.session.Model))
		}
		if base[i] != "" {
			uses[base[i]]++
		}
	}
	names := map[deviceSessionKey]string{}
	for i, e := range entries {
		name := base[i]
		switch {
		case e.failure != nil:
			name = e.failure.name()
		case name == "":
			name = fmt.Sprintf("%s, VUser %d", e.key.group, e.key.vuser)
		case uses[name] > 1:
			name = fmt.Sprintf("%s (%s, VUser %d)", name, e.key.group, e.key.vuser)
		}
		if e.session != nil {
			name = deviceTitle(name, e.session.Model)
		}
		names[e.key] = name
	}

	for _, e := range entries {
		acc := a.sessions[e.key]
		device := DeviceExperienceDevice{Name: names[e.key], SessionKey: DeviceSessionKey(e.key.group, e.key.vuser), Group: e.key.group, VUserID: e.key.vuser, AppBuildUnavailable: deviceAppBuildUnavailable}
		if e.failure != nil {
			// A session that never opened: its failure and its counts, in
			// no other table.
			device.FailureReason = deviceExperienceFailureReason(e.failure.FailureReason)
			if strings.TrimSpace(e.failure.FailureReason) != "" {
				device.FailureReasonPlain = plainDeviceSessionReason(e.failure.FailureReason)
			}
			device.Steps, device.FailedSteps = e.failure.Steps, e.failure.FailedSteps
			if acc != nil {
				device.FirstStepAt, device.LastStepAt = acc.first, acc.last
			}
			device.NetworkUnavailable = "the session never started"
			device.CrashesUnavailable = "the session never started"
			device.Evidence.Unavailable = "the session never started"
			out.Devices = append(out.Devices, device)
			continue
		}
		s := e.session
		device.Started = true
		device.Provider, device.DashboardURL, device.DeviceLabel, device.Model, device.AppPackage = s.Provider, deviceExperienceDashboardURL(s.DashboardURL), s.DeviceLabel, s.Model, s.AppPackage
		if s.Manufacturer != "" && s.Model != "" && !strings.HasPrefix(strings.ToLower(s.Model), strings.ToLower(s.Manufacturer)) {
			device.Model = s.Manufacturer + " " + s.Model
		}
		device.OS = strings.TrimSpace(strings.Join([]string{s.Platform, s.PlatformVersion}, " "))
		device.DeviceTag, device.DeviceKind, device.WindowSize, device.Orientation = s.DeviceTag, s.DeviceKind, s.WindowSize, s.Orientation
		device.ThermalStart, device.ThermalEnd = s.ThermalStart, s.ThermalEnd
		device.freezeUnavailable = s.FreezeCheckUnavailable
		device.AppID, device.AppVersion, device.AppBuild, device.AppSource = s.AppID, s.AppVersion, s.AppBuild, s.AppSource
		if s.AppVersion != "" || s.AppBuild != "" {
			device.AppBuildUnavailable = ""
		} else if s.AppSource != "" {
			device.AppBuildUnavailable = deviceAppBuildUnknown
		}
		if acc != nil {
			device.Steps, device.FailedSteps = acc.steps, acc.failed
			device.FirstStepAt, device.LastStepAt = acc.first, acc.last
			device.Networks = slices.Clone(acc.networks)
			device.OtherLabels, device.ParallelLabels = acc.otherLabels(s.DeviceLabel)
		}
		switch {
		case len(device.Networks) > 0:
		case acc == nil || acc.steps == 0:
			device.NetworkUnavailable = "no step ran"
		default:
			device.NetworkUnavailable = "no network shaping was recorded for the device's steps"
		}
		switch {
		case acc == nil || acc.steps == 0:
			// Listed by the record its observer flushed at its end: the
			// session opened, but the VUser ended before its first step.
			device.CrashesUnavailable = "no step ran"
		case acc.crashWatch:
			crashes, notResponding := acc.crashes, acc.notResponding
			device.Crashes, device.NotResponding = &crashes, &notResponding
			device.CrashesClosedFromOutside = acc.closedFromOutside
			device.noHangWatch = acc.noHangWatch || acc.hangPending && !acc.hangProved
			device.labelCrashes, device.labelCrashesPartial = maps.Clone(acc.labelCrashes), acc.labelCrashesPartial
		default:
			reason := ""
			if in.crashWatchReason != nil {
				reason = strings.TrimSpace(in.crashWatchReason(e.key.group, e.key.vuser))
			}
			device.CrashesUnavailable = "crash detection was off"
			if reason != "" {
				device.CrashesUnavailable += " (" + reason + ")"
			}
		}
		device.Evidence = deviceExperienceEvidenceFor(evidence[e.key], in.evidenceNote)
		device.PixelsNote = deviceExperiencePixelsNote(e.session, evidence[e.key])
		device.VideoRecording = deviceExperienceVideoRecording(e.session, device.Evidence, evidence[e.key])
		out.Devices = append(out.Devices, device)
	}

	out.DeviceNotes = deviceConditionNotes(out.Devices)
	out.UnattributedCrashes = reconcileDeviceExperienceCrashes(out.Devices, in.metrics, a.usedByUnlisted)
	for i := range out.Devices {
		if device := &out.Devices[i]; device.NotResponding != nil && *device.NotResponding == 0 && (device.noHangWatch || deviceExperienceHangUnmeasured(*device, in.metrics)) {
			device.NotResponding, device.NotRespondingUnavailable = nil, deviceNotRespondingText(device.freezeUnavailable)
		}
	}
	out.Timings, out.TimingsOmittedRuns = a.timingRows(names, in.unopened), a.timingsOmitted
	out.TimingNotes = a.timingNotes()
	out.IdleWaitSteps = a.idleSettled
	out.Resources, out.ResourcesUnavailable = a.resourceRows(in.metrics, in.sessions)
	out.Charts, out.ChartsOmitted = a.chartRows(entries2Keys(out.Devices), names, in.timeline)
	return out
}

// otherLabels are the devices a VUser's sessions reported besides its
// latest session's: those of a session that ran beside another (a parallel
// branch's) and those of one that ran alone (a renewal's).
func (s *deviceExperienceSessionAcc) otherLabels(latest string) (renewed, parallel []string) {
	recordings := make([]*deviceExperienceRecording, 0, len(s.recordings))
	for _, recording := range s.recordings {
		recordings = append(recordings, recording)
	}
	overlaps := func(a, b *deviceExperienceRecording) bool {
		if a.first.IsZero() || b.first.IsZero() {
			return false
		}
		return !a.first.After(b.last) && !b.first.After(a.last)
	}
	for i, recording := range recordings {
		beside := false
		for j, other := range recordings {
			if i != j && overlaps(recording, other) {
				beside = true
				break
			}
		}
		for _, label := range recording.labels {
			switch {
			case label == latest:
			case beside:
				if !slices.Contains(parallel, label) {
					parallel = append(parallel, label)
				}
			default:
				if !slices.Contains(renewed, label) {
					renewed = append(renewed, label)
				}
			}
		}
	}
	renewed = slices.DeleteFunc(renewed, func(label string) bool { return slices.Contains(parallel, label) })
	slices.Sort(renewed)
	slices.Sort(parallel)
	return renewed, parallel
}

// deviceExperienceHangUnmeasured reports that the device metrics say of one
// of the row's devices that a frozen app could not be detected. A session can
// find that only as it ends, after its last step.
func deviceExperienceHangUnmeasured(device DeviceExperienceDevice, metrics *protocol.DeviceSummary) bool {
	return metrics != nil && slices.ContainsFunc(deviceExperienceLabels(device), func(label string) bool {
		summary := metrics.Devices[label]
		return summary.HangUnproven()
	})
}

// deviceNotRespondingText is why not-responding events were not measured, with
// the session's own reason when it gave one.
func deviceNotRespondingText(reason string) string {
	if reason == "" {
		return protocol.DeviceNotRespondingNotMeasured
	}
	return protocol.DeviceNotRespondingNotMeasured + " (" + reason + ")"
}

// deviceExperienceLabels are the device labels of a row, each once.
func deviceExperienceLabels(device DeviceExperienceDevice) []string {
	var labels []string
	for _, label := range append(append([]string{device.DeviceLabel}, device.OtherLabels...), device.ParallelLabels...) {
		if label != "" && !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	return labels
}

// reconcileDeviceExperienceCrashes adds to each device the crashes and
// not-responding events the device metrics count on its devices beyond
// what the steps named (found after the last step, or between sessions):
// a row whose devices no other row used takes them. Every label of a row
// that shares one of its devices with another row has its own remainder
// (the metrics' count on it less what the rows' steps counted on it): the
// row takes it when no other row used that label, else it is returned for
// a note.
func reconcileDeviceExperienceCrashes(devices []DeviceExperienceDevice, metrics *protocol.DeviceSummary, usedByUnlisted func(label string) bool) []DeviceExperienceCrashRemainder {
	if metrics == nil {
		return nil
	}
	if usedByUnlisted == nil {
		usedByUnlisted = func(string) bool { return false }
	}
	users := map[string][]int{}
	for i, device := range devices {
		if !device.Started || device.Crashes == nil {
			continue
		}
		for _, label := range deviceExperienceLabels(device) {
			users[label] = append(users[label], i)
		}
	}
	countable := func(label string) (*protocol.DeviceLabelSummary, bool) {
		summary := metrics.Devices[label]
		return summary, summary != nil && label != protocol.DeviceSummaryOtherLabel && label != protocol.DeviceSummaryUnknownLabel
	}
	// shared are the labels of the rows that do not own all their devices:
	// each is reconciled on its own, in a note.
	shared := map[string]struct{}{}
	for i := range devices {
		device := &devices[i]
		if !device.Started || device.Crashes == nil {
			continue
		}
		var crashes, notResponding int64
		exclusive := true
		for _, label := range deviceExperienceLabels(*device) {
			if len(users[label]) != 1 || usedByUnlisted(label) {
				exclusive = false
				break
			}
			if summary, ok := countable(label); ok {
				crashes += summary.AppCrashes
				notResponding += summary.AppNotResponding
			}
		}
		if !exclusive {
			for _, label := range deviceExperienceLabels(*device) {
				shared[label] = struct{}{}
			}
			continue
		}
		moreCrashes, moreNotResponding := max(crashes-*device.Crashes, 0), max(notResponding-*device.NotResponding, 0)
		*device.Crashes += moreCrashes
		*device.NotResponding += moreNotResponding
		device.CrashesFromMetrics, device.NotRespondingFromMetrics = moreCrashes, moreNotResponding
	}
	labels := slices.Sorted(maps.Keys(shared))
	var remainders []DeviceExperienceCrashRemainder
	var taken []struct {
		index int
		more  DeviceExperienceCrashRemainder
	}
	for _, label := range labels {
		summary, ok := countable(label)
		if !ok {
			continue
		}
		// What the rows' steps counted on this label: by label as the
		// rows counted them (a row with one label and no split, as an
		// older caller builds it, counted all of its events there).
		var named deviceExperienceCrashCount
		known := true
		for _, i := range users[label] {
			device := devices[i]
			switch {
			case device.labelCrashesPartial:
				known = false
			case device.labelCrashes != nil:
				named.crashes += device.labelCrashes[label].crashes
				named.notResponding += device.labelCrashes[label].notResponding
			case len(deviceExperienceLabels(device)) == 1:
				named.crashes += *device.Crashes
				named.notResponding += *device.NotResponding
			}
		}
		more := DeviceExperienceCrashRemainder{DeviceLabel: label, Crashes: max(summary.AppCrashes-named.crashes, 0), NotResponding: max(summary.AppNotResponding-named.notResponding, 0)}
		if !known || more.Crashes+more.NotResponding == 0 {
			continue
		}
		if usedByUnlisted(label) {
			// VUsers past the listing bound used it too: their steps'
			// crashes are in the remainder, so it is only noted.
			more.WithUnlisted = true
		} else if users := users[label]; len(users) == 1 {
			// Only this row used the label (its other device is the shared
			// one): the row takes the label's remainder.
			taken = append(taken, struct {
				index int
				more  DeviceExperienceCrashRemainder
			}{users[0], more})
			continue
		}
		remainders = append(remainders, more)
	}
	// Added after every label is read: a row's own count is what its
	// steps named.
	for _, take := range taken {
		device := &devices[take.index]
		*device.Crashes += take.more.Crashes
		*device.NotResponding += take.more.NotResponding
		device.CrashesFromMetrics += take.more.Crashes
		device.NotRespondingFromMetrics += take.more.NotResponding
	}
	return remainders
}

// deviceNoErrorRecorded stands for the reason of a never-started device whose
// rows hold no error.
const deviceNoErrorRecorded = "the session did not open; no error was recorded"

// deviceExperienceFailureReasonBytes bounds a never-started device's full
// error to what a report builder table cell (maxComposeCellBytes) holds after
// "Never started: ". The reports themselves print plainDeviceFailureReason.
const deviceExperienceFailureReasonBytes = maxComposeCellBytes - len("Never started: ")

// deviceExperienceFailureReason is a never-started device's first error on
// one line (its line breaks and runs of spaces as one space, control and
// bidirectional characters dropped), cut to
// deviceExperienceFailureReasonBytes.
func deviceExperienceFailureReason(reason string) string {
	// Line breaks read as spaces; the characters a report builder cell
	// refuses (composeCheckText), which the card drops, are dropped here
	// too, so every format and the card print the same text.
	reason = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t' || r == 0x2028 || r == 0x2029:
			return ' '
		case unicode.IsControl(r) || composeBidiControl(r) || r == 0xFEFF:
			return -1
		}
		return r
	}, reason)
	reason = strings.Join(strings.Fields(reason), " ")
	if reason == "" {
		return deviceNoErrorRecorded
	}
	return truncateUTF8Preview(reason, deviceExperienceFailureReasonBytes)
}

func entries2Keys(devices []DeviceExperienceDevice) []deviceSessionKey {
	keys := make([]deviceSessionKey, 0, len(devices))
	for _, device := range devices {
		if device.Started {
			keys = append(keys, deviceSessionKey{group: device.Group, vuser: device.VUserID})
		}
	}
	return keys
}

// deviceExperienceDashboardURL keeps a provider dashboard link only when it
// is a web address.
func deviceExperienceDashboardURL(raw string) string {
	raw = strings.TrimSpace(raw)
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return raw
	}
	return ""
}

func (a *archiveDeviceExperienceAccumulator) timingRows(names map[deviceSessionKey]string, unopened []DeviceSessionUnopened) []DeviceExperienceTiming {
	// A target is stated in whole milliseconds, as the section prints it.
	targetText := func(ms float64) string { return strings.TrimSuffix(formatReportMs(ms), " ms") }
	never := map[deviceSessionKey]struct{}{}
	for _, u := range unopened {
		never[deviceSessionKey{group: u.Group, vuser: u.VUserID}] = struct{}{}
	}
	keys := make([]deviceExperienceTimingKey, 0, len(a.timings))
	for key := range a.timings {
		if _, skip := never[key.session]; skip {
			continue
		}
		if _, listed := names[key.session]; !listed {
			continue
		}
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].session != keys[j].session {
			if keys[i].session.group != keys[j].session.group {
				return keys[i].session.group < keys[j].session.group
			}
			return keys[i].session.vuser < keys[j].session.vuser
		}
		return a.timings[keys[i]].order < a.timings[keys[j]].order
	})
	rows := make([]DeviceExperienceTiming, 0, len(keys))
	for _, key := range keys {
		acc := a.timings[key]
		row := DeviceExperienceTiming{Device: names[key.session], SessionKey: DeviceSessionKey(key.session.group, key.session.vuser), Step: key.step, Count: acc.count, Failed: acc.failed, TimedOut: acc.timedOut, NoUITime: acc.noUI, ReadyBeforeTap: acc.readyBefore, IdleWaitIncluded: acc.idleWait, LaunchCold: acc.cold, LaunchWarm: acc.warm, LaunchColdTimed: acc.coldTimed, LaunchWarmTimed: acc.warmTimed, Launch: acc.launch}
		if acc.ui.Count() > 0 {
			p50, p90, p95 := acc.ui.Quantile(0.50), acc.ui.Quantile(0.90), acc.ui.Quantile(0.95)
			row.UIP50Ms, row.UIP90Ms, row.UIP95Ms = &p50, &p90, &p95
			row.PercentileQuality = acc.ui.PercentileQuality()
		} else {
			switch {
			case acc.count == acc.failed:
				row.UIUnavailable = "no run of the step succeeded"
			case acc.readyBefore == acc.noUI:
				row.UIUnavailable = deviceExperienceReadyBefore
			case acc.readyBefore+acc.inDoubt == acc.noUI:
				row.UIUnavailable = dsl.TransactionSLANotTimedReason
			case acc.unmeasured == acc.noUI:
				row.UIUnavailable = "no launch time was measured (" + acc.unmeasuredWhy + ")"
			default:
				row.UIUnavailable = deviceExperienceCommandOnly
			}
		}
		if acc.command != nil {
			p50, p90 := acc.command.Quantile(0.50), acc.command.Quantile(0.90)
			row.CommandP50Ms, row.CommandP90Ms = &p50, &p90
		}
		judged := acc.met + acc.missed
		judge := a.judges[key.session.group]
		switch {
		case judged > 0:
			share := float64(acc.met) / float64(judged) * 100
			row.WithinTargetPct, row.Judged = &share, judged
			if acc.thresholdLo == acc.thresHi {
				target := acc.thresholdLo
				row.TargetMs = &target
			} else {
				row.TargetUnavailable = fmt.Sprintf("the target varied (%s–%s ms)", targetText(acc.thresholdLo), targetText(acc.thresHi))
			}
		case judge == nil || !judge.HasTargetFor(key.step):
			row.TargetUnavailable = "no response-time target applies"
		case acc.readyBefore > 0 && acc.readyBefore == acc.count-acc.failed:
			row.TargetUnavailable = deviceExperienceReadyBeforeTarget
		case acc.inDoubt > 0 && acc.readyBefore+acc.inDoubt == acc.count-acc.failed:
			row.TargetUnavailable = deviceExperienceNotTimedTarget
		case judge.TargetForIsTransitionsOnly(key.step):
			row.TargetUnavailable = "no run was judged (the target judges successful single screen transitions)"
		default:
			row.TargetUnavailable = "no run was judged (no transaction row named after the step was judged)"
		}
		rows = append(rows, row)
	}
	return rows
}

// timingNotes explain the step runs that were not timed and the times that
// may include the driver's idle wait.
func (a *archiveDeviceExperienceAccumulator) timingNotes() []string {
	var notes []string
	var readyBefore, inDoubt int64
	for _, timing := range a.timings {
		readyBefore += timing.readyBefore
		inDoubt += timing.inDoubt
	}
	if readyBefore > 0 {
		notes = append(notes, fmt.Sprintf("%s not timed: the screen was already there before the command. Such a run has no UI time and is judged against no target. If a step often shows this, name an element in Next screen's element (params.ready) that only the next screen has.", reportCountNoun(readyBefore, "step run was", "step runs were")))
	}
	if inDoubt > 0 {
		notes = append(notes, fmt.Sprintf("%s not timed: when the next screen came is not known (the screen before the command could not be read, or the freeze check may have hidden it for a moment). Such a run has no UI time and is judged against no target.", reportCountNoun(inDoubt, "step run was", "step runs were")))
	}
	notes = append(notes, a.idleWaitWarnings()...)
	if a.idleCommands > 0 {
		notes = append(notes, fmt.Sprintf("The command times of %s that did not settle on a screen may include the driver's wait for the app to be still (warning %s). To time such a step to its next screen, name an element of that screen in Next screen's element (params.ready).", reportCountNoun(a.idleCommands, "step run", "step runs"), protocol.WarningIdleWaitIncluded))
	}
	return notes
}

// idleWaitWarnings is the run's appium_idle_wait_included warning: step runs
// meant to be timed to their next screen ran with the driver's idle wait on.
func (a *archiveDeviceExperienceAccumulator) idleWaitWarnings() []string {
	if a == nil || a.idleSettled == 0 {
		return nil
	}
	return []string{fmt.Sprintf("%s ran with the driver's wait for the app to be still, because APEX could not switch it off (warning %s). Their times may be too long by many seconds when something on the screen moves. Do not compare them with runs that lack this warning. Check that the Appium server accepts the settings waitForIdleTimeout and animationCoolOffTimeout, then run again.", reportCountNoun(a.idleSettled, "device step run", "device step runs"), protocol.WarningIdleWaitIncluded)}
}

func (a *archiveDeviceExperienceAccumulator) resourceRows(metrics *protocol.DeviceSummary, sessions []DeviceSession) ([]DeviceExperienceResource, string) {
	if metrics == nil || len(metrics.Devices) == 0 {
		for _, session := range sessions {
			if session.MetricSources != nil {
				return nil, "no device sample was archived"
			}
		}
		return nil, "device metrics were off"
	}
	labels := make([]string, 0, len(metrics.Devices))
	for label := range metrics.Devices {
		labels = append(labels, label)
	}
	// Named devices first, then the unknown and the merged rest.
	rank := func(label string) int {
		switch label {
		case protocol.DeviceSummaryUnknownLabel:
			return 1
		case protocol.DeviceSummaryOtherLabel:
			return 2
		}
		return 0
	}
	sort.Slice(labels, func(i, j int) bool {
		if rank(labels[i]) != rank(labels[j]) {
			return rank(labels[i]) < rank(labels[j])
		}
		return labels[i] < labels[j]
	})
	rows := make([]DeviceExperienceResource, 0, len(labels))
	for _, label := range labels {
		summary := metrics.Devices[label]
		if summary == nil {
			continue
		}
		row := DeviceExperienceResource{Device: deviceExperienceLabelName(label), DeviceLabel: label, AppPackage: summary.AppPackage, Samples: summary.SampleCount}
		sources := deviceExperienceSessionSources(label, sessions)
		metric := func(name string) (*protocol.DeviceMetricSummary, string) {
			if m := summary.Metrics[name]; m != nil && m.Count > 0 {
				return m, ""
			}
			if source, ok := sources[name]; ok && strings.TrimSpace(source.Unavailable) != "" {
				return nil, strings.TrimSpace(source.Unavailable)
			}
			if summary.SampleCount == 0 && deviceExperienceMetricsOff(label, sessions) {
				return nil, "device metrics were off"
			}
			return nil, "no sample of it was recorded"
		}
		value := func(v float64) DeviceExperienceValue { return DeviceExperienceValue{Value: &v} }
		missing := func(reason string) DeviceExperienceValue { return DeviceExperienceValue{Unavailable: reason} }
		if m, reason := metric(protocol.DeviceMetricCPUPct); m != nil {
			row.CPUAvg, row.CPUMax = value(m.Avg), value(m.Max)
		} else {
			row.CPUAvg, row.CPUMax = missing(reason), missing(reason)
		}
		change := func(name string, m *protocol.DeviceMetricSummary, delta func(first, last float64) float64) DeviceExperienceValue {
			if label == protocol.DeviceSummaryOtherLabel {
				return missing("several devices are merged in this row")
			}
			first, ok := a.first[label][name]
			if !ok {
				return missing("the first sample is not in the archived steps")
			}
			return value(delta(first.value, m.Last))
		}
		if m, reason := metric(protocol.DeviceMetricMemPSSMB); m != nil {
			row.MemoryMax = value(m.Max)
			row.MemoryGrow = change(protocol.DeviceMetricMemPSSMB, m, func(first, last float64) float64 { return last - first })
		} else {
			row.MemoryMax, row.MemoryGrow = missing(reason), missing(reason)
		}
		if m, reason := metric(protocol.DeviceMetricBatteryPct); m != nil {
			row.BatteryDrop = change(protocol.DeviceMetricBatteryPct, m, func(first, last float64) float64 { return first - last })
		} else {
			row.BatteryDrop = missing(reason)
		}
		if m, reason := metric(protocol.DeviceMetricJankyFramesPct); m != nil {
			row.JankyPct = value(m.Avg)
		} else {
			row.JankyPct = missing(reason)
		}
		for _, item := range deviceResourceMetrics {
			entry := DeviceMetricSourceLabel{Metric: item.name}
			if m := summary.Metrics[item.name]; m != nil && m.Count > 0 {
				entry.Source = strings.TrimSpace(m.Source)
			}
			if source, ok := sources[item.name]; ok {
				entry.Scope = source.Scope
				if entry.Source == "" {
					entry.Source = strings.TrimSpace(source.Source)
				}
				if summary.Metrics[item.name] == nil || summary.Metrics[item.name].Count == 0 {
					entry.Unavailable = strings.TrimSpace(source.Unavailable)
				}
			}
			if entry.Source == "" && entry.Unavailable == "" {
				if _, reason := metric(item.name); reason != "" {
					entry.Unavailable = reason
				} else {
					entry.Unavailable = "the source was not recorded"
				}
			}
			row.Sources = append(row.Sources, entry)
		}
		rows = append(rows, row)
	}
	return rows, ""
}

// deviceExperienceMetricsOff reports an iOS device label none of whose
// sessions looked for any metric source: its device metrics were off.
func deviceExperienceMetricsOff(label string, sessions []DeviceSession) bool {
	seen := false
	for _, session := range sessions {
		if session.DeviceLabel != label {
			continue
		}
		if !strings.EqualFold(session.Platform, "ios") || len(session.MetricSources) > 0 {
			return false
		}
		seen = true
	}
	return seen
}

// deviceExperienceSessionSources are the metric sources of the sessions on
// a device label (the first session that names each metric).
func deviceExperienceSessionSources(label string, sessions []DeviceSession) map[string]deviceprovider.MetricSource {
	out := map[string]deviceprovider.MetricSource{}
	for _, session := range sessions {
		if session.DeviceLabel != label {
			continue
		}
		for name, source := range session.MetricSources {
			if _, seen := out[name]; !seen {
				out[name] = source
			}
		}
	}
	return out
}

func deviceExperienceLabelName(label string) string {
	switch label {
	case protocol.DeviceSummaryOtherLabel:
		return "Other devices"
	case protocol.DeviceSummaryUnknownLabel:
		return "Unknown device"
	}
	return label
}

// chartRows draws each started device with timed steps, at most
// deviceExperienceMaxCharts, over the run's interval summaries grouped to
// deviceExperienceChartPoints points.
func (a *archiveDeviceExperienceAccumulator) chartRows(keys []deviceSessionKey, names map[deviceSessionKey]string, timeline []RunArchiveSummaryPoint) ([]DeviceExperienceChart, int) {
	var charts []DeviceExperienceChart
	omitted := 0
	for _, key := range keys {
		acc := a.sessions[key]
		if acc == nil {
			continue
		}
		if acc.buckets == nil {
			if acc.reached && a.hasTimedSteps(key) {
				omitted++
			}
			continue
		}
		points := deviceExperienceChartPointsFor(acc, timeline)
		if len(points) == 0 {
			continue
		}
		charts = append(charts, DeviceExperienceChart{Device: names[key], SessionKey: DeviceSessionKey(key.group, key.vuser), Points: points})
	}
	return charts, omitted
}

func (a *archiveDeviceExperienceAccumulator) hasTimedSteps(session deviceSessionKey) bool {
	for key, timing := range a.timings {
		if key.session == session && timing.ui.Count() > 0 {
			return true
		}
	}
	return false
}

func deviceExperienceChartPointsFor(acc *deviceExperienceSessionAcc, timeline []RunArchiveSummaryPoint) []DeviceExperienceChartPoint {
	slots := make([]int64, 0, len(acc.buckets))
	for slot := range acc.buckets {
		slots = append(slots, slot)
	}
	slices.Sort(slots)
	if len(slots) == 0 {
		return nil
	}
	type group struct {
		at     time.Time
		max    float64
		n      int64
		vusers int64
		hasVU  bool
	}
	var groups []group
	if len(timeline) >= 2 {
		stride := (len(timeline) + deviceExperienceChartPoints - 1) / deviceExperienceChartPoints
		for start := 0; start < len(timeline); start += stride {
			g := group{at: timeline[start].Timestamp, hasVU: true}
			for _, point := range timeline[start:min(start+stride, len(timeline))] {
				g.vusers = max(g.vusers, point.ActiveVUsers)
			}
			groups = append(groups, g)
		}
	} else {
		// Whole-second stretches over the steps' span.
		first, last := slots[0]*acc.bucketWidth/1000, (slots[len(slots)-1]+1)*acc.bucketWidth/1000+1
		span := max(last-first, 1)
		width := max((span+deviceExperienceChartPoints-1)/deviceExperienceChartPoints, 1)
		for at := first; at < last; at += width {
			groups = append(groups, group{at: time.Unix(at, 0).UTC()})
		}
	}
	// Each bucket joins the group its slowest step's time falls in (before
	// the first, the first; after the last, the last).
	index := 0
	for _, slot := range slots {
		bucket := acc.buckets[slot]
		for index+1 < len(groups) && !bucket.maxAt.Before(groups[index+1].at) {
			index++
		}
		groups[index].max = max(groups[index].max, bucket.max)
		groups[index].n += bucket.n
	}
	points := make([]DeviceExperienceChartPoint, 0, len(groups))
	for _, g := range groups {
		point := DeviceExperienceChartPoint{At: g.at.UTC(), Steps: g.n}
		if g.n > 0 {
			slowest := g.max
			point.UIMaxMs = &slowest
		}
		if g.hasVU {
			vusers := g.vusers
			point.ActiveVUsers = &vusers
		}
		points = append(points, point)
	}
	return points
}

// deviceExperienceEvidenceBySession merges the evidence index's sessions
// (a VUser has one per renewal) per VUser.
func deviceExperienceEvidenceBySession(sessions []protocol.DeviceEvidenceSession) map[deviceSessionKey][]protocol.DeviceEvidenceSession {
	out := map[deviceSessionKey][]protocol.DeviceEvidenceSession{}
	for _, session := range sessions {
		key := deviceSessionKey{group: session.Group, vuser: session.VUserID}
		out[key] = append(out[key], session)
	}
	return out
}

func deviceExperienceEvidenceFor(sessions []protocol.DeviceEvidenceSession, note string) DeviceExperienceEvidence {
	if note != "" {
		return DeviceExperienceEvidence{Unavailable: note}
	}
	var evidence DeviceExperienceEvidence
	omitted := map[[2]string]int64{}
	evidence.VideoNotes = deviceExperienceVideoNotes(sessions)
	for _, session := range sessions {
		for _, artifact := range session.Artifacts {
			switch artifact.Kind {
			case protocol.ArtifactDeviceVideo:
				evidence.Videos++
			case protocol.ArtifactDeviceScreenshot:
				evidence.Screenshots++
				continue
			case protocol.ArtifactDeviceLog:
				evidence.Logs++
			default:
				continue
			}
			if len(evidence.Files) < deviceExperienceMaxFiles {
				evidence.Files = append(evidence.Files, DeviceExperienceFile{Name: artifact.Name, Kind: artifact.Kind})
			} else {
				evidence.FilesOmitted++
			}
		}
		for kind, reasons := range session.Omitted {
			for reason, count := range reasons {
				if count > 0 {
					omitted[[2]string{kind, reason}] += count
				}
			}
		}
	}
	for key, count := range omitted {
		evidence.Omitted = append(evidence.Omitted, DeviceExperienceOmission{Kind: key[0], Reason: key[1], Count: count})
	}
	sort.Slice(evidence.Omitted, func(i, j int) bool {
		if evidence.Omitted[i].Kind != evidence.Omitted[j].Kind {
			return evidence.Omitted[i].Kind < evidence.Omitted[j].Kind
		}
		return evidence.Omitted[i].Reason < evidence.Omitted[j].Reason
	})
	// The names, joined as the CSV joins them, with " and N more", fit a
	// report builder table cell whole, so the card's cell equals the
	// CSV's; names past that are counted.
	for len(evidence.Files) > 0 && len(deviceExperienceFilesText(evidence.Files, evidence.FilesOmitted)) > maxComposeCellBytes {
		evidence.Files = evidence.Files[:len(evidence.Files)-1]
		evidence.FilesOmitted++
	}
	if len(sessions) == 0 {
		evidence.Unavailable = "the evidence index lists no session of this device"
	}
	return evidence
}

// deviceExperienceVideoRecording is "on" for a device whose screen was
// recorded (a clip was kept, or a session record counts recordings), "off"
// when its records count none, and empty when neither tells. A run without
// video often keeps no evidence at all, so the session's own record counts
// too; a device cloud's says nothing, as the cloud records by itself.
func deviceExperienceVideoRecording(session *DeviceSession, evidence DeviceExperienceEvidence, sessions []protocol.DeviceEvidenceSession) string {
	if evidence.Videos > 0 {
		return "on"
	}
	if session != nil && strings.EqualFold(session.Platform, "ios") && !deviceprovider.IsCloud(session.Provider) {
		if session.VideoRecordings > 0 {
			return "on"
		}
		if len(sessions) == 0 {
			return "off"
		}
	}
	known := false
	for _, session := range sessions {
		record, ok := deviceprovider.RecordFromEvidence(session.Record)
		if !ok || !strings.EqualFold(record.Platform, "ios") {
			continue
		}
		if record.VideoRecordings > 0 {
			return "on"
		}
		known = true
	}
	if known && evidence.Unavailable == "" {
		return "off"
	}
	return ""
}

// deviceExperienceVideoNotes are a device's DeviceExperienceEvidence
// VideoNotes, each text once, from its sessions' records: the clean-ups
// first, then the recordings taken (to compare with what is found on the
// iPad), then why a session was not recorded, or not to its end. A session's
// record is the one its last file or omission carried, and an iPad's omission
// carries the reason, also one that came late.
func deviceExperienceVideoNotes(sessions []protocol.DeviceEvidenceSession) []string {
	var recordings int64
	var cleanUps, reasons []string
	for _, session := range sessions {
		record, ok := deviceprovider.RecordFromEvidence(session.Record)
		if !ok || !strings.EqualFold(record.Platform, "ios") {
			continue
		}
		recordings += int64(record.VideoRecordings)
		if text := record.VideoCleanUp; text != "" && !slices.Contains(cleanUps, text) {
			cleanUps = append(cleanUps, text)
		}
		// The record's own reason says it already, when it has one.
		if left := session.Omitted[protocol.ArtifactDeviceVideo][protocol.DeviceEvidenceOmittedSessionBytes]; left > 0 && record.VideoUnavailable == "" {
			if text := "video ended early: " + deviceEvidenceReasonText(protocol.DeviceEvidenceOmittedSessionBytes) + " (" + reportCountNoun(left, "clip", "clips") + " left out)"; !slices.Contains(reasons, text) {
				reasons = append(reasons, text)
			}
		}
		if record.VideoUnavailable == "" {
			continue
		}
		text := "no video: " + record.VideoUnavailable
		if record.VideoRecordings > 0 {
			text = "video ended early: " + record.VideoUnavailable
		}
		if !slices.Contains(reasons, text) {
			reasons = append(reasons, text)
		}
	}
	if len(cleanUps) > 0 && recordings > 0 {
		cleanUps = append(cleanUps, reportCountNoun(recordings, "screen recording was taken on it", "screen recordings were taken on it"))
	}
	return append(cleanUps, reasons...)
}

// deviceExperiencePixelsNote says, from the VUser's latest session record
// and the records its kept and left-out files carried (a renewed session has
// one of its own), why screenshots and video were not kept. A record with no
// file says it too: video that never started leaves none.
func deviceExperiencePixelsNote(session *DeviceSession, sessions []protocol.DeviceEvidenceSession) string {
	var reasons []string
	if session != nil {
		reasons = append(reasons, session.pixelsWithheld)
	}
	for _, evidence := range sessions {
		if record, ok := deviceprovider.RecordFromEvidence(evidence.Record); ok {
			reasons = append(reasons, record.PixelsWithheld)
		}
	}
	var out []string
	if slices.Contains(reasons, protocol.DevicePixelsWithheldSecretCapability) {
		out = append(out, "No screenshots or video would be kept: a session capability holds a value from the secret store, and the device's screen could show it.")
	}
	if slices.Contains(reasons, protocol.DevicePixelsWithheldSecret) {
		out = append(out, "Screenshots and video would not be kept from the step that sent a value from the secret store to the device, because the screen could show it.")
	}
	if len(out) == 0 && slices.ContainsFunc(reasons, func(reason string) bool { return reason != "" }) {
		out = append(out, "Screenshots and video would not be kept: a value from the secret store reached the device.")
	}
	return strings.Join(out, " ")
}

// deviceExperienceFilesText is a device's kept videos and logs by name, as
// the CSV's evidence_files and the card state them.
func deviceExperienceFilesText(files []DeviceExperienceFile, omitted int) string {
	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, file.Name)
	}
	text := strings.Join(names, "; ")
	if omitted > 0 {
		text += fmt.Sprintf(" and %d more", omitted)
	}
	return text
}

// deviceExperienceEvidenceNote says why no device's evidence is known: the
// run kept none (or was written before device evidence), or its index could
// not be read. Empty when the index was read.
func deviceExperienceEvidenceNote(manifest *RunArchiveManifest, readErr error) string {
	switch {
	case manifest == nil || manifest.DeviceEvidenceFile == "":
		if manifest != nil && len(manifest.DeviceEvidenceOmitted) > 0 {
			reasons := make([]string, 0, len(manifest.DeviceEvidenceOmitted))
			for reason := range manifest.DeviceEvidenceOmitted {
				reasons = append(reasons, deviceEvidenceReasonText(reason))
			}
			sort.Strings(reasons)
			return "no device evidence was kept (" + strings.Join(reasons, ", ") + ")"
		}
		return "the run kept no device evidence"
	case readErr != nil:
		return "the device evidence index could not be read"
	}
	return ""
}

// deviceEvidenceReasonWords are the reasons a device file is left out, in
// plain words. The dashboard's deviceOmissionText.ts says the same.
var deviceEvidenceReasonWords = map[string]string{
	protocol.DeviceEvidenceOmittedArtifactLimit:       "the run reached its limit on device files",
	protocol.DeviceEvidenceOmittedTooLarge:            "too large",
	protocol.DeviceEvidenceOmittedRunBytes:            "there was no room left for device files (the run's size limit, or the load generator's scratch space)",
	protocol.DeviceEvidenceOmittedArchiveQuota:        "the run archive had no room left",
	protocol.DeviceEvidenceOmittedTransfer:            "could not be fetched from the load generator",
	protocol.DeviceEvidenceOmittedInvalid:             "failed its checks",
	protocol.DeviceEvidenceOmittedDuplicate:           "already in the archive",
	protocol.DeviceEvidenceOmittedSource:              "the load generator could not be reached",
	protocol.DeviceEvidenceOmittedSafeExport:          "safe exports leave it out",
	protocol.DeviceEvidenceOmittedReceipt:             "the run archive refused it",
	protocol.DeviceEvidenceOmittedSessionBytes:        "the session reached its video limit",
	protocol.DeviceEvidenceOmittedScreenshotLimit:     "the session reached its screenshot limit",
	protocol.DeviceEvidenceOmittedSecretWithheld:      "a secret reached the device",
	protocol.DeviceEvidenceOmittedRecordingFailed:     "the recording failed",
	protocol.DeviceEvidenceOmittedSessionLost:         "the device session was lost",
	protocol.DeviceEvidenceOmittedCleanUp:             "the recording was lost and may still be on the iPad",
	protocol.DeviceEvidenceOmittedNotReady:            "the device cloud did not have it ready in time",
	protocol.DeviceEvidenceOmittedNoArchive:           "the run had no archive",
	protocol.DeviceEvidenceOmittedRunStopped:          "the run stopped first",
	protocol.DeviceEvidenceOmittedIndexLimit:          "the list of video steps was full, so later steps are not placed",
	protocol.DeviceEvidenceOmittedHandoff:             "could not be handed to the run archive",
	protocol.DeviceEvidenceOmittedSessionsUnavailable: "the load generator's session list could not be fetched",
	protocol.DeviceEvidenceOmittedRetention:           "past its retention",
	protocol.DeviceEvidenceOmittedSessionLimit:        "the run had too many device sessions to list",
	protocol.DeviceEvidenceOmittedLogUnreadable:       "the device log was not kept",
}

// deviceEvidenceReasonText is an omission reason in words.
func deviceEvidenceReasonText(reason string) string {
	reason = strings.TrimSpace(reason)
	if words := deviceEvidenceReasonWords[reason]; words != "" {
		return words
	}
	return strings.ReplaceAll(reason, "_", " ")
}

// deviceEvidenceKindText names an artifact kind, plural.
func deviceEvidenceKindText(kind string, count int64) string {
	switch kind {
	case protocol.ArtifactDeviceVideo:
		return reportCountNoun(count, "video", "videos")
	case protocol.ArtifactDeviceScreenshot:
		return reportCountNoun(count, "screenshot", "screenshots")
	case protocol.ArtifactDeviceLog:
		return reportCountNoun(count, "device log", "device logs")
	}
	return reportCountNoun(count, strings.ReplaceAll(kind, "_", " "), strings.ReplaceAll(kind, "_", " "))
}

// deviceExperienceFloat states a figure with fixed decimals and grouped
// thousands; a figure that rounds to zero is an unsigned zero ("0.0", not
// "-0.0", which would read as a measured drop), as the card prints it.
func deviceExperienceFloat(value float64, decimals int) string {
	text := strconv.FormatFloat(value, 'f', decimals, 64)
	if strings.Trim(text, "-0.") == "" {
		text = strings.TrimPrefix(text, "-")
	}
	whole, fraction, hasFraction := strings.Cut(text, ".")
	whole = groupThousands(whole)
	if hasFraction {
		return whole + "." + fraction
	}
	return whole
}

// buildReportDeviceExperience joins the step rows with the report's device
// sessions, metrics and timeline and the archive's evidence index (read
// under the report's archive lease). Nil for a run with no device session.
func buildReportDeviceExperience(record *storage.RunArchiveRecord, manifest *RunArchiveManifest, report *RunArchiveReport, acc *archiveDeviceExperienceAccumulator, sessions *archiveDeviceSessionAccumulator) *RunArchiveDeviceExperience {
	if report == nil || acc == nil || (len(report.DeviceSessions) == 0 && len(report.DeviceSessionsUnopened) == 0) {
		return nil
	}
	var evidence []protocol.DeviceEvidenceSession
	var readErr error
	if manifest != nil && manifest.DeviceEvidenceFile != "" && record != nil {
		evidence, readErr = readDeviceEvidenceSidecar(record.ArchivePath, manifest.DeviceEvidenceFile)
	}
	in := deviceExperienceInputs{
		sessions: report.DeviceSessions, sessionsOmitted: report.DeviceSessionsOmitted - report.DeviceSessionsStale,
		unopened: report.DeviceSessionsUnopened, unopenedOmitted: report.DeviceSessionsUnopenedOmitted,
		metrics: report.DeviceMetrics, timeline: report.SummaryTimeline,
		evidence: evidence, evidenceNote: deviceExperienceEvidenceNote(manifest, readErr),
	}
	if sessions != nil {
		in.crashWatchReason = sessions.crashWatchReason
	}
	experience := acc.result(in)
	if experience != nil && manifest != nil {
		experience.AppWarnings = deviceAppWarnings(manifest.Provenance)
		experience.AvailabilityNotes = deviceAvailabilityNotes(manifest.Provenance.Groups)
		if deletion := manifest.DeviceEvidenceDeleted; deletion != nil {
			experience.EvidenceDeletedAt = deletion.DeletedAt
		}
	}
	return experience
}
