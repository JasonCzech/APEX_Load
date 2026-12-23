import { test, expect, seedScript, login, json, idOf } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'
import { defaultPolicy } from '../src/components/baselineComparison/model'

test('narrow dev sidebar returns keyboard focus to the brand when collapsed', async ({ page }) => {
  test.skip(process.env.APEXLOAD_E2E_PROFILE !== 'dev-admin', 'requires an unauthenticated dev sidebar')
  await page.setViewportSize({ width: 760, height: 1000 })
  await page.goto('/#/dashboard')
  const sidebar = page.locator('aside.sidebar')
  await expect(sidebar.locator('.sidebar-rail-avatar')).toHaveCount(0)
  const expand = page.getByRole('button', { name: 'Keep visible', exact: true })
  await expect(expand).toBeVisible()
  await expand.focus()
  await page.keyboard.press('Enter')
  const preview = page.getByRole('button', { name: /^Preview permissions/ })
  await expect(preview).toBeVisible()
  await preview.focus()
  await page.keyboard.press('Enter')
  const panel = page.locator('#sidebar-dev-view-panel')
  await expect(panel).toBeVisible()
  const admin = panel.getByRole('button', { name: 'Admin', exact: true })
  const editor = panel.getByRole('button', { name: 'Editor', exact: true })
  const [panelBox, adminBox, editorBox] = await Promise.all([panel.boundingBox(), admin.boundingBox(), editor.boundingBox()])
  expect(panelBox).not.toBeNull()
  expect(adminBox).not.toBeNull()
  expect(editorBox).not.toBeNull()
  if (!panelBox || !adminBox || !editorBox) throw new Error('Permission menu is not laid out')
  expect(panelBox.width).toBeGreaterThanOrEqual(160)
  expect(panelBox.x).toBeGreaterThanOrEqual(0)
  expect(panelBox.x + panelBox.width).toBeLessThanOrEqual(760)
  expect(adminBox.width).toBeGreaterThanOrEqual(60)
  expect(editorBox.width).toBeGreaterThanOrEqual(60)
  expect(adminBox.x + adminBox.width).toBeLessThanOrEqual(editorBox.x)
  await editor.focus()
  await page.keyboard.press('Enter')
  await expect(editor).toHaveAttribute('aria-pressed', 'true')
  await admin.focus()
  await page.keyboard.press('Enter')
  await expect(admin).toHaveAttribute('aria-pressed', 'true')
  await preview.focus()
  await page.keyboard.press('Enter')
  await expect(panel).toBeHidden()
  await expect(preview).toBeFocused()
  const collapse = page.getByRole('button', { name: 'Hide', exact: true })
  await expect(collapse).toBeVisible()
  await collapse.focus()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('button', { name: 'APEX Load dashboard', exact: true })).toBeFocused()
})

test('narrow rail preserves focus when delayed preview identity replaces its controls', async ({ page }) => {
  test.skip(process.env.APEXLOAD_E2E_PROFILE !== 'dev-admin', 'requires an unauthenticated dev sidebar')
  await page.setViewportSize({ width: 760, height: 1000 })
  await page.goto('/#/dashboard')
  let releaseEditorAuth: () => void = () => {}
  const editorAuthGate = new Promise<void>(resolve => { releaseEditorAuth = resolve })
  await page.route('**/api/v1/auth/me', async route => {
    if (route.request().headers()['x-apexload-dev-view'] === 'user') await editorAuthGate
    await route.continue()
  })
  try {
    const expand = page.getByRole('button', { name: 'Keep visible', exact: true })
    await expand.focus()
    await page.keyboard.press('Enter')
    const preview = page.getByRole('button', { name: /^Preview permissions/ })
    await preview.focus()
    await page.keyboard.press('Enter')
    const editorRequest = page.waitForRequest(request => request.url().includes('/api/v1/auth/me') && request.headers()['x-apexload-dev-view'] === 'user')
    await page.locator('#sidebar-dev-view-panel').getByRole('button', { name: 'Editor', exact: true }).click()
    await editorRequest
    const collapse = page.getByRole('button', { name: 'Hide', exact: true })
    await collapse.focus()
    await page.keyboard.press('Enter')
    await expect(page.getByRole('button', { name: 'APEX Load dashboard', exact: true })).toBeFocused()
    await expand.focus()
    await expect(expand).toBeFocused()
    releaseEditorAuth()
    const avatar = page.getByRole('button', { name: /^Open account controls for / })
    await expect(avatar).toBeFocused()
    await page.evaluate(() => {
      localStorage.setItem('apexload.devViewMode', 'admin')
      window.dispatchEvent(new Event('apexload:dev-view-mode-changed'))
    })
    await expect(expand).toBeFocused()
  } finally {
    releaseEditorAuth()
    await page.unroute('**/api/v1/auth/me')
  }
})

