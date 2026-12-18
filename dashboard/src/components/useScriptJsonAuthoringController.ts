import { useCallback, useEffect, useMemo, useRef, useState, type SetStateAction } from 'react'

import type { ScriptDefinition, ScriptParameterDefinition } from '../types/scripts'
import {
  buildJsonParameterDraft,
  buildScriptOutlineSummary,
  codePathForParameterCandidateOccurrence,
  deriveScriptJsonDraftState,
  findParameterReferencesInJson,
  formatScriptJson,
  formatScriptJsonDraft,
  normalizeOccurrenceIndex,
  parameterReferenceLines,
  parseScriptJsonDraft,
  resolveAuthorJsonScope,
  SCRIPT_JSON_DEFAULT_COMPANION_TAB,
  selectionStateForJsonRequest,
  synchronizeStructuredScriptJson,
  type ActionEditorSelectionState,
  type AuthorCodeFocus,
  type JsonPaneSelectionRequest,
  type ScriptJsonSidebarTab,
} from './scriptEditorJsonModel'
import type {
  ActionEditorParameterDraft,
  ParameterCandidate,
  ScriptEditorStateSetter,
} from './scriptEditorState'
import { countUniqueColumnValues, effectiveColumnRowCount, parseInlineData } from './scriptEditorUtils'
import { parameterReadsDataset } from './dslParameterCatalog'
import { findDataSourceIndexByName } from './scriptEditorImportModel'
import {
  getExactParameterDataColumnIndexes,
  getSameLineParameterOptions,
  getSameLineParameterSelectOptions,
} from './scriptEditorParameterDataModel'

