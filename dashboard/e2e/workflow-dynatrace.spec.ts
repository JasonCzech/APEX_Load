import { test, expect, login, seedScenario, seedScript } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'
import { abortLiveRun, startLiveRun } from './support/liveRun'

test.beforeEach(async ({ page }) => {
  test.setTimeout(120000)
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
})

test('Dynatrace native connection verification, collector assignment and discovery show bounded capability results', async ({ page }) => {
  const workspace = await createWorkspace(page.context().request)
  const connection = { id: 'fixture-dt', project_id: workspace.projectId, name: 'Fixture SaaS', description: '', enabled: false, status: 'disabled', revision: 1, verified_revision: 0, collection_mode: 'collector', collector_agent_id: 'approved-collector', environment_url: 'https://fixture.live.dynatrace.com', platform_url: '', metrics_enabled: false, problems_enabled: true, logs_enabled: false, events_enabled: false, spans_enabled: false, grail_metrics_enabled: false, topology_mode: '', has_environment_token: true, has_platform_token: false, has_oauth_client_id: false, has_oauth_client_secret: false, platform_auth_type: '', oauth_resource: '', oauth_scopes: [], metric_queries: [], problem_selector: '', problem_entity_selector: '', log_base_filter: '', log_test_id_field: 'apex.test_id', log_timestamp_field: 'timestamp', log_status_field: 'status', log_message_field: 'content', log_trace_id_field: 'trace_id', poll_interval_seconds: 15, requests_per_minute: 60, platform_requests_per_minute: 60, max_scan_bytes: 1000000000, max_run_scan_bytes: 10000000000, drain_reserve_bytes: 2000000000, created_at: '', updated_at: '' }
  const path = `/api/v1/projects/${workspace.projectId}/monitoring/dynatrace-connections`
  await page.route(`**${path}`, route => route.fulfill({ json: { connections: [connection, { ...connection, id: 'second-dt', name: 'Other SaaS' }] } }))
  let discoverCursor: string | undefined
  await page.route(`**${path}/fixture-dt/operations`, route => {
    const body = route.request().postDataJSON()
    if (body.kind === 'discover') discoverCursor = body.options?.cursor
    return route.fulfill({ status: 202, json: { id: body.kind, kind: body.kind, status: 'pending' } })
  })
  await page.route(`**${path}/fixture-dt/operations/verify`, route => { connection.verified_revision = 1; return route.fulfill({ json: { id: 'verify', kind: 'verify', status: 'complete', result: { capabilities: { status: { problems: 'available_no_data', logs: 'unlicensed' } } } } }) })
  await page.route(`**${path}/fixture-dt/operations/discover`, route => route.fulfill({
    json: discoverCursor === 'next'
      ? { id: 'discover', kind: 'discover', status: 'complete', result: { items: [{ id: 'SERVICE-PAGE2', name: 'Checkout Page 2', type: 'SERVICE' }] } }
      : { id: 'discover', kind: 'discover', status: 'complete', result: { items: [{ id: 'SERVICE-0123456789ABCDEF', name: 'Checkout', type: 'SERVICE' }], next_cursor: 'next', truncated: true } },
  }))
  await page.route(`**${path}/second-dt/operations`, route => {
    expect(route.request().postDataJSON()).toMatchObject({ kind: 'discover' })
    expect(route.request().postDataJSON().options.cursor).toBeUndefined()
    return route.fulfill({ status: 202, json: { id: 'second-discover', kind: 'discover', status: 'complete', result: { items: [{ id: 'SERVICE-OTHER', name: 'Other service', type: 'SERVICE' }] } } })
  })
  await page.route(`**${path}/fixture-dt`, route => {
    const body = route.request().postDataJSON()
    expect(body.expected_revision).toBe(connection.revision)
    expect(body.environment_token_secret).toBeUndefined()
    const revision = connection.revision + 1
    Object.assign(connection, body, { revision, verified_revision: body.collection_mode === connection.collection_mode ? revision : 0, status: body.enabled ? 'ready' : 'disabled' })
    return route.fulfill({ json: connection })
  })
  await page.goto(`/#/settings?setting=dynatrace-capture&${scopeQuery(workspace)}`)
  await page.reload()
  const card = page.getByLabel('Dynatrace connections', { exact: true })
  await expect(card).toContainText('Current revision has not been verified')
  await card.getByRole('button', { name: 'Test saved connection' }).first().click()
  await expect(card.getByLabel('Dynatrace operation')).toContainText('problems: available_no_data')
  await expect(card.getByLabel('Dynatrace operation')).toContainText('logs: unlicensed')
  await card.getByRole('button', { name: 'Edit', exact: true }).first().click()
  const form = card.getByLabel('Dynatrace connection editor')
  await expect(form.getByLabel('Assigned collector ID')).toHaveValue('approved-collector')
  await expect(form.getByLabel('Grail maximum scanned bytes per query')).toHaveValue('1000000000')
  await form.getByRole('checkbox', { name: 'Enable for new tests', exact: true }).check()
  await form.getByRole('button', { name: 'Save connection', exact: true }).click()
  await card.getByRole('button', { name: 'Discover metrics and entities' }).first().click()
  const discovery = card.getByLabel('Dynatrace discovery')
  await discovery.getByLabel('Discovery type').selectOption('entities')
  await discovery.getByLabel('Discovery selector').fill('type(SERVICE)')
  const operation = page.waitForRequest(request => request.method() === 'POST' && new URL(request.url()).pathname === `${path}/fixture-dt/operations`)
  await discovery.getByRole('button', { name: 'Discover', exact: true }).click()
  expect((await operation).postDataJSON()).toMatchObject({ kind: 'discover', options: { kind: 'entities', selector: 'type(SERVICE)', limit: 100 } })
  await expect(card.getByLabel('Dynatrace operation')).toContainText('Checkout')
  await expect(card.getByLabel('Dynatrace operation')).toContainText('Discovery results are truncated')
  await expect(card.getByRole('button', { name: 'Next discovery page' })).toHaveCount(0)
  await card.getByRole('region', { name: 'Dynatrace discovery results', exact: true }).evaluate(el => {
    el.scrollTop = el.scrollHeight
    el.dispatchEvent(new Event('scroll'))
  })
  await expect(card.getByLabel('Dynatrace operation')).toContainText('Checkout Page 2')
  await expect(card.getByLabel('Dynatrace operation')).toContainText('Checkout')
  await card.getByRole('button', { name: 'Discover metrics and entities' }).last().click()
  await expect(card.getByRole('button', { name: 'Next discovery page' })).toHaveCount(0)
  await expect(card.getByLabel('Dynatrace operation')).toHaveCount(0)
  await discovery.getByRole('button', { name: 'Discover', exact: true }).click()
  await expect(card.getByLabel('Dynatrace operation')).toContainText('Other service')
  await expect(card.getByLabel('Dynatrace operation')).not.toContainText('Checkout')
  await expect(card.getByLabel('Dynatrace operation')).not.toContainText('Checkout Page 2')
  await card.getByRole('button', { name: 'Edit', exact: true }).first().click()
  await form.getByRole('checkbox', { name: 'Enable for new tests', exact: true }).uncheck()
  await form.getByRole('combobox', { name: 'Collection mode', exact: true }).selectOption('direct')
  await expect(form.getByLabel('Assigned collector ID')).toHaveCount(0)
  const directSave = page.waitForRequest(request => request.method() === 'PUT' && new URL(request.url()).pathname === `${path}/fixture-dt`)
  await form.getByRole('button', { name: 'Save draft', exact: true }).click()
  expect((await directSave).postDataJSON()).toMatchObject({ expected_revision: 2, collection_mode: 'direct', collector_agent_id: '' })
})

