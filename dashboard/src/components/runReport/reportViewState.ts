import { REPORT_VIEW_QUERY_KEYS } from '../../appRouting'
import { MAX_TIMELINE_GRAPHS, MAX_TIMELINE_TRANSACTIONS, TIMELINE_GRAPHS } from './timelineGraphModel'

/**
 * What a viewer has chosen to look at on the Run Results page, beyond the
 * section: the state a reload or a copied link has to reproduce. It travels as
 * optional query keys on `#/report/<id>`:
 *
 * | Key      | Meaning                                           | Omitted            |
 * |----------|---------------------------------------------------|--------------------|
 * | `graphs` | timeline graph ids, comma-separated, at most six  | the default graphs |
 * | `tx`     | transaction names, comma-separated, at most 12    | none               |
 * | `txonly` | `1`: the timeline shows selected transactions only | whole run          |
 * | `from`, `to` | zoom window, milliseconds from run start      | whole run          |
 * | `vmin`, `vmax` | active VUsers filter bounds                 | full VUsers range  |
 * | `sort`   | SLA scoreboard sort, `key:dir`                    | `result:desc`      |
 * | `result` | SLA scoreboard result filter                      | all results        |
 * | `stage`  | `1`: results by load stage                        | by group           |
 *
 * The routing layer (appRouting) carries these keys as an opaque query, the
 * way it carries the Results list's filters; this module gives them their
 * types and drops what it does not recognise.
 */
export interface ReportViewState {
  /** Timeline graphs in catalog order. Omitted: the defaults. Empty: none. */
  graphs?: string[]
  /** Transactions selected on the timeline. */
  tx?: string[]
  /** The timeline shows the selected transactions only. */
  txOnly?: boolean
  /** Zoom window start and end, in milliseconds from run start. */
  from?: number
  to?: number
  /** Active VUsers filter bounds across selected items' scenario groups. */
  vusersMin?: number
  vusersMax?: number
  /** SLA scoreboard sort. Omitted: result, descending. */
  sort?: ReportScoreboardSort
  /** SLA scoreboard result filter. Omitted: all results. */
  result?: ReportScoreboardResult
  /** Results by load stage rather than by group. */
  stage?: boolean
  /** KPI scorecard breakdown mode ('overall' when omitted). */
  kpiMode?: 'group' | 'transaction'
}

/** The SLA scoreboard's sortable columns and result filters (TransactionSlaScoreboard). */
export const REPORT_SCOREBOARD_SORT_KEYS = ['name', 'volume', 'avg', 'p50', 'p90', 'p95', 'p99', 'errors', 'error', 'result'] as const
/** The SLA status kinds (metricVocabulary's SlaStatusKind); a link's older `na` reads as `no_sla`. */
export const REPORT_SCOREBOARD_RESULTS = ['fail', 'warn', 'pass', 'not_timed', 'not_observed', 'no_sla'] as const
export type ReportScoreboardSortKey = typeof REPORT_SCOREBOARD_SORT_KEYS[number]
export type ReportScoreboardResult = typeof REPORT_SCOREBOARD_RESULTS[number]
export interface ReportScoreboardSort { key: ReportScoreboardSortKey; dir: 'asc' | 'desc' }

/** The most a copied link spends on transaction names, as they are written in the URL. */
export const MAX_TRANSACTION_QUERY_CHARS = 1500

/** `graphs` value for a timeline with every graph removed, which is not the default set. */
const NO_GRAPHS = 'none'

const GRAPH_IDS = TIMELINE_GRAPHS.map(graph => graph.id)
const OFFSET = /^-?\d{1,12}$/
const VUSER_BOUND = /^\d{1,7}$/

// A name is written as itself, except for the separator and the escape character.
const escapeName = (name: string) => name.replace(/%/g, '%25').replace(/,/g, '%2C')
function unescapeName(text: string): string {
  try {
    return decodeURIComponent(text)
  } catch {
    return text
  }
}

function transactionNames(names: readonly string[]): string[] {
  const kept: string[] = []
  let length = 0
  for (const name of new Set(names)) {
    if (!name) continue
    if (kept.length >= MAX_TIMELINE_TRANSACTIONS) break
    // Count what the address will hold, separator included.
    length += encodeURIComponent(escapeName(name)).length + (kept.length ? 3 : 0)
    if (length > MAX_TRANSACTION_QUERY_CHARS) break
    kept.push(name)
  }
  return kept
}

/**
 * How many of these transactions an address carries: the first twelve, or
 * fewer when their names are longer than MAX_TRANSACTION_QUERY_CHARS allows.
 * The page still shows every one that is selected.
 */
export function linkedTransactionCount(names: readonly string[] | undefined): number {
  return transactionNames(names || []).length
}

