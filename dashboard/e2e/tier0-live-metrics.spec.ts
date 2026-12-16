import type { APIRequestContext } from '@playwright/test'

import { expect, test } from './support/liveRun'

// Tier-0 journey step S7 (docs/qa/E2E_SUITES.md): watching a run.
//
// The assertion that matters is that metrics ADVANCE, not that a panel renders.
// A dashboard frozen on a stale sample renders perfectly and is completely
// broken, and a spec that only checks "a number is displayed" passes for it.
// So this reads a counter twice and requires the second reading to exceed the
// first.
//
// This is the step most exposed to timing on a codebase with no fake clock, so
// it is written to the FLAKE_LOG policy's own advice: poll against a deadline
// rather than sleeping a fixed interval, and assert monotonic progress rather
// than exact values. A specific transaction count would be a guess about
// scheduling; "strictly more than before" is a property.

const READY_TIMEOUT_MS = 90_000
const ADVANCE_TIMEOUT_MS = 60_000
const TEST_TIMEOUT_MS = READY_TIMEOUT_MS + ADVANCE_TIMEOUT_MS + 60_000

/** Total completed transactions across the run, as the controller reports them. */
async function transactionCount(request: APIRequestContext, testId: string): Promise<number> {
  const response = await request.get(`/api/v1/tests/${testId}/metrics`)
  if (!response.ok()) return -1
  const body = (await response.json()) as Record<string, unknown>
  const metrics = (body.metrics ?? body) as Record<string, unknown>
  const total = metrics.total_transactions ?? metrics.transactions ?? metrics.total_requests
  return typeof total === 'number' ? total : -1
}

test('[U12] live metrics advance while a run is executing', async ({ request, seedLiveRun }) => {
  test.setTimeout(TEST_TIMEOUT_MS)

  const run = await seedLiveRun({ label: 'tier0-live-metrics', readyTimeoutMs: READY_TIMEOUT_MS })

  const first = await transactionCount(request, run.testId)
  expect(first, 'the controller must report a transaction count for a live run').toBeGreaterThanOrEqual(0)

  // Poll for a strictly greater reading. A fixed sleep either flakes when the
  // machine is loaded or wastes budget when it is not.
  const deadline = Date.now() + ADVANCE_TIMEOUT_MS
  let latest = first
  while (Date.now() < deadline && latest <= first) {
    await new Promise(resolve => setTimeout(resolve, 500))
    latest = await transactionCount(request, run.testId)
  }

  expect(
    latest,
    `transaction count did not advance from ${first} within ${ADVANCE_TIMEOUT_MS}ms — ` +
      'the run is executing but its metrics are frozen',
  ).toBeGreaterThan(first)
})

test('[U12] the run view renders live metrics for an executing run', async ({ page, seedLiveRun }) => {
  test.setTimeout(TEST_TIMEOUT_MS)

  const run = await seedLiveRun({ label: 'tier0-live-view', readyTimeoutMs: READY_TIMEOUT_MS })

  await page.goto(`/#/command-center/${run.testId}?view=wall`)

  // Assert on the run's own identity rather than on chrome: a shell that mounts
  // while the run's data call fails would satisfy a chrome-only assertion.
  await expect(
    page.getByRole('region', { name: 'Command center run controls' }).getByText('tier0-live-view-run', { exact: true }),
    'the run view must identify the run it was opened for',
  ).toBeVisible({ timeout: 30_000 })
  await expect(page.locator('[data-chart-id="latency"]')).toBeVisible({ timeout: 30_000 })
  await expect(page.locator('[data-chart-id="sla_misses"]')).toHaveCount(0)
})

