import type { APIRequestContext, Page } from '@playwright/test'

import { expect, test } from './support/liveRun'

// Export track EX4.4: a report saved as a project template applies to another
// run of the project. The first run's timeline is zoomed and added to the
// report; "Save as template" keeps it with the full-run window (a template
// keeps relative windows only) and the draft autosaves. On a second run the
// template is offered under "Start from" and its blocks fill the outline; the
// composed preview renders it.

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

async function openBuilder(page: Page) {
  await page.getByRole('button', { name: 'Export report', exact: true }).click()
  await page.getByRole('button', { name: 'Build a report', exact: true }).click()
  const builder = page.getByRole('dialog', { name: 'Report builder' })
  await expect(builder).toBeVisible({ timeout: 30_000 })
  return builder
}

test('saved template applies to another run', async ({ request, page, seedLiveRun }) => {
  test.setTimeout(2 * (READY_TIMEOUT_MS + TERMINAL_TIMEOUT_MS) + 240_000)
  await page.addInitScript(() => window.localStorage.setItem('apexload.featureFlags.runReport', 'true'))

  const finishedRun = async (label: string) => {
    const run = await seedLiveRun({ label, readyTimeoutMs: READY_TIMEOUT_MS })
    await new Promise(resolve => setTimeout(resolve, 6_000))
    expect((await request.post(`/api/v1/tests/${run.testId}/stop`)).ok(), 'stop must be accepted').toBeTruthy()
    await waitForTerminal(request, run.testId)
    await waitForReport(request, run.testId)
    return run
  }
  const first = await finishedRun('tier0-report-template-a')
  const second = await finishedRun('tier0-report-template-b')
  const templateName = `Release review ${Date.now()}`

  // Run A: a zoomed timeline in the report, saved as a project template.
  await page.goto(`/#/report/${first.testId}?section=performance&graphs=vusers,throughput&from=0&to=2000`)
  const timeline = page.getByRole('region', { name: 'Synchronized run timeline' })
  await expect(timeline.locator('[data-lane]')).toHaveCount(2, { timeout: 30_000 })
  await page.getByRole('button', { name: 'Add Synchronized timeline to report', exact: true }).click()
  const addDialog = page.getByRole('dialog', { name: 'Add to report' })
  await expect(addDialog).toBeVisible()
  await addDialog.getByRole('button', { name: 'Add to report', exact: true }).click()
  await expect(addDialog).toBeHidden()
  let builder = await openBuilder(page)
  await expect(builder.getByTestId('report-draft-status')).toHaveText(/^Saved/, { timeout: 15_000 })

  const created = page.waitForResponse(response => response.url().includes('/api/v1/reports/definitions') && response.request().method() === 'POST')
  await builder.getByRole('button', { name: 'Save as template', exact: true }).click()
  await builder.getByLabel('Template name').fill(templateName)
  await builder.getByRole('button', { name: 'Save template', exact: true }).click()
  const createdResponse = await created
  expect(createdResponse.status()).toBe(201)
  const template = (await createdResponse.json()) as { project_id?: string; definition: { id: string; blocks: Array<{ block: string; view?: { window?: { mode: string } } }> }; revision: number }
  const templateProjectId = encodeURIComponent(template.project_id || 'default')
  try {
    expect(template.revision).toBe(1)
    expect(template.definition.blocks.find(block => block.block === 'card.timeline')?.view?.window).toEqual({ mode: 'full' })
    await expect(builder.getByText(/zoomed window was saved as the full run/)).toBeVisible()

    // The run's draft was stored for the run, not for the template.
    const draft = (await (await request.get(`/api/v1/tests/${first.testId}/report/draft`)).json()) as { revision: number; definition: { blocks: unknown[] } | null }
    expect(draft.revision).toBeGreaterThan(0)
    expect(draft.definition?.blocks.length).toBeGreaterThan(0)
    await builder.getByRole('button', { name: 'Close', exact: true }).click()

    // Run B: the template is offered under "Start from" and fills the outline.
    await page.goto(`/#/report/${second.testId}?section=performance`)
    await expect(timeline.locator('[data-lane]').first()).toBeVisible({ timeout: 30_000 })
    await expect(page.getByRole('button', { name: 'Add Synchronized timeline to report', exact: true })).toBeVisible({ timeout: 30_000 })
    builder = await openBuilder(page)
    const start = builder.getByLabel('Start from')
    await expect(start.locator('optgroup[label="This project’s templates"] option', { hasText: templateName })).toHaveCount(1)
    await start.selectOption({ label: templateName })
    const confirm = page.getByRole('button', { name: 'Replace blocks', exact: true })
    await expect(confirm).toBeVisible()
    await confirm.click()
    await expect(builder.getByRole('list', { name: 'Report blocks' }).getByRole('listitem')).toHaveCount(template.definition.blocks.length)
    await expect(builder.getByRole('button', { name: `Update template “${templateName}”` })).toBeEnabled()

    const composed = page.waitForResponse(response => response.url().includes(`/tests/${second.testId}/report/compose`) && response.request().method() === 'POST')
    await builder.getByRole('button', { name: 'Preview', exact: true }).click()
    const response = await composed
    expect(response.status()).toBe(200)
    const posted = response.request().postDataJSON() as { definition: { blocks: Array<{ block: string }> } }
    expect(posted.definition.blocks.map(block => block.block)).toEqual(template.definition.blocks.map(block => block.block))

    // The template renders by id on the run's report route as well.
    const byId = await request.get(`/api/v1/tests/${second.testId}/report?definition=${template.definition.id}`)
    expect(byId.status()).toBe(200)
  } finally {
    // Clean up so reruns stay under the project's template limit even if an assertion fails.
    expect((await request.delete(`/api/v1/reports/definitions/${template.definition.id}?project_id=${templateProjectId}&revision=${template.revision}`)).ok()).toBeTruthy()
  }
})
