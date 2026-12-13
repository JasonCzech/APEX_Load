import type { APIRequestContext } from '@playwright/test'

import { expect, test } from './support/liveRun'

// Export track EX3.7: a card added to a report keeps the view the reader set.
// The timeline is zoomed and narrowed to two lanes through the page's own view
// state (PT1.13's address keys), added with "Add to report", and composed to
// HTML by the report builder. The document must carry the window in the
// block's scope line and one captured figure per visible lane.

const READY_TIMEOUT_MS = 90_000
const TERMINAL_TIMEOUT_MS = 120_000
const TERMINAL = new Set(['COMPLETE', 'FAILED', 'ABORTED'])

async function waitForTerminal(request: APIRequestContext, testId: string): Promise<void> {
  const deadline = Date.now() + TERMINAL_TIMEOUT_MS
  while (Date.now() < deadline) {
    const response = await request.get(`/api/v1/tests/${testId}`)
    if (response.ok()) {
      const body = (await response.json()) as Record<string, unknown>
      const record = (body.test ?? body) as Record<string, unknown>
      if (TERMINAL.has(String(record.status ?? ''))) return
    }
    await new Promise(resolve => setTimeout(resolve, 500))
  }
  throw new Error('run did not terminalize')
}

async function waitForReport(request: APIRequestContext, testId: string): Promise<void> {
  const deadline = Date.now() + 90_000
  while (Date.now() < deadline) {
    if ((await request.get(`/api/v1/tests/${testId}/report`)).ok()) return
    await new Promise(resolve => setTimeout(resolve, 1_000))
  }
  throw new Error('report never became available')
}

test('report builder exports the zoomed timeline', async ({ request, page, seedLiveRun }) => {
  test.setTimeout(READY_TIMEOUT_MS + TERMINAL_TIMEOUT_MS + 180_000)
  await page.addInitScript(() => window.localStorage.setItem('apexload.featureFlags.runReport', 'true'))

  const run = await seedLiveRun({ label: 'tier0-report-builder', readyTimeoutMs: READY_TIMEOUT_MS })
  // Let the run record a few intervals before it stops, so a two-second window has samples.
  await new Promise(resolve => setTimeout(resolve, 6_000))
  expect((await request.post(`/api/v1/tests/${run.testId}/stop`)).ok(), 'stop must be accepted').toBeTruthy()
  await waitForTerminal(request, run.testId)
  await waitForReport(request, run.testId)

  // Two lanes, zoomed to the first two seconds from the run start.
  await page.goto(`/#/report/${run.testId}?section=performance&graphs=vusers,throughput&from=0&to=2000`)
  const timeline = page.getByRole('region', { name: 'Synchronized run timeline' })
  await expect(timeline.locator('[data-lane]')).toHaveCount(2, { timeout: 30_000 })

  await expect(page.getByRole('button', { name: 'Report draft', exact: true })).toBeVisible()
  await page.getByRole('button', { name: 'Add Synchronized timeline to report', exact: true }).click()
  const addDialog = page.getByRole('dialog', { name: 'Add to report' })
  await expect(addDialog).toBeVisible()
  await expect(addDialog.getByText(/Destination: This run’s working report draft · .*tier0-report-builder/)).toBeVisible()
  await expect(addDialog.getByRole('button', { name: 'Add & open builder', exact: true })).toBeEnabled()
  await expect(addDialog.getByRole('checkbox', { name: /Also record as a curated report finding/ })).toBeEnabled()
  await expect(addDialog.getByText('0:00:00–0:00:02 elapsed')).toBeVisible()
  await addDialog.getByLabel('Report draft name').fill('Zoomed performance review')
  await addDialog.getByLabel('Block title').fill('Opening two-second ramp')
  await addDialog.getByLabel(/Analyst note/).fill('Throughput tracked VUsers over the opening two-second window.')
  await addDialog.getByRole('button', { name: 'Add to report', exact: true }).click()
  await expect(addDialog).toBeHidden()
  await expect(page.getByText(/Added to “Zoomed performance review”/)).toBeVisible()
  await expect(page.getByRole('button', { name: 'Open report builder', exact: true })).toBeVisible()

  await page.getByRole('button', { name: 'Report draft (1)', exact: true }).click()
  const builder = page.getByRole('dialog', { name: 'Report builder' })
  await expect(builder).toBeVisible({ timeout: 30_000 })
  await expect(builder.getByLabel('Report draft name')).toHaveValue('Zoomed performance review')
  await expect(builder.getByRole('list', { name: 'Report blocks' }).getByRole('listitem')).toHaveCount(1)

  const composed = page.waitForResponse(response => response.url().includes(`/tests/${run.testId}/report/compose`) && response.request().method() === 'POST')
  await builder.getByRole('button', { name: 'Preview', exact: true }).click()
  const response = await composed
  expect(response.status()).toBe(200)
  const posted = response.request().postDataJSON() as { definition: { name: string; blocks: Array<{ block: string; title?: string; note?: string; view?: { graphs?: string[]; window?: { mode: string; from_ms?: number; to_ms?: number } } }> }; snapshots: Array<{ figures?: unknown[] }> }
  expect(posted.definition.name).toBe('Zoomed performance review')
  expect(posted.definition.blocks[0]).toMatchObject({
    block: 'card.timeline',
    title: 'Opening two-second ramp',
    note: 'Throughput tracked VUsers over the opening two-second window.',
    view: { graphs: ['vusers', 'throughput'], window: { mode: 'absolute', from_ms: 0, to_ms: 2000 } },
  })
  expect(posted.snapshots[0].figures).toHaveLength(2)

  const previewFrame = builder.locator('iframe[title="Report preview"]')
  await expect(previewFrame).toBeVisible({ timeout: 30_000 })
  const html = (await previewFrame.getAttribute('srcdoc')) || (await response.text())
  // The window starts at the first sample, which can be up to a second after the run start.
  const scope = /Window 0:00:0[01]–0:00:02 from run start/
  expect(html).toMatch(scope)
  expect(html).toContain('Opening two-second ramp')
  expect(html).toContain('Throughput tracked VUsers over the opening two-second window.')
  // One captured figure per visible lane, embedded as the server's re-encoded PNGs.
  expect(html.match(/<img data-chart-id="captured-\d+-\d+"/g) ?? []).toHaveLength(2)
  await expect(builder.frameLocator('iframe[title="Report preview"]').locator('.captured-scope', { hasText: scope })).toBeVisible()
  await expect(builder.frameLocator('iframe[title="Report preview"]').getByRole('heading', { name: 'Opening two-second ramp' })).toBeVisible()
  await expect(builder.frameLocator('iframe[title="Report preview"]').getByText('Throughput tracked VUsers over the opening two-second window.')).toBeVisible()
})
