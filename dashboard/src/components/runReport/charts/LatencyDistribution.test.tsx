// @vitest-environment jsdom
import { act, useState } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ArchiveLatencyDistribution } from '../../../types/latencyDistribution'
import { RUN_START_MS, SLA_MS } from './__fixtures__/csi2611'
import { buttonByText, click, mount, unmountAll } from './__fixtures__/mount'
import LatencyDistribution from './LatencyDistribution'
import {
  binIndexOf, columnPercentile, coverageText, heatLegend, heatLevel, heatmapColumns, HEAT_COLOURS, histogramBinStats, histogramSigmaBands, hitHistogramSeriesAt, latencyNotTimedText, latencyTimedCount, latencyViews, logScale, resolveHistogramMarks, resolveHistogramSeries, tooltipPlacement,
} from './latencyDistributionModel'

async function pointer(target: Element, type: string, clientX: number, clientY = 50) {
  await act(async () => {
    target.dispatchEvent(new MouseEvent(type, { bubbles: true, clientX, clientY, button: 0, detail: 1 }))
  })
}

const mocks = vi.hoisted(() => ({ get: vi.fn(), downloads: [] as Array<{ blob: Blob; filename: string }> }))
vi.mock('../../../hooks/useApi', () => ({ useApi: () => ({ getTestArchiveLatencyDistribution: mocks.get }) }))
vi.mock('../../../utils/fileUtils', async importOriginal => ({
  ...await importOriginal<typeof import('../../../utils/fileUtils')>(),
  downloadBlob: vi.fn(async (blob: Blob, filename: string) => { mocks.downloads.push({ blob, filename }); return 'saved' as const }),
}))

/** Log-spaced edges from 100 ms to 3,200 ms: 100, 200, 400 … 3,200. */
const EDGES = [100, 200, 400, 800, 1600, 3200]

/** Shaped like CSI_Inquiry: P50 520 ms, P95 1,149 ms, P99 1,400 ms against the 800 ms limit. */
function distribution(overrides: Partial<ArchiveLatencyDistribution> = {}): ArchiveLatencyDistribution {
  return {
    population: 'transaction',
    name: 'CSI_Inquiry',
    count: 1000,
    errors: 2,
    intervals: 10,
    quality: 'sketch',
    histogram: { edges_ms: EDGES, counts: [20, 180, 560, 200, 40] },
    percentile_curve: [
      { p: 1, ms: 150 }, { p: 50, ms: 520 }, { p: 90, ms: 980 }, { p: 95, ms: 1149 }, { p: 99, ms: 1400 }, { p: 99.9, ms: 2100 },
    ],
    heatmap: {
      time_edges: [0, 1, 2].map(minute => new Date(RUN_START_MS + minute * 60_000).toISOString()),
      latency_edges_ms: EDGES,
      counts: [[10, 100, 300, 80, 10], [10, 80, 260, 120, 30]],
    },
    ...overrides,
  }
}

async function settle() {
  await act(async () => { await Promise.resolve() })
}

beforeEach(() => { mocks.get.mockReset(); mocks.downloads.length = 0 })
afterEach(unmountAll)

