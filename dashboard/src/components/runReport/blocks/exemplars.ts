import type { LinkedExemplar } from '../../../types/rca'
import { reportTime, reportTimeZone } from '../metricVocabulary'
import { MISSING_VALUE } from '../reportPresentation'
import { formatMs } from '../runReportModel'
import { DRILLDOWN_ROW_CAP, finishSnapshot, snapshotFact, snapshotTable, type StageSnapshotOptions } from './stageCapture'
import type { BlockContext, BlockSnapshot, ReportBlock, ReportBlockView } from './types'

/**
 * The Events card's trace exemplars (card.exemplars). Its view is the card's
 * own filters: the transaction (`name`, a definition's `transactions`) and
 * why the sample was kept (`reason`, a definition's `filter`). The catalog
 * gives the card neither a window nor a sort, so a captured block lists the
 * whole run slowest first, the card's default order; the "All archived
 * events" source is the archive's drill-down and is not captured. The table
 * is the first 50 exemplars, the card's own first page.
 */
export interface ExemplarsBlockView {
  name?: string
  reason?: ExemplarReason
}

/** Why the archive kept an exemplar, as the card's reason filter offers them. */
export const EXEMPLAR_REASONS = ['error', 'slowest_success', 'near_median'] as const
export type ExemplarReason = typeof EXEMPLAR_REASONS[number]

const reasonText = (reason: string) => reason.replace(/_/g, ' ')

export function pickExemplarsView(raw: object | undefined): ExemplarsBlockView {
  const source = (raw ?? {}) as Record<string, unknown>
  const view: ExemplarsBlockView = {}
  if (typeof source.name === 'string' && source.name.trim() !== '') view.name = source.name
  if (EXEMPLAR_REASONS.includes(source.reason as ExemplarReason)) view.reason = source.reason as ExemplarReason
  return view
}

export function exemplarsViewToDefinition(view: ExemplarsBlockView): ReportBlockView | undefined {
  const out: ReportBlockView = {}
  if (view.reason) out.filter = view.reason
  if (view.name) out.transactions = [view.name]
  return Object.keys(out).length ? out : undefined
}

export function exemplarsViewFromDefinition(view: ReportBlockView | undefined): ExemplarsBlockView {
  const names = (view?.transactions ?? []).filter(name => typeof name === 'string' && name.trim() !== '')
  return pickExemplarsView({ name: names.length === 1 ? names[0] : undefined, reason: view?.filter })
}

/** The card's Status cell. */
function statusText(item: LinkedExemplar): string {
  return item.success ? (item.status_code ? `${item.status_code}` : 'OK') : (item.error_class || (item.status_code ? `${item.status_code}` : '') || 'Error')
}

export async function snapshotExemplars(ctx: BlockContext, view: ExemplarsBlockView, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  const get = ctx.api?.getTestArchiveExemplars
  if (!get) throw new Error('the exemplars cannot be loaded here')
  const filters = [view.name ? `Transaction: ${view.name}` : 'All transactions / actions', view.reason ? `Why picked: ${reasonText(view.reason)}` : '']
  const scope = (count: string) => ['Whole run', ...filters.filter(Boolean), count].filter(Boolean).join(' · ')
  let result
  try {
    result = await get(ctx.testId, {
      name: view.name,
      population: ctx.population === 'unknown' ? undefined : ctx.population,
      reason: view.reason,
      sort: 'duration_desc',
      limit: DRILLDOWN_ROW_CAP,
      offset: 0,
    }, { signal: options.signal })
  } catch (reason) {
    if ((reason as { status?: number } | null)?.status === 404) return finishSnapshot({ scope: scope(''), facts: [snapshotFact('Trace exemplars', 'Trace exemplars were not captured for this run.')] })
    throw reason
  }
  const items = result.exemplars ?? []
  const total = result.total ?? items.length
  const notes: string[] = []
  const capturedCount = ctx.report?.manifest?.exemplar_count
  if (result.capture_truncated || ctx.report?.manifest?.exemplars_truncated) {
    notes.push(capturedCount
      ? `Capture cap reached: the archive kept ${capturedCount.toLocaleString('en-US')} exemplars and dropped the rest.`
      : 'Capture cap reached: the archive dropped exemplars beyond its cap.')
  }
  if (!items.length) {
    return finishSnapshot({ scope: scope(''), facts: [snapshotFact('Trace exemplars', 'No trace exemplars matched this filter.')], notes })
  }
  const { table, truncated } = snapshotTable(
    [{ label: 'Timestamp' }, { label: 'Name' }, { label: 'Group' }, { label: 'Duration (ms)', numeric: true }, { label: 'Status' }, { label: 'Why picked' }, { label: 'Trace ID' }],
    items.map(item => [
      reportTime(item.timestamp, 'cell', { fallback: item.timestamp || MISSING_VALUE, timeZone: ctx.timeZone }),
      item.name,
      item.group || MISSING_VALUE,
      formatMs(item.duration_ms),
      statusText(item),
      reasonText(item.reason),
      item.trace_id,
    ]),
    { caption: 'Trace exemplars, slowest first (errors first when there are any)', maxRows: DRILLDOWN_ROW_CAP },
  )
  const shown = items.length - truncated
  notes.push(`Times in ${reportTimeZone(items[0].timestamp, ctx.timeZone)}.`)
  const count = total > shown
    ? `first ${shown.toLocaleString('en-US')} of ${total.toLocaleString('en-US')} exemplars`
    : `${shown.toLocaleString('en-US')} ${shown === 1 ? 'exemplar' : 'exemplars'}`
  return finishSnapshot({ scope: scope(count), tables: [table], notes })
}

export const exemplarsBlock: ReportBlock<ExemplarsBlockView> = {
  id: 'card.exemplars',
  defaultView: {},
  pickView: pickExemplarsView,
  toDefinitionView: view => exemplarsViewToDefinition(view),
  fromDefinitionView: exemplarsViewFromDefinition,
  available: ctx => Boolean(ctx.report),
  snapshot: (ctx, view, _host, options) => snapshotExemplars(ctx, view, options),
}
