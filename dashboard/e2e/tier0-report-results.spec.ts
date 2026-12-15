import type { APIRequestContext } from '@playwright/test'
import { stat } from 'node:fs/promises'

import { expect, test } from './support/liveRun'

// Tier-0 journey steps S10 and S12 (docs/qa/E2E_SUITES.md): reading the
// report a finished run produced, and finding that run again afterwards.
//
// The report is the same run told three ways. The assertion that carries weight
// is that the three lenses AGREE: a run whose executive summary and engineer
// view disagree about how many transactions it ran is worse than one that fails
// to render, because it is wrong while looking authoritative.

const READY_TIMEOUT_MS = 90_000
const TERMINAL_TIMEOUT_MS = 120_000
const TEST_TIMEOUT_MS = READY_TIMEOUT_MS + TERMINAL_TIMEOUT_MS + 120_000

const TERMINAL = new Set(['COMPLETE', 'FAILED', 'ABORTED'])

async function enableRunReport(page: import('@playwright/test').Page): Promise<void> {
  await page.addInitScript(() => window.localStorage.setItem('apexload.featureFlags.runReport', 'true'))
}

async function status(request: APIRequestContext, testId: string): Promise<string> {
  const response = await request.get(`/api/v1/tests/${testId}`)
  if (!response.ok()) return ''
  const body = (await response.json()) as Record<string, unknown>
  const record = (body.test ?? body) as Record<string, unknown>
  return String(record.status ?? '')
}

async function waitForTerminal(request: APIRequestContext, testId: string): Promise<string> {
  const deadline = Date.now() + TERMINAL_TIMEOUT_MS
  let last = ''
  while (Date.now() < deadline) {
    last = await status(request, testId)
    if (TERMINAL.has(last)) return last
    await new Promise(resolve => setTimeout(resolve, 500))
  }
  throw new Error(`run did not terminalize; last status ${last || '(none)'}`)
}

/**
 * Waits for the asynchronous archive finalization the report reads, and returns
 * the report body as TEXT.
 *
 * GET /api/v1/tests/{id}/report serves a rendered HTML document, not JSON —
 * parsing it as JSON fails with `Unexpected token '<'`, which reads like a
 * server error rather than a wrong content type. Recorded in
 * docs/qa/E2E_SUITES.md so the next caller does not repeat it.
 */
async function waitForReport(request: APIRequestContext, testId: string): Promise<string> {
  const deadline = Date.now() + 90_000
  let lastStatus = 0
  while (Date.now() < deadline) {
    const response = await request.get(`/api/v1/tests/${testId}/report`)
    lastStatus = response.status()
    if (response.ok()) return await response.text()
    await new Promise(resolve => setTimeout(resolve, 1_000))
  }
  throw new Error(`report never became available; last status ${lastStatus}`)
}

// ---------------------------------------------------------------------------
// Metric SLAs (route latency and monitored metrics, judged when a run ends).
//
// A system default applies to every run on the controller, so the two below are
// installed for one test only and the previous list is put back in afterEach,
// which (unlike a `finally` in the test body) still runs after a timeout.
// ---------------------------------------------------------------------------

interface MetricSlaDefault {
  id: string
  family: string
  metric: string
  unit: string
  statistic: string
  comparator: string
  threshold: number
  severity: string
  min_coverage_pct?: number
  enabled: boolean
}

// One default every reachable target meets and one no target can meet. The
// second is warning-severity so the run still ends without an SLA breach.
// Coverage is not what this spec tests: a 1% minimum keeps a slow runner (a
// late first probe in a long window) from turning both results into
// "not evaluated".
const ROUTE_LATENCY_PASS: MetricSlaDefault = { id: 'e2e-route-latency-avg', family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 5000, severity: 'fail', min_coverage_pct: 1, enabled: true }
const ROUTE_LATENCY_WARN: MetricSlaDefault = { id: 'e2e-route-latency-max', family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'max', comparator: 'lt', threshold: 0.001, severity: 'warning', min_coverage_pct: 1, enabled: true }
const PASS_SENTENCE = 'Average route latency at most 5000 ms'
const WARN_SENTENCE = 'Maximum route latency less than 0.001 ms'
const STATUS_LABEL: Record<string, string> = { pass: 'Pass', fail: 'Fail', warning: 'Warn', not_evaluated: 'Not evaluated', not_applicable: 'Not applicable' }
// The Run Results page reads every SLA status in one vocabulary (metricVocabulary slaStatusLabel).
const PAGE_STATUS_LABEL: Record<string, string> = { pass: 'Pass', fail: 'Fail', warning: 'Missed — warning only', not_evaluated: 'Not observed', not_applicable: 'No SLA' }

type StoredDefault = { id?: string }
let metricSlaDefaultsToRestore: StoredDefault[] | null = null

/** The stored defaults without this spec's own: a list left behind by an interrupted run is never "the previous list". */
async function readMetricSlaDefaults(request: APIRequestContext): Promise<{ all: StoredDefault[]; foreign: StoredDefault[] }> {
  const current = await request.get('/api/v1/system/settings')
  if (!current.ok()) throw new Error(`system settings could not be read: HTTP ${current.status()}`)
  const settings = (await current.json()) as { metric_slas?: { defaults?: StoredDefault[] } }
  const all = settings.metric_slas?.defaults ?? []
  const own = new Set([ROUTE_LATENCY_PASS.id, ROUTE_LATENCY_WARN.id])
  return { all, foreign: all.filter(entry => !own.has(String(entry.id ?? ''))) }
}

/** Replaces the defaults list; a revision conflict (another settings write in between) is retried once. */
async function putMetricSlaDefaults(request: APIRequestContext, defaults: unknown[]): Promise<void> {
  let failure = ''
  for (let attempt = 0; attempt < 2; attempt++) {
    const current = await request.get('/api/v1/system/settings')
    if (!current.ok()) throw new Error(`system settings could not be read: HTTP ${current.status()}`)
    const etag = current.headers()['etag']
    // Only this section: the server keeps every section a PUT omits, so nothing else
    // (redacted URLs, write-only secrets) is echoed back.
    const saved = await request.put('/api/v1/system/settings', {
      headers: etag ? { 'If-Match': etag } : undefined,
      data: { metric_slas: { defaults } },
    })
    if (saved.ok()) return
    failure = `HTTP ${saved.status()} ${(await saved.text()).slice(0, 500)}`
    if (saved.status() !== 409 && saved.status() !== 412) break
  }
  throw new Error(`metric SLA defaults could not be saved: ${failure}`)
}

