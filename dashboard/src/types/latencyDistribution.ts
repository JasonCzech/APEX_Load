/**
 * GET /api/v1/tests/{id}/archive/latency-distribution (Go
 * ArchiveLatencyDistribution, pkg/api/archive_latency_distribution.go): one
 * scope's latency distribution over a time window, in milliseconds.
 */
export type LatencyDistributionQuality = 'sketch' | 'digest' | 'rows' | 'scalar'

export interface LatencyHistogramSeries {
  name: string
  group?: string
  is_other?: boolean
  count: number
  errors?: number
  over_sla_count?: number
  /** In count, not in counts: attempts without a response time. */
  not_timed?: number
  p50_ms?: number
  p95_ms?: number
  p99_ms?: number
  counts: number[]
}

export interface LatencyHistogram {
  /** len(edges_ms) === len(counts) + 1, log-spaced. */
  edges_ms: number[]
  counts: number[]
  /** Per-transaction / action breakdown across the same bins; sums to counts per bin. */
  series?: LatencyHistogramSeries[]
}

export interface LatencyDistributionItemMeta {
  name: string
  displayName: string
  groups?: readonly string[]
  color?: string
  slaMs?: number
}

export interface LatencyPercentilePoint {
  /** The percentile, 0-100. */
  p: number
  ms: number
}

export interface LatencyHeatmap {
  /** RFC 3339; len === columns + 1. */
  time_edges: string[]
  /** len === rows + 1, log-spaced. */
  latency_edges_ms: number[]
  /** counts[column][row]. */
  counts: number[][]
}

export interface ArchiveLatencyDistribution {
  population: string
  name?: string
  group?: string
  from?: string | null
  to?: string | null
  count: number
  errors: number
  over_sla_count?: number
  /** In count, in no distribution: attempts without a response time (an iPad step whose screen was already there). */
  not_timed?: number
  intervals: number
  quality: LatencyDistributionQuality | string
  incomplete?: boolean
  /** The report's sample count for the same scope (whole run only). */
  expected_count?: number
  /** count as a percentage of expected_count, when expected_count is known. */
  coverage_pct?: number
  /** Set when the script population could not be told apart from automatic request rows; the distribution is then empty. */
  unavailable_reason?: string
  /** Omitted when only scalar percentiles were recorded. */
  histogram?: LatencyHistogram | null
  /** Null from an archive with nothing in the window. */
  percentile_curve: LatencyPercentilePoint[] | null
  heatmap?: LatencyHeatmap | null
}

/** Query of the latency distribution route; from and to are RFC 3339. */
export interface ArchiveLatencyDistributionQuery {
  population?: string
  name?: string
  names?: readonly string[]
  group?: string
  from?: string
  to?: string
  vusers_min?: number
  vusers_max?: number
  vuser_group?: readonly string[]
  buckets?: number
  sla_ms?: number
}
