import type {
  GeneratorAssignmentSettings,
  GoalConfig,
  ParameterOverrides,
  RuntimeSettingsOverride,
  ScenarioRuntimeSettingsDraft,
  StoredScenario,
  StoredScript,
} from '../types'
import type { ScenarioFormGroup, ScenarioFormState } from '../types/scenarioAuthoring'
import { DEFAULT_GROUP_VUSERS, type ScenarioSeed } from './scenarioWizardUtils'
import { type PartialRuntimeSettingsOverride } from '../types/runtimeSettings'
import {
  applyRuntimeOverrideEdit,
  effectiveRuntimeSection,
  isFieldOverridden,
  isPartialRuntimeDraft,
  overrideFieldValue,
  overrideFromRuntimeDraft,
  partialRuntimeOverrideFromDraft,
  prepareRuntimeOverrideReader,
  resetOverrideField,
  resolveRuntimeRowsValue,
  runtimeDraftFromOverride,
  runtimeDraftOwnsIterations,
  runtimeOverrideFieldPaths,
  setOverrideField,
  upgradeRuntimeDraftToPartial,
} from './runtimeSettingsModel'
import { canonicalThinkTimeType, thinkTimeConfigForType } from './thinkTimeConfig'
import { observerShapeSize, observerWithinShape } from './observerGroupModel'
import { withoutRedactionMasks } from './draftCredentialGuard'

export function cloneAssignment(
  assignment?: GeneratorAssignmentSettings,
): GeneratorAssignmentSettings | undefined {
  if (!assignment) return undefined
  return {
    ...assignment,
    java_host: assignment.java_host ? { ...assignment.java_host } : undefined,
    selected_targets: assignment.selected_targets ? [...assignment.selected_targets] : undefined,
    region_weights: assignment.region_weights ? { ...assignment.region_weights } : undefined,
    load_zone_weights: assignment.load_zone_weights ? { ...assignment.load_zone_weights } : undefined,
    required_labels: assignment.required_labels ? { ...assignment.required_labels } : undefined,
  }
}

// A new group, named for its place after the first, running scriptId.
export function emptyScenarioGroup(scriptId = '', index = 0): ScenarioFormGroup {
  return {
    name: index === 0 ? '' : `Group ${index + 1}`,
    script_id: scriptId,
    vusers: DEFAULT_GROUP_VUSERS,
    ramp_up: '',
		ramp_down: '',
		start_offset: '',
    stages: [],
    initialization: 'at_runtime',
  }
}

// The form a new scenario starts from in the Scenario Builder.
export function emptyScenarioForm(scriptId = ''): ScenarioFormState {
  return {
    name: '',
    duration: '1m',
    start_delay: '',
    groups: [emptyScenarioGroup(scriptId)],
    scenario_mode: 'vuser_driven',
    script_shakeout: false,
    resource_baseline: false,
    // These are defaults for a new owned draft, not an edit-time replacement.
    goal_config: { early_stop: { enabled: false, error_rate_pct: 5, breach_window: '1m' } },
  }
}

/**
 * True when applying `incomingGroups` would replace or drop a script the operator
 * already chose. Groups without a script are free to be filled.
 */
export function scenarioScriptConflict(
  currentGroups: Array<Pick<ScenarioFormGroup, 'script_id'>>,
  incomingGroups: Array<Pick<ScenarioFormGroup, 'script_id'>>,
): boolean {
  return currentGroups.some((group, index) => Boolean(group.script_id) && incomingGroups[index]?.script_id !== group.script_id)
}

// The controller's defaults for a group whose count was not given. A stored 0
// is a device group's (its list sizes it), and shows once the list is gone.
export function storedGroupVUsers(group: { vusers?: number; role?: 'load' | 'observer' }): number {
  return Number(group.vusers) || (group.role === 'observer' ? 2 : 10)
}

export function ensureScenarioGroups(groups: ScenarioFormGroup[]): ScenarioFormGroup[] {
  const nextGroups = groups.length > 0 ? groups : [emptyScenarioGroup()]
  return nextGroups.map((group, index) => ({
    ...group,
    name: group.name || (index === 0 ? '' : `Group ${index + 1}`),
    script_id: group.script_id || '',
    vusers: storedGroupVUsers(group),
    ramp_up: group.ramp_up || '',
		ramp_down: group.ramp_down || '',
		start_offset: group.start_offset || '',
    stages: group.stages || [],
    initialization: group.initialization || 'at_runtime',
    assignment: group.assignment,
  }))
}

/**
 * A copied scenario laid over a draft whose scripts the author keeps: the
 * copy's load model and settings, the draft's scripts and the data bindings
 * those scripts read.
 */
function hasParameterOverrides(overrides?: ParameterOverrides): boolean {
  return Boolean(overrides && Object.values(overrides).some(patch => patch && Object.values(patch).some(value => value !== undefined)))
}

export interface MergeCloneResult {
  form: ScenarioFormState
  /** Groups whose copied parameter overrides were not applied (another script). */
  droppedOverrideGroups: string[]
  /** Groups whose masked stored credentials were cleared for re-entry. */
  credentialsCleared: string[]
}

