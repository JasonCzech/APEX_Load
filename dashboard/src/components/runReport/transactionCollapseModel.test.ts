import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../types'
import type { RunArchiveTransactionAnatomy } from '../../types/timeAnatomy'
import { populationLabels } from './reportPresentation'
import {
  collapseTransactions,
  COLLAPSED_POPULATION_LABELS,
  nestedCountsMatch,
  oneToOneWrappedRequest,
  otherRequestsLabel,
  otherRequestsOpenByDefault,
  scriptOnlyHeadlineReport,
  scriptTransactionCount,
  shortAutomaticName,
  transactionCollapseBasis,
} from './transactionCollapseModel'

const AUTO = 'InquireCollectionData_POST_https_csi_perf_t3_test_att_com_38443_Services_co'

function anatomy(name: string, requests: string[], options: { perInstance?: number; presence?: number; other?: boolean } = {}): RunArchiveTransactionAnatomy {
  return {
    name,
    decomposition: { avg_requests_per_instance: options.perInstance ?? requests.length },
    requests: requests.map(action_name => ({ action_name, presence_pct: options.presence ?? 100 })),
    ...(options.other ? { other_requests: { action_name: 'other' } } : {}),
  } as unknown as RunArchiveTransactionAnatomy
}

function report(transactions: RunArchiveTransactionAnatomy[] | undefined, extra: Partial<RunArchiveReport> = {}): RunArchiveReport {
  return {
    by_transaction: {
      InquireCollectionData: { transactions: 19600, origin: 'script' },
      [AUTO]: { transactions: 19529, origin: 'auto_request', p95_ms: 1145 },
      Checkout: { transactions: 10, origin: 'script' },
      Checkout_GET_a: { transactions: 10, origin: 'auto_request' },
      Checkout_GET_b: { transactions: 10, origin: 'auto_request' },
    },
    ...(transactions ? { time_anatomy: { transactions, truncation: { truncated: false } } } : {}),
    ...extra,
  } as unknown as RunArchiveReport
}

