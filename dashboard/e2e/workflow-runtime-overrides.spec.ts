import type { APIRequestContext } from '@playwright/test'
import { test, expect, idOf, json, login, seedScript, seedScenario, editScenarioFromRow, expectDebugOutcome, expectEditorSaved } from './support/workflow'
import { createWorkspace, scopeQuery, type Workspace } from './support/workspace'

// Each flow edits one runtime setting through a dashboard editor, so the row
// the dashboard builds (override_fields naming only the edited path) reaches
// a real controller, which stores it and still applies every inherited value.

type OverrideRow = { override_fields?: string[]; results?: { message_detail?: unknown; csv_exports?: unknown; property_analytics?: unknown }; [key: string]: unknown }

const CAPTURE_PATH = 'results.message_detail'
const scriptResults = { csv_exports: [{ id: 'calls', file_name: 'calls.csv', action_name: 'orders', columns: [{ name: 'latency', metric: 'latency_ms' }] }], property_analytics: [{ name: 'category', extraction: 'category', values: ['one'] }] }

async function seedResultsScript(request: APIRequestContext, workspace: Workspace, name: string, baseURL: string) {
  return idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: { name, version: '1', protocol: 'http', config: { base_url: baseURL, results: scriptResults }, actions: [{ name: 'orders', type: 'request', method: 'GET', target: '/orders' }] } } })))
}

test('scenario builder saves one group override field as a partial row and a reset removes it', async ({ page }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const script = await seedResultsScript(request, workspace, 'Partial_Group_HTTP', 'http://127.0.0.1:1')
  const scenario = await seedScenario(request, workspace, script, 'Partial group override')
  const editGroupCapture = async () => {
    await page.goto(`/#/tests?view=library&${scopeQuery(workspace)}`)
    await page.reload()
    await editScenarioFromRow(page.locator('.scenario-library-table').getByRole('row').filter({ hasText: 'Partial group override' }), 'Partial group override')
    await page.getByLabel('Scenario builder steps').getByRole('button', { name: /^Run settings/ }).click()
    await page.getByRole('tab', { name: 'Runtime settings', exact: true }).click()
    await page.getByLabel('Runtime scope', { exact: true }).selectOption('0')
    await page.getByRole('navigation', { name: 'Runtime settings sections' }).getByRole('button', { name: /Errors, logging & diagnostics/ }).click()
    return page.getByRole('combobox', { name: /^Exchange capture/ })
  }
  const save = async () => {
    await page.getByLabel('Scenario builder steps').getByRole('button', { name: /^Review/ }).click()
    const saved = page.waitForResponse(response => response.request().method() === 'PUT' && new URL(response.url()).pathname === `/api/v1/scenarios/${scenario}`)
    await page.getByRole('button', { name: 'Save scenario', exact: true }).click()
    const response = await saved
    expect(response.ok(), await response.text()).toBeTruthy()
    return response.request().postDataJSON() as { groups: Array<{ runtime_settings?: OverrideRow }> }
  }

  await (await editGroupCapture()).selectOption('errors')
  const sent = await save()
  expect(sent.groups[0].runtime_settings?.results).toEqual({ message_detail: { mode: 'errors' } })
  expect(sent.groups[0].runtime_settings?.override_fields).toEqual([CAPTURE_PATH])
  const stored = await json(await request.get(`/api/v1/scenarios/${scenario}`)) as { scripts: Array<{ runtime_settings?: OverrideRow }> }
  expect(stored.scripts[0].runtime_settings?.override_fields).toEqual([CAPTURE_PATH])
  expect(stored.scripts[0].runtime_settings?.results).toEqual({ message_detail: { mode: 'errors' } })

  const capture = await editGroupCapture()
  await expect(capture).toHaveValue('errors')
  await capture.selectOption('')
  const reset = await save()
  expect(reset.groups[0].runtime_settings?.override_fields ?? []).not.toContain(CAPTURE_PATH)
  expect(reset.groups[0].runtime_settings?.results?.message_detail).toBeUndefined()
  const reopened = await json(await request.get(`/api/v1/scenarios/${scenario}`)) as { scripts: Array<{ runtime_settings?: OverrideRow }> }
  expect(reopened.scripts[0].runtime_settings?.override_fields ?? []).not.toContain(CAPTURE_PATH)
  expect(reopened.scripts[0].runtime_settings?.results?.message_detail).toBeUndefined()
  await testInfo.attach('scenario-group-partial-row', { body: JSON.stringify({ sent, stored, reset, reopened }, null, 2), contentType: 'application/json' })
})