/** Reads the view state out of a query string. Unknown keys, ids and values are dropped. */
export function parseReportViewState(query: string | undefined | null): ReportViewState {
  const params = new URLSearchParams(query || '')
  const state: ReportViewState = {}

  const graphs = params.get('graphs')
  if (graphs === NO_GRAPHS) state.graphs = []
  else if (graphs) {
    const requested = new Set(graphs.split(','))
    const known = GRAPH_IDS.filter(id => requested.has(id)).slice(0, MAX_TIMELINE_GRAPHS)
    if (known.length) state.graphs = known
  }

  const tx = transactionNames((params.get('tx') || '').split(',').map(unescapeName))
  if (tx.length) state.tx = tx
  if (params.get('txonly') === '1') state.txOnly = true

  const from = params.get('from') || ''
  const to = params.get('to') || ''
  const window = { ...(OFFSET.test(from) ? { from: Number(from) } : {}), ...(OFFSET.test(to) ? { to: Number(to) } : {}) }
  if (window.from === undefined || window.to === undefined || window.from <= window.to) Object.assign(state, window)

  const rawVMin = params.get('vmin') || ''
  const rawVMax = params.get('vmax') || ''
  const parsedVMin = VUSER_BOUND.test(rawVMin) ? Number(rawVMin) : undefined
  const parsedVMax = VUSER_BOUND.test(rawVMax) ? Number(rawVMax) : undefined
  if (parsedVMin !== undefined && parsedVMax !== undefined && parsedVMin > parsedVMax) {
    state.vusersMin = parsedVMax
    state.vusersMax = parsedVMin
  } else {
    if (parsedVMin !== undefined) state.vusersMin = parsedVMin
    if (parsedVMax !== undefined) state.vusersMax = parsedVMax
  }

  const [key, dir] = (params.get('sort') || '').split(':')
  if (REPORT_SCOREBOARD_SORT_KEYS.includes(key as ReportScoreboardSortKey) && (dir === 'asc' || dir === 'desc') && !(key === 'result' && dir === 'desc')) {
    state.sort = { key: key as ReportScoreboardSortKey, dir }
  }
  const result = params.get('result') === 'na' ? 'no_sla' : params.get('result')
  if (REPORT_SCOREBOARD_RESULTS.includes(result as ReportScoreboardResult)) state.result = result as ReportScoreboardResult
  if (params.get('stage') === '1') state.stage = true
  const kpiMode = params.get('kpimode')
  if (kpiMode === 'group' || kpiMode === 'transaction') state.kpiMode = kpiMode
  return state
}

/** Writes the view state as a query string; defaults are left out, so the default view is ''. */
export function reportViewQuery(state: ReportViewState | undefined | null): string {
  const params = new URLSearchParams()
  if (!state) return ''
  if (state.graphs) {
    const chosen = new Set(state.graphs)
    const known = GRAPH_IDS.filter(id => chosen.has(id)).slice(0, MAX_TIMELINE_GRAPHS)
    params.set('graphs', known.length ? known.join(',') : NO_GRAPHS)
  }
  const tx = transactionNames(state.tx || [])
  if (tx.length) params.set('tx', tx.map(escapeName).join(','))
  if (state.txOnly) params.set('txonly', '1')
  const offset = (value: number | undefined) => typeof value === 'number' && Number.isFinite(value) ? String(Math.round(value)) : ''
  if (offset(state.from)) params.set('from', offset(state.from))
  if (offset(state.to)) params.set('to', offset(state.to))
  const vuserBound = (value: number | undefined) => (typeof value === 'number' && Number.isFinite(value) && value >= 0 ? String(Math.round(value)) : '')
  if (vuserBound(state.vusersMin)) params.set('vmin', vuserBound(state.vusersMin))
  if (vuserBound(state.vusersMax)) params.set('vmax', vuserBound(state.vusersMax))
  if (state.sort && !(state.sort.key === 'result' && state.sort.dir === 'desc')) params.set('sort', `${state.sort.key}:${state.sort.dir}`)
  if (state.result) params.set('result', state.result)
  if (state.stage) params.set('stage', '1')
  if (state.kpiMode === 'group' || state.kpiMode === 'transaction') params.set('kpimode', state.kpiMode)
  return params.toString()
}

/**
 * A report address with its view-state keys replaced by this state's, every
 * other key kept. "Copy link" uses it so the link matches the page even while
 * a zoom drag is still on its way to the address bar.
 */
export function reportLinkWithViewState(href: string, state: ReportViewState): string {
  const hashAt = href.indexOf('#')
  if (hashAt < 0) return href
  const [path, query = ''] = href.slice(hashAt).split('?')
  const params = new URLSearchParams(query)
  for (const key of REPORT_VIEW_QUERY_KEYS) params.delete(key)
  for (const [key, value] of new URLSearchParams(reportViewQuery(state))) params.set(key, value)
  const next = params.toString()
  return `${href.slice(0, hashAt)}${path}${next ? `?${next}` : ''}`
}