describe('transaction collapse', () => {
  it('nests the request of a one-to-one wrapper; other automatic rows go under Other requests', () => {
    const collapsed = collapseTransactions(report([anatomy('InquireCollectionData', [AUTO], { perInstance: 1.01, presence: 99 }), anatomy('Checkout', ['Checkout_GET_a', 'Checkout_GET_b'])]))
    expect(collapsed.basis).toBe('anatomy')
    expect(collapsed.rows.map(row => row.name)).toEqual(['InquireCollectionData', 'Checkout'])
    expect(collapsed.rows[0].nested).toEqual({ name: AUTO, stats: { transactions: 19529, origin: 'auto_request', p95_ms: 1145 } })
    // Only a nested row is left out on its own.
    expect(collapsed.hiddenAutomatic).toEqual([AUTO])
    expect(collapsed.other.map(row => row.name)).toEqual(['Checkout_GET_a', 'Checkout_GET_b'])
  })

  it('does not nest a transaction with several requests', () => {
    const collapsed = collapseTransactions(report([anatomy('Checkout', ['Checkout_GET_a', 'Checkout_GET_b'])]))
    expect(collapsed.rows.find(row => row.name === 'Checkout')?.nested).toBeUndefined()
    expect(collapsed.other.map(row => row.name)).toContain('Checkout_GET_a')
  })

  it('keeps a script transaction named exactly like its request as one row, under Other requests', () => {
    // The server calls the row automatic (its name is a request's); nothing wraps it, so it is not lost.
    const sameName = { by_transaction: { Login: { transactions: 50, origin: 'auto_request', p95_ms: 900 }, Browse: { transactions: 5, origin: 'script' } }, time_anatomy: { transactions: [anatomy('Login', ['Login'])], truncation: { truncated: false } } } as unknown as RunArchiveReport
    const collapsed = collapseTransactions(sameName)
    expect(collapsed.hiddenAutomatic).toEqual([])
    expect(collapsed.other).toEqual([{ name: 'Login', stats: { transactions: 50, origin: 'auto_request', p95_ms: 900 }, origin: 'auto_request' }])
  })

  it('does not nest a request that two transactions send', () => {
    const shared = report([anatomy('InquireCollectionData', [AUTO]), anatomy('Checkout', ['Checkout_GET_a', AUTO])])
    const collapsed = collapseTransactions(shared)
    expect(collapsed.rows[0].nested).toBeUndefined()
    expect(collapsed.other.map(row => row.name)).toContain(AUTO)
  })

  it('does not nest a request whose count is not its transaction\'s (also sent elsewhere)', () => {
    const elsewhere = report([anatomy('InquireCollectionData', [AUTO])], { by_transaction: { InquireCollectionData: { transactions: 10000, origin: 'script' }, [AUTO]: { transactions: 19529, origin: 'auto_request' } } } as never)
    expect(collapseTransactions(elsewhere).rows[0].nested).toBeUndefined()
    expect(collapseTransactions(elsewhere).other.map(row => row.name)).toEqual([AUTO])
    // Within 2% nests.
    const close = report([anatomy('InquireCollectionData', [AUTO])], { by_transaction: { InquireCollectionData: { transactions: 10000, origin: 'script' }, [AUTO]: { transactions: 10200, origin: 'auto_request' } } } as never)
    expect(collapseTransactions(close).rows[0].nested?.name).toBe(AUTO)
  })

  it('does not nest a request whose own SLA result failed or came near its limit', () => {
    for (const kind of ['fail', 'warn']) {
      const strict = report([anatomy('InquireCollectionData', [AUTO])], { sla_rows: { [AUTO]: { name: AUTO, result_kind: kind } } } as never)
      const collapsed = collapseTransactions(strict)
      expect(collapsed.rows[0].nested, kind).toBeUndefined()
      expect(collapsed.other.map(row => row.name), kind).toContain(AUTO)
    }
    const passing = report([anatomy('InquireCollectionData', [AUTO])], { sla_rows: { [AUTO]: { name: AUTO, result_kind: 'pass' } } } as never)
    expect(collapseTransactions(passing).rows[0].nested?.name).toBe(AUTO)
  })

  it('does not nest the request of a transaction whose request rows were truncated', () => {
    const truncatedRows = report([{ ...anatomy('InquireCollectionData', [AUTO]), requests_truncated: true }])
    expect(collapseTransactions(truncatedRows).rows[0].nested).toBeUndefined()
    expect(nestedCountsMatch(100, 102)).toBe(true)
    expect(nestedCountsMatch(100, 103)).toBe(false)
    expect(nestedCountsMatch(0, 0)).toBe(false)
  })

  it('opens Other requests by default only for a failing or near-limit row, or the selection', () => {
    expect(otherRequestsOpenByDefault(['pass', 'no_sla', undefined])).toBe(false)
    expect(otherRequestsOpenByDefault(['pass', 'fail'])).toBe(true)
    expect(otherRequestsOpenByDefault(['warn'])).toBe(true)
    expect(otherRequestsOpenByDefault(['pass'], true)).toBe(true)
    expect(otherRequestsLabel(1234)).toBe(`Other requests (${(1234).toLocaleString()})`)
  })

  it.each([
    ['other requests', { other: true }],
    ['more than one request per instance', { perInstance: 1.03 }],
    ['fewer than one request per instance', { perInstance: 0.97 }],
    ['a request missing from some instances', { presence: 97.9 }],
  ])('does not treat a transaction with %s as a one-to-one wrapper', (_case, options) => {
    expect(oneToOneWrappedRequest(anatomy('T', ['R'], options))).toBeUndefined()
  })

  it('accepts the edges of the wrapper rule', () => {
    expect(oneToOneWrappedRequest(anatomy('T', ['R'], { perInstance: 0.98, presence: 98 }))).toBe('R')
    expect(oneToOneWrappedRequest(anatomy('T', ['R'], { perInstance: 1.02 }))).toBe('R')
  })

  it('falls back to origins only when the time anatomy is missing or truncated', () => {
    for (const truncated of [report(undefined), report([anatomy('InquireCollectionData', [AUTO])], { time_anatomy: { transactions: [anatomy('InquireCollectionData', [AUTO])], truncation: { truncated: true } } as never })]) {
      const collapsed = collapseTransactions(truncated)
      expect(collapsed.basis).toBe('origin-only')
      expect(collapsed.rows.map(row => row.name)).toEqual(['InquireCollectionData', 'Checkout'])
      expect(collapsed.rows.every(row => !row.nested)).toBe(true)
      expect(collapsed.hiddenAutomatic).toEqual([])
      expect(collapsed.other).toHaveLength(3)
    }
  })

  it('keeps every row of an archive without origins', () => {
    const old = { by_transaction: { A: { transactions: 1 }, A_GET_x: { transactions: 1 } } } as unknown as RunArchiveReport
    expect(transactionCollapseBasis(old)).toBe('none')
    expect(collapseTransactions(old)).toEqual({ rows: [{ name: 'A', stats: { transactions: 1 }, origin: 'script' }, { name: 'A_GET_x', stats: { transactions: 1 }, origin: 'script' }], hiddenAutomatic: [], other: [], basis: 'none' })
    expect(collapseTransactions(null).basis).toBe('none')
  })

  it('reads the headline from the script-only totals', () => {
    const withScriptOnly = { overview: { peak_active_vusers: 5 }, metric_populations: { action: { transactions: 9 }, transaction: { transactions: 63935, peak_tps: 83.8, script_only: { transactions: 31963, peak_tps: 41.9 } } } } as unknown as RunArchiveReport
    const headline = scriptOnlyHeadlineReport(withScriptOnly)
    expect(headline.metric_populations?.transaction).toEqual({ transactions: 31963, peak_tps: 41.9 })
    expect(headline.metric_populations?.action).toEqual({ transactions: 9 })
    expect(scriptTransactionCount(withScriptOnly)).toBe(31963)
    const without = { metric_populations: { transaction: { transactions: 3 } } } as unknown as RunArchiveReport
    expect(scriptOnlyHeadlineReport(without)).toBe(without)
    expect(scriptOnlyHeadlineReport(null)).toBeNull()
  })

  it('names the populations for the collapsed page only; the shared names stay as other surfaces read them', () => {
    expect(COLLAPSED_POPULATION_LABELS).toEqual({ action: 'Requests', transaction: 'Transactions', unknown: 'Unclassified legacy records' })
    expect(populationLabels).toEqual({ action: 'Requests / actions', transaction: 'Named transactions', unknown: 'Unclassified legacy records' })
  })

  it('shortens a long automatic name to its method and path tail', () => {
    expect(shortAutomaticName(AUTO)).toBe('POST …/Services_co')
    expect(shortAutomaticName('Checkout_GET_a')).toBe('Checkout_GET_a')
    expect(shortAutomaticName('A_really_long_transaction_name_without_any_method_in_it')).toBe('A_really_long_transaction_name_without_any_method_in_it')
  })
})
