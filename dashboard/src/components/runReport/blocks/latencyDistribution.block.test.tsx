// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { MetricsHistoryPoint, RunArchiveReport } from '../../../types'
import type { ArchiveLatencyDistribution } from '../../../types/latencyDistribution'
import type { CapturedFigure, FigureMeta } from './captureFigure'
import { latencyDistributionBlock, latencyDistributionScope, latencyItemsMeta, snapshotLatencyDistribution, type LatencyDistributionBlockView } from './latencyDistribution'
import LatencyDistributionStage from './LatencyDistributionStage'
import type { BlockContext } from './types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const mocks = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('../../../hooks/useApi', () => ({ useApi: () => ({ getTestArchiveLatencyDistribution: mocks.get }) }))

const START = Date.parse('2026-11-02T15:00:00Z')
const EDGES = [100, 200, 400, 800, 1600, 3200]

function distribution(overrides: Partial<ArchiveLatencyDistribution> = {}): ArchiveLatencyDistribution {
  return {
    population: 'transaction',
    name: 'CSI_Inquiry',
    count: 1000,
    errors: 2,
    intervals: 10,
    quality: 'sketch',
    expected_count: 1030,
    coverage_pct: 97.09,
    histogram: { edges_ms: EDGES, counts: [20, 180, 560, 200, 40] },
    percentile_curve: [{ p: 50, ms: 520 }, { p: 90, ms: 980 }, { p: 95, ms: 1149 }, { p: 99, ms: 1400 }],
    heatmap: {
      time_edges: [0, 1, 2].map(minute => new Date(START + minute * 60_000).toISOString()),
      latency_edges_ms: EDGES,
      counts: [[10, 100, 300, 80, 10], [10, 80, 260, 120, 30]],
    },
    ...overrides,
  }
}

const history = [0, 60, 120].map(second => ({ time: '', timestampMs: START + second * 1000, vusers: 5, p95: 900 }) as MetricsHistoryPoint)

const context = (overrides: Partial<BlockContext> = {}): BlockContext => ({
  testId: 'run-1',
  report: { manifest: {} } as unknown as RunArchiveReport,
  history,
  kpis: [],
  population: 'transaction',
  populationLabel: 'Transactions',
  timeZone: 'UTC',
  startedAt: '2026-11-02T15:00:00Z',
  runStartMs: START,
  goalConfig: { p95_latency_ms: 800 } as BlockContext['goalConfig'],
  distributionPopulation: 'script',
  api: { getTestArchiveLatencyDistribution: mocks.get },
  scoreboard: { rows: [] },
  ...overrides,
})

// eslint-disable-next-line @typescript-eslint/no-unused-vars
const fakeCapture = vi.fn(async (svg: SVGSVGElement, _meta?: FigureMeta): Promise<CapturedFigure> => ({
  svg_b64: '',
  png_b64: 'iVBORw0KGgo=',
  width: Number(svg.getAttribute('width')),
  height: Number(svg.getAttribute('height')),
  pngWidth: Number(svg.getAttribute('width')),
  pngHeight: Number(svg.getAttribute('height')),
}))

