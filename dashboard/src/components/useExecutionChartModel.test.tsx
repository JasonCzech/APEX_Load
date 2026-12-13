// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { IntervalSummaryRecord, MetricsHistoryPoint } from '../types'
import { mapArchiveSummarySamples } from './testExecutionArchiveChartModel'
import { transactionChartSeriesKey } from './transactionChartSeries'
import { useExecutionChartModel } from './useExecutionChartModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function ChartHarness({
  test,
  history,
  localMetricsHistory,
  archiveSummaryHistory = [],
  archiveResourceHistory = [],
}: {
  test: unknown
  history: MetricsHistoryPoint[]
  localMetricsHistory: MetricsHistoryPoint[]
  archiveSummaryHistory?: MetricsHistoryPoint[]
  archiveResourceHistory?: MetricsHistoryPoint[]
}) {
  const model = useExecutionChartModel({
    test: test as never,
    history,
    localMetricsHistory,
    archiveSummaryHistory,
    archiveResourceHistory,
  })

  return (
    <div>
      <span data-testid="time-range">{model.timeRange}</span>
      <span data-testid="filtered-count">{model.filteredData.length}</span>
      <span data-testid="avg-tps">{model.summary?.avgTps ?? 0}</span>
      <span data-testid="avg-latency">{model.summary?.avgLatency ?? 0}</span>
      <span data-testid="latest-cpu">{model.filteredData[model.filteredData.length - 1]?.cpuProcess ?? 'none'}</span>
      <span data-testid="latest-net">{model.filteredData[model.filteredData.length - 1]?.netSent ?? 'none'}</span>
      <span data-testid="latest-transaction-tps">{model.filteredData[model.filteredData.length - 1]?.[transactionChartSeriesKey('Search', 'tps')] ?? 'none'}</span>
      <span data-testid="phase-points">{JSON.stringify(model.filteredData.map(point => [point.txDnsMs ?? null, point.txConnectMs ?? null, point.txTlsMs ?? null, point.txServerMs ?? null, point.txDownloadMs ?? null, point.txNoResponseMs ?? null]))}</span>
      <span data-testid="show-ref-area">{model.showRefArea ? 'yes' : 'no'}</span>
      <span data-testid="ref-left">{String(model.refAreaLeft)}</span>
      <span data-testid="ref-end">{String(model.refAreaEnd)}</span>
      <button data-testid="set-3m" onClick={() => model.onTimeRangeChange('3m')}>set-3m</button>
      <button data-testid="begin" onClick={() => model.onChartMouseDown({ label: '10:00:00', timestampMs: 0 })}>begin</button>
      <button data-testid="move" onClick={() => model.onChartMouseMove({ label: '10:00:01', timestampMs: 1 })}>move</button>
      <button data-testid="zoom" onClick={() => model.onZoom()}>zoom</button>
      <button data-testid="reset" onClick={() => model.onResetZoom()}>reset</button>
    </div>
  )
}

