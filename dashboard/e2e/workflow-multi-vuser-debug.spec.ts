import { readFileSync } from 'node:fs'
import { createServer, type Server } from 'node:http'
import { test, expect, idOf, json, login } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

let target: Server
let targetURL = ''
let targetHits = 0
let inFlightRace = 0
let raceTokens: string[] = []

test.beforeAll(async () => {
  target = createServer(async (req, res) => {
    targetHits += 1
    if (req.url?.startsWith('/slow')) {
      await new Promise(resolve => setTimeout(resolve, 250))
    }
    if (req.url?.startsWith('/race')) {
      const reqUrl = new URL(req.url, 'http://127.0.0.1')
      const tok = reqUrl.searchParams.get('tok')
      if (tok) raceTokens.push(tok)
      inFlightRace += 1
      let overlapped = inFlightRace > 1
      await new Promise(resolve => setTimeout(resolve, 120))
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

test('completes a concurrency-only race run, shows summary tabs, sorting, drilldowns, and exports', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  inFlightRace = 0

  const id = idOf(await json(await request.post('/api/v1/scripts', {
    data: {
      project_id: workspace.projectId,
      script: {
        name: 'Multi_VUser_Summary_E2E',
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

  await page.setViewportSize({ width: 1600, height: 1000 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()

  const mode = page.getByRole('group', { name: 'Script workspace' })
  await mode.getByRole('button', { name: 'Debug', exact: true }).click()

  // 1) Baseline 1-VUser run passes (no concurrent race).
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  const singleSummary = page.locator('.debug-completion-summary')
  await expect(singleSummary).toBeVisible({ timeout: 20_000 })
  await expect(singleSummary).toContainText('Passed')

  // 2) 3-VUser concurrency run hits the /race contention handler and auto-opens Debug summary.
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run with multiple VUsers…', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Run with multiple VUsers', exact: true })
  await expect(dialog).toBeVisible()
  await dialog.getByLabel('VUsers', { exact: true }).fill('3')
  await dialog.getByLabel('Stop after', { exact: true }).selectOption('iterations')
  await dialog.getByLabel('Iterations per VUser', { exact: true }).fill('2')
  await dialog.getByLabel('Full capture VUsers', { exact: true }).fill('3')
  const startBtn = dialog.getByRole('button', { name: 'Start run', exact: true })
  await expect(startBtn).toBeEnabled()
  await startBtn.click()

  const summary = page.getByTestId('concurrency-debug-summary')
  await expect(summary).toBeVisible({ timeout: 30_000 })
  await expect(summary).toContainText('Failed')
  await expect(summary).toContainText('3 VUsers')

  const raceCallout = summary.getByRole('region', { name: 'Fails only under concurrency' })
  await expect(raceCallout).toBeVisible()
  await expect(raceCallout).toContainText('Contended endpoint')

  // Caveats disclosure opens cleanly.
  const caveats = summary.locator('details.concurrency-caveats')
  await caveats.locator('summary').click()
  await expect(caveats).toHaveJSProperty('open', true)

  // Exercise Requests tab & sortable columns (`aria-sort` flips ascending/descending; unsorted omit `aria-sort`).
  await summary.getByRole('tab', { name: /Requests/ }).click()
  const requestsTable = summary.getByRole('region', { name: 'Multi-VUser request summary' })
  await expect(requestsTable).toContainText('Contended endpoint')
  await requestsTable.getByRole('button', { name: 'Avg (ms)', exact: true }).click()
  await expect(requestsTable.locator('th[aria-sort]')).toHaveCount(1)

  // Switch across Transactions & Timeline tabs.
  await summary.getByRole('tab', { name: /Transactions/ }).click()
  await summary.getByRole('tab', { name: /^Timeline/ }).click()

  // Errors tab -> Filter logs and Inspect sample drilldowns.
  await summary.getByRole('tab', { name: /^Errors/ }).click()
  const errorsRegion = summary.getByRole('region', { name: 'Grouped concurrency errors' })
  await expect(errorsRegion).toContainText('Contended endpoint')
  await errorsRegion.getByRole('button', { name: 'Filter logs', exact: true }).first().click()
  await expect(page.locator('#debug-bottom-tab-console')).toHaveAttribute('aria-selected', 'true')

  const summaryTab = page.getByRole('tab', { name: 'Summary', exact: true })
  await summaryTab.click()
  await summary.getByRole('tab', { name: /^Errors/ }).click()
  await errorsRegion.getByRole('button', { name: 'Inspect sample', exact: true }).first().click()
  await expect(summary).toBeHidden()

  // VUsers tab -> View in timeline drilldown.
  await summaryTab.click()
  await summary.getByRole('tab', { name: /^VUsers/ }).click()
  const vusersRegion = summary.getByRole('region', { name: 'Per-VUser execution summary' })
  await vusersRegion.getByRole('button', { name: 'View in timeline', exact: true }).first().click()
  await expect(page.locator('#debug-bottom-tab-timeline')).toHaveAttribute('aria-selected', 'true')

  // Exports: JSON, CSV (check Overview + Requests sections), and log.
  await summaryTab.click()
  const [jsonDownload] = await Promise.all([
    page.waitForEvent('download'),
    summary.getByRole('button', { name: 'Export JSON', exact: true }).click(),
  ])
  expect(jsonDownload.suggestedFilename()).toMatch(/\.json$/)

  const [csvDownload] = await Promise.all([
    page.waitForEvent('download'),
    summary.getByRole('button', { name: 'Export CSV', exact: true }).click(),
  ])
  expect(csvDownload.suggestedFilename()).toMatch(/\.csv$/)
  const csvPath = await csvDownload.path()
  expect(csvPath).toBeTruthy()
  const csvText = readFileSync(csvPath!, 'utf8')
  expect(csvText).toContain('Overview')
  expect(csvText).toContain('Requests')

  const [logDownload] = await Promise.all([
    page.waitForEvent('download'),
    summary.getByRole('button', { name: 'Download log', exact: true }).click(),
  ])
  expect(logDownload.suggestedFilename()).toMatch(/\.log$/)
})

test('verifies unique-data contention grouping, light/dark themes, and narrow width without horizontal overflow', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  inFlightRace = 0
  raceTokens = []

  const id = idOf(await json(await request.post('/api/v1/scripts', {
    data: {
      project_id: workspace.projectId,
      script: {
        name: 'Multi_VUser_Section7_UI_E2E',
        version: '1.0',
        protocol: 'http',
        config: { base_url: targetURL },
        parameters: [
          {
            name: 'race_tok',
            type: 'list',
            values: ['u1', 'u2', 'u3', 'u4', 'u5', 'u6', 'u7'],
            selection: 'unique',
            update: 'each_iteration',
            on_exhaustion: 'error',
          },
        ],
        actions: [
          { name: 'Healthy check', type: 'request', method: 'GET', target: '/ok' },
          { name: 'Contended unique endpoint', type: 'request', method: 'GET', target: '/race?tok={{param.race_tok}}' },
        ],
      },
    },
  })))

  await page.setViewportSize({ width: 960, height: 800 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()

  const themePicker = page.getByRole('radiogroup', { name: 'Dashboard color theme', exact: true })
  const assertNoDocumentOverflow = async () => {
    const metrics = await page.evaluate(() => ({
      scrollWidth: document.documentElement.scrollWidth,
      clientWidth: document.documentElement.clientWidth,
    }))
    expect(metrics.scrollWidth).toBeLessThanOrEqual(metrics.clientWidth + 2)
  }

  // Switch theme -> light before opening debugger workspace and verify narrow layout fits.
  await themePicker.locator('[data-theme-option="light"]').click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')

  const mode = page.getByRole('group', { name: 'Script workspace' })
  await mode.getByRole('button', { name: 'Debug', exact: true }).click()

  // Single-user baseline consumes 1 unique row (u1) and passes with 0 contention errors.
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  const singleSummary = page.locator('.debug-completion-summary')
  await expect(singleSummary).toBeVisible({ timeout: 20_000 })
  await expect(singleSummary).toContainText('Passed')

  // Open multi-VUser dialog at 960x800 in light theme, switch to dark, check no overflow.
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run with multiple VUsers…', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Run with multiple VUsers', exact: true })
  await expect(dialog).toBeVisible()
  await assertNoDocumentOverflow()

  await dialog.getByLabel('VUsers', { exact: true }).fill('3')
  await dialog.getByLabel('Stop after', { exact: true }).selectOption('iterations')
  await dialog.getByLabel('Iterations per VUser', { exact: true }).fill('2')
  await dialog.getByLabel('Full capture VUsers', { exact: true }).fill('3')
  await expect(dialog.getByText(/race_tok/)).toBeVisible()
  const startBtn = dialog.getByRole('button', { name: 'Start run', exact: true })
  await expect(startBtn).toBeEnabled()
  await startBtn.click()

  const summary = page.getByTestId('concurrency-debug-summary')
  await expect(summary).toBeVisible({ timeout: 30_000 })
  await expect(summary).toContainText('Failed')

  // Verify single grouped error row & "Fails only under concurrency" at 960x800 in light theme.
  const raceCallout = summary.getByRole('region', { name: 'Fails only under concurrency' })
  await expect(raceCallout).toBeVisible()
  await expect(raceCallout).toContainText('Contended unique endpoint')
  await assertNoDocumentOverflow()
  await summary.getByRole('tab', { name: /^Errors/ }).click()
  const errorsRegion = summary.getByRole('region', { name: 'Grouped concurrency errors' })
  await expect(errorsRegion.locator('tbody tr')).toHaveCount(1)
  await expect(errorsRegion).toContainText('Contended unique endpoint')
  await expect(errorsRegion.locator('tbody tr')).toContainText(/VUser \d+/)
  await assertNoDocumentOverflow()

  const lightSurface = await summary.evaluate(el => ({
    bodyBg: getComputedStyle(document.body).backgroundColor,
    text: getComputedStyle(el).color,
    rootBg: getComputedStyle(document.documentElement).getPropertyValue('--bg-primary').trim(),
  }))
  expect(lightSurface.bodyBg).not.toBe('rgba(0, 0, 0, 0)')

  // Switch across all summary tabs at 960x800 and check zero horizontal document overflow.
  for (const tabPattern of [/^Requests/, /^Transactions/, /^VUsers/, /^Timeline/]) {
    await summary.getByRole('tab', { name: tabPattern }).click()
    await assertNoDocumentOverflow()
  }

  // Toggle theme to dark on the live summary and verify CSS theme tokens apply without overflow.
  await themePicker.locator('[data-theme-option="dark"]').click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  const escapeRegExp = (value: string) => value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  await expect.poll(async () => summary.evaluate(el => ({
    bodyBg: getComputedStyle(document.body).backgroundColor,
    text: getComputedStyle(el).color,
    rootBg: getComputedStyle(document.documentElement).getPropertyValue('--bg-primary').trim(),
  }))).toEqual({
    rootBg: expect.stringMatching(/\S/),
    bodyBg: expect.not.stringMatching(new RegExp(`^(${escapeRegExp(lightSurface.bodyBg)}|rgba\\(0, 0, 0, 0\\))$`)),
    text: expect.not.stringMatching(new RegExp(`^${escapeRegExp(lightSurface.text)}$`)),
  })
  await assertNoDocumentOverflow()

  // Assert unique-data tokens were received by single + concurrency invocations (1 + 6 = 7) and all 6 concurrency requests used disjoint rows.
  expect(raceTokens.length).toBe(7)
  expect(new Set(raceTokens.slice(1)).size).toBe(6)
})