test('Dynatrace source editing preserves Classic, Grail and Smartscape selections across executor modes', async ({ page }) => {
  const workspace = await createWorkspace(page.context().request)
  const path = `/api/v1/projects/${workspace.projectId}/monitor-sources`
  let sources: Record<string, unknown>[] = []
  await page.route('**/api/v1/analysis/capabilities?*', route => route.fulfill({ json: { monitoring_enabled: true } }))
  await page.route(`**${path}*`, route => {
    if (route.request().method() === 'GET') return route.fulfill({ json: sources })
    sources = [{ ...route.request().postDataJSON(), id: 'dt-source', revision: 1 }]
    return route.fulfill({ json: sources[0] })
  })
  await page.route('**/api/v1/monitoring/collectors?*', route => route.fulfill({ json: { collectors: [{ id: 'approved-collector', name: 'SaaS egress', health: 'healthy' }] } }))
  await page.route(`**/api/v1/projects/${workspace.projectId}/monitoring/dynatrace-connections`, route => route.fulfill({ json: { connections: [{ id: 'direct', name: 'Direct', enabled: true, revision: 1, verified_revision: 1, collection_mode: 'direct' }, { id: 'collector', name: 'Collector', enabled: true, revision: 1, verified_revision: 1, collection_mode: 'collector', collector_agent_id: 'approved-collector' }] } }))
  await page.goto(`/#/monitoring?category=telemetry&${scopeQuery(workspace)}`)
  await page.reload()
  const form = page.getByRole('region', { name: 'Run monitor sources', exact: true })
  await form.getByRole('combobox', { name: 'Pack', exact: true }).selectOption('dynatrace')
  await form.getByLabel('Name (required)', { exact: true }).fill('Checkout SaaS')
  await form.getByRole('combobox', { name: 'Dynatrace connection', exact: true }).selectOption('direct')
  await form.getByLabel('Problems/events/topology entity selector', { exact: true }).fill('type(SERVICE)')
  await form.getByLabel('Source problem selector').fill('status("OPEN")')
  await form.getByRole('checkbox', { name: 'Capture events', exact: true }).check()
  await form.getByLabel('Source event selector').fill('eventType("CUSTOM_ALERT")')
  await form.getByRole('button', { name: 'Add Dynatrace metric' }).click()
  await form.getByLabel('Dynatrace metric 1 name', { exact: true }).fill('cpu')
  await form.getByLabel('Dynatrace metric 1 selector', { exact: true }).fill('builtin:host.cpu.usage')
  await form.getByLabel('Dynatrace metric 1 unit', { exact: true }).fill('%')
  await form.getByRole('combobox', { name: 'Dynatrace metric 1 semantics', exact: true }).selectOption('gauge')
  await form.getByRole('combobox', { name: 'Topology discovery', exact: true }).selectOption('smartscape')
  await form.getByLabel('Smartscape node type', { exact: true }).fill('dt.entity.service')
  await form.getByLabel('Smartscape entity IDs', { exact: true }).fill('opaque-service')
  await form.getByRole('button', { name: 'Add Grail query' }).click()
  await form.getByLabel('Grail 1 name').fill('checkout_logs')
  await form.getByLabel('Grail 1 read-only DQL').fill('fetch logs | fields timestamp, content, status, trace.id')
  await form.getByLabel('Grail 1 run ID field').fill('apex.test_id')
  const saved = page.waitForRequest(request => request.method() === 'POST' && new URL(request.url()).pathname === path)
  await form.getByRole('button', { name: 'Save monitor source', exact: true }).click()
  expect((await saved).postDataJSON()).toMatchObject({ executor_mode: 'direct', connection_id: 'direct', interval_seconds: 60, dynatrace: { project_id: workspace.projectId, problem_selector: 'status("OPEN")', event_selector: 'eventType("CUSTOM_ALERT")', topology_mode: 'smartscape', smartscape_node_type: 'dt.entity.service', smartscape_entity_ids: ['opaque-service'], metrics: [{ name: 'cpu', unit: '%', semantics: 'gauge' }], grail: [{ kind: 'log', run_id_field: 'apex.test_id' }] } })
  await form.getByRole('button', { name: 'Edit Checkout SaaS' }).click()
  await form.getByRole('combobox', { name: 'Topology discovery', exact: true }).selectOption('classic')
  await expect(form.getByLabel('Smartscape entity IDs', { exact: true })).toHaveCount(0)
  await form.getByRole('combobox', { name: 'Dynatrace connection', exact: true }).selectOption('collector')
  const changed = page.waitForRequest(request => request.method() === 'PUT' && new URL(request.url()).pathname === `${path}/dt-source`)
  await form.getByRole('button', { name: 'Save monitor source', exact: true }).click()
  const changedPayload = (await changed).postDataJSON()
  expect(changedPayload).toMatchObject({ executor_mode: 'collector', collector_id: 'approved-collector', dynatrace: { topology_mode: 'classic', metrics: [{ name: 'cpu' }], grail: [{ name: 'checkout_logs' }] } })
  expect(changedPayload.dynatrace.smartscape_node_type).toBeUndefined()
  expect(changedPayload.dynatrace.smartscape_entity_ids).toBeUndefined()
})