// A default left behind by an interrupted run of this spec would be frozen by
// every later run on the controller; remove it before each test here.
test.beforeEach(async ({ request }) => {
  try {
    const { all, foreign } = await readMetricSlaDefaults(request)
    if (foreign.length !== all.length) await putMetricSlaDefaults(request, foreign)
  } catch (error) {
    // Cleanup of a previous run's leftovers must not fail tests that have nothing to do with metric SLAs.
    console.warn(`[metric SLAs] removing leftover e2e defaults failed: ${String(error)}`)
  }
})

test.afterEach(async ({ playwright, baseURL }) => {
  if (metricSlaDefaultsToRestore === null) return
  const previous = metricSlaDefaultsToRestore
  metricSlaDefaultsToRestore = null
  // Its own request context: the built-in one may already be disposed after a timeout.
  const context = await playwright.request.newContext({ baseURL })
  try {
    await putMetricSlaDefaults(context, previous)
  } catch (error) {
    // Never fail a spec from cleanup, but never leak a deployment-wide default silently either
    // (the beforeEach above removes a leaked one on the next run of this spec).
    console.warn(`[metric SLAs] restoring the previous defaults failed: ${String(error)}`)
  } finally {
    await context.dispose()
  }
})

/** Waits until the run has recorded a successful route latency probe, so a latency SLA has evidence to judge. */
async function waitForRouteLatencyProbe(request: APIRequestContext, testId: string): Promise<void> {
  const deadline = Date.now() + 45_000
  while (Date.now() < deadline) {
    const response = await request.get(`/api/v1/tests/${testId}`)
    if (response.ok()) {
      const body = (await response.json()) as Record<string, unknown>
      const record = (body.test ?? body) as { live_metrics?: { latency?: { targets?: Array<{ last_success?: boolean }> } } }
      if (record.live_metrics?.latency?.targets?.some(target => target.last_success)) return
    }
    await new Promise(resolve => setTimeout(resolve, 500))
  }
  throw new Error('the run recorded no successful route latency probe')
}

interface SlaStatusMetricResult { sla: { id: string }; status: string; series?: unknown[] }

async function metricSlaResults(request: APIRequestContext, testId: string): Promise<SlaStatusMetricResult[]> {
  const response = await request.get(`/api/v1/tests/${testId}/sla-status`)
  expect(response.ok(), 'the finished run must report its SLA status').toBeTruthy()
  return ((await response.json()) as { metric_sla_results?: SlaStatusMetricResult[] }).metric_sla_results ?? []
}

test('metric SLAs are judged when a run ends and shown in the scoreboard, the right rail and the composed report', async ({ request, page, seedLiveRun }) => {
  test.setTimeout(TEST_TIMEOUT_MS + 60_000)
  await enableRunReport(page)

  // Arm the restore before installing: a PUT that lands but whose response is lost must still be undone.
  const { foreign } = await readMetricSlaDefaults(request)
  metricSlaDefaultsToRestore = foreign
  await putMetricSlaDefaults(request, [...foreign, ROUTE_LATENCY_PASS, ROUTE_LATENCY_WARN])
  // A transaction SLA too, so the metric scoreboard has the transaction one to sit beside.
  const run = await seedLiveRun({
    label: 'tier0-metric-sla',
    transactionSla: { default_threshold_ms: 500, default_required_met_pct: 95, transactions: { Health: { threshold_ms: 500, required_met_pct: 95 } } },
    readyTimeoutMs: READY_TIMEOUT_MS,
  })
  await waitForRouteLatencyProbe(request, run.testId)
  expect((await request.post(`/api/v1/tests/${run.testId}/stop`)).ok(), 'stop must be accepted').toBeTruthy()
  await waitForTerminal(request, run.testId)
  await waitForReport(request, run.testId)

  // The API's verdict is the reference: the run froze both defaults and judged them.
  const judged = await metricSlaResults(request, run.testId)
  const statusOf = (id: string) => judged.find(result => result.sla.id === id)?.status
  expect(statusOf(ROUTE_LATENCY_PASS.id), 'a generous route latency limit must pass').toBe('pass')
  expect(statusOf(ROUTE_LATENCY_WARN.id), 'an impossible warning-severity limit must warn, not fail').toBe('warning')

  await test.step('scoreboard beside the transaction one, with per-series expansion', async () => {
    await page.goto(`/#/report/${run.testId}?section=performance`)
    await expect(page.getByRole('tab', { name: 'Performance', exact: true })).toHaveAttribute('aria-selected', 'true', { timeout: 30_000 })
    const transactionScoreboard = page.getByRole('region', { name: 'SLA scoreboard', exact: true })
    const scoreboard = page.getByRole('region', { name: 'Metric SLAs', exact: true })
    await expect(transactionScoreboard).toBeVisible({ timeout: 30_000 })
    await expect(scoreboard).toBeVisible()
    // "Beside": the metric scoreboard directly follows the transaction one in the same area.
    const follows = await scoreboard.evaluate((node, other) => Boolean(other && (other.compareDocumentPosition(node) & Node.DOCUMENT_POSITION_FOLLOWING)), await transactionScoreboard.elementHandle())
    expect(follows, 'the metric SLA scoreboard must come after the transaction SLA scoreboard').toBeTruthy()

    const results = scoreboard.getByRole('table', { name: 'Metric SLA results', exact: true })
    await expect(results.getByRole('columnheader')).toHaveText([/^Result/, /^Metric SLA/, 'Observed', 'Limit', 'Series', 'Severity', 'Origin'])
    // Worst first: the warning row leads, and each row shows what the API reported.
    const rows = results.locator(':scope > tbody > tr:not([hidden])')
    await expect(rows).toHaveCount(2)
    await expect(rows.nth(0)).toContainText(WARN_SENTENCE)
    await expect(rows.nth(0).locator('td').first()).toHaveText(`SLA status: ${PAGE_STATUS_LABEL.warning}`)
    await expect(rows.nth(0)).toContainText('Warning only')
    await expect(rows.nth(0)).toContainText('System default')
    await expect(rows.nth(1)).toContainText(PASS_SENTENCE)
    await expect(rows.nth(1).locator('td').first()).toHaveText(`SLA status: ${STATUS_LABEL.pass}`)
    await expect(rows.nth(1).locator('td').nth(3)).toHaveText('5000 ms')

    // Per-series expansion: one series per probed target.
    const toggle = scoreboard.getByRole('button', { name: new RegExp(`Show series for ${WARN_SENTENCE.replace(/[.]/g, '\\.')}$`) })
    await expect(toggle).toHaveAttribute('aria-expanded', 'false')
    await toggle.click()
    await expect(scoreboard.getByRole('button', { name: new RegExp(`Hide series for ${WARN_SENTENCE.replace(/[.]/g, '\\.')}$`) })).toHaveAttribute('aria-expanded', 'true')
    const series = scoreboard.getByRole('table', { name: `Series judged for ${WARN_SENTENCE}`, exact: true })
    await expect(series).toBeVisible()
    await expect(series.getByRole('columnheader')).toHaveText(['Series', 'Observed', 'Coverage', 'Samples', 'Result'])
    const expectedSeries = judged.find(result => result.sla.id === ROUTE_LATENCY_WARN.id)?.series?.length ?? 0
    expect(expectedSeries, 'the breached SLA must report the series it judged').toBeGreaterThan(0)
    await expect(series.locator('tbody tr')).toHaveCount(expectedSeries)
    await expect(series.locator('tbody tr').first().locator('td').last()).toHaveText(`SLA status: ${PAGE_STATUS_LABEL.warning}`)
  })

  await test.step('Verdict finding and right rail details', async () => {
    // The Verdict's one Findings list carries the metric SLA outcome; the slim rail does not repeat it.
    await page.getByRole('tab', { name: 'Verdict', exact: true }).click()
    const finding = page.getByRole('region', { name: 'Findings', exact: true }).locator('[data-finding-id="metric-slas"]')
    await expect(finding, 'Verdict must surface the breached metric SLA').toContainText('Metric SLAs: 1 breached a warning limit.')
    await finding.getByRole('button', { name: 'Review metric SLAs', exact: true }).click()
    const scoreboard = page.getByRole('region', { name: 'Metric SLAs', exact: true })
    await expect(scoreboard).toBeInViewport()
    // Selecting a metric SLA opens the collapsed rail on its details card.
    await scoreboard.getByRole('button', { name: WARN_SENTENCE, exact: true }).click()
    const details = page.getByTestId('run-report-rail-metric-sla')
    await expect(details).toBeVisible()
    await expect(details).toContainText(WARN_SENTENCE)
    await expect(details).toContainText(`SLA status: ${PAGE_STATUS_LABEL.warning}`)
    await expect(details).toContainText('System default')
  })

  await test.step('report builder preview', async () => {
    // EX6.2 retired the composer's own layout: the builder's preview is the
    // composed export, from the built-in Engineer report.
    await page.getByRole('button', { name: 'Export report', exact: true }).click()
    await page.getByRole('button', { name: 'Build a report', exact: true }).click()
    const builder = page.getByRole('dialog', { name: 'Report builder' })
    await expect(builder).toBeVisible({ timeout: 30_000 })
    await builder.getByLabel('Start from').selectOption({ value: 'builtin:engineer' })
    const replace = page.getByRole('button', { name: 'Replace blocks', exact: true })
    if (await replace.isVisible().catch(() => false)) await replace.click()
    await builder.getByRole('button', { name: 'Preview', exact: true }).click()
    // The rendered export lists the same SLAs.
    const exported = builder.locator('iframe[title="Report preview"]').contentFrame().getByRole('table', { name: /^Metric SLAs/ })
    await expect(exported).toBeVisible({ timeout: 30_000 })
    await expect(exported).toContainText(WARN_SENTENCE)
    await expect(exported).toContainText(PASS_SENTENCE)
    await builder.getByRole('button', { name: 'Close', exact: true }).click()
  })
})

