import type { APIRequestContext } from '@playwright/test'

import { expect, test } from './support/liveRun'

// Export track EX6.2: the composer's edit layout is retired. Commentary is
// edited in the report builder beside the block that prints it, saved through
// the annotations route, and the PDF is composed from the same request as the
// preview. The run's report starts from the built-in Executive definition,
// whose sections print the title, author, narrative and analyst assessment.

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

test('commentary edited in the builder appears in the PDF', async ({ request, page, seedLiveRun }) => {
  test.setTimeout(READY_TIMEOUT_MS + TERMINAL_TIMEOUT_MS + 180_000)
  await page.addInitScript(() => window.localStorage.setItem('apexload.featureFlags.runReport', 'true'))

  const run = await seedLiveRun({ label: 'tier0-report-commentary', readyTimeoutMs: READY_TIMEOUT_MS })
  expect((await request.post(`/api/v1/tests/${run.testId}/stop`)).ok(), 'stop must be accepted').toBeTruthy()
  await waitForTerminal(request, run.testId)
  await waitForReport(request, run.testId)

  const stamp = Date.now()
  const title = `Commentary PDF review ${stamp}`
  const author = `Analyst ${stamp}`
  const narrative = `Checkout held its target under peak load (${stamp}).`

  await page.goto(`/#/report/${run.testId}?lens=executive`)
  await page.getByRole('button', { name: 'Export report', exact: true }).click()
  await page.getByRole('button', { name: 'Build a report', exact: true }).click()
  const builder = page.getByRole('dialog', { name: 'Report builder' })
  await expect(builder).toBeVisible({ timeout: 30_000 })

  // The built-in Executive report: its sections print the commentary.
  await builder.getByLabel('Start from').selectOption({ value: 'builtin:executive' })
  const replace = page.getByRole('button', { name: 'Replace blocks', exact: true })
  if (await replace.isVisible().catch(() => false)) await replace.click()
  const commentary = builder.getByTestId('report-commentary')
  await expect(commentary.getByRole('heading', { name: 'Executive commentary' })).toBeVisible({ timeout: 15_000 })

  // Title and author belong to the report; the narrative and the assessment sit beside their blocks.
  await commentary.getByLabel('Report title', { exact: true }).fill(title)
  await commentary.getByLabel('Prepared by', { exact: true }).fill(author)
  const blocks = builder.getByRole('list', { name: 'Report blocks' })
  // By role, not label text: the summary opens prefilled from the run's generated basis, and a
  // label's text includes its textarea's value, so the label no longer reads "Executive summary".
  await blocks.getByRole('textbox', { name: 'Executive summary', exact: true }).fill(narrative)
  await blocks.getByRole('combobox', { name: 'Analyst assessment', exact: true }).selectOption('Conditional Pass')
  await blocks.getByRole('textbox', { name: 'Verdict explanation', exact: true }).fill('One retry storm to watch.')

  const saved = page.waitForResponse(response => response.url().includes(`/tests/${run.testId}/report/annotations`) && response.request().method() === 'PUT')
  await commentary.getByRole('button', { name: 'Save commentary', exact: true }).click()
  expect((await saved).status()).toBe(200)
  await expect(commentary.getByText('Commentary saved.')).toBeVisible()

  // The preview is the composed HTML, with the saved commentary.
  const previewed = page.waitForResponse(response => response.url().includes(`/tests/${run.testId}/report/compose?format=html`) && response.request().method() === 'POST')
  await builder.getByRole('button', { name: 'Preview', exact: true }).click()
  const preview = await previewed
  expect(preview.status()).toBe(200)
  // The page reads the compose answer as a blob, which Chromium does not keep for
  // response.text(); the same request, replayed, returns the document the preview shows.
  const composedHtml = await request.post(preview.url(), { data: preview.request().postDataJSON() })
  expect(composedHtml.status()).toBe(200)
  const html = await composedHtml.text()
  expect(html).toContain(title)
  expect(html).toContain(`Prepared by ${author}`)
  expect(html).toContain(narrative)
  expect(html).toContain('Analyst assessment: Conditional Pass')
  await expect(builder.frameLocator('iframe[title="Report preview"]').getByRole('heading', { name: title })).toBeVisible()

  // The PDF is the same request: printed from that document by Chromium, or
  // written by the built-in renderer, whose text streams are not compressed.
  const composedPdf = page.waitForResponse(response => response.url().includes(`/tests/${run.testId}/report/compose?format=pdf`) && response.request().method() === 'POST')
  const download = page.waitForEvent('download')
  await builder.getByRole('button', { name: 'Download PDF', exact: true }).click()
  const pdfResponse = await composedPdf
  expect(pdfResponse.status()).toBe(200)
  expect(pdfResponse.headers()['content-type']).toContain('application/pdf')
  expect(pdfResponse.request().postDataJSON().definition).toEqual(preview.request().postDataJSON().definition)
  // The downloaded file is the PDF the response carried (read from disk, as the body is a blob).
  const pdfStream = await (await download).createReadStream()
  const pdfChunks: Buffer[] = []
  for await (const chunk of pdfStream) pdfChunks.push(Buffer.from(chunk))
  const pdf = Buffer.concat(pdfChunks).toString('latin1')
  expect(pdf.startsWith('%PDF')).toBe(true)
  if (pdf.includes(') Tj ET')) {
    expect(pdf).toContain(`(${title}) Tj`)
    expect(pdf).toContain(`Prepared by: ${author}`)
  } else {
    test.info().annotations.push({ type: 'pdf', description: 'Chromium printed the composed HTML; its text is font-encoded, so the commentary is checked in that HTML.' })
  }
  expect((await download).suggestedFilename()).toMatch(/\.pdf$/)

  // The page's own commentary reads the saved text.
  const stored = (await (await request.get(`/api/v1/tests/${run.testId}/report/annotations?profile=executive`)).json()) as { annotations: { title: string; prepared_by: string; executive_narrative: string; verdict_override?: string } }
  expect(stored.annotations).toMatchObject({ title, prepared_by: author, executive_narrative: narrative, verdict_override: 'Conditional Pass' })
})
