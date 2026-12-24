import type { LLMBandSummary, LLMGoldenPromptVarianceRow, RunArchiveLLMLengthBandStats, RunArchiveLLMReport, RunArchiveReport } from '../../../types'
import { METRIC_LABELS } from '../../../metricLabels'
import { formatFixed } from '../../../utils/numberFormat'
import { formatPercentiles, normalizeBands, resolveReportSummary } from '../../runReportLLMModel'
import { captureStageFigures, finishSnapshot, snapshotFact, snapshotTable, truncationNote, waitForStageCharts, type StageSnapshotOptions } from './stageCapture'
import { unfilteredNote } from './filterScope'
import { llmReportAvailable } from './availability'
import { REPORT_LIMITS, type BlockContext, type BlockSnapshot, type ReportBlock, type SnapshotFigure, type SnapshotTable } from './types'

/**
 * The LLM inference panel (card.llm, RunReportLLMPanel): the inference
 * summary and latency decomposition as facts, the breakdown tables in the
 * panel's columns, and the capacity sweep's latency-vs-load chart (the
 * panel's one SVG chart) captured from the stage when the run swept.
 */
export type LlmBlockView = Record<string, never>

/** The capacity sweep chart the stage draws (CapacitySweepPanel). */
export const CAPACITY_SWEEP_SELECTOR = 'svg[aria-label="Capacity sweep latency vs throughput chart"]'

/** The LLM report the panel draws: `llm`, else the older `llm_inference`. */
export function llmReport(report: RunArchiveReport | null | undefined): RunArchiveLLMReport | undefined {
  return report?.llm ?? report?.llm_inference
}

export function llmAvailable(ctx: Pick<BlockContext, 'report'>): boolean {
  return llmReportAvailable(ctx.report)
}

function hasSweep(report: RunArchiveLLMReport | undefined): boolean {
  return Boolean(report?.capacity_sweep?.levels?.length)
}

