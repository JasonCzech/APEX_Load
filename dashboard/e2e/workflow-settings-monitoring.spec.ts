import { createServer } from 'node:http'
import { type AddressInfo } from 'node:net'
import { test, expect, login } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

test.beforeEach(async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
})

for (const width of [1024, 1280, 1440]) {
  test(`Settings navigation and canonical editors at ${width}px`, async ({ page }) => {
    const workspace = await createWorkspace(page.context().request)
    await page.setViewportSize({ width, height: 1000 })
    await page.goto(`/#/settings?setting=grafana&${scopeQuery(workspace)}`)
    await page.reload()
    await expect(page.getByRole('heading', { name: 'Grafana', exact: true })).toBeVisible()
    // The settings scope is shown in the top bar (pages start with their cards).
    await expect(page.locator('.main-topbar').getByText('Applies to: Entire deployment', { exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: /Reset.*Defaults/ })).toBeHidden()
    const browse = page.getByRole('button', { name: 'Expand Settings navigation' })
    if (await browse.isVisible()) await browse.click()
    await page.getByRole('searchbox', { name: 'Find settings' }).fill('OpenSearch')
    await page.getByRole('navigation', { name: 'Settings sections' }).getByRole('button', { name: 'OpenSearch', exact: true }).click()
    await expect(page).toHaveURL(/setting=opensearch/)
    await expect(page.getByRole('heading', { name: 'OpenSearch', exact: true })).toBeVisible()
    if (width <= 1100) await expect(page.locator('#settings-destination-title')).toBeFocused()
    await page.goBack()
    await expect(page.getByRole('heading', { name: 'Grafana', exact: true })).toBeVisible()
    expect(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('projectId')).toBe(workspace.projectId)
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
    await page.goto(`/#/settings?setting=pools&${scopeQuery(workspace)}`)
    await page.getByRole('button', { name: 'New pool', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: 'New pool', exact: true })
    await expect(dialog).toBeVisible()
    await expect(dialog.getByText('Advanced lifecycle & admission policy', { exact: true })).toBeVisible()
    expect(await dialog.evaluate(element => {
      const heading = element.querySelector('h3')!
      const rect = heading.getBoundingClientRect()
      return element.contains(document.elementFromPoint(rect.left + 2, rect.top + rect.height / 2)) && getComputedStyle(element).backgroundColor !== 'rgba(0, 0, 0, 0)'
    })).toBe(true)
    await dialog.getByRole('button', { name: 'Cancel', exact: true }).click()
    await page.goto(`/#/monitoring?category=alerts&${scopeQuery(workspace)}`)
    await expect(page.getByRole('tab', { name: /Alerts/ })).toHaveAttribute('aria-selected', 'true')
    await page.locator('.monitoring-main').getByRole('link', { name: 'Notification routes', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'Notification routes', exact: true })).toBeVisible()
    await page.getByRole('link', { name: 'Return to Monitoring', exact: true }).click()
    await expect(page.getByRole('tab', { name: /Alerts/ })).toHaveAttribute('aria-selected', 'true')
    await page.goto(`/#/access?setting=redaction&${scopeQuery(workspace)}`)
    await page.getByText('Validate rules and preview redaction', { exact: true }).click()
    await page.getByRole('button', { name: 'Validate and preview', exact: true }).click()
    await expect(page.getByLabel('Redacted sample', { exact: true })).toContainText('[REDACTED]')
  })
}

test('settings destination navigation preserves unsaved edits until explicitly discarded', async ({ page }) => {
  const workspace = await createWorkspace(page.context().request)
  await page.goto(`/#/settings?setting=grafana&${scopeQuery(workspace)}`)
  await page.reload()
  await page.getByRole('textbox', { name: 'Grafana server URL' }).fill('https://draft.example.test')
  await page.getByRole('navigation', { name: 'Settings sections' }).getByRole('button', { name: 'APEX platform graphs', exact: true }).click()
  await expect(page.getByRole('dialog')).toBeVisible()
  await page.getByRole('button', { name: 'Keep editing', exact: true }).click()
  await expect(page.getByRole('textbox', { name: 'Grafana server URL' })).toHaveValue('https://draft.example.test')
  await page.getByRole('navigation', { name: 'Settings sections' }).getByRole('button', { name: 'APEX platform graphs', exact: true }).click()
  await page.getByRole('button', { name: 'Discard changes', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'APEX platform graphs', exact: true })).toBeVisible()
  await page.goBack()
  await expect(page.getByRole('textbox', { name: 'Grafana server URL' })).not.toHaveValue('https://draft.example.test')

  // Narrow drawer stays open while dirty-navigation confirmation is active, restores focus on Keep editing, and collapses + focuses title on Discard.
  await page.setViewportSize({ width: 1024, height: 1000 })
  await page.goto(`/#/settings?setting=grafana&${scopeQuery(workspace)}`)
  await page.getByRole('textbox', { name: 'Grafana server URL' }).fill('https://narrow-draft.example.test')
  await page.getByRole('button', { name: 'Expand Settings navigation' }).click()
  const nav = page.locator('#settings-task-navigation')
  await expect(nav).toHaveClass(/is-open/)
  const platformGraphsBtn = nav.getByRole('button', { name: 'APEX platform graphs', exact: true })
  await platformGraphsBtn.click()
  await expect(page.getByRole('dialog')).toBeVisible()
  await expect(nav).toHaveClass(/is-open/)
  await page.getByRole('button', { name: 'Keep editing', exact: true }).click()
  await expect(nav).toHaveClass(/is-open/)
  await expect(platformGraphsBtn).toBeFocused()
  await expect(page.getByRole('textbox', { name: 'Grafana server URL' })).toHaveValue('https://narrow-draft.example.test')
  await platformGraphsBtn.click()
  await page.getByRole('button', { name: 'Discard changes', exact: true }).click()
  await expect(nav).not.toHaveClass(/is-open/)
  await expect(page.locator('#settings-destination-title')).toHaveText('APEX platform graphs')
  await expect(page.locator('#settings-destination-title')).toBeFocused()

  // Navigating from Settings -> Access via the narrow drawer must not let AppShell <main> overwrite #settings-destination-title focus.
  await page.getByRole('button', { name: 'Expand Settings navigation' }).click()
  await expect(nav).toHaveClass(/is-open/)
  await nav.getByRole('button', { name: /Access & Security/ }).click()
  await expect(page).toHaveURL(/#\/access/)
  await expect(page).toHaveURL(/setting=authentication/)
  await expect(page.locator('#settings-destination-title')).toHaveText('Authentication')
  await expect(page.locator('#settings-destination-title')).toBeFocused()
})

