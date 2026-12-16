import type { MetricsHistoryPoint } from '../../types'
import { isTransactionChartSeriesKey } from '../transactionChartSeries'
import type { ResolvedLaneSeriesItem } from './timelineLaneSeries'
import { scopedTransactionValue } from './timelinePopulationModel'

export interface TimelineLaneSummaryRow {
  key: string
  name: string
  color: string
  dash?: string
  min: number
  mean: number
  max: number
  samples: number
  minText: string
  meanText: string
  maxText: string
  samplesText: string
}

export function formatTimelineStat(value: number): string {
  return Math.abs(value) >= 100
    ? Math.round(value).toLocaleString('en-US')
    : Number(value.toFixed(2)).toLocaleString('en-US')
}

/**
 * Min, mean, max, and measured sample count for each series drawn in a single
 * timeline lane over the visible window. Intervals with no value (null: nothing
 * measured, or a lost interval) are skipped rather than treated as zero.
 */
export function computeLaneSummaryRows(
  series: readonly ResolvedLaneSeriesItem[],
  perEntity: boolean,
  points: readonly MetricsHistoryPoint[],
): TimelineLaneSummaryRow[] {
  const samplePoints = points.filter(point => point.isGapBoundary !== 1)
  const rows: TimelineLaneSummaryRow[] = []
  for (const item of series) {
    const values = samplePoints
      .map(point => (perEntity && isTransactionChartSeriesKey(item.key) ? scopedTransactionValue(point, item.key) : point[item.key]))
      .filter((value): value is number => typeof value === 'number' && Number.isFinite(value))
    if (!values.length) continue
    const min = Math.min(...values)
    const max = Math.max(...values)
    const mean = values.reduce((sum, value) => sum + value, 0) / values.length
    const samples = values.length
    rows.push({
      key: item.key,
      name: item.name,
      color: item.color,
      dash: item.dash,
      min,
      mean,
      max,
      samples,
      minText: formatTimelineStat(min),
      meanText: formatTimelineStat(mean),
      maxText: formatTimelineStat(max),
      samplesText: samples.toLocaleString('en-US'),
    })
  }
  return rows
}
