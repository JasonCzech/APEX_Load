// Package runcontract contains shared client/server contracts without controller runtime dependencies.
package runcontract

import (
	"github.com/jasonczech/apexload/pkg/analysis"
)

type GoalConfig struct {
	MonitorRules             []analysis.MonitorRule `json:"monitor_rules,omitempty"`
	TargetAverageTPS         *float64               `json:"target_average_tps,omitempty"`
	P95LatencyMs             *float64               `json:"p95_latency_ms,omitempty"`
	MaxErrorPct              *float64               `json:"max_error_pct,omitempty"`
	MaxAvgServerProcessingMs *float64               `json:"max_avg_server_processing_ms,omitempty"`
	MaxAvgTransferMs         *float64               `json:"max_avg_transfer_ms,omitempty"`
	MaxErrorCount            *int                   `json:"max_error_count,omitempty"`
	MinVUsers                *int                   `json:"min_vusers,omitempty"`
	MaxVUsers                *int                   `json:"max_vusers,omitempty"`
	// Web Vitals experience thresholds, evaluated against the aggregated
	// browser metrics emitted by browser VUsers and experience canaries.
	MaxLCPMs *float64 `json:"max_lcp_ms,omitempty"`
	MaxINPMs *float64 `json:"max_inp_ms,omitempty"`
	MaxCLS   *float64 `json:"max_cls,omitempty"`

	// Streaming-ingestion thresholds (EH.4), evaluated against the messaging
	// server-telemetry summary (Event Hubs / Kafka producer runs).
	MaxThrottledRequests *int     `json:"max_throttled_requests,omitempty"`    // run-total throttle/ServerBusy/quota responses
	MaxEndToEndLatencyMs *float64 `json:"max_end_to_end_latency_ms,omitempty"` // avg producer->observed-consume latency
	MaxPartitionSkewPct  *float64 `json:"max_partition_skew_pct,omitempty"`    // coefficient of variation of per-partition produce volume
	MaxRedeliveryRatePct *float64 `json:"max_redelivery_rate_pct,omitempty"`   // percent of received messages redelivered
	MaxDeadLetterRatePct *float64 `json:"max_dead_letter_rate_pct,omitempty"`  // percent of received messages dead-lettered

	// LLM inference live goals (WP2.4), evaluated against the 30s rolling
	// LLMLiveMetrics summary on the controller.
	MaxLLMP95TTFTMs          *float64 `json:"max_llm_p95_ttft_ms,omitempty"`
	MaxLLMP95TPOTMs          *float64 `json:"max_llm_p95_tpot_ms,omitempty"`
	MinLLMOutputTokensPerSec *float64 `json:"min_llm_output_tokens_per_sec,omitempty"`
	MinLLMGoodputPct         *float64 `json:"min_llm_goodput_pct,omitempty"`
	MaxLLMThrottleRatePct    *float64 `json:"max_llm_throttle_rate_pct,omitempty"`
	LLMSLOTTFTTargetMs       *float64 `json:"llm_slo_ttft_ms,omitempty"`
	LLMSLOTPOTTargetMs       *float64 `json:"llm_slo_tpot_ms,omitempty"`
	LLMSLOE2ETargetMs        *float64 `json:"llm_slo_e2e_ms,omitempty"`

	StopOnSLABreach bool   `json:"stop_on_sla_breach,omitempty"`
	StopOnMaxErrors bool   `json:"stop_on_max_errors,omitempty"`
	SLABreachWindow string `json:"sla_breach_window,omitempty"`
	// TransactionResponseTimeSLAMs is the scenario-wide default response-time
	// SLA for named business transactions. It is independent from P95LatencyMs,
	// which remains a fleet-level goal-controller guardrail.
	TransactionResponseTimeSLAMs *float64 `json:"transaction_response_time_sla_ms,omitempty"`
	// EarlyStop is a scenario-specific, VUser-mode-compatible error-rate stop.
	// It deliberately lives beside the existing guardrails so legacy durable
	// goal_config_json columns can round-trip it without a database migration.
	EarlyStop *EarlyStopConfig `json:"early_stop,omitempty"`
	// WorkloadShapeConfig retains authoring intent that cannot be reconstructed
	// losslessly from derived stage rows (for example an uneven final step).
	WorkloadShapeConfig *WorkloadShapeConfig `json:"workload_shape_config,omitempty"`
	// Calibration is a goal run's load calibration: whether to probe the
	// groups' scripts before load starts, and what the last probe measured.
	// It lives in goal_config_json, so it round-trips without a migration.
	Calibration *GoalCalibrationConfig `json:"calibration,omitempty"`
	// TransactionRules are terminal-only SLA rules evaluated from the complete
	// archive. They do not participate in live stop-on-breach decisions.
	TransactionRules []TransactionSLARule `json:"transaction_rules,omitempty"`
	// MetricSLAs is the scenario's metric SLA layer: overrides of system
	// defaults and SLAs of its own on non-response-time metrics. Judged when
	// the run ends from the SLA set frozen at Start; never live, never a stop.
	MetricSLAs *analysis.MetricSLAConfig `json:"metric_slas,omitempty"`
}

