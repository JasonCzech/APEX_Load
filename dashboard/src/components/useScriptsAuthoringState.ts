import type { ScriptAuthoringBaseline, ScriptSaveOptions } from '../types/storedContent'
import { baselineFromSavedScript } from '../utils/scriptAuthoringRevision'
import { useCallback, useEffect, useRef, useState } from 'react'

import { type AuthoringComponent, type StoredScenario, type StoredScript } from '../types'
import { type ScriptDefinition } from '../types/scripts'
import type { ObjectActivitySummary } from '../types/objectActivity'
import { useApi } from '../hooks/useApi'
import { composeComponentDraft, createApiDraft, createDatabaseDraft, createGrpcDraft, createJavaHttpDraft, createJmsDraft, createKafkaDraft, createNetworkDraft, createSoapDraft, createWebDraft, createWebSocketDraft } from './scriptDraftFactories'
import { getErrorMessage } from '../utils/errorUtils'
import { importSurfaceForLauncher, scriptImportLauncherDescriptor, type ScriptImportLauncherDescriptor, type ScriptImportSurface } from '../scriptImportLaunchers'

// An importer is opened by its launcher descriptor (scriptImportLaunchers);
// its sub-view is derived from the launcher, never named by callers.
export type ScriptsAuthoringSubView = 'list' | 'create-options' | 'create' | 'edit' | 'recorder' | ScriptImportSurface

/** The non-import sub-views a caller may open directly. */
export type ScriptsAuthoringEntryView = Exclude<ScriptsAuthoringSubView, ScriptImportSurface>

export interface DraftEditorFocus {
  targetAction?: string | null
  targetSection?: 'runtime' | 'parameter-data' | null
  targetDataSource?: string | null
  targetRuntimeArea?: string | null
}

export interface AuthoringReturnTarget {
  subView: ScriptsAuthoringSubView
  label: string
  description?: string
  /** The importer to return to, when the return target is an import surface. */
  importLauncher?: string | null
  importMode?: string | null
  /** The source surface's unsaved-work guards. The source stays open behind the editor, so leaving the editor for it keeps them. */
  retainedGuardIds?: string[]
}

export interface AuthoringState {
  subView: ScriptsAuthoringSubView
  editingId: string | null
  editingAuthoring?: ScriptAuthoringBaseline | null
  editingRetainedDraft?: ScriptDefinition | null
  editingRetainedNeedsReview?: boolean
  editingRetainedJsonText?: string
  editingRetainedCreatedSecretNames?: string[]
  editingScript: ScriptDefinition | null
  editingActivity?: ObjectActivitySummary
  /** Opens the saved script's editor in Debug or Author. */
  editingWorkspace?: 'author' | 'debug'
  /** Active center tab inside a saved script's editor. */
  editingTab?: string | null
  draftScript: ScriptDefinition | null
  draftInitiallyDirty: boolean
  draftEditorFocus: DraftEditorFocus | null
  draftReturnTarget: AuthoringReturnTarget | null
  authoringNotice: string | null
  importLauncher?: string | null
  importMode?: string | null
  importFiles?: File[] | null
}

export interface ImportedSaveResult {
  scripts: StoredScript[]
  scenario?: StoredScenario | null
  /**
   * The operator chose to continue importing, or unsaved drafts remain. Refresh
   * library data without replacing the importer with an editor.
   */
  stayInImportReview?: boolean
  /** Where the saved script's editor goes back to when it closes (the surface that saved it). */
  returnTarget?: AuthoringReturnTarget | null
  /** Opens the first saved script in Debug, ready to debug one iteration. */
  editorWorkspace?: 'debug'
  /** What the save needs the operator to finish: each dataset whose data pool must be chosen again. */
  warnings?: string[]
  /** Positional with scripts, when the save said: the warnings that name each script. */
  scriptWarnings?: string[][]
}