test('a report without metric SLA results falls back to the manifest monitoring criteria, shown as provider-pinned metric SLAs', async ({ request, page, seedLiveRun }) => {
  test.setTimeout(TEST_TIMEOUT_MS)
  await enableRunReport(page)

  const run = await seedLiveRun({ label: 'tier0-metric-sla-legacy', readyTimeoutMs: READY_TIMEOUT_MS })
  expect((await request.post(`/api/v1/tests/${run.testId}/stop`)).ok(), 'stop must be accepted').toBeTruthy()
  await waitForTerminal(request, run.testId)
  await waitForReport(request, run.testId)

  // The dashboard's own fallback: a report payload with no metric SLA fields at
  // all (an older controller's) is projected from the manifest's monitoring
  // criteria results. Today's controller always attaches the projection itself
  // (covered by its Go tests), so the real report is rewritten on the way to
  // the browser into the older shape.
  await page.route(`**/api/v1/tests/${run.testId}/archive/report*`, async route => {
    const response = await route.fetch()
    if (!(response.headers()['content-type'] || '').includes('application/json')) {
      await route.fulfill({ response })
      return
    }
    const report = (await response.json()) as Record<string, unknown> & { manifest?: Record<string, unknown> }
    delete report.metric_sla_results
    delete report.metric_sla_rollup
    if (report.manifest) {
      delete report.manifest.metric_sla_results
      delete report.manifest.metric_sla_evaluation
      report.manifest.monitor_rule_results = [
        {
          rule: { source_id: 'prom', metric: 'cpu', unit: 'percent', statistic: 'max', comparator: 'lte', threshold: 80, severity: 'fail', min_coverage_pct: 95, start_offset_seconds: 0 },
          status: 'fail', observed: 93, coverage_pct: 100, eligible_buckets: 10, message: 'breached',
        },
        {
          rule: { source_id: 'prom', metric: 'heap', unit: 'bytes', statistic: 'avg', comparator: 'lt', threshold: 1024, severity: 'warning', min_coverage_pct: 95, start_offset_seconds: 0 },
          status: 'pass', observed: 512, coverage_pct: 100, eligible_buckets: 10, message: 'passed',
        },
      ]
    }
    await route.fulfill({ response, json: report })
  })

  await page.goto(`/#/report/${run.testId}?section=performance`)
  await expect(page.getByRole('tab', { name: 'Performance', exact: true })).toHaveAttribute('aria-selected', 'true', { timeout: 30_000 })
  const scoreboard = page.getByRole('region', { name: 'Metric SLAs', exact: true })
  await expect(scoreboard).toBeVisible({ timeout: 30_000 })
  const rows = scoreboard.getByRole('table', { name: 'Metric SLA results', exact: true }).locator(':scope > tbody > tr:not([hidden])')
  await expect(rows).toHaveCount(2)
  await expect(rows.nth(0)).toContainText('Maximum cpu at most 80%')
  await expect(rows.nth(0).locator('td').first()).toHaveText(`SLA status: ${STATUS_LABEL.fail}`)
  await expect(rows.nth(0).locator('td').nth(2)).toHaveText('93%')
  await expect(rows.nth(0).locator('td').last()).toHaveText('Provider-pinned')
  await expect(rows.nth(1)).toContainText('Average heap less than 1024 bytes')
  await expect(rows.nth(1).locator('td').first()).toHaveText(`SLA status: ${STATUS_LABEL.pass}`)
  await expect(rows.nth(1).locator('td').last()).toHaveText('Provider-pinned')
  await page.getByRole('tab', { name: 'Verdict', exact: true }).click()
  await expect(page.getByRole('region', { name: 'Findings', exact: true }).locator('[data-finding-id="metric-slas"]')).toContainText('Metric SLAs: 1 failed.')
})

