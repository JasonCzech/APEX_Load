import type { RunArchiveReport } from '../../types'
import { formatFixed } from '../../utils/numberFormat'
import { rcaValidityLabel, rcaValidityReasonLabel } from '../rca/rcaModel'

export type ConfidenceLevel = 'high' | 'review' | 'low'

/** Where an item's evidence is reviewed: Setup & evidence, or the run's diagnostics. */
export type ConfidenceTarget = 'evidence' | 'diagnostics'

export interface ConfidenceItem {
  label: string
  /** The points this finding took off the evidence coverage score. */
  penaltyPct?: number
  detail: string
  target: ConfidenceTarget
}

export interface ConfidenceSummary {
  level: ConfidenceLevel
  /** Evidence coverage as a whole percentage, 0–100; undefined when the archive recorded no score. */
  scorePct?: number
  items: ConfidenceItem[]
  telemetryWarnings: number
  /** The run validity verdict when it was judged (valid, suspect or invalid). */
  validity?: string
  /** The archive recorded a score below 100 without the findings behind it. */
  breakdownMissing: boolean
}

export const CONFIDENCE_LEVEL_LABELS: Record<ConfidenceLevel, string> = {
  high: 'High',
  review: 'Review',
  low: 'Low',
}

/** Below this evidence coverage a run's results cannot carry an acceptance decision. */
const LOW_SCORE_PCT = 70

// archive_writer carries the run's terminal error, so it reads as one (as the
// server's completenessDimensionLabel names it).
function dimensionLabel(dimension: string): string {
  if (dimension.trim() === 'archive_writer') return 'Run error'
  const words = dimension.trim().replace(/[_-]+/g, ' ').toLowerCase()
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : 'Evidence'
}

/**
 * confidenceSummary gathers what qualifies a run's results: the evidence
 * coverage score with each finding and its penalty, the telemetry validity
 * findings, and the run validity. High is full coverage with no telemetry
 * warning; low is coverage below 70% or an invalid run; anything else needs
 * review. A suspect run needs review whatever its coverage.
 */
export function confidenceSummary(report: RunArchiveReport | null | undefined): ConfidenceSummary {
  const completeness = report?.completeness
  // The level is judged on the whole percentage the chip shows, so 69.6 reads
  // "Review — 70% evidence" and 99.6 "High — 100% evidence", never a level
  // the shown figure contradicts.
  const scorePct = typeof completeness?.score_pct === 'number' && Number.isFinite(completeness.score_pct) ? Math.round(completeness.score_pct) : undefined
  const items: ConfidenceItem[] = (completeness?.findings || []).map(finding => ({
    label: dimensionLabel(finding.dimension || ''),
    ...(finding.penalty > 0 ? { penaltyPct: finding.penalty } : {}),
    detail: finding.message,
    target: 'evidence' as const,
  }))
  const breakdownMissing = scorePct !== undefined && scorePct < 100 && items.length === 0
  if (breakdownMissing) {
    items.push({
      label: 'Breakdown not recorded',
      detail: `The archive recorded ${formatFixed(scorePct, 0)}% evidence coverage without the findings behind it.`,
      target: 'evidence',
    })
  }

  const telemetryItems: ConfidenceItem[] = (report?.manifest?.telemetry_validity_findings || [])
    .filter(finding => finding.compliant !== true)
    .map(finding => ({
      label: 'Telemetry',
      detail: finding.summary || finding.criterion || 'A telemetry validity check did not pass.',
      target: 'evidence' as const,
    }))
  if (report?.telemetry_acceptance?.outcome === 'fail') {
    const reasons = (report.telemetry_acceptance.reasons || []).filter(Boolean)
    telemetryItems.push({
      label: 'Telemetry acceptance',
      detail: reasons.length ? `Failed: ${reasons.join('; ')}` : 'The run failed its telemetry acceptance policy.',
      target: 'evidence',
    })
  }
  items.push(...telemetryItems)

  const verdict = report?.validity?.verdict
  const validity = verdict && verdict !== 'unknown' ? verdict : undefined
  if (validity) {
    const reasons = (report?.validity?.reasons || []).filter(Boolean).slice(0, 3).map(rcaValidityReasonLabel)
    items.push({
      label: 'Run validity',
      detail: `${rcaValidityLabel(validity)}${reasons.length ? `: ${reasons.join('; ')}` : ''}.`,
      target: 'diagnostics',
    })
  }

  const telemetryWarnings = telemetryItems.length
  let level: ConfidenceLevel = 'review'
  if ((scorePct !== undefined && scorePct < LOW_SCORE_PCT) || validity === 'invalid') level = 'low'
  else if (scorePct !== undefined && scorePct >= 100 && telemetryWarnings === 0 && validity !== 'suspect') level = 'high'
  return { level, scorePct, items, telemetryWarnings, validity, breakdownMissing }
}

/** The chip's one line: "Confidence: Review — 85% evidence, 1 telemetry warning". */
export function confidenceChipText(summary: ConfidenceSummary): string {
  const parts = [summary.scorePct === undefined ? 'evidence coverage not recorded' : `${formatFixed(summary.scorePct, 0)}% evidence`]
  if (summary.telemetryWarnings > 0) parts.push(`${summary.telemetryWarnings.toLocaleString()} telemetry ${summary.telemetryWarnings === 1 ? 'warning' : 'warnings'}`)
  if (summary.validity === 'invalid' || summary.validity === 'suspect') parts.push(rcaValidityLabel(summary.validity).toLowerCase())
  return `Confidence: ${CONFIDENCE_LEVEL_LABELS[summary.level]} — ${parts.join(', ')}`
}