/**
 * Copy from scenario with "Keep my scripts": the copy's groups keep the
 * author's script, name, initialization and role by position. A group's
 * runtime row comes from the source group the server restores its masked
 * credentials from (same script and name, else the unambiguous same-script
 * group: sourceGroupForRequested); with none, the row at
 * its position is used without its masked credentials, so a group never
 * carries one source group's settings with another's credentials. Parameter
 * overrides come from the same source group, or from the one at its position
 * when that has the same script; a source group's overrides that no group
 * took are reported under the group the author kept at its position.
 */

/**
 * The source group the server restores a requested group's masked credentials from
 * (pkg/api/runtime_mask.go existingGroupRef): the one with the same script and trimmed
 * name, else the only source group on that script when exactly one requested group uses
 * it and neither group's name is still present on the other side.
 */
function sourceGroupForRequested(
  source: readonly ScenarioFormGroup[],
  requested: ReadonlyArray<Pick<ScenarioFormGroup, 'script_id' | 'name'>>,
  index: number,
): ScenarioFormGroup | undefined {
  const group = requested[index]
  if (!group) return undefined
  const groupName = (group.name ?? '').trim()
  const exact = source.find(candidate => candidate.script_id === group.script_id && (candidate.name ?? '').trim() === groupName)
  if (exact) return exact
  if (requested.filter(candidate => candidate.script_id === group.script_id).length !== 1) return undefined
  if (source.some(candidate => (candidate.name ?? '').trim() === groupName)) return undefined
  const sameScript = source.filter(candidate => candidate.script_id === group.script_id)
  if (sameScript.length !== 1) return undefined
  const matchName = (sameScript[0].name ?? '').trim()
  if (requested.some(candidate => (candidate.name ?? '').trim() === matchName)) return undefined
  return sameScript[0]
}

export function mergeCloneWithScriptSelections(current: ScenarioFormState, cloned: ScenarioFormState): MergeCloneResult {
  const credentialsCleared: string[] = []
  const appliedOverrideSources = new Set<ScenarioFormGroup>()
  // The groups the save will request, in order: the author's script and name where kept,
  // the copy's group elsewhere, then the author's groups beyond the copy's.
  const requested = [
    ...cloned.groups.map((clonedGroup, index) => {
      const authoredGroup = current.groups[index]
      return authoredGroup?.script_id ? authoredGroup : clonedGroup
    }),
    ...current.groups.slice(cloned.groups.length).filter(group => group.script_id),
  ]
  const groups = cloned.groups.map((clonedGroup, index) => {
    const authoredGroup = current.groups[index]
    if (!authoredGroup?.script_id) {
      appliedOverrideSources.add(clonedGroup)
      return clonedGroup
    }
    const sameGroup = sourceGroupForRequested(cloned.groups, requested, index)
    const overrideSource = sameGroup ?? (clonedGroup.script_id === authoredGroup.script_id ? clonedGroup : undefined)
    if (overrideSource) appliedOverrideSources.add(overrideSource)
    const parameterOverrides = overrideSource && hasParameterOverrides(overrideSource.parameterOverrides)
      ? overrideSource.parameterOverrides
      : (hasParameterOverrides(authoredGroup.parameterOverrides) ? authoredGroup.parameterOverrides : undefined)
    const parameterOverridesScriptId = parameterOverrides
      ? (authoredGroup.parameterOverridesScriptId || authoredGroup.script_id)
      : undefined
    const baseCloned = { ...clonedGroup }
    delete baseCloned.parameterOverrides
    delete baseCloned.parameterOverridesScriptId
    const merged: ScenarioFormGroup = {
      ...baseCloned,
      name: authoredGroup.name,
      script_id: authoredGroup.script_id,
      initialization: authoredGroup.initialization,
      role: authoredGroup.role,
      ...(parameterOverrides ? { parameterOverrides, ...(parameterOverridesScriptId ? { parameterOverridesScriptId } : {}) } : {}),
    }
    if (sameGroup) {
      return { ...merged, runtimeSettings: sameGroup.runtimeSettings ? structuredClone(sameGroup.runtimeSettings) : undefined }
    }
    const { group, cleared } = scenarioGroupWithoutMaskedCredentials(merged)
    if (cleared) credentialsCleared.push(group.name || `Group ${index + 1}`)
    return group
  })
  const droppedOverrideGroups = cloned.groups.flatMap((clonedGroup, index) => (
    !appliedOverrideSources.has(clonedGroup) && hasParameterOverrides(clonedGroup.parameterOverrides)
      ? [current.groups[index]?.name || clonedGroup.name || `Group ${index + 1}`]
      : []
  ))
  for (const authoredGroup of current.groups.slice(cloned.groups.length)) {
    if (authoredGroup.script_id) groups.push(authoredGroup)
  }
  return {
    form: {
      ...cloned,
      name: current.name.trim() ? current.name : cloned.name,
      groups: ensureScenarioGroups(groups),
    },
    droppedOverrideGroups,
    credentialsCleared,
  }
}

/**
 * Rebuild the shape-controlled group fields without discarding advanced group
 * configuration already authored by the operator.
 */
