import { TIMELINE_GRAPHS } from '../timelineGraphModel'
import { formatElapsed } from './timelineView'

/**
 * Lightweight, Stage-free summary of the view state captured when an analyst
 * clicks "Add to report" on a Run Results card. Keeps all lazy Stage chunks out
 * of the Run Results initial bundle while matching each block's actual scope
 * rules (reportScope, historyScope, unfilteredNote and block pickView).
 */

export interface CapturedViewFact {
  label: string
  value: string
  /** True when the block persists a valid zoomed absolute elapsed window (from < to). */
  zoomedWindow?: boolean
}

export interface CapturedViewFilterContext {
  populationLabel?: string
  /** Display names of the items selected in the Filters rail (empty = all items). */
  selectedItems?: readonly string[]
  /** Raw item keys selected in the Filters rail (when display names differ from raw keys). */
  selectedItemKeys?: readonly string[]
  vusersMin?: number
  vusersMax?: number
  groups?: readonly string[]
  /** Active timeline/filter window in ms from run start, when set on the page. */
  windowFromMs?: number
  windowToMs?: number
}

export interface CapturedViewSummary {
  items: CapturedViewFact[]
  /** Single-line summary suitable for curated finding evidence and screen readers. */
  summaryText: string
  hasZoomedWindow: boolean
}

const finite = (value: unknown): value is number => typeof value === 'number' && Number.isFinite(value)

const GRAPH_TITLE_BY_ID = new Map(TIMELINE_GRAPHS.map(graph => [graph.id, graph.title]))

const DEFAULT_TIMELINE_LANE_IDS = ['vusers', 'throughput', 'latency', 'errors']
const DEFAULT_INFRASTRUCTURE_LANE_IDS = ['cpu', 'memory', 'network', 'disk', 'gc']

const SCOREBOARD_SORT_LABELS: Record<string, string> = {
  name: 'Name',
  volume: 'Count',
  avg: 'Avg response time',
  p50: 'P50',
  p90: 'P90',
  p95: 'P95',
  p99: 'P99',
  errors: 'Errors',
  error: 'Error rate',
  result: 'Result',
}

const SCOREBOARD_RESULT_LABELS: Record<string, string> = {
  fail: 'Failed SLAs only',
  warn: 'Near-limit SLAs only',
  pass: 'Passing SLAs only',
  no_sla: 'Rows without an SLA only',
  not_timed: 'Not timed only',
  not_observed: 'Not observed only',
}

const LATENCY_MODE_LABELS: Record<string, string> = {
  histogram: 'Histogram',
  curve: 'Percentile curve',
  heatmap: 'Time-bucketed heatmap',
}

const EXEMPLAR_REASON_LABELS: Record<string, string> = {
  error: 'Errors',
  slowest_success: 'Slowest successful',
  near_median: 'Near median',
}

/**
 * Unfiltered whole-run cards: their snapshot ignores the Filters rail's slice,
 * selected items, VUsers range, groups and metric population.
 */
const UNFILTERED_WHOLE_RUN_CARDS = new Set([
  'card.setup',
  'card.targets',
  'card.root_cause',
  'card.system_under_test',
  'card.imported_dashboards',
  'card.iteration_replay',
  'card.llm',
  'card.browser',
  'card.browser_findings',
  'card.interaction_map',
  'card.journey_risk',
])

/** Cards whose block view directly persists a zoomed or steady-state window. */
const VIEW_WINDOW_CARDS = new Set([
  'card.timeline',
  'card.run_shape',
  'card.load_impact',
  'card.latency_distribution',
  'card.phases_timeline',
  'card.errors_timeline',
  'card.infrastructure_timeline',
  'card.exemplar_scatter',
])

/** Cards whose data is not partitioned by the page's metric population selector. */
const POPULATION_INDEPENDENT_CARDS = new Set([
  ...UNFILTERED_WHOLE_RUN_CARDS,
  'card.planned_observed_load',
  'card.resource_peaks',
  'card.infrastructure_timeline',
  'card.load_impact',
  'card.payload',
  'card.soap_breakdown',
  'card.error_patterns',
  'card.network_phases',
  'card.connection',
])

