import type { LLMCompareResult } from '../types'
import { formatFixed } from '../utils/numberFormat'
import { METRIC_LABELS } from '../metricLabels'
import { parseAppViewFromHash, scopeAppViewToWorkspace, viewToLocationHash, workspaceScopeForAppView } from '../appRouting'

export default function LLMComparisonPanel({ comparison }: { comparison?: LLMCompareResult }) {
  if (!comparison || !comparison.metrics || comparison.metrics.length === 0) return null
  const scope = workspaceScopeForAppView(parseAppViewFromHash(window.location.hash))
  const runHref = (testId: string) => viewToLocationHash(scopeAppViewToWorkspace({ page: 'report', testId }, scope))

  return (
    <section aria-label="LLM A/B comparison">
      <h3>A/B model and engine comparison</h3>
      <p className="run-report-muted">
        Baseline <a href={runHref(comparison.baseline_test_id)}>{comparison.baseline_test_id}</a>
        {comparison.baseline_model ? ` (${comparison.baseline_model})` : ''} vs candidate <a href={runHref(comparison.candidate_test_id)}>{comparison.candidate_test_id}</a>
        {comparison.candidate_model ? ` (${comparison.candidate_model})` : ''}.
        {comparison.workload_digest_matched ? ' Workload digest matched.' : ' Workload digest mismatch.'}
      </p>
      {comparison.warnings && comparison.warnings.length > 0 && (
        <ul className="run-report-muted">
          {comparison.warnings.map(w => (
            <li key={w}>{w}</li>
          ))}
        </ul>
      )}
      <div className="run-report-table-wrap" tabIndex={0} role="region" aria-label="LLM A/B comparison metrics">
        <table className="run-report-table">
          <thead>
            <tr>
              {['Metric', 'Baseline', 'Candidate', 'Delta', 'Delta %', '95% bootstrap CI', 'Direction'].map(label => (
                <th key={label} scope="col">
                  {label}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {comparison.metrics.map(m => (
              <tr key={m.metric}>
                <th scope="row">{(METRIC_LABELS as Record<string, { label: string }>)[m.metric]?.label || m.metric.replace(/_/g, ' ')}</th>
                <td>{formatFixed(m.baseline, 2)}</td>
                <td>{formatFixed(m.candidate, 2)}</td>
                <td>{formatFixed(m.delta, 2)}</td>
                <td>{formatFixed(m.delta_pct, 2)}%</td>
                <td>
                  {m.ci95_low !== undefined && m.ci95_high !== undefined
                    ? `[${formatFixed(m.ci95_low, 2)}, ${formatFixed(m.ci95_high, 2)}]`
                    : '—'}
                </td>
                <td>{m.direction}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  )
}
