import { ImportConversionDetails } from './ImportConversionDetails'
import { importSourceName } from '../appTopbar'
import ImportWorkflowGuide from './ImportWorkflowGuide'
import ImportDropzone from './ImportDropzone'
import ImportIssueWorkspace from './ImportIssueWorkspace'
import { useHasTopbarContributionProvider } from '../hooks/TopbarContributionProvider'
import { groupImportWorkspaceIssues, type ImportWorkspaceIssue } from './importIssueWorkspaceModel'
import {
  type ImportCoverageData,
  useImportReviewRailHost,
  usePublishImportCoverage,
  usePublishImportReviewRail,
} from './importRightRailState'
import { useEffect, useMemo, useRef, useState } from 'react'

import { useAsyncTask } from '../hooks/useAsyncTask'
import { useApi } from '../hooks/useApi'
import { type OracleEBusinessReviewResponse } from '../types/scriptImports'
import { getErrorMessage } from '../utils/errorUtils'
import { validateImportFilesTotalSize, validateUtf8PayloadByteSize } from '../utils/importSizeLimits'
import { type IssueDetailSeverity } from './IssueDetailsDialog'
import './SampleScriptImport.css'
import './ScriptImportReview.css'

interface Props {
  projectId?: string
  onClose?: () => void
  onOperationBusyChange?: (busy: boolean) => void
}

const packageOptions = [
  { value: '', label: 'Auto-detect package' },
  { value: 'oracle_web', label: 'Oracle E-Business Web' },
  { value: 'siebel_web', label: 'Siebel Web' },
  { value: 'oracle_nca', label: 'Oracle NCA / Forms' },
  { value: 'web_http_html', label: 'Generic Web HTTP/HTML' },
]