test('infrastructure guide, saved commitments and independent cancel work with keyboard navigation', async ({ page }) => {
  const workspace = await createWorkspace(page.context().request)
  await page.goto(`/#/settings?setting=allocations&${scopeQuery(workspace)}`)
  await page.reload()
  await page.getByText('Infrastructure setup guide', { exact: true }).focus()
  await page.keyboard.press('Enter')
  await expect(page.getByLabel('Execution environment')).toBeVisible()
  await page.getByLabel('Execution environment').selectOption('static')
  await expect(page.getByText('Create and assign a generator pool', { exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Capacity commitments' })).toBeVisible()
  await page.goto(`/#/settings?setting=grafana&${scopeQuery(workspace)}`)
  const url = page.getByRole('textbox', { name: 'Grafana server URL' })
  const original = await url.inputValue()
  await url.fill('https://pending.example.test')
  await expect(page.getByRole('region', { name: 'Pending deployment edits' })).toContainText('grafana')
  const cancel = page.getByRole('button', { name: 'Cancel deployment changes', exact: true })
  await cancel.focus(); await page.keyboard.press('Enter')
  await expect(url).toHaveValue(original)
  await expect(page.getByRole('region', { name: 'Pending deployment edits' })).toHaveCount(0)
})


test('project catalog edits, cancels and confirms deletion against persisted workspace data', async ({ page }) => {
  const workspace = await createWorkspace(page.context().request)
  await page.goto(`/#/settings?setting=projects&${scopeQuery(workspace)}`)
  await page.reload()
  const editor = page.getByRole('region', { name: 'Edit selected project' })
  const name = editor.getByRole('textbox', { name: 'Edit project name' })
  const original = await name.inputValue()
  await name.fill('Unsaved rename')
  await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(name).toHaveValue(original)
  const renamed = `${original} renamed`
  await name.fill(renamed)
  const saved = page.waitForResponse(response => response.url().includes(`/projects/${workspace.projectId}`) && response.request().method() === 'PUT')
  await editor.getByRole('button', { name: 'Save', exact: true }).click()
  expect((await saved).ok()).toBe(true)
  await page.reload()
  await expect(name).toHaveValue(renamed)
  await editor.getByRole('button', { name: 'Delete', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Delete Project', exact: true })
  await expect(dialog).toContainText(renamed)
  await dialog.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(name).toHaveValue(renamed)
  await editor.getByRole('button', { name: 'Delete', exact: true }).click()
  const deleted = page.waitForResponse(response => response.url().includes(`/projects/${workspace.projectId}`) && response.request().method() === 'DELETE')
  await dialog.getByRole('button', { name: 'Delete Project', exact: true }).click()
  expect((await deleted).ok()).toBe(true)
  await expect(dialog).toBeHidden()
  const response = await page.context().request.get(`/api/v1/projects?domain_id=${workspace.domainId}`)
  expect(response.ok()).toBe(true)
  expect((await response.json()).projects.map((project: { id: string }) => project.id)).not.toContain(workspace.projectId)
})

test('Settings search reveals and focuses each matching personal control', async ({ page }) => {
  const workspace = await createWorkspace(page.context().request)
  await page.setViewportSize({ width: 923, height: 1000 })
  await page.goto(`/#/settings?setting=projects&${scopeQuery(workspace)}`)
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Projects', exact: true })).toBeVisible()
  for (const [query, label] of [['dark', 'Dashboard Theme'], ['word wrap', 'Editor word wrap'], ['rows', 'Default rows per table'], ['motion', 'Motion']]) {
    const expand = page.getByRole('button', { name: 'Expand Settings navigation' })
    if (await expand.isVisible()) await expand.click()
    await page.getByRole('searchbox', { name: 'Find settings' }).fill(query)
    await page.getByRole('navigation', { name: 'Settings sections' }).getByRole('button', { name: 'Personal preferences', exact: true }).click()
    const control = page.getByRole('combobox', { name: label, exact: true })
    await expect(control).toBeFocused()
    await expect(control).toBeInViewport()
  }
  await page.goto(`/#/access?setting=authentication&${scopeQuery(workspace)}`)
  await expect(page.getByRole('heading', { name: 'Authentication', exact: true })).toBeVisible()
  const expandAccess = page.getByRole('button', { name: 'Expand Access navigation' })
  await expect(expandAccess).toBeVisible()
  await expandAccess.click()
  await expect(page.getByRole('navigation', { name: 'Access administration' })).toBeVisible()
  await expect(page.getByRole('navigation', { name: 'Settings sections' })).toBeHidden()
  await page.getByRole('button', { name: 'Settings', exact: true }).click()
  const expandSettings = page.getByRole('button', { name: 'Expand Settings navigation' })
  if (await expandSettings.isVisible()) await expandSettings.click()
  await page.getByRole('searchbox', { name: 'Find settings' }).fill('theme')
  await page.getByRole('navigation', { name: 'Settings sections' }).getByRole('button', { name: 'Personal preferences', exact: true }).click()
  await expect(page.getByRole('combobox', { name: 'Dashboard Theme', exact: true })).toBeFocused()
})

test('Settings -> AI agent saves endpoint settings, sealed API key, and verifies Connection OK', async ({ page }) => {
  let sawAuthHeader = ''
  const mockLLM = createServer((req, res) => {
    sawAuthHeader = String(req.headers.authorization || '')
    req.resume()
    res.setHeader('Content-Type', 'application/json')
    res.end(JSON.stringify({
      model: 'gpt-4o-mini',
      choices: [{ finish_reason: 'stop', message: { role: 'assistant', content: 'OK' } }],
    }))
  })
  await new Promise<void>(resolve => mockLLM.listen(0, '127.0.0.1', resolve))
  const mockURL = `http://127.0.0.1:${(mockLLM.address() as AddressInfo).port}/v1`

  try {
    await page.goto('/#/settings?setting=ai-agent')
    await expect(page.getByRole('heading', { name: 'AI agent', exact: true })).toBeVisible()

    const enableBox = page.getByRole('checkbox', { name: 'Enable AI agent', exact: true })
    if (!(await enableBox.isChecked())) {
      await enableBox.check()
    }
    await page.getByRole('textbox', { name: 'AI agent base URL', exact: true }).fill(mockURL)
    await page.getByRole('textbox', { name: 'AI agent model', exact: true }).fill('gpt-4o-mini')

    const saveSettingsResp = page.waitForResponse(r => r.url().includes('/api/v1/system/settings') && r.request().method() === 'PUT')
    await page.getByRole('button', { name: /Save pending/ }).click()
    expect((await saveSettingsResp).ok()).toBe(true)

    const keyInput = page.getByLabel('AI agent stored API key', { exact: true })
    await keyInput.fill('sk-e2e-secret-123')
    await expect(page.getByTestId('settings-right-rail')).not.toContainText('sk-e2e-secret-123')
    const saveKeyResp = page.waitForResponse(r => r.url().includes('/api/v1/integrations/ai-agent/credentials') && r.request().method() === 'PUT')
    await page.getByRole('button', { name: 'Save API key', exact: true }).click()
    expect((await saveKeyResp).ok()).toBe(true)
    await expect(keyInput).toHaveValue('')
    await keyInput.focus()
    await expect(page.getByTestId('settings-help-current-value')).toHaveText('Key saved')
    await expect(page.getByTestId('settings-right-rail')).not.toContainText('sk-e2e-secret-123')
    await expect(page.getByText(/Stored API key configured/)).toBeVisible()
    await expect(page.getByRole('button', { name: /Save pending/ })).toBeHidden()

    await page.getByRole('button', { name: 'Test connection', exact: true }).click()
    const resultBox = page.getByTestId('ai-agent-test-result')
    await expect(resultBox).toContainText('Connection OK')
    expect(sawAuthHeader).toBe('Bearer sk-e2e-secret-123')

    await page.reload()
    await expect(page.getByText(/Stored API key configured/)).toBeVisible()
    await expect(page.getByLabel('AI agent stored API key', { exact: true })).toHaveValue('')
  } finally {
    await page.context().request.delete('/api/v1/integrations/ai-agent/credentials').catch(() => {})
    const currentResp = await page.context().request.get('/api/v1/system/settings').catch(() => null)
    if (currentResp && currentResp.ok()) {
      const etag = currentResp.headers()['etag']
      const current = await currentResp.json()
      await page.context().request.put('/api/v1/system/settings', {
        headers: etag ? { 'If-Match': etag } : undefined,
        data: {
          ...current,
          ai_agent: {
            enabled: false,
            provider: 'openai_compatible',
            base_url: 'https://api.openai.com/v1',
            model: '',
            timeout_seconds: 30,
            max_tokens: 2048,
          },
        },
      }).catch(() => {})
    }
    mockLLM.closeAllConnections()
    await new Promise<void>((resolve, reject) => mockLLM.close(err => err ? reject(err) : resolve()))
  }
})

test('expanded read-only deployment groups fit cleanly inside the narrow Settings nav drawer', async ({ page }) => {
  await page.route('**/api/v1/auth/effective-access*', async route => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        enabled: true,
        authenticated: true,
        project_id: 'default',
        resources: [
          {
            id: 'system_configuration',
            name: 'System Configuration',
            description: 'Governance',
            operations: [
              { id: 'view_system', label: 'View settings', allowed: true, grant_source: 'global' },
              { id: 'manage_system', label: 'Manage system', allowed: false },
              { id: 'manage_projects', label: 'Manage projects', allowed: true, grant_source: 'global' },
            ],
          },
        ],
      }),
    })
  })
  await page.setViewportSize({ width: 1024, height: 1000 })
  await page.goto('/#/settings?setting=platform')
  const expand = page.getByRole('button', { name: 'Expand Settings navigation' })
  await expect(expand).toBeVisible()
  await expand.click()
  const nav = page.locator('#settings-task-navigation')
  await expect(nav).toHaveClass(/is-open/)
  const details = page.locator('details.settings-readonly-groups')
  await expect(details).toHaveAttribute('open', '')
  const fitsWithinDrawer = await nav.evaluate(navEl => {
    const navRect = navEl.getBoundingClientRect()
    const groups = Array.from(navEl.querySelectorAll<HTMLElement>('details.settings-readonly-groups > div'))
    if (groups.length < 2) return false
    return navEl.scrollWidth <= navEl.clientWidth + 1
      && groups.every(group => group.getBoundingClientRect().right <= navRect.right + 1)
  })
  expect(fitsWithinDrawer).toBe(true)
  const summary = details.locator(':scope > summary')
  expect(await summary.evaluate(el => getComputedStyle(el).display)).not.toBe('flex')
  await summary.click()
  await expect(details).not.toHaveAttribute('open', '')
  await summary.click()
  await expect(details).toHaveAttribute('open', '')
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
})

