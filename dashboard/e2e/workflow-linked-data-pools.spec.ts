import { test, expect, editScenarioFromRow, idOf, json, login, mutation } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

// A script can link a project data pool as a dataset: the editor links it, shows
// where its rows come from, Test data lists the script, and a scenario shows the
// link as the script's own data.
test('a script links a data pool for a name it reads, and Test data and the scenario both show the link', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const pool = idOf(await json(await request.post('/api/v1/data-pools', { data: { project_id: workspace.projectId, name: 'Customer accounts', columns: ['customer_id', 'tier'] } })))
  for (const id of ['C-100', 'C-200']) {
    await json(await request.post(`/api/v1/data-pools/${pool}/rows`, { data: { data: { customer_id: id, tier: 'gold' } } }))
  }
  const scriptId = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
    name: 'Linked customers', version: '1.0', protocol: 'http', config: { base_url: 'http://127.0.0.1:1' },
    actions: [{ name: 'Open account', type: 'request', method: 'GET', target: '/accounts/{{data.customers.customer_id}}' }],
  } } })))
  await page.setViewportSize({ width: 1440, height: 1100 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
  await page.reload()

  // The script reads customers but holds no dataset by that name: link one for it.
  await page.getByRole('tab', { name: 'Data and parameters', exact: true }).click()
  await page.getByRole('navigation', { name: 'Shared data selection' }).getByRole('button').first().click()
  await page.getByRole('region', { name: 'Shared data the script reads' }).getByRole('button', { name: 'Link a data pool', exact: true }).click()
  const link = page.getByRole('dialog', { name: 'Link a data pool for customers' })
  await expect(link).toContainText('Has every column this script reads')
  await link.getByRole('radio', { name: /Customer accounts/ }).check()
  await link.getByRole('button', { name: 'Link data pool', exact: true }).click()
  await expect(link).toBeHidden()

  // The dataset now shows where its rows come from.
  const dataset = page.getByRole('region', { name: 'Dataset customers' })
  await expect(dataset).toContainText('Linked data pool')
  await expect(dataset).toContainText('Rows come from the project data pool Customer accounts · 2 stored rows')
  await expect(dataset.getByRole('table', { name: 'First rows of the data pool Customer accounts' })).toContainText('C-100')
  // A link holds no rows of its own, and that is not a problem with the script.
  await expect(page.locator('.topbar-meta-chip').filter({ hasText: /^\s*[1-9]\d* issues?\s*$/ })).toHaveCount(0)

  const saved = mutation(page, 'PUT', `/api/v1/scripts/${scriptId}`)
  await page.getByRole('button', { name: 'Save script', exact: true }).click()
  expect((await saved).ok()).toBe(true)
  const stored = (await json(await request.get(`/api/v1/scripts/${scriptId}`))) as { script: { data_sources: Array<Record<string, unknown>> } }
  expect(stored.script.data_sources).toEqual([expect.objectContaining({ name: 'customers', type: 'data_pool', pool_id: pool, pool_name: 'Customer accounts', columns: ['customer_id', 'tier'] })])

  // Test data lists the script and refuses a delete that would break it.
  await page.goto(`/#/shared-assets?section=test-data&resourceId=${pool}&${scopeQuery(workspace)}`)
  const row = page.locator('.settings-release-row').filter({ hasText: 'Customer accounts' })
  await expect(row).toContainText('Used by 1 script')
  const linkedBy = page.locator('.settings-manager-summary .shared-asset-used-by').filter({ hasText: 'Linked by' })
  await expect(linkedBy.getByRole('link', { name: 'Linked customers', exact: true })).toBeVisible()
  await expect(linkedBy).toContainText('(as customers)')
  await row.getByRole('button', { name: 'Delete Customer accounts', exact: true }).click()
  const deleting = page.getByRole('dialog', { name: 'Delete data pool' })
  await expect(deleting).toContainText('cannot be deleted while scripts link it')
  await expect(deleting.getByRole('button', { name: 'Delete data pool', exact: true })).toBeDisabled()
  await deleting.getByRole('button', { name: 'Cancel', exact: true }).click()

  // Another data pool a scenario can bind in the link's place.
  const other = idOf(await json(await request.post('/api/v1/data-pools', { data: { project_id: workspace.projectId, name: 'Other accounts', columns: ['customer_id', 'tier'] } })))
  await json(await request.post(`/api/v1/data-pools/${other}/rows`, { data: { data: { customer_id: 'C-900', tier: 'silver' } } }))

  // A scenario that runs the script shows the link as the script's own data.
  await json(await request.post('/api/v1/scenarios', { data: { project_id: workspace.projectId, name: 'Linked customers run', duration: '1m', groups: [{ name: 'Accounts', script_id: scriptId, vusers: 1 }] } }))
  await page.goto(`/#/tests?view=library&${scopeQuery(workspace)}`)
  await page.reload()
  await editScenarioFromRow(page.locator('.scenario-library-table').getByRole('row').filter({ hasText: 'Linked customers run' }), 'Linked customers run')
  await page.getByLabel('Scenario builder steps').getByRole('button', { name: /^Data/ }).click()
  const needs = page.getByRole('region', { name: 'Inputs' })
  await expect(needs).toContainText('From the script: data pool · Customer accounts')
  await expect(needs.getByRole('button', { name: 'Override customers', exact: true })).toBeVisible()
  await expect(needs).not.toContainText('Overrides script data')

  // Overriding the link with another data pool says it replaces the script's data pool.
  await needs.getByRole('button', { name: 'Override customers', exact: true }).click()
  await page.getByRole('combobox', { name: 'Data pool', exact: true }).selectOption(other)
  const customersRow = needs.getByRole('row').filter({ has: page.locator('td[data-label="Alias"] code', { hasText: /^customers$/ }) })
  await expect(customersRow).toContainText("Overrides the script's data pool")
  await expect(customersRow).not.toContainText('Overrides script data')
  await expect(customersRow).toContainText('Data pool · Other accounts')
})

test('a data pool is linked as a new dataset from the Datasets list', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  idOf(await json(await request.post('/api/v1/data-pools', { data: { project_id: workspace.projectId, name: 'Order numbers', columns: ['order_id'] } })))
  const scriptId = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
    name: 'New linked dataset', version: '1.0', protocol: 'http', config: { base_url: 'http://127.0.0.1:1' },
    actions: [{ name: 'Home', type: 'request', method: 'GET', target: '/' }],
  } } })))
  await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
  await page.reload()
  await page.getByRole('tab', { name: 'Data and parameters', exact: true }).click()
  await page.getByRole('button', { name: 'Link a data pool', exact: true }).first().click()
  const link = page.getByRole('dialog', { name: 'Link a data pool' })
  await link.getByRole('radio', { name: /Order numbers/ }).check()
  await expect(link.getByLabel('Dataset name')).toHaveValue('order_numbers')
  await link.getByRole('button', { name: 'Link data pool', exact: true }).click()
  await expect(page.getByRole('region', { name: 'Dataset order_numbers' })).toContainText('The data pool Order numbers has no active rows.')
})