interface UseScriptsAuthoringStateOptions {
  api: ReturnType<typeof useApi>
  /** The sub-view to open; 'create' opens the create options. Ignored when initialImport is given. */
  initialMode?: ScriptsAuthoringEntryView
  /** The importer to open, as the route named it. */
  initialImport?: ScriptImportLauncherDescriptor | null
  initialEditId?: string
  initialWorkspace?: 'author' | 'debug'
  initialEditTab?: string
  projectId?: string
  /**
   * The page step the route names (the library, the builder, Recording
   * Studio, a draft). The page moves to it when it changes (Back, Forward, a
   * link); a draft cannot be restored, so a route to one without it opens the
   * builder.
   */
  builderStep?: 'list' | 'create' | 'record' | 'import' | 'draft' | null
}

export interface ScriptsCreateOptionActions {
  startApiScript: () => void
  startSoapScript: () => void
  startJavaHttpScript: () => void
  startWebSocketScript: () => void
  startGrpcScript: () => void
  startDatabaseScript: () => void
  startNetworkScript: () => void
  startWebScript: () => void
  startJmsScript: () => void
  startKafkaScript: () => void
  startTemplateScript: (script: ScriptDefinition) => void
  composeComponentScript: (component: AuthoringComponent) => void
  openRecorder: () => void
  openImportSurface: (launcher: string, mode?: string | null) => void
  openImportFiles: (launcher: string, files: File[], mode?: string | null) => void
  openEnterpriseArchiveImport: () => void
  openJMeterImport: () => void
  openSampleImport: () => void
  openJavaHttpImport: () => void
  openDevWebImport: () => void
  openHARImport: () => void
  openSalesforceImport: () => void
  openBrowserRecordingImport: () => void
  openOpenAPIImport: () => void
  openRAMLImport: () => void
  openPostmanImport: () => void
  openWSDLImport: () => void
  openAsyncAPIImport: () => void
}

interface ScriptsAuthoringStateModel {
  authoringState: AuthoringState
  setSubview: (subView: ScriptsAuthoringEntryView) => void
  openLibrary: () => void
  openCreateOptions: () => void
  openCreateOptionsWithNotice: (notice: string) => void
  handleEdit: (
    id: string,
    notice?: string | null,
    retainedDraft?: ScriptDefinition,
    retainedState?: ScriptSaveOptions,
    returnTarget?: AuthoringReturnTarget | null,
    workspace?: 'author' | 'debug',
    tab?: string | null,
  ) => Promise<void>
  setEditingWorkspace: (workspace: 'author' | 'debug') => void
  setEditingTab: (tab: string | null) => void
  handleSavedScript: (script: StoredScript, notice?: string | null, retainedDraft?: ScriptDefinition, retainedState?: ScriptSaveOptions, returnTarget?: AuthoringReturnTarget | null, workspace?: 'debug', retainedNeedsReview?: boolean) => void
  handleDraftEdit: (script: ScriptDefinition, focus?: DraftEditorFocus, returnTarget?: AuthoringReturnTarget | null, options?: { initiallyDirty?: boolean }) => void
  returnToDraftSource: () => void
  startDraft: (factory: () => ScriptDefinition) => void
  createOptionActions: ScriptsCreateOptionActions
}

function normalizeDraftEditorFocus(focus?: DraftEditorFocus | null): DraftEditorFocus | null {
  if (!focus) return null
  const targetAction = focus.targetAction?.trim()
  const targetSection = focus.targetSection === 'runtime' || focus.targetSection === 'parameter-data'
    ? focus.targetSection
    : null
  const targetDataSource = focus.targetDataSource?.trim()
  const targetRuntimeArea = focus.targetRuntimeArea?.trim()
  if (!targetAction && !targetSection && !targetDataSource && !targetRuntimeArea) return null
  return {
    ...(targetAction ? { targetAction } : {}),
    ...(targetSection ? { targetSection } : {}),
    ...(targetDataSource ? { targetDataSource } : {}),
    ...(targetRuntimeArea ? { targetRuntimeArea } : {}),
  }
}

/** Where a draft started from the Script builder goes back to when it closes. */
export const SCRIPT_BUILDER_RETURN_TARGET: AuthoringReturnTarget = { subView: 'create-options', label: 'Back to Script builder' }
/** Where a recording opened in the editor goes back to when it closes. */
export const RECORDING_STUDIO_RETURN_TARGET: AuthoringReturnTarget = {
  subView: 'recorder',
  label: 'Back to recording review',
  description: 'Return to the recording review without losing captured items, secrets, or verification.',
  retainedGuardIds: ['RecordingStudio', 'BrowserRecorderControlPanel', 'DeviceCapturePanel', 'recording-profiles'],
}

