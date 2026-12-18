import { createServer } from 'node:http'
import type { AddressInfo } from 'node:net'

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
  await page.getByRole('navigation', { name: 'Run-time data selection' }).getByRole('button').first().click()
  await page.getByRole('region', { name: 'Data supplied at run time' }).getByRole('button', { name: 'Link a data pool', exact: true }).click()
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

  // A scenario that runs the script shows the link as the script's own data.
  // The Data step is a read-only review (a scenario no longer rebinds a data
  // name; a plan entry or a run can): the link is listed as a data pool with
  // its rows and who reads it.
  await json(await request.post('/api/v1/scenarios', { data: { project_id: workspace.projectId, name: 'Linked customers run', duration: '1m', groups: [{ name: 'Accounts', script_id: scriptId, vusers: 1 }] } }))
  await page.goto(`/#/tests?view=library&${scopeQuery(workspace)}`)
  await page.reload()
  await editScenarioFromRow(page.locator('.scenario-library-table').getByRole('row').filter({ hasText: 'Linked customers run' }), 'Linked customers run')
  await page.getByLabel('Scenario builder steps').getByRole('button', { name: /^Data/ }).click()
  const review = page.getByRole('region', { name: 'Test data review', exact: true })
  await expect(page.getByRole('button', { name: 'Add data binding', exact: true })).toHaveCount(0)
  const customers = review.locator('.scenario-data-row').filter({ has: page.locator('.scenario-data-row-name', { hasText: /^customers$/ }) })
  await expect(customers).toHaveCount(1)
  await expect(customers.locator(':scope > summary')).toContainText('Data pool')
  await expect(customers.locator(':scope > summary')).toContainText('Customer accounts · 2 rows')
  await customers.locator(':scope > summary').click()
  await expect(customers).toContainText('Accounts → script Linked customers')
  await expect(customers.getByRole('button', { name: 'Edit in Test data: customers', exact: true })).toBeVisible()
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
  // Add dataset is a menu: rows stored in the script, or a link to a data pool.
  await page.getByRole('button', { name: 'Add dataset', exact: true }).first().click()
  await page.getByRole('menuitem', { name: 'Link a data pool…', exact: true }).click()
  const link = page.getByRole('dialog', { name: 'Link a data pool' })
  await link.getByRole('radio', { name: /Order numbers/ }).check()
  await expect(link.getByLabel('Dataset name')).toHaveValue('order_numbers')
  await link.getByRole('button', { name: 'Link data pool', exact: true }).click()
  await expect(page.getByRole('region', { name: 'Dataset order_numbers' })).toContainText('The data pool Order numbers has no active rows.')
})

