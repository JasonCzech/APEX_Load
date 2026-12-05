import { test, expect, expectDebugOutcome, idOf, json, login, mutation, openInspectorTab } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

test('a linked lease workflow is inserted, replayed against sandbox rows and bound in a scenario without JSON', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  // The script starts with one producer step; everything after it is authored in the editor.
  const scriptId = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
    name: 'Shared data authoring', version: '1.0', protocol: 'http', config: { base_url: 'http://127.0.0.1:1' },
    actions: [{ name: 'Publish a job', type: 'live_table', params: { alias: 'jobs', operation: 'push', values: { id: 'job-{{fn.uuid}}' }, result_prefix: 'published' } }],
  } } })))
  await page.setViewportSize({ width: 1440, height: 1100 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
  await page.reload()

  await page.getByRole('button', { name: '+ Add Action', exact: true }).click()
  const insert = page.getByRole('dialog', { name: 'Insert action or block' })
  await insert.getByLabel('Action type', { exact: true }).selectOption('template:lease_ack')
  await expect(insert.locator('input[name="alias"]')).toHaveValue('jobs')
  await expect(insert).toContainText('Your own steps go before “Acknowledge the leased row”.')
  await insert.getByRole('button', { name: 'Insert 3 steps', exact: true }).click()
  await expect(page.getByRole('treeitem', { name: 'Acknowledge the leased row' })).toHaveAttribute('aria-selected', 'true')
  const saved = mutation(page, 'PUT', `/api/v1/scripts/${scriptId}`)
  await page.getByRole('button', { name: 'Save script', exact: true }).click()
  expect((await saved).ok()).toBe(true)
  const stored = (await json(await request.get(`/api/v1/scripts/${scriptId}`))) as { script: { actions: Array<{ name: string }> } }
  expect(stored.script.actions.map(action => action.name)).toEqual(['Publish a job', 'Lease a row from jobs', 'When a row was leased'])
  expect(stored.script.actions[2]).toMatchObject({ control: { condition: { left: '{{var.leased.status}}', op: 'eq', right: 'ok' }, steps: [{ params: { operation: 'ack', lease_ref: 'leased' } }] } })

  await page.getByRole('tab', { name: 'Data and parameters', exact: true }).click()
  await page.getByRole('navigation', { name: 'Run-time data selection' }).getByRole('button').first().click()
  const data = page.getByRole('region', { name: 'Data supplied at run time' })
  await expect(data).toContainText('Link a data pool or a live table for this name here, or let a plan entry or run supply it.')

  // Debug against sandbox rows made from the script, with no JSON.
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  await page.getByRole('button', { name: /^Debug options/ }).click()
  const options = page.getByRole('region', { name: 'Debug options' })
  await options.getByRole('button', { name: 'Create tables from this script', exact: true }).click()
  await expect(options.getByRole('region', { name: 'Sandbox table jobs' })).toBeVisible()
  const newRow = options.getByLabel('id, new row', { exact: true })
  await newRow.fill('seeded-job')
  await newRow.press('Enter')
  await expect(options.getByLabel('id, row 1', { exact: true })).toHaveValue('seeded-job')
  await options.getByRole('button', { name: 'Done', exact: true }).click()
  const started = page.waitForResponse(res => res.request().method() === 'POST' && new URL(res.url()).pathname === `/api/v1/scripts/${scriptId}/debug/sessions`)
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  const session = await started
  expect(session.ok(), await session.text()).toBe(true)
  expect(session.request().postDataJSON().live_table_seeds).toEqual([{ alias: 'jobs', profile: 'native_queue', columns: ['id'], rows: [{ values: { id: 'seeded-job' } }] }])
  await expectDebugOutcome(page, 'passed')
  const rail = page.getByRole('complementary', { name: 'Actions', exact: true })
  await rail.getByRole('treeitem', { name: 'Lease a row from jobs' }).click()
  // A live-table step's result is on the inspector's Correlation tab.
  const correlation = await openInspectorTab(page, 'Correlation')
  const result = correlation.locator('.live-table-step-result').first()
  await expect(result).toContainText('saved as leased')
  await expect(result.getByRole('table', { name: 'Row for Lease a row from jobs' })).toContainText('seeded-job')

  // Link the alias in the script: a live table for this run, starting from a
  // pool. The scenario's Data step lists it, read-only.
  const pool = idOf(await json(await request.post('/api/v1/data-pools', { data: { project_id: workspace.projectId, name: 'Job seed', schema: { id: 'string' }, columns: ['id'] } })))
  await json(await request.post(`/api/v1/data-pools/${pool}/rows`, { data: { data: { id: 'pool-job' } } }))
  const current = (await json(await request.get(`/api/v1/scripts/${scriptId}`))) as unknown as { script: Record<string, unknown> & { data_sources?: unknown[] } }
  await json(await request.put(`/api/v1/scripts/${scriptId}`, { data: { script: {
    ...current.script,
    data_sources: [...(current.script.data_sources || []), { name: 'jobs', type: 'live_table', pool_id: pool, live_table: { scope: 'run', selection: 'lease' } }],
  } } }))
  const scenario = idOf(await json(await request.post('/api/v1/scenarios', { data: { project_id: workspace.projectId, name: 'Shared data authoring run', duration: '1m', groups: [{ name: 'Workers', script_id: scriptId, vusers: 1 }] } })))
  await page.goto(`/#/tests?view=builder&scenarioId=${scenario}&step=data&${scopeQuery(workspace)}`)
  await page.reload()
  const review = page.getByRole('region', { name: 'Test data review', exact: true })
  const jobs = review.locator('.scenario-data-row').filter({ hasText: 'jobs' }).first()
  await expect(jobs.locator('summary').first()).toContainText('Live table for this run')
  await expect(jobs.locator('summary').first()).toContainText('seeded from Job seed')
  await expect(page.getByRole('radio', { name: /^Live table for this run/ })).toHaveCount(0)
})
