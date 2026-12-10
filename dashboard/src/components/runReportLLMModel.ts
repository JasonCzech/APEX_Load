import type { LLMPercentileSet, LLMSummary, RunArchiveLLMLatencyQuantiles, RunArchiveLLMLengthBandStats, RunArchiveLLMReport } from '../types'
import { formatFixed } from '../utils/numberFormat'

// How the run report's LLM inference panel (RunReportLLMPanel) reads an
// archive's LLM report, shared with its report block.

export function toPercentileSet(p: LLMPercentileSet | undefined, q?: RunArchiveLLMLatencyQuantiles): LLMPercentileSet | undefined {
  if (p) return p
  if (!q || (q.samples !== undefined && q.samples <= 0)) return undefined
  return {
    p50: q.p50_ms ?? 0,
    p90: q.p90_ms ?? 0,
    p95: q.p95_ms ?? 0,
    p99: q.p99_ms ?? 0,
    max: q.max_ms ?? 0,
  }
}

export function formatPercentiles(p: LLMPercentileSet | undefined, unit: string, q?: RunArchiveLLMLatencyQuantiles): string {
  const resolved = toPercentileSet(p, q)
  if (!resolved) return 'Unavailable'
  return `${formatFixed(resolved.p50, 1)}${unit} / ${formatFixed(resolved.p95, 1)}${unit} / ${formatFixed(resolved.p99, 1)}${unit}`
}

export function normalizeBands(raw: RunArchiveLLMReport['by_input_band'], fallback?: RunArchiveLLMLengthBandStats[]): RunArchiveLLMLengthBandStats[] {
  const source = raw ?? fallback
  if (!source) return []
  if (Array.isArray(source)) return source
  return Object.values(source)
}

export function resolveReportSummary(report: RunArchiveLLMReport): LLMSummary | undefined {
  if (report.summary && report.summary.requests > 0) return report.summary
  const requests = report.total_requests ?? 0
  if (requests <= 0) return undefined
  const tpotP50 = report.tpot?.p50_ms ?? 0
  return {
    requests,
    streamed_requests: report.streamed_requests ?? 0,
    ttft_ms: toPercentileSet(undefined, report.ttft),
    tpot_ms: toPercentileSet(undefined, report.tpot),
    e2e_ms: toPercentileSet(undefined, report.e2e),
    output_tps: tpotP50 > 0 ? { p50: 1000 / tpotP50, p90: 0, p95: 0, p99: 0, max: 0 } : undefined,
    system_output_tps: report.output_tokens_per_sec ?? 0,
    prompt_tokens: report.prompt_tokens ?? 0,
    completion_tokens: report.completion_tokens ?? 0,
    reasoning_tokens: report.reasoning_tokens ?? 0,
    cached_tokens: report.cached_tokens ?? 0,
    cache_hit_ratio: report.cache_hit_rate_pct !== undefined ? report.cache_hit_rate_pct / 100 : (report.prompt_tokens ? (report.cached_tokens ?? 0) / report.prompt_tokens : 0),
    truncated: report.truncated_requests ?? 0,
    refused: report.refused_requests ?? 0,
    stalls: report.itl?.stall_count ?? 0,
    throttled_429: report.throttled_requests ?? 0,
    tokens_estimated: Boolean(report.tokens_estimated || (report.tokens_estimated_requests ?? 0) > 0),
  }
}
