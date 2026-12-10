// @vitest-environment jsdom
import { act } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ExemplarPage, LinkedExemplar } from '../../../types/rca'
import { RUN_START_MS, SLA_MS } from './__fixtures__/csi2611'
import { buttonByText, click, mount, unmountAll } from './__fixtures__/mount'
import ExemplarScatter from './ExemplarScatter'
import { EXEMPLAR_PAGE_LIMIT, nearestPoint, reasonShape, scatterPoints, transactionColours } from './exemplarScatterModel'

const mocks = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('../../../hooks/useApi', () => ({ useApi: () => ({ getTestArchiveExemplars: mocks.get }) }))

const MARGIN = { left: 56, top: 12 }

function exemplar(index: number, overrides: Partial<LinkedExemplar> = {}): LinkedExemplar {
  const timestamp = new Date(RUN_START_MS + index * 1000).toISOString()
  return {
    population: 'transaction', name: index % 2 ? 'CSI_Update' : 'CSI_Inquiry', interval_start: timestamp, interval_end: timestamp,
    reason: 'slowest_success', trace_id: `trace-${index}`, duration_ms: 500 + index, success: true, timestamp, links: [], ...overrides,
  }
}

function page(exemplars: LinkedExemplar[], total = exemplars.length, extra: Partial<ExemplarPage> = {}): ExemplarPage {
  return { exemplars, total, sort: 'duration_desc', ...extra }
}

async function settle() {
  await act(async () => { await Promise.resolve(); await Promise.resolve() })
}

/** The centre of a circle marker: its path starts at (cx - 4, cy). */
function centre(container: HTMLElement, traceId: string): [number, number] {
  const d = container.querySelector(`[data-trace="${traceId}"]`)!.getAttribute('d')!
  const [, mx, my] = /^M(-?[\d.]+) (-?[\d.]+)/.exec(d)!
  return [Number(mx) + 4, Number(my)]
}

async function pointer(target: Element, type: string, clientX: number, clientY = 50) {
  await act(async () => { target.dispatchEvent(new MouseEvent(type, { bubbles: true, clientX, clientY, button: 0, detail: 1 })) })
}

beforeEach(() => { mocks.get.mockReset() })
afterEach(unmountAll)

describe('exemplarScatterModel', () => {
  it('orders points slowest first and drops unreadable ones', () => {
    const points = scatterPoints([exemplar(1), exemplar(5), exemplar(3, { timestamp: 'never' })])
    expect(points.map(point => point.traceId)).toEqual(['trace-5', 'trace-1'])
  })

  it('colours transactions apart only up to six', () => {
    const six = scatterPoints(Array.from({ length: 6 }, (_, index) => exemplar(index, { name: `T${index}` })))
    expect(transactionColours(six)?.size).toBe(6)
    const seven = scatterPoints(Array.from({ length: 7 }, (_, index) => exemplar(index, { name: `T${index}` })))
    expect(transactionColours(seven)).toBeNull()
  })

  it('shapes markers by reason and finds the nearest within reach', () => {
    expect([reasonShape('error'), reasonShape('slowest_success'), reasonShape('near_median')]).toEqual(['cross', 'circle', 'square'])
    const points = [{ at: [10, 10] as const }, { at: [40, 40] as const }]
    expect(nearestPoint(points, 12, 11, point => point.at)).toBe(points[0])
    expect(nearestPoint(points, 25, 25, point => point.at)).toBeUndefined()
  })
})