test('Dynatrace canonical live and archived evidence retain zeros, units, resolution and delayed finalization', async ({ page }) => {
  const request = page.context().request
  await page.addInitScript(() => localStorage.setItem('apexload.featureFlags.runReport', 'true'))
  const run = await startLiveRun(request, process.env.APEXLOAD_E2E_BASE_URL, { label: 'dt-evidence', duration: '2m' })
  const start = new Date(Math.floor(Date.now() / 60000) * 60000).toISOString()
  const selection = { metrics: [{ name: 'cpu', metric_selector: 'builtin:host.cpu.usage', unit: '%', aggregation: 'avg', semantics: 'gauge' }], problems: true, events: true, grail: [], settle_seconds: 120 }
  const points = [0, 3].map((offset, index) => { const timestamp = new Date(Date.parse(start) + offset * 60000).toISOString(); return { source: 'dt', metric_name: 'cpu', unit: '%', kind: 'gauge', quality: 'valid', value: index * 25, timestamp_utc: timestamp, dimensions: { host: 'HOST-0123456789ABCDEF' }, provider: { name: 'dynatrace', backend: 'classic', metric_id: 'metrics:fixture', entity_ids: { host: 'HOST-0123456789ABCDEF' }, bucket_start: timestamp, bucket_end: new Date(Date.parse(timestamp) + 60000).toISOString(), resolution_seconds: 60, statistic: 'time_average', settled: true, aggregation_eligible: true } } })
  const diagnostic = { id: 'problem', kind: 'problem', summary: 'Checkout recovered', status: 'CLOSED', timestamp_utc: start, entity_ids: { service: 'SERVICE-0123456789ABCDEF' }, properties: { correlation: 'entity_time' }, deep_link: 'https://fixture.live.dynatrace.com/#problems/problemdetails;pid=problem' }
  try {
    await page.route('**/api/v1/analysis/capabilities?*', route => route.fulfill({ json: { monitoring_enabled: true, diagnostics_enabled: false } }))
    await page.route(`**/api/v1/tests/${run.testId}/monitors`, route => route.fulfill({ json: [{ id: 'job', source: { id: 'dt', name: 'Fixture SaaS', pack: 'dynatrace', dynatrace: selection }, state: 'reconciling', next_sequence: 2, coverage: { metrics: { status: 'partial', message: 'Late bucket pending' } }, drain_deadline: new Date(Date.now() + 300000).toISOString() }] }))
    await page.route(`**/api/v1/tests/${run.testId}/monitor-evidence?*`, route => route.fulfill({ json: { evidence: [diagnostic], has_more: false } }))
    await page.route(`**/api/v1/tests/${run.testId}/monitor-series?*`, route => route.fulfill({ json: { points, has_more: false, after_key: 'last' } }))
    await page.goto(`/#/command-center/${run.testId}?tab=diagnostics`)
    const monitor = page.getByRole('region', { name: 'Run monitor evidence', exact: true })
    await expect(monitor).toContainText('Load finished; collecting delayed Dynatrace data')
    await expect(monitor).toContainText('Checkout recovered'); await expect(monitor).toContainText('entity_time')
    await expect(monitor.getByRole('link', { name: 'Open in Dynatrace' })).toHaveAttribute('href', diagnostic.deep_link)
    await monitor.getByRole('combobox', { name: 'Monitor source', exact: true }).selectOption('dt')
    await monitor.getByLabel('Metric name', { exact: true }).fill('cpu')
    await monitor.getByRole('button', { name: 'Refresh monitor overlay' }).click()
    await expect(monitor).toContainText('2 valid / 2 observed samples')
    await expect(monitor).toContainText('time_average'); await expect(monitor.getByLabel('Observed monitor series')).toContainText('cpu (%)')
    expect((await request.post(`/api/v1/tests/${run.testId}/stop`)).ok()).toBeTruthy()
    await expect.poll(async () => Boolean((await (await request.get(`/api/v1/tests/${run.testId}`)).json()).archive), { timeout: 60000 }).toBe(true)
    await page.route(`**/api/v1/tests/${run.testId}/archive/report*`, async route => { const response = await route.fetch(); const report = await response.json(); Object.assign(report.manifest, { monitoring_status: 'incomplete', monitor_evidence_file: 'monitor_evidence.v1.jsonl', monitor_coverage: [{ job_id: 'job', source_id: 'dt', source_revision: 1, required: true, state: 'incomplete', executor_mode: 'direct', dynatrace: selection, provider_coverage: { metrics: { status: 'partial', truncated: true } } }] }); report.monitor_diagnostics = [{ source_id: 'dt', diagnostic }]; await route.fulfill({ response, json: report }) })
    await page.route(`**/api/v1/tests/${run.testId}/archive/files/monitor_evidence.v1.jsonl`, route => route.fulfill({ contentType: 'application/x-ndjson', body: points.map(point => JSON.stringify(point)).join('\n') + '\n' }))
    await page.goto(`/#/report/${run.testId}?section=infrastructure&focus=monitor-evidence`)
    const archive = page.getByRole('region', { name: 'Archived Dynatrace evidence', exact: true }).first()
    await expect(archive).toContainText('Monitoring: incomplete'); await expect(archive).toContainText('metrics: partial · truncated')
    await archive.getByRole('button', { name: 'Load archived metric timeline' }).click()
    await expect(archive.getByLabel('Archived monitor series')).toContainText('cpu (%)')
  } finally { await abortLiveRun(request, run) }
})