test('a dataset a parameter reads moves its rows to a data pool, changes data pool, gains a column and is copied back', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const backup = idOf(await json(await request.post('/api/v1/data-pools', { data: { project_id: workspace.projectId, name: 'Backup users', columns: ['email'] } })))
  await json(await request.post(`/api/v1/data-pools/${backup}/rows`, { data: { data: { email: 'backup@example.test' } } }))
  const scriptId = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
    name: 'Moved users', version: '1.0', protocol: 'http', config: { base_url: 'http://127.0.0.1:1' },
    actions: [{ name: 'Sign in', type: 'request', method: 'GET', target: '/users/{{param.who}}' }],
    data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'email\na@example.test\nb@example.test\n' }],
    parameters: [{ name: 'who', type: 'file', data_source: 'users', column: 'email', selection: 'sequential', update: 'each_iteration' }],
  } } })))
  await page.setViewportSize({ width: 1440, height: 1100 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
  await page.reload()
  await page.getByRole('tab', { name: 'Data and parameters', exact: true }).click()
  await page.getByRole('group', { name: 'Data workspace section' }).getByRole('button', { name: /^Datasets/ }).click()
  await page.getByRole('navigation', { name: 'Dataset selection' }).getByRole('button', { name: /^users/ }).click()

  // The parameter reading it no longer blocks the move: the dataset becomes a link.
  await page.getByRole('button', { name: 'Move rows to a data pool', exact: true }).click()
  const move = page.getByRole('dialog', { name: 'Move the rows of users to a data pool' })
  await move.getByLabel('Data pool name').fill('Moved users')
  await move.getByRole('button', { name: 'Create data pool and link', exact: true }).click()
  await expect(move).toBeHidden()
  const dataset = page.getByRole('region', { name: 'Dataset users' })
  await expect(dataset).toContainText('Linked data pool')
  await expect(dataset).toContainText('This link is not saved yet.')
  await expect(dataset).toContainText('Rows come from the project data pool Moved users · 2 stored rows')

  // Change it to another data pool; the name and the parameter stay.
  await dataset.getByRole('button', { name: 'Change data pool', exact: true }).click()
  const change = page.getByRole('dialog', { name: 'Change the data pool users links' })
  await change.getByRole('radio', { name: /Backup users/ }).check()
  await change.getByRole('button', { name: 'Change data pool', exact: true }).click()
  await expect(dataset).toContainText('Rows come from the project data pool Backup users · 1 stored row')

  // Add a column to the data pool for a new use of the parameter.
  await page.getByRole('group', { name: 'Data workspace section' }).getByRole('button', { name: /^Parameters/ }).click()
  await page.getByRole('navigation', { name: 'Parameter selection' }).getByRole('button', { name: /^who/ }).click()
  await page.getByRole('button', { name: 'Add a column to this data pool', exact: true }).click()
  const add = page.getByRole('dialog', { name: 'Add a column to Backup users' })
  await add.getByLabel('Column name').fill('tier')
  await add.getByRole('button', { name: 'Add column', exact: true }).click()
  await expect(add).toBeHidden()
  // What a run reads of the data pool says it: no row fills the new column yet.
  await expect(page.getByText('No row has a value for tier yet. Runs that read it are blocked until rows are filled in.')).toBeVisible()
  const pool = (await json(await request.get(`/api/v1/data-pools/${backup}`))) as { data_pool: { columns: string[] } }
  expect(pool.data_pool.columns).toEqual(['email', 'tier'])

  const saved = mutation(page, 'PUT', `/api/v1/scripts/${scriptId}`)
  await page.getByRole('button', { name: 'Save script', exact: true }).click()
  expect((await saved).ok()).toBe(true)
  const stored = (await json(await request.get(`/api/v1/scripts/${scriptId}`))) as { script: { data_sources: Array<Record<string, unknown>>; parameters: Array<Record<string, unknown>> } }
  expect(stored.script.data_sources).toEqual([expect.objectContaining({ name: 'users', type: 'data_pool', pool_id: backup, pool_name: 'Backup users', columns: ['email', 'tier'] })])
  expect(stored.script.parameters[0]).toMatchObject({ data_source: 'users', column: 'tier' })

  // Copy the data pool's rows back into the script: the dataset stops following it.
  await page.getByRole('group', { name: 'Data workspace section' }).getByRole('button', { name: /^Datasets/ }).click()
  await page.getByRole('navigation', { name: 'Dataset selection' }).getByRole('button', { name: /^users/ }).click()
  await page.getByRole('region', { name: 'Dataset users' }).getByRole('button', { name: 'Copy into this script', exact: true }).click()
  await page.getByRole('alertdialog', { name: 'Copy into this script?' }).getByRole('button', { name: 'Copy rows', exact: true }).click()
  await expect(page.getByRole('region', { name: 'Dataset users' })).not.toContainText('Linked data pool')
  await expect(page.getByRole('region', { name: 'Dataset users' }).getByLabel('Row 1, email for users', { exact: true })).toHaveValue('backup@example.test')
})