test('[U16] a finished run produces a report and stays findable in results', async ({ request, page, seedLiveRun }, testInfo) => {
  test.setTimeout(TEST_TIMEOUT_MS)
  await enableRunReport(page)

  // startLiveRun names the run `${label}-run`; the views render that name rather
  // than the UUID, so assert on what a user actually sees.
  const label = 'tier0-report'
  const runName = `${label}-run`
  const run = await seedLiveRun({ label, readyTimeoutMs: READY_TIMEOUT_MS })

  expect((await request.post(`/api/v1/tests/${run.testId}/stop`)).ok(), 'stop must be accepted').toBeTruthy()
  const terminal = await waitForTerminal(request, run.testId)
  expect(terminal, 'a deliberate stop must not terminalize as FAILED').not.toBe('FAILED')

  // S10 — the report must exist and describe THIS run, not a generic shell.
  const report = await waitForReport(request, run.testId)
  expect(report, 'the report must identify the run it describes').toContain(run.testId)

  // S12 — the finished run must be findable afterwards. A run that executes and
  // then cannot be located is indistinguishable from one that never ran.
  const listed = await request.get('/api/v1/tests')
  expect(listed.ok(), 'the run list must be retrievable').toBeTruthy()
  expect(await listed.text(), 'a finished run must appear in the run list').toContain(run.testId)

  // The results view must render that run rather than an empty history.
  await page.goto(`/#/results`)
  const filter = page.getByRole('searchbox', { name: 'Search results', exact: true })
  await expect(filter).toBeVisible({ timeout: 30_000 })
  await filter.fill(runName)
  const resultRow = page.locator('tbody tr').filter({ hasText: runName })
  await expect(resultRow, 'the filtered results view must list the finished run').toBeVisible()
  const openReport = resultRow.getByRole('link', { name: /^View results/ })
  await expect(openReport, 'an archived result must expose its report action').toBeVisible({ timeout: 30_000 })
  await expect(resultRow.locator('td').last(), 'sticky actions must obscure scrolled table text').toHaveCSS('background-color', /^rgb\(\d+, \d+, \d+\)$/)
  const originalViewport = page.viewportSize()
  await page.setViewportSize({ width: 923, height: 987 })
  await expect(resultRow.locator('.status-badge')).toBeVisible()
  const nameBounds = await resultRow.locator('.cell-name > div').first().boundingBox()
  const actionBounds = await resultRow.locator('td').last().boundingBox()
  expect(nameBounds && actionBounds && nameBounds.x + nameBounds.width <= actionBounds.x, 'the run name must stay clear of sticky actions').toBeTruthy()
  if (originalViewport) await page.setViewportSize(originalViewport)
  await openReport.click()
  await expect(page).toHaveURL(new RegExp(`#/report/${run.testId}`))
  await expect(page.getByRole('tab', { name: 'Verdict', exact: true })).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByRole('region', { name: 'Run outcome' })).toBeVisible({ timeout: 30_000 })
  // Every section carries the Compare bar; without a baseline there is no Baseline comparison tab.
  await expect(page.getByRole('tab', { name: 'Baseline comparison', exact: true })).toHaveCount(0)
  for (const area of ['Performance', 'Where time goes', 'Infrastructure', 'Setup & evidence', 'Verdict']) {
    await page.getByRole('tab', { name: area, exact: true }).click()
    await expect(page.getByRole('tabpanel', { name: area, exact: true })).toBeVisible()
    await expect(page.getByRole('region', { name: 'Compare bar', exact: true })).toContainText('Compare with: none')
    if (area === 'Performance') {
      const timeline = page.getByRole('region', { name: 'Synchronized run timeline' })
      await timeline.getByRole('button', { name: 'Graphs 4 / 6', exact: true }).click()
      const catalog = timeline.getByRole('region', { name: 'Graph catalog' })
      // Only the graphs relevant to Performance are offered (not resources or diagnostics).
      await expect(catalog.getByRole('checkbox')).toHaveCount(10)
      await catalog.getByRole('checkbox', { name: 'P50 response time', exact: true }).check()
      await catalog.getByRole('checkbox', { name: 'P99 response time', exact: true }).check()
      await expect(catalog.getByRole('checkbox', { name: 'P90 response time', exact: true })).toBeDisabled()
      await expect(timeline.locator('[data-lane]')).toHaveCount(6)
      await catalog.getByRole('checkbox', { name: 'VUsers', exact: true }).uncheck()
      await expect(catalog.getByRole('checkbox', { name: 'P90 response time', exact: true })).toBeEnabled()
      await catalog.getByRole('searchbox', { name: 'Search graphs', exact: true }).fill('P50')
      await expect(catalog.getByRole('checkbox', { name: 'P50 response time', exact: true })).toBeVisible()
      await expect(catalog.getByRole('checkbox', { name: 'P99 response time', exact: true })).toHaveCount(0)
      await catalog.getByRole('searchbox', { name: 'Search graphs', exact: true }).fill('CPU')
      await expect(catalog.getByRole('checkbox', { name: 'CPU Usage', exact: true })).toHaveCount(0)
      await expect(catalog.getByText('No graphs match your search.')).toBeVisible()
      await catalog.getByRole('button', { name: 'Restore defaults' }).click()
      await expect(timeline.locator('[data-lane]')).toHaveCount(4)
      await expect(timeline.getByRole('button', { name: /^Transactions / })).toHaveCount(0)
      const expandRail = page.getByRole('button', { name: /Filters.*details/i })
      if (await expandRail.isVisible()) await expandRail.click()
      await expect(page.getByTestId('run-item-scope-filter')).toBeVisible()
    }
    if (area === 'Where time goes') {
      const histogramCard = page.getByTestId('phase-time-histogram-card')
      await expect(histogramCard).toBeVisible()
      await expect(histogramCard).toContainText('Response time by component over time')
      await expect(histogramCard).toContainText('All transactions: not narrowed by the selected transactions (follows the time window and VUsers filter).')
      await expect(histogramCard.locator('.rr-phase-bar').first()).toBeVisible({ timeout: 15_000 })
      await expect(histogramCard.getByTestId('phase-histogram-total')).toBeVisible()
      await expect(histogramCard).toContainText('Total average')
      // Whole-iteration synthetic transactions carry unsplit No TTFB totals rather than component percentiles.
      const p95Button = histogramCard.getByRole('button', { name: 'P95', exact: true })
      await expect(p95Button).toBeDisabled()
      await expect(p95Button).toHaveAttribute('title', /not recorded/)
    }
  }
  await page.getByRole('button', { name: 'Export report', exact: true }).click()
  const exportOptions = page.getByRole('region', { name: 'Report export options' })
  for (const label of ['Navigable HTML', 'Print-ready PDF', 'Editable Word', 'Data CSV', 'Analysis tables']) {
    await expect(exportOptions.getByRole('button', { name: new RegExp(label) })).toBeVisible()
  }
  const analysisDownload = page.waitForEvent('download')
  await exportOptions.getByRole('button', { name: /Analysis tables/ }).click()
  const bundle = await analysisDownload
  expect(bundle.suggestedFilename()).toMatch(/-executive\.zip$/)
  const bundlePath = await bundle.path()
  expect(bundlePath).not.toBeNull()
  expect((await stat(bundlePath!)).size).toBeGreaterThan(0)
  // The commentary is edited in the report builder (EX6.2), whose preview is the composed export.
  await page.getByRole('button', { name: 'Build a report', exact: true }).click()
  const builder = page.getByRole('dialog', { name: 'Report builder' })
  await builder.getByLabel('Start from').selectOption({ value: 'builtin:executive' })
  const replace = page.getByRole('button', { name: 'Replace blocks', exact: true })
  if (await replace.isVisible().catch(() => false)) await replace.click()
  await expect(builder.getByTestId('report-commentary').getByLabel('Report title', { exact: true })).toBeEnabled({ timeout: 15_000 })
  await builder.getByRole('button', { name: 'Preview', exact: true }).click()
  await expect(builder.locator('iframe[title="Report preview"]').contentFrame().getByRole('heading', { name: 'Review summary' })).toBeVisible({ timeout: 30_000 })
  await builder.getByRole('button', { name: 'Close', exact: true }).click()

  const exportedHTML = await page.context().newPage()
  await exportedHTML.goto(`/api/v1/tests/${run.testId}/report?profile=executive`)
  await expect(exportedHTML.getByRole('heading', { name: 'Review summary' })).toBeVisible()
  await expect(exportedHTML.getByRole('navigation', { name: 'Report contents' })).toBeVisible()
  await exportedHTML.screenshot({ path: testInfo.outputPath('executive-html-export.png') })
  await exportedHTML.locator('#report-contents').screenshot({ path: testInfo.outputPath('executive-html-contents.png') })
  await exportedHTML.locator('#report-contents a[href="#report-verdict"]').click()
  await expect(exportedHTML).toHaveURL(/#report-verdict$/)
  await exportedHTML.close()

  await expect(page.getByText(runName, { exact: false }).first()).toBeVisible({ timeout: 30_000 })
})

