import { createServer } from 'node:http'
import { type AddressInfo } from 'node:net'
import { test, expect, idOf, json, login } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

test('script sidebars preserve selection, source scope, body editing and Debug options across narrow layouts', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const id = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
    name: 'Sidebar_workflow', version: '1.0', protocol: 'http', config: { base_url: 'http://127.0.0.1:1' },
    parameters: [{ name: 'customer', type: 'list', values: ['example'], update: 'each_iteration' }],
    init: [{ name: 'Initialize', type: 'request', method: 'GET', target: '/initialize' }],
    actions: [{ name: 'Create order', type: 'request', method: 'POST', target: '/orders/{{param.customer}}', body: '{"customer":"{{param.customer}}"}' }, { name: 'Read order', type: 'request', method: 'GET', target: '/orders' }],
  } } })))
  await page.setViewportSize({ width: 1800, height: 1000 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  const outline = page.getByRole('navigation', { name: 'Script outline', exact: true })
  await outline.getByRole('treeitem', { name: /Create order/ }).click()
  await expect(page.getByRole('tablist', { name: 'Action property sections' })).toBeVisible()
  const body = page.getByRole('region', { name: 'Request body editor' })
  await body.getByRole('textbox', { name: 'Request body' }).fill('{"customer":"{{param.customer}}","edited":true}')
  await page.getByRole('tab', { name: 'Data and parameters', exact: true }).click()
  const parameters = page.getByRole('region', { name: 'Data and parameters', exact: true })
  await parameters.getByRole('navigation', { name: 'Parameter selection' }).getByRole('button', { name: /customer/ }).click()
  await expect(parameters.getByRole('button', { name: 'Show uses in DSL', exact: true })).toHaveCount(0)
  await parameters.getByRole('tab', { name: 'Usage', exact: true }).click()
  const usagePanel = parameters.getByRole('tabpanel', { name: 'Parameter usage' })
  await expect(usagePanel).not.toContainText('Renaming updates these executable references together.')
  const usageTable = usagePanel.locator('table.parameter-usage-table')
  await expect(usageTable).toContainText('Create order')
  await expect(usageTable).toContainText('actions[0].target')
  await expect(usageTable).toContainText('Line ')
  await usageTable.getByRole('button', { name: /Open customer usage in actions\[0\]\.target/ }).click()
  const parameter = page.getByRole('region', { name: 'Parameter customer', exact: true })
  await expect(parameter.locator('input')).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Full Script JSON', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await expect(page.locator('.script-code-title')).toContainText('actions[0].target')
  await expect(page.locator('.script-code-title')).toContainText('Parameter: customer')
  await expect(page.locator('.script-code-pane .script-code-parameter-match').first()).toContainText('{{param.customer}}')
  await expect(page.locator('.script-code-pane .script-code-active-line').first()).toContainText('{{param.customer}}')
  await expect(page.locator('.script-code-pane')).toContainText('customer')
  await page.getByRole('button', { name: 'Save script', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Save script', exact: true })).toBeDisabled()
  const stored = await json(await request.get(`/api/v1/scripts/${id}`))
  expect((stored.script as { actions: { body: string }[] }).actions[0].body).toContain('"edited":true')
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  const debugOptionsBtn = page.getByRole('button', { name: 'Debug options (0)', exact: true })
  const readinessBtn = page.getByRole('button', { name: 'Checks & readiness', exact: true })
  await debugOptionsBtn.click()
  const options = page.getByRole('region', { name: 'Debug options' })
  await page.screenshot({ path: testInfo.outputPath('debug-options-compact.png') })
  await options.locator('[data-testid="debug-section-session-overrides"] > summary').click()
  await expect(options.getByRole('region', { name: 'Session overrides' })).toBeVisible()
  await page.screenshot({ path: testInfo.outputPath('debug-options-expanded.png') })
  await options.locator('[data-testid="debug-section-session-overrides"] > summary').click()
  await options.getByRole('combobox', { name: 'Log level' }).selectOption('debug')
  await options.getByRole('checkbox', { name: 'Step through (start paused)' }).check()
  await expect(page.getByRole('button', { name: 'Debug options (2)', exact: true })).toBeVisible()
  await options.getByRole('button', { name: 'Done', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Debug options (2)', exact: true })).toBeFocused()
  await readinessBtn.click()
  const readiness = page.getByRole('region', { name: 'Checks & readiness', exact: true })
  await expect(readiness).toBeVisible()
  const readinessBox = (await readiness.boundingBox())!
  const optionsBtnBox = (await page.getByRole('button', { name: 'Debug options (2)', exact: true }).boundingBox())!
  expect(readinessBox.x).toBeGreaterThan(optionsBtnBox.x)
  await readiness.locator('details').filter({ hasText: 'Evidence required for approval' }).locator('summary').click()
  await expect(readiness.locator('.utility-checklist-item').filter({ hasText: 'Debug evidence' }).locator('button')).toHaveCount(0)
  await page.screenshot({ path: testInfo.outputPath('checks-and-readiness.png') })
  await readiness.getByRole('button', { name: 'Done', exact: true }).click()
  for (const width of [900, 700]) {
    await page.setViewportSize({ width, height: 1000 })
    const panes = page.getByRole('group', { name: 'Debug panes' })
    await panes.getByRole('button', { name: 'Outline', exact: true }).click()
    const actions = page.getByRole('complementary', { name: 'Actions', exact: true })
    await expect(actions.getByRole('treeitem', { name: /^Create order/ })).toBeVisible()
    expect((await actions.getByRole('tree').boundingBox())!.height).toBeGreaterThan(100)
    const debugParams = actions.locator('.debug-outline-parameters')
    if (!await debugParams.evaluate(el => (el as HTMLDetailsElement).open)) {
      await debugParams.locator('summary').click()
    }
    await debugParams.getByRole('button', { name: /^customer/ }).click()
    await expect(page.getByRole('region', { name: 'Debug parameter customer' })).toBeVisible()
    await expect(page.getByRole('region', { name: 'Variable watches' })).toContainText('param.customer')
    await page.getByRole('button', { name: 'Expand logs and problems' }).click()
    await panes.getByRole('button', { name: 'Outline', exact: true }).click()
    await expect(actions.getByRole('treeitem', { name: /^Read order/ })).toBeVisible()
    await page.getByRole('button', { name: 'Collapse logs and problems' }).click()
    await actions.getByRole('treeitem', { name: /^Read order/ }).click()
    await expect(page.locator('.script-code-title')).toContainText('actions[1]')
    await expect(panes.getByRole('button', { name: 'Editor', exact: true })).toHaveAttribute('aria-pressed', 'true')
  }
  await page.getByRole('button', { name: 'Debug options (2)', exact: true }).click()
  await options.locator('[data-testid="debug-section-session-variables"] > summary').click()
  await options.getByRole('button', { name: 'Edit session variables as JSON' }).click()
  await options.getByRole('textbox', { name: 'Session variables (JSON)' }).fill('[]')
  await expect(options.getByRole('textbox', { name: 'Session variables (JSON)' })).toHaveAttribute('aria-invalid', 'true')
  await options.getByRole('button', { name: 'Reset all debug options' }).click()
  await expect(page.getByRole('button', { name: 'Debug options (0)', exact: true })).toBeVisible()
  await page.setViewportSize({ width: 360, height: 740 })
  await expect(options.getByRole('button', { name: 'Done', exact: true })).toBeVisible()
  const narrowPopoverBox = await options.boundingBox()
  expect(narrowPopoverBox!.x).toBeGreaterThanOrEqual(8)
  expect(narrowPopoverBox!.x + narrowPopoverBox!.width).toBeLessThanOrEqual(352)
  await page.setViewportSize({ width: 700, height: 1000 })
  await options.getByRole('button', { name: 'Done', exact: true }).click()
  await readinessBtn.click()
  await expect(readinessBtn).toHaveAttribute('aria-expanded', 'true')
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Author', exact: true }).click()
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  await expect(readinessBtn).toHaveAttribute('aria-expanded', 'false')
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Author', exact: true }).click()
  await page.getByRole('group', { name: 'Author panes' }).getByRole('button', { name: 'Outline', exact: true }).click()
  await expect(outline).toBeVisible()
  await page.getByRole('group', { name: 'Author panes' }).getByRole('button', { name: 'Editor', exact: true }).click()
  await page.getByRole('tab', { name: 'Data and parameters', exact: true }).click()
  await expect(page.getByRole('region', { name: 'Data and parameters', exact: true })).toBeVisible()
  await expect(outline).toBeHidden()
})

for (const width of [1800, 1100, 900, 700]) {
  test(`Source Mapping keeps equal source and destination widths through selection, wrap, resize and restore at ${width}px`, async ({ page }) => {
    test.setTimeout(120_000)
    if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
    const request = page.context().request
    const workspace = await createWorkspace(request)
    const id = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: {
      name: 'Source_mapping_split', version: '1.0', protocol: 'http', config: { base_url: 'http://127.0.0.1:1' },
      parameters: [{ name: 'customer', type: 'list', values: ['example'] }],
      actions: [{ name: 'Short request', type: 'request', method: 'GET', target: '/short/{{param.customer}}' }, { name: 'Long request', type: 'request', method: 'POST', target: '/long', body: 'a'.repeat(2000) }],
      metadata: { import: { source: 'loadrunner', preserved: { source_review: {
        source_files: [{ path: 'Action.c', language: 'c', content: 'web_url("Short", LAST);\nweb_custom_request("' + 'long'.repeat(500) + '", LAST);' }],
        mappings: [
          { id: 'short', source_file: 'Action.c', start_line: 1, end_line: 1, function: 'short_request', target_path: 'actions[0]', status: 'converted' },
          { id: 'long', source_file: 'Action.c', start_line: 2, end_line: 2, function: 'long_request', target_path: 'actions[1].body', status: 'converted' },
        ],
      } } } },
    } } })))
    await page.setViewportSize({ width: 1800, height: 1000 })
    await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
    if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
    await page.getByRole('tab', { name: 'Source Mapping', exact: true }).click()
    const mapping = page.getByRole('region', { name: 'Source Mapping', exact: true })
    await mapping.getByRole('button', { name: /^Show mappings/ }).click()
    await expect(mapping.locator('.source-map-review')).toHaveCSS('overflow-y', 'auto')
    const panels = mapping.locator('.source-map-panel')
    const equalSplit = async () => {
      await expect(panels.nth(0)).toBeVisible()
      await expect(panels.nth(1)).toBeVisible()
      // Read both panes in the same layout frame while the responsive sidebar animates.
      const [source, destination] = await panels.evaluateAll(elements => elements.map(element => {
        const { x, y, width, height } = element.getBoundingClientRect()
        return { x, y, width, height }
      }))
      expect(Math.abs(source.width - destination.width)).toBeLessThanOrEqual(1)
      const stacked = await mapping.locator('.source-map-panels').evaluate(element => getComputedStyle(element).flexDirection === 'column')
      if (stacked) {
        expect(Math.abs(source.x - destination.x)).toBeLessThanOrEqual(1)
        expect(destination.y).toBeGreaterThanOrEqual(source.y + source.height)
      } else {
        expect(Math.abs(source.y - destination.y)).toBeLessThanOrEqual(1)
        expect(destination.x).toBeGreaterThan(source.x + source.width)
      }
      const headers = panels.locator('.source-map-panel-header')
      expect(Math.abs((await headers.nth(0).boundingBox())!.height - (await headers.nth(1).boundingBox())!.height)).toBeLessThanOrEqual(1)
      expect(source.height).toBeGreaterThan(100)
      expect(source.height).toBeLessThanOrEqual(1000)
      expect(destination.height).toBeLessThanOrEqual(1000)
      await expect(panels.nth(0)).toHaveCSS('resize', 'none')
    }
    const longMapping = mapping.getByRole('row').filter({ hasText: 'long_request' })
    await longMapping.click()
    await expect(longMapping.locator('[data-mapping-select]')).toHaveAttribute('aria-current', 'true')
    await page.setViewportSize({ width, height: 1000 })
    await expect(longMapping.locator('[data-mapping-select]')).toHaveAttribute('aria-current', 'true')
    await equalSplit()
    for (const functionName of ['short_request', 'long_request']) {
      await mapping.getByRole('row').filter({ hasText: functionName }).click()
      await equalSplit()
    }
    await mapping.getByRole('button', { name: 'View options & export', exact: true }).click()
    await expect(page.getByRole('dialog', { name: 'View options & export', exact: true })).toBeVisible()
    await page.getByRole('dialog', { name: 'View options & export', exact: true }).getByRole('button', { name: 'Close', exact: true }).click()
    await mapping.getByRole('button', { name: 'Word Wrap: On', exact: true }).click()
    await equalSplit()
    await mapping.getByRole('button', { name: 'Word Wrap: Off', exact: true }).click()
    await panels.nth(0).getByRole('button', { name: 'Expand source', exact: true }).click()
    await expect(panels.nth(1)).toBeHidden()
    await panels.nth(0).getByRole('button', { name: 'Return to comparison', exact: true }).click()
    await equalSplit()
    await panels.nth(1).getByRole('button', { name: 'Expand destination', exact: true }).click()
    await expect(panels.nth(0)).toBeHidden()
    await panels.nth(1).getByRole('button', { name: 'Return to comparison', exact: true }).click()
    await mapping.getByRole('button', { name: 'Hide mappings', exact: true }).click()
    await equalSplit()
    await mapping.getByRole('button', { name: /^Show mappings/ }).click()
    if (width === 700) {
      // A document tab selected from the full-width parameter workspace must reveal
      // the document even if the previous narrow pane was the inspector.
      const panes = page.getByRole('group', { name: 'Author panes' })
      await panes.getByRole('button', { name: 'Editor', exact: true }).click()
      await page.getByRole('tab', { name: 'Data and parameters', exact: true }).click()
      const parameters = page.getByRole('region', { name: 'Data and parameters', exact: true })
      await parameters.getByRole('navigation', { name: 'Parameter selection' }).getByRole('button', { name: /customer/ }).click()
      await parameters.getByRole('tab', { name: 'Usage', exact: true }).click()
      await parameters.getByRole('tabpanel', { name: 'Parameter usage' }).getByRole('button', { name: /Open customer usage/ }).first().click()
      await panes.getByRole('button', { name: 'Context', exact: true }).click()
      await page.getByRole('region', { name: 'Parameter customer', exact: true }).getByRole('button', { name: /^Edit in Parameters/ }).click()
      await page.getByRole('tab', { name: 'Source Mapping', exact: true }).click()
      await expect(mapping).toBeVisible()
      await expect(panes.getByRole('button', { name: 'Editor', exact: true })).toHaveAttribute('aria-pressed', 'true')
      await equalSplit()
    }
  })
}