type EarlyStopConfig struct {
	Enabled      bool    `json:"enabled"`
	ErrorRatePct float64 `json:"error_rate_pct"`
	BreachWindow string  `json:"breach_window"`
}

type SteppedRampDefinition struct {
	StartVUsers   int    `json:"start_vusers"`
	EndVUsers     int    `json:"end_vusers"`
	IncrementBy   string `json:"increment_by"`
	StepCount     int    `json:"step_count,omitempty"`
	VUsersPerStep int    `json:"vusers_per_step,omitempty"`
}

type SteppedRampConfig struct {
	Scope    string                           `json:"scope"`
	Scenario *SteppedRampDefinition           `json:"scenario,omitempty"`
	Groups   map[string]SteppedRampDefinition `json:"groups,omitempty"`
}

type ClosedVUserDefinition struct {
	PeakVUsers      int    `json:"peak_vusers"`
	RampUp          string `json:"ramp_up"`
	Sustain         string `json:"sustain"`
	RampDownEnabled bool   `json:"ramp_down_enabled"`
	RampDown        string `json:"ramp_down"`
}

type ClosedVUserConfig struct {
	Scope    string                           `json:"scope"`
	Scenario *ClosedVUserDefinition           `json:"scenario,omitempty"`
	Groups   map[string]ClosedVUserDefinition `json:"groups,omitempty"`
}

type GoalDrivenARTConfig struct {
	Basis          string  `json:"basis"`
	ARTMs          float64 `json:"art_ms"`
	BaselineTestID string  `json:"baseline_test_id,omitempty"`
	BaselineGroup  string  `json:"baseline_group,omitempty"`
}

type GoalDrivenGroupDefinition struct {
	TargetTPS float64              `json:"target_tps"`
	ART       *GoalDrivenARTConfig `json:"art,omitempty"`
}

type GoalDrivenConfig struct {
	Groups map[string]GoalDrivenGroupDefinition `json:"groups"`
}

type CapacitySweepConfig struct {
	Mode            string    `json:"mode,omitempty"` // "concurrency" or "rate"
	Group           string    `json:"group,omitempty"`
	Levels          []float64 `json:"levels"`
	WarmupDuration  string    `json:"warmup_duration,omitempty"`
	MeasureDuration string    `json:"measure_duration"`
	SLOTTFTMs       *float64  `json:"slo_ttft_ms,omitempty"`
	SLOTPOTMs       *float64  `json:"slo_tpot_ms,omitempty"`
	SLOE2EMs        *float64  `json:"slo_e2e_ms,omitempty"`
	MinGoodputPct   *float64  `json:"min_goodput_pct,omitempty"`
	StopOnSLOBreach bool      `json:"stop_on_slo_breach,omitempty"`
}

type WorkloadShapeConfig struct {
	SteppedRamp   *SteppedRampConfig   `json:"stepped_ramp,omitempty"`
	ClosedVUser   *ClosedVUserConfig   `json:"closed_vuser,omitempty"`
	GoalDriven    *GoalDrivenConfig    `json:"goal_driven,omitempty"`
	CapacitySweep *CapacitySweepConfig `json:"capacity_sweep,omitempty"`
}