test('execution plan entry edits layer one field, refuse a typed password and keep other entries as saved', async ({ page }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const script = await seedScript(request, workspace, 'Plan_Entry_HTTP')
  const first = await seedScenario(request, workspace, script, 'Plan entry first')
  const second = await seedScenario(request, workspace, script, 'Plan entry second')
  const firstRow = { log: { level: 'extended' }, override_fields: ['log.level'] }
  const secondRow = { pacing: { type: 'fixed_delay', delay_ms: 500 } }
  const plan = idOf(await json(await request.post('/api/v1/execution-plans', { data: {
    project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId, name: 'Runtime override plan', run_mode: 'sequential',
    entries: [
      { order: 0, scenario_id: first, enabled: true, failure_policy: 'halt', runtime_overrides: firstRow },
      { order: 1, scenario_id: second, enabled: true, failure_policy: 'halt', runtime_overrides: secondRow },
    ],
  } })))
  await page.goto(`/#/tests?view=plans&${scopeQuery(workspace)}`)
  await page.reload()
  await page.locator('.pp-row').filter({ hasText: 'Runtime override plan' }).locator('.workspace-row-primary').click()
  await page.getByTestId('execution-plans-right-rail').getByRole('button', { name: 'Edit', exact: true }).click()
  const editor = page.getByRole('dialog', { name: 'Edit execution plan', exact: true })
  const runtime = page.getByTestId('plan-entry-runtime-dialog')

  // A typed password is refused in the entry editor and never reaches the plan.
  await editor.getByRole('button', { name: 'Edit entry 1 runtime settings', exact: true }).click()
  await runtime.getByRole('navigation', { name: 'Runtime settings sections' }).getByRole('button', { name: /Security, proxy & auth/ }).click()
  await runtime.getByLabel('Authentication password', { exact: true }).fill('hunter2')
  await runtime.getByRole('button', { name: 'Apply to entry', exact: true }).click()
  // The field says why beside itself, and Apply names every refused field.
  await expect(runtime.getByLabel('Authentication password', { exact: true })).toHaveAttribute('aria-invalid', 'true')
  await expect(runtime.locator('.pp-error[role="alert"]')).toContainText('{{secret.NAME}}')
  await runtime.getByRole('button', { name: 'Cancel', exact: true }).click()
  // Cancel asks before dropping the unapplied edit.
  await page.getByRole('alertdialog', { name: 'Discard edits' }).getByRole('button', { name: 'Discard edits', exact: true }).click()
  await expect(runtime).toBeHidden()

  // One edited field layers onto the entry's stored row.
  await editor.getByRole('button', { name: 'Edit entry 1 runtime settings', exact: true }).click()
  await runtime.getByRole('navigation', { name: 'Runtime settings sections' }).getByRole('button', { name: /Errors, logging & diagnostics/ }).click()
  await runtime.getByRole('combobox', { name: /^Exchange capture/ }).selectOption('errors')
  await runtime.getByRole('button', { name: 'Apply to entry', exact: true }).click()
  await expect(runtime).toBeHidden()
  const saved = page.waitForResponse(response => response.request().method() === 'PUT' && new URL(response.url()).pathname === `/api/v1/execution-plans/${plan}`)
  await editor.getByRole('button', { name: 'Save', exact: true }).click()
  const response = await saved
  expect(response.ok(), await response.text()).toBeTruthy()
  const sent = response.request().postDataJSON() as { entries: Array<{ runtime_overrides?: OverrideRow }> }
  expect(JSON.stringify(sent)).not.toContain('hunter2')
  expect(sent.entries[0].runtime_overrides).toEqual({ log: { level: 'extended' }, results: { message_detail: { mode: 'errors' } }, override_fields: expect.arrayContaining(['log.level', CAPTURE_PATH]) })
  expect(sent.entries[0].runtime_overrides?.override_fields).toHaveLength(2)
  expect(sent.entries[1].runtime_overrides).toEqual(secondRow)
  const stored = await json(await request.get(`/api/v1/execution-plans/${plan}`)) as { entries: Array<{ order: number; runtime_overrides?: OverrideRow }> }
  const byOrder = [...stored.entries].sort((a, b) => a.order - b.order)
  expect(byOrder[0].runtime_overrides?.override_fields).toEqual(expect.arrayContaining(['log.level', CAPTURE_PATH]))
  expect(byOrder[0].runtime_overrides?.results).toEqual({ message_detail: { mode: 'errors' } })
  expect(byOrder[1].runtime_overrides).toEqual(secondRow)
  expect(JSON.stringify(stored)).not.toContain('hunter2')
  await testInfo.attach('plan-entry-partial-row', { body: JSON.stringify({ sent, stored }, null, 2), contentType: 'application/json' })
})

