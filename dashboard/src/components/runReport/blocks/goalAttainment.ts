import type { RunArchiveReport } from '../../../types'
import { finishSnapshot, snapshotFact, snapshotTable, truncationNote } from './stageCapture'
import { reportScope, scopeLead, selectionNoun } from './filterScope'
import type { BlockContext, BlockSnapshot, ReportBlock, ReportBlockView } from './types'
import { pickWindowView, windowFromDefinition, windowToDefinition, type WindowView } from './verdictPerformanceWindow'

/**
 * The Target vs. achieved throughput card (card.goal_attainment): the
 * archive's judgement of a goal run against its target, run-wide and per
 * group. The snapshot carries the archive's figures, so it matches the
 * report section whatever the page's population or window.
 */
export type GoalAttainmentBlockView = WindowView

type Attainment = NonNullable<NonNullable<RunArchiveReport['overview']>['goal_attainment']>

function goalAttainment(report: RunArchiveReport | null | undefined): Attainment | undefined {
  const attainment = report?.overview?.goal_attainment
  return attainment && attainment.windows > 0 ? attainment : undefined
}

const tps = (value: number | undefined) => value === undefined || !Number.isFinite(value) ? '—' : value >= 100 ? value.toFixed(0) : value.toFixed(1)
const pct = (value: number | undefined) => value === undefined || !Number.isFinite(value) ? '—' : `${value.toFixed(1)}%`
const share = (achieved: number, target: number) => target > 0 ? `${((achieved / target) * 100).toFixed(1)}%` : '—'

export async function snapshotGoalAttainment(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  const attainment = goalAttainment(ctx.report)
  if (!attainment) throw new Error('This run has no throughput target.')
  const tolerance = attainment.tolerance_pct
  const onTarget = attainment.within_windows === attainment.windows
  const facts = [
    snapshotFact('Achieved / target', `${tps(attainment.achieved_average_tps)} / ${tps(attainment.target_average_tps)} TPS (${share(attainment.achieved_average_tps, attainment.target_average_tps)})`),
    snapshotFact('Windows on target', `${attainment.within_windows.toLocaleString('en-US')} of ${attainment.windows.toLocaleString('en-US')} within ±${tolerance}%`, onTarget ? 'good' : 'warn'),
    snapshotFact('Over / under', `${attainment.over_windows.toLocaleString('en-US')} over · ${attainment.under_windows.toLocaleString('en-US')} under`),
    snapshotFact('Peak overshoot', pct(attainment.peak_overshoot_pct)),
    snapshotFact('Worst shortfall', pct(attainment.worst_shortfall_pct)),
    ...(attainment.attempted_average_tps !== undefined ? [snapshotFact('Attempted (failures included)', `${tps(attainment.attempted_average_tps)} TPS`)] : []),
  ]
  const groups = Object.entries(attainment.by_group ?? {}).sort(([a], [b]) => a.localeCompare(b))
  const { table, truncated } = snapshotTable(
    [{ label: 'Group' }, { label: 'Target avg', numeric: true }, { label: 'Achieved avg', numeric: true }, { label: 'Windows on target', numeric: true }, { label: 'Over', numeric: true }, { label: 'Under', numeric: true }, { label: 'Peak over', numeric: true }, { label: 'Worst short', numeric: true }],
    groups.map(([name, group]) => [
      name,
      tps(group.target_average_tps),
      tps(group.achieved_average_tps),
      `${group.within_windows.toLocaleString('en-US')} of ${group.windows.toLocaleString('en-US')}`,
      group.over_windows.toLocaleString('en-US'),
      group.under_windows.toLocaleString('en-US'),
      pct(group.peak_overshoot_pct),
      pct(group.worst_shortfall_pct),
    ]),
    { caption: 'Target vs. achieved throughput by group' },
  )
  // The interval scope the report really covers (a window, VUsers range or
  // groups the server sliced), not "whole run" whatever the filters say.
  const filtered = reportScope(ctx, { slice: true, items: false })
  const selected = ctx.filters?.selected ?? []
  return finishSnapshot({
    scope: `Goal attainment · ${attainment.window_seconds}-second windows · ±${tolerance}% · ${scopeLead(filtered.parts).replace(/^Whole run$/, 'whole run')}`,
    facts,
    tables: [table],
    notes: [
      ...filtered.notes,
      selected.length ? `The selected ${selectionNoun(ctx)} do not narrow the goal attainment: it counts every passed business transaction.` : '',
      `Judged on passed business transactions over ${attainment.window_seconds}-second windows against each window's own target.`,
      truncated ? truncationNote(table?.rows.length ?? 0, truncated) : '',
    ],
  })
}

export const goalAttainmentBlock: ReportBlock<GoalAttainmentBlockView> = {
  id: 'card.goal_attainment',
  defaultView: {},
  pickView: pickWindowView,
  toDefinitionView: (view, ctx) => {
    const window = windowToDefinition(view, ctx?.history, ctx?.startedAt)
    return window ? { window } : undefined
  },
  fromDefinitionView: (view: ReportBlockView | undefined) => windowFromDefinition(view),
  available: ctx => goalAttainment(ctx.report) !== undefined,
  snapshot: ctx => snapshotGoalAttainment(ctx),
}
