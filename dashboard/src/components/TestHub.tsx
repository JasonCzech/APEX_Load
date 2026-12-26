import { Suspense, lazy, memo, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { goalCalibrationGroupName, trafficProfileGoalConfig } from './goalCalibrationModel'
import GoalCalibrationSettings, { type GoalConfigUpdate } from './GoalCalibrationSettings'
import { useScriptApi } from '../hooks/api/useScriptApi'
import { useVirtualizer, type VirtualItem } from '@tanstack/react-virtual'
import { describeMetricSla, metricSlaOverrideChoice, metricSlaScenarioSummary } from './metricSlaModel'
import LazyLoadBoundary from './LazyLoadBoundary'
import LoadingState from './ux/LoadingState'
import type { ScenarioAuthoringRouteState, ScenarioRunTab } from '../appRouting'
import { useScenarioRunHistory } from './useScenarioRunHistory'
import { runtimeConfigField, runtimeConfigFieldLabel } from '../types/generated/runtimeConfigCatalog'
import LibraryAssignmentFilters from './LibraryAssignmentFilters'
import { matchesAssignmentFilter } from './libraryAssignmentModel'
import LibraryAssignmentDialog from './LibraryAssignmentDialog'
import { assignmentSummary } from './libraryAssignmentModel'
import {
  actorSearchTerms,
  formatActorSortValue,
  formatActorTooltip,
  formatLibraryCreatedDate,
  formatLibraryCreatedDateTooltip,
  formatTableActorId,
  getLibraryCreatedTimestamp,
  resolveCreatorAttribution,
  resolveLastEditorAttribution,
  resolveRunByAttribution,
} from './objectAttribution'
import { useLibraryFilter } from './useLibraryFilter'
import BulkActions from './ux/BulkActions'
import FormField from './ux/FormField'
import IntegerField from './ux/IntegerField'
import FormErrorSummary from './ux/FormErrorSummary'
import TabList from './ux/TabList'
import InfoPopover from './ux/InfoPopover'
import BadgeIcon from './ux/BadgeIcon'
import Notice from './ux/Notice'
import { useScrollEdges } from './ux/useScrollEdges'
import { confirmAction } from './ux/confirmAction'
import { handleRadioKey, handleTabKey } from './tabKeyboard'
import DialogLayer from './ux/DialogLayer'
import { clearRuntimeRowPath, runtimeRowTypedCredentialPaths, scenarioFormRuntimeRows, withoutRedactionMasks } from './draftCredentialGuard'
import { assertDraftHasNoInlineCredentials, clearScenarioAuthoringDraft, parseScenarioDraftCheckpoint, readScenarioDraftCheckpoint, saveScenarioAuthoringDraft, scenarioDraftTargetForDraft, type ScenarioAuthoringDraft, type ScenarioDraftTarget } from './scenarioAuthoringDraft'
import ScenarioRightRail, { type ScenarioFieldValueInfo } from './ScenarioRightRail'
import {
  defaultScenarioRightRailTab,
  parseSelectedScenarioField,
  readExplicitScenarioRightRailTab,
  readStoredScenarioRightRailOpen,
  resolveScenarioFieldFromEventTarget,
  RUNTIME_UNCATALOGED_FIELD_HELP,
  writeStoredScenarioRightRailOpen,
  writeStoredScenarioRightRailTab,
  type ConfiguredScenarioItem,
  type RuntimeViewHelpId,
  type ScenarioRightRailTab,
  type ScenarioRunHelpSection,
} from './scenarioContextualHelp'
import { RuntimeCompanionRailContext } from './runtime-settings/RuntimeCompanionRailContext'
import { runtimeFieldEffectiveDefault } from './runtime-settings/runtimeEffectiveDefaults'
import { catalogFieldDisplayValue, isWholeValueSensitiveCatalogField } from './runtime-settings/effectiveRuntimeConfigModel'
import { type SelectedSettingTarget } from './settingsHelpCatalog'
import { useSettingFieldSelection } from './useSettingFieldSelection'
import type { ScenarioDraftSummary } from '../types/scenarioDrafts'
import { scenarioScriptReadiness } from './scenarioScriptReadiness'
import { flushSync } from 'react-dom'
import { ApplicationRepository, DashboardAuthEffectiveAccessResource, DraftCapacityEstimate, GeneratorAssignmentSettings, GoalConfig, LoadModelSupportEntry, LoadModelTemplate, LoadModelValidationReport, LoadStageDraft, Release, RunArchiveReport, RuntimeSettingsOverride, ScenarioRuntimeSettingsDraft, ScenarioValidationContext, StoredScenario, StoredScript, SystemInventoryGenerator, TestSummary, TrafficProfileDeriveResponse } from '../types'
import { describeValidationContextChanges, scenarioValidationContextChanges, type ValidationStaleCause } from './scriptAuthoringSession'
import { type ScriptConfig } from '../types/scripts'
import { useApi } from '../hooks/useApi'
import { ApplicationContext } from '../hooks/applicationContext'
import { useProject } from '../hooks/useProject'
import { isEffectiveOperationAllowed } from '../utils/authAccessUtils'
import { getErrorMessage } from '../utils/errorUtils'
import { formatUpTo } from '../utils/numberFormat'
import { formatTimeCompact, isValidDurationInput, parseDurationToSeconds } from '../utils/timeUtils'
import './TestHub.css'
import './CreateTestModal.css'
import { formGroupsAsRun, formGroupsToSave, goalConfigFromForm, maxStageVUsers, scenarioDraftFromForm, scenarioDraftGroupFromForm, scenarioEstimateRequest, scenarioLoadPreview, scenarioTimelineGroups, scenarioUpsertPayload, storedScenarioAsRun } from './scenarioAssembly'
import { isEngineCategory, JOINT_EVIDENCE_DIMENSIONS, JOINT_EVIDENCE_MAX_DIMENSIONS, jointEvidenceIssue, jointPropertyCategory, jointPropertyCategoryLabel, promotedPropertyCategories, toggleJointEvidenceDimension } from './jointEvidenceModel'
import type { JointEvidenceProjection } from '../types/jointEvidence'
import TelemetryPolicySelect from './TelemetryPolicySelect'
import { telemetryPolicySaveIssue } from './telemetryAcceptanceChoice'
import { SortHeader } from './SortHeader'
import { SortIndicator } from './SortIndicator'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import WorkspaceCompanionRail from './ux/WorkspaceCompanionRail'
import ReturnBanner from './ux/ReturnBanner'
import { useWorkspaceCompanionRailState, useWorkspaceHelpSelection, type WorkspaceHelpTopicTarget } from './ux/workspaceCompanionRailState'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import ScenarioLibraryDetailsPanel from './ScenarioLibraryDetailsPanel'
import ExecutionPlanDetailsPanel, { type ExecutionPlanInspectionContext } from './ExecutionPlanDetailsPanel'
import { EXECUTION_PLANS_DEFAULT_HELP_TOPIC, getScenarioLibraryHelpTopic, SCENARIO_LIBRARY_DEFAULT_HELP_TOPIC } from './scenarioLibraryHelpCatalog'
import './ux/WorkspaceDataTable.css'
import { formatBrowserRuntimeSummary } from './browserRuntimeSummary'
import { buildRuntimeSettingsPayload } from './scenarioPayloadUtils'
import { readImportedJavaVMParameters } from './scriptEditorImportModel'
import GroupPlacementEditor from './GroupPlacementEditor'
import { isGroupPlacementInherited } from './assignmentLabels'
import { ALL_RUNTIME_SECTION_PROTOCOLS, effectiveRuntimeSection, effectiveRuntimeValue, formatReviewErrorHandling, formatReviewTiming, resolveRuntimeOverrideFields, runtimeBrowserSettings, runtimeOverrideRowFromDraft, scriptUsesWebSocketSteps } from './runtimeSettingsModel'
import { applyEffectiveRuntimeSettingsToGroupsWithReport, type RuntimeApplyReport } from './runtimeSettingsApply'
import { INHERIT_SCRIPT_VALUE } from './runtime-settings/inheritedScriptValueState'
import { adaptScenarioShapeDefaults, availableScenarioModelFamilies, BROWSER_DEFAULT_GROUP_VUSERS, DEFAULT_GROUP_VUSERS, shapeFamilyFor, type ScenarioModelFamilyId,buildClosedVUserPlan, buildScenarioModelPreview, buildScenarioShapeCatalog, buildShapeStages, buildSteppedRampPlan, formatModelTimeLabel, getScenarioShapePreset, isGuidedClosedVUserOwned, MAX_STEPPED_RAMP_STEPS, remapClosedRampDownHistory, remapGoalDrivenIndexedState, ScenarioModelPreview, ScenarioSeed, ScenarioShapePreset, ScenarioSourceMode, ScenarioWizardStep, shapeStageStrategyFor, validateStageTimeline } from './scenarioWizardUtils'
import ReplaceScenarioScriptsModal from './ReplaceScenarioScriptsModal'
import type { ClosedVUserConfig, ClosedVUserDefinition, GoalDrivenARTConfig, GoalDrivenConfig, GoalDrivenGroupDefinition, SteppedRampConfig, SteppedRampDefinition } from '../types/goals'
import { BaselineGroupOption, baselineGroupOptions, littlesLawVUsers } from './goalSizingUtils'
import DurationField from './DurationField'
import CreateTestGoalSettings from './CreateTestGoalSettings'
import TransactionResponseTimeSLASettings from './TransactionResponseTimeSLASettings'
import { collectScriptTransactionNames } from './scriptEditorRuntimeSettingsModel'
import { MAX_TRANSACTION_SLA_ENTRIES } from './scriptTransactionSlaModel'
import {
  allocateTransactionSlaGroupKey,
  allocateTransactionSlaGroupKeys,
  emptyTransactionSLADraftState,
  reconcileTransactionSLADraftState,
  resizeTransactionSlaGroupKeys,
  validateTransactionSLASettings,
  type SLAGroupOption,
  type TransactionSLADraftState,
} from './transactionSlaDraft'
import { hasGoalModeConfiguration, validateGoalConfig, validateTransactionResponseTimeSLAOverrides } from './goalConfigValidation'
import PageViewToggle from './PageViewToggle'
import { type NavPage } from './Sidebar'
import LibraryFederationControls from './LibraryFederationControls'
import { useLibraryFederation } from './useLibraryFederation'
import { shortLibraryHash } from './libraryFederationUtils'
import ReferenceKeyBadge from './ReferenceKeyBadge'
import StatusBadge from './StatusBadge'
import { ObjectInfoBadge, ScriptReadinessBadge } from './LibraryRowBadges'
import { peakVUsers } from './scenarioRowModels'
import { ScenarioNameMeta, ScenarioWorkloadSummary } from './ScenarioRowSummary'
import type { LibraryCatalogItem } from '../types/library'
import { invalidateDataPools, useDataPools } from './useDataPools'
import { scenarioNameCounts, scenarioNameKey } from './scenarioNames'
import SelectAllCheckbox from './SelectAllCheckbox'
import { useHasTopbarContributionProvider, useTopbarContribution } from '../hooks/TopbarContributionProvider'
import { clearScenarioBuilderDraft, hasScenarioBuilderProgress } from './scenarioBuilderDraft'
import AuthoringRevisionConflict from './AuthoringRevisionConflict'
import { authoringChangedPaths, reapplyAuthoringDraft } from '../utils/authoringRevision'
import { adoptableAfterBindingsSave, ScenarioChangedSinceObserved, scenarioBaselineFromRead, scenarioRevisionUnsupported, scenarioSaveNeedsReconciliation } from '../utils/scenarioAuthoringRevision'
import type { ScenarioAuthoringBaseline } from '../types/storedContent'
import { ApiError } from '../hooks/apiClient'
import { NavigationGuardRunnerContext, useNavigationGuard, useNavigationGuardRunner, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import { useModalDialog } from '../hooks/useModalDialog'
import { dialogBackdropProps } from './dialogBackdropProps'
import {
  clampGroupIntoObserverRoleSnapshot,
  clampVUsersForRole,
  maxSharedVUsersForRoles,
  enterDeviceObserverRoleSnapshot,
  leaveDeviceObserverRoleSnapshot,
  observerMaxVUsers,
  observerShapeSize,
  observerWithinShape,
  isObserverProtocol,
  isObserverScriptError,
  newGroupRoleForScript,
  maxVUsersForRole,
  DEVICE_OBSERVER_MAX_VUSERS,
  OBSERVER_MAX_VUSERS,
  remapIndexMapOnRemove,
  restoreObserverRoleSnapshot,
  scaleGroupStagesToPeak,
  validateAggregateVUserDemand,
  validateGroupExecutionEnvelope,
  type ObserverRoleClampSnapshot,
} from './observerGroupModel'
import { ScenarioScriptDetailsProvider, useScenarioScriptDetails } from './useScenarioScriptDetails'
import { useProjectLiveTables } from './useProjectLiveTables'
import { buildScenarioDataView, datasetKindsSummary } from './scenarioData/scenarioDataModel'
import { scriptEditorHref } from './assetLinks'
import { validateGeneratorAssignment } from './generatorAssignmentValidation'
import {
  scenarioScriptConflict,
  mergeCloneWithScriptSelections,
  assignmentFromForm,
  cloneAssignment,
  ensureScenarioGroups,
  replaceScenarioRuntimeDefaults,
  scenarioGroupWithRuntimeSettings,
  reseedScenarioGroups,
  runtimeSettingsFromForm,
  copiedMaskedCredentialNotice,
  clearedCopiedCredentialNotice,
  scenarioGroupWithoutMaskedCredentials,
  scriptChoiceClearedCredentialNotice,
  scenarioFormStateFromStoredScenario,
  seededScenarioRuntime,
  withAdaptedGoalBounds,
  withScenarioErrorHandlingFlag,
  scenarioErrorHandlingSelectValue,
  scenarioRuntimeSectionsReplacedBySeed,
  scenarioConstituentScriptsFingerprint,
  jsonArrayAfter,
  emptyScenarioForm,
  emptyScenarioGroup,
} from './scenarioFormModel'
import { requestSettingsFocus } from './settingsSectionLayout'
import { loadAllTestSummaries } from './testCatalogPagination'
import { scenarioSeedFromTemplate } from './scenarioTemplateSeed'
import { duplicateScenarioGroupNameIndexes, scenarioGroupNameAfterScriptSelection } from './scenarioGroupUtils'
import { boundedAllSettled } from '../utils/boundedAllSettled'
import { ScenarioCompositionTimeline, type CompositionTimelineGroup } from './ScenarioCompositionTimeline'
import TrafficProfileRunSettings from './TrafficProfileRunSettings'
import ConfiguredGeneratorChips from './ConfiguredGeneratorChips'
import { formatEstimate } from './generatorNames'
import { trafficProfileMappingForGroup } from './trafficProfilePreviewModel'
import { CSV_DRIVEN_SHAPE_ID, SINGLE_DEVICE_STAGES_NOTE, deviceCountText, deviceGroupsProblem, groupInitUnavailableNote, singleDeviceHeldStagesNote } from './deviceGroupModel'
import { useEffectiveInputs } from './useEffectiveInputs'
import { groupOverridesFor, normalizeGroupName, overrideCount } from './inputsModel'
import { type EffectiveInputsGroup, type EffectiveInputsIssue, type EffectiveInputsRequest, type EffectiveInputsResponse, type GroupParameterOverrides } from '../types/inputs'
import type { RunLoadProfilePreview } from './newTestRunModel'
import { formatDateTime as formatDisplayDateTime } from '../utils/dateTime'
import { retargetRecent } from '../desktop/desktopRecents'
import { savedScenarioBuilderHash } from './importScenario'
import ScenarioRuntimeRepairNotice from './ScenarioRuntimeRepairNotice'
import { draftScenarioStillGone, persistBuilderScenario, persistScenarioProjectDraft, projectDraftSaveConflict, restoreScenarioDraftBaseline, type GoneDraftScenario } from './scenarioAuthoringWorkflow'
import { AuthoringCreateNeedsNewIntent, forgetAuthoringCreateIntent, type AuthoringCreateIntent } from './authoringCreateIntent'
import type { ScenarioFormState, ScenarioFormGroup, ScenarioStartChoice } from '../types/scenarioAuthoring'

const ScriptsPage = lazy(() => import('./ScriptsPage'))
const LoadPlanChart = lazy(() => import('./LoadPlanChart'))
const RuntimeSettingsGroupEditor = lazy(() => import('./RuntimeSettingsGroupEditor'))
const ExecutionPlansPanel = lazy(() => import('./ExecutionPlansPanel'))
const TrafficProfileSourcePanel = lazy(() => import('./TrafficProfileSourcePanel'))
const CSVDrivenSourcePanel = lazy(() => import('./CSVDrivenSourcePanel'))
const InputsPanel = lazy(() => import('./InputsPanel'))
const ScenarioDataReview = lazy(() => import('./scenarioData/ScenarioDataReview'))
const SharedAssetsDialog = lazy(() => import('./SharedAssetsDialog'))
const ScenarioMonitorBindings = lazy(() => import('./ScenarioMonitorBindings'))
const MetricSlaScenarioEditor = lazy(() => import('./MetricSlaScenarioEditor'))
const NewTestReadiness = lazy(() => import('./NewTestReadiness'))

interface Props {
  applicationRepository?: ApplicationRepository | null
  testStatuses: Record<string, string>
  onSelectTest: (id: string) => void
  onOpenCommandCenter?: (id: string) => void
  onCreateTestFromScenario?: (scenarioId: string) => void
  onNavigate?: (page: NavPage) => void
  onScenarioViewChange?: (view: 'library' | 'builder' | 'inspect' | 'plans') => void
  onScenarioRouteChange?: (route: ScenarioAuthoringRouteState, options?: { replace?: boolean }) => void
  initialView?: 'library' | 'builder' | 'inspect' | 'plans'
  /** A scenario a link names, opened in the builder (at initialScenarioStep). */
  initialScenarioId?: string
  initialScenarioStep?: ScenarioWizardStep
  /** The Run settings tab a link names (with initialScenarioStep 'run'). */
  initialScenarioRunTab?: ScenarioRunTab
  /** A project scenario draft a link names, opened in the builder. */
  initialScenarioDraftId?: string
  returnTo?: string
  featurePolicySignal?: number
  onScriptWorkflowChange?: (active: boolean) => void
  effectiveAccessResources?: DashboardAuthEffectiveAccessResource[]
  effectiveAccessLoaded?: boolean
  effectiveAccessError?: boolean
  canCreateReleases?: boolean
}

const SCENARIO_SORT_FIELDS = ['updated_at', 'name', 'scripts', 'vusers', 'assignment', 'created_by', 'created_at', 'associated_releases', 'last_run_test_id', 'last_run_at', 'last_run_ended_at', 'result_count'] as const
type ScenarioSortField = (typeof SCENARIO_SORT_FIELDS)[number]
const ARCHIVE_STATES = ['active', 'archived', 'all'] as const
const SORT_DIRECTIONS = ['asc', 'desc'] as const
type ScriptLibrarySortField = 'name' | 'created_at' | 'last_run_at' | 'associated_scenarios' | 'associated_releases' | 'protocol'


// Workload shape backing the production traffic-profile workflow. Its domain
// feature gates the workflow's entry points and its analyze/derive endpoints.
const PRODUCTION_REPLAY_SHAPE_ID = 'production-replay'

const scenarioBaselineMissing = 'This draft has no current scenario baseline. Load the current baseline, review the differences and reapply your draft before saving.'

function disambiguatedFormGroupNames(groups: ScenarioFormGroup[]): string[] {
  const reserved = new Set(groups.map(group => normalizeGroupName(group.name)).filter(Boolean))
  const seen = new Set<string>()
  return groups.map((group, index) => {
    const trimmed = group.name.trim()
    if (!trimmed) return ''
    const normalized = normalizeGroupName(trimmed)
    if (!seen.has(normalized)) {
      seen.add(normalized)
      return trimmed
    }
    let suffix = index + 1
    let candidate = `${trimmed} (#${suffix})`
    while (reserved.has(normalizeGroupName(candidate)) || seen.has(normalizeGroupName(candidate))) {
      suffix += 1
      candidate = `${trimmed} (#${suffix})`
    }
    const candidateNorm = normalizeGroupName(candidate)
    reserved.add(candidateNorm)
    seen.add(candidateNorm)
    return candidate
  })
}

// A scenario save that needs reconciliation keeps the draft. current holds
// the reviewed latest scenario once the user loads it.
interface ScenarioConflictState {
  reason: string
  loading: boolean
  current: { baseline: ScenarioAuthoringBaseline; scenario: StoredScenario; form: ScenarioFormState } | null
}

/** A group's entry in the Runtime scope select: how many paths its own row overrides, or that it inherits all. */
function runtimeScopeGroupOptionLabel(name: string, runtimeSettings?: ScenarioRuntimeSettingsDraft): string {
  const row = runtimeOverrideRowFromDraft(runtimeSettings)
  const count = row ? resolveRuntimeOverrideFields(row).length : 0
  return count > 0 ? `${name} — ${count} override${count === 1 ? '' : 's'}` : `${name} — inherits all`
}

function steppedRampErrorSection(message: string): ScenarioSettingsSection {
  const separator = message.lastIndexOf(': ')
  const detail = (separator >= 0 ? message.slice(separator + 2) : message).toLowerCase()
  if (detail.includes('divide evenly')) return 'phases'
  if (detail.includes('starting load') || detail.includes('ending load') || detail.includes('load levels must')) return 'composition'
  return 'stages'
}

function closedVUserErrorSection(message: string): ScenarioSettingsSection {
  const separator = message.lastIndexOf(': ')
  const detail = (separator >= 0 ? message.slice(separator + 2) : message).toLowerCase()
  if (detail.includes('peak load') || detail.includes('peak vusers')) return 'composition'
  return 'phases'
}

function formatScenarioHelpRuntimeValue(value: unknown, unit?: string, emptyLabel = 'Inherited'): string {
  if (value === undefined || value === null || value === '') return emptyLabel
  if (typeof value === 'boolean') return value ? 'Enabled' : 'Disabled'
  if (Array.isArray(value)) return value.length === 0 ? 'Empty list' : `${value.length} item${value.length === 1 ? '' : 's'}`
  if (typeof value === 'object') return `${Object.keys(value as Record<string, unknown>).length} key${Object.keys(value as Record<string, unknown>).length === 1 ? '' : 's'}`
  if (typeof value === 'number') {
    const raw = String(value)
    if (unit === 'pct') return `${raw}%`
    return unit ? `${raw} ${unit}` : raw
  }
  return String(value)
}

function scenarioConflictReason(error: unknown): string {
  if (error instanceof ApiError && error.status === 412) return 'Another change was saved to this scenario after your draft was loaded. Load the current baseline, review the differences and reapply your draft.'
  if (error instanceof ApiError && error.status === 428) return 'This project requires revision-checked scenario saves. Load the current baseline before saving your draft.'
  return getErrorMessage(error, 'The save outcome could not be verified. Your draft is retained; load the current baseline before saving again.')
}

function scenarioShapeId(scenario: StoredScenario): string {
  return scenario.workload_shape_id || (scenario.traffic_profile ? PRODUCTION_REPLAY_SHAPE_ID : '')
}

function parseScenarioForm(serialized: string): ScenarioFormState | null {
  try { return serialized ? JSON.parse(serialized) as ScenarioFormState : null } catch { return null }
}
type RunSettingsTab = 'scenario' | ScenarioRunTab
type ScenarioSettingsSection = 'composition' | 'stages' | 'phases' | 'advanced'

const scenarioWizardSteps: Array<{ id: ScenarioWizardStep, label: string }> = [
  { id: 'scripts', label: 'Start' },
  { id: 'source', label: 'Model & shape' },
  { id: 'run', label: 'Run settings' },
  { id: 'data', label: 'Data' },
  { id: 'review', label: 'Review' },
]

const FORM_JSON_DEBOUNCE_MS = 250
const SCENARIO_AUTOSAVE_DELAY_MS = 1500

const RUN_SETTINGS_STEP_INDEX = scenarioWizardSteps.findIndex(step => step.id === 'run')

// Run settings is one level of tabs: the scenario's own sections, then the
// runtime and generator settings.
const runSettingsSections: Array<{ label: string; tab: RunSettingsTab; section?: ScenarioSettingsSection }> = [
  { label: 'Target load', tab: 'scenario', section: 'composition' },
  { label: 'Ramp pattern', tab: 'scenario', section: 'stages' },
  { label: 'Run phases', tab: 'scenario', section: 'phases' },
  { label: 'Advanced settings', tab: 'scenario', section: 'advanced' },
  // The scenario's runtime settings editor (scenario defaults and per-group
  // overrides of the scripts' runtime settings, by canonical group).
  { label: 'Runtime settings', tab: 'runtime' },
  // Per-group parameter overrides for this scenario.
  { label: 'Parameters', tab: 'parameters' },
  // Monitor bindings and criteria. Their editors stay mounted outside the step
  // (see the monitoring panel below the wizard step), so this tab has no
  // panel of its own here.
  { label: 'Monitoring', tab: 'monitoring' },
  { label: 'Controller/generator', tab: 'infrastructure' },
]

const MONITOR_BINDINGS_DETOUR_ERROR = 'Save or discard your monitor bindings in Run settings › Monitoring before opening the script editor.'

// The Run settings tab a route names, when it names the Run settings step;
// otherwise the scenario's own sections.
function routedRunSettingsTab(route: { initialScenarioStep?: ScenarioWizardStep; initialScenarioRunTab?: ScenarioRunTab }): RunSettingsTab {
  return (route.initialScenarioStep === 'run' && route.initialScenarioRunTab) || 'scenario'
}

function runSettingsTabId(item: { tab: RunSettingsTab; section?: ScenarioSettingsSection }) {
  return item.section ? `scenario-settings-${item.section}-tab` : `scenario-run-settings-${item.tab}-tab`
}

type LoadStageType = 'ramp_up' | 'hold' | 'ramp_down'

const DEFAULT_STEPPED_RAMP_DEFINITION: SteppedRampDefinition = {
  start_vusers: 0,
  end_vusers: 60,
  increment_by: 'step_count',
  step_count: 6,
  vusers_per_step: 10,
}

const DEFAULT_CLOSED_VUSER_DEFINITION: ClosedVUserDefinition = {
  peak_vusers: 5,
  ramp_up: '2m',
  sustain: '3m',
  ramp_down_enabled: false,
  ramp_down: '2m',
}

function cloneSteppedRampDefinition(value?: SteppedRampDefinition): SteppedRampDefinition {
  return { ...DEFAULT_STEPPED_RAMP_DEFINITION, ...(value || {}) }
}

function steppedRampGroupKey(_group: ScenarioFormGroup, index: number) {
  return `group_${index}`
}

function steppedRampDefinitionForGroup(config: SteppedRampConfig | undefined, group: ScenarioFormGroup, index: number) {
  return config?.groups?.[steppedRampGroupKey(group, index)] || config?.groups?.[group.name.trim()]
}

function closedVUserGroupKey(_group: ScenarioFormGroup, index: number) {
  return `group_${index}`
}

function closedVUserDefinitionFromGroup(group: ScenarioFormGroup, scenarioDuration: string): ClosedVUserDefinition {
  const rampStage = group.stages.find(stage => stage.type === 'ramp_up')
  const holdStage = group.stages.find(stage => stage.type === 'hold')
  const downStage = group.stages.find(stage => stage.type === 'ramp_down')
  const rampUp = rampStage?.duration || group.ramp_up || DEFAULT_CLOSED_VUSER_DEFINITION.ramp_up
  const rampDownEnabled = Boolean(downStage || group.ramp_down)
  const rampDown = downStage?.duration || group.ramp_down || rampUp
  const inferredSustainSeconds = Math.max(
    1,
    parseDurationToSeconds(scenarioDuration) - parseDurationToSeconds(rampUp) - (rampDownEnabled ? parseDurationToSeconds(rampDown) : 0),
  )
  return {
    peak_vusers: Math.max(1, Number(group.vusers) || DEFAULT_CLOSED_VUSER_DEFINITION.peak_vusers),
    ramp_up: rampUp,
    sustain: holdStage?.duration || formatTimeCompact(inferredSustainSeconds),
    ramp_down_enabled: rampDownEnabled,
    ramp_down: rampDown,
  }
}

function cloneClosedVUserDefinition(value?: ClosedVUserDefinition, fallback?: ClosedVUserDefinition): ClosedVUserDefinition {
  return { ...DEFAULT_CLOSED_VUSER_DEFINITION, ...(fallback || {}), ...(value || {}) }
}

function closedVUserDefinitionForGroup(config: ClosedVUserConfig | undefined, group: ScenarioFormGroup, index: number, scenarioDuration: string) {
  return config?.groups?.[closedVUserGroupKey(group, index)]
    || config?.groups?.[group.name.trim()]
    || closedVUserDefinitionFromGroup(group, scenarioDuration)
}

function goalDrivenGroupKey(index: number) {
  return `group_${index}`
}

function reconstructedGoalTarget(groups: ScenarioFormGroup[], index: number, totalTarget = 25) {
  const totalSeed = groups.reduce((sum, group) => sum + Math.max(0, Number(group.vusers) || 0), 0)
  if (totalSeed <= 0) return totalTarget / Math.max(1, groups.length)
  return totalTarget * Math.max(0, Number(groups[index]?.vusers) || 0) / totalSeed
}

/**
 * "1 overridden, 1 off · 2 scenario SLAs · 1 provider-pinned": what the scenario
 * itself sets. (The builder does not load the system defaults it inherits.)
 */
function scenarioMetricSlaSummary(config: GoalConfig['metric_slas'], pinnedCount: number): string {
  const choices = Object.values(config?.overrides ?? {}).map(metricSlaOverrideChoice)
  const off = choices.filter(choice => choice === 'off').length
  const overridden = choices.filter(choice => choice === 'override').length
  const defaultsPart = [overridden ? `${overridden} overridden` : '', off ? `${off} off` : ''].filter(Boolean).join(', ')
  const rest = metricSlaScenarioSummary(undefined, config, pinnedCount)
  return [defaultsPart ? `Defaults: ${defaultsPart}` : '', rest].filter(Boolean).join(' · ')
}

function scenarioFormWithGoalField<K extends keyof GoalConfig>(
  form: ScenarioFormState,
  field: K,
  value: GoalConfig[K],
): ScenarioFormState {
  const goal: GoalConfig = { ...(form.goal_config || {}) }
  if (value === undefined || value === null || value === '') {
    delete goal[field]
  } else {
    goal[field] = value as never
  }
  return {
    ...form,
    goal_config: Object.keys(goal).length > 0 ? goal : undefined,
  }
}

function scenarioSeedFromPreset(preset: ScenarioShapePreset): ScenarioSeed {
  return {
    duration: preset.duration,
    scenario_mode: preset.scenarioMode || 'vuser_driven',
    script_shakeout: preset.scriptShakeout,
    resource_baseline: preset.resourceBaseline,
    groups: preset.groups.map(group => ({
      name: group.name,
      vusers: maxStageVUsers(group.stages || []) || group.vusers,
      ramp_up: group.ramp_up,
      ramp_down: group.ramp_down,
      stages: group.stages,
    })),
    goal: preset.goal,
    pacing: preset.pacing,
    continue_on_error: preset.continueOnError,
    snapshot_on_error: preset.snapshotOnError,
  }
}

/**
 * A review line for pacing or think_time: the section the top layer resolves to through the shared
 * resolver (each partial layer contributes only the paths it lists, laid over the layers below),
 * or `inherits` when the top layer lists nothing inside it.
 */
function scenarioSeedFromForm(form: ScenarioFormState): ScenarioSeed {
  return {
    duration: form.duration,
    scenario_mode: form.scenario_mode,
    script_shakeout: form.script_shakeout,
    resource_baseline: form.resource_baseline,
    groups: form.groups.map(group => ({
      name: group.name,
      vusers: group.vusers,
      ramp_up: group.ramp_up,
      ramp_down: group.ramp_down,
      stages: group.stages,
      iterations: group.iterations,
    })),
    goal: goalConfigFromForm(form),
    // The current runtime defaults travel as the seed's runtime_settings, so a
    // re-seed keeps them; shape adaptation reads the pacing it may replace.
    pacing: effectiveRuntimeSection<ScenarioSeed['pacing']>('pacing', [form.runtime_settings]),
    runtime_settings: form.runtime_settings ? structuredClone(form.runtime_settings) : undefined,
  }
}

// A browser group starts lower than other groups. A group still at its
// script kind's default count (it cannot be told from one typed to match)
// moves to the other default when its script changes between a browser
// script and any other; any other count, or a staged group, stays.
function vusersForScriptGroup(group: Pick<ScenarioFormGroup, 'vusers' | 'stages'>, script: StoredScript, previousScript?: StoredScript) {
  if (group.stages.length > 0) return group.vusers
  const wasBrowser = previousScript?.protocol === 'browser'
  const isBrowser = script.protocol === 'browser'
  if (wasBrowser === isBrowser || group.vusers !== (wasBrowser ? BROWSER_DEFAULT_GROUP_VUSERS : DEFAULT_GROUP_VUSERS)) return group.vusers
  return isBrowser ? BROWSER_DEFAULT_GROUP_VUSERS : DEFAULT_GROUP_VUSERS
}

/** A traffic-profile target in its own unit: "12 TPS", "30 VUsers". */
function formatProfileLoad(value: number, runtimeTarget?: 'tps' | 'vusers') {
  return `${formatUpTo(value)} ${runtimeTarget === 'vusers' ? 'VUsers' : 'TPS'}`
}

/** The two error-handling defaults on the Advanced card: Inherit leaves each script's own
 *  setting (continue-on-error stays on unless a layer disables it), named as the runtime
 *  editors name the script's value. */
const ERROR_HANDLING_ASSURANCE_CARDS = [
  { flag: 'continue_on_error', title: runtimeConfigFieldLabel('error_handling.continue_on_error') ?? 'Continue iteration on action error', description: 'Keep collecting resilience evidence after request-level failures.', inheritLabel: 'Inherit (on unless a script disables it)' },
  { flag: 'snapshot_on_error', title: runtimeConfigFieldLabel('error_handling.snapshot_on_error') ?? 'Capture exchange snapshot on error', description: 'Preserve request/response context for failed actions.', inheritLabel: INHERIT_SCRIPT_VALUE },
] as const

function findScriptById(scripts: Map<string, StoredScript> | StoredScript[], scriptId?: string) {
  if (!scriptId) return undefined
  return scripts instanceof Map ? scripts.get(scriptId) : scripts.find(script => script.id === scriptId)
}

function createDefaultStages(vusers: number, rampUp = '2m', totalDuration = '5m', rampDown = '1m'): LoadStageDraft[] {
  const target = Number(vusers) || 10
  const totalSeconds = parseDurationToSeconds(totalDuration) || 300
  let rampUpSeconds = parseDurationToSeconds(rampUp) || Math.max(1, Math.round(totalSeconds * 0.3))
  let rampDownSeconds = parseDurationToSeconds(rampDown) || Math.max(1, Math.round(totalSeconds * 0.15))
  if (rampUpSeconds + rampDownSeconds >= totalSeconds) {
    rampUpSeconds = Math.max(1, Math.round(totalSeconds * 0.4))
    rampDownSeconds = Math.max(1, Math.round(totalSeconds * 0.2))
  }
  const holdSeconds = Math.max(1, totalSeconds - rampUpSeconds - rampDownSeconds)
  return [
    { name: 'Warmup', type: 'ramp_up', duration: formatTimeCompact(rampUpSeconds), target_vusers: target },
    { name: 'Steady', type: 'hold', duration: formatTimeCompact(holdSeconds), target_vusers: target },
    { name: 'Cooldown', type: 'ramp_down', duration: formatTimeCompact(rampDownSeconds), target_vusers: 1 },
  ]
}

function simpleRampFromStages(group: ScenarioFormGroup): Pick<ScenarioFormGroup, 'ramp_up' | 'ramp_down' | 'vusers'> {
  const firstRampUp = group.stages.find(stage => stage.type === 'ramp_up')?.duration || group.ramp_up
  const lastRampDown = [...group.stages].reverse().find(stage => stage.type === 'ramp_down')?.duration || group.ramp_down
  return {
    ramp_up: firstRampUp,
    ramp_down: lastRampDown,
    vusers: maxStageVUsers(group.stages) || group.vusers,
  }
}

function getLoadModelStatusClass(status?: string) {
  if (status === 'ready' || status === 'executed') return 'ready'
  if (status === 'blocked' || status === 'planned') return 'blocked'
  return 'needs-review'
}

function formatLoadModelDimension(value: string) {
  if (value === 'parameter_overrides') return 'Parameter overrides'
  return value.replace(/_/g, ' ').replace(/\b\w/g, char => char.toUpperCase())
}

// A load model's category (e.g. "throughput") as a chip reads it.
function loadModelCategoryLabel(category?: string) {
  if (category === 'vuser') return 'VUsers'
  const words = (category || '').replace(/[_-]+/g, ' ').trim()
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : ''
}

// Goal-Driven has one variant; its card says what it sets rather than
// repeating the model's name.
const GOAL_VARIANT_TITLE = 'Per-group throughput targets'
const GOAL_TARGETS_ACTION = 'Set throughput targets'

function shapeOptionTitle(option: { id: string; support: { name: string } }) {
  return shapeFamilyFor(option.id) === 'goal' ? GOAL_VARIANT_TITLE : option.support.name
}

function WorkloadShapeVisual({ entry }: { entry: LoadModelSupportEntry }) {
  const title = `${entry.name} workload shape`

  if (entry.id === 'open-arrival-rate') {
    return (
      <svg className="scenario-shape-visual" viewBox="0 0 120 62" role="img" aria-label={title}>
        <path className="scenario-shape-grid" d="M10 48H110M10 34H110M10 20H110" />
        <path className="scenario-shape-fill" d="M12 46L12 37L24 37L24 46L36 46L36 34L48 34L48 46L60 46L60 31L72 31L72 46L84 46L84 28L96 28L96 46Z" />
        <path className="scenario-shape-line" d="M12 40L108 28" />
        {[18, 34, 50, 66, 82, 98].map(x => <circle key={x} className="scenario-shape-marker" cx={x} cy={34 - (x - 18) * 0.12} r="2.8" />)}
      </svg>
    )
  }

  if (entry.id === 'stepped-ramp') {
    return (
      <svg className="scenario-shape-visual" viewBox="0 0 120 62" role="img" aria-label={title}>
        <path className="scenario-shape-grid" d="M10 48H110M10 34H110M10 20H110" />
        <path className="scenario-shape-fill" d="M12 50H30V40H48V30H66V20H84V38H108V50Z" />
        <path className="scenario-shape-line" d="M12 50H30V40H48V30H66V20H84V38H108" />
      </svg>
    )
  }

  if (entry.id === 'spike-rendezvous') {
    return (
      <svg className="scenario-shape-visual" viewBox="0 0 120 62" role="img" aria-label={title}>
        <path className="scenario-shape-grid" d="M10 48H110M10 34H110M10 20H110" />
        <path className="scenario-shape-event" d="M60 14V51" />
        <path className="scenario-shape-fill" d="M12 50H45L60 16L75 50H108V52H12Z" />
        <path className="scenario-shape-line" d="M12 50H45L60 16L75 50H108" />
      </svg>
    )
  }

  if (entry.id === 'soak') {
    return (
      <svg className="scenario-shape-visual" viewBox="0 0 120 62" role="img" aria-label={title}>
        <path className="scenario-shape-grid" d="M10 48H110M10 34H110M10 20H110" />
        <path className="scenario-shape-fill" d="M12 50L28 30H94L108 50V52H12Z" />
        <path className="scenario-shape-line" d="M12 50L28 30H94L108 50" />
      </svg>
    )
  }

  if (entry.id === 'stress') {
    return (
      <svg className="scenario-shape-visual" viewBox="0 0 120 62" role="img" aria-label={title}>
        <path className="scenario-shape-grid" d="M10 48H110M10 34H110M10 20H110" />
        <path className="scenario-shape-fill" d="M12 52L28 46L43 39L58 31L72 23L86 18L100 15L108 18V52Z" />
        <path className="scenario-shape-line" d="M12 52L28 46L43 39L58 31L72 23L86 18L100 15L108 18" />
      </svg>
    )
  }

  if (entry.id === PRODUCTION_REPLAY_SHAPE_ID) {
    return (
      <svg className="scenario-shape-visual" viewBox="0 0 120 62" role="img" aria-label={title}>
        <path className="scenario-shape-grid" d="M10 48H110M10 34H110M10 20H110" />
        <path className="scenario-shape-fill" d="M12 50C22 49 29 45 36 38C44 29 51 20 62 17C74 14 84 20 91 29C99 38 103 45 108 49V52H12Z" />
        <path className="scenario-shape-line" d="M12 50C22 49 29 45 36 38C44 29 51 20 62 17C74 14 84 20 91 29C99 38 103 45 108 49" />
      </svg>
    )
  }

  if (entry.id === 'goal-based') {
    return (
      <svg className="scenario-shape-visual" viewBox="0 0 120 62" role="img" aria-label={title}>
        <path className="scenario-shape-grid" d="M10 48H110M10 34H110M10 20H110" />
        <path className="scenario-shape-event" d="M12 24H108M12 43H108" />
        <path className="scenario-shape-line" d="M12 42C24 20 34 21 45 34S68 48 78 31S96 19 108 27" />
      </svg>
    )
  }

  if (entry.id === 'chaos-resilience') {
    return (
      <svg className="scenario-shape-visual" viewBox="0 0 120 62" role="img" aria-label={title}>
        <path className="scenario-shape-grid" d="M10 48H110M10 34H110M10 20H110" />
        <path className="scenario-shape-fill" d="M12 50L26 34H48L56 44L66 24L78 39L88 30L108 46V52H12Z" />
        <path className="scenario-shape-event" d="M55 15V51M78 15V51" />
        <path className="scenario-shape-line" d="M12 50L26 34H48L56 44L66 24L78 39L88 30L108 46" />
        <path className="scenario-shape-line-secondary" d="M16 40L34 40L42 30L50 45L62 31L72 45L84 33L104 33" />
      </svg>
    )
  }

  if (entry.id === 'mixed-protocol') {
    return (
      <svg className="scenario-shape-visual" viewBox="0 0 120 62" role="img" aria-label={title}>
        <path className="scenario-shape-grid" d="M10 48H110M10 34H110M10 20H110" />
        <path className="scenario-shape-fill" d="M12 50L24 38H96L108 50V52H12Z" />
        <path className="scenario-shape-line" d="M12 50L24 38H96L108 50" />
        <path className="scenario-shape-line-secondary" d="M12 52L32 44H86L108 52" />
      </svg>
    )
  }

  return (
    <svg className="scenario-shape-visual" viewBox="0 0 120 62" role="img" aria-label={title}>
      <path className="scenario-shape-grid" d="M10 48H110M10 34H110M10 20H110" />
      <path className="scenario-shape-fill" d="M12 50L30 28H92L108 46V52H12Z" />
      <path className="scenario-shape-line" d="M12 50L30 28H92L108 46" />
    </svg>
  )
}

function getScenarioSortValue(scenario: StoredScenario, field: ScenarioSortField): string | number {
  switch (field) {
    case 'updated_at':
      return new Date(scenario.updated_at || scenario.created_at || 0).getTime()
    case 'scripts':
      return (scenario.scripts || []).length
    case 'vusers':
      return peakVUsers(scenario)
    case 'assignment':
      return assignmentSummary(scenario.library_assignment).toLowerCase()
    case 'created_by':
      return formatActorSortValue(resolveCreatorAttribution(scenario.activity))
    case 'created_at':
      return getLibraryCreatedTimestamp(scenario.created_at, scenario.activity)
    case 'last_run_test_id':
      return (scenario.last_run_test_id || '').toLowerCase()
    case 'last_run_at':
      return new Date(scenario.last_run_at || 0).getTime()
    case 'last_run_ended_at':
      return new Date(scenario.last_run_ended_at || 0).getTime()
    case 'associated_releases':
      return (scenario.associated_releases || []).length
    case 'result_count':
      return scenario.result_count || 0
    case 'name':
    default:
      return (scenario.name || '').toLowerCase()
  }
}

function getRunSortValue(run: TestSummary, field: 'name' | 'status' | 'release_id' | 'run_by' | 'start_time' | 'duration'): string | number {
  if (field === 'start_time') {
    return new Date(run.start_time || run.created_at || 0).getTime()
  }
  if (field === 'run_by') {
    return formatActorSortValue(resolveRunByAttribution(run))
  }
  return String(run[field] || '').toLowerCase()
}

function formatDate(value?: string) {
  return value ? new Date(value).toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' }) : 'Never'
}

function formatDateTime(value?: string) {
  return formatDisplayDateTime(value)
}

function releaseList(scenario: StoredScenario) {
  const releases = scenario.associated_releases || []
  if (releases.length === 0) return 'None'
  return Array.from(new Set(releases.map(release => release.name))).join(', ')
}

function scenarioSearchText(scenario: StoredScenario) {
  return [
    scenario.name,
    scenario.ref_key,
    scenario.duration,
    scenario.last_run_test_id,
    scenario.assignment?.mode,
    assignmentSummary(scenario.library_assignment),
    ...(scenario.assignment?.selected_targets || []),
    ...(scenario.scripts || []).map(script => script.script_name || script.name || script.script_id),
    ...(scenario.associated_releases || []).map(release => release.name),
    formatBrowserRuntimeSummary(runtimeBrowserSettings(scenario.runtime_settings)),
    ...actorSearchTerms(resolveCreatorAttribution(scenario.activity)),
    ...actorSearchTerms(resolveLastEditorAttribution(scenario.activity)),
  ].filter(Boolean).join(' ').toLowerCase()
}

function uniqueValues(values: Array<string | undefined>) {
  return Array.from(new Set(values.map(value => value?.trim()).filter(Boolean) as string[]))
}

function scriptProtocols(script: StoredScript) {
  return uniqueValues([script.protocol || 'http'])
}

function associatedScenarioList(script: StoredScript) {
  const scenarios = script.associated_scenarios || []
  if (scenarios.length === 0) return 'No scenarios'
  return uniqueValues(scenarios.map(scenario => scenario.name || scenario.id)).join(', ')
}

function scriptLibrarySearchText(script: StoredScript) {
  return [
    script.id,
    script.name,
    ...scriptProtocols(script),
    script.version,
    script.created_at,
    script.last_run_at,
    formatDate(script.created_at),
    formatDate(script.last_run_at),
    formatDateTime(script.last_run_at),
    script.authoring_health?.status,
    ...(script.associated_scenarios || []).map(scenario => `${scenario.id} ${scenario.name}`),
    ...(script.associated_releases || []).map(release => release.name),
    ...(script.associated_releases || []).map(release => release.id),
    ...(script.scenario_run_releases || []).map(release => release.name),
  ].filter(Boolean).join(' ').toLowerCase()
}

function scriptReleaseNames(script: StoredScript): string[] {
  return uniqueValues([
    ...(script.library_assignment?.releases || []).map(release => release.name),
    ...(script.associated_releases || []).map(release => release.name),
  ].filter(Boolean))
}

function scriptReleaseList(script: StoredScript) {
  const releases = script.associated_releases || []
  if (releases.length === 0) return 'No releases yet'
  return uniqueValues(releases.map(release => release.name || release.id)).join(', ')
}

function formatScriptScenarioCount(script: StoredScript) {
  const count = script.scenario_count || 0
  return `${count} scenario${count === 1 ? '' : 's'}`
}

function getScriptLibrarySortValue(script: StoredScript, field: ScriptLibrarySortField): string | number {
  switch (field) {
    case 'created_at':
      return new Date(script.created_at || 0).getTime()
    case 'last_run_at':
      return new Date(script.last_run_at || 0).getTime()
    case 'associated_scenarios':
      return associatedScenarioList(script).toLowerCase()
    case 'associated_releases':
      return scriptReleaseList(script).toLowerCase()
    case 'protocol':
      return scriptProtocols(script).join(', ').toLowerCase()
    case 'name':
    default:
      return `${script.name || ''} ${script.id || ''}`.toLowerCase()
  }
}

function ScenarioModelPreviewPanel({
  model,
  runPlan,
  shapeLabel,
  dataLabel,
  validationStatus,
  compositionGroups,
  openEnded = false,
}: {
  model: ScenarioModelPreview
  /** The draft as New Test will run it: the VUser picture every page draws. */
  runPlan: RunLoadProfilePreview
  shapeLabel: string
  /** What the scenario's scripts read, by kind. */
  dataLabel: string
  validationStatus: string
  compositionGroups?: CompositionTimelineGroup[]
  /** The draft runs until its iterations finish, so it has no length to draw. */
  openEnded?: boolean
}) {
  const groupSeries = model.series.filter(series => series.kind === 'group')
  const tpsSeries = model.series.filter(series => series.kind === 'tps')
  const includesTps = tpsSeries.length > 0
  // A VUser plan is drawn from the run projection, so the builder, New Test,
  // Command Center and the results show one picture. A plan the goal
  // controller sizes at runtime has only its TPS targets to draw.
  // A draft with no load window (one that runs to its iterations) has no plan to draw.
  const vuserPlan = model.showVUsers && !openEnded && runPlan.steadySeconds > 0 && runPlan.points.length > 0 ? runPlan : undefined
  const chart = vuserPlan ? {
    points: vuserPlan.points,
    totalSeconds: vuserPlan.totalSeconds,
    groups: groupSeries.map((series, index) => ({ key: `group${index}`, label: series.label, color: series.color })),
    tps: vuserPlan.peakTps === undefined ? [] : [
      ...((vuserPlan.tpsGroupIndexes || []).length > 1 ? (vuserPlan.tpsGroupIndexes || []).map(index => ({ key: `group${index}Tps`, label: `${groupSeries[index]?.label || `Group ${index + 1}`} TPS`, color: groupSeries[index]?.color || 'var(--chart-1)' })) : []),
      { key: 'totalTps', label: model.series.find(series => series.key === 'totalTps')?.label || 'Target TPS', color: 'var(--warning)' },
    ],
    phases: vuserPlan,
  } : !model.showVUsers && includesTps ? {
    points: model.points.map(point => ({ ...Object.fromEntries(Object.entries(point).filter((entry): entry is [string, number] => typeof entry[1] === 'number')), second: point.elapsedSeconds })),
    totalSeconds: model.durationSeconds,
    groups: [],
    tps: tpsSeries.map(series => ({ key: series.key, label: series.label, color: series.color })),
    phases: undefined,
  } : undefined
  const peakVusers = vuserPlan ? vuserPlan.peakVUsers : model.peakVusers
  // The load window and the ramp-down, as the Duration field and ramp settings define them.
  const durationSeconds = vuserPlan ? vuserPlan.totalSeconds - vuserPlan.preBaselineSeconds - vuserPlan.postBaselineSeconds : model.durationSeconds
  // The figures of the plan drawn: the run projection's for a VUser plan.
  const stats = vuserPlan
    ? { peakTps: vuserPlan.peakTps, minTps: vuserPlan.minTps, averageTps: vuserPlan.averageTps, estimatedPeakVusers: vuserPlan.estimatedPeakVUsers, recommendedGenerators: vuserPlan.recommendedGenerators }
    : { peakTps: model.peakTps, minTps: model.minTps, averageTps: model.averageTps, estimatedPeakVusers: model.estimatedPeakVusers, recommendedGenerators: model.recommendedGenerators }
  const chartIncludesTps = (chart?.tps.length ?? 0) > 0
  const description = compositionGroups
    ? 'The load curve updates as you edit group timing and demand.'
    : vuserPlan
      ? (chartIncludesTps ? 'Planned TPS targets and VUsers over time, calculated from the current wizard draft.' : 'Planned VUsers over time by script group, calculated from the current wizard draft.')
      : model.showVUsers
        ? (openEnded ? 'Each group ramps as configured and runs until its VUsers finish their iterations.' : 'Planned VUsers over time by script group, once the draft has a duration.')
        : includesTps
          ? (model.estimatedPeakVusers !== undefined ? 'Planned adaptive TPS targets. VUser demand is controlled at runtime; the ART-backed VUser figure is a Little’s Law planning estimate.' : 'Planned adaptive TPS targets. VUser demand is determined by the goal controller at runtime.')
          : 'VUser demand is determined by the goal controller at runtime and cannot be modeled ahead of the run.'
  const emptyChartMessage = !model.showVUsers
    ? 'No deterministic load curve is available. The goal controller will determine VUser demand during execution.'
    : openEnded
      ? 'This scenario runs until every VUser finishes its iterations, so its length is not known before the run.'
      : 'Add a script group and a duration to see the load curve.'

  return (
    <section className={`scenario-model-preview-panel ${compositionGroups ? 'composition-preview' : ''}`}>
      <div className="scenario-model-preview-header">
        <div>
          <h4>{compositionGroups ? 'Live scenario preview' : 'Model preview'}</h4>
          <p>{description}</p>
        </div>
        <div className="scenario-model-summary">
          {model.showVUsers && <span><strong>{peakVusers}</strong> peak VUsers</span>}
          {stats.peakTps !== undefined && <span><strong>{formatUpTo(stats.peakTps)}</strong> peak TPS</span>}
          {stats.minTps !== undefined && <span><strong>{formatUpTo(stats.minTps)}</strong> minimum TPS</span>}
          {stats.averageTps !== undefined && <span><strong>{formatUpTo(stats.averageTps)}</strong> average TPS</span>}
          {stats.estimatedPeakVusers !== undefined && <span><strong>{stats.estimatedPeakVusers.toLocaleString()}</strong> estimated peak VUsers</span>}
          {stats.recommendedGenerators !== undefined && stats.recommendedGenerators > 0 && <span><strong>{stats.recommendedGenerators}</strong> recommended generators</span>}
          <span><strong>{formatModelTimeLabel(durationSeconds)}</strong> duration</span>
          <span><strong>{groupSeries.length}</strong> groups</span>
          <span>{shapeLabel}</span>
          <span>{dataLabel}</span>
          <span>{validationStatus}</span>
        </div>
      </div>
      {chart ? <div className="scenario-model-chart">
        <LazyLoadBoundary title="The load preview chart could not be loaded.">
          <Suspense fallback={<LoadingState what="load preview chart" inline />}>
            <LoadPlanChart label={compositionGroups ? 'Live scenario preview' : 'Model preview'} showVUsers={Boolean(vuserPlan)} height={compositionGroups ? 260 : 320} {...chart} />
          </Suspense>
        </LazyLoadBoundary>
      </div> : <div className="scenario-model-chart"><p className="scenario-shape-guidance">{emptyChartMessage}</p></div>}
      {compositionGroups && <div className="scenario-composition-summary" aria-label="Live group summary">
        {compositionGroups.map((group, index) => <div className="scenario-composition-summary-row" key={`${group.script_id || 'group'}-${index}`}>
          <span className="scenario-composition-summary-name"><i style={{ background: groupSeries[index]?.color || 'var(--accent)' }} />{group.name || `Group ${index + 1}`}</span>
          <span>{group.start_offset || '0s'} start</span>
          <strong>{group.device_count ? deviceCountText(group.device_count) : `${group.vusers} VUsers`}</strong>
        </div>)}
      </div>}
    </section>
  )
}

// Compared against the form to tell a blank builder from an edited one.
const blankScenarioFormJSON = JSON.stringify(emptyScenarioForm())

function TestHub({ onScriptWorkflowChange, applicationRepository, onSelectTest, onOpenCommandCenter, onCreateTestFromScenario, onNavigate, onScenarioViewChange, onScenarioRouteChange, initialView = 'library', initialScenarioId, initialScenarioStep, initialScenarioRunTab, initialScenarioDraftId, returnTo, featurePolicySignal = 0, effectiveAccessResources: effectiveAccessResourcesProp, effectiveAccessLoaded: effectiveAccessLoadedProp, effectiveAccessError: effectiveAccessErrorProp, canCreateReleases: canCreateReleasesProp }: Props) {
  const api = useApi()
  const { activeProject } = useProject()
  const activeProjectId = activeProject?.id
  const filterScope = `scenarios:${activeProject?.domain_id || ''}:${activeProjectId || ''}`
  const [engineDefaults, setEngineDefaults] = useState<ScriptConfig | undefined>(undefined)
  const [archiveState, setArchiveState] = useLibraryFilter<'active' | 'archived' | 'all'>(filterScope, 'archiveState', 'active', ARCHIVE_STATES)
  // Every saved scenario, archived or not, so a name check sees them all; the
  // library shows the ones its archive filter picks.
  const [allScenarios, setAllScenarios] = useState<StoredScenario[]>([])
  // The project whose scenarios have loaded, so an empty list before then is not an empty library.
  const [scenariosLoadedFor, setScenariosLoadedFor] = useState<string | null>(null)
  const scenarios = useMemo(
    () => archiveState === 'all' ? allScenarios : allScenarios.filter(scenario => Boolean(scenario.archived_at) === (archiveState === 'archived')),
    [allScenarios, archiveState],
  )
  const [scripts, setScripts] = useState<StoredScript[]>([])
  const scriptsById = useMemo(() => new Map(scripts.map(script => [script.id, script])), [scripts])
  const dataPoolsState = useDataPools(activeProjectId)
  const [loadModelTemplates, setLoadModelTemplates] = useState<LoadModelTemplate[]>([])
  const [loadModelSupportMatrix, setLoadModelSupportMatrix] = useState<LoadModelSupportEntry[]>([])
  const [selectedLoadModelTemplateId, setSelectedLoadModelTemplateId] = useState('')
  const [loadModelValidation, setLoadModelValidation] = useState<LoadModelValidationReport | null>(null)
  const [loadModelValidationLoading, setLoadModelValidationLoading] = useState(false)
  const [loadModelValidationError, setLoadModelValidationError] = useState('')
  const [validatedScenarioContext, setValidatedScenarioContext] = useState<ScenarioValidationContext | null>(null)
  const [observedScenarioContext, setObservedScenarioContext] = useState<ScenarioValidationContext | null>(null)
  const [constituentScriptsChangedSinceValidation, setConstituentScriptsChangedSinceValidation] = useState(false)
  const validatedScriptsFingerprintRef = useRef<string | null>(null)
  const scenarioProbeInFlightRef = useRef(false)
  const scenarioLastProbeAtRef = useRef(0)
  const scenarioProbeFailuresRef = useRef(0)
  const [showForm, setShowForm] = useState(initialView === 'builder')
  const [inspectingScenario, setInspectingScenario] = useState(initialView === 'inspect' && Boolean(initialScenarioId))
  const [showPlans, setShowPlans] = useState(initialView === 'plans')
  const resetBuilderToBlankRef = useRef<() => void>(() => undefined)
  const clearLocalBuilderStateRef = useRef<() => void>(() => undefined)
  const prevInitialViewRef = useRef(initialView)
  const prevInitialScenarioIdRef = useRef(initialScenarioId)
  const prevInitialScenarioDraftIdRef = useRef(initialScenarioDraftId)
  const [planSeedScenarioId, setPlanSeedScenarioId] = useState<string | null>(null)
  const [editingId, setEditingId] = useState<string | null>(null)
  // The durable baseline the edit form was loaded from, and a save's pending
  // reconciliation. Every conditioned save presents this baseline's tag.
  const [scenarioBaseline, setScenarioBaseline] = useState<ScenarioAuthoringBaseline | null>(null)
  const [scenarioConflict, setScenarioConflict] = useState<ScenarioConflictState | null>(null)
  const [openingScenarioId, setOpeningScenarioId] = useState('')
  const scenarioOpenGenerationRef = useRef(0)
  const originalShapeIdRef = useRef('')
  // The variant a model-family click picked on the author's behalf. Until the
  // author picks a variant or reaches Run settings, another family replaces it.
  const autoPickedShapeRef = useRef('')
  const wizardPanelRef = useRef<HTMLDivElement | null>(null)
  // Run settings' tab row scrolls when its column is too narrow; its ends say so.
  const [runTabsScroller, setRunTabsScroller] = useState<HTMLDivElement | null>(null)
  const runTabEdges = useScrollEdges(runTabsScroller)
  const [wizardStep, setWizardStep] = useState<ScenarioWizardStep>(() => (
    initialView === 'builder' && !initialScenarioId && !initialScenarioDraftId && initialScenarioStep
      ? initialScenarioStep
      : 'scripts'
  ))
  const [maxVisitedWizardIndex, setMaxVisitedWizardIndex] = useState(0)
  // The step a link (or a reload of one) opened a blank builder at. Reaching
  // it was the link's doing, not the author's: only steps visited past it
  // count as progress, so a reload at Review with nothing entered is not
  // unsaved work.
  const [linkedWizardIndex, setLinkedWizardIndex] = useState(() => (
    initialView === 'builder' && !initialScenarioId && !initialScenarioDraftId && initialScenarioStep
      ? Math.max(0, scenarioWizardSteps.findIndex(step => step.id === initialScenarioStep))
      : 0
  ))
  const hasTopbarContributionProvider = useHasTopbarContributionProvider()
  const navigationRunner = useNavigationGuardRunner()
  const { runGuarded } = navigationRunner
  const [scenarioSourceMode, setScenarioSourceMode] = useState<ScenarioSourceMode>('shape')
  const [scenarioStartChoice, setScenarioStartChoice] = useState<ScenarioStartChoice>('')
  const [scenarioCloneQuery, setScenarioCloneQuery] = useState('')
  const [selectedCloneScenarioId, setSelectedCloneScenarioId] = useState('')
  // A family clicked before one of its shapes is applied. Once a model is applied the
  // highlighted family is derived from it, so this is cleared on every model change.
  const [modelFamilyChoice, setModelFamilyChoice] = useState<ScenarioModelFamilyId | ''>('')
  const [pendingCloneScenario, setPendingCloneScenario] = useState<StoredScenario | null>(null)
  // Step 1 is a fork: build a new scenario from scripts, or copy a saved scenario.
  const [scenarioStartPath, setScenarioStartPath] = useState<'new' | 'copy'>('new')
  const [selectedShapeId, setSelectedShapeId] = useState('')
  const [prerequisiteScript, setPrerequisiteScript] = useState<'start-new' | 'source' | null>(null)
  const [authoringDraft, setAuthoringDraft] = useState<ScenarioAuthoringDraft | null>(() => readScenarioDraftCheckpoint(activeProjectId || ''))
  const checkpointBaselineRef = useRef('')
  const activeCheckpointSavedAtRef = useRef('')
  const checkpointTargetRef = useRef<ScenarioDraftTarget>('new')
  const [rightRailOpen, setRightRailOpen] = useState<boolean>(() => readStoredScenarioRightRailOpen())
  const hasExplicitRailTabRef = useRef<boolean>(Boolean(readExplicitScenarioRightRailTab()))
  const [rightRailTab, setRightRailTab] = useState<ScenarioRightRailTab>(
    () => readExplicitScenarioRightRailTab() ?? defaultScenarioRightRailTab(wizardStep, 'composition', false),
  )
  const [runtimeActiveView, setRuntimeActiveView] = useState<RuntimeViewHelpId>('summary')
  const prevRuntimeViewRef = useRef<RuntimeViewHelpId>('summary')
  const [selectedScenarioField, setSelectedScenarioField] = useState<SelectedSettingTarget | null>(null)
  const handleSelectScenarioField = useCallback((target: SelectedSettingTarget) => {
    setSelectedScenarioField(prev => (
      prev?.key === target.key && prev?.rowIndex === target.rowIndex ? prev : target
    ))
  }, [])
  const handleRuntimeActiveViewChange = useCallback((nextView: RuntimeViewHelpId) => {
    setRuntimeActiveView(nextView)
    if (nextView !== prevRuntimeViewRef.current) {
      prevRuntimeViewRef.current = nextView
      setSelectedScenarioField(null)
    }
  }, [])
  const { callbackRef: scenarioMainCallbackRef } = useSettingFieldSelection(
    handleSelectScenarioField,
    '',
    resolveScenarioFieldFromEventTarget,
  )
  const setScenarioMainRef = useCallback((node: HTMLDivElement | null) => {
    wizardPanelRef.current = node
    scenarioMainCallbackRef(node)
  }, [scenarioMainCallbackRef])
  const [trafficSourceDirty, setTrafficSourceDirty] = useState(false)
  const [csvSourceDirty, setCsvSourceDirty] = useState(false)
  const [monitorBindingsDirty, setMonitorBindingsDirty] = useState(false)
  const [visitedMonitorBindingsKey, setVisitedMonitorBindingsKey] = useState('')
  const [expandedPlacementGroups, setExpandedPlacementGroups] = useState<Set<number>>(() => new Set())
  const [frozenVUserSliderMax, setFrozenVUserSliderMax] = useState<number | null>(null)
  const observerRoleSnapshotsRef = useRef(new Map<number, ObserverRoleClampSnapshot<LoadStageDraft>>())
  const [inspectedStoredScenario, setInspectedStoredScenario] = useState<StoredScenario | null>(null)
  // Set when the current browser checkpoint was written by autosave rather
  // than by an explicit Save draft, so Discard can undo only autosaves.
  const autosaveSavedAtRef = useRef('')
  // The checkpoint the first autosave replaced (a resumed or explicitly saved
  // draft of this same work), restored when the builder work is discarded.
  const autosaveReplacedRef = useRef<ScenarioAuthoringDraft | null>(null)
  const buildBrowserDraftRef = useRef<(() => ScenarioAuthoringDraft) | null>(null)
  const saveAuthoringRef = useRef<(options?: { syncRoute?: boolean }) => Promise<boolean>>(async () => false)
  // Drafts saved to the project: the library lists them; the builder's own
  // (opened or saved in this session) is updated by its next Save.
  const [loadedProjectDrafts, setLoadedProjectDrafts] = useState<{ projectId: string; drafts: ScenarioDraftSummary[] }>({ projectId: '', drafts: [] })
  // Another project's drafts are never shown while this project's load.
  const projectDrafts = loadedProjectDrafts.projectId === activeProjectId ? loadedProjectDrafts.drafts : []
  // savedFingerprint is the builder state the project holds ('' when unknown).
  const projectDraftRef = useRef<{ id: string; revision: number; savedFingerprint: string } | null>(null)
  // The scenario a draft save found deleted: the next save of that draft, in
  // the same builder session and project, keeps it without the scenario. A
  // new session, project or scenario starts clean.
  const draftScenarioGoneRef = useRef<GoneDraftScenario | null>(null)
  const projectDraftsGenerationRef = useRef(0)
  const [openingDraftId, setOpeningDraftId] = useState('')
  const openProjectDraftGenerationRef = useRef(0)
  const openingScenarioIdRef = useRef('')
  const openingDraftIdRef = useRef('')
  const currentRouteTargetRef = useRef({ initialView, initialScenarioId, initialScenarioDraftId, initialScenarioStep, initialScenarioRunTab, activeProjectId })
  currentRouteTargetRef.current = { initialView, initialScenarioId, initialScenarioDraftId, initialScenarioStep, initialScenarioRunTab, activeProjectId }
  // Read when a route is emitted, so a Run settings route names its tab.
  const runSettingsTabRef = useRef<RunSettingsTab>(routedRunSettingsTab(currentRouteTargetRef.current))
  // Advances whenever the builder starts other work, so a reply to a request
  // made for earlier work does not attach to it.
  const builderSessionRef = useRef(0)
  // The new scenario's create intent (AUTH-1), checkpointed with the draft.
  const createIntentRef = useRef<AuthoringCreateIntent | null>(null)
  const createIntentFreshRef = useRef(false)
  const writeOwnCheckpointRef = useRef<() => void>(() => undefined)
  // The error that refused the draft's create key for good; Save as new is
  // offered with that error only.
  const [createNeedsNewIntent, setCreateNeedsNewIntent] = useState('')
  const [form, setForm] = useState<ScenarioFormState>(() => emptyScenarioForm())
  const cleanFormRef = useRef<ScenarioFormState>(form)
  const [settledFormSnapshot, setSettledFormSnapshot] = useState<{ form: ScenarioFormState; json: string }>(() => ({
    form,
    json: JSON.stringify(form),
  }))
  const formJsonPending = settledFormSnapshot.form !== form
  const formJson = settledFormSnapshot.json
  const settledFormSnapshotRef = useRef(settledFormSnapshot)
  settledFormSnapshotRef.current = settledFormSnapshot
  useEffect(() => {
    if (!formJsonPending) return undefined
    const timer = window.setTimeout(() => {
      const next = { form, json: JSON.stringify(form) }
      settledFormSnapshotRef.current = next
      setSettledFormSnapshot(next)
    }, FORM_JSON_DEBOUNCE_MS)
    return () => window.clearTimeout(timer)
  }, [form, formJsonPending])
  const flushFormJson = useCallback(() => {
    const currentForm = currentDraftRef.current.form
    if (settledFormSnapshotRef.current.form === currentForm) {
      return settledFormSnapshotRef.current.json
    }
    const json = JSON.stringify(currentForm)
    const next = { form: currentForm, json }
    settledFormSnapshotRef.current = next
    setSettledFormSnapshot(next)
    return json
  }, [])
  // Advances whenever another form is loaded into the builder (another
  // scenario, a resumed draft, a reset), so a worksheet calibration probe
  // started for one form never writes its receipts into the next.
  const calibrationFormGenerationRef = useRef(0)
  const [calibrationFormGeneration, setCalibrationFormGeneration] = useState(0)
  const applyLoadedForm = useCallback((nextForm: ScenarioFormState, serialized?: string) => {
    calibrationFormGenerationRef.current += 1
    setCalibrationFormGeneration(calibrationFormGenerationRef.current)
    cleanFormRef.current = nextForm
    setForm(nextForm)
    const nextSnapshot = { form: nextForm, json: serialized ?? JSON.stringify(nextForm) }
    settledFormSnapshotRef.current = nextSnapshot
    setSettledFormSnapshot(nextSnapshot)
  }, [])
  // Reloads a telemetry policy select after a save check found its list stale.
  const [telemetryPolicyRefresh, setTelemetryPolicyRefresh] = useState(0)
  const [telemetryBudgetPolicyRefresh, setTelemetryBudgetPolicyRefresh] = useState(0)
  // Ends a save-time policy read when the builder closes or the hub unmounts;
  // the save it guarded is then dropped, never sent unchecked.
  const telemetryPolicyCheckAbortRef = useRef<AbortController | null>(null)
  useEffect(() => () => telemetryPolicyCheckAbortRef.current?.abort(), [])
  useEffect(() => {
    if (!showForm) telemetryPolicyCheckAbortRef.current?.abort()
  }, [showForm])
  const currentDraftRef = useRef({ form, activeProjectId, showForm })
  currentDraftRef.current = { form, activeProjectId, showForm }
  const markWizardStepVisited = useCallback((stepId: ScenarioWizardStep) => {
    const stepIndex = scenarioWizardSteps.findIndex(step => step.id === stepId)
    if (stepIndex >= 0) {
      setMaxVisitedWizardIndex(current => Math.max(current, stepIndex))
    }
  }, [])
  const onScenarioViewChangeRef = useRef(onScenarioViewChange)
  onScenarioViewChangeRef.current = onScenarioViewChange
  const onScenarioRouteChangeRef = useRef(onScenarioRouteChange)
  onScenarioRouteChangeRef.current = onScenarioRouteChange
  const currentBuilderStateRef = useRef({ showForm, editingId, wizardStep })
  currentBuilderStateRef.current = { showForm, editingId, wizardStep }
  useEffect(() => {
    const prev = prevInitialViewRef.current
    const prevScenarioId = prevInitialScenarioIdRef.current
    const prevDraftId = prevInitialScenarioDraftIdRef.current
    prevInitialViewRef.current = initialView
    prevInitialScenarioIdRef.current = initialScenarioId
    prevInitialScenarioDraftIdRef.current = initialScenarioDraftId
    const departedScenario = Boolean(prevScenarioId) && prevScenarioId !== initialScenarioId
    const departedDraft = Boolean(prevDraftId) && prevDraftId !== initialScenarioDraftId
    const stillBoundToDepartingTarget =
      (departedScenario && (
        currentBuilderStateRef.current.editingId === prevScenarioId ||
        openingScenarioIdRef.current === prevScenarioId
      )) ||
      (departedDraft && (
        projectDraftRef.current?.id === prevDraftId ||
        openingDraftIdRef.current === prevDraftId
      ))
    if (prev === 'builder' && initialView !== 'builder') {
      resetBuilderToBlankRef.current()
    } else if (prev === 'inspect' && initialView !== 'inspect') {
      resetBuilderToBlankRef.current()
    } else if (initialView === 'builder' && stillBoundToDepartingTarget) {
      if (!initialScenarioId && !initialScenarioDraftId) {
        resetBuilderToBlankRef.current()
      } else {
        if (departedScenario) {
          scenarioOpenGenerationRef.current += 1
          openingScenarioIdRef.current = ''
          setOpeningScenarioId('')
        }
        if (departedDraft) {
          openProjectDraftGenerationRef.current += 1
          openingDraftIdRef.current = ''
          setOpeningDraftId('')
        }
      }
    }
    setShowForm(initialView === 'builder')
    setInspectingScenario(initialView === 'inspect' && Boolean(initialScenarioId))
    setShowPlans(initialView === 'plans')
  }, [initialScenarioDraftId, initialScenarioId, initialView])
  const emitScenarioRoute = useCallback((route: ScenarioAuthoringRouteState, options?: { replace?: boolean; notifyViewChange?: boolean }) => {
    const runTab = runSettingsTabRef.current
    onScenarioRouteChangeRef.current?.(route.view === 'builder' && route.scenarioStep === 'run' && runTab !== 'scenario' ? { ...route, scenarioRunTab: runTab } : route, options)
    if (options?.notifyViewChange) {
      onScenarioViewChangeRef.current?.(route.view)
    }
  }, [])
  const deepLinkBlockedRef = useRef(false)
  const setWizardStepAndRoute = useCallback((nextStep: ScenarioWizardStep) => {
    if (deepLinkBlockedRef.current) return
    setWizardStep(nextStep)
    const { showForm: formOpen, editingId: activeScenarioId } = currentBuilderStateRef.current
    if (formOpen) {
      emitScenarioRoute({
        view: 'builder',
        ...(projectDraftRef.current?.id
          ? { scenarioDraftId: projectDraftRef.current.id }
          : activeScenarioId
            ? { scenarioId: activeScenarioId }
            : {}),
        scenarioStep: nextStep,
      })
    }
  }, [emitScenarioRoute])
  const prevInitialScenarioStepRef = useRef(initialScenarioStep)
  useEffect(() => {
    const prevStep = prevInitialScenarioStepRef.current
    prevInitialScenarioStepRef.current = initialScenarioStep
    if (initialView === 'builder' && !initialScenarioId && !initialScenarioDraftId) {
      if (initialScenarioStep) {
        markWizardStepVisited(initialScenarioStep)
        setWizardStep(initialScenarioStep)
      } else if (prevStep && prevStep !== 'scripts') {
        setWizardStep('scripts')
      }
    }
  }, [initialScenarioDraftId, initialScenarioId, initialScenarioStep, initialView, markWizardStepVisited])
  const [error, setError] = useState('')
  // The detour refusal is moot once the bindings are saved or discarded.
  useEffect(() => {
    if (!monitorBindingsDirty) setError(current => current === MONITOR_BINDINGS_DETOUR_ERROR ? '' : current)
  }, [monitorBindingsDirty])
  // Metric SLAs and provider-pinned ones are validated purely from the form, so
  // their editor may unmount with its tab without losing an error.
  const metricSlaGoalDraft = form.goal_config?.metric_slas
  const monitorRulesGoalDraft = form.goal_config?.monitor_rules
  const monitorEditorError = useMemo(
    () => validateGoalConfig({ metric_slas: metricSlaGoalDraft, monitor_rules: monitorRulesGoalDraft }) || '',
    [metricSlaGoalDraft, monitorRulesGoalDraft],
  )
  const [slaDraftState, setSlaDraftState] = useState<TransactionSLADraftState>(emptyTransactionSLADraftState)
  const [slaGroupKeys, setSlaGroupKeys] = useState<string[]>(() => allocateTransactionSlaGroupKeys(1))
  const [savePending, setSavePending] = useState(false)
  const savingRef = useRef(false)
  const [savedNotice, setSavedNotice] = useState('')
  const [inputsNotice, setInputsNotice] = useState('')
  const [savedInputWarnings, setSavedInputWarnings] = useState<EffectiveInputsIssue[]>([])
  // Why the last browser checkpoint was not written (typed credentials, storage).
  const [autosaveSkipped, setAutosaveSkipped] = useState('')
  // A starter template whose runtime settings would replace authored scenario defaults, held until
  // the author confirms (Keep current defaults leaves the form as it is).
  const [pendingTemplateReplace, setPendingTemplateReplace] = useState<{ templateId: string; name: string; sections: string[] } | null>(null)
  const [runtimeScope, setRuntimeScope] = useState('defaults')
  // The in-builder script detour; a target opens the script's data tab on a dataset or parameter.
  const [scriptDetour, setScriptDetour] = useState<{ scriptId: string; dataSource?: string; parameter?: string } | null>(null)
  const reviewScriptId = scriptDetour?.scriptId ?? null
  const openScriptDetour = useCallback((target: { scriptId: string; dataSource?: string; parameter?: string }) => setScriptDetour(target), [])
  useEffect(() => {
    onScriptWorkflowChange?.(Boolean(prerequisiteScript || reviewScriptId))
    return () => onScriptWorkflowChange?.(false)
  }, [onScriptWorkflowChange, prerequisiteScript, reviewScriptId])
  const errorRef = useRef<HTMLDivElement>(null)
  useEffect(() => { if (error) errorRef.current?.focus() }, [error])
  const [scenarioQuery, setScenarioQuery] = useLibraryFilter<string>(filterScope, 'query', '')
  const [assignedApplicationFilter, setAssignedApplicationFilter] = useLibraryFilter<string>(filterScope, 'assignedApplication', 'all')
  const [assignedReleaseFilter, setAssignedReleaseFilter] = useLibraryFilter<string>(filterScope, 'assignedRelease', 'all')
  const [scenarioReleaseFilter, setScenarioReleaseFilter] = useLibraryFilter<string>(filterScope, 'release', 'all')
  const [scriptLibraryQuery, setScriptLibraryQuery] = useState('')
  const [scriptReleaseFilter, setScriptReleaseFilter] = useState('all')
  const applicationContext = useContext(ApplicationContext)
  const [scenarioReleaseId, setScenarioReleaseId] = useState('')
  const [loadedScenarioReleaseLabel, setLoadedScenarioReleaseLabel] = useState('')
  // The release the picker showed when the builder loaded this scenario. A save
  // changes the scenario's release assignment only when the picker differs from it.
  const scenarioReleaseLoadedRef = useRef('')
  const [newScenarioReleaseName, setNewScenarioReleaseName] = useState('')
  const [scenarioReleaseCreating, setScenarioReleaseCreating] = useState(false)
  const [scriptReadinessFilter, setScriptReadinessFilter] = useState('all')
  const [scriptProtocolFilter, setScriptProtocolFilter] = useState('all')
  const [pickedScriptIds, setPickedScriptIds] = useState<string[]>([])
  const [scriptLibrarySortField, setScriptLibrarySortField] = useState<ScriptLibrarySortField>('name')
  const [scriptLibrarySortDirection, setScriptLibrarySortDirection] = useState<'asc' | 'desc'>('asc')
  const [scriptSelectionTargetIndex, setScriptSelectionTargetIndex] = useState<number | null>(null)
  // Sort is kept with the library filters so returning from a scenario or a
  // reload shows the same ordering.
  const [sortField, setSortField] = useLibraryFilter<ScenarioSortField>(filterScope, 'sortField', 'updated_at', SCENARIO_SORT_FIELDS)
  const [sortDirection, setSortDirection] = useLibraryFilter<'asc' | 'desc'>(filterScope, 'sortDirection', 'desc', SORT_DIRECTIONS)
  const libraryRailState = useWorkspaceCompanionRailState('apexload.scenarioLibrary')
  const plansRailState = useWorkspaceCompanionRailState('apexload.executionPlans')
  const inspectRailState = useWorkspaceCompanionRailState('apexload.scenarioInspect')
  const [inspectedScenarioId, setInspectedScenarioId] = useState<string | null>(null)
  const [inspectedRemoteKey, setInspectedRemoteKey] = useState<string | null>(null)
  const [inspectedPlanContext, setInspectedPlanContext] = useState<ExecutionPlanInspectionContext | null>(null)
  const [selectedLibraryHelpTarget, setSelectedLibraryHelpTarget] = useState<WorkspaceHelpTopicTarget | null>(null)
  const { callbackRef: libraryCompanionHelpRef } = useWorkspaceHelpSelection(setSelectedLibraryHelpTarget)
  const scenarioTableScrollRef = useRef<HTMLDivElement | null>(null)
  const scenarioTableViewportRef = useViewportMaxHeight({
    maxHeightProperty: '--workspace-table-max-height',
    minWidthPx: 0,
    bottomGapPx: 36,
    minHeightPx: 220,
  })
  const setScenarioTableWrapRef = useCallback((node: HTMLDivElement | null) => {
    scenarioTableScrollRef.current = node
    scenarioTableViewportRef(node)
  }, [scenarioTableViewportRef])
  const scenarioRunHistory = useScenarioRunHistory(activeProjectId)
  const [innerSortField, setInnerSortField] = useState<'name' | 'status' | 'release_id' | 'run_by' | 'start_time' | 'duration'>('start_time')
  const [innerSortDirection, setInnerSortDirection] = useState<'asc' | 'desc'>('desc')
  const [draftEstimate, setDraftEstimate] = useState<DraftCapacityEstimate | null>(null)
  const [estimateLoading, setEstimateLoading] = useState(false)
  const [estimateError, setEstimateError] = useState('')
  const [generatorInventory, setGeneratorInventory] = useState<SystemInventoryGenerator[]>([])
  const [selectedScenarioIds, setSelectedScenarioIds] = useState<Set<string>>(new Set())
  const [assignmentScenarios, setAssignmentScenarios] = useState<StoredScenario[] | null>(null)
  const [assigningScenarioIds, setAssigningScenarioIds] = useState<Set<string>>(new Set())
  const [assignmentNotice, setAssignmentNotice] = useState('')
  const [deletingScenarioIds, setDeletingScenarioIds] = useState<Set<string>>(new Set())
  // Goal-Driven worksheet: completed-baseline import for per-group ART.
  const [goalBaselineTests, setGoalBaselineTests] = useState<TestSummary[]>([])
  const [goalBaselineId, setGoalBaselineId] = useState('')
  const [goalBaselineReports, setGoalBaselineReports] = useState<Record<string, RunArchiveReport>>({})
  const [goalBaselineLoadingId, setGoalBaselineLoadingId] = useState('')
  const [goalSizingError, setGoalSizingError] = useState('')
  const [goalArtModes, setGoalArtModes] = useState<Record<string, 'manual' | 'baseline'>>({})
  const [goalArtUnits, setGoalArtUnits] = useState<Record<string, 'ms' | 's'>>({})
  const [fetchedAuthAccessResources, setFetchedAuthAccessResources] = useState<DashboardAuthEffectiveAccessResource[]>([])
  const [fetchedEffectiveAccessLoaded, setFetchedEffectiveAccessLoaded] = useState(false)
  const hasParentEffectiveAccess = effectiveAccessResourcesProp !== undefined || effectiveAccessLoadedProp !== undefined || Boolean(effectiveAccessErrorProp)
  const effectiveAuthAccessResources = effectiveAccessResourcesProp ?? fetchedAuthAccessResources
  const effectiveAccessLoaded = hasParentEffectiveAccess
    ? (effectiveAccessLoadedProp ?? Boolean(effectiveAccessErrorProp))
    : fetchedEffectiveAccessLoaded
  const [stageGroupIndex, setStageGroupIndex] = useState(0)
  const [runtimeGroupIndex, setRuntimeGroupIndex] = useState(0)
  const [runSettingsTab, setRunSettingsTab] = useState<RunSettingsTab>(() => runSettingsTabRef.current)
  const chooseRunSettingsTab = useCallback((tab: RunSettingsTab) => {
    runSettingsTabRef.current = tab
    setRunSettingsTab(tab)
  }, [])
  // A new scenario's builder link (no scenario or draft named) may name its
  // Run settings tab too, including on Back/Forward within the builder.
  useEffect(() => {
    if (initialView === 'builder' && !initialScenarioId && !initialScenarioDraftId && initialScenarioStep === 'run') chooseRunSettingsTab(routedRunSettingsTab(currentRouteTargetRef.current))
  }, [chooseRunSettingsTab, initialScenarioDraftId, initialScenarioId, initialScenarioRunTab, initialScenarioStep, initialView])
  const [scenarioSettingsSection, setScenarioSettingsSection] = useState<ScenarioSettingsSection>('composition')
  const scriptLibraryDialogRef = useRef<HTMLDivElement | null>(null)
  const scriptLibrarySearchRef = useRef<HTMLInputElement | null>(null)
  const scriptGroupRefs = useRef<Array<HTMLDivElement | null>>([])
  const editingBaselineFormRef = useRef('')
  // The tag a resumed edit recorded, kept until a baseline is adopted or the
  // edit is replaced, so a re-checkpoint while blocked still carries it.
  const resumedBaselineTagRef = useRef('')
  // The update time of the scenario body the edit baseline was built from: a
  // checkpoint without a tag records it, never a later list row's.
  const editingBaselineUpdatedAtRef = useRef('')
  const closedRampDownEnabledOnceRef = useRef<Set<string>>(new Set())
  const goalGuardrailsEditedRef = useRef(false)
  const resetScenarioBuilderRef = useRef<() => void>(() => undefined)
  const refreshRef = useRef<() => Promise<void>>(async () => undefined)
  const isScenarioBuilderDirtyRef = useRef<() => boolean>(() => false)
  const currentProjectIdRef = useRef(activeProjectId)
  const refreshGenerationRef = useRef(0)
  const scenarioDraftGenerationRef = useRef(0)
  const goalBaselineSelectionGenerationRef = useRef(0)
  const effectiveAccessScopeKey = `${activeProjectId || ''}\u0000${activeProject?.domain_id || ''}\u0000${applicationRepository?.id || ''}`
  const effectiveAccessScopeKeyRef = useRef(effectiveAccessScopeKey)
  effectiveAccessScopeKeyRef.current = effectiveAccessScopeKey
  if (currentProjectIdRef.current !== activeProjectId) {
    setPrerequisiteScript(null)
    currentProjectIdRef.current = activeProjectId
    refreshGenerationRef.current += 1
    scenarioDraftGenerationRef.current += 1
    goalBaselineSelectionGenerationRef.current += 1
  }
  const closeScriptLibraryDialog = useCallback(() => setScriptSelectionTargetIndex(null), [])
  const scriptLibraryDialogOpen = scriptSelectionTargetIndex !== null && prerequisiteScript === null && reviewScriptId === null
  useModalDialog({
    dialogRef: scriptLibraryDialogRef,
    enabled: scriptLibraryDialogOpen,
    initialFocusRef: scriptLibrarySearchRef,
    onClose: closeScriptLibraryDialog,
  })

  const resetSharedBuilderState = useCallback(() => {
    setAutosaveSkipped('')
    setScenarioReleaseId('')
    setLoadedScenarioReleaseLabel('')
    scenarioReleaseLoadedRef.current = ''
    setNewScenarioReleaseName('')
    setScriptReleaseFilter('all')
    setTrafficSourceDirty(false)
    setCsvSourceDirty(false)
    setMonitorBindingsDirty(false)
    setVisitedMonitorBindingsKey('')
    setExpandedPlacementGroups(new Set())
    observerRoleSnapshotsRef.current.clear()
    setFrozenVUserSliderMax(null)
    checkpointTargetRef.current = 'new'
    checkpointBaselineRef.current = ''
    // Leaving the builder's work leaves its project draft in the library.
    projectDraftRef.current = null
    draftScenarioGoneRef.current = null
    builderSessionRef.current += 1
    createIntentRef.current = null
    createIntentFreshRef.current = false
    setCreateNeedsNewIntent('')
    activeCheckpointSavedAtRef.current = ''
    autosaveSavedAtRef.current = ''
    autosaveReplacedRef.current = null
    setPendingTemplateReplace(null)
    scenarioDraftGenerationRef.current += 1
    setGoalSizingError('')
    setGoalBaselineLoadingId('')
    goalGuardrailsEditedRef.current = false
    setEditingId(null)
    editingBaselineFormRef.current = ''
    resumedBaselineTagRef.current = ''
    editingBaselineUpdatedAtRef.current = ''
    originalShapeIdRef.current = ''
    scenarioOpenGenerationRef.current += 1
    openingScenarioIdRef.current = ''
    openProjectDraftGenerationRef.current += 1
    openingDraftIdRef.current = ''
    setOpeningScenarioId('')
    setOpeningDraftId('')
    setScenarioBaseline(null)
    setScenarioConflict(null)
    applyLoadedForm(emptyScenarioForm())
    setSlaGroupKeys(allocateTransactionSlaGroupKeys(1))
    setSelectedLoadModelTemplateId('')
    setSelectedShapeId('')
    autoPickedShapeRef.current = ''
    setSelectedCloneScenarioId('')
    setScenarioSourceMode('shape')
    setScenarioStartChoice('')
    setModelFamilyChoice('')
    setPendingCloneScenario(null)
    setScenarioStartPath('new')
    setGoalArtModes({})
    setGoalArtUnits({})
    setGoalBaselineId('')
    setStageGroupIndex(0)
    setRuntimeGroupIndex(0)
    setScenarioCloneQuery('')
    setScriptSelectionTargetIndex(null)
    setRuntimeScope('defaults')
    chooseRunSettingsTab('scenario')
    setScenarioSettingsSection('composition')
    setLoadModelValidation(null)
    setLoadModelValidationError('')
    setInputsNotice('')
    setSavedInputWarnings([])
    setScriptDetour(null)
    setPrerequisiteScript(null)
    setSlaDraftState(emptyTransactionSLADraftState())
  }, [applyLoadedForm, chooseRunSettingsTab])

  useLayoutEffect(() => {
    resetSharedBuilderState()
    setAuthoringDraft(readScenarioDraftCheckpoint(activeProjectId || ''))
    setPickedScriptIds([]); setScriptReadinessFilter('all'); setScriptProtocolFilter('all'); setScriptLibraryQuery('')
    setAllScenarios([])
    setScenariosLoadedFor(null)
    setAssignmentScenarios(null)
    setAssigningScenarioIds(new Set())
    setAssignmentNotice('')
    setScripts([])
    setInspectedScenarioId(null)
    setInspectedRemoteKey(null)
    setInspectedPlanContext(null)
    setSelectedLibraryHelpTarget(null)
    setSelectedScenarioIds(new Set())
    setDeletingScenarioIds(new Set())
    setGoalBaselineTests([])
    setGoalBaselineReports({})
    setFetchedAuthAccessResources([])
    setFetchedEffectiveAccessLoaded(false)
    setError('')
    setSavedNotice('')
    const route = currentRouteTargetRef.current
    const initialBareBuilderStep =
      route.initialView === 'builder' && !route.initialScenarioId && !route.initialScenarioDraftId
        ? route.initialScenarioStep
        : undefined
    const initialBareStepIndex = initialBareBuilderStep
      ? scenarioWizardSteps.findIndex(step => step.id === initialBareBuilderStep)
      : -1
    setInspectingScenario(route.initialView === 'inspect' && Boolean(route.initialScenarioId))
    setWizardStep(initialBareStepIndex >= 0 && initialBareBuilderStep ? initialBareBuilderStep : 'scripts')
    if (initialBareBuilderStep) chooseRunSettingsTab(routedRunSettingsTab(currentRouteTargetRef.current))
    setMaxVisitedWizardIndex(initialBareStepIndex >= 0 ? initialBareStepIndex : 0)
    setLinkedWizardIndex(initialBareStepIndex >= 0 ? initialBareStepIndex : 0)
    setPlanSeedScenarioId(null)
  }, [activeProjectId, chooseRunSettingsTab, resetSharedBuilderState])
  const { calibrateGoalScript } = useScriptApi()
  const storedLoad = useCallback((scenario: StoredScenario) => storedScenarioAsRun(scenario, id => scriptsById.get(id)), [scriptsById])
  const groupProtocol = (group: ScenarioFormGroup) => findScriptById(scriptsById, group.script_id)?.protocol
  // The groups as they run: a device list sizes its group. The form keeps what
  // was authored, for when the list goes away.
  const formGroups = useMemo(() => {
    const groups = formGroupsAsRun(form, id => scriptsById.get(id), selectedShapeId)
    return groups.length > 0 ? groups : [emptyScenarioGroup()]
    // eslint-disable-next-line react-hooks/exhaustive-deps -- only the fields that size a group
  }, [form.groups, form.scenario_mode, form.runtime_settings, form.goal_config?.workload_shape_config, scriptsById, selectedShapeId])
  const slaDefaultMs = form.goal_config?.transaction_response_time_sla_ms
  useEffect(() => {
    setSlaGroupKeys(prev => resizeTransactionSlaGroupKeys(prev, formGroups.length))
  }, [formGroups.length, slaGroupKeys.length])
  const slaGroupOptions = useMemo<SLAGroupOption[]>(
    () => formGroups.map((group, index) => {
      const script = findScriptById(scriptsById, group.script_id)
      return {
        id: slaGroupKeys[index],
        name: group.name || `Group ${index + 1}`,
        scriptName: script?.name,
        overrideMs: group.transactionResponseTimeSlaMs,
        scriptConfig: script?.script?.config,
        emittingTransactionNames: script?.script ? collectScriptTransactionNames(script.script).slice(0, MAX_TRANSACTION_SLA_ENTRIES) : undefined,
        runtimeSettings: group.runtimeSettings,
      }
    }),
    [formGroups, scriptsById, slaGroupKeys],
  )
  const prevSlaGroupMetaRef = useRef({
    length: slaGroupOptions.length,
    hasUnkeyed: slaGroupOptions.some(group => !group.id),
  })
  useEffect(() => {
    const prevMeta = prevSlaGroupMetaRef.current
    const unkeyedCountShrank = prevMeta.hasUnkeyed && slaGroupOptions.length < prevMeta.length
    prevSlaGroupMetaRef.current = {
      length: slaGroupOptions.length,
      hasUnkeyed: slaGroupOptions.some(group => !group.id),
    }
    setSlaDraftState(previous => reconcileTransactionSLADraftState(previous, slaDefaultMs, slaGroupOptions, unkeyedCountShrank))
  }, [slaDefaultMs, slaGroupOptions])
  const [slaPanelValidationError, setSlaPanelValidationError] = useState<string | null>(null)
  const [runtimeTabValidationError, setRuntimeTabValidationError] = useState<string | null>(null)
  useEffect(() => {
    setSlaPanelValidationError(null)
    setRuntimeTabValidationError(null)
  }, [activeProjectId, editingId])
  // The SLAs of this scenario that are judged from its monitors: its own monitored-metric SLAs and the provider-pinned ones.
  const scenarioMetricSlaCount = (metricSlaGoalDraft?.additional ?? []).filter(sla => sla.enabled && sla.family === 'monitor').length + (monitorRulesGoalDraft?.length ?? 0)
  const slaEditorError = useMemo(
    () => validateTransactionSLASettings(slaDefaultMs, slaGroupOptions, slaDraftState) || slaPanelValidationError || runtimeTabValidationError || '',
    [runtimeTabValidationError, slaDefaultMs, slaDraftState, slaGroupOptions, slaPanelValidationError],
  )
  const openSlaErrorTarget = () => {
    if (!validateTransactionSLASettings(slaDefaultMs, slaGroupOptions, slaDraftState) && !slaPanelValidationError && runtimeTabValidationError) {
      openRunSettingsTarget('runtime')
      return
    }
    openRunSettingsTarget('scenario', 'advanced')
  }
  // A group a traffic profile drives shows the profile's peak, not its seed VUsers.
  const compositionTimelineGroups = useMemo(() => scenarioTimelineGroups(formGroups.map(scenarioDraftGroupFromForm)).map((group, index) => {
    const mapping = trafficProfileMappingForGroup(form.traffic_profile, formGroups[index]?.name || `Group ${index + 1}`)
    const scriptName = scriptsById.get(formGroups[index]?.script_id || '')?.name
    return {
      ...group,
      ...(scriptName ? { scriptName } : {}),
      ...(mapping ? { loadLabel: `peak ${formatProfileLoad(mapping.peak_target, form.traffic_profile?.runtime_target)}` } : {}),
    }
  }), [form.traffic_profile, formGroups, scriptsById])
  const allScenarioGroupsHaveScripts = formGroups.every(group => Boolean(group.script_id.trim()))
  const duplicateGroupNameIndexes = useMemo(
    () => duplicateScenarioGroupNameIndexes(formGroups.map(group => group.name)),
    [formGroups],
  )
  const scenarioGroupNameError = duplicateGroupNameIndexes.size > 0
    ? 'Group names must be unique. Rename duplicate groups before continuing.'
    : ''
  const canAddScenarioGroup = allScenarioGroupsHaveScripts && !scenarioGroupNameError
  const addScenarioGroupBlockedReason = scenarioGroupNameError || 'Add a script to every existing group before adding another group.'
  const activeGroupIndex = Math.min(stageGroupIndex, formGroups.length - 1)
  const activeStageGroup = formGroups[activeGroupIndex] || formGroups[0]
	const isSteppedRamp = selectedShapeId === 'stepped-ramp'
	const isClosedVUser = selectedShapeId === 'closed-vuser'
	const isGoalDriven = selectedShapeId === 'open-arrival-rate' || selectedShapeId === 'goal-based'
	// The goal controller sets a Goal-Driven run's ramp, so it has no Ramp
	// pattern tab; a draft on that tab moves to its targets.
	useEffect(() => {
		if (isGoalDriven && scenarioSettingsSection === 'stages') setScenarioSettingsSection('composition')
	}, [isGoalDriven, scenarioSettingsSection])
	// The protocols the groups run: guardrails offer only the measures they
	// produce. Until a group has a script they are not known, and all are offered.
	const groupProtocols = useMemo(() => {
		const protocols = [...new Set(formGroups.flatMap(group => {
			const script = findScriptById(scriptsById, group.script_id)
			if (!script) return []
			const base = scriptProtocols(script)
			const isLLM = Boolean(
				script.script?.actions?.some(action => action.type === 'llm_request' || Boolean((action as unknown as Record<string, unknown>).stream_profile))
			)
			return isLLM ? [...base, 'llm'] : base
		}))]
		return protocols.length > 0 ? protocols : undefined
	}, [formGroups, scriptsById])
	const goalDrivenStoredConfig = form.goal_config?.workload_shape_config?.goal_driven
	const goalDrivenConfig: GoalDrivenConfig = useMemo(() => {
		if (goalDrivenStoredConfig) return goalDrivenStoredConfig
		return {
			groups: Object.fromEntries(formGroups.map((_, index) => [goalDrivenGroupKey(index), {
				target_tps: reconstructedGoalTarget(formGroups, index, form.goal_config?.target_average_tps || 25),
			}]))
		}
	}, [form.goal_config?.target_average_tps, formGroups, goalDrivenStoredConfig])
	const activeGoalDrivenDefinition: GoalDrivenGroupDefinition = goalDrivenConfig.groups[goalDrivenGroupKey(activeGroupIndex)] || {
		target_tps: reconstructedGoalTarget(formGroups, activeGroupIndex, form.goal_config?.target_average_tps || 25),
	}
	const goalDrivenEstimatedVUsers = formGroups.map((group, index) => {
		const definition = goalDrivenConfig.groups[goalDrivenGroupKey(index)]
		const artMs = Number(definition?.art?.art_ms)
		return artMs > 0
			? littlesLawVUsers(definition.target_tps, artMs)
			: Math.max(1, Number(group.vusers) || 1)
	})
	const totalGoalDrivenEstimatedVUsers = goalDrivenEstimatedVUsers.reduce((sum, value) => sum + value, 0)
	const goalDrivenBlockingMessage = useMemo(() => {
		if (!isGoalDriven) return ''
		for (let index = 0; index < formGroups.length; index += 1) {
			const definition = goalDrivenConfig.groups[goalDrivenGroupKey(index)]
			const label = formGroups[index].name.trim() || `Group ${index + 1}`
			if (!definition || !Number.isFinite(definition.target_tps) || definition.target_tps <= 0) return `${label}: Target TPS must be greater than zero.`
			if (definition.art && (!Number.isFinite(definition.art.art_ms) || definition.art.art_ms <= 0)) return `${label}: ART must be greater than zero.`
		}
		if (form.goal_config?.min_vusers !== undefined && form.goal_config?.min_vusers < 1) return 'Minimum VUsers must be at least 1.'
		if (form.goal_config?.max_vusers !== undefined && form.goal_config?.max_vusers < (form.goal_config?.min_vusers || 1)) return 'Maximum VUsers must be at least the minimum.'
		return ''
	}, [form.goal_config?.max_vusers, form.goal_config?.min_vusers, formGroups, goalDrivenConfig.groups, isGoalDriven])
	const closedVUserStoredConfig = form.goal_config?.workload_shape_config?.closed_vuser
	const isGuidedClosedVUser = isClosedVUser && isGuidedClosedVUserOwned(Boolean(closedVUserStoredConfig), formGroups)
	const steppedRampConfig: SteppedRampConfig = useMemo(
		() => form.goal_config?.workload_shape_config?.stepped_ramp || {
			scope: 'scenario',
			scenario: cloneSteppedRampDefinition(),
		},
		[form.goal_config?.workload_shape_config?.stepped_ramp],
	)
	const activeSteppedRampDefinition = steppedRampConfig.scope === 'group'
		? cloneSteppedRampDefinition(steppedRampDefinitionForGroup(steppedRampConfig, activeStageGroup, activeGroupIndex))
		: cloneSteppedRampDefinition(steppedRampConfig.scenario)
	const activeSteppedRampPlan = buildSteppedRampPlan({
		durationSeconds: parseDurationToSeconds(form.duration),
		startVusers: activeSteppedRampDefinition.start_vusers,
		endVusers: activeSteppedRampDefinition.end_vusers,
		incrementBy: activeSteppedRampDefinition.increment_by,
		stepCount: activeSteppedRampDefinition.step_count,
		vusersPerStep: activeSteppedRampDefinition.vusers_per_step,
	})
	const steppedRampBlockingMessage = useMemo(() => {
		if (!isSteppedRamp) return ''
		const definitions = steppedRampConfig.scope === 'group'
			? formGroups.map((group, index) => ({
				label: group.name.trim() || `Group ${index + 1}`,
				definition: cloneSteppedRampDefinition(steppedRampDefinitionForGroup(steppedRampConfig, group, index)),
			}))
			: [{ label: 'Scenario', definition: cloneSteppedRampDefinition(steppedRampConfig.scenario) }]
		for (const { label, definition } of definitions) {
			const plan = buildSteppedRampPlan({
				durationSeconds: parseDurationToSeconds(form.duration),
				startVusers: definition.start_vusers,
				endVusers: definition.end_vusers,
				incrementBy: definition.increment_by,
				stepCount: definition.step_count,
				vusersPerStep: definition.vusers_per_step,
			})
			if (plan.error) return `${label}: ${plan.error}`
		}
		return ''
	}, [form.duration, formGroups, isSteppedRamp, steppedRampConfig])
	const closedVUserConfig: ClosedVUserConfig = useMemo(
		() => closedVUserStoredConfig || {
			scope: 'scenario',
			scenario: cloneClosedVUserDefinition(undefined, closedVUserDefinitionFromGroup(formGroups.find(group => group.role !== 'observer') ?? formGroups[0], form.duration)),
		},
		[closedVUserStoredConfig, form.duration, formGroups],
	)
	const activeClosedVUserDefinition = closedVUserConfig.scope === 'group'
		? cloneClosedVUserDefinition(closedVUserDefinitionForGroup(closedVUserConfig, activeStageGroup, activeGroupIndex, form.duration))
		: cloneClosedVUserDefinition(closedVUserConfig.scenario, closedVUserDefinitionFromGroup(activeStageGroup, form.duration))
	const activeClosedVUserPlan = buildClosedVUserPlan({
		peakVusers: activeClosedVUserDefinition.peak_vusers,
		rampUp: activeClosedVUserDefinition.ramp_up,
		sustain: activeClosedVUserDefinition.sustain,
		rampDownEnabled: activeClosedVUserDefinition.ramp_down_enabled,
		rampDown: activeClosedVUserDefinition.ramp_down,
	})
	const closedVUserBlockingMessage = useMemo(() => {
		if (!isGuidedClosedVUser) return ''
		const definitions = closedVUserConfig.scope === 'group'
			? formGroups.map((group, index) => ({
				label: group.name.trim() || `Group ${index + 1}`,
				definition: cloneClosedVUserDefinition(closedVUserDefinitionForGroup(closedVUserConfig, group, index, form.duration)),
			}))
			: [{ label: 'Scenario', definition: cloneClosedVUserDefinition(closedVUserConfig.scenario) }]
		for (const { label, definition } of definitions) {
			const plan = buildClosedVUserPlan({
				peakVusers: definition.peak_vusers,
				rampUp: definition.ramp_up,
				sustain: definition.sustain,
				rampDownEnabled: definition.ramp_down_enabled,
				rampDown: definition.ramp_down,
			})
			if (plan.error) return `${label}: ${plan.error}`
		}
		return ''
	}, [closedVUserConfig, form.duration, formGroups, isGuidedClosedVUser])
  const activeProfileMapping = trafficProfileMappingForGroup(form.traffic_profile, activeStageGroup?.name || `Group ${activeGroupIndex + 1}`)
  const activeStageTimeline = useMemo(
    () => validateStageTimeline(form.duration, activeStageGroup?.stages || []),
    [activeStageGroup?.stages, form.duration],
  )
  const blockingStageTimelineMessage = useMemo(() => {
    for (let index = 0; index < formGroups.length; index += 1) {
      const group = formGroups[index]
      if (!group.stages.length) continue
      const validation = validateStageTimeline(form.duration, group.stages)
      if (validation.status === 'error') {
        return `${group.name || `Group ${index + 1}`}: ${validation.message}`
      }
      if (group.singleDeviceStagesProblem) return `${group.name || `Group ${index + 1}`}: ${group.singleDeviceStagesProblem}`
    }
    return ''
  }, [form.duration, formGroups])
  const jointEvidenceBlockingMessage = useMemo(
    () => jointEvidenceIssue(form.joint_evidence, promotedPropertyCategories(form, scripts)) || '',
    [form, scripts],
  )
  const observerEnvelopeError = useMemo(() => {
    for (let index = 0; index < formGroups.length; index += 1) {
      const group = formGroups[index]
      const script = findScriptById(scriptsById, group.script_id)
      const peakVUsers = Math.max(Number(group.vusers) || 0, maxStageVUsers(group.stages))
      const groupError = validateGroupExecutionEnvelope({
        role: group.role,
        protocol: script?.protocol,
        vusers: peakVUsers,
        label: group.name || `Group ${index + 1}`,
      })
      if (groupError) return groupError
    }
    const names = disambiguatedFormGroupNames(formGroups)
    return deviceGroupsProblem(formGroups.map((group, index) => ({
      ...group, name: names[index], scriptName: findScriptById(scriptsById, group.script_id)?.name,
    })), {
      scenarioMode: form.scenario_mode,
      targetTps: form.goal_config?.target_average_tps,
      trafficProfile: form.traffic_profile,
      capacitySweep: form.goal_config?.workload_shape_config?.capacity_sweep,
      shapeId: selectedShapeId,
      shaped: Boolean(selectedShapeId || form.goal_config?.workload_shape_config),
    })
  }, [form.goal_config?.target_average_tps, form.goal_config?.workload_shape_config, form.scenario_mode, form.traffic_profile, formGroups, scriptsById, selectedShapeId])
  const aggregateEnvelopeError = useMemo(
    () => validateAggregateVUserDemand(formGroups, 'Scenario') || '',
    [formGroups],
  )
  const assignmentValidationError = useMemo(() => {
    const rootError = validateGeneratorAssignment(assignmentFromForm(form), 'scenario', 'Scenario assignment')
    if (rootError) return rootError
    for (let index = 0; index < formGroups.length; index += 1) {
      const group = formGroups[index]
      const groupError = validateGeneratorAssignment(group.assignment, 'group', group.name || `Group ${index + 1}`)
      if (groupError) return groupError
    }
    return ''
  }, [form, formGroups])
  const canManageTests = useMemo(
    () => isEffectiveOperationAllowed(effectiveAuthAccessResources, 'manage_tests'),
    [effectiveAuthAccessResources],
  )
  const canCreateReleasesAllowed = useMemo(() => {
    if (canCreateReleasesProp !== undefined) return canCreateReleasesProp
    const mentionsReleaseOps = effectiveAuthAccessResources.some(resource =>
      resource.operations.some(op => op.id === 'manage_applications' || op.id === 'manage_application_repository' || op.id === 'manage_repository_releases'),
    )
    if (!mentionsReleaseOps) return canManageTests
    return isEffectiveOperationAllowed(effectiveAuthAccessResources, 'manage_applications')
      || isEffectiveOperationAllowed(effectiveAuthAccessResources, 'manage_application_repository')
      || isEffectiveOperationAllowed(effectiveAuthAccessResources, 'manage_repository_releases')
  }, [canCreateReleasesProp, canManageTests, effectiveAuthAccessResources])
  const canManageScripts = isEffectiveOperationAllowed(effectiveAuthAccessResources, 'manage_scripts')
  const canManageDataPools = isEffectiveOperationAllowed(effectiveAuthAccessResources, 'manage_data_pools')
  const canManageProjects = useMemo(
    () => isEffectiveOperationAllowed(effectiveAuthAccessResources, 'manage_projects'),
    [effectiveAuthAccessResources],
  )
  const shapeCatalog = useMemo(
    () => buildScenarioShapeCatalog(loadModelSupportMatrix, loadModelTemplates),
    [loadModelSupportMatrix, loadModelTemplates],
  )
  const selectedShape = shapeCatalog.find(option => option.id === selectedShapeId)
  const selectedShapePreset: ScenarioShapePreset | undefined = selectedShape ? getScenarioShapePreset(selectedShape.id) : undefined
  // A saved scenario's shape by the name the load-model catalog gives it.
  const shapeNameById = useMemo(() => new Map(loadModelSupportMatrix.map(entry => [entry.id, entry.name])), [loadModelSupportMatrix])
  const modelFamilies = useMemo(
    () => availableScenarioModelFamilies(loadModelSupportMatrix.length === 0 ? null : new Set(loadModelSupportMatrix.map(shape => shape.id))),
    [loadModelSupportMatrix],
  )
  const derivedModelFamily: ScenarioModelFamilyId | null = scenarioSourceMode === 'traffic_profile' || scenarioSourceMode === 'csv_driven'
    ? 'traffic-profile'
    : scenarioStartChoice === 'goal' ? 'goal' : shapeFamilyFor(selectedShapeId)
  const activeModelFamily = modelFamilies.find(family => family.id === (modelFamilyChoice || derivedModelFamily)) || null
  const selectedTemplate = loadModelTemplates.find(template => template.id === selectedLoadModelTemplateId)
  const selectedCloneScenario = useMemo(
    () => scenarios.find(scenario => scenario.id === selectedCloneScenarioId) || null,
    [scenarios, selectedCloneScenarioId],
  )
  const scenarioModel = useMemo(
    () => buildScenarioModelPreview({
      duration: form.duration,
      scenarioMode: form.scenario_mode,
      groups: formGroups.map((group, index) => ({
        name: group.name || findScriptById(scriptsById, group.script_id)?.name || undefined,
        vusers: Number(group.vusers) || 0,
        ramp_up: group.ramp_up,
        ramp_down: group.ramp_down,
        stages: group.stages,
				stop_after_stages: isGuidedClosedVUser,
				target_tps: isGoalDriven ? goalDrivenConfig.groups[goalDrivenGroupKey(index)]?.target_tps : undefined,
      })),
      goalTargetTps: form.goal_config?.target_average_tps,
      trafficProfile: form.traffic_profile,
    }),
	[form.duration, form.goal_config?.target_average_tps, form.scenario_mode, form.traffic_profile, formGroups, goalDrivenConfig.groups, isGoalDriven, isGuidedClosedVUser, scriptsById],
  )
  // The draft as New Test will run it: the VUser picture the builder draws.
  const scenarioRunPlan = useMemo(() => scenarioLoadPreview(scenarioDraftFromForm({ ...form, groups: formGroups })), [form, formGroups])
  const filteredCloneScenarios = useMemo(() => {
    const query = scenarioCloneQuery.trim().toLowerCase()
    if (!query) return scenarios
    return scenarios.filter(scenario => scenarioSearchText(scenario).includes(query))
  }, [scenarioCloneQuery, scenarios])
  const scriptReleaseOptions = useMemo(() => {
    const names = new Set<string>()
    scripts.forEach(script => scriptReleaseNames(script).forEach(name => names.add(name)))
    return Array.from(names).sort((a, b) => a.localeCompare(b))
  }, [scripts])
  const visibleScriptLibrary = useMemo(() => {
    const query = scriptLibraryQuery.trim().toLowerCase()
    const filtered = scripts.filter(script => !script.archived_at && (!query || scriptLibrarySearchText(script).includes(query))
      && (scriptReleaseFilter === 'all' || scriptReleaseNames(script).includes(scriptReleaseFilter))
      && (scriptProtocolFilter === 'all' || scriptProtocols(script).includes(scriptProtocolFilter))
      && (scriptReadinessFilter === 'all' || scenarioScriptReadiness(script).blocked === (scriptReadinessFilter === 'blocked')))
    return [...filtered].sort((left, right) => {
      const leftValue = getScriptLibrarySortValue(left, scriptLibrarySortField)
      const rightValue = getScriptLibrarySortValue(right, scriptLibrarySortField)
      const direction = scriptLibrarySortDirection === 'asc' ? 1 : -1
      if (typeof leftValue === 'number' && typeof rightValue === 'number') {
        return (leftValue - rightValue) * direction
      }
      return String(leftValue).localeCompare(String(rightValue), undefined, { numeric: true, sensitivity: 'base' }) * direction
    })
  }, [scriptLibraryQuery, scriptLibrarySortDirection, scriptLibrarySortField, scripts, scriptReadinessFilter, scriptProtocolFilter, scriptReleaseFilter])
  const showScenarioLibrary = !showForm && !showPlans && !inspectingScenario
  const sourcePending = scenarioSourceMode === 'csv_driven'
    ? selectedShapeId !== CSV_DRIVEN_SHAPE_ID || !form.traffic_profile
    : scenarioSourceMode === 'traffic_profile'
      ? selectedShapeId !== PRODUCTION_REPLAY_SHAPE_ID || !form.traffic_profile
      : scenarioSourceMode === 'existing'
        ? !selectedCloneScenarioId
        : Boolean(scenarioStartChoice && !selectedShapeId && !selectedLoadModelTemplateId)
  const sourcePendingMessage = 'Choose and apply a workload source before continuing. Previous settings are retained until you apply a replacement.'
  const scriptReadiness = useMemo(() => new Map(scripts.map(script => [script.id, scenarioScriptReadiness(script)])), [scripts])
  const blockedScriptGroups = formGroups.filter(group => group.script_id && (!scriptReadiness.has(group.script_id) || scriptReadiness.get(group.script_id)?.blocked))
  // Run settings › Monitoring. Its editors live outside the step's own panel so
  // they keep their unsaved state while the author visits other steps.
  const monitoringTabActive = wizardStep === 'run' && runSettingsTab === 'monitoring'
  const parametersTabActive = wizardStep === 'run' && runSettingsTab === 'parameters'
  // A jump to a tab (a blocker's Fix, the rail, a guard) keeps it in view when
  // the tab row scrolls; only the row scrolls, never the page.
  useEffect(() => {
    const tab = wizardStep === 'run' ? runTabsScroller?.querySelector('[role="tab"][aria-selected="true"]') : null
    if (!tab || !runTabsScroller) return
    const { left, right } = tab.getBoundingClientRect()
    const row = runTabsScroller.getBoundingClientRect()
    if (left < row.left) runTabsScroller.scrollLeft -= row.left - left
    else if (right > row.right) runTabsScroller.scrollLeft += right - row.right
  }, [runSettingsTab, runTabsScroller, scenarioSettingsSection, wizardStep])
  const currentMonitorBindingsKey = activeProjectId && editingId ? `${activeProjectId}:${editingId}:${scenarioDraftGenerationRef.current}` : ''
  useEffect(() => {
    if (showForm && monitoringTabActive && currentMonitorBindingsKey) {
      setVisitedMonitorBindingsKey(currentMonitorBindingsKey)
    }
  }, [currentMonitorBindingsKey, monitoringTabActive, showForm])
  useEffect(() => {
    if (!showForm) return
    const panel = wizardPanelRef.current
    panel?.focus({ preventScroll: true })
    // A step opens at the top of the page, with the builder's header and its
    // step bar in view rather than scrolled under the top bar.
    const scroller = panel?.closest<HTMLElement>('.main-content')
    if (scroller) scroller.scrollTop = 0
    else panel?.scrollIntoView?.({ block: 'start' })
  }, [wizardStep, showForm])

  const showScriptLibrary = showForm && wizardStep === 'scripts'
  const showModelPreview = showForm && wizardStep !== 'scripts' && !sourcePending && (wizardStep !== 'source' || Boolean(scenarioStartChoice))
  const showCompositionPreview = wizardStep === 'run' && runSettingsTab === 'scenario' && form.scenario_mode === 'vuser_driven' && !isSteppedRamp && !isGuidedClosedVUser && !isGoalDriven


  const requestGroupNames = useMemo(
    () => disambiguatedFormGroupNames(formGroups),
    [formGroups],
  )

  // The worksheet probe files each receipt under the name the run gives the
  // group, and sizes it at the peak the run calibrates for: a TPS traffic
  // profile's peak (a group the profile does not map has none), else the
  // group's goal target. Runs never calibrate observer groups or groups
  // with a device list, and a group
  // whose script is not loaded cannot be named, so neither is probed.
  const goalCalibrationGroups = useMemo(() => formGroups.flatMap((group, index) => {
    const scriptName = findScriptById(scriptsById, group.script_id)?.name
    if (group.role === 'observer' || group.deviceCount || (!requestGroupNames[index] && !scriptName)) return []
    const name = goalCalibrationGroupName(requestGroupNames[index], scriptName, index, formGroups.length)
    const profileDriven = form.traffic_profile?.runtime_target === 'tps'
    const mapping = profileDriven ? trafficProfileMappingForGroup(form.traffic_profile, name) : undefined
    const peakTps = profileDriven ? mapping?.peak_target ?? 0 : Number(goalDrivenConfig.groups[goalDrivenGroupKey(index)]?.target_tps) || 0
    return [{ name, scriptId: group.script_id, peakTps }]
  }), [form.traffic_profile, formGroups, goalDrivenConfig.groups, requestGroupNames, scriptsById])

  const calibrationIdentity = `calibration-form-${calibrationFormGeneration}`
  const isCurrentCalibrationIdentity = useCallback((identity: string) => identity === `calibration-form-${calibrationFormGenerationRef.current}`, [])
  const updateCalibrationGoalConfig = useCallback<GoalConfigUpdate>(update => {
    setForm(previous => ({ ...previous, goal_config: update(previous.goal_config) }))
  }, [])

  const scenarioInputsRequest = useMemo<EffectiveInputsRequest | null>(() => {
    if (!showForm || !parametersTabActive) return null
    const groups = formGroups.flatMap((group, index) => (
      group.script_id.trim()
        ? [{ name: requestGroupNames[index], script_id: group.script_id }]
        : []
    ))
    if (groups.length === 0) return null
    return {
      ...(activeProjectId ? { project_id: activeProjectId } : {}),
      groups,
    }
  }, [activeProjectId, formGroups, parametersTabActive, requestGroupNames, showForm])
  const scenarioInputs = useEffectiveInputs(scenarioInputsRequest, { debounceMs: 300 })

  // The data check feeds the Data step review, Review's blockers and Inspect.
  const scenarioDataCheckActive = (showForm && (wizardStep === 'data' || wizardStep === 'review' || parametersTabActive)) || inspectingScenario
  const scenarioCheckRequest = useMemo<EffectiveInputsRequest | null>(() => {
    if (!scenarioDataCheckActive) return null
    const groups = formGroups.flatMap((group, index) => (
      group.script_id.trim()
        ? [{
            name: requestGroupNames[index],
            script_id: group.script_id,
            ...(group.parameterOverrides && Object.keys(group.parameterOverrides).length > 0
              ? { parameter_overrides: group.parameterOverrides }
              : {}),
          }]
        : []
    ))
    if (groups.length === 0) return null
    return {
      ...(activeProjectId ? { project_id: activeProjectId } : {}),
      groups,
    }
  }, [activeProjectId, formGroups, requestGroupNames, scenarioDataCheckActive])
  const scenarioCheck = useEffectiveInputs(scenarioCheckRequest, { debounceMs: 600 })

  // The read-only Data step: what the scripts read, resolved against the
  // project's data pools and live tables. One nonce refreshes all of it when
  // the author comes back from the script editor or Test data.
  const [scenarioDataRefresh, setScenarioDataRefresh] = useState(0)
  const [scenarioTestDataDialog, setScenarioTestDataDialog] = useState<{ kind: 'data_pool' | 'project_live_table'; id: string } | null>(null)
  const scenarioDataScriptRefs = useMemo(
    // Loaded whenever the builder or Inspect is open, so a refresh after a
    // script edit from any step reaches the Data step's file rows.
    () => showForm || inspectingScenario
      ? formGroups.filter(group => group.script_id.trim()).map(group => ({ id: group.script_id }))
      : [],
    [formGroups, inspectingScenario, showForm],
  )
  const scenarioScriptDetails = useScenarioScriptDetails(scenarioDataScriptRefs, { projectId: activeProjectId, refresh: scenarioDataRefresh })
  const scenarioCheckUsesProjectTables = Boolean(scenarioCheck.data?.groups.some(group => group.data.some(need => need.source === 'project_table')))
  const scenarioProjectTables = useProjectLiveTables(activeProjectId, scenarioDataCheckActive && scenarioCheckUsesProjectTables)
  // The check runs on the steps that show it; elsewhere the rail and preview
  // keep the last result for the same scenario rather than "not checked".
  // Keyed by the builder session and the groups' scripts, so a result never
  // outlives the draft or the scripts it was taken for.
  // Every switch to another scenario starts a new builder session, so the
  // first save of a new scenario keeps its result. The groups part mirrors
  // what the request sends (names, scripts and parameter overrides).
  const scenarioCheckKey = `${activeProjectId || ''}|${builderSessionRef.current}|${JSON.stringify(formGroups.map((group, index) => [requestGroupNames[index], group.script_id, group.parameterOverrides ?? null]))}`
  const [lastScenarioCheck, setLastScenarioCheck] = useState<{ key: string; data: EffectiveInputsResponse } | null>(null)
  // The hook keeps an earlier request's result while a new one loads; only a
  // result for the current request is shown or remembered, so a scenario
  // switch never labels the new draft with the old one's data.
  const scenarioCheckOwnData = scenarioCheck.dataIsCurrent ? scenarioCheck.data : undefined
  const scenarioCheckSettled = scenarioCheck.loading || scenarioCheck.error ? undefined : scenarioCheckOwnData
  useEffect(() => {
    if (scenarioCheckSettled) setLastScenarioCheck({ key: scenarioCheckKey, data: scenarioCheckSettled })
  }, [scenarioCheckSettled, scenarioCheckKey])
  const scenarioCheckData = scenarioCheckOwnData ?? (lastScenarioCheck?.key === scenarioCheckKey ? lastScenarioCheck.data : undefined)
  // The labels may show the last result; blockers read only the current
  // check, so a stale result never blocks launching. While a check reloads
  // or after it failed, blockers do not read the kept result (fail open).
  const currentScenarioCheck = scenarioCheckSettled
  const scenarioDataView = useMemo(() => buildScenarioDataView({
    response: currentScenarioCheck,
    scriptsById: scenarioScriptDetails.scriptsById,
    pools: dataPoolsState.pools,
    poolsLoaded: dataPoolsState.loaded,
    projectTables: scenarioProjectTables.tables,
  }), [dataPoolsState.loaded, dataPoolsState.pools, currentScenarioCheck, scenarioProjectTables.tables, scenarioScriptDetails.scriptsById])
  // Labels keep showing the last result while a check reloads or after a
  // reload failed, rather than reading "No test data".
  const scenarioLabelView = useMemo(() => currentScenarioCheck || !scenarioCheckData
    ? scenarioDataView
    : buildScenarioDataView({ response: scenarioCheckData, scriptsById: scenarioScriptDetails.scriptsById, pools: dataPoolsState.pools, poolsLoaded: dataPoolsState.loaded, projectTables: scenarioProjectTables.tables }), [currentScenarioCheck, dataPoolsState.loaded, dataPoolsState.pools, scenarioCheckData, scenarioDataView, scenarioProjectTables.tables, scenarioScriptDetails.scriptsById])
  const scenarioDataLabel = scenarioCheckData
    ? datasetKindsSummary(scenarioLabelView.summary) || 'No test data'
    : scenarioCheck.loading ? 'Checking…' : scenarioCheck.error ? 'Check failed' : 'Not checked yet'
  const scenarioCheckRetry = scenarioCheck.retry
  const scenarioInputsRetry = scenarioInputs.retry
  const refreshScenarioData = useCallback(() => {
    setScenarioDataRefresh(value => value + 1)
    // A refresh off the checked steps has no request to rerun: forget the
    // kept result rather than show findings from before the change.
    setLastScenarioCheck(null)
    scenarioCheckRetry()
    scenarioInputsRetry()
    if (activeProjectId) invalidateDataPools(activeProjectId)
  }, [activeProjectId, scenarioCheckRetry, scenarioInputsRetry])

  const inheritedByFormIndex = useMemo(() => {
    const byIndex = new Map<number, EffectiveInputsGroup>()
    const responseGroups = scenarioInputs.data?.groups
    if (!responseGroups) return byIndex
    let responsePos = 0
    formGroups.forEach((group, formIndex) => {
      if (!group.script_id.trim()) return
      const match = responseGroups.find(candidate => candidate.group_index === responsePos)
      if (match) byIndex.set(formIndex, match)
      responsePos += 1
    })
    return byIndex
  }, [formGroups, scenarioInputs.data?.groups])

  const scenarioGroupDisplayKeys = useMemo(() => {
    const keys = Array<string>(formGroups.length).fill('')
    const seen = new Set<string>()
    const claimUnique = (base: string, index: number) => {
      let candidate = base
      let suffix = index + 1
      while (seen.has(normalizeGroupName(candidate))) {
        candidate = `${base} (#${suffix})`
        suffix += 1
      }
      seen.add(normalizeGroupName(candidate))
      keys[index] = candidate
    }
    formGroups.forEach((_, index) => {
      const explicitOrInherited = requestGroupNames[index] || inheritedByFormIndex.get(index)?.name
      if (explicitOrInherited) claimUnique(explicitOrInherited, index)
    })
    formGroups.forEach((_, index) => {
      if (!keys[index]) claimUnique(`Group ${index + 1}`, index)
    })
    return keys
  }, [formGroups, inheritedByFormIndex, requestGroupNames])

  const scenarioParameterOverrides = useMemo<GroupParameterOverrides>(() => {
    const out: GroupParameterOverrides = {}
    formGroups.forEach((group, index) => {
      if (!group.parameterOverrides || Object.keys(group.parameterOverrides).length === 0) return
      out[scenarioGroupDisplayKeys[index]] = group.parameterOverrides
    })
    return out
  }, [formGroups, scenarioGroupDisplayKeys])

  const updateScenarioParameterOverrides = useCallback((nextOverrides: GroupParameterOverrides) => {
    setSavedInputWarnings([])
    setInputsNotice('')
    setForm(current => ({
      ...current,
      groups: ensureScenarioGroups(
        (current.groups.length > 0 ? current.groups : [emptyScenarioGroup()]).map((group, index) => {
          const key = scenarioGroupDisplayKeys[index] || group.name.trim() || `Group ${index + 1}`
          const nextGroup = groupOverridesFor(nextOverrides, key)
          const updated = { ...group }
          if (!nextGroup || Object.keys(nextGroup).length === 0) {
            delete updated.parameterOverrides
            delete updated.parameterOverridesScriptId
            return updated
          }
          updated.parameterOverrides = nextGroup
          if (group.script_id) {
            updated.parameterOverridesScriptId = group.script_id
          } else {
            delete updated.parameterOverridesScriptId
          }
          return updated
        }),
      ),
    }))
  }, [scenarioGroupDisplayKeys])

  const scenarioIssues = useMemo<EffectiveInputsIssue[]>(
    () => [...(scenarioCheckData?.issues || []), ...savedInputWarnings],
    [savedInputWarnings, scenarioCheckData?.issues],
  )
  const buildScenarioDraftPayload = useCallback((draftForm: ScenarioFormState = form, shapeId: string = selectedShapeId) => (
    scenarioUpsertPayload(scenarioDraftFromForm({ ...draftForm, groups: formGroupsToSave(draftForm, id => scriptsById.get(id), shapeId) }), { projectId: activeProjectId, workloadShapeId: shapeId, fallbackName: 'Draft scenario' })
  ), [activeProjectId, form, scriptsById, selectedShapeId])
  // A traffic profile is refused for a group with stages, so its panels get the groups as they run.
  const buildProfileSourceDraft = () => scenarioUpsertPayload(scenarioDraftFromForm({ ...form, groups: formGroupsAsRun(form, id => scriptsById.get(id), selectedShapeId) }), { projectId: activeProjectId, workloadShapeId: selectedShapeId, fallbackName: 'Draft scenario' })

  const loadProjectDrafts = useCallback(async () => {
    const projectId = activeProjectId
    const generation = ++projectDraftsGenerationRef.current
    if (!projectId) return
    try {
      const response = await api.listScenarioDrafts(projectId)
      if (generation === projectDraftsGenerationRef.current && currentProjectIdRef.current === projectId) setLoadedProjectDrafts({ projectId, drafts: response.drafts || [] })
    } catch {
      // The library still works without its drafts; the next refresh retries.
      if (generation === projectDraftsGenerationRef.current && currentProjectIdRef.current === projectId) setLoadedProjectDrafts({ projectId, drafts: [] })
    }
  }, [activeProjectId, api])
  const refresh = useCallback(async () => {
    const projectId = activeProjectId
    const requestGeneration = ++refreshGenerationRef.current
    if (!projectId) return
    // The drafts list follows the library (a deleted scenario, others' drafts).
    void loadProjectDrafts()
    try {
      const [scenarioRes, scriptRes, templateRes, supportRes] = await Promise.all([
        api.listScenarios(projectId, 'all'),
        api.listScripts(projectId, undefined, { archiveState: 'all' }),
        api.listLoadModelTemplates({ project_id: projectId }),
        api.getLoadModelSupportMatrix(projectId),
      ])
      if (requestGeneration !== refreshGenerationRef.current || currentProjectIdRef.current !== projectId) return
      const nextScenarios = scenarioRes.scenarios || []
      const nextScripts = scriptRes.scripts || []
      setAllScenarios(nextScenarios)
      setScenariosLoadedFor(projectId)
      setScripts(nextScripts)
      setLoadModelTemplates(templateRes.templates || [])
      setLoadModelSupportMatrix(supportRes.support_matrix || [])
      const nextScriptIds = new Set(nextScripts.map(script => script.id))
      const droppedOnRefresh = currentDraftRef.current.form.groups.reduce<string[]>((acc, group, index) => {
        if (!group.script_id || nextScriptIds.has(group.script_id)) return acc
        if (group.parameterOverrides && Object.keys(group.parameterOverrides).length > 0) {
          acc.push(group.name || `Group ${index + 1}`)
        }
        return acc
      }, [])
      if (droppedOnRefresh.length > 0) {
        setInputsNotice(`Parameter overrides for ${droppedOnRefresh.join(', ')} were cleared because the script was removed.`)
      }
      setForm(prev => {
        if (prev.groups.length > 0 && !prev.groups.some(group => group.script_id && !nextScriptIds.has(group.script_id))) {
          return prev
        }
        return {
          ...prev,
          groups: ensureScenarioGroups(prev.groups.map(group => {
            const keptScript = group.script_id && nextScriptIds.has(group.script_id) ? group.script_id : ''
            if (!group.script_id || keptScript) {
              return { ...group, script_id: keptScript }
            }
            const updatedGroup = { ...group, script_id: '' }
            delete updatedGroup.parameterOverrides
            delete updatedGroup.parameterOverridesScriptId
            return updatedGroup
          })),
        }
      })
    } catch (err: unknown) {
      if (requestGeneration === refreshGenerationRef.current && currentProjectIdRef.current === projectId) {
        setError(getErrorMessage(err, 'Unable to load scenarios'))
      }
    }
  }, [activeProjectId, api, loadProjectDrafts])

  useEffect(() => { void refresh() }, [featurePolicySignal, refresh])

  useEffect(() => {
    if (!featurePolicySignal) return
    const grandfatheredShapeId = editingId
      ? scenarios.find(scenario => scenario.id === editingId)?.workload_shape_id || ''
      : ''
    if (!selectedShapeId || loadModelSupportMatrix.some(shape => shape.id === selectedShapeId)) return
    if (selectedShapeId === grandfatheredShapeId) return
    setSelectedShapeId('')
    setSelectedLoadModelTemplateId('')
    setError('The selected workload shape was disabled by an administrator. Compatible draft values were retained as a Custom Workload.')
  }, [editingId, featurePolicySignal, loadModelSupportMatrix, scenarios, selectedShapeId])

  // The production-replay workflow has its own entry points and its own
  // analyze/derive endpoints, so it has to honour the shape's feature policy
  // itself rather than relying on the shape catalog it never reads. An empty
  // matrix means "not loaded yet", not "disabled", so the card does not flicker.
  const trafficProfileShapeEnabled = useMemo(
    () => loadModelSupportMatrix.length === 0 || loadModelSupportMatrix.some(shape => shape.id === PRODUCTION_REPLAY_SHAPE_ID),
    [loadModelSupportMatrix],
  )
  const csvDrivenShapeEnabled = useMemo(
    () => loadModelSupportMatrix.length === 0 || loadModelSupportMatrix.some(shape => shape.id === CSV_DRIVEN_SHAPE_ID),
    [loadModelSupportMatrix],
  )

  useEffect(() => {
    // A scenario saved before the shape was disabled keeps its profile and stays
    // editable; only an in-progress draft is moved off the hidden workflow.
    if (trafficProfileShapeEnabled || form.traffic_profile) return
    setScenarioSourceMode(current => (current === 'traffic_profile' ? 'shape' : current))
    setScenarioStartChoice(current => (current === 'traffic_profile' ? 'shape' : current))
  }, [form.traffic_profile, trafficProfileShapeEnabled])
  useEffect(() => {
    if (csvDrivenShapeEnabled || selectedShapeId === CSV_DRIVEN_SHAPE_ID) return
    setScenarioSourceMode(current => (current === 'csv_driven' ? 'shape' : current))
    setScenarioStartChoice(current => (current === 'csv_driven' ? 'shape' : current))
  }, [csvDrivenShapeEnabled, selectedShapeId])
  // Engine config defaults are static app-wide; fetch once so the runtime editor can
  // show the actual inherited value (never a blank placeholder) for unset fields.
  useEffect(() => {
    let cancelled = false
    api.getConfigDefaults().then(r => { if (!cancelled) setEngineDefaults(r.config) }).catch(() => {})
    return () => { cancelled = true }
  }, [api])
  useEffect(() => {
    if (hasParentEffectiveAccess) return undefined
    let cancelled = false
    const projectId = activeProjectId
    const requestScopeKey = effectiveAccessScopeKey
    const isCurrentRequest = () => !cancelled && effectiveAccessScopeKeyRef.current === requestScopeKey
    setFetchedAuthAccessResources([])
    setFetchedEffectiveAccessLoaded(false)
    if (!projectId) return () => { cancelled = true }
    const loadEffectiveAccess = async () => {
      try {
        const response = await api.getAuthEffectiveAccess(projectId, {
          domain_id: activeProject?.domain_id,
          application_repository_id: applicationRepository?.id,
        })
        if (isCurrentRequest()) {
          setFetchedAuthAccessResources(response.resources || [])
        }
      } catch {
        if (isCurrentRequest()) {
          setFetchedAuthAccessResources([])
        }
      } finally {
        if (isCurrentRequest()) {
          setFetchedEffectiveAccessLoaded(true)
        }
      }
    }
    loadEffectiveAccess()
    return () => {
      cancelled = true
    }
  }, [activeProjectId, activeProject?.domain_id, api, applicationRepository?.id, effectiveAccessScopeKey, hasParentEffectiveAccess])
  useEffect(() => {
    // Only tear down manage-only views once access has loaded; the brief
    // default-DENY window before the access fetch resolves must not reset a
    // deep-linked builder/edit view for a user who can in fact manage tests.
    if (effectiveAccessLoaded && !canManageTests) {
      if (currentBuilderStateRef.current.showForm) {
        setError(current => current || 'Current session can view scenarios but cannot create or edit them.')
        emitScenarioRoute({ view: 'library' }, { replace: true, notifyViewChange: true })
      }
      setShowForm(false)
      if (!inspectingScenario) setEditingId(null)
    }
  }, [canManageTests, effectiveAccessLoaded, emitScenarioRoute, inspectingScenario])

  useEffect(() => {
    setStageGroupIndex(current => Math.min(current, Math.max(0, form.groups.length - 1)))
    setRuntimeGroupIndex(current => Math.min(current, Math.max(0, form.groups.length - 1)))
  }, [form.groups.length])

  useEffect(() => {
    setFrozenVUserSliderMax(null)
  }, [activeGroupIndex, activeStageGroup.role])
  useEffect(() => {
    if (frozenVUserSliderMax === null) return undefined
    const release = () => setFrozenVUserSliderMax(null)
    window.addEventListener('pointerup', release)
    window.addEventListener('pointercancel', release)
    return () => {
      window.removeEventListener('pointerup', release)
      window.removeEventListener('pointercancel', release)
    }
  }, [frozenVUserSliderMax])

  useEffect(() => {
    scriptGroupRefs.current = scriptGroupRefs.current.slice(0, form.groups.length)
    setScriptSelectionTargetIndex(current => (
      current !== null && current >= form.groups.length ? null : current
    ))
  }, [form.groups.length])

  const estimateRequestPayload = useMemo(
    () => (
      showForm && form.groups.length > 0 && !form.groups.some(group => !group.script_id)
        ? scenarioEstimateRequest(
          scenarioDraftFromForm({
            ...form,
            groups: formGroups,
            name: '',
          }),
          { projectId: activeProjectId },
        )
        : null
    ),
    // Omit form.name so non-capacity keystrokes never re-trigger estimateTest.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [
      activeProjectId,
      form.assignment,
      form.duration,
      form.goal_config,
      formGroups,
      form.joint_evidence,
      form.resource_baseline,
      form.runtime_settings,
      form.scenario_mode,
      form.script_shakeout,
      form.start_delay,
      form.telemetry_acceptance_policy_id,
      form.telemetry_budget_policy_id,
      form.termination_mode,
      form.traffic_profile,
      showForm,
    ],
  )
  const estimateRequestKey = useMemo(
    () => (estimateRequestPayload ? JSON.stringify(estimateRequestPayload) : ''),
    [estimateRequestPayload],
  )
  const estimateRequestPayloadRef = useRef(estimateRequestPayload)
  estimateRequestPayloadRef.current = estimateRequestPayload

  useEffect(() => {
    if (!showForm || !estimateRequestKey || !estimateRequestPayloadRef.current) {
      setDraftEstimate(null)
      setEstimateLoading(false)
      setEstimateError('')
      return undefined
    }

    let cancelled = false
    setEstimateError('')
    const requestPayload = estimateRequestPayloadRef.current
    const timer = window.setTimeout(() => {
      if (cancelled) return
      setEstimateLoading(true)
      api.estimateTest(requestPayload)
      .then((estimate) => {
        if (cancelled) return
        setDraftEstimate(estimate)
      })
      .catch((err: unknown) => {
        if (cancelled) return
        setDraftEstimate(null)
        setEstimateError(getErrorMessage(err, 'Unable to estimate assignment guidance'))
      })
      .finally(() => {
        if (cancelled) return
        setEstimateLoading(false)
      })
    }, 300)

    return () => {
      cancelled = true
      window.clearTimeout(timer)
    }
  }, [api, estimateRequestKey, showForm])

  const scenarioReleaseOptions = useMemo(() => {
    const names = new Set<string>()
    scenarios.forEach(scenario => (scenario.associated_releases || []).forEach(release => release.name && names.add(release.name)))
    return Array.from(names).sort((a, b) => a.localeCompare(b))
  }, [scenarios])

  const openRemoteSettings = useCallback(() => {
    requestSettingsFocus('integrations')
    onNavigate?.('settings')
  }, [onNavigate])

  const sorted = useMemo(() => {
    const query = scenarioQuery.trim().toLowerCase()
    const filteredScenarios = scenarios.filter(scenario => {
      if (!matchesAssignmentFilter(scenario.library_assignment, assignedApplicationFilter, assignedReleaseFilter)) return false
      if (scenarioReleaseFilter !== 'all' && !(scenario.associated_releases || []).some(release => release.name === scenarioReleaseFilter)) return false
      if (!query) return true
      return scenarioSearchText(scenario).includes(query)
    })
    return [...filteredScenarios].sort((a, b) => {
      const aValue = getScenarioSortValue(sortField === 'vusers' ? storedLoad(a) : a, sortField)
      const bValue = getScenarioSortValue(sortField === 'vusers' ? storedLoad(b) : b, sortField)
      if (aValue < bValue) return sortDirection === 'asc' ? -1 : 1
      if (aValue > bValue) return sortDirection === 'asc' ? 1 : -1
      return 0
    })
  }, [scenarios, scenarioQuery, scenarioReleaseFilter, sortField, sortDirection, storedLoad, assignedApplicationFilter, assignedReleaseFilter])

  const scenarioFederation = useLibraryFederation({
    kind: 'scenario',
    projectId: activeProjectId,
    onRefreshLocal: refresh,
    requireProjectScope: true,
  })

  const knownScenarioIds = useMemo(() => new Set(scenarios.map(scenario => scenario.id)), [scenarios])

  const federationRemoteScenarioRows = useMemo(() => {
    if (scenarioFederation.sourceFilter === 'local') return []
    if (scenarioReleaseFilter !== 'all' || assignedApplicationFilter !== 'all' || assignedReleaseFilter !== 'all') return []
    const query = scenarioQuery.trim().toLowerCase()
    return scenarioFederation.remoteItems.filter(item => {
      if (scenarioFederation.sourceFilter === 'all' && item.local_item_id && knownScenarioIds.has(item.local_item_id)) return false
      if (!query) return true
      return [item.name, item.protocol, item.project_id].filter(Boolean).join(' ').toLowerCase().includes(query)
    })
  }, [scenarioFederation.remoteItems, scenarioFederation.sourceFilter, knownScenarioIds, scenarioQuery, scenarioReleaseFilter, assignedApplicationFilter, assignedReleaseFilter])

  const showLocalScenarios = scenarioFederation.sourceFilter !== 'host'
  const visibleScenarioIds = useMemo(
    () => showLocalScenarios ? sorted.map(scenario => scenario.id) : [],
    [showLocalScenarios, sorted],
  )
  // Names shared by more than one saved scenario: their rows say so and show the reference.
  const nameCounts = useMemo(() => scenarioNameCounts(scenarios), [scenarios])
  const duplicateScenarioName = (scenario: StoredScenario) => (nameCounts.get(scenarioNameKey(scenario.name)) || 0) > 1
  // The library's filters that fold behind its Filters toggle, and how many are set.
  const scenarioFilterCount = [archiveState !== 'active', assignedApplicationFilter !== 'all', assignedReleaseFilter !== 'all', scenarioReleaseFilter !== 'all'].filter(Boolean).length
  // Nothing saved yet and nothing narrowing the list.
  const scenarioLibraryEmpty = scenariosLoadedFor === activeProjectId && scenarios.length === 0 && federationRemoteScenarioRows.length === 0 && scenarioFilterCount === 0 && !scenarioQuery.trim()
  const visibleLocalScenarios = useMemo(() => (showLocalScenarios ? sorted : []), [showLocalScenarios, sorted])
  const totalScenarioCatalogCount = visibleLocalScenarios.length + federationRemoteScenarioRows.length
  // Every library row is local unless a remote workspace contributes rows, so the Source column only appears then.
  const showScenarioSource = federationRemoteScenarioRows.length > 0
  const scenarioColumnCount = (canManageTests ? 1 : 0) + (showScenarioSource ? 1 : 0) + 9
  const scenarioCombinedRows = useMemo(() => ([
    ...visibleLocalScenarios.map(scenario => ({ kind: 'local' as const, scenario, key: scenario.id })),
    ...federationRemoteScenarioRows.map(item => ({ kind: 'remote' as const, item, key: `remote:${item.kind}:${item.id}` })),
  ]), [federationRemoteScenarioRows, visibleLocalScenarios])
  const virtualizeScenarioRows = scenarioCombinedRows.length > 100
  const scenarioRowVirtualizer = useVirtualizer({
    count: scenarioCombinedRows.length,
    getScrollElement: () => scenarioTableScrollRef.current,
    estimateSize: () => 38,
    overscan: 12,
  })
  const scenarioVirtualItems = virtualizeScenarioRows ? scenarioRowVirtualizer.getVirtualItems() : []
  const scenarioVirtualPaddingTop = scenarioVirtualItems.length > 0 ? scenarioVirtualItems[0].start : 0
  const scenarioVirtualPaddingBottom = scenarioVirtualItems.length > 0
    ? scenarioRowVirtualizer.getTotalSize() - scenarioVirtualItems[scenarioVirtualItems.length - 1].end
    : 0
  const renderedScenarioRows: Array<{ entry: (typeof scenarioCombinedRows)[number]; virtualItem: VirtualItem | null }> = virtualizeScenarioRows
    ? scenarioVirtualItems.map(virtualItem => ({ entry: scenarioCombinedRows[virtualItem.index], virtualItem }))
    : scenarioCombinedRows.map(entry => ({ entry, virtualItem: null }))
  const selectedVisibleScenarioIds = useMemo(
    () => visibleScenarioIds.filter(id => selectedScenarioIds.has(id)),
    [selectedScenarioIds, visibleScenarioIds],
  )

  useEffect(() => {
    const visible = new Set(visibleScenarioIds)
    setSelectedScenarioIds(current => {
      const next = new Set(Array.from(current).filter(id => visible.has(id)))
      return next.size === current.size ? current : next
    })
  }, [visibleScenarioIds])

  const inspectedScenario = useMemo(
    () => (inspectedScenarioId ? visibleLocalScenarios.find(scenario => scenario.id === inspectedScenarioId) || null : null),
    [inspectedScenarioId, visibleLocalScenarios],
  )
  const inspectedRemoteScenario = useMemo(
    () => (inspectedRemoteKey ? federationRemoteScenarioRows.find(item => `remote:${item.kind}:${item.id}` === inspectedRemoteKey) || null : null),
    [federationRemoteScenarioRows, inspectedRemoteKey],
  )
  useEffect(() => {
    if (inspectedScenarioId && !inspectedScenario) setInspectedScenarioId(null)
  }, [inspectedScenario, inspectedScenarioId])
  useEffect(() => {
    if (inspectedRemoteKey && !inspectedRemoteScenario) setInspectedRemoteKey(null)
  }, [inspectedRemoteKey, inspectedRemoteScenario])

  const handleSort = (field: typeof sortField) => {
    if (sortField === field) setSortDirection(prev => prev === 'asc' ? 'desc' : 'asc')
    else {
      setSortField(field)
      setSortDirection(field === 'vusers' || field === 'last_run_at' || field === 'last_run_ended_at' || field === 'result_count' ? 'desc' : 'asc')
    }
  }

  const handleScriptLibrarySort = (field: ScriptLibrarySortField) => {
    if (scriptLibrarySortField === field) {
      setScriptLibrarySortDirection(prev => prev === 'asc' ? 'desc' : 'asc')
    } else {
      setScriptLibrarySortField(field)
      setScriptLibrarySortDirection(field === 'created_at' || field === 'last_run_at' ? 'desc' : 'asc')
    }
  }

  const handleInnerSort = (field: typeof innerSortField) => {
    if (innerSortField === field) setInnerSortDirection(prev => prev === 'asc' ? 'desc' : 'asc')
    else { setInnerSortField(field); setInnerSortDirection('asc') }
  }

  const getSortedInnerRuns = (runs: TestSummary[]) => {
    return [...runs].sort((a, b) => {
      const aValue = getRunSortValue(a, innerSortField)
      const bValue = getRunSortValue(b, innerSortField)
      if (aValue < bValue) return innerSortDirection === 'asc' ? -1 : 1
      if (aValue > bValue) return innerSortDirection === 'asc' ? 1 : -1
      return 0
    })
  }

  const loadScenarioRuns = (scenario: StoredScenario, refresh = false) => scenarioRunHistory.load(scenario.id, api.listScenarioResults, refresh)
  const loadScenarioRunsRef = useRef(loadScenarioRuns)
  loadScenarioRunsRef.current = loadScenarioRuns
  const scenarioRunHistoryEntriesRef = useRef(scenarioRunHistory.entries)
  scenarioRunHistoryEntriesRef.current = scenarioRunHistory.entries

  useEffect(() => {
    if (!showForm || scenarioSourceMode !== 'existing' || !selectedCloneScenario) return
    const copying = wizardStep === 'scripts' && scenarioStartPath === 'copy'
    const editing = wizardStep === 'source' && Boolean(editingId)
    if (!copying && !editing) return
    if (!scenarioRunHistoryEntriesRef.current[selectedCloneScenario.id]) {
      void loadScenarioRunsRef.current(selectedCloneScenario)
    }
  }, [activeProjectId, editingId, scenarioSourceMode, scenarioStartPath, selectedCloneScenario, showForm, wizardStep])

  const inspectScenarioRow = (scenario: StoredScenario, forceRefreshRuns = true) => {
    setInspectedRemoteKey(null)
    setInspectedScenarioId(scenario.id)
    libraryRailState.openDetails()
    void loadScenarioRuns(scenario, forceRefreshRuns)
  }

  const inspectRemoteScenario = (item: LibraryCatalogItem) => {
    setInspectedScenarioId(null)
    setInspectedRemoteKey(`remote:${item.kind}:${item.id}`)
    libraryRailState.openDetails()
  }

  // Reset every builder field to a pristine "new scenario" state. Does not touch
  // showForm/view or the persisted draft — callers decide those.
  const resetBuilderToBlank = useCallback(() => {
    setInspectedStoredScenario(null)
    resetSharedBuilderState()
    setWizardStep('scripts')
    setMaxVisitedWizardIndex(0)
    setLinkedWizardIndex(0)
  }, [resetSharedBuilderState])

  const openCreate = useCallback(() => {
    if (!canManageTests) {
      setError('Current session can view scenarios but cannot create or edit them.')
      return
    }
    clearScenarioBuilderDraft()
    resetBuilderToBlank()
    setSelectedLibraryHelpTarget(null)
    setAuthoringDraft(readScenarioDraftCheckpoint(activeProjectId || ''))
    setSavedNotice('')
    setInspectingScenario(false)
    setShowForm(true)
    setShowPlans(false)
    emitScenarioRoute({ view: 'builder', scenarioStep: 'scripts' }, { notifyViewChange: true })
  }, [activeProjectId, canManageTests, emitScenarioRoute, resetBuilderToBlank])

  // Discard the in-progress draft and start a fresh blank scenario (stays in the builder).
  // Discarding builder work also undoes its autosaves, or it would come back as
  // "Resume draft": the checkpoint autosave replaced (an explicit Save draft
  // or a resumed draft) is put back, otherwise the autosave is removed.
  const discardAutosavedCheckpoint = useCallback(() => {
    const project = currentProjectIdRef.current || ''
    const saved = autosaveSavedAtRef.current
    const replaced = autosaveReplacedRef.current
    autosaveSavedAtRef.current = ''
    autosaveReplacedRef.current = null
    if (!saved) return
    const target = checkpointTargetRef.current
    const latest = readScenarioDraftCheckpoint(project, target)
    if (!latest || latest.savedAt !== saved) return
    try {
      if (replaced) saveScenarioAuthoringDraft(replaced, target)
      else clearScenarioAuthoringDraft(project, target)
      setAuthoringDraft(readScenarioDraftCheckpoint(project))
    } catch { /* best effort */ }
  }, [])

  const startBlankScenario = useCallback(async () => {
    if (!(await confirmAction('Discard this in-progress scenario draft and start over with a blank builder?', { title: 'Discard scenario draft', confirmLabel: 'Discard draft', destructive: true }))) return
    clearScenarioBuilderDraft()
    discardAutosavedCheckpoint()
    resetBuilderToBlank()
    emitScenarioRoute({ view: 'builder', scenarioStep: 'scripts' })
  }, [discardAutosavedCheckpoint, emitScenarioRoute, resetBuilderToBlank])

  const openScenarioLibrary = useCallback(() => {
    resetBuilderToBlank()
    setSelectedLibraryHelpTarget(null)
    setAuthoringDraft(readScenarioDraftCheckpoint(activeProjectId || ''))
    setInspectingScenario(false)
    setShowForm(false)
    setShowPlans(false)
    emitScenarioRoute({ view: 'library' }, { notifyViewChange: true })
  }, [activeProjectId, emitScenarioRoute, resetBuilderToBlank])

  const openExecutionPlans = useCallback(() => {
    resetBuilderToBlank()
    setSelectedLibraryHelpTarget(null)
    setInspectingScenario(false)
    setShowForm(false)
    setShowPlans(true)
    emitScenarioRoute({ view: 'plans' }, { notifyViewChange: true })
  }, [emitScenarioRoute, resetBuilderToBlank])

  const guardedOpenCreate = useCallback(() => {
    runGuarded(openCreate)
  }, [openCreate, runGuarded])

  const guardedOpenScenarioLibrary = useCallback(() => {
    runGuarded(openScenarioLibrary)
  }, [openScenarioLibrary, runGuarded])

  const guardedOpenExecutionPlans = useCallback(() => {
    runGuarded(openExecutionPlans)
  }, [openExecutionPlans, runGuarded])

  const addScenarioToPlan = useCallback((scenarioId: string) => {
    runGuarded(() => {
      setPlanSeedScenarioId(scenarioId)
      openExecutionPlans()
    })
  }, [openExecutionPlans, runGuarded])

  const scenarioPageControls = useMemo(() => (
    <PageViewToggle<'library' | 'builder' | 'plans' | 'inspect'>
      value={showPlans ? 'plans' : inspectingScenario ? 'inspect' : showForm ? 'builder' : 'library'}
      ariaLabel="Scenario page view"
      className="scenario-page-toggle topbar-page-section-toggle"
      onChange={view => {
        if (view === 'library') guardedOpenScenarioLibrary()
        else if (view === 'plans') guardedOpenExecutionPlans()
        else if (view === 'builder') guardedOpenCreate()
      }}
      options={[
        { value: 'library', label: 'Scenario library' },
        ...(inspectingScenario ? [{ value: 'inspect' as const, label: 'Inspect scenario' }] : []),
        { value: 'builder', label: 'Scenario builder', disabled: !canManageTests },
        { value: 'plans', label: 'Execution plans' },
      ]}
    />
  ), [canManageTests, guardedOpenCreate, guardedOpenExecutionPlans, guardedOpenScenarioLibrary, inspectingScenario, showForm, showPlans])

  const scenarioTopbarContribution = useMemo(() => ({
    id: 'scenario-page',
    title: showPlans ? 'Execution plans' : inspectingScenario ? 'Inspect scenario' : showForm ? 'Scenario builder' : 'Scenario library',
    controls: scenarioPageControls,
    priority: 10,
  }), [inspectingScenario, scenarioPageControls, showForm, showPlans])

  // openEditFrom binds the builder to scenario as loaded with baseline, the
  // durable revision that scenario body describes.
  const openEditFrom = (
    scenario: StoredScenario,
    baseline: ScenarioAuthoringBaseline | null,
    options?: { step?: ScenarioWizardStep; duplicate?: boolean; inspect?: boolean; syncRoute?: boolean },
  ) => {
    resetBuilderToBlank()
    if (!options?.duplicate && !options?.inspect && scenario.id) {
      checkpointTargetRef.current = `scenario:${scenario.id}`
      const targetDraft = readScenarioDraftCheckpoint(activeProjectId || '', checkpointTargetRef.current)
      setAuthoringDraft(targetDraft || readScenarioDraftCheckpoint(activeProjectId || ''))
    } else if (!options?.inspect) {
      setAuthoringDraft(readScenarioDraftCheckpoint(activeProjectId || ''))
    }
    const loadedRelease = scenario.library_assignment?.releases[0]?.id || ''
    setScenarioReleaseId(loadedRelease)
    setLoadedScenarioReleaseLabel((scenario.library_assignment?.releases || []).map(release => release.name).filter(Boolean).join(', '))
    scenarioReleaseLoadedRef.current = loadedRelease
    const fallbackScriptId = scripts[0]?.id || ''
    const nextForm = scenarioFormStateFromStoredScenario(scenario, fallbackScriptId)
    const storedClosed = nextForm.goal_config?.workload_shape_config?.closed_vuser
    const storedGoalDriven = nextForm.goal_config?.workload_shape_config?.goal_driven
    goalGuardrailsEditedRef.current = nextForm.scenario_mode === 'goal_oriented'
      && (nextForm.goal_config?.min_vusers !== undefined || nextForm.goal_config?.max_vusers !== undefined)
    setGoalArtModes(Object.fromEntries(Object.entries(storedGoalDriven?.groups || {}).map(([key, definition]) => [key, definition.art?.basis || 'manual'])))
    setGoalArtUnits({})
    const storedBaselineId = Object.values(storedGoalDriven?.groups || {}).find(definition => definition.art?.basis === 'baseline')?.art?.baseline_test_id || ''
    setGoalBaselineId(storedBaselineId)
    if (storedBaselineId) void loadCompletedGoalBaselines()
    closedRampDownEnabledOnceRef.current = new Set(storedClosed
      ? storedClosed.scope === 'group' ? Object.keys(storedClosed.groups || {}) : ['scenario']
      : [])
    setEditingId(options?.duplicate ? null : scenario.id)
    const serializedNextForm = JSON.stringify(nextForm)
    editingBaselineFormRef.current = serializedNextForm
    resumedBaselineTagRef.current = ''
    editingBaselineUpdatedAtRef.current = scenario.updated_at || ''
    setScenarioBaseline(baseline)
    applyLoadedForm(nextForm, serializedNextForm)
    setSlaGroupKeys(allocateTransactionSlaGroupKeys(Math.max(1, nextForm.groups.length)))
    setStageGroupIndex(0)
    setSelectedLoadModelTemplateId('')
    originalShapeIdRef.current = scenarioShapeId(scenario)
    setSelectedShapeId(originalShapeIdRef.current)
    setSelectedCloneScenarioId(scenario.id)
    const storedSourceMode: ScenarioSourceMode = scenario.workload_shape_id === CSV_DRIVEN_SHAPE_ID ? 'csv_driven' : scenario.traffic_profile ? 'traffic_profile' : 'existing'
    setScenarioSourceMode(storedSourceMode)
    setScenarioStartChoice(storedSourceMode)
    setModelFamilyChoice('')
    setScenarioStartPath('new')
    setScenarioCloneQuery('')
    setScriptSelectionTargetIndex(null)
    setRuntimeScope('defaults')
    const nextStep = options?.inspect ? 'review' : (options?.step ?? 'scripts')
    // A link to Run settings may name its tab, and a reload keeps it.
    chooseRunSettingsTab(nextStep === 'run' ? routedRunSettingsTab(currentRouteTargetRef.current) : 'scenario')
    setWizardStep(nextStep)
    // A saved scenario has been through every step: each shows as done (when
    // valid) and Save is offered on each, so a rename needs no Next clicks.
    setMaxVisitedWizardIndex(scenarioWizardSteps.length - 1)
    setLoadModelValidation(null)
    setLoadModelValidationError('')
    setInspectedStoredScenario(options?.inspect ? scenario : null)
    setInspectingScenario(Boolean(options?.inspect))
    setShowForm(!options?.inspect)
    setShowPlans(false)
    if (options?.syncRoute !== false) {
      if (options?.inspect) {
        emitScenarioRoute({ view: 'inspect', scenarioId: scenario.id }, { notifyViewChange: true })
      } else {
        emitScenarioRoute({
          view: 'builder',
          ...(options?.duplicate ? {} : { scenarioId: scenario.id }),
          scenarioStep: nextStep,
        }, { notifyViewChange: true })
      }
    }
  }

  // Editing reads the scenario first: the form is built from the same durable
  // body as the baseline whose tag its save presents, never from a list row
  // that may be stale.
  // Edit opens at Start, or at the step the author asked for from the library.
  // Opens a saved scenario for editing; says whether it opened, failed (with
  // the reason shown) or was set aside for a newer request.
  const openEdit = async (scenario: StoredScenario, step: ScenarioWizardStep = 'scripts', options?: { supersede?: boolean; routeScenarioId?: string }): Promise<'opened' | 'failed' | 'skipped'> => {
    if (assigningScenarioIds.has(scenario.id) || (!options?.supersede && openingScenarioIdRef.current === scenario.id)) return 'skipped'
    if (!canManageTests) {
      setError('Current session can view scenarios but cannot create or edit them.')
      return 'failed'
    }
    const generation = ++scenarioOpenGenerationRef.current
    const scopeProjectId = activeProjectId
    openingScenarioIdRef.current = scenario.id
    setOpeningScenarioId(scenario.id)
    try {
      const fresh = await api.getScenario(scenario.id)
      if (
        generation !== scenarioOpenGenerationRef.current ||
        currentProjectIdRef.current !== scopeProjectId ||
        (options?.routeScenarioId !== undefined && currentRouteTargetRef.current.initialScenarioId !== options.routeScenarioId)
      ) return 'skipped'
      if (!fresh?.id || fresh.id !== scenario.id) throw new Error('The controller returned an incomplete scenario. Refresh the library and try again.')
      // As in the library, where Edit is disabled for it: an archived scenario is restored first.
      if (fresh.archived_at) throw new Error(`${fresh.name || 'This scenario'} is archived. Restore it from the Scenario library to edit it.`)
      let baseline: ScenarioAuthoringBaseline | null = null
      try { baseline = scenarioBaselineFromRead(fresh, scopeProjectId || undefined) } catch { baseline = null }
      openEditFrom(fresh, baseline, { step })
      if (!baseline) setScenarioConflict({ reason: scenarioRevisionUnsupported, loading: false, current: null })
      return 'opened'
    } catch (err: unknown) {
      if (
        generation !== scenarioOpenGenerationRef.current ||
        currentProjectIdRef.current !== scopeProjectId ||
        (options?.routeScenarioId !== undefined && currentRouteTargetRef.current.initialScenarioId !== options.routeScenarioId)
      ) return 'skipped'
      setError(getErrorMessage(err, 'Unable to load the scenario for editing'))
      return 'failed'
    } finally {
      if (generation === scenarioOpenGenerationRef.current) {
        openingScenarioIdRef.current = ''
        setOpeningScenarioId('')
      }
    }
  }
  const openInspect = async (scenario: StoredScenario, options?: { supersede?: boolean; routeScenarioId?: string }): Promise<'opened' | 'failed' | 'skipped'> => {
    if (!options?.supersede && openingScenarioIdRef.current === scenario.id) return 'skipped'
    const generation = ++scenarioOpenGenerationRef.current
    const scopeProjectId = activeProjectId
    openingScenarioIdRef.current = scenario.id
    setOpeningScenarioId(scenario.id)
    try {
      const fresh = await api.getScenario(scenario.id)
      if (
        generation !== scenarioOpenGenerationRef.current ||
        currentProjectIdRef.current !== scopeProjectId ||
        (options?.routeScenarioId !== undefined && currentRouteTargetRef.current.initialScenarioId !== options.routeScenarioId)
      ) return 'skipped'
      if (!fresh?.id || fresh.id !== scenario.id) throw new Error('The controller returned an incomplete scenario. Refresh the library and try again.')
      openEditFrom(fresh, null, { inspect: true })
      return 'opened'
    } catch (err: unknown) {
      if (
        generation !== scenarioOpenGenerationRef.current ||
        currentProjectIdRef.current !== scopeProjectId ||
        (options?.routeScenarioId !== undefined && currentRouteTargetRef.current.initialScenarioId !== options.routeScenarioId)
      ) return 'skipped'
      setError(getErrorMessage(err, 'Unable to load the scenario for inspection'))
      return 'failed'
    } finally {
      if (generation === scenarioOpenGenerationRef.current) {
        openingScenarioIdRef.current = ''
        setOpeningScenarioId('')
      }
    }
  }
  // A link that names a scenario (Shared assets' Used by) opens it once access
  // is known; a role that cannot edit gets the library and the reason.
  const openEditRef = useRef(openEdit)
  openEditRef.current = openEdit
  const openInspectRef = useRef(openInspect)
  openInspectRef.current = openInspect
  const openedScenarioLinkRef = useRef('')
  useEffect(() => {
    if (!initialScenarioId || initialView === 'inspect') {
      openedScenarioLinkRef.current = ''
      return
    }
    if (!effectiveAccessLoaded || !activeProjectId) return
    const key = `${activeProjectId}:${initialScenarioId}:${initialScenarioStep || ''}`
    const current = currentBuilderStateRef.current
    if (current.showForm && current.editingId === initialScenarioId && !projectDraftRef.current?.id) {
      openedScenarioLinkRef.current = key
      const targetStep = initialScenarioStep || 'scripts'
      if (current.wizardStep !== targetStep) {
        markWizardStepVisited(targetStep)
        setWizardStep(targetStep)
      }
      if (targetStep === 'run') chooseRunSettingsTab(routedRunSettingsTab(currentRouteTargetRef.current))
      return
    }
    if (openedScenarioLinkRef.current === key) return
    if (assigningScenarioIds.has(initialScenarioId)) return
    openedScenarioLinkRef.current = key
    const requestedScenarioId = initialScenarioId
    const requestedProjectId = activeProjectId
    void openEditRef.current({ id: initialScenarioId } as StoredScenario, initialScenarioStep, { supersede: true, routeScenarioId: requestedScenarioId }).then(outcome => {
      // A scenario that cannot be opened leaves the library showing why, not an empty builder.
      if (
        outcome === 'failed' &&
        currentRouteTargetRef.current.initialScenarioId === requestedScenarioId &&
        currentRouteTargetRef.current.activeProjectId === requestedProjectId
      ) {
        setShowForm(false)
        emitScenarioRoute({ view: 'library' }, { replace: true, notifyViewChange: true })
      } else if (
        outcome === 'skipped' &&
        currentRouteTargetRef.current.initialScenarioId === requestedScenarioId &&
        currentRouteTargetRef.current.activeProjectId === requestedProjectId &&
        !openingScenarioIdRef.current &&
        currentBuilderStateRef.current.editingId !== requestedScenarioId &&
        openedScenarioLinkRef.current === key
      ) {
        openedScenarioLinkRef.current = ''
      }
    })
  }, [activeProjectId, assigningScenarioIds, chooseRunSettingsTab, effectiveAccessLoaded, emitScenarioRoute, initialScenarioId, initialScenarioRunTab, initialScenarioStep, initialView, markWizardStepVisited])

  const openedInspectLinkRef = useRef('')
  useEffect(() => {
    if (initialView !== 'inspect') {
      openedInspectLinkRef.current = ''
      return
    }
    if (!initialScenarioId) {
      setInspectingScenario(false)
      emitScenarioRoute({ view: 'library' }, { replace: true, notifyViewChange: true })
      return
    }
    if (!effectiveAccessLoaded || !activeProjectId) return
    const key = `${activeProjectId}:${initialScenarioId}`
    if (inspectingScenario && editingId === initialScenarioId) {
      openedInspectLinkRef.current = key
      return
    }
    if (openedInspectLinkRef.current === key) return
    openedInspectLinkRef.current = key
    const requestedScenarioId = initialScenarioId
    const requestedProjectId = activeProjectId
    void openInspectRef.current({ id: initialScenarioId } as StoredScenario, { supersede: true, routeScenarioId: requestedScenarioId }).then(outcome => {
      if (
        outcome === 'failed' &&
        currentRouteTargetRef.current.initialScenarioId === requestedScenarioId &&
        currentRouteTargetRef.current.activeProjectId === requestedProjectId
      ) {
        setInspectingScenario(false)
        emitScenarioRoute({ view: 'library' }, { replace: true, notifyViewChange: true })
      } else if (
        outcome === 'skipped' &&
        currentRouteTargetRef.current.initialScenarioId === requestedScenarioId &&
        currentRouteTargetRef.current.activeProjectId === requestedProjectId &&
        !openingScenarioIdRef.current &&
        currentBuilderStateRef.current.editingId !== requestedScenarioId &&
        openedInspectLinkRef.current === key
      ) {
        openedInspectLinkRef.current = ''
      }
    })
  }, [activeProjectId, editingId, effectiveAccessLoaded, emitScenarioRoute, initialScenarioId, initialView, inspectingScenario])

  // A link that names a project draft (an import's "Create a scenario") opens
  // it once access is known, as a scenario link does, and leaves the library
  // showing why when it cannot.
  const openProjectDraftRef = useRef<(summary: ScenarioDraftSummary, step?: ScenarioWizardStep, options?: { routeDraftId?: string }) => Promise<'opened' | 'failed' | 'skipped'>>(async () => 'skipped')
  const openedDraftLinkRef = useRef('')
  useEffect(() => {
    if (!initialScenarioDraftId) {
      openedDraftLinkRef.current = ''
      return
    }
    if (!effectiveAccessLoaded || !activeProjectId) return
    const key = `${activeProjectId}:${initialScenarioDraftId}:${initialScenarioStep || ''}`
    const current = currentBuilderStateRef.current
    if (current.showForm && projectDraftRef.current?.id === initialScenarioDraftId) {
      openedDraftLinkRef.current = key
      const targetStep = initialScenarioStep || 'scripts'
      if (current.wizardStep !== targetStep) {
        markWizardStepVisited(targetStep)
        setWizardStep(targetStep)
      }
      if (targetStep === 'run') chooseRunSettingsTab(routedRunSettingsTab(currentRouteTargetRef.current))
      return
    }
    if (openedDraftLinkRef.current === key) return
    openedDraftLinkRef.current = key
    const requestedDraftId = initialScenarioDraftId
    const requestedProjectId = activeProjectId
    void openProjectDraftRef.current({ id: initialScenarioDraftId, name: '' } as ScenarioDraftSummary, initialScenarioStep, { routeDraftId: requestedDraftId }).then(outcome => {
      if (
        outcome === 'failed' &&
        currentRouteTargetRef.current.initialScenarioDraftId === requestedDraftId &&
        currentRouteTargetRef.current.activeProjectId === requestedProjectId
      ) {
        setShowForm(false)
        emitScenarioRoute({ view: 'library' }, { replace: true, notifyViewChange: true })
      }
    })
  }, [activeProjectId, chooseRunSettingsTab, effectiveAccessLoaded, emitScenarioRoute, initialScenarioDraftId, initialScenarioRunTab, initialScenarioStep, markWizardStepVisited])

  const duplicateScenario = (scenario: StoredScenario) => {
    if (!canManageTests) {
      setError('Current session can view scenarios but cannot create or edit them.')
      return
    }
    openEditFrom(scenario, null, { duplicate: true })
    setEditingId(null)
    // The copy is a new scenario with no release yet. It starts with the
    // source's release only when that release belongs to the active application.
    const activeApplicationId = applicationContext?.activeApplication?.id
    const sourceRelease = scenario.library_assignment?.releases[0]
    scenarioReleaseLoadedRef.current = ''
    setScenarioReleaseId(sourceRelease && activeApplicationId && sourceRelease.application_id === activeApplicationId ? sourceRelease.id : '')
    editingBaselineFormRef.current = ''
    resumedBaselineTagRef.current = ''
    editingBaselineUpdatedAtRef.current = ''
    setForm(prev => ({
      ...prev,
      name: `${scenario.name} (Copy)`,
    }))
  }

  const selectScenarioSourceMode = (mode: ScenarioSourceMode) => {
    setScenarioSourceMode(mode)
    setScenarioStartChoice(mode)
    setLoadModelValidation(null)
    setLoadModelValidationError('')
    if (mode !== scenarioSourceMode) {
      if (mode === 'traffic_profile' || mode === 'csv_driven') {
        if (scenarioSourceMode === 'traffic_profile' || scenarioSourceMode === 'csv_driven') {
          if (selectedShapeId === PRODUCTION_REPLAY_SHAPE_ID || selectedShapeId === CSV_DRIVEN_SHAPE_ID) {
            setSelectedShapeId('')
            setSelectedCloneScenarioId('')
          }
          setForm(previous => previous.traffic_profile ? { ...previous, traffic_profile: undefined } : previous)
        }
      } else {
        setSelectedCloneScenarioId('')
        setSelectedLoadModelTemplateId('')
        setSelectedShapeId('')
        // A profile belongs to the source it was built from: another source starts without one.
        setForm(previous => previous.traffic_profile ? { ...previous, traffic_profile: undefined } : previous)
      }
    }
    setModelFamilyChoice('')
    setWizardStepAndRoute(mode === 'existing' ? 'scripts' : 'source')
  }

  // Script and group fixes live on the New scenario path of the Start step.
  const openScriptComposition = () => {
    setScenarioStartPath('new')
    setWizardStepAndRoute('scripts')
  }

  // A jump from another step unmounts the button pressed: move focus to where
  // the user landed so keyboard and screen-reader users are not left on <body>.
  const focusAfterJump = (elementId: string) => {
    window.setTimeout(() => document.getElementById(elementId)?.focus(), 0)
  }
  const openParametersTab = () => {
    openRunSettingsTarget('parameters')
    focusAfterJump('scenario-run-settings-parameters-tab')
  }
  const openDataStep = () => {
    setWizardStepAndRoute('data')
    focusAfterJump('scenario-data-step-heading')
  }
  const openRunSettingsTarget = (tab: RunSettingsTab, section: ScenarioSettingsSection = 'composition') => {
    chooseRunSettingsTab(tab)
    if (tab === 'scenario') setScenarioSettingsSection(section)
    setWizardStepAndRoute('run')
  }

  // A script detour unmounts the builder, and with it the monitor bindings
  // editor, whose unsaved selections would be lost without a prompt.
  const monitorBindingsBlockDetour = () => {
    if (!monitorBindingsDirty) return false
    setError(MONITOR_BINDINGS_DETOUR_ERROR)
    // Create/Import script are offered in the script picker dialog: close it,
    // or its modal lock would outlive its step.
    setScriptSelectionTargetIndex(null)
    openRunSettingsTarget('monitoring')
    return true
  }

  // Every entry into the script editor detour checks unsaved monitor bindings first.
  const startScriptDetour = (target: { scriptId: string; dataSource?: string; parameter?: string }) => {
    if (!monitorBindingsBlockDetour()) openScriptDetour(target)
  }

  const selectModelFamily = (familyId: ScenarioModelFamilyId) => {
    setModelFamilyChoice(familyId)
    const browsingTrafficSource = scenarioSourceMode === 'traffic_profile' || scenarioSourceMode === 'csv_driven'
    // A draft without a load model takes the family's recommended variant (its
    // primary shape) with the family, so one pick and Next is enough. Until
    // the author picks a variant or reaches Run settings, that pick is the
    // family's, so another family replaces it. A chosen, templated or copied
    // model is replaced only by picking a variant.
    const autoPicked = Boolean(selectedShapeId) && selectedShapeId === autoPickedShapeRef.current && maxVisitedWizardIndex < RUN_SETTINGS_STEP_INDEX
    if (familyId !== 'traffic-profile' && browsingTrafficSource) {
      if (Boolean(form.traffic_profile) && (selectedShapeId === PRODUCTION_REPLAY_SHAPE_ID || selectedShapeId === CSV_DRIVEN_SHAPE_ID)) {
        const appliedMode = selectedShapeId === CSV_DRIVEN_SHAPE_ID ? 'csv_driven' : 'traffic_profile'
        setScenarioSourceMode(appliedMode)
        setScenarioStartChoice(appliedMode)
        return
      }
      if (selectedCloneScenarioId && !selectedLoadModelTemplateId) {
        setScenarioSourceMode('existing')
        setScenarioStartChoice('existing')
        return
      }
      if (Boolean(selectedLoadModelTemplateId) || (Boolean(selectedShapeId) && !autoPicked && selectedShapeId !== PRODUCTION_REPLAY_SHAPE_ID && selectedShapeId !== CSV_DRIVEN_SHAPE_ID)) {
        setScenarioSourceMode('shape')
        setScenarioStartChoice('shape')
        return
      }
    }
    if (autoPicked && shapeFamilyFor(selectedShapeId) === familyId) {
      if (browsingTrafficSource) {
        setScenarioSourceMode('shape')
        setScenarioStartChoice('shape')
      }
      return
    }
    if ((selectedShapeId && !autoPicked) || selectedLoadModelTemplateId || selectedCloneScenarioId || scenarioSourceMode === 'existing') return
    const family = modelFamilies.find(item => item.id === familyId)
    // Traffic Profile needs a source, so it has no variant to take on the
    // author's behalf. Goal-Driven's only variant seeds TPS pacing and
    // guardrails, so it is taken when the author goes on (Next), not while
    // they look at it.
    if (family && family.shapeIds[0] === family.primaryShapeId && familyId !== 'traffic-profile' && familyId !== 'goal') {
      selectShapeOption(family.primaryShapeId, true)
    } else {
      if (autoPicked) {
        autoPickedShapeRef.current = ''
        setSelectedShapeId('')
      }
      if (familyId !== 'traffic-profile' && (!selectedShapeId || autoPicked) && !selectedLoadModelTemplateId) {
        if (scenarioSourceMode !== 'shape') setScenarioSourceMode('shape')
        if (scenarioStartChoice) setScenarioStartChoice('')
      } else if (scenarioStartChoice === 'shape' && !selectedLoadModelTemplateId && scenarioSourceMode === 'shape' && (!selectedShapeId || autoPicked)) {
        setScenarioStartChoice('')
      }
    }
  }

  // Copying brings the source scenario's scripts. When the draft already has scripts,
  // the operator decides whether they are replaced or kept.
  const requestCloneScenario = (scenario: StoredScenario) => {
    const incoming = scenarioFormStateFromStoredScenario(scenario, scripts[0]?.id || '', true)
    if (scenarioScriptConflict(form.groups, incoming.groups)) {
      setPendingCloneScenario(scenario)
      return
    }
    cloneScenarioDraft(scenario, 'replace')
  }

  const cloneScenarioDraft = (scenario: StoredScenario, scriptChoice: 'replace' | 'keep') => {
    setPendingCloneScenario(null)
    const fallbackScriptId = scripts[0]?.id || ''
    const clonedForm = scenarioFormStateFromStoredScenario(scenario, fallbackScriptId, true)
    const storedClosed = clonedForm.goal_config?.workload_shape_config?.closed_vuser
    const storedGoalDriven = clonedForm.goal_config?.workload_shape_config?.goal_driven
    goalGuardrailsEditedRef.current = clonedForm.scenario_mode === 'goal_oriented'
      && (clonedForm.goal_config?.min_vusers !== undefined || clonedForm.goal_config?.max_vusers !== undefined)
    setGoalArtModes(Object.fromEntries(Object.entries(storedGoalDriven?.groups || {}).map(([key, definition]) => [key, definition.art?.basis || 'manual'])))
    setGoalArtUnits({})
    const storedBaselineId = Object.values(storedGoalDriven?.groups || {}).find(definition => definition.art?.basis === 'baseline')?.art?.baseline_test_id || ''
    setGoalBaselineId(storedBaselineId)
    if (storedBaselineId) void loadCompletedGoalBaselines()
    closedRampDownEnabledOnceRef.current = new Set(storedClosed
      ? storedClosed.scope === 'group' ? Object.keys(storedClosed.groups || {}) : ['scenario']
      : [])
    setEditingId(null)
    editingBaselineFormRef.current = ''
    resumedBaselineTagRef.current = ''
    editingBaselineUpdatedAtRef.current = ''
    observerRoleSnapshotsRef.current.clear()
    setExpandedPlacementGroups(new Set())
    let keptScripts: ReturnType<typeof mergeCloneWithScriptSelections> | null = null
    if (scriptChoice === 'keep') {
      const merged = mergeCloneWithScriptSelections(currentDraftRef.current.form, clonedForm)
      keptScripts = merged
      setForm(merged.form)
      setSlaGroupKeys(allocateTransactionSlaGroupKeys(Math.max(1, merged.form.groups.length)))
      setInputsNotice(
        merged.droppedOverrideGroups.length > 0
          ? `The copied scenario's parameter overrides were not applied to ${merged.droppedOverrideGroups.join(', ')}: you kept a different script there.`
          : '',
      )
    } else {
      setForm(current => ({ ...clonedForm, name: current.name.trim() ? current.name : clonedForm.name }))
      setSlaGroupKeys(allocateTransactionSlaGroupKeys(Math.max(1, clonedForm.groups.length)))
      setInputsNotice('')
    }
    setSavedInputWarnings([])
    setStageGroupIndex(0)
    setSelectedLoadModelTemplateId('')
    setSelectedShapeId(scenario.workload_shape_id || (scenario.traffic_profile ? PRODUCTION_REPLAY_SHAPE_ID : ''))
    autoPickedShapeRef.current = ''
    setSelectedCloneScenarioId(scenario.id)
    const clonedSourceMode: ScenarioSourceMode = scenario.workload_shape_id === CSV_DRIVEN_SHAPE_ID ? 'csv_driven' : scenario.traffic_profile ? 'traffic_profile' : 'existing'
    setScenarioSourceMode(clonedSourceMode)
    setScenarioStartChoice(clonedSourceMode)
    setScriptSelectionTargetIndex(null)
    setRuntimeScope('defaults')
    chooseRunSettingsTab('scenario')
    setScenarioSettingsSection('composition')
    setLoadModelValidation(null)
    setLoadModelValidationError('')
    setSlaDraftState(emptyTransactionSLADraftState())
    setModelFamilyChoice('')
    markWizardStepVisited('source')
    setSavedNotice([copiedMaskedCredentialNotice(scenario), clearedCopiedCredentialNotice(keptScripts?.credentialsCleared ?? [])].filter(Boolean).join(' '))
    void loadScenarioRuns(scenario)
  }

  // Single form-seeding path shared by the starter-template button and the workload-shape
  // catalog. Shape-controlled fields are refreshed while authored per-group script,
  // role, initialization, iteration, runtime, and placement settings are retained.
  const seedFormFromScenario = (seed: ScenarioSeed) => {
    const minGroupCount = seed.groups && seed.groups.length > 0 ? seed.groups.length : 1
    setSlaGroupKeys(prev => resizeTransactionSlaGroupKeys(prev, Math.max(minGroupCount, prev.length, 1)))
    setForm(prev => {
      // A shape owns its demand bounds and workload configuration. Other authored
      // guardrails survive unless the seed explicitly replaces that field.
      const authoredGuardrails = goalConfigFromForm(prev)
      delete authoredGuardrails.target_average_tps
      delete authoredGuardrails.min_vusers
      delete authoredGuardrails.max_vusers
      delete authoredGuardrails.workload_shape_config
      const seededGoal: GoalConfig = { ...authoredGuardrails, ...structuredClone(seed.goal || {}) }
      return {
      ...prev,
      // A shape or template sets the load itself: a traffic profile no longer applies.
      traffic_profile: undefined,
      duration: seed.duration || prev.duration,
      scenario_mode: seed.scenario_mode || 'vuser_driven',
      script_shakeout: seed.script_shakeout ?? prev.script_shakeout,
      resource_baseline: seed.resource_baseline ?? prev.resource_baseline,
      groups: reseedScenarioGroups(seed.groups, prev.groups, groupProtocol),
      goal_config: Object.keys(seededGoal).length ? seededGoal : undefined,
      runtime_settings: seededScenarioRuntime(prev.runtime_settings, seed),
      }
    })
  }

  // auto marks a variant the builder picked with its model family rather than
  // one the author picked.
  const selectShapeOption = (shapeId: string, auto = false) => {
    autoPickedShapeRef.current = auto ? shapeId : ''
    setPendingTemplateReplace(null)
    setModelFamilyChoice('')
    if (shapeId === PRODUCTION_REPLAY_SHAPE_ID) {
      setSelectedShapeId('')
      setSelectedCloneScenarioId('')
      setSelectedLoadModelTemplateId('')
      setLoadModelValidation(null)
      setLoadModelValidationError('')
      setScenarioSourceMode('traffic_profile')
      setScenarioStartChoice('traffic_profile')
      setScriptSelectionTargetIndex(null)
      markWizardStepVisited('source')
      setWizardStepAndRoute('source')
      return
    }
    if (shapeId === CSV_DRIVEN_SHAPE_ID) {
      setSelectedShapeId('')
      setSelectedCloneScenarioId('')
      setSelectedLoadModelTemplateId('')
      setLoadModelValidation(null)
      setLoadModelValidationError('')
      setScenarioSourceMode('csv_driven')
      setScenarioStartChoice('csv_driven')
      setScriptSelectionTargetIndex(null)
      markWizardStepVisited('source')
      setWizardStepAndRoute('source')
      return
    }
    const preset = getScenarioShapePreset(shapeId)
    const shapeChanged = shapeId !== selectedShapeId
    // Any other shape sets the load itself, so an applied traffic profile goes.
    setForm(previous => previous.traffic_profile ? { ...previous, traffic_profile: undefined } : previous)
    setSelectedShapeId(shapeId)
    setSelectedCloneScenarioId('')
    setSelectedLoadModelTemplateId('')
    setLoadModelValidation(null)
    setLoadModelValidationError('')
    setScenarioSourceMode('shape')
    setScenarioStartChoice('shape')
    setScriptSelectionTargetIndex(null)
    if (preset && shapeChanged) {
      const seed = adaptScenarioShapeDefaults(shapeId, scenarioSeedFromPreset(preset), {
        duration: form.duration,
        groups: form.groups,
        goalTps: form.goal_config?.target_average_tps,
      })
      if (shapeId === 'closed-vuser') closedRampDownEnabledOnceRef.current.clear()
	  if (shapeId === 'open-arrival-rate' || shapeId === 'goal-based') goalGuardrailsEditedRef.current = false
      seedFormFromScenario(seed)
			if (shapeId === 'stepped-ramp') updateSteppedRamp(undefined, 'scenario')
			if (shapeId === 'closed-vuser') updateClosedVUser(undefined, 'scenario')
			if (shapeId === 'open-arrival-rate' || shapeId === 'goal-based') updateGoalDriven()
    }
    setStageGroupIndex(0)
    // Picking a variant selects it; Next moves on to its settings, opened at
    // the tab this variant recommends.
    chooseRunSettingsTab(preset?.recommendedRunTab ?? 'scenario')
    markWizardStepVisited('source')
  }

  // confirmed skips the notice for a template whose runtime settings replace authored defaults.
  const applyLoadModelTemplate = (templateId: string, confirmed = false) => {
    const template = loadModelTemplates.find(item => item.id === templateId)
    const seed = template ? adaptScenarioShapeDefaults(template.shape_id, scenarioSeedFromTemplate(template), {
      duration: form.duration,
      groups: form.groups,
      goalTps: form.goal_config?.target_average_tps,
    }) : undefined
    const replaced = seed && !confirmed ? scenarioRuntimeSectionsReplacedBySeed(form.runtime_settings, seed) : []
    if (template && replaced.length > 0) {
      setPendingTemplateReplace({ templateId, name: template.name, sections: replaced })
      return
    }
    setPendingTemplateReplace(null)
    autoPickedShapeRef.current = ''
    setSelectedLoadModelTemplateId(templateId)
    setLoadModelValidation(null)
    setLoadModelValidationError('')
    if (!template || !seed) return
    setSelectedShapeId(template.shape_id)
    setSelectedCloneScenarioId('')
    setScenarioSourceMode('shape')
    setScenarioStartChoice('shape')
    setScriptSelectionTargetIndex(null)
    setStageGroupIndex(0)
    markWizardStepVisited('source')
    if (template.shape_id === 'closed-vuser') closedRampDownEnabledOnceRef.current.clear()
	if (template.shape_id === 'open-arrival-rate' || template.shape_id === 'goal-based') goalGuardrailsEditedRef.current = false
    seedFormFromScenario(seed)
		if (template.shape_id === 'stepped-ramp') updateSteppedRamp(undefined, 'scenario')
		if (template.shape_id === 'closed-vuser') updateClosedVUser(undefined, 'scenario')
		if (template.shape_id === 'open-arrival-rate' || template.shape_id === 'goal-based') updateGoalDriven()
  }

  async function loadCompletedGoalBaselines() {
	const projectId = activeProjectId
	const scopeGeneration = scenarioDraftGenerationRef.current
	const requestGeneration = ++goalBaselineSelectionGenerationRef.current
	try {
	  const response = await loadAllTestSummaries(api.listTests, { project_id: projectId, summary: true })
	  if (currentProjectIdRef.current !== projectId || scenarioDraftGenerationRef.current !== scopeGeneration || goalBaselineSelectionGenerationRef.current !== requestGeneration) return
	  setGoalBaselineTests((response.tests || []).filter(test => test.status === 'COMPLETE'))
	} catch (err: unknown) {
	  if (currentProjectIdRef.current !== projectId || scenarioDraftGenerationRef.current !== scopeGeneration || goalBaselineSelectionGenerationRef.current !== requestGeneration) return
	  setGoalSizingError(getErrorMessage(err, 'Unable to load completed runs'))
	}
  }

  const openGoalSizing = async () => {
    if (!canManageTests) {
      setError('Current session can view scenarios but cannot create or edit them.')
      return
    }
	selectShapeOption('open-arrival-rate')
	setGoalArtModes({ group_0: 'manual' })
    setScenarioStartChoice('goal')
    setGoalBaselineId('')
    setGoalBaselineReports({})
    setGoalBaselineLoadingId('')
    setGoalSizingError('')
	setWizardStepAndRoute('run')
	// Reached from the Model & shape step, so an edit must stay bound to its scenario.
	await loadCompletedGoalBaselines()
  }

  const loadGoalBaselineReport = async (testId: string): Promise<RunArchiveReport> => {
    const cached = goalBaselineReports[testId]
    if (cached) return cached
    const projectId = activeProjectId
    const scopeGeneration = scenarioDraftGenerationRef.current
    const isCurrentScope = () => (
      currentProjectIdRef.current === projectId
      && scenarioDraftGenerationRef.current === scopeGeneration
    )
    if (isCurrentScope()) {
      setGoalBaselineLoadingId(testId)
    }
    try {
      const report = await api.getTestArchiveReport(testId)
      if (isCurrentScope()) {
        setGoalBaselineReports(prev => ({ ...prev, [testId]: report }))
      }
      return report
    } catch (err: unknown) {
      throw new Error(getErrorMessage(err, 'Unable to load the baseline run report'))
    } finally {
      if (isCurrentScope()) {
        setGoalBaselineLoadingId(current => current === testId ? '' : current)
      }
    }
  }

  const selectGoalBaseline = async (testId: string) => {
    const projectId = activeProjectId
    const scopeGeneration = scenarioDraftGenerationRef.current
    const selectionGeneration = ++goalBaselineSelectionGenerationRef.current
    const isCurrentSelection = () => (
      currentProjectIdRef.current === projectId
      && scenarioDraftGenerationRef.current === scopeGeneration
      && goalBaselineSelectionGenerationRef.current === selectionGeneration
    )
    setGoalBaselineId(testId)
    setGoalSizingError('')
    if (!testId) return
    try {
      const report = await loadGoalBaselineReport(testId)
      if (!isCurrentSelection()) return
      const options = baselineGroupOptions(report)
      if (options.length === 0) {
        setGoalSizingError('This run has no response-time data to size from.')
        return
      }
	  applyGoalBaselineOptions(testId, options)
    } catch (err: unknown) {
      if (!isCurrentSelection()) return
      setGoalSizingError(getErrorMessage(err, 'Unable to load the baseline run report'))
    }
  }

  const updateScenarioGroup = (index: number, patch: Partial<ScenarioFormGroup>) => {
    setForm(prev => ({
      ...prev,
      groups: ensureScenarioGroups(
        prev.groups.map((group, groupIndex) => {
          if (groupIndex !== index) return group
          const next = { ...group, ...patch }
          if (!next.parameterOverrides) {
            delete next.parameterOverrides
            delete next.parameterOverridesScriptId
          }
          return next
        }),
      ),
    }))
    setLoadModelValidation(null)
  }

  // A group of one device hides the stages the form still holds for it, once
  // they are finished: more VUsers bring them back, at the new size.
  const singleDeviceStages = activeStageGroup.singleDevice || activeStageGroup.singleDeviceStagesProblem ? form.groups[activeGroupIndex]?.stages : undefined
  const singleDeviceHoldsStages = activeStageGroup.stages.length === 0 && Boolean(singleDeviceStages?.length)
  const heldStagesNote = singleDeviceHeldStagesNote('To remove them, choose “Remove its stages”.')
  const heldStagesNoteId = singleDeviceHoldsStages ? 'scenario-group-stages-note' : undefined
  // The ramps were off, and shown empty, while the stages were held: they start empty.
  const removeHeldStages = singleDeviceHoldsStages && (
    <button type="button" className="btn btn-sm btn-secondary" onClick={() => updateScenarioGroup(activeGroupIndex, { vusers: 1, stages: [], ramp_up: '', ramp_down: '' })}>Remove its stages</button>
  )
  const updateActiveGroupVUsers = (vusers: number) => {
    const stages = singleDeviceStages
    updateScenarioGroup(activeGroupIndex, stages?.length ? { vusers, stages: scaleGroupStagesToPeak(stages, vusers) } : { vusers })
  }

	const updateSteppedRamp = (definitionPatch?: Partial<SteppedRampDefinition>, scope?: 'scenario' | 'group', durationOverride?: string) => {
		setForm(previous => {
			const otherShapeConfig = { ...(previous.goal_config?.workload_shape_config || {}) }
			delete otherShapeConfig.closed_vuser
			const currentConfig = previous.goal_config?.workload_shape_config?.stepped_ramp
			const nextScope = scope || currentConfig?.scope || 'scenario'
			const scenarioDefinition = cloneSteppedRampDefinition(currentConfig?.scenario)
			const groupDefinitions: Record<string, SteppedRampDefinition> = {}
			previous.groups.forEach((group, index) => {
				const key = steppedRampGroupKey(group, index)
				groupDefinitions[key] = cloneSteppedRampDefinition(steppedRampDefinitionForGroup(currentConfig, group, index) || scenarioDefinition)
			})
			if (definitionPatch) {
				if (nextScope === 'scenario') Object.assign(scenarioDefinition, definitionPatch)
				else Object.assign(groupDefinitions[steppedRampGroupKey(previous.groups[activeGroupIndex], activeGroupIndex)], definitionPatch)
			}
			const nextConfig: SteppedRampConfig = {
				scope: nextScope,
				scenario: scenarioDefinition,
				...(nextScope === 'group' ? { groups: groupDefinitions } : {}),
			}
			const nextDuration = durationOverride ?? previous.duration
			const durationSeconds = parseDurationToSeconds(nextDuration)
			const nextGroups = previous.groups.map((group, index) => {
				const definition = nextScope === 'group'
					? groupDefinitions[steppedRampGroupKey(group, index)]
					: scenarioDefinition
				const plan = buildSteppedRampPlan({
					durationSeconds,
					startVusers: definition.start_vusers,
					endVusers: definition.end_vusers,
					incrementBy: definition.increment_by,
					stepCount: definition.step_count,
					vusersPerStep: definition.vusers_per_step,
				})
				if (plan.error) return group.role === 'observer' ? { ...group, ...observerWithinShape(group.stages, observerShapeSize(group.vusers, groupProtocol(group))) } : group
				if (group.role === 'observer') {
					// An observer follows the ramp's timeline at its own size: the ramp sizes the load groups.
					return { ...group, ...observerWithinShape(plan.stages, observerShapeSize(group.vusers, groupProtocol(group))), ramp_up: '', ramp_down: '' }
				}
				return { ...group, stages: plan.stages, vusers: definition.end_vusers, ramp_up: '', ramp_down: '' }
			})
			const goalConfig: GoalConfig = {
				...(previous.goal_config || {}),
				workload_shape_config: { ...otherShapeConfig, stepped_ramp: nextConfig },
			}
			return { ...previous, duration: nextDuration, scenario_mode: 'vuser_driven', groups: nextGroups, goal_config: goalConfig }
		})
		setLoadModelValidation(null)
		setLoadModelValidationError('')
	}

	// A group that changes role under a stepped ramp or closed-VUser model takes
	// the model's stages for its new role (an observer held to its own size).
	const reapplyGuidedShape = () => {
		if (isSteppedRamp) updateSteppedRamp()
		if (isGuidedClosedVUser) updateClosedVUser()
	}

	const updateClosedVUser = (definitionPatch?: Partial<ClosedVUserDefinition>, scope?: 'scenario' | 'group') => {
		setForm(previous => {
			const otherShapeConfig = { ...(previous.goal_config?.workload_shape_config || {}) }
			delete otherShapeConfig.stepped_ramp
			const currentConfig = previous.goal_config?.workload_shape_config?.closed_vuser
			const nextScope = scope || currentConfig?.scope || 'scenario'
			// The first load group seeds the model: an observer's small size is not the load's.
			const scenarioFallback = closedVUserDefinitionFromGroup(previous.groups.find(group => group.role !== 'observer') ?? previous.groups[0], previous.duration)
			const scenarioDefinition = cloneClosedVUserDefinition(currentConfig?.scenario, scenarioFallback)
			const groupDefinitions: Record<string, ClosedVUserDefinition> = {}
			previous.groups.forEach((group, index) => {
				groupDefinitions[closedVUserGroupKey(group, index)] = cloneClosedVUserDefinition(
					closedVUserDefinitionForGroup(currentConfig, group, index, previous.duration),
					scenarioDefinition,
				)
			})
			if (definitionPatch) {
				if (nextScope === 'scenario') Object.assign(scenarioDefinition, definitionPatch)
				else Object.assign(groupDefinitions[closedVUserGroupKey(previous.groups[activeGroupIndex], activeGroupIndex)], definitionPatch)
			}
			const nextConfig: ClosedVUserConfig = {
				scope: nextScope,
				scenario: scenarioDefinition,
				...(nextScope === 'group' ? { groups: groupDefinitions } : {}),
			}
			const nextGroups = previous.groups.map((group, index) => {
				const definition = nextScope === 'group'
					? groupDefinitions[closedVUserGroupKey(group, index)]
					: scenarioDefinition
				const plan = buildClosedVUserPlan({
					peakVusers: definition.peak_vusers,
					rampUp: definition.ramp_up,
					sustain: definition.sustain,
					rampDownEnabled: definition.ramp_down_enabled,
					rampDown: definition.ramp_down,
				})
				if (plan.error) return group.role === 'observer' ? { ...group, ...observerWithinShape(group.stages, observerShapeSize(group.vusers, groupProtocol(group))) } : group
				// An observer follows the model's timeline at its own size: the model sizes the load groups.
				const observer = group.role === 'observer' ? observerWithinShape(plan.stages, observerShapeSize(group.vusers, groupProtocol(group))) : undefined
				return {
					...group,
					vusers: observer?.vusers ?? definition.peak_vusers,
					ramp_up: definition.ramp_up,
					ramp_down: definition.ramp_down_enabled ? definition.ramp_down : '',
					stages: observer?.stages ?? plan.stages,
				}
			})
			const plans = (nextScope === 'group' ? Object.values(groupDefinitions) : [scenarioDefinition])
				.map(definition => buildClosedVUserPlan({
					peakVusers: definition.peak_vusers,
					rampUp: definition.ramp_up,
					sustain: definition.sustain,
					rampDownEnabled: definition.ramp_down_enabled,
					rampDown: definition.ramp_down,
				}))
			const longestDuration = plans.reduce((max, plan) => plan.error ? max : Math.max(max, plan.totalSeconds), 0)
			const goalConfig: GoalConfig = {
				...(previous.goal_config || {}),
				workload_shape_config: { ...otherShapeConfig, closed_vuser: nextConfig },
			}
			return {
				...previous,
				duration: longestDuration > 0 ? formatTimeCompact(longestDuration) : previous.duration,
				scenario_mode: 'vuser_driven',
				groups: nextGroups,
				goal_config: goalConfig,
			}
		})
		setLoadModelValidation(null)
		setLoadModelValidationError('')
	}

	const toggleClosedVUserRampDown = (enabled: boolean) => {
		const key = closedVUserConfig.scope === 'group'
			? closedVUserGroupKey(activeStageGroup, activeGroupIndex)
			: 'scenario'
		const firstEnable = enabled && !closedRampDownEnabledOnceRef.current.has(key)
		if (enabled) closedRampDownEnabledOnceRef.current.add(key)
		updateClosedVUser({
			ramp_down_enabled: enabled,
			...(firstEnable ? { ramp_down: activeClosedVUserDefinition.ramp_up } : {}),
		})
	}

	const updateGuidedEarlyStop = (patch: Partial<NonNullable<GoalConfig['early_stop']>>) => {
		setForm(previous => ({
			...previous,
			goal_config: {
				...(previous.goal_config || {}),
				early_stop: { enabled: false, error_rate_pct: 5, breach_window: '1m', ...(previous.goal_config?.early_stop || {}), ...patch },
				workload_shape_config: previous.goal_config?.workload_shape_config,
			},
		}))
		setLoadModelValidation(null)
	}

	function updateGoalDriven(definitionPatch?: Partial<GoalDrivenGroupDefinition>, groupIndex = activeGroupIndex) {
		setForm(previous => {
			const current = previous.goal_config?.workload_shape_config?.goal_driven
			const definitions: Record<string, GoalDrivenGroupDefinition> = {}
			previous.groups.forEach((group, index) => {
				const existing = current?.groups?.[goalDrivenGroupKey(index)]
				definitions[goalDrivenGroupKey(index)] = existing
					? { ...existing, art: existing.art ? { ...existing.art } : undefined }
					: { target_tps: reconstructedGoalTarget(previous.groups, index, previous.goal_config?.target_average_tps || 25) }
			})
			if (definitionPatch && definitions[goalDrivenGroupKey(groupIndex)]) {
				const hasARTPatch = Object.prototype.hasOwnProperty.call(definitionPatch, 'art')
				definitions[goalDrivenGroupKey(groupIndex)] = {
					...definitions[goalDrivenGroupKey(groupIndex)],
					...definitionPatch,
					art: hasARTPatch ? definitionPatch.art : definitions[goalDrivenGroupKey(groupIndex)].art,
				}
			}
			const totalTarget = Object.values(definitions).reduce((sum, definition) => sum + (Number(definition.target_tps) || 0), 0)
			const groups = previous.groups.map((group, index) => {
				const definition = definitions[goalDrivenGroupKey(index)]
				const artMs = Number(definition.art?.art_ms)
				const vusers = artMs > 0
					? littlesLawVUsers(definition.target_tps, artMs)
					: group.vusers
				return { ...group, vusers, stages: [] }
			})
			const totalEstimate = groups.reduce((sum, group) => sum + Math.max(1, Number(group.vusers) || 1), 0)
			const otherShapeConfig = { ...(previous.goal_config?.workload_shape_config || {}) }
			delete otherShapeConfig.stepped_ramp
			delete otherShapeConfig.closed_vuser
			const goalConfig: GoalConfig = {
				...(previous.goal_config || {}),
				target_average_tps: totalTarget,
				min_vusers: goalGuardrailsEditedRef.current ? previous.goal_config?.min_vusers : totalEstimate,
				max_vusers: goalGuardrailsEditedRef.current ? previous.goal_config?.max_vusers : Math.max(2, totalEstimate * 2),
				workload_shape_config: { ...otherShapeConfig, goal_driven: { groups: definitions } },
			}
			return {
				...previous,
				duration: previous.duration || '60m',
				scenario_mode: 'goal_oriented',
				groups,
				goal_config: goalConfig,
			}
		})
		setLoadModelValidation(null)
		setLoadModelValidationError('')
	}

	function updateGoalDrivenGuardrail<K extends keyof GoalConfig>(field: K, value: GoalConfig[K]) {
		if (field === 'min_vusers' || field === 'max_vusers') goalGuardrailsEditedRef.current = true
		setForm(previous => scenarioFormWithGoalField(previous, field, value))
	}

	function applyGoalBaselineOptions(testId: string, options: BaselineGroupOption[]) {
		const normalizeName = (value: string) => value.trim().toLowerCase().replace(/[^a-z0-9]+/g, ' ')
		const modes = Object.fromEntries(form.groups.map((group, index) => {
			const matched = options.some(option => (option.script_id && option.script_id === group.script_id) || normalizeName(option.group) === normalizeName(group.name))
			return [goalDrivenGroupKey(index), matched ? 'baseline' : 'manual']
		})) as Record<string, 'manual' | 'baseline'>
		setGoalArtModes(modes)
		setForm(previous => {
			const current = previous.goal_config?.workload_shape_config?.goal_driven
			const definitions: Record<string, GoalDrivenGroupDefinition> = {}
			const groups = previous.groups.map((group, index) => {
				const key = goalDrivenGroupKey(index)
				const existing = current?.groups?.[key] || { target_tps: reconstructedGoalTarget(previous.groups, index, previous.goal_config?.target_average_tps || 25) }
				const match = options.find(option => option.script_id && option.script_id === group.script_id)
					|| options.find(option => normalizeName(option.group) === normalizeName(group.name))
				if (!match) {
					definitions[key] = { ...existing, art: existing.art ? { ...existing.art } : undefined }
					return group
				}
				const art: GoalDrivenARTConfig = { basis: 'baseline', art_ms: match.baseline_art_ms, baseline_test_id: testId, baseline_group: match.group }
				definitions[key] = { ...existing, art }
				return { ...group, vusers: littlesLawVUsers(existing.target_tps, art.art_ms), stages: [] }
			})
			const totalTarget = Object.values(definitions).reduce((sum, definition) => sum + definition.target_tps, 0)
			const totalEstimate = groups.reduce((sum, group) => sum + Math.max(1, group.vusers), 0)
			const goalConfig: GoalConfig = {
				...(previous.goal_config || {}),
				target_average_tps: totalTarget,
				min_vusers: goalGuardrailsEditedRef.current ? previous.goal_config?.min_vusers : totalEstimate,
				max_vusers: goalGuardrailsEditedRef.current ? previous.goal_config?.max_vusers : Math.max(2, totalEstimate * 2),
				workload_shape_config: { ...(previous.goal_config?.workload_shape_config || {}), goal_driven: { groups: definitions } },
			}
			return { ...previous, groups, scenario_mode: 'goal_oriented', goal_config: goalConfig }
		})
	}

  const updateGroupRuntime = (index: number, next: ScenarioRuntimeSettingsDraft | undefined) => {
    setForm(prev => ({
      ...prev,
      groups: prev.groups.map((group, groupIndex) => {
        return groupIndex === index ? scenarioGroupWithRuntimeSettings(group, next) : group
      }),
    }))
    setLoadModelValidation(null)
  }

  // Protocols represented in the scenario, so the scenario-defaults editor keeps
  // every section editable that at least one group can use. Before any group is
  // added, every section stays available, SOAP and native protocols included.
  const scenarioDefaultProtocols = useMemo(() => {
    const protocols = formGroups
      .map(group => findScriptById(scriptsById, group.script_id)?.protocol)
      .filter((protocol): protocol is string => Boolean(protocol && protocol.trim()))
    return protocols.length > 0 ? protocols : ALL_RUNTIME_SECTION_PROTOCOLS
  }, [formGroups, scriptsById])
  // Whether any group's script runs ws_* steps, so the scenario-defaults editor
  // offers the WebSocket section to HTTP groups; unknown while a group's script
  // body is not loaded (the editor then offers it).
  const scenarioUsesWebSocketSteps = useMemo(() => {
    const bodies = formGroups.map(group => findScriptById(scriptsById, group.script_id)?.script)
    if (bodies.length === 0 || bodies.some(body => !body)) return undefined
    return bodies.some(body => scriptUsesWebSocketSteps(body))
  }, [formGroups, scriptsById])
  const runtimeEditorGroups = useMemo(() => formGroups.map(group => {
    const script = findScriptById(scriptsById, group.script_id)
    return {
      name: group.name,
      scriptId: group.script_id,
      protocol: script?.protocol,
      scriptConfig: script?.script?.config,
      scriptActions: script?.script
        ? [
            ...(script.script.init || []),
            ...(script.script.actions || []),
            ...(script.script.teardown || []),
          ]
        : undefined,
      emittingTransactionNames: script?.script ? collectScriptTransactionNames(script.script).slice(0, MAX_TRANSACTION_SLA_ENTRIES) : undefined,
      importedJavaVMParameters: readImportedJavaVMParameters(script?.script?.metadata?.import),
    }
  }), [formGroups, scriptsById])

  // The scenario-defaults editor owns the canonical runtime_settings object.
  const applyScenarioDefaultRuntime = (next: ScenarioRuntimeSettingsDraft | undefined) => {
    setForm(prev => replaceScenarioRuntimeDefaults(prev, next))
    setLoadModelValidation(null)
  }

  // Apply the source group's effective runtime (engine → source script → scenario →
  // source group) to each target. Materializing before protocol filtering prevents
  // an inheriting source from accidentally turning into the target script's defaults.
  // A target with no SOAP WS-Security credentials of its own is left unchanged
  // and reported back to the apply panel, as the backend apply refuses it.
  const applyRuntimeToGroups = (sourceIndex: number, targetIndexes: number[]): RuntimeApplyReport => {
    const { report } = applyEffectiveRuntimeSettingsToGroupsWithReport(
      form.groups,
      scripts,
      engineDefaults,
      runtimeSettingsFromForm(form),
      sourceIndex,
      targetIndexes,
    )
    setForm(prev => ({
      ...prev,
      groups: applyEffectiveRuntimeSettingsToGroupsWithReport(
        prev.groups,
        scripts,
        engineDefaults,
        runtimeSettingsFromForm(prev),
        sourceIndex,
        targetIndexes,
      ).groups,
    }))
    setLoadModelValidation(null)
    return report
  }

  const addScenarioGroupFromScript = (script: StoredScript) => {
    if (!canAddScenarioGroup || form.groups.some(group => !group.script_id.trim()) || duplicateScenarioGroupNameIndexes(form.groups.map(group => group.name)).size > 0) return
    setSlaGroupKeys(prev => [...prev, allocateTransactionSlaGroupKey()])
    setForm(prev => {
      if (prev.groups.some(group => !group.script_id.trim()) || duplicateScenarioGroupNameIndexes(prev.groups.map(group => group.name)).size > 0) return prev
      const nextGroups = [
        ...prev.groups,
        {
          ...emptyScenarioGroup(script.id, prev.groups.length),
          vusers: vusersForScriptGroup(emptyScenarioGroup(script.id, prev.groups.length), script),
          // An Appium script drives one device per VUser: its group starts as a one-device observer.
          ...newGroupRoleForScript(script.protocol, false),
          name: scenarioGroupNameAfterScriptSelection(
            '',
            prev.groups.length,
            script.name,
            '',
            prev.groups.map(group => group.name),
          ),
          script_id: script.id,
        },
      ]
      return { ...prev, groups: ensureScenarioGroups(nextGroups) }
    })
		if (isSteppedRamp) updateSteppedRamp()
		if (isGuidedClosedVUser) updateClosedVUser()
		if (isGoalDriven) updateGoalDriven(undefined, form.groups.length)
    setStageGroupIndex(form.groups.length)
    setLoadModelValidation(null)
  }

  const chooseScriptForGroup = (index: number) => {
    setPickedScriptIds([])
    setScriptSelectionTargetIndex(index)
  }

  const selectScriptFromLibrary = (script: StoredScript) => {
    if (scriptSelectionTargetIndex !== null && formGroups[scriptSelectionTargetIndex]) {
      const targetIndex = scriptSelectionTargetIndex
      // What was authored, not what a device list makes of it: the new script may have no list.
      const targetGroup = form.groups[targetIndex] ?? formGroups[targetIndex]
      const previousScript = findScriptById(scriptsById, targetGroup.script_id)
      const previousScriptName = previousScript?.name || ''
      const name = scenarioGroupNameAfterScriptSelection(
        targetGroup.name,
        targetIndex,
        script.name,
        previousScriptName,
        formGroups.map(group => group.name),
      )
      // Masked stored credentials stay with the group's stored script and
      // name; another script cannot carry them, so they are cleared and the
      // author is told to re-enter them.
      const credentials = script.id !== targetGroup.script_id ? scenarioGroupWithoutMaskedCredentials(targetGroup) : { group: targetGroup, cleared: false }
      const scriptChanged = Boolean(targetGroup.script_id && targetGroup.script_id !== script.id)
      const switchingObserverToLoad = targetGroup.role === 'observer' && !isObserverProtocol(script.protocol)
      const observerSnapshot = switchingObserverToLoad ? observerRoleSnapshotsRef.current.get(targetIndex) : undefined
      // An observer that moves to another browser or Appium script stays an observer.
      const staysObserver = targetGroup.role === 'observer' && isObserverProtocol(script.protocol)
      if (scriptChanged || switchingObserverToLoad) {
        observerRoleSnapshotsRef.current.delete(targetIndex)
      }
      // An Appium script drives one device per VUser, so a group that moves to one from another
      // kind of script becomes a one-device observer; between Appium scripts it keeps its role.
      // Under a stepped ramp or closed-VUser model the shape owns every group's stages, so they do
      // not keep the group a load group: the shape is reapplied to the new observer below.
      const deviceObserver = script.protocol === 'appium' && previousScript?.protocol !== 'appium'
        ? enterDeviceObserverRoleSnapshot(isSteppedRamp || isGuidedClosedVUser ? { ...targetGroup, stages: [] } : targetGroup)
        : { patch: {} }
      if (deviceObserver.snapshot) observerRoleSnapshotsRef.current.set(targetIndex, deviceObserver.snapshot)
      if (scriptChanged && targetGroup.parameterOverrides && Object.keys(targetGroup.parameterOverrides).length > 0) {
        setSavedInputWarnings([])
        setInputsNotice(`Parameter overrides for ${targetGroup.name || `Group ${targetIndex + 1}`} were cleared because the script changed.`)
      }
      const restoredObserverPatch = switchingObserverToLoad
        ? leaveDeviceObserverRoleSnapshot(targetGroup, observerSnapshot, previousScript?.protocol, DEFAULT_GROUP_VUSERS)
        : {}
      const effectiveGroupForVUsers = {
        ...targetGroup,
        ...restoredObserverPatch,
        ...(switchingObserverToLoad ? { role: 'load' as const } : {}),
      }
      updateScenarioGroup(targetIndex, {
        script_id: script.id,
        ...(scriptChanged ? { parameterOverrides: undefined, parameterOverridesScriptId: undefined } : {}),
        vusers: restoredObserverPatch.vusers !== undefined
          ? restoredObserverPatch.vusers
          // An observer keeps its size when it moves to an Appium script.
          : deviceObserver.patch.vusers ?? (script.protocol === 'appium' && staysObserver ? targetGroup.vusers : vusersForScriptGroup(effectiveGroupForVUsers, script, previousScript)),
        ...(restoredObserverPatch.stages ? { stages: restoredObserverPatch.stages } : {}),
        name,
        ...(credentials.cleared ? { runtimeSettings: credentials.group.runtimeSettings } : {}),
        ...(switchingObserverToLoad ? { role: 'load' as const } : {}),
        ...(deviceObserver.patch.role ? { role: deviceObserver.patch.role } : {}),
      })
      if (switchingObserverToLoad || deviceObserver.patch.role) reapplyGuidedShape()
      if (credentials.cleared) setSavedNotice(scriptChoiceClearedCredentialNotice(name || targetGroup.name || `Group ${targetIndex + 1}`, script.name || script.id))
      setScriptSelectionTargetIndex(null)
      window.setTimeout(() => {
        scriptGroupRefs.current[targetIndex]?.scrollIntoView?.({ behavior: 'smooth', block: 'center' })
        scriptGroupRefs.current[targetIndex]?.querySelector<HTMLButtonElement>('.scenario-script-select-button')?.focus()
      }, 0)
      return
    }
    addScenarioGroupFromScript(script)
    setScriptSelectionTargetIndex(null)
  }

  const removeScenarioGroup = (index: number) => {
    // Keep focus on the same surviving group, rather than its former position.
    setSlaGroupKeys(prev => prev.length <= 1 ? allocateTransactionSlaGroupKeys(1) : prev.filter((_, groupIndex) => groupIndex !== index))
    observerRoleSnapshotsRef.current = remapIndexMapOnRemove(observerRoleSnapshotsRef.current, index)
    setExpandedPlacementGroups(prev => {
      const next = new Set<number>()
      prev.forEach(groupIndex => {
        if (groupIndex < index) next.add(groupIndex)
        else if (groupIndex > index) next.add(groupIndex - 1)
      })
      return next
    })
    if (runtimeScope !== 'defaults' && runtimeGroupIndex === index) setRuntimeScope('defaults')
    setRuntimeGroupIndex(current => current > index ? current - 1 : current)
		closedRampDownEnabledOnceRef.current = remapClosedRampDownHistory(closedRampDownEnabledOnceRef.current, index)
    setGoalArtModes(previous => remapGoalDrivenIndexedState(previous, index))
    setGoalArtUnits(previous => remapGoalDrivenIndexedState(previous, index))
    setForm(prev => {
      const nextGroups = prev.groups
        .filter((_, groupIndex) => groupIndex !== index)
        .map((group, nextIndex) => {
          const previousIndex = nextIndex >= index ? nextIndex + 1 : nextIndex
          return group.name.trim() === `Group ${previousIndex + 1}`
            ? { ...group, name: `Group ${nextIndex + 1}` }
            : group
        })
			const ensuredGroups = ensureScenarioGroups(nextGroups)
			const stepped = prev.goal_config?.workload_shape_config?.stepped_ramp
			const closed = prev.goal_config?.workload_shape_config?.closed_vuser
			const goalDriven = prev.goal_config?.workload_shape_config?.goal_driven
			let steppedRamp = stepped
			let closedVUser = closed
			if (stepped?.scope === 'group') {
				const definitions: Record<string, SteppedRampDefinition> = {}
				ensuredGroups.forEach((group, nextIndex) => {
					const previousIndex = nextIndex >= index ? nextIndex + 1 : nextIndex
					const previousGroup = prev.groups[previousIndex]
					definitions[steppedRampGroupKey(group, nextIndex)] = cloneSteppedRampDefinition(
						previousGroup ? steppedRampDefinitionForGroup(stepped, previousGroup, previousIndex) : stepped.scenario,
					)
				})
				steppedRamp = { ...stepped, groups: definitions }
			}
			if (closed?.scope === 'group') {
				const definitions: Record<string, ClosedVUserDefinition> = {}
				ensuredGroups.forEach((group, nextIndex) => {
					const previousIndex = nextIndex >= index ? nextIndex + 1 : nextIndex
					const previousGroup = prev.groups[previousIndex]
					definitions[closedVUserGroupKey(group, nextIndex)] = cloneClosedVUserDefinition(
						previousGroup ? closedVUserDefinitionForGroup(closed, previousGroup, previousIndex, prev.duration) : closed.scenario,
					)
				})
				closedVUser = { ...closed, groups: definitions }
			}
			const closedDuration = closedVUser?.scope === 'group'
				? Object.values(closedVUser.groups || {}).reduce((max, definition) => {
					const plan = buildClosedVUserPlan({
						peakVusers: definition.peak_vusers,
						rampUp: definition.ramp_up,
						sustain: definition.sustain,
						rampDownEnabled: definition.ramp_down_enabled,
						rampDown: definition.ramp_down,
					})
					return plan.error ? max : Math.max(max, plan.totalSeconds)
				}, 0)
				: 0
			let nextGoalDriven = goalDriven
			if (goalDriven) {
				const definitions: Record<string, GoalDrivenGroupDefinition> = {}
				ensuredGroups.forEach((_, nextIndex) => {
					const previousIndex = nextIndex >= index ? nextIndex + 1 : nextIndex
					const existing = goalDriven.groups[goalDrivenGroupKey(previousIndex)]
					if (existing) definitions[goalDrivenGroupKey(nextIndex)] = { ...existing, art: existing.art ? { ...existing.art } : undefined }
				})
				nextGoalDriven = { groups: definitions }
			}
			if (steppedRamp === stepped && closedVUser === closed && nextGoalDriven === goalDriven) return { ...prev, groups: ensuredGroups }
			return {
				...prev,
				duration: closedDuration > 0 ? formatTimeCompact(closedDuration) : prev.duration,
				groups: ensuredGroups,
				goal_config: {
					...(prev.goal_config || {}),
					workload_shape_config: {
						...(prev.goal_config?.workload_shape_config || {}),
						stepped_ramp: steppedRamp,
						closed_vuser: closedVUser,
						goal_driven: nextGoalDriven,
					},
				},
			}
    })
	if (isGoalDriven) updateGoalDriven(undefined, Math.max(0, index - 1))
    setScriptSelectionTargetIndex(current => {
      if (current === null) return null
      if (current === index) return null
      return current > index ? current - 1 : current
    })
    setStageGroupIndex(current => Math.max(0, Math.min(current, form.groups.length - 2)))
    setLoadModelValidation(null)
  }

  const enableDefaultStages = () => {
    const strategy = shapeStageStrategyFor(selectedShapeId)
    const durationSeconds = parseDurationToSeconds(form.duration) || 300
    const formSeed = scenarioSeedFromForm(form)
    const adapted = selectedShapeId
      ? adaptScenarioShapeDefaults(selectedShapeId, formSeed, {
        duration: form.duration,
        groups: form.groups,
        goalTps: form.goal_config?.target_average_tps,
      })
      : undefined
    const adaptedGroup = adapted?.groups?.[stageGroupIndex]
    const shapeStages = strategy !== 'none'
      ? buildShapeStages(strategy, {
        peakVusers: activeStageGroup.vusers,
        durationSeconds,
        turbulenceTps: adapted?.goal?.target_average_tps || form.goal_config?.target_average_tps,
      })
      : []
    const nextStages = shapeStages.length > 0
      ? shapeStages
      : createDefaultStages(activeStageGroup.vusers, activeStageGroup.ramp_up || '2m', form.duration || '5m', activeStageGroup.ramp_down || '1m')
    const nextPeak = maxStageVUsers(nextStages) || activeStageGroup.vusers
    const nextRampUp = strategy === 'none' ? '' : (adaptedGroup?.ramp_up || '')
    const nextRampDown = strategy === 'none' ? '' : (adaptedGroup?.ramp_down || '')
    setForm(prev => ({
      ...prev,
      ...(adapted?.scenario_mode ? { scenario_mode: adapted.scenario_mode } : {}),
      goal_config: withAdaptedGoalBounds(prev.goal_config, adapted?.goal),
      // Only a shape that changed the pacing (the open-arrival/goal TPS switch) reseeds it;
      // an unchanged fragment would rewrite the row's pacing for nothing.
      runtime_settings: adapted?.pacing && JSON.stringify(adapted.pacing) !== JSON.stringify(formSeed.pacing)
        ? seededScenarioRuntime(prev.runtime_settings, { pacing: adapted.pacing })
        : prev.runtime_settings,
      groups: ensureScenarioGroups(prev.groups.map((group, groupIndex) => groupIndex === stageGroupIndex ? {
        ...group,
        stages: nextStages,
        vusers: nextPeak,
        ramp_up: nextRampUp,
        ramp_down: nextRampDown,
      } : group)),
    }))
    setLoadModelValidation(null)
  }

  const disableStages = () => {
    const simpleRamp = simpleRampFromStages(activeStageGroup)
    updateScenarioGroup(stageGroupIndex, { ...simpleRamp, stages: [] })
    setLoadModelValidation(null)
    setLoadModelValidationError('')
  }

  const updateStage = (index: number, patch: Partial<LoadStageDraft>) => {
    const stages = activeStageGroup.stages.map((stage, stageIndex) => stageIndex === index ? { ...stage, ...patch } : stage)
    const peak = maxStageVUsers(stages)
    updateScenarioGroup(stageGroupIndex, { stages, vusers: peak || activeStageGroup.vusers })
    setLoadModelValidation(null)
  }

  const addStage = () => {
    const stages = [...activeStageGroup.stages, { name: `Stage ${activeStageGroup.stages.length + 1}`, type: 'hold' as LoadStageType, duration: '1m', target_vusers: Number(activeStageGroup.vusers) || 10 }]
    updateScenarioGroup(stageGroupIndex, { stages, vusers: maxStageVUsers(stages) || activeStageGroup.vusers })
    setLoadModelValidation(null)
  }

  const duplicateStage = (index: number) => {
    const source = activeStageGroup.stages[index]
    if (!source) return
    const stages = [
      ...activeStageGroup.stages.slice(0, index + 1),
      { ...source, name: source.name ? `${source.name} Copy` : `Stage ${index + 2}` },
      ...activeStageGroup.stages.slice(index + 1),
    ]
    updateScenarioGroup(stageGroupIndex, { stages, vusers: maxStageVUsers(stages) || activeStageGroup.vusers })
    setLoadModelValidation(null)
  }

  const removeStage = (index: number) => {
    const stages = activeStageGroup.stages.filter((_, stageIndex) => stageIndex !== index)
    updateScenarioGroup(stageGroupIndex, { stages, vusers: maxStageVUsers(stages) || activeStageGroup.vusers })
    setLoadModelValidation(null)
  }

  // Semantic revisions survive a library refresh but invalidate changed inputs or scripts.
  // Refreshing scripts preserves the form reference when every group script remains present.
  const groupScriptIdsKey = useMemo(() => JSON.stringify(form.groups.map(group => group.script_id ?? null)), [form.groups])
  const constituentScriptsFingerprint = useMemo(
    () => scenarioConstituentScriptsFingerprint(JSON.parse(groupScriptIdsKey) as Array<string | null>, scripts),
    [groupScriptIdsKey, scripts],
  )
  const validationRevision = useRef(0)
  useEffect(() => {
    validationRevision.current += 1
    validatedScriptsFingerprintRef.current = null
    setLoadModelValidation(null)
    setValidatedScenarioContext(null)
    setObservedScenarioContext(null)
    setConstituentScriptsChangedSinceValidation(false)
    setLoadModelValidationError('')
    setLoadModelValidationLoading(false)
  }, [form, scenarioSourceMode, selectedShapeId])

  useEffect(() => {
    if (validatedScriptsFingerprintRef.current === null || validatedScriptsFingerprintRef.current === constituentScriptsFingerprint) return
    validationRevision.current += 1
    setLoadModelValidation(null)
    setConstituentScriptsChangedSinceValidation(true)
    setLoadModelValidationLoading(false)
  }, [constituentScriptsFingerprint])

  const scenarioValidationContextChanged = useMemo<ValidationStaleCause[]>(() => {
    const fromContext = scenarioValidationContextChanges(validatedScenarioContext, observedScenarioContext)
    if (constituentScriptsChangedSinceValidation && !fromContext.includes('scripts')) {
      return ['scripts', ...fromContext]
    }
    return fromContext
  }, [constituentScriptsChangedSinceValidation, observedScenarioContext, validatedScenarioContext])

  const scenarioValidationStaleMessage = scenarioValidationContextChanged.length > 0
    ? `Validation results no longer apply: ${describeValidationContextChanges(scenarioValidationContextChanged)} changed since the check. Validate load model again.`
    : ''

  const validateLoadModel = async () => {
    if (sourcePending) { setLoadModelValidationError(sourcePendingMessage); setWizardStepAndRoute('source'); return }
    const revision = ++validationRevision.current
    validatedScriptsFingerprintRef.current = null
    setLoadModelValidation(null)
    setValidatedScenarioContext(null)
    setObservedScenarioContext(null)
    setConstituentScriptsChangedSinceValidation(false)
    scenarioProbeFailuresRef.current = 0
    if (form.groups.length === 0 || form.groups.some(group => !group.script_id)) {
      setLoadModelValidationError('Select a script for every group before validating the load model.')
      return
    }
    if (!(form.termination_mode === 'iterations' || isValidDurationInput(form.duration))) {
      setLoadModelValidationError('Set a positive scenario duration before validating the load model.')
      return
    }
    if (scenarioGroupNameError) {
      setLoadModelValidationError(scenarioGroupNameError)
      openScriptComposition()
      return
    }
    if (blockingStageTimelineMessage) {
      setLoadModelValidationError(blockingStageTimelineMessage)
      return
    }
		if (steppedRampBlockingMessage) {
			setLoadModelValidationError(steppedRampBlockingMessage)
			openRunSettingsTarget('scenario', steppedRampErrorSection(steppedRampBlockingMessage))
			return
		}
		if (closedVUserBlockingMessage) {
			setLoadModelValidationError(closedVUserBlockingMessage)
			openRunSettingsTarget('scenario', closedVUserErrorSection(closedVUserBlockingMessage))
			return
		}
		if (goalDrivenBlockingMessage) {
			setLoadModelValidationError(goalDrivenBlockingMessage)
			return
		}
    if (observerEnvelopeError) {
      setLoadModelValidationError(observerEnvelopeError)
      if (isObserverScriptError(observerEnvelopeError)) {
        openScriptComposition()
      } else {
        openRunSettingsTarget('scenario', 'composition')
      }
      return
    }
    if (aggregateEnvelopeError) {
      setLoadModelValidationError(aggregateEnvelopeError)
      return
    }
    if (assignmentValidationError) {
      setLoadModelValidationError(assignmentValidationError)
      return
    }
    if (slaEditorError) {
      setLoadModelValidationError(slaEditorError)
      openSlaErrorTarget()
      return
    }
    setLoadModelValidationLoading(true)
    setLoadModelValidationError('')
    try {
      const report = await api.validateScenarioLoadModel(buildScenarioDraftPayload())
      if (revision !== validationRevision.current) return
      validatedScriptsFingerprintRef.current = constituentScriptsFingerprint
      setLoadModelValidation(report)
      setValidatedScenarioContext(report.validation_context ?? null)
      setObservedScenarioContext(report.validation_context ?? null)
      setConstituentScriptsChangedSinceValidation(false)
      scenarioProbeFailuresRef.current = 0
      setWizardStepAndRoute('review')
    } catch (err: unknown) {
      if (revision !== validationRevision.current) return
      setLoadModelValidation(null)
      setLoadModelValidationError(getErrorMessage(err, 'Unable to validate load model'))
    } finally {
      if (revision === validationRevision.current) setLoadModelValidationLoading(false)
    }
  }

  const probeScenarioValidationContext = useCallback(async () => {
    if (!validatedScenarioContext || !loadModelValidation) return
    const probeFn = typeof api.getScenarioValidationContext === 'function' ? api.getScenarioValidationContext : null
    if (!probeFn) return
    const spacing = Math.min(5_000 * 2 ** scenarioProbeFailuresRef.current, 60_000)
    if (scenarioProbeInFlightRef.current || Date.now() - scenarioLastProbeAtRef.current < spacing) return
    scenarioProbeInFlightRef.current = true
    scenarioLastProbeAtRef.current = Date.now()
    const revision = validationRevision.current
    try {
      const observed = await probeFn(buildScenarioDraftPayload())
      if (!observed) {
        scenarioProbeFailuresRef.current += 1
        return
      }
      scenarioProbeFailuresRef.current = 0
      if (revision === validationRevision.current) {
        setObservedScenarioContext(observed)
        if (scenarioValidationContextChanges(validatedScenarioContext, observed).length > 0) {
          setLoadModelValidation(null)
        }
      }
    } catch {
      // Transient read failures on context recheck never mark held validation stale.
      scenarioProbeFailuresRef.current += 1
    } finally {
      scenarioProbeInFlightRef.current = false
    }
  }, [api.getScenarioValidationContext, buildScenarioDraftPayload, loadModelValidation, validatedScenarioContext])

  useEffect(() => {
    if (!loadModelValidation || !validatedScenarioContext) return undefined
    const visible = () => typeof document === 'undefined' || document.visibilityState !== 'hidden'
    const onFocus = () => { if (visible()) void probeScenarioValidationContext() }
    const onInterval = () => { if (typeof document === 'undefined' || document.hasFocus()) onFocus() }
    window.addEventListener('focus', onFocus)
    document.addEventListener('visibilitychange', onFocus)
    const timer = window.setInterval(onInterval, 60_000)
    return () => {
      window.removeEventListener('focus', onFocus)
      document.removeEventListener('visibilitychange', onFocus)
      window.clearInterval(timer)
    }
  }, [loadModelValidation, probeScenarioValidationContext, validatedScenarioContext])

  const persistScenario = async () => {
    if (savingRef.current) return null
    setError('')
    setCreateNeedsNewIntent('')
    if (sourcePending) { setError(sourcePendingMessage); setWizardStepAndRoute('source'); return null }
    if (!canManageTests) {
      setError('Current session can view scenarios but cannot create or edit them.')
      return null
    }
    if (!form.name.trim()) {
      setError('Name the scenario before saving.')
      setWizardStepAndRoute('review')
      return null
    }
    if (form.groups.length === 0 || form.groups.some(group => !group.script_id)) {
      setError('At least one script group with a selected script is required.')
      return null
    }
    if (scenarioGroupNameError) {
      setError(scenarioGroupNameError)
      openScriptComposition()
      return null
    }
    if (!(form.termination_mode === 'iterations' || isValidDurationInput(form.duration))) {
      setError('Scenario duration is required.')
      return null
    }
    if (blockingStageTimelineMessage) {
      setError(blockingStageTimelineMessage)
      return null
    }
		if (steppedRampBlockingMessage) {
			setError(steppedRampBlockingMessage)
			openRunSettingsTarget('scenario', steppedRampErrorSection(steppedRampBlockingMessage))
			return null
		}
		if (closedVUserBlockingMessage) {
			setError(closedVUserBlockingMessage)
			openRunSettingsTarget('scenario', closedVUserErrorSection(closedVUserBlockingMessage))
			return null
		}
		if (goalDrivenBlockingMessage) {
			setError(goalDrivenBlockingMessage)
			return null
		}
    if (observerEnvelopeError) {
      setError(observerEnvelopeError)
      if (isObserverScriptError(observerEnvelopeError)) {
        openScriptComposition()
      } else {
        openRunSettingsTarget('scenario', 'composition')
      }
      return null
    }
    if (aggregateEnvelopeError) {
      setError(aggregateEnvelopeError)
      return null
    }
    if (assignmentValidationError) {
      setError(assignmentValidationError)
      return null
    }
    const transactionSLAError = monitorEditorError || slaEditorError || validateGoalConfig(goalConfigFromForm(form)) || validateTransactionResponseTimeSLAOverrides(form.groups)
    if (transactionSLAError) {
      setError(transactionSLAError)
      if (monitorEditorError) openRunSettingsTarget('scenario', 'advanced')
      else if (slaEditorError) openSlaErrorTarget()
      return null
    }
    if (jointEvidenceBlockingMessage) {
      setError(jointEvidenceBlockingMessage)
      openRunSettingsTarget('scenario', 'advanced')
      return null
    }
    if (form.scenario_mode === 'goal_oriented') {
      const goalConfig = goalConfigFromForm(form)
      if (!hasGoalModeConfiguration(goalConfig)) {
        setError('Goal-oriented scenarios require at least one goal or guardrail setting')
        return null
      }
    }
    // An edit saves only against the baseline it was loaded from; a pending
    // reconciliation must be resolved with a reloaded baseline first.
    if (editingId && scenarioConflict) {
      setError('Resolve the scenario revision review above before saving: load the current baseline, then reapply or reload.')
      return null
    }
    const baseline = scenarioBaseline
    if (editingId && !baseline) {
      setScenarioConflict({ reason: scenarioBaselineMissing, loading: false, current: null })
      return null
    }
    const payload = buildScenarioDraftPayload()
    const submittedDraft = currentDraftRef.current
    const submittedSession = builderSessionRef.current
    const stillCurrent = () => currentDraftRef.current.form === submittedDraft.form && currentDraftRef.current.activeProjectId === submittedDraft.activeProjectId && currentDraftRef.current.showForm === submittedDraft.showForm
    savingRef.current = true
    setSavePending(true)
    try {
      // The chosen telemetry acceptance and budget policies are judged
      // against a fresh read of the project's policies, under the save lock.
      // A save that keeps the loaded scenario's choice is not judged, as the
      // controller does not judge it.
      const savedChoice = editingId ? baseline?.projection.scenario.telemetry_acceptance_policy_id : undefined
      const savedBudgetChoice = editingId ? baseline?.projection.scenario.telemetry_budget_policy_id : undefined
      const policyCheck = new AbortController()
      telemetryPolicyCheckAbortRef.current = policyCheck
      const [acceptanceIssue, budgetIssue] = await Promise.all([
        telemetryPolicySaveIssue(submittedDraft.activeProjectId, submittedDraft.form.telemetry_acceptance_policy_id, undefined, typeof savedChoice === 'string' ? savedChoice : undefined, policyCheck.signal),
        telemetryPolicySaveIssue(submittedDraft.activeProjectId, submittedDraft.form.telemetry_budget_policy_id, undefined, typeof savedBudgetChoice === 'string' ? savedBudgetChoice : undefined, policyCheck.signal, 'budget'),
      ])
      // An ended check (the builder closed) or a draft changed meanwhile drops
      // the save it guarded.
      if (policyCheck.signal.aborted || !stillCurrent() || builderSessionRef.current !== submittedSession) return null
      if (acceptanceIssue || budgetIssue) {
        setError([acceptanceIssue, budgetIssue].filter(Boolean).join(' '))
        // The blocking select reloads, so it marks the policy the project lost.
        if (acceptanceIssue) setTelemetryPolicyRefresh(count => count + 1)
        if (budgetIssue) setTelemetryBudgetPolicyRefresh(count => count + 1)
        openRunSettingsTarget('scenario', 'advanced')
        return null
      }
      const persisted = await persistBuilderScenario({
        editingId, payload, baseline, projectId: activeProjectId || undefined,
        createIntent: {
          current: createIntentRef.current,
          fresh: createIntentFreshRef.current,
          update: next => {
            // The intent belongs to the draft that sent it. Another draft
            // opened since keeps its own; this key stays in the local
            // record of unanswered creates.
            if (builderSessionRef.current !== submittedSession) return
            createIntentRef.current = next
            createIntentFreshRef.current = false
            // A reload during or after an unanswered create keeps the key.
            if (next) writeOwnCheckpointRef.current()
          },
        },
      }, { api, isCurrent: stillCurrent })
      if (persisted.kind === 'superseded') return null
      if (persisted.kind === 'incomplete') {
        setError('The controller returned an incomplete save response. Check the scenario library before retrying.')
        return null
      }
      let saved = persisted.saved
      // The release changes only when the author changed the picker from the
      // release it showed for this scenario ("+ Add new release…" not yet added
      // is no change). Only the shown release is replaced; the scenario's other
      // releases stay, unless the new one is from another application.
      const shownRelease = scenarioReleaseLoadedRef.current
      const chosenRelease = scenarioReleaseId === '__new__' ? shownRelease : scenarioReleaseId
      const releaseApplicationId = applicationContext?.activeApplication?.id
      if (releaseApplicationId && chosenRelease !== shownRelease) {
        const assignment = saved.library_assignment
        const currentIds = (assignment?.releases || []).map(release => release.id)
        const movesApplication = Boolean(chosenRelease && assignment?.application && assignment.application.id !== releaseApplicationId)
        const kept = movesApplication ? [] : currentIds.filter(id => id !== shownRelease && id !== chosenRelease)
        const releaseIds = chosenRelease ? [chosenRelease, ...kept] : kept
        const applicationId = chosenRelease ? releaseApplicationId : assignment?.application?.id || null
        const unchanged = releaseIds.length === currentIds.length && releaseIds.every(id => currentIds.includes(id))
          && (applicationId || null) === (assignment?.application?.id || null)
        if (unchanged) scenarioReleaseLoadedRef.current = chosenRelease
        else if (applicationId) {
          try {
            const next = await api.replaceLibraryAssignment('scenarios', saved.id, applicationId, releaseIds, assignment?.revision || 0)
            scenarioReleaseLoadedRef.current = chosenRelease
            if (next) saved = { ...saved, library_assignment: next }
          } catch (cause) {
            setError(`Saved the scenario, but could not set its release: ${getErrorMessage(cause, 'assignment failed')}`)
          }
        }
      }
      setScenarioBaseline(persisted.baseline)
      originalShapeIdRef.current = selectedShapeId
      // A replay's notice is set where the builder continues from it.
      if (!persisted.replayed) {
        setSavedNotice(`Saved ${saved.name || form.name}${saved.ref_key ? ` (${saved.ref_key})` : ''}.`)
        setSavedInputWarnings(saved.input_warnings || [])
      }
      return { saved, replayed: persisted.replayed, baseline: persisted.baseline }
    } catch (err: unknown) {
      if (!stillCurrent() || builderSessionRef.current !== submittedSession) return null
      const rawMessage = getErrorMessage(err, 'Unable to save scenario')
      const groupMessage = rawMessage.startsWith('group[') || rawMessage.startsWith('group "')
      const message = groupMessage && !parametersTabActive && /parameter override/i.test(rawMessage)
        ? `${rawMessage} Open Run settings › Parameters to fix it.`
        : rawMessage
      if (err instanceof AuthoringCreateNeedsNewIntent && !editingId) setCreateNeedsNewIntent(message)
      if (editingId && scenarioSaveNeedsReconciliation(err)) setScenarioConflict({ reason: scenarioConflictReason(err), loading: false, current: null })
      else setError(message)
      return null
    } finally {
      savingRef.current = false
      setSavePending(false)
    }
  }

  const clearLocalBuilderState = useCallback(() => {
    clearScenarioBuilderDraft()
    resetBuilderToBlank()
    setShowForm(false)
  }, [resetBuilderToBlank])

  const resetScenarioBuilder = () => {
    clearLocalBuilderState()
    emitScenarioRoute({ view: 'library' }, { notifyViewChange: true })
  }

  const effectiveScenarioReleaseId = scenarioReleaseId === '__new__' ? scenarioReleaseLoadedRef.current : scenarioReleaseId
  const checkpointFingerprint = useMemo(
    () => jsonArrayAfter(formJson, [scenarioSourceMode, scenarioStartChoice, selectedShapeId, selectedLoadModelTemplateId, selectedCloneScenarioId, effectiveScenarioReleaseId]),
    [effectiveScenarioReleaseId, formJson, scenarioSourceMode, scenarioStartChoice, selectedCloneScenarioId, selectedLoadModelTemplateId, selectedShapeId],
  )
  // The baseline an edit checkpoint records, unless its original holds values
  // a browser checkpoint must not keep (the checkpoint then falls back to the
  // listed update time).
  const recordedScenarioBaseline = (): Pick<ScenarioAuthoringDraft, 'baselineTag' | 'baselineForm' | 'baselineShapeId'> => {
    const baselineForm = parseScenarioForm(editingBaselineFormRef.current)
    const baselineTag = scenarioBaseline?.etag || resumedBaselineTagRef.current
    if (!editingId || !baselineTag || !baselineForm) return {}
    try { assertDraftHasNoInlineCredentials(baselineForm, { allowMasks: true }) } catch { return {} }
    return { baselineTag, baselineForm, baselineShapeId: originalShapeIdRef.current }
  }
  const buildBrowserDraft = (): ScenarioAuthoringDraft => ({
    version: 4, projectId: activeProjectId || '', savedAt: new Date().toISOString(),
    editingId, editingUpdatedAt: editingBaselineUpdatedAtRef.current || scenarios.find(item => item.id === editingId)?.updated_at || '',
    ...recordedScenarioBaseline(),
    form, source: scenarioSourceMode, startChoice: scenarioStartChoice,
    shapeId: selectedShapeId, templateId: selectedLoadModelTemplateId, cloneId: selectedCloneScenarioId,
    ...(effectiveScenarioReleaseId || scenarioReleaseLoadedRef.current ? { releaseId: effectiveScenarioReleaseId } : {}),
    step: wizardStep, visited: maxVisitedWizardIndex,
    ...(!editingId && createIntentRef.current ? { createIntent: createIntentRef.current } : {}),
  })
  buildBrowserDraftRef.current = buildBrowserDraft
  // Saves the builder's work as a project draft (creating it, or updating the
  // one this session opened or saved), never as a launchable scenario.
  const saveProjectDraft = async (reason: string, options?: { syncRoute?: boolean }): Promise<boolean> => {
    const projectId = activeProjectId
    if (!canManageTests || !projectId || savingRef.current) return false
    const session = builderSessionRef.current
    const scenarioGone = draftScenarioStillGone(draftScenarioGoneRef.current, { session, projectId, scenarioId: editingId })
    if (!scenarioGone) draftScenarioGoneRef.current = null
    const detachingNewRelease = scenarioGone && scenarioReleaseId === '__new__'
    let document: ScenarioAuthoringDraft
    let detachedFormJson = ''
    let masksStripped = false
    let clearedOrphans: string[] = []
    try {
      // A create intent is this browser's, never the project's.
      document = buildBrowserDraft()
      delete document.createIntent
      assertDraftHasNoInlineCredentials(document.form, { allowMasks: Boolean(editingId) })
      if (scenarioGone) {
        const sanitizedForm = structuredClone(document.form)
        const rebuildObjectWithFallback = (
          original: unknown,
          stripped: unknown,
          overrides: Record<string, (origValue: unknown, hasStripped: boolean, strippedValue: unknown) => unknown>,
        ): unknown => {
          if (!original || typeof original !== 'object' || Array.isArray(original)) return stripped
          if (!stripped || typeof stripped !== 'object' || Array.isArray(stripped)) return stripped
          const origRecord = original as Record<string, unknown>
          const strippedRecord = stripped as Record<string, unknown>
          const rebuilt: Record<string, unknown> = {}
          for (const key of Object.keys(origRecord)) {
            const hasStripped = Object.prototype.hasOwnProperty.call(strippedRecord, key)
            if (Object.prototype.hasOwnProperty.call(overrides, key)) {
              const nextValue = overrides[key](origRecord[key], hasStripped, strippedRecord[key])
              if (nextValue !== undefined) rebuilt[key] = nextValue
            } else if (hasStripped) {
              rebuilt[key] = strippedRecord[key]
            }
          }
          return rebuilt
        }
        const stripRuntimeRowMasks = <T extends object>(row: T): T => {
          const stripped = withoutRedactionMasks(row)
          const origRow = row as Record<string, unknown>
          const strippedRow = stripped as Record<string, unknown>
          if (Array.isArray(origRow.redaction_rules)) {
            const strippedRules = Array.isArray(strippedRow.redaction_rules) ? strippedRow.redaction_rules : []
            const preserveStringField = (origValue: unknown, hasStripped: boolean, strippedValue: unknown) => (
              typeof origValue === 'string' ? origValue : (hasStripped ? strippedValue : undefined)
            )
            strippedRow.redaction_rules = origRow.redaction_rules.map((originalRule, index) => rebuildObjectWithFallback(
              originalRule,
              strippedRules[index],
              {
                // Preserve RedactionRule string fields in their original key order: rules are
                // regex config (never masked stored secrets) and may match [REDACTED] text.
                name: preserveStringField,
                pattern: preserveStringField,
                replacement: preserveStringField,
              },
            ))
          }
          const origHttp = origRow.http
          const strippedHttp = strippedRow.http
          if (
            origHttp && typeof origHttp === 'object' && !Array.isArray(origHttp) &&
            strippedHttp && typeof strippedHttp === 'object' && !Array.isArray(strippedHttp) &&
            Array.isArray((origHttp as Record<string, unknown>).default_header_list)
          ) {
            const origHeaders = (origHttp as Record<string, unknown>).default_header_list as unknown[]
            const strippedHttpRecord = strippedHttp as Record<string, unknown>
            const strippedHeaders = Array.isArray(strippedHttpRecord.default_header_list) ? strippedHttpRecord.default_header_list : []
            strippedHttpRecord.default_header_list = origHeaders.map((originalHeader, index) => rebuildObjectWithFallback(
              originalHeader,
              strippedHeaders[index],
              {
                // Keep ScriptHeaderEntry required string fields as '' when a mask is stripped so
                // header/cookie editors never observe undefined (e.g. pinnedCookieNames .split).
                name: (origValue, hasStripped, strippedValue) => (typeof origValue === 'string' ? (hasStripped ? strippedValue : '') : (hasStripped ? strippedValue : undefined)),
                value: (origValue, hasStripped, strippedValue) => (typeof origValue === 'string' ? (hasStripped ? strippedValue : '') : (hasStripped ? strippedValue : undefined)),
              },
            ))
          }
          return stripped
        }
        if (sanitizedForm.runtime_settings) {
          sanitizedForm.runtime_settings = stripRuntimeRowMasks(sanitizedForm.runtime_settings)
        }
        sanitizedForm.groups = sanitizedForm.groups.map(group => (
          group.runtimeSettings
            ? { ...group, runtimeSettings: stripRuntimeRowMasks(group.runtimeSettings) }
            : group
        ))
        // Stripping a masked password/token can leave http.auth.username as a
        // sole credential; clear those newly orphaned fields cleanly as well.
        const orphans: string[] = []
        for (const { path, row } of scenarioFormRuntimeRows(sanitizedForm)) {
          // Evaluate orphaned sole-credential fields without override_fields inheritance suppression so
          // partial rows match Go's per-key detached validation while preserving override_fields on the row.
          for (const leaf of runtimeRowTypedCredentialPaths({ ...row, override_fields: undefined })) {
            if (clearRuntimeRowPath(row, leaf)) orphans.push(`${leaf} (${path})`)
          }
        }
        clearedOrphans = orphans
        detachedFormJson = JSON.stringify(sanitizedForm)
        masksStripped = detachedFormJson !== JSON.stringify(document.form)
        document = { ...document, editingId: null, editingUpdatedAt: '', form: sanitizedForm }
        delete document.baselineTag
        delete document.baselineForm
        delete document.baselineShapeId
        if (detachingNewRelease) delete document.releaseId
        assertDraftHasNoInlineCredentials(document.form, { allowMasks: false })
      }
    } catch (cause) {
      setError(getErrorMessage(cause, 'Unable to save the draft. Your edits remain here.'))
      return false
    }
    const body = { name: form.name.trim(), ...(editingId && !scenarioGone ? { scenario_id: editingId } : {}), document }
    const currentFormJson = flushFormJson()
    const savedReleaseId = detachingNewRelease ? '' : effectiveScenarioReleaseId
    const savedFingerprint = jsonArrayAfter(scenarioGone ? detachedFormJson : currentFormJson, [scenarioSourceMode, scenarioStartChoice, selectedShapeId, selectedLoadModelTemplateId, selectedCloneScenarioId, savedReleaseId])
    savingRef.current = true
    setSavePending(true)
    try {
      const saved = await persistScenarioProjectDraft(projectId, projectDraftRef.current, body, api)
      if (currentProjectIdRef.current !== projectId) return false
      const wasScenarioEdit = Boolean(editingId) && !scenarioGone
      // Unless the builder has moved on to other work meanwhile, it now
      // continues this draft, and the project holds its work.
      if (builderSessionRef.current === session) {
        projectDraftRef.current = { id: saved.id, revision: saved.revision, savedFingerprint }
        checkpointBaselineRef.current = savedFingerprint
        try { clearResolvedCheckpoint() } catch { /* The project draft is authoritative. */ }
        checkpointTargetRef.current = `draft:${saved.id}`
        if (scenarioGone) {
          draftScenarioGoneRef.current = null
          setEditingId(null)
          editingBaselineFormRef.current = ''
          resumedBaselineTagRef.current = ''
          editingBaselineUpdatedAtRef.current = ''
          originalShapeIdRef.current = ''
          scenarioReleaseLoadedRef.current = ''
          setLoadedScenarioReleaseLabel('')
          if (detachingNewRelease) {
            setScenarioReleaseId('')
            setNewScenarioReleaseName('')
          }
          setScenarioBaseline(null)
          setScenarioConflict(null)
          if (masksStripped) applyLoadedForm(document.form, detachedFormJson)
        }
        if (options?.syncRoute !== false) {
          emitScenarioRoute({ view: 'builder', scenarioDraftId: saved.id, scenarioStep: wizardStep })
        }
      }
      setError('')
      const maskNotice = masksStripped
        ? ` Masked credentials were removed${clearedOrphans.length ? ` (including ${clearedOrphans.join(', ')})` : ''} — re-enter them as {{secret.NAME}} references before launching.`
        : ''
      setSavedNotice(scenarioGone
        ? `Saved “${saved.name}” as a detached draft in this project; the original scenario was deleted.${maskNotice} Drafts can't be launched. To finish: ${reason}`
        : `Saved “${saved.name}” as a draft in this project${wasScenarioEdit ? '; the scenario keeps its saved version until these changes are complete' : ''}. Drafts can't be launched. To finish: ${reason}`)
      void loadProjectDrafts()
      return true
    } catch (cause) {
      if (currentProjectIdRef.current !== projectId) return false
      const conflict = projectDraftSaveConflict(cause)
      if (conflict === 'scenario_deleted') {
        // The same draft is saved again, without the deleted scenario.
        if (builderSessionRef.current === session && editingId) draftScenarioGoneRef.current = { session, projectId, scenarioId: editingId }
        setError('The scenario was deleted while saving. Save again to keep this draft without it.')
        return false
      }
      // Their version stays as it is; the next Save keeps these edits as a draft of their own.
      if (conflict && builderSessionRef.current === session) {
        const previousTarget = checkpointTargetRef.current
        if (previousTarget.startsWith('draft:') && activeCheckpointSavedAtRef.current) {
          const latest = readScenarioDraftCheckpoint(projectId, previousTarget)
          if (latest && latest.savedAt === activeCheckpointSavedAtRef.current) {
            clearScenarioAuthoringDraft(projectId, previousTarget)
            setAuthoringDraft(readScenarioDraftCheckpoint(projectId))
          }
          activeCheckpointSavedAtRef.current = ''
          autosaveSavedAtRef.current = ''
          autosaveReplacedRef.current = null
        }
        checkpointBaselineRef.current = ''
        projectDraftRef.current = null
        checkpointTargetRef.current = editingId ? `scenario:${editingId}` : 'new'
      }
      setError(conflict
        ? 'Someone saved this draft after you opened it, so it was not changed. Save again to keep your edits as a separate draft; theirs stays in the library.'
        : getErrorMessage(cause, 'Unable to save the draft. Your edits remain here.'))
      return false
    } finally {
      savingRef.current = false
      setSavePending(false)
    }
  }
  // Once the work is saved as a scenario, its draft has served its purpose.
  const settleProjectDraft = async (saved: { id: string; name?: string }) => {
    const projectId = activeProjectId
    const draft = projectDraftRef.current
    projectDraftRef.current = null
    if (!projectId || !draft) return
    // The desktop app's Recent entry for the draft (an import's scenario) now opens the scenario.
    void retargetRecent('scenario', draft.id, { name: saved.name || saved.id, route: savedScenarioBuilderHash(saved.id, projectId) })
    // Only the revision this builder saved or opened: anything saved to it since stays in the library.
    try { await api.deleteScenarioDraft(projectId, draft.id, draft.revision) } catch { /* It stays in the library to delete there. */ }
    void loadProjectDrafts()
  }
  const clearResolvedCheckpoint = () => {
    // Saving another scenario must not erase a different checkpoint, including
    // a newer draft saved by another tab during this request.
    const project = activeProjectId || ''
    const target = checkpointTargetRef.current
    const latest = readScenarioDraftCheckpoint(project, target)
    autosaveSavedAtRef.current = ''
    autosaveReplacedRef.current = null
    if (latest && latest.savedAt === activeCheckpointSavedAtRef.current) {
      clearScenarioAuthoringDraft(project, target)
      activeCheckpointSavedAtRef.current = ''
      setAuthoringDraft(readScenarioDraftCheckpoint(project))
    } else setAuthoringDraft(latest || readScenarioDraftCheckpoint(project))
  }
  // A save that replayed an earlier create: that scenario may have been
  // edited since, so the builder continues from it as it is now, with its own
  // baseline, never from this form (the next save could otherwise overwrite
  // those edits). As with the library's Edit, an archived one is not opened,
  // and one read without a baseline must be reloaded before it saves.
  const continueFromReplayedScenario = (saved: StoredScenario, baseline: ScenarioAuthoringBaseline | null, notice: string, options?: { syncRoute?: boolean }) => {
    clearScenarioBuilderDraft()
    try { clearResolvedCheckpoint() } catch { /* Server save succeeded; a local checkpoint may remain. */ }
    const label = `${saved.name || form.name}${saved.ref_key ? ` (${saved.ref_key})` : ''}`
    if (saved.archived_at) {
      if (options?.syncRoute === false) clearLocalBuilderState()
      else resetScenarioBuilder()
      setSavedNotice(`This draft had already been saved as ${label} by an earlier attempt, and that scenario has since been archived. Restore it from the Scenario library to edit it.`)
      return
    }
    const step = wizardStep
    const runTab = runSettingsTab
    const section = scenarioSettingsSection
    openEditFrom(saved, baseline, { step, syncRoute: options?.syncRoute })
    chooseRunSettingsTab(runTab)
    setScenarioSettingsSection(section)
    if (!baseline) setScenarioConflict({ reason: scenarioRevisionUnsupported, loading: false, current: null })
    setSavedNotice(`This draft had already been saved as ${label} by an earlier attempt; showing that scenario as it is now.${notice}`)
    setSavedInputWarnings(saved.input_warnings || [])
  }

  // One Save: a complete scenario saves as a scenario; anything else saves as a
  // draft in the project, which nothing can launch.
  const saveScenario = async (options?: { syncRoute?: boolean }): Promise<boolean> => {
    if (monitorEditorError) {
      setError(monitorEditorError)
      if (options?.syncRoute !== false) openRunSettingsTarget('scenario', 'advanced')
      return false
    }
    if (slaEditorError || jointEvidenceBlockingMessage) {
      setError(slaEditorError || jointEvidenceBlockingMessage)
      if (options?.syncRoute !== false) {
        if (slaEditorError) openSlaErrorTarget()
        else openRunSettingsTarget('scenario', 'advanced')
      }
      return false
    }
    if (editingId && scenarioIncompleteReason) {
      setError(`Complete the scenario before saving changes: ${scenarioIncompleteReason}`)
      return false
    }
    if (scenarioIncompleteReason) return saveProjectDraft(scenarioIncompleteReason, options)
    const persisted = await persistScenario()
    if (!persisted) return false
    const { saved } = persisted
    void settleProjectDraft(saved)
    if (persisted.replayed) {
      continueFromReplayedScenario(saved, persisted.baseline, '', options)
      void refresh()
      return true
    }
    setEditingId(saved.id)
    if (scenarioReleaseId === '__new__') setScenarioReleaseId(scenarioReleaseLoadedRef.current)
    const savedForm = currentDraftRef.current.form
    const savedFormJson = flushFormJson()
    cleanFormRef.current = savedForm
    editingBaselineFormRef.current = savedFormJson
    resumedBaselineTagRef.current = ''
    editingBaselineUpdatedAtRef.current = saved.updated_at || ''
    checkpointBaselineRef.current = jsonArrayAfter(savedFormJson, [
      scenarioSourceMode,
      scenarioStartChoice,
      selectedShapeId,
      selectedLoadModelTemplateId,
      selectedCloneScenarioId,
      effectiveScenarioReleaseId,
    ])
    if (options?.syncRoute !== false) {
      emitScenarioRoute({ view: 'builder', scenarioId: saved.id, scenarioStep: wizardStep })
    }
    clearScenarioBuilderDraft()
    try { clearResolvedCheckpoint() } catch { /* Server save succeeded; a local checkpoint may remain. */ }
    checkpointTargetRef.current = `scenario:${saved.id}`
    void refresh()
    return true
  }
  saveAuthoringRef.current = saveScenario

  // A resumed edit adopts the durable baseline only when it is the revision
  // the draft was loaded from (its tag; older checkpoints: the listed update
  // time). Otherwise the editor opens reconciliation against the draft's own
  // original, so a stale draft can never present a newer tag.
  const bindResumedScenarioBaseline = async (id: string, draft: ScenarioAuthoringDraft) => {
    const generation = scenarioDraftGenerationRef.current
    const scopeProjectId = activeProjectId
    try {
      const restored = await restoreScenarioDraftBaseline(id, scopeProjectId, draft, {
        api, isCurrent: () => generation === scenarioDraftGenerationRef.current && currentProjectIdRef.current === scopeProjectId,
      })
      if (restored.kind === 'superseded') return
      if (restored.kind === 'baseline') {
        resumedBaselineTagRef.current = ''
        setScenarioBaseline(restored.baseline)
      } else if (draft.baselineTag) setScenarioConflict(conflict => conflict || { reason: 'The scenario changed after this draft was saved. Load the current baseline, review the differences, then reapply your draft.', loading: false, current: null })
    } catch { /* The next save asks for a reviewed baseline. */ }
  }

  const loadScenarioConflictBaseline = async () => {
    const id = editingId
    if (!id || !scenarioConflict || scenarioConflict.loading) return
    const generation = scenarioDraftGenerationRef.current
    const scopeProjectId = activeProjectId
    const current = () => generation === scenarioDraftGenerationRef.current && currentProjectIdRef.current === scopeProjectId
    setScenarioConflict(conflict => conflict && { ...conflict, loading: true })
    try {
      const fresh = await api.getScenario(id)
      if (!current()) return
      const baseline = scenarioBaselineFromRead(fresh, scopeProjectId || undefined)
      const latestForm = scenarioFormStateFromStoredScenario(fresh, scripts[0]?.id || '')
      setScenarioConflict(conflict => conflict && { ...conflict, loading: false, current: { baseline, scenario: fresh, form: latestForm } })
    } catch (err: unknown) {
      if (current()) setScenarioConflict(conflict => conflict && { ...conflict, loading: false, reason: getErrorMessage(err, 'Unable to load the current scenario baseline. Your draft is retained.') })
    }
  }

  // Reapply carries the draft's changes (from the form it was loaded with)
  // onto the reviewed scenario; the reviewed baseline becomes the one the
  // next save presents.
  const reapplyScenarioConflictDraft = () => {
    const current = scenarioConflict?.current
    if (!current) return
    const original = parseScenarioForm(editingBaselineFormRef.current) || current.form
    let merged: ScenarioFormState
    try {
      merged = reapplyAuthoringDraft(original, form, current.form)
    } catch (err: unknown) {
      setScenarioConflict(conflict => conflict && { ...conflict, reason: getErrorMessage(err, 'Unable to reapply the draft.') })
      return
    }
    const latestShapeId = scenarioShapeId(current.scenario)
    if (selectedShapeId === originalShapeIdRef.current) setSelectedShapeId(latestShapeId)
    originalShapeIdRef.current = latestShapeId
    editingBaselineFormRef.current = JSON.stringify(current.form)
    resumedBaselineTagRef.current = ''
    editingBaselineUpdatedAtRef.current = current.scenario.updated_at || ''
    cleanFormRef.current = current.form
    const nextSnapshot = { form: merged, json: JSON.stringify(merged) }
    settledFormSnapshotRef.current = nextSnapshot
    setSettledFormSnapshot(nextSnapshot)
    setForm(merged)
    setScenarioBaseline(current.baseline)
    setScenarioConflict(null)
    setError('')
    setSavedNotice('Draft reapplied onto the current scenario. Locally changed fields and group lists took precedence; review them, then save.')
  }

  const reloadScenarioFromConflict = () => {
    const current = scenarioConflict?.current
    if (!current) return
    const step = wizardStep
    const runTab = runSettingsTab
    const section = scenarioSettingsSection
    const visited = maxVisitedWizardIndex
    openEditFrom(current.scenario, current.baseline, { step })
    setWizardStep(step)
    // Stay on the same Run settings tab and section (Monitoring is where a
    // bindings conflict is reported).
    chooseRunSettingsTab(runTab)
    setScenarioSettingsSection(section)
    setMaxVisitedWizardIndex(visited)
    setSavedNotice('Reloaded the current scenario. Your draft was discarded.')
  }

  // Diff lists what changed on the server since the draft's baseline (over
  // the canonical authoring document) and what the draft changed locally.
  const scenarioConflictDiff = () => {
    const current = scenarioConflict?.current
    if (!current) return []
    const original = parseScenarioForm(editingBaselineFormRef.current) || current.form
    const canonical = (baseline: ScenarioAuthoringBaseline) => ({ scenario: baseline.projection.scenario, library_placement: baseline.projection.library_placement, monitor_selection: baseline.projection.monitor_selection })
    const originalShape = originalShapeIdRef.current
    const serverPaths = scenarioBaseline
      ? authoringChangedPaths(canonical(scenarioBaseline), canonical(current.baseline), 'Scenario')
      : authoringChangedPaths(buildScenarioDraftPayload(original, originalShape), buildScenarioDraftPayload(current.form, scenarioShapeId(current.scenario)), 'Scenario')
    return [
      { label: 'Changed in the current scenario since your draft was loaded', paths: serverPaths, empty: 'No authored-field differences.' },
      { label: 'Changed in your draft', paths: authoringChangedPaths(buildScenarioDraftPayload(original, originalShape), buildScenarioDraftPayload(form, selectedShapeId), 'Scenario'), empty: 'No local changes.' },
    ]
  }

  // Saving monitor bindings advances the scenario revision. When nothing else
  // changed, the editor adopts the new baseline so its next save is not a
  // self-inflicted conflict.
  const adoptBaselineAfterBindingsSave = async () => {
    const id = editingId
    const previous = scenarioBaseline
    if (!id || !previous) return
    const generation = scenarioDraftGenerationRef.current
    try {
      const fresh = await api.getScenario(id)
      if (generation !== scenarioDraftGenerationRef.current) return
      const next = adoptableAfterBindingsSave(previous, scenarioBaselineFromRead(fresh, activeProjectId || undefined))
      if (next) setScenarioBaseline(current => current === previous ? next : current)
    } catch { /* The next save reconciles. */ }
  }

  const resumeAuthoringDraft = () => {
    if (!authoringDraft || authoringDraft.projectId !== activeProjectId || !canManageTests) return
    // Unsaved work on a project draft still continues that draft.
    resumeDraftDocument(authoringDraft, authoringDraft.projectDraft || null)
  }
  // Opens a draft document in the builder: this browser's unsaved work, or a
  // draft saved to the project (openedName; its next Save then updates it).
  const resumeDraftDocument = (draft: ScenarioAuthoringDraft, projectDraft: { id: string; revision: number } | null, openedName?: string, stepOverride?: ScenarioWizardStep) => {
    resetBuilderToBlank()
    const existing = scenarios.find(item => item.id === draft.editingId)
    // A draft that recorded its baseline stays an edit of that scenario and
    // reconciles against its own original; an older checkpoint resumes as an
    // edit only while the listed scenario is unchanged.
    const recorded = Boolean(existing && draft.baselineTag && draft.baselineForm)
    const canResumeEdit = Boolean(recorded || (existing && existing.updated_at === draft.editingUpdatedAt))
    const project = activeProjectId || ''
    const resumeTarget: ScenarioDraftTarget = projectDraft?.id
      ? `draft:${projectDraft.id}`
      : canResumeEdit && draft.editingId
        ? `scenario:${draft.editingId}`
        : 'new'
    checkpointTargetRef.current = resumeTarget
    // When a scenario:<id> checkpoint detaches to 'new' because the scenario vanished or changed
    // without a recorded baseline, migrate or clear the stale scenario:<id> entry so Discard and
    // autosave stay aligned with payload editingId: null.
    let detachedSavedAt = draft.savedAt
    if (!projectDraft?.id && draft.editingId && !canResumeEdit) {
      const staleTarget: ScenarioDraftTarget = `scenario:${draft.editingId}`
      const latestStale = readScenarioDraftCheckpoint(project, staleTarget)
      if (latestStale && latestStale.savedAt === draft.savedAt) {
        clearScenarioAuthoringDraft(project, staleTarget)
        if (!readScenarioDraftCheckpoint(project, 'new')) {
          try {
            saveScenarioAuthoringDraft({ ...draft, editingId: null, projectDraft: undefined }, 'new')
          } catch { detachedSavedAt = '' }
        } else {
          detachedSavedAt = ''
        }
        setAuthoringDraft(readScenarioDraftCheckpoint(project))
      } else {
        detachedSavedAt = ''
      }
    }
    const loadedScenarioRelease = canResumeEdit ? existing?.library_assignment?.releases[0]?.id || '' : ''
    const resumedRelease = draft.releaseId !== undefined ? draft.releaseId : loadedScenarioRelease
    const resumedFingerprint = JSON.stringify([draft.form, draft.source, draft.startChoice, draft.shapeId, draft.templateId, draft.cloneId, resumedRelease])
    // Work from this browser may differ from what the project holds.
    projectDraftRef.current = projectDraft && { id: projectDraft.id, revision: projectDraft.revision, savedFingerprint: openedName === undefined ? '' : resumedFingerprint }
    // Only this browser's own checkpoint carries its create intent.
    createIntentRef.current = openedName === undefined && !draft.editingId ? draft.createIntent ?? null : null
    activeCheckpointSavedAtRef.current = detachedSavedAt
    applyLoadedForm(draft.form)
    setSlaGroupKeys(allocateTransactionSlaGroupKeys(Math.max(1, draft.form.groups.length)))
    const storedGoal = draft.form.goal_config?.workload_shape_config?.goal_driven
    setGoalArtModes(Object.fromEntries(Object.entries(storedGoal?.groups || {}).map(([key, group]) => [key, group.art?.basis || 'manual'])))
    goalGuardrailsEditedRef.current = draft.form.goal_config?.min_vusers !== undefined || draft.form.goal_config?.max_vusers !== undefined
    const storedClosed = draft.form.goal_config?.workload_shape_config?.closed_vuser
    closedRampDownEnabledOnceRef.current = new Set(storedClosed ? storedClosed.scope === 'group' ? Object.keys(storedClosed.groups || {}) : ['scenario'] : [])
    setEditingId(canResumeEdit ? draft.editingId : null)
    // A resumed edit shows the scenario's release again (or the draft's edited release), so a save keeps it.
    setScenarioReleaseId(resumedRelease)
    scenarioReleaseLoadedRef.current = loadedScenarioRelease
    editingBaselineFormRef.current = !canResumeEdit || !existing ? '' : JSON.stringify(recorded ? draft.baselineForm : scenarioFormStateFromStoredScenario(existing, '', false))
    originalShapeIdRef.current = !canResumeEdit || !existing ? '' : recorded ? draft.baselineShapeId || '' : scenarioShapeId(existing)
    resumedBaselineTagRef.current = recorded ? draft.baselineTag || '' : ''
    editingBaselineUpdatedAtRef.current = !canResumeEdit || !existing ? '' : recorded ? draft.editingUpdatedAt : existing.updated_at || ''
    if (canResumeEdit && draft.editingId) void bindResumedScenarioBaseline(draft.editingId, draft)
    setScenarioSourceMode(draft.source); setScenarioStartChoice(draft.startChoice); setModelFamilyChoice('')
    setScenarioStartPath(draft.source === 'existing' && draft.cloneId && !draft.editingId ? 'copy' : 'new')
    setSelectedShapeId(draft.shapeId); setSelectedLoadModelTemplateId(draft.templateId); setSelectedCloneScenarioId(draft.cloneId)
    const nextStep = stepOverride ?? draft.step
    const stepIndex = scenarioWizardSteps.findIndex(item => item.id === nextStep)
    setWizardStep(nextStep)
    // A link to this draft's Run settings may name its tab.
    if (nextStep === 'run' && projectDraft?.id && currentRouteTargetRef.current.initialScenarioDraftId === projectDraft.id) chooseRunSettingsTab(routedRunSettingsTab(currentRouteTargetRef.current))
    setMaxVisitedWizardIndex(stepIndex >= 0 ? Math.max(draft.visited, stepIndex) : draft.visited)
    // A resumed draft's visited steps are the author's, not a link's.
    setLinkedWizardIndex(0)
    setInspectingScenario(false)
    setShowPlans(false)
    setShowForm(true)
    emitScenarioRoute({
      view: 'builder',
      ...(projectDraft?.id
        ? { scenarioDraftId: projectDraft.id }
        : canResumeEdit && draft.editingId
          ? { scenarioId: draft.editingId }
          : {}),
      scenarioStep: nextStep,
    }, { notifyViewChange: true })
    checkpointBaselineRef.current = resumedFingerprint
    const withheld = draft.withheldCredentials?.length
      ? ` Typed credentials this draft held were removed: ${draft.withheldCredentials.join(', ')}. Re-enter them as {{secret.NAME}} references to project credentials.`
      : ''
    setSavedNotice((draft.editingId && !canResumeEdit ? 'Resumed as a new scenario because the original changed or is unavailable. Review before saving.'
      : openedName !== undefined ? `Opened the draft “${openedName}”. Save keeps it as a draft until it is complete, then saves it as a scenario.`
        : 'Resumed unsaved work from this browser. Validate the current scripts before configuring a run.') + withheld)
  }
  // Opens a project draft in the builder; says whether it opened, failed (with
  // the reason shown) or was set aside for something opened meanwhile.
  const openProjectDraft = async (summary: ScenarioDraftSummary, step?: ScenarioWizardStep, options?: { routeDraftId?: string }): Promise<'opened' | 'failed' | 'skipped'> => {
    const projectId = activeProjectId
    if (!projectId) return 'skipped'
    if (!canManageTests) {
      setError('Current session can view scenarios but cannot create or edit them.')
      return 'failed'
    }
    const session = builderSessionRef.current
    const generation = ++openProjectDraftGenerationRef.current
    openingDraftIdRef.current = summary.id
    setOpeningDraftId(summary.id)
    try {
      const stored = await api.getScenarioDraft(projectId, summary.id)
      // Something else was opened meanwhile.
      if (
        currentProjectIdRef.current !== projectId ||
        builderSessionRef.current !== session ||
        openProjectDraftGenerationRef.current !== generation ||
        (options?.routeDraftId !== undefined && currentRouteTargetRef.current.initialScenarioDraftId !== options.routeDraftId)
      ) return 'skipped'
      const draft = parseScenarioDraftCheckpoint(stored.document, projectId)
      if (!draft) {
        setError(`The draft “${stored.name || summary.name}” cannot be opened by this version of the builder. Delete it, or open it where it was saved.`)
        return 'failed'
      }
      resumeDraftDocument(draft, { id: stored.id, revision: stored.revision }, stored.name, step)
      return 'opened'
    } catch (cause) {
      if (
        currentProjectIdRef.current !== projectId ||
        builderSessionRef.current !== session ||
        openProjectDraftGenerationRef.current !== generation ||
        (options?.routeDraftId !== undefined && currentRouteTargetRef.current.initialScenarioDraftId !== options.routeDraftId)
      ) return 'skipped'
      setError(getErrorMessage(cause, 'Unable to open the draft.'))
      return 'failed'
    } finally {
      if (generation === openProjectDraftGenerationRef.current) {
        openingDraftIdRef.current = ''
        setOpeningDraftId('')
      }
    }
  }
  openProjectDraftRef.current = openProjectDraft
  const deleteProjectDraft = async (summary: ScenarioDraftSummary) => {
    const projectId = activeProjectId
    if (!projectId || !canManageTests) return
    if (!(await confirmAction(`Delete the draft “${summary.name}”? ${summary.scenario_id ? 'The scenario it changes keeps its saved version. ' : ''}This cannot be undone.`, { title: 'Delete draft', confirmLabel: 'Delete draft', destructive: true }))) return
    try {
      await api.deleteScenarioDraft(projectId, summary.id)
      if (projectDraftRef.current?.id === summary.id) projectDraftRef.current = null
    } catch (cause) {
      if (currentProjectIdRef.current === projectId) setError(getErrorMessage(cause, 'Unable to delete the draft.'))
    }
    void loadProjectDrafts()
  }

  const saveScenarioAndCreateTest = async () => {
    const persisted = await persistScenario()
    if (!persisted) return
    const { saved } = persisted
    void settleProjectDraft(saved)
    if (persisted.replayed) {
      // The scenario as it is now may differ from this form: show it before
      // a run is configured from it.
      continueFromReplayedScenario(saved, persisted.baseline, ' Review it, then choose Save and configure run again.')
      void refresh()
      return
    }
    try { clearResolvedCheckpoint() } catch { /* The server save is authoritative. */ }
    // Publish the saved state before the parent evaluates navigation guards.
    flushSync(clearLocalBuilderState)
    onCreateTestFromScenario?.(saved.id)
    void refresh()
  }

  // Row and bulk deletes share the one destructive confirmation.
  const requestDeleteScenario = async (scenario: StoredScenario) => {
    if (!(await confirmAction(`Permanently delete “${scenario.name || 'this scenario'}”? Scenarios with linked results cannot be deleted. This cannot be undone.`, { title: 'Delete scenario', confirmLabel: 'Delete scenario', destructive: true }))) return
    await deleteScenario(scenario.id)
  }

  const deleteScenario = async (id: string) => {
    if (assigningScenarioIds.has(id)) return
    if (!canManageTests) {
      setError('Current session can view scenarios but cannot delete them.')
      return
    }
    const scopeProjectId = activeProjectId
    setDeletingScenarioIds(current => new Set(current).add(id))
    try {
      await api.deleteScenario(id, scenarios.find(scenario => scenario.id === id)?.updated_at)
      if (currentProjectIdRef.current !== scopeProjectId) return
      setAllScenarios(current => current.filter(scenario => scenario.id !== id))
      setInspectedScenarioId(current => current === id ? null : current)
      setSelectedScenarioIds(current => {
        const next = new Set(current)
        next.delete(id)
        return next
      })
      await refresh()
    } catch (err: unknown) {
      if (currentProjectIdRef.current === scopeProjectId) {
        setError(getErrorMessage(err, 'Unable to delete scenario'))
        if (err instanceof ScenarioChangedSinceObserved) void refresh()
      }
    } finally {
      if (currentProjectIdRef.current === scopeProjectId) {
        setDeletingScenarioIds(current => {
          const next = new Set(current)
          next.delete(id)
          return next
        })
      }
    }
  }

  const toggleScenarioSelection = (id: string) => {
    setSelectedScenarioIds(current => {
      const next = new Set(current)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }

  const toggleAllVisibleScenarios = (checked: boolean) => {
    setSelectedScenarioIds(current => {
      const next = new Set(current)
      visibleScenarioIds.forEach(id => checked ? next.add(id) : next.delete(id))
      return next
    })
  }

  const deleteSelectedScenarios = async () => {
    const ids = selectedVisibleScenarioIds.filter(id => !deletingScenarioIds.has(id))
    if (!canManageTests || ids.length === 0 || !(await confirmAction(`Delete ${ids.length} selected scenario${ids.length === 1 ? '' : 's'}? Scenarios with linked results cannot be deleted.`, { title: ids.length === 1 ? 'Delete scenario' : 'Delete scenarios', confirmLabel: ids.length === 1 ? 'Delete scenario' : 'Delete scenarios', destructive: true }))) return
    const scopeProjectId = activeProjectId
    setDeletingScenarioIds(current => new Set([...current, ...ids]))
    setError('')
    const observed = new Map(scenarios.map(scenario => [scenario.id, scenario.updated_at]))
    const outcomes = await boundedAllSettled(ids, id => api.deleteScenario(id, observed.get(id)))
    if (currentProjectIdRef.current !== scopeProjectId) return
    const deletedIds = ids.filter((_, index) => outcomes[index]?.status === 'fulfilled')
    const failed = outcomes.flatMap((outcome, index) => outcome.status === 'rejected'
      ? [{ id: ids[index], reason: getErrorMessage(outcome.reason, 'delete failed') }]
      : [])
    const deleted = new Set(deletedIds)
    setAllScenarios(current => current.filter(scenario => !deleted.has(scenario.id)))
    setInspectedScenarioId(current => current && deleted.has(current) ? null : current)
    setSelectedScenarioIds(current => {
      const next = new Set(current)
      deletedIds.forEach(id => next.delete(id))
      return next
    })
    setDeletingScenarioIds(current => {
      const next = new Set(current)
      ids.forEach(id => next.delete(id))
      return next
    })
    if (failed.length > 0) {
      const details = failed.slice(0, 3).map(item => `${item.id}: ${item.reason}`).join('; ')
      const suffix = failed.length > 3 ? `; ${failed.length - 3} more failed` : ''
      setError(`Deleted ${deletedIds.length} of ${ids.length} selected scenarios. ${details}${suffix}`)
    }
    await refresh()
  }

  const assignmentRecommendation = draftEstimate?.assignment_recommendation
  const availableTargets = assignmentRecommendation?.available_targets || []
  const availableLabels = assignmentRecommendation?.available_labels || {}
  const rootAssignment = assignmentFromForm(form)

  const updateRootAssignment = (next?: GeneratorAssignmentSettings) => {
    const assignment = cloneAssignment(next) || { mode: 'auto' as const }
    setForm(previous => ({
      ...previous,
      assignment,
    }))
  }

  const currentWizardIndex = scenarioWizardSteps.findIndex(step => step.id === wizardStep)
  const scenarioReleaseChanged = effectiveScenarioReleaseId !== scenarioReleaseLoadedRef.current
  const hasPendingFormDiff = formJsonPending && form !== cleanFormRef.current
  // A builder a link opened at a later step has only the link's visit to show,
  // so any change from the blank form (run settings, data, groups) is the
  // author's progress even before they pick a script or move on.
  const linkedFormEdited = linkedWizardIndex > 0 && JSON.stringify(form) !== blankScenarioFormJSON
  const authoredVisitedWizardIndex = maxVisitedWizardIndex > linkedWizardIndex || linkedFormEdited ? maxVisitedWizardIndex : 0
  const hasNewScenarioProgress = hasScenarioBuilderProgress({ form, scenarioStartChoice, maxVisitedWizardIndex: authoredVisitedWizardIndex }) || Boolean(effectiveScenarioReleaseId)
  const hasUnsavedFormEdits = editingId
    ? Boolean(editingBaselineFormRef.current) && (
      hasPendingFormDiff
      || (!formJsonPending && formJson !== editingBaselineFormRef.current)
      || sourcePending
      || scenarioReleaseChanged
    )
    : hasNewScenarioProgress
  const scenarioHasCheckpointChanges = showForm && (
    hasPendingFormDiff
      ? (editingId ? Boolean(editingBaselineFormRef.current) : hasNewScenarioProgress)
      : checkpointBaselineRef.current !== checkpointFingerprint && hasUnsavedFormEdits
  )
  // A metric SLA error is derived from the form, not an edit: a stored value that fails today's validation
  // must not make a scenario look unsaved the moment it is opened.
  const scenarioBuilderDirty = showForm && (
    Boolean(slaEditorError)
    || monitorBindingsDirty
    || trafficSourceDirty
    || csvSourceDirty
    || (scenarioReleaseChanged && !(projectDraftRef.current && !formJsonPending && projectDraftRef.current.savedFingerprint === checkpointFingerprint))
    || scenarioHasCheckpointChanges
  )
  resetBuilderToBlankRef.current = resetBuilderToBlank
  clearLocalBuilderStateRef.current = clearLocalBuilderState
  resetScenarioBuilderRef.current = resetScenarioBuilder
  refreshRef.current = refresh
  isScenarioBuilderDirtyRef.current = () => scenarioBuilderDirty
  const hasExternalOrUnappliedDirty = monitorBindingsDirty || trafficSourceDirty || csvSourceDirty
  const externalGuardDescription = monitorBindingsDirty && (trafficSourceDirty || csvSourceDirty)
    ? 'Scenario builder has unapplied workload source edits and unsaved monitor bindings. Apply or save them in the builder first, discard your changes, or keep editing.'
    : monitorBindingsDirty
      ? 'Monitor bindings are saved separately in Run settings › Monitoring. Save them there before leaving, discard changes, or keep editing.'
      : trafficSourceDirty || csvSourceDirty
        ? 'Your workload source changes have not been applied to the scenario yet. Apply them in Model & shape before leaving, discard changes, or keep editing.'
        : undefined
  const hasExternalOrUnappliedDirtyRef = useRef(false)
  hasExternalOrUnappliedDirtyRef.current = hasExternalOrUnappliedDirty
  const externalGuardDescriptionRef = useRef<string | undefined>(undefined)
  externalGuardDescriptionRef.current = externalGuardDescription
  const scenarioBuilderGuard = useMemo<NavigationGuard>(() => ({
    id: 'scenario-builder',
    label: 'Scenario builder',
    canSave: !hasExternalOrUnappliedDirty,
    description: externalGuardDescription,
    isDirty: () => isScenarioBuilderDirtyRef.current(),
    save: async () => {
      if (hasExternalOrUnappliedDirtyRef.current) {
        if (externalGuardDescriptionRef.current) setError(externalGuardDescriptionRef.current)
        return false
      }
      const saved = await saveAuthoringRef.current({ syncRoute: false })
      if (!saved) return false
      clearLocalBuilderStateRef.current()
      void refreshRef.current()
      return true
    },
    discard: () => {
      clearScenarioBuilderDraft()
      discardAutosavedCheckpoint()
      clearLocalBuilderStateRef.current()
    },
  }), [discardAutosavedCheckpoint, externalGuardDescription, hasExternalOrUnappliedDirty])
  useNavigationGuard(showForm ? scenarioBuilderGuard : null, scenarioBuilderDirty)
  const returnFromReviewScript = useCallback(
    () => void runGuarded(() => { setScriptDetour(null); void refresh(); refreshScenarioData() }, [scenarioBuilderGuard.id]),
    [refresh, refreshScenarioData, runGuarded, scenarioBuilderGuard.id],
  )
  const returnFromPrerequisiteScript = useCallback(
    () => void runGuarded(() => {
      setPrerequisiteScript(null)
      setScriptSelectionTargetIndex(null)
    }, [scenarioBuilderGuard.id]),
    [runGuarded, scenarioBuilderGuard.id],
  )
  const scenarioDetourFallbackContribution = useMemo(() => {
    if (!reviewScriptId && !prerequisiteScript) return null
    return {
      id: 'scenario-detour-fallback',
      title: reviewScriptId ? 'Review script' : 'Create prerequisite script',
      secondaryActions: [
        {
          id: 'return-to-scenario',
          label: 'Return to scenario builder',
          ariaLabel: 'Return to scenario builder',
          compactLabel: 'Scenario',
          onClick: reviewScriptId ? returnFromReviewScript : returnFromPrerequisiteScript,
          tone: 'secondary' as const,
        },
      ],
      priority: 5,
    }
  }, [prerequisiteScript, returnFromPrerequisiteScript, returnFromReviewScript, reviewScriptId])
  useTopbarContribution(scenarioDetourFallbackContribution ?? scenarioTopbarContribution)
  // Checkpoint unsaved builder progress in this browser (debounced), so a
  // reload or restart offers "Resume draft" instead of losing the work. This
  // does not move the dirty baseline: leaving still asks to save or discard.
  // The browser keeps one checkpoint per project, so autosave never replaces
  // a checkpoint of other work (an unresumed draft, another tab's save).
  // Writes this builder's checkpoint unless the browser holds another one (an
  // unresumed draft, another tab's save). Best effort: an explicit Save draft
  // reports errors.
  const writeOwnCheckpoint = () => {
    const build = buildBrowserDraftRef.current
    const target = checkpointTargetRef.current
    if (!build || !activeProjectId) return
    try {
      const latest = readScenarioDraftCheckpoint(activeProjectId, target)
      if (latest && latest.savedAt !== activeCheckpointSavedAtRef.current) {
        setAutosaveSkipped('Another unresumed draft for this work already exists in this browser.')
        return
      }
      if (!autosaveSavedAtRef.current) autosaveReplacedRef.current = latest
      const link = projectDraftRef.current
      const draft: ScenarioAuthoringDraft = { ...build(), ...(link ? { projectDraft: { id: link.id, revision: link.revision } } : {}) }
      saveScenarioAuthoringDraft(draft, target)
      activeCheckpointSavedAtRef.current = draft.savedAt
      autosaveSavedAtRef.current = draft.savedAt
      setAutosaveSkipped('')
    } catch (cause) {
      // Best effort, but never silent: a reload would lose these edits.
      setAutosaveSkipped(getErrorMessage(cause, 'The browser could not store a checkpoint.'))
    }
  }
  writeOwnCheckpointRef.current = writeOwnCheckpoint
  const shouldFlushCheckpointOnLeaveRef = useRef(false)
  shouldFlushCheckpointOnLeaveRef.current = Boolean(
    showForm && canManageTests && activeProjectId && scenarioHasCheckpointChanges && !monitorEditorError && !slaEditorError,
  )
  useEffect(() => {
    flushFormJson()
  }, [flushFormJson, wizardStep])
  useEffect(() => {
    if (!showForm || !canManageTests || !activeProjectId || !scenarioHasCheckpointChanges || monitorEditorError || slaEditorError) return undefined
    const timer = window.setTimeout(() => {
      flushFormJson()
      writeOwnCheckpointRef.current()
    }, SCENARIO_AUTOSAVE_DELAY_MS)
    return () => window.clearTimeout(timer)
  }, [
    activeProjectId,
    canManageTests,
    effectiveScenarioReleaseId,
    flushFormJson,
    form,
    maxVisitedWizardIndex,
    monitorEditorError,
    scenarioHasCheckpointChanges,
    scenarioSourceMode,
    scenarioStartChoice,
    selectedCloneScenarioId,
    selectedLoadModelTemplateId,
    selectedShapeId,
    showForm,
    slaEditorError,
    wizardStep,
  ])
  useEffect(() => {
    const flushCheckpoint = () => {
      if (!shouldFlushCheckpointOnLeaveRef.current) return
      flushFormJson()
      writeOwnCheckpointRef.current()
    }
    window.addEventListener('beforeunload', flushCheckpoint)
    return () => {
      window.removeEventListener('beforeunload', flushCheckpoint)
    }
  }, [flushFormJson])
  // Script-local navigation retains the scenario mounted underneath it. Global
  // navigation outside this provider must still resolve both dirty editors.
  const prerequisiteNavigationRunner = useMemo(() => ({
    ...navigationRunner,
    runGuarded: (proceed: () => void, retainedGuardIds: readonly string[] = []) =>
      runGuarded(proceed, [...retainedGuardIds, scenarioBuilderGuard.id]),
  }), [navigationRunner, runGuarded, scenarioBuilderGuard.id])


  useEffect(() => {
    if (currentWizardIndex >= 0) {
      setMaxVisitedWizardIndex(current => Math.max(current, currentWizardIndex))
    }
  }, [currentWizardIndex])

  useEffect(() => {
    if (!showForm) return
    let cancelled = false
    api.getSystemInventory()
      .then(response => {
        if (!cancelled) setGeneratorInventory(response.generators || [])
      })
      .catch(() => {
        if (!cancelled) setGeneratorInventory([])
      })
    return () => {
      cancelled = true
    }
  }, [api, showForm])

  const shapeLabel = selectedTemplate?.name || selectedShape?.support.name || (scenarioSourceMode === 'existing' ? 'Modeled from scenario' : scenarioSourceMode === 'csv_driven' ? 'CSV Driven' : 'Manual shape')
  const goalSizingIncomplete = isGoalDriven && formGroups.some((_, index) => !(Number(goalDrivenConfig.groups[goalDrivenGroupKey(index)]?.art?.art_ms) > 0))
  const validationLabel = loadModelValidationLoading ? 'Checking' : loadModelValidationError ? 'Validation failed' : loadModelValidation ? formatLoadModelDimension(loadModelValidation.status) : 'Not validated'
  const requiredDraftReady = Boolean(form.name.trim() && (form.termination_mode === 'iterations' || isValidDurationInput(form.duration)) && formGroups.every(group => group.script_id) && !scenarioGroupNameError)
  const sourceStepComplete = !sourcePending && (scenarioStartChoice === 'goal'
    ? isGoalDriven
    : scenarioSourceMode === 'existing'
      ? Boolean(selectedCloneScenarioId)
      : Boolean(selectedShapeId || selectedLoadModelTemplateId))
  // Goal-Driven has one variant: with the model chosen and no variant yet,
  // Next takes it and goes on to its targets.
  const goalVariantOnNext = wizardStep === 'source' && modelFamilyChoice === 'goal' && !selectedShapeId && !selectedLoadModelTemplateId
    && scenarioSourceMode !== 'existing' && scenarioSourceMode !== 'traffic_profile' && scenarioSourceMode !== 'csv_driven'
  // Why Next is unavailable, said next to it instead of a silently disabled button.
  const nextStepBlockedReason = wizardStep === 'scripts'
    ? (formGroups.length === 0 || formGroups.some(group => !group.script_id))
      ? 'Choose a script for every group to continue.'
      : scenarioGroupNameError
        ? scenarioGroupNameError
        : !form.name.trim()
          ? 'Enter a scenario name above to continue.'
          : ''
    : wizardStep === 'source'
      ? (goalVariantOnNext ? '' : sourcePending ? sourcePendingMessage : !sourceStepComplete
        ? (scenarioSourceMode === 'existing'
          ? 'Choose a scenario to copy to continue.'
          : modelFamilyChoice === 'traffic-profile'
            ? (trafficProfileShapeEnabled && csvDrivenShapeEnabled
              ? 'Apply a production traffic profile or CSV schedule below to continue.'
              : csvDrivenShapeEnabled
                ? 'Apply a CSV schedule below to continue.'
                : 'Apply a production traffic profile below to continue.')
            : modelFamilyChoice
              ? 'Choose a variant below (Use …) to continue.'
              : 'Choose a load model to continue.')
        : '')
      : wizardStep === 'run'
        ? (!sourceStepComplete
          ? 'Complete Model & shape before continuing from Run settings.'
          : goalSizingIncomplete
            ? 'Set a positive Average response time (ART) for every group to continue.'
            : !(form.termination_mode === 'iterations' || isValidDurationInput(form.duration))
              ? 'Set a valid scenario duration to continue.'
              : blockingStageTimelineMessage || steppedRampBlockingMessage || closedVUserBlockingMessage || goalDrivenBlockingMessage || slaEditorError || jointEvidenceBlockingMessage || '')
        : ''
  const wizardStepCompletion: Record<ScenarioWizardStep, boolean> = {
    source: sourceStepComplete,
    scripts: Boolean(form.name.trim() && formGroups.length > 0 && formGroups.every(group => group.script_id) && !scenarioGroupNameError),
    run: Boolean(sourceStepComplete && (!isGoalDriven || formGroups.every((_, index) => goalDrivenConfig.groups[goalDrivenGroupKey(index)]?.art)) && (form.termination_mode === 'iterations' || isValidDurationInput(form.duration)) && !blockingStageTimelineMessage && !steppedRampBlockingMessage && !closedVUserBlockingMessage && !goalDrivenBlockingMessage && !slaEditorError && !jointEvidenceBlockingMessage),
    // Broken data never blocks Next; it blocks only "Save and configure run".
    // The tick follows the same result as the rail's Test data row.
    data: !scenarioLabelView.rows.some(row => row.state === 'error') && !scenarioLabelView.unattachedIssues.some(issue => issue.severity === 'error'),
    review: Boolean(
      requiredDraftReady
      && !sourcePending
      && loadModelValidation
      && loadModelValidation.status !== 'blocked'
      && !loadModelValidationError
      && !blockingStageTimelineMessage
      && !steppedRampBlockingMessage
      && !closedVUserBlockingMessage
      && !goalDrivenBlockingMessage
      && !slaEditorError
      && !jointEvidenceBlockingMessage
      && !observerEnvelopeError
      && !aggregateEnvelopeError
      && !assignmentValidationError,
    ),
  }
  // A new scenario's VUsers and duration start from builder defaults. Until the
  // author has chosen a model (shape, template, goal or cloned scenario) or
  // reached Run settings, Save keeps a project draft rather than creating a
  // launchable scenario with load the author never set.
  const newScenarioLoadUnconfigured = !editingId && !sourceStepComplete && maxVisitedWizardIndex < RUN_SETTINGS_STEP_INDEX
  // What still keeps the builder's work from being a scenario ('' once it can
  // be one); until then Save keeps it as a draft in the project.
  const scenarioIncompleteReason = newScenarioLoadUnconfigured ? 'choose a load model in Model & shape.'
    : !form.name.trim() ? 'name the scenario.'
      : form.groups.some(group => !group.script_id) ? 'choose a script for every group.'
        : blockedScriptGroups.length ? 'replace or fix the scripts that are not ready.'
          : !(form.termination_mode === 'iterations' || isValidDurationInput(form.duration)) ? 'set a valid duration.'
            : sourcePending ? 'apply the workload source.'
              : goalSizingIncomplete ? 'size every goal-driven group.'
                : blockingStageTimelineMessage || steppedRampBlockingMessage || closedVUserBlockingMessage || goalDrivenBlockingMessage
                  || observerEnvelopeError || aggregateEnvelopeError || assignmentValidationError || (scenarioGroupNameError ? 'give each group its own name.' : '')
  const draftSaveHelp = scenarioIncompleteReason
    ? editingId
      ? `Not complete yet: Save as new draft keeps it as a draft in this project, which can’t be launched. The saved scenario keeps its previous version until these changes are finished. Next needed: ${scenarioIncompleteReason}`
      : `Not complete yet: Save keeps it as a draft in this project, which can’t be launched. Next needed: ${scenarioIncompleteReason}`
    : ''
  type ReviewBlockerTarget =
    | { kind: 'scripts' }
    | { kind: 'step'; step: ScenarioWizardStep }
    | { kind: 'run'; tab: RunSettingsTab; section?: ScenarioSettingsSection }
    | { kind: 'script'; scriptId: string; dataSource?: string }

  const jumpToReviewBlocker = (target: ReviewBlockerTarget) => {
    if (target.kind === 'scripts') {
      openScriptComposition()
      return
    }
    if (target.kind === 'script') {
      startScriptDetour({ scriptId: target.scriptId, ...(target.dataSource ? { dataSource: target.dataSource } : {}) })
      return
    }
    if (target.kind === 'run') {
      openRunSettingsTarget(target.tab, target.section)
      return
    }
    setWizardStepAndRoute(target.step)
  }

  const reviewLaunchBlockers = useMemo(() => {
    const items: Array<{ message: string; fixLabel: string; target: ReviewBlockerTarget }> = []
    const push = (message: string, fixLabel: string, target: ReviewBlockerTarget) => {
      if (!message || items.some(item => item.message === message)) return
      items.push({ message, fixLabel, target })
    }
    if (!form.name.trim()) push('Enter a Scenario name.', 'Fix', { kind: 'step', step: 'review' })
    if (formGroups.length === 0 || formGroups.some(group => !group.script_id)) push('Choose a script for every group.', 'Fix in Start', { kind: 'scripts' })
    if (scenarioGroupNameError) push(scenarioGroupNameError, 'Fix in Start', { kind: 'scripts' })
    if (!(form.termination_mode === 'iterations' || isValidDurationInput(form.duration))) push('Set a valid scenario duration.', 'Fix timing', { kind: 'run', tab: 'scenario', section: 'phases' })
    if (goalSizingIncomplete) push('Set positive ART targets for every Goal-Driven group.', 'Fix ART', { kind: 'run', tab: 'scenario', section: 'composition' })
    if (sourcePending) push(sourcePendingMessage, 'Fix model', { kind: 'step', step: 'source' })
    if (loadModelValidationLoading) push('Wait for load model validation to finish.', 'Review', { kind: 'step', step: 'review' })
    else if (loadModelValidationError) push(loadModelValidationError, 'Fix', { kind: 'step', step: 'review' })
    else if (loadModelValidation?.status === 'blocked') push('Resolve blocked items in Load model validation.', 'Fix', { kind: 'step', step: 'review' })
    if (blockedScriptGroups.length > 0) push('Review and fix scripts that are not ready.', 'Fix in Start', { kind: 'scripts' })
    // Broken data blocks launching (never saving): a link whose data pool or
    // table is gone, conflicting live table declarations, error findings.
    // The check fails open: while it loads, or when it failed, nothing blocks
    // here (run creation refuses a broken link on the server anyway).
    for (const row of scenarioDataView.rows) {
      if (row.state !== 'error') continue
      const firstError = row.issues.find(issue => issue.severity === 'error')
      // The script of the group the finding names, else the first user.
      const use = (firstError?.group && row.usedBy.find(item => item.groupName.toLowerCase() === firstError.group!.toLowerCase())) || row.usedBy[0]
      const message = firstError?.message
        || (row.kind === 'project_live_table'
          ? `${use?.scriptName || 'A script'} links "${row.aliases[0] || row.name}" to a project live table that is not chosen.`
          : row.key.startsWith('pool-missing:')
            ? `${use?.scriptName || 'A script'} links "${row.aliases[0] || row.name}" to a data pool, but none is chosen.`
            : `${use?.scriptName || 'A script'} links "${row.aliases[0] || row.name}" to a data pool that is not available in this project.`)
      if (canManageScripts && use) push(message, 'Fix in script editor', { kind: 'script', scriptId: use.scriptId, dataSource: use.alias })
      else push(message, 'Review data', { kind: 'step', step: 'data' })
    }
    for (const issue of scenarioDataView.unattachedIssues) {
      if (issue.severity !== 'error') continue
      // Scenario-layer findings come from the scenario's parameter overrides,
      // even those that name no parameter (approval, protected parameters).
      if (issue.parameter || issue.layer === 'scenario') push(issue.message, 'Fix parameters', { kind: 'run', tab: 'parameters' })
      else push(issue.message, 'Review data', { kind: 'step', step: 'data' })
    }
    if (blockingStageTimelineMessage) push(blockingStageTimelineMessage, 'Fix stages', { kind: 'run', tab: 'scenario', section: 'stages' })
    if (steppedRampBlockingMessage) push(steppedRampBlockingMessage, 'Fix ramp', { kind: 'run', tab: 'scenario', section: steppedRampErrorSection(steppedRampBlockingMessage) })
    if (closedVUserBlockingMessage) push(closedVUserBlockingMessage, 'Fix timing', { kind: 'run', tab: 'scenario', section: closedVUserErrorSection(closedVUserBlockingMessage) })
    if (goalDrivenBlockingMessage) push(goalDrivenBlockingMessage, 'Fix goal', { kind: 'run', tab: 'scenario', section: goalDrivenBlockingMessage.includes('Minimum') || goalDrivenBlockingMessage.includes('Maximum') ? 'advanced' : 'composition' })
    if (monitorEditorError) push(monitorEditorError, 'Fix metric SLAs', { kind: 'run', tab: 'scenario', section: 'advanced' })
    if (slaEditorError) push(slaEditorError, 'Fix SLAs', { kind: 'run', tab: 'scenario', section: 'advanced' })
    if (jointEvidenceBlockingMessage) push(jointEvidenceBlockingMessage, 'Fix evidence', { kind: 'run', tab: 'scenario', section: 'advanced' })
    if (observerEnvelopeError) {
      push(
        observerEnvelopeError,
        isObserverScriptError(observerEnvelopeError) ? 'Fix in Start' : 'Fix VUsers',
        isObserverScriptError(observerEnvelopeError)
          ? { kind: 'scripts' }
          : { kind: 'run', tab: 'scenario', section: 'composition' },
      )
    }
    if (aggregateEnvelopeError) push(aggregateEnvelopeError, 'Fix VUsers', { kind: 'run', tab: 'scenario', section: 'composition' })
    if (assignmentValidationError) push(assignmentValidationError, 'Fix placement', { kind: 'run', tab: 'infrastructure' })
    return items
  }, [
    aggregateEnvelopeError,
    assignmentValidationError,
    blockedScriptGroups.length,
    canManageScripts,
    scenarioDataView.rows,
    scenarioDataView.unattachedIssues,
    blockingStageTimelineMessage,
    closedVUserBlockingMessage,
    form.duration,
    form.name,
    form.termination_mode,
    formGroups,
    goalDrivenBlockingMessage,
    goalSizingIncomplete,
    jointEvidenceBlockingMessage,
    loadModelValidation,
    loadModelValidationError,
    loadModelValidationLoading,
    monitorEditorError,
    observerEnvelopeError,
    scenarioGroupNameError,
    slaEditorError,
    sourcePending,
    sourcePendingMessage,
    steppedRampBlockingMessage,
  ])
  const configuredRailItems = useMemo<ConfiguredScenarioItem[]>(() => {
    const activeReleaseName = applicationContext?.releases.find(release => release.id === effectiveScenarioReleaseId)?.name
    const assignedScripts = formGroups.filter(group => group.script_id).length
    const observerNeedsBrowserScript = isObserverScriptError(observerEnvelopeError)
    const hasScriptsIssue = assignedScripts === 0 || assignedScripts < formGroups.length || Boolean(scenarioGroupNameError) || blockedScriptGroups.length > 0 || observerNeedsBrowserScript
    const hasRunIssue = goalSizingIncomplete
      || !(form.termination_mode === 'iterations' || isValidDurationInput(form.duration))
      || Boolean(blockingStageTimelineMessage || steppedRampBlockingMessage || closedVUserBlockingMessage || goalDrivenBlockingMessage || slaEditorError || jointEvidenceBlockingMessage || (observerEnvelopeError && !observerNeedsBrowserScript) || aggregateEnvelopeError || assignmentValidationError)
    const monitorRuleCount = form.goal_config?.monitor_rules?.length || 0
    const metricSlaSummary = scenarioMetricSlaSummary(form.goal_config?.metric_slas, monitorRuleCount)
    const parameterOverrideTotal = overrideCount(scenarioParameterOverrides)
    const groupPlacementOverrides = formGroups.filter(group => !isGroupPlacementInherited(group.assignment)).length
    const slaGroupOverrides = formGroups.filter(group => group.transactionResponseTimeSlaMs !== undefined).length
    const placementModeLabel = rootAssignment.mode && rootAssignment.mode !== 'auto'
      ? rootAssignment.mode.replace(/_/g, ' ')
      : 'automatic'
    const placementParts = [`Scenario: ${placementModeLabel}`]
    if (rootAssignment.recovery_spare_vusers) placementParts.push(`${rootAssignment.recovery_spare_vusers} spare VUsers`)
    if (groupPlacementOverrides > 0) placementParts.push(`${groupPlacementOverrides} group override${groupPlacementOverrides === 1 ? '' : 's'}`)
    const slaParts: string[] = []
    if (slaDefaultMs !== undefined) slaParts.push(`Default ${slaDefaultMs / 1000}s`)
    if (slaGroupOverrides > 0) slaParts.push(`${slaGroupOverrides} group override${slaGroupOverrides === 1 ? '' : 's'}`)
    return [
      {
        id: 'name-scripts',
        label: 'Scripts & groups',
        value: `${form.name.trim() || 'Unnamed'} · ${assignedScripts}/${formGroups.length} group${formGroups.length === 1 ? '' : 's'}${activeReleaseName ? ` · ${activeReleaseName}` : ''}`,
        status: !form.name.trim() || hasScriptsIssue ? 'attention' : 'configured',
        step: 'scripts',
        jumpLabel: 'Edit in Start',
      },
      {
        id: 'source',
        label: 'Model & shape',
        value: sourcePending ? 'Pending replacement source' : shapeLabel,
        status: sourcePending || !sourceStepComplete ? 'attention' : 'configured',
        step: 'source',
        jumpLabel: 'Edit model',
      },
      {
        id: 'run',
        label: 'Run timing & protection',
        value: `${form.termination_mode === 'iterations' ? 'Until iterations finish' : form.duration || 'No duration'}${form.goal_config?.early_stop?.enabled ? ' · Early stop enabled' : ''}`,
        status: hasRunIssue ? 'attention' : sourceStepComplete ? 'configured' : 'default',
        step: 'run',
        runSection: blockingStageTimelineMessage
          ? 'stages'
          : steppedRampBlockingMessage
            ? steppedRampErrorSection(steppedRampBlockingMessage)
            : closedVUserBlockingMessage
              ? closedVUserErrorSection(closedVUserBlockingMessage)
              : goalDrivenBlockingMessage
                ? (goalDrivenBlockingMessage.includes('Minimum') || goalDrivenBlockingMessage.includes('Maximum') ? 'advanced' : 'composition')
                : (slaEditorError || jointEvidenceBlockingMessage)
                  ? 'advanced'
                  : (goalSizingIncomplete || (observerEnvelopeError && !observerNeedsBrowserScript) || aggregateEnvelopeError)
                    ? 'composition'
                    : assignmentValidationError
                      ? 'infrastructure'
                      : 'phases',
        jumpLabel: 'Tune run',
      },
      {
        id: 'runtime',
        label: 'Runtime overrides',
        value: (() => {
          const hasScenarioOverrides = Boolean(runtimeOverrideRowFromDraft(runtimeSettingsFromForm(form)))
          const hasGroupOverrides = formGroups.some(group => Boolean(runtimeOverrideRowFromDraft(group.runtimeSettings)))
          if (hasScenarioOverrides && hasGroupOverrides) return 'Scenario & group overrides applied'
          if (hasScenarioOverrides) return 'Scenario overrides applied'
          if (hasGroupOverrides) return 'Group overrides applied'
          return 'Inheriting script defaults'
        })(),
        status: (Boolean(runtimeOverrideRowFromDraft(runtimeSettingsFromForm(form))) || formGroups.some(group => Boolean(runtimeOverrideRowFromDraft(group.runtimeSettings)))) ? 'configured' : 'default',
        step: 'run',
        runSection: 'runtime',
        jumpLabel: 'Edit runtime',
      },
      {
        id: 'parameters',
        label: 'Parameter overrides',
        value: parameterOverrideTotal > 0 ? `${parameterOverrideTotal} override${parameterOverrideTotal === 1 ? '' : 's'}` : 'None',
        // Saved override warnings and parameter errors from the data check need attention.
        status: savedInputWarnings.length > 0 || scenarioIssues.some(issue => Boolean(issue.parameter) && issue.severity === 'error')
          ? 'attention'
          : parameterOverrideTotal > 0 ? 'configured' : 'default',
        step: 'run',
        runSection: 'parameters',
        jumpLabel: 'Edit overrides',
      },
      {
        id: 'placement',
        label: 'Generator placement',
        value: placementParts.join(' · '),
        status: assignmentValidationError
          ? 'attention'
          : (rootAssignment.mode && rootAssignment.mode !== 'auto') || Boolean(rootAssignment.recovery_spare_vusers) || groupPlacementOverrides > 0 || rootAssignment.tolerate_generator_loss || rootAssignment.failover_policy === 'continue'
            ? 'configured'
            : 'default',
        step: 'run',
        runSection: 'infrastructure',
        jumpLabel: 'Edit placement',
      },
      {
        id: 'slas',
        label: 'Transaction SLAs',
        value: slaParts.length > 0 ? slaParts.join(' · ') : 'No response-time SLA configured',
        status: slaEditorError ? 'attention' : slaParts.length > 0 ? 'configured' : 'default',
        step: 'run',
        runSection: 'advanced',
        jumpLabel: 'Edit SLAs',
      },
      {
        id: 'metric-slas',
        label: 'Metric SLAs',
        value: metricSlaSummary || 'No metric SLAs of its own',
        status: monitorEditorError ? 'attention' : metricSlaSummary ? 'configured' : 'default',
        step: 'run',
        runSection: 'advanced',
        jumpLabel: 'Edit metric SLAs',
      },
      {
        id: 'monitoring',
        label: 'Monitoring',
        value: 'Monitor bindings',
        status: 'default',
        step: 'run',
        runSection: 'monitoring',
        jumpLabel: 'Edit monitoring',
      },
      {
        id: 'data',
        label: 'Test data',
        value: scenarioDataLabel,
        status: scenarioLabelView.rows.some(row => row.state === 'error') || scenarioLabelView.unattachedIssues.some(issue => issue.severity === 'error')
          ? 'attention'
          : scenarioLabelView.rows.length > 0
            ? 'configured'
            : 'default',
        step: 'data',
        jumpLabel: 'Review data',
      },
      {
        id: 'validation',
        label: 'Load model check',
        value: validationLabel,
        status: loadModelValidationError || loadModelValidation?.status === 'blocked' ? 'attention' : loadModelValidation ? 'configured' : 'default',
        step: 'review',
        jumpLabel: 'Go to Review',
      },
    ]
  }, [
    aggregateEnvelopeError,
    applicationContext?.releases,
    assignmentValidationError,
    blockedScriptGroups.length,
    blockingStageTimelineMessage,
    closedVUserBlockingMessage,
    effectiveScenarioReleaseId,
    form,
    formGroups,
    goalDrivenBlockingMessage,
    goalSizingIncomplete,
    jointEvidenceBlockingMessage,
    loadModelValidation,
    loadModelValidationError,
    monitorEditorError,
    observerEnvelopeError,
    rootAssignment.failover_policy,
    rootAssignment.mode,
    rootAssignment.recovery_spare_vusers,
    rootAssignment.tolerate_generator_loss,
    savedInputWarnings.length,
    scenarioDataLabel,
    scenarioLabelView.rows,
    scenarioLabelView.unattachedIssues,
    scenarioGroupNameError,
    scenarioIssues,
    scenarioParameterOverrides,
    shapeLabel,
    slaDefaultMs,
    slaEditorError,
    sourcePending,
    sourceStepComplete,
    steppedRampBlockingMessage,
    validationLabel,
  ])
  const currentRunHelpSection: ScenarioRunHelpSection = runSettingsTab !== 'scenario'
    ? runSettingsTab
      : scenarioSettingsSection === 'advanced'
        ? 'advanced'
        : scenarioSettingsSection === 'phases'
          ? 'phases'
          : scenarioSettingsSection === 'stages'
            ? 'stages'
            : 'composition'
  useEffect(() => {
    setSelectedScenarioField(null)
  }, [runtimeScope, scenarioSettingsSection, scenarioStartPath, showForm, runSettingsTab, wizardStep])
  useEffect(() => {
    if (!showForm || hasExplicitRailTabRef.current) return
    setRightRailTab(defaultScenarioRightRailTab(wizardStep, currentRunHelpSection, showModelPreview))
  }, [currentRunHelpSection, showForm, showModelPreview, wizardStep])

  const describeScenarioFieldValue = (target: SelectedSettingTarget): ScenarioFieldValueInfo | null => {
    const parsed = parseSelectedScenarioField(target)
    if (!parsed) return null

    if (parsed.kind === 'runtime-config') {
      const meta = runtimeConfigField(`config.${parsed.path}`)
      if (!meta) {
        const fallback = RUNTIME_UNCATALOGED_FIELD_HELP[parsed.path]
        if (!fallback) return null
        const scenarioDefaultsDraft = runtimeSettingsFromForm(form)
        const scenarioRow = runtimeOverrideRowFromDraft(scenarioDefaultsDraft)
        const scenarioFields = scenarioRow ? resolveRuntimeOverrideFields(scenarioRow) : []
        const hasPath = (fields: string[]) => {
          if (parsed.path === 'env') return fields.some(field => field === 'env' || field.startsWith('env.'))
          if (parsed.path === 'soap.ws_security.timestamp') {
            return fields.some(field =>
              field === 'soap' ||
              field === 'soap.ws_security' ||
              field === 'soap.ws_security.timestamp' ||
              field === 'soap.ws_security.timestamp.ttl_seconds',
            )
          }
          return fields.includes(parsed.path)
        }
        const scenarioOverrides = hasPath(scenarioFields)

        const summarizeUnresolved = (
          layers: Array<RuntimeSettingsOverride | undefined>,
          scriptBase: ScriptConfig | undefined,
          overriddenByAnyLayer: boolean,
        ): { currentValueText: string; activeOptionValue?: string } => {
          if (parsed.path === 'soap.ws_security.timestamp') {
            const effSoap = effectiveRuntimeSection<{ ws_security?: { timestamp?: unknown } }>(
              'soap',
              layers,
              scriptBase?.soap as { ws_security?: { timestamp?: unknown } } | undefined,
            )
            const sent = effSoap?.ws_security?.timestamp !== undefined
            if (!overriddenByAnyLayer) {
              return {
                currentValueText: sent ? 'Inherited (Sent)' : (fallback.defaultValue ?? 'Inherit'),
                activeOptionValue: '',
              }
            }
            return {
              currentValueText: sent ? 'Sent' : 'Not sent',
              activeOptionValue: sent ? 'true' : 'false',
            }
          }
          if (parsed.path === 'env') {
            const effEnv = effectiveRuntimeSection<Record<string, string>>('env', layers)
            const count = Object.keys(effEnv ?? {}).length
            if (overriddenByAnyLayer || count > 0) {
              return { currentValueText: `${count} key${count === 1 ? '' : 's'}` }
            }
            return { currentValueText: fallback.defaultValue ?? 'Inherited' }
          }
          if (parsed.path === 'redaction_rules') {
            const effRules = effectiveRuntimeSection<unknown[]>('redaction_rules', layers)
            const count = Array.isArray(effRules) ? effRules.length : 0
            if (overriddenByAnyLayer || count > 0) {
              return { currentValueText: `${count} rule${count === 1 ? '' : 's'}` }
            }
            return { currentValueText: fallback.defaultValue ?? 'Inherited' }
          }
          return { currentValueText: overriddenByAnyLayer ? 'Configured' : (fallback.defaultValue ?? 'Inherited') }
        }

        if (runtimeScope === 'defaults') {
          const summary = summarizeUnresolved([scenarioRow], undefined, scenarioOverrides)
          return {
            currentValueText: summary.currentValueText,
            defaultValueText: fallback.defaultValue,
            statusBadge: scenarioOverrides ? 'Override' : 'Inherited',
            scopeLabelOverride: 'Scenario runtime defaults',
            activeOptionValue: summary.activeOptionValue,
          }
        }
        const activeGroup = formGroups[runtimeGroupIndex]
        const groupScript = findScriptById(scriptsById, activeGroup?.script_id)
        const groupRow = runtimeOverrideRowFromDraft(activeGroup?.runtimeSettings)
        const groupFields = groupRow ? resolveRuntimeOverrideFields(groupRow) : []
        const groupOverrides = hasPath(groupFields)
        const summary = summarizeUnresolved(
          [groupRow, scenarioRow],
          groupScript?.script?.config,
          groupOverrides || scenarioOverrides,
        )
        const groupLabel = activeGroup?.name?.trim() || `Group ${runtimeGroupIndex + 1}`
        return {
          currentValueText: summary.currentValueText,
          defaultValueText: fallback.defaultValue,
          statusBadge: groupOverrides ? 'Override' : scenarioOverrides ? 'Configured' : 'Inherited',
          scopeLabelOverride: `Group override · ${groupLabel}`,
          activeOptionValue: summary.activeOptionValue,
        }
      }
      const defaultRaw = runtimeFieldEffectiveDefault(parsed.path)
      const defaultValueText = isWholeValueSensitiveCatalogField(meta)
        ? 'None (sensitive)'
        : formatScenarioHelpRuntimeValue(defaultRaw, meta.unit, 'Protocol / automatic default')
      const scenarioDefaultsDraft = runtimeSettingsFromForm(form)
      const scenarioRow = runtimeOverrideRowFromDraft(scenarioDefaultsDraft)
      const sensitive = isWholeValueSensitiveCatalogField(meta)
      const optionSelection = (activeRaw: unknown) => {
        if (sensitive || !meta.options?.length) return {}
        if (meta.type === 'string_list' || Array.isArray(activeRaw)) {
          return { activeOptionValues: Array.isArray(activeRaw) ? activeRaw.map(String) : [] }
        }
        return { activeOptionValue: String(activeRaw ?? '') }
      }

      if (runtimeScope === 'defaults') {
        const resolved = effectiveRuntimeValue(parsed.path, { scenario: scenarioRow, engine: engineDefaults })
        const scenarioOverridesPath = resolved.provenance === 'scenario_default'
        const hasValue = resolved.value !== undefined && resolved.value !== null && resolved.value !== ''
        const rawDisplay = sensitive ? resolved.value : catalogFieldDisplayValue(meta, resolved.value)
        const currentValueText = sensitive
          ? (scenarioOverridesPath ? (hasValue ? 'Configured (masked)' : 'Unset') : 'Not set (inherits script / engine default)')
          : scenarioOverridesPath
            ? formatScenarioHelpRuntimeValue(rawDisplay, meta.unit, 'Unset')
            : `Inherited (${defaultValueText})`
        const activeRaw = scenarioOverridesPath ? resolved.value : defaultRaw
        return {
          currentValueText,
          defaultValueText,
          statusBadge: scenarioOverridesPath ? 'Override' : 'Inherited',
          scopeLabelOverride: 'Scenario runtime defaults',
          ...optionSelection(activeRaw),
        }
      }

      const activeGroup = formGroups[runtimeGroupIndex]
      const groupScript = findScriptById(scriptsById, activeGroup?.script_id)
      const groupRow = runtimeOverrideRowFromDraft(activeGroup?.runtimeSettings)
      const resolved = effectiveRuntimeValue(parsed.path, {
        group: groupRow,
        scenario: scenarioRow,
        script: groupScript?.script?.config,
        engine: engineDefaults,
      })
      const groupOverridesPath = resolved.provenance === 'group_override'
      const scenarioOverridesPath = resolved.provenance === 'scenario_default'
      const overriddenByLayer = groupOverridesPath || scenarioOverridesPath
      const hasEffective = resolved.value !== undefined && resolved.value !== null && resolved.value !== ''
      const maskedEffective = sensitive ? resolved.value : catalogFieldDisplayValue(meta, resolved.value)
      const currentValueText = sensitive
        ? (hasEffective ? 'Configured (masked)' : overriddenByLayer ? 'Unset' : 'Not set')
        : overriddenByLayer
          ? formatScenarioHelpRuntimeValue(maskedEffective, meta.unit, 'Unset')
          : resolved.provenance === 'script' && hasEffective
            ? formatScenarioHelpRuntimeValue(maskedEffective, meta.unit, 'Unset')
            : `Inherited (${defaultValueText})`
      const activeRaw = overriddenByLayer
        ? resolved.value
        : resolved.provenance === 'script' && hasEffective
          ? resolved.value
          : defaultRaw
      const groupLabel = activeGroup?.name?.trim() || `Group ${runtimeGroupIndex + 1}`
      return {
        currentValueText,
        defaultValueText,
        statusBadge: groupOverridesPath ? 'Override' : scenarioOverridesPath ? 'Configured' : 'Inherited',
        scopeLabelOverride: `Group override · ${groupLabel}`,
        ...optionSelection(activeRaw),
      }
    }

    const rowIdx = parsed.rowIndex ?? 0
    const rowGroup = formGroups[rowIdx]
    const activeReleaseName = applicationContext?.releases.find(release => release.id === effectiveScenarioReleaseId)?.name
    switch (parsed.key) {
      case 'scenario.name':
      case 'review.scenario_name':
        return { currentValueText: form.name.trim() || 'Not set', statusBadge: form.name.trim() ? 'Configured' : 'Needs attention' }
      case 'scenario.release':
      case 'review.release':
        return { currentValueText: activeReleaseName || 'No release', statusBadge: activeReleaseName ? 'Configured' : 'Default' }
      case 'scenario.start_path':
        return {
          currentValueText: scenarioStartPath === 'copy' ? 'Copy existing scenario' : 'New scenario',
          activeOptionValue: scenarioStartPath,
          statusBadge: 'Configured',
        }
      case 'group.name':
        return { currentValueText: rowGroup?.name?.trim() || `Group ${rowIdx + 1}`, statusBadge: rowGroup?.name?.trim() ? 'Configured' : 'Default' }
      case 'group.script': {
        const script = findScriptById(scriptsById, rowGroup?.script_id)
        return { currentValueText: script?.name || 'Not selected', statusBadge: script ? 'Configured' : 'Needs attention' }
      }
      case 'group.vusers': {
        const vusers = isGuidedClosedVUser && activeStageGroup.role !== 'observer' ? activeClosedVUserDefinition.peak_vusers : activeStageGroup.vusers
        return { currentValueText: activeStageGroup.deviceCount ? deviceCountText(activeStageGroup.deviceCount) : `${vusers} VUsers`, statusBadge: 'Configured' }
      }
      case 'group.role': {
        const role = rowGroup?.role || 'load'
        return { currentValueText: role === 'observer' ? 'Observer canary' : 'Load', activeOptionValue: role, statusBadge: role === 'observer' ? 'Configured' : 'Default' }
      }
      case 'group.initialization': {
        const init = rowGroup?.initialization || 'at_runtime'
        return {
          currentValueText: init === 'at_once' ? 'Init/teardown once per group' : 'Init/teardown per VUser',
          activeOptionValue: init,
          statusBadge: init === 'at_once' ? 'Configured' : 'Default',
        }
      }
      case 'model.family':
        return {
          currentValueText: activeModelFamily?.label || 'Not selected',
          activeOptionValue: activeModelFamily?.id,
          statusBadge: activeModelFamily ? 'Configured' : 'Default',
        }
      case 'model.preset':
        return { currentValueText: selectedShape?.support.name || 'Not selected', statusBadge: selectedShape ? 'Configured' : 'Needs attention' }
      case 'run.runtime_scope':
        return {
          currentValueText: runtimeScope === 'defaults' ? 'Scenario defaults' : (formGroups[runtimeGroupIndex]?.name || `Group ${runtimeGroupIndex + 1}`),
          activeOptionValue: runtimeScope === 'defaults' ? 'defaults' : 'group',
          statusBadge: runtimeScope === 'defaults' ? 'Default' : 'Configured',
        }
      case 'run.duration':
        return {
          currentValueText: form.termination_mode === 'iterations' ? 'Until iterations finish' : (form.duration || 'Not set'),
          statusBadge: form.termination_mode === 'iterations' || isValidDurationInput(form.duration) ? 'Configured' : 'Needs attention',
        }
      case 'run.start_delay':
        return { currentValueText: form.start_delay || 'None (0s)', statusBadge: form.start_delay ? 'Configured' : 'Default' }
      case 'run.start_offset':
        return { currentValueText: activeStageGroup.start_offset || '0s', statusBadge: activeStageGroup.start_offset ? 'Configured' : 'Default' }
      case 'run.ramp_up': {
        const val = isGuidedClosedVUser ? activeClosedVUserDefinition.ramp_up : (activeStageGroup.ramp_up || '0s')
        return { currentValueText: val, statusBadge: val && val !== '0s' ? 'Configured' : 'Default' }
      }
      case 'run.sustain':
        return { currentValueText: activeClosedVUserDefinition.sustain || 'Not set', statusBadge: 'Configured' }
      case 'run.ramp_down': {
        const val = isGuidedClosedVUser
          ? (activeClosedVUserDefinition.ramp_down_enabled ? activeClosedVUserDefinition.ramp_down : 'Off')
          : (activeStageGroup.ramp_down || '0s')
        return { currentValueText: val, statusBadge: val && val !== '0s' && val !== 'Off' ? 'Configured' : 'Default' }
      }
      case 'run.ramp_down_enabled':
        return { currentValueText: activeClosedVUserDefinition.ramp_down_enabled ? 'Enabled' : 'Disabled', statusBadge: activeClosedVUserDefinition.ramp_down_enabled ? 'Configured' : 'Default' }
      case 'run.profile_scope': {
        const scope = isSteppedRamp ? steppedRampConfig.scope : closedVUserConfig.scope
        return { currentValueText: scope === 'group' ? 'Configure each group' : 'Each group (same profile)', activeOptionValue: scope, statusBadge: scope === 'group' ? 'Configured' : 'Default' }
      }
      case 'run.stepped_start_vusers':
        return { currentValueText: `${activeSteppedRampDefinition.start_vusers} VUsers`, statusBadge: 'Configured' }
      case 'run.stepped_end_vusers':
        return { currentValueText: `${activeSteppedRampDefinition.end_vusers} VUsers`, statusBadge: 'Configured' }
      case 'run.stepped_increment_by':
        return {
          currentValueText: activeSteppedRampDefinition.increment_by === 'vusers_per_step' ? 'VUsers per step' : 'Number of steps',
          activeOptionValue: activeSteppedRampDefinition.increment_by,
          statusBadge: 'Configured',
        }
      case 'run.stepped_count_or_size':
        return {
          currentValueText: activeSteppedRampDefinition.increment_by === 'vusers_per_step'
            ? `${activeSteppedRampDefinition.vusers_per_step || 1} VUsers / step`
            : `${activeSteppedRampDefinition.step_count || 1} steps`,
          statusBadge: 'Configured',
        }
      case 'run.goal_target_tps':
        return { currentValueText: `${activeGoalDrivenDefinition.target_tps} TPS (total ${form.goal_config?.target_average_tps || 0} TPS)`, statusBadge: 'Configured' }
      case 'run.goal_art':
        return {
          currentValueText: activeGoalDrivenDefinition.art ? `${activeGoalDrivenDefinition.art.art_ms} ms` : 'Not set',
          statusBadge: activeGoalDrivenDefinition.art ? 'Configured' : 'Needs attention',
        }
      case 'run.goal_guardrails':
      case 'run.goal_ceilings':
        return {
          currentValueText: `${form.goal_config?.min_vusers ?? totalGoalDrivenEstimatedVUsers}–${form.goal_config?.max_vusers ?? Math.max(2, totalGoalDrivenEstimatedVUsers * 2)} VUsers`,
          statusBadge: 'Configured',
        }
      case 'run.early_stop':
        return {
          currentValueText: form.goal_config?.early_stop?.enabled
            ? `Enabled (${form.goal_config.early_stop.error_rate_pct ?? 5}% over ${form.goal_config.early_stop.breach_window || '1m'})`
            : 'Disabled',
          statusBadge: form.goal_config?.early_stop?.enabled ? 'Configured' : 'Default',
        }
      case 'run.script_shakeout':
        return { currentValueText: form.script_shakeout ? 'Enabled' : 'Disabled', statusBadge: form.script_shakeout ? 'Configured' : 'Default' }
      case 'run.resource_baseline':
        return { currentValueText: form.resource_baseline ? 'Enabled' : 'Disabled', statusBadge: form.resource_baseline ? 'Configured' : 'Default' }
      case 'run.transaction_sla_default':
        return { currentValueText: slaDefaultMs ? `${slaDefaultMs / 1000}s` : 'Not set', statusBadge: slaEditorError ? 'Needs attention' : slaDefaultMs ? 'Configured' : 'Default' }
      case 'run.transaction_sla_group': {
        const overrideMs = rowGroup?.transactionResponseTimeSlaMs
        return { currentValueText: overrideMs !== undefined ? `${overrideMs / 1000}s (override)` : 'Inherits default', statusBadge: overrideMs !== undefined ? 'Override' : 'Inherited' }
      }
      case 'run.joint_evidence':
        return {
          currentValueText: form.joint_evidence ? `${form.joint_evidence.population} · ${(form.joint_evidence.dimensions || []).length} dimensions` : 'Off',
          statusBadge: jointEvidenceBlockingMessage ? 'Needs attention' : form.joint_evidence ? 'Configured' : 'Default',
        }
      case 'placement.sharing_mode':
        return { currentValueText: rootAssignment.sharing_mode === 'dedicated' ? 'Dedicated generators' : 'Shared capacity', activeOptionValue: rootAssignment.sharing_mode || 'shared', statusBadge: rootAssignment.sharing_mode === 'dedicated' ? 'Configured' : 'Default' }
      case 'placement.mode': {
        const mode = rootAssignment.mode || 'auto'
        return { currentValueText: mode.replace(/_/g, ' '), activeOptionValue: mode, statusBadge: mode === 'auto' ? 'Default' : 'Configured' }
      }
      case 'placement.recovery_spare_vusers':
        return { currentValueText: `${rootAssignment.recovery_spare_vusers ?? 0} VUsers`, statusBadge: rootAssignment.recovery_spare_vusers ? 'Configured' : 'Default' }
      case 'placement.tolerate_generator_loss':
        return { currentValueText: rootAssignment.tolerate_generator_loss ? 'Enabled' : 'Disabled', statusBadge: rootAssignment.tolerate_generator_loss ? 'Configured' : 'Default' }
      case 'placement.failover_continuity':
        return { currentValueText: rootAssignment.failover_policy === 'continue' ? 'Enabled' : 'Disabled', statusBadge: rootAssignment.failover_policy === 'continue' ? 'Configured' : 'Default' }
      case 'run.metric_slas': {
        const summary = scenarioMetricSlaSummary(form.goal_config?.metric_slas, form.goal_config?.monitor_rules?.length || 0)
        return { currentValueText: summary || 'No metric SLAs of its own', statusBadge: monitorEditorError ? 'Needs attention' : summary ? 'Configured' : 'Default' }
      }
      case 'run.monitor_rules': {
        const rules = form.goal_config?.monitor_rules?.length || 0
        return { currentValueText: `${rules} provider-pinned ${rules === 1 ? 'SLA' : 'SLAs'}`, statusBadge: monitorEditorError ? 'Needs attention' : rules > 0 ? 'Configured' : 'Default' }
      }
      case 'review.validate_load_model':
        return { currentValueText: validationLabel, statusBadge: loadModelValidationError ? 'Needs attention' : loadModelValidation ? 'Configured' : 'Default' }
      default:
        return { currentValueText: 'Configured in builder', statusBadge: 'Configured' }
    }
  }
  // Someone's unfinished changes to the scenario being edited here (not the draft this builder continues).
  const pendingScenarioDraft = showForm && editingId && !projectDraftRef.current ? projectDrafts.find(draft => draft.scenario_id === editingId) : undefined
  // Only offer "Start over" for a new build (not an edit) once there's progress to discard.
  const builderHasProgress = !editingId && (
    hasScenarioBuilderProgress({ form, scenarioStartChoice, maxVisitedWizardIndex: authoredVisitedWizardIndex })
    || Boolean(effectiveScenarioReleaseId)
  )

  const renderScenarioRunsContent = (scenario: StoredScenario) => {
    const history = scenarioRunHistory.entries[scenario.id]
    const runs = history?.status === 'success' ? history.runs : []
    const loading = !history || history.status === 'loading'

  return (
      <div className="scenario-linked-runs-content">
        <div className="scenario-linked-runs-header">
          <div>
            <strong>Past scenario runs</strong>
            <span>{loading ? 'Loading runs…' : history?.status === 'error' ? 'Runs unavailable' : `${runs.length} linked run${runs.length === 1 ? '' : 's'}`}</span>
          </div>
          <span className="scenario-table-assignment-detail">{scenario.name}</span>
          {history?.status !== 'error' && (
            <button type="button" className="btn btn-sm btn-secondary" disabled={loading} onClick={(event) => { event.stopPropagation(); void loadScenarioRuns(scenario, true) }}>Refresh runs</button>
          )}
        </div>
        {history?.status === 'error' ? (
          <div role="alert">
            <p>Could not load scenario runs: {history.message}</p>
            <button type="button" className="btn btn-sm btn-secondary" onClick={(event) => { event.stopPropagation(); void loadScenarioRuns(scenario) }}>Retry loading runs</button>
          </div>
        ) : runs.length === 0 ? (
          <div className="cell-muted" role={loading ? 'status' : undefined}>{loading ? 'Loading runs…' : 'No runs for this scenario yet.'}</div>
        ) : (
          <div className="data-table" role="region" aria-label="Linked scenario runs" tabIndex={0}>
            <table data-table-pagination="on">
              <thead>
                <tr>
                  <SortHeader label="Run name" field="name" sort={{ field: innerSortField, direction: innerSortDirection }} onSort={handleInnerSort} />
                  <SortHeader label="Status" field="status" sort={{ field: innerSortField, direction: innerSortDirection }} onSort={handleInnerSort} />
                  <SortHeader label="Release ID" field="release_id" sort={{ field: innerSortField, direction: innerSortDirection }} onSort={handleInnerSort} />
                  <SortHeader label="Run by" field="run_by" sort={{ field: innerSortField, direction: innerSortDirection }} onSort={handleInnerSort} />
                  <SortHeader label="Started" field="start_time" sort={{ field: innerSortField, direction: innerSortDirection }} onSort={handleInnerSort} />
                  <SortHeader label="Configured duration" field="duration" sort={{ field: innerSortField, direction: innerSortDirection }} onSort={handleInnerSort} />
                  <th style={{ textAlign: 'right' }}>Actions</th>
                </tr>
              </thead>
              <tbody>
                {getSortedInnerRuns(runs).map(run => {
                  const runBy = resolveRunByAttribution(run)
                  return (
                  <tr key={run.id} className="clickable-row" onClick={(event) => { event.stopPropagation(); onSelectTest(run.id) }}>
                    <td className="cell-name">
                      <div>{run.name}</div>
                      <div className="script-table-meta">
                        <ReferenceKeyBadge value={run.ref_key} />
                      </div>
                    </td>
                    <td><StatusBadge status={run.status} stoppedByOperator={Boolean(run.stopped_by_subject)} /></td>
                    <td className="cell-mono">{run.release_id || '—'}</td>
                    <td>
                      <span className="workspace-cell-truncate" title={formatActorTooltip(runBy)}>
                        {formatTableActorId(runBy)}
                      </span>
                    </td>
                    <td className="cell-muted">{formatDateTime(run.start_time || run.created_at)}</td>
                    <td className="cell-muted">{run.duration}</td>
                    <td style={{ textAlign: 'right' }}>
                      <div className="scenario-linked-run-actions">
                      <button className="btn btn-sm btn-secondary" aria-label={`Open ${run.name}`} onClick={(event) => { event.stopPropagation(); onSelectTest(run.id) }}>Open</button>
                      {onOpenCommandCenter && (
                        <button className="btn btn-sm btn-ghost" aria-label={`Open ${run.name} in Command Center`} onClick={(event) => { event.stopPropagation(); onOpenCommandCenter(run.id) }}>Command Center</button>
                      )}
                      </div>
                    </td>
                  </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>
    )
  }

  const renderSourceScenarioRunsPanel = () => {
    if (scenarioSourceMode !== 'existing' || !selectedCloneScenario) return null
    // Copies show their source's runs beside the copy table; edits show their own runs on Model & shape.
    const copying = wizardStep === 'scripts' && scenarioStartPath === 'copy'
    const editing = wizardStep === 'source' && Boolean(editingId)
    if (!copying && !editing) return null
    return (
      <section className="scenario-source-runs-panel" aria-live="polite">
        {renderScenarioRunsContent(selectedCloneScenario)}
      </section>
    )
  }

  const renderShapeGuidance = () => {
    if (!selectedShape || !selectedShapePreset) return null
    const showMultiGroupHint = selectedShapePreset.suggestMultipleGroups && formGroups.length > 1
    return (
      <div className="scenario-shape-guidance" role="note">
        <div className="scenario-shape-guidance-header">
          <span className="scenario-shape-guidance-name">{selectedShape.support.name}</span>
          <span className="scenario-shape-guidance-category">{loadModelCategoryLabel(selectedShape.support.category)}</span>
        </div>
        <p className="scenario-shape-guidance-copy">{selectedShapePreset.guidance}</p>
        {showMultiGroupHint && (
          <p className="scenario-shape-guidance-copy secondary">This shape seeds {formGroups.length} groups — assign a script to each.</p>
        )}
        {selectedShape.support.notes && (
          <p className="scenario-shape-guidance-copy secondary">{selectedShape.support.notes}</p>
        )}
      </div>
    )
  }

  const renderPreRunAssurance = () => (
    <div className="scenario-subpanel" data-testid="pre-run-assurance">
      <div className="scenario-assignment-header">
        <div>
          <h4>Pre-run assurance</h4>
          <p>Run a one-pass canary/shakeout immediately before full load. Passing starts the run automatically; failures pause with evidence for continue/cancel.</p>
        </div>
      </div>
      <div className="scenario-option-grid">
        <label className={`scenario-option-card ${form.script_shakeout ? 'selected' : ''}`} data-scenario-field="run.script_shakeout">
          <input type="checkbox" checked={form.script_shakeout} onChange={event => setForm({ ...form, script_shakeout: event.target.checked })} />
          <div><strong>Script shakeout gate</strong><span>Execute init/actions once for each script group before full load.</span></div>
        </label>
        <label className={`scenario-option-card ${form.resource_baseline ? 'selected' : ''}`} data-scenario-field="run.resource_baseline">
          <input type="checkbox" checked={form.resource_baseline} onChange={event => setForm({ ...form, resource_baseline: event.target.checked })} />
          <div><strong>Resource baseline windows</strong><span>Capture 5m pre/post resource evidence around the run.</span></div>
        </label>
        {ERROR_HANDLING_ASSURANCE_CARDS.map(card => {
          const value = scenarioErrorHandlingSelectValue(form.runtime_settings, card.flag)
          const enabled = card.flag === 'continue_on_error' ? value !== 'false' : value === 'true'
          return (
            <label key={card.flag} className={`scenario-option-card tri-state ${enabled ? 'selected' : ''}`} data-scenario-field="run.assurance_flag">
              <div>
                <strong>{card.title}</strong>
                <span>{card.description}</span>
                <select
                  className="settings-input"
                  aria-label={card.title}
                  value={value}
                  onChange={event => setForm(withScenarioErrorHandlingFlag(form, card.flag, event.target.value === '' ? undefined : event.target.value === 'true'))}
                >
                  <option value="">{card.inheritLabel}</option>
                  <option value="true">Enabled</option>
                  <option value="false">Disabled</option>
                </select>
              </div>
            </label>
          )
        })}
      </div>
    </div>
  )

  // The telemetry acceptance policy every run of the scenario is judged by,
  // and the telemetry budget policy that sets its live budgets.
  const storedBudgetChoice = scenarioBaseline?.projection.scenario.telemetry_budget_policy_id
  const renderTelemetryPolicy = () => (
    <div data-scenario-field="run.telemetry_policy">
      <TelemetryPolicySelect
        projectId={activeProjectId}
        subject="scenario"
        refreshKey={telemetryPolicyRefresh}
        storedId={editingId && typeof scenarioBaseline?.projection.scenario.telemetry_acceptance_policy_id === 'string' ? scenarioBaseline.projection.scenario.telemetry_acceptance_policy_id : undefined}
        value={form.telemetry_acceptance_policy_id ?? ''}
        onChange={value => setForm(previous => ({ ...previous, telemetry_acceptance_policy_id: value || undefined }))}
      />
      <TelemetryPolicySelect
        kind="budget"
        projectId={activeProjectId}
        subject="scenario"
        refreshKey={telemetryBudgetPolicyRefresh}
        storedId={editingId && typeof storedBudgetChoice === 'string' ? storedBudgetChoice : undefined}
        value={form.telemetry_budget_policy_id ?? ''}
        onChange={value => setForm(previous => ({ ...previous, telemetry_budget_policy_id: value || undefined }))}
      />
    </div>
  )

  // A scenario's joint evidence projection, captured by every run created
  // from it (directly, by a schedule or by an execution plan).
  const renderJointEvidence = () => {
    const projection = form.joint_evidence
    const promoted = promotedPropertyCategories(form, scripts)
    const chosen = projection?.dimensions ?? []
    const full = chosen.length >= JOINT_EVIDENCE_MAX_DIMENSIONS
    const propertyChosen = chosen.some(dimension => jointPropertyCategory(dimension) !== null)
    const chosenCategories = chosen.map(jointPropertyCategory).filter((name): name is string => name !== null)
    // The engine's own categories are always admitted.
    const categoryPromoted = (name: string) => isEngineCategory(name) || promoted.includes(name)
    const issue = jointEvidenceIssue(projection, promoted)
    const setProjection = (next: JointEvidenceProjection | undefined) => setForm(previous => ({ ...previous, joint_evidence: next }))
    const options = [
      ...JOINT_EVIDENCE_DIMENSIONS.map(dimension => ({ id: dimension.id, label: dimension.label, property: false, promoted: true })),
      ...[...new Set([...promoted, ...chosenCategories])].map(name => ({ id: `property:${name}`, label: jointPropertyCategoryLabel(name), property: true, promoted: categoryPromoted(name) })),
    ]
    return (
      <div className="scenario-subpanel" data-testid="joint-evidence" data-scenario-field="run.joint_evidence">
        <div className="scenario-assignment-header">
          <div>
            <h4>Joint evidence</h4>
            <p>Count every sample under the exact combination of up to three dimensions, so grouped and filtered results show measured intersections rather than separate totals combined. Every run of this scenario captures it, including scheduled runs and execution plans.</p>
          </div>
        </div>
        <label className="scenario-field">
          <span>Population</span>
          <select aria-label="Joint evidence population" className="settings-input" value={projection?.population ?? ''} onChange={event => {
            const population = event.target.value
            setProjection(population === 'action' || population === 'transaction' ? { population, dimensions: projection?.dimensions ?? ['name'] } : undefined)
          }}>
            <option value="">Off</option>
            <option value="action">Actions</option>
            <option value="transaction">Business transactions</option>
          </select>
        </label>
        {projection && (
          <fieldset className="scenario-option-grid">
            <legend>Dimensions (up to {JOINT_EVIDENCE_MAX_DIMENSIONS}; one property category)</legend>
            {options.map(option => {
              const checked = chosen.includes(option.id)
              const disabled = !checked && full && !(option.property && propertyChosen)
              return (
                <label key={option.id} className={`scenario-option-card ${checked ? 'selected' : ''}`}>
                  <input type="checkbox" checked={checked} disabled={disabled} onChange={event => setProjection(toggleJointEvidenceDimension(projection, option.id, event.target.checked))} />
                  <div><strong>{option.label}</strong>{!option.promoted && <span>Not promoted by any of this scenario's scripts</span>}</div>
                </label>
              )
            })}
          </fieldset>
        )}
        {projection && promoted.length === 0 && !chosenCategories.some(categoryPromoted) && <p className="scenario-assignment-copy secondary">No script in this scenario promotes a property category (Results, Property analytics), so none can be grouped here.</p>}
        {issue && <p className="form-error">{issue}</p>}
      </div>
    )
  }

  const renderProtectRun = () => (
    <div className="scenario-subpanel" data-testid="protect-the-run" data-scenario-field="run.early_stop">
      <div className="scenario-assignment-header">
        <div>
          <div className="scenario-label-with-help">
            <h4>Protect the run</h4>
            <InfoPopover label="About Protect the run" title="Protect the run" triggerClassName="script-health-token script-info-badge" trigger={<BadgeIcon kind="info" />}>
              <p>Halts any load model if overall errors stay at or above the threshold for the sustained active window, independent of Goal-Driven max error rate guardrails.</p>
            </InfoPopover>
          </div>
          <p>Optionally stop any run, whatever its load model, when the error rate stays at or above a threshold for a sustained active-runtime window.{isGoalDriven ? ' It is separate from the guardrails\' max error rate; whichever stop is on and reached first ends the run.' : ''}</p>
        </div>
      </div>
      <div className="stepped-ramp-protection">
        <label className="stepped-ramp-toggle"><input type="checkbox" checked={Boolean(form.goal_config?.early_stop?.enabled)} onChange={event => updateGuidedEarlyStop({ enabled: event.target.checked })} /><span><strong>Stop early on excessive errors</strong><small>The active load level and partial interval evidence are retained in alerts and results.</small></span></label>
        <label className="scenario-field"><span>Error rate threshold</span><div className="stepped-ramp-unit-input"><input aria-label="Protect the run error rate threshold" className="settings-input" type="number" min={0} max={100} step="0.1" disabled={!form.goal_config?.early_stop?.enabled} value={form.goal_config?.early_stop?.error_rate_pct ?? 5} onChange={event => updateGuidedEarlyStop({ error_rate_pct: Number(event.target.value) })} /><span>%</span></div></label>
        <DurationField className="scenario-field" label="Protect the run sustained for" compact disabled={!form.goal_config?.early_stop?.enabled} value={form.goal_config?.early_stop?.breach_window || '1m'} onChange={value => updateGuidedEarlyStop({ breach_window: value })} />
      </div>
    </div>
  )

  const renderScriptPicker = () => {
    if (!showScriptLibrary || !scriptLibraryDialogOpen || scriptSelectionTargetIndex === null) return null
    const targetGroup = formGroups[scriptSelectionTargetIndex]
    const targetLabel = targetGroup?.name || `Group ${scriptSelectionTargetIndex + 1}`
    return (
      <DialogLayer>
        <div className="modal-overlay" {...dialogBackdropProps(closeScriptLibraryDialog)}>
          <div
            ref={scriptLibraryDialogRef}
            className="modal-content modal-wide scenario-existing-script-library scenario-script-library-dialog"
            role="dialog"
            aria-modal="true"
            aria-labelledby="scenario-script-library-dialog-title"
            aria-describedby="scenario-script-library-dialog-description"
          >
            <div className="modal-header">
              <div>
                <h3 id="scenario-script-library-dialog-title">Choose script</h3>
                <p id="scenario-script-library-dialog-description" className="modal-subtitle">
                  Select a script for {targetLabel}.
                </p>
              </div>
              <button type="button" className="btn btn-secondary btn-sm" onClick={closeScriptLibraryDialog}>Cancel</button>
            </div>
            <div className="scenario-script-library-dialog-body">
              <div className="library-toolbar">
                <div>
                  <h4 className="section-title">Existing scripts library ({scripts.length})</h4>
                  {!canManageScripts && <p>Script creation requires script-management permission. Ask a project administrator to add a script to this library.</p>}
                  <button className="btn btn-secondary" disabled={!canManageScripts} title={!canManageScripts ? 'Ask a script author or administrator to create a script in this project.' : undefined} onClick={() => { if (!monitorBindingsBlockDetour()) setPrerequisiteScript('start-new') }}>Create script</button>
                  <button className="btn btn-secondary" disabled={!canManageScripts} title={!canManageScripts ? 'Ask a script author or administrator to create a script in this project.' : undefined} onClick={() => { if (!monitorBindingsBlockDetour()) setPrerequisiteScript('source') }}>Import script</button>
                  <p className="library-toolbar-subtitle">
                    {scriptLibraryQuery.trim() ? `${visibleScriptLibrary.length} matching script${visibleScriptLibrary.length === 1 ? '' : 's'}` : 'Pick from existing scripts while assembling scenario groups.'}
                  </p>
                </div>
                <label className="library-search">
                  <span>Search scripts</span>
                  <input
                    ref={scriptLibrarySearchRef}
                    type="search" autoComplete="off"
                    value={scriptLibraryQuery}
                    onChange={(event) => setScriptLibraryQuery(event.target.value)}
                    placeholder="Find scripts…"
                  />
                </label>
              </div>
              <div className="settings-grid scenario-picker-filters">
                <label className="scenario-field"><span>Release</span><select className="settings-input" value={scriptReleaseFilter} onChange={event => setScriptReleaseFilter(event.target.value)}><option value="all">All releases</option>{scriptReleaseOptions.map(name => <option key={name} value={name}>{name}</option>)}</select></label>
                <label className="scenario-field"><span>Readiness</span><select className="settings-input" value={scriptReadinessFilter} onChange={event => setScriptReadinessFilter(event.target.value)}><option value="all">All readiness states</option><option value="unblocked">No known authoring blockers</option><option value="blocked">Blocked</option></select></label>
                <label className="scenario-field"><span>Protocol</span><select className="settings-input" value={scriptProtocolFilter} onChange={event => setScriptProtocolFilter(event.target.value)}><option value="all">All protocols</option>{[...new Set(scripts.flatMap(scriptProtocols))].sort().map(protocol => <option key={protocol}>{protocol}</option>)}</select></label>
                <button type="button" className="btn btn-secondary scenario-picker-bulk-add" disabled={!pickedScriptIds.length} onClick={() => {
                  const selected = pickedScriptIds.map(id => scriptsById.get(id)).filter((script): script is StoredScript => !!script)
                  const emptySlots = form.groups.filter(group => !group.script_id).length
                  setSlaGroupKeys(prev => resizeTransactionSlaGroupKeys(prev, Math.max(1, form.groups.length + Math.max(0, selected.length - emptySlots))))
                  setForm(current => {
                    const groups = [...current.groups]
                    for (const script of selected) {
                      const emptyIndex = groups.findIndex(group => !group.script_id)
                      const index = emptyIndex >= 0 ? emptyIndex : groups.length
                      const group = emptyIndex >= 0 ? groups[index] : emptyScenarioGroup('', index)
                      const nextGroup = {
                        ...group,
                        script_id: script.id,
                        vusers: vusersForScriptGroup(group, script, findScriptById(scriptsById, group.script_id)),
                        // These groups had no script: an Appium one starts as a one-device observer,
                        // unless the empty group carries stages no shape manages.
                        ...newGroupRoleForScript(script.protocol, group.stages.length > 0 && !isSteppedRamp && !isGuidedClosedVUser),
                        name: scenarioGroupNameAfterScriptSelection(group.name, index, script.name, '', groups.map(item => item.name)),
                      }
                      if (group.script_id !== script.id) {
                        delete nextGroup.parameterOverrides
                        delete nextGroup.parameterOverridesScriptId
                      }
                      groups[index] = nextGroup
                    }
                    return { ...current, groups: ensureScenarioGroups(groups) }
                  })
                  reapplyGuidedShape()
                  setScriptSelectionTargetIndex(null); setPickedScriptIds([])
                }}>Add selected scripts ({pickedScriptIds.length})</button>
              </div>
              <div className="data-table" role="region" aria-label="Existing scripts library" tabIndex={0}>
                <table data-table-pagination="off">
                  <thead>
                    <tr>
                      <SortHeader label="Script" field="name" sort={{ field: scriptLibrarySortField, direction: scriptLibrarySortDirection }} onSort={handleScriptLibrarySort} />
                      <SortHeader label="Protocol(s)" field="protocol" sort={{ field: scriptLibrarySortField, direction: scriptLibrarySortDirection }} onSort={handleScriptLibrarySort} />
                      <th>Readiness</th>
                      <th style={{ textAlign: 'right' }}>Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {visibleScriptLibrary.map(script => {
                      const targetScriptId = formGroups[scriptSelectionTargetIndex]?.script_id || ''
                      const selectedForTarget = Boolean(targetScriptId) && targetScriptId === script.id
                      const readiness = scriptReadiness.get(script.id)
                      const needsReview = script.authoring_health?.status === 'needs_review'
                      return (
                        <tr key={script.id} className={selectedForTarget ? 'selected' : ''}>
                          <td className="cell-name">
                            <label className="scenario-picker-selection"><input type="checkbox" aria-label={`Select ${script.name} for bulk addition`} checked={pickedScriptIds.includes(script.id)} onChange={event => setPickedScriptIds(current => event.target.checked ? [...current, script.id] : current.filter(id => id !== script.id))} />{script.name}</label>
                            <div className="script-table-meta">
                              <span className="script-health-token script-version-token">v{script.version || '—'}</span>
                              <ObjectInfoBadge name={script.name} refKey={script.ref_key} createdAt={script.created_at} activity={script.activity}>
                                <div><dt>Last run</dt><dd>{formatDate(script.last_run_at)}</dd></div>
                                <div><dt>Scenarios</dt><dd>{formatScriptScenarioCount(script)}{script.associated_scenarios?.length ? ` · ${associatedScenarioList(script)}` : ''}</dd></div>
                                <div><dt>Releases</dt><dd>{script.associated_releases?.length ? scriptReleaseList(script) : 'None'}</dd></div>
                              </ObjectInfoBadge>
                            </div>
                          </td>
                          <td>
                            <div className="scenario-protocol-list">
                              {scriptProtocols(script).map(protocol => <span key={protocol} className="protocol-badge">{protocol}</span>)}
                            </div>
                          </td>
                          {/* The Readiness filter's column: a flag when a script is blocked or wants review, else its state. */}
                          <td>{readiness && (readiness.blocked || needsReview)
                            ? <ScriptReadinessBadge name={script.name} readiness={readiness} needsReview={needsReview} />
                            : <span className="cell-muted">{readiness?.label ?? '—'}</span>}</td>
                          <td style={{ textAlign: 'right' }}>
                            <button
                              className="btn btn-sm btn-secondary"
                              type="button"
                              onClick={() => selectScriptFromLibrary(script)}
                            >
                              {(() => {
                                const customName = formGroups[scriptSelectionTargetIndex]?.name.trim()
                                const groupNumber = scriptSelectionTargetIndex + 1
                                return customName && customName !== `Group ${groupNumber}`
                                  ? `Use for Group ${groupNumber} (${customName})`
                                  : `Use for Group ${groupNumber}`
                              })()}
                            </button>
                          </td>
                        </tr>
                      )
                    })}
                    {visibleScriptLibrary.length === 0 && (
                      <tr>
                        <td colSpan={4} className="cell-muted">
                          {scriptLibraryQuery.trim() ? 'No scripts match this search.' : 'No existing scripts are available for this project.'}
                        </td>
                      </tr>
                    )}
                  </tbody>
                </table>
              </div>
            </div>
          </div>
        </div>
      </DialogLayer>
    )
  }

  const renderShapeCard = (option: (typeof shapeCatalog)[number], onUse?: () => void) => (
    <div key={option.id} className={`scenario-shape-catalog-card ${selectedShapeId === option.id ? 'selected' : ''}`}>
                  <div className="scenario-support-card-header">
                    <div>
                      <strong>{shapeOptionTitle(option)}</strong>{selectedShapeId === option.id && <span className="scenario-shape-selected">Selected</span>}{option.support.name === 'Closed VUser' && <small>Recommended for a first fixed-user test</small>}
                      <span>{loadModelCategoryLabel(option.support.category)}</span>
                    </div>
                    {/* Every variant offered runs; only one that does not yet says so. */}
                    {option.support.status !== 'executed' && <span className={`scenario-load-status ${getLoadModelStatusClass(option.support.status)}`}>{formatLoadModelDimension(option.support.status)}</span>}
                  </div>
                  <p>{option.support.apexload_shape}</p>
                  <details><summary>Technical fields</summary><div className="scenario-support-fields">
                    {option.support.fields.slice(0, 3).map(field => <code key={field}>{field}</code>)}
                    {option.support.fields.length > 3 && <code>+{option.support.fields.length - 3} fields</code>}
                  </div></details>
                  <WorkloadShapeVisual entry={option.support} />
                  <div className="scenario-shape-actions">
                    <button type="button" data-scenario-field="model.preset" className={`btn btn-sm ${selectedShapeId === option.id ? 'btn-primary' : 'btn-secondary'}`} aria-pressed={onUse ? undefined : selectedShapeId === option.id} onClick={() => onUse ? onUse() : selectShapeOption(option.id)}>{shapeFamilyFor(option.id) === 'goal' ? GOAL_TARGETS_ACTION : `Use ${option.support.name}`}</button>
                    {option.templates.length > 0 && <details open={option.templates.some(template => template.id === selectedLoadModelTemplateId)}><summary>Starter templates</summary>{option.templates.map(template => (
                      <button key={template.id} type="button" className={`btn btn-sm ${selectedLoadModelTemplateId === template.id ? 'btn-primary' : 'btn-ghost'}`} onClick={() => applyLoadModelTemplate(template.id)}>
                        {template.name}
                      </button>
                    ))}</details>}
                    {pendingTemplateReplace && option.templates.some(template => template.id === pendingTemplateReplace.templateId) && (
                      <div className="scenario-save-notice" role="alert" data-testid="scenario-template-replace-confirm">
                        <p>{`${pendingTemplateReplace.name} brings its own runtime settings and replaces these scenario defaults: ${pendingTemplateReplace.sections.join(', ')}.`}</p>
                        <button type="button" className="btn btn-sm btn-primary" onClick={() => applyLoadModelTemplate(pendingTemplateReplace.templateId, true)}>Apply template</button>
                        <button type="button" className="btn btn-sm btn-ghost" onClick={() => setPendingTemplateReplace(null)}>Keep current defaults</button>
                      </div>
                    )}
                  </div>
                </div>
  )

  const renderTrafficProfileSource = () => {
    const activeTrafficMode = scenarioSourceMode === 'csv_driven'
      ? 'csv_driven'
      : scenarioSourceMode === 'traffic_profile'
        ? 'traffic_profile'
        : (trafficProfileShapeEnabled ? 'traffic_profile' : 'csv_driven')
    const appliedTrafficShapeId = activeTrafficMode === 'csv_driven' ? CSV_DRIVEN_SHAPE_ID : PRODUCTION_REPLAY_SHAPE_ID
    return (
      <>
        {selectedShape && (selectedShapeId !== appliedTrafficShapeId || !form.traffic_profile) && (
          <p className="scenario-assignment-copy secondary" role="note">{`Still using ${selectedShape.support.name}. ${trafficProfileShapeEnabled && csvDrivenShapeEnabled && scenarioSourceMode !== activeTrafficMode ? 'Choose Production data or Exact CSV schedule below, or apply a profile, to switch.' : 'Apply a profile below to switch.'}`}</p>
        )}
        {trafficProfileShapeEnabled && csvDrivenShapeEnabled && (
          <div className="scenario-source-toggle" role="group" aria-label="Traffic profile source">
            <button type="button" className={`mode-chip ${scenarioSourceMode === 'traffic_profile' ? 'active' : ''}`} aria-pressed={scenarioSourceMode === 'traffic_profile'} onClick={() => selectScenarioSourceMode('traffic_profile')}>Production data</button>
            <button type="button" className={`mode-chip ${scenarioSourceMode === 'csv_driven' ? 'active' : ''}`} aria-pressed={scenarioSourceMode === 'csv_driven'} onClick={() => selectScenarioSourceMode('csv_driven')}>Exact CSV schedule</button>
          </div>
        )}
        <p className="scenario-assignment-copy secondary">{activeTrafficMode === 'csv_driven' ? 'Map an exact VUser or TPS schedule from a CSV without production-source transformations.' : 'Analyze a file or production query, map series to groups, and preview the exact runtime targets before applying.'}</p>
        {activeTrafficMode === 'csv_driven' ? (
              <LazyLoadBoundary title="CSV schedule importer could not be loaded.">
                <Suspense fallback={<LoadingState what="CSV schedule importer" inline />}>
                  <CSVDrivenSourcePanel
                    projectId={activeProjectId}
                    groupNames={form.groups.map((group, index) => group.name.trim() || findScriptById(scriptsById, group.script_id)?.name || `Group ${index + 1}`)}
                    scenarioDraft={buildProfileSourceDraft()}
                    existingProfile={selectedShapeId === CSV_DRIVEN_SHAPE_ID ? form.traffic_profile : undefined}
                    onDirtyChange={setCsvSourceDirty}
                    onApply={(result: TrafficProfileDeriveResponse) => {
                      const managed = new Map(result.traffic_profile.mappings.map(mapping => [mapping.group_name, mapping]))
                      const goal = result.scenario_draft.goal_config
                      autoPickedShapeRef.current = ''
                      setSelectedLoadModelTemplateId('')
                      setSelectedCloneScenarioId('')
                      setScenarioSourceMode('csv_driven')
                      setScenarioStartChoice('csv_driven')
                      setModelFamilyChoice('')
                      setCsvSourceDirty(false)
                      setForm(previous => ({
                        ...previous,
                        duration: result.traffic_profile.target_duration,
                        scenario_mode: result.traffic_profile.runtime_target === 'vusers' ? 'vuser_driven' : 'goal_oriented',
                        traffic_profile: result.traffic_profile,
                        goal_config: goal ? trafficProfileGoalConfig(structuredClone(goal), result.traffic_profile.runtime_target, previous.traffic_profile?.runtime_target === 'tps') : undefined,
                        groups: previous.groups.map((group, index) => {
                          const name = group.name.trim() || findScriptById(scriptsById, group.script_id)?.name || `Group ${index + 1}`
                          const mapping = managed.get(name)
                          return mapping ? { ...group, name, stages: [], ramp_up: '', ramp_down: '', start_offset: '', vusers: result.traffic_profile.runtime_target === 'vusers' ? mapping.peak_target : group.vusers } : group
                        }),
                      }))
                      setSelectedShapeId(CSV_DRIVEN_SHAPE_ID)
                      setLoadModelValidation(result.load_model_validation || null)
                    }}
                  />
                </Suspense>
              </LazyLoadBoundary>
        ) : (
              <LazyLoadBoundary title="Production traffic profile panel could not be loaded.">
                <Suspense fallback={<LoadingState what="traffic profile panel" inline />}>
                  <TrafficProfileSourcePanel
                    projectId={activeProjectId}
                    groupNames={form.groups.map((group, index) => group.name.trim() || findScriptById(scriptsById, group.script_id)?.name || `Group ${index + 1}`)}
                    scenarioDraft={buildProfileSourceDraft()}
                    existingProfile={selectedShapeId === PRODUCTION_REPLAY_SHAPE_ID ? form.traffic_profile : undefined}
                    onDirtyChange={setTrafficSourceDirty}
                    onApply={(result: TrafficProfileDeriveResponse) => {
                      const managed = new Map(result.traffic_profile.mappings.map(mapping => [mapping.group_name, mapping]))
                      const goal = result.scenario_draft.goal_config
                      autoPickedShapeRef.current = ''
                      setSelectedLoadModelTemplateId('')
                      setSelectedCloneScenarioId('')
                      setScenarioSourceMode('traffic_profile')
                      setScenarioStartChoice('traffic_profile')
                      setModelFamilyChoice('')
                      setTrafficSourceDirty(false)
                      setForm(previous => ({
                        ...previous,
                        duration: result.traffic_profile.target_duration,
                        scenario_mode: result.traffic_profile.runtime_target === 'vusers' ? 'vuser_driven' : 'goal_oriented',
                        traffic_profile: result.traffic_profile,
                        goal_config: goal ? trafficProfileGoalConfig(structuredClone(goal), result.traffic_profile.runtime_target, previous.traffic_profile?.runtime_target === 'tps') : undefined,
                        groups: previous.groups.map((group, index) => {
                          const name = group.name.trim() || findScriptById(scriptsById, group.script_id)?.name || `Group ${index + 1}`
                          const mapping = managed.get(name)
                          return mapping ? { ...group, name, stages: [], ramp_up: '', ramp_down: '', start_offset: '', vusers: result.traffic_profile.runtime_target === 'vusers' ? mapping.peak_target : group.vusers } : group
                        }),
                      }))
                      setSelectedShapeId(PRODUCTION_REPLAY_SHAPE_ID)
                      setLoadModelValidation(result.load_model_validation || null)
                    }}
                  />
                </Suspense>
              </LazyLoadBoundary>
        )}
      </>
    )
  }

  // A name another saved scenario already uses: saving is still allowed, but
  // the library would show two rows the author cannot tell apart.
  const nameTakenBy = form.name.trim() ? allScenarios.find(scenario => !scenario.archived_at && scenario.id !== editingId && scenarioNameKey(scenario.name) === scenarioNameKey(form.name)) : undefined
  // Creates the release for the active application without selecting it as the
  // workspace release: that would leave the builder for the scenario library
  // with no unsaved-changes guard. The picker selects it; the scenario gets it on save.
  const addScenarioRelease = async () => {
    const name = newScenarioReleaseName.trim()
    const applicationId = applicationContext?.activeApplication?.id
    if (!canCreateReleasesAllowed || !name || !applicationContext || !applicationId || !activeProjectId || scenarioReleaseCreating) return
    const session = builderSessionRef.current
    setScenarioReleaseCreating(true)
    try {
      const family = await api.createProjectRelease(activeProjectId, { name, application_id: applicationId })
      const releaseId = family.member_ids?.[applicationId] || family.application_release_id || family.id
      const created: Release = { ...family, id: releaseId, group_id: family.group_id || family.id, application_id: applicationId, application_release_id: releaseId }
      if (builderSessionRef.current !== session) return
      setScenarioReleaseId(created.id)
      setNewScenarioReleaseName('')
      await applicationContext.refreshReleases(applicationId, { preserveRelease: created }).catch(() => undefined)
    } catch (cause) {
      setError(getErrorMessage(cause, 'Unable to create release'))
    } finally {
      setScenarioReleaseCreating(false)
    }
  }
  const renderScenarioNameField = () => (
    <div className="settings-grid scenario-core-grid scenario-name-release-row">
      {/* The note sits outside the label so it describes the field rather than naming it. */}
      <div className="scenario-field" data-scenario-field="scenario.name">
        <label className="scenario-field">
          <span>Scenario name</span>
          <input className="settings-input" value={form.name} onChange={event => setForm({ ...form, name: event.target.value })} placeholder="Scenario name" aria-describedby={nameTakenBy ? 'scenario-name-taken' : undefined} />
        </label>
        {nameTakenBy && <small id="scenario-name-taken" className="scenario-field-warning">Another scenario here is already named {nameTakenBy.name}{nameTakenBy.ref_key ? ` (${nameTakenBy.ref_key})` : ''}. Give this one a different name to tell them apart.</small>}
      </div>
      {applicationContext?.activeApplication && (
        <div className="scenario-field" data-scenario-field="scenario.release">
          <label className="scenario-field">
            <span>Release</span>
            <select className="settings-input" value={!canCreateReleasesAllowed && scenarioReleaseId === '__new__' ? scenarioReleaseLoadedRef.current : scenarioReleaseId} onChange={event => setScenarioReleaseId(event.target.value)}>
              <option value="">No release</option>
              {applicationContext.releases.filter(release => !release.archived_at || release.id === scenarioReleaseId).map(release => <option key={release.id} value={release.id}>{release.name}</option>)}
              {canCreateReleasesAllowed && <option value="__new__">+ Add new release…</option>}
            </select>
          </label>
          {canCreateReleasesAllowed && scenarioReleaseId === '__new__' && (
            <div className="scenario-release-add">
              <input className="settings-input" aria-label="New release name" value={newScenarioReleaseName} onChange={event => setNewScenarioReleaseName(event.target.value)} placeholder="New release name" />
              <button type="button" className="btn btn-sm btn-secondary" disabled={scenarioReleaseCreating || !newScenarioReleaseName.trim()} onClick={() => void addScenarioRelease()}>Add</button>
            </div>
          )}
        </div>
      )}
    </div>
  )

  const renderCloneScenarioPanel = () => (
    <div className="scenario-clone-path">
      <div className="scenario-assignment-header">
        <div>
          <h4>Choose a scenario to copy</h4>
          <p>Its scripts, load model, run settings, data pools, and generator defaults are copied into this draft. The original scenario is not changed.</p>
        </div>
      </div>
      {scenarioSourceMode === 'existing' && selectedCloneScenario && !editingId && (
          <div className="scenario-shape-guidance" role="note">
            <div className="scenario-shape-guidance-header">
              <span className="scenario-shape-guidance-name">{`Copied ${selectedCloneScenario.name}`}</span>
              <span className="scenario-shape-guidance-category">{`${formGroups.length} script group${formGroups.length === 1 ? '' : 's'}`}</span>
            </div>
            <p className="scenario-shape-guidance-copy">This draft now uses its scripts and settings. Name the new scenario above, review the copied scripts, or continue to Model & shape.</p>
            <div className="scenario-shape-actions">
              <button type="button" className="btn btn-sm btn-secondary" onClick={() => setScenarioStartPath('new')}>Review copied scripts</button>
            </div>
          </div>
      )}
      {scenarios.length === 0 ? (
        <p className="scenario-assignment-copy secondary">No saved scenarios in this workspace yet.</p>
      ) : (
        <>
              <label className="library-search scenario-clone-search" data-scenario-field="group.clone_search">
                <span>Search existing scenarios</span>
                <input type="search" autoComplete="off" value={scenarioCloneQuery} onChange={event => setScenarioCloneQuery(event.target.value)} placeholder="Scenario, script, data pool, release…" />
              </label>
              <div className="data-table scenario-clone-table" role="region" aria-label="Saved scenarios to copy" tabIndex={0}>
                <table data-table-pagination="off">
                  <thead>
                    <tr>
                      <th>Scenario</th>

                      <th>Workload</th>


                      <th style={{ textAlign: 'right' }}>Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {filteredCloneScenarios.map(scenario => {
                      const selected = selectedCloneScenarioId === scenario.id
                      return (
                        <tr
                          key={scenario.id}
                          className={`clickable-row ${selected ? 'selected' : ''}`}
                          aria-selected={selected}
                          tabIndex={0}
                          onClick={() => requestCloneScenario(scenario)}
                          onKeyDown={(event) => {
                            if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) {
                              event.preventDefault()
                              requestCloneScenario(scenario)
                            }
                          }}
                        >
                          <td className="cell-name">
                            <div>{scenario.name}</div>
                            <ScenarioNameMeta scenario={scenario} duplicateName={duplicateScenarioName(scenario)}>
                              <div><dt>Run releases</dt><dd>{releaseList(scenario)}</dd></div>
                              <div><dt>Updated</dt><dd>{formatDate(scenario.updated_at || scenario.created_at)}</dd></div>
                            </ScenarioNameMeta>
                          </td>
                          <td className="scenario-workload-cell">
                            <ScenarioWorkloadSummary scenario={scenario} shapeName={shapeNameById.get(scenarioShapeId(scenario)) || scenarioShapeId(scenario)} scriptsNeedReview={scenario.scripts.some(group => scriptReadiness.get(group.script_id)?.blocked)} />
                          </td>
                          <td style={{ textAlign: 'right' }}>
                            <button
                              className={`btn btn-sm ${selected ? 'btn-primary' : 'btn-secondary'}`}
                              type="button"
                              onClick={(event) => {
                                event.stopPropagation()
                                requestCloneScenario(scenario)
                              }}
                            >
                              {selected ? 'Copied' : 'Copy scenario'}
                            </button>
                          </td>
                        </tr>
                      )
                    })}
                    {filteredCloneScenarios.length === 0 && (
                      <tr>
                        <td colSpan={3} className="cell-muted">No scenarios match this search.</td>
                      </tr>
                    )}
                  </tbody>
                </table>
              </div>
        </>
      )}
    </div>
  )

  const renderWizardStep = () => {
    if (wizardStep === 'source') {
      const familyShapeOptions = activeModelFamily && activeModelFamily.id !== 'traffic-profile'
        ? activeModelFamily.shapeIds
          .map(id => shapeCatalog.find(option => option.id === id))
          .filter((option): option is (typeof shapeCatalog)[number] => Boolean(option))
        : []
      const copiedModelScenario = scenarioSourceMode === 'existing' ? selectedCloneScenario : null
      return (
        <section className="scenario-wizard-panel">
          <div className="scenario-wizard-panel-header">
            <div>
              <h4>Choose a load model</h4>
              <p>Pick how load is generated for the selected scripts. Each model offers variants and optional starter templates.</p>
            </div>
          </div>
          {copiedModelScenario && (
            <div className="scenario-shape-guidance" role="note">
              <div className="scenario-shape-guidance-header">
                <span className="scenario-shape-guidance-name">{editingId ? 'Saved model' : 'Copied model'}</span>
                <span className="scenario-shape-guidance-category">{shapeLabel}</span>
              </div>
              <p className="scenario-shape-guidance-copy">{editingId ? `Using the load model saved with ${copiedModelScenario.name}.` : `Using the load model copied from ${copiedModelScenario.name}.`} Choose a model below only to replace it.</p>
            </div>
          )}
          <div className="scenario-source-grid" data-scenario-field="model.family">
            {modelFamilies.map(family => (
              <button
                key={family.id}
                type="button"
                aria-pressed={activeModelFamily?.id === family.id}
                className={`scenario-source-card ${activeModelFamily?.id === family.id ? 'selected' : ''}`}
                onClick={() => selectModelFamily(family.id)}
              >
                <span>{family.label}</span>
                <strong>{family.eyebrow}</strong>
                <small>{family.description}</small>
              </button>
            ))}
          </div>
          {activeModelFamily?.id === 'traffic-profile' ? renderTrafficProfileSource() : activeModelFamily && (
            <>
              {shapeFamilyFor(selectedShapeId) === activeModelFamily.id
                ? renderShapeGuidance()
                // Browsing another model keeps the chosen one until a variant here is picked.
                : selectedShape && <p className="scenario-assignment-copy secondary" role="note">{`Still using ${selectedShape.support.name}. Pick a variant below to switch to ${activeModelFamily.label}.`}</p>}
              <div className="scenario-shape-catalog-grid">
                {familyShapeOptions.map(option => renderShapeCard(option, activeModelFamily.id === 'goal' ? () => void openGoalSizing() : undefined))}
                {familyShapeOptions.length === 0 && (activeModelFamily.id === 'goal'
                  // Goal setup does not depend on the catalog, so it stays reachable while it loads or is unavailable.
                  ? <div className="scenario-shape-actions"><button type="button" className="btn btn-sm btn-secondary" onClick={() => void openGoalSizing()}>{GOAL_TARGETS_ACTION}</button></div>
                  : <p className="scenario-assignment-copy secondary">No workload shape catalog is available from this controller.</p>)}
              </div>
            </>
          )}
        </section>
      )
    }

    if (wizardStep === 'scripts') {
      const selectedScriptProtocols = [...new Set(formGroups.flatMap(group => {
        const script = findScriptById(scriptsById, group.script_id)
        return script ? scriptProtocols(script) : []
      }))]
      // The New/Copy choice is for an empty draft; once scripts are chosen (or
      // while editing a saved scenario) the step is the name and the groups.
      const showStartChoice = !editingId && (scenarioStartPath === 'copy' || formGroups.every(group => !group.script_id))
      return (
        <section className="scenario-wizard-panel">
          <div className="scenario-wizard-panel-header">
            <div>
              <h4>Start your scenario</h4>
              <p>{showStartChoice ? 'Build a new scenario from scripts, or copy a saved scenario and adjust it. Either way, choose the load model on the next step.' : 'Name the scenario and set up its script groups. Load and ramp are set on the next steps.'}</p>
            </div>
          </div>
          {renderScenarioNameField()}
          {showStartChoice && <div className="scenario-source-grid" role="group" aria-label="How to start this scenario" data-scenario-field="scenario.start_path">
            <button type="button" aria-pressed={scenarioStartPath === 'new'} className={`scenario-source-card ${scenarioStartPath === 'new' ? 'selected' : ''}`} onClick={() => setScenarioStartPath('new')}>
              <span>New scenario</span>
              <strong>Add scripts</strong>
              <small>Choose the scripts that participate in this scenario and set up their groups.</small>
            </button>
            <button type="button" disabled={scenarios.length === 0} aria-pressed={scenarioStartPath === 'copy'} className={`scenario-source-card ${scenarioStartPath === 'copy' ? 'selected' : ''}`} onClick={() => setScenarioStartPath('copy')}>
              <span>Copy existing scenario</span>
              <strong>Start from a saved scenario</strong>
              <small>{scenarios.length === 0 ? 'No saved scenarios in this workspace yet.' : 'Reuse its scripts, load model, run settings, and data pools. The original is not changed.'}</small>
            </button>
          </div>}
          {scenarioStartPath === 'copy' && showStartChoice ? renderCloneScenarioPanel() : (<>
          <div className="scenario-assignment-header">
            <div>
              <h4>Scripts and groups</h4>
              <p>One row per script group. VUsers and ramp are set on the Run settings step.</p>
            </div>
            {/* Copying stays within reach of a draft that has scripts (when there is
                a saved scenario to copy); it asks before replacing them. */}
            {!showStartChoice && !editingId && scenarios.length > 0 && <button type="button" className="btn btn-sm btn-ghost" onClick={() => setScenarioStartPath('copy')}>Copy existing scenario</button>}
          </div>
          {/* One row per group: group, script, initialization scope and role. */}
          <div className="scenario-script-group-list scenario-script-group-list-spacious scenario-group-table" role="table" aria-label="Script groups">
            <div className="scenario-group-row scenario-group-header" role="row">
              <span role="columnheader">Group</span>
              <span role="columnheader">Script</span>
              <span role="columnheader" className="scenario-group-header-help">
                <span>Initialization</span>
                <InfoPopover label="About initialization" title="Initialization" triggerClassName="script-health-token script-info-badge" trigger={<BadgeIcon kind="info" />}>
                  <p><strong>Init/teardown per VUser</strong> initializes each VUser when it starts. <strong>Init/teardown once per group</strong> runs shared init before traffic and teardown after all VUsers complete.</p>
                </InfoPopover>
              </span>
              <span role="columnheader" className="scenario-group-header-help">
                <span>Role</span>
                <InfoPopover label="About group role" title="Role" triggerClassName="script-health-token script-info-badge" trigger={<BadgeIcon kind="info" />}>
                  <p><strong>Load</strong> groups scale with the workload curve. <strong>Observer</strong> canary groups stay bounded (1–{OBSERVER_MAX_VUSERS} browser VUsers, 1–{DEVICE_OBSERVER_MAX_VUSERS} devices) to diagnose latency, browser or device UX without skewing bulk traffic.</p>
                </InfoPopover>
              </span>
              <span role="columnheader"><span className="sr-only">Actions</span></span>
            </div>
            {formGroups.map((group, index) => {
              const selectedScript = findScriptById(scriptsById, group.script_id)
              const isSelectionTarget = scriptSelectionTargetIndex === index
              const groupLabel = group.name || `Group ${index + 1}`
              const readiness = selectedScript ? scriptReadiness.get(selectedScript.id) : undefined
              return (
                <div
                  key={`${group.script_id || 'script'}-${index}`}
                  className={`scenario-script-group-card scenario-group-row ${isSelectionTarget ? 'selecting-script' : ''}`}
                  role="row"
                  data-scenario-row-index={index}
                  ref={node => { scriptGroupRefs.current[index] = node }}
                >
                  <div className="scenario-group-cell" role="cell">
                    <label className="scenario-field" data-scenario-field="group.name">
                      <span className="scenario-group-label">Group name</span>
                      <input
                        className="settings-input"
                        value={group.name}
                        onChange={event => updateScenarioGroup(index, { name: event.target.value })}
                        placeholder={`Group ${index + 1}`}
                        aria-invalid={duplicateGroupNameIndexes.has(index)}
                      />
                      {duplicateGroupNameIndexes.has(index) && <small className="scenario-field-error">Group names must be unique.</small>}
                    </label>
                  </div>
                  <div className="scenario-group-cell scenario-script-picker-field" role="cell">
                    <span className="scenario-group-label" aria-hidden="true">Script</span>
                    <div className={`scenario-script-select-shell ${selectedScript ? 'has-script' : ''}`}>
                      <button
                        type="button"
                        className={`scenario-script-select-button ${selectedScript ? 'has-script' : ''}`}
                        data-scenario-field="group.script"
                        onClick={() => chooseScriptForGroup(index)}
                        aria-label={selectedScript ? `${selectedScript.name}: change the script for ${groupLabel}` : `Add script to ${groupLabel}`}
                        aria-describedby={selectedScript ? `scenario-script-meta-${index}` : undefined}
                      >
                        <span className="scenario-script-select-copy">
                          <strong>{selectedScript?.name || 'Add script'}</strong>
                        </span>
                      </button>
                      {selectedScript && <small id={`scenario-script-meta-${index}`}>v{selectedScript.version || '—'} · {selectedScript.archived_at ? 'Archived' : readiness?.label}</small>}
                      {selectedScript && <span className="protocol-badge">{selectedScript.protocol || 'http'}</span>}
                    </div>
                    {selectedScript && <div className="scenario-script-readiness"><p>{readiness?.summary}</p><button type="button" className="btn btn-sm btn-secondary" disabled={!canManageScripts} title={!canManageScripts ? 'Script editing requires script-management permission. Ask a project administrator to review or update this script.' : undefined} onClick={() => startScriptDetour({ scriptId: selectedScript.id })}>Review script</button></div>}
                  </div>
                  <div className="scenario-group-cell" role="cell">
                    <div className="scenario-field" data-scenario-field="group.initialization">
                      <div className="scenario-label-with-help scenario-group-label-row">
                        <label htmlFor={`scenario-group-init-${index}`} className="scenario-group-label">Initialization scope</label>
                        <InfoPopover label={`About initialization for ${groupLabel}`} title="Initialization" triggerClassName="script-health-token script-info-badge" trigger={<BadgeIcon kind="info" />}>
                          <p>Per-VUser initializes each virtual user when it starts; once-per-group runs init and teardown once for the whole group.</p>
                        </InfoPopover>
                      </div>
                      <select id={`scenario-group-init-${index}`} className="settings-input" value={group.initialization} onChange={event => updateScenarioGroup(index, { initialization: event.target.value as ScenarioFormGroup['initialization'] })}>
                        <option value="at_runtime">Init/teardown per VUser</option>
                        <option value="at_once" disabled={Boolean(group.deviceCount || group.singleDevice)}>Init/teardown once per group{groupInitUnavailableNote(group)}</option>
                      </select>
                    </div>
                  </div>
                  <div className="scenario-group-cell" role="cell">
                    <div className="scenario-field" data-scenario-field="group.role">
                      <div className="scenario-label-with-help scenario-group-label-row">
                        <label htmlFor={`scenario-group-role-${index}`} className="scenario-group-label">Role</label>
                        <InfoPopover label={`About role for ${groupLabel}`} title="Role" triggerClassName="script-health-token script-info-badge" trigger={<BadgeIcon kind="info" />}>
                          <p>Load groups drive planned VUsers; Observer groups run 1–{observerMaxVUsers(selectedScript?.protocol)} canary VUsers to capture latency, browser or device evidence alongside load.</p>
                        </InfoPopover>
                      </div>
                      <select
                        id={`scenario-group-role-${index}`}
                        className="settings-input"
                        value={group.role || 'load'}
                        onChange={event => {
                          const role = event.target.value as ScenarioFormGroup['role']
                          const authoredGroup = form.groups[index] ?? group
                          if (role === 'observer') {
                            const { patch, snapshot } = clampGroupIntoObserverRoleSnapshot(authoredGroup, selectedScript?.protocol)
                            if (snapshot) observerRoleSnapshotsRef.current.set(index, snapshot)
                            else observerRoleSnapshotsRef.current.delete(index)
                            updateScenarioGroup(index, { role, ...patch })
                            reapplyGuidedShape()
                            return
                          }
                          const snapshot = observerRoleSnapshotsRef.current.get(index)
                          observerRoleSnapshotsRef.current.delete(index)
                          updateScenarioGroup(index, {
                            role,
                            ...restoreObserverRoleSnapshot(authoredGroup, snapshot),
                          })
                          reapplyGuidedShape()
                        }}
                        title="Observer canaries are small groups that measure what a person sees (a real browser reporting Web Vitals, or a real device driven through Appium) and stay pinned during goal-based scaling."
                      >
                        <option value="load">Load</option>
                        {/* Observer canaries are browser or Appium groups: other scripts are not offered the role. */}
                        {(isObserverProtocol(selectedScript?.protocol) || group.role === 'observer') && <option value="observer">Observer canary</option>}
                      </select>
                      {group.role === 'observer' && <small>{group.deviceCount ? `Observer canary on ${deviceCountText(group.deviceCount)}.` : `Observer canaries are capped at ${observerMaxVUsers(selectedScript?.protocol)} VUsers.`}</small>}
                    </div>
                  </div>
                  <div className="scenario-group-cell scenario-group-actions" role="cell">
                    {formGroups.length > 1 && <button type="button" className="btn btn-sm btn-ghost scenario-group-remove" aria-label={`Remove ${groupLabel}`} onClick={() => removeScenarioGroup(index)}>Remove</button>}
                  </div>
                </div>
              )
            })}
          </div>
          <button
            type="button"
            className="scenario-add-group-card"
            onClick={() => { if (canAddScenarioGroup) chooseScriptForGroup(formGroups.length) }}
            disabled={!canAddScenarioGroup}
            title={!canAddScenarioGroup ? addScenarioGroupBlockedReason : undefined}
          >
            <span>+</span>
            <strong>Add group</strong>
            {!canAddScenarioGroup && <small>{scenarioGroupNameError || 'Add a script to every existing group first'}</small>}
          </button>
          {selectedScriptProtocols.length > 1 && <p className="scenario-assignment-copy secondary" role="note">This scenario mixes {selectedScriptProtocols.join(', ')} scripts. Capacity advice accounts for each protocol's density.</p>}
          {renderScriptPicker()}
          </>)}
          {pendingCloneScenario && (
            <ReplaceScenarioScriptsModal
              sourceLabel={pendingCloneScenario.name}
              onReplace={() => cloneScenarioDraft(pendingCloneScenario, 'replace')}
              onKeep={() => cloneScenarioDraft(pendingCloneScenario, 'keep')}
              onCancel={() => setPendingCloneScenario(null)}
            />
          )}
        </section>
      )
    }

	    if (wizardStep === 'run') {
	      const activeGroupScript = findScriptById(scriptsById, activeStageGroup.script_id)
	      const activeGroupVUserMax = maxVUsersForRole(activeStageGroup.role, activeGroupScript?.protocol)
	      const naturalVUserSliderMax = activeStageGroup.role === 'observer'
	        ? activeGroupVUserMax
	        : Math.min(activeGroupVUserMax, Math.max(100, Number(activeStageGroup.vusers) * 2 || 100))
	      const releaseVUserSliderMax = () => setFrozenVUserSliderMax(null)
	      // The model holds observers at their own size, so only load groups bound the shared peak.
	      const closedVUserPeakMax = closedVUserConfig.scope === 'scenario'
	        ? maxSharedVUsersForRoles(formGroups.filter(group => group.role !== 'observer'))
	        : maxVUsersForRole('load', activeGroupScript?.protocol)
	      const activeGroupLabel = activeStageGroup.name || `Group ${activeGroupIndex + 1}`
	      // An observer runs at its own size for the whole model: the model's numbers size the load groups.
	      const guidedObserverNote = activeStageGroup.deviceCount
	        ? <p className="scenario-assignment-copy secondary" data-testid="guided-observer-note">{activeGroupLabel} runs one VUser per listed device for the whole run ({deviceCountText(activeStageGroup.deviceCount)}); this profile does not size it.</p>
	        : activeStageGroup.singleDevice && !isGoalDriven
	        ? <p className="scenario-assignment-copy secondary" data-testid="guided-observer-note">{activeGroupLabel} runs one device from its start offset to the end of the run; this profile does not size or ramp it.</p>
	        : activeStageGroup.role === 'observer'
	        ? <p className="scenario-assignment-copy secondary" data-testid="guided-observer-note">{activeGroupLabel} is an observer canary: it follows this profile's timing at its own {activeStageGroup.vusers} VUser{activeStageGroup.vusers === 1 ? '' : 's'}; the VUser numbers here do not size it.</p>
	        : null

      const renderGuidedScenarioExtras = () => <>
        {scenarioSettingsSection === 'stages' && !isSteppedRamp && <div className="scenario-subpanel">
          <h4>Ramp pattern</h4>
          <p className="scenario-assignment-copy secondary">This model manages its load curve automatically. Select Stepped Ramp in Model &amp; Shape to configure equal load steps.</p>
        </div>}
        {scenarioSettingsSection === 'phases' && <div className="scenario-subpanel">
          {!isGuidedClosedVUser && <div className="scenario-assignment-header"><div><h4>Run phases</h4><p>Set the run window and an optional delay before load begins.</p></div></div>}
          <div className="settings-grid scenario-core-grid">
            {!isGuidedClosedVUser && <DurationField className="scenario-field" dataScenarioField="run.duration" label="Duration" value={form.duration} disabled={form.termination_mode === 'iterations'} required showPresets onChange={value => isSteppedRamp ? updateSteppedRamp(undefined, undefined, value) : setForm(previous => ({ ...previous, duration: value, scenario_mode: 'goal_oriented' }))} />}
            <DurationField className="scenario-field" dataScenarioField="run.start_delay" label="Start delay" value={form.start_delay} allowEmpty compact onChange={value => setForm(previous => ({ ...previous, start_delay: value }))} />
          </div>
        </div>}
        {scenarioSettingsSection === 'advanced' && <>
          {renderProtectRun()}
          {renderPreRunAssurance()}
          {renderJointEvidence()}
          {renderTelemetryPolicy()}
          <TransactionResponseTimeSLASettings
            key={`${activeProjectId || ''}:${scenarioDraftGenerationRef.current}:${editingId || 'new'}`}
            defaultMs={slaDefaultMs}
            groups={slaGroupOptions}
            draftScope={`${activeProjectId}:${editingId || 'new-scenario'}`}
            scenarioRuntimeSettings={runtimeSettingsFromForm(form)}
            onScenarioRuntimeSettingsChange={applyScenarioDefaultRuntime}
            onGroupRuntimeSettingsChange={updateGroupRuntime}
            draftState={slaDraftState}
            onDraftStateChange={setSlaDraftState}
            onDefaultChange={value => setForm(previous => scenarioFormWithGoalField(previous, 'transaction_response_time_sla_ms', value))}
            onGroupOverrideChange={(index, value) => updateScenarioGroup(index, { transactionResponseTimeSlaMs: value })}
            onValidationChange={setSlaPanelValidationError}
          />
          {renderMetricSlaEditor()}
        </>}
      </>

      return (
        <section className={`scenario-wizard-panel${monitoringTabActive ? ' scenario-run-settings-joined' : ''}`}>
          <div className="scenario-wizard-panel-header">
            <h4>Run settings</h4>
            <p>Configure duration, group load, stage modeling, protection, SLAs, browser defaults, parameters, monitoring, and generator assignment.</p>
          </div>
          {renderShapeGuidance()}
          <div className="scenario-builder-run-tabs-scroller" ref={setRunTabsScroller} data-more-start={runTabEdges.start || undefined} data-more-end={runTabEdges.end || undefined}>
          <TabList className="scenario-builder-run-tabs ux-underline-tabs" role="tablist" aria-label="Run settings sections" onKeyDown={handleTabKey}>
            {runSettingsSections.filter(item => !(isGoalDriven && item.section === 'stages')).map(item => {
              const selected = runSettingsTab === item.tab && (!item.section || scenarioSettingsSection === item.section)
              return (
                <button
                  key={runSettingsTabId(item)}
                  type="button"
                  id={runSettingsTabId(item)}
                  className={`scenario-run-settings-tab${item.section ? ' scenario-settings-section-tab' : ''}${selected ? ' active' : ''}`}
                  role="tab"
                  aria-selected={selected}
                  aria-controls="scenario-run-settings-panel"
                  onClick={() => openRunSettingsTarget(item.tab, item.section)}
                  tabIndex={selected ? 0 : -1}
                >
                  {item.label}
                </button>
              )
            })}
          </TabList>
          </div>
          {!monitoringTabActive && <div
            className="scenario-run-settings-tab-panel"
            id="scenario-run-settings-panel"
            role="tabpanel"
            aria-labelledby={runSettingsTab === 'scenario' ? `scenario-settings-${scenarioSettingsSection}-tab` : `scenario-run-settings-${runSettingsTab}-tab`}
          >
            {runSettingsTab === 'scenario' && (<>
					{isGoalDriven ? (
					<>
						<div className="stepped-ramp-worksheet goal-driven-worksheet" data-settings-tab={scenarioSettingsSection}>
							<div className="stepped-ramp-heading">
								<span>Guided worksheet</span>
								<h4>Goal-Driven scenario setup</h4>
								<p>Define requested throughput, estimate the adaptive seed from response time, and set safe operating guardrails.</p>
							</div>
							<section className="stepped-ramp-section" data-tab="composition" aria-labelledby="goal-throughput-title">
								<div className="stepped-ramp-number">1</div>
								<div className="stepped-ramp-section-body">
									<h5 id="goal-throughput-title">Throughput goal</h5>
									<p>Set the requested transaction rate for each load group. The scenario target is their sum.{form.goal_config?.target_average_tps === 25 && parseDurationToSeconds(form.duration) === 3600 ? ' These are the Goal-Driven defaults, 25 TPS in all split evenly across the groups for 1 hour (Run phases); change them to your goal.' : ''}</p>
									{formGroups.length > 1 && <TabList className="scenario-group-tabs" role="tablist" aria-label="Goal-driven groups" onKeyDown={handleTabKey}>{formGroups.map((group, index) => <button key={`goal-group-${index}`} id={`goal-group-tab-${index}`} aria-controls="goal-group-panel" type="button" className={`scenario-group-tab ${activeGroupIndex === index ? 'active' : ''}`} role="tab" aria-selected={activeGroupIndex === index} onClick={() => setStageGroupIndex(index)} tabIndex={(activeGroupIndex === index) ? 0 : -1}><strong>{group.name.trim() || `Group ${index + 1}`}</strong><span>{goalDrivenConfig.groups[goalDrivenGroupKey(index)]?.target_tps || 0} TPS</span></button>)}</TabList>}
									<div
										role={formGroups.length > 1 ? 'tabpanel' : undefined}
										id={formGroups.length > 1 ? 'goal-group-panel' : undefined}
										aria-labelledby={formGroups.length > 1 ? `goal-group-tab-${activeGroupIndex}` : undefined}
										className="settings-grid scenario-core-grid"
									>
										<label className="scenario-field" data-scenario-field="run.goal_target_tps"><span>Target TPS for {activeGroupLabel}</span><div className="stepped-ramp-unit-input"><input aria-label={`Target TPS for ${activeGroupLabel}`} className="settings-input" type="number" min={0.01} step="any" value={activeGoalDrivenDefinition.target_tps} onChange={event => updateGoalDriven({ target_tps: Number(event.target.value) })} /><span>TPS</span></div></label>
									</div>
									<div className="stepped-ramp-equation" aria-live="polite"><strong>{form.goal_config?.target_average_tps || 0} aggregate TPS</strong><span>Constant requested throughput for {formatModelTimeLabel(parseDurationToSeconds(form.duration))}</span></div>
								</div>
							</section>
							<section className="stepped-ramp-section" data-tab="composition" aria-labelledby="goal-demand-title" data-scenario-field="run.goal_art">
								<div className="stepped-ramp-number">2</div>
								<div className="stepped-ramp-section-body">
									<h5 id="goal-demand-title">Estimate adaptive demand</h5>
									<p>Use expected average response time (ART) to calculate a planning seed. Runtime VUsers still adapt within guardrails.</p>
									<div className="stepped-ramp-choice" role="radiogroup" tabIndex={-1} aria-label={`ART source for ${activeGroupLabel}`} onKeyDown={handleRadioKey}>
										<button type="button" role="radio" aria-checked={(goalArtModes[goalDrivenGroupKey(activeGroupIndex)] || activeGoalDrivenDefinition.art?.basis || 'manual') === 'manual'} tabIndex={(goalArtModes[goalDrivenGroupKey(activeGroupIndex)] || activeGoalDrivenDefinition.art?.basis || 'manual') === 'manual' ? 0 : -1} className={(goalArtModes[goalDrivenGroupKey(activeGroupIndex)] || activeGoalDrivenDefinition.art?.basis || 'manual') === 'manual' ? 'active' : ''} onClick={() => { const key = goalDrivenGroupKey(activeGroupIndex); setGoalArtModes(previous => ({ ...previous, [key]: 'manual' })); updateGoalDriven({ art: { basis: 'manual', art_ms: activeGoalDrivenDefinition.art?.art_ms || 400 } }) }}>Enter ART manually</button>
										<button type="button" role="radio" aria-checked={(goalArtModes[goalDrivenGroupKey(activeGroupIndex)] || activeGoalDrivenDefinition.art?.basis) === 'baseline'} tabIndex={(goalArtModes[goalDrivenGroupKey(activeGroupIndex)] || activeGoalDrivenDefinition.art?.basis) === 'baseline' ? 0 : -1} className={(goalArtModes[goalDrivenGroupKey(activeGroupIndex)] || activeGoalDrivenDefinition.art?.basis) === 'baseline' ? 'active' : ''} onClick={() => { setGoalArtModes(previous => ({ ...previous, [goalDrivenGroupKey(activeGroupIndex)]: 'baseline' })); if (activeGoalDrivenDefinition.art?.basis !== 'baseline') updateGoalDriven({ art: undefined }); if (goalBaselineTests.length === 0) void loadCompletedGoalBaselines() }}>Import completed baseline</button>
									</div>
									{(goalArtModes[goalDrivenGroupKey(activeGroupIndex)] || activeGoalDrivenDefinition.art?.basis || 'manual') === 'manual' ? (
										<div className="scenario-field stepped-ramp-primary-input"><div className="scenario-label-with-help"><label htmlFor="goal-art-ms-input">Average response time</label><InfoPopover label="About average response time (ART)" title="Average response time (ART)" triggerClassName="script-health-token script-info-badge" trigger={<BadgeIcon kind="info" />}><p>Target round-trip latency used with TPS under Little&apos;s Law (Concurrency ≈ TPS × ART) to size VUser headroom.</p></InfoPopover></div><div className="stepped-ramp-unit-input"><input id="goal-art-ms-input" aria-label={`Average response time for ${activeGroupLabel}`} className="settings-input" type="number" min={0.001} step="any" value={activeGoalDrivenDefinition.art ? ((goalArtUnits[goalDrivenGroupKey(activeGroupIndex)] || 'ms') === 's' ? activeGoalDrivenDefinition.art.art_ms / 1000 : activeGoalDrivenDefinition.art.art_ms) : ''} onChange={event => { const raw = Number(event.target.value); const artMs = (goalArtUnits[goalDrivenGroupKey(activeGroupIndex)] || 'ms') === 's' ? raw * 1000 : raw; updateGoalDriven({ art: { basis: 'manual', art_ms: artMs } }) }} /><select aria-label="ART unit" value={goalArtUnits[goalDrivenGroupKey(activeGroupIndex)] || 'ms'} onChange={event => setGoalArtUnits(previous => ({ ...previous, [goalDrivenGroupKey(activeGroupIndex)]: event.target.value as 'ms' | 's' }))}><option value="ms">ms</option><option value="s">seconds</option></select></div></div>
									) : (
										<div className="goal-driven-baseline-picker">
											<label className="scenario-field"><span>Completed baseline run</span><select aria-label="Completed baseline run" className="settings-input" value={goalBaselineId} onChange={event => void selectGoalBaseline(event.target.value)}><option value="">Choose a completed run</option>{goalBaselineTests.map(test => <option key={test.id} value={test.id}>{test.name} · {test.id}</option>)}</select><small>{goalBaselineTests.length} completed run{goalBaselineTests.length === 1 ? '' : 's'} available</small></label>
											{goalBaselineLoadingId && <small>Loading baseline response times…</small>}
											{goalSizingError && <div className="settings-error-inline" role="alert">{goalSizingError}</div>}
											{goalBaselineId && activeGoalDrivenDefinition.art?.basis !== 'baseline' && <div className="settings-error-inline">No baseline group matched this script ID or normalized group name. Enter ART manually for {activeGroupLabel}.</div>}
										</div>
									)}
									<div className="stepped-ramp-equation" aria-live="polite"><strong>{activeGoalDrivenDefinition.art ? `${activeGoalDrivenDefinition.target_tps} TPS × ${(activeGoalDrivenDefinition.art.art_ms / 1000).toLocaleString()}s = ${goalDrivenEstimatedVUsers[activeGroupIndex]} seed VUsers` : 'Seed sizing unavailable — set ART'}</strong><span>{goalSizingIncomplete ? 'Complete response-time inputs for every group to estimate total seed VUsers.' : `${totalGoalDrivenEstimatedVUsers} total estimated seed VUsers · planning metadata, not a promised runtime curve`}</span></div>
									<GoalCalibrationSettings
										goalConfig={form.goal_config}
										onChange={updateCalibrationGoalConfig}
										groups={goalCalibrationGroups}
										calibrate={calibrateGoalScript}
										identity={calibrationIdentity}
										isCurrentIdentity={isCurrentCalibrationIdentity}
										onApplyBounds={(min, max) => { updateGoalDrivenGuardrail('min_vusers', min); updateGoalDrivenGuardrail('max_vusers', max) }}
									/>
								</div>
							</section>
							<section className="stepped-ramp-section" data-tab="advanced" aria-labelledby="goal-guardrails-title" data-scenario-field="run.goal_guardrails">
								<div className="stepped-ramp-number">3</div>
								<div className="stepped-ramp-section-body">
									<h5 id="goal-guardrails-title">Guardrails &amp; protection</h5>
									<p>Bound adaptive demand and optionally stop after a sustained SLA breach.</p>
									<div className="settings-grid scenario-core-grid">
										<label className="scenario-field"><span>Min VUsers</span><input className="settings-input" type="number" min={1} value={form.goal_config?.min_vusers ?? totalGoalDrivenEstimatedVUsers} onChange={event => updateGoalDrivenGuardrail('min_vusers', Number(event.target.value))} /></label>
										<label className="scenario-field"><span>Max VUsers</span><input className="settings-input" type="number" min={1} value={form.goal_config?.max_vusers ?? Math.max(2, totalGoalDrivenEstimatedVUsers * 2)} onChange={event => updateGoalDrivenGuardrail('max_vusers', Number(event.target.value))} /></label>
										<label className="scenario-field"><span>P95 latency ceiling</span><div className="stepped-ramp-unit-input"><input className="settings-input" type="number" min={0} step="any" value={form.goal_config?.p95_latency_ms ?? ''} onChange={event => updateGoalDrivenGuardrail('p95_latency_ms', event.target.value === '' ? undefined : Number(event.target.value))} /><span>ms</span></div></label>
										<label className="scenario-field"><span>Max error rate</span><div className="stepped-ramp-unit-input"><input className="settings-input" type="number" min={0} max={100} step="any" aria-label="Max error rate" aria-describedby="goal-max-error-help" value={form.goal_config?.max_error_pct ?? ''} onChange={event => updateGoalDrivenGuardrail('max_error_pct', event.target.value === '' ? undefined : Number(event.target.value))} /><span>%</span></div><small id="goal-max-error-help">Above it the run is in breach; it stops only if Stop on sustained guardrail breach is on. Protect the run below stops any run on errors.</small></label>
										<DurationField className="scenario-field" label="Breach window" value={form.goal_config?.sla_breach_window || '1m'} compact onChange={value => updateGoalDrivenGuardrail('sla_breach_window', value)} />
									</div>
									<label className="stepped-ramp-toggle"><input type="checkbox" checked={Boolean(form.goal_config?.stop_on_sla_breach)} onChange={event => updateGoalDrivenGuardrail('stop_on_sla_breach', event.target.checked)} /><span><strong>Stop on sustained guardrail breach</strong><small>Stop only after the configured breach window.</small></span></label>
									<div className="goal-driven-advanced"><h6>Advanced guardrails</h6><CreateTestGoalSettings advancedOnly protocols={groupProtocols} goalConfig={goalConfigFromForm(form)} onGoalConfigChange={updateGoalDrivenGuardrail} /></div>
								</div>
							</section>
							{renderGuidedScenarioExtras()}
							<p className="scenario-assignment-copy secondary">Changes apply immediately. Review the total demand and duration in the preview, then continue.</p>
						</div>
						</>
				) : isGuidedClosedVUser ? (
					<>
						<div className="stepped-ramp-worksheet closed-vuser-worksheet" data-settings-tab={scenarioSettingsSection}>
							{(scenarioSettingsSection === 'composition' || scenarioSettingsSection === 'phases') && (
							<div className="stepped-ramp-heading">
								<span>Guided worksheet</span>
								<h4>Closed VUser setup</h4>
								<p>Ramp continuously to a fixed load, measure steady-state performance, and optionally ramp down before the run ends.</p>
							</div>
							)}
							<section className="stepped-ramp-section" data-tab="composition" aria-labelledby="closed-target-title">
								<div className="stepped-ramp-number">1</div>
								<div className="stepped-ramp-section-body">
									<h5 id="closed-target-title">Target load</h5>
									<p>Choose the peak load and whether the same profile applies to every group.</p>
									<div className="stepped-ramp-scope" role="radiogroup" tabIndex={-1} aria-label="Apply Closed VUser profile to" data-scenario-field="run.profile_scope" onKeyDown={handleRadioKey}>
										<button type="button" role="radio" aria-checked={closedVUserConfig.scope === 'scenario'} tabIndex={closedVUserConfig.scope === 'scenario' ? 0 : -1} className={closedVUserConfig.scope === 'scenario' ? 'active' : ''} onClick={() => updateClosedVUser(undefined, 'scenario')}><strong>Each group (same profile)</strong><span>Repeat this profile for every group</span></button>
										<button type="button" role="radio" aria-checked={closedVUserConfig.scope === 'group'} tabIndex={closedVUserConfig.scope === 'group' ? 0 : -1} className={closedVUserConfig.scope === 'group' ? 'active' : ''} onClick={() => updateClosedVUser(undefined, 'group')}><strong>Configure each group</strong><span>Set independent peaks and phase lengths</span></button>
									</div>
									{closedVUserConfig.scope === 'group' && formGroups.length > 1 && <TabList className="scenario-group-tabs" role="tablist" aria-label="Closed VUser groups" onKeyDown={handleTabKey}>{formGroups.map((group, index) => <button key={`${group.script_id}-${index}-closed`} id={`closed-vuser-tab-${index}`} aria-controls="closed-vuser-group-panel" type="button" className={`scenario-group-tab ${activeGroupIndex === index ? 'active' : ''}`} role="tab" aria-selected={activeGroupIndex === index} onClick={() => setStageGroupIndex(index)} tabIndex={(activeGroupIndex === index) ? 0 : -1}><strong>{group.name.trim() || `Group ${index + 1}`}</strong><span>{group.vusers} peak VUsers</span></button>)}</TabList>}
									<div
										role={closedVUserConfig.scope === 'group' && formGroups.length > 1 ? 'tabpanel' : undefined}
										id={closedVUserConfig.scope === 'group' && formGroups.length > 1 ? 'closed-vuser-group-panel' : undefined}
										aria-labelledby={closedVUserConfig.scope === 'group' && formGroups.length > 1 ? `closed-vuser-tab-${activeGroupIndex}` : undefined}
									>
										<label className="scenario-field stepped-ramp-primary-input" data-scenario-field="group.vusers">
											<span>Peak VUsers</span>
												<div className="stepped-ramp-unit-input"><IntegerField label="Peak VUsers" unit="VUsers" min={1} max={closedVUserPeakMax} value={activeClosedVUserDefinition.peak_vusers} onCommit={peak => updateClosedVUser({ peak_vusers: peak })} /></div>
										</label>
										{closedVUserConfig.scope === 'group' && guidedObserverNote}
									</div>
								</div>
							</section>
							<section className="stepped-ramp-section" data-tab="phases" aria-labelledby="closed-phases-title">
								<div className="stepped-ramp-number">2</div>
								<div className="stepped-ramp-section-body">
									<h5 id="closed-phases-title">Run phases</h5>
									<p>Ramp-up is continuous. Sustained time begins after the peak is reached.</p>
									<div className="stepped-ramp-fields three">
										<DurationField className="scenario-field" dataScenarioField="run.ramp_up" label="Ramp-up" value={activeClosedVUserDefinition.ramp_up} compact onChange={value => updateClosedVUser({ ramp_up: value })} />
										<DurationField className="scenario-field" dataScenarioField="run.sustain" label="Sustained load" value={activeClosedVUserDefinition.sustain} compact onChange={value => updateClosedVUser({ sustain: value })} />
										<DurationField className="scenario-field" dataScenarioField="run.ramp_down" label="Ramp-down" value={activeClosedVUserDefinition.ramp_down} compact disabled={!activeClosedVUserDefinition.ramp_down_enabled} onChange={value => updateClosedVUser({ ramp_down: value })} />
									</div>
									<label className="stepped-ramp-toggle closed-vuser-ramp-toggle" data-scenario-field="run.ramp_down_enabled"><input type="checkbox" checked={activeClosedVUserDefinition.ramp_down_enabled} onChange={event => toggleClosedVUserRampDown(event.target.checked)} /><span><strong>Ramp down before stopping</strong><small>Continuously return this group to zero VUsers.</small></span></label>
									{activeClosedVUserPlan.error ? <div className="settings-error-inline">{activeClosedVUserPlan.error}</div> : <div className="stepped-ramp-equation" aria-live="polite"><strong>{activeClosedVUserDefinition.peak_vusers} peak VUsers · {formatModelTimeLabel(activeClosedVUserPlan.totalSeconds)} total</strong><span>{formatModelTimeLabel(activeClosedVUserPlan.rampUpSeconds)} ramp-up · {formatModelTimeLabel(activeClosedVUserPlan.sustainSeconds)} sustained{activeClosedVUserPlan.rampDownSeconds > 0 ? ` · ${formatModelTimeLabel(activeClosedVUserPlan.rampDownSeconds)} ramp-down` : ' · immediate stop'}</span></div>}
								</div>
							</section>
							{renderGuidedScenarioExtras()}
							{(scenarioSettingsSection === 'composition' || scenarioSettingsSection === 'phases') && (
							<p className="scenario-assignment-copy secondary">Changes apply immediately. Review the total demand and duration in the preview, then continue.</p>
							)}
						</div>
					</>
				) : isSteppedRamp ? (
					<div className="stepped-ramp-worksheet" data-settings-tab={scenarioSettingsSection}>
						{(scenarioSettingsSection === 'composition' || scenarioSettingsSection === 'stages') && (
						<div className="stepped-ramp-heading">
							<span>Guided worksheet</span>
							<h4>Stepped Ramp setup</h4>
							<p>Define equal-duration load levels to compare throughput, latency, and errors as demand increases.</p>
						</div>
						)}
						<section className="stepped-ramp-section" data-tab="composition" aria-labelledby="stepped-range-title">
							<div className="stepped-ramp-number">1</div>
							<div className="stepped-ramp-section-body">
								<h5 id="stepped-range-title">Load range</h5>
								<p>Set the initial and final load levels. Run phases controls total duration.</p>
								{steppedRampConfig.scope === 'group' && guidedObserverNote}
								<div className="stepped-ramp-fields three">
									<label className="scenario-field" data-scenario-field="run.stepped_start_vusers"><span>Starting load level</span><div className="stepped-ramp-unit-input"><input className="settings-input" type="number" min={0} value={activeSteppedRampDefinition.start_vusers} onChange={event => updateSteppedRamp({ start_vusers: Math.max(0, Number(event.target.value) || 0) })} /><span>VUsers</span></div></label>
									<label className="scenario-field" data-scenario-field="run.stepped_end_vusers"><span>Ending load level</span><div className="stepped-ramp-unit-input"><input className="settings-input" type="number" min={1} value={activeSteppedRampDefinition.end_vusers} onChange={event => updateSteppedRamp({ end_vusers: Math.max(0, Number(event.target.value) || 0) })} /><span>VUsers</span></div></label>
								</div>
							</div>
						</section>
						<section className="stepped-ramp-section" data-tab="stages" aria-labelledby="stepped-increments-title">
							<div className="stepped-ramp-number">2</div>
							<div className="stepped-ramp-section-body">
								<h5 id="stepped-increments-title">Create equal steps</h5>
								<p>Choose how to define the load increase. The final increment may be smaller when the range is uneven.</p>
								<div className="stepped-ramp-choice" role="radiogroup" tabIndex={-1} aria-label="Define ramp increments by" data-scenario-field="run.stepped_increment_by" onKeyDown={handleRadioKey}>
									<button type="button" role="radio" aria-checked={activeSteppedRampDefinition.increment_by === 'step_count'} tabIndex={activeSteppedRampDefinition.increment_by === 'step_count' ? 0 : -1} className={activeSteppedRampDefinition.increment_by === 'step_count' ? 'active' : ''} onClick={() => updateSteppedRamp({ increment_by: 'step_count' })}>Choose number of steps</button>
									<button type="button" role="radio" aria-checked={activeSteppedRampDefinition.increment_by === 'vusers_per_step'} tabIndex={activeSteppedRampDefinition.increment_by === 'vusers_per_step' ? 0 : -1} className={activeSteppedRampDefinition.increment_by === 'vusers_per_step' ? 'active' : ''} onClick={() => updateSteppedRamp({ increment_by: 'vusers_per_step' })}>Choose VUsers per step</button>
								</div>
								<label className="scenario-field stepped-ramp-primary-input" data-scenario-field="run.stepped_count_or_size">
									<span>{activeSteppedRampDefinition.increment_by === 'step_count' ? 'Number of steps' : 'VUsers per step'}</span>
									<input className="settings-input" type="number" min={1} max={activeSteppedRampDefinition.increment_by === 'step_count' ? Math.min(MAX_STEPPED_RAMP_STEPS, Math.max(1, activeSteppedRampDefinition.end_vusers - activeSteppedRampDefinition.start_vusers)) : undefined} value={activeSteppedRampDefinition.increment_by === 'step_count' ? activeSteppedRampDefinition.step_count || 1 : activeSteppedRampDefinition.vusers_per_step || 1} onChange={event => updateSteppedRamp(activeSteppedRampDefinition.increment_by === 'step_count' ? { step_count: Math.max(1, Number(event.target.value) || 1) } : { vusers_per_step: Math.max(1, Number(event.target.value) || 1) })} />
								</label>
								{activeSteppedRampPlan.error ? <div className="settings-error-inline">{activeSteppedRampPlan.error}</div> : (
									<div className="stepped-ramp-equation" aria-live="polite">
										<strong>{activeSteppedRampDefinition.start_vusers} → {activeSteppedRampDefinition.end_vusers} VUsers</strong>
										<span>{activeSteppedRampPlan.stages.length} steps · +{activeSteppedRampPlan.increment} VUsers per step · {formatTimeCompact(activeSteppedRampPlan.intervalSeconds)} each</span>
										{activeSteppedRampPlan.partialFinalStep && <em>Final step uses a smaller increment to land exactly on {activeSteppedRampDefinition.end_vusers} VUsers.</em>}
									</div>
								)}
							</div>
						</section>
						<section className="stepped-ramp-section" data-tab="stages" aria-labelledby="stepped-protect-title">
							<div className="stepped-ramp-number">3</div>
							<div className="stepped-ramp-section-body">
								<h5 id="stepped-protect-title">Apply the model</h5>
								<p>Choose whether the same step model applies to every group or each group is configured independently.</p>
								<div className="stepped-ramp-scope" role="radiogroup" tabIndex={-1} aria-label="Apply stepped ramp to" data-scenario-field="run.profile_scope" onKeyDown={handleRadioKey}>
									<button type="button" role="radio" aria-checked={steppedRampConfig.scope === 'scenario'} tabIndex={steppedRampConfig.scope === 'scenario' ? 0 : -1} className={steppedRampConfig.scope === 'scenario' ? 'active' : ''} onClick={() => updateSteppedRamp(undefined, 'scenario')}><strong>Each group (same profile)</strong><span>Apply the same ramp to every group</span></button>
									<button type="button" role="radio" aria-checked={steppedRampConfig.scope === 'group'} tabIndex={steppedRampConfig.scope === 'group' ? 0 : -1} className={steppedRampConfig.scope === 'group' ? 'active' : ''} onClick={() => updateSteppedRamp(undefined, 'group')}><strong>Configure each group</strong><span>Set a different ramp for each group</span></button>
								</div>
								{steppedRampConfig.scope === 'group' && formGroups.length > 1 && (
									<>
										<TabList className="scenario-group-tabs" role="tablist" aria-label="Stepped ramp groups" onKeyDown={handleTabKey}>{formGroups.map((group, index) => <button key={`${group.script_id}-${index}-ramp`} id={`stepped-ramp-tab-${index}`} aria-controls="stepped-ramp-group-panel" type="button" className={`scenario-group-tab ${activeGroupIndex === index ? 'active' : ''}`} role="tab" aria-selected={activeGroupIndex === index} onClick={() => setStageGroupIndex(index)} tabIndex={(activeGroupIndex === index) ? 0 : -1}><strong>{group.name.trim() || `Group ${index + 1}`}</strong><span>{group.vusers} peak VUsers</span></button>)}</TabList>
										<p role="tabpanel" id="stepped-ramp-group-panel" aria-labelledby={`stepped-ramp-tab-${activeGroupIndex}`} className="scenario-assignment-copy secondary">
											Editing {activeGroupLabel}: {activeSteppedRampDefinition.start_vusers} → {activeSteppedRampDefinition.end_vusers} VUsers ({activeSteppedRampDefinition.increment_by === 'step_count' ? `${activeSteppedRampDefinition.step_count || 1} steps` : `+${activeSteppedRampDefinition.vusers_per_step || 1} VUsers per step`}).
										</p>
									</>
								)}
							</div>
						</section>
						{renderGuidedScenarioExtras()}
						{(scenarioSettingsSection === 'composition' || scenarioSettingsSection === 'stages') && (
						<p className="scenario-assignment-copy secondary">Changes apply immediately. Review the total demand and duration in the preview, then continue.</p>
						)}
					</div>
				) : <>
          <div className="scenario-settings-section-panel">
          {scenarioSettingsSection === 'composition' && <>
		  <ScenarioCompositionTimeline
			duration={form.duration}
			groups={compositionTimelineGroups}
			onOffsetChange={(index, value) => updateScenarioGroup(index, { start_offset: value })}
            selectedGroupIndex={activeGroupIndex}
            onGroupSelect={setStageGroupIndex}
          >
            <div className="scenario-assignment-header">
              <div>
                <h4>Load per group</h4>
                <p>{form.traffic_profile?.mappings.length ? 'The traffic profile sets the load of each group it maps; other groups keep their own VUsers.' : form.scenario_mode === 'goal_oriented' ? 'Each group starts with these VUsers; the goal controller adds or removes VUsers to reach the throughput target.' : 'Set the VUser count and simple ramp for each script group participating in this scenario.'}</p>
              </div>
            </div>
            <div className="scenario-script-group-list scenario-load-group-panel">
                <div key={`${activeStageGroup.script_id || 'group'}-load-${activeGroupIndex}`} className="scenario-script-group-card">
                  <div className="scenario-script-group-title">
                    <strong>{activeGroupLabel}</strong>
                    <span className="scenario-assignment-copy secondary">{activeGroupScript?.name || 'Unassigned script'}</span>
                  </div>
                  <div className="settings-grid scenario-group-grid">
                    {activeStageGroup.deviceCount ? <div className="scenario-field" data-scenario-field="group.vusers"><span>VUsers</span><strong>{deviceCountText(activeStageGroup.deviceCount)}</strong><small>The device list sets this group’s VUsers: one per device. Change the list in the script, or in this group’s Appium runtime settings.</small></div> : activeProfileMapping ? <div className="scenario-field"><span>Profile peak</span><strong>{formatProfileLoad(activeProfileMapping.peak_target, form.traffic_profile?.runtime_target)}</strong><small>{form.traffic_profile?.runtime_target === 'tps' ? `Starts with ${activeStageGroup.vusers} VUsers; the controller adds or removes VUsers to follow the profile.` : 'The profile sets this group’s VUsers over time.'}</small></div> : form.scenario_mode === 'goal_oriented' ? <div className="scenario-field"><span>Starting VUsers</span><strong>{activeStageGroup.vusers} VUsers</strong><small>The goal controller adds or removes VUsers from here to reach the throughput target.</small></div> : <div className="scenario-field" data-scenario-field="group.vusers">
                      <label htmlFor="scenario-group-vusers-input">VUsers</label>
                      <div className="scenario-vuser-field">
                        <input
                          className="scenario-vuser-slider"
                          aria-label={`${activeGroupLabel} VUsers slider`}
                          aria-describedby={heldStagesNoteId}
                          type="range"
                          min={1}
                          max={frozenVUserSliderMax ?? naturalVUserSliderMax}
                          value={activeStageGroup.vusers}
                          onPointerDown={() => setFrozenVUserSliderMax(naturalVUserSliderMax)}
                          onPointerUp={releaseVUserSliderMax}
                          onPointerCancel={releaseVUserSliderMax}
                          onBlur={releaseVUserSliderMax}
                          onChange={event => updateActiveGroupVUsers(clampVUsersForRole(Number(event.target.value), activeStageGroup.role, activeGroupScript?.protocol, 1))}
                        />
                        <input
                          id="scenario-group-vusers-input"
                          className="settings-input"
                          aria-label={`${activeGroupLabel} VUsers`}
                          aria-describedby={heldStagesNoteId}
                          type="number"
                          min={1}
                          max={activeGroupVUserMax}
                          value={activeStageGroup.vusers}
                          onChange={event => updateActiveGroupVUsers(clampVUsersForRole(Number(event.target.value), activeStageGroup.role, activeGroupScript?.protocol, 1))}
                        />
                      </div>
                      {singleDeviceHoldsStages && <small id={heldStagesNoteId} role="note">{heldStagesNote}</small>}
                      {removeHeldStages}
					</div>}
                  </div>
                </div>
            </div>
          </ScenarioCompositionTimeline>
          {form.traffic_profile?.mappings.length ? (
            <TrafficProfileRunSettings
              profile={form.traffic_profile}
              goalConfig={form.scenario_mode === 'goal_oriented' ? goalConfigFromForm(form) : undefined}
              protocols={groupProtocols}
              onGoalConfigChange={(field, value) => setForm(previous => scenarioFormWithGoalField(previous, field, value))}
              onChangeProfile={() => setWizardStepAndRoute('source')}
              calibration={form.scenario_mode === 'goal_oriented' && form.traffic_profile.runtime_target === 'tps' ? (
                <GoalCalibrationSettings
                  goalConfig={form.goal_config}
                  onChange={updateCalibrationGoalConfig}
                  groups={goalCalibrationGroups}
                  calibrate={calibrateGoalScript}
                  identity={calibrationIdentity}
                  isCurrentIdentity={isCurrentCalibrationIdentity}
                  onApplyBounds={(min, max) => { updateGoalDrivenGuardrail('min_vusers', min); updateGoalDrivenGuardrail('max_vusers', max) }}
                  peakLabel="profile peak"
                />
              ) : undefined}
            />
          ) : form.scenario_mode === 'goal_oriented' && (
            <div className="scenario-subpanel">
              <div className="scenario-assignment-header">
                <div>
                  <h4>Goal controller</h4>
                  <p>Persist target envelope settings with this scenario draft.</p>
                </div>
              </div>
              <CreateTestGoalSettings
                protocols={groupProtocols}
                goalConfig={goalConfigFromForm(form)}
                onGoalConfigChange={(field, value) => setForm(previous => scenarioFormWithGoalField(previous, field, value))}
              />
            </div>
          )}
		  </>}
          {scenarioSettingsSection === 'phases' && <div className="scenario-subpanel">
            <div className="scenario-assignment-header"><div><h4>Run phases</h4><p>Set the run window and simple ramp timing. Use Ramp pattern when you need explicit load stages.</p></div></div>
            <div className="settings-grid scenario-core-grid">
              <DurationField className="scenario-field" dataScenarioField="run.duration" label="Duration" value={form.duration} disabled={form.termination_mode === 'iterations'} required showPresets onChange={value => {
                setForm(previous => ({ ...previous, duration: value }))
                setLoadModelValidation(null)
                setLoadModelValidationError('')
              }} />
              <DurationField className="scenario-field" dataScenarioField="run.start_delay" label="Start delay" value={form.start_delay} allowEmpty compact onChange={value => setForm(previous => ({ ...previous, start_delay: value }))} />
            </div>
            {formGroups.length > 1 && <label className="scenario-field" data-scenario-field="run.load_group">
              <span>Load group</span>
              <select className="settings-input" aria-label="Load group for run phases" value={activeGroupIndex} onChange={event => setStageGroupIndex(Number(event.target.value))}>
                {formGroups.map((group, index) => <option key={`${group.script_id || 'group'}-${index}`} value={index}>{group.name || `Group ${index + 1}`}</option>)}
              </select>
            </label>}
            <div className="settings-grid scenario-group-grid">
              <DurationField className="scenario-field" dataScenarioField="run.start_offset" label="Start offset" value={activeStageGroup.start_offset || ''} allowEmpty compact onChange={value => updateScenarioGroup(activeGroupIndex, { start_offset: value })} />
              <DurationField className="scenario-field" dataScenarioField="run.ramp_up" label="Ramp up" value={activeStageGroup.ramp_up} allowEmpty compact disabled={activeStageGroup.stages.length > 0 || singleDeviceHoldsStages || Boolean(activeProfileMapping)} describedBy={activeStageGroup.stages.length > 0 || singleDeviceHoldsStages || activeProfileMapping ? 'scenario-group-stages-note' : undefined} onChange={value => updateScenarioGroup(activeGroupIndex, { ramp_up: value })} />
              <DurationField className="scenario-field" dataScenarioField="run.ramp_down" label="Ramp down" value={activeStageGroup.ramp_down} allowEmpty compact disabled={activeStageGroup.stages.length > 0 || singleDeviceHoldsStages || Boolean(activeProfileMapping)} describedBy={activeStageGroup.stages.length > 0 || singleDeviceHoldsStages || activeProfileMapping ? 'scenario-group-stages-note' : undefined} onChange={value => updateScenarioGroup(activeGroupIndex, { ramp_down: value })} />
            </div>
            {singleDeviceHoldsStages && !activeProfileMapping && <p id="scenario-group-stages-note" className="scenario-assignment-copy secondary" role="note">{heldStagesNote}</p>}
            {!activeProfileMapping && removeHeldStages}
            {(activeStageGroup.stages.length > 0 || activeProfileMapping) && <p id="scenario-group-stages-note" className="scenario-assignment-copy secondary" role="note">{activeProfileMapping ? 'The traffic profile controls this group’s load changes.' : 'Explicit stages control this group’s load changes.'} Simple ramp timing is available when that pattern is removed.</p>}
          </div>}
          {scenarioSettingsSection === 'stages' && (
          <div className="scenario-subpanel">
            {formGroups.length > 1 && <label className="scenario-field" data-scenario-field="run.load_group">
              <span>Load group</span>
              <select className="settings-input" aria-label="Load group for advanced stages" value={activeGroupIndex} onChange={event => setStageGroupIndex(Number(event.target.value))}>
                {formGroups.map((group, index) => <option key={`${group.script_id || 'group'}-${index}`} value={index}>{group.name || `Group ${index + 1}`}</option>)}
              </select>
            </label>}
            {activeProfileMapping && (
              <div className="scenario-shape-guidance">
                <strong>{selectedShapeId === CSV_DRIVEN_SHAPE_ID ? 'Managed by CSV schedule' : 'Managed by production traffic profile'}</strong>
                <p>{activeProfileMapping.points.length.toLocaleString()} {form.traffic_profile?.runtime_target.toUpperCase()} target changes · peak {activeProfileMapping.peak_target}</p>
                <button type="button" className="btn btn-secondary" onClick={() => { setForm(previous => ({ ...previous, traffic_profile: undefined })); setSelectedShapeId('') }}>Remove profile</button>
              </div>
            )}
            <div hidden={Boolean(activeProfileMapping)}>
            <div className="scenario-assignment-header">
              <div>
                <h4>Ramp pattern</h4>
                <p>Use simple ramp timing in Run phases for common runs, or enable explicit stages when each interval needs its own VUser/TPS target.</p>
              </div>
              <div className="scenario-stage-actions">
                {removeHeldStages}
                {activeStageGroup.stages.length > 0 && (
                  <button type="button" className="btn btn-secondary" onClick={disableStages}>
                    Use simple ramp
                  </button>
                )}
                {!activeStageGroup.deviceCount && !activeStageGroup.singleDevice && <button type="button" className="btn btn-secondary" onClick={activeStageGroup.stages.length > 0 ? addStage : enableDefaultStages}>
                  {activeStageGroup.stages.length > 0 ? '+ Add stage' : 'Enable stages'}
                </button>}
              </div>
            </div>
            {selectedShape && !activeStageGroup.deviceCount && !activeStageGroup.singleDevice && (
              <p className="scenario-assignment-copy secondary">
                Regeneration uses the selected {selectedShape.support.name} shape plus {activeGroupLabel}'s current peak and scenario duration.
              </p>
            )}
            {activeStageGroup.stages.length > 0 ? (
              <div className="scenario-stage-list">
                <div className="scenario-stage-toolbar">
                  <span className={`scenario-stage-status ${activeStageTimeline.status}`}>{formatLoadModelDimension(activeStageTimeline.status)}</span>
                  {activeStageTimeline.message && <span>{activeStageTimeline.message}</span>}
                  {!activeStageGroup.deviceCount && <button type="button" className="btn btn-sm btn-ghost" onClick={enableDefaultStages}>
                    {selectedShape ? `Regenerate for ${selectedShape.support.name}` : 'Regenerate from simple ramp'}
                  </button>}
                </div>
                {activeStageGroup.stages.map((stage, index) => (
                  <div key={`${stage.name || 'stage'}-${index}`} className="scenario-stage-row" data-scenario-row-index={index}>
                    <input className="settings-input" data-scenario-field="run.stage_name" aria-label={`Stage ${index + 1} name`} value={stage.name || ''} onChange={event => updateStage(index, { name: event.target.value })} placeholder="Stage name" />
                    <select className="settings-input" data-scenario-field="run.stage_type" aria-label={`Stage ${index + 1} type`} value={stage.type} onChange={event => updateStage(index, { type: event.target.value as LoadStageType })}>
                      <option value="ramp_up">Ramp up</option>
                      <option value="hold">Hold</option>
                      <option value="ramp_down">Ramp down</option>
                    </select>
                    <div data-scenario-field="run.stage_duration">
                    <DurationField
                      ariaLabel={`Stage ${index + 1} duration`}
                      value={stage.duration}
                      compact
                      required
                      showValidation={false}
                      onChange={value => updateStage(index, { duration: value })}
                    />
                    </div>
                    <input
                      className="settings-input"
                      data-scenario-field="run.stage_target"
                      aria-label={`Stage ${index + 1} target VUsers`}
                      type="number"
                      min={0}
                      max={activeGroupVUserMax}
                      value={stage.target_vusers ?? ''}
                      onChange={event => updateStage(index, {
                        target_vusers: event.target.value === ''
                          ? undefined
                          : clampVUsersForRole(Number(event.target.value), activeStageGroup.role, activeGroupScript?.protocol),
                      })}
                      placeholder="Target VUsers"
                    />
                    <input className="settings-input" data-scenario-field="run.stage_target" aria-label={`Stage ${index + 1} target TPS`} type="number" min={0} value={stage.target_tps ?? ''} onChange={event => updateStage(index, { target_tps: event.target.value === '' ? undefined : Number(event.target.value) })} placeholder="Target TPS" />
                    <div className="scenario-stage-row-actions">
                      <button type="button" className="btn btn-sm btn-ghost" aria-label={`Duplicate stage ${index + 1}`} onClick={() => duplicateStage(index)}>Duplicate</button>
                      <button type="button" className="btn btn-sm btn-ghost" aria-label={`Remove stage ${index + 1}`} onClick={() => removeStage(index)}>Remove</button>
                    </div>
                  </div>
                ))}
                <p className="scenario-assignment-copy secondary">Peak staged VUsers: {maxStageVUsers(activeStageGroup.stages) || 0}. Validation will reject stages missing duration plus either VUsers or TPS.</p>
              </div>
            ) : (
              <p className="scenario-assignment-copy secondary">{activeStageGroup.deviceCount ? `This group has a device list (${deviceCountText(activeStageGroup.deviceCount)}): it runs one VUser per device from start to end, so it takes no stages.` : singleDeviceHoldsStages ? heldStagesNote : activeStageGroup.singleDevice ? SINGLE_DEVICE_STAGES_NOTE : 'Simple ramp is active for this group. Enable advanced stages to define stair-step intervals and per-step VUser/TPS targets.'}</p>
            )}
            </div>
          </div>
		  )}
            {scenarioSettingsSection === 'advanced' && <>
              {renderProtectRun()}
              {renderPreRunAssurance()}
              {renderJointEvidence()}
              {renderTelemetryPolicy()}
              <TransactionResponseTimeSLASettings
                key={`${activeProjectId || ''}:${scenarioDraftGenerationRef.current}:${editingId || 'new'}`}
                defaultMs={slaDefaultMs}
                groups={slaGroupOptions}
                draftScope={`${activeProjectId}:${editingId || 'new-scenario'}`}
                scenarioRuntimeSettings={runtimeSettingsFromForm(form)}
                onScenarioRuntimeSettingsChange={applyScenarioDefaultRuntime}
                onGroupRuntimeSettingsChange={updateGroupRuntime}
                draftState={slaDraftState}
                onDraftStateChange={setSlaDraftState}
                onDefaultChange={value => setForm(previous => scenarioFormWithGoalField(previous, 'transaction_response_time_sla_ms', value))}
                onGroupOverrideChange={(index, value) => updateScenarioGroup(index, { transactionResponseTimeSlaMs: value })}
                onValidationChange={setSlaPanelValidationError}
              />
              {renderMetricSlaEditor()}
            </>}
          </div>
						</>}
            </>)}
            {runSettingsTab === 'runtime' && (() => {
              const runtimeScopeControl = (
                <label className="scenario-field" data-scenario-field="run.runtime_scope">
                  <span>Runtime scope</span>
                  <select
                    aria-label="Runtime scope"
                    className="settings-input"
                    value={runtimeScope === 'defaults' ? 'defaults' : String(runtimeGroupIndex)}
                    onChange={event => {
                      setRuntimeScope(event.target.value)
                      if (event.target.value !== 'defaults') setRuntimeGroupIndex(Number(event.target.value))
                    }}
                  >
                    <option value="defaults">Scenario defaults</option>
                    {formGroups.map((group, index) => (
                      <option key={index} value={index}>{runtimeScopeGroupOptionLabel(group.name || `Group ${index + 1}`, group.runtimeSettings)}</option>
                    ))}
                  </select>
                </label>
              )
              return (
              /* Distinct keys: the group and defaults editors never share state (an open apply panel, a tab). */
              <LazyLoadBoundary title="The runtime settings editor could not be loaded.">
                <Suspense fallback={<LoadingState what="runtime settings" inline />}>
                  <RuntimeCompanionRailContext.Provider value={true}>
                  {runtimeScope !== 'defaults' ? <RuntimeSettingsGroupEditor
                    key="group-overrides"
                    hideGroupSelector
                    compactChrome
                    scopeSelectorControl={runtimeScopeControl}
                    onActiveViewChange={handleRuntimeActiveViewChange}
                    title={`Runtime overrides · ${formGroups[runtimeGroupIndex]?.name || `Group ${runtimeGroupIndex + 1}`}`}
                    draftScope={`${activeProjectId}:${editingId || 'new-scenario'}`}
                    groups={runtimeEditorGroups}
                    focusedIndex={runtimeGroupIndex}
                    onFocusChange={setRuntimeGroupIndex}
                    scenarioDefault={runtimeOverrideRowFromDraft(runtimeSettingsFromForm(form)) as RuntimeSettingsOverride | undefined}
                    legacyScenarioBlanketMs={slaDefaultMs}
                    legacyGroupBlanketMs={formGroups[runtimeGroupIndex]?.transactionResponseTimeSlaMs}
                    engineDefaults={engineDefaults}
                    overrides={formGroups.map(group => group.runtimeSettings)}
                    onChange={updateGroupRuntime}
                    onApplyToGroups={applyRuntimeToGroups}
                    onValidationChange={setRuntimeTabValidationError}
                  /> : <RuntimeSettingsGroupEditor
                    key="scenario-defaults"
                    compactChrome
                    scopeSelectorControl={runtimeScopeControl}
                    onActiveViewChange={handleRuntimeActiveViewChange}
                    draftScope={`${activeProjectId}:${editingId || 'new-scenario'}:defaults`}
                    title="Scenario runtime defaults"
                    overrideLabel="Scenario default"
                    description="These defaults apply to every script group unless that group overrides them. Choose a group in Runtime scope to inspect effective values and reset overrides. Unset fields inherit the script and engine defaults."
                    hideApplyPanel
                    groups={[{ name: 'Scenario defaults', scriptId: editingId || 'scenario-defaults' }]}
                    memberGroups={runtimeEditorGroups}
                    legacyScenarioBlanketMs={slaDefaultMs}
                    focusedIndex={0}
                    onFocusChange={() => {}}
                    engineDefaults={engineDefaults}
                    applicableProtocols={scenarioDefaultProtocols}
                    scopeUsesWebSocketSteps={scenarioUsesWebSocketSteps}
                    overrides={[runtimeSettingsFromForm(form)]}
                    onChange={(_, next) => applyScenarioDefaultRuntime(next)}
                    onApplyToGroups={() => {}}
                    onValidationChange={setRuntimeTabValidationError}
                  />}
                  </RuntimeCompanionRailContext.Provider>
                </Suspense>
              </LazyLoadBoundary>
              )
            })()}
            {runSettingsTab === 'parameters' && (
              <LazyLoadBoundary title="Parameters could not be loaded.">
                <Suspense fallback={<LoadingState what="parameters" inline />}>
                  <InputsPanel
                    projectId={activeProjectId}
                    layer="scenario"
                    sections="parameters"
                    inherited={scenarioInputs.data}
                    inheritedLoading={scenarioInputs.loading}
                    inheritedError={scenarioInputs.error}
                    onRetryInherited={scenarioInputs.retry}
                    bindings={[]}
                    parameterOverrides={scenarioParameterOverrides}
                    onParameterOverridesChange={updateScenarioParameterOverrides}
                    scripts={scripts.filter(script => formGroups.some(group => group.script_id === script.id))}
                    capabilities={{ editBindings: false, tableChoices: [], editParameters: canManageTests }}
                    canManageDataPools={canManageDataPools}
                    canImportRows={canManageDataPools}
                    issues={scenarioIssues}
                    onOpenData={openDataStep}
                  />
                </Suspense>
              </LazyLoadBoundary>
            )}
            {runSettingsTab === 'infrastructure' && (
              <div className="scenario-subpanel">
            <div className="scenario-assignment-header">
              <div>
                <h4>Controller / generator assignment</h4>
                <p>Use automatic placement, host pinning, capability labels, or weighted regions and load zones for the scenario default.</p>
              </div>
              {estimateLoading && <span className="scenario-assignment-status">Estimating…</span>}
            </div>
            {draftEstimate?.footprint && (
              <div className="scenario-assignment-footprint">
                <div className="scenario-assignment-metric"><span>Footprint</span><strong>{draftEstimate.footprint.total_vusers} VUsers</strong><small>{draftEstimate.footprint.duration}</small></div>
                <div className="scenario-assignment-metric"><span>Complexity</span><strong>{draftEstimate.footprint.complexity_score.toFixed(2)}</strong><small>derived from current script mix</small></div>
                <div className="scenario-assignment-metric"><span>Estimated load</span><strong>{formatEstimate(draftEstimate.footprint.estimated_cpu_cores)} CPU</strong><small>{Math.round(draftEstimate.footprint.estimated_memory_mb)} MB / {Math.round(draftEstimate.footprint.estimated_network_mbps)} Mbps</small></div>
              </div>
            )}
            {assignmentRecommendation?.summary && <p className="scenario-assignment-copy">{assignmentRecommendation.summary}</p>}
            <div className="scenario-root-placement-editor">
              <GroupPlacementEditor
                assignment={rootAssignment}
                onChange={updateRootAssignment}
                availableTargets={availableTargets}
                generatorInventory={generatorInventory}
                availableLabels={availableLabels}
                allowInherit={false}
                scope="scenario"
              />
            </div>
            {rootAssignment.mode === 'auto' && <ConfiguredGeneratorChips targets={availableTargets} inventory={generatorInventory} rowClassName="scenario-assignment-chip-row" chipClassName="scenario-assignment-chip" labelClassName="scenario-assignment-chip-label" />}
            {estimateError && <div className="settings-error-inline">{estimateError}</div>}
            {assignmentRecommendation?.warnings && assignmentRecommendation.warnings.length > 0 && (
              <div className="scenario-assignment-warnings">{assignmentRecommendation.warnings.map(warning => <p key={warning}>{warning}</p>)}</div>
            )}
            <div className="scenario-group-placement-panel">
              <div className="scenario-assignment-header compact">
                <div>
                  <h4>Per-group generator placement</h4>
                  <p>Groups inherit the scenario default unless they explicitly use automatic placement, host pinning, or a required capability.</p>
                </div>
              </div>
              <div className="scenario-group-placement-list">
                {formGroups.map((group, index) => {
                  const script = findScriptById(scriptsById, group.script_id)
                  const inheritsPlacement = isGroupPlacementInherited(group.assignment)
                  const collapsible = formGroups.length > 1 && inheritsPlacement
                  const isExpanded = !collapsible || expandedPlacementGroups.has(index)
                  const panelId = `scenario-group-placement-editor-${index}`
                  const togglePlacementExpanded = () => setExpandedPlacementGroups(previous => {
                    const next = new Set(previous)
                    if (next.has(index)) next.delete(index)
                    else next.add(index)
                    return next
                  })
                  return (
                    <div key={`${group.script_id}-${index}`} className="scenario-group-placement-item">
                      <div className="scenario-group-placement-title">
                        <strong>{group.name || script?.name || `Group ${index + 1}`}</strong>
                        <span>{script?.protocol || 'script'} · {group.deviceCount ? deviceCountText(group.deviceCount) : `${group.vusers} VUsers`}</span>
                      </div>
                      <div className="scenario-group-placement-body">
                        {collapsible && (
                          <div className={isExpanded ? 'scenario-group-placement-actions' : 'scenario-group-placement-collapsed'}>
                            {!isExpanded && <span>Inherits scenario placement</span>}
                            <button
                              type="button"
                              className={isExpanded ? 'btn btn-sm btn-ghost' : 'btn btn-sm btn-secondary'}
                              aria-expanded={isExpanded}
                              aria-controls={panelId}
                              onClick={togglePlacementExpanded}
                            >
                              {isExpanded ? 'Collapse default' : 'Customize'}
                            </button>
                          </div>
                        )}
                        {isExpanded && (
                          <div className="scenario-group-placement-editor-wrap" id={panelId}>
                            <GroupPlacementEditor
                              assignment={group.assignment}
                              onChange={assignment => {
                                if (formGroups.length > 1 && isGroupPlacementInherited(assignment)) {
                                  setExpandedPlacementGroups(previous => {
                                    if (previous.has(index)) return previous
                                    const next = new Set(previous)
                                    next.add(index)
                                    return next
                                  })
                                }
                                updateScenarioGroup(index, { assignment })
                              }}
                              availableTargets={availableTargets}
                              generatorInventory={generatorInventory}
                              availableLabels={availableLabels}
                              protocol={script?.protocol}
                              compact
                              scope="group"
                            />
                          </div>
                        )}
                      </div>
                    </div>
                  )
                })}
              </div>
            </div>
              </div>
            )}
          </div>}
        </section>
      )
    }

    if (wizardStep === 'data') {
      return (
        <section className="scenario-wizard-panel scenario-data-editor">
          <div className="scenario-wizard-panel-header">
            <h4 id="scenario-data-step-heading" tabIndex={-1}>Test data</h4>
            <p>The data this scenario's scripts read. Data is set up in each script.</p>
          </div>
          {scenarioGroupNameError && (
            <Notice tone="warning" action={<button type="button" className="btn btn-sm btn-secondary" onClick={openScriptComposition}>Rename groups</button>}>
              {scenarioGroupNameError} Duplicate groups are labeled with (#position) until renamed.
            </Notice>
          )}
          {renderScenarioDataReview(true)}
        </section>
      )
    }

    return (
      <section className="scenario-wizard-panel">
        <div className="scenario-wizard-panel-header">
          <div>
            <h4>Review and validate</h4>
            <p>Validate modeled demand, capacity, data fit, and generator placement before saving.</p>
          </div>
          <button type="button" className="btn btn-secondary" data-scenario-field="review.validate_load_model" onClick={validateLoadModel} disabled={sourcePending || savePending || loadModelValidationLoading || Boolean(blockingStageTimelineMessage || goalDrivenBlockingMessage || slaEditorError || observerEnvelopeError || aggregateEnvelopeError || assignmentValidationError)}>
            {loadModelValidationLoading ? 'Validating…' : 'Validate load model'}
          </button>
        </div>
        <div className="scenario-name-prompt" data-scenario-field="review.scenario_name">
          <FormField className="scenario-field" label="Scenario name" htmlFor="scenario-review-name" hint="Validate load model is optional before saving unless you want capacity and feasibility checks first.">
            <input id="scenario-review-name" className="settings-input" value={form.name} placeholder="Scenario name" aria-label="Scenario name" aria-describedby={nameTakenBy ? 'scenario-review-name-taken' : undefined} onChange={event => setForm({ ...form, name: event.target.value })} />
          </FormField>
          {nameTakenBy && <small id="scenario-review-name-taken" className="scenario-field-warning">Another scenario here is already named {nameTakenBy.name}{nameTakenBy.ref_key ? ` (${nameTakenBy.ref_key})` : ''}. Give this one a different name to tell them apart.</small>}
        </div>
        {applicationContext?.activeApplication && (
          <div className="scenario-field scenario-review-release" data-scenario-field="review.release">
            <label className="scenario-field">
              <span>Release</span>
              <select className="settings-input" value={!canCreateReleasesAllowed && scenarioReleaseId === '__new__' ? scenarioReleaseLoadedRef.current : scenarioReleaseId} onChange={event => setScenarioReleaseId(event.target.value)}>
                <option value="">No release</option>
                {applicationContext.releases.filter(release => !release.archived_at || release.id === scenarioReleaseId).map(release => <option key={release.id} value={release.id}>{release.name}</option>)}
                {canCreateReleasesAllowed && <option value="__new__">+ Add new release…</option>}
              </select>
            </label>
            {canCreateReleasesAllowed && scenarioReleaseId === '__new__' && (
              <div className="scenario-release-add">
                <input className="settings-input" aria-label="New release name" value={newScenarioReleaseName} onChange={event => setNewScenarioReleaseName(event.target.value)} placeholder="New release name" />
                <button type="button" className="btn btn-sm btn-secondary" disabled={scenarioReleaseCreating || !newScenarioReleaseName.trim()} onClick={() => void addScenarioRelease()}>Add</button>
              </div>
            )}
          </div>
        )}
        {blockedScriptGroups.length > 0 && <div className="scenario-source-pending" role="status"><strong>Script review required</strong>{blockedScriptGroups.map((group, index) => <p key={index}>{group.name}: {scriptReadiness.get(group.script_id)?.summary} <button className="btn btn-sm btn-secondary" disabled={!canManageScripts} title={!canManageScripts ? 'Script editing requires script-management permission. Ask a project administrator to review or update this script.' : undefined} onClick={() => startScriptDetour({ scriptId: group.script_id })}>Review script</button></p>)}</div>}
        {renderReviewSummaryGrid()}
        {renderRuntimePlacementSummary(true, 'h4')}
        <LazyLoadBoundary title="Readiness checks could not be loaded.">
          <Suspense fallback={<LoadingState what="readiness checks" inline />}>
            <NewTestReadiness headingLevel="h4" projectId={activeProjectId || ''} scenario={reviewReadinessScenario} inputsStepLabel="Data" compact />
          </Suspense>
        </LazyLoadBoundary>
        {renderReviewGroupsTable()}
        {loadModelValidationError && <div className="settings-error-inline" role="alert"><strong>Validation failed. </strong>{loadModelValidationError}</div>}
        {!loadModelValidation && scenarioValidationStaleMessage && (
          <div className="scenario-source-pending scenario-validation-stale-notice" role="status">
            {scenarioValidationStaleMessage}
          </div>
        )}
        {onCreateTestFromScenario && reviewLaunchBlockers.length > 0 && !savePending && (
          <div id="scenario-review-blockers" className="scenario-review-blockers" role="status">
            <strong>Before configuring a run:</strong>
            <ul>
              {reviewLaunchBlockers.map((item, index) => (
                <li key={`${index}:${item.message}`} className="scenario-review-blocker-row">
                  <span>{item.message}</span>
                  <button type="button" className="btn btn-sm btn-ghost scenario-review-blocker-fix" onClick={() => jumpToReviewBlocker(item.target)}>
                    {item.fixLabel}
                  </button>
                </li>
              ))}
            </ul>
          </div>
        )}
        {loadModelValidation ? (
          <div className="scenario-load-validation">
            <div className={`scenario-load-validation-summary ${getLoadModelStatusClass(loadModelValidation.status)}`}>
              <strong>{formatLoadModelDimension(loadModelValidation.status)}</strong>
              <span>{loadModelValidation.total_vusers} VUsers{loadModelValidation.peak_target_tps ? ` · ${loadModelValidation.peak_target_tps} TPS peak` : ''}</span>
            </div>
            <div className="scenario-load-validation-items">
              {loadModelValidation.items.map((item, index) => (
                <div key={`${item.dimension}-${item.group || 'all'}-${index}`} className="scenario-load-validation-item">
                  <span className={`scenario-load-status ${getLoadModelStatusClass(item.status)}`}>{formatLoadModelDimension(item.status)}</span>
                  <div><strong>{formatLoadModelDimension(item.dimension)}{item.group ? ` · ${item.group}` : ''}</strong><p>{item.summary}</p></div>
                </div>
              ))}
            </div>
          </div>
        ) : (
          <p className="scenario-assignment-copy secondary">{loadModelValidationError ? 'Resolve the reported issues, then validate again.' : 'Run validation to check demand, capacity, data fit, and generator placement.'}</p>
        )}
      </section>
    )
  }

  const reviewReadinessScenario = useMemo(() => ({
    id: editingId || 'authoring-draft',
    updated_at: editingBaselineUpdatedAtRef.current || '',
    scripts: formGroups.map((group, order) => ({
      order,
      name: group.name,
      script_id: group.script_id,
      script_version: findScriptById(scriptsById, group.script_id)?.version,
      vusers: group.vusers,
      transaction_response_time_sla_ms: group.transactionResponseTimeSlaMs,
      ...(group.parameterOverrides ? { parameter_overrides: group.parameterOverrides } : {}),
      runtime_settings: group.runtimeSettings ? buildRuntimeSettingsPayload(group.runtimeSettings) as StoredScenario['scripts'][number]['runtime_settings'] : undefined,
    })),
    data_pools: [],
    runtime_settings: form.runtime_settings,
  }), [editingId, form.runtime_settings, formGroups, scriptsById])

  // The read-only data review: in the builder it links to the script editor
  // detour and opens Test data in place; in Inspect it links out.
  const renderScenarioDataReview = (inBuilder: boolean) => (
    <LazyLoadBoundary title="Test data could not be loaded.">
      <Suspense fallback={<LoadingState what="test data" inline />}>
        <ScenarioDataReview
          check={{ data: scenarioCheckOwnData, loading: scenarioCheck.loading, error: scenarioCheck.error, retry: scenarioCheck.retry }}
          scriptGroupCount={formGroups.filter(group => group.script_id.trim()).length}
          scriptsById={scenarioScriptDetails.scriptsById}
          unavailableScripts={scenarioScriptDetails.unavailable}
          pools={dataPoolsState.pools}
          poolsLoaded={dataPoolsState.loaded}
          projectTables={scenarioProjectTables.tables}
          permissions={{ canManageScripts, canManageDataPools, canManageTests }}
          links={inBuilder
            ? {
                onEditScript: target => startScriptDetour({ scriptId: target.scriptId, dataSource: target.dataSource }),
                onOpenTestData: target => setScenarioTestDataDialog(target),
                onEditParameters: openParametersTab,
              }
            : {
                scriptHref: target => scriptEditorHref(target.scriptId, activeProjectId || '', { dataSource: target.dataSource }),
                onOpenTestData: target => setScenarioTestDataDialog(target),
              }}
          refreshKey={scenarioDataRefresh}
          onRefresh={refreshScenarioData}
          {...(inBuilder ? { onGoToStart: openScriptComposition } : {})}
        />
      </Suspense>
    </LazyLoadBoundary>
  )

  // Metric SLAs sit with the transaction SLAs under Run settings › Advanced
  // settings. The draft is stored as typed (a row with an unfinished limit
  // survives tab and step switches); the save payload drops empty containers.
  const renderMetricSlaEditor = () => (
    <LazyLoadBoundary title="Metric SLAs could not be loaded.">
      <Suspense fallback={<LoadingState what="metric SLAs" inline />}>
        <MetricSlaScenarioEditor
          key={`${activeProjectId || ''}:${scenarioDraftGenerationRef.current}:${editingId || 'new'}`}
          projectId={activeProjectId}
          scenarioId={editingId || undefined}
          surface="scenario"
          canEdit={canManageTests}
          value={{ metric_slas: form.goal_config?.metric_slas, monitor_rules: form.goal_config?.monitor_rules }}
          onChange={draft => setForm(previous => {
            // The editor never writes empty containers. An emptied rule list is stored as "none": a scenario save
            // replaces the whole goal config, so the stored rules are cleared, and adding then removing a rule
            // leaves the form as it was.
            const rules = draft.monitor_rules?.length ? draft.monitor_rules : undefined
            return scenarioFormWithGoalField(scenarioFormWithGoalField(previous, 'metric_slas', draft.metric_slas), 'monitor_rules', rules)
          })}
          onOpenMonitors={() => openRunSettingsTarget('monitoring')}
        />
      </Suspense>
    </LazyLoadBoundary>
  )

  const reviewMetricSlas = form.goal_config?.metric_slas?.additional ?? []
  const reviewMetricSlaOverrides = Object.keys(form.goal_config?.metric_slas?.overrides ?? {}).length
  const reviewPinnedMetricSlas = form.goal_config?.monitor_rules?.length ?? 0
  const renderReviewSummaryGrid = () => (
    <div className="scenario-review-grid">
      <div className="scenario-review-card"><span>Shape</span><strong>{shapeLabel}</strong></div>
      <div className="scenario-review-card"><span>Scripts</span><strong>{formGroups.length} group{formGroups.length === 1 ? '' : 's'}</strong></div>
      <div className="scenario-review-card"><span>{form.termination_mode === 'iterations' ? 'Completion' : 'Duration'}</span><strong>{form.termination_mode === 'iterations' ? 'All per-user iterations' : form.duration}</strong></div>
      <div className="scenario-review-card"><span>Mode</span><strong>{form.scenario_mode === 'goal_oriented' ? 'Goal oriented' : 'VUser driven'}</strong></div>
      <div className="scenario-review-card"><span>Data</span><strong>{scenarioDataLabel}</strong></div>
      <div className="scenario-review-card"><span>Parameter overrides</span><strong>{overrideCount(scenarioParameterOverrides) || 'None'}</strong></div>
      <div className="scenario-review-card"><span>Shakeout</span><strong>{form.script_shakeout ? 'Enabled' : 'Disabled'}</strong></div>
      {(reviewMetricSlas.length > 0 || reviewMetricSlaOverrides > 0 || reviewPinnedMetricSlas > 0) && (
        <div className="scenario-review-card" data-review-card="metric-slas">
          <span>Metric SLAs</span>
          <strong>{scenarioMetricSlaSummary(form.goal_config?.metric_slas, reviewPinnedMetricSlas)}</strong>
          {reviewMetricSlas.length > 0 && <ul>{reviewMetricSlas.map((sla, index) => <li key={sla.id || index}>{describeMetricSla(sla)}{sla.enabled ? '' : ' (off)'}</li>)}</ul>}
        </div>
      )}
    </div>
  )

  const renderRuntimePlacementSummary = (showEditButtons: boolean, HeadingTag: 'h3' | 'h4') => (
    <section className="scenario-review-details" aria-label="Runtime and placement review">
      <HeadingTag>Runtime and placement</HeadingTag>
      <p>Load window: {form.duration}, including ramp-up. Start delay: {form.start_delay || 'none'}. Resource baseline: {form.resource_baseline ? 'enabled' : 'disabled'}.</p>
      {/* A Goal-Driven run is paced to its groups' targets, not to a default pacing. */}
      <p>{isGoalDriven
        ? `Throughput targets: ${formGroups.map((group, index) => `${group.name.trim() || `Group ${index + 1}`} ${(goalDrivenConfig.groups[goalDrivenGroupKey(index)]?.target_tps || 0).toLocaleString()} TPS`).join(', ')}; the goal controller adjusts VUsers to hold them.`
        : `Default pacing: ${formatReviewTiming('pacing', [runtimeSettingsFromForm(form)], 'inherits script')}.`} Think time: {formatReviewTiming('think_time', [runtimeSettingsFromForm(form)], 'inherits script')}. Error handling: {formatReviewErrorHandling([runtimeSettingsFromForm(form)])}.</p>
      <p>Scenario placement: {rootAssignment.mode || 'automatic'}{rootAssignment.selected_targets?.length ? ` · Targets: ${rootAssignment.selected_targets.join(', ')}` : ''}.</p>
      <ul>{formGroups.map((group, index) => <li key={index}><strong>{group.name || `Group ${index + 1}`}</strong>: {group.iterations ? `${group.iterations} iterations` : 'duration limited'}; placement {group.assignment?.mode || 'inherits scenario'}; runtime {group.runtimeSettings ? 'group overrides configured' : 'inherits scenario defaults'}.
        <p>Pacing: {formatReviewTiming('pacing', [group.runtimeSettings, runtimeSettingsFromForm(form)], 'inherits defaults')}. Think time: {formatReviewTiming('think_time', [group.runtimeSettings, runtimeSettingsFromForm(form)], 'inherits defaults')}. {group.assignment?.selected_targets?.length ? `Selected targets: ${group.assignment.selected_targets.join(', ')}` : ''}</p>
        {group.stages.length > 0 && <p>{group.stages.map(stage => `${stage.name || stage.type}: ${stage.duration} → ${stage.target_vusers} VUsers`).join(' · ')}</p>}
      </li>)}</ul>
      {showEditButtons && (
        <>
          <button type="button" className="btn btn-secondary" onClick={() => setWizardStepAndRoute('run')}>Edit runtime and placement</button>
          <button type="button" className="btn btn-secondary" onClick={() => setWizardStepAndRoute('data')}>Review data</button>
          <button type="button" className="btn btn-secondary" onClick={openScriptComposition}>Edit scripts and acceptance</button>
        </>
      )}
    </section>
  )

  const renderReviewGroupsTable = () => (
    <div className="data-table scenario-review-groups" role="region" aria-label="Scenario review groups" tabIndex={0}>
      <table aria-label="Scenario review groups">
        <thead>
          <tr>
            <th>Group</th>
            <th>Script</th>
            <th>Role</th>
            <th>VUsers</th>
            <th>Ramp up</th>
            <th>Ramp down</th>
            <th>Initialization</th>
          </tr>
        </thead>
        <tbody>
          {formGroups.map((group, index) => {
            const script = findScriptById(scriptsById, group.script_id)
            return (
              <tr key={`${group.script_id || 'group'}-review-${index}`}>
                <td>{group.name || `Group ${index + 1}`}</td>
                <td>{script?.name || 'Unassigned script'}</td>
                <td>{group.role === 'observer' ? 'Observer canary' : 'Load'}</td>
                <td>{group.deviceCount ? deviceCountText(group.deviceCount) : group.vusers}</td>
                <td>{group.ramp_up || 'None'}</td>
                <td>{group.ramp_down || 'None'}</td>
                <td>{group.initialization === 'at_once' ? 'Once per group' : 'Per VUser'}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )

  const renderInspectScenarioView = () => {
    const inspectReleaseName = loadedScenarioReleaseLabel || (
      scenarioReleaseId
        ? applicationContext?.releases.find(release => release.id === scenarioReleaseId)?.name || scenarioReleaseId
        : ''
    )
    return (
      <section className="page-section scenario-inspect-view" aria-label="Inspect scenario">
        <div className="scenario-builder-header">
          <div>
            <span className="scenario-builder-mode">Read-only inspection</span>
            <h2 className="scenario-builder-name">{form.name.trim() || 'Untitled scenario'}</h2>
            {inspectReleaseName && <p className="scenario-inspect-release">Release: {inspectReleaseName}</p>}
          </div>
          <div className="scenario-builder-progress">
            {canManageTests && editingId && (() => {
              const targetScenario = scenarios.find(item => item.id === editingId) || inspectedStoredScenario
              return (
                <button
                  type="button"
                  className="btn btn-primary"
                  disabled={!targetScenario || Boolean(targetScenario.archived_at) || openingScenarioId === editingId}
                  title={targetScenario?.archived_at ? 'Restore this archived scenario from the library before editing it.' : undefined}
                  onClick={() => {
                    if (targetScenario) void openEdit(targetScenario, 'scripts', { supersede: true })
                  }}
                >
                  {openingScenarioId === editingId ? 'Opening…' : 'Edit scenario'}
                </button>
              )
            })()}
            <button type="button" className="btn btn-secondary" onClick={openScenarioLibrary}>
              Back to library
            </button>
          </div>
        </div>
        <div className={`workspace-companion-layout${inspectRailState.collapsed ? ' right-rail-collapsed' : ''}`}>
          <div className="workspace-companion-main scenario-inspect-main">
            {renderReviewSummaryGrid()}
            {renderRuntimePlacementSummary(false, 'h3')}
            <section className="scenario-review-details" aria-label="Test data">
              <h3>Test data</h3>
              {renderScenarioDataReview(false)}
            </section>
            <LazyLoadBoundary title="Readiness checks could not be loaded.">
              <Suspense fallback={<LoadingState what="readiness checks" inline />}>
                <NewTestReadiness headingLevel="h3" projectId={activeProjectId || ''} scenario={reviewReadinessScenario} inputsStepLabel="Data" compact />
              </Suspense>
            </LazyLoadBoundary>
            {renderReviewGroupsTable()}
          </div>
          <WorkspaceCompanionRail
            storagePrefix="apexload.scenarioInspect"
            ariaLabel="Scenario load model preview and help"
            testId="scenario-inspect-right-rail"
            panelName="scenario inspection panel"
            collapsedLabel="Preview & help"
            tabs={[
              {
                id: 'preview',
                label: 'Preview',
                content: (
                  <div className="settings-right-rail-panel-body">
                    <div className="scenario-inspect-preview">
                      <h3 className="sr-only">Model preview</h3>
                      <ScenarioModelPreviewPanel
                        model={scenarioModel}
                        runPlan={scenarioRunPlan}
                        shapeLabel={shapeLabel}
                        dataLabel={scenarioDataLabel}
                        validationStatus={validationLabel}
                        openEnded={form.termination_mode === 'iterations'}
                      />
                    </div>
                  </div>
                ),
              },
              { id: 'help', label: 'Contextual help' },
            ]}
            detailsSlot={null}
            collapsed={inspectRailState.collapsed}
            onToggleCollapsed={inspectRailState.toggleCollapsed}
            helpFocusTrigger={inspectRailState.helpFocusTrigger}
            defaultHelpTopic={SCENARIO_LIBRARY_DEFAULT_HELP_TOPIC}
            currentHash={typeof window !== 'undefined' ? window.location.hash : ''}
          />
        </div>
      </section>
    )
  }

  if (reviewScriptId) {
    return <section aria-label="Review scenario script">{!hasTopbarContributionProvider && <button type="button" className="btn btn-secondary" onClick={returnFromReviewScript}>Return to scenario builder</button>}<p>Your scenario draft is retained while you review this script.</p><NavigationGuardRunnerContext.Provider value={prerequisiteNavigationRunner}><LazyLoadBoundary title="The script editor could not be loaded."><Suspense fallback={<LoadingState what="script editor" />}><ScriptsPage applicationRepository={applicationRepository} initialMode="edit" initialEditId={reviewScriptId} {...(scriptDetour?.dataSource || scriptDetour?.parameter ? { initialEditTab: 'parameter-data', initialFocusedDataSourceName: scriptDetour.dataSource, initialFocusedParameterName: scriptDetour.parameter } : {})} onReturnToScenario={returnFromReviewScript} onScriptSaved={(script, handoff) => { setScripts(previous => previous.map(item => item.id === script.id ? script : item)); refreshScenarioData(); if (!handoff?.keepAuthoringOpen) setScriptDetour(null) }} /></Suspense></LazyLoadBoundary></NavigationGuardRunnerContext.Provider></section>
  }

  if (prerequisiteScript) {
    return <section aria-label="Create prerequisite script">
      {!hasTopbarContributionProvider && <button type="button" className="btn btn-secondary" onClick={returnFromPrerequisiteScript}>Return to scenario builder</button>}
      <p>Your scenario draft is retained. Saving adds the script to the selected group. Import reviews, later edits and secret setup stay open until you return to the scenario.</p>
      <NavigationGuardRunnerContext.Provider value={prerequisiteNavigationRunner}><LazyLoadBoundary title="The script builder could not be loaded."><Suspense fallback={<LoadingState what="script builder" />}><ScriptsPage applicationRepository={applicationRepository} initialMode="create-options" initialCreateWorkflow={prerequisiteScript} onReturnToScenario={returnFromPrerequisiteScript} onScriptSaved={(script, handoff) => {
        setScripts(previous => [...previous.filter(item => item.id !== script.id), script])
        // Only the first prerequisite save fills the chosen slot. Later saves
        // update its library projection without appending another scenario group.
        if (currentDraftRef.current.showForm && scriptSelectionTargetIndex !== null) selectScriptFromLibrary(script)
        if (!handoff?.keepAuthoringOpen) setPrerequisiteScript(null)
      }} /></Suspense></LazyLoadBoundary></NavigationGuardRunnerContext.Provider>
    </section>
  }

  const awaitingBuilderScopeOrAccess = Boolean(showForm && (!effectiveAccessLoaded || !activeProjectId))
  const expectedScenarioLinkKey = activeProjectId && initialScenarioId ? `${activeProjectId}:${initialScenarioId}:${initialScenarioStep || ''}` : ''
  const expectedDraftLinkKey = activeProjectId && initialScenarioDraftId ? `${activeProjectId}:${initialScenarioDraftId}:${initialScenarioStep || ''}` : ''
  const awaitingScenarioDeepLink = Boolean(
    showForm &&
    initialScenarioId &&
    editingId !== initialScenarioId &&
    !assigningScenarioIds.has(initialScenarioId) &&
    (!effectiveAccessLoaded || !activeProjectId || openedScenarioLinkRef.current !== expectedScenarioLinkKey),
  )
  const awaitingDraftDeepLink = Boolean(
    showForm &&
    initialScenarioDraftId &&
    projectDraftRef.current?.id !== initialScenarioDraftId &&
    (!effectiveAccessLoaded || !activeProjectId || openedDraftLinkRef.current !== expectedDraftLinkKey),
  )
  const awaitingInspectDeepLink = Boolean(
    inspectingScenario &&
    (!effectiveAccessLoaded || !activeProjectId || Boolean(openingScenarioId) || (Boolean(initialScenarioId) && editingId !== initialScenarioId)),
  )
  const deepLinkBusy = awaitingBuilderScopeOrAccess || Boolean(openingScenarioId) || Boolean(openingDraftId) || awaitingScenarioDeepLink || awaitingDraftDeepLink
  const builderBusy = savePending || deepLinkBusy
  deepLinkBlockedRef.current = deepLinkBusy

  return (
    <ScenarioScriptDetailsProvider>
    <div className="page">
      <ReturnBanner returnTo={returnTo} owner="tests" />
      {assignmentNotice && <p role="status">{assignmentNotice}</p>}
      {assignmentScenarios && activeProjectId && canManageTests && <LibraryAssignmentDialog key={activeProjectId} projectId={activeProjectId} kind="scenarios" items={assignmentScenarios} onClose={() => setAssignmentScenarios(null)} onBusy={ids => setAssigningScenarioIds(new Set(ids))} onResult={(values, notice) => {
        refreshGenerationRef.current += 1
        setAllScenarios(current => current.map(scenario => values.has(scenario.id) ? { ...scenario, library_assignment: values.get(scenario.id) } : scenario))
        setSelectedScenarioIds(current => new Set([...current].filter(id => !values.has(id))))
        setAssignmentNotice(notice)
        void refresh()
      }} />}
      {((!showForm && !inspectingScenario) || !hasTopbarContributionProvider) && (
        <div className="page-header">
          {(!showForm && !inspectingScenario) ? (
            <div>
              <h2>{showPlans ? 'Execution plans' : 'Scenario library'}</h2>
              <p className="page-subtitle">
                {showPlans
                  ? 'Run several scenarios as one plan, in parallel or one after another.'
                  : 'Reusable scenario definitions linked to scripts, releases, and results.'}
              </p>
            </div>
          ) : (
            <div>
              {!inspectingScenario && <h2>Scenario builder</h2>}
            </div>
          )}
          {!hasTopbarContributionProvider && scenarioPageControls}
        </div>
      )}

      {error && <div ref={errorRef} tabIndex={-1} className="settings-error-inline page-error-banner" role="alert">
        {error}
        {createNeedsNewIntent && error === createNeedsNewIntent && !editingId && showForm && (
          <button type="button" className="btn btn-sm btn-secondary" disabled={savePending} onClick={() => {
            // An explicit new intent: the next save creates under a new key.
            forgetAuthoringCreateIntent(createIntentRef.current)
            createIntentRef.current = null
            createIntentFreshRef.current = true
            setCreateNeedsNewIntent('')
            writeOwnCheckpoint()
            void saveScenario()
          }}>Save as new</button>
        )}
      </div>}
      {savedNotice && <p className="scenario-save-notice" role="status">{savedNotice}</p>}
      {inputsNotice && <p className="scenario-save-notice" role="status">{inputsNotice}</p>}
      {/* Saved input warnings are all parameter override findings (the server checks only overridden groups). */}
      {savedInputWarnings.length > 0 && !parametersTabActive && (
        <p className="scenario-save-notice" role="status">
          {savedInputWarnings.map(warning => warning.message).join(' ')}{' '}
          <button type="button" className="btn btn-sm btn-secondary" onClick={openParametersTab}>
            Review in Run settings › Parameters
          </button>
        </p>
      )}
      {showForm && autosaveSkipped && <p className="scenario-save-notice" role="status" data-testid="scenario-autosave-skipped">{`Not autosaved in this browser: ${autosaveSkipped}`}</p>}
      {pendingScenarioDraft && <p className="scenario-save-notice" role="note">{`${pendingScenarioDraft.updated_by || 'Someone'} saved a draft of changes to this scenario ${formatDisplayDateTime(pendingScenarioDraft.updated_at)}. To pick up those changes, continue “${pendingScenarioDraft.name}” from the library's Drafts; saving here leaves that draft as it is.`}</p>}

      {authoringDraft && canManageTests && <section className="scenario-draft-recovery" aria-label="Unsaved work in this browser">
        <strong>{authoringDraft.form.name || 'Untitled draft'}</strong>
        <p>Unsaved builder work from {formatDisplayDateTime(authoringDraft.savedAt)}, kept in this browser. Resume it to save it to the project.</p>
        <button type="button" className="btn btn-secondary" onClick={() => void runGuarded(resumeAuthoringDraft)}>Resume draft</button>
        <button type="button" className="btn btn-ghost" onClick={() => { try { const discardedTarget = scenarioDraftTargetForDraft(authoringDraft); clearScenarioAuthoringDraft(activeProjectId || '', discardedTarget); if (discardedTarget === checkpointTargetRef.current) checkpointBaselineRef.current = ''; setAuthoringDraft(readScenarioDraftCheckpoint(activeProjectId || '')) } catch (cause) { setError(getErrorMessage(cause, 'Unable to discard the unsaved work.')) } }}>Discard</button>
      </section>}
      {showPlans && (
        <div
          ref={libraryCompanionHelpRef}
          className={`workspace-companion-layout${plansRailState.collapsed ? ' right-rail-collapsed' : ''}`}
        >
          <div className="page-section workspace-companion-main">
            <LazyLoadBoundary title="Execution plans could not be loaded.">
              <Suspense fallback={<LoadingState what="execution plans" />}>
                <ExecutionPlansPanel
                  projectId={activeProject?.id}
                  canManage={canManageTests}
                  canAdmin={canManageProjects}
                  scenarioOptions={scenarios.map(scenario => ({ id: scenario.id, name: scenario.name, ref_key: scenario.ref_key, runtime_settings: scenario.runtime_settings }))}
                  onOpenTest={onSelectTest}
                  seedScenarioId={planSeedScenarioId ?? undefined}
                  onSeedConsumed={() => setPlanSeedScenarioId(null)}
                  onInspectPlan={setInspectedPlanContext}
                  onRequestOpenDetails={plansRailState.openDetails}
                />
              </Suspense>
            </LazyLoadBoundary>
          </div>
          <WorkspaceCompanionRail
            storagePrefix="apexload.executionPlans"
            ariaLabel="Execution plans inspector and contextual help"
            testId="execution-plans-right-rail"
            panelName="execution plan details & contextual help panel"
            collapsedLabel="Details & help"
            collapsed={plansRailState.collapsed}
            onToggleCollapsed={plansRailState.toggleCollapsed}
            detailsFocusTrigger={plansRailState.detailsFocusTrigger}
            helpFocusTrigger={plansRailState.helpFocusTrigger}
            defaultHelpTopic={EXECUTION_PLANS_DEFAULT_HELP_TOPIC}
            activeHelpTopic={getScenarioLibraryHelpTopic(selectedLibraryHelpTarget?.key)}
            onClearHelpTopic={() => setSelectedLibraryHelpTarget(null)}
            currentHash={typeof window !== 'undefined' ? window.location.hash : ''}
            detailsEmptyTitle="Select an execution plan to inspect"
            detailsEmptyHint="Select any plan title to inspect its full ordered entries, failure policies, overrides, and live or recent run activity."
            detailsSlot={inspectedPlanContext ? <ExecutionPlanDetailsPanel inspection={inspectedPlanContext} /> : null}
          />
        </div>
      )}

      {scenarioTestDataDialog && activeProjectId && (
        <LazyLoadBoundary dialog title="Test data could not be loaded." onDismiss={() => setScenarioTestDataDialog(null)}>
          <Suspense fallback={null}>
            <SharedAssetsDialog
              projectId={activeProjectId}
              section="test-data"
              resourceId={scenarioTestDataDialog.id}
              onClose={() => {
                setScenarioTestDataDialog(null)
                refreshScenarioData()
              }}
            />
          </Suspense>
        </LazyLoadBoundary>
      )}
      {inspectingScenario && (
        awaitingInspectDeepLink
          ? <div className="page-section"><LoadingState what="scenario inspection" /></div>
          : editingId ? renderInspectScenarioView() : null
      )}

      {showForm && (
        <fieldset disabled={builderBusy} className="page-section scenario-builder">
          <div className="scenario-builder-header">
            <div>
              {editingId && <span className="scenario-builder-mode">Editing</span>}
              {form.name.trim()
                ? <h2 className="scenario-builder-name">{form.name.trim()}</h2>
                : <>
                  <h2 className="sr-only">New scenario</h2>
                  <p className="page-subtitle">Choose scripts, pick a load model, tune run settings, attach data, and validate the planned model.</p>
                </>}
            </div>
            <div className="scenario-builder-progress">
              <span>{projectDraftRef.current
                ? (!formJsonPending && projectDraftRef.current.savedFingerprint === checkpointFingerprint ? 'Draft · Saved in the project' : 'Draft · Unsaved changes')
                : editingId ? (scenarioBuilderDirty ? 'Editing · Unsaved changes' : 'Editing · Saved') : (!formJsonPending && checkpointBaselineRef.current === checkpointFingerprint ? 'Browser draft · Saved locally' : 'New scenario · Unsaved')}</span>
              <details className="ux-builder-readiness"><summary>Readiness</summary><p>{sourceStepComplete ? 'Model configured' : 'Model incomplete'} · {validationLabel}</p></details>
            </div>
          </div>

          <nav className="scenario-wizard-stepper" aria-label="Scenario builder steps">
            {scenarioWizardSteps.map((step, index) => {
              const needsAttention = step.id === 'scripts' && blockedScriptGroups.length > 0
              // A step is done once the author has been through it (visited and
              // moved on) and it is valid; arriving on a step does not tick it.
              const stepComplete = !needsAttention && wizardStep !== step.id && index <= maxVisitedWizardIndex && wizardStepCompletion[step.id]
              return (
                <button
                  key={step.id}
                  type="button"
                  className={`scenario-wizard-step ${wizardStep === step.id ? 'active' : ''} ${needsAttention ? 'needs-attention' : stepComplete ? 'complete' : ''}`}
                  onClick={() => needsAttention ? openScriptComposition() : setWizardStepAndRoute(step.id)}
                  aria-current={wizardStep === step.id ? 'step' : undefined}
                >
                  <span className="scenario-wizard-step-marker" aria-hidden="true" />
                  <span className="scenario-wizard-step-label">{step.label}</span>
                  {(needsAttention || stepComplete) && (
                    <span className="sr-only">{needsAttention ? ' needs attention' : ' done'}</span>
                  )}
                </button>
              )
            })}
          </nav>

		  <div className={`scenario-builder-workspace with-preview has-scenario-right-rail${rightRailOpen ? '' : ' right-rail-collapsed'} ${isSteppedRamp || isGuidedClosedVUser || isGoalDriven ? 'stepped-ramp-layout' : ''} ${showCompositionPreview ? 'scenario-composition-layout' : ''}`}>
            <div className="scenario-builder-main" ref={setScenarioMainRef} tabIndex={-1} role="region" aria-label={`Scenario step: ${wizardStep}`}>
              <h3 className="sr-only">{`Step ${currentWizardIndex + 1}: ${scenarioWizardSteps[currentWizardIndex]?.label}`}</h3>
              {sourcePending && wizardStep === 'source' && !goalVariantOnNext && <p role="status" className="scenario-source-pending">{sourcePendingMessage}</p>}
              <ScenarioRuntimeRepairNotice form={form} onFormChange={setForm} disabled={savePending || !canManageTests} />
              {renderWizardStep()}
              {/* Run settings › Monitoring. Kept mounted after a visit so unsaved
                  bindings survive other steps; while its tab is
                  selected this is the Run settings tab panel. */}
              <div
                className="scenario-data-editor scenario-run-settings-monitoring"
                hidden={!monitoringTabActive}
                style={monitoringTabActive ? undefined : { display: 'none' }}
                {...(monitoringTabActive ? { id: 'scenario-run-settings-panel', role: 'tabpanel', 'aria-labelledby': 'scenario-run-settings-monitoring-tab' } : {})}
              >
                {!editingId && <p className="scenario-assignment-copy secondary" role="note">Run-bound monitor selections are saved against saved scenarios and become available after saving.</p>}
                {editingId && activeProjectId && (monitoringTabActive || (Boolean(currentMonitorBindingsKey) && visitedMonitorBindingsKey === currentMonitorBindingsKey)) && (
                  <LazyLoadBoundary title="Scenario monitor bindings could not be loaded.">
                    <Suspense fallback={<LoadingState what="monitor bindings" inline />}>
                      <ScenarioMonitorBindings key={`${activeProjectId}:${editingId}:${scenarioDraftGenerationRef.current}`} projectId={activeProjectId} scenarioId={editingId} canEdit={canManageTests} scenarioTag={scenarioBaseline?.etag} onSaved={() => { setMonitorBindingsDirty(false); void adoptBaselineAfterBindingsSave() }} onScenarioChanged={() => setScenarioConflict(conflict => conflict || { reason: scenarioConflictReason(new ApiError('scenario changed', 412)), loading: false, current: null })} onDirtyChange={setMonitorBindingsDirty} />
                    </Suspense>
                  </LazyLoadBoundary>
                )}
                {scenarioMetricSlaCount > 0 && (
                  <p className="scenario-assignment-copy secondary" data-scenario-metric-sla-note>
                    {scenarioMetricSlaCount} metric {scenarioMetricSlaCount === 1 ? 'SLA judges' : 'SLAs judge'} these monitors.{' '}
                    <button type="button" className="btn btn-ghost btn-sm" onClick={() => openRunSettingsTarget('scenario', 'advanced')}>Edit metric SLAs</button>
                  </p>
                )}
              </div>
            </div>

            <ScenarioRightRail
              open={rightRailOpen}
              activeTab={rightRailTab}
              onToggleOpen={() => setRightRailOpen(prev => {
                const next = !prev
                writeStoredScenarioRightRailOpen(next)
                return next
              })}
              onSelectTab={tab => {
                hasExplicitRailTabRef.current = true
                setRightRailTab(tab)
                writeStoredScenarioRightRailTab(tab)
              }}
              step={wizardStep}
              runSection={currentRunHelpSection}
              runtimeView={runtimeActiveView}
              runtimeScope={runtimeScope === 'defaults' ? 'defaults' : 'group'}
              sourceMode={scenarioSourceMode}
              isGoalDriven={isGoalDriven}
              showModelPreview={showModelPreview}
              sourcePending={sourcePending}
              configuredItems={configuredRailItems}
              selectedField={selectedScenarioField}
              onClearSelection={() => setSelectedScenarioField(null)}
              describeFieldValue={describeScenarioFieldValue}
              onJumpToStep={(targetStep, targetRunSection) => {
                if (targetStep === 'scripts') {
                  openScriptComposition()
                  return
                }
                if (targetStep === 'run' && targetRunSection) {
                  if (targetRunSection === 'infrastructure' || targetRunSection === 'runtime' || targetRunSection === 'parameters' || targetRunSection === 'monitoring') openRunSettingsTarget(targetRunSection)
                  else openRunSettingsTarget('scenario', targetRunSection)
                  return
                }
                setWizardStepAndRoute(targetStep)
              }}
              previewNode={showModelPreview ? (
                <>
                  {goalSizingIncomplete && <p className="scenario-source-pending" role="status">Sizing incomplete: enter average response time for every group or select a completed baseline. This chart shows requested throughput only; VUser sizing is unavailable until those inputs are supplied.</p>}
                  <ScenarioModelPreviewPanel
                    model={scenarioModel}
                    runPlan={scenarioRunPlan}
                    shapeLabel={shapeLabel}
                    dataLabel={scenarioDataLabel}
                    validationStatus={validationLabel}
                    compositionGroups={showCompositionPreview ? compositionTimelineGroups : undefined}
                    openEnded={form.termination_mode === 'iterations'}
                  />
                  {isSteppedRamp && !activeSteppedRampPlan.error && (
                    <div className="stepped-ramp-stage-preview">
                      <div className="stepped-ramp-stage-preview-header"><strong>Load levels</strong><span>Live preview</span></div>
                      <div className="stepped-ramp-stage-table-scroll" role="region" aria-label="Stepped ramp load levels" tabIndex={0}>
                        <table>
                          <thead><tr><th>Step</th><th>Time range</th><th>VUsers</th><th>Duration</th></tr></thead>
                          <tbody>{activeSteppedRampPlan.stages.map((stage, index) => {
                            const start = index * activeSteppedRampPlan.intervalSeconds
                            const end = start + activeSteppedRampPlan.intervalSeconds
                            return <tr key={`${stage.name}-${index}`}><td>{index + 1}</td><td>{formatModelTimeLabel(start)}–{formatModelTimeLabel(end)}</td><td>{stage.target_vusers}</td><td>{formatModelTimeLabel(activeSteppedRampPlan.intervalSeconds)}</td></tr>
                          })}</tbody>
                        </table>
                      </div>
                      <p>Metrics are tagged with each active load level for live and archived comparison.</p>
                    </div>
                  )}
                  {isGuidedClosedVUser && !activeClosedVUserPlan.error && (
                    <div className="stepped-ramp-stage-preview closed-vuser-phase-preview">
                      <div className="stepped-ramp-stage-preview-header"><strong>Run phases</strong><span>Live preview</span></div>
                      <div className="stepped-ramp-stage-table-scroll" role="region" aria-label="Closed VUser run phases" tabIndex={0}>
                        <table>
                          <thead><tr><th>Phase</th><th>Time range</th><th>Target</th><th>Duration</th></tr></thead>
                          <tbody>{activeClosedVUserPlan.stages.map((stage, index) => {
                            const start = activeClosedVUserPlan.stages.slice(0, index).reduce((sum, item) => sum + parseDurationToSeconds(item.duration), 0)
                            const duration = parseDurationToSeconds(stage.duration)
                            return <tr key={`${stage.name}-${index}`}><td>{stage.name}</td><td>{formatModelTimeLabel(start)}–{formatModelTimeLabel(start + duration)}</td><td>{stage.target_vusers} VUsers</td><td>{formatModelTimeLabel(duration)}</td></tr>
                          })}</tbody>
                        </table>
                      </div>
                      <p>{activeClosedVUserDefinition.ramp_down_enabled ? 'The group returns continuously to zero before the run ends.' : 'The group stops immediately after the sustained-load phase.'}</p>
                    </div>
                  )}
                  {isGoalDriven && (
                    <div className="stepped-ramp-stage-preview goal-driven-preview-details">
                      <div className="stepped-ramp-stage-preview-header"><strong>Adaptive demand plan</strong><span>Live preview</span></div>
                      <div className="stepped-ramp-stage-table-scroll" role="region" aria-label="Adaptive demand plan seed estimates" tabIndex={0}>
                        <table><thead><tr><th>Group</th><th>Target TPS</th><th>ART</th><th>Seed estimate</th></tr></thead><tbody>{formGroups.map((group, index) => { const definition = goalDrivenConfig.groups[goalDrivenGroupKey(index)]; return <tr key={`goal-preview-${index}`}><td>{group.name.trim() || `Group ${index + 1}`}</td><td>{definition?.target_tps || 0}</td><td>{definition?.art ? `${definition.art.art_ms.toLocaleString()} ms` : 'Not set'}</td><td>{definition?.art ? `${goalDrivenEstimatedVUsers[index]} VUsers` : 'Unavailable — set ART'}</td></tr> })}</tbody></table>
                      </div>
                      <p>Guardrail range {form.goal_config?.min_vusers ?? totalGoalDrivenEstimatedVUsers}–{form.goal_config?.max_vusers ?? Math.max(2, totalGoalDrivenEstimatedVUsers * 2)} VUsers. Actual demand adapts; the chart represents requested TPS.</p>
                    </div>
                  )}
                </>
              ) : undefined}
            />
          </div>

          {renderSourceScenarioRunsPanel()}

          <FormErrorSummary issues={[
            { message: blockingStageTimelineMessage, onResolve: () => openRunSettingsTarget('scenario', 'stages') },
            { message: steppedRampBlockingMessage, onResolve: () => openRunSettingsTarget('scenario', steppedRampErrorSection(steppedRampBlockingMessage)) },
            { message: closedVUserBlockingMessage, onResolve: () => openRunSettingsTarget('scenario', closedVUserErrorSection(closedVUserBlockingMessage)) },
            { message: goalDrivenBlockingMessage, onResolve: () => openRunSettingsTarget('scenario', goalDrivenBlockingMessage.includes('Minimum') || goalDrivenBlockingMessage.includes('Maximum') ? 'advanced' : 'composition') },
            { message: slaEditorError, onResolve: openSlaErrorTarget },
            { message: jointEvidenceBlockingMessage, onResolve: () => openRunSettingsTarget('scenario', 'advanced') },
            { message: monitorEditorError, onResolve: () => openRunSettingsTarget('scenario', 'advanced') },
            { message: observerEnvelopeError, onResolve: () => isObserverScriptError(observerEnvelopeError) ? openScriptComposition() : openRunSettingsTarget('scenario', 'composition') },
            { message: aggregateEnvelopeError, onResolve: () => openRunSettingsTarget('scenario', 'composition') },
            { message: assignmentValidationError, onResolve: () => openRunSettingsTarget('infrastructure') },
            { message: scenarioGroupNameError, onResolve: openScriptComposition },
          ]} />

          {editingId && scenarioConflict && <AuthoringRevisionConflict kind="scenario" reason={scenarioConflict.reason} hasCurrent={Boolean(scenarioConflict.current)} loading={scenarioConflict.loading}
            diff={scenarioConflictDiff}
            reapplyNote="Reapply carries your draft's changes onto this reviewed scenario. Locally changed fields and group lists take precedence over the current values; review them before saving."
            onLoad={() => void loadScenarioConflictBaseline()} onReload={reloadScenarioFromConflict} onReapply={reapplyScenarioConflictDraft} />}

          {/* One row: a note on the left (why Next waits, else how drafts save), the
              actions on the right. The reason has a status region that is always
              there, so it is announced when it appears. */}
          <div className="scenario-builder-actions" aria-busy={savePending}>
            <span className="ux-draft-help scenario-builder-actions-note" title={nextStepBlockedReason || draftSaveHelp}>
              <span id="scenario-next-reason" role="status">{nextStepBlockedReason}</span>
              {!nextStepBlockedReason && draftSaveHelp && (
                <span id={editingId && scenarioIncompleteReason ? 'scenario-save-incomplete-reason' : undefined}>{draftSaveHelp}</span>
              )}
              {nextStepBlockedReason && editingId && scenarioIncompleteReason && (
                <span id="scenario-save-incomplete-reason" className="sr-only">{`Complete the scenario before updating it: ${scenarioIncompleteReason}`}</span>
              )}
            </span>
            <button className="btn btn-secondary" onClick={guardedOpenScenarioLibrary}>Cancel</button>
            {builderHasProgress && (
              <button
                type="button"
                className="btn btn-ghost"
                style={{ color: 'var(--danger-text)' }}
                onClick={startBlankScenario}
                title="Discard this in-progress draft and start a new blank scenario"
              >
                Start over
              </button>
            )}
            {currentWizardIndex > 0 && (
              <button
                className="btn btn-secondary"
                onClick={() => {
                  const nextIndex = Math.max(0, currentWizardIndex - 1)
                  setWizardStepAndRoute(scenarioWizardSteps[nextIndex].id)
                }}
              >
                Back
              </button>
            )}
            {wizardStep !== 'review' && <button
              className="btn btn-primary"
              aria-describedby={nextStepBlockedReason ? 'scenario-next-reason' : undefined}
              onClick={() => {
                if (goalVariantOnNext) {
                  void openGoalSizing()
                  return
                }
                const nextIndex = Math.min(scenarioWizardSteps.length - 1, currentWizardIndex + 1)
                setWizardStepAndRoute(scenarioWizardSteps[nextIndex].id)
              }}
              disabled={savePending || currentWizardIndex === scenarioWizardSteps.length - 1 || (wizardStep === 'source' && !sourceStepComplete && !goalVariantOnNext) || (wizardStep === 'run' && !wizardStepCompletion.run) || (wizardStep === 'scripts' && !wizardStepCompletion.scripts)}
            >
              Next
            </button>}
            {wizardStep === 'review' && onCreateTestFromScenario && (
              <button
                className="btn btn-primary"
                aria-describedby={reviewLaunchBlockers.length > 0 && !savePending ? 'scenario-review-blockers' : undefined}
                onClick={saveScenarioAndCreateTest}
                disabled={savePending || reviewLaunchBlockers.length > 0}
              >
                Save and configure run
              </button>
            )}
            {(!scenarioIncompleteReason || Boolean(editingId && scenarioIncompleteReason)) && (
              <button
                type="button"
                className="btn btn-secondary"
                onClick={() => {
                  if (monitorEditorError) {
                    setError(monitorEditorError)
                    openRunSettingsTarget('scenario', 'advanced')
                    return
                  }
                  if (slaEditorError || jointEvidenceBlockingMessage) {
                    setError(slaEditorError || jointEvidenceBlockingMessage)
                    if (slaEditorError) openSlaErrorTarget()
                    else openRunSettingsTarget('scenario', 'advanced')
                    return
                  }
                  void saveProjectDraft(scenarioIncompleteReason || 'complete the draft or save it to the scenario library.')
                }}
                disabled={!canManageTests || savePending || (!builderHasProgress && !editingId)}
              >
                {editingId && scenarioIncompleteReason ? 'Save as new draft' : 'Save draft'}
              </button>
            )}
            <button
              className="btn btn-secondary"
              aria-describedby={editingId && scenarioIncompleteReason ? 'scenario-save-incomplete-reason' : undefined}
              onClick={() => void saveScenario()}
              disabled={!canManageTests || savePending || (!builderHasProgress && !editingId) || Boolean(editingId && scenarioIncompleteReason)}
            >
              {savePending ? 'Saving…' : 'Save scenario'}
            </button>
          </div>

        </fieldset>
      )}


      {showScenarioLibrary && (
      <div
        ref={libraryCompanionHelpRef}
        className={`workspace-companion-layout${libraryRailState.collapsed ? ' right-rail-collapsed' : ''}`}
      >
      <div className="page-section workspace-companion-main">
        <LibraryFederationControls
          kind="scenario"
          headingLevel="h2"
          filtersActive={scenarioFilterCount > 0 || Boolean(scenarioQuery.trim()) || scenarioFederation.sourceFilter !== 'all'}
          onResetFilters={() => { setArchiveState('active'); setAssignedApplicationFilter('all'); setAssignedReleaseFilter('all'); setScenarioQuery(''); setScenarioReleaseFilter('all'); scenarioFederation.setSourceFilter('all') }}
          filterCount={scenarioFilterCount}
          primaryAction={canManageTests && <button className="btn btn-primary" onClick={openCreate}>Create scenario</button>}
          federation={scenarioFederation}
          projectName={activeProject?.name}
          onConfigureRemotes={openRemoteSettings}
          summaryText={`${totalScenarioCatalogCount} matching scenario${totalScenarioCatalogCount === 1 ? '' : 's'} · Project library across applications and releases.`}
          // An empty library has nothing to search: its toolbar is the Source,
          // Filters (for archived scenarios) and Create.
          searchControl={scenarioLibraryEmpty ? undefined : (<label className="project-redaction-rule-field" data-help-topic="scenario-search">
                <span>Search scenarios</span>
                <input
                  className="settings-input"
                  type="search" autoComplete="off"
                  value={scenarioQuery}
                  onChange={(event) => setScenarioQuery(event.target.value)}
                  placeholder="Find scenarios, scripts, or data pools…"
                />
              </label>)}
            filterControls={(
            <>
              <label className="project-redaction-rule-field" data-help-topic="archive-state">
                <span>Scenario archive state</span>
                <select className="settings-input" value={archiveState} onChange={event => setArchiveState(event.target.value as typeof archiveState)}><option value="active">Active</option><option value="archived">Archived</option><option value="all">All</option></select>
              </label>
              <LibraryAssignmentFilters helpTopic="assignment-filter" items={scenarios} application={assignedApplicationFilter} release={assignedReleaseFilter} onApplication={setAssignedApplicationFilter} onRelease={setAssignedReleaseFilter} />
              <label className="project-redaction-rule-field" data-help-topic="run-release-filter">
                <span>Run release</span>
                <select
                  className="settings-input library-source-select library-release-filter"
                  value={scenarioReleaseFilter}
                  onChange={(event) => setScenarioReleaseFilter(event.target.value)}
                >
                  <option value="all">All releases</option>
                  {scenarioReleaseFilter !== 'all' && !scenarioReleaseOptions.includes(scenarioReleaseFilter) && (
                    <option value={scenarioReleaseFilter}>{scenarioReleaseFilter}</option>
                  )}
                  {scenarioReleaseOptions.map(name => <option key={name} value={name}>{name}</option>)}
                </select>
              </label>

            </>
          )}
        />

        {projectDrafts.length > 0 && (
          <section className="scenario-drafts" aria-label="Scenario drafts">
            <h2>Drafts</h2>
            <p className="scenario-drafts-note">Saved in this project before they were complete, so they can’t be launched. Continue one to finish it.</p>
            <ul>
              {projectDrafts.map(draft => (
                <li key={draft.id} className="scenario-draft-row">
                  <div className="scenario-draft-summary">
                    <strong>{draft.name}</strong>
                    <span className="scenario-draft-badge">Draft</span>
                    <span className="scenario-draft-meta">
                      {draft.scenario_id ? (draft.scenario_name ? `Changes to ${draft.scenario_name}` : 'Changes to a scenario that no longer exists; continues as a new scenario') : 'New scenario'}
                      {` · Saved ${formatDisplayDateTime(draft.updated_at)}${draft.updated_by ? ` by ${draft.updated_by}` : ''}`}
                    </span>
                  </div>
                  {canManageTests && (
                    <div className="scenario-draft-actions">
                      <button type="button" className="btn btn-secondary btn-sm" aria-label={`Continue the draft ${draft.name}`} onClick={() => void openProjectDraft(draft)}>Continue</button>
                      <button type="button" className="btn btn-ghost btn-sm" aria-label={`Delete the draft ${draft.name}`} onClick={() => void deleteProjectDraft(draft)}>Delete</button>
                    </div>
                  )}
                </li>
              ))}
            </ul>
          </section>
        )}

        {canManageTests && selectedVisibleScenarioIds.length > 0 && (
          <BulkActions count={selectedVisibleScenarioIds.length}>
              <button className="btn btn-secondary" disabled={selectedVisibleScenarioIds.some(id => deletingScenarioIds.has(id) || assigningScenarioIds.has(id))} onClick={() => setAssignmentScenarios(scenarios.filter(scenario => selectedVisibleScenarioIds.includes(scenario.id)))}>Change application/releases…</button>
              {selectedVisibleScenarioIds.length < visibleScenarioIds.length && <button type="button" className="btn btn-secondary" onClick={() => toggleAllVisibleScenarios(true)}>Select all {visibleScenarioIds.length} matching scenarios</button>}
              <button
                type="button"
                className="btn btn-ghost"
                onClick={() => setSelectedScenarioIds(new Set())}
                disabled={selectedVisibleScenarioIds.length === 0}
              >
                Clear
              </button>
              <button
                type="button"
                className="btn btn-danger"
                onClick={() => { void deleteSelectedScenarios() }}
                disabled={selectedVisibleScenarioIds.length === 0 || selectedVisibleScenarioIds.some(id => deletingScenarioIds.has(id) || assigningScenarioIds.has(id))}
              >
                Delete Selected ({selectedVisibleScenarioIds.length})
              </button>
            </BulkActions>
        )}
        <div
          ref={setScenarioTableWrapRef}
          className="workspace-table-wrap scenario-library-table"
          role="region"
          aria-label="Scenario catalog"
          tabIndex={0}
        >
          <table data-table-pagination="off" className="workspace-data-table">
            <thead>
              <tr>
                {canManageTests && (
                  <th className="workspace-col-select library-selection-column">
                    <SelectAllCheckbox
                      selectedCount={selectedVisibleScenarioIds.length}
                      visibleCount={visibleLocalScenarios.length}
                      ariaLabel="Select all scenarios on this page"
                      onChange={checked => setSelectedScenarioIds(current => { const next = new Set(current); visibleLocalScenarios.forEach(scenario => checked ? next.add(scenario.id) : next.delete(scenario.id)); return next })}
                    />
                  </th>
                )}
                {showScenarioSource && <th data-help-topic="col-source">Source</th>}
                <SortHeader label="Scenario" field="name" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} helpTopic="col-name" />
                <SortHeader label="Workload" field="vusers" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} helpTopic="col-workload" />
                <SortHeader label="Groups" field="scripts" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} numeric helpTopic="col-groups" />
                <th
                  scope="col"
                  className="sortable scenario-assignment-th"
                  aria-sort={sortField === 'assignment' ? (sortDirection === 'asc' ? 'ascending' : 'descending') : undefined}
                  data-help-topic="col-assignment"
                >
                  <span className="scenario-library-th-help">
                    <button type="button" onClick={() => handleSort('assignment')}>
                      Assignment
                      <SortIndicator active={sortField === 'assignment'} direction={sortDirection} />
                    </button>
                    <InfoPopover label="About assignment" title="Assignment" triggerClassName="script-health-token script-info-badge" trigger={<BadgeIcon kind="info" />}>
                      <p>The application and releases this scenario is filed under, set with Change application/releases. A scenario can run in any release without being assigned to it; the releases it ran in are under Run releases.</p>
                    </InfoPopover>
                  </span>
                </th>
                <SortHeader label="Runs" field="result_count" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} numeric helpTopic="col-runs" />
                <SortHeader label="Created by" field="created_by" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} helpTopic="col-created-by" />
                <SortHeader label="Created" field="created_at" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} helpTopic="col-created" />
                <SortHeader label="Updated" field="updated_at" sort={{ field: sortField, direction: sortDirection }} onSort={handleSort} helpTopic="col-updated" />
                <th className="workspace-col-actions" data-help-topic="col-actions" style={{ textAlign: 'right' }}>Actions</th>
              </tr>
            </thead>
            <tbody>
              {virtualizeScenarioRows && scenarioVirtualPaddingTop > 0 && (
                <tr aria-hidden="true" className="no-hover">
                  <td aria-hidden="true" colSpan={scenarioColumnCount} style={{ height: scenarioVirtualPaddingTop, padding: 0, border: 0 }} />
                </tr>
              )}
              {renderedScenarioRows.map(({ entry }) => {
                if (entry.kind === 'local') {
                  const { scenario } = entry
                  const isInspected = inspectedScenarioId === scenario.id
                  const isSelected = selectedScenarioIds.has(scenario.id)
                  const rowClass = [
                    'clickable-row',
                    isSelected ? 'selected' : '',
                    isInspected ? 'is-inspected' : '',
                  ].filter(Boolean).join(' ')
                  const shapeLabel = shapeNameById.get(scenarioShapeId(scenario)) || 'Custom model'
                  const workloadText = `${shapeLabel} · ${peakVUsers(storedLoad(scenario))} VUsers · ${scenario.duration}`
                  const assignmentText = assignmentSummary(scenario.library_assignment)
                  const creator = resolveCreatorAttribution(scenario.activity)
                  const editButton = (
                    <button
                      type="button"
                      className="btn btn-sm btn-ghost"
                      disabled={!!scenario.archived_at || openingScenarioId === scenario.id}
                      aria-label={openingScenarioId === scenario.id ? `Opening… (${scenario.name})` : `Edit ${scenario.name}`}
                      onClick={() => { if (!assigningScenarioIds.has(scenario.id)) void openEdit(scenario) }}
                    >
                      {openingScenarioId === scenario.id ? 'Opening…' : 'Edit'}
                    </button>
                  )

                  return (
                    <tr
                      key={entry.key}
                      className={rowClass}
                      onClick={event => {
                        if ((event.target as HTMLElement | null)?.closest('.library-selection-target, button, a, input, select, summary, [role="dialog"], .ux-row-actions')) return
                        inspectScenarioRow(scenario)
                      }}
                      onDoubleClick={event => {
                        if ((event.target as HTMLElement | null)?.closest('.library-selection-target, button, a, input, select, summary, [role="dialog"], .ux-row-actions')) return
                        if (canManageTests) {
                          if (!scenario.archived_at && !assigningScenarioIds.has(scenario.id)) void openEdit(scenario)
                        } else {
                          void openInspect(scenario)
                        }
                      }}
                    >
                      {canManageTests && (
                        <td className="workspace-col-select library-selection-column">
                          <label className="library-selection-target">
                            <input
                              type="checkbox"
                              aria-label={`Select ${scenario.name}`}
                              checked={isSelected}
                              disabled={deletingScenarioIds.has(scenario.id) || assigningScenarioIds.has(scenario.id)}
                              onClick={event => event.stopPropagation()}
                              onChange={() => toggleScenarioSelection(scenario.id)}
                            />
                          </label>
                        </td>
                      )}
                      {showScenarioSource && (
                        <td>
                          <span className="script-health-token">Local</span>
                        </td>
                      )}
                      <td className="cell-name">
                        <div className="workspace-row-primary-wrap">
                          <button
                            type="button"
                            className="workspace-row-primary"
                            aria-pressed={isInspected}
                            title={scenario.name}
                            onClick={() => inspectScenarioRow(scenario)}
                          >
                            <span className="workspace-cell-truncate">{scenario.name}</span>
                          </button>
                          <ScenarioNameMeta scenario={scenario} duplicateName={duplicateScenarioName(scenario)} compact />
                        </div>
                      </td>
                      <td className="scenario-workload-cell">
                        <span className="workspace-cell-truncate" title={workloadText}>{workloadText}</span>
                      </td>
                      <td className="num">
                        {scenario.scripts.length}
                      </td>
                      <td className="scenario-assignment-cell">
                        <span className="workspace-cell-truncate" title={assignmentText}>{assignmentText}</span>
                      </td>
                      <td className="num">
                        {scenario.result_count ?? 0}
                      </td>
                      <td aria-label="Created by">
                        <span className="workspace-cell-truncate" title={formatActorTooltip(creator)}>
                          {formatTableActorId(creator)}
                        </span>
                      </td>
                      <td className="cell-muted" data-column="created_at" title={formatLibraryCreatedDateTooltip(scenario.created_at, scenario.activity)}>
                        {formatLibraryCreatedDate(scenario.created_at, scenario.activity)}
                      </td>
                      <td className="cell-muted">
                        {formatDate(scenario.updated_at || scenario.created_at)}
                      </td>
                      <td className="workspace-col-actions library-row-actions-cell" style={{ textAlign: 'right' }}>
                        {canManageTests ? (
                          onCreateTestFromScenario
                            ? (scenario.archived_at ? (
                                <button type="button" className="btn btn-sm btn-ghost" disabled aria-label={`New run from ${scenario.name}`}>New run</button>
                              ) : (
                                <a
                                  href={preserveWorkspaceScopeHref(`#/new-test?scenarioId=${encodeURIComponent(scenario.id)}`, typeof window !== 'undefined' ? window.location.hash : '')}
                                  className="btn btn-sm btn-ghost"
                                  aria-label={`New run from ${scenario.name}`}
                                  onClick={event => {
                                    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                                    event.preventDefault()
                                    onCreateTestFromScenario(scenario.id)
                                  }}
                                >
                                  New run
                                </a>
                              ))
                            : editButton
                        ) : (
                          <>
                            <button
                              type="button"
                              className="btn btn-sm btn-ghost"
                              disabled={openingScenarioId === scenario.id}
                              aria-label={openingScenarioId === scenario.id ? `Opening… (${scenario.name})` : `Inspect ${scenario.name}`}
                              onClick={() => { void openInspect(scenario) }}
                            >
                              {openingScenarioId === scenario.id ? 'Opening…' : 'Inspect'}
                            </button>
                            <span className="cell-muted">Read-only</span>
                          </>
                        )}
                      </td>
                    </tr>
                  )
                }

                const { item } = entry
                const syncStatus = item.sync_status || 'host only'
                const conflict = syncStatus === 'conflict'
                const remoteInspected = inspectedRemoteKey === entry.key
                const remoteWorkload = item.dependencies?.length ? `${item.dependencies.length} dependencies` : 'No referenced scripts'
                const remoteProject = item.project_id ? `Project ${item.project_id}` : 'Unmapped'

                return (
                  <tr
                    key={entry.key}
                    className={remoteInspected ? 'clickable-row is-inspected' : 'clickable-row'}
                    onClick={event => {
                      if ((event.target as HTMLElement | null)?.closest('.library-selection-target, button, a, input, select, summary, [role="dialog"], .ux-row-actions')) return
                      inspectRemoteScenario(item)
                    }}
                  >
                    {canManageTests && <td className="workspace-col-select library-selection-column"><span className="cell-muted">—</span></td>}
                    {showScenarioSource && (
                      <td>
                        <span className="script-health-token">Remote</span>
                      </td>
                    )}
                    <td className="cell-name">
                      <div className="workspace-row-primary-wrap">
                        <button
                          type="button"
                          className="workspace-row-primary"
                          aria-label={item.name || item.id}
                          aria-pressed={remoteInspected}
                          title={item.name || item.id}
                          onClick={() => inspectRemoteScenario(item)}
                        >
                          <span className="workspace-cell-truncate">{item.name || item.id}</span>
                        </button>
                      </div>
                    </td>
                    <td>
                      <span className="workspace-cell-truncate cell-muted" title={remoteWorkload}>{remoteWorkload}</span>
                    </td>
                    <td className="num cell-muted">—</td>
                    <td>
                      <span className="workspace-cell-truncate cell-muted" title={`${remoteProject} · Hash ${shortLibraryHash(item.content_hash)}`}>{remoteProject}</span>
                    </td>
                    <td className="num cell-muted">—</td>
                    <td className="cell-muted">—</td>
                    <td className="cell-muted" data-column="created_at">—</td>
                    <td className="cell-muted">{formatDate(item.updated_at)}</td>
                    <td className="workspace-col-actions library-row-actions-cell" style={{ textAlign: 'right' }}>
                      {canManageTests ? (
                        <button
                          type="button"
                          className="btn btn-sm btn-secondary"
                          onClick={() => { void scenarioFederation.pullRemoteItem(item) }}
                          disabled={scenarioFederation.actionBlocked || conflict}
                          title={conflict ? 'Compare this conflict before transferring.' : scenarioFederation.actionBlockedReason}
                        >Pull</button>
                      ) : (
                        <span className="cell-muted">Read-only</span>
                      )}
                    </td>
                  </tr>
                )
              })}
              {virtualizeScenarioRows && scenarioVirtualPaddingBottom > 0 && (
                <tr aria-hidden="true" className="no-hover">
                  <td aria-hidden="true" colSpan={scenarioColumnCount} style={{ height: scenarioVirtualPaddingBottom, padding: 0, border: 0 }} />
                </tr>
              )}
              {scenarioCombinedRows.length === 0 && (
                <tr className="no-hover">
                  <td colSpan={scenarioColumnCount} className="cell-muted">
                    {scenarioFilterCount > 0 || scenarioQuery.trim() ? 'No scenarios match these filters.' : 'No scenarios yet. Create a scenario from an existing script.'}
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </div>
      <WorkspaceCompanionRail
        storagePrefix="apexload.scenarioLibrary"
        ariaLabel="Scenario library inspector and contextual help"
        testId="scenario-library-right-rail"
        panelName="scenario details & contextual help panel"
        collapsedLabel="Details & help"
        collapsed={libraryRailState.collapsed}
        onToggleCollapsed={libraryRailState.toggleCollapsed}
        detailsFocusTrigger={libraryRailState.detailsFocusTrigger}
        helpFocusTrigger={libraryRailState.helpFocusTrigger}
        defaultHelpTopic={SCENARIO_LIBRARY_DEFAULT_HELP_TOPIC}
        activeHelpTopic={getScenarioLibraryHelpTopic(selectedLibraryHelpTarget?.key)}
        onClearHelpTopic={() => setSelectedLibraryHelpTarget(null)}
        currentHash={typeof window !== 'undefined' ? window.location.hash : ''}
        detailsEmptyTitle="Select a scenario to inspect"
        detailsEmptyHint="Click any scenario row to inspect its load model, script groups, data pools, host placement, and linked runs."
        detailsSlot={(inspectedScenario || inspectedRemoteScenario) ? (
          <ScenarioLibraryDetailsPanel
            scenario={inspectedScenario}
            sizedScenario={inspectedScenario ? storedLoad(inspectedScenario) : undefined}
            remoteItem={inspectedRemoteScenario}
            duplicateName={inspectedScenario ? duplicateScenarioName(inspectedScenario) : false}
            shapeName={inspectedScenario ? (shapeNameById.get(scenarioShapeId(inspectedScenario)) || scenarioShapeId(inspectedScenario)) : undefined}
            scriptNamesById={new Map(scripts.map(script => [script.id, script.name]))}
            scriptReadinessById={scriptReadiness}
            canManageTests={canManageTests}
            openingScenarioId={openingScenarioId}
            deletingScenarioIds={deletingScenarioIds}
            assigningScenarioIds={assigningScenarioIds}
            syncStatus={inspectedScenario ? scenarioFederation.syncStatusForLocal(inspectedScenario.id) : undefined}
            conflict={inspectedScenario ? scenarioFederation.syncStatusForLocal(inspectedScenario.id) === 'conflict' : false}
            hostItem={inspectedScenario ? scenarioFederation.hostItemForLocal(inspectedScenario.id) : undefined}
            federationActionBlocked={scenarioFederation.actionBlocked}
            federationActionBlockedReason={scenarioFederation.actionBlockedReason}
            remoteItemHref={inspectedRemoteScenario ? scenarioFederation.remoteItemHref(inspectedRemoteScenario) : undefined}
            latestRunActor={(() => {
              const history = inspectedScenario ? scenarioRunHistory.entries[inspectedScenario.id] : undefined
              return history?.status === 'success' ? resolveRunByAttribution(history.runs[0]) : null
            })()}
            runsContent={inspectedScenario ? renderScenarioRunsContent(inspectedScenario) : undefined}
            onNewRun={onCreateTestFromScenario}
            onEdit={(scenario, step) => { if (!assigningScenarioIds.has(scenario.id)) void openEdit(scenario, step) }}
            onInspect={scenario => { void openInspect(scenario) }}
            onDuplicate={duplicateScenario}
            onAddToPlan={addScenarioToPlan}
            onChangeAssignment={scenario => setAssignmentScenarios([scenario])}
            onArchiveChanged={refresh}
            onDelete={scenario => { void requestDeleteScenario(scenario) }}
            onPushScenario={scenario => { void scenarioFederation.pushLocalItem({ kind: 'scenario', id: scenario.id, name: scenario.name }) }}
            onCompareScenario={(localId, hostItem) => { void scenarioFederation.compareItems(localId, hostItem) }}
            onPullRemote={item => { void scenarioFederation.pullRemoteItem(item) }}
            onCloseDetails={() => setInspectedScenarioId(null)}
          />
        ) : null}
      />
      </div>
      )}

    </div>
    </ScenarioScriptDetailsProvider>
  )
}

export default memo(TestHub)