test('Create Test per-group settings submit a partial group row and the run keeps the script siblings', async ({ page, target, trackRun }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const script = await seedResultsScript(request, workspace, 'Partial_Create_HTTP', target.url)
  const source = idOf(await json(await request.post('/api/v1/tests', { data: { project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId, name: 'Partial group source', duration: '1m', groups: [{ name: 'orders', script_id: script, vusers: 1 }] } })))
  trackRun(source)
  await page.goto(`/#/command-center/${source}?${scopeQuery(workspace)}`)
  await page.reload()
  await page.getByRole('button', { name: 'Create revised queued copy', exact: true }).click()
  const editor = page.getByRole('dialog', { name: 'Create revised queued run', exact: true })
  await editor.getByLabel('Scenario Name', { exact: true }).fill('Partial group copy')
  await editor.getByRole('button', { name: 'Runtime settings for orders', exact: true }).click()
  const drawer = page.getByTestId('create-test-group-runtime-dialog')
  await drawer.getByRole('navigation', { name: 'Runtime settings sections' }).getByRole('button', { name: /Errors, logging & diagnostics/ }).click()
  await drawer.getByRole('combobox', { name: /^Exchange capture/ }).selectOption('errors')
  await drawer.getByRole('button', { name: 'Apply to group', exact: true }).click()
  await expect(drawer).toBeHidden()
  const created = page.waitForResponse(response => response.request().method() === 'POST' && new URL(response.url()).pathname === '/api/v1/tests')
  await editor.getByRole('button', { name: /^Create revised copy \(\d+ groups?\)$/ }).click()
  const response = await created
  expect(response.ok(), await response.text()).toBeTruthy()
  const copy = idOf(await response.json()); trackRun(copy)
  const submitted = response.request().postDataJSON() as { groups: Array<{ runtime_settings?: OverrideRow }> }
  expect(submitted.groups[0].runtime_settings?.results).toEqual({ message_detail: { mode: 'errors' } })
  expect(submitted.groups[0].runtime_settings?.override_fields).toEqual([CAPTURE_PATH])
  const view = await json(await request.get(`/api/v1/tests/${copy}/groups/orders/runtime-settings`)) as { runtime_settings?: OverrideRow; effective_settings?: OverrideRow }
  expect(view.runtime_settings?.override_fields).toEqual([CAPTURE_PATH])
  expect(view.runtime_settings?.results).toEqual({ message_detail: { mode: 'errors' } })
  expect(view.effective_settings?.results).toMatchObject({ ...scriptResults, message_detail: { mode: 'errors' } })
  expect(target.count()).toBe(0)
  await testInfo.attach('create-test-partial-group-row', { body: JSON.stringify({ submitted, view }, null, 2), contentType: 'application/json' })
})

