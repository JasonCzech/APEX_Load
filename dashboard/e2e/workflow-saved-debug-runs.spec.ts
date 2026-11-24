import { createServer, type Server } from 'node:http'
import { expect, idOf, json, login, test } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

let target: Server
let targetURL = ''

test.beforeAll(async () => {
  target = createServer(async (req, res) => {
    if (req.url?.startsWith('/items')) {
      await new Promise(resolve => setTimeout(resolve, 25))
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
  const savedSection = page.locator('details.debug-saved-runs')
  await expect(savedSection).toContainText('Saved runs (1)')
  await expect(savedSection).toContainText('Single run baseline')
  await expect(savedSection).toContainText('1 VUser')

  // 3) Reload page, switch to Debug, open saved run from Saved runs.
  await page.reload()
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()

  const reloadedSaved = page.locator('details.debug-saved-runs')
  await expect(reloadedSaved).toContainText('Saved runs (1)', { timeout: 15_000 })
  await reloadedSaved.getByRole('button', { name: 'Open Single run baseline', exact: true }).click()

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

  const diffSection = page.locator('details.debug-run-diff-section')
  await expect(diffSection).toBeVisible({ timeout: 15_000 })
  await expect(diffSection.getByLabel('Baseline')).toContainText('Single run baseline')
  await expect(diffSection.locator('.debug-run-diff')).toContainText('Check health', { timeout: 15_000 })

  // 6) Verify viewer can read headers only and receives 403 on evidence/export/save/delete in local-auth.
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
      } finally {
        await viewerContext.close()
      }
    }
  }

  // 7) Delete the saved run with inline confirmation and verify persistence across reload.
  await savedSection.getByRole('button', { name: 'Delete Single run baseline', exact: true }).click()
  await savedSection.getByRole('button', { name: 'Confirm delete Single run baseline', exact: true }).click()
  await expect(savedSection).toContainText('Saved runs (0)', { timeout: 15_000 })
  await expect(savedSection).toContainText('No saved debug runs for this script yet.')

  await page.reload()
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  await expect(page.locator('details.debug-saved-runs')).toContainText('Saved runs (0)', { timeout: 15_000 })
})
