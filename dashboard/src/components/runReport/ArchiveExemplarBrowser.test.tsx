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
    expect(container.textContent).toContain('12,000 exemplars retained (bounded archive cap reached)')
    expect(container.textContent).toContain('abcdef123456…')

    const inspectBtn = container.querySelector<HTMLButtonElement>('.transaction-sla-select')
    expect(inspectBtn?.textContent).toBe('IDWOL_Lookup')
    await act(async () => { inspectBtn?.click() })
    expect(onInspect).toHaveBeenCalledWith(exemplar)
  })
})