/**
 * Cards whose rows are NOT narrowed by the Filters rail's selectedItems (either
 * slice-only reportScope({ slice: true }), historyScope({ items: false }), or
 * whole-run). `card.group_breakdown` in `stages` mode also joins this set.
 */
const NO_SELECTED_ITEMS_CARDS = new Set([
  ...UNFILTERED_WHOLE_RUN_CARDS,
  'card.planned_observed_load',
  'card.scalability',
  'card.network_phases',
  'card.payload',
  'card.soap_breakdown',
  'card.resource_peaks',
  'card.time_anatomy',
  'card.load_impact',
  'card.phases_timeline',
  'card.infrastructure_timeline',
])

/**
 * Cards whose data is NOT narrowed by VUser group selection (`historyScope`
 * without `{ groups: true }`, or unfiltered whole-run cards).
 */
const NO_VUSER_GROUPS_CARDS = new Set([
  ...UNFILTERED_WHOLE_RUN_CARDS,
  'card.timeline',
  'card.run_shape',
  'card.phases_timeline',
  'card.errors_timeline',
  'card.infrastructure_timeline',
])

function formatList(values: readonly string[], maxShown = 5): string {
  const cleaned = values.map(value => value.trim()).filter(Boolean)
  if (cleaned.length <= maxShown) return cleaned.join(', ')
  return `${cleaned.slice(0, maxShown).join(', ')} (+${cleaned.length - maxShown} more)`
}

function formatWindowSpan(from?: number, to?: number): string {
  const start = formatElapsed(Math.max(0, Math.round(from ?? 0)))
  const end = finite(to) ? formatElapsed(Math.max(0, Math.round(to))) : 'run end'
  return `${start}–${end} elapsed`
}

/**
 * Whether raw [from, to] forms a valid non-empty window that `timelineViewToDefinition`
 * and `pkg/api/report_definition.go` accept (`0 <= from_ms < to_ms`, or open-ended `from`).
 */
function hasValidWindowBounds(from?: number, to?: number): boolean {
  const hasFrom = finite(from)
  const hasTo = finite(to)
  if (!hasFrom && !hasTo) return false
  const roundedFrom = Math.max(0, Math.round(from ?? 0))
  if (!hasTo) return true
  return roundedFrom < Math.round(to)
}

function formatVUsersRange(min?: number, max?: number): string {
  const hasMin = finite(min)
  const hasMax = finite(max)
  if (hasMin && hasMax) return `${min.toLocaleString('en-US')}–${max.toLocaleString('en-US')} VUsers`
  if (hasMin) return `≥ ${min.toLocaleString('en-US')} VUsers`
  if (hasMax) return `≤ ${max.toLocaleString('en-US')} VUsers`
  return ''
}

function stringList(raw: unknown): string[] {
  if (typeof raw === 'string' && raw.trim()) return [raw.trim()]
  if (!Array.isArray(raw)) return []
  return [...new Set(raw.filter((entry): entry is string => typeof entry === 'string' && entry.trim() !== '').map(entry => entry.trim()))]
}