export function reseedScenarioGroups(
  seedGroups: ScenarioSeed['groups'],
  previousGroups: ScenarioFormGroup[],
  protocolOf?: (group: ScenarioFormGroup) => string | undefined,
): ScenarioFormGroup[] {
  const groups = seedGroups && seedGroups.length > 0 ? seedGroups : [{ name: '', vusers: DEFAULT_GROUP_VUSERS }]
  const seededGroups = groups.map((group, index) => {
    const previous = previousGroups[index]
    // An observer keeps its own size: a shape's seed sizes the load. It
    // follows the seed's timeline, capped at that size.
    const observerSize = previous?.role === 'observer' ? observerShapeSize(previous.vusers, protocolOf?.(previous)) : 0
    const observer = observerSize && group.stages?.length ? observerWithinShape(structuredClone(group.stages), observerSize) : undefined
    return {
      name: group.name || previous?.name || (index === 0 ? '' : `Group ${index + 1}`),
      // A newly introduced shape group has no safe script mapping. Reusing the
      // first group's script silently turns an incomplete shape into an
      // executable duplicate workload.
      script_id: previous?.script_id || '',
      role: previous?.role,
      vusers: observer?.vusers || observerSize || group.vusers || previous?.vusers || DEFAULT_GROUP_VUSERS,
      ramp_up: group.ramp_up || '',
			ramp_down: group.ramp_down || '',
			start_offset: previous?.start_offset || '',
      stages: observer?.stages ?? (group.stages ? structuredClone(group.stages) : []),
      iterations: group.iterations ?? previous?.iterations,
      initialization: previous?.initialization || 'at_runtime',
      runtimeSettings: previous?.runtimeSettings ? structuredClone(previous.runtimeSettings) : undefined,
      assignment: cloneAssignment(previous?.assignment),
      transactionResponseTimeSlaMs: previous?.transactionResponseTimeSlaMs,
    }
  })
  const preservedExtraGroups = previousGroups.slice(groups.length).map(group => ({
    ...group,
    stages: structuredClone(group.stages || []),
    runtimeSettings: group.runtimeSettings ? structuredClone(group.runtimeSettings) : undefined,
    assignment: cloneAssignment(group.assignment),
  }))
  return ensureScenarioGroups([...seededGroups, ...preservedExtraGroups])
}

/**
 * The scenario-wide runtime defaults a form authors, as the runtime editor's
 * draft. The form keeps only the canonical override (runtime_settings): every
 * editor writes it directly, so nothing is reconstructed from display fields.
 * A legacy alias is dropped where its canonical section is authored (the
 * controller refuses the two disagreeing): top-level iterations and
 * auto_transactions under run_logic, log_level under log, and the legacy
 * browser block under browser_config.
 */
export function runtimeSettingsFromForm(form: ScenarioFormState): ScenarioRuntimeSettingsDraft {
  const draft = runtimeDraftFromOverride(form.runtime_settings)
  if (!draft) return { log_level: '', auto_transactions: '' }
  return {
    ...draft,
    ...(draft.run_logic !== undefined ? { iterations: undefined, auto_transactions: '' } : {}),
    ...(draft.log !== undefined ? { log_level: '' } : {}),
    ...(draft.browser_config !== undefined ? { browser: undefined } : {}),
  }
}

/** Replaces the scenario-wide runtime defaults with the runtime editor's draft. */
export function replaceScenarioRuntimeDefaults(
  form: ScenarioFormState,
  next?: ScenarioRuntimeSettingsDraft,
): ScenarioFormState {
  return { ...form, runtime_settings: overrideFromRuntimeDraft(next) }
}

/**
 * A form group after the runtime editor replaces its runtime settings. When the
 * settings own the iteration count the compact field is cleared, so the count
 * is never sent twice. A partial run-logic edit that leaves iterations alone
 * keeps the group's own count by listing it as run_logic.iterations, because
 * the draft builders read any run_logic section as owning iterations.
 */
export function scenarioGroupWithRuntimeSettings(
  group: ScenarioFormGroup,
  next: ScenarioRuntimeSettingsDraft | undefined,
): ScenarioFormGroup {
  let runtimeSettings = next
  if (runtimeSettings && isPartialRuntimeDraft(runtimeSettings) && group.iterations !== undefined
    && runtimeSettings.run_logic !== undefined && !isFieldOverridden(runtimeSettings, 'run_logic.iterations')) { // runtime-row-v1-write: presence of the listed section, paired with isFieldOverridden
    runtimeSettings = setOverrideField(runtimeSettings, 'run_logic.iterations', group.iterations)
  }
  return {
    ...group,
    ...(runtimeDraftOwnsIterations(runtimeSettings) ? { iterations: undefined } : {}),
    runtimeSettings,
  }
}

export type ScenarioErrorHandlingFlag = 'continue_on_error' | 'snapshot_on_error'

const ERROR_HANDLING_KEYS = [
  'continue_on_error',
  'snapshot_on_error',
  'fail_transaction_on_error_message',
  'max_retries',
  'retry_delay_ms',
  'retry_backoff',
  'retry_on',
  'honor_retry_after',
  'retry_after_max_ms',
] as const

/**
 * Sets an error-handling default (undefined clears it back to inherit). Only
 * that flag is listed in override_fields, so toggling it never replaces the
 * scripts' retry and snapshot settings with a one-field section.
 */
