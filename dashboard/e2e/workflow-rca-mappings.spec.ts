import { test, expect, seedScript, json, idOf, login } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'
import { rcaTestMappingCandidates, rcaTestResponse } from '../src/components/rca/rcaTestFixture'
import type { RcaMappingDecision } from '../src/types/rca'

// The project, the run and the mapping decisions are real. The run's archive,
// its analyses and the candidates are served from fixtures that answer from
// the decisions the controller holds: that an approval does raise the
// engine's confidence is checked against a real archive in Go
// (TestRCAMappingCandidatesLeadToTheDecisionThatHelpsMost).
test('an approved mapping raises a hypothesis\'s confidence once its run is analyzed again', async ({ page }, testInfo) => {
  test.setTimeout(90000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const project = `project_id=${encodeURIComponent(workspace.projectId)}`
  const settingsPath = `/api/v1/projects/${workspace.projectId}/analysis-settings`
  await json(await request.put(settingsPath, { data: { expected_revision: 0, root_cause: { enabled: true, present: true, auto_analyze: false, auto_enrich: false, narrate: false }, business_keys: { enabled: false } } }))
  const scriptId = await seedScript(request, workspace)
  const runId = idOf(await json(await request.post('/api/v1/tests', { data: { project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId, name: 'Checkout soak', duration: '10m', groups: [{ name: 'checkout', script_id: scriptId, vusers: 20 }] } })))

  const mappingsPath = '/api/v1/analysis/rca-mappings'
  const decisions = async () => await (await request.get(`${mappingsPath}?${project}`)).json() as RcaMappingDecision[]
  const about = (rows: RcaMappingDecision[], entity: string) => rows.filter(d => d.definition.dependency === 'http:cart.shop.local' && d.definition.entity_id === entity)

  const offered = rcaTestMappingCandidates(runId)
  await page.route('**/api/v1/analysis/rca-mapping-candidates**', async route => {
    const decided = await decisions()
    const approved = new Set(decided.filter(d => d.definition.decision === 'approved').map(d => d.definition.dependency))
    await route.fulfill({ json: { ...offered, candidates: offered.candidates.filter(c => !approved.has(c.dependency)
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
  let requested: unknown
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
