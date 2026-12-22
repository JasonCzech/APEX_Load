import type { TimelineCountBasis } from './metricVocabulary'
import { transactionChartSeriesKey, transactionChartSeriesPresentation } from '../transactionChartSeries'
import { shortAutomaticName } from './transactionCollapseModel'
import { deviceLabelText, deviceSeriesKey } from '../deviceHistorySeries'
import {
  deviceGraphLabels,
  graphSupportsTransactions,
  groupTimelineSeriesKey,
  timelineSeriesName,
  transactionToGroupTimelineMetric,
  type TimelineGraph,
} from './timelineGraphModel'

// The series a timeline lane draws (SynchronizedTimeline's LaneChart), kept
// apart from the component so a report block's summary table names and reads
// exactly the lines the lane draws.

export const seriesColor = (index: number) => `var(--chart-${(index % 8) + 1})`

export interface ResolvedLaneSeriesItem {
  key: string
  name: string
  color: string
  dash?: string
}

export interface ResolvedLaneSeries {
  series: ResolvedLaneSeriesItem[]
  hasPerTxSeries: boolean
  hasPerGroupSeries: boolean
}

export function resolveLaneSeries({
  lane,
  metricKeys,
  transactions,
  groups,
  filterMode,
  filterIsSubset,
  transactionScoped,
  slaTransactionNames,
  showBaseline,
  countBasis,
}: {
  lane: TimelineGraph
  metricKeys: Set<string>
  transactions?: readonly string[]
  groups?: readonly string[]
  filterMode: boolean
  filterIsSubset: boolean
  transactionScoped: boolean
  slaTransactionNames: readonly string[]
  showBaseline?: boolean
  countBasis?: TimelineCountBasis
}): ResolvedLaneSeries {
  if (lane.series.some(item => item.deviceMetric)) {
    // A device graph draws one line per device, whatever the scope: device
    // samples belong to no transaction or group.
    const series = lane.series.flatMap(item => item.deviceMetric
      ? deviceGraphLabels(metricKeys, item.deviceMetric).map((label, index) => ({ key: deviceSeriesKey(item.deviceMetric!, label), name: deviceLabelText(label), color: seriesColor(index) }))
      : [])
    return { series, hasPerTxSeries: false, hasPerGroupSeries: false }
  }
  if (!filterMode) {
    const series = lane.series.flatMap((item, index) => {
      if (transactionScoped) {
        if (!item.transactionMetric) return []
        return (transactions ?? []).flatMap((name) => {
          const key = transactionChartSeriesKey(name, item.transactionMetric!)
          if (!metricKeys.has(key)) return []
          const presentation = transactionChartSeriesPresentation(name)
          return [
            {
              key,
              name: `${name} · ${item.name}`,
              color: presentation.color,
              dash: index > 0 ? '5 3' : presentation.strokeDasharray,
            },
          ]
        })
      }
      const name = timelineSeriesName(item, countBasis)
      const result: ResolvedLaneSeriesItem[] = metricKeys.has(item.key)
        ? [
            {
              key: item.key,
              name,
              color: item.color ?? (lane.id === 'slaMisses' ? 'var(--text-muted)' : seriesColor(index)),
              dash: item.key === 'targetTps' ? '4 4' : undefined,
            },
          ]
        : []
      if (lane.id === 'slaMisses' && item.transactionMetric === 'slaMissPct') {
        for (const txName of slaTransactionNames) {
          const key = transactionChartSeriesKey(txName, 'slaMissPct')
          if (!metricKeys.has(key)) continue
          const presentation = transactionChartSeriesPresentation(txName)
          result.push({
            key,
            name: txName,
            color: presentation.color,
            dash: presentation.strokeDasharray,
          })
        }
      }
      if (showBaseline && item.baselineKey && metricKeys.has(item.baselineKey)) {
        result.push({
          key: item.baselineKey,
          name: `Baseline · ${timelineSeriesName({ key: item.baselineKey, name: item.name }, countBasis)}`,
          color: item.color ?? seriesColor(index),
          dash: '5 4',
        })
      }
      return result
    })
    return { series, hasPerTxSeries: transactionScoped, hasPerGroupSeries: false }
  }

  const entityDash = (entityIdx: number, metricIndex: number) =>
    metricIndex > 0 ? '5 3' : entityIdx >= 8 ? '8 3' : undefined

  if (lane.id === 'vusers') {
    const matchedGroups = (groups ?? []).filter(group => metricKeys.has(groupTimelineSeriesKey(group, 'vusers')))
    if (matchedGroups.length > 0) {
      const series: ResolvedLaneSeriesItem[] = matchedGroups.map((group, groupIdx) => ({
        key: groupTimelineSeriesKey(group, 'vusers'),
        name: `${group} · ${lane.series[0].name}`,
        color: seriesColor(groupIdx),
        dash: entityDash(groupIdx, 0),
      }))
      if (showBaseline && !filterIsSubset && metricKeys.has('baselineVusers')) {
        series.push({
          key: 'baselineVusers',
          name: `Baseline · ${lane.series[0].name}`,
          color: 'var(--text-muted)',
          dash: '5 4',
        })
      }
      return { series, hasPerTxSeries: false, hasPerGroupSeries: true }
    }
  }

  if (graphSupportsTransactions(lane)) {
    let hasPerTxSeries = false
    let hasPerGroupSeries = false
    const series = lane.series.flatMap((item, metricIndex) => {
      const result: ResolvedLaneSeriesItem[] = []
      if (!item.transactionMetric) {
        const groupTargets = item.key === 'targetTps'
          ? (groups ?? []).filter(group => metricKeys.has(groupTimelineSeriesKey(group, 'targetTps')))
          : []
        if (groupTargets.length > 0) {
          hasPerGroupSeries = true
          groupTargets.forEach((group, groupIdx) => {
            result.push({
              key: groupTimelineSeriesKey(group, 'targetTps'),
              name: `${group} · ${item.name}`,
              color: seriesColor(groupIdx),
              dash: '4 4',
            })
          })
        } else if (!filterIsSubset && metricKeys.has(item.key)) {
          result.push({
            key: item.key,
            name: item.name,
            color: item.color ?? seriesColor(metricIndex),
            dash: '4 4',
          })
        }
        return result
      }

      const matchedTx = (transactions ?? []).filter(name => metricKeys.has(transactionChartSeriesKey(name, item.transactionMetric!)))
      if (matchedTx.length > 0) {
        hasPerTxSeries = true
        matchedTx.forEach((name, txIdx) => {
          result.push({
            key: transactionChartSeriesKey(name, item.transactionMetric!),
            name: `${shortAutomaticName(name)} · ${item.name}`,
            color: seriesColor(txIdx),
            dash: entityDash(txIdx, metricIndex),
          })
        })
      } else {
        const groupMetric = transactionToGroupTimelineMetric(item.transactionMetric)
        const matchedGroups = groupMetric
          ? (groups ?? []).filter(group => metricKeys.has(groupTimelineSeriesKey(group, groupMetric)))
          : []
        if (matchedGroups.length > 0) {
          hasPerGroupSeries = true
          matchedGroups.forEach((group, groupIdx) => {
            result.push({
              key: groupTimelineSeriesKey(group, groupMetric!),
              name: `${group} · ${item.name}`,
              color: seriesColor(groupIdx),
              dash: entityDash(groupIdx, metricIndex),
            })
          })
        } else if (metricKeys.has(item.key)) {
          result.push({
            key: item.key,
            name: timelineSeriesName(item, countBasis),
            color: item.color ?? (lane.id === 'slaMisses' ? 'var(--text-muted)' : seriesColor(metricIndex)),
          })
        }
      }

      if (showBaseline && !filterIsSubset && item.baselineKey && metricKeys.has(item.baselineKey)) {
        result.push({
          key: item.baselineKey,
          name: `Baseline · ${timelineSeriesName({ key: item.baselineKey, name: item.name }, countBasis)}`,
          color: 'var(--text-muted)',
          dash: '5 4',
        })
      }
      return result
    })
    return { series, hasPerTxSeries, hasPerGroupSeries }
  }

  const series: ResolvedLaneSeriesItem[] = lane.series.flatMap((item, index) =>
    metricKeys.has(item.key)
      ? [
          {
            key: item.key,
            name: timelineSeriesName(item, countBasis),
            color: item.color ?? seriesColor(index),
            dash: undefined,
          },
        ]
      : [],
  )
  return { series, hasPerTxSeries: false, hasPerGroupSeries: false }
}
