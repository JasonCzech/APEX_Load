import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { API_ORIGIN, ApiError } from '../hooks/apiClient'
import { useNavigationGuardRunner, useUnsavedWorkGuard } from '../hooks/NavigationGuardProvider'
import type { BrowserRecorderBridgeConnection } from '../hooks/api/browserRecorderBridge'
import {
  attestDeviceCaptureImport,
  deviceCaptureApi,
  type DeviceCapture,
  type DeviceCaptureInterface,
} from '../hooks/api/deviceCaptureApi'
import type { StoredScript } from '../types'
import type { RecordingProfile } from '../types/recordingProfiles'
import type { CommitGenericImportBatchRequest, CommitGenericImportBatchResponse, RecorderImportResult } from '../types/scriptImports'
import { copyTextToClipboard } from '../utils/clipboardUtils'
import { getErrorMessage } from '../utils/errorUtils'
import { downloadBlob } from '../utils/fileUtils'
import { HTTPVersionModeField } from './HTTPVersionModeField'
import LazyLoadBoundary from './LazyLoadBoundary'
import type { HTTPVersionImportMode } from './httpVersionModel'
import RecordingMarkerControls from './RecordingMarkerControls'
import RecordingReviewWorkspace, { type RecordingReviewTabItem } from './RecordingReviewWorkspace'
import {
  RECORDING_REVIEW_STEP_LIMIT,
  normalizeRecordingCorrelations,
  recordedScriptSteps,
  sentenceCaseNote,
} from './recordingReviewModel'
import { createReplaySessionId } from './scriptEditorUtils'
import { requirementsPreserveDestinationValues } from './secretBindingUtils'
import { importWarningsText } from './importSaveWarnings'
import type { ImportedSaveResult } from './useScriptsAuthoringState'
import type { DeviceCaptureDetailsSummary } from './RecordingRightRail'

const SharedAssetsDialog = lazy(() => import('./SharedAssetsDialog'))

// How often a running capture's counts refresh.
export const DEVICE_CAPTURE_POLL_MS = 2000

interface DeviceCapturePanelProps {
  connection: BrowserRecorderBridgeConnection
  projectId?: string
  folderId?: string | null
  hidden?: boolean
  onStageChange?: (stage: 'setup' | 'capture' | 'review') => void
  commitGenericImportBatch: (payload: CommitGenericImportBatchRequest) => Promise<CommitGenericImportBatchResponse>
  onImported?: (result: ImportedSaveResult) => void
  // The recording profile selected in Recording Studio: the agent has no
  // project store, so the capture takes it along.
  recordingProfile?: RecordingProfile
  // Whether "Scrub sensitive credentials and headers" is enabled in Recording Studio.
  scrubSensitive?: boolean
  onIncludeHostsChange?: (hosts: string[]) => void
  onDeviceSummaryChange?: (summary: DeviceCaptureDetailsSummary) => void
}

interface DeviceCaptureSaveOperation {
  preview: RecorderImportResult
  scope: string
  projectId?: string
  request: CommitGenericImportBatchRequest
  uncertain: boolean
}

type DeviceReviewTab = 'review' | 'credentials' | 'data' | 'diagnostics'

// A receipt is replayed before draft validation. After an uncertain response,
// only this definite rejection permits a fresh conversion; other conflicts
// must retry the original payload, even after its expiry time.
function draftWasRejected(error: unknown): boolean {
  return error instanceof ApiError && error.status === 409 && (
    error.code === 'import_draft_attestation_invalid'
    || /^imported script \d+ (?:draft is invalid or expired|is missing its server capability); run the conversion again$/i.test(error.message)
  )
}

function hostList(value: string): string[] {
  return value.split(/[\s,]+/).map(host => host.trim()).filter(Boolean)
}

function formatDeviceCaptureCountSummary(capture: DeviceCapture): string {
  const parts = [
    `${capture.request_count} ${capture.request_count === 1 ? 'request' : 'requests'} recorded from the device${capture.last_host ? ` (latest: ${capture.last_host})` : ''}`,
  ]
  if ((capture.filtered_requests || 0) > 0) {
    parts.push(`${capture.filtered_requests} left out by the host filter (latest: ${capture.last_filtered_host})`)
  }
  if ((capture.rejected_requests || 0) > 0) {
    parts.push(`${capture.rejected_requests} refused for a private address (latest: ${capture.last_rejected_host})`)
  }
  return parts.join('; ')
}

/**
 * Captures a phone or tablet through the Recording Agent: the agent's proxy
 * listens on the workstation's network address with a fresh password, the
 * device scans the QR code to install the certificate and sets its Wi-Fi
 * proxy, and every request it sends is counted here. The capture converts on
 * the agent and is saved to this dashboard's library.
 */
