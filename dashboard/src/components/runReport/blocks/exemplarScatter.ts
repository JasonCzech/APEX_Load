import type { ExemplarPage, LinkedExemplar } from '../../../types/rca'
import { EXEMPLAR_PAGE_LIMIT, EXEMPLAR_SCATTER_CAP, reasonLabel, scatterPoints } from '../charts/exemplarScatterModel'
import { formatElapsed, formatMetric } from '../metricVocabulary'
import type { FigureLegendItem } from './captureFigure'
import { groupsFor, groupsPhrase, scopeOrigin, selectionPhrase, vusersPhrase, windowLead } from './filterScope'
import { captureStageFigures, DRILLDOWN_ROW_CAP, finishSnapshot, snapshotFact, snapshotTable, waitForStageCharts, type StageSnapshotOptions } from './stageCapture'
import { resolveTimelineView, timelineOrigin, timelineRecordedRange, timelineViewFromDefinition, timelineViewToDefinition, timelineWindowLabel } from './timelineView'
import type { BlockContext, BlockSnapshot, ReportBlock, ReportBlockView, SnapshotFigure } from './types'

/**
 * The exemplar scatter (card.exemplar_scatter, PT2.12): the run's slow and
 * failed samples over time. Its view is what the page hands the card: the
 * zoom window (`from`/`to`, milliseconds from the run start, or a steady
 * state a definition asks for), and the items it is narrowed to: the Events
 * filter's one transaction (`name`), else the Filters rail's selection
 * (`names`). The VUsers range and groups are the rail's (ctx.filters), as the
 * page hands them over. The figure is the card drawn on the stage; the table
 * is the samples, slowest first, capped at 50 rows. The catalog's `filter`
 * key has nothing to hold: the card has no filter of its own.
 */
export interface ExemplarScatterBlockView {
  from?: number
  to?: number
  steady?: boolean
  name?: string
  names?: string[]
}

const TITLE = 'Slow and failed samples'
const finite = (value: unknown): value is number => typeof value === 'number' && Number.isFinite(value)

export function pickExemplarScatterView(raw: object | undefined): ExemplarScatterBlockView {
  const source = (raw ?? {}) as Record<string, unknown>
  const view: ExemplarScatterBlockView = {}
  if (source.steady === true) view.steady = true
  else {
    if (finite(source.from)) view.from = Math.round(source.from)
    if (finite(source.to)) view.to = Math.round(source.to)
  }
  if (typeof source.name === 'string' && source.name.trim() !== '') view.name = source.name
  else if (Array.isArray(source.names)) {
    const names = [...new Set(source.names.filter((name): name is string => typeof name === 'string' && name.trim() !== ''))]
    if (names.length) view.names = names
  }
  return view
}

export function exemplarScatterViewToDefinition(view: ExemplarScatterBlockView, ctx?: Pick<BlockContext, 'history' | 'startedAt'>): ReportBlockView | undefined {
  const window = timelineViewToDefinition({ from: view.from, to: view.to, steady: view.steady }, ctx?.history, ctx?.startedAt)?.window
  const out: ReportBlockView = {}
  if (window) out.window = window
  if (view.name) out.transactions = [view.name]
  else if (view.names?.length) out.transactions = [...view.names]
  return Object.keys(out).length ? out : undefined
}

export function exemplarScatterViewFromDefinition(view: ReportBlockView | undefined): ExemplarScatterBlockView {
  const { from, to, steady } = timelineViewFromDefinition(view?.window ? { window: view.window } : undefined)
  const names = (view?.transactions ?? []).filter(name => typeof name === 'string' && name.trim() !== '')
  return pickExemplarScatterView({ from, to, steady, name: names.length === 1 ? names[0] : undefined, names: names.length > 1 ? names : undefined })
}

export interface ExemplarScatterQuery {
  population?: string
  name?: string
  names?: readonly string[]
  /** RFC 3339 bounds, as the page hands the card its zoom window. */
  from?: string
  to?: string
  vusersMin?: number
  vusersMax?: number
  vuserGroups?: readonly string[]
  /** Epoch ms of the run start (the page's eventsOrigin). */
  origin?: number
  windowLabel: string
  notes: string[]
}