export function withScenarioErrorHandlingFlag(form: ScenarioFormState, flag: ScenarioErrorHandlingFlag, value: boolean | undefined): ScenarioFormState {
  const draft = runtimeDraftFromOverride(form.runtime_settings)
  const path = `error_handling.${flag}`
  const next = value === undefined ? resetOverrideField(draft, path) : setOverrideField(draft, path, value)
  return { ...form, runtime_settings: overrideFromRuntimeDraft(next) }
}

/**
 * The scenario default an error-handling select shows, read through the shared row resolver: ''
 * when the scenario row does not set it (each script's own setting applies), else 'true' or
 * 'false'. A whole error_handling section (v1, or listed whole in override_fields) applies whole, so a snapshot flag it omits runs as false;
 * an omitted continue-on-error stays on, as the scenario policy says.
 */
export function scenarioErrorHandlingSelectValue(row: RuntimeSettingsOverride | undefined, flag: ScenarioErrorHandlingFlag): '' | 'true' | 'false' {
  const { index, value } = resolveRuntimeRowsValue(`error_handling.${flag}`, [row])
  if (index < 0) return ''
  if (typeof value === 'boolean') return value ? 'true' : 'false'
  // The row supplies the path without a value: a v1 section, or a partial row listing the whole
  // section (a v1 row upgraded by a toggle), applies whole, so the snapshot flag runs false.
  return flag === 'snapshot_on_error' ? 'false' : ''
}

/** JSON.stringify([first, ...rest]) for a first entry already serialized as firstJson. */
export function jsonArrayAfter(firstJson: string, rest: readonly unknown[]): string {
  return `[${[firstJson, ...rest.map(value => JSON.stringify(value) ?? 'null')].join(',')}]`
}

/**
 * The identity of the scripts a scenario's groups use, body included: load-model validation goes
 * stale when it changes. Groups without a listed script contribute null.
 */
export function scenarioConstituentScriptsFingerprint(scriptIds: ReadonlyArray<string | null | undefined>, scripts: readonly StoredScript[]): string {
  return JSON.stringify(scriptIds.map(scriptId => {
    const script = scriptId ? scripts.find(candidate => candidate.id === scriptId) : undefined
    return script ? [script.id, script.version, script.protocol, script.authoring_health, script.script] : null
  }))
}

const GOAL_BOUNDS = ['target_average_tps', 'min_vusers', 'max_vusers', 'p95_latency_ms', 'max_error_pct'] as const

/**
 * The goal after a load-model adaptation: each throughput, VUser, latency or
 * error bound the adaptation sets replaces the authored one; every other goal
 * field is kept.
 */
export function withAdaptedGoalBounds(current: GoalConfig | undefined, adapted: GoalConfig | undefined): GoalConfig | undefined {
  if (!adapted) return current
  const next: GoalConfig = { ...(current || {}) }
  for (const key of GOAL_BOUNDS) {
    if (adapted[key] !== undefined) next[key] = adapted[key] as never
  }
  return Object.keys(next).length > 0 ? next : undefined
}

/** The runtime fragments a starter template, workload shape or adapted load model seeds. */
export type ScenarioSeedRuntime = Pick<ScenarioSeed, 'pacing' | 'think_time' | 'runtime_settings' | 'iterations' | 'log_level' | 'auto_transactions' | 'continue_on_error' | 'snapshot_on_error'>

/**
 * The scenario runtime defaults after a seed: a seed's runtime_settings
 * replaces the current defaults, except the authored iterations, log level,
 * auto transactions and error-handling flags it does not set itself, and its
 * pacing, think time, iterations, logging, auto-transaction and error-handling
 * fragments are then applied over them. A fragment of the same pacing or think-time type keeps the current
 * section's other fields; a different type replaces the section. Iterations,
 * log level and auto transactions go where the defaults already author them
 * (run_logic and log), else to their top-level fields.
 */
