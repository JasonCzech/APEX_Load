import type { RunAnalysisPolicySelections } from './analysisPolicies/runPolicySelection'
import type { MonitorBinding } from '../types/runMonitoring'
import type { GoalConfig, LoadStageDraft, ScenarioDraft, ScenarioDraftGroup, StoredScenario, StoredScript } from '../types'
import type { ScenarioFormGroup, ScenarioFormState } from '../types/scenarioAuthoring'
import type { CompositionTimelineGroup } from './ScenarioCompositionTimeline'
import { assignmentFromForm, runtimeSettingsFromForm, scenarioFormStateFromStoredScenario, storedGroupVUsers } from './scenarioFormModel'
import { buildCreateTestPayload, buildScenarioUpsertPayload, type CreateTestPayload, type ScenarioUpsertPayload } from './scenarioPayloadUtils'
import { buildRunLoadProfilePreview, type RunLoadProfilePreview, type ScenarioScriptGroup } from './newTestRunModel'
import { scenarioDraftReducer } from './scenarioDraftUtils'
import { maxStageVUsers } from './workloadStages'
import { resolveDeviceGroup } from './deviceGroupModel'
import { canonicalWorkloadModel } from './runtimeWorkspaceModel'

// Scenario assembly (A6). ScenarioDraft is the one owner of an authored
// scenario: every surface that creates or edits one (CreateTestModal, the
// queued-run revision editor, TestHub and NewTestPage) builds its draft with a
// constructor here and derives every request and view from the projections
// here, so a field is assembled one way everywhere. A draft keeps authored
// absence (inherit), explicit false/zero/clear and legacy unknown values
// apart; effective values a surface displays are never written back as
// authored overrides.

// ---- Constructors ----------------------------------------------------------

// The stage peak is shared workload semantics (workloadStages).
export { maxStageVUsers } from './workloadStages'

function normalizeStage(stage: LoadStageDraft): LoadStageDraft {
  return {
    ...(stage.name ? { name: stage.name } : {}),
    type: stage.type,
    duration: stage.duration,
    ...(stage.target_vusers !== undefined ? { target_vusers: Number(stage.target_vusers) || 0 } : {}),
    ...(stage.target_tps !== undefined ? { target_tps: Number(stage.target_tps) || 0 } : {}),
  }
}

/** A TestHub form group as a draft group. */
export function scenarioDraftGroupFromForm(group: ScenarioFormGroup): ScenarioDraftGroup {
  // runtime-row-v1-write-begin: section presence decides whether the compact iterations are sent
  const runtimeOwnsIterations = group.runtimeSettings?.run_logic !== undefined
    || group.runtimeSettings?.iterations !== undefined
  // runtime-row-v1-write-end
  return {
    name: group.name,
    scriptId: group.script_id,
    role: group.role,
    // One device keeps its own size beside stages it does not run.
    vusers: group.singleDevice ? 1 : maxStageVUsers(group.stages) || Number(group.vusers) || 10,
    ...(group.deviceCount ? { deviceCount: group.deviceCount } : {}),
    rampUp: group.ramp_up,
    rampDown: group.ramp_down,
    startOffset: group.start_offset,
    stages: group.stages.map(normalizeStage),
    // A runtime iteration override and the compact legacy field are alternate
    // representations of the same setting. Never serialize both: the backend
    // rejects mismatched values and the runtime editor promotes edits into
    // run_logic.
    iterations: runtimeOwnsIterations ? undefined : group.iterations,
    // Says which representation owns the iteration, so a draft that later
    // displays the runtime value as a group field never serializes it twice.
    ...(runtimeOwnsIterations ? { iterationPayloadSource: 'runtime' as const } : group.iterations !== undefined ? { iterationPayloadSource: 'top_level' as const } : {}),
    initialization: group.initialization,
    runtimeSettings: group.runtimeSettings,
    assignment: group.assignment,
    transactionResponseTimeSlaMs: group.transactionResponseTimeSlaMs,
    ...(group.parameterOverrides && Object.keys(group.parameterOverrides).length > 0
      && (!group.parameterOverridesScriptId || group.parameterOverridesScriptId === group.script_id)
      ? {
          parameterOverrides: structuredClone(group.parameterOverrides),
          ...(group.parameterOverridesScriptId ? { parameterOverridesScriptId: group.parameterOverridesScriptId } : {}),
        }
      : {}),
    ...(group.discardStoredRuntime ? { discardStoredRuntimeSettings: true } : {}),
  }
}

