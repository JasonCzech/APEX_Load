import { test, expect, seedScript, login, json, idOf, editScenarioFromRow } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

// The goal worksheet's "Auto-calibrate scripts now": a dry run plans the
// probe, the author confirms the hosts it will reach, and the measured
// receipts appear as a results table. The calibrate-goal endpoint is answered
// by the page so no traffic is sent and no controller probe slot is used.
test('worksheet calibration plans, confirms the hosts and shows the measured receipts', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const script = await seedScript(request, workspace, 'Calibration_HTTP')
  const goal = { target_average_tps: 40, min_vusers: 2, max_vusers: 60, workload_shape_config: { goal_driven: { groups: { group_0: { target_tps: 40, art: { basis: 'manual', art_ms: 400 } } } } } }
  idOf(await json(await request.post('/api/v1/scenarios', { data: { project_id: workspace.projectId, application_id: workspace.applicationId, name: 'Calibration worksheet', duration: '5m', scenario_mode: 'goal_oriented', workload_shape_id: 'open-arrival-rate', goal_config: goal, groups: [{ name: 'orders', script_id: script, vusers: 2 }] } })))

  const probes: Array<Record<string, unknown>> = []
  await page.route('**/api/v1/scripts/*/calibrate-goal', async route => {
    const body = route.request().postDataJSON() as Record<string, unknown>
    probes.push(body)
    if (body.dry_run) {
      await route.fulfill({ json: { script_id: script, dry_run: true, content_revision: 'rev-1', target_hosts: ['orders.example.test'], steps: [{ step: 1, tps: 2, seconds: 20 }, { step: 2, tps: 7.2, seconds: 30 }] } })
      return
    }
    await route.fulfill({ json: { script_id: script, content_revision: 'rev-1', target_hosts: ['orders.example.test'], receipt: {
      group: body.group, transactions_per_iter: 1, warmup_iter_ms: 640, step1_tps: 2, step1_iter_ms: 400, step1_art_ms: 380, step2_tps: 7.2, step2_iter_ms: 520, step2_art_ms: 500,
      latency_slope_ms_per_tps: 23.1, projected_peak_iter_ms: 1250, peak_tps: 40, headroom_pct: 25, calibrated_cycle_ms: 1563, baseline_think_cushion_ms: 1163,
      recommended_peak_vusers: 71, recommended_start_vusers: 71, recommended_min_vusers: 8, recommended_max_vusers: 107, measured_by: 'editor',
    } } })
  })

  await page.goto(`/#/tests?view=library&${scopeQuery(workspace)}`)
  await page.reload()
  await editScenarioFromRow(page.locator('.scenario-library-table').getByRole('row').filter({ hasText: 'Calibration worksheet' }), 'Calibration worksheet')
  await page.getByLabel('Scenario builder steps').getByRole('button', { name: /^Run settings/ }).click()

  const toggle = page.getByRole('checkbox', { name: /Calibrate scripts before load starts/ })
  await expect(toggle).not.toBeChecked()
  await expect(page.getByLabel('Calibration headroom')).toBeDisabled()
  await page.getByRole('button', { name: 'Auto-calibrate scripts now' }).click()

  // Asking for the probe turns calibration on; nothing is sent until confirmed.
  const dialog = page.getByRole('dialog', { name: 'Send calibration traffic?' })
  await expect(dialog).toBeVisible()
  await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeFocused()
  await expect(dialog).toContainText('orders.example.test')
  await expect(dialog).toContainText('about 50 seconds')
  await expect(toggle).toBeChecked()
  expect(probes).toHaveLength(1)
  expect(probes[0]).toMatchObject({ group: 'orders', peak_tps: 40, max_vusers: 60, dry_run: true })

  await dialog.getByRole('button', { name: 'Send traffic and calibrate' }).click()
  await expect(dialog).toBeHidden()
  await expect(page.getByRole('status').filter({ hasText: 'Calibrated 1 group.' })).toBeVisible()
  expect(probes[1]).toMatchObject({ group: 'orders', expected_content_revision: 'rev-1', expected_target_hosts: ['orders.example.test'] })

  const results = page.getByRole('table', { name: 'Calibration results' })
  await expect(results.getByRole('columnheader', { name: /orders/ })).toContainText('Measured in the scenario editor')
  await expect(results.getByRole('row', { name: /Iteration time, step 1 to step 2/ })).toContainText('400 ms → 520 ms (+30%)')
  await expect(results.getByRole('row', { name: /Calibrated cycle/ })).toContainText('1.56 s')
  await expect(results.getByRole('row', { name: /Recommended starting VUsers/ })).toContainText('71')

  await page.getByRole('button', { name: 'Use recommended VUser bounds (8–107)' }).click()
  await expect(page.getByRole('status').filter({ hasText: 'Min VUsers set to 8 and max VUsers to 107' })).toBeVisible()
})