export function seededScenarioRuntime(current: RuntimeSettingsOverride | undefined, seedInput: ScenarioSeedRuntime): RuntimeSettingsOverride | undefined {
  const seed = withFlagOnlyErrorHandlingAsPaths(seedInput)
  const partialCurrent = isPartialRuntimeDraft(current as PartialRuntimeSettingsOverride | undefined)
  const partialSeed = isPartialRuntimeDraft(seed.runtime_settings as PartialRuntimeSettingsOverride | undefined)
  // A flag written into a v1 row that already has an error_handling section
  // keeps that section's meaning; one written into a row without one would
  // create a flags-only section.
  const base = seed.runtime_settings ?? current
  // runtime-row-v1-write-begin: whether the v1 merge below may run, decided on v1 section presence
  const seedsFlag = (seed.continue_on_error !== undefined || seed.snapshot_on_error !== undefined) && base?.error_handling == null
  const carriesFlag = Boolean(seed.runtime_settings && seed.runtime_settings.error_handling == null
    && ERROR_HANDLING_KEYS.some(key => current?.error_handling?.[key] !== undefined))
  // runtime-row-v1-write-end
  // A partial row stays partial, and such a flag is written as its own path.
  if (partialCurrent || partialSeed || seedsFlag || carriesFlag) return seededPartialScenarioRuntime(current, seed)
  const runtime: RuntimeSettingsOverride = structuredClone(seed.runtime_settings ?? current ?? {})
  if (seed.runtime_settings && current) carryAuthoredRuntime(runtime, current)
  if (seed.pacing?.type) {
    const sameType = runtime.pacing?.type === seed.pacing.type
    runtime.pacing = { ...(sameType ? runtime.pacing : {}), ...seed.pacing, type: seed.pacing.type } as NonNullable<RuntimeSettingsOverride['pacing']>
  }
  const thinkTimeType = canonicalThinkTimeType(seed.think_time?.type)
  if (seed.think_time && thinkTimeType) {
    const sameType = canonicalThinkTimeType(runtime.think_time?.type ?? undefined) === thinkTimeType
    runtime.think_time = thinkTimeConfigForType({ ...(sameType ? runtime.think_time : {}), ...seed.think_time }, thinkTimeType)
  }
  if (seed.iterations !== undefined) {
    if (runtime.run_logic) runtime.run_logic = { ...runtime.run_logic, iterations: seed.iterations }
    else runtime.iterations = seed.iterations
  }
  if (seed.log_level !== undefined) {
    if (runtime.log) runtime.log = { ...runtime.log, level: seed.log_level || undefined }
    else runtime.log_level = seed.log_level || undefined
  }
  if (seed.auto_transactions !== undefined) {
    if (runtime.run_logic) runtime.run_logic = { ...runtime.run_logic, auto_transactions: seed.auto_transactions || undefined }
    else runtime.auto_transactions = seed.auto_transactions || undefined
  }
  for (const flag of ['continue_on_error', 'snapshot_on_error'] as const) {
    if (seed[flag] === undefined) continue
    runtime.error_handling = { ...(runtime.error_handling ?? {}), [flag]: seed[flag] }
  }
  return Object.values(runtime).some(entry => entry !== undefined) ? runtime : undefined
}

const ERROR_FLAG_KEYS = ['continue_on_error', 'snapshot_on_error'] as const

const SEED_SECTION_LABELS: Readonly<Record<string, string>> = {
  base_url: 'Base URL',
  http: 'HTTP',
  env: 'Environment variables',
  pacing: 'Pacing',
  think_time: 'Think time',
  log: 'Logging',
  run_logic: 'Run logic',
  error_handling: 'Error handling',
  browser: 'Browser',
  browser_config: 'Browser',
  redaction_rules: 'Redaction rules',
}

function seedSectionLabel(path: string) {
  const section = path.split('.')[0]
  const label = SEED_SECTION_LABELS[section] ?? section.replace(/_/g, ' ')
  return label.charAt(0).toUpperCase() + label.slice(1)
}

// The leaves a row's override paths hold, keyed by full path, so a v1 section and the same
// values carried as single paths compare equal.
function runtimeRowLeaves(row: RuntimeSettingsOverride | undefined): Map<string, string> {
  const reader = prepareRuntimeOverrideReader(row as PartialRuntimeSettingsOverride | undefined)
  const leaves = new Map<string, string>()
  const visit = (path: string, value: unknown) => {
    if (value === undefined || value === null) return
    if (typeof value === 'object' && !Array.isArray(value)) {
      for (const [key, child] of Object.entries(value)) visit(`${path}.${key}`, child)
      return
    }
    leaves.set(path, JSON.stringify(value))
  }
  for (const path of reader.fields) visit(path, reader.value(path))
  return leaves
}

/**
 * The authored scenario runtime sections (labels, in authored order) a seed's runtime_settings
 * replaces: a template is a complete runtime profile, so only the carried settings
 * (seededScenarioRuntime) survive. Empty when the seed has no runtime_settings, so nothing
 * authored is replaced.
 */
export function scenarioRuntimeSectionsReplacedBySeed(current: RuntimeSettingsOverride | undefined, seed: ScenarioSeedRuntime): string[] {
  if (!seed.runtime_settings || !current) return []
  const after = runtimeRowLeaves(seededScenarioRuntime(current, seed))
  const labels: string[] = []
  for (const [path, value] of runtimeRowLeaves(current)) {
    if (after.get(path) === value) continue
    const label = seedSectionLabel(path)
    if (!labels.includes(label)) labels.push(label)
  }
  return labels
}

/**
 * A v1 seed row whose error_handling holds only the two flags (the chaos starter template as
 * older APIs serve it) is converted to the partial row that lists them as their own paths: as a
 * v1 section it would be applied whole and replace each script's retry policy and
 * fail_transaction_on_error_message. Every other section keeps applying whole.
 */
function withFlagOnlyErrorHandlingAsPaths(seed: ScenarioSeedRuntime): ScenarioSeedRuntime {
  const row = seed.runtime_settings
  // runtime-row-v1-write-begin: only a v1 row (partial rows return first) is read by section
  if (!row || isPartialRuntimeDraft(row as PartialRuntimeSettingsOverride) || !row.error_handling) return seed
  const set = Object.entries(row.error_handling).filter(([, value]) => value !== undefined && value !== null)
  // runtime-row-v1-write-end
  if (set.length === 0 || set.some(([key]) => !(ERROR_FLAG_KEYS as readonly string[]).includes(key))) return seed
  const rest = structuredClone(row)
  delete rest.error_handling
  let draft = upgradeRuntimeDraftToPartial(runtimeDraftFromOverride(rest))
  for (const [key, value] of set) draft = setOverrideField(draft, `error_handling.${key}`, value)
  return { ...seed, runtime_settings: partialRuntimeOverrideFromDraft(draft) as RuntimeSettingsOverride }
}

