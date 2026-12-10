import type { RunArchiveLoadLevelSummary } from '../../../types'
import { percentileQualityDescription } from '../../../utils/percentileQuality'
import { formatTimeCompact } from '../../../utils/timeUtils'
import { groupBreakdown, groupBreakdownLabel, type GroupBreakdownItem, type GroupBreakdownStats } from '../groupBreakdownModel'
import { formatMetric, metricLabel, slaRowStatusKind } from '../metricVocabulary'
import { formatMsValue, formatNumber, type ReportKpiID } from '../runReportModel'
import { otherRequestsLabel, otherRequestsOpenByDefault, shortAutomaticName } from '../transactionCollapseModel'
import { reportScope, scopeLead } from './filterScope'
import { finishSnapshot, snapshotFact, snapshotTable, truncationNote } from './stageCapture'
import type { BlockContext, BlockSnapshot, ReportBlock, ReportBlockView, SnapshotColumn, SnapshotFact } from './types'

/**
 * The group breakdown block (card.group_breakdown): the card's table by
 * group and transaction, or by load stage (the page's `viewState.stage`,
 * held in a definition as `mode`). The card has no sort.
 */
export interface GroupBreakdownBlockView {
  mode?: 'groups' | 'stages'
}

const MODES = ['groups', 'stages'] as const
/** The KPIs the table's whole-run row carries; the rest are run facts (RunReportGroupBreakdown). */
const TABLE_KPIS = new Set(['avgLatency', 'p95', 'p99', 'errorRate'])

export function pickGroupBreakdownView(raw: object | undefined): GroupBreakdownBlockView {
  const source = (raw ?? {}) as Record<string, unknown>
  // 'groups' is the default view: nothing to hold.
  if (MODES.includes(source.mode as never)) return source.mode === 'stages' ? { mode: 'stages' } : {}
  return source.stage === true ? { mode: 'stages' } : {}
}

function approx(quality: string | undefined, value: number | null | undefined, text: string): string {
  return percentileQualityDescription(quality) && typeof value === 'number' ? `≈ ${text}` : text
}

function statCells(stats: GroupBreakdownStats | undefined, delta: (id: ReportKpiID) => string = () => ''): string[] {
  return [
    formatMetric('count', stats?.transactions),
    formatNumber(stats?.errors, 0),
    `${formatMetric('errorRate', stats?.error_pct, false)}${delta('errorRate')}`,
    `${formatMetric('avgResponseTime', stats?.avg_response_ms, false)}${delta('avgLatency')}`,
    formatMetric('p90', stats?.p90_ms, false),
    `${approx(stats?.percentile_quality, stats?.p95_ms, formatMetric('p95', stats?.p95_ms, false))}${delta('p95')}`,
    formatMsValue(stats?.max_response_ms),
    formatMetric('throughputAverage', stats?.average_rate_per_second, false),
  ]
}

function itemNoun(ctx: BlockContext): string {
  return ctx.population === 'action' ? 'Request' : ctx.population === 'transaction' ? 'Transaction' : 'Record'
}

