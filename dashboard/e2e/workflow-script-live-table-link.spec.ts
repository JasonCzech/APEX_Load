import { test, expect, expectDebugOutcome, idOf, json, login, mutation } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

// A script links a live table for the name its table steps use. Debug replays an
// isolated copy sampled from the seed data pool, and a run provisions the table
// from the script's declaration with no binding of its own.
test('a script links a live table, Debug replays a sampled copy and a run provisions it', async ({ page, trackRun }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const pool = idOf(await json(await request.post('/api/v1/data-pools', { data: { project_id: workspace.projectId, name: 'Work queue seed', columns: ['order_id', 'status'] } })))
  for (const id of ['A-001', 'A-002']) {
    await json(await request.post(`/api/v1/data-pools/${pool}/rows`, { data: { data: { order_id: id, status: 'new' } } }))
  }
  const scriptId = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
    name: 'Order worker', version: '1.0', protocol: 'http', config: { base_url: 'http://127.0.0.1:1', pacing: { type: 'fixed_interval', interval_ms: 500 } },
    actions: [{ name: 'Read order', type: 'live_table', params: { alias: 'orders', operation: 'read', position: 1, result_prefix: 'taken' } }],
  } } })))
  await page.setViewportSize({ width: 1440, height: 1100 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
  await page.reload()

  // Table steps use orders: the script offers a live table for it, not a data pool.
  await page.getByRole('tab', { name: 'Data and parameters', exact: true }).click()
  await page.getByRole('navigation', { name: 'Run-time data selection' }).getByRole('button').first().click()
  const supplied = page.getByRole('region', { name: 'Data supplied at run time' })
  await expect(supplied.getByRole('button', { name: 'Link a data pool', exact: true })).toHaveCount(0)
  await supplied.getByRole('button', { name: 'Link a live table', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Link a live table' })
  await expect(dialog.getByRole('textbox', { name: 'Data name' })).toHaveValue('orders')
  await expect(dialog.getByRole('combobox', { name: 'Starting data', exact: true })).not.toContainText('Original seed from a prior run')
  await dialog.getByRole('combobox', { name: 'Starting data pool (optional)' }).selectOption({ label: 'Work queue seed' })
  await dialog.getByRole('button', { name: 'Link live table', exact: true }).click()
  await expect(dialog).toBeHidden()
  await expect(page.getByText('Linked orders to a live table. Save the script to keep the link.')).toBeVisible()

  const dataset = page.getByRole('region', { name: 'Live table orders' })
  await expect(dataset).toContainText('Live table for each run, seeded from Work queue seed')
  const saved = mutation(page, 'PUT', `/api/v1/scripts/${scriptId}`)
  await page.getByRole('button', { name: 'Save script', exact: true }).click()
  expect((await saved).ok()).toBe(true)
  const stored = (await json(await request.get(`/api/v1/scripts/${scriptId}`))) as { script: { data_sources: Array<Record<string, unknown>> } }
  expect(stored.script.data_sources).toEqual([expect.objectContaining({ name: 'orders', type: 'live_table', pool_id: pool, pool_name: 'Work queue seed', live_table: {} })])
  // A seeded table takes the pool's columns when the run starts; none are frozen into the script.
  expect(stored.script.data_sources[0]).not.toHaveProperty('columns')

  // Debug shows the link without edits and derives the isolated table itself.
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  await page.getByRole('tab', { name: 'Data and parameters', exact: true }).click()
  const debugDataset = page.getByRole('region', { name: 'Live table orders' })
  await expect(debugDataset).toBeVisible()
  await expect(debugDataset.getByRole('button', { name: 'Change table…', exact: true })).toHaveCount(0)
  await expect(debugDataset.getByRole('button', { name: 'Remove link', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Link a live table…', exact: true })).toHaveCount(0)
  await page.getByRole('button', { name: /^Debug options/ }).click()
  const options = page.getByRole('region', { name: 'Debug options' })
  await expect(options).toContainText('Derived from the script: orders')
  await options.getByRole('button', { name: 'Done', exact: true }).click()

  const response = page.waitForResponse(res => res.request().method() === 'POST' && new URL(res.url()).pathname === `/api/v1/scripts/${scriptId}/debug/sessions`)
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  const started = await response
  expect(started.ok(), await started.text()).toBe(true)
  expect(started.request().postDataJSON().live_table_seeds ?? []).toEqual([])
  const sessionId = (await started.json()).replay_session_id as string
  await expect.poll(async () => json(await request.get(`/api/v1/replay/sessions/${sessionId}`))).toMatchObject({ session: { status: 'completed' } })
  const session = (await json(await request.get(`/api/v1/replay/sessions/${sessionId}`))).session
  expect(session).toMatchObject({ report: { final_variables: { 'taken.values.order_id': 'A-001' } } })
  await expectDebugOutcome(page, 'passed')

  // A run with no binding of its own provisions the table the script declared.
  const runId = idOf(await json(await request.post('/api/v1/tests', { data: {
    project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId,
    name: 'Script live table run', duration: '2m', groups: [{ name: 'Workers', script_id: scriptId, vusers: 1 }],
  } }))); trackRun(runId)
  const run = (await json(await request.get(`/api/v1/tests/${runId}`))) as { groups: Array<{ declared_live_tables?: unknown }>; data_pools?: unknown }
  expect(run.groups[0].declared_live_tables).toEqual([expect.objectContaining({ alias: 'orders', scope: 'run', pool_id: pool })])
  expect(run.data_pools).toEqual([expect.objectContaining({ alias: 'orders', access_mode: 'live', pool_id: pool })])
  await json(await request.post(`/api/v1/tests/${runId}/start`))
  await page.goto(`/#/command-center/${runId}?tab=live-tables&${scopeQuery(workspace)}`)
  await page.reload()
  const panel = page.getByRole('region', { name: 'Live data tables', exact: true })
  await expect(panel.getByRole('heading', { name: 'orders', exact: true })).toBeVisible({ timeout: 30_000 })
  // Connecting replaces the preview component and clears disclosed rows.
  await expect(panel).toContainText('Live updates connected.')
  await panel.getByRole('button', { name: 'Preview up to 100 rows', exact: true }).click()
  await expect(panel.getByRole('table', { name: 'Live rows for orders' })).toContainText('A-002')
})