test('Dynatrace terminal criteria preview approved sources and clear superseded series choices', async ({ page }) => {
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const scriptId = await seedScript(request, workspace)
  const scenarioId = await seedScenario(request, workspace, scriptId, 'Dynatrace criteria fixture')
  const source = { id: 'approved-dt-source', name: 'Approved SaaS CPU', pack: 'dynatrace', enabled: true, revision: 1, connection_id: 'approved-dt-connection', dynatrace: { metrics: [{ name: 'cpu', metric_selector: 'builtin:host.cpu.usage', aggregation: 'avg', unit: '%', semantics: 'gauge' }, { name: 'calls', metric_selector: 'builtin:service.requestCount.total', aggregation: 'sum', unit: 'count' }], problems: false, events: false, grail: [], settle_seconds: 120 } }
  await page.route('**/api/v1/analysis/capabilities?*', route => route.fulfill({ json: { monitoring_enabled: true } }))
  await page.route(`**/api/v1/projects/${workspace.projectId}/monitor-sources`, route => route.fulfill({ json: [source] }))
  const operationPath = `/api/v1/projects/${workspace.projectId}/monitoring/dynatrace-connections/${source.connection_id}/operations`
  let allowSecond!: () => void
  const secondResponse = new Promise<void>(resolve => { allowSecond = resolve })
  let previews = 0
  const point = { source: source.id, metric_name: 'calls', unit: 'count', value: 0, quality: 'valid', timestamp_utc: '2026-10-03T12:00:00Z', dimensions: { service: 'SERVICE-0123456789ABCDEF' }, provider: { name: 'dynatrace', backend: 'classic', metric_id: 'metrics:fixture', entity_ids: { service: 'SERVICE-0123456789ABCDEF' }, statistic: 'sum', resolution_seconds: 60 } }
  await page.route(`**${operationPath}`, async route => {
    const body = route.request().postDataJSON()
    expect(body).toMatchObject({ kind: 'preview', source_id: source.id })
    expect(body.selection).toBeUndefined()
    previews += 1
    if (previews === 2) await secondResponse
    await route.fulfill({ status: 202, json: { id: `preview-${previews}`, kind: 'preview', status: 'complete', result: { preview: { points: [point] } } } })
  })
  await page.goto(`/#/new-test?${scopeQuery(workspace)}&scenarioId=${scenarioId}`)
  await page.reload()
  // Capture options sit under "Monitoring for this run", folded until opened.
  await page.getByText('Monitoring for this run', { exact: true }).click()
  // Limits that need the provider's own evaluation live in the Metric SLAs editor, under a disclosure.
  await page.getByRole('group', { name: 'Metric SLAs', exact: true }).locator('summary', { hasText: 'Provider-pinned metric SLAs' }).click()
  const criteria = page.locator('fieldset[aria-label="Provider-pinned metric SLAs"]')
  await criteria.getByRole('button', { name: 'Add provider-pinned SLA' }).click()
  await criteria.getByRole('combobox', { name: 'Pinned SLA 1 source', exact: true }).selectOption(source.id)
  await criteria.getByRole('combobox', { name: 'Pinned SLA 1 metric', exact: true }).selectOption('calls')
  await criteria.getByRole('combobox', { name: 'Pinned SLA 1 statistic', exact: true }).selectOption('sum')
  await criteria.getByText('Exact provider series', { exact: true }).click()
  const preview = criteria.getByRole('button', { name: 'Preview exact series for pinned SLA 1', exact: true })
  await preview.click()
  const choice = criteria.getByRole('button', { name: /^Use calls/ })
  await expect(choice).toBeVisible()
  await choice.click()
  await expect(criteria.getByLabel('Pinned SLA 1 provider metric ID', { exact: true })).toHaveValue('metrics:fixture')
  await criteria.getByRole('combobox', { name: 'Pinned SLA 1 evaluation operation', exact: true }).selectOption('sum')
  await preview.click()
  await expect(preview).toBeDisabled()
  await expect(choice).toHaveCount(0)
  allowSecond()
  await expect(choice).toBeVisible()
  await expect(preview).toBeEnabled()
  expect(previews).toBe(2)
  await criteria.getByRole('combobox', { name: 'Pinned SLA 1 metric', exact: true }).selectOption('cpu')
  await expect(criteria.getByRole('combobox', { name: 'Pinned SLA 1 statistic', exact: true })).toHaveValue('avg')
  await expect(criteria.getByRole('combobox', { name: 'Pinned SLA 1 evaluation operation', exact: true })).toHaveValue('')
  await expect(criteria.getByLabel('Pinned SLA 1 provider metric ID', { exact: true })).toHaveValue('')
})
