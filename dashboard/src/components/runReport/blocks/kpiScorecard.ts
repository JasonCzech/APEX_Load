import { percentileQualityDescription } from '../../../utils/percentileQuality'
import { buildKpiBreakdown, formatKpiBreakdownThroughput } from '../kpiScorecardModel'
import { formatMetric } from '../metricVocabulary'
import { formatMsValue, formatNumber, type ReportKpi } from '../runReportModel'
import { reportScope, scopeLead } from './filterScope'
import { clipText, orderNotes } from './snapshotText'
import { snapshotTable } from './stageCapture'
import { REPORT_LIMITS, type BlockContext, type BlockSnapshot, type ReportBlock, type ReportBlockView, type SnapshotFact, type SnapshotTable } from './types'

export interface KpiScorecardBlockView {
  mode?: 'group' | 'transaction'
}

const MODES = ['overall', 'group', 'transaction'] as const

export function pickKpiScorecardView(raw: object | undefined): KpiScorecardBlockView {
  const source = (raw ?? {}) as Record<string, unknown>
  const candidate = source.mode ?? source.kpiMode
  if (candidate === 'group' || candidate === 'transaction') return { mode: candidate }
  return {}
}

/** A KPI tile's tone as a snapshot fact's. */
const TONES: Record<ReportKpi['tone'], NonNullable<SnapshotFact['tone']>> = { neutral: 'neutral', good: 'good', warn: 'warn', danger: 'bad' }

/** One fact per KPI tile: its label, its value (an approximate percentile keeps its "≈"), and the baseline delta. */
export function kpiFacts(kpis: readonly ReportKpi[]): SnapshotFact[] {
  return kpis.slice(0, REPORT_LIMITS.factsPerBlock).map(kpi => {
    const approximate = percentileQualityDescription(kpi.percentileQuality) !== undefined
    // A goal tile's note is its attainment over the run, not a baseline delta.
    const note = !kpi.delta ? '' : kpi.id === 'goalTps' ? ` (${kpi.delta})` : ` (${kpi.delta} vs baseline)`
    const value = `${approximate ? '≈ ' : ''}${kpi.value}${note}`
    return {
      label: clipText(kpi.label, REPORT_LIMITS.factLabelBytes),
      value: clipText(value, REPORT_LIMITS.factValueBytes),
      tone: TONES[kpi.tone] ?? 'neutral',
    }
  })
}

export async function snapshotKpiScorecard(ctx: BlockContext, view: KpiScorecardBlockView = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  const approximate = ctx.kpis.some(kpi => percentileQualityDescription(kpi.percentileQuality) !== undefined)
  // The tiles read the page's filtered report: its slice and the selected items.
  const filtered = reportScope(ctx)
  const mode = view.mode
  const notes = [...filtered.notes]
  if (approximate) notes.push('≈ marks an approximate percentile: from a duration sketch or merged digests rather than every observation.')

  const tables: SnapshotTable[] = []
  let scopeBreakdown = ''
  if (mode === 'group' || mode === 'transaction') {
    const breakdown = buildKpiBreakdown(ctx.report, ctx.population, ctx.scoreboard.collapse, ctx.history, mode)
    const entityLower = breakdown?.entityLabel.toLowerCase() ?? mode
    scopeBreakdown = ` · by ${entityLower}`
    if (breakdown) {
      if (breakdown.rows.length > 0) {
        const columns = [
          { label: breakdown.entityLabel },
          { label: 'Count', numeric: true },
          { label: 'Avg (ms)', numeric: true },
          { label: 'P95 (ms)', numeric: true },
          { label: 'P99 (ms)', numeric: true },
          { label: 'Error rate', numeric: true },
          { label: breakdown.throughputLabel, numeric: true },
          ...(breakdown.hasPeakVusers ? [{ label: 'Peak VUsers', numeric: true }] : []),
        ]
        const approxVal = (quality: string | undefined, value: number | undefined, formatted: string) => (
          percentileQualityDescription(quality) && typeof value === 'number' ? `≈ ${formatted}` : formatted
        )
        const rows = breakdown.rows.map(row => [
          row.name,
          formatMetric('count', row.count),
          formatMsValue(row.avgMs),
          approxVal(row.percentileQuality, row.p95Ms, formatMsValue(row.p95Ms)),
          approxVal(row.percentileQuality, row.p99Ms, formatMsValue(row.p99Ms)),
          formatMetric('errorRate', row.errorPct),
          formatKpiBreakdownThroughput(row.throughput),
          ...(breakdown.hasPeakVusers ? [formatNumber(row.peakVusers, 0)] : []),
        ])
        const { table, truncated } = snapshotTable(columns, rows, { caption: `KPI scorecard breakdown by ${entityLower}` })
        if (table) {
          tables.push(table)
          if (truncated) notes.push(`Showing the first ${table.rows.length.toLocaleString('en-US')} of ${rows.length.toLocaleString('en-US')} ${entityLower} rows.`)
        }
      } else if (breakdown.ungroupedNote) {
        notes.push(breakdown.ungroupedNote)
      }
    }
  }

  return {
    scope: clipText(`${ctx.populationLabel} · ${scopeLead(filtered.parts, 'whole run')}${scopeBreakdown}`, REPORT_LIMITS.scopeBytes),
    captured_at: new Date().toISOString(),
    facts: kpiFacts(ctx.kpis),
    ...(tables.length ? { tables } : {}),
    notes: orderNotes(notes),
  }
}

/** The KPI scorecard (card.kpi_scorecard) keeps its breakdown mode (overall, group, transaction). */
export const kpiScorecardBlock: ReportBlock<KpiScorecardBlockView> = {
  id: 'card.kpi_scorecard',
  defaultView: {},
  pickView: pickKpiScorecardView,
  toDefinitionView: (view): ReportBlockView | undefined => (view.mode ? { mode: view.mode } : undefined),
  fromDefinitionView: view => (view?.mode && MODES.includes(view.mode as never) && view.mode !== 'overall' ? { mode: view.mode as 'group' | 'transaction' } : {}),
  available: ctx => Boolean(ctx.report) && ctx.kpis.length > 0,
  snapshot: (ctx, view) => snapshotKpiScorecard(ctx, view),
}
