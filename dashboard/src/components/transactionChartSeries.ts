import type { MetricsHistoryPoint } from '../types'

export type TransactionChartMetric =
  | 'tps'
  | 'avgMs'
  | 'errorPct'
  | 'p50'
  | 'p90'
  | 'p95'
  | 'p99'
  | 'slaEligible'
  | 'slaMissed'
  | 'slaMissPct'

// Archive interval summaries are compacted to this cardinality. Keep the UI on
// the same bound so malformed or forward-version payloads cannot create an
// unbounded number of Recharts series.
export const MAX_TRANSACTION_CHART_SERIES = 512

const TRANSACTION_SERIES_PREFIX = 'transaction:'
const TRANSACTION_SERIES_METRICS: TransactionChartMetric[] = [
  'tps',
  'avgMs',
  'errorPct',
  'p50',
  'p90',
  'p95',
  'p99',
  'slaEligible',
  'slaMissed',
  'slaMissPct',
]
const TRANSACTION_SERIES_COLORS = [
  'var(--chart-1)',
  'var(--chart-2)',
  'var(--chart-3)',
  'var(--chart-4)',
  'var(--chart-5)',
  'var(--chart-6)',
] as const
// These patterns intentionally differ from the group-series patterns so a
// reused finite-palette color does not make a transaction and group identical.
const TRANSACTION_SERIES_DASH_PATTERNS = ['10 3', '4 2 1 2', '7 2 2 2', '1 2', '12 3 2 3'] as const

// Transaction names are encoded because imported and recorded actions may
// contain punctuation that would otherwise collide with group-derived keys.
export function transactionChartSeriesKey(name: string, metric: TransactionChartMetric) {
  return `${TRANSACTION_SERIES_PREFIX}${encodeURIComponent(name)}:${metric}`
}

// One group's rate of a transaction, kept beside the run-wide series so a
// group's row in the Transactions table averages its own rate. The prefix
// keeps it out of the transaction charts.
export function groupTransactionTpsSeriesKey(group: string, transaction: string) {
  return `group-transaction:${encodeURIComponent(group)}:${encodeURIComponent(transaction)}:tps`
}

/**
 * A transaction's attempts, errors or attempts that were not timed in one
 * archived interval, kept so a subset of transactions (the script ones) can
 * have its own error rate and average. The prefix keeps it out of the
 * transaction charts.
 */
export function transactionCountKey(name: string, count: 'attempts' | 'errors' | 'notTimed') {
  return `transaction-count:${encodeURIComponent(name)}:${count}`
}

export function transactionChartSeriesName(key: string): string | undefined {
  if (!key.startsWith(TRANSACTION_SERIES_PREFIX)) return undefined
  const metric = TRANSACTION_SERIES_METRICS.find(candidate => key.endsWith(`:${candidate}`))
  if (!metric) return undefined
  const encodedName = key.slice(TRANSACTION_SERIES_PREFIX.length, -(metric.length + 1))
  if (!encodedName) return undefined
  try {
    return decodeURIComponent(encodedName)
  } catch {
    return undefined
  }
}

export function isTransactionChartSeriesKey(key: string) {
  return transactionChartSeriesName(key) !== undefined
}

export function isTransactionSlaCountKey(key: string): boolean {
  if (key === 'slaEligible' || key === 'slaMissed') return true
  return (key.endsWith(':slaEligible') || key.endsWith(':slaMissed'))
    && transactionChartSeriesName(key) !== undefined
}

export function computeSlaMissPct(eligible: unknown, missed: unknown): number | undefined {
  if (
    typeof eligible !== 'number'
    || !Number.isFinite(eligible)
    || typeof missed !== 'number'
    || !Number.isFinite(missed)
    || eligible <= 0
  ) {
    return undefined
  }
  return (Math.max(0, Math.min(missed, eligible)) / eligible) * 100
}

export function roundedSlaMissPct(eligible: unknown, missed: unknown): number | undefined {
  const pct = computeSlaMissPct(eligible, missed)
  return pct === undefined ? undefined : Math.round(pct * 100) / 100
}

/**
 * Derives fleet (`slaMissPct`) and per-transaction (`transaction:*:slaMissPct`)
 * miss percentages strictly from their paired (`slaEligible`, `slaMissed`)
 * counts. Zero-eligible windows produce `undefined` (a plot gap), never 0.
 */