export function describeCapturedView(
  block: string,
  rawView: object | undefined,
  filterContext?: CapturedViewFilterContext,
): CapturedViewSummary {
  const source = (rawView ?? {}) as Record<string, unknown>
  const items: CapturedViewFact[] = []
  let hasZoomedWindow = false
  const unfilteredWholeRun = UNFILTERED_WHOLE_RUN_CARDS.has(block)
  const isGroupStages = block === 'card.group_breakdown' && (source.mode === 'stages' || source.stage === true)

  if (filterContext?.populationLabel && !POPULATION_INDEPENDENT_CARDS.has(block)) {
    items.push({ label: 'Population', value: filterContext.populationLabel })
  }

  // 1. Time window
  if (VIEW_WINDOW_CARDS.has(block)) {
    if (source.steady === true) {
      items.push({ label: 'Time window', value: 'Steady state' })
    } else {
      const from = finite(source.from) ? source.from : undefined
      const to = finite(source.to) ? source.to : undefined
      if (hasValidWindowBounds(from, to)) {
        hasZoomedWindow = true
        items.push({ label: 'Time window', value: formatWindowSpan(from, to), zoomedWindow: true })
      } else {
        items.push({ label: 'Time window', value: 'Whole run' })
      }
    }
  } else if (
    !unfilteredWholeRun
    && block !== 'card.planned_observed_load'
    && hasValidWindowBounds(filterContext?.windowFromMs, filterContext?.windowToMs)
  ) {
    items.push({ label: 'Time window', value: `${formatWindowSpan(filterContext?.windowFromMs, filterContext?.windowToMs)} (page filter)` })
  } else {
    items.push({ label: 'Time window', value: 'Whole run' })
  }

  // 2. Visible chart lanes (timeline and infrastructure timeline; explicit `graphs: []` means `graphs=none`).
  if (block === 'card.timeline' || block === 'card.infrastructure_timeline') {
    const fallbackIds = block === 'card.infrastructure_timeline' ? DEFAULT_INFRASTRUCTURE_LANE_IDS : DEFAULT_TIMELINE_LANE_IDS
    if (Array.isArray(source.graphs)) {
      const rawGraphs = stringList(source.graphs)
      const labels = rawGraphs.map(id => GRAPH_TITLE_BY_ID.get(id) ?? id)
      items.push({ label: 'Visible lanes', value: labels.length > 0 ? formatList(labels, 6) : 'None' })
    } else {
      const labels = fallbackIds.map(id => GRAPH_TITLE_BY_ID.get(id) ?? id)
      items.push({ label: 'Visible lanes', value: formatList(labels, 6) })
    }
  }

  // 3. Card-specific display modes
  if (block === 'card.kpi_scorecard') {
    const mode = source.mode ?? source.kpiMode
    items.push({
      label: 'Breakdown',
      value: mode === 'group' ? 'By group' : mode === 'transaction' ? 'By transaction' : 'Overall',
    })
  } else if (block === 'card.group_breakdown') {
    items.push({ label: 'Breakdown mode', value: isGroupStages ? 'By load stage' : 'By workload group' })
  } else if (block === 'card.latency_distribution') {
    const mode = typeof source.mode === 'string' ? LATENCY_MODE_LABELS[source.mode] : undefined
    items.push({ label: 'Chart mode', value: mode ?? 'Histogram' })
  } else if (block === 'card.scalability') {
    items.push({ label: 'Display mode', value: source.mode === 'table' ? 'Table' : 'Scalability chart' })
  } else if (block === 'card.exemplars') {
    const archived = source.source === 'archived'
    items.push({
      label: 'Event source',
      value: archived ? 'Trace exemplars (archived events view falls back to exemplars)' : 'Trace exemplars',
    })
  }

  // 4. Selected transactions / actions
  const displayByKey = new Map<string, string>()
  if (filterContext?.selectedItemKeys && filterContext?.selectedItems) {
    const pairCount = Math.min(filterContext.selectedItemKeys.length, filterContext.selectedItems.length)
    for (let index = 0; index < pairCount; index += 1) {
      const key = filterContext.selectedItemKeys[index]?.trim()
      const display = filterContext.selectedItems[index]?.trim()
      if (key && display) displayByKey.set(key, display)
    }
  }
  const displayItem = (key: string): string => displayByKey.get(key) ?? key

  const allowedKeys = filterContext?.selectedItemKeys?.length
    ? new Set(filterContext.selectedItemKeys)
    : filterContext?.selectedItems?.length
      ? new Set(filterContext.selectedItems)
      : null

  if (block === 'card.anatomy_stack' || block === 'card.time_anatomy') {
    const rawSelected = typeof source.selected === 'string' && source.selected.trim() ? source.selected.trim() : ''
    const selected = rawSelected && (!allowedKeys || allowedKeys.has(rawSelected)) ? rawSelected : ''
    if (selected) {
      items.push({ label: 'Focused item', value: displayItem(selected) })
    }
    if (block === 'card.anatomy_stack' && filterContext?.selectedItems?.length) {
      items.push({ label: 'Selected items', value: formatList(filterContext.selectedItems) })
    }
  } else if (block === 'card.exemplars') {
    const rawOneName = typeof source.name === 'string' && source.name.trim() ? source.name.trim() : ''
    const oneName = rawOneName && (!allowedKeys || allowedKeys.has(rawOneName)) ? rawOneName : ''
    const names = stringList(source.names)
    const tx = stringList(source.tx)
    if (oneName) {
      items.push({ label: 'Filtered item', value: displayItem(oneName) })
    } else if (filterContext?.selectedItems?.length) {
      items.push({ label: 'Selected items', value: formatList(filterContext.selectedItems) })
    } else if (names.length > 0 || tx.length > 0) {
      items.push({ label: 'Selected items', value: formatList((names.length > 0 ? names : tx).map(displayItem)) })
    } else {
      items.push({ label: 'Item scope', value: 'All items' })
    }
  } else if (block === 'card.exemplar_scatter') {
    const rawOneName = typeof source.name === 'string' && source.name.trim() ? source.name.trim() : ''
    const names = stringList(source.names)
    if (rawOneName) {
      items.push({ label: 'Filtered item', value: displayItem(rawOneName) })
    } else if (names.length > 0) {
      items.push({ label: 'Selected items', value: formatList(names.map(displayItem)) })
    } else {
      items.push({ label: 'Item scope', value: 'All items' })
    }
  } else if (!NO_SELECTED_ITEMS_CARDS.has(block) && !isGroupStages) {
    const tx = stringList(source.tx)
    const selected = filterContext?.selectedItems?.length ? filterContext.selectedItems : tx.map(displayItem)
    if (selected.length > 0) {
      items.push({ label: 'Selected items', value: formatList(selected) })
    }
  }

  // 5. Sort & status/reason filters
  if (block === 'card.sla_scoreboard') {
    const sort = source.sort as { key?: unknown; dir?: unknown } | undefined
    if (sort && typeof sort.key === 'string' && SCOREBOARD_SORT_LABELS[sort.key]) {
      const dir = sort.dir === 'asc' ? 'ascending' : 'descending'
      items.push({ label: 'Sort order', value: `${SCOREBOARD_SORT_LABELS[sort.key]} (${dir})` })
    }
    if (typeof source.result === 'string' && SCOREBOARD_RESULT_LABELS[source.result]) {
      items.push({ label: 'SLA filter', value: SCOREBOARD_RESULT_LABELS[source.result] })
    }
  } else if (block === 'card.exemplars') {
    if (typeof source.reason === 'string' && EXEMPLAR_REASON_LABELS[source.reason]) {
      items.push({ label: 'Sample reason', value: EXEMPLAR_REASON_LABELS[source.reason] })
    }
    items.push({ label: 'Sort order', value: source.sort === 'time' ? 'Chronological' : 'Slowest first' })
  }

  // 6. Active VUsers / group filters from the Filters rail
  if (!unfilteredWholeRun) {
    const vusers = formatVUsersRange(filterContext?.vusersMin, filterContext?.vusersMax)
    if (vusers) items.push({ label: 'Load filter', value: vusers })
    if (!NO_VUSER_GROUPS_CARDS.has(block) && filterContext?.groups?.length) {
      items.push({ label: 'VUser groups', value: formatList(filterContext.groups) })
    }
  }

  const summaryText = items.map(item => `${item.label}: ${item.value}`).join(' · ')
  return { items, summaryText, hasZoomedWindow }
}