test('desktop preview identity removal restores focus from the rail and account card', async ({ page }) => {
  test.skip(process.env.APEXLOAD_E2E_PROFILE !== 'dev-admin', 'requires dev preview mode')
  await page.setViewportSize({ width: 1280, height: 1000 })
  await page.addInitScript(() => localStorage.setItem('apexload.devViewMode', 'user'))
  await page.goto('/#/dashboard')
  const avatar = page.getByRole('button', { name: /^Open account controls for / })
  await expect(avatar).toBeVisible()
  await avatar.focus()
  const setPreview = async (mode: 'admin' | 'user') => page.evaluate(value => {
    localStorage.setItem('apexload.devViewMode', value)
    window.dispatchEvent(new Event('apexload:dev-view-mode-changed'))
  }, mode)
  await setPreview('admin')
  const expand = page.getByRole('button', { name: 'Keep visible', exact: true })
  await expect(expand).toBeFocused()
  await setPreview('user')
  await expect(avatar).toBeVisible()
  await avatar.click()
  const account = page.locator('#sidebar-identity')
  await expect.poll(() => account.evaluate(element => element.contains(document.activeElement))).toBe(true)
  await setPreview('admin')
  await expect(page.getByRole('button', { name: 'Hide', exact: true })).toBeFocused()
})

const themes = ['dark', 'light', 'solarized-dark', 'solarized-light', 'monokai-dimmed']
for (const theme of themes) for (const width of [923, 1440]) {
  test(`UX structure remains usable in ${theme} at ${width}px`, async ({ page, request }, testInfo) => {
    test.skip(process.env.APEXLOAD_E2E_PROFILE !== 'dev-admin', 'theme matrix uses unauthenticated request fixture')
    test.setTimeout(120_000)
    const workspace = await createWorkspace(request)
    await seedScript(request, workspace)
    await page.setViewportSize({ width, height: 1000 })
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await page.goto(`/#/settings?setting=preferences&${scopeQuery(workspace)}`)
    await page.getByRole('combobox', { name: 'Dashboard Theme', exact: true }).selectOption(theme)
    // Each sidebar destination is titled with its sidebar name.
    const routes = [['dashboard', 'Dashboard'], ['scripts', 'Scripts'], ['tests', 'Scenarios'], ['new-test', 'New run'], ['results', 'Results'], ['repository', 'Repository'], ['monitoring', 'Monitoring'], ['docs', 'Help & documentation'], ['access', 'Access'], ['settings', 'Settings'], ['command-center', 'Command Center']]
    for (const [route, titleText] of routes) {
      await page.goto(`/#/${route}?${scopeQuery(workspace)}`)
      await expect(page.locator('#app-page-title')).toHaveText(titleText)
      await expect(page.locator('.page-loading')).toHaveCount(0)
      if (route === 'command-center') await expect(page.getByRole('heading', {name: 'No active runs', exact: true})).toBeVisible()
      await page.waitForLoadState('networkidle')
      if (['scripts', 'tests', 'results', 'repository'].includes(route)) await expect(page.locator('.ux-library-toolbar')).toHaveCount(1)
      await expect(page.locator('html')).toHaveAttribute('data-theme', theme)
      await expect(page.locator('.main-topbar')).toBeVisible()
      const title = await page.locator('#app-page-title').boundingBox()
      expect(title!.x + title!.width).toBeLessThanOrEqual(width)
      for (const toolbar of await page.locator('.ux-library-toolbar').all()) {
        const search = toolbar.locator('input[type="search"], input').first()
        if (await search.count()) await expect(search).toBeVisible()
        const filters = toolbar.locator('details').first()
        if (await filters.count()) {
          await filters.locator('summary').click()
          await expect(filters).toHaveAttribute('open', '')
          await filters.locator('summary').click()
          await expect(filters).not.toHaveAttribute('open', '')
        }
      }
      await page.screenshot({ path: testInfo.outputPath(`${theme}-${width}-${route}.png`), fullPage: false, animations: 'disabled' })
    }
  })
}

