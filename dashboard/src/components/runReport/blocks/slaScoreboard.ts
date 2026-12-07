import { REPORT_SLA_STATUS_VOCABULARY } from '../../../types/generated/reportBlockCatalog'
import { percentileQualityDescription } from '../../../utils/percentileQuality'
import { formatMetric, metricLabel, SLA_SCOREBOARD_LABEL } from '../metricVocabulary'
import { MISSING_VALUE } from '../reportPresentation'
import { REPORT_SCOREBOARD_RESULTS, REPORT_SCOREBOARD_SORT_KEYS, type ReportScoreboardResult, type ReportScoreboardSortKey, type ReportViewState } from '../reportViewState'
import { formatMsValue, formatNumber } from '../runReportModel'
import { buildScoreboardItems, DEFAULT_SCOREBOARD_SORT, effectiveScoreboardSortKey, groupScoreboardRows, orderScoreboardItems, scoreboardGroupList, type ScoreboardItem } from '../slaScoreboardModel'
import { otherRequestsLabel, shortAutomaticName } from '../transactionCollapseModel'
import { clipText } from './snapshotText'
import { REPORT_LIMITS, type BlockContext, type BlockSnapshot, type ReportBlock, type ReportBlockView, type SnapshotTable } from './types'

/**
 * The SLA scoreboard block (card.sla_scoreboard): its view is the page's
 * scoreboard view state (PT1.13's `sort` and `result`), which a definition
 * holds as `sort` and `filter`.
 */
export type SlaScoreboardBlockView = Pick<ReportViewState, 'sort' | 'result'>

type StatusKind = (typeof REPORT_SLA_STATUS_VOCABULARY)[number]['kind']

/** A status's words, from the generated catalog (the server's vocabulary), not the component. */
export function catalogStatusText(kind: StatusKind, detail: { nearLimitPct?: number; errorRate?: boolean } = {}): string {
  const entry = REPORT_SLA_STATUS_VOCABULARY.find(status => status.kind === kind) ?? REPORT_SLA_STATUS_VOCABULARY[REPORT_SLA_STATUS_VOCABULARY.length - 1]
  if (entry.kind === 'warn' && typeof detail.nearLimitPct === 'number' && Number.isFinite(detail.nearLimitPct)) {
    return entry.variants.near_limit_pct.replace('{pct}', String(Math.round(detail.nearLimitPct)))
  }
  if (entry.kind === 'fail' && detail.errorRate) return entry.variants.error_rate
  return entry.label
}

/** A row's status as the catalog words it ("Pass — near limit (94%)", "Fail — error rate"). */
export function scoreboardStatusText(row: ScoreboardItem): string {
  const limit = row.has_sla ? row.sla_ms : undefined
  const nearLimitPct = row.status !== 'warn' ? undefined
    : typeof row.limit_pct === 'number' ? row.limit_pct
      : limit && limit > 0 && row.p95_ms && row.p95_ms > 0 ? row.p95_ms / limit * 100 : undefined
  return catalogStatusText(row.status, { nearLimitPct, errorRate: row.status === 'fail' && /error rate/i.test(row.result ?? '') })
}

const SORT_LABELS: Record<ReportScoreboardSortKey, string> = {
  name: 'name',
  volume: 'count',
  avg: 'avg response time',
  p50: 'P50',
  p90: 'P90',
  p95: 'P95',
  p99: 'P99',
  errors: 'errors',
  error: 'error rate',
  result: 'result',
}

export function pickSlaScoreboardView(raw: object | undefined): SlaScoreboardBlockView {
  const source = (raw ?? {}) as Record<string, unknown>
  const view: SlaScoreboardBlockView = {}
  const sort = source.sort as { key?: unknown; dir?: unknown } | undefined
  if (sort && REPORT_SCOREBOARD_SORT_KEYS.includes(sort.key as ReportScoreboardSortKey) && (sort.dir === 'asc' || sort.dir === 'desc')) {
    view.sort = { key: sort.key as ReportScoreboardSortKey, dir: sort.dir }
  }
  if (REPORT_SCOREBOARD_RESULTS.includes(source.result as ReportScoreboardResult)) view.result = source.result as ReportScoreboardResult
  return view
}

export function slaScoreboardViewToDefinition(view: SlaScoreboardBlockView): ReportBlockView | undefined {
  const out: ReportBlockView = {}
  if (view.sort) out.sort = { key: view.sort.key, dir: view.sort.dir }
  if (view.result) out.filter = view.result
  return Object.keys(out).length ? out : undefined
}

