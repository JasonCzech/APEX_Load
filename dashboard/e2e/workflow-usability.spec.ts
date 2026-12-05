import path from 'node:path'
import axe from 'axe-core'
import { test, expect, seedScript, json, idOf, mutation, runStatus, inspectorPanel, inspectorTab, inspectorVerdict } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

test('HTTP method edits preserve action type through save and reload', async ({page,request}) => {
  const workspace = await createWorkspace(request)
  const id = await seedScript(request, workspace)
  await page.setViewportSize({ width: 1600, height: 1000 })
  await page.goto(`/#/scripts?mode=edit&scriptId=${id}&${scopeQuery(workspace)}`)
  const workbench = page.getByRole('region', {name:'Author center workbench'})
  await page.getByRole('navigation', { name: 'Script outline' }).getByRole('treeitem', { name: /orders.*(?:GET|POST)/ }).click()
  await expect(workbench.getByLabel('Name', { exact: true })).toHaveValue('orders')
  await expect(page.getByLabel('HTTP method', {exact:true})).toHaveValue('GET')
  await page.getByLabel('HTTP method', {exact:true}).selectOption('POST')
  const saved = mutation(page,'PUT',`/api/v1/scripts/${id}`)
  await page.getByRole('button',{name:'Save script',exact:true}).click()
  await json(await saved)
  await page.reload()
  await page.getByRole('navigation', { name: 'Script outline' }).getByRole('treeitem', { name: /orders.*(?:GET|POST)/ }).click()
  await expect(workbench.getByLabel('Name', { exact: true })).toHaveValue('orders')
  await expect(page.getByLabel('HTTP method', {exact:true})).toHaveValue('POST')
  const stored = await json(await request.get(`/api/v1/scripts/${id}`))
  expect((stored.script as {actions:unknown[]}).actions[0]).toMatchObject({type:'request',method:'POST'})
})

test('an operator-stopped run without SLAs never produces a passing executive report', async ({page,request,target,trackRun}) => {
  const workspace = await createWorkspace(request)
  const scriptId = await seedScript(request,workspace,'Report_integrity',target.url)
  const run = await json(await request.post('/api/v1/tests',{data:{project_id:workspace.projectId,application_id:workspace.applicationId,release_id:workspace.releaseId,name:'Stopped acceptance audit',duration:'5m',groups:[{name:'orders',script_id:scriptId,vusers:1}]}}))
  const id=idOf(run);trackRun(id)
  await json(await request.post(`/api/v1/tests/${id}/start`))
  await expect.poll(()=>target.count()).toBeGreaterThan(1)
  await json(await request.post(`/api/v1/tests/${id}/stop`))
  await expect.poll(()=>runStatus(request,id),{timeout:60_000}).toBe('COMPLETE')
  await expect.poll(async()=>(await request.get(`/api/v1/tests/${id}/archive/report`)).ok()).toBe(true)
  const report=await json(await request.get(`/api/v1/tests/${id}/archive/report`))
  expect(report.verdict).toMatchObject({status:'Not assessed'})
  expect(report.manifest).toMatchObject({termination_reason:'operator_stopped'})
  const html=await (await request.get(`/api/v1/tests/${id}/report?profile=executive`)).text()
  expect(html).not.toContain('met its SLA targets')
  expect(html).not.toContain('State the recommended release decision')
  await page.goto(`/#/test/${id}?tab=archive&${scopeQuery(workspace)}`)
  await page.getByRole('tab',{name:'Summary',exact:true}).click()
  await expect(page.getByRole('region',{name:'Run outcome'})).toContainText('Stopped by operator')
  await expect(page.getByRole('region',{name:'Run outcome'})).toContainText('Not assessed')
  await expect(page.getByRole('textbox',{name:'Test execution workspace profile name'})).toBeHidden()
  await expect(page.getByRole('button',{name:'Customize view',exact:true})).toBeHidden()
  await page.getByRole('tab',{name:'Setup & evidence',exact:true}).click()
  await page.getByRole('button',{name:'Configuration & runtime',exact:true}).click()
  await expect(page.getByRole('region',{name:'Execution groups'})).toBeVisible()
})

test('missing-script detour preserves the scenario draft on cancellation',async({page,request})=>{
  const workspace=await createWorkspace(request)
  await page.goto(`/#/new-test?${scopeQuery(workspace)}`)
  await page.getByRole('button',{name:'Open scenario builder'}).click()
  await page.getByPlaceholder('Scenario name').fill('Retain my draft')
  await page.getByRole('button',{name:'Add script to Group 1'}).click()
  await page.getByRole('dialog',{name:'Choose script'}).getByRole('button',{name:'Import script',exact:true}).click()
  await expect(page.getByRole('button',{name:/OpenAPI \/ Swagger/})).toBeVisible()
  await expect(page.getByRole('link', { name: 'Help for this page', exact: true })).toHaveAttribute('href', /article=authoring/)
  await page.getByRole('button',{name:'Dashboard',exact:true}).click()
  await expect(page.getByRole('dialog')).toContainText('Scenario builder has unsaved changes')
  await page.getByRole('button',{name:'Keep editing',exact:true}).click()
  await page.getByRole('button',{name:'Return to scenario builder'}).click()
  await expect(page.getByPlaceholder('Scenario name')).toHaveValue('Retain my draft')
  await expect(page.getByRole('link', { name: 'Help for this page', exact: true })).toHaveAttribute('href', /article=scenarios/)
  await expect(page.getByRole('button',{name:'Add script to Group 1'})).toBeVisible()
})

