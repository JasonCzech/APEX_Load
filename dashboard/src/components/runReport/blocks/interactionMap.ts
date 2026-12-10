import { getErrorMessage } from '../../../utils/errorUtils'
import {
  BROWSER_INTERACTION_PATTERN_LABELS, browserInteractionsApi, interactionLabel, interactionScrollRange,
  type BrowserInteractionAnalysis, type BrowserInteractionHeatmap,
} from '../browserInteractionsModel'
import { abortable, blockRunHasBrowserArea, sharedBlockLoad } from './browserBlockData'
import { captureStageFigures, DRILLDOWN_ROW_CAP, finishSnapshot, snapshotFact, snapshotTable, truncationNote, waitForStageCharts, type StageFigureRequest, type StageSnapshotOptions } from './stageCapture'
import { REPORT_LIMITS, type BlockContext, type BlockSnapshot, type ReportBlock, type SnapshotTable } from './types'

// Interaction patterns (card.interaction_map): the run's archived interaction
// analysis as BrowserInteractionsPanel shows it — the patterns found, the
// dispatch heatmaps (drawn by the panel's own HeatmapGrid on the stage) and
// their keyboard targets.

export type InteractionMapBlockView = Record<string, never>

/** The analysis, fetched once per capture for the stage and the snapshot. */
export function loadInteractionAnalysis(ctx: BlockContext): Promise<BrowserInteractionAnalysis> {
  return sharedBlockLoad(ctx, 'browser-interactions', () => browserInteractionsApi.get(ctx.testId))
}

/** The heatmaps the stage draws (those with pointer gestures), at most a block's figures. */
export function drawnHeatmaps(analysis: BrowserInteractionAnalysis | null | undefined): BrowserInteractionHeatmap[] {
  if (!analysis || analysis.status !== 'ready') return []
  return (analysis.heatmaps ?? []).filter(map => map.points > 0).slice(0, REPORT_LIMITS.figuresPerBlock)
}

export const INTERACTION_STAGE_EMPTY = '[data-interaction-stage-empty]'

const PROVISIONAL_NOTE = 'Provisional live interaction patterns and heatmaps (non-verdict) — updated during the run and replaced when the archive is finalized.'

function loadFailure(error: unknown): Error {
  const status = (error as { status?: unknown } | null)?.status
  const detail = getErrorMessage(error, 'Unable to load interaction patterns')
  if (status === 404 && /archive not found/i.test(detail)) return new Error("this run's saved archive is not available yet, so no interaction patterns can be shown")
  if (status === 409) return new Error("interaction patterns appear once the run's archive is finalized")
  return new Error(`interaction patterns could not be loaded (${detail.replace(/\.$/, '')})`)
}

function keyboardGestures(map: BrowserInteractionHeatmap): number {
  return (map.targets ?? []).reduce((sum, target) => sum + target.count, 0)
}

function addTable(tables: SnapshotTable[], notes: string[], built: { table?: SnapshotTable; truncated: number }) {
  if (!built.table) return
  tables.push(built.table)
  if (built.truncated) notes.push(`${built.table.caption}: ${truncationNote(built.table.rows.length, built.truncated)}`)
}

