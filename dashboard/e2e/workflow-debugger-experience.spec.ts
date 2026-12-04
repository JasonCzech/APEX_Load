import { createServer, type Server } from 'node:http'
import { readFile } from 'node:fs/promises'
import type { Locator } from '@playwright/test'
import { test, expect, idOf, json, login, expectDebugOutcome, inspectorPanel, inspectorTab, inspectorVerdict, openInspectorTab } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

let target: Server
let targetURL = ''
let capturePageGate: Promise<void> | undefined
test.beforeAll(async () => {
  target = createServer(async (req, res) => {
    if (req.url === '/har-start') {
      res.writeHead(307, { Location: '/har-end', 'Content-Type': 'application/json' }); res.end('{"hop":true}'); return
    }
    if (req.url === '/har-body-page') {
      res.setHeader('Content-Type', 'text/html'); res.end(`<script>fetch('/har-start',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({value:'request-visible',password:'private-password'})}).then(r=>r.json()).then(()=>document.body.textContent='ready')</script>`); return
    }
    if (req.url === '/har-end') {
      res.setHeader('Content-Type', 'application/json'); res.end(JSON.stringify({ value: 'response-visible', access_token: 'private-token' })); return
    }
    if (req.url === '/capture-page') {
      await capturePageGate
      res.setHeader('Content-Type', 'text/html'); res.end('<img src="/capture-resource">'); return
    }
    if (req.url === '/layout-short') {
      res.setHeader('Content-Type', 'application/json'); res.end(JSON.stringify({ status: 'ready' })); return
    }
    if (req.url === '/layout-long') {
      res.setHeader('Content-Type', 'application/json')
      res.end(JSON.stringify({ lines: Array.from({ length: 40 }, (_, index) => `Retained response line ${index + 1}`), tail: 'last-retained-response-value' }))
      return
    }
    if (req.url === '/timing-total') await new Promise(resolve => setTimeout(resolve, 30))
    res.setHeader('Content-Type', 'application/json'); res.end(JSON.stringify({ customer: 'debug-customer', path: req.url, message: 'diagnostic evidence' }))
  })
  await new Promise<void>(resolve => target.listen(0, '127.0.0.1', resolve))
  const address = target.address(); if (!address || typeof address === 'string') throw new Error('Missing fixture address')
  targetURL = `http://127.0.0.1:${address.port}`
})
test.afterAll(async () => { if (target) await new Promise<void>((resolve, reject) => target.close(error => error ? reject(error) : resolve())) })

