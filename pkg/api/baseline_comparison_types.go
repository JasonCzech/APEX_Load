package api

import (
	"fmt"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"math"
	"strings"
	"time"
)

const baselineComparisonRuleVersion = "baseline-comparison-v6"
const maxBaselineComparisonWindows = 128
const maxBaselineComparisonCells = 4096

type BaselineComparisonPolicy struct {
	Revision         int64                     `json:"revision"`
	LoadTolerancePct float64                   `json:"load_tolerance_pct"`
	LatencyPct       float64                   `json:"latency_pct"`
	LatencyMs        float64                   `json:"latency_ms"`
	ThroughputPct    float64                   `json:"throughput_pct"`
	ErrorPoints      float64                   `json:"error_points"`
	ResourcePct      float64                   `json:"resource_pct"`
	GroupMappings    map[string]string         `json:"group_mappings,omitempty"` // baseline run ID + / + original group -> current group
	ResourceMappings []BaselineResourceMapping `json:"resource_mappings,omitempty"`
}

type BaselineResourceMapping struct {
	RunID             string   `json:"run_id"`
	Keys              []string `json:"keys"`
	Identity          string   `json:"identity"`
	Unit              string   `json:"unit"`
	Kind              string   `json:"kind"`
	Aggregation       string   `json:"aggregation"`
	Group             string   `json:"group,omitempty"`
	AbsoluteThreshold float64  `json:"absolute_threshold,omitempty"`
	Confirmed         bool     `json:"confirmed"`
}

type BaselineComparisonWindow struct {
	StartSeconds float64 `json:"start_seconds"`
	EndSeconds   float64 `json:"end_seconds"`
}

type BaselineComparisonRequest struct {
	RegressionIdentities []string                            `json:"regression_identities,omitempty"`
	RegressionMetrics    []string                            `json:"regression_metrics,omitempty"`
	RegressionProtocols  []string                            `json:"regression_protocols,omitempty"`
	RegressionGroups     []string                            `json:"regression_groups,omitempty"`
	MinimumLoad          float64                             `json:"minimum_load,omitempty"`
	MaximumLoad          float64                             `json:"maximum_load,omitempty"`
	BaselineIDs          []string                            `json:"baseline_ids"`
	Policy               *BaselineComparisonPolicy           `json:"policy,omitempty"`
	Windows              map[string]BaselineComparisonWindow `json:"windows,omitempty"`
	Population           string                              `json:"population"`
	AllowOtherScenarios  bool                                `json:"allow_other_scenarios"`
}

type BaselineRunIdentity struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ReleaseID   string `json:"release_id"`
	ReleaseName string `json:"release_name"`
	// AppVersion and AppBuild are the app build the run's device sessions
	// measured (MP1.2); a run of several builds lists them in AppVersion.
	// Two runs that differ only in the app build stay comparable.
	AppVersion       string     `json:"app_version,omitempty"`
	AppBuild         string     `json:"app_build,omitempty"`
	ScenarioID       string     `json:"scenario_id"`
	Status           string     `json:"status"`
	VUsers           int        `json:"vusers"`
	PeakVUsers       int64      `json:"peak_vusers"`
	CompletedAt      *time.Time `json:"completed_at,omitempty"`
	Pinned           bool       `json:"pinned"`
	ArchiveAvailable bool       `json:"archive_available"`
	// DevicesUnavailable says why a run with a device observer has no
	// device rows in this comparison; empty when they were read.
	DevicesUnavailable string `json:"devices_unavailable,omitempty"`
}

