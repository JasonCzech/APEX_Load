import type { ScriptApprovalQueued, ScriptAuthoringBaseline, ScriptSaveOptions } from '../types/storedContent'
import ObjectHistory from './ObjectHistory'
import type { ObjectActivitySummary } from '../types/objectActivity'
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { type ScriptDefinition } from '../types/scripts'
import { Project, type StoredScript } from '../types'
import { type ImportKind } from './ProtocolAssetImport'
import { RECORDING_STUDIO_RETURN_TARGET, type AuthoringReturnTarget, type DraftEditorFocus, type ImportedSaveResult, type ScriptsAuthoringSubView } from './useScriptsAuthoringState'
import type { ScriptsRecordMethod } from '../appRouting'
import LazyLoadBoundary from './LazyLoadBoundary'
import { ENTERPRISE_ARCHIVE_REVIEW_GUARD_ID } from './enterpriseArchiveReviewOutcome'
import ImportDestinationFolder from './ImportDestinationFolder'
import { ImportDestinationContext, ImportDestinationLabelContext, ImportFolderSuggestionContext } from './importDestinationContext'
import { useNavigationGuard, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import LoadingState from './ux/LoadingState'
import {
  createImportReviewRailStore,
  ImportCoverageContext,
  ImportReviewedHelpContext,
  ImportReviewRailHostContext,
  ImportReviewRailStoreContext,
  type ImportCoverageData,
  type ImportReviewedHelpState,
  type ImportReviewRailHostInfo,
  type ImportReviewRailStore,
  useImportRightRailState,
} from './importRightRailState'
import { isOpenCollectionFileName, isSupportedNativeImportFileName } from '../nativeImportRouting'
import { importJunkReason } from '../utils/importJunkFiles'

const ScriptEditor = lazy(() => import('./ScriptEditor'))
const EnterpriseArchiveImport = lazy(() => import('./EnterpriseArchiveImport'))
const BrunoImport = lazy(() => import('./BrunoImport'))
const JMeterImport = lazy(() => import('./JMeterImport'))
const RecordingStudio = lazy(() => import('./RecordingStudio'))
const SampleScriptImport = lazy(() => import('./SampleScriptImport'))
const ProtocolAssetImport = lazy(() => import('./ProtocolAssetImport'))
const OracleEBusinessReviewImport = lazy(() => import('./OracleEBusinessReviewImport'))
const YAMLImportChooser = lazy(() => import('./YAMLImportChooser'))
const ImportRightRail = lazy(() => import('./ImportRightRail'))

export interface ScriptsAuthoringSurfaceProps {
  subView: ScriptsAuthoringSubView
  importLauncher?: string | null
  importMode?: string | null
  draftScript: ScriptDefinition | null
  draftInitiallyDirty: boolean
  draftEditorFocus: DraftEditorFocus | null
  draftReturnTarget: AuthoringReturnTarget | null
  authoringNotice: string | null
  importFiles?: File[] | null
  editingId: string | null
  editingAuthoring?: ScriptAuthoringBaseline | null
  editingRetainedDraft?: ScriptDefinition | null
  editingRetainedNeedsReview?: boolean
  editingRetainedJsonText?: string
  editingRetainedCreatedSecretNames?: string[]
  editingScript: ScriptDefinition | null
  editingActivity?: ObjectActivitySummary
  editingWorkspace?: 'author' | 'debug'
  initialEditTab?: string
  /** Opening focus for the saved script's data tab; draft and import editors use their own. */
  initialFocusedDataSourceName?: string
  initialFocusedParameterName?: string
  /** Numbers each focus request, so the same link followed again applies again. */
  initialFocusRequest?: number
  onEditWorkspaceChange?: (workspace: 'author' | 'debug') => void
  onEditTabChange?: (tab: string | null) => void
  secretStatusRevision?: number
  projectId?: string
  // folderId is the destination folder for scripts saved from the authoring
  // surface. The server binds it on create and re-validates it when a review
  // session is approved; omitting it saves to project root.
  folderId?: string | null
  activeProject?: Project | null
  /** The project's library, used to warn when a name repeats within its folder. */
  libraryScripts?: Array<Pick<StoredScript, 'id' | 'name' | 'folder_id'>>
  onSaved: (script: StoredScript, options?: ScriptSaveOptions) => void
  onOpenLibrary: () => void
  onOpenCreateOptions: () => void
  onReturnToScenario?: () => void
  onImported: (result: ImportedSaveResult) => void
  onEditDraft: (script: ScriptDefinition, focus?: DraftEditorFocus, returnTarget?: AuthoringReturnTarget | null, options?: { initiallyDirty?: boolean }) => void
  /** Transfers already-dropped files from EnterpriseArchiveImport to another importer without re-picking. */
  onHandoffFilesToImporter?: (launcher: string, files: File[], mode?: string | null) => void
  canManageScripts?: boolean
  /** Recording Studio's method and session, when the page holds them (to route them). */
  recordMethod?: ScriptsRecordMethod
  onRecordMethodChange?: (method: ScriptsRecordMethod, choice: { byUser: boolean }) => void
  recordSession?: string | null
  onRecordSessionChange?: (sessionId: string | null) => void
  onReturnToDraftSource: () => void
}

/** Keeps dirty-draft navigation guarded while the lazy editor chunk loads next to a retained review surface. */
function EditorLoadingDraftGuard({ name }: { name: string }) {
  const guard = useMemo<NavigationGuard>(() => ({
    id: 'scripts-loading-draft',
    label: name || 'New script',
    isDirty: () => true,
    save: () => false,
    discard: () => {},
    canSave: false,
  }), [name])
  useNavigationGuard(guard, true)
  return null
}

function createOptionsSurface(
  content: ReactNode,
  hidden: boolean,
  destination: ReactNode,
  destinationOperationBusy = false,
  suggestFolderName: ((name: string) => void) | null = null,
  rightRail: ReactNode = null,
  rightRailCollapsed = false,
  publishReviewedHelp: ((state: ImportReviewedHelpState) => void) | null = null,
  destinationLabel = '',
  publishCoverage: ((coverage: ImportCoverageData | null) => void) | null = null,
  reviewRailStore: ImportReviewRailStore | null = null,
  railHostInfo?: ImportReviewRailHostInfo,
) {
  const hasRail = Boolean(rightRail)
  const showRail = hasRail && !hidden
  const effectiveHostInfo: ImportReviewRailHostInfo = railHostInfo ?? {
    hosted: hasRail,
    railCollapsed: rightRailCollapsed,
    reviewPanelVisible: hasRail && !rightRailCollapsed,
    openRailReview: () => {},
    destinationLabel,
  }
  const innerFieldset = (
    <fieldset
      className={hasRail ? 'import-operation-gate scripts-import-main' : 'import-operation-gate'}
      disabled={destinationOperationBusy}
      aria-label="Script import controls"
      aria-busy={destinationOperationBusy}
    >
      {/* The importer's review shows the destination in the right rail (or inline when standalone). */}
      <ImportReviewRailStoreContext.Provider value={reviewRailStore}>
        <ImportReviewRailHostContext.Provider value={effectiveHostInfo}>
          <ImportCoverageContext.Provider value={publishCoverage}>
            <ImportReviewedHelpContext.Provider value={publishReviewedHelp}>
              <ImportDestinationContext.Provider value={destination}>
                <ImportDestinationLabelContext.Provider value={destination ? destinationLabel : ''}>
                  <ImportFolderSuggestionContext.Provider value={suggestFolderName}>
                    {content}
                  </ImportFolderSuggestionContext.Provider>
                </ImportDestinationLabelContext.Provider>
              </ImportDestinationContext.Provider>
            </ImportReviewedHelpContext.Provider>
          </ImportCoverageContext.Provider>
        </ImportReviewRailHostContext.Provider>
      </ImportReviewRailStoreContext.Provider>
    </fieldset>
  )
  // Keep the parent tree stable when toggling hidden so retained importers
  // stay mounted across create/edit round-trips while unmounting the rail.
  return (
    <div className="page" hidden={hidden}>
      {hasRail ? (
        <div className={showRail ? `scripts-import-layout${rightRailCollapsed ? ' right-rail-collapsed' : ''}` : undefined}>
          {innerFieldset}
          {showRail && <LazyLoadBoundary title="The import companion panel could not be loaded."><Suspense fallback={null}>{rightRail}</Suspense></LazyLoadBoundary>}
        </div>
      ) : innerFieldset}
    </div>
  )
}

function preferredExtensionsForLauncher(launcher?: string | null): readonly string[] | null {
  switch (launcher) {
    case 'sample':
      return ['.http', '.curl', '.sh', '.har', '.json', '.txt']
    case 'jmeter':
      return ['.jmx', '.xml', '.zip', '.usz']
    case 'raml':
      return ['.raml', '.zip', '.yaml', '.yml']
    case 'wsdl':
      return ['.wsdl', '.xml', '.zip']
    case 'yaml_chooser':
      return ['.openapi.yaml', '.openapi.yml', '.openapi.json', '.yaml', '.yml', '.json', '.bru', '.zip', '.tar.gz', '.tgz', '.tar']
    case 'openapi':
      return ['.openapi.json', '.openapi.yaml', '.openapi.yml', '.json', '.yaml', '.yml']
    case 'asyncapi':
      return ['.asyncapi.json', '.asyncapi.yaml', '.asyncapi.yml', '.json', '.yaml', '.yml']
    case 'postman':
      return ['.postman_collection.json', '.json', '.postman_environment.json']
    case 'devweb':
      return ['.js', '.zip']
    case 'k6':
      return ['.js', '.ts']
    case 'cloudtest':
      return ['.xml', '.zip']
    case 'eventhubs_capture':
      return ['.avro']
    case 'broker_config':
      return ['.mqsc', '.properties', '.txt']
    case 'recorder_export':
      return ['.json', '.js', '.ts']
    default:
      return null
  }
}

function pickSupportedImportFiles(launcher: string | null | undefined, files?: File[] | null): File[] {
  if (!files || files.length === 0) return []
  let supported = files.filter(file => {
    if (!file || importJunkReason(file.webkitRelativePath || file.name)) return false
    return isSupportedNativeImportFileName(file.name) || isOpenCollectionFileName(file)
  })
  if (launcher === 'traffic_har') {
    supported = supported.filter(file => {
      const lower = file.name.toLowerCase()
      return lower.endsWith('.har') || lower.endsWith('.zip') || lower.endsWith('.json')
    })
  } else if (launcher === 'sample') {
    supported = supported.filter(file => {
      const lower = file.name.toLowerCase()
      return ['.http', '.curl', '.sh', '.har', '.json', '.txt'].some(ext => lower.endsWith(ext))
    })
  }
  if (supported.length <= 1) return supported
  const preferred = preferredExtensionsForLauncher(launcher)
  if (!preferred) return supported
  const score = (file: File) => {
    const lower = file.name.toLowerCase()
    const idx = preferred.findIndex(ext => lower.endsWith(ext))
    return idx === -1 ? preferred.length : idx
  }
  return [...supported].sort((a, b) => score(a) - score(b))
}

function protocolKindForLauncher(launcher?: string | null): ImportKind {
  switch (launcher) {
    case 'devweb':
      return 'devweb'
    case 'recorder_export':
      return 'recorder-export'
    case 'openapi':
      return 'openapi'
    case 'raml':
      return 'raml'
    case 'postman':
      return 'postman'
    case 'wsdl':
      return 'wsdl'
    case 'asyncapi':
      return 'asyncapi'
    case 'k6':
      return 'k6'
    case 'cloudtest':
      return 'cloudtest'
    case 'eventhubs_capture':
      return 'eventhubs-capture'
    case 'broker_config':
      return 'broker-config'
    case 'traffic_har':
    default:
      return 'har'
  }
}

function ScriptsAuthoringContent({
  subView,
  importLauncher,
  importMode,
  draftScript,
  draftEditorFocus,
  draftReturnTarget,
  authoringNotice,
  importFiles,
  editingId,
  editingScript,
  editingAuthoring,
  editingRetainedDraft,
  editingRetainedNeedsReview,
  editingRetainedJsonText,
  editingRetainedCreatedSecretNames,
  editingActivity,
  editingWorkspace,
  initialEditTab,
  initialFocusedDataSourceName,
  initialFocusedParameterName,
  initialFocusRequest,
  onEditWorkspaceChange,
  onEditTabChange,
  secretStatusRevision = 0,
  draftInitiallyDirty,
  projectId,
  folderId,
  libraryScripts = [],
  activeProject,
  onSaved,
  onOpenLibrary,
  onOpenCreateOptions,
  onReturnToScenario,
  onImported,
  onEditDraft,
  onHandoffFilesToImporter,
  canManageScripts = true,
  onReturnToDraftSource,
  recordMethod,
  onRecordMethodChange,
  recordSession,
  onRecordSessionChange,
}: ScriptsAuthoringSurfaceProps) {
  // Nothing supplies the folderId prop today: ScriptsAuthoringShell, the only
  // caller does not pass one, and the current authoring surface has no folder
  // hierarchy selector. Every import
  // and recorder surface already accepted a destination folder, so the plumbing
  // existed while silently always resolving to the project root. This state, fed
  // by the control below, is what makes that plumbing do anything. The prop is
  // kept as the initial value so a caller can seed it later.
  const [destinationFolderId, setDestinationFolderId] = useState(folderId ?? '')
  const [destinationFolderLabel, setDestinationFolderLabel] = useState('')
  const [importOperationBusy, setImportOperationBusy] = useState(false)
  const [destinationOperationBusy, setDestinationOperationBusy] = useState(false)
  // The source name the importer of this view offers for a new destination
  // folder; a view without one (the recorder) offers none.
  const [folderSuggestion, setFolderSuggestion] = useState({ view: '', name: '' })
  const setSuggestedFolderName = useCallback((name: string) => setFolderSuggestion({ view: subView, name }), [subView])
  const suggestedFolderName = folderSuggestion.view === subView ? folderSuggestion.name : ''
  useEffect(() => {
    setDestinationFolderId(folderId ?? '')
    setDestinationFolderLabel('')
  }, [folderId, projectId])
  const destinationFolderControl = (
    <ImportDestinationFolder
      projectId={projectId}
      value={destinationFolderId}
      onChange={setDestinationFolderId}
      disabled={importOperationBusy}
      onOperationBusyChange={setDestinationOperationBusy}
      suggestedName={suggestedFolderName}
      onSelectedLabelChange={setDestinationFolderLabel}
    />
  )
  const railDestinationFolderControl = useMemo(() => (
    <ImportDestinationFolder
      variant="rail"
      projectId={projectId}
      value={destinationFolderId}
      onChange={setDestinationFolderId}
      disabled={importOperationBusy}
      onOperationBusyChange={setDestinationOperationBusy}
      suggestedName={suggestedFolderName}
      onSelectedLabelChange={setDestinationFolderLabel}
    />
  ), [
    destinationFolderId,
    importOperationBusy,
    projectId,
    setDestinationFolderId,
    setDestinationFolderLabel,
    setDestinationOperationBusy,
    suggestedFolderName,
  ])
  // Empty string is "project root"; the save APIs expect null rather than "".
  const destinationFolderValue = destinationFolderId || null
  // An edited script's folder comes from the library list; when it is not
  // listed the folder is unknown, so no namesake is reported rather than a wrong one.
  const editedEntry = subView === 'edit' ? libraryScripts.find(script => script.id === editingId) : undefined
  const nameFolder = subView === 'edit' ? editedEntry?.folder_id ?? null : destinationFolderValue
  const takenScriptNames = subView === 'edit' && !editedEntry
    ? []
    : libraryScripts.filter(script => script.id !== editingId && (script.folder_id || null) === (nameFolder || null)).map(script => script.name)
  const { collapsed: railCollapsed, toggleCollapsed: toggleRailCollapsed, activeTab: railTab, selectTab: selectRailTab, openRailReview } = useImportRightRailState()
  const [reviewedHelp, setReviewedHelp] = useState<ImportReviewedHelpState>({ script: null, surface: 'imported-metadata' })
  const publishReviewedHelp = useCallback((next: ImportReviewedHelpState) => {
    setReviewedHelp(prev => (prev.script === next.script && prev.surface === next.surface ? prev : next))
  }, [])
  const [importCoverage, setImportCoverage] = useState<ImportCoverageData | null>(null)
  const reviewRailStore = useMemo(() => createImportReviewRailStore(), [])
  const retainedOrActiveImportSubView = (subView === 'create' || subView === 'edit') && draftReturnTarget
    ? draftReturnTarget.subView
    : subView
  useEffect(() => {
    reviewRailStore.reset()
  }, [projectId, retainedOrActiveImportSubView, reviewRailStore])
  const railHostInfo = useMemo<ImportReviewRailHostInfo>(() => ({
    hosted: true,
    railCollapsed,
    reviewPanelVisible: !railCollapsed && railTab === 'review',
    openRailReview,
    destinationLabel: destinationFolderLabel,
  }), [destinationFolderLabel, openRailReview, railCollapsed, railTab])
  const [yamlSelection, setYamlSelection] = useState<{
    files: File[] | null | undefined
    choice: 'bruno' | 'openapi' | null
  }>(() => ({ files: importFiles, choice: null }))
  const handleYamlChoiceChange = useCallback((choice: 'bruno' | 'openapi' | null) => {
    setYamlSelection({ files: importFiles, choice })
  }, [importFiles])
  const renderImportRail = (sourceKey: string) => (
    <ImportRightRail
      sourceKey={sourceKey}
      collapsed={railCollapsed}
      onToggleCollapsed={toggleRailCollapsed}
      activeTab={railTab}
      onSelectTab={selectRailTab}
      reviewedScript={reviewedHelp.script}
      reviewedSurface={reviewedHelp.surface}
      coverage={importCoverage}
      reviewRailStore={reviewRailStore}
    />
  )
  const renderCreateOptionsSurface = (content: ReactNode, hidden = false, rightRailSourceKey: string | null = null) =>
    createOptionsSurface(
      content,
      hidden,
      rightRailSourceKey ? railDestinationFolderControl : destinationFolderControl,
      destinationOperationBusy,
      setSuggestedFolderName,
      rightRailSourceKey ? renderImportRail(rightRailSourceKey) : null,
      railCollapsed,
      publishReviewedHelp,
      destinationFolderLabel,
      setImportCoverage,
      rightRailSourceKey ? reviewRailStore : null,
      rightRailSourceKey ? railHostInfo : undefined,
    )
  const enterpriseArchiveEditReturnTarget: AuthoringReturnTarget = {
    subView: 'import',
    importLauncher: 'enterprise_archive',
    label: 'Back to converted script',
    description: 'Return to the converted enterprise script archive review without losing the current import results.',
    retainedGuardIds: [ENTERPRISE_ARCHIVE_REVIEW_GUARD_ID],
  }
  // The archive review's record of a draft it opened in the editor.
  const archiveDraftSavedRef = useRef<((saved: StoredScript) => void) | null>(null)
  const archiveDraftQueuedRef = useRef<((approval: ScriptApprovalQueued) => boolean) | null>(null)
  const openEnterpriseArchiveDraftInEditor = (script: ScriptDefinition, focus?: DraftEditorFocus, onDraftSaved?: (saved: StoredScript) => void, onDraftQueued?: (approval: ScriptApprovalQueued) => boolean) => {
    archiveDraftQueuedRef.current = onDraftQueued || null
    archiveDraftSavedRef.current = onDraftSaved || null
    onEditDraft(script, focus, enterpriseArchiveEditReturnTarget)
  }
  // A converted draft saved from the editor goes back to the archive review,
  // which counts it as saved and moves on to the next draft. A request to set
  // up the script's secrets is kept: the library's secrets dialog opens when
  // the user is back in the library, as for any new script. Edits made while
  // the save was in flight open the saved script instead, as any other save
  // does, and so does an editor that goes on (an app file still uploads); the
  // review still counts the draft as saved.
  const saveArchiveDraft = (saved: StoredScript, options?: ScriptSaveOptions) => {
    const recordSave = archiveDraftSavedRef.current
    archiveDraftSavedRef.current = null
    archiveDraftQueuedRef.current = null
    recordSave?.(saved)
    if (!recordSave || options?.laterEdits || options?.keepAuthoringOpen) {
      onSaved(saved, options)
      return
    }
    onReturnToDraftSource()
    onSaved(saved, { returnedToSource: true, ...(options?.configureSecrets ? { configureSecrets: true } : {}) })
  }
  const queueArchiveDraft = (approval: ScriptApprovalQueued, options: { laterEdits: boolean }) => {
    const accepted = archiveDraftQueuedRef.current?.(approval) === true
    // Refresh the session list without changing the active editor or its draft.
    onImported({ scripts: [], stayInImportReview: true })
    if (!accepted || options.laterEdits) return
    archiveDraftSavedRef.current = null
    archiveDraftQueuedRef.current = null
    onReturnToDraftSource()
  }
  const renderEnterpriseArchiveImportSurface = (hidden = false) => createOptionsSurface(
    <EnterpriseArchiveImport initialFiles={importFiles || undefined} projectId={projectId} folderId={destinationFolderValue} onImported={onImported} onEdit={openEnterpriseArchiveDraftInEditor} onHandoffFilesToImporter={onHandoffFilesToImporter} onClose={onOpenCreateOptions} onOperationBusyChange={setImportOperationBusy} />,
    hidden,
    railDestinationFolderControl,
    destinationOperationBusy,
    setSuggestedFolderName,
    renderImportRail('enterprise_archive'),
    railCollapsed,
    publishReviewedHelp,
    destinationFolderLabel,
    setImportCoverage,
    reviewRailStore,
    railHostInfo,
  )
  const effectiveProtocolLauncher = importLauncher ?? (draftReturnTarget?.subView === 'protocol-import' ? draftReturnTarget.importLauncher ?? null : null)
  const effectiveProtocolMode = importLauncher ? importMode : (draftReturnTarget?.subView === 'protocol-import' ? draftReturnTarget.importMode ?? null : importMode)
  const hasNewYamlImportFiles = Boolean(importFiles && importFiles.length > 0 && yamlSelection.files !== importFiles)
  const effectiveYamlChoice = effectiveProtocolLauncher === 'yaml_chooser' && !hasNewYamlImportFiles
    ? yamlSelection.choice
    : null
  const isYamlBrunoReturn = effectiveProtocolLauncher === 'yaml_chooser' && effectiveYamlChoice === 'bruno'
  const protocolImportEditReturnTarget: AuthoringReturnTarget = {
    subView: 'protocol-import',
    importLauncher: effectiveProtocolLauncher,
    importMode: effectiveProtocolMode,
    label: isYamlBrunoReturn ? 'Back to Bruno import' : 'Back to import review',
    description: isYamlBrunoReturn
      ? 'Return to the Bruno collection import review without losing the current collection state.'
      : 'Return to the import review without losing the current converted draft or correlation findings.',
    retainedGuardIds: isYamlBrunoReturn ? ['bruno-import'] : ['ProtocolAssetImport'],
  }
  // The protocol review's record of the draft it opened in the editor. The
  // review stays mounted behind the editor, so a save made there must reach it
  // or Back would show the saved draft as unsaved, with Save offered again.
  const protocolDraftSavedRef = useRef<((saved: StoredScript) => void) | null>(null)
  const openProtocolImportDraftInEditor = (script: ScriptDefinition, focus?: DraftEditorFocus, onDraftSaved?: (saved: StoredScript) => void) => {
    protocolDraftSavedRef.current = onDraftSaved || null
    onEditDraft(script, focus, protocolImportEditReturnTarget)
  }
  const saveProtocolDraft = (saved: StoredScript, options?: ScriptSaveOptions) => {
    const recordSave = protocolDraftSavedRef.current
    protocolDraftSavedRef.current = null
    recordSave?.(saved)
    onSaved(saved, options)
  }
  useEffect(() => {
    if (effectiveProtocolLauncher !== 'yaml_chooser') {
      setYamlSelection(previous => (
        previous.choice === null && previous.files === null
          ? previous
          : { files: null, choice: null }
      ))
      return
    }
    if (yamlSelection.files === importFiles) return
    if (importFiles && importFiles.length > 0) {
      setYamlSelection({ files: importFiles, choice: null })
      return
    }
    setYamlSelection(previous => ({ files: importFiles, choice: previous.choice }))
  }, [effectiveProtocolLauncher, importFiles, yamlSelection.files])
  const protocolRightRailKey = effectiveProtocolLauncher === 'yaml_chooser'
    ? (effectiveYamlChoice === 'bruno' ? 'bruno' : effectiveYamlChoice === 'openapi' ? 'openapi' : 'yaml')
    : (effectiveProtocolLauncher || 'traffic_har')
  const protocolFiles = useMemo(
    () => pickSupportedImportFiles(effectiveProtocolLauncher, importFiles),
    [effectiveProtocolLauncher, importFiles],
  )
  const yamlChooserFiles = useMemo(() => pickSupportedImportFiles('yaml_chooser', importFiles), [importFiles])
  const renderProtocolImportSurface = (hidden = false) => {
    if (effectiveProtocolLauncher === 'yaml_chooser') {
      return renderCreateOptionsSurface(
        <YAMLImportChooser
          key={`${effectiveProtocolLauncher}:${effectiveProtocolMode || ''}`}
          initialFiles={yamlChooserFiles.length > 0 ? yamlChooserFiles : undefined}
          projectId={projectId}
          folderId={destinationFolderValue}
          onFolderChange={setDestinationFolderId}
          onImported={onImported}
          onEdit={openProtocolImportDraftInEditor}
          onClose={onOpenCreateOptions}
          onOperationBusyChange={setImportOperationBusy}
          onChoiceChange={handleYamlChoiceChange}
        />,
        hidden,
        protocolRightRailKey,
      )
    }
    return createOptionsSurface(
      <ProtocolAssetImport
        key={`${effectiveProtocolLauncher}:${effectiveProtocolMode || ''}`}
        kind={protocolKindForLauncher(effectiveProtocolLauncher)}
        initialFile={protocolFiles[0] || null}
        initialComparisonFile={protocolFiles[1] || null}
        initialMode={effectiveProtocolMode}
        projectId={projectId}
        folderId={destinationFolderValue}
        onImported={onImported}
        onEdit={openProtocolImportDraftInEditor}
        onClose={onOpenCreateOptions}
        onOperationBusyChange={setImportOperationBusy}
      />,
      hidden,
      railDestinationFolderControl,
      destinationOperationBusy,
      setSuggestedFolderName,
      renderImportRail(protocolRightRailKey),
      railCollapsed,
      publishReviewedHelp,
      destinationFolderLabel,
      setImportCoverage,
      reviewRailStore,
      railHostInfo,
    )
  }
  const jmeterImportEditReturnTarget: AuthoringReturnTarget = {
    subView: 'jmeter-import',
    importLauncher: 'jmeter',
    label: 'Back to JMeter import',
    description: 'Return to the JMeter import review without losing the current converted draft.',
    retainedGuardIds: ['JMeterImport'],
  }
  const jmeterDraftSavedRef = useRef<((saved: StoredScript) => void) | null>(null)
  const registerJMeterDraftSave = useCallback((handler: ((saved: StoredScript) => void) | null) => {
    jmeterDraftSavedRef.current = handler
  }, [])
  const openJMeterDraftInEditor = (script: ScriptDefinition) => {
    onEditDraft(script, undefined, jmeterImportEditReturnTarget)
  }
  const saveJMeterDraft = (saved: StoredScript, options?: ScriptSaveOptions) => {
    jmeterDraftSavedRef.current?.(saved)
    onSaved(saved, options)
  }
  const jmeterFiles = useMemo(() => pickSupportedImportFiles('jmeter', importFiles), [importFiles])
  const renderJMeterImportSurface = (hidden = false) => renderCreateOptionsSurface(
    <JMeterImport
      initialFile={jmeterFiles[0] || null}
      projectId={projectId}
      folderId={destinationFolderValue}
      onImported={onImported}
      onEdit={openJMeterDraftInEditor}
      onRegisterDraftSave={registerJMeterDraftSave}
      onClose={onOpenCreateOptions}
      onOperationBusyChange={setImportOperationBusy}
    />,
    hidden,
    'jmeter',
  )
  const effectiveSampleLauncher = importLauncher ?? (draftReturnTarget?.subView === 'sample' ? draftReturnTarget.importLauncher ?? 'sample' : null)
  const effectiveSampleMode = importLauncher ? importMode : (draftReturnTarget?.subView === 'sample' ? draftReturnTarget.importMode ?? null : importMode)
  const sampleImportEditReturnTarget: AuthoringReturnTarget = {
    subView: 'sample',
    importLauncher: effectiveSampleLauncher || 'sample',
    importMode: effectiveSampleMode,
    label: 'Back to sample import',
    description: 'Return to the sample import review without losing the current converted draft.',
    retainedGuardIds: ['SampleScriptImport'],
  }
  const sampleDraftSavedRef = useRef<((saved: StoredScript) => void) | null>(null)
  const registerSampleDraftSave = useCallback((handler: ((saved: StoredScript) => void) | null) => {
    sampleDraftSavedRef.current = handler
  }, [])
  const openSampleDraftInEditor = (script: ScriptDefinition) => {
    onEditDraft(script, undefined, sampleImportEditReturnTarget)
  }
  const saveSampleDraft = (saved: StoredScript, options?: ScriptSaveOptions) => {
    sampleDraftSavedRef.current?.(saved)
    onSaved(saved, options)
  }
  const sampleFiles = useMemo(() => pickSupportedImportFiles('sample', importFiles), [importFiles])
  const renderSampleImportSurface = (hidden = false) => renderCreateOptionsSurface(
    <SampleScriptImport
      key={`${effectiveSampleLauncher}:${effectiveSampleMode || ''}`}
      initialFiles={sampleFiles.length > 0 ? sampleFiles : undefined}
      preset={effectiveSampleMode === 'java_http' ? 'java-http' : 'default'}
      projectId={projectId}
      folderId={destinationFolderValue}
      onImported={onImported}
      onEdit={openSampleDraftInEditor}
      onRegisterDraftSave={registerSampleDraftSave}
      onClose={onOpenCreateOptions}
      onOperationBusyChange={setImportOperationBusy}
    />,
    hidden,
    'sample',
  )
  const effectiveBrunoLauncher = importLauncher ?? (draftReturnTarget?.subView === 'bruno-import' ? draftReturnTarget.importLauncher ?? 'bruno' : 'bruno')
  const effectiveBrunoMode = importLauncher ? importMode : (draftReturnTarget?.subView === 'bruno-import' ? draftReturnTarget.importMode ?? null : importMode)
  const brunoImportEditReturnTarget: AuthoringReturnTarget = {
    subView: 'bruno-import',
    importLauncher: effectiveBrunoLauncher,
    importMode: effectiveBrunoMode,
    label: 'Back to Bruno import',
    description: 'Return to the Bruno collection import review without losing the current collection state.',
    retainedGuardIds: ['bruno-import'],
  }
  const openBrunoDraftInEditor = (script: ScriptDefinition, focus?: DraftEditorFocus) => {
    onEditDraft(script, focus, brunoImportEditReturnTarget)
  }
  const renderBrunoImportSurface = (hidden = false) => createOptionsSurface(
    <BrunoImport
      key={`${effectiveBrunoLauncher}:${effectiveBrunoMode || ''}`}
      initialFiles={importFiles || undefined}
      initialOutputMode={effectiveBrunoMode === 'native_requests' ? 'native_requests' : null}
      projectId={projectId}
      folderId={destinationFolderValue}
      onFolderChange={setDestinationFolderId}
      onImported={onImported}
      onEdit={openBrunoDraftInEditor}
      onClose={onOpenCreateOptions}
      onOperationBusyChange={setImportOperationBusy}
    />,
    hidden,
    null,
    destinationOperationBusy,
    setSuggestedFolderName,
    renderImportRail('bruno'),
    railCollapsed,
    publishReviewedHelp,
    destinationFolderLabel,
    setImportCoverage,
    reviewRailStore,
    railHostInfo,
  )
  const renderRecorderSurface = (hidden = false) => createOptionsSurface(
    // A recording opened in the editor, saved or not, closes back to the
    // studio; one not in the library yet asks before it is discarded.
    <RecordingStudio
      hidden={hidden}
      destinationControl={destinationFolderControl}
      activeProject={activeProject}
      folderId={destinationFolderValue}
      onImported={result => onImported({ ...result, returnTarget: RECORDING_STUDIO_RETURN_TARGET })}
      onEdit={script => onEditDraft(script, undefined, RECORDING_STUDIO_RETURN_TARGET, { initiallyDirty: true })}
      onClose={onOpenCreateOptions}
      onOperationBusyChange={setImportOperationBusy}
      method={recordMethod}
      onMethodChange={onRecordMethodChange}
      sessionId={recordSession}
      onSessionChange={onRecordSessionChange}
    />,
    hidden,
    null,
    destinationOperationBusy,
  )
  const renderEditorWithSuspense = (editorNode: ReactNode) => (
    <LazyLoadBoundary title="Authoring tools could not be loaded.">
      <Suspense
        fallback={(
          <div className="page">
            {subView === 'create' && draftInitiallyDirty && <EditorLoadingDraftGuard name={draftScript?.name || ''} />}
            <LoadingState what="authoring tools" />
          </div>
        )}
      >
        {editorNode}
      </Suspense>
    </LazyLoadBoundary>
  )
  // When a detour has no sibling draft source to close back to, omitting onClose
  // prevents a duplicate Close action alongside Return to scenario builder; any
  // draftReturnTarget (including Script builder create-options) keeps Close.
  const editorCloseHandler = draftReturnTarget ? onReturnToDraftSource : (onReturnToScenario ? undefined : onOpenLibrary)
  const closeCreateEditor = editorCloseHandler

  switch (subView) {
    case 'create':
      if (draftReturnTarget?.subView === 'import') {
        return (
          <div className="scripts-authoring-stack">
            {renderEnterpriseArchiveImportSurface(true)}
            {renderEditorWithSuspense(
              <div className="page">
                {authoringNotice && <div className="settings-notice">{authoringNotice}</div>}
                <ScriptEditor returnTarget={{ label: draftReturnTarget.label, description: draftReturnTarget.description, retainedGuardIds: draftReturnTarget.retainedGuardIds, onReturn: onReturnToDraftSource }} onReturnToScenario={onReturnToScenario} initialScript={draftScript} initiallyDirty={draftInitiallyDirty} initialFocusedActionName={draftEditorFocus?.targetAction || null} initialFocusedSection={draftEditorFocus?.targetSection || null} initialFocusedDataSourceName={draftEditorFocus?.targetDataSource || null} initialFocusedRuntimeArea={draftEditorFocus?.targetRuntimeArea || null} projectId={projectId} folderId={destinationFolderValue} takenScriptNames={takenScriptNames} onSave={saveArchiveDraft} onApprovalQueued={queueArchiveDraft} onClose={closeCreateEditor} />
              </div>,
            )}
          </div>
        )
      }
      if (draftReturnTarget?.subView === 'protocol-import') {
        return (
          <div className="scripts-authoring-stack">
            {renderProtocolImportSurface(true)}
            {renderEditorWithSuspense(
              <div className="page">
                {authoringNotice && <div className="settings-notice">{authoringNotice}</div>}
                <ScriptEditor returnTarget={{ label: draftReturnTarget.label, description: draftReturnTarget.description, retainedGuardIds: draftReturnTarget.retainedGuardIds, onReturn: onReturnToDraftSource }} onReturnToScenario={onReturnToScenario} initialScript={draftScript} initiallyDirty={draftInitiallyDirty} initialFocusedActionName={draftEditorFocus?.targetAction || null} initialFocusedSection={draftEditorFocus?.targetSection || null} initialFocusedDataSourceName={draftEditorFocus?.targetDataSource || null} initialFocusedRuntimeArea={draftEditorFocus?.targetRuntimeArea || null} projectId={projectId} folderId={destinationFolderValue} takenScriptNames={takenScriptNames} onSave={saveProtocolDraft} onClose={closeCreateEditor} />
              </div>,
            )}
          </div>
        )
      }
      if (draftReturnTarget?.subView === 'recorder') {
        return (
          <div className="scripts-authoring-stack">
            {renderRecorderSurface(true)}
            {renderEditorWithSuspense(
              <div className="page">
                {authoringNotice && <div className="settings-notice">{authoringNotice}</div>}
                <ScriptEditor returnTarget={{ label: draftReturnTarget.label, description: draftReturnTarget.description, retainedGuardIds: draftReturnTarget.retainedGuardIds, onReturn: onReturnToDraftSource }} onReturnToScenario={onReturnToScenario} initialScript={draftScript} initiallyDirty={draftInitiallyDirty} initialFocusedActionName={draftEditorFocus?.targetAction || null} initialFocusedSection={draftEditorFocus?.targetSection || null} initialFocusedDataSourceName={draftEditorFocus?.targetDataSource || null} initialFocusedRuntimeArea={draftEditorFocus?.targetRuntimeArea || null} projectId={projectId} folderId={destinationFolderValue} takenScriptNames={takenScriptNames} onSave={onSaved} onClose={closeCreateEditor} />
              </div>,
            )}
          </div>
        )
      }
      if (draftReturnTarget?.subView === 'jmeter-import') {
        return (
          <div className="scripts-authoring-stack">
            {renderJMeterImportSurface(true)}
            {renderEditorWithSuspense(
              <div className="page">
                {authoringNotice && <div className="settings-notice">{authoringNotice}</div>}
                <ScriptEditor returnTarget={{ label: draftReturnTarget.label, description: draftReturnTarget.description, retainedGuardIds: draftReturnTarget.retainedGuardIds, onReturn: onReturnToDraftSource }} onReturnToScenario={onReturnToScenario} initialScript={draftScript} initiallyDirty={draftInitiallyDirty} initialFocusedActionName={draftEditorFocus?.targetAction || null} initialFocusedSection={draftEditorFocus?.targetSection || null} initialFocusedDataSourceName={draftEditorFocus?.targetDataSource || null} initialFocusedRuntimeArea={draftEditorFocus?.targetRuntimeArea || null} projectId={projectId} folderId={destinationFolderValue} takenScriptNames={takenScriptNames} onSave={saveJMeterDraft} onClose={closeCreateEditor} />
              </div>,
            )}
          </div>
        )
      }
      if (draftReturnTarget?.subView === 'sample') {
        return (
          <div className="scripts-authoring-stack">
            {renderSampleImportSurface(true)}
            {renderEditorWithSuspense(
              <div className="page">
                {authoringNotice && <div className="settings-notice">{authoringNotice}</div>}
                <ScriptEditor returnTarget={{ label: draftReturnTarget.label, description: draftReturnTarget.description, retainedGuardIds: draftReturnTarget.retainedGuardIds, onReturn: onReturnToDraftSource }} onReturnToScenario={onReturnToScenario} initialScript={draftScript} initiallyDirty={draftInitiallyDirty} initialFocusedActionName={draftEditorFocus?.targetAction || null} initialFocusedSection={draftEditorFocus?.targetSection || null} initialFocusedDataSourceName={draftEditorFocus?.targetDataSource || null} initialFocusedRuntimeArea={draftEditorFocus?.targetRuntimeArea || null} projectId={projectId} folderId={destinationFolderValue} takenScriptNames={takenScriptNames} onSave={saveSampleDraft} onClose={closeCreateEditor} />
              </div>,
            )}
          </div>
        )
      }
      if (draftReturnTarget?.subView === 'bruno-import') {
        return (
          <div className="scripts-authoring-stack">
            {renderBrunoImportSurface(true)}
            {renderEditorWithSuspense(
              <div className="page">
                {authoringNotice && <div className="settings-notice">{authoringNotice}</div>}
                <ScriptEditor returnTarget={{ label: draftReturnTarget.label, description: draftReturnTarget.description, retainedGuardIds: draftReturnTarget.retainedGuardIds, onReturn: onReturnToDraftSource }} onReturnToScenario={onReturnToScenario} initialScript={draftScript} initiallyDirty={draftInitiallyDirty} initialFocusedActionName={draftEditorFocus?.targetAction || null} initialFocusedSection={draftEditorFocus?.targetSection || null} initialFocusedDataSourceName={draftEditorFocus?.targetDataSource || null} initialFocusedRuntimeArea={draftEditorFocus?.targetRuntimeArea || null} projectId={projectId} folderId={destinationFolderValue} takenScriptNames={takenScriptNames} onSave={onSaved} onClose={closeCreateEditor} />
              </div>,
            )}
          </div>
        )
      }
      return <div className="page">{authoringNotice && <div className="settings-notice">{authoringNotice}</div>}<ScriptEditor onReturnToScenario={onReturnToScenario} initialScript={draftScript} initiallyDirty={draftInitiallyDirty} initialFocusedActionName={draftEditorFocus?.targetAction || null} initialFocusedSection={draftEditorFocus?.targetSection || null} initialFocusedDataSourceName={draftEditorFocus?.targetDataSource || null} initialFocusedRuntimeArea={draftEditorFocus?.targetRuntimeArea || null} projectId={projectId} folderId={destinationFolderValue} takenScriptNames={takenScriptNames} onSave={onSaved} onClose={closeCreateEditor} /></div>
    case 'edit': {
      // History opens from the editor's More menu; an archived script has no editor, so it keeps the panel.
      const retainsImportSurface = draftReturnTarget?.subView === 'import'
        || draftReturnTarget?.subView === 'protocol-import'
        || draftReturnTarget?.subView === 'jmeter-import'
        || draftReturnTarget?.subView === 'sample'
        || draftReturnTarget?.subView === 'bruno-import'
        || draftReturnTarget?.subView === 'recorder'
      const editor = <div className="page">{editingId && editingScript?.archived_at && <ObjectHistory key={editingId} projectId={projectId} resourceType="script" resourceId={editingId} activity={editingActivity} />}{editingScript?.archived_at ? <section aria-label="Archived script"><h2>{editingScript.name} — Archived</h2><p>Restore this script from the library before editing or executing it.</p>{!onReturnToScenario && <button className="btn btn-secondary" onClick={onOpenLibrary}>Back to library</button>}<pre className="object-archive-content">{JSON.stringify(editingScript, null, 2)}</pre></section> : <>{authoringNotice && <div className="settings-notice">{authoringNotice}</div>}<ScriptEditor returnTarget={retainsImportSurface && draftReturnTarget ? { label: draftReturnTarget.label, description: draftReturnTarget.description, retainedGuardIds: draftReturnTarget.retainedGuardIds, onReturn: onReturnToDraftSource } : undefined} onReturnToScenario={onReturnToScenario} scriptId={editingId} initialScript={editingScript} initialAuthoring={editingAuthoring} initialRetainedDraft={editingRetainedDraft} initialRetainedNeedsReview={editingRetainedNeedsReview} initialRetainedJsonText={editingRetainedJsonText} initialRetainedCreatedSecretNames={editingRetainedCreatedSecretNames} projectId={projectId} folderId={destinationFolderValue} takenScriptNames={takenScriptNames} onSave={onSaved} onClose={editorCloseHandler} activity={editingActivity} initialWorkspace={editingWorkspace} initialCenterTab={initialEditTab} initialFocusedDataSourceName={initialFocusedDataSourceName || null} initialFocusedParameterName={initialFocusedParameterName || null} initialFocusRequest={initialFocusRequest} onWorkspaceChange={onEditWorkspaceChange} onCenterTabChange={onEditTabChange} secretStatusRevision={secretStatusRevision} canEditSavedDebugRuns={canManageScripts} /></>}</div>
      if (draftReturnTarget?.subView === 'import') {
        return <div className="scripts-authoring-stack">{renderEnterpriseArchiveImportSurface(true)}{renderEditorWithSuspense(editor)}</div>
      }
      if (draftReturnTarget?.subView === 'protocol-import') {
        return <div className="scripts-authoring-stack">{renderProtocolImportSurface(true)}{renderEditorWithSuspense(editor)}</div>
      }
      if (draftReturnTarget?.subView === 'recorder') {
        return <div className="scripts-authoring-stack">{renderRecorderSurface(true)}{renderEditorWithSuspense(editor)}</div>
      }
      if (draftReturnTarget?.subView === 'jmeter-import') {
        return <div className="scripts-authoring-stack">{renderJMeterImportSurface(true)}{renderEditorWithSuspense(editor)}</div>
      }
      if (draftReturnTarget?.subView === 'sample') {
        return <div className="scripts-authoring-stack">{renderSampleImportSurface(true)}{renderEditorWithSuspense(editor)}</div>
      }
      if (draftReturnTarget?.subView === 'bruno-import') {
        return <div className="scripts-authoring-stack">{renderBrunoImportSurface(true)}{renderEditorWithSuspense(editor)}</div>
      }
      return editor
    }
    case 'import':
      return (
        <div className="scripts-authoring-stack">
          {renderEnterpriseArchiveImportSurface(false)}
        </div>
      )
    case 'jmeter-import':
      return (
        <div className="scripts-authoring-stack">
          {renderJMeterImportSurface(false)}
        </div>
      )
    case 'bruno-import':
      return (
        <div className="scripts-authoring-stack">
          {renderBrunoImportSurface(false)}
        </div>
      )
    case 'recorder':
      return (
        <div className="scripts-authoring-stack">
          {renderRecorderSurface(false)}
        </div>
      )
    case 'sample':
      return (
        <div className="scripts-authoring-stack">
          {renderSampleImportSurface(false)}
        </div>
      )
    case 'protocol-import':
      return (
        <div className="scripts-authoring-stack">
          {renderProtocolImportSurface(false)}
        </div>
      )
    case 'oracle-review':
      return createOptionsSurface(
        <OracleEBusinessReviewImport projectId={projectId} onClose={onOpenCreateOptions} onOperationBusyChange={setImportOperationBusy} />,
        false,
        null,
        false,
        null,
        renderImportRail('oracle_ebusiness_review'),
        railCollapsed,
        publishReviewedHelp,
        '',
        setImportCoverage,
        reviewRailStore,
        railHostInfo,
      )
    default:
      return null
  }
}

export default function ScriptsAuthoringSurface(props: ScriptsAuthoringSurfaceProps) {
  return (
    <LazyLoadBoundary title="Authoring tools could not be loaded.">
      <ScriptsAuthoringContent {...props} />
    </LazyLoadBoundary>
  )
}
