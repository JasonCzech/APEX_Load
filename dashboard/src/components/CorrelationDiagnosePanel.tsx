import CorrelationRelationshipCoverage from './CorrelationRelationshipCoverage'
import { admitRelationshipEvidence } from './correlationEvidenceAdmission'
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import type {
  CorrelationDiagnoseResponse,
  CorrelationRepairSuggestion,
  CorrelationStep,
  ScriptDefinition,
  ScriptExtractorDefinition,
  ScriptReplayActionEvent,
} from '../types/scripts'
import type { ScriptRecordingStatus } from '../hooks/api/useScriptApi'
import { ApiError } from '../hooks/apiClient'
import { useCorrelationRulesetApi } from '../hooks/api/useCorrelationRulesetApi'
import {
  diagnoseReplaySummary,
  duplicateCorrelationStepIds,
  formatStepLocation,
  HarToStepsLimitError,
  harToSteps,
  nestedCorrelationStepIds,
  normalizeStepPhase,
  resolveStepTarget,
  stepRefForCorrelationStep,
  replayEventsToSteps,
  type BrokenExtractorFinding,
  type GroupedCorrelationCandidate,
  type ScriptStepRef,
  type SuggestedExtractorFix,
  type UnresolvedVariableFinding,
} from './correlationDiagnose'
import {
  repairLocationsFromSuggestion,
  type CorrelationApplyResult,
  type CorrelationExtractorRepair,
} from './scriptCorrelationRepair'
import type { RecordingDiffReviewRequest, RecordingDiffSavedRunContext } from './RecordingDiffPanel'
import './RecordingDiffPanel.css'

export type { CorrelationDiffRow, ScriptStepPhase, ScriptStepRef, SuggestedExtractorFix } from './correlationDiagnose'
export type RecordingStatusState = 'idle' | 'loading' | 'ready' | 'error'

type DiffViewMode = 'variable' | 'step'
type DiffCategoryFilter = 'all' | 'broken' | 'unresolved' | 'candidates'
type DiffPhaseFilter = 'all' | 'init' | 'action' | 'teardown'

// Keep uploaded evidence within the same envelope as the 2 MiB correlation
// diagnosis route. The entry/content limits also bound object walking after
// JSON parsing, including compact HARs with very large arrays.
const CORRELATION_HAR_MAX_FILE_BYTES = 2 * 1024 * 1024
const CORRELATION_HAR_MAX_ENTRIES = 4096
const CORRELATION_HAR_MAX_DECODED_CHARS = 2 * 1024 * 1024

export interface CorrelationDiagnosePanelProps {
  script?: Pick<ScriptDefinition, 'init' | 'actions' | 'teardown'> | null
  scriptId?: string | null
  replaySessionId?: string
  replayTerminal?: boolean
  replayMatchesCurrentScript?: boolean
  projectId?: string
  events: ScriptReplayActionEvent[] | undefined
  recordingStatus?: ScriptRecordingStatus | null
  recordingStatusState?: RecordingStatusState
  onRetryRecordingStatus?: () => void
  diagnosisKey?: string
  /**
   * Serialized editable-actions key for the current draft (null while the JSON
   * buffer is dirty/invalid). When provided, the panel snapshots it at
   * diagnosis time and distinguishes its own applied fixes (which keep the
   * presented diagnosis usable) from external draft edits (which disable the
   * remaining automatic applies).
   */
  currentEditableActionsKey?: string | null
  actionCount?: number
  savedRunContext?: RecordingDiffSavedRunContext | null
  diagnoseWithBaseline?: (scriptId: string, replay: CorrelationStep[], replaySessionId?: string) => Promise<CorrelationDiagnoseResponse>
  diagnoseWithUpload?: (recorded: CorrelationStep[], replay: CorrelationStep[]) => Promise<CorrelationDiagnoseResponse>
  onAddExtractor?: (
    actionIndex: number,
    extractor: ScriptExtractorDefinition,
    repair?: CorrelationExtractorRepair,
    step?: ScriptStepRef | null,
  ) => CorrelationApplyResult
  onApplyExtractor?: (actionIndex: number, extractor: ScriptExtractorDefinition, step?: ScriptStepRef) => void
  onReviewCorrelation?: (request: RecordingDiffReviewRequest) => void
  onSelectAction?: (actionIndex: number, step?: ScriptStepRef) => void
  onInspectEvent?: (eventIndex: number) => void
  onSummaryCountChange?: (count: number) => void
}

function baselineUnavailableMessage(reason?: string): string {
  switch (reason) {
    case 'raw_baseline_unavailable':
      return 'This recording has only a scrubbed baseline. Configure baseline encryption and capture it again to enable diagnosis.'
    case 'baseline_empty':
      return 'The stored recording does not contain any diagnosable requests.'
    case 'baseline_not_found':
      return 'No stored baseline is available for this script.'
    case 'legacy_encryption_recapture_required':
      return 'This baseline was captured with a legacy encryption format that can no longer be read. Capture a new recording to re-enable correlation diagnosis.'
    default:
      return reason || 'The stored baseline is disclosure-safe but cannot be used for correlation diagnosis.'
  }
}

function suggestionIdentity(suggestion: CorrelationRepairSuggestion): string {
  return [
    suggestion.rule_id,
    suggestion.source_step_id,
    suggestion.failing_step_id ?? '',
    suggestion.extractor?.name ?? '',
    suggestion.extractor?.source ?? '',
    suggestion.extractor?.extract_type ?? '',
    suggestion.extractor?.expression ?? '',
  ].join('\u0000')
}

function localFixIdentity(rowLocation: string, fix: SuggestedExtractorFix): string {
  const fixLocation = fix.stepLocationLabel || `#${fix.actionIndex + 1}`
  return [
    rowLocation,
    fixLocation,
    fix.variableName,
    fix.extractor.name ?? '',
    fix.extractor.source ?? '',
    fix.extractor.type ?? '',
    fix.extractor.expression ?? '',
  ].join('\u0000')
}

function boundedDiagnosisError(error: unknown, fallback: string): string {
  if (!(error instanceof ApiError)) return fallback
  const message = error.message.replace(/\s+/g, ' ').trim().slice(0, 240)
  return message ? `Diagnosis failed: ${message}` : fallback
}

function isFlatActionStep(step?: ScriptStepRef | null): boolean {
  if (!step) return true
  return step.phase === 'action' && (!step.stepPath || step.stepPath.length === 0)
}

function formatSamplePreview(value?: string): string {
  if (!value) return '—'
  return value.length > 42 ? `${value.slice(0, 39)}…` : value
}

function formatExtractorRule(ext: Pick<ScriptExtractorDefinition, 'source' | 'type' | 'expression'>): string {
  const src = ext.source || 'body'
  return `${src} · ${ext.type}`
}

function stepMatchesPhase(step: ScriptStepRef | undefined, phaseFilter: DiffPhaseFilter): boolean {
  if (phaseFilter === 'all') return true
  return normalizeStepPhase(step?.phase) === phaseFilter
}

function statusPillTone(statusCode?: number, success?: boolean): string {
  if (success === false || (typeof statusCode === 'number' && statusCode >= 400)) return 'error'
  return 'passed'
}