test('left section-nav siderails extend towards the visible window bottom or fit their contents', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.goto('/#/settings?setting=platform')

  const settingsNav = page.locator('#settings-task-navigation')
  await expect(settingsNav).toBeVisible()
  await expect.poll(async () => {
    const b = await settingsNav.boundingBox()
    return Boolean(b && b.y + b.height >= 755 && b.y + b.height <= 785)
  }).toBe(true)
  expect(await settingsNav.evaluate(el => el.scrollHeight > el.clientHeight)).toBe(true)

  // Shrink viewport height: rail shrinks dynamically to track the new window bottom.
  await page.setViewportSize({ width: 1280, height: 620 })
  await expect.poll(async () => {
    const b = await settingsNav.boundingBox()
    return Boolean(b && b.y + b.height >= 575 && b.y + b.height <= 605)
  }).toBe(true)

  // Scroll the main pane: rail sticks below the topbar (y ~84px = 20px scroller padding + 64px sticky top) and stays bounded above the bottom edge.
  const scrolledTop = await page.locator('.main-content').evaluate(el => {
    el.scrollTop = 200
    return el.scrollTop
  })
  expect(scrolledTop).toBeGreaterThanOrEqual(150)
  await expect.poll(async () => {
    const b = await settingsNav.boundingBox()
    return Boolean(b && b.y >= 60 && b.y <= 92 && b.y + b.height >= 575 && b.y + b.height <= 605)
  }).toBe(true)

  // Filter down to a few matches on a tall window: rail fits its contents instead of stretching.
  await page.setViewportSize({ width: 1280, height: 900 })
  await page.getByRole('searchbox', { name: 'Find settings' }).fill('retention')
  await expect.poll(async () => {
    const b = await settingsNav.boundingBox()
    return Boolean(b && b.height > 0 && b.height < 260 && b.y + b.height < 450)
  }).toBe(true)
  expect(await settingsNav.evaluate(el => el.scrollHeight <= el.clientHeight + 1)).toBe(true)

  // Shared assets (5 items) on a tall window: fits its contents tightly.
  await page.goto('/#/shared-assets')
  const sharedNav = page.locator('.shared-assets-navigation')
  await expect(sharedNav).toBeVisible()
  await expect.poll(async () => {
    const b = await sharedNav.boundingBox()
    return Boolean(b && b.height > 0 && b.height < 340 && b.y + b.height < 520)
  }).toBe(true)
  expect(await sharedNav.evaluate(el => el.scrollHeight <= el.clientHeight + 1)).toBe(true)

  // Access on a short window: extends near the bottom edge and scrolls internally.
  await page.setViewportSize({ width: 1280, height: 480 })
  await page.goto('/#/access')
  const accessNav = page.locator('.access-navigation')
  await expect(accessNav).toBeVisible()
  await expect.poll(async () => {
    const b = await accessNav.boundingBox()
    return Boolean(b && b.y + b.height >= 435 && b.y + b.height <= 465)
  }).toBe(true)
  expect(await accessNav.evaluate(el => el.scrollHeight > el.clientHeight)).toBe(true)
})