export async function snapshotLlm(ctx: BlockContext, host: HTMLElement | null, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  const report = llmReport(ctx.report)
  const summary = report ? resolveReportSummary(report) : undefined
  if (!report || !summary || summary.requests <= 0) throw new Error('the run has no LLM inference requests')
  const notes: string[] = []
  const unfiltered = unfilteredNote(ctx, 'the LLM inference results')
  if (unfiltered) notes.push(unfiltered)
  if (summary.tokens_estimated) notes.push('Token counts include client-side ~4-byte estimates where server usage was omitted.')

  // The summary row, one fact per column.
  const facts = [
    snapshotFact('Requests', String(summary.requests)),
    snapshotFact('Streaming', String(summary.streaming_requests ?? summary.streamed_requests ?? 0)),
    snapshotFact('TTFT (P50 / P95 / P99)', formatPercentiles(summary.ttft_ms, ' ms', report.ttft)),
    snapshotFact('TPOT (P50 / P95 / P99)', formatPercentiles(summary.tpot_ms, ' ms/tok', report.tpot)),
    snapshotFact('E2E (P50 / P95 / P99)', formatPercentiles(summary.e2e_ms, ' ms', report.e2e)),
    snapshotFact('System output tok/s', formatFixed(summary.system_output_tps ?? report.output_tokens_per_sec ?? 0, 2)),
    snapshotFact('Per-request tok/s P50', formatFixed(summary.output_tps?.p50 ?? 0, 2)),
    snapshotFact('Prompt tokens', String(summary.prompt_tokens ?? 0)),
    snapshotFact('Output tokens', String(summary.output_tokens ?? summary.completion_tokens ?? 0)),
    snapshotFact('Reasoning tokens', String(summary.reasoning_tokens ?? 0)),
    snapshotFact('Cached tokens', String(summary.cached_tokens ?? 0)),
    snapshotFact('Cache hit ratio', `${formatFixed((summary.cache_hit_ratio ?? 0) * 100, 1)}%`),
    snapshotFact('Truncated', String(summary.truncated ?? summary.truncated_requests ?? 0)),
    snapshotFact('Refused', String(summary.refused ?? 0)),
    snapshotFact('Stalled', String(summary.stalls ?? 0)),
    snapshotFact('Throttled (429)', String(summary.throttled_429 ?? summary.throttled_requests ?? 0)),
  ]
  // The end-to-end latency decomposition (LLMLatencyBreakdown), one fact per column.
  const decomposition = report.latency_decomposition
  const decompositionSamples = decomposition ? (decomposition.samples ?? decomposition.streamed_requests ?? decomposition.total_requests ?? 0) : 0
  if (decomposition && decompositionSamples > 0) {
    const queueMs = decomposition.server_queue_avg_ms ?? decomposition.server_avg_queue_ms ?? 0
    const prefillMs = decomposition.prefill_avg_ms ?? decomposition.server_avg_prefill_ms ?? 0
    const decodeMs = decomposition.decode_avg_ms ?? (decomposition.server_avg_decode_ms && decomposition.server_avg_decode_ms > 0 ? decomposition.server_avg_decode_ms : decomposition.client_avg_decode_ms) ?? 0
    const e2eMs = decomposition.total_e2e_avg_ms ?? decomposition.client_avg_e2e_ms ?? 0
    facts.push(
      snapshotFact('Network and gateway (ms)', formatFixed(decomposition.network_gateway_avg_ms, 1)),
      snapshotFact('Server queue (ms)', formatFixed(queueMs, 1)),
      snapshotFact('Prefill (ms)', formatFixed(prefillMs, 1)),
      snapshotFact('Decode (ms)', formatFixed(decodeMs, 1)),
      snapshotFact('Total E2E (ms)', formatFixed(e2eMs, 1)),
    )
    const estimate = decomposition.concurrency_estimate
    notes.push(`Latency decomposition source: ${decomposition.source} across ${decompositionSamples} streamed request(s).${estimate ? ` Little's Law in-flight concurrency: ${formatFixed(estimate.estimated_in_flight, 2)} total (${formatFixed(estimate.prefill_in_flight, 2)} prefill, ${formatFixed(estimate.decode_in_flight, 2)} decode).` : ''}`)
  }

  // The panel's tables, most telling first; a block holds up to REPORT_LIMITS.tablesPerBlock (six).
  const candidates: Array<{ name: string; built: { table?: SnapshotTable; truncated: number } }> = []
  const models = Object.entries(report.by_model || {})
  candidates.push({
    name: 'Breakdown by model',
    built: snapshotTable(
      ['Model', 'Requests', 'TTFT (P50 / P95 / P99)', 'TPOT (P50 / P95 / P99)', 'Prompt tokens', 'Output tokens', 'Truncated', 'Throttled (429)'].map((label, index) => ({ label, ...(index === 1 || index > 3 ? { numeric: true } : {}) })),
      models.map(([model, m]) => [model, String(m.requests), formatPercentiles(m.ttft_ms, ' ms', m.ttft), formatPercentiles(m.tpot_ms, ' ms/tok', m.tpot), String(m.prompt_tokens ?? 0), String(m.output_tokens ?? m.completion_tokens ?? 0), String(m.truncated ?? m.truncated_requests ?? 0), String(m.throttled_429 ?? m.throttled_requests ?? 0)]),
      { caption: 'Breakdown by model' },
    ),
  })
  const bands: (LLMBandSummary & Partial<RunArchiveLLMLengthBandStats>)[] = normalizeBands(report.by_input_band, report.by_length_band)
  candidates.push({
    name: 'Latency by prompt length band',
    built: snapshotTable(
      ['Input band', 'Requests', 'Prompt tokens', 'Output tokens', 'TTFT (P50 / P95 / P99)', 'TPOT (P50 / P95 / P99)', 'E2E (P50 / P95 / P99)'].map((label, index) => ({ label, ...(index >= 1 && index <= 3 ? { numeric: true } : {}) })),
      bands.map(band => {
        const bs = band.summary
        return [String(band.band), String(bs?.requests ?? band.requests ?? 0), String(bs?.prompt_tokens ?? band.prompt_tokens ?? 0), String(bs?.output_tokens ?? band.completion_tokens ?? 0), formatPercentiles(bs?.ttft_ms, ' ms', band.ttft), formatPercentiles(bs?.tpot_ms, ' ms/tok', band.tpot), formatPercentiles(bs?.e2e_ms, ' ms', band.e2e)]
      }),
      { caption: 'Latency by prompt length band' },
    ),
  })
  const sweep = report.capacity_sweep
  if (sweep?.levels?.length) {
    candidates.push({
      name: 'Capacity sweep load levels',
      built: snapshotTable(
        ['Load level', 'Offered load', 'Achieved RPS', 'Goodput %', 'Output tok/s', 'TTFT P50 / P95 (ms)', 'TPOT P50 / P95 (ms)', 'Throttled %', 'KV cache peak %', 'Cost / 1M output tok', 'SLO status'].map((label, index) => ({ label, ...(index >= 1 && index <= 4 ? { numeric: true } : {}) })),
        sweep.levels.map(lv => [
          lv.name,
          formatFixed(lv.offered_load, 1),
          formatFixed(lv.achieved_tps, 2),
          `${formatFixed(lv.goodput_pct, 1)}%`,
          formatFixed(lv.output_tokens_per_s ?? lv.system_output_tokens_per_sec ?? 0, 1),
          `${formatFixed(lv.ttft_p50_ms, 1)} / ${formatFixed(lv.ttft_p95_ms, 1)}`,
          `${formatFixed(lv.tpot_p50_ms, 1)} / ${formatFixed(lv.tpot_p95_ms, 1)}`,
          `${formatFixed(lv.throttle_rate_pct, 1)}%`,
          lv.server_kv_cache_peak_pct !== undefined ? `${formatFixed(lv.server_kv_cache_peak_pct, 1)}%` : '—',
          lv.cost_per_million_output_tokens_usd !== undefined ? `$${formatFixed(lv.cost_per_million_output_tokens_usd, 2)}` : '—',
          (lv.slo_compliant ?? lv.meets_slo) ? 'Within SLO' : 'Breached',
        ]),
        { caption: 'Capacity sweep load levels' },
      ),
    })
    if (sweep.knee) {
      notes.push(`Detected latency knee ${sweep.knee.first_degraded_load !== undefined ? `between loads ${formatFixed(sweep.knee.load, 1)} and ${formatFixed(sweep.knee.first_degraded_load, 1)}` : `at load ${formatFixed(sweep.knee.load, 1)}`} (${sweep.mode})${sweep.knee.ttft_p95_ms !== undefined ? ` with TTFT P95 ${formatFixed(sweep.knee.ttft_p95_ms, 1)} ms` : ''} (slope ${formatFixed(sweep.knee.slope_before, 2)} → ${formatFixed(sweep.knee.slope_after, 2)}${sweep.knee.r_squared !== undefined ? `, R²=${formatFixed(sweep.knee.r_squared, 2)}` : ''}).${sweep.max_sustainable_rate ? ` Max sustainable rate: ${formatFixed(sweep.max_sustainable_rate.offered_load, 1)} (${formatFixed(sweep.max_sustainable_rate.good_output_tokens_per_s ?? sweep.max_sustainable_rate.system_output_tokens_per_sec ?? 0, 1)} good output tok/s).` : ''}`)
    } else if (sweep.knee_note) notes.push(sweep.knee_note)
  }
  const actions = Object.entries(report.by_action || {})
  candidates.push({
    name: 'Breakdown by action',
    built: snapshotTable(
      ['Action', 'Requests', 'TTFT (P50 / P95 / P99)', 'TPOT (P50 / P95 / P99)', 'Prompt tokens', 'Output tokens'].map((label, index) => ({ label, ...(index === 1 || index > 3 ? { numeric: true } : {}) })),
      actions.map(([action, a]) => [action, String(a.requests), formatPercentiles(a.ttft_ms, ' ms', a.ttft), formatPercentiles(a.tpot_ms, ' ms/tok', a.tpot), String(a.prompt_tokens ?? 0), String(a.output_tokens ?? a.completion_tokens ?? 0)]),
      { caption: 'Breakdown by action' },
    ),
  })
  const golden: LLMGoldenPromptVarianceRow[] = report.golden_prompts || report.golden_prompt_variance || report.golden_prompt_drift?.items || []
  candidates.push({
    name: 'Golden prompt output variance',
    built: snapshotTable(
      ['Prompt ID', 'Samples', 'Mean output tokens', 'Min / max output tokens', 'Stddev', 'Coefficient of variation'].map((label, index) => ({ label, ...(index > 0 ? { numeric: true } : {}) })),
      golden.map(gp => {
        const meanTok = gp.mean_output_tokens ?? gp.avg_completion_tokens
        return [
          gp.prompt_id ?? gp.name ?? 'golden_prompt',
          String(gp.samples),
          meanTok !== undefined ? formatFixed(meanTok, 1) : '—',
          `${gp.min_output_tokens ?? gp.min_completion_tokens ?? 0} / ${gp.max_output_tokens ?? gp.max_completion_tokens ?? 0}`,
          formatFixed(gp.stddev_output_tokens ?? 0, 2),
          `${formatFixed(((gp.cv ?? gp.length_drift_ratio) ?? 0) * 100, 1)}%`,
        ]
      }),
      { caption: 'Golden prompt output variance' },
    ),
  })
  const comparison = report.comparison
  if (comparison?.metrics?.length) {
    candidates.push({
      name: 'A/B model and engine comparison',
      built: snapshotTable(
        ['Metric', 'Baseline', 'Candidate', 'Delta', 'Delta %', '95% bootstrap CI', 'Direction'].map((label, index) => ({ label, ...(index >= 1 && index <= 4 ? { numeric: true } : {}) })),
        comparison.metrics.map(m => [
          (METRIC_LABELS as Record<string, { label: string }>)[m.metric]?.label || m.metric.replace(/_/g, ' '),
          formatFixed(m.baseline, 2),
          formatFixed(m.candidate, 2),
          formatFixed(m.delta, 2),
          `${formatFixed(m.delta_pct, 2)}%`,
          m.ci95_low !== undefined && m.ci95_high !== undefined ? `[${formatFixed(m.ci95_low, 2)}, ${formatFixed(m.ci95_high, 2)}]` : '—',
          m.direction,
        ]),
        { caption: `A/B comparison: baseline ${comparison.baseline_test_id}${comparison.baseline_model ? ` (${comparison.baseline_model})` : ''} vs candidate ${comparison.candidate_test_id}${comparison.candidate_model ? ` (${comparison.candidate_model})` : ''}` },
      ),
    })
  }
  const present = candidates.filter(candidate => candidate.built.table)
  const kept = present.slice(0, REPORT_LIMITS.tablesPerBlock)
  for (const candidate of kept) if (candidate.built.truncated) notes.push(`${candidate.name}: ${truncationNote(candidate.built.table?.rows.length ?? 0, candidate.built.truncated)}`)
  const left = present.slice(REPORT_LIMITS.tablesPerBlock).map(candidate => candidate.name)
  if (left.length) notes.push(`A block holds ${REPORT_LIMITS.tablesPerBlock} tables; ${left.join(', ')} ${left.length === 1 ? 'is' : 'are'} on the page.`)

  const figures: SnapshotFigure[] = []
  if (host && hasSweep(report)) {
    const charts = await waitForStageCharts(host, CAPACITY_SWEEP_SELECTOR, options)
    const ok = sweep!.levels.filter(lv => lv.slo_compliant ?? lv.meets_slo ?? true).length
    const captured = await captureStageFigures(charts.slice(0, 1).map(svg => ({
      svg,
      id: 'capacity-sweep',
      title: 'Capacity sweep analysis',
      heading: 'Capacity sweep: P95 latency (ms) by offered load',
      alt: `Capacity sweep: P95 time to first token (or P95 latency) at each of ${sweep!.levels.length} load levels; ${ok} within SLO, ${sweep!.levels.length - ok} breached.${sweep!.knee ? ` Latency knee at load ${formatFixed(sweep!.knee.load, 1)}.` : ''}`,
    })), options)
    figures.push(...captured.figures)
    notes.push(...captured.notes)
  }

  return finishSnapshot({
    scope: 'LLM inference requests · whole run',
    facts,
    tables: kept.map(candidate => candidate.built.table),
    figures,
    notes,
  })
}

export const llmBlock: ReportBlock<LlmBlockView> = {
  id: 'card.llm',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: llmAvailable,
  snapshot: (ctx, _view, host, options) => snapshotLlm(ctx, host, options),
  loadStage: () => import('./LlmStage'),
}
