import type { RunArchiveReport } from '../../types'
import type { JsonSuccessResponseBody } from '../../types/generated/openapi'

type ArchiveReportBody = NonNullable<JsonSuccessResponseBody<'handleGetRunArchiveReport', '200'>>

/** One host and port the run called (PT2.16), as the server derived it from the recorded request targets. */
export type ReportTarget = NonNullable<ArchiveReportBody['targets']>[number]

/** The server's row that sums the targets past its cap of 20. */
export const OTHER_TARGETS = '(other)'

/** The report's targets, busiest first as the server sent them; none for an archive from before PT2.16. */
export function reportTargets(report: RunArchiveReport | null | undefined): ReportTarget[] {
  const targets = (report as (RunArchiveReport & { targets?: ReportTarget[] | null }) | null | undefined)?.targets
  return Array.isArray(targets) ? targets.filter(target => typeof target?.host === 'string' && target.host !== '') : []
}

/** "host:port", or the host alone when no port was recorded (the summed "other" row has none). */
export function targetLabel(target: Pick<ReportTarget, 'host' | 'port'>): string {
  return typeof target.port === 'number' && target.port > 0 ? `${target.host}:${target.port}` : target.host
}

/**
 * The header's environment fact: the named environment when the run recorded
 * one, otherwise the first target it called. Undefined when neither is known.
 */
export function headerEnvironment(report: RunArchiveReport | null | undefined): { label: 'Environment' | 'Target'; value: string } | undefined {
  const environment = report?.change_attribution?.environment?.trim()
  if (environment) return { label: 'Environment', value: environment }
  const first = reportTargets(report).find(target => target.host !== OTHER_TARGETS)
  return first ? { label: 'Target', value: targetLabel(first) } : undefined
}
