import type { RunArchiveActionStats, RunArchiveReport } from '../../../types'
import type { ArchiveLatencyDistribution, ArchiveLatencyDistributionQuery, LatencyDistributionItemMeta } from '../../../types/latencyDistribution'
import { buildEffectiveSlaPoliciesByGroup, resolveArchiveProvenanceConfig } from '../../testExecutionChartModel'
import type { LatencyDistributionView } from '../charts/LatencyDistribution'
import {
  coverageText,
  latencyNotTimedText,
  latencyTimedCount,
  hasMixedSlaTargets,
  heatmapColumns,
  LATENCY_MARKED_PERCENTILES,
  latencyViews,
  percentileAt,
  resolveLatencyDistributionItemSlaMs,
  resolveLatencyDistributionScopeSlaMs,
  type LatencyDistributionSlaInput,
} from '../charts/latencyDistributionModel'
import { formatElapsed, formatMetric } from '../metricVocabulary'
import { lookupCaseInsensitive } from '../runReportScopeModel'
import { groupsFor, listNames, scopeOrigin, vusersPhrase, windowLead } from './filterScope'
import type { FigureLegendItem } from './captureFigure'
import { captureStageFigures, finishSnapshot, snapshotFact, snapshotTable, truncationNote, waitForStageCharts, type StageSnapshotOptions } from './stageCapture'
import { throwIfAborted } from './stageWait'
import type { BlockContext, BlockSnapshot, ReportBlock, ReportBlockView, SnapshotTable } from './types'
import { pickWindowView, resolveWindow, windowFromDefinition, windowToDefinition, type WindowView } from './verdictPerformanceWindow'

/**
 * The latency distribution block (card.latency_distribution). Its view is
 * the card's chosen `mode` (histogram, percentile curve or over time), the
 * page's zoom `window`, and the items selected in the Filters rail
 * (`transactions`: one names the card's item, more merge them, as the page
 * asks for them). The VUsers range and the selection's groups are the page's
 * (ctx.filters), as the page hands them to the card.
 */
export interface LatencyDistributionBlockView extends WindowView {
  mode?: LatencyDistributionView
  /** The Filters rail's selected items (the page's `tx`); none is every item. */
  tx?: string[]
}

const MODES: readonly LatencyDistributionView[] = ['histogram', 'curve', 'heatmap']
const TITLE = 'Latency distribution'
const ms = (value: number | undefined) => formatMetric('p95', value)

/** Names as a list: an array, or the one name an older view held as a string. */
function nameList(raw: unknown): string[] {
  const list = typeof raw === 'string' ? [raw] : Array.isArray(raw) ? raw : []
  return [...new Set(list.filter((name): name is string => typeof name === 'string' && name !== ''))]
}

export function pickLatencyDistributionView(raw: object | undefined): LatencyDistributionBlockView {
  const source = (raw ?? {}) as Record<string, unknown>
  const view: LatencyDistributionBlockView = pickWindowView(raw)
  if (MODES.includes(source.mode as LatencyDistributionView)) view.mode = source.mode as LatencyDistributionView
  // As the page: one selected item names the card's item; more merge them.
  const tx = nameList(source.tx)
  if (tx.length) view.tx = tx
  return view
}

export function latencyDistributionViewToDefinition(view: LatencyDistributionBlockView, ctx?: BlockContext): ReportBlockView | undefined {
  const out: ReportBlockView = {}
  if (view.mode) out.mode = view.mode
  const window = windowToDefinition(view, ctx?.history, ctx?.startedAt)
  if (window) out.window = window
  if (view.tx?.length) out.transactions = [...view.tx]
  return Object.keys(out).length ? out : undefined
}

export function latencyDistributionViewFromDefinition(view: ReportBlockView | undefined): LatencyDistributionBlockView {
  const out: LatencyDistributionBlockView = windowFromDefinition(view)
  if (MODES.includes(view?.mode as LatencyDistributionView)) out.mode = view!.mode as LatencyDistributionView
  const tx = nameList(view?.transactions)
  if (tx.length) out.tx = tx
  return out
}

