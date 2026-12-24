import type { MetricsHistoryPoint, RunArchiveReport } from '../../../types'
import { buildLoadImpactModel } from '../../loadImpactModel'
import { resolveReportSummary } from '../../runReportLLMModel'
import { anatomyStackRows, networkPhasesFallbackBar } from '../charts/anatomyStackModel'
import { connectionSummary } from '../charts/connectionPayloadModel'
import { runShapePoints } from '../charts/runShapeModel'
import { versionMixView } from '../httpVersionMixModel'
import { reportTargets } from '../reportTargetsModel'
import type { TransactionCollapse } from '../transactionCollapseModel'

// Whether a card has anything for a report, for the blocks whose rule is not
// a plain field check. Kept apart from the blocks (which pull in figure
// capture) so RunReportPage can ask the same rule for its "Add to report"
// controls and "Exactly what I see" without loading the registry.

type Report = RunArchiveReport | null | undefined

/** Connection counts or HTTP versions (card.connection). */
export function connectionReportAvailable(report: Report): boolean {
  const summary = connectionSummary(report?.time_anatomy, report?.network_phases)
  return summary.newCount + summary.reusedCount + summary.unknownCount > 0 || summary.versions.length > 0
}

/** Per-transaction anatomy rows under the charts' collapse, or the network-phases fallback bar (card.anatomy_stack). */
export function anatomyStackReportAvailable(report: Report, collapse?: TransactionCollapse): boolean {
  return anatomyStackRows(report?.time_anatomy, collapse).length > 0 || networkPhasesFallbackBar(report?.network_phases?.overall) !== null
}

/** Network phases or an HTTP version mix (card.network_phases). */
export function networkPhasesReportAvailable(report: Report): boolean {
  return Boolean(report?.network_phases?.overall) || versionMixView(report?.network_phases ?? undefined) !== null
}

/** LLM inference results with requests (card.llm). */
export function llmReportAvailable(report: Report): boolean {
  const llm = report?.llm ?? report?.llm_inference
  const summary = llm ? resolveReportSummary(llm) : undefined
  return Boolean(summary && summary.requests > 0)
}

/** At least one device session, opened or not (card.device_experience, MP7.1). */
export function deviceExperienceReportAvailable(report: Report): boolean {
  return (report?.device_experience?.devices?.length ?? 0) > 0
}

/** Resource peaks, host network facts or an HTTP/3 preflight (card.resource_peaks). */
export function resourcePeaksReportAvailable(report: Report): boolean {
  const preflight = report?.http3_preflight
  return Boolean(report?.resource_peaks) || (report?.host_network?.length ?? 0) > 0 || (preflight?.results?.length ?? 0) > 0 || (preflight?.unchecked?.length ?? 0) > 0
}

/** Whether the run kept a browser summary or document evidence (card.browser). */
export function browserMetricsAvailable(report: Report): boolean {
  return Boolean(report && (report.overview?.browser || report.browser_documents != null))
}

/** Recorded request targets (card.targets). */
export function targetsReportAvailable(report: Report): boolean {
  return reportTargets(report).length > 0
}

/** Load levels in the recorded history (card.load_impact). */
export function loadImpactHistoryAvailable(recordedHistory: readonly MetricsHistoryPoint[] | undefined): boolean {
  return buildLoadImpactModel([...(recordedHistory ?? [])]).rows.length > 0
}

/** P95 points in the page's history (card.run_shape). */
export function runShapeHistoryAvailable(history: readonly MetricsHistoryPoint[]): boolean {
  return runShapePoints([...history], 'p95').length > 0
}
