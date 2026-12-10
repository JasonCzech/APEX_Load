// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ImportRunDatasetModal from './ImportRunDatasetModal'
import type { RunDatasetImportResponse } from '../types'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('ImportRunDatasetModal', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    vi.clearAllMocks()
  })

  it('submits the selected dataset ZIP with workspace scope, renders ModalDialog, and links Open results', async () => {
    const response: RunDatasetImportResponse = {
      test: {
        id: 'imported-run-1',
        ref_key: 'LOC-RUN-20261125-007',
        name: 'Renamed Alpha Peak',
        status: 'COMPLETE',
        groups: [],
        total_vusers: 10,
        duration: '1m',
        created_at: '2026-11-25T18:00:00Z',
        project_id: 'proj-beta',
      },
      imported_from: {
        imported_at: '2026-11-25T18:00:00Z',
        source_domain_name: 'Alpha Domain',
        source_project_name: 'Checkout',
        source_ref_key: 'ALPHA-RUN-1',
        format: 'apexload.run_dataset',
      },
      warnings: ['Imported archive includes redacted credentials.'],
    }
    const onImport = vi.fn().mockResolvedValue(response)
    const onImported = vi.fn()
    const onOpenReport = vi.fn()
    const onClose = vi.fn()

    await act(async () => {
      root.render(
        <ImportRunDatasetModal
          projectId="proj-beta"
          projectName="Beta Project"
          applicationId="app-beta"
          applicationName="Orders Service"
          releaseId="rel-beta"
          releaseName="Release 2026.12"
          onClose={onClose}
          onImport={onImport}
          onImported={onImported}
          onOpenReport={onOpenReport}
        />,
      )
    })

    const dialog = document.body.querySelector('[role="dialog"]')!
    expect(dialog.classList.contains('ux-modal-dialog')).toBe(true)
    expect(dialog.textContent).toContain('Beta Project')
    expect(dialog.textContent).toContain('Orders Service')
    expect(dialog.textContent).toContain('Release 2026.12')

    const fileInput = dialog.querySelector<HTMLInputElement>('input[type="file"]')!
    const zipFile = new File([new Uint8Array([0x50, 0x4b, 0x03, 0x04])], 'alpha-dataset.zip', { type: 'application/zip' })
    Object.defineProperty(fileInput, 'files', { value: [zipFile], configurable: true })
    await act(async () => {
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(dialog.textContent).toContain('alpha-dataset.zip')

    const nameInput = dialog.querySelector<HTMLInputElement>('input[type="text"]')!
    const valueSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
    await act(async () => {
      valueSetter?.call(nameInput, '  Renamed Alpha Peak  ')
      nameInput.dispatchEvent(new Event('input', { bubbles: true }))
      nameInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const form = dialog.querySelector('form')!
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })

    expect(onImport).toHaveBeenCalledWith(zipFile, {
      projectId: 'proj-beta',
      applicationId: 'app-beta',
      releaseId: 'rel-beta',
      name: 'Renamed Alpha Peak',
    })
    expect(onImported).toHaveBeenCalledWith(response)
    expect(dialog.textContent).toContain('LOC-RUN-20261125-007')
    expect(dialog.textContent).toContain('Alpha Domain')
    expect(dialog.textContent).toContain('Imported archive includes redacted credentials.')

    const openLink = Array.from(dialog.querySelectorAll<HTMLAnchorElement>('a')).find(a => a.textContent === 'Open results')!
    expect(openLink.getAttribute('href')).toContain('#/report/imported-run-1')
    expect(openLink.getAttribute('href')).toContain('projectId=proj-beta')
    expect(openLink.getAttribute('href')).toContain('applicationId=app-beta')
    expect(openLink.getAttribute('href')).toContain('releaseId=rel-beta')

    await act(async () => openLink.click())
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onOpenReport).toHaveBeenCalledWith('imported-run-1')
  })

  it('keeps the dialog open and surfaces API errors inside an alert banner on failed import', async () => {
    const onImport = vi.fn().mockRejectedValue(new Error('zip bomb rejected'))
    const onClose = vi.fn()

    await act(async () => {
      root.render(
        <ImportRunDatasetModal
          projectId="proj-beta"
          onClose={onClose}
          onImport={onImport}
        />,
      )
    })

    const dialog = document.body.querySelector('[role="dialog"]')!
    const fileInput = dialog.querySelector<HTMLInputElement>('input[type="file"]')!
    const zipFile = new File([new Uint8Array([0x50, 0x4b])], 'bad.zip', { type: 'application/zip' })
    Object.defineProperty(fileInput, 'files', { value: [zipFile], configurable: true })
    await act(async () => {
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const form = dialog.querySelector('form')!
    await act(async () => {
      form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })

    const alert = dialog.querySelector('[role="alert"]')!
    expect(alert.classList.contains('ux-alert-danger')).toBe(true)
    expect(alert.textContent).toContain('zip bomb rejected')
    expect(onClose).not.toHaveBeenCalled()
  })
})