test('Where time goes draws response time by component over time across Avg and P95', async ({ request, page, seedLiveRun }, testInfo) => {
  test.setTimeout(TEST_TIMEOUT_MS)
  await enableRunReport(page)

  const run = await seedLiveRun({ label: 'tier0-phase-histogram', autoTransactions: 'per_action', readyTimeoutMs: READY_TIMEOUT_MS })
  await page.waitForTimeout(1_500)
  expect((await request.post(`/api/v1/tests/${run.testId}/stop`)).ok(), 'stop must be accepted').toBeTruthy()
  const terminal = await waitForTerminal(request, run.testId)
  expect(terminal, 'a deliberate stop must not terminalize as FAILED').not.toBe('FAILED')
  await waitForReport(request, run.testId)

  await page.goto(`/#/report/${run.testId}?section=time`)
  const histogramCard = page.getByTestId('phase-time-histogram-card')
  await expect(histogramCard).toBeVisible({ timeout: 30_000 })
  await expect(histogramCard.locator('.rr-phase-bar rect').first()).toBeVisible({ timeout: 15_000 })
  const continuity = await histogramCard.evaluate(card => {
    const bars = Array.from(card.querySelectorAll('.rr-phase-bar')).map(group => {
      const rect = group.querySelector('rect')
      const x = Number(rect?.getAttribute('x') ?? 'NaN')
      const width = Number(rect?.getAttribute('width') ?? 'NaN')
      return { x, right: x + width }
    })
    const totalPath = card.querySelector('[data-testid="phase-histogram-total"]')?.getAttribute('d') ?? ''
    return { bars, mCount: (totalPath.match(/M/g) ?? []).length }
  })
  expect(continuity.bars.length).toBeGreaterThanOrEqual(2)
  for (let i = 1; i < continuity.bars.length; i += 1) {
    expect(continuity.bars[i].x, `bar ${i} must start seamlessly without overlap where bar ${i - 1} ended`).toBeGreaterThanOrEqual(continuity.bars[i - 1].right - 0.15)
    expect(Math.abs(continuity.bars[i].x - continuity.bars[i - 1].right), `bar ${i} gap from bar ${i - 1}`).toBeLessThanOrEqual(0.15)
  }
  expect(continuity.mCount, 'total line should be continuous across seeded run').toBe(1)

  const hit = histogramCard.getByTestId('phase-histogram-hit')
  await histogramCard.scrollIntoViewIfNeeded()
  const hitBox = await hit.boundingBox()
  expect(hitBox).not.toBeNull()
  await page.mouse.move(hitBox!.x + hitBox!.width * 0.4, hitBox!.y + hitBox!.height * 0.5)
  const tooltip = histogramCard.getByTestId('phase-histogram-tooltip')
  await expect(tooltip).toBeVisible()
  await expect(tooltip).toContainText('Total average')
  const cardBox = await histogramCard.boundingBox()
  if (cardBox) {
    await page.screenshot({ path: testInfo.outputPath('phase-histogram-hover.png'), clip: cardBox })
  }
  const tooltipColors = await tooltip.evaluate(el => {
    const rows = Array.from(el.querySelectorAll<HTMLElement>('.rr-phase-tooltip-row[data-component]:not([data-component="total"])'))
    return rows.map(row => {
      const swatch = row.querySelector<HTMLElement>('.rr-phase-tooltip-swatch')
      return {
        component: row.dataset.component ?? '',
        swatchColor: swatch ? getComputedStyle(swatch).backgroundColor : '',
        textColor: getComputedStyle(row).color,
      }
    })
  })
  expect(tooltipColors.length).toBeGreaterThanOrEqual(2)
  expect(new Set(tooltipColors.map(item => item.swatchColor)).size).toBe(tooltipColors.length)
  expect(new Set(tooltipColors.map(item => item.textColor)).size).toBeGreaterThanOrEqual(2)

  // Verify Network Timing timeline swatches match PhaseTimeHistogram swatches for the same phases.
  const networkTimingLegend = page.locator('[data-lane="networkPhases"] [aria-label="Network Timing series"]')
  await expect(networkTimingLegend).toBeVisible()
  const timelineSwatches = await networkTimingLegend.evaluate(el => {
    const result: Record<string, string> = {}
    for (const span of Array.from(el.querySelectorAll<HTMLElement>('span'))) {
      const swatch = span.querySelector<HTMLElement>('i')
      const label = (span.textContent ?? '').split('·')[0].trim()
      if (swatch && label) {
        result[label] = getComputedStyle(swatch).borderTopColor
      }
    }
    return result
  })
  for (const item of tooltipColors) {
    const timelineKey = item.component === 'server'
      ? 'Server'
      : item.component === 'dns'
        ? 'DNS'
        : item.component === 'connect'
          ? 'Connect'
          : item.component === 'tls'
            ? 'TLS'
            : item.component === 'download'
              ? 'Download'
              : ''
    if (timelineKey && timelineSwatches[timelineKey]) {
      expect(timelineSwatches[timelineKey], `Network Timing ${timelineKey} color must match PhaseTimeHistogram`).toBe(item.swatchColor)
    }
  }

  await expect(histogramCard).toContainText('Total average')
  const p95Button = histogramCard.getByRole('button', { name: 'P95', exact: true })
  await expect(p95Button).toBeEnabled()
  await p95Button.click()
  await expect(histogramCard).toContainText('Total P95')
  await expect(histogramCard).toContainText('percentiles do not add up')
  await expect(histogramCard.locator('.rr-phase-bar rect').first()).toBeVisible()
  await histogramCard.getByRole('button', { name: 'View as table', exact: true }).click()
  await expect(histogramCard.locator('table')).toContainText('Download (ms)')
  await expect(histogramCard.locator('table')).toContainText('Total P95 (ms)')
})

