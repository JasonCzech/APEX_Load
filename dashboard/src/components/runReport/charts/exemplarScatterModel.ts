import type { LinkedExemplar } from '../../../types/rca'

/** The most exemplars the scatter plots. */
export const EXEMPLAR_SCATTER_CAP = 2000
/** The exemplar route's largest page (pkg/api maxArchivePageLimit). */
export const EXEMPLAR_PAGE_LIMIT = 1000
/** Transactions coloured apart; with more in scope every point takes one colour. */
export const EXEMPLAR_COLOUR_LIMIT = 6

export type ExemplarShape = 'cross' | 'circle' | 'square' | 'diamond'

export interface ScatterPoint {
  key: string
  traceId: string
  name: string
  reason: string
  durationMs: number
  /** Epoch ms of the sample. */
  t: number
  exemplar: LinkedExemplar
}

/** Exemplars with a readable time and duration, slowest first. */
export function scatterPoints(exemplars: readonly LinkedExemplar[]): ScatterPoint[] {
  const points: ScatterPoint[] = []
  exemplars.forEach((exemplar, index) => {
    const t = Date.parse(exemplar.timestamp)
    if (!Number.isFinite(t) || !Number.isFinite(exemplar.duration_ms) || exemplar.duration_ms < 0) return
    points.push({ key: `${exemplar.trace_id}:${exemplar.span_id ?? ''}:${index}`, traceId: exemplar.trace_id, name: exemplar.name, reason: exemplar.reason, durationMs: exemplar.duration_ms, t, exemplar })
  })
  return points.sort((left, right) => right.durationMs - left.durationMs || left.t - right.t)
}

/** Marker shape by why the archive kept the sample. */
export function reasonShape(reason: string): ExemplarShape {
  switch (reason) {
    case 'error': return 'cross'
    case 'slowest_success': return 'circle'
    case 'near_median': return 'square'
    default: return 'diamond'
  }
}

export function reasonLabel(reason: string): string {
  switch (reason) {
    case 'error': return 'Error'
    case 'slowest_success': return 'Slowest'
    case 'near_median': return 'Near median'
    default: return reason ? reason.replace(/_/g, ' ') : 'Other'
  }
}

/** A colour per transaction when no more than six are in scope; null otherwise. */
export function transactionColours(points: readonly ScatterPoint[]): Map<string, string> | null {
  const names = [...new Set(points.map(point => point.name))].sort((left, right) => left.localeCompare(right))
  if (names.length === 0 || names.length > EXEMPLAR_COLOUR_LIMIT) return null
  return new Map(names.map((name, index) => [name, `var(--chart-${index + 1})`]))
}

/** The SVG path of a marker centred on (x, y). */
export function markerPath(shape: ExemplarShape, x: number, y: number, size = 4): string {
  const r = (value: number) => Math.round(value * 10) / 10
  switch (shape) {
    case 'cross': return `M${r(x - size)} ${r(y - size)}L${r(x + size)} ${r(y + size)}M${r(x - size)} ${r(y + size)}L${r(x + size)} ${r(y - size)}`
    case 'square': return `M${r(x - size * 0.85)} ${r(y - size * 0.85)}h${r(size * 1.7)}v${r(size * 1.7)}h${r(-size * 1.7)}Z`
    case 'diamond': return `M${r(x)} ${r(y - size)}L${r(x + size)} ${r(y)}L${r(x)} ${r(y + size)}L${r(x - size)} ${r(y)}Z`
    default: return `M${r(x - size)} ${r(y)}a${size} ${size} 0 1 0 ${size * 2} 0a${size} ${size} 0 1 0 ${-size * 2} 0`
  }
}

/** The point nearest (px, py) within radius pixels, if any. */
export function nearestPoint<T>(points: readonly T[], px: number, py: number, position: (point: T) => readonly [number, number], radius = 10): T | undefined {
  let best: T | undefined
  let bestDistance = radius * radius
  for (const point of points) {
    const [x, y] = position(point)
    const distance = (x - px) ** 2 + (y - py) ** 2
    if (distance <= bestDistance) { best = point; bestDistance = distance }
  }
  return best
}

export function exemplarSampleKey(
  exemplar: Pick<LinkedExemplar, 'trace_id' | 'span_id' | 'timestamp' | 'name'>,
): string {
  return `${exemplar.trace_id}\u0000${exemplar.span_id ?? ''}\u0000${exemplar.timestamp}\u0000${exemplar.name}`
}

export function matchesSelectedExemplar(
  candidate: Pick<LinkedExemplar, 'trace_id' | 'span_id' | 'timestamp' | 'name'>,
  selectedExemplar?: Pick<LinkedExemplar, 'trace_id' | 'span_id' | 'timestamp' | 'name'> | null,
  selectedTraceId?: string,
): boolean {
  if (selectedExemplar) {
    return exemplarSampleKey(candidate) === exemplarSampleKey(selectedExemplar)
  }
  return Boolean(selectedTraceId && candidate.trace_id === selectedTraceId)
}