function groupsSnapshot(ctx: BlockContext, notes: string[]): Omit<BlockSnapshot, 'ref'> {
  const report = ctx.report!
  const filtered = reportScope(ctx)
  const groupScope = { lead: scopeLead(filtered.parts, 'whole captured run'), notes: filtered.notes }
  const collapse = ctx.scoreboard.collapse
  const breakdown = groupBreakdown(report, ctx.population, collapse)
  const noun = itemNoun(ctx).toLowerCase()
  const kpiById = new Map(ctx.kpis.map(kpi => [kpi.id, kpi]))
  const delta = (id: ReportKpiID) => kpiById.get(id)?.delta ? ` (${kpiById.get(id)!.delta})` : ''
  const displayName = (name: string) => report.by_transaction?.[name]?.origin === 'auto_request' ? shortAutomaticName(name) : name
  const rows: string[][] = [['Whole run', ...statCells(breakdown.overall, delta)]]
  const itemRow = (item: GroupBreakdownItem, nested = false, group?: string) => [
    `${nested ? `↳ ${shortAutomaticName(item.name)}` : displayName(item.name)}${group !== undefined && !breakdown.ungrouped ? ` · ${groupBreakdownLabel(group)}` : ''}`,
    ...statCells(item.stats),
  ]
  for (const group of breakdown.groups) {
    const label = breakdown.ungrouped ? 'All groups' : groupBreakdownLabel(group.name)
    const size = `${group.items.length.toLocaleString('en-US')} ${group.items.length === 1 ? noun : `${noun}s`}`
    rows.push(group.totals ? [`${label} (${size})`, ...statCells(group.totals)] : [`${label} (${size})`, 'Group totals are not in this report.', '', '', '', '', '', '', ''])
    for (const item of group.items) {
      rows.push(itemRow(item))
      if (item.nested) rows.push(itemRow(item.nested, true))
    }
  }
  if (breakdown.otherRequests.length) {
    rows.push([otherRequestsLabel(breakdown.otherRequests.length), 'Each row is counted in its own group\'s totals.', '', '', '', '', '', '', ''])
    // As the card: listed when one of them failed or came near its limit, else folded.
    const open = otherRequestsOpenByDefault(breakdown.otherRequests.map(item => report.sla_rows?.[item.name] ? slaRowStatusKind(report.sla_rows[item.name]) : undefined))
    if (open) for (const item of breakdown.otherRequests) rows.push(itemRow(item, false, item.group ?? ''))
    else notes.push(`${otherRequestsLabel(breakdown.otherRequests.length)}: automatic per-request rows not shown beneath a transaction are folded, as on the page.`)
  }
  const columns: SnapshotColumn[] = [
    { label: `Group / ${noun}` },
    { label: metricLabel('count', 'column'), numeric: true },
    { label: 'Errors', numeric: true },
    { label: metricLabel('errorRate', 'column'), numeric: true },
    { label: metricLabel('avgResponseTime', 'column'), numeric: true },
    { label: metricLabel('p90', 'column'), numeric: true },
    { label: metricLabel('p95', 'column'), numeric: true },
    { label: 'Max (ms)', numeric: true },
    { label: metricLabel('throughputAverage', 'column'), numeric: true },
  ]
  const { table, truncated } = snapshotTable(columns, rows, { caption: `Results by group and ${noun}` })
  if (truncated) notes.push(truncationNote(rows.length - truncated, truncated))
  if (breakdown.ungrouped && rows.length > 1) notes.push('This report has no per-group breakdown, so each row covers every group.')
  if (collapse && collapse.basis !== 'none' && ctx.population === 'transaction') {
    notes.push('One row per script transaction: a transaction that sends exactly one request shows it beneath, other automatic per-request rows are under Other requests. The whole-run row counts script transactions only; group totals include every recorded row.')
  }
  if (breakdown.truncated) notes.push('This run recorded more group and name pairs than the report keeps; some rows are missing. Group totals and the whole-run row cover every record.')
  if (rows.length === 1 && breakdown.groups.length === 0) notes.push(`No ${ctx.populationLabel.toLowerCase()} were recorded.`)
  return finishSnapshot({
    scope: `${ctx.populationLabel} · ${groupScope.lead} · by group and ${noun}`,
    facts: runFacts(ctx),
    tables: [table],
    notes: [...groupScope.notes, ...notes],
  })
}

function runFacts(ctx: BlockContext): SnapshotFact[] {
  return ctx.kpis.filter(kpi => !TABLE_KPIS.has(kpi.id)).map(kpi => snapshotFact(
    kpi.label,
    `${percentileQualityDescription(kpi.percentileQuality) ? '≈ ' : ''}${kpi.value}${kpi.delta ? ` (${kpi.delta} vs baseline)` : ''}`,
    kpi.tone === 'good' ? 'good' : kpi.tone === 'warn' ? 'warn' : kpi.tone === 'danger' ? 'bad' : 'neutral',
  ))
}

