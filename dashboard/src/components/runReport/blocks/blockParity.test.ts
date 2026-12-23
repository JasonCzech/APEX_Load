import { describe, expect, it } from 'vitest'

import type { IntervalSummaryRecord, RunArchiveReport } from '../../../types'
import { mapArchiveSummarySamples } from '../../testExecutionArchiveChartModel'
import { deviceLanes } from '../../deviceExperience/deviceLaneModel'
import { deriveSlaMissPercentages } from '../../transactionChartSeries'
import fixture from '../__fixtures__/parityReport.json'
import variants from '../__fixtures__/parityVariants.json'
import { sustainedBreachWindows } from '../charts/runShapeModel'
import { defaultReportPopulation, populationLabels, reportPopulationActions } from '../reportPresentation'
import { buildBreachWindows, buildReportKpis, markLostIntervals, mergeTimelineHistory, reportKpiKey, slaRowsForReport } from '../runReportModel'
import { populationTimelineHistory, timelineCountBasis } from '../timelinePopulationModel'
import { collapseTransactions, COLLAPSED_POPULATION_LABELS } from '../transactionCollapseModel'
import { snapshotKpiScorecard } from './kpiScorecard'
import { loadImpactBlock, loadImpactTable } from './loadImpact'
import { REPORT_BLOCK_REGISTRY } from './registry'
import { slaScoreboardTable } from './slaScoreboard'
import type { BlockContext, CardBlockId, SnapshotFact, SnapshotTable } from './types'

/**
 * EX5.5: each compared card's snapshot for the shared parity fixtures, as the
 * controller's TestCardSnapshotsMatchSectionCSV reads it
 * (pkg/api/report_parity_test.go). The Go test compares the cards with the
 * rows their fallback sections write to CSV for the same fixtures, and the
 * run-shape strip's sustained periods (and the timeline's raw windows) with
 * the report's breach_windows. This test fails when the committed golden is
 * stale. Regenerate it with
 * `UPDATE_BLOCK_PARITY=1 npx vitest run src/components/runReport/blocks/blockParity.test.ts`.
 */

const GOLDEN_URL = new URL('../__fixtures__/blockParity.golden.json', import.meta.url)

interface ParityTable {
  caption?: string
  columns: string[]
  rows: string[][]
}

interface ParitySnapshot {
  population: string
  facts?: SnapshotFact[]
  columns?: string[]
  rows?: string[][]
  /** Every table of the snapshot, for the cards compared table by table. */
  tables?: ParityTable[]
  metric?: string
  sustained?: [number, number][]
  raw?: [number, number][]
}

interface ParityGolden {
  registered: string[]
  cases: Record<string, Record<string, ParitySnapshot>>
}

type ParityReport = RunArchiveReport & { interval_summaries?: IntervalSummaryRecord[] }

const CASES: Record<string, ParityReport> = {
  main: fixture as unknown as ParityReport,
  ...(variants as unknown as Record<string, ParityReport>),
}

/**
 * The cards compared table by table with their fallback sections' CSV, each
 * in the view the comparison reads (the scalability curve as its table).
 * Each is captured in every case where the page offers it.
 */
const TABULAR_CARDS: ReadonlyArray<[CardBlockId, object]> = [
  ['card.targets', {}],
  ['card.error_patterns', {}],
  ['card.resource_peaks', {}],
  ['card.network_phases', {}],
  ['card.soap_breakdown', {}],
  ['card.sla_margin', {}],
  ['card.scalability', { mode: 'table' }],
  ['card.group_breakdown', {}],
  ['card.device_experience', {}],
]

/** The page's context for a report on its default view (collapsed Transactions when it can). */
function pageContext(report: ParityReport): BlockContext & { collapsing: boolean } {
  const collapse = collapseTransactions(report)
  const collapsing = collapse.basis !== 'none' && report.metric_populations?.transaction?.script_only !== undefined
  const population = defaultReportPopulation(report)
  const transactionsCollapsed = collapsing && population === 'transaction'
  // The history as recorded (every transaction row), as the page's recordedTimelineHistory.
  const recordedHistory = report.interval_summaries
    ? deriveSlaMissPercentages(mergeTimelineHistory(mapArchiveSummarySamples(report.interval_summaries), []))
    : []
  return {
    chartCollapse: collapsing ? collapse : undefined,
    recordedHistory,
    testId: 'parity-run',
    report,
    history: [],
    kpis: buildReportKpis(report, [], {}, population, [], reportKpiKey(population, transactionsCollapsed)),
    population,
    populationLabel: collapsing ? COLLAPSED_POPULATION_LABELS[population] : populationLabels[population],
    exportPopulation: transactionsCollapsed ? 'script' : population,
    timeZone: 'UTC',
    scoreboard: { rows: slaRowsForReport(report), actionsStats: reportPopulationActions(report, population), collapse: transactionsCollapsed ? collapse : undefined },
    collapsing: transactionsCollapsed,
  }
}

/** The windows the page's strip and timeline find in the interval summaries, as the page prepares them. */
function runShapeSnapshot(report: ParityReport, ctx: ReturnType<typeof pageContext>): ParitySnapshot | undefined {
  const goal = report.manifest?.provenance?.goal_config
  if (!report.interval_summaries || !goal) return undefined
  const marked = markLostIntervals(mapArchiveSummarySamples(report.interval_summaries), false)
  const basis = timelineCountBasis(ctx.population, ctx.collapsing, marked)
  const scriptNames = ctx.scoreboard.collapse?.rows.map(row => row.name) ?? []
  const history = populationTimelineHistory(marked, basis, scriptNames)
  const p95 = typeof goal.p95_latency_ms === 'number' && goal.p95_latency_ms > 0 ? goal.p95_latency_ms : undefined
  const maxError = typeof goal.max_error_pct === 'number' ? goal.max_error_pct : undefined
  const metric = p95 !== undefined ? 'p95' : 'errorPct'
  const limit = p95 ?? maxError
  if (limit === undefined) return undefined
  return {
    population: ctx.exportPopulation ?? ctx.population,
    metric: metric === 'p95' ? 'p95' : 'error_pct',
    sustained: sustainedBreachWindows(history, metric, limit).map(window => [window.start, window.end]),
    raw: buildBreachWindows(history, p95, maxError, point => point.timestampMs!).map(window => [window.start, window.end]),
  }
}

