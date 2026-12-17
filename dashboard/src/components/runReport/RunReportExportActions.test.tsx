// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { downloadBlob } from '../../utils/fileUtils'
import RunReportExportActions from './RunReportExportActions'

vi.mock('../../utils/fileUtils', () => ({ downloadBlob: vi.fn().mockResolvedValue(undefined) }))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('RunReportExportActions', () => {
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

  it('exports the selected report lens as DOCX', async () => {
    const docx = new Blob(['PK'], { type: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document' })
    const downloadHTML = vi.fn()
    const downloadFormat = vi.fn().mockResolvedValue(docx)
    await act(async () => {
      root.render(<RunReportExportActions testId="run-1" lens="audit" testName="Quarterly Test" downloadHTML={downloadHTML} downloadFormat={downloadFormat} />)
    })
    const button = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(candidate => candidate.textContent?.includes('Editable Word'))!
    await act(async () => button.click())

    expect(downloadFormat).toHaveBeenCalledWith('run-1', 'audit', 'docx')
    expect(downloadBlob).toHaveBeenCalledWith(docx, 'Quarterly-Test-audit.docx')
    expect(downloadHTML).not.toHaveBeenCalled()
  })

  it('explains each export format by the review task it supports', async () => {
    await act(async () => {
      root.render(<RunReportExportActions testId="run-1" lens="engineer" downloadHTML={vi.fn()} downloadFormat={vi.fn()} />)
    })
    for (const label of ['Navigable HTML', 'Print-ready PDF', 'Editable Word', 'Data CSV', 'Analysis tables']) {
      expect(container.textContent).toContain(label)
    }
    expect(container.textContent).toContain('Browse sections and charts offline.')
    expect(container.textContent).toContain('section and metric values')
  })

  it('downloads interactive Light HTML dashboard for the selected lens', async () => {
    const htmlBlob = new Blob(['<html></html>'], { type: 'text/html' })
    const downloadFormat = vi.fn().mockResolvedValue(htmlBlob)
    await act(async () => {
      root.render(<RunReportExportActions testId="run-1" lens="engineer" testName="Checkout" downloadHTML={vi.fn()} downloadFormat={downloadFormat} />)
    })
    const button = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(candidate => candidate.textContent?.includes('Interactive dashboard (Light HTML)'))!
    await act(async () => button.click())
    expect(downloadFormat).toHaveBeenCalledWith('run-1', 'engineer', 'light_html')
    expect(downloadBlob).toHaveBeenCalledWith(htmlBlob, 'Checkout-engineer-light-dashboard.html')
  })

  it('downloads analysis tables as a ZIP bundle for the selected lens', async () => {
    const bundle = new Blob(['PK'], { type: 'application/zip' })
    const downloadFormat = vi.fn().mockResolvedValue(bundle)
    await act(async () => {
      root.render(<RunReportExportActions testId="run-1" lens="engineer" testName="Checkout" downloadHTML={vi.fn()} downloadFormat={downloadFormat} />)
    })
    const button = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(candidate => candidate.textContent?.includes('Analysis tables'))!
    await act(async () => button.click())
    expect(downloadFormat).toHaveBeenCalledWith('run-1', 'engineer', 'analysis_zip')
    expect(downloadBlob).toHaveBeenCalledWith(bundle, 'Checkout-engineer.zip')
  })

  it('exports the portable full results dataset without HARs by default and lets editors opt into HARs', async () => {
    const datasetZip = new Blob(['PK'], { type: 'application/zip' })
    const downloadDataset = vi.fn().mockResolvedValue(datasetZip)
    await act(async () => {
      root.render(
        <RunReportExportActions
          testId="run-1"
          lens="engineer"
          testName="Peak Checkout"
          downloadHTML={vi.fn()}
          downloadFormat={vi.fn()}
          downloadDataset={downloadDataset}
          canIncludeHar
        />,
      )
    })

    const checkbox = container.querySelector<HTMLInputElement>('input[type="checkbox"]')!
    expect(checkbox.checked).toBe(false)

    const datasetBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(candidate => candidate.textContent?.includes('Full results dataset'))!
    await act(async () => datasetBtn.click())
    expect(downloadDataset).toHaveBeenCalledWith('run-1', { includeHar: false })
    expect(downloadBlob).toHaveBeenCalledWith(datasetZip, 'Peak-Checkout-dataset.zip')

    await act(async () => {
      checkbox.click()
    })
    expect(checkbox.checked).toBe(true)

    await act(async () => datasetBtn.click())
    expect(downloadDataset).toHaveBeenCalledWith('run-1', { includeHar: true })
  })

  it('hides the browser HAR opt-in toggle when the user is not allowed to export HARs', async () => {
    await act(async () => {
      root.render(
        <RunReportExportActions
          testId="run-1"
          lens="executive"
          downloadHTML={vi.fn()}
          downloadFormat={vi.fn()}
          downloadDataset={vi.fn()}
          canIncludeHar={false}
        />,
      )
    })
    expect(container.querySelector('input[type="checkbox"]')).toBeNull()
    expect(container.textContent).toContain('Full results dataset (ZIP)')
  })
})
