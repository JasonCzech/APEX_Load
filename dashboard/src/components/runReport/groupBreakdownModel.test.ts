import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../types'
import { groupBreakdown } from './groupBreakdownModel'

describe('groupBreakdown', () => {
  it('orders groups by name with ungrouped records last', () => {
    const report = { group_breakdown: { transaction: {
      '': { totals: { transactions: 1 }, items: { Orphan: { transactions: 1 } } },
      'Group 10': { totals: { transactions: 1 }, items: { b: { transactions: 1 } } },
      'Group 2': { totals: { transactions: 2 }, items: { z: { transactions: 1 }, a: { transactions: 1 } } },
    } } } as unknown as RunArchiveReport
    const result = groupBreakdown(report, 'transaction')
    expect(result.ungrouped).toBe(false)
    expect(result.groups.map(group => group.name)).toEqual(['Group 2', 'Group 10', ''])
    expect(result.groups[0].items.map(item => item.name)).toEqual(['a', 'z'])
  })

  it('lists an older report\'s names under one whole-run section', () => {
    const report = { metric_populations: { transaction: { transactions: 2 } }, by_transaction: { Login: { transactions: 2 } } } as unknown as RunArchiveReport
    const result = groupBreakdown(report, 'transaction')
    expect(result.ungrouped).toBe(true)
    expect(result.groups).toEqual([{ name: '', items: [{ name: 'Login', stats: { transactions: 2 } }] }])
    expect(result.hiddenAutomatic).toBe(0)
    expect(result.overall?.transactions).toBe(2)
  })

  it('collapses transactions: automatic rows out, the wrapped request nested, script-only whole run', () => {
    const report = {
      metric_populations: { transaction: { transactions: 4, script_only: { transactions: 2 } } },
      by_transaction: { Login: { transactions: 2, origin: 'script' }, Login_POST_x: { transactions: 2, origin: 'auto_request' } },
      group_breakdown: { transaction: { G: { totals: { transactions: 4 }, items: { Login: { transactions: 2 }, Login_POST_x: { transactions: 2, p95_ms: 9 } } } } },
    } as unknown as RunArchiveReport
    const collapse = { rows: [{ name: 'Login', stats: { transactions: 2 }, origin: 'script' as const, nested: { name: 'Login_POST_x', stats: { transactions: 2 } } }], hiddenAutomatic: ['Login_POST_x'], other: [], basis: 'anatomy' as const }
    const result = groupBreakdown(report, 'transaction', collapse as never)
    expect(result.overall?.transactions).toBe(2)
    expect(result.hiddenAutomatic).toBe(1)
    expect(result.otherRequests).toEqual([])
    expect(result.groups[0].items).toEqual([{ name: 'Login', stats: { transactions: 2 }, nested: { name: 'Login_POST_x', stats: { transactions: 2, p95_ms: 9 } } }])
    // Group totals stay as recorded.
    expect(result.groups[0].totals?.transactions).toBe(4)
    // Requests, and "All recorded rows" (no collapse), are as recorded.
    expect(groupBreakdown(report, 'transaction').groups[0].items.map(item => item.name)).toEqual(['Login', 'Login_POST_x'])
    expect(groupBreakdown(report, 'action', collapse as never).hiddenAutomatic).toBe(0)
  })

  it('lists automatic rows that are not nested under Other requests, with their group', () => {
    const report = {
      metric_populations: { transaction: { transactions: 9, script_only: { transactions: 2 } } },
      group_breakdown: { transaction: {
        // In this group the request is also sent outside Login: its count is not Login's, so it is not nested here.
        A: { totals: { transactions: 6 }, items: { Login: { transactions: 2 }, Login_POST_x: { transactions: 4 } } },
        B: { totals: { transactions: 3 }, items: { Search_GET_y: { transactions: 3 } } },
      } },
    } as unknown as RunArchiveReport
    const collapse = {
      rows: [{ name: 'Login', stats: { transactions: 2 }, origin: 'script' as const, nested: { name: 'Login_POST_x', stats: { transactions: 2 } } }],
      hiddenAutomatic: ['Login_POST_x'],
      other: [{ name: 'Search_GET_y', stats: { transactions: 3 }, origin: 'auto_request' as const }],
      basis: 'anatomy' as const,
    }
    const result = groupBreakdown(report, 'transaction', collapse as never)
    expect(result.groups.map(group => group.items.map(item => item.name))).toEqual([['Login'], []])
    expect(result.groups[0].items[0].nested).toBeUndefined()
    expect(result.otherRequests.map(item => [item.group, item.name])).toEqual([['A', 'Login_POST_x'], ['B', 'Search_GET_y']])
    expect(result.hiddenAutomatic).toBe(0)
  })

  it('uses the mixed overview for a report from before metric populations', () => {
    const report = { overview: { transactions: 7, errors: 1 }, by_action: { Login: { transactions: 7 } } } as unknown as RunArchiveReport
    const result = groupBreakdown(report, 'unknown')
    expect(result.overall?.transactions).toBe(7)
    expect(result.groups[0].items.map(item => item.name)).toEqual(['Login'])
  })
})
