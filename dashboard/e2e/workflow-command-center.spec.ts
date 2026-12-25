import { readFile } from "node:fs/promises"
import { startLiveRun, abortLiveRun, type LiveRun } from "./support/liveRun"
import { test, expect, seedScript, json, idOf, login } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

test('Command Center supports empty actions, run triage, persistent switching and catalog recovery', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const scriptId = await seedScript(request, workspace)
  await page.goto(`/#/command-center?${scopeQuery(workspace)}`)
  await page.reload()
  const overview = page.getByRole('region', { name: 'Active run overview', exact: true })
  await expect(overview.getByRole('heading', { name: 'No active runs', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Open analysis', exact: true })).toHaveCount(0)
  await expect(overview.getByRole('link', { name: 'New run', exact: true })).toBeVisible()
  await overview.getByRole('link', { name: 'New run', exact: true }).click()
  await expect(page).toHaveURL(/#\/new-test/)
  await page.getByRole('button', { name: 'Command Center', exact: true }).click()

  const ids: string[] = []
  for (let i = 0; i < 6; i++) {
    ids.push(idOf(await json(await request.post('/api/v1/tests', { data: {
      project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId,
      name: `Audit checkout ${i}`, duration: '30m', groups: [{ name: 'orders', script_id: scriptId, vusers: 1 }],
    } }))))
  }
  let failCatalog = false
  const project = (run: Record<string, unknown>) => {
    const index = ids.indexOf(String(run.id))
    if (index < 0) return run
    return { ...run, status: index === 4 ? 'PAUSED' : index === 5 ? 'PENDING' : 'RUNNING',
      started_at: new Date(Date.now() - 300_000).toISOString(),
      pending_reason: index === 5 ? 'Project VUser capacity exhausted' : undefined,
      live_metrics: { timestamp: new Date().toISOString(), active_vusers: 1, tps: 10,
        total_transactions: 90, total_errors: index === 0 ? 10 : 0, error_pct: index === 0 ? 10 : 0,
        avg_response_ms: 120, p50_ms: 100, p90_ms: 150, p95_ms: 160, p99_ms: 180 } }
  }
  await page.route('**/api/v1/tests**', async route => {
    const path = new URL(route.request().url()).pathname
    if (route.request().method() !== 'GET' || (path !== '/api/v1/tests' && !ids.some(id => path === `/api/v1/tests/${id}`))) return route.continue()
    if (path === '/api/v1/tests' && failCatalog) return route.fulfill({ status: 503, json: { error: 'Catalog unavailable' } })
    const response = await route.fetch()
    const payload = await response.json()
    await route.fulfill({ response, json: path === '/api/v1/tests' ? { ...payload, tests: payload.tests.map(project) } : project(payload) })
  })
  await page.reload()
  await expect(overview).toContainText('6 active runs')
  await expect(overview.getByRole('row').filter({ hasText: 'Audit checkout 0' })).toContainText('Errors reported')
  await expect(overview).toContainText('Project VUser capacity exhausted')
  await overview.getByRole('searchbox', { name: 'Find a run' }).fill('checkout 0')
  await expect(overview.getByRole('link', { name: /^Open Audit checkout/ })).toHaveCount(1)
  await overview.getByRole('link', { name: /^Open Audit checkout 0/ }).press('Enter')
  await expect(page).toHaveURL(new RegExp(`#/command-center/${ids[0]}`))
  await expect(page.getByRole('combobox', { name: 'Current run', exact: true })).toHaveValue(ids[0])
  await page.getByRole('button', { name: 'Adjust run', exact: true }).click()
  const adjustDialog = page.getByRole('dialog', { name: 'Adjust run', exact: true })
  await adjustDialog.getByRole('spinbutton', { name: 'orders target VUsers', exact: true }).fill('5')
  await adjustDialog.getByRole('button', { name: 'Cancel', exact: true }).click()
  await page.getByRole('combobox', { name: 'Current run', exact: true }).selectOption(ids[1])
  await expect(page).toHaveURL(new RegExp(`#/command-center/${ids[1]}`))
  await page.getByRole('button', { name: 'Adjust run', exact: true }).click()
  await expect(page.getByRole('dialog', { name: 'Adjust run', exact: true }).getByRole('spinbutton', { name: 'orders target VUsers', exact: true })).toHaveValue('1')
  await page.getByRole('dialog', { name: 'Adjust run', exact: true }).getByRole('button', { name: 'Cancel', exact: true }).click()
  await page.getByRole('combobox', { name: 'Current run', exact: true }).selectOption(ids[0])
  await page.getByRole('button', { name: 'Adjust run', exact: true }).click()
  await expect(page.getByRole('dialog', { name: 'Adjust run', exact: true }).getByRole('spinbutton', { name: 'orders target VUsers', exact: true })).toHaveValue('5')
  await page.getByRole('dialog', { name: 'Adjust run', exact: true }).getByRole('button', { name: 'Cancel', exact: true }).click()
  await page.reload()
  await expect(page.getByRole('combobox', { name: 'Current run', exact: true })).toHaveValue(ids[0])
  await page.getByRole('button', { name: 'Pause', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Pause this run?' })
  await expect(dialog).toContainText('Audit checkout 0')
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await page.getByRole('link', { name: '+4 runs', exact: true }).click()
  await expect(overview).toBeVisible()
  await expect(page.getByRole('heading', { level: 1, name: 'Scenarios', exact: true })).toHaveCount(0)
  failCatalog = true
  await overview.getByRole('button', { name: 'Refresh runs' }).click()
  await expect(overview.getByRole('alert')).toContainText('Showing the last successful list')
  await expect(overview).toContainText('Audit checkout 0')
  await page.reload()
  await expect(overview.getByRole('alert')).toContainText('Active runs could not be determined')
  await expect(overview.getByRole('heading', { name: 'No active runs', exact: true })).toHaveCount(0)
  failCatalog = false
  await overview.getByRole('button', { name: 'Retry active runs' }).click()
  await expect(overview.getByRole('alert')).toHaveCount(0)
  await expect(overview).toContainText('6 active runs')
  await page.setViewportSize({ width: 900, height: 1000 })
  await overview.getByRole('searchbox', { name: 'Find a run' }).fill('no match')
  await expect(overview).toContainText('No runs match these filters')
  await overview.getByRole('button', { name: 'Clear filters', exact: true }).click()
  await page.screenshot({ path: testInfo.outputPath('command-center-overview.png'), fullPage: true })
})

test('active load observations expire without updates and fresh telemetry clears the warning', async ({ page }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const scriptId = await seedScript(request, workspace)
  const id = idOf(await json(await request.post('/api/v1/tests', { data: {
    project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId,
    name: 'Active observation evidence', duration: '10m', groups: [{ name: 'orders', script_id: scriptId, vusers: 120 }],
  } })))
  let capturedAt = new Date().toISOString()
  await page.clock.install({ time: new Date(capturedAt) })
  await page.route(`**/api/v1/tests/${id}`, async route => {
    if (route.request().method() !== 'GET') return route.continue()
    const response = await route.fetch()
    const payload = await response.json()
    await route.fulfill({ response, json: { ...payload, status: 'RUNNING', started_at: capturedAt,
      live_metrics: { timestamp: capturedAt, observation_valid_until: new Date(Date.parse(capturedAt) + 5000).toISOString(), active_vusers: 120,
        tps: 100, total_transactions: 5000, total_errors: 0, error_pct: 0, avg_response_ms: 10,
        p50_ms: 10, p90_ms: 15, p95_ms: 20, p99_ms: 25 } } })
  })
  await page.goto(`/#/command-center/${id}?${scopeQuery(workspace)}`)
  await page.reload()
  await expect(page.getByRole('button', { name: 'Pause', exact: true })).toBeVisible()
  const notice = page.getByRole('status', { name: 'Load observation status' })
  await expect(notice).toHaveCount(0)
  await page.clock.fastForward(6000)
  await expect(notice).toContainText('current load and recovery are unconfirmed')
  await expect(page.getByRole('region', { name: 'Command center run controls' })).toContainText('Observed / target load')
  await expect(page.getByRole('region', { name: 'Command center run controls' })).not.toContainText('connected to live run data')
  await page.setViewportSize({ width: 1280, height: 950 })
  await page.screenshot({ path: testInfo.outputPath('active-observation-stale.png'), fullPage: true })
  // A real new sample, rather than a fresh receipt time for the old sample.
  capturedAt = await page.evaluate(() => new Date().toISOString())
  await page.reload()
  await expect(page.getByRole('button', { name: 'Pause', exact: true })).toBeVisible()
  await expect(notice).toHaveCount(0)
  await page.goto(`/#/test/${id}?${scopeQuery(workspace)}`)
  await expect(page.getByRole('heading', { name: 'Scenario setup & connectivity', exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Run state', exact: true })).toHaveCount(0)
})


// Own the API context so cleanup still runs if the browser test times out.
const exportTest = test.extend<{ exportRun: LiveRun }>({
 exportRun: [async ({ page, playwright, baseURL }, provide) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const context = await playwright.request.newContext({ baseURL, storageState: await page.context().storageState() })
  let run: LiveRun | undefined
  try {
   run = await startLiveRun(context, baseURL, { label: 'command-load-export' })
   await provide(run)
  } finally {
   try { if (run) await abortLiveRun(context, run) } finally { await context.dispose() }
  }
 }, { timeout: 150_000 }],
})

exportTest('analysis load exports retain run identity and keep observed samples on the run clock', async ({ page, exportRun: run }) => {
 exportTest.setTimeout(150_000)
 await page.goto(`/#/command-center/${run.testId}`)
 const card = page.locator('[data-chart-definition="command-observed-load"]')
 await expect(card).toBeVisible()
 const csvDownload = page.waitForEvent('download')
 await card.getByRole('button', { name: 'Export Planned and actual load data as CSV', exact: true }).click()
 const csv = await readFile((await (await csvDownload).path())!, 'utf8')
 expect(csv).toContain(run.testId)
 // Planned steps and observed samples, each at its own elapsed second: nothing is resampled.
 expect(csv).toContain('Planned VUsers (VUsers)')
 expect(csv).toContain('Observed VUsers (VUsers)')
 expect(csv).toContain("elapsed seconds from the run's start")
 const svgDownload = page.waitForEvent('download')
 await card.getByRole('button', { name: 'Export Planned and actual load image as SVG', exact: true }).click()
 const svg = await readFile((await (await svgDownload).path())!, 'utf8')
 expect(svg).toContain(run.testId)
 expect(svg).toContain('<svg')
 expect(svg).not.toContain('var(')
 await page.getByRole('button', { name: 'Dashboard', exact: true }).click()
 await page.getByRole('tab', { name: /^Active (?:tests|& queued)/ }).click()
 const openRun = page.getByRole('link', { name: /^Open live test command-load-export/ })
 const activeCard = page.locator('.dash-active-card').filter({ has: openRun })
 await expect(activeCard.locator('[role="button"] button')).toHaveCount(0)
 await expect(activeCard.getByRole('button', { name: /data as CSV$/ })).toBeVisible()
 const dashboardDownload = page.waitForEvent('download')
 await activeCard.getByRole('button', { name: /data as CSV$/ }).click()
 const dashboardCSV = await readFile((await (await dashboardDownload).path())!, 'utf8')
 expect(dashboardCSV).toContain(run.testId)
 await expect(page).toHaveURL(/#\/dashboard/)
 await openRun.focus()
 await expect(openRun).toBeFocused()
 expect(await activeCard.evaluate(element => element.matches(':focus-within'))).toBe(true)
 await page.keyboard.press('Enter')
 await expect(page).toHaveURL(new RegExp(`#/command-center/${run.testId}`))
})

exportTest('pause waits for controller confirmation and preserves running state when proof is rejected', async ({ page, exportRun: run }, testInfo) => {
 exportTest.setTimeout(150_000)
 const request = page.context().request
 const path = `**/api/v1/tests/${run.testId}/pause`
 await page.goto(`/#/command-center/${run.testId}`)
 await expect(page.getByRole('button', { name: 'Pause', exact: true })).toBeVisible()
 // External boundary failure: the real dashboard must preserve the live state.
 await page.route(path, route => route.fulfill({ status: 409, json: { error: 'Processor pause quiescence is unconfirmed' } }))
 await page.getByRole('button', { name: 'Pause', exact: true }).click()
 await page.getByRole('dialog', { name: 'Pause this run?' }).getByRole('button', { name: 'Pause run' }).click()
 await expect(page.getByText('Processor pause quiescence is unconfirmed', { exact: true })).toBeVisible()
 await expect(page.getByRole('button', { name: 'Resume', exact: true })).toHaveCount(0)
 await expect(page.getByRole('combobox', { name: 'Current run', exact: true }).locator('option:checked')).toContainText('RUNNING')
 expect((await json(await request.get(`/api/v1/tests/${run.testId}`))).status).toBe('RUNNING')
 await page.unroute(path)
 let allowPause!: () => void
 let markPending!: () => void
 const pending = new Promise<void>(resolve => { allowPause = resolve })
 const seen = new Promise<void>(resolve => { markPending = resolve })
 await page.route(path, async route => { markPending(); await pending; await route.continue() })
 try {
  await page.getByRole('button', { name: 'Pause', exact: true }).click()
  await page.getByRole('dialog', { name: 'Pause this run?' }).getByRole('button', { name: 'Pause run' }).click()
  await seen
  // The UI cannot publish PAUSED ahead of the controller's committed response.
  await expect(page.getByRole('button', { name: 'Pause', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Resume', exact: true })).toHaveCount(0)
  await expect(page.getByRole('combobox', { name: 'Current run', exact: true }).locator('option:checked')).toContainText('RUNNING')
  expect((await json(await request.get(`/api/v1/tests/${run.testId}`))).status).toBe('RUNNING')
  allowPause()
  await expect.poll(async () => (await json(await request.get(`/api/v1/tests/${run.testId}`))).status).toBe('PAUSED')
  await expect(page.getByRole('button', { name: 'Resume', exact: true })).toBeVisible()
  await expect(page.getByRole('combobox', { name: 'Current run', exact: true }).locator('option:checked')).toContainText('PAUSED')
  await page.screenshot({ path: testInfo.outputPath('acknowledged-pause.png'), fullPage: true })
  await page.getByRole('button', { name: 'Resume', exact: true }).click()
  await page.getByRole('dialog', { name: 'Resume this run?' }).getByRole('button', { name: 'Resume run' }).click()
  await expect.poll(async () => (await json(await request.get(`/api/v1/tests/${run.testId}`))).status).toBe('RUNNING')
  await expect(page.getByRole('button', { name: 'Pause', exact: true })).toBeVisible()
  await expect(page.getByRole('combobox', { name: 'Current run', exact: true }).locator('option:checked')).toContainText('RUNNING')
 } finally { allowPause() }
})

// C5: a transaction more than one group runs has a row for each group's
// share, and one only one group runs is that group's.
test('the Transactions table attributes each live transaction to the groups that run it', async ({ page, baseURL }) => {
  test.setTimeout(120_000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const script = async (name: string, actions: Array<Record<string, unknown>>) => idOf(await json(await request.post('/api/v1/scripts', { data: {
    project_id: workspace.projectId,
    script: { name, version: '1.0.0', protocol: 'http', config: { base_url: baseURL, pacing: { type: 'fixed_interval', interval_ms: 500 }, run_logic: { auto_transactions: 'per_action' } }, actions },
  } })))
  const loginStep = { name: 'Login', type: 'request', method: 'GET', target: '/api/v1/system/health' }
  const buyers = await script('Group share buyers', [loginStep, { name: 'Search', type: 'request', method: 'GET', target: '/api/v1/system/health' }])
  const sellers = await script('Group share sellers', [loginStep])
  const testId = idOf(await json(await request.post('/api/v1/tests', { data: {
    project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId,
    name: 'Group shares', duration: '5m', groups: [{ name: 'Buyers', script_id: buyers, vusers: 1, ramp_up: '1s' }, { name: 'Sellers', script_id: sellers, vusers: 1, ramp_up: '1s' }],
  } })))
  try {
    await json(await request.post(`/api/v1/tests/${testId}/start`))
    await page.goto(`/#/command-center/${testId}?${scopeQuery(workspace)}`)
    const tables = page.getByRole('region', { name: 'Command center run tables', exact: true })
    await tables.getByRole('tab', { name: 'Transactions', exact: true }).click()
    // Group headings own their following child rows; group names no longer
    // repeat in each transaction row. Check the actual hierarchy and counts.
    const groupedTransactions = () => tables.locator('tbody tr').evaluateAll(rows => {
      const groups: Record<string, string[]> = {}
      let group = ''
      for (const row of rows) {
        if (row.classList.contains('command-table-section-row')) {
          group = row.querySelector('strong')?.textContent?.trim() || ''
          groups[group] = []
        } else if (row.classList.contains('command-table-child-row') && group) {
          groups[group].push(row.querySelector('td strong')?.textContent?.trim() || '')
        }
      }
      for (const names of Object.values(groups)) names.sort()
      return groups
    })
    await expect.poll(groupedTransactions, { timeout: 60_000 }).toEqual({ Buyers: ['Login', 'Search'], Sellers: ['Login'] })
    const buyersHeading = tables.getByRole('button', { name: /Buyers/ })
    await expect(buyersHeading).toHaveAttribute('aria-expanded', 'true')
    await buyersHeading.click()
    await expect.poll(groupedTransactions).toEqual({ Buyers: [], Sellers: ['Login'] })
    await buyersHeading.click()
    await expect.poll(groupedTransactions).toEqual({ Buyers: ['Login', 'Search'], Sellers: ['Login'] })
    await expect(tables.getByText(/Each group, then the transactions it ran/)).toBeVisible()
  } finally {
    await abortLiveRun(request, { testId, scriptId: buyers })
    await request.delete(`/api/v1/scripts/${sellers}`)
  }
})

// A provisional reading needs a load level of about 90 seconds and root-cause
// analysis turned on, so the page is given one: over the run's real stream, and
// then from the route a page asks when it reconnects or the run ends.
exportTest('a provisional reading of a load level shows in a live run and gives way to the full analysis', async ({ page, exportRun: run }, testInfo) => {
  exportTest.setTimeout(150_000)
  const request = page.context().request
  const started = Date.parse((await json(await request.get(`/api/v1/tests/${run.testId}`))).started_at as string)
  const at = (seconds: number) => new Date(started + seconds * 1000).toISOString()
  const reading = {
    schema_version: 'apexload.root_cause_provisional.v1', label: 'Provisional', test_id: run.testId, project_id: 'default', generation: 1, sequence: 1, state: 'reading',
    level: { start: at(30), end: at(150), vusers: 2, label: '2 VUsers' }, evidence_through: at(150), computed_at: at(152),
    validity: { verdict: 'valid', reasons: [] },
    changes: [{ title: 'Health P95', direction: 'increase', amount: '+240 ms', onset: at(90) }],
    possible_explanations: [{ title: 'Resource pressure', confidence: 'low', reasons: ['No approved mapping links them'], evidence: ['Orders CPU (+30%)'] }],
    missing_evidence: ['Comparison with a baseline run', 'Approved system mappings'],
  }
  let answer: Record<string, unknown> = { available: false, reason: 'none_yet', readings: [] }
  let asked = 0
  await page.route(`**/api/v1/tests/${run.testId}/provisional-analysis`, route => {
    asked += 1
    return route.fulfill({ json: { schema_version: reading.schema_version, ...answer } })
  })
  let send: ((message: string) => void) | undefined
  await page.routeWebSocket(url => url.pathname === `/api/v1/tests/${run.testId}/stream`, socket => {
    socket.connectToServer()
    send = message => socket.send(message)
  })
  // With run reports off, Command Center keeps showing a run that ended.
  const showReports = (on: boolean) => page.evaluate(value => window.localStorage.setItem('apexload.featureFlags.runReport', value), String(on))
  await page.goto('/')
  await showReports(false)
  await page.goto(`/#/command-center/${run.testId}`)
  await page.reload()
  const status = page.getByRole('combobox', { name: 'Current run', exact: true }).locator('option:checked')
  await expect(status).toContainText('RUNNING')
  // Asked at first, and again once the stream is open.
  await expect.poll(() => asked).toBeGreaterThan(1)
  const panel = page.getByRole('region', { name: 'Load level reading Provisional', exact: true })
  await expect(panel).toHaveCount(0)

  expect(send).toBeTruthy()
  answer = { available: true, readings: [reading] }
  send?.(JSON.stringify({ type: 'rca_provisional', test_id: run.testId, project_id: 'default', timestamp: reading.computed_at, data: reading }))
  await expect(panel).toContainText('2 VUsers')
  await expect(panel).toContainText('Health P95 rose at')
  await expect(panel).toContainText('Resource pressure · Low confidence')
  await expect(panel.getByRole('listitem').filter({ hasText: 'Comparison with a baseline run' })).toBeVisible()
  expect(await panel.innerText()).not.toMatch(/root cause/i)
  await expect(status).toContainText('RUNNING')
  await panel.screenshot({ path: testInfo.outputPath('provisional-reading.png') })
  await page.setViewportSize({ width: 768, height: 1024 })
  expect(await panel.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true)

  answer = { available: true, reason: 'ended', readings: [reading] }
  await json(await request.post(`/api/v1/tests/${run.testId}/abort`))
  await expect(panel).toContainText('The full analysis replaces this when it completes.', { timeout: 45_000 })
  answer = { available: false, reason: 'replaced', readings: [] }
  await expect(panel).toHaveCount(0, { timeout: 75_000 })
  await expect(page.getByRole('region', { name: 'Historical run snapshot', exact: true })).toBeVisible()

  // Otherwise the run's report takes over as soon as the run ends.
  answer = { available: true, reason: 'ended', readings: [reading] }
  await showReports(true)
  await page.reload()
  await expect(page).toHaveURL(new RegExp(`#/report/${run.testId}`))
  await expect(panel).toHaveCount(0)
})