export default function DeviceCapturePanel({
  connection,
  projectId,
  folderId,
  hidden = false,
  onStageChange,
  commitGenericImportBatch,
  onImported,
  recordingProfile,
  scrubSensitive,
  onIncludeHostsChange,
  onDeviceSummaryChange,
}: DeviceCapturePanelProps) {
  const api = useMemo(() => deviceCaptureApi(connection), [connection])
  const navigationGuardRunner = useNavigationGuardRunner()
  const [interfaces, setInterfaces] = useState<DeviceCaptureInterface[]>([])
  const [secretsOpen, setSecretsOpen] = useState(false)
  const [capture, setCapture] = useState<DeviceCapture | null>(null)
  const [address, setAddress] = useState('')
  const [name, setName] = useState('Device capture')
  const [includeHosts, setIncludeHosts] = useState('')
  const onIncludeHostsChangeRef = useRef(onIncludeHostsChange)
  onIncludeHostsChangeRef.current = onIncludeHostsChange
  useEffect(() => {
    onIncludeHostsChangeRef.current?.(hostList(includeHosts))
  }, [includeHosts])
  useEffect(() => () => {
    onIncludeHostsChangeRef.current?.([])
  }, [])
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState<{ text: string; tone: 'error' | 'success' } | null>(null)
  const [qrURL, setQrURL] = useState('')
  const [passwordRevealed, setPasswordRevealed] = useState(false)
  const [preview, setPreview] = useState<RecorderImportResult | null>(null)
  const [importDraftExpiryGeneration, setImportDraftExpiryGeneration] = useState(0)
  const [saved, setSaved] = useState<StoredScript[] | null>(null)
  // A running capture's last refresh failed: the agent may have stopped.
  const [agentSilent, setAgentSilent] = useState(false)
  // Keep the complete attested request, not only its ID. Tokens are part of
  // the server's idempotency digest and cannot be reissued for a retry.
  const saveOperation = useRef<DeviceCaptureSaveOperation | null>(null)
  const [pendingSave, setPendingSave] = useState<DeviceCaptureSaveOperation | null>(null)
  const [staleReason, setStaleReason] = useState<'options' | 'rejected' | null>(null)
  const needsConversion = staleReason !== null
  const [parameterizeInputs, setParameterizeInputs] = useState(false)
  const [httpVersionMode, setHTTPVersionMode] = useState<HTTPVersionImportMode>('upgrade')
  const [activeReviewTab, setActiveReviewTab] = useState<DeviceReviewTab>('review')
  const busyRef = useRef(false)
  const reviewGenerationRef = useRef(0)
  const previewScripts = preview?.scripts?.length ? preview.scripts : preview?.script ? [preview.script] : []
  const deviceHasUnsavedWork = (previewScripts.length > 0 && !saved) || pendingSave !== null
  const deviceDirtyLiveRef = useRef(deviceHasUnsavedWork)
  deviceDirtyLiveRef.current = deviceHasUnsavedWork
  const discardDeviceUnsavedWork = useCallback(() => {
    reviewGenerationRef.current += 1
    saveOperation.current = null
    setPendingSave(null)
    setPreview(null)
    setSaved(null)
    setStaleReason(null)
    setActiveReviewTab('review')
    setMessage(null)
    deviceDirtyLiveRef.current = false
  }, [])
  useUnsavedWorkGuard('DeviceCapturePanel', 'Device capture review', deviceHasUnsavedWork, discardDeviceUnsavedWork, () => deviceDirtyLiveRef.current)
  useEffect(() => {
    const expiry = Date.parse(preview?.import_draft_expires_at || '')
    const now = Date.now()
    if (!Number.isFinite(expiry) || expiry <= now) return
    const timeout = window.setTimeout(
      () => setImportDraftExpiryGeneration(current => current + 1),
      Math.min(expiry - now + 10, 2_147_483_647),
    )
    return () => window.clearTimeout(timeout)
  }, [importDraftExpiryGeneration, preview?.import_draft_expires_at])
  const prevHiddenRef = useRef(hidden)
  useEffect(() => {
    const wasHidden = prevHiddenRef.current
    prevHiddenRef.current = hidden
    if (wasHidden && !hidden) {
      deviceDirtyLiveRef.current = deviceHasUnsavedWork
      setImportDraftExpiryGeneration(current => current + 1)
    }
  }, [deviceHasUnsavedWork, hidden])
  const scope = JSON.stringify([projectId, connection.origin, connection.session_id, connection.token])
  const saveScope = JSON.stringify([projectId, API_ORIGIN])
  const saveScopeRef = useRef(saveScope)
  saveScopeRef.current = saveScope
  const scopeRef = useRef({ key: scope })
  if (scopeRef.current.key !== scope) scopeRef.current = { key: scope }
  const previousScope = useRef(scope)
  useEffect(() => {
    if (previousScope.current === scope) return
    previousScope.current = scope
    if (!saveOperation.current) {
      reviewGenerationRef.current += 1
      setPreview(null)
      setSaved(null)
      setStaleReason(null)
      setMessage(null)
    }
  }, [scope])
  const saveScopeMatches = !pendingSave || pendingSave.scope === saveScope

  const refresh = useCallback(async () => {
    const state = await api.getState()
    setInterfaces(state.interfaces)
    setCapture(state.capture)
    setAgentSilent(false)
    // A network change can take the chosen address away.
    const listed = (candidate?: string) => !!candidate && state.interfaces.some(iface => iface.address === candidate)
    setAddress(current => listed(current)
      ? current
      : listed(state.capture?.host) ? state.capture!.host : state.interfaces[0]?.address || '')
  }, [api])

  useEffect(() => {
    refresh().catch((error: unknown) => setMessage({ text: getErrorMessage(error, 'The Recording Agent did not answer'), tone: 'error' }))
  }, [refresh])

  const recording = capture?.status === 'recording' || capture?.status === 'paused'
  const hasStoppedCapture = capture?.status === 'stopped'
  const showReviewWorkspace = !recording && (hasStoppedCapture || preview !== null)
  const deviceStage: 'setup' | 'capture' | 'review' = recording
    ? 'capture'
    : showReviewWorkspace
      ? 'review'
      : 'setup'
  useEffect(() => {
    onStageChange?.(deviceStage)
  }, [deviceStage, onStageChange])
  const onDeviceSummaryChangeRef = useRef(onDeviceSummaryChange)
  onDeviceSummaryChangeRef.current = onDeviceSummaryChange
  useEffect(() => {
    onDeviceSummaryChangeRef.current?.({
      name: capture?.name || name || 'Device capture',
      status: deviceStage === 'capture' ? 'capturing' : deviceStage === 'review' ? 'stopped' : 'setup',
      address: address || capture?.host || '',
      setupUrl: capture?.setup_url,
      host: capture?.host,
      port: capture?.port,
      requestCount: capture?.request_count ?? 0,
      lastHost: capture?.last_host,
      filteredRequests: capture?.filtered_requests,
      rejectedRequests: capture?.rejected_requests,
    })
  }, [address, capture, deviceStage, name])
  const previewDraftExpired = Boolean(
    pendingSave === null
    && preview?.import_draft_expires_at
    && Number.isFinite(Date.parse(preview.import_draft_expires_at))
    && Date.parse(preview.import_draft_expires_at) <= Date.now(),
  )
  void importDraftExpiryGeneration
  const captureSessionId = capture?.session_id
  const capturePassword = capture?.password
  useEffect(() => {
    setPasswordRevealed(false)
  }, [captureSessionId, capturePassword, recording])
  useEffect(() => {
    setActiveReviewTab('review')
  }, [captureSessionId])
  const deviceCountSummary = recording && capture ? formatDeviceCaptureCountSummary(capture) : ''
  const [announcedDeviceStatus, setAnnouncedDeviceStatus] = useState('')
  const lastAnnouncedDeviceStatusRef = useRef('')
  useEffect(() => {
    if (deviceCountSummary === lastAnnouncedDeviceStatusRef.current) return
    lastAnnouncedDeviceStatusRef.current = deviceCountSummary
    setAnnouncedDeviceStatus(deviceCountSummary)
  }, [deviceCountSummary])

  useEffect(() => {
    if (!recording) return
    const timer = window.setInterval(() => {
      refresh().catch(() => setAgentSilent(true))
    }, DEVICE_CAPTURE_POLL_MS)
    return () => window.clearInterval(timer)
  }, [recording, refresh])

  const setupURL = recording ? capture?.setup_url : ''
  useEffect(() => {
    if (!setupURL) {
      setQrURL('')
      return
    }
    let objectURL = ''
    let current = true
    api.qrCode().then(blob => {
      if (!current) return
      objectURL = URL.createObjectURL(blob)
      setQrURL(objectURL)
    }).catch(() => {
      if (current) setQrURL('')
    })
    return () => {
      current = false
      if (objectURL) URL.revokeObjectURL(objectURL)
    }
  }, [api, setupURL])

  const run = async (action: () => Promise<void>, failure: string) => {
    if (busyRef.current) return
    busyRef.current = true
    setBusy(true)
    setMessage(null)
    try {
      await action()
    } catch (error) {
      setMessage({ text: getErrorMessage(error, failure), tone: 'error' })
    } finally {
      busyRef.current = false
      setBusy(false)
    }
  }

  const effectiveScrubSensitive = scrubSensitive ?? Boolean(recordingProfile?.scrub_sensitive)
  const outgoingRecordingProfile: RecordingProfile | undefined = recordingProfile
    ? (effectiveScrubSensitive === Boolean(recordingProfile.scrub_sensitive)
        ? recordingProfile
        : { ...recordingProfile, scrub_sensitive: effectiveScrubSensitive })
    : effectiveScrubSensitive
      ? { id: 'scrub-sensitive', name: 'Scrub credentials', scrub_sensitive: true }
      : undefined

  const start = () => run(async () => {
    if (saveOperation.current) throw new Error('Retry the pending save before starting another capture')
    const startedScope = scopeRef.current
    const res = await api.start({
      name: name.trim() || 'Device capture',
      address,
      include_hosts: hostList(includeHosts),
      ...(outgoingRecordingProfile ? { recording_profile: outgoingRecordingProfile } : {}),
    })
    if (scopeRef.current !== startedScope) return
    setPasswordRevealed(false)
    setCapture(res.capture)
    setPreview(null)
    setSaved(null)
    setStaleReason(null)
  }, 'The device capture did not start')

  const stop = () => run(async () => {
    const res = await api.stop()
    setPasswordRevealed(false)
    setCapture(res.capture)
    setMessage({ text: 'Capture stopped. On the device, set Configure Proxy back to Off.', tone: 'success' })
  }, 'The device capture did not stop')

  const convert = () => run(async () => {
    if (!capture) return
    if (saveOperation.current) throw new Error('Retry the pending save before converting again')
    const startedScope = scopeRef.current
    const startedGeneration = reviewGenerationRef.current
    const isCurrent = () => scopeRef.current === startedScope && reviewGenerationRef.current === startedGeneration
    let converted: RecorderImportResult
    try {
      converted = await api.previewConversion(capture.session_id, {
        name: capture.name,
        parameterize: parameterizeInputs,
        http_version_mode: httpVersionMode,
      })
    } catch (error) {
      if (!isCurrent()) return
      throw error
    }
    if (!isCurrent()) return
    setSaved(null)
    setPreview(converted)
    setStaleReason(null)
  }, 'The capture did not convert')

  const save = () => run(async () => {
    if (!preview || needsConversion) return
    if (
      pendingSave === null
      && preview.import_draft_expires_at
      && Number.isFinite(Date.parse(preview.import_draft_expires_at))
      && Date.parse(preview.import_draft_expires_at) <= Date.now()
    ) {
      throw new Error('This converted script draft has expired. Run Convert to script again before saving.')
    }
    const startedScope = scopeRef.current
    const startedGeneration = reviewGenerationRef.current
    const isCurrentForPrepare = () => scopeRef.current === startedScope && reviewGenerationRef.current === startedGeneration
    let operation = saveOperation.current
    if (operation && (operation.scope !== saveScopeRef.current || operation.preview !== preview)) {
      throw new Error('Return to the original project to retry the pending save')
    }
    if (!operation) {
      const scripts = preview.scripts?.length ? preview.scripts : preview.script ? [preview.script] : []
      if (scripts.length === 0) throw new Error('The conversion produced no script to save')
      let attested: RecorderImportResult
      try {
        attested = await attestDeviceCaptureImport(scripts, projectId)
      } catch (error) {
        if (!isCurrentForPrepare()) return
        throw error
      }
      if (!isCurrentForPrepare()) return
      const remote = attested.scripts?.length ? attested.scripts : attested.script ? [attested.script] : []
      if (remote.length !== scripts.length) throw new Error('The controller did not accept every converted script')
      operation = {
        preview, scope: saveScope, projectId, uncertain: false,
        request: JSON.parse(JSON.stringify({
          scripts: remote, folder_id: remote[0]?.folder_id ?? folderId ?? null,
          operation_id: `device-capture-${createReplaySessionId()}`, source_profile: 'browser_recorder',
        })) as CommitGenericImportBatchRequest,
      }
      saveOperation.current = operation
      setPendingSave(operation)
    }
    let response: CommitGenericImportBatchResponse
    try {
      response = await commitGenericImportBatch(operation.request)
    } catch (error) {
      if (reviewGenerationRef.current !== startedGeneration) return
      if (draftWasRejected(error)) {
        if (saveOperation.current === operation) saveOperation.current = null
        setPendingSave(null)
        setStaleReason('rejected')
        throw new Error('The controller rejected this expired or invalid draft. Convert to script again before saving.')
      }
      // A first definitive validation refusal has no earlier accepted request
      // to reconcile. After response loss, even a later folder error may precede
      // receipt replay, so it cannot justify replacing the original operation.
      if (!operation.uncertain && error instanceof ApiError && [400, 403, 404, 422].includes(error.status)) {
        if (saveOperation.current === operation) saveOperation.current = null
        setPendingSave(null)
        setStaleReason('rejected')
        throw new Error(`${error.message}. Correct the save destination or capture, then convert to script again.`)
      }
      operation.uncertain = true
      throw error
    }
    const expectedCount = operation.request.scripts.length
    if (response.count !== expectedCount || (response.scripts?.length ?? 0) !== expectedCount) {
      if (reviewGenerationRef.current !== startedGeneration) return
      operation.uncertain = true
      throw new Error('The atomic save did not return every script. Retry the same save to reconcile its result.')
    }
    if (saveOperation.current === operation) {
      saveOperation.current = null
    }
    if (reviewGenerationRef.current !== startedGeneration) {
      if (saveScopeRef.current === operation.scope) {
        onImported?.({
          scripts: response.scripts,
          ...(response.warnings?.length ? { warnings: response.warnings } : {}),
          stayInImportReview: true,
        })
      }
      return
    }
    setPendingSave(null)
    deviceDirtyLiveRef.current = false
    navigationGuardRunner.markClean('DeviceCapturePanel')
    if (saveScopeRef.current !== operation.scope) {
      setPreview(null)
      setSaved(null)
      setMessage({ text: `The pending capture was saved in project ${operation.projectId || 'default'}.${importWarningsText(response.warnings)}`, tone: 'success' })
      return
    }
    setSaved(response.scripts)
    onImported?.({
      scripts: response.scripts,
      ...(response.warnings?.length ? { warnings: response.warnings } : {}),
      ...(navigationGuardRunner.hasDirtyGuard() ? { stayInImportReview: true } : {}),
    })
    setMessage({
      text: (response.scripts.length === 1
        ? `Script "${response.scripts[0].name}" saved to the script library`
        : `Saved ${response.scripts.length} scripts to the script library`) + importWarningsText(response.warnings),
      tone: 'success',
    })
  }, 'The script was not saved')

  const exportHAR = () => run(async () => {
    if (!capture) return
    const res = await api.exportHAR(capture.session_id)
    if (!res.ok) throw new Error(`The Recording Agent did not export the capture (${res.status})`)
    await downloadBlob(await res.blob(), `${capture.name || 'device-capture'}.har`)
  }, 'The capture did not export')

  const copy = async (value: string) => {
    if (!(await copyTextToClipboard(value))) {
      setMessage({ text: 'Copy did not work in this browser; select the password and copy it.', tone: 'error' })
    }
  }

  const marker = async (send: () => Promise<unknown>) => {
    try {
      await send()
      await refresh()
      return true
    } catch (error) {
      setMessage({ text: getErrorMessage(error, 'The marker was not added'), tone: 'error' })
      return false
    }
  }

  const steps = useMemo(() => {
    const script = preview?.scripts?.[0] ?? preview?.script
    return recordedScriptSteps(script)
  }, [preview])
  // Credentials the conversion found keep their recorded values unless scrub_sensitive replaced them with {{secret.*}}.
  const credentials = preview?.secret_binding_requirements || []
  const correlations = useMemo(() => normalizeRecordingCorrelations(preview?.correlations), [preview?.correlations])
  const paramSummary = preview?.parameterization?.summary
  const paramSuggestions = preview?.parameterization?.suggestions || []
  const captureWarnings = capture?.warnings || []
  const previewWarnings = preview?.warnings || []
  const previewDiagnostics = preview?.diagnostics || []
  const unsupportedElements = preview?.unsupported_elements || []
  const diagnosticsCount = captureWarnings.length + previewWarnings.length + previewDiagnostics.length + unsupportedElements.length
  const showConvertPrimary = !preview || needsConversion

  const stoppedReviewTabs: readonly RecordingReviewTabItem<DeviceReviewTab>[] = showReviewWorkspace
    ? [
        {
          id: 'review',
          label: 'Review',
          panel: preview ? (
            <div className="rec-device-review" data-testid="device-capture-review">
              {previewWarnings.length > 0 && (
                <ul className="rec-device-warnings">
                  {previewWarnings.map(warning => <li key={warning}>{sentenceCaseNote(warning)}</li>)}
                </ul>
              )}
              {steps.length > 0 ? (
                <div className="rec-detail-table-wrap rec-review-steps">
                  <table className="rec-detail-table" aria-label="Converted steps">
                    <thead>
                      <tr><th scope="col">#</th><th scope="col">Step</th><th scope="col">Method</th><th scope="col">Target</th><th scope="col">Transaction</th></tr>
                    </thead>
                    <tbody>
                      {steps.slice(0, RECORDING_REVIEW_STEP_LIMIT).map(step => (
                        <tr key={step.index}>
                          <td className="cell-mono">{step.index}</td>
                          <td>{step.name}</td>
                          <td className="cell-mono">{step.method}</td>
                          <td className="cell-mono rec-review-target" title={step.target}>{step.target}</td>
                          <td>{step.transaction}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                  {steps.length > RECORDING_REVIEW_STEP_LIMIT && (
                    <p className="rec-hint">And {steps.length - RECORDING_REVIEW_STEP_LIMIT} more steps; open the script in the editor to see them all.</p>
                  )}
                </div>
              ) : (
                <p className="import-review-empty">The converted script contains no request actions.</p>
              )}
            </div>
          ) : (
            <p className="import-review-empty">
              Select Convert to script to preview converted HTTP actions, detected correlations, and credentials.
            </p>
          ),
        },
        {
          id: 'credentials',
          label: 'Credentials',
          count: credentials.length,
          panel: credentials.length > 0 ? (() => {
            const credentialLabels = Array.from(new Set(credentials.map(requirement => requirement.label))).join(', ')
            const scrubbedCount = credentials.filter(requirement => requirement.destination_value_preserved !== true).length
            return (
              <div className="rec-credentials-copy" data-testid="device-capture-credentials">
                <p className="rec-hint">
                  {requirementsPreserveDestinationValues(credentials)
                    ? `The script keeps ${credentials.length === 1 ? 'a recorded credential' : `${credentials.length} recorded credentials`} as recorded (${credentialLabels}). To keep them in Shared assets → Secrets instead, change them in the script editor after saving.`
                    : scrubbedCount === credentials.length
                      ? `The script replaced ${scrubbedCount === 1 ? 'a recorded credential' : `${scrubbedCount} recorded credentials`} with project secret placeholders (${credentialLabels}). Configure those secrets under Shared assets → Secrets or edit the script after saving.`
                      : `The script replaced ${scrubbedCount === 1 ? 'a recorded credential' : `${scrubbedCount} recorded credentials`} with project secret placeholders and kept ${credentials.length - scrubbedCount} as recorded (${credentialLabels}). Configure the referenced secrets under Shared assets → Secrets or edit the script after saving.`}
                </p>
                {projectId && (
                  <button type="button" className="btn btn-secondary btn-sm" onClick={() => setSecretsOpen(true)}>
                    Open secrets
                  </button>
                )}
              </div>
            )
          })() : (
            <p className="import-review-empty">
              {preview
                ? 'No credentials requiring secret review were detected in this conversion.'
                : 'Convert the capture to inspect detected credentials.'}
            </p>
          ),
        },
        {
          id: 'data',
          label: 'Data & parameters',
          count: correlations.length + paramSuggestions.length,
          panel: correlations.length > 0 || paramSuggestions.length > 0 ? (
            <>
              {correlations.length > 0 && (
                <div className="rec-correlations">
                  <h4 className="rec-subsection-title">Detected correlations ({correlations.length})</h4>
                  <div className="rec-corr-list">
                    {correlations.map((c, index) => {
                      const needsManualReview = c.reviewAction === 'manual_review_required' || !c.preApplied
                      return (
                        <div key={`${c.name}-${index}`} className="rec-corr-item">
                          <div className="rec-corr-header">
                            <code className="rec-corr-name">{`{{var.${c.name}}}`}</code>
                            <span
                              className={`rec-corr-status ${c.preApplied ? 'rec-corr-status-applied' : 'rec-corr-status-review'}`}
                            >
                              {c.preApplied
                                ? 'Auto-applied'
                                : c.reviewAction === 'manual_review_required'
                                  ? 'Manual review required'
                                  : 'Needs review'}
                            </span>
                            {(c.extractType || c.source) && (
                              <span className="rec-corr-type">
                                {[c.extractType, c.source].filter(Boolean).join(' / ')}
                              </span>
                            )}
                          </div>
                          {(c.foundInSeq !== undefined || c.usedInSeqs.length > 0) && (
                            <div className="rec-corr-detail">
                              {c.foundInSeq !== undefined && <span>Extracted from request #{c.foundInSeq}</span>}
                              {c.usedInSeqs.length > 0 && <span>Used in #{c.usedInSeqs.join(', #')}</span>}
                            </div>
                          )}
                          {c.reasons.length > 0 && (
                            <div className="rec-corr-reasons">Why: {c.reasons.join('; ')}</div>
                          )}
                          {c.sampleValue && (
                            <div className="rec-corr-sample">Sample: <code>{c.sampleValue}</code></div>
                          )}
                          {needsManualReview && !c.preApplied && (
                            <div className="rec-corr-reasons">Confirm or bind this value in the Visual Editor after saving.</div>
                          )}
                        </div>
                      )
                    })}
                  </div>
                </div>
              )}
              {paramSuggestions.length > 0 && (
                <div className="rec-correlations" data-testid="device-capture-parameterization">
                  <h4 className="rec-subsection-title">
                    Parameterization suggestions ({paramSummary?.total ?? paramSuggestions.length})
                  </h4>
                  {paramSummary && (
                    <p className="rec-hint">
                      {paramSummary.pre_applied_count} pre-applied · {paramSummary.auto_apply_count} auto-apply eligible · {paramSummary.review_count} for manual review
                    </p>
                  )}
                  <ul className="rec-diagnostics-list">
                    {paramSuggestions.map(suggestion => (
                      <li key={suggestion.id} className="rec-diagnostic-item">
                        <strong>{suggestion.var_name}</strong> → <code>{suggestion.replacement}</code>{' '}
                        <span className={`rec-corr-status ${suggestion.pre_applied ? 'rec-corr-status-applied' : 'rec-corr-status-review'}`}>
                          {suggestion.pre_applied ? 'Auto-applied' : 'Review in editor'}
                        </span>
                        {suggestion.rationale && <div className="rec-corr-reasons">{suggestion.rationale}</div>}
                      </li>
                    ))}
                  </ul>
                </div>
              )}
            </>
          ) : (
            <p className="import-review-empty">
              {preview
                ? 'No correlations or parameterization suggestions were detected.'
                : 'Convert the capture to inspect correlations and parameterization suggestions.'}
            </p>
          ),
        },
        {
          id: 'diagnostics',
          label: 'Diagnostics',
          count: diagnosticsCount,
          panel: diagnosticsCount > 0 ? (
            <>
              {captureWarnings.length > 0 && (
                <div className="brp-warnings">
                  <div className="brp-warnings-title">Capture warnings</div>
                  <ul className="rec-device-warnings">
                    {captureWarnings.map(warning => <li key={warning}>{warning}</li>)}
                  </ul>
                </div>
              )}
              {previewWarnings.length > 0 && (
                <div className="brp-warnings">
                  <div className="brp-warnings-title">Conversion warnings</div>
                  <ul className="rec-device-warnings">
                    {previewWarnings.map(warning => <li key={warning}>{sentenceCaseNote(warning)}</li>)}
                  </ul>
                </div>
              )}
              {previewDiagnostics.length > 0 && (
                <ul className="rec-diagnostics-list" aria-label="Conversion diagnostics">
                  {previewDiagnostics.map((item, index) => (
                    <li key={`${item.code || item.element}-${index}`} className="rec-diagnostic-item">
                      <strong>[{item.severity}] {item.element}</strong>: {item.detail}
                      {item.resolution && <div>{item.resolution}</div>}
                    </li>
                  ))}
                </ul>
              )}
              {unsupportedElements.length > 0 && (
                <div className="brp-warnings">
                  <div className="brp-warnings-title">Unsupported elements</div>
                  <ul className="rec-device-warnings">
                    {unsupportedElements.map((item, index) => <li key={`${item}-${index}`}>{item}</li>)}
                  </ul>
                </div>
              )}
            </>
          ) : (
            <p className="import-review-empty">No capture warnings or conversion diagnostics were reported.</p>
          ),
        },
      ]
    : []

  return (
    <div className="rec-controls-card rec-device-capture" data-testid="device-capture-panel" hidden={hidden || undefined}>
      <div className="sr-only" role="status" aria-live="polite" aria-atomic="true" data-testid="device-capture-live-status">
        {announcedDeviceStatus}
      </div>
      <div className="rec-option-heading">
        <h3 className="rec-section-title">Capture a phone or tablet</h3>
        <p>
          The Recording Agent records the device's apps through a proxy on this workstation.
          The device must be on the same network.
        </p>
      </div>

      {message && <div className={`rec-feedback ${message.tone}`} role={message.tone === 'error' ? 'alert' : 'status'}>{message.text}</div>}

      {pendingSave && !busy && (
        <p className="rec-feedback" role="status">
          {saveScopeMatches
            ? 'The previous save has not been confirmed. Retry it before converting again or starting another capture; the original project and folder will be used.'
            : `A save is pending in project ${pendingSave.projectId || 'default'}. Return to that project to retry it.`}
        </p>
      )}

      {!recording && (
        <div className="rec-start-form">
          <label className="rec-form-row" data-help-topic="device_network_address">
            <span className="rec-label">Network address</span>
            <select className="rec-input" value={address} onChange={e => setAddress(e.target.value)} aria-label="Network address">
              {interfaces.length === 0 && <option value="">No network address found</option>}
              {interfaces.map(iface => (
                <option key={`${iface.name}-${iface.address}`} value={iface.address}>{iface.address} ({iface.name})</option>
              ))}
            </select>
          </label>
          <label className="rec-form-row" data-help-topic="session_name">
            <span className="rec-label">Capture name</span>
            <input className="rec-input" value={name} onChange={e => setName(e.target.value)} aria-label="Capture name" />
          </label>
          <label className="rec-form-row" data-help-topic="include_hosts">
            <span className="rec-label">Record only these hosts</span>
            <input
              className="rec-input"
              value={includeHosts}
              onChange={e => setIncludeHosts(e.target.value)}
              placeholder="salesforce.com, force.com (optional)"
              aria-label="Record only these hosts"
            />
          </label>
          {recordingProfile && (
            <p className="rec-hint" data-testid="device-capture-profile">
              Records and converts with the recording profile <strong>{recordingProfile.name}</strong>.
            </p>
          )}
          {effectiveScrubSensitive && (
            <p className="rec-hint" data-testid="device-capture-scrub">
              Sensitive credentials and headers will be replaced with project secret placeholders during conversion.
            </p>
          )}
          <button type="button" className="btn btn-primary" onClick={() => void start()} disabled={busy || !!pendingSave || !address}>
            Start device capture
          </button>
        </div>
      )}

      {recording && capture && (
        <div className="rec-device-live">
          <div className="rec-device-setup">
            {qrURL && <img className="rec-device-qr" src={qrURL} alt={`QR code for ${capture.setup_url}`} width={180} height={180} />}
            <dl className="rec-device-settings">
              <dt>Setup page</dt><dd><code>{capture.setup_url}</code></dd>
              <dt>Server</dt><dd><code>{capture.host}</code></dd>
              <dt>Port</dt><dd><code>{capture.port}</code></dd>
              <dt>Username</dt><dd><code>{capture.username}</code></dd>
              {capture.password && (
                <>
                  <dt>Password</dt>
                  <dd>
                    <code data-testid="device-capture-password">
                      {passwordRevealed ? (
                        capture.password
                      ) : (
                        <>
                          <span aria-hidden="true">••••••••</span>
                          <span className="sr-only">Device proxy password hidden</span>
                        </>
                      )}
                    </code>{' '}
                    <button
                      type="button"
                      className="rec-inline-action"
                      aria-pressed={passwordRevealed}
                      onClick={() => setPasswordRevealed(revealed => !revealed)}
                    >
                      {passwordRevealed ? 'Hide password' : 'Show password'}
                    </button>{' '}
                    <button type="button" className="rec-inline-action" onClick={() => void copy(capture.password)}>Copy</button>
                  </dd>
                </>
              )}
            </dl>
          </div>
          <ol className="rec-device-steps">
            <li>On the device, scan the QR code (or open the setup page) and tap <strong>Download the certificate</strong>, then <strong>Allow</strong>.</li>
            <li>Open <strong>Settings › General › VPN &amp; Device Management</strong> and install <strong>APEX Load Recording Proxy CA</strong>.</li>
            <li>Open <strong>Settings › General › About › Certificate Trust Settings</strong> and turn on full trust for it.</li>
            <li>Open <strong>Settings › Wi-Fi</strong>, tap <strong>ⓘ</strong> beside the network, then <strong>Configure Proxy › Manual</strong>: the server and port above, <strong>Authentication</strong> on, and the username and password above.</li>
            <li>Open the app and use it. Name each step below as you perform it.</li>
          </ol>
          <p className="rec-hint rec-device-android-note" data-testid="device-capture-android-note">
            <strong>Android 7+:</strong> User-installed CA certificates only apply to browsers and apps whose{' '}
            <code>network_security_config</code> explicitly trusts user certificates; release apps using Android&apos;s default system-only trust reject user CAs.
          </p>
          {agentSilent && (
            <p className="rec-feedback error" role="alert">
              The Recording Agent stopped answering; these counts may be out of date. Check that the agent is still running.
            </p>
          )}
          <p className="rec-device-count" data-testid="device-capture-count">
            <strong>{capture.request_count}</strong> {capture.request_count === 1 ? 'request' : 'requests'} recorded from the device
            {capture.last_host ? ` (latest: ${capture.last_host})` : ''}
            {(capture.filtered_requests || 0) > 0 && `; ${capture.filtered_requests} left out by the host filter (latest: ${capture.last_filtered_host})`}
            {(capture.rejected_requests || 0) > 0 && `; ${capture.rejected_requests} refused for a private address (latest: ${capture.last_rejected_host})`}
          </p>
          <RecordingMarkerControls
            openTransactions={capture.open_transactions || []}
            onStartTransaction={transaction => marker(() => api.startTransaction(capture.session_id, transaction))}
            onEndTransaction={transaction => marker(() => api.endTransaction(capture.session_id, transaction))}
            onAddNote={text => marker(() => api.addNote(capture.session_id, text))}
            onInvalid={text => setMessage({ text, tone: 'error' })}
          />
          <button type="button" className="btn btn-secondary" onClick={() => void stop()} disabled={busy}>
            Stop capture
          </button>
        </div>
      )}

      {showReviewWorkspace && (
        <div className="rec-device-stopped">
          <RecordingReviewWorkspace
            idPrefix="device-capture-review"
            ariaLabel="Device capture review sections"
            activeTab={activeReviewTab}
            onTabChange={setActiveReviewTab}
            tabs={stoppedReviewTabs}
            header={(
              <div className="rec-review-header-bar">
                <div className="rec-review-header-main">
                  <div className="rec-review-header-fields">
                    <p className="rec-review-title-meta">
                      <strong className="rec-review-title-name">
                        {capture?.name || preview?.scripts?.[0]?.name || preview?.script?.name || 'Device capture'}
                      </strong>
                      {hasStoppedCapture && capture && (
                        <span className="rec-detail-count">
                          {capture.request_count} {capture.request_count === 1 ? 'request' : 'requests'} recorded.
                        </span>
                      )}
                    </p>
                  </div>
                  <div className="rec-review-header-actions">
                    <button
                      type="button"
                      className={`btn ${showConvertPrimary ? 'btn-primary' : 'btn-secondary'}`}
                      onClick={() => void convert()}
                      disabled={busy || !!pendingSave || !hasStoppedCapture || (capture?.request_count ?? 0) === 0}
                    >
                      Convert to script
                    </button>
                    {preview && (
                      <button
                        type="button"
                        className={`btn ${showConvertPrimary ? 'btn-secondary' : 'btn-primary'}`}
                        onClick={() => void save()}
                        disabled={busy || !!saved || needsConversion || previewDraftExpired || !saveScopeMatches}
                      >
                        {saved ? 'Saved' : 'Save to script library'}
                      </button>
                    )}
                    <button
                      type="button"
                      className="btn btn-secondary"
                      onClick={() => void exportHAR()}
                      disabled={busy || !hasStoppedCapture}
                    >
                      Export HAR
                    </button>
                  </div>
                </div>
                {needsConversion && (
                  <div className="rec-feedback" role="status" data-testid="device-capture-stale">
                    {staleReason === 'rejected'
                      ? 'This draft cannot be saved as-is. Run Convert to script again before saving.'
                      : 'Conversion options changed. Run Convert to script again before saving.'}
                  </div>
                )}
                {previewDraftExpired && (
                  <div className="rec-feedback error" role="alert" data-testid="device-capture-expired">
                    This converted script draft has expired. Run Convert to script again before saving.
                  </div>
                )}
              </div>
            )}
            optionsStrip={hasStoppedCapture ? (
              <div className="rec-review-options-group" aria-label="Device capture conversion options">
                <div data-help-topic="http_version_mode">
                  <HTTPVersionModeField
                    className="rec-checkbox-row rec-http-version-mode"
                    value={httpVersionMode}
                    disabled={busy || !!pendingSave}
                    onChange={mode => {
                      setHTTPVersionMode(mode)
                      if (preview) setStaleReason('options')
                    }}
                  />
                </div>
                <label className="rec-checkbox-row" data-help-topic="parameterize_inputs">
                  <input
                    type="checkbox"
                    checked={parameterizeInputs}
                    disabled={busy || !!pendingSave}
                    onChange={event => {
                      setParameterizeInputs(event.target.checked)
                      if (preview) setStaleReason('options')
                    }}
                  />
                  <span>Parameterize inputs</span>
                </label>
              </div>
            ) : undefined}
          />
        </div>
      )}
      {secretsOpen && projectId && (
        <LazyLoadBoundary dialog title="The shared assets dialog could not be loaded." onDismiss={() => setSecretsOpen(false)}>
          <Suspense fallback={null}>
            <SharedAssetsDialog projectId={projectId} section="secrets" onClose={() => setSecretsOpen(false)} />
          </Suspense>
        </LazyLoadBoundary>
      )}
    </div>
  )
}