function parityTable(table: SnapshotTable): ParityTable {
  return { ...(table.caption ? { caption: table.caption } : {}), columns: table.columns.map(column => column.label), rows: table.rows }
}

async function paritySnapshots(): Promise<ParityGolden> {
  const cases: ParityGolden['cases'] = {}
  for (const [name, report] of Object.entries(CASES)) {
    const ctx = pageContext(report)
    const population = ctx.exportPopulation ?? ctx.population
    const kpi = await snapshotKpiScorecard(ctx)
    const { table } = slaScoreboardTable(ctx, {})
    const cards: Record<string, ParitySnapshot> = {
      'card.kpi_scorecard': { population, facts: kpi.facts },
      'card.sla_scoreboard': { population, columns: table?.columns.map(column => column.label), rows: table?.rows },
    }
    const runShape = runShapeSnapshot(report, ctx)
    if (runShape) cards['card.run_shape'] = runShape
    for (const [id, view] of TABULAR_CARDS) {
      const block = REPORT_BLOCK_REGISTRY.get(id)!
      if (!block.available(ctx)) continue
      const snapshot = await block.snapshot(ctx, block.pickView(view), null)
      cards[id] = { population, facts: snapshot.facts, tables: (snapshot.tables ?? []).map(parityTable) }
    }
    // Load impact's figure needs its stage; its table and facts do not.
    if (loadImpactBlock.available(ctx)) {
      const { table, facts } = loadImpactTable(ctx, {})
      cards['card.load_impact'] = { population, facts, tables: table ? [parityTable(table)] : [] }
    }
    cases[name] = cards
  }
  return { registered: [...REPORT_BLOCK_REGISTRY.keys()].sort(), cases }
}

// The golden is written in en-US number formatting, which the Go test reads.
const enUS = (1234.5).toLocaleString() === '1,234.5'

describe('block parity golden', () => {
  it.skipIf(!enUS)('is current for the parity fixtures', async () => {
    // @ts-expect-error node:fs is available in the Vitest runtime.
    const { readFileSync, writeFileSync } = await import('node:fs')
    const text = `${JSON.stringify(await paritySnapshots(), null, 2)}\n`
    const env = (globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env
    if (env?.UPDATE_BLOCK_PARITY === '1') writeFileSync(GOLDEN_URL, text)
    let committed = ''
    try {
      committed = readFileSync(GOLDEN_URL, 'utf8') as string
    } catch {
      committed = ''
    }
    expect(committed, 'blockParity.golden.json is stale: rerun with UPDATE_BLOCK_PARITY=1, then go test ./pkg/api -run CardSnapshots').toBe(text)
  })

  it('asks the export for script transactions when the page collapses them, and for the population as recorded otherwise', async () => {
    const golden = await paritySnapshots()
    expect(golden.cases.main['card.kpi_scorecard'].population).toBe('script')
    expect(golden.cases.no_script['card.kpi_scorecard'].population).toBe('transaction')
    expect(golden.cases.legacy['card.kpi_scorecard'].population).toBe('unknown')
    // The script transactions' set, not the transaction population as recorded.
    const facts = golden.cases.main['card.kpi_scorecard'].facts ?? []
    expect(facts.find(fact => fact.label === 'Peak throughput')?.value).toMatch(/^8\.0 \/s$/)
    // A goal run's throughput tile is the server's delivered rate against its target.
    expect(golden.cases.error_goal['card.kpi_scorecard'].facts?.find(fact => fact.label === 'Throughput / target')?.value).toBe('19.4 / 20.0 /s (3 of 24 10-second windows under target)')
  })

  it('reads the server SLA labels', async () => {
    const golden = await paritySnapshots()
    for (const [name, report] of Object.entries(CASES)) {
      const results = (golden.cases[name]['card.sla_scoreboard'].rows ?? []).map(row => row[row.length - 1])
      for (const row of Object.values(report.sla_rows ?? {})) {
        if (row.volume > 0) expect(results, name).toContain(row.result)
      }
    }
  })

  it('names a listed device that never opened as the server\'s Device experience section does', () => {
    const report = CASES.main
    const unopened = report.device_sessions_unopened!.find(item => item.device_selector)!
    const lane = deviceLanes(null, report).find(item => item.sessionKey === unopened.session_key)
    expect(lane?.label).toBe('Phones, device 2 (Galaxy S24, Android 14)')
    expect(report.device_experience!.devices!.find(device => device.session_key === unopened.session_key)?.name).toBe(lane?.label)
  })

  it('finds the sustained periods the server lists for the run-shape strip', async () => {
    const golden = await paritySnapshots()
    const report = CASES.error_goal
    const strip = golden.cases.error_goal['card.run_shape']
    expect(strip.metric).toBe(report.breach_windows?.sustained_metric)
    expect(strip.sustained).toEqual(report.breach_windows?.sustained.map(window => [window.start_ms, window.end_ms]))
    expect(strip.raw).toEqual(report.breach_windows?.raw.map(window => [window.start_ms, window.end_ms]))
  })
})
