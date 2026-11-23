import { expect, test } from '@playwright/test'

import { idOf, json } from './support/workflow'

test('a real Entra callback denies an unassigned account without a redirect loop', async ({ page }) => {
  await page.goto('/')
  await expect(page.getByRole('heading', { name: 'Choose a test account' })).toBeVisible()
  await page.getByRole('link', { name: 'Unassigned account' }).click()
  await expect(page.getByText('Your Microsoft account has no APEX Load access.')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Sign in with Microsoft' })).toBeVisible()
  await expect(page.getByRole('heading', { name: 'Choose a test account' })).toHaveCount(0)
})

test('a mapped account signs in and signs out through the Microsoft provider', async ({ page }) => {
  await page.goto('/?signed_out=1')
  await expect(page.getByText('You signed out of APEX Load.')).toBeVisible()
  await page.getByRole('button', { name: 'Sign in with Microsoft' }).click()
  await page.getByRole('link', { name: 'Assigned account', exact: true }).click()
  await expect.poll(async () => {
    const state = await page.request.get('/api/v1/auth/me')
    return (await state.json()).authenticated
  }).toBe(true)
  await page.getByRole('button', { name: /^Open account controls for / }).click()
  const [logout] = await Promise.all([
    page.waitForResponse(response => new URL(response.url()).pathname === '/api/v1/auth/logout' && response.request().method() === 'POST'),
    page.getByRole('button', { name: 'Sign out', exact: true }).click(),
  ])
  expect(logout.ok()).toBe(true)
  await expect(page).toHaveURL(/signed_out=1/)
  await expect(page.getByText('You signed out of APEX Load.')).toBeVisible()
  const after = await page.request.get('/api/v1/auth/me')
  expect((await after.json()).authenticated).toBe(false)
  expect((await page.request.get('/api/v1/projects')).status()).toBe(401)
})

test('an Entra administrator creates a directory mapping in Access', async ({ page }) => {
  await page.goto('/#/access?accessView=directory-mappings')
  await page.getByRole('link', { name: 'Assigned account', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Directory mappings', exact: true })).toBeVisible()
  await page.getByRole('button', { name: 'Create mapping' }).click()
  const form = page.getByRole('group', { name: 'Create mapping' })
  await form.getByRole('combobox', { name: 'Source', exact: true }).selectOption('app_role')
  await form.getByLabel('App role value').fill('Fixture.Reporting')
  await form.getByLabel('Display name').fill('Fixture reporting')
  await form.getByRole('combobox', { name: 'Scope', exact: true }).selectOption('global')
  await form.getByRole('combobox', { name: 'Role', exact: true }).selectOption('viewer')
  await form.getByRole('button', { name: 'Create', exact: true }).click()
  await expect(page.getByText('Fixture reporting', { exact: true })).toBeVisible()
})

test('a delegated Entra administrator switches domains and edits only manageable grants', async ({ page }) => {
  await page.goto('/#/access?accessView=directory-mappings')
  await page.getByRole('link', { name: 'Delegated account' }).click()
  await expect(page.getByRole('heading', { name: 'Directory mappings', exact: true })).toBeVisible()
  await page.getByRole('button', { name: 'Expand sidebar' }).click()
  await page.getByRole('button', { name: /^Workspace context\./ }).click()
  await page.getByRole('button', { name: /^Select project\./ }).click()
  const operations = page.getByRole('group', { name: 'Fixture Operations' })
  const retail = page.getByRole('group', { name: 'Fixture Retail' })
  await expect(operations.getByRole('button', { name: 'Fixture Billing' })).toBeVisible()
  await expect(operations.getByRole('button', { name: 'Fixture Payroll' })).toHaveCount(0)
  await retail.getByRole('button', { name: 'Fixture Checkout' }).click()
  await expect(page.getByRole('button', { name: 'Select domain. Current domain: Fixture Retail' })).toBeVisible()
  await page.getByRole('button', { name: 'Select project. Current project: Fixture Checkout' }).click()
  await operations.getByRole('button', { name: 'Fixture Billing' }).click()
  await expect(page.getByRole('button', { name: 'Select project. Current project: Fixture Billing' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Select domain. Current domain: Fixture Operations' })).toBeVisible()
  expect((await page.request.get('/api/v1/projects/fixture-payroll')).status()).toBe(403)

  const mapping = page.locator('.access-panel-header').filter({ hasText: 'Fixture delegated administrator' })
  await expect(mapping.getByText('1 grant managed elsewhere')).toBeVisible()
  await mapping.getByRole('button', { name: 'Edit', exact: true }).click()
  const form = page.getByRole('group', { name: 'Edit mapping' })
  await form.getByRole('button', { name: 'Add grant' }).click()
  const grant = form.getByRole('group', { name: 'Grant 2' })
  await grant.getByLabel('Project ID').fill('fixture-checkout')
  await form.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(mapping.getByText('Fixture Checkout · Viewer', { exact: true })).toBeVisible()
  await expect(mapping.getByText('1 grant managed elsewhere')).toBeVisible()
})

test('the Entra project picker reflects changed grants within the same session', async ({ page, browser, baseURL }) => {
  await page.goto('/')
  await page.getByRole('link', { name: 'Delegated account' }).click()
  await expect(page.getByRole('button', { name: /^Open account controls for / })).toBeVisible()
  const script = idOf(await json(await page.request.post('/api/v1/scripts', { data: { project_id: 'fixture-checkout', script: {
    name: 'Retained Entra draft', version: '1.0', protocol: 'http', config: { base_url: 'https://fixture.example' },
    actions: [{ name: 'Read draft', type: 'request', method: 'GET', target: '/original' }],
  } } })))
  await page.goto(`/#/scripts?mode=edit&scriptId=${script}&projectId=fixture-checkout`)
  await page.getByRole('navigation', { name: 'Script outline' }).getByRole('treeitem', { name: /Read draft.*GET/ }).click()
  const draft = page.locator('.author-main-action').getByLabel('Target (URL or path)', { exact: true })
  await draft.fill('/unsaved')
  await page.getByRole('button', { name: 'Expand sidebar' }).click()
  await page.getByRole('button', { name: /^Workspace context\./ }).click()
  await page.getByRole('button', { name: /^Select project\./ }).click()
  const operations = page.getByRole('group', { name: 'Fixture Operations' })
  await expect(operations.getByRole('button', { name: 'Fixture Billing' })).toBeVisible()
  await expect(operations.getByRole('button', { name: 'Fixture Payroll' })).toHaveCount(0)

  const admin = await browser.newContext({ baseURL, ignoreHTTPSErrors: true })
  try {
    const adminPage = await admin.newPage()
    await adminPage.goto('/')
    await adminPage.getByRole('link', { name: 'Assigned account', exact: true }).click()
    await expect(adminPage.getByRole('button', { name: /^Open account controls for / })).toBeVisible()
    const path = '/api/v1/auth/directory-mappings/fixture-delegation'
    const mapping = await adminPage.request.get(path)
    expect(mapping.ok()).toBe(true)
    const revision = mapping.headers().etag
    expect(revision).toBeTruthy()
    const edited = await adminPage.request.patch(path, {
      headers: { 'If-Match': revision },
      data: { add: [{ scope_type: 'project', scope_id: 'fixture-payroll', role: 'viewer' }], remove: ['fixture-billing-viewer'] },
    })
    expect(edited.ok()).toBe(true)
    await page.evaluate(() => window.dispatchEvent(new Event('apexload:auth-status-refresh')))
    await expect(operations.getByRole('button', { name: 'Fixture Payroll' })).toBeVisible()
    await expect(operations.getByRole('button', { name: 'Fixture Billing' })).toHaveCount(0)
    await expect(draft).toHaveValue('/unsaved')
  } finally {
    await admin.close()
  }
})
