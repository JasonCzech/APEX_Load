// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { TransactionResponseTimeSLAResult } from '../types'
import TransactionResponseTimeSLATable from './TransactionResponseTimeSLATable'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function row(group: string, status: TransactionResponseTimeSLAResult['status'], missedPct: number): TransactionResponseTimeSLAResult {
  return { group, transaction: 'Checkout', threshold_ms: 3000, total_count: 21, eligible_success_count: 20, excluded_error_count: 1, missed_count: missedPct ? 2 : 0, missed_pct: missedPct, met_pct: 100 - missedPct, required_met_pct: 95, status }
}

describe('TransactionResponseTimeSLATable', () => {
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

  it('keeps same-named transactions separate, sorts breaches first, and selects group plus transaction', async () => {
    const onSelect = vi.fn()
    await act(async () => root.render(<TransactionResponseTimeSLATable rows={[row('Passing group', 'pass', 0), row('Failing group', 'fail', 10)]} onSelect={onSelect} />))
    const bodyRows = container.querySelectorAll<HTMLTableRowElement>('tbody tr')
    expect(bodyRows).toHaveLength(2)
    expect(bodyRows[0].textContent).toContain('Failing group')
    expect(bodyRows[0].textContent).toContain('10.00%')
    expect(bodyRows[0].textContent).toContain('SLA status: Fail')
    const selection = bodyRows[1].querySelector<HTMLButtonElement>('button[aria-label="Show archived samples for Checkout in Passing group"]')
    expect(selection).not.toBeNull()
    expect(selection?.getAttribute('aria-pressed')).toBe('false')
    await act(async () => selection?.click())
    expect(onSelect).toHaveBeenCalledWith(expect.objectContaining({ group: 'Passing group', transaction: 'Checkout' }))
  })

  it('says that the samples of a target were not timed and shows no missed share for them', async () => {
    const untimed: TransactionResponseTimeSLAResult = { group: 'iPads', transaction: 'Open list', threshold_ms: 2000, total_count: 13, eligible_success_count: 0, excluded_error_count: 1, missed_count: 0, missed_pct: 0, met_pct: 0, required_met_pct: 95, status: 'not_evaluated' }
    await act(async () => root.render(<TransactionResponseTimeSLATable rows={[untimed]} />))
    const cells = [...container.querySelectorAll('tbody td')].map(cell => cell.textContent)
    expect(cells.slice(5)).toEqual(['0', '1', '—', '—', 'SLA status: Not evaluated12 not timed: their screens were already there before the command or came at an unknown time'])
  })

  it('labels zero-success evidence as not evaluated', async () => {
    const empty: TransactionResponseTimeSLAResult = { group: 'Empty', transaction: '', threshold_ms: 500, total_count: 0, eligible_success_count: 0, excluded_error_count: 0, missed_count: 0, missed_pct: 0, met_pct: 0, required_met_pct: 95, status: 'not_evaluated' }
    await act(async () => root.render(<TransactionResponseTimeSLATable rows={[empty]} />))
    expect(container.textContent).toContain('No named transaction observed')
    expect(container.textContent).toContain('SLA status: Not evaluated')
  })

  it('renders target, must meet %, source provenance, and dash on not_observed rows', async () => {
    const unobserved: TransactionResponseTimeSLAResult = {
      group: 'buyers',
      transaction: 'NeverRan',
      threshold_ms: 750,
      threshold_source: 'group_override',
      total_count: 0,
      eligible_success_count: 0,
      excluded_error_count: 0,
      missed_count: 0,
      missed_pct: 0,
      met_pct: 0,
      required_met_pct: 99,
      status: 'not_observed',
    }
    await act(async () => root.render(<TransactionResponseTimeSLATable rows={[row('Passing group', 'pass', 0), unobserved]} />))
    expect(container.textContent).toContain('Per-transaction pass targets')
    expect(container.textContent).toContain('Group override')
    expect(container.textContent).toContain('99%')
    expect(container.textContent).toContain('SLA status: Not observed')
    const unobservedRow = Array.from(container.querySelectorAll('tbody tr')).find(tr => tr.textContent?.includes('NeverRan'))!
    expect(unobservedRow.querySelectorAll('td')[7].textContent).toBe('—')
    expect(unobservedRow.querySelectorAll('td')[8].textContent).toBe('—')
  })
})
