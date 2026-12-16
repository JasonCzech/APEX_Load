import { test, expect, json, login, idOf } from './support/workflow'
import { createWorkspace, scopeQuery, type Workspace } from './support/workspace'
import { readFile } from 'node:fs/promises'
import type { APIRequestContext, Page } from '@playwright/test'

// The scenario Data step is a read-only review of the data a scenario's
// scripts read: data is set up in each script (or in Test data).

async function seedDataScript(request: APIRequestContext, workspace: Workspace, name: string, poolId: string, extraSources: Record<string, unknown>[] = []) {
  return idOf(await json(await request.post('/api/v1/scripts', { data: {
    project_id: workspace.projectId,
    script: { name, version: '1.0.0', protocol: 'http',
      config: { base_url: 'https://example.invalid' },
      data_sources: [
        { name: 'orders', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'order_id,sku\nO-1,file-secret-sku\nO-2,beta' },
        { name: 'customers', type: 'data_pool', pool_id: poolId },
        { name: 'queue', type: 'live_table', columns: ['id'], live_table: { scope: 'run', seed_policy: 'empty' } },
        ...extraSources,
      ],
      actions: [{ name: 'checkout', type: 'request', method: 'GET', target: '/c/{{data.orders.order_id}}/{{data.customers.email}}/{{data.queue.id}}/{{data.sessions.token}}' }],
    },
  } })))
}

async function seedPool(request: APIRequestContext, workspace: Workspace, name: string, rows: Array<Record<string, string>>) {
  const pool = idOf(await json(await request.post('/api/v1/data-pools', { data: { project_id: workspace.projectId, name, columns: ['email', 'segment'] } })))
  for (const row of rows) await json(await request.post(`/api/v1/data-pools/${pool}/rows`, { data: { data: row } }))
  return pool
}

