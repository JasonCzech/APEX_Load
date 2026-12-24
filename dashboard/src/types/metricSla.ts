// Metric SLA contract types (pkg/analysis/metric_sla.go).
//
// Pass/fail limits on route latency, monitored metrics and device observer
// series (family `device`, judged per device label), judged once when a
// run ends. The result shapes alias the generated run archive report contract
// and only narrow its string enumerations; the authoring shapes (overrides and
// the scenario layer) have no typed generated schema yet.
import type { JsonSuccessResponseBody } from './generated/openapi'

type ArchiveReportBody = NonNullable<JsonSuccessResponseBody<'handleGetRunArchiveReport', '200'>>
type GeneratedMetricSLAResult = NonNullable<ArchiveReportBody['metric_sla_results']>[number]
type GeneratedMetricSLASeriesResult = NonNullable<GeneratedMetricSLAResult['series']>[number]
type GeneratedResolvedMetricSLA = GeneratedMetricSLAResult['sla']

export type MetricSLAFamily = 'network_latency' | 'monitor' | 'device'
/** Provider-pinned (legacy) rules may also carry provider operations such as `sum` or `value`. */
export type MetricSLAStatistic = 'avg' | 'min' | 'max'
export type MetricSLAComparator = 'lt' | 'lte' | 'gt' | 'gte' | 'eq' | 'neq'
export type MetricSLASeverity = 'fail' | 'warning'
export type MetricSLAProvenance = 'system_default' | 'scenario_override' | 'scenario'
export type MetricSLAStatus = 'pass' | 'fail' | 'warning' | 'not_evaluated' | 'not_applicable'

type EnumFields = 'family' | 'statistic' | 'comparator' | 'severity' | 'provenance' | 'end_offset_seconds'

/** A metric SLA as resolved for one run: the authored fields plus where it came from. */
export type ResolvedMetricSLA = Omit<GeneratedResolvedMetricSLA, EnumFields> & {
  family: MetricSLAFamily
  statistic: MetricSLAStatistic | 'sum' | 'value' | 'time_average' | 'weighted_average' | ''
  comparator: MetricSLAComparator
  severity: MetricSLASeverity
  provenance: MetricSLAProvenance
  end_offset_seconds?: number | null
}

/** The fields an author writes; `provenance` and `overridden_fields` are added on resolve. */
export type MetricSLA = Omit<ResolvedMetricSLA, 'provenance' | 'overridden_fields'>

export interface MetricSLAOverride {
  disabled?: boolean
  threshold?: number
  comparator?: MetricSLAComparator
  severity?: MetricSLASeverity
}

export interface MetricSLAConfig {
  overrides?: Record<string, MetricSLAOverride>
  additional?: MetricSLA[]
}

/** One judged series (a route latency target, or one source and dimension set). */
export type MetricSLASeriesResult = Omit<GeneratedMetricSLASeriesResult, 'status'> & {
  status: MetricSLAStatus
}

/**
 * One metric SLA outcome. `series` holds at most 20 entries, worst first;
 * `series_truncated` is set when more were judged. `legacy` marks a result
 * projected from a provider-pinned monitor rule.
 */
export type MetricSLAResult = Omit<GeneratedMetricSLAResult, 'sla' | 'status' | 'series'> & {
  sla: ResolvedMetricSLA
  status: MetricSLAStatus
  series?: MetricSLASeriesResult[]
}

/** A run's metric SLA outcomes counted by status. */
export type MetricSLARollup = NonNullable<ArchiveReportBody['metric_sla_rollup']>

/** How far a running run's provisional results reach (tests/{id}/sla-status, active runs only). */
export type MetricSLAProvisional = NonNullable<
  NonNullable<JsonSuccessResponseBody<'handleGetTestSLAStatus', '200'>>['metric_sla_provisional']
>

/** The metric SLA part of a run's SLA status. */
export interface MetricSLAStatusResponse {
  /** The run's status when the server answered. */
  status?: string
  metric_slas?: ResolvedMetricSLA[]
  metric_slas_frozen?: boolean
  metric_sla_results?: MetricSLAResult[]
  metric_sla_provisional?: MetricSLAProvisional
}
