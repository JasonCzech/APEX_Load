// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveSLARow } from '../../types'
import TransactionSlaScoreboard from './TransactionSlaScoreboard'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const rows: RunArchiveSLARow[] = [
  { name: 'Checkout', volume: 100, p95_ms: 750, sla_ms: 700, has_sla: true, error_pct: 0.1, result: 'Fail', result_kind: 'fail' },
  { name: 'Search', volume: 200, p95_ms: 600, sla_ms: 700, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' },
  { name: 'Login', volume: 50, p95_ms: 680, sla_ms: 700, has_sla: true, error_pct: 0, result: 'Pass - 97% of SLA', result_kind: 'warn' },
]

describe('TransactionSlaScoreboard', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('shows the percentile distribution beside P95 and marks archives without it', async () => {
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={[{ ...rows[0], min_ms: 120, p50_ms: 310, p90_ms: 640, p99_ms: 980, max_ms: 1450 }, rows[1]]} />)
    })
    const headers = Array.from(container.querySelectorAll('.run-report-table thead th')).map(th => th.textContent?.replace(/[↑↓]/g, '').trim())
    // Units sit in the headers, as in the Action summary beside it; cells are numbers.
    expect(headers).toEqual(['Transaction', 'Count', 'Avg (ms)', 'Min (ms)', 'P50 (ms)', 'P90 (ms)', 'P95 (ms)', 'P99 (ms)', 'Max (ms)', 'SLA (ms)', 'Errors', 'Error rate', 'Result'])
    const checkout = Array.from(container.querySelectorAll('.run-report-table tbody tr')).find(row => row.textContent?.startsWith('Checkout'))!
    expect(Array.from(checkout.querySelectorAll('td')).slice(3, 9).map(cell => cell.textContent)).toEqual(['120', '310', '640', '750', '980', '1,450'])
    const search = Array.from(container.querySelectorAll('.run-report-table tbody tr')).find(row => row.textContent?.startsWith('Search'))!
    expect(search.querySelectorAll('td')[4].textContent).toBe('—')
  })

  it('marks percentiles that came from the duration sketch', async () => {
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={[{ ...rows[0], p50_ms: 310, p90_ms: 640, p99_ms: 980, percentile_quality: 'approximate' }, rows[1]]} />)
    })
    const [checkout, search] = ['Checkout', 'Search'].map(name => Array.from(container.querySelectorAll('.run-report-table tbody tr')).find(row => row.textContent?.startsWith(name))!)
    const marks = checkout.querySelectorAll('.percentile-quality-mark')
    expect(marks).toHaveLength(4)
    expect(marks[0].getAttribute('title')).toContain('within 0.5%')
    expect(checkout.querySelectorAll('td')[6].textContent).toContain('750')
    expect(search.querySelectorAll('.percentile-quality-mark')).toHaveLength(0)
    // A percentile the row lacks gets no mark.
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={[{ ...rows[0], percentile_quality: 'approximate' }]} />)
    })
    expect(container.querySelectorAll('.run-report-table tbody tr .percentile-quality-mark')).toHaveLength(1)
  })

  it('filters by SLA result and emits selected transaction changes', async () => {
    const onSelect = vi.fn()
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={rows} onSelectAction={onSelect} />)
    })

    expect(container.textContent).toContain('Checkout')
    expect(container.querySelector('.run-report-sla-fail')?.textContent).toBe('Fail')

    await act(async () => {
      const select = container.querySelector<HTMLSelectElement>('select[aria-label="Filter by SLA result"]')
      if (select) {
        select.value = 'warn'
        select.dispatchEvent(new Event('change', { bubbles: true }))
      }
    })

    expect(container.textContent).toContain('Login')
    expect(container.textContent).not.toContain('Checkout')

    await act(async () => {
      container.querySelector('tbody tr')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onSelect).toHaveBeenCalledWith('Login')
  })

  it('ignores hidden SLA filter and result sort key when population switches to action', async () => {
    const actionsStats = {
      'GET /home': { transactions: 50, errors: 0, error_pct: 0, avg_response_ms: 120, min_response_ms: 40, p50_ms: 110, p90_ms: 190, p95_ms: 210, max_response_ms: 300 },
      'POST /pay': { transactions: 80, errors: 2, error_pct: 2.5, avg_response_ms: 220, min_response_ms: 80, p50_ms: 200, p90_ms: 310, p95_ms: 350, max_response_ms: 420 },
    }
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={rows} actionsStats={actionsStats} population="transaction" />)
    })

    await act(async () => {
      const select = container.querySelector<HTMLSelectElement>('select[aria-label="Filter by SLA result"]')!
      select.value = 'fail'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.textContent).toContain('Checkout')

    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={[]} actionsStats={actionsStats} population="action" />)
    })
    expect(container.textContent).toContain('2 of 2 requests / actions shown')
    expect(container.textContent).toContain('POST /pay')
    expect(container.textContent).toContain('GET /home')
    const resultHeader = Array.from(container.querySelectorAll('.run-report-table thead th')).find(th => th.textContent?.includes('Result'))
    expect(resultHeader?.querySelector('button')).toBeNull()
  })

  it('preserves SLA verdicts on legacy unknown-population reports even when actionsStats is passed', async () => {
    await act(async () => {
      root.render(
        <TransactionSlaScoreboard
          rows={rows}
          actionsStats={{ Checkout: { transactions: 120, errors: 3, error_pct: 2.5, avg_response_ms: 340, min_response_ms: 80, p50_ms: 300, p90_ms: 600, p95_ms: 750, max_response_ms: 900 } }}
          population="unknown"
        />,
      )
    })
    expect(container.querySelector('.run-report-sla-fail')?.textContent).toBe('Fail')
    const checkoutCells = Array.from(
      Array.from(container.querySelectorAll('.run-report-table tbody tr'))
        .find(tr => tr.textContent?.includes('Checkout'))
        ?.querySelectorAll('td') ?? [],
    ).map(td => td.textContent)
    expect(checkoutCells).toContain('340')
    expect(checkoutCells).toContain('700')
    expect(checkoutCells).toContain('Fail')
  })

  it('displays response-time target, must meet %, source, and not_observed rows when present', async () => {
    const rtRows: RunArchiveSLARow[] = [
      {
        name: 'Checkout',
        volume: 100,
        p95_ms: 420,
        sla_ms: 500,
        has_sla: true,
        error_pct: 0,
        result: 'Pass',
        result_kind: 'pass',
        response_time_sla_ms: 500,
        response_time_sla_required_met_pct: 98,
        response_time_sla_threshold_source: 'script',
        response_time_sla_status: 'pass',
      },
      {
        name: 'NeverRan',
        volume: 0,
        p95_ms: 0,
        sla_ms: 800,
        has_sla: true,
        error_pct: 0,
        result: 'Not observed',
        result_kind: 'not_observed',
        response_time_sla_ms: 800,
        response_time_sla_required_met_pct: 99,
        response_time_sla_threshold_source: 'group_override',
        response_time_sla_status: 'not_observed',
      },
    ]
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={rtRows} />)
    })
    const headers = Array.from(container.querySelectorAll('.run-report-table thead th')).map(th => th.textContent?.replace(/[↑↓]/g, '').trim())
    expect(headers).toContain('Must meet')
    expect(headers).toContain('Source')
    expect(container.textContent).toContain('98%')
    expect(container.textContent).toContain('Script SLA')
    expect(container.textContent).toContain('Group override')
    expect(container.textContent).toContain('Not observed')
  })
})