async function openDataStep(page: Page, workspace: Workspace, scriptName: string, scenarioName: string) {
  await page.goto(`/#/tests?view=builder&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  await page.getByPlaceholder('Scenario name').fill(scenarioName)
  await page.getByRole('button', { name: 'Add script to Group 1', exact: true }).click()
  await page.getByRole('row').filter({ hasText: scriptName }).getByRole('button', { name: 'Use for Group 1', exact: true }).click()
  await page.locator('[aria-label="Scenario builder steps"]').getByRole('button', { name: /^Data/ }).click()
  const review = page.getByRole('region', { name: 'Test data review', exact: true })
  await expect(review.locator('.scenario-data-row')).not.toHaveCount(0)
  return review
}

test('the Data step lists each kind of script data', async ({ page }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const pool = await seedPool(request, workspace, 'Customers EU', [{ email: 'a@example.test', segment: 'retail' }])
  await seedDataScript(request, workspace, 'Data_kinds', pool)
  const review = await openDataStep(page, workspace, 'Data_kinds', 'Data kinds scenario')
  await expect(page.getByRole('heading', { name: 'Test data', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Add data binding', exact: true })).toHaveCount(0)
  const strip = review.getByRole('list', { name: 'Test data summary' })
  await expect(strip).toContainText('Datasets4')
  await expect(strip).toContainText('Not supplied1')
  await expect(review.locator('.scenario-data-row').filter({ hasText: 'orders' })).toContainText('Script file')
  await expect(review.locator('.scenario-data-row').filter({ hasText: 'customers' })).toContainText('Data pool')
  await expect(review.locator('.scenario-data-row').filter({ hasText: 'queue' })).toContainText('Live table for this run')
  await expect(review.locator('.scenario-data-row').filter({ hasText: 'sessions' })).toContainText('Not supplied')
  await page.setViewportSize({ width: 600, height: 900 })
  expect(await review.evaluate(element => element.getBoundingClientRect().right)).toBeLessThanOrEqual(600)
  await page.screenshot({ path: testInfo.outputPath('scenario-data-review-narrow.png'), fullPage: true })
  await page.setViewportSize({ width: 1280, height: 900 })
})

test('links out return to a refreshed review', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const pool = await seedPool(request, workspace, 'Refresh customers', [{ email: 'a@example.test', segment: 'retail' }])
  await seedDataScript(request, workspace, 'Data_links', pool)
  const review = await openDataStep(page, workspace, 'Data_links', 'Data links scenario')
  const orders = review.locator('.scenario-data-row').filter({ hasText: 'orders' }).first()
  await orders.locator('summary').first().click()
  await orders.getByRole('button', { name: 'Edit in script editor: orders in Data_links', exact: true }).click()
  await expect(page.getByRole('region', { name: 'Review scenario script', exact: true })).toBeVisible()
  await expect(page.getByRole('tab', { name: 'Data and parameters', exact: true })).toHaveAttribute('aria-selected', 'true')
  await page.getByRole('button', { name: 'Return to scenario builder', exact: true }).first().click()
  await expect(review).toBeVisible()
  const customers = review.locator('.scenario-data-row').filter({ hasText: 'customers' }).first()
  await expect(customers.locator('summary').first()).toContainText('1 row')
  await customers.locator('summary').first().click()
  await customers.getByRole('button', { name: 'Edit in Test data: customers', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toBeVisible()
  await json(await request.post(`/api/v1/data-pools/${pool}/rows`, { data: { data: { email: 'b@example.test', segment: 'business' } } }))
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  await expect(customers.locator('summary').first()).toContainText('2 rows')
})

test('pool rows search and sort on the server; file rows on the client', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const pool = await seedPool(request, workspace, 'Sortable customers', [
    { email: 'carol@example.test', segment: 'retail' },
    { email: 'alice@example.test', segment: 'business' },
    { email: 'bob@example.test', segment: 'retail' },
  ])
  await seedDataScript(request, workspace, 'Data_rows', pool)
  const review = await openDataStep(page, workspace, 'Data_rows', 'Data rows scenario')
  const customers = review.locator('.scenario-data-row').filter({ hasText: 'customers' }).first()
  await customers.locator('summary').first().click()
  await customers.locator('.scenario-data-rows > summary').click()
  const grid = customers.getByRole('table', { name: 'Rows of customers' })
  await expect(grid).toContainText('carol@example.test')
  const searched = page.waitForRequest(request => request.url().includes(`/api/v1/data-pools/${pool}`) && new URL(request.url()).searchParams.get('search') === 'retail')
  await customers.getByLabel('Search rows of customers', { exact: true }).fill('retail')
  await searched
  await expect(customers).toContainText('Showing 2 of 2 matching rows (3 in the data pool).')
  await customers.getByLabel('Search rows of customers', { exact: true }).fill('')
  const sorted = page.waitForRequest(request => request.url().includes(`/api/v1/data-pools/${pool}`) && new URL(request.url()).searchParams.get('sort') === 'email')
  await grid.getByRole('button', { name: 'Sort email ascending', exact: true }).click()
  await sorted
  await expect(grid.locator('tbody tr').first()).toContainText('alice@example.test')

  const orders = review.locator('.scenario-data-row').filter({ hasText: 'orders' }).first()
  await orders.locator('summary').first().click()
  await orders.locator('.scenario-data-rows > summary').click()
  let poolReads = 0
  page.on('request', request => { if (request.url().includes('/api/v1/data-pools/')) poolReads += 1 })
  await orders.getByLabel('Search rows of orders', { exact: true }).fill('beta')
  await expect(orders.getByRole('table', { name: 'Rows of orders' }).locator('tbody tr')).toHaveCount(1)
  expect(poolReads).toBe(0)
})

test('rows stay closed until opened, and broken data blocks only launching', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const pool = await seedPool(request, workspace, 'Private customers', [{ email: 'pool-secret@example.test', segment: 'retail' }])
  // A link whose data pool is not chosen: the run cannot start until it is.
  await seedDataScript(request, workspace, 'Data_privacy', pool, [{ name: 'gone', type: 'data_pool', pool_name: 'Gone pool' }])
  const review = await openDataStep(page, workspace, 'Data_privacy', 'Data privacy scenario')
  await expect(review).not.toContainText('file-secret-sku')
  await expect(review).not.toContainText('pool-secret@example.test')

  const steps = page.locator('[aria-label="Scenario builder steps"]')
  await steps.getByRole('button', { name: /^Review/ }).click()
  const blockers = page.locator('#scenario-review-blockers')
  await expect(blockers).toContainText('"gone"')
  await expect(page.getByRole('button', { name: 'Save and configure run', exact: true })).toBeDisabled()
  await expect(blockers.getByRole('button', { name: 'Fix in script editor', exact: true }).first()).toBeVisible()

})

test('a stored version 3 draft with scenario bindings resumes without them and saves none', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const pool = await seedPool(request, workspace, 'Draft customers', [])
  const script = await seedDataScript(request, workspace, 'Data_draft', pool)
  await page.goto(`/#/tests?view=library&${scopeQuery(workspace)}`)
  await page.reload()
  // A version 3 browser checkpoint that still carries scenario bindings
  // resumes as version 4 without them, and the save sends none.
  await page.evaluate(({ project, scriptId, poolId }) => {
    localStorage.setItem(`apexload.scenario.authoring.v1.${encodeURIComponent(project)}`, JSON.stringify({
      version: 3, projectId: project, savedAt: new Date().toISOString(), editingId: null, editingUpdatedAt: '',
      source: 'shape', startChoice: '', shapeId: '', templateId: '', cloneId: '', step: 'review', visited: 4,
      form: { name: 'Resumed without bindings', duration: '1m', start_delay: '', scenario_mode: 'vuser_driven', script_shakeout: false, resource_baseline: false,
        groups: [{ name: 'Load', script_id: scriptId, vusers: 1, ramp_up: '', ramp_down: '', initialization: 'at_runtime', stages: [] }],
        data_pools: [{ pool_id: poolId, alias: 'customers', access_mode: 'read_only', selection_strategy: 'sequential' }] },
    }))
  }, { project: workspace.projectId, scriptId: script, poolId: pool })
  await page.reload()
  await page.getByRole('region', { name: 'Unsaved work in this browser' }).getByRole('button', { name: 'Resume draft', exact: true }).click()
  const saved = page.waitForRequest(candidate => {
    const path = new URL(candidate.url()).pathname
    return candidate.method() === 'POST' && (path === '/api/v1/scenarios' || /^\/api\/v1\/projects\/[^/]+\/scenario-drafts$/.test(path))
  })
  await page.getByRole('button', { name: 'Save scenario', exact: true }).click()
  const body = (await saved).postDataJSON() as Record<string, unknown>
  expect(JSON.stringify(body)).not.toContain('data_pools')
})

