// @vitest-environment jsdom

import { act } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import type { MetricsHistoryPoint } from '../../../types'
import { reportTime } from '../metricVocabulary'
import { mount, unmountAll } from './__fixtures__/mount'
import PhaseTimeHistogram from './PhaseTimeHistogram'

const T0 = Date.parse('2026-05-12T20:00:00Z')
const point = (second: number, values: Record<string, number> = {}): MetricsHistoryPoint =>
  ({ time: String(second), timestampMs: T0 + second * 1000, vusers: 10, tps: 10, sampleWindowSeconds: 1, avgMs: 100, p95: 250, txDnsMs: 5, txConnectMs: 10, txTlsMs: 15, txServerMs: 50, txDownloadMs: 20, ...values }) as MetricsHistoryPoint

afterEach(unmountAll)

const statButton = (container: HTMLElement, label: string) =>
  Array.from(container.querySelectorAll<HTMLButtonElement>('.ux-segmented-item')).find(button => button.textContent === label)!

describe('PhaseTimeHistogram', () => {
  it('draws one contiguous stacked bar per interval, coloured by component, with the total line', async () => {
    const container = await mount(<PhaseTimeHistogram history={[point(1), point(2), point(3)]} originMs={T0} timeAxis="elapsed" />)
    expect(container.querySelectorAll('.rr-phase-bar')).toHaveLength(3)
    const first = container.querySelector('.rr-phase-bar')!
    expect(Array.from(first.querySelectorAll('rect')).map(rect => rect.getAttribute('data-component'))).toEqual(['dns', 'connect', 'tls', 'server', 'download'])
    expect(container.querySelector('[data-testid="phase-histogram-total"]')?.getAttribute('d')).toMatch(/^M/)
    expect(container.querySelector('.rr-chart-legend')?.textContent).toContain('Server (TTFB − setup)')
    expect(container.textContent).toContain('Stack height is the interval average')
  })

  it('disables the percentiles, with the reason, when the run did not record them', async () => {
    const container = await mount(<PhaseTimeHistogram history={[point(1), point(2)]} originMs={T0} timeAxis="elapsed" />)
    for (const label of ['P50', 'P90', 'P95', 'P99']) {
      expect(statButton(container, label).disabled).toBe(true)
      expect(statButton(container, label).title).toContain('not recorded')
    }
    expect(statButton(container, 'Avg').disabled).toBe(false)
  })

  it('switches to a percentile: component heights change and the total line stays the interval total', async () => {
    const history = [point(1, { txDnsP95Ms: 9, txServerP95Ms: 120 }), point(2, { txDnsP95Ms: 9, txServerP95Ms: 120 })]
    const container = await mount(<PhaseTimeHistogram history={history} originMs={T0} timeAxis="elapsed" />)
    await act(async () => statButton(container, 'P95').click())
    const first = container.querySelector('.rr-phase-bar')!
    expect(Array.from(first.querySelectorAll('rect')).map(rect => rect.getAttribute('data-component'))).toEqual(['dns', 'server'])
    expect(container.textContent).toContain('percentiles do not add up')
    expect(container.querySelector('.rr-chart-legend')?.textContent).toContain('Total P95')
    expect(first.querySelector('title')?.textContent).toContain('Total P95')
  })

  it('shows the data as a table and says when nothing was recorded', async () => {
    const container = await mount(<PhaseTimeHistogram history={[point(1)]} originMs={T0} timeAxis="elapsed" />)
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'View as table')!.click())
    expect(container.querySelector('table')?.textContent).toContain('Download (ms)')
    expect(container.querySelector('svg[data-testid="phase-histogram-svg"]')).toBeNull()
    await unmountAll()
    const empty = await mount(<PhaseTimeHistogram history={[{ time: '1', timestampMs: T0, vusers: 1, tps: 1 } as MetricsHistoryPoint]} originMs={T0} timeAxis="elapsed" />)
    expect(empty.querySelector('[data-testid="phase-histogram-empty"]')?.textContent).toContain('no per-component timings')
  })

  it('falls back to Avg when switching to a run without recorded component percentiles', async () => {
    const withPercentiles = [point(1, { txDnsP95Ms: 9, txServerP95Ms: 120 }), point(2, { txDnsP95Ms: 9, txServerP95Ms: 120 })]
    const legacy = [point(1), point(2)]
    const { createRoot } = await import('react-dom/client')
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<PhaseTimeHistogram history={withPercentiles} originMs={T0} timeAxis="elapsed" />))
      await act(async () => statButton(host, 'P95').click())
      expect(host.querySelector('.rr-chart-legend')?.textContent).toContain('Total P95')

      await act(async () => root.render(<PhaseTimeHistogram history={legacy} originMs={T0} timeAxis="elapsed" />))
      expect(statButton(host, 'Avg').getAttribute('aria-pressed')).toBe('true')
      expect(statButton(host, 'P95').disabled).toBe(true)
      expect(host.querySelector('.rr-chart-legend')?.textContent).toContain('Total average')
      expect(host.querySelectorAll('.rr-phase-bar')).toHaveLength(2)
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('draws a total dot for a single-interval run', async () => {
    const container = await mount(<PhaseTimeHistogram history={[point(1)]} originMs={T0} timeAxis="elapsed" />)
    expect(container.querySelectorAll('.rr-phase-total-dot')).toHaveLength(1)
  })

  it('breaks the total line across gaps and draws a dot for an isolated bar flanked by gaps', async () => {
    const history = [point(1), point(2), point(20), point(40), point(41)]
    const container = await mount(<PhaseTimeHistogram history={history} originMs={T0} timeAxis="elapsed" />)
    const pathD = container.querySelector('[data-testid="phase-histogram-total"]')?.getAttribute('d') ?? ''
    // Three separate contiguous spans produce three M commands instead of bridging gaps.
    expect(pathD.match(/M/g)).toHaveLength(3)
    expect(container.querySelectorAll('.rr-phase-total-dot')).toHaveLength(1)
  })

  it('keeps the card title across loading, error, and empty states and handles VUser-filtered empties distinctly', async () => {
    const loading = await mount(<PhaseTimeHistogram history={[]} originMs={T0} timeAxis="elapsed" loading />)
    expect(loading.querySelector('figcaption')?.textContent).toBe('Response time by component over time')
    expect(loading.querySelector('[role="status"]')?.textContent).toContain('Loading')

    await unmountAll()
    const failed = await mount(<PhaseTimeHistogram history={[]} originMs={T0} timeAxis="elapsed" error="Boom" />)
    expect(failed.querySelector('figcaption')?.textContent).toBe('Response time by component over time')
    expect(failed.querySelector('[role="alert"]')?.textContent).toBe('Boom')

    await unmountAll()
    const empty = await mount(<PhaseTimeHistogram history={[{ time: '1', timestampMs: T0, vusers: 1, tps: 1 } as MetricsHistoryPoint]} originMs={T0} timeAxis="elapsed" />)
    expect(empty.querySelector('figcaption')?.textContent).toBe('Response time by component over time')

    await unmountAll()
    const filteredEmpty = await mount(
      <PhaseTimeHistogram
        history={[]}
        unfilteredHistory={[point(1, { txDnsP95Ms: 9, txServerP95Ms: 120 })]}
        originMs={T0}
        timeAxis="elapsed"
      />,
    )
    expect(filteredEmpty.querySelector('figcaption')?.textContent).toBe('Response time by component over time')
    expect(statButton(filteredEmpty, 'P95').disabled).toBe(false)
    expect(filteredEmpty.querySelector('[data-testid="phase-histogram-no-bars"]')?.textContent).toContain('VUsers filter')
    expect(filteredEmpty.querySelector('[data-testid="phase-histogram-empty"]')).toBeNull()
    expect(filteredEmpty.querySelector('button[aria-label*="Export"]')).toBeNull()
    expect(filteredEmpty.textContent).not.toContain('View as table')
  })

  it('uses reportTime across midnight clock ticks and includes ISO-8601 UTC columns in CSV export', async () => {
    // 23:59:50 local day -> 00:00:10 next local day crosses midnight regardless of runner TZ.
    const dayStart = new Date(2026, 4, 12, 23, 59, 50, 0).getTime()
    const history = [
      { ...point(0), timestampMs: dayStart + 1000, sampleWindowSeconds: 1 },
      { ...point(25), timestampMs: dayStart + 25000, sampleWindowSeconds: 1 },
    ]
    const span = 25000
    const tickAfterMidnight = dayStart + 0.5 * span
    const tickBeforeMidnight = dayStart + 0.25 * span
    const expectedTickWithDate = reportTime(tickAfterMidnight, 'axis', { origin: dayStart, clock: true, previous: tickBeforeMidnight })

    const origCreateObjectURL = URL.createObjectURL
    const origRevokeObjectURL = URL.revokeObjectURL
    const capturedCsv: string[] = []
    URL.createObjectURL = vi.fn(() => 'blob:mock')
    URL.revokeObjectURL = vi.fn()
    const origBlob = globalThis.Blob
    const SpyBlob = class extends origBlob {
      constructor(parts: BlobPart[], options?: BlobPropertyBag) {
        super(parts, options)
        if (options?.type?.startsWith('text/csv')) capturedCsv.push(parts.map(p => String(p)).join(''))
      }
    }
    vi.stubGlobal('Blob', SpyBlob)
    try {
      const container = await mount(<PhaseTimeHistogram history={history} originMs={dayStart} timeAxis="clock" />)
      const tickTexts = Array.from(container.querySelectorAll('.rr-chart-tick')).map(el => el.textContent)
      expect(tickTexts).toContain(expectedTickWithDate)

      await act(async () => {
        container.querySelector<HTMLButtonElement>('button[aria-label="Export Response time by component over time data as CSV"]')!.click()
      })
      expect(capturedCsv[0]).toContain('"From (UTC)","To (UTC)"')
      expect(capturedCsv[0]).toContain(new Date(dayStart).toISOString())
      expect(capturedCsv[0]).toContain(new Date(dayStart + 25000).toISOString())
    } finally {
      vi.unstubAllGlobals()
      URL.createObjectURL = origCreateObjectURL
      URL.revokeObjectURL = origRevokeObjectURL
    }
  })

  it('prefixes Day 2+ dates on zoomed ticks, tooltips, and table/CSV rows, and renders "—" for missing cells in HTML table', async () => {
    const day1Start = new Date(2026, 4, 12, 23, 55, 0, 0).getTime()
    // Bar wholly on Day 2 (00:05:00 -> 00:06:00 next day) with pooled keep-alive (no DNS) so HTML table has '—'.
    const day2Start = day1Start + 10 * 60_000
    const pooledDay2 = {
      time: 'day2',
      timestampMs: day2Start + 60_000,
      vusers: 10,
      tps: 10,
      sampleWindowSeconds: 60,
      avgMs: 50,
      txServerMs: 50,
    } as MetricsHistoryPoint
    const expectedDay2From = reportTime(day2Start, 'axis', { origin: day1Start, clock: true, previous: day1Start })

    const origCreateObjectURL = URL.createObjectURL
    const origRevokeObjectURL = URL.revokeObjectURL
    const capturedCsv: string[] = []
    URL.createObjectURL = vi.fn(() => 'blob:mock')
    URL.revokeObjectURL = vi.fn()
    const origBlob = globalThis.Blob
    const SpyBlob = class extends origBlob {
      constructor(parts: BlobPart[], options?: BlobPropertyBag) {
        super(parts, options)
        if (options?.type?.startsWith('text/csv')) capturedCsv.push(parts.map(p => String(p)).join(''))
      }
    }
    vi.stubGlobal('Blob', SpyBlob)
    try {
      const container = await mount(
        <PhaseTimeHistogram
          history={[point(0), pooledDay2]}
          originMs={day1Start}
          fromMs={9 * 60_000}
          toMs={12 * 60_000}
          timeAxis="clock"
        />,
      )
      // Zoomed-into-Day-2 first tick and bar tooltip both include the Day 2 date prefix.
      const tickTexts = Array.from(container.querySelectorAll('.rr-chart-tick')).map(el => el.textContent)
      expect(tickTexts).toContain(expectedDay2From)
      expect(container.querySelector('.rr-phase-bar title')?.textContent).toContain(expectedDay2From)

      await act(async () => {
        container.querySelector<HTMLButtonElement>('button[aria-label="Export Response time by component over time data as CSV"]')!.click()
      })
      expect(capturedCsv[0]).toContain(expectedDay2From)
      // Missing DNS/Connect/TLS/Download stay empty (no "—" placeholder) in CSV, while HTML table renders '—'.
      expect(capturedCsv[0]).toContain('"1",,,,"50",,"50"')

      await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'View as table')!.click())
      const rowTh = container.querySelector('tbody tr th')
      const rowTds = Array.from(container.querySelectorAll('tbody tr td')).map(td => td.textContent)
      expect(rowTh?.textContent).toBe(expectedDay2From)
      // rowTds[0] is 'To' (also Day 2 prefixed), rowTds[1] is 'Intervals', rowTds[2] is omitted DNS ('—').
      expect(rowTds[0]).toContain(reportTime(day2Start + 60_000, 'axis', { origin: day1Start, clock: true, previous: day1Start }))
      expect(rowTds[2]).toBe('—')
    } finally {
      vi.unstubAllGlobals()
      URL.createObjectURL = origCreateObjectURL
      URL.revokeObjectURL = origRevokeObjectURL
    }
  })
})
