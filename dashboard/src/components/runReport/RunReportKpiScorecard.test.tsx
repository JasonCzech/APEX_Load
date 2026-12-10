import { renderToStaticMarkup } from 'react-dom/server'
import { describe, it, expect } from 'vitest'
import type { RunArchiveReport } from '../../types'
import RunReportKpiScorecard from './RunReportKpiScorecard'
import { buildReportKpis } from './runReportModel'
import { scriptOnlyHeadlineReport } from './transactionCollapseModel'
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
})
