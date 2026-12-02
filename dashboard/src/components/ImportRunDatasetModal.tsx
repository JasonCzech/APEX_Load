import { useEffect, useRef, useState, type FormEvent, type MouseEvent } from 'react'
import { scopeAppViewToWorkspace, viewToLocationHash } from '../appRouting'
import type { RunDatasetImportResponse } from '../types'
import { getErrorMessage } from '../utils/errorUtils'
import ModalDialog from './ux/ModalDialog'
import './ImportRunDatasetModal.css'

const SLOW_IMPORT_MS = 15_000

function formatUploadBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${bytes} B`
}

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
  const fileInputRef = useRef<HTMLInputElement | null>(null)
  const closedRef = useRef(false)
  const [selectedFile, setSelectedFile] = useState<File | null>(null)
  const [nameOverride, setNameOverride] = useState('')
  const [importing, setImporting] = useState(false)
  const [slowImport, setSlowImport] = useState(false)
  const [elapsedSeconds, setElapsedSeconds] = useState(0)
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
      setElapsedSeconds(0)
      return undefined
    }
    const startedAt = Date.now()
    const slowTimer = window.setTimeout(() => setSlowImport(true), SLOW_IMPORT_MS)
    const tickTimer = window.setInterval(() => {
      setElapsedSeconds(Math.max(1, Math.floor((Date.now() - startedAt) / 1000)))
    }, 1000)
    return () => {
      window.clearTimeout(slowTimer)
      window.clearInterval(tickTimer)
    }
  }, [importing])

  const dismissLocked = importing && !slowImport
  const handleClose = () => {
    if (dismissLocked) return
    closedRef.current = true
    onClose()
  }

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
  const hasDirtyDraft = Boolean(!result && !importing && (selectedFile || nameOverride.trim()))
  const importedReportHref = result
    ? viewToLocationHash(
        scopeAppViewToWorkspace(
          { page: 'report', testId: result.test.id },
          { projectId, applicationId, releaseId },
        ),
      )
    : ''

  const handleOpenReportClick = (event: MouseEvent<HTMLAnchorElement>) => {
    if (!result || !onOpenReport) return
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) {
      return
    }
    event.preventDefault()
    const importedId = result.test.id
    handleClose()
    onOpenReport(importedId)
  }

  const footer = result ? (
    <div className="import-dataset-actions">
      <button type="button" className="btn btn-secondary" onClick={handleClose}>
        Close
      </button>
      {onOpenReport && (
        <a
          className="btn btn-primary"
          href={importedReportHref}
          onClick={handleOpenReportClick}
        >
          Open results
        </a>
      )}
    </div>
  ) : (
    <div className="import-dataset-actions">
      <button type="button" className="btn btn-secondary" onClick={handleClose} disabled={dismissLocked}>
        Cancel
      </button>
      <button type="submit" className="btn btn-primary" disabled={importing || !selectedFile}>
        {importing ? (elapsedSeconds > 0 ? `Importing… (${elapsedSeconds}s)` : 'Importing…') : 'Import dataset'}
      </button>
    </div>
  )

  return (
    <ModalDialog
      open
      title="Import results dataset"
      headerTag="h3"
      size="md"
      busy={dismissLocked}
      hasUnsavedChanges={hasDirtyDraft}
      discardTitle="Discard dataset selection"
      discardMessage="Discard the selected dataset ZIP and close this dialog?"
      initialFocusRef={fileInputRef}
      onClose={handleClose}
      onSubmit={result ? undefined : (event => { void handleSubmit(event) })}
      bodyClassName="import-dataset-body"
      footer={footer}
    >
      {result ? (
        <>
          <div className="ux-alert ux-alert-success" role="status">
            Dataset imported into <strong>{projectName || projectId}</strong> as a new local run.
          </div>
          <dl className="import-dataset-scope">
            <div>
              <dt>Imported run</dt>
              <dd>{result.test.name}</dd>
            </div>
            {result.test.ref_key && (
              <div>
                <dt>Reference key</dt>
                <dd><code>{result.test.ref_key}</code></dd>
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
                <dd><code>{provenance.source_ref_key || provenance.source_test_id}</code></dd>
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
        </>
      ) : (
        <>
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
            {selectedFile && (
              <span className="import-dataset-file-meta">
                Selected: <code>{selectedFile.name}</code> · {formatUploadBytes(selectedFile.size)}
              </span>
            )}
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
          {importing && (
            <p className="import-dataset-progress" role="status" aria-live="polite">
              Verifying archive hashes, rebuilding Parquet tables, and indexing run evidence{elapsedSeconds > 0 ? ` (${elapsedSeconds}s elapsed)` : ''}…
            </p>
          )}
          {error && (
            <div className="ux-alert ux-alert-danger" role="alert">
              {error}
            </div>
          )}
        </>
      )}
    </ModalDialog>
  )
}