test('debugger captures successful evidence, diagnoses runtime failure, repairs a draft and retains protocol-correct history', async ({ page }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const id = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
    name: 'Debugger_operator_journey', version: '1.0', protocol: 'http', config: { base_url: targetURL },
    parameters: [
      { name: 'region', type: 'list', values: ['us-east'], update: 'once' },
      { name: 'env_tier', type: 'list', values: ['staging'], update: 'each_iteration' },
    ],
    actions: [{ name: 'Get customer', type: 'request', method: 'GET', target: '/customer', extractors: [{ name: 'customer', source: 'body', type: 'jsonpath', expression: '$.customer' }] }, { name: 'Check order', type: 'request', method: 'GET', target: '/order/{{var.customer}}', assertions: [{ type: 'status_code', expected: 201 }] }, { name: 'Finish', type: 'request', method: 'GET', target: '/finish' }],
  } } })))
  await page.setViewportSize({ width: 1800, height: 1100 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  const mode = page.getByRole('group', { name: 'Script workspace' })
  await mode.getByRole('button', { name: 'Debug', exact: true }).click()
  await page.getByRole('button', { name: 'Debug options (0)', exact: true }).click()
  const options = page.getByRole('region', { name: 'Debug options' })
  await expect(page.locator('[data-testid="debug-runtime-overrides-entry"]')).toHaveCount(0)
  const collapsedBounds = (await options.boundingBox())!
  await options.locator('[data-testid="debug-section-har-capture"] > summary').click()
  const expandedBounds = (await options.boundingBox())!
  expect(expandedBounds.height).toBeGreaterThan(collapsedBounds.height)
  const checkOptionAlignment = async () => {
    const alignments = await options.locator('label.replay-checkbox').evaluateAll(labels => labels.map(label => {
      const checkbox = label.querySelector('input[type="checkbox"]')!
      return { direction: getComputedStyle(label).flexDirection, inset: checkbox.getBoundingClientRect().left - label.getBoundingClientRect().left, width: checkbox.getBoundingClientRect().width }
    }))
    expect(alignments).toHaveLength(6)
    expect(alignments.every(item => item.direction === 'row' && item.inset < 24 && item.width < 30)).toBe(true)
  }
  await checkOptionAlignment()
  await page.setViewportSize({ width: 900, height: 850 })
  await checkOptionAlignment()
  await page.setViewportSize({ width: 1800, height: 1100 })
  await options.locator('[data-testid="debug-section-har-capture"] > summary').click()
  await options.getByRole('checkbox', { name: 'Step through (start paused)' }).check()
  await options.getByRole('checkbox', { name: 'Break on failure', exact: true }).check()
  await options.locator('[data-testid="debug-section-identity-profiles"] > summary').click()
  await options.getByLabel('Profile name', { exact: true }).fill('Step and inspect')
  await options.getByRole('button', { name: 'Save profile', exact: true }).click()
  await expect(options).toContainText('Saved execution controls only')
  await options.getByRole('checkbox', { name: 'Step through (start paused)' }).uncheck()
  await options.getByRole('combobox', { name: /^Run profile/ }).selectOption('Step and inspect')
  await expect(options.getByRole('checkbox', { name: 'Step through (start paused)' })).toBeChecked()
  await options.getByRole('button', { name: 'Done', exact: true }).click()
  await page.locator('.topbar-debug-action-run').click()
  await expect(page.getByRole('menuitem', { name: 'Run to breakpoint', exact: true })).toBeDisabled()
  // The run-through modes ignore Step through (start paused); step mode starts paused.
  await page.getByRole('menuitem', { name: 'Run in step mode', exact: true }).click()
  await expect(page.getByRole('status').filter({ hasText: 'Paused before: Get customer' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Running…', exact: true })).toHaveCount(0)
  await page.getByRole('button', { name: 'Step', exact: true }).click()
  // Paused again, the debugger shows the request about to run, with the value
  // the step just extracted filled in; the step that ran is one click away.
  await expect(page.getByRole('status').filter({ hasText: 'Paused before: Check order' })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Next request' })).toContainText('/order/debug-customer')
  await page.getByRole('complementary', { name: 'Actions', exact: true }).getByRole('treeitem', { name: 'Get customer' }).click()
  // The inspected step passed and its captured response body is shown on the default Response tab.
  // A plain line, not a live region: it describes the selection rather than announcing it.
  await expect(inspectorVerdict(page).locator('.rr-inspector-verdict-line')).toHaveText('Passed · HTTP 200')
  await expect(inspectorVerdict(page).getByRole('status')).toHaveCount(0)
  await expect(inspectorTab(page, 'Response')).toHaveAttribute('aria-selected', 'true')
  await expect(inspectorPanel(page, 'Response').locator('.debugger-snapshot-body')).toContainText('debug-customer')
  // Inspecting a step stops following; follow again before continuing.
  await page.getByLabel('Follow execution', { exact: true }).check()
  await expect(page.getByRole('region', { name: 'Next request' })).toContainText('/order/debug-customer')
  await expect(page.getByRole('button', { name: 'Continue', exact: true })).toBeEnabled()
  await page.getByRole('button', { name: 'Continue', exact: true }).click()
  await expect(inspectorVerdict(page).getByRole('alert')).toContainText('expected status 201, got 200')
  await page.getByRole('tab', { name: /^Problems/ }).click()
  const problems = page.getByRole('tabpanel', { name: 'Problems' })
  await expect(problems).toContainText('1 runtime failures')
  await expect(problems.getByRole('button', { name: /Check order/ })).toBeVisible()
  await expect(problems).not.toContainText('No problems detected')
  await page.getByRole('button', { name: 'Continue', exact: true }).click()
  await expectDebugOutcome(page, 'failed')
  await page.getByRole('button', { name: 'Edit this action', exact: true }).click()
  const expected = page.getByLabel('Check 1 status', { exact: true })
  await expect(expected).toBeFocused(); await expected.fill('200')
  await mode.getByRole('button', { name: 'Debug', exact: true }).click()
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run in step mode', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Continue', exact: true })).toBeEnabled()
  await page.getByRole('button', { name: 'Continue', exact: true }).click()
  await expectDebugOutcome(page, 'passed')
  await expect(page.locator('.script-evidence-states')).toHaveCount(0)
  await page.getByText('Recent runs (1) · Compare evidence', { exact: true }).click()
  await expect(page.getByLabel('Historical execution')).toBeVisible()
  await expect(page.getByText('Waiting for the first browser event')).toHaveCount(0)
  await page.getByRole('button', { name: 'Pin comparison baseline' }).click()
  await page.getByText('Compare baseline with current run', { exact: true }).click()
  await expect(page.locator('.debug-run-history')).toContainText('Outcome')
  await page.getByText('Recent runs (1) · Compare evidence', { exact: true }).click()
  await expect(page.getByRole('button', { name: 'Close script editor', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Script history', exact: true })).toBeVisible()
  await expect(page.locator('.debug-session-bar').getByRole('button', { name: 'Close script editor', exact: true })).toHaveCount(0)
  await expect(page.locator('.debug-session-bar').getByRole('button', { name: 'History', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'More actions for script editor', exact: true })).toHaveCount(0)
  await page.getByRole('tab', { name: 'Run configuration', exact: true }).click()
  await expect(page.getByRole('region', { name: 'Debug detail', exact: true }).getByRole('table', { name: 'Effective run configuration', exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Debug detail', exact: true }).locator('.table-pagination-toolbar')).toHaveCount(0)
  await page.getByRole('tab', { name: 'Variables', exact: true }).click()
  const variablesSubtabs = page.getByRole('tablist', { name: 'Variables views', exact: true })
  await expect(variablesSubtabs.getByRole('tab', { name: 'Current values', exact: true })).toHaveAttribute('aria-selected', 'true')
  await expect(variablesSubtabs.getByRole('tab', { name: 'Parameter sources & refresh cadence', exact: true })).toHaveAttribute('aria-selected', 'false')
  // An ended session opens on recorded values rather than an empty current state.
  await expect(page.getByRole('combobox', { name: 'Values at', exact: true })).not.toHaveValue('current')
  await expect(page.getByRole('region', { name: 'Variable watches' })).toContainText('This is historical evidence, not current engine state.')
  await page.getByRole('combobox', { name: 'Values at', exact: true }).selectOption('current')
  await expect(page.getByRole('region', { name: 'Variable watches' })).toContainText('Current state unavailable: the session has ended.')
  await page.getByRole('combobox', { name: 'Values at', exact: true }).selectOption('retained')
  const watchesRegion = page.getByRole('region', { name: 'Variable watches' })
  await expect(watchesRegion.locator('.table-pagination-toolbar')).toHaveCount(0)
  await expect(page.getByRole('region', { name: 'Debug detail', exact: true }).getByRole('button', { name: 'Edit definition in Author' })).toHaveCount(0)
  await expect(page.getByRole('region', { name: 'Debug detail', exact: true }).getByRole('button', { name: 'Find usages in source' })).toHaveCount(0)
  await expect(watchesRegion).toContainText('param.region')
  await expect(watchesRegion).toContainText('us-east')
  await expect(watchesRegion).toContainText('param.env_tier')
  const typeFilterGroup = watchesRegion.getByRole('group', { name: 'Filter by parameter or variable type', exact: true })
  const watchesTable = watchesRegion.locator('table.debug-watch-table')
  await expect(typeFilterGroup).toBeVisible()
  await typeFilterGroup.getByRole('button', { name: 'List', exact: true }).click()
  await expect(watchesTable).toContainText('param.region')
  await expect(watchesTable).not.toContainText('debug-customer')
  await typeFilterGroup.getByRole('button', { name: 'Variable', exact: true }).click()
  await expect(watchesTable).toContainText('param.region')
  await expect(watchesTable).toContainText('debug-customer')
  await typeFilterGroup.getByRole('button', { name: 'All types', exact: true }).click()
  await page.getByRole('button', { name: 'Pin customer', exact: true }).click()
  await page.getByLabel('Search variables', { exact: true }).fill('customer')
  await expect(watchesRegion).toContainText('debug-customer')
  await variablesSubtabs.getByRole('tab', { name: 'Parameter sources & refresh cadence', exact: true }).click()
  const sourcesRegion = page.getByRole('region', { name: 'Parameter sources & refresh cadence', exact: true })
  await expect(sourcesRegion).toBeVisible()
  await expect(sourcesRegion.locator('details')).toHaveCount(0)
  const sourcesTable = sourcesRegion.getByRole('table', { name: 'Parameter sources and refresh cadence', exact: true })
  await expect(sourcesTable).toBeVisible()
  await sourcesTable.getByRole('button', { name: /^Parameter/ }).click()
  await expect(sourcesTable.locator('tbody tr').first()).toContainText('env_tier')
  await sourcesTable.getByRole('button', { name: /^Parameter/ }).click()
  await expect(sourcesTable.locator('tbody tr').first()).toContainText('region')
  await sourcesRegion.getByRole('combobox', { name: 'Refresh', exact: true }).selectOption('once')
  await expect(sourcesTable.locator('tbody tr')).toHaveCount(1)
  await expect(sourcesTable.locator('tbody tr').first()).toContainText('region')
  await sourcesRegion.getByRole('combobox', { name: 'Refresh', exact: true }).selectOption('all')
  await variablesSubtabs.getByRole('tab', { name: 'Current values', exact: true }).click()
  await page.getByRole('tab', { name: 'Timeline', exact: true }).click()
  const timeline = page.locator('.debug-execution-timeline')
  const timelineGrid = timeline.getByRole('treegrid', { name: 'Execution timeline waterfall', exact: true })
  await expect(timelineGrid).toBeVisible()
  const timelineRow = (name: string) => timelineGrid.locator('.wf-row[data-node-id]').filter({ has: page.locator('.wf-name-label').getByText(name, { exact: true }) }).first()
  await page.getByLabel('Find execution').fill('Check order')
  const checkOrderRow = timelineRow('Check order')
  await checkOrderRow.click()
  const rowDetails = timeline.getByRole('complementary', { name: 'Selected row details', exact: true })
  await expect(rowDetails).toContainText('Check order')
  const timingBreakdown = rowDetails.getByLabel('Timing breakdown', { exact: true })
  await expect(timingBreakdown).toBeVisible()
  await expect(timingBreakdown).toContainText('Connection preparation')
  await expect(timingBreakdown).toContainText('Request and response')
  await expect(timingBreakdown).toContainText('Waiting (TTFB)')
  await timeline.getByRole('group', { name: 'Timeline scale', exact: true }).getByRole('button', { name: 'Stacked (100%)', exact: true }).click()
  await expect(timeline.locator('.wf-axis')).toContainText('100%')
  await timeline.getByRole('group', { name: 'Timeline scale', exact: true }).getByRole('button', { name: 'Waterfall (session)', exact: true }).click()
  // A phase-total segment is the no-timing fallback; debug runs retain HAR timings by default.
  expect(await checkOrderRow.locator('.wf-seg:not(.phase-total)').count()).toBeGreaterThan(0)
  await expect(page.locator('.debug-selection-status')).toContainText('Inspecting action 2')
  await expect(page.getByRole('tab', { name: 'Output', exact: true })).toHaveCount(0)
  await page.getByRole('tab', { name: 'Summary', exact: true }).click()
  const downloadPromise = page.waitForEvent('download')
  await page.getByRole('button', { name: 'Export session', exact: true }).click()
  const download = await downloadPromise
  const path = await download.path(); expect(path).toBeTruthy()
  const exported = JSON.parse(await readFile(path!, 'utf8'))
  expect(exported.report.success).toBe(true)
  expect(exported.replay_options.capture).toBe('diagnostic')
  expect(exported.replay_options.variables).toBeUndefined()
  await page.setViewportSize({ width: 900, height: 850 })
  await expect(page.getByRole('button', { name: 'Export session', exact: true })).toBeVisible()
  await page.screenshot({ path: testInfo.outputPath('debugger-operator-experience.png'), fullPage: true })
  await page.setViewportSize({ width: 1800, height: 1100 })
  await mode.getByRole('button', { name: 'Author', exact: true }).click()
  await page.getByRole('tab', { name: 'Data and parameters', exact: true }).click()
  const paramActions = page.locator('.parameter-workspace-actions')
  await expect(paramActions.getByLabel('New parameter type', { exact: true })).toHaveCount(0)
  await expect(paramActions.getByRole('button', { name: 'Auto params', exact: true })).toHaveCount(0)
  await expect(paramActions.getByRole('button', { name: 'Deep scan', exact: true })).toHaveCount(0)
  await paramActions.getByRole('button', { name: '+ Add parameter', exact: true }).click()
  const addParamDialog = page.getByRole('dialog', { name: 'Add parameter', exact: true })
  await expect(addParamDialog).toBeVisible()
  await expect(addParamDialog.getByLabel('New parameter type', { exact: true })).toBeVisible()
  await expect(addParamDialog.getByLabel('Import data file', { exact: true })).toBeVisible()
  await expect(addParamDialog.getByRole('button', { name: 'Auto params', exact: true })).toBeVisible()
  await expect(addParamDialog.getByRole('button', { name: 'Deep scan', exact: true })).toBeVisible()
  await addParamDialog.getByLabel('Parameter name', { exact: true }).fill('random_region')
  await addParamDialog.getByLabel('New parameter type', { exact: true }).selectOption('file')
  await addParamDialog.getByLabel('Selection for random_region', { exact: true }).selectOption('random')
  await addParamDialog.getByLabel('Import data file', { exact: true }).setInputFiles({
    name: 'regions.csv',
    mimeType: 'text/csv',
    buffer: Buffer.from('region\nalpha\nbeta\n'),
  })
  await expect(addParamDialog).toContainText('regions.csv')
  await addParamDialog.getByRole('button', { name: 'Create parameter', exact: true }).click()
  await expect(addParamDialog).toHaveCount(0)
  await expect(page.getByRole('navigation', { name: 'Parameter selection', exact: true }).getByRole('button', { name: /random_region/ })).toHaveAttribute('aria-current', 'true')
  await mode.getByRole('button', { name: 'Debug', exact: true }).click()
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  const warningBanner = page.locator('.editor-feedback-strip .editor-toast.warning')
  await expect(warningBanner).toContainText('Debugger replay validates one deterministic VUser path; randomized or VUser-partitioned parameter data still requires a scenario shakeout before load execution.')
  await warningBanner.getByRole('button', { name: 'Close message', exact: true }).click()
  await expect(warningBanner).toHaveCount(0)
})

test('request and response code fills the debug pane and follows dock resizing', async ({ page }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const id = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
    name: 'Debugger_payload_height', version: '1.0', protocol: 'http', config: { base_url: targetURL },
    actions: [
      { name: 'Short payload', type: 'request', method: 'POST', target: '/layout-short', body: 'debug-customer' },
      { name: 'Long payload', type: 'request', method: 'POST', target: '/layout-long', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ items: Array.from({ length: 30 }, (_, index) => `Request line ${index + 1}`), tail: 'last-retained-request-value' }) },
    ],
  } } })))
  // Leave enough height for the evidence metadata and both payloads when the dock is open.
  await page.setViewportSize({ width: 1800, height: 1800 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  await expect(page.getByText('About debug evidence')).toHaveCount(0)
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  await expectDebugOutcome(page, 'passed')
  const actions = page.getByRole('complementary', { name: 'Actions', exact: true })
  await actions.getByRole('treeitem', { name: /^Short payload/ }).click()
  const detail = page.getByRole('tabpanel', { name: 'Request/Response', exact: true })
  await expect(page.getByRole('region', { name: 'Debug detail', exact: true })).toBeVisible()
  const requestCard = detail.locator('.replay-code-block').filter({ has: page.locator('.replay-code-block-header .replay-detail-label').filter({ hasText: /^Request$/ }) })
  const responseCard = detail.locator('.replay-code-block').filter({ has: page.locator('.replay-code-block-header .replay-detail-label').filter({ hasText: /^Response$/ }) })
  // The inspector shows one payload at a time: Response (default) or Request ("Sent on the wire" by default).
  // Inactive views stay mounted (so drafts survive), hidden.
  const requestView = page.getByRole('group', { name: 'Request view', exact: true })
  await expect(responseCard.locator('.snapshot-code')).toContainText('ready')
  await expect(responseCard).toBeVisible()
  await expect(requestCard).toBeHidden()
  await openInspectorTab(page, 'Request')
  await expect(requestView.getByRole('button', { name: 'Sent on the wire', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await expect(requestCard.locator('.snapshot-code')).toContainText('debug-customer')
  await expect(requestCard).toBeVisible()
  await expect(responseCard).toBeHidden()
  if (await page.getByRole('button', { name: 'Collapse logs and problems', exact: true }).isVisible()) {
    await page.getByRole('button', { name: 'Collapse logs and problems', exact: true }).click()
  }

  // Each payload is measured on its own sub-tab, where it is the only payload in the panel.
  const payloadCards = [['Request', requestCard], ['Response', responseCard]] as const
  const geometry = async () => {
    const result = []
    for (const [tab, card] of payloadCards) {
      await openInspectorTab(page, tab)
      result.push(await card.evaluate(element => {
        const code = element.querySelector<HTMLElement>('.snapshot-code')!
        const body = code.closest('.debugger-snapshot-body') || code.parentElement!
        const buttons = Array.from(body.querySelectorAll<HTMLElement>('.snapshot-body-actions')).at(-1)!
        const scrollport = element.closest<HTMLElement>('.debugger-center-body')!
        const codeBounds = code.getBoundingClientRect()
        // The payload card is the last block in its sub-tab panel, so it must reach the pane bottom itself.
        const cardBounds = element.getBoundingClientRect()
        const scrollBounds = scrollport.getBoundingClientRect()
        return {
          codeHeight: codeBounds.height,
          codeToActionsGap: buttons.getBoundingClientRect().top - codeBounds.bottom,
          cardBottomGap: scrollBounds.top + scrollport.clientTop + scrollport.clientHeight - parseFloat(getComputedStyle(scrollport).paddingBottom) - cardBounds.bottom,
          bodyBottomGap: body.getBoundingClientRect().bottom - buttons.getBoundingClientRect().bottom,
        }
      }))
    }
    return result
  }
  const expectFilledBodies = async () => {
    await expect.poll(async () => (await geometry()).map(bounds => ({
      ...bounds,
      fillsPane: bounds.codeHeight > 40 && Math.abs(bounds.cardBottomGap) <= 30
        && bounds.codeToActionsGap >= 0 && bounds.codeToActionsGap <= 12
        && Math.abs(bounds.bodyBottomGap) <= 2,
    })), { message: 'Each payload code area must stretch to its actions and the remaining debug pane height' }).toMatchObject([{ fillsPane: true }, { fillsPane: true }])
    return geometry()
  }
  const collapsed = await expectFilledBodies()
  await page.getByRole('button', { name: 'Expand logs and problems', exact: true }).click()
  const expanded = await expectFilledBodies()
  for (let index = 0; index < expanded.length; index++) expect(collapsed[index].codeHeight - expanded[index].codeHeight).toBeGreaterThan(80)
  const separator = page.getByRole('separator', { name: 'Resize bottom panel', exact: true })
  await separator.focus()
  await separator.press('End')
  await expect(separator).toHaveAttribute('aria-valuemax', '900')
  await expect(separator).toHaveAttribute('aria-valuenow', '900')
  const dockBoxAtMax = await page.getByRole('region', { name: 'Debug dock', exact: true }).boundingBox()
  expect(dockBoxAtMax?.height).toBeCloseTo(900, 0)
  await separator.press('Home')
  const resized = await expectFilledBodies()
  for (let index = 0; index < resized.length; index++) expect(resized[index].codeHeight - expanded[index].codeHeight).toBeGreaterThan(40)
  await page.getByRole('button', { name: 'Collapse logs and problems', exact: true }).click()
  await page.setViewportSize({ width: 1800, height: 1600 })
  const shorterViewport = await expectFilledBodies()
  for (let index = 0; index < shorterViewport.length; index++) expect(collapsed[index].codeHeight - shorterViewport[index].codeHeight).toBeGreaterThan(80)
  await page.screenshot({ path: testInfo.outputPath('debugger-payload-height.png') })

  // Long payloads scroll inline inside bounded code boxes in the Request/Response center panel while keeping Open full body.
  await actions.getByRole('treeitem', { name: /^Long payload/ }).click()
  await page.setViewportSize({ width: 1400, height: 900 })
  // As scripted, a body that is not a form keeps its preview under a plain Body label.
  const resolvedBodyCard = detail.locator('.replay-code-block').filter({ has: page.locator('.replay-detail-label').filter({ hasText: /^Body$/ }) })
  const cardWidth = (card: Locator) => card.evaluate((el: HTMLElement) => el.getBoundingClientRect().width)
  const expectScrollableCode = async (codeBox: Locator) => {
    await codeBox.scrollIntoViewIfNeeded()
    const scrollMetrics = await codeBox.evaluate((el: HTMLElement) => {
      const style = getComputedStyle(el)
      el.scrollTop = el.scrollHeight
      return {
        overflowY: style.overflowY,
        clientHeight: el.clientHeight,
        scrollHeight: el.scrollHeight,
        scrollTop: el.scrollTop,
      }
    })
    expect(scrollMetrics.overflowY).toBe('auto')
    expect(scrollMetrics.scrollHeight).toBeGreaterThan(scrollMetrics.clientHeight)
    expect(scrollMetrics.scrollTop).toBeGreaterThan(0)
  }
  // Request › As scripted shows the resolved body; Sent on the wire replaces it with the wire request.
  await openInspectorTab(page, 'Request')
  await requestView.getByRole('button', { name: 'As scripted', exact: true }).click()
  await expect(requestView.getByRole('button', { name: 'As scripted', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await expect(resolvedBodyCard.locator('pre.snapshot-code')).toContainText('last-retained-request-value')
  await expect(requestCard).toHaveCount(0)
  const resolvedBodyWidth = await cardWidth(resolvedBodyCard)
  await expectScrollableCode(resolvedBodyCard.locator('pre.snapshot-code'))
  await requestView.getByRole('button', { name: 'Sent on the wire', exact: true }).click()
  await expect(requestView.getByRole('button', { name: 'Sent on the wire', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await expect(requestCard.locator('pre.snapshot-code')).toContainText('last-retained-request-value')
  await expect(resolvedBodyCard).toHaveCount(0)
  const requestWidth = await cardWidth(requestCard)
  expect(requestWidth).toBeGreaterThan(220)
  expect(Math.abs(resolvedBodyWidth - requestWidth)).toBeLessThanOrEqual(2)
  await expectScrollableCode(requestCard.locator('pre.snapshot-code'))
  await requestCard.scrollIntoViewIfNeeded()
  await page.screenshot({ path: testInfo.outputPath('debugger-right-rail-scrollable.png') })
  await openInspectorTab(page, 'Response')
  await expect(responseCard.locator('pre.snapshot-code')).toContainText('last-retained-response-value')
  expect(Math.abs(await cardWidth(responseCard) - requestWidth)).toBeLessThanOrEqual(2)
  await expectScrollableCode(responseCard.locator('pre.snapshot-code'))

  // Full retained payloads remain reachable through the existing preview control.
  await page.setViewportSize({ width: 900, height: 1000 })
  const paneSwitch = page.getByRole('group', { name: 'Debug panes', exact: true })
  if (await paneSwitch.isVisible()) await paneSwitch.getByRole('button', { name: 'Editor', exact: true }).click()
  await responseCard.getByRole('button', { name: 'Open full body', exact: true }).click()
  const fullBody = page.getByRole('dialog', { name: 'Full body', exact: true })
  const lastValue = fullBody.getByText('"last-retained-response-value"', { exact: true })
  await lastValue.scrollIntoViewIfNeeded()
  await expect(lastValue).toBeVisible()
  await fullBody.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(responseCard.getByRole('button', { name: 'Open full body', exact: true })).toBeVisible()
})

test('run-to starts at the beginning and consumes its temporary breakpoint without deleting a permanent breakpoint', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request, workspace = await createWorkspace(request)
  const id = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: { name: 'Debugger_run_to', version: '1.0', protocol: 'http', config: { base_url: targetURL }, actions: [{ name: 'First', type: 'request', method: 'GET', target: '/first' }, { name: 'Second', type: 'request', method: 'GET', target: '/second' }] } } })))
  await page.setViewportSize({ width: 1800, height: 1100 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  await page.getByRole('button', { name: 'Add breakpoint on Second', exact: true }).click()
  await page.getByText('Breakpoints (1)', { exact: true }).click()
  const hitCount = page.getByLabel('Break on hit', { exact: true })
  await hitCount.fill('12')
  await expect(hitCount).toHaveValue('12')
  await hitCount.press('Enter')
  await expect(hitCount).toHaveValue('12')
  await page.getByRole('button', { name: 'Disable all breakpoints', exact: true }).click()
  await page.getByText('Breakpoints (1)', { exact: true }).click()
  await page.getByRole('complementary', { name: 'Actions', exact: true }).getByRole('treeitem', { name: /^Second/ }).click()
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run to selected action', exact: true }).click()
  await expect(page.getByRole('status').filter({ hasText: 'Paused before: Second' })).toBeVisible()
  await expect(page.locator('.debugger-live-strip')).toContainText('1 recorded executions')
  await expect(page.getByText('Breakpoints (1)', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: 'Continue', exact: true }).click()
  await expectDebugOutcome(page, 'passed')
})


test('failures-only debugger capture preserves fetched resource evidence', async ({ page }, testInfo) => {
  let suppressedTerminalMessages = 0
  await page.routeWebSocket(/\/api\/v1\/(?:ws|(?:script-debug|replay)\/sessions\/[^/]+\/events)/, socket => {
    const server = socket.connectToServer()
    server.onMessage(message => {
      const type = (JSON.parse(message.toString()) as { type?: string }).type
      if (type?.startsWith('script_debug_')) {
        if (['script_debug_completed', 'script_debug_failed', 'script_debug_stopped'].includes(type)) suppressedTerminalMessages++
        return
      }
      socket.send(message)
    })
  })
  let releaseCapturePage!: () => void
  capturePageGate = new Promise(resolve => { releaseCapturePage = resolve })
  try {
    if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
    const request = page.context().request
    const workspace = await createWorkspace(request)
    const id = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
      name: 'Resource_failure_evidence', version: '1.0', protocol: 'http',
      config: { base_url: targetURL, browser_emulation: { cache: { download_non_html_resources: true } }, results: { message_detail: { mode: 'sampled', sample_rate: 1, include_resources: true, max_items: 7, max_item_bytes: 65536, max_total_bytes: 131072 } } },
      actions: [{ name: 'Failing page check', type: 'request', method: 'GET', target: '/capture-page', assertions: [{ type: 'status_code', expected: 201 }] }],
    } } })))
    await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
    if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
    await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
    await page.getByRole('button', { name: 'Debug options (0)', exact: true }).click()
    const options = page.getByRole('region', { name: 'Debug options' })
    await options.getByRole('combobox', { name: 'Evidence capture', exact: true }).selectOption('errors')
    await options.getByRole('button', { name: 'Done', exact: true }).click()
    const started = page.waitForResponse(response => response.request().method() === 'POST' && new URL(response.url()).pathname.endsWith('/debug/sessions'))
    const recovered = page.waitForResponse(async response => {
      if (response.request().method() !== 'GET' || !new URL(response.url()).pathname.startsWith('/api/v1/replay/sessions/')) return false
      const body = await response.json()
      return body.session?.status === 'failed' && Boolean(body.session.report?.completed_at)
    })
    await page.locator('.topbar-debug-action-run').click()
    await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
    const initial = (await (await started).json()).session
    expect(initial.status).toBe('running')
    expect(initial.events ?? []).toHaveLength(0)
    releaseCapturePage()
    const terminal = (await (await recovered).json()).session
    expect(terminal.id).toBe(initial.id)
    expect(terminal.report.events).toHaveLength(1)
    expect(terminal.report.events[0]).toMatchObject({ success: false, status_code: 200 })
    expect(terminal.report.events[0].snapshot.resources).toHaveLength(1)
    expect(terminal.report.events[0].snapshot.resources[0]).toMatchObject({ request_url: `${targetURL}/capture-resource`, response_status: 200, response_body_state: 'captured' })
    await expect.poll(() => suppressedTerminalMessages).toBeGreaterThan(0)
    await expectDebugOutcome(page, 'failed')
    // Captured resources live on the inspector's Network tab, which carries a count badge.
    await expect(inspectorTab(page, 'Network')).toHaveAccessibleName(/^Network \d+$/)
    const network = await openInspectorTab(page, 'Network')
    // One Network table lists the resource; its row expands the kept body in a row right under it.
    const resources = network.getByRole('region', { name: 'Network requests', exact: true })
    const resourceRow = resources.getByRole('table').getByRole('button', { name: /\/capture-resource/ })
    await expect(resourceRow).toBeVisible()
    await expect(resourceRow).toHaveAttribute('aria-expanded', 'false')
    await resourceRow.click()
    await expect(resourceRow).toHaveAttribute('aria-expanded', 'true')
    // The expanded detail is the row's aria-controls target, named by the request itself.
    const detailId = await resourceRow.getAttribute('aria-controls')
    expect(detailId).toBeTruthy()
    const selectedRequest = resources.getByRole('table').locator(`[id="${detailId}"]`)
    await expect(selectedRequest).toHaveRole('region')
    await expect(selectedRequest).toHaveAccessibleName(/\/capture-resource/)
    await expect(selectedRequest).toContainText('diagnostic evidence')
    await testInfo.attach('terminal-get-recovery-counts', { body: JSON.stringify({ suppressedTerminalMessages, recoveredEvents: terminal.report.events.length, capturedResources: terminal.report.events[0].snapshot.resources.length }), contentType: 'application/json' })
    await page.screenshot({ path: testInfo.outputPath('failure-resource-evidence.png'), fullPage: true })
  } finally {
    releaseCapturePage()
    capturePageGate = undefined
  }
})