type BaselineComparisonSnapshot struct {
	Telemetry []BaselineTelemetryEvidence `json:"telemetry,omitempty"`
	// TelemetryComparisons says, per baseline, whether its whole-run
	// telemetry health is comparable with the current run's (same budgets,
	// window, cadence, source capabilities and qualified workload) and the
	// health deltas when it is; otherwise why not.
	TelemetryComparisons []BaselineTelemetryComparison `json:"telemetry_comparisons,omitempty"`
	Verdict              *BaselineRegressionVerdict    `json:"verdict,omitempty"`
	ID                   string                        `json:"id"`
	ProjectID            string                        `json:"project_id"`
	Current              BaselineRunIdentity           `json:"current"`
	Baselines            []BaselineRunIdentity         `json:"baselines"`
	CreatedAt            time.Time                     `json:"created_at"`
	RuleVersion          string                        `json:"rule_version"`
	Request              BaselineComparisonRequest     `json:"request"`
	Policy               BaselineComparisonPolicy      `json:"policy"`
	Transactions         []BaselineComparisonRow       `json:"transactions"`
	Resources            []BaselineComparisonRow       `json:"resources"`
	Setup                []BaselineSetupDifference     `json:"setup"`
	Findings             []BaselineComparisonFinding   `json:"findings"`
	Warnings             []string                      `json:"warnings"`
	// Workload qualifies each baseline against the current run's offered load.
	Workload *BaselineWorkloadQualification `json:"workload,omitempty"`
	// BrowserDocuments compares each baseline's final document metric
	// tuples with the current run's: values only where the algorithm, unit,
	// lifecycle phase, frame scope, engine, device profile and runtime cohort
	// all match, otherwise the reason they do not.
	BrowserDocuments []protocol.BrowserDocumentComparison `json:"browser_documents,omitempty"`
	// BrowserSoftNavigation states, beside document comparisons, that soft
	// (same-document) navigations are not measured: "unsupported".
	BrowserSoftNavigation string `json:"browser_soft_navigation,omitempty"`
	// MetricSLAs pairs each run's metric SLA outcomes by SLA: status and
	// observed value per side. It is not part of the regression verdict.
	MetricSLAs []BaselineMetricSLAComparison `json:"metric_slas,omitempty"`
	// Devices compares the runs' device observers (MP7.2), read from each
	// run report's device experience: one row per device and step (UI time
	// and launch time P90 over the whole run) and one per device for the
	// whole run (memory maximum, crashes). Rows pair by device label and
	// step name; a label two devices share in the current run or a baseline
	// (or a device without one) pairs with that baseline by label, group
	// and VUser instead. A row only one run has is listed with its cells
	// unmatched and is left out of the regression verdict. A row whose
	// VUser also drove other devices is qualified and gets no verdict.
	// A step whose share of failed runs rose clearly says so and gets no
	// passing verdict: its times cover only the runs that succeeded.
	// device_ui_p90 and device_launch_p90 judge the step rows;
	// regression_groups selects their device observer group.
	Devices []BaselineComparisonRow `json:"devices,omitempty"`
	// DeviceNotes say, per run, which iOS devices were simulators, not
	// confirmed or hot, and, per baseline, how a device's conditions (model,
	// OS version, window, orientation, thermal state) differ from the current
	// run's. None for runs that did not record them.
	DeviceNotes []string `json:"device_notes,omitempty"`

	// deviceRuns are each run's device step and transaction runs, by run ID, while its
	// verdict is made (holdBaselineTimesForLostDeviceRuns).
	deviceRuns map[string]map[baselineDeviceStep]*baselineDeviceStepRuns
	// deviceFaults are each run's failed device sessions, by run ID and group,
	// for the same time (holdBaselineForMissingDeviceRuns).
	deviceFaults map[string]map[string]*baselineDeviceFaults
}

// BaselineMetricSLAComparison is one metric SLA across the compared runs.
// Key identifies the row and is opaque: it is derived from the SLA id and
// the metric it judges, or for a provider-pinned rule from the series it
// judges, its statistic, comparator and order. Description names the statistic and metric
// without a limit; each side carries its own. Baselines is keyed by baseline
// run id; a run that did not judge the SLA has no entry.
type BaselineMetricSLAComparison struct {
	Key         string                           `json:"key"`
	Description string                           `json:"description"`
	Legacy      bool                             `json:"legacy,omitempty"`
	Current     *BaselineMetricSLASide           `json:"current,omitempty"`
	Baselines   map[string]BaselineMetricSLASide `json:"baselines"`
}

// BaselineMetricSLASide is one run's outcome for a metric SLA, with the
// limit it was judged against (limits can differ between runs).
type BaselineMetricSLASide struct {
	Status     string   `json:"status"`
	Observed   *float64 `json:"observed,omitempty"`
	Unit       string   `json:"unit"`
	Statistic  string   `json:"statistic"`
	Comparator string   `json:"comparator"`
	Threshold  float64  `json:"threshold"`
	Severity   string   `json:"severity"`
}

type BaselineMeasurement struct {
	MeanStatistic       string                     `json:"mean_statistic,omitempty"`
	AvailableStatistics []string                   `json:"available_statistics,omitempty"`
	Messaging           *protocol.MessagingSummary `json:"messaging,omitempty"`
	JavaHTTP            *protocol.JavaHTTPSummary  `json:"java_http,omitempty"`
	GRPC                *protocol.GRPCSummary      `json:"grpc,omitempty"`
	WebSocket           *protocol.WebSocketSummary `json:"websocket,omitempty"`
	LLM                 *engine.LLMSummary         `json:"llm,omitempty"`
	Samples             int64                      `json:"samples"`
	// Attempts is every attempt behind Throughput and ErrorPct, set when it
	// is more than Samples: the rest passed without being timed (a device
	// step whose screen was already there before its command).
	Attempts int64 `json:"attempts,omitempty"`
	// IdleWaitSamples is how many successful samples may include the mobile
	// driver's wait for the app to be still.
	IdleWaitSamples      int64                              `json:"idle_wait_samples,omitempty"`
	Successes            int64                              `json:"successes"`
	Errors               int64                              `json:"errors"`
	Mean                 float64                            `json:"mean"`
	Min                  float64                            `json:"min"`
	Max                  float64                            `json:"max"`
	P50                  float64                            `json:"p50"`
	P90                  float64                            `json:"p90"`
	P95                  float64                            `json:"p95"`
	P99                  float64                            `json:"p99"`
	Throughput           float64                            `json:"throughput"`
	SuccessfulThroughput float64                            `json:"successful_throughput"`
	ErrorPct             float64                            `json:"error_pct"`
	CoveragePct          float64                            `json:"coverage_pct"`
	Instances            int                                `json:"instances"`
	Points               []BaselineMetricPoint              `json:"points,omitempty"`
	SLA                  []TransactionResponseTimeSLAResult `json:"sla,omitempty"`
	// Device is a device observer row's measures (Devices rows only).
	Device *BaselineDeviceMeasurement `json:"device,omitempty"`
}

