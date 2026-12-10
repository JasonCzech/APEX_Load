import type { IntervalSummaryRecord, RunArchiveReport } from '../types'
import { formatFixed } from '../utils/numberFormat'
import { computeSlaMissPct } from './transactionChartSeries'

export type ComparisonChartMetric = 'tps' | 'art' | 'p50' | 'p90' | 'p95' | 'p99' | 'errors' | 'sla_misses'

export type ComparisonChartDataKey = string

export type ComparisonSummaryLineConfig = {
  dataKey: ComparisonChartDataKey
  name: string
  stroke: string
  yAxisId: 'value'
}

export type ComparisonChartMetricConfig = {
  id: ComparisonChartMetric
  label: string
  description: string
  valueFormat: 'count' | 'ms' | 'percent'
}

export const COMPARISON_CHART_METRICS: ComparisonChartMetricConfig[] = [
  { id: 'tps', label: 'TPS', description: 'transactions per second', valueFormat: 'count' },
  { id: 'art', label: 'ART', description: 'average response time', valueFormat: 'ms' },
  { id: 'p50', label: 'P50', description: 'median response time', valueFormat: 'ms' },
  { id: 'p90', label: 'P90', description: '90th percentile response time', valueFormat: 'ms' },
  { id: 'p95', label: 'P95', description: '95th percentile response time', valueFormat: 'ms' },
  { id: 'p99', label: 'P99', description: '99th percentile response time', valueFormat: 'ms' },
  { id: 'errors', label: 'Errors', description: 'error percentage', valueFormat: 'percent' },
  { id: 'sla_misses', label: 'SLA misses', description: 'percentage of eligible transactions missing SLA', valueFormat: 'percent' },
]

const COMPARISON_RUN_STROKES = [
  'var(--chart-1)',
  'var(--chart-2)',
  'var(--chart-3)',
  'var(--chart-4)',
  'var(--chart-5)',
  'var(--chart-6)',
  'var(--chart-7)',
  'var(--chart-8)',
  'var(--accent)',
  'var(--info)',
]

export function getComparisonChartMetricConfig(metric: ComparisonChartMetric): ComparisonChartMetricConfig {
  return COMPARISON_CHART_METRICS.find(item => item.id === metric) || COMPARISON_CHART_METRICS[0]
}

export function formatComparisonChartValue(value: unknown, format: ComparisonChartMetricConfig['valueFormat']) {
  if (typeof value !== 'number' || !Number.isFinite(value)) {
    return 'n/a'
  }
  if (format === 'ms') return `${value.toFixed(1)} ms`
  if (format === 'percent') return `${formatFixed(value, 2)}%`
  return value.toFixed(1)
}

export function comparisonChartYAxisLabel(metric: ComparisonChartMetricConfig) {
  if (metric.valueFormat === 'ms') return `${metric.label} (ms)`
  if (metric.id === 'sla_misses') return 'SLA misses (%)'
  if (metric.valueFormat === 'percent') return 'Error rate (%)'
  return metric.label
}

export function comparisonRunColor(index: number) {
  return COMPARISON_RUN_STROKES[index % COMPARISON_RUN_STROKES.length]
}

export function comparisonSummaryDataKey(runId: string, metric: ComparisonChartMetric, index: number) {
  const safeId = runId.replace(/[^A-Za-z0-9_]/g, '_') || 'run'
  return `run_${index}_${safeId}_${metric}`
}

export function comparisonChartMetricValue(
  summary: IntervalSummaryRecord | undefined,
  metric: ComparisonChartMetric,
  actionName?: string,
) {
  if (!summary) return undefined
  switch (metric) {
    case 'art':
      return summary.avg_response_ms
    case 'p50':
      return summary.p50_ms
    case 'p90':
      return summary.p90_ms
    case 'p95':
      return summary.p95_ms
    case 'p99':
      return summary.p99_ms
    case 'errors':
      return summary.error_pct
    case 'sla_misses': {
      if (actionName) {
        const lower = actionName.trim().toLowerCase()
        const entries = Object.entries(summary.transactions ?? {})
        const txEntry = summary.transactions?.[actionName]
          ?? entries.find(([key, tx]) => (tx?.name?.trim() || key).toLowerCase() === lower)?.[1]
        if (txEntry) {
          return computeSlaMissPct(txEntry.sla_eligible, txEntry.sla_missed)
        }
        if (entries.length > 0) {
          return undefined
        }
        // When summaries came from `?action=...` without `transactions`, fleet fields carry that action's counts.
        return computeSlaMissPct(summary.sla_eligible, summary.sla_missed)
      }
      return computeSlaMissPct(summary.sla_eligible, summary.sla_missed)
    }
    case 'tps':
    default:
      return summary.tps
  }
}

export function buildComparisonSummarySeries(runs: Array<{ id: string; label: string }>, metric: ComparisonChartMetric = 'tps'): ComparisonSummaryLineConfig[] {
  const config = getComparisonChartMetricConfig(metric)
  return runs.map((run, index) => ({
    dataKey: comparisonSummaryDataKey(run.id, metric, index),
    name: `${run.label} ${config.label}`,
    stroke: comparisonRunColor(index),
    yAxisId: 'value',
  }))
}

export function comparisonTableSlaMissPct(
  report: RunArchiveReport | undefined,
  summaries: IntervalSummaryRecord[],
  actionName: string,
  actionFiltered: boolean,
): number | undefined {
  const lower = actionName.trim().toLowerCase()
  const slaRows = report?.transaction_response_time_sla_results?.filter(
    row => row.transaction.trim().toLowerCase() === lower,
  ) ?? []
  if (slaRows.length > 0) {
    const eligible = slaRows.reduce((sum, row) => sum + row.eligible_success_count, 0)
    const missed = slaRows.reduce((sum, row) => sum + row.missed_count, 0)
    return computeSlaMissPct(eligible, missed)
  }
  let sumEligible = 0
  let sumMissed = 0
  for (const summary of summaries) {
    const entries = Object.entries(summary.transactions ?? {})
    const tx = summary.transactions?.[actionName]
      ?? entries.find(([key, item]) => (item?.name?.trim() || key).toLowerCase() === lower)?.[1]
    if (tx) {
      if (typeof tx.sla_eligible === 'number' && typeof tx.sla_missed === 'number') {
        sumEligible += tx.sla_eligible
        sumMissed += tx.sla_missed
      }
      continue
    }
    if (entries.length > 0) continue
    if (actionFiltered && typeof summary.sla_eligible === 'number' && typeof summary.sla_missed === 'number') {
      sumEligible += summary.sla_eligible
      sumMissed += summary.sla_missed
    }
  }
  return computeSlaMissPct(sumEligible, sumMissed)
}
