import type { RunArchiveReport } from '../../../types'
import type { JsonSuccessResponseBody } from '../../../types/generated/openapi'

type ArchiveReportBody = NonNullable<JsonSuccessResponseBody<'handleGetRunArchiveReport', '200'>>

/**
 * report.scalability as the server computes it (PT2.5): one point per load
 * stage, the knee and the SLA crossing. Nothing about the knee is computed on
 * the client.
 */
export type RunArchiveScalability = NonNullable<ArchiveReportBody['scalability']>
export type RunArchiveScalabilityPoint = NonNullable<RunArchiveScalability['points']>[number]

/** The server's basis when script rows could not be told apart per group: every recorded row counts. */
export const THROUGHPUT_BASIS_ALL_ROWS = 'transactions'

export interface ScalabilityPoint {
  stageIndex: number
  vusers: number
  throughput: number
  /** Null when the stage had no percentile (the server sends 0 with no group). */
  p95: number | null
  p95Group?: string
  partial: boolean
  rampDown: boolean
}

/** The report's scalability, when the server sent one. */
export function reportScalability(report: RunArchiveReport | null | undefined): RunArchiveScalability | undefined {
  const value = (report as (RunArchiveReport & { scalability?: RunArchiveScalability | null }) | null | undefined)?.scalability
  return value && Array.isArray(value.points) ? value : undefined
}

function finite(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value)
}

/** Points with a VUser count and throughput, in the server's stage order. */
export function scalabilityPoints(scalability: RunArchiveScalability | null | undefined): ScalabilityPoint[] {
  return (scalability?.points ?? []).flatMap((point, index) => {
    if (!finite(point.vusers) || !finite(point.throughput)) return []
    const noPercentile = !finite(point.p95_ms) || (point.p95_ms === 0 && !point.p95_group)
    return [{
      stageIndex: finite(point.stage_index) ? point.stage_index : index,
      vusers: point.vusers,
      throughput: point.throughput,
      p95: noPercentile ? null : point.p95_ms!,
      p95Group: point.p95_group || undefined,
      partial: Boolean(point.partial),
      rampDown: Boolean(point.ramp_down),
    }]
  })
}

export interface ScalabilityMark {
  kind: 'knee' | 'sla'
  vusers: number
  label: string
  /** The knee's marginal throughput against the marginal throughput before it. */
  detail?: string
}

function perVUser(value: number): string {
  return `${value.toLocaleString(undefined, { maximumFractionDigits: 2 })}/s per added VUser`
}

/** "Knee between M and N VUsers" ("at N" in older archives) and "SLA crossed at N VUsers", as the server found them. */
export function scalabilityMarks(scalability: RunArchiveScalability): ScalabilityMark[] {
  const marks: ScalabilityMark[] = []
  const knee = scalability.knee_at_vusers
  const good = scalability.knee_last_good_vusers
  const crossed = scalability.sla_crossed_at_vusers
  if (finite(knee)) {
    const gained = scalability.knee_marginal_throughput
    const before = scalability.median_marginal_throughput
    marks.push({
      kind: 'knee',
      vusers: knee,
      label: finite(good) ? `Knee between ${good.toLocaleString()} and ${knee.toLocaleString()} VUsers` : `Knee at ${knee.toLocaleString()} VUsers`,
      detail: finite(gained) && finite(before) ? `Throughput gained ${perVUser(gained)} ${finite(good) ? 'past it' : 'there'}, against ${perVUser(before)} before it.` : undefined,
    })
  }
  if (finite(crossed)) marks.push({ kind: 'sla', vusers: crossed, label: `SLA crossed at ${crossed.toLocaleString()} VUsers` })
  return marks
}

/** The card's note under the curve: the throughput basis, partial and ramp-down stages, and P95 gaps. */
export function scalabilityNote(points: readonly ScalabilityPoint[], basis: string | undefined): string | undefined {
  const parts: string[] = []
  if (basis === THROUGHPUT_BASIS_ALL_ROWS) parts.push('Throughput counts all recorded rows: script transactions could not be told apart per group.')
  if (points.some(point => point.partial)) parts.push('Hollow markers are partial stages: they did not run their full duration and do not count toward the knee.')
  if (points.some(point => point.rampDown)) parts.push('Ramp-down stages are drawn as a separate dotted series and do not count toward the knee or the SLA crossing.')
  if (points.some(point => point.p95 === null)) parts.push('Stages with no percentile leave a gap in the P95 line.')
  return parts.length ? parts.join(' ') : undefined
}