/** The goal configuration a TestHub form authors (a copy of its goal_config). */
export function goalConfigFromForm(form: ScenarioFormState): GoalConfig {
  return structuredClone(form.goal_config || {})
}

/**
 * The draft a TestHub form authors. TestHub keeps its form as the editing
 * view; this is the only way its values become a scenario.
 */
export function scenarioDraftFromForm(form: ScenarioFormState): ScenarioDraft {
  return {
    name: form.name,
    duration: form.termination_mode === 'iterations' ? '' : form.duration || '1m',
    ...(form.termination_mode ? { terminationMode: form.termination_mode } : {}),
    startDelay: form.start_delay,
    scenarioMode: form.scenario_mode,
    scriptShakeout: form.script_shakeout,
    resourceBaseline: form.resource_baseline,
    assignment: assignmentFromForm(form),
    goalConfig: goalConfigFromForm(form),
    runtimeSettings: runtimeSettingsFromForm(form),
    groups: form.groups.map(scenarioDraftGroupFromForm),
    ...(form.traffic_profile ? { trafficProfile: form.traffic_profile } : {}),
    ...(form.joint_evidence ? { jointEvidence: structuredClone(form.joint_evidence) } : {}),
    ...(form.telemetry_acceptance_policy_id ? { telemetryAcceptancePolicyId: form.telemetry_acceptance_policy_id } : {}),
    ...(form.telemetry_budget_policy_id ? { telemetryBudgetPolicyId: form.telemetry_budget_policy_id } : {}),
    ...(form.source_scenario_id ? { sourceScenarioId: form.source_scenario_id } : {}),
    ...(form.discard_stored_runtime ? { discardStoredRuntimeSettings: true } : {}),
  }
}

/**
 * The draft of a saved scenario, as TestHub and NewTestPage load it. A saved
 * scenario without groups stays without groups (the editor's starter group is
 * an editing aid, not part of the scenario).
 */
export function scenarioDraftFromStoredScenario(scenario: StoredScenario, options: { fallbackScriptId?: string } = {}): ScenarioDraft {
  const draft = scenarioDraftFromForm(scenarioFormStateFromStoredScenario(scenario, options.fallbackScriptId || ''))
  return scenario.scripts?.length ? draft : { ...draft, groups: [] }
}

// ---- Device groups ---------------------------------------------------------

/** Finds a group's script; undefined while it is not loaded. */
export type ScriptLookup = (scriptId: string) => Pick<StoredScript, 'protocol' | 'script'> | undefined

function everyUnchanged<T>(next: T[], previous: T[]): boolean {
  return next.every((group, index) => group === previous[index])
}

/**
 * Groups as they run, with what their author set for a group of one device:
 * the controller keeps its stages, ramps and initialization in a scenario, and
 * leaves them out of each run itself.
 */
function withAuthoredSingleDevices<T extends { vusers: number; singleDevice?: boolean; deviceCount?: number }>(asRun: T[], authored: T[]): T[] {
  return asRun.map((group, index) => group.singleDevice ? { ...authored[index], vusers: group.vusers, singleDevice: true, deviceCount: undefined } : group)
}