test('debug completion summary opens once, links failures, downloads retained HAR and reruns', async ({ page }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const id = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
    name: 'Debug_summary_checkout', version: '1.0', protocol: 'http', config: { base_url: targetURL },
    actions: [
      { name: 'Get customer', type: 'request', method: 'GET', target: '/customer' },
      { name: 'Check order', type: 'request', method: 'GET', target: '/order', assertions: [{ type: 'status_code', expected: 201 }] },
    ],
  } } })))
  await page.setViewportSize({ width: 1500, height: 1000 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  await page.getByRole('button', { name: 'Debug options (0)', exact: true }).click()
  const options = page.getByRole('region', { name: 'Debug options' })
  await options.getByRole('checkbox', { name: 'Break on failure', exact: true }).uncheck()
  await options.getByRole('button', { name: 'Done', exact: true }).click()
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  const summary = page.getByRole('region', { name: 'Debug run summary', exact: true })
  await expect(summary).toBeVisible()
  await expect(summary.getByRole('status').filter({ hasText: 'Failed' })).toBeVisible()
  await expect(summary).toContainText('Debug_summary_checkout')
  await expect(summary).toContainText('Check order')
  await expect(summary).toContainText('HTTP 200')
  await expect(summary.getByRole('heading', { name: 'Debug summary' })).toBeFocused()
  await expect(summary.locator('.debug-summary-heading .debug-summary-actions').getByRole('button', { name: 'Export session', exact: true })).toBeVisible()
  await expect(summary.locator('.debug-summary-heading .debug-summary-actions').getByRole('button', { name: 'Download HAR', exact: true })).toBeVisible()
  const expectFactsLayout = async () => {
    const layout = await summary.evaluate(section => {
      const style = getComputedStyle(section)
      const inlineSize = section.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight)
      const list = section.querySelector('.debug-summary-facts')!
      const listRect = list.getBoundingClientRect()
      const items = Array.from(list.querySelectorAll(':scope > div')).map(node => {
        const rect = node.getBoundingClientRect()
        return { top: Math.round(rect.top), height: Math.round(rect.height), width: rect.width, right: Math.round(rect.right) }
      })
      return { inlineSize, listRight: Math.round(listRect.right), items }
    })
    expect(layout.items).toHaveLength(8)
    expect(Math.max(...layout.items.map(box => box.right))).toBeLessThanOrEqual(layout.listRight + 1)
    if (layout.inlineSize > 820) {
      expect(new Set(layout.items.map(box => box.top)).size).toBe(1)
      expect(new Set(layout.items.map(box => box.height)).size).toBe(1)
    } else {
      expect(new Set(layout.items.map(box => box.top)).size).toBeGreaterThan(1)
      expect(Math.min(...layout.items.map(box => box.width))).toBeGreaterThanOrEqual(119)
    }
    return layout
  }
  await expectFactsLayout()
  await page.setViewportSize({ width: 1800, height: 1000 })
  expect((await expectFactsLayout()).inlineSize).toBeGreaterThan(820)
  await page.setViewportSize({ width: 1500, height: 1000 })
  await expectFactsLayout()
  const summaryTabs = summary.getByRole('tablist', { name: 'Debug summary sections', exact: true })
  await expect(summaryTabs.getByRole('tab', { name: 'Transactions', exact: true })).toHaveAttribute('aria-selected', 'true')
  await expect(summary.getByRole('region', { name: 'Execution waterfall', exact: true })).toBeVisible()
  await expect(summary.getByRole('complementary', { name: 'Selected row details', exact: true }).getByRole('button', { name: 'Download HAR', exact: true })).toBeVisible()
  const summaryDownloadHarBtn = summary.locator('.debug-summary-heading .debug-summary-actions').getByRole('button', { name: 'Download HAR', exact: true })
  const downloadPromise = page.waitForEvent('download')
  await summaryDownloadHarBtn.click()
  const download = await downloadPromise
  expect(download.suggestedFilename()).toMatch(/\.har$/)
  const path = await download.path()
  expect(path).toBeTruthy()
  const raw = await readFile(path!, 'utf8')
  const har = JSON.parse(raw)
  expect(har.log.version).toBe('1.2')
  expect(har.log.entries).toHaveLength(2)
  await summaryTabs.getByRole('tab', { name: /^Errors and warnings/ }).click()
  await expect(summaryTabs.getByRole('tab', { name: /^Errors and warnings/ })).toHaveAttribute('aria-selected', 'true')
  await expect(summary.getByRole('region', { name: 'Errors and warnings', exact: true })).toBeVisible()
  const issuesTable = summary.getByRole('table', { name: 'Errors and warnings from the completed debug run' })
  await expect(issuesTable).toBeVisible()
  await summary.getByLabel('Filter issues').fill('no-matching-issue')
  await expect(issuesTable).toContainText('No errors or warnings match the current filters.')
  await summary.getByLabel('Filter issues').fill('')
  await issuesTable.getByRole('button', { name: /Action/ }).click()
  await expect(issuesTable.getByRole('columnheader', { name: /Action/ })).toHaveAttribute('aria-sort', 'ascending')
  await expect(summary.getByRole('button', { name: 'Edit Check order', exact: true })).toBeEnabled()
  await summary.getByRole('button', { name: 'Inspect Check order' }).click()
  await expect(inspectorVerdict(page).getByRole('alert')).toContainText('expected status 201, got 200')
  // The run's only failure: nothing before or after it to step to; its wire request can be copied as cURL or downloaded as HAR.
  const inspectorHeader = page.locator('.rr-inspector-header')
  await expect(inspectorHeader.getByRole('button', { name: 'Previous failure', exact: true })).toBeDisabled()
  await expect(inspectorHeader.getByRole('button', { name: 'Next failure', exact: true })).toBeDisabled()
  await expect(inspectorHeader.getByRole('button', { name: 'Copy as cURL', exact: true })).toBeVisible()
  await expect(inspectorHeader.getByRole('button', { name: 'Download HAR', exact: true })).toBeVisible()
  // Periodic session refreshes must not take the selected evidence tab away.
  await page.waitForTimeout(1800)
  await expect(summary).toBeHidden()
  await page.getByRole('tab', { name: 'Summary', exact: true }).click()
  await expect(summary.getByRole('button', { name: 'Export session', exact: true })).toBeVisible()
  await expect(summary.getByRole('button', { name: 'Return to debugger', exact: true })).toHaveCount(0)
  await expect(summary.getByRole('button', { name: 'Debug again', exact: true })).toHaveCount(0)
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  await expect(summary).toBeVisible()
  await page.screenshot({ path: testInfo.outputPath('debug-summary-desktop.png') })
  await page.setViewportSize({ width: 900, height: 850 })
  await expect(summaryDownloadHarBtn).toBeVisible()
  expect((await expectFactsLayout()).inlineSize).toBeLessThanOrEqual(820)
  await page.setViewportSize({ width: 768, height: 850 })
  await expectFactsLayout()
  await page.setViewportSize({ width: 900, height: 850 })
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run in step mode', exact: true }).click()
  await expect(page.getByRole('status').filter({ hasText: 'Paused before: Get customer' })).toBeVisible()
  await page.getByRole('button', { name: 'Stop', exact: true }).click()
  await expect(summary).toBeVisible()
  await expect(summary.getByRole('status').filter({ hasText: 'Stopped' })).toBeVisible()
  await expect(summary.getByRole('heading', { name: 'Network evidence', exact: true })).toHaveCount(0)
  await expect(summary.getByRole('button', { name: 'Download HAR', exact: true })).toHaveCount(0)
})


