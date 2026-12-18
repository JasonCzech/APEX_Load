import { expect, test } from './support/liveRun'

// A goal run's live throughput against its target, on the Graph Wall: the
// card, its calibration chip, the over/under bands and the table that says
// the same thing as the chart. The run is real; its history and goal settings
// are stood in so the windows are known.
test('Graph Wall shows target vs. achieved throughput with over and under windows', async ({ page, seedLiveRun }, testInfo) => {
  test.setTimeout(150_000)
  const run = await seedLiveRun({ label: 'command-goal-comparison' })
  const start = Date.now() - 40_000
  // 0–9 s on target, 10–19 s over, 20–29 s under (10 TPS target, ±10%).
  const rate = (second: number) => second < 10 ? 10 : second < 20 ? 14 : 6
  const history = Array.from({ length: 30 }, (_, second) => ({
    timestamp: new Date(start + second * 1000).toISOString(),
    active_vusers: 2,
    tps: rate(second),
    target_tps: 10,
    attempted_tps: rate(second),
    total_transactions: (second + 1) * 10,
    total_errors: 0,
    avg_response_ms: 50,
    error_pct: 0,
    p50_ms: 40,
    p90_ms: 55,
    p95_ms: 60,
    p99_ms: 65,
  }))
  await page.route(url => url.pathname === `/api/v1/tests/${run.testId}`, async route => {
    if (route.request().method() !== 'GET') return route.continue()
    const response = await route.fetch()
    const payload = await response.json()
    const started = new Date(start).toISOString()
    await route.fulfill({
      response,
      json: {
        ...payload,
        started_at: started,
        start_time: started,
        scenario_mode: 'goal_oriented',
        goal_config: { target_average_tps: 10, calibration: { groups: {} } },
        history,
        live_metrics: history[history.length - 1],
      },
    })
  })
  // Hold the page's stream open so engine samples do not replace the history.
  await page.routeWebSocket(url => url.pathname === `/api/v1/tests/${run.testId}/stream`, socket => {
    socket.onMessage(() => undefined)
  })
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto(`/#/command-center/${run.testId}`)
  const cockpit = page.locator('.command-center-page')
  await cockpit.getByRole('button', { name: 'Graph Wall', exact: true }).click()

  const card = cockpit.locator('[data-chart-id="goal_target_comparison"]')
  await expect(card).toBeVisible()
  await expect(card.getByRole('heading', { name: 'Target vs. achieved throughput' })).toBeVisible()
  await expect(card.getByTestId('goal-calibration-chip')).toContainText('Uncalibrated')
  await expect(card.getByTestId('goal-comparison-scope')).toHaveText('Whole run')
  // One window over (warning band) and one under (danger band).
  await expect(card.locator('.recharts-reference-area-rect')).toHaveCount(2)
  // In the three-column wall the card is about 300px wide: its tiles, notes
  // and table must fit inside it, not run under its clipped right edge.
  const horizontalOverflow = () => card.evaluate(element => element.scrollWidth - element.clientWidth)
  await expect.poll(horizontalOverflow).toBeLessThanOrEqual(1)

  await card.getByRole('button', { name: 'Show table', exact: true }).click()
  await expect(card.getByRole('button', { name: 'Show chart', exact: true })).toHaveAttribute('aria-pressed', 'true')
  const standings = card.locator('table tbody tr[data-standing]')
  await expect.poll(() => standings.evaluateAll(rows => new Set(rows.map(row => row.getAttribute('data-standing'))).size)).toBeGreaterThanOrEqual(3)
  // The table scrolls inside its own region, which the keyboard can reach.
  const tableRegion = card.getByRole('region', { name: /^Target vs\. achieved throughput table/ })
  await expect(tableRegion).toHaveAttribute('tabindex', '0')
  await expect.poll(horizontalOverflow).toBeLessThanOrEqual(1)
  await card.screenshot({ path: testInfo.outputPath('graph-wall-goal-comparison.png') })
})
