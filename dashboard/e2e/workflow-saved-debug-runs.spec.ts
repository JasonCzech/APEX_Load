import { readFileSync } from 'node:fs'
import { createServer, type Server } from 'node:http'
import { expect, idOf, json, login, test } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

let target: Server
let targetURL = ''
let inFlightRace = 0

test.beforeAll(async () => {
  target = createServer(async (req, res) => {
    if (req.url?.startsWith('/items')) {
      await new Promise(resolve => setTimeout(resolve, 25))
    }
    if (req.url?.startsWith('/race')) {
      inFlightRace += 1
      let overlapped = inFlightRace > 1
      await new Promise(resolve => setTimeout(resolve, 100))
      if (inFlightRace > 1) overlapped = true
      inFlightRace -= 1
      if (overlapped) {
        res.statusCode = 500
        res.setHeader('Content-Type', 'application/json')
        res.end(JSON.stringify({ error: 'concurrent race conflict' }))
        return
      }
    }
    res.setHeader('Content-Type', 'application/json')
    res.end(JSON.stringify({ ok: true, path: req.url || '/' }))
  })
  await new Promise<void>(resolve => target.listen(0, '127.0.0.1', resolve))
  const address = target.address()
  if (!address || typeof address === 'string') throw new Error('Missing mock server address')
  targetURL = `http://127.0.0.1:${address.port}`
})

test.afterAll(async () => {
  if (target) {
    await new Promise<void>((resolve, reject) => target.close(err => (err ? reject(err) : resolve())))
  }
})