test('OpenAPI prerequisite import returns the saved script to the original group',async({page,request,target})=>{
  const workspace=await createWorkspace(request)
  await page.goto(`/#/new-test?${scopeQuery(workspace)}`)
  await page.getByRole('button',{name:'Open scenario builder'}).click()
  await page.getByPlaceholder('Scenario name').fill('Preserved import scenario')
  await page.getByLabel('Group name',{exact:true}).fill('Checkout group')
  await page.getByRole('button',{name:'Add script to Checkout group'}).click()
  await page.getByRole('dialog',{name:'Choose script'}).getByRole('button',{name:'Import script',exact:true}).click()
  await page.getByRole('button',{name:/OpenAPI \/ Swagger/}).click()
  const controls=page.getByRole('group',{name:'Script import controls'})
  await controls.locator('input[type=file]').setInputFiles({name:'orders.json',mimeType:'application/json',buffer:Buffer.from(JSON.stringify({openapi:'3.0.3',info:{title:'Orders',version:'1'},servers:[{url:target.url}],paths:{'/orders':{get:{operationId:'orders',responses:{'200':{description:'OK'}}}}}}))})
  await controls.getByRole('textbox',{name:'Script Name'}).fill('Prerequisite_orders')
  await controls.getByText('Advanced validation only',{exact:true}).click()
  await controls.getByRole('button',{name:'Validate Only'}).click()
  await expect(page.getByText('Import review ready.',{exact:false})).toBeVisible()
  await expect(page.getByRole('button',{name:/unsupported import/})).toHaveCount(0)
  await controls.getByRole('button',{name:'Save draft'}).click()
  await controls.getByRole('button',{name:'Open Prerequisite_orders in Visual Editor',exact:true}).click()
  await expect(page.getByPlaceholder('Scenario name')).toHaveValue('Preserved import scenario')
  await expect(page.getByRole('button',{name:'Prerequisite_orders: change the script for Checkout group'})).toContainText('Prerequisite_orders')
})

test('a failed data pool creation keeps the scenario and the typed pool, and a retry attaches it',async({page,request})=>{
 const workspace=await createWorkspace(request)
 await page.goto(`/#/new-test?${scopeQuery(workspace)}`)
 await page.getByRole('button',{name:'Open scenario builder'}).click()
 await page.getByPlaceholder('Scenario name').fill('Data recovery scenario')
 await page.locator('[aria-label="Scenario builder steps"]').getByRole('button',{name:/^Data/}).click()
 await page.getByText('Create a data pool without leaving this draft',{exact:true}).click()
 await page.getByLabel('New data pool name').fill('Recovery data')
 await page.getByLabel('Columns (parameter names, separated by commas)').fill('account')
 await page.route('**/api/v1/data-pools',async route=>{
  if(route.request().method()==='POST') await route.fulfill({status:503,json:{error:'Fixture: pool service temporarily unavailable'}})
  else await route.continue()
 })
 await page.getByRole('button',{name:'Create and attach data pool'}).click()
 await expect(page.getByRole('alert')).toContainText('Fixture: pool service temporarily unavailable')
 await expect(page.getByLabel('New data pool name')).toHaveValue('Recovery data')
 await expect(page.getByLabel('Columns (parameter names, separated by commas)')).toHaveValue('account')
 await expect(page.getByRole('combobox',{name:'Data pool',exact:true})).toHaveCount(0)
 await page.unroute('**/api/v1/data-pools')
 await page.getByRole('button',{name:'Create and attach data pool'}).click()
 await expect(page.getByRole('combobox',{name:'Data pool',exact:true})).toHaveCount(1)
 await expect(page.getByRole('combobox',{name:'Data pool',exact:true})).not.toHaveValue('')
 await expect(page.getByLabel('Alias',{exact:true})).toHaveValue('recovery_data')
 await page.locator('[aria-label="Scenario builder steps"]').getByRole('button',{name:/^Start/}).click()
 await expect(page.getByPlaceholder('Scenario name')).toHaveValue('Data recovery scenario')
})

test('debugger keeps request details readable at narrow width and browser zoom equivalent',async({page,request})=>{
 const workspace=await createWorkspace(request)
 const scriptId=await seedScript(request,workspace)
 await page.setViewportSize({width:720,height:900})
 await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
 await page.getByRole('group',{name:'Script workspace'}).getByRole('button',{name:'Debug',exact:true}).click()
 const shell=page.locator('.debugger-shell')
 await expect(shell).toBeVisible()
 const bounds=await shell.boundingBox()
 expect(bounds!.height).toBeGreaterThan(400)
 const panes=page.getByRole('group',{name:'Debug panes'})
 await panes.getByRole('button',{name:'Inspector',exact:true}).click()
 await expect(page.getByRole('region',{name:'Debug detail'})).toBeVisible()
 await expect(shell.locator('.debugger-rail')).toBeHidden()
 const detailBounds=await page.getByRole('region',{name:'Debug detail'}).boundingBox()
 expect(detailBounds!.height).toBeGreaterThan(300)
 expect(detailBounds!.width).toBeLessThanOrEqual(bounds!.width + 1)
 await expect(page.getByRole('group',{name:'Debugger controls'}).getByRole('button',{name:'Debug',exact:true})).toBeVisible()
})