/** The card's inputs for this view: the window resolved against the run (clamped, or its steady state), the items and the rail's VUsers range and groups. */
export function exemplarScatterQuery(ctx: Pick<BlockContext, 'history' | 'startedAt' | 'runStartMs' | 'scopeOriginMs' | 'population' | 'filters'>, view: ExemplarScatterBlockView): ExemplarScatterQuery {
  const resolution = resolveTimelineView({ from: view.from, to: view.to, steady: view.steady }, ctx.history, ctx.startedAt)
  const { notes } = resolution
  // Without recorded history there is nothing to clamp to: the window is taken as given, as the page hands it over.
  const resolved = !view.steady && !timelineRecordedRange(ctx.history, ctx.startedAt) ? { from: view.from, to: view.to } : resolution.view
  // As the page's eventWindow: from its scope origin, not the first sample of the filtered history.
  const origin = scopeOrigin(ctx) ?? timelineOrigin(ctx.history, ctx.startedAt)
  const iso = (offset: number | undefined) => origin !== undefined && offset !== undefined ? new Date(origin + offset).toISOString() : undefined
  const filters = ctx.filters
  // The page sends the rail's groups whichever item the Events filter names.
  const groups = view.name ? (filters?.groups ?? []) : groupsFor(filters, view.names ?? [])
  return {
    population: ctx.population === 'unknown' ? undefined : ctx.population,
    name: view.name || undefined,
    names: !view.name && view.names?.length ? view.names : undefined,
    from: iso(resolved.from),
    to: iso(resolved.to),
    vusersMin: filters?.vusersMin,
    vusersMax: filters?.vusersMax,
    vuserGroups: groups.length ? groups : undefined,
    origin,
    windowLabel: timelineWindowLabel(resolved, Boolean(view.steady)),
    notes,
  }
}

/** The scope line's phrases for a query: the window, the items, the VUsers range and groups. */
function queryScopeParts(ctx: BlockContext, query: ExemplarScatterQuery): string[] {
  const items = query.name
    ? `Transaction: ${ctx.filters?.displayName(query.name) || query.name}`
    : query.names?.length ? selectionPhrase(ctx, query.names) : `All ${ctx.populationLabel.toLowerCase()}`
  const vusers = vusersPhrase(query.vusersMin, query.vusersMax)
  const groups = groupsPhrase(query.vuserGroups)
  return [windowLead(query.windowLabel, Boolean(vusers || groups || query.name || query.names)), items, vusers, groups].filter(Boolean)
}

type Loaded = { exemplars: LinkedExemplar[]; total: number; captureTruncated: boolean } | { notFound: true }

/** The card's own load: the slowest 2,000 in scope, as two pages of the route's largest. */
async function loadExemplars(ctx: BlockContext, query: ExemplarScatterQuery, signal?: AbortSignal): Promise<Loaded> {
  const get = ctx.api?.getTestArchiveExemplars
  if (!get) throw new Error('the samples cannot be loaded here')
  const base = {
    population: query.population,
    name: query.name,
    names: query.names,
    from: query.from,
    to: query.to,
    vusers_min: query.vusersMin,
    vusers_max: query.vusersMax,
    vuser_group: query.vuserGroups,
    sort: 'duration_desc' as const,
  }
  try {
    const first: ExemplarPage = await get(ctx.testId, { ...base, limit: EXEMPLAR_PAGE_LIMIT, offset: 0 }, { signal })
    let exemplars = first.exemplars ?? []
    if ((first.total ?? 0) > EXEMPLAR_PAGE_LIMIT && exemplars.length >= EXEMPLAR_PAGE_LIMIT) {
      const second = await get(ctx.testId, { ...base, limit: EXEMPLAR_SCATTER_CAP - EXEMPLAR_PAGE_LIMIT, offset: EXEMPLAR_PAGE_LIMIT }, { signal })
      exemplars = exemplars.concat(second.exemplars ?? [])
    }
    return { exemplars: exemplars.slice(0, EXEMPLAR_SCATTER_CAP), total: first.total ?? exemplars.length, captureTruncated: Boolean(first.capture_truncated) }
  } catch (reason) {
    // A 404 is an archive without exemplars: a state of the run, not an error.
    if ((reason as { status?: number } | null)?.status === 404) return { notFound: true }
    throw reason
  }
}