test('settings right companion rail provides contextual help, configured list search and jump, collapse persistence, and responsive stacking', async ({ page }) => {
  const workspace = await createWorkspace(page.context().request)
  const captureDir = process.env.APEXLOAD_E2E_CAPTURE_DIR
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(`/#/settings?setting=platform&${scopeQuery(workspace)}`)
  await expect(page.getByRole('heading', { name: 'Controller & runtime', exact: true })).toBeVisible()

  const rail = page.getByTestId('settings-right-rail')
  await expect(rail).toBeVisible()
  await expect(rail.getByTestId('settings-panel-help')).toContainText('Controller & runtime')

  // Verify 3-column desktop geometry, viewport bounding, and zero horizontal overflow.
  await expect.poll(async () => {
    const navBox = await page.locator('#settings-task-navigation').boundingBox()
    const mainBox = await page.locator('.settings-main').boundingBox()
    const railBox = await rail.boundingBox()
    return Boolean(
      navBox && mainBox && railBox
      && navBox.x + navBox.width <= mainBox.x + 2
      && mainBox.x + mainBox.width <= railBox.x + 2
      && railBox.y + railBox.height <= 900,
    )
  }).toBe(true)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)

  // Focus/click a setting control in the center panel -> contextual field help updates.
  const concurrentInput = page.getByLabel('Max Concurrent Tests', { exact: true })
  await concurrentInput.click()
  const fieldHelp = rail.getByTestId('settings-field-help')
  await expect(fieldHelp).toBeVisible()
  await expect(fieldHelp).toContainText('Max Concurrent Tests')
  await expect(fieldHelp.getByTestId('settings-help-default-value')).toHaveText('10')
  if (captureDir) {
    await page.screenshot({ path: `${captureDir}/settings_right_rail_help.png` })
  }

  // Return to panel overview.
  await rail.getByRole('button', { name: 'Panel overview', exact: true }).click()
  await expect(rail.getByTestId('settings-panel-help')).toContainText('Controller & runtime')

  // Edit a setting -> Configured tab tracks live unsaved value, supports search/filter & click-to-jump.
  await concurrentInput.fill('24')
  await rail.getByRole('tab', { name: /Configured/ }).click()
  const configuredPanel = rail.getByTestId('settings-configured-panel')
  await expect(configuredPanel.getByRole('button', { name: /Unsaved \(/ })).toBeVisible()
  await expect(configuredPanel.locator('[data-setting-entry="general.max_concurrent_tests"]')).toContainText('24')

  const filterInput = configuredPanel.getByRole('searchbox', { name: 'Filter configured settings' })
  await filterInput.fill('zzz-unmatched')
  await expect(configuredPanel).toContainText('No configured settings match.')
  await configuredPanel.getByRole('button', { name: 'Clear search', exact: true }).click()
  await expect(filterInput).toHaveValue('')
  await filterInput.fill('Error Rate')
  await expect(configuredPanel.locator('[data-setting-entry="thresholds.max_error_rate_pct"]')).toBeVisible()
  if (captureDir) {
    await page.screenshot({ path: `${captureDir}/settings_right_rail_configured.png` })
  }

  await configuredPanel.getByRole('button', { name: 'Max Error Rate (%)', exact: true }).click()
  await expect(page).toHaveURL(/setting=thresholds/)
  await expect(page.getByRole('heading', { name: 'Alert & stop policies', exact: true })).toBeVisible()
  await expect(page.getByLabel('Max Error Rate (%)', { exact: true })).toBeFocused()
  await expect(page.getByRole('region', { name: 'Pending deployment edits' })).toContainText('general')

  await page.getByRole('button', { name: 'Cancel deployment changes', exact: true }).click()
  await expect(page.getByRole('region', { name: 'Pending deployment edits' })).toHaveCount(0)

  // Populated phase-latency rule Jump focuses the first rule's <select>, not Add phase rule.
  await page.getByRole('button', { name: 'Add phase rule', exact: true }).click()
  await filterInput.fill('Phase latency')
  await configuredPanel.getByRole('button', { name: 'Phase latency rules', exact: true }).click()
  await expect(page.getByLabel('Phase rule 1 phase', { exact: true })).toBeFocused()
  await page.getByRole('button', { name: 'Cancel deployment changes', exact: true }).click()
  await expect(page.getByRole('region', { name: 'Pending deployment edits' })).toHaveCount(0)

  // Seed 2 webhooks, partially remove one, and verify real-Chromium Jump focuses Add Webhook (not Preview sample payload) plus Discard row clamping.
  const seededResp = await page.context().request.get('/api/v1/system/settings')
  expect(seededResp.ok()).toBe(true)
  const seededEtag = seededResp.headers()['etag']
  const seededSystem = await seededResp.json()
  try {
    const seedPut = await page.context().request.put('/api/v1/system/settings', {
      headers: seededEtag ? { 'If-Match': seededEtag } : undefined,
      data: {
        ...seededSystem,
        notifications: {
          ...seededSystem.notifications,
          webhooks: [
            { name: 'E2E Primary', format: 'slack', url: 'https://hooks.slack.com/services/T00/B00/ONE', enabled: true },
            { name: 'E2E Secondary', format: 'slack', url: 'https://hooks.slack.com/services/T00/B00/TWO', enabled: true },
          ],
        },
      },
    })
    expect(seedPut.ok()).toBe(true)

    await page.goto(`/#/settings?setting=notifications&${scopeQuery(workspace)}`)
    await page.reload()
    await expect(page.getByRole('heading', { name: 'Notification routes', exact: true })).toBeVisible()
    await page.locator('#settings-integrations-panel-notifications').getByRole('button', { name: 'Remove', exact: true }).nth(1).click()

    await rail.getByRole('tab', { name: /Configured/ }).click()
    await configuredPanel.getByRole('searchbox', { name: 'Filter configured settings' }).fill('')
    await configuredPanel.getByRole('button', { name: 'Removed notification routes', exact: true }).click()
    await expect(page.getByRole('button', { name: 'Add Webhook', exact: true })).toBeFocused()
    await expect(page.getByRole('button', { name: 'Preview sample payload', exact: true }).first()).not.toBeFocused()

    await page.getByRole('button', { name: 'Add Webhook', exact: true }).click()
    await page.getByRole('button', { name: 'Add Webhook', exact: true }).click()
    await page.locator('[data-setting-field="notifications.webhooks.url"][data-setting-row-index="2"] input').click()
    await rail.getByRole('tab', { name: /Help/ }).click()
    await expect(rail.getByTestId('settings-field-help')).toBeVisible()
    await page.getByRole('button', { name: 'Cancel deployment changes', exact: true }).click()
    await expect(rail.getByTestId('settings-field-help')).toHaveCount(0)
    await expect(rail.getByTestId('settings-panel-help')).toBeVisible()
  } finally {
    const cleanupGet = await page.context().request.get('/api/v1/system/settings').catch(() => null)
    if (cleanupGet && cleanupGet.ok()) {
      const cleanupEtag = cleanupGet.headers()['etag']
      const cleanupSystem = await cleanupGet.json()
      await page.context().request.put('/api/v1/system/settings', {
        headers: cleanupEtag ? { 'If-Match': cleanupEtag } : undefined,
        data: { ...cleanupSystem, notifications: { ...cleanupSystem.notifications, webhooks: seededSystem.notifications?.webhooks ?? [] } },
      }).catch(() => {})
    }
  }

  // Collapse and verify persistence across reload, then expand.
  await rail.getByRole('button', { name: 'Collapse right sidebar', exact: true }).click()
  await expect(rail).toBeHidden()
  const restoreBtn = page.getByRole('button', { name: 'Expand right sidebar', exact: true })
  await expect(restoreBtn).toBeVisible()
  await expect(restoreBtn).toContainText('Help & configured')
  await page.reload()
  await expect(page.getByRole('button', { name: 'Expand right sidebar', exact: true })).toBeVisible()
  await expect(rail).toBeHidden()
  await page.getByRole('button', { name: 'Expand right sidebar', exact: true }).click()
  await expect(rail).toBeVisible()

  // Medium desktop (1200x800): left rail in column 1, right rail stacks under center panel in column 2.
  await page.setViewportSize({ width: 1200, height: 800 })
  await expect.poll(async () => {
    const mainBox = await page.locator('.settings-main').boundingBox()
    const railBox = await rail.boundingBox()
    return Boolean(mainBox && railBox && railBox.y >= mainBox.y + mainBox.height - 2 && railBox.x >= mainBox.x - 2)
  }).toBe(true)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)

  // Narrow viewport (900x800): single-column stack and horizontal restore strip when collapsed.
  await page.setViewportSize({ width: 900, height: 800 })
  await expect.poll(async () => {
    const mainBox = await page.locator('.settings-main').boundingBox()
    const railBox = await rail.boundingBox()
    return Boolean(mainBox && railBox && railBox.y >= mainBox.y + mainBox.height - 2)
  }).toBe(true)
  await rail.getByRole('button', { name: 'Collapse right sidebar', exact: true }).click()
  const narrowRestore = page.getByRole('button', { name: 'Expand right sidebar', exact: true })
  await expect(narrowRestore).toBeVisible()
  const restoreBox = await narrowRestore.boundingBox()
  expect(Boolean(restoreBox && restoreBox.width > 200)).toBe(true)
  await narrowRestore.click()
  await expect(rail).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
})