export async function snapshotInteractionMap(ctx: BlockContext, host: HTMLElement | null, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  let analysis: BrowserInteractionAnalysis
  try {
    analysis = await abortable(loadInteractionAnalysis(ctx), options.signal)
  } catch (error) {
    if ((error as { name?: string } | null)?.name === 'AbortError') throw error
    throw loadFailure(error)
  }
  const notes: string[] = []
  if (analysis.provisional) notes.push(`${PROVISIONAL_NOTE}${analysis.live_truncated ? ' Live interaction evidence reached its in-memory bound (live_truncated).' : ''}`)
  if (analysis.status === 'not_captured') {
    return finishSnapshot({ scope: 'Interaction patterns · no interaction evidence', notes: [...notes, 'This run recorded no interaction evidence.'] })
  }
  if (analysis.status === 'unavailable') {
    return finishSnapshot({ scope: 'Interaction patterns · no archived interaction evidence', notes: [...notes, `The run captured interaction evidence, but none reached its archive${analysis.coverage?.dropped ? ` (${analysis.coverage.dropped} gestures lost)` : ''}, so no pattern or heatmap can be shown.`] })
  }
  if (!analysis.coverage || !analysis.thresholds) throw new Error('the interaction analysis could not be read')
  const { coverage, thresholds } = analysis
  const patterns = analysis.patterns ?? []
  const heatmaps = analysis.heatmaps ?? []
  const qualified = analysis.version === 'browser_interaction_patterns.v3' || analysis.version === 'browser_interaction_patterns.v4'
  const facts = [
    snapshotFact('Recorded gestures', `${coverage.interactions} (${Object.entries(coverage.by_provenance).map(([provenance, count]) => `${count} ${provenance}`).join(', ') || 'none'})`),
    snapshotFact('Mapped', `${coverage.mapped}${(coverage.mapped_via_transform ?? 0) > 0 ? ` (${coverage.mapped_via_transform} via child-frame transform)` : ''}`),
    ...(coverage.dropped > 0 ? [snapshotFact('Dropped', `${coverage.dropped} gestures dropped by capture bounds or lost before the archive`, 'warn')] : []),
    ...(qualified ? [snapshotFact('Qualifying gestures', `${coverage.pattern_eligible ?? 0} ${(coverage.pattern_eligible ?? 0) === 1 ? 'gesture qualifies' : 'gestures qualify'} for patterns`)] : []),
    snapshotFact('Patterns found', String(patterns.length), patterns.length ? 'warn' : 'neutral'),
    snapshotFact('Heatmaps', String(heatmaps.length)),
  ]
  if (coverage.incomplete) notes.push('Some interaction evidence is incomplete.')
  notes.push(qualified
    ? `Repeats require the same authored step within ${thresholds.repeat_window_ms} ms of native dispatch and ${thresholds.repeat_radius_px} CSS px, with compatible geometry. Engine retries are separate.`
    : `A repeat is at least ${thresholds.repeat_min_gestures} click, tap or check gestures within ${thresholds.repeat_window_ms} ms and ${thresholds.repeat_radius_px} CSS px (or with one action name, gesture kind and target when no point was dispatched).`)
  if ((coverage.pattern_truncated ?? 0) > 0) notes.push(`Pattern sample retained ${coverage.pattern_retained ?? 0} of ${coverage.streamed_interactions ?? coverage.interactions} streamed interactions (${coverage.pattern_truncated} beyond pattern sample).`)
  const patternExcluded = Object.entries(coverage.pattern_excluded || {})
  if (patternExcluded.length) notes.push(`Excluded from patterns: ${patternExcluded.map(([reason, count]) => `${count} ${interactionLabel(reason)}`).join(', ')}.`)
  const excluded = Object.entries(coverage.excluded || {})
  if (excluded.length) notes.push(`Not mapped: ${excluded.map(([reason, count]) => `${count} ${interactionLabel(reason)}`).join(', ')}.`)
  if (!patterns.length) notes.push(qualified && !coverage.pattern_eligible ? 'No gestures qualified for pattern analysis.' : 'No pattern was found.')

  const tables: SnapshotTable[] = []
  const patternTable = snapshotTable([{ label: 'Pattern' }, { label: 'Provenance' }, { label: 'Route' }, { label: 'Action' }, { label: 'Gestures', numeric: true }, { label: 'Detail' }],
    patterns.map(pattern => [
      BROWSER_INTERACTION_PATTERN_LABELS[pattern.kind] || interactionLabel(pattern.kind),
      pattern.provenance,
      pattern.route || '—',
      `${pattern.action_name || '—'}${pattern.authored_step ? ` (step ${pattern.authored_step.step_path})` : ''}`,
      `${pattern.count}${pattern.members_truncated ? ` (${pattern.interactions.length} of ${pattern.count} IDs listed)` : ''}`,
      `${pattern.detail}${pattern.outcome_kind ? ` (outcome ${pattern.outcome_kind}[${pattern.outcome_index ?? 0}])` : ''}`,
    ]), { caption: 'Interaction patterns found', maxRows: DRILLDOWN_ROW_CAP })
  addTable(tables, notes, patternTable)
  addTable(tables, notes, snapshotTable([{ label: 'Route' }, { label: 'Viewport' }, { label: 'Engine / device' }, { label: 'Layout' }, { label: 'Pointer gestures', numeric: true }, { label: 'Keyboard gestures', numeric: true }, { label: 'Geometry' }],
    heatmaps.map(map => [
      map.route || 'Unknown route',
      `${map.viewport_width}×${map.viewport_height} ${map.orientation}${map.device_scale_factor ? ` @${map.device_scale_factor}x` : ''}${map.scroll ? ` · recorded scroll offsets ${interactionScrollRange(map.scroll)}` : ''}`,
      `${map.engine} / ${map.device_profile || 'default'}`,
      map.layout_revision || 'unknown',
      String(map.points),
      String(keyboardGestures(map)),
      map.observation ? map.observation === 'native_dispatch' ? 'native dispatch geometry' : map.observation === 'post_action' ? 'historical post-action geometry' : 'geometry observation unavailable' : '—',
    ]), { caption: 'Heatmaps' }))
  const targets = heatmaps.flatMap(map => (map.targets ?? []).map(target => [map.route || 'Unknown route', target.role, target.label_sha256 ? target.label_sha256.slice(0, 12) : '—', String(target.count)]))
  addTable(tables, notes, snapshotTable([{ label: 'Route' }, { label: 'Target role' }, { label: 'Label (hashed)' }, { label: 'Gestures', numeric: true }], targets, { caption: 'Keyboard targets', maxRows: DRILLDOWN_ROW_CAP }))
  notes.push(...(analysis.limitations ?? []).map(interactionLabel), ...(analysis.notes ?? []))

  const drawn = drawnHeatmaps(analysis)
  const figures = []
  if (host && drawn.length) {
    await waitForStageCharts(host, 'svg.interaction-heatmap', { ...options, empty: INTERACTION_STAGE_EMPTY, minimum: drawn.length })
    const requests: StageFigureRequest[] = drawn.flatMap(map => {
      const svg = [...host.querySelectorAll<HTMLElement>('[data-heatmap]')].find(element => element.dataset.heatmap === map.key)?.querySelector<SVGSVGElement>('svg.interaction-heatmap')
      if (!svg) return []
      const heading = `Dispatch grid · ${map.route || 'Unknown route'} · ${map.viewport_width}×${map.viewport_height} ${map.orientation} · ${map.engine} / ${map.device_profile || 'default'}`
      return [{ svg, id: `heatmap-${map.key}`, title: heading, heading, alt: `${svg.getAttribute('aria-label') ?? heading}. Darker cells hold more gestures; the Heatmaps table lists each map.` }]
    })
    const captured = await captureStageFigures(requests, options)
    figures.push(...captured.figures)
    notes.push(...captured.notes)
  }
  if ((analysis.heatmaps ?? []).filter(map => map.points > 0).length > drawn.length) notes.unshift(`The first ${drawn.length} heatmaps are drawn; the Heatmaps table lists all ${heatmaps.length}.`)
  const scope = patterns.length > (patternTable.table?.rows.length ?? 0)
    ? `Interaction patterns · first ${DRILLDOWN_ROW_CAP} of ${patterns.length.toLocaleString('en-US')} patterns`
    : `Interaction patterns · ${coverage.interactions.toLocaleString('en-US')} recorded gestures`
  return finishSnapshot({ scope, facts, tables, figures, notes })
}

/** Interaction patterns (card.interaction_map) have no view. */
export const interactionMapBlock: ReportBlock<InteractionMapBlockView> = {
  id: 'card.interaction_map',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: ctx => Boolean(ctx.report) && blockRunHasBrowserArea(ctx),
  snapshot: (ctx, _view, host, options) => snapshotInteractionMap(ctx, host, options),
  loadStage: () => import('./InteractionMapStage'),
}
