import { randomUUID } from 'node:crypto'
import { readFile } from 'node:fs/promises'
import { test, expect, json, login, idOf, mutation } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'
import type { ProjectLiveTableView } from '../src/types/projectLiveTables'

// These workflows use a real durable controller. The local harness and CI must
// provide an isolated wrapping key; no project data or production table is used.
test('project table operator reconciles conflicts and lost responses before governing its lifecycle', async ({ page }, testInfo) => {
  test.setTimeout(120000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const collection = `/api/v1/projects/${workspace.projectId}/live-tables`
  // The old Live tables address still opens Test data, filtered to live tables.
  await page.goto(`/#/shared-assets?section=live-tables&${scopeQuery(workspace)}`)
  await page.reload()
  await expect(page).toHaveURL(/#\/shared-assets\?section=test-data&kind=live/)
  await expect(page.getByRole('group', { name: 'Show' }).getByRole('button', { name: 'Live', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await page.getByRole('button', { name: 'New', exact: true }).click()
  await page.getByRole('group', { name: 'Kind of test data' }).getByRole('button', { name: 'Live table', exact: true }).click()
  const create = page.getByRole('group', { name: 'Starting definition' })
  await create.getByLabel('Name', { exact: true }).fill('Project work')
  await create.getByLabel('Columns', { exact: true }).fill('id,note')
  const created = mutation(page, 'POST', collection)
  await create.getByRole('button', { name: 'Create table', exact: true }).click()
  const table = await json(await created) as unknown as ProjectLiveTableView
  const path = `${collection}/${table.id}`
  const detail = page.getByRole('region', { name: 'Project live table details' })
  await expect(detail.getByRole('heading', { name: 'Project work', exact: true })).toBeVisible()
  await detail.getByLabel('Include id', { exact: true }).check()
  await detail.getByLabel('Value for id', { exact: true }).fill('original')
  const appended = mutation(page, 'POST', `${path}/mutations`)
  await detail.getByRole('button', { name: 'Append row', exact: true }).click()
  const appendResult = await json(await appended)
  await expect(detail).toContainText(`Data revision ${(appendResult.result as { revision: string }).revision}`)
  await expect(detail).toContainText('Command completed')
  await expect(detail.getByRole('table', { name: 'Project live table rows' })).toHaveCount(0)
  await detail.getByRole('button', { name: 'Preview up to 100 rows', exact: true }).click()
  const rows = detail.getByRole('table', { name: 'Project live table rows' })
  await expect(rows).toContainText('original')
  await expect(rows).toContainText('absent')
  await rows.getByRole('button', { name: 'Edit row 1', exact: true }).click()
  await detail.getByLabel('Value for id', { exact: true }).fill('my reviewed edit')
  const current = await json(await request.get(path)) as unknown as ProjectLiveTableView
  // A second operator commits after our deliberate preview. The draft must
  // keep its reviewed revision even when the metadata poll sees the new one.
  const concurrentResult = await json(await request.post(`${path}/mutations`, { data: { idempotency_key: randomUUID(), issued_at: new Date().toISOString(), expected_instance_id: current.instance_id, expected_revision: current.stats!.revision, operation: 'append', values: { id: 'concurrent' } } }))
  const conflict = mutation(page, 'POST', `${path}/mutations`)
  await detail.getByRole('button', { name: 'Apply row change', exact: true }).click()
  const conflictResponse = await conflict
  expect(conflictResponse.status()).toBe(409)
  await expect(detail.getByLabel('Value for id', { exact: true })).toHaveValue('my reviewed edit')
  await expect(detail.getByRole('alert')).toContainText('draft is preserved')
  await expect(detail).toContainText(`Data revision ${(concurrentResult.result as { revision: string }).revision}`)
  await detail.getByRole('button', { name: 'Preview up to 100 rows', exact: true }).click()
  await detail.getByRole('button', { name: 'Use reviewed row version and keep my draft', exact: true }).click()
  const edited = mutation(page, 'POST', `${path}/mutations`)
  await detail.getByRole('button', { name: 'Apply row change', exact: true }).click()
  const editResult = await json(await edited)
  await expect(detail).toContainText(`Data revision ${(editResult.result as { revision: string }).revision}`)
  await expect(detail.getByRole('button', { name: 'Append row', exact: true })).toBeVisible()

  // Drop only the response after the server commits. A retry must use the exact
  // original key, timestamp and payload and recover its outcome without adding.
  const commands: unknown[] = []
  let lostResponse = true
  await page.route(`**${path}/mutations`, async route => {
    commands.push(route.request().postDataJSON())
    if (lostResponse) {
      lostResponse = false
      const response = await route.fetch()
      expect(response.ok(), await response.text()).toBeTruthy()
      await route.abort('failed')
    } else await route.continue()
  })
  await detail.getByLabel('Include id', { exact: true }).check()
  await detail.getByLabel('Value for id', { exact: true }).fill('once only')
  await detail.getByRole('button', { name: 'Append row', exact: true }).click()
  await expect(detail.getByRole('button', { name: 'Retry same command', exact: true })).toBeVisible()
  await expect(detail.getByRole('button', { name: 'Append row', exact: true })).toBeDisabled()
  const recovered = mutation(page, 'POST', `${path}/mutations`)
  await detail.getByRole('button', { name: 'Retry same command', exact: true }).click()
  const recoveredResult = await json(await recovered)
  await expect(detail).toContainText(`Data revision ${(recoveredResult.result as { revision: string }).revision}`)
  await expect(detail).toContainText('Original outcome recovered')
  expect(commands).toHaveLength(2)
  expect(commands[1]).toEqual(commands[0])
  await page.unroute(`**${path}/mutations`)
  await detail.getByRole('button', { name: 'Preview up to 100 rows', exact: true }).click()
  await expect(rows.getByRole('row')).toHaveCount(4)
  await expect(rows).toContainText('my reviewed edit')
  await expect(rows.getByRole('cell', { name: 'once only', exact: true })).toHaveCount(1)
  const download = page.waitForEvent('download')
  await detail.getByRole('button', { name: 'Export table', exact: true }).click()
  const exportPath = await (await download).path()
  expect(exportPath).toBeTruthy()
  expect(await readFile(exportPath!, 'utf8')).toContain('once only')
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.screenshot({ path: testInfo.outputPath('project-live-table-desktop.png'), fullPage: true })
  await page.setViewportSize({ width: 600, height: 900 })
  expect(await detail.evaluate(element => element.getBoundingClientRect().right)).toBeLessThanOrEqual(600)
  await page.screenshot({ path: testInfo.outputPath('project-live-table-narrow.png'), fullPage: true })
  await page.setViewportSize({ width: 1280, height: 900 })

  await detail.getByText('Table lifecycle', { exact: true }).click()
  const lifecycle = async (action: string) => {
    await detail.getByRole('combobox', { name: 'Action', exact: true }).selectOption(action)
    await detail.getByLabel('Reason', { exact: true }).fill(`Browser verification: ${action}`)
    await detail.getByLabel('I confirm this lifecycle change for Project work.').check()
    const changed = mutation(page, 'POST', `${path}/lifecycle`)
    await detail.getByRole('button', { name: 'Apply lifecycle change', exact: true }).click()
    const changedTable = await json(await changed)
    await expect(detail).toContainText(`Configuration revision ${changedTable.config_revision}`)
  }
  await lifecycle('quiesce')
  await expect(detail).toContainText('quiesced')
  await lifecycle('reset')
  await expect.poll(async () => (await json(await request.get(path))).instance_id).not.toBe(table.instance_id)
  await lifecycle('resume')
  await expect(detail).toContainText('· active ·')
  await lifecycle('quiesce')
  await expect(detail).toContainText('quiesced')
  await lifecycle('archive')
  await expect(detail).toContainText('archived')
  await detail.getByRole('button', { name: 'Preview up to 100 rows', exact: true }).click()
  await expect(detail).toContainText('of 0 rows')
})

test('a script links a project table and the scenario Data step lists it read-only', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const table = idOf(await json(await request.post(`/api/v1/projects/${workspace.projectId}/live-tables`, { data: { name: 'Project customers', profile: 'native_queue', columns: ['id'], limits: { max_rows: 10, max_bytes: 8192 } } })))
  const script = idOf(await json(await request.post('/api/v1/scripts', { data: {
    project_id: workspace.projectId,
    script: { name: 'Project link HTTP', version: '1.0.0', protocol: 'http', config: { base_url: 'http://127.0.0.1:1' },
      data_sources: [{ name: 'customers', type: 'live_table', live_table: { scope: 'project', project_table_id: table, selection: 'next' } }],
      actions: [{ name: 'orders', type: 'request', method: 'GET', target: '/orders/{{data.customers.id}}' }] },
  } })))
  // A scenario carries no binding of its own.
  const refused = await request.post('/api/v1/scenarios', { data: { project_id: workspace.projectId, name: 'Refused binding', duration: '1m', groups: [{ name: 'Load', script_id: script, vusers: 1 }], data_pools: [{ alias: 'customers', access_mode: 'live', scope: 'project', project_table_id: table, selection_strategy: 'manual' }] } })
  expect(refused.status()).toBe(400)
  expect(await refused.json()).toMatchObject({ code: 'scenario_data_bindings_retired' })
  const scenario = idOf(await json(await request.post('/api/v1/scenarios', { data: { project_id: workspace.projectId, name: 'Project link', duration: '1m', groups: [{ name: 'Load', script_id: script, vusers: 1 }] } })))
  await page.goto(`/#/tests?view=builder&scenarioId=${scenario}&step=data&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  const review = page.getByRole('region', { name: 'Test data review', exact: true })
  const row = review.locator('.scenario-data-row').filter({ hasText: 'customers' }).first()
  await expect(row.locator('summary').first()).toContainText('Project live table')
  await expect(row.locator('summary').first()).toContainText('Project customers')
  await expect(page.getByRole('radio', { name: /^Project live table/ })).toHaveCount(0)
})

test('native service declarations, literal JavaScript and distributed rendezvous survive canonical save and reopen', async ({ page }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const scriptId = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: { name: 'Native authoring', version: '1.0.0', protocol: 'http', config: { base_url: 'http://127.0.0.1:1' }, actions: [{ name: 'Native producer', type: 'native_javascript', params: { source: 'return {status: "ready"};', inputs: {}, result_prefix: 'produced', timeout_ms: 5000 } }, { name: 'Coordinate checkout', type: 'rendezvous', params: { scope: 'local' } }] } } })))
  const open = async () => { await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`); await page.reload() }
  await open()
  const workbench = page.getByRole('region', { name: 'Author center workbench' })
  await workbench.getByRole('tab', { name: 'Runtime settings', exact: true }).click()
  const services = page.getByRole('region', { name: 'Native script services' })
  // The section starts folded while the script declares no services.
  await services.getByText('Native script services', { exact: true }).click()
  await services.getByRole('button', { name: 'Add live-table declaration', exact: true }).click()
  await services.getByLabel('Alias', { exact: true }).fill('work')
  await services.getByLabel('push', { exact: true }).check()
  await services.getByText('Native Java examples', { exact: true }).click()
  await services.getByText('Conditional update', { exact: true }).click()
  await expect(services.getByLabel('Java conditional update example', { exact: true })).toHaveValue(/table\.update\(row\.id\(\), row\.version\(\),/)
  await workbench.getByRole('tab', { name: 'Action editor', exact: true }).click()

  await page.getByRole('navigation', { name: 'Script outline' }).getByRole('treeitem', { name: /Native producer/ }).click()
  const native = page.getByRole('region', { name: 'Native JavaScript settings' })
  const literal = "const result = apex.data.table('work').push({id: input.id});\nreturn {status: result.status, literal: '{{var.literal}}'};"
  await native.getByRole('textbox', { name: 'JavaScript source', exact: true }).fill(literal)
  await native.getByRole('textbox', { name: 'Inputs (JSON object)', exact: true }).fill('{"id":"{{var.id}}"}')
  await page.getByRole('navigation', { name: 'Script outline' }).getByRole('treeitem', { name: /Coordinate checkout/ }).click()
  const rendezvous = page.getByRole('region', { name: 'Rendezvous settings' })
  await rendezvous.getByRole('combobox', { name: 'Scope', exact: true }).selectOption('distributed_group')
  await rendezvous.getByLabel('Barrier key', { exact: true }).fill('checkout-ready')
  await rendezvous.getByRole('combobox', { name: 'Participants', exact: true }).selectOption('percent')
  await rendezvous.getByLabel('Participant percentage', { exact: true }).fill('80')
  await rendezvous.getByLabel('Maximum wait (ms)', { exact: true }).fill('25000')
  const saved = mutation(page, 'PUT', `/api/v1/scripts/${scriptId}`)
  await page.getByRole('button', { name: 'Save script', exact: true }).click()
  await json(await saved)
  const canonical = await json(await request.get(`/api/v1/scripts/${scriptId}`))
  expect(canonical).toMatchObject({ script: { config: { native_services: { live_tables: [{ alias: 'work', operations: ['push'] }] } }, actions: [{ params: { source: literal, inputs: { id: '{{var.id}}' } } }, { params: { scope: 'distributed_group', key: 'checkout-ready', percent: 80, timeout_ms: 25000, on_timeout: 'fail' } }] } })
  await open()
  await workbench.getByRole('tab', { name: 'Action editor', exact: true }).click()
  await page.getByRole('navigation', { name: 'Script outline' }).getByRole('treeitem', { name: /Native producer/ }).click()
  await expect(native.getByRole('textbox', { name: 'JavaScript source', exact: true })).toHaveValue(literal)
  await page.screenshot({ path: testInfo.outputPath('native-script-authoring.png'), fullPage: true })
  await workbench.getByRole('tab', { name: 'Runtime settings', exact: true }).click()
  await expect(services.getByLabel('Alias', { exact: true })).toHaveValue('work')
  await expect(services.getByLabel('push', { exact: true })).toBeChecked()
})

test('a project-only run keeps attachment provenance and links to its table after completion', async ({ page, trackRun }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const table = await json(await request.post(`/api/v1/projects/${workspace.projectId}/live-tables`, { data: { name: 'Shared across runs', profile: 'native_queue', columns: ['id'], limits: { max_rows: 10, max_bytes: 8192 } } })) as unknown as ProjectLiveTableView
  const script = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: { name: 'Project table reader', version: '1.0.0', protocol: 'http', config: { base_url: 'http://127.0.0.1:1', pacing: { type: 'fixed_interval', interval_ms: 500 } }, init: [{ name: 'Publish work', type: 'live_table', params: { alias: 'work', operation: 'push', values: { id: 'project-private-row' } } }], actions: [{ name: 'Read work', type: 'live_table', params: { alias: 'work', operation: 'read', position: 1, result_prefix: 'read_work' } }] } } })))
  const run = idOf(await json(await request.post('/api/v1/tests', { data: { project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId, name: 'Project table provenance', duration: '2m', groups: [{ name: 'Worker', script_id: script, vusers: 1 }], data_pools: [{ alias: 'work', access_mode: 'live', scope: 'project', project_table_id: table.id, selection_strategy: 'manual' }] } })))
  trackRun(run)
  await json(await request.post(`/api/v1/tests/${run}/start`))
  await page.goto(`/#/command-center/${run}?tab=live-tables&${scopeQuery(workspace)}`)
  await page.reload()
  const panel = page.getByRole('region', { name: 'Live data tables', exact: true })
  const refs = panel.getByRole('region', { name: 'Project table references' })
  await expect(refs).toContainText(table.instance_id)
  await expect(refs).toContainText('global row counts and operations are not attributed to this run')
  await expect(panel).not.toContainText('No live tables yet')
  await expect(panel).not.toContainText('project-private-row')
  await expect(panel.getByRole('button', { name: 'Preview up to 100 rows' })).toHaveCount(0)
  await expect.poll(async () => {
    const current = await json(await request.get(`/api/v1/projects/${workspace.projectId}/live-tables/${table.id}`)) as unknown as ProjectLiveTableView
    return current.stats?.counts?.available
  }).toBe(1)
  await page.screenshot({ path: testInfo.outputPath('project-table-run-reference.png'), fullPage: true })
  await refs.getByRole('link', { name: 'work · Worker', exact: true }).click()
  await expect(page).toHaveURL(/#\/shared-assets\?section=test-data&(kind=live&)?resourceId=/)
  await expect(page.getByRole('region', { name: 'Project live table details' }).getByRole('heading', { name: 'Shared across runs' })).toBeVisible()
  await json(await request.post(`/api/v1/tests/${run}/abort`))
  await expect.poll(async () => (await json(await request.get(`/api/v1/tests/${run}`))).status).toBe('ABORTED')
  await page.goto(`/#/report/${run}?section=setup&${scopeQuery(workspace)}`)
  await expect(page.getByRole('region', { name: 'Project table references' })).toContainText('detached')
  await expect(page.getByRole('region', { name: 'Project table references' })).toContainText(table.instance_id)
  const current = await json(await request.get(`/api/v1/projects/${workspace.projectId}/live-tables/${table.id}`)) as unknown as ProjectLiveTableView
  expect(current.state).toBe('active')
  expect(current.stats?.counts?.available).toBe(1)
})