test('system administrator views live controller instances in Settings', async ({ page }) => {
  const workspace = await createWorkspace(page.context().request)
  await page.goto(`/#/settings?setting=controllers&${scopeQuery(workspace)}`)
  await expect(page.getByRole('heading', { name: 'Controllers', exact: true })).toBeVisible()
  const region = page.getByRole('region', { name: 'Controller instances', exact: true })
  await expect(region).toBeVisible()
  await expect(region.getByRole('cell', { name: 'Primary', exact: true })).toBeVisible()
  await region.getByRole('button', { name: 'Refresh controllers', exact: true }).click()
  await expect(region.getByRole('cell', { name: 'Primary', exact: true })).toBeVisible()

  await expect(page.getByRole('heading', { name: 'Controller autoscaling & capacity thresholds', exact: true })).toBeVisible()
  await expect(region.getByText('Multi-controller scale-out is disabled')).toBeVisible()
  await expect(region.getByLabel('Max slots', { exact: true })).toBeDisabled()
})

test('system administrator inspects multi-controller load telemetry, confirms drain, and saves scaling settings', async ({ page }) => {
  const workspace = await createWorkspace(page.context().request)
  const scaleState = {
    desired_slots: 3,
    desired_replicas: 4,
    held_desired_replicas: 0,
    standbys: 1,
    max_slots: 4,
    draining_slots: [2],
    manual_drain_slots: [] as number[],
    retired_slots: [],
  }
  await page.route('**/api/v1/system/controllers', async route => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        generated_at: '2026-12-08T12:00:00Z',
        scale_out_enabled: true,
        autoscaling_enabled: true,
        scale_state: scaleState,
        controllers: [
          {
            id: 'ctrl-primary-0',
            internal_addr: '10.0.0.10:8080',
            build_version: '2.5.0',
            build_commit: 'abcdef1',
            execution_slot: 0,
            state: 'accepting',
            wrapping_key_status: 'healthy',
            load_score: 0.42,
            load_components: {
              cpu: 0.12,
              heap: 0.25,
              db_pool_wait: 0.18,
              fanout_lag: 0.04,
              websocket_clients: 0.10,
              metric_streams: 0.30,
              sessions: 0.42,
            },
            started_at: '2026-12-08T11:00:00Z',
            heartbeat_at: '2026-12-08T11:59:58Z',
            expires_at: '2026-12-08T12:00:18Z',
          },
          {
            id: 'ctrl-worker-1',
            internal_addr: '10.0.0.11:8080',
            build_version: '2.5.0',
            build_commit: 'abcdef1',
            execution_slot: 1,
            state: 'accepting',
            wrapping_key_status: 'healthy',
            load_score: 0.20,
            load_components: {
              cpu: 0.08,
              heap: 0.20,
              db_pool_wait: 0.05,
              fanout_lag: 0.01,
              websocket_clients: 0.06,
              metric_streams: 0.15,
              sessions: 0.20,
            },
            started_at: '2026-12-08T11:01:00Z',
            heartbeat_at: '2026-12-08T11:59:59Z',
            expires_at: '2026-12-08T12:00:19Z',
          },
          {
            id: 'ctrl-worker-2',
            internal_addr: '10.0.0.12:8080',
            build_version: '2.5.0',
            build_commit: 'abcdef1',
            execution_slot: 2,
            state: 'draining',
            wrapping_key_status: 'healthy',
            load_score: 0.15,
            started_at: '2026-12-08T11:02:00Z',
            heartbeat_at: '2026-12-08T11:59:59Z',
            expires_at: '2026-12-08T12:00:19Z',
          },
          {
            id: 'ctrl-standby-0',
            internal_addr: '10.0.0.13:8080',
            build_version: '2.5.0',
            build_commit: 'abcdef1',
            execution_slot: null,
            state: 'standby',
            wrapping_key_status: 'healthy',
            load_score: 0.02,
            started_at: '2026-12-08T11:03:00Z',
            heartbeat_at: '2026-12-08T11:59:59Z',
            expires_at: '2026-12-08T12:00:19Z',
          },
        ],
      }),
    })
  })
  await page.route('**/api/v1/system/controllers/slots/1/drain', async route => {
    scaleState.manual_drain_slots = [1]
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(scaleState) })
  })
  await page.goto(`/#/settings?setting=controllers&${scopeQuery(workspace)}`)
  const region = page.getByRole('region', { name: 'Controller instances', exact: true })
  await expect(region.getByText('ctrl-primary-0')).toBeVisible()
  await expect(region.getByText('ctrl-worker-1')).toBeVisible()
  await expect(region.getByText('ctrl-worker-2')).toBeVisible()
  await expect(region.getByText('ctrl-standby-0')).toBeVisible()
  await expect(region.getByText(/CPU: 12%/)).toBeVisible()
  await expect(region.getByText(/Memory: 25%/)).toBeVisible()
  await expect(region.getByText(/DB pool: 18%/)).toBeVisible()
  await expect(region.getByText(/Fan-out lag: 4%/)).toBeVisible()
  await expect(region.getByText(/Hosted sessions: 42%/)).toBeVisible()

  await region.getByRole('button', { name: 'Drain slot 1', exact: true }).click()
  const dialog = page.getByRole('alertdialog')
  await expect(dialog).toBeVisible()
  await dialog.getByRole('button', { name: 'Drain slot 1', exact: true }).click()
  await expect(region.getByRole('button', { name: 'Resume slot 1', exact: true }).first()).toBeVisible()

  await expect(region.getByLabel('Max slots', { exact: true })).toBeEnabled()
  await region.getByLabel('Max slots', { exact: true }).fill('4')
  await region.getByLabel('Standbys', { exact: true }).fill('1')
  await region.getByRole('button', { name: 'Save scaling settings', exact: true }).click()
  await expect(region.getByText('Controller scaling policy saved.')).toBeVisible()

  await page.reload()
  const reloadedRegion = page.getByRole('region', { name: 'Controller instances', exact: true })
  await expect(reloadedRegion.getByLabel('Max slots', { exact: true })).toHaveValue('4')
  await expect(reloadedRegion.getByLabel('Standbys', { exact: true })).toHaveValue('1')

  // Reset overrides so other specs keep clean default settings.
  await reloadedRegion.getByLabel('Max slots', { exact: true }).fill('')
  await reloadedRegion.getByLabel('Standbys', { exact: true }).fill('')
  await reloadedRegion.getByRole('button', { name: 'Save scaling settings', exact: true }).click()
  await expect(reloadedRegion.getByText('Controller scaling policy saved.')).toBeVisible()
})

