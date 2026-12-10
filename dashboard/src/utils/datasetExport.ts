import { isDesktopSurface } from '../desktop/desktopBridge'
import { saveApiResourceViaBridge, startDesktopBrowserDownload } from '../desktop/desktopFiles'
import { hasDesktopApiCapability } from '../hooks/apiClient'
import { downloadBlob } from './fileUtils'

export function safeDatasetSlug(value: string | undefined, fallback: string): string {
  return (value || fallback).trim().replace(/[^A-Za-z0-9._-]+/g, '-').replace(/^-+|-+$/g, '') || fallback
}

export function runDatasetFilename(testId: string, testName?: string): string {
  return `${safeDatasetSlug(testName, testId)}-dataset.zip`
}

export async function exportRunDatasetZip(
  testId: string,
  downloadDataset: (id: string, options?: { includeHar?: boolean }) => Promise<Blob>,
  options?: { testName?: string; includeHar?: boolean },
): Promise<void> {
  const filename = runDatasetFilename(testId, options?.testName)
  const includeHar = Boolean(options?.includeHar)
  const resourcePath = `/api/v1/tests/${encodeURIComponent(testId)}/dataset${includeHar ? '?include=har' : ''}`
  const nativeOutcome = await saveApiResourceViaBridge(resourcePath, filename)
  if (nativeOutcome !== 'unavailable') return
  if (!isDesktopSurface() && hasDesktopApiCapability()) {
    await startDesktopBrowserDownload(resourcePath, filename)
    return
  }
  const blob = await downloadDataset(testId, { includeHar })
  await downloadBlob(blob, filename)
}
