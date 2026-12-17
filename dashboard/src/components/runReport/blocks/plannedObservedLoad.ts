import type { TestSummary } from '../../../types'
import { formatTimeLong } from '../../../utils/timeUtils'
import { LOAD_PLAN_COLORS } from '../../loadPlanSteps'
import { executionFacts, executionLoadPlan, executionLoadPoints, executionObservedLoad, executionPauses, recordedNumber } from '../executionPresentation'
import { formatElapsed } from '../metricVocabulary'
import type { FigureLegendItem } from './captureFigure'
import { captureStageFigures, DRILLDOWN_ROW_CAP, finishSnapshot, snapshotFact, snapshotTable, truncationNote, waitForStageCharts, type StageSnapshotOptions } from './stageCapture'
import { historyScope, scopeLead } from './filterScope'
import { plannedThroughput } from '../plannedThroughputModel'
import type { BlockContext, BlockSnapshot, ReportBlock, SnapshotFact, SnapshotFigure } from './types'

/**
 * The Setup section's "Planned and observed load" panel
 * (card.planned_observed_load, inside RunExecutionDetails): the engine's plan
 * and the observed VUsers, drawn by the page's LoadPlanChart on the stage,
 * with a summary table of the plan's phases against what was observed.
 */
export type PlannedObservedLoadBlockView = Record<string, never>

/** The chart's surface on the stage (Recharts'; the legend is HTML). */
export const LOAD_CHART_SELECTOR = '.load-plan-chart .recharts-wrapper svg.recharts-surface'
/** What the stage draws when there is nothing to chart. */
export const LOAD_EMPTY_SELECTOR = '[data-load-stage-empty]'

/**
 * What the panel draws, from the same calls RunExecutionDetails makes: the
 * plan (executionLoadPlan), the observed samples (executionObservedLoad over
 * the recorded history) and the run facts.
 */
export function plannedObservedLoadModel(ctx: Pick<BlockContext, 'report' | 'history' | 'recordedHistory' | 'test' | 'manifest'>) {
  const test = ctx.test as TestSummary
  const facts = executionFacts(test, ctx.report, ctx.manifest)
  const points = executionLoadPoints(ctx.recordedHistory ?? ctx.history)
  const plan = executionLoadPlan(test, ctx.manifest)
  const observed = executionObservedLoad(points, facts.started)
  const groups = facts.groups.map((group, index) => ({ key: `group${index}`, label: group.name || `Group ${index + 1}`, color: LOAD_PLAN_COLORS[index % LOAD_PLAN_COLORS.length] }))
  // The run made each pause up; the plan moves on by the pauses its events place.
  const pausedSeconds = Math.max(0, Number(test.cumulative_pause_ns) || 0) / 1e9
  const placedPauseSeconds = test.termination_mode === 'iterations' ? 0 : executionPauses(test, ctx.manifest).reduce((total, pause) => total + pause.seconds, 0)
  const pauseNote = placedPauseSeconds > 0
    ? `The run was paused for ${formatTimeLong(Math.round(placedPauseSeconds))} and made it up, so the plan moves on by its pauses.`
    : pausedSeconds >= 1 && test.termination_mode !== 'iterations'
      ? `The run was paused for ${formatTimeLong(Math.round(pausedSeconds))} and made it up, but its retained events do not say when, so the plan is drawn without the pause.`
      : ''
  return { facts, plan, observed, groups, pauseNote }
}

export interface LoadPhaseRow {
  phase: string
  fromSecond: number
  toSecond: number
  planned: string
  observedMin?: number
  observedMax?: number
  samples: number
}

/**
 * The plan's phases: each level it holds, and each ramp between levels (the
 * engine's staircase starts VUsers one at a time, so a ramp is a run of short
 * steps), with the observed VUsers over the same seconds.
 */