/** A form's groups as they run (resolveDeviceGroup); the same array when it has no device group. */
export function formGroupsAsRun(form: ScenarioFormState, scriptOf: ScriptLookup, shapeId = ''): ScenarioFormGroup[] {
  const scenario = runtimeSettingsFromForm(form)
  const shaped = Boolean(shapeId || form.goal_config?.workload_shape_config)
  const groups = form.groups.map(group => {
    const script = scriptOf(group.script_id)
    return resolveDeviceGroup(group, { protocol: script?.protocol, group: group.runtimeSettings, scenario, script: script?.script?.config, shaped, scenarioMode: form.scenario_mode })
  })
  return everyUnchanged(groups, form.groups) ? form.groups : groups
}

/** A form's groups as a save sends them: as they run, but one device keeps what was set for it. */
export function formGroupsToSave(form: ScenarioFormState, scriptOf: ScriptLookup, shapeId = ''): ScenarioFormGroup[] {
  return withAuthoredSingleDevices(formGroupsAsRun(form, scriptOf, shapeId), form.groups)
}

/** A draft as a create sends it, from the draft as it runs: one device keeps what was set for it, and the run says what it left out. */
export function draftToSend(asRun: ScenarioDraft, authored: ScenarioDraft): ScenarioDraft {
  return asRun === authored ? asRun : { ...asRun, groups: withAuthoredSingleDevices(asRun.groups, authored.groups) }
}

/** A draft with its groups as they run (resolveDeviceGroup); the same draft when it has no device group. */
export function draftAsRun(draft: ScenarioDraft, scriptOf: ScriptLookup): ScenarioDraft {
  const shaped = Boolean(draft.goalConfig.workload_shape_config)
  const groups = draft.groups.map(group => {
    const script = scriptOf(group.scriptId)
    // A group of a source run keeps that run's script snapshot, not the
    // library's script: the count the run reported speaks for it.
    const fromRun = group.revisionSourceGroupIndex !== undefined
    // The run does not say that its script's workload is open, whose groups
    // keep their stages with one device too: the library's script is the hint.
    const open = fromRun && group.singleDeviceCount && canonicalWorkloadModel(script?.script?.config?.run_logic?.workload_model) === 'open'
    return resolveDeviceGroup(open ? { ...group, singleDeviceCount: undefined } : group, {
      protocol: fromRun && (group.deviceCount || group.singleDeviceCount) ? 'appium' : script?.protocol,
      group: group.runtimeSettings,
      scenario: draft.runtimeSettings,
      script: fromRun ? undefined : script?.script?.config,
      shaped,
      scenarioMode: draft.scenarioMode,
    })
  })
  return everyUnchanged(groups, draft.groups) ? draft : { ...draft, groups }
}

type StoredGroup = StoredScenario['scripts'][number]
type ScenarioDraftSize = Pick<ScenarioDraftGroup, 'role' | 'vusers' | 'stages' | 'deviceCount' | 'singleDevice'> & Pick<StoredGroup, 'initialization' | 'ramp_up' | 'ramp_down'>

/**
 * A saved scenario with its device groups sized by their lists: a stored one
 * has 0 VUsers. rows replaces the override rows a run changed; its vusers, the
 * run's own count, only decides whether a group without stages runs one device.
 */