/**
 * seededScenarioRuntime for partial rows: the same rules, each written as its
 * own path. A seed's runtime_settings replaces the current defaults (a v1 seed
 * is converted without changing its meaning), the current row's authored
 * iterations, log level, auto transactions, error-handling flags and browser
 * settings carry over where the seed leaves them unset, and pacing and think
 * time fragments of a different type replace their whole section, as they do in a v1 row
 * (a pacing fragment of the row's own effective type is written leaf by leaf, so a row
 * listing only pacing.type keeps inheriting the rest of the section).
 */
function seededPartialScenarioRuntime(current: RuntimeSettingsOverride | undefined, seed: ScenarioSeedRuntime): RuntimeSettingsOverride | undefined {
  const currentDraft = runtimeDraftFromOverride(current)
  let draft = upgradeRuntimeDraftToPartial(runtimeDraftFromOverride(seed.runtime_settings ?? current))
  if (seed.runtime_settings && currentDraft) {
    for (const path of ['run_logic.iterations', 'log.level', 'run_logic.auto_transactions', ...ERROR_HANDLING_KEYS.map(key => `error_handling.${key}`)]) {
      if (overrideFieldValue(draft, path) !== undefined || !isFieldOverridden(currentDraft, path)) continue
      const value = overrideFieldValue(currentDraft, path)
      if (value !== undefined) draft = setOverrideField(draft, path, value)
    }
    if (!isFieldOverridden(draft, 'browser')) {
      for (const path of runtimeOverrideFieldPaths(currentDraft).filter(field => field === 'browser' || field.startsWith('browser.'))) {
        draft = setOverrideField(draft, path, overrideFieldValue(currentDraft, path))
      }
    }
  }
  if (seed.pacing?.type) {
    // The row's own effective pacing, whether it lists the section whole or only leaves in it.
    const pacing = effectiveRuntimeSection<RuntimeSettingsOverride['pacing']>('pacing', [draft])
    if (pacing?.type === seed.pacing.type) {
      // Same type: write only the leaves the seed supplies, so a row that lists only
      // pacing.type (and inherits the script's interval) is not widened to the whole section.
      const leaves = Object.fromEntries(Object.entries(seed.pacing).filter(([, value]) => value !== undefined))
      draft = applyRuntimeOverrideEdit(draft, 'pacing', leaves)
    } else {
      draft = setOverrideField(draft, 'pacing', { ...seed.pacing, type: seed.pacing.type })
    }
  }
  const thinkTimeType = canonicalThinkTimeType(seed.think_time?.type)
  if (seed.think_time && thinkTimeType) {
    const thinkTime = overrideFieldValue(draft, 'think_time') as RuntimeSettingsOverride['think_time'] | undefined
    const sameType = canonicalThinkTimeType(thinkTime?.type ?? undefined) === thinkTimeType
    draft = setOverrideField(draft, 'think_time', thinkTimeConfigForType({ ...(sameType ? thinkTime : {}), ...seed.think_time }, thinkTimeType))
  }
  if (seed.iterations !== undefined) draft = setOverrideField(draft, 'run_logic.iterations', seed.iterations)
  if (seed.log_level !== undefined) {
    draft = seed.log_level ? setOverrideField(draft, 'log.level', seed.log_level) : resetOverrideField(draft, 'log.level')
  }
  if (seed.auto_transactions !== undefined) {
    draft = seed.auto_transactions
      ? setOverrideField(draft, 'run_logic.auto_transactions', seed.auto_transactions)
      : resetOverrideField(draft, 'run_logic.auto_transactions')
  }
  for (const flag of ['continue_on_error', 'snapshot_on_error'] as const) {
    if (seed[flag] !== undefined) draft = setOverrideField(draft, `error_handling.${flag}`, seed[flag])
  }
  return overrideFromRuntimeDraft(draft)
}

// carryAuthoredRuntime keeps the current iterations, log level, auto
// transactions, error-handling flags and browser settings that a seed's
// runtime_settings leaves unset (a template never resets a continue-on-error
// opt-out or a scenario's device profile), where runtime authors them. Only the
// v1 branch of seededScenarioRuntime calls it.
// runtime-row-v1-write-begin
function carryAuthoredRuntime(runtime: RuntimeSettingsOverride, current: RuntimeSettingsOverride) {
  const iterations = current.run_logic?.iterations ?? current.iterations
  if (iterations !== undefined && runtime.run_logic?.iterations === undefined && runtime.iterations === undefined) {
    if (runtime.run_logic) runtime.run_logic = { ...runtime.run_logic, iterations }
    else runtime.iterations = iterations
  }
  const level = current.log?.level ?? current.log_level
  if (level !== undefined && runtime.log?.level === undefined && runtime.log_level === undefined) {
    if (runtime.log) runtime.log = { ...runtime.log, level }
    else runtime.log_level = level
  }
  const autoTransactions = current.run_logic?.auto_transactions ?? current.auto_transactions
  if (autoTransactions !== undefined && runtime.run_logic?.auto_transactions === undefined && runtime.auto_transactions === undefined) {
    if (runtime.run_logic) runtime.run_logic = { ...runtime.run_logic, auto_transactions: autoTransactions }
    else runtime.auto_transactions = autoTransactions
  }
  for (const flag of ERROR_HANDLING_KEYS) {
    const value = current.error_handling?.[flag]
    if (value !== undefined && runtime.error_handling?.[flag] === undefined) {
      runtime.error_handling = {
        ...(runtime.error_handling ?? {}),
        [flag]: Array.isArray(value) ? [...value] : value,
      }
    }
  }
  if (runtime.browser_config === undefined && runtime.browser === undefined) {
    if (current.browser_config !== undefined) runtime.browser_config = structuredClone(current.browser_config)
    else if (current.browser !== undefined) runtime.browser = structuredClone(current.browser)
  }
}
// runtime-row-v1-write-end