export function loadPhaseRows(plan: { points: Array<Record<string, number>>; totalSeconds: number }, observed: ReadonlyArray<{ second: number; vusers: number }>): LoadPhaseRow[] {
  const steps = [...plan.points].sort((left, right) => left.second - right.second)
  const end = Math.max(plan.totalSeconds, steps[steps.length - 1]?.second ?? 0)
  // Equal neighbouring levels are one interval.
  const intervals: Array<{ from: number; to: number; value: number }> = []
  for (const [index, step] of steps.entries()) {
    const to = steps[index + 1]?.second ?? end
    const value = Number(step.total) || 0
    const last = intervals[intervals.length - 1]
    if (last && last.value === value) last.to = to
    // The plan's last step (its stop at the end) lasts no time: it ends the phase before it.
    else if (to > step.second) intervals.push({ from: step.second, to, value })
  }
  if (!intervals.length && steps.length) intervals.push({ from: steps[0].second, to: end, value: Number(steps[0].total) || 0 })
  const threshold = Math.max(1, end * 0.02)
  const phases: Array<{ phase: string; from: number; to: number; planned: string }> = []
  let index = 0
  while (index < intervals.length) {
    const interval = intervals[index]
    if (interval.to - interval.from >= threshold || intervals.length === 1) {
      const atEdge = index === 0 || index === intervals.length - 1
      phases.push({ phase: interval.value === 0 && atEdge ? (index === 0 ? 'Before load' : 'After load') : 'Hold', from: interval.from, to: interval.to, planned: recordedNumber(interval.value) })
      index += 1
      continue
    }
    // A run of short steps: one ramp from the level before it to the level it reaches (the next one held).
    let last = index
    while (last + 1 < intervals.length && intervals[last + 1].to - intervals[last + 1].from < threshold) last += 1
    const before = index > 0 ? intervals[index - 1].value : interval.value
    const after = intervals[last + 1]?.value ?? intervals[last].value
    phases.push({
      phase: after > before ? 'Ramp up' : after < before ? 'Ramp down' : 'Ramp',
      from: interval.from,
      to: intervals[last].to,
      planned: before === after ? recordedNumber(after) : `${recordedNumber(before)} → ${recordedNumber(after)}`,
    })
    index = last + 1
  }
  return phases.map((phase, position) => {
    const lastPhase = position === phases.length - 1
    const inside = observed.filter(sample => sample.second >= phase.from && (sample.second < phase.to || (lastPhase && sample.second <= phase.to)))
    const values = inside.map(sample => sample.vusers)
    return {
      phase: phase.phase,
      fromSecond: phase.from,
      toSecond: phase.to,
      planned: phase.planned,
      observedMin: values.length ? Math.min(...values) : undefined,
      observedMax: values.length ? Math.max(...values) : undefined,
      samples: values.length,
    }
  })
}

const count = (value: number | undefined) => value === undefined ? '—' : value.toLocaleString(undefined, { maximumFractionDigits: 2 })

export function plannedObservedLoadAvailable(ctx: BlockContext): boolean {
  if (!ctx.test) return false
  const { plan, observed } = plannedObservedLoadModel(ctx)
  return plan.points.length > 0 || observed.length > 0
}

/** The legend as the stage draws it (group swatches, the observed line), with resolved colours. */
function stageLegend(host: HTMLElement): FigureLegendItem[] {
  return [...host.querySelectorAll<HTMLElement>('.load-plan-legend > span')].map(span => {
    const swatch = span.querySelector<HTMLElement>('i')
    const line = swatch?.classList.contains('line') ?? false
    const style = swatch ? window.getComputedStyle(swatch) : undefined
    const color = line ? (style?.borderTopColor || swatch?.style.borderTopColor || '') : (style?.backgroundColor || swatch?.style.background || '')
    return { label: (span.textContent ?? '').trim(), color, dashed: line && style?.borderTopStyle === 'dashed' }
  }).filter(item => item.label)
}

