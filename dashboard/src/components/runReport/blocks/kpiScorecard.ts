import { percentileQualityDescription } from '../../../utils/percentileQuality'
import type { ReportKpi } from '../runReportModel'
import { clipText } from './snapshotText'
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
  return {
    scope: clipText(`${ctx.populationLabel} · whole run`, REPORT_LIMITS.scopeBytes),
    captured_at: new Date().toISOString(),
    facts: kpiFacts(ctx.kpis),
    notes: approximate ? ['≈ marks an approximate percentile: from a duration sketch or merged digests rather than every observation.'] : [],
  }
}

/** The KPI scorecard (card.kpi_scorecard) has no view: it always shows the whole run. */
export const kpiScorecardBlock: ReportBlock<Record<string, never>> = {
  id: 'card.kpi_scorecard',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: ctx => Boolean(ctx.report) && ctx.kpis.length > 0,
  snapshot: ctx => snapshotKpiScorecard(ctx),
}