describe('ExemplarScatter', () => {
  it('asks for the slowest samples in scope and inspects a clicked point by its trace id', async () => {
    mocks.get.mockResolvedValue(page([exemplar(0), exemplar(10, { reason: 'error', success: false, duration_ms: 2400 }), exemplar(20)]))
    const onInspect = vi.fn()
    const container = await mount(<ExemplarScatter testId="run-1" population="transaction" name="CSI_Inquiry" slaMs={SLA_MS} runStartMs={RUN_START_MS} onInspect={onInspect} />)
    await settle()
    expect(mocks.get.mock.calls[0][1]).toMatchObject({ population: 'transaction', name: 'CSI_Inquiry', sort: 'duration_desc', limit: EXEMPLAR_PAGE_LIMIT, offset: 0 })
    expect(container.querySelectorAll('.rr-scatter-point')).toHaveLength(3)
    expect(container.querySelector('[data-trace="trace-10"]')!.getAttribute('data-reason')).toBe('error')
    const [cx, cy] = centre(container, 'trace-20')
    await click(container.querySelector('.rr-scatter-hit'), { clientX: cx - MARGIN.left + 1, clientY: cy - MARGIN.top })
    expect(onInspect).toHaveBeenCalledWith('trace-20', expect.objectContaining({ trace_id: 'trace-20' }))
  })

  it('emits the brushed window in ms from the run start', async () => {
    mocks.get.mockResolvedValue(page([exemplar(0), exemplar(100)]))
    const onBrush = vi.fn()
    const onInspect = vi.fn()
    const container = await mount(<ExemplarScatter testId="run-1" population="transaction" runStartMs={RUN_START_MS} onInspect={onInspect} onBrush={onBrush} />)
    await settle()
    const hit = container.querySelector('.rr-scatter-hit')!
    // The plot is 568 px wide for 100 s: 0–284 px is the first half.
    await pointer(hit, 'pointerdown', 0)
    await pointer(hit, 'pointermove', 142)
    expect(container.querySelector('.rr-scatter-brush')).not.toBeNull()
    await pointer(hit, 'pointerup', 284)
    expect(onBrush).toHaveBeenCalledWith({ from: 0, to: 50_000 })
    expect(container.querySelector('.rr-scatter-brush')).toBeNull()
    // The click that ends a drag inspects nothing.
    await click(hit, { clientX: 284 })
    expect(onInspect).not.toHaveBeenCalled()
  })

  it('clamps brush coordinates within the plot bounds on out-of-range pointer drags', async () => {
    mocks.get.mockResolvedValue(page([exemplar(0), exemplar(100)]))
    const onBrush = vi.fn()
    const container = await mount(<ExemplarScatter testId="run-1" population="transaction" runStartMs={RUN_START_MS} onInspect={vi.fn()} onBrush={onBrush} />)
    await settle()
    const hit = container.querySelector('.rr-scatter-hit')!
    await pointer(hit, 'pointerdown', -40)
    await pointer(hit, 'pointermove', 900)
    const brushRect = container.querySelector('.rr-scatter-brush')!
    const x = Number(brushRect.getAttribute('x'))
    const width = Number(brushRect.getAttribute('width'))
    const plotWidth = Number.parseFloat((hit as HTMLElement).style.width)
    expect(x).toBe(MARGIN.left)
    expect(x + width).toBeLessThanOrEqual(MARGIN.left + plotWidth)
    await pointer(hit, 'pointerup', 900)
    expect(onBrush).toHaveBeenCalledWith({ from: 0, to: 100_000 })
  })

  it('reads a second page past 1,000 and captions the cap and a truncated capture', async () => {
    mocks.get
      .mockResolvedValueOnce(page(Array.from({ length: 1000 }, (_, index) => exemplar(index)), 3500, { capture_truncated: true }))
      .mockResolvedValueOnce(page(Array.from({ length: 1000 }, (_, index) => exemplar(index + 1000)), 3500))
    const container = await mount(<ExemplarScatter testId="run-1" population="transaction" onInspect={vi.fn()} />)
    await settle()
    expect(mocks.get).toHaveBeenCalledTimes(2)
    expect(mocks.get.mock.calls[1][1]).toMatchObject({ offset: 1000, limit: 1000 })
    expect(container.querySelectorAll('.rr-scatter-point')).toHaveLength(2000)
    expect(container.querySelector('[data-caption="cap"]')!.textContent).toContain('first 2,000 of 3,500')
    expect(container.querySelector('[data-caption="truncated"]')).not.toBeNull()
  })

  it('shows a neutral state when the run kept no exemplars, and clears a cancelled brush', async () => {
    mocks.get.mockRejectedValueOnce(Object.assign(new Error('not found'), { status: 404 }))
    const missing = await mount(<ExemplarScatter testId="run-0" population="transaction" onInspect={vi.fn()} />)
    await settle()
    expect(missing.querySelector('[data-state="not-captured"]')).not.toBeNull()
    expect(missing.querySelector('[role="alert"]')).toBeNull()
    mocks.get.mockResolvedValue(page([exemplar(0), exemplar(100)]))
    const onBrush = vi.fn()
    const container = await mount(<ExemplarScatter testId="run-1" population="transaction" runStartMs={RUN_START_MS} onInspect={vi.fn()} onBrush={onBrush} />)
    await settle()
    const hit = container.querySelector('.rr-scatter-hit')!
    await pointer(hit, 'pointerdown', 0)
    await pointer(hit, 'pointermove', 142)
    await pointer(hit, 'pointercancel', 142)
    expect(container.querySelector('.rr-scatter-brush')).toBeNull()
    await pointer(hit, 'pointerup', 284)
    expect(onBrush).not.toHaveBeenCalled()
  })

  it('shows hover details on pointermove, highlights selected samples, switches to table on keyboard press, and omits duplicate list', async () => {
    const slowErr = exemplar(10, { reason: 'error', success: false, duration_ms: 2400, group: '2611+ICD+T3' })
    const mid = exemplar(1, { duration_ms: 900 })
    const fast = exemplar(3, { duration_ms: 700 })
    const peak = exemplar(2, { duration_ms: 1500 })
    mocks.get.mockResolvedValue(page([slowErr, mid, fast, peak]))
    const onInspect = vi.fn()
    const container = await mount(
      <ExemplarScatter
        testId="run-1"
        population="transaction"
        slaMs={SLA_MS}
        runStartMs={RUN_START_MS}
        onInspect={onInspect}
        selectedTraceId="trace-1"
        selectedExemplar={mid}
      />,
    )
    await settle()

    // Duplicate collapsible "Samples by response time" list is removed.
    expect(container.querySelector('.rr-scatter-samples')).toBeNull()
    expect(container.querySelector('.rr-scatter-list')).toBeNull()
    expect(container.textContent).not.toContain('Samples by response time')

    // Selected sample is highlighted prominently on top of unselected markers.
    expect(container.querySelector('[data-trace="trace-1"][data-selected="true"]')).not.toBeNull()
    expect(container.querySelector('.rr-scatter-selected-halo')).not.toBeNull()
    expect(container.querySelector('.rr-scatter-selected-ring')).not.toBeNull()

    // Hovering near a point renders hover tooltip with sample details and dismisses on pointerleave.
    const hit = container.querySelector('.rr-scatter-hit')!
    const [ex, ey] = centre(container, 'trace-10')
    await pointer(hit, 'pointermove', ex - MARGIN.left, ey - MARGIN.top)
    const tooltip = container.querySelector('[data-testid="exemplar-scatter-tooltip"]')
    expect(tooltip).not.toBeNull()
    expect(tooltip?.textContent).toContain('CSI_Inquiry')
    expect(tooltip?.textContent).toContain('2611+ICD+T3')
    expect(tooltip?.textContent).toContain('2,400 ms')
    expect(tooltip?.textContent).toContain('Error')
    expect(container.querySelector('.rr-scatter-hover-ring')).not.toBeNull()

    await pointer(hit, 'mouseout', 0, 0)
    expect(container.querySelector('[data-testid="exemplar-scatter-tooltip"]')).toBeNull()

    // A keyboard press on the plot opens the accessible table view in slowest-first order.
    await click(hit, { detail: 0 })
    const rows = [...container.querySelectorAll('tbody tr')]
    expect(rows.map(row => row.querySelector('th')?.textContent)).toEqual(['0:10', '0:02', '0:01', '0:03'])
    expect(rows[2].getAttribute('data-selected')).toBe('true')
    await click(buttonByText(rows[2] as HTMLElement, 'Inspect')!)
    expect(onInspect).toHaveBeenCalledWith('trace-1', expect.objectContaining({ duration_ms: 900 }))
  })
})
