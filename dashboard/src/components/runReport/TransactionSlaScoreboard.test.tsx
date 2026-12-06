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
    // The metric vocabulary's column forms.
    expect(headers).toEqual(['Transaction', 'Count', 'Avg response time (ms)', 'Min (ms)', 'P50 (ms)', 'P90 (ms)', 'P95 (ms)', 'P99 (ms)', 'Max (ms)', 'SLA (ms)', 'Errors', 'Error rate (%)', 'Result'])
    expect(container.querySelector('h2')?.textContent).toBe('SLA scoreboard')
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

  it('labels each SLA status kind once, and the filter uses the same words', async () => {
    const kinds: RunArchiveSLARow[] = [
      rows[0],
      { name: 'ErrorsOnly', volume: 10, p95_ms: 100, has_sla: false, error_pct: 9, result: 'Fail — error rate', result_kind: 'fail' },
      rows[1],
      // 680 of 700 ms: 97% of the limit.
      rows[2],
      { name: 'NeverRan', volume: 0, p95_ms: 0, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Not observed', result_kind: 'not_observed' },
      { name: 'NoRule', volume: 5, p95_ms: 50, has_sla: false, error_pct: 0, result: '—', result_kind: 'no_sla' },
      // Older archives: `na` for both.
      { name: 'OldNeverRan', volume: 0, p95_ms: 0, has_sla: true, sla_ms: 300, error_pct: 0, result: 'Not evaluated', result_kind: 'na' },
      { name: 'OldNoRule', volume: 3, p95_ms: 20, has_sla: false, error_pct: 0, result: '—', result_kind: 'na' },
    ]
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={kinds} />)
    })
    const resultOf = (name: string) => {
      const row = Array.from(container.querySelectorAll('.run-report-table tbody tr')).find(tr => tr.querySelector('td')?.textContent === name)!
      return row.querySelectorAll('td')[row.querySelectorAll('td').length - 1].textContent
    }
    expect(resultOf('Checkout')).toBe('Fail')
    expect(resultOf('ErrorsOnly')).toBe('Fail — error rate')
    expect(resultOf('Search')).toBe('Pass')
    expect(resultOf('Login')).toBe('Pass — near limit (97%)')
    expect(resultOf('NeverRan')).toBe('Not observed')
    expect(resultOf('NoRule')).toBe('No SLA')
    expect(resultOf('OldNeverRan')).toBe('Not observed')
    expect(resultOf('OldNoRule')).toBe('No SLA')
    // Worst first by default.
    expect(Array.from(container.querySelectorAll('.run-report-table tbody tr')).map(tr => tr.querySelector('td')?.textContent).slice(0, 3)).toEqual(['Checkout', 'ErrorsOnly', 'Login'])

    const options = Array.from(container.querySelectorAll<HTMLOptionElement>('select[aria-label="Filter by SLA result"] option')).map(option => [option.value, option.textContent])
    expect(options).toEqual([['all', 'All results'], ['fail', 'Fail'], ['warn', 'Pass — near limit'], ['pass', 'Pass'], ['not_observed', 'Not observed'], ['no_sla', 'No SLA']])
    await act(async () => {
      const select = container.querySelector<HTMLSelectElement>('select[aria-label="Filter by SLA result"]')!
      select.value = 'no_sla'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(Array.from(container.querySelectorAll('.run-report-table tbody tr')).map(tr => tr.querySelector('td')?.textContent).sort()).toEqual(['NoRule', 'OldNoRule'])
  })

  it('takes its sort and result filter from the view state and reports changes', async () => {
    const onViewStateChange = vi.fn()
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={rows} viewState={{ sort: { key: 'volume', dir: 'asc' }, result: 'pass' }} onViewStateChange={onViewStateChange} />)
    })
    expect(Array.from(container.querySelectorAll('.run-report-table tbody tr')).map(tr => tr.querySelector('td')?.textContent)).toEqual(['Search'])
    expect(container.querySelector<HTMLSelectElement>('select[aria-label="Filter by SLA result"]')!.value).toBe('pass')
    expect(container.querySelector('th[aria-sort="ascending"]')?.textContent).toContain('Count')

    await act(async () => {
      const select = container.querySelector<HTMLSelectElement>('select[aria-label="Filter by SLA result"]')!
      select.value = 'all'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(onViewStateChange).toHaveBeenLastCalledWith({ result: undefined })
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.run-report-table-sort')).find(button => button.textContent?.startsWith('P95'))!.click()
    })
    expect(onViewStateChange).toHaveBeenLastCalledWith({ sort: { key: 'p95', dir: 'desc' } })
    // Back to the default sort: the key leaves the address.
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.run-report-table-sort')).find(button => button.textContent?.startsWith('Result'))!.click()
    })
    expect(onViewStateChange).toHaveBeenLastCalledWith({ sort: undefined })

    // The page answers with the new state.
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={rows} viewState={{ sort: { key: 'name', dir: 'asc' } }} onViewStateChange={onViewStateChange} />)
    })
    expect(Array.from(container.querySelectorAll('.run-report-table tbody tr')).map(tr => tr.querySelector('td')?.textContent)).toEqual(['Checkout', 'Login', 'Search'])
  })

  it('shows one row per script transaction with a one-to-one wrapper\'s request nested, sorting with its parent', async () => {
    const auto = 'InquireCollectionData_POST_https_csi_perf_t3_test_att_com_38443_Services_co'
    const slaRows: RunArchiveSLARow[] = [
      { name: 'InquireCollectionData', volume: 300, p95_ms: 1149, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Fail', result_kind: 'fail' },
      { name: auto, volume: 300, p95_ms: 1145, has_sla: false, error_pct: 0, result: '—', result_kind: 'no_sla' },
      { name: 'Search', volume: 900, p95_ms: 100, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' },
      { name: 'Search_GET_x', volume: 900, p95_ms: 90, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' },
    ]
    const stats = (transactions: number, p95: number, origin: string) => ({ transactions, errors: 0, error_pct: 0, avg_response_ms: p95 / 2, min_response_ms: 1, max_response_ms: p95 * 2, p95_ms: p95, origin })
    const actionsStats = { InquireCollectionData: stats(300, 1149, 'script'), [auto]: stats(300, 1145, 'auto_request'), Search: stats(900, 100, 'script'), Search_GET_x: stats(900, 90, 'auto_request') }
    const collapse = {
      rows: [
        { name: 'InquireCollectionData', stats: actionsStats.InquireCollectionData, origin: 'script' as const, nested: { name: auto, stats: actionsStats[auto] } },
        { name: 'Search', stats: actionsStats.Search, origin: 'script' as const },
      ],
      hiddenAutomatic: [auto],
      other: [{ name: 'Search_GET_x', stats: actionsStats.Search_GET_x, origin: 'auto_request' as const }],
      basis: 'anatomy' as const,
    }
    const onSelect = vi.fn()
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={slaRows} actionsStats={actionsStats} population="transaction" collapse={collapse} onSelectAction={onSelect} />)
    })
    const names = () => Array.from(container.querySelectorAll('.run-report-table tbody tr')).map(tr => (tr.querySelector('td') ?? tr.querySelector('th'))?.textContent?.trim())
    // Other requests are counted on their own.
    expect(container.textContent).toContain('2 of 2 transactions shown · 1 other request')
    // Worst first; the request stays beneath its transaction; a passing automatic row waits, closed, under Other requests.
    expect(names()).toEqual(['InquireCollectionData', '↳ Request: POST …/Services_co', 'Search', '▸ Other requests (1) Automatic per-request rows not shown beneath a transaction.'])
    const nested = container.querySelector('.run-report-scoreboard-nested')!
    expect(nested.querySelector('[title]')?.getAttribute('title')).toBe(auto)
    // The shortened name's accessible name is the full one.
    expect(nested.querySelector('button')?.getAttribute('aria-label')).toBe(auto)
    // A request with no SLA of its own shows none (the transaction's result is the row above).
    expect(nested.querySelector('.run-report-sla-pill')).toBeNull()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.run-report-table-sort')).find(button => button.textContent?.startsWith('Count'))!.click()
    })
    expect(names().slice(0, 3)).toEqual(['Search', 'InquireCollectionData', '↳ Request: POST …/Services_co'])
    await act(async () => {
      nested.querySelector('button')!.click()
    })
    expect(onSelect).toHaveBeenLastCalledWith(auto)
    // Other requests opens on demand.
    await act(async () => {
      container.querySelector<HTMLButtonElement>('.run-report-scoreboard-other button')!.click()
    })
    expect(names()).toContain('Search_GET_x')
    expect(container.textContent).toContain('2 of 2 transactions shown · 1 other request')

    // Without a collapse every recorded row is listed, automatic names shortened.
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={slaRows} actionsStats={actionsStats} population="transaction" />)
    })
    expect(names()).toHaveLength(4)
    expect(container.querySelector(`[title="${auto}"]`)?.textContent).toBe('POST …/Services_co')
  })

  it('says when requests cannot be nested for want of the time anatomy', async () => {
    const collapse = { rows: [], hiddenAutomatic: [], other: [], basis: 'origin-only' as const }
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={rows} population="transaction" collapse={collapse} />)
    })
    expect(container.textContent).toContain('The time anatomy is not available in full, so requests are not shown beneath their transactions')
  })

  it('shows a nested request\'s own SLA result', async () => {
    const slaRows: RunArchiveSLARow[] = [
      { name: 'Login', volume: 20, p95_ms: 300, sla_ms: 2000, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' },
      { name: 'Login_POST_x', volume: 20, p95_ms: 290, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' },
    ]
    const collapse = { rows: [{ name: 'Login', stats: { transactions: 20 } as never, origin: 'script' as const, nested: { name: 'Login_POST_x', stats: { transactions: 20 } as never } }], hiddenAutomatic: ['Login_POST_x'], other: [], basis: 'anatomy' as const }
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={slaRows} population="transaction" collapse={collapse} />)
    })
    const nested = container.querySelector('.run-report-scoreboard-nested')!
    expect(nested.querySelector('.run-report-sla-pill')?.textContent).toBe('Pass')
    // Its own limit, too.
    expect(Array.from(nested.querySelectorAll('td')).map(td => td.textContent)).toContain('800')
  })

  it('lists a transaction under a result filter when its nested request has that result', async () => {
    const slaRows: RunArchiveSLARow[] = [
      { name: 'Login', volume: 20, p95_ms: 300, sla_ms: 2000, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' },
      { name: 'Login_POST_x', volume: 0, p95_ms: 0, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Not observed', result_kind: 'not_observed' },
      { name: 'Search', volume: 9, p95_ms: 100, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' },
    ]
    const collapse = { rows: [{ name: 'Login', stats: { transactions: 20 } as never, origin: 'script' as const, nested: { name: 'Login_POST_x', stats: { transactions: 20 } as never } }, { name: 'Search', stats: { transactions: 9 } as never, origin: 'script' as const }], hiddenAutomatic: ['Login_POST_x'], other: [], basis: 'anatomy' as const }
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={slaRows} population="transaction" collapse={collapse} viewState={{ result: 'not_observed' }} />)
    })
    const names = Array.from(container.querySelectorAll('.run-report-table tbody tr td:first-child')).map(td => td.textContent)
    expect(names).toEqual(['Login', '↳ Request: Login_POST_x'])
    expect(container.querySelector('.run-report-scoreboard-nested .run-report-sla-pill')?.textContent).toBe('Not observed')
  })

  it('disables the Other requests toggle while a filter holds it open', async () => {
    const other: RunArchiveSLARow = { name: 'Pay_POST_x', volume: 30, p95_ms: 100, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' }
    const collapse = { rows: [{ name: 'Search', stats: { transactions: 200 } as never, origin: 'script' as const }], hiddenAutomatic: [], other: [{ name: 'Pay_POST_x', stats: { transactions: 30 } as never, origin: 'auto_request' as const }], basis: 'anatomy' as const }
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={[rows[1], other]} population="transaction" collapse={collapse} viewState={{ result: 'pass' }} />)
    })
    const toggle = container.querySelector<HTMLButtonElement>('.run-report-scoreboard-other button')!
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    expect(toggle.disabled).toBe(true)
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={[rows[1], other]} population="transaction" collapse={collapse} viewState={{}} />)
    })
    expect(container.querySelector<HTMLButtonElement>('.run-report-scoreboard-other button')!.disabled).toBe(false)
  })

  it('shows a script transaction named exactly like its request as one row with its SLA result', async () => {
    const login: RunArchiveSLARow = { name: 'Login', volume: 50, p95_ms: 680, sla_ms: 700, has_sla: true, error_pct: 0, result: 'Pass — near limit (97%)', result_kind: 'warn', limit_pct: 97.1 }
    const collapse = { rows: [{ name: 'Search', stats: { transactions: 200 } as never, origin: 'script' as const }], hiddenAutomatic: [], other: [{ name: 'Login', stats: { transactions: 50 } as never, origin: 'auto_request' as const }], basis: 'anatomy' as const }
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={[rows[1], login]} actionsStats={{ Login: { transactions: 50, origin: 'auto_request' } as never }} population="transaction" collapse={collapse} />)
    })
    // Near its limit, so Other requests is open; one row, its own SLA result.
    const loginRows = Array.from(container.querySelectorAll('.run-report-table tbody tr')).filter(tr => tr.querySelector('td')?.textContent === 'Login')
    expect(loginRows).toHaveLength(1)
    expect(loginRows[0].querySelector('.run-report-sla-pill')?.textContent).toBe('Pass — near limit (97%)')
  })

  it('keeps a failing automatic row that is not nested in view and in the Fail filter', async () => {
    const failing: RunArchiveSLARow = { name: 'Pay_POST_x', volume: 30, p95_ms: 1500, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Fail', result_kind: 'fail' }
    const collapse = { rows: [{ name: 'Search', stats: { transactions: 200 } as never, origin: 'script' as const }], hiddenAutomatic: [], other: [{ name: 'Pay_POST_x', stats: { transactions: 30 } as never, origin: 'auto_request' as const }], basis: 'anatomy' as const }
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={[rows[1], failing]} population="transaction" collapse={collapse} />)
    })
    const names = () => Array.from(container.querySelectorAll('.run-report-table tbody tr td:first-child')).map(td => td.textContent)
    // The verdict's worst transaction is on the default scoreboard: Other requests opened for it.
    expect(container.querySelector('.run-report-scoreboard-other button')?.getAttribute('aria-expanded')).toBe('true')
    expect(names()).toEqual(['Search', 'Pay_POST_x'])
    await act(async () => {
      const select = container.querySelector<HTMLSelectElement>('select[aria-label="Filter by SLA result"]')!
      select.value = 'fail'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(names()).toEqual(['Pay_POST_x'])
  })

  it('lists nested and Other requests rows in the screen-reader table of a long scoreboard', async () => {
    const many: RunArchiveSLARow[] = Array.from({ length: 85 }, (_, index) => ({ name: `T${String(index).padStart(3, '0')}`, volume: 10, p95_ms: 100, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' }))
    const other: RunArchiveSLARow = { name: 'Other_GET_x', volume: 5, p95_ms: 50, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Pass', result_kind: 'pass' }
    const collapse = {
      rows: [{ name: 'T000', stats: { transactions: 10 } as never, origin: 'script' as const, nested: { name: 'T000_GET_y', stats: { transactions: 10 } as never } }],
      hiddenAutomatic: ['T000_GET_y'],
      other: [{ name: 'Other_GET_x', stats: { transactions: 5 } as never, origin: 'auto_request' as const }],
      basis: 'anatomy' as const,
    }
    await act(async () => {
      root.render(<TransactionSlaScoreboard rows={[...many, other]} population="transaction" collapse={collapse} />)
    })
    const complete = Array.from(container.querySelectorAll('table[aria-label="Complete SLA scoreboard"] td:first-child')).map(td => td.textContent)
    expect(complete).toContain('Request of T000: T000_GET_y')
    expect(complete).toContain('Other requests (1): Other_GET_x')
  })
})