export interface LatencyDistributionScope {
  population: string
  name?: string
  names?: readonly string[]
  from?: string
  to?: string
  vusersMin?: number
  vusersMax?: number
  vuserGroups?: readonly string[]
  /** The P95 limit the card marks: the one item's own SLA, else the run's goal. */
  slaMs?: number
  /**
   * The card's per-series names, groups, colours and SLAs (the page's
   * distributionItemsMeta): the block's items, else every item the rail
   * lists, in that order. Undefined outside the page.
   */
  itemsMeta?: readonly LatencyDistributionItemMeta[]
  /** "Latency distribution for: Checkout · VUsers 10–50", as the card's caption. */
  subject: string
  windowLabel: string
  notes: string[]
}

/**
 * The scope the card is drawn for, as the page hands it over: the page's
 * population, the selected items (one by name, more merged), the window
 * (eventWindow: ms from the run start as RFC 3339), and the Filters rail's
 * VUsers range and groups.
 */
export function isAutoRequestFromReport(
  report: Pick<RunArchiveReport, 'by_transaction' | 'by_request'> | null | undefined,
  actionsStats: Record<string, RunArchiveActionStats> | undefined,
  name: string,
): boolean {
  const stats = lookupCaseInsensitive(report?.by_transaction, name) ?? lookupCaseInsensitive(actionsStats, name)
  if (stats?.origin === 'auto_request' || stats?.origin === 'automatic_request') return true
  if (stats?.origin) return false
  return Boolean(lookupCaseInsensitive(report?.by_request, name))
}

/** Resolved SLA source inputs shared across Report Builder blocks (card + timeline stage). */
export function resolveBlockSlaSources(ctx: BlockContext, isItemScoped: boolean) {
  const filters = ctx.filters
  const sourceReport = ctx.unfilteredReport ?? ctx.report
  const hasExplicitScopedSla = ctx.unfilteredReport === undefined && ctx.slaResults !== undefined
  const isSourceIntervalScoped = Boolean(sourceReport?.interval_scope || (ctx.unfilteredReport === undefined && isItemScoped))
  const effectiveSlaResults = hasExplicitScopedSla
    ? ctx.slaResults
    : isSourceIntervalScoped
      ? sourceReport?.transaction_response_time_sla_results
      : sourceReport?.transaction_response_time_sla_results?.length
        ? sourceReport.transaction_response_time_sla_results
        : sourceReport?.manifest?.transaction_response_time_sla_results
  const { goalConfig: provenanceGoalConfig, groups: provenanceGroups } = resolveArchiveProvenanceConfig(
    sourceReport?.manifest,
    ctx.test?.groups,
  )
  const effectiveGoalConfig = ctx.goalConfig ?? provenanceGoalConfig
  const effectivePolicies = ctx.slaPoliciesByGroup ?? buildEffectiveSlaPoliciesByGroup(provenanceGroups, effectiveGoalConfig)
  const isAutoRequest = (name: string) =>
    Boolean(filters?.isAutoRequest?.(name)) || isAutoRequestFromReport(sourceReport, ctx.scoreboard.actionsStats, name)
  return {
    sourceReport,
    effectiveGoalConfig,
    effectivePolicies,
    effectiveSlaResults,
    isAutoRequest,
    slaRows: sourceReport?.sla_rows,
  }
}

function buildBlockSlaInput(ctx: BlockContext, tx: readonly string[]): LatencyDistributionSlaInput {
  const filters = ctx.filters
  const activeGroups = groupsFor(filters, tx)
  const sources = resolveBlockSlaSources(ctx, tx.length > 0)
  return {
    selectedNames: tx,
    allNames: filters?.all,
    groupsOf: filters ? name => filters.groupsOf([name]) : undefined,
    activeGroups,
    isAutoRequest: sources.isAutoRequest,
    slaPoliciesByGroup: sources.effectivePolicies,
    slaResults: sources.effectiveSlaResults,
    slaRows: sources.slaRows,
    goalConfig: sources.effectiveGoalConfig,
    population: ctx.distributionPopulation ?? ctx.population,
  }
}

