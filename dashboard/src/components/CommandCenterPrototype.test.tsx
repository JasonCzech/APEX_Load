// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import CommandCenterPrototype, {
  buildSelectedGroupChartHistoryFromTransactions,
  historicalGroupSummaryQuery,
  selectedGroupLoadImpactData,
  stabilizeErrorRowOrder,
  type ErrorPattern,
} from './CommandCenterPrototype'
import { buildRunLoadPlan, loadPlanPhaseAt, observedVUsersSince, plannedVUsersAt, runLoadStatus } from './commandCenterLoadModel'
import { buildTransactionRunRows, type CommandGroup } from './commandCenterScenarioRows'
import { liveEvidenceCacheKey } from './commandCenterEvidenceModel'
import { buildGoalComparisonSeries } from './goalTargetComparisonModel'
import { transactionChartSeriesKey } from './transactionChartSeries'
import { mapExecutionMetricToHistoryPoint } from './testExecutionMetricsModel'
import { refreshScopedLiveHistory, type ScopedLiveHistory } from './commandCenterScopedHistory'
import { EXECUTION_ARCHIVE_FINALIZATION_TIMEOUT_MS } from './useExecutionTestPolling'
import type { MetricsHistoryPoint, TestSummary, TransactionEvent, TxMetrics } from '../types'
import { ApiContext } from '../hooks/apiContext'
import type { ApiServices } from '../hooks/ApiProvider'
import { rcaTestResponse } from './rca/rcaTestFixture'
import { LIVE_WATERFALL_FINISHED_EMPTY_TEXT } from './liveWaterfallModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('CommandCenterPrototype', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    window.localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    vi.restoreAllMocks()
    vi.useRealTimers()
    container.remove()
  })

  it('keeps error rows stationary while live counts refresh', () => {
    const pattern = (id: string, count: number): ErrorPattern => ({
      id,
      signature: id,
      title: id,
      group: 'Checkout',
      transaction: id,
      count,
      rate: count,
      firstSeen: '10:00:00',
      latestSeen: '10:00:01',
      severity: 'warning',
      sample: `${id} failed`,
      actions: [id],
      affectedGroups: ['Checkout'],
    })

    const refreshedByCount = [pattern('error-b', 12), pattern('error-a', 11), pattern('error-c', 1)]
    const stable = stabilizeErrorRowOrder(refreshedByCount, 'count-desc', {
      viewKey: 'count-desc',
      ids: ['error-a', 'error-b'],
    })
    expect(stable.map(row => row.id)).toEqual(['error-a', 'error-b', 'error-c'])
    expect(stable[0].count).toBe(11)

    const explicitlyResorted = stabilizeErrorRowOrder([refreshedByCount[2], refreshedByCount[1], refreshedByCount[0]], 'count-asc', {
      viewKey: 'count-desc',
      ids: stable.map(row => row.id),
    })
    expect(explicitlyResorted.map(row => row.id)).toEqual(['error-c', 'error-a', 'error-b'])
  })

  it('requests one bounded sampled series for historical group charts', () => {
    expect(historicalGroupSummaryQuery(['Checkout', 'Search'])).toEqual({
      sample_limit: 5000,
      groups: ['Checkout', 'Search'],
    })
  })

  it('qualifies live evidence cache entries by run and signature', () => {
    expect(liveEvidenceCacheKey('run-a', 'HTTP 500')).not.toBe(liveEvidenceCacheKey('run-b', 'HTTP 500'))
  })

  // The demo fixtures are only reachable through `prototypeMode`, which nothing
  // in App.tsx sets. A static import would put all of them back into the chunk
  // every production Command Center session downloads, so the separation has to
  // be asserted at the module-graph level -- rendering cannot observe it.
  it('keeps the prototype demo fixtures out of the production Command Center chunk', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync, readdirSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const owner = `${cwd}/src/components/CommandCenterPrototype.tsx`
    const fixtureModule = `${cwd}/src/components/commandCenterPrototypeFixtures.ts`
    const source = readFileSync(owner, 'utf8') as string

    // The tree walk below exempts the owner -- it is the one shipped module
    // allowed to name the fixture chunk -- so this block is the owner's only
    // line of defence, and it must not be line-anchored. A regex that requires
    // the specifier to share a physical line with the `import` keyword misses a
    // multi-line static value import, an `export ... from` re-export and
    // `require`, each of which statically merges the 19 KB fixture module back
    // into the eagerly-loaded Command Center chunk. So: match the two sanctioned
    // references with newline-tolerant patterns, then erase them and require
    // that nothing else in the file names the module by path at all.
    // A value import must be dynamic; the only static one may be `import type`,
    // which the compiler erases and therefore never reaches the bundle.
    const sanctionedTypeImport = /import\s+type\s(?:(?!\bfrom\b)[\s\S])*?from\s*['"][^'"]*\/commandCenterPrototypeFixtures['"]/g
    const sanctionedDynamicImport = /\bimport\(\s*['"][^'"]*\/commandCenterPrototypeFixtures['"]\s*\)/g
    expect([...source.matchAll(sanctionedTypeImport)]).toHaveLength(1)
    expect([...source.matchAll(sanctionedDynamicImport)]).toHaveLength(1)
    // The needle keeps the path separator so that reading a member off the
    // resolved dynamic module (`module.commandCenterPrototypeFixtures`) stays
    // legal while any specifier -- './', '../components/', anything -- does not.
    const unsanctionedReferences = source
      .replace(sanctionedTypeImport, '')
      .replace(sanctionedDynamicImport, '')
    expect(unsanctionedReferences).not.toContain('/commandCenterPrototypeFixtures')

    // Pinning CommandCenterPrototype.tsx alone is not enough: a static import
    // from ANY other eagerly-loaded module (for example commandCenterScenarioRows.ts,
    // which this component imports statically) pulls the fixtures back into the
    // production graph while the assertions above still pass. Walk the tree and
    // require that no other shipped module references the fixture module at all.
    // Only the owner and the fixture module itself are exempt here, and the owner
    // is fully covered by the erase-and-assert check above -- not unguarded.
    const modules: string[] = []
    const walk = (directory: string) => {
      for (const entry of readdirSync(directory, { withFileTypes: true }) as Array<{ name: string; isDirectory(): boolean }>) {
        const full = `${directory}/${entry.name}`
        if (entry.isDirectory()) {
          walk(full)
          continue
        }
        if (!/\.tsx?$/.test(entry.name) || /\.test\.tsx?$/.test(entry.name)) continue
        modules.push(full)
      }
    }
    walk(`${cwd}/src`)
    // Guards the walk itself: a scanner that silently stops matching would make
    // the offender list trivially empty.
    expect(modules.length).toBeGreaterThan(300)
    const offenders = modules
      .filter(file => file !== owner && file !== fixtureModule)
      .filter(file => (readFileSync(file, 'utf8') as string).includes('commandCenterPrototypeFixtures'))
      .map(file => file.slice(cwd.length + 1))
    expect(offenders).toEqual([])

    // App.tsx must not opt the production route into prototypeMode either.
    const appSource = readFileSync(`${cwd}/src/App.tsx`, 'utf8') as string
    expect(appSource).not.toContain('prototypeMode')
  })

  it('keeps revised queued-copy modules lazy and out of Advanced Details', async () => {
    // @ts-expect-error Dashboard app tsconfig intentionally excludes Node test types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const source = readFileSync(`${cwd}/src/components/CommandCenterPrototype.tsx`, 'utf8') as string
    expect(source).toMatch(/lazy\(\(\) => import\('\.\/TestExecutionScenarioEditor'\)\)/)
    expect(source.replace(/import\('\.\/TestExecutionScenarioEditor'\)/g, '')).not.toContain('/TestExecutionScenarioEditor')
    expect(readFileSync(`${cwd}/src/components/TestExecution.tsx`, 'utf8')).not.toContain('TestExecutionScenarioEditor')
  })

  it('shows the queued-copy action only for a permitted canonical unstarted run', async () => {
    const queued: TestSummary = { ...buildLiveVuserTest(), project_id: 'project-1', status: 'QUEUED', started_at: undefined }
    vi.spyOn(globalThis, 'fetch').mockImplementation(input => {
      const url = requestUrl(input)
      if (url.endsWith(`/tests/${queued.id}`)) return Promise.resolve(jsonResponse(queued))
      if (url.includes('/tests?')) return Promise.resolve(jsonResponse({ tests: [queued], count: 1 }))
      return Promise.resolve(jsonResponse({}))
    })
    const render = async (canManageTests = false, run = queued) => { await act(async () => root.render(<CommandCenterPrototype projectId="project-1" testId={run.id} initialTest={run} canManageTests={canManageTests} onSelectRun={vi.fn()} />)); await flush() }
    await render()
    expect(container.textContent).not.toContain('Create revised queued copy')
    await render(true)
    expect(buttonNamed('Create revised queued copy').disabled).toBe(false)
    await render(false)
    expect(container.textContent).not.toContain('Create revised queued copy')
    const started = { ...queued, status: 'RUNNING' as const, started_at: '2026-10-05T00:00:01Z' }
    await render(true, started)
    expect(container.textContent).not.toContain('Create revised queued copy')
  })

  it('starts an authored first-stage ramp-down at the group peak', () => {
    const group = commandGroup('Checkout', 100)
    const testGroup = {
      name: 'Checkout',
      script_id: 'script-1',
      vusers: 100,
      role: 'load' as const,
      stages: [{ type: 'ramp_down', duration: '1m', target_vusers: 20 }],
    } as TestSummary['groups'][number]
    const plan = buildRunLoadPlan({ ...buildLiveVuserTest(), duration: '1m', groups: [testGroup] }, [group])

    expect(plannedVUsersAt(plan, 0)).toBe(100)
    expect(plannedVUsersAt(plan, 59)).toBeLessThan(100)
  })

  it('treats authored hold stage casing consistently', () => {
    const testGroup = {
      name: 'Checkout',
      script_id: 'script-1',
      vusers: 100,
      role: 'load' as const,
      stages: [
        { type: 'ramp_up', duration: '1m', target_vusers: 100 },
        { type: 'HOLD', duration: '1m', target_vusers: 60 },
      ],
    } as TestSummary['groups'][number]
    const plan = buildRunLoadPlan({ ...buildLiveVuserTest(), duration: '2m', groups: [testGroup] }, [commandGroup('Checkout', 100)])

    expect(plannedVUsersAt(plan, 90)).toBe(60)
    expect(loadPlanPhaseAt(plan, 90, true)).toBe('Staged load')
  })

  it('plans a ramped run as the engine steps it, at the live target', () => {
    // 3 groups of 5 over a 2 m ramp: one VUser per group every 24 s, the first at once.
    const groups = ['Browse', 'Cart', 'Checkout'].map(name => ({ name, script_id: name, vusers: 5, ramp_up: '2m', role: 'load' as const }))
    const plan = buildRunLoadPlan({ ...buildLiveVuserTest(), duration: '5m', groups } as TestSummary, groups.map(group => commandGroup(group.name, 5)))
    expect([0, 24, 48, 72, 96].map(second => plannedVUsersAt(plan, second))).toEqual([3, 6, 9, 12, 15])
    expect(plannedVUsersAt(plan, 23)).toBe(3)
    expect(loadPlanPhaseAt(plan, 30, false)).toBe('Ramp-up')
    expect(loadPlanPhaseAt(plan, 200, false)).toBe('Steady state')
    expect(loadPlanPhaseAt(plan, 300, false)).toBe('Load complete')
    // An operator's live target replaces the configured count.
    const raised = buildRunLoadPlan({ ...buildLiveVuserTest(), duration: '5m', groups } as TestSummary, groups.map(group => commandGroup(group.name, group.name === 'Browse' ? 10 : 5)))
    expect(plannedVUsersAt(raised, 200)).toBe(20)
  })

  it('states where a run stands against its plan', () => {
    const groups = [{ name: 'Browse', script_id: 's', vusers: 4, ramp_up: '40s', ramp_down: '20s', role: 'load' as const }]
    const plan = buildRunLoadPlan({ ...buildLiveVuserTest(), duration: '2m', groups } as TestSummary, [commandGroup('Browse', 4)])
    // The plan runs 2 m and ramps down for 20 s more: remaining counts the ramp-down.
    expect(runLoadStatus(plan, 60, { state: 'running', openEnded: false, staged: false })).toMatchObject({ plannedNow: 4, phase: 'Steady state', elapsedLabel: '1m of 2m20s elapsed', progressPct: 60 / 140 * 100 })
    // One of the four stops every 5 s after the deadline.
    expect(runLoadStatus(plan, 124, { state: 'running', openEnded: false, staged: false })).toMatchObject({ plannedNow: 4, phase: 'Ramp-down' })
    expect(runLoadStatus(plan, 125, { state: 'running', openEnded: false, staged: false }).plannedNow).toBe(3)
    expect(runLoadStatus(plan, 0, { state: 'not_started', openEnded: false, staged: false }).phase).toBe('Not started')
    expect(runLoadStatus(plan, 30, { state: 'paused', openEnded: false, staged: false }).phase).toBe('Paused')
    // A run stopped early is past its plan, whatever the plan had left.
    expect(runLoadStatus(plan, 57, { state: 'ended', openEnded: false, staged: false })).toMatchObject({ phase: 'Run ended', progressPct: 100, elapsedLabel: '57s of 2m20s elapsed' })
  })

  it('plans a run to its iterations up to now, holding its level with no ramp-down', () => {
    const groups = [{ name: 'Browse', script_id: 's', vusers: 4, ramp_up: '40s', ramp_down: '20s', role: 'load' as const }]
    const plan = buildRunLoadPlan({ ...buildLiveVuserTest(), termination_mode: 'iterations', duration: '', groups } as TestSummary, [commandGroup('Browse', 4)], 240)
    expect(plan.totalSeconds).toBe(240)
    expect(plan.points[plan.points.length - 1]).toMatchObject({ second: 240, total: 4 })
    expect(runLoadStatus(plan, 240, { state: 'running', openEnded: true, staged: false })).toMatchObject({ plannedNow: 4, progressPct: 0, phase: 'Running iterations', elapsedLabel: '4m elapsed' })
    // The start delay comes out of the horizon, so the plan ends where the run is.
    const delayed = buildRunLoadPlan({ ...buildLiveVuserTest(), termination_mode: 'iterations', duration: '', start_delay: '1m', groups } as TestSummary, [commandGroup('Browse', 4)], 240)
    expect(delayed.totalSeconds).toBe(240)
    expect(plannedVUsersAt(delayed, 59)).toBe(0)
    expect(plannedVUsersAt(delayed, 60)).toBe(1)
    expect(runLoadStatus(plan, 10, { state: 'running', openEnded: true, staged: false }).phase).toBe('Ramp-up')
  })

  it('places observed VUsers on seconds from the run start', () => {
    const start = Date.parse('2026-06-08T13:05:00Z')
    const history = [-1000, 0, 2500].map(offset => ({ time: '', timestampMs: start + offset, vusers: 3 }) as MetricsHistoryPoint).concat([{ time: '', vusers: 9 } as MetricsHistoryPoint])
    expect(observedVUsersSince(history, start)).toEqual([{ second: 0, vusers: 3 }, { second: 2.5, vusers: 3 }])
    expect(observedVUsersSince(history, Number.NaN)).toEqual([])
  })

  it('keeps unfiltered graph data when selected group fields are absent', () => {
    const data: MetricsHistoryPoint[] = [{
      time: '12:00',
      timestampMs: Date.parse('2026-06-08T12:00:00Z'),
      vusers: 20,
      tps: 10,
      avgMs: 150,
      errorPct: 1,
      p50: 100,
      p90: 200,
      p95: 250,
      p99: 300,
    }]
    const selectedGroups = [commandGroup('Wikipedia', 10)]

    expect(selectedGroupLoadImpactData(data, selectedGroups)).toEqual(data)
  })

  it('omits global transaction series from client-scoped group data', () => {
    const checkoutTpsKey = transactionChartSeriesKey('Checkout / submit', 'tps')
    const browseAvgKey = transactionChartSeriesKey('Browse:catalog', 'avgMs')
    const data: MetricsHistoryPoint[] = [{
      time: '12:00',
      timestampMs: Date.parse('2026-06-08T12:00:00Z'),
      vusers: 20,
      tps: 10,
      avgMs: 150,
      errorPct: 1,
      p50: 100,
      p90: 200,
      p95: 250,
      p99: 300,
      Checkout_vusers: 10,
      Checkout_tps: 4,
      Checkout_avgMs: 120,
      Checkout_transactions: 4,
      Checkout_errors: 0,
      [checkoutTpsKey]: 4,
      [browseAvgKey]: 900,
    }]

    const [scoped] = selectedGroupLoadImpactData(data, [commandGroup('Checkout', 10)])

    expect(scoped.tps).toBe(4)
    expect(checkoutTpsKey in scoped).toBe(false)
    expect(browseAvgKey in scoped).toBe(false)
    expect(data[0][checkoutTpsKey]).toBe(4)
    expect(data[0][browseAvgKey]).toBe(900)
  })

  it('rescopes exact and attempted TPS to the selected groups, so a goal comparison does not set every group against their target', () => {
    const base: MetricsHistoryPoint = {
      time: '12:00',
      timestampMs: Date.parse('2026-06-08T12:00:00Z'),
      vusers: 20,
      tps: 200,
      exactTps: 200.04,
      attemptedTps: 220,
      targetTps: 200,
      avgMs: 150,
      errorPct: 0,
      p50: 100,
      p90: 200,
      p95: 250,
      p99: 300,
      Checkout_vusers: 10,
      Checkout_tps: 100,
      Checkout_exactTps: 100.02,
      Checkout_attemptedTps: 104,
      Checkout_targetTps: 100,
      Browse_vusers: 10,
      Browse_tps: 100,
      Browse_exactTps: 100.02,
      Browse_attemptedTps: 116,
      Browse_targetTps: 100,
    }
    const [scoped] = selectedGroupLoadImpactData([base], [commandGroup('Checkout', 10)])
    expect(scoped).toMatchObject({ tps: 100, exactTps: 100.02, attemptedTps: 104, targetTps: 100 })
    // Achieved is read from exactTps first: 100 against 100, not 200 against 100.
    const { points } = buildGoalComparisonSeries([scoped], 'run', 5)
    expect(points[0]).toMatchObject({ target: 100, achieved: 100.02, attempted: 104 })

    const [both] = selectedGroupLoadImpactData([base], [commandGroup('Checkout', 10), commandGroup('Browse', 10)])
    expect(both.exactTps).toBeCloseTo(200.04)
    expect(both.attemptedTps).toBe(220)

    // A selected group without its own exact or attempted figure: the whole
    // run's are dropped and the rescoped tps stands.
    const partial: Record<string, unknown> = { ...base }
    delete partial.Checkout_exactTps
    delete partial.Checkout_attemptedTps
    const [rounded] = selectedGroupLoadImpactData([partial as unknown as MetricsHistoryPoint], [commandGroup('Checkout', 10), commandGroup('Browse', 10)])
    expect('exactTps' in rounded).toBe(false)
    expect('attemptedTps' in rounded).toBe(false)
    expect(rounded.tps).toBe(200)
    const [single] = selectedGroupLoadImpactData([partial as unknown as MetricsHistoryPoint], [commandGroup('Checkout', 10)])
    expect('exactTps' in single).toBe(false)
    expect(buildGoalComparisonSeries([single], 'run', 5).points[0]).toMatchObject({ target: 100, achieved: 100 })
    // The original point is not changed.
    expect(base.exactTps).toBe(200.04)
  })

  it('preserves a reported selected-group zero and only falls back when VUsers are absent', () => {
    const base: MetricsHistoryPoint = {
      time: '12:00',
      timestampMs: Date.parse('2026-06-08T12:00:00Z'),
      vusers: 8,
      tps: 12,
      avgMs: 100,
      errorPct: 0,
      p50: 90,
      p90: 120,
      p95: 140,
      p99: 180,
      Checkout_tps: 0,
      Checkout_avgMs: 0,
      Checkout_transactions: 0,
      Checkout_errors: 0,
    }
    const group = commandGroup('Checkout', 10)

    const [reportedZero] = selectedGroupLoadImpactData([{ ...base, Checkout_vusers: 0 }], [group])
    const [missingVusers] = selectedGroupLoadImpactData([base], [group])

    expect(reportedZero.vusers).toBe(0)
    expect(missingVusers.vusers).toBe(8)
  })

  it('does not dilute aggregate percentiles when a selected group omits one', () => {
    const data: MetricsHistoryPoint[] = [{
      time: '12:00',
      timestampMs: Date.parse('2026-06-08T12:00:00Z'),
      vusers: 20,
      tps: 20,
      avgMs: 150,
      errorPct: 0,
      p50: 0,
      p90: 0,
      p95: 0,
      p99: 0,
      Alpha_transactions: 100,
      Alpha_errors: 0,
      Alpha_tps: 10,
      Alpha_p50: 100,
      Alpha_p90: 400,
      Alpha_p95: 500,
      Alpha_p99: 600,
      Beta_transactions: 100,
      Beta_errors: 0,
      Beta_tps: 10,
      Beta_p50: 120,
      Beta_p90: 420,
      // Beta omits p95 (server dropped it via omitempty); p99 is present.
      Beta_p99: 620,
    }]
    const selectedGroups = [commandGroup('Alpha', 10), commandGroup('Beta', 10)]

    const [aggregated] = selectedGroupLoadImpactData(data, selectedGroups)

    // p95 is weighted only by Alpha (the group that reported it) -> 500, not
    // diluted toward 0 by Beta's equal attempts (which would yield 250).
    expect(aggregated.p95).toBe(500)
    // p50/p99 are reported by both groups and weight across both equally.
    expect(aggregated.p50).toBe(110)
    expect(aggregated.p99).toBe(610)
  })

  it('leaves rows that were not timed out of the response times it rebuilds', () => {
    const referenceData = ['12:00:01', '12:00:02'].map(time => ({ time, timestampMs: Date.parse(`2026-06-08T${time}Z`), vusers: 1, tps: 1, avgMs: 777, errorPct: 0, p50: 777, p90: 777, p95: 777, p99: 777 }) as MetricsHistoryPoint)
    const groups = [commandGroup('Wikipedia', 10)]
    const untimed = (timestamp: string) => ({ ...archiveTransaction(timestamp, 'Wikipedia', 7770, true), property_dimensions: { device_transition: 'not_timed' } })
    const scoped = buildSelectedGroupChartHistoryFromTransactions(referenceData, [
      untimed('2026-06-08T12:00:00.300Z'), archiveTransaction('2026-06-08T12:00:00.400Z', 'Wikipedia', 300, true), untimed('2026-06-08T12:00:01.300Z'),
    ], groups, groups)
    expect(scoped[0]).toMatchObject({ tps: 2, avgMs: 300, p50: 300, p99: 300, Wikipedia_transactions: 2, Wikipedia_avgMs: 300, [transactionChartSeriesKey('GET /', 'avgMs')]: 300 })
    expect(scoped[1]).toMatchObject({ tps: 1, avgMs: null, p50: null, p95: null, p99: null, Wikipedia_transactions: 1, Wikipedia_avgMs: null })
    expect(scoped[1]).not.toHaveProperty(transactionChartSeriesKey('GET /', 'avgMs'))
  })

  it('weighs selected groups by their timed attempts, and never shows the run for a group without one', () => {
    const point = {
      time: '12:00:01', timestampMs: 1, vusers: 2, tps: 9, avgMs: 777, errorPct: 0, p50: 777, p90: 777, p95: 777, p99: 777,
      A_transactions: 10, A_errors: 0, A_notTimed: 9, A_avgMs: 100, A_p95: 100, B_transactions: 1, B_errors: 0, B_avgMs: 300, B_p95: 300,
      C_transactions: 5, C_errors: 0, C_notTimed: 5, C_avgMs: Number.NaN, C_p95: Number.NaN,
    } as MetricsHistoryPoint
    const names = (...list: string[]) => list.map(name => commandGroup(name, 1))
    expect(selectedGroupLoadImpactData([point], names('A', 'B', 'C'))[0]).toMatchObject({ avgMs: 200, p95: 200 })
    expect(selectedGroupLoadImpactData([point], names('C'))[0]).toMatchObject({ avgMs: null, p50: null, p95: null, p99: null })
    // Partly timed, but the server could not work out its figures.
    const unknown = { ...point, C_transactions: 8 } as MetricsHistoryPoint
    expect(selectedGroupLoadImpactData([unknown], names('C'))[0]).toMatchObject({ avgMs: null, p50: null, p95: null, p99: null })
  })

  it('rebuilds selected historical group chart history from archive transactions', () => {
    const referenceData: MetricsHistoryPoint[] = [{
      time: '12:00:01',
      timestampMs: Date.parse('2026-06-08T12:00:01Z'),
      vusers: 2,
      tps: 4,
      avgMs: 100,
      errorPct: 0,
      p50: 100,
      p90: 100,
      p95: 100,
      p99: 100,
    }, {
      time: '12:00:02',
      timestampMs: Date.parse('2026-06-08T12:00:02Z'),
      vusers: 4,
      tps: 6,
      avgMs: 200,
      errorPct: 0,
      p50: 200,
      p90: 200,
      p95: 200,
      p99: 200,
    }]
    const allGroups = [commandGroup('Wikipedia', 10), commandGroup('BBC', 10)]
    const transactions: TransactionEvent[] = [
      archiveTransaction('2026-06-08T12:00:00.300Z', 'Wikipedia', 100, true),
      archiveTransaction('2026-06-08T12:00:00.400Z', 'Wikipedia', 300, false),
      archiveTransaction('2026-06-08T12:00:01.300Z', 'Wikipedia', 200, true),
      archiveTransaction('2026-06-08T12:00:01.400Z', 'BBC', 1000, true),
    ]

    const scoped = buildSelectedGroupChartHistoryFromTransactions(referenceData, transactions, [allGroups[0]], allGroups)

    expect(scoped).toHaveLength(2)
    expect(scoped[0]).toEqual(expect.objectContaining({
      time: '12:00:01',
      vusers: 1,
      tps: 2,
      avgMs: 200,
      errorPct: 50,
      p50: 100,
      p90: 300,
      p95: 300,
      p99: 300,
      totalTransactions: 2,
      totalErrors: 1,
      Wikipedia_vusers: 1,
      Wikipedia_tps: 2,
      Wikipedia_avgMs: 200,
      Wikipedia_transactions: 2,
      Wikipedia_errors: 1,
      Wikipedia_errorPct: 50,
      Wikipedia_p95: 300,
    }))
    expect(scoped[1]).toEqual(expect.objectContaining({
      time: '12:00:02',
      vusers: 2,
      tps: 1,
      avgMs: 200,
      errorPct: 0,
      p50: 200,
      p90: 200,
      p95: 200,
      p99: 200,
      totalTransactions: 3,
      totalErrors: 1,
      Wikipedia_vusers: 2,
      Wikipedia_tps: 1,
      Wikipedia_avgMs: 200,
      Wikipedia_transactions: 1,
      Wikipedia_errors: 0,
    }))
    // The selected group's transactions, the way archive summaries carry them:
    // TPS counts successes, and the hidden group's 1000 ms call is left out.
    expect(scoped[0]).toEqual(expect.objectContaining({
      [transactionChartSeriesKey('GET /', 'tps')]: 1,
      [transactionChartSeriesKey('GET /', 'avgMs')]: 200,
      [transactionChartSeriesKey('GET /', 'errorPct')]: 50,
    }))
    expect(scoped[1]).toEqual(expect.objectContaining({
      [transactionChartSeriesKey('GET /', 'tps')]: 1,
      [transactionChartSeriesKey('GET /', 'avgMs')]: 200,
      [transactionChartSeriesKey('GET /', 'errorPct')]: 0,
    }))
  })

  it('graphs only business transactions from archived events when the run declared any', () => {
    const referenceData: MetricsHistoryPoint[] = [{
      time: '12:00:01',
      timestampMs: Date.parse('2026-06-08T12:00:01Z'),
      vusers: 2,
      tps: 2,
      avgMs: 100,
      errorPct: 0,
      p50: 100,
      p90: 100,
      p99: 100,
    }]
    const allGroups = [commandGroup('Wikipedia', 10), commandGroup('BBC', 10)]
    const transactions: TransactionEvent[] = [
      { ...archiveTransaction('2026-06-08T12:00:00.300Z', 'Wikipedia', 100, true), action_name: ' Login ', business_transaction: true },
      archiveTransaction('2026-06-08T12:00:00.400Z', 'Wikipedia', 50, true),
    ]

    const [point] = buildSelectedGroupChartHistoryFromTransactions(referenceData, transactions, [allGroups[0]], allGroups)

    expect(point[transactionChartSeriesKey('Login', 'tps')]).toBe(1)
    expect(point[transactionChartSeriesKey('Login', 'avgMs')]).toBe(100)
    expect(point[transactionChartSeriesKey('GET /', 'tps')]).toBeUndefined()
  })

  it('graphs archived actions named like object properties', () => {
    const referenceData: MetricsHistoryPoint[] = [{
      time: '12:00:01',
      timestampMs: Date.parse('2026-06-08T12:00:01Z'),
      vusers: 1,
      tps: 0,
      avgMs: 0,
      errorPct: 0,
      p50: 0,
      p90: 0,
      p99: 0,
    }]
    const group = commandGroup('Wikipedia', 10)
    const transactions: TransactionEvent[] = ['constructor', '__proto__'].map(name => ({
      ...archiveTransaction('2026-06-08T12:00:00.500Z', 'Wikipedia', 40, true),
      action_name: name,
    }))

    const [point] = buildSelectedGroupChartHistoryFromTransactions(referenceData, transactions, [group], [group])

    expect(point[transactionChartSeriesKey('constructor', 'tps')]).toBe(1)
    expect(point[transactionChartSeriesKey('constructor', 'avgMs')]).toBe(40)
    expect(point[transactionChartSeriesKey('__proto__', 'avgMs')]).toBe(40)
    expect(({} as Record<string, unknown>).count).toBeUndefined()
  })

  it('folds archived transaction names past the series cap into one overflow series', () => {
    const referenceData: MetricsHistoryPoint[] = [{
      time: '12:00:01',
      timestampMs: Date.parse('2026-06-08T12:00:01Z'),
      vusers: 1,
      tps: 0,
      avgMs: 0,
      errorPct: 0,
      p50: 0,
      p90: 0,
      p99: 0,
    }]
    const group = commandGroup('Wikipedia', 10)
    // 513 names: the first 511 in sorted order stay, the last two fold.
    const transactions: TransactionEvent[] = Array.from({ length: 513 }, (_, index) => ({
      ...archiveTransaction('2026-06-08T12:00:00.500Z', 'Wikipedia', 10 * (index + 1), true),
      action_name: `T${String(index).padStart(3, '0')}`,
    }))

    const [point] = buildSelectedGroupChartHistoryFromTransactions(referenceData, transactions, [group], [group])

    expect(point[transactionChartSeriesKey('T510', 'tps')]).toBe(1)
    expect(point[transactionChartSeriesKey('T511', 'tps')]).toBeUndefined()
    expect(point[transactionChartSeriesKey('T512', 'tps')]).toBeUndefined()
    expect(point[transactionChartSeriesKey('__other__', 'tps')]).toBe(2)
    expect(point[transactionChartSeriesKey('__other__', 'avgMs')]).toBe(5125)
  })

  it.each([false, true])('keeps staged targets and dismisses confirmation when switching (remount: %s)', async (remount) => {
    const runViewMemory = new Map<string, Map<string, unknown>>()
    const runA = buildLiveVuserTest()
    const runB = { ...buildLiveVuserTest(), id: 'run-b', name: 'Second run' }
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    await act(async () => { root.render(<CommandCenterPrototype key={remount ? runA.id : undefined} runViewMemory={runViewMemory} testId={runA.id} initialTest={runA} />) })
    await flush()
    await click(buttonNamed('Adjust run'))
    await changeNumberInput(inputWithin(adjustRunDialog(), 'Live Checkout target VUsers'), '65')
    await click(buttonWithin(adjustRunDialog(), 'Cancel'))
    await click(buttonNamed('Pause'))
    expect(container.querySelector('.confirm-run-action-modal')).not.toBeNull()
    await act(async () => { root.render(<CommandCenterPrototype key={remount ? runB.id : undefined} runViewMemory={runViewMemory} testId={runB.id} initialTest={runB} />) })
    await flush()
    expect(container.querySelector('.confirm-run-action-modal')).toBeNull()
    await click(buttonNamed('Adjust run'))
    expect(inputWithin(adjustRunDialog(), 'Live Checkout target VUsers').value).toBe('50')
    await click(buttonWithin(adjustRunDialog(), 'Cancel'))
    await act(async () => { root.render(<CommandCenterPrototype key={remount ? runA.id : undefined} runViewMemory={runViewMemory} testId={runA.id} initialTest={runA} />) })
    await flush()
    await click(buttonNamed('Adjust run'))
    expect(inputWithin(adjustRunDialog(), 'Live Checkout target VUsers').value).toBe('65')
  })

  it('leaves paused time out of the run clock, as the engine makes it up', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    const run = buildLiveVuserTest()
    // Five minutes after the start, one of them spent paused.
    vi.setSystemTime(Date.parse(run.started_at!) + 5 * 60_000)
    vi.spyOn(globalThis, 'fetch').mockImplementation(() => Promise.resolve(jsonResponse({})))
    await act(async () => { root.render(<CommandCenterPrototype testId={run.id} initialTest={{ ...run, cumulative_pause_ns: 60e9 }} history={[]} />) })
    const clock = Array.from(container.querySelectorAll('.command-metric-pill')).find(pill => pill.querySelector('span')?.textContent === 'Elapsed · remaining')
    expect(clock?.querySelector('strong')?.textContent).toBe('4m 00s · 6m 00s')
    // The load model says where the run is in its plan on the same clock.
    expect(container.querySelector('[aria-label="Load model profile"]')?.textContent).toContain('4m of 10m elapsed')
  })

  it('says in the Pause dialog that the run makes up its paused time', async () => {
    const run = buildLiveVuserTest()
    vi.spyOn(globalThis, 'fetch').mockImplementation(() => Promise.resolve(jsonResponse({})))
    await act(async () => { root.render(<CommandCenterPrototype testId={run.id} initialTest={run} history={[]} />) })
    await click(buttonNamed('Pause'))
    const dialog = container.querySelector('.confirm-run-action-modal')!
    const detail = dialog.querySelector('.confirm-run-action-detail')!
    expect(detail.textContent).toBe('Paused time does not count against the 10m duration: the run makes it up after you resume, so it ends that much later.')
    expect(dialog.getAttribute('aria-describedby')?.split(' ')).toContain(detail.id)
  })

  it('shrinks the run shelf to one row of status and controls once the page scrolls past it', async () => {
    const run = buildLiveVuserTest()
    vi.spyOn(globalThis, 'fetch').mockImplementation(() => Promise.resolve(jsonResponse({})))
    const scroller = document.createElement('main')
    scroller.className = 'main-content'
    container.appendChild(scroller)
    const pageRoot = createRoot(scroller)
    await act(async () => { pageRoot.render(<CommandCenterPrototype testId={run.id} initialTest={run} history={[]} />) })
    const shelf = scroller.querySelector<HTMLElement>('.command-control-shelf')!
    const page = shelf.parentElement as HTMLElement
    // The shelf checks where it is once a frame while the page scrolls.
    const scrollPage = () => act(async () => {
      scroller.dispatchEvent(new Event('scroll'))
      await new Promise(resolve => requestAnimationFrame(resolve))
    })
    // jsdom has no layout (or gap): the shelf sits right under the page top, then holds while that scrolls away.
    vi.spyOn(page, 'getBoundingClientRect').mockReturnValue({ top: 0 } as DOMRect)
    vi.spyOn(shelf, 'getBoundingClientRect').mockReturnValue({ top: 0 } as DOMRect)
    await scrollPage()
    expect(shelf.classList.contains('compact')).toBe(false)
    expect(shelf.textContent).toContain('Run notes')

    vi.spyOn(page, 'getBoundingClientRect').mockReturnValue({ top: -400 } as DOMRect)
    vi.spyOn(shelf, 'getBoundingClientRect').mockReturnValue({ top: 60 } as DOMRect)
    await scrollPage()
    expect(shelf.classList.contains('compact')).toBe(true)
    // The essentials, each named: load, throughput in the page's unit, P95, time and errors.
    expect(Array.from(shelf.querySelectorAll('[role="group"][aria-label="Run summary"] strong')).map(label => label.textContent)).toEqual(['Load', expect.stringMatching(/^(Requests\/s|TPS)$/), 'P95', 'Time', 'Errors'])
    // Every control stays within reach; only the summary pills fold into one line.
    expect(Array.from(shelf.querySelectorAll('button')).map(button => button.textContent)).toEqual(expect.arrayContaining(['Pause', 'Stop', 'Abort', 'Run notes']))
    expect(shelf.querySelectorAll('[aria-label="Run summary"]')).toHaveLength(1)

    vi.spyOn(page, 'getBoundingClientRect').mockReturnValue({ top: 0 } as DOMRect)
    vi.spyOn(shelf, 'getBoundingClientRect').mockReturnValue({ top: 0 } as DOMRect)
    await scrollPage()
    expect(shelf.classList.contains('compact')).toBe(false)
    expect(shelf.style.marginBottom).toBe('')
    await act(async () => pageRoot.unmount())
  })

  it('keeps the committed VUser target when a runtime adjustment apply fails', async () => {
    const run = buildLiveVuserTest()
    vi.spyOn(globalThis, 'fetch').mockImplementation(input => {
      const url = requestUrl(input)
      if (url.includes('/runtime-adjustments/preview')) {
        return Promise.resolve(jsonResponse({
          test_id: run.id,
          decision: 'allowed',
          revision: 'rev-1',
          groups: [{ name: 'Live Checkout', current_duration: '15m', target_duration: '15m', current_vusers: 50, target_vusers: 99999 }],
          impact: { scenario_duration: '15m', peak_vusers: 99999, recommended_generators: 13 },
          conflicts: [],
        }))
      }
      if (url.includes('/runtime-adjustments')) {
        return Promise.resolve(new Response(JSON.stringify({ error: 'capacity advisory recommends 13 load generators but only 12 are available' }), { status: 400, headers: { 'Content-Type': 'application/json' } }))
      }
      if (url.endsWith(`/tests/${run.id}`)) return Promise.resolve(jsonResponse(run))
      return Promise.resolve(jsonResponse({}))
    })
    await act(async () => { root.render(<CommandCenterPrototype testId={run.id} initialTest={run} />) })
    await flush()
    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()
    await changeNumberInput(inputWithin(dialog, 'Live Checkout target VUsers'), '99999')
    await click(buttonWithin(dialog, 'Review changes'))
    await flush()
    await click(buttonWithin(dialog, 'Apply changes'))
    await flush()
    expect(dialog.textContent).toContain('capacity advisory recommends 13 load generators')
    await click(buttonWithin(dialog, 'Cancel'))
    expect(container.querySelector('[aria-label="Run summary"]')?.textContent).toContain('42 / 50 VU')
  })

  it('keeps the selected run status consistent with acknowledged controls when the catalog is stale', async () => {
    const run = buildLiveVuserTest()
    const other = { ...run, id: 'other-run', name: 'Other run' }
    let current = run
    let resolvePause: ((response: Response) => void) | undefined
    vi.spyOn(globalThis, 'fetch').mockImplementation(input => {
      const url = requestUrl(input)
      if (url.includes('/tests?')) return Promise.resolve(jsonResponse({ tests: [run, other], total: 2 }))
      if (url.endsWith(`/tests/${run.id}`)) return Promise.resolve(jsonResponse(current))
      if (url.endsWith('/pause')) return new Promise(resolve => { resolvePause = response => { current = { ...run, status: 'PAUSED' }; resolve(response) } })
      if (url.endsWith('/resume')) current = run
      return Promise.resolve(jsonResponse({}))
    })
    await act(async () => { root.render(<CommandCenterPrototype projectId="project-1" testId={run.id} onSelectRun={vi.fn()} />) })
    await flush()
    const selector = container.querySelector<HTMLSelectElement>('select[aria-label="Current run"]')!
    expect(selector.selectedOptions[0].textContent).toContain('RUNNING')
    await click(buttonNamed('Pause'))
    await confirmRunAction('Pause run')
    expect(selector.selectedOptions[0].textContent).toContain('RUNNING')
    await act(async () => { resolvePause?.(jsonResponse({})); await Promise.resolve() })
    await flush()
    expect(buttonNamed('Resume')).toBeDefined()
    expect(selector.selectedOptions[0].textContent).toContain('PAUSED')
    expect(Array.from(selector.options).find(option => option.value === other.id)?.textContent).toContain('RUNNING')
    await click(buttonNamed('Resume'))
    await confirmRunAction('Resume run')
    await flush()
    expect(selector.selectedOptions[0].textContent).toContain('RUNNING')
    expect(buttonNamed('Pause')).toBeDefined()
  })

  it('does not apply a late pause response to the newly selected run', async () => {
    const runA = buildLiveVuserTest()
    const runB = { ...buildLiveVuserTest(), id: 'run-b', name: 'Second run' }
    let resolvePause: ((response: Response) => void) | undefined
    vi.spyOn(globalThis, 'fetch').mockImplementation(input => requestUrl(input).endsWith('/pause')
      ? new Promise(resolve => { resolvePause = resolve }) : Promise.resolve(jsonResponse({})))
    await act(async () => { root.render(<CommandCenterPrototype testId={runA.id} initialTest={runA} />) })
    await flush()
    await click(buttonNamed('Pause'))
    await confirmRunAction('Pause run')
    await act(async () => { root.render(<CommandCenterPrototype testId={runB.id} initialTest={runB} />) })
    await flush()
    await act(async () => { resolvePause?.(jsonResponse({})); await Promise.resolve() })
    await flush()
    expect(container.textContent).toContain('Second run')
    expect(buttonNamed('Pause')).toBeDefined()
    expect(container.textContent).not.toContain('Run paused at the next action boundary')
  })

  it('routes even a single discovered run through the supplied navigation callback', async () => {
    const onSelectRun = vi.fn()
    const run = buildLiveVuserTest()
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({ tests: [run], total: 1 }))
    await act(async () => { root.render(<CommandCenterPrototype projectId="project-1" releaseId="release-1" onSelectRun={onSelectRun} />) })
    await flush()
    expect(container.querySelector('[aria-label="Active run overview"]')).not.toBeNull()
    expect(onSelectRun).not.toHaveBeenCalled()
    expect(fetchMock.mock.calls.some(([input]) => requestUrl(input).includes('release_id=release-1'))).toBe(true)
    await click(buttonNamed('Live VUser Checkout'))
    expect(onSelectRun).toHaveBeenCalledWith(run.id)
    expect(container.querySelector('[aria-label="Command center run controls"]')).toBeNull()
  })

  it('distinguishes catalog failure from empty, preserves the last list, and retries', async () => {
    let fails = true
    const onSelectRun = vi.fn()
    const run = buildLiveVuserTest()
    vi.spyOn(globalThis, 'fetch').mockImplementation(() => fails
      ? Promise.resolve(new Response(JSON.stringify({ error: 'Catalog unavailable' }), { status: 503, headers: { 'Content-Type': 'application/json' } }))
      : Promise.resolve(jsonResponse({ tests: [run], total: 1 })))
    await act(async () => { root.render(<CommandCenterPrototype projectId="project-1" onSelectRun={onSelectRun} />) })
    await flush()
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Active runs could not be determined')
    expect(container.textContent).not.toContain('No active runs')
    expect(container.textContent).not.toContain('Open analysis')
    fails = false
    await click(buttonNamed('Retry active runs'))
    await flush()
    expect(container.textContent).toContain(run.name)
    expect(container.querySelector('[role="alert"]')).toBeNull()
    fails = true
    await click(buttonNamed('Refresh runs'))
    await flush()
    expect(container.textContent).toContain(run.name)
    expect(container.textContent).toContain('Showing the last successful list')
    expect(container.textContent).toContain('Last updated')
    fails = false
    await click(buttonNamed('Retry active runs'))
    await flush()
    expect(container.querySelector('[role="alert"]')).toBeNull()
  })

  it('provides permission-aware empty actions and resolves missing release before Results', async () => {
    const onNewTest = vi.fn()
    const onResults = vi.fn()
    const onSelectRelease = vi.fn()
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({ tests: [], total: 0 }))
    await act(async () => { root.render(<CommandCenterPrototype projectId="project-1" onSelectRun={vi.fn()} onOpenResults={onResults}
      overviewActions={{ onNewTest, newTestDisabledReason: 'Viewer cannot create runs', onSelectRelease, releases: [] }} />) })
    await flush()
    expect(buttonNamed('New run').disabled).toBe(true)
    expect(buttonNamed('Open Results').disabled).toBe(true)
    expect(container.textContent).toContain('No releases are available')
    expect(container.textContent).not.toContain('Open analysis')
    await click(buttonNamed('New run'))
    expect(onNewTest).not.toHaveBeenCalled()
    await click(buttonNamed('Open Results'))
    expect(onResults).not.toHaveBeenCalled()
  })

  it('shows the empty state (not the prototype run) when discovery finds no live runs', async () => {
    const openResults = vi.fn()
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({ tests: [], count: 0 }))

    await act(async () => {
      root.render(<CommandCenterPrototype projectId="project-1" onOpenResults={openResults} />)
    })
    await flush()

    expect(container.textContent).toContain('No active runs')
    expect(container.textContent).toContain('Start a new run or choose a saved scenario.')
    expect(container.textContent).toContain('Open Results')
    expect(container.textContent).not.toContain('Checkout Peak Soak - Command Center Prototype')
    expect(container.querySelector('[aria-label="Command center run controls"]')).toBeNull()
    expect(container.querySelector('[aria-label="Active run overview"]')).not.toBeNull()

    await click(buttonNamed('Open Results'))

    expect(openResults).toHaveBeenCalledOnce()
  })

  it('auto-selects the only live run when opened without a testId', async () => {
    const liveRun = buildLiveVuserTest()
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
      const url = requestUrl(input)
      if (url.includes('/tests/live-vuser-1/')) return Promise.resolve(jsonResponse({}))
      if (url.includes('/tests/live-vuser-1')) return Promise.resolve(jsonResponse(liveRun))
      if (url.includes('/tests')) return Promise.resolve(jsonResponse({ tests: [liveRun], count: 1 }))
      return Promise.resolve(jsonResponse({}))
    })

    await act(async () => {
      root.render(<CommandCenterPrototype projectId="project-1" />)
    })
    await flush()

    expect(container.querySelector('[aria-label="Active run overview"]')).toBeNull()
    expect(container.textContent).toContain('Live VUser Checkout')
    expect(container.querySelector('[aria-label="Command center run controls"]')).not.toBeNull()
    const discoveryURL = fetchMock.mock.calls
      .map(([input]) => requestUrl(input))
      .find(url => url.includes('/tests?'))
    expect(discoveryURL).toContain('project_id=project-1')
    expect(discoveryURL).toContain('summary=true')
    expect(discoveryURL).toContain('active_only=true')
    expect(discoveryURL).toContain('limit=200')
    expect(discoveryURL).toContain('offset=0')
  })

  it('shows alerts for a run discovered after opening the unscoped command center', async () => {
    const liveRun = buildLiveVuserTest()
    vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
      const url = requestUrl(input)
      if (url.includes('/tests/live-vuser-1/')) return Promise.resolve(jsonResponse({}))
      if (url.includes('/tests/live-vuser-1')) return Promise.resolve(jsonResponse(liveRun))
      if (url.includes('/tests')) return Promise.resolve(jsonResponse({ tests: [liveRun], count: 1 }))
      return Promise.resolve(jsonResponse({}))
    })
    const baseAlert = {
      metric: 'p99_ms', value: 900, threshold: 500,
      firstSeenAt: '2026-08-04T12:00:00Z', lastSeenAt: '2026-08-04T12:00:00Z',
      acknowledged: false, active: true,
      occurrences: 1,
    }

    await act(async () => {
      root.render(<CommandCenterPrototype
        projectId="project-1"
        thresholdAlerts={[
          { ...baseAlert, key: 'live:p99', testId: 'live-vuser-1', peakValue: 900 },
          { ...baseAlert, key: 'other:p99', testId: 'other-run', value: 1200, peakValue: 1200 },
        ]}
      />)
    })
    await flush()

    const streamPanel = container.querySelector('[aria-label="Run event stream"]')!
    expect(streamPanel.textContent).toContain('P99 latency 900 ms exceeded threshold 500 ms')
    expect(container.textContent).not.toContain('P99 latency 1,200 ms')
    expect(container.textContent).not.toContain('P99 latency 1200 ms')
    expect(buttonNamed('Alerts (1 unacknowledged)')).toBeDefined()
  })

  it('opens the Test Notes dialog from the run controls', async () => {
    const liveRun = buildLiveVuserTest()
    vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
      const url = requestUrl(input)
      if (url.includes('/tests/live-vuser-1/notes')) {
        return Promise.resolve(jsonResponse({ test_id: 'live-vuser-1', notes: [] }))
      }
      if (url.includes('/tests/live-vuser-1/')) return Promise.resolve(jsonResponse({}))
      if (url.includes('/tests/live-vuser-1')) return Promise.resolve(jsonResponse(liveRun))
      return Promise.resolve(jsonResponse({}))
    })

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" />)
    })
    await flush()

    await click(buttonNamed('Run notes'))
    await flush()

    expect(container.querySelector('.test-notes-dialog')).not.toBeNull()
    expect(container.textContent).toContain('No notes yet')
  })

  it('shows a picker when several live runs exist and opens the chosen one', async () => {
    const runA: TestSummary = { ...buildLiveVuserTest(), id: 'run-a', name: 'Checkout Soak' }
    const runB: TestSummary = { ...buildLiveVuserTest(), id: 'run-b', name: 'Search Spike' }
    vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
      const url = requestUrl(input)
      if (url.includes('/tests/run-a/')) return Promise.resolve(jsonResponse({}))
      if (url.includes('/tests/run-a')) return Promise.resolve(jsonResponse(runA))
      if (url.includes('/tests')) return Promise.resolve(jsonResponse({ tests: [runA, runB], count: 2 }))
      return Promise.resolve(jsonResponse({}))
    })

    await act(async () => {
      root.render(<CommandCenterPrototype projectId="project-1" />)
    })
    await flush()

    // Multiple live runs => no guessing; a picker is shown.
    expect(container.textContent).toContain('Active runs')
    expect(container.textContent).toContain('2 active runs')
    expect(container.textContent).toContain('Checkout Soak')
    expect(container.textContent).toContain('Search Spike')
    expect(container.querySelector('[aria-label="Active run overview"]')).not.toBeNull()

    await click(buttonNamed('Checkout Soak'))
    await flush()

    expect(container.querySelector('[aria-label="Active run overview"]')).toBeNull()
    expect(container.textContent).toContain('Checkout Soak')
  })

  it('discovers queued and reserved runs so operators can start or abort them', async () => {
    const queued: TestSummary = { ...buildLiveVuserTest(), id: 'queued-run', name: 'Queued Checkout', status: 'QUEUED' }
    const reserved: TestSummary = { ...buildLiveVuserTest(), id: 'reserved-run', name: 'Reserved Checkout', status: 'RESERVED' }
    vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
      const url = requestUrl(input)
      if (url.includes('/tests')) return Promise.resolve(jsonResponse({ tests: [queued, reserved], count: 2 }))
      return Promise.resolve(jsonResponse({}))
    })

    await act(async () => {
      root.render(<CommandCenterPrototype projectId="project-1" />)
    })
    await flush()

    expect(container.textContent).toContain('Queued Checkout')
    expect(container.textContent).toContain('Reserved Checkout')
  })

  it('does not auto-discover runs until a project scope is available', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({ tests: [], count: 0 }))

    await act(async () => {
      root.render(<CommandCenterPrototype />)
    })
    await flush()

    expect(fetchMock).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Choose a workspace')
  })

  it('ignores discovery results from the previous project scope', async () => {
    const runA: TestSummary = { ...buildLiveVuserTest(), id: 'run-a', name: 'Project A Run' }
    const runB: TestSummary = { ...buildLiveVuserTest(), id: 'run-b', name: 'Project B Run' }
    let resolveProjectA: ((response: Response) => void) | undefined
    vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
      const url = requestUrl(input)
      if (url.includes('/tests/run-b')) return Promise.resolve(jsonResponse(runB))
      if (url.includes('project_id=project-a')) {
        return new Promise(resolve => { resolveProjectA = resolve })
      }
      if (url.includes('project_id=project-b')) {
        return Promise.resolve(jsonResponse({ tests: [runB], count: 1 }))
      }
      return Promise.resolve(jsonResponse({}))
    })

    await act(async () => {
      root.render(<CommandCenterPrototype projectId="project-a" />)
      await Promise.resolve()
    })
    await act(async () => {
      root.render(<CommandCenterPrototype projectId="project-b" />)
    })
    await flush()
    expect(container.textContent).toContain('Project B Run')

    await act(async () => {
      resolveProjectA?.(jsonResponse({ tests: [runA], count: 1 }))
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(container.textContent).toContain('Project B Run')
    expect(container.textContent).not.toContain('Project A Run')
  })

  it('returns to discovery when an auto-selected run becomes terminal', async () => {
    const runA: TestSummary = { ...buildLiveVuserTest(), id: 'run-a', name: 'Finishing Run' }
    const runB: TestSummary = { ...buildLiveVuserTest(), id: 'run-b', name: 'Replacement Run' }
    let discoveryCalls = 0
    vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
      const url = requestUrl(input)
      if (url.includes('/tests/run-a')) return Promise.resolve(jsonResponse({ ...runA, status: 'COMPLETE' }))
      if (url.includes('/tests/run-b')) return Promise.resolve(jsonResponse(runB))
      if (url.includes('/tests')) {
        discoveryCalls += 1
        return Promise.resolve(jsonResponse({ tests: [discoveryCalls === 1 ? runA : runB], count: 1 }))
      }
      return Promise.resolve(jsonResponse({}))
    })

    await act(async () => {
      root.render(<CommandCenterPrototype projectId="project-1" />)
    })
    await flush(12)

    expect(discoveryCalls).toBeGreaterThanOrEqual(2)
    expect(container.textContent).toContain('Replacement Run')
    expect(container.textContent).not.toContain('Finishing Run')
  })

  it('continues polling an explicitly routed terminal run until its archive appears', async () => {
    vi.useFakeTimers()
    const onOpenArchive = vi.fn()
    const terminalRun: TestSummary = {
      id: 'late-archive',
      name: 'Late Archive Run',
      status: 'FAILED',
      total_vusers: 5,
      duration: '1m',
      created_at: '2026-06-08T13:00:00Z',
      ended_at: '2026-06-08T13:01:00Z',
      groups: [{
        name: 'Checkout',
        protocol: 'http',
        script_id: 'script-1',
        script_name: 'Checkout',
        vusers: 5,
      }],
    }
    let testPollCalls = 0
    let archiveReady = false
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = new URL(requestUrl(input), 'http://localhost')
      if (url.pathname === '/api/v1/tests/late-archive') {
        testPollCalls += 1
        return jsonResponse(!archiveReady ? terminalRun : {
          ...terminalRun,
          archive: {
            test_id: 'late-archive',
            schema_version: '1.0',
            archive_path: '/archives/late-archive',
            manifest_path: '/archives/late-archive/manifest.json',
            transaction_count: 0,
            resource_sample_count: 0,
            interval_summary_count: 0,
            created_at: '2026-06-08T13:01:00Z',
            completed_at: '2026-06-08T13:01:02Z',
          },
        })
      }
      return jsonResponse({})
    })

    await act(async () => {
      root.render(<CommandCenterPrototype testId="late-archive" onOpenArchive={onOpenArchive} />)
      await Promise.resolve()
      await Promise.resolve()
    })
    await flush()

    const initialTestPollCalls = testPollCalls
    expect(initialTestPollCalls).toBeGreaterThanOrEqual(1)
    expect(container.textContent).not.toContain('Open results archive')

    archiveReady = true
    await act(async () => {
      vi.advanceTimersByTime(2000)
      await Promise.resolve()
      await Promise.resolve()
    })
    await flush()

    expect(testPollCalls).toBeGreaterThan(initialTestPollCalls)
    expect(container.textContent).toContain('Open results archive')

    const completedTestPollCalls = testPollCalls

    await act(async () => {
      vi.advanceTimersByTime(4000)
      await Promise.resolve()
    })
    expect(testPollCalls).toBe(completedTestPollCalls)
  })

  it('offers an in-place archive check after terminal polling times out', async () => {
    vi.useFakeTimers()
    const terminalRun: TestSummary = {
      id: 'late-archive-retry',
      name: 'Late Archive Retry Run',
      status: 'FAILED',
      total_vusers: 5,
      duration: '1m',
      created_at: '2026-06-08T13:00:00Z',
      ended_at: '2026-06-08T13:01:00Z',
      groups: [],
    }
    let archiveReady = false
    let testPollCalls = 0
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = new URL(requestUrl(input), 'http://localhost')
      if (url.pathname === '/api/v1/tests/late-archive-retry') {
        testPollCalls += 1
        return jsonResponse(archiveReady ? {
          ...terminalRun,
          archive: {
            test_id: terminalRun.id,
            schema_version: '1.0',
            archive_path: '/archives/late-archive-retry',
            manifest_path: '/archives/late-archive-retry/manifest.json',
            transaction_count: 0,
            resource_sample_count: 0,
            interval_summary_count: 0,
            created_at: '2026-06-08T13:01:00Z',
            completed_at: '2026-06-08T13:03:01Z',
          },
        } : terminalRun)
      }
      return jsonResponse({})
    })

    await act(async () => {
      root.render(<CommandCenterPrototype testId={terminalRun.id} onOpenArchive={vi.fn()} />)
    })
    await flush()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(EXECUTION_ARCHIVE_FINALIZATION_TIMEOUT_MS)
    })

    expect(container.textContent).toContain('No saved archive is available and publication progress is unknown')
    const callsAtTimeout = testPollCalls
    archiveReady = true
    const checkAgain = buttonNamed('Check again')
    await act(async () => {
      checkAgain.click()
      checkAgain.click()
      await Promise.resolve()
      await Promise.resolve()
    })
    await flush()

    expect(testPollCalls).toBe(callsAtTimeout + 1)
    expect(container.textContent).toContain('Open results archive')
    expect(container.textContent).not.toContain('Check again')
  })

  it('restores every archived transaction series after a completed run reload and scopes them to the selected groups', async () => {
    const terminalRun: TestSummary = {
      id: 'completed-transactions',
      name: 'Completed transaction run',
      status: 'COMPLETE',
      total_vusers: 6,
      duration: '25s',
      created_at: '2026-06-08T13:00:00Z',
      ended_at: '2026-06-08T13:00:25Z',
      groups: [{
        name: 'smoke',
        protocol: 'http',
        script_id: 'script-1',
        script_name: 'Multi transaction script',
        vusers: 3,
      }, {
        name: 'browse',
        protocol: 'http',
        script_id: 'script-2',
        script_name: 'Second transaction script',
        vusers: 3,
      }],
      archive: {
        test_id: 'completed-transactions',
        schema_version: 'apexload.archive.v2',
        archive_path: '/archives/completed-transactions',
        manifest_path: '/archives/completed-transactions/manifest.json',
        transaction_count: 24,
        resource_sample_count: 1,
        interval_summary_count: 1,
        created_at: '2026-06-08T13:00:00Z',
        completed_at: '2026-06-08T13:00:25Z',
      },
    }
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = new URL(requestUrl(input), 'http://localhost')
      if (url.pathname === '/api/v1/tests/completed-transactions/archive/summaries') {
        const selectedGroups = url.searchParams.getAll('groups')
        return jsonResponse({
          ...(selectedGroups.length > 0 ? { filters: { groups: selectedGroups } } : {}),
          summaries: [{
            timestamp: '2026-06-08T13:00:24Z',
            test_id: terminalRun.id,
            test_name: terminalRun.name,
            active_vusers: 3,
            tps: 24,
            avg_response_ms: 10,
            error_pct: 0,
            total_transactions: 24,
            total_errors: 0,
            p50_ms: 8,
            p90_ms: 12,
            p95_ms: 14,
            p99_ms: 16,
            // The server scopes the series to the selected groups: smoke runs
            // Login and browse runs Search.
            groups: Object.fromEntries([
              ['smoke', { vusers: 3, tps: 12, avg_response_ms: 8, transactions: 12, errors: 0 }],
              ['browse', { vusers: 3, tps: 12, avg_response_ms: 12, transactions: 12, errors: 0 }],
            ].filter(([name]) => selectedGroups.length === 0 || selectedGroups.includes(name as string))),
            transactions: Object.fromEntries([
              ['Login', { name: 'Login', tps: 12, count: 12, errors: 0, avg_ms: 8, groups: ['smoke'] }],
              ['Search', { name: 'Search', tps: 12, count: 12, errors: 0, avg_ms: 12, groups: ['browse'] }],
            ].filter(([, tx]) => selectedGroups.length === 0 || (tx as { groups: string[] }).groups.some(group => selectedGroups.includes(group)))),
          }],
        })
      }
      return jsonResponse({})
    })

    await act(async () => {
      root.render(<CommandCenterPrototype testId={terminalRun.id} initialTest={terminalRun} history={[]} />)
    })
    await flush()
    await click(buttonNamed('Graph Wall'))
    await flush()

    const responseTimeChart = container.querySelector('[aria-label^="Response Time (ms) chart."]')
    const tpsChart = container.querySelector('[aria-label^="Transactions Per Second chart."]')
    expect(responseTimeChart?.getAttribute('aria-label')).toContain('Transaction · Login')
    expect(responseTimeChart?.getAttribute('aria-label')).toContain('Transaction · Search')
    expect(tpsChart?.getAttribute('aria-label')).toContain('Transaction · Login')
    expect(tpsChart?.getAttribute('aria-label')).toContain('Transaction · Search')

    await click(buttonWithin(container.querySelector('[data-testid="command-center-right-rail"]')!, 'Groups'))
    const groupSelection = container.querySelector('[aria-label="Group selection"]')
    const smokeVisibility = groupSelection?.querySelector<HTMLButtonElement>('[aria-label="smoke graph visibility"]')
    expect(smokeVisibility).not.toBeNull()
    await click(smokeVisibility!)
    await flush()

    // Only browse is selected: its transaction and its own group line stay.
    expect(responseTimeChart?.getAttribute('aria-label')).not.toContain('Transaction · Login')
    expect(responseTimeChart?.getAttribute('aria-label')).toContain('Transaction · Search')
    expect(tpsChart?.getAttribute('aria-label')).not.toContain('Transaction · Login')
    expect(tpsChart?.getAttribute('aria-label')).toContain('Transaction · Search')
    expect(tpsChart?.getAttribute('aria-label')).toContain('browse')
    expect(tpsChart?.getAttribute('aria-label')).not.toContain('smoke')

    await click(smokeVisibility!)
    await flush()

    expect(responseTimeChart?.getAttribute('aria-label')).toContain('Transaction · Login')
    expect(responseTimeChart?.getAttribute('aria-label')).toContain('Transaction · Search')
    expect(tpsChart?.getAttribute('aria-label')).toContain('Transaction · Login')
    expect(tpsChart?.getAttribute('aria-label')).toContain('Transaction · Search')
    expect(fetchMock.mock.calls.some(([input]) => {
      const url = new URL(requestUrl(input), 'http://localhost')
      return url.pathname.endsWith('/archive/summaries') && url.searchParams.get('sample_limit') === '5000'
    })).toBe(true)
  })

  it('tells an ended run\'s Graph Wall live waterfall that the run ended, not that no transaction completed', async () => {
    // The lazy chunk resolves inside the render's act().
    await import('./LiveWaterfallPanel')
    const ended: TestSummary = {
      id: 'ended-waterfall', name: 'Ended waterfall run', status: 'COMPLETE', total_vusers: 2, duration: '1m',
      created_at: '2026-06-08T13:00:00Z', ended_at: '2026-06-08T13:01:00Z',
      groups: [{ name: 'smoke', protocol: 'http', script_id: 'script-1', script_name: 'Login script', vusers: 2 }],
      // The controller compacts an ended run's live tail: no per-transaction breakdown.
      live_metrics: { timestamp: '2026-06-08T13:01:00Z', active_vusers: 0, tps: 0, avg_response_ms: 10, error_pct: 0, total_transactions: 4000, total_errors: 0, p50_ms: 8, p90_ms: 12, p95_ms: 16, p99_ms: 20 },
    }
    const endedHistory = [0, 1000, 2000].map(offset => ({ time: '', timestampMs: Date.parse('2026-06-08T13:00:57Z') + offset, vusers: 2, tps: 60, avgMs: 10, errorPct: 0, p50: 8, p90: 12, p99: 20 }) as MetricsHistoryPoint)
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => jsonResponse({}))
    await act(async () => {
      root.render(<CommandCenterPrototype testId={ended.id} initialTest={ended} history={endedHistory} />)
    })
    await flush()
    await click(buttonNamed('Graph Wall'))
    await flush()
    const infrastructure = Array.from(container.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(b => b.textContent?.includes('Infrastructure'))
    expect(infrastructure, Array.from(container.querySelectorAll('button')).map(b => `${b.getAttribute('role')}:${b.textContent}`).join(' / ')).toBeDefined()
    await click(infrastructure!)
    await flush()
    const card = container.querySelector('[data-chart-id="tx_live_waterfall"]')
    expect(card, Array.from(container.querySelectorAll('[data-chart-id]')).map(c => c.getAttribute('data-chart-id')).join(',')).not.toBeNull()
    expect(card?.textContent).toContain(LIVE_WATERFALL_FINISHED_EMPTY_TEXT)
    expect(card?.textContent).not.toContain('No transactions completed in the latest window.')
  })

  it('keeps hidden groups\' transactions off the graphs when the archive ignores the group filter', async () => {
    const terminalRun: TestSummary = {
      id: 'unfiltered-archive',
      name: 'Unfiltered archive run',
      status: 'COMPLETE',
      total_vusers: 6,
      duration: '25s',
      created_at: '2026-06-08T13:00:00Z',
      ended_at: '2026-06-08T13:00:25Z',
      groups: [
        { name: 'smoke', protocol: 'http', script_id: 'script-1', script_name: 'Login script', vusers: 3 },
        { name: 'browse', protocol: 'http', script_id: 'script-2', script_name: 'Search script', vusers: 3 },
      ],
      archive: {
        test_id: 'unfiltered-archive',
        schema_version: 'apexload.archive.v2',
        archive_path: '/archives/unfiltered-archive',
        manifest_path: '/archives/unfiltered-archive/manifest.json',
        transaction_count: 2,
        resource_sample_count: 1,
        interval_summary_count: 1,
        created_at: '2026-06-08T13:00:00Z',
        completed_at: '2026-06-08T13:00:25Z',
      },
    }
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = new URL(requestUrl(input), 'http://localhost')
      if (url.pathname === '/api/v1/tests/unfiltered-archive/archive/summaries') {
        // An older server: no filters echo and no per-group fields, so the
        // view rebuilds the selected groups from raw transactions.
        return jsonResponse({
          summaries: [{
            timestamp: '2026-06-08T13:00:24Z',
            test_id: terminalRun.id,
            test_name: terminalRun.name,
            active_vusers: 6,
            tps: 24,
            avg_response_ms: 10,
            error_pct: 0,
            total_transactions: 24,
            total_errors: 0,
            transactions: {
              Login: { name: 'Login', tps: 12, count: 12, errors: 0, avg_ms: 8 },
              Search: { name: 'Search', tps: 12, count: 12, errors: 0, avg_ms: 12 },
            },
          }],
        })
      }
      if (url.pathname === '/api/v1/tests/unfiltered-archive/archive/transactions') {
        const group = url.searchParams.get('group')
        const transactions = group === 'browse'
          ? [{ timestamp: '2026-06-08T13:00:23Z', test_id: terminalRun.id, test_name: terminalRun.name, group: 'browse', action_name: 'Search', duration_ms: 12, success: true }]
          : []
        return jsonResponse({ transactions, total: transactions.length })
      }
      return jsonResponse({})
    })

    await act(async () => {
      root.render(<CommandCenterPrototype testId={terminalRun.id} initialTest={terminalRun} history={[]} />)
    })
    await flush()
    await click(buttonNamed('Graph Wall'))
    await flush()

    const tpsChart = container.querySelector('[aria-label^="Transactions Per Second chart."]')
    expect(tpsChart?.getAttribute('aria-label')).toContain('Transaction · Login')

    await click(buttonWithin(container.querySelector('[data-testid="command-center-right-rail"]')!, 'Groups'))
    await click(container.querySelector<HTMLButtonElement>('[aria-label="smoke graph visibility"]')!)
    await flush()

    expect(tpsChart?.getAttribute('aria-label')).not.toContain('Transaction · Login')
    expect(tpsChart?.getAttribute('aria-label')).toContain('Transaction · Search')
    expect(tpsChart?.getAttribute('aria-label')).toContain('browse')
  })

  describe('refreshScopedLiveHistory', () => {
    const startMs = Date.parse('2026-06-08T13:00:00Z')
    const point = (second: number, groups: string[] = ['browse']) => ({
      timestamp: new Date(startMs + second * 1000).toISOString(),
      active_vusers: 3,
      tps: 5,
      avg_response_ms: 100,
      error_pct: 0,
      total_transactions: second,
      total_errors: 0,
      p50_ms: 90,
      p90_ms: 110,
      p95_ms: 115,
      p99_ms: 120,
      groups: Object.fromEntries(groups.map(name => [name, { name, vusers: 3, transactions: second, errors: 0, tps: 5, avg_response_ms: 100, p50_ms: 90, p90_ms: 110, p99_ms: 120 }])),
    })
    const answer = (seconds: number[], groups?: string[]) => ({ metrics: point(seconds[seconds.length - 1] ?? 0, groups), history: seconds.map(second => point(second, groups)) })
    const honors = (metrics?: { groups?: Record<string, unknown> }) => Object.keys(metrics?.groups || {}).length > 0 && Object.keys(metrics?.groups || {}).every(name => name === 'browse')
    const seconds = (state: ScopedLiveHistory) => state.history.map(entry => ((entry.timestampMs ?? 0) - startMs) / 1000)

    it('loads the whole window first, then only the points since the last one', async () => {
      let retained: ScopedLiveHistory | null = null
      const fetchHistory = vi.fn(async (since?: string) => since
        ? answer([2, 3, 4])
        : answer([0, 1, 2]))

      retained = await refreshScopedLiveHistory(() => retained, fetchHistory, honors)
      expect(fetchHistory).toHaveBeenLastCalledWith(undefined)
      expect(seconds(retained)).toEqual([0, 1, 2])

      retained = await refreshScopedLiveHistory(() => retained, fetchHistory, honors)
      expect(fetchHistory).toHaveBeenLastCalledWith(new Date(startMs + 2000).toISOString())
      // The repeated last point is merged, not doubled.
      expect(seconds(retained)).toEqual([0, 1, 2, 3, 4])
      expect(retained.honored).toBe(true)
    })

    it('asks for the whole window again when the answer changes from unfiltered to filtered', async () => {
      // Before the selected group reported, the server's answer named no groups.
      let retained: ScopedLiveHistory | null = { honored: false, history: [0, 1, 2].map(second => mapExecutionMetricToHistoryPoint(point(second, []))) }
      const fetchHistory = vi.fn(async (since?: string) => since ? answer([3]) : answer([0, 1, 2, 3]))

      retained = await refreshScopedLiveHistory(() => retained, fetchHistory, honors)

      expect(fetchHistory).toHaveBeenCalledTimes(2)
      expect(fetchHistory).toHaveBeenLastCalledWith()
      expect(retained.honored).toBe(true)
      expect(seconds(retained)).toEqual([0, 1, 2, 3])
    })

    it('asks for the whole window again when the answer changes from filtered to unfiltered', async () => {
      let retained: ScopedLiveHistory | null = { honored: true, history: [0, 1].map(second => mapExecutionMetricToHistoryPoint(point(second))) }
      const fetchHistory = vi.fn(async (since?: string) => since ? answer([2], []) : answer([0, 1, 2], []))

      retained = await refreshScopedLiveHistory(() => retained, fetchHistory, honors)

      expect(fetchHistory).toHaveBeenCalledTimes(2)
      expect(retained.honored).toBe(false)
      expect(seconds(retained)).toEqual([0, 1, 2])
    })

    it('keeps the newest points within the limit', async () => {
      let retained: ScopedLiveHistory | null = null
      retained = await refreshScopedLiveHistory(() => retained, async () => answer([0, 1, 2, 3, 4]), honors, 3)
      expect(seconds(retained)).toEqual([2, 3, 4])
    })
  })

  it.each([
    ['a run to its iterations', { duration: '', termination_mode: 'iterations', start_delay: '1m' }],
    ['a run without a duration', { duration: '', start_delay: '2m' }],
  ] as const)('keeps an hour-long display window for %s', async (_label, schedule) => {
    const run: TestSummary = { ...buildLiveVuserTest(), ...schedule }
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    await act(async () => {
      root.render(<CommandCenterPrototype testId={run.id} initialTest={run} history={[]} />)
    })
    await flush()
    await click(buttonNamed('Graph Wall'))
    await flush()

    // Its start delay is no schedule: the window keeps the hour, then All.
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Graph display window"]')?.max).toBe('61')
  })

  it('shows a selected-group answer that lands after a newer refresh skipped', async () => {
    const startedMs = Date.parse('2026-06-08T13:00:00Z')
    const livePoint = (index: number, names: string[], vusers: number) => ({
      timestamp: new Date(startedMs + index * 1000).toISOString(),
      active_vusers: vusers,
      tps: 10,
      avg_response_ms: 100,
      error_pct: 0,
      total_transactions: index * 10,
      total_errors: 0,
      p50_ms: 90,
      p90_ms: 110,
      p95_ms: 115,
      p99_ms: 120,
      groups: Object.fromEntries(names.map(name => [name, { name, vusers: 3, transactions: index * 5, errors: 0, tps: 5, avg_response_ms: 100, p50_ms: 90, p90_ms: 110, p99_ms: 120 }])),
    })
    const allNames = ['smoke', 'browse']
    const runAt = (index: number): TestSummary => ({
      ...buildLiveVuserTest(),
      id: 'slow-scoped-run',
      duration: '30m',
      started_at: '2026-06-08T13:00:00Z',
      groups: allNames.map(name => ({ name, protocol: 'http', script_id: `script-${name}`, script_name: name, vusers: 3 })),
      live_metrics: livePoint(index, allNames, 6),
    })
    const history = Array.from({ length: 10 }, (_, index) => mapExecutionMetricToHistoryPoint(livePoint(index, allNames, 6)))
    let releaseScoped: (() => void) | undefined
    let scopedRequests = 0
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = new URL(requestUrl(input), 'http://localhost')
      if (url.pathname === '/api/v1/tests/slow-scoped-run/metrics') {
        scopedRequests += 1
        // The server's answer for browse alone: 7 VUsers, where the page's own
        // estimate from the group fields would be 3.
        await new Promise<void>(resolve => { releaseScoped = resolve })
        const points = Array.from({ length: 10 }, (_, index) => livePoint(index, ['browse'], 7))
        return jsonResponse({ metrics: points[points.length - 1], history: points })
      }
      return jsonResponse({})
    })

    await act(async () => {
      root.render(<CommandCenterPrototype testId="slow-scoped-run" initialTest={runAt(9)} history={history} />)
    })
    await flush()
    await click(buttonNamed('Graph Wall'))
    await flush()
    await click(buttonWithin(container.querySelector('[data-testid="command-center-right-rail"]')!, 'Groups'))
    await click(container.querySelector<HTMLButtonElement>('[aria-label="smoke graph visibility"]')!)
    await flush()
    expect(scopedRequests).toBe(1)

    // A new live sample re-runs the refresh while the first answer is out: it
    // skips, and the first answer must still reach the graphs.
    await act(async () => {
      root.render(<CommandCenterPrototype testId="slow-scoped-run" initialTest={runAt(10)} history={history} />)
    })
    await flush()
    expect(scopedRequests).toBe(1)
    await act(async () => { releaseScoped?.() })
    await flush()

    expect(container.querySelector('.command-runtime-graphs')?.getAttribute('data-load-impact-vuser-range')).toBe('7-7')
  })

  it('keeps the newer selected-group answer when an older one lands after it', async () => {
    const startedMs = Date.parse('2026-06-08T13:00:00Z')
    const livePoint = (index: number, names: string[], vusers: number) => ({
      timestamp: new Date(startedMs + index * 1000).toISOString(),
      active_vusers: vusers,
      tps: 10,
      avg_response_ms: 100,
      error_pct: 0,
      total_transactions: index * 10,
      total_errors: 0,
      p50_ms: 90,
      p90_ms: 110,
      p95_ms: 115,
      p99_ms: 120,
      groups: Object.fromEntries(names.map(name => [name, { name, vusers: 3, transactions: index * 5, errors: 0, tps: 5, avg_response_ms: 100, p50_ms: 90, p90_ms: 110, p99_ms: 120 }])),
    })
    const allNames = ['smoke', 'browse', 'checkout']
    const run: TestSummary = {
      ...buildLiveVuserTest(),
      id: 'reordered-scoped-run',
      duration: '30m',
      started_at: '2026-06-08T13:00:00Z',
      groups: allNames.map(name => ({ name, protocol: 'http', script_id: `script-${name}`, script_name: name, vusers: 3 })),
      live_metrics: livePoint(9, allNames, 9),
    }
    const history = Array.from({ length: 10 }, (_, index) => mapExecutionMetricToHistoryPoint(livePoint(index, allNames, 9)))
    const pending: Array<{ groups: string; release: (vusers: number) => void }> = []
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = new URL(requestUrl(input), 'http://localhost')
      if (url.pathname === '/api/v1/tests/reordered-scoped-run/metrics') {
        const groups = url.searchParams.get('groups') || ''
        const answer = await new Promise<number>(resolve => { pending.push({ groups, release: resolve }) })
        const points = Array.from({ length: 10 }, (_, index) => livePoint(index, groups.split(','), 9))
        // Each answer's latest metrics say which answer it is.
        return jsonResponse({ metrics: { ...points[points.length - 1], telemetry: { dropped_results: answer } }, history: points })
      }
      return jsonResponse({})
    })
    const visibility = (name: string) => container.querySelector<HTMLButtonElement>(`[aria-label="${name} graph visibility"]`)!

    await act(async () => {
      root.render(<CommandCenterPrototype testId={run.id} initialTest={run} history={history} />)
    })
    await flush()
    await click(buttonNamed('Graph Wall'))
    await flush()
    await click(buttonWithin(container.querySelector('[data-testid="command-center-right-rail"]')!, 'Groups'))
    // Browse and checkout (first request), checkout alone, then browse and
    // checkout again (second request) while the first is still out.
    await click(visibility('smoke'))
    await flush()
    await click(visibility('browse'))
    await flush()
    await click(visibility('browse'))
    await flush()
    const browseAndCheckout = pending.filter(request => request.groups === 'browse,checkout')
    expect(browseAndCheckout).toHaveLength(2)

    await act(async () => { browseAndCheckout[1].release(8) })
    await flush()
    await act(async () => { browseAndCheckout[0].release(7) })
    await flush()

    expect(container.textContent).toContain('8 results dropped')
    expect(container.textContent).not.toContain('7 results dropped')
  })

  it('graphs the whole retained live history for all and for selected groups', async () => {
    const startedMs = Date.parse('2026-06-08T13:00:00Z')
    // 400 one-second samples: past the old 300-point scoped fetch, and under the
    // charts' 420-point downsampling target so the count is the retained one.
    const livePoint = (index: number, names: string[]) => ({
      timestamp: new Date(startedMs + index * 1000).toISOString(),
      active_vusers: 6,
      tps: 10,
      avg_response_ms: 100,
      error_pct: 0,
      total_transactions: index * 10,
      total_errors: 0,
      p50_ms: 90,
      p90_ms: 110,
      p95_ms: 115,
      p99_ms: 120,
      groups: Object.fromEntries(names.map(name => [name, { name, vusers: 3, transactions: index * 5, errors: 0, tps: 5, avg_response_ms: 100, p50_ms: 90, p90_ms: 110, p99_ms: 120 }])),
    })
    const allNames = ['smoke', 'browse']
    const liveRun: TestSummary = {
      ...buildLiveVuserTest(),
      id: 'long-live-run',
      duration: '30m',
      started_at: '2026-06-08T13:00:00Z',
      groups: allNames.map(name => ({ name, protocol: 'http', script_id: `script-${name}`, script_name: name, vusers: 3 })),
      live_metrics: livePoint(399, allNames),
    }
    const history = Array.from({ length: 400 }, (_, index) => mapExecutionMetricToHistoryPoint(livePoint(index, allNames)))
    const metricsRequests: URL[] = []
    vi.spyOn(globalThis, 'fetch').mockImplementation(async input => {
      const url = new URL(requestUrl(input), 'http://localhost')
      if (url.pathname === '/api/v1/tests/long-live-run/metrics') {
        metricsRequests.push(url)
        const selected = (url.searchParams.get('groups') || '').split(',').filter(Boolean)
        const since = url.searchParams.get('since')
        const limit = Number(url.searchParams.get('limit') || 3600)
        const points = Array.from({ length: 400 }, (_, index) => livePoint(index, selected))
          .filter(point => !since || Date.parse(point.timestamp) > Date.parse(since))
          .slice(-limit)
        return jsonResponse({ metrics: points[points.length - 1] ?? livePoint(399, selected), history: points })
      }
      return jsonResponse({})
    })

    await act(async () => {
      root.render(<CommandCenterPrototype testId={liveRun.id} initialTest={liveRun} history={history} />)
    })
    await flush()
    await click(buttonNamed('Graph Wall'))
    await flush()

    const sampleCount = () => Number(/ (\d+) samples\./.exec(container.querySelector('[aria-label^="Transactions Per Second chart."]')?.getAttribute('aria-label') ?? '')?.[1] ?? 0)
    expect(sampleCount()).toBe(400)
    // The display window runs to the 30-minute schedule, then All.
    await click(buttonWithin(container.querySelector('[data-testid="command-center-right-rail"]')!, 'Options'))
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Graph display window"]')?.max).toBe('31')

    await click(buttonWithin(container.querySelector('[data-testid="command-center-right-rail"]')!, 'Groups'))
    await click(container.querySelector<HTMLButtonElement>('[aria-label="smoke graph visibility"]')!)
    await flush(10)

    expect(metricsRequests.length).toBeGreaterThan(0)
    expect(metricsRequests[0].searchParams.get('limit')).toBe('5000')
    expect(metricsRequests[0].searchParams.has('since')).toBe(false)
    expect(sampleCount()).toBe(400)
  })

  it('renders unified OPS View with exported load plan chart, syncs ?view=wall, and aliases legacy routeView="analysis"', async () => {
    const onRouteViewChange = vi.fn()
    const liveTest = buildLiveVuserTest()
    await act(async () => {
      root.render(<CommandCenterPrototype testId={liveTest.id} initialTest={liveTest} onRouteViewChange={onRouteViewChange} />)
    })

    expect(container.querySelector('[aria-label="Run operations"]')).not.toBeNull()
    expect(container.querySelector('[data-chart-definition="command-observed-load"]')).not.toBeNull()
    expect(container.querySelector('.command-center-experience-switch')).toBeNull()

    await click(buttonNamed('Graph Wall'))

    expect(onRouteViewChange).toHaveBeenLastCalledWith('wall')
    expect(container.querySelector('[aria-label="Runtime graph wall"]')).not.toBeNull()

    await click(buttonNamed('OPS View'))

    expect(onRouteViewChange).toHaveBeenLastCalledWith(undefined)
    expect(container.querySelector('[aria-label="Run operations"]')).not.toBeNull()

    await act(async () => {
      root.render(<CommandCenterPrototype testId={liveTest.id} initialTest={liveTest} routeView="analysis" onRouteViewChange={onRouteViewChange} />)
    })

    expect(container.querySelector('[aria-label="Run operations"]')).not.toBeNull()
  })

  it('switches between the OPS View and Graph Wall variants from the sidebar', async () => {
    await renderPrototype()

    expect(container.textContent).toContain('OPS View')
    expect(container.textContent).toContain('Graph Wall')
    expect(container.querySelector('[aria-label="Run operations"]')).not.toBeNull()
    expect(container.textContent).not.toContain('Triage Console')
    expect(container.querySelector('.command-center-intro')).toBeNull()
    expect(container.querySelector('[aria-label="Command center run controls"]')?.classList.contains('command-top-banner')).toBe(false)

    const opsSidebar = container.querySelector('[aria-label="Command center sidebar"]')
    const opsPrimaryColumn = container.querySelector('.command-layout-ops > .command-primary-column')
    const opsSwitchPanel = opsSidebar?.querySelector('.command-view-switch-panel')
    const opsEventStreamPanel = opsPrimaryColumn?.querySelector('.command-event-stream-panel')
    const opsLoadModelRow = opsPrimaryColumn?.querySelector('.command-load-model-row')
    const opsLoadModelPanel = opsLoadModelRow?.querySelector('[aria-label="Load model profile"]')

    expect(opsSwitchPanel).not.toBeNull()
    expect(opsSidebar?.querySelector('.command-group-panel')).toBeNull()
    expect(opsSidebar?.querySelector('.command-event-stream-panel')).toBeNull()
    expect(opsPrimaryColumn).not.toBeNull()
    expect(opsEventStreamPanel).not.toBeNull()
    expect(opsLoadModelRow).not.toBeNull()
    expect(opsLoadModelPanel).not.toBeNull()
    expect(opsPrimaryColumn?.querySelector('[aria-label="Command center run tables"]')).not.toBeNull()
    expect(opsPrimaryColumn?.querySelector('.command-runtime-graphs')).toBeNull()
    expect(opsPrimaryColumn?.textContent).toContain('Groups')
    expect(opsPrimaryColumn?.textContent).toContain('Error details')
    expect(opsPrimaryColumn?.textContent).toContain('Infrastructure')
    expect(opsLoadModelRow?.querySelector('[aria-label="Run event stream"]')).toBe(opsEventStreamPanel)
    expect(opsLoadModelPanel?.textContent).toContain('Load model')
    expect(opsLoadModelPanel?.textContent).toContain('elapsed')
    const progressPct = Number(opsLoadModelPanel?.getAttribute('data-progress-pct'))
    expect(Number.isNaN(progressPct)).toBe(false)
    expect(progressPct).toBeGreaterThanOrEqual(0)
    expect(progressPct).toBeLessThanOrEqual(100)
    expect(opsLoadModelPanel?.getAttribute('data-target-vusers')).toBe('2140')
    expect(Array.from(opsPrimaryColumn!.children).indexOf(opsLoadModelRow!)).toBe(0)
    expect(opsPrimaryColumn?.querySelector('.command-hero-strip')).toBeNull()

    await click(buttonNamed('Graph Wall'))

    expect(container.querySelector('[aria-label="Runtime graph wall"]')).not.toBeNull()
    expect(container.querySelector('[aria-label="Group filters"]')).toBeNull()
    expect(container.textContent).not.toContain('Graph-heavy view')

    const graphSidebar = container.querySelector('.command-grafana-side')
    const graphSwitchPanel = graphSidebar?.querySelector('.command-view-switch-panel')
    const rightRail = graphSidebar?.querySelector('[data-testid="command-center-right-rail"]')
    expect(rightRail).not.toBeNull()
    expect(graphSidebar?.querySelector('[aria-label="Graph cursor details"]')).not.toBeNull()
    const graphErrorPanel = graphSidebar?.querySelector('[aria-label="Error drill-down"]')
    expect(graphErrorPanel).not.toBeNull()
    await click(buttonWithin(rightRail!, 'Options'))
    const graphDisplayOptions = graphSidebar?.querySelector('[aria-label="Graph display options"]')
    const graphDisplayOptionsSlot = graphSidebar?.querySelector('.command-graph-options-slot')
    expect(graphDisplayOptionsSlot).not.toBeNull()
    expect(graphDisplayOptions).not.toBeNull()
    expect(graphDisplayOptions?.textContent).toContain('Display Window')
    expect(graphDisplayOptions?.textContent).toContain('Reset Graphs')
    await click(buttonWithin(rightRail!, 'Groups'))
    const graphSelectionPanel = graphSidebar?.querySelector('[aria-label="Group selection"]')
    expect(graphSelectionPanel).not.toBeNull()
    await click(buttonNamed('Configure Graphs'))
    let graphOptionsPanel = container.querySelector('.charts-config-drawer')

    expect(graphSwitchPanel).not.toBeNull()
    expect(graphSidebar?.querySelector('.command-group-panel')).toBeNull()
    expect(graphSelectionPanel).not.toBeNull()
    expect(graphSelectionPanel?.textContent).toContain('Group selection')
    expect(graphSelectionPanel?.textContent).toContain('3 / 3 groups visible')
    const selectedGroupButtons = graphSelectionPanel?.querySelectorAll('.command-group-select-toggle[data-state="selected"]')
    expect(selectedGroupButtons).toHaveLength(3)
    expect(Array.from(selectedGroupButtons ?? []).every(button => button.textContent?.includes('Selected'))).toBe(true)
    expect(selectedGroupButtons?.[0].querySelector('.command-group-select-status-dot')).not.toBeNull()
    expect(Array.from(graphSidebar!.children).indexOf(graphSwitchPanel!)).toBeLessThan(Array.from(graphSidebar!.children).indexOf(rightRail!))
    expect(graphOptionsPanel).not.toBeNull()
    expect(graphOptionsPanel?.textContent).toContain('Graph configuration')
    expect(graphOptionsPanel?.textContent).not.toContain('Display Window')
    expect(graphDisplayOptions?.textContent).toContain('Layout')
    expect(graphDisplayOptions?.textContent).toContain('2x2')
    expect(graphDisplayOptions?.textContent).toContain('3x3')
    expect(graphOptionsPanel?.textContent).not.toContain('Role View')
    expect(graphDisplayOptions?.textContent).toContain('Display time')
    expect(graphDisplayOptions?.textContent).toContain('Time units')
    expect(buttonWithin(graphDisplayOptions!, 'Milliseconds').getAttribute('aria-pressed')).toBe('true')
    expect(buttonWithin(graphDisplayOptions!, 'Seconds').getAttribute('aria-pressed')).toBe('false')
    await click(buttonWithin(graphDisplayOptions!, 'Seconds'))
    expect(buttonWithin(graphDisplayOptions!, 'Seconds').getAttribute('aria-pressed')).toBe('true')
    expect(window.localStorage.getItem('apexload.commandCenter.grafana.chartTimeUnit')).toBe('seconds')
    expect(graphOptionsPanel?.textContent).not.toContain('Graph data range')
    expect(graphOptionsPanel?.textContent).not.toContain('Graph density')
    expect(graphOptionsPanel?.textContent).not.toContain('Graph preset')
    expect(graphOptionsPanel?.textContent).not.toContain('Graph x-axis labels')

    await click(buttonWithin(graphOptionsPanel!, 'Close'))
    const runtimeGraphs = container.querySelector('.command-runtime-graphs')
    expect(runtimeGraphs?.classList.contains('command-runtime-graphs-grafana')).toBe(true)
    expect(runtimeGraphs?.querySelector('.charts-toolbar-title-row')?.textContent).toContain('Runtime Graphs')
    expect(runtimeGraphs?.querySelector('.charts-toolbar-title-row')?.textContent).toContain('Configure Graphs')
    expect(runtimeGraphs?.querySelector('[role="tablist"][aria-label="Graph groups"]')).not.toBeNull()
    expect(tabNamed('Live Metrics')?.getAttribute('aria-selected')).toBe('true')
    expect(runtimeGraphs?.textContent).toContain('Transactions Per Second')
    expect(runtimeGraphs?.textContent).not.toContain('CPU Usage — Fleet (%)')

    await click(tabNamed('Under Load'))

    expect(tabNamed('Under Load')?.getAttribute('aria-selected')).toBe('true')
    const underLoadDisplayPanel = graphSidebar?.querySelector('[aria-label="Under Load display mode"]')
    expect(underLoadDisplayPanel).not.toBeNull()
    expect(underLoadDisplayPanel?.textContent).toContain('Graphs')
    expect(underLoadDisplayPanel?.textContent).toContain('Heatmap')
    expect(Array.from(graphSidebar!.children).indexOf(underLoadDisplayPanel!)).toBeGreaterThan(Array.from(graphSidebar!.children).indexOf(graphSwitchPanel!))
    expect(Array.from(graphSidebar!.children).indexOf(underLoadDisplayPanel!)).toBeLessThan(Array.from(graphSidebar!.children).indexOf(rightRail!))
    expect(buttonWithin(underLoadDisplayPanel!, 'Graphs').getAttribute('aria-pressed')).toBe('true')
    expect(runtimeGraphs?.textContent).toContain('ART Under Load')
    expect(runtimeGraphs?.textContent).toContain('TPS Under Load')
    expect(runtimeGraphs?.textContent).not.toContain('Load impact heatmap')

    await click(buttonWithin(underLoadDisplayPanel!, 'Heatmap'))

    expect(buttonWithin(underLoadDisplayPanel!, 'Heatmap').getAttribute('aria-pressed')).toBe('true')
    expect(runtimeGraphs?.textContent).toContain('Load impact heatmap')
    expect(runtimeGraphs?.textContent).toContain('2D')
    expect(runtimeGraphs?.textContent).toContain('3D')
    expect(runtimeGraphs?.textContent).not.toContain('ART Under Load')
    const dedicatedHeatmapCard = runtimeGraphs?.querySelector('.load-impact-card.load-impact-map-mode')
    expect(dedicatedHeatmapCard).not.toBeNull()
    const heatmapCell = Array.from(dedicatedHeatmapCard!.querySelectorAll<HTMLButtonElement>('.load-impact-cell')).find(cell => !cell.disabled)
    expect(heatmapCell).toBeDefined()

    await click(heatmapCell!)

    expect(runtimeGraphs?.querySelector('.load-impact-detail')).not.toBeNull()

    await click(tabNamed('Infrastructure'))

    expect(tabNamed('Infrastructure')?.getAttribute('aria-selected')).toBe('true')
    expect(runtimeGraphs?.textContent).toContain('CPU Usage — Fleet (%)')
    expect(runtimeGraphs?.textContent).toContain('Memory — Fleet total (MB)')
    // The Seconds toggle selected earlier in this test rescales every
    // millisecond axis, so the millisecond titles follow the chosen unit.
    // Non-time units are unaffected.
    expect(runtimeGraphs?.textContent).toContain('Route Latency (s)')
    expect(runtimeGraphs?.textContent).not.toContain('Route Latency (ms)')

    expect(runtimeGraphs?.getAttribute('data-visible-groups')).toContain('browse')
    const initialLoadImpactRange = runtimeGraphs?.getAttribute('data-load-impact-vuser-range')
    expect(initialLoadImpactRange).toBeTruthy()

    const browseVisibility = buttonByAriaLabel('Browse Web graph visibility')
    expect(browseVisibility.getAttribute('aria-pressed')).toBe('true')

    await click(browseVisibility)

    expect(browseVisibility.getAttribute('aria-pressed')).toBe('false')
    expect(browseVisibility.getAttribute('data-state')).toBe('hidden')
    expect(browseVisibility.textContent).toContain('Hidden')
    expect(graphSelectionPanel?.textContent).toContain('2 / 3 groups visible')
    expect(rightRail?.textContent).toContain('2/3')
    await click(buttonWithin(rightRail!, 'Options'))
    expect(runtimeGraphs?.getAttribute('data-visible-groups')).not.toContain('browse')
    expect(runtimeGraphs?.getAttribute('data-visible-groups')).toContain('checkout')
    expect(runtimeGraphs?.getAttribute('data-load-impact-vuser-range')).not.toBe(initialLoadImpactRange)

    await click(buttonNamed('Configure Graphs'))
    graphOptionsPanel = container.querySelector('.charts-config-drawer')
    await click(buttonWithin(graphDisplayOptions!, 'Relative time'))

    expect(buttonWithin(graphDisplayOptions!, 'Relative time').getAttribute('aria-pressed')).toBe('true')

    expect(buttonWithin(graphDisplayOptions!, '3x3').getAttribute('aria-pressed')).toBe('true')
    expect(runtimeGraphs?.querySelector('.chart-metrics-table')).toBeNull()

    const tableRowsToggle = inputByLabel('Show table rows beneath graphs')
    expect(tableRowsToggle.checked).toBe(false)

    await click(tableRowsToggle)

    expect(tableRowsToggle.checked).toBe(true)
    expect(runtimeGraphs?.querySelector('.chart-metrics-table')).not.toBeNull()

    await click(tableRowsToggle)
    await click(buttonWithin(graphDisplayOptions!, '2x2'))

    expect(buttonWithin(graphDisplayOptions!, '2x2').getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelector('.charts-grid.command-center-graphs.command-center-compact')).toBeNull()
    expect(runtimeGraphs?.querySelector('.chart-metrics-table')).toBeNull()

    const graphExpandButton = runtimeGraphs?.querySelector<HTMLButtonElement>('.btn-expand')
    expect(graphExpandButton).not.toBeNull()

    await click(graphExpandButton!)

    expect(runtimeGraphs?.querySelector('.chart-card.expanded .chart-metrics-table')).not.toBeNull()

    await click(buttonWithin(graphDisplayOptions!, '3x3'))

    expect(container.querySelector('.charts-grid.command-center-graphs.command-center-compact')).not.toBeNull()
  })

  it('pages four or nine selected graphs and restores the saved layout', async () => {
    await renderPrototype()
    await click(buttonNamed('Graph Wall'))
    await click(buttonNamed('Configure Graphs'))
    await click(inputByLabel('Show P50 Response Time (ms)'))
    await click(inputByLabel('Show P90 Response Time (ms)'))
    await click(buttonWithin(container.querySelector('.charts-config-drawer')!, 'Close'))

    const displayedChartIds = () => Array.from(container.querySelectorAll('.command-runtime-graphs .chart-card[data-chart-id]'))
      .map(chart => chart.getAttribute('data-chart-id'))
    const layout = () => container.querySelector('[aria-label="Graph layout"]')!
    const initiallySelectedChartIds = displayedChartIds()
    expect(initiallySelectedChartIds).toHaveLength(9)
    expect(buttonWithin(layout(), '3x3').getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelector('[aria-label="Graph pages"]')?.textContent).toContain('Graphs 1–9 of 9 · Page 1 of 1')

    await click(buttonWithin(layout(), '2x2'))

    expect(displayedChartIds()).toEqual(initiallySelectedChartIds.slice(0, 4))
    expect(buttonByAriaLabel('Previous graph page').disabled).toBe(true)
    expect(window.localStorage.getItem('apexload.commandCenter.grafana.chartDensity')).toBe('standard')
    expect(container.querySelector('.charts-grid.command-center-compact')).toBeNull()

    await click(buttonByAriaLabel('Next graph page'))

    expect(displayedChartIds()).toEqual(initiallySelectedChartIds.slice(4, 8))
    expect(container.querySelector('[aria-label="Graph pages"]')?.textContent).toContain('Graphs 5–8 of 9 · Page 2 of 3')

    await click(buttonByAriaLabel('Next graph page'))

    expect(displayedChartIds()).toEqual(initiallySelectedChartIds.slice(8))
    expect(buttonByAriaLabel('Next graph page').disabled).toBe(true)

    await click(buttonByAriaLabel('Previous graph page'))
    expect(displayedChartIds()).toEqual(initiallySelectedChartIds.slice(4, 8))

    await click(buttonWithin(layout(), '3x3'))

    expect(displayedChartIds()).toEqual(initiallySelectedChartIds)
    expect(container.querySelector('[aria-label="Graph pages"]')?.textContent).toContain('Page 1 of 1')
    expect(window.localStorage.getItem('apexload.commandCenter.grafana.chartDensity')).toBe('command_center')
    expect(container.querySelector('.charts-grid.command-center-compact')).not.toBeNull()

    await click(buttonWithin(layout(), '2x2'))
    await click(buttonNamed('OPS View'))
    await click(buttonNamed('Graph Wall'))

    expect(buttonWithin(layout(), '2x2').getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelector('.charts-grid.command-center-compact')).toBeNull()
    expect(displayedChartIds()).toEqual(initiallySelectedChartIds.slice(0, 4))
  })

  it('keeps expansion on its graph page, clamps hidden cards, and resets graph tabs', async () => {
    await renderPrototype()
    await click(buttonNamed('Graph Wall'))
    await click(buttonNamed('2x2'))
    await click(buttonByAriaLabel('Next graph page'))

    const graphCards = () => Array.from(container.querySelectorAll<HTMLElement>('.command-runtime-graphs .chart-card[data-chart-id]'))
    const laterPageCards = graphCards().map(chart => chart.dataset.chartId)
    expect(laterPageCards).toHaveLength(3)
    const expandedId = laterPageCards[1]
    await click(graphCards()[1].querySelector<HTMLButtonElement>('.btn-expand')!)

    expect(graphCards().map(chart => chart.dataset.chartId)).toEqual([
      expandedId,
      ...laterPageCards.filter(id => id !== expandedId),
    ])
    expect(container.querySelector('[aria-label="Graph pages"]')?.textContent).toContain('Page 2 of 2')

    await click(buttonByAriaLabel('Previous graph page'))

    expect(container.querySelector('.chart-card.expanded')).toBeNull()
    await click(buttonByAriaLabel('Next graph page'))
    expect(graphCards().map(chart => chart.dataset.chartId)).toEqual(laterPageCards)

    // Hide every card on the final page, leaving the earlier selected cards.
    const laterPageTitles = graphCards().map(chart => chart.querySelector('.chart-title')!.textContent)
    await click(buttonNamed('Configure Graphs'))
    for (const title of laterPageTitles) await click(inputByLabel(`Show ${title}`))
    await click(buttonWithin(container.querySelector('.charts-config-drawer')!, 'Close'))

    expect(graphCards()).toHaveLength(4)
    expect(container.querySelector('[aria-label="Graph pages"]')?.textContent).toContain('Graphs 1–4 of 4 · Page 1 of 1')
    expect(buttonByAriaLabel('Next graph page').disabled).toBe(true)

    await click(tabNamed('Infrastructure'))
    await click(buttonByAriaLabel('Next graph page'))
    expect(container.querySelector('[aria-label="Graph pages"]')?.textContent).toContain('Page 2 of 2')

    await click(tabNamed('Live Metrics'))
    expect(container.querySelector('[aria-label="Graph pages"]')?.textContent).toContain('Page 1 of 1')
    expect(graphCards().some(chart => laterPageCards.includes(chart.dataset.chartId))).toBe(false)

    await click(tabNamed('Infrastructure'))
    expect(container.querySelector('[aria-label="Graph pages"]')?.textContent).toContain('Page 1 of 2')
  })

  it('follows keyboard-reordered graphs across pages and restores handle focus', async () => {
    await renderPrototype()
    await click(buttonNamed('Graph Wall'))
    await click(buttonNamed('2x2'))

    const cards = () => Array.from(container.querySelectorAll<HTMLElement>('.command-runtime-graphs .chart-card[data-chart-id]'))
    const handleFor = (id: string) => cards().find(card => card.dataset.chartId === id)!.querySelector<HTMLButtonElement>('.chart-drag-handle')!
    const move = async (id: string, key: string) => {
      const handle = handleFor(id)
      handle.focus()
      await act(async () => handle.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true })))
      expect(document.activeElement).toBe(handleFor(id))
    }

    const firstId = cards()[0].dataset.chartId!
    await move(firstId, 'End')
    expect(cards()[cards().length - 1].dataset.chartId).toBe(firstId)
    expect(container.querySelector('[aria-label="Graph pages"]')?.textContent).toContain('Page 2 of 2')

    await move(firstId, 'Home')
    expect(cards()[0].dataset.chartId).toBe(firstId)
    expect(container.querySelector('[aria-label="Graph pages"]')?.textContent).toContain('Page 1 of 2')

    const fourthId = cards()[3].dataset.chartId!
    await move(fourthId, 'ArrowDown')
    expect(cards()[0].dataset.chartId).toBe(fourthId)
    expect(container.querySelector('[aria-label="Graph pages"]')?.textContent).toContain('Page 2 of 2')

    await move(fourthId, 'ArrowUp')
    expect(cards()[3].dataset.chartId).toBe(fourthId)
    expect(container.querySelector('[aria-label="Graph pages"]')?.textContent).toContain('Page 1 of 2')
  })

  it('updates local run state and Adjust run prototype targets', async () => {
    await renderPrototype()

    await click(buttonNamed('Pause'))
    await confirmRunAction('Pause run')

    expect(container.textContent).toContain('PAUSED')
    expect(container.textContent).toContain('Run paused at the next action boundary.')
    expect(buttonNamed('Adjust run').disabled).toBe(true)

    await click(buttonNamed('Resume'))
    await confirmRunAction('Resume run')
    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()
    const checkoutTarget = inputWithin(dialog, 'Checkout API target VUsers')
    await changeNumberInput(checkoutTarget, '1330')
    expect(checkoutTarget.value).toBe('1330')
    await click(buttonWithin(dialog, 'Apply changes'))

    expect(container.textContent).toContain('2,270 VU')
  })

  it('shows run controls read-only, with the reason, to a role that cannot control runs', async () => {
    const run = buildLiveVuserTest()
    await act(async () => root.render(<CommandCenterPrototype testId={run.id} initialTest={run} runControlsReadOnlyReason="Your role in this project can watch this run but not control it." />))
    const actions = container.querySelector('.command-run-actions') as HTMLElement
    const shelfButton = (name: string) => Array.from(actions.querySelectorAll('button')).find(candidate => candidate.textContent?.trim() === name) as HTMLButtonElement | undefined
    for (const name of ['Pause', 'Stop', 'Abort']) {
      expect(shelfButton(name)?.disabled).toBe(true)
    }
    const note = container.querySelector('.command-control-readonly')
    expect(note?.textContent).toContain('can watch this run but not control it')
    expect(shelfButton('Stop')?.getAttribute('aria-describedby')).toBe(note?.id)
  })

  it('says when the live stream is down in the run shelf and event stream without shifting layout', async () => {
    const run = buildLiveVuserTest()
    await act(async () => root.render(<CommandCenterPrototype testId={run.id} initialTest={run} liveStreamState="disconnected" />))
    expect(container.querySelector('.command-shelf-status-pill')?.textContent).toContain('Live stream: disconnected')
    expect(container.querySelector('[aria-label="Run event stream"]')?.textContent).toContain('Live metric stream disconnected')
    await act(async () => root.render(<CommandCenterPrototype testId={run.id} initialTest={run} liveStreamState="connected" />))
    expect(container.textContent).not.toContain('Live stream: disconnected')
    expect(container.querySelector('[aria-label="Run event stream"]')?.textContent).toContain('Live metric stream reconnected')
  })

  it('keeps Abort available and enabled while a graceful stop is in progress', async () => {
    await renderPrototype()

    const runActions = () => container.querySelector('.command-run-actions') as HTMLElement
    const shelfButton = (name: string) =>
      Array.from(runActions().querySelectorAll('button')).find(
        candidate => candidate.textContent?.trim() === name,
      ) as HTMLButtonElement | undefined

    // Sanity: while RUNNING, both Stop and Abort are present and enabled.
    expect(shelfButton('Stop')).toBeDefined()
    expect(shelfButton('Abort')).toBeDefined()
    expect(shelfButton('Abort')?.disabled).toBe(false)

    await click(buttonNamed('Stop'))
    await confirmRunAction('Stop run')

    expect(container.textContent).toContain('STOPPING')
    // Stop is no longer offered once the graceful stop is underway (canStop excludes STOPPING),
    // but Abort must remain the escalation path.
    expect(shelfButton('Stop')).toBeUndefined()
    const abortDuringStopping = shelfButton('Abort')
    expect(abortDuringStopping).toBeDefined()
    expect(abortDuringStopping?.disabled).toBe(false)

    await click(abortDuringStopping as HTMLButtonElement)
    await confirmRunAction('Abort run')

    expect(container.textContent).toContain('ABORTED')
    // Once fully terminal, Abort is no longer offered.
    expect(shelfButton('Abort')).toBeUndefined()
  })

  it('keeps a live run STOPPING after an abort acknowledgement until durable finalization', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => jsonResponse({}))
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={buildLiveVuserTest()} history={[]} />)
    })

    const runActions = container.querySelector('.command-run-actions') as HTMLElement
    const abort = Array.from(runActions.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Abort') as HTMLButtonElement
    await click(abort)
    await confirmRunAction('Abort run')

    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining('/api/v1/tests/live-vuser-1/abort'),
      expect.objectContaining({ method: 'POST' }),
    )
    expect(container.textContent).toContain('STOPPING')
    expect(container.textContent).toContain('Abort requested. Waiting for generator teardown and finalization.')
    expect(container.textContent).not.toContain('ABORTED')
    expect(Array.from(runActions.querySelectorAll('button')).some(button => button.textContent?.trim() === 'Abort')).toBe(true)
  })

  it('reflects Stop and Abort on a paused run even while the socket override is stale', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => jsonResponse({}))
    // statusOverride is the last lifecycle broadcast the app saw. A run that has
    // been sitting PAUSED keeps publishing nothing, so the override is stale the
    // moment the operator stops the run from this shelf.
    await act(async () => {
      root.render(<CommandCenterPrototype
        testId="live-vuser-1"
        initialTest={{ ...buildLiveVuserTest(), status: 'PAUSED' }}
        history={[]}
        statusOverride="PAUSED"
      />)
    })

    const runActions = () => container.querySelector('.command-run-actions') as HTMLElement
    const shelfButton = (name: string) =>
      Array.from(runActions().querySelectorAll('button')).find(
        candidate => candidate.textContent?.trim() === name,
      ) as HTMLButtonElement | undefined

    expect(shelfButton('Resume')).toBeDefined()

    await click(shelfButton('Stop') as HTMLButtonElement)
    await confirmRunAction('Stop run')

    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining('/api/v1/tests/live-vuser-1/stop'),
      expect.objectContaining({ method: 'POST' }),
    )
    expect(container.textContent).toContain('STOPPING')
    expect(container.textContent).toContain('Graceful stop requested.')
    expect(shelfButton('Resume')).toBeUndefined()
    expect(shelfButton('Stop')).toBeUndefined()

    const abort = shelfButton('Abort')
    expect(abort?.disabled).toBe(false)

    await click(abort as HTMLButtonElement)
    await confirmRunAction('Abort run')

    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining('/api/v1/tests/live-vuser-1/abort'),
      expect.objectContaining({ method: 'POST' }),
    )
    expect(container.textContent).toContain('Abort requested. Waiting for generator teardown and finalization.')
  })

  it('stages targets inside Adjust run with proportional indicators, omits sliders, and preserves unsaved drafts', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch')
    await renderPrototype()

    expect(container.querySelector('input[type="range"][aria-label*="target"]')).toBeNull()
    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()
    expect(dialog.querySelector('input[type="range"]')).toBeNull()

    const checkoutInput = inputWithin(dialog, 'Checkout API target VUsers')
    await changeNumberInput(checkoutInput, '1330')

    const indicator = dialog.querySelector('[aria-label="Current 860 VUsers, target 1,330 VUsers"]')
    expect(indicator).not.toBeNull()
    expect(indicator?.getAttribute('data-current-load')).toBe('860')
    expect(indicator?.getAttribute('data-target-load')).toBe('1330')
    expect(fetchMock).not.toHaveBeenCalled()

    await click(buttonWithin(dialog, 'Cancel'))
    await click(buttonNamed('Adjust run'))
    expect(inputWithin(adjustRunDialog(), 'Checkout API target VUsers').value).toBe('1330')
  })

  it('uses a shared proportional target indicator scale in Adjust run that grows from staged targets', async () => {
    await renderPrototype()
    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()

    const browseIndicatorBefore = dialog.querySelector('[aria-label="Current 320 VUsers, target 420 VUsers"]')
    expect(browseIndicatorBefore?.getAttribute('data-scale-max')).toBe('1800')

    await changeNumberInput(inputWithin(dialog, 'Checkout API target VUsers'), '1330')

    const browseIndicatorAfter = dialog.querySelector('[aria-label="Current 320 VUsers, target 420 VUsers"]')
    expect(browseIndicatorAfter?.getAttribute('data-scale-max')).toBe('1995')
  })

  it('does not force lower-load VUser indicators onto the old 1800 max', async () => {
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={buildLiveVuserTest()} history={[]} />)
    })

    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()
    const indicator = dialog.querySelector('[aria-label="Current 42 VUsers, target 50 VUsers"]')
    expect(indicator?.getAttribute('data-scale-max')).toBe('75')
  })

  it('applies live VUser targets immediately through Adjust run without a ramp duration', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-adjustments/preview')) {
        return jsonResponse({
          test_id: 'live-vuser-1',
          decision: 'allowed',
          revision: 'rev-1',
          groups: [{
            name: 'Live Checkout',
            current_duration: '10m',
            target_duration: '10m',
            current_vusers: 50,
            target_vusers: 60,
          }],
          impact: {
            scenario_duration: '10m',
            peak_vusers: 60,
            recommended_generators: 1,
          },
          conflicts: [],
        })
      }
      if (url.includes('/runtime-adjustments')) {
        return jsonResponse({
          test_id: 'live-vuser-1',
          decision: 'allowed',
          revision: 'rev-2',
          groups: [{
            name: 'Live Checkout',
            current_duration: '10m',
            target_duration: '10m',
            current_vusers: 50,
            target_vusers: 60,
          }],
          impact: {
            scenario_duration: '10m',
            peak_vusers: 60,
            recommended_generators: 1,
          },
          conflicts: [],
        })
      }
      return jsonResponse({})
    })

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={buildLiveVuserTest()} history={[]} />)
    })

    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()
    await click(buttonWithin(dialog, 'Immediate'))
    await changeNumberInput(inputWithin(dialog, 'Live Checkout target VUsers'), '60')
    await click(buttonWithin(dialog, 'Review changes'))
    await flush()

    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining('/api/v1/tests/live-vuser-1/runtime-adjustments/preview'),
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({
          groups: [{ name: 'Live Checkout', target_duration: '10m', target_vusers: 60 }],
          transition: 'immediate',
        }),
      }),
    )

    await click(buttonWithin(dialog, 'Apply changes'))
    await flush()

    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining('/api/v1/tests/live-vuser-1/runtime-adjustments'),
      expect.objectContaining({
        method: 'PATCH',
        body: JSON.stringify({
          groups: [{ name: 'Live Checkout', target_duration: '10m', target_vusers: 60 }],
          transition: 'immediate',
          expected_revision: 'rev-1',
        }),
      }),
    )
    expect(container.textContent).toContain('Runtime adjusted to 10m; peak load 60 VUsers.')
    expect(container.querySelector('[aria-label="Run event stream"]')?.textContent).toContain('Adjusted run to 10m')
  })

  it('accepts the full load-group VUser limit inside Adjust run instead of a prototype-scale ceiling', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-adjustments/preview') || url.includes('/runtime-adjustments')) {
        return jsonResponse({
          test_id: 'live-vuser-1',
          decision: 'allowed',
          revision: 'rev-1',
          groups: [{
            name: 'Live Checkout',
            current_duration: '10m',
            target_duration: '10m',
            current_vusers: 50,
            target_vusers: 1_000_000,
          }],
          impact: {
            scenario_duration: '10m',
            peak_vusers: 1_000_000,
            recommended_generators: 100,
          },
          conflicts: [],
        })
      }
      return jsonResponse({})
    })

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={buildLiveVuserTest()} history={[]} />)
    })

    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()
    const targetInput = inputWithin(dialog, 'Live Checkout target VUsers')
    expect(targetInput.max).toBe('1000000')
    await click(buttonWithin(dialog, 'Immediate'))
    await changeNumberInput(targetInput, '1000000')
    await click(buttonWithin(dialog, 'Review changes'))
    await flush()
    await click(buttonWithin(dialog, 'Apply changes'))
    await flush()

    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining('/api/v1/tests/live-vuser-1/runtime-adjustments'),
      expect.objectContaining({
        method: 'PATCH',
        body: JSON.stringify({
          groups: [{ name: 'Live Checkout', target_duration: '10m', target_vusers: 1_000_000 }],
          transition: 'immediate',
          expected_revision: 'rev-1',
        }),
      }),
    )
    expect(container.textContent).toContain('Runtime adjusted to 10m; peak load 1,000,000 VUsers.')
  })

  it('rejects an over-ceiling VUser target above the load-group limit in Adjust run', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => jsonResponse({}))

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={buildLiveVuserTest()} history={[]} />)
    })

    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()
    const targetInput = inputWithin(dialog, 'Live Checkout target VUsers')
    await changeNumberInput(targetInput, '1500000')

    expect(targetInput.getAttribute('aria-invalid')).toBe('true')
    expect(buttonWithin(dialog, 'Review changes').disabled).toBe(true)
    expect(dialog.textContent).toContain('Fix the highlighted group values before reviewing.')
    expect(fetchMock.mock.calls.some(([input]) => requestUrl(input).includes('/runtime-adjustments'))).toBe(false)
  })

  it('rejects observer-canary VUser targets above the observer ceiling in Adjust run', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => jsonResponse({}))

    const baseTest = buildLiveVuserTest()
    await act(async () => {
      root.render(<CommandCenterPrototype
        testId="live-vuser-1"
        initialTest={{
          ...baseTest,
          total_vusers: 5,
          groups: [{ ...baseTest.groups[0], protocol: 'browser', role: 'observer', vusers: 5 }],
          live_metrics: {
            ...baseTest.live_metrics!,
            active_vusers: 4,
            groups: {
              'Live Checkout': { ...baseTest.live_metrics!.groups!['Live Checkout'], vusers: 4 },
            },
          },
        }}
        history={[]}
      />)
    })

    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()
    const targetInput = inputWithin(dialog, 'Live Checkout target VUsers')
    expect(targetInput.max).toBe('5')
    await changeNumberInput(targetInput, '50')

    expect(targetInput.getAttribute('aria-invalid')).toBe('true')
    expect(buttonWithin(dialog, 'Review changes').disabled).toBe(true)
    expect(dialog.textContent).toContain('Fix the highlighted group values before reviewing.')
    expect(fetchMock.mock.calls.some(([input]) => requestUrl(input).includes('/runtime-adjustments'))).toBe(false)
  })

  it('applies live VUser targets gradually through Adjust run with the ramp duration', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-adjustments/preview') || url.includes('/runtime-adjustments')) {
        return jsonResponse({
          test_id: 'live-vuser-1',
          decision: 'allowed',
          revision: 'rev-1',
          groups: [{
            name: 'Live Checkout',
            current_duration: '10m',
            target_duration: '10m',
            current_vusers: 50,
            target_vusers: 60,
          }],
          impact: {
            scenario_duration: '10m',
            peak_vusers: 60,
            recommended_generators: 1,
          },
          conflicts: [],
        })
      }
      return jsonResponse({})
    })

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={buildLiveVuserTest()} history={[]} />)
    })

    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()
    await click(buttonWithin(dialog, 'Gradual'))
    await changeTextInput(inputWithin(dialog, 'Runtime adjustment ramp duration'), '2m')
    await changeNumberInput(inputWithin(dialog, 'Live Checkout target VUsers'), '60')
    await click(buttonWithin(dialog, 'Review changes'))
    await flush()
    await click(buttonWithin(dialog, 'Apply changes'))
    await flush()

    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining('/api/v1/tests/live-vuser-1/runtime-adjustments'),
      expect.objectContaining({
        method: 'PATCH',
        body: JSON.stringify({
          groups: [{ name: 'Live Checkout', target_duration: '10m', target_vusers: 60 }],
          transition: 'gradual',
          ramp_duration: '2m',
          expected_revision: 'rev-1',
        }),
      }),
    )
    expect(container.textContent).toContain('Runtime adjusted to 10m; peak load 60 VUsers.')
  })

  it('blocks gradual preview when the ramp duration is invalid in Adjust run', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => jsonResponse({}))

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={buildLiveVuserTest()} history={[]} />)
    })

    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()
    await click(buttonWithin(dialog, 'Gradual'))
    await changeTextInput(inputWithin(dialog, 'Runtime adjustment ramp duration'), 'soon')

    const reviewButton = buttonWithin(dialog, 'Review changes')
    expect(reviewButton.disabled).toBe(true)
    expect(dialog.textContent).toContain('Enter a valid duration such as 1m or 30s for the ramp.')
    expect(fetchMock.mock.calls.some(([input]) => requestUrl(input).includes('/runtime-adjustments'))).toBe(false)
  })

  it('shows active VUser ramp targets as committed load indicators inside Adjust run and Groups', async () => {
    await act(async () => {
      root.render(<CommandCenterPrototype
        testId="live-vuser-1"
        initialTest={{
          ...buildLiveVuserTest(),
          groups: [{ ...buildLiveVuserTest().groups[0], vusers: 50 }],
          vuser_ramps: {
            'Live Checkout': {
              group: 'Live Checkout',
              start_vusers: 42,
              target_vusers: 80,
              started_at: '2026-06-08T13:10:00Z',
              ramp_duration: '2m',
              ramp_duration_seconds: 120,
            },
          },
        }}
        history={[]}
      />)
    })

    expect(container.querySelector('[aria-label="Groups"]')?.textContent).toContain('ramp → 80 VU')

    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()
    const indicator = dialog.querySelector('[aria-label="Current 42 VUsers, target 80 VUsers"]')
    expect(indicator).not.toBeNull()
    expect(indicator?.getAttribute('data-committed-load')).toBe('80')
    expect(indicator?.getAttribute('data-scale-max')).toBe('120')
    expect(dialog.textContent).toContain('Ramp 80 VUsers')
  })

  it('lists each group, then its transactions, in the Transactions table', async () => {
    await renderPrototype()
    const tableWorkspace = container.querySelector('[aria-label="Command center run tables"]')!
    await click(tabNamed('Transactions'))
    const headings = () => [...tableWorkspace.querySelectorAll<HTMLButtonElement>('.command-table-section-toggle')]
    const children = () => tableWorkspace.querySelectorAll('.command-table-child-row').length
    expect(headings().length).toBeGreaterThan(0)
    const before = children()
    expect(before).toBeGreaterThan(0)
    expect(headings()[0].getAttribute('aria-expanded')).toBe('true')
    await click(headings()[0])
    expect(headings()[0].getAttribute('aria-expanded')).toBe('false')
    expect(children()).toBeLessThan(before)
    // A filter shows every matching row, collapsed or not.
    await changeTextInput(inputByLabel('Filter command center table rows'), 'POST /orders')
    expect(headings().every(heading => heading.disabled && heading.getAttribute('aria-expanded') === 'true')).toBe(true)
    expect(tableWorkspace.textContent).toContain('POST /orders')
  })

  it('renders OPS tables while Graph Wall keeps configurable runtime graphs', async () => {
    await renderPrototype()

    const tableWorkspace = container.querySelector('[aria-label="Command center run tables"]')
    expect(tableWorkspace).not.toBeNull()
    expect(container.querySelector('.command-layout-ops .command-runtime-graphs')).toBeNull()
    expect(tableWorkspace?.textContent).toContain('Checkout API')
    expect(tableWorkspace?.textContent).toContain('Target TPS')
    // Transactions have their own table.
    expect(tableWorkspace?.textContent).not.toContain('POST /orders')
    await click(tabNamed('Transactions'))
    expect(tableWorkspace?.textContent).toContain('POST /orders')
    expect(tableWorkspace?.textContent).not.toContain('Checkout API')
    // Each row says whose share of the transaction it is.
    expect([...tableWorkspace!.querySelectorAll('th')].map(header => header.textContent?.trim())).toEqual(expect.arrayContaining([expect.stringMatching(/^Group/)]))

    await click(tabNamed('Error details'))

    expect(tableWorkspace?.textContent).toContain('HTTP 401 token refresh race')
    expect(tableWorkspace?.textContent).toContain('Request body')
    expect(tableWorkspace?.textContent).toContain('invalid_token')

    await click(buttonNamed('Cart lookup p99 spike'))

    expect(container.textContent).toContain('Drill-down selected: Cart lookup p99 spike')
    expect(tableWorkspace?.textContent).toContain('gateway timeout waiting for cart-cache-primary')

    await click(tabNamed('Infrastructure'))

    expect(tableWorkspace?.textContent).toContain('gen-east-1')
    expect(tableWorkspace?.textContent).toContain('checkout.api.internal:443')

    const filterInput = inputByLabel('Filter command center table rows')
    await changeTextInput(filterInput, 'central')

    expect(tableWorkspace?.textContent).toContain('gen-central-2')
    expect(tableWorkspace?.textContent).not.toContain('gen-east-1')

    await click(buttonNamed('Graph Wall'))

    expect(container.textContent).toContain('Runtime Graphs')
    expect(container.textContent).toContain('VUsers')
    expect(container.textContent).toContain('Transactions Per Second')
    expect(container.querySelector('.charts-grid.command-center-graphs.command-center-compact')).not.toBeNull()
    expect(container.querySelector('.chart-card.command-center-chart-card')).not.toBeNull()

    await click(buttonNamed('Configure Graphs'))

    // The card list follows the graph page in view, so the fleet CPU card is
    // reachable from the Infrastructure page rather than Live Metrics.
    expect(container.querySelector('input[aria-label="Show CPU Usage — Fleet (%)"]')).toBeNull()

    await click(tabNamed('Infrastructure'))

    const cpuToggle = inputByLabel('Show CPU Usage — Fleet (%)')
    expect(cpuToggle.checked).toBe(true)

    await click(cpuToggle)

    expect(window.localStorage.getItem('apexload.commandCenter.grafana.hiddenCharts')).toContain('cpu')

    await click(tabNamed('Live Metrics'))

    const expandButton = container.querySelector<HTMLButtonElement>('.btn-expand')
    expect(expandButton).not.toBeNull()

    await click(expandButton!)

    expect(container.textContent).toContain('Runtime graph expanded.')
    expect(container.querySelector('.chart-card.expanded')).not.toBeNull()

    const vuserToggle = inputByLabel('Show VUsers')
    expect(vuserToggle.checked).toBe(true)
    expect(container.querySelector('.charts-config-drawer')?.textContent).toContain('Graph Cards')
    expect(container.querySelector('[aria-label="Graph display options"]')?.textContent).toContain('Display Window')

    await click(vuserToggle)

    expect(window.localStorage.getItem('apexload.commandCenter.grafana.hiddenCharts')).toContain('vusers')
  })

  it('surfaces Prometheus graphs in the Graph Wall with a non-zero count for a live run', async () => {
    // Route the Prometheus graphs endpoint to a configured pack; everything else
    // (status polls, metrics) resolves to an empty 200 so the live shell renders.
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input: RequestInfo | URL) => {
      const url = requestUrl(input)
      if (url.includes('/monitoring/prometheus/graphs')) {
        return jsonResponse({
          enabled: true,
          configured: true,
          generated_at: '2026-06-08T13:10:00Z',
          graphs: [{
            id: 'prometheus_scaling_vusers',
            title: 'Scaling VUsers',
            unit: 'VUsers',
            series: [{
              key: 'prometheus_scaling_vusers_state_active',
              label: 'active',
              labels: { state: 'active' },
              values: [
                { timestamp: '2026-06-08T13:05:00Z', timestamp_ms: Date.parse('2026-06-08T13:05:00Z'), value: 10 },
                { timestamp: '2026-06-08T13:06:00Z', timestamp_ms: Date.parse('2026-06-08T13:06:00Z'), value: 20 },
              ],
            }],
          }],
        })
      }
      return jsonResponse({})
    })

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={buildLiveVuserTest()} history={[]} />)
    })
    await click(buttonNamed('Graph Wall'))
    await flush()

    // The Prometheus graphs endpoint was queried for the live run window.
    expect(fetchMock.mock.calls.some(([input]) => requestUrl(input).includes('/monitoring/prometheus/graphs'))).toBe(true)

    const prometheusTab = Array.from(container.querySelectorAll('button[role="tab"]'))
      .find(tab => tab.textContent?.includes('Prometheus')) as HTMLButtonElement | undefined
    expect(prometheusTab, 'Expected a Prometheus graph-group tab in the Graph Wall').toBeDefined()
    // The count must be non-zero: a naive wiring fix leaves the imported charts hidden
    // by the monitor preset, rendering the tab with a "0" count and nothing inside.
    expect(prometheusTab?.querySelector('small')?.textContent).not.toBe('0')
  })

  it('keeps transaction rows when live metrics temporarily omit transactions', () => {
    const transaction: TxMetrics = {
      name: 'POST /orders',
      count: 23,
      errors: 1,
      avg_ms: 140,
      p50_ms: 120,
      p90_ms: 220,
      p95_ms: 260,
      p99_ms: 410,
      dependency_type: 'http',
    }
    const snapshot = { 'POST /orders': transaction }

    const rowsWhenPresent = buildTransactionRunRows({
      timestamp: '2026-06-08T13:10:00Z',
      active_vusers: 42,
      tps: 75.4,
      avg_response_ms: 134,
      error_pct: 0.5,
      total_transactions: 1200,
      total_errors: 6,
      p50_ms: 82,
      p90_ms: 210,
      p95_ms: 260,
      p99_ms: 410,
      transactions: snapshot,
    })
    const rowsWhenMissing = buildTransactionRunRows({
      timestamp: '2026-06-08T13:10:01Z',
      active_vusers: 42,
      tps: 75.4,
      avg_response_ms: 134,
      error_pct: 0.5,
      total_transactions: 1200,
      total_errors: 6,
      p50_ms: 82,
      p90_ms: 210,
      p95_ms: 260,
      p99_ms: 410,
    }, snapshot)

    expect(rowsWhenPresent.some(row => row.name === 'POST /orders')).toBe(true)
    expect(rowsWhenMissing.some(row => row.name === 'POST /orders')).toBe(true)
  })

  it('does not query Prometheus in prototype (non-live) mode', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    await renderPrototype()
    await click(buttonNamed('Graph Wall'))
    await flush()

    expect(fetchMock.mock.calls.some(([input]) => requestUrl(input).includes('/monitoring/prometheus/graphs'))).toBe(false)
    const prometheusTab = Array.from(container.querySelectorAll('button[role="tab"]'))
      .find(tab => tab.textContent?.includes('Prometheus'))
    expect(prometheusTab).toBeUndefined()
  })

  it('activates error and evidence rows with Enter and Space', async () => {
    await renderPrototype()
    await click(tabNamed('Error details'))

    let errorRows = Array.from(container.querySelectorAll<HTMLTableRowElement>('.command-error-table tbody tr'))
    expect(errorRows.length).toBeGreaterThan(1)
    expect(errorRows[1].tabIndex).toBe(0)
    await act(async () => {
      errorRows[1].focus()
      errorRows[1].dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    })
    expect(errorRows[1].classList.contains('selected')).toBe(true)
    expect(errorRows[1].getAttribute('aria-selected')).toBe('true')

    errorRows = Array.from(container.querySelectorAll<HTMLTableRowElement>('.command-error-table tbody tr'))
    await act(async () => {
      errorRows[0].focus()
      errorRows[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    })
    const evidenceRows = Array.from(container.querySelectorAll<HTMLTableRowElement>('.command-evidence-table tbody tr'))
    expect(evidenceRows.length).toBeGreaterThan(1)
    await act(async () => {
      evidenceRows[1].focus()
      evidenceRows[1].dispatchEvent(new KeyboardEvent('keydown', { key: ' ', bubbles: true }))
    })
    expect(evidenceRows[1].classList.contains('selected')).toBe(true)
    expect(evidenceRows[1].getAttribute('aria-selected')).toBe('true')
  })

  it('keeps error drill-down selection when the backend reorders error patterns', async () => {
    const stableRun: TestSummary = {
      ...buildLiveVuserTest(),
      live_metrics: {
        ...buildLiveVuserTest().live_metrics!,
        error_patterns: [
          {
            signature: 'HTTP 500 basket underflow',
            sample: 'retrying checkout basket read',
            count: 4,
            first_seen: '2026-06-08T13:09:00Z',
            latest_seen: '2026-06-08T13:10:00Z',
            actions: ['POST /checkout'],
            affected_groups: ['Live Checkout'],
            error_pct: 0.5,
          },
          {
            signature: 'HTTP 503 checkout retrying',
            sample: 'gateway returned temporary unavailable',
            count: 2,
            first_seen: '2026-06-08T13:09:00Z',
            latest_seen: '2026-06-08T13:10:00Z',
            actions: ['GET /catalog'],
            affected_groups: ['Live Checkout'],
            error_pct: 0.5,
          },
        ],
      },
    }

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={stableRun} history={[]} />)
    })
    await click(tabNamed('Error details'))
    await flush()

    const errorRows = Array.from(container.querySelectorAll<HTMLTableRowElement>('.command-error-table tbody tr'))
    expect(errorRows.length).toBe(2)
    await act(async () => {
      errorRows[1].click()
    })
    let selected = Array.from(container.querySelectorAll<HTMLTableRowElement>('.command-error-table tbody tr.selected'))
    expect(selected).toHaveLength(1)
    expect(selected[0].textContent).toContain('HTTP 503 checkout retrying')

    const rerankedRun: TestSummary = {
      ...stableRun,
      live_metrics: {
        ...stableRun.live_metrics!,
        error_patterns: [
          { ...stableRun.live_metrics!.error_patterns![1], count: 4 },
          { ...stableRun.live_metrics!.error_patterns![0], count: 3 },
        ],
      },
    }

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={rerankedRun} history={[]} />)
    })
    await flush()

    selected = Array.from(container.querySelectorAll<HTMLTableRowElement>('.command-error-table tbody tr.selected'))
    expect(selected).toHaveLength(1)
    expect(selected[0].textContent).toContain('HTTP 503 checkout retrying')
  })

  it('renders live command-center data when a test is selected', async () => {
    const liveTest: TestSummary = {
      id: 'live-run-1',
      name: 'Live Checkout Ramp',
      status: 'COMPLETE',
      total_vusers: 50,
      duration: '10m',
      created_at: '2026-06-08T13:00:00Z',
      started_at: '2026-06-08T13:05:00Z',
      groups: [{
        name: 'Live Checkout',
        protocol: 'http',
        script_id: 'script-live',
        script_name: 'Live Checkout Script',
        vusers: 50,
      }],
      live_metrics: {
        timestamp: '2026-06-08T13:10:00Z',
        active_vusers: 42,
        tps: 75.4,
        target_tps: 90,
        avg_response_ms: 134,
        error_pct: 0.5,
        total_transactions: 1200,
        total_errors: 6,
        p50_ms: 82,
        p90_ms: 210,
        p95_ms: 260,
        p99_ms: 410,
        groups: {
          'Live Checkout': {
            name: 'Live Checkout',
            vusers: 42,
            transactions: 1200,
            errors: 6,
            tps: 75.4,
            avg_response_ms: 134,
            p50_ms: 82,
            p90_ms: 210,
            p99_ms: 410,
          },
        },
        error_patterns: [{
          signature: 'HTTP 500 checkout spike',
          sample: 'inventory reservation returned status 500',
          count: 6,
          first_seen: '2026-06-08T13:09:00Z',
          latest_seen: '2026-06-08T13:10:00Z',
          actions: ['POST /checkout'],
          affected_groups: ['Live Checkout'],
          error_pct: 0.5,
        }],
      },
    }
    const history: MetricsHistoryPoint[] = [{
      time: '09:10:00',
      timestampMs: Date.parse('2026-06-08T13:10:00Z'),
      vusers: 42,
      tps: 75.4,
      targetTps: 90,
      avgMs: 134,
      errorPct: 0.5,
      p50: 82,
      p90: 210,
      p95: 260,
      p99: 410,
      'Live Checkout_tps': 75.4,
    }]

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-run-1" initialTest={liveTest} history={history} />)
    })

    expect(container.textContent).toContain('Live Checkout Ramp')
    expect(container.textContent).toContain('Live Checkout')
    // A failure is titled by its example; the signature only groups it.
    const drillDown = container.querySelector('[aria-label="Error drill-down"]')!
    expect(drillDown.querySelector('.command-error-item span')?.textContent).toBe('inventory reservation returned status 500')
    expect(drillDown.textContent).toContain('Grouped asHTTP 500 checkout spike')
    // One per-signature rate definition, named as such (not a windowed "Error rate").
    expect(container.textContent).toContain('Share of errors')
    expect(container.textContent).not.toContain('In-flight Run Command Center')
  })

  it('moves TPS into the primary run summary and removes the redundant hero row', async () => {
    const liveTest = buildLiveVuserTest()
    liveTest.live_metrics = {
      ...liveTest.live_metrics!,
      // total_* and error_pct describe the last one-second window; the hero
      // must show the run-to-date rate from the run_* counters instead.
      error_pct: 0,
      total_transactions: 18,
      total_errors: 0,
      run_total_transactions: 100,
      run_total_errors: 20,
    }

    await act(async () => {
      root.render(<CommandCenterPrototype testId={liveTest.id} initialTest={liveTest} history={[]} />)
    })

    const summaryMetrics = Array.from(container.querySelectorAll<HTMLElement>('.command-metric-pill'))
    expect(summaryMetrics[0].querySelector('span')?.textContent).toBe('Observed / target load')
    expect(summaryMetrics[0].querySelector('strong')?.textContent).toBe('42 / 50 VU')
    const errorRateMetric = summaryMetrics
      .find(metric => metric.querySelector('span')?.textContent === 'Transaction error rate (run to date)')
    expect(errorRateMetric?.querySelector('strong')?.textContent).toBe('16.67%')
    expect(summaryMetrics.some(metric => metric.querySelector('span')?.textContent?.startsWith('Highest'))).toBe(false)
    const tpsMetric = summaryMetrics.find(metric => metric.querySelector('span')?.textContent?.startsWith('TPS'))
    expect(tpsMetric?.querySelector('strong')?.textContent).toBe('75.4')
    expect(container.querySelector('.command-hero-strip')).toBeNull()
  })

  // A script without transactions: each iteration's second request fails,
  // so every iteration's implicit transaction fails while half the requests
  // pass. Live figures count requests, as the report and the target do.
  it('counts requests for a group whose script has no transactions', async () => {
    const liveTest = buildLiveVuserTest()
    liveTest.groups = [liveTest.groups[0], { ...liveTest.groups[0], name: 'Inventory', script_name: 'Inventory Script', vusers: 4 }]
    const checkout = liveTest.live_metrics!.groups!['Live Checkout']
    liveTest.live_metrics = {
      ...liveTest.live_metrics!,
      tps: 20, total_transactions: 20, total_errors: 3, run_total_transactions: 400, run_total_errors: 387,
      requests: 50, request_errors: 15, request_rate: 50, run_total_requests: 2_800, run_request_errors: 863,
      groups: {
        'Live Checkout': { ...checkout, transactions: 20, errors: 0, tps: 20, run_transactions: 400, run_errors: 0, requests: 20, request_rate: 20, run_requests: 1_071, run_request_errors: 0 },
        Inventory: { ...checkout, name: 'Inventory', vusers: 4, transactions: 0, errors: 3, tps: 0, run_transactions: 0, run_errors: 387, requests: 30, request_errors: 15, request_rate: 30, run_requests: 1_729, run_request_errors: 863 },
      },
    }
    await act(async () => root.render(<CommandCenterPrototype testId={liveTest.id} initialTest={liveTest} history={[]} />))

    const pill = (label: string) => Array.from(container.querySelectorAll<HTMLElement>('.command-metric-pill'))
      .find(metric => metric.querySelector('span')?.textContent === label)?.querySelector('strong')?.textContent
    expect(pill('Requests/s (last sample)')).toBe('50.0')
    expect(pill('Request error rate (run to date)')).toBe('30.82%')
    expect(pill('Highest request error rate (run to date)')).toBe('49.91% · Inventory')
    expect(container.textContent).not.toContain('Transaction error rate')

    const groupsTable = container.querySelector('[role="tabpanel"][aria-label="Groups"]')!
    expect(Array.from(groupsTable.querySelectorAll('th:not([hidden])')).map(header => header.textContent?.replace(/[▲▼·]$/, ''))).toEqual([
      'Group', 'Current VUsers', 'Target VUsers', 'Requests/s (last sample)', 'Request error rate (run to date)', 'P95 (ms)',
    ])
    const inventory = Array.from(groupsTable.querySelectorAll('tbody tr')).find(row => row.textContent?.includes('Inventory'))!
    const visibleCells = Array.from(inventory.querySelectorAll('td')).filter(cell => !cell.hidden)
    expect(visibleCells[3].textContent).toBe('30.0')
    expect(visibleCells[4].textContent).toBe('49.91%')
    expect(groupsTable.textContent).toContain('attempts, failures and error rates are run to date')
    // Only the name column is fixed; the rest can be chosen one by one.
    const pickers = Array.from(groupsTable.querySelectorAll<HTMLInputElement>('.command-column-picker input'))
    expect(pickers.slice(0, 2).map(input => [input.parentElement?.textContent, input.disabled])).toEqual([['Group', true], ['Protocol', false]])
    await click(pickers[1])
    const protocolHeader = Array.from(groupsTable.querySelectorAll<HTMLTableCellElement>('th')).find(th => th.textContent?.includes('Protocol'))
    expect(protocolHeader?.hidden).toBe(false)
    expect(protocolHeader?.getAttribute('scope')).toBe('col')
    expect(protocolHeader?.getAttribute('aria-sort')).toBeNull()
    expect(protocolHeader?.getAttribute('aria-label')).toBeNull()

    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()
    expect(dialog.textContent).toContain('Requests/s (last sample)')
    expect(dialog.textContent).toContain('Request error rate (run to date)')
    const dialogInventory = Array.from(dialog.querySelectorAll('tbody tr')).find(row => row.textContent?.includes('Inventory'))!
    expect(dialogInventory.textContent).toContain('30.0')
    expect(dialogInventory.textContent).toContain('49.91%')
  })

  it('shows the highest cumulative group error rate only for multi-group runs', async () => {
    const liveTest = buildLiveVuserTest()
    liveTest.groups = [
      liveTest.groups[0],
      { ...liveTest.groups[0], name: 'Search', script_name: 'Search Script', vusers: 25 },
    ]
    liveTest.live_metrics = {
      ...liveTest.live_metrics!,
      // The last one-second window happens to hold no errors; the run-to-date
      // counters carry the rate the run summary must show.
      total_transactions: 20,
      total_errors: 0,
      error_pct: 0,
      run_total_transactions: 180,
      run_total_errors: 20,
      groups: {
        'Live Checkout': {
          ...liveTest.live_metrics!.groups!['Live Checkout'],
          transactions: 12,
          errors: 0,
          run_transactions: 90,
          run_errors: 10,
        },
        Search: {
          ...liveTest.live_metrics!.groups!['Live Checkout'],
          name: 'Search',
          vusers: 25,
          transactions: 8,
          errors: 0,
          run_transactions: 40,
          run_errors: 10,
        },
      },
    }

    await act(async () => {
      root.render(<CommandCenterPrototype testId={liveTest.id} initialTest={liveTest} history={[]} />)
    })

    const summaryMetrics = Array.from(container.querySelectorAll<HTMLElement>('.command-metric-pill'))
    expect(summaryMetrics[0].querySelector('span')?.textContent).toBe('Observed / target load')
    expect(summaryMetrics[0].querySelector('strong')?.textContent).toBe('67 / 75 VU')
    const overall = summaryMetrics.find(metric => metric.querySelector('span')?.textContent === 'Transaction error rate (run to date)')
    const highest = summaryMetrics.find(metric => metric.querySelector('span')?.textContent === 'Highest transaction error rate (run to date)')
    expect(overall?.querySelector('strong')?.textContent).toBe('10.00%')
    expect(highest?.querySelector('strong')?.textContent).toBe('20.00% · Search')
  })

  it.each([
    { label: 'zero errors', transactions: 100, errors: 0, expected: 'No errors', danger: false },
    { label: 'no samples', transactions: 0, errors: 0, expected: 'No samples', danger: false },
    { label: 'positive ties', transactions: 99, errors: 1, expected: '1.00% · Live Checkout, Search (tied)', danger: true },
    { label: 'small nonzero errors', transactions: 100000, errors: 1, expected: '<0.01% · Live Checkout, Search (tied)', danger: true },
  ])('reports $label without misleading group attribution', async ({ transactions, errors, expected, danger }) => {
    const liveTest = buildLiveVuserTest()
    liveTest.groups = [liveTest.groups[0], { ...liveTest.groups[0], name: 'Search' }]
    const groupMetrics = liveTest.live_metrics!.groups!['Live Checkout']
    liveTest.live_metrics = {
      ...liveTest.live_metrics!, total_transactions: transactions * 2, total_errors: errors * 2,
      groups: Object.fromEntries(['Live Checkout', 'Search'].map(name => [name, { ...groupMetrics, name, transactions, errors }])),
    }
    await act(async () => root.render(<CommandCenterPrototype testId={liveTest.id} initialTest={liveTest} />))
    // Runs recorded before run counters existed fall back to the window and say so.
    const highest = Array.from(container.querySelectorAll('.command-metric-pill')).find(metric => metric.querySelector('span')?.textContent === 'Highest transaction error rate (last sample)')!
    expect(highest.querySelector('strong')?.textContent).toBe(expected)
    expect(highest.classList.contains('danger')).toBe(danger)
    if (!errors) expect(highest.textContent).not.toMatch(/Live Checkout|Search/)
  })

  it('retains table filters, full metrics and staged targets across view changes', async () => {
    await renderPrototype()
    const preset = container.querySelector<HTMLInputElement>('.command-column-preset input')!
    expect(container.querySelector('.command-scenario-table.essential-metrics')).not.toBeNull()
    const p99 = Array.from(container.querySelectorAll<HTMLInputElement>('.command-column-picker input')).find(input => input.parentElement?.textContent === 'P99 (ms)')!
    await click(p99)
    const p99Header = Array.from(container.querySelectorAll<HTMLTableCellElement>('th')).find(th => th.textContent?.includes('P99 (ms)'))
    expect(p99Header?.hidden).toBe(false)
    // Six default columns, the fixture's browser group's journeys, and P99.
    expect(container.querySelectorAll('thead th:not([hidden])').length).toBe(8)
    await click(preset)
    await changeTextInput(inputByLabel('Filter command center table rows'), 'Checkout')
    await click(buttonNamed('Graph Wall'))
    await click(buttonNamed('OPS View'))
    expect(inputByLabel('Filter command center table rows').value).toBe('Checkout')
    expect(container.querySelector<HTMLInputElement>('.command-column-preset input')?.checked).toBe(true)
    await click(tabNamed('Error details'))
    expect(inputByLabel('Filter command center table rows').value).toBe('')
    await changeTextInput(inputByLabel('Filter command center table rows'), 'not-an-error')
    expect(container.textContent).toContain('No matching errors')
    expect(container.querySelector('.command-evidence-panel')).toBeNull()
    await click(tabNamed('Groups'))
    expect(inputByLabel('Filter command center table rows').value).toBe('Checkout')
  })

  it('reports absent capacity telemetry and a genuinely empty error table', async () => {
    const run = buildLiveVuserTest()
    run.live_metrics = { ...run.live_metrics!, total_errors: 0, error_patterns: [], capacity_status: undefined }
    await act(async () => root.render(<CommandCenterPrototype testId={run.id} initialTest={run} />))
    expect(container.querySelector('[aria-label="Capacity snapshot"]')?.textContent).toContain('Telemetry unavailable')
    expect(container.querySelector('[aria-label="Capacity snapshot"]')?.textContent).not.toContain('10 / 12')
    await click(tabNamed('Error details'))
    expect(container.textContent).toContain('No errors recorded.')
    expect(container.querySelector('.command-evidence-panel')).toBeNull()
    const pending = { ...run, live_metrics: { ...run.live_metrics!, total_errors: 3 } }
    await act(async () => root.render(<CommandCenterPrototype testId={pending.id} initialTest={pending} />))
    expect(container.textContent).toContain('Errors recorded; signatures are not available yet.')
    await click(buttonNamed('Graph Wall'))
    expect(buttonNamed('Adjust run')).toBeDefined()
    expect(container.querySelector('[aria-label="Run summary"]')?.textContent).toContain('TPS')
  })

  it('labels advanced navigation and restores focus after a retained details visit', async () => {
    const liveTest = buildLiveVuserTest()
    const onOpenExecution = vi.fn()
    const render = (active: boolean) => root.render(<CommandCenterPrototype testId={liveTest.id} initialTest={liveTest} active={active} onOpenExecution={onOpenExecution} />)
    await act(async () => render(true))
    const trigger = buttonNamed('Advanced run details')
    await click(trigger)
    expect(onOpenExecution).toHaveBeenCalledWith(liveTest.id)
    await act(async () => render(false))
    expect(container.textContent).not.toContain('Open analysis')
    await act(async () => render(true))
    expect(document.activeElement).toBe(trigger)
  })

  it('never reuses same-signature evidence across routed runs', async () => {
    const withEvidencePattern = (id: string, name: string): TestSummary => ({
      ...buildLiveVuserTest(),
      id,
      name,
      live_metrics: {
        ...buildLiveVuserTest().live_metrics!,
        error_patterns: [{
          signature: 'HTTP 500 shared signature',
          sample: 'shared failure',
          count: 1,
          first_seen: '2026-06-08T13:09:00Z',
          latest_seen: '2026-06-08T13:10:00Z',
          actions: ['POST /checkout'],
          affected_groups: ['Live Checkout'],
          evidence_count: 1,
        }],
      },
    })
    let resolveRunB: ((response: Response) => void) | undefined
    vi.spyOn(globalThis, 'fetch').mockImplementation(input => {
      const url = requestUrl(input)
      if (url.includes('/tests/run-a/errors/evidence')) {
        return Promise.resolve(jsonResponse({ evidence: [{
          id: 'evidence-a',
          signature: 'HTTP 500 shared signature',
          action: 'RUN A EVIDENCE',
          group: 'Live Checkout',
          timestamp: '2026-06-08T13:10:00Z',
          duration_ms: 100,
          status: 'failed',
          status_code: 500,
        }] }))
      }
      if (url.includes('/tests/run-b/errors/evidence')) {
        return new Promise<Response>(resolve => { resolveRunB = resolve })
      }
      return Promise.resolve(jsonResponse({}))
    })

    await act(async () => {
      root.render(<CommandCenterPrototype testId="run-a" initialTest={withEvidencePattern('run-a', 'Run A')} history={[]} />)
    })
    await click(tabNamed('Error details'))
    await flush()
    expect(container.textContent).toContain('RUN A EVIDENCE')
    // The row is titled by its example, with the signature that groups it beneath.
    const errorTable = container.querySelector('table[aria-label="Error patterns"]')!
    expect(errorTable.querySelector('thead th')?.textContent).toContain('Error')
    expect(errorTable.querySelector('tbody td strong')?.textContent).toBe('shared failure')
    expect(errorTable.querySelector('tbody td .command-table-subtext')?.textContent).toBe('Grouped as HTTP 500 shared signature')
    expect(container.querySelector('[aria-label="Live error evidence"] .command-evidence-header strong')?.textContent).toBe('shared failure')

    await act(async () => {
      root.render(<CommandCenterPrototype testId="run-b" initialTest={withEvidencePattern('run-b', 'Run B')} history={[]} />)
      await Promise.resolve()
    })

    expect(container.textContent).not.toContain('RUN A EVIDENCE')
    expect(container.textContent).not.toContain('Loading live evidence')
    expect(container.querySelector('[aria-label="Live error evidence"]')?.getAttribute('aria-busy')).toBe('true')

    await act(async () => {
      resolveRunB?.(jsonResponse({ evidence: [{
        id: 'evidence-b',
        signature: 'HTTP 500 shared signature',
        action: 'RUN B EVIDENCE',
        group: 'Live Checkout',
        timestamp: '2026-06-08T13:11:00Z',
        duration_ms: 120,
        status: 'failed',
        status_code: 500,
      }] }))
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(container.textContent).toContain('RUN B EVIDENCE')
    expect(container.textContent).not.toContain('RUN A EVIDENCE')
  })

  it('refreshes same-signature evidence only when its count or latest evidence changes', async () => {
    const withEvidenceFreshness = (evidenceCount: number, latestEvidenceId: string): TestSummary => ({
      ...buildLiveVuserTest(),
      live_metrics: {
        ...buildLiveVuserTest().live_metrics!,
        error_patterns: [{
          signature: 'HTTP 500 evolving signature',
          sample: 'evolving failure',
          count: evidenceCount,
          first_seen: '2026-06-08T13:09:00Z',
          latest_seen: '2026-06-08T13:10:00Z',
          actions: ['POST /checkout'],
          affected_groups: ['Live Checkout'],
          evidence_count: evidenceCount,
          latest_evidence_id: latestEvidenceId,
        }],
      },
    })
    let evidenceCalls = 0
    vi.spyOn(globalThis, 'fetch').mockImplementation(input => {
      const url = requestUrl(input)
      if (url.includes('/tests/live-vuser-1/errors/evidence')) {
        evidenceCalls += 1
        return Promise.resolve(jsonResponse({ evidence: [{
          id: `evidence-${evidenceCalls}`,
          signature: 'HTTP 500 evolving signature',
          action: `EVIDENCE VERSION ${evidenceCalls}`,
          group: 'Live Checkout',
          timestamp: '2026-06-08T13:10:00Z',
          duration_ms: 100,
          status: 'failed',
          status_code: 500,
        }] }))
      }
      return Promise.resolve(jsonResponse({}))
    })

    const firstSnapshot = withEvidenceFreshness(1, 'evidence-1')
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={firstSnapshot} history={[]} />)
    })
    await click(tabNamed('Error details'))
    await flush()
    expect(evidenceCalls).toBe(1)
    expect(container.textContent).toContain('EVIDENCE VERSION 1')

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={firstSnapshot} history={[]} />)
    })
    await flush()
    expect(evidenceCalls).toBe(1)

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={withEvidenceFreshness(2, 'evidence-1')} history={[]} />)
    })
    await flush()
    expect(evidenceCalls).toBe(2)
    expect(container.textContent).toContain('EVIDENCE VERSION 2')

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={withEvidenceFreshness(2, 'evidence-2')} history={[]} />)
    })
    await flush()
    expect(evidenceCalls).toBe(3)
    expect(container.textContent).toContain('EVIDENCE VERSION 3')
  })

  it('starts a reserved run from the command center', async () => {
    const reservedTest: TestSummary = {
      id: 'reserved-run-1',
      ref_key: 'RUN-RESERVED',
      name: 'Reserved Checkout Ramp',
      status: 'RESERVED',
      total_vusers: 50,
      duration: '10m',
      created_at: '2026-06-08T13:00:00Z',
      scheduled_start_at: '2026-06-08T13:15:00Z',
      groups: [{
        name: 'Live Checkout',
        protocol: 'http',
        script_id: 'script-live',
        script_name: 'Live Checkout Script',
        vusers: 50,
      }],
    }
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify({
      status: 'started',
      test_id: 'reserved-run-1',
      test: {
        ...reservedTest,
        status: 'INITIALIZING',
      },
    }), { headers: { 'content-type': 'application/json' } }))

    await act(async () => {
      root.render(<CommandCenterPrototype testId="reserved-run-1" initialTest={reservedTest} history={[]} />)
    })

    const controlShelf = container.querySelector('[aria-label="Command center run controls"]')
    expect(controlShelf?.textContent).toContain('RESERVED')
    expect(controlShelf?.textContent).toContain('Start run')
    expect(controlShelf?.textContent).not.toContain('Pause')
    expect(controlShelf?.textContent).not.toContain('Stop')

    await click(buttonNamed('Start run'))
    await confirmRunAction('Start run')
    await act(async () => {
      await Promise.resolve()
    })

    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining('/api/v1/tests/reserved-run-1/start'),
      expect.objectContaining({ method: 'POST' }),
    )
    expect(controlShelf?.textContent).toContain('Start requested. Run is initializing.')
    fetchMock.mockRestore()
  })

  it('renders terminal runs as historical read-only snapshots with archive navigation', async () => {
    const openExecution = vi.fn()
    const openArchive = vi.fn()
    const completedTest: TestSummary = {
      id: 'completed-run-1',
      ref_key: 'RUN-COMPLETE',
      name: 'Completed Checkout',
      status: 'COMPLETE',
      total_vusers: 50,
      duration: '10m',
      created_at: '2026-06-08T13:00:00Z',
      started_at: '2026-06-08T13:05:00Z',
      archive: {
        test_id: 'completed-run-1',
        schema_version: '1',
        archive_path: '/archives/completed-run-1',
        manifest_path: '/archives/completed-run-1/manifest.json',
        transaction_count: 1200,
        resource_sample_count: 0,
        interval_summary_count: 0,
        created_at: '2026-06-08T13:00:00Z',
        completed_at: '2026-06-08T13:10:00Z',
      },
      groups: [{
        name: 'Live Checkout',
        protocol: 'http',
        script_id: 'script-live',
        script_name: 'Live Checkout Script',
        vusers: 50,
      }],
      live_metrics: {
        timestamp: '2026-06-08T13:10:00Z',
        active_vusers: 0,
        tps: 0,
        avg_response_ms: 134,
        error_pct: 0.5,
        total_transactions: 1200,
        total_errors: 6,
        p50_ms: 82,
        p90_ms: 210,
        p95_ms: 260,
        p99_ms: 410,
        groups: {
          'Live Checkout': {
            name: 'Live Checkout',
            vusers: 0,
            transactions: 1200,
            errors: 6,
            tps: 0,
            avg_response_ms: 134,
            p50_ms: 82,
            p90_ms: 210,
            p99_ms: 410,
          },
        },
      },
    }

    await act(async () => {
      root.render(
        <CommandCenterPrototype
          testId="completed-run-1"
          initialTest={completedTest}
          history={[]}
          statusOverride="RUNNING"
          onOpenExecution={openExecution}
          onOpenArchive={openArchive}
        />,
      )
    })

    expect(container.textContent).toContain('Historical run snapshot')
    expect(container.textContent).toContain('Live pause, stop, abort, and scaling controls are unavailable.')
    expect(container.textContent).toContain('Open results archive')
    expect(container.textContent).not.toContain('Pause')
    expect(container.textContent).not.toContain('Stop')
    expect(container.textContent).not.toContain('Abort')
    expect(container.textContent).not.toContain('Apply')
    expect(container.querySelector('[aria-label="Live Checkout target VUsers"]')).toBeNull()
    expect(container.textContent).toContain('0 / 50 VU')
    expect(container.querySelector('[aria-label="Command center run tables"]')).not.toBeNull()

    const archiveButton = buttonNamed('Open results archive')
    expect(archiveButton.className).toContain('btn-primary')

    await click(archiveButton)

    expect(openArchive).toHaveBeenCalledWith('completed-run-1')
    expect(openExecution).not.toHaveBeenCalled()
  })

  it('states an ended run\'s root cause and opens it from the historical banner', async () => {
    const openRootCause = vi.fn()
    const getRootCauseAssessment = vi.fn().mockResolvedValue({ ...rcaTestResponse(), origin: 'automatic' })
    const ended = { id: 'ended-run', name: 'Ended', status: 'COMPLETE', total_vusers: 5, duration: '5m', created_at: '2026-06-08T13:00:00Z',
      archive: { test_id: 'ended-run', schema_version: '1', archive_path: '/a', manifest_path: '/a/manifest.json', transaction_count: 10, resource_sample_count: 0, interval_summary_count: 0, created_at: '2026-06-08T13:00:00Z', completed_at: '2026-06-08T13:05:00Z' },
      groups: [] } as unknown as TestSummary
    await act(async () => {
      root.render(
        <ApiContext.Provider value={{ getRootCauseAssessment } as unknown as ApiServices}>
          <CommandCenterPrototype testId="ended-run" initialTest={ended} history={[]} onOpenArchive={vi.fn()} onOpenRootCause={openRootCause} />
        </ApiContext.Provider>,
      )
    })
    await act(async () => { await Promise.resolve() })
    expect(getRootCauseAssessment).toHaveBeenCalledWith('ended-run', expect.objectContaining({ signal: expect.anything() }))
    expect(container.querySelector('.command-history-root-cause')?.textContent).toBe('Root cause: #1 Resource pressure (medium confidence)')
    await click(buttonNamed('Open root cause'))
    expect(openRootCause).toHaveBeenCalledWith('ended-run')
  })

  it('says an archived run has no analysis rather than promising an automatic one', async () => {
    // The banner shows once the archive is ready, when an automatic analysis
    // would already be queued; a run archived before the project turned
    // automatic analysis on never gets one.
    const getRootCauseAssessment = vi.fn().mockResolvedValue({ state: 'none', presented: true, analysis_enabled: true, auto_analyze: true })
    const ended = { id: 'ended-run', name: 'Ended', status: 'COMPLETE', total_vusers: 5, duration: '5m', created_at: '2026-06-08T13:00:00Z',
      archive: { test_id: 'ended-run', schema_version: '1', archive_path: '/a', manifest_path: '/a/manifest.json', transaction_count: 10, resource_sample_count: 0, interval_summary_count: 0, created_at: '2026-06-08T13:00:00Z', completed_at: '2026-06-08T13:05:00Z' },
      groups: [] } as unknown as TestSummary
    await act(async () => {
      root.render(
        <ApiContext.Provider value={{ getRootCauseAssessment } as unknown as ApiServices}>
          <CommandCenterPrototype testId="ended-run" initialTest={ended} history={[]} onOpenArchive={vi.fn()} onOpenRootCause={vi.fn()} />
        </ApiContext.Provider>,
      )
    })
    await act(async () => { await Promise.resolve() })
    expect(container.querySelector('.command-history-root-cause')?.textContent).toBe('Root cause: No analysis yet')
  })

  it('points historical runs without archive snapshots to the Results folder', async () => {
    const openResults = vi.fn()
    const failedTest: TestSummary = {
      id: 'failed-run-1',
      ref_key: 'RUN-FAILED',
      name: 'Failed Checkout',
      status: 'FAILED',
      total_vusers: 25,
      duration: '8m',
      created_at: '2026-06-08T14:00:00Z',
      ended_at: '2026-06-08T14:08:00Z',
      groups: [{
        name: 'Checkout',
        protocol: 'http',
        script_id: 'script-checkout',
        script_name: 'Checkout Script',
        vusers: 25,
      }],
    }

    await act(async () => {
      root.render(
        <CommandCenterPrototype
          testId="failed-run-1"
          initialTest={failedTest}
          history={[]}
          onOpenResults={openResults}
        />,
      )
    })

    expect(container.textContent).toContain('Historical run snapshot')
    expect(container.textContent).toContain('Historical results can be opened from the Results folder')
    expect(container.textContent).toContain('Open Results')
    expect(container.textContent).not.toContain('Open results archive')

    await click(buttonNamed('Open Results'))

    expect(openResults).toHaveBeenCalledOnce()
  })

  it('uses per-group TPS target edits for goal-oriented live runs', async () => {
    const liveTest: TestSummary = {
      id: 'live-goal-1',
      ref_key: 'RUN-20260608-GOAL',
      name: 'Live Goal Checkout',
      status: 'RUNNING',
      duration: '30m',
      total_vusers: 50,
      created_at: '2026-06-08T13:00:00Z',
      started_at: '2026-06-08T13:05:00Z',
      scenario_mode: 'goal_oriented',
      goal_config: {
        target_average_tps: 90,
        min_vusers: 10,
        max_vusers: 200,
      },
      goal_targets: {
        'Live Checkout': {
          group: 'Live Checkout',
          target_tps: 90,
          updated_at: '2026-06-08T13:05:00Z',
        },
      },
      groups: [{
        name: 'Live Checkout',
        protocol: 'http',
        script_id: 'script-live',
        script_name: 'Live Checkout Script',
        vusers: 50,
      }],
      live_metrics: {
        timestamp: '2026-06-08T13:10:00Z',
        active_vusers: 42,
        tps: 75.4,
        target_tps: 90,
        throughput_gap_pct: 16.2,
        throughput_target_missed: true,
        avg_response_ms: 134,
        error_pct: 0.5,
        total_transactions: 1200,
        total_errors: 6,
        p50_ms: 82,
        p90_ms: 210,
        p95_ms: 260,
        p99_ms: 410,
        goal_status: {
          mode: 'goal_oriented',
          current_tps: 75.4,
          current_total_vusers: 42,
          target_average_tps: 90,
          suggested_total_vusers: 56,
          min_vusers: 10,
          max_vusers: 200,
        },
        groups: {
          'Live Checkout': {
            name: 'Live Checkout',
            vusers: 42,
            transactions: 1200,
            errors: 6,
            tps: 75.4,
            target_tps: 90,
            throughput_gap_pct: 16.2,
            throughput_target_missed: true,
            avg_response_ms: 134,
            p50_ms: 82,
            p90_ms: 210,
            p99_ms: 410,
          },
        },
      },
    }

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-goal-1" initialTest={liveTest} history={[]} />)
    })

    const groupsTable = container.querySelector('[role="tabpanel"][aria-label="Groups"]')!
    expect(groupsTable.textContent).toContain('Target TPS')
    expect(groupsTable.textContent).toContain('Gap to target')
    const tableGoalRow = Array.from(groupsTable.querySelectorAll('tbody tr')).find(row => row.textContent?.includes('Live Checkout'))!
    expect(tableGoalRow.textContent).toContain('75.4')
    expect(tableGoalRow.textContent).toContain('16.2% under')
    // The VUser guardrail bounds the whole run, so it is stated once, not on each group.
    expect(groupsTable.querySelector('.command-table-caption')?.textContent).toContain('The goal controller keeps the whole run between 10 and 200 VUsers.')
    expect(tableGoalRow.textContent).not.toContain('guardrail')
    // VUsers and throughput are separate pills; the throughput pill carries the target and the gap.
    const pills = Array.from(container.querySelectorAll<HTMLElement>('.command-metric-pill'))
    const activeLoad = pills.find(metric => metric.querySelector('span')?.textContent === 'Active VUsers')
    expect(activeLoad?.querySelector('strong')?.textContent).toBe('42 VU')
    const throughputPill = pills.find(metric => metric.querySelector('span')?.textContent?.endsWith('/ target'))
    expect(throughputPill?.querySelector('strong')?.textContent).toBe('75.4 of 90.0 · 16.2% under')
    const projected = Array.from(container.querySelectorAll('.command-capacity-snapshot .command-metric-pill')).find(metric => metric.querySelector('span')?.textContent === 'Projected')
    expect(projected?.querySelector('strong')?.textContent).toBe('50 VU')

    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()
    expect(dialog.querySelector('[aria-label="Load transition mode"]')).toBeNull()
    expect(dialog.textContent).toContain('suggested 56 VU')
    expect(dialog.textContent).toContain('The goal controller keeps the whole run between 10 and 200 VUsers.')
    const goalRow = dialog.querySelector('tbody tr')!
    expect(goalRow.querySelector('.command-tps-stack small')?.textContent).toBe('target 90.0 TPS / 16.2% under')

    const targetInput = inputWithin(dialog, 'Live Checkout target TPS')
    expect(targetInput.value).toBe('90')
    expect(dialog.querySelector('.command-target-indicator')?.getAttribute('data-scale-max')).toBe('180')

    await changeNumberInput(targetInput, '120')
    expect(dialog.querySelector('.command-target-indicator')?.getAttribute('data-scale-max')).toBe('240')
    // Until it is applied the gap is still measured against, and named with, 90.
    expect(goalRow.querySelector('.command-tps-stack small')?.textContent).toBe('target 90.0 TPS / 16.2% under')

    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-adjustments/preview') || url.includes('/runtime-adjustments')) {
        return jsonResponse({
          test_id: 'live-goal-1',
          decision: 'allowed',
          revision: 'goal-rev-1',
          groups: [{
            name: 'Live Checkout',
            current_duration: '30m',
            target_duration: '30m',
            current_vusers: 50,
            target_vusers: 50,
            target_tps: 120,
          }],
          impact: {
            scenario_duration: '30m',
            peak_vusers: 50,
            recommended_generators: 1,
          },
          conflicts: [],
        })
      }
      return jsonResponse({})
    })

    await click(buttonWithin(dialog, 'Review changes'))
    await flush()
    await click(buttonWithin(dialog, 'Apply changes'))
    await flush()

    expect(globalThis.fetch).toHaveBeenCalledWith(
      expect.stringContaining('/api/v1/tests/live-goal-1/runtime-adjustments'),
      expect.objectContaining({
        method: 'PATCH',
        body: JSON.stringify({
          groups: [{ name: 'Live Checkout', target_duration: '30m', target_tps: 120 }],
          transition: 'immediate',
          expected_revision: 'goal-rev-1',
        }),
      }),
    )
    expect(container.textContent).toContain('Runtime adjusted to 30m; peak load 50 VUsers.')
    expect(container.textContent).toContain('120.0')
  })

  // A traffic profile moves its targets during the run. The page loaded with
  // stale stored targets (1.0) must show the target in force now (4.0, from
  // the live sample), where the run is in its profile, and an overshoot as
  // such — the review's replay showed "Target 1.0 TPS" while the engine held 4.
  it('shows a traffic-profile group at its current target and profile point, over or under', async () => {
    const startedAt = new Date(Date.now() - 45_000).toISOString()
    const liveTest: TestSummary = {
      id: 'live-profile-1',
      name: 'Profile replay checkout',
      status: 'RUNNING',
      duration: '2m',
      total_vusers: 2,
      created_at: startedAt,
      started_at: startedAt,
      scenario_mode: 'goal_oriented',
      goal_config: { target_average_tps: 2, min_vusers: 1, max_vusers: 20 },
      goal_targets: { Store_Browse: { group: 'Store_Browse', target_tps: 1, updated_at: startedAt } },
      traffic_profile: {
        version: 1,
        source: { kind: 'file' },
        value_semantics: 'tps',
        runtime_target: 'tps',
        interpolation: 'step',
        source_duration: '10m0s',
        target_duration: '2m0s',
        mappings: [{
          series_key: 'checkout',
          series_name: 'checkout',
          group_name: 'Store_Browse',
          peak_target: 5,
          points: [
            { offset_ms: 0, target: 1 }, { offset_ms: 12000, target: 1.5 }, { offset_ms: 24000, target: 2.5 },
            { offset_ms: 36000, target: 4 }, { offset_ms: 48000, target: 5 },
          ],
        }],
      } as TestSummary['traffic_profile'],
      groups: [{ name: 'Store_Browse', protocol: 'http', script_id: 'script-browse', script_name: 'Store_Browse', vusers: 2 }],
      live_metrics: {
        timestamp: new Date().toISOString(),
        active_vusers: 2,
        tps: 4.6,
        target_tps: 4,
        avg_response_ms: 40,
        error_pct: 0,
        total_transactions: 120,
        total_errors: 0,
        p50_ms: 30,
        p90_ms: 60,
        p95_ms: 70,
        p99_ms: 90,
        groups: {
          Store_Browse: { name: 'Store_Browse', vusers: 2, transactions: 120, errors: 0, tps: 4.6, target_tps: 4, avg_response_ms: 40, p50_ms: 30, p90_ms: 60, p99_ms: 90 },
        },
      },
    }

    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-profile-1" initialTest={liveTest} history={[]} />)
    })

    const groupsTable = container.querySelector('[role="tabpanel"][aria-label="Groups"]')!
    expect(groupsTable.querySelector('.command-group-name small')?.textContent).toMatch(/^point 4\/5, next 5\.0 TPS in /)
    expect(groupsTable.textContent).toContain('15.0% over')

    await click(buttonNamed('Adjust run'))
    const dialog = adjustRunDialog()
    expect(inputWithin(dialog, 'Store_Browse target TPS').value).toBe('4')
    expect(dialog.querySelector('.command-tps-stack small')?.textContent).toBe('target 4.0 TPS / 15.0% over')
    expect(dialog.querySelector('.command-group-name small')?.textContent).toMatch(/^http \/ profile point 4 of 5, next 5\.0 TPS in /)
  })

  it('opens a context menu on a live group row and launches the Runtime Settings dialog', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/groups/Live%20Checkout/runtime-settings')) {
        return jsonResponse({
          test_id: 'live-vuser-1',
          ref_key: 'RUN-20260608-VUSER',
          group: 'Live Checkout',
          group_index: 0,
          script_name: 'Live Checkout Script',
          protocol: 'http',
          status: 'RUNNING',
          editable: false,
          editable_reason: 'run is RUNNING; settings were locked when the run left the pre-start queue',
          editable_fields: ['pacing', 'think_time'],
          effective_settings: { pacing: { type: 'fixed_delay', delay_ms: 750 } },
        })
      }
      if (url.includes('/dsl/config-defaults')) return jsonResponse({ config: {} })
      return jsonResponse({})
    })
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={buildLiveVuserTest()} history={[]} />)
    })

    const groupRow = container.querySelector('[aria-label="Groups"] tbody tr') as HTMLElement
    expect(groupRow).not.toBeNull()
    expect(groupRow.tabIndex).toBe(0)
    await act(async () => {
      groupRow.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 120, clientY: 140 }))
    })

    const menu = document.querySelector('.command-group-context-menu') as HTMLElement
    expect(menu).not.toBeNull()
    expect(menu.tabIndex).toBe(-1)
    const menuItems = Array.from(menu.querySelectorAll('button')).map(button => button.textContent?.trim())
    expect(menuItems).toEqual(['Runtime settings', 'Inputs', 'Adjust run'])

    await click(buttonWithin(menu, 'Runtime settings'))
    await flush()

    expect(document.querySelector('.command-group-context-menu')).toBeNull()
    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    expect(dialog).not.toBeNull()
    expect(dialog.textContent).toContain('Runtime settings · Live Checkout')
    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining('/api/v1/tests/live-vuser-1/groups/Live%20Checkout/runtime-settings'),
      expect.anything(),
    )
    // A running run is read-only: the reason banner shows and there is no save action.
    expect(dialog.textContent).toContain('Read-only')
    // The read-only summary prints values in the editor's words, not raw enum or JSON text.
    expect(dialog.textContent).toContain('Pacing mode: Fixed delay')
    expect(dialog.textContent).not.toContain('fixed_delay')
    expect(Array.from(dialog.querySelectorAll('button')).some(button => button.textContent?.includes('Save to run'))).toBe(false)
  })

  it('exposes group actions as a real button and keeps its keyboard menu inside a narrow viewport', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    vi.spyOn(window, 'innerWidth', 'get').mockReturnValue(120)
    vi.spyOn(window, 'innerHeight', 'get').mockReturnValue(80)
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={buildLiveVuserTest()} history={[]} />)
    })

    const action = container.querySelector('button.command-group-name[aria-haspopup="menu"]') as HTMLButtonElement | null
    expect(action).toBeTruthy()
    expect(action?.getAttribute('aria-label')).toBe('Live Checkout group actions')
    expect(action?.closest('td')).toBeTruthy()
    if (!action) return

    await click(action)
    await flush()

    const menu = document.querySelector('.command-group-context-menu') as HTMLElement | null
    expect(menu).not.toBeNull()
    expect(menu?.style.left).toBe('8px')
    expect(menu?.style.top).toBe('8px')
    expect(document.activeElement?.textContent).toContain('Runtime settings')
  })

  it('opens the group actions menu from a focused row with Shift+F10', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={buildLiveVuserTest()} history={[]} />)
    })

    const groupRow = container.querySelector('[aria-label="Groups"] tbody tr') as HTMLElement
    groupRow.focus()
    await act(async () => {
      groupRow.dispatchEvent(new KeyboardEvent('keydown', {
        bubbles: true,
        cancelable: true,
        key: 'F10',
        shiftKey: true,
      }))
    })
    await flush()

    expect(document.querySelector('.command-group-context-menu')).not.toBeNull()
    expect(document.activeElement?.textContent).toContain('Runtime settings')
  })

  it('positions the portaled group context menu with --dashboard-zoom, live zoom changes, and internal scroll retention', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(jsonResponse({}))
    vi.spyOn(window, 'innerWidth', 'get').mockReturnValue(400)
    vi.spyOn(window, 'innerHeight', 'get').mockReturnValue(300)
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.classList.contains('command-group-context-menu')) {
        return { left: 0, top: 0, right: 240, bottom: 140, width: 240, height: 140, x: 0, y: 0, toJSON: () => ({}) } as DOMRect
      }
      return { left: 20, top: 30, right: 120, bottom: 60, width: 100, height: 30, x: 20, y: 30, toJSON: () => ({}) } as DOMRect
    })
    try {
      document.documentElement.style.setProperty('--dashboard-zoom', '2')
      await act(async () => {
        root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={buildLiveVuserTest()} history={[]} />)
      })

      const groupRow = container.querySelector('[aria-label="Groups"] tbody tr') as HTMLElement
      await act(async () => {
        groupRow.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 300, clientY: 250 }))
      })
      await flush()

      const menu = document.querySelector('.command-group-context-menu') as HTMLElement | null
      expect(menu).not.toBeNull()
      // placed = { left: 300 - 240 = 60, top: 250 - 140 = 110 }; divided by zoom 2 => 30, 55.
      expect(menu?.style.left).toBe('30px')
      expect(menu?.style.top).toBe('55px')

      // Live zoom change to 0.5 recomputes unzoomed coordinates (60 / 0.5 = 120, 110 / 0.5 = 220).
      await act(async () => {
        document.documentElement.style.setProperty('--dashboard-zoom', '0.5')
        await new Promise(resolve => window.setTimeout(resolve, 0))
      })
      expect(menu?.style.left).toBe('120px')
      expect(menu?.style.top).toBe('220px')

      // Scrolling inside the menu itself keeps it open; external scroll dismisses it.
      await act(async () => {
        menu?.dispatchEvent(new Event('scroll', { bubbles: false }))
      })
      expect(document.querySelector('.command-group-context-menu')).not.toBeNull()

      await act(async () => {
        window.dispatchEvent(new Event('scroll'))
      })
      expect(document.querySelector('.command-group-context-menu')).toBeNull()
    } finally {
      rectSpy.mockRestore()
      document.documentElement.style.removeProperty('--dashboard-zoom')
    }
  })

  it('opens the Inputs dialog from the group context menu', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/api/v1/tests/live-vuser-1/inputs')) {
        return jsonResponse({
          test_id: 'live-vuser-1',
          status: 'RUNNING',
          editable: false,
          groups: [
            {
              name: 'Live Checkout',
              group_index: 0,
              script_id: 'script-1',
              script_name: 'Live Checkout Script',
              data: [
                { alias: 'accounts', columns: ['user', 'region'], source: 'script' },
              ],
              parameters: [
                {
                  name: 'Region',
                  effective: { name: 'Region', type: 'list', values: ['east', 'west'], update: 'once', selection: 'random' },
                },
              ],
            },
          ],
        })
      }
      return jsonResponse({})
    })
    await act(async () => {
      root.render(<CommandCenterPrototype testId="live-vuser-1" initialTest={buildLiveVuserTest()} history={[]} />)
    })

    const groupRow = container.querySelector('[aria-label="Groups"] tbody tr') as HTMLElement
    await act(async () => {
      groupRow.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 90, clientY: 100 }))
    })
    const menu = document.querySelector('.command-group-context-menu') as HTMLElement
    await click(buttonWithin(menu, 'Inputs'))
    await flush()

    const dialog = document.querySelector('.group-run-settings-dialog') as HTMLElement
    expect(dialog).not.toBeNull()
    expect(dialog.textContent).toContain('Inputs — run live-vuser-1')
    expect(dialog.textContent).toContain('Region')
    expect(dialog.textContent).toContain('east, west')
    expect(dialog.textContent).toContain('accounts')
  })

  it('offers only Adjust run and omits server settings/inputs in the local prototype group menu', async () => {
    await renderPrototype()

    const groupRow = container.querySelector('[aria-label="Groups"] tbody tr') as HTMLElement
    expect(groupRow).not.toBeNull()
    await act(async () => {
      groupRow.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 90, clientY: 100 }))
    })

    const menu = document.querySelector('.command-group-context-menu') as HTMLElement | null
    expect(menu).not.toBeNull()
    const items = Array.from(menu!.querySelectorAll('button')).map(button => button.textContent?.trim())
    expect(items).toEqual(['Adjust run'])
  })

  async function renderPrototype() {
    await act(async () => {
      root.render(<CommandCenterPrototype prototypeMode />)
    })
    // prototypeMode pulls its demo fixtures through a dynamic import so they
    // stay out of the production Command Center chunk. Awaiting the same module
    // settles the component's own import and flushes the resulting render.
    await act(async () => {
      await import('./commandCenterPrototypeFixtures')
    })
  }

  function buttonNamed(name: string) {
    const button = Array.from(container.querySelectorAll('button, a')).find(candidate => candidate.textContent?.includes(name))
    expect(button, `Expected button named ${name}`).toBeDefined()
    return button as HTMLButtonElement
  }

  function buttonByAriaLabel(label: string) {
    const button = container.querySelector(`button[aria-label="${label}"]`) as HTMLButtonElement | null
    expect(button, `Expected button labeled ${label}`).not.toBeNull()
    return button as HTMLButtonElement
  }

  function tabNamed(name: string) {
    const tab = Array.from(container.querySelectorAll('button[role="tab"]')).find(candidate => candidate.textContent?.includes(name))
    expect(tab, `Expected tab named ${name}`).toBeDefined()
    return tab as HTMLButtonElement
  }

  function buttonWithin(rootElement: Element, name: string) {
    const button = Array.from(rootElement.querySelectorAll('button')).find(candidate => candidate.textContent?.includes(name))
    expect(button, `Expected button named ${name}`).toBeDefined()
    return button as HTMLButtonElement
  }

  function adjustRunDialog() {
    const dialog = document.querySelector('.runtime-adjustment-dialog') as HTMLElement | null
    expect(dialog, 'Expected Adjust run dialog').not.toBeNull()
    return dialog as HTMLElement
  }

  function inputWithin(rootElement: Element, label: string) {
    const input = rootElement.querySelector(`input[aria-label="${label}"]`) as HTMLInputElement | null
    expect(input, `Expected input labeled ${label}`).not.toBeNull()
    return input as HTMLInputElement
  }

  function inputByLabel(label: string) {
    const input = container.querySelector(`input[aria-label="${label}"]`) as HTMLInputElement | null
    expect(input, `Expected input labeled ${label}`).not.toBeNull()
    return input as HTMLInputElement
  }

  // Start/Pause/Stop/Abort route through a confirmation dialog before firing.
  async function confirmRunAction(label: string) {
    const dialog = container.querySelector('.confirm-run-action-modal')
    expect(dialog).not.toBeNull()
    const button = Array.from(dialog?.querySelectorAll('button') ?? [])
      .find(candidate => candidate.textContent?.trim() === label) as HTMLButtonElement | undefined
    expect(button).toBeDefined()
    await click(button as HTMLButtonElement)
  }

  async function click(element: HTMLElement) {
    await act(async () => {
      element.click()
    })
  }

  function jsonResponse(body: unknown) {
    return new Response(JSON.stringify(body), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    })
  }

  function requestUrl(input: RequestInfo | URL) {
    if (typeof input === 'string') return input
    if (input instanceof URL) return input.toString()
    return input.url
  }

  // Flush the chained async effects (discover -> select -> load) plus their
  // re-renders. A few act() turns covers the microtask hops between them.
  async function flush(times = 5) {
    for (let i = 0; i < times; i++) {
      await act(async () => {
        await Promise.resolve()
      })
    }
  }

  async function changeNumberInput(input: HTMLInputElement, value: string) {
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      setter?.call(input, value)
      input.dispatchEvent(new Event('input', { bubbles: true }))
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
  }

  async function changeTextInput(input: HTMLInputElement, value: string) {
    await changeNumberInput(input, value)
  }

  it.each(['zero', 'missing'])('keeps %s pre-sample response metrics unavailable on a running workload', async mode => {
    const liveTest = buildLiveVuserTest()
    liveTest.live_metrics = mode === 'missing' ? undefined : { ...liveTest.live_metrics!, total_transactions: 0, total_errors: 0, tps: 0, error_pct: 0 }
    vi.spyOn(window, 'fetch').mockImplementation(() => Promise.resolve(jsonResponse({})))
    await act(async () => { root.render(<CommandCenterPrototype testId={liveTest.id} initialTest={liveTest} history={[]} />) })
    expect(container.querySelector('[aria-label="No request samples"]')).not.toBeNull()
    expect(container.querySelector('[aria-label="Run summary"]')?.textContent).toContain('No samples')
    expect(container.querySelector('[aria-label="Run summary"]')?.textContent).not.toContain('0.0%')
  })

  function buildLiveVuserTest(): TestSummary {
    return {
      id: 'live-vuser-1',
      ref_key: 'RUN-20260608-VUSER',
      name: 'Live VUser Checkout',
      status: 'RUNNING',
      total_vusers: 50,
      duration: '10m',
      created_at: '2026-06-08T13:00:00Z',
      started_at: '2026-06-08T13:05:00Z',
      groups: [{
        name: 'Live Checkout',
        protocol: 'http',
        script_id: 'script-live',
        script_name: 'Live Checkout Script',
        vusers: 50,
      }],
      live_metrics: {
        timestamp: '2026-06-08T13:10:00Z',
        active_vusers: 42,
        tps: 75.4,
        target_tps: 90,
        avg_response_ms: 134,
        error_pct: 0.5,
        total_transactions: 1200,
        total_errors: 6,
        p50_ms: 82,
        p90_ms: 210,
        p95_ms: 260,
        p99_ms: 410,
        groups: {
          'Live Checkout': {
            name: 'Live Checkout',
            vusers: 42,
            transactions: 1200,
            errors: 6,
            tps: 75.4,
            avg_response_ms: 134,
            p50_ms: 82,
            p90_ms: 210,
            p99_ms: 410,
          },
        },
      },
    }
  }

  function commandGroup(name: string, targetVusers: number): CommandGroup {
    return {
      key: name.toLowerCase(),
      name,
      protocol: 'http',
      current: targetVusers,
      target: targetVusers,
      targetVusers,
      targetMode: 'vusers',
      tps: 0,
      rate: 0,
      art: 0,
      errorPct: 0,
      p99: 0,
      attempts: 0,
      errors: 0,
      color: 'var(--chart-1)',
    }
  }

  function archiveTransaction(timestamp: string, group: string, durationMs: number, success: boolean): TransactionEvent {
    return {
      timestamp,
      test_id: 'completed-run',
      test_name: 'Completed Run',
      group,
      action_name: 'GET /',
      duration_ms: durationMs,
      success,
    }
  }

  it('integrates the tabbed right rail across OPS View and Graph Wall, empty group scopes, and collapse restore', async () => {
    const liveTest = buildLiveVuserTest()
    vi.spyOn(window, 'fetch').mockImplementation((input) => {
      const url = requestUrl(input)
      if (url.includes('/metrics')) {
        return Promise.resolve(jsonResponse({
          metrics: [
            {
              timestamp: '2026-06-08T13:09:50Z',
              active_vusers: 38,
              tps: 70,
              avg_response_ms: 120,
              error_pct: 0.4,
              p50_ms: 75,
              p90_ms: 190,
              p95_ms: 240,
              p99_ms: 380,
            },
            {
              timestamp: '2026-06-08T13:10:00Z',
              active_vusers: 42,
              tps: 75.4,
              avg_response_ms: 134,
              error_pct: 0.5,
              p50_ms: 82,
              p90_ms: 210,
              p95_ms: 260,
              p99_ms: 410,
            },
          ],
        }))
      }
      return Promise.resolve(jsonResponse({}))
    })

    await act(async () => {
      root.render(<CommandCenterPrototype testId={liveTest.id} initialTest={liveTest} history={[]} />)
    })
    await flush()

    // OPS View defaults to Details tab and offers Details + Help.
    const opsRail = container.querySelector('[data-testid="command-center-right-rail"]')!
    expect(opsRail).not.toBeNull()
    expect(Array.from(opsRail.querySelectorAll('[role="tab"]')).map(el => el.textContent?.trim())).toEqual(['Details', 'Help'])
    expect(opsRail.querySelector('[aria-label="Error drill-down"]')).not.toBeNull()
    expect(opsRail.querySelector('[aria-label="Capacity snapshot"]')).not.toBeNull()

    // Switch to Graph Wall while on default Details tab: all four tabs appear and Details is active.
    await click(buttonNamed('Graph Wall'))
    await flush()

    const graphRail = container.querySelector('[data-testid="command-center-right-rail"]')!
    const graphTabs = Array.from(graphRail.querySelectorAll('[role="tab"]')).map(el => el.textContent?.trim())
    expect(graphTabs[0]).toBe('Details')
    expect(graphTabs[1]).toContain('Groups')
    expect(graphTabs[2]).toBe('Options')
    expect(graphTabs[3]).toBe('Help')

    // Details displays Graph cursor details and suppresses floating chart tooltip overlays.
    expect(graphRail.querySelector('[aria-label="Graph cursor details"]')).not.toBeNull()
    expect(graphRail.textContent).toContain('Live latest')
    expect(container.textContent).toContain('Shown on graphs when Details is not open.')
    expect(container.querySelectorAll('.bounded-chart-tooltip')).toHaveLength(0)

    // Unchecking the sole group leaves Options, Details empty message, and graph tabs accessible.
    await click(buttonWithin(graphRail, 'Groups'))
    await click(buttonByAriaLabel('Live Checkout graph visibility'))
    expect(graphRail.textContent).toContain('0/1')
    expect(container.querySelector('[role="tablist"][aria-label="Graph groups"]')).not.toBeNull()
    await click(buttonWithin(graphRail, 'Options'))
    expect(graphRail.textContent).toContain('Display Window')
    await click(buttonWithin(graphRail, 'Details'))
    expect(graphRail.textContent).toContain('Awaiting metrics for the selected groups or time window.')
    await click(buttonWithin(graphRail, 'Groups'))
    await click(buttonByAriaLabel('Live Checkout graph visibility'))
    await click(buttonWithin(graphRail, 'Details'))

    // Switching to Help unmounts the cursor details readout and shows contextual Help.
    await click(buttonWithin(graphRail, 'Help'))
    expect(graphRail.querySelector('[aria-label="Graph cursor details"]')).toBeNull()
    const graphHelpPanel = graphRail.querySelector('[data-testid="command-center-panel-help"]')
    expect(graphHelpPanel).not.toBeNull()
    expect(graphHelpPanel?.textContent?.length).toBeGreaterThan(20)

    // Back to Details, then collapse the rail -> collapsed view bar surfaces OPS View / Graph Wall toggle.
    await click(buttonWithin(graphRail, 'Details'))
    expect(graphRail.querySelector('[aria-label="Graph cursor details"]')).not.toBeNull()
    const collapseBtn = container.querySelector<HTMLButtonElement>('[aria-label="Collapse live run sidebar"]')!
    expect(collapseBtn).not.toBeNull()
    await click(collapseBtn)

    expect(container.querySelector('[data-testid="command-center-right-rail"]')).toBeNull()
    expect(container.querySelector('[aria-label="Graph cursor details"]')).toBeNull()
    const collapsedBar = container.querySelector('.command-collapsed-view-bar')
    expect(collapsedBar).not.toBeNull()
    await click(buttonWithin(collapsedBar!, 'OPS View'))
    expect(container.querySelector('.command-runtime-graphs')).toBeNull()

    // Expand rail again and verify OPS View Help tab also renders contextual content.
    const expandBtn = container.querySelector<HTMLButtonElement>('[aria-label="Expand live run sidebar"]')!
    expect(expandBtn).not.toBeNull()
    await click(expandBtn)
    const reopenedOpsRail = container.querySelector('[data-testid="command-center-right-rail"]')!
    expect(reopenedOpsRail).not.toBeNull()
    await click(buttonWithin(reopenedOpsRail, 'Help'))
    const opsHelpPanel = reopenedOpsRail.querySelector('[data-testid="command-center-panel-help"]')
    expect(opsHelpPanel).not.toBeNull()
    expect(opsHelpPanel?.textContent?.length).toBeGreaterThan(20)
  })

  it('handles start capacity shortfall, shakeout review gates, infra network units, script/scenario links, and sort announcements', async () => {
    const startFetchCalls: Array<{ body?: string }> = []
    const queuedTest = {
      ...buildLiveVuserTest(),
      id: 'queued-conflict-run',
      status: 'QUEUED' as const,
      scenario_id: 'scen-99',
      project_id: 'proj-99',
      live_metrics: {
        ...buildLiveVuserTest().live_metrics!,
        generator_resources: {
          'gen-1': {
            timestamp: '2026-06-08T13:10:00Z',
            generator_id: 'gen-1',
            target: 'http://target',
            region: 'eastus',
            active_vusers: 25,
            tps: 10,
            error_pct: 0,
            p95_ms: 40,
            p99_ms: 80,
            saturation_state: 'clear',
            resources: { cpu_process_pct: 22, cpu_free_pct: 78, mem_process_mb: 512, mem_free_mb: 1024, disk_read_kbps: 1, disk_write_kbps: 1, tcp_retransmits_per_sec: 1.5, disk_io_time_pct: 5, gc_pause_ms: 4 } as NonNullable<NonNullable<TestSummary['live_metrics']>['resources']>,
          },
          'gen-2': {
            timestamp: '2026-06-08T13:10:00Z',
            generator_id: 'gen-2',
            target: 'http://target',
            region: 'westus',
            active_vusers: 25,
            tps: 10,
            error_pct: 0,
            p95_ms: 42,
            p99_ms: 82,
            saturation_state: 'clear',
            resources: { cpu_process_pct: 30, cpu_free_pct: 70, mem_process_mb: 512, mem_free_mb: 1024, container_cpu_usage_pct: 30, container_memory_usage_pct: 55, net_sent_kbps: 100, net_recv_kbps: 50, disk_read_kbps: 1, disk_write_kbps: 1, disk_io_time_pct: 6, gc_pause_ms: 5 },
          },
        },
        latency: {
          targets: [{ timestamp: '2026-06-08T13:10:00Z', name: 'api', endpoint: 'http://target', ip: '10.0.0.1', latency_ms: 12, jitter_ms: 2, probe_total_ms: 18, last_success: true, dns_ms: 1, connect_ms: 4, ttfb_ms: 10 }],
        },
      },
    }
    let attempt = 0
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = new URL(requestUrl(input), 'http://localhost')
      if (url.pathname === `/api/v1/tests/${queuedTest.id}/start`) {
        startFetchCalls.push({ body: typeof init?.body === 'string' ? init.body : undefined })
        attempt += 1
        if (attempt === 1) {
          return new Response(JSON.stringify({ code: 'capacity_shortfall', error: 'Short on workers', capacity_advisory: { total_vusers: 200 } }), { status: 409, headers: { 'Content-Type': 'application/json' } })
        }
        if (attempt === 2) {
          return new Response(JSON.stringify({ code: 'script_shakeout_failed', error: 'Shakeout returned 503', script_shakeout: { summary: 'Shakeout returned 503' } }), { status: 409, headers: { 'Content-Type': 'application/json' } })
        }
        if (attempt === 3) {
          return new Response(JSON.stringify({ code: 'capacity_shortfall', error: 'Capacity dropped after shakeout', capacity_advisory: { total_vusers: 200 } }), { status: 409, headers: { 'Content-Type': 'application/json' } })
        }
        return jsonResponse({ test: { ...queuedTest, status: 'INITIALIZING' } })
      }
      return jsonResponse({})
    })

    const onEditScript = vi.fn()
    const onOpenScenario = vi.fn()
    await act(async () => {
      root.render(
        <CommandCenterPrototype
          testId={queuedTest.id}
          initialTest={queuedTest}
          onEditScript={onEditScript}
          onOpenScenario={onOpenScenario}
        />,
      )
    })

    await click(buttonNamed('Scenario'))
    expect(onOpenScenario).toHaveBeenCalledWith('scen-99', 'proj-99')

    await click(buttonNamed('Start run'))
    await click(buttonWithin(container.querySelector('[role="dialog"]')!, 'Start run'))
    await flush()
    expect(container.textContent).toContain('Projected capacity shortfall')
    expect(container.textContent).toContain('200 projected VUsers')
    await click(buttonNamed('Start anyway'))
    await flush()
    expect(JSON.parse(startFetchCalls[1].body || '{}')).toEqual({ override_capacity_shortfall: true })
    expect(container.textContent).toContain('Shakeout review required')
    await click(buttonNamed('Dismiss'))
    expect(container.textContent).not.toContain('Shakeout review required')
    await click(buttonNamed('Continue full load'))
    await flush()
    expect(JSON.parse(startFetchCalls[2].body || '{}')).toEqual({ override_script_shakeout_failure: true })
    expect(container.textContent).toContain('Projected capacity shortfall')
    await click(buttonNamed('Start anyway'))
    await flush()
    expect(JSON.parse(startFetchCalls[3].body || '{}')).toEqual({
      override_capacity_shortfall: true,
      override_script_shakeout_failure: true,
    })

    // Verify Group Load ART · P95 header & Open script menuitem + Infrastructure units
    const runningCopy = { ...queuedTest, status: 'RUNNING' as const }
    await act(async () => {
      root.render(
        <CommandCenterPrototype
          testId={runningCopy.id}
          initialTest={runningCopy}
          onEditScript={onEditScript}
          onOpenScenario={onOpenScenario}
        />,
      )
    })
    await click(container.querySelector<HTMLButtonElement>('button[aria-label="Live Checkout group actions"]')!)
    await click(buttonWithin(document.body, 'Open script'))
    expect(onEditScript).toHaveBeenCalledWith(runningCopy.groups[0].script_id, 'proj-99')

    await click(tabNamed('Infrastructure'))
    const infraPanel = container.querySelector('[role="tabpanel"][aria-label="Infrastructure details"]')!
    expect(container.querySelector('.command-table-surface [role="status"]')).toBeTruthy()
    expect(infraPanel.textContent).toContain('1.5 retrans/s')
    expect(infraPanel.textContent).toContain('150.0 kbps')
    expect(infraPanel.textContent).toContain('12.0 ms')
    const routeRow = Array.from(infraPanel.querySelectorAll('tbody tr')).find(row => row.textContent?.includes('Route'))!
    expect(routeRow.querySelectorAll('td')[4].textContent).toBe('—')
    expect(routeRow.querySelectorAll('td')[7].textContent).toBe('—')
    expect(routeRow.querySelectorAll('td')[8].textContent).toBe('—')

    // Sorting announces human-readable label in a pre-mounted status live region
    const generatorHeaderBtn = Array.from(infraPanel.querySelectorAll<HTMLButtonElement>('thead th button')).find(btn => btn.textContent?.includes('Generator'))!
    await click(generatorHeaderBtn)
    expect(container.querySelector('.command-table-surface [role="status"]')?.textContent).toContain('Sorted infrastructure by Generator, ascending.')
  })

  it('scopes Graph Wall SLA policies, fleet counts, and SLA rows when hiding groups', async () => {
    const slaData: MetricsHistoryPoint[] = [
      {
        time: '10:00:00',
        timestampMs: 1_000,
        vusers: 10,
        tps: 8,
        avgMs: 90,
        p50: 80,
        p90: 110,
        p99: 150,
        errorPct: 0,
        slaEligible: 10,
        slaMissed: 2,
        slaMissPct: 20,
        Checkout_vusers: 5,
        Checkout_tps: 4,
        Checkout_avgMs: 80,
        Checkout_transactions: 5,
        Checkout_errors: 0,
        [transactionChartSeriesKey('Buy', 'tps')]: 4,
        [transactionChartSeriesKey('Buy', 'slaEligible')]: 5,
        [transactionChartSeriesKey('Buy', 'slaMissed')]: 1,
        [transactionChartSeriesKey('Buy', 'slaMissPct')]: 20,
      },
    ]

    const [scopedPoint] = selectedGroupLoadImpactData(slaData, [
      {
        key: '0:NoSlaGroup',
        name: 'NoSlaGroup',
        protocol: 'http',
        role: 'load',
        current: 5,
        target: 5,
        targetVusers: 5,
        targetMode: 'vusers',
        tps: 4,
        rate: 4,
        art: 80,
        p95: 80,
        errorPct: 0,
        p99: 90,
        attempts: 5,
        errors: 0,
        color: '#888888',
      },
    ])
    expect(scopedPoint.slaEligible).toBeUndefined()
    expect(scopedPoint.slaMissed).toBeUndefined()
    expect(scopedPoint.slaMissPct).toBeUndefined()
    expect((scopedPoint as Record<string, unknown>)[transactionChartSeriesKey('Buy', 'slaMissPct')]).toBeUndefined()

    const scopedTest: TestSummary = {
      id: 'cc-sla-group-scope',
      name: 'CC SLA Group Scope',
      status: 'RUNNING',
      duration: '5m',
      total_vusers: 10,
      groups: [
        {
          name: 'SlaGroup',
          protocol: 'http',
          script_id: 's1',
          script_name: 'S1',
          vusers: 5,
          resolved_transaction_sla: {
            default_required_met_pct: 95,
            transactions: { Buy: { name: 'Buy', threshold_ms: 100, required_met_pct: 95, threshold_source: 'script' } },
          },
        },
        {
          name: 'PlainGroup',
          protocol: 'http',
          script_id: 's2',
          script_name: 'S2',
          vusers: 5,
          resolved_transaction_sla: null,
        },
      ],
      live_metrics: {
        timestamp: '2026-06-08T13:10:00Z',
        active_vusers: 10,
        tps: 8,
        avg_response_ms: 90,
        error_pct: 0,
        total_transactions: 10,
        total_errors: 0,
        p50_ms: 80,
        p90_ms: 110,
        p95_ms: 120,
        p99_ms: 150,
        sla_eligible: 10,
        sla_missed: 2,
        transaction_response_time_sla: [
          {
            group: 'SlaGroup',
            transaction: 'Buy',
            threshold_ms: 100,
            threshold_source: 'script',
            total_count: 10,
            eligible_success_count: 10,
            excluded_error_count: 0,
            missed_count: 2,
            missed_pct: 20,
            met_pct: 80,
            required_met_pct: 95,
            status: 'fail',
          },
        ],
        groups: {
          SlaGroup: { name: 'SlaGroup', vusers: 5, tps: 4, transactions: 5, errors: 0, avg_response_ms: 90, p50_ms: 80, p90_ms: 110, p95_ms: 120, p99_ms: 150 },
          PlainGroup: { name: 'PlainGroup', vusers: 5, tps: 4, transactions: 5, errors: 0, avg_response_ms: 40, p50_ms: 35, p90_ms: 45, p95_ms: 50, p99_ms: 60 },
        },
        transactions: {
          Buy: { name: 'Buy', count: 5, errors: 0, avg_ms: 90, p50_ms: 80, p90_ms: 110, p99_ms: 150, tps: 4, sla_eligible: 5, sla_missed: 1 },
        },
      },
      created_at: '2026-06-08T13:09:00Z',
    }
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({}), { status: 200 }))

    await act(async () => {
      root.render(
        <CommandCenterPrototype
          testId={scopedTest.id}
          initialTest={scopedTest}
        />,
      )
    })
    await act(async () => {})

    const clickEl = async (el: Element) => {
      await act(async () => {
        el.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
    }
    const wallBtn = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === 'Graph Wall')!
    await clickEl(wallBtn)
    const optionsTab = Array.from(container.querySelectorAll('[role="tab"]')).find(tab => tab.textContent?.includes('Options'))!
    await clickEl(optionsTab)
    const threeByThree = Array.from(container.querySelectorAll('button')).find(btn => btn.textContent?.trim() === '3x3')!
    await clickEl(threeByThree)
    expect(container.querySelector('[data-chart-id="sla_misses"]')).not.toBeNull()

    const groupsTab = Array.from(container.querySelectorAll('[role="tab"]')).find(tab => tab.textContent?.startsWith('Groups'))!
    await clickEl(groupsTab)

    // Hide SlaGroup so only PlainGroup remains -> sla_misses chart must disappear.
    const hideSlaGroup = container.querySelector<HTMLButtonElement>('button[aria-label="SlaGroup graph visibility"]')!
    await clickEl(hideSlaGroup)
    expect(container.querySelector('[data-chart-id="sla_misses"]')).toBeNull()

    // Also hide PlainGroup -> zero visible groups must still hide sla_misses (not fall back to all groups).
    const hidePlainGroup = container.querySelector<HTMLButtonElement>('button[aria-label="PlainGroup graph visibility"]')!
    await clickEl(hidePlainGroup)
    expect(container.querySelector('[data-chart-id="sla_misses"]')).toBeNull()
  })

  it('mounts relocated live diagnostics inside Command Center Diagnostics tab and respects ?tab=diagnostics', async () => {
    const diagTest: TestSummary = {
      id: 'cc-diag-run',
      name: 'Command Center Diagnostics Test',
      status: 'RUNNING',
      duration: '5m',
      total_vusers: 4,
      groups: [{ name: 'api', script_id: 's-1', script_name: 'API', protocol: 'http', vusers: 4 }],
      live_metrics: {
        timestamp: '2026-06-08T13:10:00Z',
        active_vusers: 4,
        tps: 8,
        total_transactions: 12,
        total_errors: 0,
        error_pct: 0,
        avg_response_ms: 42,
        p50_ms: 40,
        p90_ms: 60,
        p95_ms: 75,
        p99_ms: 90,
        groups: {
          api: { name: 'api', vusers: 4, tps: 8, transactions: 12, errors: 0, avg_response_ms: 42, p50_ms: 40, p90_ms: 60, p95_ms: 75, p99_ms: 90 },
        },
        transactions: {
          Ping: {
            name: 'Ping',
            count: 12,
            errors: 0,
            avg_ms: 42,
            p50_ms: 40,
            p90_ms: 60,
            p99_ms: 90,
            tps: 8,
            dependency_type: 'grpc',
            server_telemetry: {
              samples: 1,
              grpc: {
                samples: 1,
                call_ms: { count: 1, sum: 10, min: 10, max: 10, buckets: [] },
                encode_ms: { count: 1, sum: 2, min: 2, max: 2, buckets: [] },
                decode_ms: { count: 1, sum: 2, min: 2, max: 2, buckets: [] },
                first_message_ms: { count: 1, sum: 5, min: 5, max: 5, buckets: [] },
                deadline_budget_ms: { count: 0, sum: 0, min: 0, max: 0, buckets: [] },
                status_counts: [1],
                unavailable_status: 0,
                receive_limit_reached: 0,
                messages_sent: 1,
                messages_received: 1,
                request_bytes: 16,
                response_bytes: 32,
              },
            },
          },
        },
      },
      created_at: '2026-06-08T13:09:00Z',
    }
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({}), { status: 200 }))
    const onRouteTabChange = vi.fn()

    await act(async () => {
      root.render(
        <CommandCenterPrototype
          testId={diagTest.id}
          initialTest={diagTest}
          routeTab="diagnostics"
          onRouteTabChange={onRouteTabChange}
        />,
      )
    })
    await act(async () => { await vi.dynamicImportSettled() })

    const diagTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(tab => tab.textContent?.trim() === 'Diagnostics')
    expect(diagTab?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('[aria-label="gRPC diagnostics"]')).not.toBeNull()

    const groupsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(tab => tab.textContent?.trim() === 'Groups')!
    await act(async () => {
      groupsTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onRouteTabChange).toHaveBeenCalledWith(undefined)
  })

  it('closes Adjust run when runStatus leaves RUNNING so it does not reopen on resume', async () => {
    const liveTest: TestSummary = {
      id: 'live-adjust-status',
      name: 'Adjust status run',
      status: 'RUNNING',
      duration: '5m',
      total_vusers: 10,
      groups: [{ name: 'Buyers', protocol: 'http', script_id: 's1', script_name: 'Buyers', vusers: 10 }],
      created_at: '2026-06-08T13:09:00Z',
    }
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({}), { status: 200 }))

    await act(async () => {
      root.render(<CommandCenterPrototype testId={liveTest.id} initialTest={liveTest} history={[]} />)
    })
    const adjustBtn = container.querySelector<HTMLButtonElement>('[data-command-action="change-duration"]')
    expect(adjustBtn).not.toBeNull()
    await act(async () => { adjustBtn!.click() })
    expect(document.querySelector('.runtime-adjustment-dialog')).not.toBeNull()

    await act(async () => {
      root.render(<CommandCenterPrototype testId={liveTest.id} initialTest={{ ...liveTest, status: 'PAUSED' }} statusOverride="PAUSED" history={[]} />)
    })
    expect(document.querySelector('.runtime-adjustment-dialog')).toBeNull()

    await act(async () => {
      root.render(<CommandCenterPrototype testId={liveTest.id} initialTest={liveTest} statusOverride="RUNNING" history={[]} />)
    })
    expect(document.querySelector('.runtime-adjustment-dialog')).toBeNull()
  })

  it('clears stale vuser_ramps after an immediate Adjust run and focuses the shelf alerts popover on open', async () => {
    const testWithRamp: TestSummary = {
      ...buildLiveVuserTest(),
      vuser_ramps: {
        'Live Checkout': {
          group: 'Live Checkout',
          start_vusers: 20,
          target_vusers: 50,
          started_at: '2026-06-08T13:05:00Z',
          ramp_duration: '2m',
          ramp_duration_seconds: 120,
        },
      },
    }
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestUrl(input)
      if (url.includes('/runtime-adjustments/preview')) {
        return jsonResponse({
          test_id: testWithRamp.id,
          decision: 'allowed',
          revision: 'rev-r1',
          groups: [{
            name: 'Live Checkout',
            current_duration: '10m',
            target_duration: '10m',
            current_vusers: 42,
            target_vusers: 60,
            runtime_state: 'running',
          }],
          impact: { scenario_duration: '10m', peak_vusers: 60, recommended_generators: 1 },
          conflicts: [],
        })
      }
      if (url.includes('/runtime-adjustments')) {
        return jsonResponse({
          test_id: testWithRamp.id,
          decision: 'allowed',
          revision: 'rev-r2',
          groups: [{
            name: 'Live Checkout',
            current_duration: '10m',
            target_duration: '10m',
            current_vusers: 42,
            target_vusers: 60,
            runtime_state: 'running',
          }],
          impact: { scenario_duration: '10m', peak_vusers: 60, recommended_generators: 1 },
          conflicts: [],
        })
      }
      return jsonResponse({})
    })

    await act(async () => {
      root.render(
        <CommandCenterPrototype
          testId={testWithRamp.id}
          initialTest={testWithRamp}
          thresholdAlerts={[{
            key: 'p99-spike',
            testId: testWithRamp.id,
            metric: 'p99_ms',
            value: 920,
            peakValue: 920,
            threshold: 500,
            acknowledged: false,
            active: true,
            occurrences: 1,
            firstSeenAt: '2026-06-08T13:09:10Z',
            lastSeenAt: '2026-06-08T13:09:20Z',
          }]}
          history={[]}
        />,
      )
    })

    // Shelf alerts popover receives focus (tabIndex={-1}) on open and closes on Escape.
    const alertsBtn = container.querySelector<HTMLButtonElement>('button.command-shelf-alerts-btn')!
    expect(alertsBtn).not.toBeNull()
    await act(async () => { alertsBtn.click() })
    const popover = document.querySelector<HTMLElement>('[role="dialog"][aria-label="Run alerts and events"]')!
    expect(popover).not.toBeNull()
    expect(popover.getAttribute('tabindex')).toBe('-1')
    expect(document.activeElement).toBe(popover)

    // Deactivating Command Center closes the portaled Alerts popover and releases global Escape.
    const escapeSpy = vi.fn()
    window.addEventListener('keydown', escapeSpy)
    await act(async () => {
      root.render(
        <CommandCenterPrototype
          active={false}
          testId={testWithRamp.id}
          initialTest={testWithRamp}
          history={[]}
        />,
      )
    })
    expect(document.querySelector('[role="dialog"][aria-label="Run alerts and events"]')).toBeNull()
    await act(async () => {
      const ev = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
      window.dispatchEvent(ev)
      expect(ev.defaultPrevented).toBe(false)
    })
    expect(escapeSpy).toHaveBeenCalledTimes(1)
    window.removeEventListener('keydown', escapeSpy)

    // Re-activate, open popover again, and close via Escape.
    await act(async () => {
      root.render(
        <CommandCenterPrototype
          active
          testId={testWithRamp.id}
          initialTest={testWithRamp}
          thresholdAlerts={[{
            key: 'p99-spike',
            testId: testWithRamp.id,
            metric: 'p99_ms',
            value: 920,
            peakValue: 920,
            threshold: 500,
            acknowledged: false,
            active: true,
            occurrences: 1,
            firstSeenAt: '2026-06-08T13:09:10Z',
            lastSeenAt: '2026-06-08T13:09:20Z',
          }]}
          history={[]}
        />,
      )
    })
    await act(async () => { container.querySelector<HTMLButtonElement>('button.command-shelf-alerts-btn')!.click() })
    expect(document.querySelector('[role="dialog"][aria-label="Run alerts and events"]')).not.toBeNull()
    await act(async () => {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(document.querySelector('[role="dialog"][aria-label="Run alerts and events"]')).toBeNull()

    // Immediate Adjust run clears vuser_ramps so reopening Adjust run shows no stale ramp badge.
    await click(buttonNamed('Adjust run'))
    let dialog = adjustRunDialog()
    expect(dialog.textContent).toContain('Ramp 50 VUsers')
    await click(buttonWithin(dialog, 'Immediate'))
    await changeNumberInput(inputWithin(dialog, 'Live Checkout target VUsers'), '60')
    await click(buttonWithin(dialog, 'Review changes'))
    await flush()
    await click(buttonWithin(dialog, 'Apply changes'))
    await flush()

    await click(buttonNamed('Adjust run'))
    dialog = adjustRunDialog()
    expect(dialog.textContent).not.toContain('Ramp 50 VUsers')

    // Deactivating CommandCenterPrototype hides portaled Adjust run modal rather than trapping #root inert.
    await act(async () => {
      root.render(<CommandCenterPrototype active={false} testId={testWithRamp.id} initialTest={testWithRamp} history={[]} />)
    })
    expect(document.querySelector('.runtime-adjustment-dialog')).toBeNull()

    // Switching test.id closes an open shelf Alerts popover even if both runs have active alerts.
    const secondRun: TestSummary = { ...buildLiveVuserTest(), id: 'live-vuser-2', ref_key: 'RUN-20260608-VUSER2' }
    await act(async () => {
      root.render(
        <CommandCenterPrototype
          active
          testId={testWithRamp.id}
          initialTest={testWithRamp}
          thresholdAlerts={[
            {
              key: 'p99-run1',
              testId: testWithRamp.id,
              metric: 'p99_ms',
              value: 920,
              peakValue: 920,
              threshold: 500,
              acknowledged: false,
              active: true,
              occurrences: 1,
              firstSeenAt: '2026-06-08T13:09:10Z',
              lastSeenAt: '2026-06-08T13:09:20Z',
            },
            {
              key: 'p99-run2',
              testId: secondRun.id,
              metric: 'p99_ms',
              value: 940,
              peakValue: 940,
              threshold: 500,
              acknowledged: false,
              active: true,
              occurrences: 1,
              firstSeenAt: '2026-06-08T13:10:10Z',
              lastSeenAt: '2026-06-08T13:10:20Z',
            },
          ]}
          history={[]}
        />,
      )
    })
    await act(async () => { container.querySelector<HTMLButtonElement>('button.command-shelf-alerts-btn')!.click() })
    expect(document.querySelector('[role="dialog"][aria-label="Run alerts and events"]')).not.toBeNull()
    await act(async () => {
      root.render(
        <CommandCenterPrototype
          active
          testId={secondRun.id}
          initialTest={secondRun}
          thresholdAlerts={[
            {
              key: 'p99-run2',
              testId: secondRun.id,
              metric: 'p99_ms',
              value: 940,
              peakValue: 940,
              threshold: 500,
              acknowledged: false,
              active: true,
              occurrences: 1,
              firstSeenAt: '2026-06-08T13:10:10Z',
              lastSeenAt: '2026-06-08T13:10:20Z',
            },
          ]}
          history={[]}
        />,
      )
    })
    expect(document.querySelector('[role="dialog"][aria-label="Run alerts and events"]')).toBeNull()

    // Shelf alerts popover Escape stops propagation so outer bubble listeners are not invoked, and GroupRunTable closes its menu when active becomes false.
    await act(async () => {
      root.render(
        <CommandCenterPrototype
          active
          testId={testWithRamp.id}
          initialTest={testWithRamp}
          thresholdAlerts={[{
            key: 'p99-stopprop',
            testId: testWithRamp.id,
            metric: 'p99_ms',
            value: 920,
            peakValue: 920,
            threshold: 500,
            acknowledged: false,
            active: true,
            occurrences: 1,
            firstSeenAt: '2026-06-08T13:09:10Z',
            lastSeenAt: '2026-06-08T13:09:20Z',
          }]}
          history={[]}
        />,
      )
    })
    await act(async () => { container.querySelector<HTMLButtonElement>('button.command-shelf-alerts-btn')!.click() })
    const outerBubble = vi.fn()
    window.addEventListener('keydown', outerBubble)
    try {
      await act(async () => {
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
      })
      expect(outerBubble).not.toHaveBeenCalled()
    } finally {
      window.removeEventListener('keydown', outerBubble)
    }

    const groupMenuBtn = container.querySelector<HTMLButtonElement>('button.command-group-name')
    if (groupMenuBtn) {
      await act(async () => { groupMenuBtn.click() })
      expect(document.querySelector('[role="menu"]')).not.toBeNull()
      await act(async () => {
        root.render(<CommandCenterPrototype active={false} testId={testWithRamp.id} initialTest={testWithRamp} history={[]} />)
      })
      expect(document.querySelector('[role="menu"]')).toBeNull()
    }

    // Shelf alerts popover Escape listener yields when an [aria-modal="true"] dialog (e.g. Adjust run) is open.
    await act(async () => {
      root.render(
        <CommandCenterPrototype
          active
          testId={testWithRamp.id}
          initialTest={testWithRamp}
          thresholdAlerts={[{
            key: 'p99-yield',
            testId: testWithRamp.id,
            metric: 'p99_ms',
            value: 920,
            peakValue: 920,
            threshold: 500,
            acknowledged: false,
            active: true,
            occurrences: 1,
            firstSeenAt: '2026-06-08T13:09:10Z',
            lastSeenAt: '2026-06-08T13:09:20Z',
          }]}
          history={[]}
        />,
      )
    })
    await act(async () => { container.querySelector<HTMLButtonElement>('button.command-shelf-alerts-btn')!.click() })
    await click(buttonNamed('Adjust run'))
    expect(document.querySelector('[aria-modal="true"]')).not.toBeNull()
    expect(document.querySelector('[role="dialog"][aria-label="Run alerts and events"]')).not.toBeNull()
    await act(async () => {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    })
    // Background popover did not intercept Escape ahead of the modal.
    expect(document.querySelector('[role="dialog"][aria-label="Run alerts and events"]')).not.toBeNull()
  })
})
