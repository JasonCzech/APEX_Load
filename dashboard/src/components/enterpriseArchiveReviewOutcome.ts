import type { DetectedSourceProtocol, EnterpriseArchiveFidelityReport, EnterpriseArchiveImportResult } from '../types/scriptImports'
import type { ReplayPreflight, ScriptDefinition } from '../types/scripts'
import { draftImportFindings, type ImportReadiness } from './importReviewIssues'
import { unsupportedDatabaseDriverIssue } from './protocolRuntimeOptions'
import { requirementsPreserveDestinationValues } from './secretBindingUtils'
import { withoutInactiveProxySecretNames } from './scriptSecretReferenceModel'

// The archive review's unsaved-work guard. An editor opened from the review
// keeps it when it returns there, since the review stays open behind it.
export const ENTERPRISE_ARCHIVE_REVIEW_GUARD_ID = 'enterprise-archive-import'

// pkg/convert/enterprisearchive DetectedReviewReasonDatabaseDriver: a
// database import routed review_only only because its driver is not linked
// in this build (decision 4).
const DATABASE_DRIVER_REVIEW_REASON = 'database_driver_not_in_build'

/**
 * The detected routing as the live draft has it. A database import held
 * review_only by its driver is executable again once the draft's driver is
 * changed to postgres or sqlite; every other routing is returned as is.
 */
export function withEffectiveImportMode<T extends DetectedSourceProtocol | null | undefined>(detected: T, script: ScriptDefinition | null | undefined): T {
  if (!detected || detected.import_mode !== 'review_only' || detected.review_reason !== DATABASE_DRIVER_REVIEW_REASON) return detected
  if (script?.protocol !== 'database' || unsupportedDatabaseDriverIssue(script)) return detected
  return { ...detected, import_mode: 'executable' }
}

// A fidelity blocker that restates a step gate: the converter's
// "<code> at <path>" line, or the bare code a guided repair writes
// (pkg/api import_repairs.go recomputedFidelityBlocker). Every other line is
// a converter sentence.
const GATE_BACKED_FIDELITY_BLOCKER = /^\S+( at \S+)?$/

// Initial archive reports may be copied to every generated lane. A gate-backed
// line is only a summary of the current lane's action findings, so rebuild those
// lines from its current gates. Keep converter sentences: repairing one lane
// must never erase an archive-level limitation or another lane's own gates.
export function archiveScriptFidelityReport(script: ScriptDefinition | null, result: EnterpriseArchiveImportResult | null): EnterpriseArchiveFidelityReport | null {
  const retained = script?.metadata?.import?.preserved?.fidelity_report
  const original = retained && typeof retained === 'object' && !Array.isArray(retained)
    ? retained as EnterpriseArchiveFidelityReport
    : result?.fidelity_report ?? result?.summary?.fidelity_report ?? null
  if (!script || !original) return original
  const archive = result?.fidelity_report ?? result?.summary?.fidelity_report
  const lanes = result?.scripts?.length ? result.scripts : result?.script ? [result.script] : []
  // A legacy response can contain a blocker only in its aggregate report. Do
  // not clear that evidence until a lane supplies an updated server report.
  const updated = archive && [...lanes, script].some(lane => {
    const report = lane.metadata?.import?.preserved?.fidelity_report
    if (!report || typeof report !== 'object' || Array.isArray(report)) return false
    const current = report as EnterpriseArchiveFidelityReport
    return current.promotion_status !== archive.promotion_status || JSON.stringify(current.blockers || []) !== JSON.stringify(archive.blockers || [])
  })
  if (!updated) return original
  const findings = draftImportFindings(script)
  const blockers = [...new Set([
    ...(original.blockers || []).filter(blocker => !GATE_BACKED_FIDELITY_BLOCKER.test(blocker)),
    ...findings.filter(finding => finding.gate === 'execution').map(finding => `${finding.code} at ${finding.action_path}`),
  ])]
  const replacedGates = original.blockers?.some(blocker => GATE_BACKED_FIDELITY_BLOCKER.test(blocker))
  const promotionStatus = blockers.length ? 'blocked' : replacedGates
    ? findings.some(finding => finding.gate === 'promotion') ? 'blocked' : 'promotable'
    : original.promotion_status
  return { ...original, blockers, promotion_status: promotionStatus }
}