export function storedScenarioAsRun(
  scenario: StoredScenario,
  scriptOf: ScriptLookup,
  rows: { group?: (ref: StoredGroup) => StoredGroup['runtime_settings']; scenario?: StoredScenario['runtime_settings']; vusers?: (ref: StoredGroup) => number | undefined } = {},
): StoredScenario {
  if (!scenario.scripts?.length) return scenario
  const shaped = Boolean(scenario.workload_shape_id || scenario.goal_config?.workload_shape_config)
  const scripts = scenario.scripts.map(ref => {
    const script = scriptOf(ref.script_id)
    // Saved with a device list that is gone since: the controller's default count.
    const vusers = script?.protocol === 'appium' && ref.vusers === 0 && !ref.stages?.length ? storedGroupVUsers(ref) : ref.vusers
    const runVUsers = ref.stages?.length ? undefined : rows.vusers?.(ref)
    const sized = resolveDeviceGroup<ScenarioDraftSize>({ role: ref.role, vusers: runVUsers ?? ref.vusers ?? 0, stages: ref.stages, initialization: ref.initialization, ramp_up: ref.ramp_up, ramp_down: ref.ramp_down }, {
      protocol: script?.protocol ?? ref.protocol,
      group: rows.group ? rows.group(ref) : ref.runtime_settings,
      scenario: rows.scenario ?? scenario.runtime_settings,
      script: script?.script?.config,
      shaped,
      scenarioMode: scenario.scenario_mode,
    })
    if (sized.singleDevice) {
      return {
        ...ref, vusers: runVUsers === undefined ? sized.vusers : vusers, stages: sized.stages, ramp_up: sized.ramp_up, ramp_down: sized.ramp_down, initialization: sized.initialization, single_device: true,
        ...(ref.stages?.length && !sized.stages?.length ? { single_device_stages: ref.stages } : {}),
      }
    }
    if (sized.deviceCount) return { ...ref, role: sized.role, vusers: sized.vusers, stages: sized.stages, device_count: sized.deviceCount }
    return vusers === ref.vusers ? ref : { ...ref, vusers }
  })
  return everyUnchanged(scripts, scenario.scripts) ? scenario : { ...scenario, scripts }
}

// ---- Group identity --------------------------------------------------------

/** Moves a group; see scenarioDraftReducer's moveGroup. */
export function moveScenarioDraftGroup(draft: ScenarioDraft, from: number, to: number): ScenarioDraft {
  return scenarioDraftReducer(draft, { type: 'moveGroup', from, to })
}

// ---- Projections -----------------------------------------------------------

export type ScenarioUpsertContext = {
  projectId?: string
  workloadShapeId?: string
  /** Replaces the draft's name when it is blank (an unnamed draft still saves). */
  fallbackName?: string
}

/** The scenario save request. */
export function scenarioUpsertPayload(draft: ScenarioDraft, context: ScenarioUpsertContext = {}): ScenarioUpsertPayload {
  return buildScenarioUpsertPayload({
    name: draft.name || context.fallbackName || '',
    projectId: context.projectId,
    workloadShapeId: context.workloadShapeId,
    duration: draft.duration,
    termination_mode: draft.terminationMode,
    startDelay: draft.startDelay,
    scenarioMode: draft.scenarioMode,
    scriptShakeout: draft.scriptShakeout,
    resourceBaseline: draft.resourceBaseline,
    assignment: draft.assignment,
    groups: draft.groups,
    goalConfig: draft.goalConfig,
    runtimeSettings: draft.runtimeSettings,
    trafficProfile: draft.trafficProfile,
    jointEvidence: draft.jointEvidence,
    telemetryAcceptancePolicyId: draft.telemetryAcceptancePolicyId,
    telemetryBudgetPolicyId: draft.telemetryBudgetPolicyId,
    sourceScenarioId: draft.sourceScenarioId,
    discardStoredRuntimeSettings: draft.discardStoredRuntimeSettings,
  })
}

export type ScenarioCreateContext = {
  analysisPolicySelections?: RunAnalysisPolicySelections
  projectId?: string
  folderId?: string | null
  monitorBindings?: MonitorBinding[]
  elkConnectionId?: string
  dynatraceConnectionId?: string
}

/**
 * The run creation request. A revision draft carries its source run's
 * context: ownership fields come from it, and source-owned values the draft
 * explicitly emptied are sent as clears rather than omitted (omission
 * inherits).
 */