test('live run counts keep values private until preview and clear them after disconnect', async ({ page, trackRun }, testInfo) => {
 if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
 const request = page.context().request
 const workspace = await createWorkspace(request)
 const script = idOf(await json(await request.post('/api/v1/scripts', { data: {
  project_id: workspace.projectId,
  script: { name: 'Live table runtime', version: '1.0.0', protocol: 'http', config: { base_url: 'http://127.0.0.1:1', pacing: { type: 'fixed_interval', interval_ms: 500 } },
   init: [{ name: 'Publish work', type: 'live_table', params: { alias: 'work', operation: 'push', values: { id: 'runtime-row', email: 'preview-only@example.test' } } }],
   actions: [{ name: 'Inspect work', type: 'live_table', params: { alias: 'work', operation: 'read', position: 1, result_prefix: 'work_result' } }],
  },
 } })))
 const id = idOf(await json(await request.post('/api/v1/tests', { data: {
  project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId,
  name: 'Live table privacy run', duration: '2m', groups: [{ name: 'Worker', script_id: script, vusers: 1 }],
  data_pools: [{ alias: 'work', access_mode: 'live', selection_strategy: 'manual', live_options: { seed_policy: 'empty', columns: ['id', 'email'], durability: 'memory', end_mode: 'discard' } }],
 } }))); trackRun(id)
 await json(await request.post(`/api/v1/tests/${id}/start`))
 const notifications: Record<string, unknown>[] = []
 page.on('websocket', socket => {
  if (new URL(socket.url()).pathname !== `/api/v1/tests/${id}/stream`) return
  socket.on('framereceived', frame => {
   try { const message = JSON.parse(String(frame.payload)); if (message.type === 'live_tables_changed') notifications.push(message) } catch { /* Other transport frames are not table hints. */ }
  })
 })
 await page.addInitScript(() => {
  const sockets: WebSocket[] = []
  Object.defineProperty(window, '__apexLiveTableTestSockets', { value: sockets })
  const BrowserWebSocket = window.WebSocket
  window.WebSocket = class extends BrowserWebSocket {
   constructor(url: string | URL, protocols?: string | string[]) { super(url, protocols); sockets.push(this) }
  }
 })
 await page.goto(`/#/command-center/${id}?tab=live-tables&${scopeQuery(workspace)}`)
 // Local-auth login loads the project list before this API-seeded workspace exists.
 await page.reload()
 const panel = page.getByRole('region', { name: 'Live data tables', exact: true })
 await expect(panel.getByRole('heading', { name: 'work', exact: true })).toBeVisible()
 await expect(panel).toContainText('Revision 1', { timeout: 30_000 })
 await expect(panel).toContainText('Live updates connected.')
 await expect(panel.locator('time')).toHaveAttribute('datetime', /^\d{4}-\d{2}-\d{2}T/)
 await expect.poll(() => notifications.length).toBeGreaterThan(0)
 for (const message of notifications) {
  expect(Object.keys(message).sort()).toEqual(['event_index', 'test_id', 'timestamp', 'type'])
  expect(message.test_id).toBe(id)
 }
 await expect(panel).not.toContainText('preview-only@example.test')
 await expect(panel.getByRole('table')).toHaveCount(0)
 await panel.getByRole('button', { name: 'Preview up to 100 rows', exact: true }).click()
 await expect(panel.getByRole('table', { name: 'Live rows for work' })).toContainText('preview-only@example.test')
 await page.setViewportSize({ width: 1280, height: 1000 })
 await panel.getByRole('table', { name: 'Live rows for work' }).scrollIntoViewIfNeeded()
 await expect(panel.getByRole('table', { name: 'Live rows for work' })).toBeInViewport()
 await page.screenshot({ path: testInfo.outputPath('live-table-run-desktop.png'), fullPage: true })
 const download = page.waitForEvent('download')
 await panel.getByRole('button', { name: 'Export table', exact: true }).click()
 const exported = await download
 expect(await exported.failure()).toBeNull()
 const exportPath = testInfo.outputPath('live-table-export.json')
 await exported.saveAs(exportPath)
 expect(JSON.parse(await readFile(exportPath, 'utf8'))).toMatchObject({ format: 'apexload-live-table-v1', revision: 1, columns: ['id', 'email'], rows: [{ values: { id: 'runtime-row', email: 'preview-only@example.test' } }] })
 const closed = await page.evaluate(runId => {
  const sockets = (window as Window & { __apexLiveTableTestSockets?: WebSocket[] }).__apexLiveTableTestSockets || []
  let count = 0
  for (const socket of sockets) {
   if (socket.readyState === WebSocket.OPEN && new URL(socket.url).pathname === `/api/v1/tests/${runId}/stream`) { socket.close(); count++ }
  }
  return count
 }, id)
 expect(closed).toBeGreaterThan(0)
 await expect(panel).toContainText('Reconnecting live updates.')
 await expect(panel).not.toContainText('preview-only@example.test')
 await expect(panel).toContainText('Live updates connected.', { timeout: 15_000 })
 await expect(panel.getByRole('table')).toHaveCount(0)
 await page.evaluate(() => window.dispatchEvent(new Event('offline')))
 await expect(panel).not.toContainText('preview-only@example.test')
 await expect(panel).toContainText('Offline.')
 await page.evaluate(() => window.dispatchEvent(new Event('online')))
 await expect(panel.getByRole('heading', { name: 'work', exact: true })).toBeVisible()
 await expect(panel.getByRole('table')).toHaveCount(0)
 await page.setViewportSize({ width: 600, height: 900 })
 expect(await panel.evaluate(element => element.getBoundingClientRect().right)).toBeLessThanOrEqual(600)
 await panel.getByRole('button', { name: 'Preview up to 100 rows', exact: true }).scrollIntoViewIfNeeded()
 await expect(panel.getByRole('button', { name: 'Preview up to 100 rows', exact: true })).toBeInViewport()
 await page.screenshot({ path: testInfo.outputPath('live-table-run-narrow.png'), fullPage: true })
 await json(await request.post(`/api/v1/tests/${id}/abort`))
 await expect.poll(async () => (await json(await request.get(`/api/v1/tests/${id}`))).status).toBe('ABORTED')
 await page.goto(`/#/report/${id}?section=setup&${scopeQuery(workspace)}`)
 const retained = page.getByRole('region', { name: 'Live data tables', exact: true })
 await expect(retained.getByRole('heading', { name: 'work', exact: true })).toBeVisible()
 await expect(retained).toContainText('Closed')
 await expect(retained).toContainText('Finalization: complete.')
 await expect(retained).not.toContainText('preview-only@example.test')
})