// Record-vs-replay correlation diagnosis: diff the current replay against the
// recorded baseline (stored server-side, or an uploaded HAR) and surface ranked
// extractor fixes, broken extractors, and blocked upstream dependencies.
export function CorrelationDiagnosePanel({
  script,
  scriptId = null,
  replaySessionId,
  replayTerminal = false,
  replayMatchesCurrentScript = false,
  projectId,
  events,
  recordingStatus = null,
  recordingStatusState = 'ready',
  onRetryRecordingStatus,
  diagnosisKey,
  currentEditableActionsKey,
  actionCount,
  savedRunContext = null,
  diagnoseWithBaseline,
  diagnoseWithUpload,
  onAddExtractor,
  onApplyExtractor,
  onReviewCorrelation,
  onSelectAction,
  onInspectEvent,
  onSummaryCountChange,
}: CorrelationDiagnosePanelProps) {
  const rulesetApi = useCorrelationRulesetApi()
  const searchInputId = useId()
  const phaseSelectId = useId()
  const [suggestions, setSuggestions] = useState<CorrelationRepairSuggestion[] | null>(null)
  const [presentedDiagnosisKey, setPresentedDiagnosisKey] = useState<string | null>(null)
  const [diagnosisCoverage, setDiagnosisCoverage] = useState<Pick<CorrelationDiagnoseResponse, 'compared_recorded_steps' | 'total_recorded_steps' | 'truncated' | 'relationship_coverage'> | null>(null)
  const [automaticRepairSupported, setAutomaticRepairSupported] = useState(false)
  const [running, setRunning] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [savedSessionExpired, setSavedSessionExpired] = useState(false)
  const [applicationResults, setApplicationResults] = useState<Map<string, CorrelationApplyResult>>(new Map())
  const [appliedLocalFixKeys, setAppliedLocalFixKeys] = useState<Set<string>>(new Set())
  const [appliedLocalFixes, setAppliedLocalFixes] = useState<Map<string, { rowLocation: string; fix: SuggestedExtractorFix }>>(new Map())
  const [appliedCandidateKeys, setAppliedCandidateKeys] = useState<Set<string>>(new Set())
  const [appliedCandidates, setAppliedCandidates] = useState<Map<string, GroupedCorrelationCandidate>>(new Map())
  const [savedRuleset, setSavedRuleset] = useState(false)
  const [savingRuleset, setSavingRuleset] = useState(false)
  const [viewMode, setViewMode] = useState<DiffViewMode>('variable')
  const [categoryFilter, setCategoryFilter] = useState<DiffCategoryFilter>('all')
  const [phaseFilter, setPhaseFilter] = useState<DiffPhaseFilter>('all')
  const [searchQuery, setSearchQuery] = useState('')
  const [showCleanSteps, setShowCleanSteps] = useState(false)

  // True once the editable draft changed in a way this panel did not cause
  // (manual edit, other tooling) after a diagnosis was presented. The
  // presented suggestions stay visible, but automatic applies are disabled
  // because their raw offsets were proven against the diagnosis-time draft.
  const [externallyEdited, setExternallyEdited] = useState(false)
  const diagnosisRequestRef = useRef(0)
  const rulesetSaveRequestRef = useRef(0)
  const rulesetSaveInFlightKeysRef = useRef<Set<string>>(new Set())
  const appliedSuggestionKeysRef = useRef<Set<string>>(new Set())
  const appliedLocalFixKeysRef = useRef<Set<string>>(new Set())
  const appliedCandidateKeysRef = useRef<Set<string>>(new Set())
  // The editable-actions key this diagnosis currently trusts: seeded at
  // diagnosis time and advanced whenever the key change was produced by one of
  // this panel's own applies.
  const trustedEditableActionsKeyRef = useRef<string | null | undefined>(undefined)
  const panelMutationPendingRef = useRef(false)
  // Failing steps already rewritten by an apply. Any later suggestion whose
  // offsets target the same step falls back to extractor-only, because those
  // offsets were computed against the pre-repair request content.
  const repairedActionIndexesRef = useRef<Set<number>>(new Set())
  const harUploadInputRef = useRef<HTMLInputElement>(null)

  const effectiveActionCount = actionCount ?? (script?.actions?.length ?? 0)

  // These scans are O(replay size); memoize them so replay-progress renders and
  // debug-tab keystrokes do not rescan the whole event list.
  const replaySteps = useMemo(() => replayEventsToSteps(events), [events])
  const replayStepById = useMemo(() => {
    const map = new Map<number, CorrelationStep>()
    for (const step of replaySteps) {
      if (!map.has(step.id)) map.set(step.id, step)
    }
    return map
  }, [replaySteps])
  const ambiguousStepIds = useMemo(() => duplicateCorrelationStepIds(replaySteps), [replaySteps])
  const nestedStepIds = useMemo(() => nestedCorrelationStepIds(replaySteps), [replaySteps])
  const replaySummary = useMemo(
    () => (script ? diagnoseReplaySummary(script, events, { evidenceTrimmed: savedRunContext?.evidenceTrimmed }) : null),
    [script, events, savedRunContext?.evidenceTrimmed],
  )
  const localDiffRows = useMemo(() => replaySummary?.rows ?? [], [replaySummary])

  // The key identifies the diagnosis inputs (replay identity). The live draft
  // and replayMatchesCurrentScript are deliberately excluded: applying one
  // suggestion edits the draft, and that must not wipe the presented diagnosis
  // or the per-suggestion applied/failed results.
  const effectiveDiagnosisKey = useMemo(() => JSON.stringify({
    // A caller-provided diagnosis key identifies the evidence revision, but
    // it must not replace the authorization/resource scope. Otherwise a
    // project switch that happens to reuse the same key can expose or save
    // suggestions from the previous project.
    diagnosisKey: diagnosisKey ?? null,
    projectId: projectId ?? null,
    scriptId,
    replaySessionId: replaySessionId ?? null,
    actionCount: effectiveActionCount,
    eventCount: events?.length ?? 0,
    replayTerminal,
    savedRunName: savedRunContext?.name ?? null,
    savedRunMatches: savedRunContext?.revisionMatchesDraft ?? null,
  }), [diagnosisKey, projectId, scriptId, replaySessionId, effectiveActionCount, events, replayTerminal, savedRunContext?.name, savedRunContext?.revisionMatchesDraft])

  const initialReplayMatchesRef = useRef<{ key: string; matches: boolean }>({
    key: effectiveDiagnosisKey,
    matches: currentEditableActionsKey === undefined ? true : replayMatchesCurrentScript,
  })
  if (initialReplayMatchesRef.current.key !== effectiveDiagnosisKey) {
    initialReplayMatchesRef.current = {
      key: effectiveDiagnosisKey,
      matches: currentEditableActionsKey === undefined ? true : replayMatchesCurrentScript,
    }
  }

  const activeDiagnosisKeyRef = useRef(effectiveDiagnosisKey)
  activeDiagnosisKeyRef.current = effectiveDiagnosisKey
  const currentSuggestions = presentedDiagnosisKey === effectiveDiagnosisKey ? suggestions : null
  const currentDiagnosisCoverage = presentedDiagnosisKey === effectiveDiagnosisKey ? diagnosisCoverage : null

  const clearDiagnosisState = () => {
    diagnosisRequestRef.current += 1
    rulesetSaveRequestRef.current += 1
    setSuggestions(null)
    setPresentedDiagnosisKey(null)
    setDiagnosisCoverage(null)
    setAutomaticRepairSupported(false)
    setRunning(false)
    setError(null)
    setSavedSessionExpired(false)
    setSavedRuleset(false)
    setSavingRuleset(false)
    setApplicationResults(new Map())
    setAppliedLocalFixKeys(new Set())
    setAppliedLocalFixes(new Map())
    setAppliedCandidateKeys(new Set())
    setAppliedCandidates(new Map())
    setExternallyEdited(false)
    setCategoryFilter('all')
    setPhaseFilter('all')
    setSearchQuery('')
    setShowCleanSteps(false)
    trustedEditableActionsKeyRef.current = undefined
    panelMutationPendingRef.current = false
    repairedActionIndexesRef.current = new Set()
    appliedSuggestionKeysRef.current = new Set()
    appliedLocalFixKeysRef.current = new Set()
    appliedCandidateKeysRef.current = new Set()
  }

  useEffect(clearDiagnosisState, [effectiveDiagnosisKey])

  useEffect(() => {
    // Distinguish this panel's own applies from external draft edits. An apply
    // advances the trusted key; any other change (including a dirty JSON
    // buffer, which reports null) marks the presented diagnosis as drifted.
    if (presentedDiagnosisKey === null && appliedLocalFixKeys.size === 0 && appliedCandidateKeys.size === 0) return
    if (currentEditableActionsKey === undefined) return
    if (trustedEditableActionsKeyRef.current === undefined) {
      trustedEditableActionsKeyRef.current = currentEditableActionsKey
    }
    if (currentEditableActionsKey === trustedEditableActionsKeyRef.current) return
    if (panelMutationPendingRef.current && currentEditableActionsKey !== null) {
      trustedEditableActionsKeyRef.current = currentEditableActionsKey
      panelMutationPendingRef.current = false
      return
    }
    setExternallyEdited(true)
  }, [currentEditableActionsKey, presentedDiagnosisKey, appliedLocalFixKeys.size, appliedCandidateKeys.size])

  useEffect(() => {
    const localCount = replaySummary?.actionableCount ?? 0
    const serverCount = currentSuggestions?.length ?? 0
    onSummaryCountChange?.(localCount + serverCount)
    return () => {
      onSummaryCountChange?.(0)
    }
  }, [replaySummary?.actionableCount, currentSuggestions?.length, onSummaryCountChange])

  const canMutateLocalDraft =
    (currentEditableActionsKey === undefined || initialReplayMatchesRef.current.matches) &&
    !externallyEdited &&
    (savedRunContext ? savedRunContext.revisionMatchesDraft : true)

  const resolveStepForObservationId = (stepId: number): ScriptStepRef => {
    const matched = replayStepById.get(stepId)
    const fromStep = matched ? stepRefForCorrelationStep(matched) : null
    if (fromStep) return fromStep
    return { phase: 'action', actionIndex: stepId }
  }

  const isStepEditable = (step: ScriptStepRef): boolean => {
    if (step.actionIndex < 0) return false
    if (script) {
      return resolveStepTarget(script, step) !== null
    }
    if (step.phase === 'action') {
      return step.actionIndex < effectiveActionCount
    }
    return true
  }

  const saveAsRuleset = async () => {
    if (!projectId || !currentSuggestions) return
    const saveDiagnosisKey = effectiveDiagnosisKey
    // Resetting the presentation invalidates a stale response, but it cannot
    // cancel a create request that already reached the server. Keep a
    // per-diagnosis synchronous fence until that request settles so resetting
    // and immediately diagnosing the same evidence cannot create duplicates.
    if (rulesetSaveInFlightKeysRef.current.has(saveDiagnosisKey)) return
    const saveRequestID = ++rulesetSaveRequestRef.current
    const isCurrentSave = () => (
      activeDiagnosisKeyRef.current === saveDiagnosisKey
      && rulesetSaveRequestRef.current === saveRequestID
    )
    const uniqueRules = new Map<string, {
      name: string
      rule_id: string
      source: string
      extract_type: string
      expression: string
      confidence: number
    }>()
    currentSuggestions
      .filter(s => s.extractor)
      .forEach(s => {
        const rule = {
          name: s.extractor!.name || 'correlation_value',
          rule_id: s.rule_id,
          source: s.extractor!.source,
          extract_type: s.extractor!.extract_type,
          expression: s.extractor!.expression,
          confidence: s.confidence,
        }
        const identity = [rule.rule_id, rule.name, rule.source, rule.extract_type, rule.expression].join('\u0000')
        const previous = uniqueRules.get(identity)
        if (!previous || rule.confidence > previous.confidence) uniqueRules.set(identity, rule)
      })
    const rules = [...uniqueRules.values()]
    if (rules.length === 0) return
    rulesetSaveInFlightKeysRef.current.add(saveDiagnosisKey)
    setSavingRuleset(true)
    setError(null)
    try {
      await rulesetApi.createCorrelationRuleset({ project_id: projectId, name: 'Diagnosed correlations', rules })
      if (isCurrentSave()) setSavedRuleset(true)
    } catch {
      if (isCurrentSave()) setError('Could not save the suggestions as a ruleset.')
    } finally {
      rulesetSaveInFlightKeysRef.current.delete(saveDiagnosisKey)
      if (isCurrentSave()) {
        setSavingRuleset(false)
      }
    }
  }

  const hasBaseline =
    recordingStatusState === 'ready' &&
    !!recordingStatus?.exists &&
    recordingStatus.correlation_usable !== false &&
    !!scriptId &&
    !savedSessionExpired
  const trustedServerReplay = !!scriptId && !!replaySessionId && replayTerminal && replayMatchesCurrentScript
  const diagnosisReady = replayTerminal && replayMatchesCurrentScript && replaySteps.length > 0 && ambiguousStepIds.length === 0 && nestedStepIds.length === 0
  const baselineTruncated = recordingStatus?.correlation_truncated === true
  const baselineTotal = recordingStatus?.request_count
  const baselineRetained = recordingStatus?.correlation_request_count ?? recordingStatus?.request_count

  const present = (response: CorrelationDiagnoseResponse, supportsAutomaticRepair: boolean) => {
    setSuggestions(response.suggestions || [])
    setPresentedDiagnosisKey(effectiveDiagnosisKey)
    setAutomaticRepairSupported(supportsAutomaticRepair)
    setDiagnosisCoverage({
      // Missing coverage metadata is not evidence of a comparison. Treat it
      // as zero so an older or malformed response cannot produce a clean claim.
      compared_recorded_steps: response.compared_recorded_steps ?? 0,
      total_recorded_steps: response.total_recorded_steps ?? 0,
      truncated: response.truncated,
      relationship_coverage: response.relationship_coverage,
    })
    // A fresh diagnosis produces a new suggestion set, so re-enable "Save as
    // ruleset" — otherwise it stays stuck disabled for the rest of the session
    // after the first save. Applied-state is per-suggestion and also resets.
    setSavedRuleset(false)
    setApplicationResults(new Map())
    // Snapshot the draft state this diagnosis was proven against.
    setExternallyEdited(false)
    trustedEditableActionsKeyRef.current = currentEditableActionsKey
    panelMutationPendingRef.current = false
    repairedActionIndexesRef.current = new Set()
    appliedSuggestionKeysRef.current = new Set()
  }

  const runBaseline = async () => {
    if (!scriptId || !trustedServerReplay || !diagnosisReady || !diagnoseWithBaseline) return
    const requestId = ++diagnosisRequestRef.current
    const requestDiagnosisKey = effectiveDiagnosisKey
    setRunning(true)
    setError(null)
    try {
      const response = await diagnoseWithBaseline(scriptId, replaySteps, replaySessionId)
      if (diagnosisRequestRef.current === requestId && activeDiagnosisKeyRef.current === requestDiagnosisKey) present(response, true)
    } catch (cause: unknown) {
      if (diagnosisRequestRef.current === requestId && activeDiagnosisKeyRef.current === requestDiagnosisKey) {
        if (cause instanceof ApiError && cause.status === 404 && savedRunContext) {
          setSavedSessionExpired(true)
          setError(null)
        } else {
          setError(boundedDiagnosisError(cause, 'Diagnosis failed. The recorded baseline may be unavailable.'))
        }
      }
    } finally {
      if (diagnosisRequestRef.current === requestId && activeDiagnosisKeyRef.current === requestDiagnosisKey) setRunning(false)
    }
  }

  const runUpload = async (file: File) => {
    if (!diagnosisReady || !diagnoseWithUpload) return
    const requestId = ++diagnosisRequestRef.current
    const requestDiagnosisKey = effectiveDiagnosisKey
    setRunning(true)
    setError(null)
    try {
      if (file.size > CORRELATION_HAR_MAX_FILE_BYTES) {
        setError('That HAR is too large for correlation diagnosis. Upload a file no larger than 2 MiB.')
        return
      }
      let recorded: CorrelationStep[]
      try {
        const har = JSON.parse(await file.text())
        recorded = harToSteps(har, {
          maxEntries: CORRELATION_HAR_MAX_ENTRIES,
          maxDecodedChars: CORRELATION_HAR_MAX_DECODED_CHARS,
        })
      } catch (cause: unknown) {
        if (diagnosisRequestRef.current === requestId && activeDiagnosisKeyRef.current === requestDiagnosisKey) {
          setError(cause instanceof HarToStepsLimitError
            ? 'That HAR contains too many entries or too much decoded content for correlation diagnosis.'
            : 'Could not read that file as a HAR recording.')
        }
        return
      }
      if (recorded.length === 0) {
        if (diagnosisRequestRef.current === requestId && activeDiagnosisKeyRef.current === requestDiagnosisKey) setError('No usable requests found in that HAR.')
        return
      }
      // Uploaded recordings are intentionally diagnosed only against the
      // disclosure-safe client replay. Pairing attacker-controlled recorded
      // data with a server-held raw replay session would create a value oracle.
      const response = await diagnoseWithUpload(recorded, replaySteps)
      if (diagnosisRequestRef.current === requestId && activeDiagnosisKeyRef.current === requestDiagnosisKey) present(response, false)
    } catch (cause: unknown) {
      if (diagnosisRequestRef.current === requestId && activeDiagnosisKeyRef.current === requestDiagnosisKey) {
        setError(boundedDiagnosisError(cause, 'Diagnosis failed for that HAR recording.'))
      }
    } finally {
      if (diagnosisRequestRef.current === requestId && activeDiagnosisKeyRef.current === requestDiagnosisKey) setRunning(false)
    }
  }

  const applySuggestion = (suggestion: CorrelationRepairSuggestion) => {
    // The presented diagnosis was proven against the diagnosis-time draft
    // (replay terminal and matching at that moment); it stays applicable while
    // the only draft changes since then are this panel's own applies.
    if (presentedDiagnosisKey !== effectiveDiagnosisKey || !suggestion.extractor || externallyEdited) return
    const suggestionKey = suggestionIdentity(suggestion)
    if (appliedSuggestionKeysRef.current.has(suggestionKey)) return
    const sourceStep = resolveStepForObservationId(suggestion.source_step_id)
    if (!isStepEditable(sourceStep)) return
    const failingStep = typeof suggestion.failing_step_id === 'number'
      ? resolveStepForObservationId(suggestion.failing_step_id)
      : undefined
    const requestLocations = repairLocationsFromSuggestion(suggestion, replaySteps)
    const repair = automaticRepairSupported && suggestion.review_action !== 'manual_value_replacement_required' &&
      typeof suggestion.failing_step_id === 'number' &&
      failingStep !== undefined &&
      isFlatActionStep(failingStep) &&
      isStepEditable(failingStep) &&
      // A previous apply already rewrote this failing step; these offsets
      // were computed against its pre-repair content, so fall back to
      // extractor-only rather than risking a misplaced replacement.
      !repairedActionIndexesRef.current.has(suggestion.failing_step_id) &&
      requestLocations.length > 0 &&
      suggestion.extractor.name
      ? {
        failingActionIndex: failingStep.actionIndex,
        requestLocations,
        replacement: `{{var.${suggestion.extractor.name}}}`,
      }
      : undefined
    const extractor: ScriptExtractorDefinition = {
      name: suggestion.extractor.name || 'correlation_value',
      source: suggestion.extractor.source || 'body',
      type: suggestion.extractor.extract_type || 'regex',
      expression: suggestion.extractor.expression,
      // A diagnosis repair exists specifically because replaying a stale value
      // failed. Never let a later extraction miss silently retain that value.
      on_miss: suggestion.extractor.on_miss || 'fail',
    }
    if (suggestion.extractor.convert) {
      extractor.convert = suggestion.extractor.convert
    }
    // React state does not update until after the event completes. Fence the
    // synchronous callback as well so two clicks in the same turn cannot add
    // the same extractor twice.
    appliedSuggestionKeysRef.current.add(suggestionKey)
    onApplyExtractor?.(sourceStep.actionIndex, extractor, sourceStep)
    const result = onAddExtractor
      ? isFlatActionStep(sourceStep) && isFlatActionStep(failingStep)
        ? onAddExtractor(sourceStep.actionIndex, extractor, repair)
        : onAddExtractor(sourceStep.actionIndex, extractor, repair, sourceStep)
      : onApplyExtractor
        ? { extractorAdded: true, extractorAvailable: true, requestRepaired: false }
        : undefined
    if (result) {
      if (result.extractorAdded || result.requestRepaired) {
        // The draft will change; the next editable-actions key is this panel's
        // own doing, not an external edit.
        panelMutationPendingRef.current = true
      }
      if (result.requestRepaired && typeof suggestion.failing_step_id === 'number') {
        repairedActionIndexesRef.current.add(suggestion.failing_step_id)
      }
      setApplicationResults(previous => new Map(previous).set(suggestionKey, result))
    } else {
      appliedSuggestionKeysRef.current.delete(suggestionKey)
    }
  }

  const applyLocalFix = (
    fix: SuggestedExtractorFix,
    fixKey: string,
    rowLocation: string,
    candidateToRetain?: GroupedCorrelationCandidate,
  ) => {
    if (!canMutateLocalDraft || appliedLocalFixKeys.has(fixKey) || appliedLocalFixKeysRef.current.has(fixKey)) return
    appliedLocalFixKeysRef.current.add(fixKey)
    onApplyExtractor?.(fix.actionIndex, fix.extractor, fix.step)
    if (onAddExtractor) {
      const result = isFlatActionStep(fix.step)
        ? onAddExtractor(fix.actionIndex, fix.extractor, undefined)
        : onAddExtractor(fix.actionIndex, fix.extractor, undefined, fix.step)
      if (result.extractorAdded || result.requestRepaired) {
        panelMutationPendingRef.current = true
      }
      if (!result.extractorAvailable) {
        appliedLocalFixKeysRef.current.delete(fixKey)
        return
      }
    }
    setAppliedLocalFixKeys(previous => new Set(previous).add(fixKey))
    setAppliedLocalFixes(previous => new Map(previous).set(fixKey, { rowLocation, fix }))
    if (candidateToRetain) {
      appliedCandidateKeysRef.current.add(candidateToRetain.key)
      setAppliedCandidateKeys(previous => new Set(previous).add(candidateToRetain.key))
      setAppliedCandidates(previous => new Map(previous).set(candidateToRetain.key, candidateToRetain))
    }
  }

  const openCandidateReview = (
    candidate: GroupedCorrelationCandidate,
    fixKey: string,
    rowLocation: string,
  ) => {
    if (!onReviewCorrelation || !canMutateLocalDraft) return
    if (appliedCandidateKeysRef.current.has(candidate.key) || appliedLocalFixKeysRef.current.has(fixKey)) return
    onReviewCorrelation({
      source: candidate.producerStep,
      sourceName: candidate.producerActionName || candidate.producerStepLocationLabel,
      value: candidate.sampleValue || '',
      extractor: candidate.extractor,
      producerSurfaceLabel: candidate.producerSurfaceLabel,
      suggestedName: candidate.variableName,
      allowExtractorOnly: true,
      extractorOnlyNote: candidate.fixesUnresolvedVariable
        ? `This adds the extractor to ${candidate.producerStepLocationLabel} and populates {{var.${candidate.variableName}}} already referenced downstream.`
        : `No literal copies of this value matched editable fields in later steps. This adds the extractor to ${candidate.producerStepLocationLabel} only.`,
      onApplied: () => {
        panelMutationPendingRef.current = true
        appliedLocalFixKeysRef.current.add(fixKey)
        appliedCandidateKeysRef.current.add(candidate.key)
        setAppliedLocalFixKeys(previous => new Set(previous).add(fixKey))
        setAppliedLocalFixes(previous => new Map(previous).set(fixKey, { rowLocation, fix: candidate.fix }))
        setAppliedCandidateKeys(previous => new Set(previous).add(candidate.key))
        setAppliedCandidates(previous => new Map(previous).set(candidate.key, candidate))
      },
    })
  }

  const openStepFixReview = (fix: SuggestedExtractorFix, fixKey: string, rowLocation: string) => {
    if (!onReviewCorrelation || !canMutateLocalDraft || appliedLocalFixKeysRef.current.has(fixKey)) return
    const producerStep = fix.step ?? { phase: 'action', actionIndex: fix.actionIndex }
    onReviewCorrelation({
      source: producerStep,
      sourceName: fix.producerActionName || fix.stepLocationLabel || `#${fix.actionIndex + 1}`,
      value: fix.sampleValue || '',
      extractor: fix.extractor,
      producerSurfaceLabel: fix.producerSurfaceLabel,
      suggestedName: fix.variableName,
      allowExtractorOnly: true,
      extractorOnlyNote: fix.matchKind === 'unresolved_variable'
        ? `This adds the extractor to ${fix.stepLocationLabel || `#${fix.actionIndex + 1}`} so {{var.${fix.variableName}}} resolves at runtime.`
        : undefined,
      onApplied: () => {
        panelMutationPendingRef.current = true
        appliedLocalFixKeysRef.current.add(fixKey)
        setAppliedLocalFixKeys(previous => new Set(previous).add(fixKey))
        setAppliedLocalFixes(previous => new Map(previous).set(fixKey, { rowLocation, fix }))
      },
    })
  }

  const resetDiagnosis = clearDiagnosisState

  const coverageTruncated = currentDiagnosisCoverage?.truncated === true
  const coverageCompared = currentDiagnosisCoverage?.compared_recorded_steps
  const coverageTotal = currentDiagnosisCoverage?.total_recorded_steps
  const coverageMessage = coverageTruncated
    ? `Correlation diagnosis compared ${coverageCompared ?? 'the available'} of ${coverageTotal ?? 'all'} recorded request observations; results cover only that compared scope.`
    : null
  const baselineCoverageMessage = baselineTruncated
    ? `The stored baseline retains ${baselineRetained ?? 'only part'} of ${baselineTotal ?? 'all'} request observations; diagnosis will cover only that retained scope.`
    : null
  const diagnosisInconclusive = currentDiagnosisCoverage?.compared_recorded_steps === 0
  const relationshipEvidence = useMemo(() => admitRelationshipEvidence(currentDiagnosisCoverage?.relationship_coverage), [currentDiagnosisCoverage?.relationship_coverage])
  const relationshipInconclusive = relationshipEvidence.present && (relationshipEvidence.malformed || relationshipEvidence.coverage?.complete !== true)
  const showServerDiagnosisControls = Boolean(diagnoseWithBaseline || diagnoseWithUpload || !script)

  const displayCandidates = useMemo(() => {
    const live = replaySummary?.groupedCandidates || []
    const liveKeys = new Set(live.map(item => item.key))
    const retained: GroupedCorrelationCandidate[] = []
    for (const [key, item] of appliedCandidates.entries()) {
      if (!liveKeys.has(key)) retained.push(item)
    }
    return [...live, ...retained]
  }, [replaySummary?.groupedCandidates, appliedCandidates])

  const normalizedQuery = searchQuery.trim().toLowerCase()

  const filteredBroken = useMemo(() => {
    const list = replaySummary?.brokenExtractors || []
    return list.filter(item => {
      if (!stepMatchesPhase(item.step, phaseFilter)) return false
      if (!normalizedQuery) return true
      const haystack = `${item.extractorName} ${item.stepLocationLabel} ${item.actionName} ${item.errorMessage}`.toLowerCase()
      return haystack.includes(normalizedQuery)
    })
  }, [replaySummary?.brokenExtractors, phaseFilter, normalizedQuery])

  const filteredUnresolved = useMemo(() => {
    const list = replaySummary?.unresolvedVariables || []
    return list.filter(item => {
      if (phaseFilter !== 'all') {
        const matchesPhase =
          item.affectedSteps.some(step => stepMatchesPhase(step.step, phaseFilter)) ||
          item.authoredOnSteps.some(step => stepMatchesPhase(step.step, phaseFilter))
        if (!matchesPhase) return false
      }
      if (!normalizedQuery) return true
      const haystack = [
        item.variableName,
        item.blockedBy?.stepLocationLabel || '',
        item.blockedBy?.actionName || '',
        ...item.authoredOnSteps.map(s => `${s.stepLocationLabel} ${s.actionName}`),
        ...item.affectedSteps.map(s => `${s.stepLocationLabel} ${s.actionName}`),
      ].join(' ').toLowerCase()
      return haystack.includes(normalizedQuery)
    })
  }, [replaySummary?.unresolvedVariables, phaseFilter, normalizedQuery])

  const filteredCandidates = useMemo(() => {
    return displayCandidates.filter(item => {
      if (phaseFilter !== 'all') {
        const matchesPhase =
          stepMatchesPhase(item.producerStep, phaseFilter) ||
          item.consumers.some(c => stepMatchesPhase(c.step, phaseFilter))
        if (!matchesPhase) return false
      }
      if (!normalizedQuery) return true
      const haystack = [
        item.variableName,
        item.producerStepLocationLabel,
        item.producerActionName,
        item.producerSurfaceLabel || '',
        item.extractor.expression,
        ...item.consumers.map(c => `${c.stepLocationLabel} ${c.actionName} ${c.consumerSurfaceLabel || ''}`),
      ].join(' ').toLowerCase()
      return haystack.includes(normalizedQuery)
    })
  }, [displayCandidates, phaseFilter, normalizedQuery])

  const filteredRows = useMemo(() => {
    return localDiffRows.filter(row => {
      if (!stepMatchesPhase(row.step, phaseFilter)) return false
      if (!normalizedQuery) return true
      const haystack = [
        row.stepLocationLabel || '',
        row.actionName,
        row.target,
        row.method,
        ...(row.failedExtractors || []).map(f => `${f.name} ${f.errorMessage}`),
        ...row.unresolvedVariables,
        ...row.suggestedFixes.map(f => `${f.variableName} ${f.reason} ${f.producerSurfaceLabel || ''} ${f.consumerSurfaceLabel || ''}`),
      ].join(' ').toLowerCase()
      return haystack.includes(normalizedQuery)
    })
  }, [localDiffRows, phaseFilter, normalizedQuery])

  const isCleanRow = (row: (typeof localDiffRows)[number]) =>
    row.success &&
    (row.failedExtractors?.length ?? 0) === 0 &&
    row.unresolvedVariables.length === 0 &&
    row.suggestedFixes.length === 0

  const cleanRows = filteredRows.filter(isCleanRow)
  const problemRows = filteredRows.filter(row => !isCleanRow(row))
  const totalFindingsCount =
    (replaySummary?.brokenExtractors.length ?? 0) +
    (replaySummary?.unresolvedVariables.length ?? 0) +
    displayCandidates.length

  const renderStepBadge = (step: ScriptStepRef | undefined, actionIndex: number, label: string) => (
    onSelectAction ? (
      <button
        type="button"
        className="btn btn-xs btn-ghost correlation-step-badge"
        onClick={() => onSelectAction(actionIndex, step)}
      >
        {label}
      </button>
    ) : (
      <span className="metric-badge correlation-step-badge">{label}</span>
    )
  )

  const renderBrokenExtractorCard = (finding: BrokenExtractorFinding) => (
    <article key={finding.key} className="recording-diff-card severity-error">
      <div className="recording-diff-card-head">
        <div className="recording-diff-head-main">
          <span className="recording-diff-status-pill error">Extractor failed</span>
          {renderStepBadge(finding.step, finding.actionIndex, finding.stepLocationLabel)}
          <strong className="correlation-diff-step-name" title={finding.actionName}>{finding.actionName}</strong>
        </div>
        <div className="recording-diff-head-badges">
          <span className="metric-badge">{finding.method}</span>
          {typeof finding.statusCode === 'number' && (
            <span className={`recording-diff-status-pill ${statusPillTone(finding.statusCode, false)}`}>HTTP {finding.statusCode}</span>
          )}
        </div>
      </div>
      <p className="recording-diff-error-box">{finding.errorMessage}</p>
      <dl className="recording-diff-meta-grid">
        <div>
          <dt>Extractor</dt>
          <dd><code>{`{{var.${finding.extractorName}}}`}</code></dd>
        </div>
        {finding.extractor && (
          <div>
            <dt>Rule</dt>
            <dd>
              <span>{formatExtractorRule(finding.extractor)}</span>{' '}
              <code>{finding.extractor.expression}</code>
            </dd>
          </div>
        )}
      </dl>
      <div className="recording-diff-card-actions">
        {onSelectAction && (
          <button
            type="button"
            className="btn btn-sm btn-ghost"
            onClick={() => onSelectAction(finding.actionIndex, finding.step)}
          >
            Open in Author
          </button>
        )}
        {onInspectEvent && (
          <button
            type="button"
            className="btn btn-sm btn-secondary"
            onClick={() => onInspectEvent(finding.eventIndex)}
          >
            Test &amp; fix extractor
          </button>
        )}
      </div>
    </article>
  )

  const renderUnresolvedCard = (finding: UnresolvedVariableFinding) => {
    const isBlocked = finding.status === 'blocked_by_upstream_failure'
    const isTrimmed = finding.status === 'evidence_trimmed'
    const statusLabel = isBlocked
      ? 'Blocked upstream'
      : isTrimmed
        ? 'Evidence trimmed'
        : 'Missing extractor'
    const authoredLabels = finding.authoredOnSteps.map(s => s.stepLocationLabel).join(', ')
    const blockerLabel = finding.blockedBy?.stepLocationLabel
    return (
      <article key={finding.key} className="recording-diff-card severity-warning">
        <div className="recording-diff-card-head">
          <div className="recording-diff-head-main">
            <span className="recording-diff-status-pill warning">{statusLabel}</span>
            <code className="recording-diff-var-chip">{`{{var.${finding.variableName}}}`}</code>
          </div>
          <div className="recording-diff-head-badges">
            <span className="metric-badge">
              {finding.affectedSteps.length} affected {finding.affectedSteps.length === 1 ? 'step' : 'steps'}
            </span>
          </div>
        </div>
        {isBlocked && (
          <p className="recording-diff-copy">
            Already extracted on <strong>{authoredLabels}</strong>
            {blockerLabel
              ? <>, which did not execute or failed after <strong>{blockerLabel}</strong> failed.</>
              : <>, which did not produce a value before these steps ran.</>}
          </p>
        )}
        {isTrimmed && (
          <p className="recording-diff-copy">
            Extracted on <strong>{authoredLabels}</strong>, whose evidence was trimmed when this run was saved.
          </p>
        )}
        {!isBlocked && !isTrimmed && (
          <p className="recording-diff-copy">
            Referenced in downstream requests, with no extractor defined in the script and no matching response field observed.
          </p>
        )}
        {finding.affectedSteps.length > 0 && (
          <details className="recording-diff-disclosure">
            <summary>
              Affected downstream {finding.affectedSteps.length === 1 ? 'step' : 'steps'} ({finding.affectedSteps.length})
            </summary>
            <ul className="recording-diff-consumer-list">
              {finding.affectedSteps.map(stepRef => (
                <li key={`${finding.key}-${stepRef.stepLocationLabel}`} className="recording-diff-consumer-item">
                  {renderStepBadge(stepRef.step, stepRef.actionIndex, stepRef.stepLocationLabel)}
                  <span className="correlation-diff-step-name" title={stepRef.actionName}>{stepRef.actionName}</span>
                  {typeof stepRef.statusCode === 'number' && (
                    <span className={`recording-diff-status-pill ${statusPillTone(stepRef.statusCode, stepRef.success)}`}>
                      HTTP {stepRef.statusCode}
                    </span>
                  )}
                </li>
              ))}
            </ul>
          </details>
        )}
        {isBlocked && finding.blockedBy && (onInspectEvent || (onSelectAction && finding.blockedBy.step)) && (
          <div className="recording-diff-card-actions">
            {onSelectAction && finding.blockedBy.step && (
              <button
                type="button"
                className="btn btn-sm btn-ghost"
                onClick={() => onSelectAction(finding.blockedBy!.step!.actionIndex, finding.blockedBy!.step)}
              >
                Open {blockerLabel || 'blocking step'} in Author
              </button>
            )}
            {onInspectEvent && typeof finding.blockedBy.eventIndex === 'number' && (
              <button
                type="button"
                className="btn btn-sm btn-secondary"
                onClick={() => onInspectEvent(finding.blockedBy!.eventIndex!)}
              >
                Go to blocking failure
              </button>
            )}
          </div>
        )}
      </article>
    )
  }

  const renderGroupedCandidateCard = (candidate: GroupedCorrelationCandidate) => {
    const firstConsumerLoc = candidate.consumers[0]?.stepLocationLabel || candidate.producerStepLocationLabel
    const fixKey = localFixIdentity(firstConsumerLoc, candidate.fix)
    const isApplied = appliedCandidateKeys.has(candidate.key) || appliedLocalFixKeys.has(fixKey)
    return (
      <article key={candidate.key} className="recording-diff-card severity-info">
        <div className="recording-diff-card-head">
          <div className="recording-diff-head-main">
            <span className={`recording-diff-status-pill ${isApplied ? 'passed' : 'info'}`}>
              {isApplied ? 'Applied' : candidate.fixesUnresolvedVariable ? 'Fixes unresolved var' : 'Dynamic token'}
            </span>
            {renderStepBadge(candidate.producerStep, candidate.producerActionIndex, candidate.producerStepLocationLabel)}
            <strong className="correlation-diff-step-name" title={candidate.producerActionName}>
              {candidate.producerActionName}
            </strong>
          </div>
          <div className="recording-diff-head-badges">
            <code className="recording-diff-var-chip">{`{{var.${candidate.variableName}}}`}</code>
            <span className="metric-badge">
              Used in {candidate.consumers.length} {candidate.consumers.length === 1 ? 'step' : 'steps'}
            </span>
          </div>
        </div>
        <dl className="recording-diff-meta-grid">
          <div>
            <dt>Found in response</dt>
            <dd>{candidate.producerSurfaceLabel || 'Response observation'}</dd>
          </div>
          <div>
            <dt>Sample value</dt>
            <dd>
              <code title={candidate.sampleValue}>{formatSamplePreview(candidate.sampleValue)}</code>
            </dd>
          </div>
          <div>
            <dt>Extractor rule</dt>
            <dd>
              <span>{formatExtractorRule(candidate.extractor)}</span>{' '}
              <code>{candidate.extractor.expression}</code>
            </dd>
          </div>
        </dl>
        <details className="recording-diff-disclosure">
          <summary>
            Consumer requests using this value ({candidate.consumers.length})
          </summary>
          <ul className="recording-diff-consumer-list">
            {candidate.consumers.map(consumer => (
              <li key={`${candidate.key}-${consumer.stepLocationLabel}-${consumer.consumerSurfaceLabel || ''}`} className="recording-diff-consumer-item">
                {renderStepBadge(consumer.step, consumer.actionIndex, consumer.stepLocationLabel)}
                <span className="correlation-diff-step-name" title={consumer.actionName}>{consumer.actionName}</span>
                {consumer.consumerSurfaceLabel && (
                  <code className="recording-diff-var-chip">{consumer.consumerSurfaceLabel}</code>
                )}
                {typeof consumer.statusCode === 'number' && (
                  <span className={`recording-diff-status-pill ${statusPillTone(consumer.statusCode, consumer.success)}`}>
                    HTTP {consumer.statusCode}
                  </span>
                )}
              </li>
            ))}
          </ul>
        </details>
        <div className="recording-diff-card-actions">
          {onReviewCorrelation ? (
            <button
              type="button"
              className="btn btn-sm btn-secondary"
              disabled={isApplied || !canMutateLocalDraft}
              onClick={() => openCandidateReview(candidate, fixKey, firstConsumerLoc)}
            >
              {isApplied ? 'Correlated' : 'Review & correlate…'}
            </button>
          ) : (
            <button
              type="button"
              className="btn btn-sm btn-secondary"
              disabled={isApplied || !canMutateLocalDraft}
              onClick={() => applyLocalFix(candidate.fix, fixKey, firstConsumerLoc, candidate)}
            >
              {isApplied ? 'Extractor added' : 'Add as extractor'}
            </button>
          )}
        </div>
      </article>
    )
  }

  const renderStepRowCard = (row: (typeof localDiffRows)[number], rowIndex: number) => {
    const locationLabel = row.stepLocationLabel || `#${row.actionIndex + 1}`
    const liveFixKeys = new Set(row.suggestedFixes.map(fix => localFixIdentity(locationLabel, fix)))
    const retainedFixes: SuggestedExtractorFix[] = []
    for (const [key, entry] of appliedLocalFixes.entries()) {
      if (entry.rowLocation === locationLabel && !liveFixKeys.has(key)) {
        retainedFixes.push(entry.fix)
      }
    }
    const displayFixes = [...row.suggestedFixes, ...retainedFixes]
    const hasFailedExtractor = (row.failedExtractors?.length ?? 0) > 0
    const rowClass = hasFailedExtractor || !row.success
      ? 'correlation-diff-row has-error'
      : displayFixes.length > 0
        ? 'correlation-diff-row has-suggestion'
        : 'correlation-diff-row'

    return (
      <div key={`${locationLabel}-${rowIndex}`} className={rowClass}>
        <div className="correlation-diagnose-item-head">
          <div className="recording-diff-head-main">
            {renderStepBadge(row.step, row.actionIndex, locationLabel)}
            <strong className="correlation-diff-step-name" title={row.actionName}>{row.actionName}</strong>
          </div>
          <div className="recording-diff-head-badges">
            {typeof row.runIteration === 'number' && row.runIteration > 1 && (
              <span className="metric-badge">Iteration {row.runIteration}</span>
            )}
            <span className="metric-badge">{row.method}</span>
            {typeof row.statusCode === 'number' && (
              <span className={`recording-diff-status-pill ${statusPillTone(row.statusCode, row.success)}`}>
                {row.statusCode}
              </span>
            )}
          </div>
        </div>
        {(row.failedExtractors || []).map(failedExt => (
          <div key={`${locationLabel}-failed-${failedExt.name}`} className="recording-diff-step-fix-row">
            <div className="recording-diff-step-fix-top">
              <div className="recording-diff-step-fix-text">
                <span className="recording-diff-status-pill error">Extractor failed</span>
                <code>{`{{var.${failedExt.name}}}`}</code>
                <span>{failedExt.errorMessage}</span>
              </div>
              {onInspectEvent && typeof row.eventIndex === 'number' && (
                <button
                  type="button"
                  className="btn btn-sm btn-secondary"
                  onClick={() => onInspectEvent(row.eventIndex!)}
                >
                  Test &amp; fix extractor
                </button>
              )}
            </div>
          </div>
        ))}
        {row.unresolvedVariables.length > 0 && displayFixes.length === 0 && (
          <p className="recording-diff-copy">
            Unresolved template {row.unresolvedVariables.length === 1 ? 'variable' : 'variables'}:{' '}
            {row.unresolvedVariables.map(v => `{{var.${v}}}`).join(', ')}
          </p>
        )}
        {displayFixes.map(fix => {
          const fixLocationLabel = fix.stepLocationLabel || `#${fix.actionIndex + 1}`
          const fixKey = localFixIdentity(locationLabel, fix)
          const isApplied = appliedLocalFixKeys.has(fixKey)
          return (
            <div key={fixKey} className="recording-diff-step-fix-row">
              <div className="recording-diff-step-fix-top">
                <div className="recording-diff-step-fix-text">
                  {renderStepBadge(fix.step, fix.actionIndex, fixLocationLabel)}
                  <span>{fix.reason}</span>
                  {fix.producerSurfaceLabel && <span className="metric-badge">{fix.producerSurfaceLabel}</span>}
                  {fix.consumerSurfaceLabel && <span className="metric-badge">{fix.consumerSurfaceLabel}</span>}
                </div>
                {onReviewCorrelation ? (
                  <button
                    type="button"
                    className="btn btn-sm btn-secondary"
                    disabled={isApplied || !canMutateLocalDraft}
                    onClick={() => openStepFixReview(fix, fixKey, locationLabel)}
                  >
                    {isApplied ? 'Correlated' : 'Review & correlate…'}
                  </button>
                ) : (
                  <button
                    type="button"
                    className="btn btn-sm btn-secondary"
                    disabled={isApplied || !canMutateLocalDraft}
                    onClick={() => applyLocalFix(fix, fixKey, locationLabel)}
                  >
                    {isApplied ? 'Extractor added' : 'Add as extractor'}
                  </button>
                )}
              </div>
              <div className="recording-diff-step-fix-text">
                <code>{`{{var.${fix.variableName}}}`}</code>
                <span>{formatExtractorRule(fix.extractor)}</span>
                <code>{fix.extractor.expression}</code>
                {fix.sampleValue && <code title={fix.sampleValue}>{formatSamplePreview(fix.sampleValue)}</code>}
              </div>
            </div>
          )
        })}
      </div>
    )
  }

  return (
    <div className="replay-detail-block correlation-diagnose" aria-label="Correlation diagnosis">
      <div className="recording-diff-header">
        <div className="recording-diff-header-copy">
          <span className="replay-detail-label">Correlation diagnosis</span>
          <p className="extractor-tester-hint">
            Compare against a stored recording or HAR baseline, inspect broken extractors and blocked variables, and preview changes before correlating.
          </p>
        </div>
      </div>

      {savedRunContext && !savedRunContext.revisionMatchesDraft && (
        <p className="recording-diff-banner warning" role="status">
          This saved run ({savedRunContext.name}) was captured on an earlier script revision. Correlation findings are read-only; run a new debug session on the current draft to apply fixes.
        </p>
      )}
      {savedRunContext?.evidenceTrimmed && (
        <p className="recording-diff-banner info" role="status">
          Some response evidence was trimmed when this saved run was persisted. Steps whose snapshots were trimmed are marked rather than flagged as missing extractors.
        </p>
      )}

      {showServerDiagnosisControls && (
        <div className="recording-diff-baseline-bar">
          <div className="recording-diff-baseline-head">
            <span className="recording-diff-baseline-title">Recording baseline comparison</span>
            {currentSuggestions !== null && (
              <div className="correlation-diagnose-actions">
                {projectId && currentSuggestions.some(s => s.extractor) && (
                  <button type="button" className="btn btn-sm btn-secondary" onClick={saveAsRuleset} disabled={savedRuleset || savingRuleset}>
                    {savedRuleset ? 'Saved as ruleset' : savingRuleset ? 'Saving ruleset…' : 'Save as ruleset'}
                  </button>
                )}
                <button type="button" className="btn btn-sm btn-ghost" onClick={resetDiagnosis}>Reset</button>
              </div>
            )}
          </div>

          {currentSuggestions === null ? (
            <div className="correlation-diagnose-actions">
              {recordingStatusState === 'loading' ? (
                <button type="button" className="btn btn-sm btn-secondary" disabled>Checking stored baseline…</button>
              ) : hasBaseline ? (
                <button type="button" className="btn btn-sm btn-primary" onClick={runBaseline} disabled={running || !trustedServerReplay || !diagnosisReady}>
                  {running ? 'Diagnosing…' : 'Diagnose correlations'}
                </button>
              ) : (
                <>
                  <button
                    type="button"
                    className="btn btn-sm btn-secondary correlation-diagnose-upload"
                    disabled={running || !diagnosisReady}
                    onClick={() => harUploadInputRef.current?.click()}
                  >
                    {running ? 'Diagnosing…' : 'Diagnose from recording (HAR)…'}
                  </button>
                  <input
                    ref={harUploadInputRef}
                    className="correlation-diagnose-file-input"
                    type="file"
                    tabIndex={-1}
                    accept=".har,application/json"
                    disabled={running || !diagnosisReady}
                    onChange={event => { const file = event.target.files?.[0]; if (file) void runUpload(file) }}
                  />
                </>
              )}
              {savedSessionExpired && (
                <span className="extractor-tester-note">
                  The live server debug session for this saved run expired from memory. Upload a HAR recording to compare against a baseline, or review the replay findings below.
                </span>
              )}
              {recordingStatusState === 'ready' && !recordingStatus?.exists && <span className="extractor-tester-note">No recorded baseline is available. If this script originated from a recording, you can attach it for comparison. Contract-authored scripts do not require one.</span>}
              {recordingStatusState === 'ready' && !!recordingStatus?.exists && recordingStatus.correlation_usable === false && (
                <span className="extractor-tester-note">{baselineUnavailableMessage(recordingStatus.correlation_unavailable_reason)}</span>
              )}
              {recordingStatusState === 'error' && (
                <span className="extractor-tester-note">
                  Could not check whether this script has a stored baseline.
                  {onRetryRecordingStatus && <button type="button" className="btn btn-sm btn-ghost" onClick={onRetryRecordingStatus}>Retry</button>}
                </span>
              )}
              {baselineCoverageMessage && <span className="extractor-tester-note">{baselineCoverageMessage}</span>}
              {!(scriptId && replaySessionId) && (
                <span className="extractor-tester-note">This replay has no server-side raw evidence. HAR fallback can suggest extractors, but request replacements require manual verification.</span>
              )}
              {!replayTerminal && replaySteps.length > 0 && (
                <span className="extractor-tester-note">Wait for the replay session to finish before diagnosing correlations.</span>
              )}
              {replayTerminal && !replayMatchesCurrentScript && (
                <span className="extractor-tester-error">The editable actions changed after this replay started. Run a new replay before diagnosing correlations.</span>
              )}
              {hasBaseline && replayTerminal && replayMatchesCurrentScript && !(scriptId && replaySessionId) && (
                <span className="extractor-tester-note">Run a new saved-script replay to attach trusted raw evidence to the stored baseline.</span>
              )}
              {ambiguousStepIds.length > 0 && (
                <span className="extractor-tester-error">This replay contains repeated observations for action {ambiguousStepIds.map(id => id + 1).join(', ')}. Correlation diagnosis is disabled because those sequence or loop requests cannot yet be mapped to one editable request safely.</span>
              )}
              {nestedStepIds.length > 0 && (
                <span className="extractor-tester-error">This replay contains nested request evidence for action {nestedStepIds.map(id => id + 1).join(', ')}. Correlation diagnosis is disabled because nested sequence or loop leaves are not bound to top-level recording actions.</span>
              )}
              {replaySteps.length === 0 && <span className="extractor-tester-note">Run a replay first.</span>}
            </div>
          ) : currentSuggestions.length === 0 ? (
            <div className="correlation-diagnose-empty">
              {diagnosisInconclusive
                ? 'Correlation diagnosis was inconclusive because no recorded request steps were compared.'
                : relationshipInconclusive
                  ? 'Correlation relationship evidence is incomplete. Review missing observations and unresolved values before drawing a replay conclusion.'
                  : 'No correlation issues detected in the compared recording/replay scope.'}
              {coverageMessage && <span className="extractor-tester-note">{coverageMessage}</span>}
              {!automaticRepairSupported && <span className="extractor-tester-note">The replay evidence was disclosure-safe only, so verify this result manually with a saved replay session.</span>}
              <button type="button" className="btn btn-sm btn-ghost" onClick={resetDiagnosis}>Try another diagnosis</button>
            </div>
          ) : (
            <div className="correlation-diagnose-list">
              <div className="correlation-diagnose-summary">
                <span>{currentSuggestions.length} suggestion{currentSuggestions.length === 1 ? '' : 's'}</span>
              </div>
              {coverageMessage && <span className="extractor-tester-note">{coverageMessage}</span>}
              {!automaticRepairSupported && <span className="extractor-tester-note">Automatic request replacement is unavailable because this diagnosis did not use server-side raw replay evidence.</span>}
              {externallyEdited && (
                <span className="extractor-tester-error">The editable actions were changed outside this diagnosis. The remaining fixes can no longer be applied safely — run a new replay and diagnose again.</span>
              )}
              {!externallyEdited && !replayMatchesCurrentScript && (
                <span className="extractor-tester-note">Applied fixes changed the script, so this replay no longer matches it. The remaining suggestions stay applicable; run a new replay before diagnosing again.</span>
              )}
              {currentSuggestions.map((suggestion, index) => {
                const appliedKey = suggestionIdentity(suggestion)
                const applicationResult = applicationResults.get(appliedKey)
                const sourceStep = resolveStepForObservationId(suggestion.source_step_id)
                const failingStep = typeof suggestion.failing_step_id === 'number'
                  ? resolveStepForObservationId(suggestion.failing_step_id)
                  : undefined
                const sourceLocationLabel = formatStepLocation(sourceStep) || `#${sourceStep.actionIndex + 1}`
                const canApply = !!suggestion.extractor && isStepEditable(sourceStep)
                const requiresManualReplacement = suggestion.review_action === 'manual_value_replacement_required'
                const hasLocalRepair = automaticRepairSupported &&
                  failingStep !== undefined &&
                  isFlatActionStep(failingStep) &&
                  isStepEditable(failingStep) &&
                  repairLocationsFromSuggestion(suggestion, replaySteps).length > 0
                const expectedAutomaticRepair = !requiresManualReplacement && typeof suggestion.failing_step_id === 'number' && hasLocalRepair
                const fullyApplied = !!applicationResult?.extractorAvailable && (!expectedAutomaticRepair || applicationResult.requestRepaired)
                const extractorOnly = !!applicationResult?.extractorAvailable && expectedAutomaticRepair && !applicationResult.requestRepaired
                return (
                  <div key={`${suggestion.rule_id}-${index}`} className={`correlation-diagnose-item severity-${suggestion.severity}`}>
                    <div className="correlation-diagnose-item-head">
                      <span className={`action-signal-pill ${suggestion.severity === 'error' ? 'error' : 'warning'}`}>{suggestion.severity}</span>
                      {renderStepBadge(sourceStep, sourceStep.actionIndex, sourceLocationLabel)}
                      <strong>{suggestion.title}</strong>
                      {typeof suggestion.confidence === 'number' && (
                        <span className="metric-badge">{Math.round(suggestion.confidence * 100)}%</span>
                      )}
                    </div>
                    <p>{suggestion.detail}</p>
                    {suggestion.extractor && (
                      <>
                        <dl className="recording-diff-meta-grid">
                          <div>
                            <dt>Extractor</dt>
                            <dd><code>{`{{var.${suggestion.extractor.name || 'correlation_value'}}}`}</code></dd>
                          </div>
                          <div>
                            <dt>Rule</dt>
                            <dd>
                              <span>{suggestion.extractor.source || 'body'} · {suggestion.extractor.extract_type}</span>{' '}
                              <code>{suggestion.extractor.expression}</code>
                            </dd>
                          </div>
                          {suggestion.recorded_value && suggestion.replay_value && (
                            <div>
                              <dt>Recorded → Replay</dt>
                              <dd>
                                <code title={suggestion.recorded_value}>{formatSamplePreview(suggestion.recorded_value)}</code>
                                {' → '}
                                <code title={suggestion.replay_value}>{formatSamplePreview(suggestion.replay_value)}</code>
                              </dd>
                            </div>
                          )}
                        </dl>
                        <div className="extractor-tester-actions">
                          <button type="button" className="btn btn-sm btn-secondary" onClick={() => applySuggestion(suggestion)} disabled={!canApply || externallyEdited || !!applicationResult?.extractorAvailable}>
                            {fullyApplied ? (expectedAutomaticRepair ? 'Fix applied' : 'Extractor added') : extractorOnly ? 'Extractor added only' : 'Add as extractor'}
                          </button>
                          {!canApply && <span className="extractor-tester-note">Cannot map this fix to an editable action.</span>}
                          {canApply && requiresManualReplacement && (
                            <span className="extractor-tester-note">The recorded value is hidden; add the extractor, then replace the stale request value manually.</span>
                          )}
                          {canApply && !requiresManualReplacement && suggestion.failing_step_id !== undefined && !hasLocalRepair && (
                            <span className="extractor-tester-note">The extractor can be added, but this replay does not have raw evidence for a safe automatic request replacement.</span>
                          )}
                          {extractorOnly && (
                            <span className="extractor-tester-error">The extractor was added, but the mapped editable request span could not be updated. Replace that stale value manually.</span>
                          )}
                        </div>
                      </>
                    )}
                  </div>
                )
              })}
            </div>
          )}
          <CorrelationRelationshipCoverage coverage={currentDiagnosisCoverage?.relationship_coverage} />
          {error && <span className="extractor-tester-error">{error}</span>}
        </div>
      )}

      {!showServerDiagnosisControls && (
        <>
          <CorrelationRelationshipCoverage coverage={currentDiagnosisCoverage?.relationship_coverage} />
          {error && <span className="extractor-tester-error">{error}</span>}
        </>
      )}

      {script && replaySummary?.multiVUserSkipped && (
        <p className="recording-diff-empty-note">
          Correlation diagnosis is skipped for multi-VUser concurrency sessions.
        </p>
      )}

      {script && replaySummary && !replaySummary.multiVUserSkipped && localDiffRows.length > 0 && (
        <>
          <div className="recording-diff-toolbar" aria-label="Recording diff filters">
            <div className="recording-diff-kpis" role="group" aria-label="Finding categories">
              <button
                type="button"
                className={`recording-diff-kpi-btn ${categoryFilter === 'all' ? 'active' : ''}`}
                aria-pressed={categoryFilter === 'all'}
                onClick={() => setCategoryFilter('all')}
              >
                <span>All findings</span>
                <span className="recording-diff-kpi-count">{totalFindingsCount}</span>
              </button>
              <button
                type="button"
                className={`recording-diff-kpi-btn tone-error ${categoryFilter === 'broken' ? 'active' : ''}`}
                aria-pressed={categoryFilter === 'broken'}
                onClick={() => setCategoryFilter(prev => prev === 'broken' ? 'all' : 'broken')}
              >
                <span>Broken extractors</span>
                <span className="recording-diff-kpi-count">{replaySummary.brokenExtractors.length}</span>
              </button>
              <button
                type="button"
                className={`recording-diff-kpi-btn tone-warning ${categoryFilter === 'unresolved' ? 'active' : ''}`}
                aria-pressed={categoryFilter === 'unresolved'}
                onClick={() => setCategoryFilter(prev => prev === 'unresolved' ? 'all' : 'unresolved')}
              >
                <span>Blocked &amp; unresolved</span>
                <span className="recording-diff-kpi-count">{replaySummary.unresolvedVariables.length}</span>
              </button>
              <button
                type="button"
                className={`recording-diff-kpi-btn ${categoryFilter === 'candidates' ? 'active' : ''}`}
                aria-pressed={categoryFilter === 'candidates'}
                onClick={() => setCategoryFilter(prev => prev === 'candidates' ? 'all' : 'candidates')}
              >
                <span>Dynamic candidates</span>
                <span className="recording-diff-kpi-count">{displayCandidates.length}</span>
              </button>
            </div>

            <div className="recording-diff-controls">
              <div className="recording-diff-filters">
                <div className="recording-diff-field search">
                  <label htmlFor={searchInputId}>Filter findings</label>
                  <input
                    id={searchInputId}
                    type="search"
                    autoComplete="off"
                    value={searchQuery}
                    onChange={event => setSearchQuery(event.target.value)}
                    placeholder="Filter by variable, step, URL, or expression"
                  />
                </div>
                <div className="recording-diff-field">
                  <label htmlFor={phaseSelectId}>Phase</label>
                  <select
                    id={phaseSelectId}
                    value={phaseFilter}
                    onChange={event => setPhaseFilter(event.target.value as DiffPhaseFilter)}
                  >
                    <option value="all">All phases</option>
                    <option value="init">Init</option>
                    <option value="action">Actions</option>
                    <option value="teardown">Teardown</option>
                  </select>
                </div>
              </div>

              <div className="recording-diff-view-toggle" role="group" aria-label="Grouping view">
                <button
                  type="button"
                  className={`recording-diff-view-btn ${viewMode === 'variable' ? 'active' : ''}`}
                  aria-pressed={viewMode === 'variable'}
                  onClick={() => setViewMode('variable')}
                >
                  By variable
                </button>
                <button
                  type="button"
                  className={`recording-diff-view-btn ${viewMode === 'step' ? 'active' : ''}`}
                  aria-pressed={viewMode === 'step'}
                  onClick={() => setViewMode('step')}
                >
                  By step
                </button>
              </div>
            </div>
          </div>

          {viewMode === 'variable' ? (
            totalFindingsCount === 0 ? (
              <div className="recording-diff-findings">
                <p className="recording-diff-empty-note">
                  No broken extractors, unresolved variables, or uncorrelated dynamic values detected across {localDiffRows.length} executed {localDiffRows.length === 1 ? 'step' : 'steps'}.
                </p>
                <div className="correlation-diff-rows" aria-label="Recording diff steps">
                  {filteredRows.map((row, rowIndex) => renderStepRowCard(row, rowIndex))}
                </div>
              </div>
            ) : (
              <div className="recording-diff-findings" aria-label="Recording diff findings">
                {(categoryFilter === 'all' || categoryFilter === 'broken') && filteredBroken.length > 0 && (
                  <section className="recording-diff-section" aria-label="Broken extractors">
                    <h4 className="recording-diff-section-title">Broken extractors ({filteredBroken.length})</h4>
                    {filteredBroken.map(renderBrokenExtractorCard)}
                  </section>
                )}

                {(categoryFilter === 'all' || categoryFilter === 'unresolved') && filteredUnresolved.length > 0 && (
                  <section className="recording-diff-section" aria-label="Blocked and unresolved variables">
                    <h4 className="recording-diff-section-title">Blocked &amp; unresolved variables ({filteredUnresolved.length})</h4>
                    {filteredUnresolved.map(renderUnresolvedCard)}
                  </section>
                )}

                {(categoryFilter === 'all' || categoryFilter === 'candidates') && filteredCandidates.length > 0 && (
                  <section className="recording-diff-section" aria-label="Dynamic correlation candidates">
                    <h4 className="recording-diff-section-title">Uncorrelated dynamic values ({filteredCandidates.length})</h4>
                    {filteredCandidates.map(renderGroupedCandidateCard)}
                  </section>
                )}

                {((categoryFilter === 'all' &&
                  filteredBroken.length === 0 &&
                  filteredUnresolved.length === 0 &&
                  filteredCandidates.length === 0) ||
                  (categoryFilter === 'broken' && filteredBroken.length === 0) ||
                  (categoryFilter === 'unresolved' && filteredUnresolved.length === 0) ||
                  (categoryFilter === 'candidates' && filteredCandidates.length === 0)) && (
                  <p className="recording-diff-empty-note">No findings match the current filter.</p>
                )}

                {categoryFilter === 'all' && cleanRows.length > 0 && (
                  <details className="recording-diff-disclosure">
                    <summary>Passing steps with no findings ({cleanRows.length})</summary>
                    <div className="correlation-diff-rows">
                      {cleanRows.map((row, rowIndex) => renderStepRowCard(row, rowIndex))}
                    </div>
                  </details>
                )}
              </div>
            )
          ) : (
            <div className="correlation-diff-rows" aria-label="Recording diff steps">
              {cleanRows.length > 0 && problemRows.length > 0 && (
                <div className="recording-diff-clean-toggle">
                  <span className="recording-diff-empty-note">
                    Showing {problemRows.length} {problemRows.length === 1 ? 'step' : 'steps'} with findings
                    {showCleanSteps ? ` plus ${cleanRows.length} clean` : ` (${cleanRows.length} clean hidden)`}.
                  </span>
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    onClick={() => setShowCleanSteps(prev => !prev)}
                  >
                    {showCleanSteps ? 'Hide clean steps' : `Show ${cleanRows.length} clean ${cleanRows.length === 1 ? 'step' : 'steps'}`}
                  </button>
                </div>
              )}
              {(problemRows.length > 0 && !showCleanSteps ? problemRows : filteredRows).map((row, rowIndex) =>
                renderStepRowCard(row, rowIndex),
              )}
              {filteredRows.length === 0 && (
                <p className="recording-diff-empty-note">No executed steps match the current filter.</p>
              )}
            </div>
          )}
        </>
      )}
    </div>
  )
}