export function slaScoreboardViewFromDefinition(view: ReportBlockView | undefined): SlaScoreboardBlockView {
  return pickSlaScoreboardView({ sort: view?.sort, result: view?.filter })
}

function percentile(row: { percentile_quality?: string }, value: number | undefined, observed: boolean): string {
  if (!observed || value === undefined || value === null) return MISSING_VALUE
  return `${percentileQualityDescription(row.percentile_quality) ? '≈ ' : ''}${formatMsValue(value)}`
}

/**
 * The columns a report page has room for: the page's name, count, average,
 * P95, P99, limit, error rate and result (P50, P90, min, max and the error
 * count stay in the run's CSV export).
 */
const TABLE_COLUMNS = (action: boolean) => [
  { label: action ? 'Action' : 'Transaction' },
  { label: metricLabel('count', 'column'), numeric: true },
  { label: metricLabel('avgResponseTime', 'column'), numeric: true },
  { label: metricLabel('p95', 'column'), numeric: true },
  { label: metricLabel('p99', 'column'), numeric: true },
  { label: 'SLA (ms)', numeric: true },
  { label: metricLabel('errorRate', 'column'), numeric: true },
  { label: 'Result' },
]
const COLUMN_COUNT = TABLE_COLUMNS(false).length

function itemCells(row: ScoreboardItem, name: string): string[] {
  const observed = row.status !== 'not_observed'
  const target = row.response_time_sla_ms ?? (row.has_sla ? row.sla_ms : undefined)
  return [
    name,
    formatNumber(row.volume, 0),
    observed ? formatMsValue(row.avg_ms) : MISSING_VALUE,
    percentile(row, row.p95_ms, observed),
    percentile(row, row.p99_ms, observed),
    target !== undefined ? formatMsValue(target) : MISSING_VALUE,
    observed ? formatMetric('errorRate', row.error_pct, false) : MISSING_VALUE,
    scoreboardStatusText(row),
  ]
}

/** A group header as a table row: its name and size in the first cell. */
function headerCells(text: string): string[] {
  return [text, ...Array.from({ length: COLUMN_COUNT - 1 }, () => '')]
}

/** The operation an automatic name starts with ("InquireDispatchWorkOrderList" of "InquireDispatchWorkOrderList_POST_https_…"). */
function operationOf(name: string): string {
  const at = name.search(/_(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)_/i)
  return at > 0 ? name.slice(0, at) : ''
}

/**
 * Each row's name as the table prints it: the page's short form, and where
 * two rows would read the same ("POST …/Services_co" twice), what tells them
 * apart: the row's group, else the operation its full name starts with.
 */
function tableNames(rows: readonly ScoreboardItem[]): Map<ScoreboardItem, string> {
  const shortOf = (row: ScoreboardItem) => row.display_name ?? row.name
  const counts = new Map<string, number>()
  for (const row of rows) counts.set(shortOf(row), (counts.get(shortOf(row)) ?? 0) + 1)
  return new Map(rows.map(row => {
    const short = shortOf(row)
    if ((counts.get(short) ?? 0) < 2 || short === row.name) return [row, short]
    const suffix = row.group_name || operationOf(row.name)
    return [row, suffix ? `${short} · ${suffix}` : row.name]
  }))
}

/** A row and the one request nested beneath it, with the page's short names. */
function rowCells(row: ScoreboardItem, names: Map<ScoreboardItem, string>): string[][] {
  const out = [itemCells(row, names.get(row) ?? row.display_name ?? row.name)]
  if (row.nested) {
    const nested = row.nested.stats
    out.push(itemCells({
      ...(row.nestedRow ?? { name: row.nested.name, has_sla: false, result_kind: 'no_sla', result: '', status: 'no_sla' as const, sla_ms: 0, error_pct: 0 }),
      name: row.nested.name,
      volume: nested.transactions,
      avg_ms: nested.avg_response_ms,
      p95_ms: nested.p95_ms ?? 0,
      p99_ms: nested.p99_ms,
      percentile_quality: nested.percentile_quality,
      errors: nested.errors,
      error_pct: nested.error_pct,
    }, `↳ ${shortAutomaticName(row.nested.name)}`))
  }
  return out
}

const countLabel = (count: number, one: string, many: string) => `${count.toLocaleString('en-US')} ${count === 1 ? one : many}`

