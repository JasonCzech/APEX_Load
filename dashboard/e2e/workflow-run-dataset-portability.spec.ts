import { readFile } from 'node:fs/promises'
import type { APIRequestContext } from '@playwright/test'
import { test, expect, idOf, json, login, mutation, seedScript } from './support/workflow'
import { createWorkspace, scopeQuery } from './support/workspace'

const TERMINAL_STATUSES = new Set(['COMPLETE', 'FAILED', 'ABORTED'])

async function waitForTraffic(request: APIRequestContext, testId: string, timeoutMs: number): Promise<void> {
  const deadline = Date.now() + timeoutMs
  let lastStatus = ''
  while (Date.now() < deadline) {
    const response = await request.get(`/api/v1/tests/${testId}`)
    if (response.ok()) {
      const payload = (await response.json()) as { status?: string; live_metrics?: { total_transactions?: number } }
      lastStatus = payload.status || ''
      if (lastStatus === 'RUNNING' && (payload.live_metrics?.total_transactions ?? 0) > 0) {
        return
      }
      if (TERMINAL_STATUSES.has(lastStatus)) {
        throw new Error(`seeded run ${testId} reached ${lastStatus} before producing traffic`)
      }
    }
    await new Promise(resolve => setTimeout(resolve, 500))
  }
  throw new Error(`seeded run ${testId} did not record traffic within ${timeoutMs}ms (lastStatus=${lastStatus})`)
}

async function waitForTerminalAndArchive(request: APIRequestContext, testId: string, timeoutMs: number): Promise<string> {
  const deadline = Date.now() + timeoutMs
  let refKey = ''
  while (Date.now() < deadline) {
    const response = await request.get(`/api/v1/tests/${testId}`)
    if (response.ok()) {
      const payload = (await response.json()) as { status?: string; ref_key?: string }
      if (payload.ref_key) refKey = payload.ref_key
      if (payload.status && TERMINAL_STATUSES.has(payload.status)) {
        const manifest = await request.get(`/api/v1/tests/${testId}/archive/manifest`)
        if (manifest.ok()) return refKey
      }
    }
    await new Promise(resolve => setTimeout(resolve, 500))
  }
  throw new Error(`run ${testId} archive manifest did not become ready within ${timeoutMs}ms`)
}