test('live run with per-transaction SLA shows SLA misses chart and live compliance table', async ({ page, seedLiveRun }) => {
  test.setTimeout(TEST_TIMEOUT_MS)

  const run = await seedLiveRun({
    label: 'tier0-live-sla-view',
    readyTimeoutMs: READY_TIMEOUT_MS,
    transactionSla: {
      default_threshold_ms: 500,
      default_required_met_pct: 95,
      transactions: {
        Health: { threshold_ms: 500, required_met_pct: 95 },
      },
    },
  })

  await page.goto(`/#/command-center/${run.testId}?tab=diagnostics`)
  await expect(
    page.getByRole('region', { name: 'Command center run controls' }).getByText('tier0-live-sla-view-run', { exact: true }),
  ).toBeVisible({ timeout: 30_000 })
  const complianceRegion = page.getByRole('region', { name: 'Transaction SLA compliance', exact: true })
  await expect(complianceRegion).toBeVisible({ timeout: 30_000 })
  await expect(complianceRegion).toContainText('Health')
  await expect(complianceRegion).toContainText('500 ms')
  await expect(complianceRegion).toContainText('Script SLA')

  await page.getByRole('button', { name: 'Graph Wall', exact: true }).click()
  const slaChart = page.locator('[data-chart-id="sla_misses"]')
  await expect(slaChart).toBeVisible({ timeout: 30_000 })
  await expect(slaChart).toContainText('SLA misses (%)')
})

// Metric SLAs are judged once when the run ends. While it runs, the dashboard
// shows a provisional reading: it must say so, and the limit must be drawn on
// the chart that plots the judged value.
test('live run with a metric SLA shows its provisional status, its chart limit and the Command Center tab', async ({ page, seedLiveRun }) => {
  test.setTimeout(TEST_TIMEOUT_MS)

  const run = await seedLiveRun({
    label: 'tier0-live-metric-sla',
    readyTimeoutMs: READY_TIMEOUT_MS,
    goalConfig: {
      metric_slas: {
        additional: [{
          id: 'e2e-probe-total',
          family: 'network_latency',
          metric: 'probe_total_ms',
          unit: 'ms',
          statistic: 'max',
          comparator: 'lte',
          threshold: 5000,
          severity: 'warning',
          enabled: true,
        }],
      },
    },
  })

  await page.goto(`/#/command-center/${run.testId}?tab=metric_slas`)
  await expect(
    page.getByRole('region', { name: 'Command center run controls' }).getByText('tier0-live-metric-sla-run', { exact: true }),
  ).toBeVisible({ timeout: 30_000 })
  const heading = page.getByRole('heading', { name: /Metric SLAs so far/ }).first()
  await expect(heading, 'a run with a frozen metric SLA shows the live table').toBeVisible({ timeout: 60_000 })
  await expect(heading).toContainText('Provisional')
  const table = page.getByRole('region', { name: 'Metric SLAs so far table', exact: true }).first()
  await expect(table).toContainText('Maximum route probe total time at most 5000 ms')
  // The probe runs every few seconds; the row must leave "Not enough data yet"
  // for a judged, still provisional, status.
  await expect(table, 'the SLA is judged on live probes').toContainText('Within limit so far', { timeout: 90_000 })
  await expect(page.getByText(/Provisional: judged on the data collected so far/).first()).toBeVisible()

  await page.getByRole('button', { name: 'Graph Wall', exact: true }).click()
  await page.getByRole('tab', { name: /^Infrastructure/ }).click()
  const routeLatency = page.locator('[data-chart-id="network_latency"]')
  await expect(routeLatency).toBeVisible({ timeout: 30_000 })
  await expect(routeLatency, 'the limit is drawn on the Route Latency chart').toContainText('SLA ≤ 5,000 ms', { timeout: 30_000 })

  await page.getByRole('button', { name: 'OPS View', exact: true }).click()
  const tables = page.getByRole('region', { name: 'Command center run tables', exact: true })
  await tables.getByRole('tab', { name: 'Metric SLAs', exact: true }).click({ timeout: 60_000 })
  await expect(tables.getByRole('heading', { name: /Metric SLAs so far/ })).toBeVisible({ timeout: 30_000 })
})