export function deriveSlaMissPercentages(
  points: ReadonlyArray<MetricsHistoryPoint>,
): MetricsHistoryPoint[] {
  if (points.length === 0) return points as MetricsHistoryPoint[]
  let changed = false
  const mapped = points.map(point => {
    if (point.isGapBoundary || point.resourceSampleOnly === 1) {
      return point
    }
    let next: MetricsHistoryPoint | undefined
    const ensureCopy = () => {
      if (!next) next = { ...point }
      return next
    }
    const fleetPct = roundedSlaMissPct(point.slaEligible, point.slaMissed)
    if (fleetPct !== undefined && point.slaMissPct !== fleetPct) {
      ensureCopy().slaMissPct = fleetPct
    } else if (fleetPct === undefined && point.slaMissPct !== undefined) {
      delete ensureCopy().slaMissPct
    }
    for (const key of Object.keys(point)) {
      if (!key.startsWith(TRANSACTION_SERIES_PREFIX)) continue
      if (key.endsWith(':slaMissPct')) {
        const txName = transactionChartSeriesName(key)
        if (txName === undefined) continue
        const eligible = point[transactionChartSeriesKey(txName, 'slaEligible')]
        const missed = point[transactionChartSeriesKey(txName, 'slaMissed')]
        if (roundedSlaMissPct(eligible, missed) === undefined) {
          delete ensureCopy()[key]
        }
        continue
      }
      if (!key.endsWith(':slaEligible')) continue
      const txName = transactionChartSeriesName(key)
      if (txName === undefined) continue
      const missedKey = transactionChartSeriesKey(txName, 'slaMissed')
      const pctKey = transactionChartSeriesKey(txName, 'slaMissPct')
      const txPct = roundedSlaMissPct(point[key], point[missedKey])
      if (txPct !== undefined && point[pctKey] !== txPct) {
        ensureCopy()[pctKey] = txPct
      } else if (txPct === undefined && point[pctKey] !== undefined) {
        delete ensureCopy()[pctKey]
      }
    }
    if (next) changed = true
    return next ?? point
  })
  return changed ? mapped : (points as MetricsHistoryPoint[])
}

function stableTransactionNameHash(name: string) {
  let hash = 2166136261
  for (let index = 0; index < name.length; index += 1) {
    hash ^= name.charCodeAt(index)
    hash = Math.imul(hash, 16777619)
  }
  return hash >>> 0
}

export function transactionChartSeriesPresentation(name: string) {
  const hash = stableTransactionNameHash(name)
  return {
    color: TRANSACTION_SERIES_COLORS[hash % TRANSACTION_SERIES_COLORS.length],
    strokeDasharray: TRANSACTION_SERIES_DASH_PATTERNS[Math.floor(hash / TRANSACTION_SERIES_COLORS.length) % TRANSACTION_SERIES_DASH_PATTERNS.length],
  }
}

const FLEET_SLA_KEYS = ['slaEligible', 'slaMissed', 'slaMissPct'] as const

export function omitTransactionChartSeries(point: MetricsHistoryPoint): MetricsHistoryPoint {
  const transactionKeys = Object.keys(point).filter(key => key.startsWith(TRANSACTION_SERIES_PREFIX))
  const hasFleetSla = FLEET_SLA_KEYS.some(key => key in point)
  if (transactionKeys.length === 0 && !hasFleetSla) return point

  const scopedPoint = { ...point }
  transactionKeys.forEach(key => {
    delete scopedPoint[key]
  })
  FLEET_SLA_KEYS.forEach(key => {
    delete scopedPoint[key]
  })
  return scopedPoint
}

// transactionChartSeriesNames lists the transactions present in the data. Pass a
// metric to list only the transactions that actually reported it — percentile
// graphs must not advertise a line for a transaction whose source (e.g. an
// archived interval summary) carries no percentiles.
export function transactionChartSeriesNames(
  data: ReadonlyArray<MetricsHistoryPoint>,
  metric?: TransactionChartMetric,
) {
  const names = new Set<string>()
  data.forEach(point => {
    Object.keys(point).forEach(key => {
      if (metric !== undefined) {
        if (!key.endsWith(`:${metric}`)) return
        const value = point[key]
        if (typeof value !== 'number' || !Number.isFinite(value)) return
      } else if (isTransactionSlaCountKey(key)) {
        return
      }
      const name = transactionChartSeriesName(key)
      if (name !== undefined) names.add(name)
    })
  })
  return Array.from(names)
    .sort((left, right) => left.localeCompare(right))
    .slice(0, MAX_TRANSACTION_CHART_SERIES)
}