export async function snapshotPlannedObservedLoad(ctx: BlockContext, host: HTMLElement | null, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  if (!ctx.test) throw new Error('The planned and observed load needs the run\'s record.')
  const { facts: run, plan, observed, pauseNote } = plannedObservedLoadModel(ctx)
  const plannedPeak = plan.points.reduce((peak, point) => Math.max(peak, Number(point.total) || 0), 0)
  const observedPeak = observed.reduce((peak, sample) => Math.max(peak, sample.vusers), 0)
  const facts: SnapshotFact[] = [
    snapshotFact('Configured VUsers', recordedNumber(run.vusers)),
    snapshotFact('Planned peak VUsers', plan.points.length ? count(plannedPeak) : 'Not recorded'),
    snapshotFact('Observed peak VUsers', observed.length ? count(observedPeak) : 'Not recorded'),
    snapshotFact('Planned length', plan.totalSeconds > 0 ? formatElapsed(plan.totalSeconds * 1000) : 'Not recorded'),
    snapshotFact('Observed samples', observed.length.toLocaleString('en-US')),
    snapshotFact('Configuration', run.immutable ? 'Preserved (immutable)' : 'Retained record; may reflect later changes'),
  ]
  // A goal or traffic-profile run is planned in TPS, as the card says.
  const startedMs = run.started ? Date.parse(run.started) : Number.NaN
  const throughput = plannedThroughput(ctx.test as TestSummary, ctx.recordedHistory ?? ctx.history, Number.isFinite(startedMs) ? startedMs : undefined)
  if (throughput?.averageTps !== undefined) {
    const tps = (value: number) => value >= 100 ? value.toFixed(0) : value.toFixed(1)
    const peak = throughput.peakTps !== undefined && throughput.peakTps !== throughput.averageTps ? `, peak ${tps(throughput.peakTps)} TPS` : ''
    facts.push(snapshotFact('Planned throughput', `Target average ${tps(throughput.averageTps)} TPS${peak}`))
  }
  const notes = [
    `The plan is the engine's schedule for ${run.immutable ? 'the preserved configuration' : 'the retained configuration, which may reflect later changes'}: ${recordedNumber(run.vusers)} VUsers, started and stopped as each group ramps. Observed samples cover only the captured intervals.`,
    pauseNote,
  ]
  if (!observed.length) notes.push('No interval history was retained. Planned workload completion cannot be inferred from the final controller sample.')

  const figures: SnapshotFigure[] = []
  if (host && (plan.points.length > 0 || observed.length > 0)) {
    const charts = await waitForStageCharts(host, LOAD_CHART_SELECTOR, { ...options, empty: LOAD_EMPTY_SELECTOR })
    const legend = stageLegend(host)
    const captured = await captureStageFigures(charts.slice(0, 1).map(svg => ({
      svg,
      id: 'execution-load',
      title: 'Planned and observed load',
      heading: 'Planned and observed load (VUsers over elapsed time)',
      legend,
      alt: `Planned and observed load: planned peak ${count(plannedPeak)} VUsers over ${formatElapsed(plan.totalSeconds * 1000)}${observed.length ? `; observed peak ${count(observedPeak)} VUsers` : ''}.${legend.length ? ` Series: ${legend.map(item => item.label).join(', ')}.` : ''}`,
    })), options)
    figures.push(...captured.figures)
    notes.push(...captured.notes)
  }

  const rows = loadPhaseRows(plan, observed)
  const { table, truncated } = snapshotTable(
    [{ label: 'Phase' }, { label: 'From' }, { label: 'To' }, { label: 'Planned VUsers', numeric: true }, { label: 'Observed min', numeric: true }, { label: 'Observed max', numeric: true }, { label: 'Samples', numeric: true }],
    rows.map(row => [row.phase, formatElapsed(row.fromSecond * 1000), formatElapsed(row.toSecond * 1000), row.planned, count(row.observedMin), count(row.observedMax), row.samples.toLocaleString('en-US')]),
    { caption: 'Planned and observed VUsers by phase', maxRows: DRILLDOWN_ROW_CAP },
  )
  if (truncated) notes.push(truncationNote(table?.rows.length ?? 0, truncated, 'in the chart'))

  return finishSnapshot({
    scope: `${scopeLead(historyScope(ctx, { items: !ctx.recordedHistory, groups: true }))} · elapsed time from the run start${truncated ? ` · first ${DRILLDOWN_ROW_CAP} of ${rows.length.toLocaleString('en-US')} phases` : ''}`,
    facts,
    tables: [table],
    figures,
    notes,
  })
}

export const plannedObservedLoadBlock: ReportBlock<PlannedObservedLoadBlockView> = {
  id: 'card.planned_observed_load',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: plannedObservedLoadAvailable,
  snapshot: (ctx, _view, host, options) => snapshotPlannedObservedLoad(ctx, host, options),
  loadStage: () => import('./PlannedObservedLoadStage'),
}
