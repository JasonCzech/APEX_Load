import { test, expect, json } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

test('Access policy navigation keeps the requested body through links and reloads', async ({
  page,
  request,
}) => {
  const workspace = await createWorkspace(request)
  await page.goto(`/#/access?accessView=users&${scopeQuery(workspace)}`)
  const nav = page.getByRole('navigation', { name: 'Access administration' })
  await expect(nav.getByRole('button', { name: /^Users\s+\d+/ })).toBeVisible()
  expect(await nav.evaluate(el => Array.from(el.querySelectorAll('a, button')).every(item => item.scrollWidth <= item.clientWidth + 1))).toBe(true)
  for (const label of [
    'Authentication',
    'Import credential policy',
    'Roles & access matrix',
    'Project redaction rules',
  ]) {
    await nav.getByRole('link', { name: label, exact: true }).click()
    await expect(nav.getByRole('link', { name: /^Users\s+\d+/ })).toBeVisible()
    if (label === 'Roles & access matrix') {
      await expect(page.getByRole('table', { name: 'Built-in role matrix', exact: true })).toBeVisible()
      await expect(page.getByRole('table', { name: 'Current session effective access', exact: true })).toBeVisible()
      await expect(page.getByRole('heading', { name: 'Role permissions preview', exact: true })).toBeVisible()
    }
    await nav.getByRole('link', { name: 'Domain feature policy', exact: true }).click()
    await expect(page.locator('#settings-section-feature-access')).toBeVisible()
    await expect(page.locator('#settings-section-general')).toBeHidden()
    await expect(page.getByText('Loading feature policy permissions…')).toBeHidden()
    await expect(page.getByRole('navigation', { name: 'Settings sections' })).toBeHidden()
  }
  await page.reload()
  await expect(page.locator('#settings-section-feature-access')).toBeVisible()
  // Project secrets is listed here and lives in Shared assets.
  await nav.getByRole('link', { name: /^Project secrets/ }).click()
  await expect(page).toHaveURL(/#\/shared-assets\?section=secrets/)
  await expect(page.getByRole('heading', { name: 'Secrets', exact: true, level: 2 })).toBeVisible()
  const returnToAccess = page.getByRole('link', { name: 'Return to Access', exact: true })
  await expect(returnToAccess).toBeVisible()
  await returnToAccess.click()
  await expect(page.locator('#settings-section-feature-access')).toBeVisible()
  await nav.getByRole('link', { name: /^Service accounts/ }).click()
  await page.getByRole('tab', { name: 'Create service account', exact: true }).click()
  await expect(page).toHaveURL(/accessView=create-account/)
  await expect(page.locator('.access-inspector')).toHaveCount(0)
  await expect(page.getByRole('button', { pressed: true }).first()).toBeVisible()
  await expect(page.getByLabel(`Role for ${workspace.label} project`)).toBeVisible()
  await page.reload()
  await expect(page.getByRole('tab', { name: 'Create service account', exact: true })).toHaveAttribute(
    'aria-selected',
    'true',
  )
  await page.setViewportSize({ width: 720, height: 1000 })
  const expandAccessNav = page.getByRole('button', { name: 'Expand Access navigation' })
  await expect(expandAccessNav).toBeVisible()
  await expandAccessNav.click()
  await expect(page.getByRole('button', { name: 'Collapse Access navigation' })).toHaveAttribute('aria-expanded', 'true')
  await expect(page.getByRole('navigation', { name: 'Access administration' })).toBeVisible()
  expect(await nav.evaluate(el => Array.from(el.querySelectorAll('a, button')).every(item => item.scrollWidth <= item.clientWidth + 1))).toBe(true)
  await page.keyboard.press('Escape')
  await expect(expandAccessNav).toBeFocused()
  await expect(expandAccessNav).toHaveAttribute('aria-expanded', 'false')

  // Opening the drawer and clicking Service accounts from create-account returns to Existing accounts, closes drawer, and moves focus cleanly.
  await expandAccessNav.click()
  await nav.getByRole('button', { name: /^Service accounts/ }).click()
  await expect(page).toHaveURL(/accessView=accounts/)
  await expect(expandAccessNav).toHaveAttribute('aria-expanded', 'false')
  await page.getByRole('tab', { name: 'Create service account', exact: true }).click()
  await expect(page).toHaveURL(/accessView=create-account/)

  await page.getByLabel(`Role for ${workspace.label} project`).scrollIntoViewIfNeeded()
  await page.screenshot({ path: 'test-results/access-create-narrow.png', animations:'disabled' })
  await page.getByRole('button', { name: 'Create account', exact: true }).click()
  const issued = page.getByRole('dialog', { name: 'API key created', exact: true })
  await expect(issued).toBeVisible()
  await expect(issued.getByRole('button', { name: 'Copy key', exact: true })).toBeFocused()
  await expect(issued.locator('.access-issued-examples')).toContainText(new URL(page.url()).origin)
  await page.keyboard.press('Escape')
  await expect(issued.getByRole('button', { name: 'Close without copying', exact: true })).toBeVisible()
  await expect(issued.getByRole('button', { name: 'Close without copying', exact: true })).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(issued.getByRole('button', { name: 'Close without copying', exact: true })).toHaveCount(0)
  await expect(issued.getByRole('button', { name: 'Copy key', exact: true })).toBeFocused()
  await issued.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(issued.getByRole('button', { name: 'Close without copying', exact: true })).toBeVisible()
  await issued.getByRole('button', { name: 'Close without copying', exact: true }).click()
  await expect(page.getByRole('tab', { name: 'Existing accounts', exact: true })).toHaveAttribute('aria-selected', 'true')
  const firstEditButton = page.locator('.access-accounts-table tbody tr').first().getByRole('button', { name: /^Edit / })
  await firstEditButton.click()
  await expect(page.locator('#access-account-editor')).toBeVisible()
  await expect(page.locator('#access-account-editor').getByRole('heading', { name: 'Edit account', exact: true })).toBeFocused()
  await expect(page.locator('#access-account-details input')).toHaveCount(0)
  const editContact = page.locator('#access-account-editor').getByLabel('Contact email', { exact: true })
  await editContact.fill('not-an-email')
  await expect(page.locator('#access-account-editor').getByText('Enter a valid email address.')).toHaveCount(0)
  await editContact.blur()
  await expect(page.locator('#access-account-editor').getByText('Enter a valid email address.')).toBeVisible()
  await page.locator('#access-account-editor').getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(page.locator('#access-account-editor')).toHaveCount(0)
})

test('Access history loads older events beyond 50 into the same table and downloads all matching events', async ({ page, request }) => {
  test.setTimeout(90_000)
  const workspace = await createWorkspace(request)
  const user = await json(
    await request.post('/api/v1/auth/users', {
      data: { subject: `access-history-${Date.now()}`, display_name: 'History fixture' },
    }),
  )
  const id = String(user.id)
  for (let i = 0; i < 56; i++)
    await json(
      await request.post(`/api/v1/auth/users/${id}/bindings`, {
        data: { scope_type: 'project', scope_id: workspace.projectId, role: i % 2 ? 'viewer' : 'editor' },
      }),
    )
  await page.goto(`/#/access?setting=audit&${scopeQuery(workspace)}`)
  await expect(page).toHaveURL(/accessView=events/)
  await page.getByPlaceholder('auth.user.create').fill('auth.user.binding.create')
  await page.getByRole('button', { name: 'Apply filters', exact: true }).click()
  const tableWrap = page.locator('.access-table-wrap')
  await expect(page.locator('.access-load-older')).toContainText(/Showing \d+ matching events? · scroll for older/)
  const rows = page.getByRole('table', { name: 'Audit events', exact: true }).locator('tbody tr')
  const firstIds = await rows.count()
  // Older batches append to the same scrolling table; there is no page pager.
  await expect(page.getByRole('button', { name: 'Next events', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Load older events', exact: true })).toHaveCount(0)
  const allLoaded = page.locator('.access-load-older').getByText(/^All \d+ matching events loaded$/)
  for (let batch = 0; batch < 5 && (await allLoaded.count()) === 0; batch++) {
    const before = await rows.count()
    await tableWrap.evaluate((el) => {
      el.scrollTop = el.scrollHeight
      el.dispatchEvent(new Event('scroll'))
    })
    await expect.poll(() => rows.count()).toBeGreaterThan(before)
  }
  await expect(allLoaded).toBeVisible()
  expect(await rows.count()).toBeGreaterThan(50)
  const downloadPromise = page.waitForEvent('download')
  await page.getByRole('button', { name: 'Export all matching events CSV', exact: true }).click()
  const download = await downloadPromise
  const stream = await download.createReadStream()
  const chunks: Buffer[] = []
  if (stream) for await (const chunk of stream) chunks.push(Buffer.from(chunk))
  const csv = Buffer.concat(chunks).toString('utf8')
  expect(csv.split('\n').filter((line) => line.includes('auth.user.binding.create')).length).toBeGreaterThan(
    50,
  )
  expect(firstIds).toBe(50)
  await page.getByRole('tab', { name: 'Usage by user', exact: true }).click()
  await expect(page).toHaveURL(/accessView=usage/)
  await expect(page.getByRole('button', { name: 'Export usage CSV', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Export all matching events CSV', exact: true })).toHaveCount(
    0,
  )
  await page.goBack()
  await expect(page.getByRole('tab', { name: 'Events', exact: true })).toHaveAttribute(
    'aria-selected',
    'true',
  )
  await expect(page.getByPlaceholder('auth.user.create')).toHaveValue('auth.user.binding.create')
})

test('Access review opens remediation and renders long identities at narrow widths', async ({
  page,
  request,
}) => {
  const workspace = await createWorkspace(request)
  const name = `Access review ${Date.now()} long identity requiring entitlement review`
  const subject = `access-review-${Date.now()}`
  await json(
    await request.post('/api/v1/auth/users', {
      data: { subject, display_name: name },
    }),
  )
  await page.goto(`/#/access?accessView=review&${scopeQuery(workspace)}`)
  await expect(page.getByRole('link', { name: 'Open Roles & access matrix', exact: true })).toBeVisible()
  const row = page.locator('.access-review tbody tr').filter({ hasText: name })
  await expect(row).toContainText('Review recommended')
  await page.setViewportSize({ width: 720, height: 1000 })
  await page.screenshot({ path: 'test-results/access-review-narrow.png', animations:'disabled' })
  await row.getByRole('button', { name: `Inspect user ${name}`, exact: true }).click()
  await expect(page).toHaveURL(/accessView=users/)
  await expect(page.locator('.access-inspector')).toContainText(name)
  await expect(page.getByPlaceholder('name, email, role, scope')).toHaveValue(subject)
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.getByRole('button', { name: 'Collapse right sidebar', exact: true }).click()
  const table = page.locator('.access-users-table')
  await expect.poll(() => table.evaluate(element => {
    const wrapper = element.closest('.access-table-wrap')!
    return wrapper.scrollWidth <= wrapper.clientWidth
  })).toBe(true)
  await page.screenshot({ path: 'test-results/access-users-desktop.png', animations: 'disabled' })
  await page.getByRole('navigation', { name: 'Access administration' }).getByRole('button', { name: /^Audit & review/ }).click()
  await page.getByRole('tab', { name: 'Access review', exact: true }).click()
  const accountName = `Later review account ${Date.now()}`
  await json(await request.post('/api/v1/auth/service-accounts', { data: {
    name: accountName, global_roles: ['viewer'], scopes: ['results:read'],
  } }))
  await page.locator('.access-review').getByRole('button', { name: 'Refresh', exact: true }).click()
  const accountRow = page.locator('.access-review tbody tr').filter({ hasText: accountName })
  await accountRow.getByRole('button', { name: `Inspect account ${accountName}`, exact: true }).click()
  await expect(page.locator('.access-inspector')).toContainText(accountName)
})

test('Access right rail supports Details, contextual Help, Configured jumps, and responsive layouts', async ({
  page,
  request,
}) => {
  const workspace = await createWorkspace(request)
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(`/#/access?accessView=users&${scopeQuery(workspace)}`)

  const rail = page.getByTestId('access-right-rail')
  await expect(rail).toBeVisible()
  const nav = page.getByRole('navigation', { name: 'Access administration' })
  const main = page.locator('.section-layout-main')

  // Wide desktop (1440x900): 3-column layout and viewport-bounded right rail.
  await expect.poll(async () => {
    const [navBox, mainBox, railBox] = await Promise.all([
      nav.boundingBox(),
      main.boundingBox(),
      rail.boundingBox(),
    ])
    return Boolean(
      navBox && mainBox && railBox
      && navBox.x + navBox.width <= mainBox.x + 2
      && mainBox.x + mainBox.width <= railBox.x + 2
      && railBox.y + railBox.height <= 900,
    )
  }).toBe(true)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)

  await expect(rail.getByRole('tab', { name: 'Details', exact: true })).toHaveAttribute('aria-selected', 'true')

  // Focusing a center control auto-switches Details -> Help and shows field guidance.
  await page.getByPlaceholder('name, email, role, scope').click()
  await expect(rail.getByRole('tab', { name: 'Help', exact: true })).toHaveAttribute('aria-selected', 'true')
  const fieldHelp = rail.getByTestId('settings-field-help')
  await expect(fieldHelp).toBeVisible()
  await expect(fieldHelp).toContainText('User Directory Filters')

  await rail.getByRole('button', { name: 'Panel overview', exact: true }).click()
  await expect(rail.getByTestId('settings-panel-help')).toContainText('Users')

  // Clicking a table row switches Help back to Details.
  await page.locator('.access-users-table tbody tr .access-row-primary').first().click()
  await expect(rail.getByRole('tab', { name: 'Details', exact: true })).toHaveAttribute('aria-selected', 'true')
  await expect(page.locator('#access-user-details')).toBeVisible()

  // Cross-host jump from AccessPage Configured -> SettingsPage accessSettings Authentication view.
  await rail.getByRole('tab', { name: /Configured/ }).click()
  const configuredPanel = rail.getByTestId('settings-configured-panel')
  await configuredPanel.getByRole('searchbox', { name: 'Filter configured access settings' }).fill('Access Control Mode')
  await configuredPanel.locator('[data-setting-entry="auth.mode"] button.settings-configured-jump').click()

  await expect(page).toHaveURL(/setting=authentication/)
  await expect(rail.getByRole('tab', { name: 'Details', exact: true })).toHaveCount(0)
  await expect(rail.getByRole('tab', { name: /Configured/ })).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByLabel('Access Control Mode', { exact: true })).toBeFocused()
  await expect(configuredPanel.locator('[data-setting-entry="auth.mode"]')).toHaveClass(/selected/)
  await rail.getByRole('tab', { name: 'Help', exact: true }).click()
  await expect(rail.getByTestId('settings-field-help')).toContainText('auth.mode')

  // Collapse persists across reload, then restore.
  await rail.getByRole('button', { name: 'Collapse right sidebar', exact: true }).click()
  await expect(rail).toBeHidden()
  await page.reload()
  const restoreBtn = page.getByRole('button', { name: 'Expand right sidebar', exact: true })
  await expect(restoreBtn).toBeVisible()
  await restoreBtn.click()
  await expect(rail).toBeVisible()

  // Navigate back to Access Users view via the shared left nav and verify Details preference restores across !hasDetailsTab field selection.
  await nav.getByRole('link', { name: /^Users\s+\d+/ }).click()
  await expect(page).toHaveURL(/accessView=users/)
  await expect(main).toBeVisible()
  await page.locator('.access-users-table tbody tr .access-row-primary').first().click()
  await expect(rail.getByRole('tab', { name: 'Details', exact: true })).toHaveAttribute('aria-selected', 'true')
  await page.getByRole('tab', { name: 'Onboard users', exact: true }).click()
  await expect(rail.getByRole('tab', { name: 'Details', exact: true })).toHaveCount(0)
  await page.getByPlaceholder('oidc-subject-or-upstream-user').click()
  await expect(rail.getByTestId('settings-field-help')).toContainText('access.users.subject')
  await page.getByRole('tab', { name: 'Existing users', exact: true }).click()
  await expect(rail.getByRole('tab', { name: 'Details', exact: true })).toHaveAttribute('aria-selected', 'true')

  await nav.getByRole('link', { name: 'Authentication', exact: true }).click()
  await expect(page).toHaveURL(/setting=authentication/)
  await page.getByLabel('Access Control Mode', { exact: true }).focus()
  await expect(rail.getByTestId('settings-field-help')).toContainText('auth.mode')
  await nav.getByRole('link', { name: /^Users\s+\d+/ }).click()
  await expect(page).toHaveURL(/accessView=users/)
  await expect(rail.getByRole('tab', { name: 'Details', exact: true })).toHaveAttribute('aria-selected', 'true')

  // Medium desktop (1200x900): left nav remains sticky beside main, right rail stacks below main.
  await page.setViewportSize({ width: 1200, height: 900 })
  await expect.poll(async () => {
    const [mainBox, railBox] = await Promise.all([main.boundingBox(), rail.boundingBox()])
    return Boolean(mainBox && railBox && railBox.y >= mainBox.y + mainBox.height - 2)
  }).toBe(true)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)

  // Narrow viewport (720x1000): single-column stack without horizontal document overflow.
  await page.setViewportSize({ width: 720, height: 1000 })
  await expect.poll(async () => {
    const [mainBox, railBox] = await Promise.all([main.boundingBox(), rail.boundingBox()])
    return Boolean(mainBox && railBox && railBox.y >= mainBox.y + mainBox.height - 2)
  }).toBe(true)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
})