export function latencyDistributionScope(ctx: BlockContext, view: LatencyDistributionBlockView): LatencyDistributionScope {
  const window = resolveWindow(view, ctx.history, ctx.startedAt)
  const notes = [...window.notes]
  const tx = view.tx ?? []
  // The page's eventWindow counts from its scope origin (the unfiltered archive's first sample when the run start is unknown).
  const origin = scopeOrigin(ctx) ?? window.origin
  const iso = (offset: number | undefined) => origin !== undefined && offset !== undefined ? new Date(origin + offset).toISOString() : undefined
  const filters = ctx.filters
  const groups = groupsFor(filters, tx)
  const all = ctx.population === 'action' ? 'All requests' : 'All transactions'
  const item = tx.length === 1 ? (filters?.displayName(tx[0]) || tx[0]) : tx.length > 1 ? `${tx.length.toLocaleString('en-US')} selected items` : all
  const vusers = vusersPhrase(filters?.vusersMin, filters?.vusersMax)
  const slaInput = buildBlockSlaInput(ctx, tx)
  return {
    population: ctx.distributionPopulation ?? ctx.population,
    name: tx.length === 1 ? tx[0] : undefined,
    names: tx.length > 1 ? tx : undefined,
    from: iso(window.from),
    to: iso(window.to),
    vusersMin: filters?.vusersMin,
    vusersMax: filters?.vusersMax,
    vuserGroups: groups.length ? groups : undefined,
    slaMs: resolveLatencyDistributionScopeSlaMs(slaInput),
    itemsMeta: latencyItemsMeta(ctx, tx, slaInput),
    subject: `Latency distribution for: ${item}${vusers ? ` · ${vusers}` : ''}${tx.length > 1 ? ` (${listNames(tx, filters)})` : ''}`,
    windowLabel: window.label,
    notes,
  }
}

/**
 * The item metadata the page hands the card (RunReportPage's
 * distributionItemsMeta) for these items: the rail's display name, the
 * item's groups, the timeline's colour slot by position, and the item's own
 * SLA. With no items the rail's whole list, as the page with nothing selected.
 */
export function latencyItemsMeta(
  ctx: BlockContext,
  tx: readonly string[],
  precomputedInput?: LatencyDistributionSlaInput,
): LatencyDistributionItemMeta[] | undefined {
  const filters = ctx.filters
  if (!filters) return undefined
  const names = tx.length ? tx : filters.all
  const slaInput = precomputedInput ?? buildBlockSlaInput(ctx, tx)
  return names.map((name, index) => {
    const itemSla = resolveLatencyDistributionItemSlaMs(name, slaInput)
    const groups = filters.groupsOf([name])
    return {
      name,
      displayName: filters.displayName(name) || name,
      ...(groups.length ? { groups } : {}),
      color: `var(--chart-${(index % 8) + 1})`,
      ...(typeof itemSla === 'number' && Number.isFinite(itemSla) && itemSla > 0 ? { slaMs: itemSla } : {}),
    }
  })
}

/**
 * The card's per-series legend (HTML beside the chart, so the figure carries
 * it): each series button's label and its swatch's resolved colour.
 */
function histogramLegend(host: HTMLElement): FigureLegendItem[] {
  return [...host.querySelectorAll<HTMLElement>('button[data-hist-series]')].flatMap(button => {
    const label = (button.textContent ?? '').replace(/\s+/g, ' ').trim()
    const swatch = button.querySelector<HTMLElement>('.rr-chart-swatch')
    const color = swatch ? window.getComputedStyle(swatch).backgroundColor || swatch.style.background : ''
    return label ? [{ label, color }] : []
  })
}

/** The card's query for a scope (LatencyDistribution's). */
export function latencyDistributionQuery(scope: LatencyDistributionScope): ArchiveLatencyDistributionQuery {
  return {
    population: scope.population === 'unknown' ? undefined : scope.population,
    name: scope.names?.length ? undefined : scope.name || undefined,
    names: scope.names?.length ? scope.names : undefined,
    from: scope.from || undefined,
    to: scope.to || undefined,
    vusers_min: scope.vusersMin,
    vusers_max: scope.vusersMax,
    vuser_group: scope.vuserGroups?.length ? scope.vuserGroups : undefined,
    // The card asks for the exact share over its limit with the same query.
    ...(typeof scope.slaMs === 'number' && Number.isFinite(scope.slaMs) && scope.slaMs > 0 ? { sla_ms: scope.slaMs } : {}),
  }
}