test('left sidebar hover preserves page and icon positions until pinned', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  await page.setViewportSize({ width: 1280, height: 1000 })
  await page.goto('/#/dashboard')
  const sidebar = page.locator('aside.sidebar')
  const main = page.locator('.main-content')
  const scripts = sidebar.getByRole('button', { name: 'Scripts', exact: true })
  const pin = sidebar.locator('.sidebar-keep-visible-btn')
  await expect(sidebar).toHaveCSS('width', '64px')
  const initial = await main.boundingBox()
  const iconY = () => scripts.locator('.nav-icon').evaluate(icon => icon.getBoundingClientRect().y)
  const before = await iconY()
  await scripts.hover()
  await expect(sidebar).toHaveCSS('width', '240px')
  await expect(scripts.locator('.nav-label')).toBeVisible()
  expect(await iconY()).toBe(before)
  expect(await main.boundingBox()).toEqual(initial)
  await expect(pin).toHaveAttribute('aria-pressed', 'false')

  const workspace = sidebar.locator('.workspace-summary')
  await workspace.click()
  await page.keyboard.press('Tab')
  const domain = sidebar.locator('[aria-controls="sidebar-domain-options"]')
  await expect(domain).toBeFocused()
  await page.keyboard.press('Enter')
  await page.mouse.move(500, 400)
  await page.waitForTimeout(300) // Stay outside past the close delay while the menu has keyboard focus.
  await expect(sidebar.locator('#sidebar-domain-options')).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(workspace).toBeFocused()
  await expect(sidebar).toHaveCSS('width', '64px')
  expect(await main.boundingBox()).toEqual(initial)

  await scripts.hover()
  await expect(sidebar).toHaveCSS('width', '240px')
  await pin.click()
  await page.mouse.move(500, 400)
  await expect(pin).toHaveAttribute('aria-pressed', 'true')
  await expect(page.locator('.sidebar-shell')).toHaveCSS('width', '240px')
  expect((await main.boundingBox())!.x).toBeGreaterThan(initial!.x)
  await pin.click({ position: { x: 16, y: 14 } })
  await expect(sidebar).toHaveCSS('width', '64px')
  await page.mouse.move(500, 400)
  await scripts.hover()
  await expect(sidebar).toHaveCSS('width', '240px')
  await page.mouse.move(500, 400)
  await expect(sidebar).toHaveCSS('width', '64px')
  await page.setViewportSize({ width: 1280, height: 740 })
  const help = sidebar.getByRole('button', { name: 'Help & documentation', exact: true })
  await help.scrollIntoViewIfNeeded()
  const lastY = (await help.boundingBox())!.y
  await help.hover()
  await expect(sidebar).toHaveCSS('width', '240px')
  expect((await help.boundingBox())!.y).toBe(lastY)
  await expect(sidebar.locator('.nav-item:hover')).toHaveText('Help & documentation')
  await page.mouse.move(500, 400)
  await expect(sidebar).toHaveCSS('width', '64px')
  await page.setViewportSize({ width: 768, height: 1000 })
  await scripts.hover()
  await page.waitForTimeout(300)
  await expect(sidebar).toHaveClass(/\bcollapsed\b/)
})

test('left sidebar preview dismisses on Escape and after leaving for a project dialog', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  await page.setViewportSize({ width: 1280, height: 1000 })
  await page.goto('/#/dashboard')
  const sidebar = page.locator('aside.sidebar')
  const workspace = sidebar.locator('.workspace-summary')
  await workspace.hover()
  await expect(sidebar).toHaveCSS('width', '240px')
  await page.keyboard.press('Escape')
  await expect(sidebar).toHaveCSS('width', '64px')
  await expect(sidebar).toHaveClass(/\bcollapsed\b/)

  await page.mouse.move(500, 400)
  await workspace.hover()
  await expect(sidebar).toHaveCSS('width', '240px')
  await workspace.click()
  await sidebar.getByRole('button', { name: /^Select project\./ }).click()
  await sidebar.getByRole('button', { name: 'New project', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'New project' })
  await expect(dialog).toBeVisible()
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await expect(dialog).toBeHidden()
  await expect(sidebar).toHaveCSS('width', '64px')
})