for (const status of [200,503]) {
 test(`debug ${status} shows response evidence without weakening the contract`,async({page,request,target})=>{
  const workspace=await createWorkspace(request)
  const scriptId=await seedScript(request,workspace,`Debug_${status}`,target.url,status===503?'/unavailable':'/orders')
  await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
  await page.getByRole('group',{name:'Script workspace'}).getByRole('button',{name:'Debug',exact:true}).click()
  await page.locator('.topbar-debug-action-run').click()
  await page.getByRole('menuitem', { name: 'Run a single iteration', exact: true }).click()
  await expect(page.locator('.debugger-live-strip')).toContainText(status===503?'Failed':'Passed')
  const panes=page.getByRole('group',{name:'Debug panes'})
  if(await panes.isVisible()) await panes.getByRole('button',{name:'Outline',exact:true}).click()
  await page.getByRole('complementary',{name:'Actions',exact:true}).getByRole('treeitem',{name:'orders'}).click()
  // The actual status is the header pill; the captured body is on the default Response tab.
  await expect(page.locator('.rr-inspector-header .rr-inspector-status')).toHaveText(`HTTP ${status}`)
  await expect(inspectorTab(page,'Response')).toHaveAttribute('aria-selected','true')
  const capturedResponse=inspectorPanel(page,'Response').locator('.replay-code-block').filter({ has: page.locator('.replay-code-block-header .replay-detail-label').filter({ hasText: /^Response$/ }) })
  if(status===503){
   await expect(inspectorVerdict(page).getByRole('alert')).toBeVisible()
   await expect(capturedResponse).toContainText('Service unavailable')
   await expect(page.getByText('Investigate target availability and the response evidence.',{exact:false})).toBeVisible()
   await expect(page.getByText('narrow the assertion',{exact:false})).toHaveCount(0)
  } else {
   await expect(inspectorVerdict(page).locator('.rr-inspector-verdict-line')).toHaveText('Passed · HTTP 200')
   await expect(inspectorVerdict(page).getByRole('status')).toHaveCount(0)
   await expect(capturedResponse.locator('.debugger-snapshot-body')).toContainText('orders')
   await expect(page.locator('.rr-inspector-body-state')).toHaveCount(0)
  }
 })
}


test('first-use screens meet automated WCAG AA checks in dark and light themes',async({page,request})=>{
 await page.addInitScript({content:axe.source})
 const workspace=await createWorkspace(request)
 for(const theme of ['dark','light']) {
  await page.emulateMedia({reducedMotion:'reduce'})
  await page.goto(`/#/settings?setting=preferences&${scopeQuery(workspace)}`)
  await page.getByRole('combobox',{name:'Dashboard Theme',exact:true}).selectOption(theme)
  for(const [route,title] of [['dashboard','Dashboard'],['settings','Settings']]) {
   await page.goto(`/#/${route}?${scopeQuery(workspace)}`)
   await expect(page.getByRole('heading',{name:title,level:1,exact:true})).toBeVisible()
   await page.addStyleTag({content:'* {animation:none!important;transition:none!important}'})
   const violations=await page.evaluate(async()=>{
    const scanner=(window as unknown as {axe:typeof import('axe-core')}).axe
    const result=await scanner.run(document,{runOnly:{type:'tag',values:['wcag2a','wcag2aa','wcag21aa','wcag22aa']}})
    return result.violations.map(violation=>({id:violation.id,nodes:violation.nodes.map(node=>({target:node.target,summary:node.failureSummary}))}))
   })
   expect(violations,`${route} in ${theme}`).toEqual([])
  }
 }
})

test('the script editor meets automated WCAG AA checks in Author and Debug, dark and light', async ({ page, request }) => {
 // The action-type badge regressed to white on a light fill in dark themes once.
 await page.addInitScript({ content: axe.source })
 const workspace = await createWorkspace(request)
 const scriptId = await seedScript(request, workspace, 'Axe_Editor')
 for (const theme of ['dark', 'light']) {
  await page.addInitScript(value => { try { localStorage.setItem('apexload.theme', value) } catch { /* private mode */ } }, theme)
  for (const mode of ['Author', 'Debug']) {
   await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
   if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await page.reload()
   // The editor reopens in the last mode used, so pick each one explicitly.
   await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: mode, exact: true }).click()
   await expect(page.getByRole('tab', { name: mode === 'Author' ? 'Action editor' : 'Request/Response', exact: true })).toBeVisible()
   await page.addStyleTag({ content: '* {animation:none!important;transition:none!important}' })
   const violations = await page.evaluate(async () => {
    const scanner = (window as unknown as { axe: typeof import('axe-core') }).axe
    const result = await scanner.run(document.querySelector('.script-editor') || document, { runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'] } })
    return result.violations.map(violation => ({ id: violation.id, nodes: violation.nodes.map(node => ({ target: node.target, summary: node.failureSummary })) }))
   })
   expect(violations, `script editor ${mode} in ${theme}`).toEqual([])
  }
 }
})