test('a project table is saved as a new data pool from its detail, and the pool opens', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const collection = `/api/v1/projects/${workspace.projectId}/live-tables`
  const table = await json(await request.post(collection, { data: { name: 'Work to keep', profile: 'native_queue', columns: ['id'], limits: { max_rows: 10, max_bytes: 8192 } } })) as unknown as ProjectLiveTableView
  await json(await request.post(`${collection}/${table.id}/mutations`, { data: { idempotency_key: randomUUID(), issued_at: new Date().toISOString(), expected_instance_id: table.instance_id, expected_revision: '0', operation: 'append', values: { id: 'kept-row' } } }))
  await page.goto(`/#/shared-assets?section=test-data&resourceId=${table.id}&${scopeQuery(workspace)}`)
  await page.reload()
  const detail = page.getByRole('region', { name: 'Project live table details' })
  await expect(detail.getByRole('heading', { name: 'Work to keep', exact: true })).toBeVisible()
  await detail.getByText('Save as data pool', { exact: true }).first().click()
  const form = detail.getByRole('group', { name: 'Save the rows as a new data pool' })
  await form.getByLabel('Data pool name', { exact: true }).fill('Kept work')
  const saved = mutation(page, 'POST', `${collection}/${table.id}/save-as-pool`)
  await form.getByRole('button', { name: 'Save as data pool', exact: true }).click()
  expect((await saved).status()).toBe(201)
  await expect(form).toContainText('Saved 1 row as data pool "Kept work"')
  // The new pool is listed beside the table, as a snapshot.
  await expect(page.locator('.settings-release-row').filter({ hasText: 'Kept work' }).locator('.test-data-badge')).toHaveText('Snapshot')
  await form.getByRole('button', { name: 'Open Kept work', exact: true }).click()
  await expect(page.getByText('Rows of Kept work').first()).toBeVisible()
  // The table itself is unchanged.
  const current = await json(await request.get(`${collection}/${table.id}`)) as unknown as ProjectLiveTableView
  expect(current.stats?.counts?.available).toBe(1)
})

