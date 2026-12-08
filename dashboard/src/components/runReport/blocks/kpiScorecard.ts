import { percentileQualityDescription } from '../../../utils/percentileQuality'
import type { ReportKpi } from '../runReportModel'
import { reportScope, scopeLead } from './filterScope'
import { clipText, orderNotes } from './snapshotText'
import { REPORT_LIMITS, type BlockContext, type BlockSnapshot, type ReportBlock, type SnapshotFact } from './types'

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

export async function snapshotKpiScorecard(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  const approximate = ctx.kpis.some(kpi => percentileQualityDescription(kpi.percentileQuality) !== undefined)
  // The tiles read the page's filtered report: its slice and the selected items.
  const filtered = reportScope(ctx)
  return {
    scope: clipText(`${ctx.populationLabel} · ${scopeLead(filtered.parts, 'whole run')}`, REPORT_LIMITS.scopeBytes),
    captured_at: new Date().toISOString(),
    facts: kpiFacts(ctx.kpis),
    notes: orderNotes([...filtered.notes, ...(approximate ? ['≈ marks an approximate percentile: from a duration sketch or merged digests rather than every observation.'] : [])]),
  }
}

/** The KPI scorecard (card.kpi_scorecard) has no view: it shows the page's filtered report, as the tiles do. */
export const kpiScorecardBlock: ReportBlock<Record<string, never>> = {
  id: 'card.kpi_scorecard',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: ctx => Boolean(ctx.report) && ctx.kpis.length > 0,
  snapshot: ctx => snapshotKpiScorecard(ctx),
}