test('exports a completed run dataset and imports it cleanly into another domain and project', async ({ page, baseURL }) => {
  test.setTimeout(180_000)
  await page.addInitScript(() => window.localStorage.setItem('apexload.featureFlags.runReport', 'true'))
  if (process.env.APEXLOAD_E2E_PROFILE === 'local-auth') await login(page)

  const request = page.context().request
  const sourceWs = await createWorkspace(request, { label: 'ds-src' })
  const targetWs = await createWorkspace(request, { label: 'ds-dst' })
  const scriptId = await seedScript(request, sourceWs, 'Dataset Export Script', baseURL!, '/api/v1/system/health')

  let srcTestId = ''
  let importedTestId = ''
  try {
    srcTestId = idOf(await json(await request.post('/api/v1/tests', {
      data: {
        name: 'Source Peak Run',
        duration: '3m',
        project_id: sourceWs.projectId,
        application_id: sourceWs.applicationId,
        release_id: sourceWs.releaseId,
        groups: [{ name: 'orders', script_id: scriptId, vusers: 2, ramp_up: '1s' }],
      },
    })))
    expect((await request.post(`/api/v1/tests/${srcTestId}/start`)).ok()).toBeTruthy()
    await waitForTraffic(request, srcTestId, 60_000)
    expect((await request.post(`/api/v1/tests/${srcTestId}/stop`)).ok()).toBeTruthy()
    const srcRefKey = await waitForTerminalAndArchive(request, srcTestId, 60_000)

    // Verify dataset export UI inside Run Report -> Export report.
    await page.goto(`/#/report/${srcTestId}?${scopeQuery(sourceWs)}`)
    await expect(page.getByRole('heading', { level: 2, name: 'Source Peak Run' })).toBeVisible({ timeout: 30_000 })
    await page.getByRole('button', { name: 'Export report', exact: true }).click()
    const exportRegion = page.getByRole('region', { name: 'Report export options' })
    await expect(exportRegion.getByRole('button', { name: /Full results dataset/ })).toBeVisible()
    const harCheckbox = exportRegion.getByRole('checkbox', { name: 'Include scrubbed browser HARs' })
    await expect(harCheckbox).toBeVisible()
    await expect(harCheckbox).not.toBeChecked()

    // Export dataset ZIP from Results Library details rail.
    await page.goto(`/#/results?${scopeQuery(sourceWs)}`)
    const srcRow = page.locator('tbody tr').filter({ hasText: 'Source Peak Run' })
    await expect(srcRow).toBeVisible({ timeout: 30_000 })
    await srcRow.click()
    const rail = page.getByTestId('results-right-rail')
    const exportDatasetBtn = rail.getByRole('button', { name: 'Export dataset', exact: true })
    await expect(exportDatasetBtn).toBeVisible({ timeout: 15_000 })

    const downloadPromise = page.waitForEvent('download')
    await exportDatasetBtn.click()
    const download = await downloadPromise
    const downloadPath = await download.path()
    expect(downloadPath).toBeTruthy()
    const zipBuffer = await readFile(downloadPath!)
    expect(zipBuffer.subarray(0, 2).toString('utf8')).toBe('PK')

    // Import dataset into completely different target domain/project/release.
    await page.goto(`/#/results?${scopeQuery(targetWs)}`)
    const importResultsBtn = page.getByRole('button', { name: 'Import results', exact: true })
    await expect(importResultsBtn).toBeVisible({ timeout: 30_000 })
    await importResultsBtn.click()

    const dialog = page.getByRole('dialog', { name: 'Import results dataset' })
    await expect(dialog).toBeVisible()
    await expect(dialog).toContainText(`${targetWs.label} project`)
    await dialog.locator('input[type="file"]').setInputFiles({
      name: 'source-peak-run-dataset.zip',
      mimeType: 'application/zip',
      buffer: zipBuffer,
    })
    await dialog.getByLabel('Run name override (optional)').fill('Imported Cross Domain Run')

    const importMutation = mutation(page, 'POST', '/api/v1/tests/import')
    await dialog.getByRole('button', { name: 'Import dataset', exact: true }).click()
    const importPayload = await json(await importMutation)
    importedTestId = idOf(importPayload, 'test')
    expect(importedTestId).not.toBe(srcTestId)
    await expect(dialog).toContainText(`${sourceWs.label} domain`)

    await dialog.getByRole('link', { name: 'Open results', exact: true }).click()
    await expect(page).toHaveURL(new RegExp(`#/report/${importedTestId}`))
    await expect(page.getByRole('heading', { level: 2, name: 'Imported Cross Domain Run' })).toBeVisible({ timeout: 30_000 })
    await expect(page.locator('.run-report-toolbar').getByText('Imported', { exact: true })).toBeVisible()
    await expect(page.getByRole('region', { name: 'Run outcome' })).toBeVisible({ timeout: 30_000 })

    await page.getByRole('tab', { name: 'Setup & evidence', exact: true }).click()
    const provenanceRegion = page.getByRole('region', { name: 'Import provenance' })
    await expect(provenanceRegion).toBeVisible()
    await expect(provenanceRegion).toContainText(`${sourceWs.label} domain`)
    await expect(provenanceRegion).toContainText(`${sourceWs.label} project`)
    await expect(provenanceRegion).toContainText(`${sourceWs.label} application`)
    await expect(provenanceRegion).toContainText(`${sourceWs.label} 1.0`)
    await expect(provenanceRegion).toContainText('apexload.run_dataset')
    if (srcRefKey) {
      await expect(provenanceRegion).toContainText(srcRefKey)
    }

    await page.goto(`/#/results?${scopeQuery(targetWs)}`)
    const importedRow = page.locator('tbody tr').filter({ hasText: 'Imported Cross Domain Run' })
    await expect(importedRow).toBeVisible({ timeout: 30_000 })
    await expect(importedRow.getByText('Imported', { exact: true })).toBeVisible()
  } finally {
    if (importedTestId) {
      await request.delete(`/api/v1/tests/${importedTestId}`).catch(() => {})
    }
    if (srcTestId) {
      await request.post(`/api/v1/tests/${srcTestId}/abort`).catch(() => {})
      await request.delete(`/api/v1/tests/${srcTestId}`).catch(() => {})
    }
    await request.delete(`/api/v1/scripts/${scriptId}`).catch(() => {})
  }
})
