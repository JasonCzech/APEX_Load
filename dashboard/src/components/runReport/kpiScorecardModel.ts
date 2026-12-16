import type { MetricsHistoryPoint, RunArchiveReport } from '../../types'
import { groupBreakdown, groupBreakdownLabel, type GroupBreakdownStats } from './groupBreakdownModel'
import { formatMetric } from './metricVocabulary'
import { reportPopulationActions, type MetricPopulation } from './reportPresentation'
import { groupTimelineSeriesKey } from './timelineGraphModel'
import type { TransactionCollapse } from './transactionCollapseModel'

export type KpiBreakdownMode = 'overall' | 'group' | 'transaction'

export interface KpiBreakdownRow {
  key: string
  name: string
  count: number
  errors: number
  errorPct: number
  avgMs: number
  p95Ms?: number
  p99Ms?: number
  percentileQuality?: string
  throughput?: number
  peakVusers?: number
}

export interface KpiBreakdownData {
  mode: KpiBreakdownMode
  entityLabel: string
  throughputLabel: string
  hasPeakVusers: boolean
  ungroupedNote?: string
  rows: KpiBreakdownRow[]
}

const byName = (left: { name: string }, right: { name: string }) => left.name.localeCompare(right.name, undefined, { numeric: true, sensitivity: 'base' })

function finiteNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value)
}

function throughputOf(stats: GroupBreakdownStats | undefined): number | undefined {
  if (!stats) return undefined
  if (finiteNumber(stats.peak_tps) && stats.peak_tps > 0) return stats.peak_tps
  if (finiteNumber(stats.average_rate_per_second)) return stats.average_rate_per_second
  return undefined
}

function groupPeakVusersMap(
  report: RunArchiveReport | null,
  history: readonly MetricsHistoryPoint[] | undefined,
  groupNames: readonly string[],
): Map<string, number> {
  const map = new Map<string, number>()
  for (const name of groupNames) {
    if (!name) continue
    const key = groupTimelineSeriesKey(name, 'vusers')
    let peak: number | undefined
    for (const point of history ?? []) {
      const value = point[key]
      if (finiteNumber(value) && (peak === undefined || value > peak)) peak = value
    }
    if (peak !== undefined) map.set(name, peak)
  }
  for (const level of report?.load_level_summaries ?? []) {
    const name = level.group?.trim()
    if (!name || name === '__total__' || !finiteNumber(level.target_vusers)) continue
    const prev = map.get(name)
    if (prev === undefined || level.target_vusers > prev) map.set(name, level.target_vusers)
  }
  return map
}

export function kpiBreakdownEntityLabel(mode: Exclude<KpiBreakdownMode, 'overall'>, population: MetricPopulation): string {
  if (mode === 'group') return 'Group'
  if (population === 'action') return 'Request'
  if (population === 'unknown') return 'Record'
  return 'Transaction'
}

/**
 * Builds the per-group or per-transaction KPI breakdown rows for the KPI
 * scorecard and its captured snapshot. Returns null when mode is 'overall'.
 */
export function buildKpiBreakdown(
  report: RunArchiveReport | null | undefined,
  population: MetricPopulation,
  collapse: TransactionCollapse | undefined,
  history: readonly MetricsHistoryPoint[] | undefined,
  mode: KpiBreakdownMode,
): KpiBreakdownData | null {
  if (!report || mode === 'overall') return null
  const entityLabel = kpiBreakdownEntityLabel(mode, population)
  if (mode === 'group') {
    const breakdown = groupBreakdown(report, population, collapse)
    if (breakdown.ungrouped || breakdown.groups.length === 0) {
      return {
        mode,
        entityLabel,
        throughputLabel: 'Throughput (/s)',
        hasPeakVusers: false,
        ungroupedNote: 'No per-group breakdown was recorded for this population.',
        rows: [],
      }
    }
    const peakVusers = groupPeakVusersMap(report, history, breakdown.groups.map(group => group.name))
    const rows: KpiBreakdownRow[] = []
    for (const group of breakdown.groups) {
      const stats = group.totals
      if (!stats) continue
      const vusers = peakVusers.get(group.name)
      rows.push({
        key: group.name || '__ungrouped__',
        name: groupBreakdownLabel(group.name),
        count: stats.transactions,
        errors: stats.errors,
        errorPct: stats.error_pct,
        avgMs: stats.avg_response_ms,
        p95Ms: finiteNumber(stats.p95_ms) ? stats.p95_ms : undefined,
        p99Ms: finiteNumber(stats.p99_ms) ? stats.p99_ms : undefined,
        percentileQuality: stats.percentile_quality,
        throughput: throughputOf(stats),
        peakVusers: vusers,
      })
    }
    const hasPeakVusers = rows.some(row => row.peakVusers !== undefined)
    return {
      mode,
      entityLabel,
      throughputLabel: 'Throughput (/s)',
      hasPeakVusers,
      ungroupedNote: rows.length === 0 ? 'Group totals are not available in this report.' : undefined,
      rows,
    }
  }

  const actions = reportPopulationActions(report, population) ?? {}
  const collapsing = population === 'transaction' && collapse && collapse.basis !== 'none'
  const automatic = collapsing
    ? new Set([...collapse.hiddenAutomatic, ...collapse.other.map(row => row.name)])
    : null
  const entries = Object.entries(actions)
    .filter(([name]) => !automatic || !automatic.has(name))
    .map(([name, stats]) => ({ name, stats }))
    .sort(byName)

  const rows: KpiBreakdownRow[] = entries.map(({ name, stats }) => ({
    key: name,
    name,
    count: stats.transactions,
    errors: stats.errors,
    errorPct: stats.error_pct,
    avgMs: stats.avg_response_ms,
    p95Ms: finiteNumber(stats.p95_ms) ? stats.p95_ms : undefined,
    p99Ms: finiteNumber(stats.p99_ms) ? stats.p99_ms : undefined,
    percentileQuality: stats.percentile_quality,
    throughput: throughputOf(stats as GroupBreakdownStats),
  }))
  return {
    mode,
    entityLabel,
    throughputLabel: 'Peak throughput (/s)',
    hasPeakVusers: false,
    ungroupedNote: rows.length === 0 ? `No per-${entityLabel.toLowerCase()} metrics were recorded for this population.` : undefined,
    rows,
  }
}

export function formatKpiBreakdownThroughput(value: number | undefined): string {
  return formatMetric('throughput', value, false)
}
