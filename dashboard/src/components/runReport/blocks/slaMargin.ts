import { slaMarginRows, slaMarginText, transactionsWithoutSla } from '../charts/slaMarginModel'
import { reportScope, scopeLead } from './filterScope'
import { finishSnapshot, snapshotFact, snapshotTable, truncationNote } from './stageCapture'
import type { BlockContext, BlockSnapshot, ReportBlock } from './types'

/**
 * The SLA margin block (card.sla_margin). The card is a list of HTML rows
 * with tiny inline bars, not one chart, so it is captured as its own table
 * view (Name, Criterion, Measured, Limit, Margin, Status; worst first) with
 * the "No SLA" list as a note. The page holds no view for it: view {}.
 */
export type SlaMarginBlockView = Record<string, never>

const COLUMNS = [
  { label: 'Name' },
  { label: 'Criterion' },
  { label: 'Measured', numeric: true },
  { label: 'Limit', numeric: true },
  { label: 'Margin' },
  { label: 'Status' },
]

export async function snapshotSlaMargin(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  const rows = slaMarginRows(ctx.report, ctx.chartCollapse)
  const noSla = transactionsWithoutSla(ctx.report, ctx.chartCollapse, rows)
  const scopeWords = ctx.chartCollapse && ctx.chartCollapse.basis !== 'none' ? 'One row per script transaction' : 'Every recorded transaction row'
  const filtered = reportScope(ctx)
  const lead = scopeLead(filtered.parts, 'whole run')
  if (rows.length === 0) {
    return finishSnapshot({
      scope: `${scopeWords} · ${lead}`,
      notes: [...filtered.notes, 'No acceptance criteria were configured.', ...(noSla.length ? [`No SLA: ${noSla.join(', ')}`] : [])],
    })
  }
  const { table, truncated } = snapshotTable(COLUMNS, rows.map(row => [row.name, row.criterionLabel, row.measuredText, row.limitText, slaMarginText(row), row.statusLabel]), { caption: 'SLA margin, worst first' })
  const count = (kind: string) => rows.filter(row => row.kind === kind).length
  return finishSnapshot({
    scope: `${scopeWords} · ${lead} · ${rows.length.toLocaleString('en-US')} criteria, worst first`,
    facts: [
      snapshotFact('Failed', count('fail').toLocaleString('en-US'), count('fail') ? 'bad' : 'good'),
      snapshotFact('Near limit', count('warn').toLocaleString('en-US'), count('warn') ? 'warn' : 'neutral'),
      snapshotFact('Passed', count('pass').toLocaleString('en-US'), 'neutral'),
      ...(count('not_timed') ? [snapshotFact('Not timed', count('not_timed').toLocaleString('en-US'), 'neutral')] : []),
      ...(count('not_observed') ? [snapshotFact('Not observed', count('not_observed').toLocaleString('en-US'), 'neutral')] : []),
    ],
    tables: [table],
    notes: [
      ...filtered.notes,
      ...(truncated ? [truncationNote(rows.length - truncated, truncated)] : []),
      ...(noSla.length ? [`No SLA: ${noSla.join(', ')}`] : []),
    ],
  })
}

export const slaMarginBlock: ReportBlock<SlaMarginBlockView> = {
  id: 'card.sla_margin',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  // The card's empty state ("No acceptance criteria were configured.") is nothing to report.
  available: ctx => slaMarginRows(ctx.report, ctx.chartCollapse).length > 0,
  snapshot: ctx => snapshotSlaMargin(ctx),
}
