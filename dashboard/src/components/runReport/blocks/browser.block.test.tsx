// @vitest-environment jsdom

import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import { browserVitalsAlgorithm, browserVitalsAlgorithmSHA256, type BrowserMetricDistribution } from '../../../types/browserDocumentEvidence'
import { browserBlock, snapshotBrowser } from './browser'
import BrowserStage from './BrowserStage'
import type { CapturedFigure } from './captureFigure'
import type { BlockContext } from './types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

vi.mock('recharts', () => {
  const Mock = ({ children }: { children?: ReactNode }) => <g>{children}</g>
  return {
    CartesianGrid: Mock,
    Legend: () => null,
    LineChart: ({ children }: { children?: ReactNode }) => <div className="recharts-wrapper"><svg className="recharts-surface" width="760" height="260">{children}</svg></div>,
    Line: ({ dataKey }: { dataKey?: string }) => <path data-key={dataKey} />,
    ResponsiveContainer: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
    Tooltip: () => null,
    XAxis: () => null,
    YAxis: Mock,
  }
})

function distributionOf(values: number[]): BrowserMetricDistribution {
  const buckets = Array<number>(192).fill(0)
  for (const v of values) buckets[v > 0.000001 ? Math.min(191, Math.ceil(Math.log(v / 0.000001) / Math.log(1.2))) : 0] += 1
  return { count: values.length, sum: values.reduce((a, b) => a + b, 0), min: Math.min(...values), max: Math.max(...values), buckets }
}
const cohort = { version: 1, browser_version: '136.0.1', platform: 'linux', viewport_width: 800, viewport_height: 600, headless: true, mobile: false, touch: false, device_scale_factor: 1, cpu_throttle_rate: 1, network_latency_ms: 0, network_bandwidth_kbps: 0, shaping_applied: true, cache_enabled: false, cache_content_urls: false, check_newer_versions: false, new_user_policy: 'persistent_context', new_user_policy_applied: true }
const tuple = (metric: string, values: number[], extra: Record<string, unknown> = {}) => ({
  metric, algorithm: browserVitalsAlgorithm, algorithm_sha256: browserVitalsAlgorithmSHA256, unit: metric === 'cls' ? 'score' : 'ms',
  engine: 'chromium', device_profile: 'desktop', cohort, frame_scope: 'main_frame', lifecycle_phase: 'navigation',
  eligible_final: values.length, unavailable_final: 0, unqualified_final: 0, censored: 0, provisional: 0,
  distribution: distributionOf(values), ...extra,
})

const legacy = { samples: 12, avg_fcp_ms: 812.34, avg_ttfb_ms: 120, avg_lcp_ms: 1500.5, avg_cls_score: 0.0421, avg_inp_ms: 88, avg_long_task_count: 2, avg_blocking_resources: 3, avg_browser_process_cpu_pct: 41.5, avg_browser_process_mem_mb: 512 }

const report = {
  overview: { browser: legacy },
  browser_documents: { version: 2, metrics: [tuple('lcp', [1000, 1200, 1400, 1600]), tuple('lcp', [900], { frame_scope: 'child_frame' })], dropped_observations: 0, incomplete: false },
  browser_by_engine: { chromium: { ...legacy, browser_engine: 'chromium' } },
  browser_by_platform: { desktop: { ...legacy, device_platform: 'desktop', browser_engine: 'chromium' } },
  browser_by_device: { 'Desktop Chrome': { ...legacy, device_platform: 'desktop', browser_engine: 'chromium', device_tier: 'high' } },
} as unknown as RunArchiveReport

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1', report, history: [], kpis: [], population: 'transaction', populationLabel: 'Transactions', timeZone: 'UTC', scoreboard: { rows: [] }, ...overrides,
})

const fakeCapture = vi.fn(async (svg: SVGSVGElement): Promise<CapturedFigure> => ({
  svg_b64: '', png_b64: 'iVBORw0KGgo=', width: Number(svg.getAttribute('width')), height: Number(svg.getAttribute('height')), pngWidth: 1520, pngHeight: 520,
}))

describe('browser metrics block', () => {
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

  it('captures the comparison, the legacy summary and its breakdown chart in the page labels', async () => {
    const ctx = context()
    await act(async () => root.render(<BrowserStage ctx={ctx} view={{}} />))
    const snapshot = await snapshotBrowser(ctx, container, { capture: fakeCapture })
    expect(snapshot.scope).toBe('Browser metrics · whole run · 12 samples')
    expect(snapshot.facts?.find(fact => fact.label === 'Avg FCP')?.value).toBe('812.3 ms')
    expect(snapshot.facts?.find(fact => fact.label === 'Avg CLS')?.value).toBe('0.042')
    expect(snapshot.facts?.find(fact => fact.label === 'Avg browser memory')?.value).toBe('512.0 MB')
    expect(snapshot.tables?.map(table => table.caption)).toEqual(['Device, engine and group comparison', 'Engine rollup', 'Platform rollup', 'Devices'])
    const comparison = snapshot.tables![0]
    expect(comparison.columns.map(column => column.label)).toEqual(['Engine', 'Device profile', 'Group', 'LCP p75', 'FCP p75', 'INP p75', 'CLS p75', 'TTFB p75'])
    expect(comparison.rows).toHaveLength(1)
    expect(comparison.rows[0].slice(0, 3)).toEqual(['chromium', 'desktop', '—'])
    expect(comparison.rows[0][3]).toMatch(/ ms \(4 documents\)$/)
    expect(comparison.rows[0][4]).toBe('—')
    expect(snapshot.notes?.[0]).toContain('1 child-frame or back-forward cache metric tuple is left out.')
    expect(snapshot.tables![1].rows[0]).toEqual(['Chromium', '12 samples', '120.0 ms', '812.3 ms', '1500.5 ms', '0.042', '88.0 ms'])
    expect(snapshot.tables![3].rows[0].slice(0, 4)).toEqual(['Desktop Chrome', 'Desktop', 'Chromium', 'high'])
    expect(snapshot.figures).toHaveLength(1)
    expect(snapshot.figures?.[0].title).toBe('Browser Device Breakdown (LCP / INP / CLS)')
    expect(snapshot.figures?.[0].alt).toMatch(/Devices table/)
    expect(fakeCapture).toHaveBeenCalledTimes(1)
  })

  it('keeps tables only when the run has document evidence but no legacy summary', async () => {
    const ctx = context({ report: { ...report, overview: {} } as RunArchiveReport })
    await act(async () => root.render(<BrowserStage ctx={ctx} view={{}} />))
    const snapshot = await snapshotBrowser(ctx, container, { capture: fakeCapture })
    expect(snapshot.facts).toEqual([])
    expect(snapshot.tables?.map(table => table.caption)).toEqual(['Device, engine and group comparison'])
    expect(snapshot.figures).toEqual([])
    expect(fakeCapture).not.toHaveBeenCalled()
  })

  it('has no view and is unavailable without browser metrics', () => {
    expect(browserBlock.toDefinitionView({})).toBeUndefined()
    expect(browserBlock.available(context())).toBe(true)
    expect(browserBlock.available(context({ report: null }))).toBe(false)
    expect(browserBlock.available(context({ report: { overview: {} } as RunArchiveReport }))).toBe(false)
  })
})