export function assignmentFromForm(form: ScenarioFormState): GeneratorAssignmentSettings {
  const preserved = cloneAssignment(form.assignment)
  const common = {
    ...(preserved?.pool_id ? { pool_id: preserved.pool_id } : {}),
    ...(preserved?.required_labels ? { required_labels: { ...preserved.required_labels } } : {}),
    ...(preserved?.tolerate_generator_loss ? { tolerate_generator_loss: true } : {}),
    ...(preserved?.failover_policy === 'continue' ? { failover_policy: 'continue' as const } : {}),
    ...(preserved?.recovery_spare_vusers !== undefined ? { recovery_spare_vusers: preserved?.recovery_spare_vusers } : {}),
  }
  // The form's assignment is its only placement store (AUTH-3); only the
  // fields its mode uses are sent.
  const mode = preserved?.mode || 'auto'
  if (mode === 'specific_hosts') {
    return { ...common, mode: 'specific_hosts', selected_targets: [...(preserved?.selected_targets || [])] }
  }
  if (mode === 'region_weighted' && preserved?.region_weights) {
    return { ...common, mode: 'region_weighted', region_weights: { ...preserved.region_weights } }
  }
  if (mode === 'load_zone_weighted' && preserved?.load_zone_weights) {
    return { ...common, mode: 'load_zone_weighted', load_zone_weights: { ...preserved.load_zone_weights } }
  }
  return { ...common, mode: 'auto' }
}

function scenarioGroupRuntimeDraftFromStored(
  group: StoredScenario['scripts'][number],
): ScenarioRuntimeSettingsDraft | undefined {
  const runtimeDraft = runtimeDraftFromOverride(group.runtime_settings)
  if (isPartialRuntimeDraft(runtimeDraft)) {
    // A partial row states iterations only when it lists them; otherwise the
    // group's compact iterations become that one listed path.
    if (group.iterations === undefined || isFieldOverridden(runtimeDraft, 'run_logic.iterations')) return runtimeDraft
    return setOverrideField(runtimeDraft, 'run_logic.iterations', group.iterations)
  }
  // runtime-row-v1-write-begin: a v1 row (partial rows return above) owns iterations by section presence
  const runtimeOwnsIterations = group.runtime_settings?.run_logic !== undefined
    || group.runtime_settings?.iterations !== undefined
  // runtime-row-v1-write-end

  if (runtimeOwnsIterations || group.iterations === undefined) return runtimeDraft
  return {
    ...runtimeDraft,
    iterations: group.iterations,
    log_level: runtimeDraft?.log_level ?? '',
    auto_transactions: runtimeDraft?.auto_transactions ?? '',
  }
}

function scenarioFormGroupFromStored(
  group: StoredScenario['scripts'][number],
  fallbackScriptId: string,
): ScenarioFormGroup {
  const scriptId = group.script_id || fallbackScriptId
  const parameterOverrides = hasParameterOverrides(group.parameter_overrides)
    ? structuredClone(group.parameter_overrides)
    : undefined
  return {
    name: group.name || '',
    script_id: scriptId,
    role: group.role,
    vusers: group.vusers ?? 10,
    ramp_up: group.ramp_up || '',
		ramp_down: group.ramp_down || '',
		start_offset: group.start_offset || '',
    stages: group.stages ? [...group.stages] : [],
    iterations: undefined,
    initialization: group.initialization || 'at_runtime',
    runtimeSettings: scenarioGroupRuntimeDraftFromStored(group),
    assignment: cloneAssignment(group.assignment),
		transactionResponseTimeSlaMs: group.transaction_response_time_sla_ms,
    ...(parameterOverrides ? { parameterOverrides, ...(scriptId ? { parameterOverridesScriptId: scriptId } : {}) } : {}),
  }
}

function carriesRedactionMask(value: string): boolean {
  const upper = value.toUpperCase()
  return upper.includes('[REDACTED]') || upper.includes('%5BREDACTED%5D')
}

// What Copy from scenario does with the source's masked credentials, for the
// builder's notice; empty when nothing was masked. Saving the copy sends the
// source's id, so the server keeps each group's stored credentials when the
// group keeps its script and name, and refuses the save naming any it cannot.
export function copiedMaskedCredentialNotice(scenario: StoredScenario): string {
  const rows = [
    { name: 'Scenario defaults', runtime: scenario.runtime_settings },
    ...[...(scenario.scripts || [])]
      .sort((left, right) => (left.order ?? 0) - (right.order ?? 0))
      .map((group, index) => ({ name: group.name || `Group ${index + 1}`, runtime: group.runtime_settings })),
  ]
  const masked = rows.filter(row => row.runtime && carriesRedactionMask(JSON.stringify(row.runtime))).map(row => row.name)
  if (masked.length === 0) return ''
  return `Stored credentials of ${masked.join(', ')} are kept from ${scenario.name}. If you change a group's script or name, re-enter its credentials before saving.`
}