test('Source Mapping scrolls Original source and Destination independently and keeps Original source in place on line selection', async ({ page }) => {
  test.setTimeout(120_000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)

  // Build an imported script whose Destination JSON has 80 init steps ahead of 60
  // main actions so mapped targets live at very different vertical offsets than
  // their Action.c source lines. Include multi-line LoadRunner C calls so clicking
  // a line inside a call verifies Original source never jumps away from the click.
  const initActions = Array.from({ length: 80 }, (_, index) => ({
    name: `Init step ${index + 1}`,
    type: 'request',
    method: 'GET',
    target: `/init/${index + 1}`,
    headers: { 'X-Init-Index': String(index + 1) },
  }))
  const mainActions = Array.from({ length: 60 }, (_, index) => ({
    name: `Service action ${index + 1}`,
    type: 'request',
    method: 'POST',
    target: `/services/item-${index + 1}`,
    body: `payload_${index + 1}`,
  }))
  const sourceLines: string[] = ['Action()', '{']
  const mappings: Array<{
    id: string
    source_file: string
    start_line: number
    end_line: number
    function: string
    target_path: string
    target_name: string
    status: string
  }> = []
  for (let index = 0; index < 60; index += 1) {
    const startLine = sourceLines.length + 1
    sourceLines.push(
      `  web_submit_data("Service_Action_${index + 1}",`,
      `    "Action=https://example.test/services/item-${index + 1}",`,
      `    "Method=POST",`,
      `    ITEMDATA,`,
      `    "Name=slot", "Value=${index + 1}", ENDITEM,`,
      `    LAST);`,
    )
    const endLine = sourceLines.length
    mappings.push({
      id: `svc-${index + 1}`,
      source_file: 'Action.c',
      start_line: startLine,
      end_line: endLine,
      function: 'web_submit_data',
      target_path: `actions[${index}]`,
      target_name: `Service action ${index + 1}`,
      status: 'converted',
    })
  }
  sourceLines.push('  return 0;', '}')

  const id = idOf(await json(await request.post('/api/v1/scripts', {
    data: {
      project_id: workspace.projectId,
      script: {
        name: 'Source_mapping_independent_scroll',
        version: '1.0',
        protocol: 'http',
        config: { base_url: 'https://example.test' },
        init: initActions,
        actions: mainActions,
        metadata: {
          import: {
            source: 'loadrunner',
            preserved: {
              source_review: {
                source_files: [{ path: 'Action.c', language: 'c', content: sourceLines.join('\n') }],
                mappings,
              },
            },
          },
        },
      },
    },
  })))

  await page.setViewportSize({ width: 1600, height: 1000 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  await page.getByRole('tab', { name: 'Source Mapping', exact: true }).click()

  const mapping = page.getByRole('region', { name: 'Source Mapping', exact: true })
  const panels = mapping.locator('.source-map-panel')
  const sourceScroller = panels.nth(0).locator('.cm-scroller')
  const destinationScroller = panels.nth(1).locator('.cm-scroller')
  await expect(sourceScroller).toBeVisible()
  await expect(destinationScroller).toBeVisible()

  // Both columns must own bounded, independently scrollable viewports rather than
  // stretching to multi-thousand-pixel document height inside a shared scroller.
  const metrics = await mapping.evaluate(element => {
    const [src, dst] = Array.from(element.querySelectorAll<HTMLElement>('.cm-scroller'))
    return {
      srcClientHeight: src.clientHeight,
      srcScrollHeight: src.scrollHeight,
      dstClientHeight: dst.clientHeight,
      dstScrollHeight: dst.scrollHeight,
    }
  })
  expect(metrics.srcClientHeight).toBeGreaterThan(200)
  expect(metrics.srcClientHeight).toBeLessThan(1000)
  expect(metrics.srcScrollHeight).toBeGreaterThan(metrics.srcClientHeight + 500)
  expect(metrics.dstClientHeight).toBeGreaterThan(200)
  expect(metrics.dstClientHeight).toBeLessThan(1000)
  expect(metrics.dstScrollHeight).toBeGreaterThan(metrics.dstClientHeight + 1000)

  // Scrolling Original source must not scroll Destination, and vice versa.
  const dstBeforeSourceWheel = await destinationScroller.evaluate(el => el.scrollTop)
  const srcBox = (await sourceScroller.boundingBox())!
  await page.mouse.move(srcBox.x + srcBox.width / 2, srcBox.y + srcBox.height / 2)
  await page.mouse.wheel(0, 640)
  await expect.poll(() => sourceScroller.evaluate(el => el.scrollTop)).toBeGreaterThan(400)
  expect(await destinationScroller.evaluate(el => el.scrollTop)).toBe(dstBeforeSourceWheel)

  const srcBeforeDestinationWheel = await sourceScroller.evaluate(el => el.scrollTop)
  const dstBox = (await destinationScroller.boundingBox())!
  await page.mouse.move(dstBox.x + dstBox.width / 2, dstBox.y + dstBox.height / 2)
  await page.mouse.wheel(0, -300)
  await expect.poll(() => destinationScroller.evaluate(el => el.scrollTop)).not.toBe(dstBeforeSourceWheel)
  expect(await sourceScroller.evaluate(el => el.scrollTop)).toBe(srcBeforeDestinationWheel)

  // Select a visible line near the lower third of Original source (inside a multi-line
  // web_submit_data call, deliberately away from vertical center so any accidental
  // scrollIntoView centering on Original source would shift scrollTop): Destination
  // must scroll to display the mapped action while Original source remains steady.
  const picked = await panels.nth(0).evaluate(panel => {
    const scroller = panel.querySelector<HTMLElement>('.cm-scroller')!
    const sRect = scroller.getBoundingClientRect()
    const candidates = Array.from(panel.querySelectorAll<HTMLElement>('.cm-line')).filter(line => {
      if (!/"Value=\d+"/.test(line.textContent || '')) return false
      const r = line.getBoundingClientRect()
      return r.top >= sRect.top + sRect.height * 0.55 && r.bottom <= sRect.bottom - 16
    })
    const chosen = candidates[candidates.length - 1]
    const match = /"Value=(\d+)"/.exec(chosen?.textContent || '')
    const rect = chosen?.getBoundingClientRect()
    return match && rect
      ? { slotNumber: Number(match[1]), x: rect.left + Math.min(80, rect.width / 2), y: rect.top + rect.height / 2 }
      : null
  })
  expect(picked).not.toBeNull()
  const { slotNumber, x, y } = picked!
  const expectedTargetPath = `actions[${slotNumber - 1}]`

  const sourceScrollBeforeClick = await sourceScroller.evaluate(el => el.scrollTop)
  const destinationScrollBeforeClick = await destinationScroller.evaluate(el => el.scrollTop)
  await page.mouse.click(x, y)

  await expect(panels.nth(1).locator('.source-map-panel-header strong')).toContainText(expectedTargetPath)
  await expect.poll(() => destinationScroller.evaluate(el => el.scrollTop)).not.toBe(destinationScrollBeforeClick)
  await expect(panels.nth(1).locator('.cm-line.apex-linked-line').filter({ hasText: `Service action ${slotNumber}` })).toBeVisible()
  expect(await sourceScroller.evaluate(el => el.scrollTop)).toBe(sourceScrollBeforeClick)
  await expect(panels.nth(0).locator('.cm-line.apex-linked-line').filter({ hasText: `"Value=${slotNumber}"` })).toBeVisible()
})

test('source mapping review decisions survive saving and moved or edited destinations require verified identity', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const source = {
    name: 'Mapping_review_workflow', version: '1.0', protocol: 'http', config: { base_url: 'http://127.0.0.1:1' },
    actions: [{ type: 'request', name: 'First', method: 'GET', target: '/first' }, { type: 'request', name: 'Second', method: 'GET', target: '/second' }],
    metadata: { import: { source: 'loadrunner', preserved: { source_review: {
      source_files: [{ path: 'Action.c', content: 'first();\nunsupported();' }, { path: 'globals.h', content: '#define COUNT 2', truncated: true }],
      omitted_source_files: ['missing.dat'], total_source_files: 3,
      mappings: [{ id: 'first', source_file: 'Action.c', start_line: 1, function: 'first', target_path: 'actions[0]', status: 'converted', support_mode: 'executable', notes: 'Check the first request.' },
        { id: 'source-only', source_file: 'Action.c', start_line: 2, function: 'unsupported', status: 'unsupported' }],
    } } } },
  }
  const id = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: source } })))
  const url = `/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`
  await page.setViewportSize({ width: 1800, height: 1100 })
  await page.goto(url)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
  await page.getByRole('tab', { name: 'Source Mapping', exact: true }).click()
  const mapping = page.getByRole('region', { name: 'Source Mapping', exact: true })
  await expect(mapping.getByRole('table')).toBeHidden()
  await expect(mapping.locator('.source-map-selected-details')).toHaveCount(0)
  const previewNotice = mapping.getByRole('note', { name: 'Source preview limits' })
  await expect(previewNotice).toContainText('Preview limits only — not an import issue')
  await previewNotice.locator('summary').click()
  await expect(previewNotice.getByRole('listitem')).toHaveCount(2)
  await expect(previewNotice.getByRole('listitem').filter({ hasText: 'missing.dat' })).toContainText('Not shown in preview')
  await previewNotice.getByRole('button', { name: 'View preview of globals.h' }).click()
  await expect(mapping.getByRole('combobox', { name: 'Captured source file (2)', exact: true })).toHaveValue('globals.h')
  await mapping.getByRole('combobox', { name: 'Captured source file (2)', exact: true }).selectOption('Action.c')
  await previewNotice.locator('summary').click()
  const reviewDialog = page.getByRole('dialog', { name: 'Review & mapping details', exact: true })
  await mapping.getByText('Review & mapping details · Not reviewed', { exact: true }).click()
  await expect(reviewDialog).toContainText('Destination identity: matched')
  await expect(reviewDialog).toContainText('Check the first request.')
  await reviewDialog.getByLabel('Review note', { exact: true }).fill('Checked against captured source')
  await reviewDialog.getByRole('button', { name: 'Record review decision', exact: true }).click()
  await expect(mapping).toContainText('Acknowledged')
  await page.getByRole('button', { name: 'Save script', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Save script', exact: true })).toBeDisabled()
  const saved = await json(await request.get(`/api/v1/scripts/${id}`))
  const savedScript = (saved.script || saved) as typeof source
  const persisted = savedScript.metadata.import.preserved as typeof source.metadata.import.preserved & { source_mapping_review: { decisions: Record<string, { reviewer: string; note: string }> } }
  expect(persisted.source_mapping_review.decisions.first.reviewer).toBeTruthy()
  expect(persisted.source_mapping_review.decisions.first.note).toBe('Checked against captured source')
  // Exercise the saved contract as an external draft edit, then reopen through the real UI.
  await json(await request.put(`/api/v1/scripts/${id}`, { data: { script: { ...savedScript, actions: [...savedScript.actions].reverse() } } }))
  await page.reload()
  await page.getByRole('tab', { name: 'Source Mapping', exact: true }).click()
  await expect(mapping.locator('.source-map-panel').nth(1)).toContainText('actions[1]')
  await expect(mapping).toContainText('Acknowledged')
  await mapping.getByText('Review & mapping details · Acknowledged', { exact: true }).click()
  await expect(reviewDialog).toContainText('Destination identity: moved')
  await reviewDialog.getByRole('button', { name: 'Close', exact: true }).click()
  const moved = { ...savedScript, actions: [savedScript.actions[1], { ...savedScript.actions[0], target: '/edited' }] }
  await json(await request.put(`/api/v1/scripts/${id}`, { data: { script: moved } }))
  await page.reload()
  await page.getByRole('tab', { name: 'Source Mapping', exact: true }).click()
  await expect(mapping).toContainText('Decision needs renewed review')
  await mapping.getByText('Review & mapping details · Decision needs renewed review', { exact: true }).click()
  await expect(reviewDialog).toContainText('Destination identity: changed')
  await reviewDialog.getByLabel('Destination path', { exact: true }).fill('actions[1]')
  await reviewDialog.getByRole('button', { name: 'Re-link to this destination', exact: true }).click()
  await expect(mapping).toContainText('Not reviewed')
  await mapping.getByText('Review & mapping details · Not reviewed', { exact: true }).click()
  await expect(reviewDialog).toContainText('Destination identity: matched')
  await reviewDialog.getByRole('button', { name: 'Close', exact: true }).click()
  await mapping.getByRole('button', { name: /^Show mappings/ }).click()
  await mapping.getByRole('row').filter({ hasText: 'unsupported' }).click()
  await mapping.getByText('Review & mapping details · Not reviewed', { exact: true }).click()
  await reviewDialog.getByRole('combobox', { name: 'Review decision', exact: true }).selectOption('needs_changes')
  await reviewDialog.getByRole('button', { name: 'Record review decision', exact: true }).click()
  await expect(mapping).toContainText('Review & mapping details · Needs changes')
})

