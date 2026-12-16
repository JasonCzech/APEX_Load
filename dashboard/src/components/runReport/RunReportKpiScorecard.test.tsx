// @vitest-environment jsdom

import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, it, expect } from 'vitest'
import type { RunArchiveReport } from '../../types'
import RunReportKpiScorecard from './RunReportKpiScorecard'
import { buildReportKpis } from './runReportModel'
import { scriptOnlyHeadlineReport } from './transactionCollapseModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
describe('RunReportKpiScorecard', () => {
 it('tiles use script-only totals when transactions are collapsed', () => {
  // 63,935 recorded rows, of which 31,963 are script transactions (the rest automatic per-request rows).
  const report = {
   overview: { peak_active_vusers: 40 },
   metric_populations: { transaction: {
    transactions: 63935, errors: 20, error_pct: 0.03, avg_response_ms: 700, p95_ms: 1149, peak_tps: 83.8,
    script_only: { transactions: 31963, errors: 10, error_pct: 0.0313, avg_response_ms: 720, p95_ms: 1151, peak_tps: 41.9 },
   } },
  } as unknown as RunArchiveReport
  const html = renderToStaticMarkup(<RunReportKpiScorecard kpis={buildReportKpis(scriptOnlyHeadlineReport(report), [], {}, 'transaction')} />)
  expect(html).toContain(`${(41.9).toLocaleString(undefined, { minimumFractionDigits: 1, maximumFractionDigits: 1 })} /s`)
  expect(html).toContain(`${(1151).toLocaleString()} ms`)
  expect(html).not.toContain('83.8')
  // "All recorded rows": the population as recorded.
  expect(renderToStaticMarkup(<RunReportKpiScorecard kpis={buildReportKpis(report, [], {}, 'transaction')} />)).toContain('83.8')
 })

 it('does not draw a flat trend for unavailable interval evidence', () => {
  const html = renderToStaticMarkup(<RunReportKpiScorecard kpis={[{ id: 'p95', label: 'P95', value: '120 ms', tone: 'neutral', sparkline: [] }]} />)
  expect(html).toContain('120 ms')
  expect(html).not.toContain('svg')
  expect(html).not.toContain('sparkline-empty')
 })
 it('marks a percentile that is not exact', () => {
  const html = renderToStaticMarkup(<RunReportKpiScorecard kpis={[
   { id: 'p95', label: 'P95', value: '120 ms', tone: 'neutral', sparkline: [], percentileQuality: 'approximate' },
   { id: 'avgLatency', label: 'Avg', value: '90 ms', tone: 'neutral', sparkline: [] },
  ]} />)
  expect(html.match(/percentile-quality-mark/g)).toHaveLength(1)
  expect(html).toContain('within 0.5%')
 })

 it('toggles between Overall, By group, and By transaction while keeping the overall KPI tiles', async () => {
  const report = {
   overview: { peak_active_vusers: 40 },
   metric_populations: {
    transaction: { transactions: 120, errors: 3, error_pct: 2.5, avg_response_ms: 210, p95_ms: 480, p99_ms: 610, peak_tps: 20 },
   },
   group_breakdown: {
    transaction: {
     Checkout: { totals: { transactions: 80, errors: 2, error_pct: 2.5, avg_response_ms: 220, p95_ms: 500, p99_ms: 650, peak_tps: 14 }, items: {} },
    },
   },
   load_level_summaries: [{ group: 'Checkout', target_vusers: 25 }],
   by_transaction: {
    SubmitOrder: { transactions: 80, errors: 2, error_pct: 2.5, avg_response_ms: 220, p95_ms: 500, p99_ms: 650, peak_tps: 14, origin: 'script' },
   },
  } as unknown as RunArchiveReport
  const kpis = buildReportKpis(report, [], {}, 'transaction')
  const container = document.createElement('div')
  document.body.appendChild(container)
  const root = createRoot(container)
  const modes: string[] = []
  try {
   await act(async () => root.render(<RunReportKpiScorecard kpis={kpis} report={report} population="transaction" onModeChange={mode => modes.push(mode)} />))
   expect(container.querySelectorAll('.run-report-kpi')).toHaveLength(kpis.length)
   expect(container.querySelector('.run-report-kpi-breakdown-table')).toBeNull()

   const findBtn = (label: string) => [...container.querySelectorAll('button')].find(btn => btn.textContent === label)!
   await act(async () => findBtn('By group').click())
   expect(container.querySelectorAll('.run-report-kpi')).toHaveLength(kpis.length)
   expect(container.querySelector('table[aria-label="KPI scorecard breakdown by group"]')?.textContent).toContain('Checkout')
   expect(container.querySelector('table[aria-label="KPI scorecard breakdown by group"]')?.textContent).toContain('25')

   await act(async () => findBtn('By transaction').click())
   expect(container.querySelectorAll('.run-report-kpi')).toHaveLength(kpis.length)
   expect(container.querySelector('table[aria-label="KPI scorecard breakdown by transaction"]')?.textContent).toContain('SubmitOrder')

   await act(async () => findBtn('Overall').click())
   expect(container.querySelector('.run-report-kpi-breakdown-table')).toBeNull()
   expect(modes).toEqual(['group', 'transaction', 'overall'])
  } finally {
   await act(async () => root.unmount())
   container.remove()
  }
 })

 it('omits approximate marker when P95/P99 are undefined and shows dash for zero-count Avg (ms)', async () => {
  const report = {
   overview: { peak_active_vusers: 1 },
   metric_populations: { transaction: { transactions: 0, errors: 0, error_pct: 0, avg_response_ms: 0 } },
   by_transaction: {
    Idle: { transactions: 0, errors: 0, error_pct: 0, avg_response_ms: 0, percentile_quality: 'approximate' },
   },
  } as unknown as RunArchiveReport
  const kpis = buildReportKpis(report, [], {}, 'transaction')
  const container = document.createElement('div')
  document.body.appendChild(container)
  const root = createRoot(container)
  try {
   await act(async () => root.render(<RunReportKpiScorecard kpis={kpis} report={report} population="transaction" mode="transaction" />))
   const table = container.querySelector('table[aria-label="KPI scorecard breakdown by transaction"]')!
   expect(table.querySelector('.percentile-quality-mark')).toBeNull()
   expect(table.querySelector('tbody td')?.textContent).toBe('0')
   expect(table.querySelectorAll('tbody td')[1]?.textContent).toBe('—')
  } finally {
   await act(async () => root.unmount())
   container.remove()
  }
 })
})