interface ReviewState {
  result: EnterpriseArchiveImportResult | null
  savedResultScripts: Record<number, unknown>
  queuedResultScripts?: Record<number, unknown>
  reviewOptionsIdentity: string
  reviewGeneration: number
  replayReviewGeneration: number
  replayScriptIndex: number
  replayProjectId: string
  replayValidationLoading: boolean
  replayValidationSession: { status: string } | null
}

/**
 * @param inspectedReadiness the readiness a script's protected candidate
 *   reported when inspected, once one has answered.
 */
export function archiveReviewOutcome(item: ReviewState, optionsIdentity: string, projectId: string, inspectedReadiness?: (script: ScriptDefinition) => ImportReadiness | undefined): string {
  const result = item.result
  const scripts = result?.scripts?.length ? result.scripts : result?.script ? [result.script] : []
  const savedCount = scripts.filter((_, index) => Object.prototype.hasOwnProperty.call(item.savedResultScripts, index)).length
  const queuedCount = scripts.filter((_, index) => !Object.prototype.hasOwnProperty.call(item.savedResultScripts, index) && Boolean(item.queuedResultScripts?.[index])).length
  if (queuedCount > 0) return `Queued ${queuedCount} of ${scripts.length} for approval${savedCount ? `; saved ${savedCount}` : ''}`
  if (savedCount > 0) return savedCount === scripts.length ? 'Saved' : `Saved ${savedCount} of ${scripts.length}`
  if (item.reviewOptionsIdentity !== optionsIdentity) return 'Needs validation'
  if (!result) return 'Review required'
  const detected = result.detected_protocol ?? result.summary?.detected_protocol
  const protocol = scripts.length > 0 && scripts.every(script => withEffectiveImportMode(detected, script)?.import_mode === 'executable')
    ? withEffectiveImportMode(detected, scripts[0])
    : detected
  if (protocol?.import_mode === 'external_runner_required') return protocol.apexload_protocol === 'java_vuser' ? 'Needs runner / approval' : 'Review only'
  if (protocol && protocol.import_mode !== 'executable') return 'Review only'
  if (scripts.length === 0) return 'Review required'
  const reports = scripts.map(script => archiveScriptFidelityReport(script, result))
  // Promotion is also held by review codes that never refuse replay (a value
  // sent as placeholder text, a review decision) and by the converter's
  // archive-level sentences, which hold promotion and load-test launch only.
  // Only a blocker that names a step gate, or the runtime migration policy,
  // makes the held status a blocker.
  const promotionHeld = reports.some(report => report?.promotion_status === 'blocked')
  if (reports.some(report => report?.promotion_status === 'blocked' && (report.blockers || []).some(blocker => GATE_BACKED_FIDELITY_BLOCKER.test(blocker))) || result.summary?.migration_readiness?.blocked) return 'Blocker'
  if (scripts.some(script => {
    const preflight = (script.metadata?.import?.preserved?.replay_preflight ?? result.preflight) as ReplayPreflight | undefined
    // As the review counts credentials (importReviewFindings): an inspection's
    // readiness resolves secrets against the project, while a preflight
    // stamped without that resolver lists every project secret as missing, so
    // it counts only until an inspection answers.
    const readiness = inspectedReadiness?.(script)
    // A secret only a not-in-use proxy credential references never blocks.
    const unresolvedCredentials = readiness ? (readiness.unresolved_bindings ?? 0) > 0 : withoutInactiveProxySecretNames(preflight?.missing_secrets || [], script).length > 0
    // Missing variables block only through valid/checks: replay sends most as placeholder text.
    return preflight?.valid === false || unresolvedCredentials || preflight?.checks?.some(check => check.status === 'fail')
  })) return 'Blocker'
  const browserIndex = scripts.findIndex(script => script.protocol === 'browser')
  if (browserIndex >= 0) {
    const matches = item.replayReviewGeneration === item.reviewGeneration
      && item.replayScriptIndex === browserIndex && item.replayProjectId === projectId
    if (!matches) return 'Needs replay'
    const status = item.replayValidationSession?.status
    if (item.replayValidationLoading || status === 'queued' || status === 'running' || status === 'paused') return 'Replay in progress'
    if (status === 'failed' || status === 'stopped') return 'Needs replay retry'
    if (status === 'completed') return 'Review replay results'
    return 'Needs replay'
  }
  if ((result.secret_binding_requirements || []).some(requirement => !requirementsPreserveDestinationValues([requirement]))) return 'Needs credential review'
  if (promotionHeld) return 'Needs review'
  // Parameterization suggestions are optional and never hold back a save.
  return 'Ready to save'
}
