import type { MonitorRule } from './runMonitoring'
import type { MetricSLAConfig } from './metricSla'
export type ScenarioMode = 'vuser_driven' | 'goal_oriented'

export interface TransactionSLARule {
  population?: 'transaction' | 'action'
  protocol?: string
  group?: string
  transaction: string
  metric: 'average_duration_ms' | 'p90_duration_ms' | 'p95_duration_ms' | 'p99_duration_ms' | 'max_acknowledgement_ms' | 'min_duration_ms' | 'max_duration_ms' | 'error_count' | 'error_rate_pct' | 'minimum_count' | 'bytes_sent' | 'bytes_received' | 'tps' | 'max_consumer_lag_ms' | 'max_consumer_offset_lag' | 'p50_ttft_ms' | 'p90_ttft_ms' | 'p95_ttft_ms' | 'p99_ttft_ms' | 'p90_tpot_ms' | 'p95_tpot_ms' | 'p99_tpot_ms' | 'p95_itl_ms' | 'p99_itl_ms' | 'ttft_p50_ms' | 'ttft_p90_ms' | 'ttft_p95_ms' | 'ttft_p99_ms' | 'tpot_p50_ms' | 'tpot_p90_ms' | 'tpot_p95_ms' | 'tpot_p99_ms' | 'first_visible_token_p95_ms' | 'itl_p99_ms' | 'output_tokens_per_sec' | 'goodput_pct' | 'throttle_rate_pct' | 'truncation_rate_pct' | 'empty_output_rate_pct' | 'schema_failure_rate_pct'
  comparator: 'lt' | 'lte' | 'gt' | 'gte' | 'eq' | 'neq'
  threshold: number
  severity?: 'fail' | 'warning'
  // The browser iterations judged: warm ones by default, all, or cold only.
  iterations?: 'warm' | 'all' | 'cold'
  slo_ttft_ms?: number
  slo_tpot_ms?: number
  slo_e2e_ms?: number
  /** Judge one network phase (duration metrics only) over the samples that spent time in it. */
  phase?: 'dns' | 'connect' | 'tls' | 'server' | 'download'
}

export interface TransactionSLARuleResult {
  rule: TransactionSLARule
  status: 'pass' | 'fail' | 'warning' | 'not_evaluated'
  observed?: number
  matched_count: number
  message: string
  /** 'approximate' when a percentile rule's observed value came from the duration sketch. */
  percentile_quality?: string
}

export interface TransactionResponseTimeSLAResult {
	group: string
	transaction: string
	threshold_ms: number
	threshold_source?: string
	total_count: number
	eligible_success_count: number
	excluded_error_count: number
	missed_count: number
	missed_pct: number
	met_pct: number
	required_met_pct: number
	required_met_pct_source?: string
	status: 'pass' | 'fail' | 'not_evaluated' | 'not_observed'
}

/** Goal-oriented load targets and their live controller status. */
export interface GoalConfig {
  monitor_rules?: MonitorRule[]
  /** Scenario layer of metric SLAs: overrides of system defaults and SLAs the scenario adds. */
  metric_slas?: MetricSLAConfig
	/** Scenario-wide default SLA for each named business transaction. */
	transaction_response_time_sla_ms?: number
  target_average_tps?: number
  p95_latency_ms?: number
  max_error_pct?: number
  max_avg_server_processing_ms?: number
  max_avg_transfer_ms?: number
  max_error_count?: number
  min_vusers?: number
  max_vusers?: number
  max_lcp_ms?: number
  max_inp_ms?: number
  max_cls?: number
  max_throttled_requests?: number
  max_end_to_end_latency_ms?: number
  max_partition_skew_pct?: number
  max_redelivery_rate_pct?: number
  max_dead_letter_rate_pct?: number
  max_llm_p95_ttft_ms?: number
  max_llm_p95_tpot_ms?: number
  min_llm_output_tokens_per_sec?: number
  min_llm_goodput_pct?: number
  max_llm_throttle_rate_pct?: number
  llm_slo_ttft_ms?: number
  llm_slo_tpot_ms?: number
  llm_slo_e2e_ms?: number
  llm_slo_ttft_target_ms?: number
  llm_slo_tpot_target_ms?: number
  llm_slo_e2e_target_ms?: number
  stop_on_sla_breach?: boolean
  stop_on_max_errors?: boolean
  sla_breach_window?: string
  transaction_rules?: TransactionSLARule[]
  early_stop?: {
    enabled: boolean
    error_rate_pct: number
    breach_window: string
  }
  calibration?: GoalCalibrationConfig
  workload_shape_config?: {
    stepped_ramp?: SteppedRampConfig
    closed_vuser?: ClosedVUserConfig
    goal_driven?: GoalDrivenConfig
    open_rate_stages?: unknown
    capacity_sweep?: CapacitySweepConfig
  }
}

/** A capacity sweep's load levels, set through the API only; the dashboard keeps the ones it is given. */
export interface CapacitySweepConfig {
  mode?: string
  /** The group it sweeps; without one, every group that has no stages. */
  group?: string
  levels: number[]
  warmup_duration?: string
  measure_duration: string
  slo_ttft_ms?: number
  slo_tpot_ms?: number
  slo_e2e_ms?: number
  min_goodput_pct?: number
  stop_on_slo_breach?: boolean
}

export interface GoalDrivenARTConfig {
  basis: 'manual' | 'baseline'
  art_ms: number
  baseline_test_id?: string
  baseline_group?: string
}

export interface GoalDrivenGroupDefinition {
  target_tps: number
  art?: GoalDrivenARTConfig
}

export interface GoalDrivenConfig {
  groups: Record<string, GoalDrivenGroupDefinition>
}

