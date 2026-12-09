import { confirmAction } from './ux/confirmAction'
import LazyLoadBoundary from './LazyLoadBoundary'
import { lazy, type ReactNode, Suspense, useState, useEffect, useCallback, useId, useLayoutEffect, useMemo, useRef } from 'react'

import { useRecordingApi } from '../hooks/useApi'
import { useNavigationGuardRunner, useUnsavedWorkGuard } from '../hooks/NavigationGuardProvider'
import { hasDesktopApiCapability } from '../hooks/apiClient'
import { getErrorMessage } from '../utils/errorUtils'
import { formatSessionHostLostMessage, isSessionHostLostError } from '../utils/sessionErrors'
import { downloadBlob } from '../utils/fileUtils'
import { isDesktopSurface } from '../desktop/desktopBridge'
import { saveApiResourceViaBridge, startDesktopBrowserDownload } from '../desktop/desktopFiles'
import {
  type BrowserRecorderSession,
  type BrowserRecorderStep,
  type BrowserRecorderTransactionSuggestion,
} from '../hooks/api/useBrowserRecorderApi'
import { type BrowserReplayReport, type ReplayRepairSuggestion, type StoredScript } from '../types'
import {
  type RecorderImportResult,
  type SalesforceImportResult,
  type SecretBindingSelection,
} from '../types/scriptImports'
import { type ScriptDefinition } from '../types/scripts'
import {
  composeHttpURL,
  DEFAULT_HTTP_URL_SCHEME,
  normalizeHttpURLInput,
  type HttpURLScheme,
} from '../utils/httpUrlInput'
import { type ImportedSaveResult } from './useScriptsAuthoringState'
import AuraOutcomeReview from './AuraOutcomeReview'
import RecordingEnvironmentReview from './RecordingEnvironmentReview'
import RecordingMarkerControls from './RecordingMarkerControls'
import RecordingReviewWorkspace from './RecordingReviewWorkspace'
import { useBrowserRecordingReview } from './useBrowserRecordingReview'
import { recordingEnvironmentFingerprint } from './recordingEnvironmentModel'
import BrowserReplayProgress, { type BrowserReplayProgressProps, type BrowserReplayProgressSummary } from './BrowserReplayProgress'
import { withFallbackPersistedScript } from './importSaveUtils'
import ParameterizationReview, { type ParameterizationReviewHandle } from './ParameterizationReview'
import {
  activeSelectedSecretBindingCount,
  applyRecordingBaseScriptName,
  buildSecretBindingSignature,
  isDraftAttestationRejectedError,
  isPreClaimValidationError,
} from './recordingReviewModel'
import UnappliedParameterizationModal from './UnappliedParameterizationModal'
import SecretBindingReview, {
  type PreparedSecretBindings,
  type RequirementDestinationState,
  type SecretBindingReviewHandle,
} from './SecretBindingReview'
import {
  refreshedSecretBindingRequirements,
  replaceSecretBindingRequirementsForScript,
  requirementNeedsSecretBinding,
  secretBindingRequirementsForScript,
} from './secretBindingUtils'
import {
  credentialPreservingImportDraftRequiresSave,
  earliestImportDraftExpiry,
  importDraftExpiryStatus,
} from './protectedImportSession'
import { createReplaySessionId, isDefiniteReplayStartRejection } from './scriptEditorUtils'
import { replayBlockedIssues, summarizeReplayBlockers, type ReplayBlockerGroup } from './replayBlockers'
import { summarizeRecordingIssues } from './recordingIssues'
import { HTTPVersionModeField } from './HTTPVersionModeField'
import type { HTTPVersionImportMode } from './httpVersionModel'
import './recordingSharedControls.css'
import './RecordingStudio.css'
import { importWarningsText } from './importSaveWarnings'

const SharedAssetsDialog = lazy(() => import('./SharedAssetsDialog'))

const SECTIONS: { value: string; label: string }[] = [
  { value: 'init', label: 'Init' },
  { value: 'actions', label: 'Main' },
  { value: 'teardown', label: 'Teardown' },
]

// selectorQuality buckets a step's best selector confidence (0–100 ladder) into
// a badge tone, mirroring ParameterizationReview's banding.
function selectorQuality(step: BrowserRecorderStep): { tone: 'high' | 'medium' | 'low'; score: number } | null {
  const top = step.candidates?.[0]
  if (!top) return null
  const score = top.confidence
  if (score >= 82) return { tone: 'high', score }
  if (score >= 68) return { tone: 'medium', score }
  return { tone: 'low', score }
}

const INTERACTION_KINDS = new Set(['click', 'fill', 'select', 'press_key', 'set_files'])

const LIVE_STATUSES = new Set(['recording', 'paused', 'stopping'])
// How often, and for how long, a force-finished recording checks for a HAR its
// graceful stop finishes late (the recorder's stop budget is under two minutes).
const LATE_HAR_POLL_MS = 3000
const LATE_HAR_POLL_WINDOW_MS = 120_000
const CONTROLLABLE_STATUSES = new Set(['recording', 'paused'])
const IMPORT_DRAFT_EXPIRED_MESSAGE = 'This credential-preserving import draft has expired. Re-run the import before saving, editing, or changing it.'

function importDraftHasExpired(candidate: { import_draft_expires_at?: string } | null | undefined): boolean {
  return importDraftExpiryStatus(candidate?.import_draft_expires_at)?.expired === true
}

function scriptHasImportAttestation(candidate: ScriptDefinition | null | undefined): boolean {
  const token = candidate?.metadata?.import?.preserved?.server_import_attestation_v1
  return typeof token === 'string' && token.trim().length > 0
}

function resolveInitialScriptExpiries(
  result: RecorderImportResult | SalesforceImportResult,
  retainedMap?: ReadonlyMap<number, string>,
): { scriptExpiries: (string | undefined)[]; anyAttested: boolean } {
  const scripts = importResultScripts(result)
  const fallbackExpiry = result.import_draft_expires_at?.trim() || undefined
  const anyAttested = scripts.some(scriptHasImportAttestation)
  const indicesWithReqs = scripts.map((entry, idx) => (
    secretBindingRequirementsForScript(result.secret_binding_requirements, idx, entry).length > 0
  ))
  const anyHasReqs = indicesWithReqs.some(Boolean)
  const scriptExpiries = scripts.map((entry, idx) => {
    const retained = retainedMap?.get(idx)?.trim() || undefined
    if (anyAttested) {
      if (!scriptHasImportAttestation(entry)) return undefined
      return retained ?? fallbackExpiry
    }
    if (retained) return retained
    return (anyHasReqs ? indicesWithReqs[idx] : idx === 0) ? fallbackExpiry : undefined
  })
  return { scriptExpiries, anyAttested }
}

function computeUpdatedDraftExpiry<T extends RecorderImportResult | SalesforceImportResult>(
  currentResult: T,
  nextScripts: readonly ScriptDefinition[],
  updatedScriptIndex: number,
  returnedRawExpiry: string | undefined,
  retainedMap?: Map<number, string>,
): Partial<T> {
  const { scriptExpiries, anyAttested } = resolveInitialScriptExpiries(currentResult, retainedMap)
  const anyNextAttested = anyAttested || nextScripts.some(scriptHasImportAttestation)
  const returnedExpiry = returnedRawExpiry?.trim() || undefined
  if (updatedScriptIndex >= 0 && updatedScriptIndex < nextScripts.length) {
    if (anyNextAttested) {
      scriptExpiries[updatedScriptIndex] = returnedExpiry ?? (
        scriptHasImportAttestation(nextScripts[updatedScriptIndex])
          ? scriptExpiries[updatedScriptIndex]
          : undefined
      )
    } else if (returnedExpiry) {
      scriptExpiries[updatedScriptIndex] = returnedExpiry
    }
  }
  if (retainedMap) {
    retainedMap.clear()
    scriptExpiries.forEach((expiry, idx) => {
      if (expiry) retainedMap.set(idx, expiry)
    })
  }
  if (nextScripts.length <= 1) {
    if (returnedExpiry) {
      return { import_draft_expires_at: returnedExpiry } as Partial<T>
    }
    if (anyNextAttested && !scriptHasImportAttestation(nextScripts[0])) {
      return { import_draft_expires_at: undefined } as Partial<T>
    }
    return {}
  }
  const nextMultiExpiry = earliestImportDraftExpiry(
    scriptExpiries.filter((value): value is string => Boolean(value)),
  )
  if (anyNextAttested) {
    return { import_draft_expires_at: nextMultiExpiry } as Partial<T>
  }
  return nextMultiExpiry ? ({ import_draft_expires_at: nextMultiExpiry } as Partial<T>) : {}
}

const STEP_KIND_LABELS: Record<string, string> = {
  navigate: 'Navigate',
  click: 'Click',
  fill: 'Fill',
  select: 'Select',
  press_key: 'Key',
  set_files: 'Upload',
  assert: 'Verify',
  switch_window: 'Window',
}

function stepDetail(step: BrowserRecorderStep): string {
  if (step.masked) return '•••••• (masked)'
  const target = step.element?.aria_label || step.element?.text || step.element?.name || step.element?.placeholder || step.element?.id || step.candidates?.[0]?.value
  if (target && step.kind !== 'navigate') return `${target}${step.value ? `: ${step.value}` : ''}`
  if (step.value) return step.value
  if (step.title) return step.title
  if (step.url) return step.url
  return ''
}

function statusLabel(session: BrowserRecorderSession): string {
  switch (session.status) {
    case 'recording':
      return 'Recording'
    case 'paused':
      return 'Paused'
    case 'stopping':
      return 'Stopping…'
    case 'stopped':
      if (session.stop_reason === 'browser_closed') return 'Stopped (browser closed)'
      if (session.stop_reason === 'forced') return 'Force finished'
      return 'Stopped'
    case 'failed':
      return 'Failed'
    default:
      return session.status
  }
}

const HAR_UNAVAILABLE_REASONS: Record<string, string> = {
  export_budget_exhausted: 'The HAR export did not finish within its time budget.',
  writer_not_confirmed: 'The HAR export did not finish and could not be confirmed stopped, so the archive was not read.',
  export_failed: 'The HAR export failed.',
  archive_invalid: 'The HAR archive was incomplete or invalid.',
  processing_budget_exhausted: 'The HAR was exported but could not be processed within its time budget.',
  size_limit: 'The HAR exceeded the capture size limit and was discarded.',
  browser_closed_before_export: 'The browser closed before the HAR could be exported.',
  force_stopped: 'The recording was force-finished before the HAR was finalized.',
}

// The HAR stat follows the recording: capturing while live, finalizing while
// stopping, and Unavailable (not "Capturing") once a stop produced no HAR.
function harStatLabel(session: BrowserRecorderSession): string {
  if (session.har_available) return 'Ready'
  if (!session.capture_har) return 'Off'
  if (session.status === 'recording' || session.status === 'paused') return 'Capturing'
  // A stop can still be closing the browser after the export already failed.
  if (session.status === 'stopping' && session.har_finalization?.phase !== 'unavailable') return 'Finalizing'
  return 'Unavailable'
}

function harStatTitle(session: BrowserRecorderSession): string | undefined {
  if (harStatLabel(session) !== 'Unavailable') return undefined
  const reason = session.har_finalization?.reason
  return (reason && HAR_UNAVAILABLE_REASONS[reason]) || 'No HAR was produced for this recording; see the warnings for details.'
}

function safeRecordingFileName(name?: string): string {
  return (name || 'browser-recording').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'browser-recording'
}

function hasSalesforceSignal(session: BrowserRecorderSession, preview?: RecorderImportResult | null): boolean {
  const text = [
    session.start_url,
    session.current_url,
    ...(session.warnings || []),
    ...(preview?.warnings || []),
  ].join(' ').toLowerCase()
  return [
    'salesforce traffic detected',
    'salesforce.com',
    '.force.com',
    'lightning.force',
    '/aura',
    'agentforce',
    'mulesoft',
    'anypoint',
  ].some(signal => text.includes(signal))
}

function importResultScripts(result?: RecorderImportResult | SalesforceImportResult | null): ScriptDefinition[] {
  if (result?.scripts?.length) return result.scripts
  return result?.script ? [result.script] : []
}

function scriptStepCount(script: ScriptDefinition): number {
  return (script.init?.length || 0) + (script.actions?.length || 0) + (script.teardown?.length || 0)
}

// Why a finished verification failed, in one line: the first step that failed
// on its own (later steps on a refused page only report "skipped").
function verificationFailureReason(report: BrowserReplayReport): string {
  const failed = report.events?.find(event => !event.success && event.error_message && !event.error_message.startsWith('skipped:'))
    ?? report.events?.find(event => !event.success && event.error_message)
  const reason = failed ? `${failed.action_name || failed.action_type}: ${failed.error_message}` : report.error || ''
  return reason.length > 240 ? `${reason.slice(0, 239)}…` : reason
}

function blockerHosts(hosts: ReplayBlockerGroup['hosts']): string {
  const shown = hosts.slice(0, 3).map(({ host, count }) => `${host} (${count})`).join(', ')
  return hosts.length > 3 ? `${shown} and ${hosts.length - 3} more` : shown
}

// verificationProgressLabel says how far a running verification has got and
// why its latest step failed, so a long replay is never a silent wait.
function verificationProgressLabel(progress: BrowserReplayProgressSummary | null, total: number): string {
  const steps = Math.min(progress?.steps ?? 0, total)
  const label = steps === 0 ? 'Verifying — starting the replay' : `Verifying — step ${steps} of ${total} done`
  return progress?.lastError ? `${label}. Last error: ${progress.lastError}` : label
}

interface PreviewCorrelation {
  name: string
  applied: boolean
  needsReview: boolean
  foundIn?: number
  usedIn: number[]
}

// previewCorrelations reads the HTTP output's correlations (browser replay does
// not correlate). The shared converter numbers requests in found_in_step and
// used_in_steps, the native Salesforce rewrite in found_in_seq and used_in_seqs.
function previewCorrelations(preview: RecorderImportResult): PreviewCorrelation[] {
  const items: unknown = preview.correlations
  if (!Array.isArray(items)) return []
  return items.flatMap((item): PreviewCorrelation[] => {
    if (!item || typeof item !== 'object') return []
    const correlation = item as Record<string, unknown>
    if (typeof correlation.name !== 'string' || !correlation.name) return []
    const foundIn = typeof correlation.found_in_step === 'number' ? correlation.found_in_step
      : typeof correlation.found_in_seq === 'number' ? correlation.found_in_seq : undefined
    const usedIn = Array.isArray(correlation.used_in_steps) ? correlation.used_in_steps
      : Array.isArray(correlation.used_in_seqs) ? correlation.used_in_seqs : []
    return [{
      name: correlation.name,
      applied: correlation.pre_applied === true,
      needsReview: typeof correlation.review_action === 'string' && correlation.review_action !== '',
      foundIn,
      usedIn: usedIn.filter((step): step is number => typeof step === 'number'),
    }]
  })
}

function correlationSummary(correlations: PreviewCorrelation[]): string {
  if (correlations.length === 0) return 'None detected'
  const applied = correlations.filter(correlation => correlation.applied).length
  const toReview = correlations.filter(correlation => correlation.needsReview || !correlation.applied).length
  return [`${applied} applied`, toReview > 0 ? `${toReview} to review` : ''].filter(Boolean).join(', ')
}

export interface SelectedRecordingStepSummary {
  seq: number
  kind: string
  actionType: string
  labelOrTarget: string
  value?: string
  masked: boolean
  url?: string
  title?: string
  section: string
  transaction?: string
  frameSelector?: string
  excluded: boolean
  candidates: Array<{ kind: string; value: string; confidence: number; reason?: string }>
  verificationStatus?: 'passed' | 'failed' | 'blocked' | 'warning'
  verificationNote?: string
  annotations?: Array<{ kind: string; text: string }>
}

function stepTransactionAt(
  step: BrowserRecorderStep,
  markers: BrowserRecorderSession['markers'],
): string | undefined {
  if (!markers?.length) return undefined
  const stepMs = Date.parse(step.timestamp)
  if (!Number.isFinite(stepMs)) return undefined
  const open: string[] = []
  for (const marker of markers) {
    const markerMs = Date.parse(marker.timestamp)
    if (!Number.isFinite(markerMs) || markerMs > stepMs) continue
    if (marker.kind === 'transaction_start' && marker.name) {
      open.push(marker.name)
    } else if (marker.kind === 'transaction_end' && marker.name) {
      const idx = open.lastIndexOf(marker.name)
      if (idx >= 0) open.splice(idx, 1)
    }
  }
  return open.length > 0 ? open.join(' / ') : undefined
}

function stepHost(url?: string): string {
  if (!url) return ''
  try {
    return new URL(url).hostname.toLowerCase()
  } catch {
    return ''
  }
}

function buildSelectedStepSummary(
  step: BrowserRecorderStep,
  session: BrowserRecorderSession,
  outputReports: Record<number, BrowserReplayReport>,
  outputStartErrors: Record<number, { message: string; issues: string[] | null }>,
): SelectedRecordingStepSummary {
  const masked = Boolean(step.masked || step.mark_secret)
  const labelOrTarget =
    step.element?.aria_label
    || step.element?.text
    || step.element?.name
    || step.element?.placeholder
    || step.element?.id
    || step.candidates?.[0]?.value
    || step.title
    || step.url
    || ''
  const primarySelector = step.candidates?.[0]?.value
  const reports = Object.values(outputReports)
  let verificationStatus: SelectedRecordingStepSummary['verificationStatus']
  let verificationNote: string | undefined

  for (const report of reports) {
    const repair = report.repair_suggestions?.find(
      suggestion => suggestion.fields?.recorder_step_seq !== undefined
        && Number(suggestion.fields.recorder_step_seq) === step.seq,
    )
    const matchedEvent = report.events?.find(
      event => event.source_step_index === step.seq || (primarySelector && event.selector === primarySelector),
    )
    if (matchedEvent) {
      if (!matchedEvent.success) {
        verificationStatus = 'failed'
        verificationNote = matchedEvent.error_message || 'Replay verification step failed.'
        break
      }
      if (repair) {
        verificationStatus = 'warning'
        verificationNote = repair.title || repair.description
      } else if (!verificationStatus) {
        verificationStatus = 'passed'
        verificationNote = 'Verified in latest replay.'
      }
    } else if (repair && !verificationStatus) {
      verificationStatus = 'warning'
      verificationNote = repair.title || repair.description
    }
  }

  if (!verificationStatus) {
    const host = stepHost(step.url)
    for (const failure of Object.values(outputStartErrors)) {
      if (!failure.issues?.length) continue
      const matchingIssue = failure.issues.find(issue => {
        const lower = issue.toLowerCase()
        if (host && lower.includes(host)) return true
        if (primarySelector && issue.includes(primarySelector)) return true
        return false
      })
      if (matchingIssue) {
        verificationStatus = 'blocked'
        verificationNote = matchingIssue
        break
      }
    }
  }

  const annotations = (session.annotations || [])
    .filter(annotation => annotation.near_step === step.seq)
    .slice(0, 5)
    .map(annotation => ({ kind: annotation.kind, text: annotation.text }))

  return {
    seq: step.seq,
    kind: step.kind,
    actionType: STEP_KIND_LABELS[step.kind] || step.kind,
    labelOrTarget,
    value: masked ? '•••••• (masked)' : step.value,
    masked,
    url: step.url,
    title: step.title,
    section: step.section || 'actions',
    transaction: stepTransactionAt(step, session.markers),
    frameSelector: step.frame_selector,
    excluded: Boolean(step.excluded),
    candidates: (step.candidates || []).map(candidate => ({
      kind: candidate.kind,
      value: candidate.value,
      confidence: candidate.confidence,
      reason: candidate.reason,
    })),
    verificationStatus,
    verificationNote,
    annotations: annotations.length > 0 ? annotations : undefined,
  }
}

export interface BrowserRecorderControlPanelProps {
  sessionId: string
  /** Rendered as its own chrome-less page (popup window route). */
  standalone?: boolean
  /**
   * Destination folder for saved recordings. Absent in standalone mode, which
   * is a popup route with no surrounding folder context, so those saves keep
   * landing at the project root.
   */
  destinationControl?: ReactNode
  folderId?: string | null
  onImported?: (result: ImportedSaveResult) => void
  onEdit?: (script: ScriptDefinition) => void
  /** Docked mode: remove the panel from the studio after the user is done. */
  onDismiss?: () => void
  onDiscard?: () => void
  onSessionStateChange?: (state: {
    sessionId: string
    status: BrowserRecorderSession['status'] | null
    loadError: string
  }) => void
  hidden?: boolean
  /** Reports nested save/review work so the parent can fence destination changes. */
  onOperationBusyChange?: (busy: boolean) => void
  /** Project recording profile the HAR-derived HTTP script applies. */
  recordingProfileId?: string
  /** The profile's HTTP script level, which preselects the level control. */
  recordingProfileHTTPScriptLevel?: 'url' | 'html'
  onSelectedStepSummaryChange?: (summary: SelectedRecordingStepSummary | null) => void
  onStepSelected?: () => void
  onConversionOptionsChange?: (options: { alsoCreateHTTP: boolean; httpScriptLevel: 'url' | 'html' }) => void
}

function HistoricalVerification(props: BrowserReplayProgressProps) {
  const [open, setOpen] = useState(false)
  return <details onToggle={event => setOpen(event.currentTarget.open)}><summary>Replay {props.replaySessionId}</summary>{open && <BrowserReplayProgress {...props} />}</details>
}

interface RetainedBatchSaveOperation {
  generation: number
  projectId?: string
  folderId: string | null
  secretSignature: string
  scriptNames: string[]
  operationId: string
  uncertain: boolean
  scripts?: ScriptDefinition[]
  attestedScripts?: ScriptDefinition[]
  attestedExpiresAt?: string
}