test('debugger session override reaches the controller, and Promote writes it to the saved script', async ({ page, target }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  // The saved base URL refuses connections, so the run passes only when the
  // controller applies the session's Base URL.
  const id = await seedScript(request, workspace, 'Session_Override_HTTP', 'http://127.0.0.1:1')
  await page.setViewportSize({ width: 1600, height: 1000 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  const mode = page.getByRole('group', { name: 'Script workspace' })
  await mode.getByRole('button', { name: 'Debug', exact: true }).click()
  await page.getByRole('button', { name: /^Debug options \(\d+\)$/ }).click()
  const options = page.getByRole('region', { name: 'Debug options' })
  await options.locator('[data-testid="debug-section-session-overrides"] > summary').click()
  const session = options.getByRole('region', { name: 'Session overrides' })
  await session.getByRole('textbox', { name: 'Base URL', exact: true }).fill(target.url)
  await expect(page.getByRole('button', { name: 'Debug options (1)', exact: true })).toBeVisible()
  await options.getByRole('button', { name: 'Done', exact: true }).click()

  const started = page.waitForRequest(candidate => candidate.method() === 'POST' && new URL(candidate.url()).pathname === `/api/v1/scripts/${id}/debug/sessions`)
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  const body = (await started).postDataJSON() as { runtime_overrides?: OverrideRow }
  expect(body.runtime_overrides).toMatchObject({ base_url: target.url })
  // The debugger's capture options may add their own paths beside it.
  expect(body.runtime_overrides?.override_fields).toEqual(expect.arrayContaining(['base_url']))
  await expectDebugOutcome(page, 'passed')
  expect(target.count()).toBeGreaterThan(0)
  // The override never changed the saved script.
  expect(((await json(await request.get(`/api/v1/scripts/${id}`))).script as { config: { base_url: string } }).config.base_url).toBe('http://127.0.0.1:1')

  await page.getByRole('button', { name: /^Debug options \(\d+\)$/ }).click()
  await session.getByRole('button', { name: 'Promote session overrides to script', exact: true }).click()
  await session.getByRole('group', { name: 'Promote session overrides to script' }).getByRole('button', { name: 'Promote 1 setting', exact: true }).click()
  await expect(session.getByRole('status').filter({ hasText: 'Promoted 1 setting' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Debug options (0)', exact: true })).toBeVisible()
  await options.getByRole('button', { name: 'Done', exact: true }).click()
  await page.getByRole('button', { name: 'Save script', exact: true }).click()
  await expectEditorSaved(page)
  const saved = (await json(await request.get(`/api/v1/scripts/${id}`))).script as { config: { base_url: string } }
  expect(saved.config.base_url).toBe(target.url)
  await testInfo.attach('debug-session-override', { body: JSON.stringify({ runtime_overrides: body.runtime_overrides, saved: saved.config }, null, 2), contentType: 'application/json' })
})

test('the canonical group rail moves between groups in Author and in the scenario builder', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const script = await seedResultsScript(request, workspace, 'Rail_HTTP', 'http://127.0.0.1:1')
  await seedScenario(request, workspace, script, 'Canonical rail scenario')
  const walkRail = async () => {
    // One editor is mounted per runtime scope; the first rail is that editor's.
    const rail = page.getByTestId('runtime-settings-canonical-groups').first()
    await expect(rail).toBeVisible()
    for (const group of ['transport_connections', 'security_proxy_auth', 'errors_logging_diagnostics', 'target_identity']) {
      const pill = rail.getByTestId(`runtime-settings-canonical-group-${group}`)
      await pill.click()
      await expect(pill).toHaveAttribute('aria-pressed', 'true')
    }
  }

  await page.goto(`/#/scripts?mode=edit&scriptId=${script}&${scopeQuery(workspace)}`)
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Author', exact: true }).click()
  await page.getByRole('tab', { name: 'Runtime settings', exact: true }).click()
  await expect(page.getByTestId('runtime-editor-mode-badge')).toHaveText('Script runtime settings')
  await walkRail()

  await page.goto(`/#/tests?view=library&${scopeQuery(workspace)}`)
  await page.reload()
  await editScenarioFromRow(page.locator('.scenario-library-table').getByRole('row').filter({ hasText: 'Canonical rail scenario' }), 'Canonical rail scenario')
  await page.getByLabel('Scenario builder steps').getByRole('button', { name: /^Run settings/ }).click()
  await page.getByRole('tab', { name: 'Runtime settings', exact: true }).click()
  await page.getByLabel('Runtime scope', { exact: true }).selectOption('0')
  await expect(page.getByTestId('runtime-editor-mode-badge').first()).toHaveText('Runtime overrides')
  await walkRail()
})

test('Author Runtime settings Help companion rail shows group overview and contextual rich help for TLS', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const script = await seedResultsScript(request, workspace, 'Runtime_Help_HTTP', 'http://127.0.0.1:1')

  await page.goto(`/#/scripts?mode=edit&scriptId=${script}&${scopeQuery(workspace)}`)
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Author', exact: true }).click()
  await page.getByRole('tab', { name: 'Runtime settings', exact: true }).click()

  const sidebar = page.locator('#script-details-panel')
  await expect(sidebar.locator('.side-pane-header')).toContainText('Help')
  const overview = sidebar.getByTestId('runtime-help-overview')
  await expect(overview).toBeVisible()
  await expect(overview).toContainText('Target & identity')

  await page.getByTestId('runtime-settings-canonical-group-security_proxy_auth').click()
  await expect(overview).toContainText('Security, proxy & auth')

  const tlsTab = page.getByRole('tab', { name: 'HTTP TLS', exact: true })
  if (await tlsTab.isVisible()) {
    await tlsTab.click()
  }

  const minTlsSelect = page.locator('[data-catalog-path="config.http.tls.min_version"] select')
  await minTlsSelect.scrollIntoViewIfNeeded()
  await minTlsSelect.focus()

  const fieldHelp = sidebar.getByTestId('runtime-field-help')
  await expect(fieldHelp).toBeVisible()
  await expect(fieldHelp).toContainText('Minimum TLS version')
  await expect(fieldHelp).toContainText('config.http.tls.min_version')
  await expect(fieldHelp).toContainText('Implications')
  for (const version of ['1.0', '1.1', '1.2', '1.3']) {
    await expect(sidebar.getByTestId(`runtime-help-option-${version}`)).toBeVisible()
  }
  await expect(sidebar.getByTestId('runtime-help-option-1.2')).toHaveAttribute('data-current', 'true')

  await sidebar.getByRole('button', { name: 'Group overview', exact: true }).click()
  await expect(overview).toBeVisible()
  await expect(overview).toContainText('Security, proxy & auth')
})

test('scenario builder transaction SLA overrides sync between runtime settings tab and inline SLA panel, reset cleanly, and save', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const scriptId = idOf(await json(await request.post('/api/v1/scripts', {
    data: {
      project_id: workspace.projectId,
      script: {
        name: 'Tx_SLA_Override_Script',
        version: '1',
        protocol: 'http',
        config: {
          base_url: 'http://127.0.0.1:1',
          transaction_sla: {
            default_threshold_ms: 2000,
            transactions: {
              Login: { threshold_ms: 500, required_met_pct: 99 },
              Checkout: { threshold_ms: 1200 },
              Browse: { threshold_ms: 800 },
            },
          },
        },
        actions: [
          { name: 'Start Login', type: 'source_transaction', params: { function: 'lr_start_transaction', args: ['Login'] } },
          { name: 'GET /login', type: 'GET', target: '/login' },
          { name: 'End Login', type: 'source_transaction', params: { function: 'lr_end_transaction', args: ['Login', 'LR_AUTO'] } },
          { name: 'Start Checkout', type: 'source_transaction', params: { function: 'lr_start_transaction', args: ['Checkout'] } },
          { name: 'POST /checkout', type: 'POST', target: '/checkout' },
          { name: 'End Checkout', type: 'source_transaction', params: { function: 'lr_end_transaction', args: ['Checkout', 'LR_AUTO'] } },
          { name: 'Start Browse', type: 'source_transaction', params: { function: 'lr_start_transaction', args: ['Browse'] } },
          { name: 'GET /browse', type: 'GET', target: '/browse' },
          { name: 'End Browse', type: 'source_transaction', params: { function: 'lr_end_transaction', args: ['Browse', 'LR_AUTO'] } },
        ],
      },
    },
  })))
  const scenarioId = await seedScenario(request, workspace, scriptId, 'Tx SLA Scenario')

  await page.goto(`/#/tests?view=library&${scopeQuery(workspace)}`)
  await page.reload()
  await editScenarioFromRow(page.locator('.scenario-library-table').getByRole('row').filter({ hasText: 'Tx SLA Scenario' }), 'Tx SLA Scenario')
  await page.getByLabel('Scenario builder steps').getByRole('button', { name: /^Run settings/ }).click()

  // Step 1: Override Login target in Runtime settings -> Transaction SLAs tab (keeps 99% from script)
  await page.getByRole('tab', { name: 'Runtime settings', exact: true }).click()
  await page.getByLabel('Runtime scope', { exact: true }).selectOption('0')
  await page.getByRole('navigation', { name: 'Runtime settings sections' }).getByRole('button', { name: /Errors, logging & diagnostics/ }).click()

  const loginRowTab = page.locator('tr[data-sla-override-row="Login"]')
  await expect(loginRowTab).toContainText('≤ 500 ms · 99%')
  await expect(loginRowTab).toContainText('Script value')

  const loginTargetTab = loginRowTab.getByLabel('Override target (s) for Login')
  await loginTargetTab.click()
  await loginTargetTab.pressSequentially('0.4')
  await loginTargetTab.press('Enter')
  await expect(loginRowTab).toContainText('≤ 400 ms · 99%')
  await expect(loginRowTab).toContainText('Group override')

  // Step 2: Verify inline SLA panel under Advanced settings stays synchronized & edits sync back
  await page.getByRole('tab', { name: 'Advanced settings', exact: true }).click()
  await expect(page.getByTestId('sla-group-coverage-0')).toContainText('3 script SLAs · 1 override')
  await page.getByRole('button', { name: 'Per-transaction SLAs', exact: true }).click()

  const inlinePanel = page.getByTestId('sla-group-per-tx-0')
  await expect(inlinePanel.locator('tr[data-sla-override-row="Login"]').getByLabel('Override target (s) for Login')).toHaveValue('0.4')
  const checkoutTargetInline = inlinePanel.locator('tr[data-sla-override-row="Checkout"]').getByLabel('Override target (s) for Checkout')
  await checkoutTargetInline.click()
  await checkoutTargetInline.pressSequentially('1.5')
  await checkoutTargetInline.press('Enter')
  await expect(page.getByTestId('sla-group-coverage-0')).toContainText('3 script SLAs · 2 overrides')

  // Step 3: Return to Runtime settings tab, see Checkout = 1.5s, and Reset Login to inherited
  await page.getByRole('tab', { name: 'Runtime settings', exact: true }).click()
  await page.getByRole('navigation', { name: 'Runtime settings sections' }).getByRole('button', { name: /Errors, logging & diagnostics/ }).click()
  await expect(page.locator('tr[data-sla-override-row="Checkout"]').getByLabel('Override target (s) for Checkout')).toHaveValue('1.5')
  await page.getByRole('button', { name: 'Reset Login SLA override', exact: true }).click()
  await expect(page.locator('tr[data-sla-override-row="Login"]')).toContainText('≤ 500 ms · 99%')

  // Step 4: Save scenario and verify partial row + created test frozen policy
  await page.getByLabel('Scenario builder steps').getByRole('button', { name: /^Review/ }).click()
  const saved = page.waitForResponse(response => response.request().method() === 'PUT' && new URL(response.url()).pathname === `/api/v1/scenarios/${scenarioId}`)
  await page.getByRole('button', { name: 'Save scenario', exact: true }).click()
  const saveResp = await saved
  expect(saveResp.ok(), await saveResp.text()).toBeTruthy()
  const storedScenario = await json(await request.get(`/api/v1/scenarios/${scenarioId}`)) as {
    duration: string
    scripts: Array<{ name: string; script_id: string; vusers: number; runtime_settings?: { override_fields?: string[]; transaction_sla?: { transactions?: Record<string, { threshold_ms?: number }> } } }>
  }
  expect(storedScenario.scripts[0].runtime_settings?.override_fields).toEqual(['transaction_sla.transactions.Checkout'])
  expect(storedScenario.scripts[0].runtime_settings?.transaction_sla?.transactions).toEqual({ Checkout: { threshold_ms: 1500 } })

  // Create a test from the saved scenario and confirm the frozen policy matches what the editor showed.
  const createdTest = await json(await request.post('/api/v1/tests', {
    data: {
      name: 'Tx SLA Frozen Policy Run',
      project_id: workspace.projectId,
      application_id: workspace.applicationId,
      release_id: workspace.releaseId,
      scenario_id: scenarioId,
      duration: storedScenario.duration || '1m',
      groups: storedScenario.scripts.map(g => ({
        name: g.name,
        script_id: g.script_id,
        vusers: g.vusers || 1,
        runtime_settings: g.runtime_settings,
      })),
    },
  })) as { id: string }
  const testDetail = await json(await request.get(`/api/v1/tests/${createdTest.id}`)) as {
    groups: Array<{
      resolved_transaction_sla?: {
        default_threshold_ms?: number
        transactions?: Record<string, { threshold_ms?: number; required_met_pct?: number; threshold_source?: string }>
      }
    }>
  }
  const policy = testDetail.groups[0]?.resolved_transaction_sla
  expect(policy?.default_threshold_ms).toBe(2000)
  expect(policy?.transactions?.Login).toMatchObject({ threshold_ms: 500, required_met_pct: 99, threshold_source: 'script' })
  expect(policy?.transactions?.Checkout).toMatchObject({ threshold_ms: 1500, required_met_pct: 95, threshold_source: 'group_override' })
  expect(policy?.transactions?.Browse).toMatchObject({ threshold_ms: 800, required_met_pct: 95, threshold_source: 'script' })
})
