import type { RunArchiveReport } from '../../../types'
import { monitorEvidenceCount, observingEvidenceTiers, systemUnderTestState, type SystemUnderTestState } from '../infrastructureModel'
import { finishSnapshot, snapshotFact, snapshotTable, truncationNote } from './stageCapture'
import { unfilteredNote } from './filterScope'
import type { BlockContext, BlockSnapshot, ReportBlock, SnapshotFact } from './types'

/**
 * The Infrastructure section's system-under-test band (card.system_under_test):
 * whether the run observed the system under test, by the page's rule
 * (systemUnderTestState), the evidence that observed it, the monitor sources
 * and the dashboard panels frozen with the report. When nothing was observed
 * the snapshot states the caveat sentence the page shows (catalog `caveat`).
 * No figure: the band holds text and evidence tables, and the imported
 * dashboard panels are their own card (card.imported_dashboards).
 */
export type SystemUnderTestBlockView = Record<string, never>

/** The caveat sentence the page shows when the system under test was not observed. */
export function systemUnderTestCaveat(state: Exclude<SystemUnderTestState, 'observed'>): string {
  return state === 'no-data'
    ? 'Server-side monitoring was configured but returned no data. Server resources were not observed in this run.'
    : 'No server-side monitoring was attached. Server resources were not observed in this run.'
}

const STATE_LABELS: Record<SystemUnderTestState, string> = {
  observed: 'Observed',
  'no-data': 'Configured, no data returned',
  unattached: 'No monitoring attached',
}

type MonitorSource = { source_name?: string; source_id?: string; pack?: string; state?: string; reason?: string; required?: boolean }
type DashboardDigest = { title: string; panels: { title?: string }[] }

/** The dashboard panels frozen with the report (the page's archived digest). */
export function archivedDashboards(report: RunArchiveReport | null | undefined): DashboardDigest[] {
  return ((report as (RunArchiveReport & { dashboard_panels?: { dashboards?: { title?: string; panels?: { title?: string }[] }[] } | null }) | null | undefined)?.dashboard_panels?.dashboards ?? [])
    .map(dashboard => ({ title: dashboard.title ?? '', panels: dashboard.panels ?? [] }))
    .filter(dashboard => dashboard.panels.length > 0)
}

function monitorSources(report: RunArchiveReport | null | undefined): MonitorSource[] {
  const coverage = (report?.manifest as { monitor_coverage?: MonitorSource[] | null } | undefined)?.monitor_coverage
  return Array.isArray(coverage) ? coverage : []
}

export async function snapshotSystemUnderTest(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  const report = ctx.report
  const state = systemUnderTestState(report)
  const tiers = observingEvidenceTiers(report)
  const evidenceCount = monitorEvidenceCount(report)
  const dashboards = archivedDashboards(report)
  const sources = monitorSources(report)
  const dashboardsPresent = ctx.importedDashboardsPresent
  const observed = state === 'observed' || dashboardsPresent === true
  const facts: SnapshotFact[] = [
    snapshotFact('System under test', observed ? 'Observed' : STATE_LABELS[state], observed ? 'good' : 'warn'),
    // monitorEvidenceCount: configured sources plus monitor, Elastic and Dynatrace records (metric SLAs are read in Performance).
    snapshotFact('Monitor sources and records', evidenceCount > 0 ? evidenceCount.toLocaleString('en-US') : 'None captured'),
  ]
  if (dashboardsPresent !== null && dashboardsPresent !== undefined) facts.push(snapshotFact('Imported dashboards', dashboardsPresent ? 'Present for this run' : 'None for this run'))
  const notes: string[] = []
  const unfiltered = unfilteredNote(ctx, 'the server-side monitoring evidence')
  if (unfiltered) notes.push(unfiltered)
  if (observed) notes.push('Server-side monitoring captured over the run window.')
  else {
    notes.push(systemUnderTestCaveat(state as Exclude<SystemUnderTestState, 'observed'>))
    // The page decides only once its imported dashboards have answered; a builder opened elsewhere may not know yet.
    if (dashboardsPresent !== false) notes.push('Imported dashboards were not checked for this run when this was captured; open Infrastructure to check them.')
  }
  if (state === 'observed' && evidenceCount === 0 && tiers.length > 0) {
    notes.push('The server-side data is in the archive\'s evidence files under Setup & evidence, Raw evidence downloads.')
  }

  const tierTable = snapshotTable(
    [{ label: 'Evidence' }, { label: 'Records', numeric: true }],
    tiers.map(tier => [tier.label || tier.tier, (tier.count ?? 0).toLocaleString('en-US')]),
    { caption: 'Server-side evidence captured' },
  )
  const sourceTable = snapshotTable(
    [{ label: 'Source' }, { label: 'Pack' }, { label: 'State' }, { label: 'Reason' }],
    sources.map(source => [source.source_name || source.source_id || 'Monitor source', source.pack || '—', source.state || '—', source.reason || '—']),
    { caption: 'Monitor sources' },
  )
  const dashboardTable = snapshotTable(
    [{ label: 'Dashboard' }, { label: 'Panels' }],
    dashboards.map(dashboard => [dashboard.title || 'Dashboard', dashboard.panels.map(panel => panel.title).filter(Boolean).join(', ') || `${dashboard.panels.length} panels`]),
    { caption: 'Imported dashboard panels frozen with this report' },
  )
  for (const [table, what] of [[tierTable, 'evidence tiers'], [sourceTable, 'monitor sources'], [dashboardTable, 'dashboards']] as const) {
    if (table.truncated) notes.push(`${what}: ${truncationNote(table.table?.rows.length ?? 0, table.truncated)}`)
  }

  return finishSnapshot({
    scope: 'System under test · whole run',
    facts,
    tables: [tierTable.table, sourceTable.table, dashboardTable.table],
    notes,
  })
}

/**
 * Always available once the report is in: an unobserved system under test is
 * itself the finding (the caveat), as the page's band says.
 */
export const systemUnderTestBlock: ReportBlock<SystemUnderTestBlockView> = {
  id: 'card.system_under_test',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: ctx => Boolean(ctx.report),
  snapshot: ctx => snapshotSystemUnderTest(ctx),
}