export function useScriptJsonDraftController({
  dslTabActive = true,
  formattedForScript,
  jsonDirty,
  jsonText,
  script,
  setError,
  setJsonDirty,
  setJsonText,
  setScript,
  setSuccess,
  onInvalidDraft,
  onSyncLiveDraft,
}: {
  dslTabActive?: boolean
  formattedForScript?: ScriptDefinition
  jsonDirty: boolean
  jsonText: string
  script: ScriptDefinition
  setError: ScriptEditorStateSetter<string>
  setJsonDirty: ScriptEditorStateSetter<boolean>
  setJsonText: ScriptEditorStateSetter<string>
  setScript: ScriptEditorStateSetter<ScriptDefinition>
  setSuccess: ScriptEditorStateSetter<string>
  onInvalidDraft: () => void
  onSyncLiveDraft?: (live: { script: ScriptDefinition; jsonText: string; jsonDirty: boolean; invalid: boolean }) => void
}) {
  const onSyncLiveDraftRef = useRef(onSyncLiveDraft)
  onSyncLiveDraftRef.current = onSyncLiveDraft
  const parsedDraftCacheRef = useRef<{
    text: string
    dirty: boolean
    structuredScript: ScriptDefinition
    state: ReturnType<typeof deriveScriptJsonDraftState>
  } | null>(null)
  const getCachedDraftState = useCallback((
    text: string,
    dirty: boolean,
    structuredScript: ScriptDefinition,
    preparsedDirtyScript?: ScriptDefinition,
  ) => {
    if (!dirty) {
      return deriveScriptJsonDraftState(text, false, structuredScript)
    }
    const cached = parsedDraftCacheRef.current
    if (cached && cached.dirty && cached.text === text && !preparsedDirtyScript) {
      if (cached.structuredScript === structuredScript || cached.state.parseResult.ok) {
        return cached.state
      }
      const nextFallbackState = {
        ...cached.state,
        currentScript: structuredScript,
      }
      parsedDraftCacheRef.current = { text, dirty: true, structuredScript, state: nextFallbackState }
      return nextFallbackState
    }
    const computed = preparsedDirtyScript
      ? {
          currentScript: preparsedDirtyScript,
          parseMessage: '',
          parseResult: { ok: true as const, script: preparsedDirtyScript },
          status: 'dirty' as const,
          statusMessage: 'Unsaved JSON edits',
        }
      : deriveScriptJsonDraftState(text, true, structuredScript)
    parsedDraftCacheRef.current = { text, dirty: true, structuredScript, state: computed }
    return computed
  }, [])
  const formattedCacheRef = useRef<{ script: ScriptDefinition; text: string } | null>(null)
  const dslTabActiveRef = useRef(dslTabActive)
  dslTabActiveRef.current = dslTabActive
  const lastSyncedJsonRef = useRef<{ script: ScriptDefinition; text: string } | null>(
    formattedForScript === script && !jsonDirty && jsonText ? { script, text: jsonText } : null,
  )
  const prevSyncPairRef = useRef({ formattedForScript, jsonText })
  if (
    formattedForScript === script
    && !jsonDirty
    && jsonText
    && prevSyncPairRef.current.formattedForScript !== formattedForScript
    && prevSyncPairRef.current.jsonText !== jsonText
  ) {
    lastSyncedJsonRef.current = { script, text: jsonText }
  }
  prevSyncPairRef.current = { formattedForScript, jsonText }
  const latestDraftSourceRef = useRef({ script, jsonDirty, jsonText, formattedForScript })
  latestDraftSourceRef.current = { script, jsonDirty, jsonText, formattedForScript }
  const formattedScriptJson = useMemo(() => {
    const cached = formattedCacheRef.current
    if (cached && cached.script === script) return cached.text
    const latest = latestDraftSourceRef.current
    const synced = lastSyncedJsonRef.current
    if (synced && synced.script === script && synced.text === latest.jsonText && !latest.jsonDirty) {
      formattedCacheRef.current = { script, text: latest.jsonText }
      return latest.jsonText
    }
    if (!dslTabActive && !latest.jsonDirty) {
      return latest.jsonText
    }
    const next = formatScriptJson(script)
    formattedCacheRef.current = { script, text: next }
    return next
  }, [dslTabActive, script])
  const getLatestFormattedJson = useCallback(() => {
    const latest = latestDraftSourceRef.current
    const currentScript = latest.script
    const cached = formattedCacheRef.current
    if (cached && cached.script === currentScript) return cached.text
    const synced = lastSyncedJsonRef.current
    if (synced && synced.script === currentScript && synced.text === latest.jsonText && !latest.jsonDirty) {
      formattedCacheRef.current = { script: currentScript, text: latest.jsonText }
      return latest.jsonText
    }
    const next = formatScriptJson(currentScript)
    formattedCacheRef.current = { script: currentScript, text: next }
    return next
  }, [])
  const latestDraftInputsRef = useRef({ jsonDirty, jsonText, script })
  latestDraftInputsRef.current = { jsonDirty, jsonText, script }

  const draftState = useMemo(
    () => getCachedDraftState(jsonText, jsonDirty, script),
    [getCachedDraftState, jsonDirty, jsonText, script],
  )

  useEffect(() => {
    if (!dslTabActive && !jsonDirty) return
    const synchronized = synchronizeStructuredScriptJson(script, jsonText, jsonDirty, formattedScriptJson)
    if (synchronized.changed) {
      lastSyncedJsonRef.current = { script, text: synchronized.text }
      setJsonText(synchronized.text)
    } else if (!jsonDirty) {
      lastSyncedJsonRef.current = { script, text: jsonText }
    }
  }, [dslTabActive, formattedScriptJson, jsonDirty, jsonText, script, setJsonText])

  const resolveCurrentScript = useCallback((): ScriptDefinition => {
    // Same source-of-truth rule as deriveScriptJsonDraftState: a clean JSON pane
    // is only a projection of the structured script, so save/validate/replay do
    // not need to re-parse the whole document to learn what they already hold.
    const latest = latestDraftInputsRef.current
    if (!latest.jsonDirty) return latest.script
    const cached = parsedDraftCacheRef.current
    if (cached && cached.dirty && cached.text === latest.jsonText) {
      if (!cached.state.parseResult.ok) throw new Error(cached.state.parseResult.message)
      return cached.state.parseResult.script
    }
    const parsed = parseScriptJsonDraft(latest.jsonText)
    if (!parsed.ok) throw new Error(parsed.message)
    return parsed.script
  }, [])

  const syncLiveJsonInputs = useCallback((next: {
    script?: ScriptDefinition
    jsonText?: string
    jsonDirty?: boolean
    parsedScript?: ScriptDefinition
  }) => {
    const prevInputs = latestDraftInputsRef.current
    const updatedScript = next.script ?? prevInputs.script
    const updatedText = next.jsonText ?? prevInputs.jsonText
    const updatedDirty = next.jsonDirty ?? prevInputs.jsonDirty
    latestDraftInputsRef.current = { script: updatedScript, jsonText: updatedText, jsonDirty: updatedDirty }
    latestDraftSourceRef.current = {
      ...latestDraftSourceRef.current,
      script: updatedScript,
      jsonText: updatedText,
      jsonDirty: updatedDirty,
    }
    const liveState = getCachedDraftState(
      updatedText,
      updatedDirty,
      updatedScript,
      updatedDirty ? next.parsedScript : undefined,
    )
    onSyncLiveDraftRef.current?.({
      script: liveState.currentScript,
      jsonText: updatedText,
      jsonDirty: updatedDirty,
      invalid: Boolean(liveState.parseMessage),
    })
  }, [getCachedDraftState])

  const commitJsonDraft = useCallback((nextScript: ScriptDefinition, message?: string) => {
    setScript(nextScript)
    if (dslTabActiveRef.current || latestDraftInputsRef.current.jsonDirty) {
      const formatted = formatScriptJson(nextScript)
      formattedCacheRef.current = { script: nextScript, text: formatted }
      lastSyncedJsonRef.current = { script: nextScript, text: formatted }
      syncLiveJsonInputs({ script: nextScript, jsonText: formatted, jsonDirty: false })
      setJsonText(formatted)
    } else {
      formattedCacheRef.current = null
      lastSyncedJsonRef.current = null
      syncLiveJsonInputs({ script: nextScript, jsonDirty: false })
    }
    setJsonDirty(false)
    setError('')
    if (message) setSuccess(message)
  }, [setError, setJsonDirty, setJsonText, setScript, setSuccess, syncLiveJsonInputs])

  const applyJsonDraft = useCallback(() => {
    setSuccess('')
    const latestText = latestDraftInputsRef.current.jsonText
    const cached = parsedDraftCacheRef.current
    const parsed = cached && cached.dirty && cached.text === latestText
      ? cached.state.parseResult
      : parseScriptJsonDraft(latestText)
    if (!parsed.ok) {
      setError(parsed.message)
      onInvalidDraft()
      return
    }
    commitJsonDraft(parsed.script, 'Applied script JSON to the authoring tools.')
  }, [commitJsonDraft, onInvalidDraft, setError, setSuccess])

  const formatJsonDraft = useCallback(() => {
    setSuccess('')
    const latest = latestDraftInputsRef.current
    const formatted = formatScriptJsonDraft(latest.jsonText, latest.script)
    if (!formatted.ok) {
      setError(formatted.message)
      onInvalidDraft()
      return
    }
    syncLiveJsonInputs({
      jsonText: formatted.text,
      jsonDirty: formatted.dirty,
      parsedScript: formatted.dirty ? formatted.script : undefined,
    })
    setJsonText(formatted.text)
    setJsonDirty(formatted.dirty)
    setError('')
  }, [onInvalidDraft, setError, setJsonDirty, setJsonText, setSuccess, syncLiveJsonInputs])

  const resetJsonDraft = useCallback(() => {
    const formatted = getLatestFormattedJson()
    lastSyncedJsonRef.current = { script: latestDraftInputsRef.current.script, text: formatted }
    syncLiveJsonInputs({ jsonText: formatted, jsonDirty: false })
    setJsonText(formatted)
    setJsonDirty(false)
    setError('')
    setSuccess('Reset script JSON from the structured editor.')
  }, [getLatestFormattedJson, setError, setJsonDirty, setJsonText, setSuccess, syncLiveJsonInputs])

  const changeJsonDraft = useCallback((value: string) => {
    // Same dirty rule as updateScriptJsonText, but compared against the live
    // memoized projection ref: re-serializing the whole script on every keystroke
    // is an O(script) cost, and reading via ref avoids stale comparisons if a
    // retained hidden editor invokes onChange before re-rendering.
    const dirty = value !== getLatestFormattedJson()
    syncLiveJsonInputs({ jsonText: value, jsonDirty: dirty })
    setJsonText(value)
    setJsonDirty(dirty)
  }, [getLatestFormattedJson, setJsonDirty, setJsonText, syncLiveJsonInputs])

  return {
    ...draftState,
    applyJsonDraft,
    changeJsonDraft,
    commitJsonDraft,
    formatJsonDraft,
    formattedScriptJson,
    getLatestFormattedJson,
    resetJsonDraft,
    resolveCurrentScript,
    syncLiveJsonInputs,
  }
}