/**
 * A group without the masked stored credentials its row echoes. The server
 * restores a mask only from the stored group with the same script and name
 * (pkg/api runtime_mask.go existingGroupRef), so a group that no longer has
 * that identity cannot keep them: they are cleared for the author to re-enter.
 */
export function scenarioGroupWithoutMaskedCredentials(group: ScenarioFormGroup): { group: ScenarioFormGroup, cleared: boolean } {
  if (!group.runtimeSettings || !carriesRedactionMask(JSON.stringify(group.runtimeSettings))) return { group, cleared: false }
  return { group: { ...group, runtimeSettings: withoutRedactionMasks(group.runtimeSettings) }, cleared: true }
}

/** What a copy says about the groups whose masked credentials it cleared. */
export function clearedCopiedCredentialNotice(groups: readonly string[]): string {
  if (groups.length === 0) return ''
  return `Stored credentials of ${groups.join(', ')} were cleared: ${groups.length === 1 ? 'that group keeps' : 'those groups keep'} your script and name, which no source group has. Re-enter them before saving.`
}

/** What Choose script says when it clears a group's masked credentials. */
export function scriptChoiceClearedCredentialNotice(groupName: string, scriptName: string): string {
  return `Stored credentials of ${groupName} were cleared: they stay with the script the group ran before, so they cannot carry over to ${scriptName}. Re-enter them before saving.`
}

/**
 * The stored runtime rows the server cannot use, by owner: each
 * runtime_settings_issues entry starts with "scenario " (the scenario-wide
 * row) or "group[N] " (the Nth group in order).
 */
export function storedRuntimeRowIssues(issues: readonly string[] | undefined): { scenario?: string; groups: Map<number, string> } {
  const result: { scenario?: string; groups: Map<number, string> } = { groups: new Map() }
  for (const issue of issues || []) {
    const group = /^group\[(\d+)\] /.exec(issue)
    if (group) {
      const index = Number(group[1])
      result.groups.set(index, result.groups.has(index) ? `${result.groups.get(index)}; ${issue}` : issue)
    } else if (issue.startsWith('scenario ')) {
      result.scenario = result.scenario ? `${result.scenario}; ${issue}` : issue
    }
  }
  return result
}

export function scenarioFormStateFromStoredScenario(
  scenario: StoredScenario,
  fallbackScriptId: string,
  cloneDraft = false,
): ScenarioFormState {
  const rowIssues = storedRuntimeRowIssues(scenario.runtime_settings_issues)
  const groups = [...(scenario.scripts || [])]
    .sort((left, right) => (left.order ?? 0) - (right.order ?? 0))
    .map((group, index) => {
      const formGroup = scenarioFormGroupFromStored(group, fallbackScriptId)
      const issue = rowIssues.groups.get(index)
      return issue ? { ...formGroup, storedRuntimeIssue: issue } : formGroup
    })
  const rootRuntime = scenario.runtime_settings

  return {
    name: cloneDraft ? `${scenario.name} (Copy)` : scenario.name,
    duration: scenario.duration,
    termination_mode: scenario.termination_mode,
    start_delay: scenario.start_delay || '',
    groups: ensureScenarioGroups(groups),
    scenario_mode: scenario.scenario_mode || 'vuser_driven',
    script_shakeout: Boolean(scenario.script_shakeout),
    resource_baseline: Boolean(scenario.resource_baseline),
    goal_config: scenario.goal_config ? {
      ...scenario.goal_config,
      transaction_rules: scenario.goal_config.transaction_rules?.map(rule => ({ ...rule })),
		early_stop: scenario.goal_config.early_stop ? { ...scenario.goal_config.early_stop } : undefined,
		calibration: scenario.goal_config.calibration ? structuredClone(scenario.goal_config.calibration) : undefined,
		workload_shape_config: scenario.goal_config.workload_shape_config
			? structuredClone(scenario.goal_config.workload_shape_config)
			: undefined,
    } : undefined,
    traffic_profile: scenario.traffic_profile ? structuredClone(scenario.traffic_profile) : undefined,
    joint_evidence: scenario.joint_evidence ? structuredClone(scenario.joint_evidence) : undefined,
    telemetry_acceptance_policy_id: scenario.telemetry_acceptance_policy_id || undefined,
    telemetry_budget_policy_id: scenario.telemetry_budget_policy_id || undefined,
    runtime_settings: rootRuntime ? structuredClone(rootRuntime) : undefined,
    assignment: cloneAssignment(scenario.assignment),
    // A copy keeps the source's masked credentials; its save names the source
    // so the server restores them.
    ...(cloneDraft && scenario.id ? { source_scenario_id: scenario.id } : {}),
    ...(rowIssues.scenario ? { stored_runtime_issue: rowIssues.scenario } : {}),
  }
}
