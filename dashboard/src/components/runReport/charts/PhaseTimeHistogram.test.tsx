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

async function pointer(target: Element, type: string, clientX: number, clientY = 80) {
  await act(async () => {
    target.dispatchEvent(new MouseEvent(type, { bubbles: true, clientX, clientY, button: 0, detail: 1 }))
  })
}

async function key(target: Element, keyName: string) {
  await act(async () => {
    target.dispatchEvent(new KeyboardEvent('keydown', { key: keyName, bubbles: true, cancelable: true }))
  })
}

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
    await pointer(container.querySelector('[data-testid="phase-histogram-hit"]')!, 'pointermove', 40)
    expect(container.querySelector('[data-testid="phase-histogram-tooltip"]')?.textContent).toContain('Total P95')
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
      // Zoomed-into-Day-2 first tick and hovered popup both include the Day 2 date prefix.
      const tickTexts = Array.from(container.querySelectorAll('.rr-chart-tick')).map(el => el.textContent)
      expect(tickTexts).toContain(expectedDay2From)
      await pointer(container.querySelector('[data-testid="phase-histogram-hit"]')!, 'pointermove', 200)
      expect(container.querySelector('[data-testid="phase-histogram-tooltip"]')?.textContent).toContain(expectedDay2From)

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

  it('shows a color-coded popup on pointer hover and keyboard focus, hides across gaps/leave, and supports arrow navigation', async () => {
    const history = [
      point(1, { txNoResponseMs: 12 }),
      point(2, { txServerMs: 80, avgMs: 130 }),
      // Genuine pause gap from 2s -> 19s
      point(20, { txServerMs: 40, avgMs: 90 }),
    ]
    const container = await mount(<PhaseTimeHistogram history={history} originMs={T0} timeAxis="elapsed" />)
    expect(container.querySelector('.rr-phase-bar title')).toBeNull()
    expect(container.querySelector('[data-testid="phase-histogram-tooltip"]')).toBeNull()

    const hit = container.querySelector('[data-testid="phase-histogram-hit"]')!
    // Default plotWidth = 640 - 56 - 16 = 568; bar 0 covers [0..1s] of 20s => ~[0..28px].
    await pointer(hit, 'pointermove', 14)
    const tooltip = container.querySelector('[data-testid="phase-histogram-tooltip"]')
    expect(tooltip).not.toBeNull()
    expect(tooltip?.textContent).toContain('0:00 – 0:01')
    expect(tooltip?.textContent).toContain('Total average')
    expect(tooltip?.textContent).toContain('No TTFB (unsplit)')

    const expectedColors: Record<string, string> = {
      dns: 'var(--chart-6)',
      connect: 'var(--chart-3)',
      tls: 'var(--chart-1)',
      server: 'var(--chart-5)',
      download: 'var(--chart-2)',
      noResponse: 'var(--text-muted)',
    }
    for (const [componentKey, token] of Object.entries(expectedColors)) {
      const row = tooltip?.querySelector<HTMLElement>(`.rr-phase-tooltip-row[data-component="${componentKey}"]`)
      expect(row, `tooltip row for ${componentKey}`).not.toBeNull()
      expect(row?.style.getPropertyValue('--phase-color')).toBe(token)
      const swatch = row?.querySelector<HTMLElement>('.rr-phase-tooltip-swatch')
      expect(swatch?.style.background).toBe(token)
    }
    const totalRow = tooltip?.querySelector('[data-component="total"]')
    expect(totalRow?.querySelector('.rr-phase-total-swatch')).not.toBeNull()

    // Moving pointer into the empty gap between 2s and 19s hides the popup.
    await pointer(hit, 'pointermove', 284)
    expect(container.querySelector('[data-testid="phase-histogram-tooltip"]')).toBeNull()

    // Moving onto the last bar (near right edge) shows its popup and clears on pointerleave.
    await pointer(hit, 'pointermove', 560)
    const rightTooltip = container.querySelector<HTMLElement>('[data-testid="phase-histogram-tooltip"]')
    expect(rightTooltip?.textContent).toContain('0:19 – 0:20')
    expect(rightTooltip?.style.right).not.toBe('')
    await pointer(hit, 'mouseout', 0)
    expect(container.querySelector('[data-testid="phase-histogram-tooltip"]')).toBeNull()

    // Keyboard focus starts at bar 0, arrows step between bars, Escape dismisses, and Enter opens table view.
    await act(async () => { (hit as HTMLButtonElement).focus() })
    expect(container.querySelector('[data-testid="phase-histogram-tooltip"]')?.textContent).toContain('0:00 – 0:01')
    await key(hit, 'ArrowRight')
    expect(container.querySelector('[data-testid="phase-histogram-tooltip"]')?.textContent).toContain('0:01 – 0:02')
    await key(hit, 'ArrowLeft')
    expect(container.querySelector('[data-testid="phase-histogram-tooltip"]')?.textContent).toContain('0:00 – 0:01')
    await key(hit, 'Escape')
    expect(container.querySelector('[data-testid="phase-histogram-tooltip"]')).toBeNull()
    await act(async () => {
      hit.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 0 }))
    })
    expect(container.querySelector('table')).not.toBeNull()
    // Switching back from table view must not re-open a stale hover/focus tooltip.
    await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'View as table')!.click())
    expect(container.querySelector('[data-testid="phase-histogram-tooltip"]')).toBeNull()
  })

  it('keeps contiguous sub-pixel bars non-overlapping and clamps tooltip placement on wide idle-bridged bars', async () => {
    const activeIdle = (second: number): MetricsHistoryPoint => ({
      time: String(second),
      timestampMs: T0 + second * 1000,
      vusers: 8,
      tps: 0,
      intervalAttempts: 0,
      errorPct: null,
      avgMs: null,
      p50: null,
      p90: null,
      p95: null,
      p99: null,
      sampleWindowSeconds: 1,
    })
    // 1) Sparse long horizon: two contiguous 1s bars followed by a 300s pause must stay non-overlapping.
    const sparseHistory = [point(1), point(2), point(300)]
    const container = await mount(<PhaseTimeHistogram history={sparseHistory} originMs={T0} timeAxis="elapsed" />)
    const bars = Array.from(container.querySelectorAll('.rr-phase-bar'))
    expect(bars.length).toBe(3)
    const box0 = bars[0].querySelector('rect')!
    const box1 = bars[1].querySelector('rect')!
    const right0 = Number(box0.getAttribute('x')) + Number(box0.getAttribute('width'))
    expect(Number(box1.getAttribute('x'))).toBeCloseTo(right0, 1)
    expect(Number(box1.getAttribute('x'))).toBeGreaterThanOrEqual(right0 - 0.05)

    // 2) Pre-gap, trailing, and < 0.05px bars on a 4-hour sparse horizon must stay > 0 width,
    // never overlap post-gap neighbors, and never overflow MARGIN.left + plotWidth (624).
    await unmountAll()
    const gap = { time: 'gap', timestampMs: T0 + 2500, vusers: 0, tps: null, errorPct: null, avgMs: null, p50: null, p90: null, p95: null, p99: null, isGapBoundary: 1 } as MetricsHistoryPoint
    const ultraSparse = [point(1), point(2), gap, point(4), point(14_400)]
    const sparse4h = await mount(<PhaseTimeHistogram history={ultraSparse} originMs={T0} timeAxis="elapsed" />)
    const sparseBars = Array.from(sparse4h.querySelectorAll('.rr-phase-bar rect[data-component="dns"]')).map(rect => ({
      x: Number(rect.getAttribute('x')),
      width: Number(rect.getAttribute('width')),
      right: Number(rect.getAttribute('x')) + Number(rect.getAttribute('width')),
    }))
    expect(sparseBars).toHaveLength(4)
    expect(sparseBars.every(b => b.width > 0)).toBe(true)
    for (let i = 1; i < sparseBars.length; i += 1) {
      expect(sparseBars[i].x).toBeGreaterThanOrEqual(sparseBars[i - 1].right - 0.002)
    }
    expect(sparseBars[sparseBars.length - 1].right).toBeLessThanOrEqual(624)

    // Keyboard focus on the <0.05px bar renders a >= 1px visible highlight inside the plot.
    const sparseHit = sparse4h.querySelector<HTMLButtonElement>('[data-testid="phase-histogram-hit"]')!
    await act(async () => { sparseHit.focus() })
    const hlRect = sparse4h.querySelector('.rr-phase-bar-highlight')
    expect(Number(hlRect?.getAttribute('width'))).toBeGreaterThanOrEqual(1)

    // Pointer hover dead-center on the 1px clamped pre-gap bar and trailing bar hits the rendered bars directly.
    const preGapRelX = sparseBars[2].x + sparseBars[2].width / 2 - 56
    await pointer(sparseHit, 'pointermove', preGapRelX)
    expect(sparse4h.querySelector('[data-testid="phase-histogram-tooltip"]')?.textContent).toContain('0:03 – 0:04')
    const trailingRelX = sparseBars[3].x + sparseBars[3].width / 2 - 56
    await pointer(sparseHit, 'pointermove', trailingRelX)
    expect(sparse4h.querySelector('[data-testid="phase-histogram-tooltip"]')?.textContent).toContain('3:59:59 – 4:00:00')

    // 3) Sub-0.0005px contiguous bars over a 24h pause must keep positive barWidth (>= 0.001) and stay 1:1 with bars.
    await unmountAll()
    const subMsPoint = (msOffset: number): MetricsHistoryPoint => ({
      ...point(0),
      time: String(msOffset),
      timestampMs: T0 + msOffset,
      sampleWindowSeconds: 0.1,
    })
    const daySoak = [subMsPoint(100), subMsPoint(200), subMsPoint(86_400_100)]
    const dayContainer = await mount(<PhaseTimeHistogram history={daySoak} originMs={T0} timeAxis="elapsed" />)
    const dayBars = Array.from(dayContainer.querySelectorAll('.rr-phase-bar rect[data-component="dns"]'))
    expect(dayBars).toHaveLength(3)
    for (const rect of dayBars) {
      expect(Number(rect.getAttribute('width'))).toBeGreaterThanOrEqual(0.001)
    }

    // Trailing contiguous sub-0.0005px bars at plotRight must also stay >= 0.001px and pointer-hoverable.
    await unmountAll()
    const trailingDaySoak = [subMsPoint(100), subMsPoint(86_400_000), subMsPoint(86_400_100)]
    const trailingContainer = await mount(<PhaseTimeHistogram history={trailingDaySoak} originMs={T0} timeAxis="elapsed" />)
    const trailingBars = Array.from(trailingContainer.querySelectorAll('.rr-phase-bar rect[data-component="dns"]'))
    expect(trailingBars).toHaveLength(3)
    for (const rect of trailingBars) {
      expect(Number(rect.getAttribute('width'))).toBeGreaterThanOrEqual(0.001)
    }
    const lastRect = trailingBars[2]
    const trailingHit = trailingContainer.querySelector<HTMLButtonElement>('[data-testid="phase-histogram-hit"]')!
    const lastRelX = Number(lastRect.getAttribute('x')) + Number(lastRect.getAttribute('width')) / 2 - 56
    await pointer(trailingHit, 'pointermove', lastRelX)
    expect(trailingContainer.querySelector('[data-testid="phase-histogram-tooltip"]')).not.toBeNull()

    // 4) Updating window/stat props while focused clears any stale activeIndex without waiting for blur.
    await unmountAll()
    const longHistory = Array.from({ length: 25 }, (_, i) => point(i + 1))
    const propHost = document.createElement('div')
    document.body.appendChild(propHost)
    const { createRoot } = await import('react-dom/client')
    const propRoot = createRoot(propHost)
    try {
      await act(async () => {
        propRoot.render(<PhaseTimeHistogram history={longHistory} originMs={T0} timeAxis="elapsed" />)
      })
      const focusHit = propHost.querySelector<HTMLButtonElement>('[data-testid="phase-histogram-hit"]')!
      await act(async () => { focusHit.focus() })
      await key(focusHit, 'End')
      expect(propHost.querySelector('[data-testid="phase-histogram-tooltip"]')?.textContent).toContain('0:24 – 0:25')
      await act(async () => {
        propRoot.render(<PhaseTimeHistogram history={longHistory} originMs={T0} fromMs={0} toMs={5000} timeAxis="elapsed" />)
      })
      expect(propHost.querySelector('[data-testid="phase-histogram-tooltip"]')).toBeNull()
    } finally {
      await act(async () => { propRoot.unmount() })
      propHost.remove()
    }

    const propHost2 = document.createElement('div')
    document.body.appendChild(propHost2)
    const root2 = createRoot(propHost2)
    try {
      await act(async () => {
        root2.render(<PhaseTimeHistogram history={longHistory} originMs={T0} timeAxis="elapsed" />)
      })
      const focusHit2 = propHost2.querySelector<HTMLButtonElement>('[data-testid="phase-histogram-hit"]')!
      await act(async () => { focusHit2.focus() })
      await key(focusHit2, 'End')
      expect(propHost2.querySelector('[data-testid="phase-histogram-tooltip"]')).not.toBeNull()
      await act(async () => {
        root2.render(<PhaseTimeHistogram history={longHistory} originMs={T0 + 1000} timeAxis="elapsed" />)
      })
      expect(propHost2.querySelector('[data-testid="phase-histogram-tooltip"]')).toBeNull()
    } finally {
      await act(async () => { root2.unmount() })
      propHost2.remove()
    }

    // Trailing contiguous 20-bar 100ms cluster after a non-contiguous bar + 700ms gap at the end of a 24h soak
    // must keep every bar >= 0.001px wide, inside plotRight (624), non-overlapping, and seamlessly stitched.
    await unmountAll()
    const clusterSoak: MetricsHistoryPoint[] = [
      subMsPoint(100),
      subMsPoint(86_397_100),
      ...Array.from({ length: 20 }, (_, idx) => subMsPoint(86_398_000 + idx * 100)),
    ]
    const clusterContainer = await mount(<PhaseTimeHistogram history={clusterSoak} originMs={T0} timeAxis="elapsed" />)
    const clusterBars = Array.from(clusterContainer.querySelectorAll('.rr-phase-bar rect[data-component="dns"]'))
    expect(clusterBars).toHaveLength(22)
    let prevRight = 56
    for (let idx = 0; idx < clusterBars.length; idx += 1) {
      const x0 = Number(clusterBars[idx].getAttribute('x'))
      const width = Number(clusterBars[idx].getAttribute('width'))
      const x1 = x0 + width
      expect(width).toBeGreaterThanOrEqual(0.001)
      expect(x0).toBeGreaterThanOrEqual(prevRight - 0.0005)
      expect(x1).toBeLessThanOrEqual(624.0005)
      if (idx >= 3) {
        expect(Math.abs(x0 - prevRight)).toBeLessThanOrEqual(0.001)
      }
      prevRight = x1
    }

    // 5) Wide idle-bridged bar occupying [0..24s] of a 25s axis (~x0=56..x1=601 at width 640) leaves < 204px
    // on either side; fallback must clamp via inset positioning and minWidth: 0 so nothing clips outside.
    await unmountAll()
    const wideBarHistory = [point(1), ...Array.from({ length: 23 }, (_, i) => activeIdle(2 + i)), point(25)]
    const wideContainer = await mount(<PhaseTimeHistogram history={wideBarHistory} originMs={T0} timeAxis="elapsed" />)
    const hit = wideContainer.querySelector('[data-testid="phase-histogram-hit"]')!
    await pointer(hit, 'pointermove', 250)
    const wideTip = wideContainer.querySelector<HTMLElement>('[data-testid="phase-histogram-tooltip"]')!
    expect(wideTip).not.toBeNull()
    expect(wideTip.style.minWidth).toBe('0px')
    expect(wideTip.style.left || wideTip.style.right).toBe('6px')
  })
})