test('browser debug completion summary exports observed page and resource requests', async ({ page }) => {
  test.setTimeout(90_000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request, workspace = await createWorkspace(request)
  const id = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
    name: 'Browser_debug_summary', version: '1.0', protocol: 'browser',
    config: { browser: { engine: 'chromium', device_profile: 'desktop_1080p', headless: true } },
    actions: [{ name: 'Open page', type: 'browser_navigate', target: `${targetURL}/capture-page` }],
  } } })))
  await page.setViewportSize({ width: 1500, height: 1000 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  await expect(page.getByText('About debug evidence')).toHaveCount(0)
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  const summary = page.getByRole('region', { name: 'Debug run summary', exact: true })
  await expect(summary).toBeVisible({ timeout: 60_000 })
  await expect(summary.getByRole('status').filter({ hasText: 'Passed' })).toBeVisible()
  await expect(summary.getByRole('button', { name: 'Export session', exact: true })).toBeVisible()
  const downloadPromise = page.waitForEvent('download')
  await summary.getByRole('button', { name: 'Download HAR', exact: true }).click()
  const download = await downloadPromise
  const file = await download.path(); expect(file).toBeTruthy()
  const har = JSON.parse(await readFile(file!, 'utf8'))
  const urls = har.log.entries.map((entry: { request: { url: string } }) => entry.request.url)
  expect(urls).toContain(`${targetURL}/capture-page`)
  expect(urls).toContain(`${targetURL}/capture-resource`)
  await page.getByRole('tab', { name: 'Browser Replay', exact: true }).click()
  await expect(page.getByRole('tab', { name: 'Browser Replay', exact: true })).toHaveAttribute('aria-selected', 'true')
})