test('Runtime settings Help | Agent companion tabs support field handoff, minimized chat, and persistence across tab switches', async ({ page }) => {
  test.setTimeout(120_000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  let capturedUpstreamBody = ''
  const mockLLM = createServer((req, res) => {
    const chunks: Buffer[] = []
    req.on('data', chunk => chunks.push(chunk))
    req.on('end', () => {
      capturedUpstreamBody = Buffer.concat(chunks).toString('utf8')
      res.setHeader('Content-Type', 'application/json')
      res.end(JSON.stringify({
        model: 'gpt-4o-mini',
        choices: [{
          finish_reason: 'tool_calls',
          message: {
            role: 'assistant',
            content: 'Keep `min_version` at `1.2` unless only TLS 1.3 targets apply.',
            tool_calls: [{
              id: 'call_e2e_1',
              type: 'function',
              function: {
                name: 'propose_setting_changes',
                arguments: JSON.stringify({
                  proposals: [
                    {
                      path: 'config.http.tls.min_version',
                      value: '1.3',
                      reason: 'Enforce TLS 1.3 for stricter handshake cipher negotiation.',
                    },
                    {
                      path: 'config.http.tls.insecure_skip_verify',
                      value: true,
                      reason: 'Bypass untrusted self-signed cert only in isolated lab targets.',
                    },
                  ],
                }),
              },
            }],
          },
        }],
        usage: { prompt_tokens: 120, completion_tokens: 30, total_tokens: 150 },
      }))
    })
  })
  await new Promise<void>(resolve => mockLLM.listen(0, '127.0.0.1', resolve))
  const mockURL = `http://127.0.0.1:${(mockLLM.address() as AddressInfo).port}/v1`

  try {
    const settingsResp = await request.get('/api/v1/system/settings')
    expect(settingsResp.ok()).toBe(true)
    const etag = settingsResp.headers()['etag']
    const currentSettings = await settingsResp.json()
    const putResp = await request.put('/api/v1/system/settings', {
      headers: etag ? { 'If-Match': etag } : undefined,
      data: {
        ...currentSettings,
        ai_agent: {
          enabled: true,
          provider: 'openai_compatible',
          base_url: mockURL,
          model: 'gpt-4o-mini',
          timeout_seconds: 30,
          max_tokens: 2048,
        },
      },
    })
    expect(putResp.ok()).toBe(true)
    const keyResp = await request.put('/api/v1/integrations/ai-agent/credentials', {
      data: { api_key: 'sk-sidebar-e2e-key' },
    })
    expect(keyResp.ok()).toBe(true)

    const workspace = await createWorkspace(request)
    const scriptId = idOf(await json(await request.post('/api/v1/scripts', {
      data: {
        project_id: workspace.projectId,
        script: {
          name: 'Agent_Companion_HTTP',
          version: '1.0',
          protocol: 'http',
          config: { base_url: 'http://secret-target.internal:8080' },
          actions: [{ name: 'PostCheckout', type: 'request', method: 'POST', target: '/checkout', body: 'DO_NOT_LEAK_ACTION_BODY' }],
        },
      },
    })))

    await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
    await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Author', exact: true }).click()
    await page.getByRole('tab', { name: 'Runtime settings', exact: true }).click()

    const sidebar = page.locator('#script-details-panel')
    await expect(sidebar.getByRole('tab', { name: 'Help', exact: true })).toHaveAttribute('aria-selected', 'true')
    await expect(sidebar.getByRole('tab', { name: 'Agent', exact: true })).toHaveAttribute('aria-selected', 'false')

    await page.getByTestId('runtime-settings-canonical-group-security_proxy_auth').click()
    const tlsTab = page.getByRole('tab', { name: 'HTTP TLS', exact: true })
    if (await tlsTab.isVisible()) await tlsTab.click()
    const minTlsSelect = page.locator('[data-catalog-path="config.http.tls.min_version"] select')
    await minTlsSelect.scrollIntoViewIfNeeded()
    await minTlsSelect.focus()

    await sidebar.getByTestId('runtime-help-ask-agent').click()
    await expect(sidebar.getByRole('tab', { name: 'Agent', exact: true })).toHaveAttribute('aria-selected', 'true')
    await expect(sidebar.locator('.script-json-sidebar-header-title')).toHaveText('Agent')
    await expect(sidebar).toContainText('Runtime config & selected field · credentials and hostnames removed')
    await expect(sidebar.locator('details summary')).toContainText('What is sent')

    const composer = sidebar.getByRole('textbox', { name: 'Ask the AI agent about runtime settings', exact: true })
    await expect(composer).toBeFocused()
    await expect(composer).toHaveValue(/config\.http\.tls\.min_version/)

    await sidebar.getByRole('button', { name: 'Send', exact: true }).click()
    const transcript = sidebar.getByTestId('runtime-agent-transcript')
    await expect(transcript).toContainText('Keep min_version at 1.2 unless only TLS 1.3 targets apply.')
    await expect(transcript).toContainText('150 tokens')

    expect(capturedUpstreamBody).toContain('config.http.tls.min_version')
    expect(capturedUpstreamBody).not.toContain('secret-target.internal')
    expect(capturedUpstreamBody).not.toContain('DO_NOT_LEAK_ACTION_BODY')
    const decodedUpstream = JSON.parse(capturedUpstreamBody) as { messages: { content: string }[] }
    const ctxTurn = decodedUpstream.messages[1]?.content || ''
    const startTag = '<untrusted_script_context>\n'
    const endTag = '\n</untrusted_script_context>'
    const ctxRaw = ctxTurn.slice(ctxTurn.indexOf(startTag) + startTag.length, ctxTurn.indexOf(endTag))
    const decodedCtx = JSON.parse(ctxRaw) as { config: { base_url: string } }
    expect(decodedCtx.config.base_url).toBe('http://<host>:8080')

    // Switching to Help and back preserves conversation history.
    await sidebar.getByRole('tab', { name: 'Help', exact: true }).click()
    await expect(sidebar.getByTestId('runtime-field-help')).toBeVisible()
    await sidebar.getByRole('tab', { name: 'Agent', exact: true }).click()
    await expect(transcript).toContainText('Keep min_version at 1.2 unless only TLS 1.3 targets apply.')

    // Apply validated scalar proposal and verify draft field + Save script dirty state update.
    const tlsProposalCard = sidebar.locator('[data-proposal-path="config.http.tls.min_version"]')
    await expect(tlsProposalCard).toBeVisible()
    await tlsProposalCard.getByRole('button', { name: 'Apply to draft', exact: true }).click()
    await expect(tlsProposalCard.getByTestId('runtime-agent-proposal-applied')).toHaveText('Applied')
    await expect(minTlsSelect).toHaveValue('1.3')
    await expect(page.getByRole('button', { name: 'Save script', exact: true })).toBeEnabled()

    // Caution proposal requires 2-step Confirm apply before toggling draft checkbox.
    const skipVerifyCheckbox = page.locator('[data-catalog-path="config.http.tls.insecure_skip_verify"] input[type="checkbox"]')
    await expect(skipVerifyCheckbox).not.toBeChecked()
    const cautionProposalCard = sidebar.locator('[data-proposal-path="config.http.tls.insecure_skip_verify"]')
    await cautionProposalCard.getByRole('button', { name: 'Apply to draft', exact: true }).click()
    await expect(skipVerifyCheckbox).not.toBeChecked()
    await cautionProposalCard.getByRole('button', { name: 'Confirm apply', exact: true }).click()
    await expect(cautionProposalCard.getByTestId('runtime-agent-proposal-applied')).toHaveText('Applied')
    await expect(skipVerifyCheckbox).toBeChecked()

    await sidebar.getByRole('button', { name: 'Clear', exact: true }).click()
    await expect(sidebar.locator('[data-testid^="runtime-agent-turn-"]')).toHaveCount(0)
  } finally {
    await request.delete('/api/v1/integrations/ai-agent/credentials').catch(() => {})
    const latestResp = await request.get('/api/v1/system/settings').catch(() => null)
    if (latestResp && latestResp.ok()) {
      const latestEtag = latestResp.headers()['etag']
      const latest = await latestResp.json()
      await request.put('/api/v1/system/settings', {
        headers: latestEtag ? { 'If-Match': latestEtag } : undefined,
        data: {
          ...latest,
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

test('Companion Help | Agent persists across Author non-runtime tabs into Debug and applies session overrides without dirtying draft', async ({ page }) => {
  test.setTimeout(120_000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const capturedUpstreamBodies: string[] = []
  const mockLLM = createServer((req, res) => {
    const chunks: Buffer[] = []
    req.on('data', chunk => chunks.push(chunk))
    req.on('end', () => {
      capturedUpstreamBodies.push(Buffer.concat(chunks).toString('utf8'))
      res.setHeader('Content-Type', 'application/json')
      res.end(JSON.stringify({
        model: 'gpt-4o-mini',
        choices: [{
          finish_reason: 'tool_calls',
          message: {
            role: 'assistant',
            content: 'Use TLS 1.3 for this endpoint and verify request correlation.',
            tool_calls: [{
              id: 'call_e2e_debug_1',
              type: 'function',
              function: {
                name: 'propose_setting_changes',
                arguments: JSON.stringify({
                  proposals: [
                    {
                      path: 'config.http.tls.min_version',
                      value: '1.3',
                      reason: 'Enforce TLS 1.3 in the current debug session.',
                    },
                  ],
                }),
              },
            }],
          },
        }],
        usage: { prompt_tokens: 90, completion_tokens: 24, total_tokens: 114 },
      }))
    })
  })
  await new Promise<void>(resolve => mockLLM.listen(0, '127.0.0.1', resolve))
  const mockURL = `http://127.0.0.1:${(mockLLM.address() as AddressInfo).port}/v1`

  try {
    const settingsResp = await request.get('/api/v1/system/settings')
    expect(settingsResp.ok()).toBe(true)
    const etag = settingsResp.headers()['etag']
    const currentSettings = await settingsResp.json()
    const putResp = await request.put('/api/v1/system/settings', {
      headers: etag ? { 'If-Match': etag } : undefined,
      data: {
        ...currentSettings,
        ai_agent: {
          enabled: true,
          provider: 'openai_compatible',
          base_url: mockURL,
          model: 'gpt-4o-mini',
          timeout_seconds: 30,
          max_tokens: 2048,
        },
      },
    })
    expect(putResp.ok()).toBe(true)
    const keyResp = await request.put('/api/v1/integrations/ai-agent/credentials', {
      data: { api_key: 'sk-sidebar-e3-key' },
    })
    expect(keyResp.ok()).toBe(true)

    const workspace = await createWorkspace(request)
    const scriptId = idOf(await json(await request.post('/api/v1/scripts', {
      data: {
        project_id: workspace.projectId,
        script: {
          name: 'Agent_MultiSurface_HTTP',
          version: '1.0',
          protocol: 'http',
          config: { base_url: 'http://secret-target.internal:8080' },
          data_sources: [
            { name: 'accounts', type: 'csv', strategy: 'sequential', first_row_header: true, columns: ['email'], inline_data: 'email\na@b.com' },
          ],
          parameters: [
            { name: 'auth_email', type: 'file', data_source: 'accounts', column: 'email', update: 'each_occurrence', selection: 'unique' },
          ],
          actions: [{ name: 'PostCheckout', type: 'request', method: 'POST', target: '/checkout', body: 'DO_NOT_LEAK_ACTION_BODY' }],
        },
      },
    })))

    await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
    await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Author', exact: true }).click()

    // Author Data and parameters keeps the right rail expanded with Help | Agent (parameter selection lives in the center pane).
    await page.getByRole('tab', { name: 'Data and parameters', exact: true }).click()
    const authorSidebar = page.locator('#script-details-panel')
    await expect(authorSidebar).toBeVisible()
    await expect(authorSidebar.getByRole('tab', { name: 'Parameters', exact: true })).toHaveCount(0)
    await expect(authorSidebar.getByRole('tab', { name: 'Help', exact: true })).toBeVisible()
    await expect(authorSidebar.getByRole('tab', { name: 'Agent', exact: true })).toBeVisible()

    // Author Action editor shows Context | Help | Agent, tracks field focus, and DSL keyword selection via live catalog.
    await page.getByRole('tab', { name: 'Action editor', exact: true }).click()
    await expect(authorSidebar.getByRole('tab', { name: 'Context', exact: true })).toBeVisible()
    await authorSidebar.getByRole('tab', { name: 'Help', exact: true }).click()
    await expect(authorSidebar.getByTestId('contextual-help-card')).toBeVisible()
    await page.locator('.action-editor-panel [data-author-field="target"]').click()
    await expect(authorSidebar.getByTestId('contextual-help-focused-item')).toContainText(/target/i)

    // Switch to DSL -> Context (Parameters sub-tab) -> Full Script JSON -> click visible "error_handling" section and scrolled "base_url" field inside real CodeMirror -> Help explains each via /api/v1/dsl/help-catalog.
    await page.getByRole('tab', { name: 'DSL', exact: true }).click()
    await expect(authorSidebar.getByRole('tab', { name: 'Context', exact: true })).toBeVisible()
    await authorSidebar.getByRole('tab', { name: 'Context', exact: true }).click()
    await expect(authorSidebar.getByRole('tab', { name: 'Parameters', exact: true })).toBeVisible()
    await page.getByRole('button', { name: 'Full Script JSON', exact: true }).click()
    await authorSidebar.getByRole('tab', { name: 'Help', exact: true }).click()
    await page.locator('.script-code-editor .cm-content').getByText('"error_handling"', { exact: true }).first().click()
    await expect(authorSidebar.getByTestId('contextual-help-focused-item')).toContainText('config.error_handling')
    await page.locator('.script-code-editor .cm-scroller').evaluate(el => { el.scrollTop = 0 })
    await page.locator('.script-code-editor .cm-content').getByText('"base_url"', { exact: true }).first().click()
    await expect(authorSidebar.getByTestId('contextual-help-focused-item')).toContainText('config.base_url')
    await authorSidebar.getByTestId('contextual-help-clear-selection').click()
    await expect(authorSidebar.getByTestId('contextual-help-focused-item')).toHaveCount(0)
    await page.locator('.script-code-editor .cm-content').getByText('"base_url"', { exact: true }).first().click()
    await expect(authorSidebar.getByTestId('contextual-help-focused-item')).toContainText('config.base_url')

    // Return to Action editor Help and send minimized structure context on Ask agent.
    await page.getByRole('tab', { name: 'Action editor', exact: true }).click()
    await authorSidebar.getByRole('tab', { name: 'Help', exact: true }).click()
    await expect(authorSidebar.getByTestId('contextual-help-card')).toBeVisible()
    await authorSidebar.getByTestId('contextual-help-ask-agent').click()
    await expect(authorSidebar.getByRole('tab', { name: 'Agent', exact: true })).toHaveAttribute('aria-selected', 'true')
    const authorComposer = authorSidebar.getByRole('textbox', { name: 'Ask the AI agent', exact: true })
    await expect(authorComposer).toBeFocused()
    await authorSidebar.getByRole('button', { name: 'Send', exact: true }).click()
    await expect(authorSidebar.getByTestId('runtime-agent-transcript')).toContainText(
      'Use TLS 1.3 for this endpoint and verify request correlation.',
    )

    expect(capturedUpstreamBodies[0]).toBeTruthy()
    expect(capturedUpstreamBodies[0]).not.toContain('secret-target.internal')
    expect(capturedUpstreamBodies[0]).not.toContain('DO_NOT_LEAK_ACTION_BODY')

    // Switch to Debug: #debug-detail-panel keeps Variables | Run configuration | Help | Agent and shared chat history.
    await expect(page.getByRole('button', { name: 'Save script', exact: true })).toBeDisabled()
    await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()

    const debugPanel = page.locator('#debug-detail-panel')
    const debugTabs = debugPanel.locator('.debugger-center-tablist [role="tab"]')
    await expect(debugTabs).toHaveText(['Variables', 'Run configuration', 'Help', 'Agent'])

    await debugPanel.getByRole('tab', { name: 'Agent', exact: true }).click()
    await expect(debugPanel).toContainText('Debug session, step & diagnosis · credentials and hostnames removed')
    await expect(debugPanel.getByTestId('runtime-agent-transcript')).toContainText(
      'Use TLS 1.3 for this endpoint and verify request correlation.',
    )

    // Apply to session updates Debug session overrides without enabling Save script.
    const debugTlsProposal = debugPanel.locator('[data-proposal-path="config.http.tls.min_version"]')
    await expect(debugTlsProposal.getByRole('button', { name: 'Apply to session', exact: true })).toBeVisible()
    await debugTlsProposal.getByRole('button', { name: 'Apply to session', exact: true }).click()
    await expect(debugTlsProposal.getByTestId('runtime-agent-proposal-applied')).toHaveText('Applied to session')
    await expect(page.getByRole('button', { name: 'Save script', exact: true })).toBeDisabled()

    await page.getByRole('tab', { name: 'Runtime settings', exact: true }).click()
    await expect(page.getByTestId('effective-override-row-http.tls.min_version')).toContainText('1.3')

    // Clear resets shared transcript back across workspaces.
    await debugPanel.getByRole('button', { name: 'Clear', exact: true }).click()
    await expect(debugPanel.locator('[data-testid^="runtime-agent-turn-"]')).toHaveCount(0)
  } finally {
    await request.delete('/api/v1/integrations/ai-agent/credentials').catch(() => {})
    const latestResp = await request.get('/api/v1/system/settings').catch(() => null)
    if (latestResp && latestResp.ok()) {
      const latestEtag = latestResp.headers()['etag']
      const latest = await latestResp.json()
      await request.put('/api/v1/system/settings', {
        headers: latestEtag ? { 'If-Match': latestEtag } : undefined,
        data: {
          ...latest,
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