test('[U16] every report lens renders the same run', async ({ request, page, seedLiveRun }) => {
  test.setTimeout(TEST_TIMEOUT_MS)
  await enableRunReport(page)

  const label = 'tier0-lenses'
  const runName = `${label}-run`
  const run = await seedLiveRun({ label, readyTimeoutMs: READY_TIMEOUT_MS })
  expect((await request.post(`/api/v1/tests/${run.testId}/stop`)).ok(), 'stop must be accepted').toBeTruthy()
  await waitForTerminal(request, run.testId)
  await waitForReport(request, run.testId)

  // All three audience lenses are the same run told three ways. Each must render
  // without throwing and must be about the run it was opened for.
  const scorecards: string[] = []
  for (const lens of ['executive', 'engineer', 'audit'] as const) {
    const pageErrors: Error[] = []
    const onPageError = (error: Error) => pageErrors.push(error)
    page.on('pageerror', onPageError)
    try {
      // Verdict is named: an Audit link without a section opens on Setup & evidence.
      await page.goto(`/#/report/${run.testId}?lens=${lens}&section=verdict`)
      await expect(
        page.getByText(runName, { exact: false }).first(),
        `the ${lens} lens must identify the run it describes`,
      ).toBeVisible({ timeout: 30_000 })
      // The Verdict's headline metrics are the results table's Whole-run row.
      const wholeRun = page.locator('[aria-label="Results by group and transaction"] tr.run-report-group-breakdown-overall')
      await expect(wholeRun, `the ${lens} lens must show shared headline metrics`).toBeVisible()
      await expect(
        wholeRun.locator('td').first(),
        `the ${lens} lens must load the captured fixture metrics before comparing values`,
      ).toHaveText(/^[1-9][\d,]*$/)
      // Count, errors, error rate and average response time.
      await expect(wholeRun.locator('td').nth(1)).toHaveText(/^\d[\d,]*$/)
      // A rate above zero but under 0.01% reads "<0.01" ("%" is in the column header).
      await expect(wholeRun.locator('td').nth(2)).toHaveText(/^<?\d[\d,.]*$/)
      await expect(wholeRun.locator('td').nth(3)).toHaveText(/^\d[\d,.]*/)
      // P95, read without its approximation mark, whose description has digits of its own.
      const p95 = await wholeRun.locator('td').nth(5).evaluate(cell => {
        const copy = cell.cloneNode(true) as HTMLElement
        copy.querySelectorAll('.percentile-quality-mark').forEach(mark => mark.remove())
        return (copy.textContent || '').trim()
      })
      expect(p95, `the ${lens} lens must show a measured P95`).toMatch(/^\d[\d,.]*/)
      // Peak throughput (or throughput against its target) and peak VUsers sit above the table; evidence coverage is the header's Confidence chip.
      const facts = page.locator('[aria-label="Results by group and transaction"] [aria-label="Run facts"] dd')
      await expect(facts, `the ${lens} lens must show the run facts`).toHaveText([/^\d[\d,.]*%?/, /^\d[\d,]*/])
      scorecards.push(`${(await wholeRun.innerText()).replace(/\s+/g, ' ').trim()} | ${(await facts.allInnerTexts()).join(' ')}`)
      expect(pageErrors, `the ${lens} lens threw: ${pageErrors.map(e => e.message).join('; ')}`).toEqual([])
    } finally {
      page.off('pageerror', onPageError)
    }
  }
  expect(new Set(scorecards).size, 'all lenses must reconcile to the same headline values').toBe(1)
})