test('runtime settings surfaces have no serious or critical WCAG AA violations in dark and light', async ({ page, request, trackRun }) => {
 test.setTimeout(180_000)
 await page.addInitScript({ content: axe.source })
 const workspace = await createWorkspace(request)
 const http = await seedScript(request, workspace, 'Axe_Runtime_HTTP')
 const websocket = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script: { name: 'Axe_Runtime_WS', version: '1', protocol: 'websocket', config: { base_url: 'ws://127.0.0.1:1', websocket: { callback_interval_ms: 250 } }, actions: [{ name: 'Connect', type: 'ws_connect', target: 'ws://127.0.0.1:1' }] } } })))
 const run = idOf(await json(await request.post('/api/v1/tests', { data: { project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId, name: 'Axe runtime settings', duration: '1m', groups: [{ name: 'orders', script_id: http, vusers: 1 }, { name: 'WS', script_id: websocket, vusers: 1 }] } })))
 trackRun(run)
 // Serious and critical findings only: the surfaces' own focus, naming and contrast.
 const scan = async (selector: string, label: string) => {
  await page.addStyleTag({ content: '* {animation:none!important;transition:none!important}' })
  const violations = await page.evaluate(async target => {
   const scanner = (window as unknown as { axe: typeof import('axe-core') }).axe
   const root = document.querySelector(target)
   if (!root) return [{ id: 'missing-surface', impact: 'critical', nodes: [{ target: [target], summary: 'surface not rendered' }] }]
   const result = await scanner.run(root, { runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'] } })
   return result.violations.filter(violation => violation.impact === 'serious' || violation.impact === 'critical')
    .map(violation => ({ id: violation.id, impact: violation.impact, nodes: violation.nodes.map(node => ({ target: node.target, summary: node.failureSummary })) }))
  }, selector)
  expect(violations, label).toEqual([])
 }
 for (const theme of ['dark', 'light']) {
  await page.addInitScript(value => { try { localStorage.setItem('apexload.theme', value) } catch { /* private mode */ } }, theme)
  // A hash-only goto keeps the document, so leave it to load the theme afresh.
  await page.goto('about:blank')
  await page.goto(`/#/command-center/${run}?${scopeQuery(workspace)}`)
  const openGroup = async (group: string) => {
   await page.getByRole('button', { name: `${group} runtime settings`, exact: true }).click()
   const dialog = page.getByRole('dialog', { name: `Runtime settings · ${group}`, exact: true })
   await expect(dialog.getByRole('button', { name: 'Save to run', exact: true })).toBeVisible()
   return dialog
  }
  const httpDialog = await openGroup('orders')
  await scan('.group-run-settings-dialog', `group runtime settings summary in ${theme}`)
  await httpDialog.getByRole('navigation', { name: 'Runtime settings sections' }).getByRole('button', { name: /Transport & connections/ }).click()
  await scan('.group-run-settings-dialog', `group runtime settings HTTP transport in ${theme}`)
  await page.keyboard.press('Escape')
  await expect(httpDialog).toBeHidden()
  const wsDialog = await openGroup('WS')
  await wsDialog.getByRole('navigation', { name: 'Runtime settings sections' }).getByRole('button', { name: /Protocol behavior & session/ }).click()
  await scan('.group-run-settings-dialog', `group runtime settings WebSocket in ${theme}`)
  await page.keyboard.press('Escape')
  await expect(wsDialog).toBeHidden()

  await page.goto(`/#/scripts?mode=edit&scriptId=${http}&${scopeQuery(workspace)}`)
  const mode = page.getByRole('group', { name: 'Script workspace' })
  await mode.getByRole('button', { name: 'Author', exact: true }).click()
  await page.getByRole('tab', { name: 'Runtime settings', exact: true }).click()
  await expect(page.getByRole('region', { name: 'Runtime settings', exact: true })).toBeVisible()
  // The editor root holds the group rail and search beside the settings section.
  await scan('[data-testid="runtime-settings-editor"][data-runtime-editor-mode="author"]', `Author runtime settings in ${theme}`)
  await mode.getByRole('button', { name: 'Debug', exact: true }).click()
  await page.getByRole('button', { name: /^Debug options \(\d+\)$/ }).click()
  await page.locator('[data-testid="debug-section-session-overrides"] > summary').click()
  await expect(page.getByRole('region', { name: 'Session overrides' })).toBeVisible()
  await scan('[data-testid="debug-session-runtime-overrides"]', `debugger session runtime overrides in ${theme}`)
 }
})

test('shared dialogs stay above app chrome and preserve nested discard decisions', async ({ page, request, trackRun }) => {
  const workspace = await createWorkspace(request)
  const scriptId = await seedScript(request, workspace)
  const run = await json(await request.post('/api/v1/tests', { data: { project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId, name: 'Dialog UX verification', duration: '1m', groups: [{ name: 'orders', script_id: scriptId, vusers: 1 }] } }))
  const id = idOf(run); trackRun(id)
  await page.setViewportSize({ width: 923, height: 987 })
  await page.goto(`/#/command-center/${id}?${scopeQuery(workspace)}`)
  const opener = page.getByRole('button', { name: 'Run notes', exact: true })
  await opener.click()
  const notes = page.getByRole('dialog', { name: 'Run notes', exact: true })
  await expect(notes).toBeVisible()
  const bounds = await notes.boundingBox()
  expect(bounds!.x).toBeGreaterThanOrEqual(12)
  expect(bounds!.x + bounds!.width).toBeLessThanOrEqual(923 - 12)
  await expect(page.locator('#root')).toHaveAttribute('inert', '')
  await notes.getByRole('textbox').fill('Unsaved operator observation')
  await page.keyboard.press('Escape')
  const confirmation = page.getByRole('alertdialog')
  await expect(confirmation).toContainText('Discard unsaved note?')
  await expect(confirmation.getByRole('button', { name: 'Cancel', exact: true })).toBeFocused()
  await confirmation.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(notes.getByRole('textbox')).toHaveValue('Unsaved operator observation')
  await page.keyboard.press('Escape')
  await confirmation.getByRole('button', { name: 'Discard', exact: true }).click()
  await expect(notes).not.toBeVisible()
  await expect(opener).toBeFocused()
  await expect(page.locator('#root')).not.toHaveAttribute('inert')
})

