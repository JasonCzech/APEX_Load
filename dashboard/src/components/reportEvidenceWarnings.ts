import type { RunArchiveReport } from '../types'
import { rcaValidityReasonLabel } from './rca/rcaModel'

/** Evidence qualifications are independent of whether recorded requests had errors. */
export function reportEvidenceWarnings(report: RunArchiveReport): string[] {
  const warnings = (report.completeness?.findings || [])
    .filter(finding => ['critical', 'high', 'warning'].includes(finding.severity.toLowerCase()))
    .map(finding => finding.message)
  if (!report.manifest?.termination_reason || !report.manifest?.provenance?.started_at || !report.manifest?.completed_at) {
    warnings.push('Run timing or termination evidence is incomplete; completion of the planned workload is unverified.')
  }
  const planned = report.manifest?.provenance?.total_vusers
  if (planned && (report.overview?.peak_active_vusers ?? planned) < planned) {
    warnings.push(`Observed peak load was ${report.overview.peak_active_vusers} of ${planned} planned VUsers. Review workload coverage before accepting performance results.`)
  }
  if (report.overview?.transactions !== undefined && report.overview.transactions < 100) {
    warnings.push(`Only ${report.overview.transactions} archive records were captured. This small sample does not establish representative performance.`)
  }
  // A run its load generators or telemetry could not carry is not
  // acceptance evidence, whatever its numbers say.
  const validity = report.validity
  if (validity && (validity.verdict === 'suspect' || validity.verdict === 'invalid')) {
    const reasons = (validity.reasons || []).slice(0, 3).map(rcaValidityReasonLabel)
    warnings.push(`Run validity is ${validity.verdict}${reasons.length ? `: ${reasons.join('; ')}` : ''}. Symptoms may come from the load generators rather than the system under test.`)
  }
  // UDP drops in a load generator's own pod during the run.
  for (const evidence of report.host_network || []) if (evidence.warning) warnings.push(evidence.warning)
  // Exact-3 requests to an origin that failed its QUIC handshake cannot fall back to TCP.
  const preflight = report.http3_preflight
  const exactFailures = preflight && !preflight.blocked ? (preflight.results || []).filter(result => result.policy === '3' && !result.ok && !result.skipped).length : 0
  if (exactFailures > 0) warnings.push(`${exactFailures.toLocaleString()} exact HTTP/3 origin check${exactFailures === 1 ? '' : 's'} failed before the run started; those requests cannot fall back to TCP.`)
  return [...new Set(warnings)]
}