export function useScriptJsonNavigationController({
  dslTabActive = true,
  jsonText,
  parameterCandidates,
  resolveLiveJsonText,
  script,
}: {
  dslTabActive?: boolean
  jsonText: string
  parameterCandidates: ParameterCandidate[]
  resolveLiveJsonText?: () => string
  script: ScriptDefinition
}) {
  const [authorCodeFocus, rawSetAuthorCodeFocus] = useState<AuthorCodeFocus | null>(null)
  const authorCodeFocusRef = useRef<AuthorCodeFocus | null>(authorCodeFocus)
  authorCodeFocusRef.current = authorCodeFocus
  const setAuthorCodeFocus = useCallback((update: SetStateAction<AuthorCodeFocus | null>) => {
    const next = typeof update === 'function' ? update(authorCodeFocusRef.current) : update
    authorCodeFocusRef.current = next
    rawSetAuthorCodeFocus(next)
  }, [])
  const [showFullScriptJson, setShowFullScriptJson] = useState(false)
  const [outlineActionListCollapsed, setOutlineActionListCollapsed] = useState(false)
  const [outlineActionFilter, setOutlineActionFilter] = useState('')
  const [selectedOutlineParameterName, setSelectedOutlineParameterName] = useState<string | null>(null)
  const [parameterPaneShowAuto, setParameterPaneShowAuto] = useState(false)
  const [scriptJsonSidebarTab, setScriptJsonSidebarTab] = useState<ScriptJsonSidebarTab>(SCRIPT_JSON_DEFAULT_COMPANION_TAB)
  const [activeAutoParameterCandidateId, setActiveAutoParameterCandidateId] = useState<string | null>(null)
  const [activeAutoParameterOccurrenceIndex, setActiveAutoParameterOccurrenceIndex] = useState(0)
  const [jsonLineJumpRequest, setJsonLineJumpRequest] = useState<{ line: number; nonce: number } | null>(null)

  // buildScriptOutlineSummary walks every init/action/teardown step and
  // JSON-serializes each one to harvest parameter refs, so it must not rerun
  // for structured edits it cannot observe. The only script fields it reads are
  // the three phase lists and the auto-transaction mode, so key the memo on
  // those instead of the whole script identity: renaming the script, retuning
  // config, or editing parameters/data sources now reuses the built outline.
  const outlineActions = script.actions
  const outlineInit = script.init
  const outlineTeardown = script.teardown
  const outlineAutoTransactions = script.config.run_logic?.auto_transactions
  const outlineSummary = useMemo(
    () => buildScriptOutlineSummary(script),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [outlineActions, outlineInit, outlineTeardown, outlineAutoTransactions],
  )
  const parameterReferenceCounts = useMemo(() => {
    const counts = new Map<string, number>()
    outlineSummary.actions.forEach(action => {
      action.parameterRefs.forEach(ref => counts.set(ref, (counts.get(ref) || 0) + 1))
    })
    return counts
  }, [outlineSummary.actions])
  const selectedOutlineParameterExists = Boolean(
    selectedOutlineParameterName
    && (script.parameters || []).some(parameter => parameter.name === selectedOutlineParameterName),
  )
  const activeNavigationJsonText =
    dslTabActive && selectedOutlineParameterExists && selectedOutlineParameterName
      ? (resolveLiveJsonText ? resolveLiveJsonText() : jsonText)
      : ''
  const parameterMatchRanges = useMemo(
    () => selectedOutlineParameterName && activeNavigationJsonText
      ? findParameterReferencesInJson(activeNavigationJsonText, selectedOutlineParameterName)
      : [],
    [activeNavigationJsonText, selectedOutlineParameterName],
  )
  const selectedOutlineParameterIndex = useMemo(
    () => (script.parameters || []).findIndex(parameter => parameter.name === selectedOutlineParameterName),
    [script.parameters, selectedOutlineParameterName],
  )
  const selectedOutlineParameter = useMemo(
    () => selectedOutlineParameterIndex >= 0 ? (script.parameters || [])[selectedOutlineParameterIndex] : null,
    [script.parameters, selectedOutlineParameterIndex],
  )
  const selectedParameterReferenceLines = useMemo(
    () => activeNavigationJsonText ? parameterReferenceLines(activeNavigationJsonText, parameterMatchRanges) : [],
    [activeNavigationJsonText, parameterMatchRanges],
  )
  const selectedParameterDataInfo = useMemo((): { fileName: string; rows: number | null; unique: number | null } | null => {
    const parameter = selectedOutlineParameter
    if (!parameter?.data_source || !parameterReadsDataset(parameter)) return null
    const sourceIndex = findDataSourceIndexByName(script.data_sources, parameter.data_source)
    const source = sourceIndex !== null ? script.data_sources?.[sourceIndex] : null
    const fileName = source?.path || source?.name || parameter.data_source || ''
    if (!source) return { fileName, rows: null, unique: null }
    const parsed = parseInlineData(source)
    if (parsed.rows.length === 0) return { fileName, rows: null, unique: null }
    const columnIndexes = getExactParameterDataColumnIndexes(parameter, parsed.columns)
    if (columnIndexes.length === 0) return { fileName, rows: null, unique: null }
    const rows = columnIndexes.reduce((max, colIdx) => Math.max(max, effectiveColumnRowCount(source, parsed, colIdx)), 0)
    const unique = countUniqueColumnValues(parsed, columnIndexes, source)
    return { fileName, rows, unique }
  }, [selectedOutlineParameter, script.data_sources])
  const selectedParameterSameLineOptions = useMemo(() => {
    const options = getSameLineParameterOptions(script.parameters || [], selectedOutlineParameterIndex, script.data_sources)
    return selectedOutlineParameter
      ? getSameLineParameterSelectOptions(selectedOutlineParameter, options)
      : options
  }, [script.data_sources, script.parameters, selectedOutlineParameterIndex, selectedOutlineParameter])
  const activeAutoParameterCandidate = useMemo(
    () => parameterCandidates.find(candidate => candidate.id === activeAutoParameterCandidateId) || parameterCandidates[0] || null,
    [activeAutoParameterCandidateId, parameterCandidates],
  )
  const normalizedAutoParameterOccurrenceIndex = normalizeOccurrenceIndex(
    activeAutoParameterCandidate?.occurrences.length || 0,
    activeAutoParameterOccurrenceIndex,
  )
  const activeAutoParameterOccurrence = activeAutoParameterCandidate
    ? activeAutoParameterCandidate.occurrences[normalizedAutoParameterOccurrenceIndex] || null
    : null
  const autoParameterSidebarActive = scriptJsonSidebarTab === 'auto-params'
    && (!selectedOutlineParameterExists || parameterPaneShowAuto)
  const activeAutoParameterPath = autoParameterSidebarActive
    ? codePathForParameterCandidateOccurrence(activeAutoParameterOccurrence)
    : ''
  const selectedAuthorJsonScope = useMemo(
    () => resolveAuthorJsonScope(script, authorCodeFocus),
    [authorCodeFocus, script],
  )
  const selectedAuthorJsonText = useMemo(
    () => selectedAuthorJsonScope ? JSON.stringify(selectedAuthorJsonScope.action, null, 2) : '',
    [selectedAuthorJsonScope],
  )

  useEffect(() => {
    if (!selectedOutlineParameterName) return
    if (script.parameters?.some(parameter => parameter.name === selectedOutlineParameterName)) return
    setSelectedOutlineParameterName(null)
  }, [script.parameters, selectedOutlineParameterName])

  useEffect(() => {
    if (parameterCandidates.length === 0) {
      setActiveAutoParameterCandidateId(null)
      setActiveAutoParameterOccurrenceIndex(0)
      return
    }
    setActiveAutoParameterCandidateId(current => (
      current && parameterCandidates.some(candidate => candidate.id === current)
        ? current
        : parameterCandidates[0].id
    ))
  }, [parameterCandidates])

  useEffect(() => {
    if (!activeAutoParameterCandidate) return
    setActiveAutoParameterOccurrenceIndex(index => normalizeOccurrenceIndex(
      activeAutoParameterCandidate.occurrences.length,
      index,
    ))
  }, [activeAutoParameterCandidate])

  const requestJsonLineJump = useCallback((line: number) => {
    setJsonLineJumpRequest({ line, nonce: Date.now() })
  }, [])

  return {
    activeAutoParameterCandidate,
    activeAutoParameterOccurrence,
    activeAutoParameterOccurrenceIndex,
    activeAutoParameterPath,
    authorCodeFocus,
    authorCodeFocusRef,
    autoParameterSidebarActive,
    jsonLineJumpRequest,
    normalizedAutoParameterOccurrenceIndex,
    outlineActionFilter,
    outlineActionListCollapsed,
    parameterMatchRanges,
    parameterPaneShowAuto,
    parameterReferenceCounts,
    requestJsonLineJump,
    scriptJsonSidebarTab,
    selectedAuthorJsonScope,
    selectedAuthorJsonText,
    selectedOutlineParameter,
    selectedOutlineParameterExists,
    selectedOutlineParameterIndex,
    selectedOutlineParameterName,
    selectedParameterDataInfo,
    selectedParameterReferenceLines,
    selectedParameterSameLineOptions,
    setActiveAutoParameterCandidateId,
    setActiveAutoParameterOccurrenceIndex,
    setAuthorCodeFocus,
    setOutlineActionFilter,
    setOutlineActionListCollapsed,
    setParameterPaneShowAuto,
    setScriptJsonSidebarTab,
    setSelectedOutlineParameterName,
    setShowFullScriptJson,
    showFullScriptJson,
  }
}

