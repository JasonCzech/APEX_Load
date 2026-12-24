import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useNavigationGuard, useNavigationGuardRunner, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import type { ScriptDefinition } from '../types/scripts'
import type { ScriptAuthoringBaseline } from '../types/storedContent'
import { ApiError } from '../hooks/apiClient'
import { getErrorMessage } from '../utils/errorUtils'
import { admitScriptAuthoringBaseline, reapplyScriptDraft } from '../utils/scriptAuthoringRevision'
import { formatScriptJsonCached } from './scriptEditorJsonModel'
import { scriptsEqual } from './scriptEditorState'
import { admitValidationResponse, draftFingerprint, sameValidationBinding, validationContextChanges, validationRequestStillCurrent, type ValidationAdmission, type ValidationBinding, type ValidationEcho, type ValidationRequest, type ValidationStaleCause } from './scriptAuthoringSession'
import type { ScriptValidationContext } from '../types/scripts'

// ResolvedScriptDraft is the one resolution of the current draft that
// validate, save, replay and debug act on: pending data cells flushed, a dirty
// JSON pane parsed once, and the document's fingerprint.
export interface ResolvedScriptDraft {
  script: ScriptDefinition
  documentKey: string
  fingerprint: string
  editGeneration: number
}

export type AuthoringRevisionState = 'loading' | 'ready' | 'blocked'

// BaselineOptions pair the editor with the stored script's authoring revision:
// the baseline it was opened at, and a newer one under review after a
// conflict.
interface BaselineOptions {
  scriptId?: string
  projectId?: string
  initialAuthoring?: ScriptAuthoringBaseline | null
  initialRetainedNeedsReview?: boolean
  getScriptAuthoring: (scriptId: string, projectId?: string, signal?: AbortSignal) => Promise<ScriptAuthoringBaseline>
  // A load answers only for the editor scope it started in, while mounted.
  resourceScopeRef: { readonly current: unknown }
  mountedRef: { readonly current: boolean }
  // The editor's current document key (save updates it as well).
  documentKeyRef: { readonly current: string | null }
  // Lazy reader used when eager full-document serialization is deferred.
  readDocumentKey?: () => string | null
  hasPendingEdits: () => boolean
  // A loaded baseline becomes the editor's document.
  onHydrate: (script: ScriptDefinition) => void
  // The reviewed baseline is adopted: the document to show (the draft
  // reapplied to it, or the baseline itself) and the baseline it pairs with.
  onAdopt: (document: ScriptDefinition, baselineScript: ScriptDefinition, reapplied: boolean) => void
}

// DocumentOptions decide whether the editor holds unsaved work.
interface DocumentOptions {
  initialRetainedDraft?: ScriptDefinition | null
  jsonDirty: boolean
  pendingEditCount: number
  formattedDocument: string
  savedDocumentKey: string
  // Structural comparison inputs so typing avoids eager full-document serialization.
  currentScript?: ScriptDefinition
  baselineScript?: ScriptDefinition | null
  // Synchronous reader for same-tick actions executed before React re-renders.
  readLive?: () => [jsonDirty: boolean, currentScript: ScriptDefinition, savedDocumentKey: string]
}

// NavigationOptions guard leaving the editor while it holds unsaved work.
interface NavigationOptions {
  id: string
  label: string
  /**
   * Added to the leave prompt while the edit changed shared data that stays
   * either way (a data pool created, a column added).
   */
  leaveNote?: string
  /**
   * Shared data this edit created stands unused (a data pool after an undo):
   * leaving asks first even when the script itself has nothing to save.
   */
  holdsSharedChanges?: boolean
  /**
   * Work under way that leaving would drop (an app file that uploads), said
   * in the leave prompt: leaving asks first even with nothing to save.
   */
  pendingNote?: string
  save: () => Promise<boolean>
  onClose?: () => void
  onReturn?: () => void
  // The guards of a source surface that stays open behind the editor. Close
  // and the return both lead back to it, so leaving keeps them.
  retainedGuardIds?: readonly string[]
}