export type SteppedRampIncrementMode = 'step_count' | 'vusers_per_step'

export interface SteppedRampDefinition {
  start_vusers: number
  end_vusers: number
  increment_by: SteppedRampIncrementMode
  step_count?: number
  vusers_per_step?: number
}

export interface SteppedRampConfig {
  scope: 'scenario' | 'group'
  scenario?: SteppedRampDefinition
  groups?: Record<string, SteppedRampDefinition>
}

export interface ClosedVUserDefinition {
  peak_vusers: number
  ramp_up: string
  sustain: string
  ramp_down_enabled: boolean
  ramp_down: string
}

export interface ClosedVUserConfig {
  scope: 'scenario' | 'group'
  scenario?: ClosedVUserDefinition
  groups?: Record<string, ClosedVUserDefinition>
}

export interface GoalStatus {
  mode: 'goal_oriented'
  current_tps: number
  current_total_vusers: number
  target_average_tps?: number
  max_error_count?: number
  min_vusers?: number
  max_vusers?: number
  suggested_total_vusers?: number
  last_scale_direction?: 'up' | 'down'
  last_scale_reason?: string
  last_scale_at?: string
  /** Consumers idling on an empty live table, and whether scale-up is held for it. */
  live_table_note?: string
  latency_breached?: boolean
  error_breached?: boolean
  server_processing_breached?: boolean
  transfer_breached?: boolean
  error_count_breached?: boolean
  lcp_breached?: boolean
  inp_breached?: boolean
  cls_breached?: boolean
  throttled_requests_breached?: boolean
  end_to_end_latency_breached?: boolean
  partition_skew_breached?: boolean
  redelivery_rate_breached?: boolean
  dead_letter_rate_breached?: boolean
  llm_p95_ttft_breached?: boolean
  llm_p95_tpot_breached?: boolean
  llm_output_tokens_per_sec_breached?: boolean
  llm_goodput_breached?: boolean
  llm_throttle_rate_breached?: boolean
  breach_active?: boolean
  breach_duration_sec?: number
  stop_triggered?: boolean
  stop_reason?: string
}

export interface GoalTargetStatus {
  group: string
  target_tps: number
  updated_at?: string
}

/** A goal run's load calibration: whether to probe before load, and receipts. */
export interface GoalCalibrationConfig {
  /** When to calibrate; unset (or empty) means auto. */
  pre_run_mode?: '' | 'auto' | 'always' | 'disabled'
  /** Applies the calibrated cycle as pacing where pacing is unset; unset means true. */
  apply_cycle_pacing?: boolean
  /** Percent the cycle exceeds the projected peak iteration time (0-200; unset means 25). */
  headroom_pct?: number
  groups?: Record<string, GoalGroupCalibration>
}

/** One group's calibration receipt. */
export interface GoalGroupCalibration {
  group: string
  script_fingerprint?: string
  transactions_per_iter: number
  step1_tps: number
  step1_iter_ms: number
  step1_art_ms: number
  /** A 1-VUser, 1-iteration warm-up before step 1. */
  warmup_iter_ms?: number
  step2_tps?: number
  step2_iter_ms?: number
  step2_art_ms?: number
  latency_slope_ms_per_tps?: number
  projected_peak_iter_ms: number
  calibrated_cycle_ms: number
  baseline_think_cushion_ms: number
  recommended_peak_vusers: number
  /** VUsers for the starting target at the calibrated cycle, with the 12% reserve. */
  recommended_start_vusers?: number
  /** Suggested VUser guardrails for the group. */
  recommended_min_vusers?: number
  recommended_max_vusers?: number
  /** The starting VUsers the run applied, when calibration changed them. */
  applied_start_vusers?: number
  /** The starting VUsers before the run raised them to applied_start_vusers. */
  authored_start_vusers?: number
  /** Identifies the hosts the probe sent traffic to; a run reaching other hosts measures again. */
  target_hosts_fingerprint?: string
  /** The headroom the cycle was fitted with. */
  headroom_pct?: number
  /** Where the receipt was measured: the scenario editor's probe, or a run's pre-run calibration. */
  measured_by?: 'editor' | 'run'
  capacity_limited?: boolean
  peak_tps?: number
  max_vusers?: number
  pacing_applied?: boolean
  applied_cycle_ms?: number
  pacing_note?: string
  pacing_skipped_reason?: string
  deferred?: boolean
  deferred_reason?: string
  calibrated_at?: string
}

/** One goal_calibration_progress message's data: pre-run calibration of one group. */
export interface GoalCalibrationProgress {
  group: string
  index: number
  groups: number
  state: 'warming' | 'probing' | 'reused' | 'calibrated' | 'deferred'
  step?: number
  step_tps?: number
  step_vusers?: number
  step_seconds?: number
  detail?: string
}

/** POST /scripts/{id}/calibrate-goal: probe one stored script for a goal group. */
export interface GoalCalibrationProbeRequest {
  group?: string
  peak_tps: number
  max_vusers?: number
  /** The scenario's calibration headroom (0-200); omitted means 25. */
  headroom_pct?: number
  dry_run?: boolean
  /** The content_revision a dry run returned; required for a probe. */
  expected_content_revision?: string
  /** The target_hosts a dry run returned and the author confirmed. */
  expected_target_hosts?: string[]
}

export interface GoalCalibrationProbeResponse {
  script_id: string
  dry_run?: boolean
  /** The stored script revision planned and probed. */
  content_revision?: string
  target_hosts: string[]
  hosts_incomplete?: boolean
  steps?: Array<{ step: number; tps: number; seconds: number }>
  deferred_reason?: string
  receipt?: GoalGroupCalibration
}