test('saves a single-user debug run, reloads, reopens it, drills into request, compares with a new run, and deletes it', async ({ page, browser }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)

  const scriptId = idOf(await json(await request.post('/api/v1/scripts', {
    data: {
      project_id: workspace.projectId,
      script: {
        name: 'Saved_Debug_Run_E2E',
        version: '1.0',
        protocol: 'http',
        config: { base_url: targetURL },
        actions: [
          { name: 'Check health', type: 'request', method: 'GET', target: '/health' },
          { name: 'Fetch items', type: 'request', method: 'GET', target: '/items' },
        ],
      },
    },
  })))

  await page.setViewportSize({ width: 1440, height: 960 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()

  const workspaceSwitch = page.getByRole('group', { name: 'Script workspace' })
  await workspaceSwitch.getByRole('button', { name: 'Debug', exact: true }).click()

  // 1) Run a single-user debug session.
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()

  const summary = page.locator('.debug-completion-summary')
  await expect(summary).toBeVisible({ timeout: 20_000 })
  await expect(summary).toContainText('Passed')

  // 2) Save the run with a custom name and note.
  const saveTrigger = summary.getByRole('button', { name: 'Save run', exact: true })
  await expect(saveTrigger).toBeEnabled()
  await saveTrigger.click()

  const saveForm = summary.getByRole('form', { name: 'Save debug run' })
  await expect(saveForm).toContainText(
    'Saves what this run showed, including runtime values. Secret-store values stay hidden. Project editors can open it for 90 days.',
  )
  await saveForm.getByLabel('Run name').fill('Single run baseline')
  await saveForm.getByLabel('Note (optional)').fill('E2E baseline note')
  await saveForm.getByRole('button', { name: 'Save', exact: true }).click()

  await expect(summary).toContainText('Saved: Single run baseline', { timeout: 15_000 })
  await expect(page.locator('details.debug-saved-runs')).toHaveCount(0)
  const savedRunsTab = page.locator('#center-tab-saved-runs')
  await expect(savedRunsTab).toContainText('Saved runs 1')

  // 3) Reload page, switch to Debug, open Saved runs tab, inspect detail + direct export, then open saved run.
  await page.reload()
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()

  await expect(page.locator('details.debug-saved-runs')).toHaveCount(0)
  await expect(savedRunsTab).toContainText('Saved runs 1', { timeout: 15_000 })
  await savedRunsTab.click()

  const savedPanel = page.locator('#center-tab-panel-saved-runs')
  await expect(savedPanel).toContainText('1 of 20 saved')
  await expect(savedPanel).toContainText('Single run baseline')
  await expect(savedPanel).toContainText('1 VUser')
  await expect(savedPanel.locator('.debug-saved-run-detail')).toContainText('E2E baseline note')

  // Direct JSON export from Saved runs tab works without opening the run.
  const directExportEvent = page.waitForEvent('download')
  await savedPanel.getByRole('button', { name: 'JSON export for Single run baseline', exact: true }).click()
  const directExportDownload = await directExportEvent
  expect(directExportDownload.suggestedFilename()).toContain('script-debug-run-')

  await savedPanel.getByRole('button', { name: 'Open Single run baseline', exact: true }).click()

  const reopenedBanner = summary.locator('.debug-saved-run-banner')
  await expect(reopenedBanner).toBeVisible({ timeout: 15_000 })
  await expect(reopenedBanner).toContainText('Saved run')
  await expect(reopenedBanner).toContainText('Single run baseline')
  await expect(reopenedBanner).toContainText('E2E baseline note')

  // Verify Export session works against the saved run endpoint.
  const exportEvent = page.waitForEvent('download')
  await summary.getByRole('button', { name: 'Export session', exact: true }).click()
  const exportDownload = await exportEvent
  expect(exportDownload.suggestedFilename()).toContain('script-debug-run-')

  // 4) Drill into a request from the reopened saved run summary.
  await summary.getByRole('tab', { name: 'Transactions', exact: true }).click()
  const inspectHealthBtn = summary.getByRole('button', { name: 'Inspect Check health', exact: true })
  await expect(inspectHealthBtn).toBeVisible()
  await inspectHealthBtn.click()

  await expect(page.getByRole('tabpanel', { name: 'Request/Response' })).toContainText('/health')

  // 5) Run a second single-user debug session and compare it with the saved run.
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  await expect(summary).toBeVisible({ timeout: 20_000 })
  await expect(summary.locator('.debug-saved-run-banner')).toHaveCount(0)

  const historyDetails = page.locator('details.debug-run-history')
  await expect(historyDetails).toBeVisible({ timeout: 15_000 })
  await historyDetails.locator(':scope > summary').click()
  const diffSection = page.locator('details.debug-run-diff-section')
  await expect(diffSection).toBeVisible({ timeout: 15_000 })
  await expect(diffSection.getByLabel('Baseline')).toContainText('Single run baseline')
  await expect(diffSection.locator('.debug-run-diff')).toContainText('Check health', { timeout: 15_000 })

  // 6) Verify viewer can read headers in UI and API, and receives 403 on evidence/export/save/delete in local-auth.
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') {
    const users = ((await json(await request.get('/api/v1/auth/users'))).users || []) as Array<{ id: string; subject: string }>
    const viewerUser = users.find(user => user.subject === 'local:user')
    if (viewerUser) {
      const bindResp = await request.post(`/api/v1/auth/users/${viewerUser.id}/bindings`, {
        data: { scope_type: 'project', scope_id: workspace.projectId, role: 'viewer' },
      })
      expect(bindResp.ok()).toBe(true)

      const viewerContext = await browser.newContext({ baseURL: new URL(page.url()).origin })
      try {
        const viewerPage = await viewerContext.newPage()
        await login(viewerPage, 'user')
        const viewerReq = viewerPage.context().request

        const listResp = await viewerReq.get(`/api/v1/scripts/${scriptId}/debug/runs`)
        expect(listResp.status()).toBe(200)
        const listBody = (await listResp.json()) as { runs: Array<Record<string, unknown>> }
        expect(listBody.runs.length).toBeGreaterThanOrEqual(1)
        const runRow = listBody.runs[0]
        const savedRunId = String(runRow.id)
        expect(runRow).not.toHaveProperty('evidence')
        expect(runRow).not.toHaveProperty('client_context')

        expect((await viewerReq.get(`/api/v1/scripts/${scriptId}/debug/runs/${savedRunId}`)).status()).toBe(200)
        expect((await viewerReq.get(`/api/v1/scripts/${scriptId}/debug/runs/${savedRunId}/evidence`)).status()).toBe(403)
        expect((await viewerReq.get(`/api/v1/scripts/${scriptId}/debug/runs/${savedRunId}/export?format=json`)).status()).toBe(403)
        expect((await viewerReq.delete(`/api/v1/scripts/${scriptId}/debug/runs/${savedRunId}`)).status()).toBe(403)

        // Viewers opening mode=edit are redirected to the read-only Script library instead of the editor.
        await viewerPage.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&workspace=debug&tab=saved-runs&${scopeQuery(workspace)}`)
        await expect(viewerPage.getByText('Your role in this project can view scripts but not create or edit them, so the script library is shown instead.')).toBeVisible({ timeout: 15_000 })
      } finally {
        await viewerContext.close()
      }
    }
  }

  // 7) Delete the saved run with inline confirmation from the Saved runs tab and verify persistence across reload.
  await savedRunsTab.click()
  await savedPanel.getByRole('button', { name: 'Delete Single run baseline', exact: true }).click()
  await savedPanel.getByRole('button', { name: 'Confirm delete Single run baseline', exact: true }).click()
  await expect(savedRunsTab).toHaveText('Saved runs', { timeout: 15_000 })
  await expect(savedPanel).toContainText('No saved debug runs yet.')

  await page.reload()
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  await expect(savedRunsTab).toHaveText('Saved runs', { timeout: 15_000 })
  await savedRunsTab.click()
  await expect(page.locator('#center-tab-panel-saved-runs')).toContainText('No saved debug runs yet.', { timeout: 15_000 })
})

test('saves a multi-VUser debug run, reloads, reopens it, drills down, exports CSV/JSON, enforces viewer access, and deletes it', async ({ page, browser }) => {
  test.setTimeout(90_000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  inFlightRace = 0

  const scriptId = idOf(await json(await request.post('/api/v1/scripts', {
    data: {
      project_id: workspace.projectId,
      script: {
        name: 'Saved_MultiVUser_E2E',
        version: '1.0',
        protocol: 'http',
        config: { base_url: targetURL },
        actions: [
          { name: 'Healthy request', type: 'request', method: 'GET', target: '/ok' },
          { name: 'Contended endpoint', type: 'request', method: 'GET', target: '/race' },
        ],
      },
    },
  })))

  const scriptUrl = `/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`
  await page.setViewportSize({ width: 1600, height: 1000 })
  await page.goto(scriptUrl)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()

  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()

  // 1) Run a multi-VUser debug session that triggers the contention race on /race.
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run with multiple VUsers…', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Run with multiple VUsers', exact: true })
  await expect(dialog).toBeVisible()
  await dialog.getByLabel('VUsers', { exact: true }).fill('3')
  await dialog.getByLabel('Stop after', { exact: true }).selectOption('iterations')
  await dialog.getByLabel('Iterations per VUser', { exact: true }).fill('2')
  await dialog.getByLabel('Full capture VUsers', { exact: true }).fill('3')
  await dialog.getByRole('button', { name: 'Start run', exact: true }).click()

  const summary = page.getByTestId('concurrency-debug-summary')
  await expect(summary).toBeVisible({ timeout: 30_000 })
  await expect(summary).toContainText('Failed')

  // 2) Save the finished multi-VUser debug run.
  await summary.getByRole('button', { name: 'Save run', exact: true }).click()
  const saveForm = summary.locator('form[aria-label="Save debug run"]')
  await expect(saveForm).toBeVisible()
  await expect(saveForm).toContainText('re-scrubbed for secrets')
  await saveForm.getByLabel('Run name').fill('Multi-VUser race snapshot')
  await saveForm.getByLabel('Note (optional)').fill('Saved 3-VUser race investigation')
  await saveForm.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(summary).toContainText('Saved: Multi-VUser race snapshot', { timeout: 15_000 })

  // 3) Reload the page so in-memory live state clears, then open the saved multi-VUser run from Saved runs tab.
  await page.reload()
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()

  await expect(page.locator('details.debug-saved-runs')).toHaveCount(0)
  const savedRunsTab = page.locator('#center-tab-saved-runs')
  await expect(savedRunsTab).toContainText('Saved runs 1', { timeout: 15_000 })
  await savedRunsTab.click()

  const savedPanel = page.locator('#center-tab-panel-saved-runs')
  await expect(savedPanel).toContainText('Multi-VUser race snapshot')
  await expect(savedPanel).toContainText('3 VUsers')
  await expect(savedPanel.locator('.debug-saved-run-detail')).toContainText('Saved 3-VUser race investigation')

  // Direct CSV export from Saved runs tab works before opening.
  const [directCsvDownload] = await Promise.all([
    page.waitForEvent('download'),
    savedPanel.getByRole('button', { name: 'CSV export for Multi-VUser race snapshot', exact: true }).click(),
  ])
  expect(directCsvDownload.suggestedFilename()).toMatch(/\.csv$/)

  await savedPanel.getByRole('button', { name: 'Open Multi-VUser race snapshot', exact: true }).click()

  const reopened = page.getByTestId('concurrency-debug-summary')
  await expect(reopened).toBeVisible({ timeout: 15_000 })
  const banner = reopened.locator('.debug-saved-run-banner')
  await expect(banner).toBeVisible()
  await expect(banner).toContainText('Saved run')
  await expect(banner).toContainText('Multi-VUser race snapshot')
  await expect(banner).toContainText('Saved 3-VUser race investigation')
  await expect(reopened.getByRole('button', { name: 'Re-run', exact: true })).toHaveCount(0)
  await expect(reopened.getByRole('button', { name: 'Edit & run', exact: true })).toHaveCount(0)
  await expect(reopened.getByRole('button', { name: 'Download HAR', exact: true })).toHaveCount(0)
  await expect(reopened.getByRole('button', { name: 'Download log', exact: true })).toHaveCount(0)

  // 4) Drill into VUsers and Errors tabs from the reopened saved run.
  await reopened.getByRole('tab', { name: /^Errors/ }).click()
  const errorsRegion = reopened.getByRole('region', { name: 'Grouped concurrency errors' })
  await expect(errorsRegion).toContainText('Contended endpoint')
  await errorsRegion.getByRole('button', { name: 'Filter logs', exact: true }).first().click()
  await expect(page.locator('#debug-bottom-tab-console')).toHaveAttribute('aria-selected', 'true')

  await page.getByRole('tab', { name: 'Summary', exact: true }).click()
  await reopened.getByRole('tab', { name: /^VUsers/ }).click()
  const vusersRegion = reopened.getByRole('region', { name: 'Per-VUser execution summary' })
  await vusersRegion.getByRole('button', { name: 'View in timeline', exact: true }).first().click()
  await expect(page.locator('#debug-bottom-tab-timeline')).toHaveAttribute('aria-selected', 'true')

  // 5) Export CSV & JSON from the reopened saved concurrency run.
  await page.getByRole('tab', { name: 'Summary', exact: true }).click()
  const [csvDownload] = await Promise.all([
    page.waitForEvent('download'),
    reopened.getByRole('button', { name: 'Export CSV', exact: true }).click(),
  ])
  expect(csvDownload.suggestedFilename()).toMatch(/\.csv$/)
  const csvPath = await csvDownload.path()
  expect(csvPath).toBeTruthy()
  const csvText = readFileSync(csvPath!, 'utf8')
  expect(csvText).toContain('Overview')
  expect(csvText).toContain('Requests')

  const [jsonDownload] = await Promise.all([
    page.waitForEvent('download'),
    reopened.getByRole('button', { name: 'Export JSON', exact: true }).click(),
  ])
  expect(jsonDownload.suggestedFilename()).toMatch(/\.json$/)
  const jsonPath = await jsonDownload.path()
  expect(jsonPath).toBeTruthy()
  const jsonText = readFileSync(jsonPath!, 'utf8')
  expect(jsonText).toContain('apexload.script_debug_saved_export.v1')
  expect(jsonText).toContain('apexload.script_debug_concurrency_run.v1')

  // 6) Verify viewer receives header-only run metadata and 403 on evidence/export/delete in local-auth (read-only UI gating is covered in DebugSavedRuns.test.tsx).
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') {
    const usersResp = await json(await request.get('/api/v1/auth/users')) as { users?: Array<{ id: string; subject: string }> }
    const viewerUser = (usersResp.users || []).find(user => user.subject === 'local:user')
    if (viewerUser) {
      const bindResp = await request.post(`/api/v1/auth/users/${viewerUser.id}/bindings`, {
        data: { scope_type: 'project', scope_id: workspace.projectId, role: 'viewer' },
      })
      expect(bindResp.ok()).toBeTruthy()

      const viewerContext = await browser.newContext({ baseURL: new URL(page.url()).origin })
      try {
        const viewerPage = await viewerContext.newPage()
        await login(viewerPage, 'user')

        const viewerReq = viewerPage.context().request
        const listResp = await viewerReq.get(`/api/v1/scripts/${scriptId}/debug/runs`)
        expect(listResp.status()).toBe(200)
        const listBody = (await listResp.json()) as { runs: Array<Record<string, unknown>> }
        expect(listBody.runs.length).toBeGreaterThanOrEqual(1)
        const savedRunId = String(listBody.runs[0].id)
        expect(listBody.runs[0].mode).toBe('concurrency')
        expect(listBody.runs[0]).not.toHaveProperty('evidence')
        expect(listBody.runs[0]).not.toHaveProperty('client_context')

        const detailResp = await viewerReq.get(`/api/v1/scripts/${scriptId}/debug/runs/${savedRunId}`)
        expect(detailResp.status()).toBe(200)
        const detailBody = (await detailResp.json()) as { run: Record<string, unknown> }
        expect(detailBody.run).not.toHaveProperty('evidence')
        expect(detailBody.run).not.toHaveProperty('client_context')

        expect((await viewerReq.get(`/api/v1/scripts/${scriptId}/debug/runs/${savedRunId}/evidence`)).status()).toBe(403)
        expect((await viewerReq.get(`/api/v1/scripts/${scriptId}/debug/runs/${savedRunId}/export?format=json`)).status()).toBe(403)
        expect((await viewerReq.get(`/api/v1/scripts/${scriptId}/debug/runs/${savedRunId}/export?format=csv`)).status()).toBe(403)
        expect((await viewerReq.delete(`/api/v1/scripts/${scriptId}/debug/runs/${savedRunId}`)).status()).toBe(403)
      } finally {
        await viewerContext.close()
      }
    }
  }

  // 7) Delete the saved concurrency run from Saved runs tab and confirm persistence across reload.
  await savedRunsTab.click()
  await savedPanel.getByRole('button', { name: 'Delete Multi-VUser race snapshot', exact: true }).click()
  await savedPanel.getByRole('button', { name: 'Confirm delete Multi-VUser race snapshot', exact: true }).click()
  await expect(savedRunsTab).toHaveText('Saved runs', { timeout: 15_000 })

  await page.reload()
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  await expect(savedRunsTab).toHaveText('Saved runs', { timeout: 15_000 })
  await savedRunsTab.click()
  await expect(page.locator('#center-tab-panel-saved-runs')).toContainText('No saved debug runs yet.', { timeout: 15_000 })
})