interface CommonOptions {
  // The document the editor was opened with, and whether it opens as unsaved
  // work (a draft never saved to the library).
  initialScript?: ScriptDefinition | null
  initiallyDirty?: boolean
  // The parsed current document (structured script or a dirty JSON pane).
  resolveCurrentScript: () => ScriptDefinition
  // Applies and commits pending data-cell edits, returning the edit generation.
  flushPendingEdits: (script: ScriptDefinition) => { script: ScriptDefinition; editGeneration: number }
  // The current document's canonical JSON, or null while the JSON pane is invalid
  // or full-document hashing is deferred until a binding is needed.
  documentKey: string | null
  // Deferred reader used only when an active binding requires the document key.
  lazyDocumentKey?: () => string | null
  // Forces binding computation even while documentKey is deferred.
  needsCurrentBinding?: boolean
  // Everything else a validation result depends on.
  context: string
  document?: DocumentOptions
  navigation?: NavigationOptions
  // Reads the controller's current validation context for the result held
  // now (AUTH-B); omitted, results bind to their document only.
  probeValidationContext?: (binding: ValidationBinding) => Promise<ScriptValidationContext | null>
}

// The session either owns the paired baseline, or is told the revision the
// draft was edited from ('' for an unsaved script). Without a baseline it is
// always ready to save, and the baseline calls do nothing.
type Options = CommonOptions & (
  | { baseline: BaselineOptions; contentRevision?: never }
  | { baseline?: undefined; contentRevision?: string }
)

const noop = () => undefined

// useScriptAuthoringSession owns the script editor's session: the protocol
// shared by validate, save, replay and debug (draft resolution, the binding a
// validation result must still match to be current, and the request
// generation that drops late responses); the paired authoring baseline of a
// stored script; whether the editor holds unsaved work; and guarded
// navigation away from it.
// The interval at which a held result's controller context is re-read while
// the editor's window has focus (also on focus and when the page becomes
// visible). After a failed probe the spacing doubles, up to the maximum.
export const VALIDATION_CONTEXT_PROBE_INTERVAL_MS = 60_000
export const VALIDATION_CONTEXT_PROBE_SPACING_MS = 5_000
export const VALIDATION_CONTEXT_PROBE_MAX_BACKOFF_MS = 10 * 60_000