test('left sidebar collapsed workspace icon expands sidebar and keep-visible toggle persists', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  await page.setViewportSize({ width: 1280, height: 1000 })
  await page.goto('/#/dashboard')
  await page.evaluate(() => {
    localStorage.removeItem('apexload.sidebarCollapsed')
    localStorage.removeItem('apexload.sidebarKeepVisible')
  })
  await page.reload()

  const sidebar = page.locator('aside.sidebar')
  await expect(sidebar).toBeVisible()
  const collapseBtn = page.getByRole('button', { name: 'Hide', exact: true })
  if (await collapseBtn.isVisible()) {
    await collapseBtn.click()
  }
  await expect(sidebar).toHaveClass(/\bcollapsed\b/)

  await page.locator('button.workspace-summary').click()
  await expect(sidebar).not.toHaveClass(/\bcollapsed\b/)
  const workspaceContext = page.locator('#sidebar-workspace-context')
  await expect(workspaceContext).toHaveAttribute('aria-hidden', 'false')
  await expect(workspaceContext).toBeVisible()
  await workspaceContext.locator('button, select').first().focus()
  await page.keyboard.press('Escape')
  await expect(workspaceContext).toHaveAttribute('aria-hidden', 'true')
  await expect(page.locator('button.workspace-summary')).toBeFocused()
  await page.locator('button.workspace-summary').click()
  await expect(workspaceContext).toHaveAttribute('aria-hidden', 'false')

  const keepVisibleBtn = page.locator('button.sidebar-keep-visible-btn')
  await expect(keepVisibleBtn).toHaveAttribute('aria-pressed', 'false')
  await expect(keepVisibleBtn).toHaveAttribute('aria-label', 'Keep visible')
  await keepVisibleBtn.click()
  await expect(keepVisibleBtn).toHaveAttribute('aria-pressed', 'true')
  await expect(keepVisibleBtn).toHaveAttribute('aria-label', 'Hide')
  await expect.poll(() => page.evaluate(() => localStorage.getItem('apexload.sidebarKeepVisible'))).toBe('true')

  await page.reload()
  await expect(keepVisibleBtn).toHaveAttribute('aria-pressed', 'true')
  await expect(keepVisibleBtn).toHaveAttribute('aria-label', 'Hide')
  await keepVisibleBtn.click()
  await expect(sidebar).toHaveClass(/\bcollapsed\b/)
  await expect(keepVisibleBtn).toHaveAttribute('aria-pressed', 'false')
  await expect(keepVisibleBtn).toHaveAttribute('aria-label', 'Keep visible')
  await expect.poll(() => page.evaluate(() => localStorage.getItem('apexload.sidebarKeepVisible'))).toBeNull()
})

test('script editor author and debug modes share unified EditorWorkbenchRail framing', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const scriptId = await seedScript(request, workspace)
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)

  const modeGroup = page.getByRole('group', { name: 'Script workspace' })
  await modeGroup.getByRole('button', { name: 'Author', exact: true }).click()
  const authorRail = page.locator('aside#script-details-panel')
  await expect(authorRail).toBeVisible()
  await expect(authorRail.locator('.ux-underline-tabs [role="tab"]').first()).toBeVisible()
  await expect(page.locator('[role="separator"][aria-controls="script-details-panel"]')).toBeVisible()

  await modeGroup.getByRole('button', { name: 'Debug', exact: true }).click()
  const debugRail = page.locator('section#debug-detail-panel')
  await expect(debugRail).toBeVisible()
  await expect(debugRail.locator('.ux-underline-tabs [role="tab"]').first()).toBeVisible()
  await expect(debugRail.locator('[role="separator"][aria-controls="debug-detail-panel"]')).toBeVisible()

  await page.locator('button[aria-controls="debug-detail-panel"][aria-expanded="true"]').click()
  await expect(debugRail).toHaveClass(/\bcollapsed\b/)
  await page.locator('button[aria-controls="debug-detail-panel"][aria-expanded="false"]').click()
  await expect(debugRail).not.toHaveClass(/\bcollapsed\b/)
})