// A run's own choice of calibration, in the New Run page's Run timing card.
// The controller's window check answers with the time calibration is given,
// and that time is part of the window it clears.
test('a run turns calibration on in Run timing and its time is counted in the window', async ({ page }) => {
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)
  const request = page.context().request
  const workspace = await createWorkspace(request)
  const script = await seedScript(request, workspace, 'Calibration_Run_HTTP')
  const scenarioId = idOf(await json(await request.post('/api/v1/scenarios', { data: {
    project_id: workspace.projectId, application_id: workspace.applicationId, name: 'Calibration per run', duration: '5m', scenario_mode: 'goal_oriented',
    goal_config: { target_average_tps: 40, min_vusers: 2, max_vusers: 60 }, groups: [{ name: 'orders', script_id: script, vusers: 2 }],
  } })))
  const isPreflight = (response: { url(): string, request(): { method(): string, postDataJSON(): unknown } }, calibrates: boolean) =>
    response.request().method() === 'POST' && new URL(response.url()).pathname === '/api/v1/tests/preflight'
    && ((response.request().postDataJSON() as { intent?: string, goal_calibration?: boolean }).intent === 'immediate')
    && ((response.request().postDataJSON() as { goal_calibration?: boolean }).goal_calibration === true) === calibrates

  const without = page.waitForResponse(response => isPreflight(response, false) && response.ok())
  await page.goto(`/#/new-test?scenarioId=${scenarioId}&${scopeQuery(workspace)}`)
  await page.getByRole('combobox', { name: 'Release', exact: true }).selectOption(workspace.releaseId)
  const timing = page.getByRole('region', { name: 'Run timing' })
  const toggle = timing.getByRole('checkbox', { name: 'Calibrate scripts before load starts' })
  await expect(toggle).not.toBeChecked()
  await expect(timing.locator('#new-test-calibration-hint')).toContainText('Off.')
  const baseline = await (await without).json() as { candidate_window: { duration_seconds: number }, calibration_seconds?: number }
  expect(baseline.calibration_seconds || 0).toBe(0)

  const withCalibration = page.waitForResponse(response => isPreflight(response, true) && response.ok())
  await toggle.check()
  const preflight = await (await withCalibration).json() as { candidate_window: { duration_seconds: number }, calibration_seconds?: number }
  // One group: a warm-up, step 1 and step 2, about a minute.
  expect(preflight.calibration_seconds).toBeGreaterThanOrEqual(30)
  expect(preflight.candidate_window.duration_seconds).toBe(baseline.candidate_window.duration_seconds + (preflight.calibration_seconds || 0))
  await expect(timing.locator('#new-test-calibration-hint')).toContainText(/Adds up to \d.* before load starts/)
  await expect(timing.locator('#new-test-calibration-hint')).toContainText('This run only')
  await expect(timing).toContainText(/5m \+ up to .* calibration/)

  // The run is created with the choice, and calibrates though its scenario does not.
  const startNow = timing.getByRole('button', { name: 'Start now' })
  await expect(startNow).toBeEnabled({ timeout: 30_000 })
  const created = page.waitForResponse(response => response.request().method() === 'POST' && new URL(response.url()).pathname === '/api/v1/tests')
  await startNow.click()
  const createdResponse = await created
  expect(createdResponse.request().postDataJSON()).toMatchObject({ goal_calibration: true })
  const run = await json(createdResponse) as { id: string }
  const stored = await json(await request.get(`/api/v1/tests/${run.id}`)) as { goal_config?: { calibration?: { pre_run_mode?: string } } }
  expect(stored.goal_config?.calibration?.pre_run_mode).toBe('auto')
  await request.post(`/api/v1/tests/${run.id}/stop`)
  const scenario = await json(await request.get(`/api/v1/scenarios/${scenarioId}`)) as { goal_config?: { calibration?: unknown } }
  expect(scenario.goal_config?.calibration).toBeUndefined()
})
