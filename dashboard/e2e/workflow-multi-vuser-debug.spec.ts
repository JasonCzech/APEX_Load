import { createServer, type Server } from 'node:http'
import { test, expect, idOf, json, login } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

let target: Server
let targetURL = ''
let targetHits = 0

test.beforeAll(async () => {
  target = createServer(async (req, res) => {
    targetHits += 1
    if (req.url?.startsWith('/slow')) {
      await new Promise(resolve => setTimeout(resolve, 250))
    }
    res.setHeader('Content-Type', 'application/json')
    res.end(JSON.stringify({ ok: true, hits: targetHits }))
  })
  await new Promise<void>(resolve => target.listen(0, '127.0.0.1', resolve))
  const address = target.address()
  if (!address || typeof address === 'string') throw new Error('Missing fixture address')
  targetURL = `http://127.0.0.1:${address.port}`
})

test.afterAll(async () => {
  if (target) {
    await new Promise<void>((resolve, reject) => target.close(error => error ? reject(error) : resolve()))
  }
})

test('runs a multi-VUser debug session from Debug dropdown with preflight gating, live strip, disabled step controls, and stop', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  targetHits = 0

  const id = idOf(await json(await request.post('/api/v1/scripts', {
    data: {
      project_id: workspace.projectId,
      script: {
        name: 'Multi_VUser_Debug_E2E',
        version: '1.0',
        protocol: 'http',
        config: { base_url: targetURL },
        parameters: [
          {
            name: 'acct',
            type: 'list',
            values: ['a1', 'a2', 'a3'],
            selection: 'unique',
            update: 'once',
            block_size: 1,
            on_exhaustion: 'error',
          },
        ],
        actions: [
          { name: 'Work step', type: 'request', method: 'GET', target: '/slow?acct={{param.acct}}' },
        ],
      },
    },
  })))

  await page.setViewportSize({ width: 1600, height: 1000 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()

  const mode = page.getByRole('group', { name: 'Script workspace' })
  await mode.getByRole('button', { name: 'Debug', exact: true }).click()

  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run with multiple VUsers…', exact: true }).click()

  const dialog = page.getByRole('dialog', { name: 'Run with multiple VUsers', exact: true })
  await expect(dialog).toBeVisible()
  await expect(dialog).toContainText('Runtime settings used')

  // Default 5 VUsers exceeds the 3-row unique parameter pool -> server preflight blocks Start run.
  const startBtn = dialog.getByRole('button', { name: 'Start run', exact: true })
  await expect(dialog).toContainText('unique row(s)')
  await expect(startBtn).toBeDisabled()

  // Reduce VUsers to 3 and verify Duration / Ramp-up cross-validation before starting.
  await dialog.getByLabel('VUsers', { exact: true }).fill('3')
  await dialog.getByLabel('Stop after', { exact: true }).selectOption('duration')
  await dialog.getByLabel('Duration', { exact: true }).fill('15')
  const rampInput = dialog.getByLabel('Ramp-up', { exact: true })
  await rampInput.fill('20')
  await page.waitForTimeout(250)
  await expect(rampInput).toHaveValue('20')
  await expect(dialog).toContainText('Ramp-up must be strictly less than duration.')
  await expect(startBtn).toBeDisabled()

  await rampInput.fill('0')
  await expect(startBtn).toBeEnabled()
  await startBtn.click()
  await expect(dialog).toBeHidden()

  // Status strip tracks the running multi-VUser session while stepping controls stay disabled.
  const statusStrip = page.getByTestId('concurrency-status-strip')
  await expect(statusStrip).toBeVisible()
  await expect(statusStrip).toContainText('VUsers active')
  await expect(statusStrip).toContainText('iterations')

  const stepBtn = page.locator('.topbar-debug-action-step')
  const pauseBtn = page.locator('.topbar-debug-action-pause')
  await expect(stepBtn).toBeDisabled()
  await expect(stepBtn).toHaveAttribute('data-tooltip', 'Not available for a multi-VUser run')
  await expect(pauseBtn).toBeDisabled()
  await expect(pauseBtn).toHaveAttribute('data-tooltip', 'Not available for a multi-VUser run')

  await statusStrip.getByRole('button', { name: /^Stop/ }).click()
  await expect(statusStrip).toContainText('Stopped', { timeout: 15_000 })
  await expect(statusStrip.getByRole('button', { name: /^Stop/ })).toBeHidden()
  await expect.poll(() => targetHits).toBeGreaterThan(0)
})
