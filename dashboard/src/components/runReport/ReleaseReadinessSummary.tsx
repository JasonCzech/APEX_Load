import type { RunArchiveReport } from '../../types'
import { formatFixed } from '../../utils/numberFormat'

/**
 * Above-the-fold answer for a release manager when the run has no acceptance
 * criteria: how it compares with the release's previous run. It is not a
 * pass/fail verdict. The risks are the Findings list's.
 */
export default function ReleaseReadinessSummary({ report }: { report: RunArchiveReport | null }) {
  if (!report) return null
  if (report.verdict && report.verdict.status !== 'Not assessed') return null
  const trend = report.release_trend
  const signed = (value: number) => `${value > 0 ? '+' : ''}${formatFixed(value, 1)}`
  const trendSentence = !trend
    ? 'No release trend is available for this run.'
    : !trend.has_baseline || !trend.baseline
      ? `This is the first comparable run in ${trend.release_name || 'this release'}; there is nothing earlier to compare against yet.`
      : trend.regressed
        ? `Regressed against ${trend.baseline.run_name}: ${(trend.regressions || []).join('; ') || 'see the release trend'}.`
        : `No regression against ${trend.baseline.run_name}${trend.deltas ? ` (average latency ${signed(trend.deltas.avg_response_pct_delta)}%, error rate ${signed(trend.deltas.error_pct_delta)} pts)` : ''}.`
  return <section className="run-report-panel release-readiness" aria-label="Release readiness">
    <h2>Release readiness</h2>
    <p className="run-report-muted">No acceptance criteria are set for this run, so there is no pass/fail verdict. Set SLAs on the scenario to get one. Until then:</p>
    <p><strong>Release trend:</strong> {trendSentence}{trend?.has_baseline && trend.note ? ` ${trend.note}` : ''}</p>
  </section>
}