test('completed SLA runs surface SLA Misses lane, scoreboard details, and comparison metric', async ({ request, page, seedLiveRun }) => {
  test.setTimeout(TEST_TIMEOUT_MS + 60_000)
  await enableRunReport(page)

  const slaConfig = {
    default_threshold_ms: 500,
    default_required_met_pct: 95,
    transactions: {
      Health: { threshold_ms: 500, required_met_pct: 95 },
    },
  }

  const runA = await seedLiveRun({ label: 'tier0-sla-comp-a', transactionSla: slaConfig, readyTimeoutMs: READY_TIMEOUT_MS })
  const runB = await seedLiveRun({ label: 'tier0-sla-comp-b', transactionSla: slaConfig, readyTimeoutMs: READY_TIMEOUT_MS })
  for (const run of [runA, runB]) {
    expect((await request.post(`/api/v1/tests/${run.testId}/stop`)).ok(), 'stop must be accepted').toBeTruthy()
    await waitForTerminal(request, run.testId)
    await waitForReport(request, run.testId)
  }

  await page.goto(`/#/report/${runA.testId}?section=performance`)
  await expect(page.getByRole('tab', { name: 'Performance', exact: true })).toHaveAttribute('aria-selected', 'true', { timeout: 30_000 })
  const timeline = page.getByRole('region', { name: 'Synchronized run timeline' })
  await expect(timeline.locator('[data-lane="slaMisses"]')).toBeVisible({ timeout: 30_000 })
  const scoreboard = page.getByRole('region', { name: 'SLA scoreboard', exact: true })
  await expect(scoreboard).toBeVisible()
  await expect(scoreboard.getByRole('columnheader', { name: 'SLA (ms)', exact: true })).toBeVisible()
  await expect(scoreboard).toContainText('500')
  await expect(scoreboard).toContainText('95%')
  await expect(scoreboard).toContainText('Script SLA')

  await page.goto('/#/results')
  const filter = page.getByRole('searchbox', { name: 'Search results', exact: true })
  await expect(filter).toBeVisible({ timeout: 30_000 })
  await filter.fill('tier0-sla-comp')
  await page.getByRole('checkbox', { name: 'Select tier0-sla-comp-a-run', exact: true }).check()
  await page.getByRole('checkbox', { name: 'Select tier0-sla-comp-b-run', exact: true }).check()
  await page.getByRole('button', { name: 'Run comparison', exact: true }).click()
  const metricTabs = page.getByRole('tablist', { name: 'Comparison metric', exact: true })
  await expect(metricTabs).toBeVisible({ timeout: 30_000 })
  const slaTab = metricTabs.getByRole('tab', { name: 'SLA misses', exact: true })
  await expect(slaTab).toBeVisible()
  await slaTab.click()
  await expect(slaTab).toHaveAttribute('aria-selected', 'true')
  await expect(page.locator('.results-compare-card')).toContainText('percentage of eligible transactions missing SLA')
})

