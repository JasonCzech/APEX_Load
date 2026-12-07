import type { MetricsHistoryPoint } from '../../types'
import { transactionChartSeriesKey, transactionCountKey } from '../transactionChartSeries'
import type { TimelineCountBasis } from './metricVocabulary'
import type { MetricPopulation } from './reportPresentation'

/** The rows a capped transaction breakdown folds its other names into: distributed generators, then the archive. */
export const TRANSACTION_OVERFLOW_NAMES = ['[other]', '__other__'] as const

/** An interval whose script-only figures are unknown because its transaction names overflowed. */
/** Said beside a lane, and in an exported timeline, when historyHasUnsplitIntervals. */
export const UNSPLIT_INTERVALS_NOTE = 'Gaps where an interval had more transaction names than it could keep: a script transaction may be among the folded ones, so its script-only figures are unknown.'

export function historyHasUnsplitIntervals(history: readonly MetricsHistoryPoint[]): boolean {
  return history.some(point => point.countBasisUnsplit === 1)
}

const OVERFLOW_KEYS = TRANSACTION_OVERFLOW_NAMES.flatMap(name => [transactionChartSeriesKey(name, 'tps'), transactionCountKey(name, 'attempts')])

/** The interval folded transaction names past its cap into an overflow row: a name missing from it may still have run. */
export function intervalOverflowed(point: MetricsHistoryPoint): boolean {
  return OVERFLOW_KEYS.some(key => {
    const value = point[key]
    return typeof value === 'number' && Number.isFinite(value) && value > 0
  })
}

/**
 * A selected transaction's value in an interval, as the scoped timeline draws
 * it and its export summarises it: the recorded value; for a transaction
 * missing from an interval that names its transactions, a rate of 0 (it had
 * no attempts) and no response time or error rate (null); unknown (null) when
 * the interval folded names into an overflow row, since it may have run; and
 * undefined for samples that carry no transaction breakdown at all.
 */
export function scopedTransactionValue(point: MetricsHistoryPoint, key: string): number | null | undefined {
  const value = point[key]
  if (typeof value === 'number' && Number.isFinite(value)) return value
  if (value === null) return null
  if (point.transactionBreakdown !== 1 || point.resourceSampleOnly === 1 || point.isGapBoundary === 1) return undefined
  return key.endsWith(':tps') && !intervalOverflowed(point) ? 0 : null
}

function finite(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value)
}

/** An interval summary point: not a resource-only sample or a lost-interval marker. */
function isSummaryPoint(point: MetricsHistoryPoint): boolean {
  return point.resourceSampleOnly !== 1 && point.isGapBoundary !== 1
}

/** The run's intervals carry request counters (archives from before they were recorded have none). */
export function historyRecordsRequests(history: readonly MetricsHistoryPoint[]): boolean {
  return history.some(point => isSummaryPoint(point) && ((point.archiveRequests ?? 0) > 0 || (point.archiveRequestRate ?? 0) > 0))
}

/**
 * What the timeline's throughput and error rate count, following the page's
 * population: script transactions when the page collapses transactions, requests
 * under Requests (when the intervals carry request counters), and otherwise
 * every transaction row as recorded, automatic per-request rows included.
 */
export function timelineCountBasis(population: MetricPopulation, collapsingTransactions: boolean, history: readonly MetricsHistoryPoint[]): TimelineCountBasis {
  if (collapsingTransactions) return 'script'
  if (population === 'action' && historyRecordsRequests(history)) return 'requests'
  return 'recorded'
}