export function useScriptAuthoringSession({ initialScript, initiallyDirty: givenInitiallyDirty, resolveCurrentScript, flushPendingEdits, documentKey, lazyDocumentKey, needsCurrentBinding, contentRevision: givenRevision = '', context, baseline: baselineOptions, document: documentOptions, navigation: navigationOptions, probeValidationContext: probeValidationContextOption }: Options) {
  // ---- Paired baseline ----------------------------------------------------
  const [authoringBaseline, setAuthoringBaseline] = useState<ScriptAuthoringBaseline | null>(null)
  const [authoringRevisionState, setAuthoringRevisionState] = useState<AuthoringRevisionState>(baselineOptions ? 'loading' : 'ready')
  const [authoringRevisionReason, setAuthoringRevisionReason] = useState('')
  const [reviewedAuthoringBaseline, setReviewedAuthoringBaseline] = useState<ScriptAuthoringBaseline | null>(null)
  const [authoringReviewLoading, setAuthoringReviewLoading] = useState(false)
  const authoringLoadGenerationRef = useRef(0)
  // Callbacks are read at call time, so the load effect follows the editor's
  // inputs, not its handlers' identities.
  const baselineOptionsRef = useRef(baselineOptions)
  baselineOptionsRef.current = baselineOptions
  const scriptId = baselineOptions?.scriptId
  const projectId = baselineOptions?.projectId
  const initialAuthoring = baselineOptions?.initialAuthoring
  const initialRetainedNeedsReview = Boolean(baselineOptions?.initialRetainedNeedsReview)
  const initiallyDirty = Boolean(givenInitiallyDirty)
  const getScriptAuthoring = baselineOptions?.getScriptAuthoring
  const ownsBaseline = Boolean(baselineOptions)

  useEffect(() => {
    const options = baselineOptionsRef.current
    if (!options || !getScriptAuthoring) return undefined
    const generation = ++authoringLoadGenerationRef.current
    const scope = options.resourceScopeRef.current
    const current = () => authoringLoadGenerationRef.current === generation && options.resourceScopeRef.current === scope && options.mountedRef.current
    const abort = new AbortController()
    setAuthoringBaseline(null)
    setReviewedAuthoringBaseline(null)
    setAuthoringRevisionReason('')
    setAuthoringReviewLoading(false)
    if (!scriptId) { setAuthoringRevisionState('ready'); return () => abort.abort() }
    if (!initialAuthoring && initialRetainedNeedsReview) {
      setAuthoringRevisionState('blocked')
      setAuthoringRevisionReason('The canonical authoring baseline could not be loaded. Your draft is retained. Load the current baseline and explicitly review it before saving.')
      return () => abort.abort()
    }
    setAuthoringRevisionState('loading')
    const initialKey = options.readDocumentKey ? options.readDocumentKey() : options.documentKeyRef.current
    const load = async () => {
      try {
        const loaded = initialAuthoring
          ? admitScriptAuthoringBaseline(initialAuthoring.projection, initialAuthoring.etag, scriptId, projectId)
          : await getScriptAuthoring(scriptId, projectId, abort.signal)
        if (!current()) return
        const latest = baselineOptionsRef.current ?? options
        const latestKey = latest.readDocumentKey ? latest.readDocumentKey() : latest.documentKeyRef.current
        if (initialRetainedNeedsReview || (!initialAuthoring && (initiallyDirty || latestKey !== initialKey || latest.hasPendingEdits()))) {
          setReviewedAuthoringBaseline(loaded)
          setAuthoringRevisionState('blocked')
          setAuthoringRevisionReason('The server baseline loaded after this draft was edited. Review and explicitly reapply the draft before saving.')
          return
        }
        setAuthoringBaseline(loaded)
        setAuthoringRevisionState('ready')
        if (!initialAuthoring) latest.onHydrate(loaded.projection.script)
      } catch (cause) {
        if (!current()) return
        setAuthoringRevisionState('blocked')
        setAuthoringRevisionReason(getErrorMessage(cause, 'Unable to load a protected authoring baseline.'))
      }
    }
    void load()
    return () => { abort.abort(); authoringLoadGenerationRef.current += 1 }
  }, [getScriptAuthoring, initialAuthoring, initialRetainedNeedsReview, initialScript, initiallyDirty, projectId, scriptId])

  // loadCurrentAuthoringBaseline reads the server's current baseline for
  // review after a conflict.
  const loadCurrentAuthoringBaseline = useCallback(async () => {
    const options = baselineOptionsRef.current
    if (!options || !scriptId || authoringReviewLoading) return
    const generation = ++authoringLoadGenerationRef.current
    const scope = options.resourceScopeRef.current
    const current = () => authoringLoadGenerationRef.current === generation && options.resourceScopeRef.current === scope && options.mountedRef.current
    setAuthoringReviewLoading(true)
    setReviewedAuthoringBaseline(null)
    try {
      const loaded = await options.getScriptAuthoring(scriptId, projectId)
      if (!current()) return
      setReviewedAuthoringBaseline(loaded)
    } catch (cause) {
      if (current()) setAuthoringRevisionReason(getErrorMessage(cause, 'Unable to load the current baseline.'))
    } finally {
      if (current()) setAuthoringReviewLoading(false)
    }
  }, [authoringReviewLoading, projectId, scriptId])

  // acceptSavedBaseline pairs the editor with the revision a save produced.
  const acceptSavedBaseline = useCallback((saved: ScriptAuthoringBaseline) => {
    if (baselineOptionsRef.current) setAuthoringBaseline(saved)
  }, [])

  // blockForReconciliation stops saving until the current baseline has been
  // reviewed (a save refused for a changed revision, or of unknown outcome).
  const blockForReconciliation = useCallback((reason: string) => {
    if (!baselineOptionsRef.current) return
    setAuthoringRevisionState('blocked')
    setReviewedAuthoringBaseline(null)
    setAuthoringRevisionReason(reason)
  }, [])

  // ---- Unsaved work -------------------------------------------------------
  const initialRetainedDraft = documentOptions?.initialRetainedDraft
  const [initialSaveRequired, setInitialSaveRequired] = useState(initiallyDirty || Boolean(initialRetainedDraft))
  const initialSaveRequiredRef = useRef(initialSaveRequired)
  initialSaveRequiredRef.current = initialSaveRequired
  const retainedDraftSavedRef = useRef(false)
  const prevRetainedDraftRef = useRef(initialRetainedDraft)
  if (prevRetainedDraftRef.current !== initialRetainedDraft) {
    prevRetainedDraftRef.current = initialRetainedDraft
    if (initialRetainedDraft) {
      retainedDraftSavedRef.current = false
      initialSaveRequiredRef.current = true
    }
  }
  const initialSaveSourceRef = useRef({ script: initialScript, initiallyDirty })
  useEffect(() => {
    const previous = initialSaveSourceRef.current
    if (previous.script !== initialScript || (!previous.initiallyDirty && initiallyDirty)) {
      const nextRequired = initiallyDirty || Boolean(initialRetainedDraft)
      initialSaveRequiredRef.current = nextRequired
      if (nextRequired) retainedDraftSavedRef.current = false
      setInitialSaveRequired(nextRequired)
    }
    initialSaveSourceRef.current = { script: initialScript, initiallyDirty }
  }, [initialScript, initiallyDirty, initialRetainedDraft])
  // The one dirty calculation: navigation guards, save, download, validation
  // and the evidence summary all read it.
  const hasDocumentOptions = Boolean(documentOptions)
  const docCurrentScript = documentOptions?.currentScript
  const docBaselineScript = documentOptions?.baselineScript
  const docFormatted = documentOptions?.formattedDocument
  const docSavedKey = documentOptions?.savedDocumentKey
  const hasStructuredDocumentChanges = useMemo(() => {
    if (!hasDocumentOptions) return false
    if (docCurrentScript !== undefined) {
      if (docBaselineScript && docCurrentScript === docBaselineScript) return false
      if (docBaselineScript && !scriptsEqual(docCurrentScript, docBaselineScript)) return true
      return formatScriptJsonCached(docCurrentScript) !== docSavedKey
    }
    return docFormatted !== docSavedKey
  }, [docBaselineScript, docCurrentScript, docFormatted, docSavedKey, hasDocumentOptions])
  const hasDocumentChanges = hasDocumentOptions && (
    (Boolean(initialRetainedDraft) && !retainedDraftSavedRef.current)
    || documentOptions!.jsonDirty
    || documentOptions!.pendingEditCount > 0
    || hasStructuredDocumentChanges
  )
  const dirty = Boolean(documentOptions) && (initialSaveRequired || hasDocumentChanges)
  const documentOptionsRef = useRef(documentOptions)
  documentOptionsRef.current = documentOptions
  const isDirtyLive = useCallback((candidateScript?: ScriptDefinition): boolean => {
    const opts = documentOptionsRef.current
    if (!opts) return false
    if (initialSaveRequiredRef.current || (Boolean(prevRetainedDraftRef.current) && !retainedDraftSavedRef.current)) return true
    const live = opts.readLive?.()
    if ((live ? live[0] : opts.jsonDirty) || (baselineOptionsRef.current ? baselineOptionsRef.current.hasPendingEdits() : opts.pendingEditCount > 0)) return true
    const target = candidateScript ?? (live ? live[1] : opts.currentScript)
    const savedKey = live ? live[2] : opts.savedDocumentKey
    return target !== undefined ? formatScriptJsonCached(target) !== savedKey : opts.formattedDocument !== savedKey
  }, [])
  // markSaved records that the editor's document was saved to the library.
  const markSaved = useCallback(() => {
    retainedDraftSavedRef.current = true
    initialSaveRequiredRef.current = false
    setInitialSaveRequired(false)
  }, [])

  // ---- Validation binding -------------------------------------------------
  const contentRevision = ownsBaseline ? authoringBaseline?.projection.content_revision ?? '' : givenRevision
  const [validatedBinding, setValidatedBinding] = useState<ValidationBinding | null>(null)
  const shouldComputeBinding = documentKey !== null || validatedBinding !== null || Boolean(needsCurrentBinding)
  const effectiveDocumentKey = useMemo(
    () => (documentKey !== null ? documentKey : (shouldComputeBinding && lazyDocumentKey ? lazyDocumentKey() : null)),
    [documentKey, lazyDocumentKey, shouldComputeBinding],
  )
  const currentBinding = useMemo<ValidationBinding | null>(
    () => effectiveDocumentKey === null ? null : { fingerprint: draftFingerprint(effectiveDocumentKey), contentRevision, context },
    [contentRevision, context, effectiveDocumentKey],
  )
  const currentBindingRef = useRef(currentBinding)
  currentBindingRef.current = currentBinding
  const documentKeyValueRef = useRef(documentKey)
  documentKeyValueRef.current = documentKey
  const lazyDocumentKeyRef = useRef(lazyDocumentKey)
  lazyDocumentKeyRef.current = lazyDocumentKey
  const contentRevisionRef = useRef(contentRevision)
  contentRevisionRef.current = contentRevision
  const contextRef = useRef(context)
  contextRef.current = context
  const readCurrentBinding = useCallback((): ValidationBinding | null => {
    if (lazyDocumentKeyRef.current) {
      const liveKey = lazyDocumentKeyRef.current()
      return liveKey === null
        ? null
        : { fingerprint: draftFingerprint(liveKey), contentRevision: contentRevisionRef.current, context: contextRef.current }
    }
    if (currentBindingRef.current !== null) return currentBindingRef.current
    return documentKeyValueRef.current === null
      ? null
      : { fingerprint: draftFingerprint(documentKeyValueRef.current), contentRevision: contentRevisionRef.current, context: contextRef.current }
  }, [])
  const latestRequestRef = useRef(0)
  // The controller context the current result was validated under, and the
  // one a later probe observed (AUTH-B). A result from a controller that
  // reports no context binds to its document only.
  const [validatedContext, setValidatedContext] = useState<ScriptValidationContext | null>(null)
  const [observedContext, setObservedContext] = useState<ScriptValidationContext | null>(null)
  // A stored-script probe answered that a newer revision was saved: its
  // context can no longer be read for the content this result validated.
  const [storedRevisionChanged, setStoredRevisionChanged] = useState(false)
  // Consecutive failed context probes; a new result starts afresh.
  const probeFailuresRef = useRef(0)
  const validationContextChanged: ValidationStaleCause[] = !validatedBinding ? []
    : storedRevisionChanged ? ['stored_script'] : validationContextChanges(validatedContext, observedContext)

  const resolveDraft = useCallback((): ResolvedScriptDraft => {
    const { script, editGeneration } = flushPendingEdits(resolveCurrentScript())
    const key = formatScriptJsonCached(script)
    return { script, documentKey: key, fingerprint: draftFingerprint(key), editGeneration }
  }, [flushPendingEdits, resolveCurrentScript])

  // adoptReviewedAuthoringBaseline makes the reviewed baseline current: the
  // draft reapplied to it, or (reapply false) the baseline itself.
  const adoptReviewedAuthoringBaseline = useCallback((reapply: boolean) => {
    const options = baselineOptionsRef.current
    if (!options || !reviewedAuthoringBaseline || authoringReviewLoading) return
    try {
      const adopted = reapply
        ? reapplyScriptDraft(resolveDraft().script, reviewedAuthoringBaseline, authoringBaseline?.projection.script || initialScript || undefined)
        : reviewedAuthoringBaseline.projection.script
      options.onAdopt(adopted, reviewedAuthoringBaseline.projection.script, reapply)
      setAuthoringBaseline(reviewedAuthoringBaseline)
      setReviewedAuthoringBaseline(null)
      setAuthoringRevisionReason('')
      setAuthoringRevisionState('ready')
    } catch (cause) { setAuthoringRevisionReason(getErrorMessage(cause, 'Resolve invalid draft JSON before reapplying.')) }
  }, [authoringBaseline, authoringReviewLoading, initialScript, resolveDraft, reviewedAuthoringBaseline])

  // beginValidation issues a request for draft and supersedes any earlier one.
  // The flushed draft may not have rendered yet, so the request binds to the
  // draft's own fingerprint and the session's current revision and context.
  const beginValidation = useCallback((draft: ResolvedScriptDraft, stored: boolean): ValidationRequest => {
    latestRequestRef.current += 1
    setValidatedBinding(null)
    setValidatedContext(null)
    setObservedContext(null)
    setStoredRevisionChanged(false)
    probeFailuresRef.current = 0
    const current = readCurrentBinding()
    return {
      requestId: latestRequestRef.current,
      stored,
      sent: { fingerprint: draft.fingerprint, contentRevision: contentRevisionRef.current, context: contextRef.current },
      issuedAgainst: current,
    }
  }, [readCurrentBinding])

  // admitValidation decides a response against the document current now.
  const admitValidation = useCallback((request: ValidationRequest, echo: ValidationEcho | null | undefined, current: ValidationBinding | null = readCurrentBinding()): ValidationAdmission => (
    admitValidationResponse(latestRequestRef.current, request, echo, current)
  ), [readCurrentBinding])

  // adoptValidated binds an admitted result to the document the editor holds
  // after applying it (validation may add runtime-settings metadata).
  const adoptValidated = useCallback((request: ValidationRequest, adoptedDocumentKey: string, context?: ScriptValidationContext | null) => {
    setValidatedBinding({ ...request.sent, fingerprint: draftFingerprint(adoptedDocumentKey) })
    setValidatedContext(context ?? null)
    setObservedContext(context ?? null)
    setStoredRevisionChanged(false)
    probeFailuresRef.current = 0
  }, [])

  // probeValidationContext re-reads the controller context for the result
  // held now. A probe answer is applied only while that same result is
  // still held: a late answer cannot judge a newer result.
  const probeRef = useRef(probeValidationContextOption)
  probeRef.current = probeValidationContextOption
  const validatedBindingRef = useRef(validatedBinding)
  validatedBindingRef.current = validatedBinding
  // One probe at a time, and none within VALIDATION_CONTEXT_PROBE_SPACING_MS
  // of the last (doubling after each failure): a focus and a visibility
  // change arrive together, a draft probe uploads the whole document, and
  // each probe resolves the script's secrets on the controller.
  const probeInFlightRef = useRef(false)
  const lastProbeAtRef = useRef(0)
  const probeValidationContext = useCallback(async () => {
    const probe = probeRef.current
    const binding = validatedBindingRef.current
    if (!probe || !binding || !sameValidationBinding(binding, readCurrentBinding())) return
    const spacing = Math.min(VALIDATION_CONTEXT_PROBE_SPACING_MS * 2 ** probeFailuresRef.current, VALIDATION_CONTEXT_PROBE_MAX_BACKOFF_MS)
    if (probeInFlightRef.current || Date.now() - lastProbeAtRef.current < spacing) return
    probeInFlightRef.current = true
    lastProbeAtRef.current = Date.now()
    const request = latestRequestRef.current
    const stillHeld = () => request === latestRequestRef.current && validatedBindingRef.current === binding
    try {
      const observed = await probe(binding)
      probeFailuresRef.current = 0
      if (observed && stillHeld()) setObservedContext(observed)
    } catch (cause) {
      // A newer stored revision is a definitive answer: the result no longer
      // describes the stored script. Anything else leaves the last
      // observation (a start rechecks everything) and backs off.
      if (cause instanceof ApiError && cause.status === 409 && cause.code === 'validation_context_revision_changed') {
        probeFailuresRef.current = 0
        if (stillHeld()) setStoredRevisionChanged(true)
      } else probeFailuresRef.current += 1
    } finally {
      probeInFlightRef.current = false
    }
  }, [readCurrentBinding])
  useEffect(() => {
    if (!validatedBinding || !validatedContext || !probeRef.current) return undefined
    const visible = () => typeof document === 'undefined' || document.visibilityState !== 'hidden'
    const onFocus = () => { if (visible()) void probeValidationContext() }
    // The periodic re-read runs only while the window has focus, so an idle
    // editor in a background window does not keep uploading its draft.
    const onInterval = () => { if (typeof document === 'undefined' || document.hasFocus()) onFocus() }
    window.addEventListener('focus', onFocus)
    document.addEventListener('visibilitychange', onFocus)
    const timer = window.setInterval(onInterval, VALIDATION_CONTEXT_PROBE_INTERVAL_MS)
    return () => {
      window.removeEventListener('focus', onFocus)
      document.removeEventListener('visibilitychange', onFocus)
      window.clearInterval(timer)
    }
  }, [probeValidationContext, validatedBinding, validatedContext])

  const isLatestValidation = useCallback((request: ValidationRequest) => request.requestId === latestRequestRef.current, [])

  // validationRequestIsCurrent: the latest request, for the document current now.
  const validationRequestIsCurrent = useCallback((request: ValidationRequest) => (
    validationRequestStillCurrent(latestRequestRef.current, request, readCurrentBinding())
  ), [readCurrentBinding])

  // invalidateValidation drops every in-flight request and the current result.
  const invalidateValidation = useCallback(() => {
    latestRequestRef.current += 1
    setValidatedBinding(null)
    setValidatedContext(null)
    setObservedContext(null)
  }, [])

  const clearValidatedBinding = useCallback(() => {
    setValidatedBinding(null)
    setValidatedContext(null)
    setObservedContext(null)
  }, [])

  // ---- Navigation ---------------------------------------------------------
  const navigationRef = useRef(navigationOptions)
  navigationRef.current = navigationOptions
  const holdsShared = Boolean(navigationOptions?.holdsSharedChanges)
  const pendingNote = navigationOptions?.pendingNote || ''
  const guardDirty = dirty || holdsShared || Boolean(pendingNote)
  const dirtyRef = useRef(guardDirty)
  dirtyRef.current = guardDirty
  const guardId = navigationOptions?.id
  const guardLabel = navigationOptions?.label
  const leaveNote = [navigationOptions?.leaveNote, pendingNote].filter(Boolean).join(' ')
  // Only shared data or an upload waits (the script itself is saved): there is nothing to save, only to leave or stay.
  const nothingToSave = guardDirty && !dirty
  const guard = useMemo<NavigationGuard | null>(() => guardId ? {
    id: guardId,
    label: guardLabel || guardId,
    canSave: !nothingToSave,
    description: nothingToSave
      ? `${guardLabel || guardId} has no unsaved changes${holdsShared ? ', but this edit left shared data behind' : ''}. ${leaveNote}`.trim()
      : leaveNote
        ? `${guardLabel || guardId} has unsaved changes. Save them before leaving, discard them, or keep editing. ${leaveNote}`
        : undefined,
    isDirty: () => dirtyRef.current,
    save: () => navigationRef.current?.save() ?? false,
    discard: noop,
  } : null, [guardId, guardLabel, holdsShared, leaveNote, nothingToSave])
  useNavigationGuard(guard, guardDirty)
  const { runGuarded } = useNavigationGuardRunner()
  // close and returnToSource leave the editor only after the guard accepts.
  const close = useCallback(() => {
    const onClose = navigationRef.current?.onClose
    if (onClose) runGuarded(onClose, navigationRef.current?.retainedGuardIds)
  }, [runGuarded])
  const returnToSource = useCallback(() => {
    const onReturn = navigationRef.current?.onReturn
    if (onReturn) runGuarded(onReturn, navigationRef.current?.retainedGuardIds)
  }, [runGuarded])

  return {
    currentBinding,
    validatedBinding,
    validationIsCurrent: sameValidationBinding(validatedBinding, currentBinding) && validationContextChanged.length === 0,
    // Components of the controller context that changed since the result
    // was validated; non-empty means the result is stale for that reason.
    validationContextChanged,
    validatedContext,
    probeValidationContext,
    resolveDraft,
    beginValidation,
    admitValidation,
    adoptValidated,
    isLatestValidation,
    validationRequestIsCurrent,
    invalidateValidation,
    clearValidatedBinding,
    authoringBaseline,
    authoringRevisionState,
    authoringRevisionReason,
    reviewedAuthoringBaseline,
    authoringReviewLoading,
    loadCurrentAuthoringBaseline,
    adoptReviewedAuthoringBaseline,
    acceptSavedBaseline,
    blockForReconciliation,
    dirty,
    hasDocumentChanges,
    isDirtyLive,
    markSaved,
    close,
    returnToSource,
  }
}