/** The scoreboard's rows as the page lists them: filtered, in its order, other requests last, each nested request beneath its transaction. */
export function slaScoreboardTable(ctx: BlockContext, view: SlaScoreboardBlockView): { table?: SnapshotTable; shown: number; total: number; truncated: number } {
  const items = buildScoreboardItems({ ...ctx.scoreboard, population: ctx.population })
  const order = { sort: view.sort ?? DEFAULT_SCOREBOARD_SORT, result: view.result ?? 'all' as const, population: ctx.population }
  const matching = orderScoreboardItems(items, order)
  const main = matching.filter(row => !row.other)
  const other = matching.filter(row => row.other)
  const action = ctx.population === 'action'
  const rows: string[][] = []
  // The page's grouping and order (PT2.8), every group open: a group's rows
  // under its header, ordered by the group's own figures.
  const entries = groupScoreboardRows(main, scoreboardGroupList(ctx.scoreboard.groups, ctx.population), {
    sortKey: effectiveScoreboardSortKey(order),
    sortDir: order.sort.dir,
    filtering: order.result !== 'all' && !action,
    isOpen: () => true,
  })
  const names = tableNames([...entries.flatMap(entry => entry.kind === 'row' ? [entry.row] : []), ...other])
  // A table row cannot be marked as a header, so group rows say what they are.
  for (const entry of entries) {
    if (entry.kind === 'group-header') rows.push(headerCells(`Group: ${entry.group.label} · ${countLabel(entry.rows, 'transaction', 'transactions')}`))
    else rows.push(...rowCells(entry.row, names))
  }
  // Automatic per-request rows not shown beneath a transaction, last, as on the page.
  if (other.length) {
    rows.push(headerCells(`Group: ${otherRequestsLabel(items.filter(row => row.other).length)} · ${countLabel(other.length, 'shown', 'shown')}`))
    for (const row of other) rows.push(...rowCells(row, names))
  }
  const total = items.filter(row => !row.other).length
  const kept = rows.slice(0, REPORT_LIMITS.tableRows).map(cells => cells.map(cell => clipText(cell, REPORT_LIMITS.cellBytes)))
  if (!kept.length) return { shown: main.length, total, truncated: 0 }
  return {
    table: {
      // The block's own heading names the scoreboard; only the action summary needs saying.
      ...(action ? { caption: 'Request / action summary' } : {}),
      columns: TABLE_COLUMNS(action),
      rows: kept,
    },
    shown: main.length,
    total,
    truncated: rows.length - kept.length,
  }
}

export async function snapshotSlaScoreboard(ctx: BlockContext, view: SlaScoreboardBlockView): Promise<Omit<BlockSnapshot, 'ref'>> {
  const { table, shown, total, truncated } = slaScoreboardTable(ctx, view)
  const action = ctx.population === 'action'
  const noun = action ? 'requests / actions' : 'transactions'
  const sort = view.sort ?? DEFAULT_SCOREBOARD_SORT
  const sortKey = effectiveScoreboardSortKey({ sort, population: ctx.population })
  const filtered = !action && view.result ? `${catalogStatusText(view.result)} only, ` : ''
  const scope = `${filtered}${shown.toLocaleString('en-US')} of ${total.toLocaleString('en-US')} ${noun} · sorted by ${SORT_LABELS[sortKey]}, ${sort.dir === 'asc' ? 'ascending' : 'descending'} · ${ctx.populationLabel}`
  const notes: string[] = []
  if (truncated > 0) notes.push(`The first ${REPORT_LIMITS.tableRows} rows are shown; ${truncated.toLocaleString('en-US')} more are in the run's CSV export.`)
  if (table?.rows.some(row => row.some(cell => cell.startsWith('≈ ')))) notes.push('≈ marks an approximate percentile.')
  if (!table) notes.push(`No ${noun} match this view.`)
  return {
    scope: clipText(scope, REPORT_LIMITS.scopeBytes),
    captured_at: new Date().toISOString(),
    tables: table ? [table] : [],
    // A scoreboard the filter empties still says so, as a fact.
    facts: table ? [] : [{ label: SLA_SCOREBOARD_LABEL, value: `No ${noun} match this view`, tone: 'neutral' }],
    notes,
  }
}

export const slaScoreboardBlock: ReportBlock<SlaScoreboardBlockView> = {
  id: 'card.sla_scoreboard',
  defaultView: {},
  pickView: pickSlaScoreboardView,
  toDefinitionView: view => slaScoreboardViewToDefinition(view),
  fromDefinitionView: slaScoreboardViewFromDefinition,
  available: ctx => Boolean(ctx.report),
  snapshot: (ctx, view) => snapshotSlaScoreboard(ctx, view),
}