/**
 * The history with `tps` and `errorPct` counting what `basis` names (audit N9:
 * an archived interval's `tps` counts a request twice, once as its script
 * transaction and once as the automatic per-request row).
 *
 * - `script`: the summed per-transaction rate of `scriptTransactions`, and
 *   their errors over their attempts. An interval that names its transactions
 *   but none of these completed nothing of them: 0, and no error rate. An
 *   interval with a rate but no per-transaction breakdown cannot be split:
 *   null, never the mixed figure. A run with no per-transaction series at all
 *   has no script-only rate: every interval is null. An interval whose
 *   transaction names passed the per-window cap folded the rest into an
 *   overflow row ("[other]" from a distributed generator, "__other__" in the
 *   archive): a script transaction may be in it, so the interval is null too,
 *   marked `countBasisUnsplit` so the lane can say why. The rate is the
 *   script transactions' successes over the interval's window (rounded once),
 *   or their summed rates when the window or counts are not recorded.
 * - `requests`: the groups' summed request rate, and request errors over requests.
 * - `recorded`: unchanged.
 *
 * An interval whose rate is unknown (null) stays unknown, and resource-only
 * samples and lost-interval markers are left as they are.
 */
export function populationTimelineHistory(history: MetricsHistoryPoint[], basis: TimelineCountBasis, scriptTransactions: readonly string[] = []): MetricsHistoryPoint[] {
  if (basis === 'recorded' || history.length === 0) return history
  if (basis === 'requests') {
    if (!historyRecordsRequests(history)) return history
    return history.map(point => {
      if (!isSummaryPoint(point)) return point
      const known = finite(point.tps) && finite(point.archiveRequestRate)
      const requests = point.archiveRequests
      return {
        ...point,
        tps: known ? point.archiveRequestRate! : null,
        errorPct: known && finite(requests) && requests > 0 ? Math.min(100, (point.archiveRequestErrors ?? 0) / requests * 100) : null,
      }
    })
  }
  const names = [...new Set(scriptTransactions)]
  const tpsKeys = names.map(name => transactionChartSeriesKey(name, 'tps'))
  const attemptKeys = names.map(name => transactionCountKey(name, 'attempts'))
  const errorKeys = names.map(name => transactionCountKey(name, 'errors'))
  const anyBreakdown = history.some(point => isSummaryPoint(point) && tpsKeys.some(key => finite(point[key])))
  return history.map(point => {
    if (!isSummaryPoint(point)) return point
    if (!anyBreakdown || !finite(point.tps)) return { ...point, tps: null, errorPct: null }
    const split = point.transactionBreakdown === 1 || tpsKeys.some(key => finite(point[key]))
    if (!split) {
      // Nothing completed in the interval: none of it was a script transaction either.
      return point.tps === 0 ? { ...point, errorPct: null } : { ...point, tps: null, errorPct: null }
    }
    if (intervalOverflowed(point)) {
      return { ...point, tps: null, errorPct: null, countBasisUnsplit: 1 }
    }
    let summedRates = 0
    let countsComplete = true
    let attempts = 0
    let errors = 0
    tpsKeys.forEach((key, index) => {
      const rate = point[key]
      const tried = point[attemptKeys[index]]
      if (finite(rate)) {
        summedRates += rate
        if (!finite(tried)) countsComplete = false
      }
      if (!finite(tried)) return
      attempts += tried
      const failed = point[errorKeys[index]]
      if (finite(failed)) errors += failed
    })
    const window = point.sampleWindowSeconds
    const tps = countsComplete && finite(window) && window > 0 ? (attempts - errors) / window : summedRates
    return { ...point, tps: Math.round(tps * 1000) / 1000, errorPct: attempts > 0 ? Math.min(100, errors / attempts * 100) : null }
  })
}

/**
 * A baseline run's history on the current run's basis. A baseline that cannot
 * count it (no request counters, or no script-transaction series) has no
 * like-for-like rate: its throughput and error rate are null rather than the
 * figure as recorded.
 */
export function baselineTimelineHistory(history: MetricsHistoryPoint[], basis: TimelineCountBasis, scriptTransactions: readonly string[] = []): MetricsHistoryPoint[] {
  if (basis === 'requests' && !historyRecordsRequests(history)) {
    return history.map(point => isSummaryPoint(point) ? { ...point, tps: null, errorPct: null } : point)
  }
  return populationTimelineHistory(history, basis, scriptTransactions)
}
