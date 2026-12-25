import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import { collapseTransactions } from '../transactionCollapseModel'
import { csiReport } from './__fixtures__/csi2611'
import { slaMarginBarShare, slaMarginRows, slaMarginText, transactionsWithoutSla } from './slaMarginModel'

describe('slaMarginRows', () => {
  it('derives one row per criterion of each script transaction, worst first', () => {
    const rows = slaMarginRows(csiReport, collapseTransactions(csiReport))
    expect(rows.map(row => [row.name, row.criterion, row.kind, row.pctOfLimit])).toEqual([
      ['CSI_Inquiry', 'latency', 'fail', 143.625],
      ['CSI_Update', 'latency', 'fail', 102.25],
      ['CSI_Inquiry', 'error_rate', 'pass', 20],
      ['CSI_Update', 'error_rate', 'pass', 0],
    ])
    expect(rows.map(slaMarginText)).toEqual(['44% over', '2% over', '80% under', '100% under'])
    expect(rows[0]).toMatchObject({ measured: 1149, limit: 800, unit: 'ms', measuredText: '1,149 ms', limitText: '800 ms' })
  })

  it('judges no time of a transaction that was not timed, and still judges its error rate', () => {
    const report = {
      manifest: { provenance: { goal_config: { max_error_pct: 1 } } },
      sla_rows: { 'Open list': { name: 'Open list', volume: 12, p95_ms: 480, sla_ms: 400, has_sla: true, error_pct: 0, result: 'Not timed', result_kind: 'not_timed', not_timed: 12, latency_not_timed: true } },
      transaction_response_time_sla_results: [
        { group: 'iPads', transaction: 'Open list', threshold_ms: 2000, total_count: 12, eligible_success_count: 0, excluded_error_count: 0, missed_count: 0, missed_pct: 0, met_pct: 0, required_met_pct: 95, status: 'not_evaluated' },
      ],
    } as unknown as RunArchiveReport
    expect(slaMarginRows(report, null).map(row => [row.criterion, row.kind, row.statusLabel, row.measured])).toEqual([
      ['error_rate', 'pass', 'Pass', 0],
      ['latency', 'not_timed', 'Not timed', null],
      ['response_time', 'not_timed', 'Not timed', null],
    ])
  })

  it('keeps every SLA row when nothing is collapsed', () => {
    const rows = slaMarginRows(csiReport, null).filter(row => row.criterion === 'latency')
    expect(rows.map(row => [row.name, row.kind])).toEqual([
      ['CSI_Inquiry', 'fail'], ['CSI_Update', 'fail'], ['InquireCollectionData_POST', 'warn'], ['UpdateCollectionData_POST', 'pass'],
    ])
  })

  it('adds share-within-threshold rules as floors and metric SLAs as their own criteria', () => {
    const report = {
      ...csiReport,
      manifest: { provenance: {} },
      transaction_response_time_sla_results: [
        { group: 'g1', transaction: 'CSI_Update', threshold_ms: 800, total_count: 900, eligible_success_count: 900, excluded_error_count: 0, missed_count: 90, missed_pct: 10, met_pct: 90, required_met_pct: 95, status: 'fail' },
        { group: 'g1', transaction: 'InquireCollectionData_POST', threshold_ms: 800, total_count: 1, eligible_success_count: 1, excluded_error_count: 0, missed_count: 0, missed_pct: 0, met_pct: 100, required_met_pct: 95, status: 'pass' },
      ],
      metric_sla_results: [
        { sla: { id: 'cpu', name: 'App CPU', family: 'monitor', metric: 'cpu', statistic: 'avg', comparator: 'lte', threshold: 80, unit: 'percent', severity: 'fail', provenance: 'scenario' }, status: 'fail', observed: 96, unit: 'percent' },
        { sla: { id: 'avail', name: 'Availability', family: 'monitor', metric: 'up', statistic: 'avg', comparator: 'gte', threshold: 99, unit: 'percent', severity: 'fail', provenance: 'scenario' }, status: 'pass', observed: 99.9, unit: 'percent' },
        { sla: { id: 'na', name: 'Queue depth', family: 'monitor', metric: 'q', statistic: 'avg', comparator: 'lte', threshold: 5, unit: '', severity: 'fail', provenance: 'scenario' }, status: 'not_applicable' },
      ],
    } as unknown as RunArchiveReport
    const rows = slaMarginRows(report, collapseTransactions(report))
    const floor = rows.find(row => row.criterion === 'response_time')
    expect(floor).toMatchObject({ name: 'CSI_Update', kind: 'fail', lowerBound: true, measured: 90, limit: 95, criterionLabel: '≥ 95% within 800 ms' })
    expect(slaMarginText(floor!)).toBe('5% below')
    // The automatic request's rule is out of scope once transactions are collapsed.
    expect(rows.some(row => row.name === 'InquireCollectionData_POST')).toBe(false)
    const cpu = rows.find(row => row.name === 'App CPU')
    expect(cpu).toMatchObject({ criterion: 'metric_sla', kind: 'fail', pctOfLimit: 120, measuredText: '96%', limitText: '80%' })
    const availability = rows.find(row => row.name === 'Availability')
    expect(availability).toMatchObject({ kind: 'pass', lowerBound: true })
    expect(slaMarginText(availability!)).toBe('1% above')
    expect(rows.some(row => row.name === 'Queue depth')).toBe(false)
  })

  it('reads a row with no samples as not observed, with no bar', () => {
    const report = { ...csiReport, sla_rows: { ...csiReport.sla_rows, CSI_Update: { ...csiReport.sla_rows!.CSI_Update, volume: 0, result_kind: 'not_observed' } } } as RunArchiveReport
    const row = slaMarginRows(report, collapseTransactions(report)).find(item => item.name === 'CSI_Update' && item.criterion === 'latency')
    expect(row).toMatchObject({ kind: 'not_observed', pctOfLimit: null, measured: null })
    expect(slaMarginText(row!)).toBe('Not observed')
  })

  it('lists the transactions no criterion judged', () => {
    const report = {
      ...csiReport,
      manifest: { provenance: {} },
      sla_rows: { ...csiReport.sla_rows, CSI_Update: { ...csiReport.sla_rows!.CSI_Update, has_sla: false, sla_ms: undefined, result_kind: 'no_sla' } },
    } as unknown as RunArchiveReport
    const collapsed = collapseTransactions(report)
    const rows = slaMarginRows(report, collapsed)
    expect(rows.map(row => row.name)).toEqual(['CSI_Inquiry'])
    expect(transactionsWithoutSla(report, collapsed, rows)).toEqual(['CSI_Update'])
  })

  it('reads an older archive whose SLA rows are keyed by action, with no origins to collapse by', () => {
    // No metric_populations: the server keys sla_rows by by_action, and by_transaction names differ.
    const report = {
      manifest: { provenance: { goal_config: { p95_latency_ms: 800 } } },
      by_transaction: { 'Checkout flow': { transactions: 10, error_pct: 0, p95_ms: 900 } },
      sla_rows: { POST_checkout: { name: 'POST_checkout', volume: 10, p95_ms: 900, sla_ms: 800, has_sla: true, error_pct: 0, result: 'Fail', result_kind: 'fail' } },
    } as unknown as RunArchiveReport
    const collapsed = collapseTransactions(report)
    expect(collapsed.basis).toBe('none')
    const rows = slaMarginRows(report, collapsed)
    expect(rows.map(row => [row.name, row.kind])).toEqual([['POST_checkout', 'fail']])
    expect(transactionsWithoutSla(report, collapsed, rows)).toEqual([])
  })

  it('labels a missed warning-only metric SLA as such, and a latency near miss with its percentage', () => {
    const report = {
      ...csiReport,
      sla_rows: { ...csiReport.sla_rows, CSI_Update: { ...csiReport.sla_rows!.CSI_Update, p95_ms: 760, limit_pct: 95, result_kind: 'warn' } },
      metric_sla_results: [{ sla: { id: 'w', name: 'GC pause', family: 'monitor', metric: 'gc', statistic: 'max', comparator: 'lte', threshold: 100, unit: 'ms', severity: 'warning', provenance: 'scenario' }, status: 'warning', observed: 130, unit: 'ms' }],
    } as unknown as RunArchiveReport
    const rows = slaMarginRows(report, collapseTransactions(report))
    expect(rows.find(row => row.name === 'GC pause')).toMatchObject({ kind: 'warn', statusLabel: 'Missed — warning only' })
    expect(rows.find(row => row.name === 'CSI_Update' && row.criterion === 'latency')).toMatchObject({ kind: 'warn', statusLabel: 'Pass — near limit (95%)' })
  })

  it('fails latency on the P95 itself, not on the rounded percentage', () => {
    // 800.4 ms over an 800 ms limit rounds to 100.0%, and still fails.
    const report = { ...csiReport, sla_rows: { ...csiReport.sla_rows, CSI_Update: { ...csiReport.sla_rows!.CSI_Update, p95_ms: 800.4, limit_pct: 100 } } } as RunArchiveReport
    const row = slaMarginRows(report, collapseTransactions(report)).find(row => row.name === 'CSI_Update' && row.criterion === 'latency')
    expect(row?.kind).toBe('fail')
    expect(row && slaMarginText(row)).toBe('<1% over')
  })

  it('matches share rules to transactions ignoring case and spaces, and names the group when there are several', () => {
    const rule = (group: string, transaction: string, met: number) => ({ group, transaction, threshold_ms: 800, total_count: 10, eligible_success_count: 10, excluded_error_count: 0, missed_count: 0, missed_pct: 100 - met, met_pct: met, required_met_pct: 95, status: met >= 95 ? 'pass' : 'fail' })
    const report = { ...csiReport, manifest: { provenance: {} }, transaction_response_time_sla_results: [rule('east', ' csi_update ', 99), rule('west', 'CSI_Update', 90)] } as unknown as RunArchiveReport
    const rows = slaMarginRows(report, collapseTransactions(report)).filter(row => row.criterion === 'response_time')
    expect(rows.map(row => [row.name, row.measuredText, row.limitText])).toEqual([['CSI_Update (west)', '90%', '95%'], ['csi_update (east)', '99%', '95%']])
  })

  it('reads a floor with nothing met as all the way below, and a zero floor as met', () => {
    expect(slaMarginText({ lowerBound: true, measured: 0, limit: 95, pctOfLimit: Number.POSITIVE_INFINITY })).toBe('100% below')
    expect(slaMarginText({ lowerBound: true, measured: 0, limit: 0, pctOfLimit: 0 })).toBe('meets a zero floor')
  })

  it('returns nothing without a report', () => {
    expect(slaMarginRows(null)).toEqual([])
  })
})

describe('slaMarginBarShare', () => {
  it('caps the scale at 200% and marks the break', () => {
    expect(slaMarginBarShare(100)).toEqual({ share: 0.5, broken: false })
    expect(slaMarginBarShare(350)).toEqual({ share: 1, broken: true })
    expect(slaMarginBarShare(Number.POSITIVE_INFINITY)).toEqual({ share: 1, broken: true })
    expect(slaMarginBarShare(null)).toEqual({ share: 0, broken: false })
  })
})