/** The card's table for a view, in its labels. */
function viewTable(data: ArchiveLatencyDistribution, view: LatencyDistributionView, origin: number | undefined): { table?: SnapshotTable; truncated: number; total: number } {
  if (view === 'histogram' && data.histogram) {
    const { edges_ms: edges, counts } = data.histogram
    const rows = counts.map((count, index) => [`${ms(edges[index])}–${ms(edges[index + 1])}`, count.toLocaleString('en-US')])
    return { ...snapshotTable([{ label: 'Response time' }, { label: 'Samples', numeric: true }], rows, { caption: `${TITLE}: histogram` }), total: rows.length }
  }
  if (view === 'heatmap' && data.heatmap) {
    const columns = heatmapColumns(data.heatmap)
    const zero = origin ?? Date.parse(data.heatmap.time_edges[0])
    const rows = columns.map(column => [formatElapsed(Date.parse(column.timeStart) - zero), formatElapsed(Date.parse(column.timeEnd) - zero), column.count.toLocaleString('en-US'), ms(column.p95Ms)])
    return { ...snapshotTable([{ label: 'From' }, { label: 'To' }, { label: 'Samples', numeric: true }, { label: 'P95', numeric: true }], rows, { caption: `${TITLE} over time, one row per time column` }), total: rows.length }
  }
  const curve = (data.percentile_curve ?? []).filter(point => Number.isFinite(point.ms) && point.ms >= 0)
  const rows = curve.map(point => [`P${point.p}`, ms(point.ms)])
  return { ...snapshotTable([{ label: 'Percentile' }, { label: 'Response time', numeric: true }], rows, { caption: `${TITLE}: percentile curve` }), total: rows.length }
}

