import { test, expect, seedScript, json, idOf, login } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'
import { pageClock, pageDateTime } from './support/dates'
import { rcaTestCharts, rcaTestHistory, rcaTestImpact, rcaTestNarrative, rcaTestReportView, rcaTestRevisionDiff, rcaTestResponse, rcaTestSummary } from '../src/components/rca/rcaTestFixture'

// The run is real and authorized; its archive and root-cause analyses are
// served from fixtures. The engine and analysis service are exercised against
// real archives in the Go tests.
test('root-cause investigation opens from Summary, drills into a hypothesis and reopens from a shared link', async ({ page, browser }, testInfo) => {
  test.setTimeout(90000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const scriptId = await seedScript(request, workspace)
  const runId = idOf(await json(await request.post('/api/v1/tests', { data: { project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId, name: 'Checkout soak', duration: '10m', groups: [{ name: 'checkout', script_id: scriptId, vusers: 20 }] } })))

  const start = Date.parse('2026-10-05T12:00:00Z')
  const summaries = Array.from({ length: 60 }, (_, i) => {
    const at = start + (i + 1) * 10_000
    const slow = at >= Date.parse('2026-10-05T12:03:20Z')
    return { timestamp: new Date(at).toISOString(), test_id: runId, test_name: 'Checkout soak', active_vusers: at < Date.parse('2026-10-05T12:02:00Z') ? 10 : 20, tps: 20, avg_response_ms: slow ? 900 : 300, error_pct: slow ? 1 : 0, total_transactions: 200, total_errors: slow ? 2 : 0, p50_ms: slow ? 800 : 250, p90_ms: slow ? 2500 : 400, p95_ms: slow ? 3100 : 450, p99_ms: slow ? 3900 : 600 }
  })
  const exemplar = (timestamp: string, trace: string) => ({ population: 'transaction', name: 'Checkout', interval_start: timestamp, interval_end: timestamp, reason: 'slowest', trace_id: trace, duration_ms: 3100, success: false, status_code: 503, timestamp, links: [{ provider: 'dynatrace', connection_id: 'dt-1', url: `https://dt.example.test/trace/${trace}` }] })
  const exemplarQueries: string[] = []
  let lookupBody: { mapping_id: string; values: string[] } | undefined
  let approved: unknown
  const mapping = { id: 'map-1', project_id: workspace.projectId, kind: 'business_key_mapping', name: 'Order ID', revision: 1, deleted: false, definition: { extraction: 'order_id', source_id: 'elastic-1', field: 'order.id', label: 'Order ID' } }
  await page.route('**/api/v1/analysis/business-key-mappings**', async route => {
    if (route.request().method() === 'POST') {
      approved = route.request().postDataJSON()
      return route.fulfill({ json: { ...mapping, id: 'map-2' } })
    }
    return route.fulfill({ json: [mapping] })
  })
  await page.route('**/api/v1/projects/*/monitor-sources', route => route.fulfill({ json: [{ id: 'elastic-1', name: 'Order logs', pack: 'elastic-query', revision: 1, collector_id: '', interval_seconds: 30, enabled: true }] }))
  // The lookup asks the project's gates first; this project has business keys on.
  const gates = { root_cause: { enabled: true, present: true, auto_analyze: false, auto_enrich: false }, business_keys: { enabled: true } }
  await page.route('**/api/v1/projects/*/analysis-settings', route => route.fulfill({ json: { project_id: workspace.projectId, settings: { ...gates, revision: 1 }, forced_by_env: { root_cause: { enabled: false, present: false, auto_analyze: false, auto_enrich: false }, business_keys: { enabled: false } }, effective: gates } }))
  await page.route('**/api/v1/projects/*/scenarios/nightly/root-cause/history?run=*', route => route.fulfill({ json: rcaTestHistory(runId) }))
  // The controller's part of verdicts and accepted causes.
  const verdicts: Array<Record<string, unknown>> = []
  let acceptedCauses: Array<Record<string, unknown>> = []
  await page.route('**/api/v1/projects/*/root-cause/accepted-causes**', async route => {
    if (route.request().method() === 'PUT') {
      const body = route.request().postDataJSON()
      acceptedCauses = [{ ...body, title: 'Garbage collection', place: 'shop/cart', accepted_by: 'Ann', accepted_at: '2026-10-06T10:00:00Z', active: true, text: `Accepted by Ann: ${body.reason}` }]
      return route.fulfill({ json: acceptedCauses[0] })
    }
    if (route.request().method() === 'DELETE') {
      acceptedCauses = []
      return route.fulfill({ status: 204 })
    }
    return route.fulfill({ json: { causes: acceptedCauses } })
  })
  const analysis = () => {
    const view = rcaTestReportView()
    return rcaTestResponse({ view: { ...view, hypotheses: view.hypotheses.map(h => ({ ...h, cause_key: `key-${h.rank}`, accepted: acceptedCauses.find(c => c.cause_key === `key-${h.rank}`) as never })) } })
  }
  let requested: unknown
  let rca2Polls = 0
  await page.route('**/api/v1/tests**', async route => {
    const url = new URL(route.request().url()); const path = url.pathname; const method = route.request().method()
    const base = `/api/v1/tests/${runId}`
    if (path === base && method === 'GET') {
      const response = await route.fetch(); const payload = await response.json()
      return route.fulfill({ response, json: { ...payload, status: 'COMPLETE', scenario_id: 'nightly', created_at: '2026-10-05T11:59:00Z', started_at: '2026-10-05T12:00:00Z', ended_at: '2026-10-05T12:10:00Z',
        archive: { test_id: runId, schema_version: '1', archive_path: '/archive', manifest_path: '/archive/manifest.json', transaction_count: 12000, resource_sample_count: 0, interval_summary_count: summaries.length, created_at: '2026-10-05T12:10:00Z', completed_at: '2026-10-05T12:10:01Z' } } })
    }
    if (path === `${base}/archive/report`) return route.fulfill({ json: {
      manifest: { test_id: runId, test_name: 'Checkout soak', status: 'COMPLETE', phase_events_file: 'phase_events.jsonl', provenance: { total_vusers: 20, duration: '10m', started_at: '2026-10-05T12:00:00Z' } },
      overview: { transactions: 12000, peak_active_vusers: 20 }, metric_populations: { transaction: { transactions: 12000, errors: 70, avg_response_ms: 600, p95_ms: 3100 } },
      by_action: {}, by_transaction: { Checkout: { transactions: 12000, errors: 70, error_pct: 0.58, avg_response_ms: 600, min_response_ms: 90, max_response_ms: 5200, p95_ms: 3100 } },
      error_patterns: [
        { signature: 'checkout-503', sample: 'HTTP 503 from /cart/checkout', count: 70, first_seen: '2026-10-05T12:03:40Z', latest_seen: '2026-10-05T12:09:50Z', actions: ['Checkout'] },
        { signature: 'login-401', sample: 'HTTP 401 from /login', count: 3, first_seen: '2026-10-05T12:03:40Z', latest_seen: '2026-10-05T12:04:10Z', actions: ['Login'] },
      ],
      completeness: { score_pct: 100 }, verdict: { status: 'fail' },
      root_cause_view: rcaTestReportView(),
      root_cause_summary: rcaTestSummary({ origin: 'requested' }),
    } })
    if (path === `${base}/archive/summaries`) return route.fulfill({ json: { summaries, total: summaries.length } })
    if (path === `${base}/archive/resources`) return route.fulfill({ json: { samples: [], total: 0 } })
    if (path === `${base}/archive/transactions`) return route.fulfill({ json: { transactions: [], total: 0 } })
    if (path === `${base}/archive/analysis`) return route.fulfill({ status: 404, json: { error: 'no analysis' } })
    // The server-rendered report; its sections are checked in Go.
    if (path === `${base}/report`) return route.fulfill({ contentType: 'text/html', body: '<!doctype html><title>Report</title><p>Rendered report</p>' })
    if (path === `${base}/archive/files/phase_events.jsonl`) return route.fulfill({ contentType: 'application/x-ndjson', body: [
      { schema: 'apexload.phase_event.v1', kind: 'ramp_start', level: 20, target: 'checkout', at: '2026-10-05T12:01:40Z' },
      { schema: 'apexload.phase_event.v1', kind: 'level_reached', level: 20, target: 'checkout', at: '2026-10-05T12:02:00Z', deliveries: [{ sink: 'grafana', format: 'grafana', status: 'delivered' }] },
    ].map(event => JSON.stringify(event)).join('\n') + '\n' })
    if (path === `${base}/archive/root-cause/v2` || path === `${base}/archive/root-cause/analyses/rca-1`) return route.fulfill({ json: analysis() })
    if (path === `${base}/archive/root-cause/analyses/rca-1/charts`) {
      const all = rcaTestCharts()
      return route.fulfill({ json: { ...all, charts: all.charts.filter(c => c.hypothesis_id === url.searchParams.get('hypothesis')) } })
    }
    if (path.endsWith('/verdicts')) {
      if (method === 'POST') {
        verdicts.push({ id: `v${verdicts.length}`, analysis_id: 'rca-1', revision: 2, ...route.request().postDataJSON(), created_at: '2026-10-06T10:00:00Z', author: 'Ann', text: 'Rejected: Garbage collection · shop/cart' })
        return route.fulfill({ status: 201, json: verdicts[verdicts.length - 1] })
      }
      return route.fulfill({ json: { verdicts } })
    }
    if (path === `${base}/archive/root-cause/analyses/rca-1/diff`) return route.fulfill({ json: rcaTestRevisionDiff(runId) })
    if (path === `${base}/archive/root-cause/analyses` && method === 'POST') {
      requested = route.request().postDataJSON()
      return route.fulfill({ status: 202, json: { analysis_id: 'rca-2', revision: 3, state: 'queued', created_at: '2026-10-05T12:20:00Z', presented: true } })
    }
    if (path === `${base}/archive/root-cause/analyses/rca-2`) {
      rca2Polls++
      return route.fulfill({ json: rca2Polls < 2 ? { analysis_id: 'rca-2', revision: 3, state: 'running', presented: true } : rcaTestResponse({ analysis_id: 'rca-2', revision: 3, completed_at: '2026-10-05T12:20:04Z' }) })
    }
    if (path === `${base}/archive/business-keys/lookup` && method === 'POST') {
      lookupBody = route.request().postDataJSON()
      return route.fulfill({ json: {
        mapping: { id: 'map-1', revision: 1, label: 'Order ID', extraction: 'order_id', source_id: 'elastic-1', field: 'order.id' },
        results: [
          { index: 0, requests: { total: 2, matches: [{ timestamp: '2026-10-05T12:04:00Z', group: 'checkout', name: 'POST /pay', duration_ms: 3100, success: false, status_code: 503, trace_id: 'trace-in-window', matched_by: 'digest' }] },
            logs: { status: 'found', total: 1, entries: [{ timestamp: '2026-10-05T12:04:01Z', trace_id: 'trace-in-window', message: 'payment gateway timeout' }] } },
          { index: 1, requests: { total: 0, matches: [] }, logs: { status: 'not_found', total: 0, entries: [] } },
        ],
        limitations: [],
      } })
    }
    if (path === `${base}/archive/exemplars`) {
      // The controller filters by name, population and window.
      exemplarQueries.push(url.search)
      const from = Date.parse(url.searchParams.get('from') || '') || -Infinity
      const to = Date.parse(url.searchParams.get('to') || '') || Infinity
      const matching = [exemplar('2026-10-05T12:04:00Z', 'trace-in-window'), exemplar('2026-10-05T12:09:30Z', 'trace-late')]
        .filter(e => e.name === url.searchParams.get('name') && e.population === url.searchParams.get('population') && Date.parse(e.timestamp) >= from && Date.parse(e.timestamp) <= to)
      return route.fulfill({ json: { exemplars: matching, total: matching.length } })
    }
    return route.continue()
  })

  // Verdict's Run outcome names the leading hypothesis and opens its
  // investigation.
  await page.goto(`/#/report/${runId}?${scopeQuery(workspace)}`)
  await page.reload()
  const outcome = page.getByRole('region', { name: 'Run outcome', exact: true })
  await expect(outcome).toContainText('#1 Resource pressure (medium confidence)')
  await expect(outcome).toContainText(rcaTestNarrative.headline)
  await outcome.getByRole('button', { name: 'Investigate root cause', exact: true }).click()
  await expect(page.getByRole('tab', { name: 'Where time goes', exact: true })).toHaveAttribute('aria-selected', 'true')
  await expect(page).toHaveURL(/section=time/)
  await expect(page).toHaveURL(/analysis=rca-1/)
  await expect(page).toHaveURL(/rev=2/)
  await expect(page).toHaveURL(/hypothesis=hypothesis-cpu/)
  await expect.poll(() => decodeURIComponent(page.url())).toContain('window=2026-10-05T12:01:25.000Z~2026-10-05T12:06:55.000Z')

  // Diagnostics shows acceptance, validity, the ranked hypotheses, the
  // contradictions and what would disprove each.
  const panel = page.getByRole('region', { name: 'Root cause', exact: true })
  await expect(panel.getByText('2 supported hypotheses · #1 has medium confidence', { exact: true })).toBeVisible()
  await expect(panel.getByText('Validity unknown', { exact: true })).toBeVisible()
  // The analysis is told in the controller's words, its times in the page's zone.
  await expect(panel.getByText(rcaTestNarrative.headline, { exact: true })).toBeVisible()
  await expect(panel.getByText(rcaTestNarrative.claims[0].text, { exact: true })).toBeVisible()
  await expect(panel.locator('.rca-narrative')).toContainText(`began to change at ${await pageDateTime(page, '2026-10-05T12:03:20Z')} ± 10 s`)
  const first = panel.getByRole('listitem', { name: 'Hypothesis 1: Resource pressure' })
  await expect(first.getByText('Minor impact', { exact: true })).toBeVisible()
  await expect(first.getByRole('list', { name: 'Impact' }).getByRole('listitem')).toHaveText(rcaTestImpact)
  await expect(first).toContainText('Would disprove it: CPU stays below saturation while latency rises')
  // What became of that check, and what to do about it.
  await expect(first).toContainText('Disproof check: not met. builtin:service.cpu.time')
  await expect(first.getByRole('list', { name: 'Next steps' }).getByRole('listitem')).toHaveText(rcaTestReportView().hypotheses[0].next_steps!.map(step => step.text))
  await expect(first.getByRole('link', { name: 'Open cart-service in Dynatrace.' })).toHaveAttribute('href', 'https://dt.example.test/ui/entity/SERVICE-1')
  await expect(first).toContainText('Contradicting evidence: None found.')
  await expect(panel.getByRole('listitem', { name: 'Hypothesis 2: Garbage collection' })).toContainText('jvm_gc_seconds_rate')

  // What became of every cause, those nothing measured too.
  const causes = panel.locator('[data-report-focus="rca-causes"]')
  await causes.locator(':scope > summary').click()
  await expect(causes).toContainText(rcaTestReportView().causes_summary!)
  await expect(causes.getByRole('table', { name: 'Causes considered' }).getByRole('row', { name: 'Database wait' })).toContainText('Not measured')
  await causes.locator(':scope > summary').click()

  // Which causes came back, are new or are gone since the last comparable run,
  // devices too, and what the run's analysis before this one had.
  const history = panel.locator('[data-report-focus="rca-history"]')
  await history.locator(':scope > summary').click()
  await expect(history.getByRole('list', { name: 'Causes in Checkout soak', exact: true }).getByRole('listitem')).toHaveText([/^Recurring Resource pressure: shop\/cart\./, /^New Device memory: Pixel 8 · Android 15\./])
  await expect(history.getByRole('list', { name: 'No longer found in Checkout soak', exact: true }).getByRole('listitem')).toHaveText([/^Resolved Pool exhaustion/, /^Not known Retries.* did not measure/])
  await expect(history).toContainText('Checkout soak, Friday')
  await expect(history.getByRole('list', { name: 'Changed hypotheses' })).toContainText('Added at #2 with high confidence')
  await history.locator(':scope > summary').click()

  // An analyst's verdict stands beside the hypothesis, whose confidence stays,
  // and an accepted cause is labelled until it is raised again.
  const said = panel.locator('[data-report-focus="rca-verdicts"]')
  await said.locator(':scope > summary').click()
  await said.getByRole('combobox', { name: 'About' }).selectOption({ label: '#2 Garbage collection' })
  await said.getByRole('combobox', { name: 'Verdict' }).selectOption({ label: 'It was not the cause' })
  await said.getByRole('button', { name: 'Record verdict' }).click()
  const second = panel.getByRole('listitem', { name: 'Hypothesis 2: Garbage collection' })
  await expect(second.getByRole('list', { name: 'Analyst verdicts' }).getByRole('listitem')).toHaveText('Rejected: Garbage collection · shop/cart, says Ann')
  await expect(second).toContainText('Low confidence')
  await said.locator(':scope > summary').click()
  await second.locator('.rca-acceptance > details > summary').click()
  await second.getByRole('textbox', { name: 'Reason' }).fill('the old collector')
  await second.getByRole('button', { name: 'Accept', exact: true }).click()
  await expect(second).toContainText('Accepted cause: Accepted by Ann: the old collector')
  await second.getByRole('button', { name: 'Stop accepting this cause' }).click()
  await page.getByRole('button', { name: 'Stop accepting', exact: true }).click()
  await expect(second).not.toContainText('Accepted cause:')

  // The drill-down: one timeline with onsets, uncertainty and the load step,
  // the transaction population, exemplars in the window, cause evidence and
  // matching errors.
  const investigation = panel.getByRole('region', { name: 'Investigation: Resource pressure' })
  await expect(investigation.locator('.recharts-surface').first()).toBeVisible()
  const at = (iso: string) => pageDateTime(page, iso)
  await expect(investigation).toContainText(`Symptom: Checkout · p95 latency rose +300 ms from ${await at('2026-10-05T12:03:20Z')} ± 10 s`)
  await expect(investigation).toContainText(`Cause: builtin:service.cpu.time · Dynatrace rose +60 pts from ${await at('2026-10-05T12:02:30Z')} ± 10 s`)
  await expect(investigation).toContainText(`checkout began ramping to 20 VUsers at ${await at('2026-10-05T12:01:40Z')}`)
  await expect(investigation).toContainText(`checkout reached 20 VUsers at ${await at('2026-10-05T12:02:00Z')}`)
  await expect(investigation).not.toContainText('inferred from its steady load levels')
  // The stored series behind it, one panel each over the load step.
  const evidence = investigation.getByRole('figure', { name: 'Cause against symptom' })
  await expect(evidence.locator('.recharts-surface')).toHaveCount(4)
  await expect(evidence).toContainText('Stayed within its baseline: builtin:service.memory.usage · Dynatrace')
  await expect(evidence).toContainText(`The load changed at ${await at('2026-10-05T12:02:00Z')}`)
  await expect(investigation.getByRole('region', { name: 'Transaction populations' })).toContainText('12,000')
  const exemplars = investigation.getByRole('region', { name: 'Exemplars' })
  await expect(exemplars.getByRole('link', { name: 'Open in Dynatrace' })).toHaveAttribute('href', 'https://dt.example.test/trace/trace-in-window')
  await expect(exemplars).not.toContainText('trace-late')
  const rcaExemplarQuery = exemplarQueries.map(q => new URLSearchParams(q)).find(p => p.get('name') === 'Checkout')
  expect(rcaExemplarQuery?.get('from')).toBe('2026-10-05T12:01:25.000Z')
  expect(rcaExemplarQuery?.get('population')).toBe('transaction')
  await expect(investigation).toContainText(`Suspect run from ${await at('2026-10-05T12:04:30Z')} to ${await at('2026-10-05T12:04:40Z')}`)
  await expect(investigation.getByRole('region', { name: 'Cause evidence' })).toContainText('Components: cart-service')
  const errors = investigation.getByRole('region', { name: 'Errors' })
  await expect(errors).toContainText('HTTP 503 from /cart/checkout')
  await expect(errors).not.toContainText('HTTP 401 from /login')
  const viewport = page.viewportSize()
  await page.setViewportSize({ width: 1280, height: 2600 })
  await investigation.scrollIntoViewIfNeeded()
  await investigation.screenshot({ path: testInfo.outputPath('rca-investigation.png') })
  if (viewport) await page.setViewportSize(viewport)

  // Widening to the whole run brings the later exemplar in; the window lives
  // in the URL.
  await investigation.getByRole('button', { name: 'Whole run', exact: true }).click()
  await expect(page).not.toHaveURL(/window=/)
  await expect(exemplars).toContainText('trace-late')
  // Each focus control names its change's onset, so repeated series stay distinct.
  const focusCause = `Focus cause: builtin:service.cpu.time · Dynatrace at ${await pageClock(page, '2026-10-05T12:02:30Z')}`
  await investigation.getByRole('button', { name: focusCause, exact: true }).click()
  await expect.poll(() => decodeURIComponent(page.url())).toContain('window=2026-10-05T12:02:20.000Z~2026-10-05T12:06:00.000Z')
  const shared = page.url()

  // A shared link reopens the same analysis, hypothesis and window, without
  // reading whichever analysis is now the latest.
  const other = await browser.newContext({ storageState: await page.context().storageState() })
  const reopened = await other.newPage()
  let latestRead = false
  await reopened.route('**/api/v1/tests**', async route => {
    const url = new URL(route.request().url()); const path = url.pathname
    const base = `/api/v1/tests/${runId}`
    if (path === `${base}/archive/root-cause/v2`) { latestRead = true; return route.fulfill({ json: { state: 'none', presented: true } }) }
    if (path === `${base}/archive/root-cause/analyses/rca-1`) return route.fulfill({ json: rcaTestResponse() })
    if (path === `${base}/archive/exemplars`) return route.fulfill({ json: { exemplars: [exemplar('2026-10-05T12:04:00Z', 'trace-in-window')], total: 1 } })
    if (path === `${base}/archive/summaries`) return route.fulfill({ json: { summaries, total: summaries.length } })
    if (path === `${base}/archive/resources`) return route.fulfill({ json: { samples: [], total: 0 } })
    if (path === `${base}/archive/transactions`) return route.fulfill({ json: { transactions: [], total: 0 } })
    if (path === `${base}/archive/analysis`) return route.fulfill({ status: 404, json: { error: 'no analysis' } })
    if (path === `${base}/archive/report`) return route.fulfill({ json: { manifest: { test_id: runId, status: 'COMPLETE' }, overview: { transactions: 12000 }, by_action: {}, error_patterns: [] } })
    if (path === base && route.request().method() === 'GET') {
      const response = await route.fetch(); const payload = await response.json()
      return route.fulfill({ response, json: { ...payload, status: 'COMPLETE', started_at: '2026-10-05T12:00:00Z', ended_at: '2026-10-05T12:10:00Z',
        archive: { test_id: runId, schema_version: '1', archive_path: '/archive', manifest_path: '/archive/manifest.json', transaction_count: 12000, resource_sample_count: 0, interval_summary_count: summaries.length, created_at: '2026-10-05T12:10:00Z', completed_at: '2026-10-05T12:10:01Z' } } })
    }
    return route.continue()
  })
  await reopened.goto(shared)
  const reopenedInvestigation = reopened.getByRole('region', { name: 'Investigation: Resource pressure' })
  await expect(reopenedInvestigation).toBeVisible()
  await expect(reopenedInvestigation.getByRole('button', { name: focusCause, exact: true })).toHaveAttribute('aria-pressed', 'true')
  await expect(reopenedInvestigation).toContainText(`Window: ${await pageDateTime(reopened, '2026-10-05T12:02:20Z')} to ${await pageDateTime(reopened, '2026-10-05T12:06:00Z')}`)
  expect(latestRead).toBe(false)
  await other.close()
  // The first page runs the analysis poll; make it the active page again so
  // its timers are not throttled as a background page's.
  await page.bringToFront()

  // Business keys: values typed for a lookup go out once and stay off the
  // URL; project admins approve mappings in the same panel.
  const keys = page.getByRole('region', { name: 'Business key lookup', exact: true })
  await keys.getByLabel('Values, one per line (up to 20)').fill('ORD-1\nORD-404')
  await keys.getByRole('button', { name: 'Look up', exact: true }).click()
  await expect(keys.getByRole('region', { name: 'Result for ORD-1' })).toContainText('2 archived requests · Found in the logs (1)')
  await expect(keys.getByRole('region', { name: 'Result for ORD-1' })).toContainText('payment gateway timeout')
  await expect(keys.getByRole('region', { name: 'Result for ORD-404' })).toContainText('0 archived requests · Not found in the logs')
  expect(lookupBody).toEqual({ mapping_id: 'map-1', values: ['ORD-1', 'ORD-404'] })
  expect(page.url()).not.toContain('ORD-1')
  await page.setViewportSize({ width: 1280, height: 2600 })
  await keys.scrollIntoViewIfNeeded()
  await keys.screenshot({ path: testInfo.outputPath('business-key-lookup.png') })
  await page.setViewportSize({ width: 1280, height: 720 })
  await keys.getByText('Approved business keys (1)').click()
  await keys.getByLabel('Extraction').fill('account_id')
  await keys.getByLabel('Log source').selectOption('elastic-1')
  await keys.getByLabel('Log field').fill('account.ban')
  await keys.getByRole('button', { name: 'Approve mapping', exact: true }).click()
  await expect.poll(() => approved).toEqual({ name: 'account_id', definition: { extraction: 'account_id', source_id: 'elastic-1', field: 'account.ban' } })

  // Re-analyzing queues a new revision, routes to it and follows it to
  // completion.
  await panel.getByRole('button', { name: 'Re-analyze', exact: true }).click()
  await expect(page).toHaveURL(/analysis=rca-2/)
  await expect(page).not.toHaveURL(/hypothesis=/)
  await expect(panel.getByText('Analysis revision 3 is running…', { exact: true })).toBeVisible()
  await expect(panel.getByText('Analysis revision 3 is running…', { exact: true })).toBeHidden({ timeout: 15000 })
  await expect(panel.getByRole('listitem', { name: 'Hypothesis 1: Resource pressure' })).toBeVisible()
  await expect(panel).toContainText('requested analysis, revision 3')
  expect(requested).toEqual({ enrich: false })

  // EX6.2 retired the composer's own layout: the exported root-cause section is checked in Go.
})

// What the panel tells beside the hypotheses, the ticket for whoever can fix a
// cause, the devices' evidence, and an analysis cancelled while it runs. The
// run is real; its archive and analyses are fixtures, as above.
test('root cause tells what is behind each change, hands a cause over and stops an analysis', async ({ page }) => {
  test.setTimeout(90000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const scriptId = await seedScript(request, workspace)
  const runId = idOf(await json(await request.post('/api/v1/tests', { data: { project_id: workspace.projectId, application_id: workspace.applicationId, release_id: workspace.releaseId, name: 'Checkout soak', duration: '10m', groups: [{ name: 'checkout', script_id: scriptId, vusers: 20 }] } })))

  const change = 'Checkout · p95 latency (+300 ms, against earlier intervals at the same load)'
  const steps = ['POST /pay: +270 ms mean, 90% of the change', 'Other steps and time outside requests: +30 ms mean, 10% of the change']
  const moment = { device: 'Pixel 8', group: 'checkout', vuser_id: 4, session_key: 's-4', recording: 'r-4', anomaly_id: 'anomaly-sym' }
  const presented = (id: string, revision: number) => rcaTestResponse({
    analysis_id: id, revision,
    view: rcaTestReportView({
      contributions: [{ change, steps, hypotheses: [1, 2] }],
      errors: [{ change, details: ['HTTP 5xx errors (mostly 503): 75% of the failures, +60 pts', 'First at 2026-10-05 12:03:20 UTC in POST /pay, HTTP 503: payment # unavailable'] }],
    }),
    device_excerpts: [{ ...moment, log: 'device/s-4.log', from: '2026-10-05T12:03:10Z', to: '2026-10-05T12:03:30Z', clock_error_ms: 40, omitted_lines: 2, digest: 'd', lines: [
      { line: 7, at: '2026-10-05T12:03:21Z', text: 'payment screen stopped responding', crash: true }, { line: 8, at: '2026-10-05T12:03:22Z', text: 'retrying the payment' },
    ] }],
    device_media: [
      { ...moment, kind: 'device_screenshot', artifact: 'shot-1', at: '2026-10-05T12:03:21Z', action: 'POST /pay' },
      { ...moment, kind: 'device_video', artifact: 'video-1', at: '2026-10-05T12:03:20Z', offset_ms: 65_000 },
    ],
  })
  let evidence: 'shown' | 'expired' | 'restricted' = 'shown'
  const answer = (id: string, revision: number) => {
    const response = presented(id, revision)
    if (evidence === 'expired') return { ...response, device_media_expired: true }
    // The controller leaves the evidence itself out for a viewer.
    return evidence === 'restricted' ? { ...response, device_excerpts: undefined, device_media: undefined, device_evidence_restricted: true } : response
  }
  const ticket = '# Resource pressure\n\nCheckout slowed by 300 ms.\n'
  let handoff = ''
  let requested: unknown
  let state = 'running'
  let cancels = 0
  await page.route('**/api/v1/tests**', async route => {
    const url = new URL(route.request().url()); const path = url.pathname; const method = route.request().method()
    const base = `/api/v1/tests/${runId}`; const analyses = `${base}/archive/root-cause/analyses`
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
    if (path === `${base}/archive/device/artifacts/shot-1`) return route.fulfill({ contentType: 'image/png', body: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==', 'base64') })
    // Past its retention between the page's load and the click.
    if (path === `${base}/archive/device/artifacts/video-1`) return route.fulfill({ status: 404, json: { error: 'not found' } })
    if (path === `${analyses}/rca-1/handoff`) {
      handoff = url.search
      return route.fulfill({ contentType: 'text/markdown', body: ticket })
    }
    if (path === analyses && method === 'POST') {
      requested = route.request().postDataJSON()
      return route.fulfill({ status: 202, json: { analysis_id: 'rca-2', revision: 3, state: 'queued', presented: true, analysis_enabled: true } })
    }
    if (path === `${analyses}/rca-2/cancel` && method === 'POST') {
      cancels++
      state = 'cancelled'
    }
    if (path === `${analyses}/rca-2` || path === `${analyses}/rca-2/cancel`) return route.fulfill({ json: { analysis_id: 'rca-2', revision: 3, state, presented: true, analysis_enabled: true } })
    if (path === `${base}/archive/root-cause/v2` || path === `${analyses}/rca-1`) return route.fulfill({ json: answer('rca-1', 2) })
    return route.continue()
  })

  await page.goto(`/#/report/${runId}?section=diagnostics&analysis=rca-1&${scopeQuery(workspace)}`)
  const panel = page.getByRole('region', { name: 'Root cause', exact: true })
  const part = (summary: RegExp) => panel.locator('details').filter({ has: page.locator(':scope > summary', { hasText: summary }) })
  // Opens a part that is folded and leaves an open one.
  const opened = async (summary: RegExp) => {
    const details = part(summary)
    await expect(details).toHaveCount(1)
    if (!await details.evaluate(el => (el as HTMLDetailsElement).open)) await details.locator(':scope > summary').click()
    return details
  }

  // Which steps and which failures are behind the change, in the server's
  // words, its times in the page's zone.
  const contributed = await opened(/^Steps behind each change \(1\)/)
  await expect(contributed).toContainText(change)
  await expect(contributed.getByRole('listitem')).toHaveText(steps)
  const failures = await opened(/^Results behind each change \(1\)/)
  await expect(failures.getByRole('listitem')).toHaveText([
    'HTTP 5xx errors (mostly 503): 75% of the failures, +60 pts',
    `First at ${await pageDateTime(page, '2026-10-05T12:03:20Z')} in POST /pay, HTTP 503: payment # unavailable`,
  ])

  // The hand-off is one hypothesis's, and reaches the clipboard as it was sent.
  const first = panel.getByRole('listitem', { name: 'Hypothesis 1: Resource pressure' })
  await first.getByRole('button', { name: 'Copy as ticket', exact: true }).click()
  await expect(first).toContainText('Copied as a ticket, in Markdown.')
  expect(Object.fromEntries(new URLSearchParams(handoff))).toEqual({ hypothesis: 'hypothesis-cpu', format: 'markdown' })
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(ticket)

  // The device's log around the onset, and its media, loaded only when asked.
  const devices = await opened(/^Devices at the symptom \(1\)/)
  await expect(devices).toContainText('Pixel 8 (virtual user 4, checkout), at Checkout · p95 latency')
  await expect(devices).toContainText('2 more lines are not shown')
  await expect(devices.getByRole('region', { name: 'Device log lines' })).toContainText(`${await pageClock(page, '2026-10-05T12:03:21Z')}  [crash] payment screen stopped responding`)
  await expect(devices.locator('img, video')).toHaveCount(0)
  const screenshot = devices.getByRole('listitem').filter({ hasText: 'Screenshot at' })
  await screenshot.getByRole('button', { name: 'Show', exact: true }).click()
  await expect.poll(() => screenshot.getByRole('img').evaluate(el => (el as HTMLImageElement).naturalWidth)).toBe(1)
  await screenshot.getByRole('button', { name: 'Hide', exact: true }).click()
  await expect(screenshot.getByRole('img')).toHaveCount(0)
  const video = devices.getByRole('listitem').filter({ hasText: 'Video from 1:05' })
  await video.getByRole('button', { name: 'Show', exact: true }).click()
  await expect(video.getByRole('alert')).toContainText('It could not be shown: the file is gone')

  // The files expire before the analysis; a viewer is told what is held back.
  evidence = 'expired'
  await page.reload()
  await expect((await opened(/^Devices at the symptom \(1\)/)).getByText('expired', { exact: true })).toHaveCount(2)
  await expect(devices.getByRole('button', { name: 'Show', exact: true })).toHaveCount(0)
  await expect(devices.getByRole('region', { name: 'Device log lines' })).toBeVisible()
  evidence = 'restricted'
  await page.reload()
  const restricted = await opened(/^Devices at the symptom$/)
  await expect(restricted.getByRole('note')).toHaveText('Device logs, video and screenshots need editor access to this project.')
  await expect(restricted).not.toContainText('Pixel 8')

  // An analysis asked for with page metrics as symptoms is stopped while it
  // runs; the latest completed one is a click away.
  await panel.getByRole('checkbox', { name: 'Page metrics as symptoms' }).check()
  await panel.getByRole('button', { name: 'Re-analyze', exact: true }).click()
  await expect(panel.getByText('Analysis revision 3 is running…', { exact: true })).toBeVisible()
  expect(requested).toEqual({ enrich: false, browser_symptoms: true })
  await panel.getByRole('button', { name: 'Cancel analysis', exact: true }).click()
  const notice = panel.getByText('Analysis revision 3 was cancelled before it completed.', { exact: true })
  await expect(notice).toBeFocused()
  await expect(panel.getByRole('button', { name: 'Cancel analysis', exact: true })).toHaveCount(0)
  expect(cancels).toBe(1)
  await panel.getByRole('button', { name: 'Show latest analysis', exact: true }).click()
  await expect(first).toBeVisible()
})
