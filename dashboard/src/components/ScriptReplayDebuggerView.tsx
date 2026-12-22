import './ReplayPreflightCard.css'
import DebugSessionVariables from './DebugSessionVariables'
import { DebugParameterInspector } from './DebugParameterInspector'
import LiveTableSandboxEditor from './LiveTableSandboxEditor'
import LazyLoadBoundary from './LazyLoadBoundary'
import type { RequestResponseInspectorTab, ResponseActions } from './requestResponseInspectorModel'

import { scriptDataUsage, usesTableSteps } from './scriptDataUsageModel'
import { liveTableSandboxError, parseLiveTableSandboxSeeds } from './liveTableSandboxModel'
import TooltipButton from './ux/TooltipButton'
import PanelToggle from './ux/PanelToggle'
import { EditorPaneResizer } from './EditorWorkbenchRail'
import { executionLabel, eventLocation, isDebugHttpLikeProtocol, type DebugRunRecord } from './debuggerExperience'
import { formatScriptProtocolLabel } from './scriptEditorRuntimeSettingsModel'
import { DebugProfiles, DebugVariableWatches, DebugRunHistory, DebugBreakpointControls } from './DebuggerSessionTools'

import { DebugWaterfallPanel } from './DebugWaterfallPanel'
import { replayFrameForEvent } from './waterfall/replaySourceFrame'
import type { HTTP3UpgradeScope } from './HTTPVersionReplayEvidence'
import { debugContinuesAfterFailure, debugOverrideCount, debugRunIdError, hasActiveLiveTableSandboxSeeds, sessionVariablesError } from './scriptSidebarModel'
import type { OutlineModel } from './scriptOutlineModel'
import ScriptOutlineTree, { type OutlineDebug, type ScriptOutlineSelection } from './ScriptOutlineTree'
import { buildDebugOutline } from './debugOutlineModel'
import { DEFAULT_REPLAY_OPTIONS } from './scriptEditorState'
import { currentRuntimeLookup, type RuntimeInspectionMode } from './debugRuntimeState'
import { debugNextAction, debugNextRequestParts, previewTemplate, type PreviewSegment } from './debugNextRequest'
import InspectorHeaderTable from './InspectorHeaderTable'
import { isPasswordLikeFieldName, MASKED_VALUE } from './inspectorHeadersModel'
import { isCredentialLocatorName, isSensitiveCredentialPreviewHeader, isSensitiveCredentialPreviewName } from './credentialPreviewPolicy'
import { parameterUsages } from './parameterIntegrity'
import { formatParameterTypeLabel, parameterOptionLabel } from './parameterChoiceCopy'
import type { StepPosition } from './referenceScopeModel'
import { ParameterDefinitionGuide } from './ParameterDefinitionGuide'
import { useEngineConfigDefaults, useHttpProxyModeDefault } from './debugEngineDefaults'
import { hasPacingSessionOverride, promoteSessionOverrides, resetSessionOverride, sessionOverrideCount } from './debugSessionOverrides'
import { debugHttpRunConfiguration, debugPacingLabel, debugRetriesLabel, debugRunSourceLabel, debugSessionBaseURL, debugSessionOverridesLabel, debugThinkTimeLabel } from './debugRunConfigurationModel'
import TabList from './ux/TabList'
import type * as React from 'react'
import { lazy, memo, Suspense, useId, useMemo, useRef, useState, useEffect, useLayoutEffect } from 'react'
import type { ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { useVirtualizer, type VirtualItem } from '@tanstack/react-virtual'
import type {
  BrowserReplayEvent,
  BrowserReplayReport,
  ScriptDebugConcurrencyProgress,
  ScriptDebugLogEntry,
  ScriptDebugLogLevel,
  ScriptDebugSavedRunHeader,
  ScriptDebugSession,
  ScriptDebugAction,
  ScriptDebugBreakpoint,
  ReplayRuntimeSnapshot,
} from '../types/replay'
import {
  availableCapturedVUsers,
  concurrencyDebugProtocolUnsupportedReason,
  formatConcurrencyStopCondition,
  formatConcurrencyVUserLabel,
  isConcurrencySession,
} from './debugConcurrencyModel'
import type {
  ScriptConfig,
  ScriptDefinition,
  ScriptExtractorDefinition,
} from '../types/scripts'
import { DebugLogHighlightedText } from './SnapshotBodyPreview'
import type { IssueDetail } from './IssueDetailsDialog'
import type { CorrelationApplyResult, CorrelationExtractorRepair } from './scriptCorrelationRepair'
import {
  type AuthoringIssue,
} from './scriptAuthoringAssist'
import {
  debugBreakpointKey,
  debugParameterInputSource,
  formatDebugLeafSuffix,
  formatReplayDiagnosisCategory,
  highlightDebugLogRaw,
  isReplayTerminal,
  normalizeDebugPhase,
} from './scriptEditorReplayModel'
import {
  DEBUGGER_LAYOUT_LIMITS,
  type DebugRailRenderRow,
  formatDebugPhaseLabel,
  type ScriptPhaseActionRow,
} from './scriptEditorWorkbench'
import { formatReplayTime, parseReplayVariablesText } from './scriptEditorUtils'
import { sanitizeDownloadName } from './scriptEditorHelpers'
import type {
  ReplayActivityItem,
  ReplayOptionsState,
  ReplayScreenshotSelection,
  ScriptEditorStateSetter,
} from './scriptEditorState'
import { matchesDebugVUserFilter, type DebuggerTab, type useScriptReplayDebuggerController } from './useScriptReplayDebuggerController'
import { dashboardZoom } from './ux/floatingPlacement'
import { formatDateTime as formatDisplayDateTime } from '../utils/dateTime'
import { DEBUGGER_REDACTION_NOTE, RUN_EVIDENCE_REDACTION_LABEL, RUN_EVIDENCE_REDACTION_OFF_SUMMARY } from './runEvidenceRedactionCopy'

// The Request/Response inspector and its header, correlation and network
// tables load with the first selected step, keeping them out of the
// ScriptEditor chunk.
const RequestResponseInspector = lazy(() => import('./RequestResponseInspector'))
// The session runtime overrides editor loads when Debug options first opens.
const DebugSessionOverridesPanel = lazy(() => import('./DebugSessionOverridesPanel'))
const DebugSessionOverrideRunRows = lazy(() => import('./DebugSessionOverrideRunRows'))

const DEBUG_LOG_LEVELS: ScriptDebugLogLevel[] = ['error', 'warn', 'info', 'debug', 'trace']
const DEBUG_LOG_VIRTUALIZE_THRESHOLD = 100

const DebugConsoleLogEntry = memo(function DebugConsoleLogEntry({ entry }: { entry: ScriptDebugLogEntry }) {
  const location = entry.phase ? `${entry.phase} ${(entry.action_index ?? 0) + 1}` : null
  const highlightedRaw = useMemo(() => highlightDebugLogRaw(entry.raw || ''), [entry.raw])
  return (
    <>
      <span className="debug-log-summary">
        <span className="debug-log-timestamp">[{formatReplayTime(entry.timestamp)}]</span>{' '}
        <span className={`debug-log-level level-${entry.level}`}>{entry.level.toUpperCase()}</span>{' '}
        {entry.vuser_id != null && <><span className="debug-log-vuser">[{formatConcurrencyVUserLabel(entry.vuser_id)}]</span>{' '}</>}
        <span className="debug-log-category">{entry.category}</span>
        {location && <> <span className="debug-log-location">{location}</span></>}{' '}
        <span className="debug-log-message">{entry.message}</span>
      </span>
      {entry.raw && (
        <span className="debug-log-raw">
          {'\n'}
          {highlightedRaw.tokens.map((token, tokenIndex) => (
            <span key={`${entry.id}-raw-${tokenIndex}`} className={`debug-log-token token-${token.kind}`}>{token.text}</span>
          ))}
          {highlightedRaw.plainRemainder && <span className="debug-log-unhighlighted">{highlightedRaw.plainRemainder}</span>}
          {highlightedRaw.omittedCharCount > 0 && (
            <span className="debug-log-omission">{`\n… ${highlightedRaw.omittedCharCount.toLocaleString()} characters omitted from display; use Copy or Download for complete output.`}</span>
          )}
        </span>
      )}
    </>
  )
})

const DebugConcurrencyStatusStrip = lazy(() => import('./DebugConcurrencyStatusStrip'))
type ReplayActionEvent = BrowserReplayEvent
type ReplayDebuggerController = ReturnType<typeof useScriptReplayDebuggerController>

interface ReplayVariableTimelineEntry {
  action: string
  index: number
  key: string
  name: string
  next: string
  previous?: string
}

export type { ResponseActions } from './requestResponseInspectorModel'

export interface ScriptReplayDebuggerViewProps {
  /** The debugger's run controls (Step, Continue, Stop…), drawn first in the session bar. */
  sessionControls?: ReactNode
  /** Checks & readiness popover content, drawn inside the Checks & readiness popover. */
  readinessPopover?: ReactNode
  /** Visual status mark for the Checks & readiness trigger button. */
  readinessTone?: 'ok' | 'warn' | 'bad'
  /** Tooltip summary for the Checks & readiness trigger button. */
  readinessSummary?: string
  onCloseEditor?: () => void
  onOpenHistory?: () => void
  /** Hides in-bar History/Close editor when hosted under the global topbar. */
  hideFrameActions?: boolean
  /** Incremented by the topbar issues trigger to expand the bottom dock. */
  dockExpandNonce?: number
  runHistory: DebugRunRecord[]
  runRecord: Omit<DebugRunRecord, 'report'> | null
  savedRuns?: readonly ScriptDebugSavedRunHeader[]
  canEditSavedRuns?: boolean
  savedRunDiffRecords?: Readonly<Record<string, DebugRunRecord>>
  loadingSavedRunDiffId?: string | null
  savedRunDiffError?: string
  onLoadSavedRunForDiff?: (runId: string) => Promise<void> | void
  seedVariables: Record<string, string>
  followExecution: boolean
  onFollowExecution: (enabled: boolean) => void
  onUpdateBreakpoints: (next: ScriptDebugBreakpoint[]) => Promise<void>
  actionProblemRows: Array<{ issue: AuthoringIssue; row: ScriptPhaseActionRow }>
  addExtractorDefinition: (
    actionIndex: number,
    extractor: ScriptExtractorDefinition,
    repair?: CorrelationExtractorRepair | Partial<StepPosition> | null,
    step?: Partial<StepPosition> | null,
  ) => CorrelationApplyResult
  onAddExtractor?: (
    actionIndex: number,
    extractor: ScriptExtractorDefinition,
    repair?: CorrelationExtractorRepair | Partial<StepPosition> | null,
    step?: Partial<StepPosition> | null,
  ) => CorrelationApplyResult | void
  /** Active center tab / workspace identifier (e.g. 'debug-summary' vs 'action-list'). */
  activeWorkspace?: string
  /** Replaces a replayed step's extractor in place (the inspector's failing-extractor tester): true when it did, else why not. */
  replaceExtractorDefinition?: (event: ReplayActionEvent, name: string, extractor: Pick<ScriptExtractorDefinition, 'source' | 'type' | 'expression'>) => true | string
  applyReplaySuggestedLocator: (event: ReplayActionEvent, locator: string) => void
  breakpointSummary: string
  browserReplaySession: ScriptDebugSession | null
  clearDebugBreakpoints: () => Promise<void>
  controller: ReplayDebuggerController
  copiedReplaySnapshotSection: string | null
  debugActionRows: ScriptPhaseActionRow[]
  /** The Author outline: Debug's sidebar is the same tree, with breakpoints and run status. */
  debugOutline: OutlineModel
  /** The outline state Debug shares with Author: its selection, problem flags and markers. */
  outlineSelection: ScriptOutlineSelection | null
  outlineResetKey: string
  outlineHasIssue: (row: ScriptPhaseActionRow) => boolean
  outlineShowMarkers: boolean
  onOutlineShowMarkersChange: (show: boolean) => void
  debugBreakpointKeys: Set<string>
  /** The breakpoint keys plus each action holding a breakpoint anywhere in it, for the outline's flags. */
  outlineBreakpointKeys: Set<string>
  debugDetailHost?: HTMLDivElement | null
  debuggerWorkbench: ReactNode
  error: string
  expandedReplayBrowserArtifacts: Record<string, boolean>
  expandedReplayEvent: number | null
  exportGeneratedTextFile: (content: string, filename: string, savedMessage?: string) => Promise<void>
  handleCopyReplaySnapshotSection: (key: string, value: string) => Promise<void>
  handleValidateScript: () => Promise<void>
  isBrowserScript: boolean
  jsonParseMessage: string
  canEditAction?: (event: BrowserReplayEvent) => boolean
  onEditAction?: (event: BrowserReplayEvent) => void
  canRevealInScript?: (event: BrowserReplayEvent) => boolean
  onRevealInScript?: (event: BrowserReplayEvent) => void
  onEditReplayAction: (event: BrowserReplayEvent) => void
  onEditParameterDefinition: (name: string) => void
  onActivateDebug: () => void
  onOpenRequestResponse?: () => void
  onOpenRuntimeSettings?: () => void
  /** Opens the debug Summary's Recording diff (the run compared with a recording); absent when it cannot be reached. */
  onCompareWithRecording?: () => void
  onSelectProblemAction: (row: ScriptPhaseActionRow) => void
  additionalIssues?: IssueDetail[]
  onSelectAdditionalIssue?: (issue: IssueDetail) => void
  /**
   * The steps whose execution blockers refuse a run, listed first under
   * "Blocking replay (N)", each opened in Author (onSelectAdditionalIssue) or
   * deleted from the draft. Their rows are left out of additionalIssues' list.
   */
  replayBlockers?: Array<IssueDetail & { onDelete: () => void }>
  problemCount: number
  projectId?: string
  replayActivity: ReplayActivityItem[]
  replayFailingEvent: BrowserReplayEvent | null
  replayFailingEventIndex: number
  replaying: boolean
  replayLatestActivity?: ReplayActivityItem
  replayOptions: ReplayOptionsState
  replayReport: BrowserReplayReport | null
  replayEditableActionsKey: string | null
  currentEditableActionsKey: string | null
  replayVariableDiffs: Array<Record<string, { previous?: string; next: string }>>
  replayVariableInspector: Record<string, string> | null
  currentRuntimeSnapshot: ReplayRuntimeSnapshot | null
  currentRuntimeReason: string
  canInspectRuntimeFrame: (frame: ReplayRuntimeSnapshot['frames'][number]) => boolean
  onInspectRuntimeFrame: (frame: ReplayRuntimeSnapshot['frames'][number]) => void
  runtimeInspectionMode: RuntimeInspectionMode
  onRuntimeInspectionMode: (mode: RuntimeInspectionMode) => void
  runtimeVariablesUnavailable?: boolean
  /** The start request is out and no session is admitted yet: nothing runs until the controller answers. */
  replayStartPending?: boolean
  replayVariableTimeline: ReplayVariableTimelineEntry[]
  saving: boolean
  /** Which policies an event's request can switch to auto+h3: its own, the script default, or both. */
  http3UpgradeScopes?: (event: BrowserReplayEvent) => HTTP3UpgradeScope[]
  onSwitchToHTTP3Upgrade?: (event: BrowserReplayEvent, scope: HTTP3UpgradeScope) => void
  script: ScriptDefinition
  /** What text selected in a step's replayed response can become, for that step. */
  responseActions?: ResponseActions
  scriptId?: string | null
  scriptLevelIssues: AuthoringIssue[]
  selectedOutlineParameterName: string | null
  selectOutlineParameter: (parameterName: string) => void
  /** Selects a parameter for the Debug inspector without leaving the debugger. */
  onSelectDebugParameter: (parameterName: string) => void
  parameterReferenceCounts: Map<string, number>
  onSelectDebugItem: (item: DebugRailRenderRow, hasEvidence: boolean) => void
  setBreakOnFailure: (enabled: boolean) => Promise<void>
  setExpandedReplayEvent: ScriptEditorStateSetter<number | null>
  setReplayOptions: ScriptEditorStateSetter<ReplayOptionsState>
  setReplayScreenshotSelection: ScriptEditorStateSetter<ReplayScreenshotSelection | null>
  setSequenceChildBreakpoints: (phase: string, actionIndex: number, requestCount: number, enabled: boolean) => Promise<void>
  toggleDebugBreakpoint: (phase: string, actionIndex: number, requestIndex?: number) => Promise<void>
  toggleReplayBrowserArtifact: (key: string, expanded: boolean) => void
  toggleStepPathBreakpoint: (phase: string, actionIndex: number, stepPath: string[]) => Promise<void>
  validating: boolean
  warnings: string[]
  companionHelpContent?: ReactNode
  companionAgentContent?: ReactNode
  /** A debug run sends the script body (unsaved edits, never saved, or no stored revision to pin), with session overrides on top. */
  scriptHasUnsavedEdits?: boolean
  /** Applies a config edit through the Author edit path (marks the script modified). */
  onPromoteSessionOverrides?: (update: (config: ScriptConfig) => ScriptConfig) => void
  /** Set while Promote cannot write safely (unapplied or invalid Source edits would drop it). */
  promoteSessionOverridesBlockedReason?: string
  concurrencyProgress?: ScriptDebugConcurrencyProgress | null
  onStopReplay?: () => void
  onSelectDebugHelpOption?: (optionKey: string | null) => void
}

function DebugOptionDisclosure({
  title,
  badge,
  badgeTone,
  autoOpen,
  resetVersion,
  testId,
  children,
}: {
  title: string
  badge: string
  badgeTone?: 'override' | 'danger'
  autoOpen: boolean
  resetVersion?: number
  testId?: string
  children: ReactNode
}) {
  const [open, setOpen] = useState(autoOpen)
  const prevAutoOpenRef = useRef(autoOpen)
  const prevResetRef = useRef(resetVersion)
  useEffect(() => {
    if (resetVersion !== prevResetRef.current) {
      prevResetRef.current = resetVersion
      prevAutoOpenRef.current = autoOpen
      setOpen(autoOpen)
      return
    }
    if (autoOpen && !prevAutoOpenRef.current) setOpen(true)
    prevAutoOpenRef.current = autoOpen
  }, [autoOpen, resetVersion])
  return (
    <details
      className="debugger-popover-section"
      data-testid={testId}
      open={open}
      onToggle={event => {
        if (event.target === event.currentTarget) setOpen(event.currentTarget.open)
      }}
    >
      <summary>
        <span className="debugger-popover-section-title">{title}</span>
        <span className={`ux-type-chip${badgeTone ? ` ux-type-chip--${badgeTone}` : ''}`}>{badge}</span>
      </summary>
      <div className="debugger-popover-section-body">
        {children}
      </div>
    </details>
  )
}

export function ScriptReplayDebuggerView({
  sessionControls,
  readinessPopover,
  readinessTone,
  readinessSummary,
  onCloseEditor,
  onOpenHistory,
  hideFrameActions = false,
  dockExpandNonce = 0,
  runHistory,
  runRecord,
  savedRuns,
  canEditSavedRuns = true,
  savedRunDiffRecords,
  loadingSavedRunDiffId = null,
  savedRunDiffError = '',
  onLoadSavedRunForDiff,
  seedVariables, followExecution, onFollowExecution, onUpdateBreakpoints,
  actionProblemRows,
  addExtractorDefinition,
  onAddExtractor,
  activeWorkspace,
  replaceExtractorDefinition,
  breakpointSummary,
  browserReplaySession,
  clearDebugBreakpoints,
  controller,
  copiedReplaySnapshotSection,
  debugActionRows,
  debugOutline,
  outlineSelection,
  outlineResetKey,
  outlineHasIssue,
  outlineShowMarkers,
  onOutlineShowMarkersChange,
  debugBreakpointKeys,
  outlineBreakpointKeys,
  debugDetailHost,
  debuggerWorkbench,
  error,
  exportGeneratedTextFile,
  handleCopyReplaySnapshotSection,
  handleValidateScript,
  isBrowserScript,
  jsonParseMessage,
  canRevealInScript,
  onRevealInScript,
  canEditAction,
  onEditAction,
  onEditReplayAction,
  http3UpgradeScopes,
  onSwitchToHTTP3Upgrade,
  onActivateDebug,
  onOpenRequestResponse,
  onOpenRuntimeSettings,
  onCompareWithRecording,
  onSelectProblemAction,
  additionalIssues = [],
  onSelectAdditionalIssue,
  replayBlockers = [],
  problemCount,
  projectId,
  replayActivity,
  replayFailingEvent,
  replayFailingEventIndex,
  replaying,
  replayLatestActivity,
  replayOptions,
  replayReport,
  replayEditableActionsKey,
  currentEditableActionsKey,
  replayVariableDiffs,
  replayVariableInspector,
  runtimeVariablesUnavailable = false,
  replayStartPending = false,
  currentRuntimeSnapshot, currentRuntimeReason, runtimeInspectionMode, onRuntimeInspectionMode, canInspectRuntimeFrame, onInspectRuntimeFrame,
  replayVariableTimeline,
  saving,
  script,
  responseActions,
  scriptId,
  scriptLevelIssues,
  selectedOutlineParameterName,
  onEditParameterDefinition,
  selectOutlineParameter,
  onSelectDebugParameter,
  onSelectDebugItem,
  setBreakOnFailure,
  setExpandedReplayEvent,
  setReplayOptions,
  setReplayScreenshotSelection,
  setSequenceChildBreakpoints,
  toggleDebugBreakpoint,
  toggleStepPathBreakpoint,
  validating,
  warnings,
  companionHelpContent,
  companionAgentContent,
  scriptHasUnsavedEdits = !scriptId,
  onPromoteSessionOverrides,
  promoteSessionOverridesBlockedReason,
  concurrencyProgress,
  onStopReplay,
  onSelectDebugHelpOption,
}: ScriptReplayDebuggerViewProps) {
  // The Base URL applies only to relative action targets.
  const absoluteTargetCount = [...(script.init || []), ...(script.actions || []), ...(script.teardown || [])].filter(action => /^https?:\/\//i.test(action.target || "")).length
  const [inspectorRetryCount, setInspectorRetryCount] = useState(0)
  const [sessionVariablesResetVersion, setSessionVariablesResetVersion] = useState(0)
  const [variableTimelineLimit, setVariableTimelineLimit] = useState(100)
  const [problemRowsLimit, setProblemRowsLimit] = useState(100)
  const InspectorComponent = useMemo(
    () => (inspectorRetryCount === 0 ? RequestResponseInspector : lazy(() => import('./RequestResponseInspector'))),
    [inspectorRetryCount],
  )
  useEffect(() => {
    void import('./RequestResponseInspector').catch(() => {})
    if (import.meta.env.MODE === 'test') {
      void import('./DebugConcurrencyStatusStrip').catch(() => {})
    }
  }, [])
  const {
    activeDebuggerResize,
    currentDebugAction,
    currentDebugActionKey,
    currentDebugAncestorKeys,
    currentDebugStepKey,
    debugBreakpoints,
    debuggerRailCollapsed,
    debugDetailCollapsed,
    setDebuggerRailCollapsed,
    resetDebuggerPaneSize,
    narrowPane,
    debugEvents,
    debugFilteredLogs,
    debuggerBottomHeight,
    debuggerBottomMaximumHeight,
    debuggerBottomTab,
    debuggerRailWidth,
    debuggerReadinessOpen,
    debuggerReadinessRef,
    debuggerSettingsOpen,
    debuggerSettingsRef,
    debuggerStatusState,
    debuggerTab,
    debuggerVarsWidth,
    debuggerVarsActualWidth,
    debuggerVarsMaximumWidth,
    setDebuggerDetailElement,
    debugRailFilter,
    debugRawAutoScroll,
    debugRawLevel,
    debugRawOutputRef,
    debugRawOutputText,
    debugRawSearch,
    debugVUserFilter,
    debugRowPositionByKey,
    effectiveExpandedDebugSequences,
    eventIndexByLocation,
    eventsByStepPath,
    handleDebuggerResizeKeyDown,
    selectedReplayEvent,
    selectedReplayEventIndex,
    setDebugDetailCollapsed,
    setNarrowPane,
    setDebuggerBottomTab,
    setDebuggerReadinessOpen,
    setDebuggerSettingsOpen,
    setDebuggerTab,
    setDebugRailFilter,
    setDebugRawAutoScroll,
    setDebugRawClearedAt,
    setDebugRawLevel,
    setDebugRawSearch,
    setDebugVUserFilter,
    startDebuggerDrag,
    toggleDebugSequenceExpanded,
  } = controller
  const virtualizeDebugLogs = debugFilteredLogs.length > DEBUG_LOG_VIRTUALIZE_THRESHOLD
  const debugLogVirtualizer = useVirtualizer({
    count: debugFilteredLogs.length,
    enabled: virtualizeDebugLogs && debuggerBottomTab === 'console',
    estimateSize: () => 46,
    getScrollElement: () => debugRawOutputRef.current,
    overscan: 12,
  })
  const debugLogsToRender: Array<{ entry: ScriptDebugLogEntry; virtualItem: VirtualItem | null }> = virtualizeDebugLogs
    ? debugLogVirtualizer.getVirtualItems().map(virtualItem => ({ entry: debugFilteredLogs[virtualItem.index], virtualItem }))
    : debugFilteredLogs.map(entry => ({ entry, virtualItem: null }))
  const isReplayPaused = browserReplaySession?.status === 'paused'
  const replayTerminal = isReplayTerminal(replayReport, replaying, browserReplaySession)
  const replayMatchesCurrentScript = replayEditableActionsKey !== null &&
    currentEditableActionsKey !== null &&
    replayEditableActionsKey === currentEditableActionsKey
  const dataUsage = useMemo(() => scriptDataUsage(script), [script])
  const debugRowPositionByEventIndex = useMemo(() => {
    const exact = new Map<string, number>()
    const byIndex = new Map<number, number>()
    debugEvents.forEach((ev, idx) => {
      if (ev.event_index == null) return
      if (ev.vuser_id != null) {
        const key = `${ev.event_index}:${ev.vuser_id}`
        if (!exact.has(key)) exact.set(key, idx)
      }
      if (!byIndex.has(ev.event_index)) byIndex.set(ev.event_index, idx)
    })
    return { exact, byIndex }
  }, [debugEvents])
  const hasLiveTableSteps = useMemo(() => dataUsage.some(usesTableSteps), [dataUsage])

  // Opening Debug options focuses its first visible control.
  useEffect(() => {
    if (debuggerSettingsOpen) debuggerSettingsRef.current?.querySelector<HTMLInputElement>('input')?.focus()
  }, [debuggerSettingsOpen, debuggerSettingsRef])
  const variablesError = sessionVariablesError(replayOptions.variablesText)
  const runIdError = debugRunIdError(replayOptions.runId)
  const sandboxError = liveTableSandboxError(replayOptions.liveTableSeedsText)
  const optionsError = variablesError || runIdError || sandboxError
  const sessionVariableCount = useMemo(() => {
    if (variablesError) return 0
    try { return Object.keys(parseReplayVariablesText(replayOptions.variablesText) || {}).length } catch { return 0 }
  }, [replayOptions.variablesText, variablesError])
  const sandboxSeedCount = useMemo(() => {
    if (sandboxError) return 0
    try { return parseLiveTableSandboxSeeds(replayOptions.liveTableSeedsText).length } catch { return 0 }
  }, [replayOptions.liveTableSeedsText, sandboxError])
  const showLiveTableSection = hasLiveTableSteps || hasActiveLiveTableSandboxSeeds(replayOptions.liveTableSeedsText)
  const showHarSection = script.protocol === 'browser' || isDebugHttpLikeProtocol(script.protocol)
  const harCustom = (replayOptions.harBodies || 'none') !== 'none'
    || (replayOptions.harRedirects ?? true) !== true
    || (replayOptions.harTimings ?? true) !== true
    || (replayOptions.networkTrace ?? true) !== true
    || Boolean(replayOptions.harBodies && replayOptions.harBodies !== 'none' && ((replayOptions.harMaxBodyBytes || 65536) !== 65536 || (replayOptions.harMaxTotalBodyBytes || 4194304) !== 4194304))
  const hasCustomIdentity = Boolean(replayOptions.runId.trim() || replayOptions.groupName.trim())

  const readinessSummaryId = useId()
  const debuggerShellRef = useRef<HTMLDivElement | null>(null)
  const sessionBarRef = useRef<HTMLDivElement | null>(null)
  const [popoverAnchor, setPopoverAnchor] = useState<{ key: 'settings' | 'readiness'; style: React.CSSProperties } | undefined>(undefined)
  useLayoutEffect(() => {
    const activeKey: 'settings' | 'readiness' | null = debuggerSettingsOpen
      ? 'settings'
      : debuggerReadinessOpen
        ? 'readiness'
        : null
    const activePopover = activeKey === 'settings'
      ? debuggerSettingsRef.current
      : activeKey === 'readiness'
        ? debuggerReadinessRef.current
        : null
    const activeTrigger = activeKey === 'settings'
      ? controller.debuggerSettingsBtnRef.current
      : activeKey === 'readiness'
        ? controller.debuggerReadinessBtnRef.current
        : null
    const shell = debuggerShellRef.current
    if (!activeKey || !activePopover || !activeTrigger || !shell) {
      setPopoverAnchor(undefined)
      return
    }
    const updateAnchor = () => {
      const rawZoom = dashboardZoom()
      const zoom = Number.isFinite(rawZoom) && rawZoom > 0 ? rawZoom : 1
      const shellRect = shell.getBoundingClientRect()
      const shellWidth = shell.clientWidth || shellRect.width / zoom
      if (shellWidth <= 0) return
      const shellHeight = shell.clientHeight || shellRect.height / zoom
      const barRect = sessionBarRef.current?.getBoundingClientRect()
      const triggerRect = activeTrigger.getBoundingClientRect()
      const popoverRect = activePopover.getBoundingClientRect()
      const rawTop = Math.max(44, Math.round(((barRect ? barRect.bottom : triggerRect.bottom) - shellRect.top) / zoom + 6))
      const top = shellHeight > 120 ? Math.min(rawTop, Math.max(44, Math.floor(shellHeight - 120))) : rawTop
      const availableInShell = shellHeight > 0 ? Math.max(96, Math.floor(shellHeight - top - 12)) : 0
      const viewportHeightLocal = window.innerHeight / zoom
      const availableInViewport = viewportHeightLocal > 0
        ? Math.max(96, Math.min(Math.floor(viewportHeightLocal * 0.76), Math.floor((window.innerHeight - shellRect.top) / zoom - top - 12)))
        : 0
      const maxH = availableInShell > 0 && availableInViewport > 0
        ? Math.min(availableInShell, availableInViewport)
        : availableInShell || availableInViewport
      const clampedDesiredLeft = Math.max(12, Math.round((triggerRect.left - shellRect.left) / zoom))
      const popoverWidth = activePopover.offsetWidth || popoverRect.width / zoom
      setPopoverAnchor(prev => {
        const wasRightPinned = prev?.key === activeKey && prev.style.right === '12px'
        const shouldRightPin = wasRightPinned
          ? clampedDesiredLeft + popoverWidth + 32 > shellWidth
          : clampedDesiredLeft + popoverWidth + 12 > shellWidth
        const nextTop = `${top}px`
        const nextLeft = shouldRightPin ? 'auto' : `${clampedDesiredLeft}px`
        const nextRight = shouldRightPin ? '12px' : 'auto'
        const nextMaxHeight = maxH > 0 ? `${maxH}px` : undefined
        if (
          prev?.key === activeKey &&
          prev.style.top === nextTop &&
          prev.style.left === nextLeft &&
          prev.style.right === nextRight &&
          prev.style.maxHeight === nextMaxHeight
        ) {
          return prev
        }
        return {
          key: activeKey,
          style: { top: nextTop, left: nextLeft, right: nextRight, ...(nextMaxHeight ? { maxHeight: nextMaxHeight } : {}) },
        }
      })
    }
    updateAnchor()
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(updateAnchor)
    observer?.observe(activePopover)
    observer?.observe(activeTrigger)
    observer?.observe(shell)
    if (sessionBarRef.current) {
      observer?.observe(sessionBarRef.current)
      if (sessionBarRef.current.firstElementChild) observer?.observe(sessionBarRef.current.firstElementChild)
    }
    const rootStyleObserver = typeof MutationObserver === 'undefined' || typeof document === 'undefined'
      ? null
      : new MutationObserver(updateAnchor)
    rootStyleObserver?.observe(document.documentElement, { attributes: true, attributeFilter: ['style'] })
    window.addEventListener('resize', updateAnchor)
    return () => {
      observer?.disconnect()
      rootStyleObserver?.disconnect()
      window.removeEventListener('resize', updateAnchor)
    }
  }, [controller.debuggerReadinessBtnRef, controller.debuggerSettingsBtnRef, debuggerReadinessOpen, debuggerReadinessRef, debuggerSettingsOpen, debuggerSettingsRef])
  // What a test run of this script does after a failure, for the default choice.
  const testRunContinues = debugContinuesAfterFailure({ afterFailure: 'test-run' }, script)
  const [dockCollapsed, setDockCollapsed] = useState(true)
  useEffect(() => {
    if (dockExpandNonce > 0) setDockCollapsed(false)
  }, [dockExpandNonce])
  const debugTabButtonRefs = useRef<Partial<Record<DebuggerTab, HTMLButtonElement | null>>>({})
  useEffect(() => {
    debugTabButtonRefs.current[debuggerTab]?.scrollIntoView?.({ block: 'nearest', inline: 'nearest', container: 'nearest' } as ScrollIntoViewOptions)
  }, [debuggerTab])
  const effectiveAddExtractor = useMemo(
    () => (
      actionIndex: number,
      extractor: ScriptExtractorDefinition,
      repair?: CorrelationExtractorRepair | Partial<StepPosition> | null,
      step?: Partial<StepPosition> | null,
    ): CorrelationApplyResult => {
      if (onAddExtractor) {
        const res = onAddExtractor(actionIndex, extractor, repair, step)
        if (res) return res
      }
      return addExtractorDefinition(actionIndex, extractor, repair, step)
    },
    [addExtractorDefinition, onAddExtractor],
  )
  const prevActiveWorkspaceRef = useRef(activeWorkspace)
  useEffect(() => {
    if (prevActiveWorkspaceRef.current !== activeWorkspace) {
      prevActiveWorkspaceRef.current = activeWorkspace
      if (activeWorkspace === 'debug-summary' || activeWorkspace === 'saved-runs') {
        setDockCollapsed(true)
      }
    }
  }, [activeWorkspace])
  const [rawLogs, setRawLogs] = useState(false)
  const [breakpointsPending, setBreakpointsPending] = useState(false)
  const [variablesSubtab, setVariablesSubtab] = useState<'values' | 'sources'>('values')
  // The Request/Response sub-tab stays put while another action is selected.
  const [inspectorTab, setInspectorTab] = useState<RequestResponseInspectorTab>('response')
  const runtimeFailures = debugEvents.map((event, index) => ({ event, index })).filter(({ event }) => !event.success)
  // Until the controller admits a session, the start is only being checked.
  const startPending = replaying && replayStartPending && !browserReplaySession
  const concurrencyConfig = browserReplaySession?.concurrency?.config || runRecord?.concurrency || null
  const multiVUser = isConcurrencySession(browserReplaySession, runRecord?.concurrency)
  const concurrencyLive = multiVUser && replaying
  const pacingProtocolSupported = !concurrencyDebugProtocolUnsupportedReason(script.protocol)
  const allowPacingOverrides = multiVUser || (pacingProtocolSupported && hasPacingSessionOverride(replayOptions.runtimeOverrides))
  const capturedVUsers = useMemo(
    () => (multiVUser ? availableCapturedVUsers(debugEvents, browserReplaySession?.logs) : []),
    [browserReplaySession?.logs, debugEvents, multiVUser],
  )
  const { timelineEvents, timelineEventIndices } = useMemo(() => {
    if (!multiVUser || debugVUserFilter === 'all') {
      return { timelineEvents: debugEvents, timelineEventIndices: undefined }
    }
    const nextEvents: BrowserReplayEvent[] = []
    const nextIndices: number[] = []
    debugEvents.forEach((ev, index) => {
      if (matchesDebugVUserFilter(ev.vuser_id, debugVUserFilter)) {
        nextEvents.push(ev)
        nextIndices.push(index)
      }
    })
    return { timelineEvents: nextEvents, timelineEventIndices: nextIndices }
  }, [debugEvents, debugVUserFilter, multiVUser])
  const vuserFilterSelectValue = Array.isArray(debugVUserFilter)
    ? `group:${debugVUserFilter.join(',')}`
    : debugVUserFilter === 'all'
      ? 'all'
      : String(debugVUserFilter)
  const vuserFilterGroupLabel = Array.isArray(debugVUserFilter) && debugVUserFilter.length > 0
    ? `Affected (${debugVUserFilter.map(id => formatConcurrencyVUserLabel(id)).join(', ')})`
    : ''
  const activeConcurrencyProgress = concurrencyProgress ?? browserReplaySession?.concurrency?.progress ?? null
  const concurrencySummaryErrors = browserReplaySession?.concurrency?.summary?.error_groups || []
  const statusText = multiVUser && replaying && activeConcurrencyProgress
    ? `${activeConcurrencyProgress.phase === 'stopping' ? 'Stopping multi-VUser run' : 'Running multi-VUser debug'} · ${activeConcurrencyProgress.active_vusers} of ${activeConcurrencyProgress.planned_vusers} VUsers active`
    : executionLabel(replaying, browserReplaySession, replayReport, startPending)
  // Shown beside Debug options, except while a run is live and the step controls need the room; the button's tooltip always carries it.
  const sessionOverrides = sessionOverrideCount(replayOptions.runtimeOverrides, allowPacingOverrides)
  const activeSummarySessionOverrides = sessionOverrideCount(replayOptions.runtimeOverrides, multiVUser)
  const debugOptionsSummary = multiVUser && concurrencyConfig
    ? `${concurrencyConfig.vusers} VUsers · ${formatConcurrencyStopCondition(concurrencyConfig)} · ${concurrencyConfig.think_time === 'ignore' ? 'Think time ignored' : 'Script think time'} · ${replayOptions.logLevel} logging · ${debugContinuesAfterFailure(replayOptions, script) ? 'Continues' : 'Stops'} after a failure${activeSummarySessionOverrides ? ` · ${activeSummarySessionOverrides} session ${activeSummarySessionOverrides === 1 ? 'override' : 'overrides'}` : ''}`
    : `1 VUser · ${replayOptions.ignoreThinkTime ? 'Think time ignored' : 'Script think time'} · ${replayOptions.logLevel} logging${replayOptions.startPaused ? ' · Start paused' : ''} · ${debugContinuesAfterFailure(replayOptions, script) ? 'Continues' : 'Stops'} after a failure${activeSummarySessionOverrides ? ` · ${activeSummarySessionOverrides} session ${activeSummarySessionOverrides === 1 ? 'override' : 'overrides'}` : ''}`
  const engineDefaults = useEngineConfigDefaults()
  const httpProxyModeDefault = useHttpProxyModeDefault()
  // What the shown run applied: the recorded run's session overrides, else the next run's.
  const runConfigLayers = { session: runRecord ? runRecord.options.runtimeOverrides : replayOptions.runtimeOverrides, script: script.config, engine: engineDefaults, httpProxyModeDefault }
  const runConfigAllowPacingOverrides = multiVUser
  const promoteToScript = onPromoteSessionOverrides ? () => {
    // Nothing is written, so nothing is cleared: the overrides stay until the Source edits are applied or reset.
    if (promoteSessionOverridesBlockedReason) return 0
    const draft = replayOptions.runtimeOverrides
    const { promoted } = promoteSessionOverrides(script.config, draft, allowPacingOverrides)
    if (promoted.length === 0) return 0
    onPromoteSessionOverrides(config => promoteSessionOverrides(config, draft, allowPacingOverrides).config)
    setReplayOptions(prev => ({ ...prev, runtimeOverrides: promoted.reduce(resetSessionOverride, prev.runtimeOverrides) }))
    return promoted.length
  } : undefined
  const jumpToEvent = (index: number) => { onSelectDebugHelpOption?.(null); setExpandedReplayEvent(index); setDebuggerTab(current => (current === 'help' || current === 'agent' || current === 'run-config' ? current : 'variables')); onOpenRequestResponse?.(); setDebugDetailCollapsed(false); setNarrowPane('editor') }
  const debugOutlineState = useMemo(() => buildDebugOutline({
    events: debugEvents,
    eventIndexByLocation,
    eventsByStepPath,
    breakpoints: debugBreakpoints,
    breakpointKeys: debugBreakpointKeys,
    currentActionKey: currentDebugActionKey,
    currentStepKey: currentDebugStepKey,
    currentAncestorKeys: currentDebugAncestorKeys,
    terminal: replayTerminal,
  }), [currentDebugActionKey, currentDebugAncestorKeys, currentDebugStepKey, debugBreakpointKeys, debugBreakpoints, debugEvents, eventIndexByLocation, eventsByStepPath, replayTerminal])
  const debugOutlineOverlay = useMemo<OutlineDebug>(() => ({
    breakpoint: debugOutlineState.breakpoint,
    status: debugOutlineState.status,
    breakpointsDisabledReason: concurrencyLive ? 'Not available for a multi-VUser run' : undefined,
    onToggleBreakpoint: row => {
      if (concurrencyLive) return
      const target = debugOutlineState.breakpointTarget(row)
      if (!target) return
      if ('requests' in target) void setSequenceChildBreakpoints(target.phase, target.actionIndex, target.requests, target.set)
      else if ('stepPath' in target) void toggleStepPathBreakpoint(target.phase, target.actionIndex, target.stepPath)
      else void toggleDebugBreakpoint(target.phase, target.actionIndex, target.requestIndex)
    },
  }), [concurrencyLive, debugOutlineState, setSequenceChildBreakpoints, toggleDebugBreakpoint, toggleStepPathBreakpoint])
  // The outline marks the step whose evidence is open (the run's step while
  // following execution); otherwise the step selected in either workspace.
  const debugOutlineSelection = useMemo<ScriptOutlineSelection | null>(() => {
    if (!selectedReplayEvent || typeof selectedReplayEvent.action_index !== 'number') return outlineSelection
    const stepPath = selectedReplayEvent.step_path?.length
      ? selectedReplayEvent.step_path
      : selectedReplayEvent.request_index != null
        ? [`requests[${selectedReplayEvent.request_index}]`]
        : undefined
    return { phase: normalizeDebugPhase(selectedReplayEvent.phase), actionIndex: selectedReplayEvent.action_index, stepPath }
  }, [outlineSelection, selectedReplayEvent])
  const parameterUsageSummaries = useMemo(() => (script.parameters || []).map(parameter => {
    const usages = parameter.name ? parameterUsages(script, parameter.name) : []
    const actionCount = new Set(usages.map(u => /^(init|actions|teardown)\[\d+\]/.exec(u.path)?.[0] || u.path)).size
    return usages.length === 0
      ? '0 refs'
      : `${usages.length} ref${usages.length === 1 ? '' : 's'} · ${actionCount} action${actionCount === 1 ? '' : 's'}`
  }), [script])
  const selectDebugOutlineItem = (item: DebugRailRenderRow) => {
    const eventIndex = debugOutlineState.eventIndex(item)
    onSelectDebugHelpOption?.(null)
    onSelectDebugItem(item, eventIndex != null)
    setNarrowPane('editor')
    setDebuggerTab(current => (current === 'help' || current === 'agent' || current === 'run-config' ? current : 'variables'))
    if (eventIndex == null) return
    onOpenRequestResponse?.()
    setExpandedReplayEvent(eventIndex)
    setDebugDetailCollapsed(false)
  }
  // Following execution keeps the action about to run in view in the action list.
  const debuggerRailRef = useRef<HTMLElement | null>(null)
  useEffect(() => {
    if (!followExecution || (!currentDebugActionKey && !currentDebugStepKey)) return
    debuggerRailRef.current?.querySelector<HTMLElement>('[aria-current="step"]')?.scrollIntoView?.({ block: 'nearest' })
  }, [currentDebugActionKey, currentDebugStepKey, followExecution])
  // The inspector's failure navigation (Previous/Next failure, Go to first
  // failure) selects like the action list: following execution turns off (the
  // wrapped setter) and the outline highlight follows the selection, whose row
  // is then scrolled into view.
  const [railScrollRequest, setRailScrollRequest] = useState(0)
  const selectInspectorEvent = (index: number) => {
    jumpToEvent(index)
    setRailScrollRequest(request => request + 1)
  }
  useEffect(() => {
    if (!railScrollRequest) return
    debuggerRailRef.current?.querySelector<HTMLElement>('[role="treeitem"][aria-selected="true"], .script-outline-row.selected')?.scrollIntoView?.({ block: 'nearest' })
  }, [railScrollRequest])
  const goCurrent = () => { const failureIndex = isReplayPaused && browserReplaySession?.current_event?.success === false ? debugEvents.findIndex(e => e.event_id != null && e.event_id === browserReplaySession.current_event?.event_id) : -1; setExpandedReplayEvent(failureIndex >= 0 ? failureIndex : null); onFollowExecution(true); setDebugRailFilter(''); setDebuggerTab(current => (current === 'help' || current === 'agent' || current === 'run-config' ? current : 'variables')); onOpenRequestResponse?.(); setNarrowPane('editor'); setDebugDetailCollapsed(false) }

  return (
          <div
            ref={debuggerShellRef}
            className={`config-panel replay-panel script-ide-debugger debugger-dialog open ${replayReport ? 'has-report' : ''}`}
            role="region"
            aria-label="Script Debugger"
            onFocusCapture={event => {
              const target = event.target instanceof Element ? event.target : null
              const opt = target?.closest('[data-debug-option]')?.getAttribute('data-debug-option')
              if (opt) onSelectDebugHelpOption?.(opt)
            }}
            onClickCapture={event => {
              const target = event.target instanceof Element ? event.target : null
              const opt = target?.closest('[data-debug-option]')?.getAttribute('data-debug-option')
              if (opt) onSelectDebugHelpOption?.(opt)
            }}
          >
            {/* One session bar: the run's status, its step controls and its options.
                The selection tools and disclosures share the row below it. */}
            <div ref={sessionBarRef} className={`debug-options-toolbar debug-session-bar${replaying ? ' is-running' : ''}`}>
              {sessionControls}
              <button
                type="button"
                className="btn btn-sm btn-secondary debug-options-summary-trigger"
                ref={controller.debuggerSettingsBtnRef}
                aria-label={`Debug options (${debugOverrideCount(replayOptions) + sessionOverrides})`}
                aria-expanded={debuggerSettingsOpen}
                aria-controls={debuggerSettingsOpen ? 'debug-session-options' : undefined}
                title={debugOptionsSummary}
                onClick={() => {
                  setDebuggerSettingsOpen(value => {
                    const next = !value
                    if (next) setDebuggerReadinessOpen(false)
                    return next
                  })
                }}
              >
                <span>Debug options ({debugOverrideCount(replayOptions) + sessionOverrides})</span>
              </button>
              <button
                type="button"
                className={`btn btn-sm btn-secondary debugger-readiness-trigger${readinessTone ? ` readiness-${readinessTone}` : ''}`}
                ref={controller.debuggerReadinessBtnRef}
                aria-expanded={debuggerReadinessOpen}
                aria-controls="debug-checks-readiness"
                aria-describedby={readinessSummary ? readinessSummaryId : undefined}
                title={readinessSummary}
                onClick={() => {
                  setDebuggerReadinessOpen(value => {
                    const next = !value
                    if (next) setDebuggerSettingsOpen(false)
                    return next
                  })
                }}
              >
                {readinessTone && <span className="script-status-mark" aria-hidden="true" />}
                Checks &amp; readiness
              </button>
              <span className="debug-session-summary" title={debugOptionsSummary}>{debugOptionsSummary}</span>
              {(replaying || replayReport) ? (
                <div className={`debugger-live-strip ${debuggerStatusState}`}>
                  <span className="replay-live-badge">{replaying ? (startPending ? 'Starting' : isReplayPaused ? 'Paused' : browserReplaySession?.status === 'stopped' ? 'Stopping' : 'Running') : replayReport?.stopped ? 'Stopped' : replayReport?.success ? 'Passed' : 'Failed'}</span>
                  {/* The badge carries the outcome; the text adds where the run is,
                      or what it recorded once it is over, never the same word. */}
                  <div className="debugger-live-strip-text">
                    <strong role="status" aria-live="polite">{replaying ? statusText : `${replayReport?.events.length || 0} recorded executions · ${replayReport?.events.filter(event => !event.success).length || 0} failures`}</strong>
                    {isReplayPaused && runtimeFailures.length > 0 && <span>{browserReplaySession?.continue_on_error === false ? 'Continue ends this iteration: this session stops after a failure.' : 'Continue runs the next action, as a test run would.'}</span>}
                  </div>
                  {replaying && <small>{replayReport?.events.length || 0} recorded executions · {replayReport?.events.filter(event => !event.success).length || 0} failures</small>}
                  <span className="debugger-live-strip-time">{formatReplayTime(replayLatestActivity?.timestamp || replayReport?.completed_at || replayReport?.started_at)}</span>
                </div>
              ) : <span className="debug-session-idle">No debug run yet</span>}
              {optionsError && <span role="alert">{optionsError}</span>}
              {!hideFrameActions && onCloseEditor && (
                <button
                  type="button"
                  className="btn btn-sm btn-secondary"
                  aria-label="Close script editor"
                  onClick={onCloseEditor}
                >
                  Close
                </button>
              )}
              {!hideFrameActions && (
                <button
                  type="button"
                  className="btn btn-sm btn-secondary script-editor-more"
                  disabled={!scriptId}
                  title={scriptId ? 'View script history' : 'Save the script to view its history'}
                  onClick={() => onOpenHistory?.()}
                >
                  History
                </button>
              )}
            </div>
            {readinessSummary && <span id={readinessSummaryId} className="sr-only">{readinessSummary}</span>}
            <div
              id="debug-checks-readiness"
              role="region"
              aria-label="Checks & readiness"
              className="debugger-settings-popover debugger-readiness-popover"
              style={debuggerReadinessOpen && popoverAnchor?.key === 'readiness' ? popoverAnchor.style : undefined}
              ref={debuggerReadinessRef}
              hidden={!debuggerReadinessOpen}
            >
              <div className="debugger-settings-head">
                <strong>Checks &amp; readiness</strong>
                <div className="debugger-settings-head-actions">
                  <button type="button" className="btn btn-sm btn-ghost" onClick={() => { setDebuggerReadinessOpen(false); controller.debuggerReadinessBtnRef.current?.focus() }}>Done</button>
                </div>
              </div>
              <p className="replay-panel-subtitle">Static checks inspect the current draft; runtime prerequisites are verified on start.</p>
              {readinessPopover}
            </div>
            {debuggerSettingsOpen && (
              <div
                id="debug-session-options"
                role="region"
                aria-label="Debug options"
                className="debugger-settings-popover"
                style={popoverAnchor?.key === 'settings' ? popoverAnchor.style : undefined}
                ref={debuggerSettingsRef}
              >
                <h2 className="sr-only">Debug options</h2>
                <div className="debugger-settings-head">
                  <strong>Debug options</strong>
                  <div className="debugger-settings-head-actions">
                    <button type="button" className="btn btn-sm btn-ghost" disabled={replaying} onClick={() => { setReplayOptions({ ...DEFAULT_REPLAY_OPTIONS }); setSessionVariablesResetVersion(version => version + 1) }} title="Resets every debug option, including the session overrides below.">Reset all debug options</button>
                    <button type="button" className="btn btn-sm btn-ghost" onClick={() => { setDebuggerSettingsOpen(false); controller.debuggerSettingsBtnRef.current?.focus() }}>Done</button>
                  </div>
                </div>
                <p className="replay-panel-subtitle">Applies to this debugger session only; saved runtime settings stay unchanged.</p>
                <fieldset className="replay-options-grid debug-core-options-grid" disabled={replaying}>
                  <legend className="sr-only">Execution and capture options</legend>
                  <div className="debugger-toggle-row">
                    <label className="checkbox-label replay-checkbox" data-debug-option="start_paused">
                      <input
                        type="checkbox"
                        checked={replayOptions.startPaused}
                        onChange={e => setReplayOptions(prev => ({ ...prev, startPaused: e.target.checked }))}
                      />
                      <span>Step through (start paused)</span>
                    </label>
                    <label className="checkbox-label replay-checkbox" data-debug-option="break_on_failure" title={concurrencyLive ? 'Not available for a multi-VUser run' : 'Pause at a failed action so you can inspect it; Continue then does what After a failure says.'}>
                      <input
                        type="checkbox"
                        disabled={concurrencyLive}
                        checked={replayOptions.breakOnFailure}
                        onChange={e => void setBreakOnFailure(e.target.checked)}
                      />
                      <span>Break on failure</span>
                    </label>
                    <label className="checkbox-label replay-checkbox" data-debug-option="ignore_think_time">
                      <input
                        type="checkbox"
                        checked={replayOptions.ignoreThinkTime}
                        onChange={e => setReplayOptions(prev => ({ ...prev, ignoreThinkTime: e.target.checked }))}
                      />
                      <span>Ignore think time</span>
                    </label>
                  </div>
                  <label data-debug-option="after_failure">
                    <span>After a failure</span>
                    <select aria-label="After a failure" title={`After a failure: ${replayOptions.afterFailure}`} value={replayOptions.afterFailure} onChange={e => setReplayOptions(prev => ({ ...prev, afterFailure: e.target.value as typeof prev.afterFailure }))}>
                      <option value="test-run">As a test run: {testRunContinues ? 'continue to the next action' : 'stop this iteration'}</option>
                      <option value="continue">Continue to the next action</option>
                      <option value="stop">Stop this iteration</option>
                    </select>
                  </label>
                  <label data-debug-option="log_level">
                    <span>Log level</span>
                    <select
                      title={`Log level: ${replayOptions.logLevel}`}
                      value={replayOptions.logLevel}
                      onChange={e => setReplayOptions(prev => ({ ...prev, logLevel: e.target.value as ScriptDebugLogLevel }))}
                    >
                      {DEBUG_LOG_LEVELS.map(level => (
                        <option key={level} value={level}>{`${level.slice(0, 1).toUpperCase()}${level.slice(1)}`}</option>
                      ))}
                    </select>
                  </label>
                  <label className="full-width" data-debug-option="capture">
                    <span>Evidence capture</span>
                    <select title={`Evidence capture: ${replayOptions.capture || 'diagnostic'}`} value={replayOptions.capture || 'diagnostic'} onChange={e => setReplayOptions(prev => ({ ...prev, capture: e.target.value as 'diagnostic' | 'errors' | 'script' }))}>
                      <option value="diagnostic">Diagnostic — bounded detailed capture</option>
                      <option value="errors">Failures only</option>
                      <option value="script">Use saved runtime settings (custom)</option>
                    </select>
                  </label>
                  <p className="form-hint">
                    HTTP/SOAP diagnostic capture retains up to 100 messages (64 KiB each, 4 MiB total); browser capture retains per-action screenshots. {DEBUGGER_REDACTION_NOTE}
                  </p>
                </fieldset>

                <DebugOptionDisclosure
                  title="Session overrides"
                  badge={sessionOverrides > 0 ? `${sessionOverrides} active` : 'None'}
                  badgeTone={sessionOverrides > 0 ? 'override' : undefined}
                  autoOpen={sessionOverrides > 0}
                  resetVersion={sessionVariablesResetVersion}
                  testId="debug-section-session-overrides"
                >
                  <LazyLoadBoundary title="Session overrides could not be loaded.">
                    <Suspense fallback={<p className="replay-panel-subtitle">Loading session overrides…</p>}>
                      {/* Its notice, unsent header and group belong to one script in one project. */}
                      <DebugSessionOverridesPanel
                        key={`${projectId || ''}:${scriptId || 'draft'}`}
                        variant="compact"
                        hideHeader
                        resetVersion={sessionVariablesResetVersion}
                        script={script}
                        overrides={replayOptions.runtimeOverrides}
                        onChange={runtimeOverrides => setReplayOptions(prev => ({ ...prev, runtimeOverrides }))}
                        disabled={replaying}
                        storedUnmodified={Boolean(scriptId) && !scriptHasUnsavedEdits}
                        ignoreThinkTime={replayOptions.ignoreThinkTime}
                        multiVUser={multiVUser}
                        engineDefaults={engineDefaults}
                        onPromote={promoteToScript}
                        promoteDisabledReason={promoteSessionOverridesBlockedReason}
                        onOpenAllOverrides={onOpenRuntimeSettings ? () => {
                          setDebuggerSettingsOpen(false)
                          onOpenRuntimeSettings()
                          setNarrowPane('editor')
                        } : undefined}
                      />
                    </Suspense>
                  </LazyLoadBoundary>
                </DebugOptionDisclosure>

                {showHarSection && (
                  <DebugOptionDisclosure
                    title="HAR capture"
                    badge={replayOptions.harBodies && replayOptions.harBodies !== 'none' ? `Bodies: ${replayOptions.harBodies}` : harCustom ? 'Custom' : 'Default'}
                    badgeTone={harCustom ? 'override' : undefined}
                    autoOpen={harCustom}
                    resetVersion={sessionVariablesResetVersion}
                    testId="debug-section-har-capture"
                  >
                    <fieldset className="replay-options-grid debug-har-options" disabled={replaying}>
                      <legend className="sr-only">HAR capture</legend>
                      <div className="debugger-toggle-row">
                        <label className="replay-checkbox"><input type="checkbox" checked={replayOptions.harRedirects ?? true} onChange={e => setReplayOptions(prev => ({ ...prev, harRedirects: e.target.checked }))} /><span>Retain intermediate redirects</span></label>
                        <label className="replay-checkbox"><input type="checkbox" checked={replayOptions.harTimings ?? true} onChange={e => setReplayOptions(prev => ({ ...prev, harTimings: e.target.checked }))} /><span>Retain detailed timings</span></label>
                        <label className="replay-checkbox"><input type="checkbox" checked={replayOptions.networkTrace ?? true} onChange={e => setReplayOptions(prev => ({ ...prev, networkTrace: e.target.checked }))} /><span>Capture advanced network trace</span></label>
                      </div>
                      <label><span>Retain bodies</span><select value={replayOptions.harBodies || 'none'} onChange={e => setReplayOptions(prev => ({ ...prev, harBodies: e.target.value as 'none' | 'request' | 'response' | 'both' }))}>
                        <option value="none">None</option><option value="request">Request only</option><option value="response">Response only</option><option value="both">Request and response</option>
                      </select></label>
                      <label><span>Per-body limit</span><select disabled={!replayOptions.harBodies || replayOptions.harBodies === 'none'} value={replayOptions.harMaxBodyBytes || 65536} onChange={e => setReplayOptions(prev => ({ ...prev, harMaxBodyBytes: Number(e.target.value) }))}>
                        {[16384, 65536, 262144, 1048576].map(bytes => <option key={bytes} value={bytes}>{bytes / 1024} KiB</option>)}
                      </select></label>
                      <label><span>Total body limit per run</span><select disabled={!replayOptions.harBodies || replayOptions.harBodies === 'none'} value={replayOptions.harMaxTotalBodyBytes || 4194304} onChange={e => setReplayOptions(prev => ({ ...prev, harMaxTotalBodyBytes: Number(e.target.value) }))}>
                        {[1048576, 4194304, 16777216].map(bytes => <option key={bytes} value={bytes}>{bytes / 1048576} MiB</option>)}
                      </select></label>
                      <p className="form-hint">Applies to the next run. Text bodies are redacted; binary, oversized, or incomplete bodies are omitted.</p>
                    </fieldset>
                  </DebugOptionDisclosure>
                )}

                <DebugOptionDisclosure
                  title="Session variables"
                  badge={variablesError ? 'Invalid JSON' : sessionVariableCount > 0 ? `${sessionVariableCount} set` : 'None'}
                  badgeTone={variablesError ? 'danger' : sessionVariableCount > 0 ? 'override' : undefined}
                  autoOpen={Boolean(variablesError) || sessionVariableCount > 0}
                  resetVersion={sessionVariablesResetVersion}
                  testId="debug-section-session-variables"
                >
                  <fieldset className="replay-options-grid" disabled={replaying} data-debug-option="session_variables">
                    <legend className="sr-only">Session variables</legend>
                    <DebugSessionVariables
                      hideHeading
                      value={replayOptions.variablesText}
                      error={variablesError}
                      script={script}
                      usage={dataUsage}
                      resetVersion={sessionVariablesResetVersion}
                      onChange={variablesText => setReplayOptions(prev => ({ ...prev, variablesText }))}
                    />
                  </fieldset>
                </DebugOptionDisclosure>

                {showLiveTableSection && (
                  <DebugOptionDisclosure
                    title="Isolated live tables"
                    badge={sandboxError ? 'Invalid JSON' : sandboxSeedCount > 0 ? `${sandboxSeedCount} ${sandboxSeedCount === 1 ? 'table' : 'tables'}` : 'No seeds'}
                    badgeTone={sandboxError ? 'danger' : sandboxSeedCount > 0 ? 'override' : undefined}
                    autoOpen={Boolean(sandboxError) || sandboxSeedCount > 0 || hasLiveTableSteps}
                    resetVersion={sessionVariablesResetVersion}
                    testId="debug-section-live-tables"
                  >
                    <fieldset className="replay-options-grid" disabled={replaying} data-debug-option="live_tables">
                      <legend className="sr-only">Isolated live tables</legend>
                      <LiveTableSandboxEditor
                        hideHeading
                        value={replayOptions.liveTableSeedsText}
                        usage={dataUsage}
                        resetVersion={sessionVariablesResetVersion}
                        onChange={liveTableSeedsText => setReplayOptions(prev => ({ ...prev, liveTableSeedsText }))}
                      />
                    </fieldset>
                  </DebugOptionDisclosure>
                )}

                <DebugOptionDisclosure
                  title="Run identity & profiles"
                  badge={runIdError ? 'Invalid ID' : hasCustomIdentity ? 'Custom' : 'Default'}
                  badgeTone={runIdError ? 'danger' : hasCustomIdentity ? 'override' : undefined}
                  autoOpen={Boolean(runIdError) || hasCustomIdentity}
                  resetVersion={sessionVariablesResetVersion}
                  testId="debug-section-identity-profiles"
                >
                  <fieldset className="replay-options-grid debug-identity-options-grid" disabled={replaying} data-debug-option="run_identity">
                    <legend className="sr-only">Run identity and profiles</legend>
                    <label>
                      <span>Debugger group</span>
                      <input
                        value={replayOptions.groupName}
                        onChange={e => setReplayOptions(prev => ({ ...prev, groupName: e.target.value }))}
                        placeholder={`${script.name || 'script'}-debug`}
                      />
                    </label>
                    <label>
                      <span>Run identity <code>{'{{run.id}}'}</code></span>
                      <input
                        aria-label="Run identity"
                        aria-invalid={Boolean(runIdError)}
                        aria-describedby={runIdError ? 'debug-run-id-error' : undefined}
                        value={replayOptions.runId}
                        placeholder="debug-<session id>"
                        onChange={e => setReplayOptions(prev => ({ ...prev, runId: e.target.value }))}
                      />
                      {runIdError && <small id="debug-run-id-error" role="alert" style={{ color: 'var(--danger-text)', display: 'block', marginTop: '4px' }}>{runIdError}</small>}
                    </label>
                    <div className="full-width">
                      <DebugProfiles options={replayOptions} disabled={replaying} onChange={setReplayOptions} />
                    </div>
                  </fieldset>
                </DebugOptionDisclosure>
              </div>
            )}

            <div className="debugger-body">
              <h2 className="sr-only">Replay debugger</h2>
              {multiVUser && (
                <LazyLoadBoundary title="Multi-VUser status strip could not be loaded.">
                  <Suspense fallback={null}>
                    <DebugConcurrencyStatusStrip
                      session={browserReplaySession}
                      progress={activeConcurrencyProgress}
                      config={concurrencyConfig}
                      replaying={replaying}
                      onStop={onStopReplay}
                    />
                  </Suspense>
                </LazyLoadBoundary>
              )}
              <div className="debug-session-row">
              <div className="debug-session-tools debug-selection-status">
                {(() => {
                  const selectionStatusText = selectedReplayEvent
                    ? `Inspecting ${eventLocation(selectedReplayEvent)} · ${selectedReplayEvent.action_name}`
                    : currentDebugAction
                      ? `Current: ${currentDebugAction.action_name}`
                      : 'Select an action to inspect evidence'
                  return <span title={selectionStatusText}>{selectionStatusText}</span>
                })()}
                <label><input type="checkbox" checked={followExecution} onChange={e => { if (e.target.checked) goCurrent(); else onFollowExecution(false) }} />Follow execution</label>
                <button type="button" className="btn btn-sm btn-ghost" disabled={!replaying || !currentDebugAction} onClick={goCurrent}>Go to current action</button>
              </div>
              <div className="debug-session-disclosures">
              <DebugRunHistory
                key={scriptId || projectId || 'draft'}
                runs={runHistory}
                current={replayReport}
                currentRecord={runRecord}
                savedRuns={canEditSavedRuns ? savedRuns : undefined}
                savedRunRecords={savedRunDiffRecords}
                loadingSavedRunId={loadingSavedRunDiffId}
                savedRunLoadError={savedRunDiffError}
                onLoadSavedRun={onLoadSavedRunForDiff}
              />
              </div>
              </div>
              {!replayReport?.stopped && !replayFailingEvent && replayReport?.error && <p className="replay-report-error">{replayReport.error}</p>}
              {replayFailingEvent && !isBrowserScript && selectedReplayEvent?.success !== false && (
                <div className="replay-failure-pin debugger-failure-pin">
                  <div>
                    <span className="replay-detail-label">First failing action</span>
                    <strong>{replayFailingEvent.action_name || `Action ${replayFailingEventIndex + 1}`}</strong>
                    <p>{replayFailingEvent.diagnosis?.cause || replayFailingEvent.error_message || 'Replay action failed.'}</p>
                    {replayFailingEvent.diagnosis && (
                      <div className="replay-diagnosis-chip-row">
                        <span className="replay-diagnosis-chip">{formatReplayDiagnosisCategory(replayFailingEvent.diagnosis.category)}</span>
                        {replayFailingEvent.diagnosis.evidence && <span>{replayFailingEvent.diagnosis.evidence}</span>}
                      </div>
                    )}
                  </div>
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    onClick={() => {
                      onActivateDebug()
                      setDebuggerTab(current => (current === 'help' || current === 'agent' || current === 'run-config' ? current : 'variables'))
                      onOpenRequestResponse?.()
                      setDebugDetailCollapsed(false)
                      setNarrowPane('editor')
                      setExpandedReplayEvent(replayFailingEventIndex)
                    }}
                  >
                    Inspect
                  </button>
                </div>
              )}

              <div className="script-pane-switch" role="group" aria-label="Debug panes">{(['outline', 'editor', 'inspector'] as const).map(pane => <button type="button" key={pane} aria-pressed={narrowPane === pane} onClick={() => { setNarrowPane(pane); if (pane === 'outline') setDebuggerRailCollapsed(false); if (pane === 'inspector') setDebugDetailCollapsed(false) }}>{pane === 'outline' ? 'Outline' : pane === 'editor' ? 'Editor' : 'Inspector'}</button>)}</div>
              <div data-narrow-pane={narrowPane}
                className={`debugger-shell ${debuggerRailCollapsed ? 'debugger-rail-collapsed' : ''} ${debugDetailCollapsed ? 'debugger-detail-collapsed' : ''} ${isBrowserScript ? 'browser-evidence-workspace' : ''} ${dockCollapsed ? 'debug-dock-collapsed' : ''} ${activeDebuggerResize ? `resizing resizing-${activeDebuggerResize}` : ''}`}
                style={{
                  '--rail-w': `${debuggerRailWidth}px`,
                  '--vars-w': `${debuggerVarsWidth}px`,
                  '--bottom-h': `${debuggerBottomHeight}px`,
                } as React.CSSProperties}
              >
                <aside id="debugger-outline-panel" className={`debugger-rail${debuggerRailCollapsed ? ' collapsed' : ''}`} aria-label="Actions" ref={debuggerRailRef}>
                  {debuggerRailCollapsed ? (
                    <PanelToggle
                      className="debugger-rail-restore ux-panel-rail"
                      side="start"
                      expanded={false}
                      panelName="outline side panel"
                      collapsedLabel="Outline"
                      controls="debugger-outline-panel"
                      onToggle={() => setDebuggerRailCollapsed(false)}
                    />
                  ) : (
                    <>
                  <div className="debugger-rail-top">
                    {/* The Author outline, with breakpoints in its gutter and each step's run status. */}
                    <input className="script-outline-filter" type="search" autoComplete="off" aria-label="Find action" placeholder="Find action" value={debugRailFilter} onChange={event => setDebugRailFilter(event.target.value)} />
                    <PanelToggle
                      expanded={true}
                      panelName="outline side panel"
                      collapsedLabel="Outline"
                      controls="debugger-outline-panel"
                      onToggle={() => { setDebuggerRailCollapsed(true); setNarrowPane('editor') }}
                    />
                  </div>
                  <div className="debug-outline-breakpoints">
                    <small>{breakpointSummary}</small>
                    {debugBreakpoints.length > 0 && (
                      <button
                        type="button"
                        className="btn btn-sm btn-ghost"
                        disabled={concurrencyLive}
                        title={concurrencyLive ? 'Not available for a multi-VUser run' : undefined}
                        onClick={() => void clearDebugBreakpoints()}
                      >
                        Clear
                      </button>
                    )}
                  </div>
                  <DebugBreakpointControls
                    breakpoints={debugBreakpoints}
                    disabled={breakpointsPending || concurrencyLive}
                    disabledTitle={concurrencyLive ? 'Not available for a multi-VUser run' : undefined}
                    onChange={next => { setBreakpointsPending(true); void onUpdateBreakpoints(next).finally(() => setBreakpointsPending(false)) }}
                  />
                  <nav className="script-action-navigator script-outline-tree" aria-label="Script outline">
                    <ScriptOutlineTree
                      model={debugOutline}
                      resetKey={outlineResetKey}
                      query={debugRailFilter}
                      expandedContainers={effectiveExpandedDebugSequences}
                      onToggleContainer={toggleDebugSequenceExpanded}
                      selection={debugOutlineSelection}
                      onSelect={selectDebugOutlineItem}
                      hasBreakpoint={key => outlineBreakpointKeys.has(key)}
                      hasIssue={outlineHasIssue}
                      showMarkers={outlineShowMarkers}
                      onShowMarkersChange={onOutlineShowMarkersChange}
                      debug={debugOutlineOverlay}
                    />
                  </nav>
                  {/* Debug only: a parameter opens its captured values in the inspector. */}
                  {(script.parameters || []).length > 0 && (
                    <details className="debug-outline-parameters">
                      <summary>Parameters <small>{script.parameters!.length}</small></summary>
                      {script.parameters!.map((parameter, index) => {
                        const refSummary = parameterUsageSummaries[index] || '0 refs'
                        const selected = Boolean(parameter.name) && selectedOutlineParameterName === parameter.name
                        return (
                          <button
                            key={`${parameter.name || 'parameter'}-${index}`}
                            type="button"
                            className={`debug-outline-parameter${selected ? ' selected' : ''}`}
                            aria-pressed={selected}
                            disabled={!parameter.name}
                            onClick={() => { if (parameter.name) { onSelectDebugParameter(parameter.name); setDebuggerTab('variables'); setVariablesSubtab('values'); setDebugDetailCollapsed(false); setNarrowPane('inspector') } }}
                          >
                            <span>{parameter.name || `Parameter ${index + 1}`}</span>
                            <small>{formatParameterTypeLabel(parameter.type || 'list')} · {refSummary}</small>
                          </button>
                        )
                      })}
                      {selectedOutlineParameterName && script.parameters!.some(parameter => parameter.name === selectedOutlineParameterName) && (
                        <button type="button" className="btn btn-sm btn-ghost debug-outline-parameter-edit" aria-label={`Edit parameter ${selectedOutlineParameterName} in Author`} onClick={() => onEditParameterDefinition(selectedOutlineParameterName)}>
                          Edit in Author
                        </button>
                      )}
                    </details>
                  )}
                  <EditorPaneResizer
                    className="debugger-resizer debugger-resizer-col"
                    active={activeDebuggerResize === 'rail'}
                    controls="debugger-outline-panel"
                    label="Resize actions panel"
                    title="Drag to resize · double-click to reset default width"
                    min={DEBUGGER_LAYOUT_LIMITS.rail.min}
                    max={DEBUGGER_LAYOUT_LIMITS.rail.max}
                    now={debuggerRailWidth}
                    onKeyDownCapture={e => handleDebuggerResizeKeyDown('rail', e)}
                    onPointerDown={e => startDebuggerDrag('rail', e)}
                    onDoubleClick={() => resetDebuggerPaneSize('rail')}
                  />
                    </>
                  )}
                </aside>

                {debuggerWorkbench}

                <section id="debug-detail-panel" ref={setDebuggerDetailElement} className={`debugger-center${debugDetailCollapsed ? ' collapsed' : ''}`} aria-label="Debug detail">
                  {debugDetailCollapsed ? (
                    <PanelToggle
                      className="debugger-detail-restore ux-panel-rail"
                      side="end"
                      expanded={false}
                      panelName="debug detail panel"
                      collapsedLabel="Debug detail"
                      controls="debug-detail-panel"
                      onToggle={() => setDebugDetailCollapsed(false)}
                    />
                  ) : (
                    <>
                  <EditorPaneResizer
                    className="debugger-resizer debugger-resizer-col debugger-resizer-vars"
                    active={activeDebuggerResize === 'vars'}
                    controls="debug-detail-panel"
                    label="Resize debug panel"
                    title="Drag to resize · double-click to reset default width"
                    min={DEBUGGER_LAYOUT_LIMITS.vars.min}
                    max={debuggerVarsMaximumWidth}
                    now={Math.min(debuggerVarsMaximumWidth, Math.max(DEBUGGER_LAYOUT_LIMITS.vars.min, debuggerVarsActualWidth ?? debuggerVarsWidth))}
                    onKeyDownCapture={e => handleDebuggerResizeKeyDown('vars', e)}
                    onPointerDown={e => startDebuggerDrag('vars', e)}
                    onDoubleClick={() => resetDebuggerPaneSize('vars')}
                  />
                  <div className="debugger-center-tabs">
                    {(() => {
                      const variablesActive = debuggerTab !== 'help' && debuggerTab !== 'agent' && debuggerTab !== 'run-config'
                      return (
                        <TabList className="debugger-center-tablist ux-underline-tabs" role="tablist" aria-label="Debug detail views">
                          <button ref={el => { debugTabButtonRefs.current.variables = el }} id="debug-companion-tab-variables" type="button" role="tab" aria-selected={variablesActive} aria-controls={variablesActive ? 'debug-companion-panel-variables' : undefined} className={variablesActive ? 'active' : ''} onClick={() => setDebuggerTab('variables')} tabIndex={variablesActive ? 0 : -1}>{replaying && !multiVUser ? 'Live variables' : 'Variables'}</button>
                          <button ref={el => { debugTabButtonRefs.current['run-config'] = el }} id="debug-companion-tab-run-config" type="button" role="tab" aria-selected={debuggerTab === 'run-config'} aria-controls={debuggerTab === 'run-config' ? 'debug-companion-panel-run-config' : undefined} className={debuggerTab === 'run-config' ? 'active' : ''} onClick={() => setDebuggerTab('run-config')} tabIndex={debuggerTab === 'run-config' ? 0 : -1}>Run configuration</button>
                          <button ref={el => { debugTabButtonRefs.current.help = el }} id="debug-companion-tab-help" type="button" role="tab" aria-selected={debuggerTab === 'help'} aria-controls={debuggerTab === 'help' ? 'debug-companion-panel-help' : undefined} className={debuggerTab === 'help' ? 'active' : ''} onClick={() => setDebuggerTab('help')} tabIndex={debuggerTab === 'help' ? 0 : -1}>Help</button>
                          <button ref={el => { debugTabButtonRefs.current.agent = el }} id="debug-companion-tab-agent" type="button" role="tab" aria-selected={debuggerTab === 'agent'} aria-controls={debuggerTab === 'agent' ? 'debug-companion-panel-agent' : undefined} className={debuggerTab === 'agent' ? 'active' : ''} onClick={() => setDebuggerTab('agent')} tabIndex={debuggerTab === 'agent' ? 0 : -1}>Agent</button>
                        </TabList>
                      )
                    })()}
                    <PanelToggle
                      className="debugger-pane-close"
                      side="end"
                      expanded={true}
                      panelName="debug detail panel"
                      collapsedLabel="Debug detail"
                      controls="debug-detail-panel"
                      onToggle={() => { setDebugDetailCollapsed(true); setNarrowPane('editor') }}
                    />
                  </div>
                  <div className="debugger-center-body">
                    <h3 className="sr-only">Debug detail</h3>
                    {debuggerTab === 'help' ? (
                      <div id="debug-companion-panel-help" role="tabpanel" aria-labelledby="debug-companion-tab-help">
                        {companionHelpContent}
                      </div>
                    ) : debuggerTab === 'agent' ? (
                      <div id="debug-companion-panel-agent" className="runtime-agent-tabpanel" role="tabpanel" aria-labelledby="debug-companion-tab-agent">
                        {companionAgentContent}
                      </div>
                    ) : debuggerTab === 'run-config' ? (
                      <div id="debug-companion-panel-run-config" className="debugger-run-config-body debug-effective-settings" role="tabpanel" aria-labelledby="debug-companion-tab-run-config" data-table-pagination="off">
                        <div className="debug-effective-settings-header">
                          <strong>Effective run configuration · {debugRunSourceLabel(Boolean(runRecord?.draft), runConfigLayers.session, runConfigAllowPacingOverrides)}</strong>
                        </div>
                        <div className="debug-watch-table-scroll">
                          <table className="debug-effective-settings-table" aria-label="Effective run configuration" data-table-pagination="off">
                            <thead>
                              <tr>
                                <th scope="col">Setting</th>
                                <th scope="col">Effective value</th>
                              </tr>
                            </thead>
                            <tbody>
                              <tr>
                                <th scope="row">Source</th>
                                <td>{debugRunSourceLabel(Boolean(runRecord?.draft), runConfigLayers.session, runConfigAllowPacingOverrides)}</td>
                              </tr>
                              <tr>
                                <th scope="row">Session overrides</th>
                                <td>{debugSessionOverridesLabel(runConfigLayers.session, runConfigAllowPacingOverrides)}</td>
                              </tr>
                              <LazyLoadBoundary title="Session override values could not be loaded." tableRowColSpan={2}>
                                <Suspense fallback={null}>
                                  <DebugSessionOverrideRunRows session={runConfigLayers.session} multiVUser={runConfigAllowPacingOverrides} />
                                </Suspense>
                              </LazyLoadBoundary>
                              <tr>
                                <th scope="row">Protocol</th>
                                <td>{formatScriptProtocolLabel(script.protocol || 'http')}</td>
                              </tr>
                              <tr>
                                <th scope="row">Base URL (relative targets)</th>
                                <td>{debugSessionBaseURL(runConfigLayers) || runRecord?.target || script.config.base_url || 'Action-specific targets'}{absoluteTargetCount > 0 ? ` · ${absoluteTargetCount} ${absoluteTargetCount === 1 ? 'action uses its' : 'actions use their'} own absolute URL` : ''}</td>
                              </tr>
                              <tr>
                                <th scope="row">{multiVUser ? 'VUsers & stop condition' : 'Iterations'}</th>
                                <td>{multiVUser && concurrencyConfig ? `${concurrencyConfig.vusers} VUsers · ${formatConcurrencyStopCondition(concurrencyConfig)}` : (runRecord?.iterations ?? 1)}</td>
                              </tr>
                              <tr>
                                <th scope="row">Action sequence</th>
                                <td>{(script.config.run_logic?.action_sequence || ['init', 'action', 'teardown']).map(step => step === 'init' ? 'Init' : step === 'teardown' ? 'Teardown' : 'Action').join(' → ')}</td>
                              </tr>
                              <tr>
                                <th scope="row">Think time</th>
                                <td>{debugThinkTimeLabel(runConfigLayers, multiVUser && concurrencyConfig ? concurrencyConfig.think_time === 'ignore' : (runRecord ? runRecord.options.ignoreThinkTime : replayOptions.ignoreThinkTime))}</td>
                              </tr>
                              <tr>
                                <th scope="row">Pacing</th>
                                <td>{debugPacingLabel(runConfigLayers, multiVUser)}</td>
                              </tr>
                              <tr>
                                <th scope="row">Failure policy</th>
                                <td>{runRecord?.failurePolicy || (debugContinuesAfterFailure(replayOptions, script) ? 'Continue on error' : 'Stop on error')}</td>
                              </tr>
                              <tr>
                                <th scope="row">Break on failure</th>
                                <td>{multiVUser ? 'Not available for a multi-VUser run' : ((runRecord ? runRecord.options.breakOnFailure : replayOptions.breakOnFailure) ? 'On' : 'Off')}</td>
                              </tr>
                              <tr>
                                <th scope="row">Max retries</th>
                                <td>{debugRetriesLabel(runConfigLayers)}</td>
                              </tr>
                              <tr>
                                <th scope="row">Log level</th>
                                <td>{(() => {
                                  const level = runRecord?.options.logLevel || replayOptions.logLevel || script.config.log?.level || 'info'
                                  return `${level.slice(0, 1).toUpperCase()}${level.slice(1)}`
                                })()}</td>
                              </tr>
                              <tr>
                                <th scope="row">Evidence capture</th>
                                <td>{(() => {
                                  const capture = runRecord?.options.capture || replayOptions.capture || 'diagnostic'
                                  return capture === 'errors' ? 'Failures only' : capture === 'script' ? 'Script settings' : 'Diagnostic'
                                })()}</td>
                              </tr>
                              <tr>
                                <th scope="row">Network trace</th>
                                <td>{(runRecord ? runRecord.options.networkTrace : replayOptions.networkTrace) !== false ? 'On' : 'Off'}</td>
                              </tr>
                              <tr>
                                <th scope="row">{RUN_EVIDENCE_REDACTION_LABEL}</th>
                                <td>{script.config.log?.redact_run_evidence ? 'On' : RUN_EVIDENCE_REDACTION_OFF_SUMMARY}</td>
                              </tr>
                              <tr>
                                <th scope="row">Debugger group</th>
                                <td>{(runRecord?.options.groupName || replayOptions.groupName || '').trim() || `${script.name || 'script'}-debug`}</td>
                              </tr>
                              <tr>
                                <th scope="row">Run identity</th>
                                <td>{(runRecord?.options.runId || replayOptions.runId || '').trim() || 'debug-<session id>'}</td>
                              </tr>
                              {isDebugHttpLikeProtocol(script.protocol) && (() => {
                                const http = debugHttpRunConfiguration(runConfigLayers)
                                return <>
                                  <tr>
                                    <th scope="row">HTTP version</th>
                                    <td>{http.version}</td>
                                  </tr>
                                  <tr>
                                    <th scope="row">Timeouts</th>
                                    <td>{http.timeouts}</td>
                                  </tr>
                                  <tr>
                                    <th scope="row">Connections &amp; redirects</th>
                                    <td>{http.connections}</td>
                                  </tr>
                                  <tr>
                                    <th scope="row">Cookies &amp; cache</th>
                                    <td>{http.cookies}</td>
                                  </tr>
                                  <tr>
                                    <th scope="row">TLS</th>
                                    <td>{http.tls}</td>
                                  </tr>
                                  <tr>
                                    <th scope="row">Proxy</th>
                                    <td>{http.proxy}</td>
                                  </tr>
                                  <tr>
                                    <th scope="row">HAR capture</th>
                                    <td>{(() => {
                                      const bodies = runRecord?.options.harBodies || replayOptions.harBodies || 'none'
                                      const bodiesLabel = bodies === 'both' ? 'Request & response' : bodies === 'request' ? 'Request' : bodies === 'response' ? 'Response' : 'None'
                                      const redirectsLabel = (runRecord ? runRecord.options.harRedirects : replayOptions.harRedirects) !== false ? 'On' : 'Off'
                                      const timingsLabel = (runRecord ? runRecord.options.harTimings : replayOptions.harTimings) !== false ? 'On' : 'Off'
                                      return `Bodies: ${bodiesLabel} · Redirects: ${redirectsLabel} · Timings: ${timingsLabel}`
                                    })()}</td>
                                  </tr>
                                </>
                              })()}
                              {isBrowserScript && (
                                <>
                                  <tr>
                                    <th scope="row">Browser engine</th>
                                    <td>{(() => {
                                      const engine = (script.config.browser?.engine || 'chromium').toLowerCase()
                                      const engineLabel = engine === 'webkit' ? 'WebKit' : `${engine.slice(0, 1).toUpperCase()}${engine.slice(1)}`
                                      return `${engineLabel} · ${script.config.browser?.headless !== false ? 'Headless' : 'Headed'}`
                                    })()}</td>
                                  </tr>
                                  <tr>
                                    <th scope="row">Viewport / device</th>
                                    <td>{script.config.browser?.device_profile || `${script.config.browser?.viewport?.width ?? 1280}×${script.config.browser?.viewport?.height ?? 720}`}</td>
                                  </tr>
                                  <tr>
                                    <th scope="row">Screenshots</th>
                                    <td>{(() => {
                                      const mode = runRecord?.options.capture === 'errors'
                                        ? 'on_error'
                                        : runRecord?.options.capture === 'script'
                                          ? (script.config.browser?.capture_screenshots || 'on_error')
                                          : 'per_action'
                                      return mode === 'per_action' ? 'Per action' : mode === 'off' ? 'Off' : 'On error'
                                    })()}</td>
                                  </tr>
                                </>
                              )}
                              <tr>
                                <th scope="row">Inputs</th>
                                <td>{runRecord?.inputs?.length ?? (script.parameters?.length || 0)} parameters · {runRecord?.dataSourceCount ?? (script.data_sources?.length || 0)} data sources. Row selection follows Parameters; session variables override matching inputs.</td>
                              </tr>
                            </tbody>
                          </table>
                        </div>
                        {(() => {
                          const inputRows = runRecord?.inputs || (script.parameters || []).map(p => ({ name: p.name, source: debugParameterInputSource(p), selection: p.selection || 'sequential', update: p.update, startRow: p.start_row, seed: p.seed }))
                          if (inputRows.length === 0) return null
                          return (
                            <div className="debug-watch-table-scroll">
                              <table className="debug-effective-settings-table" aria-label="Effective parameter inputs" data-table-pagination="off">
                                <thead>
                                  <tr>
                                    <th scope="col">Parameter</th>
                                    <th scope="col">Source</th>
                                    <th scope="col">Selection</th>
                                    <th scope="col">Update</th>
                                  </tr>
                                </thead>
                                <tbody>
                                  {inputRows.map(p => (
                                    <tr key={p.name}>
                                      <th scope="row">{p.name}</th>
                                      <td>{p.source}</td>
                                      <td>{parameterOptionLabel('selection', !p.selection || p.selection === 'default' ? 'sequential' : p.selection)}{p.startRow != null ? ` · start row ${p.startRow}` : ''}{p.seed != null ? ` · seed ${p.seed}` : ''}</td>
                                      <td>{parameterOptionLabel('update', p.update || 'each_iteration')}</td>
                                    </tr>
                                  ))}
                                </tbody>
                              </table>
                            </div>
                          )
                        })()}
                      </div>
                    ) : (
                      <div id="debug-companion-panel-variables" className="debugger-variables-body" role="tabpanel" aria-labelledby="debug-companion-tab-variables" data-table-pagination="off">
                        <TabList className="debugger-variables-subtabs" role="tablist" aria-label="Variables views">
                          <button id="debug-variables-tab-values" type="button" role="tab" aria-selected={variablesSubtab === 'values'} aria-controls={variablesSubtab === 'values' ? 'debug-variables-panel-values' : undefined} className={variablesSubtab === 'values' ? 'active' : ''} onClick={() => setVariablesSubtab('values')} tabIndex={variablesSubtab === 'values' ? 0 : -1}>Current values</button>
                          <button id="debug-variables-tab-sources" type="button" role="tab" aria-selected={variablesSubtab === 'sources'} aria-controls={variablesSubtab === 'sources' ? 'debug-variables-panel-sources' : undefined} className={variablesSubtab === 'sources' ? 'active' : ''} onClick={() => setVariablesSubtab('sources')} tabIndex={variablesSubtab === 'sources' ? 0 : -1}>Parameter sources &amp; refresh cadence</button>
                        </TabList>
                        {variablesSubtab === 'sources' ? (
                          <div id="debug-variables-panel-sources" role="tabpanel" aria-labelledby="debug-variables-tab-sources">
                            <ParameterDefinitionGuide script={script} />
                          </div>
                        ) : (
                          <div id="debug-variables-panel-values" role="tabpanel" aria-labelledby="debug-variables-tab-values">
                            {multiVUser && (
                              <p role="status">
                                Live variable values are a single-VUser feature. Select a captured execution to inspect its extracted values.
                              </p>
                            )}
                            {selectedOutlineParameterName && (
                              <DebugParameterInspector
                                script={script}
                                name={selectedOutlineParameterName}
                                values={replayVariableInspector}
                                event={selectedReplayEvent}
                                matchesDraft={replayMatchesCurrentScript}
                                evidenceUnavailable={runtimeVariablesUnavailable}
                                runtimeParameter={currentRuntimeSnapshot?.parameters.find(item => item.name === selectedOutlineParameterName)}
                                currentMode={runtimeInspectionMode === 'current'}
                                onFindUsages={() => { selectOutlineParameter(selectedOutlineParameterName); setNarrowPane('editor') }}
                                onEdit={onEditParameterDefinition}
                              />
                            )}
                            <DebugVariableWatches script={script} replaying={replaying} events={debugEvents} seed={seedVariables} latest={replayVariableInspector} evidenceUnavailable={runtimeVariablesUnavailable} historyIncomplete={Boolean(replaying || replayReport?.dropped_event_count || replayReport?.truncated_event_evidence_count || browserReplaySession?.dropped_event_count || browserReplaySession?.report?.truncated_event_evidence_count)} selected={selectedReplayEventIndex} onSelect={jumpToEvent} snapshot={currentRuntimeSnapshot} currentReason={currentRuntimeReason} mode={runtimeInspectionMode} onModeChange={onRuntimeInspectionMode} completed={Boolean(replayReport?.completed_at)} finalValuesRecorded={Boolean(replayReport?.completed_at && replayReport?.final_variables)} canInspectFrame={canInspectRuntimeFrame} onInspectFrame={frame => { onInspectRuntimeFrame(frame); setNarrowPane('editor') }} onSelectParameter={name => { onSelectDebugParameter(name); setVariablesSubtab('values') }} />
                            {replayVariableTimeline.length > 0 && (
                              <div className="replay-variable-timeline">
                                <h4>Variable timeline</h4>
                                {replayVariableTimeline.slice(0, variableTimelineLimit).map(item => (
                                  <button
                                    key={item.key}
                                    type="button"
                                    className="replay-variable-timeline-row"
                                    onClick={() => {
                                      setDebuggerTab('variables')
                                      setExpandedReplayEvent(item.index)
                                      onOpenRequestResponse?.()
                                      setNarrowPane('editor')
                                    }}
                                  >
                                    <span>{item.name}</span>
                                    <strong>{item.action}</strong>
                                    <small>{item.previous ?? 'unset'} {'→'} {item.next}</small>
                                  </button>
                                ))}
                                {replayVariableTimeline.length > variableTimelineLimit && (
                                  <button
                                    type="button"
                                    className="btn btn-sm btn-ghost"
                                    onClick={() => setVariableTimelineLimit(limit => limit + 100)}
                                  >
                                    Show next {Math.min(100, replayVariableTimeline.length - variableTimelineLimit)} variable updates ({replayVariableTimeline.length - variableTimelineLimit} remaining)
                                  </button>
                                )}
                              </div>
                            )}
                          </div>
                        )}
                      </div>
                    )}
                  </div>
                    </>
                  )}
                </section>
                {!isBrowserScript && debugDetailHost && createPortal(
                  <div className="debugger-center-body debugger-request-body">
                    <h3 className="sr-only">Request and response</h3>
                    {!replayReport ? (
                      <div className="debugger-empty">
                        No debugger session yet. Set breakpoints in the action list (a row&rsquo;s gutter, F9, or Cmd/Ctrl+B), review Debug options, then{' '}
                        {!concurrencyDebugProtocolUnsupportedReason(script.protocol)
                          ? 'start a single-user or multi-VUser run from the Debug menu.'
                          : 'run one iteration.'}
                      </div>
                    ) : selectedReplayEvent && selectedReplayEventIndex != null ? (
                      <LazyLoadBoundary
                        title="Request and response inspector could not be loaded."
                        onRetry={() => setInspectorRetryCount(count => count + 1)}
                      >
                      <Suspense fallback={<div className="debugger-empty" role="status">Loading request and response…</div>}>
                      <InspectorComponent
                        event={selectedReplayEvent}
                        index={selectedReplayEventIndex}
                        script={script}
                        tab={inspectorTab}
                        onTabChange={tab => {
                          setInspectorTab(tab)
                          onSelectDebugHelpOption?.(`inspector_tab.${tab}`)
                        }}
                        replaying={replaying}
                        replayMatchesCurrentScript={replayMatchesCurrentScript}
                        runtimeVariablesUnavailable={runtimeVariablesUnavailable}
                        variableDiff={replayVariableDiffs[selectedReplayEventIndex] || {}}
                        copiedSection={copiedReplaySnapshotSection}
                        onCopySection={handleCopyReplaySnapshotSection}
                        onEditAction={event => {
                          if (canEditAction && !canEditAction(event)) return
                          ;(onEditAction ?? onEditReplayAction)(event)
                        }}
                        onOpenDebugOptions={() => {
                          setDebuggerReadinessOpen(false)
                          setDebuggerSettingsOpen(true)
                        }}
                        sessionOverrideBadges={[
                          ...((runRecord ? runRecord.options.ignoreThinkTime : replayOptions.ignoreThinkTime) ? ['Think time ignored'] : []),
                          ...((() => {
                            const count = sessionOverrideCount(runRecord ? runRecord.options.runtimeOverrides : replayOptions.runtimeOverrides, runConfigAllowPacingOverrides)
                            return count > 0 ? [`${count} session override${count === 1 ? '' : 's'}`] : []
                          })()),
                        ]}
                        addExtractorDefinition={(
                          actionIndex: number,
                          extractor: ScriptExtractorDefinition,
                          repairOrStep?: CorrelationExtractorRepair | Partial<StepPosition> | null,
                          step?: Partial<StepPosition> | null,
                        ) => {
                          const defaultStep: StepPosition = {
                            phase: normalizeDebugPhase(selectedReplayEvent.phase) as 'init' | 'action' | 'teardown',
                            actionIndex: selectedReplayEvent.action_index ?? actionIndex,
                            stepPath: selectedReplayEvent.step_path?.length
                              ? selectedReplayEvent.step_path
                              : typeof selectedReplayEvent.request_index === 'number' && selectedReplayEvent.request_index >= 0
                                ? [`requests[${selectedReplayEvent.request_index}]`]
                                : undefined,
                          }
                          const isRepairObj = Boolean(
                            repairOrStep &&
                            typeof repairOrStep === 'object' &&
                            ('failingActionIndex' in repairOrStep || 'requestLocations' in repairOrStep || 'matchedValue' in repairOrStep || 'replacement' in repairOrStep),
                          )
                          if (isRepairObj) {
                            return effectiveAddExtractor(actionIndex, extractor, repairOrStep, step ?? defaultStep)
                          }
                          const resolvedStep = step ?? (repairOrStep as Partial<StepPosition> | null | undefined) ?? defaultStep
                          return effectiveAddExtractor(actionIndex, extractor, resolvedStep, resolvedStep)
                        }}
                        replaceExtractorDefinition={replaceExtractorDefinition}
                        http3UpgradeScopes={http3UpgradeScopes}
                        onSwitchToHTTP3Upgrade={onSwitchToHTTP3Upgrade}
                        responseActions={responseActions}
                        onViewScreenshot={setReplayScreenshotSelection}
                        onCompareWithRecording={onCompareWithRecording}
                        events={debugEvents}
                        onSelectEvent={selectInspectorEvent}
                      />
                      </Suspense>
                      </LazyLoadBoundary>
                    ) : (replaying && browserReplaySession?.current_action) ? (
                      (() => {
                        const ca = browserReplaySession?.current_action
                        if (!ca) return null
                        return (
                          <div className="debugger-detail debugger-current-action">
                            <span className={`debugger-current-badge ${isReplayPaused ? 'paused' : 'running'}`}>{isReplayPaused ? 'Paused — about to execute' : 'Executing'}</span>
                            <div className="debugger-detail-head">
                              <span className="replay-event-phase">{formatDebugPhaseLabel(ca.phase)} {ca.action_index + 1}{formatDebugLeafSuffix(ca)}</span>
                              <strong>{ca.parent_action_name ? `${ca.parent_action_name} › ${ca.action_name || 'sub-request'}` : (ca.action_name || 'Next action')}</strong>
                              <span className="replay-event-target">{ca.method || ca.action_type} {ca.target || ca.selector}</span>
                            </div>
                            {isReplayPaused && <DebugNextRequest script={script} action={ca} values={runtimeVariablesUnavailable ? null : currentRuntimeLookup(currentRuntimeSnapshot)} runId={browserReplaySession?.run_id} />}
                            {isReplayPaused && <p className="debugger-current-hint">Press Step (F10) to execute this action, or Continue (F5) to run to the next breakpoint.</p>}
                          </div>
                        )
                      })()
                    ) : (
                      <div className="debugger-empty">
                        Select an action from the list to inspect its request and response.
                        {onCompareWithRecording && <> <button type="button" className="link-button" onClick={onCompareWithRecording}>Compare with a recording</button></>}
                      </div>
                    )}
                  </div>,
                  debugDetailHost,
                )}

                <section className="debugger-bottom" aria-label="Debug dock">
                  <EditorPaneResizer
                    orientation="horizontal"
                    className="debugger-resizer debugger-resizer-row"
                    active={activeDebuggerResize === 'bottom'}
                    label="Resize bottom panel"
                    title="Drag to resize · double-click to reset default height"
                    min={DEBUGGER_LAYOUT_LIMITS.bottom.min}
                    max={debuggerBottomMaximumHeight}
                    now={Math.min(debuggerBottomMaximumHeight, Math.max(DEBUGGER_LAYOUT_LIMITS.bottom.min, debuggerBottomHeight))}
                    onKeyDownCapture={e => handleDebuggerResizeKeyDown('bottom', e)}
                    onPointerDown={e => startDebuggerDrag('bottom', e)}
                    onDoubleClick={() => resetDebuggerPaneSize('bottom')}
                  />
                  <h3 className="sr-only">Debug logs and problems</h3>
                  <div className="debugger-bottom-tabs">
                    <button type="button" aria-label={dockCollapsed ? "Expand logs and problems" : "Collapse logs and problems"} onClick={() => setDockCollapsed(value => !value)}>{dockCollapsed ? "Expand" : "Collapse"}</button>
                    <TabList role="tablist" aria-label="Debug logs and problems" className="debugger-bottom-tab-list ux-underline-tabs">
                    <TooltipButton id="debug-bottom-tab-console" type="button" role="tab" aria-selected={debuggerBottomTab === 'console'} aria-controls={debuggerBottomTab === 'console' ? 'debug-bottom-panel-console' : undefined} className={debuggerBottomTab === 'console' ? 'active' : ''} onClick={() => { setDockCollapsed(false); setDebuggerBottomTab('console') }} title="Wire log — raw protocol request/response and engine output" tabIndex={(debuggerBottomTab === 'console') ? 0 : -1}>Engine logs</TooltipButton>
                    <TooltipButton id="debug-bottom-tab-timeline" type="button" role="tab" aria-selected={debuggerBottomTab === 'timeline'} aria-controls={debuggerBottomTab === 'timeline' ? 'debug-bottom-panel-timeline' : undefined} className={debuggerBottomTab === 'timeline' ? 'active' : ''} onClick={() => { setDockCollapsed(false); setDebuggerBottomTab('timeline') }} title="Flow log — actions, transactions, and variable changes in order" tabIndex={(debuggerBottomTab === 'timeline') ? 0 : -1}>Timeline</TooltipButton>
                    <button id="debug-bottom-tab-problems" type="button" role="tab" aria-selected={debuggerBottomTab === 'problems'} aria-controls={debuggerBottomTab === 'problems' ? 'debug-bottom-panel-problems' : undefined} className={debuggerBottomTab === 'problems' ? 'active' : ''} onClick={() => { setDockCollapsed(false); setDebuggerBottomTab('problems') }} tabIndex={(debuggerBottomTab === 'problems') ? 0 : -1} aria-label={`Problems: ${problemCount} script ${problemCount === 1 ? 'issue' : 'issues'}${runtimeFailures.length ? `, ${runtimeFailures.length} failed ${runtimeFailures.length === 1 ? 'execution' : 'executions'}` : ''}`}>
                      {/* The script's problems are the count Author shows; run failures are their own badge, never added in. */}
                      Problems{problemCount > 0 ? ` ${problemCount}` : ''}{runtimeFailures.length > 0 && <span className="debugger-tab-failed-count" aria-hidden="true"> · {runtimeFailures.length} failed</span>}
                    </button>

                    </TabList>
                  </div>
                  {debuggerBottomTab === 'console' ? (
                    <div id="debug-bottom-panel-console" className="debug-raw-panel debugger-console" role="tabpanel" aria-labelledby="debug-bottom-tab-console">
                      <div className="debug-raw-toolbar"><label><input type="checkbox" checked={rawLogs} onChange={e => setRawLogs(e.target.checked)} />Raw text</label>
                        <label>
                          <span>Level</span>
                          <select title={`Log filter level: ${debugRawLevel}`} value={debugRawLevel} onChange={e => setDebugRawLevel(e.target.value as ScriptDebugLogLevel | 'all')}>
                            <option value="all">All</option>
                            {DEBUG_LOG_LEVELS.map(level => <option key={level} value={level}>{level.toUpperCase()}+</option>)}
                          </select>
                        </label>
                        {multiVUser && (
                          <label>
                            <span>VUser</span>
                            <select
                              aria-label="Filter logs by VUser"
                              title={`Filter logs by VUser (${vuserFilterSelectValue})`}
                              value={vuserFilterSelectValue}
                              onChange={e => {
                                const val = e.target.value
                                if (val.startsWith('group:')) return
                                setDebugVUserFilter(val === 'all' ? 'all' : Number(val))
                              }}
                            >
                              <option value="all">All captured VUsers</option>
                              {vuserFilterGroupLabel && (
                                <option value={vuserFilterSelectValue}>{vuserFilterGroupLabel}</option>
                              )}
                              {typeof debugVUserFilter === 'number' && !capturedVUsers.includes(debugVUserFilter) && (
                                <option value={String(debugVUserFilter)}>{formatConcurrencyVUserLabel(debugVUserFilter)}</option>
                              )}
                              {capturedVUsers.map(vuserId => (
                                <option key={vuserId} value={String(vuserId)}>{formatConcurrencyVUserLabel(vuserId)}</option>
                              ))}
                            </select>
                          </label>
                        )}
                        <label>
                          <span>Search</span>
                          <input value={debugRawSearch} onChange={e => setDebugRawSearch(e.target.value)} placeholder="Filter raw output" />
                        </label>
                        <label className="checkbox-label replay-checkbox">
                          <input type="checkbox" checked={debugRawAutoScroll} onChange={e => setDebugRawAutoScroll(e.target.checked)} />
                          <span>Auto-scroll</span>
                        </label>
                        <button type="button" className="btn btn-sm btn-ghost" onClick={() => void navigator.clipboard?.writeText(debugRawOutputText)}>Copy</button>
                        <button type="button" className="btn btn-sm btn-ghost" onClick={() => { void exportGeneratedTextFile(debugRawOutputText || 'No raw output captured', `${sanitizeDownloadName(script.name, 'script')}-debug.log`) }}>Download</button>
                        <button type="button" className="btn btn-sm btn-ghost" onClick={() => setDebugRawClearedAt(browserReplaySession?.logs?.length || 0)}>Clear view</button>
                      </div>
                      <div ref={debugRawOutputRef} className={`debug-raw-output ${virtualizeDebugLogs ? 'virtualized' : ''}`}>
                        {rawLogs ? <pre>{debugRawOutputText || (browserReplaySession?.logs?.length ? 'No logs match the current filters.' : 'No logs captured yet.')}</pre> : debugFilteredLogs.length === 0 ? (
                          <span className="debug-log-empty">{browserReplaySession?.logs?.length ? 'No logs match the current filters.' : 'No raw output captured yet.'}</span>
                        ) : (
                          <div
                            className={virtualizeDebugLogs ? 'debug-log-virtual-list' : 'debug-log-list'}
                            style={virtualizeDebugLogs ? { height: `${debugLogVirtualizer.getTotalSize()}px` } : undefined}
                          >
                            {debugLogsToRender.map(({ entry, virtualItem }) => {
                              let jumpPosition: number | undefined
                              if (entry.event_index != null) {
                                if (entry.vuser_id != null) {
                                  jumpPosition = debugRowPositionByEventIndex.exact.get(`${entry.event_index}:${entry.vuser_id}`)
                                }
                                if (jumpPosition == null) {
                                  const candidate = debugRowPositionByEventIndex.byIndex.get(entry.event_index)
                                  if (
                                    candidate != null
                                    && (entry.vuser_id == null || debugEvents[candidate]?.vuser_id == null || debugEvents[candidate]?.vuser_id === entry.vuser_id)
                                  ) {
                                    jumpPosition = candidate
                                  }
                                }
                              } else if (entry.phase && entry.vuser_id != null) {
                                const targetIdx = entry.action_index ?? 0
                                const byVUser = debugEvents.findIndex(ev => (
                                  ev.phase === entry.phase
                                  && (ev.action_index ?? 0) === targetIdx
                                  && ev.vuser_id === entry.vuser_id
                                  && (entry.run_iteration == null || ev.run_iteration === entry.run_iteration)
                                ))
                                if (byVUser >= 0) jumpPosition = byVUser
                              } else if (entry.phase && entry.vuser_id == null) {
                                jumpPosition = debugRowPositionByKey.get(debugBreakpointKey(entry.phase, entry.action_index ?? 0))
                              }
                              const canJump = jumpPosition != null && !!debugEvents[jumpPosition]
                              return (
                                <button
                                  key={entry.id}
                                  ref={virtualItem ? debugLogVirtualizer.measureElement : undefined}
                                  data-index={virtualItem?.index}
                                  type="button"
                                  className={`debug-log-line level-${entry.level} ${canJump ? 'jumpable' : ''}`}
                                  disabled={!canJump}
                                  style={virtualItem ? { transform: `translateY(${virtualItem.start}px)` } : undefined}
                                  onClick={() => {
                                    if (jumpPosition == null) return
                                    setDebuggerTab(current => (current === 'help' || current === 'agent' || current === 'run-config' ? current : 'variables'))
                                    setExpandedReplayEvent(jumpPosition)
                                    onOpenRequestResponse?.()
                                    setDebugDetailCollapsed(false)
                                    setNarrowPane('editor')
                                  }}
                                >
                                  <DebugConsoleLogEntry entry={entry} />
                                </button>
                              )
                            })}
                          </div>
                        )}
                      </div>
                    </div>
                  ) : debuggerBottomTab === 'timeline' ? (
                    <div id="debug-bottom-panel-timeline" className="debugger-timeline" role="tabpanel" aria-labelledby="debug-bottom-tab-timeline">
                      {activeWorkspace === 'debug-summary' && dockCollapsed ? (
                        <p className="debugger-empty" data-testid="debugger-timeline-summary-active">
                          Transaction waterfall is shown in the Summary workspace above.
                          {onOpenRequestResponse && (
                            <> <button type="button" className="link-button" onClick={() => { onOpenRequestResponse?.(); setNarrowPane('editor') }}>Inspect requests</button></>
                          )}
                        </p>
                      ) : (
                        <>
                          {multiVUser && (
                            <div className="debug-raw-toolbar">
                              <label>
                                <span>VUser</span>
                                <select
                                  aria-label="Filter timeline by VUser"
                                  title={`Filter timeline by VUser (${vuserFilterSelectValue})`}
                                  value={vuserFilterSelectValue}
                                  onChange={e => {
                                    const val = e.target.value
                                    if (val.startsWith('group:')) return
                                    setDebugVUserFilter(val === 'all' ? 'all' : Number(val))
                                  }}
                                >
                                  <option value="all">All captured VUsers</option>
                                  {vuserFilterGroupLabel && (
                                    <option value={vuserFilterSelectValue}>{vuserFilterGroupLabel}</option>
                                  )}
                                  {typeof debugVUserFilter === 'number' && !capturedVUsers.includes(debugVUserFilter) && (
                                    <option value={String(debugVUserFilter)}>{formatConcurrencyVUserLabel(debugVUserFilter)}</option>
                                  )}
                                  {capturedVUsers.map(vuserId => (
                                    <option key={vuserId} value={String(vuserId)}>{formatConcurrencyVUserLabel(vuserId)}</option>
                                  ))}
                                </select>
                              </label>
                            </div>
                          )}
                          <DebugWaterfallPanel
                            events={timelineEvents}
                            eventIndices={timelineEventIndices}
                            allEvents={debugEvents}
                            mode={multiVUser ? 'concurrency' : 'single'}
                            selectedEventIndex={selectedReplayEventIndex}
                            onSelectEvent={jumpToEvent}
                            onInspectEvent={jumpToEvent}
                            canRevealInScript={canRevealInScript ?? (event => { const frame = replayFrameForEvent(event); return Boolean(frame && canInspectRuntimeFrame(frame)) })}
                            onRevealInScript={onRevealInScript ?? (event => { const frame = replayFrameForEvent(event); if (frame) { onInspectRuntimeFrame(frame); setNarrowPane('editor') } })}
                            canEditAction={canEditAction}
                            onEditAction={onEditAction}
                          />
                        </>
                      )}
                      <details><summary>Session lifecycle ({replayActivity.length})</summary>{replayActivity.map(item => <p key={item.id}>{formatDisplayDateTime(item.timestamp, { milliseconds: true })} · {item.title} · {item.detail}</p>)}</details>
                    </div>
                  ) : debuggerBottomTab === 'problems' ? (
                    <div id="debug-bottom-panel-problems" className="debugger-problems" role="tabpanel" aria-labelledby="debug-bottom-tab-problems">
                      <div className="debugger-problems-header">
                        <div>
                          <strong>{runtimeFailures.length} runtime failures · {problemCount} validation/editor issues</strong>
                          <span>Validation and editor issues remain visible in the Author inspector.</span>
                        </div>
                        <button type="button" className="btn btn-sm btn-ghost" onClick={handleValidateScript} disabled={saving || replaying || validating || !script.name}>
                          {validating ? 'Validating…' : 'Validate'}
                        </button>
                      </div>
                      <section aria-label="Runtime failures">
                        {concurrencySummaryErrors.length > 0 && (
                          <div className="concurrency-problems-groups">
                            {concurrencySummaryErrors.map((group, groupIndex) => {
                              const sampleIndex = (group.sample_event_ids || [])
                                .map(id => debugEvents.findIndex(ev => ev.event_id === id))
                                .find(idx => idx >= 0)
                              const groupKey = `${group.class}:${group.phase || ''}:${group.action}:${group.status_code || 0}:${group.message}:${groupIndex}`
                              return (
                                <div key={groupKey} className="debugger-problem-row error">
                                  <strong>{group.action || group.class} ({group.count})</strong>
                                  <span>{group.message}</span>
                                  {group.vusers_affected && group.vusers_affected.length > 0 && (
                                    <small>VUsers: {group.vusers_affected.map(id => formatConcurrencyVUserLabel(id)).join(', ')}</small>
                                  )}
                                  {sampleIndex != null && sampleIndex >= 0 && (
                                    <div className="debugger-problem-actions">
                                      <button type="button" className="btn btn-sm btn-ghost" onClick={() => jumpToEvent(sampleIndex)}>
                                        Inspect sample
                                      </button>
                                    </div>
                                  )}
                                </div>
                              )
                            })}
                          </div>
                        )}
                        {runtimeFailures.length ? runtimeFailures.map(({ event, index }) => <button className="debug-timeline-row" type="button" key={event.event_id || index} onClick={() => jumpToEvent(index)}><strong>{event.action_name}{event.vuser_id != null ? ` · ${formatConcurrencyVUserLabel(event.vuser_id)}` : ''} · {eventLocation(event)}</strong><span>{event.error_message || 'Execution failed'}</span><small>{event.status_code ? `Actual response: ${event.status_code}` : ''}</small></button>) : (concurrencySummaryErrors.length === 0 ? <p>{replayReport ? 'No runtime failures in retained evidence.' : 'Run the script to check runtime behavior.'}</p> : null)}
                      </section>
                      {problemCount === 0 ? (
                        <div className="debugger-empty">No validation warnings or authoring issues are currently reported.</div>
                      ) : (
                        <div className="debugger-problem-list">
                          {replayBlockers.length > 0 && (
                            <section className="debugger-problem-group" aria-label={`Blocking replay (${replayBlockers.length})`}>
                              <h4>Blocking replay ({replayBlockers.length})</h4>
                              {replayBlockers.map(issue => (
                                <div key={issue.id} className="debugger-problem-row error replay-blocker">
                                  <span>Blocker</span>
                                  <strong>{issue.title}</strong>
                                  {issue.source && <small>{issue.source}</small>}
                                  {issue.description && <small>{issue.description}</small>}
                                  <div className="debugger-problem-actions">
                                    {issue.onSelect && onSelectAdditionalIssue && (
                                      <button type="button" className="btn btn-sm btn-secondary" aria-label={`Select in Author: ${issue.title}`} onClick={() => onSelectAdditionalIssue(issue)}>Select in Author</button>
                                    )}
                                    {/* Each row's controls name its step, so tabbing through them says which one a delete removes. */}
                                    <button type="button" className="btn btn-sm btn-ghost" aria-label={`Delete blocked action: ${issue.title}`} onClick={issue.onDelete}>Delete blocked action</button>
                                  </div>
                                </div>
                              ))}
                            </section>
                          )}
                          {jsonParseMessage && (
                            <div className="debugger-problem-row error">
                              <span>JSON</span>
                              <strong>{jsonParseMessage}</strong>
                            </div>
                          )}
                          {error && (
                            <div className="debugger-problem-row error">
                              <span>Error</span>
                              <strong>{error}</strong>
                            </div>
                          )}
                          {warnings.map((warning, index) => (
                            <div key={`runtime-warning-${index}`} className="debugger-problem-row warning">
                              <span>Warning</span>
                              <strong>{warning}</strong>
                            </div>
                          ))}
                          {scriptLevelIssues.map(issue => (
                            <div key={issue.id} className={`debugger-problem-row ${issue.severity}`}>
                              <span>{issue.severity}</span>
                              <strong>{issue.message}</strong>
                            </div>
                          ))}
                          {actionProblemRows.slice(0, problemRowsLimit).map(({ issue, row }) => (
                            <button
                              key={issue.id}
                              type="button"
                              className={`debugger-problem-row ${issue.severity} action-problem`}
                              onClick={() => {
                                onSelectProblemAction(row)
                              }}
                            >
                              <span>{row.phaseLabel} {row.actionIndex + 1}</span>
                              <strong>{row.action.name || issue.message}</strong>
                              <small>{row.action.name ? issue.message : ''}</small>
                            </button>
                          ))}
                          {actionProblemRows.length > problemRowsLimit && (
                            <button
                              type="button"
                              className="btn btn-sm btn-ghost"
                              onClick={() => setProblemRowsLimit(limit => limit + 100)}
                            >
                              Show next {Math.min(100, actionProblemRows.length - problemRowsLimit)} action problems ({actionProblemRows.length - problemRowsLimit} remaining)
                            </button>
                          )}
                          {additionalIssues
                            .filter(issue => issue.id !== 'json-parse-error' && issue.id !== 'current-error' && !issue.id.startsWith('runtime-warning-') && !replayBlockers.some(blocker => blocker.id === issue.id))
                            .map(issue => {
                              const severityClass = issue.severity === 'blocker' ? 'error' : issue.severity
                              const badgeLabel = issue.severity === 'blocker' ? 'Blocker' : issue.source || issue.severity
                              if (issue.onSelect && onSelectAdditionalIssue) {
                                return (
                                  <button
                                    key={issue.id}
                                    type="button"
                                    className={`debugger-problem-row ${severityClass} action-problem`}
                                    onClick={() => onSelectAdditionalIssue(issue)}
                                  >
                                    <span>{badgeLabel}</span>
                                    <strong>{issue.title}</strong>
                                    {issue.description && <small>{issue.description}</small>}
                                  </button>
                                )
                              }
                              return (
                                <div key={issue.id} className={`debugger-problem-row ${severityClass}`}>
                                  <span>{badgeLabel}</span>
                                  <strong>{issue.title}</strong>
                                  {issue.description && <small>{issue.description}</small>}
                                </div>
                              )
                            })}
                        </div>
                      )}
                    </div>
                  ) : null}

                </section>
              </div>

              <div className="debugger-statusbar">
                <span className="debugger-statusbar-item">Group: {replayReport?.group || replayOptions.groupName || 'replay'}</span>
                <span className="debugger-statusbar-item">Protocol: {replayReport?.protocol || script.protocol}</span>
                {/* After a run its counts are in the session bar. */}
                {!replayReport && <span className="debugger-statusbar-item">{debugActionRows.length} actions planned</span>}
                {replayReport?.completed_at && <span className="debugger-statusbar-item">Completed {formatReplayTime(replayReport.completed_at)}</span>}
                {debugBreakpoints.length > 0 && <span className="debugger-statusbar-item">{debugBreakpoints.length} breakpoint{debugBreakpoints.length === 1 ? '' : 's'}</span>}
              </div>
            </div>
          </div>
  )
}

const PREVIEW_BODY_LIMIT = 4000
const PREVIEW_TITLES: Record<PreviewSegment['kind'], string | undefined> = {
  text: undefined,
  value: 'This session\u2019s current value',
  unresolved: 'No value yet; it is sent as written unless an earlier step provides it',
  secret: 'Project secret; resolved when the step runs. Debugger evidence can contain the resolved value.',
  generated: 'Generated when the step runs',
}

/** A template with the session's current values filled in, each kind marked. */
export function PreviewText({ segments, highlightText }: { segments: PreviewSegment[]; highlightText?: boolean }) {
  return <>{segments.map((segment, index) => segment.kind === 'text'
    ? <span key={index}>{highlightText ? <DebugLogHighlightedText text={segment.text} /> : segment.text}</span>
    : <span key={index} className={`debug-preview-${segment.kind}`} title={PREVIEW_TITLES[segment.kind]}>{segment.text}</span>)}</>
}

function isSensitivePreviewKey(name: string): boolean {
  const trimmed = name.trim()
  if (!trimmed || isCredentialLocatorName(trimmed)) return false
  return (
    isSensitiveCredentialPreviewHeader(trimmed) ||
    isSensitiveCredentialPreviewName(trimmed) ||
    isPasswordLikeFieldName(trimmed)
  )
}

function maskSensitivePreviewText(
  rawText: string,
  values: Readonly<Record<string, string>> | null,
  runId: string | undefined,
  reveal: boolean,
): { segments: PreviewSegment[]; hasMasked: boolean } {
  let hasMasked = false
  const sensitiveTemplateExprs = new Set<string>()
  let workingText = rawText.replace(
    /([?&]|^)([A-Za-z0-9_.-]+)=([^&#\s]+)/g,
    (full, prefix: string, key: string, val: string) => {
      if (!val || !isSensitivePreviewKey(key)) return full
      const singleTemplate = /^\{\{\s*([^{}]+?)\s*\}\}$/.exec(val)
      if (singleTemplate) {
        const expr = singleTemplate[1].trim()
        if (values?.[expr] !== undefined) {
          sensitiveTemplateExprs.add(expr)
          hasMasked = true
        }
        return full
      }
      hasMasked = true
      return reveal ? full : `${prefix}${key}=${MASKED_VALUE}`
    },
  )
  workingText = workingText.replace(
    /("([A-Za-z0-9_.-]+)"\s*:\s*")([^"]*)(")/g,
    (full, open: string, key: string, val: string, close: string) => {
      if (!val || !isSensitivePreviewKey(key)) return full
      const singleTemplate = /^\{\{\s*([^{}]+?)\s*\}\}$/.exec(val)
      if (singleTemplate) {
        const expr = singleTemplate[1].trim()
        if (values?.[expr] !== undefined) {
          sensitiveTemplateExprs.add(expr)
          hasMasked = true
        }
        return full
      }
      hasMasked = true
      return reveal ? full : `${open}${MASKED_VALUE}${close}`
    },
  )
  const rawSegments = previewTemplate(rawText, values, runId)
  for (const match of rawText.matchAll(/\{\{\s*([^{}]+?)\s*\}\}/g)) {
    const expr = match[1]
    if (expr === 'run.id' || expr.startsWith('secret.') || expr.startsWith('fn.') || expr.startsWith('fake.')) continue
    if (values?.[expr] === undefined) continue
    const leaf = expr.split('.').pop() || expr
    if (isSensitivePreviewKey(leaf) || isSensitivePreviewKey(expr)) {
      sensitiveTemplateExprs.add(expr)
      hasMasked = true
    }
  }
  if (reveal || !hasMasked) {
    return { segments: rawSegments, hasMasked }
  }
  const maskedValues: Record<string, string> | null = values
    ? Object.fromEntries(
        Object.entries(values).map(([k, v]) => {
          const leaf = k.split('.').pop() || k
          const shouldMask = sensitiveTemplateExprs.has(k) || isSensitivePreviewKey(leaf) || isSensitivePreviewKey(k)
          return [k, shouldMask ? MASKED_VALUE : v]
        }),
      )
    : null
  return {
    segments: previewTemplate(workingText, maskedValues, runId),
    hasMasked,
  }
}

/**
 * The request a paused session runs next, as VuGen's next-step view shows it:
 * the action's target, headers and body with the values this session holds
 * now. Values an earlier step has yet to provide stay as written.
 */
export function DebugNextRequest({ script, action, values, runId }: { script: ScriptDefinition; action: ScriptDebugAction; values: Readonly<Record<string, string>> | null; runId?: string }) {
  const actionIdentity = `${action.event_index ?? ''}:${action.phase}:${action.action_index}:${action.request_index ?? ''}:${(action.step_path || []).join('/')}`
  const [prevActionIdentity, setPrevActionIdentity] = useState(actionIdentity)
  const [copiedKey, setCopiedKey] = useState<string | null>(null)
  const [revealSensitive, setRevealSensitive] = useState(false)
  const [headerRevealOverrides, setHeaderRevealOverrides] = useState<Record<string, boolean>>({})
  if (prevActionIdentity !== actionIdentity) {
    setPrevActionIdentity(actionIdentity)
    setCopiedKey(null)
    setRevealSensitive(false)
    setHeaderRevealOverrides({})
  }
  const definition = debugNextAction(script, action)
  if (!definition) return null
  const { target, headers, body } = debugNextRequestParts(definition)
  if (!target && !headers.length && !body) return null
  const shownBody = body && body.length > PREVIEW_BODY_LIMIT ? `${body.slice(0, PREVIEW_BODY_LIMIT)}…` : body
  const targetPreview = target ? maskSensitivePreviewText(target, values, runId, revealSensitive) : null
  const bodyPreview = shownBody ? maskSensitivePreviewText(shownBody, values, runId, revealSensitive) : null
  const hasMaskedTargetOrBody = Boolean(targetPreview?.hasMasked || bodyPreview?.hasMasked)
  const resolvedHeaderRecord: Record<string, string> = {}
  const sensitiveHeaderNames: string[] = []
  for (const [name, value] of headers) {
    if (!name) continue
    const headerPreview = maskSensitivePreviewText(value, values, runId, true)
    const resolved = headerPreview.segments.map(segment => segment.text).join('')
    const isPureUnresolvedTemplate = /^\{\{\s*[^{}]+?\s*\}\}$/.test(value.trim()) && !headerPreview.segments.some(seg => seg.kind === 'value')
    const hasSecretReference = headerPreview.segments.some(seg => seg.kind === 'secret')
    const isSensitiveHeader = Boolean(resolved && !isPureUnresolvedTemplate && !hasSecretReference && (isSensitivePreviewKey(name) || headerPreview.hasMasked))
    if (isSensitiveHeader && !sensitiveHeaderNames.includes(name)) {
      sensitiveHeaderNames.push(name)
    }
    const showHeaderValue = (headerRevealOverrides[name] ?? revealSensitive) || !isSensitiveHeader
    const displayedValue = showHeaderValue ? resolved : MASKED_VALUE
    resolvedHeaderRecord[name] = resolvedHeaderRecord[name] !== undefined
      ? `${resolvedHeaderRecord[name]}, ${displayedValue}`
      : displayedValue
  }
  const toggleHeaderReveal = (name: string) => {
    setHeaderRevealOverrides(prev => ({
      ...prev,
      [name]: !(prev[name] ?? revealSensitive),
    }))
  }
  const handleCopy = (key: string, val: string) => {
    setCopiedKey(key)
    void navigator.clipboard?.writeText(val)
  }
  return (
    <section className="debugger-next-request" aria-label="Next request">
      <div className="debugger-next-request-head" style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '8px' }}>
        <h4>Next request <small>{values ? 'with this session\u2019s current values' : 'this session\u2019s values are not available, so references show as written'}</small></h4>
        {hasMaskedTargetOrBody && (
          <button
            type="button"
            className="btn btn-sm btn-ghost inspector-header-reveal-btn"
            onClick={() => {
              setRevealSensitive(prev => !prev)
              setHeaderRevealOverrides({})
            }}
            aria-label={revealSensitive ? 'Hide sensitive request values' : 'Show sensitive request values'}
          >
            {revealSensitive ? 'Hide' : 'Show value'}
          </button>
        )}
      </div>
      {target && targetPreview && <p className="debugger-next-request-line"><code className="debug-log-token token-method">{definition.method || action.method || action.action_type}</code> <PreviewText segments={targetPreview.segments} highlightText /></p>}
      {headers.length > 0 && (
        <div className="debugger-next-request-headers">
          <InspectorHeaderTable
            direction="request"
            headers={resolvedHeaderRecord}
            sources={{ authored: { action: definition, http: script.config?.http }, view: 'scripted' }}
            label="Next request headers"
            copyKeyPrefix="next-req-hdr"
            copiedKey={copiedKey}
            onCopy={handleCopy}
          />
          {sensitiveHeaderNames.map(name => {
            const isRevealed = headerRevealOverrides[name] ?? revealSensitive
            return (
              <button
                key={name}
                type="button"
                className="btn btn-sm btn-ghost inspector-header-reveal-btn"
                aria-label={isRevealed ? `Hide ${name} value` : `Show ${name} value`}
                onClick={() => toggleHeaderReveal(name)}
              >
                {isRevealed ? 'Hide' : 'Show value'}
              </button>
            )
          })}
        </div>
      )}
      {shownBody && bodyPreview && <pre className="debugger-next-request-body"><PreviewText segments={bodyPreview.segments} highlightText /></pre>}
    </section>
  )
}