test('a project live table filters preview rows and saves only the filtered subset as a data pool', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const collection = `/api/v1/projects/${workspace.projectId}/live-tables`
  const table = await json(await request.post(collection, {
    data: { name: 'Regional accounts', profile: 'native_queue', columns: ['id', 'region'], limits: { max_rows: 10, max_bytes: 8192 } },
  })) as unknown as ProjectLiveTableView
  for (const row of [{ id: 'L-east', region: 'east' }, { id: 'L-west', region: 'west' }]) {
    const latest = await json(await request.get(`${collection}/${table.id}`)) as unknown as ProjectLiveTableView
    await json(await request.post(`${collection}/${table.id}/mutations`, {
      data: { idempotency_key: randomUUID(), issued_at: new Date().toISOString(), expected_instance_id: table.instance_id, expected_revision: latest.stats!.revision, operation: 'append', values: row },
    }))
  }

  await page.goto(`/#/shared-assets?section=test-data&resourceId=${table.id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  const detail = page.getByRole('region', { name: 'Project live table details' })
  await detail.getByRole('button', { name: 'Preview up to 100 rows', exact: true }).click()
  await expect(detail.getByText('L-east')).toBeVisible()
  await expect(detail.getByText('L-west')).toBeVisible()

  await detail.getByRole('button', { name: 'Filter region', exact: true }).click()
  const popover = detail.getByRole('dialog', { name: 'Filter region', exact: true })
  await popover.getByLabel(/east/).check()
  await detail.getByRole('button', { name: 'Close region filter', exact: true }).click()
  await expect(detail.locator('.data-grid-search-count')).toHaveText('1/2 rows')

  await detail.getByRole('button', { name: 'Save filtered as data pool…', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Save filtered as data pool', exact: true })
  await dialog.getByLabel('New data pool name', { exact: true }).fill('East live rows')
  const saved = mutation(page, 'POST', `${collection}/${table.id}/save-as-pool`)
  await dialog.getByRole('button', { name: 'Create filtered data pool', exact: true }).click()
  expect((await saved).status()).toBe(201)
  await expect(dialog).toBeHidden()
  await expect(detail).toContainText('Saved 1 filtered row as data pool "East live rows"')

  const newPoolRow = page.locator('.settings-release-row').filter({ hasText: 'East live rows' })
  await expect(newPoolRow).toContainText('1 row')
  await newPoolRow.locator('.test-data-row-main').click()
  await expect(page.getByText('Rows of East live rows').first()).toBeVisible()
  await expect(page.getByRole('textbox', { name: 'id, row 1', exact: true })).toHaveValue('L-east')

  const current = await json(await request.get(`${collection}/${table.id}`)) as unknown as ProjectLiveTableView
  expect(current.stats?.counts?.available).toBe(2)
})