test('Shared assets picks scripts by name, seeds a bound repository, and meets WCAG AA', async ({ page, request }) => {
 await page.addInitScript({ content: axe.source })
 const workspace = await createWorkspace(request)
 const name = 'Assets_Browser_Checkout'
 const script = { name, version: '1.0.0', protocol: 'browser', config: {}, actions: [{ name: 'Continue', type: 'browser_click', selector: '#continue' }, { name: 'Submit', type: 'browser_click', selector: '#submit' }] }
 const scriptId = idOf(await json(await request.post('/api/v1/scripts', { data: { project_id: workspace.projectId, script } })))
 const form = page.getByRole('form', { name: 'New object repository' })
 for (const theme of ['dark', 'light']) {
  await page.addInitScript(value => { try { localStorage.setItem('apexload.theme', value) } catch { /* private mode */ } }, theme)
  // A hash-only goto keeps the document, so leave it to load the theme afresh.
  await page.goto('about:blank')
  // The Scripts page's old Shared assets address opens the section that holds the repositories.
  await page.goto(`/#/scripts?mode=assets&${scopeQuery(workspace)}`)
  await expect(page).toHaveURL(/#\/shared-assets\?section=object-repositories/)
  await page.getByRole('button', { name: 'New repository', exact: true }).click()
  // The script is chosen from the project's scripts by name, not typed as an id.
  const picker = form.getByRole('combobox', { name: 'Script', exact: true })
  await expect(picker.locator('option', { hasText: name })).toHaveCount(1)
  await picker.selectOption(scriptId)
  await page.addStyleTag({ content: '* {animation:none!important;transition:none!important}' })
  const violations = await page.evaluate(async () => {
   const scanner = (window as unknown as { axe: typeof import('axe-core') }).axe
   const result = await scanner.run(document, { runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'] } })
   return result.violations.map(violation => ({ id: violation.id, nodes: violation.nodes.map(node => ({ target: node.target, summary: node.failureSummary })) }))
  })
  expect(violations, `Shared assets in ${theme}`).toEqual([])
 }

 await form.getByRole('checkbox', { name: /Point the script's actions at this repository/ }).check()
 await form.getByRole('button', { name: 'Create repository', exact: true }).click()
 await expect(form).toHaveCount(0)
 await expect(page.locator('.pp-row', { hasText: `${name} objects` })).toContainText('2 objects')
 const stored = await json(await request.get(`/api/v1/scripts/${scriptId}`)) as { script?: { actions?: Array<{ object_ref?: string }> } }
 expect((stored.script?.actions || []).map(action => Boolean(action.object_ref))).toEqual([true, true])

 // A reload returns to the section, and the script library no longer carries the panels.
 await page.reload()
 await expect(page.getByRole('navigation', { name: 'Shared assets' }).getByRole('link', { name: 'Object repositories', exact: true })).toHaveAttribute('aria-current', 'page')
 await page.goto(`/#/scripts?mode=list&${scopeQuery(workspace)}`)
 await expect(page.locator('main').getByRole('button', { name: 'Script library', exact: true })).toBeVisible()
 await expect(page.locator('main').getByRole('button', { name: 'Shared assets', exact: true })).toHaveCount(0)
 await expect(page.getByRole('heading', { name: 'Object repositories' })).toHaveCount(0)
})

test('Scripts import and editor workflows pass WCAG AA, heading-order, label-content-name-mismatch, and 0px overflow', async ({ page, request }) => {
  test.setTimeout(180_000)
  await page.addInitScript({ content: axe.source })
  const workspace = await createWorkspace(request)
  const longLine = 'a'.repeat(5000)
  const importedPayload = await json(await request.post('/api/v1/scripts', {
    data: {
      project_id: workspace.projectId,
      application_id: workspace.applicationId,
      release_id: workspace.releaseId,
      script: {
        name: 'Audit_Imported_Script',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://example.test' },
        parameters: Array.from({ length: 6 }, (_, idx) => ({
          name: `param_${idx}_${'long_segment_'.repeat(3)}`,
          type: 'list',
          default: `value_${idx}_${'k'.repeat(96)}`,
          values: [`value_${idx}_${'k'.repeat(96)}`],
        })),
        actions: [
          {
            name: 'Submit_Order',
            type: 'GET',
            method: 'GET',
            target: `/orders/{{param.param_0_${'long_segment_'.repeat(3)}}}/${'segment_'.repeat(20)}`,
          },
        ],
        metadata: {
          import: {
            source: 'enterprise_script_archive',
            preserved: {
              runtime_settings_parity: [
                {
                  id: 'pacing-1',
                  area: 'Pacing',
                  concept: 'Start new iteration as soon as previous ends',
                  status: 'native',
                  runtime_files: ['default.cfg'],
                },
              ],
              source_review: {
                source_files: [
                  {
                    path: 'Action.c',
                    language: 'c',
                    content: `Action()\n{\n  web_url("Long", "URL=https://example.test/${longLine}", LAST);\n  return 0;\n}\n`,
                  },
                ],
                mappings: [
                  {
                    id: 'm-1',
                    source_file: 'Action.c',
                    start_line: 3,
                    function: 'web_url',
                    target_path: 'actions[0]',
                    target_name: 'Submit_Order',
                    target_kind: 'action',
                    status: 'converted',
                    support_mode: 'native',
                  },
                ],
              },
            },
          },
        },
      },
    },
  }))
  const emptyScriptId = await seedScript(request, workspace, 'Audit_Empty_Script')
  const kafkaScriptId = idOf(await json(await request.post('/api/v1/scripts', {
    data: {
      project_id: workspace.projectId,
      application_id: workspace.applicationId,
      release_id: workspace.releaseId,
      script: {
        name: 'Audit_Kafka_Script',
        version: '1.0.0',
        protocol: 'kafka',
        config: { base_url: '', kafka: { mock: true, brokers: ['localhost:9092'], topic: 'orders' } },
        actions: [{ name: 'Produce_Order', type: 'kafka_produce', target: 'orders', body: '{"id":1}' }],
      },
    },
  })))
  const browserScriptId = idOf(await json(await request.post('/api/v1/scripts', {
    data: {
      project_id: workspace.projectId,
      application_id: workspace.applicationId,
      release_id: workspace.releaseId,
      script: {
        name: 'Audit_Browser_Script',
        version: '1.0.0',
        protocol: 'browser',
        config: { browser: { engine: 'chromium', headless: true } },
        actions: [{ name: 'Open_Page', type: 'browser_navigate', target: 'https://example.test' }],
      },
    },
  })))
  const importedScriptId = idOf(importedPayload)

  const checkSurface = async (label: string, viewports: Array<{ width: number; height: number }> = [{ width: 1440, height: 900 }]) => {
    for (const viewport of viewports) {
      await page.setViewportSize(viewport)
      const overflow = await page.evaluate(() => ({
        scrollWidth: document.documentElement.scrollWidth,
        innerWidth: window.innerWidth,
      }))
      expect(overflow.scrollWidth, `${label} overflow at ${viewport.width}x${viewport.height}`).toBeLessThanOrEqual(overflow.innerWidth)
    }
    await page.setViewportSize(viewports[0])
    await page.addStyleTag({ content: '* {animation:none!important;transition:none!important}' })
    const violations = await page.evaluate(async () => {
      const scanner = (window as unknown as { axe: typeof import('axe-core') }).axe
      const result = await scanner.run(
        { include: [['.main-topbar'], ['.main-content']] },
        {
          runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'] },
          rules: {
            'heading-order': { enabled: true },
            'label-content-name-mismatch': { enabled: true },
          },
        },
      )
      return result.violations.map(violation => ({
        id: violation.id,
        impact: violation.impact,
        nodes: violation.nodes.map(node => ({ target: node.target, summary: node.failureSummary })),
      }))
    })
    expect(violations, `axe violations for ${label}`).toEqual([])
  }

  for (const theme of ['dark', 'light']) {
    await page.addInitScript(value => { try { localStorage.setItem('apexload.theme', value); localStorage.removeItem('scriptEditorWorkbenchMode') } catch { /* private mode */ } }, theme)

    await page.goto('about:blank')
    await page.goto(`/#/scripts?${scopeQuery(workspace)}`)
    await expect(page.getByRole('row').filter({ hasText: 'Audit_Imported_Script' })).toBeVisible({ timeout: 15_000 })
    await checkSurface(`Scripts Library (${theme})`)

    await page.getByRole('button', { name: 'Create script', exact: true }).click()
    await page.getByRole('tab', { name: 'Import', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'Import from source' })).toBeVisible()
    await checkSurface(`Create -> Import (${theme})`)

    await page.getByRole('button', { name: /LoadRunner Script Archive/ }).click()
    await page.locator('input[type="file"][accept*=".usz"]').setInputFiles(
      path.join(process.cwd(), 'e2e/fixtures/transaction-labels.zip'),
    )
    await expect(page.getByText('1 archive queued', { exact: true }).first()).toBeVisible()
    await page.getByRole('button', { name: 'Validate Script', exact: true }).click()
    await expect(page.getByRole('tab', { name: /^Review/ })).toBeVisible({ timeout: 20_000 })
    await checkSurface(`EnterpriseArchiveImport Review (${theme})`)
    await page.getByRole('tab', { name: /^Source Mapping/ }).click()
    await expect(page.locator('.source-map-review')).toBeVisible()
    await checkSurface(`EnterpriseArchiveImport Source Mapping (${theme})`, [{ width: 1440, height: 900 }, { width: 1280, height: 800 }])

    await page.goto('about:blank')
    await page.goto(`/#/scripts?mode=import&launcher=traffic_har&${scopeQuery(workspace)}`)
    await expect(page.getByRole('heading', { name: 'HAR Traffic', exact: true })).toBeVisible({ timeout: 15_000 })
    const harPayload = JSON.stringify({
      log: {
        version: '1.2',
        entries: [{
          startedDateTime: '2026-10-22T00:00:00.000Z',
          time: 15,
          request: { method: 'GET', url: 'https://example.test/api/health', httpVersion: 'HTTP/1.1', headers: [], queryString: [], cookies: [], headersSize: -1, bodySize: 0 },
          response: { status: 200, statusText: 'OK', httpVersion: 'HTTP/1.1', headers: [], cookies: [], content: { size: 2, mimeType: 'application/json', text: '{}' }, redirectURL: '', headersSize: -1, bodySize: 2 },
          cache: {},
          timings: { send: 1, wait: 10, receive: 4 },
        }],
      },
    })
    await page.locator('.import-dropzone input[type="file"]').first().setInputFiles({
      name: 'capture.har',
      mimeType: 'application/json',
      buffer: Buffer.from(harPayload),
    })
    await page.getByRole('button', { name: 'Inspect & review', exact: true }).click()
    await expect(page.getByRole('tab', { name: /^Review/ })).toBeVisible({ timeout: 20_000 })
    await checkSurface(`HAR Review (${theme})`)

    await page.goto('about:blank')
    await page.goto(`/#/scripts?mode=edit&scriptId=${emptyScriptId}&${scopeQuery(workspace)}`)
    const emptyOutlineRow = page.getByRole('navigation', { name: 'Script outline' }).getByRole('treeitem', { name: /orders/ })
    await expect(emptyOutlineRow).toBeVisible({ timeout: 15_000 })
    await emptyOutlineRow.click({ button: 'right' })
    await page.getByRole('menu', { name: 'Step actions' }).getByRole('menuitem', { name: 'Delete', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'Select an action to start editing' })).toBeVisible({ timeout: 15_000 })
    await checkSurface(`ScriptEditor Empty Author (${theme})`)
    await page.getByRole('button', { name: 'Undo document change', exact: true }).click()

    await page.goto('about:blank')
    await page.goto(`/#/scripts?mode=edit&scriptId=${importedScriptId}&${scopeQuery(workspace)}`)
    await expect(page.getByRole('region', { name: 'Author center workbench' })).toBeVisible({ timeout: 15_000 })
    await checkSurface(`ScriptEditor Author (${theme})`, [{ width: 1440, height: 900 }, { width: 1280, height: 800 }])

    await page.getByRole('tab', { name: 'Data and parameters', exact: true }).click()
    const paramData = page.getByRole('region', { name: 'Data and parameters', exact: true })
    await paramData.getByRole('tab', { name: 'Usage', exact: true }).click()
    await paramData.getByRole('table').getByRole('button', { name: /Open param_0_/ }).click()
    await expect(page.getByRole('region', { name: /^Parameter param_0_/ })).toBeVisible()
    await checkSurface(`ScriptEditor DSL + Parameter Details (${theme})`, [{ width: 1440, height: 900 }, { width: 1280, height: 800 }])

    await page.getByRole('tab', { name: 'DSL', exact: true }).click()
    await expect(page.locator('.script-json-sidebar-tabs')).toBeVisible()
    await checkSurface(`ScriptEditor DSL (${theme})`, [{ width: 1440, height: 900 }, { width: 1280, height: 800 }])

    await page.getByRole('tab', { name: 'Runtime settings', exact: true }).click()
    await expect(page.locator('.imported-runtime-parity-bar')).toBeVisible()
    await checkSurface(`ScriptEditor Runtime settings (${theme})`)
    await page.locator('[data-testid="runtime-settings-canonical-group-transport_connections"]').click()
    await checkSurface(`ScriptEditor Runtime settings HTTP Transport (${theme})`)
    await page.locator('[data-testid="runtime-settings-canonical-group-security_proxy_auth"]').click()
    await checkSurface(`ScriptEditor Runtime settings Security Proxy Auth (${theme})`)

    await page.getByRole('tab', { name: 'Source Mapping', exact: true }).click()
    await expect(page.locator('.source-map-review .linked-code-pane').first()).toBeVisible()
    await checkSurface(`ScriptEditor Source Mapping (${theme})`, [{ width: 1440, height: 900 }, { width: 1280, height: 800 }])

    await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
    await expect(page.locator('.debugger-shell')).toBeVisible()
    const watchTab = page.getByRole('tab', { name: /^Watch\b/ })
    if (await watchTab.isVisible()) await watchTab.click()
    await checkSurface(`ScriptEditor Debug (${theme})`, [{ width: 1440, height: 900 }, { width: 1280, height: 800 }])

    // Single-panel Kafka Runtime Settings + expanded RuntimeFieldEvidence (heading-order h3 -> h4 -> h5).
    await page.goto('about:blank')
    await page.goto(`/#/scripts?mode=edit&scriptId=${kafkaScriptId}&tab=runtime-settings&${scopeQuery(workspace)}`)
    const kafkaGroup = page.locator('[data-testid="runtime-settings-canonical-group-transport_connections"]')
    await expect(kafkaGroup).toBeVisible({ timeout: 15_000 })
    await kafkaGroup.click()
    await checkSurface(`ScriptEditor Kafka Transport (${theme})`)
    await page.locator('[data-testid="runtime-settings-canonical-group-think_time"]').click()
    const thinkEvidence = page.locator('details.runtime-field-evidence summary').first()
    await expect(thinkEvidence).toBeVisible({ timeout: 15_000 })
    await thinkEvidence.click()
    await checkSurface(`ScriptEditor Think Time + Field Evidence (${theme})`)

    // Browser script HTTP Conversion tab & Debug Browser Replay Cockpit (heading-order + WCAG).
    await page.goto('about:blank')
    await page.goto(`/#/scripts?mode=edit&scriptId=${browserScriptId}&tab=http-conversion&${scopeQuery(workspace)}`)
    await expect(page.getByRole('heading', { name: 'Browser To HTTP Conversion Review' })).toBeVisible({ timeout: 15_000 })
    await checkSurface(`ScriptEditor Browser HTTP Conversion (${theme})`)

    await page.goto('about:blank')
    await page.goto(`/#/scripts?mode=edit&scriptId=${browserScriptId}&workspace=debug&tab=browser-replay&${scopeQuery(workspace)}`)
    await expect(page.getByRole('heading', { name: 'Browser evidence', exact: true })).toBeVisible({ timeout: 15_000 })
    await checkSurface(`ScriptEditor Browser Replay (${theme})`)
  }
})

test('Scripts routes preserve Browser Back from edit, Debug reload persistence, workspace=author override, tab= deep links, mode=draft Author default, and unknown launcher fallback', async ({ page, request }) => {
  const workspace = await createWorkspace(request)
  const scriptId = await seedScript(request, workspace, 'Routing_Back_Reload_Script')
  const importedScriptId = idOf(await json(await request.post('/api/v1/scripts', {
    data: {
      project_id: workspace.projectId,
      application_id: workspace.applicationId,
      release_id: workspace.releaseId,
      script: {
        name: 'Routing_Imported_Script',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://example.test' },
        actions: [{ name: 'Home', type: 'request', method: 'GET', target: '/home' }],
        metadata: {
          import: {
            source: 'enterprise_script_archive',
            preserved: {
              source_review: {
                source_files: [{ path: 'Action.c', language: 'c', content: 'Action() { return 0; }' }],
                mappings: [{ id: 'm-route', source_file: 'Action.c', start_line: 1, function: 'web_url', target_path: 'actions[0]', target_name: 'Home', target_kind: 'action', status: 'converted', support_mode: 'native' }],
              },
            },
          },
        },
      },
    },
  })))

  await page.goto(`/#/scripts?${scopeQuery(workspace)}`)
  const row = page.getByRole('row').filter({ hasText: 'Routing_Back_Reload_Script' })
  await expect(row).toBeVisible({ timeout: 15_000 })
  await row.getByRole('button', { name: /^Edit\b/ }).click()

  await expect(page).toHaveURL(new RegExp(`#\\/scripts\\?mode=edit&scriptId=${scriptId}`))
  await expect(page.getByRole('region', { name: 'Author center workbench' })).toBeVisible({ timeout: 15_000 })

  await page.goBack()
  await expect(page).toHaveURL(/#\/scripts\?(?!.*mode=edit)/)
  await expect(page.getByRole('button', { name: 'Create script', exact: true })).toBeVisible({ timeout: 15_000 })

  await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&${scopeQuery(workspace)}`)
  await expect(page.getByRole('group', { name: 'Script workspace' })).toBeVisible({ timeout: 15_000 })
  await page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true }).click()
  await expect(page).toHaveURL(/workspace=debug/)
  await expect(page.getByRole('tab', { name: 'Request/Response', exact: true })).toBeVisible()

  await page.reload()
  await expect(page.getByRole('tab', { name: 'Request/Response', exact: true })).toBeVisible({ timeout: 15_000 })

  // Switching to a non-default tab in Debug, modifying/saving, keeps workspace=debug and tab= in URL.
  await page.getByRole('tab', { name: 'Runtime settings', exact: true }).click()
  await expect(page).toHaveURL(/workspace=debug/)
  await expect(page).toHaveURL(/tab=runtime-settings/)
  const debugSaved = mutation(page, 'PUT', `/api/v1/scripts/${scriptId}`)
  await page.getByLabel('Script name', { exact: true }).fill('Routing_Back_Reload_Script_Edited')
  await page.getByRole('button', { name: 'Save script', exact: true }).click()
  await json(await debugSaved)
  await expect(page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Debug', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await expect(page).toHaveURL(/workspace=debug/)
  await expect(page).toHaveURL(/tab=runtime-settings/)

  // Reloading without explicit &tab= restores the last active localStorage tab after async hydration.
  await page.goto('about:blank')
  await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&workspace=debug&${scopeQuery(workspace)}`)
  await expect(page.getByRole('tab', { name: 'Runtime settings', exact: true })).toHaveAttribute('aria-selected', 'true', { timeout: 15_000 })

  // Explicit workspace=author overrides remembered debug localStorage mode without double-fetch stripping.
  await page.goto('about:blank')
  await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&workspace=author&${scopeQuery(workspace)}`)
  await expect(page.getByRole('group', { name: 'Script workspace' }).getByRole('button', { name: 'Author', exact: true })).toHaveAttribute('aria-pressed', 'true', { timeout: 15_000 })
  await expect(page).toHaveURL(/workspace=author/)

  // Explicit tab= opens the requested center tab (including conditional imported-metadata) and subsequent tab switches update the URL.
  await page.goto('about:blank')
  await page.goto(`/#/scripts?mode=edit&scriptId=${importedScriptId}&tab=imported-metadata&${scopeQuery(workspace)}`)
  await expect(page.getByRole('tab', { name: 'Source Mapping', exact: true })).toHaveAttribute('aria-selected', 'true', { timeout: 15_000 })
  await expect(page).toHaveURL(/tab=imported-metadata/)

  await page.goto('about:blank')
  await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&tab=runtime-settings&${scopeQuery(workspace)}`)
  await expect(page.getByRole('tab', { name: 'Runtime settings', exact: true })).toHaveAttribute('aria-selected', 'true', { timeout: 15_000 })
  await expect(page).toHaveURL(/tab=runtime-settings/)
  await page.getByRole('tab', { name: 'DSL', exact: true }).click()
  await expect(page).toHaveURL(/tab=source/)
  await page.goto(`/#/scripts?mode=edit&scriptId=${scriptId}&workspace=debug&tab=debug-summary&${scopeQuery(workspace)}`)
  await expect(page.getByRole('tab', { name: 'Summary', exact: true })).toHaveAttribute('aria-selected', 'true', { timeout: 15_000 })
  await page.goBack()
  await expect(page).toHaveURL(/tab=source/)
  await expect(page.getByRole('tab', { name: 'DSL', exact: true })).toHaveAttribute('aria-selected', 'true', { timeout: 15_000 })

  await page.goto(`/#/scripts?mode=create&${scopeQuery(workspace)}`)
  await page.getByRole('button', { name: /API Visual Editor/ }).click()
  await expect(page).toHaveURL(/mode=draft/)
  await expect(page.getByRole('tab', { name: 'Action editor', exact: true })).toBeVisible({ timeout: 15_000 })

  await page.goto(`/#/scripts?mode=import&launcher=bogus-launcher&${scopeQuery(workspace)}`)
  await expect(page.getByRole('heading', { name: 'Import from source' })).toBeVisible({ timeout: 15_000 })
  await expect(page).toHaveURL(/mode=create/)
  await expect(page).toHaveURL(/workflow=source/)
})
