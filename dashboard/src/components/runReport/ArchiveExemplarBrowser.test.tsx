// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { RunArchiveReport } from '../../types'
import ArchiveExemplarBrowser, { defaultEventSource, type EventSource } from './ArchiveExemplarBrowser'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const mocks = vi.hoisted(() => ({
  getTestArchiveExemplars: vi.fn(),
}))

vi.mock('../../hooks/useApi', () => ({
  useApi: () => ({ getTestArchiveExemplars: mocks.getTestArchiveExemplars }),
}))

describe('ArchiveExemplarBrowser', () => {
  let container: HTMLDivElement
  let root: Root
  // The Events card on its exemplar source, with a stand-in for the archived-event drill-down.
  const events = { source: 'exemplars' as EventSource, onSourceChange: vi.fn(), archivedEvents: <div data-testid="archived-events">Archived drill-down</div> }

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    mocks.getTestArchiveExemplars.mockReset()
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('loads exemplars with population and transaction filters and inspects selected rows', async () => {
    const exemplar = {
      timestamp: '2026-11-28T15:00:00Z',
      population: 'transaction' as const,
      name: 'IDWOL_Lookup',
      group: '2611+IDWOL',
      duration_ms: 1420.5,
      success: true,
      status_code: 200,
      trace_id: 'abcdef1234567890abcdef1234567890',
      span_id: '1234567890abcdef',
      reason: 'slowest_success' as const,
    }
    mocks.getTestArchiveExemplars.mockResolvedValue({
      test_id: 'run-1',
      total: 12000,
      capture_truncated: true,
      exemplars: [exemplar],
    })
    const onInspect = vi.fn()
    const report = {
      manifest: { exemplars_truncated: true },
      by_transaction: { IDWOL_Lookup: { transactions: 100, errors: 0, error_pct: 0, avg_response_ms: 900 } },
    } as unknown as RunArchiveReport

    await act(async () => {
      root.render(
        <ArchiveExemplarBrowser {...events}
          testId="run-1"
          report={report}
          population="transaction"
          onInspectExemplar={onInspect}
        />,
      )
    })
    await act(async () => { await Promise.resolve() })

    expect(mocks.getTestArchiveExemplars).toHaveBeenCalledWith(
      'run-1',
      expect.objectContaining({ population: 'transaction', sort: 'duration_desc', limit: 50, offset: 0 }),
      expect.anything(),
    )
    expect(container.textContent).toContain('1 of 12,000 exemplars')
    // The capture cap is named once, on its own line.
    expect(container.querySelector('.run-report-exemplar-cap')?.textContent).toBe('Capture cap reached: the archive dropped exemplars beyond its cap.')
    expect(container.textContent?.split('Capture cap')).toHaveLength(2)
    // The zone is named once, in the card's header; each timestamp is the viewer's local time without it.
    const zone = new Intl.DateTimeFormat(undefined, { timeZoneName: 'short' }).formatToParts(new Date(exemplar.timestamp)).find(part => part.type === 'timeZoneName')?.value
    const heading = container.querySelector('.run-report-exemplar-count')?.textContent || ''
    expect(heading).toBe(`1 of 12,000 exemplars · Times in ${zone}, your time zone`)
    const timestamp = container.querySelector('tbody td')?.textContent
    expect(timestamp).toBe(new Date(exemplar.timestamp).toLocaleString(undefined, { year: 'numeric', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit', second: '2-digit' }))
    expect(timestamp).not.toContain(String(zone))
    expect(container.textContent?.split(`Times in ${zone}`)).toHaveLength(2)
    expect(container.textContent).toContain('abcdef123456…')
    expect(Array.from(container.querySelectorAll('button')).some(btn => btn.textContent === 'Previous' || btn.textContent === 'Next')).toBe(false)

    const inspectBtn = container.querySelector<HTMLButtonElement>('.transaction-sla-select')
    expect(inspectBtn?.textContent).toBe('IDWOL_Lookup')
    await act(async () => { inspectBtn?.click() })
    expect(onInspect).toHaveBeenCalledWith(exemplar)
  })

  it('accumulates exemplars on scroll near bottom and filters by selection reason on the server', async () => {
    const makeExemplar = (index: number, reason: 'slowest_success' | 'error' = 'slowest_success') => ({
      timestamp: `2026-11-28T15:00:${String(index % 60).padStart(2, '0')}Z`,
      population: 'transaction' as const,
      name: `Txn_${index}`,
      group: '2611+IDWOL',
      duration_ms: 100 + index,
      success: reason !== 'error',
      status_code: reason === 'error' ? 500 : 200,
      trace_id: `trace${String(index).padStart(27, '0')}`,
      span_id: `span${index}`,
      reason,
    })

    const firstPage = Array.from({ length: 50 }, (_, index) => makeExemplar(index))
    const secondPage = Array.from({ length: 10 }, (_, index) => makeExemplar(50 + index, 'error'))

    mocks.getTestArchiveExemplars
      .mockResolvedValueOnce({
        test_id: 'run-1',
        total: 60,
        capture_truncated: false,
        exemplars: firstPage,
      })
      .mockResolvedValueOnce({
        test_id: 'run-1',
        total: 60,
        capture_truncated: false,
        exemplars: secondPage,
      })

    const report = {
      manifest: {},
      by_transaction: { Txn_0: { transactions: 60, errors: 0, error_pct: 0, avg_response_ms: 120 } },
    } as unknown as RunArchiveReport

    await act(async () => {
      root.render(
        <ArchiveExemplarBrowser {...events}
          testId="run-1"
          report={report}
          population="transaction"
        />,
      )
    })
    await act(async () => { await Promise.resolve() })

    expect(container.querySelectorAll('.run-report-table tbody tr')).toHaveLength(50)
    expect(container.textContent).toContain('50 of 60 exemplars')
    expect(container.querySelector('.run-report-pagination-row')).toBeNull()

    const wrap = container.querySelector<HTMLDivElement>('.run-report-table-wrap')!
    expect(wrap).toBeTruthy()
    Object.defineProperty(wrap, 'clientHeight', { configurable: true, value: 400 })
    Object.defineProperty(wrap, 'scrollHeight', { configurable: true, value: 1200 })
    Object.defineProperty(wrap, 'scrollTop', { configurable: true, value: 750 })

    await act(async () => {
      wrap.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    await act(async () => { await Promise.resolve() })

    expect(mocks.getTestArchiveExemplars).toHaveBeenNthCalledWith(
      2,
      'run-1',
      expect.objectContaining({ population: 'transaction', limit: 50, offset: 50 }),
      expect.anything(),
    )
    expect(container.querySelectorAll('.run-report-table tbody tr')).toHaveLength(60)
    expect(container.textContent).toContain('60 of 60 exemplars')

    // Verify reasonFilter hiding all loaded rows while more remain keeps .run-report-table-wrap rendered
    mocks.getTestArchiveExemplars.mockReset()
    mocks.getTestArchiveExemplars.mockResolvedValueOnce({
      test_id: 'run-2',
      total: 100,
      capture_truncated: false,
      exemplars: [makeExemplar(0, 'slowest_success'), makeExemplar(1, 'error')],
    })
    await act(async () => {
      root.render(
        <ArchiveExemplarBrowser {...events}
          testId="run-2"
          report={report}
          population="transaction"
        />,
      )
    })
    await act(async () => { await Promise.resolve() })
    expect(container.querySelectorAll('.run-report-table tbody tr')).toHaveLength(2)

    // The reason filter is the route's reason=: the page shows what the server
    // matched, and the count is its filtered total.
    mocks.getTestArchiveExemplars.mockResolvedValueOnce({
      test_id: 'run-2',
      total: 7,
      capture_truncated: false,
      exemplars: [makeExemplar(1, 'error')],
    })
    const reasonSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Filter exemplars by selection reason"]')!
    expect(Array.from(reasonSelect.options, option => option.value)).toEqual(['', 'error', 'slowest_success', 'near_median'])
    await act(async () => {
      reasonSelect.value = 'error'
      reasonSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => { await Promise.resolve() })
    expect(mocks.getTestArchiveExemplars).toHaveBeenLastCalledWith(
      'run-2',
      expect.objectContaining({ reason: 'error', sort: 'duration_desc', offset: 0 }),
      expect.anything(),
    )
    expect(container.querySelectorAll('.run-report-table tbody tr')).toHaveLength(1)
    expect(container.textContent).toContain('1 of 7 exemplars')
  })

  it('default order: asks for slowest first across the whole run and keeps the order the server returns', async () => {
    const row = (name: string, duration: number, success = true) => ({
      timestamp: '2026-11-28T15:00:00Z', population: 'transaction' as const, name, group: 'g', duration_ms: duration,
      success, status_code: success ? 200 : 500, trace_id: `${name}${'0'.repeat(28)}`, span_id: name, reason: success ? 'slowest_success' as const : 'error' as const,
    })
    // Errors first when any exist, then slowest: the server's order, kept as is.
    mocks.getTestArchiveExemplars.mockResolvedValueOnce({ test_id: 'run-1', total: 3, exemplars: [row('Failed', 20, false), row('Slow', 900), row('Fast', 40)] })
    await act(async () => root.render(<ArchiveExemplarBrowser {...events} testId="run-1" report={null} population="transaction" />))
    await act(async () => { await Promise.resolve() })
    expect(mocks.getTestArchiveExemplars).toHaveBeenCalledTimes(1)
    expect(mocks.getTestArchiveExemplars.mock.calls[0][1]).toMatchObject({ sort: 'duration_desc', offset: 0, limit: 50 })
    expect(mocks.getTestArchiveExemplars.mock.calls[0][1].reason).toBeUndefined()
    const names = () => Array.from(container.querySelectorAll('tbody td.tx-name'), cell => cell.textContent)
    expect(names()).toEqual(['Failed', 'Slow', 'Fast'])
    expect(container.querySelector('.run-report-exemplar-cap')).toBeNull()

    // The sort control asks for time order and starts again from the first page.
    mocks.getTestArchiveExemplars.mockResolvedValueOnce({ test_id: 'run-1', total: 3, exemplars: [row('Fast', 40), row('Failed', 20, false), row('Slow', 900)] })
    const order = container.querySelector<HTMLSelectElement>('select[aria-label="Order exemplars"]')!
    expect(Array.from(order.options, option => option.textContent)).toEqual(['Slowest first', 'In time order'])
    await act(async () => {
      order.value = 'time'
      order.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => { await Promise.resolve() })
    expect(mocks.getTestArchiveExemplars).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ sort: 'time', offset: 0 }), expect.anything())
    expect(names()).toEqual(['Fast', 'Failed', 'Slow'])
  })

  it('names the capture cap with the archived count when the capture was truncated', async () => {
    mocks.getTestArchiveExemplars.mockResolvedValueOnce({ test_id: 'run-1', total: 4000, capture_truncated: true, exemplars: [] })
    const report = { manifest: { exemplar_count: 4000, exemplars_truncated: true } } as unknown as RunArchiveReport
    await act(async () => root.render(<ArchiveExemplarBrowser {...events} testId="run-1" report={report} population="transaction" />))
    await act(async () => { await Promise.resolve() })
    expect(container.querySelectorAll('.run-report-exemplar-cap')).toHaveLength(1)
    expect(container.querySelector('.run-report-exemplar-cap')?.textContent).toBe('Capture cap reached: the archive kept 4,000 exemplars and dropped the rest.')
    expect(container.querySelector('.run-report-exemplar-count')?.textContent).toBe('0 of 4,000 exemplars')

    // After a reason change, no total shows until the filtered one arrives:
    // the manifest's 4,000 is not the filtered count.
    let resolveFiltered: (value: unknown) => void = () => undefined
    mocks.getTestArchiveExemplars.mockReturnValueOnce(new Promise(resolve => { resolveFiltered = resolve }))
    const reasonSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Filter exemplars by selection reason"]')!
    await act(async () => {
      reasonSelect.value = 'error'
      reasonSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('.run-report-exemplar-count')).toBeNull()
    expect(container.textContent).not.toContain('of 4,000')
    await act(async () => { resolveFiltered({ test_id: 'run-1', total: 12, capture_truncated: true, exemplars: [] }) })
    expect(container.querySelector('.run-report-exemplar-count')?.textContent).toBe('0 of 12 exemplars')
  })

  it('source switch: one Events card reads exemplars or all archived events, and opens on archived events when no exemplar was kept', async () => {
    expect(defaultEventSource({ manifest: { exemplar_count: 3 } } as unknown as RunArchiveReport)).toBe('exemplars')
    // A zero count is omitted, as on archives older than the count: the card asks.
    expect(defaultEventSource({ manifest: {} } as unknown as RunArchiveReport)).toBe('auto')

    mocks.getTestArchiveExemplars.mockResolvedValue({ test_id: 'run-1', total: 0, exemplars: [] })
    const onSourceChange = vi.fn()
    const render = (source: EventSource | 'auto' | null, testId = 'run-1') => act(async () => root.render(<ArchiveExemplarBrowser {...events} source={source} onSourceChange={onSourceChange} testId={testId} report={null} population="transaction" />))
    // Before the report is in, neither source is shown.
    await render(null)
    expect(container.querySelector('[data-testid="archived-events"]')).toBeNull()
    expect(container.querySelector('select[aria-label="Order exemplars"]')).toBeNull()
    expect(mocks.getTestArchiveExemplars).not.toHaveBeenCalled()
    // 'auto' with no exemplar found: archived events, from the one request it made.
    await render('auto')
    await act(async () => { await Promise.resolve() })
    expect(container.querySelector('[data-testid="archived-events"]')).not.toBeNull()
    // The probe asks for one row with no filter.
    expect(mocks.getTestArchiveExemplars.mock.calls).toEqual([['run-1', { limit: 1, offset: 0 }, expect.anything()]])
    // 'auto' on an old archive that has exemplars: they open, even when the selected
    // transaction has none (the probe is not filtered by it).
    const old = { timestamp: '2026-11-28T15:00:00Z', population: 'transaction', name: 'Old', duration_ms: 5, success: true, trace_id: 'a'.repeat(32), reason: 'slowest_success' }
    mocks.getTestArchiveExemplars.mockResolvedValueOnce({ test_id: 'run-old', total: 7, exemplars: [old] })
    await act(async () => root.render(<ArchiveExemplarBrowser {...events} source="auto" onSourceChange={onSourceChange} testId="run-old" report={null} population="transaction" initialName="Checkout" />))
    await act(async () => { await Promise.resolve() })
    expect(container.querySelector('[data-testid="archived-events"]')).toBeNull()
    expect(mocks.getTestArchiveExemplars).toHaveBeenLastCalledWith('run-old', expect.objectContaining({ name: 'Checkout', limit: 50 }), expect.anything())
    expect(container.textContent).toContain('No trace exemplars matched this filter.')
    mocks.getTestArchiveExemplars.mockClear()

    await render('archived')
    const card = container.querySelector('section[aria-label="Events"]')!
    expect(card.querySelector('h2')?.textContent).toBe('Events')
    // The legacy drill-down link still lands on the one event list.
    expect(card.getAttribute('data-report-focus')).toBe('transaction-drilldown')
    expect(container.querySelector('[data-testid="archived-events"]')).not.toBeNull()
    expect(container.querySelector('select[aria-label="Order exemplars"]')).toBeNull()
    expect(mocks.getTestArchiveExemplars).not.toHaveBeenCalled()

    const exemplarOption = Array.from(card.querySelectorAll('button')).find(button => button.textContent === 'Trace exemplars')!
    await act(async () => exemplarOption.click())
    expect(onSourceChange).toHaveBeenCalledWith('exemplars')
    await render('exemplars')
    await act(async () => { await Promise.resolve() })
    expect(container.querySelector('[data-testid="archived-events"]')).toBeNull()
    expect(mocks.getTestArchiveExemplars).toHaveBeenCalledTimes(1)
    // One card, not a second list beneath it.
    expect(container.querySelectorAll('section')).toHaveLength(1)
  })

  it('scoreboard selection filters: a selected transaction and the timeline window narrow the exemplars', async () => {
    mocks.getTestArchiveExemplars.mockResolvedValue({ test_id: 'run-1', total: 0, exemplars: [] })
    const onClear = vi.fn()
    const render = (name: string, window?: { from?: string; to?: string }) => act(async () => root.render(
      <ArchiveExemplarBrowser {...events} testId="run-1" report={{ by_transaction: { Checkout: { transactions: 1 } } } as unknown as RunArchiveReport} population="transaction" initialName={name}
        timeWindow={window ? { ...window, label: 'Timeline time window: 1:00 to 2:00 elapsed.', onClear } : undefined} />,
    ))
    await render('')
    await act(async () => { await Promise.resolve() })
    expect(mocks.getTestArchiveExemplars).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ name: undefined, from: undefined, to: undefined }), expect.anything())

    // A scoreboard row selects Checkout: the card filters to it, from the first page.
    await render('Checkout')
    await act(async () => { await Promise.resolve() })
    expect(mocks.getTestArchiveExemplars).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ name: 'Checkout', offset: 0 }), expect.anything())
    expect(container.querySelector<HTMLSelectElement>('select[aria-label="Filter exemplars by transaction or action"]')?.value).toBe('Checkout')

    // The zoom window bounds the exemplars too, and says so once with a way back.
    await render('Checkout', { from: '2026-11-28T15:01:00.000Z', to: '2026-11-28T15:02:00.000Z' })
    await act(async () => { await Promise.resolve() })
    expect(mocks.getTestArchiveExemplars).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ name: 'Checkout', from: '2026-11-28T15:01:00.000Z', to: '2026-11-28T15:02:00.000Z', offset: 0 }), expect.anything())
    const caption = container.querySelector('.run-report-events-window')!
    expect(caption.textContent).toContain('Timeline time window: 1:00 to 2:00 elapsed.')
    await act(async () => Array.from(caption.querySelectorAll('button')).find(button => button.textContent === 'Whole run')!.click())
    expect(onClear).toHaveBeenCalledTimes(1)
  })

  it('shows no total, and does not fail, when a response carries none', async () => {
    mocks.getTestArchiveExemplars.mockResolvedValueOnce({ test_id: 'run-1', exemplars: [] })
    await act(async () => root.render(<ArchiveExemplarBrowser {...events} testId="run-1" report={null} population="transaction" />))
    await act(async () => { await Promise.resolve() })
    expect(container.querySelector('.run-report-exemplar-count')).toBeNull()
    expect(container.textContent).toContain('No trace exemplars matched this filter.')
  })

  it('supports sorting by column headers, row click selection highlighting, and surfacing an off-page selected sample', async () => {
    const row = (name: string, duration: number, timestamp: string, success = true, group = 'g1') => ({
      timestamp,
      interval_start: timestamp,
      interval_end: timestamp,
      population: 'transaction' as const,
      name,
      group,
      duration_ms: duration,
      success,
      status_code: success ? 200 : 500,
      trace_id: `${name}${'0'.repeat(Math.max(0, 32 - name.length))}`,
      span_id: `span-${name}`,
      reason: success ? 'slowest_success' as const : 'error' as const,
      links: [],
    })
    const alpha = row('Alpha', 400, '2026-11-28T15:00:02Z', true, 'group-b')
    const zeta = row('Zeta', 1200, '2026-11-28T15:00:01Z', false, 'group-a')
    const beta = row('Beta', 800, '2026-11-28T15:00:03Z', true, 'group-c')
    const offPage = row('OffPageSample', 550, '2026-11-28T15:00:04Z', true, 'group-a')

    mocks.getTestArchiveExemplars.mockResolvedValue({ test_id: 'run-1', total: 10, exemplars: [zeta, beta, alpha] })
    const onInspect = vi.fn()
    const onNameFilterChange = vi.fn()

    await act(async () => {
      root.render(
        <ArchiveExemplarBrowser
          {...events}
          testId="run-1"
          report={null}
          population="transaction"
          selectedTraceId={offPage.trace_id}
          selectedExemplar={offPage}
          onInspectExemplar={onInspect}
          onNameFilterChange={onNameFilterChange}
        />,
      )
    })
    await act(async () => { await Promise.resolve() })

    const rowNames = () => Array.from(container.querySelectorAll('tbody td.tx-name'), cell => cell.textContent)
    // Off-page sample selected from scatter plot is included and marked selected.
    expect(rowNames()).toEqual(['Zeta', 'Beta', 'Alpha', 'OffPageSample'])
    const selectedTr = container.querySelector<HTMLTableRowElement>('tbody tr[data-selected="true"]')
    expect(selectedTr?.getAttribute('data-trace-id')).toBe(offPage.trace_id)
    expect(selectedTr?.classList.contains('selected')).toBe(true)

    // Clicking anywhere on a row triggers onInspectExemplar.
    const alphaRow = Array.from(container.querySelectorAll<HTMLTableRowElement>('tbody tr')).find(tr => tr.textContent?.includes('Alpha'))!
    await act(async () => { alphaRow.click() })
    expect(onInspect).toHaveBeenCalledWith(alpha)

    // Column header sorting: Duration (ms) descending, then toggle ascending.
    const sortBtn = (label: string) =>
      Array.from(container.querySelectorAll<HTMLButtonElement>('.run-report-events-th-sort')).find(btn => btn.textContent?.includes(label))!

    await act(async () => { sortBtn('Duration (ms)').click() })
    expect(sortBtn('Duration (ms)').closest('th')?.getAttribute('aria-sort')).toBe('descending')
    expect(rowNames()).toEqual(['Zeta', 'Beta', 'OffPageSample', 'Alpha'])

    await act(async () => { sortBtn('Duration (ms)').click() })
    expect(sortBtn('Duration (ms)').closest('th')?.getAttribute('aria-sort')).toBe('ascending')
    expect(rowNames()).toEqual(['Alpha', 'OffPageSample', 'Beta', 'Zeta'])

    // Sort by Name ascending.
    await act(async () => { sortBtn('Name').click() })
    expect(rowNames()).toEqual(['Alpha', 'Beta', 'OffPageSample', 'Zeta'])

    // Changing Order exemplars select resets custom column sort back to server order.
    const order = container.querySelector<HTMLSelectElement>('select[aria-label="Order exemplars"]')!
    await act(async () => {
      order.value = 'time'
      order.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => { await Promise.resolve() })
    expect(sortBtn('Name').closest('th')?.getAttribute('aria-sort')).toBe('none')
  })

  it('restricts dropdown options and drops out-of-scope initialName when scopedNames is active', async () => {
    mocks.getTestArchiveExemplars.mockResolvedValue({ test_id: 'run-1', total: 0, exemplars: [] })
    await act(async () => root.render(
      <ArchiveExemplarBrowser
        {...events}
        testId="run-1"
        population="transaction"
        initialName="Zeta"
        scopedNames={['Alpha']}
        report={{ by_transaction: { Alpha: { transactions: 5 }, Zeta: { transactions: 8 } } } as unknown as RunArchiveReport}
      />,
    ))
    await act(async () => { await Promise.resolve() })
    const select = container.querySelector<HTMLSelectElement>('select[aria-label="Filter exemplars by transaction or action"]')!
    expect(Array.from(select.querySelectorAll('option')).map(o => o.value)).toEqual(['', 'Alpha'])
    expect(select.value).toBe('')
    expect(mocks.getTestArchiveExemplars).toHaveBeenLastCalledWith('run-1', expect.objectContaining({ name: undefined, names: ['Alpha'] }), expect.anything())
  })
})