type TransactionSLARule struct {
	Population  string  `json:"population,omitempty"`
	Protocol    string  `json:"protocol,omitempty"`
	Group       string  `json:"group,omitempty"`
	Transaction string  `json:"transaction"`
	Metric      string  `json:"metric"`
	Comparator  string  `json:"comparator"`
	Threshold   float64 `json:"threshold"`
	Severity    string  `json:"severity,omitempty"`
	// Iterations names the browser iterations judged: warm ones by default
	// ("" or "warm"), "all", or "cold" ones only. Samples from sessions
	// that never run warm are judged by every value but "cold".
	Iterations string   `json:"iterations,omitempty"`
	SLOTTFTMs  *float64 `json:"slo_ttft_ms,omitempty"`
	SLOTPOTMs  *float64 `json:"slo_tpot_ms,omitempty"`
	SLOE2EMs   *float64 `json:"slo_e2e_ms,omitempty"`
	// Phase judges one network phase instead of the whole duration: dns,
	// connect, tls, server (TTFB minus setup) or download, over the samples
	// that spent time in it. Only the duration metrics (average, min, max,
	// p90, p95, p99) take a phase; with no such sample the rule is not
	// evaluated rather than passed or failed.
	Phase string `json:"phase,omitempty"`
}

// GoalCalibrationMode says when a goal run calibrates its groups before load.
type GoalCalibrationMode string

// Valid reports whether the mode is one a goal config may carry: empty
// (auto) or one of the named modes. Anything else is refused rather than
// read as on, since calibration sends traffic to the system under test.
func (mode GoalCalibrationMode) Valid() bool {
	switch mode {
	case "", GoalCalibrationAuto, GoalCalibrationAlways, GoalCalibrationDisabled:
		return true
	}
	return false
}

const (
	// GoalCalibrationAuto calibrates a group whose script has no receipt, or
	// changed since its receipt. It is the default.
	GoalCalibrationAuto GoalCalibrationMode = "auto"
	// GoalCalibrationAlways calibrates every group before every run.
	GoalCalibrationAlways GoalCalibrationMode = "always"
	// GoalCalibrationDisabled never calibrates.
	GoalCalibrationDisabled GoalCalibrationMode = "disabled"
)

// GoalCalibrationConfig is a goal run's calibration intent and receipts.
type GoalCalibrationConfig struct {
	// PreRunMode is when to calibrate; empty means auto.
	PreRunMode GoalCalibrationMode `json:"pre_run_mode,omitempty"`
	// ApplyCyclePacing applies the calibrated cycle as random_interval pacing
	// to groups whose pacing the author left unset; nil means true. Pacing an
	// author set is never replaced.
	ApplyCyclePacing *bool `json:"apply_cycle_pacing,omitempty"`
	// HeadroomPct is how much longer than the projected peak iteration the
	// calibrated cycle is, in percent (0–200); nil means 25.
	HeadroomPct *float64 `json:"headroom_pct,omitempty"`
	// Groups are the receipts by group name.
	Groups map[string]GoalGroupCalibration `json:"groups,omitempty"`
}

