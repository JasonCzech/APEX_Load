import type { RunArchiveEvidenceTier, RunArchiveReport } from '../../types'

// The evidence tiers that observe the system under test, as the server's
// sut_unobserved insight reads them (pkg/api/report_insights.go): keep in step.
const SUT_MONITOR_TIERS = new Set(['external_metrics', 'elk_evidence', 'dynatrace_evidence', 'monitor_points', 'monitor_diagnostics', 'oracle_db_metrics'])

/**
 * Whether the run observed the system under test (PT2.14), by the same rule
 * as the server's sut_unobserved insight. Observed means data: an observing
 * evidence tier with records, or imported dashboard panels frozen with the
 * report. A monitor source that was configured but returned nothing is
 * 'no-data'; a run with no source at all is 'unattached'.
 */
export type SystemUnderTestState = 'observed' | 'no-data' | 'unattached'

/** The observing evidence tiers that hold records. */
export function observingEvidenceTiers(report: RunArchiveReport | null | undefined): RunArchiveEvidenceTier[] {
  return (report?.evidence_tiers ?? []).filter(tier => SUT_MONITOR_TIERS.has(tier.tier) && (tier.count ?? 0) > 0)
}

function hasDashboardPanels(report: RunArchiveReport): boolean {
  const panels = (report as RunArchiveReport & { dashboard_panels?: { dashboards?: { panels?: unknown[] }[] } | null }).dashboard_panels
  return Boolean(panels?.dashboards?.some(dashboard => (dashboard.panels?.length ?? 0) > 0))
}

export function systemUnderTestState(report: RunArchiveReport | null | undefined): SystemUnderTestState {
  if (!report) return 'unattached'
  if (observingEvidenceTiers(report).length > 0 || hasDashboardPanels(report)) return 'observed'
  // An archive from before evidence tiers: the records the tiers count.
  if (!report.evidence_tiers && (report.monitor_diagnostics?.length || report.elk_samples?.length || report.dynatrace_evidence?.length)) return 'observed'
  return (report.manifest?.monitor_coverage?.length ?? 0) > 0 ? 'no-data' : 'unattached'
}

/**
 * Whether the archive's monitor evidence card has anything to show: the
 * configured sources (with their coverage), monitor diagnostics, Elastic
 * samples or Dynatrace records. Metric SLAs are read in Performance.
 */
export function monitorEvidenceCount(report: RunArchiveReport | null | undefined): number {
  if (!report) return 0
  return (report.manifest?.monitor_coverage?.length ?? 0)
    + (report.monitor_diagnostics?.length ?? 0)
    + (report.elk_samples?.length ?? 0)
    + (report.dynatrace_evidence?.length ?? 0)
}