export default function OracleEBusinessReviewImport({ projectId, onClose, onOperationBusyChange }: Props) {
  const api = useApi()
  const hasTopbar = useHasTopbarContributionProvider()
  const reviewTask = useAsyncTask<OracleEBusinessReviewResponse>()
  const [name, setName] = useState('')
  const [packageName, setPackageName] = useState('')
  const [sourceText, setSourceText] = useState('')
  const [files, setFiles] = useState<Array<{ name: string; content: string }>>([])
  const [supportNotes, setSupportNotes] = useState<string[]>([])
  const [messageError, setMessageError] = useState('')
  const [readingFiles, setReadingFiles] = useState(false)
  const fileReadGeneration = useRef(0)
  const operationBusy = reviewTask.pending || readingFiles
  const resetReview = reviewTask.reset

  const invalidateReview = () => {
    resetReview()
    setMessageError('')
  }

  useEffect(() => {
    resetReview()
    setFiles([])
    setSourceText('')
    setName('')
    setPackageName('')
    setMessageError('')
    setReadingFiles(false)
    return () => { fileReadGeneration.current += 1 }
  }, [projectId, resetReview])

  useEffect(() => {
    onOperationBusyChange?.(operationBusy)
    return () => onOperationBusyChange?.(false)
  }, [onOperationBusyChange, operationBusy])

  useEffect(() => {
    let cancelled = false
    api.getOracleEBusinessSupportMatrix()
      .then(response => { if (!cancelled) setSupportNotes(response.notes || []) })
      .catch(() => { if (!cancelled) setSupportNotes([]) })
    return () => { cancelled = true }
  }, [api])

  const handleFiles = async (nextFiles: FileList | readonly File[] | null) => {
    if (!nextFiles?.length || operationBusy) return
    const selectedFiles = Array.from(nextFiles)
    const sizeCheck = validateImportFilesTotalSize('oracle', selectedFiles, 'Review files')
    if (!sizeCheck.ok) {
      setMessageError(sizeCheck.message)
      return
    }
    const sourceTextBytes = new TextEncoder().encode(sourceText).byteLength
    const incomingBytes = selectedFiles.reduce((sum, file) => sum + (file.size || 0), 0)
    const combinedCheck = validateUtf8PayloadByteSize('oracle', sourceTextBytes + incomingBytes, 'Review source text and files')
    if (!combinedCheck.ok) {
      setMessageError(combinedCheck.message)
      return
    }
    const generation = ++fileReadGeneration.current
    invalidateReview()
    setReadingFiles(true)
    try {
      const loaded = await Promise.all(selectedFiles.map(async file => ({ name: file.name, content: await file.text() })))
      if (generation !== fileReadGeneration.current) return
      setFiles(loaded)
    } catch (error: unknown) {
      if (generation !== fileReadGeneration.current) return
      setMessageError(getErrorMessage(error, 'Unable to read review source file.'))
    } finally {
      if (generation === fileReadGeneration.current) setReadingFiles(false)
    }
  }

  const handleReview = async () => {
    if (operationBusy) return
    if (!sourceText.trim() && files.length === 0) {
      setMessageError('Provide source text or upload at least one review file.')
      return
    }
    const payload = {
      project_id: projectId,
      name: name || undefined,
      package: packageName || undefined,
      source_text: sourceText || undefined,
      files,
    }
    const payloadCheck = validateUtf8PayloadByteSize('oracle', new TextEncoder().encode(JSON.stringify(payload)).byteLength, 'Review request payload')
    if (!payloadCheck.ok) {
      setMessageError(payloadCheck.message)
      return
    }
    setMessageError('')
    try {
      await reviewTask.run(async () => api.reviewOracleEBusiness(payload), { clearValue: true })
    } catch {
      // useAsyncTask owns the error and discards stale project responses.
    }
  }

  const railHost = useImportReviewRailHost()
  const offloadToRail = railHost.hosted
  const review = reviewTask.value
  const oracleCoverage = useMemo<ImportCoverageData>(() => ({
    subtitle: 'Enterprise package inspection for Oracle E-Business, Siebel Web, and Oracle NCA / Forms',
    supportedProtocols: ['Review-only diagnostics (handoff to HTTP / HAR / LoadRunner importers)'],
    sections: [
      {
        key: 'supported',
        tone: 'info',
        title: 'Inspected signals',
        unitSingular: 'signal',
        unitPlural: 'signals',
        preview: 'ICX tickets, NCA/Forms markers, Siebel SWE correlation candidates, execution posture',
        items: [
          { id: 'oracle-web', label: 'Oracle E-Business Web', detail: 'Detects ICX session tickets, OA_HTML paths, and state tokens' },
          { id: 'siebel-web', label: 'Siebel Web', detail: 'Flags SWEC / SRN / SWE correlated parameters and view state' },
          { id: 'oracle-nca', label: 'Oracle NCA / Forms', detail: 'Identifies Forms applet / NCA session framing and runner limits' },
        ],
      },
    ],
    notes: supportNotes,
  }), [supportNotes])
  usePublishImportCoverage(oracleCoverage)

  const reviewIssues: ImportWorkspaceIssue[] = (review?.review_sections || []).flatMap(section => {
    const severity = ['blocker', 'error', 'warning', 'info'].includes(section.severity || '')
      ? section.severity as IssueDetailSeverity
      : 'info'
    const items = section.items?.length ? section.items : [section.summary || 'Review this source finding.']
    return items.map((item, index) => ({
      id: `${section.key}-${index}`,
      severity,
      title: section.title,
      description: item,
      source: section.summary && section.summary !== item ? section.summary : undefined,
    }))
  })
  const groupedReviewIssueCount = groupImportWorkspaceIssues(reviewIssues).length
  const sourceDetailsFacts = review ? [
    { label: 'Files', value: review.source_summary?.files ?? files.length },
    { label: 'Bytes', value: review.source_summary?.bytes ?? sourceText.length },
    { label: 'Posture', value: (review.execution_posture?.posture || 'review').replace(/_/g, ' ') },
    { label: 'Suggestions', value: review.repair_suggestions?.length || 0 },
  ] : []

  usePublishImportReviewRail(
    'host',
    offloadToRail && review
      ? {
          active: true,
          activeReviewTab: 'review',
          readiness: {
            tone: groupedReviewIssueCount > 0 ? 'warning' : 'info',
            headline: 'Review-only diagnostic pack',
            summaryText: `${(review.package || 'Unknown package').replace(/_/g, ' ')} · ${(review.execution_posture?.posture || 'review only').replace(/_/g, ' ')}`,
            blockers: reviewIssues.filter(issue => issue.severity === 'blocker' || issue.severity === 'error').length,
            warnings: reviewIssues.filter(issue => issue.severity === 'warning').length,
            notes: reviewIssues.filter(issue => issue.severity === 'info').length,
          },
          referenceSection: {
            extraContent: (
              <ImportConversionDetails
                title="Source details"
                description="Source inventory from this review. Execution posture and required follow-up are shown separately."
                facts={sourceDetailsFacts}
              />
            ),
          },
        }
      : null,
    [offloadToRail, Boolean(review), groupedReviewIssueCount, review?.package, review?.execution_posture?.posture, reviewIssues.length, files.length, sourceText.length],
  )

  return (
    <div className="sample-import">
      <div className="sample-import-header">
        <div>
          <h2 className={hasTopbar ? 'sr-only' : undefined}>{importSourceName('oracle_ebusiness_review')}</h2>
          {(!offloadToRail || !review) && (
            <p className="sample-import-subtitle">Review packaged enterprise app sources for package signals, correlation candidates, execution posture, and evidence requirements.</p>
          )}
        </div>
        {onClose && <button className="btn btn-secondary" type="button" disabled={operationBusy} onClick={onClose}>Back</button>}
      </div>

      {(!offloadToRail || !review) && (
        <ImportWorkflowGuide stage={review ? 'review' : 'source'} reviewOnly />
      )}

      <details className="import-source-setup" open={!review}>
      <summary>Source & review options — changing these requires a new review</summary>
      <fieldset className="sample-import-card import-operation-gate" disabled={operationBusy} aria-label="Review source" aria-busy={operationBusy}>
        <div className="sample-import-grid two-col">
          <label className="sample-import-field" data-help-topic="import.script_name">
            <span>Review Name</span>
            <input value={name} onChange={event => { invalidateReview(); setName(event.target.value) }} placeholder="Oracle checkout review" />
          </label>
          <label className="sample-import-field" data-help-topic="import.oracle_package">
            <span>Package</span>
            <select value={packageName} onChange={event => { invalidateReview(); setPackageName(event.target.value) }}>
              {packageOptions.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
            </select>
          </label>
          <label className="sample-import-field sample-import-span-2" data-help-topic="import.oracle_source">
            <span>Source Text</span>
            <textarea value={sourceText} onChange={event => { invalidateReview(); setSourceText(event.target.value) }} rows={12} spellCheck={false} placeholder="Paste HAR excerpts, source snippets, exported steps, URLs, or notes for review." />
          </label>
          <div className="sample-import-field sample-import-span-2" data-help-topic="import.oracle_source">
            <span>Source Files</span>
            <ImportDropzone
              multiple
              accept=".txt,.log,.json,.har,.js,.xml,.html,.htm,text/plain,application/json,text/xml,application/xml"
              file={null}
              onFile={() => {}}
              onFiles={nextFiles => { void handleFiles(nextFiles) }}
              dropHint={files.length ? `${files.length} supporting file${files.length === 1 ? '' : 's'} attached` : 'Drop Oracle source files, HAR excerpts, or logs here'}
              disabled={operationBusy}
              workingLabel={readingFiles ? 'Reading files…' : undefined}
            />
            <small>{files.length ? files.map(file => file.name).join(', ') : 'Optional supporting files for review'}</small>
          </div>
          {files.length > 0 && <button className="btn btn-secondary" type="button" onClick={() => { invalidateReview(); setFiles([]) }}>Remove source files</button>}
        </div>
      </fieldset>
      <div className="sample-import-actions">
        <button className="btn btn-primary btn-lg" type="button" onClick={handleReview} disabled={operationBusy || (!sourceText.trim() && files.length === 0)}>
          {reviewTask.pending ? <><span className="spinner" /> Reviewing…</> : 'Run Review'}
        </button>
      </div>
      </details>

      {readingFiles && <p role="status">Reading source files…</p>}

      {(messageError || reviewTask.error) && <div className="sample-import-error" role="alert">{messageError || reviewTask.error}</div>}

      {supportNotes.length > 0 && !review && !offloadToRail && (
        <div className="sample-import-card">
          <div className="sample-import-section-header">
            <div>
              <h3>Review notes</h3>
              <p>{supportNotes.join(' ')}</p>
            </div>
          </div>
        </div>
      )}

      {review && (
        <div className="sample-import-result">
          <div className="script-import-review">
            <div className="script-import-review-header">
              <div>
                <h3>{review.name || 'Review Pack'}</h3>
                <p>
                  {(review.package || 'Unknown package').replace(/_/g, ' ')} · {(review.status || 'Review required').replace(/_/g, ' ')} · Execution posture: {(review.execution_posture?.posture || 'review only').replace(/_/g, ' ')}
                </p>
              </div>
              {onClose && (
                <button type="button" className="btn btn-secondary btn-sm" onClick={onClose}>
                  Choose an importer
                </button>
              )}
            </div>
            <p className="import-settings-hint" role="status">
              Review only — this report inspects enterprise package signals without creating a script. Use an executable importer to create a draft and attach replay evidence.
            </p>
            {!offloadToRail && (
              <ImportConversionDetails title="Source details" description="Source inventory from this review. Execution posture and required follow-up are shown separately." facts={sourceDetailsFacts} />
            )}
            <ImportIssueWorkspace issues={reviewIssues} navigableTabs={['review']} />
            {review.next_actions?.length ? (
              <div className="script-import-review-unsupported">
                <h4>Next actions</h4>
                <ul>{review.next_actions.map(action => <li key={action}>{action}</li>)}</ul>
              </div>
            ) : null}
          </div>
        </div>
      )}
    </div>
  )
}
