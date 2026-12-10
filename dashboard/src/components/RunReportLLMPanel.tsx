import type { LLMBandSummary, LLMGoldenPromptVarianceRow, RunArchiveLLMLengthBandStats, RunArchiveLLMReport } from '../types'
import { formatFixed } from '../utils/numberFormat'
import CapacitySweepPanel from './CapacitySweepPanel'
import LLMComparisonPanel from './LLMComparisonPanel'
import LLMLatencyBreakdown from './LLMLatencyBreakdown'
import { formatPercentiles, normalizeBands, resolveReportSummary } from './runReportLLMModel'

export default function RunReportLLMPanel({ report }: { report?: RunArchiveLLMReport }) {
  if (!report) return null
  const summary = resolveReportSummary(report)
  if (!summary || summary.requests <= 0) return null
  const { by_model, by_action, by_input_band, by_length_band, golden_prompts, golden_prompt_variance, golden_prompt_drift } = report
  const modelEntries = Object.entries(by_model || {})
  const actionEntries = Object.entries(by_action || {})
  const bandEntries: (LLMBandSummary & Partial<RunArchiveLLMLengthBandStats>)[] = normalizeBands(by_input_band, by_length_band)
  const goldenEntries: LLMGoldenPromptVarianceRow[] = golden_prompts || golden_prompt_variance || golden_prompt_drift?.items || []

  return (
    <details className="run-report-panel llm-diagnostics-panel" open>
      <summary>LLM inference diagnostics</summary>
      <p className="run-report-muted">
        Prefill time to first token (TTFT), decode time per output token (TPOT), token throughput, and input-length bands observed across inference requests in this run.
        {summary.tokens_estimated ? ' Token counts include client-side ~4-byte estimates where server usage was omitted.' : ''}
      </p>
      <div className="run-report-table-wrap" tabIndex={0} role="region" aria-label="LLM inference summary">
        <table className="run-report-table" aria-label="LLM inference summary">
          <thead>
            <tr>
              {[
                'Requests',
                'Streaming',
                'TTFT (P50 / P95 / P99)',
                'TPOT (P50 / P95 / P99)',
                'E2E (P50 / P95 / P99)',
                'System output tok/s',
                'Per-request tok/s P50',
                'Prompt tokens',
                'Output tokens',
                'Reasoning tokens',
                'Cached tokens',
                'Cache hit ratio',
                'Truncated',
                'Refused',
                'Stalled',
                'Throttled (429)',
              ].map(label => (
                <th key={label} scope="col">
                  {label}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            <tr>
              <td>{summary.requests}</td>
              <td>{summary.streaming_requests ?? summary.streamed_requests ?? 0}</td>
              <td>{formatPercentiles(summary.ttft_ms, ' ms', report.ttft)}</td>
              <td>{formatPercentiles(summary.tpot_ms, ' ms/tok', report.tpot)}</td>
              <td>{formatPercentiles(summary.e2e_ms, ' ms', report.e2e)}</td>
              <td>{formatFixed(summary.system_output_tps ?? report.output_tokens_per_sec ?? 0, 2)}</td>
              <td>{formatFixed(summary.output_tps?.p50 ?? 0, 2)}</td>
              <td>{summary.prompt_tokens ?? 0}</td>
              <td>{summary.output_tokens ?? summary.completion_tokens ?? 0}</td>
              <td>{summary.reasoning_tokens ?? 0}</td>
              <td>{summary.cached_tokens ?? 0}</td>
              <td>{formatFixed((summary.cache_hit_ratio ?? 0) * 100, 1)}%</td>
              <td>{summary.truncated ?? summary.truncated_requests ?? 0}</td>
              <td>{summary.refused ?? 0}</td>
              <td>{summary.stalls ?? 0}</td>
              <td>{summary.throttled_429 ?? summary.throttled_requests ?? 0}</td>
            </tr>
          </tbody>
        </table>
      </div>

      {bandEntries.length > 0 && (
        <section aria-label="LLM input length bands">
          <h3>Latency by prompt length band</h3>
          <div className="run-report-table-wrap" tabIndex={0} role="region" aria-label="Latency by prompt length band">
            <table className="run-report-table">
              <thead>
                <tr>
                  {['Input band', 'Requests', 'Prompt tokens', 'Output tokens', 'TTFT (P50 / P95 / P99)', 'TPOT (P50 / P95 / P99)', 'E2E (P50 / P95 / P99)'].map(label => (
                    <th key={label} scope="col">
                      {label}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {bandEntries.map(band => {
                  const bs = band.summary
                  return (
                    <tr key={band.band}>
                      <th scope="row">{band.band}</th>
                      <td>{bs?.requests ?? band.requests ?? 0}</td>
                      <td>{bs?.prompt_tokens ?? band.prompt_tokens ?? 0}</td>
                      <td>{bs?.output_tokens ?? band.completion_tokens ?? 0}</td>
                      <td>{formatPercentiles(bs?.ttft_ms, ' ms', band.ttft)}</td>
                      <td>{formatPercentiles(bs?.tpot_ms, ' ms/tok', band.tpot)}</td>
                      <td>{formatPercentiles(bs?.e2e_ms, ' ms', band.e2e)}</td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        </section>
      )}

      {modelEntries.length > 0 && (
        <section aria-label="LLM breakdown by model">
          <h3>Breakdown by model</h3>
          <div className="run-report-table-wrap" tabIndex={0} role="region" aria-label="Breakdown by model">
            <table className="run-report-table">
              <thead>
                <tr>
                  {['Model', 'Requests', 'TTFT (P50 / P95 / P99)', 'TPOT (P50 / P95 / P99)', 'Prompt tokens', 'Output tokens', 'Truncated', 'Throttled (429)'].map(label => (
                    <th key={label} scope="col">
                      {label}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {modelEntries.map(([model, m]) => (
                  <tr key={model}>
                    <th scope="row">{model}</th>
                    <td>{m.requests}</td>
                    <td>{formatPercentiles(m.ttft_ms, ' ms', m.ttft)}</td>
                    <td>{formatPercentiles(m.tpot_ms, ' ms/tok', m.tpot)}</td>
                    <td>{m.prompt_tokens ?? 0}</td>
                    <td>{m.output_tokens ?? m.completion_tokens ?? 0}</td>
                    <td>{m.truncated ?? m.truncated_requests ?? 0}</td>
                    <td>{m.throttled_429 ?? m.throttled_requests ?? 0}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}

      {actionEntries.length > 0 && (
        <section aria-label="LLM breakdown by action">
          <h3>Breakdown by action</h3>
          <div className="run-report-table-wrap" tabIndex={0} role="region" aria-label="Breakdown by action">
            <table className="run-report-table">
              <thead>
                <tr>
                  {['Action', 'Requests', 'TTFT (P50 / P95 / P99)', 'TPOT (P50 / P95 / P99)', 'Prompt tokens', 'Output tokens'].map(label => (
                    <th key={label} scope="col">
                      {label}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {actionEntries.map(([action, a]) => (
                  <tr key={action}>
                    <th scope="row">{action}</th>
                    <td>{a.requests}</td>
                    <td>{formatPercentiles(a.ttft_ms, ' ms', a.ttft)}</td>
                    <td>{formatPercentiles(a.tpot_ms, ' ms/tok', a.tpot)}</td>
                    <td>{a.prompt_tokens ?? 0}</td>
                    <td>{a.output_tokens ?? a.completion_tokens ?? 0}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}

      {goldenEntries.length > 0 && (
        <section aria-label="Golden prompt variance">
          <h3>Golden prompt output variance</h3>
          <div className="run-report-table-wrap" tabIndex={0} role="region" aria-label="Golden prompt output variance">
            <table className="run-report-table">
              <thead>
                <tr>
                  {['Prompt ID', 'Samples', 'Mean output tokens', 'Min / max output tokens', 'Stddev', 'Coefficient of variation'].map(label => (
                    <th key={label} scope="col">
                      {label}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {goldenEntries.map(gp => {
                  const id = gp.prompt_id ?? gp.name ?? 'golden_prompt'
                  const minTok = gp.min_output_tokens ?? gp.min_completion_tokens ?? 0
                  const maxTok = gp.max_output_tokens ?? gp.max_completion_tokens ?? 0
                  const meanTok = gp.mean_output_tokens ?? gp.avg_completion_tokens
                  return (
                    <tr key={id}>
                      <th scope="row">{id}</th>
                      <td>{gp.samples}</td>
                      <td>{meanTok !== undefined ? formatFixed(meanTok, 1) : '—'}</td>
                      <td>
                        {minTok} / {maxTok}
                      </td>
                      <td>{formatFixed(gp.stddev_output_tokens ?? 0, 2)}</td>
                      <td>{formatFixed(((gp.cv ?? gp.length_drift_ratio) ?? 0) * 100, 1)}%</td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        </section>
      )}

      <CapacitySweepPanel sweep={report.capacity_sweep} />
      <LLMLatencyBreakdown decomposition={report.latency_decomposition} />
      <LLMComparisonPanel comparison={report.comparison} />
    </details>
  )
}
