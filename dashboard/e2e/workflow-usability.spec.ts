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
  await page.getByRole('tab',{name:'Execution',exact:true}).click()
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
  await page.getByRole('button',{name:'Back to scenario draft'}).click()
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