// A script saved from a draft the builder or the recorder opened closes back
// there, as the draft would have, through every later save of it too. An
// archive or protocol import review stays mounted across the save, so its
// return must survive the transition from a draft to the saved script's editor.
function savedScriptReturnTarget(previous: AuthoringState, savedScriptId: string): AuthoringReturnTarget | null {
  const sameEditor = previous.subView === 'create' || (previous.subView === 'edit' && previous.editingId === savedScriptId)
  const returnTarget = sameEditor ? previous.draftReturnTarget : null
  const retainedReview = (
    returnTarget?.subView === 'import' ||
    returnTarget?.subView === 'protocol-import' ||
    returnTarget?.subView === 'jmeter-import' ||
    returnTarget?.subView === 'bruno-import' ||
    returnTarget?.subView === 'sample'
  ) && Boolean(returnTarget.retainedGuardIds?.length)
  return returnTarget && (returnTarget.subView === 'create-options' || returnTarget.subView === 'recorder' || retainedReview) ? returnTarget : null
}

function normalizeAuthoringReturnTarget(returnTarget?: AuthoringReturnTarget | null): AuthoringReturnTarget | null {
  const label = returnTarget?.label?.trim()
  if (!returnTarget || !label) return null

  const description = returnTarget.description?.trim()
  const importLauncher = returnTarget.importLauncher?.trim()
  const importMode = returnTarget.importMode?.trim()
  return {
    subView: returnTarget.subView,
    label,
    ...(description ? { description } : {}),
    ...(importLauncher ? { importLauncher } : {}),
    ...(importLauncher && importMode ? { importMode } : {}),
    ...(returnTarget.retainedGuardIds?.length ? { retainedGuardIds: [...returnTarget.retainedGuardIds] } : {}),
  }
}

function importLauncherState(launcher: string, mode?: string | null): Pick<AuthoringState, 'subView' | 'importLauncher' | 'importMode'> {
  const descriptor = scriptImportLauncherDescriptor(launcher, mode)
  return { subView: importSurfaceForLauncher(descriptor.launcher), importLauncher: descriptor.launcher, importMode: descriptor.mode }
}

// Whether two states show the same surface: the same sub-view and, for an
// importer, the same launcher and mode.
function sameAuthoringSurface(a: AuthoringState, b: AuthoringState): boolean {
  return a.subView === b.subView && a.editingId === b.editingId && (a.importLauncher || null) === (b.importLauncher || null) && (a.importMode || null) === (b.importMode || null)
}

// The entry a page-step route opens at: the library, Recording Studio, or
// the builder (also for a draft, which cannot be restored).
function builderEntryMode(mode: ScriptsAuthoringEntryView | undefined, builderStep: UseScriptsAuthoringStateOptions['builderStep']): ScriptsAuthoringEntryView | undefined {
  if (mode !== 'create' || !builderStep) return mode
  return builderStep === 'record' ? 'recorder' : builderStep === 'list' ? 'list' : 'create'
}

function createAuthoringState(mode?: ScriptsAuthoringEntryView, editId?: string, initialImport?: ScriptImportLauncherDescriptor | null, initialWorkspace?: 'author' | 'debug', initialEditTab?: string): AuthoringState {
  const importState = initialImport?.launcher ? importLauncherState(initialImport.launcher, initialImport.mode) : null
  const subView: ScriptsAuthoringSubView = importState?.subView || (mode === 'create' ? 'create-options' : mode) || 'list'
  return {
    subView,
    editingId: editId || null,
    editingScript: null,
    ...(subView === 'edit' && initialWorkspace ? { editingWorkspace: initialWorkspace } : {}),
    ...(subView === 'edit' && initialEditTab ? { editingTab: initialEditTab } : {}),
    draftScript: null,
    draftInitiallyDirty: false,
    draftEditorFocus: null,
    draftReturnTarget: null,
    authoringNotice: null,
    importLauncher: importState?.importLauncher || null,
    importMode: importState?.importMode || null,
    importFiles: null,
  }
}