/** The transactions' colours as the card's legend draws them, when it colours them apart. */
function stageLegend(host: HTMLElement): FigureLegendItem[] {
  return [...host.querySelectorAll<HTMLElement>('.rr-chart-legend li')].flatMap(item => {
    const swatch = item.querySelector<HTMLElement>('.rr-chart-swatch')
    if (!swatch) return []
    return [{ label: (item.textContent ?? '').trim(), color: window.getComputedStyle(swatch).backgroundColor || swatch.style.background || '' }]
  })
}

export async function snapshotExemplarScatter(ctx: BlockContext, view: ExemplarScatterBlockView, host: HTMLElement | null, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  const query = exemplarScatterQuery(ctx, view)
  const scopeParts = queryScopeParts(ctx, query)
  const notes = [...query.notes]
  const loaded = await loadExemplars(ctx, query, options.signal)
  if ('notFound' in loaded) return finishSnapshot({ scope: scopeParts.join(' · '), facts: [snapshotFact(TITLE, 'Exemplars were not captured for this run.')], notes })
  const points = scatterPoints(loaded.exemplars)
  if (!points.length) return finishSnapshot({ scope: scopeParts.join(' · '), facts: [snapshotFact(TITLE, 'No slow or failed samples were captured in this scope and window.')], notes })

  const ms = (value: number) => formatMetric('p95', value)
  const elapsed = (t: number) => query.origin === undefined ? new Date(t).toISOString() : formatElapsed(t - query.origin)
  const { table, truncated } = snapshotTable(
    [{ label: 'Time' }, { label: 'Transaction' }, { label: 'Kept because' }, { label: 'Response time', numeric: true }, { label: 'Trace ID' }],
    points.map(point => [elapsed(point.t), point.name, reasonLabel(point.reason), ms(point.durationMs), point.traceId]),
    { caption: `${TITLE}, slowest first`, maxRows: DRILLDOWN_ROW_CAP },
  )
  const total = loaded.total
  scopeParts.push(truncated > 0 || total > points.length
    ? `first ${Math.min(DRILLDOWN_ROW_CAP, points.length).toLocaleString('en-US')} of ${total.toLocaleString('en-US')} samples, slowest first`
    : `${points.length.toLocaleString('en-US')} sample${points.length === 1 ? '' : 's'}, slowest first`)
  if (total > points.length) notes.push(`The plot shows the first ${points.length.toLocaleString('en-US')} of ${total.toLocaleString('en-US')} samples in scope: errors first, then the slowest.`)
  if (loaded.captureTruncated) notes.push('The run kept fewer samples than it saw: exemplar capture was truncated.')

  let figures: SnapshotFigure[] = []
  if (host) {
    const [svg] = await waitForStageCharts(host, 'svg.rr-chart-svg', { ...options, empty: '.rr-chart-empty:not([role="status"])' })
    if (svg) {
      const reasons = [...new Set(points.map(point => reasonLabel(point.reason)))]
      const captured = await captureStageFigures([{
        svg,
        id: 'exemplar-scatter',
        title: TITLE,
        alt: `${svg.getAttribute('aria-label') ?? `${TITLE} over time.`} Markers: ${reasons.join(', ')}.`.replace(' Choose a sample from the list below to inspect it.', ''),
        legend: stageLegend(host),
      }], options)
      figures = captured.figures
      notes.push(...captured.notes)
    }
  }
  return finishSnapshot({ scope: scopeParts.join(' · '), figures, tables: [table], notes })
}

export const exemplarScatterBlock: ReportBlock<ExemplarScatterBlockView> = {
  id: 'card.exemplar_scatter',
  defaultView: {},
  pickView: pickExemplarScatterView,
  toDefinitionView: (view, ctx) => exemplarScatterViewToDefinition(view, ctx),
  fromDefinitionView: exemplarScatterViewFromDefinition,
  available: ctx => Boolean(ctx.report),
  snapshot: (ctx, view, host, options) => snapshotExemplarScatter(ctx, view, host, options),
  loadStage: () => import('./ExemplarScatterStage'),
}
