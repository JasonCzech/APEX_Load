// @vitest-environment jsdom
import { act, useState } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ArchiveLatencyDistribution } from '../../../types/latencyDistribution'
import { RUN_START_MS, SLA_MS } from './__fixtures__/csi2611'
import { buttonByText, click, mount, unmountAll } from './__fixtures__/mount'
import LatencyDistribution from './LatencyDistribution'
import { binIndexOf, columnPercentile, coverageText, heatLegend, heatLevel, heatmapColumns, HEAT_COLOURS, histogramBinStats, latencyViews, logScale } from './latencyDistributionModel'

async function pointer(target: Element, type: string, clientX: number, clientY = 50) {
  await act(async () => {
    target.dispatchEvent(new MouseEvent(type, { bubbles: true, clientX, clientY, button: 0, detail: 1 }))
  })
}

const mocks = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('../../../hooks/useApi', () => ({ useApi: () => ({ getTestArchiveLatencyDistribution: mocks.get }) }))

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

beforeEach(() => { mocks.get.mockReset() })
afterEach(unmountAll)

describe('latencyDistributionModel', () => {
  it('states coverage only when the archive kept fewer samples than the report counts', () => {
    expect(coverageText({ count: 18_946, expected_count: 19_523, coverage_pct: 97.04 })).toMatch(/^Covers 97% of the run's 19,523 samples/)
    expect(coverageText({ count: 19_523, expected_count: 19_523, coverage_pct: 100 })).toBeNull()
    expect(coverageText({ count: 10 })).toBeNull()
    expect(coverageText({ count: 9_996, expected_count: 10_000 })).toMatch(/^Covers >99%/)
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
})

describe('LatencyDistribution', () => {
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
})