const CLEAR_DRAFT_AND_IMPORT_STATE = {
  draftScript: null,
  draftInitiallyDirty: false,
  draftEditorFocus: null,
  importLauncher: null,
  importMode: null,
  importFiles: null,
} as const

function editTargetLocation(previous: AuthoringState, id: string, workspace?: 'author' | 'debug', tab?: string | null) {
  const sameTarget = previous.subView === 'edit' && previous.editingId === id
  return {
    editingWorkspace: workspace ?? (sameTarget ? previous.editingWorkspace : undefined),
    editingTab: tab !== undefined ? tab : (sameTarget ? previous.editingTab : null),
  }
}

function retainedEditFields(retainedDraft?: ScriptDefinition, retainedState?: ScriptSaveOptions, needsReview = Boolean(retainedDraft)) {
  return {
    editingRetainedDraft: retainedDraft,
    editingRetainedJsonText: retainedState?.retainedJsonText,
    editingRetainedCreatedSecretNames: retainedState?.retainedCreatedSecretNames,
    editingRetainedNeedsReview: needsReview,
  }
}

export function useScriptsAuthoringState({
  api,
  initialMode,
  initialImport,
  initialEditId,
  initialWorkspace,
  initialEditTab,
  projectId,
  builderStep,
}: UseScriptsAuthoringStateOptions): ScriptsAuthoringStateModel {
  // A builder route opens its step from the first render, and a reset to
  // the route's entry keeps it: the builder or Recording Studio (a draft
  // cannot be restored, so it opens the builder).
  const builderStepRef = useRef(builderStep)
  builderStepRef.current = builderStep
  const initialWorkspaceRef = useRef(initialWorkspace)
  initialWorkspaceRef.current = initialWorkspace
  const initialEditTabRef = useRef(initialEditTab)
  initialEditTabRef.current = initialEditTab
  const [authoringState, setAuthoringState] = useState<AuthoringState>(() => createAuthoringState(builderEntryMode(initialMode, builderStep), initialEditId, initialImport, initialWorkspace, initialEditTab))
  const editRequestGenerationRef = useRef(0)
  const activeEditIdRef = useRef<string | null>(null)
  const invalidateEditRequest = useCallback(() => {
    editRequestGenerationRef.current += 1
    activeEditIdRef.current = null
  }, [])
  // The edit request that opens a saved script, while it is the latest.
  const savedScriptReopenRef = useRef(-1)
  // The state a save is made from, for the save callbacks that cannot read it
  // through a functional update (a reopen by id). Synchronized during render
  // so effects in the same commit read the latest imperative transition.
  const authoringStateRef = useRef(authoringState)
  authoringStateRef.current = authoringState
  useEffect(() => invalidateEditRequest, [invalidateEditRequest])

  const setSubview = useCallback((subView: ScriptsAuthoringEntryView) => {
    invalidateEditRequest()
    setAuthoringState({
      subView,
      editingId: null,
      editingScript: null,
      draftScript: null,
      draftInitiallyDirty: false,
      draftEditorFocus: null,
      draftReturnTarget: null,
      authoringNotice: null,
      importLauncher: null,
      importMode: null,
      importFiles: null,
    })
  }, [invalidateEditRequest])

  const openLibrary = useCallback(() => {
    setSubview('list')
  }, [setSubview])

  const openCreateOptions = useCallback(() => {
    setSubview('create-options')
  }, [setSubview])

  const openImportSurface = useCallback((launcher: string, mode?: string | null, files?: File[] | null) => {
    invalidateEditRequest()
    const next = importLauncherState(launcher, mode)
    setAuthoringState({
      subView: next.subView,
      editingId: null,
      editingScript: null,
      draftScript: null,
      draftInitiallyDirty: false,
      draftEditorFocus: null,
      draftReturnTarget: null,
      authoringNotice: null,
      importLauncher: next.importLauncher,
      importMode: next.importMode,
      importFiles: files && files.length > 0 ? files : null,
    })
  }, [invalidateEditRequest])

  const openImportFiles = useCallback((launcher: string, files: File[], mode?: string | null) => {
    openImportSurface(launcher, mode, files)
  }, [openImportSurface])

  const openRecorder = useCallback(() => {
    setSubview('recorder')
  }, [setSubview])

  const openEnterpriseArchiveImport = useCallback(() => openImportSurface('enterprise_archive'), [openImportSurface])
  const openJMeterImport = useCallback(() => openImportSurface('jmeter'), [openImportSurface])
  const openSampleImport = useCallback(() => openImportSurface('sample', 'standard_api'), [openImportSurface])
  const openJavaHttpImport = useCallback(() => openImportSurface('sample', 'java_http'), [openImportSurface])
  const openDevWebImport = useCallback(() => openImportSurface('devweb'), [openImportSurface])
  const openHARImport = useCallback(() => openImportSurface('traffic_har', 'auto_detect'), [openImportSurface])
  const openSalesforceImport = useCallback(() => openImportSurface('traffic_har', 'auto_detect'), [openImportSurface])
  const openBrowserRecordingImport = useCallback(() => openImportSurface('recorder_export'), [openImportSurface])
  const openOpenAPIImport = useCallback(() => openImportSurface('openapi'), [openImportSurface])
  const openRAMLImport = useCallback(() => openImportSurface('raml'), [openImportSurface])
  const openPostmanImport = useCallback(() => openImportSurface('postman'), [openImportSurface])
  const openWSDLImport = useCallback(() => openImportSurface('wsdl'), [openImportSurface])
  const openAsyncAPIImport = useCallback(() => openImportSurface('asyncapi'), [openImportSurface])

  const openDraftEditor = useCallback((script: ScriptDefinition, focus?: DraftEditorFocus, returnTarget?: AuthoringReturnTarget | null, options?: { initiallyDirty?: boolean }) => {
    invalidateEditRequest()
    setAuthoringState({
      subView: 'create',
      editingId: null,
      editingScript: null,
      draftScript: script,
      draftInitiallyDirty: options?.initiallyDirty === true,
      draftEditorFocus: normalizeDraftEditorFocus(focus),
      draftReturnTarget: normalizeAuthoringReturnTarget(returnTarget),
      authoringNotice: null,
      importLauncher: null,
      importMode: null,
      importFiles: null,
    })
  }, [invalidateEditRequest])

  // A blank editor's draft holds nothing yet, so closing it untouched asks
  // nothing; it and every other builder start return to the builder.
  const startDraft = useCallback((factory: () => ScriptDefinition) => {
    openDraftEditor(factory(), undefined, SCRIPT_BUILDER_RETURN_TARGET)
  }, [openDraftEditor])

  const startApiScript = useCallback(() => {
    startDraft(createApiDraft)
  }, [startDraft])

  const startSoapScript = useCallback(() => {
    startDraft(createSoapDraft)
  }, [startDraft])

  const startJavaHttpScript = useCallback(() => {
    startDraft(createJavaHttpDraft)
  }, [startDraft])

  const startWebSocketScript = useCallback(() => {
    startDraft(createWebSocketDraft)
  }, [startDraft])

  const startGrpcScript = useCallback(() => {
    startDraft(createGrpcDraft)
  }, [startDraft])

  const startDatabaseScript = useCallback(() => {
    startDraft(createDatabaseDraft)
  }, [startDraft])

  const startNetworkScript = useCallback(() => {
    startDraft(createNetworkDraft)
  }, [startDraft])

  const startWebScript = useCallback(() => {
    startDraft(createWebDraft)
  }, [startDraft])

  const startJmsScript = useCallback(() => {
    startDraft(createJmsDraft)
  }, [startDraft])

  const startKafkaScript = useCallback(() => {
    startDraft(createKafkaDraft)
  }, [startDraft])

  // A template or a composed block is content the author chose: closing it
  // unsaved asks first, as for any unsaved draft.
  const startTemplateScript = useCallback((script: ScriptDefinition) => {
    openDraftEditor(script, undefined, SCRIPT_BUILDER_RETURN_TARGET, { initiallyDirty: true })
  }, [openDraftEditor])

  const composeComponentScript = useCallback((component: AuthoringComponent) => {
    openDraftEditor(composeComponentDraft(component), undefined, SCRIPT_BUILDER_RETURN_TARGET, { initiallyDirty: true })
  }, [openDraftEditor])

  // Pairing a recorder changes the composite API object. It must not reset the
  // active authoring surface through the initial-route effect below.
  const getScript = api.getScript
  const getScriptAuthoring = api.getScriptAuthoring
  const setEditingWorkspace = useCallback((workspace: 'author' | 'debug') => {
    setAuthoringState(previous => {
      if (previous.subView !== 'edit' || previous.editingWorkspace === workspace) return previous
      return { ...previous, editingWorkspace: workspace }
    })
  }, [])
  const setEditingTab = useCallback((tab: string | null) => {
    setAuthoringState(previous => {
      if (previous.subView !== 'edit' || (previous.editingTab ?? null) === (tab ?? null)) return previous
      return { ...previous, editingTab: tab ?? null }
    })
  }, [])

  const handleEdit = useCallback(async (id: string, notice?: string | null, retainedDraft?: ScriptDefinition, retainedState?: ScriptSaveOptions, returnTarget?: AuthoringReturnTarget | null, workspace?: 'author' | 'debug', tab?: string | null) => {
    const requestGeneration = ++editRequestGenerationRef.current
    activeEditIdRef.current = id
    const editReturnTarget = normalizeAuthoringReturnTarget(returnTarget)
    const editNotice = notice?.trim() || null
    setAuthoringState(previous => {
      if (previous.subView !== 'edit') return previous
      return {
        subView: 'edit',
        editingId: id,
        editingScript: null,
        ...editTargetLocation(previous, id, workspace, tab),
        ...CLEAR_DRAFT_AND_IMPORT_STATE,
        draftReturnTarget: editReturnTarget,
        authoringNotice: editNotice,
      }
    })
    try {
      const [authoring, res] = await Promise.all([getScriptAuthoring(id, projectId), getScript(id)])
      if (editRequestGenerationRef.current !== requestGeneration) return
      setAuthoringState(previous => {
        const sameTarget = previous.subView === 'edit' && previous.editingId === id
        return {
          subView: 'edit',
          editingId: id,
          editingAuthoring: authoring,
          ...retainedEditFields(retainedDraft, retainedState),
          editingScript: res.script?.archived_at ? { ...authoring.projection.script, archived_at: res.script.archived_at } : authoring.projection.script,
          editingActivity: res.activity,
          editingWorkspace: sameTarget ? (previous.editingWorkspace ?? workspace) : workspace,
          editingTab: sameTarget ? (previous.editingTab ?? tab ?? null) : (tab ?? null),
          ...CLEAR_DRAFT_AND_IMPORT_STATE,
          draftReturnTarget: editReturnTarget,
          authoringNotice: editNotice,
        }
      })
    } catch (error) {
      if (editRequestGenerationRef.current !== requestGeneration) return
      if (!retainedDraft) activeEditIdRef.current = null
      setAuthoringState(previous => ({
        subView: retainedDraft ? 'edit' : 'list',
        editingId: retainedDraft ? id : null,
        editingScript: retainedDraft || null,
        editingAuthoring: null,
        ...retainedEditFields(retainedDraft, retainedState),
        ...(retainedDraft ? editTargetLocation(previous, id, workspace, tab) : { editingWorkspace: undefined, editingTab: null }),
        ...CLEAR_DRAFT_AND_IMPORT_STATE,
        draftReturnTarget: retainedDraft ? editReturnTarget : null,
        authoringNotice: getErrorMessage(error, 'Unable to load script for editing.'),
      }))
    }
  }, [getScript, getScriptAuthoring, projectId])

  // reopenSavedScript loads a saved script that came back without its
  // authoring projection. The editor and its source stay as they are until
  // the saved script opens. The return that follows the save in the same turn
  // (Save changes on the way back) leaves that load standing; a later Back or
  // Close returns to the source as usual and drops the load.
  const reopenSavedScript = useCallback((savedScript: StoredScript, notice?: string | null, retainedDraft?: ScriptDefinition, retainedState?: ScriptSaveOptions, returnTarget?: AuthoringReturnTarget | null, workspace?: 'debug') => {
    void handleEdit(savedScript.id, notice, retainedDraft, retainedState, returnTarget, workspace)
    const generation = editRequestGenerationRef.current
    savedScriptReopenRef.current = generation
    setTimeout(() => {
      if (savedScriptReopenRef.current === generation) savedScriptReopenRef.current = -1
    }, 0)
  }, [handleEdit])

  const handleSavedScript = useCallback((savedScript: StoredScript, notice?: string | null, retainedDraft?: ScriptDefinition, retainedState?: ScriptSaveOptions, returnTarget?: AuthoringReturnTarget | null, workspace?: 'debug', retainedNeedsReview = false) => {
    // The saved script's editor closes where its draft would have; a reopen by
    // id (no projection in the response) keeps that too.
    const reopenReturnTarget = () => returnTarget !== undefined ? returnTarget : savedScriptReturnTarget(authoringStateRef.current, savedScript.id)
    let authoring: ScriptAuthoringBaseline
    try { authoring = baselineFromSavedScript(savedScript, savedScript.project_id) } catch {
      reopenSavedScript(savedScript, notice, retainedDraft, retainedState, reopenReturnTarget(), workspace)
      return
    }
    if (!savedScript.script) {
      reopenSavedScript(savedScript, notice, retainedDraft, retainedState, reopenReturnTarget(), workspace)
      return
    }
    invalidateEditRequest()
    setAuthoringState(previous => ({
      subView: 'edit',
      editingId: savedScript.id,
      editingAuthoring: authoring,
      ...retainedEditFields(retainedDraft, retainedState, Boolean(retainedDraft) && retainedNeedsReview),
      editingScript: authoring.projection.script,
      editingActivity: savedScript.activity,
      ...editTargetLocation(previous, savedScript.id, workspace, workspace !== undefined ? null : undefined),
      ...CLEAR_DRAFT_AND_IMPORT_STATE,
      draftReturnTarget: returnTarget !== undefined ? normalizeAuthoringReturnTarget(returnTarget) : savedScriptReturnTarget(previous, savedScript.id),
      authoringNotice: notice?.trim() || null,
    }))
  }, [invalidateEditRequest, reopenSavedScript])

  const openCreateOptionsWithNotice = useCallback((notice: string) => {
    invalidateEditRequest()
    setAuthoringState({
      ...createAuthoringState('create-options'),
      authoringNotice: notice.trim() || null,
    })
  }, [invalidateEditRequest])

  const returnToDraftSource = useCallback(() => {
    // The save just made is opening the saved script (reopenSavedScript): it
    // wins over the return that follows it.
    if (savedScriptReopenRef.current === editRequestGenerationRef.current) {
      savedScriptReopenRef.current = -1
      return
    }
    invalidateEditRequest()
    setAuthoringState(previous => {
      const returnTarget = previous.draftReturnTarget
      if (!returnTarget) return previous

      return {
        subView: returnTarget.subView,
        editingId: null,
        editingScript: null,
        draftScript: null,
        draftInitiallyDirty: false,
        draftEditorFocus: null,
        draftReturnTarget: null,
        authoringNotice: null,
        // An import surface is returned to with the launcher that opened it.
        importLauncher: returnTarget.importLauncher || null,
        importMode: returnTarget.importLauncher ? returnTarget.importMode || null : null,
        importFiles: null,
      }
    })
  }, [invalidateEditRequest])

  // The route's importer as primitives: callers build the descriptor afresh
  // on each render, and the state is reset only when what it names changes.
  const initialImportLauncher = initialImport?.launcher || null
  const initialImportMode = initialImport?.mode || null
  useEffect(() => {
    if (initialMode === 'edit' && initialEditId && !initialImportLauncher) {
      const alreadyLoadedOrLoading =
        authoringStateRef.current.subView === 'edit' &&
        authoringStateRef.current.editingId === initialEditId &&
        (authoringStateRef.current.editingScript !== null || activeEditIdRef.current === initialEditId)
      if (!alreadyLoadedOrLoading) {
        void handleEdit(initialEditId, undefined, undefined, undefined, undefined, initialWorkspaceRef.current, initialEditTabRef.current)
      }
    } else if (!builderStepRef.current || builderStepRef.current === 'import') {
      // An importer route (or an entry outside the page steps) opens its
      // surface; one already open stays as it is, with the files it holds.
      const next = createAuthoringState(builderEntryMode(initialMode, builderStepRef.current), initialEditId, initialImportLauncher ? { launcher: initialImportLauncher, mode: initialImportMode } : null)
      if (!sameAuthoringSurface(authoringStateRef.current, next)) {
        invalidateEditRequest()
        setAuthoringState(previous => sameAuthoringSurface(previous, next) ? previous : next)
      }
    } else if (activeEditIdRef.current !== null && authoringStateRef.current.subView !== 'edit') {
      invalidateEditRequest()
    }
    // Other page steps (library, builder, recorder, draft) follow their route
    // through the step effect below. Unmount cleanup is registered separately so
    // an echoed initialEditId from an imperative handleEdit does not abort its
    // own in-flight request.
  }, [handleEdit, initialEditId, initialImportLauncher, initialImportMode, initialMode, invalidateEditRequest])

  const prevSyncedWorkspaceRef = useRef(initialWorkspace)
  const prevSyncedEditTabRef = useRef(initialEditTab)
  useEffect(() => {
    const workspaceChanged = prevSyncedWorkspaceRef.current !== initialWorkspace
    const tabChanged = prevSyncedEditTabRef.current !== initialEditTab
    prevSyncedWorkspaceRef.current = initialWorkspace
    prevSyncedEditTabRef.current = initialEditTab
    if (initialMode !== 'edit' || !initialEditId || initialImportLauncher) return
    if (authoringStateRef.current.subView !== 'edit' || authoringStateRef.current.editingId !== initialEditId) return
    if (workspaceChanged) {
      setEditingWorkspace(initialWorkspace || 'author')
    }
    if (tabChanged) {
      setEditingTab(initialEditTab ?? null)
    }
  }, [initialEditId, initialEditTab, initialImportLauncher, initialMode, initialWorkspace, setEditingTab, setEditingWorkspace])

  // The route's builder step, applied when it changes; the page's own moves
  // reach the route already matching, and leave the state as it is.
  useEffect(() => {
    // An importer route is opened by the effect above, from its launcher.
    if (!builderStep || builderStep === 'import') return
    const wanted: ScriptsAuthoringSubView = builderStep === 'record' ? 'recorder' : builderStep === 'draft' ? 'create' : builderStep === 'list' ? 'list' : 'create-options'
    if (authoringStateRef.current.subView === wanted) return
    invalidateEditRequest()
    setAuthoringState(previous => {
      if (previous.subView === wanted) return previous
      return createAuthoringState(builderEntryMode('create', builderStep))
    })
  }, [builderStep, invalidateEditRequest])

  return {
    authoringState,
    setSubview,
    openLibrary,
    openCreateOptions,
    openCreateOptionsWithNotice,
    handleEdit,
    setEditingWorkspace,
    setEditingTab,
    handleSavedScript,
    handleDraftEdit: openDraftEditor,
    returnToDraftSource,
    startDraft,
    createOptionActions: {
      startApiScript,
      startSoapScript,
      startJavaHttpScript,
      startWebSocketScript,
      startGrpcScript,
      startDatabaseScript,
      startNetworkScript,
      startWebScript,
      startJmsScript,
      startKafkaScript,
      startTemplateScript,
      composeComponentScript,
      openRecorder,
      openImportSurface,
      openImportFiles,
      openEnterpriseArchiveImport,
      openJMeterImport,
      openSampleImport,
      openJavaHttpImport,
      openDevWebImport,
      openHARImport,
      openSalesforceImport,
      openBrowserRecordingImport,
      openOpenAPIImport,
      openRAMLImport,
      openPostmanImport,
      openWSDLImport,
      openAsyncAPIImport,
    },
  }
}