export default function BrowserRecorderControlPanel({
  sessionId,
  standalone = false,
  folderId,
  destinationControl,
  onImported,
  onEdit,
  onDismiss,
  onDiscard,
  onSessionStateChange,
  hidden = false,
  onOperationBusyChange,
  recordingProfileId,
  recordingProfileHTTPScriptLevel,
  onSelectedStepSummaryChange,
  onStepSelected,
  onConversionOptionsChange,
}: BrowserRecorderControlPanelProps) {
  const api = useRecordingApi()
  const navigationGuardRunner = useNavigationGuardRunner()
  const panelRootRef = useRef<HTMLDivElement | null>(null)
  const previewBatchSaveRef = useRef<RetainedBatchSaveOperation | null>(null)
  const salesforceBatchSaveRef = useRef<RetainedBatchSaveOperation | null>(null)
  const [pendingBridgeBatchSave, setPendingBridgeBatchSave] = useState(false)
  const [pendingSalesforceBatchSave, setPendingSalesforceBatchSave] = useState(false)
  const [secretsOpen, setSecretsOpen] = useState(false)
  const panelActiveRef = useRef(true)
  useEffect(() => {
    panelActiveRef.current = true
    const rootNode = panelRootRef.current
    const wasConnected = Boolean(rootNode?.isConnected)
    return () => {
      if (wasConnected && rootNode?.isConnected) return
      panelActiveRef.current = false
    }
  }, [])
  const [loadedSession, setSession] = useState<BrowserRecorderSession | null>(null)
  const session = loadedSession?.id === sessionId ? loadedSession : null
  const [loadError, setLoadError] = useState('')
  const [hostLost, setHostLost] = useState(false)
  const [scriptName, setScriptName] = useState('')
  const [preview, setPreview] = useState<RecorderImportResult | null>(null)
  const [handedOffLane, setHandedOffLane] = useState<'preview' | 'salesforce' | null>(null)
  const previewRef = useRef<RecorderImportResult | null>(null)
  const publishPreview = useCallback((next: RecorderImportResult | null) => {
    previewRef.current = next
    setPreview(next)
    setHandedOffLane(current => (current === 'preview' ? null : current))
  }, [])
  const [salesforceDraft, setSalesforceDraft] = useState<SalesforceImportResult | null>(null)
  const salesforceDraftRef = useRef<SalesforceImportResult | null>(null)
  const publishSalesforceDraft = useCallback((next: SalesforceImportResult | null) => {
    salesforceDraftRef.current = next
    setSalesforceDraft(next)
    setHandedOffLane(current => (current === 'salesforce' ? null : current))
  }, [])
  const [previewPreparedSecrets, setPreviewPreparedSecrets] = useState<PreparedSecretBindings | null>(null)
  const [salesforcePreparedSecrets, setSalesforcePreparedSecrets] = useState<PreparedSecretBindings | null>(null)
  const [previewParamApplyingByOutput, setPreviewParamApplyingByOutput] = useState<Record<number, boolean>>({})
  const previewParameterizationApplying = Object.values(previewParamApplyingByOutput).some(Boolean)
  const [salesforceParameterizationApplying, setSalesforceParameterizationApplying] = useState(false)
  const [importDraftExpiryGeneration, setImportDraftExpiryGeneration] = useState(0)
  const [savedScript, setSavedScript] = useState<StoredScript | null>(null)
  const [busy, setBusy] = useState(false)
  const operationBusy = busy || previewParameterizationApplying || salesforceParameterizationApplying
  useEffect(() => {
    onOperationBusyChange?.(operationBusy)
    return () => onOperationBusyChange?.(false)
  }, [onOperationBusyChange, operationBusy])
  const [feedback, setFeedback] = useState('')
  const [feedbackType, setFeedbackType] = useState<'success' | 'error'>('success')
  const [navigateScheme, setNavigateScheme] = useState<HttpURLScheme>(DEFAULT_HTTP_URL_SCHEME)
  const [navigateAddress, setNavigateAddress] = useState('')
  const [splitAtTransactions, setSplitAtTransactions] = useState(false)
  const [alsoCreateHTTP, setAlsoCreateHTTP] = useState(false)
  const [httpScriptLevel, setHTTPScriptLevel] = useState<'url' | 'html'>(() => recordingProfileHTTPScriptLevel || 'url')
  const [httpVersionMode, setHTTPVersionMode] = useState<HTTPVersionImportMode>('upgrade')
  const [parameterizeInputs, setParameterizeInputs] = useState(false)
  const [suggestions, setSuggestions] = useState<BrowserRecorderTransactionSuggestion[]>([])
  const [replaySessionId, setReplaySessionId] = useState<string | null>(null)
  const replaySessionIdRef = useRef<string | null>(replaySessionId)
  replaySessionIdRef.current = replaySessionId
  const [lastVerifyReport, setLastVerifyReport] = useState<BrowserReplayReport | null>(null)
  const lastVerifyReportRef = useRef<BrowserReplayReport | null>(null)
  lastVerifyReportRef.current = lastVerifyReport
  // The running verification's progress, shown beside the output it verifies.
  const [verifyProgress, setVerifyProgress] = useState<BrowserReplayProgressSummary | null>(null)
  const [stepSearch, setStepSearch] = useState('')
  const [stepSectionFilter, setStepSectionFilter] = useState<'all' | 'init' | 'actions' | 'teardown'>('all')
  const [showAllSteps, setShowAllSteps] = useState(false)
  const [selectedStepSeq, setSelectedStepSeq] = useState<number | null>(null)
  const [showAllIssues, setShowAllIssues] = useState(false)
  const httpScriptLevelId = useId()
  const {
    activeTab: activeReviewTab,
    setActiveTab: setActiveReviewTab,
    notifyPreviewArrived,
    notifySalesforceArrived,
    resetReviewTabs,
  } = useBrowserRecordingReview({
    hasPreview: Boolean(preview),
    hasSalesforceDraft: Boolean(salesforceDraft && (salesforceDraft.script || salesforceDraft.scripts?.[0])),
  })
  // On the Recording Agent, verify can replay in a visible browser, which a
  // site's bot wall may let through when it refuses a headless one.
  const [verifyVisibleBrowser, setVerifyVisibleBrowser] = useState(false)
  const visibleVerifyOffered = !!api.browserRecorderBridge
  const issueSummary = useMemo(
    () => summarizeRecordingIssues(session?.annotations ?? [], session?.start_url ?? ''),
    [session?.annotations, session?.start_url],
  )
  const rawSteps = useMemo(() => session?.steps || [], [session?.steps])
  const steps = useMemo(() => rawSteps.filter(step => !step.deleted), [rawSteps])
  const hasConvertibleSteps = useMemo(() => {
    if (rawSteps.length > 0) return steps.some(step => !step.excluded)
    return (session?.step_count ?? 0) > 0 || (session?.navigation_count ?? 0) > 1
  }, [rawSteps.length, session?.navigation_count, session?.step_count, steps])
  const [emptyConversionResult, setEmptyConversionResult] = useState(false)
  const emptyStepsReasonId = useId()
  const onConversionOptionsChangeRef = useRef(onConversionOptionsChange)
  onConversionOptionsChangeRef.current = onConversionOptionsChange
  useEffect(() => {
    onConversionOptionsChangeRef.current?.({ alsoCreateHTTP, httpScriptLevel })
  }, [alsoCreateHTTP, httpScriptLevel])
  useEffect(() => {
    const rootNode = panelRootRef.current
    const wasConnected = Boolean(rootNode?.isConnected)
    return () => {
      if (wasConnected && rootNode?.isConnected) return
      onConversionOptionsChangeRef.current?.({ alsoCreateHTTP: false, httpScriptLevel: 'url' })
    }
  }, [])
  const stepSearchQuery = stepSearch.trim().toLowerCase()
  const visibleSteps = useMemo(() => [...steps].sort((a, b) => session?.status === 'stopped' ? a.seq - b.seq : b.seq - a.seq).filter(step => {
    if (stepSectionFilter !== 'all' && (step.section || 'actions') !== stepSectionFilter) return false
    if (!stepSearchQuery) return true
    const detail = stepDetail(step)
    return [
      String(step.seq),
      step.kind,
      detail,
      step.url,
      step.title,
      step.section,
      step.candidates?.[0]?.value,
    ].filter(Boolean).join(' ').toLowerCase().includes(stepSearchQuery)
  }), [stepSearchQuery, stepSectionFilter, steps, session?.status])
  const renderedSteps = useMemo(
    () => showAllSteps ? visibleSteps : visibleSteps.slice(0, 25),
    [showAllSteps, visibleSteps],
  )
  const [stepThumbnails, setStepThumbnails] = useState<Record<number, string>>({})
  const [stepThumbnailsLoading, setStepThumbnailsLoading] = useState(false)
  const recorderRequestScope = api.browserRecorderRequestScope
  const refreshInFlightRef = useRef<{ sessionId: string; recorderRequestScope: string; request: Promise<void> } | null>(null)
  const verificationStartScopeRef = useRef<object | null>(null)
  const conversionActionScopeRef = useRef<{ scope: object } | null>(null)
  const previewFetchTokenRef = useRef(0)
  const salesforceFetchTokenRef = useRef(0)
  const sessionScopeRef = useRef({ sessionId, recorderRequestScope, generation: 0 })
  const feedbackTimerRef = useRef<number | null>(null)
  const previewCredentialReviewRef = useRef<SecretBindingReviewHandle | null>(null)
  const salesforceCredentialReviewRef = useRef<SecretBindingReviewHandle | null>(null)
  const previewParamReviewRefs = useRef<Map<number, ParameterizationReviewHandle>>(new Map())
  const salesforceParamReviewRef = useRef<ParameterizationReviewHandle | null>(null)
  const [unappliedParamPrompt, setUnappliedParamPrompt] = useState<{
    target: 'preview' | 'salesforce'
    count: number
    clearsVerification: boolean
    verificationWasCleared?: boolean
    applying: boolean
    error: string | null
  } | null>(null)
  const [pendingPostParamSaveTarget, setPendingPostParamSaveTarget] = useState<{
    target: 'preview' | 'salesforce'
    discardEpoch: number
  } | null>(null)
  const [previewBaseName, setPreviewBaseName] = useState('')
  const previewBaseNameRef = useRef('')
  const seededScriptNameSessionIdRef = useRef<string | null>(null)
  const [paramReviewGenerations, setParamReviewGenerations] = useState<Record<number, number>>({})
  const [paramResetEpoch, setParamResetEpoch] = useState(0)
  const [salesforceParamResetEpoch, setSalesforceParamResetEpoch] = useState(0)
  const previewPreparedSecretsRef = useRef<PreparedSecretBindings | null>(null)
  const handlePreviewPreparedSecretsChange = useCallback((next: PreparedSecretBindings | null) => {
    previewPreparedSecretsRef.current = next
    setPreviewPreparedSecrets(next)
  }, [])
  const [previewSecretDestState, setPreviewSecretDestState] = useState<Record<string, RequirementDestinationState>>({})
  const previewSecretDestStateRef = useRef<Record<string, RequirementDestinationState>>({})
  const handlePreviewSecretDestStateChange = useCallback((next: Record<string, RequirementDestinationState>) => {
    previewSecretDestStateRef.current = next
    setPreviewSecretDestState(next)
  }, [])
  const [previewConfiguredSecretsSeq, setPreviewConfiguredSecretsSeq] = useState(0)
  const previewConfiguredSecretsSeqRef = useRef(0)
  const salesforcePreparedSecretsRef = useRef<PreparedSecretBindings | null>(null)
  const handleSalesforcePreparedSecretsChange = useCallback((next: PreparedSecretBindings | null) => {
    salesforcePreparedSecretsRef.current = next
    setSalesforcePreparedSecrets(next)
  }, [])
  const [salesforceSecretDestState, setSalesforceSecretDestState] = useState<Record<string, RequirementDestinationState>>({})
  const salesforceSecretDestStateRef = useRef<Record<string, RequirementDestinationState>>({})
  const handleSalesforceSecretDestStateChange = useCallback((next: Record<string, RequirementDestinationState>) => {
    salesforceSecretDestStateRef.current = next
    setSalesforceSecretDestState(next)
  }, [])
  const [salesforceConfiguredSecretsSeq, setSalesforceConfiguredSecretsSeq] = useState(0)
  const salesforceConfiguredSecretsSeqRef = useRef(0)
  const [savedPreviewRecord, setSavedPreviewRecord] = useState<{
    generation: number
    name: string
    secretSignature: string | null
    scripts: StoredScript[]
    warnings: string[]
  } | null>(null)
  const savedPreviewRecordRef = useRef<{
    generation: number
    name: string
    secretSignature: string | null
    scripts: StoredScript[]
    warnings: string[]
  } | null>(null)
  const updateSavedPreviewRecord = useCallback((next: {
    generation: number
    name: string
    secretSignature: string | null
    scripts: StoredScript[]
    warnings: string[]
  } | null) => {
    savedPreviewRecordRef.current = next
    setSavedPreviewRecord(next)
  }, [])
  const [savedSalesforceRecord, setSavedSalesforceRecord] = useState<{
    generation: number
    secretSignature: string | null
    scripts: StoredScript[]
    warnings: string[]
  } | null>(null)
  const savedSalesforceRecordRef = useRef<{
    generation: number
    secretSignature: string | null
    scripts: StoredScript[]
    warnings: string[]
  } | null>(null)
  const updateSavedSalesforceRecord = useCallback((next: {
    generation: number
    secretSignature: string | null
    scripts: StoredScript[]
    warnings: string[]
  } | null) => {
    savedSalesforceRecordRef.current = next
    setSavedSalesforceRecord(next)
  }, [])
  const getPreviewSecretSignature = () =>
    buildSecretBindingSignature(
      previewRef.current?.secret_binding_requirements,
      previewPreparedSecretsRef.current,
      previewSecretDestStateRef.current,
      previewConfiguredSecretsSeqRef.current,
    )
  const getSalesforceSecretSignature = () =>
    buildSecretBindingSignature(
      salesforceDraftRef.current?.secret_binding_requirements,
      salesforcePreparedSecretsRef.current,
      salesforceSecretDestStateRef.current,
      salesforceConfiguredSecretsSeqRef.current,
    )
  useEffect(() => {
    if (savedPreviewRecordRef.current && savedPreviewRecordRef.current.secretSignature === null) {
      savedPreviewRecordRef.current.secretSignature = getPreviewSecretSignature()
    }
    if (savedSalesforceRecordRef.current && savedSalesforceRecordRef.current.secretSignature === null) {
      savedSalesforceRecordRef.current.secretSignature = getSalesforceSecretSignature()
    }
  })
  const historyKey = `browser-verification-history:${recorderRequestScope}:${sessionId}`
  const [verificationHistory, setVerificationHistory] = useState<string[]>([])
  useEffect(() => {
    try {
      const ids: unknown = JSON.parse(sessionStorage.getItem(historyKey) || '[]')
      setVerificationHistory(Array.isArray(ids) ? ids.filter((id): id is string => typeof id === 'string').slice(0, 8) : [])
    } catch { setVerificationHistory([]) }
  }, [historyKey])
  const rememberVerification = (id: string) => {
    setVerificationHistory(previous => {
      const next = [id, ...previous.filter(value => value !== id)].slice(0, 8)
      try { sessionStorage.setItem(historyKey, JSON.stringify(next)) } catch { /* Evidence remains available for this panel. */ }
      return next
    })
  }
  const previewReviewGenerationRef = useRef(0)
  const salesforceReviewGenerationRef = useRef(0)
  const [previewReviewGeneration, setPreviewReviewGeneration] = useState(0)
  const [salesforceReviewGeneration, setSalesforceReviewGeneration] = useState(0)
  const [previewConfiguredCredentialReviewIdentity, setPreviewConfiguredCredentialReviewIdentity] = useState('')
  const [salesforceConfiguredCredentialReviewIdentity, setSalesforceConfiguredCredentialReviewIdentity] = useState('')
  const previewCredentialReviewIdentity = `${previewReviewGeneration}:${sessionId}`
  const salesforceCredentialReviewIdentity = `${salesforceReviewGeneration}:${sessionId}`
  const previewProjectSecretsConfiguredForReview = previewConfiguredCredentialReviewIdentity === previewCredentialReviewIdentity
  const salesforceProjectSecretsConfiguredForReview = salesforceConfiguredCredentialReviewIdentity === salesforceCredentialReviewIdentity
  const verificationRevisionRef = useRef(0)
  const verificationGenerationRef = useRef(0)
  const verificationOutputRef = useRef(0)
  const [outputReports, setOutputReports] = useState<Record<number, BrowserReplayReport>>({})
  const outputReportsRef = useRef<Record<number, BrowserReplayReport>>({})
  // Why verification could not start, per output: the message and, when the
  // script's review gates refused it, each gate.
  const [outputStartErrors, setOutputStartErrors] = useState<Record<number, { message: string; issues: string[] | null }>>({})
  const selectedStepSummary = useMemo(() => {
    if (!session || selectedStepSeq === null) return null
    const step = steps.find(candidate => candidate.seq === selectedStepSeq)
    if (!step) return null
    return buildSelectedStepSummary(step, session, outputReports, outputStartErrors)
  }, [outputReports, outputStartErrors, selectedStepSeq, session, steps])
  const onSelectedStepSummaryChangeRef = useRef(onSelectedStepSummaryChange)
  onSelectedStepSummaryChangeRef.current = onSelectedStepSummaryChange
  const lastEmittedStepSummaryRef = useRef<string>('null')
  useEffect(() => {
    const serialized = selectedStepSummary ? JSON.stringify(selectedStepSummary) : 'null'
    if (lastEmittedStepSummaryRef.current === serialized) return
    lastEmittedStepSummaryRef.current = serialized
    onSelectedStepSummaryChangeRef.current?.(selectedStepSummary)
  }, [selectedStepSummary])
  useEffect(() => () => {
    if (lastEmittedStepSummaryRef.current !== 'null') {
      lastEmittedStepSummaryRef.current = 'null'
      onSelectedStepSummaryChangeRef.current?.(null)
    }
  }, [])
  // A replay is followed only once its start was accepted (or its answer was
  // lost), so its progress never polls a session that does not exist yet.
  const [replayAccepted, setReplayAccepted] = useState(false)
  // Save outcomes and problems, shown beside the Save button.
  const [saveFeedback, setSaveFeedback] = useState<{ message: string; type: 'success' | 'error' } | null>(null)
  const [salesforceSaveFeedback, setSalesforceSaveFeedback] = useState<{ message: string; type: 'success' | 'error' } | null>(null)
  const invalidateVerification = useCallback(() => {
    verificationRevisionRef.current += 1
    setFeedback(current => {
      if (/^(Replay verification|Verifying)/.test(current)) {
        if (feedbackTimerRef.current !== null) {
          window.clearTimeout(feedbackTimerRef.current)
          feedbackTimerRef.current = null
        }
        return ''
      }
      return current
    })
    lastVerifyReportRef.current = null
    setLastVerifyReport(null)
    setReplaySessionId(null)
    setReplayAccepted(false)
    outputReportsRef.current = {}
    setOutputReports({})
    setOutputStartErrors({})
  }, [])
  const advancePreviewReviewGeneration = useCallback(() => {
    previewFetchTokenRef.current += 1
    invalidateVerification()
    // A changed or re-run conversion is a new draft: the last save outcome
    // no longer describes it.
    setSaveFeedback(null)
    savedPreviewRecordRef.current = null
    setSavedPreviewRecord(null)
    setPendingBridgeBatchSave(false)
    previewBatchSaveRef.current = null
    const next = previewReviewGenerationRef.current + 1
    previewReviewGenerationRef.current = next
    setPreviewReviewGeneration(next)
    return next
  }, [invalidateVerification])
  const advanceSalesforceReviewGeneration = useCallback(() => {
    salesforceFetchTokenRef.current += 1
    setSalesforceSaveFeedback(null)
    savedSalesforceRecordRef.current = null
    setSavedSalesforceRecord(null)
    setPendingSalesforceBatchSave(false)
    salesforceBatchSaveRef.current = null
    const next = salesforceReviewGenerationRef.current + 1
    salesforceReviewGenerationRef.current = next
    setSalesforceReviewGeneration(next)
    return next
  }, [])
  // The review generation and script name each draft was last saved at: a later
  // conversion, edit, or rename is unsaved work again, so leaving asks first.
  const [savedPreviewGeneration, setSavedPreviewGeneration] = useState<number | null>(null)
  const savedPreviewGenerationRef = useRef<number | null>(null)
  const updateSavedPreviewGeneration = useCallback((value: number | null) => {
    savedPreviewGenerationRef.current = value
    setSavedPreviewGeneration(value)
  }, [])
  const [savedScriptName, setSavedScriptName] = useState<string | null>(null)
  const savedScriptNameRef = useRef<string | null>(null)
  const updateSavedScriptName = useCallback((value: string | null) => {
    savedScriptNameRef.current = value
    setSavedScriptName(value)
  }, [])
  const [savedSalesforceGeneration, setSavedSalesforceGeneration] = useState<number | null>(null)
  const savedSalesforceGenerationRef = useRef<number | null>(null)
  const updateSavedSalesforceGeneration = useCallback((value: number | null) => {
    savedSalesforceGenerationRef.current = value
    setSavedSalesforceGeneration(value)
  }, [])
  const effectiveBrowserScriptName = scriptName.trim() || session?.name?.trim() || 'Recorded Browser Script'
  const controllerSaveLocked = savedScript !== null && savedPreviewGeneration !== null && savedPreviewGeneration === previewReviewGeneration && !api.browserRecorderBridge
  const guardPreviewScript0 = importResultScripts(preview)[0]
  const guardPreviewRequiresCredentialSave = credentialPreservingImportDraftRequiresSave(
    preview,
    guardPreviewScript0,
    preview?.secret_binding_requirements,
  )
  const hasSavedCredentialPreservingPreview = Boolean(
    savedPreviewRecord
    && savedPreviewRecord.generation === previewReviewGeneration
    && guardPreviewRequiresCredentialSave,
  )
  const guardSalesforceScript0 = salesforceDraft?.script || salesforceDraft?.scripts?.[0]
  const guardSalesforceRequiresCredentialSave = credentialPreservingImportDraftRequiresSave(
    salesforceDraft,
    guardSalesforceScript0,
    salesforceDraft?.secret_binding_requirements,
  )
  const hasSavedCredentialPreservingSalesforce = Boolean(
    savedSalesforceRecord
    && savedSalesforceRecord.generation === salesforceReviewGeneration
    && guardSalesforceRequiresCredentialSave,
  )
  const previewNameLocked = controllerSaveLocked || hasSavedCredentialPreservingPreview
  const scriptNameLocked = previewNameLocked || pendingBridgeBatchSave
  const currentPreviewSecretSignature = preview
    ? buildSecretBindingSignature(
      preview.secret_binding_requirements,
      previewPreparedSecrets,
      previewSecretDestState,
      previewConfiguredSecretsSeq,
    )
    : 'none'
  const previewPostSaveSecretEdited = Boolean(
    !hasSavedCredentialPreservingPreview
    && savedPreviewRecord
    && savedPreviewRecord.generation === previewReviewGeneration
    && savedPreviewRecord.secretSignature !== null
    && savedPreviewRecord.secretSignature !== currentPreviewSecretSignature,
  )
  const currentSalesforceSecretSignature = salesforceDraft
    ? buildSecretBindingSignature(
      salesforceDraft.secret_binding_requirements,
      salesforcePreparedSecrets,
      salesforceSecretDestState,
      salesforceConfiguredSecretsSeq,
    )
    : 'none'
  const salesforcePostSaveSecretEdited = Boolean(
    !hasSavedCredentialPreservingSalesforce
    && savedSalesforceRecord
    && savedSalesforceRecord.generation === salesforceReviewGeneration
    && savedSalesforceRecord.secretSignature !== null
    && savedSalesforceRecord.secretSignature !== currentSalesforceSecretSignature,
  )
  useEffect(() => {
    if (previewPostSaveSecretEdited) {
      updateSavedPreviewGeneration(null)
      updateSavedPreviewRecord(null)
    }
  }, [previewPostSaveSecretEdited, updateSavedPreviewGeneration, updateSavedPreviewRecord])
  useEffect(() => {
    if (salesforcePostSaveSecretEdited) {
      updateSavedSalesforceGeneration(null)
      updateSavedSalesforceRecord(null)
    }
  }, [salesforcePostSaveSecretEdited, updateSavedSalesforceGeneration, updateSavedSalesforceRecord])
  const previewUnsaved = preview !== null && (
    savedPreviewGeneration !== previewReviewGeneration
    || (!previewNameLocked && savedScriptName !== effectiveBrowserScriptName)
    || previewPostSaveSecretEdited
  )
  const salesforceUnsaved = salesforceDraft !== null && (
    savedSalesforceGeneration !== salesforceReviewGeneration
    || salesforcePostSaveSecretEdited
  )
  const reviewUnsaved = previewUnsaved || salesforceUnsaved
  const effectivePreviewUnsaved =
    previewUnsaved && !(hidden && handedOffLane === 'preview')
  const effectiveSalesforceUnsaved =
    salesforceUnsaved && !(hidden && handedOffLane === 'salesforce')
  const effectiveReviewUnsaved = effectivePreviewUnsaved || effectiveSalesforceUnsaved
  const reviewUnsavedLiveRef = useRef(effectiveReviewUnsaved)
  reviewUnsavedLiveRef.current = effectiveReviewUnsaved
  const isSalesforceDraftDirtyNow = () => {
    const currentSalesforce = salesforceDraftRef.current
    if (!currentSalesforce) return false
    const currentSalesforceCredSave = credentialPreservingImportDraftRequiresSave(
      currentSalesforce,
      currentSalesforce.script || currentSalesforce.scripts?.[0],
      currentSalesforce.secret_binding_requirements,
    )
    const currentSavedCredSalesforce = Boolean(
      savedSalesforceRecordRef.current
      && savedSalesforceRecordRef.current.generation === salesforceReviewGenerationRef.current
      && currentSalesforceCredSave,
    )
    const currentPostSaveSalesforceSecretEdited = Boolean(
      !currentSavedCredSalesforce
      && savedSalesforceRecordRef.current
      && savedSalesforceRecordRef.current.generation === salesforceReviewGenerationRef.current
      && savedSalesforceRecordRef.current.secretSignature !== null
      && savedSalesforceRecordRef.current.secretSignature !== getSalesforceSecretSignature(),
    )
    return (
      savedSalesforceGenerationRef.current !== salesforceReviewGenerationRef.current
      || currentPostSaveSalesforceSecretEdited
    )
  }
  const isPreviewDraftDirtyNow = () => {
    const currentPreview = previewRef.current
    if (!currentPreview) return false
    const currentEffectiveName = scriptName.trim() || session?.name?.trim() || 'Recorded Browser Script'
    const currentPreviewCredSave = credentialPreservingImportDraftRequiresSave(
      currentPreview,
      importResultScripts(currentPreview)[0],
      currentPreview.secret_binding_requirements,
    )
    const currentSavedCredPreview = Boolean(
      savedPreviewRecordRef.current
      && savedPreviewRecordRef.current.generation === previewReviewGenerationRef.current
      && currentPreviewCredSave,
    )
    const currentNameLocked = (
      savedScript !== null
      && savedPreviewGenerationRef.current !== null
      && savedPreviewGenerationRef.current === previewReviewGenerationRef.current
      && !api.browserRecorderBridge
    ) || currentSavedCredPreview
    const currentPostSavePreviewSecretEdited = Boolean(
      !currentSavedCredPreview
      && savedPreviewRecordRef.current
      && savedPreviewRecordRef.current.generation === previewReviewGenerationRef.current
      && savedPreviewRecordRef.current.secretSignature !== null
      && savedPreviewRecordRef.current.secretSignature !== getPreviewSecretSignature(),
    )
    return (
      savedPreviewGenerationRef.current !== previewReviewGenerationRef.current
      || (!currentNameLocked && savedScriptNameRef.current !== currentEffectiveName)
      || currentPostSavePreviewSecretEdited
    )
  }
  const settledSourceSecretSessionsRef = useRef(new Set<string>())
  const discardSourceSecretInFlightRef = useRef(new Map<string, Promise<void>>())
  const sessionProjectIdRef = useRef<string | undefined>(undefined)
  if (session?.project_id) {
    sessionProjectIdRef.current = session.project_id
  }
  const markSourceSecretSessionSettled = useCallback((
    settledSessionId: string | undefined,
    projectId: string | undefined,
  ) => {
    if (!settledSessionId || !projectId) return
    settledSourceSecretSessionsRef.current.add(`${projectId}\u0000${settledSessionId}`)
  }, [])
  const discardSourceSecretSession = useCallback(async (
    sourceSecretSessionId: string | undefined,
    projectId: string | undefined,
    credentialReview?: SecretBindingReviewHandle | null,
  ) => {
    if (!sourceSecretSessionId || !projectId) return
    const key = `${projectId}\u0000${sourceSecretSessionId}`
    if (settledSourceSecretSessionsRef.current.has(key)) return
    const existing = discardSourceSecretInFlightRef.current.get(key)
    if (existing) return existing
    const pending = (async () => {
      if (credentialReview) {
        await credentialReview.discardSourceSession()
      } else {
        await api.discardImportSecretSession({
          project_id: projectId,
          source_secret_session_id: sourceSecretSessionId,
        })
      }
      settledSourceSecretSessionsRef.current.add(key)
    })().finally(() => {
      discardSourceSecretInFlightRef.current.delete(key)
    })
    discardSourceSecretInFlightRef.current.set(key, pending)
    return pending
  }, [api])
  const discardEpochRef = useRef(0)
  const discardBrowserReviewUnsavedWork = useCallback(() => {
    discardEpochRef.current += 1
    conversionActionScopeRef.current = null
    if (panelActiveRef.current) {
      setBusy(false)
      setHandedOffLane(null)
    }
    const projectId = session?.project_id ?? sessionProjectIdRef.current
    const currentPreview = previewRef.current
    const currentEffectiveName = scriptName.trim() || session?.name?.trim() || 'Recorded Browser Script'
    const currentPreviewCredSave = credentialPreservingImportDraftRequiresSave(
      currentPreview,
      importResultScripts(currentPreview)[0],
      currentPreview?.secret_binding_requirements,
    )
    const currentSavedCredPreview = Boolean(
      savedPreviewRecordRef.current
      && savedPreviewRecordRef.current.generation === previewReviewGenerationRef.current
      && currentPreviewCredSave,
    )
    const currentNameLocked = (
      savedScript !== null
      && savedPreviewGenerationRef.current !== null
      && savedPreviewGenerationRef.current === previewReviewGenerationRef.current
      && !api.browserRecorderBridge
    ) || currentSavedCredPreview
    const currentPostSavePreviewSecretEdited = Boolean(
      !currentSavedCredPreview
      && savedPreviewRecordRef.current
      && savedPreviewRecordRef.current.generation === previewReviewGenerationRef.current
      && savedPreviewRecordRef.current.secretSignature !== null
      && savedPreviewRecordRef.current.secretSignature !== getPreviewSecretSignature(),
    )
    if (
      currentPreview === null
      || savedPreviewGenerationRef.current !== previewReviewGenerationRef.current
      || currentPostSavePreviewSecretEdited
    ) {
      void discardSourceSecretSession(
        currentPreview?.source_secret_session_id,
        projectId,
        previewCredentialReviewRef.current,
      ).catch(() => {})
      advancePreviewReviewGeneration()
      setParamResetEpoch(c => c + 1)
      setParamReviewGenerations({})
      setPreviewParamApplyingByOutput({})
      publishPreview(null)
      previewRequestKeyRef.current = ''
      previewPreparedScriptsRef.current = null
      previewSaveBindingsRef.current = []
      previewScriptExpiriesRef.current = new Map()
      previewParameterizationSelectionsRef.current = new Map()
      handlePreviewPreparedSecretsChange(null)
      handlePreviewSecretDestStateChange({})
      previewConfiguredSecretsSeqRef.current = 0
      setPreviewConfiguredSecretsSeq(0)
      updateSavedPreviewGeneration(null)
      updateSavedPreviewRecord(null)
      updateSavedScriptName(null)
      previewBatchSaveRef.current = null
      setPendingBridgeBatchSave(false)
    } else {
      if ([...previewParamReviewRefs.current.values()].some(handle => handle.userModified)) {
        setParamResetEpoch(c => c + 1)
      }
      if (!currentNameLocked && savedScriptNameRef.current !== null && savedScriptNameRef.current !== currentEffectiveName) {
        setScriptName(savedScriptNameRef.current)
        previewBatchSaveRef.current = null
        setPendingBridgeBatchSave(false)
      }
    }
    const currentSalesforce = salesforceDraftRef.current
    const currentSalesforceCredSave = credentialPreservingImportDraftRequiresSave(
      currentSalesforce,
      currentSalesforce?.script || currentSalesforce?.scripts?.[0],
      currentSalesforce?.secret_binding_requirements,
    )
    const currentSavedCredSalesforce = Boolean(
      savedSalesforceRecordRef.current
      && savedSalesforceRecordRef.current.generation === salesforceReviewGenerationRef.current
      && currentSalesforceCredSave,
    )
    const currentPostSaveSalesforceSecretEdited = Boolean(
      !currentSavedCredSalesforce
      && savedSalesforceRecordRef.current
      && savedSalesforceRecordRef.current.generation === salesforceReviewGenerationRef.current
      && savedSalesforceRecordRef.current.secretSignature !== null
      && savedSalesforceRecordRef.current.secretSignature !== getSalesforceSecretSignature(),
    )
    if (
      currentSalesforce === null
      || savedSalesforceGenerationRef.current !== salesforceReviewGenerationRef.current
      || currentPostSaveSalesforceSecretEdited
    ) {
      void discardSourceSecretSession(
        currentSalesforce?.source_secret_session_id,
        projectId,
        salesforceCredentialReviewRef.current,
      ).catch(() => {})
      advanceSalesforceReviewGeneration()
      setSalesforceParamResetEpoch(c => c + 1)
      setSalesforceParameterizationApplying(false)
      publishSalesforceDraft(null)
      salesforcePreparedScriptsRef.current = null
      salesforceScriptExpiriesRef.current = new Map()
      handleSalesforcePreparedSecretsChange(null)
      handleSalesforceSecretDestStateChange({})
      salesforceConfiguredSecretsSeqRef.current = 0
      setSalesforceConfiguredSecretsSeq(0)
      updateSavedSalesforceGeneration(null)
      updateSavedSalesforceRecord(null)
      salesforceBatchSaveRef.current = null
      setPendingSalesforceBatchSave(false)
    } else if (salesforceParamReviewRef.current?.userModified) {
      setSalesforceParamResetEpoch(c => c + 1)
    }
    setUnappliedParamPrompt(null)
    setPendingPostParamSaveTarget(null)
    if (!previewRef.current && !salesforceDraftRef.current) {
      resetReviewTabs('steps')
    }
    reviewUnsavedLiveRef.current = false
  }, [
    advancePreviewReviewGeneration,
    advanceSalesforceReviewGeneration,
    api.browserRecorderBridge,
    discardSourceSecretSession,
    handlePreviewPreparedSecretsChange,
    handlePreviewSecretDestStateChange,
    handleSalesforcePreparedSecretsChange,
    handleSalesforceSecretDestStateChange,
    publishPreview,
    publishSalesforceDraft,
    resetReviewTabs,
    savedScript,
    scriptName,
    session?.name,
    session?.project_id,
    updateSavedPreviewGeneration,
    updateSavedPreviewRecord,
    updateSavedSalesforceGeneration,
    updateSavedSalesforceRecord,
    updateSavedScriptName,
  ])
  useUnsavedWorkGuard('BrowserRecorderControlPanel', 'Recording review', effectiveReviewUnsaved, discardBrowserReviewUnsavedWork, () => reviewUnsavedLiveRef.current)
  const prevHiddenRef = useRef(hidden)
  useLayoutEffect(() => {
    const wasHidden = prevHiddenRef.current
    prevHiddenRef.current = hidden
    if (wasHidden && !hidden) {
      setHandedOffLane(null)
      reviewUnsavedLiveRef.current = reviewUnsaved
      setImportDraftExpiryGeneration(current => current + 1)
    }
  }, [hidden, reviewUnsaved])
  const previewPreparedScriptsRef = useRef<ScriptDefinition[] | null>(null)
  const previewSaveBindingsRef = useRef<Array<SecretBindingSelection & { script_index: number }>>([])
  const previewScriptExpiriesRef = useRef<Map<number, string>>(new Map())
  const salesforcePreparedScriptsRef = useRef<ScriptDefinition[] | null>(null)
  const salesforceScriptExpiriesRef = useRef<Map<number, string>>(new Map())
  const previewRequestKeyRef = useRef('')
  // Only value-free suggestion IDs cross the preview/save boundary. The server
  // re-derives their mutation instructions against the fresh conversion.
  const previewParameterizationSelectionsRef = useRef<Map<number, Set<string>>>(new Map())

  if (
    sessionScopeRef.current.sessionId !== sessionId
    || sessionScopeRef.current.recorderRequestScope !== recorderRequestScope
  ) {
    sessionScopeRef.current = {
      sessionId,
      recorderRequestScope,
      generation: sessionScopeRef.current.generation + 1,
    }
  }
  const renderedSessionScope = sessionScopeRef.current
  const isCurrentSession = () => panelActiveRef.current && sessionScopeRef.current === renderedSessionScope

  const showFeedback = (msg: string, type: 'success' | 'error' = 'success') => {
    setFeedback(msg)
    setFeedbackType(type)
    if (feedbackTimerRef.current !== null) {
      window.clearTimeout(feedbackTimerRef.current)
      feedbackTimerRef.current = null
    }
    if (type !== 'error') {
      feedbackTimerRef.current = window.setTimeout(() => {
        feedbackTimerRef.current = null
        setFeedback('')
      }, 4000)
    }
  }

  const reportRecordingError = (e: unknown, fallbackMessage?: string) => {
    if (!isCurrentSession()) return
    if (isSessionHostLostError(e)) {
      setHostLost(true)
      const msg = formatSessionHostLostMessage(e, 'browser_recording')
      setLoadError(msg)
      showFeedback(msg, 'error')
      return
    }
    const msg = getErrorMessage(e, fallbackMessage || 'Recording request failed')
    showFeedback(msg, 'error')
  }

  const dismissFeedback = () => {
    if (feedbackTimerRef.current !== null) {
      window.clearTimeout(feedbackTimerRef.current)
      feedbackTimerRef.current = null
    }
    setFeedback('')
  }

  const agentReported = !!api.browserRecorderBridge
  const recordingFingerprintRef = useRef('')
  const acceptRecordingSession = useCallback((next: BrowserRecorderSession) => {
    const fingerprint = JSON.stringify([next.id, next.steps, next.markers, next.start_url, next.device_profile, recordingEnvironmentFingerprint(next.recording_environment, agentReported)])
    if (recordingFingerprintRef.current && recordingFingerprintRef.current !== fingerprint) {
      invalidateVerification()
      if (previewRef.current !== null || savedPreviewGenerationRef.current !== null) {
        advancePreviewReviewGeneration()
      }
      previewRequestKeyRef.current = ''
      setEmptyConversionResult(false)
    }
    recordingFingerprintRef.current = fingerprint
    if (next.status === 'stopped') {
      setFeedback(current => {
        if (current === 'Stop requested — finalizing browser and HAR capture') {
          if (feedbackTimerRef.current !== null) {
            window.clearTimeout(feedbackTimerRef.current)
            feedbackTimerRef.current = null
          }
          return ''
        }
        return current
      })
    }
    setSession(next)
  }, [advancePreviewReviewGeneration, invalidateVerification, agentReported])

  const refresh = useCallback(async () => {
    const inFlight = refreshInFlightRef.current
    if (inFlight?.sessionId === sessionId && inFlight.recorderRequestScope === recorderRequestScope) return inFlight.request
    const scope = { ...sessionScopeRef.current }
    const request = (async () => {
      try {
        const res = await api.getBrowserRecording(sessionId)
        if (sessionScopeRef.current.sessionId !== scope.sessionId || sessionScopeRef.current.recorderRequestScope !== scope.recorderRequestScope || sessionScopeRef.current.generation !== scope.generation) return
        acceptRecordingSession(res.session)
        setLoadError('')
      } catch (e: any) {
        if (sessionScopeRef.current.sessionId !== scope.sessionId || sessionScopeRef.current.recorderRequestScope !== scope.recorderRequestScope || sessionScopeRef.current.generation !== scope.generation) return
        if (isSessionHostLostError(e)) {
          setHostLost(true)
          setLoadError(formatSessionHostLostMessage(e, 'browser_recording'))
          return
        }
        setLoadError(e.message || 'Failed to load browser recording session')
      }
    })()
    refreshInFlightRef.current = { sessionId, recorderRequestScope, request }
    try {
      await request
    } finally {
      if (refreshInFlightRef.current?.request === request) refreshInFlightRef.current = null
    }
  }, [api, recorderRequestScope, sessionId, acceptRecordingSession])

  const loadStepThumbnails = async () => {
    if (stepThumbnailsLoading || typeof api.getRawBrowserRecording !== 'function') return
    const scope = { ...sessionScopeRef.current }
    const requestIsCurrent = () => (
      panelActiveRef.current
      && sessionScopeRef.current.sessionId === scope.sessionId
      && sessionScopeRef.current.recorderRequestScope === scope.recorderRequestScope
      && sessionScopeRef.current.generation === scope.generation
    )
    setStepThumbnailsLoading(true)
    try {
      const response = await api.getRawBrowserRecording(sessionId)
      if (!requestIsCurrent()) return
      const thumbnails = Object.fromEntries(
        (response.session.steps || [])
          .filter(step => Boolean(step.thumbnail))
          .map(step => [step.seq, step.thumbnail!]),
      )
      setStepThumbnails(thumbnails)
      const count = Object.keys(thumbnails).length
      showFeedback(count > 0
        ? `Loaded ${count} screenshot thumbnail${count === 1 ? '' : 's'}.`
        : 'No screenshot thumbnails are available for this recording.')
    } catch (error: unknown) {
      if (requestIsCurrent()) showFeedback(getErrorMessage(error, 'Unable to load screenshot thumbnails'), 'error')
    } finally {
      if (requestIsCurrent()) setStepThumbnailsLoading(false)
    }
  }

  const loadSuggestions = useCallback(async () => {
    const scope = { ...sessionScopeRef.current }
    try {
      const res = await api.suggestBrowserRecordingTransactions(sessionId)
      if (sessionScopeRef.current.sessionId !== scope.sessionId || sessionScopeRef.current.generation !== scope.generation) return
      setSuggestions(res.suggestions || [])
    } catch {
      /* suggestions are best-effort */
    }
  }, [api, sessionId])

  const previousSessionScopeKeyRef = useRef<string | null>(null)
  useLayoutEffect(() => {
    const sessionScopeKey = JSON.stringify([sessionId, recorderRequestScope])
    if (previousSessionScopeKeyRef.current === null) {
      previousSessionScopeKeyRef.current = sessionScopeKey
      void refresh()
      return
    }
    if (previousSessionScopeKeyRef.current === sessionScopeKey) {
      return
    }
    previousSessionScopeKeyRef.current = sessionScopeKey
    discardEpochRef.current += 1
    conversionActionScopeRef.current = null
    const previousProjectId = sessionProjectIdRef.current
    sessionProjectIdRef.current = undefined
    void discardSourceSecretSession(
      previewRef.current?.source_secret_session_id,
      previousProjectId,
      previewCredentialReviewRef.current,
    ).catch(() => {})
    void discardSourceSecretSession(
      salesforceDraftRef.current?.source_secret_session_id,
      previousProjectId,
      salesforceCredentialReviewRef.current,
    ).catch(() => {})
    if (feedbackTimerRef.current !== null) {
      window.clearTimeout(feedbackTimerRef.current)
      feedbackTimerRef.current = null
    }
    setSession(null)
    recordingFingerprintRef.current = ''
    setLoadError('')
    setHostLost(false)
    setScriptName('')
    seededScriptNameSessionIdRef.current = null
    setPreviewBaseName('')
    previewBaseNameRef.current = ''
    setEmptyConversionResult(false)
    setUnappliedParamPrompt(null)
    setPendingPostParamSaveTarget(null)
    previewParamReviewRefs.current.clear()
    setParamReviewGenerations({})
    setParamResetEpoch(c => c + 1)
    setSalesforceParamResetEpoch(c => c + 1)
    previewBatchSaveRef.current = null
    salesforceBatchSaveRef.current = null
    setPendingBridgeBatchSave(false)
    setPendingSalesforceBatchSave(false)
    outputReportsRef.current = {}
    updateSavedPreviewGeneration(null)
    updateSavedPreviewRecord(null)
    updateSavedScriptName(null)
    updateSavedSalesforceGeneration(null)
    updateSavedSalesforceRecord(null)
    advancePreviewReviewGeneration()
    advanceSalesforceReviewGeneration()
    publishPreview(null)
    publishSalesforceDraft(null)
    setHandedOffLane(null)
    setPreviewParamApplyingByOutput({})
    setSalesforceParameterizationApplying(false)
    handlePreviewPreparedSecretsChange(null)
    handlePreviewSecretDestStateChange({})
    previewConfiguredSecretsSeqRef.current = 0
    setPreviewConfiguredSecretsSeq(0)
    handleSalesforcePreparedSecretsChange(null)
    handleSalesforceSecretDestStateChange({})
    salesforceConfiguredSecretsSeqRef.current = 0
    setSalesforceConfiguredSecretsSeq(0)
    previewPreparedScriptsRef.current = null
    previewSaveBindingsRef.current = []
    previewScriptExpiriesRef.current = new Map()
    salesforcePreparedScriptsRef.current = null
    salesforceScriptExpiriesRef.current = new Map()
    previewRequestKeyRef.current = ''
    previewParameterizationSelectionsRef.current = new Map()
    setSavedScript(null)
    setSuggestions([])
    setReplaySessionId(null)
    setReplayAccepted(false)
    lastVerifyReportRef.current = null
    setLastVerifyReport(null)
    setOutputStartErrors({})
    setSaveFeedback(null)
    setSalesforceSaveFeedback(null)
    setStepSearch('')
    setStepSectionFilter('all')
    setShowAllSteps(false)
    setSelectedStepSeq(null)
    resetReviewTabs('steps')
    setStepThumbnails({})
    setStepThumbnailsLoading(false)
    setBusy(false)
    setFeedback('')
    setNavigateScheme(DEFAULT_HTTP_URL_SCHEME)
    setNavigateAddress('')
    setSplitAtTransactions(false)
    setAlsoCreateHTTP(false)
    setHTTPScriptLevel(recordingProfileHTTPScriptLevel || 'url')
    setParameterizeInputs(false)
    void refresh()
  }, [
    advancePreviewReviewGeneration,
    advanceSalesforceReviewGeneration,
    discardSourceSecretSession,
    handlePreviewPreparedSecretsChange,
    handlePreviewSecretDestStateChange,
    handleSalesforcePreparedSecretsChange,
    handleSalesforceSecretDestStateChange,
    publishPreview,
    publishSalesforceDraft,
    recorderRequestScope,
    recordingProfileHTTPScriptLevel,
    refresh,
    resetReviewTabs,
    sessionId,
    updateSavedPreviewGeneration,
    updateSavedPreviewRecord,
    updateSavedSalesforceGeneration,
    updateSavedSalesforceRecord,
    updateSavedScriptName,
  ])

  // A selected recording profile preselects its HTTP script level when the profile or session changes.
  const previousProfileLevelScopeRef = useRef<string>(
    JSON.stringify([recordingProfileHTTPScriptLevel ?? null, sessionId]),
  )
  useEffect(() => {
    const nextScope = JSON.stringify([recordingProfileHTTPScriptLevel ?? null, sessionId])
    if (previousProfileLevelScopeRef.current === nextScope) return
    previousProfileLevelScopeRef.current = nextScope
    setHTTPScriptLevel(recordingProfileHTTPScriptLevel || 'url')
  }, [recordingProfileHTTPScriptLevel, sessionId])

  const discardSourceSecretSessionRef = useRef(discardSourceSecretSession)
  discardSourceSecretSessionRef.current = discardSourceSecretSession
  const unmountCleanupRef = useRef<() => void>(() => {})
  unmountCleanupRef.current = () => {
    if (feedbackTimerRef.current !== null) {
      window.clearTimeout(feedbackTimerRef.current)
      feedbackTimerRef.current = null
    }
    void discardSourceSecretSessionRef.current(
      previewRef.current?.source_secret_session_id,
      sessionProjectIdRef.current,
      previewCredentialReviewRef.current,
    ).catch(() => {})
    void discardSourceSecretSessionRef.current(
      salesforceDraftRef.current?.source_secret_session_id,
      sessionProjectIdRef.current,
      salesforceCredentialReviewRef.current,
    ).catch(() => {})
  }
  useEffect(() => {
    const rootNode = panelRootRef.current
    const wasConnected = Boolean(rootNode?.isConnected)
    return () => {
      // React 18 Suspense detaches passive effects while keeping the DOM subtree connected offscreen;
      // only discard protected secret sessions on genuine unmount (or in detached test containers).
      if (wasConnected && rootNode?.isConnected) return
      unmountCleanupRef.current()
    }
  }, [])

  useEffect(() => {
    const now = Date.now()
    const nextExpiry = [
      Date.parse(preview?.import_draft_expires_at || ''),
      Date.parse(salesforceDraft?.import_draft_expires_at || ''),
    ]
      .filter(expiry => Number.isFinite(expiry) && expiry > now)
      .sort((left, right) => left - right)[0]
    if (nextExpiry === undefined) return
    const timeout = window.setTimeout(
      () => setImportDraftExpiryGeneration(current => current + 1),
      Math.min(nextExpiry - now + 10, 2_147_483_647),
    )
    return () => window.clearTimeout(timeout)
  }, [
    importDraftExpiryGeneration,
    preview?.import_draft_expires_at,
    salesforceDraft?.import_draft_expires_at,
  ])

  const live = !!session && LIVE_STATUSES.has(session.status) && !hostLost
  useEffect(() => {
    onSessionStateChange?.({
      sessionId,
      status: session?.status ?? null,
      loadError,
    })
  }, [loadError, onSessionStateChange, session?.status, sessionId])

  // The recorder broadcasts browser_recording_* WebSocket events; the panel
  // polls instead so the standalone popup needs no socket plumbing — the
  // 1.5s cadence keeps the live feed within the dashboard's 2s freshness bar.
  useEffect(() => {
    if (!live) return
    const interval = setInterval(refresh, 1500)
    return () => clearInterval(interval)
  }, [live, refresh])

  // A force-finish can cut the HAR short while the graceful stop is still
  // finishing it; the controller adopts that late HAR without a status change,
  // so keep checking for a bounded time after a forced finish without one.
  const awaitingLateHAR = !hostLost && !!session && session.status === 'stopped' && session.stop_reason === 'forced' &&
    session.capture_har && !session.har_available && session.har_finalization?.reason === 'force_stopped'
  useEffect(() => {
    if (!awaitingLateHAR) return
    const interval = setInterval(refresh, LATE_HAR_POLL_MS)
    const timeout = setTimeout(() => clearInterval(interval), LATE_HAR_POLL_WINDOW_MS)
    return () => { clearInterval(interval); clearTimeout(timeout) }
  }, [awaitingLateHAR, refresh])

  useEffect(() => {
    if (session && seededScriptNameSessionIdRef.current !== session.id) {
      seededScriptNameSessionIdRef.current = session.id
      setScriptName(current => current || session.name)
    }
    // Seed once per session load; clearing or editing the field later stays manual.
  }, [session])

  useEffect(() => {
    if (standalone && session) {
      document.title = `Recording — ${session.name}`
    }
  }, [standalone, session])

  // Refresh auto-transaction suggestions as navigations accumulate.
  const navigationCount = session?.navigation_count || 0
  useEffect(() => {
    if (navigationCount > 0) {
      loadSuggestions()
    }
  }, [navigationCount, loadSuggestions])

  const handleStop = async () => {
    setBusy(true)
    try {
      const res = await api.stopBrowserRecording(sessionId)
      if (!isCurrentSession()) return
      acceptRecordingSession(res.session)
      if (res.session.status === 'stopping') {
        showFeedback('Stop requested — finalizing browser and HAR capture')
      } else {
        showFeedback(`Recording stopped — ${res.session.step_count} steps captured`)
      }
    } catch (e: any) {
      reportRecordingError(e)
    } finally {
      if (isCurrentSession()) setBusy(false)
    }
  }

  const handleForceStop = async () => {
    setBusy(true)
    try {
      const res = await api.forceStopBrowserRecording(sessionId)
      if (!isCurrentSession()) return
      acceptRecordingSession(res.session)
      showFeedback(`Recording force-finished — ${res.session.step_count} captured steps preserved`)
    } catch (e: any) {
      reportRecordingError(e)
    } finally {
      if (isCurrentSession()) setBusy(false)
    }
  }

  const handlePauseResume = async () => {
    if (!session) return
    setBusy(true)
    try {
      const res = session.status === 'paused'
        ? await api.resumeBrowserRecording(sessionId)
        : await api.pauseBrowserRecording(sessionId)
      if (!isCurrentSession()) return
      acceptRecordingSession(res.session)
      showFeedback(res.session.status === 'paused'
        ? 'Recording paused — interactions and think time are not captured'
        : 'Recording resumed')
    } catch (e: any) {
      reportRecordingError(e)
    } finally {
      if (isCurrentSession()) setBusy(false)
    }
  }

  const handleFocus = async () => {
    try {
      await api.focusBrowserRecording(sessionId)
      if (!isCurrentSession()) return
      showFeedback('Recording browser brought to the front')
    } catch (e: any) {
      reportRecordingError(e)
    }
  }

  const handleNavigateAddressChange = (value: string) => {
    const normalized = normalizeHttpURLInput(value, navigateScheme)
    setNavigateScheme(normalized.scheme)
    setNavigateAddress(normalized.address)
  }

  const handleNavigate = async () => {
    const url = composeHttpURL(navigateScheme, navigateAddress)
    if (!url) {
      showFeedback('Enter an http(s) URL to navigate to', 'error')
      return
    }
    setBusy(true)
    try {
      const res = await api.navigateBrowserRecording(sessionId, url)
      if (!isCurrentSession()) return
      acceptRecordingSession(res.session)
      setNavigateAddress('')
      showFeedback(`Recording browser navigated to ${url}`)
    } catch (e: any) {
      reportRecordingError(e)
    } finally {
      if (isCurrentSession()) setBusy(false)
    }
  }

  const handleStartTransaction = async (name: string) => {
    try {
      const res = await api.startBrowserRecordingTransaction(sessionId, name)
      if (!isCurrentSession()) return false
      acceptRecordingSession(res.session)
      showFeedback(`Transaction "${name}" started`)
      return true
    } catch (e: any) {
      reportRecordingError(e)
      return false
    }
  }

  const handleEndTransaction = async (name: string) => {
    try {
      const res = await api.endBrowserRecordingTransaction(sessionId, name)
      if (!isCurrentSession()) return
      acceptRecordingSession(res.session)
      showFeedback(`Transaction "${res.marker.name || name}" ended`)
    } catch (e: any) {
      reportRecordingError(e)
    }
  }

  const handleAddNote = async (text: string) => {
    try {
      const res = await api.addBrowserRecordingNote(sessionId, text)
      if (!isCurrentSession()) return false
      acceptRecordingSession(res.session)
      showFeedback('Note added — it will attach to the next recorded action')
      return true
    } catch (e: any) {
      reportRecordingError(e)
      return false
    }
  }

  const convertOptions = () => ({
    split_at_transactions: splitAtTransactions,
    also_create_http_script: alsoCreateHTTP,
    // With a recording profile the chosen level is sent explicitly, since an
    // unset level takes the profile's.
    http_script_level: alsoCreateHTTP && (httpScriptLevel === 'html' || recordingProfileId) ? httpScriptLevel : undefined,
    parameterize: parameterizeInputs,
    recording_profile_id: alsoCreateHTTP ? recordingProfileId : undefined,
    http_version_mode: alsoCreateHTTP ? httpVersionMode : undefined,
  })

  const convertRequest = () => ({
    name: scriptName.trim() || undefined,
    ...convertOptions(),
  })

  const discardSupersededSourceSecretSession = async (
    previousSourceSecretSessionId: string | undefined,
    nextSourceSecretSessionId: string | undefined,
    projectId: string | undefined,
    credentialReview?: SecretBindingReviewHandle | null,
  ) => {
    if (
      !previousSourceSecretSessionId
      || previousSourceSecretSessionId === nextSourceSecretSessionId
    ) return
    try {
      await discardSourceSecretSession(
        previousSourceSecretSessionId,
        projectId,
        credentialReview,
      )
    } catch (error) {
      // Keep the currently displayed draft usable if retiring its predecessor
      // failed, and best-effort retire the replacement that will not be shown.
      try {
        await discardSourceSecretSession(nextSourceSecretSessionId, projectId)
      } catch {
        // Preserve the original failure; it identifies the lifecycle operation
        // the user can retry by running the preview again.
      }
      throw error
    }
  }

  const confirmReplaySaveRisk = async () => {
    if (!stopped) return true
    if (!lastVerifyReport) {
      return true
    }
    if (!lastVerifyReport.success) {
      return (await confirmAction('The latest replay verification found issues. Save this script anyway?')) !== false
    }
    return true
  }

  const fetchFreshPreviewConversion = async (): Promise<RecorderImportResult | null> => {
    const requestPayload = convertRequest()
    const requestKey = JSON.stringify(convertOptions())
    const baseNameAtPreview = scriptName.trim() || session?.name?.trim() || 'Recorded Browser Script'
    const previousSourceSecretSessionId = previewRef.current?.source_secret_session_id
    const projectId = session?.project_id
    const startActionEntry = conversionActionScopeRef.current
    const startDiscardEpoch = discardEpochRef.current
    const startGeneration = previewReviewGenerationRef.current
    const startFetchToken = ++previewFetchTokenRef.current
    const isPreviewRequestCurrent = () =>
      isCurrentSession()
      && conversionActionScopeRef.current === startActionEntry
      && discardEpochRef.current === startDiscardEpoch
      && previewReviewGenerationRef.current === startGeneration
      && previewFetchTokenRef.current === startFetchToken
    let result: RecorderImportResult
    try {
      result = await api.previewBrowserRecordingConversion(sessionId, requestPayload)
    } catch (error) {
      if (!isPreviewRequestCurrent()) return null
      throw error
    }
    if (!isPreviewRequestCurrent()) {
      await discardSourceSecretSession(result.source_secret_session_id, projectId).catch(() => {})
      return null
    }
    if (previousSourceSecretSessionId !== result.source_secret_session_id) {
      try {
        await discardSupersededSourceSecretSession(
          previousSourceSecretSessionId,
          result.source_secret_session_id,
          projectId,
          previewRef.current?.source_secret_session_id === previousSourceSecretSessionId
            ? previewCredentialReviewRef.current
            : null,
        )
      } catch (error) {
        if (!isPreviewRequestCurrent()) {
          await discardSourceSecretSession(result.source_secret_session_id, projectId).catch(() => {})
          return null
        }
        throw error
      }
      if (!isPreviewRequestCurrent()) {
        await discardSourceSecretSession(result.source_secret_session_id, projectId).catch(() => {})
        return null
      }
    }
    advancePreviewReviewGeneration()
    previewPreparedScriptsRef.current = null
    previewSaveBindingsRef.current = []
    previewScriptExpiriesRef.current = new Map()
    previewParameterizationSelectionsRef.current = new Map()
    setPreviewParamApplyingByOutput({})
    setParamReviewGenerations({})
    setParamResetEpoch(c => c + 1)
    previewBatchSaveRef.current = null
    setPendingBridgeBatchSave(false)
    handlePreviewPreparedSecretsChange(null)
    handlePreviewSecretDestStateChange({})
    previewConfiguredSecretsSeqRef.current = 0
    setPreviewConfiguredSecretsSeq(0)
    setEmptyConversionResult(false)
    previewBaseNameRef.current = baseNameAtPreview
    setPreviewBaseName(baseNameAtPreview)
    publishPreview(result)
    previewRequestKeyRef.current = requestKey
    notifyPreviewArrived()
    return result
  }

  const handlePreview = async () => {
    if (previewParameterizationApplying) return
    if (conversionActionScopeRef.current?.scope === renderedSessionScope) return
    const actionEntry = { scope: renderedSessionScope }
    conversionActionScopeRef.current = actionEntry
    setBusy(true)
    try {
      const result = await fetchFreshPreviewConversion()
      if (!result) return
      const suggestions = result.parameterization?.summary?.total ?? 0
      const scripts = importResultScripts(result)
      const actionCount = scripts.reduce((total, script) => total + (script.actions?.length || 0), 0)
      showFeedback(`Preview generated with ${actionCount} actions and ${suggestions} parameterization suggestions`)
    } catch (e: any) {
      reportRecordingError(e, 'Failed to generate recording preview')
    } finally {
      if (conversionActionScopeRef.current === actionEntry) {
        conversionActionScopeRef.current = null
        if (isCurrentSession()) setBusy(false)
      }
    }
  }

  async function applyBindingsToResult<T extends RecorderImportResult | SalesforceImportResult>(
    result: T,
    bindings: SecretBindingSelection[],
    publish: (next: T) => void,
    requestIsCurrent: () => boolean,
    // Where the draft was converted: the paired agent's preview must be
    // changed on the agent, a controller import on the controller.
    applySecretBindings: typeof api.applySecretBindings,
    onScriptApplied?: (scriptIndex: number, appliedBindings: SecretBindingSelection[]) => void,
    retainedScriptExpiries?: Map<number, string>,
  ): Promise<T> {
    let resolvedResult = result
    let scripts = importResultScripts(result)
    let anyScriptResolved = false
    for (let scriptIndex = 0; scriptIndex < scripts.length; scriptIndex += 1) {
      const script = scripts[scriptIndex]
      const requirements = secretBindingRequirementsForScript(
        resolvedResult.secret_binding_requirements,
        scriptIndex,
        script,
      )
      const requirementIDs = new Set(requirements.map(requirement => requirement.id))
      const scriptBindings = bindings.filter(binding => requirementIDs.has(binding.requirement_id))
      if (scriptBindings.length === 0) continue
      try {
        if (!requestIsCurrent()) throw new Error('The recording draft changed while credentials were being prepared. Review the current draft and try again.')
        if (!anyScriptResolved && importDraftHasExpired(resolvedResult)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
        const resolved = await applySecretBindings({
          script,
          script_index: scriptIndex,
          bindings: scriptBindings,
        })
        if (!requestIsCurrent()) throw new Error('The recording draft changed while credentials were being prepared. Review the current draft and try again.')
        scripts = scripts.map((entry, index) => index === scriptIndex ? resolved.script : entry)
        const expiryPatch = computeUpdatedDraftExpiry(
          resolvedResult,
          scripts,
          scriptIndex,
          resolved.import_draft_expires_at,
          retainedScriptExpiries,
        )
        resolvedResult = {
          ...resolvedResult,
          script: scripts[0],
          scripts,
          ...expiryPatch,
          secret_binding_requirements: replaceSecretBindingRequirementsForScript(
            resolvedResult.secret_binding_requirements,
            scriptIndex,
            script,
            resolved.secret_binding_requirements,
          ),
        }
        anyScriptResolved = true
        onScriptApplied?.(scriptIndex, scriptBindings)
      } catch (error: unknown) {
        if (!requestIsCurrent()) throw error
        const refreshed = refreshedSecretBindingRequirements(error)
        if (refreshed) {
          resolvedResult = {
            ...resolvedResult,
            secret_binding_requirements: replaceSecretBindingRequirementsForScript(
              resolvedResult.secret_binding_requirements,
              scriptIndex,
              script,
              refreshed,
            ),
          }
        }
        if (refreshed || anyScriptResolved) {
          publish(resolvedResult)
        }
        throw error
      }
    }
    if (!requestIsCurrent()) throw new Error('The recording draft changed while credentials were being prepared. Review the current draft and try again.')
    publish(resolvedResult)
    return resolvedResult
  }

  const handleApplyPreviewSecretBindings = async (bindings: SecretBindingSelection[]) => {
    const currentPreview = previewRef.current
    if (!currentPreview) return
    if (importDraftHasExpired(currentPreview)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
    const sourceGeneration = previewReviewGenerationRef.current
    const sourceSession = { ...sessionScopeRef.current }
    const requirementsByID = new Map(
      (currentPreview.secret_binding_requirements || []).map(requirement => [requirement.id, requirement]),
    )
    const upsertPreviewSaveBindings = (scriptIndex: number, appliedBindings: readonly SecretBindingSelection[]) => {
      if (!isCurrentSession() || appliedBindings.length === 0) return
      const merged = new Map<string, { requirement_id: string; secret_name: string; script_index: number }>()
      for (const existing of previewSaveBindingsRef.current) {
        const idx = existing.script_index ?? 0
        merged.set(`${idx}:${existing.requirement_id}`, {
          requirement_id: existing.requirement_id,
          secret_name: existing.secret_name,
          script_index: idx,
        })
      }
      for (const binding of appliedBindings) {
        const idx = binding.script_index
          ?? requirementsByID.get(binding.requirement_id)?.script_index
          ?? scriptIndex
        merged.set(`${idx}:${binding.requirement_id}`, {
          requirement_id: binding.requirement_id,
          secret_name: binding.secret_name,
          script_index: idx,
        })
      }
      previewSaveBindingsRef.current = [...merged.values()]
      invalidateVerification()
      updateSavedPreviewGeneration(null)
      updateSavedPreviewRecord(null)
    }
    const requestIsCurrent = () => previewReviewGenerationRef.current === sourceGeneration
      && sessionScopeRef.current.sessionId === sourceSession.sessionId
      && sessionScopeRef.current.generation === sourceSession.generation
    const resolved = await applyBindingsToResult(
      currentPreview,
      bindings,
      next => {
        if (isCurrentSession()) publishPreview(next)
      },
      requestIsCurrent,
      api.applyBrowserRecordingSecretBindings,
      upsertPreviewSaveBindings,
      previewScriptExpiriesRef.current,
    )
    if (!isCurrentSession()) return
    if (importDraftHasExpired(resolved)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
    invalidateVerification()
    updateSavedPreviewGeneration(null)
    updateSavedPreviewRecord(null)
    previewPreparedScriptsRef.current = importResultScripts(resolved)
  }

  const handlePreviewProjectSecretsConfigured = useCallback((names: readonly string[]) => {
    if (names.length > 0) {
      previewConfiguredSecretsSeqRef.current += 1
      setPreviewConfiguredSecretsSeq(previewConfiguredSecretsSeqRef.current)
      setPreviewConfiguredCredentialReviewIdentity(previewCredentialReviewIdentity)
    }
  }, [previewCredentialReviewIdentity])

  const handleApplyPreviewParameterization = (scriptIndex: number) => (
    parameterizedScript: ScriptDefinition,
    _diffs: unknown[],
    selectedIds: string[],
    importDraftExpiresAt?: string,
  ) => {
    const currentPreview = previewRef.current
    if (!currentPreview) return
    const scripts = importResultScripts(currentPreview)
    if (!scripts[scriptIndex]) return
    advancePreviewReviewGeneration()
    setParamReviewGenerations(prev => ({ ...prev, [scriptIndex]: (prev[scriptIndex] ?? 0) + 1 }))
    previewPreparedScriptsRef.current = null
    const selected = previewParameterizationSelectionsRef.current.get(scriptIndex) ?? new Set<string>()
    for (const id of selectedIds) selected.add(id)
    previewParameterizationSelectionsRef.current.set(scriptIndex, selected)
    const preservedName = scripts[scriptIndex].name
    const mergedParameterizedScript = parameterizedScript.name === preservedName
      ? parameterizedScript
      : { ...parameterizedScript, name: preservedName }
    const nextScripts = scripts.map((entry, index) => index === scriptIndex ? mergedParameterizedScript : entry)
    const expiryPatch = computeUpdatedDraftExpiry(
      currentPreview,
      nextScripts,
      scriptIndex,
      importDraftExpiresAt,
      previewScriptExpiriesRef.current,
    )
    const nextPreview: RecorderImportResult = {
      ...currentPreview,
      script: nextScripts[0],
      scripts: nextScripts,
      ...expiryPatch,
    }
    publishPreview(nextPreview)
    if (importDraftHasExpired(nextPreview)) {
      showFeedback(IMPORT_DRAFT_EXPIRED_MESSAGE, 'error')
    }
  }

  const preparePreviewScripts = async (
    result: RecorderImportResult,
    startDiscardEpoch = discardEpochRef.current,
    allowExpiredRetry = false,
  ): Promise<ScriptDefinition[] | null> => {
    if (!allowExpiredRetry && importDraftHasExpired(result)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
    if ((result.secret_binding_requirements?.length || 0) === 0) return importResultScripts(result)
    const fallbackSelectedCount = result.secret_binding_requirements?.filter(requirement => (
      requirementNeedsSecretBinding(requirement)
    )).length ?? 0
    const selectedBindingCount = activeSelectedSecretBindingCount(
      result.secret_binding_requirements,
      previewPreparedSecretsRef.current,
      previewSecretDestStateRef.current,
      fallbackSelectedCount,
    )
    if (allowExpiredRetry && selectedBindingCount === 0) {
      return importResultScripts(result)
    }
    if (importDraftHasExpired(result)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
    const sourceGeneration = previewReviewGenerationRef.current
    const sourceSession = { ...sessionScopeRef.current }
    previewPreparedScriptsRef.current = null
    const committed = await previewCredentialReviewRef.current?.commit()
    if (
      discardEpochRef.current !== startDiscardEpoch
      || previewReviewGenerationRef.current !== sourceGeneration
      || sessionScopeRef.current.sessionId !== sourceSession.sessionId
      || sessionScopeRef.current.generation !== sourceSession.generation
    ) {
      return null
    }
    const latestResult = previewRef.current ?? result
    if (!allowExpiredRetry && importDraftHasExpired(latestResult)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
    if (committed && selectedBindingCount === 0) {
      return importResultScripts(latestResult)
    }
    return committed ? previewPreparedScriptsRef.current : null
  }

  const getMatchingUncertainPreviewRetry = (result: RecorderImportResult): RetainedBatchSaveOperation | null => {
    if (!api.browserRecorderBridge) return null
    const retained = previewBatchSaveRef.current
    if (!retained || !retained.uncertain) return null
    const rawPreview = importResultScripts(result)
    if (rawPreview.length === 0) return null
    const currentEffectiveName = scriptName.trim() || session?.name?.trim() || 'Recorded Browser Script'
    const namedPreview = applyRecordingBaseScriptName(
      rawPreview,
      currentEffectiveName,
      previewBaseNameRef.current,
      session?.name || 'Recorded Browser Script',
    )
    const destinationFolderID = namedPreview[0]?.folder_id ?? folderId ?? null
    if (namedPreview.some(script => (script.folder_id ?? folderId ?? null) !== destinationFolderID)) {
      return null
    }
    const names = namedPreview.map(script => script.name)
    if (
      retained.generation === previewReviewGenerationRef.current
      && retained.projectId === session?.project_id
      && retained.folderId === destinationFolderID
      && retained.secretSignature === getPreviewSecretSignature()
      && retained.scriptNames.join('\0') === names.join('\0')
      && retained.attestedScripts?.length === namedPreview.length
    ) {
      return retained
    }
    return null
  }

  // Bridge-mode and Salesforce drafts cannot use the local recording-session
  // transaction, but they still use one remote create-only batch with a stable
  // receipt. This prevents duplicate/partial scripts when a 201 is lost.
  const saveScriptsAtomically = async (
    scripts: ScriptDefinition[],
    profile: 'browser_recorder' | 'salesforce',
    generation: number,
    secretSignature: string,
    assertCanPersist: () => void = () => {},
    isCurrentGeneration: () => boolean = () => true,
    attestedDraft?: {
      scriptNames?: string[]
      attestedScripts?: ScriptDefinition[]
      attestedExpiresAt?: string
    },
  ): Promise<{ scripts: StoredScript[]; warnings: string[] }> => {
    assertCanPersist()
    const destinationFolderID = scripts[0]?.folder_id ?? folderId ?? null
    if (scripts.some(script => (script.folder_id ?? folderId ?? null) !== destinationFolderID)) {
      throw new Error('Atomic save requires every generated script to use the same destination folder.')
    }
    const batchRef = profile === 'browser_recorder' ? previewBatchSaveRef : salesforceBatchSaveRef
    const setPendingBatchSave = profile === 'browser_recorder'
      ? setPendingBridgeBatchSave
      : setPendingSalesforceBatchSave
    const scriptNames = attestedDraft?.scriptNames ?? scripts.map(script => script.name)
    const retained = batchRef.current
    const reuseRetained = Boolean(
      retained
      && retained.generation === generation
      && retained.projectId === session?.project_id
      && retained.folderId === destinationFolderID
      && retained.secretSignature === secretSignature
      && retained.scriptNames.join('\0') === scriptNames.join('\0'),
    )
    const operationId = reuseRetained && retained
      ? retained.operationId
      : `browser-import-${createReplaySessionId()}`
    const operation: RetainedBatchSaveOperation = {
      generation,
      projectId: session?.project_id,
      folderId: destinationFolderID,
      secretSignature,
      scriptNames,
      operationId,
      uncertain: reuseRetained && retained ? retained.uncertain : false,
      scripts,
      ...(attestedDraft?.attestedScripts ? { attestedScripts: attestedDraft.attestedScripts } : {}),
      ...(attestedDraft?.attestedExpiresAt ? { attestedExpiresAt: attestedDraft.attestedExpiresAt } : {}),
    }
    batchRef.current = operation
    let response: Awaited<ReturnType<typeof api.commitGenericImportBatch>>
    try {
      response = await api.commitGenericImportBatch({
        scripts,
        folder_id: destinationFolderID,
        operation_id: operationId,
        source_profile: profile,
      })
    } catch (error) {
      if (!isCurrentGeneration()) {
        throw error
      }
      if (isDraftAttestationRejectedError(error)) {
        if (batchRef.current === operation) {
          batchRef.current = null
        }
        setPendingBatchSave(false)
        throw new Error('The controller rejected this expired or invalid draft. Run conversion again before saving.')
      }
      if (!operation.uncertain && isPreClaimValidationError(error)) {
        if (batchRef.current === operation) {
          batchRef.current = null
        }
        setPendingBatchSave(false)
        throw error
      }
      operation.uncertain = true
      setPendingBatchSave(true)
      throw error
    }
    if (response.count !== scripts.length || response.scripts.length !== scripts.length) {
      if (isCurrentGeneration()) {
        operation.uncertain = true
        setPendingBatchSave(true)
      }
      throw new Error('The atomic save did not return every script. Retry the same save to reconcile its result.')
    }
    if (batchRef.current === operation) {
      batchRef.current = null
    }
    if (isCurrentGeneration()) {
      setPendingBatchSave(false)
    }
    return {
      scripts: response.scripts.map((stored, index) => withFallbackPersistedScript(stored, scripts[index])),
      // Each dataset whose data pool link must be chosen again in this project.
      warnings: response.warnings || [],
    }
  }

  // Headed-browser drafts must be persisted through the server-side conversion
  // endpoint: createScript rejects a browser-recording session id outright
  // ("headed-browser drafts must be saved through the server-side browser
  // conversion endpoint") and the server transaction keeps split/dual-script
  // saves atomic. Credential choices are sent as opaque requirement bindings
  // and applied inside that transaction. Parameterization choices cross this
  // boundary only as suggestion IDs and are re-derived by the server.
  const saveThroughServerConversion = async (reviewedScripts: ScriptDefinition[]): Promise<StoredScript[]> => {
    const parameterizationSelections = [...previewParameterizationSelectionsRef.current.entries()]
      .sort(([left], [right]) => left - right)
      .map(([script_index, selected]) => ({
        script_index,
        selected_ids: [...selected].sort(),
      }))
      .filter(selection => selection.selected_ids.length > 0)
    const converted = await api.convertBrowserRecording(sessionId, {
      ...convertRequest(),
      folder_id: folderId ?? null,
      ...(previewSaveBindingsRef.current.length > 0
        ? { secret_bindings: previewSaveBindingsRef.current.map(binding => ({ ...binding })) }
        : {}),
      ...(parameterizationSelections.length > 0
        ? { parameterization_selections: parameterizationSelections }
        : {}),
      expected_script_count: reviewedScripts.length,
    })
    const stored = converted.scripts?.length
      ? converted.scripts
      : converted.script ? [converted.script] : []
    if (stored.length !== reviewedScripts.length) {
      throw new Error(
        `The server returned ${stored.length} persisted script(s), but ${reviewedScripts.length} reviewed script(s) were expected. Refresh the script library before retrying.`,
      )
    }
    return stored.map((entry, index) => withFallbackPersistedScript(entry, reviewedScripts[index]))
  }

  const persistPreviewResult = async (result: RecorderImportResult, hadCurrentPreview: boolean, startDiscardEpoch: number) => {
    const matchingUncertainRetry = hadCurrentPreview ? getMatchingUncertainPreviewRetry(result) : null
    const allowExpiredRetry = matchingUncertainRetry !== null
    if (!allowExpiredRetry && importDraftHasExpired(result)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
    const sourceGeneration = previewReviewGenerationRef.current
    const isCurrentPreviewGeneration = () =>
      isCurrentSession()
      && discardEpochRef.current === startDiscardEpoch
      && previewReviewGenerationRef.current === sourceGeneration
    if (!hadCurrentPreview && (result.secret_binding_requirements?.length || 0) > 0) {
      if (isCurrentPreviewGeneration()) {
        setSaveFeedback({ message: 'Credentials detected. Review the credential choices above, then save with the prefilled references.', type: 'success' })
      }
      return
    }
    const currentEffectiveName = scriptName.trim() || session?.name?.trim() || 'Recorded Browser Script'
    let persisted: StoredScript[]
    let warnings: string[] = []
    if (matchingUncertainRetry?.attestedScripts) {
      const saved = await saveScriptsAtomically(
        matchingUncertainRetry.attestedScripts,
        'browser_recorder',
        sourceGeneration,
        matchingUncertainRetry.secretSignature,
        () => {
          if (!isCurrentPreviewGeneration()) throw new Error('The recording draft changed while scripts were being saved.')
        },
        isCurrentPreviewGeneration,
        {
          scriptNames: matchingUncertainRetry.scriptNames,
          attestedScripts: matchingUncertainRetry.attestedScripts,
          attestedExpiresAt: matchingUncertainRetry.attestedExpiresAt,
        },
      )
      persisted = saved.scripts
      warnings = saved.warnings
    } else {
      const rawScripts = await preparePreviewScripts(result, startDiscardEpoch, allowExpiredRetry)
      if (!rawScripts) {
        if (isCurrentPreviewGeneration()) {
          setSaveFeedback({ message: 'Not saved: the credential review above needs attention. Resolve it, then save again.', type: 'error' })
        }
        return
      }
      if (!isCurrentPreviewGeneration()) return
      const latestPreview = previewRef.current ?? result
      if (importDraftHasExpired(latestPreview)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
      if (rawScripts.length === 0) throw new Error('Conversion produced no scripts to save')
      const scripts = applyRecordingBaseScriptName(
        rawScripts,
        currentEffectiveName,
        previewBaseNameRef.current,
        session?.name || 'Recorded Browser Script',
      )
      // Bridge recordings live on the local recording agent; the remote
      // controller cannot run the conversion for them, so their reviewed
      // scripts are created directly (without a source recording session id).
      if (api.browserRecorderBridge) {
        const destinationFolderID = scripts[0]?.folder_id ?? folderId ?? null
        if (scripts.some(script => (script.folder_id ?? folderId ?? null) !== destinationFolderID)) {
          throw new Error('Atomic save requires every generated script to use the same destination folder.')
        }
        const currentSecretSignature = getPreviewSecretSignature()
        const currentScriptNames = scripts.map(script => script.name)
        const retained = previewBatchSaveRef.current
        const canReuseAttested = Boolean(
          retained
          && retained.generation === sourceGeneration
          && retained.projectId === session?.project_id
          && retained.folderId === destinationFolderID
          && retained.secretSignature === currentSecretSignature
          && retained.scriptNames.join('\0') === currentScriptNames.join('\0')
          && retained.attestedScripts?.length === scripts.length
          && (retained.uncertain || !retained.attestedExpiresAt || !importDraftExpiryStatus(retained.attestedExpiresAt)?.expired),
        )
        let remoteScripts: ScriptDefinition[]
        let remoteExpiresAt: string | undefined
        if (canReuseAttested && retained?.attestedScripts) {
          remoteScripts = retained.attestedScripts
          remoteExpiresAt = retained.attestedExpiresAt
        } else {
          // The preview token belongs to the local recording agent. Transfer the
          // reviewed exact draft to a remote-owned one-shot attestation before
          // using the remote script-library API; otherwise the controller cannot
          // distinguish the imported credential from a forged client marker.
          const remoteDraft = await api.attestBridgedBrowserRecordingImport(
            scripts,
            session?.project_id,
          )
          if (!isCurrentPreviewGeneration()) {
            if (remoteDraft.source_secret_session_id && remoteDraft.source_secret_session_id !== latestPreview.source_secret_session_id) {
              void discardSourceSecretSession(remoteDraft.source_secret_session_id, session?.project_id).catch(() => {})
            }
            return
          }
          remoteScripts = importResultScripts(remoteDraft)
          remoteExpiresAt = remoteDraft.import_draft_expires_at
          if (remoteScripts.length !== scripts.length) {
            throw new Error('The remote controller did not attest every reviewed browser recording script')
          }
          if (importDraftHasExpired(remoteDraft)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
        }
        const saved = await saveScriptsAtomically(
          remoteScripts,
          'browser_recorder',
          sourceGeneration,
          currentSecretSignature,
          () => {
            if (!isCurrentPreviewGeneration()) throw new Error('The recording draft changed while scripts were being saved.')
            if (!canReuseAttested && importDraftHasExpired({ import_draft_expires_at: remoteExpiresAt })) {
              throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
            }
          },
          isCurrentPreviewGeneration,
          {
            scriptNames: currentScriptNames,
            attestedScripts: remoteScripts,
            attestedExpiresAt: remoteExpiresAt,
          },
        )
        persisted = saved.scripts
        warnings = saved.warnings
      } else {
        persisted = await saveThroughServerConversion(scripts)
      }
    }
    const latestSavedPreview = previewRef.current ?? result
    void discardSourceSecretSession(
      latestSavedPreview.source_secret_session_id,
      session?.project_id,
      previewRef.current?.source_secret_session_id === latestSavedPreview.source_secret_session_id
        ? previewCredentialReviewRef.current
        : null,
    ).catch(() => {
      // The durable save succeeded. Unmount/dismiss cleanup will retry any
      // transient protected-session retirement failure.
    })
    if (!isCurrentPreviewGeneration()) {
      // Persistence already succeeded. Publish the durable result to the
      // captured owner callback so a late panel/session/discard transition
      // cannot leave newly created scripts untracked or clobber a newer draft.
      onImported?.({ scripts: persisted, ...(warnings.length ? { warnings } : {}), stayInImportReview: true })
      return
    }
    const salesforceStillDirty = isSalesforceDraftDirtyNow()
    reviewUnsavedLiveRef.current = salesforceStillDirty
    if (!salesforceStillDirty) navigationGuardRunner.markClean('BrowserRecorderControlPanel')
    setSavedScript(persisted[0])
    updateSavedPreviewGeneration(sourceGeneration)
    updateSavedScriptName(currentEffectiveName)
    updateSavedPreviewRecord({
      generation: sourceGeneration,
      name: currentEffectiveName,
      secretSignature: null,
      scripts: persisted,
      warnings,
    })
    const keepInReview = salesforceStillDirty || navigationGuardRunner.hasDirtyGuard()
    onImported?.({
      scripts: persisted,
      ...(warnings.length ? { warnings } : {}),
      ...(keepInReview ? { stayInImportReview: true } : {}),
    })
    setSaveFeedback({
      message: (persisted.length === 1
        ? `Script "${persisted[0].name}" saved to the script library`
        : `Saved ${persisted.length} scripts to the script library`) + importWarningsText(warnings),
      type: 'success',
    })
  }

  const handleSave = async (options?: { skipUnappliedPrompt?: boolean }) => {
    if (conversionActionScopeRef.current?.scope === renderedSessionScope) return
    const currentPreview = previewRef.current
    const requestKey = JSON.stringify(convertOptions())
    const hadCurrentPreview = currentPreview !== null && previewRequestKeyRef.current === requestKey
    const previewRequiresCredSave = Boolean(
      hadCurrentPreview
      && currentPreview
      && credentialPreservingImportDraftRequiresSave(
        currentPreview,
        importResultScripts(currentPreview)[0],
        currentPreview.secret_binding_requirements,
      ),
    )
    const cachedPreview = savedPreviewRecordRef.current
    const savedCredPreviewNow = Boolean(
      hadCurrentPreview
      && cachedPreview
      && cachedPreview.generation === previewReviewGenerationRef.current
      && previewRequiresCredSave,
    )
    const initialUncertainRetry = hadCurrentPreview && currentPreview
      ? getMatchingUncertainPreviewRetry(currentPreview)
      : null
    if (
      !options?.skipUnappliedPrompt
      && hadCurrentPreview
      && !savedCredPreviewNow
      && !(initialUncertainRetry && importDraftHasExpired(currentPreview))
    ) {
      const modifiedHandles = [...previewParamReviewRefs.current.entries()]
        .sort(([left], [right]) => left - right)
        .map(([, handle]) => handle)
        .filter(handle => handle.userModified && handle.unappliedCount > 0)
      if (modifiedHandles.length > 0) {
        const clearsVerification = Object.values(outputReportsRef.current).some(r => r?.success && !r?.stopped)
          || Boolean(lastVerifyReport?.success && !lastVerifyReport?.stopped)
        setUnappliedParamPrompt({
          target: 'preview',
          count: modifiedHandles.reduce((sum, handle) => sum + handle.unappliedCount, 0),
          clearsVerification,
          applying: false,
          error: null,
        })
        return
      }
    }
    const currentEffectiveName = scriptName.trim() || session?.name?.trim() || 'Recorded Browser Script'
    const currentControllerLocked = savedScript !== null
      && savedPreviewGenerationRef.current !== null
      && savedPreviewGenerationRef.current === previewReviewGenerationRef.current
      && !api.browserRecorderBridge
    if (
      hadCurrentPreview
      && currentPreview
      && cachedPreview
      && cachedPreview.generation === previewReviewGenerationRef.current
      && (previewRequiresCredSave || currentControllerLocked || cachedPreview.name === currentEffectiveName)
      && (previewRequiresCredSave || cachedPreview.secretSignature === null || cachedPreview.secretSignature === getPreviewSecretSignature())
    ) {
      const salesforceStillDirty = isSalesforceDraftDirtyNow()
      reviewUnsavedLiveRef.current = salesforceStillDirty
      if (!salesforceStillDirty) navigationGuardRunner.markClean('BrowserRecorderControlPanel')
      const keepInReview = salesforceStillDirty || navigationGuardRunner.hasDirtyGuard()
      onImported?.({
        scripts: cachedPreview.scripts,
        ...(cachedPreview.warnings.length ? { warnings: cachedPreview.warnings } : {}),
        ...(keepInReview ? { stayInImportReview: true } : {}),
      })
      setSaveFeedback({
        message: (cachedPreview.scripts.length === 1
          ? `Script "${cachedPreview.scripts[0].name}" saved to the script library`
          : `Saved ${cachedPreview.scripts.length} scripts to the script library`) + importWarningsText(cachedPreview.warnings),
        type: 'success',
      })
      return
    }
    const actionEntry = { scope: renderedSessionScope }
    conversionActionScopeRef.current = actionEntry
    const startDiscardEpoch = discardEpochRef.current
    let enteredBusy = false
    let activeGeneration: number | null = null
    try {
      setSaveFeedback(null)
      if (!(await confirmReplaySaveRisk())) return
      if (!isCurrentSession() || discardEpochRef.current !== startDiscardEpoch) return
      const latestPreview = previewRef.current
      const latestKey = JSON.stringify(convertOptions())
      const latestHadCurrentPreview = latestPreview !== null && previewRequestKeyRef.current === latestKey
      const latestUncertainRetry = latestHadCurrentPreview && latestPreview
        ? getMatchingUncertainPreviewRetry(latestPreview)
        : null
      if (latestHadCurrentPreview && !latestUncertainRetry && importDraftHasExpired(latestPreview)) {
        showFeedback(IMPORT_DRAFT_EXPIRED_MESSAGE, 'error')
        return
      }
      enteredBusy = true
      setBusy(true)
      const result = latestHadCurrentPreview ? latestPreview : await fetchFreshPreviewConversion()
      if (!result || discardEpochRef.current !== startDiscardEpoch) return
      activeGeneration = previewReviewGenerationRef.current
      await persistPreviewResult(result, latestHadCurrentPreview, startDiscardEpoch)
    } catch (e: any) {
      if (
        isCurrentSession()
        && discardEpochRef.current === startDiscardEpoch
        && (activeGeneration === null || previewReviewGenerationRef.current === activeGeneration)
      ) {
        setSaveFeedback({ message: `Not saved: ${getErrorMessage(e, 'the save did not complete')}`, type: 'error' })
      }
    } finally {
      if (conversionActionScopeRef.current === actionEntry) {
        conversionActionScopeRef.current = null
        if (enteredBusy && isCurrentSession()) setBusy(false)
      }
    }
  }

  const handleSection = async (section: string) => {
    try {
      const res = await api.setBrowserRecordingSection(sessionId, section)
      if (!isCurrentSession()) return
      acceptRecordingSession(res.session)
    } catch (e: any) {
      if (isCurrentSession()) showFeedback(e.message, 'error')
    }
  }

  const handleTogglePick = async () => {
    if (!session) return
    try {
      const res = await api.setBrowserRecordingPickMode(sessionId, !session.picking)
      if (!isCurrentSession()) return
      acceptRecordingSession(res.session)
      showFeedback(res.session.picking
        ? 'Pick mode on — click an element in the recording browser to add a verification'
        : 'Pick mode off')
    } catch (e: any) {
      if (isCurrentSession()) showFeedback(e.message, 'error')
    }
  }

  const handleDeleteLastStep = async () => {
    try {
      const res = await api.deleteLastBrowserRecordingStep(sessionId)
      if (!isCurrentSession()) return
      acceptRecordingSession(res.session)
      showFeedback('Last step removed')
    } catch (e: any) {
      if (isCurrentSession()) showFeedback(e.message, 'error')
    }
  }

  const handleToggleStepExcluded = async (seq: number, excluded: boolean) => {
    const lockConversion = session?.status === 'stopped'
    if (lockConversion && conversionActionScopeRef.current?.scope === renderedSessionScope) return
    const actionEntry = { scope: renderedSessionScope }
    if (lockConversion) {
      conversionActionScopeRef.current = actionEntry
      setBusy(true)
    }
    try {
      const res = await api.updateBrowserRecordingStep(sessionId, seq, { excluded })
      if (!isCurrentSession()) return
      acceptRecordingSession(res.session)
    } catch (e: any) {
      reportRecordingError(e, 'Failed to update recording step')
    } finally {
      if (lockConversion && conversionActionScopeRef.current === actionEntry) {
        conversionActionScopeRef.current = null
        if (isCurrentSession()) setBusy(false)
      }
    }
  }

  const handleMarkStep = async (seq: number, kind: 'secret' | 'param') => {
    try {
      const res = await api.updateBrowserRecordingStep(sessionId, seq, kind === 'secret' ? { mark_secret: true } : { mark_param: true })
      if (!isCurrentSession()) return
      acceptRecordingSession(res.session)
      showFeedback(`Step #${seq} marked as ${kind === 'secret' ? 'a secret' : 'a data parameter'}`)
    } catch (e: any) {
      if (isCurrentSession()) showFeedback(e.message, 'error')
    }
  }

  const handleAcceptSuggestion = async (suggestion: BrowserRecorderTransactionSuggestion) => {
    try {
      const res = await api.startBrowserRecordingTransaction(sessionId, suggestion.name, suggestion.at_step_seq)
      if (!isCurrentSession()) return
      acceptRecordingSession(res.session)
      setSuggestions(prev => prev.filter(s => s.name !== suggestion.name || s.at_step_seq !== suggestion.at_step_seq))
      showFeedback(`Transaction "${suggestion.name}" started`)
    } catch (e: any) {
      if (isCurrentSession()) showFeedback(e.message, 'error')
    }
  }

  const startVerificationReplay = async (successMessage: string, scriptIndex = 0) => {
    if (verificationStartScopeRef.current === renderedSessionScope) return false
    const verificationScope = renderedSessionScope
    verificationStartScopeRef.current = verificationScope
    const revision = verificationRevisionRef.current
    const clientReplaySessionId = createReplaySessionId()
    verificationGenerationRef.current = verificationRevisionRef.current
    verificationOutputRef.current = scriptIndex
    lastVerifyReportRef.current = null
    setLastVerifyReport(null)
    setVerifyProgress(null)
    setReplayAccepted(false)
    setOutputStartErrors(previous => {
      const next = { ...previous }
      delete next[scriptIndex]
      return next
    })
    setReplaySessionId(clientReplaySessionId || null)
    try {
      const res = await api.verifyBrowserRecording(sessionId, clientReplaySessionId || undefined, {
        ...convertRequest(),
        secret_bindings: previewSaveBindingsRef.current,
        parameterization_selections: [...previewParameterizationSelectionsRef.current.entries()].map(([script_index, selected]) => ({ script_index, selected_ids: [...selected].sort() })),
        expected_script_count: preview ? importResultScripts(preview).length : undefined,
      }, scriptIndex, visibleVerifyOffered && verifyVisibleBrowser)
      if (!isCurrentSession()) return false
      rememberVerification(res.replay_session_id)
      if (verificationRevisionRef.current !== revision) return false
      setReplaySessionId(res.replay_session_id)
      setReplayAccepted(true)
      showFeedback(successMessage)
      return true
    } catch (e: any) {
      if (!isCurrentSession()) return false
      if (clientReplaySessionId && !isDefiniteReplayStartRejection(e)) {
        rememberVerification(clientReplaySessionId)
        if (verificationRevisionRef.current !== revision) return false
        setReplayAccepted(true)
        showFeedback('The replay start response was interrupted. Confirming the accepted replay session…')
        return true
      }
      setReplaySessionId(null)
      // Shown with the output it was for, not at the top of the panel.
      setOutputStartErrors(previous => ({
        ...previous,
        [scriptIndex]: { message: e.message || 'Failed to start replay verification', issues: replayBlockedIssues(e) },
      }))
      return false
    } finally {
      if (verificationStartScopeRef.current === verificationScope) {
        verificationStartScopeRef.current = null
      }
    }
  }

  const handleVerify = async () => {
    if (verificationStartScopeRef.current === renderedSessionScope) return
    setBusy(true)
    try {
      await startVerificationReplay('Verifying — replaying the recorded script')
    } finally {
      if (isCurrentSession()) setBusy(false)
    }
  }

  const handleReplayComplete = (sourceReplaySessionId: string, report: BrowserReplayReport | null) => {
    if (!isCurrentSession()) return
    if (replaySessionIdRef.current !== sourceReplaySessionId) return
    if (report?.replay_session_id && report.replay_session_id !== sourceReplaySessionId) return
    if (verificationGenerationRef.current !== verificationRevisionRef.current) return
    const verifiedOutput = verificationOutputRef.current
    lastVerifyReportRef.current = report
    setLastVerifyReport(report)
    const nextOutputReports = report
      ? { ...outputReportsRef.current, [verifiedOutput]: report }
      : outputReportsRef.current
    if (report) {
      outputReportsRef.current = nextOutputReports
      setOutputReports(nextOutputReports)
    }
    if (!report) {
      setReplaySessionId(null)
      showFeedback('Replay verification stopped before a final report was available', 'error')
      return
    }
    if (report.success) {
      const currentScripts = importResultScripts(previewRef.current)
      if (currentScripts.length > 1) {
        const verifiedCount = currentScripts.filter((_, index) => nextOutputReports[index]?.success && !nextOutputReports[index]?.stopped).length
        if (verifiedCount < currentScripts.length) {
          showFeedback(`Replay verification passed for output ${verifiedOutput + 1} (${verifiedCount} of ${currentScripts.length} outputs verified)`)
          return
        }
      }
      showFeedback('Replay verification passed')
    } else {
      showFeedback('Replay verification found issues to review', 'error')
    }
  }

  const handleApplyReplaySuggestion = async (suggestion: ReplayRepairSuggestion) => {
    if (suggestion.draft_patch_type !== 'promote_selector') {
      showFeedback(`Replay suggestion type "${suggestion.draft_patch_type || 'unknown'}" is not supported for recorded-session repair yet.`, 'error')
      return
    }
    const fields = suggestion.fields || {}
    const selector = typeof fields.selector === 'string' ? fields.selector.trim() : ''
    const seqRaw = fields.recorder_step_seq
    const seq = typeof seqRaw === 'number' ? seqRaw : Number(seqRaw)
    if (!selector || !Number.isFinite(seq)) {
      showFeedback('This replay suggestion is missing the original recorder step or selector', 'error')
      return
    }
    setBusy(true)
    try {
      const patched = await api.updateBrowserRecordingStep(sessionId, seq, { promote_selector: selector })
      if (!isCurrentSession()) return
      acceptRecordingSession(patched.session)
      invalidateVerification()
      previewRequestKeyRef.current = ''
      await startVerificationReplay(`Selector promoted for step #${seq}; verifying again`, verificationOutputRef.current)
    } catch (e: any) {
      if (isCurrentSession()) showFeedback(e.message || 'Failed to apply replay suggestion', 'error')
    } finally {
      if (isCurrentSession()) setBusy(false)
    }
  }

  const rawPreviewScripts = importResultScripts(preview)
  const previewScripts = useMemo(
    () => applyRecordingBaseScriptName(rawPreviewScripts, effectiveBrowserScriptName, previewBaseName, session?.name || 'Recorded Browser Script'),
    [effectiveBrowserScriptName, previewBaseName, rawPreviewScripts, session?.name],
  )
  const previewOutputNames = JSON.stringify(rawPreviewScripts.map(script => script.name))
  const previewParameterization = preview?.parameterization
  // Applying a suggestion replaces the script but keeps the same review.
  // Preserve the scoped parameterization identity so its applied state and
  // selected checkboxes survive that parent update (and save-time renames).
  const scopedPreviewParameterizations = useMemo(() => {
    if (!previewParameterization?.suggestions?.length) return []
    const names = JSON.parse(previewOutputNames) as string[]
    return names.map((name, scriptIndex) => ({
      ...previewParameterization,
      suggestions: previewParameterization.suggestions.filter(suggestion =>
        suggestion.script_name ? suggestion.script_name === name : scriptIndex === 0,
      ),
    }))
  }, [previewParameterization, previewOutputNames])
  const previewParameterizationPanels = rawPreviewScripts.flatMap((rawScript, scriptIndex) => {
    const parameterization = scopedPreviewParameterizations[scriptIndex]
    const script = previewScripts[scriptIndex] ?? rawScript
    return parameterization?.suggestions.length ? [{ rawScript, script, scriptIndex, parameterization }] : []
  })

  const handleOpenEditor = async () => {
    if (conversionActionScopeRef.current?.scope === renderedSessionScope) return
    const currentPreview = previewRef.current
    const currentPreviewScripts = importResultScripts(currentPreview)
    const requestKey = JSON.stringify(convertOptions())
    const hadCurrentPreview = currentPreview !== null && currentPreviewScripts.length > 0 && scriptStepCount(currentPreviewScripts[0]) > 0 && previewRequestKeyRef.current === requestKey
    if (hadCurrentPreview && currentPreview) {
      const script = currentPreviewScripts[0]
      const requiresCredSave = credentialPreservingImportDraftRequiresSave(
        currentPreview,
        script,
        currentPreview.secret_binding_requirements,
      )
      const currentEffectiveName = scriptName.trim() || session?.name?.trim() || 'Recorded Browser Script'
      const currentControllerLocked = savedScript !== null
        && savedPreviewGenerationRef.current !== null
        && savedPreviewGenerationRef.current === previewReviewGenerationRef.current
        && !api.browserRecorderBridge
      const cachedPreview = savedPreviewRecordRef.current
      if (
        cachedPreview
        && (Boolean(onImported) || requiresCredSave)
        && cachedPreview.generation === previewReviewGenerationRef.current
        && (requiresCredSave || currentControllerLocked || cachedPreview.name === currentEffectiveName)
        && (requiresCredSave || cachedPreview.secretSignature === null || cachedPreview.secretSignature === getPreviewSecretSignature())
      ) {
        if (!onImported) {
          showFeedback('Save this credential-preserving import before opening it in the Visual Editor.', 'error')
          return
        }
        const salesforceStillDirty = isSalesforceDraftDirtyNow()
        navigationGuardRunner.runGuarded(
          () => {
            const stillDirty = isSalesforceDraftDirtyNow()
            reviewUnsavedLiveRef.current = stillDirty
            if (!stillDirty) navigationGuardRunner.markClean('BrowserRecorderControlPanel')
            onImported({
              scripts: cachedPreview.scripts,
              ...(cachedPreview.warnings.length ? { warnings: cachedPreview.warnings } : {}),
            })
          },
          salesforceStillDirty ? [] : ['BrowserRecorderControlPanel'],
        )
        return
      }
      if (importDraftHasExpired(currentPreview)) {
        showFeedback(IMPORT_DRAFT_EXPIRED_MESSAGE, 'error')
        return
      }
      if (requiresCredSave) {
        if (!onImported) {
          showFeedback('Save this credential-preserving import before opening it in the Visual Editor.', 'error')
          return
        }
        await handleSave()
        return
      }
    }
    if (!hadCurrentPreview && !hasConvertibleSteps) {
      const currentSalesforceDraft = salesforceDraftRef.current
      const fallbackSalesforceScript = currentSalesforceDraft?.script || currentSalesforceDraft?.scripts?.[0] || null
      if (currentSalesforceDraft && fallbackSalesforceScript) {
        await handleOpenSalesforceDraft()
        return
      }
      if (savedScript?.script && scriptStepCount(savedScript.script) > 0) {
        const scriptToEdit = savedScript.script
        navigationGuardRunner.runGuarded(() => {
          onEdit?.(scriptToEdit)
        })
      }
      return
    }
    const actionEntry = { scope: renderedSessionScope }
    conversionActionScopeRef.current = actionEntry
    const startDiscardEpoch = discardEpochRef.current
    setBusy(true)
    setSaveFeedback(null)
    let activeGeneration: number | null = null
    try {
      const result = hadCurrentPreview ? currentPreview : await fetchFreshPreviewConversion()
      if (!result || discardEpochRef.current !== startDiscardEpoch) return
      const sourceGeneration = previewReviewGenerationRef.current
      activeGeneration = sourceGeneration
      const isCurrentPreviewGeneration = () =>
        isCurrentSession()
        && discardEpochRef.current === startDiscardEpoch
        && previewReviewGenerationRef.current === sourceGeneration
      if (importDraftHasExpired(result)) {
        if (isCurrentPreviewGeneration()) {
          setSaveFeedback({ message: `Not opened: ${IMPORT_DRAFT_EXPIRED_MESSAGE}`, type: 'error' })
        }
        return
      }
      const script = importResultScripts(result)[0]
      if (!script) {
        if (isCurrentPreviewGeneration()) {
          setSaveFeedback({ message: 'Not opened: conversion produced no script to edit.', type: 'error' })
        }
        return
      }
      if (scriptStepCount(script) === 0) {
        if (isCurrentPreviewGeneration()) {
          setEmptyConversionResult(true)
          setSaveFeedback({ message: 'This recording has no browser steps to convert. Start a new recording to capture steps.', type: 'error' })
        }
        return
      }
      if (!hadCurrentPreview && (result.secret_binding_requirements?.length || 0) > 0) {
        if (isCurrentPreviewGeneration()) {
          setSaveFeedback({
            message: credentialPreservingImportDraftRequiresSave(result, script, result.secret_binding_requirements)
              ? 'Credentials detected. Review the credential choices above, then save and open in the Visual Editor.'
              : 'Credentials detected. Review the credential choices above, then open in the Visual Editor.',
            type: 'success',
          })
        }
        return
      }
      if (credentialPreservingImportDraftRequiresSave(
        result,
        script,
        result.secret_binding_requirements,
      )) {
        if (!isCurrentPreviewGeneration()) return
        if (!onImported) {
          showFeedback('Save this credential-preserving import before opening it in the Visual Editor.', 'error')
          return
        }
        setSaveFeedback({
          message: 'This conversion preserves imported credentials. Select Save and open in Visual Editor to save it first.',
          type: 'success',
        })
        return
      }
      const rawScripts = await preparePreviewScripts(result, startDiscardEpoch)
      if (!isCurrentPreviewGeneration()) return
      const currentEffectiveName = scriptName.trim() || session?.name?.trim() || 'Recorded Browser Script'
      const scripts = rawScripts
        ? applyRecordingBaseScriptName(rawScripts, currentEffectiveName, previewBaseNameRef.current, session?.name || 'Recorded Browser Script')
        : null
      if (scripts?.[0]) {
        const scriptToOpen = scripts[0]
        const salesforceStillDirty = isSalesforceDraftDirtyNow()
        navigationGuardRunner.runGuarded(
          () => {
            const stillDirty = isSalesforceDraftDirtyNow() || scripts.length > 1
            reviewUnsavedLiveRef.current = stillDirty
            if (scripts.length === 1) {
              setHandedOffLane('preview')
            }
            if (!stillDirty) navigationGuardRunner.markClean('BrowserRecorderControlPanel')
            onEdit?.(scriptToOpen)
          },
          salesforceStillDirty ? [] : ['BrowserRecorderControlPanel'],
        )
      } else {
        setSaveFeedback({ message: 'Not opened: the credential review above needs attention. Resolve it, then try again.', type: 'error' })
      }
    } catch (e: unknown) {
      if (
        isCurrentSession()
        && discardEpochRef.current === startDiscardEpoch
        && (activeGeneration === null || previewReviewGenerationRef.current === activeGeneration)
      ) {
        setSaveFeedback({ message: `Not opened: ${getErrorMessage(e, 'the draft could not be prepared')}`, type: 'error' })
      }
    } finally {
      if (conversionActionScopeRef.current === actionEntry) {
        conversionActionScopeRef.current = null
        if (isCurrentSession()) setBusy(false)
      }
    }
  }

  const handleDownloadHAR = async () => {
    dismissFeedback()
    try {
      const safeName = safeRecordingFileName(session?.name)
      const filename = `${safeName || 'browser-recording'}.har`
      if (!api.browserRecorderBridge) {
        const nativeResourcePath = `/api/v1/browser-recorder/sessions/${encodeURIComponent(sessionId)}/export?format=har`
        const nativeOutcome = await saveApiResourceViaBridge(nativeResourcePath, filename)
        if (nativeOutcome === 'saved') {
          if (isCurrentSession()) showFeedback('Side-car HAR downloaded')
          return
        }
        if (nativeOutcome === 'cancelled') return
        if (!isDesktopSurface() && hasDesktopApiCapability()) {
          await startDesktopBrowserDownload(nativeResourcePath, filename)
          if (isCurrentSession()) showFeedback('Side-car HAR download request opened; any server error will appear in the browser.')
          return
        }
      }
      const res = await api.exportBrowserRecording(sessionId, 'har')
      if (!isCurrentSession()) return
      if (!res.ok) {
        const payload = await res.json().catch(() => ({ error: 'Failed to export HAR' }))
        throw new Error(payload.error || 'Failed to export HAR')
      }
      const blob = await res.blob()
      if (!isCurrentSession()) return
      const outcome = await downloadBlob(blob, filename)
      if (outcome === 'cancelled' || !isCurrentSession()) return
      showFeedback('Side-car HAR downloaded')
    } catch (e: any) {
      if (isCurrentSession()) showFeedback(e.message, 'error')
    }
  }

  const handleReviewSalesforceHTTP = async () => {
    if (!session) return
    if (previewParameterizationApplying || salesforceParameterizationApplying) return
    if (conversionActionScopeRef.current?.scope === renderedSessionScope) return
    const actionEntry = { scope: renderedSessionScope }
    conversionActionScopeRef.current = actionEntry
    const previousSourceSecretSessionId = salesforceDraftRef.current?.source_secret_session_id
    const projectId = session.project_id
    const startDiscardEpoch = discardEpochRef.current
    const startGeneration = salesforceReviewGenerationRef.current
    const startFetchToken = ++salesforceFetchTokenRef.current
    const isSalesforceRequestCurrent = () =>
      isCurrentSession()
      && conversionActionScopeRef.current === actionEntry
      && discardEpochRef.current === startDiscardEpoch
      && salesforceReviewGenerationRef.current === startGeneration
      && salesforceFetchTokenRef.current === startFetchToken
    setBusy(true)
    try {
      const res = await api.exportBrowserRecording(sessionId, 'har')
      if (!isSalesforceRequestCurrent()) return
      if (!res.ok) {
        const payload = await res.json().catch(() => ({ error: 'Failed to export HAR' }))
        if (!isSalesforceRequestCurrent()) return
        throw new Error(payload.error || 'Failed to export HAR')
      }
      const blob = await res.blob()
      if (!isSalesforceRequestCurrent()) return
      const file = new File([blob], `${safeRecordingFileName(session.name)}.har`, { type: blob.type || 'application/json' })
      const result = await api.importSalesforce(file, {
        name: scriptName || `${session.name} Salesforce HTTP`,
        project_id: session.project_id,
      })
      if (!isSalesforceRequestCurrent()) {
        await discardSourceSecretSession(result.source_secret_session_id, projectId).catch(() => {})
        return
      }
      if (previousSourceSecretSessionId !== result.source_secret_session_id) {
        try {
          await discardSupersededSourceSecretSession(
            previousSourceSecretSessionId,
            result.source_secret_session_id,
            projectId,
            salesforceDraftRef.current?.source_secret_session_id === previousSourceSecretSessionId
              ? salesforceCredentialReviewRef.current
              : null,
          )
        } catch (error) {
          if (!isSalesforceRequestCurrent()) {
            await discardSourceSecretSession(result.source_secret_session_id, projectId).catch(() => {})
            return
          }
          throw error
        }
        if (!isSalesforceRequestCurrent()) {
          await discardSourceSecretSession(result.source_secret_session_id, projectId).catch(() => {})
          return
        }
      }
      advanceSalesforceReviewGeneration()
      salesforcePreparedScriptsRef.current = null
      salesforceScriptExpiriesRef.current = new Map()
      salesforceBatchSaveRef.current = null
      setPendingSalesforceBatchSave(false)
      setSalesforceParameterizationApplying(false)
      setSalesforceParamResetEpoch(c => c + 1)
      handleSalesforcePreparedSecretsChange(null)
      handleSalesforceSecretDestStateChange({})
      salesforceConfiguredSecretsSeqRef.current = 0
      setSalesforceConfiguredSecretsSeq(0)
      publishSalesforceDraft(result)
      notifySalesforceArrived()
      const script = result.script || result.scripts?.[0]
      showFeedback(`Salesforce HTTP draft ready with ${script?.actions?.length || 0} actions`)
    } catch (e: any) {
      if (isSalesforceRequestCurrent()) showFeedback(e.message, 'error')
    } finally {
      if (conversionActionScopeRef.current === actionEntry) {
        conversionActionScopeRef.current = null
        if (isCurrentSession()) setBusy(false)
      }
    }
  }

  const handleApplySalesforceSecretBindings = async (bindings: SecretBindingSelection[]) => {
    const currentDraft = salesforceDraftRef.current
    if (!currentDraft) return
    if (importDraftHasExpired(currentDraft)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
    const sourceGeneration = salesforceReviewGenerationRef.current
    const sourceSession = { ...sessionScopeRef.current }
    const requestIsCurrent = () => salesforceReviewGenerationRef.current === sourceGeneration
      && sessionScopeRef.current.sessionId === sourceSession.sessionId
      && sessionScopeRef.current.generation === sourceSession.generation
    const resolved = await applyBindingsToResult(
      currentDraft,
      bindings,
      next => {
        if (isCurrentSession()) publishSalesforceDraft(next)
      },
      requestIsCurrent,
      api.applySecretBindings,
      (_scriptIndex, appliedBindings) => {
        if (!isCurrentSession() || appliedBindings.length === 0) return
        updateSavedSalesforceGeneration(null)
        updateSavedSalesforceRecord(null)
      },
      salesforceScriptExpiriesRef.current,
    )
    if (!isCurrentSession()) return
    if (importDraftHasExpired(resolved)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
    updateSavedSalesforceGeneration(null)
    updateSavedSalesforceRecord(null)
    salesforcePreparedScriptsRef.current = importResultScripts(resolved)
  }

  const handleSalesforceProjectSecretsConfigured = useCallback((names: readonly string[]) => {
    if (names.length > 0) {
      salesforceConfiguredSecretsSeqRef.current += 1
      setSalesforceConfiguredSecretsSeq(salesforceConfiguredSecretsSeqRef.current)
      setSalesforceConfiguredCredentialReviewIdentity(salesforceCredentialReviewIdentity)
    }
  }, [salesforceCredentialReviewIdentity])

  const handleApplySalesforceParameterization = (
    parameterizedScript: ScriptDefinition,
    _diffs: unknown[],
    _selectedIds: string[],
    importDraftExpiresAt?: string,
  ) => {
    const currentDraft = salesforceDraftRef.current
    if (!currentDraft) return
    advanceSalesforceReviewGeneration()
    salesforcePreparedScriptsRef.current = null
    const nextScripts = currentDraft.scripts?.length
      ? currentDraft.scripts.map((entry, index) => index === 0 ? parameterizedScript : entry)
      : [parameterizedScript]
    const expiryPatch = computeUpdatedDraftExpiry(
      currentDraft,
      nextScripts,
      0,
      importDraftExpiresAt,
      salesforceScriptExpiriesRef.current,
    )
    const nextDraft: SalesforceImportResult = {
      ...currentDraft,
      script: parameterizedScript,
      scripts: nextScripts,
      ...expiryPatch,
    }
    publishSalesforceDraft(nextDraft)
    if (importDraftHasExpired(nextDraft)) {
      showFeedback(IMPORT_DRAFT_EXPIRED_MESSAGE, 'error')
    }
  }

  const prepareSalesforceScripts = async (
    draft = salesforceDraftRef.current,
    startDiscardEpoch = discardEpochRef.current,
    allowExpiredRetry = false,
  ): Promise<ScriptDefinition[] | null> => {
    if (!draft) return null
    if (!allowExpiredRetry && importDraftHasExpired(draft)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
    if ((draft.secret_binding_requirements?.length || 0) === 0) return importResultScripts(draft)
    const fallbackSelectedCount = draft.secret_binding_requirements?.filter(requirement => (
      requirementNeedsSecretBinding(requirement)
    )).length ?? 0
    const selectedBindingCount = activeSelectedSecretBindingCount(
      draft.secret_binding_requirements,
      salesforcePreparedSecretsRef.current,
      salesforceSecretDestStateRef.current,
      fallbackSelectedCount,
    )
    if (allowExpiredRetry && selectedBindingCount === 0) {
      return importResultScripts(draft)
    }
    if (importDraftHasExpired(draft)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
    const sourceGeneration = salesforceReviewGenerationRef.current
    const sourceSession = { ...sessionScopeRef.current }
    salesforcePreparedScriptsRef.current = null
    const committed = await salesforceCredentialReviewRef.current?.commit()
    if (
      discardEpochRef.current !== startDiscardEpoch
      || salesforceReviewGenerationRef.current !== sourceGeneration
      || sessionScopeRef.current.sessionId !== sourceSession.sessionId
      || sessionScopeRef.current.generation !== sourceSession.generation
    ) {
      return null
    }
    const latestDraft = salesforceDraftRef.current ?? draft
    if (!allowExpiredRetry && importDraftHasExpired(latestDraft)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
    if (committed && selectedBindingCount === 0) {
      return importResultScripts(latestDraft)
    }
    return committed ? salesforcePreparedScriptsRef.current : null
  }

  const getMatchingUncertainSalesforceRetry = (draft: SalesforceImportResult | null | undefined): RetainedBatchSaveOperation | null => {
    if (!draft) return null
    const retained = salesforceBatchSaveRef.current
    if (!retained || !retained.uncertain) return null
    const draftScripts = importResultScripts(draft)
    if (draftScripts.length === 0) return null
    const destinationFolderID = draftScripts[0]?.folder_id ?? folderId ?? null
    if (draftScripts.some(script => (script.folder_id ?? folderId ?? null) !== destinationFolderID)) {
      return null
    }
    const names = draftScripts.map(script => script.name)
    if (
      retained.generation === salesforceReviewGenerationRef.current
      && retained.projectId === session?.project_id
      && retained.folderId === destinationFolderID
      && retained.secretSignature === getSalesforceSecretSignature()
      && retained.scriptNames.join('\0') === names.join('\0')
      && retained.scripts?.length === draftScripts.length
    ) {
      return retained
    }
    return null
  }

  const handleSaveSalesforceDraft = async (options?: { skipUnappliedPrompt?: boolean }) => {
    if (conversionActionScopeRef.current?.scope === renderedSessionScope) return
    const currentSalesforceDraft = salesforceDraftRef.current
    if (!currentSalesforceDraft) return
    const salesforceScriptCandidate = currentSalesforceDraft.script || currentSalesforceDraft.scripts?.[0]
    const salesforceRequiresCredSave = credentialPreservingImportDraftRequiresSave(
      currentSalesforceDraft,
      salesforceScriptCandidate,
      currentSalesforceDraft.secret_binding_requirements,
    )
    const cachedSalesforce = savedSalesforceRecordRef.current
    const savedCredSalesforceNow = Boolean(
      cachedSalesforce
      && cachedSalesforce.generation === salesforceReviewGenerationRef.current
      && salesforceRequiresCredSave,
    )
    const initialUncertainSalesforce = getMatchingUncertainSalesforceRetry(currentSalesforceDraft)
    const salesforceParamHandle = salesforceParamReviewRef.current
    if (
      !options?.skipUnappliedPrompt
      && !savedCredSalesforceNow
      && !(initialUncertainSalesforce && importDraftHasExpired(currentSalesforceDraft))
      && salesforceParamHandle
      && salesforceParamHandle.userModified
      && salesforceParamHandle.unappliedCount > 0
    ) {
      setUnappliedParamPrompt({
        target: 'salesforce',
        count: salesforceParamHandle.unappliedCount,
        clearsVerification: false,
        applying: false,
        error: null,
      })
      return
    }
    if (
      cachedSalesforce
      && cachedSalesforce.generation === salesforceReviewGenerationRef.current
      && (salesforceRequiresCredSave || cachedSalesforce.secretSignature === null || cachedSalesforce.secretSignature === getSalesforceSecretSignature())
    ) {
      const previewStillDirty = isPreviewDraftDirtyNow()
      reviewUnsavedLiveRef.current = previewStillDirty
      if (!previewStillDirty) navigationGuardRunner.markClean('BrowserRecorderControlPanel')
      const keepInReview = previewStillDirty || navigationGuardRunner.hasDirtyGuard()
      onImported?.({
        scripts: cachedSalesforce.scripts,
        ...(cachedSalesforce.warnings.length ? { warnings: cachedSalesforce.warnings } : {}),
        ...(keepInReview ? { stayInImportReview: true } : {}),
      })
      setSalesforceSaveFeedback({
        message: `Saved ${cachedSalesforce.scripts.length === 1 ? `Salesforce HTTP script "${cachedSalesforce.scripts[0].name}"` : `${cachedSalesforce.scripts.length} Salesforce HTTP scripts`} to the script library${importWarningsText(cachedSalesforce.warnings)}`,
        type: 'success',
      })
      return
    }
    if (!initialUncertainSalesforce && importDraftHasExpired(currentSalesforceDraft)) {
      showFeedback(IMPORT_DRAFT_EXPIRED_MESSAGE, 'error')
      return
    }
    const actionEntry = { scope: renderedSessionScope }
    conversionActionScopeRef.current = actionEntry
    const startDiscardEpoch = discardEpochRef.current
    setBusy(true)
    setSalesforceSaveFeedback(null)
    const sourceGeneration = salesforceReviewGenerationRef.current
    const isCurrentSalesforceGeneration = () =>
      isCurrentSession()
      && discardEpochRef.current === startDiscardEpoch
      && salesforceReviewGenerationRef.current === sourceGeneration
    try {
      const matchingUncertain = getMatchingUncertainSalesforceRetry(currentSalesforceDraft)
      const allowExpiredRetry = matchingUncertain !== null
      let scripts: ScriptDefinition[] | null
      let signatureForBatch: string
      if (matchingUncertain?.scripts) {
        scripts = matchingUncertain.scripts
        signatureForBatch = matchingUncertain.secretSignature
      } else {
        scripts = await prepareSalesforceScripts(currentSalesforceDraft, startDiscardEpoch, allowExpiredRetry)
        if (!scripts?.length) {
          if (isCurrentSalesforceGeneration()) {
            setSalesforceSaveFeedback({ message: 'Not saved: the Salesforce credential review above needs attention. Resolve it, then save again.', type: 'error' })
          }
          return
        }
        if (!isCurrentSalesforceGeneration()) return
        const latestSalesforceDraft = salesforceDraftRef.current ?? currentSalesforceDraft
        if (!allowExpiredRetry && importDraftHasExpired(latestSalesforceDraft)) throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
        signatureForBatch = getSalesforceSecretSignature()
      }
      const { scripts: persisted, warnings } = await saveScriptsAtomically(
        scripts,
        'salesforce',
        sourceGeneration,
        signatureForBatch,
        () => {
          if (!isCurrentSalesforceGeneration()) throw new Error('The Salesforce draft changed while scripts were being saved.')
          if (!allowExpiredRetry && importDraftHasExpired(salesforceDraftRef.current ?? currentSalesforceDraft)) {
            throw new Error(IMPORT_DRAFT_EXPIRED_MESSAGE)
          }
        },
        isCurrentSalesforceGeneration,
      )
      const latestSavedSalesforce = salesforceDraftRef.current ?? currentSalesforceDraft
      void discardSourceSecretSession(
        latestSavedSalesforce.source_secret_session_id,
        session?.project_id,
        salesforceDraftRef.current?.source_secret_session_id === latestSavedSalesforce.source_secret_session_id
          ? salesforceCredentialReviewRef.current
          : null,
      ).catch(() => {
        // The durable save succeeded. Unmount/dismiss cleanup will retry.
      })
      if (!isCurrentSalesforceGeneration()) {
        onImported?.({ scripts: persisted, ...(warnings.length ? { warnings } : {}), stayInImportReview: true })
        return
      }
      const previewStillDirty = isPreviewDraftDirtyNow()
      reviewUnsavedLiveRef.current = previewStillDirty
      if (!previewStillDirty) navigationGuardRunner.markClean('BrowserRecorderControlPanel')
      setSavedScript(persisted[0])
      updateSavedSalesforceGeneration(sourceGeneration)
      updateSavedSalesforceRecord({
        generation: sourceGeneration,
        secretSignature: null,
        scripts: persisted,
        warnings,
      })
      const keepInReview = previewStillDirty || navigationGuardRunner.hasDirtyGuard()
      onImported?.({
        scripts: persisted,
        ...(warnings.length ? { warnings } : {}),
        ...(keepInReview ? { stayInImportReview: true } : {}),
      })
      setSalesforceSaveFeedback({
        message: `Saved ${persisted.length === 1 ? `Salesforce HTTP script "${persisted[0].name}"` : `${persisted.length} Salesforce HTTP scripts`} to the script library${importWarningsText(warnings)}`,
        type: 'success',
      })
    } catch (e: unknown) {
      if (isCurrentSalesforceGeneration()) {
        setSalesforceSaveFeedback({ message: `Not saved: ${getErrorMessage(e, 'the save did not complete')}`, type: 'error' })
      }
    } finally {
      if (conversionActionScopeRef.current === actionEntry) {
        conversionActionScopeRef.current = null
        if (isCurrentSession()) setBusy(false)
      }
    }
  }

  useEffect(() => {
    if (!pendingPostParamSaveTarget) return
    const { target, discardEpoch } = pendingPostParamSaveTarget
    setPendingPostParamSaveTarget(null)
    if (!isCurrentSession() || discardEpochRef.current !== discardEpoch) return
    if (target === 'preview') {
      void handleSave({ skipUnappliedPrompt: true })
    } else {
      void handleSaveSalesforceDraft({ skipUnappliedPrompt: true })
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pendingPostParamSaveTarget])

  const handleConfirmApplyUnappliedParam = async () => {
    if (!unappliedParamPrompt || unappliedParamPrompt.applying) return
    const { target, clearsVerification, verificationWasCleared = false } = unappliedParamPrompt
    const startScope = renderedSessionScope
    const startDiscardEpoch = discardEpochRef.current
    const requestIsCurrent = () =>
      panelActiveRef.current
      && sessionScopeRef.current === startScope
      && discardEpochRef.current === startDiscardEpoch
    setUnappliedParamPrompt(prev => prev ? { ...prev, applying: true, error: null } : null)
    if (target === 'preview') {
      const modifiedEntries = [...previewParamReviewRefs.current.entries()]
        .sort(([left], [right]) => left - right)
        .filter(([, handle]) => handle.userModified && handle.unappliedCount > 0)
      const appliedOutputIndices = new Set<number>()
      for (const [outputIndex, handle] of modifiedEntries) {
        const appliedOk = await handle.applySelected()
        if (!requestIsCurrent()) return
        if (!appliedOk) {
          const remainingCount = [...previewParamReviewRefs.current.entries()]
            .filter(([idx, h]) => !appliedOutputIndices.has(idx) && h.userModified && h.unappliedCount > 0)
            .reduce((sum, [, h]) => sum + h.unappliedCount, 0)
          const stillClearsVerification = Object.values(outputReportsRef.current).some(r => r?.success && !r?.stopped)
            || Boolean(lastVerifyReportRef.current?.success && !lastVerifyReportRef.current?.stopped)
          const invalidatedVerification = verificationWasCleared || (clearsVerification && appliedOutputIndices.size > 0)
          setUnappliedParamPrompt(prev => prev ? {
            ...prev,
            count: remainingCount > 0 ? remainingCount : prev.count,
            clearsVerification: stillClearsVerification,
            verificationWasCleared: invalidatedVerification,
            applying: false,
            error: 'Selected parameterization changes could not be applied. Review the parameterization panel above and try again.',
          } : null)
          return
        }
        appliedOutputIndices.add(outputIndex)
      }
      if (!requestIsCurrent()) return
      const shouldStopForVerification = clearsVerification || verificationWasCleared
      setUnappliedParamPrompt(null)
      if (shouldStopForVerification) {
        setSaveFeedback({
          message: 'Selected parameterization changes applied. Replay verification was cleared because the script changed — verify again or select Save unverified draft.',
          type: 'success',
        })
      } else {
        setPendingPostParamSaveTarget({ target: 'preview', discardEpoch: startDiscardEpoch })
      }
      return
    }
    const salesforceHandle = salesforceParamReviewRef.current
    if (salesforceHandle && salesforceHandle.userModified && salesforceHandle.unappliedCount > 0) {
      const appliedOk = await salesforceHandle.applySelected()
      if (!requestIsCurrent()) return
      if (!appliedOk) {
        const remainingCount = salesforceHandle.userModified && salesforceHandle.unappliedCount > 0
          ? salesforceHandle.unappliedCount
          : 0
        setUnappliedParamPrompt(prev => prev ? {
          ...prev,
          count: remainingCount > 0 ? remainingCount : prev.count,
          applying: false,
          error: 'Selected parameterization changes could not be applied. Review the parameterization panel above and try again.',
        } : null)
        return
      }
    }
    if (!requestIsCurrent()) return
    setUnappliedParamPrompt(null)
    setPendingPostParamSaveTarget({ target: 'salesforce', discardEpoch: startDiscardEpoch })
  }

  const handleSaveWithoutApplyingParam = () => {
    if (!unappliedParamPrompt || unappliedParamPrompt.applying) return
    const { target } = unappliedParamPrompt
    setUnappliedParamPrompt(null)
    if (target === 'preview') {
      void handleSave({ skipUnappliedPrompt: true })
    } else {
      void handleSaveSalesforceDraft({ skipUnappliedPrompt: true })
    }
  }

  const handleOpenSalesforceDraft = async () => {
    if (conversionActionScopeRef.current?.scope === renderedSessionScope) return
    const currentSalesforceDraft = salesforceDraftRef.current
    if (!currentSalesforceDraft) return
    const script = currentSalesforceDraft.script || currentSalesforceDraft.scripts?.[0]
    const requiresCredSave = credentialPreservingImportDraftRequiresSave(
      currentSalesforceDraft,
      script,
      currentSalesforceDraft.secret_binding_requirements,
    )
    const cachedSalesforce = savedSalesforceRecordRef.current
    if (
      cachedSalesforce
      && (Boolean(onImported) || requiresCredSave)
      && cachedSalesforce.generation === salesforceReviewGenerationRef.current
      && (requiresCredSave || cachedSalesforce.secretSignature === null || cachedSalesforce.secretSignature === getSalesforceSecretSignature())
    ) {
      if (!onImported) {
        showFeedback('Save this credential-preserving import before opening it in the Visual Editor.', 'error')
        return
      }
      const previewStillDirty = isPreviewDraftDirtyNow()
      navigationGuardRunner.runGuarded(
        () => {
          const stillDirty = isPreviewDraftDirtyNow()
          reviewUnsavedLiveRef.current = stillDirty
          if (!stillDirty) navigationGuardRunner.markClean('BrowserRecorderControlPanel')
          onImported({
            scripts: cachedSalesforce.scripts,
            ...(cachedSalesforce.warnings.length ? { warnings: cachedSalesforce.warnings } : {}),
          })
        },
        previewStillDirty ? [] : ['BrowserRecorderControlPanel'],
      )
      return
    }
    if (importDraftHasExpired(currentSalesforceDraft)) {
      showFeedback(IMPORT_DRAFT_EXPIRED_MESSAGE, 'error')
      return
    }
    if (requiresCredSave) {
      if (!onImported) {
        showFeedback('Save this credential-preserving import before opening it in the Visual Editor.', 'error')
        return
      }
      await handleSaveSalesforceDraft()
      return
    }
    const actionEntry = { scope: renderedSessionScope }
    conversionActionScopeRef.current = actionEntry
    const startDiscardEpoch = discardEpochRef.current
    setBusy(true)
    setSalesforceSaveFeedback(null)
    const sourceGeneration = salesforceReviewGenerationRef.current
    const isCurrentSalesforceGeneration = () =>
      isCurrentSession()
      && discardEpochRef.current === startDiscardEpoch
      && salesforceReviewGenerationRef.current === sourceGeneration
    try {
      const scripts = await prepareSalesforceScripts(currentSalesforceDraft, startDiscardEpoch)
      if (!isCurrentSalesforceGeneration()) return
      if (scripts?.[0]) {
        const scriptToOpen = scripts[0]
        const previewStillDirty = isPreviewDraftDirtyNow()
        navigationGuardRunner.runGuarded(
          () => {
            const stillDirty = isPreviewDraftDirtyNow() || scripts.length > 1
            reviewUnsavedLiveRef.current = stillDirty
            if (scripts.length === 1) {
              setHandedOffLane('salesforce')
            }
            if (!stillDirty) navigationGuardRunner.markClean('BrowserRecorderControlPanel')
            onEdit?.(scriptToOpen)
          },
          previewStillDirty ? [] : ['BrowserRecorderControlPanel'],
        )
      } else {
        setSalesforceSaveFeedback({ message: 'Not opened: the Salesforce credential review above needs attention. Resolve it, then try again.', type: 'error' })
      }
    } catch (e: unknown) {
      if (isCurrentSalesforceGeneration()) {
        setSalesforceSaveFeedback({ message: `Not opened: ${getErrorMessage(e, 'the Salesforce draft could not be prepared')}`, type: 'error' })
      }
    } finally {
      if (conversionActionScopeRef.current === actionEntry) {
        conversionActionScopeRef.current = null
        if (isCurrentSession()) setBusy(false)
      }
    }
  }

  if (loadError && !session) {
    return (
      <div ref={panelRootRef} className={`brp-panel ${standalone ? 'brp-standalone' : ''}`} hidden={hidden || undefined}>
        <div className="rec-feedback error" role="alert">{loadError}</div>
      </div>
    )
  }

  if (!session) {
    return (
      <div ref={panelRootRef} className={`brp-panel ${standalone ? 'brp-standalone' : ''}`} hidden={hidden || undefined}>
        <div className="brp-loading">Loading recording session…</div>
      </div>
    )
  }

  const stopped = session.status === 'stopped'
  const controllable = CONTROLLABLE_STATUSES.has(session.status)
  const openTransactions = session.open_transactions || []
  const showSalesforceHandoff = session.har_available && hasSalesforceSignal(session, preview)
  const salesforceScript = salesforceDraft?.script || salesforceDraft?.scripts?.[0] || null
  const currentOptionsKey = JSON.stringify(convertOptions())
  const hasCurrentPreview = preview !== null && rawPreviewScripts.length > 0 && scriptStepCount(rawPreviewScripts[0]) > 0 && previewRequestKeyRef.current === currentOptionsKey
  const hasFallbackSavedActions = savedScript?.script ? scriptStepCount(savedScript.script) > 0 : false
  const usesSalesforceFallback = !hasCurrentPreview && !hasConvertibleSteps && Boolean(salesforceScript)
  const canOpenEditor = !emptyConversionResult && (hasCurrentPreview || hasConvertibleSteps || Boolean(salesforceScript) || hasFallbackSavedActions)
  const salesforceReview = salesforceDraft?.summary?.salesforce_review
  const previewSecretRequirements = preview?.secret_binding_requirements || []
  const previewDeferredSecretCount = previewSecretRequirements.length === 0
    ? 0
    : previewPreparedSecrets?.configureLaterCount ??
      new Set(previewSecretRequirements
        .filter(requirementNeedsSecretBinding)
        .map(requirement => requirement.suggested_name)).size
  // The HTTP output, when the preview made one, is the last output.
  const httpOutputCorrelations = preview && 'http_script' in preview ? previewCorrelations(preview) : null
  const allOutputsVerified = !!preview && importResultScripts(preview).length > 0 && importResultScripts(preview).every((_, index) => outputReports[index]?.success && !outputReports[index]?.stopped)
  // Whether every output verified stays in the label even when secrets wait.
  const previewSaveLabel = `${allOutputsVerified ? 'Save verified draft' : 'Save unverified draft'}${previewDeferredSecretCount > 0
    ? ` · ${previewDeferredSecretCount} ${previewDeferredSecretCount === 1 ? 'secret' : 'secrets'} to configure`
    : ''}`
  const salesforceSecretRequirements = salesforceDraft?.secret_binding_requirements || []
  const previewRequiresCredentialPreservingSave = credentialPreservingImportDraftRequiresSave(
    preview,
    previewScripts[0],
    previewSecretRequirements,
  )
  const previewImportDraftExpiry = importDraftExpiryStatus(preview?.import_draft_expires_at)
  const salesforceRequiresCredentialPreservingSave = credentialPreservingImportDraftRequiresSave(
    salesforceDraft,
    salesforceScript,
    salesforceSecretRequirements,
  )
  const salesforceImportDraftExpiry = importDraftExpiryStatus(salesforceDraft?.import_draft_expires_at)
  const previewDestinationFolderId = previewScripts[0]?.folder_id ?? folderId ?? null
  const previewSameDestinationFolder = previewScripts.every(
    script => (script.folder_id ?? folderId ?? null) === previewDestinationFolderId,
  )
  const previewRetainedBatch = previewBatchSaveRef.current
  const previewUncertainRetryPending = Boolean(
    api.browserRecorderBridge
    && pendingBridgeBatchSave
    && hasCurrentPreview
    && previewSameDestinationFolder
    && previewRetainedBatch
    && previewRetainedBatch.uncertain
    && previewRetainedBatch.generation === previewReviewGeneration
    && previewRetainedBatch.projectId === session.project_id
    && previewRetainedBatch.folderId === previewDestinationFolderId
    && previewRetainedBatch.secretSignature === currentPreviewSecretSignature
    && previewRetainedBatch.scriptNames.join('\0') === previewScripts.map(script => script.name).join('\0')
    && previewRetainedBatch.attestedScripts?.length === previewScripts.length,
  )
  const salesforceScriptsForRender = importResultScripts(salesforceDraft)
  const salesforceDestinationFolderId = salesforceScriptsForRender[0]?.folder_id ?? folderId ?? null
  const salesforceSameDestinationFolder = salesforceScriptsForRender.every(
    script => (script.folder_id ?? folderId ?? null) === salesforceDestinationFolderId,
  )
  const salesforceRetainedBatch = salesforceBatchSaveRef.current
  const salesforceUncertainRetryPending = Boolean(
    pendingSalesforceBatchSave
    && salesforceDraft
    && salesforceScriptsForRender.length > 0
    && salesforceSameDestinationFolder
    && salesforceRetainedBatch
    && salesforceRetainedBatch.uncertain
    && salesforceRetainedBatch.generation === salesforceReviewGeneration
    && salesforceRetainedBatch.projectId === session.project_id
    && salesforceRetainedBatch.folderId === salesforceDestinationFolderId
    && salesforceRetainedBatch.secretSignature === currentSalesforceSecretSignature
    && salesforceRetainedBatch.scriptNames.join('\0') === salesforceScriptsForRender.map(script => script.name).join('\0')
    && salesforceRetainedBatch.scripts?.length === salesforceScriptsForRender.length,
  )
  const openEditorDisabled = busy
    || previewParameterizationApplying
    || salesforceParameterizationApplying
    || !canOpenEditor
    || (hasCurrentPreview && !hasSavedCredentialPreservingPreview && (
      Boolean(previewImportDraftExpiry?.expired)
      || previewPreparedSecrets?.valid === false
    ))
    || (usesSalesforceFallback && !hasSavedCredentialPreservingSalesforce && (
      Boolean(salesforceImportDraftExpiry?.expired)
      || salesforcePreparedSecrets?.valid === false
    ))
  const openEditorRequiresSave = (hasCurrentPreview && previewRequiresCredentialPreservingSave)
    || (usesSalesforceFallback && salesforceRequiresCredentialPreservingSave)
  const salesforceDeferredSecretCount = salesforceSecretRequirements.length === 0
    ? 0
    : salesforcePreparedSecrets?.configureLaterCount ??
      new Set(salesforceSecretRequirements
        .filter(requirementNeedsSecretBinding)
        .map(requirement => requirement.suggested_name)).size
  const salesforceSaveLabel = `Save Salesforce HTTP script${salesforceDeferredSecretCount > 0
    ? ` · ${salesforceDeferredSecretCount} ${salesforceDeferredSecretCount === 1 ? 'secret' : 'secrets'} to configure`
    : ''}`

  // The running or finished verification, shown with the output it verifies.
  const replayProgress = stopped && replaySessionId && replayAccepted ? (
    <BrowserReplayProgress
      replaySessionId={replaySessionId}
      projectId={session.project_id}
      bridge={api.browserRecorderBridge}
      onApplySuggestion={handleApplyReplaySuggestion}
      onComplete={report => handleReplayComplete(replaySessionId, report)}
      onProgress={setVerifyProgress}
      onDismiss={() => setReplaySessionId(null)}
    />
  ) : null
  const outputStatus = (index: number, script: ScriptDefinition) => {
    if (replaySessionId && !lastVerifyReport && verificationOutputRef.current === index) {
      return verificationProgressLabel(verifyProgress, scriptStepCount(script))
    }
    const report = outputReports[index]
    if (!report) return outputStartErrors[index] ? 'Verification could not start' : 'Unverified draft'
    if (report.success) return 'Verification passed for this conversion'
    const reason = verificationFailureReason(report)
    if (!reason) return 'Verification incomplete or failed — review evidence'
    // A bot wall can refuse the headless replay browser it let the recording
    // through. Only a browser output's headless replay can do better visibly.
    const refused = /\bHTTP (?:401|403|429)\b|refused the page|access denied/i.test(reason)
    const headless = report.runtime_profile?.headless !== false
    return refused && headless && visibleVerifyOffered && script.protocol === 'browser'
      ? `Verification failed — ${reason}. The site may have refused the automated browser; turn on Verify in a visible browser and verify again.`
      : `Verification failed — ${reason}`
  }
  // Why verification could not start: the review gates grouped by reason, so
  // a long refusal reads as a few lines with the hosts they call.
  const renderStartError = (index: number, script?: ScriptDefinition) => {
    const failure = outputStartErrors[index]
    if (!failure) return null
    if (!failure.issues?.length) return <div className="rec-feedback error" role="alert">{failure.message}</div>
    const summary = summarizeReplayBlockers(failure.issues, script)
    return (
      <div className="rec-feedback error brp-replay-blocked" role="alert">
        <p>Verification could not start: {summary.steps} {summary.steps === 1 ? 'step is' : 'steps are'} blocked from replay.</p>
        <ul>
          {summary.groups.map(group => (
            <li key={group.title}>
              {group.count} · {group.title}{group.hosts.length > 0 ? ` — ${blockerHosts(group.hosts)}` : ''}
            </li>
          ))}
        </ul>
        <p>Remove these steps in the editor after saving, or leave their hosts out with a recording profile's Exclude hosts and preview again.</p>
      </div>
    )
  }
  const sessionWarnings = new Set(session.warnings || [])
  const previewOnlyWarnings = (preview?.warnings || []).filter(warning => !sessionWarnings.has(warning))
  const salesforceActive = Boolean(salesforceDraft && salesforceScript)
  const previousVerificationIds = verificationHistory.filter(id => id !== replaySessionId)
  const previewSaveCredentialsBlocked = hasCurrentPreview
    && !hasSavedCredentialPreservingPreview
    && previewPreparedSecrets?.valid === false
  const previewBlockingCredentialCount = previewSaveCredentialsBlocked
    ? Math.max(1, previewDeferredSecretCount || previewSecretRequirements.length)
    : 0
  const previewCredentialsBadgeCount = previewSaveCredentialsBlocked
    ? previewBlockingCredentialCount
    : previewDeferredSecretCount
  const salesforceBlockingCredentials = salesforceActive
    && !hasSavedCredentialPreservingSalesforce
    && salesforcePreparedSecrets?.valid === false
  const saveDraftDisabled = busy
    || previewParameterizationApplying
    || (hasCurrentPreview && !hasSavedCredentialPreservingPreview && (
      (!previewUncertainRetryPending && Boolean(previewImportDraftExpiry?.expired))
      || previewPreparedSecrets?.valid === false
    ))
  const dataParametersCount =
    previewParameterizationPanels.reduce((sum, panel) => sum + (panel.parameterization.suggestions?.length ?? 0), 0)
    + (httpOutputCorrelations?.length ?? 0)
  const diagnosticsIssueCount =
    (session.annotations?.length ?? 0)
    + (session.warnings?.length ?? 0)
    + previewOnlyWarnings.length
    + (preview?.diagnostics?.length ?? 0)
    + (preview?.unsupported_elements?.length ?? 0)
    + (session.error ? 1 : 0)

  const handleHeaderDiscard = async () => {
    if (operationBusy || !onDiscard) return
    if (!(await confirmAction('Discard unsaved review changes and close this recording?', { title: 'Discard recording', confirmLabel: 'Discard recording', destructive: true }))) return
    panelActiveRef.current = false
    previewReviewGenerationRef.current += 1
    salesforceReviewGenerationRef.current += 1
    void discardSourceSecretSession(
      previewRef.current?.source_secret_session_id,
      session.project_id,
      previewCredentialReviewRef.current,
    ).catch(() => {})
    void discardSourceSecretSession(
      salesforceDraftRef.current?.source_secret_session_id,
      session.project_id,
      salesforceCredentialReviewRef.current,
    ).catch(() => {})
    discardBrowserReviewUnsavedWork()
    navigationGuardRunner.markClean('BrowserRecorderControlPanel')
    onDiscard()
  }

  const handleHeaderDismiss = async () => {
    if (operationBusy || !onDismiss) return
    // Dismissing is leaving: an unsaved review asks first, as the
    // navigation guard does.
    if (reviewUnsaved && !(await confirmAction('Its unsaved conversion is discarded.', { title: 'Dismiss recording review?', confirmLabel: 'Dismiss', destructive: true }))) return
    panelActiveRef.current = false
    previewReviewGenerationRef.current += 1
    salesforceReviewGenerationRef.current += 1
    void discardSourceSecretSession(
      previewRef.current?.source_secret_session_id,
      session.project_id,
      previewCredentialReviewRef.current,
    ).catch(() => {})
    void discardSourceSecretSession(
      salesforceDraftRef.current?.source_secret_session_id,
      session.project_id,
      salesforceCredentialReviewRef.current,
    ).catch(() => {})
    onDismiss()
  }

  const stepSearchField = steps.length > 10 ? (
    <div className="brp-step-search">
      <input
        className="rec-input"
        type="search" autoComplete="off"
        value={stepSearch}
        onChange={event => setStepSearch(event.target.value)}
        placeholder="Search recorded steps"
        aria-label="Search recorded steps"
      />
      {stepSearchQuery && <span>{visibleSteps.length} match{visibleSteps.length === 1 ? '' : 'es'}</span>}
    </div>
  ) : null

  const stepsFeedPanel = (
    <>
      {steps.length > 0 && (
        <div className="rec-live-feed brp-feed">
          <div className="rec-feed-header">
            <span>{live ? 'Live steps' : 'Recorded steps · chronological journey'}</span>
            <span>
              <button
                type="button"
                className="rec-inline-action"
                disabled={stepThumbnailsLoading}
                onClick={() => void loadStepThumbnails()}
              >
                {stepThumbnailsLoading
                  ? 'Loading thumbnails…'
                  : Object.keys(stepThumbnails).length > 0
                    ? 'Refresh thumbnails'
                    : 'Load thumbnails'}
              </button>
              <span className="rec-feed-count">{session.step_count}</span>
            </span>
          </div>
          {steps.some(step => step.candidates?.length) && (
            <p className="brp-hint">Selector quality is a heuristic ranking of captured locators, not a measured replay success rate. Open Step details for the locator and its capture reason; verify the generated script to test it.</p>
          )}
          {live ? stepSearchField : (
            <div className="brp-step-filters">
              {stepSearchField}
              <div className="brp-step-section-filter" role="group" aria-label="Filter recorded steps by section">
                {(['all', 'init', 'actions', 'teardown'] as const).map(sec => (
                  <button
                    key={sec}
                    type="button"
                    className={`brp-section-btn ${stepSectionFilter === sec ? 'active' : ''}`}
                    aria-pressed={stepSectionFilter === sec}
                    onClick={() => { setStepSectionFilter(sec); setShowAllSteps(false) }}
                  >
                    {sec === 'all' ? 'All sections' : sec === 'actions' ? 'Main' : sec === 'init' ? 'Init' : 'Teardown'}
                  </button>
                ))}
              </div>
            </div>
          )}
          <p className="brp-hint">Selector strength is a locator heuristic, not a measured replay success rate.</p>
          <div className="rec-feed-list">
            {renderedSteps.map(step => {
              const quality = selectorQuality(step)
              const thumbnail = stepThumbnails[step.seq]
              const detail = stepDetail(step)
              const isSelected = selectedStepSeq === step.seq
              return (
                <div key={step.seq} className={`rec-feed-item brp-step${step.excluded ? ' brp-step-excluded' : ''}${isSelected ? ' selected' : ''}`}>
                  {thumbnail && <img className="brp-step-thumbnail" src={thumbnail} alt="" />}
                  <span className="brp-step-seq">#{step.seq}</span>
                  <span className={`brp-step-kind brp-step-kind-${step.kind}`}>{STEP_KIND_LABELS[step.kind] || step.kind}</span>
                  <button
                    type="button"
                    className="rec-request-select rec-path"
                    title={detail || undefined}
                    aria-label={detail ? `Select step #${step.seq} — ${detail}` : `Select step #${step.seq}`}
                    aria-pressed={isSelected}
                    onClick={() => {
                      const nextSeq = isSelected ? null : step.seq
                      setSelectedStepSeq(nextSeq)
                      if (nextSeq !== null) onStepSelected?.()
                    }}
                  >
                    {detail || STEP_KIND_LABELS[step.kind] || step.kind}
                  </button>
                  <details><summary>Step details</summary><div>Section: {step.section || 'actions'}</div><div>{step.frame_selector ? `Frame: ${step.frame_selector}` : 'Main page'}</div>{step.candidates?.map((candidate, index) => <div key={index}>{candidate.kind}: {candidate.value} — {candidate.reason || 'Captured locator'}</div>)}</details>
                  {step.masked && <span className="brp-masked" title="Value masked at capture">masked</span>}
                  {step.mark_secret && <span className="brp-masked" title="Marked as a runtime secret">secret</span>}
                  {step.mark_param && <span className="brp-masked" title="Marked as a data parameter">param</span>}
                  {quality && (
                    <span className={`brp-quality-badge brp-quality-${quality.tone}`} title={`Heuristic selector quality ${quality.score}/100 (${step.candidates?.[0]?.kind}); not a replay success probability`}>
                      Selector: {quality.tone} ({quality.score}/100)
                    </span>
                  )}
                  {(controllable || stopped) && !step.deleted && (INTERACTION_KINDS.has(step.kind) || step.excluded) && (
                    <span className="brp-step-actions">
                      <button
                        type="button"
                        className="brp-step-action"
                        disabled={busy || previewParameterizationApplying || salesforceParameterizationApplying}
                        title={step.excluded ? 'Include' : 'Exclude'}
                        aria-label={step.excluded ? `Include step #${step.seq}` : `Exclude step #${step.seq}`}
                        onClick={() => handleToggleStepExcluded(step.seq, !step.excluded)}
                      >
                        {step.excluded ? '+' : '−'}
                      </button>
                      {controllable && step.kind === 'fill' && !step.mark_secret && (
                        <button type="button" className="brp-step-action" title="Mark as secret" aria-label={`Mark step #${step.seq} as secret`} onClick={() => handleMarkStep(step.seq, 'secret')}>🔒</button>
                      )}
                      {controllable && step.kind === 'fill' && !step.mark_param && (
                        <button type="button" className="brp-step-action" title="Mark as data parameter" aria-label={`Mark step #${step.seq} as data parameter`} onClick={() => handleMarkStep(step.seq, 'param')}>≈</button>
                      )}
                    </span>
                  )}
                </div>
              )
            })}
            {renderedSteps.length === 0 && (
              <div className="brp-step-empty">No recorded steps match this search.</div>
            )}
          </div>
          {visibleSteps.length > 25 && (
            <button type="button" className="rec-inline-action" onClick={() => setShowAllSteps(current => !current)}>
              {showAllSteps ? 'Show fewer' : `Show all ${visibleSteps.length} steps`}
            </button>
          )}
          {controllable && session.step_count > 0 && (
            <button type="button" className="rec-inline-action brp-delete-last" onClick={handleDeleteLastStep}>Delete last step</button>
          )}
        </div>
      )}
      {!live && steps.length === 0 && (
        <div className="brp-hint">No browser steps were captured in this recording.</div>
      )}
    </>
  )

  const feedbackBanner = feedback ? (
    <div
      className={`rec-feedback ${feedbackType}${feedbackType === 'error' ? ' rec-feedback-dismissible' : ''}`}
      role={feedbackType === 'error' ? 'alert' : 'status'}
    >
      <span className="rec-feedback-text">{feedback}</span>
      {feedbackType === 'error' && (
        <button
          type="button"
          className="rec-inline-action rec-feedback-dismiss"
          aria-label="Dismiss error"
          onClick={dismissFeedback}
        >
          Dismiss
        </button>
      )}
    </div>
  ) : null

  const previousVerificationDetails = previousVerificationIds.length > 0 ? (
    <details className="brp-verification-history">
      <summary>Previous recording verification</summary>
      <p>Historical evidence only. Conversion settings or recorded steps may have changed. Verify each current output again before relying on these results.</p>
      {previousVerificationIds.map(id => (
        <HistoricalVerification key={id} replaySessionId={id} projectId={session.project_id} bridge={api.browserRecorderBridge} />
      ))}
    </details>
  ) : null

  const reviewHeader = (
    <div className="rec-review-header-bar">
      <div className="brp-header rec-review-title-row">
        <div className="brp-title rec-review-title-meta">
          <span className="brp-name rec-review-title-name">{session.name}</span>
          <span className={`brp-status brp-status-${session.status}`}>{statusLabel(session)}</span>
          {stopped && <span className="brp-convert-title">Save as script</span>}
        </div>
        <div className="brp-header-actions rec-review-header-actions">
          {stopped && !replaySessionId && !preview && (
            <button
              type="button"
              className="btn btn-secondary"
              onClick={() => {
                setActiveReviewTab('review')
                void handleVerify()
              }}
              disabled={busy || previewParameterizationApplying}
              data-testid="verify-recording"
            >
              Verify primary output
            </button>
          )}
          {stopped && showSalesforceHandoff && (
            <button
              type="button"
              className="btn btn-secondary"
              onClick={handleReviewSalesforceHTTP}
              disabled={busy || previewParameterizationApplying || salesforceParameterizationApplying}
            >
              Review Salesforce HTTP draft
            </button>
          )}
          {stopped && onEdit && (
            <button
              type="button"
              className="btn btn-secondary"
              aria-describedby={!canOpenEditor ? emptyStepsReasonId : undefined}
              onClick={() => { void handleOpenEditor() }}
              disabled={openEditorDisabled}
            >
              {openEditorRequiresSave ? 'Save and open in Visual Editor' : 'Open in Visual Editor'}
            </button>
          )}
          {session.har_available && (
            <button type="button" className="btn btn-secondary" onClick={handleDownloadHAR} disabled={busy}>Download HAR</button>
          )}
          {onDiscard && (
            <button type="button" className="rec-inline-action" disabled={operationBusy} onClick={() => { void handleHeaderDiscard() }}>
              Discard recording
            </button>
          )}
          {onDismiss && (
            <button type="button" className="rec-inline-action" disabled={operationBusy} onClick={() => { void handleHeaderDismiss() }}>
              Dismiss
            </button>
          )}
        </div>
      </div>

      {stopped && (
        <div className="rec-review-header-main rec-review-header-controls">
          <div className="rec-review-header-fields">
            <div className="rec-form-row rec-review-name-field">
              <label className="rec-label" htmlFor="browser-recording-script-name">Script name</label>
              <input
                id="browser-recording-script-name"
                className="rec-input"
                value={scriptName}
                onChange={e => { setSaveFeedback(null); setScriptName(e.target.value) }}
                disabled={busy || previewParameterizationApplying || scriptNameLocked}
                placeholder="e.g. Login & Checkout Flow"
              />
            </div>
            {destinationControl}
          </div>
          <div className="rec-review-header-actions rec-review-header-cta">
            {!hasCurrentPreview ? (
              <>
                <button
                  type="button"
                  className="btn btn-primary"
                  onClick={handlePreview}
                  disabled={busy || previewParameterizationApplying}
                >
                  Preview conversion
                </button>
                <button
                  type="button"
                  className="btn btn-secondary"
                  onClick={() => { void handleSave() }}
                  disabled={saveDraftDisabled}
                >
                  {previewSaveLabel}
                </button>
              </>
            ) : (
              <button
                type="button"
                className="btn btn-primary"
                onClick={() => { void handleSave() }}
                disabled={saveDraftDisabled}
              >
                {previewSaveLabel}
              </button>
            )}
          </div>
        </div>
      )}

      {feedbackBanner}
      {loadError && <div className="rec-feedback error" role="alert">{loadError}</div>}
      {session.error && <div className="rec-feedback error" role="alert">{session.error}</div>}
      {stopped && hasSavedCredentialPreservingPreview && (
        <p className="brp-hint" data-testid="browser-script-name-locked-note">
          Saved — open in Visual Editor to rename or edit, or change conversion options to create a new draft.
        </p>
      )}
      {stopped && !hasSavedCredentialPreservingPreview && controllerSaveLocked && (
        <p className="brp-hint" data-testid="browser-script-name-locked-note">
          Saved — rename the script in Visual Editor or change conversion options to create a new draft.
        </p>
      )}
      {stopped && !previewNameLocked && pendingBridgeBatchSave && (
        <p className="brp-hint" data-testid="browser-script-name-locked-note">
          A previous save has not been confirmed. Retry saving before renaming, or preview conversion again to start a new draft.
        </p>
      )}
      {stopped && onEdit && !canOpenEditor && (
        <p id={emptyStepsReasonId} className="brp-hint" role="status" data-testid="recording-empty-steps-reason">
          {steps.some(step => step.excluded)
            ? 'All recorded steps are excluded. Include at least one step before opening in the Visual Editor.'
            : 'This recording has no browser steps to convert. Start a new recording to capture steps.'}
        </p>
      )}
      {stopped && saveFeedback && (
        <div className={`rec-feedback ${saveFeedback.type === 'error' ? 'error' : ''}`} role={saveFeedback.type === 'error' ? 'alert' : 'status'} data-testid="recording-save-feedback">
          {saveFeedback.message}
        </div>
      )}
      {stopped && previewImportDraftExpiry && (
        <div className={`rec-feedback ${previewImportDraftExpiry.expired ? 'error' : ''}`} role={previewImportDraftExpiry.expired ? 'alert' : 'status'}>
          {previewImportDraftExpiry.label}
        </div>
      )}
      {stopped && savedScript && (
        <div className="brp-saved-note">
          Saved as “{savedScript.name}”{standalone ? ' — find it in the script library.' : '.'}
        </div>
      )}
      {stopped && showSalesforceHandoff && !salesforceDraft && (
        <div className="brp-hint">
          Salesforce-family traffic was detected in the recorded HAR. Review a native HTTP draft before saving when Aura, Lightning, Mulesoft, or Agentforce calls are part of the flow.
        </div>
      )}
      {!preview && previousVerificationDetails}
    </div>
  )

  const reviewOptionsStrip = stopped ? (
    <div className="rec-review-options-group" aria-label="Browser conversion options">
      {session.har_available && (
        <label className="rec-checkbox-row" data-help-topic="also_create_http">
          <input type="checkbox" checked={alsoCreateHTTP} disabled={busy || previewParameterizationApplying} onChange={e => { setEmptyConversionResult(false); advancePreviewReviewGeneration(); setAlsoCreateHTTP(e.target.checked) }} />
          <span>Also create a protocol-level HTTP script from the recorded HAR</span>
        </label>
      )}
      {session.har_available && alsoCreateHTTP && (
        <label className="rec-checkbox-row" htmlFor={httpScriptLevelId} data-help-topic="http_script_level">
          <span>HTTP script level</span>
          <select className="rec-input" id={httpScriptLevelId} aria-label="HTTP script level" value={httpScriptLevel} disabled={busy || previewParameterizationApplying} onChange={e => { setEmptyConversionResult(false); advancePreviewReviewGeneration(); setHTTPScriptLevel(e.target.value === 'html' ? 'html' : 'url') }}>
            <option value="url">URL-based: replay recorded requests</option>
            <option value="html">HTML-based: follow links and submit forms on the page</option>
          </select>
        </label>
      )}
      {session.har_available && alsoCreateHTTP && (
        <div data-help-topic="http_version_mode">
          <HTTPVersionModeField className="rec-checkbox-row rec-http-version-mode" value={httpVersionMode} disabled={busy || previewParameterizationApplying}
            onChange={mode => { setEmptyConversionResult(false); advancePreviewReviewGeneration(); setHTTPVersionMode(mode) }} />
        </div>
      )}
      <label className="rec-checkbox-row" data-help-topic="split_at_transactions">
        <input type="checkbox" checked={splitAtTransactions} disabled={busy || previewParameterizationApplying} onChange={e => { setEmptyConversionResult(false); advancePreviewReviewGeneration(); setSplitAtTransactions(e.target.checked) }} />
        <span>Split into one script per transaction</span>
      </label>
      <label className="rec-checkbox-row" data-help-topic="parameterize_inputs">
        <input type="checkbox" checked={parameterizeInputs} disabled={busy || previewParameterizationApplying} onChange={e => { setEmptyConversionResult(false); advancePreviewReviewGeneration(); setParameterizeInputs(e.target.checked) }} />
        <span>Parameterize inputs</span>
      </label>
      {visibleVerifyOffered && (
        <label className="rec-checkbox-row" data-help-topic="verify_visible_browser">
          <input
            type="checkbox"
            checked={verifyVisibleBrowser}
            disabled={busy}
            onChange={event => setVerifyVisibleBrowser(event.target.checked)}
          />
          <span>Verify in a visible browser on your computer (some sites refuse a headless one)</span>
        </label>
      )}
      {hasCurrentPreview && (
        <button
          type="button"
          className="btn btn-secondary"
          onClick={handlePreview}
          disabled={busy || previewParameterizationApplying}
        >
          Preview conversion
        </button>
      )}
    </div>
  ) : undefined

  const reviewTabs = [
    {
      id: 'review' as const,
      label: 'Review',
      count: preview ? previewScripts.length : undefined,
      panel: (
        <div className="brp-review-panel">
          {session.current_url && (
            <div className="brp-url" title={session.current_url}>
              <span className="brp-url-label">Current URL</span>
              <code>{session.current_url}</code>
            </div>
          )}
          <div className="rec-active-stats brp-stats">
            <div className="rec-stat">
              <span className="rec-stat-value">{session.step_count}</span>
              <span className="rec-stat-label">Steps</span>
            </div>
            <div className="rec-stat">
              <span className="rec-stat-value">{session.navigation_count}</span>
              <span className="rec-stat-label">Pages</span>
            </div>
            <div className="rec-stat">
              <span className="rec-stat-value">{session.network_request_count}</span>
              <span className="rec-stat-label">Requests</span>
            </div>
            <div className="rec-stat">
              <span className="rec-stat-value">{session.websocket_count}</span>
              <span className="rec-stat-label">WebSockets</span>
            </div>
            <div className="rec-stat" title={harStatTitle(session)}>
              <span className="rec-stat-value">{harStatLabel(session)}</span>
              <span className="rec-stat-label">HAR</span>
            </div>
            {session.capture_hovers !== undefined && (
              <div className="rec-stat" title="Chosen before the recording started">
                <span className="rec-stat-value">{session.capture_hovers ? 'Recorded' : 'Not recorded'}</span>
                <span className="rec-stat-label">Hovers</span>
              </div>
            )}
          </div>
          {!preview && (
            <RecordingEnvironmentReview environment={session.recording_environment} declaredPreset={session.device_profile} agentReported={!!api.browserRecorderBridge} showUnavailable />
          )}
          {preview && (
            <div className="brp-preview-summary">
              {previewRequestKeyRef.current !== currentOptionsKey && <p role="status">Conversion changed. Preview conversion again to review the current outputs.</p>}
              <div>
                Conversion review · {previewScripts.length} outputs
                {(preview.parameterization?.summary?.total ?? 0) > 0 &&
                  ` · ${preview.parameterization!.summary.total} parameterization suggestions`}
              </div>
              <p>Destination: script library · {folderId ? 'selected folder' : 'project root'}. Saves remain drafts; debug and approve each saved script before execution. Recording verification checks the selected conversion with think time skipped.</p>
              {previewScripts.map((script, index, scripts) => (
                <section key={index} className="brp-output-review" aria-label={`Output ${index + 1}: ${script.name}`}>
                  <strong>{script.name} · {script.protocol}</strong>
                  {script.protocol === 'browser' && (
                    <RecordingEnvironmentReview script={script} agentReported={!!api.browserRecorderBridge} showUnavailable />
                  )}
                  <p>
                    {script.protocol !== 'browser'
                      ? `${script.actions?.length || 0} main actions (HTTP scripts replay as a single main sequence)`
                      : `${script.init?.length || 0} init · ${script.actions?.length || 0} main · ${script.teardown?.length || 0} teardown actions`}
                  </p>
                  <p className="brp-output-status" role="status">{outputStatus(index, script)}</p>
                  <details><summary>Journey and dependencies</summary>
                    {(['init', 'actions', 'teardown'] as const).map(phase => <ol key={phase} aria-label={phase}>{script[phase]?.map((action, actionIndex) => <li key={actionIndex}>{action.name || action.type} · {action.type}</li>)}</ol>)}
                    <p>Data sources: {(script.data_sources || []).map(source => source.name).join(', ') || 'None'}</p>
                    <p>Parameters: {(script.parameters || []).map(parameter => parameter.name).join(', ') || 'None'}</p>
                    <p>Secrets to review: {secretBindingRequirementsForScript(preview.secret_binding_requirements || [], index, rawPreviewScripts[index] ?? script).length}</p>
                    {httpOutputCorrelations && index === scripts.length - 1 && (
                      <>
                        <p>Correlations: {correlationSummary(httpOutputCorrelations)}</p>
                        {httpOutputCorrelations.length > 0 && (
                          <ul aria-label="Correlations">
                            {httpOutputCorrelations.map((correlation, correlationIndex) => (
                              <li key={correlationIndex}>
                                <code>{`{{var.${correlation.name}}}`}</code>
                                {` · ${correlation.applied ? 'Applied' : 'Not applied'}`}
                                {correlation.needsReview ? ' · needs review' : ''}
                                {correlation.foundIn ? ` · from request ${correlation.foundIn}` : ''}
                                {correlation.usedIn.length > 0 ? ` · used in ${correlation.usedIn.join(', ')}` : ''}
                              </li>
                            ))}
                          </ul>
                        )}
                      </>
                    )}
                  </details>
                  <button className="btn btn-secondary" disabled={busy || (!!replaySessionId && !lastVerifyReport) || previewParameterizationApplying || previewRequestKeyRef.current !== currentOptionsKey} onClick={() => void startVerificationReplay(`Verifying ${script.name}`, index)}>Verify output {index + 1}</button>
                  {renderStartError(index, script)}
                  {verificationOutputRef.current === index && replayProgress}
                </section>
              ))}
              {previewOnlyWarnings.length > 0 && (
                <div className="brp-warnings">
                  {previewOnlyWarnings.map((warning, idx) => (
                    <div key={idx} className="brp-warning">{warning}</div>
                  ))}
                </div>
              )}
            </div>
          )}
          {preview && previousVerificationDetails}
          {!lastVerifyReport && Object.keys(outputReports).length === 0 && (
            <div className="brp-hint">Replay verification has not completed for this recording.</div>
          )}
          {lastVerifyReport && !lastVerifyReport.success && (
            <div className="rec-feedback error" role="alert">Latest replay verification found issues. Save is still available as an explicit draft decision.</div>
          )}
          {!preview && renderStartError(0)}
          {!preview && replayProgress}
        </div>
      ),
    },
    {
      id: 'steps' as const,
      label: 'Captured steps',
      count: steps.length > 0 ? steps.length : undefined,
      panel: stepsFeedPanel,
    },
    {
      id: 'credentials' as const,
      label: 'Credentials',
      count: previewCredentialsBadgeCount > 0 ? previewCredentialsBadgeCount : undefined,
      panel: (
        <div className="brp-credentials-panel">
          {previewSecretRequirements.length > 0 ? (
            <SecretBindingReview
              ref={previewCredentialReviewRef}
              requirements={previewSecretRequirements}
              reviewGeneration={previewCredentialReviewIdentity}
              projectId={session.project_id}
              sourceSecretSessionId={preview?.source_secret_session_id}
              sourceSecretSessionExpiresAt={preview?.source_secret_session_expires_at}
              sourceMigrationAllowed={preview?.source_secret_migration_allowed}
              disabled={previewImportDraftExpiry?.expired || busy || previewParameterizationApplying || hasSavedCredentialPreservingPreview}
              onApply={handleApplyPreviewSecretBindings}
              onPreparedChange={handlePreviewPreparedSecretsChange}
              onRequirementDestinationStateChange={handlePreviewSecretDestStateChange}
              onProjectSecretsConfigured={handlePreviewProjectSecretsConfigured}
              onSourceSessionSettled={settledSessionId => {
                markSourceSecretSessionSettled(settledSessionId, session.project_id)
              }}
            />
          ) : (
            <p className="brp-hint">
              {preview
                ? 'No credentials were detected in this recording conversion.'
                : 'Preview conversion to inspect and configure credential bindings.'}
            </p>
          )}
          {previewProjectSecretsConfiguredForReview && (
            <div className="rec-feedback" role="status">
              Project-secret values configured during this review remain in Project secrets independently of script saving.
              {' '}If script saving fails, retrying this save reuses those configured values. Any atomic-save promise on this page applies to scripts, not external secret-store writes.
            </div>
          )}
          {session.project_id && (
            <div className="settings-inline-actions" style={{ marginTop: 8 }}>
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => setSecretsOpen(true)}>
                Open secrets
              </button>
            </div>
          )}
        </div>
      ),
    },
    {
      id: 'data' as const,
      label: 'Data & parameters',
      count: dataParametersCount > 0 ? dataParametersCount : undefined,
      panel: (
        <div className="brp-data-panel">
          {previewParameterizationPanels.map(({ parameterization, rawScript, script, scriptIndex }) => (
            <ParameterizationReview
              key={`${sessionId}:${scriptIndex}`}
              ref={handle => {
                if (handle) previewParamReviewRefs.current.set(scriptIndex, handle)
                else previewParamReviewRefs.current.delete(scriptIndex)
              }}
              parameterization={parameterization}
              script={script}
              scriptName={rawScript.name}
              reviewGeneration={`${paramResetEpoch}:${paramReviewGenerations[scriptIndex] ?? 0}:${sessionId}`}
              disabled={previewImportDraftExpiry?.expired || busy || previewParameterizationApplying || hasSavedCredentialPreservingPreview}
              onApplyingChange={applying => setPreviewParamApplyingByOutput(prev => (
                Boolean(prev[scriptIndex]) === applying ? prev : { ...prev, [scriptIndex]: applying }
              ))}
              applyParameterization={api.applyBrowserRecordingImportParameterization}
              onApplied={handleApplyPreviewParameterization(scriptIndex)}
            />
          ))}
          {httpOutputCorrelations && httpOutputCorrelations.length > 0 && (
            <div className="brp-correlations-review">
              <div className="brp-warnings-title">HTTP correlations ({correlationSummary(httpOutputCorrelations)})</div>
              <ul className="rec-correlation-list" aria-label="HTTP correlation findings">
                {httpOutputCorrelations.map((correlation, correlationIndex) => (
                  <li key={correlationIndex} className="rec-correlation-item">
                    <code>{`{{var.${correlation.name}}}`}</code>
                    <span className={`rec-corr-status ${correlation.applied ? 'rec-corr-status-applied' : 'rec-corr-status-review'}`}>
                      {correlation.applied ? 'Auto-applied' : 'Manual review required'}
                    </span>
                    {correlation.foundIn ? ` · from request ${correlation.foundIn}` : ''}
                    {correlation.usedIn.length > 0 ? ` · used in ${correlation.usedIn.join(', ')}` : ''}
                  </li>
                ))}
              </ul>
            </div>
          )}
          {previewParameterizationPanels.length === 0 && (!httpOutputCorrelations || httpOutputCorrelations.length === 0) && (
            <p className="brp-hint">
              {preview
                ? 'No parameterization suggestions or HTTP correlations detected for this conversion.'
                : 'Preview conversion to review parameterization suggestions and correlations.'}
            </p>
          )}
        </div>
      ),
    },
    {
      id: 'diagnostics' as const,
      label: 'Diagnostics',
      count: diagnosticsIssueCount > 0 ? diagnosticsIssueCount : undefined,
      panel: (
        <div className="brp-diagnostics-panel">
          {(session.annotations?.length ?? 0) > 0 && (
            <div className="brp-warnings" data-testid="recording-annotations">
              <div className="brp-warnings-title">Console & network issues ({session.annotation_count ?? session.annotations!.length})</div>
              {(showAllIssues ? issueSummary.groups : issueSummary.groups.slice(0, 6)).map(group => (
                <div key={group.key} className={group.firstParty ? 'brp-warning' : 'brp-warning brp-warning-third-party'}>
                  <div className="brp-issue-heading">
                    [{group.kind}] {group.host || 'this page'} · {group.error}
                    {group.count > 1 && ` · ${group.count} times`}
                    {!group.firstParty && ' · third party'}
                  </div>
                  <div className="brp-issue-sample">{group.sample}</div>
                </div>
              ))}
              {issueSummary.groups.length > 6 && (
                <button type="button" className="rec-inline-action" onClick={() => setShowAllIssues(current => !current)}>
                  {showAllIssues ? 'Show fewer' : `Show all ${issueSummary.groups.length} kinds of issue`}
                </button>
              )}
              {issueSummary.cancelled.count > 0 && (
                <details className="brp-issues-cancelled">
                  <summary>
                    {issueSummary.cancelled.count === 1 ? '1 request' : `${issueSummary.cancelled.count} requests`} cancelled as the page moved on (net::ERR_ABORTED), usually analytics beacons
                  </summary>
                  <div>
                    {issueSummary.cancelled.hosts.slice(0, 12).join(', ')}
                    {issueSummary.cancelled.hosts.length > 12 && ` and ${issueSummary.cancelled.hosts.length - 12} more hosts`}
                  </div>
                </details>
              )}
            </div>
          )}
          {session.websocket_count > 0 && (
            <div className="brp-hint">
              WebSocket traffic captured ({session.websocket_count} {session.websocket_count === 1 ? 'message/event' : 'messages/events'}).
            </div>
          )}
          {(session.warnings?.length ?? 0) > 0 && (
            <div className="brp-warnings">
              <div className="brp-warnings-title">Warnings</div>
              {session.warnings!.map((warning, idx) => (
                <div key={idx} className="brp-warning">{warning}</div>
              ))}
            </div>
          )}
          {session.error && (
            <div className="brp-warnings">
              <div className="brp-warnings-title">Session error</div>
              <div className="brp-warning">{session.error}</div>
            </div>
          )}
          {previewOnlyWarnings.length > 0 && (
            <div className="brp-warnings">
              <div className="brp-warnings-title">Conversion warnings</div>
              {previewOnlyWarnings.map((warning, idx) => (
                <div key={idx} className="brp-warning">{warning}</div>
              ))}
            </div>
          )}
          {(preview?.diagnostics?.length ?? 0) > 0 && (
            <div className="brp-warnings">
              <div className="brp-warnings-title">Conversion diagnostics</div>
              {preview!.diagnostics!.map((diag, idx) => (
                <div key={idx} className="brp-warning">
                  {diag.severity ? `[${diag.severity}] ` : ''}{diag.element}{diag.location ? ` (${diag.location})` : ''}: {diag.detail}
                </div>
              ))}
            </div>
          )}
          {(preview?.unsupported_elements?.length ?? 0) > 0 && (
            <div className="brp-warnings">
              <div className="brp-warnings-title">Unsupported items</div>
              {preview!.unsupported_elements!.map((item, idx) => (
                <div key={idx} className="brp-warning">
                  {typeof item === 'string' ? item : String(item)}
                </div>
              ))}
            </div>
          )}
          {diagnosticsIssueCount === 0 && session.websocket_count === 0 && (
            <p className="brp-hint">No console errors, network issues, WebSocket messages, or warnings captured.</p>
          )}
        </div>
      ),
    },
    {
      id: 'salesforce' as const,
      label: 'Salesforce HTTP draft',
      hidden: !salesforceActive,
      panel: (
        <div className="brp-preview-summary">
          {salesforceDraft && salesforceScript && (
            <>
              {salesforceSecretRequirements.length > 0 && (
                <SecretBindingReview
                  ref={salesforceCredentialReviewRef}
                  requirements={salesforceSecretRequirements}
                  reviewGeneration={salesforceCredentialReviewIdentity}
                  projectId={session.project_id}
                  sourceSecretSessionId={salesforceDraft.source_secret_session_id}
                  sourceSecretSessionExpiresAt={salesforceDraft.source_secret_session_expires_at}
                  sourceMigrationAllowed={salesforceDraft.source_secret_migration_allowed}
                  disabled={salesforceImportDraftExpiry?.expired || busy || salesforceParameterizationApplying || hasSavedCredentialPreservingSalesforce}
                  onApply={handleApplySalesforceSecretBindings}
                  onPreparedChange={handleSalesforcePreparedSecretsChange}
                  onRequirementDestinationStateChange={handleSalesforceSecretDestStateChange}
                  onProjectSecretsConfigured={handleSalesforceProjectSecretsConfigured}
                  onSourceSessionSettled={settledSessionId => {
                    markSourceSecretSessionSettled(settledSessionId, session.project_id)
                  }}
                />
              )}
              {salesforceProjectSecretsConfiguredForReview && (
                <div className="rec-feedback" role="status">
                  Project-secret values configured during this review remain in Project secrets independently of script saving.
                  {' '}If script saving fails, retrying this save reuses those configured values. Any atomic-save promise on this page applies to scripts, not external secret-store writes.
                </div>
              )}
              {salesforceDraft.parameterization && (salesforceDraft.parameterization.suggestions?.length || 0) > 0 && salesforceScript && (
                <ParameterizationReview
                  ref={salesforceParamReviewRef}
                  parameterization={salesforceDraft.parameterization}
                  script={salesforceScript}
                  reviewGeneration={`${salesforceParamResetEpoch}:${salesforceReviewGeneration}:${sessionId}`}
                  disabled={salesforceImportDraftExpiry?.expired || busy || salesforceParameterizationApplying || hasSavedCredentialPreservingSalesforce}
                  onApplyingChange={setSalesforceParameterizationApplying}
                  onApplied={handleApplySalesforceParameterization}
                />
              )}
              <div>
                Salesforce HTTP draft: {salesforceScript.actions?.length || 0} actions
                {salesforceReview?.har_match_coverage &&
                  ` · ${Math.round(salesforceReview.har_match_coverage.coverage_pct || 0)}% HAR coverage`}
              </div>
              <AuraOutcomeReview report={salesforceReview?.aura_outcomes} />
              {(salesforceDraft.warnings?.length ?? 0) > 0 && (
                <div className="brp-warnings">
                  {salesforceDraft.warnings.slice(0, 4).map((warning, idx) => (
                    <div key={idx} className="brp-warning">{warning}</div>
                  ))}
                </div>
              )}
              <div className="brp-actions">
                <button className="btn btn-primary" onClick={() => { void handleSaveSalesforceDraft() }} disabled={busy || salesforceParameterizationApplying || (!hasSavedCredentialPreservingSalesforce && ((!salesforceUncertainRetryPending && Boolean(salesforceImportDraftExpiry?.expired)) || salesforcePreparedSecrets?.valid === false))}>{salesforceSaveLabel}</button>
                {onEdit && (
                  <button className="btn btn-secondary" onClick={() => { void handleOpenSalesforceDraft() }} disabled={busy || salesforceParameterizationApplying || (!hasSavedCredentialPreservingSalesforce && (Boolean(salesforceImportDraftExpiry?.expired) || salesforcePreparedSecrets?.valid === false))}>
                    {salesforceRequiresCredentialPreservingSave ? 'Save and open Salesforce draft' : 'Open Salesforce draft'}
                  </button>
                )}
              </div>
              {salesforceSaveFeedback && (
                <div className={`rec-feedback ${salesforceSaveFeedback.type === 'error' ? 'error' : ''}`} role={salesforceSaveFeedback.type === 'error' ? 'alert' : 'status'} data-testid="salesforce-save-feedback">
                  {salesforceSaveFeedback.message}
                </div>
              )}
              {salesforceImportDraftExpiry && (
                <div className={`rec-feedback ${salesforceImportDraftExpiry.expired ? 'error' : ''}`} role={salesforceImportDraftExpiry.expired ? 'alert' : 'status'}>
                  {salesforceImportDraftExpiry.label}
                </div>
              )}
            </>
          )}
        </div>
      ),
    },
  ]

  return (
    <div
      ref={panelRootRef}
      className={`brp-panel ${standalone ? (live ? 'brp-standalone' : 'brp-standalone brp-standalone-review') : ''}`}
      data-testid="browser-recorder-panel"
      hidden={hidden || undefined}
    >
      {live ? (
        <>
          <div className="brp-header">
            <div className="brp-title">
              <span className="rec-live-dot" />
              <span className="brp-name">{session.name}</span>
              <span className={`brp-status brp-status-${session.status}`}>{statusLabel(session)}</span>
            </div>
          </div>

          {feedbackBanner}
          {loadError && <div className="rec-feedback error" role="alert">{loadError}</div>}
          {session.error && <div className="rec-feedback error" role="alert">{session.error}</div>}

          {session.current_url && (
            <div className="brp-url" title={session.current_url}>
              <span className="brp-url-label">Current URL</span>
              <code>{session.current_url}</code>
            </div>
          )}

          <div className="rec-active-stats brp-stats">
            <div className="rec-stat">
              <span className="rec-stat-value">{session.step_count}</span>
              <span className="rec-stat-label">Steps</span>
            </div>
            <div className="rec-stat">
              <span className="rec-stat-value">{session.navigation_count}</span>
              <span className="rec-stat-label">Pages</span>
            </div>
            <div className="rec-stat">
              <span className="rec-stat-value">{session.network_request_count}</span>
              <span className="rec-stat-label">Requests</span>
            </div>
            <div className="rec-stat">
              <span className="rec-stat-value">{session.websocket_count}</span>
              <span className="rec-stat-label">WebSockets</span>
            </div>
            <div className="rec-stat" title={harStatTitle(session)}>
              <span className="rec-stat-value">{harStatLabel(session)}</span>
              <span className="rec-stat-label">HAR</span>
            </div>
            {/* An older controller sends no capture_hovers: it always recorded hovers, so say nothing rather than "Not recorded". */}
            {session.capture_hovers !== undefined && (
              <div className="rec-stat" title="Chosen before the recording started">
                <span className="rec-stat-value">{session.capture_hovers ? 'Recorded' : 'Not recorded'}</span>
                <span className="rec-stat-label">Hovers</span>
              </div>
            )}
          </div>

          <RecordingEnvironmentReview environment={session.recording_environment} declaredPreset={session.device_profile} agentReported={!!api.browserRecorderBridge} live showUnavailable />

          <div className="brp-actions">
            {controllable && (
              <button className="btn btn-danger" onClick={handleStop} disabled={busy}>
                <svg width="14" height="14" viewBox="0 0 24 24" fill="currentColor"><rect x="4" y="4" width="16" height="16" rx="2" /></svg>
                Stop recording
              </button>
            )}
            {session.status === 'stopping' && (
              <button
                className="btn btn-danger"
                onClick={handleForceStop}
                disabled={busy}
                title="Force-finish a stuck stop. Captured browser steps are preserved, but HAR and storage-state cleanup may be incomplete."
              >
                Force finish
              </button>
            )}
            {controllable && (
              <button className="btn btn-secondary" onClick={handlePauseResume} disabled={busy}>
                {session.status === 'paused' ? 'Resume recording' : 'Pause recording'}
              </button>
            )}
            {controllable && (
              <button className="btn btn-secondary" onClick={handleFocus} disabled={busy}>Focus browser</button>
            )}
            {controllable && (
              <button
                className={`btn btn-secondary ${session.picking ? 'brp-pick-active' : ''}`}
                aria-pressed={!!session.picking}
                onClick={handleTogglePick}
                disabled={busy}
                data-testid="pick-mode-toggle"
              >
                {session.picking ? 'Picking… (click an element)' : 'Pick verification'}
              </button>
            )}
            {session.har_available && (
              <button className="btn btn-secondary" onClick={handleDownloadHAR} disabled={busy}>Download HAR</button>
            )}
          </div>

          {controllable && (
            <div className="brp-section-row">
              <span className="brp-section-label">Recording into</span>
              {SECTIONS.map(sec => (
                <button
                  key={sec.value}
                  type="button"
                  className={`brp-section-btn ${(session.section || 'actions') === sec.value ? 'active' : ''}`}
                  aria-pressed={(session.section || 'actions') === sec.value}
                  data-testid={`section-${sec.value}`}
                  onClick={() => handleSection(sec.value)}
                >
                  {sec.label}
                </button>
              ))}
            </div>
          )}

          {controllable && (
            <div className="brp-row">
              <div className="rec-url-input-group brp-url-input-group">
                <select
                  className="rec-input rec-url-scheme-select"
                  value={navigateScheme}
                  onChange={e => setNavigateScheme(e.target.value as HttpURLScheme)}
                  aria-label="Navigate URL scheme"
                >
                  <option value="https://">https://</option>
                  <option value="http://">http://</option>
                </select>
                <input
                  className="rec-input"
                  aria-label="Navigate the recording browser"
                  value={navigateAddress}
                  onChange={e => handleNavigateAddressChange(e.target.value)}
                  placeholder="app.example.com/path"
                />
              </div>
              <button className="btn btn-secondary btn-sm" onClick={handleNavigate} disabled={busy}>Go</button>
            </div>
          )}

          {controllable && suggestions.length > 0 && (
            <div className="brp-suggestions" data-testid="transaction-suggestions">
              <div className="brp-suggestions-title">Suggested transactions</div>
              {suggestions.map(s => (
                <div key={s.name + s.at_step_seq} className="brp-suggestion">
                  <span className="brp-suggestion-name">{s.name}</span>
                  <span className="brp-suggestion-detail">at step #{s.at_step_seq}</span>
                  <button type="button" className="rec-inline-action" onClick={() => handleAcceptSuggestion(s)}>Add</button>
                </div>
              ))}
            </div>
          )}

          {controllable && (
            <RecordingMarkerControls
              key={sessionId}
              openTransactions={openTransactions}
              onStartTransaction={handleStartTransaction}
              onEndTransaction={handleEndTransaction}
              onAddNote={handleAddNote}
              onInvalid={message => showFeedback(message, 'error')}
            />
          )}

          <div className="brp-hint">
            {session.status === 'paused'
              ? 'Capture is paused — interactions, navigations, and elapsed think time are not recorded until you resume.'
              : 'Interact with the recording browser window — every click, fill, and navigation is captured here. Use the in-page toolbar to pause capture or pick verification elements.'}
          </div>

          {stepsFeedPanel}

          {(session.annotations?.length ?? 0) > 0 && (
            <div className="brp-warnings" data-testid="recording-annotations">
              <div className="brp-warnings-title">Console & network issues ({session.annotation_count ?? session.annotations!.length})</div>
              {(showAllIssues ? issueSummary.groups : issueSummary.groups.slice(0, 6)).map(group => (
                <div key={group.key} className={group.firstParty ? 'brp-warning' : 'brp-warning brp-warning-third-party'}>
                  <div className="brp-issue-heading">
                    [{group.kind}] {group.host || 'this page'} · {group.error}
                    {group.count > 1 && ` · ${group.count} times`}
                    {!group.firstParty && ' · third party'}
                  </div>
                  <div className="brp-issue-sample">{group.sample}</div>
                </div>
              ))}
              {issueSummary.groups.length > 6 && (
                <button type="button" className="rec-inline-action" onClick={() => setShowAllIssues(current => !current)}>
                  {showAllIssues ? 'Show fewer' : `Show all ${issueSummary.groups.length} kinds of issue`}
                </button>
              )}
              {issueSummary.cancelled.count > 0 && (
                <details className="brp-issues-cancelled">
                  <summary>
                    {issueSummary.cancelled.count === 1 ? '1 request' : `${issueSummary.cancelled.count} requests`} cancelled as the page moved on (net::ERR_ABORTED), usually analytics beacons
                  </summary>
                  <div>
                    {issueSummary.cancelled.hosts.slice(0, 12).join(', ')}
                    {issueSummary.cancelled.hosts.length > 12 && ` and ${issueSummary.cancelled.hosts.length - 12} more hosts`}
                  </div>
                </details>
              )}
            </div>
          )}

          {(session.warnings?.length ?? 0) > 0 && (
            <div className="brp-warnings">
              <div className="brp-warnings-title">Warnings</div>
              {session.warnings!.map((warning, idx) => (
                <div key={idx} className="brp-warning">{warning}</div>
              ))}
            </div>
          )}
        </>
      ) : (
        <div className={stopped ? 'brp-convert' : 'brp-failed-review'}>
          <RecordingReviewWorkspace
            header={reviewHeader}
            optionsStrip={reviewOptionsStrip}
            blockingNotice={previewBlockingCredentialCount > 0 ? {
              count: previewBlockingCredentialCount,
              targetTabId: 'credentials',
            } : (salesforceBlockingCredentials ? {
              count: Math.max(1, salesforceDeferredSecretCount || salesforceSecretRequirements.length),
              targetTabId: 'salesforce',
              label: 'Salesforce draft credential bindings need attention before saving.',
            } : null)}
            tabs={reviewTabs}
            activeTab={activeReviewTab}
            onTabChange={setActiveReviewTab}
            ariaLabel="Browser recording review"
            idPrefix={`browser-review-${sessionId}`}
          />
        </div>
      )}
      {unappliedParamPrompt && (
        <UnappliedParameterizationModal
          count={unappliedParamPrompt.count}
          clearsVerification={unappliedParamPrompt.clearsVerification}
          verificationWasCleared={unappliedParamPrompt.verificationWasCleared}
          applying={unappliedParamPrompt.applying}
          error={unappliedParamPrompt.error}
          onApplyChanges={() => { void handleConfirmApplyUnappliedParam() }}
          onSaveWithoutApplying={handleSaveWithoutApplyingParam}
          onCancel={() => setUnappliedParamPrompt(null)}
        />
      )}
      {secretsOpen && session?.project_id && (
        <LazyLoadBoundary dialog title="The shared assets dialog could not be loaded." onDismiss={() => setSecretsOpen(false)}>
          <Suspense fallback={null}>
            <SharedAssetsDialog projectId={session.project_id} section="secrets" onClose={() => setSecretsOpen(false)} />
          </Suspense>
        </LazyLoadBoundary>
      )}
    </div>
  )
}