// BaselineDeviceMeasurement is one device and step of a run (or, with no
// step, the device's whole run), from the run report's device experience.
// Samples on its measurement counts the UI times (launch times for a launch
// step) behind the P90: a regression verdict needs 100 on each side.
type BaselineDeviceMeasurement struct {
	// Device is the run report's name for the device; Group and VUserID
	// the device observer VUser that ran it (Group as the comparison's
	// group mappings name it).
	Device      string `json:"device"`
	DeviceLabel string `json:"device_label,omitempty"`
	// DeviceKind is an iOS session's DeviceSession.DeviceKind.
	DeviceKind string `json:"device_kind,omitempty"`
	Group      string `json:"group,omitempty"`
	VUserID    int    `json:"vuser_id,omitempty"`
	// Step is empty on the device's whole-run row.
	Step   string `json:"step,omitempty"`
	Runs   int64  `json:"runs,omitempty"`
	Failed int64  `json:"failed,omitempty"`
	// ReadyBeforeTap is how many successful runs had no UI time because the
	// screen was already there before the command.
	ReadyBeforeTap int64 `json:"ready_before_tap,omitempty"`
	// UISamples is how many successful runs had a UI time (a launch time on
	// a launch step).
	UISamples int64 `json:"ui_samples,omitempty"`
	// IdleWaitSamples is how many of UISamples may include the driver's wait
	// for the app to be still.
	IdleWaitSamples int64 `json:"idle_wait_samples,omitempty"`
	// Launch marks a launch step: its P90 is LaunchP90Ms, not UIP90Ms (none
	// when every launch failed). A pair is a launch step when either run's
	// row is.
	Launch      bool     `json:"launch,omitempty"`
	UIP90Ms     *float64 `json:"ui_p90_ms,omitempty"`
	LaunchP90Ms *float64 `json:"launch_p90_ms,omitempty"`
	// LaunchCold and LaunchWarm count the launches behind the P90 by the
	// mode that happened. A pair whose sides are not mainly the same
	// mode, or of which one mixes them, is listed but not judged.
	LaunchCold int64 `json:"launch_cold,omitempty"`
	LaunchWarm int64 `json:"launch_warm,omitempty"`
	// MemoryMaxMB, Crashes and NotResponding are whole-run figures (the
	// whole-run row only): memory in MiB, absent when not sampled; crash
	// counts absent when crash detection was off, NotResponding also on a
	// device it cannot be measured on (NotRespondingUnavailable says so).
	MemoryMaxMB *float64 `json:"memory_max_mb,omitempty"`
	// MemoryLabelShared is set when several device observer VUsers used the
	// row's device label: MemoryMaxMB is then the maximum over all of them.
	MemoryLabelShared bool   `json:"memory_label_shared,omitempty"`
	Crashes           *int64 `json:"crashes,omitempty"`
	NotResponding     *int64 `json:"not_responding,omitempty"`

	NotRespondingUnavailable string `json:"not_responding_unavailable,omitempty"`
	// Unavailable says why a figure is missing (a step with no UI time, a
	// device whose session never opened).
	Unavailable string `json:"unavailable,omitempty"`
}

type BaselineMetricPoint struct {
	Seconds float64 `json:"seconds"`
	Value   float64 `json:"value"`
	Load    float64 `json:"load"`
}

type BaselineLoadWindow struct {
	BaselineComparisonWindow
	Load      float64            `json:"load"`
	TotalLoad float64            `json:"total_load"`
	Group     string             `json:"group"`
	Direction string             `json:"direction"`
	Mix       map[string]float64 `json:"mix"`
}