describe('latencyDistributionModel', () => {
  it('states coverage only when the archive kept fewer samples than the report counts', () => {
    expect(coverageText({ count: 18_946, expected_count: 19_523, coverage_pct: 97.04 })).toMatch(/^Covers 97% of the run's 19,523 samples/)
    expect(coverageText({ count: 19_523, expected_count: 19_523, coverage_pct: 100 })).toBeNull()
    expect(coverageText({ count: 10 })).toBeNull()
    expect(coverageText({ count: 9_996, expected_count: 10_000 })).toMatch(/^Covers >99%/)
  })

  it('counts the timed samples and tells how many were not timed', () => {
    expect(latencyNotTimedText({ count: 1000 })).toBeNull()
    expect(latencyTimedCount({ count: 1000, not_timed: 400 })).toBe(600)
    expect(latencyNotTimedText({ count: 1000, not_timed: 400 })).toMatch(/^400 of 1,000 samples not timed/)
    expect(latencyNotTimedText({ count: 7, not_timed: 7 })).toMatch(/^Not timed: none of the 7 samples/)
    const series = resolveHistogramSeries({ edges_ms: [1, 10], counts: [6], series: [{ name: 'Mixed', count: 10, not_timed: 4, counts: [6] }, { name: 'Never', count: 5, not_timed: 5, counts: [0] }] })
    expect(series.map(item => [item.name, item.count])).toEqual([['Mixed', 6]])
  })

  it('finds the bin holding a value, the last bin holding its upper edge', () => {
    expect(binIndexOf(EDGES, 100)).toBe(0)
    expect(binIndexOf(EDGES, 520)).toBe(2)
    expect(binIndexOf(EDGES, 800)).toBe(3)
    expect(binIndexOf(EDGES, 3200)).toBe(4)
    expect(binIndexOf(EDGES, 50)).toBe(-1)
  })

  it('reads a column percentile from its counts, on the log scale within the row', () => {
    expect(columnPercentile([0, 0, 0], [1, 10, 100, 1000], 0.95)).toBeUndefined()
    // All ten samples in 10–100 ms: the median is halfway up that row on a log scale.
    expect(columnPercentile([0, 10, 0], [1, 10, 100, 1000], 0.5)).toBeCloseTo(31.62, 1)
  })

  it('orders the colour scale by count and starts the legend at one', () => {
    expect(heatLevel(0, 100)).toBe(-1)
    expect(heatLevel(1, 100)).toBe(0)
    expect(heatLevel(100, 100)).toBe(HEAT_COLOURS.length - 1)
    const legend = heatLegend(1000)
    expect(legend[0].from).toBe(1)
    expect(legend.map(step => step.from)).toEqual([...legend.map(step => step.from)].sort((a, b) => a - b))
  })

  it('draws a log axis over the data\'s own range, widening only one with no span', () => {
    const x = logScale(100, 150, 0, 100)
    expect(x(100)).toBe(0)
    expect(x(150)).toBe(100)
    const flat = logScale(100, 100, 0, 100)
    expect(flat(100)).toBe(0)
    expect(flat(1000)).toBe(100)
  })

  it('keeps the heat legend\'s colours the ones the cells use, without duplicate steps', () => {
    for (const max of [2, 3, 5, 10, 37, 1000]) {
      const legend = heatLegend(max)
      expect(new Set(legend.map(step => step.from)).size).toBe(legend.length)
      for (const step of legend) expect(step.colour).toBe(HEAT_COLOURS[heatLevel(step.from, max)])
      // Every count up to max takes a colour the legend lists, from the step that covers it.
      for (let count = 1; count <= Math.min(max, 50); count += 1) {
        const step = [...legend].reverse().find(item => item.from <= count)!
        expect(HEAT_COLOURS[heatLevel(count, max)]).toBe(step.colour)
      }
    }
  })

  it('offers only the curve for a scalar-only archive', () => {
    expect(latencyViews(distribution())).toEqual(['histogram', 'curve', 'heatmap'])
    expect(latencyViews(distribution({ quality: 'scalar', histogram: null, heatmap: null }))).toEqual(['curve'])
  })

  it('computes binned histogram sigma bands cleanly with log-domain clamping and single-bin/overflow guards', () => {
    const bands = histogramSigmaBands(EDGES, [20, 180, 560, 200, 40])
    expect(bands).not.toBeNull()
    expect(bands!.meanMs).toBeGreaterThan(400)
    expect(bands!.meanMs).toBeLessThan(800)
    expect(bands!.stdDevMs).toBeGreaterThan(0)
    expect(bands!.oneSigma[0]).toBeGreaterThanOrEqual(EDGES[0])
    expect(bands!.oneSigma[1]).toBeLessThanOrEqual(EDGES[EDGES.length - 1])
    expect(bands!.twoSigma[0]).toBeGreaterThanOrEqual(EDGES[0])
    expect(bands!.twoSigma[1]).toBeLessThanOrEqual(EDGES[EDGES.length - 1])

    // Heavy left-tail cluster forces raw mean - 2σ below lower edge: raw captures true bound while twoSigma clamps to domainMin.
    const skewed = histogramSigmaBands(EDGES, [500, 0, 0, 0, 200])!
    expect(skewed.twoSigmaRaw[0]).toBeLessThan(EDGES[0])
    expect(skewed.twoSigma[0]).toBe(EDGES[0])

    // Single sample, single populated bin, or mismatched arrays return null.
    expect(histogramSigmaBands(EDGES, [0, 0, 1, 0, 0])).toBeNull()
    expect(histogramSigmaBands(EDGES, [0, 0, 100, 0, 0])).toBeNull()
    expect(histogramSigmaBands(EDGES, [1, 2])).toBeNull()

    // Huge magnitudes stay finite without variance overflow.
    const huge = histogramSigmaBands([1e150, 1e153, 1e156], [10, 10])
    expect(huge).not.toBeNull()
    expect(Number.isFinite(huge!.stdDevMs)).toBe(true)
    expect(huge!.stdDevMs).toBeGreaterThan(0)
  })
})

describe('LatencyDistribution', () => {
  it('leaves samples that were not timed out of its count, and says so', async () => {
    mocks.get.mockResolvedValue(distribution({ count: 1400, not_timed: 400 }))
    const container = await mount(<LatencyDistribution testId="run-1" population="transaction" slaMs={SLA_MS} />)
    await settle()
    expect(container.textContent).toContain('1,000 samples')
    expect(container.textContent).toContain('400 of 1,400 samples not timed')
  })

  it('shows no distribution where no sample was timed', async () => {
    mocks.get.mockResolvedValue(distribution({ count: 7, not_timed: 7, histogram: null, percentile_curve: null, heatmap: null }))
    const container = await mount(<LatencyDistribution testId="run-2" population="transaction" slaMs={SLA_MS} />)
    await settle()
    expect(container.querySelector('.rr-chart-empty')?.textContent).toMatch(/^Not timed: none of the 7 samples/)
  })

  it('marks P50, P95, P99 and the limit in their bins', async () => {
    mocks.get.mockResolvedValue(distribution())
    const container = await mount(<LatencyDistribution testId="run-1" population="transaction" name="CSI_Inquiry" slaMs={SLA_MS} />)
    await settle()
    const bin = (selector: string) => container.querySelector(selector)?.getAttribute('data-bin')
    expect(bin('[data-percentile="50"]')).toBe('2')
    expect(bin('[data-percentile="95"]')).toBe('3')
    expect(bin('[data-percentile="99"]')).toBe('3')
    expect(bin('.rr-latency-limit')).toBe('3')
    expect(container.querySelectorAll('.rr-latency-bar')).toHaveLength(5)
    expect(container.textContent).toContain('P99 1,400 ms')
  })

  it('switches to the percentile curve and to the heatmap with its legend and P95 line', async () => {
    mocks.get.mockResolvedValue(distribution())
    const container = await mount(<LatencyDistribution testId="run-1" population="transaction" slaMs={SLA_MS} runStartMs={RUN_START_MS} />)
    await settle()
    await click(buttonByText(container, 'Percentile curve'))
    expect(container.querySelectorAll('.rr-latency-curve-point')).toHaveLength(6)
    await click(buttonByText(container, 'Over time'))
    const cells = container.querySelectorAll('rect[data-count]')
    expect(cells).toHaveLength(10)
    expect(cells[0].querySelector('title')?.textContent).toBe('0:00–1:00 · 100 ms–200 ms: 10 samples')
    expect(container.querySelector('.rr-latency-p95')?.getAttribute('d')).toMatch(/^M.+L/)
    expect(container.querySelector('[aria-label="Samples per cell"]')?.textContent).toContain('1+')
  })

  it('names a limit beyond the histogram\'s range at its edge instead of drawing it reached', async () => {
    mocks.get.mockResolvedValue(distribution())
    const container = await mount(<LatencyDistribution testId="run-1" population="transaction" slaMs={5000} />)
    await settle()
    const limit = container.querySelector('.rr-latency-limit')!
    expect(limit.getAttribute('data-off-scale')).toBe('above')
    expect(limit.textContent).toBe('Limit 5,000 ms →')
    const offScaleOverSla = buttonByText(container, 'Over SLA 0 (0.0%)')! as HTMLButtonElement
    expect(offScaleOverSla.disabled).toBe(true)
  })

  it('draws an all-zero curve without breaking its scale', async () => {
    mocks.get.mockResolvedValue(distribution({ quality: 'scalar', histogram: null, heatmap: null, percentile_curve: [{ p: 50, ms: 0 }, { p: 95, ms: 0 }] }))
    const container = await mount(<LatencyDistribution testId="run-1" population="transaction" />)
    await settle()
    expect(container.querySelector('svg')!.innerHTML).not.toContain('NaN')
    expect(container.querySelector('svg')!.innerHTML).not.toContain('Infinity')
  })

  it('draws only the curve for a scalar-only archive, with a caption', async () => {
    mocks.get.mockResolvedValue(distribution({ quality: 'scalar', histogram: null, heatmap: null }))
    const container = await mount(<LatencyDistribution testId="run-1" population="transaction" />)
    await settle()
    expect(container.querySelector('[aria-label="Latency view"]')).toBeNull()
    expect(container.querySelectorAll('.rr-latency-curve-point')).toHaveLength(6)
    expect(container.querySelector('.rr-latency-bar')).toBeNull()
    expect(container.textContent).toContain('no histogram or heatmap')
  })

  it('states why the script population is unavailable instead of drawing empty charts', async () => {
    mocks.get.mockResolvedValue(distribution({ population: 'script', count: 0, histogram: null, heatmap: null, percentile_curve: [], unavailable_reason: 'the interval distributions hold no request population, so automatic rows cannot be told apart from script transactions' }))
    const container = await mount(<LatencyDistribution testId="run-1" population="script" />)
    await settle()
    expect(container.querySelector('[data-unavailable]')!.textContent).toContain('hold no request population')
    expect(container.querySelector('svg')).toBeNull()
  })

  it('states a 404 inside the card', async () => {
    let reject: (reason: unknown) => void = () => {}
    mocks.get.mockImplementation(() => new Promise((_, fail) => { reject = fail }))
    const container = await mount(<LatencyDistribution testId="run-1" population="transaction" />)
    expect(container.textContent).toContain('Loading latency distribution')
    await act(async () => reject(Object.assign(new Error('not captured'), { status: 404 })))
    expect(container.textContent).toContain('Latency distributions were not captured for this run.')
  })

  it('refetches on a scope change and aborts the stale request', async () => {
    const pending: Array<(value: ArchiveLatencyDistribution) => void> = []
    mocks.get.mockImplementation(() => new Promise(resolve => pending.push(resolve)))
    let setScope: (scope: { name: string; from?: string }) => void = () => {}
    function Page() {
      const [scope, set] = useState<{ name: string; from?: string }>({ name: 'CSI_Inquiry' })
      setScope = set
      return <LatencyDistribution testId="run-1" population="transaction" name={scope.name} from={scope.from} />
    }
    const container = await mount(<Page />)
    expect(mocks.get.mock.calls[0][1]).toMatchObject({ population: 'transaction', name: 'CSI_Inquiry' })
    await act(async () => setScope({ name: 'CSI_Update', from: '2026-11-02T15:01:00Z' }))
    expect(mocks.get).toHaveBeenCalledTimes(2)
    expect((mocks.get.mock.calls[0][2] as { signal: AbortSignal }).signal.aborted).toBe(true)
    expect(mocks.get.mock.calls[1][1]).toMatchObject({ name: 'CSI_Update', from: '2026-11-02T15:01:00Z' })
    // The stale answer arriving late is ignored; the current one is drawn.
    await act(async () => { pending[0](distribution({ count: 0 })); pending[1](distribution({ name: 'CSI_Update' })) })
    expect(container.querySelectorAll('.rr-latency-bar').length).toBeGreaterThan(0)
  })

  it('computes histogramBinStats and heatmap p50Ms accurately', () => {
    const summary = histogramBinStats(EDGES, [50, 150, 450, 300, 50], SLA_MS)
    expect(summary.totalCount).toBe(1000)
    expect(summary.bins.map(b => b.slaStatus)).toEqual(['within', 'within', 'within', 'exceeds', 'exceeds'])
    expect(summary.overSlaCount).toBe(350)
    expect(summary.overSlaPct).toBeCloseTo(35, 2)
    expect(summary.bins[2].cumulativePct).toBeCloseTo(65, 2)

    const straddleSummary = histogramBinStats([100, 200, 1000, 2000], [100, 400, 100], 600)
    expect(straddleSummary.bins.map(b => b.slaStatus)).toEqual(['within', 'straddles', 'exceeds'])
    expect(straddleSummary.overSlaCount).toBe(300)
    expect(straddleSummary.overSlaPct).toBeCloseTo(50, 2)

    const exactOverride = histogramBinStats([100, 200, 1000, 2000], [100, 400, 100], 600, 265)
    expect(exactOverride.overSlaCount).toBe(265)
    expect(exactOverride.overSlaPct).toBeCloseTo(44.167, 2)

    const cols = heatmapColumns(distribution().heatmap)
    expect(cols[0].p50Ms).toBeGreaterThan(100)
    expect(cols[0].p95Ms).toBeGreaterThanOrEqual(cols[0].p50Ms!)
  })

  it('renders high-contrast SLA visuals, CDF toggle, hover tooltip, pill highlighting, and bin selection on histogram', async () => {
    mocks.get.mockResolvedValue(distribution())
    const container = await mount(<LatencyDistribution testId="run-1" population="transaction" slaMs={SLA_MS} runStartMs={RUN_START_MS} />)
    await act(async () => {})

    // Contrast-haloed SLA line + zone + badge + breach bar styling
    expect(container.querySelector('.rr-latency-sla-halo')).not.toBeNull()
    expect(container.querySelector('.rr-latency-sla-line')).not.toBeNull()
    expect(container.querySelector('.rr-latency-sla-zone')).not.toBeNull()
    expect(container.querySelector('.rr-latency-sla-badge')?.textContent).toContain('SLA 800 ms')
    expect(container.querySelectorAll('.rr-latency-bar--exceeds')).toHaveLength(2)

    // Cumulative % overlay enabled by default and toggleable
    expect(container.querySelector('.rr-latency-cdf')).not.toBeNull()
    await click(buttonByText(container, 'Cumulative %')!)
    expect(container.querySelector('.rr-latency-cdf')).toBeNull()
    await click(buttonByText(container, 'Cumulative %')!)
    expect(container.querySelector('.rr-latency-cdf')).not.toBeNull()

    // Hovering hit area shows floating tooltip and dismisses on mouseout
    const hit = container.querySelector('[data-testid="latency-histogram-hit"]')!
    await pointer(hit, 'pointermove', 250)
    const tooltip = container.querySelector('[data-testid="latency-histogram-tooltip"]')
    expect(tooltip).not.toBeNull()
    expect(tooltip?.textContent).toContain('Cumulative')
    expect(tooltip?.textContent).toContain('SLA (800 ms)')
    await pointer(hit, 'mouseout', 0)
    expect(container.querySelector('[data-testid="latency-histogram-tooltip"]')).toBeNull()

    // Dragging across bins selects a band and Clear selection dismisses it
    await pointer(hit, 'pointerdown', 80)
    await pointer(hit, 'pointermove', 320)
    await pointer(hit, 'pointerup', 320)
    const selectionBar = container.querySelector('[data-testid="latency-histogram-selection"]')
    expect(selectionBar).not.toBeNull()
    expect(selectionBar?.textContent).toContain('Selected band:')
    await click(buttonByText(container, 'Clear selection')!)
    expect(container.querySelector('[data-testid="latency-histogram-selection"]')).toBeNull()

    // Clicking percentile & Over SLA pills highlights corresponding mark / breach bins
    const p95Pill = buttonByText(container, 'P95 1,149 ms')!
    await click(p95Pill)
    expect(p95Pill.getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelector('.rr-latency-mark--active')?.getAttribute('data-percentile')).toBe('95')
    expect(container.querySelector('[data-testid="latency-histogram-selection"]')).not.toBeNull()
    // Leaving the percentile pill keeps its clicked active/pressed state intact.
    await pointer(p95Pill, 'mouseout', 0)
    expect(p95Pill.getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelector('.rr-latency-mark--active')?.getAttribute('data-percentile')).toBe('95')
    await click(buttonByText(container, 'Over SLA 240 (24.0%)')!)
    expect(container.querySelector('[data-testid="latency-histogram-selection"]')?.textContent).toContain('800 ms–3,200 ms')
    expect(p95Pill.getAttribute('aria-pressed')).toBe('false')

    // Below-floor percentile value (binIndexOf === -1) must not select an invalid [-1, -1] band.
    const distWithZeroP50 = distribution()
    distWithZeroP50.percentile_curve = [{ p: 50, ms: 0 }, ...(distWithZeroP50.percentile_curve ?? []).filter(pt => pt.p !== 50)]
    mocks.get.mockResolvedValue(distWithZeroP50)
    const containerZero = await mount(<LatencyDistribution testId="run-zero" population="transaction" slaMs={SLA_MS} runStartMs={RUN_START_MS} />)
    await act(async () => {})
    const p50Zero = Array.from(containerZero.querySelectorAll<HTMLButtonElement>('.rr-latency-stat-pill')).find(btn => btn.textContent?.startsWith('P50'))!
    await click(p50Zero)
    expect(containerZero.querySelector('[data-testid="latency-histogram-selection"]')).toBeNull()
    expect(p50Zero.getAttribute('aria-pressed')).toBe('false')
  })

  it('shows hover details on percentile curve and heatmap with time-window pinning', async () => {
    mocks.get.mockResolvedValue(distribution())
    const onSelectTimeWindow = vi.fn()
    const container = await mount(
      <LatencyDistribution
        testId="run-1"
        population="transaction"
        slaMs={SLA_MS}
        runStartMs={RUN_START_MS}
        onSelectTimeWindow={onSelectTimeWindow}
      />,
    )
    await act(async () => {})

    // Switch to Percentile curve and hover
    await click(buttonByText(container, 'Percentile curve')!)
    expect(container.querySelector('.rr-latency-sla-halo')).not.toBeNull()
    expect(container.querySelector('.rr-latency-sla-badge')?.textContent).toContain('SLA 800 ms')
    const curveHit = container.querySelector('[data-testid="latency-curve-hit"]')!
    await pointer(curveHit, 'pointermove', 200)
    const curveTooltip = container.querySelector('[data-testid="latency-curve-tooltip"]')
    expect(curveTooltip).not.toBeNull()
    expect(curveTooltip?.textContent).toContain('Tail share')
    expect(container.querySelector('.rr-latency-curve-hover')).not.toBeNull()
    await pointer(curveHit, 'mouseout', 0)
    expect(container.querySelector('[data-testid="latency-curve-tooltip"]')).toBeNull()

    // Switch to Over time heatmap
    await click(buttonByText(container, 'Over time')!)
    expect(container.querySelector('.rr-latency-p95-halo')).not.toBeNull()
    expect(container.querySelector('.rr-latency-sla-halo')).not.toBeNull()
    expect(container.querySelector('.rr-latency-sla-badge')?.textContent).toContain('SLA 800 ms')

    const heatHit = container.querySelector('[data-testid="latency-heatmap-hit"]')!
    await pointer(heatHit, 'pointermove', 400, 60)
    const heatTooltip = container.querySelector('[data-testid="latency-heatmap-tooltip"]')
    expect(heatTooltip).not.toBeNull()
    expect(heatTooltip?.textContent).toContain('Slice P50 / P95')
    expect(heatTooltip?.textContent).toContain('Above SLA')

    // Clicking pins the slice and allows filtering the report time window
    await click(heatHit, { clientX: 400, clientY: 60 })
    const pinBar = container.querySelector('[data-testid="latency-heatmap-selection"]')
    expect(pinBar).not.toBeNull()
    await click(buttonByText(container, 'Filter report to 1:00–2:00')!)
    expect(onSelectTimeWindow).toHaveBeenCalledWith({ from: 60000, to: 120000 })

    // Keyboard activation (detail: 0) switches to accessible table view
    await click(heatHit, { detail: 0 })
    expect(container.querySelector('table.tx-table')).not.toBeNull()
  })

  it('shows hover popup only when directly over active heatmap datapoints or lines', async () => {
    mocks.get.mockResolvedValue(
      distribution({
        heatmap: {
          time_edges: [0, 1, 2].map(minute => new Date(RUN_START_MS + minute * 60_000).toISOString()),
          latency_edges_ms: EDGES,
          // Top row (1600–3200) and bottom row (100–200) have 0 samples in column 0; row 3 in col 1 is also 0 so SLA line is isolated there.
          counts: [
            [0, 10, 80, 10, 0],
            [0, 20, 0, 0, 0],
          ],
        },
      }),
    )
    const container = await mount(<LatencyDistribution testId="run-1" population="transaction" slaMs={SLA_MS} runStartMs={RUN_START_MS} />)
    await settle()
    await click(buttonByText(container, 'Over time')!)

    const heatHit = container.querySelector('[data-testid="latency-heatmap-hit"]')!

    // Bottom empty row (100–200 ms, count=0, far from P95 & SLA): no popup or focus box
    await pointer(heatHit, 'pointermove', 60, 152)
    expect(container.querySelector('[data-testid="latency-heatmap-tooltip"]')).toBeNull()
    expect(container.querySelector('.rr-latency-heat-focus')).toBeNull()

    // Active middle cell (400–800 ms, count=80): shows cell popup
    await pointer(heatHit, 'pointermove', 60, 82)
    expect(container.querySelector('[data-testid="latency-heatmap-tooltip"]')?.textContent).toContain('80')
    expect(container.querySelector('.rr-latency-heat-focus')).not.toBeNull()

    // Moving straight onto empty top row (1600–3200 ms, count=0) hides popup without mouseout
    await pointer(heatHit, 'pointermove', 60, 10)
    expect(container.querySelector('[data-testid="latency-heatmap-tooltip"]')).toBeNull()
    expect(container.querySelector('.rr-latency-heat-focus')).toBeNull()

    // Hovering directly on SLA line (relY ~63 in column 1 where cells are empty) shows SLA popup
    await pointer(heatHit, 'pointermove', 400, 63)
    const slaTip = container.querySelector('[data-testid="latency-heatmap-tooltip"]')
    expect(slaTip).not.toBeNull()
    expect(slaTip?.textContent).toContain('SLA 800 ms')
  })

  it('allows multi-selecting legend measurements including P95 and SLA and dims unselected data', async () => {
    mocks.get.mockResolvedValue(distribution())
    const container = await mount(<LatencyDistribution testId="run-1" population="transaction" slaMs={SLA_MS} runStartMs={RUN_START_MS} />)
    await settle()
    await click(buttonByText(container, 'Over time')!)

    const firstCellColour = container.querySelector('.rr-latency-heat-cell')?.getAttribute('fill')
    expect(firstCellColour).toBeTruthy()
    const cellBucketBtn = container.querySelector(`[data-heat-series="colour:${firstCellColour}"]`) as HTMLButtonElement | null
    expect(cellBucketBtn).not.toBeNull()
    const p95Btn = buttonByText(container, 'P95 of each column')!
    const slaBtn = buttonByText(container, 'SLA limit 800 ms')!

    // Select matching density bucket: matching cells highlight; P95, SLA, and other cells dim significantly
    await click(cellBucketBtn!)
    expect(cellBucketBtn!.getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelectorAll('.rr-latency-heat-cell--highlighted').length).toBeGreaterThan(0)
    expect(container.querySelectorAll('.rr-latency-heat-cell--dimmed').length).toBeGreaterThan(0)
    expect(container.querySelector('.rr-latency-p95-layer--dimmed')).not.toBeNull()
    expect(container.querySelector('.rr-latency-limit--dimmed')).not.toBeNull()

    // Hovering a dimmed high-density cell (col 0 row 2, count=300, relY=80) shows no tooltip
    const heatHit = container.querySelector('[data-testid="latency-heatmap-hit"]')!
    await pointer(heatHit, 'pointermove', 140, 80)
    expect(container.querySelector('[data-testid="latency-heatmap-tooltip"]')).toBeNull()

    // Multi-select P95 and SLA alongside the bucket
    await click(p95Btn)
    await click(slaBtn)
    expect(cellBucketBtn!.getAttribute('aria-pressed')).toBe('true')
    expect(p95Btn.getAttribute('aria-pressed')).toBe('true')
    expect(slaBtn.getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelector('.rr-latency-p95-layer--highlighted')).not.toBeNull()
    expect(container.querySelectorAll('.rr-latency-p95-point').length).toBe(2)
    expect(container.querySelector('.rr-latency-limit--highlighted')).not.toBeNull()
    expect(container.querySelectorAll('.rr-latency-heat-cell--dimmed').length).toBeGreaterThan(0)

    // Hovering SLA while selected shows SLA tooltip
    await pointer(heatHit, 'pointermove', 400, 63)
    expect(container.querySelector('[data-testid="latency-heatmap-tooltip"]')?.textContent).toContain('SLA 800 ms')

    // Clearing restores all measurements and removes dimming
    await click(buttonByText(container, 'Clear')!)
    expect(cellBucketBtn!.getAttribute('aria-pressed')).toBe('false')
    expect(p95Btn.getAttribute('aria-pressed')).toBe('false')
    expect(slaBtn.getAttribute('aria-pressed')).toBe('false')
    expect(container.querySelectorAll('.rr-latency-heat-cell--dimmed')).toHaveLength(0)
  })

  it('commits a histogram brush range even when pointerdown/pointermove/pointerup arrive in a single batch', async () => {
    mocks.get.mockResolvedValue(distribution())
    const container = await mount(<LatencyDistribution testId="run-1" population="transaction" slaMs={SLA_MS} runStartMs={RUN_START_MS} />)
    await settle()

    const hit = container.querySelector('[data-testid="latency-histogram-hit"]')!
    await act(async () => {
      hit.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, button: 0, detail: 1, clientX: 80, clientY: 50 }))
      hit.dispatchEvent(new MouseEvent('pointermove', { bubbles: true, button: 0, detail: 1, clientX: 320, clientY: 50 }))
      hit.dispatchEvent(new MouseEvent('pointerup', { bubbles: true, button: 0, detail: 1, clientX: 320, clientY: 50 }))
    })
    expect(container.querySelector('[data-testid="latency-histogram-selection"]')).not.toBeNull()
  })

  it('clears pending histogram drag ref on pointercancel so a later stray pointerup does not commit a range', async () => {
    mocks.get.mockResolvedValue(distribution())
    const container = await mount(<LatencyDistribution testId="run-1" population="transaction" slaMs={SLA_MS} runStartMs={RUN_START_MS} />)
    await settle()

    const hit = container.querySelector('[data-testid="latency-histogram-hit"]')!
    await pointer(hit, 'pointerdown', 80)
    await pointer(hit, 'pointermove', 320)
    await pointer(hit, 'pointercancel', 320)
    await pointer(hit, 'pointerup', 320)
    expect(container.querySelector('[data-testid="latency-histogram-selection"]')).toBeNull()
  })

  it('resolves series colors/groups cleanly and hit-tests stacked bar segments in model helpers', () => {
    const resolved = resolveHistogramSeries(
      {
        edges_ms: EDGES,
        counts: [20, 180, 560, 200, 40],
        series: [
          { name: 'Checkout', group: 'WebGroup', count: 600, counts: [10, 100, 340, 120, 30] },
          { name: 'Login', count: 350, counts: [10, 80, 200, 50, 10] },
          { name: 'Other', is_other: true, count: 50, counts: [0, 0, 20, 30, 0] },
        ],
      },
      [
        { name: 'Login', displayName: 'Sign In', groups: ['AuthGroup', 'MobileGroup'], color: 'var(--chart-4)' },
      ],
    )
    expect(resolved.map(s => [s.key, s.displayName, s.groupLabel, s.color])).toEqual([
      ['Checkout', 'Checkout', 'WebGroup', 'var(--chart-1)'],
      ['Login', 'Sign In', '2 groups', 'var(--chart-4)'],
      ['__other__', 'Other', undefined, 'var(--text-muted)'],
    ])

    // Overlaid baseline-anchored bars in bin 2 (plotHeight=158, countMax=600):
    // Checkout=340 (topRelY=68.5), Login=200 (topRelY=105.3), Other=20 (topRelY=152.7).
    expect(hitHistogramSeriesAt(2, 155, 158, 600, resolved)).toBe('__other__')
    expect(hitHistogramSeriesAt(2, 120, 158, 600, resolved)).toBe('Login')
    expect(hitHistogramSeriesAt(2, 80, 158, 600, resolved)).toBe('Checkout')
    // When Checkout is selected, it stays in front and wins hits across its full height.
    expect(hitHistogramSeriesAt(2, 155, 158, 600, resolved, new Set(['Checkout']))).toBe('Checkout')
    // Far above tallest bar returns null.
    expect(hitHistogramSeriesAt(2, 0, 158, 600, resolved)).toBeNull()

    // Raw "__other__" and explicit is_other entries coalesce into a single "__other__" key.
    const coalesced = resolveHistogramSeries({
      edges_ms: EDGES,
      counts: [10, 20, 30, 10, 5],
      series: [
        { name: 'Checkout', count: 45, over_sla_count: 5, counts: [10, 10, 20, 5, 0] },
        { name: '__other__', count: 15, over_sla_count: 3, counts: [0, 5, 5, 5, 0] },
        { name: 'Other', is_other: true, count: 15, over_sla_count: 2, counts: [0, 5, 5, 0, 5] },
      ],
    })
    expect(coalesced.map(s => [s.key, s.displayName, s.count, s.overSlaCount, s.counts])).toEqual([
      ['Checkout', 'Checkout', 45, 5, [10, 10, 20, 5, 0]],
      ['__other__', 'Other', 30, 5, [0, 10, 10, 5, 5]],
    ])
  })

  it('colors overlaid baseline-anchored bars per transaction/group, highlights clicked group in front, and dims others', async () => {
    mocks.get.mockResolvedValue(
      distribution({
        count: 1030,
        histogram: {
          edges_ms: EDGES,
          counts: [50, 180, 560, 200, 40],
          series: [
            { name: 'Checkout', group: 'Storefront', count: 620, counts: [10, 100, 340, 140, 30] },
            { name: 'Login', group: 'Identity', count: 410, counts: [40, 80, 220, 60, 10] },
          ],
        },
      }),
    )
    const container = await mount(
      <LatencyDistribution
        testId="run-1"
        population="transaction"
        slaMs={SLA_MS}
        runStartMs={RUN_START_MS}
        itemsMeta={[
          { name: 'Checkout', displayName: 'Checkout', groups: ['Storefront'], color: 'var(--chart-1)' },
          { name: 'Login', displayName: 'Login', groups: ['Identity'], color: 'var(--chart-2)' },
        ]}
      />,
    )
    await settle()

    const checkoutSegs = Array.from(container.querySelectorAll<SVGRectElement>('rect[data-series="Checkout"]'))
    const loginSegs = Array.from(container.querySelectorAll<SVGRectElement>('rect[data-series="Login"]'))
    expect(checkoutSegs).toHaveLength(5)
    expect(loginSegs).toHaveLength(5)
    expect(checkoutSegs[0].style.fill).toBe('var(--chart-1)')
    expect(loginSegs[0].style.fill).toBe('var(--chart-2)')
    // Every overlaid bar sits on the X-axis baseline (y + height === 176).
    expect([...checkoutSegs, ...loginSegs].every(el => Math.abs(Number(el.getAttribute('y')) + Number(el.getAttribute('height')) - 176) < 0.5)).toBe(true)
    expect(container.querySelectorAll('.rr-latency-bar--dimmed')).toHaveLength(0)

    const legend = container.querySelector('[aria-label="Transactions and groups"]')
    expect(legend?.textContent).toContain('Checkout · Storefront')
    expect(legend?.textContent).toContain('Login · Identity')

    // Click exposed upper part of Checkout bar on bin 2 (340 > 220): Checkout highlights, Login dims.
    const hit = container.querySelector('[data-testid="latency-histogram-hit"]')!
    const segCheckoutBin2 = container.querySelector<SVGRectElement>('rect[data-bin="2"][data-series="Checkout"]')!
    const clickTopOf = async (seg: SVGRectElement) => {
      const cx = Number(seg.getAttribute('x')) - 52 + Number(seg.getAttribute('width')) / 2
      const cy = Number(seg.getAttribute('y')) - 18 + Math.min(4, Number(seg.getAttribute('height')) / 2)
      await pointer(hit, 'click', cx, cy)
    }

    await clickTopOf(segCheckoutBin2)
    expect(checkoutSegs.every(el => el.getAttribute('data-selected') === 'true')).toBe(true)
    expect(loginSegs.every(el => el.getAttribute('data-dimmed') === 'true' && el.classList.contains('rr-latency-bar--dimmed'))).toBe(true)
    expect(container.querySelector('[data-testid="latency-histogram-selection"]')?.textContent).toContain('Checkout (Storefront)')

    // Hovering bin 2 shows per-series breakdown in tooltip.
    const binX = Number(segCheckoutBin2.getAttribute('x')) - 52 + Number(segCheckoutBin2.getAttribute('width')) / 2
    const binY = Number(segCheckoutBin2.getAttribute('y')) - 18 + 4
    await pointer(hit, 'pointermove', binX, binY)
    const tip = container.querySelector('[data-testid="latency-histogram-tooltip"]')
    expect(tip?.textContent).toContain('Checkout (Storefront)')
    expect(tip?.textContent).toContain('340')
    expect(tip?.textContent).toContain('Login (Identity)')
    expect(tip?.textContent).toContain('220')

    // Clicking exposed Login bar in bin 0 (40 > 10) switches focus from Checkout to Login.
    const segLoginBin0 = container.querySelector<SVGRectElement>('rect[data-bin="0"][data-series="Login"]')!
    await clickTopOf(segLoginBin0)
    expect(loginSegs.every(el => el.getAttribute('data-selected') === 'true')).toBe(true)
    expect(checkoutSegs.every(el => el.getAttribute('data-dimmed') === 'true')).toBe(true)
    expect(container.querySelector('[data-testid="latency-histogram-selection"]')?.textContent).toContain('Login (Identity)')

    // Clicking a legend pill adds Checkout back for multi-select; Clear removes selection & dimming.
    const checkoutPill = container.querySelector<HTMLButtonElement>('button[data-hist-series="Checkout"]')!
    await click(checkoutPill)
    expect(checkoutPill.getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelectorAll('.rr-latency-bar--dimmed')).toHaveLength(0)

    await click(buttonByText(container, 'Clear selection')!)
    expect(container.querySelector('[data-testid="latency-histogram-selection"]')).toBeNull()
    expect(container.querySelectorAll('.rr-latency-bar--dimmed')).toHaveLength(0)
  })

  it('keeps selected green series anchored to baseline in front of taller blue left-tail bars, wraps tooltip, and switches P50/P95/P99', async () => {
    const longSecondSeries = 'Login_POST_https_csi_perf_t3_test_att_com_38443_Services_InquireDispatchWorkOrderList'
    const overallCurve = [
      { p: 50, ms: 320 },
      { p: 90, ms: 690 },
      { p: 95, ms: 820 },
      { p: 99, ms: 1350 },
    ]
    const resolvedForModel = resolveHistogramSeries(
      {
        edges_ms: [50, ...EDGES],
        counts: [470, 602, 1434, 150, 50, 8],
        series: [
          { name: 'Checkout', group: 'Storefront', count: 1094, p50_ms: 180, p95_ms: 410, p99_ms: 690, counts: [470, 470, 100, 40, 11, 3] },
          { name: longSecondSeries, group: '2611+IDWOL', count: 1620, p50_ms: 360, p95_ms: 880, p99_ms: 1420, counts: [0, 132, 1334, 110, 39, 5] },
          { name: 'Search', group: 'Catalog', count: 100, counts: [0, 50, 50, 0, 0, 0] },
        ],
      },
    )
    const overallMarks = [{ p: 50 as const, value: 320 }, { p: 95 as const, value: 820 }, { p: 99 as const, value: 1350 }]
    // Single series exact quantiles:
    expect(resolveHistogramMarks(overallMarks, [50, ...EDGES], resolvedForModel, new Set(['Checkout']))).toEqual([
      { p: 50, value: 180 },
      { p: 95, value: 410 },
      { p: 99, value: 690 },
    ])
    // Single series without precomputed quantiles falls back to bin interpolation:
    const searchMarks = resolveHistogramMarks(overallMarks, [50, ...EDGES], resolvedForModel, new Set(['Search']))
    expect(searchMarks.map(m => m.p)).toEqual([50, 95, 99])
    expect(searchMarks[0].value).toBeGreaterThanOrEqual(199)
    expect(searchMarks[0].value).toBeLessThanOrEqual(201)
    // Multi-series subset interpolates combined counts; all or none falls back to overall marks:
    expect(resolveHistogramMarks(overallMarks, [50, ...EDGES], resolvedForModel, new Set(['Checkout', 'Search'])).map(m => m.p)).toEqual([50, 95, 99])
    expect(resolveHistogramMarks(overallMarks, [50, ...EDGES], resolvedForModel, new Set())).toEqual(overallMarks)
    expect(resolveHistogramMarks(overallMarks, [50, ...EDGES], resolvedForModel, new Set(['Checkout', longSecondSeries, 'Search']))).toEqual(overallMarks)

    mocks.get.mockResolvedValue(
      distribution({
        count: 2714,
        over_sla_count: 90,
        percentile_curve: overallCurve,
        histogram: {
          edges_ms: [50, ...EDGES],
          counts: [470, 602, 1434, 150, 50, 8],
          series: [
            { name: 'Checkout', group: 'Storefront', count: 1094, over_sla_count: 14, p50_ms: 180, p95_ms: 410, p99_ms: 690, counts: [470, 470, 100, 40, 11, 3] },
            { name: longSecondSeries, group: '2611+IDWOL', count: 1620, over_sla_count: 76, p50_ms: 360, p95_ms: 880, p99_ms: 1420, counts: [0, 132, 1334, 110, 39, 5] },
          ],
        },
      }),
    )
    const container = await mount(
      <LatencyDistribution
        testId="run-1"
        population="transaction"
        slaMs={SLA_MS}
        runStartMs={RUN_START_MS}
        itemsMeta={[
          { name: 'Checkout', displayName: 'Checkout', groups: ['Storefront'], color: 'var(--chart-1)' },
          { name: longSecondSeries, displayName: longSecondSeries, groups: ['2611+IDWOL'], color: 'var(--chart-2)' },
        ]}
      />,
    )
    await settle()

    // Unfiltered summary shows overall samples, P50/P95/P99, and Over SLA.
    expect(container.querySelector('.rr-latency-summary')?.textContent).toContain('2,714 samples')
    expect(buttonByText(container, 'Over SLA 90 (3.3%)')).not.toBeUndefined()
    expect(buttonByText(container, 'P50 320 ms')).not.toBeUndefined()
    expect(buttonByText(container, 'P95 820 ms')).not.toBeUndefined()
    expect(buttonByText(container, 'P99 1,350 ms')).not.toBeUndefined()

    // Click exposed upper part of second (green) series in bin 2 (1334 > 100), leaving bin 1's shorter left-side green bar (132 < 470) in front of dimmed blue.
    const hit = container.querySelector('[data-testid="latency-histogram-hit"]')!
    const segGreenBin2 = container.querySelector<SVGRectElement>(`rect[data-bin="2"][data-series="${longSecondSeries}"]`)!
    const cx = Number(segGreenBin2.getAttribute('x')) - 52 + Number(segGreenBin2.getAttribute('width')) / 2
    const cy = Number(segGreenBin2.getAttribute('y')) - 18 + 4
    await pointer(hit, 'click', cx, cy)

    // Summary pills, sample count, Over SLA pill, and SVG mark bins now display the second series's own values.
    expect(container.querySelector('.rr-latency-summary')?.textContent).toContain('1,620 samples')
    expect(buttonByText(container, 'Over SLA 76 (4.7%)')).not.toBeUndefined()
    expect(buttonByText(container, 'Over SLA 90 (3.3%)')).toBeUndefined()
    expect(buttonByText(container, 'P50 360 ms')).not.toBeUndefined()
    expect(buttonByText(container, 'P95 880 ms')).not.toBeUndefined()
    expect(buttonByText(container, 'P99 1,420 ms')).not.toBeUndefined()
    expect(buttonByText(container, 'P95 820 ms')).toBeUndefined()
    expect(container.querySelector('.rr-latency-mark[data-percentile="50"]')?.getAttribute('data-bin')).toBe('2')
    expect(container.querySelector('.rr-latency-mark[data-percentile="95"]')?.getAttribute('data-bin')).toBe('4')
    expect(container.querySelector('.rr-latency-mark[data-percentile="99"]')?.getAttribute('data-bin')).toBe('4')

    // Left-side green bar on bin 1 (count=132 behind blue=470 in value) MUST sit at baseline y+h===176 and strictly AFTER all dimmed blue bars in SVG DOM order.
    const greenBin1 = container.querySelector<SVGRectElement>(`rect[data-bin="1"][data-series="${longSecondSeries}"]`)!
    expect(greenBin1.getAttribute('data-selected')).toBe('true')
    expect(Math.abs(Number(greenBin1.getAttribute('y')) + Number(greenBin1.getAttribute('height')) - 176)).toBeLessThan(0.5)

    const allBars = Array.from(container.querySelectorAll<SVGRectElement>('g.rr-latency-bars rect.rr-latency-bar'))
    const lastDimmedIdx = allBars.reduce((acc, el, idx) => (el.getAttribute('data-dimmed') === 'true' ? idx : acc), -1)
    const firstSelectedIdx = allBars.findIndex(el => el.getAttribute('data-series') === longSecondSeries && el.getAttribute('data-selected') === 'true')
    expect(lastDimmedIdx).toBeGreaterThanOrEqual(0)
    expect(firstSelectedIdx).toBeGreaterThan(lastDimmedIdx)

    // Hovering bin 1 (where dimmed Checkout is taller at 470) keeps Checkout dimmed and behind greenBin1 in DOM order.
    const segBlueBin1 = container.querySelector<SVGRectElement>('rect[data-bin="1"][data-series="Checkout"]')!
    const hx = Number(segBlueBin1.getAttribute('x')) - 52 + Number(segBlueBin1.getAttribute('width')) / 2
    const hy = Number(segBlueBin1.getAttribute('y')) - 18 + 4
    await pointer(hit, 'pointermove', hx, hy)

    expect(segBlueBin1.classList.contains('rr-latency-bar--dimmed')).toBe(true)
    const afterHoverBars = Array.from(container.querySelectorAll<SVGRectElement>('g.rr-latency-bars rect.rr-latency-bar'))
    const maxDimmedAfterHover = afterHoverBars.reduce((acc, el, idx) => (el.getAttribute('data-dimmed') === 'true' ? idx : acc), -1)
    const minSelectedAfterHover = afterHoverBars.findIndex(el => el.getAttribute('data-series') === longSecondSeries && el.getAttribute('data-selected') === 'true')
    expect(minSelectedAfterHover).toBeGreaterThan(maxDimmedAfterHover)

    const tip = container.querySelector<HTMLElement>('[data-testid="latency-histogram-tooltip"]')!
    expect(tip).not.toBeNull()
    const seriesTexts = Array.from(tip.querySelectorAll('.rr-latency-tooltip-series-text')).map(el => el.textContent)
    expect(seriesTexts).toContain(`${longSecondSeries} (2611+IDWOL)`)

    // Clearing selection restores overall P50/P95/P99, samples, and Over SLA.
    await click(buttonByText(container, 'Clear selection')!)
    expect(container.querySelector('.rr-latency-summary')?.textContent).toContain('2,714 samples')
    expect(buttonByText(container, 'Over SLA 90 (3.3%)')).not.toBeUndefined()
    expect(buttonByText(container, 'P50 320 ms')).not.toBeUndefined()
    expect(buttonByText(container, 'P95 820 ms')).not.toBeUndefined()
    expect(buttonByText(container, 'P99 1,350 ms')).not.toBeUndefined()
  })

  it('scopes per-series slaMs and reverts consistently in table view, pins active contributors across >6 series, and clamps right-edge clicks', async () => {
    const seriesList = Array.from({ length: 7 }, (_, i) => ({
      name: `Tx_${i}`,
      group: `G${i}`,
      count: (7 - i) * 20,
      over_sla_count: i === 6 ? 5 : 2,
      p50_ms: 250 + i * 20,
      p95_ms: 480 + i * 40,
      p99_ms: 700 + i * 60,
      counts: [0, 0, (7 - i) * 20, 0, 0],
    }))
    const totalCount = seriesList.reduce((sum, s) => sum + s.count, 0)
    mocks.get.mockResolvedValue(
      distribution({
        count: totalCount,
        over_sla_count: 17,
        histogram: {
          edges_ms: EDGES,
          counts: [0, 0, totalCount, 0, 0],
          series: seriesList,
        },
        percentile_curve: [
          { p: 50, ms: 300 },
          { p: 95, ms: 620 },
          { p: 99, ms: 880 },
        ],
      }),
    )
    const container = await mount(
      <LatencyDistribution
        testId="run-1"
        population="transaction"
        slaMs={800}
        runStartMs={RUN_START_MS}
        itemsMeta={seriesList.map((s, i) => ({
          name: s.name,
          displayName: s.name,
          groups: [s.group],
          color: `var(--chart-${(i % 8) + 1})`,
          ...(s.name === 'Tx_6' ? { slaMs: 300 } : {}),
        }))}
      />,
    )
    await settle()

    // Select lowest-count series Tx_6 via legend pill: overrides Limit to 300 ms and pins Tx_6 into tooltip despite 6 taller series.
    await click(container.querySelector<HTMLButtonElement>('button[data-hist-series="Tx_6"]')!)
    expect(container.querySelector('.rr-latency-summary')?.textContent).toContain('20 samples')
    expect(container.querySelector('[aria-label="Marks"]')?.textContent).toContain('SLA limit 300 ms')

    const hit = container.querySelector<HTMLButtonElement>('[data-testid="latency-histogram-hit"]')!
    const segBin2 = container.querySelector<SVGRectElement>('rect[data-bin="2"][data-series="Tx_6"]')!
    const bx = Number(segBin2.getAttribute('x')) - 52 + Number(segBin2.getAttribute('width')) / 2
    const by = Number(segBin2.getAttribute('y')) - 18 + 4
    await pointer(hit, 'pointermove', bx, by)
    const tip = container.querySelector<HTMLElement>('[data-testid="latency-histogram-tooltip"]')!
    const tipLabels = Array.from(tip.querySelectorAll('.rr-latency-tooltip-series-text')).map(el => el.textContent)
    expect(tipLabels).toHaveLength(6)
    expect(tipLabels[0]).toBe('Tx_6 (G6)')

    // Chart-mode CSV exports the selected series (20 samples), whereas table-mode CSV exports whole-run rows.
    const csvSampleSum = async () => {
      await click(container.querySelector('button[aria-label="Export Latency distribution data as CSV"]')!)
      const last = mocks.downloads[mocks.downloads.length - 1]
      const text = await last.blob.text()
      return text.trim().split('\n').slice(1).reduce((sum, line) => sum + Number(line.split(',')[2].replace(/"/g, '').trim()), 0)
    }
    expect(await csvSampleSum()).toBe(20)

    // Switching to table view reverts sample count, Limit, CSV export, and summary marks cleanly to whole-run table scope.
    await click(buttonByText(container, 'View as table')!)
    expect(await csvSampleSum()).toBe(totalCount)
    const summaryText = container.querySelector('.rr-latency-summary')?.textContent ?? ''
    expect(summaryText).toContain(`${totalCount} samples`)
    expect(summaryText).toContain('P50 300 ms')
    expect(summaryText).toContain('P95 620 ms')
    expect(summaryText).toContain('P99 880 ms')
    expect(summaryText).not.toContain('P95 720 ms')
    expect(summaryText).toContain('Limit 800 ms')
    expect(summaryText).not.toContain('Limit 300 ms')

    // Returning to chart view restores Tx_6 scoping; clicking Tx_6's P95 then Legend Clear clears stale percentile & band state.
    const tableToggle = buttonByText(container, 'View as table')!
    expect(tableToggle.getAttribute('aria-pressed')).toBe('true')
    await click(tableToggle)
    expect(container.querySelector('.rr-latency-summary')?.textContent).toContain('20 samples')
    await click(buttonByText(container, 'P95 720 ms')!)
    expect(container.querySelector('.rr-latency-mark--active')?.getAttribute('data-percentile')).toBe('95')
    expect(container.querySelector('[data-testid="latency-histogram-selection"]')).not.toBeNull()
    const legendClear = buttonByText(container.querySelector('[aria-label="Transactions and groups"]')!, 'Clear')!
    await click(legendClear)
    expect(container.querySelector('.rr-latency-mark--active')).toBeNull()
    expect(container.querySelector('[data-testid="latency-histogram-selection"]')).toBeNull()

    // Clicking/dragging at the rightmost plot edge clamps to the final bin and never exceeds 100.0%.
    const hitBtn = container.querySelector<HTMLButtonElement>('[data-testid="latency-histogram-hit"]')!
    const rightEdgeX = Number.parseFloat(hitBtn.style.width || '548') + 200
    await pointer(hitBtn, 'pointermove', rightEdgeX, 50)
    expect(container.querySelector('[data-testid="latency-histogram-tooltip"]')?.textContent).toContain('1,600 ms–3,200 ms')
    await pointer(hitBtn, 'pointerdown', 0, 50)
    await pointer(hitBtn, 'pointermove', rightEdgeX, 50)
    await pointer(hitBtn, 'pointerup', rightEdgeX, 50)
    const selectionText = container.querySelector('[data-testid="latency-histogram-selection"]')?.textContent ?? ''
    expect(selectionText).toContain('100 ms–3,200 ms')
    expect(selectionText).toContain('samples (100.0%)')
    expect(selectionText).not.toContain('NaN')

    // Narrow containers (< 372 px) keep tooltips anchored cleanly inside [6px, containerWidth - 6px].
    expect(tooltipPlacement(200, 60, 280)).toMatchObject({ left: 6, maxWidth: 268 })
    expect(tooltipPlacement(80, 60, 280)).toMatchObject({ right: 6, maxWidth: 268 })
    expect(tooltipPlacement(400, 60, 640)).toMatchObject({ maxWidth: 320 })

    // In-scale SLA with 0 breaching samples disables Over SLA 0 (0.0%) instead of selecting empty/within-SLA bins.
    mocks.get.mockResolvedValue(
      distribution({
        count: 650,
        over_sla_count: 50,
        histogram: {
          edges_ms: EDGES,
          counts: [100, 200, 300, 50, 0],
          series: [
            { name: 'FastTx', count: 450, over_sla_count: 0, counts: [100, 200, 150, 0, 0] },
            { name: 'SlowTx', count: 200, over_sla_count: 50, counts: [0, 0, 150, 50, 0] },
          ],
        },
      }),
    )
    const fastContainer = await mount(<LatencyDistribution testId="run-fast" population="transaction" slaMs={750} runStartMs={RUN_START_MS} />)
    await settle()
    const overallOverBtn = buttonByText(fastContainer, 'Over SLA 50 (7.7%)')! as HTMLButtonElement
    expect(overallOverBtn.disabled).toBe(false)
    await click(overallOverBtn)
    expect(overallOverBtn.getAttribute('aria-pressed')).toBe('true')
    expect(fastContainer.querySelector('[data-testid="latency-histogram-selection"]')?.textContent).toContain('Selected band:')
    await click(fastContainer.querySelector<HTMLButtonElement>('button[data-hist-series="FastTx"]')!)
    const fastOverBtn = buttonByText(fastContainer, 'Over SLA 0 (0.0%)')! as HTMLButtonElement
    expect(fastOverBtn.disabled).toBe(true)
    expect(fastOverBtn.getAttribute('aria-pressed')).toBe('false')
    await click(fastOverBtn)
    // Switching from overall Over SLA to FastTx clears the breach band and leaves Over SLA 0 disabled.
    const fastSelectionText = fastContainer.querySelector('[data-testid="latency-histogram-selection"]')?.textContent ?? ''
    expect(fastSelectionText).toContain('450 samples')
    expect(fastSelectionText).not.toContain(' in ')

    // Dragging a manual brush [0, 1] then plain-clicking SlowTx outside [0, 1] clears the band instead of leaving SlowTx dimmed.
    await click(buttonByText(fastContainer, 'Clear selection')!)
    const fastHit = fastContainer.querySelector<HTMLButtonElement>('[data-testid="latency-histogram-hit"]')!
    const xOf = (rect: SVGRectElement) => Number(rect.getAttribute('x')) - 52 + Number(rect.getAttribute('width')) / 2
    const yOf = (rect: SVGRectElement) => Number(rect.getAttribute('y')) - 18 + Math.min(4, Number(rect.getAttribute('height')) / 2)
    const fastBin0 = fastContainer.querySelector<SVGRectElement>('rect[data-bin="0"][data-series="FastTx"]')!
    const fastBin1 = fastContainer.querySelector<SVGRectElement>('rect[data-bin="1"][data-series="FastTx"]')!
    await pointer(fastHit, 'pointerdown', xOf(fastBin0), 50)
    await pointer(fastHit, 'pointermove', xOf(fastBin1), 50)
    await pointer(fastHit, 'pointerup', xOf(fastBin1), 50)
    await pointer(fastHit, 'click', xOf(fastBin1), 50)
    const slowBin3Before = fastContainer.querySelector<SVGRectElement>('rect[data-bin="3"][data-series="SlowTx"]')!
    expect(slowBin3Before.getAttribute('data-dimmed')).toBe('true')
    await pointer(fastHit, 'click', xOf(slowBin3Before), yOf(slowBin3Before))
    const slowBin3After = fastContainer.querySelector<SVGRectElement>('rect[data-bin="3"][data-series="SlowTx"]')!
    expect(slowBin3After.getAttribute('data-selected')).toBe('true')
    expect(slowBin3After.getAttribute('data-dimmed')).toBeNull()
    const slowSelText = fastContainer.querySelector('[data-testid="latency-histogram-selection"]')?.textContent ?? ''
    expect(slowSelText).toContain('200 samples')
    expect(slowSelText).not.toContain(' in ')

    // Dragging [0, 1] then toggling SlowTx from the legend clears the disjoint [0, 1] band rather than leaving all bars dimmed.
    await click(buttonByText(fastContainer, 'Clear selection')!)
    await pointer(fastHit, 'pointerdown', xOf(fastBin0), 50)
    await pointer(fastHit, 'pointermove', xOf(fastBin1), 50)
    await pointer(fastHit, 'pointerup', xOf(fastBin1), 50)
    // Keyboard Enter/Space (detail: 0) right after a drag without trailing click still switches to table view cleanly.
    await click(fastHit, { detail: 0 })
    const fastTableToggle = buttonByText(fastContainer, 'View as table')!
    expect(fastTableToggle.getAttribute('aria-pressed')).toBe('true')
    await click(fastTableToggle)
    await click(fastContainer.querySelector<HTMLButtonElement>('button[data-hist-series="SlowTx"]')!)
    const legendSlowText = fastContainer.querySelector('[data-testid="latency-histogram-selection"]')?.textContent ?? ''
    expect(legendSlowText).toContain('200 samples')
    expect(legendSlowText).not.toContain(' in ')

    // Toggling the last selected series off via legend pill preserves an overlapping manual [0, 1] band selection.
    await click(buttonByText(fastContainer, 'Clear selection')!)
    const freshFastHit = fastContainer.querySelector<HTMLButtonElement>('[data-testid="latency-histogram-hit"]')!
    await pointer(freshFastHit, 'pointerdown', xOf(fastBin0), 50)
    await pointer(freshFastHit, 'pointermove', xOf(fastBin1), 50)
    await pointer(freshFastHit, 'pointerup', xOf(fastBin1), 50)
    await click(fastContainer.querySelector<HTMLButtonElement>('button[data-hist-series="FastTx"]')!)
    expect(fastContainer.querySelector('[data-testid="latency-histogram-selection"]')?.textContent).toContain('FastTx')
    await click(fastContainer.querySelector<HTMLButtonElement>('button[data-hist-series="FastTx"]')!)
    const preservedBandText = fastContainer.querySelector('[data-testid="latency-histogram-selection"]')?.textContent ?? ''
    expect(preservedBandText).toContain('Selected band:')
    expect(preservedBandText).toContain('300 samples')

    // Switching to table view mid-drag (before pointerup) clears drag state so returning to histogram does not leave a stuck brush.
    await click(buttonByText(fastContainer, 'Clear selection')!)
    const hitMidDrag = fastContainer.querySelector<HTMLButtonElement>('[data-testid="latency-histogram-hit"]')!
    await pointer(hitMidDrag, 'pointerdown', xOf(fastBin0), 50)
    await pointer(hitMidDrag, 'pointermove', xOf(fastBin1), 50)
    expect(fastContainer.querySelector('.rr-latency-brush')).not.toBeNull()
    await click(buttonByText(fastContainer, 'View as table')!)
    await click(buttonByText(fastContainer, 'View as table')!)
    expect(fastContainer.querySelector('.rr-latency-brush')).toBeNull()
    const slowBin3AfterToggle = fastContainer.querySelector<SVGRectElement>('rect[data-bin="3"][data-series="SlowTx"]')!
    await pointer(fastContainer.querySelector<HTMLButtonElement>('[data-testid="latency-histogram-hit"]')!, 'pointermove', xOf(slowBin3AfterToggle), 50)
    expect(fastContainer.querySelector('.rr-latency-brush')).toBeNull()
  })

  it('toggles sigma bands on the histogram, updates on series selection, and hides the control in other views', async () => {
    mocks.get.mockResolvedValue(distribution({
      histogram: {
        edges_ms: EDGES,
        counts: [60, 220, 480, 180, 60],
        series: [
          { name: 'FastTx', group: 'Core', count: 500, counts: [60, 220, 220, 0, 0], p50_ms: 280, p95_ms: 480, p99_ms: 560 },
          { name: 'SlowTx', group: 'Core', count: 500, counts: [0, 0, 260, 180, 60], p50_ms: 720, p95_ms: 1450, p99_ms: 2200 },
        ],
      },
    }))

    const container = await mount(<LatencyDistribution testId="run-sigma" population="transaction" slaMs={SLA_MS} />)

    // Off by default on LatencyDistribution.
    const sigmaButton = buttonByText(container, 'Sigma bands')!
    expect(sigmaButton).toBeDefined()
    expect(sigmaButton.getAttribute('aria-pressed')).toBe('false')
    expect(container.querySelector('[data-testid="latency-histogram-sigma-bands"]')).toBeNull()
    expect(container.querySelector('.rr-chart-legend')?.textContent).not.toContain('±1σ / ±2σ bands')

    // Enable sigma bands.
    await click(sigmaButton)
    expect(sigmaButton.getAttribute('aria-pressed')).toBe('true')
    const bandsGroup = container.querySelector('[data-testid="latency-histogram-sigma-bands"]')
    expect(bandsGroup).not.toBeNull()
    expect(bandsGroup?.querySelector('.rr-latency-sigma-band--one')).not.toBeNull()
    expect(bandsGroup?.querySelector('.rr-latency-sigma-band--two')).not.toBeNull()

    const initialLabels = Array.from(bandsGroup!.querySelectorAll('.rr-latency-sigma-label'))
    expect(initialLabels.length).toBeGreaterThan(0)
    const labelXs = initialLabels.map(node => Number(node.getAttribute('x'))).sort((a, b) => a - b)
    for (let i = 1; i < labelXs.length; i += 1) {
      expect(labelXs[i] - labelXs[i - 1]).toBeGreaterThanOrEqual(26)
    }

    const legendTextBefore = container.querySelector('[aria-label="Marks"]')?.textContent ?? ''
    expect(legendTextBefore).toContain('±1σ / ±2σ bands')

    // Filtering to FastTx recomputes sigma bands to FastTx's distribution.
    await click(container.querySelector<HTMLButtonElement>('button[data-hist-series="FastTx"]')!)
    const legendTextAfter = container.querySelector('[aria-label="Marks"]')?.textContent ?? ''
    expect(legendTextAfter).toContain('±1σ / ±2σ bands')
    expect(legendTextAfter).not.toBe(legendTextBefore)

    // Hidden in curve, heatmap, and table views.
    await click(buttonByText(container, 'Percentile curve')!)
    expect(buttonByText(container, 'Sigma bands')).toBeUndefined()
    await click(buttonByText(container, 'Over time')!)
    expect(buttonByText(container, 'Sigma bands')).toBeUndefined()
    await click(buttonByText(container, 'Histogram')!)
    await click(buttonByText(container, 'View as table')!)
    expect(buttonByText(container, 'Sigma bands')).toBeUndefined()
    await click(buttonByText(container, 'View as table')!)

    // Toggling off hides bands again; toggling back on + SVG export preserves translucent fill-opacity on sigma bands.
    await click(buttonByText(container, 'Sigma bands')!)
    expect(buttonByText(container, 'Sigma bands')!.getAttribute('aria-pressed')).toBe('false')
    expect(container.querySelector('[data-testid="latency-histogram-sigma-bands"]')).toBeNull()
    await click(buttonByText(container, 'Sigma bands')!)
    await click(container.querySelector<HTMLButtonElement>('button[aria-label*="image as SVG" i]')!)
    expect(mocks.downloads.length).toBeGreaterThanOrEqual(1)
    const exportedSvg = await mocks.downloads[mocks.downloads.length - 1].blob.text()
    expect(exportedSvg).toContain('fill-opacity="0.06"')
    expect(exportedSvg).toContain('fill-opacity="0.11"')
    expect(exportedSvg).toContain('stroke-width="1.75"')

    // Percentile curve and Over time standalone SVG exports must retain SLA and P95 halo stroke/fill attributes.
    await click(buttonByText(container, 'Percentile curve')!)
    await click(container.querySelector<HTMLButtonElement>('button[aria-label*="image as SVG" i]')!)
    const curveSvg = await mocks.downloads[mocks.downloads.length - 1].blob.text()
    expect(curveSvg).toContain('stroke-width="2.5"')
    expect(curveSvg).toContain('stroke-dasharray="6 3"')
    expect(curveSvg).toContain('class="rr-latency-sla-halo"')
    expect(curveSvg).toContain('stroke-width="5"')

    await click(buttonByText(container, 'Over time')!)
    await click(container.querySelector<HTMLButtonElement>('button[aria-label*="image as SVG" i]')!)
    const heatmapSvg = await mocks.downloads[mocks.downloads.length - 1].blob.text()
    expect(heatmapSvg).toContain('stroke-width="2.5"')
    expect(heatmapSvg).toContain('stroke-dasharray="6 3"')
    expect(heatmapSvg).toContain('class="rr-latency-sla-halo"')
    expect(heatmapSvg).toContain('class="rr-latency-p95-halo"')
    expect(heatmapSvg).toContain('stroke-width="4"')
    expect(heatmapSvg).toMatch(/class="rr-latency-p95-halo"[^>]*fill="none"/)
  })

  it('shows mixed-SLA note when scope has disagreeing SLAs and updates SLA line across single and multi-series legend selections', async () => {
    mocks.get.mockResolvedValue(distribution({
      count: 600,
      histogram: {
        edges_ms: EDGES,
        counts: [60, 180, 240, 90, 30],
        series: [
          { name: 'Tx_A', group: 'Core', count: 200, counts: [20, 60, 100, 20, 0], p50_ms: 320, p95_ms: 680, p99_ms: 780 },
          { name: 'Tx_B', group: 'Core', count: 200, counts: [20, 80, 80, 20, 0], p50_ms: 300, p95_ms: 710, p99_ms: 790 },
          { name: 'Tx_C', group: 'Special', count: 200, counts: [20, 40, 60, 50, 30], p50_ms: 520, p95_ms: 2100, p99_ms: 2800 },
        ],
      },
    }))

    const itemsMeta = [
      { name: 'Tx_A', displayName: 'Tx_A', groups: ['Core'], color: 'var(--chart-1)', slaMs: 800 },
      { name: 'Tx_B', displayName: 'Tx_B', groups: ['Core'], color: 'var(--chart-2)', slaMs: 800 },
      { name: 'Tx_C', displayName: 'Tx_C', groups: ['Special'], color: 'var(--chart-3)', slaMs: 3000 },
    ]

    const container = await mount(
      <LatencyDistribution
        testId="run-mixed"
        population="transaction"
        itemsMeta={itemsMeta}
        runStartMs={RUN_START_MS}
      />,
    )

    expect(container.querySelector('[data-testid="latency-mixed-sla-note"]')?.textContent).toContain('SLAs vary by transaction')
    expect(container.querySelector('.rr-latency-limit')).toBeNull()

    await click(buttonByText(container, 'Percentile curve')!)
    expect(container.querySelector('[data-testid="latency-mixed-sla-note"]')?.textContent).toContain('SLAs vary by transaction')
    await click(buttonByText(container, 'Over time')!)
    expect(container.querySelector('[data-testid="latency-mixed-sla-note"]')?.textContent).toContain('SLAs vary by transaction')
    await click(buttonByText(container, 'Histogram')!)

    // Selecting Tx_C alone resolves to SLA 3,000 ms and clears mixed-SLA note.
    await click(container.querySelector<HTMLButtonElement>('button[data-hist-series="Tx_C"]')!)
    expect(container.querySelector('[aria-label="Marks"]')?.textContent).toContain('SLA limit 3,000 ms')
    expect(container.querySelector('[data-testid="latency-mixed-sla-note"]')).toBeNull()

    // Deselect Tx_C and select two 800 ms series: agrees on SLA 800 ms.
    await click(container.querySelector<HTMLButtonElement>('button[data-hist-series="Tx_C"]')!)
    await click(container.querySelector<HTMLButtonElement>('button[data-hist-series="Tx_A"]')!)
    await click(container.querySelector<HTMLButtonElement>('button[data-hist-series="Tx_B"]')!)
    expect(container.querySelector('[aria-label="Marks"]')?.textContent).toContain('SLA limit 800 ms')
    expect(container.querySelector('[data-testid="latency-mixed-sla-note"]')).toBeNull()

    // Add Tx_C (3,000 ms) into the selection: conflicting SLAs restore mixed-SLA note and drop the line.
    await click(container.querySelector<HTMLButtonElement>('button[data-hist-series="Tx_C"]')!)
    expect(container.querySelector('[data-testid="latency-mixed-sla-note"]')?.textContent).toContain('SLAs vary by transaction')
    expect(container.querySelector('.rr-latency-limit')).toBeNull()

    // Mixed SLA hidden inside __other__ tail items must still surface the mixed-SLA note when unselected, selecting __other__ alone, or Tx_A + __other__.
    mocks.get.mockResolvedValue(distribution({
      count: 600,
      histogram: {
        edges_ms: EDGES,
        counts: [60, 180, 240, 90, 30],
        series: [
          { name: 'Tx_A', group: 'Core', count: 200, counts: [20, 60, 100, 20, 0] },
          { name: 'Tx_B', group: 'Core', count: 200, counts: [20, 80, 80, 20, 0] },
          { name: '__other__', is_other: true, count: 200, counts: [20, 40, 60, 50, 30] },
        ],
      },
    }))
    const tailMixedMeta = [
      { name: 'Tx_A', displayName: 'Tx_A', color: 'var(--chart-1)', slaMs: 800 },
      { name: 'Tx_B', displayName: 'Tx_B', color: 'var(--chart-2)', slaMs: 800 },
      { name: 'TailMixedA', displayName: 'TailMixedA', color: 'var(--chart-3)', slaMs: 800 },
      { name: 'TailMixedB', displayName: 'TailMixedB', color: 'var(--chart-4)', slaMs: 3000 },
    ]
    const otherMixedContainer = await mount(
      <LatencyDistribution testId="run-other-mixed" population="transaction" itemsMeta={tailMixedMeta} />,
    )
    expect(otherMixedContainer.querySelector('[data-testid="latency-mixed-sla-note"]')?.textContent).toContain('SLAs vary by transaction')
    await click(otherMixedContainer.querySelector<HTMLButtonElement>('button[data-hist-series="__other__"]')!)
    expect(otherMixedContainer.querySelector('[data-testid="latency-mixed-sla-note"]')?.textContent).toContain('SLAs vary by transaction')
    await click(otherMixedContainer.querySelector<HTMLButtonElement>('button[data-hist-series="Tx_A"]')!)
    expect(otherMixedContainer.querySelector('[data-testid="latency-mixed-sla-note"]')?.textContent).toContain('SLAs vary by transaction')

    // Uniform tail item in __other__ (same 800 ms) preserves SLA limit 800 ms when Tx_A + __other__ are selected.
    const uniformTailMeta = [
      { name: 'Tx_A', displayName: 'Tx_A', color: 'var(--chart-1)', slaMs: 800 },
      { name: 'Tx_B', displayName: 'Tx_B', color: 'var(--chart-2)', slaMs: 800 },
      { name: 'TailSame', displayName: 'TailSame', color: 'var(--chart-3)', slaMs: 800 },
    ]
    const otherUniformContainer = await mount(
      <LatencyDistribution testId="run-other-uniform" population="transaction" slaMs={800} itemsMeta={uniformTailMeta} />,
    )
    await click(otherUniformContainer.querySelector<HTMLButtonElement>('button[data-hist-series="Tx_A"]')!)
    await click(otherUniformContainer.querySelector<HTMLButtonElement>('button[data-hist-series="__other__"]')!)
    expect(otherUniformContainer.querySelector('[aria-label="Marks"]')?.textContent).toContain('SLA limit 800 ms')
    expect(otherUniformContainer.querySelector('[data-testid="latency-mixed-sla-note"]')).toBeNull()
  })
})