test('slide-over drawer docks to viewport right edge and dismisses on Escape at 100% and 125% zoom', async ({ page }) => {
  test.setTimeout(90_000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const scriptId = await seedScript(request, workspace)
  const currentId = idOf(await json(await request.post('/api/v1/tests', {
    data: {
      project_id: workspace.projectId,
      application_id: workspace.applicationId,
      release_id: workspace.releaseId,
      name: 'Slide-over UX check',
      duration: '1m',
      groups: [{ name: 'checkout', script_id: scriptId, vusers: 10 }],
    },
  })))
  const baseRun = {
    id: 'baseline-0',
    name: 'Baseline 1',
    release_id: 'release-0',
    release_name: 'Release 1',
    scenario_id: 'scenario',
    status: 'COMPLETE',
    vusers: 10,
    peak_vusers: 10,
    completed_at: '2026-09-01T12:00:00Z',
    pinned: true,
    archive_available: true,
  }
  const measurement = {
    samples: 100, successes: 100, errors: 0, mean: 150, min: 80, max: 300,
    p50: 140, p90: 210, p95: 250, p99: 290, throughput: 10, successful_throughput: 10,
    error_pct: 0, coverage_pct: 100, instances: 1,
    points: [{ seconds: 30, load: 10, value: 150 }],
  }
  const windowObj = { start_seconds: 10, end_seconds: 60, load: 10, total_load: 10, group: 'checkout', direction: 'steady', mix: { checkout: 1 } }
  const snapshot = {
    id: 'saved-comp-ux',
    project_id: workspace.projectId,
    current: { ...baseRun, id: currentId, name: 'Slide-over UX check', release_name: 'Current release' },
    baselines: [baseRun],
    created_at: '2026-09-25T12:00:00Z',
    rule_version: 'baseline-comparison-v1',
    request: { baseline_ids: [baseRun.id], regression_metrics: ['mean'], regression_identities: [], regression_protocols: [], regression_groups: [], minimum_load: 0, maximum_load: 0 },
    policy: defaultPolicy,
    verdict: { status: 'pass', evaluated: 1, unavailable: 0, metrics: ['mean'], evidence: [] },
    telemetry: [],
    transactions: [],
    resources: [{ id: 'resource/0', name: 'external/java_heap', group: '', source: 'application', unit: 'bytes', window: windowObj, current: measurement, baselines: { [baseRun.id]: { measurement: { ...measurement, mean: 100 }, window: windowObj, qualification: [], approximate: false, delta: 50, delta_pct: 50 } } }],
    setup: [],
    findings: [{ baseline_id: baseRun.id, row_id: 'resource/0', category: 'resource', metric: 'mean', message: 'Java heap +50% at 10 VUsers', status: 'changed' }],
    warnings: [],
  }
  await page.route('**/api/v1/scenarios/*/comparison-policy', route => route.fulfill({ json: defaultPolicy }))
  await page.route(`**/api/v1/tests/${currentId}**`, async route => {
    const path = new URL(route.request().url()).pathname
    if (path === `/api/v1/tests/${currentId}/baseline-candidates`) return route.fulfill({ json: { runs: [baseRun], total: 1, suggested_baseline: baseRun } })
    if (path === `/api/v1/tests/${currentId}/baseline-comparisons/saved-comp-ux`) return route.fulfill({ json: snapshot })
    if (path === `/api/v1/tests/${currentId}/archive/report`) return route.fulfill({ json: { manifest: { test_id: currentId, test_name: 'Slide-over UX check', status: 'COMPLETE', provenance: { total_vusers: 10, duration: '1m', started_at: '2026-09-25T10:00:00Z' } }, overview: { transactions: 100, peak_active_vusers: 10 }, metric_populations: { transaction: { transactions: 100, errors: 0, avg_response_ms: 150, p95_ms: 250 } }, by_action: {}, completeness: { score_pct: 100 }, verdict: { status: 'pass' } } })
    if (path === `/api/v1/tests/${currentId}`) {
      const response = await route.fetch()
      const payload = await response.json()
      return route.fulfill({ response, json: { ...payload, scenario_id: 'scenario', status: 'COMPLETE', archive: { transaction_count: 100 } } })
    }
    return route.continue()
  })

  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/#/dashboard')
  for (const zoom of ['1', '1.25']) {
    await page.evaluate(z => {
      localStorage.setItem('apexload.dashboardZoom', z)
    }, zoom)
    // Start a fresh document so pending hash updates cannot replace the report deep link.
    await page.goto('about:blank')
    await page.goto(`/#/report/${currentId}?section=comparison&comparison_id=saved-comp-ux&${scopeQuery(workspace)}`)
    await page.evaluate(z => {
      document.documentElement.style.setProperty('--dashboard-zoom', z)
      document.documentElement.style.setProperty('--dashboard-zoom-inverse', String(1 / Number(z)))
    }, zoom)
    await page.getByRole('button', { name: /Java heap \+50%/ }).click()
    const drawer = page.locator('.ux-slide-over-drawer[role="dialog"]')
    await expect(drawer).toBeVisible()
    const box = await drawer.boundingBox()
    expect(box).not.toBeNull()
    expect(Math.abs((box!.x + box!.width) - 1440)).toBeLessThanOrEqual(4)
    await page.keyboard.press('Escape')
    await expect(drawer).toHaveCount(0)
  }
})

test('scoped returnTo navigation preserves projectId on round-trip', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto(`/#/monitoring?${scopeQuery(workspace)}`)
  await page.getByRole('tablist', { name: 'Monitor categories' }).getByRole('tab', { name: 'Schedules', exact: true }).click()
  await page.getByRole('link', { name: 'Schedule defaults', exact: true }).first().click()
  await expect(page).toHaveURL(new RegExp(`setting=scheduling.*projectId=${workspace.projectId}`))
  const returnLink = page.locator('.ux-return-banner a')
  await expect(returnLink).toBeVisible()
  await returnLink.click()
  await expect(page).toHaveURL(new RegExp(`projectId=${workspace.projectId}`))
})
