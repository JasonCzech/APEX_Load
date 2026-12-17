import { test, expect, json, login, seedScript, idOf } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'
import { storedZip } from './support/zip'

// Shared assets says what uses each asset; a user is a link to where it changes.
async function seedLinkingScript(request: import('@playwright/test').APIRequestContext, projectId: string, name: string, poolId: string) {
  return idOf(await json(await request.post('/api/v1/scripts', { data: {
    project_id: projectId,
    script: { name, version: '1.0.0', protocol: 'http', config: { base_url: 'http://127.0.0.1:1' },
      data_sources: [{ name: 'customers', type: 'data_pool', pool_id: poolId }],
      actions: [{ name: 'orders', type: 'request', method: 'GET', target: '/orders/{{data.customers.id}}' }] },
  } })))
}

test('a pool lists the script that links it, refuses a delete it would break, and opens that script on the dataset', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const pool = idOf(await json(await request.post('/api/v1/data-pools', { data: { project_id: workspace.projectId, name: 'Linked customers', schema: { id: 'string' } } })))
  await json(await request.post('/api/v1/data-pools', { data: { project_id: workspace.projectId, name: 'Idle customers', schema: { id: 'string' } } }))
  const script = await seedLinkingScript(request, workspace.projectId, 'Customer journey HTTP', pool)

  await page.goto(`/#/shared-assets?section=test-data&resourceId=${pool}&${scopeQuery(workspace)}`)
  const linked = page.locator('.settings-release-row').filter({ hasText: 'Linked customers' })
  await expect(linked).toContainText('Used by 1 script')
  await expect(linked.locator('.test-data-badge')).toHaveText('Snapshot')
  await expect(page.locator('.settings-release-row').filter({ hasText: 'Idle customers' })).toContainText('Not used by a script')
  const usedBy = page.locator('.settings-manager-summary .shared-asset-used-by')
  await expect(usedBy.getByRole('link', { name: 'Customer journey HTTP', exact: true })).toBeVisible()

  // Deleting it would fail, so the confirmation lists what to change first.
  await linked.getByRole('button', { name: 'Delete Linked customers', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Delete data pool' })
  await expect(dialog).toContainText('cannot be deleted while scripts link it')
  await expect(dialog.getByRole('button', { name: 'Delete data pool', exact: true })).toBeDisabled()
  await dialog.getByRole('button', { name: 'Cancel', exact: true }).click()

  await usedBy.getByRole('link', { name: 'Customer journey HTTP', exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`scriptId=${script}`))
})

test('saved blocks are listed, previewed and deleted without opening a script', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  await json(await request.post('/api/v1/scripts/authoring/components', { data: { project_id: workspace.projectId, name: 'Sign-in steps', kind: 'request_group', protocols: ['http'], summary: 'Opens a session and signs in', actions: [{ name: 'Open session', type: 'GET', method: 'GET', target: '/session' }, { name: 'Sign in', type: 'POST', method: 'POST', target: '/login' }] } }))

  await page.goto(`/#/shared-assets?section=saved-blocks&${scopeQuery(workspace)}`)
  const row = page.locator('.pp-row').filter({ hasText: 'Sign-in steps' })
  await expect(row).toContainText('2 steps')
  // Only blocks saved in the project; the built-in catalog is not listed here.
  await expect(page.locator('.pp-row')).toHaveCount(1)
  await row.getByRole('button', { name: /^Sign-in steps/ }).click()
  await expect(row.getByRole('group', { name: 'Steps of Sign-in steps' })).toContainText('Open session')

  await row.getByRole('button', { name: 'Delete', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Delete saved block' })
  await expect(dialog).toContainText('Scripts that inserted it keep their copies of its steps.')
  await dialog.getByRole('button', { name: 'Delete saved block', exact: true }).click()
  await expect(page.getByText('No saved blocks yet.', { exact: true })).toBeVisible()
})

// WP6: each place that uses a shared asset opens it in Shared assets over
// itself, and is back where it was, showing the asset as it is now.
async function linkedPoolWorkspace(page: import('@playwright/test').Page) {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const pool = idOf(await json(await request.post('/api/v1/data-pools', { data: { project_id: workspace.projectId, name: 'Round trip customers', schema: { id: 'string' } } })))
  await json(await request.post(`/api/v1/data-pools/${pool}/rows`, { data: { data: { id: 'first' } } }))
  const script = await seedLinkingScript(request, workspace.projectId, 'Round trip HTTP', pool)
  const scenario = idOf(await json(await request.post('/api/v1/scenarios', { data: { project_id: workspace.projectId, name: 'Round trip journey', duration: '1m', groups: [{ name: 'Load', script_id: script, vusers: 1 }] } })))
  return { request, workspace, script, pool, scenario }
}

test('the scenario Data step edits its pool in Test data and comes back to a refreshed review', async ({ page }) => {
  const { workspace, scenario } = await linkedPoolWorkspace(page)
  await page.goto(`/#/tests?view=builder&scenarioId=${scenario}&step=data&${scopeQuery(workspace)}`)
  await expect(page.locator('.scenario-builder-mode')).toHaveText('Editing')
  await expect(page.locator('.scenario-wizard-step').filter({ hasText: 'Data' })).toHaveAttribute('aria-current', 'step')
  const review = page.getByRole('region', { name: 'Test data review', exact: true })
  const row = review.locator('.scenario-data-row').filter({ hasText: 'customers' }).first()
  await expect(row.locator('summary').first()).toContainText('1 row')
  await row.locator('summary').first().click()
  await row.getByRole('button', { name: 'Edit in Test data: customers', exact: true }).click()

  const dialog = page.getByRole('dialog', { name: 'Shared assets · Test data' })
  await dialog.getByRole('textbox', { name: 'id, new row', exact: true }).fill('second')
  await dialog.getByRole('button', { name: 'Add row', exact: true }).click()
  await expect(dialog.getByRole('textbox', { name: 'id, new row', exact: true })).toHaveValue('')
  await dialog.getByRole('button', { name: 'Save changes…', exact: true }).click()
  await page.getByRole('dialog', { name: 'Save data pool changes' })
    .getByRole('button', { name: 'Replace existing data pool', exact: true })
    .click()
  await dialog.getByRole('button', { name: 'Done', exact: true }).click()

  await expect(dialog).toBeHidden()
  await expect(page).toHaveURL(/#\/tests\?/)
  await expect(page.locator('.scenario-wizard-step').filter({ hasText: 'Data' })).toHaveAttribute('aria-current', 'step')
  await expect(row.locator('summary').first()).toContainText('2 rows')
})

test('the Insert dialog manages saved blocks in Shared assets and lists what is left', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const script = await seedScript(request, workspace, 'Blocks HTTP')
  for (const name of ['Keep this block', 'Retire this block']) {
    await json(await request.post('/api/v1/scripts/authoring/components', { data: { project_id: workspace.projectId, name, kind: 'request_group', protocols: ['http'], summary: name, actions: [{ name: `${name} step`, type: 'GET', method: 'GET', target: '/session' }] } }))
  }
  await page.goto(`/#/scripts?mode=edit&scriptId=${script}&${scopeQuery(workspace)}`)
  await page.getByRole('button', { name: '+ Add Action', exact: true }).click()
  const insert = page.getByRole('dialog', { name: 'Insert action or block' })
  await insert.getByText('Add action from a block', { exact: true }).click()
  const reusable = insert.getByRole('button', { name: /^Reusable blocks/ })
  if (await reusable.getAttribute('aria-expanded') === 'false') await reusable.click()
  const blockCards = insert.locator('.user-block-card')
  await expect(blockCards.filter({ hasText: 'Retire this block' })).toHaveCount(1)
  await insert.getByRole('button', { name: 'Manage saved blocks', exact: true }).click()

  const dialog = page.getByRole('dialog', { name: 'Shared assets · Saved blocks' })
  await dialog.locator('.pp-row').filter({ hasText: 'Retire this block' }).getByRole('button', { name: 'Delete', exact: true }).click()
  await page.getByRole('dialog', { name: 'Delete saved block' }).getByRole('button', { name: 'Delete saved block', exact: true }).click()
  await expect(dialog.locator('.pp-row')).toHaveCount(1)
  await dialog.getByRole('button', { name: 'Done', exact: true }).click()

  await expect(dialog).toBeHidden()
  await expect(blockCards.filter({ hasText: 'Keep this block' })).toHaveCount(1)
  await expect(blockCards.filter({ hasText: 'Retire this block' })).toHaveCount(0)
})

test('an import review creates the secret it needs in Shared assets and sees it configured', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const workspace = await createWorkspace(page.context().request)
  const archive = storedZip([
    { name: 'Secrets_Collection/opencollection.yml', content: 'opencollection: 1.0.0\ninfo: {name: Secrets round trip, uid: secrets-round-trip}\n' },
    { name: 'Secrets_Collection/Account/SignIn.yml', content: `info: {name: SignIn, uid: sign-in, type: http, seq: 1}
http:
  method: GET
  url: https://example.test/account
  auth:
    type: basic
    username: "{{username}}"
    password: "{{password}}"
` },
  ])
  await page.goto(`/#/scripts?mode=create&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  await page.getByRole('tab', { name: 'Import', exact: true }).click()
  await page.getByRole('button', { name: /Bruno Collection/ }).click()
  const controls = page.getByRole('group', { name: 'Script import controls' })
  await controls.locator('input[type="file"]').first().setInputFiles({ name: 'Secrets_Collection.zip', mimeType: 'application/zip', buffer: archive })
  await controls.getByRole('button', { name: 'Inspect & review' }).click()
  await controls.getByRole('tab', { name: /^Credentials(,|$)/ }).click()
  await expect(controls.getByRole('button', { name: 'Credentials: 2 not configured', exact: true })).toBeVisible()
  // Each secret is named for what it holds; a new project holds neither name.
  // The review shows each binding's destination read-only until Edit credentials.
  const destinations = controls.locator('.credential-inline-current code')
  await expect(destinations).toHaveCount(2)
  expect((await destinations.allTextContents()).sort()).toEqual(['{{secret.PASSWORD}}', '{{secret.USERNAME}}'])
  const password = 'PASSWORD'
  await controls.getByRole('button', { name: 'Open Secrets', exact: true }).click()

  const dialog = page.getByRole('dialog', { name: 'Shared assets · Secrets' })
  const vault = dialog.locator('.project-secrets-panel')
  await expect(vault.getByText('Loading secret metadata…')).toBeHidden()
  await vault.getByLabel('Secret name').fill(password)
  await vault.getByLabel('Secret value').fill('test-only-password')
  await vault.getByRole('button', { name: 'Create secret', exact: true }).click()
  await expect(vault.locator('.project-secret-row').filter({ hasText: password })).toBeVisible()
  await dialog.getByRole('button', { name: 'Done', exact: true }).click()

  // Back in the review, which has checked its secrets again.
  await expect(dialog).toBeHidden()
  await expect(controls.getByRole('button', { name: 'Credentials: 1 not configured', exact: true })).toBeVisible()
})

test('a secret carries bound values that scripts read in clear while its value stays hidden', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const workspace = await createWorkspace(page.context().request)
  await page.goto(`/#/shared-assets?section=secrets&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  const vault = page.locator('.project-secrets-panel')
  await expect(vault.getByText('Loading secret metadata…')).toBeHidden()

  await vault.getByLabel('Secret name').fill('CRM_LOGIN')
  await vault.getByLabel('Secret value').fill('test-only-password')
  const create = vault.locator('.project-secret-create')
  await create.getByRole('button', { name: 'Add bound value', exact: true }).click()
  await create.locator('.secret-bound-value-row').getByLabel('Name', { exact: true }).fill('password')
  await expect(create.getByText(/looks like a credential/)).toBeVisible()
  await create.locator('.secret-bound-value-row').getByLabel('Name', { exact: true }).fill('username')
  await create.locator('.secret-bound-value-row').getByLabel('Value', { exact: true }).fill('svc_load')
  await vault.getByRole('button', { name: 'Create secret', exact: true }).click()
  const row = vault.locator('.project-secret-row').filter({ hasText: 'CRM_LOGIN' })
  await expect(row.getByText('username: svc_load')).toBeVisible()
  await expect(page.getByText('test-only-password')).toHaveCount(0)

  await row.getByRole('button', { name: 'Edit bound values', exact: true }).click()
  await row.locator('.secret-bound-value-row').getByLabel('Value', { exact: true }).fill('svc_two')
  await row.getByRole('button', { name: 'Save bound values', exact: true }).click()
  await expect(vault.getByText('CRM_LOGIN bound values were saved.')).toBeVisible()
  await expect(row.getByText('username: svc_two')).toBeVisible()

  // A replay sends the bound value in clear and keeps the secret value hidden.
  const replay = await page.context().request.post('/api/v1/scripts/replay', { data: {
    project_id: workspace.projectId,
    script: {
      name: 'Bound values', version: '1', protocol: 'http', project_id: workspace.projectId,
      config: { base_url: new URL(page.url()).origin },
      actions: [{ name: 'Health', type: 'request', method: 'GET', target: '/api/v1/system/health',
        headers: { 'X-User': '{{secret.CRM_LOGIN:username}}', 'X-Pass': '{{secret.CRM_LOGIN}}' } }],
    },
  } })
  expect(replay.ok()).toBe(true)
  const evidence = JSON.stringify(await json(replay))
  expect(evidence).toContain('"X-User":"svc_two"')
  expect(evidence).toContain('"X-Pass":"[REDACTED]"')
  expect(evidence).not.toContain('test-only-password')
})

test('test data grids support sort, multi-select filters, filtered snapshots, column resize, undo/redo, and script-impact save guards', async ({ page }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const pool = idOf(await json(await request.post('/api/v1/data-pools', {
    data: { project_id: workspace.projectId, name: 'Catalog accounts', schema: { id: 'string', region: 'string', tier: 'string' } },
  })))
  for (const row of [
    { id: 'C-1', region: 'east', tier: 'gold' },
    { id: 'C-2', region: 'west', tier: 'silver' },
    { id: 'C-3', region: 'east', tier: 'bronze' },
  ]) {
    await json(await request.post(`/api/v1/data-pools/${pool}/rows`, { data: { data: row } }))
  }
  await json(await request.post('/api/v1/scripts', { data: {
    project_id: workspace.projectId,
    script: {
      name: 'Account lookup HTTP',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'http://127.0.0.1:1' },
      data_sources: [{ name: 'accounts', type: 'data_pool', pool_id: pool }],
      actions: [{
        name: 'Lookup',
        type: 'request',
        method: 'GET',
        target: '/accounts/{{data.accounts.id}}?region={{data.accounts.region}}',
      }],
    },
  } }))

  await page.goto(`/#/shared-assets?section=test-data&resourceId=${pool}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()

  const summary = page.locator('.settings-manager-summary')
  const usedBy = summary.locator('.shared-asset-used-by').filter({ hasText: 'Linked by' })
  await expect(usedBy).toContainText('Account lookup HTTP')
  await expect(usedBy).toContainText('(as accounts)')
  await expect(usedBy).toContainText('reads id, region')

  // Reveal and resize the "Status, version and last update" column.
  await page.getByLabel('Show row details', { exact: true }).check()
  const detailsHeader = page.getByRole('columnheader', { name: /Status, version and last update/ })
  await expect(detailsHeader).toBeVisible()
  const beforeBox = await detailsHeader.boundingBox()
  const resizeHandle = page.getByRole('button', { name: 'Resize Status, version and last update column', exact: true })
  await resizeHandle.focus()
  await page.keyboard.press('ArrowRight')
  await page.keyboard.press('ArrowRight')
  const afterBox = await detailsHeader.boundingBox()
  expect((afterBox?.width ?? 0)).toBeGreaterThan((beforeBox?.width ?? 0))

  // Multi-select filter + descending sort + Save filtered as data pool.
  await page.getByRole('button', { name: 'Filter region', exact: true }).click()
  const popover = page.getByRole('dialog', { name: 'Filter region', exact: true })
  await popover.getByLabel(/east/).check()
  await page.getByRole('button', { name: 'Close region filter', exact: true }).click()
  await expect(page.locator('.data-grid-search-count')).toHaveText('2/3 rows')

  await page.getByRole('button', { name: 'Sort id ascending', exact: true }).click()
  await page.getByRole('button', { name: 'Sort id descending', exact: true }).click()
  await expect(page.locator('.data-grid-table tbody tr').first().getByRole('textbox').first()).toHaveValue('C-3')

  await page.screenshot({ path: testInfo.outputPath('dataset-controls-filtered.png'), fullPage: false })

  await page.getByRole('button', { name: 'Save filtered as data pool…', exact: true }).click()
  const filteredDialog = page.getByRole('dialog', { name: 'Save filtered as data pool', exact: true })
  await filteredDialog.getByLabel('New data pool name', { exact: true }).fill('East accounts')
  await filteredDialog.getByRole('button', { name: 'Create filtered data pool', exact: true }).click()
  await expect(filteredDialog).toBeHidden()
  await expect(page.locator('.settings-release-row').filter({ hasText: 'East accounts' })).toContainText('2 rows')

  // Clear filters and sort, then stage edit, clear-to-unset, blank row, sticky Add row, bulk delete, and Undo/Redo.
  await page.getByRole('button', { name: 'Clear filters', exact: true }).click()
  await page.getByRole('button', { name: 'Clear sort on id', exact: true }).click()
  await expect(page.locator('.data-grid-search-count')).toHaveText('3 rows')

  const firstId = page.getByRole('textbox', { name: 'id, row 1', exact: true })
  await firstId.fill('C-1-updated')
  await firstId.blur()
  await page.getByRole('button', { name: 'Clear tier, row 1', exact: true }).click()
  await expect(page.getByRole('textbox', { name: 'tier, row 1', exact: true })).toHaveAttribute('placeholder', '—')

  await page.getByRole('button', { name: '+ Add blank row', exact: true }).click()
  await expect(page.locator('.data-grid-search-count')).toHaveText('4 rows')

  await page.getByRole('textbox', { name: 'id, new row', exact: true }).fill('C-4')
  await page.getByRole('textbox', { name: 'region, new row', exact: true }).fill('south')
  await page.getByRole('button', { name: 'Add row', exact: true }).click()
  await expect(page.locator('.data-grid-search-count')).toHaveText('5 rows')

  await page.getByRole('checkbox', { name: 'Select row 1', exact: true }).check()
  await page.getByRole('checkbox', { name: 'Select row 5', exact: true }).check()
  await page.getByRole('button', { name: 'Delete selected (2)', exact: true }).click()
  await expect(page.locator('.data-grid-search-count')).toHaveText('3 rows')

  await page.getByRole('button', { name: 'Undo', exact: true }).click()
  await expect(page.locator('.data-grid-search-count')).toHaveText('5 rows')
  await page.getByRole('button', { name: 'Redo', exact: true }).click()
  await expect(page.locator('.data-grid-search-count')).toHaveText('3 rows')

  // Deleting all remaining active rows triggers the linked-script breaking guard.
  await page.getByRole('checkbox', { name: 'Select all visible rows', exact: true }).check()
  await page.getByRole('button', { name: 'Delete selected (3)', exact: true }).click()
  await page.getByRole('button', { name: 'Save changes…', exact: true }).click()
  const commitDialog = page.getByRole('dialog', { name: 'Save data pool changes', exact: true })
  await expect(commitDialog).toContainText('Replacing the existing table will break linked scripts:')
  await expect(commitDialog).toContainText('Account lookup HTTP')
  await commitDialog.getByRole('radio', { name: /Replace existing data pool/ }).check()
  await expect(commitDialog.getByRole('button', { name: 'Replace existing data pool', exact: true })).toBeDisabled()
  await commitDialog.getByLabel('Replace anyway and update linked scripts afterward', { exact: true }).check()
  await expect(commitDialog.getByRole('button', { name: 'Replace existing data pool', exact: true })).toBeEnabled()
  await page.screenshot({ path: testInfo.outputPath('dataset-commit-script-impact.png'), fullPage: false })
  await commitDialog.getByRole('button', { name: 'Cancel', exact: true }).click()

  // Undo the destructive all-row delete, then save cleanly via Replace existing data pool.
  await page.getByRole('button', { name: 'Undo', exact: true }).click()
  await page.getByRole('button', { name: 'Save changes…', exact: true }).click()
  await expect(commitDialog).toContainText('All 1 linked script remains compatible with these changes.')
  await commitDialog.getByRole('button', { name: 'Replace existing data pool', exact: true }).click()
  await expect(commitDialog).toBeHidden()

  await page.reload()
  await expect(page.getByRole('textbox', { name: 'id, row 1', exact: true })).toHaveValue('C-1-updated')
  await expect(page.getByRole('textbox', { name: 'tier, row 1', exact: true })).toHaveAttribute('placeholder', '—')
})