type BaselineComparisonCell struct {
	Measurement   *BaselineMeasurement `json:"measurement,omitempty"`
	Window        *BaselineLoadWindow  `json:"window,omitempty"`
	Qualification []string             `json:"qualification"`
	Approximate   bool                 `json:"approximate"`
	Delta         *float64             `json:"delta,omitempty"`
	DeltaPct      *float64             `json:"delta_pct,omitempty"`
}

type BaselineComparisonRow struct {
	Provider  *BaselinePrometheusIdentity       `json:"provider,omitempty"`
	ID        string                            `json:"id"`
	Name      string                            `json:"name"`
	Group     string                            `json:"group"`
	Protocol  string                            `json:"protocol,omitempty"`
	Source    string                            `json:"source"`
	Unit      string                            `json:"unit"`
	Current   *BaselineMeasurement              `json:"current,omitempty"`
	Window    *BaselineLoadWindow               `json:"window,omitempty"`
	Baselines map[string]BaselineComparisonCell `json:"baselines"`
	// Device names a device row's device (Devices rows only): its label,
	// with the group and VUser when a compared run shares the label or
	// the device has none. Group is then the device observer group.
	Device string `json:"device,omitempty"`
}

type BaselineSetupDifference struct {
	BaselineID string `json:"baseline_id"`
	Field      string `json:"field"`
	Current    string `json:"current"`
	Baseline   string `json:"baseline"`
	Status     string `json:"status"`
}

type BaselineComparisonFinding struct {
	BaselineID string `json:"baseline_id"`
	RowID      string `json:"row_id"`
	Category   string `json:"category"`
	Metric     string `json:"metric"`
	Message    string `json:"message"`
	Status     string `json:"status"`
}

func defaultBaselineComparisonPolicy() BaselineComparisonPolicy {
	return BaselineComparisonPolicy{LoadTolerancePct: 5, LatencyPct: 10, LatencyMs: 10, ThroughputPct: 10, ErrorPoints: 1, ResourcePct: 20}
}

func validateBaselineComparisonPolicy(p BaselineComparisonPolicy) error {
	for _, v := range []float64{p.LoadTolerancePct, p.LatencyPct, p.LatencyMs, p.ThroughputPct, p.ErrorPoints, p.ResourcePct} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100000 {
			return fmt.Errorf("thresholds must be finite nonnegative values")
		}
	}
	if p.Revision < 0 || p.LoadTolerancePct > 25 || p.ErrorPoints > 100 || len(p.GroupMappings) > 200 || len(p.ResourceMappings) > 200 {
		return fmt.Errorf("comparison policy exceeds supported limits")
	}
	for k, v := range p.GroupMappings {
		if k == "" || v == "" || len(k) > 512 || len(v) > 256 {
			return fmt.Errorf("invalid group mapping")
		}
	}
	identities := map[string]bool{}
	for i, m := range p.ResourceMappings {
		for _, previous := range p.ResourceMappings[:i] {
			if previous.Identity == m.Identity && (previous.RunID == "*" || m.RunID == "*") {
				return fmt.Errorf("wildcard and run-specific resource mappings must not overlap")
			}
		}
		identity := m.RunID + "/" + m.Identity
		if identities[identity] {
			return fmt.Errorf("duplicate resource mapping identity")
		}
		identities[identity] = true
		keys := map[string]bool{}
		for _, key := range m.Keys {
			if keys[key] {
				return fmt.Errorf("duplicate metric key in aggregation")
			}
			keys[key] = true
		}
		if strings.TrimSpace(m.RunID) == "" || strings.TrimSpace(m.Unit) == "" || strings.TrimSpace(m.Identity) == "" || len(m.Identity) > 256 || len(m.Keys) == 0 || len(m.Keys) > 100 || len(m.Unit) > 64 || len(m.Group) > 256 || len(m.RunID) > 128 {
			return fmt.Errorf("resource mappings need bounded identities and keys")
		}
		if m.Kind != "gauge" && m.Kind != "counter" {
			return fmt.Errorf("resource mapping kind must be gauge or counter")
		}
		if m.Aggregation != "sum" && m.Aggregation != "mean" && m.Aggregation != "max" {
			return fmt.Errorf("resource aggregation must be sum, mean, or max")
		}
		_, unitFactor := canonicalBaselineUnit(m.Unit)
		if !finiteComparison(m.AbsoluteThreshold) || !finiteComparison(m.AbsoluteThreshold*unitFactor) || m.AbsoluteThreshold < 0 {
			return fmt.Errorf("invalid resource absolute threshold")
		}
		for _, k := range m.Keys {
			if strings.TrimSpace(k) == "" || len(k) > 1024 {
				return fmt.Errorf("resource key too long")
			}
		}
	}
	return nil
}

func finiteComparison(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func baselineDelta(a, b float64) (*float64, *float64) {
	d := a - b
	if b == 0 {
		return &d, nil
	}
	p := 100 * d / math.Abs(b)
	return &d, &p
}