test('Latency distribution sigma bands toggle and Heatmap histogram parity in Run Results and in-flight Command Center', async ({ request, page, seedLiveRun }, testInfo) => {
  test.setTimeout(TEST_TIMEOUT_MS + 60_000)
  await enableRunReport(page)

  // 1) In-flight Command Center: start a live run, let >= 4 telemetry intervals accumulate at steady VUsers,
  // then inspect Under Load -> Heatmap without loading RunReportPage so self-contained styles are proven.
  const liveRun = await seedLiveRun({ label: 'tier0-inflight-heatmap-hist', autoTransactions: 'per_action', vusers: 4, readyTimeoutMs: READY_TIMEOUT_MS })
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto(`/#/command-center/${liveRun.testId}`)
  const cockpit = page.locator('.command-center-page')
  const opsSidebar = cockpit.getByRole('complementary', { name: 'Command center sidebar', exact: true })
  await expect(opsSidebar.getByRole('button', { name: 'Graph Wall', exact: true })).toBeVisible({ timeout: 30_000 })
  await opsSidebar.getByRole('button', { name: 'Graph Wall', exact: true }).click()

  // 1a) Live-run Configure Graphs drawer: drag first graph card below third card and verify both drawer list & workbench grid reorder.
  await expect(cockpit.locator('.charts-grid > [data-chart-id]').first()).toBeVisible({ timeout: 30_000 })
  const initialWorkbenchOrder = await cockpit.locator('.charts-grid > [data-chart-id]').evaluateAll(
    nodes => nodes.map(node => node.getAttribute('data-chart-id') || ''),
  )
  expect(initialWorkbenchOrder.length).toBeGreaterThanOrEqual(3)
  await cockpit.getByRole('button', { name: 'Configure Graphs', exact: true }).click()
  const configDrawer = page.getByRole('dialog', { name: 'Graph configuration', exact: true })
  await expect(configDrawer).toBeVisible()
  const configRows = configDrawer.locator('.charts-config-option[data-config-chart-id]')
  const firstConfigRow = configRows.nth(0)
  const thirdConfigRow = configRows.nth(2)
  const draggedChartId = await firstConfigRow.getAttribute('data-config-chart-id')
  const thirdChartId = await thirdConfigRow.getAttribute('data-config-chart-id')
  expect(draggedChartId).toBeTruthy()
  expect(thirdChartId).toBeTruthy()
  const thirdBox = await thirdConfigRow.boundingBox()
  await firstConfigRow.dragTo(thirdConfigRow, { targetPosition: { x: 40, y: thirdBox ? Math.max(4, thirdBox.height - 6) : 36 } })
  const reorderedDrawerIds = await configRows.evaluateAll(
    nodes => nodes.map(node => node.getAttribute('data-config-chart-id') || ''),
  )
  expect(reorderedDrawerIds.indexOf(draggedChartId!)).toBeGreaterThan(reorderedDrawerIds.indexOf(thirdChartId!))
  const reorderedWorkbenchOrder = await cockpit.locator('.charts-grid > [data-chart-id]').evaluateAll(
    nodes => nodes.map(node => node.getAttribute('data-chart-id') || ''),
  )
  expect(reorderedWorkbenchOrder.indexOf(draggedChartId!)).toBeGreaterThan(reorderedWorkbenchOrder.indexOf(thirdChartId!))
  await page.screenshot({ path: testInfo.outputPath('configure-graphs-reorder.png'), fullPage: true })
  await configDrawer.getByRole('button', { name: 'Close', exact: true }).click()

  await cockpit.getByRole('tab', { name: /^Under Load/ }).click()
  const underLoadDisplay = cockpit.locator('[aria-label="Under Load display mode"]')
  await expect(underLoadDisplay.getByRole('button', { name: 'Heatmap', exact: true })).toBeVisible({ timeout: 15_000 })
  await underLoadDisplay.getByRole('button', { name: 'Heatmap', exact: true }).click()

  const liveHeatmap = cockpit.locator('.load-impact-card.load-impact-map-mode')
  await expect(liveHeatmap).toBeVisible({ timeout: 15_000 })
  // Poll until at least one cell accumulates >= 5 telemetry intervals so full distribution bars & sigma bands render clearly.
  const hasEnoughIntervals = (text: string) => {
    const match = /(\d+)\s+telemetry interval/.exec(text)
    return match ? Number(match[1]) >= 5 : false
  }
  await expect.poll(async () => {
    const texts = await liveHeatmap.locator('tbody button.load-impact-cell:not(:disabled)').allInnerTexts()
    return texts.some(hasEnoughIntervals)
  }, { timeout: 30_000 }).toBe(true)

  const liveDistCells = liveHeatmap.locator('tbody tr').first().locator('button.load-impact-cell:not(:disabled)')
  const liveCellCount = await liveDistCells.count()
  let clickedLiveCell = false
  for (let i = 0; i < liveCellCount; i += 1) {
    if (hasEnoughIntervals(await liveDistCells.nth(i).innerText())) {
      await liveDistCells.nth(i).click()
      clickedLiveCell = true
      break
    }
  }
  expect(clickedLiveCell, 'expected an in-flight heatmap cell with >= 5 samples').toBe(true)

  const liveDist = liveHeatmap.locator('.load-impact-dist[data-distribution-status="distribution"]')
  await expect(liveDist).toBeVisible({ timeout: 15_000 })
  await expect(liveDist.locator('.load-impact-dist-sigma-bands')).toBeVisible()
  expect(await liveDist.locator('.load-impact-dist-bar').first().getAttribute('rx')).toBe('0')

  await liveDist.scrollIntoViewIfNeeded()
  const liveDistBox = await liveDist.boundingBox()
  if (liveDistBox && liveDistBox.y + liveDistBox.height > 980) {
    await page.locator('.main-content').evaluate((el, dy) => { el.scrollTop += dy }, Math.ceil(liveDistBox.y + liveDistBox.height - 960))
  }
  const liveFirstHit = liveDist.locator('.load-impact-dist-bin-hit').first()
  await liveFirstHit.hover()
  const liveTooltip = liveDist.getByTestId('load-impact-dist-tooltip')
  await expect(liveTooltip).toBeVisible()
  const liveTipBg = await liveTooltip.evaluate(el => getComputedStyle(el).backgroundColor)
  expect(liveTipBg).not.toBe('rgba(0, 0, 0, 0)')
  const liveDistBoxAfter = await liveDist.boundingBox()
  if (liveDistBoxAfter) {
    await page.screenshot({ path: testInfo.outputPath('inflight-heatmap-histogram.png'), clip: liveDistBoxAfter })
  }

  // Stop the live run so we also inspect the archived Run Results Performance view on real data from this run.
  expect((await request.post(`/api/v1/tests/${liveRun.testId}/stop`)).ok(), 'stop must be accepted').toBeTruthy()
  const terminal = await waitForTerminal(request, liveRun.testId)
  expect(terminal, 'a deliberate stop must not terminalize as FAILED').not.toBe('FAILED')
  await waitForReport(request, liveRun.testId)

  await page.goto(`/#/report/${liveRun.testId}?section=performance`)
  await expect(page.getByRole('tab', { name: 'Performance', exact: true })).toHaveAttribute('aria-selected', 'true', { timeout: 30_000 })

  // 2) Run Results Latency Distribution: toggle Sigma bands on and off.
  const latencyCard = page.locator('[data-chart-definition="latency-histogram"]')
  await expect(latencyCard).toBeVisible({ timeout: 30_000 })
  await expect(latencyCard.locator('.rr-latency-bar').first()).toBeVisible({ timeout: 15_000 })
  const sigmaButton = latencyCard.getByRole('button', { name: 'Sigma bands', exact: true })
  await expect(sigmaButton).toBeVisible()
  await expect(sigmaButton).toHaveAttribute('aria-pressed', 'false')
  await expect(latencyCard.getByTestId('latency-histogram-sigma-bands')).toHaveCount(0)

  await sigmaButton.click()
  await expect(sigmaButton).toHaveAttribute('aria-pressed', 'true')
  await expect(latencyCard.getByTestId('latency-histogram-sigma-bands')).toBeVisible()
  await expect(latencyCard).toContainText('±1σ / ±2σ bands')
  await latencyCard.scrollIntoViewIfNeeded()
  const latencyBox = await latencyCard.boundingBox()
  if (latencyBox) {
    await page.screenshot({ path: testInfo.outputPath('latency-distribution-sigma.png'), clip: latencyBox })
  }

  await sigmaButton.click()
  await expect(sigmaButton).toHaveAttribute('aria-pressed', 'false')
  await expect(latencyCard.getByTestId('latency-histogram-sigma-bands')).toHaveCount(0)

  // 3) Run Results Load impact heatmap tab: inspect cell distribution matching Latency Distribution.
  await page.getByRole('tab', { name: 'Load impact heatmap', exact: true }).click()
  const reportHeatmap = page.locator('[data-timeline="performance"] .load-impact-card')
  await expect(reportHeatmap).toBeVisible({ timeout: 15_000 })
  const reportDistCells = reportHeatmap.locator('tbody tr').first().locator('button.load-impact-cell:not(:disabled)')
  const reportCellCount = await reportDistCells.count()
  let clickedReportCell = false
  for (let i = 0; i < reportCellCount; i += 1) {
    if (hasEnoughIntervals(await reportDistCells.nth(i).innerText())) {
      await reportDistCells.nth(i).click()
      clickedReportCell = true
      break
    }
  }
  expect(clickedReportCell, 'expected a report heatmap cell with >= 5 samples').toBe(true)
  const reportDist = reportHeatmap.locator('.load-impact-dist[data-distribution-status="distribution"]')
  await expect(reportDist).toBeVisible({ timeout: 15_000 })
  await expect(reportDist.locator('.load-impact-dist-sigma-bands')).toBeVisible()
  expect(await reportDist.locator('.load-impact-dist-bar').first().getAttribute('rx')).toBe('0')

  await reportDist.scrollIntoViewIfNeeded()
  const reportBoxPre = await reportDist.boundingBox()
  if (reportBoxPre && reportBoxPre.y + reportBoxPre.height > 980) {
    await page.locator('.main-content').evaluate((el, dy) => { el.scrollTop += dy }, Math.ceil(reportBoxPre.y + reportBoxPre.height - 960))
  }
  const reportFirstHit = reportDist.locator('.load-impact-dist-bin-hit').first()
  await reportFirstHit.hover()
  const reportTooltip = reportDist.getByTestId('load-impact-dist-tooltip')
  await expect(reportTooltip).toBeVisible()
  const tipBounds = await reportTooltip.boundingBox()
  const stageBounds = await reportDist.locator('.load-impact-dist-stage').boundingBox()
  const legendBounds = await reportDist.locator('.load-impact-dist-legend-row').boundingBox()
  if (tipBounds && stageBounds && legendBounds) {
    expect(tipBounds.x).toBeGreaterThanOrEqual(stageBounds.x - 1)
    expect(tipBounds.x + tipBounds.width).toBeLessThanOrEqual(stageBounds.x + stageBounds.width + 1)
    expect(tipBounds.y + tipBounds.height).toBeLessThanOrEqual(legendBounds.y + 1)
  }
  const reportDistBox = await reportDist.boundingBox()
  if (reportDistBox) {
    await page.screenshot({ path: testInfo.outputPath('run-results-heatmap-histogram.png'), clip: reportDistBox })
  }
})
