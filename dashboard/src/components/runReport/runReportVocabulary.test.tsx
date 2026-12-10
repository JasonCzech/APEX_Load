// @vitest-environment jsdom

import { act, useState } from 'react'
import type { ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { MetricsHistoryPoint, RunArchiveReport } from '../../types'
import { transactionChartSeriesKey } from '../transactionChartSeries'
import { formatMetric, metricLabel } from './metricVocabulary'
import type { ReportViewState } from './reportViewState'
import RunReportGroupBreakdown from './RunReportGroupBreakdown'
import RunReportKpiScorecard from './RunReportKpiScorecard'
import RunReportFiltersPanel from './RunReportFiltersPanel'
import RunItemScopeDialog from './RunItemScopeDialog'
import { buildCompactVUserHeatmapModel } from './runReportScopeModel'
import { buildReportKpis } from './runReportModel'
import SynchronizedTimeline from './SynchronizedTimeline'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

vi.mock('recharts', () => {
  const Mock = ({ children }: { children?: ReactNode }) => <g>{children}</g>
  return {
    Area: Mock, CartesianGrid: Mock, Line: Mock, ReferenceArea: Mock, ReferenceLine: Mock, Tooltip: Mock, XAxis: Mock, YAxis: Mock,
    ComposedChart: ({ children }: { children?: ReactNode }) => <svg>{children}</svg>,
    ResponsiveContainer: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
  }
})

// Spellings the page used for the eight shared quantities before it had one
// vocabulary. None of these is a phrase the page has another use for.
const RETIRED_PHRASES = [
  'Peak TPS', 'TPS delivered', 'Rate (/s)', 'TPS (/s)', 'Actual TPS', 'Throughput (TPS)', 'elapsed-run average', 'Target TPS',
  'Avg latency', 'P95 latency', 'P99 latency', 'Avg (ms)', 'Response Time', 'Average response time',
  'Error Rate', 'Active VUsers', 'Total tx', 'Transaction SLA scoreboard', 'SLA scorecard', 'Load, resources',
]
// Words the page no longer uses for those quantities anywhere: not in a label,
// a sentence, a control's name or a tooltip.
const RETIRED_WORDS = [/\bTPS\b/, /\bART\b/, /\blatenc(y|ies)\b/i]
// Words that were whole labels for those quantities. They stay legal inside a
// sentence or a longer label ("Transactions" on the timeline's scope button).
const RETIRED_LABELS = ['Average', 'Avg', 'P50', 'P90', 'P95', 'P99', 'Volume', 'Transactions', 'Samples', 'Records', 'Load', 'Rate', 'Throughput (TPS)']

// Everything a reader or a screen reader is given: the text, and the names and
// tooltips controls carry in attributes.
function pageText(root: Element): string[] {
  const attributes = Array.from(root.querySelectorAll('*')).flatMap(element => ['aria-label', 'title', 'placeholder', 'alt'].map(name => element.getAttribute(name) || ''))
  return [root.textContent || '', ...attributes].filter(Boolean)
}

// What names a metric: tiles, facts, column and row headers, card and lane
// titles, series, catalog entries and options.
function metricLabels(root: Element): string[] {
  const named = Array.from(root.querySelectorAll('.run-report-kpi-top p, dt, th, h2, h3, legend, option, .run-report-lane-label strong, .run-report-timeline-legend span, .run-report-timeline-option > span'))
    .map(node => (node.textContent || '').trim())
  return [...named, ...Array.from(root.querySelectorAll('[aria-label]')).map(node => node.getAttribute('aria-label') || '')]
}

/** Every retired spelling the rendered page still shows, as "where: what". */
function retiredSpellings(root: Element): string[] {
  const found: string[] = []
  for (const text of pageText(root)) {
    for (const phrase of RETIRED_PHRASES) if (text.includes(phrase)) found.push(`text: ${phrase}`)
    for (const word of RETIRED_WORDS) if (word.test(text)) found.push(`text: ${word.source}`)
  }
  for (const label of metricLabels(root)) if (RETIRED_LABELS.includes(label)) found.push(`label: ${label}`)
  return Array.from(new Set(found))
}

const stats = (transactions: number, rate: number) => ({
  transactions, errors: 12, error_pct: 0.02, avg_response_ms: 512.4, p50_ms: 420, p90_ms: 642, p95_ms: 817, p99_ms: 1147, max_response_ms: 2100.5,
  average_rate_per_second: rate, percentile_quality: 'approximate',
})

const report = {
  overview: { peak_active_vusers: 20, transactions: 63935 },
  metric_populations: { transaction: { ...stats(63935, 35.52), peak_tps: 83.84 } },
  group_breakdown: { transaction: { Buyers: { totals: stats(63935, 35.52), items: { Checkout: stats(31972, 17.76), Search: stats(31963, 17.76) } } } },
  load_level_summaries: [
    { group: '__total__', name: 'Stage 1', stage_index: 0, target_vusers: 1500, observed_duration_seconds: 300, requests: 31972, errors: 3, error_rate_pct: 0.0094, throughput: 59.14, p50_ms: 42.25, p90_ms: 640.4, p95_ms: 817, p99_ms: 1147, percentile_quality: 'exact' },
  ],
  completeness: { score_pct: 98 },
} as unknown as RunArchiveReport

const goalReport = {
  ...report,
  overview: { peak_active_vusers: 20, goal_attainment: { windows: 12, over_windows: 6, under_windows: 0, achieved_average_tps: 24.5, target_average_tps: 20, tolerance_pct: 10, window_seconds: 10 } },
} as unknown as RunArchiveReport

const history: MetricsHistoryPoint[] = [0, 1, 2].map(second => ({
  time: `00:0${second}`,
  timestampMs: Date.parse('2026-05-12T20:00:00Z') + second * 1000,
  vusers: 20, tps: 59.1, targetTps: 50, avgMs: 512, errorPct: 0.02, p50: 420, p90: 642, p95: 817, p99: 1147,
  [transactionChartSeriesKey('Checkout', 'tps')]: 30,
  [transactionChartSeriesKey('Checkout', 'avgMs')]: 480,
  [transactionChartSeriesKey('Checkout', 'errorPct')]: 0,
}))

describe('Run Results vocabulary on the page', () => {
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

  const labels = (selector: string) => Array.from(container.querySelectorAll(selector)).map(node => (node.textContent || '').trim())
  const expectNoRetiredSpelling = () => {
    expect(metricLabels(container).length).toBeGreaterThan(0)
    expect(retiredSpellings(container)).toEqual([])
  }
  const button = (text: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(item => item.textContent?.startsWith(text))!
  // A cell's number, without the mark that says a percentile is approximate.
  const cells = (selector: string) => Array.from(container.querySelectorAll(selector)).map(cell => {
    const copy = cell.cloneNode(true) as HTMLElement
    copy.querySelectorAll('.percentile-quality-mark').forEach(mark => mark.remove())
    return (copy.textContent || '').trim()
  })

  it('catches a retired spelling wherever the page puts it', async () => {
    await act(async () => root.render(<section>
      <h2>Load</h2>
      <p>Peak TPS was 83.8 while the run's latency held.</p>
      <table><thead><tr><th scope="col">P95</th><th scope="col">Avg (ms)</th><th>Transactions</th></tr></thead></table>
      <button type="button" aria-label="Sort by Avg latency">Sort</button>
      <span title="Response Time">i</span>
      <input type="search" placeholder="Filter by ART" />
      <select><option>Average</option></select>
      <p>Filter throughput. Load, resources, and diagnostics remain whole-run context.</p>
    </section>))
    expect(retiredSpellings(container).sort()).toEqual([
      'label: Average', 'label: Load', 'label: P95', 'label: Transactions',
      'text: Avg (ms)', 'text: Avg latency', 'text: Load, resources', 'text: Peak TPS', 'text: Response Time',
      'text: \\bART\\b', 'text: \\bTPS\\b', 'text: \\blatenc(y|ies)\\b',
    ].sort())
    // The words stay legal where they are not the metric's name.
    await act(async () => root.render(<section>
      <button type="button">Transactions <span>Whole run</span></button>
      <p>Average of the samples in each load stage; the P95 is marked when approximate.</p>
      <th scope="col">P95 (ms)</th>
    </section>))
    expect(retiredSpellings(container)).toEqual([])
  })

  it('labels the KPI tiles from the vocabulary', () => {
    const kpis = buildReportKpis(report, history, {}, 'transaction')
    expect(kpis.map(kpi => kpi.label)).toEqual([
      metricLabel('avgResponseTime', 'tile'), metricLabel('p95', 'tile'), metricLabel('p99', 'tile'),
      metricLabel('errorRate', 'tile'), metricLabel('throughputPeak', 'tile'), metricLabel('vusersPeak', 'tile'),
    ])
    expect(kpis.map(kpi => kpi.value)).toEqual([
      formatMetric('avgResponseTime', 512.4), formatMetric('p95', 817), formatMetric('p99', 1147),
      formatMetric('errorRate', 0.02), formatMetric('throughputPeak', 83.84), formatMetric('vusersPeak', 20),
    ])
    // A goal run leads with throughput against its target, in the same words and unit.
    const goal = buildReportKpis(goalReport, history, {}, 'transaction')[4]
    expect(goal.label).toBe(`${metricLabel('throughput', 'tile')} / target`)
    expect(metricLabel('throughputTarget', 'sentence')).toBe('throughput target')
    expect(goal.value).toBe(`${formatMetric('throughput', 24.5, false)} / ${formatMetric('throughputTarget', 20)}`)
    expect(goal.delta).toBe('6 of 12 10-second windows over target')
    // No throughput figure reads as a rate of nothing.
    expect(buildReportKpis(null, [])[4].value).toBe(formatMetric('throughputPeak', undefined))
  })

  it('renders the Summary without a retired spelling', async () => {
    const kpis = buildReportKpis(report, history, {}, 'transaction')
    await act(async () => root.render(<>
      <RunReportKpiScorecard kpis={kpis} />
      <RunReportGroupBreakdown report={report} population="transaction" kpis={kpis} loadLevels={report.load_level_summaries} />
    </>))
    expect(labels('.run-report-kpi-top p')).toEqual(['Avg response time', 'P95 response time', 'P99 response time', 'Error rate', 'Peak throughput', 'Peak VUsers'])
    // Evidence coverage is the header's Confidence chip, not a run fact.
    expect(labels('.run-report-group-breakdown-facts dt')).toEqual(['Peak throughput', 'Peak VUsers'])
    expect(labels('.run-report-group-breakdown-table th[scope="col"]')).toEqual([
      'Group / transaction', 'Count', 'Errors', 'Error rate (%)', 'Avg response time (ms)', 'P90 (ms)', 'P95 (ms)', 'Max (ms)', 'Run average throughput (/s)',
    ])
    // Each cell is rounded by its metric's rule and leaves the unit to its header.
    const wholeRun = cells('.run-report-group-breakdown-overall td')
    expect(wholeRun[0]).toBe(formatMetric('count', 63935))
    expect(wholeRun[2]).toBe(formatMetric('errorRate', 0.02, false))
    expect(wholeRun[3]).toBe(formatMetric('avgResponseTime', 512.4, false))
    expect(wholeRun[4]).toBe(formatMetric('p90', 642, false))
    expect(wholeRun[5]).toBe(formatMetric('p95', 817, false))
    expect(wholeRun[7]).toBe(formatMetric('throughputAverage', 35.52, false))
    expect(wholeRun.join(' ')).not.toMatch(/%|\bms\b|\/s/)
    expectNoRetiredSpelling()

    await act(async () => button('By load stage').click())
    expect(labels('.run-report-stage-table th[scope="col"]')).toEqual([
      'Group', 'Stage', 'VUsers', 'Observed', 'Requests', 'Errors', 'Error rate (%)', 'Throughput (/s)', 'P50 (ms)', 'P90 (ms)', 'P95 (ms)', 'P99 (ms)',
    ])
    const stage = cells('.run-report-stage-table tbody td')
    expect(stage[1]).toBe(formatMetric('vusers', 1500))
    expect(stage[5]).toBe(`<${formatMetric('errorRate', 0.01, false)}`)
    expect(stage[6]).toBe(formatMetric('throughput', 59.14, false))
    expect(stage[7]).toBe(formatMetric('p50', 42.25, false))
    expect(stage[8]).toBe(formatMetric('p90', 640.4, false))
    expectNoRetiredSpelling()
  })

  it('renders the Workload timeline and tiles without a retired spelling', async () => {
    const kpis = buildReportKpis(goalReport, history, {}, 'transaction')
    await act(async () => root.render(<>
      <RunReportKpiScorecard kpis={kpis} />
      <SynchronizedTimeline startedAt="2026-05-12T20:00:00Z" data={history} goalConfig={{ p95_latency_ms: 900, max_error_pct: 1 }} />
    </>))
    expect(labels('.run-report-kpi-top p')).toContain('Throughput / target')
    expect(labels('.run-report-lane-label strong')).toEqual(['VUsers', 'Throughput', 'Response time', 'Error rate'])
    expect(labels('.run-report-lane-label span')).toEqual(['VUsers · Whole run', '/s · Whole run', 'ms · Whole run', '% · Whole run'])
    expect(labels('.run-report-timeline-legend span')).toEqual(['VUsers', 'Throughput', 'Throughput target', 'Avg response time', 'P95 response time', 'Error rate'])
    expectNoRetiredSpelling()

    // The graph catalog names every percentile lane the same way.
    await act(async () => button('Graphs').click())
    const catalog = Array.from(container.querySelectorAll('input[type="checkbox"][aria-label]')).map(input => input.getAttribute('aria-label'))
    expect(catalog.slice(0, 9)).toEqual(['VUsers', 'Throughput', 'Response time', 'Error rate', 'SLA Misses', 'P50 response time', 'P90 response time', 'P95 response time', 'P99 response time'])
    for (const lane of ['P50 response time', 'P90 response time', 'P99 response time']) {
      await act(async () => container.querySelector<HTMLInputElement>(`input[aria-label="${lane}"]`)!.click())
    }
    await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="P99 response time"]')!.click())
    await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="P95 response time"]')!.click())
    expect(labels('.run-report-lane-label strong')).toEqual(['VUsers', 'Throughput', 'Response time', 'Error rate', 'P50 response time', 'P90 response time'])
    expectNoRetiredSpelling()

    // The transaction scope's own sentences, and its status once a transaction is chosen.
    await act(async () => button('Transactions').click())
    await act(async () => {
      const select = container.querySelector<HTMLSelectElement>('.run-report-timeline-picker select')!
      select.value = 'selected'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => container.querySelector<HTMLInputElement>('[aria-label="Transaction selection"] input')!.click())
    expect(container.querySelector('.run-report-timeline-picker')?.textContent).toContain('VUsers, resources, and diagnostics remain whole-run context.')
    expect(container.querySelector('.run-report-timeline-scope')?.textContent).toBe('Showing only: Checkout. VUsers, resources, and diagnostics show the whole run.')
    expectNoRetiredSpelling()
  })

  it('keeps results by load stage in the view state when the page supplies one', async () => {
    const changes: ReportViewState[] = []
    function Held() {
      const [view, setView] = useState<ReportViewState>({ graphs: ['p99'], stage: true })
      return <RunReportGroupBreakdown report={report} population="transaction" kpis={[]} loadLevels={report.load_level_summaries} viewState={view} onViewStateChange={change => { changes.push(change); setView(current => ({ ...current, ...change })) }} />
    }
    await act(async () => root.render(<Held />))
    // The view state opens on the stages, and reports nothing for doing so.
    expect(container.querySelector('.run-report-stage-table')).not.toBeNull()
    expect(changes).toEqual([])
    await act(async () => button('By group').click())
    expect(container.querySelector('.run-report-group-breakdown-table')).not.toBeNull()
    // It reports its own key and no other; the default is the key's absence.
    expect(changes).toStrictEqual([{ stage: undefined }])
    await act(async () => button('By load stage').click())
    expect(changes[1]).toStrictEqual({ stage: true })
    expect(container.querySelector('.run-report-stage-table')).not.toBeNull()
  })

  it('holds the load-stage choice itself without a view state, and still reports it', async () => {
    const onChange = vi.fn()
    await act(async () => root.render(<RunReportGroupBreakdown report={report} population="transaction" kpis={[]} loadLevels={report.load_level_summaries} onViewStateChange={onChange} />))
    expect(container.querySelector('.run-report-group-breakdown-table')).not.toBeNull()
    await act(async () => button('By load stage').click())
    expect(container.querySelector('.run-report-stage-table')).not.toBeNull()
    expect(onChange.mock.lastCall).toStrictEqual([{ stage: true }])
    await act(async () => button('By group').click())
    expect(container.querySelector('.run-report-group-breakdown-table')).not.toBeNull()
    expect(onChange.mock.lastCall).toStrictEqual([{ stage: undefined }])
  })

  it('renders right-rail filter cards and item scope dialog without retired vocabulary', async () => {
    const items = [
      { name: 'Checkout', displayName: 'Checkout', origin: 'script' as const, hasTimelineSeries: true, groups: ['Buyers'], count: 120, errors: 0, errorPct: 0, avgMs: 480, p95Ms: 810, slaStatus: 'pass' as const },
      { name: 'Search', displayName: 'Search', origin: 'script' as const, hasTimelineSeries: true, groups: ['Buyers'], count: 90, errors: 1, errorPct: 1.1, avgMs: 220, p95Ms: 410, slaStatus: 'fail' as const },
    ]
    const heatmap = buildCompactVUserHeatmapModel(history)
    await act(async () => root.render(<>
      <RunReportFiltersPanel
        population="transaction"
        populationOptions={[{ value: 'transaction', label: 'Transactions', description: 'Named script transactions', count: 2 }]}
        catalogItems={items}
        selectedNames={[]}
        onSelectedNamesChange={() => undefined}
        timelineData={history}
        startedAt="2026-05-12T20:00:00Z"
        startIndex={0}
        endIndex={history.length - 1}
        onTimeWindowChange={() => undefined}
        vuserHeatmap={heatmap}
        selectionGroups={{ groups: [], isSubset: false, totalGroups: 1, allKnownGroups: ['Buyers'] }}
        onVUsersChange={() => undefined}
        activeFilterCount={0}
        onResetAll={() => undefined}
      />
      <RunItemScopeDialog
        open
        population="transaction"
        items={items}
        selectedNames={[]}
        onApply={() => undefined}
        onClose={() => undefined}
      />
    </>))
    expectNoRetiredSpelling()
  })
})
