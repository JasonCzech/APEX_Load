import { useState } from 'react'

import type { ReportLens } from '../../appRouting'
import { exportRunDatasetZip, safeDatasetSlug } from '../../utils/datasetExport'
import { downloadBlob } from '../../utils/fileUtils'
import { REPORT_LENS_LABELS } from './reportLensLabels'

interface Props {
  testId: string
  lens: ReportLens
  testName?: string
  downloadHTML: (id: string, lens: string) => Promise<Blob>
  downloadFormat: (id: string, lens: string, format: 'light_html' | 'pdf' | 'csv' | 'docx' | 'analysis_zip') => Promise<Blob>
  downloadDataset?: (id: string, options?: { includeHar?: boolean }) => Promise<Blob>
  canIncludeHar?: boolean
  embedded?: boolean
}

const formats = [
  { id: 'light_html', label: 'Interactive dashboard (Light HTML)', description: 'Self-contained tabbed Run Results view with top transactions and timeline.' },
  { id: 'html', label: 'Navigable HTML', description: 'Browse sections and charts offline.' },
  { id: 'pdf', label: 'Print-ready PDF', description: 'Share a paged review copy.' },
  { id: 'docx', label: 'Editable Word', description: 'Add review notes and sign-off.' },
  { id: 'csv', label: 'Data CSV', description: 'Use section and metric values in other tools.' },
  { id: 'analysis_zip', label: 'Analysis tables (ZIP)', description: 'Download row-based CSV tables and a data guide.' },
] as const

export default function RunReportExportActions({ testId, lens, testName, downloadHTML, downloadFormat, downloadDataset, canIncludeHar = false, embedded = false }: Props) {
  const [busy, setBusy] = useState<string>('')
  const [includeHar, setIncludeHar] = useState(false)
  const [error, setError] = useState('')

  const exportReport = async (format: 'light_html' | 'html' | 'pdf' | 'csv' | 'docx' | 'analysis_zip') => {
    setBusy(format)
    setError('')
    try {
      const blob = format === 'html'
        ? await downloadHTML(testId, lens)
        : await downloadFormat(testId, lens, format)
      const ext = format === 'analysis_zip' ? 'zip' : format === 'light_html' ? 'light-dashboard.html' : format
      const sep = format === 'light_html' ? '-' : '.'
      await downloadBlob(blob, `${safeDatasetSlug(testName, testId)}-${lens}${sep}${ext}`)
    } catch (error) {
      setError(error instanceof Error ? error.message : 'Unable to export report')
    } finally {
      setBusy('')
    }
  }

  const exportDataset = async () => {
    if (!downloadDataset) return
    setBusy('dataset')
    setError('')
    try {
      await exportRunDatasetZip(testId, downloadDataset, {
        testName,
        includeHar: Boolean(canIncludeHar && includeHar),
      })
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Unable to export dataset')
    } finally {
      setBusy('')
    }
  }

  const inner = (
    <>
      {!embedded && (
        <div className="run-report-section-heading">
          <div>
            <h2>Export</h2>
            <p>Download the {REPORT_LENS_LABELS[lens]} report in the format your audience reviews it in.</p>
          </div>
        </div>
      )}
      <div className="run-report-export-actions">
        {formats.map(format => (
          <button
            key={format.id}
            className="run-report-export-option"
            type="button"
            onClick={() => void exportReport(format.id)}
            disabled={Boolean(busy)}
          >
            <strong>{busy === format.id ? 'Exporting…' : format.label}</strong>
            <span>{format.description}</span>
          </button>
        ))}
        {downloadDataset && (
          <button
            className="run-report-export-option"
            type="button"
            onClick={() => void exportDataset()}
            disabled={Boolean(busy)}
          >
            <strong>{busy === 'dataset' ? 'Exporting…' : 'Full results dataset (ZIP)'}</strong>
            <span>Portable archive, telemetry, notes, RCA, and verdicts for another controller.</span>
          </button>
        )}
      </div>
      {downloadDataset && canIncludeHar && (
        <label className="run-report-dataset-har-toggle">
          <input
            type="checkbox"
            checked={includeHar}
            disabled={Boolean(busy)}
            onChange={event => setIncludeHar(event.currentTarget.checked)}
          />
          <span>Include scrubbed browser HARs</span>
        </label>
      )}
      {error && <div className="ux-alert ux-alert-danger" role="alert">{error}</div>}
    </>
  )

  if (embedded) {
    return <div className="run-report-export run-report-export--embedded">{inner}</div>
  }

  return (
    <section className="run-report-panel run-report-export">
      {inner}
    </section>
  )
}