// A script with no scenario replays and debugs its linked dataset from the data
// pool: the editor says which rows it reads before it starts, the request
// carries a data pool row's value, and a link to an archived data pool is
// refused with its reason.
test('a replay and a debug run read a row of the linked data pool, and an archived data pool is refused', async ({ page }) => {
  const paths: string[] = []
  const target = createServer((req, res) => {
    paths.push(req.url || '')
    res.setHeader('Content-Type', 'application/json')
    res.end('{"ok":true}')
  })
  await new Promise<void>(resolve => target.listen(0, '127.0.0.1', resolve))
  try {
    const targetURL = `http://127.0.0.1:${(target.address() as AddressInfo).port}`
    if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
    const request = page.context().request
    const workspace = await createWorkspace(request)
    const pool = idOf(await json(await request.post('/api/v1/data-pools', { data: { project_id: workspace.projectId, name: 'Customer accounts', columns: ['customer_id'] } })))
    await json(await request.post(`/api/v1/data-pools/${pool}/rows`, { data: { data: { customer_id: 'C-100' } } }))
    const scriptId = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
      name: 'Replayed customers', version: '1.0', protocol: 'http', config: { base_url: targetURL },
      actions: [{ name: 'Open account', type: 'request', method: 'GET', target: '/accounts/{{data.customers.customer_id}}' }],
      data_sources: [{ name: 'customers', type: 'data_pool', pool_id: pool, pool_name: 'Customer accounts', strategy: 'sequential' }],
    } } })))

    // A classic replay reads the data pool's row.
    const replay = await json(await request.post(`/api/v1/scripts/${scriptId}/replay`, { data: {} }))
    expect(replay).toMatchObject({ report: { success: true } })
    expect(paths).toContain('/accounts/C-100')

    // Before a debug run starts, the editor says which rows it reads.
    await page.setViewportSize({ width: 1440, height: 1100 })
    await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
    await page.reload()
    await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
    await page.getByRole('button', { name: 'Checks & readiness', exact: true }).click()
    const readiness = page.getByRole('region', { name: 'Checks & readiness', exact: true })
    const check = readiness.locator('.replay-preflight-check').filter({ hasText: 'Data pool for "customers"' })
    await expect(check).toBeVisible()
    await expect(check).toContainText('Customer accounts')
    await expect(check).toContainText('1 row')
    // Until the controller is asked, the row is the editor's own read.
    await expect(check).toContainText('first row for a single iteration')
    await expect(check).not.toContainText('Replay reads the first active rows')
    // Recheck asks the controller. Its verdict lands in the row, and the
    // editor's detail (the data pool, its row count, the row a single
    // iteration takes) stays in front of the controller's note.
    const validated = page.waitForResponse(res => res.request().method() === 'POST' && new URL(res.url()).pathname.endsWith('/validate'))
    await readiness.getByRole('button', { name: 'Recheck', exact: true }).click()
    expect((await validated).ok()).toBe(true)
    await expect(check).toContainText('Replay reads the first active rows of the data pool "Customer accounts" (up to 10,000) when it starts')
    await expect(check).toContainText('Data pool Customer accounts, 1 row, first row for a single iteration. Replay reads the first active rows of the data pool "Customer accounts"')
    await readiness.getByRole('button', { name: 'Done', exact: true }).click()

    // A debug run of a single iteration reads the same row.
    paths.length = 0
    const started = page.waitForResponse(res => res.request().method() === 'POST' && new URL(res.url()).pathname === `/api/v1/scripts/${scriptId}/debug/sessions`)
    await page.locator('.topbar-debug-action-run').click()
    await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
    const session = await started
    expect(session.ok(), await session.text()).toBe(true)
    const sessionId = (await session.json()).replay_session_id as string
    await expect.poll(async () => json(await request.get(`/api/v1/replay/sessions/${sessionId}`))).toMatchObject({ session: { status: 'completed' } })
    expect(paths).toContain('/accounts/C-100')

    // Archived, the data pool supplies no rows: the replay is refused and says why.
    const current = (await json(await request.get(`/api/v1/data-pools/${pool}`))) as { data_pool: { name: string; updated_at: string } }
    await json(await request.put(`/api/v1/data-pools/${pool}`, { data: { name: current.data_pool.name, archived_at: new Date().toISOString(), updated_at: current.data_pool.updated_at } }))
    paths.length = 0
    const refused = await request.post(`/api/v1/scripts/${scriptId}/replay`, { data: {} })
    expect(refused.ok()).toBe(false)
    expect((await refused.text()).replace(/\\"/g, '"')).toContain('links the data pool "Customer accounts", which is archived')
    expect(paths).toEqual([])

    // The run's own check passed before the data pool was archived. Opening
    // Checks & readiness again reads the data pool again, and that newer read
    // stands in place of the older verdict.
    await page.getByRole('button', { name: 'Checks & readiness', exact: true }).click()
    await expect(check).toContainText('Data source customers links the data pool Customer accounts, which is archived.')
    await expect(check).not.toContainText('Replay reads')
  } finally {
    target.closeAllConnections()
    await new Promise<void>((resolve, reject) => target.close(err => err ? reject(err) : resolve()))
  }
})