test.describe('Settings › Metric SLAs', () => {
  // A default applies to every run on the controller, so whatever this test stores is removed again
  // (also after a failure), by a section-only PUT: the server keeps every section a PUT omits.
  const OWN_METRIC = 'jitter_ms'
  const removeOwnDefaults = async (request: import('@playwright/test').APIRequestContext) => {
    const current = await request.get('/api/v1/system/settings')
    if (!current.ok()) throw new Error(`system settings could not be read to remove the test's metric SLA default: HTTP ${current.status()}`)
    const defaults = ((await current.json()) as { metric_slas?: { defaults?: Array<{ metric?: string }> } }).metric_slas?.defaults ?? []
    const kept = defaults.filter(entry => entry.metric !== OWN_METRIC)
    if (kept.length === defaults.length) return
    const etag = current.headers()['etag']
    const cleared = await request.put('/api/v1/system/settings', { headers: etag ? { 'If-Match': etag } : undefined, data: { metric_slas: { defaults: kept } } })
    // A default left behind would be frozen into every later run on this controller.
    if (!cleared.ok()) throw new Error(`the test's metric SLA default could not be removed: HTTP ${cleared.status()}`)
  }
  test.beforeEach(async ({ page }) => { await removeOwnDefaults(page.context().request) })
  test.afterEach(async ({ page }) => { await removeOwnDefaults(page.context().request) })

  test('a system default is added, saved with the shared Save, kept after reload, and paired with Alert & stop policies', async ({ page }) => {
    const workspace = await createWorkspace(page.context().request)
    await page.setViewportSize({ width: 1440, height: 1000 })
    await page.goto(`/#/settings?setting=thresholds&${scopeQuery(workspace)}`)
    await page.reload()
    const nav = page.getByRole('navigation', { name: 'Settings sections' })

    // "sla" finds both the live alert policies and the pass/fail limits.
    await page.getByRole('searchbox', { name: 'Find settings' }).fill('sla')
    await expect(nav.getByRole('button', { name: 'Alert & stop policies', exact: true })).toBeVisible()
    await expect(nav.getByRole('button', { name: 'Metric SLAs', exact: true })).toBeVisible()
    await page.getByRole('searchbox', { name: 'Find settings' }).fill('')

    // The two panels say what each is for and link to each other.
    await expect(page.getByText('These never decide a run\'s pass or fail verdict.', { exact: false })).toBeVisible()
    await page.getByRole('button', { name: 'Set pass/fail limits in Metric SLAs', exact: true }).click()
    await expect(page).toHaveURL(/setting=metric-slas/)
    await expect(page.getByRole('heading', { name: 'Metric SLAs', exact: true })).toBeVisible()
    const panel = page.locator('#settings-section-metric-slas')
    await expect(panel.getByText('They never alert or stop a run.', { exact: false })).toBeVisible()

    // Add a default: the row opens, and its one-line summary follows the fields.
    await panel.getByRole('button', { name: 'Add metric SLA', exact: true }).click()
    const row = panel.locator('details.metric-sla-row').last()
    const position = await panel.locator('details.metric-sla-row').count()
    const name = `Metric SLA ${position}`
    await row.getByLabel(`${name} metric`, { exact: true }).selectOption(OWN_METRIC)
    await row.getByLabel(`${name} statistic`, { exact: true }).selectOption('max')
    await row.getByLabel(`${name} limit (ms)`, { exact: true }).fill('7')
    await row.getByLabel(`${name} on breach`, { exact: true }).selectOption('warning')
    await expect(row.locator('.metric-sla-row-sentence')).toHaveText('Maximum route jitter at most 7 ms')
    await expect(row.locator('.metric-sla-chip').first()).toHaveText('Warning only')

    // A blank limit blocks the shared Save with a message on the row.
    await row.getByLabel(`${name} limit (ms)`, { exact: true }).fill('')
    await row.getByLabel(`${name} limit (ms)`, { exact: true }).blur()
    await expect(panel.getByRole('alert').filter({ hasText: `${name}: enter a limit.` })).toBeVisible()
    await row.getByLabel(`${name} limit (ms)`, { exact: true }).fill('7')

    // The panel has no Save of its own: the page's shared Save persists it.
    await expect(panel.getByRole('button', { name: /^Save/ })).toHaveCount(0)
    await page.getByRole('button', { name: /Save pending/ }).click()
    await expect(page.getByRole('button', { name: /Save pending/ })).toBeHidden()
    const stored = await (await page.context().request.get('/api/v1/system/settings')).json() as { metric_slas: { defaults: Array<{ id: string; metric: string; statistic: string; threshold: number; severity: string }> } }
    const saved = stored.metric_slas.defaults.find(entry => entry.metric === OWN_METRIC)
    expect(saved, 'the default must be stored').toMatchObject({ statistic: 'max', threshold: 7, severity: 'warning' })
    expect(saved?.id, 'the server mints an id for a new default').toMatch(/^sla-[0-9a-f]+$/)

    // After a reload it is still there, collapsed, and what it judges is locked.
    await page.reload()
    const reloaded = page.locator('#settings-section-metric-slas details.metric-sla-row').filter({ hasText: 'Maximum route jitter at most 7 ms' })
    await expect(reloaded).toHaveCount(1)
    await reloaded.locator(':scope > summary').click()
    await expect(reloaded.getByText('To judge a different metric, add a new SLA and remove this one.', { exact: true })).toBeVisible()
    await expect(reloaded.getByRole('combobox', { name: /family$/ })).toHaveCount(0)

    // The link back to the live alert policies works too.
    await page.locator('#settings-section-metric-slas').getByRole('button', { name: 'Alert & stop policies', exact: true }).click()
    await expect(page).toHaveURL(/setting=thresholds/)
    await expect(page.getByRole('heading', { name: 'Alert & stop policies', exact: true })).toBeVisible()
  })
})