describe('Latency distribution block', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    fakeCapture.mockClear()
    mocks.get.mockReset()
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  const stage = async (ctx: BlockContext, view: LatencyDistributionBlockView) => {
    await act(async () => root.render(<LatencyDistributionStage ctx={ctx} view={view} />))
    await act(async () => { await Promise.resolve() })
  }

  it('asks for the page\'s scope and window, and captures the histogram with its bins and the coverage line in the scope', async () => {
    mocks.get.mockResolvedValue(distribution())
    const ctx = context()
    const view = { tx: ['CSI_Inquiry'], from: 60_000, to: 120_000 }
    await stage(ctx, view)
    const snapshot = await snapshotLatencyDistribution(ctx, view, container, { capture: fakeCapture })
    // The snapshot and the stage's card ask the same question.
    const query = { population: 'script', name: 'CSI_Inquiry', from: '2026-11-02T15:01:00.000Z', to: '2026-11-02T15:02:00.000Z', sla_ms: 800 }
    expect(mocks.get).toHaveBeenCalledWith('run-1', query, expect.anything())
    expect(mocks.get.mock.calls.every(call => JSON.stringify(call[1]) === JSON.stringify(query))).toBe(true)
    expect(snapshot.scope).toMatch(/^Latency distribution for: CSI_Inquiry · Window 0:01:00–0:02:00 from run start · 1,000 samples · Covers 97% of the run's 1,030 samples/)
    expect(snapshot.figures).toHaveLength(1)
    expect(snapshot.figures?.[0].id).toBe('latency-histogram')
    const [table] = snapshot.tables ?? []
    expect(table.columns.map(column => column.label)).toEqual(['Response time', 'Samples'])
    expect(table.rows[2]).toEqual(['400 ms–800 ms', '560'])
    expect(snapshot.facts?.map(fact => [fact.label, fact.value])).toEqual([['Samples', '1,000'], ['P50', '520 ms'], ['P95', '1,149 ms'], ['P99', '1,400 ms'], ['Limit', '800 ms']])
  })

  it('draws the chosen view: the heatmap\'s table has one row per time column', async () => {
    mocks.get.mockResolvedValue(distribution())
    const ctx = context()
    await stage(ctx, { mode: 'heatmap' })
    expect(container.querySelector('[aria-pressed="true"]')?.textContent).toBe('Over time')
    const snapshot = await snapshotLatencyDistribution(ctx, { mode: 'heatmap' }, container, { capture: fakeCapture })
    expect(snapshot.figures?.[0].title).toBe('Latency distribution over time')
    expect(snapshot.tables?.[0].columns.map(column => column.label)).toEqual(['From', 'To', 'Samples', 'P95'])
    expect(snapshot.tables?.[0].rows.map(row => row.slice(0, 3))).toEqual([['0:00', '1:00', '500'], ['1:00', '2:00', '500']])
    expect(snapshot.scope).toMatch(/^Latency distribution for: All transactions · Whole run/)
  })

  it('counts the timed samples, and says how many were not', async () => {
    mocks.get.mockResolvedValue(distribution({ count: 1400, not_timed: 400, over_sla_count: 100 }))
    const ctx = context()
    await stage(ctx, {})
    const snapshot = await snapshotLatencyDistribution(ctx, {}, container, { capture: fakeCapture })
    expect(snapshot.facts?.find(fact => fact.label === 'Samples')?.value).toBe('1,000')
    expect(snapshot.notes?.some(note => note.startsWith('400 of 1,400 samples not timed'))).toBe(true)
    mocks.get.mockResolvedValue(distribution({ count: 7, not_timed: 7 }))
    expect((await snapshotLatencyDistribution(ctx, {}, null)).notes?.[0]).toMatch(/^Not timed: none of the 7 samples/)
  })

  it('says so when the run kept no distributions', async () => {
    mocks.get.mockRejectedValue(Object.assign(new Error('not found'), { status: 404 }))
    const snapshot = await snapshotLatencyDistribution(context(), {}, null)
    expect(snapshot.notes).toEqual(['Latency distributions were not captured for this run.'])
    expect(snapshot.figures).toEqual([])
  })

  it('maps its mode, window and the Filters rail\'s selection, and is unavailable without a report', () => {
    // The Filters rail sets tx without txOnly: the selection is held all the same.
    const page = { graphs: ['vusers'], tx: ['Checkout'], from: 1000, to: 5000, mode: 'curve', stage: true }
    const view = latencyDistributionBlock.pickView(page)
    expect(view).toEqual({ from: 1000, to: 5000, tx: ['Checkout'], mode: 'curve' })
    expect(latencyDistributionBlock.toDefinitionView(view)).toEqual({ mode: 'curve', window: { mode: 'absolute', from_ms: 1000, to_ms: 5000 }, transactions: ['Checkout'] })
    // Several selected items: the card merges them, and the definition keeps the list.
    expect(latencyDistributionBlock.pickView({ tx: ['A', 'B'] })).toEqual({ tx: ['A', 'B'] })
    expect(latencyDistributionBlock.toDefinitionView({ tx: ['A', 'B'] })).toEqual({ transactions: ['A', 'B'] })
    expect(latencyDistributionBlock.fromDefinitionView({ transactions: ['A', 'B'] })).toEqual({ tx: ['A', 'B'] })
    // An older draft held the one name as a string.
    expect(latencyDistributionBlock.pickView({ tx: 'Checkout' })).toEqual({ tx: ['Checkout'] })
    expect(latencyDistributionBlock.available(context({ report: null }))).toBe(false)
    expect(latencyDistributionBlock.available(context())).toBe(true)
  })

  it('asks for the selected items, VUsers range and groups the page sends, and states them in the scope', async () => {
    mocks.get.mockResolvedValue(distribution({ name: undefined }))
    const filters: BlockContext['filters'] = {
      selected: ['tx_a', 'tx_b'],
      all: ['tx_a', 'tx_b', 'tx_c'],
      groups: ['Browse'],
      allGroups: ['Browse', 'Buy'],
      groupsOf: () => ['Other'],
      displayName: name => name === 'tx_a' ? 'Login' : name === 'tx_b' ? 'Search' : name,
      vusersMin: 10,
      vusersMax: 50,
    }
    // Any population: the page sends the selection whatever it is.
    const ctx = context({ filters, population: 'action', distributionPopulation: 'action' })
    const view = latencyDistributionBlock.pickView({ tx: ['tx_a', 'tx_b'] })
    await stage(ctx, view)
    const snapshot = await snapshotLatencyDistribution(ctx, view, container, { capture: fakeCapture })
    const query = { population: 'action', names: ['tx_a', 'tx_b'], vusers_min: 10, vusers_max: 50, vuser_group: ['Browse'], sla_ms: 800 }
    expect(mocks.get).toHaveBeenCalledWith('run-1', query, expect.anything())
    // The stage's card asks the same question (its query lists the same keys, undefined ones included).
    for (const call of mocks.get.mock.calls) expect(JSON.parse(JSON.stringify(call[1]))).toEqual(query)
    expect(snapshot.scope).toMatch(/^Latency distribution for: 2 selected items · VUsers 10–50 \(Login, Search\) · 1,000 samples/)
  })

  it('names one selected item by the rail\'s display name, in any population', async () => {
    mocks.get.mockResolvedValue(distribution())
    const filters: BlockContext['filters'] = { selected: ['tx_a'], all: ['tx_a'], groups: [], allGroups: [], groupsOf: () => [], displayName: () => 'Login' }
    const ctx = context({ filters, population: 'action' })
    await stage(ctx, { tx: ['tx_a'] })
    const snapshot = await snapshotLatencyDistribution(ctx, { tx: ['tx_a'] }, container, { capture: fakeCapture })
    expect(mocks.get).toHaveBeenCalledWith('run-1', { population: 'script', name: 'tx_a', sla_ms: 800 }, expect.anything())
    expect(snapshot.scope).toMatch(/^Latency distribution for: Login · 1,000 samples/)
  })

  it('draws the card\'s multi-series histogram: the rail\'s names and colour order, the legend in the figure, and the exact count over the limit', async () => {
    // The server lists the series in its own order (tx_b first); the page colours them by the rail's order.
    const histogram = {
      edges_ms: EDGES,
      counts: [20, 180, 560, 200, 40],
      series: [
        { name: 'tx_b', count: 400, counts: [10, 90, 200, 80, 20], over_sla_count: 100 },
        { name: 'tx_a', count: 600, counts: [10, 90, 360, 120, 20], over_sla_count: 140 },
      ],
    }
    mocks.get.mockResolvedValue(distribution({ name: undefined, histogram, over_sla_count: 240 }))
    const filters: BlockContext['filters'] = {
      selected: [],
      all: ['tx_a', 'tx_b'],
      groups: [],
      allGroups: ['Browse'],
      groupsOf: () => ['Browse'],
      displayName: name => name === 'tx_a' ? 'Login' : name === 'tx_b' ? 'Search' : name,
    }
    const ctx = context({ filters })
    await stage(ctx, {})
    const buttons = [...container.querySelectorAll<HTMLElement>('button[data-hist-series]')]
    // The stage's card is handed the page's item meta: display names and the rail's colour slots, not raw names in server order.
    expect(buttons.map(button => [button.dataset.histSeries, button.textContent])).toEqual([['tx_b', 'Search · Browse'], ['tx_a', 'Login · Browse']])
    const swatch = (key: string) => container.querySelector<HTMLElement>(`button[data-hist-series="${key}"] .rr-chart-swatch`)?.style.background
    expect(swatch('tx_a')).toBe('var(--chart-1)')
    expect(swatch('tx_b')).toBe('var(--chart-2)')
    const snapshot = await snapshotLatencyDistribution(ctx, {}, container, { capture: fakeCapture })
    // The figure carries the card's HTML legend, and its alt text names the series.
    const meta = fakeCapture.mock.calls[0][1]
    expect(meta?.legend?.map(item => item.label)).toEqual(['Search · Browse', 'Login · Browse'])
    expect(meta?.legend?.every(item => item.color !== '')).toBe(true)
    expect(meta?.alt).toMatch(/Series: Search · Browse, Login · Browse\.$/)
    expect(snapshot.facts?.find(fact => fact.label === 'Over SLA')).toEqual({ label: 'Over SLA', value: '240 (24.0%)', tone: 'bad' })
  })

  it('hands the card each item\'s own SLA, as the page\'s item meta does', () => {
    const filters: BlockContext['filters'] = { selected: ['tx_a'], all: ['tx_a', 'tx_b'], groups: [], allGroups: [], groupsOf: () => [], displayName: name => name.toUpperCase() }
    const slaResults = [{ group: 'g', transaction: 'tx_a', threshold_ms: 650 }] as unknown as BlockContext['slaResults']
    const ctx = context({ filters, slaResults })
    expect(latencyItemsMeta(ctx, ['tx_a'])).toEqual([{ name: 'tx_a', displayName: 'TX_A', color: 'var(--chart-1)', slaMs: 650 }])
    expect(latencyItemsMeta(ctx, [])?.map(item => [item.name, item.color])).toEqual([['tx_a', 'var(--chart-1)'], ['tx_b', 'var(--chart-2)']])
    expect(latencyItemsMeta(context(), [])).toBeUndefined()
  })

  it('resolves script/scenario SLA on All transactions and handles mixed SLAs in block scopes', async () => {
    mocks.get.mockResolvedValue(distribution({ name: undefined }))
    const filters: BlockContext['filters'] = {
      selected: [],
      all: ['InquireCollectionData', 'InquireAccountProfile'],
      groups: [],
      allGroups: ['2611+ICD+T3', '2611+IAP-IDP'],
      groupsOf: names => (names[0] === 'InquireAccountProfile' ? ['2611+IAP-IDP'] : ['2611+ICD+T3']),
      displayName: name => name,
    }

    // Uniform 2000 ms across both groups overrides goalConfig.p95_latency_ms (800 ms) even with nothing selected.
    const uniformCtx = context({
      filters,
      report: {
        manifest: {
          provenance: {
            groups: [
              { name: '2611+ICD+T3', transaction_response_time_sla_ms: 2000 },
              { name: '2611+IAP-IDP', transaction_response_time_sla_ms: 2000 },
            ],
          },
        },
      } as unknown as RunArchiveReport,
    })
    await stage(uniformCtx, {})
    expect(mocks.get).toHaveBeenCalledWith('run-1', expect.objectContaining({ sla_ms: 2000 }), expect.anything())

    // Mixed SLAs (800 ms vs 3000 ms): unselected omits sla_ms; selecting InquireAccountProfile sends sla_ms: 3000.
    mocks.get.mockClear()
    const mixedCtx = context({
      filters,
      slaPoliciesByGroup: {
        '2611+ICD+T3': null,
        '2611+IAP-IDP': {
          default_required_met_pct: 95,
          transactions: {
            InquireAccountProfile: { name: 'InquireAccountProfile', threshold_ms: 3000, required_met_pct: 95, threshold_source: 'script' },
          },
        },
      },
      slaResults: [{ group: '2611+IAP-IDP', transaction: 'InquireAccountProfile', threshold_ms: 3000 }] as unknown as BlockContext['slaResults'],
    })
    expect(latencyItemsMeta(mixedCtx, [])).toEqual([
      { name: 'InquireCollectionData', displayName: 'InquireCollectionData', groups: ['2611+ICD+T3'], color: 'var(--chart-1)', slaMs: 800 },
      { name: 'InquireAccountProfile', displayName: 'InquireAccountProfile', groups: ['2611+IAP-IDP'], color: 'var(--chart-2)', slaMs: 3000 },
    ])
    await stage(mixedCtx, {})
    expect(mocks.get).toHaveBeenCalledWith('run-1', expect.not.objectContaining({ sla_ms: expect.anything() }), expect.anything())
    const mixedSnapshot = await snapshotLatencyDistribution(mixedCtx, {}, container, { capture: fakeCapture })
    expect(mixedSnapshot.facts?.find(f => f.label === 'Limit')).toBeUndefined()
    expect(mixedSnapshot.notes).toContain('SLAs vary by transaction in this scope, so no single SLA limit or over-SLA count is shown.')

    mocks.get.mockClear()
    await stage(mixedCtx, { tx: ['InquireAccountProfile'] })
    expect(mocks.get).toHaveBeenCalledWith('run-1', expect.objectContaining({ name: 'InquireAccountProfile', sla_ms: 3000 }), expect.anything())

    // Scoped empty transaction_response_time_sla_results must not leak whole-run manifest SLA results.
    mocks.get.mockClear()
    const scopedEmptyCtx = context({
      filters: {
        ...filters,
        selected: ['InquireCollectionData'],
      },
      slaResults: undefined,
      report: {
        interval_scope: { from: '2026-11-02T15:00:00Z', to: '2026-11-02T15:01:00Z' },
        transaction_response_time_sla_results: [],
        manifest: {
          transaction_response_time_sla_results: [
            { group: '2611+ICD+T3', transaction: 'InquireCollectionData', threshold_ms: 4200 },
          ],
        },
      } as unknown as RunArchiveReport,
    })
    await stage(scopedEmptyCtx, { tx: ['InquireCollectionData'] })
    expect(mocks.get).toHaveBeenCalledWith('run-1', expect.objectContaining({ name: 'InquireCollectionData', sla_ms: 800 }), expect.anything())

    // RunReportPage-shaped context: ctx.report/ctx.slaResults are narrowed to filters.selected,
    // while ctx.unfilteredReport keeps off-selection items (auto-requests & per-tx RT SLAs) intact.
    const unfilteredReport = {
      by_transaction: {
        Checkout: { transactions: 100, errors: 0, error_pct: 0, avg_response_ms: 120, min_response_ms: 50, max_response_ms: 300, origin: 'script' },
        InquireAccountProfile: { transactions: 50, errors: 0, error_pct: 0, avg_response_ms: 400, min_response_ms: 100, max_response_ms: 900, origin: 'script' },
        'GET /auto': { transactions: 40, errors: 0, error_pct: 0, avg_response_ms: 30, min_response_ms: 10, max_response_ms: 80, origin: 'automatic_request' },
      },
      sla_rows: {
        Checkout: { name: 'Checkout', volume: 100, p95_ms: 250, sla_ms: 2000, has_sla: true, response_time_sla_ms: 2000, error_pct: 0, result_kind: 'pass', result: 'Pass' },
        InquireAccountProfile: { name: 'InquireAccountProfile', volume: 50, p95_ms: 600, sla_ms: 3000, has_sla: true, response_time_sla_ms: 3000, error_pct: 0, result_kind: 'pass', result: 'Pass' },
        'GET /auto': { name: 'GET /auto', volume: 40, p95_ms: 60, sla_ms: 800, has_sla: true, error_pct: 0, result_kind: 'pass', result: 'Pass' },
      },
      transaction_response_time_sla_results: [
        { group: '2611+ICD+T3', transaction: 'Checkout', threshold_ms: 2000 },
        { group: '2611+IAP-IDP', transaction: 'InquireAccountProfile', threshold_ms: 3000 },
      ],
    } as unknown as RunArchiveReport
    const narrowedReport = {
      by_transaction: { Checkout: unfilteredReport.by_transaction!.Checkout },
      sla_rows: { Checkout: unfilteredReport.sla_rows!.Checkout },
      transaction_response_time_sla_results: [unfilteredReport.transaction_response_time_sla_results![0]],
    } as unknown as RunArchiveReport
    const pageShapedCtx = context({
      filters: {
        selected: ['Checkout'],
        all: ['Checkout', 'InquireAccountProfile', 'GET /auto'],
        groups: ['2611+ICD+T3'],
        allGroups: ['2611+ICD+T3', '2611+IAP-IDP'],
        groupsOf: names => (names[0] === 'InquireAccountProfile' ? ['2611+IAP-IDP'] : ['2611+ICD+T3']),
        displayName: name => name,
      },
      report: narrowedReport,
      unfilteredReport,
      slaPoliciesByGroup: {
        '2611+ICD+T3': { default_threshold_ms: 2000, default_required_met_pct: 95 },
        '2611+IAP-IDP': { default_threshold_ms: 2000, default_required_met_pct: 95 },
      },
      slaResults: narrowedReport.transaction_response_time_sla_results,
    })
    expect(latencyDistributionScope(pageShapedCtx, { tx: ['GET /auto'] }).slaMs).toBe(800)
    expect(latencyDistributionScope(pageShapedCtx, { tx: ['InquireAccountProfile'] }).slaMs).toBe(3000)

    // Default collapsed "Transactions" mode passes filters.isAutoRequest backed by scriptOnly catalogItems,
    // which returns false for GET /auto; buildBlockSlaInput must still honor isAutoRequestFromReport.
    const collapsedPageShapedCtx = context({
      filters: {
        ...pageShapedCtx.filters!,
        isAutoRequest: () => false,
      },
      report: narrowedReport,
      unfilteredReport,
      slaPoliciesByGroup: pageShapedCtx.slaPoliciesByGroup,
      slaResults: narrowedReport.transaction_response_time_sla_results,
    })
    expect(latencyDistributionScope(collapsedPageShapedCtx, { tx: ['GET /auto'] }).slaMs).toBe(800)
  })
})