test('switching a local parameter table to a shared data pool handles sibling parameters and keeps Same row as working', async ({ page }, testInfo) => {
  const paths: string[] = []
  const target = createServer((req, res) => {
    paths.push(req.url || '')
    res.setHeader('Content-Type', 'application/json')
    res.end('{"ok":true}')
  })
  await new Promise<void>(resolve => target.listen(0, '127.0.0.1', resolve))
  try {
    const targetURL = `http://127.0.0.1:${(target.address() as AddressInfo).port}`
    if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
    const request = page.context().request
    const workspace = await createWorkspace(request)
    const pool = idOf(await json(await request.post('/api/v1/data-pools', {
      data: { project_id: workspace.projectId, name: 'Shared credentials', columns: ['username', 'password'] },
    })))
    await json(await request.post(`/api/v1/data-pools/${pool}/rows`, { data: { data: { username: 'alice_shared', password: 'pw_alice' } } }))
    await json(await request.post(`/api/v1/data-pools/${pool}/rows`, { data: { data: { username: 'bob_shared', password: 'pw_bob' } } }))

    const scriptId = idOf(await json(await request.post('/api/v1/scripts', {
      data: {
        project_id: workspace.projectId,
        script: {
          name: 'Switch credentials',
          version: '1.0',
          protocol: 'http',
          config: { base_url: targetURL },
          actions: [
            { name: 'Sign in 1', type: 'request', method: 'GET', target: '/login?u={{param.username}}&p={{param.password}}' },
            { name: 'Sign in 2', type: 'request', method: 'GET', target: '/login?u={{param.username}}&p={{param.password}}' },
          ],
          data_sources: [
            { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username,password\nalice_local,pw_local\n' },
            { name: 'shared_creds', type: 'data_pool', pool_id: pool, pool_name: 'Shared credentials', columns: ['username', 'password'], strategy: 'sequential' },
          ],
          parameters: [
            { name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'sequential', update: 'each_occurrence' },
            { name: 'password', type: 'file', data_source: 'users', column: 'password', same_line_as: 'username' },
          ],
        },
      },
    })))

    await page.setViewportSize({ width: 1440, height: 1100 })
    await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
    await page.reload()
    await page.getByRole('tab', { name: 'Data and parameters', exact: true }).click()
    await page.getByRole('group', { name: 'Data workspace section' }).getByRole('button', { name: /^Parameters/ }).click()
    await page.getByRole('navigation', { name: 'Parameter selection' }).getByRole('button', { name: /^username/ }).click()

    // Switching only username detaches password's Same row as to Sequential; Undo structural edit restores it.
    await page.getByRole('combobox', { name: 'Data source for username', exact: true }).selectOption('shared_creds')
    const switchDialog = page.getByRole('dialog', { name: 'Switch parameters from users' })
    await expect(switchDialog.getByRole('radio', { name: /Switch all 2 parameters together/ })).toBeChecked()
    await switchDialog.getByRole('radio', { name: /Switch only username/ }).check()
    await expect(switchDialog.getByRole('alert')).toContainText('Switching only username resets Same row as to Sequential on password')
    await switchDialog.getByRole('button', { name: 'Switch parameter', exact: true }).click()
    await expect(switchDialog).toBeHidden()

    await page.getByRole('navigation', { name: 'Parameter selection' }).getByRole('button', { name: /^password/ }).click()
    await expect(page.getByRole('combobox', { name: 'Data source for password', exact: true })).toHaveValue('users')
    await expect(page.getByRole('combobox', { name: 'Selection for password', exact: true })).toHaveValue('sequential')

    await page.getByRole('button', { name: 'Undo structural edit', exact: true }).click()
    await page.getByRole('navigation', { name: 'Parameter selection' }).getByRole('button', { name: /^password/ }).click()
    await expect(page.getByRole('combobox', { name: 'Data source for password', exact: true })).toHaveValue('users')
    await expect(page.getByRole('combobox', { name: 'Selection for password', exact: true })).toHaveValue('same_line_as')
    await expect(page.getByRole('combobox', { name: 'Same row as for password', exact: true })).toHaveValue('username')

    // Switching all parameters together removes the unused local dataset and preserves Same row as on shared_creds.
    await page.getByRole('navigation', { name: 'Parameter selection' }).getByRole('button', { name: /^username/ }).click()
    await page.getByRole('combobox', { name: 'Data source for username', exact: true }).selectOption('shared_creds')
    await expect(switchDialog.getByRole('radio', { name: /Switch all 2 parameters together/ })).toBeChecked()
    await expect(switchDialog.getByRole('checkbox', { name: /Remove unused local dataset users from this script/ })).toBeChecked()
    await switchDialog.getByRole('button', { name: 'Switch all parameters', exact: true }).click()
    await expect(switchDialog).toBeHidden()

    await expect(page.getByRole('group', { name: 'Data workspace section' }).getByRole('button', { name: 'Datasets (1)', exact: true })).toBeVisible()
    await page.getByRole('navigation', { name: 'Parameter selection' }).getByRole('button', { name: /^password/ }).click()
    await expect(page.getByRole('combobox', { name: 'Data source for password', exact: true })).toHaveValue('shared_creds')
    await expect(page.getByRole('combobox', { name: 'Selection for password', exact: true })).toHaveValue('same_line_as')
    await expect(page.getByRole('combobox', { name: 'Same row as for password', exact: true })).toHaveValue('username')
    await page.screenshot({ path: testInfo.outputPath('parameter-switch-same-row.png'), fullPage: true })

    const saved = mutation(page, 'PUT', `/api/v1/scripts/${scriptId}`)
    await page.getByRole('button', { name: 'Save script', exact: true }).click()
    expect((await saved).ok()).toBe(true)

    const stored = (await json(await request.get(`/api/v1/scripts/${scriptId}`))) as {
      script: { data_sources: Array<{ name: string; type: string; pool_id?: string }>; parameters: Array<Record<string, unknown>> }
    }
    expect(stored.script.data_sources).toEqual([
      expect.objectContaining({ name: 'shared_creds', type: 'data_pool', pool_id: pool }),
    ])
    expect(stored.script.parameters).toEqual([
      expect.objectContaining({ name: 'username', data_source: 'shared_creds', column: 'username', update: 'each_occurrence' }),
      expect.objectContaining({ name: 'password', data_source: 'shared_creds', column: 'password', same_line_as: 'username' }),
    ])
    expect(stored.script.parameters[1]?.update).toBeUndefined()

    const replay = await json(await request.post(`/api/v1/scripts/${scriptId}/replay`, { data: {} }))
    expect(replay).toMatchObject({ report: { success: true } })
    expect(paths).toEqual(['/login?u=alice_shared&p=pw_alice', '/login?u=bob_shared&p=pw_bob'])
  } finally {
    target.closeAllConnections()
    await new Promise<void>((resolve, reject) => target.close(err => err ? reject(err) : resolve()))
  }
})