export function scenarioCreatePayload(draft: ScenarioDraft, context: ScenarioCreateContext = {}): CreateTestPayload {
  const revision = draft.revisionContext
  return buildCreateTestPayload({
    name: draft.name,
    duration: draft.duration,
    termination_mode: draft.terminationMode,
    startDelay: draft.startDelay,
    scenarioMode: draft.scenarioMode,
    scriptShakeout: draft.scriptShakeout,
    resourceBaseline: draft.resourceBaseline,
    assignment: draft.assignment,
    groups: draft.groups,
    goalConfig: draft.goalConfig,
    runtimeSettings: draft.runtimeSettings,
    trafficProfile: draft.trafficProfile,
    jointEvidence: draft.jointEvidence,
    telemetryAcceptancePolicyId: draft.telemetryAcceptancePolicyId,
    telemetryBudgetPolicyId: draft.telemetryBudgetPolicyId,
    applicationId: revision?.applicationId,
    releaseId: revision?.releaseId,
    scenarioId: revision?.scenarioId,
    revisionSourceTestId: revision?.sourceTestId,
    sourceGoalConfigPresent: revision?.sourceGoalConfigPresent,
    sourceRuntimeSettingsPresent: revision?.sourceRuntimeSettingsPresent,
    sourceStartDelayPresent: revision?.sourceStartDelayPresent,
    projectId: revision?.projectId ?? context.projectId,
    folderId: revision ? revision.folderId : context.folderId,
    dataPools: revision ? revision.dataPools : draft.dataPools,
    monitorBindings: context.monitorBindings,
    analysisPolicySelections: context.analysisPolicySelections ?? revision?.analysisPolicySelections,
    elkConnectionId: context.elkConnectionId,
    dynatraceConnectionId: context.dynatraceConnectionId,
  })
}

/**
 * The capacity estimate request: the run the draft would create. A host
 * selection without hosts is still being authored, so it is estimated as
 * automatic placement in the same pool, with the same labels and loss
 * tolerance, rather than refused. A new run's data pool bindings are left
 * out: the estimate never reads pool content, and binding them would make
 * the controller load every bound pool on each edit (the save checks them).
 */
export function scenarioEstimateRequest(draft: ScenarioDraft, context: ScenarioCreateContext = {}): CreateTestPayload {
  const pending = draft.assignment.mode === 'specific_hosts' && (draft.assignment.selected_targets || []).length === 0
  const payload = scenarioCreatePayload(pending ? { ...draft, assignment: { ...draft.assignment, mode: 'auto', selected_targets: [] } } : draft, context)
  if (!draft.revisionContext) delete payload.data_pools
  // A capacity estimate does not depend on the telemetry policies.
  delete payload.telemetry_acceptance_policy_id
  delete payload.telemetry_budget_policy_id
  return payload
}

/**
 * The groups of the live composition timeline: the draft groups exactly as
 * they would be saved.
 */
export function scenarioTimelineGroups(groups: ScenarioDraftGroup[]): CompositionTimelineGroup[] {
  return groups.map(group => ({
    name: group.name,
    script_id: group.scriptId,
    ...(group.startOffset ? { start_offset: group.startOffset } : {}),
    ...(group.rampUp ? { ramp_up: group.rampUp } : {}),
    ...(group.rampDown ? { ramp_down: group.rampDown } : {}),
    vusers: group.vusers,
    ...(group.deviceCount ? { device_count: group.deviceCount } : {}),
    ...(group.stages?.length ? { stages: group.stages } : {}),
    ...(group.role ? { role: group.role } : {}),
  }))
}

/** The planned load profile of a draft (VUsers over time, baseline phases). */
export function scenarioLoadPreview(draft: ScenarioDraft): RunLoadProfilePreview {
  const groups: ScenarioScriptGroup[] = draft.groups.map((group, order) => ({
    script_id: group.scriptId,
    name: group.name,
    order,
    vusers: group.vusers,
    ramp_up: group.rampUp,
    ramp_down: group.rampDown,
    start_offset: group.startOffset,
    stages: group.stages,
    initialization: group.initialization,
    ...(group.role ? { role: group.role } : {}),
  }))
  return buildRunLoadProfilePreview(groups, draft.duration, draft.startDelay, draft.resourceBaseline, draft.trafficProfile, draft.scenarioMode, draft.goalConfig.target_average_tps)
}
