import type { MetricsHistoryPoint } from '../../../types'
import { errorsState } from '../errorsModel'
import { TIMELINE_GRAPHS, timelineGraphsDefaultIn } from '../timelineGraphModel'
import { snapshotTimeline, type TimelineFilterSource, type TimelineSnapshotOptions } from './timeline'
import { pickTimelineView, timelineViewFromDefinition, timelineViewToDefinition, type TimelineBlockView } from './timelineView'
import type { BlockContext, BlockSnapshot, CardBlockId, ReportBlock, ReportBlockView } from './types'

// The section timelines (PT2.10, PT2.13, PT2.14) as report blocks: the same
// synchronized timeline as card.timeline, on the section's own lanes and the
// shared zoom window. Each honours only its catalog view keys:
//   card.phases_timeline          window, transactions
//   card.errors_timeline          window
//   card.infrastructure_timeline  window, graphs

export type SectionTimelineSection = 'time' | 'errors' | 'infrastructure'

/** The lanes each section's timeline opens with, as RunReportPage draws them. */
export const SECTION_TIMELINE_LANES: Record<SectionTimelineSection, readonly string[]> = {
  time: timelineGraphsDefaultIn('time'),
  errors: ['errorTypes', 'errors'],
  infrastructure: ['cpu', 'memory', 'network', 'disk', 'gc'],
}

/** The per-interval phase series the phases lanes draw (the page's hasPhaseHistory). */
const PHASE_KEYS = ['txDnsMs', 'txConnectMs', 'txTlsMs', 'txServerMs', 'txDownloadMs', 'txNoResponseMs']

export function historyHasPhases(history: readonly MetricsHistoryPoint[]): boolean {
  return history.some(point => PHASE_KEYS.some(key => typeof point[key] === 'number'))
}

interface SectionSpec {
  id: CardBlockId
  section: SectionTimelineSection
  /** Which of the timeline view's parts the catalog lets this block hold. */
  keys: { graphs: boolean; transactions: boolean }
  available: (ctx: BlockContext) => boolean
  loadStage: ReportBlock<TimelineBlockView>['loadStage']
}

/** A timeline view cut to the parts a section block holds. */
function restrict(view: TimelineBlockView, keys: SectionSpec['keys']): TimelineBlockView {
  const out: TimelineBlockView = {}
  if (keys.graphs && view.graphs) {
    const known = view.graphs.filter(id => TIMELINE_GRAPHS.some(graph => graph.id === id))
    out.graphs = known
  }
  // The Filters rail's selection is `tx` alone; an older view's txOnly is kept as it was.
  if (keys.transactions && view.tx?.length) {
    out.tx = [...view.tx]
    if (view.txOnly) out.txOnly = true
  }
  if (view.steady) out.steady = true
  else {
    if (view.from !== undefined) out.from = view.from
    if (view.to !== undefined) out.to = view.to
  }
  return out
}

function sectionTimelineBlock(spec: SectionSpec): ReportBlock<TimelineBlockView> {
  return {
    id: spec.id,
    defaultView: {},
    pickView: raw => restrict(pickTimelineView(raw), spec.keys),
    toDefinitionView: (view, ctx): ReportBlockView | undefined => timelineViewToDefinition(restrict(view, spec.keys), ctx?.history, ctx?.startedAt),
    fromDefinitionView: view => restrict(timelineViewFromDefinition(view), spec.keys),
    available: spec.available,
    snapshot: (ctx, view, host, options) => snapshotSectionTimeline(ctx, restrict(view, spec.keys), host, options, spec.section),
    loadStage: spec.loadStage,
  }
}

/**
 * Whose selection a section timeline's lines follow, as the page draws it:
 * the Errors timeline a line per item in the Filters rail (its view holds no
 * transactions); the phases and generator timelines no per-item lines.
 */
export function sectionTimelineFilterSource(section: SectionTimelineSection): TimelineFilterSource {
  return section === 'errors' ? 'page' : 'none'
}

/** The section timeline's snapshot: one figure per drawn lane and the window's summary table, as card.timeline. */
export function snapshotSectionTimeline(ctx: BlockContext, view: TimelineBlockView, host: HTMLElement | null, options?: TimelineSnapshotOptions, section: SectionTimelineSection = 'time'): Promise<Omit<BlockSnapshot, 'ref'>> {
  return snapshotTimeline(ctx, view, host, { filterFrom: sectionTimelineFilterSource(section), ...options })
}

export const phasesTimelineBlock = sectionTimelineBlock({
  id: 'card.phases_timeline',
  section: 'time',
  keys: { graphs: false, transactions: true },
  available: ctx => historyHasPhases(ctx.history),
  loadStage: () => import('./PhasesTimelineStage'),
})

export const errorsTimelineBlock = sectionTimelineBlock({
  id: 'card.errors_timeline',
  section: 'errors',
  keys: { graphs: false, transactions: false },
  // The page draws it only when the run had errors (PT2.13's one-line state otherwise).
  available: ctx => ctx.history.length > 0 && Boolean(ctx.report) && errorsState(ctx.report) !== 'none',
  loadStage: () => import('./ErrorsTimelineStage'),
})

export const infrastructureTimelineBlock = sectionTimelineBlock({
  id: 'card.infrastructure_timeline',
  section: 'infrastructure',
  keys: { graphs: true, transactions: false },
  available: ctx => ctx.history.length > 0,
  loadStage: () => import('./InfrastructureTimelineStage'),
})