for (const protocol of ['http', 'browser'] as const) test(`${protocol} HAR capture options retain redacted bodies, redirects and timings`, async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request, workspace = await createWorkspace(request)
  const id = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
    name: `HAR_options_${protocol}`, version: '1.0', protocol,
    config: protocol === 'http' ? { base_url: targetURL } : { browser: { engine: 'chromium', headless: true } },
    actions: protocol === 'http'
      ? [{ name: 'Send data', type: 'request', method: 'POST', target: '/har-start', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ value: 'request-visible', password: '{{var.debug_password}}' }) }]
      : [{ name: 'Open body page', type: 'browser_navigate', target: `${targetURL}/har-body-page` }, { name: 'Wait for response', type: 'browser_wait', wait_for: { type: 'text', value: 'ready' } }],
  } } })))
  await page.setViewportSize({ width: 1500, height: 1000 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  const options = page.getByRole('region', { name: 'Debug options' })
  const openOptions = () => page.getByRole('button', { name: /^Debug options \(/ }).click()
  await openOptions()
  if (protocol === 'http') {
    await options.locator('[data-testid="debug-section-session-variables"] > summary').click()
    await options.getByRole('button', { name: 'Edit session variables as JSON' }).click()
    await options.getByRole('textbox', { name: 'Session variables (JSON)', exact: true }).fill(JSON.stringify({ debug_password: 'private-password' }))
  }
  await options.locator('[data-testid="debug-section-har-capture"] > summary').click()
  const bodies = options.getByRole('combobox', { name: 'Retain bodies', exact: true })
  await bodies.focus(); await expect(bodies).toBeFocused()
  await bodies.selectOption('both')
  await expect(bodies).toHaveValue('both')
  const redirects = options.getByRole('checkbox', { name: 'Retain intermediate redirects', exact: true })
  await redirects.focus()
  await expect(redirects).toBeFocused()
  await redirects.press('Space'); await expect(redirects).not.toBeChecked()
  await redirects.press('Space'); await expect(redirects).toBeChecked()
  await expect(options.getByRole('combobox', { name: 'Per-body limit', exact: true })).toBeEnabled()
  await options.getByRole('combobox', { name: 'Per-body limit', exact: true }).selectOption('262144')
  await options.getByRole('checkbox', { name: 'Retain intermediate redirects', exact: true }).check()
  await options.getByRole('checkbox', { name: 'Retain detailed timings', exact: true }).check()
  await page.screenshot({ path: testInfo.outputPath('har-capture-options.png') })
  await options.getByRole('button', { name: 'Done', exact: true }).click()
  const summary = page.getByRole('region', { name: 'Debug run summary', exact: true })
  const downloadHAR = async () => {
    const ready = page.waitForEvent('download')
    await summary.locator('.debug-summary-heading .debug-summary-actions').getByRole('button', { name: 'Download HAR', exact: true }).click()
    const download = await ready, file = await download.path()
    const raw = await readFile(file!, 'utf8')
    expect(raw).not.toContain('private-password'); expect(raw).not.toContain('private-token')
    return JSON.parse(raw)
  }
  const sessionIdValue = summary.locator('.debug-summary-facts div').filter({ hasText: 'Session ID' }).locator('dd')
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  await expect(summary).toBeVisible({ timeout: 60_000 })
  await expect(summary.getByRole('status').filter({ hasText: 'Passed' })).toBeVisible()
  await expect(summary.getByRole('heading', { name: 'Network evidence', exact: true })).toHaveCount(0)
  const firstSessionId = (await sessionIdValue.textContent())?.trim()
  expect(firstSessionId).toBeTruthy()
  const rich = await downloadHAR()
  expect(rich.log.entries.some((e: { request: { url: string } }) => e.request.url.endsWith('/har-start'))).toBe(true)
  const last = rich.log.entries.find((e: { request: { url: string } }) => e.request.url.endsWith('/har-end'))
  expect(last.request.postData.text).toContain('request-visible')
  expect(last.response.content.text).toContain('response-visible')
  expect(last._apexload.time_source).toBe('timings')
  await openOptions()
  await options.getByRole('combobox', { name: 'Retain bodies', exact: true }).selectOption('none')
  await options.getByRole('checkbox', { name: 'Retain intermediate redirects', exact: true }).uncheck()
  await options.getByRole('checkbox', { name: 'Retain detailed timings', exact: true }).uncheck()
  await options.getByRole('button', { name: 'Done', exact: true }).click()
  await expect(sessionIdValue).toHaveText(firstSessionId!)
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  await expect(summary).toBeVisible({ timeout: 60_000 })
  await expect(sessionIdValue).not.toHaveText(firstSessionId!)
  const limited = await downloadHAR()
  expect(limited.log.entries.some((e: { request: { url: string } }) => e.request.url.endsWith('/har-start'))).toBe(false)
  for (const entry of limited.log.entries) { expect(entry.request.postData).toBeUndefined(); expect(entry.response.content.text).toBeUndefined(); expect(entry.timings.dns).toBe(-1); expect(entry.timings.connect).toBe(-1) }
})


test('summary expands transaction timings, nested pages and debugger evidence', async ({ page }, testInfo) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request, workspace = await createWorkspace(request)
  const marker = (name: string, end = false, sub = false) => ({ name: `${end ? 'End' : 'Start'} ${name}`, type: 'source_transaction', target: '', params: { function: `lr_${end ? 'end' : 'start'}_${sub ? 'sub_' : ''}transaction`, args: end ? [name, 'LR_AUTO'] : sub ? [name, 'Checkout'] : [name] } })
  const id = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
    name: 'Transaction_breakdown', version: '1.0', protocol: 'http', config: { base_url: targetURL },
    init: [marker('Setup'), { name: 'Login', type: 'request', method: 'GET', target: '/login' }, marker('Setup', true)],
    actions: [marker('Checkout'), marker('Cart', false, true), {
      name: 'Cart page', type: 'http_sequence', target: '', params: { requests: [
        { name: 'Get customer', method: 'GET', target: '/customer' },
        { name: 'Check order', method: 'GET', target: '/order', assertions: [{ type: 'status_code', expected: 201 }] },
      ] },
    }, marker('Totals', false, true), { name: 'Calculate totals', type: 'request', method: 'GET', target: '/timing-total' }, marker('Totals', true, true), { ...marker('Cart', true, true), think_time: { type: 'fixed', mean_ms: 120 }, think_time_after: true }, marker('Checkout', true), marker('Receipt'), { name: 'Finish', type: 'request', method: 'GET', target: '/finish' }, marker('Receipt', true)],
  } } })))
  await page.setViewportSize({ width: 1800, height: 1200 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  await page.getByRole('button', { name: /^Debug options \(/ }).click()
  const options = page.getByRole('region', { name: 'Debug options' })
  await options.getByRole('checkbox', { name: 'Break on failure', exact: true }).uncheck()
  await options.getByRole('checkbox', { name: 'Ignore think time', exact: true }).uncheck()
  await options.getByRole('combobox', { name: 'After a failure', exact: true }).selectOption('continue')
  await options.getByRole('button', { name: 'Done', exact: true }).click()
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  const summary = page.getByRole('region', { name: 'Debug run summary', exact: true })
  await expect(summary).toBeVisible()
  await expect(summary.getByRole('status').filter({ hasText: 'Failed' })).toBeVisible()
  const grid = summary.getByRole('treegrid', { name: 'Transactions and executions', exact: true })
  await expect(grid.getByRole('columnheader', { name: 'Duration', exact: true })).toBeVisible()
  const row = (name: string) => grid.locator('.wf-row[data-node-id]').filter({ has: page.locator('.wf-name-label').getByText(name, { exact: true }) }).first()
  const details = summary.getByRole('complementary', { name: 'Selected row details', exact: true })
  await expect(row('Setup')).toContainText('Passed')
  await expect(row('Checkout')).toContainText('Failed')
  await expect(row('Receipt')).toContainText('Passed')
  // Transactions open by default; left/right arrows collapse and expand the selected row.
  await row('Checkout').click()
  await expect(row('Checkout')).toHaveAttribute('aria-expanded', 'true')
  await grid.press('ArrowLeft')
  await expect(row('Checkout')).toHaveAttribute('aria-expanded', 'false')
  await expect(grid.getByText('Cart page', { exact: true })).toHaveCount(0)
  await grid.press('ArrowRight')
  await expect(row('Checkout')).toHaveAttribute('aria-expanded', 'true')
  // Both subtransactions declare Checkout as their parent, even while overlapping.
  await expect(row('Totals')).toContainText('Passed')
  await expect(row('Cart page')).toContainText('Failed')
  await expect(row('Get customer')).toContainText('Passed')
  await expect(row('Check order')).toContainText('Failed')
  await expect(summary.locator('.table-pagination-toolbar')).toHaveCount(0)
  const breakdown = details.getByRole('note', { name: 'Timing breakdown for Checkout', exact: true })
  await expect(breakdown).toContainText('outside child spans')
  const outside = (await breakdown.innerText()).match(/([\d,.]+) ms outside child spans/)
  expect(outside).not.toBeNull()
  expect(Number(outside![1].replaceAll(',', ''))).toBeGreaterThanOrEqual(100)
  const overlap = (await breakdown.innerText()).match(/([\d,.]+) ms counted more than once/)
  expect(overlap).not.toBeNull()
  expect(Number(overlap![1].replaceAll(',', ''))).toBeGreaterThanOrEqual(20)
  await expect(details.locator('time')).toHaveCount(2)
  await expect(details).toContainText('Self time')
  // Parents draw their children's real spans; leaves draw their phases.
  await expect(row('Checkout').locator('.wf-bar-parent')).toBeVisible()
  expect(await row('Checkout').locator('.wf-mini').count()).toBeGreaterThan(0)
  await expect(row('Check order').locator('.wf-bar')).toBeVisible()
  await expect(row('Check order').locator('.wf-cell-duration')).toContainText('ms')
  await page.screenshot({ path: testInfo.outputPath('transaction-summary-desktop.png'), fullPage: true })
  await row('Check order').click()
  // Execution rows keep the old table's start/end/elapsed/action-time evidence.
  await expect(details.locator('time')).toHaveCount(2)
  await expect(details).toContainText('Elapsed')
  await expect(details).toContainText('Action time')
  await details.getByRole('button', { name: 'Inspect Check order', exact: true }).click()
  await expect(inspectorVerdict(page).getByRole('alert')).toContainText('expected status 201, got 200')
  await page.getByRole('tab', { name: 'Summary', exact: true }).click()
  // Returning to Summary restores the transaction tree.
  await expect(row('Check order')).toBeVisible()
  await page.setViewportSize({ width: 900, height: 1000 })
  await grid.focus(); await expect(grid).toBeFocused()
  await grid.press('Home')
  await expect(grid.locator('.wf-row.selected')).toHaveCount(1)
  await grid.press(']')
  await expect(grid.locator('.wf-row.selected')).toContainText('Failed')
  // At 900px every column of the selected row stays inside the grid's visible box.
  const gridBox = await grid.boundingBox()
  for (const cell of ['.wf-cell-name', '.wf-cell-duration', '.wf-cell-timeline']) {
    const box = await grid.locator(`.wf-row.selected ${cell}`).boundingBox()
    expect(box && gridBox && box.x >= gridBox.x - 1 && box.x + box.width <= gridBox.x + gridBox.width + 1).toBe(true)
  }
  await page.screenshot({ path: testInfo.outputPath('transaction-summary-narrow.png'), fullPage: true })
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run in step mode', exact: true }).click()
  await expect(page.getByRole('status').filter({ hasText: 'Paused before: Start Setup' })).toBeVisible()
  await page.getByRole('button', { name: 'Stop', exact: true }).click()
  await expect(summary).toBeVisible()
  await expect(summary.getByRole('status').filter({ hasText: 'Stopped' })).toBeVisible()
  // Subtrees that never ran start collapsed; open the path down to Check order.
  await expect(row('Not run')).toHaveAttribute('aria-expanded', 'false')
  for (const name of ['Not run', 'Checkout', 'Cart', 'Cart page']) {
    await row(name).getByRole('button', { name: `Expand ${name}`, exact: true }).click()
  }
  await expect(row('Checkout')).toContainText('Not run')
  await expect(row('Checkout').locator('.wf-untimed')).toHaveText('Not run')
  await expect(row('Check order')).toContainText('Not run')
})
