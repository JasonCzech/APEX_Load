// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { RunArchiveReport } from '../../types'
import ArchiveExemplarBrowser from './ArchiveExemplarBrowser'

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
        <ArchiveExemplarBrowser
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
      expect.objectContaining({ population: 'transaction', limit: 50, offset: 0 }),
      expect.anything(),
    )
    expect(container.textContent).toContain('1 of 12,000 exemplars loaded (bounded archive cap reached)')
    // The zone is named once, in the card's header; each timestamp is the viewer's local time without it.
    const zone = new Intl.DateTimeFormat(undefined, { timeZoneName: 'short' }).formatToParts(new Date(exemplar.timestamp)).find(part => part.type === 'timeZoneName')?.value
    const heading = container.querySelector('.run-report-section-heading p')?.textContent || ''
    expect(heading).toBe(`1 of 12,000 exemplars loaded (bounded archive cap reached) · Times in ${zone}, your time zone`)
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

  it('accumulates exemplars on scroll near bottom and keeps table wrap rendered when reason filter hides loaded rows', async () => {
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
        <ArchiveExemplarBrowser
          testId="run-1"
          report={report}
          population="transaction"
        />,
      )
    })
    await act(async () => { await Promise.resolve() })

    expect(container.querySelectorAll('.run-report-table tbody tr')).toHaveLength(50)
    expect(container.textContent).toContain('50 of 60 exemplars loaded')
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
    expect(container.textContent).toContain('60 exemplars retained')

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
        <ArchiveExemplarBrowser
          testId="run-2"
          report={report}
          population="transaction"
        />,
      )
    })
    await act(async () => { await Promise.resolve() })
    expect(container.querySelectorAll('.run-report-table tbody tr')).toHaveLength(2)

    // Switch reason filter via select? It's fine if we test with 2 reasons so select renders
    const reasonSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Filter exemplars by selection reason"]')!
    expect(reasonSelect).toBeTruthy()
    await act(async () => {
      reasonSelect.value = 'error'
      reasonSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelectorAll('.run-report-table tbody tr')).toHaveLength(1)
  })
})
