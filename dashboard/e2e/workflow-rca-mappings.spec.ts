import { test, expect, seedScript, json, idOf, login } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'
import { rcaTestMappingCandidates, rcaTestResponse } from '../src/components/rca/rcaTestFixture'
import type { RcaMappingDecision, RcaMetricKindDecision } from '../src/types/rca'

// The project, the run and the mapping decisions are real. The run's archive,
// its analyses and the candidates are served from fixtures that answer from
// the decisions the controller holds: that an approval does raise the
// engine's confidence is checked against a real archive in Go
// (TestRCAMappingCandidatesLeadToTheDecisionThatHelpsMost).
test('approving a mapping leads to a new analysis of the run, whose confidence the page shows', async ({ page }, testInfo) => {
  test.setTimeout(90000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const project = `project_id=${encodeURIComponent(workspace.projectId)}`
  const settingsPath = `/api/v1/projects/${workspace.projectId}/analysis-settings`
  await json(await request.put(settingsPath, { data: { expected_revision: 0, root_cause: { enabled: true, present: true, auto_analyze: false, auto_enrich: false }, business_keys: { enabled: false } } }))
  const scriptId = await seedScript(request, workspace)
  const runId = idOf(await json(await request.post('/api/v1/tests', { data: { project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId, name: 'Checkout soak', duration: '10m', groups: [{ name: 'checkout', script_id: scriptId, vusers: 20 }] } })))

  const mappingsPath = '/api/v1/analysis/rca-mappings'
  const decisions = async () => await (await request.get(`${mappingsPath}?${project}`)).json() as RcaMappingDecision[]
  const about = (rows: RcaMappingDecision[], entity: string) => rows.filter(d => d.definition.dependency === 'http:cart.shop.local' && d.definition.entity_id === entity)

  let requested: unknown
  const offered = rcaTestMappingCandidates(runId)
  await page.route('**/api/v1/analysis/rca-mapping-candidates**', async route => {
    const decided = await decisions()
    const approved = new Set(decided.filter(d => d.definition.decision === 'approved').map(d => d.definition.dependency))
    // The controller names the run once a decision is newer than its analysis.
    const outdated = decided.length > 0 && !requested ? [{ ...offered.candidates[0].runs[0], impact: undefined, dependencies: ['http:cart.shop.local'] }] : []
    await route.fulfill({ json: { ...offered, outdated, candidates: offered.candidates.filter(c => !approved.has(c.dependency)
      && !decided.some(d => d.definition.dependency === c.dependency && (d.definition.entity_id || '') === (c.entity_id || '') && (d.definition.node_id || '') === (c.node_id || ''))) } })
  })
  const analysis = (approved: boolean, id: string, revision: number) => {
    const response = rcaTestResponse({ analysis_id: id, revision })
    const hypothesis = response.assessment!.hypotheses.find(h => h.id === 'hypothesis-gc')!
    if (approved) {
      hypothesis.confidence = 'medium'
      hypothesis.confidence_reasons = ['the evidence is connected to the symptom through the run\'s graph']
    } else {
      hypothesis.mapping_opportunity_ids = ['mapping-cart']
      response.assessment!.mapping_opportunities = [{ ...offered.candidates[0], impact: offered.candidates[0].runs[0].impact }]
    }
    return response
  }
  let usedApproval = false
  const base = `/api/v1/tests/${runId}`
  await page.route('**/api/v1/tests**', async route => {
    const path = new URL(route.request().url()).pathname; const method = route.request().method()
    if (path === base && method === 'GET') {
      const response = await route.fetch(); const payload = await response.json()
      return route.fulfill({ response, json: { ...payload, status: 'COMPLETE', started_at: '2026-10-05T12:00:00Z', ended_at: '2026-10-05T12:10:00Z',
        archive: { test_id: runId, schema_version: '1', archive_path: '/archive', manifest_path: '/archive/manifest.json', transaction_count: 12000, resource_sample_count: 0, interval_summary_count: 0, created_at: '2026-10-05T12:10:00Z', completed_at: '2026-10-05T12:10:01Z' } } })
    }
    if (path === `${base}/archive/report`) return route.fulfill({ json: { manifest: { test_id: runId, test_name: 'Checkout soak', status: 'COMPLETE' }, overview: { transactions: 12000 }, by_action: {}, error_patterns: [] } })
    if (path === `${base}/archive/summaries`) return route.fulfill({ json: { summaries: [], total: 0 } })
    if (path === `${base}/archive/resources`) return route.fulfill({ json: { samples: [], total: 0 } })
    if (path === `${base}/archive/transactions`) return route.fulfill({ json: { transactions: [], total: 0 } })
    if (path === `${base}/archive/analysis`) return route.fulfill({ status: 404, json: { error: 'no analysis' } })
    if (path === `${base}/archive/exemplars`) return route.fulfill({ json: { exemplars: [], total: 0 } })
    if (path === `${base}/archive/root-cause/analyses` && method === 'POST') {
      requested = route.request().postDataJSON()
      // An analysis freezes the decisions in force when it is asked for.
      usedApproval = about(await decisions(), 'SERVICE-1').some(d => d.definition.decision === 'approved')
      return route.fulfill({ status: 202, json: { analysis_id: 'rca-2', revision: 3, state: 'queued', presented: true, analysis_enabled: true } })
    }
    if (path === `${base}/archive/root-cause/analyses/rca-2`) return route.fulfill({ json: analysis(usedApproval, 'rca-2', 3) })
    if (path === `${base}/archive/root-cause/v2` || path === `${base}/archive/root-cause/analyses/rca-1`) return route.fulfill({ json: analysis(false, 'rca-1', 2) })
    return route.continue()
  })

  // The hypothesis names the mapping that would help it and leads to it.
  await page.goto(`/#/report/${runId}?section=diagnostics&analysis=rca-1&${scopeQuery(workspace)}`)
  const panel = page.getByRole('region', { name: 'Root cause', exact: true })
  const hypothesis = panel.getByRole('listitem', { name: 'Hypothesis 2: Garbage collection' })
  await expect(hypothesis).toContainText('Low confidence')
  await expect(hypothesis).toContainText('approving that would raise Garbage collection from low to medium confidence')
  const target = 'http:cart.shop.local is cart-service (service, Dynatrace)'
  await hypothesis.getByRole('button', { name: `Review mapping: ${target}`, exact: true }).click()
  const undecided = panel.getByRole('region', { name: 'Undecided mappings', exact: true })
  const cart = undecided.getByRole('listitem', { name: target, exact: true }).first()
  await expect(cart).toBeFocused()
  await expect(undecided).toContainText('Its name matches more than one component.')

  // Rejected first, then approved by somebody else while this page still
  // shows the rejection: the page's own change is refused, not merged.
  await cart.getByRole('button', { name: `Reject: ${target}`, exact: true }).click()
  const decided = panel.getByRole('region', { name: 'Mapping decisions', exact: true })
  const row = decided.getByRole('row').filter({ hasText: 'cart-service' })
  await expect(row).toContainText('Rejected')
  const [rejection] = about(await decisions(), 'SERVICE-1')
  expect(rejection.revision).toBe(1)
  await json(await request.put(`${mappingsPath}/${rejection.id}?${project}`, { data: { name: rejection.name, revision: 1, definition: rejection.definition } }))
  const approve = row.getByRole('button', { name: 'Approve: http:cart.shop.local is cart-service (Dynatrace)', exact: true })
  await approve.click()
  await expect(panel.getByText('The decision changed since it was loaded', { exact: true })).toBeVisible()
  expect(about(await decisions(), 'SERVICE-1')[0].definition.decision).toBe('rejected')
  // The page now shows the current revision, so approving revises it; the
  // pair still has one decision.
  await expect(row.getByRole('cell', { name: '2', exact: true })).toBeVisible()
  await approve.click()
  await expect(row).toContainText('Approved')
  const after = about(await decisions(), 'SERVICE-1')
  expect(after.map(d => [d.id, d.revision, d.definition.decision])).toEqual([[rejection.id, 3, 'approved']])
  await expect(undecided).not.toContainText('http:cart.shop.local')
  const viewport = page.viewportSize()
  await page.setViewportSize({ width: 1280, height: 2600 })
  await panel.screenshot({ path: testInfo.outputPath('rca-mappings.png') })
  if (viewport) await page.setViewportSize(viewport)

  // The run is offered again; its new analysis has the higher confidence.
  await panel.getByRole('button', { name: 'Analyze Checkout soak again', exact: true }).click()
  await panel.getByRole('link', { name: 'Open analysis of Checkout soak', exact: true }).click()
  await expect(page).toHaveURL(/analysis=rca-2/)
  expect(requested).toEqual({ baseline_test_id: 'run-0' })
  await expect(hypothesis).toContainText('Medium confidence')
  await expect(hypothesis.getByRole('list', { name: 'Undecided mappings' })).toHaveCount(0)

  // Settings lists the same project's mappings.
  if (process.env.APEXLOAD_E2E_PROFILE !== 'local-auth') {
    await page.goto(`/#/settings?setting=rca-mappings&${scopeQuery(workspace)}`)
    const settings = page.getByRole('region', { name: 'Undecided mappings', exact: true })
    await expect(settings).toContainText('http:pay.shop.local')
    await expect(page.getByRole('region', { name: 'Mapping decisions', exact: true })).toContainText('cart-service')
  }
})

// Everything here is the controller's own: what it saves, refuses and lists.
test('what a metric measures is decided, corrected against somebody else\'s change and deleted in Settings', async ({ page }) => {
  test.setTimeout(90000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const project = `project_id=${encodeURIComponent(workspace.projectId)}`
  const kindsPath = '/api/v1/analysis/rca-metric-kinds'
  const decisions = async () => (await json(await request.get(`${kindsPath}?${project}`)) as unknown as RcaMetricKindDecision[] | null || []).filter(d => !d.deleted)

  // Decisions belong to root-cause analysis: a project without it has none.
  await page.goto(`/#/settings?setting=rca-mappings&${scopeQuery(workspace)}`)
  // A session that signed in before the workspace existed reloads its
  // project list.
  await page.reload()
  const screen = page.getByRole('tabpanel', { name: 'Root-cause mappings' })
  await expect(screen.getByText('Root-cause analyses are off')).toHaveCount(2)
  await expect(screen.getByRole('form', { name: 'Decide what a metric measures' })).toHaveCount(0)
  await json(await request.put(`/api/v1/projects/${workspace.projectId}/analysis-settings`, { data: { expected_revision: 0, root_cause: { enabled: true, present: true, auto_analyze: false, auto_enrich: false }, business_keys: { enabled: false } } }))
  await page.reload()

  await expect(screen).toContainText('No metric has been decided.')
  const form = screen.getByRole('form', { name: 'Decide what a metric measures', exact: true })
  await form.getByLabel('Source ID').fill('prom')
  await form.getByLabel('Metric (for Prometheus, the query\'s metric name)').fill('shop_queue')
  await form.getByLabel('Measures').selectOption({ label: 'CPU' })
  await expect(form.getByLabel('Worsens').locator('option').first()).toHaveText('As usual for it (higher is worse)')
  await form.getByLabel('Limit it cannot pass (optional)').fill('80')
  await expect(form.getByText('The limit is not used if the metric is reported in another unit than this.')).toBeVisible()
  await form.getByLabel('Unit (optional)').fill('%')
  await form.getByRole('button', { name: 'Save decision', exact: true }).click()
  await expect(screen.getByText('Decision saved', { exact: true })).toBeVisible()
  await expect(screen).toContainText('the limit only if the metric is reported in % or without a unit')
  const row = screen.getByRole('table', { name: 'Metric decisions', exact: true }).getByRole('row').filter({ hasText: 'shop_queue' })
  await expect(row.getByRole('cell')).toHaveText(['prom', 'shop_queue', 'CPU', 'Higher is worse', '80 %', '1', /Change/])
  const [first] = await decisions()
  expect(first.definition).toMatchObject({ source_id: 'prom', metric: 'shop_queue', kind: 'cpu', bound: 80, unit: '%' })

  // Somebody else decides otherwise while this page shows revision 1: the
  // page's own change is refused and kept, then saved over what is there now.
  await row.getByRole('button', { name: 'Change what shop_queue of prom measures', exact: true }).click()
  const change = screen.getByRole('form', { name: 'Change a metric decision', exact: true })
  await expect(change.getByLabel('Source ID')).not.toBeEditable()
  await json(await request.put(`${kindsPath}/${first.id}?${project}`, { data: { name: first.name, revision: 1, definition: { source_id: 'prom', metric: 'shop_queue', kind: 'memory' } } }))
  await change.getByLabel('Measures').selectOption({ label: 'Garbage collection' })
  await change.getByLabel('Limit it cannot pass (optional)').fill('')
  await change.getByRole('button', { name: 'Save decision', exact: true }).click()
  await expect(screen.getByText('The decision changed since it was loaded', { exact: true })).toBeVisible()
  await expect(screen).toContainText('shop_queue of prom: it is now Memory. Your change was not saved')
  await expect(row).toContainText('Memory')
  expect((await decisions())[0].definition.kind).toBe('memory')
  await expect(form.getByLabel('Measures')).toHaveValue('gc')
  await expect(form).toContainText('This metric has a decision, which saving replaces.')
  await form.getByRole('button', { name: 'Save decision', exact: true }).click()
  await expect(screen.getByText('Decision changed', { exact: true })).toBeVisible()
  await expect(row.getByRole('cell')).toHaveText(['prom', 'shop_queue', 'Garbage collection', 'Higher is worse', '—', '3', /Change/])
  expect((await decisions()).map(d => [d.id, d.revision, d.definition.kind])).toEqual([[first.id, 3, 'gc']])

  // Deleting asks first, and leaves nothing decided.
  const remove = row.getByRole('button', { name: 'Delete the decision about shop_queue of prom', exact: true })
  const confirm = page.getByRole('alertdialog', { name: 'Delete metric decision' })
  await remove.click()
  await confirm.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(row).toBeVisible()
  await remove.click()
  await confirm.getByRole('button', { name: 'Delete decision', exact: true }).click()
  await expect(screen.getByText('Decision deleted', { exact: true })).toBeVisible()
  await expect(screen).toContainText('No metric has been decided.')
  expect(await decisions()).toEqual([])
})
