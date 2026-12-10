// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import type { CapturedFigure, FigureMeta } from './captureFigure'
import { llmBlock, snapshotLlm } from './llm'
import LlmStage from './LlmStage'
import type { BlockContext } from './types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const percentiles = (p50: number) => ({ p50, p90: p50 * 1.5, p95: p50 * 2, p99: p50 * 3, max: p50 * 4 })

const llm = {
  summary: {
    requests: 200,
    streamed_requests: 180,
    ttft_ms: percentiles(100),
    tpot_ms: percentiles(20),
    e2e_ms: percentiles(1500),
    output_tps: percentiles(48),
    system_output_tps: 912.345,
    prompt_tokens: 40000,
    completion_tokens: 52000,
    reasoning_tokens: 0,
    cached_tokens: 10000,
    cache_hit_ratio: 0.25,
    truncated: 1,
    refused: 0,
    stalls: 2,
    throttled_429: 3,
  },
  by_model: { 'model-a': { requests: 200, ttft_ms: percentiles(100), tpot_ms: percentiles(20), prompt_tokens: 40000, output_tokens: 52000, truncated: 1, throttled_429: 3 } },
  by_input_band: [{ band: 'short', summary: { requests: 150, prompt_tokens: 15000, output_tokens: 30000, ttft_ms: percentiles(80) } }],
  by_action: { Chat: { requests: 200, prompt_tokens: 40000, output_tokens: 52000 } },
  golden_prompts: [{ prompt_id: 'gp-1', samples: 5, mean_output_tokens: 120, min_output_tokens: 100, max_output_tokens: 140, stddev_output_tokens: 12.5, cv: 0.104 }],
  capacity_sweep: {
    mode: 'concurrency',
    levels: [
      { name: 'L1', offered_load: 4, achieved_tps: 3.9, goodput_pct: 100, ttft_p50_ms: 90, ttft_p95_ms: 120, tpot_p50_ms: 18, tpot_p95_ms: 22, throttle_rate_pct: 0, slo_compliant: true },
      { name: 'L2', offered_load: 8, achieved_tps: 6.1, goodput_pct: 80, ttft_p50_ms: 300, ttft_p95_ms: 900, tpot_p50_ms: 30, tpot_p95_ms: 45, throttle_rate_pct: 4, slo_compliant: false },
    ],
    knee: { load: 6, slope_before: 0.5, slope_after: 3 },
  },
  latency_decomposition: { source: 'server', samples: 180, network_gateway_avg_ms: 12, server_queue_avg_ms: 30, prefill_avg_ms: 80, decode_avg_ms: 1300, total_e2e_avg_ms: 1422 },
}

const context = (report: RunArchiveReport | null): BlockContext => ({
  testId: 'run-1',
  report,
  history: [],
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  scoreboard: { rows: [] },
})

// eslint-disable-next-line @typescript-eslint/no-unused-vars
const fakeCapture = vi.fn(async (svg: SVGSVGElement, meta?: FigureMeta): Promise<CapturedFigure> => ({ svg_b64: '', png_b64: 'iVBORw0KGgo=', width: 520, height: 140, pngWidth: 1040, pngHeight: 280 }))

describe('LLM block', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    fakeCapture.mockClear()
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('captures the summary as facts, four tables, and the capacity sweep chart', async () => {
    const ctx = context({ llm } as unknown as RunArchiveReport)
    await act(async () => root.render(<LlmStage ctx={ctx} view={{}} />))
    const snapshot = await snapshotLlm(ctx, container, { capture: fakeCapture })
    const facts = Object.fromEntries((snapshot.facts ?? []).map(fact => [fact.label, fact.value]))
    expect(facts.Requests).toBe('200')
    expect(facts['TTFT (P50 / P95 / P99)']).toBe('100.0 ms / 200.0 ms / 300.0 ms')
    expect(facts['System output tok/s']).toBe('912.35')
    expect(facts['Cache hit ratio']).toBe('25.0%')
    expect(facts['Total E2E (ms)']).toBe('1,422.0')
    expect(snapshot.facts?.length).toBeLessThanOrEqual(24)
    // Model, band, sweep and action tables; the golden prompts are named as left on the page.
    expect(snapshot.tables?.map(table => table.caption)).toEqual(['Breakdown by model', 'Latency by prompt length band', 'Capacity sweep load levels', 'Breakdown by action'])
    expect(snapshot.tables?.[2].rows[1]).toEqual(['L2', '8.0', '6.10', '80.0%', '0.0', '300.0 / 900.0', '30.0 / 45.0', '4.0%', '—', '—', 'Breached'])
    expect(snapshot.notes?.some(note => note.includes('Golden prompt output variance is on the page'))).toBe(true)
    expect(snapshot.notes?.some(note => note.startsWith('Detected latency knee at load 6.0'))).toBe(true)
    expect(snapshot.figures).toHaveLength(1)
    expect(snapshot.figures?.[0].alt).toMatch(/2 load levels; 1 within SLO, 1 breached\. Latency knee at load 6\.0\./)
  })

  it('draws no figure for a run without a sweep', async () => {
    const ctx = context({ llm_inference: { ...llm, capacity_sweep: undefined } } as unknown as RunArchiveReport)
    await act(async () => root.render(<LlmStage ctx={ctx} view={{}} />))
    const snapshot = await snapshotLlm(ctx, container, { capture: fakeCapture })
    expect(snapshot.figures).toEqual([])
    expect(snapshot.tables?.map(table => table.caption)).toEqual(['Breakdown by model', 'Latency by prompt length band', 'Breakdown by action', 'Golden prompt output variance'])
    expect(fakeCapture).not.toHaveBeenCalled()
  })

  it('is unavailable without inference requests', () => {
    expect(llmBlock.toDefinitionView({})).toBeUndefined()
    expect(llmBlock.available(context({ llm } as unknown as RunArchiveReport))).toBe(true)
    expect(llmBlock.available(context({ llm: { summary: { requests: 0 } } } as unknown as RunArchiveReport))).toBe(false)
    expect(llmBlock.available(context(null))).toBe(false)
  })
})