export function useJsonParameterMenu({
  parameters,
  onBeginParameterEdit,
  onChooseExistingParameter,
  onReviewOccurrences,
}: {
  parameters: ScriptParameterDefinition[]
  onBeginParameterEdit: (draft: ActionEditorParameterDraft) => void
  onChooseExistingParameter: (draft: ActionEditorParameterDraft) => void
  onReviewOccurrences: (draft: ActionEditorParameterDraft) => void
}) {
  const [selectionState, setSelectionState] = useState<ActionEditorSelectionState | null>(null)

  useEffect(() => {
    if (!selectionState) return
    const closeMenu = () => setSelectionState(null)
    window.addEventListener('click', closeMenu)
    return () => window.removeEventListener('click', closeMenu)
  }, [selectionState])

  const openSelectionMenu = useCallback((selection: JsonPaneSelectionRequest) => {
    setSelectionState(selectionStateForJsonRequest(selection, parameters))
  }, [parameters])

  const buildDraft = useCallback((nextExistingName?: string | null) => (
    buildJsonParameterDraft(selectionState, parameters, nextExistingName)
  ), [parameters, selectionState])

  const openParameterEditor = useCallback((nextExistingName?: string | null) => {
    const draft = buildDraft(nextExistingName)
    if (!draft) return
    setSelectionState(null)
    onBeginParameterEdit(draft)
  }, [buildDraft, onBeginParameterEdit])

  const openExistingParameterChooser = useCallback(() => {
    const draft = buildDraft(null)
    if (!draft) return
    setSelectionState(null)
    onChooseExistingParameter(draft)
  }, [buildDraft, onChooseExistingParameter])

  const openOccurrenceReview = useCallback(() => {
    const draft = buildDraft(null)
    if (!draft) return
    setSelectionState(null)
    onReviewOccurrences(draft)
  }, [buildDraft, onReviewOccurrences])

  return {
    openExistingParameterChooser,
    openOccurrenceReview,
    openParameterEditor,
    openSelectionMenu,
    selectionState,
  }
}