function stagesSnapshot(ctx: BlockContext, stages: readonly RunArchiveLoadLevelSummary[], notes: string[]): Omit<BlockSnapshot, 'ref'> {
  const pct = (level: RunArchiveLoadLevelSummary, id: 'p50' | 'p90' | 'p95' | 'p99', value: number | undefined) => approx(level.percentile_quality, value, formatMetric(id, value, false))
  const rows = stages.map(level => [
    level.group === '__total__' ? 'Total' : level.group,
    `${level.name}${level.partial ? ' (partial)' : ''}`,
    formatMetric('vusers', level.target_vusers),
    formatTimeCompact(level.observed_duration_seconds),
    level.requests.toLocaleString('en-US'),
    level.errors.toLocaleString('en-US'),
    formatMetric('errorRate', level.error_rate_pct, false),
    formatMetric('throughput', level.throughput, false),
    pct(level, 'p50', level.p50_ms),
    pct(level, 'p90', level.p90_ms),
    pct(level, 'p95', level.p95_ms),
    pct(level, 'p99', level.p99_ms),
  ])
  const columns: SnapshotColumn[] = [
    { label: 'Group' },
    { label: 'Stage' },
    { label: metricLabel('vusers', 'column'), numeric: true },
    { label: 'Observed' },
    { label: 'Requests', numeric: true },
    { label: 'Errors', numeric: true },
    { label: metricLabel('errorRate', 'column'), numeric: true },
    { label: metricLabel('throughput', 'column'), numeric: true },
    { label: metricLabel('p50', 'column'), numeric: true },
    { label: metricLabel('p90', 'column'), numeric: true },
    { label: metricLabel('p95', 'column'), numeric: true },
    { label: metricLabel('p99', 'column'), numeric: true },
  ]
  const { table, truncated } = snapshotTable(columns, rows, { caption: 'Performance by load stage' })
  if (truncated) notes.push(truncationNote(rows.length - truncated, truncated))
  // The stages are the slice's (the window, VUsers range and groups); the selected items do not split them.
  const sliced = reportScope(ctx, { slice: true })
  const stageScope = { lead: sliced.parts.join(' · '), notes: sliced.notes }
  return finishSnapshot({
    scope: `Performance by load stage · ${stageScope.lead ? `${stageScope.lead} · ` : ''}${stages.length.toLocaleString('en-US')} stage${stages.length === 1 ? '' : 's'} · retained interval metrics for each stepped concurrency stage and aggregate load level`,
    facts: runFacts(ctx),
    tables: [table],
    notes: [...stageScope.notes, ...notes],
  })
}

export async function snapshotGroupBreakdown(ctx: BlockContext, view: GroupBreakdownBlockView): Promise<Omit<BlockSnapshot, 'ref'>> {
  if (!ctx.report) throw new Error('The report has not loaded yet.')
  const notes: string[] = []
  const stages = ctx.report.load_level_summaries ?? []
  if (view.mode === 'stages') {
    if (stages.length) return stagesSnapshot(ctx, stages, notes)
    // As the card: a run without load stages shows its groups.
    notes.push('This run has no load stages; the results by group are shown.')
  }
  return groupsSnapshot(ctx, notes)
}

export const groupBreakdownBlock: ReportBlock<GroupBreakdownBlockView> = {
  id: 'card.group_breakdown',
  defaultView: {},
  pickView: pickGroupBreakdownView,
  toDefinitionView: view => view.mode === 'stages' ? { mode: 'stages' } : undefined,
  fromDefinitionView: (view: ReportBlockView | undefined) => view?.mode === 'stages' ? { mode: 'stages' } : {},
  available: ctx => Boolean(ctx.report),
  snapshot: (ctx, view) => snapshotGroupBreakdown(ctx, view),
}