// GoalGroupCalibration is one group's calibration receipt: what the probe
// measured, and the cycle and VUsers derived from it.
type GoalGroupCalibration struct {
	Group string `json:"group"`
	// ScriptFingerprint identifies the script the receipt measured; a
	// different script needs a new probe.
	ScriptFingerprint string `json:"script_fingerprint,omitempty"`
	// PeakTPS and MaxVUsers are what the cycle was fitted to: the group's
	// peak target and its share of the run's VUser limit (0: none). A run
	// with others refits.
	PeakTPS   float64 `json:"peak_tps,omitempty"`
	MaxVUsers int     `json:"max_vusers,omitempty"`
	// TransactionsPerIter is the attempted business transactions an
	// iteration recorded (the throughput cap's cost per iteration).
	TransactionsPerIter float64 `json:"transactions_per_iter"`
	// Step 1: one VUser, unpaced and unloaded: its iteration time and the
	// mean transaction response time.
	Step1TPS    float64 `json:"step1_tps"`
	Step1IterMs float64 `json:"step1_iter_ms"`
	Step1ARTMs  float64 `json:"step1_art_ms"`
	// WarmupIterMs is the iteration time of the single warm-up iteration
	// run before step 1 (connections, caches, the target's own warm-up); it
	// is reported, not fitted.
	WarmupIterMs float64 `json:"warmup_iter_ms,omitempty"`
	// HeadroomPct is the headroom the cycle was fitted with.
	// A pointer: 0 is a headroom, and an older receipt has none (25).
	HeadroomPct *float64 `json:"headroom_pct,omitempty"`
	// Step 2: a capped micro-ramp at a fraction of the peak target.
	Step2TPS    float64 `json:"step2_tps,omitempty"`
	Step2IterMs float64 `json:"step2_iter_ms,omitempty"`
	Step2ARTMs  float64 `json:"step2_art_ms,omitempty"`
	// LatencySlopeMsPerTPS is how fast the iteration slowed with load.
	LatencySlopeMsPerTPS float64 `json:"latency_slope_ms_per_tps,omitempty"`
	// ProjectedPeakIterMs is the iteration time projected at the peak target.
	ProjectedPeakIterMs float64 `json:"projected_peak_iter_ms"`
	// CalibratedCycleMs is the iteration cycle the pacing holds each VUser
	// to; BaselineThinkCushionMs is its idle time at low load.
	CalibratedCycleMs      int     `json:"calibrated_cycle_ms"`
	BaselineThinkCushionMs float64 `json:"baseline_think_cushion_ms"`
	// RecommendedPeakVUsers carries the cycle at the peak target, with the
	// controller's warm reserve.
	RecommendedPeakVUsers int `json:"recommended_peak_vusers"`
	// RecommendedStartVUsers are the VUsers that hold the group's starting
	// target at the calibrated cycle, with the controller's reserve; the
	// run starts the group with at least these (AppliedStartVUsers says
	// when it raised them). RecommendedMinVUsers and RecommendedMaxVUsers
	// are guardrails the worksheet offers for min_vusers and max_vusers.
	RecommendedStartVUsers int `json:"recommended_start_vusers,omitempty"`
	RecommendedMinVUsers   int `json:"recommended_min_vusers,omitempty"`
	RecommendedMaxVUsers   int `json:"recommended_max_vusers,omitempty"`
	AppliedStartVUsers     int `json:"applied_start_vusers,omitempty"`
	// AuthoredStartVUsers is the group's starting VUsers before the run
	// raised them to AppliedStartVUsers, so what the author asked for stays
	// known to a reader. Nothing is decided on it.
	AuthoredStartVUsers int `json:"authored_start_vusers,omitempty"`
	// CapacityLimited is set when max_vusers forced a cycle shorter than the
	// projected iteration time: the pacing cannot absorb rising latency.
	CapacityLimited bool `json:"capacity_limited,omitempty"`
	// PacingApplied is set when the run applied pacing, AppliedCycleMs is
	// the cycle it applied (shorter than CalibratedCycleMs when the starting
	// VUsers could not hold the starting target at it) and PacingNote says
	// why it was shortened. PacingSkippedReason says why no pacing was
	// applied. These describe one run; the fitted figures above do not change.
	PacingApplied       bool   `json:"pacing_applied,omitempty"`
	AppliedCycleMs      int    `json:"applied_cycle_ms,omitempty"`
	PacingNote          string `json:"pacing_note,omitempty"`
	PacingSkippedReason string `json:"pacing_skipped_reason,omitempty"`
	// Deferred is set when the group was not probed, with the reason.
	Deferred       bool   `json:"deferred,omitempty"`
	DeferredReason string `json:"deferred_reason,omitempty"`
	CalibratedAt   string `json:"calibrated_at,omitempty"`
	// MeasuredBy says where the probe ran: "editor" (the goal worksheet,
	// before the run) or "run" (the run's own pre-run calibration).
	MeasuredBy string `json:"measured_by,omitempty"`
	// TargetHostsFingerprint identifies the hosts the probe sent traffic to.
	// A run whose script resolves to other hosts (another environment's base
	// URL, say) measures again instead of reusing the receipt. Empty when the
	// hosts are known only while the script runs.
	TargetHostsFingerprint string `json:"target_hosts_fingerprint,omitempty"`
}