describe('useExecutionChartModel', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
  })

  it('builds chart summary from backend and local history', async () => {
    await act(async () => {
      root.render(
        <ChartHarness
          test={{
            status: 'RUNNING',
            history: [
              {
                timestamp: '2026-05-12T20:00:00Z',
                active_vusers: 10,
                tps: 5,
                avg_response_ms: 100,
                error_pct: 1,
                p50_ms: 90,
                p90_ms: 120,
                p95_ms: 140,
                p99_ms: 180,
              },
            ],
          }}
          history={[]}
          localMetricsHistory={[
            { time: '8:00:01 PM', vusers: 12, tps: 7, avgMs: 120, errorPct: 2, p50: 100, p90: 140, p99: 190 },
          ]}
        />,
      )
    })

    expect(readTestId('filtered-count')).toBe('2')
    expect(Number(readTestId('avg-tps'))).toBe(6)
  })

  it('keeps backend history visible after local websocket history grows', async () => {
    await act(async () => {
      root.render(
        <ChartHarness
          test={{
            status: 'RUNNING',
            history: [
              {
                timestamp: '2026-05-12T20:00:00Z',
                active_vusers: 10,
                tps: 5,
                avg_response_ms: 100,
                error_pct: 1,
                p50_ms: 90,
                p90_ms: 120,
                p95_ms: 140,
                p99_ms: 180,
              },
            ],
          }}
          history={[]}
          localMetricsHistory={Array.from({ length: 12 }, (_, index) => ({
            time: `8:00:${String(index + 1).padStart(2, '0')} PM`,
            timestampMs: Date.UTC(2026, 4, 12, 20, 0, index + 1),
            vusers: 12,
            tps: 7,
            avgMs: 120,
            errorPct: 2,
            p50: 100,
            p90: 140,
            p99: 190,
          }))}
        />,
      )
    })

    expect(readTestId('filtered-count')).toBe('13')
  })

  it('enriches completed backend history with archived resource samples', async () => {
    await act(async () => {
      root.render(
        <ChartHarness
          test={{
            status: 'COMPLETE',
            history: [
              {
                timestamp: '2026-05-12T20:00:00Z',
                active_vusers: 10,
                tps: 5,
                avg_response_ms: 100,
                error_pct: 1,
                p50_ms: 90,
                p90_ms: 120,
                p95_ms: 140,
                p99_ms: 180,
              },
            ],
          }}
          history={[]}
          localMetricsHistory={[]}
          archiveResourceHistory={[
            {
              time: '8:00:00 PM',
              timestampMs: Date.parse('2026-05-12T20:00:00Z'),
              vusers: 10,
              tps: 0,
              avgMs: 0,
              errorPct: 0,
              p50: 0,
              p90: 0,
              p99: 0,
              cpuProcess: 42,
              netSent: 128,
            },
          ]}
        />,
      )
    })

    expect(readTestId('filtered-count')).toBe('1')
    expect(readTestId('avg-tps')).toBe('5')
    expect(readTestId('latest-cpu')).toBe('42')
    expect(readTestId('latest-net')).toBe('128')
  })

  it('uses the full archived summary as the authoritative terminal series after live samples were collected', async () => {
    await act(async () => {
      root.render(
        <ChartHarness
          test={{ status: 'FAILED', history: [] }}
          history={[]}
          localMetricsHistory={[
            {
              time: '7:59:59 PM',
              timestampMs: Date.parse('2026-05-12T19:59:59Z'),
              vusers: 10,
              tps: 999,
              avgMs: 9999,
              errorPct: 99,
              p50: 9999,
              p90: 9999,
              p99: 9999,
              [transactionChartSeriesKey('Search', 'tps')]: 999,
            },
          ]}
          archiveSummaryHistory={[
            {
              time: '8:00:00 PM',
              timestampMs: Date.parse('2026-05-12T20:00:00Z'),
              vusers: 10,
              tps: 23,
              avgMs: 145,
              errorPct: 1.5,
              p50: 100,
              p90: 170,
              p95: 190,
              p99: 240,
              [transactionChartSeriesKey('Search', 'tps')]: 7,
            },
            {
              time: '8:00:01 PM',
              timestampMs: Date.parse('2026-05-12T20:00:01Z'),
              vusers: 10,
              tps: 27,
              avgMs: 155,
              errorPct: 0.5,
              p50: 110,
              p90: 180,
              p95: 200,
              p99: 250,
              [transactionChartSeriesKey('Search', 'tps')]: 9,
            },
          ]}
          archiveResourceHistory={[
            {
              time: '8:00:00 PM',
              timestampMs: Date.parse('2026-05-12T20:00:00Z'),
              vusers: 10,
              tps: 0,
              avgMs: 0,
              errorPct: 0,
              p50: 0,
              p90: 0,
              p99: 0,
              cpuProcess: 61,
            },
            {
              time: '8:00:01 PM',
              timestampMs: Date.parse('2026-05-12T20:00:01Z'),
              vusers: 10,
              tps: 0,
              avgMs: 0,
              errorPct: 0,
              p50: 0,
              p90: 0,
              p99: 0,
              cpuProcess: 62,
            },
          ]}
        />,
      )
    })

    expect(readTestId('filtered-count')).toBe('2')
    expect(readTestId('avg-tps')).toBe('25')
    expect(readTestId('avg-latency')).toBe('150')
    expect(readTestId('latest-cpu')).toBe('62')
    expect(readTestId('latest-transaction-tps')).toBe('9')
  })

  it('tracks drag selection and applies custom zoom', async () => {
    await act(async () => {
      root.render(
        <ChartHarness
          test={{ status: 'RUNNING', history: [] }}
          history={[
            { time: '10:00:00', timestampMs: 0, vusers: 2, tps: 1, avgMs: 100, errorPct: 0, p50: 90, p90: 120, p99: 150 },
            { time: '10:00:01', timestampMs: 1, vusers: 4, tps: 2, avgMs: 120, errorPct: 1, p50: 100, p90: 140, p99: 180 },
            { time: '10:00:02', timestampMs: 2, vusers: 6, tps: 3, avgMs: 140, errorPct: 2, p50: 110, p90: 150, p99: 190 },
          ]}
          localMetricsHistory={[]}
        />,
      )
    })

    await click('begin')
    await click('move')

    expect(readTestId('show-ref-area')).toBe('yes')
    expect(readTestId('ref-left')).toBe('10:00:00')
    expect(readTestId('ref-end')).toBe('10:00:01')

    await click('zoom')

    expect(readTestId('time-range')).toBe('custom')
    expect(readTestId('filtered-count')).toBe('2')
    expect(readTestId('show-ref-area')).toBe('no')

    await click('reset')

    expect(readTestId('time-range')).toBe('all')
    expect(readTestId('filtered-count')).toBe('3')
  })

  it('filters by elapsed time instead of raw point count for 10m view', async () => {
    const history = Array.from({ length: 240 }, (_, index) => ({
      time: `10:${String(Math.floor(index / 12)).padStart(2, '0')}:${String((index % 12) * 5).padStart(2, '0')}`,
      timestampMs: Date.UTC(2026, 4, 14, 10, 0, index * 5),
      vusers: 2,
      tps: index,
      avgMs: 100,
      errorPct: 0,
      p50: 90,
      p90: 120,
      p99: 150,
    }))

    await act(async () => {
      root.render(
        <ChartHarness
          test={{ status: 'RUNNING', history: [] }}
          history={history}
          localMetricsHistory={[]}
        />,
      )
    })

    expect(readTestId('filtered-count')).toBe('240')

    await act(async () => {
      container.querySelector('[data-testid="set-3m"]')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(readTestId('filtered-count')).toBe('37')
  })

  async function click(testId: string) {
    await act(async () => {
      container.querySelector(`[data-testid="${testId}"]`)?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
  }

  it('keeps the network phase series for a completed run charted from archive summaries', async () => {
    const summary = (timestamp: string, phases: Partial<IntervalSummaryRecord>): IntervalSummaryRecord => ({
      timestamp,
      test_id: 'test-1',
      test_name: 'Checkout',
      active_vusers: 4,
      tps: 10,
      avg_response_ms: 120,
      error_pct: 0,
      total_transactions: 10,
      total_errors: 0,
      p50_ms: 100,
      p90_ms: 110,
      p95_ms: 115,
      p99_ms: 119,
      ...phases,
    })
    const archived = mapArchiveSummarySamples([
      // An archive row written before phases were recorded stays a gap.
      summary('2026-05-12T20:00:00Z', {}),
      summary('2026-05-12T20:00:01Z', {
        avg_dns_ms: 1.5,
        avg_connect_ms: 4.5,
        avg_tls_ms: 9.25,
        avg_ttfb_ms: 80,
        avg_wait_ms: 30,
        phase_observed: { dns: 2, connect: 4, tls: 4, no_ttfb: 1, no_ttfb_setup_ms: 2.5, no_ttfb_remainder_ms: 60 },
        avg_server_ms: 62,
        avg_no_response_ms: 6,
      }),
      // An older generator: averages without the observed split.
      summary('2026-05-12T20:00:02Z', { avg_connect_ms: 4, avg_tls_ms: 6, avg_ttfb_ms: 70, avg_wait_ms: 50 }),
    ])

    await act(async () => {
      root.render(
        <ChartHarness
          test={{ status: 'COMPLETE', archive: { interval_summary_count: 3 }, history: [] }}
          history={[]}
          localMetricsHistory={[]}
          archiveSummaryHistory={archived}
        />,
      )
    })

    expect(JSON.parse(readTestId('phase-points') ?? '[]')).toEqual([
      [null, null, null, null, null, null],
      [1.5, 4.5, 9.3, 62, 30, 6],
      // Server falls back to TTFB minus setup (70 - 4 - 6).
      [null, 4, 6, 60, 50, null],
    ])
  })

  it('retains SLA eligible and missed counts across live to archive transition', async () => {
    const livePoint: MetricsHistoryPoint = {
      time: '8:00:00 PM',
      timestampMs: Date.UTC(2026, 4, 12, 20, 0, 0),
      vusers: 5,
      tps: 10,
      avgMs: 120,
      errorPct: 0,
      p50: 100,
      p90: 140,
      p99: 180,
      slaEligible: 10,
      slaMissed: 1,
    }
    const archived = mapArchiveSummarySamples([
      {
        timestamp: '2026-05-12T20:00:00Z',
        test_id: 'test-1',
        test_name: 'Checkout',
        active_vusers: 5,
        tps: 10,
        avg_response_ms: 120,
        error_pct: 0,
        total_transactions: 10,
        total_errors: 0,
        p50_ms: 100,
        p90_ms: 140,
        p95_ms: 160,
        p99_ms: 180,
        sla_eligible: 10,
        sla_missed: 1,
        transactions: {
          Checkout: { name: 'Checkout', tps: 10, count: 10, errors: 0, avg_ms: 120, sla_eligible: 10, sla_missed: 1 },
        },
      },
    ])

    await act(async () => {
      root.render(
        <ChartHarness
          test={{ status: 'RUNNING', history: [] }}
          history={[]}
          localMetricsHistory={[livePoint]}
        />,
      )
    })
    expect(archived[0].slaEligible).toBe(10)
    expect(archived[0].slaMissed).toBe(1)

    await act(async () => {
      root.render(
        <ChartHarness
          test={{ status: 'COMPLETE', archive: { interval_summary_count: 1 }, history: [] }}
          history={[]}
          localMetricsHistory={[]}
          archiveSummaryHistory={archived}
        />,
      )
    })
    expect(readTestId('filtered-count')).toBe('1')
  })

  function readTestId(testId: string) {
    return container.querySelector(`[data-testid="${testId}"]`)?.textContent
  }
})
