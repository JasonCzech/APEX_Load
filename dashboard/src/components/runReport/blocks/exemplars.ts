import type { LinkedExemplar } from '../../../types/rca'
import { reportTime, reportTimeZone } from '../metricVocabulary'
import { MISSING_VALUE } from '../reportPresentation'
import { formatMs } from '../runReportModel'
import { groupsPhrase, isoWindowPhrase, selectionPhrase, vusersPhrase } from './filterScope'
import { DRILLDOWN_ROW_CAP, finishSnapshot, snapshotFact, snapshotTable, type StageSnapshotOptions } from './stageCapture'
import type { BlockContext, BlockSnapshot, ReportBlock, ReportBlockView } from './types'

/**
 * The Events card's trace exemplars (card.exemplars). Its view is the card's
 * own filters: the transaction (`name`, a definition's `transactions`), why
 * the sample was kept (`reason`, a definition's `filter`), and, as the page
 * held them, the order (`sort`) and the source the card showed (`source`);
 * the catalog keeps neither of those two in a definition. The Filters rail
 * narrows the list as the page does: its selected items (when the card names
 * none of them), VUsers range, groups and the zoom window (ctx.filters). The
 * "All archived events" source is the archive's drill-down and is not
 * captured: a block added from it says so. The table is the first 50
 * exemplars, the card's own first page.
 */
export interface ExemplarsBlockView {
  name?: string
  reason?: ExemplarReason
  sort?: ExemplarsSort
  /** The source the card showed when it was added; 'archived' is not captured. */
  source?: 'exemplars' | 'archived'
}

/** Why the archive kept an exemplar, as the card's reason filter offers them. */
export const EXEMPLAR_REASONS = ['error', 'slowest_success', 'near_median'] as const
export type ExemplarReason = typeof EXEMPLAR_REASONS[number]
type ExemplarsSort = 'duration_desc' | 'time'

const reasonText = (reason: string) => reason.replace(/_/g, ' ')

export function pickExemplarsView(raw: object | undefined): ExemplarsBlockView {
  const source = (raw ?? {}) as Record<string, unknown>
  const view: ExemplarsBlockView = {}
  if (typeof source.name === 'string' && source.name.trim() !== '') view.name = source.name
  if (EXEMPLAR_REASONS.includes(source.reason as ExemplarReason)) view.reason = source.reason as ExemplarReason
  // The card's default order is the block's default: only another is kept.
  if (source.sort === 'time') view.sort = 'time'
  if (source.source === 'exemplars' || source.source === 'archived') view.source = source.source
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

/** The card's query for a view: its own filters narrowed by the Filters rail, as ArchiveExemplarBrowser asks. */
export function exemplarsQuery(ctx: BlockContext, view: ExemplarsBlockView) {
  const filters = ctx.filters
  const scoped = filters?.selected ?? []
  // A name outside the rail's selection is dropped, as the card drops it.
  const name = view.name && (!scoped.length || scoped.includes(view.name)) ? view.name : undefined
  return {
    name,
    names: !name && scoped.length ? [...scoped] : undefined,
    population: ctx.population === 'unknown' ? undefined : ctx.population,
    reason: view.reason,
    sort: view.sort ?? 'duration_desc' as ExemplarsSort,
    from: filters?.eventWindow?.from,
    to: filters?.eventWindow?.to,
    vusers_min: filters?.vusersMin,
    vusers_max: filters?.vusersMax,
    vuser_group: filters?.groups.length ? [...filters.groups] : undefined,
  }
}

export async function snapshotExemplars(ctx: BlockContext, view: ExemplarsBlockView, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  const get = ctx.api?.getTestArchiveExemplars
  if (!get) throw new Error('the exemplars cannot be loaded here')
  const query = exemplarsQuery(ctx, view)
  const narrowing = [isoWindowPhrase(ctx, query.from, query.to), vusersPhrase(query.vusers_min, query.vusers_max), groupsPhrase(query.vuser_group)]
  const filters = [
    // "Whole run" only when nothing in the Filters rail narrows the list.
    narrowing.some(Boolean) || query.names ? '' : 'Whole run',
    narrowing[0],
    query.name ? `Transaction: ${ctx.filters?.displayName(query.name) || query.name}` : query.names ? selectionPhrase(ctx, query.names) : 'All transactions / actions',
    ...narrowing.slice(1),
    view.reason ? `Why picked: ${reasonText(view.reason)}` : '',
  ]
  const scope = (count: string) => [...filters, count].filter(Boolean).join(' · ')
  const notes: string[] = []
  if (view.source === 'archived') notes.push('The Events card was showing all archived events, which a report does not capture; this block lists the trace exemplars for the same Filters rail scope instead.')
  if (view.name && !query.name) notes.push(`The Events filter named ${view.name}, which is outside the Filters rail's selection; as on the page, the list covers the selection.`)
  let result
  try {
    result = await get(ctx.testId, { ...query, limit: DRILLDOWN_ROW_CAP, offset: 0 }, { signal: options.signal })
  } catch (reason) {
    if ((reason as { status?: number } | null)?.status === 404) return finishSnapshot({ scope: scope(''), facts: [snapshotFact('Trace exemplars', 'Trace exemplars were not captured for this run.')], notes })
    throw reason
  }
  const items = result.exemplars ?? []
  const total = result.total ?? items.length
  const capturedCount = ctx.report?.manifest?.exemplar_count
  if (result.capture_truncated || ctx.report?.manifest?.exemplars_truncated) {
    notes.push(capturedCount
      ? `Capture cap reached: the archive kept ${capturedCount.toLocaleString('en-US')} exemplars and dropped the rest.`
      : 'Capture cap reached: the archive dropped exemplars beyond its cap.')
  }
  if (!items.length) {
    return finishSnapshot({ scope: scope(''), facts: [snapshotFact('Trace exemplars', 'No trace exemplars matched this filter.')], notes })
  }
  const order = query.sort === 'time' ? 'in time order' : 'slowest first (errors first when there are any)'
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
    { caption: `Trace exemplars, ${order}`, maxRows: DRILLDOWN_ROW_CAP },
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
