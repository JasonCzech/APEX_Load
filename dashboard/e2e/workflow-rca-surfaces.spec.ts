import { test, expect, seedScript, json, idOf, login } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'
import { pageClock, pageLocalTimestamp } from './support/dates'
import { rcaTestReportView, rcaTestResponse, rcaTestSummary } from '../src/components/rca/rcaTestFixture'

// A project administrator turns root-cause analysis on against the real
// controller. The run is real and authorized; its archive and analyses are
// served from fixtures, as in the investigation spec, so the Summary can be
// watched while an automatic analysis completes.
test('root cause is turned on in Settings and follows a run from Summary to Diagnostics and Performance', async ({ page }, testInfo) => {
  test.setTimeout(120000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const scriptId = await seedScript(request, workspace)
  const runId = idOf(await json(await request.post('/api/v1/tests', { data: { project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId, name: 'Checkout soak', duration: '10m', groups: [{ name: 'checkout', script_id: scriptId, vusers: 20 }] } })))

  // Settings › Workspaces › Project analysis saves against the revision it read.
  await page.goto(`/#/settings?setting=analysis&${scopeQuery(workspace)}`)
  // A session that signed in before the workspace existed reloads its
  // project list.
  await page.reload()
  const settings = page.locator('.project-analysis-settings')
  await expect(settings).toContainText('Not changed yet')
  await expect(settings.getByLabel('Analyze every archived run automatically')).toBeDisabled()
  await settings.getByLabel('Compute root-cause analyses').check()
  await settings.getByLabel('Show root cause in summaries and reports').check()
  await settings.getByLabel('Analyze every archived run automatically').check()
  await settings.getByRole('button', { name: 'Save analysis settings', exact: true }).click()
  await expect(settings.getByRole('status')).toHaveText('Saved as revision 1.')
  const saved = await json(await request.get(`/api/v1/projects/${workspace.projectId}/analysis-settings`)) as { effective: { root_cause: Record<string, boolean> }; settings: { revision: number } }
  expect(saved.settings.revision).toBe(1)
  expect(saved.effective.root_cause).toEqual({ enabled: true, present: true, auto_analyze: true, auto_enrich: false })
  await settings.screenshot({ path: testInfo.outputPath('project-analysis-settings.png') })

  const start = Date.parse('2026-10-05T12:00:00Z')
  const summaries = Array.from({ length: 60 }, (_, i) => {
    const at = start + (i + 1) * 10_000
    const slow = at >= Date.parse('2026-10-05T12:03:20Z')
    return { timestamp: new Date(at).toISOString(), test_id: runId, test_name: 'Checkout soak', active_vusers: at < Date.parse('2026-10-05T12:02:00Z') ? 10 : 20, tps: 20, avg_response_ms: slow ? 900 : 300, error_pct: slow ? 1 : 0, total_transactions: 200, total_errors: slow ? 2 : 0, p50_ms: slow ? 800 : 250, p90_ms: slow ? 2500 : 400, p95_ms: slow ? 3100 : 450, p99_ms: slow ? 3900 : 600 }
  })
  // The automatic analysis is running when the report loads and completes
  // on the summary's second poll.
  let completed = false
  let polls = 0
  const running = { analysis_id: 'rca-1', revision: 2, state: 'running', origin: 'automatic', created_at: '2026-10-05T12:10:02Z', presented: true, analysis_enabled: true, auto_analyze: true }
  await page.route('**/api/v1/tests**', async route => {
    const url = new URL(route.request().url()); const path = url.pathname; const method = route.request().method()
    const base = `/api/v1/tests/${runId}`
    if (path === base && method === 'GET') {
      const response = await route.fetch(); const payload = await response.json()
      return route.fulfill({ response, json: { ...payload, status: 'COMPLETE', created_at: '2026-10-05T11:59:00Z', started_at: '2026-10-05T12:00:00Z', ended_at: '2026-10-05T12:10:00Z',
        archive: { test_id: runId, schema_version: '1', archive_path: '/archive', manifest_path: '/archive/manifest.json', transaction_count: 12000, resource_sample_count: 0, interval_summary_count: summaries.length, created_at: '2026-10-05T12:10:00Z', completed_at: '2026-10-05T12:10:01Z' } } })
    }
    if (path === `${base}/archive/report`) return route.fulfill({ json: {
      manifest: { test_id: runId, test_name: 'Checkout soak', status: 'COMPLETE', termination_reason: 'duration_reached', completed_at: '2026-10-05T12:10:00Z', provenance: { total_vusers: 20, duration: '10m', started_at: '2026-10-05T12:00:00Z', goal_config: { p95_latency_ms: 800 } } },
      overview: { transactions: 12000, peak_active_vusers: 20 }, metric_populations: { transaction: { transactions: 12000, errors: 70, avg_response_ms: 600, p95_ms: 3100 } },
      by_action: {}, by_transaction: { Checkout: { transactions: 12000, errors: 70, error_pct: 0.58, avg_response_ms: 600, min_response_ms: 90, max_response_ms: 5200, p95_ms: 3100 } },
      error_patterns: [{ signature: 'checkout-503', sample: 'HTTP 503 from /cart/checkout', count: 70, first_seen: '2026-10-05T12:03:40Z', latest_seen: '2026-10-05T12:05:50Z', actions: ['Checkout'] }],
      completeness: { score_pct: 100 }, verdict: { status: 'fail' },
      validity: { rules_version: 'validity.v1', verdict: 'suspect', reasons: ['generator_cpu'], windows: [], limitations: [] },
      root_cause_view: rcaTestReportView(),
      root_cause_summary: rcaTestSummary({ state: 'running', analysis_id: undefined, revision: undefined, outcome: undefined, top_hypothesis: undefined, origin: undefined, auto_analyze: true,
        latest: { analysis_id: 'rca-1', revision: 2, state: 'running', origin: 'automatic', created_at: '2026-10-05T12:10:02Z' } }),
    } })
    if (path === `${base}/archive/summaries`) return route.fulfill({ json: { summaries, total: summaries.length } })
    if (path === `${base}/archive/resources`) return route.fulfill({ json: { samples: [], total: 0 } })
    if (path === `${base}/archive/transactions`) return route.fulfill({ json: { transactions: [], total: 0 } })
    if (path === `${base}/archive/analysis`) return route.fulfill({ status: 404, json: { error: 'no analysis' } })
    if (path === `${base}/archive/root-cause/v2`) return route.fulfill({ json: completed ? rcaTestResponse({ origin: 'automatic', analysis_id: 'rca-1' }) : { state: 'none', presented: true, analysis_enabled: true, auto_analyze: true } })
    if (path === `${base}/archive/root-cause/analyses/rca-1`) {
      polls++
      if (polls < 2) return route.fulfill({ json: running })
      completed = true
      return route.fulfill({ json: rcaTestResponse({ origin: 'automatic' }) })
    }
    if (path === `${base}/archive/root-cause/links`) return route.fulfill({ json: { links: [] } })
    if (path === `${base}/archive/exemplars`) return route.fulfill({ json: { exemplars: [], total: 0 } })
    if (path === `${base}/archive/latency-distribution`) return route.fulfill({ json: {
      population: 'transaction',
      count: 1008,
      errors: 10,
      over_sla_count: 108,
      intervals: 10,
      quality: 'sketch',
      histogram: {
        edges_ms: [100, 200, 400, 800, 1600, 3200],
        counts: [100, 450, 350, 100, 8],
        series: [
          { name: 'Checkout', group: 'checkout', count: 653, over_sla_count: 83, p50_ms: 260, p95_ms: 640, p99_ms: 980, counts: [40, 290, 240, 80, 3] },
          { name: 'Login_POST_https_csi_perf_t3_test_att_com_38443_Services_InquireDispatchWorkOrderList', group: 'auth', count: 355, over_sla_count: 25, p50_ms: 480, p95_ms: 1180, p99_ms: 1520, counts: [60, 160, 110, 20, 5] },
        ],
      },
      percentile_curve: [
        { p: 50, ms: 340 },
        { p: 90, ms: 720 },
        { p: 95, ms: 920 },
        { p: 99, ms: 1320 },
      ],
    } })
    return route.continue()
  })

  // Summary: the run's validity, the running analysis, then its verdict
  // without a reload.
  await page.goto(`/#/report/${runId}?${scopeQuery(workspace)}`)
  const outcome = page.getByRole('region', { name: 'Run outcome', exact: true })
  await expect(outcome).toContainText('Analysis running')
  const confidence = page.locator('details.run-report-confidence')
  await expect(confidence.locator('summary')).toContainText('Confidence: Review — 100% evidence')
  await confidence.locator('summary').click()
  await expect(confidence.getByRole('group', { name: 'What qualifies these results' })).toContainText('Suspect run: A load generator held high CPU.')
  await page.keyboard.press('Escape')
  await expect(outcome).toContainText('#1 Resource pressure (medium confidence)', { timeout: 30000 })
  await outcome.screenshot({ path: testInfo.outputPath('run-outcome-root-cause.png') })

  // Where time goes without a hypothesis: the analysis's facts and the run's
  // largest changes on its timeline.
  await page.getByRole('tab', { name: 'Where time goes', exact: true }).click()
  const panel = page.getByRole('region', { name: 'Root cause', exact: true })
  await expect(panel.locator('.rca-facts')).toContainText('Automatic · revision 2')
  const changes = panel.getByRole('region', { name: 'Largest changes', exact: true })
  await expect(changes).toContainText('Change: Checkout · p95 latency rose +300 ms')
  await expect(changes.locator('.recharts-surface').first()).toBeVisible()
  // The error pattern, under Errors, names the hypothesis it overlaps.
  await page.getByRole('tab', { name: /^Errors/ }).click()
  await expect(page.getByRole('button', { name: 'Explained by #1 Resource pressure', exact: true })).toBeVisible()

  // Performance marks the analysis on the timeline; a mark opens its
  // hypothesis.
  await page.getByRole('tab', { name: 'Performance', exact: true }).click()
  const filtersRail = page.getByTestId('run-report-right-rail')
  if (!(await filtersRail.isVisible())) {
    await page.locator('.settings-right-rail-restore').click()
  }
  await expect(filtersRail).toBeVisible()
  const filtersTab = filtersRail.getByRole('tab', { name: /^Filters/ })
  if ((await filtersTab.getAttribute('aria-selected')) !== 'true') {
    await filtersTab.click()
  }
  await filtersRail.getByLabel('Start time', { exact: true }).fill('1m')
  await filtersRail.getByLabel('End time', { exact: true }).fill('2m')
  await filtersRail.getByRole('button', { name: 'Apply time range', exact: true }).click()
  await expect(filtersRail.getByRole('slider', { name: 'Window start', exact: true })).toHaveValue('5')
  await expect(filtersRail.getByRole('slider', { name: 'Window end', exact: true })).toHaveValue('11')
  await expect(filtersRail.getByLabel('Start time', { exact: true })).toHaveValue('60s')
  await expect(filtersRail.getByLabel('End time', { exact: true })).toHaveValue('120s')
  await filtersRail.getByRole('slider', { name: 'Window end', exact: true }).press('ArrowRight')
  await expect(filtersRail.getByLabel('End time', { exact: true })).toHaveValue('130s')
  await filtersRail.getByLabel('Start time', { exact: true }).fill('0s')
  await filtersRail.getByRole('button', { name: 'Apply time range', exact: true }).click()
  await expect(filtersRail.getByRole('slider', { name: 'Window start', exact: true })).toHaveValue('0')
  await expect(filtersRail.getByLabel('Start time', { exact: true })).toHaveValue('10s')
  // Clock time is the browser's local time; an ISO timestamp names the same
  // instants wherever the suite runs.
  await filtersRail.getByRole('group', { name: 'Time format', exact: true }).getByRole('button', { name: 'Clock', exact: true }).click()
  await filtersRail.getByLabel('Start time', { exact: true }).fill('2026-10-05T12:03:00Z')
  await filtersRail.getByLabel('End time', { exact: true }).fill('2026-10-05T12:04:00Z')
  await filtersRail.getByRole('button', { name: 'Apply time range', exact: true }).click()
  await expect(filtersRail.getByRole('slider', { name: 'Window start', exact: true })).toHaveValue('17')
  await expect(filtersRail.getByRole('slider', { name: 'Window end', exact: true })).toHaveValue('23')
  await filtersRail.getByRole('button', { name: 'Reset', exact: true }).first().click()
  await expect(filtersRail.getByLabel('Start time', { exact: true })).toHaveValue(await pageLocalTimestamp(page, '2026-10-05T12:00:10.000Z'))
  await expect(filtersRail.getByLabel('End time', { exact: true })).toHaveValue(await pageLocalTimestamp(page, '2026-10-05T12:10:00.000Z'))
  await filtersRail.getByLabel('Start time', { exact: true }).focus()
  await page.keyboard.press('Escape')

  // Histogram bars use distinct colors per transaction/group, clicking one brings it to front and dims the others, and tooltip stays within borders.
  const secondSeriesName = 'Login_POST_https_csi_perf_t3_test_att_com_38443_Services_InquireDispatchWorkOrderList'
  const latencyRegion = page.getByRole('figure', { name: /^Latency distribution/ })
  const checkoutBar = latencyRegion.locator('rect[data-bin="1"][data-series="Checkout"]')
  const loginBar = latencyRegion.locator(`rect[data-bin="1"][data-series="${secondSeriesName}"]`)
  const checkoutTailBar = latencyRegion.locator('rect[data-bin="4"][data-series="Checkout"]')
  await expect(checkoutBar).toBeVisible()
  await expect(loginBar).toBeVisible()
  await expect(checkoutTailBar).toBeVisible()
  await expect(latencyRegion.getByRole('button', { name: 'P95 920 ms' })).toBeVisible()
  await expect(latencyRegion.getByRole('button', { name: 'Over SLA 108 (10.7%)' })).toBeVisible()
  const checkoutFill = await checkoutBar.evaluate(el => getComputedStyle(el).fill)
  const loginFill = await loginBar.evaluate(el => getComputedStyle(el).fill)
  expect(checkoutFill).not.toBe(loginFill)
  await checkoutBar.scrollIntoViewIfNeeded()
  const checkoutBox = await checkoutBar.boundingBox()
  expect(checkoutBox).not.toBeNull()
  await page.mouse.click(checkoutBox!.x + checkoutBox!.width / 2, checkoutBox!.y + Math.min(8, checkoutBox!.height / 4))
  await expect(checkoutBar).toHaveAttribute('data-selected', 'true')
  await expect(checkoutTailBar).toHaveAttribute('data-selected', 'true')
  await expect(loginBar).toHaveAttribute('data-dimmed', 'true')
  await expect(latencyRegion.getByTestId('latency-histogram-selection')).toContainText('Checkout')
  await expect(latencyRegion.locator('.rr-latency-summary')).toContainText('653 samples')
  await expect(latencyRegion.getByRole('button', { name: 'Over SLA 83 (12.7%)' })).toBeVisible()
  await expect(latencyRegion.getByRole('button', { name: 'Over SLA 108 (10.7%)' })).toHaveCount(0)
  await expect(latencyRegion.getByRole('button', { name: 'P50 260 ms' })).toBeVisible()
  await expect(latencyRegion.getByRole('button', { name: 'P95 640 ms' })).toBeVisible()
  await expect(latencyRegion.getByRole('button', { name: 'P99 980 ms' })).toBeVisible()
  await expect(latencyRegion.getByRole('button', { name: 'P95 920 ms' })).toHaveCount(0)

  // All overlaid bars extend to the X-axis baseline (y+height === 176), and selected Checkout rects appear strictly after all dimmed rects (including bin 0 where Checkout=40 < SecondSeries=60).
  const zOrderOk = await latencyRegion.evaluate(() => {
    const rects = Array.from(document.querySelectorAll('g.rr-latency-bars rect.rr-latency-bar'))
    const baselineOk = rects.length > 0 && rects.every(el => Math.abs(Number(el.getAttribute('y')) + Number(el.getAttribute('height')) - 176) < 0.5)
    const lastDimmed = rects.reduce((acc, el, i) => (el.getAttribute('data-dimmed') === 'true' ? i : acc), -1)
    const firstSelected = rects.findIndex(el => el.getAttribute('data-selected') === 'true')
    return baselineOk && lastDimmed >= 0 && firstSelected > lastDimmed
  })
  expect(zOrderOk).toBe(true)

  // Hovering renders tooltip whose contents fit strictly inside the tooltip borders without horizontal overflow.
  await page.mouse.move(checkoutBox!.x + checkoutBox!.width / 2, checkoutBox!.y + checkoutBox!.height / 2)
  const tooltip = latencyRegion.getByTestId('latency-histogram-tooltip')
  await expect(tooltip).toBeVisible()
  const tooltipFits = await tooltip.evaluate(el => {
    const tipRect = el.getBoundingClientRect()
    const rows = Array.from(el.querySelectorAll('.rr-latency-tooltip-row'))
    const rowsFit = rows.every(row => {
      const r = row.getBoundingClientRect()
      return r.left >= tipRect.left - 0.5 && r.right <= tipRect.right + 0.5 && r.top >= tipRect.top - 0.5 && r.bottom <= tipRect.bottom + 0.5
    })
    return {
      overflow: el.scrollWidth > el.clientWidth + 1,
      rowsFit,
      scrollWidth: el.scrollWidth,
      clientWidth: el.clientWidth,
    }
  })
  expect(tooltipFits.overflow).toBe(false)
  expect(tooltipFits.rowsFit).toBe(true)

  await latencyRegion.getByRole('button', { name: 'Clear selection', exact: true }).click()
  await expect(loginBar).not.toHaveAttribute('data-dimmed', 'true')
  await expect(latencyRegion.getByRole('button', { name: 'P95 920 ms' })).toBeVisible()
  await expect(latencyRegion.getByRole('button', { name: 'Over SLA 108 (10.7%)' })).toBeVisible()

  const markers = page.getByRole('list', { name: 'Root-cause markers', exact: true })
  await expect(markers).toContainText(`Symptom: Checkout · p95 latency +300 ms at ${await pageClock(page, '2026-10-05T12:03:20Z')} (#1 Resource pressure)`)
  await markers.screenshot({ path: testInfo.outputPath('performance-root-cause-markers.png') })
  await markers.getByRole('button', { name: /^Symptom: Checkout/ }).click()
  await expect(page).toHaveURL(/section=time/)
  await expect(page).toHaveURL(/hypothesis=hypothesis-cpu/)
  await expect(panel.getByRole('region', { name: 'Investigation: Resource pressure' })).toBeVisible()
})

// The connections and their templates are the controller's own; nothing asks
// Dynatrace or Elasticsearch.
test('a project administrator says how reports open a connection\'s product', async ({ page }) => {
  test.setTimeout(90000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const monitoring = `/api/v1/projects/${workspace.projectId}/monitoring`
  const dynatrace = idOf(await json(await request.post(`${monitoring}/dynatrace-connections`, { data: { name: 'Shop SaaS', enabled: false, environment_url: 'https://shop.live.dynatrace.com' } })))
  const elastic = idOf(await json(await request.post(`${monitoring}/elk-connections`, { data: { name: 'Shop logs', enabled: false, endpoint: 'https://search.shop.example.com', auth_type: 'api_key' } })))
  const links = `${monitoring}/connection-links/dynatrace/${dynatrace}`
  const saved = async () => await json(await request.get(links)) as { revision: number; settings: Record<string, string> }

  await page.goto(`/#/settings?setting=dynatrace-capture&${scopeQuery(workspace)}`)
  // A session that signed in before the workspace existed reloads its
  // project list.
  await page.reload()
  const card = page.getByLabel('Dynatrace connections', { exact: true })
  await card.getByText('Link templates of Shop SaaS').click()
  const form = card.getByRole('group', { name: 'Link templates of Shop SaaS', exact: true })
  const save = form.getByRole('button', { name: 'Save link templates', exact: true })
  const trace = form.getByLabel('Trace link'); const window = form.getByLabel('Time window link'); const entity = form.getByLabel('Entity link (optional)')
  await expect(trace).toHaveAttribute('placeholder', 'https://shop.live.dynatrace.com/ui/apps/dynatrace.distributedtracing/explorer?traceId={trace_id}')
  await expect(form.getByLabel('Kibana URL for links')).toHaveCount(0)
  await expect(save).toBeDisabled()

  // The controller takes no address of another host, and what was typed stays.
  const windowLink = 'https://shop.live.dynatrace.com/ui/problems?gtf={from_utc}%20to%20{to_utc}'
  await window.fill('https://elsewhere.example.com/?from={from_utc}&to={to_utc}')
  await save.click()
  await expect(form.getByRole('alert')).toBeVisible()
  await expect(window).toHaveValue('https://elsewhere.example.com/?from={from_utc}&to={to_utc}')
  expect((await saved()).revision).toBe(0)
  await window.fill(windowLink)
  await entity.fill('https://shop.live.dynatrace.com/ui/entity/{entity_id}')
  await save.click()
  await expect(form.getByRole('status')).toHaveText('Link templates saved. Reports use them at once.')
  await expect(save).toBeDisabled()
  expect(await saved()).toMatchObject({ revision: 1, settings: { window_template: windowLink, entity_template: 'https://shop.live.dynatrace.com/ui/entity/{entity_id}' } })

  // Somebody else changes them meanwhile: this page's change is refused, and
  // loading again shows theirs.
  await json(await request.put(links, { data: { revision: 1, entity_template: 'https://shop.live.dynatrace.com/ui/theirs/{entity_id}' } }))
  await entity.fill('https://shop.live.dynatrace.com/ui/mine/{entity_id}')
  await save.click()
  await expect(form.getByRole('alert')).toContainText('The link templates changed since they were loaded, so yours were not saved.')
  expect((await saved()).settings.entity_template).toContain('/theirs/')
  await form.getByRole('button', { name: 'Load again', exact: true }).click()
  await expect(entity).toHaveValue('https://shop.live.dynatrace.com/ui/theirs/{entity_id}')
  await expect(window).toHaveValue('')
  await entity.fill('https://shop.live.dynatrace.com/ui/mine/{entity_id}')
  await save.click()
  await expect(form.getByRole('status')).toHaveText('Link templates saved. Reports use them at once.')
  expect(await saved()).toMatchObject({ revision: 3, settings: { entity_template: 'https://shop.live.dynatrace.com/ui/mine/{entity_id}' } })

  // Elasticsearch opens in Kibana, whose address gives the links their defaults.
  await page.goto(`/#/settings?setting=elk-capture&${scopeQuery(workspace)}`)
  await page.getByText('Link templates of Shop logs').click()
  const kibana = page.getByRole('group', { name: 'Link templates of Shop logs', exact: true })
  await expect(kibana.getByRole('textbox', { name: /^Trace link/ })).toHaveAttribute('placeholder', '')
  await kibana.getByLabel('Kibana URL for links').fill('https://kibana.shop.example.com')
  await kibana.getByRole('button', { name: 'Save link templates', exact: true }).click()
  await expect(kibana.getByRole('status')).toHaveText('Link templates saved. Reports use them at once.')
  await expect(kibana.getByRole('textbox', { name: /^Trace link/ })).toHaveAttribute('placeholder', /^https:\/\/kibana\.shop\.example\.com\/app\/discover#/)
  await expect(kibana.getByRole('textbox', { name: /^Time window link/ })).toHaveAttribute('placeholder', /^https:\/\/kibana\.shop\.example\.com\/app\/discover#/)
  expect(await json(await request.get(`${monitoring}/connection-links/elk/${elastic}`))).toMatchObject({ revision: 1, settings: { ui_url: 'https://kibana.shop.example.com' } })
})
