import { isLiveTableDataset } from './liveTableDatasetLabels'
import type { DebugSummaryTabRequest } from './DebugCompletionSummary'
import DebugReadOnlyBanner from './DebugReadOnlyBanner'
import { useAdminSupport } from '../hooks/AdminSupportContext'
import type { DataGridPaste } from './ux/DataRowGrid'
import {
  addInlineDataRow,
  applyInlineDataCellEdits,
  blankInactiveColumnCells,
  effectiveColumnRowCounts,
  hasHeaderRow,
  isDelimitedDataSource,
  pasteInlineDataCells,
  reconcileDatasetPropertyEdit,
  removeInlineDataRow,
  withInlineDataRows,
} from './inlineDataCodec'
import { replayFrameForEvent, type ReplaySourceFrame } from './waterfall/replaySourceFrame'
import { appliedReplayExtractions } from './replayExtractionValues'
import { captureDebugTransactionDefinitions } from './debugTransactionModel'
import { useDebugCompletionSummary } from './debugCompletionModel'
import type { ScriptDebugSavedRunHeader } from '../types/replay'
import {
  buildSavedRunClientContext,
  CONCURRENCY_SAVE_DISCLOSURE,
  DRAFT_SAVE_DISABLED_REASON,
  EXPIRED_SAVE_DISABLED_REASON,
  formatConcurrencyTrimmedEvidenceNotice,
  formatSavedRunDefaultName,
  hasOpenModalDialog,
  isFocusOrphanedOrInactivePanel,
  reconstructSavedDebugRun,
  SINGLE_USER_SAVE_DISCLOSURE,
  type ReconstructedSavedDebugRun,
} from './savedDebugRunModel'
import { downloadBrowserReplayHAR } from '../hooks/api/useBrowserHARApi'
import { downloadBlob } from '../utils/fileUtils'
import { liveTableSandboxError, parseLiveTableSandboxSeeds } from './liveTableSandboxModel'
import { nativeJavaScriptTemplate } from './nativeServicesModel'
import { activeProxyOnlySecretRefs, scriptSecretReferenceSummaries, withoutInactiveProxySecretNames } from './scriptSecretReferenceModel'
import { canonicalSecretName, proxyCredentialBlockerText } from './proxyCredentialSecrets'
import type { ScriptApprovalQueued, ScriptAuthoringBaseline, ScriptSaveOptions } from '../types/storedContent'
import { baselineFromSavedScript, reapplyScriptDraft, scriptSaveFailedOnServer, scriptSaveNeedsReconciliation } from '../utils/scriptAuthoringRevision'
import ScriptRevisionConflict from './ScriptRevisionConflict'
import TooltipButton from './ux/TooltipButton'
import { EditorPaneResizer } from './EditorWorkbenchRail'
import { isSavedBlock } from './savedBlocks'
import type { SharedAssetsSection } from './sharedAssetsNavigation'
import ScriptOutlineTree, { OutlineMeasureCard, TransactionMarkerSlaCard, type OutlineMultiSelect } from './ScriptOutlineTree'
import { buildOutlineModel, outlineGroupKeyAfterEdit, outlineNodeRows, renameTransactionMarker, splitMeasureName, type OutlineMeasure } from './scriptOutlineModel'
import ContextMenu, { type ContextMenuItem } from './ux/ContextMenu'
import TransactionNameDialog from './TransactionNameDialog'
import TransactionRemoveDialog from './TransactionRemoveDialog'
import { defaultTransactionName, defaultWrapTransactionName, groupHasMarkers, groupSpan, nestedNameConflict, openTransactionConflictAtInsert, propagateTransactionSlaOnEdit, remapLocationKey, removeTopLevelRows, removeTransaction, renameTransactionWithNotice, resolveWrapTarget, scriptTransactionNames, transactionChildSummary, wrapInTransaction, type LocationRemap, type RemoveSubTransactionsMode, type StepLocation, type TransactionTiming, type WrapTarget } from './outlineTransactionEdits'
import {
  clearScriptTransactionSlaEntry,
  getScriptTransactionSlaEntry,
  resolveEffectiveScriptTransactionSla,
  setScriptTransactionSlaEntry,
  type TransactionSlaDialogDraft,
} from './scriptTransactionSlaModel'
import { NO_RESPONSE_ACTION_TYPES, HTTP_RUNTIME_ACTION_TYPES, appiumTapFormContext, liveTableFormContext } from './catalogActionFormModel'
import { buildReferenceScope, type InsertionPoint, type LinkedColumns } from './referenceScopeModel'
import { useSecretCatalog } from './useSecretCatalog'
import { useAppiumAppUpload } from './useAppiumAppUpload'
import { ReferenceFieldContext, type FieldPath, type ReferenceFieldContextValue } from './referenceFieldContext'
import type { InsertSharedData } from './AuthorInsertDialog'
import { ScriptDataAliasDetail } from './ScriptDataUsagePanel'
import { earlierVariables, scriptActionNames, scriptDataUsage, takenVariableNames, withUniqueResultPrefixes, type DataAliasStep } from './scriptDataUsageModel'
import { buildDataWorkspaceNav, forEachSourceOptions, resolveDataWorkspaceSelection, sharedDataUsage, type DataWorkspaceSection } from './dataWorkspaceModel'
import { ForEachSourceContext } from './forEachSourceContext'
import { datasetPoolMoveBlocker } from './datasetPoolMoveModel'
import { useDataPoolManageAccessState } from './useCanManageDataPools'
import { savedScriptDataSources } from './scriptPoolSessionLedger'
import { useScriptPoolSessionLedger } from './useScriptPoolSessionLedger'
import { datasetReplacedHandler } from './datasetReplacedState'
import { isLinkedDataset } from './linkedDatasetModel'
import { nextLinkedDataPoolRefresh, useScriptReplayDataPools } from './useLinkedDataPool'
import { useScriptDataPoolLinking } from './useScriptDataPoolLinking'
import LinkAliasToDataPool from './LinkAliasToDataPool'
import LinkDataPoolDialogMount from './LinkDataPoolDialogMount'
import LinkLiveTableDialogMount from './LinkLiveTableDialogMount'
import { checkFamily, lastStepEvent, replayEventStepKey, replayEventStepPath, replayResolver, type ChecksReplay } from './actionChecksModel'
import CorrelationReviewDialog from './CorrelationReviewDialog'
import { applyValueCorrelation, laterUses, stepLayoutKey, suggestValueName, updateStep, type ValueUse } from './responseSelectionModel'
import { boundaryExpression } from './extractorMatch'
import type { StepPosition } from './referenceScopeModel'
import type { ResponseActions } from './ScriptReplayDebuggerView'
import { extractorUpdateBlocker } from './requestResponseInspectorModel'
import { templateStepNames, type TemplateSpot } from './sharedDataTemplates'
import { useDeferredScriptInspectorFocus } from './useDeferredScriptInspectorFocus'
import { startPointerDrag } from './pointerDrag'
import { actionBreadcrumb, asyncCallbackStepCountProblem, dedupeAuthorIssues, humanActionType, insertAuthorAction, insertInsideSlotsForAction, isConcurrentHTTPSequenceSlot, isHTTPSequenceSlot, remapInsertedBreakpoints, validateActionSubtreeForInsertSlot, changedDocumentLines, type InsertPosition } from './authorExperience'
import { captureScript, type DebugRunRecord } from './debuggerExperience'
import { RuntimeCompanionRailContext } from './runtime-settings/RuntimeCompanionRailContext'
import {
  concurrencyDebugProtocolUnsupportedReason,
  highestConcurrencyEventCursor,
  highestConcurrencyLogCursor,
  isConcurrencySession,
  mergeConcurrencyCursorEvents,
  mergeConcurrencyCursorLogs,
} from './debugConcurrencyModel'
import { withMappingReviewState } from './sourceMappingReviewState'
import { persistScriptAuthoringDraft } from './scriptAuthoringWorkflow'
import { AuthoringCreateNeedsNewIntent, forgetAuthoringCreateIntent, type AuthoringCreateIntent } from './authoringCreateIntent'
import { debugContinuesAfterFailure, debugRunIdError, parameterUsageLabel, sessionVariablesError } from './scriptSidebarModel'
import { DatasetChangeReview, type DatasetChange } from './DatasetChangeReview'
import { parameterUsages, removeScriptDataSource, removeScriptParameter, renameScriptParameter, renameDatasetColumn, validateDatasetReplacement } from './parameterIntegrity'
import TabList from './ux/TabList'
import DialogLayer from './ux/DialogLayer'
import { SuppressWorkspaceFieldHelpContext } from './ux/fieldHelpContext'
import PanelToggle from "./ux/PanelToggle"
import { dashboardZoom } from './ux/floatingPlacement'
import { Suspense, lazy, memo, useCallback, useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState, type KeyboardEvent as ReactKeyboardEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { useApi } from '../hooks/useApi'
import type { AIAgentDebugContextInput, AIAgentPageContext } from '../hooks/api/useAIAgentApi'
import { ApiError, request } from '../hooks/apiClient'
import { formatSessionHostLostMessage, isSessionHostLostError } from '../utils/sessionErrors'
import type { BrowserToHTTPPreviewResponse, ScriptRepairResponse } from '../hooks/api/useScriptApi'
import { useKeyboardShortcuts } from '../hooks/KeyboardShortcutProvider'
import { useHasTopbarContributionProvider, useTopbarContribution, type TopbarAction, type TopbarContribution } from '../hooks/TopbarContributionProvider'
import TopbarActionButton from './TopbarActionButton'
import { dialogBackdropProps } from './dialogBackdropProps'
import { useModalDialog } from '../hooks/useModalDialog'
import { useWebSocket } from '../hooks/useWebSocket'
import { useResyncingWebSocket } from '../hooks/useResyncingWebSocket'
import { useVirtualizer, type VirtualItem } from '@tanstack/react-virtual'
import { ensureDslActionCatalog } from './dslActionCatalog'
import {
  BrowserReplayEvent,
  BrowserReplayReport,
  type BrowserReplaySessionResponse,
  ScriptDebugBreakpoint,
  ScriptDebugAction,
  ScriptDebugSession,
  type ScriptDebugStepMode,
  type AuthoringComponent,
  StoredScript,
  WSMessage,
} from '../types'
import {
  type ScriptActionDefinition,
  type ScriptAssertionDefinition,
  type ScriptDefinition,
  type ScriptExtractorDefinition,
  type ScriptDataSource,
  type ScriptParameterDefinition,
  type ScriptValidationResponse,
  type ReplayPreflight,
  type SourceReviewMapping,
} from '../types/scripts'
import {
  normalizeActionFieldTarget,
  resolveConfigPathWithMapParent,
  type DslCursorContext,
} from './dslCursorContext'
import { runtimeConfigField, runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'
import IssueDetailsDialog, { type IssueDetail } from './IssueDetailsDialog'
import ObjectHistoryDialog from './ObjectHistoryDialog'
import type { ObjectActivitySummary } from '../types/objectActivity'
import {
  addCorrelationExtractorIfMissing,
  applyCorrelationRepairToAction,
  correlationEditableActionsKey,
  correlationRepairRequiresStructuralBodyReview,
  currentCorrelationEditableActionsKey,
  resolveCorrelationExtractorAndRepair,
  type CorrelationApplyResult,
  type CorrelationExtractorRepair,
} from './scriptCorrelationRepair'
import type { Parameterization } from '../types/scriptImports'
import type { ScriptRecordingStatus } from '../hooks/api/useScriptApi'
import type { ProjectSecretStatus, ScriptSecretStatus } from '../types/secrets'
import PageViewToggle from './PageViewToggle'
import ReplayPreflightCard from './ReplayPreflightCard'
import ScriptSecretBindingsDialog from './ScriptSecretBindingsDialog'
import { actionTemplateVariableNames, buildLocalReplayPreflight, missingBoundValuesText, reconcileReplayPreflightSecretStatus, replayPreflightStatusLabel, replayReviewGateIssues, splitMissingBoundValues, templateVariableNames, withRefusedReviewGates } from './replayPreflightUtils'
import { draftImportFindings } from './importReviewIssues'
import { blockedStepBadgeTitle, dependencyCodeValue, headerIssueText, openingEditorFocus, parseReviewGateIssue, replayReadinessIssues, replayRefusalSummary, type ProtectedBodySource, type ReadinessFacts } from './replayReadinessIssues'
import { coveredByAuthoring, isPromotionOnlyValidationIssue, promotionFoldCoveredByGate, promotionReviewText, replayBlockers, replayGateAction, replayStartBlockedReason, replayStartGate, storedGateProblemCount, type ReplayStartGate } from './replayStartGate'
import { secretBindingDisplayNames, secretDisplayName } from './secretBindingUtils'
import {
  applyMigrationAssistantSuggestion,
  applyAuthoringComponentToScript,
  applyScriptRepairSuggestion,
  buildMigrationAssistantSuggestions,
  buildProtocolStarterTemplates,
  buildScriptRepairSuggestions,
  collectAuthoringIssues,
  collectIncrementalAuthoringIssues,
  groupIssuesByPhaseAction,
  isUnstableSelector,
  scriptBaseURLError,
  summarizeDataSources,
  summarizeParameters,
  type MigrationAssistantSuggestion,
  type ScriptRepairSuggestion,
} from './scriptAuthoringAssist'
import { buildDslDocument, lineRangeForTargetPath, type DslDocument } from './dslJsonPointers'
import { loadObjectRefSuggestions } from './scriptObjectRefCatalog'
import { summarizeActionContext } from './scriptActionContext'
import {
  defaultAssertionForProtocol,
  defaultExtractorForProtocol,
  sanitizeDownloadName,
} from './scriptEditorHelpers'
import {
  emptyActionForProtocol,
  EMPTY_DATA_SOURCE,
  EMPTY_PARAMETER,
  EMPTY_SCRIPT,
  buildReplayStartPayload,
  buildReplayVariableDiffs,
  cloneDataSource,
  createReplaySessionId,
  dedupeHeaders,
  downloadTextFile,
  ensureUniqueParameterName,
  findJsonStringOccurrences,
  formatJsonPathKey,
  fillEmptyHeaders,
  getErrorIssues,
  getErrorMessage,
  getErrorWarnings,
  isDefiniteReplayStartRejection,
  isLikelyParameterValue,
  mergeReplayVariables,
  normalizeHeaders,
  parseReplayStartRefusal,
  parseReplayVariablesText,
  parseInlineData,
  sanitizeVarName,
  type ReplayStartRefusal,
} from './scriptEditorUtils'
import {
  ACTION_LIST_TAB_ID,
  CENTER_TABS_STORAGE_PREFIX,
  SCRIPT_JSON_TAB_ID,
  buildScriptPhaseActionRows,
  buildDebugRailRenderRows,
  debugRailItemMatchesFocus,
  debugRailItemTakesBreakpoint,
  resolveDebugRunToTarget,
  type DebugRailRenderRow,
  debugSequenceKey,
  debugStepPathKey,
  filterScriptPhaseActionRows,
  duplicateActionInList,
  duplicateActionInListWithReport,
  actionTransactionName,
  actionTransactionMarker,
  computeTransactionBands,
  codePathForDebugRow,
  formatDebugPhaseLabel,
  normalizeCenterWorkbenchTabId,
  readCenterTabsState,
  scriptActionsForPhase,
  shortcutBreakpointTarget,
  type CenterTabsState,
  type CenterWorkbenchTabId,
  type ScriptActionPhase,
  type ScriptPhaseActionRow,
} from './scriptEditorWorkbench'
import { actionRequestCount, actionExtractorCount, isControlAction, isSourceFunctionAction, isReviewGatedJavaScriptAction, actionExecutionBlockers, actionRequiresReview, actionSelectorFallbackCount, actionTypeSummary, actionRowLabel, headerListToCompatibilityMap, setActionContentTypeHeader } from './scriptActionHelpers'
import { ActionEditor, ValidationEvidencePanel } from './ScriptEditorActionEditor'
import { setHTTPActionVersion } from './httpActionVersionModel'
import type { HTTP3UpgradeScope } from './HTTPVersionReplayEvidence'
import type {
  ScriptDebugConcurrencyOptions,
  ScriptDebugConcurrencyProgress,
} from '../types/replay'
import { isBuiltinParameterType, applyParameterTypeDefaults } from './scriptParameterFormat'
import { canonicalParameterType, getCachedDslParameterCatalog, parameterReadsDataset, parameterTypeMeta, pruneParameterForType } from './dslParameterCatalog'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'
import {
  cloneScriptForHistory,
  continuesEditBurst,
  createScriptEditorDispatchers,
  createScriptEditorState,
  scriptEditorReducer,
  scriptsEqual,
  selectScriptEditorAsyncOperations,
  selectScriptEditorDocument,
  selectScriptEditorImportReview,
  selectScriptEditorNavigation,
  selectScriptEditorParametersData,
  selectScriptEditorReplayDebug,
  type ActionEditorParameterDraft,
  type CandidateOccurrence,
  type EditCoalesceEntry,
  type ParameterCandidate,
  type ScriptEditorEvent,
} from './scriptEditorState'
import {
  authorFocusFromKey,
  authorFocusKey,
  codePathForAuthorFocus,
  findCandidateLiteralRangeInJson,
  findParameterReferencesInJson,
  formatParameterCandidateOccurrence,
  formatScriptJson,
  formatScriptJsonCached,
  formatScriptJsonOnce,
  jsonPathForActionStepPath,
  normalizeOccurrenceIndex,
  parameterReferenceLines,
  parseScriptJsonDraft,
  phaseActionsForScript,
  clearUnexportedHarBodyBlockerOnAction,
  remapBreakpointsAfterNestedRemoval,
  removeNestedAction,
  resolveAuthorJsonScope,
  resolveAuthorJsonScopeByKey,
  resolveNestedAction,
  stepPathForJsonSubPath,
  updateNestedAction,
  SCRIPT_JSON_DEFAULT_COMPANION_TAB,
  type AuthorCodeFocus,
  type AuthorJsonScope,
  type ScriptJsonSidebarTab,
} from './scriptEditorJsonModel'
import type { ScriptJsonAssistSource } from './ScriptJsonAuthoringView'
import {
  useJsonParameterMenu,
  useScriptJsonDraftController,
  useScriptJsonNavigationController,
} from './useScriptJsonAuthoringController'
import { useScriptAuthoringSession, type ResolvedScriptDraft } from './useScriptAuthoringSession'
import { describeValidationContextChanges, draftFingerprint, scriptSaveAvailability, validationContextKey } from './scriptAuthoringSession'
import { CatalogFieldDraftContext, useCatalogFieldDrafts } from './catalogFieldDrafts'
import { AuraEnvelopeDraftContext, scriptStepLayout, useAuraEnvelopeDrafts, type AuraEnvelopeDraftSnapshot } from './AuraEnvelopeEditorDrafts'
import {
  buildBrowserHTTPConversionReview,
  replayEvidenceIndex,
  mergeReplayEvent,
  debugBreakpointKey,
  debugParameterInputSource,
  formatDebugLeafSuffix,
  humanizeStepSegment,
  normalizeDebugPhase,
  withSequenceRequestBreakpoints,
  replayNetworkEntriesForConversion,
  safeParseReplayVariables,
  upsertReplayActivity,
  hasRunToBreakpointTarget,
} from './scriptEditorReplayModel'
import { useScriptReplayDebuggerController } from './useScriptReplayDebuggerController'
import { replaySessionFailureMessage } from './browserRuntimeWarning'
import { omitUnavailableReplayReport, omitUnavailableReplaySession, replayVariablesForInspection, runtimeEvidenceUnavailable } from './runtimeVariableEvidence'
import { EMPTY_DEBUG_RUNTIME, admitDebugRuntimeSession, admitDebugRuntimeDelta, beginDebugRuntime, canonicalRuntimeRevision, invalidateDebugRuntime, currentRuntimeLookup, runtimeRequestIsCurrent, runtimeCommandIsAcknowledged, type DebugRuntimeAdmission, type DebugRuntimeCommand, type DebugRuntimeRequest, type RuntimeInspectionMode } from './debugRuntimeState'
import { debugRunTarget } from './debugRunConfigurationModel'
import { draftSessionRequestBody, resetSessionOverride, sessionOverridePaths, setSessionOverride, storedSessionRequestBody, storedSessionSendsScriptBody } from './debugSessionOverrides'
import {
  applyValidationRuntimeSettingsMetadata,
  findActionIndexByName,
  findDataSourceIndexByName,
  findFirstParameterIndexByDataSource,
  hasImportedRuntimeArchive,
  type Web2ObjectDescriptorRow,
  type Web2SelectorCandidate,
} from './scriptEditorImportModel'
import { useScriptImportReviewController } from './useScriptImportReviewController'
import type { AssistantChangeLogItem } from './ScriptImportReviewView'
import type {
  CreateParameterRequest,
  JsonParameterOccurrenceReviewState,
  ParameterDetailTab,
} from './ScriptEditorParameterFeatures'
import type { ParameterTableSwitchCommit } from './ScriptEditorParameterDataDialog'
import {
  ParameterDataCellDraftProvider,
  type DatasetRawDraft,
  type ParameterDataCellDraftChange,
} from './ScriptEditorParameterDataSources'
import {
  autoParamsSourceName,
  buildMergedParameterSourceScript,
  hasUnreviewedRawDraft,
  pruneDatasetRawDrafts,
  rawDraftKey,
  resolveBuiltinParameterRequest,
  summarizeParameterSourceMerge,
} from './scriptEditorParameterDataModel'
import { useEditorDialogRef } from './useEditorDialogRef'
import { useRuntimeSettingsCompanionState, type AuthorCompanionMode } from './useRuntimeSettingsCompanionState'
import { RuntimeSettingsCompanionHeader } from './RuntimeSettingsCompanionHeader'
import { ScriptJsonCompanionHeader } from './ScriptJsonCompanionHeader'
import { useScriptCompanionAgentSession } from './useScriptCompanionAgentSession'
import type { ContextualHelpSurface } from './ScriptContextualHelpPanel'
import { withScriptFieldValue } from './scriptFieldPath'
import LazyLoadBoundary from './LazyLoadBoundary'
import LoadingState from './ux/LoadingState'
import type { HTTPRuntimeActionType } from './HttpRequestDefaultsEditor'
import {
  GROUPED_TRANSACTION_TAG_DISABLED_REASON,
  isUntouchedProtocolSeed,
  readImportedRuntimeFiles,
  readImportedRuntimeSettingDispositions,
  summarizeImportedRuntimeDispositions,
  transitionScriptProtocol,
} from './scriptEditorRuntimeSettingsModel'
import { getCanonicalGroupForSection, getCanonicalRuntimeGroup, getRuntimeFieldLocation } from './runtime-settings/canonicalRuntimeTaxonomy'
import { focusRuntimeSettingControl } from './runtime-settings/focusRuntimeSettingControl'
import { scriptUsesWebSocketSteps } from './runtimeSettingsModel'
import { useScriptRuntimeSettingsController } from './useScriptRuntimeSettingsController'
import './ScriptEditor.css'

export type { ActionEditorParameterDraft } from './scriptEditorState'
export type { ActionEditorSelectionState } from './scriptEditorJsonModel'

const loadRecordingDiffPanel = () => import('./RecordingDiffPanel')
const loadScriptRuntimeSettingsView = () => import('./ScriptRuntimeSettingsView')
const loadScriptRuntimeSettingsSidebar = () => import('./ScriptRuntimeSettingsSidebar')
const loadDebugRuntimeSettingsWorkspace = () => import('./DebugRuntimeSettingsWorkspace')
const loadScriptReplayDebuggerView = () => import('./ScriptReplayDebuggerView')
const loadParameterDataDialog = () => import('./ScriptEditorParameterDataDialog')
const loadDebugCompletionSummary = () => import('./DebugCompletionSummary')
const loadDebugConcurrencySummary = () => import('./DebugConcurrencySummary')
const loadDebugSavedRuns = () => import('./DebugSavedRuns')
const loadParameterizationReview = () => import('./ParameterizationReview')
const loadScriptBrowserEvidence = () => import('./ScriptBrowserEvidence')
const loadSharedAssetsDialog = () => import('./SharedAssetsDialog')
const loadJsonAuthoringView = () => import('./ScriptJsonAuthoringView')
const loadImportReviewView = () => import('./ScriptImportReviewView')
const loadParameterFeatures = () => import('./ScriptEditorParameterFeatures')

// The Recording diff panel and its correlation diagnosis model load on first
// use, keeping them off the initial ScriptEditor chunk.
const RecordingDiffPanel = lazy(loadRecordingDiffPanel)
// The Runtime Settings document (every protocol's section editors) also loads
// on demand; the editor preloads it on mount so the tab normally opens at once.
const ScriptRuntimeSettingsView = lazy(loadScriptRuntimeSettingsView)
const ScriptRuntimeSettingsSidebar = lazy(loadScriptRuntimeSettingsSidebar)
const DebugRuntimeConfigHelpPanel = lazy(() => loadScriptRuntimeSettingsSidebar().then(m => ({ default: m.DebugRuntimeConfigHelpPanel })))
const ScriptContextualHelpPanel = lazy(() => import('./ScriptContextualHelpPanel'))
const RuntimeSettingsAgentPanel = lazy(() => import('./RuntimeSettingsAgentPanel'))
const DebugRuntimeSettingsWorkspace = lazy(loadDebugRuntimeSettingsWorkspace)
const ScriptReplayDebuggerView = lazy(() => loadScriptReplayDebuggerView().then(m => ({ default: m.ScriptReplayDebuggerView })))
// The Data and parameters document (dataset workspace, parameter form and
// allocation preview) loads the same way, preloaded on mount.
const ParameterDataDialog = lazy(() => loadParameterDataDialog().then(m => ({ default: m.ParameterDataDialog })))
// Moving a dataset to a data pool is a dialog opened on request.
const MoveDatasetToPoolDialog = lazy(() => import('./MoveDatasetToPoolDialog'))
// Shown only after an undo leaves a created data pool unused: loaded then.
const PoolSessionOffers = lazy(() => import('./PoolSessionOffers'))
// Split heavy authoring/debug/import panels and CodeMirror workspaces out of ScriptEditor's initial chunk.
const ActionBodyWorkspace = lazy(() => loadJsonAuthoringView().then(m => ({ default: m.ActionBodyWorkspace })))
const AuthorInsertDialog = lazy(() => loadParameterFeatures().then(m => ({ default: m.AuthorInsertDialog })))
const NativeServicesEditor = lazy(() => loadParameterFeatures().then(m => ({ default: m.NativeServicesEditor })))
const ScriptBlockerRepairPanel = lazy(() => loadImportReviewView().then(m => ({ default: m.ScriptBlockerRepairPanel })))
const DebugCompletionSummary = lazy(loadDebugCompletionSummary)
const DebugConcurrencySummary = lazy(loadDebugConcurrencySummary)
const DebugSavedRuns = lazy(loadDebugSavedRuns)
const DebugSummaryRecordingDiff = lazy(() => loadDebugCompletionSummary().then(m => ({ default: m.DebugSummaryRecordingDiff })))
const loadDebugConcurrencyRunDialog = () => import('./DebugConcurrencyRunDialog')
const DebugConcurrencyRunDialog = lazy(loadDebugConcurrencyRunDialog)
const ParameterizationReview = lazy(loadParameterizationReview)
const ScriptBrowserEvidence = lazy(loadScriptBrowserEvidence)
const SharedAssetsDialog = lazy(loadSharedAssetsDialog)
const ScriptJsonDocument = lazy(() => loadJsonAuthoringView().then(m => ({ default: m.ScriptJsonDocument })))
const ScriptJsonInsightsView = lazy(() => loadJsonAuthoringView().then(m => ({ default: m.ScriptJsonInsightsView })))
const ImportReviewCommitPanel = lazy(() => loadImportReviewView().then(m => ({ default: m.ImportReviewCommitPanel })))
const ImportedMetadataUtilityPanel = lazy(() => loadImportReviewView().then(m => ({ default: m.ImportedMetadataUtilityPanel })))
const ImportedRuntimeParityReview = lazy(() => loadImportReviewView().then(m => ({ default: m.ImportedRuntimeParityReview })))
const ObjectDescriptorReviewDocument = lazy(() => loadImportReviewView().then(m => ({ default: m.ObjectDescriptorReviewDocument })))
const ObjectDescriptorUtilityPanel = lazy(() => loadImportReviewView().then(m => ({ default: m.ObjectDescriptorUtilityPanel })))
const ScriptImportReviewDialogs = lazy(() => loadImportReviewView().then(m => ({ default: m.ScriptImportReviewDialogs })))
const SourceMappingReviewDocument = lazy(() => loadImportReviewView().then(m => ({ default: m.SourceMappingReviewDocument })))
const AutoParameterizationSidebar = lazy(() => loadParameterFeatures().then(m => ({ default: m.AutoParameterizationSidebar })))
const ExistingParameterDialog = lazy(() => loadParameterFeatures().then(m => ({ default: m.ExistingParameterDialog })))
const JsonOccurrenceReviewDialog = lazy(() => loadParameterFeatures().then(m => ({ default: m.JsonOccurrenceReviewDialog })))
const ParameterSidebar = lazy(() => loadParameterFeatures().then(m => ({ default: m.ParameterSidebar })))
const ParameterizeDialog = lazy(() => loadParameterFeatures().then(m => ({ default: m.ParameterizeDialog })))
const SelectedParameterDetails = lazy(() => loadParameterFeatures().then(m => ({ default: m.SelectedParameterDetails })))

// Focuses what locate finds, waiting up to `frames` animation frames for it to
// render: a field in the on-demand Runtime Settings document can appear a few
// frames after its tab opens for the first time.
function focusOnceRendered(locate: () => HTMLElement | null | undefined, frames = 120) {
  const element = locate()
  if (element) {
    element.focus()
    return
  }
  if (frames > 0) requestAnimationFrame(() => focusOnceRendered(locate, frames - 1))
}

// focusOutlineRow's stand-in for "the outline's selected row".
const SELECTED_OUTLINE_ROW = '\u0000selected'

type Action = ScriptActionDefinition
type Assertion = ScriptAssertionDefinition
type ScriptData = ScriptDefinition

type ValidationEvidence = Pick<ScriptValidationResponse, 'data_source_fit' | 'ai_guardrails' | 'authoring_health'>
type ValidationSidebarResult = {
  tone: 'success' | 'warning' | 'error'
  message: string
  warnings: string[]
  issues: string[]
}

type ReplayActionEvent = BrowserReplayEvent
type ReplayReport = BrowserReplayReport
type WorkbenchMode = 'author' | 'debug'

const DEBUG_TERMINAL_STATUSES = new Set(['completed', 'failed', 'stopped'])

const TEXT_INPUT_TYPES = new Set(['text', 'search', 'url', 'email', 'tel', 'password', 'number'])

// Cmd/Ctrl+Z in a text field undoes its own typing, never a document edit
// (which, among others, would discard Aura envelope text typed since then).
function isTextEntryTarget(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false
  if (target.closest('.cm-editor, textarea, [contenteditable=""], [contenteditable="true"], [contenteditable="plaintext-only"]')) return true
  return target instanceof HTMLInputElement && TEXT_INPUT_TYPES.has(target.type.toLowerCase())
}

// A status check whose expected value is a literal status code, not a template.
function numericStatusCheck(assertion: Assertion): boolean {
  return assertion.type === 'status_code' && !assertion.source && /^\d{3}$/.test(String(assertion.expected ?? '').trim())
}

function isFinalizedDebugSession(session: ScriptDebugSession | undefined, report?: ReplayReport | null): boolean {
  if (!session) return Boolean(report?.completed_at)
  // Session.CompletedAt is written only after ReplayScript returns and the
  // worker has drained. A nested/partial report may already carry its own
  // timestamp in the initial stop acknowledgement, so it is not sufficient
  // while an authoritative session snapshot is present.
  return DEBUG_TERMINAL_STATUSES.has(session.status) && Boolean(session.completed_at)
}

function scopedEditableActionsEvidenceKey(
  script: ScriptDefinition,
  projectId?: string | null,
  scriptId?: string | null,
): string {
  return JSON.stringify({
    project_id: projectId ?? script.project_id ?? null,
    script_id: scriptId ?? script.id ?? null,
    actions_key: correlationEditableActionsKey(script),
  })
}

interface CenterWorkbenchTabDescriptor {
  id: CenterWorkbenchTabId
  label: string
  title: string
  closeable: boolean
  badge?: number
  indicator?: boolean
}

const DEBUG_HIDDEN_CENTER_TABS = new Set<CenterWorkbenchTabId>(['imported-metadata'])

type AuthorRightSidebarKind =
  | 'auto-parameterization'
  | 'signals'
  | 'parameters'
  | 'inspector'
  | 'imported-metadata'
  | 'object-descriptors'
  | 'http-conversion'
  | 'browser-replay'
  | 'runtime-settings'
  | 'companion-help'
  | 'companion-agent'

interface AuthorRightSidebarContext {
  kind: AuthorRightSidebarKind
  title: string
  railLabel: string
  wide?: boolean
}


const AUTHORING_COMPONENT_GROUPS = [
  { kind: 'request_group', label: 'Request groups' },
  { kind: 'auth_flow', label: 'Auth flows' },
  { kind: 'login_transaction', label: 'Login transactions' },
  // Label only: 'data_pool' is persisted API surface for saved script blocks and
  // must not collide with the shared Data Pools feature in the UI.
  { kind: 'data_pool', label: 'Data blocks' },
  { kind: 'teardown', label: 'Teardown blocks' },
] as const


const BROWSER_REPLAY_TAB_ID: CenterWorkbenchTabId = 'browser-replay'
const SAVED_RUNS_TAB_ID: CenterWorkbenchTabId = 'saved-runs'





/**
 * Only virtualize long lists. Below this count the (cheap) plain render is used, which keeps
 * behavior identical for ordinary scripts and test fixtures; large imports (thousands of
 * actions/mappings) switch to windowed rendering so only visible rows hit the DOM.
 */
const LIST_VIRTUALIZE_THRESHOLD = 100
const OUTLINE_MARKERS_STORAGE_KEY = 'scriptEditorOutlineMarkers'

type CenterPortalHostKey =
  | typeof SCRIPT_JSON_TAB_ID
  | 'parameter-data'
  | 'imported-metadata'
  | 'object-descriptors'
  | 'http-conversion'
  | 'runtime-settings:author'
  | 'runtime-settings:debug'

const RetainedPortalContent = memo(
  function RetainedPortalContent({ render }: { active: boolean; render: () => ReactNode }) {
    return <>{render()}</>
  },
  (prev, next) => !prev.active && !next.active,
)

const noopPanelElement = () => undefined

const FORBIDDEN_ACTION_MAP_KEYS = new Set(['__proto__', 'constructor', 'prototype'])

function cloneSafeActionMap<T>(source: Record<string, T> | undefined): Record<string, T> {
  const copy: Record<string, T> = {}
  if (!source) return copy
  for (const [key, value] of Object.entries(source)) {
    if (FORBIDDEN_ACTION_MAP_KEYS.has(key)) continue
    Object.defineProperty(copy, key, { value, enumerable: true, writable: true, configurable: true })
  }
  return copy
}

function formatHelpFocusCueLabel(raw: string): string {
  const cleaned = raw.trim().replace(/^config\./, '')
  if (!cleaned) return ''
  const runtimeLabel = runtimeConfigFieldDisplayLabel(cleaned) ?? runtimeConfigFieldDisplayLabel(`config.${cleaned}`)
  if (runtimeLabel) return runtimeLabel
  if (cleaned === 'header_list') return 'headers'
  return cleaned
    .replace(/^(params|parameters|data_sources)\./, '')
    .replace(/_ms$/i, ' (ms)')
    .replace(/[._]+/g, ' ')
    .trim()
}

function cancelAnimationFrameRef(ref: { current: number }) {
  if (ref.current && typeof window !== 'undefined') {
    window.cancelAnimationFrame(ref.current)
    ref.current = 0
  }
}

interface CenterTabbedPaneProps {
  activeTabId: CenterWorkbenchTabId
  ariaLabel: string
  className?: string
  portalHostForTab?: (tabId: CenterWorkbenchTabId) => HTMLDivElement | null
  /** What the app's skip link calls this pane, e.g. "Skip to editor". */
  skipLabel: string
  onCloseTab: (tabId: CenterWorkbenchTabId) => void
  onPanelElement: (tabId: CenterWorkbenchTabId, element: HTMLDivElement | null) => void
  onSelectTab: (tabId: CenterWorkbenchTabId) => void
  renderTabPanel: (tabId: CenterWorkbenchTabId) => ReactNode
  tabs: CenterWorkbenchTabDescriptor[]
}

function CenterTabPanel({
  children,
  onPanelElement,
  portalHost,
  selected,
  tabId,
}: {
  children: ReactNode
  onPanelElement: (tabId: CenterWorkbenchTabId, element: HTMLDivElement | null) => void
  portalHost?: HTMLDivElement | null
  selected: boolean
  tabId: CenterWorkbenchTabId
}) {
  const hostRef = useRef<HTMLDivElement | null>(null)
  const panelRef = useCallback((element: HTMLDivElement | null) => {
    const previous = hostRef.current
    hostRef.current = element
    if (element) {
      onPanelElement(tabId, element)
    } else if (previous) {
      onPanelElement(tabId, null)
    }
  }, [onPanelElement, tabId])

  useLayoutEffect(() => {
    const panelElement = hostRef.current
    if (!panelElement) return
    if (selected) panelElement.removeAttribute('inert')
    else panelElement.setAttribute('inert', '')
  }, [selected])

  useLayoutEffect(() => {
    const panelElement = hostRef.current
    if (!panelElement || !portalHost) return
    if (portalHost.parentNode !== panelElement) {
      panelElement.appendChild(portalHost)
    }
    return () => {
      if (portalHost.parentNode === panelElement) {
        panelElement.removeChild(portalHost)
      }
    }
  }, [portalHost])

  return (
    <div
      id={`center-tab-panel-${tabId}`}
      ref={panelRef}
      role="tabpanel"
      aria-labelledby={`center-tab-${tabId}`}
      className={`center-tab-panel ${selected ? 'active' : ''}`}
      hidden={!selected}
    >
      {children}
    </div>
  )
}

function CenterTabbedPane({
  activeTabId,
  ariaLabel,
  className = '',
  portalHostForTab,
  skipLabel,
  onCloseTab,
  onPanelElement,
  onSelectTab,
  renderTabPanel,
  tabs,
}: CenterTabbedPaneProps) {
  const activeTab = tabs.find(tab => tab.id === activeTabId) || tabs[0]
  const tabButtonRefs = useRef<Partial<Record<CenterWorkbenchTabId, HTMLButtonElement | null>>>({})
  const pendingDeleteFocusRef = useRef(false)

  useLayoutEffect(() => {
    if (!pendingDeleteFocusRef.current) return
    pendingDeleteFocusRef.current = false
    tabButtonRefs.current[activeTab.id]?.focus()
  }, [activeTab.id, tabs])

  const handleTabKeyDown = (event: ReactKeyboardEvent<HTMLButtonElement>, index: number) => {
    if (tabs.length === 0) return
    if (event.key === 'Delete' && tabs[index]?.closeable) {
      // The visible × is mouse-only; keyboard and screen-reader users close
      // the focused tab with Delete (advertised via aria-keyshortcuts).
      event.preventDefault()
      pendingDeleteFocusRef.current = true
      onCloseTab(tabs[index].id)
    }
  }

  return (
    <section className={`center-tabbed-pane ${className}`} aria-label={ariaLabel} tabIndex={-1} data-skip-target data-skip-label={skipLabel}>
      <TabList className="center-tab-strip" role="tablist" aria-label={`${ariaLabel} tabs`}>
        {tabs.map((tab, index) => {
          const selected = tab.id === activeTab.id
          const tabButtonId = `center-tab-${tab.id}`
          const panelId = `center-tab-panel-${tab.id}`
          return (
            <div key={tab.id} role="presentation" className={`center-tab-item ${selected ? 'active' : ''} ${!tab.closeable ? 'pinned' : ''}`}>
              {/* The label is the whole name, so no tooltip repeats it. */}
              <button
                ref={element => { tabButtonRefs.current[tab.id] = element }}
                type="button"
                id={tabButtonId}
                role="tab"
                aria-controls={panelId}
                aria-selected={selected}
                aria-keyshortcuts={tab.closeable ? 'Delete' : undefined}
                className="center-tab-button"
                tabIndex={selected ? 0 : -1}
                onClick={() => onSelectTab(tab.id)}
                onKeyDown={event => handleTabKeyDown(event, index)}
              >
                <span className="center-tab-label">{tab.label}</span>
                {typeof tab.badge === 'number' && tab.badge > 0 && (
                  <>
                    {' '}
                    <span className="center-tab-badge">{tab.badge}</span>
                  </>
                )}
                {tab.indicator && <span className="center-tab-indicator" aria-hidden="true" />}
              </button>
              {tab.closeable && (
                <button
                  type="button"
                  className="center-tab-close"
                  aria-hidden="true"
                  tabIndex={-1}
                  title={`Close ${tab.label}`}
                  onClick={() => onCloseTab(tab.id)}
                >
                  ×
                </button>
              )}
            </div>
          )
        })}
      </TabList>
      <div className="center-tab-panels">
        {tabs.map(tab => {
          const selected = tab.id === activeTab.id
          return (
            <CenterTabPanel
              key={tab.id}
              onPanelElement={onPanelElement}
              portalHost={portalHostForTab?.(tab.id)}
              selected={selected}
              tabId={tab.id}
            >
              {renderTabPanel(tab.id)}
            </CenterTabPanel>
          )
        })}
      </div>
    </section>
  )
}

function normalizeWarnings(messages?: string[]) {
  if (!Array.isArray(messages)) return []
  return Array.from(new Set(messages.map(message => message.trim()).filter(Boolean)))
}

type DebugTopbarIconKind = 'run' | 'pause' | 'step' | 'stepOver' | 'loop' | 'stop' | 'break' | 'blocker'

function DebugTopbarIcon({ kind }: { kind: DebugTopbarIconKind }) {
  switch (kind) {
    case 'run':
      return (
        <svg viewBox="0 0 24 24" focusable="false">
          <polygon points="8 5 18 12 8 19" fill="currentColor" stroke="none" />
        </svg>
      )
    case 'pause':
      return (
        <svg viewBox="0 0 24 24" focusable="false">
          <rect x="7" y="5" width="3.5" height="14" rx="1" fill="currentColor" stroke="none" />
          <rect x="13.5" y="5" width="3.5" height="14" rx="1" fill="currentColor" stroke="none" />
        </svg>
      )
    case 'step':
      return (
        <svg viewBox="0 0 24 24" focusable="false">
          <path d="M6 5v14" />
          <path d="M9 12h8" />
          <path d="M13 8l4 4-4 4" />
        </svg>
      )
    case 'stepOver':
      return (
        <svg viewBox="0 0 24 24" focusable="false">
          <path d="M6 17v-4a6 6 0 0 1 10.5-4" />
          <path d="M15 5h4v4" />
          <path d="M18 13v6" />
        </svg>
      )
    case 'loop':
      return (
        <svg viewBox="0 0 24 24" focusable="false">
          <path d="M7 8h8a4 4 0 0 1 4 4" />
          <path d="M15 5l4 3-4 3" />
          <path d="M17 16H9a4 4 0 0 1-4-4" />
          <path d="M9 19l-4-3 4-3" />
        </svg>
      )
    case 'stop':
      return (
        <svg viewBox="0 0 24 24" focusable="false">
          <rect x="7" y="7" width="10" height="10" rx="2" fill="currentColor" stroke="none" />
        </svg>
      )
    case 'break':
      return (
        <svg viewBox="0 0 24 24" focusable="false">
          <path d="M12 4l8 15H4z" />
          <path d="M12 9v4" />
          <path d="M12 17h.01" />
        </svg>
      )
    case 'blocker':
      return (
        <svg viewBox="0 0 24 24" focusable="false">
          <circle cx="12" cy="12" r="8" />
          <path d="M8.5 15.5l7-7" />
        </svg>
      )
  }
}

/**
 * A debug start the controller refused for readiness, kept with what it was
 * judged against: the draft's fingerprint, whether the editor matched the
 * saved script, and the saved revision then. While the draft is unchanged its
 * preflight stands in for the local one; a refusal of the saved copy the draft
 * no longer matches asks for a save instead.
 */
type ReplayStartRefusalRecord = {
  fingerprint: string
  /** The session variables the start sent (replayVariablesKey), which a draft's preflight is judged with. */
  variablesKey: string
  editorClean: boolean
  baselineRevision: string | null
  blockersAtRefusal: number
  /** The refused start's line, from the blockers the refusal names (replayRefusalSummary). */
  refusedSummary: string
  /**
   * The blockers the editor lists for the refusal once its start gate has
   * settled (null until then). A refusal the editor lists none of, such as
   * a project secret the controller could not resolve though its status
   * reads configured, keeps its own line.
   */
  editorBlockerIds: string[] | null
  refusal: ReplayStartRefusal
}

// The session variables a preflight was judged with, in a form that compares
// equal for the same values in any order; no variables and `{}` are alike.
function replayVariablesKey(variables: Record<string, string> | undefined): string {
  return JSON.stringify(Object.entries(variables || {}).sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)))
}

type EditorRailActionIconKind = 'undo' | 'redo' | 'save' | 'close'

function EditorRailActionIcon({ kind }: { kind: EditorRailActionIconKind }) {
  switch (kind) {
    case 'undo':
      return (
        <svg viewBox="0 0 24 24" focusable="false" aria-hidden="true">
          <path d="M9 7H4v5" />
          <path d="M5 11a8 8 0 1 1 2.3 5.7" />
        </svg>
      )
    case 'redo':
      return (
        <svg viewBox="0 0 24 24" focusable="false" aria-hidden="true">
          <path d="M15 7h5v5" />
          <path d="M19 11a8 8 0 1 0-2.3 5.7" />
        </svg>
      )
    case 'save':
      return (
        <svg viewBox="0 0 24 24" focusable="false" aria-hidden="true">
          <path d="M5 4h12l2 2v14H5z" />
          <path d="M8 4v6h8V4" />
          <path d="M8 20v-6h8v6" />
        </svg>
      )
    case 'close':
      return (
        <svg viewBox="0 0 24 24" focusable="false" aria-hidden="true">
          <path d="M6 6l12 12" />
          <path d="M18 6L6 18" />
        </svg>
      )
  }
}

interface ReplayWSMessage extends WSMessage {
  runtime_evidence_unavailable?: boolean
  replay_session_id?: string
  debug_session_id?: string
  session_incarnation?: string
  state_revision?: string
  status?: ScriptDebugSession['status']
  event_id?: string
  event_index?: number
  action?: ScriptDebugAction
  event?: ReplayActionEvent
  report?: ReplayReport
  session?: ScriptDebugSession
  progress?: ScriptDebugConcurrencyProgress
  error?: string
}

type DataSourceConfig = ScriptDataSource
type ParameterConfig = ScriptParameterDefinition

type PendingParameterDataCellEdit = Omit<ParameterDataCellDraftChange, 'value'> & { value: string }

function parameterDataCellEditKey(edit: Omit<ParameterDataCellDraftChange, 'value'>): string {
  return `${edit.sourceIndex}:${edit.rowIndex}:${edit.columnIndex}`
}

function samePendingCellEditsMap(
  a: ReadonlyMap<string, PendingParameterDataCellEdit>,
  b: ReadonlyMap<string, PendingParameterDataCellEdit>,
): boolean {
  if (a.size !== b.size) return false
  for (const [key, item] of a) {
    if (b.get(key)?.value !== item.value) return false
  }
  return true
}

// Staged grid cell edits applied to the script, each checked as the grid's
// own commit checks it: an edit the dataset refuses (one that would drop a
// column a parameter or step reads) is left out and returned in `refused`,
// never written by a save, download or resolved draft.
function applyPendingParameterDataCellEdits(
  currentScript: ScriptData,
  edits: PendingParameterDataCellEdit[],
): { script: ScriptData; refused: PendingParameterDataCellEdit[] } {
  return applyInlineDataCellEdits(currentScript, edits, validateDatasetReplacement)
}

function normalizeDataSourceSnapshotValue(value: unknown): unknown {
  if (Array.isArray(value)) {
    return value.map(normalizeDataSourceSnapshotValue)
  }
  if (value && typeof value === 'object') {
    const entries = Object.entries(value as Record<string, unknown>)
      .filter(([key, child]) => {
        if (child === undefined || child === '') return false
        if (key === 'columns' && Array.isArray(child) && child.length === 0) return false
        if ((key === 'column_row_counts' || key === 'fields') && child && typeof child === 'object' && !Array.isArray(child) && Object.keys(child).length === 0) return false
        return true
      })
      .sort(([a], [b]) => a.localeCompare(b))
    return Object.fromEntries(entries.map(([k, v]) => [k, normalizeDataSourceSnapshotValue(v)]))
  }
  return value
}

function sameDataSourceSnapshot(a: DataSourceConfig | undefined, b: DataSourceConfig | undefined): boolean {
  if (a === b) return true
  if (!a || !b) return false
  return JSON.stringify(normalizeDataSourceSnapshotValue(a)) === JSON.stringify(normalizeDataSourceSnapshotValue(b))
}

function alignDataSourceSnapshots(
  prevSources: DataSourceConfig[] | undefined,
  nextSources: DataSourceConfig[] | undefined,
) {
  const prevList = prevSources || []
  const nextList = nextSources || []
  const prevKeyCounts = new Map<string, number>()
  prevList.forEach(src => {
    const k = rawDraftKey(src.name || '')
    if (k) prevKeyCounts.set(k, (prevKeyCounts.get(k) ?? 0) + 1)
  })
  const nextKeyCounts = new Map<string, number>()
  nextList.forEach(src => {
    const k = rawDraftKey(src.name || '')
    if (k) nextKeyCounts.set(k, (nextKeyCounts.get(k) ?? 0) + 1)
  })
  const uniquePrevIndexByKey = new Map<string, number>()
  prevList.forEach((src, idx) => {
    const k = rawDraftKey(src.name || '')
    if (k && prevKeyCounts.get(k) === 1 && nextKeyCounts.get(k) === 1) {
      uniquePrevIndexByKey.set(k, idx)
    }
  })

  const nextToPrev = new Map<number, number>()
  const prevToNext = new Map<number, number>()
  const unchangedNext = new Set<number>()
  const changedRawKeys = new Set<string>()
  let anyChanged = prevList.length !== nextList.length
  for (let nextIdx = 0; nextIdx < nextList.length; nextIdx += 1) {
    const nextSource = nextList[nextIdx]
    const nextKey = rawDraftKey(nextSource?.name || '')
    let prevIdx = -1
    if (
      nextIdx < prevList.length &&
      rawDraftKey(prevList[nextIdx]?.name || '') === nextKey
    ) {
      prevIdx = nextIdx
    } else if (nextKey && uniquePrevIndexByKey.has(nextKey)) {
      prevIdx = uniquePrevIndexByKey.get(nextKey)!
    }
    if (prevIdx >= 0 && !prevToNext.has(prevIdx)) {
      nextToPrev.set(nextIdx, prevIdx)
      prevToNext.set(prevIdx, nextIdx)
      const prevSource = prevList[prevIdx]
      if (sameDataSourceSnapshot(prevSource, nextSource)) {
        unchangedNext.add(nextIdx)
        if (prevIdx !== nextIdx) anyChanged = true
      } else {
        anyChanged = true
        if (prevSource?.name) changedRawKeys.add(rawDraftKey(prevSource.name))
        if (nextKey) changedRawKeys.add(nextKey)
      }
    } else {
      anyChanged = true
      if (nextKey) changedRawKeys.add(nextKey)
    }
  }
  for (let prevIdx = 0; prevIdx < prevList.length; prevIdx += 1) {
    if (!prevToNext.has(prevIdx)) {
      anyChanged = true
      const prevKey = rawDraftKey(prevList[prevIdx]?.name || '')
      if (prevKey) changedRawKeys.add(prevKey)
    }
  }
  return { prevList, nextList, nextToPrev, prevToNext, unchangedNext, changedRawKeys, anyChanged }
}


interface ActionEditorParameterRequest {
  selectedText: string
  requestedName: string
  existingName?: string | null
  parameterType?: string
  typeConfig?: Partial<ParameterConfig>
  reuseExisting?: boolean
}

interface Props {
  scriptId?: string | null
  initialScript?: ScriptData | null
  initialAuthoring?: ScriptAuthoringBaseline | null
  initialRetainedDraft?: ScriptData | null
  initialRetainedNeedsReview?: boolean
  initialRetainedJsonText?: string
  initialRetainedCreatedSecretNames?: string[]
  initiallyDirty?: boolean
  initialFocusedActionName?: string | null
  initialFocusedSection?: string | null
  initialFocusedDataSourceName?: string | null
  /** Opens the data tab on this parameter (it wins over a dataset focus). */
  initialFocusedParameterName?: string | null
  /** Numbers a link's focus request: a new number applies the focus again to the open script. */
  initialFocusRequest?: number
  initialFocusedRuntimeArea?: string | null
  projectId?: string
  folderId?: string | null
  /** Names of the other scripts in this script's folder; a repeat gets a hint, not a block. */
  takenScriptNames?: string[]
  onSave?: (script: StoredScript, options?: ScriptSaveOptions) => void
  onApprovalQueued?: (approval: ScriptApprovalQueued, options: { laterEdits: boolean }) => void
  onClose?: () => void
  onReturnToScenario?: () => void
  /**
   * Where the editor returns to, besides closing (an import review it was
   * opened from). The source stays open behind the editor: its guards
   * (retainedGuardIds) are kept when Close or the return leads back to it.
   */
  returnTarget?: { label: string; description?: string; retainedGuardIds?: readonly string[]; onReturn: () => void } | null
  /** Who created and last changed the stored script; History opens from the editor's More menu. */
  activity?: ObjectActivitySummary
  /** Opens in this workspace instead of the route's or the last one used. */
  initialWorkspace?: WorkbenchMode
  /** Initial center tab requested by the route. */
  initialCenterTab?: string
  /** Reports Author <-> Debug switches so the parent route updates in lockstep. */
  onWorkspaceChange?: (workspace: WorkbenchMode) => void
  /** Reports active center tab changes so the parent route updates in lockstep. */
  onCenterTabChange?: (tab: CenterWorkbenchTabId) => void
  /** Incremented by the parent page when project/script secret configuration changes externally. */
  secretStatusRevision?: number
  /** Whether the current user can save, open single-user evidence, export, and delete saved debug runs. */
  canEditSavedDebugRuns?: boolean
}

function scriptHasAuthoredActions(script: ScriptData): boolean {
  return (script.init?.length || 0) > 0 || script.actions.length > 0 || (script.teardown?.length || 0) > 0
}


const SAVED_SCRIPT_OPENING = 'This script was saved and is opening. Edits made after it was saved are not kept.'
const REPAIR_APPLIED = 'Repair applied and saved to the script.'

const activateCenterTabInState = (state: CenterTabsState, tabId: CenterWorkbenchTabId | null | undefined): CenterTabsState => {
  if (!tabId) return state
  return state.activeTabId === tabId ? state : { tabs: state.tabs, activeTabId: tabId }
}

const readHashRouteParam = (name: string): string | null => {
  try {
    return new URLSearchParams(window.location.hash.split('?')[1] || '').get(name)
  } catch {
    return null
  }
}

const compactOutlineContainerBadge = (type: string, hasTxnMarker = false): string => {
  if (hasTxnMarker) return 'TXN'
  if (type === 'http_sequence') return 'SEQ'
  if (type === 'control_if') return 'IF'
  if (type === 'control_switch') return 'CASE'
  if (type === 'control_loop') return 'LOOP'
  if (type === 'control_parallel') return 'PAR'
  if (type === 'ws_on_message') return 'MSG'
  if (type === 'http_async_start') return 'ASYNC'
  return type
}

const nestedNameIndent = (depth: number): React.CSSProperties => ({
  paddingLeft: `${Math.min(depth, 6) * 12}px`,
})

function matchesSavedEditorEcho(
  ownEcho: {
    id: string
    projectId?: string
    folderId?: string | null
    documentKey: string
    baseline?: { etag?: string } | null
  } | null,
  scriptId: string | null | undefined,
  projectId: string | undefined,
  folderId: string | null | undefined,
  initialAuthoringEtag: string | null,
  initialScriptDocumentKey: string | null,
): boolean {
  return Boolean(
    ownEcho
    && scriptId === ownEcho.id
    && (projectId === undefined || projectId === ownEcho.projectId)
    && (folderId ?? null) === ownEcho.folderId
    && (!initialAuthoringEtag || !ownEcho.baseline || initialAuthoringEtag === ownEcho.baseline.etag)
    && initialScriptDocumentKey === ownEcho.documentKey,
  )
}

/** Identifies a link's data focus request, so each request is applied once. */
function dataFocusKey(dataSourceName?: string | null, parameterName?: string | null, request?: number): string {
  return dataSourceName || parameterName ? JSON.stringify([dataSourceName || '', parameterName || '', request ?? 0]) : ''
}

export default function ScriptEditor({ scriptId, initialScript, initialAuthoring, initialRetainedDraft, initialRetainedNeedsReview = false, initialRetainedJsonText, initialRetainedCreatedSecretNames, initiallyDirty = false, initialFocusedActionName, initialFocusedSection, initialFocusedDataSourceName, initialFocusedParameterName, initialFocusRequest, initialFocusedRuntimeArea, projectId, folderId, takenScriptNames, onSave, onApprovalQueued, onClose, onReturnToScenario, returnTarget, activity, initialWorkspace, initialCenterTab, onWorkspaceChange, onCenterTabChange, secretStatusRevision = 0, canEditSavedDebugRuns = true }: Props) {
  const [authorOverview, setAuthorOverview] = useState(false)
  const [showHistory, setShowHistory] = useState(false)
  const [insertSeed, setInsertSeed] = useState<Action | null>(null)
  const [insertPhase, setInsertPhase] = useState<ScriptActionPhase>('action')
  const [insertPosition, setInsertPosition] = useState<InsertPosition>('end')
  const [insertInsideSlot, setInsertInsideSlot] = useState('')
  const [insertDialogError, setInsertDialogError] = useState('')
  // A replayed value about to replace its recorded copies in later steps, under review.
  const [recordingDiffCount, setRecordingDiffCount] = useState(0)
  const [correlationReview, setCorrelationReview] = useState<{
    source: StepPosition
    sourceName: string
    value: string
    boundaries?: { left: string; right: string }
    extractor?: ScriptExtractorDefinition
    producerSurfaceLabel?: string
    allowExtractorOnly?: boolean
    extractorOnlyNote?: string
    suggestedName: string
    taken: ReadonlySet<string>
    uses: ValueUse[]
    onApplied?: () => void
  } | null>(null)
  // Where a linked template's user steps go, beside the step it left selected
  // (that step object: an edit to it, or the script's JSON, retires the spot).
  const [templateSpot, setTemplateSpot] = useState<{ action: Action; position: InsertPosition } | null>(null)
  const [showSavedDiff, setShowSavedDiff] = useState(false)
  const [showAuthorProblems, setShowAuthorProblems] = useState(false)
  const [datasetChange, setDatasetChange] = useState<DatasetChange | null>(null)

  const api = useApi()
  const [secretBindingsOpen, setSecretBindingsOpen] = useState(false)
  // A Shared assets section open over the editor (saved blocks, or a table a scenario binds).
  const [sharedAssetsDialog, setSharedAssetsDialog] = useState<{ section: SharedAssetsSection; resourceId?: string } | null>(null)
  const saveAndConfigureRequestedRef = useRef(false)
  const pendingCreatedSecretNamesRef = useRef<string[]>([...(initialRetainedCreatedSecretNames || [])])
  const [scriptSecretStatus, setScriptSecretStatus] = useState<ScriptSecretStatus | null>(null)
  const scriptSecretStatusRequestRef = useRef(0)
  const [projectSecretProbe, setProjectSecretProbe] = useState<{
    projectId: string
    namesKey: string
    statuses: ProjectSecretStatus[]
    state: 'loading' | 'ready' | 'unavailable'
  } | null>(null)
  const projectSecretProbeRequestRef = useRef(0)
  const [projectSecretProbeRetryGeneration, setProjectSecretProbeRetryGeneration] = useState(0)
  const [secretCatalogGeneration, setSecretCatalogGeneration] = useState(0)
  // The debug start gate and its handlers as the latest render computed them,
  // so every start entry point, a handler created earlier included, reads the
  // same answer the Debug button shows.
  const replayStartGateRef = useRef<ReplayStartGate>({ kind: 'ready' })
  const readReplayStartGateRef = useRef<() => ReplayStartGate>(() => ({ kind: 'ready' }))
  const goToReplayBlockerRef = useRef<() => void>(() => undefined)
  const saveAndReplayRef = useRef<(options?: { startPaused?: boolean; runTo?: ScriptDebugBreakpoint; ignoreBreakpoints?: boolean; iterations?: number; concurrency?: ScriptDebugConcurrencyOptions }) => Promise<void>>(async () => undefined)
  const refreshScriptSecretStatus = useCallback(async () => {
    const requestId = ++scriptSecretStatusRequestRef.current
    if (!scriptId || typeof api.getScriptSecretStatus !== 'function') {
      setScriptSecretStatus(null)
      return
    }
    try {
      const status = await api.getScriptSecretStatus(scriptId)
      if (scriptSecretStatusRequestRef.current === requestId) {
        setScriptSecretStatus(status)
      }
    } catch {
      if (scriptSecretStatusRequestRef.current === requestId) {
        setScriptSecretStatus(null)
      }
    }
  }, [api, scriptId])
  useEffect(() => {
    void secretStatusRevision
    void refreshScriptSecretStatus()
    return () => {
      scriptSecretStatusRequestRef.current += 1
    }
  }, [refreshScriptSecretStatus, secretStatusRevision])
  const [scriptRecordingStatus, setScriptRecordingStatus] = useState<ScriptRecordingStatus | null>(null)
  const [scriptRecordingStatusState, setScriptRecordingStatusState] = useState<'idle' | 'loading' | 'ready' | 'error'>('idle')
  const [scriptRecordingStatusRetryGeneration, setScriptRecordingStatusRetryGeneration] = useState(0)
  // Request/Response's "Compare with recording" asks the debug Summary for its Recording diff.
  const [debugSummaryTabRequest, setDebugSummaryTabRequest] = useState<DebugSummaryTabRequest | null>(null)
  // Where Summary shows the Recording diff as a plain section (no sub-tab to
  // focus), that section takes focus from the button the switch just hid. A
  // request counts only in the commit that renders it: children's effects run
  // first and may consume it, then this component's effect marks it handled.
  const recordingDiffFocusHandled = useRef(0)
  const recordingDiffFocusId = debugSummaryTabRequest?.tab === 'recording-diff' ? debugSummaryTabRequest.id : 0
  const consumeRecordingDiffFocus = useCallback(() => {
    if (recordingDiffFocusId <= recordingDiffFocusHandled.current) return false
    recordingDiffFocusHandled.current = recordingDiffFocusId
    return true
  }, [recordingDiffFocusId])
  useEffect(() => {
    recordingDiffFocusHandled.current = Math.max(recordingDiffFocusHandled.current, recordingDiffFocusId)
  }, [recordingDiffFocusId])
  const [issueDialog, setIssueDialog] = useState<{ title: string; issues: IssueDetail[] } | null>(null)
  // Object-repository logical names for the per-action object_ref autocomplete.
  const [objectRefSuggestions, setObjectRefSuggestions] = useState<string[]>([])
  useEffect(() => {
    if (!projectId || typeof api.listObjectRepositories !== 'function') { setObjectRefSuggestions([]); return }
    let cancelled = false
    void loadObjectRefSuggestions(projectId, api.listObjectRepositories)
      .then(suggestions => {
        if (cancelled) return
        setObjectRefSuggestions(suggestions)
      })
      .catch(() => { if (!cancelled) setObjectRefSuggestions([]) })
    return () => { cancelled = true }
  }, [api, projectId])
  // Action-type catalog from GET /api/v1/dsl/actions: powers JSON-editor
  // completion and the catalog-driven action form inputs. The state bump
  // re-renders once the catalog arrives; helpers fall back to built-in
  // lists until then.
  const [dslCatalogReady, setDslCatalogReady] = useState(false)
  useEffect(() => {
    let cancelled = false
    void ensureDslActionCatalog().then(catalog => {
      if (!cancelled && catalog) setDslCatalogReady(true)
    })
    return () => {
      cancelled = true
    }
  }, [])
  // Holds the latest resolved debug-run variables so the {{...}} hover can show
  // concrete values without rebuilding the (otherwise stable) editor extensions.
  const replayVariableInspectorRef = useRef<Record<string, string> | null>(null)
  const replayVariableQualificationRef = useRef('Current paused state')
  const [unavailableRuntimeSessionId, setUnavailableRuntimeSessionId] = useState<string | null>(null)
  const runtimeAdmissionRef = useRef<DebugRuntimeAdmission>(EMPTY_DEBUG_RUNTIME)
  const debugMutationSequenceRef = useRef(0)
  const [runtimeAdmission, setRuntimeAdmission] = useState<DebugRuntimeAdmission>(EMPTY_DEBUG_RUNTIME)
  const [runtimeInspectionMode, setRuntimeInspectionMode] = useState<RuntimeInspectionMode>('current')
  const [runtimeFrameSourcePath, setRuntimeFrameSourcePath] = useState<string | null>(null)
  const publishRuntimeAdmission = useCallback((state: DebugRuntimeAdmission) => {
    runtimeAdmissionRef.current = state
    setRuntimeAdmission(state)
    if (state.privacyUnavailable && state.sessionId) setUnavailableRuntimeSessionId(state.sessionId)
  }, [])
  const invalidateRuntimeAuthority = useCallback((reason: string) => {
    publishRuntimeAdmission(invalidateDebugRuntime(runtimeAdmissionRef.current, reason))
  }, [publishRuntimeAdmission])
  const runtimeRequest = useCallback((): DebugRuntimeRequest => ({ sessionId: runtimeAdmissionRef.current.sessionId, generation: runtimeAdmissionRef.current.generation }), [])
  const admitRuntimeSession = useCallback((session: ScriptDebugSession, source: 'start' | 'get' | 'mutation' | 'socket', request?: DebugRuntimeRequest) => {
    const result = admitDebugRuntimeSession(runtimeAdmissionRef.current, session, source, request)
    publishRuntimeAdmission(result.state)
    return result.accepted
  }, [publishRuntimeAdmission])

  const validateDraftForAssist = api.validateDraftScript
  // Read live by the JSON editor's reference hover; set where the linked columns load.
  const linkedDataPoolColumnsRef = useRef<LinkedColumns>({})
  const scriptJsonAssistSource = useMemo<ScriptJsonAssistSource>(
    () => ({
      validateDraft: candidate => validateDraftForAssist(candidate as ScriptDefinition, projectId, folderId ?? undefined),
      getReplayVariables: () => replayVariableInspectorRef.current,
      getReplayQualification: () => replayVariableQualificationRef.current,
      getLinkedColumns: () => linkedDataPoolColumnsRef.current,
    }),
    [validateDraftForAssist, projectId, folderId],
  )
  const hasTopbarContributionProvider = useHasTopbarContributionProvider()
  // keepAuthoringOpen: the editor goes on with the saved script (Save and
  // debug), so the page hosting it keeps it open. libraryCopy: only a save
  // that put the script in the library counts, not one queued for approval.
  const handleSaveRef = useRef<(options?: { keepAuthoringOpen?: boolean; libraryCopy?: boolean }) => Promise<boolean>>(async () => false)
  // Reads the editor as it is when a repair's apply answers, not as it was
  // when the apply was sent.
  const scriptRepairAppliedRef = useRef<(response: ScriptRepairResponse) => void>(() => undefined)
  const openProjectSecrets = useCallback(() => {
    if (saveInFlightScopeRef.current || secretBindingsOpen) return
    if (scriptId) {
      setSecretBindingsOpen(true)
      return
    }
    saveAndConfigureRequestedRef.current = true
    void handleSaveRef.current()
  }, [scriptId, secretBindingsOpen])
  const {
    activeAction,
    activeReplaySessionId,
    browserReplaySession: retainedBrowserReplaySession,
    copiedReplaySnapshotSection,
    dataEditorMode,
    dataSourceHistory,
    error,
    editorHistory,
    expandedReplayBrowserArtifacts,
    expandedReplayEvent,
    baselineJsonRef,
    baselineScriptRef,
    baselineConfigProps,
    formattedForScript,
    hydrateEditorState,
    jsonDirty,
    jsonText,
    markBaseline,
    openDataEditor,
    parameterCandidates,
    pendingParameterDraft,
    replayActivity: retainedReplayActivity,
    replayOptions,
    replayReport: retainedReplayReport,
    replayScreenshotSelection,
    replaySeedVariables,
    replaying,
    saving,
    script,
    importBaselineScript,
    setActiveAction,
    setActiveReplaySessionId,
    setBrowserReplaySession,
    setCopiedReplaySnapshotSection,
    setDataEditorMode,
    setDataSourceHistory,
    setError,
    setEditorHistory,
    setExpandedReplayBrowserArtifacts,
    setExpandedReplayEvent,
    setJsonDirty,
    setJsonText,
    setOpenDataEditor,
    setOpenSections,
    setParameterCandidates,
    setPendingParameterDraft,
    setReplayActivity,
    setReplayOptions,
    setReplayReport,
    setReplayScreenshotSelection,
    setReplaySeedVariables,
    setReplaying,
    setSaving,
    setScript: editScript,
    restoreScript,
    setSuccess,
    setValidating,
    setWarnings,
    success,
    validating,
    warnings,
    closeReplayScreenshot,
    latestStateRef,
  } = useScriptEditorState(initialRetainedDraft || initialScript, initialScript)
  const initialSeedRef = useRef(!initialRetainedDraft && initialScript ? initialScript : null)
  const [hydratedScriptScope, setHydratedScriptScope] = useState<{
    scriptId?: string | null
    initialScript: ScriptData | null
  }>(() => (initialScript ? { scriptId, initialScript } : { scriptId: null, initialScript: null }))
  const runtimeVariablesUnavailable = runtimeEvidenceUnavailable(retainedBrowserReplaySession, retainedReplayReport)
    || unavailableRuntimeSessionId !== null || runtimeAdmission.privacyUnavailable
  // Project before any controller, history or export consumer can use a stale
  // snapshot. The sticky signal is scoped to the current run.
  const browserReplaySession = useMemo(() => {
    const session = retainedBrowserReplaySession && runtimeVariablesUnavailable ? omitUnavailableReplaySession(retainedBrowserReplaySession) : retainedBrowserReplaySession
    if (!session || !runtimeAdmission.incarnation || !runtimeAdmission.revision) return session
    return { ...session, session_incarnation: runtimeAdmission.incarnation, state_revision: runtimeAdmission.revision,
      runtime_state: runtimeAdmission.runtime || { version: 1 as const, kind: 'full' as const, session_id: runtimeAdmission.sessionId!, session_incarnation: runtimeAdmission.incarnation, state_revision: runtimeAdmission.revision, state: 'unavailable' as const,
        reason: runtimeVariablesUnavailable ? 'runtime_evidence_unavailable' as const : runtimeAdmission.terminal ? 'session_terminal' as const : 'snapshot_unavailable' as const, snapshot: null } }
  }, [retainedBrowserReplaySession, runtimeVariablesUnavailable, runtimeAdmission])
  const replayReport = useMemo(() => retainedReplayReport && runtimeVariablesUnavailable
    ? omitUnavailableReplayReport(retainedReplayReport) : retainedReplayReport,
  [retainedReplayReport, runtimeVariablesUnavailable])
  const replayActivity = useMemo(() => runtimeVariablesUnavailable
    ? retainedReplayActivity.map(activity => ({ id: activity.id, kind: activity.kind, timestamp: activity.timestamp,
      success: activity.success, title: 'Runtime evidence unavailable' })) : retainedReplayActivity,
  [retainedReplayActivity, runtimeVariablesUnavailable])
  useEffect(() => {
    if (!runtimeEvidenceUnavailable(retainedBrowserReplaySession, retainedReplayReport)) return
    const sessionId = activeReplaySessionId || retainedBrowserReplaySession?.id || retainedReplayReport?.replay_session_id
    if (sessionId) setUnavailableRuntimeSessionId(sessionId)
  }, [activeReplaySessionId, retainedBrowserReplaySession, retainedReplayReport])
  const beforeDocumentEditRef = useRef<() => void>(() => undefined)
  const auraEnvelopeDraftsRef = useRef<ReturnType<typeof useAuraEnvelopeDrafts> | null>(null)
  const externalDatasetGenerationRef = useRef(0)
  const perSourceDatasetGenerationRef = useRef<Record<number, number>>({})
  const getDatasetGenerationFor = (sourceIndex: number): number =>
    externalDatasetGenerationRef.current + (perSourceDatasetGenerationRef.current[sourceIndex] ?? 0)
  const latestCommittedScriptRef = useRef(script)
  latestCommittedScriptRef.current = script
  const latestJsonDirtyRef = useRef(jsonDirty)
  latestJsonDirtyRef.current = jsonDirty
  const syncLiveJsonInputsRef = useRef<((next: {
    script?: ScriptData
    jsonText?: string
    jsonDirty?: boolean
    parsedScript?: ScriptData
  }) => void) | null>(null)
  const currentAuthoringSourceRef = useRef({ script, jsonText, jsonDirty, invalid: false })
  const setScript = useCallback((update: React.SetStateAction<ScriptData>) => {
    beforeDocumentEditRef.current()
    const nextCommitted = typeof update === 'function' ? update(latestCommittedScriptRef.current) : update
    latestCommittedScriptRef.current = nextCommitted
    editScript(nextCommitted)
    syncLiveJsonInputsRef.current?.({ script: nextCommitted })
    if (!currentAuthoringSourceRef.current.jsonDirty) {
      currentAuthoringSourceRef.current = {
        ...currentAuthoringSourceRef.current,
        script: nextCommitted,
      }
    }
  }, [editScript])
  const editorMountedRef = useRef(false)
  useEffect(() => {
    editorMountedRef.current = true
    return () => {
      editorMountedRef.current = false
    }
  }, [])
  const exportGeneratedTextFile = useCallback(async (
    content: string,
    filename: string,
    savedMessage = `Exported ${filename}.`,
  ): Promise<void> => {
    setError('')
    setSuccess('')
    try {
      const outcome = await downloadTextFile(content, filename)
      if (outcome === 'cancelled') {
        setSuccess('Export cancelled.')
        return
      }
      setSuccess(savedMessage)
    } catch (cause: unknown) {
      setError(getErrorMessage(cause, `Failed to export ${filename}`))
    }
  }, [setError, setSuccess])
  const [replayStartPending, setReplayStartPending] = useState(false)
  const [nativeReplaySessionId, setNativeReplaySessionId] = useState<string | null>(null)
  const [nativeReplayRunning, setNativeReplayRunning] = useState(false)
  const [nativeReplayStarting, rawSetNativeReplayStarting] = useState(false)
  const nativeReplayStartingRef = useRef(false)
  nativeReplayStartingRef.current = nativeReplayStarting
  const setNativeReplayStarting = useCallback((next: boolean) => {
    nativeReplayStartingRef.current = next
    rawSetNativeReplayStarting(next)
  }, [])
  const [nativeReplayReport, setNativeReplayReport] = useState<BrowserReplayReport | null>(null)
  const [nativeReplayUnavailable, setNativeReplayUnavailable] = useState(false)
  const [nativeReplayHarAvailable, setNativeReplayHarAvailable] = useState(false)
  const nativeReplayBusy = nativeReplayStarting || nativeReplayRunning
  const nativeReplaySessionIdRef = useRef<string | null>(null)
  nativeReplaySessionIdRef.current = nativeReplaySessionId
  const nativeReplayRunningRef = useRef(false)
  nativeReplayRunningRef.current = nativeReplayRunning
  const nativeReplayEvidenceUnavailableRef = useRef(false)
  const nativeReplaySessionIdsRef = useRef(new Set<string>())
  const nativeReplayEventsRef = useRef<BrowserReplayEvent[]>([])
  const nativeReplayGroupRef = useRef('')
  const nativeReplayStartedAtRef = useRef('')
  const nativeReplayNotFoundCountRef = useRef(0)
  const currentRunRef = useRef<Omit<DebugRunRecord, 'report'> | null>(null)
  const savedRunsScopeKey = JSON.stringify([projectId || '', scriptId || ''])
  const savedRunsPrevPropsRef = useRef({ projectId, folderId, scriptId, initialScript })
  const savedRunsAsyncScopeRef = useRef(0)
  const savedRunsListSeqRef = useRef(0)
  const savedRunsResetPendingRef = useRef(false)
  const savedRunsResetVersionRef = useRef(0)
  const savedRunsListInvalidatedRef = useRef(false)
  const [savedDebugRunsState, setSavedDebugRunsState] = useState<{
    scopeKey: string
    runs: ScriptDebugSavedRunHeader[]
    loading: boolean
    error: string
  }>(() => ({
    scopeKey: savedRunsScopeKey,
    runs: [],
    loading: false,
    error: '',
  }))
  const [savedDebugRunsNonce, setSavedDebugRunsNonce] = useState(0)
  const [openingSavedRunId, setOpeningSavedRunId] = useState<string | null>(null)
  const openingSavedRunIdRef = useRef<string | null>(null)
  const [deletingSavedRunIds, setDeletingSavedRunIds] = useState<ReadonlySet<string>>(() => new Set())
  const deletingSavedRunIdsRef = useRef<Set<string>>(new Set())
  const [exportingSavedRunKeys, setExportingSavedRunKeys] = useState<ReadonlySet<string>>(() => new Set())
  const exportingSavedRunKeysRef = useRef<Set<string>>(new Set())
  const [openedSavedRun, setOpenedSavedRun] = useState<(ReconstructedSavedDebugRun & {
    scopeKey: string
    openedEditableActionsKey: string | null
    openedLayoutKey: string | null
  }) | null>(null)
  const openedSavedRunRef = useRef(openedSavedRun)
  openedSavedRunRef.current = openedSavedRun
  const openSavedRunSeqRef = useRef(0)
  const [savedRunDiffRecords, setSavedRunDiffRecords] = useState<Record<string, DebugRunRecord>>({})
  const [loadingSavedRunDiffId, setLoadingSavedRunDiffId] = useState<string | null>(null)
  const [savedRunDiffError, setSavedRunDiffError] = useState('')
  const [savedBySessionId, setSavedBySessionId] = useState<Record<string, string>>({})
  const [expiredSaveSessionIds, setExpiredSaveSessionIds] = useState<Record<string, boolean>>({})
  const [savedRunsFocusRequest, setSavedRunsFocusRequest] = useState<{
    id: number
    scopeKey: string
    asyncScope: number
    runId?: string | null
  } | null>(null)
  const savedRunsFocusRequestSeqRef = useRef(0)
  const handleSavedRunsFocusRequestConsumed = useCallback((id: number) => {
    setSavedRunsFocusRequest(prev => (prev && prev.id === id ? null : prev))
  }, [])
  const [summaryHeadingFocusRequestId, setSummaryHeadingFocusRequestId] = useState(0)
  const summaryHeadingFocusRequestIdRef = useRef(0)
  summaryHeadingFocusRequestIdRef.current = summaryHeadingFocusRequestId
  const consumedSummaryFocusRequestIdRef = useRef(0)
  const activeSavedRun =
    openedSavedRun &&
    openedSavedRun.scopeKey === savedRunsScopeKey &&
    !replaying &&
    !nativeReplayBusy &&
    !replayStartPending &&
    !nativeReplayStarting
      ? openedSavedRun
      : null
  const liveEffectiveBrowserReplaySession = nativeReplayStarting ? null : browserReplaySession
  const liveEffectiveReplayReport = nativeReplayStarting ? null : replayReport
  const effectiveBrowserReplaySession = activeSavedRun ? activeSavedRun.session : liveEffectiveBrowserReplaySession
  const effectiveReplayReport = activeSavedRun ? activeSavedRun.report : liveEffectiveReplayReport
  const { setActiveReplaySessionId: setSupportReplaySessionId } = useAdminSupport()
  const supportReplaySessionId = activeSavedRun
    ? activeSavedRun.session.id
    : (activeReplaySessionId || browserReplaySession?.id || nativeReplaySessionId || effectiveReplayReport?.replay_session_id || undefined)
  useEffect(() => {
    setSupportReplaySessionId(supportReplaySessionId)
    return () => setSupportReplaySessionId(undefined)
  }, [setSupportReplaySessionId, supportReplaySessionId])
  const [replayStartRefusal, setReplayStartRefusal] = useState<ReplayStartRefusalRecord | null>(null)
  const replayStartInFlightRef = useRef<object | null>(null)
  const replayStartAttemptRef = useRef<{
    sessionId: string
    terminalObserved: boolean
    awaitingReconciliation: boolean
    notFoundCount: number
  } | null>(null)
  const [replayEditableActionsKey, setReplayEditableActionsKey] = useState<string | null>(null)
  const effectiveReplayEditableActionsKey = activeSavedRun
    ? activeSavedRun.openedEditableActionsKey
    : replayEditableActionsKey
  // Where the replayed script's steps sat, so its evidence still finds them after checks are added.
  const [replayLayoutKey, setReplayLayoutKey] = useState<string | null>(null)
  // The fingerprint of the exact document a replay or debug run was started
  // with: its evidence is current only while the editor holds that document.
  const [replayDocumentFingerprint, setReplayDocumentFingerprint] = useState<string | null>(null)
  // waitingOn is the document a pending Save and debug start waited with for secret status.
  const [replayAfterSave, setReplayAfterSave] = useState<{ options: { startPaused?: boolean; runTo?: ScriptDebugBreakpoint; ignoreBreakpoints?: boolean; iterations?: number; concurrency?: ScriptDebugConcurrencyOptions }; scriptId?: string | null; projectId?: string; waitingOn?: string | null } | null>(null)
  const [concurrencyDialogOpen, setConcurrencyDialogOpen] = useState(false)
  const [concurrencyDialogInitialConfig, setConcurrencyDialogInitialConfig] = useState<ScriptDebugConcurrencyOptions | null>(null)
  const [concurrencyProgress, rawSetConcurrencyProgress] = useState<ScriptDebugConcurrencyProgress | null>(null)
  const concurrencyProgressRef = useRef<ScriptDebugConcurrencyProgress | null>(null)
  concurrencyProgressRef.current = concurrencyProgress
  const setConcurrencyProgress = useCallback((next: ScriptDebugConcurrencyProgress | null) => {
    concurrencyProgressRef.current = next
    rawSetConcurrencyProgress(next)
  }, [])
  const readLiveReplayShortcutRuntime = useCallback(() => {
    const liveReplayDebug = latestStateRef.current.replayDebug
    const session = liveReplayDebug.browserReplaySession
    const run = liveReplayDebug.replaying
    const id = liveReplayDebug.activeReplaySessionId
    const status = session?.status || ''
    return {
      run,
      id,
      session,
      paused: status === 'paused',
      done: Boolean(session && DEBUG_TERMINAL_STATUSES.has(status)),
      nativeBusy: nativeReplayStartingRef.current || nativeReplayRunningRef.current,
      nativeStop: nativeReplayRunningRef.current && Boolean(nativeReplaySessionIdRef.current),
      multi: run && Boolean(
        currentRunRef.current?.concurrency
        || session?.mode === 'concurrency'
        || session?.concurrency
        || concurrencyProgressRef.current,
      ),
    }
  }, [latestStateRef])
  const activeConcurrencyModeRef = useRef(false)
  const replayingRef = useRef(replaying)
  replayingRef.current = replaying
  const browserReplaySessionRef = useRef(browserReplaySession)
  browserReplaySessionRef.current = browserReplaySession
  const concurrencyCursorRef = useRef<{ sessionId: string; eventsAfter: number; logsAfter: number }>({ sessionId: '', eventsAfter: -1, logsAfter: -1 })
  const concurrencyEvidenceRef = useRef<{ sessionId: string; events: BrowserReplayEvent[]; logs: ScriptDebugSession['logs'] }>({ sessionId: '', events: [], logs: [] })
  // The session variables the last debug start sent (replayVariablesKey).
  const [replayRunVariablesKey, setReplayRunVariablesKey] = useState(() => replayVariablesKey(undefined))
  const [focusParameterIdx, setFocusParameterIdx] = useState<number | null>(null)
  const [selectedParameterIdx, setSelectedParameterIdx] = useState<number | null>(null)
  const [dataWorkspaceSection, setRawDataWorkspaceSection] = useState<DataWorkspaceSection>('parameters')
  const [dataWorkspaceUserChoseSection, setDataWorkspaceUserChoseSection] = useState(false)
  const setDataWorkspaceSection = useCallback((section: DataWorkspaceSection) => {
    setDataWorkspaceUserChoseSection(true)
    setRawDataWorkspaceSection(section)
  }, [])
  const [selectedSharedAlias, setSelectedSharedAlias] = useState<string | null>(null)
  const [parameterRawDrafts, setParameterRawDrafts] = useState<Record<string, DatasetRawDraft>>({})
  const [parameterDetailTab, setParameterDetailTab] = useState<ParameterDetailTab>('info')
  const [userChoseParameterDetailTab, setUserChoseParameterDetailTab] = useState(false)
  useEffect(() => {
    setParameterRawDrafts(current => pruneDatasetRawDrafts(current, script.data_sources))
  }, [script.data_sources])
  const { access: dataPoolManageAccess, retry: retryDataPoolManageAccess } = useDataPoolManageAccessState(projectId || undefined)
  // Shared data this unsaved edit changed (data pools created, columns added): the leave prompt names it.
  const savedBaselineJson = baselineJsonRef.current
  const savedDataSources = useMemo(() => savedScriptDataSources(savedBaselineJson), [savedBaselineJson])
  const poolSessionLedger = useScriptPoolSessionLedger({ projectId, scope: scriptId || '', sources: script.data_sources, savedSources: savedDataSources, readSavedSources: () => savedScriptDataSources(baselineJsonRef.current), savedKey: savedBaselineJson, onError: message => { setSuccess(''); setError(message) }, onNotice: message => { setError(''); setSuccess(message) } })
  // Holds the pending selection while the Parameterize choice dialog (File vs Built-in function)
  // is open. Cleared once the user picks a branch.
  const [parameterizeChoice, setParameterizeChoice] = useState<ActionEditorParameterDraft | null>(null)
  const [existingParameterChoice, setExistingParameterChoice] = useState<ActionEditorParameterDraft | null>(null)
  const [jsonOccurrenceReview, setJsonOccurrenceReview] = useState<JsonParameterOccurrenceReviewState | null>(null)
  // Fresh import drafts (no scriptId yet) want the import-review aids expanded for verification;
  // long-lived edits of a saved script collapse them by default to keep the outline focused.
  const [reusableBlocksCollapsed, setReusableBlocksCollapsed] = useState(Boolean(scriptId))
  // How many seed rows the auto_params data source gets. >1 lets each VUser draw a distinct
  // value once the operator fills the extra rows (the first row holds the detected literal).
  const [autoParamSeedRows, setAutoParamSeedRows] = useState(1)
  // The rows selected together, in the outline (Cmd/Ctrl-click, Shift-click)
  // or by the Overview & bulk checkboxes: what Wrap in transaction, Save as
  // block and the row menu act on. Keys are the outline's row keys.
  const [blockSelection, setBlockSelection] = useState<Set<string>>(new Set())
  // A transaction just made in the outline, which opens to show what it wraps.
  // It names the script it was made in, so a later edit (or a closed outline) cannot open another group.
  const [outlineReveal, setOutlineReveal] = useState<{ phase: string; actionIndex: number; script: ScriptDefinition } | null>(null)
  // The outline's row menu (right-click, Shift+F10): where it opened and the rows it acts on.
  const [outlineMenu, setOutlineMenu] = useState<{ point: { x: number; y: number }; keys: string[]; rowKey: string } | null>(null)
  // Naming a transaction: wrapping rows, or renaming one. `returnKey` is the
  // outline row that takes focus back when it closes.
  const [txnNaming, setTxnNaming] = useState<
    | { kind: 'wrap'; keys: string[]; point: { x: number; y: number }; returnKey?: string; opener?: HTMLElement | null }
    | { kind: 'rename'; groupKey: string; point: { x: number; y: number }; returnKey?: string }
    | null
  >(null)
  const [txnRemoving, setTxnRemoving] = useState<{ groupKey: string; point: { x: number; y: number }; returnKey?: string } | null>(null)
  const [showSaveBlockModal, setShowSaveBlockModal] = useState(false)
  const [saveBlockName, setSaveBlockName] = useState('')
  const [saveBlockKind, setSaveBlockKind] = useState('request_group')
  // The rows the outline's row menu saves as a block (null: the selected rows).
  const [saveBlockKeys, setSaveBlockKeys] = useState<string[] | null>(null)
  const [savingBlock, setSavingBlock] = useState(false)
  const isBrowserScript = script.protocol === 'browser'
  const isJmsScript = script.protocol.startsWith('jms')
  const isSoapScript = script.protocol === 'soap'
  // A new draft's only step can be the one the protocol choice seeded; the
  // choice stays open until the author edits or adds a step.
  const canEditProtocol = !scriptId && !script.metadata?.import && (!scriptHasAuthoredActions(script) || isUntouchedProtocolSeed(script))
  // True when editing a saved script (has an id) vs. authoring a brand-new draft. Drives
  // context-aware sidebar emphasis: scaffolding aids lead for new scripts, review/parameter
  // aids lead when editing.
  const isEditingExisting = Boolean(scriptId)
  const duplicateScriptName = Boolean(script.name?.trim()) && (takenScriptNames || []).some(name => name.trim().toLowerCase() === script.name.trim().toLowerCase())
  const scriptPhaseActionRows = useMemo(() => buildScriptPhaseActionRows(script), [script])
  const replayDebuggerController = useScriptReplayDebuggerController({
    browserReplaySession: effectiveBrowserReplaySession,
    debugActionRows: scriptPhaseActionRows,
    expandedReplayEvent,
    replayReport: effectiveReplayReport,
    replaying: replaying || nativeReplayBusy,
    scriptId,
  })
  const {
    debugBreakpoints,
    debugBreakpointsRef,
    debugDetailCollapsed,
    narrowPane: debugNarrowPane,
    debuggerReadinessBtnRef,
    debuggerReadinessOpen,
    debuggerSettingsBtnRef,
    debuggerSettingsOpen,
    debuggerTab,
    selectedDebugRow,
    selectedReplayEvent,
    setDebugBreakpoints,
    setDebugDetailCollapsed,
    setNarrowPane: setDebugNarrowPane,
    setDebuggerBottomTab,
    setDebuggerReadinessOpen,
    setDebuggerSettingsOpen,
    setDebuggerTab,
    setDebugVUserFilter,
  } = replayDebuggerController
  const jsonNavigationController = useScriptJsonNavigationController({
    dslTabActive: false,
    jsonText,
    parameterCandidates,
    script,
  })
  const {
    activeAutoParameterCandidate,
    activeAutoParameterOccurrence,
    activeAutoParameterPath,
    authorCodeFocus,
    authorCodeFocusRef,
    autoParameterSidebarActive,
    jsonLineJumpRequest,
    normalizedAutoParameterOccurrenceIndex,
    outlineActionFilter,
    outlineActionListCollapsed,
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
  } = jsonNavigationController
  // Each document state's selection, breakpoints and unapplied Aura edits,
  // so undo/redo puts them back where that state had them.
  type HistoryContextEntry = {
    script: ScriptData
    focus: typeof authorCodeFocus
    active: number | null
    breakpoints: ScriptDebugBreakpoint[]
    auraDrafts: AuraEnvelopeDraftSnapshot
  }
  const historyContext = useRef<HistoryContextEntry[]>([])
  beforeDocumentEditRef.current = () => {
    const currentScript = latestCommittedScriptRef.current
    const liveFocus = authorCodeFocusRef.current
    const focus = liveFocus
      ? { ...liveFocus, ...(liveFocus.stepPath ? { stepPath: [...liveFocus.stepPath] } : {}) }
      : null
    const breakpoints = debugBreakpointsRef.current.map(bp => ({
      ...bp,
      ...(bp.step_path ? { step_path: [...bp.step_path] } : {}),
    }))
    const entry: HistoryContextEntry = {
      script: currentScript,
      focus,
      active: latestStateRef.current.navigation.activeAction,
      breakpoints,
      auraDrafts: auraEnvelopeDraftsRef.current?.snapshot() ?? {},
    }
    const entries = historyContext.current
    const tail = entries[entries.length - 1]
    if (tail && tail.script === currentScript) {
      entries[entries.length - 1] = entry
      return
    }
    const existingIndex = entries.findIndex(candidate => candidate.script === currentScript)
    if (existingIndex >= 0) entries.splice(existingIndex, 1)
    entries.push(entry)
    if (entries.length > 100) entries.shift()
  }
  // The outline tree: phases, transactions and the steps they measure, with
  // a sub-transaction around one step folded into that step's row.
  const [outlineShowMarkers, setOutlineShowMarkers] = useState(() => {
    try { return window.localStorage.getItem(OUTLINE_MARKERS_STORAGE_KEY) === 'shown' } catch { return false }
  })
  const changeOutlineShowMarkers = (show: boolean) => {
    setOutlineShowMarkers(show)
    try { window.localStorage.setItem(OUTLINE_MARKERS_STORAGE_KEY, show ? 'shown' : 'folded') } catch { /* a viewer convenience only */ }
  }
  const outlineModel = useMemo(
    () => buildOutlineModel(scriptPhaseActionRows, { showMarkers: outlineShowMarkers, transactionSla: script.config.transaction_sla }),
    [outlineShowMarkers, script.config.transaction_sla, scriptPhaseActionRows],
  )
  const outlineNaturalWidthRef = useRef<(() => number) | null>(null)
  const hasSourceTransactionMarkers = useMemo(
    () => scriptPhaseActionRows.some(row => row.action.type === 'source_transaction'),
    [scriptPhaseActionRows],
  )
  const effectiveActionListHideMarkers = !outlineShowMarkers && hasSourceTransactionMarkers
  // The outline filter narrows the rendered rows by name/type/target, and by the
  // names the outline shows (Class.method, a folded sub-transaction's name), so
  // the action list and the outline find the same steps. It does not mutate the
  // script; rows keep their original actionIndex so every row handler
  // (select/move/breakpoint) stays correct over the filtered view.
  const filteredActionRows = useMemo(() => {
    const baseRows = effectiveActionListHideMarkers
      ? scriptPhaseActionRows.filter(row => row.action.type !== 'source_transaction')
      : scriptPhaseActionRows
    const needle = outlineActionFilter.trim().toLowerCase()
    if (!needle) return baseRows
    const byFields = new Set(filterScriptPhaseActionRows(baseRows, outlineActionFilter))
    return baseRows.filter(row => {
      if (byFields.has(row)) return true
      const step = outlineModel.stepsByKey.get(debugSequenceKey(row.phase, row.actionIndex))
      return Boolean(step && [step.label, step.measuredAs?.name].some(text => text?.toLowerCase().includes(needle)))
    })
  }, [effectiveActionListHideMarkers, outlineActionFilter, outlineModel, scriptPhaseActionRows])
  // Per-row transaction band membership (left rail bracketing a transaction's rows).
  const transactionBands = useMemo(() => computeTransactionBands(filteredActionRows), [filteredActionRows])
  // Container actions (http_sequence / control_*) the operator has expanded in the
  // Author outline to reveal their nested sub-requests / steps.
  const editorElementRef = useRef<HTMLDivElement>(null)
  const { updateOwner: updateInspectorFocusOwner, requestFocus: requestDeferredInspectorFocus } = useDeferredScriptInspectorFocus(editorElementRef)
  const bodyFocusFrameRef = useRef<number>(0)
  const bodyFocusAttemptRef = useRef<number>(0)
  const thinkTimeFocusFrameRef = useRef<number>(0)
  const thinkTimeFocusAttemptRef = useRef<number>(0)
  const [pendingBodyFocus, setPendingBodyFocus] = useState<{ scopePath: string; nonce: number } | null>(null)
  const cancelPendingThinkTimeFocus = useCallback(() => {
    thinkTimeFocusAttemptRef.current += 1
    cancelAnimationFrameRef(thinkTimeFocusFrameRef)
  }, [])
  const cancelBodyFocusOnly = useCallback(() => {
    bodyFocusAttemptRef.current += 1
    cancelAnimationFrameRef(bodyFocusFrameRef)
    setPendingBodyFocus(previous => (previous ? null : previous))
  }, [])
  const cancelPendingBodyFocus = useCallback(() => {
    cancelPendingThinkTimeFocus()
    cancelBodyFocusOnly()
  }, [cancelBodyFocusOnly, cancelPendingThinkTimeFocus])
  const requestInspectorFocus = useCallback((focus: AuthorCodeFocus, locate: (panel: HTMLElement) => HTMLElement | null = panel => panel.querySelector('[data-inspector-focus]'), document: ScriptDefinition = script, scroll = false) => {
    cancelPendingBodyFocus()
    const scope = resolveAuthorJsonScope(document, focus)
    if (scope) requestDeferredInspectorFocus({ scriptId, projectId, folderId, initialScript, path: scope.path, action: scope.action }, locate, scroll)
  }, [cancelPendingBodyFocus, folderId, initialScript, projectId, requestDeferredInspectorFocus, script, scriptId])
  const [inspectorFocusSection, setInspectorFocusSection] = useState('request')
  const [inspectorSectionRequest, setInspectorSectionRequest] = useState<{ section: string; seq: number }>({ section: 'request', seq: 0 })
  const requestInspectorSection = useCallback((section: string) => {
    if (section !== 'request') cancelPendingBodyFocus()
    setInspectorFocusSection(section)
    setInspectorSectionRequest(prev => ({ section, seq: prev.seq + 1 }))
  }, [cancelPendingBodyFocus])
  useEffect(() => () => {
    bodyFocusAttemptRef.current += 1
    cancelAnimationFrameRef(bodyFocusFrameRef)
    thinkTimeFocusAttemptRef.current += 1
    cancelAnimationFrameRef(thinkTimeFocusFrameRef)
  }, [])
  useEffect(() => {
    if (!pendingBodyFocus || typeof window === 'undefined') return
    let cancelled = false
    const attempt = ++bodyFocusAttemptRef.current
    let remaining = 24
    const isStale = () => cancelled || attempt !== bodyFocusAttemptRef.current
    const tryFocus = () => {
      const scopeText = editorElementRef.current?.querySelector('.inspector-selection-path small')?.textContent
      if (scopeText && scopeText !== pendingBodyFocus.scopePath) return 'mismatch'
      const bodyRegion = editorElementRef.current?.querySelector<HTMLElement>('.action-editor-panel [aria-label="Request body editor"]')
      const isVisible = Boolean(bodyRegion && !bodyRegion.closest('[hidden]'))
      const focusTarget = isVisible
        ? (bodyRegion?.querySelector<HTMLElement>(
            '.cm-content, textarea[data-testid="codemirror-mock"], .aura-envelope-editor textarea, .multipart-parts-editor input, .body-empty-bar button',
          ) ?? bodyRegion?.querySelector<HTMLElement>('textarea, input, select'))
        : null
      if (isVisible && focusTarget) {
        bodyRegion?.scrollIntoView?.({ block: 'nearest' })
        focusTarget.focus()
        return 'focused'
      }
      return 'pending'
    }
    const scheduleAttempt = () => {
      if (isStale()) return
      if (remaining <= 0) {
        setPendingBodyFocus(null)
        return
      }
      remaining -= 1
      bodyFocusFrameRef.current = window.requestAnimationFrame(() => {
        bodyFocusFrameRef.current = 0
        if (isStale()) return
        const result = tryFocus()
        if (result === 'focused' || result === 'mismatch') {
          setPendingBodyFocus(null)
          return
        }
        scheduleAttempt()
      })
    }
    const initial = tryFocus()
    if (initial === 'focused' || initial === 'mismatch') {
      setPendingBodyFocus(null)
      return
    }
    void loadJsonAuthoringView().then(() => {
      if (isStale()) return
      const loaded = tryFocus()
      if (loaded === 'focused' || loaded === 'mismatch') {
        setPendingBodyFocus(null)
        return
      }
      scheduleAttempt()
    }).catch(() => {
      if (!isStale()) setPendingBodyFocus(null)
    })
    return () => {
      cancelled = true
      cancelAnimationFrameRef(bodyFocusFrameRef)
    }
  }, [pendingBodyFocus])
  const [sourceMappingSubView, setSourceMappingSubView] = useState<'mapping' | 'runtime-archive'>('mapping')
  const [narrowAuthorPane, setNarrowAuthorPane] = useState<'outline' | 'editor' | 'inspector'>('editor')
  useEffect(() => {
    if (narrowAuthorPane === 'inspector') editorElementRef.current?.querySelector<HTMLElement>('.editor-utility-sidebar [data-inspector-focus]')?.focus()
  }, [narrowAuthorPane])
  const [expandedAuthorContainers, setExpandedAuthorContainers] = useState<Set<string>>(() => new Set())
  useEffect(() => {
    if (!authorCodeFocus?.stepPath?.length) return
    const rootKey = debugSequenceKey(authorCodeFocus.phase, authorCodeFocus.actionIndex)
    setExpandedAuthorContainers(previous => {
      const next = new Set(previous)
      next.add(rootKey)
      for (let depth = 1; depth < authorCodeFocus.stepPath!.length; depth++) next.add(`${rootKey}|${authorCodeFocus.stepPath!.slice(0, depth).join('/')}`)
      return next.size === previous.size ? previous : next
    })
  }, [authorCodeFocus])
  const toggleAuthorContainer = useCallback((key: string) => {
    setExpandedAuthorContainers(prev => {
      const next = new Set(prev)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })
  }, [])
  // The flattened, expansion-aware outline rows (containers + their nested children).
  // Collapsed by default, so a script with no expanded containers renders exactly
  // the flat top-level list as before.
  const authorRenderRows = useMemo(
    () => buildDebugRailRenderRows(filteredActionRows, expandedAuthorContainers),
    [filteredActionRows, expandedAuthorContainers],
  )
  const selectedBlockScopes = useMemo(
    () => Array.from(blockSelection)
      .map(key => resolveAuthorJsonScopeByKey(script, key))
      .filter((scope): scope is AuthorJsonScope => Boolean(scope)),
    [blockSelection, script],
  )
  // What the selected rows can be wrapped in (one list's span), or why not.
  const blockWrapTarget = useMemo(() => resolveWrapTarget(script, outlineModel, blockSelection), [blockSelection, outlineModel, script])
  const canWrapBlockSelection = blockSelection.size > 0 && blockWrapTarget.ok
  const blockScopesToSave = useMemo(
    () => saveBlockKeys
      ? saveBlockKeys.map(key => resolveAuthorJsonScopeByKey(script, key)).filter((scope): scope is AuthorJsonScope => Boolean(scope))
      : selectedBlockScopes,
    [saveBlockKeys, script, selectedBlockScopes],
  )
  // Virtualize the Author Action List so a multi-thousand-action import renders only the
  // visible rows instead of one DOM subtree per action.
  const actionListScrollRef = useRef<HTMLDivElement | null>(null)
  const virtualizeActions = authorRenderRows.length > LIST_VIRTUALIZE_THRESHOLD
  const actionListVirtualizer = useVirtualizer({
    count: authorRenderRows.length,
    getScrollElement: () => actionListScrollRef.current,
    estimateSize: () => 45,
    overscan: 12,
  })
  const actionRowsToRender: Array<{ item: DebugRailRenderRow; virtualItem: VirtualItem | null }> = virtualizeActions
    ? actionListVirtualizer.getVirtualItems().map(virtualItem => ({ item: authorRenderRows[virtualItem.index], virtualItem }))
    : authorRenderRows.map(item => ({ item, virtualItem: null }))
  const httpConversionReview = useMemo(
    () => buildBrowserHTTPConversionReview(script, replayReport, browserReplaySession),
    [browserReplaySession, replayReport, script],
  )
  const [httpConversionPreview, setHttpConversionPreview] = useState<BrowserToHTTPPreviewResponse | null>(null)
  const [httpConversionGenerating, setHttpConversionGenerating] = useState(false)
  const [showAllHttpConversionCandidates, setShowAllHttpConversionCandidates] = useState(false)
  const [httpConversionError, setHttpConversionError] = useState('')
	const httpConversionRequestRef = useRef(0)
	const httpConversionBlockingFindings = useMemo(() => {
	  if (!httpConversionPreview) return []
	  const findings = [
		...(httpConversionPreview.review.blocking_findings || []),
		...(httpConversionPreview.governance.blockers || []),
	  ]
	  return findings.filter((finding, index) => findings.findIndex(candidate => (
		candidate.severity === finding.severity
		&& candidate.summary === finding.summary
		&& candidate.action === finding.action
	  )) === index)
	}, [httpConversionPreview])

	useEffect(() => {
	  // A preview is evidence for one exact editable script and replay snapshot.
	  // Invalidate both completed and in-flight results as soon as any source
	  // input changes so a late response cannot be presented as current.
	  httpConversionRequestRef.current += 1
	  setHttpConversionPreview(null)
	  setHttpConversionGenerating(false)
	  setHttpConversionError('')
	}, [activeReplaySessionId, browserReplaySession, projectId, replayReport, script])
  const [workspaceTab, setWorkspaceTab] = useState<WorkbenchMode>(() => {
    if (initialWorkspace) return initialWorkspace
    const routeWorkspace = readHashRouteParam('workspace')
    if (routeWorkspace === 'debug') return 'debug'
    if (routeWorkspace === 'author' || !isEditingExisting || readHashRouteParam('mode') === 'draft') return 'author'
    try {
      const value = window.localStorage.getItem('scriptEditorWorkbenchMode') || window.localStorage.getItem('scriptEditorWorkspaceTab')
      return value === 'debug' ? 'debug' : 'author'
    } catch {
      return 'author'
    }
  })
  useEffect(() => {
    setUserChoseParameterDetailTab(false)
  }, [selectedParameterIdx, workspaceTab])
  const [mountScriptScope] = useState(scriptId)
  const [mountCenterTabFallback, setMountCenterTabFallback] = useState<CenterWorkbenchTabId | null>(() => (
    initialCenterTab === undefined ? normalizeCenterWorkbenchTabId(readHashRouteParam('tab')) : null
  ))
  if (mountCenterTabFallback !== null && (scriptId !== mountScriptScope || initialCenterTab !== undefined)) {
    setMountCenterTabFallback(null)
  }
  const resolvedInitialCenterTab = useMemo(
    () => normalizeCenterWorkbenchTabId(initialCenterTab) ?? (initialCenterTab === undefined ? mountCenterTabFallback : null),
    [initialCenterTab, mountCenterTabFallback],
  )
  const centerTabsStorageKey = useMemo(
    () => `${CENTER_TABS_STORAGE_PREFIX}:${scriptId || 'draft'}`,
    [scriptId],
  )
  const [centerTabsState, setCenterTabsState] = useState<CenterTabsState>(() =>
    activateCenterTabInState(readCenterTabsState(centerTabsStorageKey), resolvedInitialCenterTab),
  )
  const [centerTabsHydratedKey, setCenterTabsHydratedKey] = useState(centerTabsStorageKey)
  const [centerTabPanelElements, setCenterTabPanelElements] = useState<Partial<Record<CenterWorkbenchTabId, HTMLDivElement | null>>>({})
  const [authorOutlineCollapsed, setAuthorOutlineCollapsed] = useState(false)
  const [authorRightSidebarCollapsed, setAuthorRightSidebarCollapsed] = useState(false)
  const [debugDockExpandNonce, setDebugDockExpandNonce] = useState(0)
  const handleImportWorkspaceMaximizedChange = useCallback((maximized: boolean) => {
    setAuthorOutlineCollapsed(maximized)
    setAuthorRightSidebarCollapsed(maximized)
  }, [])
  const [portalScopeVersion, setPortalScopeVersion] = useState(0)
  const importReviewController = useScriptImportReviewController({
    activeCenterTabId: workspaceTab === 'debug' && DEBUG_HIDDEN_CENTER_TABS.has(centerTabsState.activeTabId)
      ? ACTION_LIST_TAB_ID
      : workspaceTab === 'author' && (centerTabsState.activeTabId === BROWSER_REPLAY_TAB_ID || centerTabsState.activeTabId === 'debug-summary' || centerTabsState.activeTabId === SAVED_RUNS_TAB_ID)
        ? ACTION_LIST_TAB_ID
        : centerTabsState.activeTabId,
    editorHistory,
    importBaselineScript,
    onWorkspaceMaximizedChange: handleImportWorkspaceMaximizedChange,
    resetKey: portalScopeVersion,
    script,
  })
  const {
    focusSourceMappingForAction,
    importMetadata,
    importedParameterFileMappings,
    importSummary,
    objectDescriptorReview,
    runtimeSettingParitySummary,
    setShowMetadataJsonDialog,
    sourceReview,
  } = importReviewController
  const savedDebugRuns = savedDebugRunsState.scopeKey === savedRunsScopeKey ? savedDebugRunsState.runs : []
  const savedDebugRunsLoading =
    workspaceTab === 'debug' && savedDebugRunsState.scopeKey === savedRunsScopeKey
      ? savedDebugRunsState.loading
      : false
  const savedDebugRunsError = savedDebugRunsState.scopeKey === savedRunsScopeKey ? savedDebugRunsState.error : ''
  // The script's own documents are fixed tabs, always present in this order
  // (the import, object-descriptor and browser ones when they apply); only the
  // selected action's request body opens and closes as needed.
  const centerTabDescriptors = useMemo<CenterWorkbenchTabDescriptor[]>(() => {
    const descriptors: CenterWorkbenchTabDescriptor[] = [
      { id: ACTION_LIST_TAB_ID, label: 'Action editor', title: 'Action editor', closeable: false },
      { id: SCRIPT_JSON_TAB_ID, label: 'DSL', title: 'DSL', closeable: false },
      { id: 'debug-summary', label: 'Summary', title: 'Debug run summary', closeable: false },
      {
        id: SAVED_RUNS_TAB_ID,
        label: 'Saved runs',
        title: 'Saved debug runs',
        closeable: false,
        badge: scriptId && savedDebugRuns.length > 0 ? savedDebugRuns.length : undefined,
        indicator: Boolean(activeSavedRun),
      },
      ...(isBrowserScript ? [{ id: BROWSER_REPLAY_TAB_ID, label: 'Browser Replay', title: 'Browser Replay Cockpit', closeable: false }] : []),
      { id: 'runtime-settings', label: 'Runtime settings', title: 'Runtime settings', closeable: false },
      { id: 'parameter-data', label: 'Data and parameters', title: 'Data and parameters', closeable: false },
      // The full imported metadata JSON is not a tab: DSL opens it on
      // demand, so its multi-MB read-only editor never mounts unasked.
      ...(importMetadata ? [{ id: 'imported-metadata' as const, label: 'Source Mapping', title: 'Source Mapping', closeable: false }] : []),
      ...(objectDescriptorReview.rows.length > 0 ? [{ id: 'object-descriptors' as const, label: 'Object Descriptors', title: 'Object Descriptors', closeable: false }] : []),
      ...(isBrowserScript ? [{ id: 'http-conversion' as const, label: 'HTTP conversion', title: 'Browser To HTTP Conversion Review', closeable: false }] : []),
    ]
    return descriptors
  }, [activeSavedRun, importMetadata, isBrowserScript, objectDescriptorReview.rows.length, savedDebugRuns.length, scriptId])
  const centerTabDescriptorById = useMemo(() => {
    return new Map(centerTabDescriptors.map(tab => [tab.id, tab]))
  }, [centerTabDescriptors])
  const availableCenterTabIds = useMemo(() => new Set(centerTabDescriptors.map(tab => tab.id)), [centerTabDescriptors])
  const visibleCenterTabs = useMemo(() => [
    ...centerTabDescriptors.filter(tab => !tab.closeable),
    ...centerTabsState.tabs
      .map(tabId => centerTabDescriptorById.get(tabId))
      .filter((tab): tab is CenterWorkbenchTabDescriptor => Boolean(tab?.closeable)),
  ], [centerTabDescriptorById, centerTabDescriptors, centerTabsState.tabs])
  const tabsForWorkspaceMode = useCallback((mode: WorkbenchMode) => {
    const filtered = mode === 'debug'
      ? visibleCenterTabs
        .filter(tab => !DEBUG_HIDDEN_CENTER_TABS.has(tab.id) && (!isBrowserScript || tab.id !== ACTION_LIST_TAB_ID))
        .map(tab => (tab.id === ACTION_LIST_TAB_ID ? { ...tab, label: 'Request/Response', title: 'Request/Response' } : tab))
      : visibleCenterTabs.filter(tab => tab.id !== BROWSER_REPLAY_TAB_ID && tab.id !== 'debug-summary' && tab.id !== SAVED_RUNS_TAB_ID)
    if (filtered.length > 0) return filtered
    const fallbackTabs = centerTabDescriptors.filter(tab => mode !== 'debug' || !DEBUG_HIDDEN_CENTER_TABS.has(tab.id))
    return fallbackTabs.slice(0, 1)
  }, [centerTabDescriptors, isBrowserScript, visibleCenterTabs])
  const currentWorkbenchTabs = useMemo(() => tabsForWorkspaceMode(workspaceTab), [tabsForWorkspaceMode, workspaceTab])
  const effectiveActiveCenterTabId = useMemo(() => {
    const matched = currentWorkbenchTabs.find(tab => tab.id === centerTabsState.activeTabId)
    if (matched) return matched.id
    if (workspaceTab === 'debug' && isBrowserScript) {
      return currentWorkbenchTabs.find(tab => tab.id === BROWSER_REPLAY_TAB_ID)?.id ?? currentWorkbenchTabs[0]?.id ?? ACTION_LIST_TAB_ID
    }
    return currentWorkbenchTabs[0]?.id ?? ACTION_LIST_TAB_ID
  }, [centerTabsState.activeTabId, currentWorkbenchTabs, isBrowserScript, workspaceTab])
  const portalHostElementsRef = useRef<Partial<Record<CenterPortalHostKey, HTMLDivElement>>>({})
  const getPortalHost = useCallback((key: CenterPortalHostKey): HTMLDivElement | null => {
    if (typeof document === 'undefined') return null
    let element = portalHostElementsRef.current[key]
    if (!element) {
      element = document.createElement('div')
      element.className = 'center-tab-portal-host'
      element.dataset.centerPortalHost = key
      portalHostElementsRef.current[key] = element
    }
    return element
  }, [])
  // Mount each fixed center tab document only once the operator visits it, then
  // keep its portal subtree alive in a persistent host across Author <-> Debug switches.
  const [visitedCenterTabIds, setVisitedCenterTabIds] = useState<ReadonlySet<CenterWorkbenchTabId>>(
    () => new Set([effectiveActiveCenterTabId]),
  )
  const [visitedRuntimeModes, setVisitedRuntimeModes] = useState<{ author: boolean; debug: boolean }>(() => ({
    author: effectiveActiveCenterTabId === 'runtime-settings' && workspaceTab === 'author',
    debug: effectiveActiveCenterTabId === 'runtime-settings' && workspaceTab === 'debug',
  }))
  if (!visitedCenterTabIds.has(effectiveActiveCenterTabId)) {
    setVisitedCenterTabIds(new Set([...visitedCenterTabIds, effectiveActiveCenterTabId]))
  }
  if (effectiveActiveCenterTabId === 'runtime-settings' && !visitedRuntimeModes[workspaceTab]) {
    setVisitedRuntimeModes({ ...visitedRuntimeModes, [workspaceTab]: true })
  }
  const isPortalTabMounted = (tabId: CenterWorkbenchTabId) => {
    const descriptor = centerTabDescriptorById.get(tabId)
    return Boolean(descriptor && (descriptor.closeable ? centerTabsState.tabs.includes(tabId) : visitedCenterTabIds.has(tabId)))
  }
  const selectCenterTab = useCallback((tabId: CenterWorkbenchTabId) => {
    if (!availableCenterTabIds.has(tabId)) return
    if (tabId !== ACTION_LIST_TAB_ID) cancelBodyFocusOnly()
    if (tabId !== 'runtime-settings') cancelPendingThinkTimeFocus()
    setNarrowAuthorPane('editor')
    if (workspaceTabRef.current === 'debug') {
      setDebugNarrowPane('editor')
    }
    if (
      (effectiveActiveCenterTabId === 'debug-summary' || effectiveActiveCenterTabId === SAVED_RUNS_TAB_ID) &&
      tabId !== 'debug-summary' &&
      tabId !== SAVED_RUNS_TAB_ID
    ) {
      setDebugDetailCollapsed(false)
    }
    if (tabId !== SAVED_RUNS_TAB_ID) {
      setSavedRunsFocusRequest(null)
    }
    setCenterTabsState(prev => (prev.activeTabId === tabId ? prev : { ...prev, activeTabId: tabId }))
  }, [availableCenterTabIds, cancelBodyFocusOnly, cancelPendingThinkTimeFocus, effectiveActiveCenterTabId, setDebugDetailCollapsed, setDebugNarrowPane])

  useLayoutEffect(() => {
    if (summaryHeadingFocusRequestId === consumedSummaryFocusRequestIdRef.current) return
    if (workspaceTab !== 'debug' || effectiveActiveCenterTabId !== 'debug-summary') {
      consumedSummaryFocusRequestIdRef.current = summaryHeadingFocusRequestId
      return
    }
    const active = typeof document !== 'undefined' ? document.activeElement : null
    if (hasOpenModalDialog() || !isFocusOrphanedOrInactivePanel(active)) {
      consumedSummaryFocusRequestIdRef.current = summaryHeadingFocusRequestId
      return
    }
    const panel = centerTabPanelElements['debug-summary']
    if (!panel || !panel.classList.contains('active') || panel.hasAttribute('hidden')) return
    const headingEl = panel.querySelector<HTMLElement>('.debug-summary-heading h2, h2[tabindex="-1"]')
    if (!headingEl) return
    consumedSummaryFocusRequestIdRef.current = summaryHeadingFocusRequestId
    if (panel.hasAttribute('inert')) {
      panel.removeAttribute('inert')
    }
    headingEl.focus()
  }, [centerTabPanelElements, effectiveActiveCenterTabId, summaryHeadingFocusRequestId, workspaceTab])
  const openCenterTab = useCallback((tabId: CenterWorkbenchTabId) => {
    const descriptor = centerTabDescriptorById.get(tabId)
    if (!descriptor) return
    if (tabId !== ACTION_LIST_TAB_ID) cancelBodyFocusOnly()
    if (tabId !== 'runtime-settings') cancelPendingThinkTimeFocus()
    if (tabId !== SAVED_RUNS_TAB_ID) {
      setSavedRunsFocusRequest(null)
    }
    setCenterTabsState(prev => {
      const tabs = !descriptor.closeable || prev.tabs.includes(tabId) ? prev.tabs : [...prev.tabs, tabId]
      if (tabs === prev.tabs && prev.activeTabId === tabId) return prev
      return { tabs, activeTabId: tabId }
    })
  }, [cancelBodyFocusOnly, cancelPendingThinkTimeFocus, centerTabDescriptorById])
  const requestThinkTimeSectionFocus = useCallback(() => {
    if (typeof window === 'undefined') return
    cancelPendingThinkTimeFocus()
    const attempt = thinkTimeFocusAttemptRef.current
    const step = (remaining: number) => {
      thinkTimeFocusFrameRef.current = 0
      if (attempt !== thinkTimeFocusAttemptRef.current || workspaceTabRef.current !== 'author') return
      const host = getPortalHost('runtime-settings:author')
      if (host && host.isConnected && !host.closest('[hidden]')) {
        if (focusRuntimeSettingControl(host, ['think_time'])) return
        const panel = host.querySelector<HTMLElement>('.config-panel')
        const fallback = panel?.querySelector<HTMLElement>('input, select, button')
        if (fallback && !fallback.closest('[hidden]')) {
          fallback.focus()
          return
        }
      }
      if (remaining > 0) {
        thinkTimeFocusFrameRef.current = window.requestAnimationFrame(() => step(remaining - 1))
        return
      }
      editorElementRef.current?.querySelector<HTMLElement>('[role="tab"][aria-selected="true"]')?.focus?.()
    }
    thinkTimeFocusFrameRef.current = window.requestAnimationFrame(() => step(30))
  }, [cancelPendingThinkTimeFocus, getPortalHost])
  const selectDebugParameter = useCallback((parameterName: string) => {
    setSelectedOutlineParameterName(parameterName)
    setDebugDetailCollapsed(false)
    setDebuggerTab('variables')
  }, [setSelectedOutlineParameterName, setDebugDetailCollapsed, setDebuggerTab])
  const closeCenterTab = useCallback((tabId: CenterWorkbenchTabId) => {
    if (!centerTabDescriptorById.get(tabId)?.closeable) return
    if (tabId === 'debug-summary') setDebugDetailCollapsed(false)
    setCenterTabPanelElements(prev => prev[tabId] ? { ...prev, [tabId]: null } : prev)
    setVisitedCenterTabIds(prev => {
      if (!prev.has(tabId)) return prev
      const next = new Set(prev)
      next.delete(tabId)
      return next
    })
    setCenterTabsState(prev => {
      if (!prev.tabs.includes(tabId)) return prev
      const nextTabs = prev.tabs.filter(candidate => candidate !== tabId)
      const fallbackTabId = isBrowserScript ? BROWSER_REPLAY_TAB_ID : ACTION_LIST_TAB_ID
      const activeTabId = prev.activeTabId === tabId ? fallbackTabId : prev.activeTabId
      return { tabs: nextTabs.length > 0 ? nextTabs : [fallbackTabId, SCRIPT_JSON_TAB_ID], activeTabId }
    })
  }, [centerTabDescriptorById, isBrowserScript, setDebugDetailCollapsed])
  const setCenterTabPanelElement = useCallback((tabId: CenterWorkbenchTabId, element: HTMLDivElement | null) => {
    if (tabId !== ACTION_LIST_TAB_ID && tabId !== 'debug-summary') return
    setCenterTabPanelElements(prev => {
      if (prev[tabId] === element) return prev
      return { ...prev, [tabId]: element }
    })
  }, [])
  // "Deep scan (server)" runs the backend parameterization engine over the saved script.
  const [serverParameterization, setServerParameterization] = useState<(Parameterization & { note?: string }) | null>(null)
  const serverParameterizationDialogRef = useRef<HTMLDivElement | null>(null)
  const saveBlockDialogRef = useRef<HTMLDivElement | null>(null)
  const closeServerParameterizationDialog = useCallback(() => setServerParameterization(null), [])
  const closeSaveBlockDialog = useCallback(() => {
    if (!savingBlock) { setShowSaveBlockModal(false); setSaveBlockKeys(null) }
  }, [savingBlock])
  useModalDialog({
    dialogRef: serverParameterizationDialogRef,
    enabled: Boolean(serverParameterization),
    onClose: closeServerParameterizationDialog,
  })
  useModalDialog({
    dialogRef: saveBlockDialogRef,
    enabled: showSaveBlockModal,
    onClose: closeSaveBlockDialog,
  })
  const [deepScanning, setDeepScanning] = useState(false)
  const [dismissedWarningIndexes, setDismissedWarningIndexes] = useState<number[]>([])
  useEffect(() => {
    setDismissedWarningIndexes([])
  }, [warnings])
  const visibleWarnings = useMemo(
    () => warnings.map((warning, index) => ({ warning, index })).filter(({ index }) => !dismissedWarningIndexes.includes(index)),
    [dismissedWarningIndexes, warnings],
  )
  // Author outline rail width. null = fit content (CSS fit-content default) until
  // the user drags it, after which a fixed px is remembered.
  const authorRailRef = useRef<HTMLDivElement | null>(null)
  const [authorRailWidth, setAuthorRailWidth] = useState<number | null>(() => {
    try { const val = window.localStorage.getItem('authorRailWidth'); const n = val ? parseInt(val, 10) : NaN; return Number.isFinite(n) ? n : null } catch { return null }
  })
  const [authorRailResizing, setAuthorRailResizing] = useState(false)
  const authorUtilityRef = useRef<HTMLElement | null>(null)
  const [authorUtilityWidth, setAuthorUtilityWidth] = useState<number | null>(() => {
    try {
      const value = Number(window.localStorage.getItem('authorUtilityWidth'))
      return Number.isFinite(value) && value >= 220 ? value : null
    } catch { return null }
  })
  const [authorUtilityResizing, setAuthorUtilityResizing] = useState(false)
  const [authorUtilityActualWidth, setAuthorUtilityActualWidth] = useState<number | null>(null)
  const [authorUtilityMaxWidth, setAuthorUtilityMaxWidth] = useState(() => Math.max(220, Math.round(window.innerWidth / dashboardZoom() - 360)))

  useEffect(() => {
    try {
      window.localStorage.setItem('scriptEditorWorkbenchMode', workspaceTab)
    } catch { /* storage may be unavailable */ }
  }, [workspaceTab])
  const isParameterDataTabActive = effectiveActiveCenterTabId === 'parameter-data'
  const prevAutoCollapseTabRef = useRef<CenterWorkbenchTabId>(effectiveActiveCenterTabId)
  useEffect(() => {
    if (prevAutoCollapseTabRef.current === effectiveActiveCenterTabId) return
    prevAutoCollapseTabRef.current = effectiveActiveCenterTabId
    if (workspaceTab !== 'author') return
    if (effectiveActiveCenterTabId !== 'parameter-data' && effectiveActiveCenterTabId !== 'imported-metadata') return
    const width = editorElementRef.current?.clientWidth ?? 0
    if (width > 0 && width <= 1200) {
      setAuthorOutlineCollapsed(true)
    }
  }, [effectiveActiveCenterTabId, workspaceTab])
  const parameterMergeSummary = useMemo(() => summarizeParameterSourceMerge(script), [script])
  useEffect(() => {
    if (!isParameterDataTabActive) return
    const parameterCount = script.parameters?.length || 0
    setSelectedParameterIdx(previous => {
      if (previous !== null && previous >= 0 && previous < parameterCount) return previous
      return parameterCount > 0 ? 0 : null
    })
  }, [isParameterDataTabActive, script.parameters])
  useEffect(() => {
    if (focusParameterIdx === null || focusParameterIdx === undefined) return
    if (!script.parameters?.[focusParameterIdx]) return
    setSelectedParameterIdx(focusParameterIdx)
  }, [focusParameterIdx, script.parameters])
  // A Script JSON draft applied over the structured script cannot say where
  // the steps it adds or removes moved: unapplied Aura edits, keyed by a
  // step's place, are then held stale rather than left on whichever step now
  // holds that place.
  // setScript records the pre-edit state for undo first, so the drafts are
  // detached only after that record holds them unorphaned: undoing the apply
  // gives them back to the steps they were typed on.
  const syncJsonDataSourcesRef = useRef<((next: ScriptData) => void) | null>(null)
  const setScriptFromJsonDraft = useCallback((update: React.SetStateAction<ScriptData>) => {
    const drafts = auraEnvelopeDraftsRef.current
    const currentCommitted = latestCommittedScriptRef.current
    const relaid = typeof update !== 'function' && update !== currentCommitted && Boolean(drafts?.hasPending()) && scriptStepLayout(update) !== scriptStepLayout(currentCommitted)
    if (typeof update !== 'function' && update !== currentCommitted) {
      syncJsonDataSourcesRef.current?.(update)
    }
    setScript(update)
    if (relaid) drafts?.detach()
  }, [setScript])
  const {
    applyJsonDraft: handleApplyJsonDraft,
    changeJsonDraft: handleCodePaneChange,
    commitJsonDraft,
    currentScript: currentDraftScript,
    formatJsonDraft: handleFormatJsonDraft,
    formattedScriptJson,
    getLatestFormattedJson,
    parseMessage: jsonParseMessage,
    resetJsonDraft: handleResetJsonDraft,
    resolveCurrentScript,
    status: jsonStatus,
    statusMessage: jsonStatusMessage,
    syncLiveJsonInputs,
  } = useScriptJsonDraftController({
    dslTabActive: effectiveActiveCenterTabId === SCRIPT_JSON_TAB_ID,
    formattedForScript,
    jsonDirty,
    jsonText,
    onInvalidDraft: () => setDebuggerBottomTab('problems'),
    onSyncLiveDraft: live => {
      latestJsonDirtyRef.current = live.jsonDirty
      currentAuthoringSourceRef.current = live
    },
    script,
    setError,
    setJsonDirty,
    setJsonText,
    setScript: setScriptFromJsonDraft,
    setSuccess,
  })
  syncLiveJsonInputsRef.current = syncLiveJsonInputs
  const resolveActiveJsonText = () => (currentAuthoringSourceRef.current.jsonDirty ? currentAuthoringSourceRef.current.jsonText : formatScriptJsonCached(latestCommittedScriptRef.current))
  const needsEagerCanonicalJson = effectiveActiveCenterTabId === SCRIPT_JSON_TAB_ID
    || showSavedDiff
    || validating
    || saving
    || replayStartRefusal !== null
    || replayDocumentFingerprint !== null
    || replayAfterSave !== null
  const canonicalScriptJson = useMemo(
    () => (needsEagerCanonicalJson ? formatScriptJsonCached(script) : ''),
    [needsEagerCanonicalJson, script],
  )
  currentAuthoringSourceRef.current = { script: currentDraftScript, jsonText, jsonDirty, invalid: Boolean(jsonParseMessage) }
  const isSourceDraftPending = useCallback(
    () => latestJsonDirtyRef.current || currentAuthoringSourceRef.current.jsonDirty || currentAuthoringSourceRef.current.invalid,
    [],
  )
  const structuralEditBlockMessage = useCallback(
    () => (isSourceDraftPending() ? 'Apply or reset your Source changes first, then change the steps.' : null),
    [isSourceDraftPending],
  )
  // A structural edit rewrites the Source pane, which would lose an unapplied draft.
  const structuralEditBlocked = useCallback(() => {
    const message = structuralEditBlockMessage()
    if (!message) return false
    setError(message)
    return true
  }, [structuralEditBlockMessage, setError])
  // Serializing the whole editable draft is O(script size); memoize it so the
  // debug workspace does not re-stringify the entire script on every render
  // (replay progress events, keystrokes, breakpoint toggles).
  const currentEditableActionsKey = useMemo(
    () => {
      if (workspaceTab !== 'debug' && effectiveReplayEditableActionsKey === null) return null
      const actionsKey = currentCorrelationEditableActionsKey(currentDraftScript, jsonDirty, jsonParseMessage)
      return actionsKey === null
        ? null
        : JSON.stringify({
          project_id: projectId ?? currentDraftScript.project_id ?? null,
          script_id: scriptId ?? currentDraftScript.id ?? null,
          actions_key: actionsKey,
        })
    },
    [workspaceTab, effectiveReplayEditableActionsKey, currentDraftScript, jsonDirty, jsonParseMessage, projectId, scriptId],
  )
  const openImportedDataSourceReview = useCallback((sourceName?: string | null) => {
    openCenterTab('parameter-data')
    setNarrowAuthorPane('editor')
    const sourceIndex = findDataSourceIndexByName(script.data_sources, sourceName)
    if (sourceIndex !== null) {
      setDataWorkspaceSection('datasets')
      setOpenDataEditor(sourceIndex)
    }
    const parameterIndex = findFirstParameterIndexByDataSource(script.parameters, sourceName)
    if (parameterIndex !== null) {
      setFocusParameterIdx(parameterIndex)
      setSelectedParameterIdx(parameterIndex)
    }
  }, [openCenterTab, script.data_sources, script.parameters, setDataWorkspaceSection, setOpenDataEditor])
  const usesWebSocketSteps = useMemo(() => scriptUsesWebSocketSteps(script), [script])
  const runtimeSettingsController = useScriptRuntimeSettingsController({
    onOpenRuntimeTab: () => { openCenterTab('runtime-settings'); setNarrowAuthorPane('editor') },
    protocol: script.protocol,
    webSocketSteps: usesWebSocketSteps,
    setOpenSections,
  })
  const {
    activeHTTPTransportTab,
    activeSection: activeRuntimeSettingsSection,
    openImportedRuntimeSettings,
    selectHTTPTransportTab: setActiveHTTPTransportTab,
    selectSection: selectRuntimeSettingsSection,
  } = runtimeSettingsController
  const companionResetKey = String(portalScopeVersion)
  const runtimeCompanion = useRuntimeSettingsCompanionState(
    companionResetKey,
    effectiveActiveCenterTabId === 'runtime-settings' || effectiveActiveCenterTabId === 'parameter-data',
    workspaceTab,
  )
  const { setAuthorMode: setAuthorCompanionMode } = runtimeCompanion
  const companionAgentSession = useScriptCompanionAgentSession(companionResetKey, projectId)
  const [dslCursorContext, setDslCursorContext] = useState<DslCursorContext | null>(null)
  const [focusedActionField, setFocusedActionField] = useState<{ path: string; nested: boolean; actionType?: string } | null>(null)
  const [bodyTemplateToken, setBodyTemplateToken] = useState<string | null>(null)
  const [focusedDataField, setFocusedDataField] = useState<{ kind: 'parameter' | 'data_source'; name: string; draft?: boolean } | null>(null)
  const [focusedDebugOption, setFocusedDebugOption] = useState<string | null>(null)
  const [helpFocusCue, setHelpFocusCue] = useState<{ label: string; tabId: CenterWorkbenchTabId } | null>(null)
  const [selectedSourceMapping, setSelectedSourceMapping] = useState<SourceReviewMapping | null>(null)
  const importedRuntimeFiles = useMemo(() => readImportedRuntimeFiles(script.metadata?.import), [script.metadata?.import])
  const hasSourceMappingRuntimeArchive = hasImportedRuntimeArchive(
    Object.keys(importedRuntimeFiles).length,
    script.config?.run_logic,
  )
  const effectiveSourceMappingViewMode: 'mapping' | 'runtime-archive' =
    hasSourceMappingRuntimeArchive && sourceMappingSubView === 'runtime-archive'
      ? 'runtime-archive'
      : 'mapping'
  const [lastContextualPortalScope, setLastContextualPortalScope] = useState(portalScopeVersion)
  if (lastContextualPortalScope !== portalScopeVersion) {
    setLastContextualPortalScope(portalScopeVersion)
    if (selectedSourceMapping !== null) setSelectedSourceMapping(null)
    if (sourceMappingSubView !== 'mapping') setSourceMappingSubView('mapping')
    if (helpFocusCue !== null) setHelpFocusCue(null)
  }
  if (!sourceReview && selectedSourceMapping !== null) {
    setSelectedSourceMapping(null)
  }
  if (!hasSourceMappingRuntimeArchive && sourceMappingSubView !== 'mapping') {
    setSourceMappingSubView('mapping')
  }
  const selectJsonDetailsTab = useCallback(() => {
    setScriptJsonSidebarTab(current => (current === 'help' || current === 'agent' ? current : 'details'))
  }, [setScriptJsonSidebarTab])
  const selectOutlineParameter = useCallback((parameterName: string) => {
    setNarrowAuthorPane('editor')
    setDebugNarrowPane('editor')
    setAuthorRightSidebarCollapsed(false)
    setSelectedOutlineParameterName(parameterName)
    setShowFullScriptJson(true)
    setDebugDetailCollapsed(false)
    setDebuggerTab('variables')
    // Show the selected parameter's details in the Parameter companion page.
    setParameterPaneShowAuto(false)
    setAuthorCompanionMode('primary')
    setScriptJsonSidebarTab('auto-params')
    openCenterTab(SCRIPT_JSON_TAB_ID)
  }, [openCenterTab, setAuthorCompanionMode, setParameterPaneShowAuto, setScriptJsonSidebarTab, setSelectedOutlineParameterName, setShowFullScriptJson, setDebugDetailCollapsed, setDebuggerTab, setAuthorRightSidebarCollapsed, setDebugNarrowPane])
  const [assistantChangeLog, setAssistantChangeLog] = useState<AssistantChangeLogItem[]>([])
  const [authoringComponents, setAuthoringComponents] = useState<AuthoringComponent[]>([])
  const [, setComponentLibraryStatus] = useState<'loading' | 'ready' | 'error'>('loading')
  const [validationEvidence, setValidationEvidence] = useState<ValidationEvidence | null>(null)
  const [validationReplayPreflight, setValidationReplayPreflight] = useState<ReplayPreflight | null>(null)
  // Test data may change a linked data pool; closing it reads them again.
  const [dataPoolRefreshKey, setDataPoolRefreshKey] = useState(0)
  // The linked data pools, read again when Checks & readiness opens, a
  // Recheck runs or Test data closes, say which rows each linked dataset
  // reads and refuse a missing, archived or empty one, whichever preflight
  // is shown; a stored one keeps its own verdict only until they are read again.
  const { pools: replayLinkedDataPools, refresh: refreshReplayPools, withChecks: withLinkedDataPoolChecks } = useScriptReplayDataPools(currentDraftScript, projectId, debuggerReadinessOpen, dataPoolRefreshKey, validationReplayPreflight, browserReplaySession?.id)
  // Whether a debug start's response set it rather than a check; it then
  // describes the document and session variables that run started with, as
  // the run's own preflight does (a check's binding covers both).
  const [validationPreflightFromRun, setValidationPreflightFromRun] = useState(false)
  const [validationSidebarResult, setValidationSidebarResult] = useState<ValidationSidebarResult | null>(null)
  const unboundValidationInputKeyRef = useRef<string | null>(null)
  const computeUnboundValidationKeyRef = useRef<() => string>(() => '')
  const currentAuthoringRevisionRef = useRef('')
  const validationContextRef = useRef('')
  const replayVariablesTextRef = useRef(replayOptions.variablesText)
  replayVariablesTextRef.current = replayOptions.variablesText
  const saveRequestRef = useRef(0)
  const saveInFlightScopeRef = useRef<object | null>(null)
  // A create landed in this editor and the page is opening the saved script.
  const savedScriptOpeningRef = useRef(false)
  const [savedScriptOpening, setSavedScriptOpening] = useState(false)
  // The save running for the current editor scope: a second request (Save
  // changes in the leave prompt, while Save is still running) shares its
  // outcome instead of being refused.
  const runningSaveRef = useRef<{ scope: object; outcome: Promise<boolean>; result: { laterEdits: boolean; queuedForApproval?: boolean } } | null>(null)
  const pendingParameterDataCellEditsRef = useRef(new Map<string, PendingParameterDataCellEdit>())
  const pendingParameterDataCellEditOwnersRef = useRef(new Map<string, symbol>())
  const parameterDataEditGenerationRef = useRef(0)
  const fieldDraftEditGenerationRef = useRef(0)
  const catalogFieldDrafts = useCatalogFieldDrafts(currentDraftScript, () => {
    parameterDataEditGenerationRef.current += 1
    fieldDraftEditGenerationRef.current += 1
  })
  // Aura envelope Parameters/Context JSON typed but not applied: resolved into
  // the body on save as catalog field text is, never dropped silently.
  // Its keys are places in the structured script: a Script JSON draft that
  // adds or removes steps holds every draft stale until applied and discarded.
  const auraEnvelopeDrafts = useAuraEnvelopeDrafts(currentDraftScript, () => {
    parameterDataEditGenerationRef.current += 1
    fieldDraftEditGenerationRef.current += 1
  }, script, () => latestCommittedScriptRef.current)
  auraEnvelopeDraftsRef.current = auraEnvelopeDrafts
  const clearCatalogOnlyFieldDrafts = catalogFieldDrafts.clear
  const clearAuraEnvelopeDrafts = auraEnvelopeDrafts.clear
  const restoreAuraEnvelopeDrafts = auraEnvelopeDrafts.restore
  const clearCatalogFieldDrafts = useCallback(() => {
    clearCatalogOnlyFieldDrafts()
    clearAuraEnvelopeDrafts()
  }, [clearAuraEnvelopeDrafts, clearCatalogOnlyFieldDrafts])
  const pendingFieldDraftCount = catalogFieldDrafts.count + auraEnvelopeDrafts.count
  const fieldDraftProblem = catalogFieldDrafts.problem || auraEnvelopeDrafts.problem
  const getCatalogFieldDraftProblem = catalogFieldDrafts.getProblem
  const getAuraEnvelopeDraftProblem = auraEnvelopeDrafts.getProblem
  const getLiveFieldDraftProblem = useCallback(
    (targetScript: ScriptData, livePlacedOn: ScriptData = latestCommittedScriptRef.current) => (
      getCatalogFieldDraftProblem(targetScript) || getAuraEnvelopeDraftProblem(targetScript, livePlacedOn)
    ),
    [getAuraEnvelopeDraftProblem, getCatalogFieldDraftProblem],
  )
  const catalogResourceRef = useRef({ scriptId, projectId, folderId })
  const [pendingParameterDataCellEditCount, setPendingParameterDataCellEditCount] = useState(0)
  const [pendingParameterDataCellEditRevision, setPendingParameterDataCellEditRevision] = useState(0)
  const [parameterDataCellGlobalResetToken, setParameterDataCellGlobalResetToken] = useState(0)
  const [parameterDataCellResetTokens, setParameterDataCellResetTokens] = useState<Record<number, number>>({})
  const stageParameterDataCellEdit = useCallback((change: ParameterDataCellDraftChange, ownerToken?: symbol) => {
    const key = parameterDataCellEditKey(change)
    const edits = pendingParameterDataCellEditsRef.current
    const owners = pendingParameterDataCellEditOwnersRef.current
    const previous = edits.get(key)
    const previousOwner = owners.get(key)
    const previousSize = edits.size
    if (change.value === null) {
      if (
        ownerToken !== undefined
        && previousOwner !== undefined
        && previousOwner !== ownerToken
      ) {
        return
      }
      owners.delete(key)
      if (!edits.delete(key)) return
      parameterDataEditGenerationRef.current += 1
    } else {
      if (ownerToken !== undefined) owners.set(key, ownerToken)
      else owners.delete(key)
      if (previous && previous.value === change.value) {
        return
      }
      edits.set(key, { ...change, value: change.value })
      parameterDataEditGenerationRef.current += 1
    }
    if (edits.size !== previousSize) setPendingParameterDataCellEditCount(edits.size)
    setPendingParameterDataCellEditRevision(rev => rev + 1)
  }, [])
  const clearPendingParameterDataCellEdits = useCallback(() => {
    externalDatasetGenerationRef.current += 1
    setParameterDataCellGlobalResetToken(token => token + 1)
    pendingParameterDataCellEditOwnersRef.current.clear()
    if (pendingParameterDataCellEditsRef.current.size === 0) return
    pendingParameterDataCellEditsRef.current.clear()
    setPendingParameterDataCellEditCount(0)
    setPendingParameterDataCellEditRevision(rev => rev + 1)
  }, [])
  // pendingParameterDataCellEditCount re-renders when staged cells change, so this reads them fresh.
  const hasPendingCellEditsFor = (sourceIndex: number) => {
    for (const edit of pendingParameterDataCellEditsRef.current.values()) if (edit.sourceIndex === sourceIndex) return true
    return false
  }
  const clearPendingCellEditsFor = useCallback((sourceIndex: number) => {
    perSourceDatasetGenerationRef.current[sourceIndex] = (perSourceDatasetGenerationRef.current[sourceIndex] ?? 0) + 1
    const edits = pendingParameterDataCellEditsRef.current
    const owners = pendingParameterDataCellEditOwnersRef.current
    let removed = false
    for (const [key, edit] of edits) {
      if (edit.sourceIndex === sourceIndex) {
        edits.delete(key)
        owners.delete(key)
        removed = true
      }
    }
    if (removed) {
      setPendingParameterDataCellEditCount(edits.size)
      setPendingParameterDataCellEditRevision(rev => rev + 1)
    }
    setParameterDataCellResetTokens(prev => ({ ...prev, [sourceIndex]: (prev[sourceIndex] ?? 0) + 1 }))
  }, [])
  const ownSavedEditorEchoRef = useRef<{
    id: string
    projectId?: string
    folderId: string | null
    documentKey: string
    submitted: ScriptData
    baseline: ScriptAuthoringBaseline | null
  } | null>(null)
  // Tracks which { scriptId, projectId, folderId } owns baselineJsonRef.current so
  // onHydrate never treats an earlier script's baseline JSON as an equivalent echo.
  const currentBaselineOwner = {
    scriptId: scriptId || undefined,
    projectId,
    folderId: folderId ?? null,
  }
  const currentBaselineOwnerRef = useRef(currentBaselineOwner)
  currentBaselineOwnerRef.current = currentBaselineOwner
  const hydratedBaselineOwnerRef = useRef<{ scriptId?: string; projectId?: string; folderId: string | null } | null>(
    initialRetainedDraft || initialScript ? currentBaselineOwner : null,
  )
  // The document a guided repair saved and the editor adopted, with the
  // apply's check and notice: the page's echo of that save keeps both.
  const repairAdoptedEchoRef = useRef<{ documentKey: string } | null>(null)
  // Serialized once per initialScript object, not again on every edit.
  const initialScriptDocumentKey = useMemo(
    () => (initialScript ? formatScriptJsonOnce(initialScript, formatScriptJsonCached(initialScript)) : null),
    [initialScript],
  )
  const initialAuthoringEtag = initialAuthoring?.etag ?? null
  const editorOwnsSavedEcho = matchesSavedEditorEcho(
    ownSavedEditorEchoRef.current,
    scriptId,
    projectId,
    folderId,
    initialAuthoringEtag,
    initialScriptDocumentKey,
  )
  if (
    savedRunsPrevPropsRef.current.projectId !== projectId
    || savedRunsPrevPropsRef.current.folderId !== folderId
    || savedRunsPrevPropsRef.current.scriptId !== scriptId
    || savedRunsPrevPropsRef.current.initialScript !== initialScript
  ) {
    const sameResource =
      savedRunsPrevPropsRef.current.projectId === projectId
      && savedRunsPrevPropsRef.current.folderId === folderId
      && savedRunsPrevPropsRef.current.scriptId === scriptId
    const isInitialHydration =
      sameResource && savedRunsPrevPropsRef.current.initialScript == null && initialScript != null
    const sameScriptSaveEcho = sameResource && editorOwnsSavedEcho
    savedRunsPrevPropsRef.current = { projectId, folderId, scriptId, initialScript }
    if (!isInitialHydration && !sameScriptSaveEcho) {
      savedRunsAsyncScopeRef.current += 1
      savedRunsResetVersionRef.current += 1
      openSavedRunSeqRef.current += 1
      openingSavedRunIdRef.current = null
      deletingSavedRunIdsRef.current.clear()
      exportingSavedRunKeysRef.current.clear()
      savedRunsResetPendingRef.current = true
      if (sameResource) {
        savedRunsListInvalidatedRef.current = true
      }
    }
  }
  const isInitialScriptHydrated = !isEditingExisting || Boolean(
    initialScript
    && (editorOwnsSavedEcho || (hydratedScriptScope.scriptId === scriptId && hydratedScriptScope.initialScript === initialScript)),
  )
  const prevCenterTabsStorageKeyRef = useRef(centerTabsStorageKey)
  useEffect(() => {
    if (prevCenterTabsStorageKeyRef.current === centerTabsStorageKey) return
    prevCenterTabsStorageKeyRef.current = centerTabsStorageKey
    // Saving a draft in place migrates its open tabs/active tab to the new
    // scriptId storage key instead of snapping back to default tabs.
    // Navigating between scripts keeps a URL-requested center tab active.
    if (!editorOwnsSavedEcho) {
      setCenterTabsState(activateCenterTabInState(readCenterTabsState(centerTabsStorageKey), resolvedInitialCenterTab))
      setNarrowAuthorPane('editor')
      setDebugNarrowPane('editor')
    }
    setCenterTabsHydratedKey(centerTabsStorageKey)
  }, [centerTabsStorageKey, editorOwnsSavedEcho, resolvedInitialCenterTab, setDebugNarrowPane])
  useEffect(() => {
    setCenterTabsState(prev => {
      const keepUnhydratedTab = !isInitialScriptHydrated && Boolean(resolvedInitialCenterTab) && prev.activeTabId === resolvedInitialCenterTab
      const nextTabs = [
        ACTION_LIST_TAB_ID,
        SCRIPT_JSON_TAB_ID,
        ...prev.tabs.filter(tabId =>
          tabId !== ACTION_LIST_TAB_ID
          && tabId !== SCRIPT_JSON_TAB_ID
          && (availableCenterTabIds.has(tabId) || (!isInitialScriptHydrated && tabId === resolvedInitialCenterTab)),
        ),
      ]
      // A fixed tab is active without being in the open list; any tab this
      // script offers may stay active. While an existing script is still loading
      // or hydrating, preserve the deep-linked tab until capabilities settle.
      const activeTabId = availableCenterTabIds.has(prev.activeTabId) || keepUnhydratedTab
        ? prev.activeTabId
        : ACTION_LIST_TAB_ID
      if (activeTabId === prev.activeTabId && nextTabs.length === prev.tabs.length && nextTabs.every((tabId, index) => tabId === prev.tabs[index])) {
        return prev
      }
      return { tabs: nextTabs, activeTabId }
    })
  }, [availableCenterTabIds, isInitialScriptHydrated, resolvedInitialCenterTab])
  useEffect(() => {
    if (centerTabsHydratedKey !== centerTabsStorageKey || !isInitialScriptHydrated) return
    try {
      window.localStorage.setItem(centerTabsStorageKey, JSON.stringify(centerTabsState))
    } catch { /* storage may be unavailable */ }
  }, [centerTabsHydratedKey, centerTabsState, centerTabsStorageKey, isInitialScriptHydrated])
  const sandboxSeedScope = JSON.stringify([projectId || '', scriptId || initialScriptDocumentKey || ''])
  const sandboxSeedScopeRef = useRef(sandboxSeedScope)
  useEffect(() => {
    if (sandboxSeedScopeRef.current === sandboxSeedScope) return
    sandboxSeedScopeRef.current = sandboxSeedScope
    // A saved draft is still the same editor session. Navigating to a different
    // script or project must never reuse its explicit input data or session overrides.
    if (!editorOwnsSavedEcho) setReplayOptions(previous => previous.liveTableSeedsText || previous.runtimeOverrides ? { ...previous, liveTableSeedsText: '', runtimeOverrides: undefined } : previous)
  }, [editorOwnsSavedEcho, sandboxSeedScope, setReplayOptions])
  const editorResourceScopeRef = useRef({ projectId, folderId, scriptId, initialScript })
  const editorResourceScopeVersionRef = useRef(0)
  // The create intent belongs to the draft this editor opened in its project
  // (AUTH-1): a folder change or a retry keeps it; another draft does not.
  // Whether the held validation result attests the stored script (by ID)
  // rather than a submitted draft.
  const validatedStoredRef = useRef(false)
  const createIntentRef = useRef<{ draft: unknown; projectId: string | undefined; intent: AuthoringCreateIntent | null; fresh: boolean }>({ draft: initialScript, projectId, intent: null, fresh: false })
  if (createIntentRef.current.draft !== initialScript || createIntentRef.current.projectId !== projectId) {
    createIntentRef.current = { draft: initialScript, projectId, intent: null, fresh: false }
  }
  // The intent owner whose key the controller refused for good, with the
  // error that said so; Save as new applies to that draft and error only.
  const [refusedIntent, setRefusedIntent] = useState<{ owner: object; message: string } | null>(null)
  const createNeedsNewIntent = refusedIntent !== null && refusedIntent.owner === createIntentRef.current && refusedIntent.message === error
  if (
    editorResourceScopeRef.current.projectId !== projectId
    || editorResourceScopeRef.current.folderId !== folderId
    || editorResourceScopeRef.current.scriptId !== scriptId
    || editorResourceScopeRef.current.initialScript !== initialScript
  ) {
    editorResourceScopeRef.current = { projectId, folderId, scriptId, initialScript }
    editorResourceScopeVersionRef.current += 1
    externalDatasetGenerationRef.current += 1
    debugMutationSequenceRef.current += 1
  }
  // An app file uploads for one script: saving a new draft keeps it that
  // script, opening another does not.
  const appUploadScopeRef = useRef({ projectId, scriptId, initialScript, version: 0 })
  {
    const owner = appUploadScopeRef.current
    const switched = owner.projectId !== projectId || (owner.scriptId !== scriptId
      ? !scriptId || ownSavedEditorEchoRef.current?.id !== scriptId
      : !scriptId && owner.initialScript !== initialScript)
    appUploadScopeRef.current = { projectId, scriptId, initialScript, version: owner.version + (switched ? 1 : 0) }
  }
  const appUpload = useAppiumAppUpload({
    scope: appUploadScopeRef.current.version,
    scriptId,
    projectId: projectId || script.project_id,
    readScript: () => latestCommittedScriptRef.current,
    blockedBy: () => (isSourceDraftPending() ? 'Apply or reset your Source changes, then choose the file again.' : ''),
    onEdit: edit => {
      pushEditorHistory(latestCommittedScriptRef.current)
      setScript(edit)
    },
    onError: message => { setSuccess(''); setError(message) },
  })
  const appUploadingRef = useRef(false)
  appUploadingRef.current = appUpload.uploading !== ''
  const handOverAppUploadRef = useRef(appUpload.handOver)
  handOverAppUploadRef.current = appUpload.handOver
  const pendingCommittedScriptRef = useRef<ScriptData | null>(null)
  const prevCommittedScriptRef = useRef<ScriptData>(script)
  if (prevCommittedScriptRef.current !== script || jsonDirty) {
    prevCommittedScriptRef.current = script
    pendingCommittedScriptRef.current = null
  }

  const reconcileExternalDataSourcesChange = useCallback((
    prevSources: DataSourceConfig[] | undefined,
    nextSources: DataSourceConfig[] | undefined,
    preserveShiftedEdits = false,
  ): void => {
    const { prevList, nextList, nextToPrev, prevToNext, unchangedNext, changedRawKeys, anyChanged } = alignDataSourceSnapshots(prevSources, nextSources)
    if (!anyChanged) return
    for (let idx = 0; idx < Math.max(prevList.length, nextList.length); idx += 1) {
      if (!unchangedNext.has(idx) || nextToPrev.get(idx) !== idx) {
        perSourceDatasetGenerationRef.current[idx] = (perSourceDatasetGenerationRef.current[idx] ?? 0) + 1
      }
    }

    // Re-index staged cell edits for unchanged datasets; clear and reset modified/removed ones.
    const staged = pendingParameterDataCellEditsRef.current
    const owners = pendingParameterDataCellEditOwnersRef.current
    const rebuilt = new Map<string, PendingParameterDataCellEdit>()
    const rebuiltOwners = new Map<string, symbol>()
    let stagedMutated = false
    for (const [key, edit] of staged) {
      const mappedNext = prevToNext.get(edit.sourceIndex)
      if (mappedNext !== undefined && unchangedNext.has(mappedNext)) {
        if (mappedNext === edit.sourceIndex) {
          rebuilt.set(key, edit)
          const existingOwner = owners.get(key)
          if (existingOwner !== undefined) rebuiltOwners.set(key, existingOwner)
        } else if (preserveShiftedEdits) {
          const moved = { ...edit, sourceIndex: mappedNext }
          const movedKey = parameterDataCellEditKey(moved)
          rebuilt.set(movedKey, moved)
          const existingOwner = owners.get(key)
          if (existingOwner !== undefined) rebuiltOwners.set(movedKey, existingOwner)
          stagedMutated = true
        } else {
          stagedMutated = true
        }
      } else {
        stagedMutated = true
      }
    }
    if (stagedMutated) {
      pendingParameterDataCellEditsRef.current = rebuilt
      pendingParameterDataCellEditOwnersRef.current = rebuiltOwners
      setPendingParameterDataCellEditCount(rebuilt.size)
      setPendingParameterDataCellEditRevision(rev => rev + 1)
    } else if (owners.size !== rebuiltOwners.size) {
      pendingParameterDataCellEditOwnersRef.current = rebuiltOwners
    }
    setParameterDataCellResetTokens(prev => {
      let tokenChanged = false
      const nextTokens = { ...prev }
      for (let idx = 0; idx < Math.max(prevList.length, nextList.length); idx += 1) {
        if (!unchangedNext.has(idx) || (!preserveShiftedEdits && nextToPrev.get(idx) !== idx)) {
          nextTokens[idx] = (nextTokens[idx] ?? 0) + 1
          tokenChanged = true
        }
      }
      return tokenChanged ? nextTokens : prev
    })

    setDataSourceHistory(prev => {
      const nextHistory: typeof prev = {}
      let same = true
      for (const [nextIdx, prevIdx] of nextToPrev) {
        if (unchangedNext.has(nextIdx) && prev[prevIdx]) {
          nextHistory[nextIdx] = prev[prevIdx]
          if (nextIdx !== prevIdx) same = false
        }
      }
      if (same && Object.keys(prev).length === Object.keys(nextHistory).length) {
        return prev
      }
      return nextHistory
    })

    setDataEditorMode(prev => {
      const nextModes: Record<number, 'grid' | 'raw'> = {}
      let same = true
      for (const [nextIdx, prevIdx] of nextToPrev) {
        if (prev[prevIdx]) {
          nextModes[nextIdx] = prev[prevIdx]
          if (nextIdx !== prevIdx) same = false
        }
      }
      if (same && Object.keys(prev).length === Object.keys(nextModes).length) {
        return prev
      }
      return nextModes
    })

    setDatasetChange(prev => {
      if (!prev) return null
      const mappedNext = prevToNext.get(prev.index)
      if (mappedNext === undefined || !unchangedNext.has(mappedNext)) return null
      return mappedNext === prev.index ? prev : { ...prev, index: mappedNext }
    })

    setOpenDataEditor(prev => {
      if (prev === null) return null
      const mappedNext = prevToNext.get(prev)
      if (mappedNext !== undefined) return mappedNext
      return nextList.length > 0 ? Math.min(prev, nextList.length - 1) : null
    })

    setParameterRawDrafts(prev => {
      const pruned = pruneDatasetRawDrafts(prev, nextList)
      if (changedRawKeys.size === 0) return pruned
      let rawChanged = pruned !== prev
      const nextDrafts = rawChanged ? { ...pruned } : { ...prev }
      for (const key of changedRawKeys) {
        if (key in nextDrafts) {
          delete nextDrafts[key]
          rawChanged = true
        }
      }
      return rawChanged ? nextDrafts : prev
    })
  }, [setDataEditorMode, setDataSourceHistory, setOpenDataEditor, setParameterRawDrafts])
  syncJsonDataSourcesRef.current = (next: ScriptData) => {
    if (next === pendingCommittedScriptRef.current) return
    reconcileExternalDataSourcesChange(latestCommittedScriptRef.current.data_sources, next.data_sources)
  }
  const resolveStagedCellEditsForDocumentKey = useCallback(
    (baseScript: ScriptData, committedBase: ScriptData = latestCommittedScriptRef.current): ScriptData => {
      const rawEdits = Array.from(pendingParameterDataCellEditsRef.current.values())
      if (rawEdits.length === 0) return baseScript
      let validEdits = rawEdits
      if (baseScript !== committedBase) {
        const { prevToNext, unchangedNext } = alignDataSourceSnapshots(committedBase.data_sources, baseScript.data_sources)
        validEdits = []
        for (const edit of rawEdits) {
          const mappedIndex = prevToNext.get(edit.sourceIndex)
          if (mappedIndex !== undefined && unchangedNext.has(mappedIndex)) {
            validEdits.push(mappedIndex === edit.sourceIndex ? edit : { ...edit, sourceIndex: mappedIndex })
          }
        }
        if (validEdits.length === 0) return baseScript
      }
      return applyPendingParameterDataCellEdits(baseScript, validEdits).script
    },
    [],
  )
  const resolveDraftKeyScript = useCallback(
    (baseForKey: ScriptData, jsonDirtyFlag: boolean, committedForDataAlign: ScriptData): ScriptData | null => {
      try {
        const withFieldDrafts = (catalogFieldDrafts.hasPending() || auraEnvelopeDrafts.hasPending())
          ? auraEnvelopeDrafts.resolve(catalogFieldDrafts.resolve(baseForKey), committedForDataAlign)
          : baseForKey
        return resolveStagedCellEditsForDocumentKey(
          withFieldDrafts,
          jsonDirtyFlag ? committedForDataAlign : withFieldDrafts,
        )
      } catch {
        return null
      }
    },
    [auraEnvelopeDrafts, catalogFieldDrafts, resolveStagedCellEditsForDocumentKey],
  )
  const resolveBestEffortDraftScript = useCallback(
    (baseForDraft: ScriptData, jsonDirtyFlag: boolean, committedForDataAlign: ScriptData): ScriptData => {
      let withFieldDrafts = baseForDraft
      if (catalogFieldDrafts.hasPending()) {
        try {
          withFieldDrafts = catalogFieldDrafts.resolve(withFieldDrafts)
        } catch {
          // Keep baseForDraft if a catalog field draft is currently unparseable.
        }
      }
      if (auraEnvelopeDrafts.hasPending()) {
        try {
          withFieldDrafts = auraEnvelopeDrafts.resolve(withFieldDrafts, committedForDataAlign)
        } catch {
          // Keep resolved catalog/base script if an Aura envelope draft is currently unparseable.
        }
      }
      return resolveStagedCellEditsForDocumentKey(
        withFieldDrafts,
        jsonDirtyFlag ? committedForDataAlign : withFieldDrafts,
      )
    },
    [auraEnvelopeDrafts, catalogFieldDrafts, resolveStagedCellEditsForDocumentKey],
  )
  const computeValidationDocumentKey = useCallback(
    () => {
      void pendingParameterDataCellEditRevision
      void currentDraftScript
      void fieldDraftProblem
      void jsonDirty
      void jsonParseMessage
      void pendingFieldDraftCount
      void script
      const liveSource = currentAuthoringSourceRef.current
      const liveCommitted = latestCommittedScriptRef.current
      if (liveSource.invalid || Boolean(getLiveFieldDraftProblem(liveSource.script, liveCommitted))) return null
      if (pendingCommittedScriptRef.current && !liveSource.jsonDirty) {
        const resolvedPending = resolveDraftKeyScript(pendingCommittedScriptRef.current, false, pendingCommittedScriptRef.current)
        return resolvedPending ? formatScriptJsonCached(resolvedPending) : null
      }
      const baseForKey = liveSource.jsonDirty ? liveSource.script : liveCommitted
      const resolved = resolveDraftKeyScript(baseForKey, liveSource.jsonDirty, liveCommitted)
      return resolved ? formatScriptJsonCached(resolved) : null
    },
    [currentDraftScript, fieldDraftProblem, getLiveFieldDraftProblem, jsonDirty, jsonParseMessage, pendingFieldDraftCount, pendingParameterDataCellEditRevision, resolveDraftKeyScript, script],
  )
  const computeValidationDocumentKeyRef = useRef(computeValidationDocumentKey)
  computeValidationDocumentKeyRef.current = computeValidationDocumentKey
  const validationDocumentKey = useMemo(
    () => {
      void pendingParameterDataCellEditRevision
      void pendingFieldDraftCount
      if (!needsEagerCanonicalJson || jsonParseMessage || Boolean(fieldDraftProblem)) return null
      const baseForKey = jsonDirty ? currentDraftScript : script
      const effectiveForKey = resolveDraftKeyScript(baseForKey, jsonDirty, script)
      if (!effectiveForKey) return null
      return !jsonDirty && effectiveForKey === script ? canonicalScriptJson : formatScriptJsonCached(effectiveForKey)
    },
    [canonicalScriptJson, currentDraftScript, fieldDraftProblem, jsonDirty, jsonParseMessage, needsEagerCanonicalJson, pendingFieldDraftCount, pendingParameterDataCellEditRevision, resolveDraftKeyScript, script],
  )
  // A validation result depends on the project, folder and replay variables
  // it was issued with as well as the document and its baseline revision.
  const validationContext = useMemo(
    () => validationContextKey(projectId, folderId, safeParseReplayVariables(replayOptions.variablesText)),
    [folderId, projectId, replayOptions.variablesText],
  )
  const flushPendingEditsRef = useRef<(baseScript: ScriptData) => { script: ScriptData; editGeneration: number }>(baseScript => ({ script: baseScript, editGeneration: 0 }))
  const flushPendingEdits = useCallback((baseScript: ScriptData) => flushPendingEditsRef.current(baseScript), [])
  const prevPortalResourceRef = useRef({
    projectId,
    folderId,
    scriptId,
    documentKey: initialScriptDocumentKey,
  })
  const validationDocumentKeyRef = useRef<string | null>(null)
  validationDocumentKeyRef.current = validationDocumentKey
  // The session owns the paired authoring baseline, the dirty calculation
  // and guarded navigation; the editor supplies its document and handlers.
  const {
    resolveDraft,
    beginValidation,
    admitValidation,
    adoptValidated,
    isLatestValidation,
    validationRequestIsCurrent,
    invalidateValidation,
    clearValidatedBinding,
    validatedBinding,
    currentBinding: currentValidationBinding,
    validationIsCurrent: validationResultIsCurrent,
    validationContextChanged,
    authoringBaseline,
    authoringRevisionState,
    authoringRevisionReason,
    reviewedAuthoringBaseline,
    authoringReviewLoading,
    loadCurrentAuthoringBaseline,
    adoptReviewedAuthoringBaseline,
    acceptSavedBaseline,
    blockForReconciliation,
    dirty: scriptEditorDirty,
    hasDocumentChanges,
    isDirtyLive: isLiveScriptEditorDirty,
    markSaved,
    close: handleCloseEditor,
    returnToSource,
  } = useScriptAuthoringSession({
    initialScript,
    initiallyDirty,
    resolveCurrentScript,
    flushPendingEdits,
    documentKey: validationDocumentKey,
    lazyDocumentKey: computeValidationDocumentKey,
    needsCurrentBinding: Boolean(validating || saving || replayStartRefusal || replayDocumentFingerprint !== null || replayAfterSave !== null),
    context: validationContext,
    // The held result is re-checked against the controller's context: a
    // stored-script result by its ID, a draft result with the document it
    // validated (the rendered one, since the binding is still current).
    probeValidationContext: binding => validatedStoredRef.current && scriptId
      ? api.getScriptValidationContext({ project_id: projectId, script_id: scriptId, content_revision: binding.contentRevision })
      : api.getScriptValidationContext({ project_id: projectId, folder_id: folderId, script: currentAuthoringSourceRef.current.script }),
    baseline: {
      scriptId: scriptId || undefined,
      projectId,
      initialAuthoring,
      initialRetainedNeedsReview,
      getScriptAuthoring: api.getScriptAuthoring,
      resourceScopeRef: editorResourceScopeRef,
      mountedRef: editorMountedRef,
      documentKeyRef: validationDocumentKeyRef,
      readDocumentKey: () => computeValidationDocumentKeyRef.current(),
      hasPendingEdits: () => pendingParameterDataCellEditsRef.current.size > 0 || catalogFieldDrafts.hasPending() || auraEnvelopeDrafts.hasPending(),
      onHydrate: baselineScript => {
        const nextBaselineKey = formatScriptJsonCached(baselineScript)
        const hydratedOwner = hydratedBaselineOwnerRef.current
        const currentOwner = currentBaselineOwnerRef.current
        const ownerMatches = Boolean(
          hydratedOwner
          && hydratedOwner.scriptId === currentOwner.scriptId
          && hydratedOwner.projectId === currentOwner.projectId
          && hydratedOwner.folderId === currentOwner.folderId,
        )
        if (ownerMatches && nextBaselineKey === baselineJsonRef.current) return
        ownSavedEditorEchoRef.current = null
        setAuthorCodeFocus(null)
        setShowFullScriptJson(false)
        setPortalScopeVersion(prev => prev + 1)
        setVisitedCenterTabIds(new Set())
        setVisitedRuntimeModes({ author: false, debug: false })
        externalDatasetGenerationRef.current += 1
        latestCommittedScriptRef.current = baselineScript
        hydrateEditorState(baselineScript, nextBaselineKey)
        syncLiveJsonInputsRef.current?.({ script: baselineScript, jsonText: nextBaselineKey, jsonDirty: false })
        if (initialScript) {
          setHydratedScriptScope(prev => (prev.scriptId === scriptId && prev.initialScript === initialScript ? prev : { scriptId, initialScript }))
        }
        hydratedBaselineOwnerRef.current = currentOwner
      },
      onAdopt: (adopted, baselineScript, reapplied) => {
        const previousSources = latestCommittedScriptRef.current.data_sources
        const formattedAdopted = formatScriptJsonCached(adopted)
        latestCommittedScriptRef.current = adopted
        clearPendingParameterDataCellEdits()
        reconcileExternalDataSourcesChange(previousSources, adopted.data_sources)
        syncLiveJsonInputsRef.current?.({ script: adopted, jsonText: formattedAdopted, jsonDirty: false })
        restoreScript(adopted)
        setJsonText(formattedAdopted)
        setJsonDirty(false)
        clearCatalogFieldDrafts()
        if (!reapplied) {
          ownSavedEditorEchoRef.current = null
          setPortalScopeVersion(prev => prev + 1)
          setVisitedCenterTabIds(new Set())
          setVisitedRuntimeModes({ author: false, debug: false })
        }
        markBaseline(baselineScript)
        hydratedBaselineOwnerRef.current = currentBaselineOwnerRef.current
        setError('')
        setSuccess(reapplied ? 'Draft reapplied to the reviewed baseline. Review its fields, then save explicitly.' : 'Loaded the current script; the previous draft was discarded.')
      },
    },
    document: {
      initialRetainedDraft,
      jsonDirty,
      pendingEditCount: pendingParameterDataCellEditCount + pendingFieldDraftCount,
      formattedDocument: canonicalScriptJson,
      savedDocumentKey: baselineJsonRef.current,
      currentScript: script,
      baselineScript: baselineScriptRef.current,
      readLive: () => [isSourceDraftPending(), latestCommittedScriptRef.current, baselineJsonRef.current],
    },
    navigation: {
      id: `script-editor-${scriptId || 'new'}`,
      label: scriptId ? 'Edit script' : 'Create script',
      leaveNote: poolSessionLedger.leaveNote,
      holdsSharedChanges: poolSessionLedger.holdsUnlinkedPools,
      pendingNote: appUpload.uploading ? `${appUpload.uploading} is still being uploaded: if you leave now, the script does not get it.` : '',
      // While the saved script opens, the prompt shows why it cannot save.
      save: () => (savedScriptOpeningRef.current && !scriptId) ? Promise.reject(new Error(SAVED_SCRIPT_OPENING)) : handleSaveRef.current(),
      onClose,
      onReturn: returnTarget?.onReturn,
      retainedGuardIds: returnTarget?.retainedGuardIds,
    },
  })
  useEffect(() => {
    // Resource changes reuse this component in the authoring surface.
    saveRequestRef.current += 1
    saveInFlightScopeRef.current = null
    const ownEcho = ownSavedEditorEchoRef.current
    const canonicalEcho = matchesSavedEditorEcho(
      ownEcho,
      scriptId,
      projectId,
      folderId,
      initialAuthoringEtag,
      initialScriptDocumentKey,
    )
    const repairEcho = Boolean(canonicalEcho && repairAdoptedEchoRef.current?.documentKey === initialScriptDocumentKey)
    repairAdoptedEchoRef.current = null
    const previousCatalogResource = catalogResourceRef.current
    catalogResourceRef.current = { scriptId, projectId, folderId }
    const sameCatalogResource = previousCatalogResource.scriptId === scriptId && previousCatalogResource.projectId === projectId && previousCatalogResource.folderId === folderId
    const equivalentBaselineEcho = hydratedInitialScriptRef.current?.scriptId === scriptId && initialScriptDocumentKey === baselineJsonRef.current
    if (ownEcho && (
      (scriptId ? scriptId !== ownEcho.id : !savedScriptOpeningRef.current)
      || (projectId !== undefined && projectId !== ownEcho.projectId)
      || (folderId ?? null) !== ownEcho.folderId
      || (!canonicalEcho && initialScriptDocumentKey !== null && !equivalentBaselineEcho)
    )) {
      ownSavedEditorEchoRef.current = null
    }
    const prevPortalResource = prevPortalResourceRef.current
    const resourceInputsChanged = prevPortalResource.projectId !== projectId
      || prevPortalResource.folderId !== folderId
      || prevPortalResource.scriptId !== scriptId
      || prevPortalResource.documentKey !== initialScriptDocumentKey
    if (scriptId || (!canonicalEcho && resourceInputsChanged)) {
      savedScriptOpeningRef.current = false
      setSavedScriptOpening(false)
    }
    if (canonicalEcho) {
      hydratedBaselineOwnerRef.current = {
        scriptId: scriptId || undefined,
        projectId,
        folderId: folderId ?? null,
      }
    }
    prevPortalResourceRef.current = {
      projectId,
      folderId,
      scriptId,
      documentKey: initialScriptDocumentKey,
    }
    // Match hydration's equivalent-baseline rule: fresh props for the same
    // baseline must not silently discard unresolved catalog text or reset open portals.
    if (!canonicalEcho && !(sameCatalogResource && equivalentBaselineEcho)) {
      clearCatalogFieldDrafts()
      if (resourceInputsChanged) {
        setPortalScopeVersion(prev => prev + 1)
        setVisitedCenterTabIds(new Set())
        setVisitedRuntimeModes({ author: false, debug: false })
      }
    }
    if (!canonicalEcho) {
      clearPendingParameterDataCellEdits()
      pendingCreatedSecretNamesRef.current = [...(initialRetainedCreatedSecretNames || [])]
    }
    // Invalidate any validation issued for the previous script/project before
    // its response can update readiness evidence or commit validation-time
    // metadata. A repair's echo is the document the editor already checked and
    // showed the outcome for (handleScriptRepairApplied), so it keeps both.
    if (!repairEcho) {
      invalidateValidation()
      setValidationEvidence(null)
      setValidationReplayPreflight(null)
      unboundValidationInputKeyRef.current = null
      setValidationSidebarResult(null)
      setSuccess('')
    }
    replayStartInFlightRef.current = null
    replayStartAttemptRef.current = null
    debugMutationSequenceRef.current += 1
    setValidating(false)
    setSaving(false)
    setReplayStartPending(false)
    setReplayEditableActionsKey(null)
    setReplayLayoutKey(null)
    setReplayDocumentFingerprint(null)
    setActiveReplaySessionId(null)
    setUnavailableRuntimeSessionId(null)
    publishRuntimeAdmission({ ...EMPTY_DEBUG_RUNTIME, generation: runtimeAdmissionRef.current.generation + 1 })
    setRuntimeInspectionMode('current')
    setRuntimeFrameSourcePath(null)
    setBrowserReplaySession(null)
    setReplayReport(null)
    setReplayActivity([])
    setExpandedReplayEvent(null)
    setExpandedReplayBrowserArtifacts({})
    setReplayScreenshotSelection(null)
    setReplaySeedVariables({})
    setReplaying(false)
    nativeReplaySessionIdRef.current = null
    nativeReplayRunningRef.current = false
    nativeReplayEvidenceUnavailableRef.current = false
    nativeReplaySessionIdsRef.current.clear()
    nativeReplayEventsRef.current = []
    nativeReplayGroupRef.current = ''
    nativeReplayStartedAtRef.current = ''
    nativeReplayNotFoundCountRef.current = 0
    setNativeReplaySessionId(null)
    setNativeReplayRunning(false)
    setNativeReplayStarting(false)
    setNativeReplayReport(null)
    setNativeReplayUnavailable(false)
    setNativeReplayHarAvailable(false)
    setSecretBindingsOpen(false)
    setError('')
    setWarnings([])
  }, [
    folderId,
    initialAuthoringEtag,
    initialScript,
    initialScriptDocumentKey,
    initialRetainedCreatedSecretNames,
    projectId,
    scriptId,
    clearPendingParameterDataCellEdits,
    clearCatalogFieldDrafts,
    baselineJsonRef,
    invalidateValidation,
    publishRuntimeAdmission,
    setActiveReplaySessionId,
    setBrowserReplaySession,
    setError,
    setExpandedReplayBrowserArtifacts,
    setExpandedReplayEvent,
    setNativeReplayStarting,
    setReplayActivity,
    setReplayReport,
    setReplayScreenshotSelection,
    setReplaySeedVariables,
    setReplaying,
    setSaving,
    setSuccess,
    setValidating,
    setWarnings,
  ])
  // These derivations scan the full action set (and for imports, run a draft diff
  // against the baseline). On a multi-thousand-action import they are expensive, so
  // they must be memoized — otherwise every render (including scroll-snapshot driven
  // re-renders) re-scans the whole script and the editor stalls.
  // dslCatalogReady is intentionally referenced so this memo recomputes once the
  // DSL action catalog resolves: collectAuthoringIssues reads the module-global
  // cachedCatalog, and the first pass after an import runs before it loads.
  // Without this, a catalog-null pass (legacy heuristic) freezes stale issues.
  const isLargeDraftForValidation = totalScriptActionsCount(currentDraftScript) > LARGE_SCRIPT_DEBOUNCE_THRESHOLD
  const debouncedValidationDraft = useDebouncedLargeScriptSnapshot(
    currentDraftScript,
    isLargeDraftForValidation,
    initialScript,
  )
  const debouncedAuthoringIssues = useMemo(() => {
    void dslCatalogReady
    return collectAuthoringIssues(debouncedValidationDraft.script)
  }, [debouncedValidationDraft.script, dslCatalogReady])
  const authoringIssues = useMemo(() => {
    void dslCatalogReady
    if (isLargeDraftForValidation) {
      const incremental = collectIncrementalAuthoringIssues(
        currentDraftScript,
        debouncedValidationDraft.script,
        debouncedAuthoringIssues,
      )
      if (incremental) return incremental
    }
    return collectAuthoringIssues(currentDraftScript)
  }, [currentDraftScript, debouncedAuthoringIssues, debouncedValidationDraft.script, dslCatalogReady, isLargeDraftForValidation])
  const actionIssueBuckets = useMemo(
    () => groupIssuesByPhaseAction(authoringIssues, script),
    [authoringIssues, script],
  )
  const scriptLevelIssues = useMemo(
    () => authoringIssues.filter((issue) => typeof issue.actionIndex !== 'number'),
    [authoringIssues],
  )
  const errorCount = authoringIssues.filter((issue) => issue.severity === 'error').length
  const starterTemplates = useMemo(
    () => [...buildProtocolStarterTemplates(script.protocol, script.actions.length), ...(['producer', 'consumer', 'update', 'lease'] as const).map(kind => ({ key: `native-js-${kind}`, label: `Host JavaScript ${kind}`, description: `Native work-table ${kind} example. Declare the work alias and allowed operations in Runtime settings.`, action: nativeJavaScriptTemplate(kind) })), { key: 'distributed-rendezvous', label: 'Distributed rendezvous', description: 'Coordinate a fixed group across load generators.', action: { name: `Barrier_${script.actions.length + 1}`, type: 'rendezvous', params: { scope: 'distributed_group', key: `barrier_${script.actions.length + 1}`, timeout_ms: 30000, on_timeout: 'fail' } } }],
    [script.protocol, script.actions.length],
  )
  const migrationSuggestions = useMemo(
    () => buildMigrationAssistantSuggestions(debouncedValidationDraft.script),
    [debouncedValidationDraft.script],
  )
  const repairSuggestions = useMemo(
    () => buildScriptRepairSuggestions(currentDraftScript, authoringIssues),
    [authoringIssues, currentDraftScript],
  )
  const parameterInspectorItems = useMemo(() => summarizeParameters(script.parameters || []), [script.parameters])
  const dataSourceInspectorItems = useMemo(() => summarizeDataSources(script.data_sources || []), [script.data_sources])
  const extractorInspectorItems = useMemo(() => scriptPhaseActionRows.flatMap((row) =>
    (row.action.extractors || []).map((extractor, extractorIndex) => ({
      id: `${row.phase}:${row.actionIndex}:${extractorIndex}`,
      label: `${extractor.name || `extractor_${extractorIndex + 1}`} • ${row.action.name || `${row.phaseLabel} ${row.actionIndex + 1}`}`,
      actionIndex: row.actionIndex,
      phase: row.phase,
      phaseLabel: row.phaseLabel,
    })),
  ), [scriptPhaseActionRows])
  const editCoalesceRef = useRef<EditCoalesceEntry<ScriptData> | null>(null)
  const pushEditorHistory = useCallback((before: ScriptData) => {
    editCoalesceRef.current = null
    setEditorHistory(previous => {
      const top = previous.past[previous.past.length - 1]
      if (top && scriptsEqual(top, before)) {
        return previous.future.length === 0 ? previous : { past: previous.past, future: [] }
      }
      return {
        past: [...previous.past, cloneScriptForHistory(before)].slice(-30),
        future: [],
      }
    })
  }, [setEditorHistory])

  // One undo entry per burst of edits to one field (typing), not one per keystroke.
  const pushCoalescedEditorHistory = useCallback((key: string, before: ScriptData) => {
    const now = Date.now()
    const continues = continuesEditBurst(editCoalesceRef.current, key, now, before)
    if (!continues) pushEditorHistory(before)
    const entry: EditCoalesceEntry<ScriptData> = { key, at: now, before }
    editCoalesceRef.current = entry
    return entry
  }, [pushEditorHistory])

  const replaceScriptWithHistory = useCallback((nextScript: ScriptData, beforeScript?: ScriptData) => {
    const currentCommitted = latestCommittedScriptRef.current
    const resolvedBefore = beforeScript ?? currentCommitted
    const sameTarget = scriptsEqual(nextScript, currentCommitted)
    const sameBefore = resolvedBefore === currentCommitted || scriptsEqual(resolvedBefore, currentCommitted)
    if (sameTarget && sameBefore) {
      if (latestJsonDirtyRef.current || currentAuthoringSourceRef.current.jsonDirty) {
        const currentFormatted = formatScriptJsonCached(currentCommitted)
        latestJsonDirtyRef.current = false
        syncLiveJsonInputsRef.current?.({ script: currentCommitted, jsonText: currentFormatted, jsonDirty: false })
        currentAuthoringSourceRef.current = {
          script: currentCommitted,
          jsonText: currentFormatted,
          jsonDirty: false,
          invalid: false,
        }
        setJsonText(currentFormatted)
        setJsonDirty(false)
      }
      return
    }
    beforeDocumentEditRef.current()
    pushEditorHistory(currentCommitted)
    if (!sameBefore && !scriptsEqual(nextScript, resolvedBefore)) {
      pushEditorHistory(resolvedBefore)
    }
    reconcileExternalDataSourcesChange(currentCommitted.data_sources, nextScript.data_sources, true)
    const nextFormatted = formatScriptJsonCached(nextScript)
    latestCommittedScriptRef.current = nextScript
    latestJsonDirtyRef.current = false
    syncLiveJsonInputsRef.current?.({ script: nextScript, jsonText: nextFormatted, jsonDirty: false })
    currentAuthoringSourceRef.current = {
      script: nextScript,
      jsonText: nextFormatted,
      jsonDirty: false,
      invalid: false,
    }
    restoreScript(nextScript)
    setJsonText(nextFormatted)
    setJsonDirty(false)
  }, [pushEditorHistory, reconcileExternalDataSourcesChange, restoreScript, setJsonDirty, setJsonText])

  const dataPoolLinking = useScriptDataPoolLinking({
    projectId,
    refreshKey: dataPoolRefreshKey,
    readOnly: workspaceTab === 'debug',
    script,
    replaceScript: replaceScriptWithHistory,
    replaceBlocker: index => (hasUnreviewedRawDraft(latestCommittedScriptRef.current.data_sources?.[index], parameterRawDrafts) || hasPendingCellEditsFor(index)
      ? 'Apply or discard the data edits not applied yet before replacing this dataset with a data pool.'
      : ''),
    editBlocker: () => (currentAuthoringSourceRef.current.jsonDirty || currentAuthoringSourceRef.current.invalid
      ? 'Apply or reset your Source changes first: this change would overwrite them.'
      : ''),
    onNotice: message => {
      setError('')
      setSuccess(message)
    },
    onLinked: (index, source) => {
      setDataWorkspaceSection('datasets')
      setOpenDataEditor(index)
      setError('')
      setSuccess(`Linked ${source.name} to ${isLiveTableDataset(source) ? 'a live table' : `the data pool ${source.pool_name}`}. Save the script to keep the link.`)
    },
    openDataPool: poolId => setSharedAssetsDialog({ section: 'test-data', resourceId: poolId }),
    createDataPool: workspaceTab === 'debug' ? undefined : () => setSharedAssetsDialog({ section: 'test-data' }),
    manageAccess: dataPoolManageAccess,
    retryManageAccess: retryDataPoolManageAccess,
    ledger: poolSessionLedger,
    exportRows: (source, index) => { void exportDataSourceFile(source, index) },
    scope: scriptId || '',
    onReplaced: datasetReplacedHandler({
      clearPendingCellEditsFor,
      setDataSourceHistory,
      setDataEditorMode,
      setDatasetChange,
      setParameterRawDrafts,
      showDataset: index => { setFocusedDataField(null); setDataWorkspaceSection('datasets'); setOpenDataEditor(index) },
      notify: message => { setError(''); setSuccess(message) },
    }),
    onRemovedDataset: (_removedIndex, nextOpenDatasetIndex) => {
      setOpenDataEditor(nextOpenDatasetIndex)
    },
    onError: message => {
      setSuccess('')
      setError(message)
    },
  })
  // Autocomplete and reference checks read a linked data pool's columns as they are now.
  const linkedDataPoolColumns = dataPoolLinking.linkedColumns
  linkedDataPoolColumnsRef.current = linkedDataPoolColumns

  const applyReplaySuggestedLocator = useCallback((event: ReplayActionEvent, locator: string) => {
    if (structuralEditBlocked()) return
    const nextLocator = locator.trim()
    if (!nextLocator) return
    const normalizedPhase = normalizeDebugPhase(event.phase || 'action')
    if (!['init', 'action', 'teardown'].includes(normalizedPhase)) return
    const phase = normalizedPhase as ScriptActionPhase
    const liveScript = latestCommittedScriptRef.current
    const phaseActions = phaseActionsForScript(liveScript, phase)
    // The API omits a zero action index when serializing replay events.
    const actionIndex = event.action_index ?? 0
    if (actionIndex < 0 || actionIndex >= phaseActions.length) {
      setError('Suggested selector could not be mapped to a script action.')
      setSuccess('')
      return
    }
    const stepPath = event.step_path?.length ? event.step_path : event.request_index != null ? [`requests[${event.request_index}]`] : undefined
    const key = `${phase}:${actionIndex}${stepPath?.length ? `#${stepPath.join('/')}` : ''}`
    const scope = resolveAuthorJsonScopeByKey(liveScript, key)
    if (!scope) { setError('Suggested selector could not be mapped to a script action.'); return }
    const currentAction = scope.action
    const collection = phase === 'action' ? 'actions' : phase
    const nextScript: ScriptData = { ...liveScript, [collection]: phaseActions.map((action, index) => index === actionIndex ? updateNestedAction(action, stepPath, leaf => ({ ...leaf, selector: nextLocator })) : action) }
    replaceScriptWithHistory(nextScript)
    setActiveAction(phase === 'action' && !stepPath?.length ? actionIndex : null)
    setAuthorCodeFocus({ phase, actionIndex, stepPath, key })
    setAuthorCompanionMode('primary')
    setScriptJsonSidebarTab('details')
    setAuthorRightSidebarCollapsed(false)
    openCenterTab(SCRIPT_JSON_TAB_ID)
    setError('')
    setSuccess(`Updated selector for ${currentAction.name || `Action ${actionIndex + 1}`}.`)
  }, [openCenterTab, replaceScriptWithHistory, setActiveAction, setAuthorCodeFocus, setAuthorCompanionMode, setError, setScriptJsonSidebarTab, setSuccess, structuralEditBlocked])

  const recordAssistantChange = useCallback((title: string, summary: string) => {
    setAssistantChangeLog((previous) => [
      {
        id: `${title}:${previous.length}:${Date.now()}`,
        title,
        summary,
      },
      ...previous,
    ].slice(0, 8))
  }, [])

  const applyHistoryChange = useCallback((nextScript: ScriptData, successMessage: string) => {
    editCoalesceRef.current = null
    clearPendingParameterDataCellEdits()
    beforeDocumentEditRef.current()
    const entries = historyContext.current
    let context: HistoryContextEntry | undefined
    for (let i = entries.length - 1; i >= 0; i--) {
      if (entries[i].script === nextScript) { context = entries[i]; break }
    }
    if (!context) {
      for (let i = entries.length - 1; i >= 0; i--) {
        if (scriptsEqual(entries[i].script, nextScript)) { context = entries[i]; break }
      }
    }
    if (context) {
      setAuthorCodeFocus(context.focus)
      setActiveAction(context.active)
      setDebugBreakpoints(context.breakpoints.map(bp => ({ ...bp, ...(bp.step_path ? { step_path: [...bp.step_path] } : {}) })))
    }
    else { setAuthorCodeFocus(null); setActiveAction(null) }
    // Unapplied Aura edits are keyed by their step's place: they return to
    // where the restored document had them, never stay at a place that may
    // now hold another step.
    const previousCommitted = latestCommittedScriptRef.current
    const auraDrafts = restoreAuraEnvelopeDrafts(context?.auraDrafts, nextScript, previousCommitted)
    const nextFormatted = formatScriptJsonCached(nextScript)
    latestCommittedScriptRef.current = nextScript
    latestJsonDirtyRef.current = false
    syncLiveJsonInputsRef.current?.({ script: nextScript, jsonText: nextFormatted, jsonDirty: false })
    currentAuthoringSourceRef.current = {
      script: nextScript,
      jsonText: nextFormatted,
      jsonDirty: false,
      invalid: false,
    }
    restoreScript(nextScript)
    setDataSourceHistory({})
    setDatasetChange(null)
    setJsonText(nextFormatted)
    setJsonDirty(false)
    setSuccess([
      successMessage,
      auraDrafts.discarded.length ? `Discarded unapplied Aura envelope edits on ${auraDrafts.discarded.join(', ')}, which have no certain place in that document state.` : '',
      auraDrafts.reverted.length ? `Unapplied Aura envelope edits on ${auraDrafts.reverted.join(', ')} went back to their text in that document state; Redo brings the newer text back.` : '',
    ].filter(Boolean).join(' '))
    setError('')
  }, [clearPendingParameterDataCellEdits, restoreAuraEnvelopeDrafts, restoreScript, setActiveAction, setAuthorCodeFocus, setDebugBreakpoints, setDataSourceHistory, setError, setJsonDirty, setJsonText, setSuccess])

  const undoEditorChange = useCallback(() => {
    if (latestJsonDirtyRef.current || currentAuthoringSourceRef.current.jsonDirty || currentAuthoringSourceRef.current.invalid) {
      setError('Apply or reset your Source changes first, then undo or redo document changes.')
      return
    }
    const liveHistory = latestStateRef.current.documentHistory.editorHistory
    if (!liveHistory.past.length) return
    const priorScript = liveHistory.past[liveHistory.past.length - 1]
    const current = cloneScriptForHistory(latestCommittedScriptRef.current)
    setEditorHistory(previous => ({
      past: previous.past.slice(0, -1),
      future: [current, ...previous.future].slice(0, 30),
    }))
    applyHistoryChange(priorScript, 'Undid the last document change.')
  }, [applyHistoryChange, latestStateRef, setEditorHistory, setError])

  const redoEditorChange = useCallback(() => {
    if (latestJsonDirtyRef.current || currentAuthoringSourceRef.current.jsonDirty || currentAuthoringSourceRef.current.invalid) {
      setError('Apply or reset your Source changes first, then undo or redo document changes.')
      return
    }
    const liveHistory = latestStateRef.current.documentHistory.editorHistory
    if (!liveHistory.future.length) return
    const [nextScript, ...remainingFuture] = liveHistory.future
    if (!nextScript) return
    const current = cloneScriptForHistory(latestCommittedScriptRef.current)
    setEditorHistory(previous => ({
      past: [...previous.past, current].slice(-30),
      future: remainingFuture,
    }))
    applyHistoryChange(nextScript, 'Redid the document change.')
  }, [applyHistoryChange, latestStateRef, setEditorHistory, setError])

  useEffect(() => {
    if (!replayScreenshotSelection) return

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') closeReplayScreenshot()
    }

    window.addEventListener('keydown', handleKeyDown)
    return () => window.removeEventListener('keydown', handleKeyDown)
  }, [closeReplayScreenshot, replayScreenshotSelection])

  useEffect(() => {
    editCoalesceRef.current = null
    setAssistantChangeLog([])
    historyContext.current = []
    setEditorHistory({ past: [], future: [] })
  }, [scriptId, setEditorHistory])
  const hydratedInitialScriptRef = useRef<{ script: ScriptData; scriptId?: string | null } | null>(null)
  // The hydrated script still waiting for its opening selection.
  const pendingOpeningFocusRef = useRef<ScriptData | null>(null)

  // Imperative refetch used after a user saves/deletes a reusable block; the catalog
  // is keyed by protocol + project so saved blocks surface alongside the built-ins.
  const reloadAuthoringComponents = useCallback(() => {
    return api.listAuthoringComponents({ protocol: script.protocol, projectId })
      .then((response) => {
        setAuthoringComponents(response.components || [])
        setComponentLibraryStatus('ready')
      })
      .catch(() => {
        setComponentLibraryStatus('error')
      })
  }, [api, script.protocol, projectId])

  useEffect(() => {
    let cancelled = false
    setComponentLibraryStatus('loading')
    api.listAuthoringComponents({ protocol: script.protocol, projectId })
      .then((response) => {
        if (cancelled) return
        setAuthoringComponents(response.components || [])
        setComponentLibraryStatus('ready')
      })
      .catch(() => {
        if (cancelled) return
        setAuthoringComponents([])
        setComponentLibraryStatus('error')
      })
    return () => {
      cancelled = true
    }
  }, [api, script.protocol, projectId])

  const handleCopyReplaySnapshotSection = async (key: string, value: string) => {
    if (!navigator.clipboard?.writeText) return
    await navigator.clipboard.writeText(value)
    setCopiedReplaySnapshotSection(key)
  }

  const toggleReplayBrowserArtifact = (key: string, expanded: boolean) => {
    setExpandedReplayBrowserArtifacts(prev => ({
      ...prev,
      [key]: expanded,
    }))
  }

  const buildAutoParameterCandidates = (current: ScriptData): ParameterCandidate[] => {
    const buckets = new Map<string, { keyHint: string; value: string; occurrences: CandidateOccurrence[] }>()
    const add = (value: string, keyHint: string, occurrence: CandidateOccurrence) => {
      const normalizedValue = value.trim()
      if (!isLikelyParameterValue(normalizedValue)) return
      const bucketKey = `${keyHint}::${normalizedValue}`
      const bucket = buckets.get(bucketKey)
      if (bucket) {
        bucket.occurrences.push(occurrence)
      } else {
        buckets.set(bucketKey, { keyHint, value: normalizedValue, occurrences: [occurrence] })
      }
    }

    current.actions.forEach((action, actionIdx) => {
      const target = action.target || ''
      if (target) {
        const queryPart = target.includes('?') ? target.split('?')[1] : ''
        if (queryPart) {
          queryPart.split('&').forEach(pair => {
            const [rawKey, rawValue] = pair.split('=')
            if (!rawValue) return
            const key = decodeURIComponent(rawKey || 'query_value')
            const value = decodeURIComponent(rawValue || '')
            add(value, key, { actionIdx, field: 'target' })
          })
        }
      }

      const orderedHeaderNames = new Set(
        (action.header_list || []).map(header => header.name.trim().toLowerCase()).filter(Boolean),
      )
      if (action.header_list?.length) {
        action.header_list.forEach((header, headerIndex) => {
          add(String(header.value || ''), header.name || `header_${headerIndex + 1}`, {
            actionIdx,
            field: 'header',
            headerKey: header.name,
            headerIndex,
          })
        })
      }
      Object.entries(action.headers || {})
        .filter(([headerKey]) => !orderedHeaderNames.has(headerKey.trim().toLowerCase()))
        .forEach(([headerKey, headerValue]) => {
          add(String(headerValue || ''), headerKey, { actionIdx, field: 'header', headerKey })
        })

      const body = action.body || ''
      if (body) {
        try {
          const parsed = JSON.parse(body)
          const walk = (node: unknown, path: string[]) => {
            if (node === null || node === undefined) return
            if (typeof node === 'string' || typeof node === 'number' || typeof node === 'boolean') {
              const key = path[path.length - 1] || 'body_value'
              add(String(node), key, { actionIdx, field: 'body' })
              return
            }
            if (Array.isArray(node)) {
              node.forEach((child, idx) => walk(child, [...path, `item_${idx + 1}`]))
              return
            }
            if (typeof node === 'object') {
              Object.entries(node).forEach(([k, v]) => walk(v, [...path, k]))
            }
          }
          walk(parsed, [])
        } catch {
          const quoted = Array.from(body.matchAll(/"([^"]{3,})"/g))
          quoted.forEach((match, idx) => {
            add(match[1], `body_field_${idx + 1}`, { actionIdx, field: 'body' })
          })
        }
      }
    })

    return Array.from(buckets.entries())
      .map(([id, bucket]) => ({
        id,
        keyHint: bucket.keyHint,
        value: bucket.value,
        varName: sanitizeVarName(bucket.keyHint),
        occurrences: bucket.occurrences,
        selected: bucket.occurrences.length > 0,
      }))
      .sort((a, b) => b.occurrences.length - a.occurrences.length)
  }

  // A link's focus on a dataset or parameter: applied when the script is hydrated, and
  // again only for a new request while the same script stays open (a link to it).
  // Returns whether it found something to show.
  const appliedDataFocusRef = useRef('')
  const linkFocusErrorRef = useRef('')
  const clearLinkFocusError = useCallback(() => {
    const message = linkFocusErrorRef.current
    if (!message) return
    linkFocusErrorRef.current = ''
    setError(current => (current === message ? '' : current))
  }, [setError])
  const applyOpeningDataFocus = useCallback((target: ScriptDefinition, dataSourceName?: string | null, parameterName?: string | null): boolean => {
    clearLinkFocusError()
    let applied = false
    const datasetIndex = findDataSourceIndexByName(target.data_sources, dataSourceName)
    if (datasetIndex !== null) {
      openCenterTab('parameter-data')
      setDataWorkspaceSection('datasets')
      setOpenDataEditor(datasetIndex)
      applied = true
    } else if (dataSourceName) {
      // A name the script reads but does not hold is supplied at run time; any other name is ignored.
      const key = dataSourceName.trim().toLowerCase()
      const runTime = scriptDataUsage(target).find(usage => !usage.suppliedByScript && usage.alias.trim().toLowerCase() === key)
      if (runTime) {
        openCenterTab('parameter-data')
        setDataWorkspaceSection('shared')
        setSelectedSharedAlias(runTime.alias)
        applied = true
      }
    }
    if (!parameterName) return applied
    const parameters = target.parameters || []
    const wanted = parameterName.trim()
    let parameterIndex = parameters.findIndex(parameter => parameter.name === wanted)
    if (parameterIndex < 0) parameterIndex = parameters.findIndex(parameter => parameter.name?.toLowerCase() === wanted.toLowerCase())
    openCenterTab('parameter-data')
    if (parameterIndex < 0) {
      // Keep the dataset the link also named, if one was found.
      if (!applied) setDataWorkspaceSection('parameters')
      const message = `The link names the parameter ${wanted}, which this script does not have. The data tab is shown instead.`
      linkFocusErrorRef.current = message
      setSuccess('')
      setError(message)
      return true
    }
    setDataWorkspaceSection('parameters')
    const parameter = parameters[parameterIndex]
    setSelectedParameterIdx(parameterIndex)
    setOpenDataEditor(parameterReadsDataset(parameter) ? findDataSourceIndexByName(target.data_sources, parameter.data_source) : null)
    return true
  }, [clearLinkFocusError, openCenterTab, setDataWorkspaceSection, setError, setOpenDataEditor, setSuccess])
  const applyOpeningDataFocusRef = useRef(applyOpeningDataFocus)
  applyOpeningDataFocusRef.current = applyOpeningDataFocus

  useEffect(() => {
    if (!initialScript) return
    setHydratedScriptScope(prev => (prev.scriptId === scriptId && prev.initialScript === initialScript ? prev : { scriptId, initialScript }))
    const hydrated = hydratedInitialScriptRef.current
    if (hydrated?.script === initialScript && hydrated.scriptId === scriptId) return
    hydratedInitialScriptRef.current = { script: initialScript, scriptId }
    if (editorOwnsSavedEcho || (hydrated && hydrated.scriptId === scriptId && initialScriptDocumentKey === baselineJsonRef.current)) return
    if (initialRetainedDraft) {
      const formattedRetained = formatScriptJsonCached(initialRetainedDraft)
      latestCommittedScriptRef.current = initialRetainedDraft
      hydrateEditorState(initialRetainedDraft, formattedRetained)
      markBaseline(initialScript)
      hydratedBaselineOwnerRef.current = currentBaselineOwnerRef.current
      if (initialRetainedJsonText !== undefined) {
        setJsonText(initialRetainedJsonText)
        setJsonDirty(true)
        syncLiveJsonInputsRef.current?.({ script: initialRetainedDraft, jsonText: initialRetainedJsonText, jsonDirty: true })
      } else {
        syncLiveJsonInputsRef.current?.({ script: initialRetainedDraft, jsonText: formattedRetained, jsonDirty: false })
      }
      pendingOpeningFocusRef.current = initialRetainedDraft
      return
    }
    const alreadySeededOnMount = hydrated === null && initialSeedRef.current === initialScript
    initialSeedRef.current = null
    if (!alreadySeededOnMount) {
      const formattedInitial = initialScriptDocumentKey ?? formatScriptJsonCached(initialScript)
      latestCommittedScriptRef.current = initialScript
      hydrateEditorState(initialScript, formattedInitial)
      syncLiveJsonInputsRef.current?.({ script: initialScript, jsonText: formattedInitial, jsonDirty: false })
    }
    hydratedBaselineOwnerRef.current = currentBaselineOwnerRef.current
    setRawDataWorkspaceSection('parameters')
    setDataWorkspaceUserChoseSection(false)
    setAuthorCodeFocus(null)
    setShowFullScriptJson(false)

		const focusedActionIndex = findActionIndexByName(initialScript.actions, initialFocusedActionName)
		if (focusedActionIndex !== null) {
			setActiveAction(focusedActionIndex)
      setAuthorCodeFocus({ phase: 'action', actionIndex: focusedActionIndex })
      setShowFullScriptJson(false)
      setAuthorCompanionMode('primary')
      setScriptJsonSidebarTab('details')
      setAuthorRightSidebarCollapsed(false)
      setOpenSections(prev => ({ ...prev, import: false }))
		}

    if (initialFocusedSection === 'runtime') {
      openCenterTab('runtime-settings')
      setOpenSections(prev => ({ ...prev, runtime: true }))
    }

  if (initialFocusedRuntimeArea) {
      openImportedRuntimeSettings(initialFocusedRuntimeArea)
    }

    if (initialFocusedSection === 'parameter-data') {
      openCenterTab('parameter-data')
    }

    const dataFocusApplied = applyOpeningDataFocus(initialScript, initialFocusedDataSourceName, initialFocusedParameterName)
    appliedDataFocusRef.current = dataFocusKey(initialFocusedDataSourceName, initialFocusedParameterName, initialFocusRequest)

    // Nothing asked for: open on the first problem once this script's
    // problems are known (see the effect after Author Problems).
    pendingOpeningFocusRef.current = focusedActionIndex === null && !initialFocusedSection && !initialFocusedRuntimeArea && !dataFocusApplied
      ? initialScript
      : null
  }, [initialScriptDocumentKey, editorOwnsSavedEcho, initialRetainedDraft, initialRetainedJsonText, setJsonDirty, setJsonText, markBaseline, baselineJsonRef, hydrateEditorState, initialFocusedActionName, initialFocusedDataSourceName, initialFocusedParameterName, initialFocusRequest, initialFocusedRuntimeArea, initialFocusedSection, initialScript, applyOpeningDataFocus, openCenterTab, openImportedRuntimeSettings, scriptId, setActiveAction, setAuthorCodeFocus, setAuthorCompanionMode, setDataWorkspaceSection, setOpenDataEditor, setOpenSections, setScriptJsonSidebarTab, setShowFullScriptJson])

  const dataFocusRequestKey = dataFocusKey(initialFocusedDataSourceName, initialFocusedParameterName, initialFocusRequest)
  useEffect(() => {
    // Runs after hydration, when the request or the script copy changes (never because
    // the callback did): a request that hydration did not apply is applied here once.
    if (!dataFocusRequestKey || dataFocusRequestKey === appliedDataFocusRef.current || !initialScript) return
    if (!hydratedInitialScriptRef.current || hydratedInitialScriptRef.current.script !== initialScript) return
    appliedDataFocusRef.current = dataFocusRequestKey
    // The link chose what to show: the open-on-first-problem fallback stands down.
    if (applyOpeningDataFocusRef.current(latestCommittedScriptRef.current || initialScript, initialFocusedDataSourceName, initialFocusedParameterName)) pendingOpeningFocusRef.current = null
  }, [dataFocusRequestKey, initialScript]) // eslint-disable-line react-hooks/exhaustive-deps

  const selectAuthorPhaseIndex = (phase: ScriptActionPhase, index: number | null) => {
    cancelPendingBodyFocus()
    setActiveAction(phase === 'action' ? index : null)
    setAuthorCodeFocus(index === null ? null : { phase, actionIndex: index })
    setShowFullScriptJson(false)
    if (index !== null) {
      setAuthorRightSidebarCollapsed(false)
    }
    if (index !== null && effectiveActiveCenterTabId === SCRIPT_JSON_TAB_ID) {
      selectJsonDetailsTab()
    }
  }

  const selectAuthorAction = (index: number | null) => {
    selectAuthorPhaseIndex('action', index)
  }

  const selectParameterData = useCallback((index: number | null) => {
    clearLinkFocusError()
    if (index !== null) setDataWorkspaceSection('parameters')
    setSelectedParameterIdx(index)
    const parameter = index !== null ? script.parameters?.[index] || null : null
    if (!parameter) {
      setOpenDataEditor(null)
      return
    }
    const sourceIndex = parameterReadsDataset(parameter)
      ? findDataSourceIndexByName(script.data_sources, parameter.data_source)
      : null
    setOpenDataEditor(sourceIndex)
  }, [clearLinkFocusError, script.data_sources, script.parameters, setDataWorkspaceSection, setOpenDataEditor])

  const selectSidebarAction = (index: number) => {
    if (sourceReview && effectiveActiveCenterTabId === 'imported-metadata') {
      setActiveAction(index)
      setAuthorCodeFocus({ phase: 'action', actionIndex: index })
      setShowFullScriptJson(false)
      focusSourceMappingForAction(index)
      return
    }
    selectAuthorAction(index)
  }

  // The outline selects in place (keepCenterTab): the open tab stays, so DSL
  // and Source Mapping follow the selection. Links to a step from elsewhere,
  // such as a problem or a data usage, open the Action editor.
  // `focusInspector: false` selects without moving focus (the outline's row menu has it).
  const selectAuthorPhaseAction = (
    row: ScriptPhaseActionRow,
    { keepCenterTab = false, focusInspector = true, section = 'request' }: { keepCenterTab?: boolean; focusInspector?: boolean; section?: string } = {},
  ) => {
    setAuthorOverview(false)
    if (!keepCenterTab) openCenterTab(ACTION_LIST_TAB_ID)
    cancelPendingBodyFocus()
    requestInspectorSection(section)
    // From the row menu, a narrow layout keeps showing the outline.
    if (focusInspector) {
      setNarrowAuthorPane('editor')
      requestInspectorFocus({ phase: row.phase, actionIndex: row.actionIndex })
    }
    setAuthorRightSidebarCollapsed(false)
    setSelectedOutlineParameterName(null)
    selectJsonDetailsTab()
    if (row.phase === 'action') {
      selectSidebarAction(row.actionIndex)
      return
    }
    selectAuthorPhaseIndex(row.phase, row.actionIndex)
  }
  const selectAuthorPhaseActionRef = useRef(selectAuthorPhaseAction)
  selectAuthorPhaseActionRef.current = selectAuthorPhaseAction

  const focusNestedStep = (phase: ScriptActionPhase, actionIndex: number, stepPath: string[], key: string, label: string, { keepCenterTab = false, focusInspector = true } = {}) => {
    setAuthorOverview(false)
    if (!keepCenterTab) openCenterTab(ACTION_LIST_TAB_ID)
    cancelPendingBodyFocus()
    requestInspectorSection('request')
    if (focusInspector) {
      setNarrowAuthorPane('editor')
      requestInspectorFocus({ phase, actionIndex, stepPath })
    }
    setAuthorRightSidebarCollapsed(false)
    setSelectedOutlineParameterName(null)
    selectJsonDetailsTab()
    setActiveAction(null)
    setAuthorCodeFocus({ phase, actionIndex, stepPath, key, label })
    setShowFullScriptJson(false)
  }
  // Opens the step a problem names: a nested one (a gated request inside a
  // transaction) as the outline opens it, else its action.
  const selectAuthorStep = (row: ScriptPhaseActionRow, stepPath?: string[]) => {
    const nested = stepPath?.length ? resolveNestedAction(row.action, stepPath) : null
    if (!stepPath?.length || !nested) {
      selectAuthorPhaseAction(row)
      return
    }
    focusNestedStep(row.phase, row.actionIndex, stepPath, authorFocusKey({ phase: row.phase, actionIndex: row.actionIndex, stepPath }), nested.name || humanizeStepSegment(stepPath[stepPath.length - 1]))
  }
  const selectAuthorStepRef = useRef(selectAuthorStep)
  selectAuthorStepRef.current = selectAuthorStep
  const selectAuthorNestedItem = (item: Extract<DebugRailRenderRow, { kind: 'container' | 'leaf' }>, options?: { keepCenterTab?: boolean; focusInspector?: boolean }) => {
    const label = item.kind === 'leaf'
      ? item.childAction.name || item.name || humanizeStepSegment(item.stepPath[item.stepPath.length - 1] || '')
      : item.name
    focusNestedStep(item.row.phase, item.row.actionIndex, item.stepPath, item.key, label, options)
  }

  const [followExecution, setFollowExecution] = useState(true)
  const followExecutionRef = useRef(true)
  const changeFollowExecution = (enabled: boolean) => { setRuntimeFrameSourcePath(null); followExecutionRef.current = enabled; setFollowExecution(enabled) }
  const adoptNativeReplayEvents = useCallback((incoming: BrowserReplayEvent[] | undefined, authoritative = false): BrowserReplayEvent[] => {
    if (!incoming) return nativeReplayEventsRef.current.filter(Boolean)
    const next = authoritative ? [] as BrowserReplayEvent[] : nativeReplayEventsRef.current.slice()
    incoming.forEach((event, position) => {
      if (!event || typeof event !== 'object' || typeof event.action_type !== 'string') return
      const index = Number.isInteger(event.event_index) && (event.event_index ?? -1) >= 0
        ? event.event_index!
        : position
      next[index] = event
    })
    nativeReplayEventsRef.current = next
    return next.filter(Boolean)
  }, [])
  const finalizeNativeReplay = useCallback((
    sessionId: string,
    outcome: {
      phase: 'completed' | 'failed' | 'stopped'
      report: BrowserReplayReport | null
      events?: BrowserReplayEvent[]
      sessionError?: string
      unavailable?: boolean
      runtimeEvidenceUnavailable?: boolean
    },
  ) => {
    if (!nativeReplayRunningRef.current || nativeReplaySessionIdRef.current !== sessionId || !editorMountedRef.current) return
    if (outcome.report?.replay_session_id && outcome.report.replay_session_id !== sessionId) return
    const isEvidenceUnavailable = Boolean(
      nativeReplayEvidenceUnavailableRef.current
      || outcome.runtimeEvidenceUnavailable
      || runtimeEvidenceUnavailable(outcome.report),
    )
    nativeReplayRunningRef.current = false
    setNativeReplayRunning(false)
    setNativeReplayUnavailable(Boolean(outcome.unavailable))
    setRuntimeInspectionMode(prev => prev === 'selected' ? 'selected' : 'retained')
    if (isEvidenceUnavailable) {
      nativeReplayEvidenceUnavailableRef.current = true
      setUnavailableRuntimeSessionId(sessionId)
    }
    const isStopped = outcome.phase === 'stopped' || Boolean(outcome.report?.stopped)
    const resolvedEvents = Array.isArray(outcome.report?.events)
      ? outcome.report.events.filter(Boolean)
      : (outcome.events?.length ? outcome.events : nativeReplayEventsRef.current.filter(Boolean))
    const nowIso = new Date().toISOString()
    const startedAt = outcome.report?.started_at || nativeReplayStartedAtRef.current || resolvedEvents[0]?.started_at || nowIso
    const completedAt = outcome.report?.completed_at || resolvedEvents[resolvedEvents.length - 1]?.completed_at || nowIso
    const succeeded = !isStopped && outcome.phase === 'completed' && (
      outcome.report ? Boolean(outcome.report.success) : resolvedEvents.length > 0 && resolvedEvents.every(ev => ev.success)
    )
    const fallbackError = !isStopped && !succeeded && !outcome.report?.error
      ? (outcome.sessionError || resolvedEvents.find(ev => !ev.success && ev.error_message)?.error_message || (!outcome.report ? 'Native browser replay ended without a completion report.' : undefined))
      : undefined
    const group = outcome.report?.group || nativeReplayGroupRef.current || `${currentRunRef.current?.scriptName || 'script'}-browser-replay`
    const rawFinalReport: BrowserReplayReport = {
      ...(outcome.report || {
        group,
        protocol: 'browser',
        started_at: startedAt,
        completed_at: completedAt,
        success: false,
        events: resolvedEvents,
      }),
      replay_session_id: outcome.report?.replay_session_id || sessionId,
      group,
      protocol: outcome.report?.protocol || 'browser',
      started_at: startedAt,
      completed_at: completedAt,
      stopped: isStopped ? true : undefined,
      success: succeeded,
      error: isStopped ? undefined : (outcome.report?.error || fallbackError),
      events: resolvedEvents,
      runtime_evidence_unavailable: isEvidenceUnavailable ? true : outcome.report?.runtime_evidence_unavailable,
    }
    const finalReport = isEvidenceUnavailable ? omitUnavailableReplayReport(rawFinalReport) : rawFinalReport
    const harAvailable = Boolean(outcome.report && !outcome.unavailable && !isEvidenceUnavailable)
    setNativeReplayHarAvailable(harAvailable)
    const sessionStatus: ScriptDebugSession['status'] = isStopped ? 'stopped' : succeeded ? 'completed' : 'failed'
    const rawSyntheticSession: ScriptDebugSession = {
      id: finalReport.replay_session_id || sessionId,
      group: rawFinalReport.group,
      protocol: rawFinalReport.protocol || 'browser',
      status: sessionStatus,
      log_level: currentRunRef.current?.options.logLevel || 'info',
      current_event_index: finalReport.events.length,
      started_at: finalReport.started_at,
      completed_at: finalReport.completed_at,
      error: rawFinalReport.error,
      events: rawFinalReport.events,
      report: rawFinalReport,
      runtime_evidence_unavailable: rawFinalReport.runtime_evidence_unavailable,
      har: {
        eligible: true,
        available: harAvailable,
        retained_request_count: isEvidenceUnavailable ? 0 : finalReport.events.reduce((sum, ev) => sum + (ev.network_entries?.length ?? 0), 0),
        reason: harAvailable
          ? undefined
          : isEvidenceUnavailable
            ? 'Runtime evidence unavailable.'
            : 'No network traffic was retained for this run.',
        limitations: 'Contains retained traffic only. Bodies, redirect hops, and measured timing phases follow the run’s capture options and may be unavailable. Capture and retention limits apply.',
      },
    }
    const syntheticSession = isEvidenceUnavailable
      ? { ...omitUnavailableReplaySession(rawSyntheticSession), har: rawSyntheticSession.har }
      : rawSyntheticSession
    setBrowserReplaySession(syntheticSession)
    setReplayReport(finalReport)
    setNativeReplayReport(finalReport)
    setExpandedReplayEvent(finalReport.events.length > 0 ? replayEvidenceIndex(finalReport) : null)
    setReplayActivity(prev => upsertReplayActivity(prev, {
      id: 'complete',
      kind: syntheticSession.status === 'failed' ? 'error' : 'complete',
      title: syntheticSession.status === 'completed'
        ? 'Native browser replay completed successfully'
        : syntheticSession.status === 'stopped'
          ? 'Native browser replay stopped'
          : 'Native browser replay completed with failures',
      detail: finalReport.error,
      timestamp: finalReport.completed_at,
      success: syntheticSession.status === 'completed' ? true : syntheticSession.status === 'failed' ? false : undefined,
    }))
  }, [setBrowserReplaySession, setExpandedReplayEvent, setReplayActivity, setReplayReport])
  const handleReplaySocketMessage = useCallback((message: WSMessage) => {
    const msg = message as ReplayWSMessage
    const activeNativeId = nativeReplayRunningRef.current ? nativeReplaySessionIdRef.current : null
    if (activeNativeId && msg.replay_session_id === activeNativeId && (
      msg.type === 'browser_replay_event'
      || msg.type === 'browser_replay_completed'
      || msg.type === 'browser_replay_failed'
      || msg.type === 'browser_replay_stopped'
    )) {
      const msgEvidenceUnavailable = runtimeEvidenceUnavailable(msg, msg.session, msg.report, msg.session?.report)
      if (msgEvidenceUnavailable) {
        nativeReplayEvidenceUnavailableRef.current = true
        setUnavailableRuntimeSessionId(activeNativeId)
      }
      if (msg.type === 'browser_replay_event' && msg.event && typeof msg.event === 'object' && typeof msg.event.action_type === 'string') {
        const replayEvent = msg.event
        const idx = Number.isInteger(replayEvent.event_index) && (replayEvent.event_index ?? -1) >= 0
          ? replayEvent.event_index!
          : (typeof msg.event_index === 'number' && msg.event_index >= 0 ? msg.event_index : nativeReplayEventsRef.current.length)
        const next = nativeReplayEventsRef.current.slice()
        next[idx] = replayEvent
        nativeReplayEventsRef.current = next
        const compactEvents = next.filter(Boolean)
        setBrowserReplaySession(prev => prev && prev.id === activeNativeId && !prev.completed_at ? {
          ...prev,
          current_event_index: compactEvents.length,
          current_event: replayEvent,
          events: compactEvents,
        } : prev)
        setReplayReport(prev => prev && !prev.completed_at && prev.replay_session_id === activeNativeId ? {
          ...prev,
          events: compactEvents,
          success: prev.success && replayEvent.success,
          error: prev.error || replayEvent.error_message,
        } : prev)
        setReplayActivity(prev => upsertReplayActivity(prev, {
          id: `event-${idx}`,
          kind: 'event',
          title: `${replayEvent.action_name || replayEvent.action_type || 'Action'} ${replayEvent.success ? 'completed' : 'failed'}`,
          detail: replayEvent.success
            ? (replayEvent.target || replayEvent.selector || replayEvent.action_type)
            : (replayEvent.error_message || replayEvent.target || replayEvent.action_type),
          timestamp: replayEvent.completed_at || replayEvent.started_at || new Date().toISOString(),
          success: replayEvent.success,
          changedVariables: Object.keys(appliedReplayExtractions(replayEvent)),
        }))
        const compactIdx = compactEvents.indexOf(replayEvent)
        if (followExecutionRef.current && compactIdx >= 0) setExpandedReplayEvent(compactIdx)
        return
      }
      const terminalPhase: 'completed' | 'failed' | 'stopped' = msg.type === 'browser_replay_completed'
        ? 'completed'
        : msg.type === 'browser_replay_stopped'
          ? 'stopped'
          : 'failed'
      const msgReport = msg.report && Array.isArray(msg.report.events)
        ? msg.report
        : (msg.session?.report && Array.isArray(msg.session.report.events) ? msg.session.report : null)
      const mergedEvents = adoptNativeReplayEvents(msgReport?.events ?? msg.session?.events, Boolean(msgReport?.events))
      finalizeNativeReplay(activeNativeId, {
        phase: terminalPhase,
        report: msgReport,
        events: mergedEvents,
        sessionError: replaySessionFailureMessage(msg.session, mergedEvents) || (typeof msg.error === 'string' ? msg.error : undefined),
        runtimeEvidenceUnavailable: msgEvidenceUnavailable,
      })
      return
    }
    const trackedSessionId = activeReplaySessionId || (replayStartPending ? replayStartAttemptRef.current?.sessionId : null)
    if (!trackedSessionId || (msg.replay_session_id !== trackedSessionId && msg.debug_session_id !== trackedSessionId)) return

    const latestSession = browserReplaySessionRef.current
    const concurrencySession = activeConcurrencyModeRef.current || isConcurrencySession(latestSession, currentRunRef.current?.concurrency)
    if (msg.type === 'script_debug_concurrency_progress') {
      if (!concurrencySession || !replayingRef.current || DEBUG_TERMINAL_STATUSES.has(latestSession?.status || '')) return
      if (runtimeAdmissionRef.current.incarnation && msg.session_incarnation !== runtimeAdmissionRef.current.incarnation) return
      if (msg.progress) setConcurrencyProgress(msg.progress)
      return
    }

    if (msg.session) {
      if (!admitRuntimeSession({ ...msg.session, runtime_evidence_unavailable: runtimeEvidenceUnavailable(msg, msg.session, msg.report, msg.session.report) }, 'socket')) return
    } else {
      const status = msg.status || (msg.type.includes('completed') ? 'completed' : msg.type.includes('failed') && !msg.event ? 'failed' : msg.type.includes('stopped') ? 'stopped' : msg.type.includes('paused') ? 'paused' : msg.type.includes('started') || msg.type.includes('resumed') ? 'running' : undefined)
      const currentAdmission = runtimeAdmissionRef.current
      const sameRevisionRunningConcurrencyEvent = (
        concurrencySession
        && msg.type === 'script_debug_event'
        && Boolean(msg.event)
        && !runtimeEvidenceUnavailable(msg, msg.report)
        && currentAdmission.incarnation !== null
        && !currentAdmission.terminal
        && currentAdmission.runtime === null
        && msg.session_incarnation === currentAdmission.incarnation
        && canonicalRuntimeRevision(msg.state_revision)
        && currentAdmission.revision === msg.state_revision
        && (!status || (status === 'running' && (!latestSession?.status || latestSession.status === 'running')))
      )
      if (!sameRevisionRunningConcurrencyEvent) {
        const result = admitDebugRuntimeDelta(currentAdmission, { session_id: trackedSessionId, session_incarnation: msg.session_incarnation, state_revision: msg.state_revision, status, runtime_evidence_unavailable: runtimeEvidenceUnavailable(msg, msg.report) })
        publishRuntimeAdmission(result.state)
        if (!result.accepted) return
        if (status) setBrowserReplaySession(previous => previous ? { ...previous, status } : previous)
      }
    }

    if (msg.type === 'script_debug_started' && msg.session) {
      const session = msg.session
      const startedIsConcurrency = isConcurrencySession(session, currentRunRef.current?.concurrency) || activeConcurrencyModeRef.current
      let startedEvents = session.events || []
      if (startedIsConcurrency) {
        if (runtimeEvidenceUnavailable(session, session.report)) {
          concurrencyEvidenceRef.current = { sessionId: session.id, events: [], logs: [] }
          concurrencyCursorRef.current = { sessionId: session.id, eventsAfter: -1, logsAfter: -1 }
          setBrowserReplaySession(session)
          startedEvents = []
        } else {
          const base = concurrencyEvidenceRef.current.sessionId === session.id ? concurrencyEvidenceRef.current : { sessionId: session.id, events: [], logs: [] }
          const mergedEvents = mergeConcurrencyCursorEvents(base.events, session.events)
          const mergedLogs = mergeConcurrencyCursorLogs(base.logs, session.logs)
          concurrencyEvidenceRef.current = { sessionId: session.id, events: mergedEvents, logs: mergedLogs }
          concurrencyCursorRef.current = {
            sessionId: session.id,
            eventsAfter: Math.max(concurrencyCursorRef.current.sessionId === session.id ? concurrencyCursorRef.current.eventsAfter : -1, highestConcurrencyEventCursor(mergedEvents)),
            logsAfter: Math.max(concurrencyCursorRef.current.sessionId === session.id ? concurrencyCursorRef.current.logsAfter : -1, highestConcurrencyLogCursor(mergedLogs)),
          }
          setBrowserReplaySession({ ...session, events: mergedEvents, logs: mergedLogs })
          startedEvents = mergedEvents
        }
      } else {
        setBrowserReplaySession(session)
      }
      setReplayReport(prev => prev ? {
        ...prev,
        group: session.group || prev.group,
        protocol: session.protocol || prev.protocol,
        started_at: session.started_at || prev.started_at,
        completed_at: '',
        success: true,
        error: undefined,
        events: startedIsConcurrency && startedEvents.length === 0 ? prev.events : startedEvents,
        final_variables: session.report?.final_variables,
      } : {
        group: session.group || 'script-debug',
        protocol: session.protocol || 'http',
        started_at: session.started_at || new Date().toISOString(),
        completed_at: '',
        success: true,
        events: startedEvents,
        final_variables: session.report?.final_variables,
      })
      setReplayActivity(prev => upsertReplayActivity(prev, {
        id: 'start',
        kind: 'start',
        title: 'Debugger started',
        detail: `${session.group || 'script debug'} · ${session.log_level || 'info'} logs`,
        timestamp: session.started_at || new Date().toISOString(),
      }))
      setExpandedReplayEvent(null)
      setExpandedReplayBrowserArtifacts({})
      return
    }

    if ((msg.type === 'script_debug_action' || msg.type === 'script_debug_action_started' || msg.type === 'action_started') && (msg.session || msg.action)) {
      const session = msg.session
      if (session) { setBrowserReplaySession(session); setDebugBreakpoints(session.breakpoints || []) }
      const currentAction = msg.action || session?.current_action
      if (currentAction) {
        setReplayActivity(prev => upsertReplayActivity(prev, {
          id: msg.type.includes('started') ? `started-${currentAction.phase}-${currentAction.action_index}` : `ready-${currentAction.phase}-${currentAction.action_index}`,
          kind: 'event',
          title: `${msg.type.includes('started') ? 'Started' : 'Ready'}: ${currentAction.action_name || 'next action'}`,
          detail: `${formatDebugPhaseLabel(currentAction.phase)} ${currentAction.action_index + 1}`,
          timestamp: new Date().toISOString(),
        }))
      }
      return
    }

    if ((msg.type === 'script_debug_event' || msg.type === 'script_debug_action_completed' || msg.type === 'script_debug_action_failed') && msg.event) {
      const replayEvent = msg.event
      const eventIsConcurrency = isConcurrencySession(msg.session, currentRunRef.current?.concurrency) || activeConcurrencyModeRef.current
      const eventUnavailable = runtimeEvidenceUnavailable(msg, msg.session, msg.report, msg.session?.report)
      if (eventIsConcurrency) {
        if (eventUnavailable) {
          concurrencyEvidenceRef.current = { sessionId: trackedSessionId, events: [], logs: [] }
          concurrencyCursorRef.current = { sessionId: trackedSessionId, eventsAfter: -1, logsAfter: -1 }
          if (msg.session) setBrowserReplaySession(msg.session)
        } else {
          const base = concurrencyEvidenceRef.current.sessionId === trackedSessionId ? concurrencyEvidenceRef.current : { sessionId: trackedSessionId, events: [], logs: [] }
          const indexedEvent = typeof msg.event_index === 'number' && msg.event_index >= 0
            ? { ...replayEvent, event_index: msg.event_index }
            : replayEvent
          const mergedEvents = mergeConcurrencyCursorEvents(base.events, [indexedEvent])
          concurrencyEvidenceRef.current = { sessionId: trackedSessionId, events: mergedEvents, logs: base.logs }
          concurrencyCursorRef.current = {
            sessionId: trackedSessionId,
            eventsAfter: Math.max(
              concurrencyCursorRef.current.sessionId === trackedSessionId ? concurrencyCursorRef.current.eventsAfter : -1,
              highestConcurrencyEventCursor(mergedEvents),
            ),
            logsAfter: concurrencyCursorRef.current.sessionId === trackedSessionId ? concurrencyCursorRef.current.logsAfter : -1,
          }
          if (msg.session) {
            setBrowserReplaySession({ ...msg.session, events: mergedEvents, logs: base.logs })
          } else {
            setBrowserReplaySession(prev => (prev ? { ...prev, events: mergedEvents } : prev))
          }
        }
      } else if (msg.session) {
        setBrowserReplaySession(msg.session)
      }
      setReplayReport(prev => {
        if (!prev) return prev
        const nextEvents = mergeReplayEvent(prev.events, replayEvent, msg.event_index)
        return {
          ...prev,
          events: nextEvents,
          success: prev.success && replayEvent.success,
          error: prev.error || replayEvent.error_message,
        }
      })
      const replayIndex = typeof msg.event_index === 'number' && msg.event_index >= 0 ? msg.event_index : 0
      setReplayActivity(prev => upsertReplayActivity(prev, {
        id: `event-${replayIndex}`,
        kind: 'event',
        title: `${replayEvent.action_name || 'Action'} ${replayEvent.success ? 'completed' : 'failed'}`,
        detail: replayEvent.success
          ? `${replayEvent.method || replayEvent.action_type} ${replayEvent.target}`
          : replayEvent.error_message || `${replayEvent.method || replayEvent.action_type} ${replayEvent.target}`,
        timestamp: replayEvent.completed_at || replayEvent.started_at,
        success: replayEvent.success,
        changedVariables: Object.keys(appliedReplayExtractions(replayEvent)),
      }))
      if (!eventIsConcurrency && typeof msg.event_index === 'number' && msg.event_index >= 0) {
        if (followExecutionRef.current) setExpandedReplayEvent(msg.event_index)
        setDebugDetailCollapsed(false)
      }
      return
    }

    if ((msg.type === 'script_debug_paused' || msg.type === 'script_debug_resumed' || msg.type === 'script_debug_breakpoints_updated' || msg.type === 'script_debug_options_updated') && msg.session) {
      const session = msg.session
      setBrowserReplaySession(session)
      if (msg.type === 'script_debug_breakpoints_updated') {
        setDebugBreakpoints(session.breakpoints || [])
      }
      // Keep the local toggle in sync with the server's authoritative state.
      if (typeof session.break_on_failure === 'boolean') {
        setReplayOptions(prev => prev.breakOnFailure === session.break_on_failure ? prev : { ...prev, breakOnFailure: session.break_on_failure! })
      }
      const isPaused = msg.type === 'script_debug_paused'
      // Following execution, a pause shows the action about to run rather than
      // the one that just ran, unless the pause is at a failure.
      if (isPaused && followExecutionRef.current && session.current_event?.success !== false) setExpandedReplayEvent(null)
      const activityId = msg.type === 'script_debug_breakpoints_updated'
        ? 'breakpoints'
        : msg.type === 'script_debug_options_updated'
          ? 'options'
          : isPaused ? 'paused' : 'resumed'
      const activityTitle = msg.type === 'script_debug_breakpoints_updated'
        ? 'Breakpoints updated'
        : msg.type === 'script_debug_options_updated'
          ? `Break on failure ${session.break_on_failure ? 'on' : 'off'}`
          : isPaused ? 'Debugger paused' : 'Debugger resumed'
      setReplayActivity(prev => upsertReplayActivity(prev, {
        id: activityId,
        kind: 'event',
        title: activityTitle,
        detail: session.current_action
          ? `${formatDebugPhaseLabel(session.current_action.phase)} ${session.current_action.action_index + 1}: ${session.current_action.action_name || 'next action'}${formatDebugLeafSuffix(session.current_action)}`
          : session.group || 'script debug',
        timestamp: new Date().toISOString(),
      }))
      return
    }

    if ((msg.type === 'script_debug_completed' || msg.type === 'script_debug_failed' || msg.type === 'script_debug_stopped') && (msg.report || msg.session)) {
      const msgEvidenceUnavailable = runtimeEvidenceUnavailable(msg, msg.session, msg.report, msg.session?.report)
      const msgIsConcurrency = isConcurrencySession(msg.session, currentRunRef.current?.concurrency) || activeConcurrencyModeRef.current
      const report = msg.report || msg.session?.report || null
      const finalized = isFinalizedDebugSession(msg.session, report)
      const completedAt = msg.session?.completed_at || report?.completed_at
      const messageSessionId = msg.session?.id || msg.debug_session_id || msg.replay_session_id || trackedSessionId
      let mergedConcurrencyEvents: BrowserReplayEvent[] | null = null
      let mergedConcurrencyLogs: ScriptDebugSession['logs'] | undefined
      if (msgIsConcurrency) {
        if (msgEvidenceUnavailable) {
          concurrencyEvidenceRef.current = { sessionId: messageSessionId, events: [], logs: [] }
          concurrencyCursorRef.current = { sessionId: messageSessionId, eventsAfter: -1, logsAfter: -1 }
          mergedConcurrencyEvents = []
          mergedConcurrencyLogs = []
        } else {
          const base = concurrencyEvidenceRef.current.sessionId === messageSessionId ? concurrencyEvidenceRef.current : { sessionId: messageSessionId, events: [], logs: [] }
          const withSession = mergeConcurrencyCursorEvents(base.events, msg.session?.events)
          mergedConcurrencyEvents = finalized && report?.events
            ? mergeConcurrencyCursorEvents(withSession, report.events)
            : withSession
          mergedConcurrencyLogs = mergeConcurrencyCursorLogs(base.logs, msg.session?.logs)
          concurrencyEvidenceRef.current = { sessionId: messageSessionId, events: mergedConcurrencyEvents, logs: mergedConcurrencyLogs }
          concurrencyCursorRef.current = {
            sessionId: messageSessionId,
            eventsAfter: Math.max(
              concurrencyCursorRef.current.sessionId === messageSessionId ? concurrencyCursorRef.current.eventsAfter : -1,
              highestConcurrencyEventCursor(mergedConcurrencyEvents),
            ),
            logsAfter: Math.max(
              concurrencyCursorRef.current.sessionId === messageSessionId ? concurrencyCursorRef.current.logsAfter : -1,
              highestConcurrencyLogCursor(mergedConcurrencyLogs),
            ),
          }
        }
      }
      if (msg.session) {
        if (msgIsConcurrency) {
          setBrowserReplaySession(msgEvidenceUnavailable ? msg.session : {
            ...msg.session,
            events: mergedConcurrencyEvents || [],
            logs: mergedConcurrencyLogs,
          })
        } else {
          setBrowserReplaySession(msg.session)
        }
      } else if (msgIsConcurrency) {
        setBrowserReplaySession(prev => prev ? {
          ...prev,
          events: mergedConcurrencyEvents || [],
          ...(mergedConcurrencyLogs ? { logs: mergedConcurrencyLogs } : {}),
        } : prev)
      }
      if (!finalized) {
        // Stop is a two-phase transition: the first event acknowledges the
        // cancellation request, while the worker is still draining and has no
        // CompletedAt/final report. Keep tracking the session so polling or the
        // later terminal event can publish the authoritative result.
        setReplayReport(prev => prev ? {
          ...prev,
          events: mergedConcurrencyEvents && mergedConcurrencyEvents.length ? mergedConcurrencyEvents : msg.session?.events?.length ? msg.session.events : prev.events,
          error: msg.session?.error || prev.error,
        } : prev)
        setReplayActivity(prev => upsertReplayActivity(prev, {
          id: 'stopping',
          kind: 'event',
          title: 'Debugger stopping',
          detail: msg.session?.error || 'Cancellation requested; waiting for the active action to finish.',
          timestamp: new Date().toISOString(),
        }))
        return
      }
      if (!completedAt) return
      if (replayStartAttemptRef.current?.sessionId === messageSessionId) {
        replayStartAttemptRef.current.terminalObserved = true
      }
      if (msgIsConcurrency) {
        activeConcurrencyModeRef.current = false
        setConcurrencyProgress(null)
      }
      const resolvedReport = report ? {
        ...report,
        events: msgIsConcurrency ? (mergedConcurrencyEvents || []) : report.events,
        replay_session_id: report.replay_session_id || msg.session?.id || trackedSessionId,
        completed_at: report.completed_at || completedAt,
      } : null
      if (resolvedReport) {
        setReplayReport(resolvedReport)
      } else {
        setReplayReport(prev => prev ? {
          ...prev,
          replay_session_id: prev.replay_session_id || msg.session?.id || trackedSessionId,
          ...(msgIsConcurrency ? { events: mergedConcurrencyEvents || prev.events } : {}),
          completed_at: completedAt,
          success: msg.type === 'script_debug_completed',
          error: msg.session?.error || prev.error,
        } : prev)
      }
      const title = msg.type === 'script_debug_completed'
        ? 'Debugger completed successfully'
        : msg.type === 'script_debug_stopped'
          ? 'Debugger stopped'
          : 'Debugger completed with failures'
      setReplayActivity(prev => upsertReplayActivity(prev, {
        id: 'complete',
        kind: msg.type === 'script_debug_failed' ? 'error' : 'complete',
        title,
        detail: report?.error || msg.session?.error,
        timestamp: completedAt,
        success: msg.type === 'script_debug_completed' ? true : msg.type === 'script_debug_failed' ? false : undefined,
      }))
      if (resolvedReport) {
        if (followExecutionRef.current) setExpandedReplayEvent(replayEvidenceIndex(resolvedReport))
        if (resolvedReport.events.length > 0) setDebugDetailCollapsed(false)
      }
      setExpandedReplayBrowserArtifacts({})
      setActiveReplaySessionId(null)
      setReplaying(false)
      return
    }

    if (msg.type === 'browser_replay_started' && msg.session) {
      const session = msg.session
      setBrowserReplaySession(prev => {
        if (prev?.id === session.id && prev.status === 'paused' && session.status === 'running') {
          return { ...session, status: 'paused' }
        }
        return session
      })
      setReplayReport(prev => prev ? {
        ...prev,
        group: session.group || prev.group,
        protocol: session.protocol || prev.protocol,
        started_at: session.started_at || prev.started_at,
      } : {
        group: session.group || 'browser-replay',
        protocol: session.protocol || 'browser',
        started_at: session.started_at || new Date().toISOString(),
        completed_at: '',
        success: true,
        events: [],
      })
      setReplayActivity(prev => upsertReplayActivity(prev, {
        id: 'start',
        kind: 'start',
        title: 'Browser replay started',
        detail: session.group || 'browser replay',
        timestamp: session.started_at || new Date().toISOString(),
      }))
      setExpandedReplayEvent(null)
      setExpandedReplayBrowserArtifacts({})
      return
    }

    if (msg.type === 'replay_started' && msg.report) {
      const report = msg.report
      setReplayReport(report)
      setReplayActivity(prev => upsertReplayActivity(prev, {
        id: 'start',
        kind: 'start',
        title: 'Replay started',
        detail: report.group || 'replay',
        timestamp: report.started_at,
      }))
      setExpandedReplayEvent(null)
      setExpandedReplayBrowserArtifacts({})
      return
    }

    if ((msg.type === 'replay_event' || msg.type === 'action_completed' || msg.type === 'action_failed') && msg.event) {
      const replayEvent = msg.event
      setReplayReport(prev => {
        if (!prev) return prev
        const nextEvents = mergeReplayEvent(prev.events, replayEvent, msg.event_index)
        return {
          ...prev,
          events: nextEvents,
          success: prev.success && replayEvent.success,
          error: prev.error || replayEvent.error_message,
        }
      })
      const replayIndex = typeof msg.event_index === 'number' && msg.event_index >= 0 ? msg.event_index : 0
      setReplayActivity(prev => upsertReplayActivity(prev, {
        id: `event-${replayIndex}`,
        kind: 'event',
        title: `${replayEvent.action_name || 'Action'} ${replayEvent.success ? 'completed' : 'failed'}`,
        detail: replayEvent.success
          ? `${replayEvent.method || replayEvent.action_type} ${replayEvent.target}`
          : replayEvent.error_message || `${replayEvent.method || replayEvent.action_type} ${replayEvent.target}`,
        timestamp: replayEvent.completed_at || replayEvent.started_at,
        success: replayEvent.success,
        changedVariables: Object.keys(appliedReplayExtractions(replayEvent)),
      }))
      if (typeof msg.event_index === 'number' && msg.event_index >= 0) {
        if (followExecutionRef.current) setExpandedReplayEvent(msg.event_index)
        setDebugDetailCollapsed(false)
      }
      return
    }

    if (msg.type === 'browser_replay_event' && msg.event) {
      const replayEvent = msg.event
      setBrowserReplaySession(prev => {
        if (msg.session) return msg.session
        if (!prev) return prev
        const index = typeof msg.event_index === 'number' && msg.event_index >= 0 ? msg.event_index : prev.events?.length || 0
        const events = mergeReplayEvent(prev.events || [], replayEvent as unknown as BrowserReplayEvent, index)
        return {
          ...prev,
          current_event_index: index,
          current_event: replayEvent as unknown as BrowserReplayEvent,
          events,
        }
      })
      setReplayReport(prev => {
        if (!prev) return prev
        const nextEvents = mergeReplayEvent(prev.events, replayEvent, msg.event_index)
        return {
          ...prev,
          events: nextEvents,
          success: prev.success && replayEvent.success,
          error: prev.error || replayEvent.error_message,
        }
      })
      const replayIndex = typeof msg.event_index === 'number' && msg.event_index >= 0 ? msg.event_index : 0
      setReplayActivity(prev => upsertReplayActivity(prev, {
        id: `event-${replayIndex}`,
        kind: 'event',
        title: `${replayEvent.action_name || 'Action'} ${replayEvent.success ? 'completed' : 'failed'}`,
        detail: replayEvent.success
          ? `${replayEvent.method || replayEvent.action_type} ${replayEvent.target}`
          : replayEvent.error_message || `${replayEvent.method || replayEvent.action_type} ${replayEvent.target}`,
        timestamp: replayEvent.completed_at || replayEvent.started_at,
        success: replayEvent.success,
        changedVariables: Object.keys(appliedReplayExtractions(replayEvent)),
      }))
      if (typeof msg.event_index === 'number' && msg.event_index >= 0) {
        if (followExecutionRef.current) setExpandedReplayEvent(msg.event_index)
        setDebugDetailCollapsed(false)
      }
      return
    }

    if ((msg.type === 'browser_replay_paused' || msg.type === 'browser_replay_resumed') && msg.session) {
      const session = msg.session
      setBrowserReplaySession(session)
      const isPaused = msg.type === 'browser_replay_paused'
      if (isPaused && followExecutionRef.current && session.current_event?.success !== false) setExpandedReplayEvent(null)
      setReplayActivity(prev => upsertReplayActivity(prev, {
        id: isPaused ? 'paused' : 'resumed',
        kind: 'event',
        title: isPaused ? 'Browser replay paused' : 'Browser replay resumed',
        detail: session.group || 'browser replay',
        timestamp: new Date().toISOString(),
      }))
      return
    }

    if (msg.type === 'replay_complete' && msg.report) {
      const report = msg.report
      const messageSessionId = report.replay_session_id || msg.replay_session_id || activeReplaySessionId
      if (replayStartAttemptRef.current?.sessionId === messageSessionId) {
        replayStartAttemptRef.current.terminalObserved = true
      }
      setReplayReport(report)
      setReplayActivity(prev => upsertReplayActivity(prev, {
        id: 'complete',
        kind: 'complete',
        title: report.success ? 'Replay completed successfully' : 'Replay completed with failures',
        detail: report.error,
        timestamp: report.completed_at,
        success: report.success,
      }))
      if (followExecutionRef.current) setExpandedReplayEvent(replayEvidenceIndex(report))
      if (report.events.length > 0) setDebugDetailCollapsed(false)
      setExpandedReplayBrowserArtifacts({})
      setActiveReplaySessionId(null)
      setReplaying(false)
      return
    }

    if ((msg.type === 'browser_replay_completed' || msg.type === 'browser_replay_failed' || msg.type === 'browser_replay_stopped') && (msg.report || msg.session)) {
      if (msg.session) setBrowserReplaySession(msg.session)
      const report = msg.report || msg.session?.report || null
      const completedAt = msg.session?.completed_at || report?.completed_at || new Date().toISOString()
      const messageSessionId = msg.session?.id || report?.replay_session_id || msg.replay_session_id || activeReplaySessionId
      if (replayStartAttemptRef.current?.sessionId === messageSessionId) {
        replayStartAttemptRef.current.terminalObserved = true
      }
      if (report) {
        setReplayReport(report)
      } else {
        setReplayReport(prev => prev ? {
          ...prev,
          completed_at: completedAt,
          success: msg.type === 'browser_replay_completed',
          error: msg.session?.error || prev.error,
        } : prev)
      }
      const title = msg.type === 'browser_replay_completed'
        ? 'Browser replay completed successfully'
        : msg.type === 'browser_replay_stopped'
          ? 'Browser replay stopped'
          : 'Browser replay completed with failures'
      setReplayActivity(prev => upsertReplayActivity(prev, {
        id: 'complete',
        kind: msg.type === 'browser_replay_stopped' ? 'complete' : msg.type === 'browser_replay_completed' ? 'complete' : 'error',
        title,
        detail: report?.error || msg.session?.error,
        timestamp: completedAt,
        success: msg.type === 'browser_replay_completed' ? true : msg.type === 'browser_replay_failed' ? false : undefined,
      }))
      if (report) {
        if (followExecutionRef.current) setExpandedReplayEvent(replayEvidenceIndex(report))
        if (report.events.length > 0) setDebugDetailCollapsed(false)
      }
      setExpandedReplayBrowserArtifacts({})
      setActiveReplaySessionId(null)
      setReplaying(false)
    }
  }, [activeReplaySessionId, replayStartPending, adoptNativeReplayEvents, finalizeNativeReplay, admitRuntimeSession, publishRuntimeAdmission, setActiveReplaySessionId, setBrowserReplaySession, setConcurrencyProgress, setDebugBreakpoints, setDebugDetailCollapsed, setExpandedReplayBrowserArtifacts, setExpandedReplayEvent, setReplayActivity, setReplayOptions, setReplayReport, setReplaying])

  const activeDebugStreamId = activeReplaySessionId && replaying && !replayStartPending ? activeReplaySessionId : null
  // A resync (lost live events) restarts the replay reconcile polls at once.
  const [replayResyncSignal, setReplayResyncSignal] = useState(0)
  const handleReplayResync = useCallback(() => setReplayResyncSignal(n => n + 1), [])
  useResyncingWebSocket({ onMessage: handleReplaySocketMessage, onResync: handleReplayResync, projectId })
  useWebSocket({
    debugSessionId: activeDebugStreamId ?? undefined,
    projectId,
    enabled: Boolean(activeDebugStreamId),
    onMessage: handleReplaySocketMessage,
  })

  const retireLostDebugSession = useCallback((detail?: string) => {
    debugMutationSequenceRef.current += 1
    activeConcurrencyModeRef.current = false
    setConcurrencyProgress(null)
    setActiveReplaySessionId(null)
    setBrowserReplaySession(prev => prev ? {
      ...prev,
      status: 'stopped',
      ...(prev.concurrency ? { concurrency: { ...prev.concurrency, progress: undefined } } : {}),
    } : null)
    setReplaying(false)
    setSuccess('')
    const message = detail
      ? `Session host controller lost — ${detail}`
      : 'Session host controller lost. Start a new debug run to continue.'
    setError(message)
    setReplayActivity(prev => upsertReplayActivity(prev, {
      id: 'host-lost',
      kind: 'error',
      title: 'Session host controller lost',
      detail: message,
      timestamp: new Date().toISOString(),
      success: false,
    }))
  }, [setActiveReplaySessionId, setBrowserReplaySession, setConcurrencyProgress, setError, setReplayActivity, setReplaying, setSuccess])

  const handleSessionHostLostError = useCallback((err: unknown): boolean => {
    if (isSessionHostLostError(err)) {
      retireLostDebugSession(formatSessionHostLostMessage(err, 'debug'))
      return true
    }
    return false
  }, [retireLostDebugSession])

  const updateField = (path: string, value: unknown) => {
    if (structuralEditBlocked()) return
    setScript(prev => withScriptFieldValue(prev, path, value))
  }

  const updateProtocol = (protocol: string) => {
    if (structuralEditBlocked()) return
    const liveScript = latestCommittedScriptRef.current
    pushEditorHistory(liveScript)
    const transition = transitionScriptProtocol(liveScript, protocol)
    setScript(transition.script)
    if (transition.selectedFirstAction) selectAuthorAction(0)
  }

  const updatePhaseActionList = (phase: ScriptActionPhase, updater: (actions: Action[]) => Action[]) => {
    setScript(prev => {
      const nextActions = updater([...phaseActionsForScript(prev, phase)])
      if (phase === 'init') return { ...prev, init: nextActions }
      if (phase === 'teardown') return { ...prev, teardown: nextActions }
      return { ...prev, actions: nextActions }
    })
  }

  // A structural edit moves the breakpoints and the unapplied Aura envelope
  // edits kept under a step's place in the script with the steps they are on.
  const remapStepLocations = (remap: (locations: ScriptDebugBreakpoint[]) => ScriptDebugBreakpoint[]) => {
    setDebugBreakpoints(remap)
    auraEnvelopeDrafts.follow(remap)
  }

  const remapPhaseBreakpointsAfterRemove = (phase: ScriptActionPhase, removedIndex: number) => {
    remapStepLocations(prev => prev
      .filter(bp => bp.phase !== phase || bp.action_index !== removedIndex)
      .map(bp => bp.phase === phase && bp.action_index > removedIndex ? { ...bp, action_index: bp.action_index - 1 } : bp))
  }

  const remapPhaseBreakpointsAfterMove = (phase: ScriptActionPhase, fromIndex: number, toIndex: number) => {
    remapStepLocations(prev => prev.map(bp => {
      if (bp.phase !== phase) return bp
      if (bp.action_index === fromIndex) return { ...bp, action_index: toIndex }
      if (bp.action_index === toIndex) return { ...bp, action_index: fromIndex }
      return bp
    }))
  }

  const remapPhaseBreakpointsAfterDuplicate = (phase: ScriptActionPhase, sourceIndex: number) => {
    remapStepLocations(prev => prev.map(bp =>
      bp.phase === phase && bp.action_index > sourceIndex ? { ...bp, action_index: bp.action_index + 1 } : bp))
  }

  const remapSelectionAfterRemove = (phase: ScriptActionPhase, removedIndex: number) => {
    if (phase === 'action') {
      const liveActive = latestStateRef.current.navigation.activeAction
      if (liveActive === removedIndex) selectAuthorAction(null)
      else if (liveActive !== null && liveActive > removedIndex) setActiveAction(liveActive - 1)
    }
    setAuthorCodeFocus(prev => {
      if (!prev || prev.phase !== phase) return prev
      if (prev.actionIndex === removedIndex) return null
      if (prev.actionIndex > removedIndex) return { ...prev, actionIndex: prev.actionIndex - 1 }
      return prev
    })
  }

  const phaseActionNamePrefix = (phase: ScriptActionPhase) => (
    phase === 'init' ? 'Init' : phase === 'teardown' ? 'Teardown' : 'Action'
  )

  const insertAnchorAction = useMemo(() => {
    if (!authorCodeFocus || authorCodeFocus.phase !== insertPhase) return null
    const root = phaseActionsForScript(script, insertPhase)[authorCodeFocus.actionIndex]
    return resolveNestedAction(root, authorCodeFocus.stepPath)
  }, [authorCodeFocus, insertPhase, script])
  const insertAnchorLabel = useMemo(
    () => (insertAnchorAction && authorCodeFocus ? actionBreadcrumb(script, authorCodeFocus) : undefined),
    [insertAnchorAction, authorCodeFocus, script],
  )
  const insertInsideSlots = useMemo(
    () => insertInsideSlotsForAction(insertAnchorAction),
    [insertAnchorAction],
  )
  const insertDefaultTransactionName = useMemo(
    () => (insertSeed ? defaultTransactionName(script) : undefined),
    [insertSeed, script],
  )
  const effectiveInsertInsideSlot = insertInsideSlots.some(slot => slot.value === insertInsideSlot)
    ? insertInsideSlot
    : (insertInsideSlots[0]?.value || '')
  const effectiveInsertPosition: InsertPosition = !insertAnchorAction
    ? 'end'
    : insertPosition === 'inside' && insertInsideSlots.length === 0
      ? 'end'
      : insertPosition

  // Clear latched placement/slot state if the anchor disappears or loses container slots while open.
  useEffect(() => {
    if (!insertSeed) return
    if (insertPosition !== effectiveInsertPosition) {
      setInsertPosition(effectiveInsertPosition)
      if (effectiveInsertPosition !== 'inside') setInsertInsideSlot('')
    } else if (insertInsideSlot && effectiveInsertInsideSlot !== insertInsideSlot) {
      setInsertInsideSlot(effectiveInsertInsideSlot)
    }
  }, [insertSeed, insertPosition, effectiveInsertPosition, insertInsideSlot, effectiveInsertInsideSlot])

  const resolveLiveInsertPlacement = () => {
    const liveScript = latestCommittedScriptRef.current
    const liveFocus = authorCodeFocusRef.current
    const root = liveFocus && liveFocus.phase === insertPhase
      ? phaseActionsForScript(liveScript, insertPhase)[liveFocus.actionIndex]
      : undefined
    const anchor = root ? resolveNestedAction(root, liveFocus?.stepPath) : null
    const slots = insertInsideSlotsForAction(anchor)
    const position: InsertPosition = !anchor
      ? 'end'
      : insertPosition === 'inside' && slots.length === 0
        ? 'end'
        : insertPosition
    const slot = position === 'inside'
      ? (slots.some(candidate => candidate.value === insertInsideSlot) ? insertInsideSlot : (slots[0]?.value || ''))
      : undefined
    return { liveScript, liveFocus, root, position, slot }
  }

  const checkInsertSubtreeForSlot = (action: Action): string | null => {
    const { liveFocus, root, position, slot } = resolveLiveInsertPlacement()
    if (!root || position === 'end') return null
    return validateActionSubtreeForInsertSlot(
      action,
      root,
      position,
      liveFocus?.stepPath,
      slot,
    )
  }

  const checkInsertActionForSlot = (actionType: string): string | null => (
    checkInsertSubtreeForSlot({ name: '', type: actionType, target: '' })
  )

  const checkInsertBatchForSlot = (actions: Action[]): string | null => {
    const { liveFocus, root, position, slot } = resolveLiveInsertPlacement()
    if (!root || position === 'end') return null
    return asyncCallbackStepCountProblem(root, position, liveFocus?.stepPath, slot, actions.length)
  }

  const reportInsertError = (message: string) => {
    setInsertDialogError(message)
    setError(message)
  }

  const isEmptyContainerForDefaultInside = (action: Action): boolean => {
    switch ((action.type || '').trim().toLowerCase()) {
      case 'control_if':
        return !(action.control?.steps?.length || action.control?.else?.length)
      case 'control_loop':
      case 'ws_on_message':
        return !action.control?.steps?.length
      case 'control_switch':
        return !(action.control?.cases?.some(switchCase => switchCase.steps?.length) || action.control?.default?.length)
      case 'control_parallel':
        return Boolean(action.control?.branches?.length) && !action.control!.branches!.some(branch => branch.steps?.length)
      default:
        return false
    }
  }

  // `at` places the new step next to a step chosen just now (the outline's
  // row menu), before the selection state has caught up with it.
  const addAction = (phase: ScriptActionPhase = 'action', at?: InsertPosition) => {
    if (structuralEditBlocked()) return
    const currentActions = phaseActionsForScript(latestCommittedScriptRef.current, phase)
    const a = emptyActionForProtocol(script.protocol, `${phaseActionNamePrefix(phase)}_${currentActions.length + 1}`)
    a.extractors = a.extractors || []
    a.assertions = a.assertions || []
    setInsertPhase(phase)
    setInsertDialogError('')
    setInsertInsideSlot('')
    restoreInsertDialogFocusRef.current = true
    // A template's closing step takes the user's steps before it; an empty
    // container block selected is where the new step belongs.
    const liveFocus = authorCodeFocusRef.current
    const focused = liveFocus?.phase === phase
      ? (resolveNestedAction(currentActions[liveFocus.actionIndex], liveFocus.stepPath) ?? undefined)
      : undefined
    if (at) {
      setInsertPosition(at)
      setInsertSeed(a)
      return
    }
    const defaultInside = focused && isEmptyContainerForDefaultInside(focused)
    if (defaultInside) {
      setInsertInsideSlot(insertInsideSlotsForAction(focused)[0]?.value || '')
    }
    setInsertPosition(!focused ? 'end'
      : templateSpot && templateSpot.action === focused ? templateSpot.position
        : defaultInside ? 'inside' : 'after')
    setInsertSeed(a)
  }

  const restoreInsertDialogFocusRef = useRef(true)

  const insertPreparedAction = (action: Action) => {
    const blocked = structuralEditBlockMessage()
    if (blocked) { reportInsertError(blocked); return }
    const { liveScript, liveFocus, root, position, slot } = resolveLiveInsertPlacement()
    const slotProblem = root && position !== 'end'
      ? validateActionSubtreeForInsertSlot(action, root, position, liveFocus?.stepPath, slot)
      : null
    if (slotProblem) { reportInsertError(slotProblem); return }
    if (isHTTPSequenceSlot(root, position, liveFocus?.stepPath, slot) && !(action.target || '').trim()) {
      reportInsertError('HTTP sequence requests require a target.')
      return
    }
    const preparedAction = isConcurrentHTTPSequenceSlot(root, position, liveFocus?.stepPath, slot)
      ? { ...action, think_time_after: false }
      : action
    try {
      const result = insertAuthorAction(
        liveScript,
        preparedAction,
        insertPhase,
        position,
        liveFocus,
        slot,
      )
      setScript(result.script)
      remapStepLocations(previous => remapInsertedBreakpoints(previous, result.focus))
      setAuthorCodeFocus(result.focus)
      setActiveAction(result.focus.phase === 'action' && !result.focus.stepPath?.length ? result.focus.actionIndex : null)
      restoreInsertDialogFocusRef.current = false
      setInsertSeed(null)
      setInsertDialogError('')
      setAuthorOverview(false)
      setNarrowAuthorPane('editor')
      requestInspectorSection('request')
      openCenterTab(ACTION_LIST_TAB_ID)
      setSuccess(`Inserted ${preparedAction.name}. Changes are not saved yet.`)
      setError('')
      requestInspectorFocus(result.focus, panel => panel.querySelector('.action-editor-panel input[data-author-field="name"], .action-editor-panel input'), result.script)
    } catch (error) { reportInsertError(getErrorMessage(error, 'Could not insert action.')) }
  }

  // A linked template: its steps go in order at the chosen place, and the step
  // the user's own steps go beside is selected, so + Add Action puts them there.
  const insertPreparedActions = (actions: Action[], label: string, spot?: TemplateSpot) => {
    const blocked = structuralEditBlockMessage()
    if (blocked) { reportInsertError(blocked); return }
    const { liveScript, liveFocus, root, position, slot } = resolveLiveInsertPlacement()
    const seqSlot = isHTTPSequenceSlot(root, position, liveFocus?.stepPath, slot)
    const concurrentSeq = isConcurrentHTTPSequenceSlot(root, position, liveFocus?.stepPath, slot)
    const asyncCountProblem = root && position !== 'end'
      ? asyncCallbackStepCountProblem(root, position, liveFocus?.stepPath, slot, actions.length)
      : null
    if (asyncCountProblem) { reportInsertError(asyncCountProblem); return }
    for (const action of actions) {
      const slotProblem = root && position !== 'end'
        ? validateActionSubtreeForInsertSlot(action, root, position, liveFocus?.stepPath, slot)
        : null
      if (slotProblem) { reportInsertError(slotProblem); return }
      if (seqSlot && !(action.target || '').trim()) {
        reportInsertError('HTTP sequence requests require a target.')
        return
      }
    }
    try {
      let next = liveScript
      let focus = liveFocus
      let breakpoints = debugBreakpointsRef.current
      let spotFocus: typeof focus = null
      const insertedAt: Array<{ focus: NonNullable<typeof focus>; script: ScriptDefinition }> = []
      for (const [index, action] of actions.entries()) {
        const prepared = concurrentSeq ? { ...action, think_time_after: false } : action
        const inserted = insertAuthorAction(
          next,
          prepared,
          insertPhase,
          index ? 'after' : position,
          focus,
          !index ? slot : undefined,
        )
        next = inserted.script
        focus = inserted.focus
        insertedAt.push({ focus, script: next })
        breakpoints = remapInsertedBreakpoints(breakpoints, focus)
        const within = (action.control?.steps || []).findIndex(step => step.name === spot?.name)
        if (spot && action.name === spot.name) spotFocus = focus
        else if (spot && within >= 0) {
          const stepPath = [...(focus.stepPath || []), `${action.type === 'control_loop' ? 'loop' : 'then'}[${within}]`]
          spotFocus = { phase: focus.phase, actionIndex: focus.actionIndex, stepPath, key: authorFocusKey({ ...focus, stepPath }), label: spot.name }
        }
      }
      const selected = spotFocus || focus
      replaceScriptWithHistory(next)
      setDebugBreakpoints(breakpoints)
      auraEnvelopeDrafts.follow(locations => insertedAt.reduce((moved, at) => remapInsertedBreakpoints(moved, at.focus), locations))
      if (selected) {
        setAuthorCodeFocus(selected)
        setActiveAction(selected.phase === 'action' && !selected.stepPath?.length ? selected.actionIndex : null)
      }
      const spotAction = spot && spotFocus ? resolveAuthorJsonScopeByKey(next, authorFocusKey(spotFocus))?.action : undefined
      setTemplateSpot(spotAction ? { action: spotAction, position: spot!.position } : null)
      if (actions.length > 0 && actionTransactionMarker(actions[0])?.role === 'start' && insertedAt[0] && !insertedAt[0].focus.stepPath?.length) {
        setOutlineReveal({ phase: insertedAt[0].focus.phase, actionIndex: insertedAt[0].focus.actionIndex, script: next })
      }
      restoreInsertDialogFocusRef.current = !selected
      setInsertSeed(null)
      setInsertDialogError('')
      setAuthorOverview(false)
      setNarrowAuthorPane('editor')
      requestInspectorSection('request')
      openCenterTab(ACTION_LIST_TAB_ID)
      setSuccess(`Inserted ${label}: ${templateStepNames(actions).join(', ')}.${spot ? ` Your own steps go ${spot.position} “${spot.name}”, which is selected: + Add Action puts them there.` : ''} Changes are not saved yet.`)
      setError('')
      if (selected) {
        requestInspectorFocus(selected, panel => panel.querySelector('.action-editor-panel input[data-author-field="name"], .action-editor-panel [data-inspector-focus], .action-editor-panel input'), next)
      }
    } catch (error) { reportInsertError(getErrorMessage(error, 'Could not insert the steps.')) }
  }

  const addHTTPRuntimeAction = (type: HTTPRuntimeActionType) => {
    if (structuralEditBlocked()) return
    const labels: Record<HTTPRuntimeActionType, string> = {
      cookie_clear: 'Clear learned cookies',
      cache_clear: 'Clear simulated cache',
      http_connections_close: 'Close idle HTTP connections',
    }
    const currentActions = phaseActionsForScript(latestCommittedScriptRef.current, 'action')
    const nextAction: Action = {
      name: labels[type],
      type,
      target: '',
    }
    updatePhaseActionList('action', actions => [...actions, nextAction])
    setSuccess(`${labels[type]} action added at the end of the action phase.`)
    setError('')
    requestInspectorSection('request')
    selectAuthorAction(currentActions.length)
  }

  const addActionTemplate = (templateKey: string) => {
    const template = starterTemplates.find((candidate) => candidate.key === templateKey)
    if (!template) return
    const nextAction = JSON.parse(JSON.stringify(template.action)) as Action
    insertPreparedAction(nextAction)
  }

  const updatePhaseActionListAndPruneSla = (phase: ScriptActionPhase, updater: (actions: Action[]) => Action[]) => {
    setScript(prev => {
      const nextActions = updater([...phaseActionsForScript(prev, phase)])
      const updated = phase === 'init'
        ? { ...prev, init: nextActions }
        : phase === 'teardown'
          ? { ...prev, teardown: nextActions }
          : { ...prev, actions: nextActions }
      return propagateTransactionSlaOnEdit(prev, updated, [], { pruneRemoved: true }).script
    })
  }

  const removePhaseAction = (phase: ScriptActionPhase, idx: number) => {
    if (structuralEditBlocked()) return
    updatePhaseActionListAndPruneSla(phase, actions => actions.filter((_, i) => i !== idx))
    remapPhaseBreakpointsAfterRemove(phase, idx)
    remapSelectionAfterRemove(phase, idx)
  }

  // A folded step's sub-transaction: both markers carry its name.
  const renameSubTransaction = (measure: OutlineMeasure, fullName: string) => {
    if (structuralEditBlocked()) return
    const phase = measure.start.phase
    let collisionNotice = ''
    setScript(prev => {
      const nextActions = [...phaseActionsForScript(prev, phase)].map((action, index) => (
        index === measure.start.actionIndex || index === measure.end.actionIndex
          ? renameTransactionMarker(action, measure.name, fullName)
          : action
      ))
      const updated = phase === 'init'
        ? { ...prev, init: nextActions }
        : phase === 'teardown'
          ? { ...prev, teardown: nextActions }
          : { ...prev, actions: nextActions }
      const propagated = propagateTransactionSlaOnEdit(prev, updated, [{ from: measure.name, to: fullName }])
      collisionNotice = propagated.notice
      return propagated.script
    })
    setSuccess(`Renamed the sub-transaction to ${splitMeasureName(fullName).child}.${collisionNotice ? ` ${collisionNotice}` : ''} Changes are not saved yet.`)
    setError('')
  }
  // Removing the markers leaves the step, no longer measured on its own.
  const removeSubTransaction = (measure: OutlineMeasure) => {
    if (structuralEditBlocked()) return
    const phase = measure.start.phase
    const removed = [measure.start.actionIndex, measure.end.actionIndex]
    const shift = (index: number) => index - removed.filter(at => at < index).length
    setScript(prev => {
      const nextActions = [...phaseActionsForScript(prev, phase)].filter((_, index) => !removed.includes(index))
      const updated = phase === 'init'
        ? { ...prev, init: nextActions }
        : phase === 'teardown'
          ? { ...prev, teardown: nextActions }
          : { ...prev, actions: nextActions }
      return propagateTransactionSlaOnEdit(prev, updated, [], { pruneRemoved: true }).script
    })
    remapStepLocations(previous => previous
      .filter(bp => bp.phase !== phase || !removed.includes(bp.action_index))
      .map(bp => bp.phase === phase ? { ...bp, action_index: shift(bp.action_index) } : bp))
    if (phase === 'action') setActiveAction(previous => previous === null || removed.includes(previous) ? null : shift(previous))
    setAuthorCodeFocus(previous => !previous || previous.phase !== phase ? previous : removed.includes(previous.actionIndex) ? null : { ...previous, actionIndex: shift(previous.actionIndex) })
    setSuccess(`Removed the sub-transaction ${splitMeasureName(measure.name).child}; its step is no longer measured on its own. Undo restores it.`)
    setError('')
  }

  const movePhaseAction = (phase: ScriptActionPhase, idx: number, dir: -1 | 1) => {
    if (structuralEditBlocked()) return
    const newIdx = idx + dir
    const phaseActions = phaseActionsForScript(latestCommittedScriptRef.current, phase)
    if (newIdx < 0 || newIdx >= phaseActions.length) return
    updatePhaseActionList(phase, actions => {
      ;[actions[idx], actions[newIdx]] = [actions[newIdx], actions[idx]]
      return actions
    })
    remapPhaseBreakpointsAfterMove(phase, idx, newIdx)
    selectAuthorPhaseIndex(phase, newIdx)
  }

  const duplicatePhaseAction = (phase: ScriptActionPhase, idx: number) => {
    if (structuralEditBlocked()) return
    // A masked credential has no stored value behind it in a new step, so the
    // copy goes without it; the author is told which to enter.
    const livePhaseActions = phaseActionsForScript(latestCommittedScriptRef.current, phase)
    const source = livePhaseActions[idx]
    const { removedMaskedValues } = duplicateActionInListWithReport(livePhaseActions, idx)
    updatePhaseActionList(phase, actions => duplicateActionInList(actions, idx))
    // A copy is inserted at idx+1, so every index after it shifts down by one.
    // Bump breakpoints AND the active selection / JSON focus so they keep pointing
    // at the same action — otherwise the outline highlight and the read-only
    // Selected Action JSON pane would show, and a structured-form edit would
    // target, the wrong action. Spread preserves any nested stepPath on the focus.
    remapPhaseBreakpointsAfterDuplicate(phase, idx)
    if (phase === 'action') {
      setActiveAction(prev => (prev !== null && prev > idx ? prev + 1 : prev))
    }
    setAuthorCodeFocus(prev => (prev && prev.phase === phase && prev.actionIndex > idx ? { ...prev, actionIndex: prev.actionIndex + 1 } : prev))
    selectAuthorPhaseIndex(phase, idx + 1)
    if (removedMaskedValues.length > 0) {
      const count = removedMaskedValues.length
      setWarnings(previous => [...previous, `The copy of ${source?.name || 'this step'} has no value for ${count === 1 ? 'a masked credential' : `${count} masked credentials`} (${removedMaskedValues.join(', ')}): enter ${count === 1 ? 'it' : 'them'} in the copy before running it.`])
    }
  }

  const updatePhaseActionObject = (phase: ScriptActionPhase, idx: number, updater: (action: Action) => Action) => {
    if (structuralEditBlocked()) return
    const liveFocus = authorCodeFocusRef.current
    updatePhaseActionList(phase, actions => {
      if (idx < 0 || idx >= actions.length) return actions
      const path = liveFocus?.phase === phase && liveFocus.actionIndex === idx ? liveFocus.stepPath : undefined
      actions[idx] = updateNestedAction(actions[idx], path, updater)
      return actions
    })
  }

  const updatePhaseAction = (phase: ScriptActionPhase, idx: number, field: keyof Action, value: unknown) => {
    updatePhaseActionObject(phase, idx, action => field === 'http_version'
      ? setHTTPActionVersion(action, value as Action['http_version'])
      : { ...action, [field]: value })
  }

  const updateAction = (idx: number, field: keyof Action, value: unknown) => {
    updatePhaseAction('action', idx, field, value)
  }

  const addPhaseExtractor = (phase: ScriptActionPhase, actionIdx: number) => {
    updatePhaseActionObject(phase, actionIdx, action => {
      const ext = [...(action.extractors || []), defaultExtractorForProtocol(script.protocol)]
      return { ...action, extractors: ext }
    })
  }

  const collectAllScriptActions = (current: ScriptData): Action[] => {
    const collected: Action[] = []
    const visit = (list: Action[] | undefined) => {
      for (const item of list || []) {
        collected.push(item)
        const rawReqs = item.type === 'http_sequence' && Array.isArray(item.params?.requests)
          ? (item.params.requests as unknown[]).filter((req): req is Action => Boolean(req) && typeof req === 'object' && !Array.isArray(req))
          : []
        visit(rawReqs)
        visit(item.control?.steps)
        visit(item.control?.else)
        visit(item.control?.default)
        for (const switchCase of item.control?.cases || []) visit(switchCase.steps)
        for (const branch of item.control?.branches || []) visit(branch.steps)
      }
    }
    visit(current.init)
    visit(current.actions)
    visit(current.teardown)
    return collected
  }

  const isCorrelationRepairLike = (
    value: CorrelationExtractorRepair | Partial<StepPosition> | null | undefined,
  ): value is CorrelationExtractorRepair => {
    if (!value || typeof value !== 'object') return false
    return 'failingActionIndex' in value || 'requestLocations' in value || 'matchedValue' in value || 'replacement' in value
  }

  const isExtractorStepRefLike = (
    value: CorrelationExtractorRepair | Partial<StepPosition> | null | undefined,
  ): value is Partial<StepPosition> & { requestIndex?: number } => {
    if (!value || typeof value !== 'object') return false
    if (isCorrelationRepairLike(value)) return false
    return 'phase' in value || 'actionIndex' in value || 'stepPath' in value || 'requestIndex' in value
  }

  const normalizeExtractorStepRef = (
    step: (Partial<StepPosition> & { requestIndex?: number }) | null | undefined,
    fallbackActionIndex: number,
  ): StepPosition => {
    const phase: ScriptActionPhase = step?.phase === 'init' || step?.phase === 'teardown' ? step.phase : 'action'
    const actionIndex = typeof step?.actionIndex === 'number' ? step.actionIndex : fallbackActionIndex
    const rawStepPath = Array.isArray(step?.stepPath) ? [...step.stepPath] : []
    const normalizedStepPath = rawStepPath.map(segment => (
      segment
        .replace(/^(?:steps|try)\[(\d+)\]$/, 'then[$1]')
        .replace(/^params\.requests\[(\d+)\]$/, 'requests[$1]')
        .replace(/^cases\[(\d+)\](?:\.steps)?\[(\d+)\]$/, 'case[$1][$2]')
        .replace(/^branch\[(\d+)\]\[(\d+)\]$/, 'branches[$1].steps[$2]')
    ))
    if (typeof step?.requestIndex === 'number' && step.requestIndex >= 0) {
      const reqSegment = `requests[${step.requestIndex}]`
      if (normalizedStepPath[normalizedStepPath.length - 1] !== reqSegment) {
        normalizedStepPath.push(reqSegment)
      }
    }
    return {
      phase,
      actionIndex,
      ...(normalizedStepPath.length > 0 ? { stepPath: normalizedStepPath } : {}),
    }
  }

  const resolveFallbackNestedAction = (root: Action | undefined, stepPath?: string[]): Action | undefined => {
    let cur = root
    for (const seg of stepPath || []) {
      if (!cur) return undefined
      const direct = resolveNestedAction(cur, [seg])
      if (direct) { cur = direct; continue }
      const m = /^(then|else|loop|default|steps|try|catch|finally)\[(\d+)\]$/.exec(seg)
      if (!m) return undefined
      const [, kind, idx] = m
      const pri = /^(then|loop|steps|try)$/.test(kind) ? 'steps' : kind
      const bags = [cur.control, cur.params] as Array<Record<string, unknown> | undefined>
      const bag = bags.find(b => Array.isArray(b?.[pri])) ?? bags.find(b => Array.isArray(b?.[kind]))
      const list = (bag?.[pri] ?? bag?.[kind]) as Action[] | undefined
      cur = list?.[+idx]
    }
    return cur
  }

  const resolveExtractorStepAction = (current: ScriptData, position: StepPosition): Action | undefined => {
    const root = phaseActionsForScript(current, position.phase)[position.actionIndex]
    return !root || !position.stepPath?.length ? root : resolveFallbackNestedAction(root, position.stepPath)
  }

  const updateExtractorStep = (current: ScriptData, position: StepPosition, updater: (action: Action) => Action): ScriptData => {
    const root = phaseActionsForScript(current, position.phase)[position.actionIndex]
    if (!root) return current
    if (!position.stepPath?.length || resolveNestedAction(root, position.stepPath)) return updateStep(current, position, updater)
    const key = position.phase === 'action' ? 'actions' : position.phase
    const list = [...(current[key] || [])]
    const clone = structuredClone(root)
    const target = resolveFallbackNestedAction(clone, position.stepPath)
    if (!target) return current
    const updated = updater(target)
    if (updated !== target) {
      for (const k of Object.keys(target)) delete (target as unknown as Record<string, unknown>)[k]
      Object.assign(target, updated)
    }
    list[position.actionIndex] = clone
    return { ...current, [key]: list }
  }

  const addExtractorDefinition = (
    actionIdx: number,
    extractor: ScriptExtractorDefinition,
    repairOrStep?: CorrelationExtractorRepair | Partial<StepPosition> | null,
    maybeStep?: Partial<StepPosition> | null,
  ): CorrelationApplyResult => {
    if (structuralEditBlocked()) return { extractorAdded: false, extractorAvailable: false, requestRepaired: false }
    const explicitStep = isExtractorStepRefLike(maybeStep)
      ? maybeStep
      : isExtractorStepRefLike(repairOrStep)
        ? repairOrStep
        : undefined
    const rawRepair: CorrelationExtractorRepair | undefined = isCorrelationRepairLike(repairOrStep) ? repairOrStep : undefined
    const liveScript = latestCommittedScriptRef.current
    const targetStep = normalizeExtractorStepRef(explicitStep, actionIdx)
    const sourceAction = resolveExtractorStepAction(liveScript, targetStep)
    if (!sourceAction) return { extractorAdded: false, extractorAvailable: false, requestRepaired: false }
    const extractorScope = collectAllScriptActions(liveScript)
    const { extractor: effectiveExtractor, repair: effectiveRepair } = resolveCorrelationExtractorAndRepair(sourceAction, extractorScope, extractor, rawRepair)
    const repairExplicitStep = (rawRepair as { failingStep?: Partial<StepPosition> & { requestIndex?: number } } | undefined)?.failingStep
    const repairStep = effectiveRepair && (repairExplicitStep || effectiveRepair.failingActionIndex >= 0)
      ? normalizeExtractorStepRef(repairExplicitStep, effectiveRepair.failingActionIndex)
      : null
    const repairAction = repairStep ? resolveExtractorStepAction(liveScript, repairStep) : undefined
    const repairWillApply = Boolean(repairAction && effectiveRepair && applyCorrelationRepairToAction(repairAction, effectiveRepair) !== repairAction)
    const repairRequiresStructuralReview = Boolean(repairAction && effectiveRepair && correlationRepairRequiresStructuralBodyReview(repairAction, effectiveRepair))
    const extractorAlreadyExists = Boolean(sourceAction.extractors?.some(existing => existing.name === effectiveExtractor.name))
    let next = updateExtractorStep(liveScript, targetStep, target => addCorrelationExtractorIfMissing(target, effectiveExtractor))
    if (repairWillApply && effectiveRepair && repairStep) {
      next = updateExtractorStep(next, repairStep, target => applyCorrelationRepairToAction(target, effectiveRepair))
    }
    replaceScriptWithHistory(next)
    const repairTargetLabel = repairStep && (repairStep.phase !== 'action' || repairStep.stepPath?.length)
      ? (repairAction?.name || `${formatDebugPhaseLabel(repairStep.phase).toLowerCase()} ${repairStep.actionIndex + 1}`)
      : effectiveRepair
        ? `action ${effectiveRepair.failingActionIndex + 1}`
        : ''
    const repairSuffix = repairWillApply && effectiveRepair
      ? ` Updated ${repairTargetLabel} to use ${effectiveRepair.replacement}.`
      : repairRequiresStructuralReview
        ? ' The Aura body requires structural review; automatic request replacement was not applied.'
      : effectiveRepair
        ? ' The mapped request value was not found; replace it manually.'
      : ''
    const extractorMessage = extractorAlreadyExists ? `Kept existing extractor "${effectiveExtractor.name}"` : `Added extractor "${effectiveExtractor.name}"`
    const targetLabel = sourceAction.name || (targetStep.phase === 'action' && !targetStep.stepPath?.length
      ? `action ${targetStep.actionIndex + 1}`
      : `${formatDebugPhaseLabel(targetStep.phase).toLowerCase()} ${targetStep.actionIndex + 1}`)
    setSuccess(`${extractorMessage} on ${targetLabel}.${repairSuffix}`)
    return {
      extractorAdded: !extractorAlreadyExists,
      extractorAvailable: true,
      requestRepaired: repairWillApply,
    }
  }

  const updatePhaseExtractor = (phase: ScriptActionPhase, actionIdx: number, extIdx: number, field: string, value: string) => {
    updatePhaseActionObject(phase, actionIdx, action => {
      const ext = [...(action.extractors || [])]
      ext[extIdx] = { ...ext[extIdx], [field]: value }
      return { ...action, extractors: ext }
    })
  }

  const removePhaseExtractor = (phase: ScriptActionPhase, actionIdx: number, extIdx: number) => {
    updatePhaseActionObject(phase, actionIdx, action => ({
      ...action,
      extractors: (action.extractors || []).filter((_, i) => i !== extIdx),
    }))
  }

  const addPhaseAssertion = (phase: ScriptActionPhase, actionIdx: number, assertion?: Assertion) => {
    updatePhaseActionObject(phase, actionIdx, action => {
      const assertions = [...(action.assertions || []), assertion || defaultAssertionForProtocol(script.protocol)]
      return { ...action, assertions }
    })
  }

  const updatePhaseAssertion = (phase: ScriptActionPhase, actionIdx: number, aIdx: number, field: keyof Assertion, value: unknown) => {
    updatePhaseActionObject(phase, actionIdx, action => {
      const assertions = [...(action.assertions || [])]
      assertions[aIdx] = { ...assertions[aIdx], [field]: value }
      return { ...action, assertions }
    })
  }

  const removePhaseAssertion = (phase: ScriptActionPhase, actionIdx: number, aIdx: number) => {
    updatePhaseActionObject(phase, actionIdx, action => ({
      ...action,
      assertions: (action.assertions || []).filter((_, i) => i !== aIdx),
    }))
  }

  const updatePhaseHeader = (phase: ScriptActionPhase, actionIdx: number, oldKey: string, newKey: string, value: string) => {
    if (FORBIDDEN_ACTION_MAP_KEYS.has(newKey)) return
    updatePhaseActionObject(phase, actionIdx, action => {
      const headers = cloneSafeActionMap(action.headers)
      if (oldKey !== newKey) Reflect.deleteProperty(headers, oldKey)
      Object.defineProperty(headers, newKey, { value, enumerable: true, writable: true, configurable: true })
      return { ...action, headers }
    })
  }

  const removePhaseHeader = (phase: ScriptActionPhase, actionIdx: number, key: string) => {
    updatePhaseActionObject(phase, actionIdx, action => {
      const headers = cloneSafeActionMap(action.headers)
      Reflect.deleteProperty(headers, key)
      return { ...action, headers }
    })
  }

  const updatePhaseMetadata = (phase: ScriptActionPhase, actionIdx: number, oldKey: string, newKey: string, value: string) => {
    if (FORBIDDEN_ACTION_MAP_KEYS.has(newKey)) return
    updatePhaseActionObject(phase, actionIdx, action => {
      const metadata = cloneSafeActionMap(action.metadata)
      if (oldKey !== newKey) Reflect.deleteProperty(metadata, oldKey)
      Object.defineProperty(metadata, newKey, { value, enumerable: true, writable: true, configurable: true })
      return { ...action, metadata }
    })
  }

  const removePhaseMetadata = (phase: ScriptActionPhase, actionIdx: number, key: string) => {
    updatePhaseActionObject(phase, actionIdx, action => {
      const metadata = cloneSafeActionMap(action.metadata)
      Reflect.deleteProperty(metadata, key)
      return { ...action, metadata }
    })
  }

  const flushPendingParameterDataCellEdits = (baseScript: ScriptData): {
    script: ScriptData
    editGeneration: number
  } => {
    const liveCommitted = latestCommittedScriptRef.current
    const effectiveBase = baseScript === script ? liveCommitted : baseScript
    const resolvedCatalogScript = auraEnvelopeDrafts.resolve(catalogFieldDrafts.resolve(effectiveBase), liveCommitted)
    const rawEdits = Array.from(pendingParameterDataCellEditsRef.current.values())
    const editGeneration = parameterDataEditGenerationRef.current
    if (effectiveBase !== liveCommitted) {
      const { prevToNext, unchangedNext } = alignDataSourceSnapshots(liveCommitted.data_sources, effectiveBase.data_sources)
      const validEdits: PendingParameterDataCellEdit[] = []
      for (const edit of rawEdits) {
        const mappedIndex = prevToNext.get(edit.sourceIndex)
        if (mappedIndex !== undefined && unchangedNext.has(mappedIndex)) {
          validEdits.push(mappedIndex === edit.sourceIndex ? edit : { ...edit, sourceIndex: mappedIndex })
        }
      }
      if (validEdits.length === 0) return { script: resolvedCatalogScript, editGeneration }
      const { script: nextScript } = applyPendingParameterDataCellEdits(resolvedCatalogScript, validEdits)
      return { script: nextScript, editGeneration }
    }
    if (rawEdits.length === 0 && resolvedCatalogScript === effectiveBase) return { script: effectiveBase, editGeneration }

    const { script: nextScript, refused } = applyPendingParameterDataCellEdits(resolvedCatalogScript, rawEdits)
    // A refused edit stays staged (the grid still shows it as not saved) and
    // is never written.
    const refusedKeys = new Set(refused.map(parameterDataCellEditKey))
    const appliedEdits = rawEdits.filter(edit => !refusedKeys.has(parameterDataCellEditKey(edit)))
    if (appliedEdits.length === 0 && resolvedCatalogScript === effectiveBase) return { script: effectiveBase, editGeneration }
    const affectedSourceIndexes = Array.from(new Set(appliedEdits.map(edit => edit.sourceIndex)))
    setDataSourceHistory(history => {
      const nextHistory = { ...history }
      affectedSourceIndexes.forEach((sourceIndex) => {
        const previousSource = effectiveBase.data_sources?.[sourceIndex]
        if (!previousSource) return
        const entry = nextHistory[sourceIndex] || { past: [], future: [] }
        nextHistory[sourceIndex] = {
          past: [...entry.past, cloneDataSource(previousSource)].slice(-100),
          future: [],
        }
      })
      return nextHistory
    })
    if (refusedKeys.size === 0) clearPendingParameterDataCellEdits()
    else {
      const staged = pendingParameterDataCellEditsRef.current
      const owners = pendingParameterDataCellEditOwnersRef.current
      for (const key of [...staged.keys()]) {
        if (!refusedKeys.has(key)) {
          staged.delete(key)
          owners.delete(key)
        }
      }
      affectedSourceIndexes.forEach(sourceIndex => {
        perSourceDatasetGenerationRef.current[sourceIndex] = (perSourceDatasetGenerationRef.current[sourceIndex] ?? 0) + 1
      })
      const remainingSourceIndexes = new Set(Array.from(staged.values(), edit => edit.sourceIndex))
      const resettableIndexes = affectedSourceIndexes.filter(sourceIndex => !remainingSourceIndexes.has(sourceIndex))
      if (resettableIndexes.length > 0) {
        setParameterDataCellResetTokens(prev => {
          const nextTokens = { ...prev }
          resettableIndexes.forEach(sourceIndex => {
            nextTokens[sourceIndex] = (nextTokens[sourceIndex] ?? 0) + 1
          })
          return nextTokens
        })
      }
      setPendingParameterDataCellEditCount(staged.size)
      setPendingParameterDataCellEditRevision(rev => rev + 1)
    }
    clearCatalogFieldDrafts()
    pendingCommittedScriptRef.current = nextScript
    commitJsonDraft(nextScript)
    return { script: nextScript, editGeneration }
  }

  flushPendingEditsRef.current = flushPendingParameterDataCellEdits

  const handleDownloadScript = useCallback(async () => {
    setError('')
    try {
      const draft = resolveDraft().script
      const filename = `${sanitizeDownloadName(draft.name, 'script')}.json`
      if (!scriptId || isLiveScriptEditorDirty(draft)) {
        await exportGeneratedTextFile(formatScriptJson(draft), filename)
        return
      }
      const content = await api.downloadScript(scriptId)
      await exportGeneratedTextFile(content, filename)
    } catch (cause: unknown) {
      setError(getErrorMessage(cause, 'Failed to download script'))
    }
  }, [api, exportGeneratedTextFile, isLiveScriptEditorDirty, resolveDraft, scriptId, setError])

  const draftBaseURLError = scriptBaseURLError(currentDraftScript)
  const { disabled: saveScriptDisabled, title: saveScriptTitle } = scriptSaveAvailability({
    opening: savedScriptOpening && !scriptId,
    stored: Boolean(scriptId), revisionState: authoringRevisionState, hasBaseline: Boolean(authoringBaseline), saving, secretBindingsOpen, validating,
    dirty: scriptEditorDirty, hasName: Boolean(currentDraftScript.name), jsonParseMessage, fieldDraftProblem, baseURLError: draftBaseURLError || '',
  })
  const validateScriptDisabled = saving || replaying || nativeReplayBusy || validating || !currentDraftScript.name
  const validateScriptTitle = validating
    ? 'Checking script readiness'
    : !currentDraftScript.name
      ? 'Enter a script name before checking readiness'
      : 'Recheck script readiness'
  const reconcileFlushedJsonDraftDataSources = (
    unflushedJsonScript: ScriptData,
    snapshotEdits?: readonly PendingParameterDataCellEdit[],
  ) => {
    const prevSources = latestCommittedScriptRef.current.data_sources
    reconcileExternalDataSourcesChange(prevSources, unflushedJsonScript.data_sources, true)
    let candidateEdits: PendingParameterDataCellEdit[]
    if (snapshotEdits) {
      const { prevToNext, unchangedNext } = alignDataSourceSnapshots(prevSources, unflushedJsonScript.data_sources)
      candidateEdits = []
      for (const edit of snapshotEdits) {
        const mappedIndex = prevToNext.get(edit.sourceIndex)
        if (mappedIndex !== undefined && unchangedNext.has(mappedIndex)) {
          candidateEdits.push(mappedIndex === edit.sourceIndex ? edit : { ...edit, sourceIndex: mappedIndex })
        }
      }
    } else {
      candidateEdits = Array.from(pendingParameterDataCellEditsRef.current.values())
    }
    if (candidateEdits.length > 0) {
      const { refused } = applyPendingParameterDataCellEdits(unflushedJsonScript, candidateEdits)
      const refusedKeys = new Set(refused.map(parameterDataCellEditKey))
      const appliedEdits = candidateEdits.filter(edit => !refusedKeys.has(parameterDataCellEditKey(edit)))
      const affectedSourceIndexes = Array.from(new Set(appliedEdits.map(edit => edit.sourceIndex)))
      const staged = pendingParameterDataCellEditsRef.current
      const owners = pendingParameterDataCellEditOwnersRef.current
      let stagedDeleted = false
      for (const edit of appliedEdits) {
        const key = parameterDataCellEditKey(edit)
        if (staged.get(key)?.value === edit.value) {
          staged.delete(key)
          owners.delete(key)
          stagedDeleted = true
        }
      }
      if (stagedDeleted) {
        setPendingParameterDataCellEditCount(staged.size)
        setPendingParameterDataCellEditRevision(rev => rev + 1)
      }
      if (affectedSourceIndexes.length > 0) {
        affectedSourceIndexes.forEach(sourceIndex => {
          perSourceDatasetGenerationRef.current[sourceIndex] = (perSourceDatasetGenerationRef.current[sourceIndex] ?? 0) + 1
        })
        setDataSourceHistory(history => {
          const nextHistory = { ...history }
          affectedSourceIndexes.forEach(sourceIndex => {
            const previousSource = unflushedJsonScript.data_sources?.[sourceIndex]
            if (!previousSource) return
            const entry = nextHistory[sourceIndex] || { past: [], future: [] }
            nextHistory[sourceIndex] = {
              past: [...entry.past, cloneDataSource(previousSource)].slice(-100),
              future: [],
            }
          })
          return nextHistory
        })
      }
      if (staged.size === 0) {
        clearPendingParameterDataCellEdits()
      } else if (affectedSourceIndexes.length > 0) {
        const remainingSourceIndexes = new Set(Array.from(staged.values(), edit => edit.sourceIndex))
        const resettableIndexes = affectedSourceIndexes.filter(sourceIndex => !remainingSourceIndexes.has(sourceIndex))
        if (resettableIndexes.length > 0) {
          setParameterDataCellResetTokens(prev => {
            const nextTokens = { ...prev }
            resettableIndexes.forEach(sourceIndex => {
              nextTokens[sourceIndex] = (nextTokens[sourceIndex] ?? 0) + 1
            })
            return nextTokens
          })
        }
      }
    }
    clearCatalogFieldDrafts()
  }

  const commitResolvedJsonDraft = (
    resolvedScript: ScriptData,
    unflushedJsonScript: ScriptData,
    message?: string,
    snapshotEdits?: readonly PendingParameterDataCellEdit[],
  ) => {
    if (latestJsonDirtyRef.current) {
      reconcileFlushedJsonDraftDataSources(unflushedJsonScript, snapshotEdits)
      pendingCommittedScriptRef.current = resolvedScript
    } else if (
      pendingCommittedScriptRef.current !== null
      && !alignDataSourceSnapshots(pendingCommittedScriptRef.current.data_sources, resolvedScript.data_sources).anyChanged
    ) {
      pendingCommittedScriptRef.current = resolvedScript
    }
    commitJsonDraft(resolvedScript, message)
    latestJsonDirtyRef.current = false
    currentAuthoringSourceRef.current = {
      script: resolvedScript,
      jsonText: formatScriptJsonCached(resolvedScript),
      jsonDirty: false,
      invalid: false,
    }
  }
  const commitResolvedJsonDraftRef = useRef(commitResolvedJsonDraft)
  commitResolvedJsonDraftRef.current = commitResolvedJsonDraft

  // Makes a persisted script the editor's saved state: its paired baseline,
  // the server's canonical document when the editor still holds the one that
  // was persisted (adoptDocument), and the parent's echo of it as this
  // editor's own, so the echo does not reload the editor.
  const adoptPersistedScript = (
    saved: { stored: StoredScript; baseline: ScriptAuthoringBaseline | null; definition: ScriptData; submitted: ScriptData },
    adoptDocument: boolean,
    unflushedJsonScript: ScriptData = currentAuthoringSourceRef.current.script,
    snapshotEdits?: readonly PendingParameterDataCellEdit[],
  ) => {
    if (saved.baseline) acceptSavedBaseline(saved.baseline)
    if (adoptDocument) {
      if (latestJsonDirtyRef.current) {
        reconcileFlushedJsonDraftDataSources(unflushedJsonScript, snapshotEdits)
      } else {
        clearCatalogFieldDrafts()
      }
      // Adopt the server's canonical document without treating normalization as
      // an edit or resetting the current selection/history on the parent echo.
      const formattedSaved = formatScriptJson(saved.definition)
      externalDatasetGenerationRef.current += 1
      pendingCommittedScriptRef.current = null
      latestCommittedScriptRef.current = saved.definition
      syncLiveJsonInputsRef.current?.({ script: saved.definition, jsonText: formattedSaved, jsonDirty: false })
      restoreScript(saved.definition)
      setJsonText(formattedSaved)
      setJsonDirty(false)
      validationDocumentKeyRef.current = formattedSaved
    }
    ownSavedEditorEchoRef.current = {
      id: saved.stored.id,
      projectId: saved.stored.project_id || saved.definition.project_id || projectId,
      folderId: folderId ?? null,
      documentKey: formatScriptJson(saved.definition),
      submitted: saved.submitted,
      baseline: saved.baseline,
    }
    repairAdoptedEchoRef.current = null
    markBaseline(saved.definition)
    hydratedBaselineOwnerRef.current = {
      scriptId: saved.stored.id,
      projectId: saved.stored.project_id || saved.definition.project_id || projectId,
      folderId: folderId ?? null,
    }
    markSaved()
  }
  const saveScriptNow = async (result: { laterEdits: boolean; keepAuthoringOpen?: boolean; queuedForApproval?: boolean } = { laterEdits: false }): Promise<boolean> => {
    if (secretBindingsOpen || (scriptId && (authoringRevisionState !== 'ready' || !authoringBaseline))) return false
    // A create already landed in this editor, which waits for the page to open
    // the saved script: another create would make a second script.
    if (savedScriptOpeningRef.current && !scriptId) {
      setError(SAVED_SCRIPT_OPENING)
      return false
    }
    const requestResourceScope = editorResourceScopeRef.current
    if (saveInFlightScopeRef.current === requestResourceScope) return false
    const requestID = ++saveRequestRef.current
    const requestIsCurrent = () => (
      editorMountedRef.current
      && editorResourceScopeRef.current === requestResourceScope
      && saveRequestRef.current === requestID
    )
    saveInFlightScopeRef.current = requestResourceScope
    const intentOwner = createIntentRef.current
    setError(''); setSuccess(''); setWarnings([]); setSaving(true); setRefusedIntent(null)
    setValidationEvidence(null)
    clearValidatedBinding()
    setValidationReplayPreflight(null)
    unboundValidationInputKeyRef.current = null
    setValidationSidebarResult(null)
    try {
      const unflushedDraftAtSave = currentAuthoringSourceRef.current.script
      const snapshotCellEditsAtSave = Array.from(pendingParameterDataCellEditsRef.current.values())
      const {
        script: flushedScript,
        documentKey: documentKeyAtSave,
      } = resolveDraft()
      const postResolveCellEditsAtSave = new Map(pendingParameterDataCellEditsRef.current)
      const fieldDraftGenerationAtSave = fieldDraftEditGenerationRef.current
      const pendingEditsUnchangedSince = (expectedCellEdits: ReadonlyMap<string, PendingParameterDataCellEdit>) => (
        samePendingCellEditsMap(pendingParameterDataCellEditsRef.current, expectedCellEdits)
        && (fieldDraftEditGenerationRef.current === fieldDraftGenerationAtSave || (!catalogFieldDrafts.hasPending() && !auraEnvelopeDrafts.hasPending()))
      )
      validationDocumentKeyRef.current = documentKeyAtSave
      const ownNormalization = ownSavedEditorEchoRef.current
      const normalizedDraft = ownNormalization?.baseline && authoringBaseline?.projection.content_revision === ownNormalization.baseline.projection.content_revision
        ? reapplyScriptDraft(flushedScript, authoringBaseline, ownNormalization.submitted) : flushedScript
      const persisted = await persistScriptAuthoringDraft({
        scriptId, projectId, folderId, baseline: authoringBaseline,
        draft: normalizedDraft, importBaseline: importBaselineScript || initialScript || null,
        createIntent: { current: intentOwner.intent, fresh: intentOwner.fresh, update: next => { intentOwner.intent = next; intentOwner.fresh = false } },
      }, { api, isCurrent: requestIsCurrent })
      if (persisted.kind === 'superseded') return persisted.saved
      if (persisted.kind === 'invalid') { setShowAuthorProblems(true); return false }
      const currentScript = persisted.script
      if (persisted.kind === 'approval') {
        const unchangedSinceQueued = computeValidationDocumentKeyRef.current() === documentKeyAtSave && pendingEditsUnchangedSince(postResolveCellEditsAtSave)
        result.laterEdits = !unchangedSinceQueued
        result.queuedForApproval = true
        if (unchangedSinceQueued) commitResolvedJsonDraft(currentScript, unflushedDraftAtSave, undefined, snapshotCellEditsAtSave)
        // Approval is still pending: no library baseline or saved marker exists.
        setSuccess(`Java Vuser draft "${persisted.name}" queued for approval. Approve it from Scripts to add it to the library.`)
        saveAndConfigureRequestedRef.current = false
        onApprovalQueued?.(persisted.approval, { laterEdits: !unchangedSinceQueued })
        return true
      }
      const { stored: savedScript, baseline: savedBaseline, definition: savedDefinition } = persisted
      const adoptedSavedDocument = computeValidationDocumentKeyRef.current() === documentKeyAtSave && pendingEditsUnchangedSince(postResolveCellEditsAtSave)
      const editorSubmittedBase = adoptedSavedDocument ? currentScript : flushedScript
      adoptPersistedScript({ stored: savedScript, baseline: savedBaseline, definition: savedDefinition, submitted: editorSubmittedBase }, adoptedSavedDocument, unflushedDraftAtSave, snapshotCellEditsAtSave)
      const postAdoptCellEdits = new Map(pendingParameterDataCellEditsRef.current)
      const expectedCurrentDocumentKey = adoptedSavedDocument ? formatScriptJson(savedDefinition) : documentKeyAtSave
      if (!scriptId) {
        savedScriptOpeningRef.current = true
        setSavedScriptOpening(true)
      }
      const persistedSecretNames = new Set(scriptSecretReferenceSummaries(savedDefinition).map(binding => binding.name))
      pendingCreatedSecretNamesRef.current = pendingCreatedSecretNamesRef.current.filter(name => !persistedSecretNames.has(name))
      setSuccess(persisted.replayed ? 'This draft had already been saved by an earlier attempt; the saved script is opening.' : 'Script saved successfully!')
      if (scriptId) {
        await refreshScriptSecretStatus()
        if (!requestIsCurrent()) return true
        setProjectSecretProbeRetryGeneration(generation => generation + 1)
      }
      const configureSecrets = saveAndConfigureRequestedRef.current
      saveAndConfigureRequestedRef.current = false
      if (!requestIsCurrent()) return true
      const hasLaterDraft = computeValidationDocumentKeyRef.current() !== expectedCurrentDocumentKey || !pendingEditsUnchangedSince(adoptedSavedDocument ? postAdoptCellEdits : postResolveCellEditsAtSave)
      result.laterEdits = hasLaterDraft
      const source = currentAuthoringSourceRef.current
      const liveCommitted = latestCommittedScriptRef.current
      const baseForLateDraft = source.jsonDirty
        ? source.script
        : (pendingCommittedScriptRef.current ?? liveCommitted)
      const lateDraft = hasLaterDraft
        ? resolveBestEffortDraftScript(baseForLateDraft, source.jsonDirty, liveCommitted)
        : !savedBaseline
          ? currentScript
          : undefined
      const retainedDraft = lateDraft && savedBaseline ? reapplyScriptDraft(lateDraft, savedBaseline, editorSubmittedBase) : lateDraft
      const retainedJsonText = hasLaterDraft && source.jsonDirty && source.invalid ? source.jsonText : undefined
      const retainedCreatedSecretNames = pendingCreatedSecretNamesRef.current.length ? [...pendingCreatedSecretNamesRef.current] : undefined
      // The file under way goes into this editor's script: it stays open.
      if (appUploadingRef.current) {
        result.keepAuthoringOpen = true
        // The page opens a script saved for the first time in a new editor.
        if (!scriptId) handOverAppUploadRef.current(savedScript.id)
      }
      // Nothing is awaited after onSave: the page holds back the return that
      // follows a save in the same turn (useScriptsAuthoringState).
      if (hasLaterDraft || configureSecrets || retainedDraft || retainedCreatedSecretNames) onSave?.(savedScript, { ...(hasLaterDraft ? { laterEdits: true } : {}), ...(result.keepAuthoringOpen ? { keepAuthoringOpen: true } : {}), ...(configureSecrets ? { configureSecrets: true } : {}), ...(retainedDraft ? { retainedDraft } : {}), ...(retainedJsonText !== undefined ? { retainedJsonText } : {}), ...(retainedCreatedSecretNames ? { retainedCreatedSecretNames } : {}) })
      else if (result.keepAuthoringOpen) onSave?.(savedScript, { keepAuthoringOpen: true })
      else onSave?.(savedScript)
      return true
    } catch (e: unknown) {
      if (!requestIsCurrent()) return false
      saveAndConfigureRequestedRef.current = false
      if (scriptId && scriptSaveNeedsReconciliation(e)) {
        blockForReconciliation(e instanceof ApiError && e.status === 412
          ? 'The authored script or its placement changed since this editor loaded. Your draft was not saved. Load the current baseline, inspect the diff, and explicitly reapply or reload.'
          : 'We could not confirm whether this save reached the server. Your draft is kept here. Load the current version to compare it with your draft, then reapply your changes.')
      }
      const baseMessage = scriptSaveFailedOnServer(e)
        ? `Saving failed on the server; your draft is kept here. Choose Save to try again. Server detail: ${getErrorMessage(e, 'none given')}`
        : getErrorMessage(e, 'Failed to save script')
      const createdNames = pendingCreatedSecretNamesRef.current
      const message = createdNames.length > 0
        ? `${baseMessage} ${createdNames.join(', ')} ${createdNames.length === 1 ? 'was' : 'were'} already created and remain in the project vault as unused entries until this draft is saved or the entries are removed administratively.`
        : baseMessage
      if (e instanceof AuthoringCreateNeedsNewIntent) setRefusedIntent({ owner: intentOwner, message })
      setError(message)
      if (getErrorMessage(e, '').includes('Script JSON is invalid')) {
        setDebuggerBottomTab('problems')
      }
      return false
    } finally {
      if (saveInFlightScopeRef.current === requestResourceScope) {
        saveInFlightScopeRef.current = null
      }
      if (requestIsCurrent()) setSaving(false)
    }
  }
  const saveScript = (options: { keepAuthoringOpen?: boolean; libraryCopy?: boolean } = {}): Promise<boolean> => {
    const scope = editorResourceScopeRef.current
    const running = runningSaveRef.current
    // A Java Vuser draft queued for approval is not in the library yet, so
    // there is no saved script to debug (Save and debug).
    const answered = (saved: boolean, result: { queuedForApproval?: boolean }) => saved && !(options.libraryCopy && result.queuedForApproval)
    if (running && running.scope === scope) {
      // The running save holds the document as it was when it started; edits
      // made since are not in it, so a request to save them is not answered
      // by it (the leave prompt stays open and says so).
      return running.outcome.then(saved => {
        if (saved && running.result.laterEdits) throw new Error('The save that was running has finished, but edits made since it started are not saved yet. They are still in the editor.')
        return answered(saved, running.result)
      })
    }
    const result: { laterEdits: boolean; keepAuthoringOpen?: boolean; queuedForApproval?: boolean } = { laterEdits: false, keepAuthoringOpen: options.keepAuthoringOpen }
    const outcome = saveScriptNow(result)
    runningSaveRef.current = { scope, outcome, result }
    void outcome.finally(() => {
      if (runningSaveRef.current?.outcome === outcome) runningSaveRef.current = null
    })
    return options.libraryCopy ? outcome.then(saved => answered(saved, result)) : outcome
  }
  const handleSave = (): Promise<boolean> => saveScript()
  handleSaveRef.current = saveScript

  // Shows an admitted validation result: its replay preflight, its evidence
  // and its summary. A fresh check describes the draft now; an earlier
  // refused start no longer does.
  const showValidationResult = (res: ScriptValidationResponse) => {
    const validationWarnings = normalizeWarnings(res.warnings)
    setValidationReplayPreflight(res.preflight || null)
    setValidationPreflightFromRun(false)
    setReplayStartRefusal(null)
    setValidationEvidence({
      data_source_fit: res.data_source_fit,
      ai_guardrails: res.ai_guardrails,
      authoring_health: res.authoring_health,
    })
    unboundValidationInputKeyRef.current = null
    setValidationSidebarResult(res.valid ? {
      tone: validationWarnings.length > 0 ? 'warning' : 'success',
      message: validationWarnings.length > 0 ? 'Script validation passed with warnings.' : 'Script validation passed.',
      warnings: validationWarnings,
      issues: [],
    } : {
      tone: 'error',
      message: 'Script validation failed.',
      warnings: validationWarnings,
      issues: res.issues.length > 0 ? res.issues : ['Script validation failed.'],
    })
  }
  // A repair's notice, kept through the check of the repaired copy it asks
  // for (a ref: handleValidateScript is also a click handler).
  const keepSuccessOnNextValidateRef = useRef(false)
  // What an applied repair says, in the editor's own live region: the step's
  // repair panel unmounts once its last blocker clears. A trailing space
  // toggles so a second repair is announced too.
  const [repairAnnouncement, setRepairAnnouncement] = useState('')
  const [repairFocusRequest, setRepairFocusRequest] = useState(0)
  // A guided repair the server saved to this script (ScriptBlockerRepairPanel).
  // Apply needs a clean editor, so the editor holds exactly the copy the
  // repair started from: it adopts the repaired copy and its validation as a
  // save would. An edit made while the apply ran is in neither copy, so the
  // editor stops for reconciliation rather than drop the edit or the repair.
  const handleScriptRepairApplied = (response: ScriptRepairResponse) => {
    const stored = response.stored
    if (!editorMountedRef.current || !scriptId || !stored || stored.id !== scriptId) return
    if (isLiveScriptEditorDirty() || authoringBaseline?.projection.content_revision !== response.content_revision) {
      blockForReconciliation('The repair was saved to the script while this editor had other changes. Load the current version to compare it with your draft, then reapply your changes or reload.')
      return
    }
    let savedBaseline: ScriptAuthoringBaseline
    try {
      savedBaseline = baselineFromSavedScript(stored, projectId)
    } catch {
      blockForReconciliation('We could not confirm the repaired script. Load the current version to compare it with this editor.')
      return
    }
    const definition = savedBaseline.projection.script
    adoptPersistedScript({ stored, baseline: savedBaseline, definition, submitted: definition }, true)
    setError(''); setWarnings([])
    // The apply validated the revision it saved, which is the document this
    // editor holds from the next render on: bind the result to both. That
    // check had no session variables, so with some set it could name a value
    // they supply: the repaired document is checked again with them instead.
    const validation = response.validation
    const hasReplayVariables = Object.keys(replayConfiguredVariables || {}).length > 0
    if (validation && !hasReplayVariables && validation.validated_content_revision === savedBaseline.projection.content_revision) {
      const documentKey = formatScriptJson(definition)
      const request = beginValidation({ script: definition, documentKey, fingerprint: draftFingerprint(documentKey), editGeneration: parameterDataEditGenerationRef.current }, true)
      validatedStoredRef.current = true
      adoptValidated({ ...request, sent: { ...request.sent, contentRevision: savedBaseline.projection.content_revision } }, documentKey, validation.validation_context ?? null)
      showValidationResult(validation)
    } else {
      invalidateValidation()
      setValidationEvidence(null)
      setValidationReplayPreflight(null)
      unboundValidationInputKeyRef.current = null
      setValidationSidebarResult(null)
      setReplayStartRefusal(null)
      if (hasReplayVariables) {
        // The check that follows keeps the notice: it is the only place the
        // save is confirmed once the step has no blocker left to show it.
        keepSuccessOnNextValidateRef.current = true
        setRevalidateAfterEdit(count => count + 1)
      }
    }
    setSuccess(REPAIR_APPLIED)
    setRepairAnnouncement(previous => previous === REPAIR_APPLIED ? `${REPAIR_APPLIED}\u00a0` : REPAIR_APPLIED)
    setRepairFocusRequest(request => request + 1)
    void refreshScriptSecretStatus()
    setProjectSecretProbeRetryGeneration(generation => generation + 1)
    repairAdoptedEchoRef.current = { documentKey: formatScriptJson(definition) }
    // The step may have other blockers to repair: a page hosting the editor keeps it open.
    onSave?.(stored, { keepAuthoringOpen: true })
  }
  scriptRepairAppliedRef.current = handleScriptRepairApplied
  // The saved copy changed under the editor, or an apply's outcome is unknown.
  const handleScriptRepairReconcile = (cause: unknown) => {
    blockForReconciliation(cause instanceof ApiError && cause.status === 412
      ? 'The saved script changed since this editor loaded it, so the repair was not applied. Load the current version, review it, then repair again.'
      : 'We could not confirm whether this repair reached the server. Load the current version to see whether it was applied.')
  }

  const handleValidateScript = async () => {
    refreshReplayPools()
    const requestResourceScope = editorResourceScopeRef.current
    setError('')
    if (keepSuccessOnNextValidateRef.current) keepSuccessOnNextValidateRef.current = false
    else setSuccess('')
    setWarnings([])
    setValidationEvidence(null)
    setValidationReplayPreflight(null)
    unboundValidationInputKeyRef.current = null
    setValidationSidebarResult(null)
    // A stored script is attested only while the editor holds exactly its
    // baseline; anything else validates the resolved draft, pending data
    // cells included. The stored check judges without session variables, so
    // with some set the clean copy is checked as a draft with them, as a
    // debug start would judge it.
    const hasReplayVariables = Object.keys(replayConfiguredVariables || {}).length > 0
    const hasLivePendingEdits = pendingParameterDataCellEditsRef.current.size > 0 || catalogFieldDrafts.hasPending() || auraEnvelopeDrafts.hasPending()
    let stored = Boolean(scriptId) && !isLiveScriptEditorDirty() && !hasLivePendingEdits && Boolean(authoringBaseline) && !hasReplayVariables
    let draft: ResolvedScriptDraft
    const unflushedDraftAtValidation = currentAuthoringSourceRef.current.script
    const snapshotCellEditsAtValidation = Array.from(pendingParameterDataCellEditsRef.current.values())
    try {
      draft = resolveDraft()
    } catch (e: unknown) {
      unboundValidationInputKeyRef.current = computeUnboundValidationKeyRef.current()
      setValidationSidebarResult({ tone: 'error', message: getErrorMessage(e, 'Script validation failed'), warnings: [], issues: [] })
      setDebuggerBottomTab('problems')
      return
    }
    const postResolveCellEdits = new Map(pendingParameterDataCellEditsRef.current)
    const fieldDraftGenerationAtValidation = fieldDraftEditGenerationRef.current
    const pendingEditsMatchValidationSnapshot = () => (
      samePendingCellEditsMap(pendingParameterDataCellEditsRef.current, postResolveCellEdits)
      && (fieldDraftEditGenerationRef.current === fieldDraftGenerationAtValidation || (!catalogFieldDrafts.hasPending() && !auraEnvelopeDrafts.hasPending()))
    )
    const resolvedDraftUnboundKey = () =>
      `${draft.documentKey}\0\0${parameterDataEditGenerationRef.current}\0${pendingParameterDataCellEditsRef.current.size}\0${currentAuthoringRevisionRef.current}\0${validationContextRef.current}\0${replayVariablesTextRef.current}`
    let request = beginValidation(draft, stored)
    const requestIsCurrent = () => isLatestValidation(request) && editorResourceScopeRef.current === requestResourceScope
    setValidating(true)
    try {
      const currentScript = draft.script
      const validateAsDraft = () => api.validateDraftScript(currentScript, projectId, folderId, replayConfiguredVariables || undefined, { fingerprint: draft.fingerprint })
      let res = stored && scriptId ? await api.validateScript(scriptId) : await validateAsDraft()
      if (!requestIsCurrent()) return
      let admission = admitValidation(request, res)
      if (admission === 'unbound' && stored && !res.validated_content_revision) {
        // The controller attested no stored revision (an older peer, a
        // failed durable read): the clean editor holds exactly its baseline,
        // so validate that document as a draft, bound by its fingerprint.
        stored = false
        request = beginValidation(draft, false)
        res = await validateAsDraft()
        if (!requestIsCurrent()) return
        admission = admitValidation(request, res)
      }
      if (admission === 'superseded') return
      if (!pendingEditsMatchValidationSnapshot()) return
      if (admission === 'unbound') {
        unboundValidationInputKeyRef.current = resolvedDraftUnboundKey()
        setValidationSidebarResult({
          tone: 'error',
          message: stored
            ? 'The stored script changed since this editor loaded it, so this validation does not describe your baseline. Reload the script or recheck the draft.'
            : 'The controller did not confirm which draft it validated. Recheck readiness with a compatible controller.',
          warnings: [],
          issues: [],
        })
        return
      }
      const validationScript = applyValidationRuntimeSettingsMetadata(currentScript, res)
      showValidationResult(res)
      const validatedDocumentKey = formatScriptJson(validationScript)
      validatedStoredRef.current = stored
      adoptValidated(request, validatedDocumentKey, res.validation_context ?? null)
      // Validation can only add derived metadata (an import's runtime
      // settings parity): debug evidence for the document it validated still
      // describes the committed one.
      setReplayDocumentFingerprint(current => current === draft.fingerprint ? draftFingerprint(validatedDocumentKey) : current)
      if (latestJsonDirtyRef.current || currentScript.metadata?.import || validationScript !== currentScript) {
        commitResolvedJsonDraft(validationScript, unflushedDraftAtValidation, undefined, snapshotCellEditsAtValidation)
      }
    } catch (e: unknown) {
      if (!requestIsCurrent() || !validationRequestIsCurrent(request) || !pendingEditsMatchValidationSnapshot()) return
      const validationWarnings = normalizeWarnings(getErrorWarnings(e))
      setValidationEvidence(null)
      clearValidatedBinding()
      setValidationReplayPreflight(null)
      unboundValidationInputKeyRef.current = resolvedDraftUnboundKey()
      setValidationSidebarResult({
        tone: 'error',
        message: getErrorMessage(e, 'Script validation failed'),
        warnings: validationWarnings,
        issues: [],
      })
      if (getErrorMessage(e, '').includes('Script JSON is invalid')) {
        setDebuggerBottomTab('problems')
      }
    } finally {
      if (requestIsCurrent()) setValidating(false)
    }
  }

  // A replay-evidence edit (switching a request to auto+h3) validates the
  // edited draft once it has rendered, so the check sees the new policy.
  const latestValidateScript = useRef(handleValidateScript)
  useEffect(() => { latestValidateScript.current = handleValidateScript })
  const [revalidateAfterEdit, setRevalidateAfterEdit] = useState(0)
  useEffect(() => {
    if (revalidateAfterEdit > 0) void latestValidateScript.current()
  }, [revalidateAfterEdit])

  const handleGenerateBrowserHTTPPreview = async () => {
	const requestID = ++httpConversionRequestRef.current
    setHttpConversionError('')
    setSuccess('')
    setHttpConversionGenerating(true)
    try {
      const currentScript = resolveDraft().script
      const networkEntries = replayNetworkEntriesForConversion(replayReport, browserReplaySession)
      const res = await api.previewBrowserToHTTP({
        name: `${currentScript.name || 'Browser Script'} HTTP Draft`,
        project_id: projectId || currentScript.project_id,
        replay_session_id: browserReplaySession?.id || activeReplaySessionId || undefined,
        source_browser_script: currentScript,
        network_entries: networkEntries,
      })
	  if (httpConversionRequestRef.current !== requestID) return
      setHttpConversionPreview(res)
      setWarnings(normalizeWarnings(res.warnings))
      setSuccess('Generated HTTP draft preview from browser replay evidence.')
    } catch (e: unknown) {
	  if (httpConversionRequestRef.current !== requestID) return
      setHttpConversionPreview(null)
      setWarnings(normalizeWarnings(getErrorWarnings(e)))
      setHttpConversionError(isSessionHostLostError(e)
        ? formatSessionHostLostMessage(e, 'browser_replay')
        : getErrorMessage(e, 'Failed to generate HTTP draft preview'))
      if (getErrorMessage(e, '').includes('Script JSON is invalid')) {
        setDebuggerBottomTab('problems')
      }
    } finally {
	  if (httpConversionRequestRef.current === requestID) setHttpConversionGenerating(false)
    }
  }

  const workspaceDocuments = useRef<Partial<Record<WorkbenchMode, CenterWorkbenchTabId>>>({})
  const workspaceTabRef = useRef<WorkbenchMode>(workspaceTab)
  workspaceTabRef.current = workspaceTab
  useEffect(() => { workspaceDocuments.current = {} }, [scriptId, projectId, folderId])
  const activateWorkspaceTab = useCallback((nextTab: WorkbenchMode, options?: { skipDefaultTab?: boolean }) => {
    const currentTab = workspaceTabRef.current
    if (nextTab === currentTab) return
    if (nextTab !== 'author') cancelPendingBodyFocus()
    workspaceTabRef.current = nextTab
    workspaceDocuments.current[currentTab] = effectiveActiveCenterTabId
    const nextDocument = workspaceDocuments.current[nextTab]
      || (nextTab === 'debug' && isBrowserScript ? BROWSER_REPLAY_TAB_ID : ACTION_LIST_TAB_ID)
    const resolvedNextDocument = (nextDocument === BROWSER_REPLAY_TAB_ID || nextDocument === 'debug-summary' || nextDocument === SAVED_RUNS_TAB_ID) && nextTab === 'author'
      ? ACTION_LIST_TAB_ID
      : nextDocument
    setWorkspaceTab(nextTab)
    onWorkspaceChange?.(nextTab)
    if (!options?.skipDefaultTab) {
      openCenterTab(resolvedNextDocument)
    }
    if (nextTab === 'debug') {
      setDebuggerTab(prev => (prev === 'help' || prev === 'agent' || prev === 'run-config' ? prev : 'variables'))
      if (!options?.skipDefaultTab) {
        setDebugNarrowPane('editor')
      }
    } else {
      setSavedRunsFocusRequest(null)
      setDebuggerSettingsOpen(false)
      setDebuggerReadinessOpen(false)
    }
  }, [cancelPendingBodyFocus, effectiveActiveCenterTabId, isBrowserScript, onWorkspaceChange, openCenterTab, setDebugNarrowPane, setDebuggerReadinessOpen, setDebuggerSettingsOpen, setDebuggerTab])
  useEffect(() => {
    if (workspaceTab !== 'debug') {
      setSavedRunsFocusRequest(null)
      setDebuggerSettingsOpen(false)
      setDebuggerReadinessOpen(false)
    }
  }, [workspaceTab, setDebuggerReadinessOpen, setDebuggerSettingsOpen])
  const prevSyncedRouteRef = useRef<{
    storageKey: string
    workspace: WorkbenchMode | undefined
    tab: CenterWorkbenchTabId | null | undefined
  }>({
    storageKey: centerTabsStorageKey,
    workspace: initialWorkspace,
    tab: isInitialScriptHydrated && (!resolvedInitialCenterTab || availableCenterTabIds.has(resolvedInitialCenterTab))
      ? resolvedInitialCenterTab
      : undefined,
  })
  const effectiveActiveCenterTabIdRef = useRef(effectiveActiveCenterTabId)
  effectiveActiveCenterTabIdRef.current = effectiveActiveCenterTabId
  const onCenterTabChangeRef = useRef(onCenterTabChange)
  onCenterTabChangeRef.current = onCenterTabChange
  const targetSyncedWorkspace = initialWorkspace || (isEditingExisting ? 'author' : undefined)
  const workspaceSyncPending = prevSyncedRouteRef.current.workspace !== initialWorkspace
    && Boolean(targetSyncedWorkspace && targetSyncedWorkspace !== workspaceTab)
  const routeTargetTab = prevSyncedRouteRef.current.tab === undefined
    || prevSyncedRouteRef.current.storageKey !== centerTabsStorageKey
    || prevSyncedRouteRef.current.tab !== resolvedInitialCenterTab
    ? resolvedInitialCenterTab
    : undefined
  const tabSyncPending = routeTargetTab !== undefined
    && routeTargetTab !== null
    && (workspaceSyncPending && targetSyncedWorkspace
      ? tabsForWorkspaceMode(targetSyncedWorkspace).some(tab => tab.id === routeTargetTab)
      : currentWorkbenchTabs.some(tab => tab.id === routeTargetTab))
    && effectiveActiveCenterTabId !== routeTargetTab
  const pendingRouteSync = (isEditingExisting && !isInitialScriptHydrated) || workspaceSyncPending || tabSyncPending
  useEffect(() => {
    if (!isInitialScriptHydrated || pendingRouteSync) return
    if (workspaceTab === 'debug' && isBrowserScript && (centerTabsState.activeTabId === ACTION_LIST_TAB_ID || DEBUG_HIDDEN_CENTER_TABS.has(centerTabsState.activeTabId))) {
      openCenterTab(BROWSER_REPLAY_TAB_ID)
      setDebugNarrowPane('editor')
    }
    if (workspaceTab === 'author' && (centerTabsState.activeTabId === BROWSER_REPLAY_TAB_ID || centerTabsState.activeTabId === 'debug-summary' || centerTabsState.activeTabId === SAVED_RUNS_TAB_ID)) {
      openCenterTab(ACTION_LIST_TAB_ID)
      setNarrowAuthorPane('editor')
    }
  }, [centerTabsState.activeTabId, isBrowserScript, isInitialScriptHydrated, openCenterTab, pendingRouteSync, setDebugNarrowPane, workspaceTab])
  useEffect(() => {
    if (!isInitialScriptHydrated) return
    const prev = prevSyncedRouteRef.current
    const storageKeyChanged = prev.storageKey !== centerTabsStorageKey
    const workspaceChanged = prev.workspace !== initialWorkspace
    const tabChanged = prev.tab === undefined || storageKeyChanged || prev.tab !== resolvedInitialCenterTab
    prevSyncedRouteRef.current = {
      storageKey: centerTabsStorageKey,
      workspace: initialWorkspace,
      tab: resolvedInitialCenterTab,
    }
    const targetWorkspace = workspaceChanged
      ? (initialWorkspace || (isEditingExisting ? 'author' : undefined))
      : undefined
    if (targetWorkspace && targetWorkspace !== workspaceTabRef.current) {
      activateWorkspaceTab(targetWorkspace, {
        skipDefaultTab: tabChanged || Boolean(resolvedInitialCenterTab),
      })
    }
    const effectiveWorkspace = targetWorkspace || workspaceTabRef.current
    const syncNarrowPane = () => {
      if (effectiveWorkspace === 'debug') setDebugNarrowPane('editor')
      else if (effectiveWorkspace === 'author') setNarrowAuthorPane('editor')
    }
    const targetTabs = tabsForWorkspaceMode(effectiveWorkspace)
    if (tabChanged) {
      if (resolvedInitialCenterTab) {
        if (targetTabs.some(tab => tab.id === resolvedInitialCenterTab)) {
          setCenterTabsState(current => activateCenterTabInState(current, resolvedInitialCenterTab))
          syncNarrowPane()
        } else if (!editorOwnsSavedEcho) {
          const fallbackTabId = effectiveWorkspace === 'debug' && isBrowserScript ? BROWSER_REPLAY_TAB_ID : ACTION_LIST_TAB_ID
          const normalizedTabId = targetTabs.some(tab => tab.id === effectiveActiveCenterTabIdRef.current)
            ? effectiveActiveCenterTabIdRef.current
            : (targetTabs.find(tab => tab.id === fallbackTabId)?.id ?? targetTabs[0]?.id ?? fallbackTabId)
          if (normalizedTabId !== effectiveActiveCenterTabIdRef.current) {
            openCenterTab(normalizedTabId)
          }
          syncNarrowPane()
          if (isEditingExisting) {
            onCenterTabChangeRef.current?.(normalizedTabId)
          }
        }
      } else if (prev.tab != null && !storageKeyChanged && !editorOwnsSavedEcho) {
        const fallbackTabId = effectiveWorkspace === 'debug' && isBrowserScript ? BROWSER_REPLAY_TAB_ID : ACTION_LIST_TAB_ID
        openCenterTab(fallbackTabId)
        syncNarrowPane()
      }
    }
    if (targetWorkspace === 'debug') {
      setDebugNarrowPane('editor')
    }
  }, [
    activateWorkspaceTab,
    centerTabsStorageKey,
    editorOwnsSavedEcho,
    initialWorkspace,
    isBrowserScript,
    isEditingExisting,
    isInitialScriptHydrated,
    openCenterTab,
    resolvedInitialCenterTab,
    setDebugNarrowPane,
    tabsForWorkspaceMode,
  ])
  useEffect(() => {
    if (!isEditingExisting || !isInitialScriptHydrated || pendingRouteSync) return
    onWorkspaceChange?.(workspaceTab)
  }, [isEditingExisting, isInitialScriptHydrated, onWorkspaceChange, pendingRouteSync, workspaceTab])
  useEffect(() => {
    if (!isEditingExisting || !isInitialScriptHydrated || pendingRouteSync) return
    onCenterTabChange?.(effectiveActiveCenterTabId)
  }, [effectiveActiveCenterTabId, isEditingExisting, isInitialScriptHydrated, onCenterTabChange, pendingRouteSync])

  // Leaves Debug for the same document in Author; selections are editor state and stay as they are.
  const editInAuthor = useCallback((tabId: CenterWorkbenchTabId) => {
    activateWorkspaceTab('author')
    openCenterTab(tabId)
    setNarrowAuthorPane('editor')
  }, [activateWorkspaceTab, openCenterTab])

  const openReplayDebugger = useCallback((openSettings = false) => {
    activateWorkspaceTab('debug')
    if (openSettings) {
      setDebuggerReadinessOpen(false)
      setDebuggerSettingsOpen(true)
    }
  }, [activateWorkspaceTab, setDebuggerReadinessOpen, setDebuggerSettingsOpen])

  const showDebugSummary = useCallback(() => {
    const activeId = browserReplaySession?.id || replayReport?.replay_session_id
    if (activeId && nativeReplaySessionIdsRef.current.has(activeId)) return
    workspaceTabRef.current = 'debug'
    setWorkspaceTab('debug')
    openCenterTab('debug-summary')
    setDebugNarrowPane('editor')
  }, [browserReplaySession?.id, openCenterTab, replayReport?.replay_session_id, setDebugNarrowPane])
  const debugCompletionSnapshot = useDebugCompletionSummary({
    session: liveEffectiveBrowserReplaySession, report: liveEffectiveReplayReport, running: replaying || nativeReplayBusy,
    scriptName: currentRunRef.current?.scriptName || script.name,
    draft: currentRunRef.current?.draft || false,
    transactions: currentRunRef.current?.transactions,
    onComplete: showDebugSummary,
  })
  const concurrencyUnsupportedReason = concurrencyDebugProtocolUnsupportedReason(script.protocol)
  const isConcurrencyRun = Boolean(
    currentRunRef.current?.concurrency
    || browserReplaySession?.mode === 'concurrency'
    || browserReplaySession?.concurrency
    || concurrencyProgress,
  )
  const multiVUserDisabledTitle = replaying && isConcurrencyRun ? 'Not available for a multi-VUser run' : undefined
  const [retainedDebugRunHistory, setDebugRunHistory] = useState<DebugRunRecord[]>([])
  const debugRunHistory = useMemo(() => retainedDebugRunHistory.map(record =>
    runtimeEvidenceUnavailable(record.report) || (runtimeVariablesUnavailable &&
      (record.id === currentRunRef.current?.id || record.id === unavailableRuntimeSessionId || record.report.replay_session_id === unavailableRuntimeSessionId))
      ? { ...record, report: omitUnavailableReplayReport(record.report) } : record),
  [retainedDebugRunHistory, runtimeVariablesUnavailable, unavailableRuntimeSessionId])
  useEffect(() => {
    if (!replayReport?.completed_at || !currentRunRef.current) return
    const activeId = currentRunRef.current.id
    const matchingSession = browserReplaySession && (
      browserReplaySession.id === activeId || browserReplaySession.id === replayReport.replay_session_id
    ) ? browserReplaySession : null
    const concurrencySummary = matchingSession?.concurrency?.summary
    const contentHash = concurrencySummary?.content_hash || matchingSession?.content_hash || replayReport.script_hash
    const record = structuredClone({
      ...currentRunRef.current,
      ...(concurrencySummary ? { concurrencySummary } : {}),
      ...(contentHash ? { contentHash } : {}),
      report: replayReport,
    })
    setDebugRunHistory(previous => [record, ...previous.filter(r => r.id !== record.id)].slice(0, 5))
  }, [replayReport, browserReplaySession])
  useEffect(() => {
    currentRunRef.current = null
    activeConcurrencyModeRef.current = false
    concurrencyCursorRef.current = { sessionId: '', eventsAfter: -1, logsAfter: -1 }
    concurrencyEvidenceRef.current = { sessionId: '', events: [], logs: [] }
    setConcurrencyProgress(null)
    setConcurrencyDialogOpen(false)
    setConcurrencyDialogInitialConfig(null)
    setDebugRunHistory([])
    if (savedRunsResetPendingRef.current) {
      savedRunsResetPendingRef.current = false
      openSavedRunSeqRef.current += 1
      openingSavedRunIdRef.current = null
      deletingSavedRunIdsRef.current.clear()
      exportingSavedRunKeysRef.current.clear()
      setOpenedSavedRun(null)
      setSavedRunDiffRecords({})
      setOpeningSavedRunId(null)
      setDeletingSavedRunIds(prev => (prev.size === 0 ? prev : new Set()))
      setExportingSavedRunKeys(prev => (prev.size === 0 ? prev : new Set()))
      setSavedRunsFocusRequest(null)
      consumedSummaryFocusRequestIdRef.current = summaryHeadingFocusRequestIdRef.current
      setLoadingSavedRunDiffId(null)
      setSavedRunDiffError('')
      setSavedBySessionId({})
      setExpiredSaveSessionIds({})
    }
    if (savedRunsListInvalidatedRef.current) {
      savedRunsListInvalidatedRef.current = false
      setSavedDebugRunsNonce(prev => prev + 1)
    }
    if (!scriptId) {
      setSavedDebugRunsState(prev => (
        prev.scopeKey === savedRunsScopeKey && prev.runs.length === 0 && !prev.loading && !prev.error
          ? prev
          : { scopeKey: savedRunsScopeKey, runs: [], loading: false, error: '' }
      ))
    }
    nativeReplaySessionIdRef.current = null
    nativeReplayRunningRef.current = false
    nativeReplayEvidenceUnavailableRef.current = false
    nativeReplaySessionIdsRef.current.clear()
    nativeReplayEventsRef.current = []
    nativeReplayGroupRef.current = ''
    nativeReplayStartedAtRef.current = ''
    nativeReplayNotFoundCountRef.current = 0
    setNativeReplaySessionId(null)
    setNativeReplayRunning(false)
    setNativeReplayStarting(false)
    setNativeReplayReport(null)
    setNativeReplayUnavailable(false)
    setNativeReplayHarAvailable(false)
  }, [scriptId, projectId, folderId, initialScript, savedRunsScopeKey, setConcurrencyProgress, setNativeReplayStarting])

  useEffect(() => {
    if (!scriptId || workspaceTab !== 'debug' || typeof api?.listScriptDebugRuns !== 'function') {
      return
    }
    const opScope = savedRunsAsyncScopeRef.current
    const listSeq = ++savedRunsListSeqRef.current
    const effectScopeKey = savedRunsScopeKey
    let cancelled = false
    setSavedDebugRunsState(prev => ({
      scopeKey: effectScopeKey,
      runs: prev.scopeKey === effectScopeKey ? prev.runs : [],
      loading: true,
      error: '',
    }))
    Promise.resolve(api.listScriptDebugRuns(scriptId))
      .then(response => {
        if (cancelled || !editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope) return
        if (savedRunsListSeqRef.current !== listSeq) {
          setSavedDebugRunsNonce(prev => prev + 1)
          return
        }
        setSavedDebugRunsState({
          scopeKey: effectScopeKey,
          runs: Array.isArray(response?.runs) ? response.runs : [],
          loading: false,
          error: '',
        })
      })
      .catch((cause: unknown) => {
        if (cancelled || !editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope) return
        if (savedRunsListSeqRef.current !== listSeq) {
          setSavedDebugRunsNonce(prev => prev + 1)
          return
        }
        setSavedDebugRunsState(prev => ({
          scopeKey: effectScopeKey,
          runs: prev.scopeKey === effectScopeKey ? prev.runs : [],
          loading: false,
          error: getErrorMessage(cause, 'Failed to load saved debug runs.'),
        }))
      })
    return () => {
      cancelled = true
      setSavedDebugRunsState(prev => (
        prev.scopeKey === effectScopeKey && prev.loading
          ? { ...prev, loading: false }
          : prev
      ))
    }
  }, [api, folderId, projectId, savedDebugRunsNonce, savedRunsScopeKey, scriptId, workspaceTab])

  const fetchSavedRunById = useCallback(async (runId: string): Promise<ReconstructedSavedDebugRun> => {
    if (!scriptId) throw new Error('Save the script to open saved runs.')
    if (typeof api?.getScriptDebugRun !== 'function' || typeof api?.getScriptDebugRunEvidence !== 'function') {
      throw new Error('Saved debug run loading is unavailable.')
    }
    const [detailResp, evidenceResp] = await Promise.all([
      api.getScriptDebugRun(scriptId, runId),
      api.getScriptDebugRunEvidence(scriptId, runId),
    ])
    return reconstructSavedDebugRun(detailResp.run, evidenceResp)
  }, [api, scriptId])

  const handleOpenSavedRun = useCallback(async (run: ScriptDebugSavedRunHeader) => {
    const opScope = savedRunsAsyncScopeRef.current
    const seq = ++openSavedRunSeqRef.current
    openingSavedRunIdRef.current = run.id
    setOpeningSavedRunId(run.id)
    try {
      const reconstructed = await fetchSavedRunById(run.id)
      if (!editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope || openSavedRunSeqRef.current !== seq) return
      if (reconstructed.mode === 'script_debug') {
        setSavedRunDiffRecords(prev => ({ ...prev, [run.id]: reconstructed.record }))
      }
      const resolvedActionsKey = currentEditableActionsKey ?? (() => {
        const actionsKey = currentCorrelationEditableActionsKey(currentDraftScript, jsonDirty, jsonParseMessage)
        return actionsKey === null
          ? null
          : JSON.stringify({
            project_id: projectId ?? currentDraftScript.project_id ?? null,
            script_id: scriptId ?? currentDraftScript.id ?? null,
            actions_key: actionsKey,
          })
      })()
      const matchesRevision = !scriptEditorDirty && !jsonDirty && !jsonParseMessage && (
        !reconstructed.detail.script_content_revision ||
        !authoringBaseline?.projection.content_revision ||
        reconstructed.detail.script_content_revision === authoringBaseline.projection.content_revision
      )
      setOpenedSavedRun({
        ...reconstructed,
        scopeKey: savedRunsScopeKey,
        openedEditableActionsKey: matchesRevision ? resolvedActionsKey : null,
        openedLayoutKey: matchesRevision && resolvedActionsKey !== null ? stepLayoutKey(currentDraftScript) : null,
      })
      setReplayScreenshotSelection(null)
      setExpandedReplayEvent(reconstructed.report.events.length > 0 ? replayEvidenceIndex(reconstructed.report) : null)
      workspaceTabRef.current = 'debug'
      setWorkspaceTab('debug')
      setSummaryHeadingFocusRequestId(prev => prev + 1)
      openCenterTab('debug-summary')
      setDebugNarrowPane('editor')
    } catch (cause: unknown) {
      if (!editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope || openSavedRunSeqRef.current !== seq) {
        return
      }
      throw new Error(getErrorMessage(cause, 'Failed to open saved debug run.'))
    } finally {
      if (editorMountedRef.current && savedRunsAsyncScopeRef.current === opScope && openSavedRunSeqRef.current === seq) {
        openingSavedRunIdRef.current = null
        setOpeningSavedRunId(prev => (prev === run.id ? null : prev))
      }
    }
  }, [
    authoringBaseline?.projection.content_revision,
    currentDraftScript,
    currentEditableActionsKey,
    fetchSavedRunById,
    jsonDirty,
    jsonParseMessage,
    setReplayScreenshotSelection,
    openCenterTab,
    projectId,
    savedRunsScopeKey,
    scriptEditorDirty,
    scriptId,
    setDebugNarrowPane,
    setExpandedReplayEvent,
  ])

  const handleDeleteSavedRun = useCallback(async (run: ScriptDebugSavedRunHeader) => {
    if (!scriptId || typeof api?.deleteScriptDebugRun !== 'function') return
    if (deletingSavedRunIdsRef.current.has(run.id)) return
    const opScope = savedRunsAsyncScopeRef.current
    const targetScopeKey = savedRunsScopeKey
    deletingSavedRunIdsRef.current.add(run.id)
    if (openingSavedRunIdRef.current === run.id) {
      openSavedRunSeqRef.current += 1
      openingSavedRunIdRef.current = null
      setOpeningSavedRunId(prev => (prev === run.id ? null : prev))
    }
    setDeletingSavedRunIds(prev => {
      if (prev.has(run.id)) return prev
      const next = new Set(prev)
      next.add(run.id)
      return next
    })
    try {
      await api.deleteScriptDebugRun(scriptId, run.id)
      if (!editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope) return
      if (openingSavedRunIdRef.current === run.id) {
        openSavedRunSeqRef.current += 1
        openingSavedRunIdRef.current = null
        setOpeningSavedRunId(prev => (prev === run.id ? null : prev))
      }
      savedRunsListSeqRef.current += 1
      setSavedDebugRunsState(prev => (
        prev.scopeKey === targetScopeKey
          ? { ...prev, runs: prev.runs.filter(item => item.id !== run.id) }
          : prev
      ))
      setSavedRunDiffRecords(prev => {
        if (!(run.id in prev)) return prev
        const next = { ...prev }
        delete next[run.id]
        return next
      })
      if (openedSavedRunRef.current?.detail.id === run.id) {
        setReplayScreenshotSelection(null)
      }
      setOpenedSavedRun(prev => (prev?.detail.id === run.id ? null : prev))
      if (run.source_session_id) {
        setSavedBySessionId(prev => {
          if (!(run.source_session_id in prev)) return prev
          const next = { ...prev }
          delete next[run.source_session_id]
          return next
        })
      }
    } catch (cause: unknown) {
      if (!editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope) {
        return
      }
      throw cause
    } finally {
      if (savedRunsAsyncScopeRef.current === opScope) {
        deletingSavedRunIdsRef.current.delete(run.id)
        if (editorMountedRef.current) {
          setDeletingSavedRunIds(prev => {
            if (!prev.has(run.id)) return prev
            const next = new Set(prev)
            next.delete(run.id)
            return next
          })
        }
      }
    }
  }, [api, savedRunsScopeKey, scriptId, setReplayScreenshotSelection])

  const handleExportSavedRun = useCallback(async (run: ScriptDebugSavedRunHeader, format: 'json' | 'csv') => {
    if (!scriptId || typeof api?.exportScriptDebugRun !== 'function') {
      throw new Error('Exporting saved debug runs is unavailable.')
    }
    const key = `${run.id}:${format}`
    if (exportingSavedRunKeysRef.current.has(key)) return
    const opScope = savedRunsAsyncScopeRef.current
    exportingSavedRunKeysRef.current.add(key)
    setExportingSavedRunKeys(prev => {
      if (prev.has(key)) return prev
      const next = new Set(prev)
      next.add(key)
      return next
    })
    try {
      const { blob, filename } = await api.exportScriptDebugRun(scriptId, run.id, format)
      if (!editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope) return
      const outcome = await downloadBlob(blob, filename)
      if (!editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope) return
      setError('')
      if (outcome === 'cancelled') {
        setSuccess('Export cancelled.')
        return
      }
      setSuccess(`Exported ${run.name} (${format.toUpperCase()}).`)
    } catch (cause: unknown) {
      if (!editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope) {
        return
      }
      throw cause
    } finally {
      if (savedRunsAsyncScopeRef.current === opScope) {
        exportingSavedRunKeysRef.current.delete(key)
        if (editorMountedRef.current) {
          setExportingSavedRunKeys(prev => {
            if (!prev.has(key)) return prev
            const next = new Set(prev)
            next.delete(key)
            return next
          })
        }
      }
    }
  }, [api, scriptId, setError, setSuccess])

  const handleLoadSavedRunForDiff = useCallback(async (runId: string) => {
    const opScope = savedRunsAsyncScopeRef.current
    setLoadingSavedRunDiffId(runId)
    setSavedRunDiffError('')
    try {
      const reconstructed = await fetchSavedRunById(runId)
      if (!editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope) return
      if (reconstructed.mode !== 'script_debug') {
        throw new Error('Run diff comparison supports single-user saved debug runs only.')
      }
      setSavedRunDiffRecords(prev => ({ ...prev, [runId]: reconstructed.record }))
    } catch (cause: unknown) {
      if (editorMountedRef.current && savedRunsAsyncScopeRef.current === opScope) {
        setSavedRunDiffError(getErrorMessage(cause, 'Failed to load saved run for comparison.'))
      }
    } finally {
      if (editorMountedRef.current && savedRunsAsyncScopeRef.current === opScope) {
        setLoadingSavedRunDiffId(prev => (prev === runId ? null : prev))
      }
    }
  }, [fetchSavedRunById])

  const buildConcurrencyRequestBody = useCallback((
    currentScript: ScriptDefinition,
    concurrency: ScriptDebugConcurrencyOptions,
    replaySessionId?: string,
    unsavedEdits?: boolean,
  ) => {
    const rawPayload = {
      group_name: replayOptions.groupName.trim() || `${currentScript.name || 'script'}-debug`,
      ...(projectId ? { project_id: projectId } : {}),
      ...(replaySessionId ? { replay_session_id: replaySessionId } : {}),
      script: projectId ? { ...currentScript, project_id: projectId } : currentScript,
      runtime_profile: {
        capture_mode: replayOptions.capture || 'diagnostic',
        network_trace: replayOptions.networkTrace !== false,
        har_options: {
          bodies: replayOptions.harBodies || 'none',
          redirects: replayOptions.harRedirects ?? true,
          timings: replayOptions.harTimings ?? true,
          max_body_bytes: replayOptions.harMaxBodyBytes || 65536,
          max_total_body_bytes: replayOptions.harMaxTotalBodyBytes || 4194304,
        },
      },
      log_level: replayOptions.logLevel,
      ...(replayOptions.runId.trim() ? { run_id: replayOptions.runId.trim() } : {}),
      ...(replayOptions.afterFailure !== 'test-run' ? { continue_on_error: replayOptions.afterFailure === 'continue' } : {}),
      concurrency,
    }
    if (scriptId) {
      return {
        stored: storedSessionRequestBody(rawPayload, {
          script: currentScript,
          unsavedEdits: unsavedEdits ?? isLiveScriptEditorDirty(currentScript),
          baselineRevision: authoringBaseline?.projection.content_revision,
          capture: 'script',
          networkTrace: replayOptions.networkTrace !== false,
          overrides: replayOptions.runtimeOverrides,
          multiVUser: true,
        }),
      }
    }
    return {
      draft: draftSessionRequestBody(rawPayload, replayOptions.runtimeOverrides, true),
    }
  }, [authoringBaseline?.projection.content_revision, isLiveScriptEditorDirty, projectId, replayOptions, scriptId])

  const handleReplay = useCallback(async (options?: { startPaused?: boolean; runTo?: ScriptDebugBreakpoint; afterSave?: boolean; ignoreBreakpoints?: boolean; iterations?: number; concurrency?: ScriptDebugConcurrencyOptions }) => {
    const replayResourceScope = editorResourceScopeRef.current
    if (replayStartInFlightRef.current === replayResourceScope || nativeReplayRunningRef.current) return
    openSavedRunSeqRef.current += 1
    openingSavedRunIdRef.current = null
    setOpeningSavedRunId(null)
    const replayResourceIsCurrent = () => (
      editorMountedRef.current
      && editorResourceScopeRef.current === replayResourceScope
    )
    // Every way to start follows the gate the Debug button shows: a start the
    // server would refuse opens the next blocker instead, a draft whose saved
    // copy is gated is saved first, and a start waiting on secret status
    // or on a save the editor cannot make does nothing yet. None of them is
    // an error to report.
    const gate = readReplayStartGateRef.current()
    if (gate.kind === 'blocked') {
      replayStartGateRef.current = gate
      goToReplayBlockerRef.current()
      return
    }
    if (gate.kind === 'save-first' && !options?.afterSave) {
      void saveAndReplayRef.current(options)
      return
    }
    if (gate.kind === 'waiting') {
      if (gate.cause === 'json') {
        const parsed = parseScriptJsonDraft(currentAuthoringSourceRef.current.jsonText)
        setError(parsed.ok ? gate.reason : parsed.message)
        setDebuggerBottomTab('problems')
      } else if (gate.cause === 'incomplete' || gate.cause === 'options') {
        setError(gate.reason)
      }
      return
    }
    replayStartInFlightRef.current = replayResourceScope
    nativeReplaySessionIdRef.current = null
    nativeReplayRunningRef.current = false
    nativeReplayEvidenceUnavailableRef.current = false
    nativeReplayEventsRef.current = []
    nativeReplayNotFoundCountRef.current = 0
    setNativeReplaySessionId(null)
    setNativeReplayRunning(false)
    setNativeReplayStarting(false)
    setNativeReplayReport(null)
    setNativeReplayUnavailable(false)
    setNativeReplayHarAvailable(false)
    setOpenedSavedRun(null)
    setError('')
    setSuccess('')
    setWarnings([])
    setReplayStartRefusal(null)
    openReplayDebugger()
    setReplaying(true)
    setReplayStartPending(true)
    let debugSessionStarted = false
    let startRequestDispatched = false
    let requestedReplaySessionId = ''
    let startRuntimeRequest: DebugRuntimeRequest | undefined
    let startedDraft: { script: ScriptDefinition; fingerprint: string } | null = null
    let startedDraftUnsaved = scriptEditorDirty
    let startedVariablesKey = replayVariablesKey(undefined)
    try {
      const wasDirtyBeforeReplayResolve = isLiveScriptEditorDirty()
      const unflushedDraftAtReplay = currentAuthoringSourceRef.current.script
      const replayDraft = resolveDraft()
      startedDraft = replayDraft
      const currentScript = replayDraft.script
      const liveUnsavedReplayEdits = wasDirtyBeforeReplayResolve || isLiveScriptEditorDirty(currentScript)
      startedDraftUnsaved = liveUnsavedReplayEdits
      setReplayEditableActionsKey(scopedEditableActionsEvidenceKey(currentScript, projectId, scriptId))
      setReplayLayoutKey(stepLayoutKey(currentScript))
      setReplayDocumentFingerprint(replayDraft.fingerprint)
      const concurrency = options?.concurrency
      const variables = concurrency ? {} : parseReplayVariablesText(replayOptions.variablesText)
      startedVariablesKey = replayVariablesKey(variables)
      setReplayRunVariablesKey(startedVariablesKey)
      const liveTableSeeds = parseLiveTableSandboxSeeds(replayOptions.liveTableSeedsText)
      // Stop here, in the field's own words, rather than send a run identity the controller refuses.
      const runIdProblem = debugRunIdError(replayOptions.runId)
      if (runIdProblem) throw new Error(runIdProblem)
      const replaySessionId = createReplaySessionId()
      requestedReplaySessionId = replaySessionId
      debugMutationSequenceRef.current += 1
      publishRuntimeAdmission(beginDebugRuntime(runtimeAdmissionRef.current, replaySessionId))
      setRuntimeInspectionMode('current')
      setRuntimeFrameSourcePath(null)
      startRuntimeRequest = runtimeRequest()
      replayStartAttemptRef.current = {
        sessionId: replaySessionId,
        terminalObserved: false,
        awaitingReconciliation: false,
        notFoundCount: 0,
      }
      activeConcurrencyModeRef.current = Boolean(concurrency)
      concurrencyCursorRef.current = { sessionId: replaySessionId, eventsAfter: -1, logsAfter: -1 }
      concurrencyEvidenceRef.current = { sessionId: replaySessionId, events: [], logs: [] }
      setConcurrencyProgress(null)
      const startPaused = concurrency ? false : (options?.startPaused ?? replayOptions.startPaused)
      const activeBreakpoints = concurrency || options?.ignoreBreakpoints ? [] : debugBreakpointsRef.current.filter(bp => !bp.once)
      const requestedIterations = concurrency
        ? (concurrency.stop.mode === 'iterations' ? (concurrency.stop.iterations_per_vuser ?? 1) : undefined)
        : (options?.iterations && options.iterations > 1 ? Math.min(100, Math.max(1, Math.trunc(options.iterations))) : undefined)
      const baseReplayPayload = concurrency
        ? null
        : buildReplayStartPayload(captureScript(currentScript, replayOptions.capture, replayOptions.networkTrace !== false), {
            projectId,
            groupName: replayOptions.groupName,
            replaySessionId,
            variables,
            ignoreThinkTime: replayOptions.ignoreThinkTime,
            startPaused,
          })
      const singleUserPayload = baseReplayPayload ? {
        ...baseReplayPayload,
        live_table_seeds: liveTableSeeds.length ? liveTableSeeds : undefined,
        runtime_profile: { capture_mode: replayOptions.capture || 'diagnostic', network_trace: replayOptions.networkTrace !== false, har_options: { bodies: replayOptions.harBodies || 'none', redirects: replayOptions.harRedirects ?? true, timings: replayOptions.harTimings ?? true, max_body_bytes: replayOptions.harMaxBodyBytes || 65536, max_total_body_bytes: replayOptions.harMaxTotalBodyBytes || 4194304 } },
        browser: currentScript.protocol === 'browser'
          ? { ...(baseReplayPayload.browser || {}), capture_screenshots: replayOptions.capture === 'script' ? baseReplayPayload.browser?.capture_screenshots : replayOptions.capture === 'errors' ? 'on_error' : 'per_action' }
          : baseReplayPayload.browser,
        group_name: replayOptions.groupName.trim() || `${currentScript.name || 'script'}-debug`,
        start_paused: startPaused,
        ...(requestedIterations ? { iterations: requestedIterations } : {}),
        breakpoints: options?.runTo ? [{ ...options.runTo, once: true }, ...activeBreakpoints] : activeBreakpoints,
        break_on_failure: replayOptions.breakOnFailure,
        log_level: replayOptions.logLevel,
        ...(replayOptions.runId.trim() ? { run_id: replayOptions.runId.trim() } : {}),
        // Unset does what a test run would; only an explicit choice is sent.
        ...(replayOptions.afterFailure !== 'test-run' ? { continue_on_error: replayOptions.afterFailure === 'continue' } : {}),
      } : null
      const concurrencyBodies = concurrency ? buildConcurrencyRequestBody(currentScript, concurrency, replaySessionId, liveUnsavedReplayEdits) : null
      const replayGroup = replayOptions.groupName.trim() || `${currentScript.name || 'script'}-debug`
      currentRunRef.current = {
        id: replaySessionId,
        scriptName: currentScript.name,
        transactions: captureDebugTransactionDefinitions(currentScript),
        options: structuredClone({
          ...replayOptions,
          startPaused,
          ...(concurrency ? { ignoreThinkTime: concurrency.think_time === 'ignore' } : {}),
          liveTableSeedsText: undefined,
        }),
        breakpoints: structuredClone(activeBreakpoints),
        iterations: requestedIterations ?? 1,
        ...(concurrency ? { concurrency: structuredClone(concurrency) } : {}),
        contentFingerprint: replayDraft.fingerprint,
        target: debugRunTarget(replayOptions.runtimeOverrides, currentScript.config),
        draft: liveUnsavedReplayEdits,
        dataSourceCount: currentScript.data_sources?.length || 0,
        failurePolicy: debugContinuesAfterFailure(replayOptions, currentScript) ? 'Continue on error' : 'Stop on error',
        inputs: (currentScript.parameters || []).map(p => ({ name: p.name, source: debugParameterInputSource(p), selection: p.selection || 'sequential', update: p.update, startRow: p.start_row, seed: p.seed ?? undefined })),
      }
      nativeReplaySessionIdRef.current = null
      nativeReplayRunningRef.current = false
      nativeReplayEvidenceUnavailableRef.current = false
      setNativeReplaySessionId(null)
      setNativeReplayRunning(false)
      setNativeReplayReport(null)
      setNativeReplayUnavailable(false)
      setNativeReplayHarAvailable(false)
      setUnavailableRuntimeSessionId(null)
      setActiveReplaySessionId(replaySessionId)
      void loadDebugCompletionSummary().catch(() => {})
      if (concurrency) void loadDebugConcurrencySummary().catch(() => {})
      setBrowserReplaySession(null)
      setReplaySeedVariables(variables || {})
      setReplayActivity([{
        id: 'queued',
        kind: 'start',
        title: 'Replay requested',
        detail: replayGroup,
        timestamp: new Date().toISOString(),
      }])
      setExpandedReplayBrowserArtifacts({})
      setReplayScreenshotSelection(null)
      setReplayReport({
        replay_session_id: replaySessionId,
        group: replayGroup,
        protocol: currentScript.protocol,
        started_at: new Date().toISOString(),
        completed_at: '',
        success: true,
        events: [],
        final_variables: variables,
      })
      setExpandedReplayEvent(null)

      // Replay uses the parsed current JSON draft. Apply that same snapshot to
      // the structured editor before dispatch so an accepted request with a
      // lost/408 response can still reconcile against the exact document that
      // actually ran.
      if (latestJsonDirtyRef.current) commitResolvedJsonDraftRef.current(currentScript, unflushedDraftAtReplay)
      startRequestDispatched = true
      // An unmodified stored script is sent as its id plus runtime_overrides, never its body.
      const res = concurrencyBodies
        ? (scriptId
          ? await api.startScriptDebugSession(scriptId, concurrencyBodies.stored as Parameters<typeof api.startScriptDebugSession>[1])
          : await api.startDraftScriptDebugSession(concurrencyBodies.draft as Parameters<typeof api.startDraftScriptDebugSession>[0]))
        : (scriptId
          ? await api.startScriptDebugSession(scriptId, storedSessionRequestBody(singleUserPayload!, { script: currentScript, unsavedEdits: liveUnsavedReplayEdits, baselineRevision: authoringBaseline?.projection.content_revision, capture: replayOptions.capture, networkTrace: replayOptions.networkTrace !== false, overrides: replayOptions.runtimeOverrides }))
          : await api.startDraftScriptDebugSession(draftSessionRequestBody(singleUserPayload!, replayOptions.runtimeOverrides)))
      if (!replayResourceIsCurrent()) return
      if (!res.session || !admitRuntimeSession(res.session, 'start', startRuntimeRequest)) {
        // Keep the generated public ID reachable while a bounded trusted GET
        // reconciles a malformed or overtaken start response.
        const attempt = replayStartAttemptRef.current
        if (attempt?.sessionId === replaySessionId && !attempt.terminalObserved) {
          attempt.awaitingReconciliation = true
          setActiveReplaySessionId(replaySessionId)
        }
        debugSessionStarted = true
        return
      }
      const replayWarnings = normalizeWarnings(res.warnings)
      setValidationReplayPreflight(res.preflight || res.session?.preflight || null)
      setValidationPreflightFromRun(true)
      const responseSessionFinalized = isFinalizedDebugSession(res.session, res.session?.report)
      if (res.session) {
        setBrowserReplaySession(prev => {
          // A short replay can publish its terminal WebSocket message before
          // the start request resolves. Do not let that older start snapshot
          // move the authoritative terminal session back to "running".
          const previousTerminal = Boolean(prev && ['completed', 'failed', 'stopped'].includes(prev.status))
          return prev?.id === res.session!.id && previousTerminal && !responseSessionFinalized
            ? prev
            : res.session!
        })
        if (res.session.report) {
          setReplayReport(prev => prev?.completed_at && !res.session!.report!.completed_at
            ? prev
            : res.session!.report!)
          if (responseSessionFinalized) {
            if (followExecutionRef.current) setExpandedReplayEvent(replayEvidenceIndex(res.session.report))
          }
        }
        if (res.session.status === 'paused') {
          setReplayActivity(prev => upsertReplayActivity(prev, {
            id: 'paused',
            kind: 'event',
            title: 'Debugger paused',
            detail: res.session.current_action
              ? `${formatDebugPhaseLabel(res.session.current_action.phase)} ${res.session.current_action.action_index + 1}: ${res.session.current_action.action_name || 'next action'}${formatDebugLeafSuffix(res.session.current_action)}`
              : res.session.group || 'script debug',
            timestamp: new Date().toISOString(),
          }))
        }
      }
      const responseSessionId = res.debug_session_id || res.replay_session_id || res.session?.id || replaySessionId
      if (responseSessionFinalized && replayStartAttemptRef.current?.sessionId === replaySessionId) {
        replayStartAttemptRef.current.terminalObserved = true
      }
      setActiveReplaySessionId(previous => responseSessionFinalized || previous === null ? null : responseSessionId)
      if (responseSessionFinalized && res.session) {
        // The start response can itself contain the final result of a fast run.
        // Publish its completion before retiring the session: neither polling
        // nor a later WebSocket event is guaranteed to run after this point.
        const session = res.session
        if (isConcurrencySession(session, concurrency)) {
          activeConcurrencyModeRef.current = false
          setConcurrencyProgress(null)
        }
        const completedAt = session.report?.completed_at || session.completed_at || ''
        setReplayReport(prev => prev ? {
          ...prev,
          completed_at: completedAt,
          success: session.report?.success ?? session.status === 'completed',
          error: session.report?.error || session.error || prev.error,
        } : prev)
        setReplayActivity(prev => upsertReplayActivity(prev, {
          id: 'complete',
          kind: session.status === 'failed' ? 'error' : 'complete',
          title: session.status === 'completed' ? 'Debugger completed successfully'
            : session.status === 'stopped' ? 'Debugger stopped' : 'Debugger completed with failures',
          detail: session.report?.error || session.error,
          timestamp: completedAt,
          success: session.status === 'completed' ? true : session.status === 'failed' ? false : undefined,
        }))
        setReplaying(false)
      }
      setWarnings(replayWarnings)
      setSuccess('')
      debugSessionStarted = true
    } catch (e: unknown) {
      if (!replayResourceIsCurrent()) return
      // The start request and WebSocket are independent transports. A short
      // run can publish its authoritative terminal event before an ambiguous
      // HTTP/network failure arrives. In that case the live result wins; do
      // not erase it with stale request-failure cleanup.
      if (
        requestedReplaySessionId &&
        replayStartAttemptRef.current?.sessionId === requestedReplaySessionId &&
        replayStartAttemptRef.current.terminalObserved
      ) {
        debugSessionStarted = true
        return
      }
      const issues = getErrorIssues(e).join(' | ')
      const replayWarnings = normalizeWarnings(getErrorWarnings(e))
      const message = getErrorMessage(e, 'Replay failed')
      let refusedDetail = ''
      const currentAttempt = replayStartAttemptRef.current
      if (
        startRequestDispatched &&
        requestedReplaySessionId &&
        currentAttempt?.sessionId === requestedReplaySessionId &&
        !isDefiniteReplayStartRejection(e)
      ) {
        // A transport error or 5xx response cannot prove that the controller
        // rejected the request. Keep the client-generated session id active so
        // polling and later WebSocket events can reconcile an accepted run.
        currentAttempt.awaitingReconciliation = true
        setWarnings(replayWarnings)
        setReplayActivity(prev => upsertReplayActivity(prev, {
          id: 'start-reconcile',
          kind: 'event',
          title: 'Confirming replay start',
          detail: 'The start response was interrupted; checking the generated session ID with the controller.',
          timestamp: new Date().toISOString(),
        }))
        debugSessionStarted = true
        return
      }
      setWarnings(replayWarnings)
      // A start refused for the script's readiness is readiness, not an
      // error: its problems are the ones the editor already lists (and the
      // refusal's preflight now stands in for this draft's), so it adds no
      // row of its own and the counts stay one story.
      const refusal = startRequestDispatched && startedDraft ? parseReplayStartRefusal(e) : null
      if (refusal && startedDraft) {
        const refusedFacts = refusal.preflight || { issues: refusal.gateIssues }
        // The refused draft words a missing secret only its in-use proxy
        // credential references as the proxy's blocker (bind it, or change
        // the proxy), as the editor's own list does.
        const refusedScript = startedDraft.script
        const refusedBlockers = replayReadinessIssues(refusedFacts, [], new Map(), refusedScript).filter(issue => issue.severity === 'blocker')
        refusedDetail = refusedBlockers.length
          ? replayRefusalSummary(refusedBlockers, issue => issue.location ? actionBreadcrumb(refusedScript, issue.location) : undefined)
          : `Debug did not start: ${refusal.message || message}`
        setReplayStartRefusal({
          fingerprint: startedDraft.fingerprint,
          variablesKey: startedVariablesKey,
          editorClean: !startedDraftUnsaved,
          baselineRevision: authoringBaseline?.projection.content_revision ?? null,
          blockersAtRefusal: refusedBlockers.length,
          refusedSummary: refusedDetail,
          editorBlockerIds: null,
          refusal,
        })
      } else {
        setError(issues || message)
      }
      if (message.includes('Script JSON is invalid')) {
        setDebuggerBottomTab('problems')
      }
      invalidateRuntimeAuthority('Current state unavailable: debug start was rejected.')
      setReplayReport(null)
      setReplayEditableActionsKey(null)
      setReplayLayoutKey(null)
      setReplayDocumentFingerprint(null)
      setActiveReplaySessionId(null)
      setBrowserReplaySession(null)
      setExpandedReplayBrowserArtifacts({})
      setReplayScreenshotSelection(null)
      setReplaySeedVariables({})
      if (replayStartAttemptRef.current?.sessionId === requestedReplaySessionId) {
        replayStartAttemptRef.current = null
      }
      setReplayActivity(prev => upsertReplayActivity(prev, {
        id: 'error',
        kind: 'error',
        title: refusedDetail ? 'Debug did not start' : 'Replay failed before completion',
        detail: refusedDetail || issues || message,
        timestamp: new Date().toISOString(),
        success: false,
      }))
    } finally {
      if (replayStartInFlightRef.current === replayResourceScope) {
        replayStartInFlightRef.current = null
      }
      if (replayResourceIsCurrent()) {
        setReplayStartPending(false)
        if (!debugSessionStarted) {
          activeConcurrencyModeRef.current = false
          setConcurrencyProgress(null)
          setReplaying(false)
        }
      }
    }
  }, [api, admitRuntimeSession, authoringBaseline, buildConcurrencyRequestBody, debugBreakpointsRef, invalidateRuntimeAuthority, isLiveScriptEditorDirty, publishRuntimeAdmission, runtimeRequest, openReplayDebugger, projectId, replayOptions, scriptEditorDirty, resolveDraft, scriptId, setActiveReplaySessionId, setBrowserReplaySession, setConcurrencyProgress, setDebuggerBottomTab, setError, setExpandedReplayBrowserArtifacts, setExpandedReplayEvent, setNativeReplayStarting, setReplayActivity, setReplayReport, setReplayScreenshotSelection, setReplaySeedVariables, setReplaying, setSuccess, setWarnings])

  // "Save and debug": the server judges the saved script before the draft,
  // so a draft whose saved copy still has gates is saved first. The run
  // starts once the save has rendered, so it reads the gate the new baseline
  // gives, and it is dispatched even if that copy is still gated: the server's
  // answer then lists what remains. It runs only the script it saved: a save
  // that finishes after the editor moved to another script (superseded, or
  // awaited by the leave prompt) starts nothing, and nor does a draft queued
  // for approval, which keeps its notice. The page's echo of the save
  // is the same script, so it is compared by ID, not by the props object.
  const saveAndReplay = async (options?: { startPaused?: boolean; runTo?: ScriptDebugBreakpoint; ignoreBreakpoints?: boolean; iterations?: number; concurrency?: ScriptDebugConcurrencyOptions }) => {
    const { scriptId: savedId, projectId: savedProjectId } = editorResourceScopeRef.current
    // The run starts in this editor, so the page hosting it keeps it open.
    const saved = await handleSaveRef.current({ keepAuthoringOpen: true, libraryCopy: true }).catch(() => false)
    const current = editorResourceScopeRef.current
    if (saved && editorMountedRef.current && current.scriptId === savedId && current.projectId === savedProjectId) {
      setReplayAfterSave({ options: options || {}, scriptId: savedId, projectId: savedProjectId })
    }
  }
  saveAndReplayRef.current = saveAndReplay

  const handlePreflightConcurrency = useCallback(async (concurrency: ScriptDebugConcurrencyOptions) => {
    const wasDirtyBeforePreflight = isLiveScriptEditorDirty()
    const currentScript = resolveDraft().script
    const bodies = buildConcurrencyRequestBody(currentScript, concurrency, undefined, wasDirtyBeforePreflight || isLiveScriptEditorDirty(currentScript))
    return scriptId
      ? await api.preflightScriptDebugConcurrency(scriptId, bodies.stored as Parameters<typeof api.preflightScriptDebugConcurrency>[1])
      : await api.preflightDraftScriptDebugConcurrency(bodies.draft as Parameters<typeof api.preflightDraftScriptDebugConcurrency>[0])
  }, [api, buildConcurrencyRequestBody, isLiveScriptEditorDirty, resolveDraft, scriptId])

  const handleStartConcurrency = useCallback(async (concurrency: ScriptDebugConcurrencyOptions) => {
    await handleReplay({ concurrency })
  }, [handleReplay])

  useEffect(() => {
    if (replayReport?.completed_at) {
      setSuccess(previous => /^(Starting|Stopping|Resuming|Pausing|Stop requested|Debugger started|Browser replay started)/.test(previous) ? '' : previous)
    }
  }, [replayReport?.completed_at, success, setSuccess])

  const performDebugMutation = useCallback(async (operation: () => Promise<{ session?: ScriptDebugSession } | void>) => {
    const scope = editorResourceScopeRef.current
    const sequence = ++debugMutationSequenceRef.current
    const { sessionId, incarnation, revision } = runtimeAdmissionRef.current
    const command: DebugRuntimeCommand = { sessionId, incarnation, revision }
    invalidateRuntimeAuthority('Current state unavailable: waiting for the debugger control response.')
    const request = runtimeRequest()
    try {
      const response = await operation()
      if (!editorMountedRef.current || editorResourceScopeRef.current !== scope) return null
      if (!response?.session && (!runtimeRequestIsCurrent(runtimeAdmissionRef.current, request) || debugMutationSequenceRef.current !== sequence)) return null
      if (!response?.session) { invalidateRuntimeAuthority('Current state unavailable: the debugger control response was incomplete.'); return null }
      // Admission still guards every state consumer, including a same-run privacy
      // failure carried by a delayed response. A command acknowledgement never
      // publishes rejected runtime detail or overwrites newer breakpoint state.
      const admitted = admitRuntimeSession(response.session, 'mutation', request)
      if (admitted) {
        setBrowserReplaySession(response.session)
        if (activeConcurrencyModeRef.current || isConcurrencySession(response.session, currentRunRef.current?.concurrency)) {
          setConcurrencyProgress(
            isFinalizedDebugSession(response.session, response.session.report)
              ? null
              : (response.session.concurrency?.progress ?? null),
          )
        }
      }
      if (debugMutationSequenceRef.current !== sequence || !runtimeCommandIsAcknowledged(runtimeAdmissionRef.current, command, response.session)) return null
      return { session: admitted ? response.session : null }
    } catch (cause) {
      if (!editorMountedRef.current || editorResourceScopeRef.current !== scope || debugMutationSequenceRef.current !== sequence || !runtimeRequestIsCurrent(runtimeAdmissionRef.current, request)) return null
      throw cause
    }
  }, [admitRuntimeSession, invalidateRuntimeAuthority, runtimeRequest, setBrowserReplaySession, setConcurrencyProgress])

  const canStopActiveReplay = Boolean((replaying && activeReplaySessionId) || (nativeReplayRunning && nativeReplaySessionId))
  const nativeReplayStopInFlightRef = useRef<string | null>(null)

  const handleStopReplay = useCallback(async () => {
    const rt = readLiveReplayShortcutRuntime()
    if (rt.run && rt.id && !rt.done) {
      const sid = rt.id
      setSuccess('Stopping debugger…')
      try {
        await performDebugMutation(() => api.stopScriptDebugSession(sid))
        setError('')
      } catch (e: unknown) {
        if (!handleSessionHostLostError(e)) {
          setError(getErrorMessage(e, 'Failed to stop debugger'))
        }
      }
      return
    }
    const nativeSessionId = nativeReplayRunningRef.current ? nativeReplaySessionIdRef.current : null
    if (!nativeSessionId || nativeReplayStopInFlightRef.current === nativeSessionId) return
    nativeReplayStopInFlightRef.current = nativeSessionId
    const scope = editorResourceScopeRef.current
    setSuccess('Stopping debugger…')
    try {
      const response = await api.stopBrowserReplaySession(encodeURIComponent(nativeSessionId))
      if (!editorMountedRef.current || editorResourceScopeRef.current !== scope) return
      setError('')
      const session = response?.session
      if (
        session
        && session.id === nativeSessionId
        && nativeReplayRunningRef.current
        && nativeReplaySessionIdRef.current === nativeSessionId
      ) {
        const stopEvidenceUnavailable = runtimeEvidenceUnavailable(session, session.report)
        if (stopEvidenceUnavailable) {
          nativeReplayEvidenceUnavailableRef.current = true
          setUnavailableRuntimeSessionId(nativeSessionId)
        }
        const sessionReport = session.report && Array.isArray(session.report.events) ? session.report : null
        const terminalPhase: 'completed' | 'failed' | 'stopped' | null = session.status === 'completed'
          ? 'completed'
          : session.status === 'failed'
            ? 'failed'
            : session.status === 'stopped'
              ? 'stopped'
              : null
        const finalized = Boolean(session.completed_at) || sessionReport !== null
        if (terminalPhase && finalized) {
          const mergedEvents = adoptNativeReplayEvents(
            sessionReport ? sessionReport.events : session.events,
            Boolean(sessionReport || session.events?.length),
          )
          finalizeNativeReplay(nativeSessionId, {
            phase: terminalPhase,
            report: sessionReport,
            events: mergedEvents,
            sessionError: replaySessionFailureMessage(session, mergedEvents),
            runtimeEvidenceUnavailable: stopEvidenceUnavailable,
          })
        }
      }
    } catch (e: unknown) {
      if (!editorMountedRef.current || editorResourceScopeRef.current !== scope) return
      if (isSessionHostLostError(e)) {
        finalizeNativeReplay(nativeSessionId, {
          phase: 'failed',
          report: null,
          events: nativeReplayEventsRef.current.filter(Boolean),
          unavailable: true,
          sessionError: formatSessionHostLostMessage(e, 'browser_replay'),
        })
        return
      }
      setError(getErrorMessage(e, 'Failed to stop debugger'))
    } finally {
      if (nativeReplayStopInFlightRef.current === nativeSessionId) {
        nativeReplayStopInFlightRef.current = null
      }
    }
  }, [adoptNativeReplayEvents, api, finalizeNativeReplay, handleSessionHostLostError, performDebugMutation, readLiveReplayShortcutRuntime, setError, setSuccess])

  const handlePauseResumeReplay = useCallback(async () => {
    const rt = readLiveReplayShortcutRuntime()
    if (!rt.run || !rt.id || !rt.session || rt.done || rt.multi) return
    const sid = rt.id
    try {
      await performDebugMutation(() => rt.paused
        ? api.resumeScriptDebugSession(sid)
        : api.pauseScriptDebugSession(sid))
      setError('')
      setSuccess('')
    } catch (e: unknown) {
      if (!handleSessionHostLostError(e)) {
        setError(getErrorMessage(e, 'Failed to update debugger state'))
      }
    }
  }, [api, handleSessionHostLostError, performDebugMutation, readLiveReplayShortcutRuntime, setError, setSuccess])

  const handleStepReplay = useCallback(async (mode: ScriptDebugStepMode = 'into') => {
    const rt = readLiveReplayShortcutRuntime()
    if (rt.multi) return
    if (!rt.id && (rt.nativeBusy || replayStartInFlightRef.current === editorResourceScopeRef.current)) return
    if (!rt.id || !rt.session) {
      if (rt.run || readReplayStartGateRef.current().kind !== 'ready') return
      openReplayDebugger(false)
      await handleReplay({ startPaused: true })
      return
    }
    if (!rt.run || !rt.paused) return
    const sid = rt.id
    openReplayDebugger(false)
    try {
      await performDebugMutation(() => api.stepScriptDebugSession(sid, mode))
      setError('')
      setSuccess('')
    } catch (e: unknown) {
      if (!handleSessionHostLostError(e)) {
        setError(getErrorMessage(e, 'Failed to step debugger'))
      }
    }
  }, [api, handleReplay, handleSessionHostLostError, openReplayDebugger, performDebugMutation, readLiveReplayShortcutRuntime, setError, setSuccess])

  const clearDebugBreakpoints = async () => {
    setDebugBreakpoints([])
    const rt = readLiveReplayShortcutRuntime()
    if (!rt.run || !rt.id || !rt.session || rt.done) return
    const sid = rt.id
    try {
      await performDebugMutation(() => api.updateScriptDebugBreakpoints(sid, []))
      setError('')
    } catch (e: unknown) {
      setError(getErrorMessage(e, 'Failed to clear debugger breakpoints'))
    }
  }

  const setBreakOnFailure = useCallback(async (enabled: boolean) => {
    setReplayOptions(prev => ({ ...prev, breakOnFailure: enabled }))
    const rt = readLiveReplayShortcutRuntime()
    if (!rt.run || !rt.id || !rt.session || rt.done) return
    const sid = rt.id
    try {
      await performDebugMutation(() => api.updateScriptDebugOptions(sid, { break_on_failure: enabled }))
      setError('')
    } catch (e: unknown) {
      setError(getErrorMessage(e, 'Failed to update break-on-failure'))
    }
  }, [api, performDebugMutation, readLiveReplayShortcutRuntime, setError, setReplayOptions])

  const breakpointEntryKey = useCallback((bp: ScriptDebugBreakpoint) =>
    bp.step_path && bp.step_path.length > 0
      ? debugStepPathKey(bp.phase, bp.action_index, bp.step_path)
      : debugBreakpointKey(bp.phase, bp.action_index, bp.request_index), [])
  const debugBreakpointKeys = useMemo(() => new Set(debugBreakpoints.map(breakpointEntryKey)), [debugBreakpoints, breakpointEntryKey])
  // The outline flags a step, and the transaction around it, for a breakpoint
  // anywhere in it: on the step, or on a request or step inside its block.
  const outlineBreakpointKeys = useMemo(() => new Set([...debugBreakpointKeys, ...debugBreakpoints.map(bp => debugSequenceKey(bp.phase, bp.action_index))]), [debugBreakpointKeys, debugBreakpoints])

  // pushDebugBreakpoints commits a new breakpoint set to state and, when a
  // session is live, PATCHes it so changes apply mid-run.
  const pushDebugBreakpoints = useCallback(async (next: ScriptDebugBreakpoint[]) => {
    const rt = readLiveReplayShortcutRuntime()
    if (rt.multi) return
    if (!rt.run || !rt.id || !rt.session || rt.done) {
      setDebugBreakpoints(next)
      return
    }
    const sid = rt.id
    try {
      const acknowledgement = await performDebugMutation(() => api.updateScriptDebugBreakpoints(sid, next))
      if (acknowledgement?.session) setDebugBreakpoints(acknowledgement.session.breakpoints || next)
      setError('')
    } catch (e: unknown) {
      setError(getErrorMessage(e, 'Failed to update debugger breakpoints'))
    }
  }, [api, performDebugMutation, readLiveReplayShortcutRuntime, setDebugBreakpoints, setError])

  const toggleDebugBreakpoint = useCallback(async (phase: string, actionIndex: number, requestIndex?: number) => {
    if (readLiveReplayShortcutRuntime().multi) return
    const normalizedPhase = normalizeDebugPhase(phase)
    const normalized: ScriptDebugBreakpoint = requestIndex == null
      ? { phase: normalizedPhase, action_index: actionIndex }
      : { phase: normalizedPhase, action_index: actionIndex, request_index: requestIndex }
    const key = debugBreakpointKey(normalized.phase, normalized.action_index, requestIndex)
    const liveBreakpoints = debugBreakpointsRef.current
    const next = liveBreakpoints.some(bp => breakpointEntryKey(bp) === key)
      ? liveBreakpoints.filter(bp => breakpointEntryKey(bp) !== key)
      : [...liveBreakpoints, normalized]
    await pushDebugBreakpoints(next)
  }, [breakpointEntryKey, debugBreakpointsRef, pushDebugBreakpoints, readLiveReplayShortcutRuntime])

  // Toggle a breakpoint on a control-flow leaf, targeted by its static step path
  // (fires on every loop iteration of that step).
  const toggleStepPathBreakpoint = useCallback(async (phase: string, actionIndex: number, stepPath: string[]) => {
    if (readLiveReplayShortcutRuntime().multi) return
    const normalizedPhase = normalizeDebugPhase(phase)
    const key = debugStepPathKey(normalizedPhase, actionIndex, stepPath)
    const liveBreakpoints = debugBreakpointsRef.current
    const next = liveBreakpoints.some(bp => breakpointEntryKey(bp) === key)
      ? liveBreakpoints.filter(bp => breakpointEntryKey(bp) !== key)
      : [...liveBreakpoints, { phase: normalizedPhase, action_index: actionIndex, step_path: stepPath }]
    await pushDebugBreakpoints(next)
  }, [breakpointEntryKey, debugBreakpointsRef, pushDebugBreakpoints, readLiveReplayShortcutRuntime])

  // Set or clear breakpoints on every sub-request of a sequence at once.
  const setSequenceChildBreakpoints = useCallback(async (phase: string, actionIndex: number, requestCount: number, enabled: boolean) => {
    await pushDebugBreakpoints(withSequenceRequestBreakpoints(debugBreakpointsRef.current, phase, actionIndex, requestCount, enabled))
  }, [debugBreakpointsRef, pushDebugBreakpoints])

  const handleDownloadBrowserReplayExport = async () => {
    if (activeSavedRun) {
      if (scriptId && typeof api?.exportScriptDebugRun === 'function') {
        const opScope = savedRunsAsyncScopeRef.current
        try {
          const { blob, filename } = await api.exportScriptDebugRun(scriptId, activeSavedRun.detail.id, 'json')
          if (!editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope) return
          const outcome = await downloadBlob(blob, filename)
          if (!editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope) return
          setError('')
          if (outcome === 'cancelled') {
            setSuccess('Export cancelled.')
            return
          }
          setSuccess('Exported saved debug run.')
        } catch (cause: unknown) {
          if (!editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope) return
          setSuccess('')
          setError(getErrorMessage(cause, 'Failed to export saved debug run.'))
        }
      } else {
        setSuccess('')
        setError('Exporting saved debug runs is unavailable.')
      }
      return
    }
    if (!replayReport) return

    const replaySessionId = activeReplaySessionId || browserReplaySession?.id
    const isConcurrencyExport = Boolean(currentRunRef.current && isConcurrencySession(browserReplaySession, currentRunRef.current.concurrency))
    const payload = {
      schema_version: 'apexload.script_debug_export.v1',
      exported_at: new Date().toISOString(),
      replay_session_id: replaySessionId,
      debug_session_id: replaySessionId,
      script: {
        id: scriptId || undefined,
        name: script.name,
        project_id: script.project_id || projectId,
        protocol: script.protocol,
      },
      replay_options: {
        group_name: replayReport.group || replayOptions.groupName || undefined,
        ignore_think_time: currentRunRef.current?.options.ignoreThinkTime,
        start_paused: isConcurrencyExport ? undefined : currentRunRef.current?.options.startPaused,
        log_level: currentRunRef.current?.options.logLevel,
        break_on_failure: isConcurrencyExport ? undefined : currentRunRef.current?.options.breakOnFailure,
        capture: currentRunRef.current?.options.capture,
        network_trace: currentRunRef.current ? currentRunRef.current.options.networkTrace !== false : undefined,
        iterations: isConcurrencyExport ? undefined : currentRunRef.current?.iterations,
        // Paths only, never values: a session credential may be a literal.
        session_override_paths: currentRunRef.current
          ? sessionOverridePaths(
              currentRunRef.current.options.runtimeOverrides,
              isConcurrencyExport,
            )
          : undefined,
        breakpoints: isConcurrencyExport ? undefined : currentRunRef.current?.breakpoints,
        seed_variable_names: isConcurrencyExport ? undefined : Object.keys(replaySeedVariables),
      },
      execution: currentRunRef.current ? { target: currentRunRef.current.target, draft: currentRunRef.current.draft, failure_policy: currentRunRef.current.failurePolicy, inputs: currentRunRef.current.inputs } : undefined,
      preflight: browserReplaySession?.preflight || replayPreflight,
      artifact_manifest: replayReport.artifact_manifest,
      diagnosis_summary: replayReport.diagnosis_summary,
      repair_suggestions: replayReport.repair_suggestions,
      session: browserReplaySession,
      report: replayReport,
    }

    const scriptBase = sanitizeDownloadName(script.name, 'script')
    const replayBase = sanitizeDownloadName(replaySessionId || replayReport.group || 'script-debug', 'script-debug')
    await exportGeneratedTextFile(
      JSON.stringify(payload, null, 2),
      `${scriptBase}-${replayBase}-debug.json`,
      'Exported debugger session JSON.',
    )
  }

  // Method labels are text: every colour here is a text-safe token.
  const methodColor = (m: string) => {
    switch (m) {
      case 'GET': return 'var(--success-text)'
      case 'POST': return 'var(--info-text)'
      case 'PUT': return 'var(--warning-text)'
      case 'DELETE': return 'var(--danger-text)'
      case 'PATCH': return 'var(--accent-text)'
      case 'http_sequence': return 'var(--accent-text)'
      case 'jms_publish': return 'var(--info-text)'
      case 'jms_consume': return 'var(--success-text)'
      case 'jms_request_reply': return 'var(--accent-text)'
      case 'jms_ack':
      case 'jms_commit':
      case 'jms_rollback': return 'var(--warning-text)'
      default: return 'var(--text-secondary)'
    }
  }

  const replayLatestActivity = replayActivity[replayActivity.length - 1]
  const effectiveSeedVariables = useMemo(
    () => (activeSavedRun ? {} : replaySeedVariables),
    [activeSavedRun, replaySeedVariables],
  )
  const effectiveRuntimeUnavailable = activeSavedRun
    ? Boolean(activeSavedRun.session.runtime_evidence_unavailable)
    : runtimeVariablesUnavailable
  const effectiveRuntimeInspectionMode = activeSavedRun && runtimeInspectionMode === 'current'
    ? 'final'
    : runtimeInspectionMode
  const currentRuntimeSnapshot = effectiveRuntimeUnavailable || activeSavedRun ? null : runtimeAdmission.runtime?.snapshot || null
  const replayVariableInspector = effectiveRuntimeUnavailable ? null : effectiveRuntimeInspectionMode === 'current'
    ? currentRuntimeLookup(currentRuntimeSnapshot)
    : effectiveRuntimeInspectionMode === 'selected'
      ? effectiveReplayReport ? mergeReplayVariables(effectiveSeedVariables, effectiveReplayReport.events.slice(0, (replayDebuggerController.selectedReplayEventIndex ?? -1) + 1)) : null
      : replayVariablesForInspection(effectiveReplayReport, effectiveSeedVariables, false)
  const hasReplayVariableInspectorData = replayVariableInspector ? Object.keys(replayVariableInspector).length > 0 : false
  replayVariableInspectorRef.current = replayVariableInspector
  replayVariableQualificationRef.current = effectiveRuntimeInspectionMode === 'current' ? 'Current paused state · held engine boundary' : 'Retained history · historical evidence'

  // Whether a recorded baseline exists for this script, so the debugger can
  // offer an auto record-vs-replay correlation diagnosis (vs HAR-upload).
  useEffect(() => {
    if (workspaceTab !== 'debug' || !scriptId || isBrowserScript) {
      setScriptRecordingStatus(null)
      setScriptRecordingStatusState('idle')
      return
    }
    let cancelled = false
    setScriptRecordingStatus(null)
    setScriptRecordingStatusState('loading')
    api.getScriptRecordingStatus(scriptId)
      .then(status => {
        if (!cancelled) {
          setScriptRecordingStatus(status)
          setScriptRecordingStatusState('ready')
        }
      })
      .catch(() => {
        if (!cancelled) {
          setScriptRecordingStatus(null)
          setScriptRecordingStatusState('error')
        }
      })
    return () => { cancelled = true }
  }, [api, scriptId, workspaceTab, isBrowserScript, projectId, scriptRecordingStatusRetryGeneration])
  const retryScriptRecordingStatus = () => {
    setScriptRecordingStatusRetryGeneration(generation => generation + 1)
  }
  const replayVariableDiffs = useMemo(
    () => effectiveReplayReport && !effectiveRuntimeUnavailable ? buildReplayVariableDiffs(effectiveSeedVariables, effectiveReplayReport.events) : [],
    [effectiveReplayReport, effectiveSeedVariables, effectiveRuntimeUnavailable],
  )
  const replayConfiguredVariables = useMemo(
    () => safeParseReplayVariables(replayOptions.variablesText),
    [replayOptions.variablesText],
  )
  // A refused start was judged against one document: its preflight speaks for
  // this draft only while the draft is unchanged, and a refusal of the saved
  // copy only while the editor held exactly that copy.
  // A refusal of the draft was judged with the session variables the start
  // sent too, so it no longer applies once they change; the saved copy's own
  // gates do not depend on them.
  const currentReplayVariablesKey = replayVariablesKey(replayConfiguredVariables)
  const replayRefusalApplies = Boolean(replayStartRefusal && !jsonDirty
    && replayStartRefusal.fingerprint === currentValidationBinding?.fingerprint
    && (replayStartRefusal.refusal.gateScope === 'stored_script' ? replayStartRefusal.editorClean : replayStartRefusal.variablesKey === currentReplayVariablesKey))
  const appliedReplayRefusal = replayRefusalApplies ? replayStartRefusal : null
  // A refusal of a saved copy the draft did not match says that copy stays
  // gated until a save replaces it.
  const staleStoredReplayRefusal = replayStartRefusal && !replayRefusalApplies
    && replayStartRefusal.refusal.gateScope === 'stored_script'
    && replayStartRefusal.baselineRevision === (authoringBaseline?.projection.content_revision ?? null)
    ? replayStartRefusal : null
  // Raw JSON is an executable draft even before the user applies it back to the
  // structured authoring controls. Never reuse an older server/session preflight
  // for that draft: derive requirements from the exact valid script that the Run
  // handler will parse and send.
  const currentDocumentFingerprint = currentValidationBinding?.fingerprint
  currentAuthoringRevisionRef.current = authoringBaseline?.projection.content_revision ?? ''
  validationContextRef.current = validationContext
  const computeUnboundValidationKey = () => {
    const docKey = computeValidationDocumentKey()
    const hasLivePendingFieldDrafts = catalogFieldDrafts.hasPending() || auraEnvelopeDrafts.hasPending()
    const rawInvalidPart = docKey === null
      ? `${jsonDirty ? jsonText : ''}\0${jsonParseMessage}\0${hasLivePendingFieldDrafts ? pendingFieldDraftCount : 0}\0${fieldDraftProblem ?? ''}`
      : ''
    return `${docKey ?? ''}\0${rawInvalidPart}\0${parameterDataEditGenerationRef.current}\0${pendingParameterDataCellEditsRef.current.size}\0${authoringBaseline?.projection.content_revision ?? ''}\0${validationContext}\0${replayOptions.variablesText}`
  }
  computeUnboundValidationKeyRef.current = computeUnboundValidationKey
  const unreconciledReplayPreflight = useMemo(() => {
    const refused = appliedReplayRefusal?.refusal
    // A run's preflight speaks for the document and session variables it ran
    // with: once an edit changes the draft, a blocker the edit added must not
    // hide behind it.
    const runDescribesDraft = replayDocumentFingerprint !== null && replayDocumentFingerprint === currentDocumentFingerprint && replayRunVariablesKey === currentReplayVariablesKey
    const sessionPreflight = runDescribesDraft ? browserReplaySession?.preflight : undefined
    const checkedPreflight = !validationPreflightFromRun || runDescribesDraft ? validationReplayPreflight : null
    const stored = !jsonDirty && (refused?.preflight || sessionPreflight || checkedPreflight)
    const preflight = stored || buildLocalReplayPreflight(currentDraftScript, replayConfiguredVariables, replayLinkedDataPools)
    // A refusal naming only its gates adds them to what this draft lists.
    const gated = refused && !refused.preflight && refused.gateIssues.length > 0 ? withRefusedReviewGates(preflight, refused.gateIssues) : preflight
    // A refused start's own preflight stands as that start's answer.
    return withLinkedDataPoolChecks(gated, stored && !refused?.preflight ? (sessionPreflight ? 'session' : 'validation') : null)
  }, [appliedReplayRefusal?.refusal, browserReplaySession?.preflight, currentDocumentFingerprint, currentDraftScript, currentReplayVariablesKey, jsonDirty, replayConfiguredVariables, replayDocumentFingerprint, replayLinkedDataPools, replayRunVariablesKey, validationPreflightFromRun, validationReplayPreflight, withLinkedDataPoolChecks])
  // A secret only a proxy credential that is not in use references is not
  // required, even where an older controller's status lists it.
  const requiredProjectSecretNames = withoutInactiveProxySecretNames(Array.from(new Set([
    ...(unreconciledReplayPreflight.required_secrets || []),
    ...(!jsonDirty && scriptSecretStatus
      ? [...(scriptSecretStatus.required || []), ...(scriptSecretStatus.required_bound_values || [])]
      : []),
  ])).sort(), currentDraftScript)
	const secretScopeProjectId = currentDraftScript.project_id || projectId
  // A script placed in an application resolves its secrets there first (then
  // in the project), so the status probe asks the application, as runs do.
  const secretScopeApplicationId = authoringBaseline?.projection.library_placement.application_id || ''
  // The probe's identity: what it asked, and where.
  const requiredProjectSecretNamesKey = `${requiredProjectSecretNames.join('\u0000')}\u0001${secretScopeApplicationId}`
  const preflightWithAllRequiredSecrets: ReplayPreflight = {
    ...unreconciledReplayPreflight,
    required_secrets: requiredProjectSecretNames,
  }

  useEffect(() => {
    const requestId = ++projectSecretProbeRequestRef.current
    const namesPart = requiredProjectSecretNamesKey.split('\u0001')[0]
    const requiredNames = namesPart === '' ? [] : namesPart.split('\u0000')
    if (!secretScopeProjectId || requiredNames.length === 0 || typeof api.getProjectSecretStatuses !== 'function') {
      setProjectSecretProbe(null)
      return
    }
    setProjectSecretProbe({
      projectId: secretScopeProjectId,
      namesKey: requiredProjectSecretNamesKey,
      statuses: [],
      state: 'loading',
    })
    const probe = secretScopeApplicationId && typeof api.getApplicationSecretStatuses === 'function'
      ? api.getApplicationSecretStatuses(secretScopeApplicationId, requiredNames)
      : api.getProjectSecretStatuses(secretScopeProjectId, requiredNames)
    void probe
      .then(response => {
		if (projectSecretProbeRequestRef.current !== requestId || response.project_id !== secretScopeProjectId) return
        setProjectSecretProbe({
          projectId: secretScopeProjectId,
          namesKey: requiredProjectSecretNamesKey,
          statuses: response.secrets || [],
          state: 'ready',
        })
      })
      .catch(() => {
        if (projectSecretProbeRequestRef.current === requestId) {
          setProjectSecretProbe({
            projectId: secretScopeProjectId,
            namesKey: requiredProjectSecretNamesKey,
            statuses: [],
            state: 'unavailable',
          })
        }
      })
    return () => {
      if (projectSecretProbeRequestRef.current === requestId) projectSecretProbeRequestRef.current += 1
    }
  }, [api, secretScopeApplicationId, secretScopeProjectId, projectSecretProbeRetryGeneration, requiredProjectSecretNamesKey, secretStatusRevision])

  const projectProbeIsCurrent = projectSecretProbe !== null
    && projectSecretProbe.projectId === secretScopeProjectId
    && projectSecretProbe.namesKey === requiredProjectSecretNamesKey
  const projectProbeIsReady = projectProbeIsCurrent && projectSecretProbe?.state === 'ready'
  const projectProbeIsUnavailable = projectProbeIsCurrent && projectSecretProbe?.state === 'unavailable'
  const persistedStatusByName = new Map((scriptSecretStatus && scriptSecretStatus.project_id === secretScopeProjectId ? scriptSecretStatus.secrets : [])
    .map(status => [status.name, status]))
  const persistedStatusCoversCurrentDraft = Boolean(scriptId)
    && requiredProjectSecretNames.every(name => persistedStatusByName.has(name))
  // A ready project-scoped probe is newer and authoritative. In particular, a
  // persisted true must never hide a fresh false after a provider value expires
  // or is removed. While a project-scoped probe is supported, replay waits for
  // that current answer; persisted script status is only a legacy-capability
  // fallback when the project probe endpoint is unavailable altogether.
  const canUsePersistedStatusFallback = persistedStatusCoversCurrentDraft
    && typeof api.getProjectSecretStatuses !== 'function'
  const secretStatuses = projectProbeIsReady
    ? projectSecretProbe?.statuses || []
    : canUsePersistedStatusFallback
      ? Array.from(persistedStatusByName.values())
      : []
  const secretStatusKnown = requiredProjectSecretNames.length === 0 || projectProbeIsReady || canUsePersistedStatusFallback
  // Secret names as the Secret bindings dialog shows them, worked out over
  // every secret the script needs so each reads the same everywhere.
  const secretLabels = secretBindingDisplayNames(requiredProjectSecretNames, script)
  const secretReconciledPreflight = reconcileReplayPreflightSecretStatus(
    preflightWithAllRequiredSecrets,
    secretStatuses,
    secretStatusKnown,
    projectProbeIsUnavailable,
    secretLabels,
    currentDraftScript,
  )
  // Validation issues only promotion enforces (import fidelity blockers) do
  // not make the draft's replay readiness fail.
  const currentValidationIssues = useMemo(() => validationResultIsCurrent ? validationSidebarResult?.issues || [] : [], [validationResultIsCurrent, validationSidebarResult])
  const validationBlocksDraft = validationResultIsCurrent && validationSidebarResult?.tone === 'error'
    && (currentValidationIssues.length === 0 || currentValidationIssues.some(issue => !isPromotionOnlyValidationIssue(issue)))
  const replayPreflight = errorCount || jsonParseMessage || validationBlocksDraft ? { ...secretReconciledPreflight, valid: false, checks: [...(secretReconciledPreflight.checks || []), { id: 'author-problems', label: 'Current draft', status: 'fail' as const, detail: 'The current draft has blocking issues. Open Author Problems to repair them.' }] } : secretReconciledPreflight
  // Readiness problems come from the preflight Checks & readiness shows, so
  // Author Problems, the top bar, the rail and the debugger agree with it.
  // Keyed by the facts' text: the preflight object is rebuilt every render.
  // Secrets count only once their status is known, not while it is checked.
  const readinessFactsJson = JSON.stringify({
    issues: secretReconciledPreflight.issues,
    blocking_variables: secretReconciledPreflight.blocking_variables,
    placeholder_variables: secretReconciledPreflight.placeholder_variables,
    missing_variables: secretReconciledPreflight.missing_variables,
    late_produced_variables: secretReconciledPreflight.late_produced_variables,
    param_blocking_variables: secretReconciledPreflight.param_blocking_variables,
    config_blocking_variables: secretReconciledPreflight.config_blocking_variables,
    missing_secrets: secretStatusKnown ? secretReconciledPreflight.missing_secrets : [],
    data_source_issues: secretReconciledPreflight.data_source_issues,
    warnings: secretReconciledPreflight.warnings,
  } satisfies ReadinessFacts)
  // Text Author Problems already lists from validation or the last replay.
  const alreadyListedProblemsJson = JSON.stringify([...(validationResultIsCurrent ? validationSidebarResult?.issues || [] : []), ...warnings])
  const secretLabelsJson = JSON.stringify([...secretLabels])
  // A protected body is restored only while importing: a saved script
  // imports its source again, while an unsaved draft opened from the import
  // review (the editor's only return target) goes back to its body repair.
  const protectedBodySource: ProtectedBodySource = !scriptId && returnTarget ? 'import-review' : 'reimport'
  // The script locates a gate on a nested step at that step. Whether a proxy
  // credential is in use is read from the draft the preflight and the start
  // gate judge (the JSON pane's unapplied edits included), so a Proxy mode
  // changed only there lists the same proxy blocker the gate refuses on.
  const readinessIssues = useMemo(
    () => replayReadinessIssues(
      JSON.parse(readinessFactsJson) as ReadinessFacts,
      JSON.parse(alreadyListedProblemsJson) as string[],
      new Map(JSON.parse(secretLabelsJson) as [string, string][]),
      script,
      protectedBodySource,
      currentDraftScript,
    ),
    [readinessFactsJson, alreadyListedProblemsJson, secretLabelsJson, script, protectedBodySource, currentDraftScript],
  )
  const missingProjectSecrets = replayPreflight.missing_secrets || []
  // A missing secret only an in-use proxy credential references is the
  // proxy's problem, worded with both ways out (bind it, or change the proxy).
  const activeProxySecretRefs = useMemo(() => activeProxyOnlySecretRefs(currentDraftScript), [currentDraftScript])
  // By the name as the preflight lists it; the refs are keyed canonically.
  const missingProxySecretBlockers = new Map(missingProjectSecrets.flatMap(name => {
    const refs = activeProxySecretRefs.get(canonicalSecretName(name))
    return refs ? [[name, proxyCredentialBlockerText(name, refs)] as const] : []
  }))
  // A missing NAME:field is a bound value the secret lacks, counted and worded
  // apart from missing secrets (one of a missing secret folds into it).
  const { secrets: missingSecretNames, boundValues: missingBoundValueKeys } = splitMissingBoundValues(missingProjectSecrets)
  const otherMissingProjectSecrets = missingSecretNames.filter(name => !missingProxySecretBlockers.has(name))
  const missingProjectSecretLabels = otherMissingProjectSecrets.map(name => secretDisplayName(secretLabels, name))
  const missingProxySecretDescriptions = [...missingProxySecretBlockers.values()].map(text => text.description)
  const missingProjectSecretsText = [
    missingProjectSecretLabels.length > 0 ? `Configure missing project secret${missingProjectSecretLabels.length === 1 ? '' : 's'} before running: ${missingProjectSecretLabels.join(', ')}.` : '',
    missingBoundValuesText(missingBoundValueKeys),
    ...missingProxySecretDescriptions,
  ].filter(Boolean).join(' ')
  // The secret banner: a proxy-only blocker is titled and worded as the
  // problem list words it (bind it, or change the proxy), never as a value
  // that only binding supplies.
  const missingProxySecretTitles = [...new Set([...missingProxySecretBlockers.values()].map(text => text.title))]
  const missingSecretBannerTitle = otherMissingProjectSecrets.length > 0
    ? `${otherMissingProjectSecrets.length} project secret${otherMissingProjectSecrets.length === 1 ? ' still needs' : 's still need'} configuration`
    : missingBoundValueKeys.length > 0
      ? `${missingBoundValueKeys.length} bound value${missingBoundValueKeys.length === 1 ? ' is' : 's are'} not set`
      : missingProxySecretBlockers.size === 1 ? missingProxySecretTitles[0]
      : missingProxySecretTitles.length === 1 ? missingProxySecretTitles[0].replace('credential not bound', 'credentials not bound')
        : 'Proxy credentials not bound'
  const missingSecretBannerText = [
    otherMissingProjectSecrets.length > 0 || missingBoundValueKeys.length > 0 ? 'The script is safely saved with references, but replay will remain blocked until values are available.' : '',
    missingBoundValuesText(missingBoundValueKeys),
    ...missingProxySecretDescriptions,
  ].filter(Boolean).join(' ')
  const missingSecretDescriptions = missingProxySecretBlockers.size > 0
    ? new Map([...missingProxySecretBlockers].map(([name, text]) => [name, text.description] as const))
    : undefined
  const replayBlockedByUnknownSecretStatus = requiredProjectSecretNames.length > 0 && !secretStatusKnown
  const replayBlockedByMissingSecrets = missingProjectSecrets.length > 0 || replayBlockedByUnknownSecretStatus
  const replaySecretStatusState = replayBlockedByUnknownSecretStatus
    ? (projectProbeIsUnavailable || typeof api.getProjectSecretStatuses !== 'function' ? 'unavailable' : 'checking')
    : undefined

  const validationContextChangeLabel = describeValidationContextChanges(validationContextChanged)
  useEffect(() => {
    if (validatedBinding === null || validationResultIsCurrent) return
    setValidationReplayPreflight(null)
    setValidationEvidence(null)
    clearValidatedBinding()
    // A result made stale by the controller context (not by an edit) says
    // why, so the author knows to recheck rather than look for a change.
    if (validationContextChangeLabel) {
      unboundValidationInputKeyRef.current = computeUnboundValidationKeyRef.current()
      setValidationSidebarResult({ tone: 'warning', message: `Readiness results no longer apply: ${validationContextChangeLabel} changed since the check. Recheck readiness.`, warnings: [], issues: [] })
    } else {
      unboundValidationInputKeyRef.current = null
      setValidationSidebarResult(null)
    }
  }, [clearValidatedBinding, validatedBinding, validationContextChangeLabel, validationResultIsCurrent])
  const currentUnboundValidationKey = validatedBinding === null && validationSidebarResult !== null
    ? computeUnboundValidationKey()
    : null
  const unboundValidationIsCurrent = currentUnboundValidationKey !== null
    && unboundValidationInputKeyRef.current === currentUnboundValidationKey
  useEffect(() => {
    if (currentUnboundValidationKey === null) return
    if (unboundValidationInputKeyRef.current !== currentUnboundValidationKey) {
      unboundValidationInputKeyRef.current = null
      setValidationSidebarResult(null)
    }
  }, [currentUnboundValidationKey])
  const replayFailingEventIndex = effectiveReplayReport?.events.findIndex(event => !event.success) ?? -1
  const replayFailingEvent = effectiveReplayReport && replayFailingEventIndex >= 0 ? effectiveReplayReport.events[replayFailingEventIndex] : null
  const replayVariableTimeline = effectiveReplayReport
    ? effectiveReplayReport.events.flatMap((event, index) => Object.entries(replayVariableDiffs[index] || {}).map(([name, diff]) => ({
        key: `${index}-${name}`,
        name,
        previous: diff.previous,
        next: diff.next,
        action: event.action_name || `Action ${index + 1}`,
        index,
      })))
    : []
  const isReplayPaused = browserReplaySession?.status === 'paused'
  const replayStartButtonLabel = replayOptions.startPaused
    ? (isBrowserScript ? 'Start Browser Step Through' : 'Start Step Through')
    : (isBrowserScript ? 'Run Browser Replay' : 'Run Replay')
  const debugOptionsError = sessionVariablesError(replayOptions.variablesText) || debugRunIdError(replayOptions.runId) || liveTableSandboxError(replayOptions.liveTableSeedsText)
  const replayRunButtonTitle = replayBlockedByUnknownSecretStatus
    ? (projectProbeIsUnavailable
        ? 'Project secret status is temporarily unavailable. Retry the credential check before running.'
        : 'Checking project secret configuration before running…')
    : replayBlockedByMissingSecrets
      ? missingProjectSecretsText
      : debugOptionsError || replayStartButtonLabel
  const debugActionRows = scriptPhaseActionRows
  // What the server refuses a debug start for, and so what every start
  // control follows (decision f): readiness blockers and current server
  // validation issues, never the browser's own authoring checks.
  // A static issue the server words (`actions[2] "Login": missing target`)
  // that a check the editor runs itself already reports is that check's
  // problem: Author Problems lists it once, as the check, and the start gate
  // counts it once, opening that row.
  const coveringAuthoringIssue = useCallback((message: string | undefined) => {
    const match = message ? /(actions|init|teardown)\[(\d+)\].*?(?:missing|required)\s+(target|name)|(?:missing|required)\s+(target|name).*?(actions|init|teardown)\[(\d+)\]/i.exec(message) : null
    if (!match) return undefined
    const phase = (match[1] || match[5]) === 'actions' ? 'action' : match[1] || match[5]
    const index = Number(match[2] || match[6]), field = match[3] || match[4]
    return authoringIssues.find(local => local.phase === phase && local.actionIndex === index && local.id.endsWith(`:${field}`))
  }, [authoringIssues])
  const replayBlockerList = useMemo(() => coveredByAuthoring(replayBlockers(readinessIssues, currentValidationIssues), blocker => {
    // A server validation issue is titled with its own words, except a header check.
    const local = coveringAuthoringIssue(blocker.source === 'validation' ? blocker.title : blocker.message)
    return local && { id: local.id, title: local.message.replace(/\.$/, '') }
  }), [coveringAuthoringIssue, currentValidationIssues, readinessIssues])
  // The gate codes the script carries and the readiness problems name. A
  // promotion fold restating one of them is that problem, listed once, as the
  // import review lists it.
  const promotionFoldCodes = useMemo(
    () => new Set([...draftImportFindings(script).map(finding => finding.code), ...readinessIssues.flatMap(issue => issue.codes || [])]),
    [readinessIssues, script],
  )
  // The saved copy's own gates, which the server judges before the draft
  // (storedScriptReplayGateError); a refusal of that copy says so too.
  const savedScriptForReplayGates = scriptId ? authoringBaseline?.projection.script ?? initialScript : null
  const savedScriptReplayGates = useMemo(() => savedScriptForReplayGates ? replayReviewGateIssues(savedScriptForReplayGates, { enforceBrowserPolicy: false }) : [], [savedScriptForReplayGates])
  const storedReplayGateIssues = savedScriptReplayGates.length > 0 ? savedScriptReplayGates : staleStoredReplayRefusal?.refusal.gateIssues || []
  // "Save and debug" cannot save while the saved script's baseline loads or is
  // held for reconciliation (saveScriptNow refuses quietly), so a start that
  // must save first waits and says why instead of doing nothing.
  const replaySaveUnavailableReason = secretBindingsOpen
    ? 'Close Secret bindings before saving and debugging.'
    : scriptId && (authoringRevisionState !== 'ready' || !authoringBaseline)
      ? authoringRevisionState === 'loading'
        ? 'Loading the saved script. Save and debug is available once it has loaded.'
        : 'Load and review the current version of the script before saving and debugging.'
      : undefined
  const replayGate = replayStartGate({
    replaying: replaying || nativeReplayBusy,
    saving,
    hasName: Boolean(currentDraftScript.name),
    actionCount: (currentDraftScript.actions || []).length,
    jsonInvalid: Boolean(jsonParseMessage),
    optionsError: debugOptionsError || undefined,
    secretStatus: !replayBlockedByUnknownSecretStatus ? 'known' : replaySecretStatusState === 'unavailable' ? 'unavailable' : 'checking',
    secretStatusReason: replayBlockedByUnknownSecretStatus ? replayRunButtonTitle : undefined,
    blockers: replayBlockerList,
    storedGateIssues: storedReplayGateIssues,
    saveUnavailableReason: replaySaveUnavailableReason,
    // Only a saved script is debugged after "Save and debug" saves it.
    unsavedChanges: Boolean(scriptId) && scriptEditorDirty,
  })
  replayStartGateRef.current = replayGate
  readReplayStartGateRef.current = () => {
    const liveSource = currentAuthoringSourceRef.current
    const liveDraft = liveSource.script
    const sameRenderedDraft = !liveSource.invalid
      && !jsonParseMessage
      && liveSource.jsonDirty === jsonDirty
      && liveDraft === currentDraftScript
    let liveSecretStatus: 'known' | 'unavailable' | 'checking' = !replayBlockedByUnknownSecretStatus
      ? 'known'
      : replaySecretStatusState === 'unavailable'
        ? 'unavailable'
        : 'checking'
    let liveBlockers = replayBlockerList
    let liveStoredGateIssues = storedReplayGateIssues
    if (!liveSource.invalid && !sameRenderedDraft) {
      const liveResolvedForKey = resolveDraftKeyScript(liveDraft, liveSource.jsonDirty, latestCommittedScriptRef.current)
      const liveFingerprint = liveResolvedForKey ? draftFingerprint(formatScriptJsonCached(liveResolvedForKey)) : null
      const liveEditorDirty = isLiveScriptEditorDirty(liveDraft)
      const liveRefusalApplies = Boolean(
        replayStartRefusal
        && !liveSource.jsonDirty
        && liveFingerprint !== null
        && replayStartRefusal.fingerprint === liveFingerprint
        && (replayStartRefusal.refusal.gateScope === 'stored_script'
          ? replayStartRefusal.editorClean && !liveEditorDirty
          : replayStartRefusal.variablesKey === currentReplayVariablesKey),
      )
      const liveAppliedRefusal = liveRefusalApplies ? replayStartRefusal : null
      const liveStaleStoredRefusal = replayStartRefusal
        && !liveRefusalApplies
        && replayStartRefusal.refusal.gateScope === 'stored_script'
        && replayStartRefusal.baselineRevision === (authoringBaseline?.projection.content_revision ?? null)
        ? replayStartRefusal
        : null
      liveStoredGateIssues = savedScriptReplayGates.length > 0
        ? savedScriptReplayGates
        : liveStaleStoredRefusal?.refusal.gateIssues || []
      const liveRunDescribesDraft = replayDocumentFingerprint !== null
        && liveFingerprint !== null
        && replayDocumentFingerprint === liveFingerprint
        && replayRunVariablesKey === currentReplayVariablesKey
      const liveSessionPreflight = liveRunDescribesDraft ? browserReplaySession?.preflight : undefined
      const liveCheckedPreflight = !validationPreflightFromRun || liveRunDescribesDraft ? validationReplayPreflight : null
      const liveStoredPreflight = !liveSource.jsonDirty && (liveAppliedRefusal?.refusal.preflight || liveSessionPreflight || liveCheckedPreflight)
      const baseLivePreflight = liveStoredPreflight || buildLocalReplayPreflight(liveDraft, replayConfiguredVariables, replayLinkedDataPools)
      const gatedLivePreflight = liveAppliedRefusal?.refusal && !liveAppliedRefusal.refusal.preflight && liveAppliedRefusal.refusal.gateIssues.length > 0
        ? withRefusedReviewGates(baseLivePreflight, liveAppliedRefusal.refusal.gateIssues)
        : baseLivePreflight
      const livePreflight = withLinkedDataPoolChecks(
        gatedLivePreflight,
        liveStoredPreflight && !liveAppliedRefusal?.refusal.preflight ? (liveSessionPreflight ? 'session' : 'validation') : null,
      )
      const liveRequiredSecrets = withoutInactiveProxySecretNames(Array.from(new Set([
        ...(livePreflight.required_secrets || []),
        ...(!liveSource.jsonDirty && scriptSecretStatus
          ? [...(scriptSecretStatus.required || []), ...(scriptSecretStatus.required_bound_values || [])]
          : []),
      ])).sort(), liveDraft)
      const liveNamesKey = `${liveRequiredSecrets.join('\u0000')}\u0001${secretScopeApplicationId}`
      const liveScopeProjectId = liveDraft.project_id || projectId
      const liveProbeCurrent = projectSecretProbe !== null
        && projectSecretProbe.projectId === liveScopeProjectId
        && projectSecretProbe.namesKey === liveNamesKey
      const liveProbeReady = liveProbeCurrent && projectSecretProbe?.state === 'ready'
      const liveProbeUnavailable = liveProbeCurrent && projectSecretProbe?.state === 'unavailable'
      const livePersistedCovers = Boolean(scriptId)
        && liveRequiredSecrets.every(name => persistedStatusByName.has(name))
        && typeof api.getProjectSecretStatuses !== 'function'
      const liveSecretKnown = liveRequiredSecrets.length === 0 || liveProbeReady || livePersistedCovers
      liveSecretStatus = liveSecretKnown ? 'known' : liveProbeUnavailable ? 'unavailable' : 'checking'
      const liveSecretStatuses = liveProbeReady
        ? projectSecretProbe?.statuses || []
        : livePersistedCovers
          ? Array.from(persistedStatusByName.values())
          : []
      const liveSecretLabels = secretBindingDisplayNames(liveRequiredSecrets, liveDraft)
      const liveReconciledPreflight = reconcileReplayPreflightSecretStatus(
        { ...livePreflight, required_secrets: liveRequiredSecrets },
        liveSecretStatuses,
        liveSecretKnown,
        liveProbeUnavailable,
        liveSecretLabels,
        liveDraft,
      )
      const liveValidationMatches = Boolean(
        validatedBinding
        && liveFingerprint !== null
        && validatedBinding.fingerprint === liveFingerprint
        && validatedBinding.contentRevision === (authoringBaseline?.projection.content_revision ?? '')
        && validatedBinding.context === validationContext
        && validationContextChanged.length === 0,
      )
      const liveValidationIssues = liveValidationMatches ? validationSidebarResult?.issues || [] : []
      const liveAuthoringIssues = collectAuthoringIssues(liveDraft)
      const liveCoveringAuthoringIssue = (message: string | undefined) => {
        const match = message ? /(actions|init|teardown)\[(\d+)\].*?(?:missing|required)\s+(target|name)|(?:missing|required)\s+(target|name).*?(actions|init|teardown)\[(\d+)\]/i.exec(message) : null
        if (!match) return undefined
        const phase = (match[1] || match[5]) === 'actions' ? 'action' : match[1] || match[5]
        const index = Number(match[2] || match[6])
        const field = match[3] || match[4]
        return liveAuthoringIssues.find(local => local.phase === phase && local.actionIndex === index && local.id.endsWith(`:${field}`))
      }
      const liveReadinessIssues = replayReadinessIssues(
        {
          issues: liveReconciledPreflight.issues,
          blocking_variables: liveReconciledPreflight.blocking_variables,
          placeholder_variables: liveReconciledPreflight.placeholder_variables,
          missing_variables: liveReconciledPreflight.missing_variables,
          late_produced_variables: liveReconciledPreflight.late_produced_variables,
          param_blocking_variables: liveReconciledPreflight.param_blocking_variables,
          config_blocking_variables: liveReconciledPreflight.config_blocking_variables,
          missing_secrets: liveSecretKnown ? liveReconciledPreflight.missing_secrets : [],
          data_source_issues: liveReconciledPreflight.data_source_issues,
          warnings: liveReconciledPreflight.warnings,
        },
        [...liveValidationIssues, ...warnings],
        liveSecretLabels,
        liveDraft,
        protectedBodySource,
        liveDraft,
      )
      liveBlockers = coveredByAuthoring(replayBlockers(liveReadinessIssues, liveValidationIssues), blocker => {
        const local = liveCoveringAuthoringIssue(blocker.source === 'validation' ? blocker.title : blocker.message)
        return local && { id: local.id, title: local.message.replace(/\.$/, '') }
      })
    }
    const rt = readLiveReplayShortcutRuntime()
    const liveAsync = latestStateRef.current.asyncOperations
    return replayStartGate({
      replaying: rt.run || rt.nativeBusy,
      saving: liveAsync.saving || saveInFlightScopeRef.current === editorResourceScopeRef.current,
      hasName: Boolean(liveDraft.name),
      actionCount: (liveDraft.actions || []).length,
      jsonInvalid: liveSource.invalid,
      optionsError: debugOptionsError || undefined,
      secretStatus: liveSecretStatus,
      secretStatusReason: sameRenderedDraft && liveSecretStatus !== 'known' ? replayRunButtonTitle : undefined,
      blockers: liveBlockers,
      storedGateIssues: liveStoredGateIssues,
      saveUnavailableReason: replaySaveUnavailableReason,
      unsavedChanges: Boolean(scriptId) && isLiveScriptEditorDirty(liveDraft),
    })
  }
  // The blockers the editor lists for a refused start, recorded once its gate
  // settles (a secret status check for the refusal's preflight may still be
  // on its way): the refusal's notice says nothing more once those are gone.
  const replayGateBlockerIdsKey = replayGate.kind === 'blocked' ? JSON.stringify(replayGate.blockers.map(blocker => blocker.id)) : '[]'
  const replayGateSettled = replayGate.kind !== 'waiting'
  useEffect(() => {
    if (!appliedReplayRefusal || appliedReplayRefusal.editorBlockerIds !== null || !replayGateSettled) return
    const editorBlockerIds = JSON.parse(replayGateBlockerIdsKey) as string[]
    setReplayStartRefusal(current => current === appliedReplayRefusal ? { ...current, editorBlockerIds } : current)
  }, [appliedReplayRefusal, replayGateBlockerIdsKey, replayGateSettled])
  // The pending "Save and debug" start. A save can change which project
  // secrets the script needs, so the start waits while their status is
  // checked, then starts (or opens the blocker) once the gate settles. It is
  // dropped if the check cannot answer, or if an edit, another save or a run
  // changes the gate while it waits: those are the author's to start again.
  const replayGateKey = replayGate.kind === 'waiting' ? `waiting:${replayGate.cause}` : replayGate.kind
  const afterSaveDocument = currentDocumentFingerprint ?? null
  useEffect(() => {
    const pending = replayAfterSave
    if (!pending) return
    if (pending.scriptId !== scriptId || pending.projectId !== projectId) {
      setReplayAfterSave(null)
      return
    }
    const gate = replayStartGateRef.current
    const checkingSecrets = gate.kind === 'waiting' && gate.cause === 'secrets' && replaySecretStatusState === 'checking'
    if (checkingSecrets && (pending.waitingOn === undefined || pending.waitingOn === afterSaveDocument)) {
      if (pending.waitingOn === undefined) setReplayAfterSave({ ...pending, waitingOn: afterSaveDocument })
      return
    }
    setReplayAfterSave(null)
    if (pending.waitingOn !== undefined && (pending.waitingOn !== afterSaveDocument || gate.kind === 'waiting')) return
    void handleReplay({ ...pending.options, afterSave: true })
  }, [afterSaveDocument, handleReplay, projectId, replayAfterSave, replayGateKey, replaySecretStatusState, scriptId])
  const replayGateButton = replayGateAction(replayGate, { hasReport: Boolean(replayReport), readyTitle: replayRunButtonTitle })
  // Why a new run cannot start, for the controls that would start one; the
  // step controls keep their own titles while the editor is only waiting.
  const runStartBlockedReason = replayStartBlockedReason(replayGate)
  const stepStartBlockedTitle = replayGate.kind === 'blocked' || replayGate.kind === 'save-first' ? runStartBlockedReason : undefined
  const stepReplayDisabled = replaying
    ? (!activeReplaySessionId || !isReplayPaused)
    : replayGate.kind !== 'ready'
  const breakpointSummary = `${debugBreakpoints.length} breakpoints across ${debugActionRows.length} executable action${debugActionRows.length === 1 ? '' : 's'}`
  useEffect(() => {
    if (hasReplayVariableInspectorData) {
      setDebugDetailCollapsed(false)
    }
  }, [hasReplayVariableInspectorData, setDebugDetailCollapsed])
  const [inspectedUsageFocus, setInspectedUsageFocus] = useState<{ path: string; focusKey: string } | null>(null)
  const scriptDslDocumentCacheRef = useRef<{ script: ScriptData; doc: DslDocument } | null>(null)
  const getScriptDslDocument = useCallback(() => {
    const cached = scriptDslDocumentCacheRef.current
    if (cached && cached.script === script) return cached.doc
    const doc = buildDslDocument({ script }, { skipMetadataDescendants: true })
    scriptDslDocumentCacheRef.current = { script, doc }
    return doc
  }, [script])
  const selectedDebugCodeRow = workspaceTab === 'debug'
    ? (selectedReplayEvent ? selectedDebugRow : (debugActionRows[0] ?? null))
    : null
  const activeInspectedUsagePath = workspaceTab !== 'debug'
    && Boolean(selectedOutlineParameterName)
    && inspectedUsageFocus
    && inspectedUsageFocus.focusKey === (authorCodeFocus?.key || '')
    ? inspectedUsageFocus.path
    : ''
  const scriptCodeActivePath = workspaceTab === 'debug' && runtimeFrameSourcePath && effectiveReplayEditableActionsKey !== null && effectiveReplayEditableActionsKey === currentEditableActionsKey
    ? runtimeFrameSourcePath
    : workspaceTab === 'debug' && selectedReplayEvent
    ? codePathForDebugRow(selectedDebugCodeRow)
    : activeAutoParameterPath
      ? activeAutoParameterPath
      : activeInspectedUsagePath
        ? activeInspectedUsagePath
      : authorCodeFocus
      ? codePathForAuthorFocus(authorCodeFocus)
      : activeAction !== null
        ? `script.actions[${activeAction}]`
      : ''
  const scriptCodeActiveRange = effectiveActiveCenterTabId !== SCRIPT_JSON_TAB_ID || jsonDirty || jsonParseMessage || !scriptCodeActivePath
    ? null
    : lineRangeForTargetPath(getScriptDslDocument().ranges, scriptCodeActivePath)
  const dslParameterNavigationText =
    effectiveActiveCenterTabId === SCRIPT_JSON_TAB_ID
    && selectedOutlineParameterExists
    && selectedOutlineParameterName
      ? (jsonDirty ? jsonText : formattedScriptJson)
      : ''
  const dslParameterMatchRanges = useMemo(
    () => selectedOutlineParameterName && dslParameterNavigationText
      ? findParameterReferencesInJson(dslParameterNavigationText, selectedOutlineParameterName)
      : [],
    [dslParameterNavigationText, selectedOutlineParameterName],
  )
  const dslSelectedParameterReferenceLines = useMemo(
    () => dslParameterNavigationText
      ? parameterReferenceLines(dslParameterNavigationText, dslParameterMatchRanges)
      : [],
    [dslParameterMatchRanges, dslParameterNavigationText],
  )
  const safeParameterMatchRanges = jsonDirty || jsonParseMessage ? [] : dslParameterMatchRanges
  const autoParameterCandidateMatchRanges =
    effectiveActiveCenterTabId !== SCRIPT_JSON_TAB_ID
    || jsonDirty
    || jsonParseMessage
    || !activeAutoParameterCandidate
    || !activeAutoParameterPath
    || !scriptCodeActiveRange
      ? []
      : findCandidateLiteralRangeInJson(
          formattedScriptJson,
          scriptCodeActiveRange,
          activeAutoParameterCandidate,
          normalizedAutoParameterOccurrenceIndex,
        )
  const scriptCodeStatusPath = scriptCodeActivePath.replace(/^script\./, '')

  // Floor matches the .actions-sidebar min-width so a narrow drag can't make the
  // panel content overflow its grid track.
  const clampAuthorRail = (px: number) => Math.max(200, Math.min(620, Math.round(px)))

  const startAuthorRailDrag = (event: React.PointerEvent<HTMLElement>) => {
    const zoom = dashboardZoom()
    const startX = event.clientX
    const startW = authorRailWidth ?? (authorRailRef.current?.offsetWidth || 240)
    const started = startPointerDrag(event, {
      cursor: 'col-resize',
      onMove: ev => setAuthorRailWidth(clampAuthorRail(startW + (ev.clientX - startX) / zoom)),
      onEnd: () => setAuthorRailResizing(false),
    })
    if (started) setAuthorRailResizing(true)
  }

  const handleAuthorRailResizeKey = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    const width = authorRailWidth ?? (authorRailRef.current?.offsetWidth || 280)
    const step = event.shiftKey ? 48 : 24
    let next: number
    if (event.key === 'ArrowRight') next = width + step
    else if (event.key === 'ArrowLeft') next = width - step
    else if (event.key === 'Home') next = 200
    else if (event.key === 'End') next = 620
    else return
    event.preventDefault()
    setAuthorRailWidth(clampAuthorRail(next))
  }

  const authorUtilityMaximum = () => {
    const zoom = dashboardZoom()
    const grid = authorUtilityRef.current?.closest('.actions-content-grid') as HTMLElement | null
    const gridRectWidth = grid?.getBoundingClientRect().width || 0
    const width = (gridRectWidth > 0 ? gridRectWidth : window.innerWidth) / zoom
    const outlineBox = authorRailRef.current?.getBoundingClientRect()
    const utilityBox = authorUtilityRef.current?.getBoundingClientRect()
    const outlineAboveUtility = outlineBox && utilityBox && outlineBox.bottom <= utilityBox.top + 1
    const outlineRectWidth = outlineBox?.width || 0
    const outline = outlineAboveUtility ? 0 : (outlineRectWidth > 0 ? outlineRectWidth / zoom : (authorOutlineCollapsed ? 32 : authorRailWidth ?? 280))
    return Math.max(220, Math.round(width - outline - 80))
  }
  const clampAuthorUtility = (width: number) => Math.max(220, Math.min(authorUtilityMaximum(), Math.round(width)))
  const startAuthorUtilityDrag = (event: React.PointerEvent<HTMLElement>) => {
    const zoom = dashboardZoom()
    const startX = event.clientX
    const rawWidth = authorUtilityRef.current?.getBoundingClientRect().width || 0
    const startWidth = rawWidth > 0 ? rawWidth / zoom : (authorUtilityWidth || 320)
    const started = startPointerDrag(event, {
      cursor: 'col-resize',
      onMove: move => setAuthorUtilityWidth(clampAuthorUtility(startWidth + (startX - move.clientX) / zoom)),
      onEnd: () => setAuthorUtilityResizing(false),
    })
    if (started) setAuthorUtilityResizing(true)
  }
  const handleAuthorUtilityResizeKey = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    const rawWidth = authorUtilityRef.current?.getBoundingClientRect().width || 0
    const width = rawWidth > 0 ? rawWidth / dashboardZoom() : (authorUtilityWidth || 320)
    const step = event.shiftKey ? 48 : 24
    let next: number
    if (event.key === 'ArrowLeft') next = width + step
    else if (event.key === 'ArrowRight') next = width - step
    else if (event.key === 'Home') next = 220
    else if (event.key === 'End') next = authorUtilityMaximum()
    else return
    event.preventDefault()
    setAuthorUtilityWidth(clampAuthorUtility(next))
  }

  useEffect(() => {
    try {
      if (authorUtilityWidth == null) window.localStorage.removeItem('authorUtilityWidth')
      else window.localStorage.setItem('authorUtilityWidth', String(authorUtilityWidth))
    } catch { /* storage may be unavailable */ }
  }, [authorUtilityWidth])

  useEffect(() => {
    const sidebar = authorUtilityRef.current
    if (!sidebar || authorRightSidebarCollapsed || workspaceTab !== 'author') return
    const updateSize = () => {
      const width = sidebar.getBoundingClientRect().width / dashboardZoom()
      setAuthorUtilityActualWidth(width > 0 ? Math.round(width) : null)
      setAuthorUtilityMaxWidth(authorUtilityMaximum())
    }
    updateSize()
    window.addEventListener('resize', updateSize)
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(updateSize)
    observer?.observe(sidebar)
    const grid = sidebar.closest('.actions-content-grid')
    if (grid) observer?.observe(grid)
    const rootStyleObserver = typeof MutationObserver === 'undefined' || typeof document === 'undefined'
      ? null
      : new MutationObserver(updateSize)
    if (rootStyleObserver) {
      rootStyleObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['style'] })
    }
    return () => {
      window.removeEventListener('resize', updateSize)
      observer?.disconnect()
      rootStyleObserver?.disconnect()
    }
  // Width and outline changes can alter the maximum available to the sidebar.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [authorOutlineCollapsed, authorRailWidth, authorRightSidebarCollapsed, workspaceTab])

  const [narrowDebugContainer, setNarrowDebugContainer] = useState(false)
  useEffect(() => {
    const editor = editorElementRef.current
    const update = () => {
      const rawWidth = workspaceTab === 'debug' && editor ? editor.getBoundingClientRect().width : 0
      const zoom = dashboardZoom()
      const width = rawWidth > 0 ? rawWidth / zoom : 0
      const next = width > 0 && width <= 1100
      setNarrowDebugContainer(prev => (prev === next ? prev : next))
    }
    update()
    if (workspaceTab !== 'debug' || !editor) return
    window.addEventListener('resize', update)
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(update)
    observer?.observe(editor)
    const rootStyleObserver = typeof MutationObserver === 'undefined' || typeof document === 'undefined'
      ? null
      : new MutationObserver(update)
    if (rootStyleObserver) {
      rootStyleObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['style'] })
    }
    return () => {
      window.removeEventListener('resize', update)
      observer?.disconnect()
      rootStyleObserver?.disconnect()
    }
  }, [workspaceTab])

  useEffect(() => {
    if (authorRailWidth == null) return
    try { window.localStorage.setItem('authorRailWidth', String(authorRailWidth)) } catch { /* storage may be unavailable */ }
  }, [authorRailWidth])

  // Double-click the handle to snap the rail to its natural content width
  // (like double-clicking a column divider). Probes the content's max-content by
  // sizing the grid track, then sets a fixed px capped so it can't crowd out the
  // center/utility columns into an overflow.
  const fitAuthorRailToContent = () => {
    const el = authorRailRef.current
    const grid = el?.closest('.actions-content-grid') as HTMLElement | null
    if (!el || !grid) return
    const zoom = dashboardZoom()
    // The outline fits names to the column and renders only the rows in view, so
    // it says how wide its whole names need it; the rest of the column is chrome.
    const tree = el.querySelector<HTMLElement>('.script-outline-treeview')
    const treeNeeds = outlineNaturalWidthRef.current?.() || 0
    const treeStyle = tree ? getComputedStyle(tree) : null
    const treeChrome = tree && treeStyle ? Math.max(0, el.getBoundingClientRect().width / zoom - (tree.clientWidth - (parseFloat(treeStyle.paddingLeft) || 0) - (parseFloat(treeStyle.paddingRight) || 0))) : 0
    grid.style.setProperty('--author-rail-width', 'max-content')
    const natural = Math.max(Math.ceil(el.getBoundingClientRect().width / zoom), treeNeeds ? Math.ceil(treeNeeds + treeChrome) : 0)
    if (authorRailWidth != null) grid.style.setProperty('--author-rail-width', `${authorRailWidth}px`)
    else grid.style.removeProperty('--author-rail-width')
    // Reserve room for the center + utility columns at their widest minimums.
    const cap = Math.min(620, Math.max(280, Math.round(grid.getBoundingClientRect().width / zoom - (520 + 320))))
    setAuthorRailWidth(Math.max(200, Math.min(cap, natural)))
  }

  const replayGateKind = replayGate.kind

  // F9, Cmd/Ctrl+B and the toolbar's breakpoint button toggle the breakpoint
  // of one step, which shortcutBreakpointTarget chooses: the open replay
  // event's step in Debug, else the selected step at any phase and depth. An
  // outline row with keyboard focus (Author's or Debug's) handles both keys
  // for itself, as arrow keys move focus without selecting.
  const toggleShortcutBreakpoint = useCallback(() => {
    if (readLiveReplayShortcutRuntime().multi) return
    if (typeof document !== 'undefined' && document.activeElement?.closest('.script-outline-tree [role="treeitem"]')) {
      return
    }
    const liveScript = latestCommittedScriptRef.current
    const liveActiveAction = latestStateRef.current.navigation.activeAction
    const liveFocus = authorCodeFocusRef.current
    const liveWorkspaceTab = workspaceTabRef.current
    const liveRows = liveScript === script ? debugActionRows : buildScriptPhaseActionRows(liveScript)
    const focusAction = liveFocus ? resolveNestedAction(phaseActionsForScript(liveScript, liveFocus.phase)[liveFocus.actionIndex], liveFocus.stepPath) : null
    const focus = liveFocus && focusAction ? { ...liveFocus, action: focusAction } : null
    const target = shortcutBreakpointTarget({ script: liveScript, workspaceTab: liveWorkspaceTab, selectedEvent: selectedReplayEvent, selectedEventFromCurrentDraft: effectiveReplayEditableActionsKey !== null && effectiveReplayEditableActionsKey === currentEditableActionsKey, focus, activeAction: liveActiveAction, firstRow: liveRows[0] })
    if (!target) return
    if ('stepPath' in target) void toggleStepPathBreakpoint(target.phase, target.actionIndex, target.stepPath)
    else void toggleDebugBreakpoint(target.phase, target.actionIndex, target.requestIndex)
  }, [authorCodeFocusRef, currentEditableActionsKey, debugActionRows, effectiveReplayEditableActionsKey, latestStateRef, readLiveReplayShortcutRuntime, script, selectedReplayEvent, toggleDebugBreakpoint, toggleStepPathBreakpoint])
  // F9 and Cmd/Ctrl+B on a focused Author outline row: that row's step, keyed
  // as Debug's gutter keys it (a top-level sequence request by its request_index; nested requests by step_path).
  const toggleOutlineRowBreakpoint = (item: DebugRailRenderRow) => {
    if (readLiveReplayShortcutRuntime().multi || !debugRailItemTakesBreakpoint(item)) return
    const { phase, actionIndex } = item.row
    if (item.kind === 'leaf' && item.requestIndex == null) void toggleStepPathBreakpoint(phase, actionIndex, item.stepPath)
    else if (item.kind === 'container' && item.stepPath.length > 0) void toggleStepPathBreakpoint(phase, actionIndex, item.stepPath)
    else void toggleDebugBreakpoint(phase, actionIndex, item.kind === 'leaf' ? item.requestIndex : undefined)
  }
  // The Debug run-modes menu (declared here so Escape's shortcut can close it
  // first rather than leave the Debug workspace).
  const [debugRunMenuOpen, setDebugRunMenuOpen] = useState(false)
  const debugRunTriggerRef = useRef<HTMLButtonElement | null>(null)
  const liveDebugShortcutStateRef = useRef<{
    esc: () => void
    saveOff: () => boolean
    save: () => void
    runOff: () => boolean
    run: () => void
    stopOff: () => boolean
    stop: () => void
    stepOff: () => boolean
    step: () => void
    overOff: () => boolean
    over: () => void
    loop: () => void
    bpOff: () => boolean
    bp: () => void
  }>(null!)
  liveDebugShortcutStateRef.current = {
    esc: () => {
      if (debugRunMenuOpen) {
        setDebugRunMenuOpen(false)
        debugRunTriggerRef.current?.focus()
        return
      }
      if (debuggerSettingsOpen) {
        setDebuggerSettingsOpen(false)
        debuggerSettingsBtnRef.current?.focus()
        return
      }
      if (debuggerReadinessOpen) {
        setDebuggerReadinessOpen(false)
        debuggerReadinessBtnRef.current?.focus()
        return
      }
      if (workspaceTabRef.current === 'debug') activateWorkspaceTab('author')
    },
    saveOff: () => {
      const liveSource = currentAuthoringSourceRef.current
      const liveAsync = latestStateRef.current.asyncOperations
      return scriptSaveAvailability({
        opening: savedScriptOpeningRef.current && !scriptId,
        stored: Boolean(scriptId),
        revisionState: authoringRevisionState,
        hasBaseline: Boolean(authoringBaseline),
        saving: liveAsync.saving || saveInFlightScopeRef.current === editorResourceScopeRef.current,
        secretBindingsOpen,
        validating: liveAsync.validating,
        dirty: isLiveScriptEditorDirty(liveSource.script),
        hasName: Boolean(liveSource.script.name),
        jsonParseMessage: liveSource.invalid ? (jsonParseMessage || 'Script JSON is invalid.') : '',
        fieldDraftProblem: getLiveFieldDraftProblem(liveSource.script),
        baseURLError: scriptBaseURLError(liveSource.script) || '',
      }).disabled
    },
    save: () => {
      if (!liveDebugShortcutStateRef.current.saveOff()) void handleSaveRef.current()
    },
    runOff: () => {
      const rt = readLiveReplayShortcutRuntime()
      return rt.nativeBusy || (!rt.run && readReplayStartGateRef.current().kind === 'waiting')
    },
    run: () => {
      if (liveDebugShortcutStateRef.current.runOff()) return
      const rt = readLiveReplayShortcutRuntime()
      if (rt.run) {
        if (rt.paused && !rt.multi) void handlePauseResumeReplay()
      } else {
        void handleReplay()
      }
    },
    stopOff: () => {
      const rt = readLiveReplayShortcutRuntime()
      return !((rt.run && Boolean(rt.id) && !rt.done) || rt.nativeStop)
    },
    stop: () => {
      if (!liveDebugShortcutStateRef.current.stopOff()) void handleStopReplay()
    },
    stepOff: () => {
      const rt = readLiveReplayShortcutRuntime()
      return rt.multi || rt.nativeBusy || (rt.run ? (!rt.id || !rt.paused) : readReplayStartGateRef.current().kind !== 'ready')
    },
    step: () => {
      if (!liveDebugShortcutStateRef.current.stepOff()) void handleStepReplay('into')
    },
    overOff: () => {
      const rt = readLiveReplayShortcutRuntime()
      return !(rt.run && Boolean(rt.id) && rt.paused) || rt.multi
    },
    over: () => {
      if (!liveDebugShortcutStateRef.current.overOff()) void handleStepReplay('over')
    },
    loop: () => {
      if (!liveDebugShortcutStateRef.current.overOff()) void handleStepReplay('loop_end')
    },
    bpOff: () => {
      const rt = readLiveReplayShortcutRuntime()
      const liveScript = latestCommittedScriptRef.current
      const liveRows = liveScript === script ? debugActionRows : buildScriptPhaseActionRows(liveScript)
      return rt.multi || (liveRows.length === 0 && latestStateRef.current.navigation.activeAction === null)
    },
    bp: () => {
      if (!liveDebugShortcutStateRef.current.bpOff()) toggleShortcutBreakpoint()
    },
  }
  const scriptEditorShortcuts = useMemo(() => [
    {
      id: 'script.escape',
      label: 'Close debugger panel',
      keys: 'Escape',
      group: 'Script Editor',
      allowInEditable: true,
      priority: 850,
      onTrigger: () => { liveDebugShortcutStateRef.current.esc() },
    },
    {
      id: 'script.save',
      label: 'Save script',
      keys: 'Cmd/Ctrl+S',
      group: 'Script Editor',
      disabled: saveScriptDisabled,
      isDisabled: () => liveDebugShortcutStateRef.current.saveOff(),
      allowInEditable: true,
      priority: 900,
      onTrigger: () => { liveDebugShortcutStateRef.current.save() },
    },
    {
      id: 'script.debug.run',
      // While blocked, F5 opens the next blocker as the Debug button does.
      label: replaying ? 'Continue debugger' : nativeReplayBusy ? 'Run debugger' : replayGateKind === 'blocked' ? 'Resolve replay blockers' : replayGateKind === 'save-first' ? 'Save and debug' : 'Run debugger',
      keys: 'F5',
      group: 'Script Editor',
      disabled: nativeReplayBusy || (!replaying && replayGateKind === 'waiting'),
      isDisabled: () => liveDebugShortcutStateRef.current.runOff(),
      priority: 850,
      onTrigger: () => { liveDebugShortcutStateRef.current.run() },
    },
    {
      id: 'script.debug.stop',
      label: 'Stop debugger',
      keys: 'Shift+F5',
      group: 'Script Editor',
      disabled: !canStopActiveReplay,
      isDisabled: () => liveDebugShortcutStateRef.current.stopOff(),
      priority: 850,
      onTrigger: () => { liveDebugShortcutStateRef.current.stop() },
    },
    {
      id: 'script.debug.step',
      label: 'Step debugger',
      keys: 'F10',
      group: 'Script Editor',
      disabled: nativeReplayBusy || stepReplayDisabled || Boolean(multiVUserDisabledTitle),
      isDisabled: () => liveDebugShortcutStateRef.current.stepOff(),
      priority: 850,
      onTrigger: () => { liveDebugShortcutStateRef.current.step() },
    },
    {
      id: 'script.debug.step_over',
      label: 'Step over block',
      keys: 'F11',
      group: 'Script Editor',
      disabled: !(replaying && Boolean(activeReplaySessionId) && isReplayPaused) || Boolean(multiVUserDisabledTitle),
      isDisabled: () => liveDebugShortcutStateRef.current.overOff(),
      priority: 850,
      onTrigger: () => { liveDebugShortcutStateRef.current.over() },
    },
    {
      id: 'script.debug.finish_loop',
      label: 'Finish loop',
      keys: 'Shift+F11',
      group: 'Script Editor',
      disabled: !(replaying && Boolean(activeReplaySessionId) && isReplayPaused) || Boolean(multiVUserDisabledTitle),
      isDisabled: () => liveDebugShortcutStateRef.current.overOff(),
      priority: 850,
      onTrigger: () => { liveDebugShortcutStateRef.current.loop() },
    },
    {
      id: 'script.debug.breakpoint',
      label: 'Toggle breakpoint',
      keys: 'Cmd/Ctrl+B',
      group: 'Script Editor',
      disabled: Boolean(multiVUserDisabledTitle) || (debugActionRows.length === 0 && activeAction === null),
      isDisabled: () => liveDebugShortcutStateRef.current.bpOff(),
      priority: 850,
      onTrigger: () => { liveDebugShortcutStateRef.current.bp() },
    },
    {
      id: 'script.debug.breakpoint_f9',
      label: 'Toggle breakpoint (F9)',
      keys: 'F9',
      group: 'Script Editor',
      disabled: Boolean(multiVUserDisabledTitle) || (debugActionRows.length === 0 && activeAction === null),
      isDisabled: () => liveDebugShortcutStateRef.current.bpOff(),
      priority: 850,
      onTrigger: () => { liveDebugShortcutStateRef.current.bp() },
    },
  ], [
    activeAction,
    activeReplaySessionId,
    canStopActiveReplay,
    debugActionRows,
    isReplayPaused,
    multiVUserDisabledTitle,
    nativeReplayBusy,
    replayGateKind,
    replaying,
    saveScriptDisabled,
    stepReplayDisabled,
  ])
  useKeyboardShortcuts(scriptEditorShortcuts)

  // Reconcile session state by polling while a debug session is active. This is a
  // safety net for live updates that arrive before activeReplaySessionId is registered
  // (e.g. a breakpoint on the first action pauses before the start response resolves),
  // which the WebSocket handler would otherwise drop.
  useEffect(() => {
    if (!activeReplaySessionId || !replaying || replayStartPending) return
    const scope = editorResourceScopeRef.current
    let cancelled = false
    let inFlight = false
    const reconcile = async () => {
      if (inFlight) return
      inFlight = true
      const request = runtimeRequest()
      try {
        const cursor = concurrencyCursorRef.current
        const useCursors = activeConcurrencyModeRef.current && cursor.sessionId === activeReplaySessionId
        const res = useCursors
          ? await api.getScriptDebugSession(activeReplaySessionId, {
              ...(cursor.eventsAfter >= 0 ? { events_after: cursor.eventsAfter } : {}),
              ...(cursor.logsAfter >= 0 ? { logs_after: cursor.logsAfter } : {}),
            })
          : await api.getScriptDebugSession(activeReplaySessionId)
        if (!editorMountedRef.current || editorResourceScopeRef.current !== scope) return
        if (!res?.session && (cancelled || !runtimeRequestIsCurrent(runtimeAdmissionRef.current, request))) return
        if (!res?.session) { invalidateRuntimeAuthority('Current state unavailable: session response was empty.'); return }
        const session = res.session
        if (!admitRuntimeSession(session, 'get', request) || cancelled) return
        const unavailable = runtimeEvidenceUnavailable(session, session.report)
        if (unavailable) setUnavailableRuntimeSessionId(session.id)
        if (
          replayStartAttemptRef.current?.sessionId === session.id &&
          replayStartAttemptRef.current.awaitingReconciliation
        ) {
          replayStartAttemptRef.current.awaitingReconciliation = false
          replayStartAttemptRef.current.notFoundCount = 0
          setReplayActivity(prev => upsertReplayActivity(prev, {
            id: 'start-reconcile',
            kind: 'start',
            title: 'Replay start confirmed',
            detail: session.group || 'script debug',
            timestamp: session.started_at || new Date().toISOString(),
          }))
        }
        const terminalStatus = DEBUG_TERMINAL_STATUSES.has(session.status)
        const finalized = isFinalizedDebugSession(session, session.report)
        const concurrencyPoll = activeConcurrencyModeRef.current || isConcurrencySession(session, currentRunRef.current?.concurrency)
        let effectiveEvents = session.events
        if (concurrencyPoll) {
          if (unavailable) {
            concurrencyEvidenceRef.current = { sessionId: session.id, events: [], logs: [] }
            concurrencyCursorRef.current = { sessionId: session.id, eventsAfter: -1, logsAfter: -1 }
            setConcurrencyProgress(null)
            setBrowserReplaySession(session)
          } else {
            const base = concurrencyEvidenceRef.current.sessionId === session.id ? concurrencyEvidenceRef.current : { sessionId: session.id, events: [], logs: [] }
            const mergedEvents = mergeConcurrencyCursorEvents(base.events, session.events)
            const mergedLogs = mergeConcurrencyCursorLogs(base.logs, session.logs)
            concurrencyEvidenceRef.current = { sessionId: session.id, events: mergedEvents, logs: mergedLogs }
            concurrencyCursorRef.current = {
              sessionId: session.id,
              eventsAfter: Math.max(cursor.sessionId === session.id ? cursor.eventsAfter : -1, highestConcurrencyEventCursor(mergedEvents)),
              logsAfter: Math.max(cursor.sessionId === session.id ? cursor.logsAfter : -1, highestConcurrencyLogCursor(mergedLogs)),
            }
            setConcurrencyProgress(finalized ? null : (session.concurrency?.progress ?? null))
            setBrowserReplaySession({ ...session, events: mergedEvents, logs: mergedLogs })
            effectiveEvents = mergedEvents
          }
        } else {
          setBrowserReplaySession(session)
        }
        const terminalReport = finalized && session.report
          ? {
              ...session.report,
              ...(concurrencyPoll ? { events: unavailable ? [] : (effectiveEvents ?? []) } : {}),
              replay_session_id: session.report.replay_session_id || session.id,
              completed_at: session.report.completed_at || session.completed_at || '',
            }
          : null
        setReplayReport(prev => {
          if (!prev) {
            return terminalReport || prev
          }
          // Merge live events while a run is in flight; only adopt the terminal
          // report (completed_at/success) once the session has actually finished.
          return {
            ...prev,
            events: effectiveEvents && effectiveEvents.length ? effectiveEvents : prev.events,
            ...(terminalReport || {}),
            ...(finalized && !terminalReport
              ? {
                  replay_session_id: prev.replay_session_id || session.id,
                  completed_at: session.completed_at || '',
                  success: session.status === 'completed',
                  error: session.error || prev.error,
                }
              : {}),
          }
        })
        if (terminalStatus && !finalized) {
          setReplayActivity(prev => upsertReplayActivity(prev, {
            id: 'stopping',
            kind: 'event',
            title: 'Debugger stopping',
            detail: session.error || 'Cancellation requested; waiting for the active action to finish.',
            timestamp: new Date().toISOString(),
          }))
        }
        if (finalized) {
          if (terminalReport && followExecutionRef.current) setExpandedReplayEvent(replayEvidenceIndex(terminalReport))
          // Polling is the loss-recovery path for a missed terminal WebSocket
          // message. Reconcile the lifecycle flags too, otherwise the UI keeps
          // showing a live run and correlation diagnosis remains disabled even
          // though the authoritative session is terminal.
          if (replayStartAttemptRef.current?.sessionId === session.id) {
            replayStartAttemptRef.current.terminalObserved = true
          }
          if (concurrencyPoll) {
            activeConcurrencyModeRef.current = false
            setConcurrencyProgress(null)
          }
          setActiveReplaySessionId(null)
          setReplaying(false)
        }
      } catch (e: unknown) {
        if (cancelled || !runtimeRequestIsCurrent(runtimeAdmissionRef.current, request)) return
        invalidateRuntimeAuthority('Current state unavailable: the controller could not confirm this session.')
        if (handleSessionHostLostError(e)) {
          return
        }
        const unconfirmedStart = replayStartAttemptRef.current?.sessionId === activeReplaySessionId && Boolean(replayStartAttemptRef.current?.awaitingReconciliation)
        // While a start is unconfirmed every failed check counts toward the
        // bounded window, not just 404s: otherwise a controller that keeps
        // failing leaves the debugger "Starting" with live controls forever.
        if ((e instanceof ApiError && e.status === 404) || unconfirmedStart) {
          const pendingAttempt = replayStartAttemptRef.current
          if (
            pendingAttempt?.sessionId === activeReplaySessionId &&
            pendingAttempt.awaitingReconciliation &&
            pendingAttempt.notFoundCount < 4
          ) {
            // A client-selected ID can take a few polling intervals to become
            // visible after an ambiguous start response (for example through
            // a load balancer or HA replica). Do not declare it expired on the
            // first transient miss, but keep the retry window bounded.
            pendingAttempt.notFoundCount += 1
            return
          }
          debugMutationSequenceRef.current += 1
          activeConcurrencyModeRef.current = false
          setConcurrencyProgress(null)
          setActiveReplaySessionId(null)
          setBrowserReplaySession(prev => prev ? {
            ...prev,
            status: 'stopped',
            ...(prev.concurrency ? { concurrency: { ...prev.concurrency, progress: undefined } } : {}),
          } : null)
          setReplaying(false)
          const notStarted = unconfirmedStart && !(e instanceof ApiError && e.status === 404)
          setError(notStarted
            ? `The debugger could not be started: ${getErrorMessage(e, 'the controller did not respond')}. Start a new debug run to try again.`
            : 'Debugger session expired. Start a new debug run to continue.')
          if (notStarted) setDebuggerBottomTab('problems')
          setReplayActivity(prev => upsertReplayActivity(prev, {
            id: 'expired',
            kind: 'error',
            title: notStarted ? 'Debugger did not start' : 'Debugger session expired',
            detail: notStarted ? 'The controller could not confirm the debug session.' : 'The backend no longer has this debug session. Start a new run to continue.',
            timestamp: new Date().toISOString(),
            success: false,
          }))
          return
        }
        // Transient network/API errors retry on the next tick.
      } finally { inFlight = false }
    }
    void reconcile()
    const timer = window.setInterval(reconcile, 1200)
    return () => { cancelled = true; window.clearInterval(timer) }
  }, [activeReplaySessionId, replaying, replayStartPending, api, admitRuntimeSession, handleSessionHostLostError, invalidateRuntimeAuthority, runtimeRequest, setActiveReplaySessionId, setBrowserReplaySession, setConcurrencyProgress, setDebuggerBottomTab, setError, setExpandedReplayEvent, setReplayActivity, setReplayReport, setReplaying, replayResyncSignal])

  // Reconcile native browser replay sessions in ScriptEditor itself so workspace
  // switches away from Debug (which unmount BrowserReplayProgress) cannot strand
  // an in-progress run or drop a stopped/failed/completed terminal state.
  useEffect(() => {
    if (!nativeReplayRunning || !nativeReplaySessionId) return
    const sessionId = nativeReplaySessionId
    const scope = editorResourceScopeRef.current
    let cancelled = false
    let pollTimer: number | null = null
    const poll = async () => {
      if (cancelled || !nativeReplayRunningRef.current || nativeReplaySessionIdRef.current !== sessionId) return
      try {
        const encodedId = encodeURIComponent(sessionId)
        const response = api.getBrowserReplaySession
          ? await api.getBrowserReplaySession(encodedId)
          : await request<BrowserReplaySessionResponse>(`/browser-replay/sessions/${encodedId}`)
        if (cancelled || !editorMountedRef.current || editorResourceScopeRef.current !== scope) return
        if (!nativeReplayRunningRef.current || nativeReplaySessionIdRef.current !== sessionId) return
        nativeReplayNotFoundCountRef.current = 0
        const session = response?.session
        if (!session || session.id !== sessionId) return
        const pollEvidenceUnavailable = runtimeEvidenceUnavailable(session, session.report)
        if (pollEvidenceUnavailable) {
          nativeReplayEvidenceUnavailableRef.current = true
          setUnavailableRuntimeSessionId(sessionId)
        }
        const sessionReport = session.report && Array.isArray(session.report.events) ? session.report : null
        const terminalPhase: 'completed' | 'failed' | 'stopped' | null = session.status === 'completed'
          ? 'completed'
          : session.status === 'failed'
            ? 'failed'
            : session.status === 'stopped'
              ? 'stopped'
              : null
        const finalized = Boolean(session.completed_at) || sessionReport !== null
        const mergedEvents = adoptNativeReplayEvents(
          sessionReport ? sessionReport.events : session.events,
          Boolean(terminalPhase && finalized && (sessionReport || session.events?.length)),
        )
        if (terminalPhase && finalized) {
          finalizeNativeReplay(sessionId, {
            phase: terminalPhase,
            report: sessionReport,
            events: mergedEvents,
            sessionError: replaySessionFailureMessage(session, mergedEvents),
            runtimeEvidenceUnavailable: pollEvidenceUnavailable,
          })
          return
        }
        setBrowserReplaySession(prev => prev && prev.id === sessionId && !prev.completed_at ? {
          ...prev,
          status: session.status === 'paused' ? 'paused' : 'running',
          current_event_index: mergedEvents.length,
          current_event: session.current_event ?? mergedEvents[mergedEvents.length - 1],
          events: mergedEvents,
          runtime_evidence_unavailable: session.runtime_evidence_unavailable,
        } : prev)
        setReplayReport(prev => prev && !prev.completed_at && prev.replay_session_id === sessionId ? {
          ...prev,
          events: mergedEvents,
          success: mergedEvents.every(ev => ev.success),
          error: session.error || prev.error,
        } : prev)
      } catch (cause: unknown) {
        if (cancelled || !editorMountedRef.current || editorResourceScopeRef.current !== scope) return
        if (!nativeReplayRunningRef.current || nativeReplaySessionIdRef.current !== sessionId) return
        if (isSessionHostLostError(cause)) {
          finalizeNativeReplay(sessionId, {
            phase: 'failed',
            report: null,
            events: nativeReplayEventsRef.current.filter(Boolean),
            unavailable: true,
            sessionError: formatSessionHostLostMessage(cause, 'browser_replay'),
          })
          return
        }
        if (cause instanceof ApiError && cause.status === 404) {
          nativeReplayNotFoundCountRef.current += 1
          if (nativeReplayNotFoundCountRef.current > 4) {
            finalizeNativeReplay(sessionId, {
              phase: 'failed',
              report: null,
              events: nativeReplayEventsRef.current.filter(Boolean),
              unavailable: true,
              sessionError: 'Native browser replay session could not be confirmed.',
            })
            return
          }
        }
      }
      if (!cancelled && nativeReplayRunningRef.current && nativeReplaySessionIdRef.current === sessionId) {
        pollTimer = window.setTimeout(() => { void poll() }, 1200)
      }
    }
    void poll()
    return () => {
      cancelled = true
      if (pollTimer !== null) window.clearTimeout(pollTimer)
    }
  }, [adoptNativeReplayEvents, api, finalizeNativeReplay, nativeReplayRunning, nativeReplaySessionId, setBrowserReplaySession, setReplayReport, replayResyncSignal])

  const addParameter = (type = 'list') => {
    if (structuralEditBlocked()) return
    const liveScript = latestCommittedScriptRef.current
    const parameters = liveScript.parameters || []
    const name = ensureUniqueParameterName(`param_${parameters.length + 1}`, parameters)
    const created = pruneParameterForType(
      applyParameterTypeDefaults({ name, type, update: EMPTY_PARAMETER.update }, type),
      getCachedDslParameterCatalog() ?? FALLBACK_DSL_PARAMETER_CATALOG,
    )
    replaceScriptWithHistory({ ...liveScript, parameters: [...parameters, created] })
    setSelectedParameterIdx(parameters.length)
    setOpenDataEditor(null)
  }

  const createParameterFromDialog = ({ parameter, importedDataSource }: CreateParameterRequest) => {
    if (structuralEditBlocked()) return
    const liveScript = latestCommittedScriptRef.current
    const parameters = liveScript.parameters || []
    const requestedName = parameter.name?.trim() || `param_${parameters.length + 1}`
    const name = ensureUniqueParameterName(requestedName, parameters)
    const type = parameter.type || 'list'
    let nextSources = liveScript.data_sources || []
    let nextDataSourceName = parameter.data_source
    let nextDataEditorIdx: number | null = null

    if (importedDataSource) {
      const baseSourceName = sanitizeVarName(importedDataSource.name || 'dataset')
      let uniqueSourceName = baseSourceName
      let suffix = 2
      while (nextSources.some(source => source.name.toLowerCase() === uniqueSourceName.toLowerCase())) {
        uniqueSourceName = `${baseSourceName}_${suffix}`
        suffix += 1
      }
      const createdSource: DataSourceConfig = {
        ...EMPTY_DATA_SOURCE,
        ...importedDataSource,
        name: uniqueSourceName,
      }
      nextDataEditorIdx = nextSources.length
      nextSources = [...nextSources, createdSource]
      nextDataSourceName = uniqueSourceName
    } else if (nextDataSourceName) {
      nextDataEditorIdx = findDataSourceIndexByName(nextSources, nextDataSourceName)
    }

    const createdParameter: ParameterConfig = pruneParameterForType(
      { ...parameter, name, type, data_source: nextDataSourceName },
      getCachedDslParameterCatalog() ?? FALLBACK_DSL_PARAMETER_CATALOG,
    )

    replaceScriptWithHistory({
      ...liveScript,
      data_sources: nextSources,
      parameters: [...parameters, createdParameter],
    })
    setSelectedParameterIdx(parameters.length)
    setOpenDataEditor(nextDataEditorIdx)
  }

  const addParameterDataset = () => {
    if (structuralEditBlocked()) return
    const liveScript = latestCommittedScriptRef.current
    const sources = liveScript.data_sources || []
    let index = sources.length + 1
    while (sources.some(source => source.name.toLowerCase() === `dataset_${index}`)) index++
    replaceScriptWithHistory({ ...liveScript, data_sources: [...sources, { ...EMPTY_DATA_SOURCE, name: `dataset_${index}`, type: 'csv', first_row_header: true, inline_data: 'value\n' }] })
    setOpenDataEditor(sources.length)
  }

  const removeParameter = (name: string, targetIndex?: number) => {
    if (structuralEditBlocked()) return
    const liveScript = latestCommittedScriptRef.current
    const parameters = liveScript.parameters || []
    const index = targetIndex !== undefined && targetIndex >= 0 && targetIndex < parameters.length && parameters[targetIndex]?.name === name
      ? targetIndex
      : parameters.findIndex(parameter => parameter.name === name)
    if (index < 0) return
    const next = removeScriptParameter(liveScript, name, index)
    replaceScriptWithHistory(next)
    setFocusedDataField(null)
    const remaining = next.parameters || []
    const nextIndex = remaining.length ? Math.min(index, remaining.length - 1) : null
    setSelectedParameterIdx(nextIndex)
    setOpenDataEditor(nextIndex === null || !parameterReadsDataset(remaining[nextIndex]) ? null : findDataSourceIndexByName(next.data_sources, remaining[nextIndex].data_source))
    if (selectedOutlineParameterName === name && !remaining.some(parameter => parameter.name.trim().toLowerCase() === name.trim().toLowerCase())) {
      setSelectedOutlineParameterName(null)
    }
    setError('')
    setSuccess(`Deleted parameter ${name}. Undo structural edit restores it.`)
  }

  const removeDataSource = (name: string) => {
    if (structuralEditBlocked()) return
    const liveScript = latestCommittedScriptRef.current
    const sources = liveScript.data_sources || []
    const index = sources.findIndex(source => source.name === name)
    if (index < 0) return
    clearPendingParameterDataCellEdits()
    const next = removeScriptDataSource(liveScript, name)
    replaceScriptWithHistory(next)
    // Per-dataset history, editor mode and pending review are keyed by position.
    setFocusedDataField(null)
    setDataSourceHistory({})
    setDataEditorMode({})
    setDatasetChange(null)
    const remaining = next.data_sources || []
    setOpenDataEditor(remaining.length ? Math.min(index, remaining.length - 1) : null)
    setError('')
    setSuccess(`Deleted dataset ${name}. Undo structural edit restores it.`)
  }

  const commitParameterTableSwitch = (commit: ParameterTableSwitchCommit) => {
    if (structuralEditBlocked()) return
    replaceScriptWithHistory(commit.script)
    setOpenDataEditor(
      commit.targetSourceName
        ? findDataSourceIndexByName(commit.script.data_sources, commit.targetSourceName)
        : null,
    )
    setError('')
    if (commit.notice) setSuccess(commit.notice)
  }

  const updateParameterPatch = (idx: number, patch: Partial<Record<keyof ParameterConfig, unknown>>) => {
    if (structuralEditBlocked()) return
    const entries = Object.entries(patch)
    if (entries.length === 0) return
    const liveScript = latestCommittedScriptRef.current
    if (entries.length === 1 && entries[0][0] === 'name') {
      try {
        const next = renameScriptParameter(liveScript, idx, String(entries[0][1]))
        if (next.parameters?.[idx]?.name === liveScript.parameters?.[idx]?.name) return
        replaceScriptWithHistory(next)
        setSelectedOutlineParameterName(next.parameters?.[idx]?.name || null)
        setError('')
        setSuccess('Renamed parameter and updated all executable references. Undo is available.')
      } catch (error) { setError(error instanceof Error ? error.message : 'Unable to rename parameter.') }
      return
    }
    const sortedKey = entries.map(([field]) => field).sort().join(',')
    const coalesceEntry = pushCoalescedEditorHistory(`parameter:${idx}:${sortedKey}`, liveScript)
    setScript(prev => {
      const parameters = [...(prev.parameters || [])]
      const next = { ...(parameters[idx] || EMPTY_PARAMETER) } as Record<string, unknown>
      for (const [field, value] of entries) {
        if (value === undefined) delete next[field]
        else next[field] = value
      }
      parameters[idx] = next as unknown as ParameterConfig
      const updated = { ...prev, parameters }
      if (editCoalesceRef.current === coalesceEntry) coalesceEntry.after = updated
      return updated
    })
  }

  const updateParameter = (idx: number, field: keyof ParameterConfig, value: unknown) => {
    updateParameterPatch(idx, { [field]: value })
  }

  const upsertParameterFromActionEditor = ({ selectedText, requestedName, existingName, parameterType, typeConfig, reuseExisting }: ActionEditorParameterRequest): string => {
    if (structuralEditBlocked()) return ''
    const liveScript = latestCommittedScriptRef.current
    const normalizedExistingName = existingName ? sanitizeVarName(existingName) : ''
    const resolvedName = ensureUniqueParameterName(
      requestedName || selectedText,
      liveScript.parameters || [],
      normalizedExistingName || undefined,
    )
    const seedValue = (selectedText || '').trim()
    const builtin = isBuiltinParameterType(parameterType)
    const currentParameters = liveScript.parameters || []
    const existingIdx = normalizedExistingName
      ? currentParameters.findIndex(parameter => sanitizeVarName(parameter.name || '') === normalizedExistingName)
      : -1
    const byResolvedNameIdx = currentParameters.findIndex(parameter => sanitizeVarName(parameter.name || '') === resolvedName)
    const selectedIdx = existingIdx >= 0 ? existingIdx : byResolvedNameIdx >= 0 ? byResolvedNameIdx : currentParameters.length

    if (reuseExisting && selectedIdx < currentParameters.length) {
      openCenterTab('parameter-data')
      setNarrowAuthorPane('editor')
      setSelectedParameterIdx(selectedIdx)
      setError('')
      setSuccess(`Inserted existing parameter ${currentParameters[selectedIdx].name || resolvedName}.`)
      return currentParameters[selectedIdx].name || resolvedName
    }

    if (builtin) {
      const request = requestedName || selectedText
      const resolved = resolveBuiltinParameterRequest(currentParameters, request, parameterType!, typeConfig)
      if (!resolved.reused) setScript(prev => ({ ...prev, parameters: resolveBuiltinParameterRequest(prev.parameters || [], request, parameterType!, typeConfig).parameters }))
      openCenterTab('parameter-data')
      setNarrowAuthorPane('editor')
      setSelectedParameterIdx(resolved.index)
      setError('')
      setSuccess(resolved.reused
        ? `Parameter ${resolved.name} already exists as a ${resolved.existingType} parameter. Its type was not changed; the existing parameter was inserted.`
        : `Created parameter ${resolved.name}.`)
      return resolved.name
    }

    setScript(prev => {
      const parameters = [...(prev.parameters || [])]
      const existingIdx = normalizedExistingName
        ? parameters.findIndex(parameter => sanitizeVarName(parameter.name || '') === normalizedExistingName)
        : -1
      const byResolvedNameIdx = parameters.findIndex(parameter => sanitizeVarName(parameter.name || '') === resolvedName)
      const targetIdx = existingIdx >= 0 ? existingIdx : byResolvedNameIdx

      if (targetIdx >= 0) {
        const current = { ...(parameters[targetIdx] || EMPTY_PARAMETER) }
        const nextParameter: ParameterConfig = {
          ...current,
          name: resolvedName,
          type: current.type || 'list',
          update: current.update || 'each_iteration',
        }
        if (nextParameter.type === 'list') {
          const values = [...(nextParameter.values || [])]
          if (seedValue && !values.includes(seedValue)) values.unshift(seedValue)
          nextParameter.values = values
        }
        parameters[targetIdx] = nextParameter
      } else {
        parameters.push({
          ...EMPTY_PARAMETER,
          name: resolvedName,
          type: 'list',
          update: 'each_iteration',
          values: seedValue ? [seedValue] : [],
        })
      }

      return { ...prev, parameters }
    })

    openCenterTab('parameter-data')
    setNarrowAuthorPane('editor')
    setSelectedParameterIdx(selectedIdx)
    setError('')
    setSuccess(existingName ? `Updated parameter ${resolvedName}.` : `Created parameter ${resolvedName}.`)
    return resolvedName
  }

  const beginParameterEditFromActionEditor = (draft: ActionEditorParameterDraft) => {
    setFocusedDataField(null)
    setPendingParameterDraft(draft)
    openCenterTab('parameter-data')
    setNarrowAuthorPane('editor')
    setError('')
  }

  const applyJsonParameterDraft = (draft: ActionEditorParameterDraft) => {
    const activeJsonText = resolveActiveJsonText()
    if (activeJsonText.slice(draft.start, draft.end) !== draft.selectedText) {
      setError('The script JSON changed since this selection was made. Re-select the value to parameterize.')
      setPendingParameterDraft(null)
      return
    }

    const parsed = parseScriptJsonDraft(activeJsonText)
    if (!parsed.ok) {
      setError(parsed.message)
      setDebuggerBottomTab('problems')
      return
    }

    const parameters = [...(parsed.script.parameters || [])]
    const normalizedExisting = draft.existingName ? sanitizeVarName(draft.existingName) : ''
    let resolvedName = ensureUniqueParameterName(
      draft.requestedName || draft.seedValue,
      parameters,
      normalizedExisting || undefined,
    )
    const seedValue = (draft.seedValue || '').trim()
    const existingIdx = normalizedExisting
      ? parameters.findIndex(parameter => sanitizeVarName(parameter.name || '') === normalizedExisting)
      : -1
    const byResolvedNameIdx = parameters.findIndex(parameter => sanitizeVarName(parameter.name || '') === resolvedName)
    const targetIdx = existingIdx >= 0 ? existingIdx : byResolvedNameIdx

    const builtin = isBuiltinParameterType(draft.parameterType)

    let paramIdx: number
    let reusedExistingType: string | null = null
    if (draft.reuseExisting) {
      if (targetIdx < 0) {
        setError(`Parameter ${draft.requestedName || draft.existingName || 'selection'} could not be found.`)
        return
      }
      resolvedName = parameters[targetIdx].name || resolvedName
      paramIdx = targetIdx
    } else if (builtin) {
      const resolved = resolveBuiltinParameterRequest(parameters, draft.requestedName || draft.seedValue, draft.parameterType!, draft.typeConfig)
      if (!resolved.reused) parameters.push(resolved.parameters[resolved.parameters.length - 1])
      resolvedName = resolved.name
      paramIdx = resolved.index
      reusedExistingType = resolved.reused ? resolved.existingType || 'list' : null
    } else if (targetIdx >= 0) {
      const current = { ...(parameters[targetIdx] || EMPTY_PARAMETER) }
      const nextParameter: ParameterConfig = {
        ...current,
        name: resolvedName,
        type: current.type || 'list',
        update: current.update || 'each_iteration',
      }
      if (nextParameter.type === 'list') {
        const values = [...(nextParameter.values || [])]
        if (seedValue && !values.includes(seedValue)) values.unshift(seedValue)
        nextParameter.values = values
      }
      parameters[targetIdx] = nextParameter
      paramIdx = targetIdx
    } else {
      parameters.push({
        ...EMPTY_PARAMETER,
        name: resolvedName,
        type: 'list',
        update: 'each_iteration',
        values: seedValue ? [seedValue] : [],
      })
      paramIdx = parameters.length - 1
    }

    const replacement = `{{param.${resolvedName}}}`
    const rawRanges = [{ from: draft.start, to: draft.end }, ...(draft.replacementRanges || [])]
    const ranges = Array.from(
      new Map(rawRanges.map(range => [`${range.from}:${range.to}`, range])).values(),
    ).sort((left, right) => left.from - right.from)
    const invalidRange = ranges.find(range =>
      range.from < 0 ||
      range.to > activeJsonText.length ||
      range.from >= range.to ||
      activeJsonText.slice(range.from, range.to) !== draft.selectedText,
    )
    if (invalidRange) {
      setError('The script JSON changed since matching occurrences were reviewed. Re-select the value to parameterize.')
      setPendingParameterDraft(null)
      setJsonOccurrenceReview(null)
      return
    }
    let nextText = activeJsonText
    ranges
      .slice()
      .sort((left, right) => right.from - left.from)
      .forEach(range => {
        nextText = `${nextText.slice(0, range.from)}${replacement}${nextText.slice(range.to)}`
      })
    const parsedNext = parseScriptJsonDraft(nextText)
    if (!parsedNext.ok) {
      setError(parsedNext.message)
      setDebuggerBottomTab('problems')
      return
    }
    const nextScript: ScriptData = { ...parsedNext.script, parameters }

    pushEditorHistory(latestCommittedScriptRef.current)
    const occurrenceMessage = ranges.length > 1 ? ` Replaced ${ranges.length} occurrences.` : ''
    commitJsonDraft(
      nextScript,
      draft.reuseExisting
        ? `Inserted existing parameter ${resolvedName}.${occurrenceMessage}`
        : reusedExistingType
          ? `Parameter ${resolvedName} already exists as a ${reusedExistingType} parameter. Its type was not changed; the existing parameter was inserted.${occurrenceMessage}`
          : builtin
            ? `Created parameter ${resolvedName}.${occurrenceMessage}`
            : `${draft.existingName ? 'Updated' : 'Created'} parameter ${resolvedName}.${occurrenceMessage}`,
    )
    setPendingParameterDraft(null)
    setJsonOccurrenceReview(null)
    setExistingParameterChoice(null)
    setFocusParameterIdx(paramIdx)
    openCenterTab('parameter-data')
    setNarrowAuthorPane('editor')
  }

  const applyParameterDraft = (draft: ActionEditorParameterDraft) => {
    if (draft.source === 'json') {
      applyJsonParameterDraft(draft)
      return
    }
    if (structuralEditBlocked()) return

    pushEditorHistory(latestCommittedScriptRef.current)
    const phase = draft.phase || 'action'
    const name = upsertParameterFromActionEditor({
      selectedText: draft.seedValue,
      requestedName: draft.requestedName,
      existingName: draft.existingName,
      parameterType: draft.parameterType,
      typeConfig: draft.typeConfig,
      reuseExisting: draft.reuseExisting,
    })
    const key = `${phase}:${draft.actionIndex}${draft.stepPath?.length ? `#${draft.stepPath.join('/')}` : ''}`
    const action = resolveAuthorJsonScopeByKey(latestCommittedScriptRef.current, key)?.action
    if (action) {
      const body = action.body || ''
      const replacement = `{{param.${name}}}`
      const nextBody = `${body.slice(0, draft.start)}${replacement}${body.slice(draft.end)}`
      updatePhaseActionList(phase, actions => {
        actions[draft.actionIndex] = updateNestedAction(actions[draft.actionIndex], draft.stepPath, leaf => ({ ...leaf, body: nextBody }))
        return actions
      })
    }
    setPendingParameterDraft(null)
  }

  const applyPendingParameterDraft = () => {
    if (pendingParameterDraft) applyParameterDraft(pendingParameterDraft)
  }

  // Opens the Parameterize choice dialog (File vs Built-in Function) for a fresh selection.
  const openParameterizeChoice = (draft: ActionEditorParameterDraft) => {
    setParameterizeChoice(draft)
    setExistingParameterChoice(null)
    setJsonOccurrenceReview(null)
    setError('')
  }

  const openExistingParameterChoice = (draft: ActionEditorParameterDraft) => {
    setExistingParameterChoice(draft)
    setParameterizeChoice(null)
    setJsonOccurrenceReview(null)
    setError('')
  }

  const openJsonOccurrenceReview = (draft: ActionEditorParameterDraft) => {
    if (draft.source !== 'json') {
      openParameterizeChoice(draft)
      return
    }
    const activeJsonText = resolveActiveJsonText()
    if (activeJsonText.slice(draft.start, draft.end) !== draft.selectedText) {
      setError('The script JSON changed since this selection was made. Re-select the value to parameterize.')
      return
    }
    const occurrences = findJsonStringOccurrences(activeJsonText, draft.selectedText, { from: draft.start, to: draft.end })
      .filter(occurrence =>
        !occurrence.path.startsWith('$.parameters') &&
        !occurrence.path.startsWith('$.script.parameters') &&
        !occurrence.path.startsWith('$.data_sources') &&
        !occurrence.path.startsWith('$.script.data_sources'),
      )
    setJsonOccurrenceReview({ draft, occurrences })
    setExistingParameterChoice(null)
    setParameterizeChoice(null)
    setError('')
  }

  // "File / data" branch: fall back to the existing inline-value flow in the Parameter Data tab.
  const chooseParameterizeFile = () => {
    if (!parameterizeChoice) return
    const draft = parameterizeChoice
    setParameterizeChoice(null)
    beginParameterEditFromActionEditor(draft)
  }

  // "Built-in function" branch: create a runtime-generated parameter of the chosen type and
  // insert its {{param.NAME}} token immediately.
  const confirmBuiltinParameterize = (name: string, type: string, typeConfig: Partial<ParameterConfig>) => {
    if (!parameterizeChoice) return
    const draft: ActionEditorParameterDraft = {
      ...parameterizeChoice,
      requestedName: name,
      parameterType: type,
      typeConfig,
    }
    setParameterizeChoice(null)
    applyParameterDraft(draft)
  }

  const applyExistingParameterChoice = (parameterName: string, replacementRanges: Array<{ from: number; to: number }> = []) => {
    const draft = existingParameterChoice || jsonOccurrenceReview?.draft
    if (!draft || !parameterName.trim()) return
    const parameter = (currentDraftScript.parameters || []).find(candidate =>
      sanitizeVarName(candidate.name || '') === sanitizeVarName(parameterName),
    )
    if (!parameter?.name) {
      setError(`Parameter ${parameterName} could not be found.`)
      return
    }
    applyParameterDraft({
      ...draft,
      existingName: parameter.name,
      requestedName: parameter.name,
      seedValue: draft.seedValue,
      replacementRanges,
      reuseExisting: true,
    })
  }

  const createParameterFromOccurrenceReview = (replacementRanges: Array<{ from: number; to: number }>) => {
    if (!jsonOccurrenceReview) return
    setParameterizeChoice({
      ...jsonOccurrenceReview.draft,
      replacementRanges,
    })
    setJsonOccurrenceReview(null)
    setExistingParameterChoice(null)
  }

  const updatePendingParameterDraftName = (value: string) => {
    setPendingParameterDraft(prev => (prev ? { ...prev, requestedName: sanitizeVarName(value) } : prev))
  }

  const updatePendingParameterDraftValue = (value: string) => {
    setPendingParameterDraft(prev => (prev ? { ...prev, seedValue: value } : prev))
  }

  const clearPendingParameterDraft = () => {
    setPendingParameterDraft(null)
  }

  const {
    selectionState: jsonParameterSelection,
    openSelectionMenu: openJsonParameterSelectionMenu,
    openParameterEditor: openJsonParameterEditor,
    openExistingParameterChooser: openJsonExistingParameterChooser,
    openOccurrenceReview: openJsonParameterOccurrenceReview,
  } = useJsonParameterMenu({
    parameters: currentDraftScript.parameters || [],
    onBeginParameterEdit: openParameterizeChoice,
    onChooseExistingParameter: openExistingParameterChoice,
    onReviewOccurrences: openJsonOccurrenceReview,
  })

  const toggleDataEditorModeAt = (idx: number) => {
    setDataEditorMode(prev => ({ ...prev, [idx]: (prev[idx] || 'grid') === 'grid' ? 'raw' : 'grid' }))
  }

  const mutateDataSource = (idx: number, mutator: (current: DataSourceConfig) => DataSourceConfig, recordHistory = true): boolean => {
    const liveSource = currentAuthoringSourceRef.current
    if (liveSource.invalid) {
      setError('Fix invalid Script JSON before changing datasets.')
      return false
    }
    const liveScript = latestCommittedScriptRef.current
    const source = liveScript.data_sources?.[idx]
    if (!source) return false
    let mappedJsonIdx: number | undefined
    if (liveSource.jsonDirty) {
      const { prevToNext, unchangedNext } = alignDataSourceSnapshots(liveScript.data_sources, liveSource.script.data_sources)
      const candidateIdx = prevToNext.get(idx)
      if (candidateIdx === undefined || !unchangedNext.has(candidateIdx)) {
        setError('Apply or discard your Script JSON dataset edits before editing this dataset.')
        return false
      }
      mappedJsonIdx = candidateIdx
    }
    const proposed = mutator(cloneDataSource(source))
    try {
      validateDatasetReplacement(liveScript, idx, proposed)
      if (liveSource.jsonDirty && mappedJsonIdx !== undefined) {
        validateDatasetReplacement(liveSource.script, mappedJsonIdx, proposed)
      }
    } catch (error) {
      setError(error instanceof Error ? error.message : 'Unable to change dataset.')
      return false
    }
    editCoalesceRef.current = null
    if (recordHistory) setDataSourceHistory(history => {
      const entry = history[idx] || { past: [], future: [] }
      return { ...history, [idx]: { past: [...entry.past, cloneDataSource(source)].slice(-100), future: [] } }
    })
    setScript(prev => ({ ...prev, data_sources: prev.data_sources?.map((item, index) => index === idx ? proposed : item) }))
    if (liveSource.jsonDirty && mappedJsonIdx !== undefined) {
      const nextJsonScript: ScriptData = {
        ...liveSource.script,
        data_sources: liveSource.script.data_sources?.map((item, index) => index === mappedJsonIdx ? proposed : item),
      }
      const nextJsonText = formatScriptJsonCached(nextJsonScript)
      const stillDirty = nextJsonText !== formatScriptJsonCached(latestCommittedScriptRef.current)
      syncLiveJsonInputsRef.current?.({
        script: latestCommittedScriptRef.current,
        jsonText: nextJsonText,
        jsonDirty: stillDirty,
        parsedScript: stillDirty ? nextJsonScript : undefined,
      })
      setJsonText(nextJsonText)
      setJsonDirty(stillDirty)
    }
    setError('')
    return true
  }

  const updateDataSource = (idx: number, field: keyof DataSourceConfig, value: unknown) => {
    proposeDatasetChange(
      idx,
      current => reconcileDatasetPropertyEdit(current, field, value),
      'Review dataset format or raw data change',
    )
  }

  const replaceDataSourceWithReview = (
    idx: number,
    next: DataSourceConfig,
    _trackHistory?: boolean,
    validationError?: string,
  ) => {
    proposeDatasetChange(idx, () => cloneDataSource(next), 'Review dataset format or raw data change', validationError)
  }

  const clearRawDraftForNames = (...names: Array<string | undefined>) => {
    const keys = names.map(name => (name ? rawDraftKey(name) : '')).filter(Boolean)
    if (keys.length === 0) return
    setParameterRawDrafts(prev => {
      if (!keys.some(key => key in prev)) return prev
      const next = { ...prev }
      keys.forEach(key => { delete next[key] })
      return next
    })
  }

  const undoDataSource = (idx: number): boolean => {
    const entry = latestStateRef.current.parametersData.dataSourceHistory[idx]
    const source = latestCommittedScriptRef.current.data_sources?.[idx]
    if (!source || !entry?.past.length) return false
    const targetSnapshot = entry.past[entry.past.length - 1]
    if (!mutateDataSource(idx, () => cloneDataSource(targetSnapshot), false)) return false
    clearPendingCellEditsFor(idx)
    clearRawDraftForNames(source.name, targetSnapshot.name)
    setDataSourceHistory(history => {
      const currentEntry = history[idx] || entry
      return { ...history, [idx]: { past: currentEntry.past.slice(0, -1), future: [cloneDataSource(source), ...currentEntry.future].slice(0, 100) } }
    })
    return true
  }

  const redoDataSource = (idx: number): boolean => {
    const entry = latestStateRef.current.parametersData.dataSourceHistory[idx]
    const source = latestCommittedScriptRef.current.data_sources?.[idx]
    if (!source || !entry?.future.length) return false
    const targetSnapshot = entry.future[0]
    if (!mutateDataSource(idx, () => cloneDataSource(targetSnapshot), false)) return false
    clearPendingCellEditsFor(idx)
    clearRawDraftForNames(source.name, targetSnapshot.name)
    setDataSourceHistory(history => {
      const currentEntry = history[idx] || entry
      return { ...history, [idx]: { past: [...currentEntry.past, cloneDataSource(source)].slice(-100), future: currentEntry.future.slice(1) } }
    })
    return true
  }

  const proposeDatasetChange = (
    index: number,
    mutate: (source: DataSourceConfig) => DataSourceConfig,
    title = 'Review dataset transformation',
    validationError?: string,
  ) => {
    const before = latestCommittedScriptRef.current.data_sources?.[index]
    if (!before) return
    setDatasetChange({ index, before: cloneDataSource(before), after: mutate(cloneDataSource(before)), title, validationError })
  }
  const datasetChangeError = (() => {
    if (!datasetChange) return ''
    const liveScript = latestCommittedScriptRef.current
    if (JSON.stringify(liveScript.data_sources?.[datasetChange.index]) !== JSON.stringify(datasetChange.before)) return 'The dataset changed while this review was open. Cancel and prepare the change again.'
    if (datasetChange.validationError) return datasetChange.validationError
    try { validateDatasetReplacement(liveScript, datasetChange.index, datasetChange.after); return '' }
    catch (error) { return error instanceof Error ? error.message : 'Dataset change is invalid.' }
  })()
  const applyDatasetChange = () => {
    if (!datasetChange || datasetChangeError) return
    if (currentAuthoringSourceRef.current.jsonDirty || currentAuthoringSourceRef.current.invalid) {
      setError('Apply or reset your Source changes first, then apply the dataset change.')
      return
    }
    clearPendingCellEditsFor(datasetChange.index)
    const beforeKey = datasetChange.before.name ? rawDraftKey(datasetChange.before.name) : ''
    const afterKey = datasetChange.after.name ? rawDraftKey(datasetChange.after.name) : ''
    setParameterRawDrafts(prev => {
      if ((!beforeKey || !(beforeKey in prev)) && (!afterKey || !(afterKey in prev))) return prev
      const next = { ...prev }
      if (beforeKey) delete next[beforeKey]
      if (afterKey) delete next[afterKey]
      return next
    })
    const liveScript = latestCommittedScriptRef.current
    const sources = [...(liveScript.data_sources || [])]
    sources[datasetChange.index] = datasetChange.after
    replaceScriptWithHistory({ ...liveScript, data_sources: sources })
    setDataSourceHistory({})
    setDatasetChange(null)
    setError('')
    setSuccess('Applied dataset change. Undo structural edit restores the previous source.')
  }

  const importDataSourceFile = async (idx: number, file: File | null) => {
    if (!file) return
    if (file.size > 8 * 1024 * 1024) { setError('Inline dataset imports are limited to 8 MB.'); return }
    const before = latestCommittedScriptRef.current.data_sources?.[idx]
    if (!before) return
    try {
      const text = await file.text()
      const imported: DataSourceConfig = { ...cloneDataSource(before), inline_data: text, path: undefined, storage_ref: undefined, staged_asset: undefined }
      delete imported.column_row_counts
      setDatasetChange({ index: idx, before: cloneDataSource(before), after: imported, title: `Import ${file.name}` })
      setError('')
    } catch {
      setError('Failed to import parameter file')
    }
  }

  const exportDataSourceFile = async (source: DataSourceConfig, idx: number) => {
    const content = source.inline_data || ''
    if (!content.trim()) {
      setError('No inline parameter data to export for this source')
      return
    }
    const base = (source.name || `source_${idx + 1}`).replace(/[^a-zA-Z0-9_-]+/g, '_')
    const type = (source.type || 'csv').trim().toLowerCase()
    const ext = type === 'dat' || type === 'jsonl' ? type : 'csv'
    await exportGeneratedTextFile(content, `${base}.${ext}`, `Exported ${base}.${ext}`)
  }

  const mergeParameterSourceFiles = () => {
    if (structuralEditBlocked()) return
    const liveScript = latestCommittedScriptRef.current
    const hasPendingDatasetEdits = (liveScript.data_sources || []).some(
      (ds, idx) => hasUnreviewedRawDraft(ds, parameterRawDrafts) || hasPendingCellEditsFor(idx),
    )
    if (hasPendingDatasetEdits || datasetChange !== null) {
      setError('Apply or discard the data edits not applied yet before merging datasets.')
      return
    }
    const merge = buildMergedParameterSourceScript(liveScript)
    if (!merge) {
      setError('Merge requires at least two compatible inline .dat or .csv sources with matching strategies and no unbound or directly referenced columns.')
      return
    }

    clearPendingParameterDataCellEdits()
    setParameterRawDrafts(prev => pruneDatasetRawDrafts(prev, merge.script.data_sources))
    setFocusedDataField(null)
    setDatasetChange(null)
    replaceScriptWithHistory(merge.script)
    setOpenDataEditor(merge.mergedSourceIndex)
    setDataSourceHistory({})
    setDataEditorMode({ [merge.mergedSourceIndex]: 'grid' })
    setError('')
    setSuccess(`Merged ${merge.sourceCount} parameter source files into ${merge.mergedSourceName}. Save Script to make this file change persist.`)
  }

  const renderResourceScopeVersion = editorResourceScopeVersionRef.current
  const renderSourceDatasetGenerations: Record<number, number> = {}
  ;(script.data_sources || []).forEach((_, idx) => {
    renderSourceDatasetGenerations[idx] = getDatasetGenerationFor(idx)
  })
  const updateDataCell = (sourceIdx: number, rowIdx: number, colIdx: number, value: string): boolean => {
    if (
      renderResourceScopeVersion !== editorResourceScopeVersionRef.current
      || (renderSourceDatasetGenerations[sourceIdx] ?? getDatasetGenerationFor(sourceIdx)) !== getDatasetGenerationFor(sourceIdx)
    ) {
      return false
    }
    const source = (latestCommittedScriptRef.current.data_sources || [])[sourceIdx]
    if (!source) return false
    const parsed = parseInlineData(source)
    const { columns, rows } = parsed
    const counts = source.column_row_counts ? effectiveColumnRowCounts(source, parsed) : undefined
    const nextRows = rows.map(row => [...row])
    if (counts) blankInactiveColumnCells(nextRows, counts)
    while (nextRows.length <= rowIdx) nextRows.push(Array(columns.length).fill(''))
    while (nextRows[rowIdx].length < columns.length) nextRows[rowIdx].push('')
    nextRows[rowIdx][colIdx] = value
    if (counts && colIdx >= 0 && colIdx < counts.length) {
      counts[colIdx] = Math.max(counts[colIdx], rowIdx + 1)
    }
    const trimmedRows = counts
      ? nextRows.slice(0, counts.reduce((max, count) => Math.max(max, count), 0))
      : nextRows
    const ok = mutateDataSource(sourceIdx, current => withInlineDataRows(current, columns, trimmedRows, counts))
    if (ok) {
      const key = parameterDataCellEditKey({ sourceIndex: sourceIdx, rowIndex: rowIdx, columnIndex: colIdx })
      const edits = pendingParameterDataCellEditsRef.current
      if (edits.get(key)?.value === value) {
        edits.delete(key)
        pendingParameterDataCellEditOwnersRef.current.delete(key)
        parameterDataEditGenerationRef.current += 1
        setPendingParameterDataCellEditCount(edits.size)
        setPendingParameterDataCellEditRevision(rev => rev + 1)
      }
    }
    return ok
  }

  const updateDataColumnName = (sourceIdx: number, colIdx: number, value: string): boolean | string => {
    if (currentAuthoringSourceRef.current.jsonDirty || currentAuthoringSourceRef.current.invalid) {
      const message = 'Apply or reset your Source changes first, then rename the column.'
      setError(message)
      return message
    }
    try {
      const renamed = renameDatasetColumn(latestCommittedScriptRef.current, sourceIdx, colIdx, value)
      clearPendingCellEditsFor(sourceIdx)
      replaceScriptWithHistory(renamed)
      setDataSourceHistory({})
      setError('')
      setSuccess('Renamed column and updated parameter mappings and executable references. Undo is available.')
      return true
    } catch (error) {
      const message = error instanceof Error ? error.message : 'Unable to rename column.'
      setError(message)
      return message
    }
  }

  const addDataRow = (sourceIdx: number, focusedColumnIndexes?: number[]) => {
    if (!(latestCommittedScriptRef.current.data_sources || [])[sourceIdx]) return
    mutateDataSource(sourceIdx, current => addInlineDataRow(current, focusedColumnIndexes))
  }

  const removeDataRow = (sourceIdx: number, rowIdx: number, focusedColumnIndexes?: number[]): boolean => {
    if (!(latestCommittedScriptRef.current.data_sources || [])[sourceIdx]) return false
    if (!mutateDataSource(sourceIdx, current => removeInlineDataRow(current, rowIdx, focusedColumnIndexes))) return false
    clearPendingCellEditsFor(sourceIdx)
    return true
  }

  const pasteDataCells = (sourceIdx: number, paste: DataGridPaste, focusedColumnIndexes?: number[]): boolean => {
    const sourceBefore = (latestCommittedScriptRef.current.data_sources || [])[sourceIdx]
    if (!sourceBefore) return false
    const updated = mutateDataSource(sourceIdx, current => pasteInlineDataCells(current, paste, focusedColumnIndexes))
    if (updated && pendingParameterDataCellEditsRef.current.size > 0) {
      const parsedBefore = parseInlineData(sourceBefore)
      const { columns, rows } = parsedBefore
      const focused = (focusedColumnIndexes || []).filter(colIdx => colIdx >= 0 && colIdx < columns.length)
      const counts = (sourceBefore.column_row_counts || focused.length > 0)
        ? effectiveColumnRowCounts(sourceBefore, parsedBefore)
        : undefined
      const pasteBaseRow = focused.length > 0
        ? focused.reduce((max, colIdx) => Math.max(max, counts?.[colIdx] ?? 0), 0)
        : counts
          ? (counts.length > 0 ? Math.max(...counts) : rows.length)
          : rows.length
      const edits = pendingParameterDataCellEditsRef.current
      const owners = pendingParameterDataCellEditOwnersRef.current
      let removed = false
      for (const change of paste.changes) {
        const parsedRowIdx = Number(change.row.id)
        const rowIdx = Number.isInteger(parsedRowIdx) && parsedRowIdx >= 0 ? parsedRowIdx : change.rowIndex
        const parsedColIdx = Number(change.column)
        const colIdx = Number.isInteger(parsedColIdx) && parsedColIdx >= 0 ? parsedColIdx : change.columnIndex
        if (rowIdx < 0 || colIdx < 0 || colIdx >= columns.length) continue
        const key = parameterDataCellEditKey({ sourceIndex: sourceIdx, rowIndex: rowIdx, columnIndex: colIdx })
        owners.delete(key)
        if (edits.delete(key)) {
          removed = true
        }
      }
      paste.added.forEach((addedRow, addedIdx) => {
        const targetRowIdx = pasteBaseRow + addedIdx
        columns.forEach((_, colIdx) => {
          if (Object.prototype.hasOwnProperty.call(addedRow, String(colIdx))) {
            const key = parameterDataCellEditKey({ sourceIndex: sourceIdx, rowIndex: targetRowIdx, columnIndex: colIdx })
            owners.delete(key)
            if (edits.delete(key)) {
              removed = true
            }
          }
        })
      })
      if (removed) {
        parameterDataEditGenerationRef.current += 1
        setPendingParameterDataCellEditCount(edits.size)
        setPendingParameterDataCellEditRevision(rev => rev + 1)
      }
    }
    return updated
  }

  const addDataColumn = (sourceIdx: number) => {
    const source = (latestCommittedScriptRef.current.data_sources || [])[sourceIdx]
    if (!source) return
    const parsed = parseInlineData(source)
    const { columns, rows } = parsed
    const nextColumns = [...columns, `col_${columns.length + 1}`]
    const counts = source.column_row_counts ? [...effectiveColumnRowCounts(source, parsed), 0] : undefined
    const maxRemaining = counts ? counts.reduce((max, count) => Math.max(max, count), 0) : rows.length
    const nextRows = rows.slice(0, maxRemaining).map(row => [...row, ''])
    if (counts) blankInactiveColumnCells(nextRows, counts)
    mutateDataSource(sourceIdx, current => ({
      ...withInlineDataRows(current, nextColumns, nextRows, counts),
      columns: !hasHeaderRow(current) ? nextColumns : [],
    }))
  }

  const removeDataColumn = (sourceIdx: number, colIdx: number) => {
    const source = (latestCommittedScriptRef.current.data_sources || [])[sourceIdx]
    if (!source) return
    const parsed = parseInlineData(source)
    const { columns, rows } = parsed
    if (columns.length <= 1) return
    const nextColumns = columns.filter((_, idx) => idx !== colIdx)
    const counts = source.column_row_counts
      ? effectiveColumnRowCounts(source, parsed).filter((_, idx) => idx !== colIdx)
      : undefined
    const rawNextRows = rows.map(row => row.filter((_, idx) => idx !== colIdx))
    const maxRemaining = counts ? counts.reduce((max, count) => Math.max(max, count), 0) : rawNextRows.length
    const nextRows = counts ? rawNextRows.slice(0, maxRemaining) : rawNextRows
    if (counts) blankInactiveColumnCells(nextRows, counts)
    proposeDatasetChange(sourceIdx, current => ({
      ...withInlineDataRows(current, nextColumns, nextRows, counts),
      columns: !hasHeaderRow(current) ? nextColumns : [],
    }))
  }

  const applyHeaderFix = (sourceIdx: number, transform: (cols: string[]) => string[], padRows = false) => {
    const source = (latestCommittedScriptRef.current.data_sources || [])[sourceIdx]
    if (!source) return
    const parsed = parseInlineData(source)
    const fixedColumns = transform(parsed.columns)
    const counts = source.column_row_counts ? effectiveColumnRowCounts(source, parsed) : undefined
    const maxRemaining = counts ? counts.reduce((max, count) => Math.max(max, count), 0) : parsed.rows.length
    const fixedRows = parsed.rows.slice(0, maxRemaining).map(row => {
      const next = [...row]
      if (!padRows) return next
      while (next.length < fixedColumns.length) next.push('')
      return next.slice(0, fixedColumns.length)
    })
    if (counts) blankInactiveColumnCells(fixedRows, counts)
    proposeDatasetChange(sourceIdx, current => ({
      ...withInlineDataRows(current, fixedColumns, fixedRows, counts),
      columns: !hasHeaderRow(current) ? fixedColumns : [],
    }))
  }
  const autoFixDataSource = (sourceIdx: number) => applyHeaderFix(sourceIdx, normalizeHeaders, true)
  const applyFillHeaders = (sourceIdx: number) => applyHeaderFix(sourceIdx, fillEmptyHeaders)
  const applyDedupeHeaders = (sourceIdx: number) => applyHeaderFix(sourceIdx, dedupeHeaders)

  const applyNormalizeRows = (sourceIdx: number) => {
    const source = (latestCommittedScriptRef.current.data_sources || [])[sourceIdx]
    if (!source) return
    const parsed = parseInlineData(source)
    const counts = source.column_row_counts ? effectiveColumnRowCounts(source, parsed) : undefined
    const maxRemaining = counts ? counts.reduce((max, count) => Math.max(max, count), 0) : parsed.rows.length
    const fixedRows = parsed.rows.slice(0, maxRemaining).map(row => {
      const next = [...row]
      while (next.length < parsed.columns.length) next.push('')
      return next.slice(0, parsed.columns.length)
    })
    if (counts) blankInactiveColumnCells(fixedRows, counts)
    proposeDatasetChange(sourceIdx, current => ({
      ...withInlineDataRows(current, parsed.columns, fixedRows, counts),
      columns: !hasHeaderRow(current) ? parsed.columns : [],
    }))
  }

  const selectAutoParameterCandidate = (candidateId: string, occurrenceIndex = 0) => {
    setActiveAutoParameterCandidateId(candidateId)
    setActiveAutoParameterOccurrenceIndex(occurrenceIndex)
    setSelectedOutlineParameterName(null)
    setAuthorCodeFocus(null)
    setAuthorCompanionMode('primary')
    setScriptJsonSidebarTab('auto-params')
    setAuthorRightSidebarCollapsed(false)
    openCenterTab(SCRIPT_JSON_TAB_ID)
    setNarrowAuthorPane('editor')
  }

  const moveAutoParameterOccurrence = (delta: number) => {
    if (!activeAutoParameterCandidate) return
    setSelectedOutlineParameterName(null)
    setAuthorCodeFocus(null)
    setAuthorRightSidebarCollapsed(false)
    setActiveAutoParameterOccurrenceIndex(index => normalizeOccurrenceIndex(activeAutoParameterCandidate.occurrences.length, index + delta))
  }

  const scanForAutoParameters = () => {
    let sourceScript = latestCommittedScriptRef.current
    if (currentAuthoringSourceRef.current.jsonDirty || currentAuthoringSourceRef.current.invalid) {
      const parsed = parseScriptJsonDraft(currentAuthoringSourceRef.current.jsonText)
      if (!parsed.ok) {
        setParameterCandidates([])
        setActiveAutoParameterCandidateId(null)
        setActiveAutoParameterOccurrenceIndex(0)
        setAuthorCompanionMode('primary')
        setScriptJsonSidebarTab(SCRIPT_JSON_DEFAULT_COMPANION_TAB)
        setError(parsed.message)
        setSuccess('')
        setDebuggerBottomTab('problems')
        openCenterTab(SCRIPT_JSON_TAB_ID)
        setNarrowAuthorPane('editor')
        return
      }
      sourceScript = parsed.script
      commitJsonDraft(sourceScript)
    }

    const candidates = buildAutoParameterCandidates(sourceScript)
    openCenterTab(SCRIPT_JSON_TAB_ID)
    setNarrowAuthorPane('editor')
    setAuthorCompanionMode('primary')
    setScriptJsonSidebarTab('auto-params')
    setAuthorRightSidebarCollapsed(false)
    setSelectedOutlineParameterName(null)
    setAuthorCodeFocus(null)
    setParameterCandidates(candidates)
    if (candidates.length === 0) {
      setActiveAutoParameterCandidateId(null)
      setActiveAutoParameterOccurrenceIndex(0)
      setSuccess('No strong parameterization candidates were detected.')
      setError('')
      return
    }
    setActiveAutoParameterCandidateId(candidates[0].id)
    setActiveAutoParameterOccurrenceIndex(0)
    setSuccess(`Detected ${candidates.length} parameter candidates. Review and apply below.`)
    setError('')
  }

  const updateCandidate = (id: string, patch: Partial<ParameterCandidate>) => {
    setParameterCandidates(prev => prev.map(candidate => candidate.id === id ? { ...candidate, ...patch } : candidate))
  }

  const applyAutoParameterization = () => {
    if (structuralEditBlocked()) return
    const selected = parameterCandidates
      .filter(candidate => candidate.selected)
      .map(candidate => ({ ...candidate, varName: sanitizeVarName(candidate.varName) }))
      .filter(candidate => candidate.varName.length > 0)

    if (selected.length === 0) {
      setError('Select at least one candidate before applying auto-parameterization.')
      return
    }

    // Never a link: its rows live in a data pool.
    const liveScript = latestCommittedScriptRef.current
    const autoSourceName = autoParamsSourceName(liveScript.data_sources)
    const existingAutoSourceIdx = (liveScript.data_sources || []).findIndex(source => source.name === autoSourceName)
    if (existingAutoSourceIdx >= 0) {
      clearPendingCellEditsFor(existingAutoSourceIdx)
    }
    const replacementMap = new Map<string, string>()
    selected.forEach(candidate => {
      replacementMap.set(candidate.id, `{{data.${autoSourceName}.${candidate.varName}}}`)
    })

    pushEditorHistory(liveScript)
    setScript(prev => {
      const next = cloneScriptForHistory(prev)
      next.actions = next.actions.map((action, actionIdx) => {
        const updated = {
          ...action,
          headers: { ...(action.headers || {}) },
          header_list: action.header_list?.map(header => ({ ...header })),
        }
        selected.forEach(candidate => {
          candidate.occurrences
            .filter(occ => occ.actionIdx === actionIdx)
            .forEach(occ => {
              const token = replacementMap.get(candidate.id) || candidate.value
              if (occ.field === 'target' && updated.target) {
                updated.target = updated.target.split(candidate.value).join(token)
              } else if (occ.field === 'body' && typeof updated.body === 'string') {
                updated.body = updated.body.split(candidate.value).join(token)
              } else if (
                occ.field === 'header'
                && typeof occ.headerIndex === 'number'
                && updated.header_list?.[occ.headerIndex]
              ) {
                updated.header_list[occ.headerIndex].value = updated.header_list[occ.headerIndex].value
                  .split(candidate.value)
                  .join(token)
              } else if (occ.field === 'header' && occ.headerKey && updated.headers && updated.headers[occ.headerKey]) {
                updated.headers[occ.headerKey] = updated.headers[occ.headerKey].split(candidate.value).join(token)
              }
            })
        })
        if (updated.header_list?.length) {
          updated.headers = headerListToCompatibilityMap(updated.header_list, updated.headers)
        }
        return updated
      })

      const autoSourceIdx = (next.data_sources || []).findIndex(source => source.name === autoSourceName)
      const existing = autoSourceIdx >= 0 ? next.data_sources?.[autoSourceIdx] : undefined
      const existingParsed = existing ? parseInlineData(existing) : { columns: [] as string[], rows: [] as string[][] }
      const mergedColumns = [...existingParsed.columns]
      selected.forEach(candidate => {
        if (!mergedColumns.includes(candidate.varName)) mergedColumns.push(candidate.varName)
      })

      const existingCounts = existing ? effectiveColumnRowCounts(existing, existingParsed) : []
      const existingCleanRows = existingParsed.rows.map(row => [...row])
      if (existing?.column_row_counts) {
        blankInactiveColumnCells(existingCleanRows, existingCounts)
      }
      const existingActiveRowCount = existing?.column_row_counts
        ? existingCounts.reduce((max, count) => Math.max(max, count), 0)
        : existingCleanRows.length

      // Build at least `autoParamSeedRows` rows. The first row carries the detected literals;
      // additional rows preserve any existing data and otherwise start blank for the operator to
      // fill, so VUsers can draw distinct values instead of all sending the same seed.
      const rowCount = Math.max(1, autoParamSeedRows, existingActiveRowCount)
      const mergedRows: string[][] = Array.from({ length: rowCount }, (_unused, rowIdx) =>
        mergedColumns.map((column, idx) => {
          const selectedMatch = selected.find(candidate => candidate.varName === column)
          if (rowIdx === 0 && selectedMatch) return selectedMatch.value
          return existingCleanRows[rowIdx]?.[idx] || ''
        }),
      )

      const mergedCounts = existing?.column_row_counts
        ? mergedColumns.map(column => {
            const prevIdx = existingParsed.columns.indexOf(column)
            const selectedMatch = selected.some(candidate => candidate.varName === column)
            if (prevIdx >= 0) {
              const base = existingCounts[prevIdx] ?? existingParsed.rows.length
              return selectedMatch ? Math.max(base, 1) : base
            }
            return rowCount
          })
        : undefined
      const baseAutoSource: DataSourceConfig = {
        ...(existing || EMPTY_DATA_SOURCE),
        name: autoSourceName,
        type: (existing?.type || 'csv'),
        strategy: existing?.strategy || 'sequential',
        delimiter: existing?.delimiter || 'auto',
        first_row_header: true,
        columns: [],
      }
      const sourcePayload = withInlineDataRows(baseAutoSource, mergedColumns, mergedRows, mergedCounts)

      if (!next.data_sources) next.data_sources = []
      if (autoSourceIdx >= 0) next.data_sources[autoSourceIdx] = sourcePayload
      else next.data_sources.push(sourcePayload)
      return next
    })

    setSuccess(`Applied auto-parameterization for ${selected.length} candidate${selected.length === 1 ? '' : 's'}.`)
    setError('')
  }

  // Deep scan: ask the backend engine to analyze the saved script (data params + secrets).
  // Correlations need captured observations the editor lacks, so they're out of scope here.
  const runServerParameterization = async () => {
    if (!scriptId || deepScanning) return
    if (structuralEditBlocked()) return
    setDeepScanning(true)
    setError('')
    try {
      const result = await api.suggestParameterization(scriptId)
      if (!result.suggestions || result.suggestions.length === 0) {
        setServerParameterization(null)
        setSuccess('Server scan found no data-parameter or secret candidates.')
        return
      }
      setServerParameterization(result)
      setSuccess('')
    } catch (e) {
      setError(getErrorMessage(e, 'Server parameterization scan failed'))
    } finally {
      setDeepScanning(false)
    }
  }

  const openEditorSection = (section: 'config' | 'replay' | 'runtime' | 'import' | 'parameter-data' | 'object-descriptors' | 'http-conversion') => {
    setNarrowAuthorPane('editor')
    const tabBySection: Record<typeof section, CenterWorkbenchTabId> = {
      config: 'runtime-settings',
      replay: SCRIPT_JSON_TAB_ID,
      runtime: 'runtime-settings',
      import: 'imported-metadata',
      'parameter-data': 'parameter-data',
      'object-descriptors': 'object-descriptors',
      'http-conversion': 'http-conversion',
    }
    openCenterTab(tabBySection[section])
    if (section === 'config') {
      selectRuntimeSettingsSection('script_config')
    } else if (section === 'runtime') {
      selectRuntimeSettingsSection('think')
    }
    setOpenSections(prev => ({ ...prev, [section]: true }))
  }

  const applyObjectDescriptorCandidate = (row: Web2ObjectDescriptorRow, candidate: Web2SelectorCandidate) => {
    if (structuralEditBlocked()) return
    if (row.actionIndex === null) {
      setError('No generated browser action is available for this imported object descriptor.')
      return
    }
    updateAction(row.actionIndex, 'selector', candidate.value)
    requestInspectorSection('request')
    selectAuthorAction(row.actionIndex)
    setSuccess(`Applied ${candidate.kind} selector to ${row.label}.`)
    setError('')
  }

  const commitAssistedScriptTransform = (nextScript: ScriptData, sourceScript: ScriptData) => {
    const drafts = auraEnvelopeDraftsRef.current
    const liveScript = latestCommittedScriptRef.current
    const draftDiffersFromScript = jsonDirty && !scriptsEqual(liveScript, sourceScript)
    const relaid = Boolean(drafts?.hasPending()) && (
      scriptStepLayout(nextScript) !== scriptStepLayout(liveScript)
      || (draftDiffersFromScript && scriptStepLayout(sourceScript) !== scriptStepLayout(liveScript))
    )
    const documentChanged = !scriptsEqual(nextScript, liveScript) || draftDiffersFromScript
    replaceScriptWithHistory(nextScript, sourceScript)
    if (relaid && documentChanged) {
      drafts?.detach()
    }
  }

  const applyMigrationSuggestion = (suggestion: MigrationAssistantSuggestion) => {
    if (jsonDirty && jsonParseMessage) {
      setError(jsonParseMessage)
      setDebuggerBottomTab('problems')
      return
    }
    const sourceScript = jsonDirty ? currentDraftScript : latestCommittedScriptRef.current
    const result = applyMigrationAssistantSuggestion(sourceScript, suggestion.key)
    commitAssistedScriptTransform(result.script, sourceScript)
    recordAssistantChange(suggestion.title, result.summary)
    setSuccess(result.summary)
    setError('')
  }

  const applyRepairSuggestion = (suggestion: ScriptRepairSuggestion) => {
    if (jsonDirty && jsonParseMessage) {
      setError(jsonParseMessage)
      setDebuggerBottomTab('problems')
      return
    }
    const sourceScript = jsonDirty ? currentDraftScript : latestCommittedScriptRef.current
    if (suggestion.key === 'stabilize_browser_selectors') {
      if (jsonDirty) {
        commitAssistedScriptTransform(sourceScript, sourceScript)
      }
      setAuthorOverview(false)
      openCenterTab(ACTION_LIST_TAB_ID)
      setNarrowAuthorPane('editor')
      const index = sourceScript.actions.findIndex(action => action.type.startsWith('browser_') && isUnstableSelector(action.selector || action.target))
      if (index >= 0) {
        requestInspectorSection('request')
        selectAuthorAction(index)
      }
      setSuccess('Review the effective selector against the captured DOM. No selectors changed.')
      return
    }
    const result = applyScriptRepairSuggestion(sourceScript, suggestion.key)
    commitAssistedScriptTransform(result.script, sourceScript)
    recordAssistantChange(suggestion.title, result.summary)
    setSuccess(result.summary)
    setError('')
  }

  const insertAuthoringComponent = (component: AuthoringComponent) => {
    const blocked = structuralEditBlockMessage()
    if (blocked) { reportInsertError(blocked); return }
    try {
      // A block keeps its declared init/teardown and data prerequisites. Main
      // actions follow the same explicit placement as individual insertions.
      // A saved block's table steps get result prefixes this script does not use yet.
      const { liveScript, liveFocus, root, position, slot } = resolveLiveInsertPlacement()
      const lists = [component.init || [], component.actions || [], component.teardown || []]
      const seqSlot = isHTTPSequenceSlot(root, position, liveFocus?.stepPath, slot)
      const concurrentSeq = isConcurrentHTTPSequenceSlot(root, position, liveFocus?.stepPath, slot)
      const asyncCountProblem = root && position !== 'end'
        ? asyncCallbackStepCountProblem(root, position, liveFocus?.stepPath, slot, lists[1].length)
        : null
      if (asyncCountProblem) { reportInsertError(asyncCountProblem); return }
      for (const action of lists[1]) {
        const slotProblem = root && position !== 'end'
          ? validateActionSubtreeForInsertSlot(action, root, position, liveFocus?.stepPath, slot)
          : null
        if (slotProblem) { reportInsertError(slotProblem); return }
        if (seqSlot && !(action.target || '').trim()) {
          reportInsertError('HTTP sequence requests require a target.')
          return
        }
      }
      const { actions: renamed } = withUniqueResultPrefixes(lists.flat(), takenVariableNames(liveScript))
      const unique = { ...component, init: renamed.slice(0, lists[0].length), actions: renamed.slice(lists[0].length, lists[0].length + lists[1].length), teardown: renamed.slice(lists[0].length + lists[1].length) }
      const result = applyAuthoringComponentToScript(liveScript, unique, null)
      const generated = result.script.actions.slice(liveScript.actions.length)
      const initCount = component.init?.length || 0
      const mainCount = component.actions?.length || 0
      let next = { ...result.script, actions: [...liveScript.actions],
        init: [...(liveScript.init || []), ...generated.slice(0, initCount)],
        teardown: [...(liveScript.teardown || []), ...generated.slice(initCount + mainCount)],
      }
      let focus = liveFocus
      let breakpoints = debugBreakpointsRef.current
      const insertedAt: Array<{ focus: NonNullable<typeof focus>; script: ScriptDefinition }> = []
      for (const [index, action] of generated.slice(initCount, initCount + mainCount).entries()) {
        const prepared = concurrentSeq ? { ...action, think_time_after: false } : action
        const inserted = insertAuthorAction(
          next,
          prepared,
          insertPhase,
          index ? 'after' : position,
          focus,
          !index ? slot : undefined,
        )
        next = { ...inserted.script, init: inserted.script.init || [], teardown: inserted.script.teardown || [] }
        focus = inserted.focus
        insertedAt.push({ focus, script: next })
        breakpoints = remapInsertedBreakpoints(breakpoints, focus)
      }
      replaceScriptWithHistory(next)
      setDebugBreakpoints(breakpoints)
      auraEnvelopeDrafts.follow(locations => insertedAt.reduce((moved, at) => remapInsertedBreakpoints(moved, at.focus), locations))
      if (focus) { setAuthorCodeFocus(focus); setActiveAction(focus.phase === 'action' && !focus.stepPath?.length ? focus.actionIndex : null) }
      restoreInsertDialogFocusRef.current = !focus
      setInsertSeed(null)
      setInsertDialogError('')
      setAuthorOverview(false)
      setNarrowAuthorPane('editor')
      requestInspectorSection('request')
      openCenterTab(ACTION_LIST_TAB_ID)
      recordAssistantChange(`Inserted ${component.name}`, result.summary)
      setSuccess(`Inserted ${component.name}. Its data prerequisites and lifecycle phases were preserved.`)
      setError('')
      if (focus) {
        requestInspectorFocus(focus, panel => panel.querySelector('.action-editor-panel input[data-author-field="name"], .action-editor-panel [data-inspector-focus], .action-editor-panel input'), next)
      }
    } catch (error) { reportInsertError(getErrorMessage(error, 'Could not insert block.')) }
  }

  const toggleBlockSelection = (key: string) => {
    setBlockSelection(prev => {
      const next = new Set(prev)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })
  }

  const openSaveBlockModal = () => {
    if (selectedBlockScopes.length === 0) return
    setSaveBlockKeys(null)
    setSaveBlockName('')
    setSaveBlockKind('request_group')
    setShowSaveBlockModal(true)
  }

  // --- Outline row commands: transactions, insert, duplicate, delete -------

  // Focus back on an outline row once a menu or dialog has closed (or on the
  // selected row, after an edit that moved the rows).
  const focusOutlineRow = (key?: string) => {
    if (!key) return
    window.setTimeout(() => {
      const outline = document.querySelector('nav[aria-label="Script outline"]')
      const row = key === SELECTED_OUTLINE_ROW
        ? outline?.querySelector<HTMLElement>('[role="treeitem"].selected')
        : outline?.querySelector<HTMLElement>(`[data-row-key="${CSS.escape(key)}"]`)
      // The row may be gone (deleted, renamed): the tree's own tab stop then.
      ;(row || outline?.querySelector<HTMLElement>('[role="treeitem"][tabindex="0"]'))?.focus({ preventScroll: true })
    }, 0)
  }

  // Breakpoints, the selection, open blocks and pending envelope edits follow
  // their steps through an edit that moved or removed steps.
  const followLocationRemap = (remap: LocationRemap) => {
    remapStepLocations(previous => previous.flatMap(bp => {
      const location: StepLocation = { phase: bp.phase as ScriptActionPhase, actionIndex: bp.action_index, stepPath: bp.step_path }
      const moved = remap(location)
      if (!moved) return []
      if (moved === location) return [bp]
      const next: ScriptDebugBreakpoint = { ...bp, action_index: moved.actionIndex }
      if (moved.stepPath?.length) next.step_path = moved.stepPath
      else delete next.step_path
      return [next]
    }))
    setActiveAction(previous => previous === null ? previous : remap({ phase: 'action', actionIndex: previous })?.actionIndex ?? null)
    setAuthorCodeFocus(previous => {
      if (!previous) return previous
      const moved = remap({ phase: previous.phase, actionIndex: previous.actionIndex, stepPath: previous.stepPath })
      if (!moved) return null
      const key = previous.key ? remapLocationKey(previous.key, remap) : null
      return { ...previous, actionIndex: moved.actionIndex, stepPath: moved.stepPath, key: key || undefined }
    })
    setExpandedAuthorContainers(previous => {
      const next = new Set<string>()
      for (const key of previous) { const moved = remapLocationKey(key, remap); if (moved) next.add(moved) }
      return next
    })
    setBlockSelection(new Set())
  }

  // Select a step as the outline does, keeping the open center tab.
  const selectLocation = (location: StepLocation | null) => {
    if (!location) return
    setActiveAction(location.phase === 'action' && !location.stepPath?.length ? location.actionIndex : null)
    setAuthorCodeFocus({ phase: location.phase, actionIndex: location.actionIndex, stepPath: location.stepPath, key: location.stepPath?.length ? authorFocusKey(location) : undefined })
    setShowFullScriptJson(false)
  }

  const transactionNameInUse = (name: string) => scriptTransactionNames(latestCommittedScriptRef.current).has(name.trim().toLowerCase())

  const wrapSummary = (target: WrapTarget, timing: TransactionTiming) => {
    const rows = `${target.selected} selected ${target.selected === 1 ? 'row' : 'rows'}`
    if (timing === 'per-step') return `Each of the ${rows} is measured under this name; no span is timed.`
    const between = target.between ? `, and the ${target.between} ${target.between === 1 ? 'step' : 'steps'} between them,` : ''
    return `Times the ${rows}${between} from start to end, think time excluded.`
  }

  // From the row menu, focus returns to its row; from a button (the selection bar, the bulk list), to that button.
  const beginWrapSelectionInTransaction = (point: { x: number; y: number }, keys: string[] = [...blockSelection], returnKey?: string) => {
    const liveScript = latestCommittedScriptRef.current
    const liveOutline = buildOutlineModel(buildScriptPhaseActionRows(liveScript), { showMarkers: outlineShowMarkers })
    if (!resolveWrapTarget(liveScript, liveOutline, keys).ok) return
    setTxnRemoving(null)
    setTxnNaming({ kind: 'wrap', keys, point, returnKey, opener: returnKey ? null : document.activeElement as HTMLElement | null })
  }

  const applySlaDraftToScript = (base: ScriptDefinition, name: string, slaDraft?: TransactionSlaDialogDraft): ScriptDefinition => {
    if (!slaDraft) return base
    if (slaDraft.disabled) return setScriptTransactionSlaEntry(base, name, { disabled: true })
    if (slaDraft.thresholdMs !== undefined || slaDraft.requiredMetPct !== undefined) {
      return setScriptTransactionSlaEntry(base, name, {
        ...(slaDraft.thresholdMs !== undefined ? { threshold_ms: slaDraft.thresholdMs } : {}),
        ...(slaDraft.requiredMetPct !== undefined ? { required_met_pct: slaDraft.requiredMetPct } : {}),
      })
    }
    return clearScriptTransactionSlaEntry(base, name)
  }

  const updateTransactionSlaEntry = (name: string, slaDraft: TransactionSlaDialogDraft) => {
    if (structuralEditBlocked()) return
    const liveScript = latestCommittedScriptRef.current
    const next = applySlaDraftToScript(liveScript, name, slaDraft)
    if (next === liveScript) return
    setScript(next)
    setSuccess(`Updated transaction SLA for ${name}. Changes are not saved yet.`)
    setError('')
  }

  const clearTransactionSlaByName = (name: string) => {
    if (structuralEditBlocked()) return
    const liveScript = latestCommittedScriptRef.current
    const next = clearScriptTransactionSlaEntry(liveScript, name)
    if (next === liveScript) return
    setScript(next)
    setSuccess(`Cleared transaction SLA for ${name}. Changes are not saved yet.`)
    setError('')
  }

  const applyWrapInTransaction = (keys: string[], name: string, timing: TransactionTiming, slaDraft?: TransactionSlaDialogDraft) => {
    if (structuralEditBlocked()) return
    const liveScript = latestCommittedScriptRef.current
    const liveOutline = buildOutlineModel(buildScriptPhaseActionRows(liveScript), { showMarkers: outlineShowMarkers })
    const resolved = resolveWrapTarget(liveScript, liveOutline, keys)
    if (!resolved.ok) { setError(resolved.reason); return }
    const edit = wrapInTransaction(liveScript, resolved.target, name, timing)
    if (edit.script === liveScript) return
    const finalScript = timing === 'span' ? applySlaDraftToScript(edit.script, name, slaDraft) : edit.script
    setScript(finalScript)
    followLocationRemap(edit.remap)
    selectLocation(edit.focus)
    const created = edit.focus
    if (created && !created.stepPath?.length) setOutlineReveal({ phase: created.phase, actionIndex: created.actionIndex, script: finalScript })
    const rows = resolved.target.selected + resolved.target.between
    setSuccess(`Wrapped ${rows} ${rows === 1 ? 'row' : 'rows'} in transaction ${name}. Changes are not saved yet; Undo restores the steps as they were.`)
    setError('')
  }

  // Returns the edited group's row key (its key holds its name), or null.
  const applyRenameTransaction = (groupKey: string, name: string, slaDraft?: TransactionSlaDialogDraft): string | null => {
    if (structuralEditBlocked()) return null
    const liveScript = latestCommittedScriptRef.current
    const liveOutline = buildOutlineModel(buildScriptPhaseActionRows(liveScript), { showMarkers: outlineShowMarkers })
    const group = liveOutline.groupsByKey.get(groupKey)
    if (!group) return null
    const parent = group.kind === 'subtransaction' ? splitMeasureName(group.name).parent : ''
    const targetFullName = parent ? `${parent}||${name.trim()}` : name.trim()
    const renamed = targetFullName && targetFullName !== group.name
      ? renameTransactionWithNotice(liveScript, group, targetFullName)
      : { script: liveScript, notice: '' }
    const effectiveName = targetFullName || group.name
    const finalScript = groupHasMarkers(group) && !renamed.notice
      ? applySlaDraftToScript(renamed.script, effectiveName, slaDraft)
      : renamed.script
    if (finalScript === liveScript) return null
    setScript(finalScript)
    setBlockSelection(new Set())
    const nameChanged = targetFullName && targetFullName !== group.name
    const noun = group.kind === 'subtransaction' ? 'sub-transaction' : 'transaction'
    const baseMessage = nameChanged
      ? `Renamed the ${noun} to ${name.trim()}.`
      : `Updated SLA for ${group.label}.`
    setSuccess(`${baseMessage}${renamed.notice ? ` ${renamed.notice}` : ''} Changes are not saved yet.`)
    setError('')
    return outlineGroupKeyAfterEdit(buildOutlineModel(buildScriptPhaseActionRows(finalScript), { showMarkers: outlineShowMarkers }), group)
  }

  const applyRemoveTransaction = (groupKey: string, subTransactions: RemoveSubTransactionsMode = 'keep') => {
    if (structuralEditBlocked()) return
    const liveScript = latestCommittedScriptRef.current
    const liveOutline = buildOutlineModel(buildScriptPhaseActionRows(liveScript), { showMarkers: outlineShowMarkers })
    const group = liveOutline.groupsByKey.get(groupKey)
    if (!group) return
    const edit = removeTransaction(liveScript, group, { subTransactions })
    if (edit.problem) { setError(edit.problem); return }
    setScript(edit.script)
    followLocationRemap(edit.remap)
    selectLocation(edit.focus)
    const count = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`
    const groupWord = group.kind === 'subtransaction' ? 'sub-transaction' : 'transaction'
    const groups = edit.sequences.length ? ` ${edit.sequences.length === 1 ? `Its request group ${edit.sequences[0]} now times its` : `Its ${edit.sequences.length} request groups now time their`} own requests.` : ''
    const notice = edit.notice ? ` ${edit.notice}` : ''
    if (subTransactions === 'remove') {
      const removedChildren = edit.removedSubTransactions
        ? ` and ${edit.removedSubTransactions === 1 ? 'its sub-transaction' : `its ${edit.removedSubTransactions} sub-transactions`}`
        : ''
      setSuccess(`Removed the ${groupWord} ${group.label}${removedChildren}; its steps stay.${groups}${notice} Undo restores it.`)
    } else {
      const deeper = edit.movedUp - edit.promoted
      const subs = !edit.movedUp ? ''
        : group.kind === 'subtransaction' ? ` Its ${count(edit.movedUp, 'sub-transaction moves', 'sub-transactions move')} up a level.`
          : ` Its ${count(edit.promoted, 'sub-transaction is now a transaction of its own', 'sub-transactions are now transactions of their own')}${deeper ? `; ${count(deeper, 'sub-transaction', 'sub-transactions')} under ${edit.promoted === 1 ? 'it' : 'them'} move${deeper === 1 ? 's' : ''} up a level` : ''}.`
      setSuccess(`Removed the ${groupWord} ${group.label}; its steps stay.${subs}${groups}${notice} Undo restores it.`)
    }
    setError('')
  }

  // Delete outline rows: top-level ones together (a transaction with its
  // steps), or one step inside a block.
  const deleteOutlineRows = (keys: string[]) => {
    if (structuralEditBlocked()) return
    const liveScript = latestCommittedScriptRef.current
    const liveOutline = buildOutlineModel(buildScriptPhaseActionRows(liveScript), { showMarkers: outlineShowMarkers })
    const top = removeTopLevelRows(liveScript, liveOutline, keys)
    if (top) {
      if (!top.removed) return
      setScript(top.script)
      followLocationRemap(top.remap)
      setSuccess(`Deleted ${top.removed} ${top.removed === 1 ? 'step' : 'steps'}. Changes are not saved yet; Undo restores them.`)
      setError('')
      return
    }
    const focus = keys.length === 1 ? authorFocusFromKey(keys[0]) : null
    if (!focus?.stepPath?.length) return
    if (removeStepAt(focus.phase, focus.actionIndex, focus.stepPath)) {
      setBlockSelection(new Set())
      setSuccess('Deleted the step. Changes are not saved yet; Undo restores it.')
      setError('')
    }
  }

  // Insert a step before or after a row: a transaction's (or a measured
  // step's) outside edge, so the new step does not land inside it.
  const insertNextToOutlineRow = (key: string, position: 'before' | 'after') => {
    const node = outlineModel.groupsByKey.get(key) || outlineModel.stepsByKey.get(key)
    const rows = node ? outlineNodeRows(node) : []
    const edge = position === 'before' ? rows[0] : rows[rows.length - 1]
    const focus = edge ? null : authorFocusFromKey(key)
    const location: StepLocation | null = edge
      ? { phase: edge.phase as ScriptActionPhase, actionIndex: edge.actionIndex }
      : focus ? { phase: focus.phase, actionIndex: focus.actionIndex, stepPath: focus.stepPath } : null
    if (!location) return
    selectLocation(location)
    addAction(location.phase, position)
  }

  // A transaction is saved with its markers and steps. A sub-transaction's
  // markers stay behind (pasted elsewhere, their parent would not be open), so
  // a measured step or sub-transaction saves its steps only.
  const saveOutlineRowsAsBlock = (keys: string[]) => {
    const rowKeys = keys.flatMap(key => {
      const group = outlineModel.groupsByKey.get(key)
      const step = outlineModel.stepsByKey.get(key)
      if (step) return [debugSequenceKey(step.row.phase, step.row.actionIndex)]
      if (!group) return [key]
      return outlineNodeRows(group)
        .filter(row => group.kind === 'transaction' || !actionTransactionMarker(row.action)?.sub || !actionTransactionMarker(row.action)!.name.startsWith(group.name))
        .map(row => debugSequenceKey(row.phase, row.actionIndex))
    })
    setSaveBlockKeys([...new Set(rowKeys)])
    setSaveBlockName('')
    setSaveBlockKind('request_group')
    setShowSaveBlockModal(true)
  }

  const outlineMenuItems = (keys: string[]): ContextMenuItem[] => {
    const liveScript = latestCommittedScriptRef.current
    const single = keys.length === 1 ? keys[0] : null
    const group = single ? outlineModel.groupsByKey.get(single) : undefined
    const focus = single ? authorFocusFromKey(single) : null
    const nested = keys.some(key => Boolean(authorFocusFromKey(key)?.stepPath?.length))
    const wrap = resolveWrapTarget(liveScript, outlineModel, keys)
    const topLevelStep = Boolean(focus && !focus.stepPath?.length && !outlineModel.groupsByKey.has(single!))
    const marker = topLevelStep ? actionTransactionMarker(phaseActionsForScript(liveScript, focus!.phase)[focus!.actionIndex] || ({} as Action)) : null
    const groupWord = group?.kind === 'subtransaction' ? 'sub-transaction' : 'transaction'
    const items: ContextMenuItem[] = [
      { id: 'wrap', label: keys.length > 1 ? `Wrap ${keys.length} rows in transaction…` : 'Wrap in transaction…', disabled: !wrap.ok, reason: wrap.ok ? undefined : wrap.reason },
    ]
    if (group) {
      const hasChildren = transactionChildSummary(liveScript, group).total > 0
      items.push({ id: 'rename', label: `Edit ${groupWord} & SLA…` })
      if (!groupHasMarkers(group)) {
        items.push({ id: 'clear-sla', label: 'Clear transaction SLA', disabled: true, reason: GROUPED_TRANSACTION_TAG_DISABLED_REASON })
      } else if (getScriptTransactionSlaEntry(liveScript, group.name)) {
        items.push({ id: 'clear-sla', label: 'Clear transaction SLA' })
      }
      items.push({ id: 'remove-transaction', label: hasChildren ? `Remove ${groupWord}…` : `Remove ${groupWord}` })
    }
    const one = single ? undefined : 'Select one row to insert next to it.'
    items.push({ id: 'insert-before', label: 'Insert step before…', disabled: Boolean(one), reason: one, separatorBefore: true })
    items.push({ id: 'insert-after', label: 'Insert step after…', disabled: Boolean(one), reason: one })
    const duplicateReason = !single ? 'Select one step to duplicate it.'
      : group ? 'Duplicate works on one step, not a transaction.'
        : !topLevelStep ? 'Steps inside a block are duplicated from the block’s editor.'
          : marker ? 'A transaction marker cannot be duplicated on its own.'
            : outlineModel.stepsByKey.get(single)?.measuredAs ? 'This step is measured by its own sub-transaction; a copy would land inside it.' : undefined
    items.push({ id: 'duplicate', label: 'Duplicate', disabled: Boolean(duplicateReason), reason: duplicateReason, separatorBefore: true })
    const blockReason = keys.some(key => /\|all-requests$/.test(key)) ? 'Select steps to save as a block.' : undefined
    items.push({ id: 'save-block', label: 'Save as block…', disabled: Boolean(blockReason), reason: blockReason })
    const deleteReason = nested && keys.length > 1 ? 'Delete steps inside a block one at a time.' : undefined
    items.push({
      id: 'delete',
      label: group ? `Delete ${groupWord} and its steps` : keys.length > 1 ? `Delete ${keys.length} rows` : 'Delete',
      danger: true, disabled: Boolean(deleteReason), reason: deleteReason, separatorBefore: true,
    })
    return items
  }

  const runOutlineMenuCommand = (id: string, menu: { point: { x: number; y: number }; keys: string[]; rowKey: string }) => {
    const { keys, point, rowKey } = menu
    const single = keys.length === 1 ? keys[0] : null
    // Commands that open a dialog hand focus to it; the rest return it to the
    // outline's selected row (which an edit may have moved).
    switch (id) {
      case 'wrap': beginWrapSelectionInTransaction(point, keys, rowKey); return
      case 'rename': if (single) { setTxnRemoving(null); setTxnNaming({ kind: 'rename', groupKey: single, point, returnKey: rowKey }) } return
      case 'clear-sla': {
        const group = single ? outlineModel.groupsByKey.get(single) : undefined
        if (group && groupHasMarkers(group)) clearTransactionSlaByName(group.name)
        break
      }
      case 'insert-before': if (single) insertNextToOutlineRow(single, 'before'); return
      case 'insert-after': if (single) insertNextToOutlineRow(single, 'after'); return
      case 'save-block': saveOutlineRowsAsBlock(keys); return
      case 'remove-transaction': {
        if (!single) break
        const liveScript = latestCommittedScriptRef.current
        const liveOutline = buildOutlineModel(buildScriptPhaseActionRows(liveScript), { showMarkers: outlineShowMarkers })
        const group = liveOutline.groupsByKey.get(single)
        if (group && transactionChildSummary(liveScript, group).total > 0) {
          setTxnNaming(null)
          setTxnRemoving({ groupKey: single, point, returnKey: rowKey })
          return
        }
        applyRemoveTransaction(single, 'keep')
        break
      }
      case 'duplicate': {
        const focus = single ? authorFocusFromKey(single) : null
        if (focus && !focus.stepPath?.length && !structuralEditBlocked()) duplicatePhaseAction(focus.phase, focus.actionIndex)
        break
      }
      case 'delete': deleteOutlineRows(keys); break
    }
    focusOutlineRow(SELECTED_OUTLINE_ROW)
  }

  const outlineMultiSelect: OutlineMultiSelect = {
    keys: blockSelection,
    onChange: keys => setBlockSelection(new Set(keys)),
    onContextMenu: (row, point, keys) => { setTxnNaming(null); setTxnRemoving(null); setOutlineMenu({ point, keys, rowKey: row.key }) },
    onWrap: point => beginWrapSelectionInTransaction(point),
    wrapUnavailable: blockSelection.size && !blockWrapTarget.ok ? blockWrapTarget.reason : '',
  }

  // Capture the selected outline actions as a project-scoped reusable block.
  const saveSelectedAsBlock = async () => {
    const name = saveBlockName.trim()
    if (!name) {
      setError('Block name is required.')
      return
    }
    if (!projectId) {
      setError('A project is required to save a reusable block.')
      return
    }
    const actions = blockScopesToSave.map(scope => JSON.parse(JSON.stringify(scope.action)) as Action)
    if (actions.length === 0) {
      setError('Select at least one action to save as a block.')
      return
    }
    setSavingBlock(true)
    try {
      await api.createAuthoringComponent({
        id: '',
        kind: saveBlockKind,
        name,
        protocols: [script.protocol],
        summary: `${actions.length} action${actions.length === 1 ? '' : 's'} saved from ${script.name || 'this script'}.`,
        actions,
        project_id: projectId,
      })
      await reloadAuthoringComponents()
      if (!saveBlockKeys) setBlockSelection(new Set())
      setSaveBlockKeys(null)
      setShowSaveBlockModal(false)
      setReusableBlocksCollapsed(false)
      setSuccess(`Saved "${name}" as a reusable block.`)
      setError('')
    } catch (e) {
      setError(getErrorMessage(e, 'Failed to save reusable block'))
    } finally {
      setSavingBlock(false)
    }
  }

  const activeInspectorScope = useMemo(() => {
    const focus = authorCodeFocus || (activeAction !== null ? { phase: 'action' as const, actionIndex: activeAction } : null)
    if (!focus) return null
    const key = `${focus.phase}:${focus.actionIndex}${focus.stepPath?.length ? `#${focus.stepPath.join('/')}` : ''}`
    return resolveAuthorJsonScopeByKey(script, key)
  }, [activeAction, authorCodeFocus, script])
  updateInspectorFocusOwner(activeInspectorScope ? { scriptId, projectId, folderId, initialScript, path: activeInspectorScope.path, action: activeInspectorScope.action } : null)
  const selectedJsonUnavailable = Boolean(jsonDirty || jsonParseMessage)
  const showSelectedActionJson = Boolean(
    workspaceTab === 'author' &&
    selectedAuthorJsonScope &&
    !showFullScriptJson &&
    !selectedJsonUnavailable,
  )
  const hasScriptJsonDetailsTab = activeInspectorScope !== null
  const activeScriptJsonSidebarTab = scriptJsonSidebarTab === 'details' && !hasScriptJsonDetailsTab
    ? SCRIPT_JSON_DEFAULT_COMPANION_TAB
    : scriptJsonSidebarTab
  // Debug evidence describes the whole document it ran (configuration,
  // parameters and data sources included), not only its actions.
  const replayEvidenceMatchesCurrentDraft = replayEditableActionsKey !== null
    && currentEditableActionsKey !== null
    && replayEditableActionsKey === currentEditableActionsKey
    && replayDocumentFingerprint !== null
    && replayDocumentFingerprint === currentValidationBinding?.fingerprint
  const savedRunMatchesCurrentDraft = Boolean(
    activeSavedRun
    && !scriptEditorDirty
    && !jsonDirty
    && !jsonParseMessage
    && activeSavedRun.openedEditableActionsKey !== null
    && activeSavedRun.openedEditableActionsKey === currentEditableActionsKey
    && (
      !activeSavedRun.detail.script_content_revision
      || !authoringBaseline?.projection.content_revision
      || activeSavedRun.detail.script_content_revision === authoringBaseline.projection.content_revision
    ),
  )
  const effectiveEvidenceMatchesCurrentDraft = activeSavedRun
    ? savedRunMatchesCurrentDraft
    : replayEvidenceMatchesCurrentDraft
  // Validation evidence describes one bound document (fingerprint, baseline
  // revision and context); any change to them makes it stale.
  const validationEvidenceMatchesCurrentDraft = validationResultIsCurrent
  const debugEvidenceStatus = nativeReplayBusy
    ? 'in progress'
    : replayReport?.completed_at
      ? (!replayEvidenceMatchesCurrentDraft ? 'stale' : replayReport.stopped ? 'stopped' : replayReport.success ? 'passed' : 'failed')
      : activeReplaySessionId || browserReplaySession
        ? 'in progress'
        : 'missing'
  const validationPassed = validationSidebarResult?.tone === 'success' || validationSidebarResult?.tone === 'warning'
  // Server validation failed only for import fidelity blockers it folds in
  // (replayStartGate): promotion and load-test launch hold the script for
  // import review, and Author Problems lists them as review notes, so the
  // check reads as a review, not a failure.
  const validationNeedsImportReview = validationResultIsCurrent && validationSidebarResult?.tone === 'error' && !validationBlocksDraft
  // That review never refuses a debug run, which is said only while nothing
  // does: a fold restating a problem listed already (promotionFoldCoveredByGate)
  // is that problem, such as a step gate, which refuses one.
  const importReviewAllowsDebug = replayGate.kind !== 'blocked'
    && !currentValidationIssues.some(issue => promotionFoldCoveredByGate(issue, promotionFoldCodes))
  const approvalReady = Boolean(
    !nativeReplayBusy
    && validationEvidence
    && validationPassed
    && validationEvidenceMatchesCurrentDraft
    && replayReport?.completed_at
    && replayReport.success
    && replayEvidenceMatchesCurrentDraft
    && errorCount === 0
  )
  // The status row shows each state as a quiet chip: a mark and a word, with
  // the full sentence in its tooltip and for screen readers. In Debug the
  // session bar owns the run's status, so the debug chip steps aside there.
  const scriptStatusChips: Array<{ key: string; tone: 'ok' | 'warn' | 'bad' | 'none'; word: string; detail: string }> = [
    // A draft not yet in the library is never "Saved", however few edits it has.
    !scriptId && !savedScriptOpening
      ? { key: 'saved', tone: 'warn', word: 'Not saved', detail: 'This new script is not in the script library yet. Save adds it.' }
      : { key: 'saved', tone: scriptEditorDirty ? 'warn' : 'ok', word: scriptEditorDirty ? 'Unsaved' : 'Saved', detail: scriptEditorDirty ? 'This draft has unsaved changes.' : 'All changes are saved.' },
    (() => {
      if (validationEvidence && validationEvidenceMatchesCurrentDraft) {
        if (validationPassed) {
          return { key: 'checked', tone: 'ok' as const, word: 'Checked', detail: 'Validation evidence: passed. Checks & readiness has the details.' }
        }
        if (validationNeedsImportReview) {
          return { key: 'checked', tone: 'warn' as const, word: 'Needs review', detail: `Validation evidence: needs import review before promotion${importReviewAllowsDebug ? '; debug runs are not refused for it' : ''}. Checks & readiness has the details.` }
        }
        return { key: 'checked', tone: 'bad' as const, word: 'Checks failed', detail: 'Validation evidence: needs changes. Checks & readiness has the details.' }
      }
      if (unboundValidationIsCurrent && validationSidebarResult?.tone === 'error') {
        return { key: 'checked', tone: 'bad' as const, word: 'Checks failed', detail: 'Validation evidence: check failed; recheck this draft. Checks & readiness has the details.' }
      }
      if (
        (unboundValidationIsCurrent && validationSidebarResult?.tone === 'warning')
        || (validatedBinding !== null && !validationResultIsCurrent && Boolean(validationContextChangeLabel))
      ) {
        return { key: 'checked', tone: 'warn' as const, word: 'Recheck', detail: 'Validation evidence: stale; recheck this draft. Checks & readiness has the details.' }
      }
      return { key: 'checked', tone: 'none' as const, word: 'Unchecked', detail: 'Validation evidence: not yet. Checks & readiness has the details.' }
    })(),
    ...(workspaceTab === 'debug' ? [] : [{
      key: 'debugged',
      tone: debugEvidenceStatus === 'passed' ? 'ok' as const : debugEvidenceStatus === 'failed' ? 'bad' as const : debugEvidenceStatus === 'missing' ? 'none' as const : 'warn' as const,
      word: debugEvidenceStatus === 'passed' ? 'Debugged' : debugEvidenceStatus === 'failed' ? 'Debug failed' : debugEvidenceStatus === 'stale' ? 'Debug stale' : debugEvidenceStatus === 'stopped' ? 'Debug stopped' : debugEvidenceStatus === 'in progress' ? 'Debugging' : 'Not debugged',
      detail: `Last debug run: ${debugEvidenceStatus}.`,
    }]),
    { key: 'ready', tone: approvalReady ? 'ok' : 'none', word: approvalReady ? 'Ready' : 'Not ready', detail: approvalReady ? 'Approval readiness: ready for review.' : 'Approval readiness: needs a passing check and debug run of this draft.' },
  ]
  // Nothing runs until the controller admits the start: until then it is starting.
  const debugWorkspaceStatusLabel = replaying || nativeReplayBusy
    ? ((replayStartPending && !browserReplaySession) || nativeReplayStarting ? 'Starting' : isReplayPaused ? 'Paused' : 'Running')
    : effectiveReplayReport?.completed_at
      ? (!effectiveEvidenceMatchesCurrentDraft ? 'Stale' : effectiveReplayReport.stopped ? 'Stopped' : effectiveReplayReport.success ? 'Passed' : 'Failed')
      : (!activeSavedRun && activeReplaySessionId) || effectiveBrowserReplaySession
        ? 'Active'
        : ''
  const actionProblemRows = scriptPhaseActionRows.flatMap((row) =>
    (actionIssueBuckets[row.phase]?.[row.actionIndex] || []).map(issue => ({ issue, row })),
  )
  // The first action that uses each value a readiness problem names: one pass
  // over the actions, and none when no value is missing.
  const readinessVariableFirstUse = useMemo(() => {
    const pending = new Set(readinessIssues.flatMap(issue => issue.variable ? [issue.variable] : []))
    const firstUse = new Map<string, ScriptPhaseActionRow>()
    for (const row of pending.size ? scriptPhaseActionRows : []) {
      const names = actionTemplateVariableNames(row.action)
      for (const name of pending) {
        if (names.has(name)) { firstUse.set(name, row); pending.delete(name) }
      }
      if (!pending.size) break
    }
    return firstUse
  }, [readinessIssues, scriptPhaseActionRows])
  // The blocker step whose repair takes focus once the inspector has opened:
  // requested after the inspector pane's own heading focus, which would
  // otherwise cancel it as a newer focus.
  const replayBlockerFocusRef = useRef<{ phase: ScriptActionPhase; actionIndex: number; stepPath?: string[] } | null>(null)
  const [replayBlockerFocusRequest, setReplayBlockerFocusRequest] = useState(0)
  const requestInspectorFocusRef = useRef(requestInspectorFocus)
  requestInspectorFocusRef.current = requestInspectorFocus
  useEffect(() => {
    const location = replayBlockerFocusRef.current
    replayBlockerFocusRef.current = null
    if (location) requestInspectorFocusRef.current(location, panel => panel.querySelector<HTMLElement>('[data-blocker-repair] select, [data-blocker-repair] button') || panel.querySelector<HTMLElement>('[data-inspector-focus]'))
  }, [replayBlockerFocusRequest])
  // Opens the inspector on a blocked step, already selected, with its repair
  // focused: "Resolve N blockers", F5 and an Author Problems blocker row alike.
  const focusReplayBlockerRepair = useCallback((location: { phase: ScriptActionPhase; actionIndex: number; stepPath?: string[] }) => {
    setNarrowAuthorPane('editor')
    replayBlockerFocusRef.current = location
    setReplayBlockerFocusRequest(request => request + 1)
  }, [])
  const editorIssueDetails = useMemo<IssueDetail[]>(() => {
    const rowByPhaseIndex = new Map<string, ScriptPhaseActionRow>(
      scriptPhaseActionRows.map(row => [`${row.phase}:${row.actionIndex}`, row]),
    )
    const structured = [
      ...scriptLevelIssues.map(issue => ({
        id: issue.id,
        severity: issue.severity,
        title: issue.message,
        source: 'Script',
        onSelect: issue.id === 'script:base_url' ? () => {
          openCenterTab('runtime-settings')
          setNarrowAuthorPane('editor')
          selectRuntimeSettingsSection('script_config')
          requestAnimationFrame(() => focusOnceRendered(() => editorElementRef.current?.querySelector<HTMLElement>('[data-author-field="base_url"]')))
        } : undefined,
      })),
      ...actionProblemRows.map(({ issue, row }) => ({
        id: issue.id,
        severity: issue.severity,
        title: issue.message,
        source: actionBreadcrumb(script, { phase: row.phase, actionIndex: row.actionIndex, stepPath: issue.stepPath }),
        ownsDestinationFocus: true,
        onSelect: () => {
          selectAuthorPhaseActionRef.current(row)
          if (issue.stepPath?.length) { setActiveAction(null); setAuthorCodeFocus({ phase: row.phase, actionIndex: row.actionIndex, stepPath: issue.stepPath }) }
          const field = issue.id.split(':').pop() || ''
          requestInspectorFocus({ phase: row.phase, actionIndex: row.actionIndex, stepPath: issue.stepPath }, panel => {
            const input = ['name', 'target', 'selector'].includes(field) ? panel.querySelector<HTMLElement>(`[data-author-field="${field}"]`) : null
            return input || panel.querySelector<HTMLElement>('[data-inspector-focus]')
          })
        },
      })),
    ] satisfies IssueDetail[]
    const operational: IssueDetail[] = [
      ...warnings.map((message, index) => ({
        id: `runtime-warning-${index}`,
        severity: 'warning' as const,
        title: message,
        source: 'Validation or replay',
      })),
      ...(error ? [{
        id: 'current-error',
        severity: 'error' as const,
        title: error,
        source: 'Current operation',
      }] : []),
      ...(jsonParseMessage ? [{
        id: 'json-parse-error',
        severity: 'error' as const,
        title: jsonParseMessage,
        source: 'Script JSON',
        onSelect: () => { setShowFullScriptJson(true); openCenterTab(SCRIPT_JSON_TAB_ID); setNarrowAuthorPane('editor') },
      }] : []),
    ]
    // An import fidelity blocker holds promotion, not replay: a review note,
    // unless it restates a gate, a body or review codes listed already, and
    // naming only the review codes not listed. The index stays the issue's
    // own, as replayBlockers numbers its rows.
    const serverIssues: IssueDetail[] = validationResultIsCurrent ? (validationSidebarResult?.issues || []).flatMap((title, index): IssueDetail[] => promotionFoldCoveredByGate(title, promotionFoldCodes) ? [] : [isPromotionOnlyValidationIssue(title) ? {
      id: `server-${index}`, severity: 'warning' as const, ...promotionReviewText(title, promotionFoldCodes), source: 'Import review',
    } : ({
      id: `server-${index}`, severity: 'error', ...(headerIssueText(title) || { title }), source: 'Server validation', onSelect: () => {
        const match = /(?:script\.)?(actions|init|teardown)\[(\d+)\]/.exec(title)
        if (match) { const row = rowByPhaseIndex.get(`${match[1] === 'actions' ? 'action' : match[1]}:${Number(match[2])}`); if (row) selectAuthorPhaseActionRef.current(row) }
        else { setShowFullScriptJson(true); openCenterTab(SCRIPT_JSON_TAB_ID); setNarrowAuthorPane('editor') }
      },
    })]) : []
    const overlapsLocal = (issue: IssueDetail) => Boolean(coveringAuthoringIssue(issue.title))
    // Like an authoring problem, opening one moves focus to the action it
    // names, or to the nested step a gate sits on.
    const openActionRow = (row: ScriptPhaseActionRow, stepPath?: string[]) => {
      selectAuthorStepRef.current(row, stepPath)
      requestInspectorFocus({ phase: row.phase, actionIndex: row.actionIndex, ...(stepPath?.length ? { stepPath } : {}) })
    }
    // A configuration reference is replaced in Runtime Settings, on the base
    // URL when that is where it is: no step or parameter can supply it.
    const openScriptConfiguration = (baseUrl: boolean) => {
      openCenterTab('runtime-settings')
      setNarrowAuthorPane('editor')
      selectRuntimeSettingsSection('script_config')
      if (baseUrl) requestAnimationFrame(() => focusOnceRendered(() => editorElementRef.current?.querySelector<HTMLElement>('[data-author-field="base_url"]')))
    }
    // An unsaved draft's project secrets are configured once it is saved, and
    // saving is the author's choice: its secret row (which "Resolve", F5 and a
    // refused start's notice open too) goes to "Save & configure secrets"
    // rather than save the draft itself.
    const showSaveAndConfigureSecrets = () => requestAnimationFrame(() => {
      const control = editorElementRef.current?.querySelector<HTMLElement>('[data-save-configure-secrets]')
      if (!control) { setShowAuthorProblems(true); return }
      control.scrollIntoView?.({ block: 'nearest' })
      control.focus()
    })
    // A static issue a check the editor runs itself reports is listed as that
    // check (coveringAuthoringIssue), as the start gate counts it.
    const readiness: IssueDetail[] = readinessIssues.filter(issue => !coveringAuthoringIssue(issue.message)).map(issue => {
      const location = issue.location
      const row = location ? rowByPhaseIndex.get(`${location.phase}:${location.actionIndex}`) : undefined
      const variable = issue.variable
      // Where the value is used; with no use found, the parameters open to add one.
      const used = !row && variable && !issue.config ? readinessVariableFirstUse.get(variable) : undefined
      const inBaseUrl = Boolean(issue.config && variable && templateVariableNames(script.config?.base_url || '').has(variable))
      return {
        id: issue.id,
        severity: issue.severity,
        title: issue.title,
        description: issue.description,
        // The nested step a gate sits on, so two alike in one transaction read apart.
        source: row ? actionBreadcrumb(script, { phase: row.phase, actionIndex: row.actionIndex, ...(location?.stepPath ? { stepPath: location.stepPath } : {}) }) : 'Replay readiness',
        ownsDestinationFocus: Boolean(row || used || inBaseUrl || (issue.secret && !scriptId)),
        // A gated step's problem opens on its repair, as "Resolve N blockers" does.
        onSelect: row && issue.codes?.length ? () => { openActionRow(row, location?.stepPath); focusReplayBlockerRepair({ phase: row.phase, actionIndex: row.actionIndex, ...(location?.stepPath ? { stepPath: location.stepPath } : {}) }) }
          : row ? () => openActionRow(row, location?.stepPath)
          : issue.secret ? scriptId ? openProjectSecrets : showSaveAndConfigureSecrets
          : issue.config ? () => openScriptConfiguration(inBaseUrl)
          : used ? () => openActionRow(used)
          : variable || issue.id.startsWith('readiness:data:') ? () => {
            openCenterTab('parameter-data')
            setNarrowAuthorPane('editor')
            if (script.data_sources?.length) setDataWorkspaceSection('datasets')
          }
          : undefined,
      }
    })
    // Readiness and server validation errors are each a problem the start
    // gate counts by its row id, so two that read alike (one gate on two
    // requests of a transaction, one header check on two requests) stay two
    // rows "Resolve" reaches in turn. Only the other sources fold by words.
    const counted = new Set<IssueDetail>([...readiness, ...serverIssues.filter(issue => issue.source === 'Server validation')])
    const listed = [...structured, ...serverIssues.filter(issue => !overlapsLocal(issue)), ...readiness, ...operational.filter(issue => !overlapsLocal(issue))]
    const folded = new Set(dedupeAuthorIssues(listed.filter(issue => !counted.has(issue))))
    const countedIds = new Set<string>()
    // Blocking problems lead, whichever check found them; the sort is stable,
    // so each source keeps its own order within a severity.
    const rank = (issue: IssueDetail) => issue.severity === 'blocker' || issue.severity === 'error' ? 0 : issue.severity === 'warning' ? 1 : 2
    return listed
      .filter(issue => counted.has(issue) ? !countedIds.has(issue.id) && Boolean(countedIds.add(issue.id)) : folded.has(issue))
      .sort((a, b) => rank(a) - rank(b))
  }, [coveringAuthoringIssue, focusReplayBlockerRepair, openProjectSecrets, promotionFoldCodes, readinessIssues, readinessVariableFirstUse, selectRuntimeSettingsSection, setDataWorkspaceSection, actionProblemRows, error, jsonParseMessage, openCenterTab, requestInspectorFocus, script, scriptId, setActiveAction, setAuthorCodeFocus, scriptLevelIssues, scriptPhaseActionRows, setShowFullScriptJson, validationResultIsCurrent, validationSidebarResult, warnings])
  const problemCount = editorIssueDetails.length
  const problemErrorCount = editorIssueDetails.filter(issue => issue.severity === 'error' || issue.severity === 'blocker').length
  const problemWarningCount = editorIssueDetails.filter(issue => issue.severity === 'warning').length
  // The rail lists the authoring checks its own way; every other problem the
  // counts include (validation, replay readiness, the current operation) is
  // listed after them, so the counts and the list agree.
  const authoringIssueIds = new Set([...scriptLevelIssues.map(issue => issue.id), ...actionProblemRows.map(({ issue }) => issue.id)])
  const railAdditionalIssues = editorIssueDetails.filter(issue => !authoringIssueIds.has(issue.id))
  const editorIssueDetailsRef = useRef(editorIssueDetails)
  editorIssueDetailsRef.current = editorIssueDetails
  // "Resolve N blockers": Author, the next blocker selected as Author Problems
  // selects it, and the inspector open on its step with the repair focused.
  // Repeated use walks the blockers in turn; one with nowhere to go opens
  // Author Problems.
  const replayBlockerCursorRef = useRef<string | null>(null)
  const goToReplayBlocker = useCallback(() => {
    const gate = replayStartGateRef.current
    const blockers = gate.kind === 'blocked' ? gate.blockers : []
    activateWorkspaceTab('author')
    openCenterTab(ACTION_LIST_TAB_ID)
    setNarrowAuthorPane('editor')
    const last = blockers.findIndex(blocker => blocker.id === replayBlockerCursorRef.current)
    const next = blockers.length > 0 ? blockers[(last + 1) % blockers.length] : undefined
    replayBlockerCursorRef.current = next?.id ?? null
    const row = next && editorIssueDetailsRef.current.find(issue => issue.id === next.id)
    if (!next || !row?.onSelect) {
      setShowAuthorProblems(true)
      return
    }
    row.onSelect()
    // An editor check's row focuses its own field; there is no repair to focus.
    if (next.location && next.source !== 'authoring') focusReplayBlockerRepair(next.location)
  }, [activateWorkspaceTab, focusReplayBlockerRepair, openCenterTab])
  goToReplayBlockerRef.current = goToReplayBlocker
  // An applied repair removes the control that had focus. Once the editor has
  // adopted the repaired copy, focus moves on deliberately: to the next
  // blocker's repair while replay is still blocked, else to the inspector's
  // heading, else to the Debug control. Focus the author moved elsewhere
  // while the apply ran stays there.
  useEffect(() => {
    if (!repairFocusRequest) return
    const active = document.activeElement
    if (active && active !== document.body && !active.closest('[data-blocker-repair]')) return
    if (replayStartGateRef.current.kind === 'blocked') {
      goToReplayBlockerRef.current()
      return
    }
    const target = editorElementRef.current?.querySelector<HTMLElement>('.author-main-action [data-inspector-focus]')
      || editorElementRef.current?.querySelector<HTMLElement>('[data-inspector-focus]')
      || document.querySelector<HTMLElement>('.topbar-debug-action-run')
    target?.focus()
  }, [repairFocusRequest])
  // A refused start's notice is worded from what blocks the draft now; a
  // refusal of a saved copy the draft does not match asks for a save.
  const replayStartNotice = (() => {
    if (replaying || nativeReplayBusy) return null
    if (staleStoredReplayRefusal) {
      const count = storedGateProblemCount(storedReplayGateIssues)
      return { kind: 'save-first' as const, text: `Debug did not start: the saved script still has ${count} ${count === 1 ? 'problem that blocks' : 'problems that block'} replay. Save your changes, then debug.` }
    }
    if (!appliedReplayRefusal) return null
    const blockers = replayGate.kind === 'blocked' ? replayGate.blockers : []
    if (blockers.length === 0) {
      // A refusal naming nothing the editor lists keeps the controller's words.
      if (appliedReplayRefusal.blockersAtRefusal === 0) return { kind: 'message' as const, text: `Debug did not start: ${appliedReplayRefusal.refusal.message}` }
      // Resolved since: the blockers the editor listed for it are gone, so
      // nothing is left to say (nor is anything before its gate settles).
      const listed = appliedReplayRefusal.editorBlockerIds
      if (listed === null || listed.length > 0) return null
      // The editor lists none of the blockers the controller refused for (a
      // project secret it could not resolve though its status reads
      // configured): the refusal's own line names them, and Debug stays
      // available for a retry once they are fixed.
      return { kind: 'message' as const, text: appliedReplayRefusal.refusedSummary }
    }
    return { kind: 'blocked' as const, text: replayRefusalSummary(blockers, blocker => blocker.location ? actionBreadcrumb(script, blocker.location) : undefined) }
  })()
  // Open a script on the first problem Author Problems lists, else the first
  // action, rather than an empty "select an action" pane: from the problems
  // already computed for the hydrated script, so a large import pays nothing
  // extra. Selection only; keyboard focus stays, and Source keeps the whole
  // script, positioned on that action.
  useEffect(() => {
    if (!pendingOpeningFocusRef.current || pendingOpeningFocusRef.current !== script) return
    pendingOpeningFocusRef.current = null
    if (authorCodeFocus) return
    const opening = openingEditorFocus(
      actionProblemRows.filter(({ issue }) => issue.severity === 'error').map(({ row }) => row),
      readinessIssues,
      scriptPhaseActionRows,
    )
    if (!opening) return
    setActiveAction(opening.phase === 'action' ? opening.actionIndex : null)
    setAuthorCodeFocus(opening)
    setShowFullScriptJson(true)
  }, [actionProblemRows, authorCodeFocus, readinessIssues, script, scriptPhaseActionRows, setActiveAction, setAuthorCodeFocus, setShowFullScriptJson])
  const toggleSelectedBreakpoint = toggleShortcutBreakpoint

  const convergenceItems = [
    {
      key: 'repair',
      label: 'Repair',
      status: repairSuggestions.length > 0 ? `${repairSuggestions.length} suggested` : 'done',
    },
    {
      key: 'replay',
      label: 'Debug evidence',
      status: debugEvidenceStatus,
    },
    {
      key: 'save',
      label: 'Approval readiness',
      status: approvalReady ? 'ready' : 'needs evidence',
    },
  ]
  const handleRunTo = async (target: ScriptDebugBreakpoint) => {
    const rt = readLiveReplayShortcutRuntime()
    if (rt.nativeBusy || rt.multi) return
    if (!rt.run) { await handleReplay({ startPaused: false, runTo: target }); return }
    if (!rt.id || !rt.paused) return
    const sid = rt.id
    try {
      const next = [{ ...target, once: true }, ...debugBreakpointsRef.current.filter(bp => !bp.once)]
      const updated = await performDebugMutation(() => api.updateScriptDebugBreakpoints(sid, next))
      if (!updated) return
      if (updated.session) setDebugBreakpoints(updated.session.breakpoints || [])
      await performDebugMutation(() => api.resumeScriptDebugSession(sid))
    } catch (cause) {
      if (!handleSessionHostLostError(cause)) {
        setError(getErrorMessage(cause, 'Could not run to the selected action'))
      }
    }
  }
  const topbarActions = {
    tab: activateWorkspaceTab,
    close: handleCloseEditor,
    ret: onReturnToScenario,
    pause: handlePauseResumeReplay,
    run: handleReplay,
    runTo: handleRunTo,
    step: handleStepReplay,
    stop: handleStopReplay,
    save: handleSave,
    hist: () => setShowHistory(true),
    probs: () => {
      if (workspaceTabRef.current === 'debug') {
        setDebuggerBottomTab('problems')
        setDebugDockExpandNonce(value => value + 1)
      } else {
        setShowAuthorProblems(true)
      }
    },
  }
  const topbarActionHandlersRef = useRef(topbarActions)
  topbarActionHandlersRef.current = topbarActions
  // The script is renamed in place in the top bar (the outline keeps only the
  // steps); the handler goes through a ref so typing does not rebuild it.
  const renameScriptRef = useRef((name: string) => updateField('name', name))
  renameScriptRef.current = (name: string) => updateField('name', name)
  const duplicateScriptNameNotice = `Another script in this folder is already named “${script.name.trim()}”. Both are kept; rename this one to tell them apart.`
  const hasCloseHandler = Boolean(onClose)
  const hasReturnToScenario = Boolean(onReturnToScenario)
  const scriptTopbarContribution = useMemo<TopbarContribution>(() => ({
    id: 'script-editor',
    priority: 80,
    title: currentDraftScript.name || (scriptId ? 'Edit script' : 'Create script'),
    titleNode: (
      <input
        className="topbar-title-input"
        aria-label="Script name"
        aria-invalid={!script.name.trim() || undefined}
        disabled={jsonDirty || Boolean(jsonParseMessage)}
        placeholder="Name this script"
        value={script.name}
        title={!script.name.trim() ? 'Script name is required before saving or debugging.' : duplicateScriptName ? duplicateScriptNameNotice : script.name}
        onChange={event => renameScriptRef.current(event.target.value)}
      />
    ),
    meta: [
      {
        id: 'duplicate-name',
        label: 'Name in use',
        tone: 'warning',
        title: duplicateScriptNameNotice,
        hidden: !duplicateScriptName,
      },
      {
        id: 'problems',
        label: `${problemCount} issue${problemCount === 1 ? '' : 's'}`,
        // Red only when something blocks; warnings alone (placeholders) do not.
        tone: problemErrorCount > 0 ? 'danger' : problemCount > 0 ? 'warning' : 'success',
        onClick: () => topbarActionHandlersRef.current.probs(),
        ariaLabel: `${problemCount} issue${problemCount === 1 ? '' : 's'}. View script issue ${problemCount === 1 ? 'detail' : 'details'}`,
      },
    ],
    controls: (
      <PageViewToggle
        value={workspaceTab}
        ariaLabel="Script workspace"
        className="script-mode-switcher script-page-toggle topbar-page-section-toggle"
        onChange={value => topbarActionHandlersRef.current.tab(value)}
        options={[
          { value: 'author', label: 'Author' },
          { value: 'debug', label: 'Debug', title: debugWorkspaceStatusLabel || undefined },
        ]}
      />
    ),
    secondaryActions: [
      { id: 'script-history', label: 'History', ariaLabel: 'Script history', title: scriptId ? 'View script history' : 'Save the script to view its history', disabled: !scriptId, tone: 'secondary', onClick: () => { topbarActionHandlersRef.current.hist() } },
      { id: 'return-to-scenario', label: 'Return to scenario builder', ariaLabel: 'Return to scenario builder', compactLabel: 'Scenario', hidden: !hasReturnToScenario, tone: 'secondary', onClick: () => { topbarActionHandlersRef.current.ret?.() } },
      { id: 'close-script-editor', label: 'Close', ariaLabel: 'Close script editor', hidden: !hasCloseHandler, tone: 'secondary', onClick: () => { topbarActionHandlersRef.current.close() } },
      { id: 'save-script', label: saving ? 'Saving…' : 'Save', title: saveScriptTitle, ariaLabel: 'Save script', disabled: saveScriptDisabled, tone: 'primary', onClick: () => { void topbarActionHandlersRef.current.save() } },
    ],
  }), [currentDraftScript.name, debugWorkspaceStatusLabel, duplicateScriptName, duplicateScriptNameNotice, hasCloseHandler, hasReturnToScenario, jsonDirty, jsonParseMessage, script.name, problemCount, problemErrorCount, saving, saveScriptDisabled, saveScriptTitle, scriptId, workspaceTab])
  useTopbarContribution(scriptTopbarContribution)
  const [debugIterationCount, setDebugIterationCount] = useState(2)
  // The field's text while it is edited: it may be empty or out of range
  // until it is committed (blur, Enter or a run), so it never snaps back.
  const [debugIterationDraft, setDebugIterationDraft] = useState('2')
  const debugRunMenuRef = useRef<HTMLDivElement | null>(null)
  const debugSessionControlsRef = useRef<HTMLDivElement | null>(null)
  // The last element inside the dropdown that took focus, so a gate change
  // that has already unmounted it (focus fell to <body>) still knows focus was
  // in the menu.
  const debugRunMenuLastFocusRef = useRef<HTMLElement | null>(null)
  // Set when a gate change closes the open menu that held focus: once it has
  // closed, focus moves to the control that replaced it.
  const debugRunMenuRestoreFocusRef = useRef(false)
  const hasEnabledDebugBreakpoint = useMemo(() => hasRunToBreakpointTarget(debugBreakpoints), [debugBreakpoints])
  const debugIterationDraftValid = /^\d+$/.test(debugIterationDraft.trim()) && Number(debugIterationDraft) >= 1 && Number(debugIterationDraft) <= 100
  const commitDebugIterationDraft = () => {
    const parsed = Number.parseInt(debugIterationDraft, 10)
    const next = Number.isFinite(parsed) ? Math.max(1, Math.min(100, parsed)) : debugIterationCount
    setDebugIterationCount(next)
    setDebugIterationDraft(String(next))
    return next
  }
  const closeDebugRunMenu = (returnFocus: boolean) => {
    setDebugRunMenuOpen(false)
    if (returnFocus) debugRunTriggerRef.current?.focus()
  }
  // Escape closes the menu from the trigger, a command or the count field,
  // returns focus to the trigger and goes no further (the Escape shortcut would
  // otherwise also leave the Debug workspace). Each of those handles it itself:
  // the dropdown wrapper is not an interactive element.
  const handleDebugRunMenuEscape = (event: ReactKeyboardEvent<HTMLElement>): boolean => {
    if (!debugRunMenuOpen || event.key !== 'Escape') return false
    event.preventDefault()
    event.stopPropagation()
    closeDebugRunMenu(true)
    return true
  }
  const debugRunMenuItems = () => Array.from(debugRunMenuRef.current?.querySelectorAll<HTMLButtonElement>('#debug-run-menu [role="menuitem"]:not(:disabled)') || [])
  // Which command an opening focuses: ArrowUp on the closed trigger opens on
  // the last one, every other way of opening on the first.
  const debugRunMenuOpenFocusRef = useRef<'first' | 'last'>('first')
  // The menu closes whenever its dropdown is not shown or its trigger is
  // disabled: a blocker or a save-first gate that arrives while it is open
  // replaces the dropdown, and a stale open state would keep its window
  // Escape listener and reopen with the dropdown.
  useEffect(() => {
    if (!((replaying && !isReplayPaused) || workspaceTab !== 'debug' || (!replaying && (replayGateButton.intent !== 'start' || replayGateButton.disabled)))) return
    if (debugRunMenuOpen) {
      const active = document.activeElement
      const lastFocus = debugRunMenuLastFocusRef.current
      const hadFocus = Boolean(active && debugRunMenuRef.current?.contains(active))
        || ((!active || active === document.body) && Boolean(lastFocus) && !lastFocus?.isConnected)
      if (hadFocus) debugRunMenuRestoreFocusRef.current = true
    }
    setDebugRunMenuOpen(false)
  }, [debugRunMenuOpen, isReplayPaused, replaying, workspaceTab, replayGateButton.intent, replayGateButton.disabled])
  useEffect(() => {
    if (!debugRunMenuOpen) {
      // A gate change closed the menu under keyboard focus: hand focus to the
      // trigger or the control that replaced it ("Resolve N blockers", "Save
      // and debug", a run control), or to the session bar itself when every
      // control in it is disabled, rather than leaving it on <body>.
      if (!debugRunMenuRestoreFocusRef.current) return
      debugRunMenuRestoreFocusRef.current = false
      const active = document.activeElement
      if (active && active !== document.body) return
      const group = debugSessionControlsRef.current
      if (!group) return
      const button = group.querySelector<HTMLElement>('button:not(:disabled)')
      if (button) {
        button.focus({ preventScroll: true })
        return
      }
      // The bar takes focus only for this hand-off, so a click on it never does.
      group.tabIndex = -1
      group.addEventListener('blur', () => { group.removeAttribute('tabindex') }, { once: true })
      group.focus({ preventScroll: true })
      return
    }
    // The menu opens with its first command focused, or its last after
    // ArrowUp on the trigger (WAI-ARIA menu button pattern).
    const items = Array.from(debugRunMenuRef.current?.querySelectorAll<HTMLButtonElement>('#debug-run-menu [role="menuitem"]:not(:disabled)') || [])
    const focusEnd = debugRunMenuOpenFocusRef.current
    debugRunMenuOpenFocusRef.current = 'first'
    ;(focusEnd === 'last' ? items[items.length - 1] : items[0])?.focus({ preventScroll: true })
    // A press or an Escape outside the menu closes it; Escape goes no further,
    // so the Escape shortcut does not also leave the Debug workspace.
    const outside = (event: Event) => !(event.target instanceof Node) || !debugRunMenuRef.current?.contains(event.target)
    const onDown = (event: globalThis.MouseEvent) => {
      if (!outside(event)) return
      setDebugRunMenuOpen(false)
    }
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.key !== 'Escape' || !outside(event)) return
      // With the dropdown gone, the Escape belongs to whatever has focus.
      if (!debugRunMenuRef.current) {
        setDebugRunMenuOpen(false)
        return
      }
      event.preventDefault()
      event.stopPropagation()
      setDebugRunMenuOpen(false)
      debugRunTriggerRef.current?.focus()
    }
    window.addEventListener('mousedown', onDown)
    window.addEventListener('keydown', onKeyDown, true)
    return () => {
      window.removeEventListener('mousedown', onDown)
      window.removeEventListener('keydown', onKeyDown, true)
    }
  }, [debugRunMenuOpen])
  // The step controls belong to the debug session, beside its evidence: the
  // top bar keeps Save, while Debug and the active session controls lead the
  // debugger's session bar above the left rail.
  const debugControlActions = useMemo<TopbarAction[]>(() => [
    {
      id: 'step-debug',
      label: 'Step',
      compactLabel: 'Step',
      icon: <DebugTopbarIcon kind="step" />,
      className: 'topbar-debug-action topbar-debug-action-step',
      hidden: workspaceTab !== 'debug' || !replaying,
      title: multiVUserDisabledTitle || 'Step to next action',
      tone: 'secondary',
      disabled: stepReplayDisabled || Boolean(multiVUserDisabledTitle),
      onClick: () => { void topbarActionHandlersRef.current.step('into') },
    },
    {
      id: 'pause-debug',
      label: isReplayPaused ? 'Continue' : 'Pause',
      compactLabel: isReplayPaused ? 'Continue' : 'Pause',
      icon: <DebugTopbarIcon kind={isReplayPaused ? "run" : "pause"} />,
      className: 'topbar-debug-action topbar-debug-action-pause',
      // Nothing can be paused until the controller admits a session.
      hidden: workspaceTab !== 'debug' || !replaying || !browserReplaySession,
      title: multiVUserDisabledTitle || (isReplayPaused ? 'Continue debugger' : 'Pause debugger'),
      tone: 'secondary',
      disabled: Boolean(multiVUserDisabledTitle) || !activeReplaySessionId || !replaying || !browserReplaySession || browserReplaySession.status === 'completed' || browserReplaySession.status === 'failed' || browserReplaySession.status === 'stopped',
      onClick: () => { void topbarActionHandlersRef.current.pause() },
    },
    {
      id: 'step-over-debug',
      label: 'Step Over',
      compactLabel: 'Over',
      icon: <DebugTopbarIcon kind="stepOver" />,
      className: 'topbar-debug-action topbar-debug-action-step-over',
      hidden: workspaceTab !== 'debug' || !isReplayPaused,
      title: multiVUserDisabledTitle || 'Step over the current block (run the rest of it, pause after)',
      tone: 'secondary',
      disabled: stepReplayDisabled || Boolean(multiVUserDisabledTitle),
      onClick: () => { void topbarActionHandlersRef.current.step('over') },
    },
    {
      id: 'finish-loop-debug',
      label: 'Finish loop',
      compactLabel: 'Loop',
      icon: <DebugTopbarIcon kind="loop" />,
      className: 'topbar-debug-action topbar-debug-action-loop',
      hidden: workspaceTab !== 'debug' || !isReplayPaused || !(browserReplaySession?.current_action?.iteration_path?.length || browserReplaySession?.current_action?.iteration != null),
      title: multiVUserDisabledTitle || 'Run to the end of the enclosing loop',
      tone: 'secondary',
      disabled: stepReplayDisabled || Boolean(multiVUserDisabledTitle),
      onClick: () => { void topbarActionHandlersRef.current.step('loop_end') },
    },
    {
      id: 'stop-debug',
      label: 'Stop',
      compactLabel: 'Stop',
      icon: <DebugTopbarIcon kind="stop" />,
      className: 'topbar-debug-action topbar-debug-action-stop',
      hidden: workspaceTab !== 'debug' || !(replaying || nativeReplayBusy),
      title: 'Stop debugger',
      tone: 'danger',
      disabled: !canStopActiveReplay,
      onClick: () => { void topbarActionHandlersRef.current.stop() },
    },
  ], [activeReplaySessionId, browserReplaySession, canStopActiveReplay, isReplayPaused, multiVUserDisabledTitle, nativeReplayBusy, replaying, stepReplayDisabled, workspaceTab])
  const debugSelectedItem = useMemo(
    () => buildDebugRailRenderRows(debugActionRows, replayDebuggerController.effectiveExpandedDebugSequences).find(item => (
      authorCodeFocus
        ? debugRailItemMatchesFocus(item, authorCodeFocus)
        : activeAction !== null && item.row.phase === 'action' && item.row.actionIndex === activeAction && item.depth === 0
    )),
    [activeAction, authorCodeFocus, debugActionRows, replayDebuggerController.effectiveExpandedDebugSequences],
  )
  const debugRunToTarget = useMemo<ScriptDebugBreakpoint | null>(
    () => resolveDebugRunToTarget({
      script,
      selectedReplayEvent,
      selectedEventFromCurrentDraft: effectiveReplayEditableActionsKey !== null && effectiveReplayEditableActionsKey === currentEditableActionsKey,
      selectedDebugRow,
      authorCodeFocus,
      debugSelectedItem,
    }),
    [authorCodeFocus, currentEditableActionsKey, debugSelectedItem, effectiveReplayEditableActionsKey, script, selectedDebugRow, selectedReplayEvent],
  )
  const debugRunDropdownNode = (!replaying || isReplayPaused) && !nativeReplayBusy && workspaceTab === 'debug' && (
    !replaying && replayGateButton.intent !== 'start' ? (
      <TopbarActionButton
        action={{
          id: 'run-debug',
          label: replayGateButton.label,
          compactLabel: replayGateButton.compactLabel,
          icon: <DebugTopbarIcon kind={replayGateButton.icon} />,
          className: `topbar-debug-action ${replayGateButton.intent === 'resolve' ? 'topbar-debug-action-blocker' : 'topbar-debug-action-run'}`,
          title: replayGateButton.title,
          ariaLabel: replayGateButton.ariaLabel,
          tone: replayGateButton.tone,
          disabled: replayGateButton.disabled,
          onClick: () => { void topbarActionHandlersRef.current.run() },
        }}
      />
    ) : (
      <div
        className="debug-run-dropdown"
        ref={debugRunMenuRef}
        onFocus={event => { debugRunMenuLastFocusRef.current = event.target }}
        // Focus leaving the trigger, menu and iteration field (Tab past the
        // field, for one) closes the menu.
        onBlur={event => {
          const next = event.relatedTarget
          if (debugRunMenuOpen && next instanceof Node && !event.currentTarget.contains(next)) setDebugRunMenuOpen(false)
        }}
      >
        <button
          ref={debugRunTriggerRef}
          type="button"
          className="topbar-action-button topbar-action-secondary topbar-debug-action topbar-debug-action-run"
          aria-haspopup="menu"
          aria-expanded={debugRunMenuOpen}
          aria-controls="debug-run-menu"
          disabled={!replaying && replayGateButton.disabled}
          // The menu's modes each choose their own pausing, so the trigger
          // does not echo the start label that follows Step through (start
          // paused); a reason it cannot start still shows.
          title={!replaying && replayGateButton.title !== replayStartButtonLabel ? replayGateButton.title : 'Choose how to run the debugger'}
          onClick={() => {
            if (!debugRunMenuOpen) setDebugIterationDraft(String(debugIterationCount))
            debugRunMenuOpenFocusRef.current = 'first'
            setDebugRunMenuOpen(open => !open)
          }}
          onKeyDown={event => {
            if (handleDebugRunMenuEscape(event)) return
            // ArrowDown on the closed trigger opens the menu on its first
            // command, ArrowUp on its last.
            if (!debugRunMenuOpen && (event.key === 'ArrowDown' || event.key === 'ArrowUp')) {
              event.preventDefault()
              debugRunMenuOpenFocusRef.current = event.key === 'ArrowUp' ? 'last' : 'first'
              setDebugIterationDraft(String(debugIterationCount))
              setDebugRunMenuOpen(true)
            }
          }}
        >
          <span className="topbar-action-icon" aria-hidden="true">
            <DebugTopbarIcon kind={replayGateButton.icon} />
          </span>
          <span className="topbar-action-label">Debug</span>
          <span className="debug-run-dropdown-caret" aria-hidden="true">▾</span>
        </button>
        {debugRunMenuOpen && (
          <div className="debug-run-dropdown-menu">
            <div
              id="debug-run-menu"
              role="menu"
              aria-label="Debug run modes"
              tabIndex={-1}
              onKeyDown={event => {
                if (handleDebugRunMenuEscape(event)) return
                if (event.target instanceof HTMLInputElement) return
                const items = debugRunMenuItems()
                if (items.length === 0) return
                const current = items.indexOf(document.activeElement as HTMLButtonElement)
                const focusAt = (index: number) => { items[(index + items.length) % items.length]?.focus({ preventScroll: true }) }
                switch (event.key) {
                  case 'ArrowDown': focusAt(current + 1); break
                  case 'ArrowUp': focusAt(current < 0 ? items.length - 1 : current - 1); break
                  case 'Home': focusAt(0); break
                  case 'End': focusAt(items.length - 1); break
                  default: return
                }
                event.preventDefault()
                event.stopPropagation()
              }}
            >
              <button
                type="button"
                role="menuitem"
                tabIndex={-1}
                className="debug-run-dropdown-item"
                disabled={replaying}
                title="Run one iteration through to the end, ignoring breakpoints"
                onClick={() => {
                  setDebugRunMenuOpen(false)
                  void topbarActionHandlersRef.current.run({ startPaused: false, ignoreBreakpoints: true, iterations: 1 })
                }}
              >
                Run a single iteration
              </button>
              <button
                type="button"
                role="menuitem"
                tabIndex={-1}
                className="debug-run-dropdown-item debug-run-dropdown-iterations-btn"
                disabled={replaying}
                title="Run the iteration count below through to the end, ignoring breakpoints"
                onClick={() => {
                  const iterations = commitDebugIterationDraft()
                  setDebugRunMenuOpen(false)
                  void topbarActionHandlersRef.current.run({ startPaused: false, ignoreBreakpoints: true, iterations })
                }}
              >
                <span>Run {debugIterationCount} {debugIterationCount === 1 ? 'iteration' : 'iterations'}</span>
              </button>
              <button
                type="button"
                role="menuitem"
                tabIndex={-1}
                className="debug-run-dropdown-item"
                disabled={replaying || !hasEnabledDebugBreakpoint}
                title={!hasEnabledDebugBreakpoint ? 'Set at least one enabled breakpoint to run to a breakpoint' : 'Run and pause at the first enabled breakpoint'}
                onClick={() => {
                  setDebugRunMenuOpen(false)
                  void topbarActionHandlersRef.current.run({ startPaused: false, ignoreBreakpoints: false, iterations: 1 })
                }}
              >
                Run to breakpoint
              </button>
              <button
                type="button"
                role="menuitem"
                tabIndex={-1}
                className="debug-run-dropdown-item"
                disabled={!debugRunToTarget || (replaying ? !isReplayPaused : Boolean(runStartBlockedReason))}
                title={!replaying && runStartBlockedReason ? runStartBlockedReason : !debugRunToTarget ? 'Select an action to run to' : 'Runs prerequisites; during a paused run, stops at the next matching execution'}
                onClick={() => {
                  setDebugRunMenuOpen(false)
                  if (debugRunToTarget) void topbarActionHandlersRef.current.runTo(debugRunToTarget)
                }}
              >
                Run to selected action
              </button>
              <button
                type="button"
                role="menuitem"
                tabIndex={-1}
                className="debug-run-dropdown-item"
                disabled={replaying}
                title="Start paused before the first action"
                onClick={() => {
                  setDebugRunMenuOpen(false)
                  void topbarActionHandlersRef.current.run({ startPaused: true, ignoreBreakpoints: false, iterations: 1 })
                }}
              >
                Run in step mode
              </button>
              <label className="debug-run-dropdown-iterations">
                <span>Iterations</span>
                <input
                  type="number"
                  min={1}
                  max={100}
                  disabled={replaying}
                  aria-label="Iterations to run"
                  aria-describedby="debug-run-iterations-hint"
                  aria-invalid={debugIterationDraftValid ? undefined : true}
                  className="debug-run-iterations-input"
                  value={debugIterationDraft}
                  onChange={event => {
                    const text = event.target.value
                    setDebugIterationDraft(text)
                    const parsed = Number(text)
                    if (/^\d+$/.test(text.trim()) && parsed >= 1 && parsed <= 100) setDebugIterationCount(parsed)
                  }}
                  onBlur={() => { commitDebugIterationDraft() }}
                  onKeyDown={event => {
                    if (handleDebugRunMenuEscape(event)) return
                    if (event.key === 'ArrowLeft' || event.key === 'ArrowRight' || event.key === 'ArrowUp' || event.key === 'ArrowDown' || event.key === 'Home' || event.key === 'End') {
                      event.stopPropagation()
                      return
                    }
                    if (event.key === 'Enter') {
                      event.preventDefault()
                      event.stopPropagation()
                      const iterations = commitDebugIterationDraft()
                      setDebugRunMenuOpen(false)
                      void topbarActionHandlersRef.current.run({ startPaused: false, ignoreBreakpoints: true, iterations })
                    }
                  }}
                />
                <small id="debug-run-iterations-hint" className={debugIterationDraftValid ? undefined : 'debug-run-iterations-invalid'}>1–100</small>
              </label>
              <div role="separator" className="debug-run-dropdown-separator" />
              <button
                type="button"
                role="menuitem"
                tabIndex={-1}
                className="debug-run-dropdown-item"
                disabled={replaying || Boolean(runStartBlockedReason) || Boolean(concurrencyUnsupportedReason)}
                title={replaying ? 'A debug run is already active' : runStartBlockedReason || concurrencyUnsupportedReason || 'Configure and start a multi-VUser debug run against the target'}
                onClick={() => {
                  setDebugRunMenuOpen(false)
                  setConcurrencyDialogInitialConfig(null)
                  setConcurrencyDialogOpen(true)
                }}
              >
                Run with multiple VUsers…
              </button>
            </div>
          </div>
        )}
      </div>
    )
  )
  const debugSessionControls = (
    <div className="debug-session-controls" role="group" aria-label="Debugger controls" ref={debugSessionControlsRef}>
      {debugRunDropdownNode}
      {hasTopbarContributionProvider && debugControlActions.map(action => <TopbarActionButton key={action.id} action={action} />)}
    </div>
  )

  const renderBlockedCenterDocument = (title: string) => (
    <section className="center-document center-document-blocked" aria-label={title}>
      <div className="center-document-header">
        <div>
          <h2 className="panel-title">{title}</h2>
          <p>Structured editing is paused until the DSL JSON parses again.</p>
        </div>
        <button type="button" className="btn btn-sm btn-secondary" onClick={() => selectCenterTab(SCRIPT_JSON_TAB_ID)}>
          Open DSL
        </button>
      </div>
      <div className="center-document-blocked-body">
        <strong>DSL JSON is invalid</strong>
        <span>{jsonParseMessage || 'The current JSON draft could not be parsed.'}</span>
      </div>
    </section>
  )
  const renderStructuredCenterDocument = (title: string, content: ReactNode) => {
    return jsonParseMessage ? renderBlockedCenterDocument(title) : content
  }
  // The data aliases the script reads or changes, and how saved scenarios bind them.
  const debouncedDataUsageSource = useDebouncedLargeScriptSnapshot(
    script,
    totalScriptActionsCount(script) > LARGE_SCRIPT_DEBOUNCE_THRESHOLD,
    initialScript,
  )
  const dataUsage = useMemo(() => scriptDataUsage(debouncedDataUsageSource.script), [debouncedDataUsageSource.script])
  const scenarioDataUsage = useMemo(() => sharedDataUsage(dataUsage), [dataUsage])
  const forEachSources = useMemo(() => forEachSourceOptions(script, dataUsage, linkedDataPoolColumns), [dataUsage, linkedDataPoolColumns, script])
  // A scenario supplies no data: every name the script uses but does not hold
  // is supplied at run time, by a plan entry or a run, or not at all.
  const unboundAliases = useMemo(() => new Set(scenarioDataUsage.map(usage => usage.alias)), [scenarioDataUsage])
  const inspectorStepPath = activeInspectorScope?.subAction ? authorCodeFocus?.stepPath : undefined
  const inspectorStepPathKey = (inspectorStepPath || []).join('/')
  // Only a live-table step's form reads the script's aliases, columns and earlier outputs; an iPad tap's reads the platform.
  const inspectorLiveTableContext = useMemo(() => activeInspectorScope?.action.type === 'live_table'
    ? liveTableFormContext(script, { phase: activeInspectorScope.phase, position: 'before', anchor: { phase: activeInspectorScope.phase, actionIndex: activeInspectorScope.actionIndex, stepPath: inspectorStepPathKey ? inspectorStepPathKey.split('/') : undefined } })
    : activeInspectorScope?.action.type === 'appium_tap' ? appiumTapFormContext(script) : undefined, [activeInspectorScope?.action.type, activeInspectorScope?.actionIndex, activeInspectorScope?.phase, inspectorStepPathKey, script])
  // Stored secrets and their bound values, so the picker offers {{secret.NAME:field}}.
  // The bindings dialog bumps the generation after it creates or rebinds one.
  const secretCatalog = useSecretCatalog(projectId, authoringBaseline?.projection.library_placement.application_id || undefined, Boolean(activeInspectorScope), secretCatalogGeneration)
  // What the selected step can reference (slice: references you pick, not type).
  const referenceScopeActionsSource = useMemo(() => {
    const debounced = debouncedDataUsageSource.script
    if (
      debounced !== script
      && (debounced.init?.length ?? 0) === (script.init?.length ?? 0)
      && (debounced.actions?.length ?? 0) === (script.actions?.length ?? 0)
      && (debounced.teardown?.length ?? 0) === (script.teardown?.length ?? 0)
    ) {
      return debounced
    }
    return script
  }, [debouncedDataUsageSource.script, script])
  const isDebouncedReferenceActions = referenceScopeActionsSource !== script
  const referenceScopeParameters = script.parameters
  const referenceScopeDataSources = script.data_sources
  const referenceScopeConfig = script.config
  const referenceScopeScript = useMemo(
    () => (
      isDebouncedReferenceActions
        ? {
            ...referenceScopeActionsSource,
            parameters: referenceScopeParameters,
            data_sources: referenceScopeDataSources,
            config: referenceScopeConfig,
          }
        : referenceScopeActionsSource
    ),
    [
      isDebouncedReferenceActions,
      referenceScopeActionsSource,
      referenceScopeConfig,
      referenceScopeDataSources,
      referenceScopeParameters,
    ],
  )
  const referenceScope = useMemo(() => {
    if (!activeInspectorScope) return null
    const dataAliases = Object.fromEntries(scenarioDataUsage.map(usage => [usage.alias, usage.columns]))
    return buildReferenceScope(referenceScopeScript, { phase: activeInspectorScope.phase, actionIndex: activeInspectorScope.actionIndex, stepPath: inspectorStepPathKey ? inspectorStepPathKey.split('/') : undefined }, { dataAliases, unboundAliases, linkedColumns: linkedDataPoolColumns, secretCatalog })
  }, [activeInspectorScope?.actionIndex, activeInspectorScope?.phase, inspectorStepPathKey, linkedDataPoolColumns, referenceScopeScript, scenarioDataUsage, secretCatalog, unboundAliases]) // eslint-disable-line react-hooks/exhaustive-deps
  // The selected step's last replay: each check's and saved value's result, re-checked as they are edited.
  const effectiveReplayLayoutKey = activeSavedRun ? activeSavedRun.openedLayoutKey : replayLayoutKey
  const currentLayoutKey = useMemo(() => effectiveReplayLayoutKey === null ? null : stepLayoutKey(script), [effectiveReplayLayoutKey, script])
  // The replay's steps are where they were and the structured script is the one being edited.
  const replayStepsInPlace = effectiveReplayLayoutKey !== null && effectiveReplayLayoutKey === currentLayoutKey && !jsonDirty && !jsonParseMessage
  // Or why a replayed script has no result for this step.
  const checksReplay = useMemo((): { replay: ChecksReplay | null; unavailable: string } => {
    if (!activeInspectorScope || !effectiveReplayReport?.events?.length) return { replay: null, unavailable: '' }
    if (!replayStepsInPlace) return { replay: null, unavailable: jsonDirty || jsonParseMessage ? 'Apply or discard the JSON edits to see each result here.' : 'The steps changed since the last replay: replay again to see each result here.' }
    const at = lastStepEvent(effectiveReplayReport.events, activeInspectorScope.phase, activeInspectorScope.actionIndex, inspectorStepPathKey ? inspectorStepPathKey.split('/') : [])
    if (at < 0) return { replay: null, unavailable: 'This step did not run in the last replay.' }
    return { replay: { event: effectiveReplayReport.events[at], stale: !effectiveEvidenceMatchesCurrentDraft, resolve: replayResolver(mergeReplayVariables(effectiveSeedVariables, effectiveReplayReport.events.slice(0, at))) }, unavailable: '' }
  }, [activeInspectorScope, effectiveEvidenceMatchesCurrentDraft, effectiveReplayReport, effectiveSeedVariables, inspectorStepPathKey, jsonDirty, jsonParseMessage, replayStepsInPlace])
  // What text selected in a replayed response becomes, on the step that received it.
  const eventStep = (event: BrowserReplayEvent): StepPosition | null => {
    if (!['init', 'action', 'teardown'].includes(event.phase)) return null
    const stepPath = replayEventStepPath(event)
    return { phase: event.phase as ScriptActionPhase, actionIndex: event.action_index ?? 0, stepPath: stepPath.length ? stepPath : undefined }
  }
  const stepName = (position: StepPosition) => resolveAuthorJsonScopeByKey(latestCommittedScriptRef.current, authorFocusKey(position))?.action.name || 'the step'
  // Adds to the event's step unless it already has the same check or value; says which.
  const changeEventStep = (event: BrowserReplayEvent, has: (action: Action) => boolean, update: (action: Action) => Action, message: (name: string) => string): boolean => {
    if (structuralEditBlocked()) return false
    const liveScript = latestCommittedScriptRef.current
    const position = eventStep(event)
    const action = position ? resolveAuthorJsonScopeByKey(liveScript, authorFocusKey(position))?.action : undefined
    if (!position || !action || has(action)) return false
    replaceScriptWithHistory(updateStep(liveScript, position, update))
    setSuccess(`${message(stepName(position))} Changes are not saved yet.`)
    setError('')
    return true
  }
  const addCheck = (event: BrowserReplayEvent, assertion: Assertion, message: (name: string) => string) => changeEventStep(event,
    action => (action.assertions || []).some(existing => existing.type === assertion.type && String(existing.expected ?? '') === String(assertion.expected ?? '') && (existing.value ?? '') === (assertion.value ?? '') && !existing.source),
    action => ({ ...action, assertions: [...(action.assertions || []), assertion] }), message)
  const savedValue = (name: string, boundaries: { left: string; right: string }): ScriptExtractorDefinition => ({ name, source: 'body', type: 'boundary', expression: boundaryExpression(boundaries.left, boundaries.right) })
  const responseActions: ResponseActions = {
    offersStatus: checkFamily(script.protocol) === 'http',
    disabledReason: event => !eventStep(event) ? 'This response is not from a step of the script.' : replayStepsInPlace ? '' : jsonDirty || jsonParseMessage ? 'Apply or discard the JSON edits to add from this response.' : 'The steps changed since this replay. Replay again to add from its response.',
    laterUses: (event, text) => { const position = eventStep(event); return position ? laterUses(latestCommittedScriptRef.current, position, text).length : 0 },
    // One status check per step: a different status replaces the numeric one
    // the step has rather than adding a check that can never pass with it.
    onStatus: (event, status) => {
      const checked = responseActions.checkedStatus(event)
      return changeEventStep(event,
        action => (action.assertions || []).some(existing => existing.type === 'status_code' && String(existing.expected ?? '') === String(status) && !existing.source),
        action => {
          const assertions = action.assertions || []
          const index = assertions.findIndex(numericStatusCheck)
          return { ...action, assertions: index < 0 ? [...assertions, { type: 'status_code', expected: status }] : assertions.map((existing, at) => at === index ? { ...existing, expected: status } : existing) }
        },
        name => checked === undefined ? `Added the check “Status is ${status}” to ${name}.` : `Changed the status check on ${name} from ${checked} to ${status}.`)
    },
    checkedStatus: event => {
      const position = eventStep(event)
      const check = position ? resolveAuthorJsonScopeByKey(latestCommittedScriptRef.current, authorFocusKey(position))?.action.assertions?.find(numericStatusCheck) : undefined
      return check ? Number(check.expected) : undefined
    },
    onContains: (event, text) => addCheck(event, { type: checkFamily(latestCommittedScriptRef.current.protocol) === 'http' ? 'text_contains' : 'body_contains', value: text }, name => `Added a check that the response contains it to ${name}.`),
    onSave: (event, selection) => {
      if (!selection.boundaries) return false
      const extractor = savedValue(suggestValueName(event.snapshot?.response_body || '', selection.start, takenVariableNames(latestCommittedScriptRef.current)), selection.boundaries)
      return changeEventStep(event, action => (action.extractors || []).some(existing => existing.type === 'boundary' && (existing.source || 'body') === 'body' && existing.expression === extractor.expression), action => addCorrelationExtractorIfMissing(action, extractor), name => `Saved it as {{var.${extractor.name}}} on ${name}; it is in the step’s Saved values.`)
    },
    onCorrelate: (event, selection) => {
      const liveScript = latestCommittedScriptRef.current
      const position = eventStep(event)
      if (!position || !selection.boundaries) return
      // A value the step already saves this way keeps its name.
      const expression = savedValue('', selection.boundaries).expression
      const saved = resolveAuthorJsonScopeByKey(liveScript, authorFocusKey(position))?.action.extractors?.find(existing => existing.type === 'boundary' && (existing.source || 'body') === 'body' && existing.expression === expression)?.name
      const taken = new Set(takenVariableNames(liveScript))
      if (saved) taken.delete(saved)
      setCorrelationReview({ source: position, sourceName: stepName(position), value: selection.text, boundaries: selection.boundaries, suggestedName: saved || suggestValueName(event.snapshot?.response_body || '', selection.start, taken), taken, uses: laterUses(liveScript, position, selection.text) })
    },
  }
  // The inspector's failing-extractor tester: the step's extractor named name
  // takes the tested source, type and expression in place (its name and other
  // settings stay), so the failing definition is fixed rather than shadowed.
  // It says why when it cannot (extractorUpdateBlocker).
  const replaceEventExtractor = (event: BrowserReplayEvent, name: string, next: Pick<ScriptExtractorDefinition, 'source' | 'type' | 'expression'>): true | string => {
    const liveScript = latestCommittedScriptRef.current
    const position = eventStep(event)
    const action = position ? resolveAuthorJsonScopeByKey(liveScript, authorFocusKey(position))?.action : undefined
    const blocker = extractorUpdateBlocker({
      onStep: Boolean(position),
      jsonUnapplied: isSourceDraftPending() || Boolean(jsonParseMessage),
      stepsInPlace: effectiveReplayLayoutKey !== null && effectiveReplayLayoutKey === currentLayoutKey && Boolean(action),
      hasExtractor: (action?.extractors || []).some(existing => existing.name === name),
    })
    if (blocker || !position || !replayStepsInPlace) return blocker || 'the step changed since this replay.'
    replaceScriptWithHistory(updateStep(liveScript, position, step => ({
      ...step,
      extractors: (step.extractors || []).map(existing => existing.name === name ? { ...existing, ...next, name } : existing),
    })))
    setSuccess(`Updated extractor "${name}" on ${stepName(position)}. Changes are not saved yet.`)
    setError('')
    return true
  }
  const applyCorrelationReview = (name: string, uses: ValueUse[]) => {
    if (!correlationReview) return
    if (structuralEditBlocked()) return
    const extractor = correlationReview.extractor
      ? { ...correlationReview.extractor, name }
      : savedValue(name, correlationReview.boundaries!)
    const result = applyValueCorrelation(latestCommittedScriptRef.current, correlationReview.source, extractor, uses)
    let nextScript = result.script
    const updatedSource = resolveExtractorStepAction(nextScript, correlationReview.source)
    if (updatedSource && !(updatedSource.extractors || []).some(existing => existing.name === extractor.name)) {
      nextScript = updateExtractorStep(nextScript, correlationReview.source, target => addCorrelationExtractorIfMissing(target, extractor))
    }
    replaceScriptWithHistory(nextScript)
    correlationReview.onApplied?.()
    setCorrelationReview(null)
    const summary = uses.length === 0
      ? `Saved {{var.${name}}} on ${correlationReview.sourceName}.`
      : `Saved {{var.${name}}} on ${correlationReview.sourceName} and used it in ${result.replaced} ${result.replaced === 1 ? 'place' : 'places'}.${result.skipped ? ` ${result.skipped} could not be replaced exactly and keep the recorded value.` : ''}`
    setSuccess(`${summary} Undo puts the recorded values back; changes are not saved yet.`)
    setError('')
  }
  // The reference field last focused, for "This step produces" › Insert.
  const referenceInsertTarget = useRef<((expression: string) => void) | null>(null)
  useEffect(() => { referenceInsertTarget.current = null }, [activeInspectorScope?.path])
  // "Make this a parameter" on any field: the field's value in the script JSON,
  // through the occurrence review that offers the same text elsewhere.
  const makeFieldParameter = (request: { field: FieldPath; value: string; from: number; to: number }) => {
    if (!activeInspectorScope) return
    if (isSourceDraftPending() || jsonParseMessage) {
      setError('Apply or reset your Source changes first, then make the parameter.')
      return
    }
    const activeJsonText = getLatestFormattedJson()
    if (activeJsonText !== jsonText) setJsonText(activeJsonText)
    const { phase, actionIndex } = activeInspectorScope
    const collection = phase === 'action' ? 'actions' : phase
    const path = `$.script.${collection}[${actionIndex}]${jsonPathForActionStepPath(inspectorStepPath)}${request.field.map(segment => typeof segment === 'number' ? `[${segment}]` : formatJsonPathKey(segment)).join('')}`
    const occurrence = findJsonStringOccurrences(activeJsonText, request.value).find(item => item.path === path)
    if (!occurrence) {
      setError('That value could not be found in the script JSON; select it in DSL to make it a parameter.')
      return
    }
    // A value written with JSON escapes is taken whole; the offsets of a part would not match.
    const plain = occurrence.rawText === request.value
    const start = plain ? occurrence.from + request.from : occurrence.from
    const end = plain ? occurrence.from + request.to : occurrence.to
    const selected = plain ? request.value.slice(request.from, request.to) : request.value
    openJsonOccurrenceReview({ source: 'json', phase, stepPath: inspectorStepPath, actionIndex, start, end, selectedText: activeJsonText.slice(start, end), existingName: null, requestedName: sanitizeVarName(selected), seedValue: selected })
  }
  // "Add an extractor" for a variable nothing sets: on the nearest earlier step with a response.
  const addExtractorForReference = (name: string) => {
    if (!activeInspectorScope) return
    if (structuralEditBlocked()) return
    const liveScript = latestCommittedScriptRef.current
    const { phase, actionIndex } = activeInspectorScope
    const actions = phaseActionsForScript(liveScript, phase)
    for (let index = actionIndex - 1; index >= 0; index -= 1) {
      const candidate = actions[index]
      if (!candidate || isSourceFunctionAction(candidate) || isControlAction(candidate) || NO_RESPONSE_ACTION_TYPES.has(candidate.type) || HTTP_RUNTIME_ACTION_TYPES.has(candidate.type) || candidate.type === 'native_javascript' || candidate.type.startsWith('browser_')) continue
      updatePhaseActionList(phase, list => list.map((action, at) => at === index ? { ...action, extractors: [...(action.extractors || []), { ...defaultExtractorForProtocol(liveScript.protocol), name }] } : action))
      requestInspectorSection('checks')
      selectAuthorPhaseIndex(phase, index)
      setSuccess(`Added extractor ${name} to ${candidate.name || `step ${index + 1}`}; set what it captures.`)
      setError('')
      return
    }
    setError(`No earlier step in this phase has a response to extract ${name} from.`)
  }
  const referenceFieldContext: ReferenceFieldContextValue = {
    scope: referenceScope,
    linkedColumns: linkedDataPoolColumns,
    onMakeParameter: makeFieldParameter,
    onAddExtractor: addExtractorForReference,
    onCreateParameter: name => {
      if (structuralEditBlocked()) return ''
      pushEditorHistory(latestCommittedScriptRef.current)
      return upsertParameterFromActionEditor({ selectedText: '', requestedName: name, existingName: null })
    },
    registerInsertTarget: insert => { referenceInsertTarget.current = insert },
    releaseInsertTarget: insert => { if (referenceInsertTarget.current === insert) referenceInsertTarget.current = null },
  }
  // Removes a blocked step: a top-level action, or a step inside a block,
  // keeping each block around it valid (removeNestedAction) and the
  // breakpoints on the steps they were set on.
  const deleteBlockedStep = (phase: ScriptActionPhase, actionIndex: number, stepPath?: string[]) => {
    // A pending Source draft would put the step back on Apply, or be lost.
    if (isSourceDraftPending() || jsonParseMessage) {
      setError('Apply or reset your Source changes first, then delete the blocked step.')
      return
    }
    if (!removeStepAt(phase, actionIndex, stepPath)) return
    setSuccess('Removed the blocked step from the draft. Save the script to persist this change.')
    setError('')
  }
  // Removes a top-level action, or a step inside a block, keeping each block
  // around it valid (removeNestedAction) and the breakpoints on their steps.
  const removeStepAt = (phase: ScriptActionPhase, actionIndex: number, stepPath?: string[]) => {
    if (structuralEditBlocked()) return false
    cancelPendingBodyFocus()
    const currentRoot = phaseActionsForScript(latestCommittedScriptRef.current, phase)[actionIndex]
    if (!currentRoot) return false
    const removal = stepPath?.length ? removeNestedAction(currentRoot, stepPath) : null
    if (stepPath?.length && !removal) return false
    if (!removal || removal.replacement.length === 0) {
      removePhaseAction(phase, actionIndex)
    } else {
      updatePhaseActionListAndPruneSla(phase, actions => {
        const root = actions[actionIndex]
        const next = root ? removeNestedAction(root, stepPath) : null
        if (!next) return actions
        actions.splice(actionIndex, 1, ...next.replacement)
        return actions
      })
      remapStepLocations(previous => remapBreakpointsAfterNestedRemoval(previous, phase, actionIndex, removal))
      const shift = removal.replacement.length - 1
      if (shift !== 0 && phase === 'action') setActiveAction(previous => previous !== null && previous > actionIndex ? previous + shift : previous)
      setAuthorCodeFocus({ phase, actionIndex })
    }
    return true
  }
  const deleteBlockedInspectorStep = () => {
    if (!activeInspectorScope) return
    const { phase, actionIndex } = activeInspectorScope
    deleteBlockedStep(phase, actionIndex, activeInspectorScope.subAction ? authorCodeFocus?.stepPath : undefined)
  }

  // Debug's Problems drawer lists the steps whose execution blockers refuse a
  // run under "Blocking replay (N)": each opens on its repair in Author (the
  // problem's own destination) or deletes the blocked step. Only a step's own
  // review code is offered for deletion: a code a save clears (clearedBySave)
  // and a value's dependency code (missing_producer, conditional_producer),
  // located at a step that uses the value, are fixed by supplying the value
  // or saving, not by removing that step, so they stay in the list below.
  const debugReplayBlockers = readinessIssues.flatMap(issue => {
    const location = issue.location
    const listed = railAdditionalIssues.find(candidate => candidate.id === issue.id)
    if (issue.severity !== 'blocker' || !issue.codes?.length || !location || !listed) return []
    if (issue.clearedBySave || issue.variable || issue.codes.every(code => dependencyCodeValue(code))) return []
    return [{ ...listed, onDelete: () => deleteBlockedStep(location.phase, location.actionIndex, location.stepPath) }]
  })

  const clearBlockedInspectorUnexportedHarBody = () => {
    if (!activeInspectorScope) return
    // The commit below rewrites the Source pane from the committed script,
    // which would discard an unapplied JSON draft.
    if (isSourceDraftPending() || jsonParseMessage) {
      setError('Apply or reset your Source changes first, then clear the blocker.')
      return
    }
    const { phase, actionIndex } = activeInspectorScope
    const stepPath = activeInspectorScope.subAction ? authorCodeFocus?.stepPath : undefined
    const targetPath = activeInspectorScope.path.replace(/^script\./, '')
    let nextScript = updateStep(latestCommittedScriptRef.current, { phase, actionIndex, stepPath }, clearUnexportedHarBodyBlockerOnAction)
    const importMeta = nextScript.metadata?.import && typeof nextScript.metadata.import === 'object' && !Array.isArray(nextScript.metadata.import)
      ? { ...(nextScript.metadata.import as Record<string, unknown>) }
      : null
    if (importMeta) {
      const stripFidelityBlockers = (container: Record<string, unknown>) => {
        if (!container.fidelity_report || typeof container.fidelity_report !== 'object' || Array.isArray(container.fidelity_report)) return
        const report = { ...(container.fidelity_report as Record<string, unknown>) }
        if (Array.isArray(report.blockers)) {
          report.blockers = report.blockers.filter(entry => !(typeof entry === 'string' && entry.includes('har_request_body_not_exported') && entry.includes(targetPath)))
        }
        container.fidelity_report = report
      }
      stripFidelityBlockers(importMeta)
      if (importMeta.preserved && typeof importMeta.preserved === 'object' && !Array.isArray(importMeta.preserved)) {
        const preserved = { ...(importMeta.preserved as Record<string, unknown>) }
        stripFidelityBlockers(preserved)
        importMeta.preserved = preserved
      }
      nextScript = { ...nextScript, metadata: { ...(nextScript.metadata || {}), import: importMeta } }
    }
    replaceScriptWithHistory(nextScript)
    setSuccess('Cleared unexported HAR body blocker on this step. Save the script to persist this change.')
    setError('')
  }

  const openReferenceInDataWorkspace = (reference: string) => {
    const [root, name] = reference.split('.')
    if (root === 'param') {
      const index = (script.parameters || []).findIndex(parameter => parameter.name === name)
      if (index >= 0) selectParameterData(index)
    } else {
      const sourceIndex = findDataSourceIndexByName(script.data_sources, name)
      if (sourceIndex !== null) {
        setDataWorkspaceSection('datasets')
        setOpenDataEditor(sourceIndex)
      } else {
        setDataWorkspaceSection('shared')
        setSelectedSharedAlias(name || null)
      }
    }
    openCenterTab('parameter-data')
    setNarrowAuthorPane('editor')
  }

  const focusInlineRequestBody = () => {
    if (!activeInspectorScope) return
    cancelAnimationFrameRef(bodyFocusFrameRef)
    requestInspectorSection('request')
    setAuthorOverview(false)
    openCenterTab(ACTION_LIST_TAB_ID)
    setNarrowAuthorPane('editor')
    const current = activeInspectorScope.action
    if (!isSourceDraftPending() && !saving && !(savedScriptOpening && !scriptId) && current.body === undefined && !current.body_multipart && !current.body_file) {
      updatePhaseAction(activeInspectorScope.phase, activeInspectorScope.actionIndex, 'body', '')
    }
    setPendingBodyFocus(previous => ({ scopePath: activeInspectorScope.path, nonce: (previous?.nonce ?? 0) + 1 }))
  }

  const renderActionInspectorContent = (): ReactNode => {
    if (!activeInspectorScope) return null
    const stepKey = debugSequenceKey(activeInspectorScope.phase, activeInspectorScope.actionIndex)
    const { measure, selectedMarkerName } = resolveActionTransactionSelection(activeInspectorScope)
    const buildInlineSlaProps = (name: string) => ({
      defaultThresholdMs: script.config.transaction_sla?.default_threshold_ms,
      defaultRequiredMetPct: script.config.transaction_sla?.default_required_met_pct,
      effective: resolveEffectiveScriptTransactionSla(script, name),
    })
    return (
      <ForEachSourceContext.Provider value={forEachSources}>
      <ReferenceFieldContext.Provider value={referenceFieldContext}>
        <CatalogFieldDraftContext.Provider value={catalogFieldDrafts.forAction(activeInspectorScope.key, activeInspectorScope.action, { disabled: saving || (savedScriptOpening && !scriptId) || jsonDirty, sourcePending: jsonDirty })}>
        <p className="inspector-selection-path" title={`${actionBreadcrumb(script, authorCodeFocus || activeInspectorScope)} (${activeInspectorScope.path})`}>{actionBreadcrumb(script, authorCodeFocus || activeInspectorScope)}<small>{activeInspectorScope.path}</small></p>
        {measure && (
          <OutlineMeasureCard
            measure={measure}
            label={outlineModel.stepsByKey.get(stepKey)?.label || activeInspectorScope.label}
            sla={buildInlineSlaProps(measure.name)}
            onSaveSla={draft => updateTransactionSlaEntry(measure.name, draft)}
            onClearSla={() => clearTransactionSlaByName(measure.name)}
            onRename={fullName => renameSubTransaction(measure, fullName)}
            onRemove={() => removeSubTransaction(measure)}
          />
        )}
        {selectedMarkerName && (
          <TransactionMarkerSlaCard
            transactionName={selectedMarkerName}
            sla={buildInlineSlaProps(selectedMarkerName)}
            onSaveSla={draft => updateTransactionSlaEntry(selectedMarkerName, draft)}
            onClearSla={() => clearTransactionSlaByName(selectedMarkerName)}
          />
        )}
        <ActionEditor
          inspector
          initialSection={inspectorFocusSection}
          sectionRequest={inspectorSectionRequest}
          onSectionChange={nextSection => {
            if (nextSection !== 'request') cancelPendingBodyFocus()
            setInspectorFocusSection(nextSection)
          }}
          key={activeInspectorScope.path}
          bodyEditor={
            <AuraEnvelopeDraftContext.Provider value={auraEnvelopeDrafts.forAction(activeInspectorScope.key, activeInspectorScope.action)}>
              <LazyLoadBoundary title="The request body editor could not be loaded.">
                <Suspense fallback={<LoadingState what="request body editor" />}>
                  <ActionBodyWorkspace
                    key={activeInspectorScope.path}
                    action={activeInspectorScope.action}
                    index={activeInspectorScope.actionIndex}
                    path={activeInspectorScope.path}
                    parameters={script.parameters || []}
                    script={script}
                    onTemplateTokenChange={setBodyTemplateToken}
                    onInspectReference={reference => {
                      if (reference.startsWith('param.') || reference.startsWith('data.')) {
                        openReferenceInDataWorkspace(reference)
                      } else {
                        setShowFullScriptJson(true)
                        openCenterTab(SCRIPT_JSON_TAB_ID)
                      }
                    }}
                    onUpdate={(field, value) => updatePhaseAction(activeInspectorScope.phase, activeInspectorScope.actionIndex, field, value)}
                    onSetContentType={mime => updatePhaseActionObject(activeInspectorScope.phase, activeInspectorScope.actionIndex, current => setActionContentTypeHeader(current, mime))}
                    onParameterize={draft => openParameterizeChoice({ ...draft, phase: activeInspectorScope.phase, stepPath: authorCodeFocus?.stepPath })}
                  />
                </Suspense>
              </LazyLoadBoundary>
            </AuraEnvelopeDraftContext.Provider>
          }
          action={activeInspectorScope.action}
          index={activeInspectorScope.actionIndex}
          parameters={script.parameters || []}
          onUpdate={(idx, field, value) => updatePhaseAction(activeInspectorScope.phase, idx, field, value)}
          onAddExtractor={(idx) => addPhaseExtractor(activeInspectorScope.phase, idx)}
          onUpdateExtractor={(actionIdx, extIdx, field, value) => updatePhaseExtractor(activeInspectorScope.phase, actionIdx, extIdx, field, value)}
          onRemoveExtractor={(actionIdx, extIdx) => removePhaseExtractor(activeInspectorScope.phase, actionIdx, extIdx)}
          onAddAssertion={(idx, assertion) => addPhaseAssertion(activeInspectorScope.phase, idx, assertion)}
          onUpdateAssertion={(actionIdx, assertionIdx, field, value) => updatePhaseAssertion(activeInspectorScope.phase, actionIdx, assertionIdx, field, value)}
          onRemoveAssertion={(actionIdx, assertionIdx) => removePhaseAssertion(activeInspectorScope.phase, actionIdx, assertionIdx)}
          onUpdateHeader={(actionIdx, oldKey, newKey, value) => updatePhaseHeader(activeInspectorScope.phase, actionIdx, oldKey, newKey, value)}
          onRemoveHeader={(actionIdx, key) => removePhaseHeader(activeInspectorScope.phase, actionIdx, key)}
          onUpdateMetadata={(actionIdx, oldKey, newKey, value) => updatePhaseMetadata(activeInspectorScope.phase, actionIdx, oldKey, newKey, value)}
          onRemoveMetadata={(actionIdx, key) => removePhaseMetadata(activeInspectorScope.phase, actionIdx, key)}
          onBeginParameterEdit={(draft) => openParameterizeChoice({ ...draft, phase: activeInspectorScope.phase, stepPath: authorCodeFocus?.stepPath })}
          methodColor={methodColor}
          protocol={script.protocol}
          scriptHTTPVersion={script.config.http?.version}
          scriptHTTPContext={script.config}
          isBrowserScript={isBrowserScript}
          isJmsScript={isJmsScript}
          isSoapScript={isSoapScript}
          issues={(actionIssueBuckets[activeInspectorScope.phase]?.[activeInspectorScope.actionIndex] || []).filter(issue => JSON.stringify(issue.stepPath || []) === JSON.stringify(authorCodeFocus?.stepPath || []))}
          catalogContext={inspectorLiveTableContext}
          onOpenSource={() => { setShowFullScriptJson(false); openCenterTab(SCRIPT_JSON_TAB_ID); setNarrowAuthorPane('editor') }}
          onOpenThinkTimeSettings={() => { selectRuntimeSettingsSection('think'); openCenterTab('runtime-settings'); setNarrowAuthorPane('editor') }}
          checksReplay={checksReplay.replay}
          checksUnavailable={checksReplay.unavailable}
          blockerRepair={<LazyLoadBoundary title="The blocker repair panel could not be loaded."><Suspense fallback={null}><ScriptBlockerRepairPanel scriptId={scriptId} projectId={projectId} baseline={authoringBaseline}
            blockedReason={scriptId && authoringRevisionState !== 'ready' ? authoringRevisionState === 'loading' ? 'Loading the saved script. Its repairs are available once it has loaded.' : 'Load and review the current version of the script before repairing it.' : undefined}
            script={script} bodySource={protectedBodySource} action={activeInspectorScope.action} actionPath={activeInspectorScope.path.replace(/^script\./, '')}
            dirty={scriptEditorDirty} sourcePending={Boolean(jsonDirty || jsonParseMessage)} saving={saving} onSaveFirst={() => { void saveScript({ keepAuthoringOpen: true }) }}
            onApplied={response => scriptRepairAppliedRef.current(response)} onReconcile={handleScriptRepairReconcile}
            onDeleteStep={deleteBlockedInspectorStep}
            onOpenBody={focusInlineRequestBody}
            onClearUnexportedHarBodyBlocker={clearBlockedInspectorUnexportedHarBody} /></Suspense></LazyLoadBoundary>}
        />
        </CatalogFieldDraftContext.Provider>
      </ReferenceFieldContext.Provider>
      </ForEachSourceContext.Provider>
    )
  }
  // A new table step at the insertion point: what is set before it, and the names in use.
  const insertSharedData = useMemo((): InsertSharedData => ({
    usage: dataUsage,
    context: alias => {
      const anchored = effectiveInsertPosition !== 'end' && Boolean(insertAnchorAction) && Boolean(authorCodeFocus)
      const point: InsertionPoint = anchored
        ? {
            phase: insertPhase,
            position: effectiveInsertPosition,
            anchor: { phase: insertPhase, actionIndex: authorCodeFocus!.actionIndex, stepPath: authorCodeFocus!.stepPath },
            ...(effectiveInsertPosition === 'inside' && effectiveInsertInsideSlot ? { insideSlot: effectiveInsertInsideSlot } : {}),
          }
        : { phase: insertPhase, position: 'end' }
      return {
        alias,
        columns: dataUsage.find(usage => usage.alias === alias)?.columns || [],
        taken: takenVariableNames(script),
        names: scriptActionNames(script),
        earlier: liveTableFormContext(script, point).outputs,
        variables: earlierVariables(script, point),
      }
    },
  }), [authorCodeFocus, dataUsage, effectiveInsertInsideSlot, effectiveInsertPosition, insertAnchorAction, insertPhase, script])
  // A step the data panel names: select it in the action list.
  const focusDataStep = (step: DataAliasStep) => {
    const { phase, actionIndex, stepPath } = step.position
    const row = scriptPhaseActionRows.find(item => item.phase === phase && item.actionIndex === actionIndex)
    if (!row) return
    if (!stepPath?.length) { selectAuthorPhaseAction(row); return }
    focusNestedStep(phase, actionIndex, stepPath, `${phase}:${actionIndex}#${stepPath.join('/')}`, step.name)
  }
  const renderActionLibrary = () => <details className="action-library"><summary>Add action from a block</summary><div className="action-library-body">
                  <div className="starter-blocks-panel">
                    <div className="starter-blocks-header">
                      <strong>Starter Blocks</strong>
                      <span>{starterTemplates.length}</span>
                    </div>
                    <div className="starter-blocks-list">
                      {starterTemplates.map((template) => (
                        <button key={template.key} type="button" className="starter-block-card" onClick={() => addActionTemplate(template.key)}>
                          <strong>{template.label}</strong>
                          <span>{template.description}</span>
                        </button>
                      ))}
                    </div>
                  </div>
                {authoringComponents.length > 0 && (
                  <section className="outline-section reusable-blocks-section">
                    <div className="actions-sidebar-header outline-section-header">
                      <button
                        type="button"
                        className="outline-section-toggle"
                        aria-expanded={!reusableBlocksCollapsed}
                        onClick={() => setReusableBlocksCollapsed(collapsed => !collapsed)}
                      >
                        <span aria-hidden="true" className="outline-section-chevron">{reusableBlocksCollapsed ? '▸' : '▾'}</span>
                        <span>
                          <strong>Reusable blocks</strong>
                          <small>
                            {authoringComponents.length} block{authoringComponents.length === 1 ? '' : 's'}
                            {` · inserts ${effectiveInsertPosition === 'end' ? `at end of ${insertPhase === 'action' ? 'Actions' : humanActionType(insertPhase)}` : effectiveInsertPosition === 'inside' ? (insertInsideSlots.length > 1 ? `inside selected block (${insertInsideSlots.find(slot => slot.value === effectiveInsertInsideSlot)?.label || insertInsideSlots[0].label})` : 'inside selected block') : `${effectiveInsertPosition} selected action`}`}
                          </small>
                        </span>
                      </button>
                    </div>
                    {!reusableBlocksCollapsed && (
                      <div className="starter-blocks-panel reusable-blocks-panel">
                        <div className="starter-blocks-list">
                          {AUTHORING_COMPONENT_GROUPS.map(group => {
                            const groupComponents = authoringComponents.filter(component => !isSavedBlock(component) && component.kind === group.kind)
                            if (groupComponents.length === 0) return null
                            return (
                              <div key={group.kind} className="reusable-blocks-group">
                                <span className="reusable-blocks-group-label">{group.label}</span>
                                {groupComponents.map(component => (
                                  <TooltipButton
                                    key={component.id}
                                    type="button"
                                    className="starter-block-card"
                                    onClick={() => insertAuthoringComponent(component)}
                                    title={component.usage_notes?.[0] || component.summary}
                                  >
                                    <strong>{component.name}</strong>
                                    <span>{component.summary}</span>
                                  </TooltipButton>
                                ))}
                              </div>
                            )
                          })}
                          {authoringComponents.some(isSavedBlock) && (
                            <div className="reusable-blocks-group">
                              <span className="reusable-blocks-group-label">Your blocks {projectId && <button type="button" className="link-button" onClick={() => setSharedAssetsDialog({ section: 'saved-blocks' })}>Manage saved blocks</button>}</span>
                              {authoringComponents.filter(isSavedBlock).map(component => (
                                <div key={component.id} className="starter-block-card user-block-card">
                                  <TooltipButton
                                    type="button"
                                    className="user-block-insert"
                                    onClick={() => insertAuthoringComponent(component)}
                                    title={component.usage_notes?.[0] || component.summary}
                                  >
                                    <strong>{component.name}</strong>
                                    <span>{component.summary}</span>
                                  </TooltipButton>
                                </div>
                              ))}
                            </div>
                          )}
                        </div>
                      </div>
                    )}
                  </section>
                )}
  </div></details>
  const renderBulkActionTools = () => (
                <details className="advanced-action-tools" open><summary>Bulk action tools</summary>
                <section className="outline-section">
                  <div className="actions-sidebar-header outline-section-header">
                    <button
                      type="button"
                      className="outline-section-toggle"
                      aria-expanded={!outlineActionListCollapsed}
                      onClick={() => setOutlineActionListCollapsed(collapsed => !collapsed)}
                    >
                      <span aria-hidden="true" className="outline-section-chevron">{outlineActionListCollapsed ? '▸' : '▾'}</span>
                      <span>
                        <strong>Action List</strong>
                        <small>{scriptPhaseActionRows.length} executable{scriptPhaseActionRows.length === 1 ? '' : 's'}</small>
                      </span>
                    </button>
                    <div className="actions-sidebar-controls">
                      {blockSelection.size > 0 && (
                        <>
                          {canWrapBlockSelection && (
                            <TooltipButton className="btn btn-sm btn-secondary" onClick={event => { const box = event.currentTarget.getBoundingClientRect(); beginWrapSelectionInTransaction({ x: box.left, y: box.bottom + 4 }) }} title="Wrap the selected actions in a named transaction (timed; SLAs attach to it)">
                              Wrap {blockSelection.size} in transaction
                            </TooltipButton>
                          )}
                          {selectedBlockScopes.length > 0 && (
                            <TooltipButton className="btn btn-sm btn-secondary" onClick={openSaveBlockModal} title="Save the selected actions as a reusable block">
                              Save {selectedBlockScopes.length} as block
                            </TooltipButton>
                          )}
                        </>
                      )}
                    </div>
                  </div>
                  {!outlineActionListCollapsed && (
                    scriptPhaseActionRows.length === 0 ? (
                      <div className="action-list">
                        <div className="action-empty">No actions yet. Click &quot;+ Add Action&quot; above to create one.</div>
                      </div>
                    ) : (
                    <>
                    <div className="action-list-filter">
                      <input
                        type="search" autoComplete="off"
                        className="action-list-filter-input"
                        placeholder="Filter actions…"
                        value={outlineActionFilter}
                        onChange={event => setOutlineActionFilter(event.target.value)}
                        aria-label="Filter the action list by name, type, or target"
                      />
                      {hasSourceTransactionMarkers && (
                        <button
                          type="button"
                          className="btn btn-sm btn-ghost"
                          aria-pressed={!outlineShowMarkers}
                          data-testid="action-list-hide-markers"
                          title="Hide raw transaction marker rows in this bulk table (synced with Outline Show markers)"
                          onClick={() => changeOutlineShowMarkers(!outlineShowMarkers)}
                        >
                          Hide markers
                        </button>
                      )}
                      {(outlineActionFilter.trim() || effectiveActionListHideMarkers) && (
                        <span className="action-list-filter-count" aria-live="polite">{filteredActionRows.length}/{scriptPhaseActionRows.length}</span>
                      )}
                    </div>
                    {filteredActionRows.length === 0 ? (
                      <div className="action-list">
                        <div className="action-empty">{outlineActionFilter.trim() ? `No actions match “${outlineActionFilter.trim()}”.` : 'No non-marker actions.'}</div>
                      </div>
                    ) : (
                    <div className="action-table">
                    <div className="action-table-head" aria-hidden="true">
                      <span className="action-cell action-cell-gutter" />
                      <span className="action-cell action-col-step">Step</span>
                      <span className="action-cell action-col-type">Type</span>
                      <span className="action-cell action-col-name">Name</span>
                      <span className="action-cell action-col-txn">Txn</span>
                      <span className="action-cell action-col-signals">Info</span>
                    </div>
                    <div className="action-list" ref={actionListScrollRef}>
                      <div className="action-list-virtual" style={virtualizeActions ? { height: actionListVirtualizer.getTotalSize(), position: 'relative' } : undefined}>
                      {actionRowsToRender.map(({ item, virtualItem }) => {
                        const row = item.row
                        const { action: a, actionIndex: i, phase, phaseLabel } = row
                        const virtualRowProps = {
                          'data-index': virtualItem ? virtualItem.index : undefined,
                          ref: virtualItem ? actionListVirtualizer.measureElement : undefined,
                          style: virtualItem ? ({ position: 'absolute' as const, top: 0, left: 0, width: '100%', transform: `translateY(${virtualItem.start}px)` }) : undefined,
                        }
                        // Nested rows (sub-requests of an http_sequence, control-flow leaves,
                        // and nested containers) render as lightweight indented rows. Top-level
                        // rows keep the full editing affordances below.
                        if (item.kind === 'leaf') {
                          const leafIndent = nestedNameIndent(item.depth)
                          const leafBreakable = debugRailItemTakesBreakpoint(item)
                          const leafBpKey = item.requestIndex != null
                            ? debugBreakpointKey(phase, i, item.requestIndex)
                            : debugStepPathKey(phase, i, item.stepPath)
                          const leafBpActive = leafBreakable && debugBreakpointKeys.has(leafBpKey)
                          const leafLabel = item.requestIndex != null ? `Request ${item.requestIndex + 1}` : humanizeStepSegment(item.stepPath[item.stepPath.length - 1] || '')
                          const requestIndex = item.requestIndex
                          const stepPath = item.stepPath
                          const leafActive = debugRailItemMatchesFocus(item, authorCodeFocus)
                          const leafBpHandler = () => requestIndex != null
                            ? void toggleDebugBreakpoint(phase, i, requestIndex)
                            : void toggleStepPathBreakpoint(phase, i, stepPath)
                          return (
                            <div
                              key={item.key}
                              {...virtualRowProps}
                              className={`action-item action-item-nested ${leafActive ? 'active' : ''} ${leafBpActive ? 'has-breakpoint' : ''}`}
                            >
                              <div className="action-cell action-cell-gutter">
                                <input
                                  type="checkbox"
                                  className="action-block-select"
                                  checked={blockSelection.has(item.key)}
                                  aria-label={`Select ${item.childAction.name || leafLabel} for a reusable block`}
                                  title="Select for 'Save as block'"
                                  onChange={() => toggleBlockSelection(item.key)}
                                />
                                {leafBreakable ? (
                                  <TooltipButton
                                    type="button"
                                    className={`action-breakpoint-button ${leafBpActive ? 'active' : ''}`}
                                    disabled={Boolean(multiVUserDisabledTitle)}
                                    aria-label={multiVUserDisabledTitle || `${leafBpActive ? 'Remove' : 'Set'} breakpoint on ${leafLabel}`}
                                    title={multiVUserDisabledTitle || `${leafBpActive ? 'Remove' : 'Set'} breakpoint on ${leafLabel}`}
                                    onClick={() => { leafBpHandler() }}
                                  >
                                    <span aria-hidden="true" />
                                  </TooltipButton>
                                ) : (
                                  <span className="action-breakpoint-spacer" aria-hidden="true" />
                                )}
                              </div>
                              <button
                                type="button"
                                className="action-row-select-btn"
                                onClick={() => selectAuthorNestedItem(item)}
                              >
                                <span className="action-cell action-phase-label" title={leafLabel}>{leafLabel}</span>
                                <span className="action-cell action-method" style={{ color: methodColor(item.method) }} title={item.method}>{item.method}<span className="sr-only"> Select </span></span>
                                <span className="action-cell action-name-text" style={leafIndent} title={item.childAction.name || leafLabel}>{item.childAction.name || leafLabel}</span>
                                <span className="action-cell action-cell-txn" />
                                <span className="action-cell action-item-signals" />
                              </button>
                            </div>
                          )
                        }
                        if (item.kind === 'container' && item.depth > 0) {
                          const nameIndent = nestedNameIndent(item.depth)
                          const containerActive = expandedAuthorContainers.has(item.key)
                          const containerSelected = debugRailItemMatchesFocus(item, authorCodeFocus)
                          const containerBreakable = debugRailItemTakesBreakpoint(item)
                          const containerBpKey = debugStepPathKey(phase, i, item.stepPath)
                          const containerBpActive = containerBreakable && debugBreakpointKeys.has(containerBpKey)
                          const typeLabel = compactOutlineContainerBadge(item.containerType)
                          return (
                            <div key={item.key} {...virtualRowProps} className={`action-item action-item-nested lifecycle-action ${containerSelected ? 'active' : ''} ${containerBpActive ? 'has-breakpoint' : ''}`}>
                              <div className="action-cell action-cell-gutter">
                                <input
                                  type="checkbox"
                                  className="action-block-select"
                                  checked={blockSelection.has(item.key)}
                                  aria-label={`Select ${item.name} for a reusable block`}
                                  title="Select for 'Save as block'"
                                  onChange={() => toggleBlockSelection(item.key)}
                                />
                                {containerBreakable ? (
                                  <TooltipButton
                                    type="button"
                                    className={`action-breakpoint-button ${containerBpActive ? 'active' : ''}`}
                                    disabled={Boolean(multiVUserDisabledTitle)}
                                    aria-label={multiVUserDisabledTitle || `${containerBpActive ? 'Remove' : 'Set'} breakpoint on ${item.name}`}
                                    title={multiVUserDisabledTitle || `${containerBpActive ? 'Remove' : 'Set'} breakpoint on ${item.name}`}
                                    onClick={() => { void toggleStepPathBreakpoint(phase, i, item.stepPath) }}
                                  >
                                    <span aria-hidden="true" />
                                  </TooltipButton>
                                ) : (
                                  <span className="action-breakpoint-spacer" aria-hidden="true" />
                                )}
                              </div>
                              <button
                                type="button"
                                className="action-row-select-btn action-row-select-compact"
                                onClick={() => selectAuthorNestedItem(item)}
                              >
                                <span className="action-cell action-phase-label" aria-hidden="true" />
                                <span className="action-cell action-method" style={{ color: methodColor(item.containerType) }} title={item.containerType}>
                                  <span aria-hidden="true" className="action-expand-glyph">{containerActive ? '▾' : '▸'}</span>
                                  {typeLabel}
                                  <span className="sr-only"> Select {item.name}</span>
                                </span>
                              </button>
                              <TooltipButton
                                type="button"
                                className="action-cell action-name-text action-name-toggle"
                                style={nameIndent}
                                title={item.name}
                                aria-label={`${containerActive ? 'Collapse' : 'Expand'} ${item.name}`}
                                aria-expanded={containerActive}
                                onClick={() => toggleAuthorContainer(item.key)}
                              >
                                {item.name}
                              </TooltipButton>
                              <div className="action-cell action-cell-txn" />
                              <div className="action-cell action-item-signals">
                                <span className="action-item-meta"><span className="metric-badge">{item.leafCount} {item.containerType === 'http_sequence' ? 'req' : 'step'}</span></span>
                              </div>
                            </div>
                          )
                        }
                        const isContainerRow = item.kind === 'container'
                        const containerExpanded = isContainerRow && expandedAuthorContainers.has(item.key)
                        const actionBreakpointActive = debugBreakpointKeys.has(debugBreakpointKey(phase, i))
                        const breakpointPhaseLabel = phase === 'action' ? 'action' : phaseLabel
                        const actionBreakpointLabel = `${actionBreakpointActive ? 'Remove' : 'Set'} breakpoint on ${breakpointPhaseLabel} ${i + 1}`
                        const requestCount = actionRequestCount(a)
                        const extractorCount = actionExtractorCount(a)
                        const fallbackCount = actionSelectorFallbackCount(a)
                        const txnMarker = actionTransactionMarker(a)
                        const txnBandCell = transactionBands.get(`${phase}-${i}`)
                        // Only bracket multi-row transactions; a single-action transaction is
                        // already marked by its pill, so a one-row band is just noise.
                        const txnBand = txnBandCell && !(txnBandCell.first && txnBandCell.last) ? txnBandCell : undefined
                        const reviewGated = actionRequiresReview(a)
                        const executionBlockers = actionExecutionBlockers(a)
                        const executionBlocked = executionBlockers.length > 0
                        const controlAction = isControlAction(a)
                        const rowIssues = actionIssueBuckets[phase]?.[i] || []
                        const rowBlockKey = debugSequenceKey(phase, i)
                        const outlineStep = outlineModel.stepsByKey.get(rowBlockKey)
                        const rawStepName = a.name || `${phaseLabel} ${i + 1}`
                        const rowDisplayLabel = outlineStep?.label && outlineStep.label !== rawStepName
                          ? `${outlineStep.label} · ${actionRowLabel(a)}`
                          : actionRowLabel(a)
                        const phaseActionCount = scriptActionsForPhase(script, phase).length
                        const rowActionKind = phase === 'action' ? 'action' : `${phaseLabel.toLowerCase()} action`
                        const rowActive = authorCodeFocus
                          ? authorCodeFocus.phase === phase && authorCodeFocus.actionIndex === i && !authorCodeFocus.stepPath?.length
                          : phase === 'action' && activeAction === i
                        const rowTxnContent = (
                          <>
                            {actionTransactionName(a) ? (
                              <span className="action-txn-pill" title={`Transaction: ${actionTransactionName(a)}`}>
                                ⏱ {actionTransactionName(a)}
                              </span>
                            ) : outlineStep?.measuredAs ? (
                              <span className="action-txn-pill" title={`Sub-transaction: ${outlineStep.measuredAs.name}`}>
                                ⏱ {splitMeasureName(outlineStep.measuredAs.name).child || outlineStep.measuredAs.name}
                              </span>
                            ) : null}
                            {txnMarker && (
                              <span
                                className={`action-txn-marker ${txnMarker.role}`}
                                title={`Transaction ${txnMarker.role === 'start' ? 'start' : 'end'}: ${txnMarker.name}`}
                              >
                                {txnMarker.role === 'start' ? '⟦ TXN' : 'TXN ⟧'} {txnMarker.name}
                              </span>
                            )}
                          </>
                        )
                        const rowSignalsContent = (
                          <>
                            {(executionBlocked || reviewGated || isReviewGatedJavaScriptAction(a)) && (
                              <span
                                className={`action-signal-pill ${executionBlocked ? 'error' : 'warning'}`}
                                title={executionBlocked
                                  ? blockedStepBadgeTitle(a, executionBlockers)
                                  : isReviewGatedJavaScriptAction(a)
                                    ? 'JavaScript review gate — must be reviewed before this script can replay'
                                    : 'Review gate — must be reviewed before this script can replay'}
                              >
                                {executionBlocked ? 'Blocked' : 'Review'}
                              </span>
                            )}
                            {rowIssues.length > 0 && (
                              <span
                                className={`action-signal-pill ${rowIssues.some((issue) => issue.severity === 'error') ? 'error' : 'warning'}`}
                                title={`${rowIssues.length} ${rowIssues.some((issue) => issue.severity === 'error') ? 'problem' : 'warning'}${rowIssues.length === 1 ? '' : 's'} on this action`}
                              >
                                {rowIssues.length}
                              </span>
                            )}
                            {(controlAction || requestCount > 0 || extractorCount > 0 || fallbackCount > 0) && (
                              <span className="action-item-meta">
                                {controlAction && <span className="metric-badge" title="Control block (if / loop / group)">ctrl</span>}
                                {requestCount > 0 && <span className="metric-badge" title={`${requestCount} request${requestCount === 1 ? '' : 's'}`}>{requestCount} req</span>}
                                {extractorCount > 0 && <span className="metric-badge" title={`${extractorCount} extractor${extractorCount === 1 ? '' : 's'}`}>{extractorCount} ext</span>}
                                {fallbackCount > 0 && <span className="metric-badge" title={`${fallbackCount} selector fallback${fallbackCount === 1 ? '' : 's'}`}>{fallbackCount} fb</span>}
                              </span>
                            )}
                          </>
                        )
                        return (
                          <div
                            key={`${phase}-${i}`}
                            data-index={virtualItem ? virtualItem.index : undefined}
                            ref={virtualItem ? actionListVirtualizer.measureElement : undefined}
                            className={`action-item ${rowActive ? 'active' : ''} ${actionBreakpointActive ? 'has-breakpoint' : ''} ${phase !== 'action' ? 'lifecycle-action' : ''} ${txnBand ? 'in-txn-band' : ''} ${txnBand?.first ? 'txn-band-first' : ''} ${txnBand?.last ? 'txn-band-last' : ''}`}
                            title={txnBand ? `Transaction: ${txnBand.name}` : undefined}
                            style={virtualItem ? { position: 'absolute', top: 0, left: 0, width: '100%', transform: `translateY(${virtualItem.start}px)` } : undefined}
                          >
                            <div className="action-cell action-cell-gutter">
                              {phase === 'action' && (
                                <input
                                  type="checkbox"
                                  className="action-block-select"
                                  checked={blockSelection.has(rowBlockKey)}
                                  aria-label={`Select ${a.name || 'action'} for a reusable block`}
                                  title="Select for 'Save as block'"
                                  onChange={() => toggleBlockSelection(rowBlockKey)}
                                />
                              )}
                              <TooltipButton
                                type="button"
                                className={`action-breakpoint-button ${actionBreakpointActive ? 'active' : ''}`}
                                disabled={Boolean(multiVUserDisabledTitle)}
                                aria-label={multiVUserDisabledTitle || actionBreakpointLabel}
                                title={multiVUserDisabledTitle || actionBreakpointLabel}
                                onClick={() => {
                                  void toggleDebugBreakpoint(phase, i)
                                }}
                              >
                                <span aria-hidden="true" />
                              </TooltipButton>
                            </div>
                            {isContainerRow ? (
                              <>
                                <button
                                  type="button"
                                  className="action-row-select-btn action-row-select-compact"
                                  onClick={() => selectAuthorPhaseAction(row)}
                                >
                                  <span className="action-cell action-phase-label" title={`${phaseLabel} ${i + 1}`}>
                                    {phaseLabel} {i + 1}
                                  </span>
                                  <span className="action-cell action-method" style={{ color: methodColor(a.type) }} title={actionTypeSummary(a)}>
                                    <span aria-hidden="true" className="action-expand-glyph">{containerExpanded ? '▾' : '▸'}</span>
                                    {compactOutlineContainerBadge(a.type, Boolean(txnMarker))}
                                    <span className="sr-only"> Select {row.action.name || rowActionKind}</span>
                                  </span>
                                </button>
                                <TooltipButton
                                  type="button"
                                  className="action-cell action-name-text action-name-toggle"
                                  title={rowDisplayLabel}
                                  aria-label={`${containerExpanded ? 'Collapse' : 'Expand'} ${rowDisplayLabel}`}
                                  aria-expanded={containerExpanded}
                                  onClick={() => toggleAuthorContainer(item.key)}
                                >
                                  {rowDisplayLabel}
                                </TooltipButton>
                                <div className="action-cell action-cell-txn">{rowTxnContent}</div>
                                <div className="action-cell action-item-signals">{rowSignalsContent}</div>
                              </>
                            ) : (
                              <button
                                type="button"
                                className="action-row-select-btn"
                                onClick={() => selectAuthorPhaseAction(row)}
                              >
                                <span className="action-cell action-phase-label" title={`${phaseLabel} ${i + 1}`}>{phaseLabel} {i + 1}</span>
                                <span className="action-cell action-method" style={{ color: methodColor(a.type) }} title={actionTypeSummary(a)}>{txnMarker ? 'TXN' : a.type === 'http_sequence' ? 'SEQ' : a.type}<span className="sr-only"> Select </span></span>
                                <span className="action-cell action-name-text" title={rowDisplayLabel}>{rowDisplayLabel}</span>
                                <span className="action-cell action-cell-txn">{rowTxnContent}</span>
                                <span className="action-cell action-item-signals">{rowSignalsContent}</span>
                              </button>
                            )}
                            <div className="action-item-actions">
                              <TooltipButton className="btn-icon" onClick={() => movePhaseAction(phase, i, -1)} disabled={i === 0} aria-label={`Move ${rowActionKind} up`} title="Move up">↑</TooltipButton>
                              <TooltipButton className="btn-icon" onClick={() => movePhaseAction(phase, i, 1)} disabled={i === phaseActionCount - 1} aria-label={`Move ${rowActionKind} down`} title="Move down">↓</TooltipButton>
                              <TooltipButton className="btn-icon" onClick={() => duplicatePhaseAction(phase, i)} aria-label={`Duplicate ${rowActionKind}`} title="Duplicate">⧉</TooltipButton>
                              <TooltipButton className="btn-icon danger" onClick={() => removePhaseAction(phase, i)} aria-label={`Delete ${rowActionKind}`} title="Delete">✕</TooltipButton>
                            </div>
                          </div>
                        )
                      })}
                      </div>
                    </div>
                    </div>
                    )}
                    </>
                    )
                  )}
                </section>
                </details>
  )
  const renderActionListCenterDocument = () => renderStructuredCenterDocument('Action editor', (
    <section className="center-document author-main-action" aria-label="Action editor">
      <div className="author-edit-toolbar">
        {/* Selecting an action in the outline leaves the overview. */}
        <button type="button" className="btn btn-sm btn-secondary" aria-pressed={authorOverview} onClick={() => setAuthorOverview(open => !open)}>Overview & bulk</button>
        <button type="button" className="btn btn-sm btn-primary" onClick={() => addAction(authorCodeFocusRef.current?.phase || 'action')}>+ Add Action</button>
      </div>
      {<div hidden={!authorOverview}>{renderBulkActionTools()}</div>}
      <div hidden={authorOverview}>{activeInspectorScope ? renderActionInspectorContent() : <div className="action-list-center-empty"><h2>Select an action to start editing</h2><p>Use the outline to navigate init, actions, teardown, and nested blocks, or add an action.</p></div>}</div>
    </section>
  ))

  const canEditReplayAction = (event: BrowserReplayEvent): boolean => {
    const key = replayEventStepKey(event)
    return !replaying && !nativeReplayBusy && !jsonParseMessage &&
      effectiveReplayEditableActionsKey !== null &&
      effectiveReplayEditableActionsKey === currentEditableActionsKey &&
      Boolean(key && resolveAuthorJsonScopeByKey(script, key))
  }
  const editReplayAction = (event: BrowserReplayEvent) => {
    if (!canEditReplayAction(event)) return
    const key = replayEventStepKey(event)
    const scope = key ? resolveAuthorJsonScopeByKey(script, key) : null
    if (!key || !scope) return
    changeFollowExecution(false)
    const actionIndex = event.action_index ?? 0
    const phase = event.phase as ScriptActionPhase
    const path = replayEventStepPath(event)
    setAuthorOverview(false)
    requestInspectorSection(scope.action.assertions?.length ? 'checks' : 'request')
    setNarrowAuthorPane('editor')
    setSelectedOutlineParameterName(null)
    activateWorkspaceTab('author')
    openCenterTab(ACTION_LIST_TAB_ID)
    setActiveAction(phase === 'action' && path.length === 0 ? actionIndex : null)
    setAuthorCodeFocus({ phase, actionIndex, stepPath: path, key, label: event.action_name })
    setAuthorRightSidebarCollapsed(false)
    setShowFullScriptJson(false)
    requestInspectorFocus({ phase, actionIndex, stepPath: path }, panel => {
      // The first check's answer: what it expects, else what it looks for.
      const assertions = panel.querySelector('[data-action-section="assertions"]')
      const check = assertions?.querySelector('[data-check-index]') || assertions
      return check?.querySelector<HTMLElement>('[data-check-field="expected"] input, [data-check-field="max"] input')
        || check?.querySelector<HTMLElement>('[data-check-field="value"] input')
        || check?.querySelector<HTMLElement>('input, select')
        || panel.querySelector<HTMLElement>('.action-editor-panel input')
    }, script, true)
  }
  const canRevealReplayAction = (event: BrowserReplayEvent): boolean => {
    const frame = replayFrameForEvent(event)
    if (!frame || frame.action_index < 0 || Boolean(jsonParseMessage) || effectiveReplayEditableActionsKey === null || effectiveReplayEditableActionsKey !== currentEditableActionsKey) return false
    const key = `${frame.phase}:${frame.action_index}${frame.step_path?.length ? `#${frame.step_path.join('/')}` : ''}`
    return Boolean(resolveAuthorJsonScopeByKey(script, key))
  }
  const revealReplayAction = (event: BrowserReplayEvent) => {
    const frame = replayFrameForEvent(event)
    if (!frame || frame.action_index < 0 || Boolean(jsonParseMessage) || effectiveReplayEditableActionsKey === null || effectiveReplayEditableActionsKey !== currentEditableActionsKey) return
    const path = frame.step_path || []
    const key = `${frame.phase}:${frame.action_index}${path.length ? `#${path.join('/')}` : ''}`
    const scope = resolveAuthorJsonScopeByKey(script, key)
    if (!scope) return
    changeFollowExecution(false)
    setAuthorOverview(false)
    requestInspectorSection('request')
    setNarrowAuthorPane('editor')
    setSelectedOutlineParameterName(null)
    activateWorkspaceTab('author')
    openCenterTab(ACTION_LIST_TAB_ID)
    setActiveAction(frame.phase === 'action' && path.length === 0 ? frame.action_index : null)
    setAuthorCodeFocus({ phase: frame.phase, actionIndex: frame.action_index, stepPath: path, key, label: event.action_name || scope.action.name || scope.path })
    setAuthorRightSidebarCollapsed(false)
    setShowFullScriptJson(false)
    requestInspectorFocus({ phase: frame.phase, actionIndex: frame.action_index, stepPath: path }, undefined, script, true)
  }
  const replayEventRequestScope = (event: BrowserReplayEvent) => {
    const key = replayEventStepKey(event)
    const scope = key ? resolveAuthorJsonScopeByKey(script, key) : null
    return scope ? { scope, phase: event.phase as ScriptActionPhase, actionIndex: event.action_index ?? 0, stepPath: replayEventStepPath(event) } : null
  }
  const http3UpgradeScopes = (event: BrowserReplayEvent): HTTP3UpgradeScope[] => {
    const resolved = replayEventRequestScope(event)
    if (!resolved) return []
    // A request with its own policy ignores the script default.
    return resolved.scope.action.http_version ? ['request'] : ['request', 'script']
  }
  const switchReplayEventToHTTP3Upgrade = (event: BrowserReplayEvent, scope: HTTP3UpgradeScope) => {
    if (structuralEditBlocked()) return
    const resolved = replayEventRequestScope(event)
    if (!resolved) return
    const liveScript = latestCommittedScriptRef.current
    let nextScript: ScriptData
    if (scope === 'script') {
      nextScript = { ...liveScript, config: { ...liveScript.config, http: { ...liveScript.config.http, version: 'auto+h3' } } }
    } else {
      const collection = resolved.phase === 'action' ? 'actions' : resolved.phase
      nextScript = { ...liveScript, [collection]: phaseActionsForScript(liveScript, resolved.phase).map((action, index) => index === resolved.actionIndex
        ? updateNestedAction(action, resolved.stepPath, leaf => setHTTPActionVersion(leaf, 'auto+h3')) : action) }
    }
    replaceScriptWithHistory(nextScript)
    setRevalidateAfterEdit(count => count + 1)
  }
  const canInspectRuntimeFrame = (frame: ReplaySourceFrame) => frame.action_index >= 0 && effectiveReplayEditableActionsKey !== null && effectiveReplayEditableActionsKey === currentEditableActionsKey && Boolean(resolveAuthorJsonScopeByKey(script, `${frame.phase}:${frame.action_index}${frame.step_path?.length ? `#${frame.step_path.join('/')}` : ''}`))
  const inspectRuntimeFrame = (frame: ReplaySourceFrame) => {
    if (frame.action_index < 0 || effectiveReplayEditableActionsKey === null || effectiveReplayEditableActionsKey !== currentEditableActionsKey) return
    const key = `${frame.phase}:${frame.action_index}${frame.step_path?.length ? `#${frame.step_path.join('/')}` : ''}`
    const scope = resolveAuthorJsonScopeByKey(script, key)
    if (!scope) return
    changeFollowExecution(false)
    setRuntimeFrameSourcePath(scope.path)
    setSelectedOutlineParameterName(null)
    setActiveAction(null)
    setAuthorCodeFocus({ phase: frame.phase, actionIndex: frame.action_index, stepPath: frame.step_path || [], key, label: scope.action.name || scope.path })
    setShowFullScriptJson(true)
    openCenterTab(SCRIPT_JSON_TAB_ID)
  }
  // The run compared with the script's recording (or an uploaded HAR): the
  // debug Summary's Recording diff, for non-browser scripts with a run.
  // Warm secondary lazy chunks cleanly after first paint scoped by protocol/mode,
  // while test runs warm them immediately so synchronous act() assertions settle.
  useEffect(() => {
    const hasImportMeta = Boolean(script.metadata?.import)
    const warmRelevantChunks = () => {
      void loadJsonAuthoringView().catch(() => {})
      void loadParameterFeatures().catch(() => {})
      void loadScriptRuntimeSettingsView().catch(() => {})
      void loadScriptRuntimeSettingsSidebar().catch(() => {})
      void loadParameterDataDialog().catch(() => {})
      if (isBrowserScript) void loadScriptBrowserEvidence().catch(() => {})
      if (hasImportMeta) void loadImportReviewView().catch(() => {})
      if (projectId) void loadSharedAssetsDialog().catch(() => {})
      if (workspaceTab === 'debug') {
        void loadDebugRuntimeSettingsWorkspace().catch(() => {})
        void loadScriptReplayDebuggerView().catch(() => {})
        void loadDebugCompletionSummary().catch(() => {})
        void loadDebugConcurrencySummary().catch(() => {})
        void loadDebugSavedRuns().catch(() => {})
        if (!isBrowserScript) void loadRecordingDiffPanel().catch(() => {})
      }
    }
    if (import.meta.env.MODE === 'test') {
      warmRelevantChunks()
      void loadImportReviewView().catch(() => {})
      void loadParameterizationReview().catch(() => {})
      void loadSharedAssetsDialog().catch(() => {})
      void loadDebugConcurrencyRunDialog().catch(() => {})
      void loadDebugConcurrencySummary().catch(() => {})
      return undefined
    }
    const win = window as Window & {
      requestIdleCallback?: (cb: () => void, opts?: { timeout: number }) => number
      cancelIdleCallback?: (id: number) => void
    }
    if (typeof win.requestIdleCallback === 'function') {
      const id = win.requestIdleCallback(warmRelevantChunks, { timeout: 1500 })
      return () => win.cancelIdleCallback?.(id)
    }
    const timer = window.setTimeout(warmRelevantChunks, 400)
    return () => window.clearTimeout(timer)
  }, [isBrowserScript, projectId, script.metadata?.import, workspaceTab])
  const recordingDiffVisible = !isBrowserScript
    && !isConcurrencySession(effectiveBrowserReplaySession, activeSavedRun ? undefined : currentRunRef.current?.concurrency)
    && Boolean(effectiveReplayReport)
    && (!activeSavedRun || Boolean(scriptRecordingStatus?.exists))
  useEffect(() => {
    if (!recordingDiffVisible) setRecordingDiffCount(0)
  }, [recordingDiffVisible])
  const recordingDiff = recordingDiffVisible && effectiveReplayReport ? (
    <LazyLoadBoundary title="The recording comparison panel could not be loaded.">
      <Suspense fallback={null}>
        <RecordingDiffPanel
          script={script}
          scriptId={scriptId}
          projectId={projectId}
          report={effectiveReplayReport}
          activeReplaySessionId={activeSavedRun ? activeSavedRun.session.id : activeReplaySessionId}
          session={effectiveBrowserReplaySession}
          replaying={activeSavedRun ? false : replaying}
          replayEditableActionsKey={effectiveReplayEditableActionsKey}
          currentEditableActionsKey={currentEditableActionsKey}
          recordingStatus={scriptRecordingStatus}
          recordingStatusState={scriptRecordingStatusState}
          onRetryRecordingStatus={retryScriptRecordingStatus}
          savedRunContext={activeSavedRun ? {
            name: activeSavedRun.detail.name,
            evidenceTrimmed: activeSavedRun.mode === 'script_debug'
              ? Boolean(activeSavedRun.singleHeader?.evidence_trimmed)
              : Boolean(activeSavedRun.concurrencyHeader?.evidence_trimmed),
            revisionMatchesDraft: savedRunMatchesCurrentDraft,
          } : undefined}
          actionCount={(() => {
            const allCount = collectAllScriptActions(script).length
            return allCount > 0 ? Math.max(allCount, effectiveReplayReport.events?.length || 0) : 0
          })()}
          api={api}
          onAddExtractor={addExtractorDefinition}
          onSummaryCountChange={setRecordingDiffCount}
          onInspectEvent={eventIndex => {
            openCenterTab(isBrowserScript ? BROWSER_REPLAY_TAB_ID : ACTION_LIST_TAB_ID)
            setDebugNarrowPane('editor')
            setDebugDetailCollapsed(false)
            setDebuggerTab('variables')
            setExpandedReplayEvent(eventIndex)
          }}
          onReviewCorrelation={req => {
            const normalizedSource = normalizeExtractorStepRef(req.source, req.source.actionIndex)
            const taken = new Set(takenVariableNames(script))
            let suggestedName = req.suggestedName
            if (taken.has(suggestedName)) {
              for (let suffix = 2; ; suffix++) {
                const candidate = `${req.suggestedName}_${suffix}`
                if (!taken.has(candidate)) { suggestedName = candidate; break }
              }
            }
            setCorrelationReview({
              source: normalizedSource,
              sourceName: req.sourceName,
              value: req.value,
              extractor: req.extractor,
              producerSurfaceLabel: req.producerSurfaceLabel,
              allowExtractorOnly: req.allowExtractorOnly,
              extractorOnlyNote: req.extractorOnlyNote,
              suggestedName,
              taken,
              uses: req.value ? laterUses(script, normalizedSource, req.value) : [],
              onApplied: req.onApplied,
            })
          }}
          onSelectAction={(actionIdx, step) => {
            const normalized = normalizeExtractorStepRef(step, actionIdx)
            const row = scriptPhaseActionRows.find(candidate => candidate.phase === normalized.phase && candidate.actionIndex === normalized.actionIndex)
            activateWorkspaceTab('author')
            if (row) {
              selectAuthorStep(row, normalized.stepPath)
            } else {
              setAuthorOverview(false)
              openCenterTab(ACTION_LIST_TAB_ID)
              setNarrowAuthorPane('editor')
              selectAuthorPhaseIndex(normalized.phase, normalized.actionIndex)
            }
          }}
        />
      </Suspense>
    </LazyLoadBoundary>
  ) : undefined
  const openRecordingDiff = () => {
    setDebugSummaryTabRequest(previous => ({ tab: 'recording-diff', id: (previous?.id ?? 0) + 1 }))
    openCenterTab('debug-summary')
    setDebugNarrowPane('editor')
  }
  const renderCenterTabPanel = (tabId: CenterWorkbenchTabId) => {
    if (tabId === 'debug-summary') {
      const liveSummaryMatches = Boolean(
        debugCompletionSnapshot &&
        debugCompletionSnapshot.session.id === (activeReplaySessionId || replayReport?.replay_session_id || browserReplaySession?.id),
      )
      const activeSummarySnapshot = activeSavedRun
        ? activeSavedRun.snapshot
        : (liveSummaryMatches ? debugCompletionSnapshot : null)
      if (!activeSummarySnapshot) {
        // Without a finished run's summary (a live or paused run, or one whose
        // summary is unavailable), the Recording diff is still reachable here.
        if (!recordingDiff) return <p className="debug-completion-summary">Complete a debug run to view its summary.</p>
        return (
          <div className="debug-completion-summary">
            <p>Complete a debug run to view its summary.</p>
            <LazyLoadBoundary title="The recording comparison summary could not be loaded."><Suspense fallback={null}><DebugSummaryRecordingDiff consumeFocusRequest={consumeRecordingDiffFocus}>{recordingDiff}</DebugSummaryRecordingDiff></Suspense></LazyLoadBoundary>
          </div>
        )
      }
      const returnToDebugger = () => {
        openCenterTab(isBrowserScript ? BROWSER_REPLAY_TAB_ID : ACTION_LIST_TAB_ID)
        setDebugDetailCollapsed(false)
      }
      const summarySession = activeSummarySnapshot.session
      const concurrencySummary = summarySession.concurrency?.summary
      const concurrencyBannerHeader = activeSavedRun?.mode === 'concurrency' ? activeSavedRun.concurrencyHeader : null
      const singleBannerHeader = activeSavedRun?.mode === 'script_debug' ? activeSavedRun.singleHeader : null
      const savedRunBannerData = activeSavedRun ? {
        name: activeSavedRun.detail.name,
        note: activeSavedRun.detail.note,
        createdAt: activeSavedRun.detail.created_at,
        createdBy: activeSavedRun.detail.created_by,
        expiresAt: activeSavedRun.detail.expires_at,
        evidenceTrimmed: singleBannerHeader?.evidence_trimmed ?? concurrencyBannerHeader?.evidence_trimmed,
        trimmedCounts: singleBannerHeader?.trimmed_counts,
        trimmedNotice: concurrencyBannerHeader?.evidence_trimmed
          ? formatConcurrencyTrimmedEvidenceNotice(concurrencyBannerHeader.trimmed_counts)
          : undefined,
        onCloseSaved: () => {
          const closedRunId = activeSavedRun.detail.id
          setOpenedSavedRun(null)
          setReplayScreenshotSelection(null)
          if (!liveSummaryMatches) {
            setSavedRunsFocusRequest({
              id: ++savedRunsFocusRequestSeqRef.current,
              scopeKey: savedRunsScopeKey,
              asyncScope: savedRunsAsyncScopeRef.current,
              runId: closedRunId,
            })
            selectCenterTab(SAVED_RUNS_TAB_ID)
          }
        },
      } : null
      const summaryUnavailable = activeSavedRun
        ? Boolean(activeSavedRun.session.runtime_evidence_unavailable)
        : runtimeVariablesUnavailable
      const summaryStale = !effectiveEvidenceMatchesCurrentDraft
      const buildSaveRunConfig = (disclosureText: string) => {
        if (activeSavedRun || !canEditSavedDebugRuns) return null
        const isDraftOrUnsaved = !scriptId || activeSummarySnapshot.draft
        const isReplaySession =
          summarySession.mode === 'replay' || nativeReplaySessionIdsRef.current.has(summarySession.id)
        const isEvidenceUnavailable =
          summaryUnavailable ||
          Boolean(summarySession.runtime_evidence_unavailable) ||
          Boolean(activeSummarySnapshot.report?.runtime_evidence_unavailable)
        const isExpired = Boolean(expiredSaveSessionIds[summarySession.id])
        const canSave = !isDraftOrUnsaved && !isReplaySession && !isEvidenceUnavailable && !isExpired && Boolean(summarySession.id)
        const disabledReason = isDraftOrUnsaved
          ? DRAFT_SAVE_DISABLED_REASON
          : isExpired
            ? EXPIRED_SAVE_DISABLED_REASON
            : isReplaySession
              ? 'Browser replay sessions cannot be saved to Debug runs; export is available.'
              : isEvidenceUnavailable
                ? 'Runtime evidence was unavailable for this session; export is available.'
                : undefined
        return {
          canSave,
          disabledReason,
          defaultName: formatSavedRunDefaultName(activeSummarySnapshot.scriptName || script.name),
          disclosureText,
          savedRunName: savedBySessionId[summarySession.id] || null,
          onViewSavedRuns: () => {
            const savedId = savedDebugRuns.find(item => item.source_session_id === summarySession.id)?.id ?? null
            setSavedRunsFocusRequest({
              id: ++savedRunsFocusRequestSeqRef.current,
              scopeKey: savedRunsScopeKey,
              asyncScope: savedRunsAsyncScopeRef.current,
              runId: savedId,
            })
            selectCenterTab(SAVED_RUNS_TAB_ID)
          },
          onSave: async ({ name, note }: { name: string; note: string }) => {
            if (typeof api?.saveScriptDebugSession !== 'function') {
              throw new Error('Saving debug runs is unavailable.')
            }
            const opScope = savedRunsAsyncScopeRef.current
            const targetScopeKey = savedRunsScopeKey
            const activeRunRecord = currentRunRef.current?.id === summarySession.id ? currentRunRef.current : null
            try {
              const savedResp = await api.saveScriptDebugSession(summarySession.id, {
                name,
                ...(note ? { note } : {}),
                client_context: buildSavedRunClientContext({
                  scriptName: activeSummarySnapshot.scriptName || script.name,
                  target: activeRunRecord?.target ?? debugRunTarget((activeRunRecord?.options || replayOptions).runtimeOverrides, script.config),
                  failurePolicy: activeRunRecord?.failurePolicy ?? (debugContinuesAfterFailure(replayOptions, script) ? 'Continue on error' : 'Stop on error'),
                  iterations: activeRunRecord?.iterations,
                  dataSourceCount: activeRunRecord?.dataSourceCount ?? (script.data_sources?.length || 0),
                  options: activeRunRecord?.options || replayOptions,
                  multiVUser: isConcurrencySession(summarySession, activeRunRecord?.concurrency),
                  seedVariableNames: Object.keys(replaySeedVariables),
                  transactions: activeSummarySnapshot.transactions,
                  inputs: activeRunRecord?.inputs,
                }),
              })
              if (!editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope) {
                return { name: savedResp.run.name }
              }
              savedRunsListSeqRef.current += 1
              setSavedBySessionId(prev => ({ ...prev, [summarySession.id]: savedResp.run.name }))
              setSavedDebugRunsState(prev => ({
                scopeKey: targetScopeKey,
                runs: [
                  savedResp.run,
                  ...(prev.scopeKey === targetScopeKey ? prev.runs : []).filter(item => item.id !== savedResp.run.id),
                ].slice(0, 50),
                loading: prev.scopeKey === targetScopeKey ? prev.loading : false,
                error: '',
              }))
              return { name: savedResp.run.name }
            } catch (cause: unknown) {
              if (
                cause instanceof ApiError &&
                cause.status === 404 &&
                editorMountedRef.current &&
                savedRunsAsyncScopeRef.current === opScope
              ) {
                setExpiredSaveSessionIds(prev => ({ ...prev, [summarySession.id]: true }))
              }
              throw cause
            }
          },
        }
      }
      if (isConcurrencySession(summarySession, activeSavedRun ? undefined : currentRunRef.current?.concurrency) && concurrencySummary) {
        const exportConcurrency = async (format: 'json' | 'csv') => {
          if (activeSavedRun) {
            if (!scriptId || typeof api?.exportScriptDebugRun !== 'function') {
              throw new Error('Exporting saved debug runs is unavailable.')
            }
            const opScope = savedRunsAsyncScopeRef.current
            const { blob, filename } = await api.exportScriptDebugRun(scriptId, activeSavedRun.detail.id, format)
            if (!editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope) return
            const outcome = await downloadBlob(blob, filename)
            if (!editorMountedRef.current || savedRunsAsyncScopeRef.current !== opScope) return
            setError('')
            if (outcome === 'cancelled') {
              setSuccess('Export cancelled.')
              return
            }
            setSuccess(`Exported ${activeSavedRun.detail.name} (${format.toUpperCase()}).`)
            return
          }
          const scope = editorResourceScopeRef.current
          const sid = summarySession.id
          const base = `${sanitizeDownloadName(script.name, 'script')}-${sanitizeDownloadName(sid, 'concurrency-debug')}`
          if (format === 'json' && !api.exportScriptDebugSession) {
            await handleDownloadBrowserReplayExport()
            return
          }
          const exported = await api.exportScriptDebugSession(sid, format)
          if (!editorMountedRef.current || editorResourceScopeRef.current !== scope) return
          if (exported instanceof Blob) {
            const outcome = await downloadBlob(exported, `${base}.${format}`)
            if (!editorMountedRef.current || editorResourceScopeRef.current !== scope) return
            setError('')
            if (outcome === 'cancelled') {
              setSuccess('Export cancelled.')
              return
            }
            setSuccess(`Exported multi-VUser debug ${format.toUpperCase()}.`)
            return
          }
          if (format === 'json') {
            await exportGeneratedTextFile(String(exported), `${base}.json`, 'Exported multi-VUser debug JSON.')
          } else {
            const outcome = await downloadBlob(new Blob([String(exported)], { type: 'text/csv;charset=utf-8' }), `${base}.csv`)
            if (!editorMountedRef.current || editorResourceScopeRef.current !== scope) return
            setError('')
            if (outcome === 'cancelled') {
              setSuccess('Export cancelled.')
              return
            }
            setSuccess('Exported multi-VUser debug CSV.')
          }
        }
        return (
          <LazyLoadBoundary title="The debug run summary could not be loaded.">
            <Suspense fallback={<section className="concurrency-debug-summary" aria-label="Multi-VUser debug run summary"><LoadingState what="debug summary" /></section>}>
              <DebugConcurrencySummary
                key={activeSummarySnapshot.key}
                snapshot={activeSummarySnapshot}
                summary={concurrencySummary}
                stale={summaryStale}
                readOnlySaved={Boolean(activeSavedRun)}
                runtimeVariablesUnavailable={summaryUnavailable}
                saveRun={buildSaveRunConfig(CONCURRENCY_SAVE_DISCLOSURE)}
                savedRun={savedRunBannerData}
                loadComparison={scriptId ? {
                  listLoadRuns: () => api.listScriptLoadRuns(scriptId),
                  getLoadReport: testId => import('./debugLoadAmplificationModel').then(model => model.fetchAmplificationLoadReport(api.getTestArchiveReport, testId)),
                } : undefined}
                runHistory={debugRunHistory}
                currentContentFingerprint={activeSavedRun ? undefined : (currentRunRef.current?.contentFingerprint || replayDocumentFingerprint || undefined)}
                onRerun={activeSavedRun ? undefined : (cfg => handleReplay({ concurrency: cfg }))}
                onEditAndRun={activeSavedRun ? undefined : (cfg => { setConcurrencyDialogInitialConfig(cfg); setConcurrencyDialogOpen(true) })}
                onOpenTimeline={vuserId => {
                  returnToDebugger()
                  setDebugVUserFilter(typeof vuserId === 'number' ? vuserId : 'all')
                  setDebuggerBottomTab('timeline')
                  setDebugDockExpandNonce(value => value + 1)
                }}
                onFilterVUsersLogs={vuserIds => {
                  returnToDebugger()
                  setDebugVUserFilter(vuserIds.length === 1 ? vuserIds[0] : vuserIds.length > 1 ? vuserIds : 'all')
                  setDebuggerBottomTab('console')
                  setDebugDockExpandNonce(value => value + 1)
                }}
                onSelectEvent={index => { returnToDebugger(); setDebuggerTab('variables'); setExpandedReplayEvent(index) }}
                onExportJSON={() => exportConcurrency('json')}
                onExportCSV={() => exportConcurrency('csv')}
                onDownloadHAR={activeSavedRun ? undefined : async () => {
                  const content = await api.exportScriptDebugSession(summarySession.id, 'har')
                  if (!(content instanceof Blob)) throw new Error('HAR export returned an invalid response.')
                  await downloadBlob(content, `script-debug-${sanitizeDownloadName(summarySession.id, 'run')}.har`)
                }}
                onDownloadLog={activeSavedRun ? undefined : async () => {
                  const sid = summarySession.id
                  const base = `${sanitizeDownloadName(script.name, 'script')}-${sanitizeDownloadName(sid, 'concurrency-debug')}`
                  const content = await api.exportScriptDebugSession(sid, 'log')
                  const text = content instanceof Blob ? await content.text() : String(content)
                  await exportGeneratedTextFile(text, `${base}.log`, 'Exported multi-VUser debug log.')
                }}
                onReturnToDebugger={returnToDebugger}
              />
            </Suspense>
          </LazyLoadBoundary>
        )
      }
      const singleSaveConfig = buildSaveRunConfig(SINGLE_USER_SAVE_DISCLOSURE)
      return <LazyLoadBoundary title="The debug run summary could not be loaded."><Suspense fallback={<section className="debug-completion-summary" aria-label="Debug run summary"><LoadingState what="debug summary" /></section>}><DebugCompletionSummary key={activeSummarySnapshot.key}
        snapshot={activeSummarySnapshot} stale={summaryStale}
        unavailable={summaryUnavailable}
        saveRun={singleSaveConfig}
        savedRun={savedRunBannerData}
        recordingDiff={recordingDiff}
        recordingDiffCount={recordingDiffCount}
        loadComparison={scriptId ? {
          listLoadRuns: () => api.listScriptLoadRuns(scriptId),
          // Loaded with the Debug vs load panel's own chunk, off ScriptEditor's.
          getLoadReport: testId => import('./debugLoadAmplificationModel').then(model => model.fetchAmplificationLoadReport(api.getTestArchiveReport, testId)),
        } : undefined}
        tabRequest={debugSummaryTabRequest}
        consumeRecordingDiffFocus={consumeRecordingDiffFocus}
        onExportSession={handleDownloadBrowserReplayExport}
        onOpenTimeline={() => { returnToDebugger(); setDebuggerBottomTab('timeline'); setDebugDockExpandNonce(value => value + 1) }}
        onSelectEvent={index => { returnToDebugger(); setDebuggerTab('variables'); setExpandedReplayEvent(index) }}
        canRevealInScript={canRevealReplayAction}
        onRevealInScript={revealReplayAction}
        canEditAction={canEditReplayAction}
        onEditAction={editReplayAction}
        onDownloadHAR={async () => {
          if (nativeReplaySessionIdsRef.current.has(activeSummarySnapshot.session.id)) {
            await downloadBrowserReplayHAR(activeSummarySnapshot.session.id, false)
            return
          }
          const content = await api.exportScriptDebugSession(activeSummarySnapshot.session.id, 'har')
          if (!(content instanceof Blob)) throw new Error('HAR export returned an invalid response.')
          await downloadBlob(content, `script-debug-${sanitizeDownloadName(activeSummarySnapshot.session.id, 'run')}.har`)
        }}
      /></Suspense></LazyLoadBoundary>
    }
    if (tabId === SAVED_RUNS_TAB_ID) {
      if (!visitedCenterTabIds.has(SAVED_RUNS_TAB_ID)) return null
      return (
        <LazyLoadBoundary title="Saved debug runs could not be loaded.">
          <Suspense fallback={<LoadingState what="saved debug runs" />}>
            <DebugSavedRuns
              key={savedRunsScopeKey}
              scriptId={scriptId}
              scopeResetVersion={savedRunsResetVersionRef.current}
              focusRequest={
                savedRunsFocusRequest
                && savedRunsFocusRequest.scopeKey === savedRunsScopeKey
                && savedRunsFocusRequest.asyncScope === savedRunsAsyncScopeRef.current
                  ? savedRunsFocusRequest
                  : null
              }
              onFocusRequestConsumed={handleSavedRunsFocusRequestConsumed}
              runs={savedDebugRuns}
              loading={savedDebugRunsLoading}
              error={savedDebugRunsError}
              canEdit={canEditSavedDebugRuns}
              baselineRevision={authoringBaseline?.projection.content_revision ?? null}
              scriptDirty={scriptEditorDirty || jsonDirty}
              activeRunId={activeSavedRun?.detail.id || null}
              openingRunId={openingSavedRunId}
              deletingRunIds={deletingSavedRunIds}
              exportingRunKeys={exportingSavedRunKeys}
              onOpenRun={handleOpenSavedRun}
              onOpenActiveSummary={() => {
                setSummaryHeadingFocusRequestId(prev => prev + 1)
                selectCenterTab('debug-summary')
              }}
              onCloseActiveRun={() => {
                setOpenedSavedRun(null)
                setReplayScreenshotSelection(null)
              }}
              onExportRun={handleExportSavedRun}
              onDeleteRun={handleDeleteSavedRun}
              onRefresh={() => setSavedDebugRunsNonce(prev => prev + 1)}
            />
          </Suspense>
        </LazyLoadBoundary>
      )
    }
    if (tabId === BROWSER_REPLAY_TAB_ID && isBrowserScript) {
      return (
        <LazyLoadBoundary title="The browser replay cockpit could not be loaded.">
          <Suspense fallback={<LoadingState what="browser replay" />}>
        <ScriptBrowserEvidence
          key={`${editorResourceScopeVersionRef.current}:${activeSavedRun ? activeSavedRun.session.id : (activeReplaySessionId || 'idle')}`}
          event={selectedReplayEvent}
          variables={replayVariableInspector || {}}
          running={replaying || nativeReplayBusy}
          projectId={projectId}
          nativeReplaySessionId={activeSavedRun ? null : nativeReplaySessionId}
          nativeReplayRunning={activeSavedRun ? false : nativeReplayRunning}
          nativeReplayReport={
            activeSavedRun
              ? null
              : nativeReplayReport
                ? (runtimeVariablesUnavailable || runtimeEvidenceUnavailable(nativeReplayReport)
                  ? omitUnavailableReplayReport(nativeReplayReport)
                  : nativeReplayReport)
                : null
          }
          nativeReplayHarAvailable={activeSavedRun ? false : (nativeReplayHarAvailable && !runtimeVariablesUnavailable)}
          nativeReplayUnavailable={activeSavedRun ? false : nativeReplayUnavailable}
          nativeReplayDisabled={replaying || nativeReplayBusy || replayGateButton.disabled || Boolean(jsonParseMessage)}
          nativeReplayTitle={replayGateButton.disabled ? replayGateButton.title : undefined}
          onStartNativeReplay={async () => {
            const replayResourceScope = editorResourceScopeRef.current
            const liveRt = readLiveReplayShortcutRuntime()
            if (liveRt.run || liveRt.nativeBusy || replayStartInFlightRef.current === replayResourceScope) return null
            const gate = readReplayStartGateRef.current()
            if (gate.kind === 'blocked') {
              replayStartGateRef.current = gate
              goToReplayBlockerRef.current()
              return null
            }
            if (gate.kind === 'save-first') {
              throw new Error('Save the script before running native browser replay.')
            }
            if (gate.kind === 'waiting') {
              if (gate.cause === 'json') {
                const parsed = parseScriptJsonDraft(currentAuthoringSourceRef.current.jsonText)
                throw new Error(parsed.ok ? gate.reason : parsed.message)
              }
              if (gate.cause === 'incomplete' || gate.cause === 'options') {
                throw new Error(gate.reason)
              }
              return null
            }
            replayStartInFlightRef.current = replayResourceScope
            openSavedRunSeqRef.current += 1
            openingSavedRunIdRef.current = null
            setOpeningSavedRunId(null)
            setOpenedSavedRun(null)
            setNativeReplayStarting(true)
            setError('')
            setSuccess('')
            try {
              const wasDirtyBeforeNativeResolve = isLiveScriptEditorDirty()
              const unflushedDraftAtNativeReplay = currentAuthoringSourceRef.current.script
              const replayDraft = resolveDraft()
              const currentScript = replayDraft.script
              const liveUnsavedNativeReplayEdits = wasDirtyBeforeNativeResolve || isLiveScriptEditorDirty(currentScript)
              if (latestJsonDirtyRef.current) commitResolvedJsonDraft(currentScript, unflushedDraftAtNativeReplay)
              const variables = parseReplayVariablesText(replayOptions.variablesText)
              const liveTableSeeds = parseLiveTableSandboxSeeds(replayOptions.liveTableSeedsText)
              const runIdProblem = debugRunIdError(replayOptions.runId)
              if (runIdProblem) throw new Error(runIdProblem)
              const payload = draftSessionRequestBody({
                ...buildReplayStartPayload(currentScript, {
                  projectId,
                  groupName: replayOptions.groupName,
                  variables,
                  ignoreThinkTime: replayOptions.ignoreThinkTime,
                }),
                live_table_seeds: liveTableSeeds.length ? liveTableSeeds : undefined,
                ...(replayOptions.runId.trim() ? { run_id: replayOptions.runId.trim() } : {}),
                ...(replayOptions.afterFailure !== 'test-run' ? { continue_on_error: replayOptions.afterFailure === 'continue' } : {}),
                record_har: true,
              }, replayOptions.runtimeOverrides)
              const response = scriptId
                ? await api.startBrowserReplaySession(scriptId, payload)
                : await api.startDraftBrowserReplaySession(payload)
              if (!editorMountedRef.current || editorResourceScopeRef.current !== replayResourceScope) return null
              const sessionId = response.replay_session_id || response.session?.id || null
              if (sessionId) {
                const startedAt = response.session?.started_at || new Date().toISOString()
                const group = response.session?.group || replayOptions.groupName.trim() || `${currentScript.name || 'script'}-browser-replay`
                const initialEvidenceUnavailable = runtimeEvidenceUnavailable(response.session, response.session?.report)
                debugMutationSequenceRef.current += 1
                publishRuntimeAdmission({ ...EMPTY_DEBUG_RUNTIME, generation: runtimeAdmissionRef.current.generation + 1 })
                setRuntimeInspectionMode('current')
                setRuntimeFrameSourcePath(null)
                setActiveReplaySessionId(null)
                setUnavailableRuntimeSessionId(initialEvidenceUnavailable ? sessionId : null)
                setExpandedReplayEvent(null)
                setExpandedReplayBrowserArtifacts({})
                setReplayScreenshotSelection(null)
                nativeReplaySessionIdsRef.current.add(sessionId)
                nativeReplaySessionIdRef.current = sessionId
                nativeReplayRunningRef.current = true
                nativeReplayEvidenceUnavailableRef.current = initialEvidenceUnavailable
                nativeReplayEventsRef.current = []
                nativeReplayGroupRef.current = group
                nativeReplayStartedAtRef.current = startedAt
                nativeReplayNotFoundCountRef.current = 0
                setNativeReplaySessionId(sessionId)
                setNativeReplayRunning(true)
                setNativeReplayReport(null)
                setNativeReplayUnavailable(false)
                setNativeReplayHarAvailable(false)
                setBrowserReplaySession({
                  id: sessionId,
                  group,
                  protocol: response.session?.protocol || 'browser',
                  status: 'running',
                  log_level: replayOptions.logLevel || 'info',
                  current_event_index: 0,
                  started_at: startedAt,
                  events: [],
                  runtime_evidence_unavailable: response.session?.runtime_evidence_unavailable,
                })
                setReplayReport({
                  replay_session_id: sessionId,
                  group,
                  protocol: response.session?.protocol || 'browser',
                  started_at: startedAt,
                  completed_at: '',
                  success: true,
                  events: [],
                  final_variables: variables,
                })
                setReplayEditableActionsKey(scopedEditableActionsEvidenceKey(currentScript, projectId, scriptId))
                setReplayLayoutKey(stepLayoutKey(currentScript))
                setReplayDocumentFingerprint(replayDraft.fingerprint)
                setReplayRunVariablesKey(replayVariablesKey(variables))
                setReplaySeedVariables(variables || {})
                // Native replay applies the session overrides, so its record names the
                // target they send it to (credentials hidden), as the other replay paths do.
                const nativeTarget = debugRunTarget(replayOptions.runtimeOverrides, currentScript.config)
                setReplayActivity([{
                  id: 'start',
                  kind: 'start',
                  title: 'Native browser replay started',
                  detail: nativeTarget,
                  timestamp: startedAt,
                }])
                currentRunRef.current = {
                  id: sessionId,
                  scriptName: currentScript.name,
                  transactions: captureDebugTransactionDefinitions(currentScript),
                  options: structuredClone({ ...replayOptions, startPaused: false, liveTableSeedsText: undefined }),
                  breakpoints: [],
                  iterations: 1,
                  target: nativeTarget,
                  draft: liveUnsavedNativeReplayEdits,
                  dataSourceCount: currentScript.data_sources?.length || 0,
                  failurePolicy: debugContinuesAfterFailure(replayOptions, currentScript) ? 'Continue on error' : 'Stop on error',
                  inputs: (currentScript.parameters || []).map(p => ({ name: p.name, source: debugParameterInputSource(p), selection: p.selection || 'sequential', update: p.update, startRow: p.start_row, seed: p.seed ?? undefined })),
                }
                const initialReport = response.session?.report && Array.isArray(response.session.report.events) ? response.session.report : null
                const initialStatus = response.session?.status
                if ((response.session?.completed_at || initialReport) && (initialStatus === 'completed' || initialStatus === 'failed' || initialStatus === 'stopped')) {
                  const initialEvents = adoptNativeReplayEvents(
                    initialReport ? initialReport.events : response.session?.events,
                    Boolean(initialReport || response.session?.events?.length),
                  )
                  finalizeNativeReplay(sessionId, {
                    phase: initialStatus,
                    report: initialReport,
                    events: initialEvents,
                    sessionError: replaySessionFailureMessage(response.session, initialEvents),
                    runtimeEvidenceUnavailable: initialEvidenceUnavailable,
                  })
                }
              }
              return sessionId
            } finally {
              if (replayStartInFlightRef.current === replayResourceScope) {
                replayStartInFlightRef.current = null
              }
              if (editorMountedRef.current && editorResourceScopeRef.current === replayResourceScope) {
                setNativeReplayStarting(false)
              }
            }
          }}
          onCompleteNativeReplay={(completedReport, completedEvents) => {
            const sessionId = nativeReplaySessionIdRef.current
            const scope = editorResourceScopeRef.current
            if (!nativeReplayRunningRef.current || !sessionId || !editorMountedRef.current) return
            if (runtimeEvidenceUnavailable(completedReport)) {
              nativeReplayEvidenceUnavailableRef.current = true
              setUnavailableRuntimeSessionId(sessionId)
            }
            adoptNativeReplayEvents(completedReport?.events ?? completedEvents, false)
            void (async () => {
              try {
                const encodedId = encodeURIComponent(sessionId)
                const response = api.getBrowserReplaySession
                  ? await api.getBrowserReplaySession(encodedId)
                  : await request<BrowserReplaySessionResponse>(`/browser-replay/sessions/${encodedId}`)
                if (!editorMountedRef.current || editorResourceScopeRef.current !== scope) return
                if (!nativeReplayRunningRef.current || nativeReplaySessionIdRef.current !== sessionId) return
                const session = response?.session
                if (!session || session.id !== sessionId) return
                const sessionEvidenceUnavailable = runtimeEvidenceUnavailable(session, session.report)
                if (sessionEvidenceUnavailable) {
                  nativeReplayEvidenceUnavailableRef.current = true
                  setUnavailableRuntimeSessionId(sessionId)
                }
                const sessionReport = session.report && Array.isArray(session.report.events) ? session.report : null
                const terminalPhase: 'completed' | 'failed' | 'stopped' | null = session.status === 'completed'
                  ? 'completed'
                  : session.status === 'failed'
                    ? 'failed'
                    : session.status === 'stopped'
                      ? 'stopped'
                      : null
                const finalized = Boolean(session.completed_at) || sessionReport !== null
                if (terminalPhase && finalized) {
                  const candidateEvents = sessionReport
                    ? sessionReport.events
                    : (session.events?.length ? session.events : (completedReport?.events ?? completedEvents))
                  const mergedEvents = adoptNativeReplayEvents(
                    candidateEvents,
                    Boolean(sessionReport || session.events?.length),
                  )
                  finalizeNativeReplay(sessionId, {
                    phase: terminalPhase,
                    report: sessionReport,
                    events: mergedEvents,
                    sessionError: replaySessionFailureMessage(session, mergedEvents),
                    runtimeEvidenceUnavailable: sessionEvidenceUnavailable,
                  })
                }
              } catch (cause: unknown) {
                if (!editorMountedRef.current || editorResourceScopeRef.current !== scope) return
                if (!nativeReplayRunningRef.current || nativeReplaySessionIdRef.current !== sessionId) return
                if (isSessionHostLostError(cause)) {
                  finalizeNativeReplay(sessionId, {
                    phase: 'failed',
                    report: null,
                    events: adoptNativeReplayEvents(completedReport?.events ?? completedEvents, false),
                    unavailable: true,
                    sessionError: formatSessionHostLostMessage(cause, 'browser_replay'),
                  })
                  return
                }
                if (cause instanceof ApiError && cause.status === 404) {
                  finalizeNativeReplay(sessionId, {
                    phase: 'failed',
                    report: null,
                    events: adoptNativeReplayEvents(completedReport?.events ?? completedEvents, false),
                    unavailable: true,
                    sessionError: 'Native browser replay session could not be confirmed.',
                  })
                }
              }
            })()
          }}
          onDismissNativeReplay={() => {
            const dismissedId = nativeReplaySessionIdRef.current
            const wasRunning = nativeReplayRunningRef.current
            nativeReplaySessionIdRef.current = null
            nativeReplayRunningRef.current = false
            nativeReplayEvidenceUnavailableRef.current = false
            nativeReplayEventsRef.current = []
            nativeReplayNotFoundCountRef.current = 0
            setNativeReplayRunning(false)
            setNativeReplaySessionId(null)
            setNativeReplayReport(null)
            setNativeReplayUnavailable(false)
            setNativeReplayHarAvailable(false)
            if (wasRunning && dismissedId) {
              void Promise.resolve(api.stopBrowserReplaySession?.(encodeURIComponent(dismissedId))).catch(() => {})
              setBrowserReplaySession(prev => prev && !prev.completed_at && prev.id === dismissedId ? null : prev)
              setReplayReport(prev => prev && !prev.completed_at && prev.replay_session_id === dismissedId ? null : prev)
              if (currentRunRef.current?.id === dismissedId) currentRunRef.current = null
            }
          }}
          onEdit={selectedReplayEvent && canEditReplayAction(selectedReplayEvent) ? () => editReplayAction(selectedReplayEvent) : undefined}
          onApplyLocator={!replaying && !nativeReplayBusy && !jsonParseMessage && effectiveReplayEditableActionsKey !== null && effectiveReplayEditableActionsKey === currentEditableActionsKey ? applyReplaySuggestedLocator : undefined}
        />
          </Suspense>
        </LazyLoadBoundary>
      )
    }
    if (tabId === ACTION_LIST_TAB_ID) return workspaceTab === 'debug' ? null : renderActionListCenterDocument()
    return null
  }
  const scriptNameDescribedBy = [!script.name.trim() ? 'script-name-required' : '', duplicateScriptName ? 'script-name-duplicate' : ''].filter(Boolean).join(' ') || undefined
  const scriptNameField = (
    <div className="script-name-panel side-panel-script-name" aria-label="Script identity">
      <label className="script-name-field">
        <span>Script name</span>
        <input value={script.name} disabled={jsonDirty || Boolean(jsonParseMessage)} onChange={e => updateField('name', e.target.value)} placeholder="My_Test_Script" aria-invalid={!script.name.trim() || undefined} aria-describedby={scriptNameDescribedBy} />
      </label>
      {!script.name.trim() && <small id="script-name-required" className="script-name-duplicate">Script name is required before saving or debugging.</small>}
      {duplicateScriptName && <small id="script-name-duplicate" className="script-name-duplicate">{duplicateScriptNameNotice}</small>}
    </div>
  )
  const renderCenterWorkbench = (className: string, ariaLabel: string, mode: WorkbenchMode) => {
    const portalHostForTab = (tabId: CenterWorkbenchTabId): HTMLDivElement | null => {
      if (tabId === 'runtime-settings') {
        return getPortalHost(mode === 'debug' ? 'runtime-settings:debug' : 'runtime-settings:author')
      }
      if (
        tabId === SCRIPT_JSON_TAB_ID
        || tabId === 'parameter-data'
        || tabId === 'imported-metadata'
        || tabId === 'object-descriptors'
        || tabId === 'http-conversion'
      ) {
        return getPortalHost(tabId)
      }
      return null
    }
    return (
      <CenterTabbedPane
        activeTabId={effectiveActiveCenterTabId}
        ariaLabel={ariaLabel}
        className={className}
        portalHostForTab={portalHostForTab}
        skipLabel={mode === 'debug' ? 'Skip to debugger' : 'Skip to editor'}
        onCloseTab={closeCenterTab}
        onPanelElement={mode === 'debug' ? setCenterTabPanelElement : noopPanelElement}
        onSelectTab={selectCenterTab}
        renderTabPanel={renderCenterTabPanel}
        tabs={tabsForWorkspaceMode(mode)}
      />
    )
  }
  // The rail tells what the form does not: what the action reads, what it
  // extracts, who reads that, and how its last debug run went.
  const resolveActionTransactionSelection = (scope: NonNullable<typeof activeInspectorScope>) => {
    const stepKey = debugSequenceKey(scope.phase, scope.actionIndex)
    const measure = scope.subAction ? undefined : outlineModel.measureByAction.get(stepKey)
    const selectedMarkerName = (() => {
      if (measure || scope.subAction) return ''
      const act = scope.action
      const marker = actionTransactionMarker(act)
      if (marker) return marker.name
      const canonical = (act.type || '').trim().toLowerCase()
      if (canonical === 'source_transaction') {
        const fn = String((act.params as Record<string, unknown> | undefined)?.function || act.metadata?.source_function || '').trim().toLowerCase()
        if (fn === 'lr_set_transaction') {
          const args = (act.params as Record<string, unknown> | undefined)?.args
          return Array.isArray(args) && typeof args[0] === 'string' ? args[0].trim() : ''
        }
      }
      if (canonical === 'transaction') return (act.name || '').trim()
      return ''
    })()
    return { measure, selectedMarkerName }
  }
  const renderActionContextCard = () => {
    if (!activeInspectorScope) return null
    const context = summarizeActionContext(script, activeInspectorScope.phase, activeInspectorScope.actionIndex, effectiveReplayReport?.events, activeInspectorScope.subAction ? activeInspectorScope.action : undefined)
    if (!context) return null
    const references = (items: string[], empty: string) => items.length
      ? <ul className="action-context-tokens">{items.map(item => <li key={item}><code>{item}</code></li>)}</ul>
      : <p className="action-context-empty">{empty}</p>
    const debug = context.lastDebug
    const { measure, selectedMarkerName } = resolveActionTransactionSelection(activeInspectorScope)
    const activeTransactionName = measure?.name || selectedMarkerName
    const effectiveSla = activeTransactionName ? resolveEffectiveScriptTransactionSla(script, activeTransactionName) : null
    return (
      <>
      {activeTransactionName && effectiveSla && (
        <div className="utility-card action-context-card transaction-context-summary" data-testid="action-context-transaction-summary">
          <h3>{measure ? 'Sub-transaction' : 'Transaction'}</h3>
          <dl>
            <dt>Name</dt>
            <dd><code>{activeTransactionName}</code></dd>
            <dt>Effective SLA</dt>
            <dd>
              {effectiveSla.thresholdMs !== undefined ? `${effectiveSla.thresholdMs} ms` : 'No threshold'}
              {effectiveSla.requiredMetPct !== undefined ? ` · ≥ ${effectiveSla.requiredMetPct}% met` : ''}
            </dd>
          </dl>
          <p className="form-hint">Edit transaction bounds and SLA overrides in the Action editor.</p>
        </div>
      )}
      <div className="utility-card action-context-card">
        <h3>{activeInspectorScope.label}</h3>
        <dl>
          <dt>Reads</dt>
          <dd>{references(context.uses, 'No parameters or variables')}</dd>
          <dt>This step produces</dt>
          <dd>{context.outputs.length ? <ul className="action-context-outputs">{context.outputs.map(output => (
            <li key={output.expression}>
              <code>{`{{${output.expression}}}`}</code>
              <small>{output.detail}</small>
              <span className="action-context-output-actions">
                <button type="button" className="btn btn-ghost btn-sm" title="Insert into the field you last edited" onClick={() => {
                  if (referenceInsertTarget.current) referenceInsertTarget.current(output.expression)
                  else setError('Click into a field of a step first, then Insert.')
                }}>Insert</button>
                <button type="button" className="btn btn-ghost btn-sm" onClick={() => void navigator.clipboard?.writeText(`{{${output.expression}}}`)}>Copy</button>
              </span>
              {output.usedBy.length ? <span className="action-context-links">Used by {output.usedBy.map((location, at) => {
                const row = scriptPhaseActionRows.find(item => item.phase === location.phase && item.actionIndex === location.actionIndex)
                return <span key={`${location.phase}:${location.actionIndex}`}>{at > 0 ? ', ' : ''}{row ? <button type="button" className="link-button" onClick={() => selectAuthorPhaseAction(row)}>{location.name || `${row.phaseLabel} ${location.actionIndex + 1}`}</button> : location.name}</span>
              })}</span> : <span className="action-context-empty">Not used yet</span>}
            </li>
          ))}</ul> : <p className="action-context-empty">Nothing</p>}</dd>
          <dt>{context.debugOfEnclosingAction ? 'Last debug of its block' : 'Last debug'}</dt>
          <dd>{debug
            ? <p className={`action-context-debug ${debug.success ? 'passed' : 'failed'}`}>{debug.success ? 'Passed' : 'Failed'}{debug.statusCode ? ` · HTTP ${debug.statusCode}` : ''} · {Math.round(debug.durationMs)} ms{!effectiveEvidenceMatchesCurrentDraft ? ' · before your latest edits' : ''}{!debug.success && debug.error ? <span>{debug.error}</span> : null}</p>
            : <p className="action-context-empty">Not debugged yet</p>}</dd>
        </dl>
      </div>
      </>
    )
  }
  const authorCompanionMode = runtimeCompanion.authorMode
  const helpCompanionVisible = !authorRightSidebarCollapsed && (
    effectiveActiveCenterTabId === SCRIPT_JSON_TAB_ID
      ? activeScriptJsonSidebarTab === 'help'
      : (effectiveActiveCenterTabId === 'runtime-settings' || effectiveActiveCenterTabId === 'parameter-data')
        ? runtimeCompanion.activeTab === 'help'
        : authorCompanionMode === 'help'
  )
  const helpCompanionVisibleRef = useRef(helpCompanionVisible)
  helpCompanionVisibleRef.current = helpCompanionVisible
  const handleScriptJsonSidebarChange = useCallback((tab: ScriptJsonSidebarTab) => {
    setScriptJsonSidebarTab(tab)
    runtimeCompanion.setAuthorMode(tab === 'help' || tab === 'agent' ? tab : 'primary')
  }, [runtimeCompanion, setScriptJsonSidebarTab])
  const prevAuthorCompanionSyncRef = useRef({
    tabId: effectiveActiveCenterTabId,
    mode: authorCompanionMode,
  })
  useEffect(() => {
    const prev = prevAuthorCompanionSyncRef.current
    prevAuthorCompanionSyncRef.current = {
      tabId: effectiveActiveCenterTabId,
      mode: authorCompanionMode,
    }
    if (effectiveActiveCenterTabId !== SCRIPT_JSON_TAB_ID) return
    if (authorCompanionMode === 'help' || authorCompanionMode === 'agent') {
      if (scriptJsonSidebarTab !== authorCompanionMode) {
        setScriptJsonSidebarTab(authorCompanionMode)
      }
      return
    }
    if (prev.tabId !== SCRIPT_JSON_TAB_ID && (scriptJsonSidebarTab === 'help' || scriptJsonSidebarTab === 'agent')) {
      setScriptJsonSidebarTab(SCRIPT_JSON_DEFAULT_COMPANION_TAB)
    }
  }, [authorCompanionMode, effectiveActiveCenterTabId, scriptJsonSidebarTab, setScriptJsonSidebarTab])
  const authorPrimaryTabLabel = (() => {
    switch (effectiveActiveCenterTabId) {
      case ACTION_LIST_TAB_ID:
        return 'Context'
      case 'parameter-data':
        return 'Parameters'
      case 'imported-metadata':
        return 'Mapping'
      case 'object-descriptors':
        return 'Objects'
      case 'http-conversion':
        return 'Conversion'
      case 'debug-summary':
        return 'Summary'
      case SAVED_RUNS_TAB_ID:
        return 'Saved runs'
      case BROWSER_REPLAY_TAB_ID:
        return 'Replay'
      default:
        return 'Insights'
    }
  })()
  const authorHelpSurface: ContextualHelpSurface = (() => {
    switch (effectiveActiveCenterTabId) {
      case SCRIPT_JSON_TAB_ID:
        return 'source'
      case 'parameter-data':
        return 'parameter-data'
      case 'imported-metadata':
        return 'imported-metadata'
      case 'object-descriptors':
        return 'object-descriptors'
      case 'http-conversion':
        return 'http-conversion'
      case BROWSER_REPLAY_TAB_ID:
        return 'browser-replay'
      default:
        return 'action-list'
    }
  })()
  const dataWorkspaceNav = useMemo(
    () => buildDataWorkspaceNav({
      script,
      sharedUsage: scenarioDataUsage,
      unboundAliases,
    }),
    [scenarioDataUsage, script, unboundAliases],
  )
  const resolvedDataSelection = useMemo(
    () => resolveDataWorkspaceSelection(
      {
        section: dataWorkspaceSection,
        parameterIndex: selectedParameterIdx,
        datasetIndex: openDataEditor,
        sharedAlias: selectedSharedAlias,
      },
      dataWorkspaceNav,
      { preferNonEmpty: dataWorkspaceSection === 'parameters' && !dataWorkspaceUserChoseSection },
    ),
    [dataWorkspaceNav, dataWorkspaceSection, dataWorkspaceUserChoseSection, openDataEditor, selectedParameterIdx, selectedSharedAlias],
  )
  const resolvedDataWorkspaceSection = resolvedDataSelection.section
  const authorSelectedParameter = resolvedDataWorkspaceSection === 'parameters' && resolvedDataSelection.parameterIndex !== null
    ? (script.parameters?.[resolvedDataSelection.parameterIndex] ?? null)
    : null
  const authorSelectedDataSource = resolvedDataWorkspaceSection === 'datasets' && resolvedDataSelection.datasetIndex !== null
    ? (script.data_sources?.[resolvedDataSelection.datasetIndex] ?? null)
    : null
  const authorSelectedSharedAlias = resolvedDataWorkspaceSection === 'shared'
    ? resolvedDataSelection.sharedAlias
    : null
  const agentDraftBlockedReason = jsonDirty || jsonParseMessage
    ? 'Apply or reset your DSL changes before applying agent proposals to the script draft.'
    : undefined

  useEffect(() => {
    setFocusedActionField(null)
    setBodyTemplateToken(null)
  }, [activeInspectorScope?.key, effectiveActiveCenterTabId, portalScopeVersion, workspaceTab])

  const hasPendingParameterDraft = Boolean(pendingParameterDraft)
  const parameterCatalogForFocus = getCachedDslParameterCatalog() ?? FALLBACK_DSL_PARAMETER_CATALOG
  const canonicalAuthorParameterType = authorSelectedParameter
    ? canonicalParameterType(authorSelectedParameter.type, parameterCatalogForFocus)
    : ''
  const rawAuthorParameterType = canonicalAuthorParameterType || 'list'
  const authorParameterIsDataBacked = Boolean(authorSelectedParameter) && (rawAuthorParameterType === 'file' || rawAuthorParameterType === 'list')
  const activeAuthorParameterDetailTab: ParameterDetailTab = parameterDetailTab === 'usage'
    ? 'usage'
    : parameterDetailTab === 'data' && authorParameterIsDataBacked
      ? 'data'
      : 'info'
  const rawAuthorDataSourceType = (authorSelectedDataSource?.type || 'csv').trim().toLowerCase() || 'csv'
  const authorDataSourceKind = !authorSelectedDataSource
    ? ''
    : isLinkedDataset(authorSelectedDataSource)
      ? 'data_pool'
      : isLiveTableDataset(authorSelectedDataSource)
        ? 'live_table'
      : (rawAuthorDataSourceType === 'csv' || rawAuthorDataSourceType === 'dat')
        ? 'delimited'
        : rawAuthorDataSourceType
  useEffect(() => {
    setFocusedDataField(null)
  }, [
    resolvedDataWorkspaceSection,
    resolvedDataSelection.parameterIndex,
    resolvedDataSelection.datasetIndex,
    authorSelectedParameter?.name,
    canonicalAuthorParameterType,
    activeAuthorParameterDetailTab,
    authorSelectedDataSource?.name,
    authorDataSourceKind,
    hasPendingParameterDraft,
    effectiveActiveCenterTabId,
    workspaceTab,
    portalScopeVersion,
  ])
  useEffect(() => {
    if (!focusedDataField) return
    if (focusedDataField.kind === 'data_source') {
      if (!authorSelectedDataSource) {
        setFocusedDataField(null)
        return
      }
      const linked = isLinkedDataset(authorSelectedDataSource)
      const live = isLiveTableDataset(authorSelectedDataSource)
      const delimited = !linked && !live && isDelimitedDataSource(authorSelectedDataSource)
      const effectiveDsType = linked ? 'data_pool' : rawAuthorDataSourceType
      const dsMeta = parameterCatalogForFocus.data_source_fields.find(f => f.name === focusedDataField.name)
      const dsApplies = !dsMeta?.types?.length || dsMeta.types.includes(effectiveDsType)
      const dsVisible = live
        ? false
        : linked
        ? focusedDataField.name === 'strategy'
        : dsApplies && (
            rawAuthorDataSourceType === 'file'
              ? focusedDataField.name === 'type'
              : delimited
                ? (focusedDataField.name !== 'columns' || !hasHeaderRow(authorSelectedDataSource))
                : (focusedDataField.name === 'type' || focusedDataField.name === 'strategy')
          )
      if (!dsVisible) {
        setFocusedDataField(null)
      }
      return
    }
    if (focusedDataField.kind === 'parameter' && !focusedDataField.draft) {
      if (!authorSelectedParameter || workspaceTab === 'debug' || activeAuthorParameterDetailTab !== 'info') {
        setFocusedDataField(null)
        return
      }
      const paramTypeMeta = parameterTypeMeta(authorSelectedParameter.type, parameterCatalogForFocus)
      const paramFieldMeta = parameterCatalogForFocus.fields.find(f => f.name === focusedDataField.name)
      const rawParamVal = (authorSelectedParameter as unknown as Record<string, unknown>)[focusedDataField.name]
      const fieldSupported = paramTypeMeta
        ? Boolean(paramFieldMeta?.types.includes(canonicalAuthorParameterType))
        : (focusedDataField.name === 'name' || focusedDataField.name === 'type')
      if (
        !fieldSupported
        || (paramFieldMeta?.group === 'source_owned' && (rawParamVal === undefined || rawParamVal === null || rawParamVal === ''))
        || (focusedDataField.name === 'same_line_as' && !authorSelectedParameter.same_line_as?.trim())
        || (focusedDataField.name === 'block_size' && canonicalAuthorParameterType === 'counter' && authorSelectedParameter.selection !== 'unique')
        || (focusedDataField.name === 'values' && canonicalAuthorParameterType === 'file' && !(authorSelectedParameter.values && authorSelectedParameter.values.length > 0))
      ) {
        setFocusedDataField(null)
      }
    }
  }, [
    activeAuthorParameterDetailTab,
    authorSelectedDataSource,
    authorSelectedParameter,
    canonicalAuthorParameterType,
    focusedDataField,
    parameterCatalogForFocus,
    rawAuthorDataSourceType,
    workspaceTab,
  ])

  useEffect(() => {
    setDslCursorContext(null)
  }, [effectiveActiveCenterTabId, portalScopeVersion, workspaceTab])

  const hasActiveHelpFocusTarget = (() => {
    if (effectiveActiveCenterTabId === 'runtime-settings') {
      return Boolean(runtimeCompanion.authorSelectedFieldPath)
    }
    switch (authorHelpSurface) {
      case 'source':
        return Boolean(dslCursorContext)
      case 'parameter-data':
        return Boolean(focusedDataField)
      case 'imported-metadata':
        return Boolean(selectedSourceMapping)
      case 'action-list':
        return Boolean(focusedActionField || bodyTemplateToken)
      default:
        return false
    }
  })()

  const helpFocusCueLabel = helpFocusCue && helpFocusCue.tabId === effectiveActiveCenterTabId ? helpFocusCue.label : null

  useEffect(() => {
    if (
      helpFocusCue !== null
      && (helpCompanionVisible || workspaceTab !== 'author' || !hasActiveHelpFocusTarget || helpFocusCue.tabId !== effectiveActiveCenterTabId)
    ) {
      setHelpFocusCue(null)
    }
  }, [effectiveActiveCenterTabId, hasActiveHelpFocusTarget, helpCompanionVisible, helpFocusCue, workspaceTab])

  useEffect(() => {
    if (!authorOverview) return
    setFocusedActionField(null)
    setBodyTemplateToken(null)
    setHelpFocusCue(null)
  }, [authorOverview])
  const handleContextualHelpFieldFocus = useCallback((target: EventTarget | null) => {
    if (!(target instanceof Element) || target.closest('[aria-modal="true"]')) return
    const tagged = target.closest('[data-dsl-field], [data-parameter-field], [data-datasource-field]')
    if (!tagged) {
      const insideEditorBody = target.closest('.author-main-action, .parameter-workspace-detail, .actions-content-grid .center-document')
      const isInteractiveField = Boolean(target.closest('input, select, textarea, [contenteditable="true"]'))
      if (insideEditorBody && isInteractiveField && !target.closest('#script-details-panel')) {
        setFocusedActionField(null)
        setBodyTemplateToken(null)
        setFocusedDataField(null)
        setHelpFocusCue(null)
      }
      return
    }
    const notifyCue = (label: string) => {
      const displayLabel = formatHelpFocusCueLabel(label)
      if (workspaceTab === 'author' && !helpCompanionVisibleRef.current && displayLabel) {
        setHelpFocusCue({ label: displayLabel, tabId: effectiveActiveCenterTabId })
      }
    }
    const dslField = tagged.getAttribute('data-dsl-field')
    if (dslField) {
      const nestedContainer = tagged.closest('[data-dsl-nested="true"]')
      const nested = Boolean(nestedContainer)
      const actionType = nestedContainer?.getAttribute('data-dsl-action-type') || undefined
      setFocusedActionField(prev => (
        prev && prev.path === dslField && prev.nested === nested && prev.actionType === actionType
          ? prev
          : { path: dslField, nested, ...(actionType ? { actionType } : {}) }
      ))
      if (dslField !== 'body') {
        setBodyTemplateToken(prev => (prev === null ? prev : null))
      }
      notifyCue(dslField)
      return
    }
    const paramField = tagged.getAttribute('data-parameter-field')
    if (paramField) {
      const draft = Boolean(tagged.closest('[data-parameter-draft="true"]'))
      setFocusedDataField(prev => (
        prev?.kind === 'parameter' && prev.name === paramField && Boolean(prev.draft) === draft
          ? prev
          : { kind: 'parameter', name: paramField, ...(draft ? { draft: true } : {}) }
      ))
      notifyCue(paramField)
      return
    }
    const dsField = tagged.getAttribute('data-datasource-field')
    if (dsField) {
      setFocusedDataField(prev => (prev?.kind === 'data_source' && prev.name === dsField ? prev : { kind: 'data_source', name: dsField }))
      notifyCue(dsField)
    }
  }, [effectiveActiveCenterTabId, workspaceTab])
  const handleAuthorRuntimeFieldSelect = useCallback((path: string | null) => {
    runtimeCompanion.setAuthorSelectedFieldPath(path)
    if (!path) {
      setHelpFocusCue(null)
      return
    }
    if (workspaceTab === 'author' && !helpCompanionVisibleRef.current) {
      setHelpFocusCue({ label: formatHelpFocusCueLabel(path), tabId: 'runtime-settings' })
    }
  }, [runtimeCompanion, workspaceTab])

  const resolveContextualAgentFieldPath = useCallback((
    tabId: CenterWorkbenchTabId,
    workspaceMode: 'author' | 'debug',
    runtimePath?: string | null,
  ): string | undefined => {
    const sanitizeTemplateToken = (token: string): string => (
      /^{{\s*secret\./i.test(token.trim()) ? '{{secret.<name>}}' : token
    )
    const toAgentActionPath = (path: string, scope: string): string => {
      if (path.startsWith('params.')) return 'action.params'
      const { lookupScope, lookupKey, topKey } = normalizeActionFieldTarget(path, scope)
      return `${lookupScope}.${topKey || lookupKey}`
    }
    if (tabId === 'runtime-settings') {
      return runtimePath || undefined
    }
    if (tabId === SCRIPT_JSON_TAB_ID) {
      if (dslCursorContext?.templateToken) return sanitizeTemplateToken(dslCursorContext.templateToken)
      if (dslCursorContext?.configPath) {
        return (
          resolveConfigPathWithMapParent(dslCursorContext.configPath, runtimeConfigField)?.field.path ??
          dslCursorContext.configPath
        )
      }
      if (dslCursorContext?.actionFieldPath) {
        return toAgentActionPath(dslCursorContext.actionFieldPath, dslCursorContext.scope)
      }
      if (dslCursorContext?.propertyKey) return `${dslCursorContext.scope}.${dslCursorContext.propertyKey}`
      return undefined
    }
    if (workspaceMode === 'author' && tabId === ACTION_LIST_TAB_ID) {
      if (bodyTemplateToken) return sanitizeTemplateToken(bodyTemplateToken)
      return focusedActionField ? toAgentActionPath(focusedActionField.path, 'action') : undefined
    }
    if (tabId === 'parameter-data' && focusedDataField) {
      return `${focusedDataField.kind}.${focusedDataField.name}`
    }
    return undefined
  }, [bodyTemplateToken, dslCursorContext, focusedActionField, focusedDataField])

  const authorSelectedFieldPathForAgent = resolveContextualAgentFieldPath(
    effectiveActiveCenterTabId,
    'author',
    runtimeCompanion.authorSelectedFieldPath,
  )
  const debugSelectedFieldPathForAgent = resolveContextualAgentFieldPath(
    effectiveActiveCenterTabId,
    'debug',
    runtimeCompanion.debugSelectedFieldPath,
  )

  const agentSelectedParameterName = effectiveActiveCenterTabId === 'parameter-data'
    ? (resolvedDataWorkspaceSection === 'parameters' ? authorSelectedParameter?.name : undefined)
    : selectedOutlineParameterExists && selectedOutlineParameter
      ? selectedOutlineParameter.name
      : undefined
  const dataWorkspaceFocusLabel = effectiveActiveCenterTabId === 'parameter-data'
    ? (resolvedDataWorkspaceSection === 'datasets' && authorSelectedDataSource
      ? `Dataset: ${authorSelectedDataSource.name}`
      : resolvedDataWorkspaceSection === 'shared' && authorSelectedSharedAlias
        ? `Shared table: ${authorSelectedSharedAlias}`
        : resolvedDataWorkspaceSection === 'parameters' && authorSelectedParameter
          ? `Parameter: ${authorSelectedParameter.name}`
          : `Data section: ${resolvedDataWorkspaceSection}`)
    : undefined
  const debugResolvedGroupId = runtimeCompanion.debugActiveGroupId
    ?? getCanonicalGroupForSection(activeRuntimeSettingsSection, activeHTTPTransportTab)
  const debugResolvedGroupLabel = getCanonicalRuntimeGroup(debugResolvedGroupId).label

  const authorAgentPageContext = useMemo<AIAgentPageContext>(() => ({
    workspace: 'author',
    active_tab: effectiveActiveCenterTabId,
    selected_field_path: authorSelectedFieldPathForAgent,
    selected_action: activeInspectorScope
      ? {
          phase: activeInspectorScope.phase,
          action_index: activeInspectorScope.actionIndex,
          step_path: authorCodeFocus?.stepPath,
        }
      : undefined,
    selected_parameter: agentSelectedParameterName,
    data_section: effectiveActiveCenterTabId === 'parameter-data' ? resolvedDataWorkspaceSection : undefined,
  }), [
    activeInspectorScope,
    agentSelectedParameterName,
    authorCodeFocus?.stepPath,
    authorSelectedFieldPathForAgent,
    effectiveActiveCenterTabId,
    resolvedDataWorkspaceSection,
  ])
  const authorAgentFocusLabel = dataWorkspaceFocusLabel
    || (activeInspectorScope ? `Step: ${activeInspectorScope.action.name || activeInspectorScope.action.type}` : `Surface: ${authorPrimaryTabLabel}`)
  const debugAgentAllowsPacingOverrides = !concurrencyDebugProtocolUnsupportedReason(script.protocol)
    || isConcurrencySession(effectiveBrowserReplaySession, activeSavedRun ? undefined : currentRunRef.current?.concurrency)
  const debugAgentPageContext = useMemo<AIAgentPageContext>(() => {
    const isRuntimeTab = effectiveActiveCenterTabId === 'runtime-settings'
    const isDataTab = effectiveActiveCenterTabId === 'parameter-data'
    const debugSelectedAction = selectedDebugRow
      ? {
          phase: selectedDebugRow.phase,
          action_index: selectedDebugRow.actionIndex,
          step_path: selectedReplayEvent?.step_path,
        }
      : typeof selectedReplayEvent?.action_index === 'number'
        ? {
            phase: selectedReplayEvent.phase,
            action_index: Math.round(selectedReplayEvent.action_index),
            step_path: selectedReplayEvent.step_path,
          }
        : activeInspectorScope
          ? {
              phase: activeInspectorScope.phase,
              action_index: activeInspectorScope.actionIndex,
              step_path: authorCodeFocus?.stepPath,
            }
          : undefined
    const debugOverridePaths = sessionOverridePaths(
      replayOptions.runtimeOverrides,
      debugAgentAllowsPacingOverrides,
    )
    const debugContext: AIAgentDebugContextInput | undefined =
      selectedReplayEvent || debugOverridePaths.length > 0
        ? {
            ...(selectedReplayEvent ? {
              phase: selectedDebugRow?.phase ?? selectedReplayEvent.phase,
              action_index: typeof selectedReplayEvent.action_index === 'number'
                ? Math.round(selectedReplayEvent.action_index)
                : selectedDebugRow?.actionIndex,
              action_name: selectedReplayEvent.action_name || selectedDebugRow?.action.name,
              success: selectedReplayEvent.success,
              status_code: selectedReplayEvent.status_code,
              duration_ms: typeof selectedReplayEvent.duration_ms === 'number'
                ? Math.round(selectedReplayEvent.duration_ms)
                : undefined,
              diagnosis_category: selectedReplayEvent.diagnosis?.category,
              diagnosis_severity: selectedReplayEvent.diagnosis?.severity,
              diagnosis_cause: selectedReplayEvent.diagnosis?.cause,
              unresolved_variables: selectedReplayEvent.diagnosis?.unresolved_variables,
            } : {}),
            ...(debugOverridePaths.length > 0 ? { session_override_paths: debugOverridePaths } : {}),
          }
        : undefined
    return {
      workspace: 'debug',
      active_tab: effectiveActiveCenterTabId,
      active_group: isRuntimeTab ? debugResolvedGroupId : undefined,
      active_section: isRuntimeTab ? activeRuntimeSettingsSection : undefined,
      selected_field_path: debugSelectedFieldPathForAgent,
      selected_action: debugSelectedAction,
      selected_parameter: agentSelectedParameterName,
      data_section: isDataTab ? resolvedDataWorkspaceSection : undefined,
      debug_context: debugContext,
    }
  }, [
    activeInspectorScope,
    activeRuntimeSettingsSection,
    agentSelectedParameterName,
    authorCodeFocus?.stepPath,
    debugAgentAllowsPacingOverrides,
    debugResolvedGroupId,
    debugSelectedFieldPathForAgent,
    effectiveActiveCenterTabId,
    replayOptions.runtimeOverrides,
    resolvedDataWorkspaceSection,
    selectedDebugRow,
    selectedReplayEvent,
  ])
  const debugAgentFocusLabel = (() => {
    if (effectiveActiveCenterTabId === 'runtime-settings') {
      return undefined
    }
    if (dataWorkspaceFocusLabel) return dataWorkspaceFocusLabel
    if (selectedReplayEvent) {
      return `Replay step: ${selectedReplayEvent.action_name || selectedReplayEvent.action_type || selectedReplayEvent.phase}`
    }
    if (activeInspectorScope) {
      return `Step: ${activeInspectorScope.action.name || activeInspectorScope.action.type}`
    }
    return `Debug surface: ${authorPrimaryTabLabel}`
  })()
  const askDebugAgent = (promptText: string) => runtimeCompanion.askAgentAboutItem(promptText, {
    onSelectTab: () => {
      setDebugDetailCollapsed(false)
      setDebuggerTab('agent')
    },
  })
  const agentScriptPayload = useMemo<ScriptDefinition>(() => ({
    name: script.name || 'Untitled script',
    version: script.version || '1.0.0',
    protocol: script.protocol || 'http',
    config: script.config,
    init: script.init,
    actions: script.actions ?? [],
    teardown: script.teardown,
    parameters: script.parameters,
    data_sources: script.data_sources,
  }), [script.actions, script.config, script.data_sources, script.init, script.name, script.parameters, script.protocol, script.teardown, script.version])
  const authorRightSidebarContext: AuthorRightSidebarContext = (() => {
    if (effectiveActiveCenterTabId === SCRIPT_JSON_TAB_ID) {
      if (activeScriptJsonSidebarTab === 'help') {
        return { kind: 'companion-help', title: 'Help', railLabel: 'Help' }
      }
      if (activeScriptJsonSidebarTab === 'agent') {
        return { kind: 'companion-agent', title: 'Agent', railLabel: 'Agent' }
      }
      if (activeScriptJsonSidebarTab === 'auto-params') {
        return { kind: 'auto-parameterization', title: selectedOutlineParameterExists && !parameterPaneShowAuto ? 'Parameter' : 'Parameters', railLabel: 'Context', wide: true }
      }
      if (activeScriptJsonSidebarTab === 'details' && activeInspectorScope) {
        return { kind: 'inspector', title: 'Action context', railLabel: 'Context' }
      }
      return { kind: 'signals', title: 'Insights', railLabel: 'Context' }
    }
    if (effectiveActiveCenterTabId === 'runtime-settings') {
      return runtimeCompanion.activeTab === 'agent'
        ? { kind: 'runtime-settings', title: 'Agent', railLabel: 'Agent' }
        : { kind: 'runtime-settings', title: 'Help', railLabel: 'Help' }
    }
    if (effectiveActiveCenterTabId === 'parameter-data') {
      return runtimeCompanion.activeTab === 'agent'
        ? { kind: 'companion-agent', title: 'Agent', railLabel: 'Agent' }
        : { kind: 'companion-help', title: 'Help', railLabel: 'Help' }
    }
    if (authorCompanionMode === 'help') {
      return { kind: 'companion-help', title: 'Help', railLabel: 'Help' }
    }
    if (authorCompanionMode === 'agent') {
      return { kind: 'companion-agent', title: 'Agent', railLabel: 'Agent' }
    }
    switch (effectiveActiveCenterTabId) {
      case ACTION_LIST_TAB_ID:
        if (activeInspectorScope) {
          return { kind: 'inspector', title: 'Action context', railLabel: 'Context' }
        }
        return { kind: 'signals', title: 'Insights', railLabel: 'Context' }
      case 'imported-metadata':
        return { kind: 'imported-metadata', title: 'Source Mapping', railLabel: 'Map' }
      case 'object-descriptors':
        return { kind: 'object-descriptors', title: 'Object Descriptors', railLabel: 'Objects' }
      case 'http-conversion':
        return { kind: 'http-conversion', title: 'HTTP conversion', railLabel: 'HTTP' }
      case BROWSER_REPLAY_TAB_ID:
        return { kind: 'browser-replay', title: 'Browser Replay', railLabel: 'Replay' }
      default:
        return { kind: 'signals', title: 'Insights', railLabel: 'Insights' }
    }
  })()
  const renderReadinessValidationResult = () => {
    const hasCurrentBoundResult = validatedBinding !== null && validationResultIsCurrent
    const hasTransitionContextWarning = validatedBinding !== null && !validationResultIsCurrent && Boolean(validationContextChangeLabel)
    if (!hasCurrentBoundResult && !unboundValidationIsCurrent && !hasTransitionContextWarning) return null
    if (hasTransitionContextWarning) {
      return (
        <div className="readiness-validation-result" aria-live="polite">
          <div className="readiness-validation-message warning">
            <strong>Readiness results no longer apply: {validationContextChangeLabel} changed since the check. Recheck readiness.</strong>
          </div>
        </div>
      )
    }
    // A check that failed only for import review folds holds promotion, not a
    // debug run: it reads as the review the status chip names, each fold by
    // its review title, while the result itself stays a failed check.
    const issues = validationSidebarResult?.issues || []
    const reviewOnly = validationSidebarResult?.tone === 'error'
      && issues.length > 0
      && issues.every(isPromotionOnlyValidationIssue)
    // A fold restating a problem listed already (promotionFoldCoveredByGate)
    // is that problem, left out here as Author Problems leaves it out. One
    // such as a step gate refuses a debug run, so while any remains, or
    // anything else refuses a run, the review does not say none is refused.
    const listedIssues = issues.filter(issue => !promotionFoldCoveredByGate(issue, promotionFoldCodes))
    const reviewAllowsDebug = listedIssues.length === issues.length && replayGate.kind !== 'blocked'
    return (
      <div className="readiness-validation-result" aria-live="polite">
        {validationSidebarResult && (
          <div className={`readiness-validation-message ${reviewOnly ? 'warning' : validationSidebarResult.tone}`}>
            <strong>{reviewOnly ? `Needs import review before promotion.${reviewAllowsDebug ? ' Debug runs are not refused for it.' : ''}` : validationSidebarResult.message}</strong>
            {listedIssues.length > 0 && (
              <ul>
                {listedIssues.map((issue, index) => (
                  <li key={`validation-issue-${index}`}>{reviewOnly ? promotionReviewText(issue, promotionFoldCodes).title : issue}</li>
                ))}
              </ul>
            )}
            {validationSidebarResult.warnings.length > 0 && (
              <ul>
                {validationSidebarResult.warnings.map((warning, index) => (
                  <li key={`validation-warning-${index}`}>{warning}</li>
                ))}
              </ul>
            )}
          </div>
        )}
        {validationEvidence && <ValidationEvidencePanel evidence={validationEvidence} />}
      </div>
    )
  }
  // Checks & readiness lists each review gate where Author Problems does (on
  // the nested step it sits on, so two alike in one transaction read apart),
  // and opens it the way its Author Problems row does.
  const reviewGateLocation = (message: string) => {
    const gate = parseReviewGateIssue(message)
    if (!gate) return undefined
    const phase = gate.phase === 'actions' ? 'action' : gate.phase
    const step = scriptPhaseActionRows.find(candidate => candidate.phase === phase && candidate.actionIndex === gate.actionIndex)
    const stepPath = step ? stepPathForJsonSubPath(step.action, gate.subPath) : undefined
    return actionBreadcrumb(script, { phase, actionIndex: gate.actionIndex, ...(stepPath ? { stepPath } : {}) })
  }
  const selectReviewGate = (message: string, problem?: { code: string; message: string }) => {
    // The clicked problem's own row first: the value row a dependency code
    // folded into (a configuration reference opens Runtime Settings), else
    // its code's row. Then the gate's own row (one per code for a gate with
    // several), else the row for exactly its step, else the value row a gate
    // folded into names; never a row whose path only starts the same
    // (actions[1], actions[12]).
    const id = `readiness:issue:${message.trim().replace(/\s+/g, ' ').toLowerCase()}`
    const gate = parseReviewGateIssue(message)
    const actionPath = gate ? `${gate.phase}[${gate.actionIndex}]${gate.subPath}` : undefined
    const value = problem?.code ? dependencyCodeValue(problem.code) : undefined
    const issue = (value ? readinessIssues.find(candidate => candidate.id === `readiness:blocking:${value}` || candidate.id === `readiness:saved-review:${value}`) : undefined)
      || (problem?.code ? readinessIssues.find(candidate => candidate.id === `${id}#${problem.code}`) : undefined)
      || readinessIssues.find(candidate => candidate.id === id || candidate.id.startsWith(`${id}#`))
      || (actionPath ? readinessIssues.find(candidate => candidate.actionPath === actionPath) : undefined)
      || (gate?.codes || []).map(code => dependencyCodeValue(code)).filter(Boolean)
        .map(name => readinessIssues.find(candidate => candidate.id === `readiness:blocking:${name}`)).find(Boolean)
    const row = issue && editorIssueDetailsRef.current.find(candidate => candidate.id === issue.id)
    const phase = gate ? (gate.phase === 'actions' ? 'action' : gate.phase) : undefined
    const step = gate && scriptPhaseActionRows.find(candidate => candidate.phase === phase && candidate.actionIndex === gate.actionIndex)
    if (row?.onSelect) {
      activateWorkspaceTab('author')
      openCenterTab(ACTION_LIST_TAB_ID)
      setNarrowAuthorPane('editor')
      row.onSelect()
    } else if (gate && step) {
      // Listed nowhere else: open the gate's own step, on its repair.
      const stepPath = stepPathForJsonSubPath(step.action, gate.subPath)
      activateWorkspaceTab('author')
      selectAuthorStep(step, stepPath)
      if (gate.codes.length) focusReplayBlockerRepair({ phase: step.phase, actionIndex: step.actionIndex, ...(stepPath ? { stepPath } : {}) })
    } else setShowAuthorProblems(true)
  }
  const renderReadyToRunCard = ({ showChecklist = false }: { showChecklist?: boolean } = {}) => {
    const validationDetails = renderReadinessValidationResult()
    const validationHasAttention = (validationResultIsCurrent && Boolean(validationSidebarResult && validationSidebarResult.tone !== 'success'))
      || unboundValidationIsCurrent
      || (validatedBinding !== null && !validationResultIsCurrent && Boolean(validationContextChangeLabel))
    return (
      <div className="utility-card debug-readiness-card">
        <div className="utility-card-header readiness-card-header">
          <strong>Ready for debug?</strong>
          <div className="readiness-header-actions">
            <TooltipButton
              type="button"
              className="btn btn-sm btn-secondary"
              onClick={() => { void handleValidateScript() }}
              disabled={validateScriptDisabled}
              title={validateScriptTitle}
            >
              {validating ? 'Checking…' : 'Recheck'}
            </TooltipButton>
          </div>
        </div>
        <ReplayPreflightCard
          preflight={replayPreflight}
          compact
          onConfigureSecrets={projectId ? openProjectSecrets : undefined}
          configureSecretsLabel={scriptId ? 'Configure secrets' : 'Save & configure secrets'}
          secretDescriptions={missingSecretDescriptions}
          secretStatusState={replaySecretStatusState}
          onRetrySecretStatus={replaySecretStatusState === 'unavailable'
            ? () => setProjectSecretProbeRetryGeneration(generation => generation + 1)
            : undefined}
          issueBreadcrumb={reviewGateLocation}
          onSelectIssue={(issue, problem) => {
            setDebuggerReadinessOpen(false)
            selectReviewGate(issue, problem)
          }}
          script={script}
        />
        <p className="readiness-validation-summary">
          Validation evidence: {validationResultIsCurrent
            ? validationPassed
              ? 'passed'
              : validationNeedsImportReview
                ? 'needs import review before promotion'
                : 'needs changes'
            : (unboundValidationIsCurrent && validationSidebarResult?.tone === 'warning') || (validatedBinding !== null && Boolean(validationContextChangeLabel))
              ? 'stale; recheck this draft'
              : unboundValidationIsCurrent && validationSidebarResult?.tone === 'error'
                ? 'check failed; recheck this draft'
                : 'not checked'}.
          {problemCount > 0 && (
            <>
              {' '}
              <button
                type="button"
                className="link-button"
                data-testid="readiness-open-problems"
                onClick={() => {
                  setDebuggerReadinessOpen(false)
                  topbarActionHandlersRef.current.probs()
                }}
              >
                {workspaceTab === 'debug' ? `Open Problems (${problemCount})` : `Open Author Problems (${problemCount})`}
              </button>
            </>
          )}
        </p>
        {validationDetails && (
          <details className="debugger-popover-section" open={validationHasAttention || undefined}>
            <summary>
              <span className="debugger-popover-section-title">Detailed validation evidence</span>
            </summary>
            <div className="debugger-popover-section-body">
              {validationDetails}
            </div>
          </details>
        )}
        {showChecklist && (
          <details className="debugger-popover-section">
            <summary>
              <span className="debugger-popover-section-title">Evidence required for approval</span>
              <span className="ux-type-chip">{approvalReady ? 'Ready' : 'Pending'}</span>
            </summary>
            <div className="debugger-popover-section-body utility-checklist">
              {convergenceItems.map(item => (
                <div key={item.key} className="utility-checklist-item">
                  <div>
                    <strong>{item.label}</strong>
                    <span>{item.status}</span>
                  </div>
                </div>
              ))}
            </div>
          </details>
        )}
      </div>
    )
  }
  const commonContextualHelpProps = {
    script,
    selectedParameter: authorSelectedParameter,
    dataWorkspaceSection: resolvedDataWorkspaceSection,
    selectedDataSource: authorSelectedDataSource,
    selectedSharedAlias: authorSelectedSharedAlias,
    dslCursorContext,
    focusedDataField,
    selectedSourceMapping: sourceReview ? selectedSourceMapping : null,
    sourceMappingViewMode: effectiveSourceMappingViewMode,
  }
  const commonCompanionAgentProps = {
    session: companionAgentSession,
    script: agentScriptPayload,
    scriptId,
    projectId,
    pendingPromptSeed: runtimeCompanion.pendingPromptSeed,
    onUpdateField: agentDraftBlockedReason ? undefined : updateField,
    draftEditBlockedReason: agentDraftBlockedReason,
  }
  const renderContextualRightSidebarContent = (): ReactNode => {
    switch (authorRightSidebarContext.kind) {
      case 'auto-parameterization': {
        const showParameterDetails = selectedOutlineParameterExists && selectedOutlineParameter && !parameterPaneShowAuto
        const parameterPaneToggle = selectedOutlineParameterExists ? (
          <TabList className="parameter-pane-toggle ux-segmented-control" role="tablist" aria-label="Parameter view">
            <TooltipButton
              id="dsl-param-view-tab-details"
              type="button"
              role="tab"
              aria-selected={!parameterPaneShowAuto}
              aria-controls={!parameterPaneShowAuto ? 'dsl-param-view-panel-details' : undefined}
              className={`ux-segmented-item${!parameterPaneShowAuto ? ' active' : ''}`}
              onClick={() => setParameterPaneShowAuto(false)}
              title={`Settings for ${selectedOutlineParameterName}`} tabIndex={(!parameterPaneShowAuto) ? 0 : -1}
            >
              Parameters
            </TooltipButton>
            <button
              id="dsl-param-view-tab-auto"
              type="button"
              role="tab"
              aria-selected={parameterPaneShowAuto}
              aria-controls={parameterPaneShowAuto ? 'dsl-param-view-panel-auto' : undefined}
              className={`ux-segmented-item${parameterPaneShowAuto ? ' active' : ''}`}
              onClick={() => setParameterPaneShowAuto(true)} tabIndex={(parameterPaneShowAuto) ? 0 : -1}
            >
              Auto params
            </button>
          </TabList>
        ) : null
        if (showParameterDetails) {
          const dslRanges = jsonDirty ? null : getScriptDslDocument().ranges
          return (
            <div className="parameter-pane">
              {parameterPaneToggle}
              <div id="dsl-param-view-panel-details" role="tabpanel" aria-labelledby="dsl-param-view-tab-details">
                <LazyLoadBoundary title="The parameter details view could not be loaded.">
                <Suspense fallback={<LoadingState what="parameter details" />}>
                <SelectedParameterDetails
                  parameter={selectedOutlineParameter}
                  referenceLines={dslSelectedParameterReferenceLines}
                  usages={!dslRanges ? undefined : parameterUsages(script, selectedOutlineParameter.name).map(usage => ({ path: usage.path, label: parameterUsageLabel(script, usage.path), line: lineRangeForTargetPath(dslRanges, `script.${usage.path}`)?.startLine || 0 })).filter(usage => usage.line > 0)}
                  dataInfo={selectedParameterDataInfo}
                  onJumpToLine={(line, path) => {
                    if (path && path !== 'Full script') {
                      setInspectedUsageFocus({ path: `script.${path}`, focusKey: authorCodeFocusRef.current?.key || '' })
                    }
                    setNarrowAuthorPane('editor')
                    setShowFullScriptJson(true)
                    openCenterTab(SCRIPT_JSON_TAB_ID)
                    requestJsonLineJump(line)
                  }}
                  onEditInDataTab={() => {
                    if (selectedOutlineParameterIndex >= 0) selectParameterData(selectedOutlineParameterIndex)
                    openEditorSection('parameter-data')
                  }}
                />
                </Suspense>
                </LazyLoadBoundary>
              </div>
            </div>
          )
        }
        const autoParamsBody = (
          <LazyLoadBoundary title="The auto-parameterization panel could not be loaded.">
          <Suspense fallback={<LoadingState what="auto parameterization" />}>
          <AutoParameterizationSidebar
            activeCandidateId={activeAutoParameterCandidate?.id || null}
            activeOccurrenceIndex={normalizedAutoParameterOccurrenceIndex}
            activeOccurrenceLabel={formatParameterCandidateOccurrence(activeAutoParameterOccurrence)}
            candidateMatchCount={autoParameterCandidateMatchRanges.length}
            onApplyAutoParameterization={applyAutoParameterization}
            onNextOccurrence={() => moveAutoParameterOccurrence(1)}
            onPreviousOccurrence={() => moveAutoParameterOccurrence(-1)}
            onSelectCandidate={selectAutoParameterCandidate}
            onUpdateParameterCandidate={updateCandidate}
            parameterCandidates={parameterCandidates}
            seedRows={autoParamSeedRows}
            onSeedRowsChange={setAutoParamSeedRows}
          />
          </Suspense>
          </LazyLoadBoundary>
        )
        return (
          <div className="parameter-pane">
            {parameterPaneToggle}
            {parameterPaneToggle ? (
              <div id="dsl-param-view-panel-auto" role="tabpanel" aria-labelledby="dsl-param-view-tab-auto">
                {autoParamsBody}
              </div>
            ) : autoParamsBody}
          </div>
        )
      }
      case 'parameters':
        return (
          <LazyLoadBoundary title="The parameters companion panel could not be loaded.">
          <Suspense fallback={<LoadingState what="parameters" />}>
          <ParameterSidebar
            mergeSummary={parameterMergeSummary}
            onAddParameter={addParameter}
            onMergeParameterSources={mergeParameterSourceFiles}
            onSelectParameter={index => { selectParameterData(index); setNarrowAuthorPane('editor') }}
            parameters={script.parameters || []}
            selectedParameterIdx={selectedParameterIdx}
          />
          </Suspense>
          </LazyLoadBoundary>
        )
      case 'inspector':
        return renderActionContextCard()
      case 'imported-metadata':
        return (
          <LazyLoadBoundary title="The imported metadata panel could not be loaded.">
          <Suspense fallback={<LoadingState what="imported metadata" />}>
          <ImportedMetadataUtilityPanel
            activeAction={activeAction}
            controller={importReviewController}
            migrationSuggestions={migrationSuggestions}
            onApplyMigrationSuggestion={applyMigrationSuggestion}
            onFocusSelectedAction={index => { focusSourceMappingForAction(index); setNarrowAuthorPane('editor') }}
            onOpenMappedDataSource={openImportedDataSourceReview}
            scriptName={script.name}
          />
          </Suspense>
          </LazyLoadBoundary>
        )
      case 'object-descriptors':
        return (
          <LazyLoadBoundary title="The object descriptors panel could not be loaded.">
          <Suspense fallback={<LoadingState what="object descriptors" />}>
          <ObjectDescriptorUtilityPanel
            controller={importReviewController}
            onApplyCandidate={applyObjectDescriptorCandidate}
            onSelectAction={index => { requestInspectorSection('request'); selectAuthorAction(index); setNarrowAuthorPane('editor') }}
          />
          </Suspense>
          </LazyLoadBoundary>
        )
      case 'http-conversion':
        return (
          <>
            <div className="utility-card">
              <div className="utility-card-header">
                <strong>Conversion Gate</strong>
                <span>{httpConversionReview.status.replace(/_/g, ' ')}</span>
              </div>
              <div className="utility-metric-row">
                <span className="metric-badge">{httpConversionReview.browserActionCount} browser</span>
                <span className="metric-badge">{httpConversionReview.candidateRequestCount} requests</span>
                <span className="metric-badge">{httpConversionReview.replayEvidence ? 'replay' : 'no replay'}</span>
              </div>
              <div className="utility-stack">
                {httpConversionReview.findings.map((finding, index) => (
                  <div key={`http-sidebar-${index}`} className="utility-list-item">{finding}</div>
                ))}
              </div>
            </div>
            <div className="utility-card">
              <div className="utility-card-header">
                <strong>Review actions</strong>
                <span>{httpConversionPreview ? 'Preview ready' : 'No preview'}</span>
              </div>
              <div className="utility-stack">
                <button type="button" className="btn btn-sm btn-primary" onClick={handleGenerateBrowserHTTPPreview} disabled={httpConversionGenerating || !httpConversionReview.networkEvidence}>
                  {httpConversionGenerating ? 'Generating…' : 'Generate HTTP Draft Preview'}
                </button>
                <button type="button" className="btn btn-sm btn-secondary" onClick={() => activateWorkspaceTab('debug')}>Debug</button>
                <button type="button" className="btn btn-sm btn-secondary" onClick={() => openEditorSection('parameter-data')}>Review parameters</button>
                <button type="button" className="btn btn-sm btn-secondary" onClick={() => openEditorSection('runtime')}>Review runtime settings</button>
              </div>
            </div>
          </>
        )
      case 'browser-replay':
        return (
          <>
            {renderReadyToRunCard()}
            <div className="utility-card">
              <div className="utility-card-header">
                <strong>Replay Evidence</strong>
                <span>{debugEvidenceStatus}</span>
              </div>
              <ul className="utility-list">
                <li className="utility-list-item">{replayReport ? `${replayReport.events.length} captured event${replayReport.events.length === 1 ? '' : 's'}` : 'No completed replay report attached.'}</li>
                <li className="utility-list-item">{browserReplaySession?.events?.length || 0} live session event{(browserReplaySession?.events?.length || 0) === 1 ? '' : 's'}</li>
              </ul>
              <button type="button" className="btn btn-sm btn-secondary" onClick={() => activateWorkspaceTab('debug')}>Open Debugger</button>
            </div>
          </>
        )
      case 'runtime-settings':
        return (
          <LazyLoadBoundary title="Runtime companion could not be loaded.">
            <Suspense fallback={<LoadingState what="runtime companion" />}>
              <ScriptRuntimeSettingsSidebar
                key={companionResetKey}
                session={companionAgentSession}
                activeGroupId={runtimeCompanion.authorActiveGroupId}
                activeHTTPTransportTab={activeHTTPTransportTab}
                activeSection={activeRuntimeSettingsSection}
                activeTab={runtimeCompanion.activeTab}
                onAskAgentAboutSetting={runtimeCompanion.askAgentAboutSetting}
                onClearSelection={() => {
                  runtimeCompanion.clearAuthorSelectedField()
                  setHelpFocusCue(null)
                }}
                onSelectField={runtimeCompanion.setAuthorSelectedFieldPath}
                onSelectTab={runtimeCompanion.setActiveTab}
                onUpdateField={agentDraftBlockedReason ? undefined : updateField}
                draftEditBlockedReason={agentDraftBlockedReason}
                parityEntries={importSummary.runtimeSettingsParity}
                paritySummary={runtimeSettingParitySummary}
                pendingPromptSeed={runtimeCompanion.pendingPromptSeed}
                projectId={projectId}
                script={script}
                scriptId={scriptId}
                selectedFieldPath={runtimeCompanion.authorSelectedFieldPath}
                // Only imported scripts have the read-only source panel; an authored
                // script's parity entries are config-derived with no source rows to show.
                onOpenImportedSource={script.metadata?.import?.preserved?.runtime_files
                  ? () => {
                      openCenterTab('runtime-settings')
                      setNarrowAuthorPane('editor')
                      selectRuntimeSettingsSection('imported_source')
                    }
                  : undefined}
              />
            </Suspense>
          </LazyLoadBoundary>
        )
      case 'companion-help':
        return (
          <LazyLoadBoundary title="Help companion could not be loaded.">
            <Suspense fallback={<LoadingState what="contextual help" />}>
              <ScriptContextualHelpPanel
                {...commonContextualHelpProps}
                surface={authorHelpSurface}
                selectedAction={activeInspectorScope?.action ?? null}
                selectedActionPath={activeInspectorScope?.path ?? null}
                selectedActionIsSubAction={Boolean(activeInspectorScope?.subAction)}
                focusedActionField={focusedActionField?.path ?? null}
                focusedActionNested={focusedActionField?.nested}
                focusedActionTypeHint={focusedActionField?.actionType ?? null}
                bodyTemplateToken={bodyTemplateToken}
                onClearFieldSelection={() => {
                  setHelpFocusCue(null)
                  if (authorHelpSurface === 'source') {
                    setDslCursorContext(null)
                  } else if (authorHelpSurface === 'parameter-data') {
                    setFocusedDataField(null)
                  } else if (authorHelpSurface === 'imported-metadata') {
                    setSelectedSourceMapping(null)
                  } else {
                    setFocusedActionField(null)
                    setBodyTemplateToken(null)
                  }
                }}
                onAskAgent={promptText => runtimeCompanion.askAgentAboutItem(
                  promptText,
                  effectiveActiveCenterTabId === SCRIPT_JSON_TAB_ID
                    ? { onSelectTab: () => handleScriptJsonSidebarChange('agent') }
                    : { authorTabId: effectiveActiveCenterTabId },
                )}
              />
            </Suspense>
          </LazyLoadBoundary>
        )
      case 'companion-agent':
        return (
          <div className="runtime-agent-tabpanel">
            <LazyLoadBoundary title="AI agent companion could not be loaded.">
              <Suspense fallback={<LoadingState what="AI agent" />}>
                <RuntimeSettingsAgentPanel
                  {...commonCompanionAgentProps}
                  active
                  selectedFieldPath={authorSelectedFieldPathForAgent}
                  focusSummaryLabel={authorAgentFocusLabel}
                  pageContext={authorAgentPageContext}
                />
              </Suspense>
            </LazyLoadBoundary>
          </div>
        )
      default:
        return null
    }
  }

  return (<>
    {/* Data pools this edit created and no longer uses: offered here, whatever tab the undo happened in. */}
    {/* A chunk that fails to load stays here: it never takes the editor (and its unsaved edits) down. */}
    {Boolean(dataPoolLinking.linking?.sessionOffers?.length) && <LazyLoadBoundary title="The note about data pools created while editing could not be loaded."><Suspense fallback={null}><PoolSessionOffers linking={dataPoolLinking.linking} /></Suspense></LazyLoadBoundary>}
    {catalogFieldDrafts.problem && <div className="form-error" role="alert">
      Fix action fields before saving: {catalogFieldDrafts.problem}{' '}
      <button type="button" className="btn btn-ghost btn-sm" onClick={clearCatalogOnlyFieldDrafts}>Discard field edits</button>
    </div>}
    {auraEnvelopeDrafts.problem && <div className="form-error" role="alert">
      Fix Aura envelope edits before saving: {auraEnvelopeDrafts.problem}{' '}
      <button type="button" className="btn btn-ghost btn-sm" onClick={() => auraEnvelopeDrafts.discard(auraEnvelopeDrafts.problemKey)}>Discard this step&apos;s Aura edits</button>
    </div>}
    {/* The return target (an import review this draft came from) leaves the
        editor through the session's guard, as Close does. */}
    {returnTarget && <div className="authoring-return-bar">
      <button className="btn btn-secondary" onClick={returnToSource}>{returnTarget.label}</button>
      {returnTarget.description && <span>{returnTarget.description}</span>}
    </div>}
<SuppressWorkspaceFieldHelpContext.Provider value={true}><div
      className="script-editor"
      ref={editorElementRef}
      data-author-pane={narrowAuthorPane}
      role="presentation"
      onFocusCapture={event => handleContextualHelpFieldFocus(event.target)}
      onClickCapture={event => handleContextualHelpFieldFocus(event.target)}
      onKeyDown={event => {
      if (workspaceTabRef.current !== 'author' || latestJsonDirtyRef.current || currentAuthoringSourceRef.current.jsonDirty || currentAuthoringSourceRef.current.invalid || !(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== 'z' || isTextEntryTarget(event.target)) return
      event.preventDefault()
      if (event.shiftKey) redoEditorChange(); else undoEditorChange()
    }}>
      <p className="sr-only" role="status" data-repair-announcement>{repairAnnouncement}</p>
      {outlineMenu && (
        <ContextMenu
          label={outlineMenu.keys.length > 1 ? `Actions for ${outlineMenu.keys.length} selected rows` : 'Step actions'}
          point={outlineMenu.point}
          items={outlineMenuItems(outlineMenu.keys)}
          onSelect={id => runOutlineMenuCommand(id, outlineMenu)}
          onClose={returnFocus => { if (returnFocus) focusOutlineRow(outlineMenu.rowKey); setOutlineMenu(null) }}
        />
      )}
      {txnNaming?.kind === 'wrap' && (() => {
        const resolved = resolveWrapTarget(script, outlineModel, txnNaming.keys)
        if (!resolved.ok) return null
        const close = (returnFocus: boolean) => {
          if (returnFocus) { if (txnNaming.returnKey) focusOutlineRow(txnNaming.returnKey); else if (txnNaming.opener?.isConnected) txnNaming.opener.focus() }
          setTxnNaming(null)
        }
        return (
          <TransactionNameDialog
            title="Wrap in transaction"
            point={txnNaming.point}
            initialName={defaultWrapTransactionName(script, resolved.target)}
            submitLabel="Wrap"
            timing={{ perStep: resolved.target.perStep, summary: timing => wrapSummary(resolved.target, timing) }}
            sla={{
              defaultThresholdMs: script.config.transaction_sla?.default_threshold_ms,
              defaultRequiredMetPct: script.config.transaction_sla?.default_required_met_pct,
            }}
            nameInUse={transactionNameInUse}
            nameConflict={name => nestedNameConflict(script, resolved.target, name)}
            onSubmit={(name, timing, slaDraft) => { applyWrapInTransaction(txnNaming.keys, name, timing, slaDraft); close(false); focusOutlineRow(SELECTED_OUTLINE_ROW) }}
            onCancel={close}
          />
        )
      })()}
      {txnNaming?.kind === 'rename' && (() => {
        const group = outlineModel.groupsByKey.get(txnNaming.groupKey)
        if (!group) return null
        const current = group.kind === 'subtransaction' ? splitMeasureName(group.name).child : group.name
        // A sub-transaction's name is "Parent||child"; the dialog edits the child.
        const parent = group.kind === 'subtransaction' ? splitMeasureName(group.name).parent : ''
        const fullName = (name: string) => parent ? `${parent}||${name.trim()}` : name
        // A renamed group's row has a new key, which focus follows.
        const close = (returnFocus: boolean, renamedKey: string | null = null) => { if (returnFocus) focusOutlineRow(renamedKey ?? txnNaming.returnKey); setTxnNaming(null) }
        return (
          <TransactionNameDialog
            title={group.kind === 'subtransaction' ? 'Edit sub-transaction & SLA' : 'Edit transaction & SLA'}
            point={txnNaming.point}
            initialName={current}
            submitLabel="Save"
            sla={{
              defaultThresholdMs: script.config.transaction_sla?.default_threshold_ms,
              defaultRequiredMetPct: script.config.transaction_sla?.default_required_met_pct,
              initialTarget: getScriptTransactionSlaEntry(script, group.name)?.target,
              nonEmitting: !groupHasMarkers(group),
              nonEmittingReason: !groupHasMarkers(group) ? GROUPED_TRANSACTION_TAG_DISABLED_REASON : undefined,
            }}
            nameInUse={name => name.trim().toLowerCase() !== current.trim().toLowerCase() && transactionNameInUse(fullName(name))}
            nameConflict={name => nestedNameConflict(script, groupSpan(script, group), fullName(name), group.name)}
            onSubmit={(name, _timing, slaDraft) => close(true, applyRenameTransaction(txnNaming.groupKey, name, slaDraft))}
            onCancel={close}
          />
        )
      })()}
      {txnRemoving && (() => {
        const group = outlineModel.groupsByKey.get(txnRemoving.groupKey)
        if (!group) return null
        const summary = transactionChildSummary(script, group)
        const close = (returnFocus: boolean) => {
          if (returnFocus && txnRemoving.returnKey) focusOutlineRow(txnRemoving.returnKey)
          setTxnRemoving(null)
        }
        return (
          <TransactionRemoveDialog
            kind={group.kind}
            label={group.label}
            point={txnRemoving.point}
            subTransactions={summary.subTransactions}
            nestedTransactions={summary.nestedTransactions}
            onConfirm={mode => { applyRemoveTransaction(txnRemoving.groupKey, mode); close(false); focusOutlineRow(SELECTED_OUTLINE_ROW) }}
            onCancel={close}
          />
        )
      })()}
      {insertSeed && <LazyLoadBoundary dialog title="The step insertion dialog could not be loaded." onDismiss={() => { setInsertDialogError(''); setInsertSeed(null) }}><Suspense fallback={null}><AuthorInsertDialog protocol={script.protocol} seed={insertSeed} phase={insertPhase} position={effectiveInsertPosition} anchorLabel={insertAnchorLabel} canInsertInside={insertInsideSlots.length > 0} insideSlots={insertInsideSlots} insideSlot={effectiveInsertInsideSlot} onInsideSlotChange={slot => { setInsertDialogError(''); setInsertInsideSlot(slot) }} slotError={checkInsertActionForSlot} slotActionError={checkInsertSubtreeForSlot} slotBatchError={checkInsertBatchForSlot} defaultTransactionName={insertDefaultTransactionName} transactionNameError={name => { const { liveScript, liveFocus, position, slot } = resolveLiveInsertPlacement(); return openTransactionConflictAtInsert(liveScript, insertPhase, position, liveFocus, slot, name) || null }} externalError={insertDialogError} onClearExternalError={() => setInsertDialogError('')} onPlan={(phase, position) => { setInsertDialogError(''); setInsertPhase(phase); setInsertPosition(position); if (position !== 'inside') setInsertInsideSlot('') }} onReconcilePlan={(phase, position) => { setInsertPhase(phase); setInsertPosition(position); if (position !== 'inside') setInsertInsideSlot('') }} onInsert={insertPreparedAction} onInsertMany={insertPreparedActions} sharedData={insertSharedData} shouldRestoreFocus={() => restoreInsertDialogFocusRef.current} onClose={() => { restoreInsertDialogFocusRef.current = true; setInsertDialogError(''); setInsertSeed(null) }} onOpenThinkTime={() => { restoreInsertDialogFocusRef.current = false; setInsertDialogError(''); setInsertSeed(null); openCenterTab('runtime-settings'); selectRuntimeSettingsSection('think'); setNarrowAuthorPane('editor'); requestThinkTimeSectionFocus() }} library={renderActionLibrary()} /></Suspense></LazyLoadBoundary>}
      {correlationReview && (
        <CorrelationReviewDialog
          value={correlationReview.value}
          sourceName={correlationReview.sourceName}
          suggestedName={correlationReview.suggestedName}
          taken={correlationReview.taken}
          uses={correlationReview.uses}
          extractorPreview={correlationReview.extractor}
          producerSurfaceLabel={correlationReview.producerSurfaceLabel}
          allowExtractorOnly={correlationReview.allowExtractorOnly}
          extractorOnlyNote={correlationReview.extractorOnlyNote}
          onApply={applyCorrelationReview}
          onClose={() => setCorrelationReview(null)}
        />
      )}
      {showSavedDiff && <IssueDetailsDialog title="Changes since last save" issues={(() => { const diff = changedDocumentLines(baselineJsonRef.current, jsonDirty ? jsonText : (canonicalScriptJson || formatScriptJsonCached(script))); return diff.removed || diff.added ? [{ id: 'saved-diff', severity: 'info', title: `Changed region starting at line ${diff.line}`, description: `BEFORE\n${diff.removed || '(empty)'}\n\nAFTER\n${diff.added || '(empty)'}` }] : [] })()} onClose={() => setShowSavedDiff(false)} />}
      {showAuthorProblems && <IssueDetailsDialog title="Author Problems" issues={editorIssueDetails} onClose={() => setShowAuthorProblems(false)} />}
      {datasetChange && <DatasetChangeReview change={datasetChange} affected={(script.parameters || []).filter(parameter => parameterReadsDataset(parameter) && parameter.data_source?.trim().toLowerCase() === datasetChange.before.name.trim().toLowerCase()).map(parameter => parameter.name)} error={datasetChangeError} onApply={applyDatasetChange} onCancel={() => setDatasetChange(null)} />}
      {/* One row of editor furniture in Author mode, matching the right-aligned
          Close editor and History controls on the Debug tab. */}
      {workspaceTab === 'author' ? (
        <div className="script-evidence-states" aria-label="Script evidence states">
          <TooltipButton type="button" className="btn-icon editor-outline-action-button" onClick={undoEditorChange} disabled={jsonDirty || Boolean(jsonParseMessage) || editorHistory.past.length === 0} title="Undo document change" aria-label="Undo document change"><EditorRailActionIcon kind="undo" /></TooltipButton>
          <TooltipButton type="button" className="btn-icon editor-outline-action-button" onClick={redoEditorChange} disabled={jsonDirty || Boolean(jsonParseMessage) || editorHistory.future.length === 0} title="Redo document change" aria-label="Redo document change"><EditorRailActionIcon kind="redo" /></TooltipButton>
          {hasDocumentChanges && (
            <button type="button" className="btn btn-sm btn-secondary" onClick={() => setShowSavedDiff(true)}>Review changes</button>
          )}
          <ul className="script-status-chips" aria-label="Script status">
            {scriptStatusChips.map(chip => <li key={chip.key} className={`script-status-chip ${chip.tone}`} title={chip.detail}>
              <span className="script-status-mark" aria-hidden="true" />{chip.word}<span className="sr-only">: {chip.detail}</span>
            </li>)}
          </ul>
          {!hasTopbarContributionProvider && onClose && (
            <button type="button" className="btn btn-sm btn-secondary" aria-label="Close script editor" onClick={handleCloseEditor}>Close</button>
          )}
          {!hasTopbarContributionProvider && (
            <button
              type="button"
              className="btn btn-sm btn-secondary script-editor-more"
              disabled={!scriptId}
              title={scriptId ? 'View script history' : 'Save the script to view its history'}
              onClick={() => setShowHistory(true)}
            >
              History
            </button>
          )}
        </div>
      ) : (
        <div className="script-evidence-states-proxy" aria-label="Script evidence states" hidden>
          <ul className="script-status-chips" aria-label="Script status">
            {scriptStatusChips.map(chip => <li key={chip.key} className={`script-status-chip ${chip.tone}`} title={chip.detail}>
              <span className="script-status-mark" aria-hidden="true" />{chip.word}<span className="sr-only">: {chip.detail}</span>
            </li>)}
          </ul>
        </div>
      )}
      {showHistory && scriptId && <ObjectHistoryDialog title={`History · ${currentDraftScript.name || 'Script'}`} projectId={projectId} resourceType="script" resourceId={scriptId} activity={activity} onClose={() => setShowHistory(false)} />}
      {/* Tabs swap the center only: the outline and context panes stay for
          every tab, so the frame never reflows. */}
      {workspaceTab === 'author' && <div className="script-pane-switch" role="group" aria-label="Author panes">
        {(['outline', 'editor', 'inspector'] as const).map(pane => <button type="button" key={pane} aria-pressed={narrowAuthorPane === pane} onClick={() => { setNarrowAuthorPane(pane); if (pane === 'outline') setAuthorOutlineCollapsed(false); if (pane === 'inspector') setAuthorRightSidebarCollapsed(false) }}>{pane === 'outline' ? 'Outline' : pane === 'editor' ? 'Editor' : 'Context'}</button>)}
      </div>}
      <datalist id="object-ref-suggestions">
        {objectRefSuggestions.map(name => <option key={name} value={name} aria-label={name} />)}
      </datalist>
      {projectId && (missingProjectSecrets.length > 0 || replayBlockedByUnknownSecretStatus) && (
        <div className="script-secret-banner" role="status">
          <div>
            <strong>
              {replayBlockedByUnknownSecretStatus
                ? replaySecretStatusState === 'unavailable' ? 'Project secret status is unavailable' : 'Checking project secret configuration'
                : missingSecretBannerTitle}
            </strong>
            <span>
              {replayBlockedByUnknownSecretStatus
                ? 'The script is safely saved with references, but replay remains blocked until credential status can be verified.'
                : missingSecretBannerText}
            </span>
          </div>
          <div className="settings-inline-actions">
            <button className="btn btn-secondary btn-sm" type="button" data-save-configure-secrets disabled={saving || secretBindingsOpen} onClick={openProjectSecrets}>{scriptId ? 'Configure secrets' : 'Save & configure secrets'}</button>
            {replaySecretStatusState === 'unavailable' && (
              <button className="btn btn-secondary btn-sm" type="button" onClick={() => setProjectSecretProbeRetryGeneration(generation => generation + 1)}>
                Retry credential check
              </button>
            )}
          </div>
        </div>
      )}
      {scriptId && authoringRevisionState === 'blocked' && <ScriptRevisionConflict
        reason={authoringRevisionReason} current={reviewedAuthoringBaseline}
        draft={currentDraftScript} loading={authoringReviewLoading}
        onLoad={() => { void loadCurrentAuthoringBaseline() }}
        onReload={() => adoptReviewedAuthoringBaseline(false)} onReapply={() => adoptReviewedAuthoringBaseline(true)}
      />}
      {sharedAssetsDialog && projectId && <LazyLoadBoundary dialog title="The shared assets dialog could not be loaded." onDismiss={() => setSharedAssetsDialog(null)}><Suspense fallback={null}><SharedAssetsDialog projectId={projectId} section={sharedAssetsDialog.section} resourceId={sharedAssetsDialog.resourceId} onClose={() => {
        setSharedAssetsDialog(null)
        // Back in the editor: what it shows of them, as they are now.
        if (sharedAssetsDialog.section === 'saved-blocks') void reloadAuthoringComponents()
        else if (sharedAssetsDialog.section === 'test-data') setDataPoolRefreshKey(nextLinkedDataPoolRefresh())
      }} /></Suspense></LazyLoadBoundary>}
      {dataPoolLinking.dialog && <LinkDataPoolDialogMount {...dataPoolLinking.dialog} />}
      {dataPoolLinking.liveDialog && <LinkLiveTableDialogMount {...dataPoolLinking.liveDialog} />}
      {dataPoolLinking.moveDialog && <LazyLoadBoundary dialog title="The move dataset dialog could not be loaded." onDismiss={dataPoolLinking.moveDialog.onClose}><Suspense fallback={null}><MoveDatasetToPoolDialog {...dataPoolLinking.moveDialog} /></Suspense></LazyLoadBoundary>}
      {secretBindingsOpen && scriptId && projectId && (
        <ScriptSecretBindingsDialog
          scriptId={scriptId}
          script={currentDraftScript}
          projectId={projectId}
          authoringBaseline={authoringBaseline}
          applicationId={authoringBaseline?.projection.library_placement.application_id || undefined}
          rebindDisabled={authoringRevisionState !== 'ready'}
          scriptName={currentDraftScript.name || 'Script'}
          onClose={() => setSecretBindingsOpen(false)}
          onConfigured={async () => {
            setSecretCatalogGeneration(generation => generation + 1)
            await refreshScriptSecretStatus()
            setProjectSecretProbeRetryGeneration(generation => generation + 1)
          }}
          onRebound={(rebound, changedLocations, outcome) => {
            setSecretCatalogGeneration(generation => generation + 1)
            commitJsonDraft(rebound)
            if (outcome?.createdSecretName) {
              pendingCreatedSecretNamesRef.current = Array.from(new Set([
                ...pendingCreatedSecretNamesRef.current,
                outcome.createdSecretName,
              ]))
            }
            setSecretBindingsOpen(false)
            setSuccess(`Updated ${changedLocations.length} secret reference location${changedLocations.length === 1 ? '' : 's'} in the draft. Save the script to make the rebind authoritative.`)
          }}
        />
      )}
      {(importReviewController.showImportedParameterMappingsDialog || importReviewController.showMetadataJsonDialog) && (
        <LazyLoadBoundary
          dialog
          title="The import review dialog could not be loaded."
          onDismiss={() => {
            importReviewController.setShowImportedParameterMappingsDialog(false)
            importReviewController.setShowMetadataJsonDialog(false)
          }}
        >
          <Suspense fallback={null}>
            <ScriptImportReviewDialogs
              controller={importReviewController}
              onOpenMappedDataSource={openImportedDataSourceReview}
            />
          </Suspense>
        </LazyLoadBoundary>
      )}
      {concurrencyDialogOpen && (
        <LazyLoadBoundary
          dialog
          title="The multi-VUser debug run dialog could not be loaded."
          onDismiss={() => { setConcurrencyDialogOpen(false); setConcurrencyDialogInitialConfig(null) }}
        >
          <Suspense fallback={null}>
            <DebugConcurrencyRunDialog
              scriptName={script.name || 'script'}
              protocol={script.protocol || 'http'}
              initialConfig={concurrencyDialogInitialConfig}
              onClose={() => { setConcurrencyDialogOpen(false); setConcurrencyDialogInitialConfig(null) }}
              onPreflight={handlePreflightConcurrency}
              onStart={handleStartConcurrency}
            />
          </Suspense>
        </LazyLoadBoundary>
      )}
      {serverParameterization && (
        <DialogLayer><div className="editor-dialog-backdrop" {...dialogBackdropProps(closeServerParameterizationDialog)}>
          <div
            ref={serverParameterizationDialogRef}
            className="editor-dialog server-parameterization-dialog"
            role="dialog"
            aria-modal="true"
            aria-label="Server parameterization scan"
          >
            <div className="editor-dialog-header">
              <div>
                <h2 className="panel-title">Server parameterization scan</h2>
                <p className="editor-dialog-subtitle">
                  {serverParameterization.note || 'Review and apply the detected data parameters and secrets.'}
                </p>
              </div>
              <button type="button" className="btn btn-sm btn-ghost" onClick={closeServerParameterizationDialog}>Close</button>
            </div>
            <div className="editor-dialog-body">
              <LazyLoadBoundary title="The parameterization review panel could not be loaded.">
              <Suspense fallback={<LoadingState what="parameterization review" />}>
              <ParameterizationReview
                parameterization={serverParameterization}
                script={script}
                disabled={saving || validating || replaying || nativeReplayBusy || jsonDirty || Boolean(jsonParseMessage)}
                onApplied={(applied, diffs) => {
                  if (structuralEditBlocked()) return
                  replaceScriptWithHistory(applied)
                  recordAssistantChange('Applied server parameterization', `${diffs.length} change${diffs.length === 1 ? '' : 's'}`)
                  setServerParameterization(null)
                  setSuccess(`Applied server parameterization (${diffs.length} change${diffs.length === 1 ? '' : 's'}).`)
                  setError('')
                }}
              />
              </Suspense>
              </LazyLoadBoundary>
            </div>
          </div>
        </div></DialogLayer>
      )}
      {showSaveBlockModal && (
        <DialogLayer><div className="editor-dialog-backdrop" {...dialogBackdropProps(closeSaveBlockDialog)}>
          <div
            ref={saveBlockDialogRef}
            className="editor-dialog save-block-dialog"
            role="dialog"
            aria-modal="true"
            aria-label="Save selected actions as a reusable block"
          >
            <div className="editor-dialog-header">
              <div>
                <h2 className="panel-title">Save as Reusable Block</h2>
                <p className="editor-dialog-subtitle">
                  {blockScopesToSave.length} action{blockScopesToSave.length === 1 ? '' : 's'} will be saved to this project's block library.
                </p>
              </div>
              <button type="button" className="btn btn-sm btn-ghost" disabled={savingBlock} onClick={closeSaveBlockDialog}>Close</button>
            </div>
            <div className="editor-dialog-body save-block-dialog-body">
              <label className="save-block-field">
                <span>Block name</span>
                <input
                  type="text"
                  value={saveBlockName}
                  placeholder="e.g. Login transaction"
                  onChange={event => setSaveBlockName(event.target.value)}
                />
              </label>
              <label className="save-block-field">
                <span>Kind</span>
                <select value={saveBlockKind} onChange={event => setSaveBlockKind(event.target.value)}>
                  {AUTHORING_COMPONENT_GROUPS.map(group => (
                    <option key={group.kind} value={group.kind}>{group.label}</option>
                  ))}
                </select>
              </label>
              {!projectId && (
                <p className="save-block-warning">This script isn't associated with a project, so the block can't be saved.</p>
              )}
              <div className="save-block-actions">
                <button type="button" className="btn btn-sm btn-ghost" disabled={savingBlock} onClick={closeSaveBlockDialog}>Cancel</button>
                <button type="button" className="btn btn-sm btn-primary" disabled={savingBlock || !saveBlockName.trim() || !projectId} onClick={saveSelectedAsBlock}>
                  {savingBlock ? 'Saving…' : 'Save block'}
                </button>
              </div>
            </div>
          </div>
        </div></DialogLayer>
      )}
      {parameterizeChoice && (
        <LazyLoadBoundary dialog title="The parameterize choice dialog could not be loaded." onDismiss={() => setParameterizeChoice(null)}>
        <Suspense fallback={null}>
        <ParameterizeDialog
          draft={parameterizeChoice}
          onClose={() => setParameterizeChoice(null)}
          onChooseFile={chooseParameterizeFile}
          onConfirmBuiltin={confirmBuiltinParameterize}
        />
        </Suspense>
        </LazyLoadBoundary>
      )}
      {existingParameterChoice && (
        <LazyLoadBoundary dialog title="The existing parameter dialog could not be loaded." onDismiss={() => setExistingParameterChoice(null)}>
        <Suspense fallback={null}>
        <ExistingParameterDialog
          draft={existingParameterChoice}
          onClose={() => setExistingParameterChoice(null)}
          onSelect={parameterName => applyExistingParameterChoice(parameterName)}
          parameters={currentDraftScript.parameters || []}
        />
        </Suspense>
        </LazyLoadBoundary>
      )}
      {jsonOccurrenceReview && (
        <LazyLoadBoundary dialog title="The occurrence review dialog could not be loaded." onDismiss={() => setJsonOccurrenceReview(null)}>
        <Suspense fallback={null}>
        <JsonOccurrenceReviewDialog
          onClose={() => setJsonOccurrenceReview(null)}
          onCreateNew={createParameterFromOccurrenceReview}
          onUseExisting={applyExistingParameterChoice}
          parameters={currentDraftScript.parameters || []}
          review={jsonOccurrenceReview}
        />
        </Suspense>
        </LazyLoadBoundary>
      )}
      {!hasTopbarContributionProvider && (
        <div className="editor-header script-editor-local-action-proxy" hidden>
          <div className="editor-title-row">
            <div className="editor-actions">
              <button
                type="button"
                className="topbar-meta-chip issue-pill-button"
                aria-label={`${problemCount} issue${problemCount === 1 ? '' : 's'}. View script issue ${problemCount === 1 ? 'detail' : 'details'}`}
                onClick={() => setShowAuthorProblems(true)}
              >
                {problemCount} issue{problemCount === 1 ? '' : 's'}
              </button>
              <TooltipButton className="btn btn-primary" onClick={handleSave} disabled={saveScriptDisabled} title={saveScriptTitle}>
                {saving ? 'Saving…' : 'Save Script'}
              </TooltipButton>
              {onClose && <button className="btn btn-ghost" onClick={handleCloseEditor}>Close</button>}
            </div>
          </div>
          <div className="script-ide-command-bar" aria-label="Script IDE command bar">
            <div className="script-ide-tabs" role="group" aria-label="Script workspace">
              <button type="button" aria-pressed={workspaceTab === 'author'} className={workspaceTab === 'author' ? 'active' : ''} onClick={() => activateWorkspaceTab('author')}>
                Author
              </button>
              <button
                type="button"
                aria-pressed={workspaceTab === 'debug'}
                className={workspaceTab === 'debug' ? 'active' : ''}
                data-debug-status={debugWorkspaceStatusLabel || undefined}
                onClick={() => activateWorkspaceTab('debug')}
              >
                Debug
              </button>
            </div>
            <div className="script-ide-quick-actions" role="group" aria-label="Quick actions">
              <TooltipButton type="button" className={`debugger-icon-btn${replayGateButton.intent === 'resolve' ? ' danger' : ''}`} title={replayGateButton.title} aria-label={replayGateButton.ariaLabel} onClick={() => void handleReplay()} disabled={replaying || nativeReplayBusy || replayGateButton.disabled}>
                <span className="debugger-icon" aria-hidden="true">{replayGateButton.intent === 'resolve' ? '⊘' : <>&#9654;</>}</span>
                <span>{replaying || nativeReplayBusy ? ((replayStartPending && !browserReplaySession) || nativeReplayStarting ? 'Starting…' : 'Running…') : replayGateButton.label}</span>
              </TooltipButton>
              {workspaceTab === 'debug' && (
                <>
                  {/* Pause and Step Over wait for an admitted session; Stop is always there. */}
                  {!(replaying && !browserReplaySession) && <TooltipButton type="button" className="debugger-icon-btn" title={multiVUserDisabledTitle || (isReplayPaused ? 'Continue' : 'Pause')} onClick={handlePauseResumeReplay} disabled={Boolean(multiVUserDisabledTitle) || !activeReplaySessionId || !replaying || !browserReplaySession || browserReplaySession.status === 'completed' || browserReplaySession.status === 'failed' || browserReplaySession.status === 'stopped'}>
                    <span className="debugger-icon" aria-hidden="true">{isReplayPaused ? '▶' : '⏸'}</span>
                    <span>{isReplayPaused ? 'Continue' : 'Pause'}</span>
                  </TooltipButton>}
                  <TooltipButton type="button" className="debugger-icon-btn" title={multiVUserDisabledTitle || (!replaying && stepStartBlockedTitle ? stepStartBlockedTitle : 'Step to next action')} onClick={() => void handleStepReplay('into')} disabled={stepReplayDisabled || Boolean(multiVUserDisabledTitle)}>
                    <span className="debugger-icon" aria-hidden="true">&#10551;</span>
                    <span>{replayReport?.completed_at ? 'Restart in step mode' : 'Step'}</span>
                  </TooltipButton>
                  {!(replaying && !browserReplaySession) && <TooltipButton type="button" className="debugger-icon-btn" title={multiVUserDisabledTitle || (!replaying && stepStartBlockedTitle ? stepStartBlockedTitle : 'Step over the current block (run the rest of it, pause after)')} onClick={() => void handleStepReplay('over')} disabled={stepReplayDisabled || Boolean(multiVUserDisabledTitle)}>
                    <span className="debugger-icon" aria-hidden="true">&#10550;</span>
                    <span>{replayReport?.completed_at ? 'Restart in step mode (over)' : 'Step Over'}</span>
                  </TooltipButton>}
                  <TooltipButton type="button" className="debugger-icon-btn" title={multiVUserDisabledTitle || (!replaying && stepStartBlockedTitle ? stepStartBlockedTitle : 'Run to the end of the enclosing loop')} onClick={() => void handleStepReplay('loop_end')} disabled={stepReplayDisabled || Boolean(multiVUserDisabledTitle)}>
                    <span className="debugger-icon" aria-hidden="true">&#8635;</span>
                    <span>Finish loop</span>
                  </TooltipButton>
                  <TooltipButton type="button" className="debugger-icon-btn" title="Stop debugger" onClick={handleStopReplay} disabled={!canStopActiveReplay}>
                    <span className="debugger-icon" aria-hidden="true">&#9209;</span>
                    <span>Stop</span>
                  </TooltipButton>
                  <TooltipButton type="button" className="debugger-icon-btn" title={multiVUserDisabledTitle || 'Toggle breakpoint on selected action'} onClick={toggleSelectedBreakpoint} disabled={debugActionRows.length === 0 || Boolean(multiVUserDisabledTitle)}>
                    <span className="debugger-icon" aria-hidden="true">●</span>
                    <span>Breakpoint</span>
                  </TooltipButton>
                  <TooltipButton
                    type="button"
                    className={`debugger-icon-btn ${effectiveActiveCenterTabId === 'runtime-settings' ? 'active' : ''}`}
                    title="Session overrides"
                    aria-pressed={effectiveActiveCenterTabId === 'runtime-settings'}
                    onClick={() => {
                      activateWorkspaceTab('debug')
                      setDebuggerTab(prev => (prev === 'help' || prev === 'agent' || prev === 'run-config' ? prev : 'variables'))
                      setDebuggerSettingsOpen(false)
                      setDebuggerReadinessOpen(false)
                      openCenterTab('runtime-settings')
                      setDebugNarrowPane('editor')
                    }}
                  >
                    <span className="debugger-icon" aria-hidden="true">&#9881;</span>
                    <span>Settings</span>
                  </TooltipButton>
                  {(() => {
                    const debugPanelVisible = narrowDebugContainer ? (!debugDetailCollapsed && debugNarrowPane === 'inspector') : !debugDetailCollapsed
                    return (
                      <TooltipButton
                        type="button"
                        className={`debugger-icon-btn ${debugPanelVisible ? 'active' : ''}`}
                        title={debugPanelVisible ? 'Hide detail panel' : 'Show detail panel (request/response + variables)'}
                        aria-pressed={debugPanelVisible}
                        onClick={() => {
                          if (debugPanelVisible) {
                            setDebugDetailCollapsed(true)
                            setDebugNarrowPane('editor')
                          } else {
                            setDebugDetailCollapsed(false)
                            setDebugNarrowPane('inspector')
                          }
                        }}
                      >
                        <span className="debugger-icon" aria-hidden="true">▣</span>
                        <span>Panel</span>
                      </TooltipButton>
                    )
                  })()}
                  {effectiveReplayReport && (
                    <TooltipButton type="button" className="debugger-icon-btn" title="Download Debug JSON" onClick={handleDownloadBrowserReplayExport}>
                      <span className="debugger-icon" aria-hidden="true">&#8675;</span>
                      <span>Export</span>
                    </TooltipButton>
                  )}
                </>
              )}
            </div>
            {workspaceTab === 'debug' && (
              <TooltipButton
                type="button"
                className="debugger-icon-btn"
                title={multiVUserDisabledTitle || (!replaying && runStartBlockedReason ? runStartBlockedReason : !debugRunToTarget ? 'Select an action to run to' : 'Runs prerequisites; during a paused run, stops at the next matching execution')}
                disabled={Boolean(multiVUserDisabledTitle) || !debugRunToTarget || (replaying ? !isReplayPaused : Boolean(runStartBlockedReason))}
                onClick={() => { if (debugRunToTarget) void handleRunTo(debugRunToTarget) }}
              >
                <span>Run to selected action</span>
              </TooltipButton>
            )}
          </div>
        </div>
      )}
      {workspaceTab === 'author' && (authorRightSidebarCollapsed || !['signals', 'browser-replay'].includes(authorRightSidebarContext.kind)) && (
        <div className="script-readiness-proxy" hidden>
          {renderReadyToRunCard({ showChecklist: true })}
        </div>
      )}
      {(error || visibleWarnings.length > 0 || success || replayStartNotice) && (
        <div className="editor-feedback-strip">
          {replayStartNotice && <div className="editor-toast blocked" role="status">
            <div className="editor-toast-body">
              <span>{replayStartNotice.text}</span>
              {replayStartNotice.kind === 'blocked' && <button type="button" className="btn btn-sm btn-secondary" onClick={goToReplayBlocker}>Resolve</button>}
              {replayStartNotice.kind === 'save-first' && <button type="button" className="btn btn-sm btn-secondary" disabled={saving || Boolean(replaySaveUnavailableReason)} title={replaySaveUnavailableReason} onClick={() => { void saveAndReplay() }}>Save and debug</button>}
            </div>
          </div>}
          {error && <div className="editor-toast error" role="alert">
            <div className="editor-toast-body">
              <span>{error}</span>
              {createNeedsNewIntent && !scriptId && (
                <button type="button" className="btn btn-sm btn-secondary" disabled={saving} onClick={() => {
                  // An explicit new intent: forget the old key, then create.
                  forgetAuthoringCreateIntent(createIntentRef.current.intent)
                  createIntentRef.current.intent = null
                  createIntentRef.current.fresh = true
                  setRefusedIntent(null)
                  void handleSave()
                }}>Save as new</button>
              )}
            </div>
            <button type="button" className="editor-toast-close" aria-label="Close message" title="Close message" onClick={() => setError('')}><svg viewBox="0 0 12 12" width="12" height="12" aria-hidden="true" focusable="false"><path d="M2.5 2.5l7 7m0-7l-7 7" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" /></svg></button>
          </div>}
          {visibleWarnings.length > 0 && (
            <div className="editor-toast warning" role="status">
              {visibleWarnings.map(({ warning, index }) => (
                <div key={`${warning}-${index}`} className="editor-toast-line">
                  <span>{warning}</span>
                  <button
                    type="button"
                    className="editor-toast-close"
                    aria-label="Close message"
                    title="Close message"
                    onClick={() => setDismissedWarningIndexes(prev => prev.includes(index) ? prev : [...prev, index])}
                  ><svg viewBox="0 0 12 12" width="12" height="12" aria-hidden="true" focusable="false"><path d="M2.5 2.5l7 7m0-7l-7 7" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" /></svg></button>
                </div>
              ))}
            </div>
          )}
          {success && <div className="editor-toast success" role="status"><span className="editor-toast-body">{success}</span><button type="button" className="editor-toast-close" aria-label="Close message" title="Close message" onClick={() => setSuccess('')}><svg viewBox="0 0 12 12" width="12" height="12" aria-hidden="true" focusable="false"><path d="M2.5 2.5l7 7m0-7l-7 7" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" /></svg></button></div>}
        </div>
      )}

      <div className={`editor-body workspace-${workspaceTab}`}>
          {workspaceTab === 'debug' && (() => {
            const debuggerReadinessStatus = ((): { tone: 'ok' | 'warn' | 'bad'; summary: string } => {
              if (!currentDraftScript.name || (currentDraftScript.actions || []).length === 0 || jsonParseMessage) {
                return { tone: 'bad', summary: jsonParseMessage ? 'Fix the Script JSON before debugging.' : replayPreflightStatusLabel(replayPreflight) }
              }
              if (replaySecretStatusState === 'checking') {
                return { tone: 'warn', summary: 'Checking credentials' }
              }
              if (replaySecretStatusState === 'unavailable') {
                return { tone: 'warn', summary: 'Credential status unavailable' }
              }
              if (replayGate.kind === 'blocked') {
                return { tone: 'bad', summary: `${replayGate.blockers.length} replay ${replayGate.blockers.length === 1 ? 'blocker' : 'blockers'}` }
              }
              if (!replayPreflight.valid) {
                return { tone: 'bad', summary: replayPreflightStatusLabel(replayPreflight) }
              }
              if (validationResultIsCurrent && validationSidebarResult?.tone === 'error') {
                return validationNeedsImportReview
                  ? { tone: 'warn', summary: 'Needs import review before promotion' }
                  : { tone: 'bad', summary: 'Validation needs changes' }
              }
              if (validationResultIsCurrent && validationSidebarResult?.tone === 'warning') {
                return { tone: 'warn', summary: validationSidebarResult.message }
              }
              if (unboundValidationIsCurrent && validationSidebarResult?.tone === 'error') {
                return { tone: 'bad', summary: validationSidebarResult.message }
              }
              if (unboundValidationIsCurrent && validationSidebarResult?.tone === 'warning') {
                return { tone: 'warn', summary: validationSidebarResult.message }
              }
              if (validatedBinding !== null && !validationResultIsCurrent && validationContextChangeLabel) {
                return { tone: 'warn', summary: `Readiness results no longer apply: ${validationContextChangeLabel} changed since the check. Recheck readiness.` }
              }
              if (replayGate.kind === 'save-first') {
                return { tone: 'warn', summary: 'Save changes before replay' }
              }
              if (problemCount > 0) {
                return { tone: 'warn', summary: `${replayPreflightStatusLabel(replayPreflight)} · ${problemCount} script ${problemCount === 1 ? 'issue' : 'issues'}` }
              }
              return { tone: 'ok', summary: replayPreflightStatusLabel(replayPreflight) }
            })()
            return (
          <LazyLoadBoundary title="Script debugger could not be loaded.">
            <Suspense fallback={<LoadingState what="script debugger" />}>
              <ScriptReplayDebuggerView
            sessionControls={hasTopbarContributionProvider ? debugSessionControls : undefined}
            readinessPopover={renderReadyToRunCard({ showChecklist: true })}
            readinessTone={debuggerReadinessStatus.tone}
            readinessSummary={debuggerReadinessStatus.summary}
            onCloseEditor={onClose ? handleCloseEditor : undefined}
            onOpenHistory={() => setShowHistory(true)}
            hideFrameActions={hasTopbarContributionProvider}
            dockExpandNonce={debugDockExpandNonce}
            actionProblemRows={actionProblemRows}
            addExtractorDefinition={addExtractorDefinition}
            activeWorkspace={effectiveActiveCenterTabId}
            replaceExtractorDefinition={replaceEventExtractor}
            responseActions={responseActions}
            applyReplaySuggestedLocator={applyReplaySuggestedLocator}
            breakpointSummary={breakpointSummary}
            browserReplaySession={effectiveBrowserReplaySession}
            clearDebugBreakpoints={clearDebugBreakpoints}
            controller={replayDebuggerController}
            copiedReplaySnapshotSection={copiedReplaySnapshotSection}
            debugActionRows={debugActionRows}
            debugOutline={outlineModel}
            outlineSelection={selectedOutlineParameterName ? null : authorCodeFocus}
            outlineResetKey={scriptId || 'draft'}
            outlineHasIssue={row => (actionIssueBuckets[row.phase]?.[row.actionIndex] || []).length > 0}
            outlineShowMarkers={outlineShowMarkers}
            onOutlineShowMarkersChange={changeOutlineShowMarkers}
            debugBreakpointKeys={debugBreakpointKeys}
            outlineBreakpointKeys={outlineBreakpointKeys}
            debugDetailHost={!isBrowserScript && effectiveActiveCenterTabId === ACTION_LIST_TAB_ID ? centerTabPanelElements[ACTION_LIST_TAB_ID] : null}
            debuggerWorkbench={renderCenterWorkbench('debugger-code-center', 'Debugger center workbench', 'debug')}
            error={error}
            expandedReplayBrowserArtifacts={expandedReplayBrowserArtifacts}
            expandedReplayEvent={expandedReplayEvent}
            exportGeneratedTextFile={exportGeneratedTextFile}
            handleCopyReplaySnapshotSection={handleCopyReplaySnapshotSection}
            handleValidateScript={handleValidateScript}
            isBrowserScript={isBrowserScript}
            jsonParseMessage={jsonParseMessage}
            canEditAction={canEditReplayAction}
            onEditAction={editReplayAction}
            canRevealInScript={canRevealReplayAction}
            onRevealInScript={revealReplayAction}
            onEditReplayAction={editReplayAction}
            http3UpgradeScopes={http3UpgradeScopes}
            onSwitchToHTTP3Upgrade={switchReplayEventToHTTP3Upgrade}
            onActivateDebug={() => activateWorkspaceTab('debug')}
            onOpenRequestResponse={() => { if (!isBrowserScript) { openCenterTab(ACTION_LIST_TAB_ID); setDebugNarrowPane('editor') } }}
            onOpenRuntimeSettings={() => { openCenterTab('runtime-settings'); setDebugNarrowPane('editor') }}
            onCompareWithRecording={recordingDiff ? openRecordingDiff : undefined}
            onSelectProblemAction={row => {
              activateWorkspaceTab('author')
              openCenterTab(ACTION_LIST_TAB_ID)
              selectAuthorPhaseAction(row)
            }}
            additionalIssues={railAdditionalIssues}
            replayBlockers={debugReplayBlockers}
            onSelectAdditionalIssue={issue => {
              if (!issue.onSelect) return
              activateWorkspaceTab('author')
              issue.onSelect()
            }}
            problemCount={problemCount}
            projectId={projectId}
            replayStartPending={replayStartPending || nativeReplayStarting}
            replayActivity={replayActivity}
            replayFailingEvent={replayFailingEvent}
            replayFailingEventIndex={replayFailingEventIndex}
            replaying={replaying || nativeReplayBusy}
            replayLatestActivity={replayLatestActivity}
            replayOptions={replayOptions}
            replayReport={effectiveReplayReport}
            replayEditableActionsKey={effectiveReplayEditableActionsKey}
            currentEditableActionsKey={currentEditableActionsKey}
            runHistory={activeSavedRun ? debugRunHistory : debugRunHistory.filter(r => r.id !== currentRunRef.current?.id)}
            runRecord={
              activeSavedRun
                ? activeSavedRun.record
                : currentRunRef.current
                  ? (debugRunHistory.find(r => r.id === currentRunRef.current?.id) || currentRunRef.current)
                  : null
            }
            savedRuns={savedDebugRuns}
            canEditSavedRuns={canEditSavedDebugRuns}
            savedRunDiffRecords={savedRunDiffRecords}
            loadingSavedRunDiffId={loadingSavedRunDiffId}
            savedRunDiffError={savedRunDiffError}
            onLoadSavedRunForDiff={handleLoadSavedRunForDiff}
            seedVariables={effectiveSeedVariables}
            followExecution={followExecution}
            onFollowExecution={changeFollowExecution}
            onUpdateBreakpoints={pushDebugBreakpoints}
            concurrencyProgress={activeSavedRun ? null : concurrencyProgress}
            onStopReplay={() => { void handleStopReplay() }}
            replayVariableDiffs={replayVariableDiffs}
            replayVariableInspector={replayVariableInspector}
            runtimeVariablesUnavailable={effectiveRuntimeUnavailable}
            currentRuntimeSnapshot={currentRuntimeSnapshot}
            currentRuntimeReason={runtimeAdmission.reason}
            canInspectRuntimeFrame={canInspectRuntimeFrame}
            onInspectRuntimeFrame={inspectRuntimeFrame}
            runtimeInspectionMode={runtimeInspectionMode}
            onRuntimeInspectionMode={setRuntimeInspectionMode}
            replayVariableTimeline={replayVariableTimeline}
            saving={saving}
            script={script}
            scriptId={scriptId}
            scriptLevelIssues={scriptLevelIssues}
            selectedOutlineParameterName={selectedOutlineParameterName}
            onEditParameterDefinition={name => { activateWorkspaceTab('author'); const index = (script.parameters || []).findIndex(parameter => parameter.name === name); if (index >= 0) selectParameterData(index); openEditorSection('parameter-data') }}
            selectOutlineParameter={selectOutlineParameter}
            onSelectDebugParameter={selectDebugParameter}
            parameterReferenceCounts={parameterReferenceCounts}
            onSelectDebugItem={(item, hasEvidence) => {
              setSelectedOutlineParameterName(null)
              changeFollowExecution(false)
              if (item.kind === 'leaf' || (item.kind === 'container' && item.depth > 0)) selectAuthorNestedItem(item)
              else selectAuthorPhaseAction(item.row)
              setShowFullScriptJson(true)
              if (!hasEvidence) { setExpandedReplayEvent(null); openCenterTab(SCRIPT_JSON_TAB_ID) }
              else if (isBrowserScript) openCenterTab(BROWSER_REPLAY_TAB_ID)
            }}
            setBreakOnFailure={setBreakOnFailure}
            setExpandedReplayEvent={update => { changeFollowExecution(false); setExpandedReplayEvent(update) }}
            setReplayOptions={setReplayOptions}
            setReplayScreenshotSelection={setReplayScreenshotSelection}
            setSequenceChildBreakpoints={setSequenceChildBreakpoints}
            toggleDebugBreakpoint={toggleDebugBreakpoint}
            toggleReplayBrowserArtifact={toggleReplayBrowserArtifact}
            toggleStepPathBreakpoint={toggleStepPathBreakpoint}
            validating={validating}
            warnings={warnings}
            scriptHasUnsavedEdits={!scriptId || storedSessionSendsScriptBody({ unsavedEdits: scriptEditorDirty, baselineRevision: authoringBaseline?.projection.content_revision })}
            onPromoteSessionOverrides={update => {
              if (structuralEditBlocked()) return
              setScript(prev => ({ ...prev, config: update(prev.config) }))
            }}
            promoteSessionOverridesBlockedReason={jsonDirty || jsonParseMessage ? 'Apply or reset your Source changes first, then promote the session overrides.' : undefined}
            onSelectDebugHelpOption={setFocusedDebugOption}
            companionHelpContent={
              <LazyLoadBoundary title="Help companion could not be loaded.">
                <Suspense fallback={<LoadingState what="contextual help" />}>
                  {effectiveActiveCenterTabId === 'runtime-settings' ? (
                    <DebugRuntimeConfigHelpPanel
                      key={companionResetKey}
                      script={script}
                      replayOptions={replayOptions}
                      selectedFieldPath={runtimeCompanion.debugSelectedFieldPath}
                      activeGroupId={runtimeCompanion.debugActiveGroupId}
                      activeSection={activeRuntimeSettingsSection}
                      activeHTTPTransportTab={activeHTTPTransportTab}
                      onClearSelection={runtimeCompanion.clearDebugSelectedField}
                      onSelectField={runtimeCompanion.setDebugSelectedFieldPath}
                      onAskAgent={askDebugAgent}
                      parityEntries={importSummary.runtimeSettingsParity}
                      paritySummary={runtimeSettingParitySummary}
                      multiVUser={isConcurrencySession(effectiveBrowserReplaySession, activeSavedRun ? undefined : currentRunRef.current?.concurrency)}
                    />
                  ) : (
                    <ScriptContextualHelpPanel
                      {...commonContextualHelpProps}
                      surface={
                        authorHelpSurface === 'action-list'
                          ? 'debug-replay'
                          : authorHelpSurface
                      }
                      debugActiveSubTab={effectiveActiveCenterTabId}
                      concurrencySummary={Boolean(effectiveBrowserReplaySession?.concurrency?.summary)}
                      replayEvent={selectedReplayEvent}
                      selectedAction={selectedDebugRow?.action ?? activeInspectorScope?.action ?? null}
                      selectedActionPath={selectedDebugRow ? `${selectedDebugRow.phase}[${selectedDebugRow.actionIndex}]` : (activeInspectorScope?.path ?? null)}
                      selectedActionIsSubAction={selectedReplayEvent ? Boolean(selectedReplayEvent.step_path?.length) : Boolean(activeInspectorScope?.subAction)}
                      onClearFieldSelection={
                        effectiveActiveCenterTabId === 'parameter-data'
                          ? () => setFocusedDataField(null)
                          : effectiveActiveCenterTabId === SCRIPT_JSON_TAB_ID
                            ? () => setDslCursorContext(null)
                            : effectiveActiveCenterTabId === 'imported-metadata'
                              ? () => setSelectedSourceMapping(null)
                              : undefined
                      }
                      focusedDebugOption={focusedDebugOption}
                      onClearDebugOption={() => setFocusedDebugOption(null)}
                      onAskAgent={askDebugAgent}
                    />
                  )}
                </Suspense>
              </LazyLoadBoundary>
            }
            companionAgentContent={
              <LazyLoadBoundary title="AI agent companion could not be loaded.">
                <Suspense fallback={<LoadingState what="AI agent" />}>
                  <RuntimeSettingsAgentPanel
                    {...commonCompanionAgentProps}
                    active={debuggerTab === 'agent'}
                    workspaceMode="debug"
                    replaying={replaying || nativeReplayBusy}
                    sessionOverrides={replayOptions.runtimeOverrides}
                    multiVUserSessionOverrides={debugAgentAllowsPacingOverrides}
                    onApplySessionOverride={(overridePath, value) => setReplayOptions(prev => ({
                      ...prev,
                      runtimeOverrides: value === undefined
                        ? resetSessionOverride(prev.runtimeOverrides, overridePath)
                        : setSessionOverride(
                            prev.runtimeOverrides,
                            overridePath,
                            value,
                            debugAgentAllowsPacingOverrides,
                          ),
                    }))}
                    activeGroupId={effectiveActiveCenterTabId === 'runtime-settings' ? debugResolvedGroupId : undefined}
                    activeGroupLabel={effectiveActiveCenterTabId === 'runtime-settings' ? debugResolvedGroupLabel : undefined}
                    activeSection={effectiveActiveCenterTabId === 'runtime-settings' ? activeRuntimeSettingsSection : undefined}
                    selectedFieldPath={debugSelectedFieldPathForAgent}
                    focusSummaryLabel={debugAgentFocusLabel}
                    pageContext={debugAgentPageContext}
                  />
                </Suspense>
              </LazyLoadBoundary>
            }
          />
            </Suspense>
          </LazyLoadBoundary>
            )
          })()}

          {isPortalTabMounted(SCRIPT_JSON_TAB_ID) && getPortalHost(SCRIPT_JSON_TAB_ID) && createPortal(
            <RetainedPortalContent
              key={portalScopeVersion}
              active={effectiveActiveCenterTabId === SCRIPT_JSON_TAB_ID}
              render={() => {
                const activeDslPaneValue = effectiveActiveCenterTabId === SCRIPT_JSON_TAB_ID && !jsonDirty
                  ? formattedScriptJson
                  : jsonText
                return (
                <>
                  {workspaceTab === 'debug' && <DebugReadOnlyBanner onEditInAuthor={() => editInAuthor(SCRIPT_JSON_TAB_ID)} />}
                  <LazyLoadBoundary title="The DSL source editor could not be loaded.">
                  <Suspense fallback={<LoadingState what="DSL editor" />}>
                  <ScriptJsonDocument
                    fullScriptOnly={workspaceTab === 'debug'}
                    inactive={effectiveActiveCenterTabId !== SCRIPT_JSON_TAB_ID}
                    readOnly={workspaceTab === 'debug'}
                    scope={selectedAuthorJsonScope}
                    selectedJsonText={selectedAuthorJsonText}
                    showSelectedActionJson={showSelectedActionJson}
                    showFullScriptJson={workspaceTab === 'debug' || showFullScriptJson}
                    selectedJsonUnavailable={selectedJsonUnavailable}
                    onShowFullScriptJson={setShowFullScriptJson}
                    onCopySelected={() => void navigator.clipboard?.writeText(selectedAuthorJsonText)}
                    onDownloadSelected={() => { void (async () => {
                      if (!selectedAuthorJsonScope) return
                      setError('')
                      try {
                        const draft = resolveDraft().script
                        const scope = resolveAuthorJsonScopeByKey(draft, selectedAuthorJsonScope.key)
                        if (!scope) throw new Error('Select an action before downloading it.')
                        await exportGeneratedTextFile(JSON.stringify(scope.action, null, 2), `${sanitizeDownloadName(scope.label, 'selected-action')}.json`)
                      } catch (cause: unknown) {
                        setError(getErrorMessage(cause, 'Failed to download the selected action'))
                      }
                    })() }}
                    sourcePane={{
                      value: activeDslPaneValue,
                      status: jsonStatus,
                      statusMessage: jsonStatusMessage,
                      activePath: scriptCodeStatusPath,
                      activeRange: scriptCodeActiveRange,
                      activeParameterName: selectedOutlineParameterExists ? selectedOutlineParameterName : null,
                      activeCandidateName: autoParameterSidebarActive ? activeAutoParameterCandidate?.varName || activeAutoParameterCandidate?.keyHint || null : null,
                      actionCount: scriptPhaseActionRows.length,
                      candidateMatchRanges: autoParameterCandidateMatchRanges,
                      jumpToLineRequest: jsonLineJumpRequest,
                      parameterMatchRanges: safeParameterMatchRanges,
                      resolvedValues: workspaceTab === 'debug' && hasReplayVariableInspectorData ? replayVariableInspector : null,
                      ariaLabel: 'DSL',
                      title: 'DSL',
                      onApply: handleApplyJsonDraft,
                      onChange: handleCodePaneChange,
                      onCopy: () => void navigator.clipboard?.writeText(activeDslPaneValue),
                      onDownload: () => { void handleDownloadScript() },
                      onFormat: handleFormatJsonDraft,
                      onReset: handleResetJsonDraft,
                      onRequestParameterize: openJsonParameterSelectionMenu,
                    }}
                    assistSource={scriptJsonAssistSource}
                    selectionState={jsonParameterSelection}
                    onOpenParameterEditor={openJsonParameterEditor}
                    onOpenExistingParameter={openJsonExistingParameterChooser}
                    onOpenOccurrenceReview={openJsonParameterOccurrenceReview}
                    cursorContextActive={Boolean(dslCursorContext)}
                    onCursorContextChange={setDslCursorContext}
                    sourceActions={importMetadata && workspaceTab !== 'debug'
                      ? <button type="button" className="btn btn-sm btn-ghost" onClick={() => setShowMetadataJsonDialog(true)}>Imported metadata JSON</button>
                      : undefined}
                  />
                  </Suspense>
                  </LazyLoadBoundary>
                </>
                )
              }}
            />,
            getPortalHost(SCRIPT_JSON_TAB_ID)!,
          )}

          {objectDescriptorReview.rows.length > 0 && isPortalTabMounted('object-descriptors') && getPortalHost('object-descriptors') && createPortal(
            <RetainedPortalContent
              key={portalScopeVersion}
              active={effectiveActiveCenterTabId === 'object-descriptors'}
              render={() => renderStructuredCenterDocument('Object Descriptors', (
                <LazyLoadBoundary title="The object descriptors review could not be loaded.">
                <Suspense fallback={<LoadingState what="object descriptors" />}>
                <ObjectDescriptorReviewDocument
                  controller={importReviewController}
                  onApplyCandidate={applyObjectDescriptorCandidate}
                  onSelectAction={index => { requestInspectorSection('request'); selectAuthorAction(index) }}
                />
                </Suspense>
                </LazyLoadBoundary>
              ))}
            />,
            getPortalHost('object-descriptors')!,
          )}

          {isBrowserScript && isPortalTabMounted('http-conversion') && getPortalHost('http-conversion') && createPortal(
            <RetainedPortalContent
              key={portalScopeVersion}
              active={effectiveActiveCenterTabId === 'http-conversion'}
              render={() => renderStructuredCenterDocument('Browser To HTTP Conversion Review', (
              <section className="center-document config-panel center-document-conversion" style={{ padding: 0 }} aria-label="Browser To HTTP Conversion Review">
                <div className="center-document-header">
                  <div>
                    <h2 className="panel-title">Browser To HTTP Conversion Review</h2>
                    <p>Gate generated HTTP load scripts behind replay, network, correlation, and approval evidence.</p>
                  </div>
                </div>
              <div className="panel-body" style={{ padding: '0 20px 20px' }}>
                <div className="import-metadata-grid">
                  <div className="import-metadata-card">
                    <span>Status</span>
                    <strong>{httpConversionReview.status.replace(/_/g, ' ')}</strong>
                    <small>{httpConversionReview.networkEvidence ? 'Network evidence captured' : 'Network evidence required'}</small>
                  </div>
                  <div className="import-metadata-card">
                    <span>Browser actions</span>
                    <strong>{httpConversionReview.browserActionCount}</strong>
                    <small>Canary flow context</small>
                  </div>
                  <div className="import-metadata-card">
                    <span>Replay Evidence</span>
                    <strong>{httpConversionReview.replayEvidence ? 'Attached' : 'Missing'}</strong>
                    <small>Required before conversion</small>
                  </div>
                  <div className="import-metadata-card">
                    <span>Request Candidates</span>
                    <strong>{httpConversionReview.candidateRequestCount}</strong>
                    <small>Captured replay requests</small>
                  </div>
                </div>
                <div className="import-correlation-section">
                  <h3>Conversion Gate</h3>
                  <p>Keep Web 2.0 browser scripts as canaries until an HTTP draft is generated from captured traffic and passes validation/replay independently.</p>
                  <div className="import-correlation-list">
                    {httpConversionReview.findings.map((finding, index) => (
                      <div key={`http-conversion-${index}`} className="import-correlation-card">
                        <strong>{index === 0 ? 'Flow' : index === 1 ? 'Replay' : index === 2 ? 'Network' : 'Approval'}</strong>
                        <span>{finding}</span>
                      </div>
                    ))}
                  </div>
                </div>
                {httpConversionError && <div className="error-message">{httpConversionError}</div>}
                {httpConversionPreview && (
                  <div className="import-correlation-section">
                    <h3>Generated HTTP Draft Preview</h3>
					<p>
					  {httpConversionPreview.generated_script?.name || 'HTTP draft'}{' '}
					  {httpConversionBlockingFindings.length > 0
						? 'is blocked from promotion until the findings below are resolved.'
						: 'is ready for validation, replay, correlation repair, and approval review.'}
					</p>
                    <div className="import-metadata-grid">
                      <div className="import-metadata-card">
                        <span>Backend Status</span>
                        <strong>{httpConversionPreview.review.status.replace(/_/g, ' ')}</strong>
                        <small>{httpConversionPreview.review.generated_http_actions} HTTP actions generated</small>
                      </div>
                      <div className="import-metadata-card">
                        <span>Captured requests</span>
                        <strong>{httpConversionPreview.review.captured_requests}</strong>
                        <small>{httpConversionPreview.review.skipped_static_assets} static assets skipped</small>
                      </div>
                      <div className="import-metadata-card">
                        <span>Correlation Candidates</span>
                        <strong>{httpConversionPreview.review.correlation_candidates?.length || 0}</strong>
                        <small>Review before approval</small>
                      </div>
                      <div className="import-metadata-card">
                        <span>Data Candidates</span>
                        <strong>{httpConversionPreview.review.data_source_candidates?.length || 0}</strong>
                        <small>Bind to parameters or data pools</small>
                      </div>
					  <div className="import-metadata-card">
						<span>Evidence</span>
						<strong>{httpConversionPreview.review.evidence.verification_status.replace(/_/g, ' ')}</strong>
						<small>{httpConversionPreview.review.evidence.durable ? 'Durable replay and correlation evidence' : 'Evidence is not durable'}</small>
					  </div>
					  <div className="import-metadata-card">
						<span>Promotion</span>
						<strong>{httpConversionPreview.review.promotion_status.replace(/_/g, ' ')}</strong>
						<small>{httpConversionPreview.governance.status.replace(/_/g, ' ')} · approval {httpConversionPreview.governance.approval_status.replace(/_/g, ' ')}</small>
					  </div>
                    </div>
					{httpConversionBlockingFindings.length > 0 && (
					  <div className="import-correlation-section" aria-label="HTTP draft promotion blockers">
						<h4>Promotion Blockers</h4>
						<div className="import-correlation-list">
						  {httpConversionBlockingFindings.map((finding, index) => (
							<div key={`${finding.severity}-${finding.summary}-${index}`} className="import-correlation-card">
							  <strong>{finding.severity.toUpperCase()} · {finding.summary}</strong>
							  {finding.evidence && <span>{finding.evidence}</span>}
							  {finding.action && <span>Next: {finding.action}</span>}
							</div>
						  ))}
						</div>
					  </div>
					)}
                    <div className="import-correlation-list">
                      {(showAllHttpConversionCandidates ? (httpConversionPreview.review.correlation_candidates || []) : (httpConversionPreview.review.correlation_candidates || []).slice(0, 4)).map((candidate, index) => (
                        <div key={`http-correlation-${candidate.name}-${candidate.source}-${index}`} className="import-correlation-card">
                          <strong>Correlation · {candidate.name}</strong>
                          <span>{candidate.evidence || candidate.source}</span>
                        </div>
                      ))}
                      {(showAllHttpConversionCandidates ? (httpConversionPreview.review.data_source_candidates || []) : (httpConversionPreview.review.data_source_candidates || []).slice(0, 4)).map((candidate, index) => (
                        <div key={`http-data-${candidate.name}-${candidate.value}-${index}`} className="import-correlation-card">
                          <strong>Data source · {candidate.name}</strong>
                          <span>{candidate.evidence || candidate.source}</span>
                          {candidate.value && <code>{candidate.value}</code>}
                        </div>
                      ))}
                      {((httpConversionPreview.review.correlation_candidates?.length || 0) > 4 || (httpConversionPreview.review.data_source_candidates?.length || 0) > 4) && (
                        <button
                          type="button"
                          className="btn btn-secondary btn-sm"
                          onClick={() => setShowAllHttpConversionCandidates(current => !current)}
                        >
                          {showAllHttpConversionCandidates ? 'Show fewer candidates' : 'Show all conversion candidates'}
                        </button>
                      )}
                    </div>
                    <div className="import-correlation-card">
                      <strong>{httpConversionPreview.scenario_template.name}</strong>
                      <span>{httpConversionPreview.scenario_template.groups.map(group => `${group.name}: ${group.protocol} / ${group.vusers} VUsers`).join(' · ')}</span>
                    </div>
                  </div>
                )}
                <div className="replay-panel-actions" style={{ justifyContent: 'flex-end', flexWrap: 'wrap' }}>
                  <button
                    type="button"
                    className="btn btn-primary"
                    onClick={handleGenerateBrowserHTTPPreview}
                    disabled={httpConversionGenerating || !httpConversionReview.networkEvidence}
                  >
                    {httpConversionGenerating ? 'Generating…' : 'Generate HTTP Draft Preview'}
                  </button>
                  <button type="button" className="btn btn-secondary" onClick={() => activateWorkspaceTab('debug')}>
                    Debug
                  </button>
                  <button type="button" className="btn btn-secondary" onClick={() => openEditorSection('parameter-data')}>
                    Review parameters
                  </button>
                  <button type="button" className="btn btn-secondary" onClick={() => openEditorSection('runtime')}>
                    Review runtime settings
                  </button>
                </div>
              </div>
              </section>
            ))}
            />,
            getPortalHost('http-conversion')!,
          )}

          {/* Runtime Settings Panels (separate Author & Debug persistent portals) */}
          {visitedRuntimeModes.debug && getPortalHost('runtime-settings:debug') && createPortal(
            <RetainedPortalContent
              key={portalScopeVersion}
              active={workspaceTab === 'debug' && effectiveActiveCenterTabId === 'runtime-settings'}
              render={() => renderStructuredCenterDocument('Runtime settings', (
                <RuntimeCompanionRailContext.Provider value={!debugDetailCollapsed}>
                  <LazyLoadBoundary title="Runtime settings could not be loaded.">
                    <Suspense fallback={<LoadingState what="runtime settings" />}>
                      <DebugRuntimeSettingsWorkspace
                        projectId={projectId}
                        scriptId={scriptId}
                        script={script}
                        replayOptions={replayOptions}
                        onChangeReplayOptions={setReplayOptions}
                        disabled={replaying || nativeReplayBusy}
                        storedUnmodified={Boolean(scriptId) && !storedSessionSendsScriptBody({
                          unsavedEdits: scriptEditorDirty,
                          baselineRevision: authoringBaseline?.projection.content_revision,
                        })}
                        activeSection={activeRuntimeSettingsSection}
                        activeHTTPTransportTab={activeHTTPTransportTab}
                        draftScope={`script-editor:${editorResourceScopeVersionRef.current}`}
                        {...baselineConfigProps}
                        onSelectSection={selectRuntimeSettingsSection}
                        onSelectHTTPTransportTab={setActiveHTTPTransportTab}
                        onOpenSourceMapping={importMetadata ? () => {
                          setSourceMappingSubView(hasSourceMappingRuntimeArchive ? 'runtime-archive' : 'mapping')
                          editInAuthor('imported-metadata')
                        } : undefined}
                        onOpenDebugOptions={() => {
                          setDebuggerSettingsOpen(prev => {
                            const next = !prev
                            if (next) setDebuggerReadinessOpen(false)
                            return next
                          })
                        }}
                        onOpenDataAlias={alias => {
                          setDataWorkspaceSection('shared')
                          setSelectedSharedAlias(alias)
                          openCenterTab('parameter-data')
                        }}
                        onEditInAuthor={() => editInAuthor('runtime-settings')}
                        onPromoteSessionOverrides={update => {
                          if (structuralEditBlocked()) return
                          setScript(prev => ({ ...prev, config: update(prev.config) }))
                        }}
                        promoteSessionOverridesBlockedReason={jsonDirty || jsonParseMessage ? 'Apply or reset your Source changes first, then promote the session overrides.' : undefined}
                        onSelectField={runtimeCompanion.setDebugSelectedFieldPath}
                        onActiveGroupChange={runtimeCompanion.setDebugActiveGroupId}
                        concurrencyVUsers={effectiveBrowserReplaySession?.concurrency?.config?.vusers ?? (activeSavedRun ? undefined : currentRunRef.current?.concurrency?.vusers) ?? null}
                      />
                    </Suspense>
                  </LazyLoadBoundary>
                </RuntimeCompanionRailContext.Provider>
              ))}
            />,
            getPortalHost('runtime-settings:debug')!,
          )}

          {visitedRuntimeModes.author && getPortalHost('runtime-settings:author') && createPortal(
            <RetainedPortalContent
              key={portalScopeVersion}
              active={workspaceTab === 'author' && effectiveActiveCenterTabId === 'runtime-settings'}
              render={() => renderStructuredCenterDocument('Runtime settings', (() => {
                const focusRuntimeStep = (phase: ScriptActionPhase, actionIndex: number) => {
                  const row = scriptPhaseActionRows.find(candidate => candidate.phase === phase && candidate.actionIndex === actionIndex)
                  if (row) {
                    selectAuthorPhaseAction(row, { section: 'timing' })
                    return
                  }
                  setAuthorOverview(false)
                  openCenterTab(ACTION_LIST_TAB_ID)
                  requestInspectorSection('timing')
                  setNarrowAuthorPane('editor')
                  setAuthorRightSidebarCollapsed(false)
                  setSelectedOutlineParameterName(null)
                  selectJsonDetailsTab()
                  selectAuthorPhaseIndex(phase, actionIndex)
                }
                const navigateConfigField = (fieldPath: string) => {
                  const location = getRuntimeFieldLocation(fieldPath, script.protocol, { webSocketSteps: usesWebSocketSteps })
                  if (location) {
                    selectRuntimeSettingsSection(location.section)
                    if (location.httpTransportTab) setActiveHTTPTransportTab(location.httpTransportTab)
                  } else {
                    selectRuntimeSettingsSection('script_config')
                  }
                  openCenterTab('runtime-settings')
                  const tryFocus = (frames = 60) => {
                    if (focusRuntimeSettingControl(editorElementRef.current || document, [fieldPath])) return
                    if (frames > 0) requestAnimationFrame(() => tryFocus(frames - 1))
                  }
                  requestAnimationFrame(() => tryFocus())
                }
                const openSourceMappingArchive = importMetadata
                  ? () => {
                      setSourceMappingSubView(hasSourceMappingRuntimeArchive ? 'runtime-archive' : 'mapping')
                      openCenterTab('imported-metadata')
                    }
                  : undefined
                return (
                  <>
                    {importMetadata && (
                      <LazyLoadBoundary title="The imported runtime parity banner could not be loaded.">
                      <Suspense fallback={null}>
                      <ImportedRuntimeParityReview
                        controller={importReviewController}
                        onOpenRuntimeSettings={openImportedRuntimeSettings}
                        onOpenSourceMapping={openSourceMappingArchive}
                      />
                      </Suspense>
                      </LazyLoadBoundary>
                    )}
                    {jsonDirty && !jsonParseMessage && (
                      <div className="script-code-unapplied-banner" role="status">
                        <span>Apply or discard your DSL JSON edits before changing runtime settings here.</span>
                      </div>
                    )}
                    <RuntimeCompanionRailContext.Provider value={!authorRightSidebarCollapsed}>
                      <LazyLoadBoundary title="Runtime settings could not be loaded.">
                        <Suspense fallback={<LoadingState what="runtime settings" />}>
                          <ScriptRuntimeSettingsView
                          hideSave
                          editorMode="author"
                          readOnly={jsonDirty || Boolean(jsonParseMessage)}
                          {...baselineConfigProps}
                          activeHTTPTransportTab={activeHTTPTransportTab}
                          activeSection={activeRuntimeSettingsSection}
                          canEditProtocol={canEditProtocol}
                          draftScope={`script-editor:${editorResourceScopeVersionRef.current}`}
                          onAddHTTPRuntimeAction={addHTTPRuntimeAction}
                          onFocusStep={focusRuntimeStep}
                          onNavigateConfigField={navigateConfigField}
                          onOpenSourceMapping={openSourceMappingArchive}
                          onSave={handleSave}
                          onSelectHTTPTransportTab={setActiveHTTPTransportTab}
                          onSelectSection={selectRuntimeSettingsSection}
                          onActiveGroupChange={runtimeCompanion.setAuthorActiveGroupId}
                          onSelectField={handleAuthorRuntimeFieldSelect}
                          onOpenDataAlias={alias => {
                            setDataWorkspaceSection('shared')
                            setSelectedSharedAlias(alias)
                            openCenterTab('parameter-data')
                          }}
                          onUpdateField={updateField}
                          onUpdateProtocol={updateProtocol}
                          appUpload={appUpload}
                          saveDisabled={saveScriptDisabled}
                          saveTitle={saveScriptTitle}
                          saving={saving}
                          script={script}
                        />
                        </Suspense>
                      </LazyLoadBoundary>
                    </RuntimeCompanionRailContext.Provider>
                  </>
                )
              })())}
            />,
            getPortalHost('runtime-settings:author')!,
          )}

          {/* Actions List + Detail */}
          {workspaceTab === 'author' && (
          <div className="actions-layout" role="region" aria-label="Authoring workspace">
            <div
              className={`actions-content-grid ${authorOutlineCollapsed ? 'author-outline-collapsed' : ''} ${authorRightSidebarCollapsed ? 'author-right-sidebar-collapsed' : ''} ${authorRightSidebarContext.wide ? 'author-right-sidebar-wide' : ''}`}
              style={{
                ...(!authorOutlineCollapsed && authorRailWidth != null ? { '--author-rail-width': `${authorRailWidth}px` } : {}),
                ...(!authorRightSidebarCollapsed && authorUtilityWidth != null ? { '--author-utility-width': `min(${authorUtilityWidth}px, max(220px, calc(100% - ${(authorOutlineCollapsed ? 32 : authorRailWidth ?? 280) + 80}px)))` } : {}),
                ...(!authorRightSidebarCollapsed && authorUtilityWidth != null ? { '--author-utility-requested': `${authorUtilityWidth}px` } : {}),
              } as React.CSSProperties}
            >
              <div className={`actions-sidebar ${authorOutlineCollapsed ? 'collapsed' : ''}`} ref={authorRailRef} id="script-outline-panel">
                {authorOutlineCollapsed ? (
                  <PanelToggle className="actions-sidebar-restore ux-panel-rail" expanded={false} panelName="outline side panel" collapsedLabel="Outline" controls="script-outline-panel" onToggle={() => setAuthorOutlineCollapsed(false)} />
                ) : (
                <>
                <div className="editor-outline-nav">
                  <div className="editor-outline-header editor-outline-header-actions-only">
                    <div className="editor-outline-actions">
                      {!hasTopbarContributionProvider && <TooltipButton type="button" className="btn-icon editor-outline-action-button primary" onClick={() => { void handleSave() }} disabled={saveScriptDisabled} title={saveScriptTitle} aria-label="Save script">
                        <EditorRailActionIcon kind="save" />
                      </TooltipButton>}

                      <PanelToggle expanded={true} panelName="outline side panel" collapsedLabel="Outline" controls="script-outline-panel" onToggle={() => { setAuthorOutlineCollapsed(true); setNarrowAuthorPane('editor') }} />
                    </div>
                  </div>
                </div>
                {!hasTopbarContributionProvider && scriptNameField}
                <input className="script-outline-filter" type="search" autoComplete="off" aria-label="Find action" placeholder="Find action" value={outlineActionFilter} onChange={event => setOutlineActionFilter(event.target.value)} />
                <nav className="script-action-navigator script-outline-tree" aria-label="Script outline">
                  <ScriptOutlineTree
                    model={outlineModel}
                    resetKey={scriptId || 'draft'}
                    query={outlineActionFilter}
                    expandedContainers={expandedAuthorContainers}
                    onToggleContainer={toggleAuthorContainer}
                    selection={selectedOutlineParameterName ? null : authorCodeFocus}
                    onSelect={(item, options) => {
                      const focusInspector = !options?.fromMenu
                      if (item.kind === 'leaf' || (item.kind === 'container' && item.depth > 0)) selectAuthorNestedItem(item, { keepCenterTab: true, focusInspector })
                      else selectAuthorPhaseAction(item.row, { keepCenterTab: true, focusInspector })
                    }}
                    hasBreakpoint={key => outlineBreakpointKeys.has(key)}
                    hasIssue={row => (actionIssueBuckets[row.phase]?.[row.actionIndex] || []).length > 0}
                    showMarkers={outlineShowMarkers}
                    onShowMarkersChange={changeOutlineShowMarkers}
                    naturalWidthRef={outlineNaturalWidthRef}
                    onToggleRowBreakpoint={multiVUserDisabledTitle ? undefined : toggleOutlineRowBreakpoint}
                    multiSelect={outlineMultiSelect}
                    revealGroup={outlineReveal?.script === script ? outlineReveal : null}
                    onRevealed={() => setOutlineReveal(null)}
                  />
                </nav>
                </>
                )}
              </div>
              {!authorOutlineCollapsed && (
                <EditorPaneResizer
                  className="author-rail-resize"
                  active={authorRailResizing}
                  controls="script-outline-panel"
                  min={200}
                  max={620}
                  now={clampAuthorRail(authorRailWidth ?? (authorRailRef.current?.offsetWidth || 280))}
                  label="Resize outline panel (double-click to fit content)"
                  title="Drag to resize · double-click to fit content"
                  onPointerDown={startAuthorRailDrag}
                  onKeyDownCapture={handleAuthorRailResizeKey}
                  onDoubleClick={fitAuthorRailToContent}
                />
              )}

              {renderCenterWorkbench('author-code-center', 'Author center workbench', 'author')}

              {!authorRightSidebarCollapsed && (
                <EditorPaneResizer
                  className="author-utility-resize"
                  active={authorUtilityResizing}
                  controls="script-details-panel"
                  min={220}
                  max={authorUtilityMaxWidth}
                  now={Math.min(authorUtilityMaxWidth, Math.max(220, authorUtilityActualWidth ?? authorUtilityWidth ?? 320))}
                  label="Resize right sidebar"
                  title="Drag to resize · double-click to reset default width"
                  onPointerDown={startAuthorUtilityDrag}
                  onKeyDownCapture={handleAuthorUtilityResizeKey}
                  onDoubleClick={() => setAuthorUtilityWidth(null)}
                />
              )}
              <aside ref={authorUtilityRef} id="script-details-panel" aria-label="Author companion" className={`editor-utility-sidebar context-${authorRightSidebarContext.kind} ${authorRightSidebarContext.wide ? 'wide' : ''} ${authorRightSidebarCollapsed ? 'collapsed' : ''}`}>
                {authorRightSidebarCollapsed ? (
                  <PanelToggle className="utility-sidebar-restore ux-panel-rail" side="end" expanded={false} panelName="right sidebar" collapsedLabel={authorRightSidebarContext.railLabel} controls="script-details-panel" onToggle={() => setAuthorRightSidebarCollapsed(false)} />
                ) : (
                <>
                <h2 className="sr-only">{authorRightSidebarContext.title}</h2>
                <div className="side-pane-header">
                  {effectiveActiveCenterTabId === SCRIPT_JSON_TAB_ID ? (
                    <ScriptJsonCompanionHeader
                      activeTab={activeScriptJsonSidebarTab}
                      hasDetailsTab={hasScriptJsonDetailsTab}
                      title={authorRightSidebarContext.title}
                      onChange={handleScriptJsonSidebarChange}
                    />
                  ) : effectiveActiveCenterTabId === 'runtime-settings' || effectiveActiveCenterTabId === 'parameter-data' ? (
                    <RuntimeSettingsCompanionHeader
                      activeTab={runtimeCompanion.activeTab}
                      ariaLabel={effectiveActiveCenterTabId === 'parameter-data' ? 'Data and parameters companion panel' : 'Runtime settings companion panel'}
                      bothPanelsMounted={effectiveActiveCenterTabId === 'runtime-settings'}
                      title={authorRightSidebarContext.title}
                      onChange={runtimeCompanion.setActiveTab}
                    />
                  ) : (
                    <RuntimeSettingsCompanionHeader
                      primaryTab={{ label: authorPrimaryTabLabel }}
                      activeTab={authorCompanionMode}
                      title={authorRightSidebarContext.title}
                      onChange={(mode: AuthorCompanionMode) => runtimeCompanion.setAuthorMode(mode)}
                    />
                  )}
                  <PanelToggle side="end" expanded={true} panelName="right sidebar" collapsedLabel={authorRightSidebarContext.railLabel} controls="script-details-panel" onToggle={() => { setAuthorRightSidebarCollapsed(true); setNarrowAuthorPane('editor') }} />
                </div>
                {helpFocusCueLabel && !helpCompanionVisible && (
                  <div className="companion-help-updated-cue" data-testid="companion-help-updated-cue" role="status">
                    <span>Help updated for {helpFocusCueLabel}</span>
                    <button
                      type="button"
                      className="link-button"
                      onClick={() => {
                        setHelpFocusCue(null)
                        if (effectiveActiveCenterTabId === SCRIPT_JSON_TAB_ID) {
                          handleScriptJsonSidebarChange('help')
                        } else if (effectiveActiveCenterTabId === 'runtime-settings' || effectiveActiveCenterTabId === 'parameter-data') {
                          runtimeCompanion.setActiveTab('help')
                        } else {
                          runtimeCompanion.setAuthorMode('help')
                        }
                      }}
                    >
                      Open Help
                    </button>
                  </div>
                )}
                {(() => {
                  const companionBody = authorRightSidebarContext.kind !== 'signals' ? renderContextualRightSidebarContent() : (
                    <LazyLoadBoundary title="The script insights panel could not be loaded.">
                    <Suspense fallback={<LoadingState what="script insights" />}>
                    <ScriptJsonInsightsView
                      actionProblems={actionProblemRows}
                      dataSourceInspectorItems={dataSourceInspectorItems}
                      errorCount={problemErrorCount}
                      extractorInspectorItems={extractorInspectorItems}
                      importReview={importMetadata ? (
                        <LazyLoadBoundary title="The import review summary could not be loaded.">
                        <Suspense fallback={null}>
                        <ImportReviewCommitPanel
                          assistantChangeLog={assistantChangeLog}
                          controller={importReviewController}
                          editorHistoryPastCount={editorHistory.past.length}
                          migrationSuggestions={migrationSuggestions}
                          onApplyMigrationSuggestion={applyMigrationSuggestion}
                          onSelectAction={index => { requestInspectorSection('request'); selectAuthorAction(index); setNarrowAuthorPane('editor') }}
                          script={script}
                        />
                        </Suspense>
                        </LazyLoadBoundary>
                      ) : null}
                      importedParameterFileMappings={importedParameterFileMappings}
                      onApplyRepairSuggestion={applyRepairSuggestion}
                      onOpenParameterData={() => { openCenterTab('parameter-data'); setNarrowAuthorPane('editor') }}
                      onOpenErrorDetails={() => setIssueDialog({
                        title: 'Script errors',
                        issues: editorIssueDetails.filter(issue => issue.severity === 'error' || issue.severity === 'blocker'),
                      })}
                      onOpenWarningDetails={() => setIssueDialog({
                        title: 'Script warnings',
                        issues: editorIssueDetails.filter(issue => issue.severity === 'warning'),
                      })}
                      onSelectActionProblem={selectAuthorPhaseAction}
                      onSelectExtractor={(item) => {
                        const row = scriptPhaseActionRows.find(candidate => candidate.phase === item.phase && candidate.actionIndex === item.actionIndex)
                        if (row) {
                          selectAuthorPhaseAction(row, { section: 'checks' })
                          return
                        }
                        setAuthorOverview(false)
                        openCenterTab(ACTION_LIST_TAB_ID)
                        requestInspectorSection('checks')
                        setNarrowAuthorPane('editor')
                        setAuthorRightSidebarCollapsed(false)
                        setSelectedOutlineParameterName(null)
                        selectJsonDetailsTab()
                        selectAuthorPhaseIndex(item.phase, item.actionIndex)
                      }}
                      parameterInspectorItems={parameterInspectorItems}
                      readiness={renderReadyToRunCard({ showChecklist: true })}
                      repairSuggestions={repairSuggestions}
                      scriptLevelIssues={scriptLevelIssues}
                      warningCount={problemWarningCount}
                      additionalIssues={railAdditionalIssues}
                    />
                    </Suspense>
                    </LazyLoadBoundary>
                  )
                  if (effectiveActiveCenterTabId === 'runtime-settings') {
                    return companionBody
                  }
                  if (effectiveActiveCenterTabId === 'parameter-data') {
                    return (
                      <div
                        id={`runtime-companion-panel-${runtimeCompanion.activeTab}`}
                        role="tabpanel"
                        aria-labelledby={`runtime-companion-tab-${runtimeCompanion.activeTab}`}
                        className="author-companion-tabpanel"
                      >
                        {companionBody}
                      </div>
                    )
                  }
                  if (effectiveActiveCenterTabId === SCRIPT_JSON_TAB_ID) {
                    if (activeScriptJsonSidebarTab === 'help' || activeScriptJsonSidebarTab === 'agent') {
                      return (
                        <div
                          id={`script-json-companion-panel-${activeScriptJsonSidebarTab}`}
                          role="tabpanel"
                          aria-labelledby={`script-json-companion-tab-${activeScriptJsonSidebarTab}`}
                          className="author-companion-tabpanel"
                        >
                          {companionBody}
                        </div>
                      )
                    }
                    return (
                      <div
                        id="script-json-companion-panel-context"
                        role="tabpanel"
                        aria-labelledby="script-json-companion-tab-context"
                        className="author-companion-tabpanel script-json-context-panel"
                      >
                        <TabList className="script-json-context-subtabs ux-segmented-control" role="tablist" aria-label="Script JSON context views">
                          <button
                            id="script-json-companion-tab-insights"
                            type="button"
                            role="tab"
                            aria-selected={activeScriptJsonSidebarTab === 'insights'}
                            aria-controls={activeScriptJsonSidebarTab === 'insights' ? 'script-json-companion-panel-insights' : undefined}
                            className={`script-json-sidebar-tab ux-segmented-item ${activeScriptJsonSidebarTab === 'insights' ? 'active' : ''}`}
                            onClick={() => handleScriptJsonSidebarChange('insights')}
                            tabIndex={activeScriptJsonSidebarTab === 'insights' ? 0 : -1}
                          >
                            Insights
                          </button>
                          <button
                            id="script-json-companion-tab-auto-params"
                            type="button"
                            role="tab"
                            aria-selected={activeScriptJsonSidebarTab === 'auto-params'}
                            aria-controls={activeScriptJsonSidebarTab === 'auto-params' ? 'script-json-companion-panel-auto-params' : undefined}
                            className={`script-json-sidebar-tab ux-segmented-item ${activeScriptJsonSidebarTab === 'auto-params' ? 'active' : ''}`}
                            onClick={() => handleScriptJsonSidebarChange('auto-params')}
                            tabIndex={activeScriptJsonSidebarTab === 'auto-params' ? 0 : -1}
                          >
                            Parameters
                          </button>
                          {hasScriptJsonDetailsTab && (
                            <button
                              id="script-json-companion-tab-details"
                              type="button"
                              role="tab"
                              aria-selected={activeScriptJsonSidebarTab === 'details'}
                              aria-controls={activeScriptJsonSidebarTab === 'details' ? 'script-json-companion-panel-details' : undefined}
                              className={`script-json-sidebar-tab ux-segmented-item ${activeScriptJsonSidebarTab === 'details' ? 'active' : ''}`}
                              onClick={() => handleScriptJsonSidebarChange('details')}
                              tabIndex={activeScriptJsonSidebarTab === 'details' ? 0 : -1}
                            >
                              Details
                            </button>
                          )}
                        </TabList>
                        <div
                          id={`script-json-companion-panel-${activeScriptJsonSidebarTab}`}
                          role="tabpanel"
                          aria-labelledby={`script-json-companion-tab-${activeScriptJsonSidebarTab}`}
                        >
                          {companionBody}
                        </div>
                      </div>
                    )
                  }
                  return (
                    <div
                      id={`author-companion-panel-${authorCompanionMode}`}
                      role="tabpanel"
                      aria-labelledby={`author-companion-tab-${authorCompanionMode}`}
                      className="author-companion-tabpanel"
                    >
                      {companionBody}
                    </div>
                  )
                })()}
                </>
                )}
              </aside>
            </div>
          </div>
          )}

          {importMetadata && isPortalTabMounted('imported-metadata') && getPortalHost('imported-metadata') && createPortal(
            <RetainedPortalContent
              key={portalScopeVersion}
              active={workspaceTab === 'author' && effectiveActiveCenterTabId === 'imported-metadata'}
              render={() => renderStructuredCenterDocument('Source Mapping', (() => {
                const importedRuntimeDispositions = readImportedRuntimeSettingDispositions(script.metadata?.import)
                const importedRuntimeFileNames = Object.keys(importedRuntimeFiles).sort((left, right) => {
                  const leftSelected = importedRuntimeDispositions[left] ? 0 : 1
                  const rightSelected = importedRuntimeDispositions[right] ? 0 : 1
                  if (leftSelected !== rightSelected) return leftSelected - rightSelected
                  return left.localeCompare(right)
                })
                const importedDispositionSummary = summarizeImportedRuntimeDispositions(importedRuntimeDispositions)
                return (
                  <LazyLoadBoundary title="The source mapping review could not be loaded.">
                  <Suspense fallback={<LoadingState what="source mapping" />}>
                  <SourceMappingReviewDocument
                    controller={importReviewController}
                    baselineScript={importBaselineScript || initialScript}
                    onChangeReview={state => {
                      if (structuralEditBlocked()) return
                      replaceScriptWithHistory(withMappingReviewState(latestCommittedScriptRef.current, state))
                    }}
                    draftDirty={scriptEditorDirty}
                    viewMode={effectiveSourceMappingViewMode}
                    onChangeViewMode={setSourceMappingSubView}
                    onSelectMapping={setSelectedSourceMapping}
                    importedSourceArchive={{
                      importedRuntimeFileNames,
                      importedRuntimeFiles,
                      importedRuntimeDispositions,
                      importedDispositionSummary,
                      runLogic: script.config.run_logic,
                      onNavigateConfigField: fieldPath => {
                        const location = getRuntimeFieldLocation(fieldPath, script.protocol, { webSocketSteps: usesWebSocketSteps })
                        if (location) {
                          selectRuntimeSettingsSection(location.section)
                          if (location.httpTransportTab) setActiveHTTPTransportTab(location.httpTransportTab)
                        } else {
                          selectRuntimeSettingsSection('script_config')
                        }
                        openCenterTab('runtime-settings')
                        setNarrowAuthorPane('editor')
                        const tryFocus = (frames = 60) => {
                          if (focusRuntimeSettingControl(editorElementRef.current || document, [fieldPath])) return
                          if (frames > 0) requestAnimationFrame(() => tryFocus(frames - 1))
                        }
                        requestAnimationFrame(() => tryFocus())
                      },
                    }}
                    onEditTarget={path => {
                      const action = /^(actions|init|teardown)\[(\d+)\]/.exec(path)
                      if (action) {
                        setAuthorOverview(false)
                        openCenterTab(ACTION_LIST_TAB_ID)
                        requestInspectorSection('request')
                        selectAuthorPhaseIndex(action[1] === 'actions' ? 'action' : action[1] as 'init' | 'teardown', Number(action[2]))
                        setNarrowAuthorPane('editor')
                      } else if (path.startsWith('config.')) {
                        setNarrowAuthorPane('editor')
                        openImportedRuntimeSettings()
                      } else {
                        setNarrowAuthorPane('editor')
                        setShowFullScriptJson(true)
                        openCenterTab(SCRIPT_JSON_TAB_ID)
                      }
                    }}
                    onSelectAction={index => { requestInspectorSection('request'); selectAuthorAction(index); setNarrowAuthorPane('editor') }}
                    script={script}
                  />
                  </Suspense>
                  </LazyLoadBoundary>
                )
              })())}
            />,
            getPortalHost('imported-metadata')!,
          )}

          {isPortalTabMounted('parameter-data') && getPortalHost('parameter-data') && createPortal(
            <RetainedPortalContent
              key={portalScopeVersion}
              active={effectiveActiveCenterTabId === 'parameter-data'}
              render={() => (
                <ParameterDataCellDraftProvider
                  onDraftChange={stageParameterDataCellEdit}
                  globalResetToken={parameterDataCellGlobalResetToken}
                  resetTokens={parameterDataCellResetTokens}
                  getDatasetGeneration={sourceIndex => getDatasetGenerationFor(sourceIndex)}
                  canCommitDatasetOnUnmount={(sourceIndex, _renderedSource, renderedGeneration) => (
                    renderResourceScopeVersion === editorResourceScopeVersionRef.current
                    && getDatasetGenerationFor(sourceIndex) === renderedGeneration
                  )}
                  getStagedDraftsForSource={(sourceIndex, visibleColumnIndexes, maxRowCount) => {
                    const seeded: Record<string, string> = {}
                    const visibleSet = visibleColumnIndexes ? new Set(visibleColumnIndexes) : null
                    for (const edit of pendingParameterDataCellEditsRef.current.values()) {
                      if (edit.sourceIndex !== sourceIndex) continue
                      if (visibleSet && !visibleSet.has(edit.columnIndex)) continue
                      if (maxRowCount !== undefined && edit.rowIndex >= maxRowCount) continue
                      seeded[`${edit.rowIndex}\u0000${edit.columnIndex}`] = edit.value
                    }
                    return seeded
                  }}
                >
                  {renderStructuredCenterDocument('Data and parameters', (
                    <>
                      <LazyLoadBoundary title="Data and parameters could not be loaded.">
                      <Suspense fallback={<LoadingState what="data and parameters" />}>
                      <ParameterDataDialog
                        readOnly={workspaceTab === 'debug'}
                        onEditInAuthor={workspaceTab === 'debug' ? () => editInAuthor('parameter-data') : undefined}
                        section={dataWorkspaceSection}
                        onSectionChange={setDataWorkspaceSection}
                        userChoseSection={dataWorkspaceUserChoseSection}
                        onUserChoseSectionChange={setDataWorkspaceUserChoseSection}
                        selectedSharedAlias={selectedSharedAlias}
                        onSelectSharedAlias={setSelectedSharedAlias}
                        rawDrafts={parameterRawDrafts}
                        onRawDraftsChange={setParameterRawDrafts}
                        detailTab={workspaceTab === 'debug' && !userChoseParameterDetailTab ? undefined : parameterDetailTab}
                        onDetailTabChange={next => {
                          setUserChoseParameterDetailTab(true)
                          setParameterDetailTab(next)
                        }}
                        sharedUsage={scenarioDataUsage}
                        dataUsage={dataUsage}
                        unboundAliases={unboundAliases}
                        onMoveDatasetToPool={workspaceTab === 'debug' || !projectId ? undefined : dataPoolLinking.startMove}
                        moveDatasetBlocker={index => datasetPoolMoveBlocker(latestCommittedScriptRef.current, index, {
                          hasUnreviewedRawChanges: hasUnreviewedRawDraft(latestCommittedScriptRef.current.data_sources?.[index], parameterRawDrafts) || hasPendingCellEditsFor(index),
                          manageAccess: dataPoolManageAccess,
                        })}
                        sharedDetail={alias => {
                          const item = scenarioDataUsage.find(usage => usage.alias.toLowerCase() === alias.toLowerCase())
                          if (!item) return null
                          return (
                            <ScriptDataAliasDetail
                              item={item}
                              saved={Boolean(scriptId)}
                              onSelectStep={focusDataStep}
                              alsoDataset={item.suppliedByScript}
                            >
                              <LinkAliasToDataPool item={item} linking={dataPoolLinking.linking} />
                              <details open={item.nativeOperations.length > 0}>
                                <summary>Native code access</summary>
                                <LazyLoadBoundary title="The native code access editor could not be loaded.">
                                <Suspense fallback={null}>
                                <NativeServicesEditor
                                  alias={item.alias}
                                  disabled={workspaceTab === 'debug' || jsonDirty || Boolean(jsonParseMessage)}
                                  declarations={script.config.native_services?.live_tables}
                                  onChange={live_tables => {
                                    if (structuralEditBlocked()) return
                                    updateField('config.native_services', { ...script.config.native_services, live_tables })
                                  }}
                                  onOpenRuntimeSettings={() => {
                                    selectRuntimeSettingsSection('script_config')
                                    openCenterTab('runtime-settings')
                                  }}
                                />
                                </Suspense>
                                </LazyLoadBoundary>
                              </details>
                            </ScriptDataAliasDetail>
                          )
                        }}
                      onAddDataset={addParameterDataset}
                      dataPoolLinking={dataPoolLinking.linking}
                      replaceDatasetBlocker={index => (hasUnreviewedRawDraft(latestCommittedScriptRef.current.data_sources?.[index], parameterRawDrafts) || hasPendingCellEditsFor(index)
                        ? 'Apply or discard the data edits not applied yet before removing this local dataset.'
                        : '')}
                      onCommitParameterTableSwitch={commitParameterTableSwitch}
                      onRemoveParameter={removeParameter}
                      onRemoveDataSource={removeDataSource}
                  onCreateParameter={createParameterFromDialog}
                  onScanAutoParameters={scanForAutoParameters}
                  onDeepScan={() => { void runServerParameterization() }}
                  deepScanning={deepScanning}
                  canDeepScan={isEditingExisting}
                  onShowUsesInSource={selectOutlineParameter}
                  toolbarActions={resolvedDataWorkspaceSection === 'datasets' && importedParameterFileMappings.length > 0 ? <>
                    <button type="button" className="btn btn-sm btn-ghost" onClick={() => importReviewController.setShowImportedParameterMappingsDialog(true)} title="How the source tool's parameter files mapped into data sources">Imported parameter files ({importedParameterFileMappings.length})</button>
                  </> : undefined}
                  onInspectUsage={(path, parameterName, line) => {
                    const match = /^(init|actions|teardown)\[(\d+)\]/.exec(path)
                    let focusKey = authorCodeFocusRef.current?.key || ''
                    if (match) {
                      const phase = match[1] === 'actions' ? 'action' : match[1] as 'init' | 'teardown'
                      focusKey = `${phase}:${match[2]}`
                      setAuthorCodeFocus({ phase, actionIndex: Number(match[2]), key: focusKey })
                    }
                    const resolvedParameterName = parameterName || (selectedParameterIdx !== null ? script.parameters?.[selectedParameterIdx]?.name : null) || null
                    setAuthorCompanionMode('primary')
                    if (resolvedParameterName) {
                      setSelectedOutlineParameterName(resolvedParameterName)
                      setParameterPaneShowAuto(false)
                      setScriptJsonSidebarTab('auto-params')
                      setAuthorRightSidebarCollapsed(false)
                    }
                    setInspectedUsageFocus({ path: `script.${path}`, focusKey })
                    setNarrowAuthorPane('editor')
                    setShowFullScriptJson(true)
                    const targetLine = line || lineRangeForTargetPath(getScriptDslDocument().ranges, `script.${path}`)?.startLine
                    if (targetLine) requestJsonLineJump(targetLine)
                    openCenterTab(SCRIPT_JSON_TAB_ID)
                    setSuccess(`Parameter reference: ${path}`)
                  }}
                  onUndoStructure={undoEditorChange}
                  canUndoStructure={!jsonDirty && !jsonParseMessage && editorHistory.past.length > 0}
                  onMergeSources={mergeParameterSourceFiles}
                  mergeSummary={parameterMergeSummary}
                  dataEditorMode={dataEditorMode}
                  dataSourceHistory={dataSourceHistory}
                  onAddDataColumn={addDataColumn}
                  onAddDataRow={addDataRow}
                  onAddParameter={addParameter}
                  onApplyDedupeHeaders={applyDedupeHeaders}
                  onApplyFillHeaders={applyFillHeaders}
                  onApplyNormalizeRows={applyNormalizeRows}
                  onApplyPendingParameterDraft={applyPendingParameterDraft}
                  onAutoFixDataSource={autoFixDataSource}
                  onClearPendingParameterDraft={clearPendingParameterDraft}
                  onExportDataSourceFile={exportDataSourceFile}
                  onImportDataSourceFile={importDataSourceFile}
                  onRedoDataSource={redoDataSource}
                  onRemoveDataColumn={removeDataColumn}
                  onRemoveDataRow={removeDataRow}
                  onPasteDataCells={pasteDataCells}
                  onToggleDataEditorMode={toggleDataEditorModeAt}
                  onUndoDataSource={undoDataSource}
                  onUpdateDataCell={updateDataCell}
                  onUpdateDataColumnName={updateDataColumnName}
                  onUpdateDataSource={updateDataSource}
                  onReplaceDataSource={replaceDataSourceWithReview}
                  onUpdateParameter={updateParameter}
                  onUpdateParameterPatch={updateParameterPatch}
                  onUpdateParameterDraftName={updatePendingParameterDraftName}
                  onUpdateParameterDraftValue={updatePendingParameterDraftValue}
                  onSelectDataSource={setOpenDataEditor}
                  openDataEditor={openDataEditor}
                  pendingParameterDraft={pendingParameterDraft}
                  selectedParameterIdx={selectedParameterIdx}
                  onSelectParameter={setSelectedParameterIdx}
                  onAuthorPick={clearLinkFocusError}
                  script={script}
                  variant="document"
                      />
                      </Suspense>
                      </LazyLoadBoundary>
                    </>
                  ))}
                </ParameterDataCellDraftProvider>
              )}
            />,
            getPortalHost('parameter-data')!,
          )}

          {replayScreenshotSelection && !effectiveRuntimeUnavailable && (
            <ReplayScreenshotDialog
              alt={replayScreenshotSelection.alt}
              onClose={closeReplayScreenshot}
              src={replayScreenshotSelection.src}
            />
          )}
          {issueDialog && (
            <IssueDetailsDialog
              title={issueDialog.title}
              issues={issueDialog.issues}
              onClose={() => setIssueDialog(null)}
            />
          )}
        </div>
    </div></SuppressWorkspaceFieldHelpContext.Provider>
  </>)
}

interface ReplayScreenshotDialogProps {
  alt: string
  onClose: () => void
  src: string
}

function ReplayScreenshotDialog({ alt, onClose, src }: ReplayScreenshotDialogProps) {
  const dialogRef = useEditorDialogRef(onClose)
  return (
    <DialogLayer><div className="editor-dialog-backdrop" {...dialogBackdropProps(onClose)}>
      <div
        ref={dialogRef}
        className="editor-dialog replay-screenshot-dialog"
        role="dialog"
        aria-modal="true"
        aria-label="Replay Screenshot"
      >
        <div className="editor-dialog-header">
          <div>
            <h2 className="panel-title">Replay Screenshot</h2>
            <p className="editor-dialog-subtitle">Inspect the captured browser replay screenshot at full size.</p>
          </div>
          <button className="btn btn-sm btn-ghost" onClick={onClose}>Close</button>
        </div>
        <div className="editor-dialog-body replay-screenshot-dialog-body">
          <img className="replay-screenshot-dialog-image" src={src} alt={alt} />
        </div>
      </div>
    </div></DialogLayer>
  )
}

function cloneBaselineConfigProps(source?: ScriptData | null): {
  baselineConfig?: ScriptData['config']
  baselineGoalConfig?: ScriptData['goal_config']
} {
  const target = source || EMPTY_SCRIPT
  return {
    baselineConfig: target.config !== undefined ? JSON.parse(JSON.stringify(target.config)) as ScriptData['config'] : undefined,
    baselineGoalConfig: target.goal_config !== undefined ? JSON.parse(JSON.stringify(target.goal_config)) as ScriptData['goal_config'] : undefined,
  }
}

const LARGE_SCRIPT_DEBOUNCE_THRESHOLD = 100
const LARGE_SCRIPT_DEBOUNCE_MS = 150

function totalScriptActionsCount(script: ScriptDefinition): number {
  return (script.init?.length || 0) + (script.actions?.length || 0) + (script.teardown?.length || 0)
}

function useDebouncedLargeScriptSnapshot(
  script: ScriptData,
  isLarge: boolean,
  resetKey: unknown,
  version: unknown = false,
  delayMs = LARGE_SCRIPT_DEBOUNCE_MS,
): { script: ScriptData; version: unknown } {
  const [debounced, setDebounced] = useState(() => ({ script, resetKey, version }))
  const immediate = !isLarge
    || debounced.resetKey !== resetKey
    || debounced.version !== version
    || totalScriptActionsCount(debounced.script) === 0
  useEffect(() => {
    if (immediate) {
      setDebounced(prev => (
        prev.script === script && prev.resetKey === resetKey && prev.version === version
          ? prev
          : { script, resetKey, version }
      ))
      return undefined
    }
    if (debounced.script === script && debounced.resetKey === resetKey && debounced.version === version) {
      return undefined
    }
    const timer = window.setTimeout(() => setDebounced({ script, resetKey, version }), delayMs)
    return () => window.clearTimeout(timer)
  }, [debounced.resetKey, debounced.script, debounced.version, delayMs, immediate, resetKey, script, version])
  return immediate ? { script, version } : debounced
}

function useScriptEditorState(initialScript?: ScriptData | null, initialBaselineScript?: ScriptData | null) {
  const [state, rawDispatch] = useReducer(scriptEditorReducer, initialScript, createScriptEditorState)
  const latestStateRef = useRef(state)
  latestStateRef.current = state
  const dispatch = useCallback((event: ScriptEditorEvent) => {
    latestStateRef.current = scriptEditorReducer(latestStateRef.current, event)
    rawDispatch(event)
  }, [])
  const baselineScriptRef = useRef<ScriptData | null>(
    initialBaselineScript && initialBaselineScript !== initialScript
      ? initialBaselineScript
      : state.documentHistory.script,
  )
  const baselineJsonRef = useRef(
    initialBaselineScript && initialBaselineScript !== initialScript
      ? formatScriptJsonCached(initialBaselineScript)
      : state.documentHistory.jsonText,
  )
  const [baselineConfigProps, setBaselineConfigProps] = useState(() =>
    cloneBaselineConfigProps(initialBaselineScript ?? initialScript),
  )
  const dispatchers = useMemo(() => createScriptEditorDispatchers(dispatch), [dispatch])
  const historyFieldRef = useRef<{ element: Element | null; group: number }>({ element: null, group: 0 })
  const setScript = useCallback((update: React.SetStateAction<ScriptData>) => {
    const element = typeof document === 'undefined' ? null : document.activeElement
    const field = element?.matches('input, textarea, [contenteditable="true"]') ? element : null
    if (field !== historyFieldRef.current.element || !field) historyFieldRef.current = { element: field, group: historyFieldRef.current.group + 1 }
    const resolved = typeof update === 'function' ? update(latestStateRef.current.documentHistory.script) : update
    dispatch({ type: 'document/edit', update: resolved, time: Date.now(), group: field ? String(historyFieldRef.current.group) : undefined })
  }, [dispatch])
  const documentHistory = selectScriptEditorDocument(state)
  const navigation = selectScriptEditorNavigation(state)
  const parametersData = selectScriptEditorParametersData(state)
  const importReview = selectScriptEditorImportReview(state)
  const replayDebug = selectScriptEditorReplayDebug(state)
  const asyncOperations = selectScriptEditorAsyncOperations(state)

  const hydrateEditorState = useCallback((nextScript: ScriptData, preformattedJson?: string) => {
    const formatted = preformattedJson ?? formatScriptJsonCached(nextScript)
    baselineScriptRef.current = nextScript
    baselineJsonRef.current = formatted
    setBaselineConfigProps(cloneBaselineConfigProps(nextScript))
    dispatch({ type: 'editor/hydrate', script: nextScript, jsonText: formatted })
  }, [dispatch])

  const markBaseline = useCallback((nextScript: ScriptData) => {
    baselineScriptRef.current = nextScript
    baselineJsonRef.current = formatScriptJsonCached(nextScript)
    setBaselineConfigProps(cloneBaselineConfigProps(nextScript))
  }, [])

  const closeParameterDialog = useCallback(() => {
    dispatch({ type: 'parametersData/closeDialog' })
  }, [dispatch])
  const closeReplayScreenshot = useCallback(() => {
    dispatch({ type: 'replayDebug/closeScreenshot' })
  }, [dispatch])
  const toggleSection = useCallback((id: string) => {
    dispatch({ type: 'navigation/toggleSection', id })
  }, [dispatch])

  return {
    ...documentHistory,
    ...parametersData,
    ...replayDebug,
    ...asyncOperations,
    activeAction: navigation.activeAction,
    openSections: navigation.openSections,
    importBaselineScript: importReview.baselineScript,
    baselineJsonRef,
    baselineScriptRef,
    baselineConfigProps,
    closeParameterDialog,
    hydrateEditorState,
    markBaseline,
    ...dispatchers,
    setScript,
    restoreScript: dispatchers.setScript,
    toggleSection,
    closeReplayScreenshot,
    latestStateRef,
  }
}