export async function snapshotLatencyDistribution(ctx: BlockContext, view: LatencyDistributionBlockView, host: HTMLElement | null, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  const fetch = ctx.api?.getTestArchiveLatencyDistribution
  if (!fetch) throw new Error('The latency distribution needs the page\'s API.')
  const scope = latencyDistributionScope(ctx, view)
  const notes = [...scope.notes]
  const narrowed = Boolean(scope.name || scope.names || scope.vusersMin !== undefined || scope.vusersMax !== undefined)
  const baseScope = [scope.subject, windowLead(scope.windowLabel, narrowed)].filter(Boolean).join(' · ')
  let data: ArchiveLatencyDistribution
  try {
    data = await fetch(ctx.testId, latencyDistributionQuery(scope), { signal: options.signal })
  } catch (error) {
    throwIfAborted(options.signal)
    // The card's own empty state for a run that kept no distributions.
    if ((error as { status?: number } | null)?.status === 404) return finishSnapshot({ scope: baseScope, notes: ['Latency distributions were not captured for this run.', ...notes] })
    throw error
  }
  throwIfAborted(options.signal)
  if (data.unavailable_reason) return finishSnapshot({ scope: baseScope, notes: [`The distribution of script transactions is not available for this run: ${data.unavailable_reason}.`, ...notes] })
  const notTimedText = latencyNotTimedText(data)
  const timed = latencyTimedCount(data)
  if (notTimedText && timed === 0) return finishSnapshot({ scope: baseScope, notes: [notTimedText, ...notes] })
  if (notTimedText) notes.push(notTimedText)
  const views = latencyViews(data)
  if (!views.length || data.count === 0) return finishSnapshot({ scope: baseScope, notes: ['No samples were recorded in this scope and window.', ...notes] })
  const chosen = view.mode ?? 'histogram'
  const drawn: LatencyDistributionView = views.includes(chosen) ? chosen : views[0]
  if (drawn !== chosen) notes.push(`This scope has no ${chosen === 'heatmap' ? 'over-time view' : chosen === 'curve' ? 'percentile curve' : 'histogram'}; the ${drawn === 'curve' ? 'percentile curve' : drawn === 'heatmap' ? 'over-time view' : 'histogram'} is shown, as on the page.`)

  const slaMs = scope.slaMs
  const hasLimit = typeof slaMs === 'number' && slaMs > 0
  if (!hasLimit && scope.itemsMeta && hasMixedSlaTargets(scope.itemsMeta.map(item => item.slaMs))) {
    notes.push('SLAs vary by transaction in this scope, so no single SLA limit or over-SLA count is shown.')
  }
  const curve = (data.percentile_curve ?? []).filter(point => Number.isFinite(point.ms) && point.ms >= 0)
  const marks = LATENCY_MARKED_PERCENTILES.flatMap(p => { const value = percentileAt(curve, p); return value === undefined ? [] : [{ p, value }] })
  const sampleText = `${timed.toLocaleString('en-US')} sample${timed === 1 ? '' : 's'}`
  // The card's captions: the coverage line belongs with the scope, so a reader sees what the percentiles cover.
  const coverage = coverageText(data) ?? (data.incomplete ? 'Some intervals were incomplete or kept only scalar percentiles; the distribution leaves them out.' : '')
  if (data.quality === 'scalar') notes.push('Only the P50, P90, P95 and P99 were recorded for this scope, so the curve is drawn through them and there is no histogram or heatmap.')

  const origin = typeof ctx.runStartMs === 'number' && Number.isFinite(ctx.runStartMs) ? ctx.runStartMs : undefined
  const { table, truncated, total } = viewTable(data, drawn, origin)
  if (truncated) notes.push(truncationNote(total - truncated, truncated))

  if (!host) throw new Error('The latency distribution is captured from its stage.')
  const [svg] = await waitForStageCharts(host, 'svg.rr-chart-svg', { ...options, empty: 'section[aria-busy="false"] .rr-chart-empty' })
  const title = drawn === 'heatmap' ? `${TITLE} over time` : TITLE
  // A multi-series histogram stacks one layer per item: the key is part of the figure.
  const legend = drawn === 'histogram' ? histogramLegend(host) : []
  const series = legend.length ? ` Series: ${legend.map(item => item.label).join(', ')}.` : ''
  const captured = svg
    ? await captureStageFigures([{ svg, id: `latency-${drawn}`, title, alt: `${svg.getAttribute('aria-label') || title}. ${scope.subject}, ${scope.windowLabel.toLowerCase()}.${series}`, ...(legend.length ? { legend } : {}) }], options)
    : { figures: [], notes: ['The chart did not draw; its data is in the table.'] }
  return finishSnapshot({
    scope: [baseScope, sampleText, coverage].filter(Boolean).join(' · '),
    facts: [
      snapshotFact('Samples', timed.toLocaleString('en-US')),
      ...marks.map(mark => snapshotFact(`P${mark.p}`, ms(mark.value), hasLimit && mark.p === 95 ? (mark.value > slaMs! ? 'bad' : 'good') : 'neutral')),
      ...(hasLimit ? [snapshotFact('Limit', ms(slaMs))] : []),
      // The card's "Over SLA" pill: the server's exact count over the limit it was asked about.
      ...(hasLimit && typeof data.over_sla_count === 'number' && Number.isFinite(data.over_sla_count) && data.over_sla_count >= 0
        ? [snapshotFact('Over SLA', `${data.over_sla_count.toLocaleString('en-US')} (${(timed > 0 ? (data.over_sla_count / timed) * 100 : 0).toFixed(1)}%)`, data.over_sla_count > 0 ? 'bad' : 'good')]
        : []),
    ],
    figures: captured.figures,
    tables: [table],
    notes: [...captured.notes, ...notes],
  })
}

export const latencyDistributionBlock: ReportBlock<LatencyDistributionBlockView> = {
  id: 'card.latency_distribution',
  defaultView: {},
  pickView: pickLatencyDistributionView,
  toDefinitionView: latencyDistributionViewToDefinition,
  fromDefinitionView: latencyDistributionViewFromDefinition,
  // The page mounts the card once the report is in; the data is the card's own request.
  available: ctx => Boolean(ctx.report) && typeof ctx.api?.getTestArchiveLatencyDistribution === 'function',
  snapshot: (ctx, view, host, options) => snapshotLatencyDistribution(ctx, view, host, options),
  loadStage: () => import('./LatencyDistributionStage'),
}
