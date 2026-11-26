import { useEffect, useId, useRef, useState, type FormEvent } from 'react'
import DialogLayer from './ux/DialogLayer'
import { useModalDialog } from '../hooks/useModalDialog'
import type { RunDatasetImportResponse } from '../types'
import { getErrorMessage } from '../utils/errorUtils'
import { dialogBackdropProps } from './dialogBackdropProps'
import './ImportRunDatasetModal.css'

const SLOW_IMPORT_MS = 15_000

interface Props {
  projectId: string
  projectName?: string
  applicationId?: string
  applicationName?: string
  releaseId?: string
  releaseName?: string
  onClose: () => void
  onImport: (
    file: File,
    params: { projectId: string; applicationId?: string; releaseId?: string; name?: string },
  ) => Promise<RunDatasetImportResponse>
  onImported?: (result: RunDatasetImportResponse) => void
  onOpenReport?: (testId: string) => void
}

export default function ImportRunDatasetModal({
  projectId,
  projectName,
  applicationId,
  applicationName,
  releaseId,
  releaseName,
  onClose,
  onImport,
  onImported,
  onOpenReport,
}: Props) {
  const titleId = useId()
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const fileInputRef = useRef<HTMLInputElement | null>(null)
  const closedRef = useRef(false)
  const [selectedFile, setSelectedFile] = useState<File | null>(null)
  const [nameOverride, setNameOverride] = useState('')
  const [importing, setImporting] = useState(false)
  const [slowImport, setSlowImport] = useState(false)
  const [error, setError] = useState('')
  const [result, setResult] = useState<RunDatasetImportResponse | null>(null)

  useEffect(() => {
    closedRef.current = false
    return () => {
      closedRef.current = true
    }
  }, [])

  useEffect(() => {
    if (!importing) {
      setSlowImport(false)
      return undefined
    }
    const timer = window.setTimeout(() => setSlowImport(true), SLOW_IMPORT_MS)
    return () => window.clearTimeout(timer)
  }, [importing])

  const dismissLocked = importing && !slowImport
  const requestClose = () => {
    if (dismissLocked) return
    closedRef.current = true
    onClose()
  }

  useModalDialog({
    dialogRef,
    initialFocusRef: fileInputRef,
    onClose: dismissLocked ? undefined : requestClose,
  })

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault()
    if (importing) return
    if (!selectedFile) {
      setError('Select a results dataset ZIP file to import.')
      return
    }
    setImporting(true)
    setError('')
    try {
      const response = await onImport(selectedFile, {
        projectId,
        applicationId,
        releaseId,
        name: nameOverride.trim() || undefined,
      })
      if (closedRef.current) return
      setResult(response)
      onImported?.(response)
    } catch (cause: unknown) {
      if (closedRef.current) return
      setError(getErrorMessage(cause, 'Unable to import results dataset.'))
    } finally {
      if (!closedRef.current) {
        setImporting(false)
      }
    }
  }

  const provenance = result?.imported_from ?? result?.test.imported_from

  return (
    <DialogLayer>
      <div className="import-dataset-backdrop" {...dialogBackdropProps(requestClose)}>
        <div
          ref={dialogRef}
          className="import-dataset-modal"
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
        >
          <div className="import-dataset-header">
            <h3 id={titleId}>Import results dataset</h3>
            <button
              type="button"
              className="import-dataset-close"
              onClick={requestClose}
              disabled={dismissLocked}
              aria-label="Close"
            >
              ×
            </button>
          </div>

          {result ? (
            <div className="import-dataset-body">
              <p className="import-dataset-intro" role="status">
                Dataset imported into {projectName || projectId} as a new local run.
              </p>
              <dl className="import-dataset-scope">
                <div>
                  <dt>Imported run</dt>
                  <dd>{result.test.name}</dd>
                </div>
                {result.test.ref_key && (
                  <div>
                    <dt>Reference key</dt>
                    <dd>{result.test.ref_key}</dd>
                  </div>
                )}
                {provenance?.source_domain_name && (
                  <div>
                    <dt>Source domain</dt>
                    <dd>{provenance.source_domain_name}</dd>
                  </div>
                )}
                {provenance?.source_project_name && (
                  <div>
                    <dt>Source project</dt>
                    <dd>{provenance.source_project_name}</dd>
                  </div>
                )}
                {(provenance?.source_ref_key || provenance?.source_test_id) && (
                  <div>
                    <dt>Original run</dt>
                    <dd>{provenance.source_ref_key || provenance.source_test_id}</dd>
                  </div>
                )}
              </dl>
              {result.warnings && result.warnings.length > 0 && (
                <div className="import-dataset-warnings" role="note">
                  <strong>Import notes</strong>
                  <ul>
                    {result.warnings.map((warning, idx) => (
                      <li key={idx}>{warning}</li>
                    ))}
                  </ul>
                </div>
              )}
              <div className="import-dataset-actions">
                <button type="button" className="btn btn-secondary" onClick={requestClose}>
                  Close
                </button>
                {onOpenReport && (
                  <button
                    type="button"
                    className="btn btn-primary"
                    onClick={() => {
                      const importedId = result.test.id
                      requestClose()
                      onOpenReport(importedId)
                    }}
                  >
                    Open results
                  </button>
                )}
              </div>
            </div>
          ) : (
            <form className="import-dataset-body" onSubmit={event => { void handleSubmit(event) }}>
              <p className="import-dataset-intro">
                Upload a portable run dataset bundle (.zip) or legacy run archive (.zip). The imported run receives a fresh local run ID and stays offline as retained evidence.
              </p>
              <dl className="import-dataset-scope" aria-label="Target workspace">
                <div>
                  <dt>Project</dt>
                  <dd>{projectName || projectId}</dd>
                </div>
                {applicationName && (
                  <div>
                    <dt>Application</dt>
                    <dd>{applicationName}</dd>
                  </div>
                )}
                {releaseName && (
                  <div>
                    <dt>Release</dt>
                    <dd>{releaseName}</dd>
                  </div>
                )}
              </dl>
              <label className="import-dataset-field">
                <span>Dataset ZIP file</span>
                <input
                  ref={fileInputRef}
                  className="settings-input"
                  type="file"
                  accept=".zip,application/zip"
                  disabled={importing}
                  onChange={event => {
                    const nextFile = event.currentTarget.files?.[0] ?? null
                    setSelectedFile(nextFile)
                    setError('')
                  }}
                />
              </label>
              <label className="import-dataset-field">
                <span>Run name override (optional)</span>
                <input
                  className="settings-input"
                  type="text"
                  value={nameOverride}
                  disabled={importing}
                  placeholder="Keep original run name"
                  onChange={event => setNameOverride(event.currentTarget.value)}
                />
              </label>
              {error && <p className="run-report-error" role="alert">{error}</p>}
              <div className="import-dataset-actions">
                <button type="button" className="btn btn-secondary" onClick={requestClose} disabled={dismissLocked}>
                  Cancel
                </button>
                <button type="submit" className="btn btn-primary" disabled={importing || !selectedFile}>
                  {importing ? 'Importing…' : 'Import dataset'}
                </button>
              </div>
            </form>
          )}
        </div>
      </div>
    </DialogLayer>
  )
}
