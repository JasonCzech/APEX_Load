import type {
  GeneratorAssignmentSettings,
  GoalConfig,
  RuntimeSettingsOverride,
  ScenarioRuntimeSettingsDraft,
  StoredScenario,
} from '../types'
import type { ScenarioFormGroup, ScenarioFormState } from '../types/scenarioAuthoring'
import { DEFAULT_GROUP_VUSERS, type ScenarioSeed } from './scenarioWizardUtils'
import { type PartialRuntimeSettingsOverride } from '../types/runtimeSettings'
import {
  isFieldOverridden,
  isPartialRuntimeDraft,
  overrideFieldValue,
  overrideFromRuntimeDraft,
  resetOverrideField,
  runtimeDraftFromOverride,
  runtimeDraftOwnsIterations,
  runtimeOverrideFieldPaths,
  setOverrideField,
  upgradeRuntimeDraftToPartial,
} from './runtimeSettingsModel'
import { canonicalThinkTimeType, thinkTimeConfigForType } from './thinkTimeConfig'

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

export function ensureScenarioGroups(groups: ScenarioFormGroup[]): ScenarioFormGroup[] {
  const nextGroups = groups.length > 0 ? groups : [emptyScenarioGroup()]
  return nextGroups.map((group, index) => ({
    ...group,
    name: group.name || (index === 0 ? '' : `Group ${index + 1}`),
    script_id: group.script_id || '',
    vusers: Number(group.vusers) || 10,
    ramp_up: group.ramp_up || '',
		ramp_down: group.ramp_down || '',
		start_offset: group.start_offset || '',
    stages: group.stages || [],
    initialization: group.initialization || 'at_runtime',
    assignment: group.assignment,
  }))
}

/**
 * Rebuild the shape-controlled group fields without discarding advanced group
 * configuration already authored by the operator.
 */
export function reseedScenarioGroups(
  seedGroups: ScenarioSeed['groups'],
  previousGroups: ScenarioFormGroup[],
): ScenarioFormGroup[] {
  const groups = seedGroups && seedGroups.length > 0 ? seedGroups : [{ name: '', vusers: DEFAULT_GROUP_VUSERS }]
  const seededGroups = groups.map((group, index) => {
    const previous = previousGroups[index]
    return {
      name: group.name || previous?.name || (index === 0 ? '' : `Group ${index + 1}`),
      // A newly introduced shape group has no safe script mapping. Reusing the
      // first group's script silently turns an incomplete shape into an
      // executable duplicate workload.
      script_id: previous?.script_id || '',
      role: previous?.role,
      vusers: group.vusers || previous?.vusers || DEFAULT_GROUP_VUSERS,
      ramp_up: group.ramp_up || '',
			ramp_down: group.ramp_down || '',
			start_offset: previous?.start_offset || '',
      stages: group.stages ? structuredClone(group.stages) : [],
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
    && runtimeSettings.run_logic !== undefined && !isFieldOverridden(runtimeSettings, 'run_logic.iterations')) {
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
 * An error-handling default as authored: undefined inherits the effective
 * scenario default (true for continue_on_error, undefined for snapshot_on_error).
 */
export function scenarioErrorHandlingFlag(form: ScenarioFormState, flag: ScenarioErrorHandlingFlag): boolean | undefined {
  const value = form.runtime_settings?.error_handling?.[flag]
  if (flag === 'continue_on_error') return value ?? true
  return value
}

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
export function seededScenarioRuntime(current: RuntimeSettingsOverride | undefined, seed: ScenarioSeedRuntime): RuntimeSettingsOverride | undefined {
  const partialCurrent = isPartialRuntimeDraft(current as PartialRuntimeSettingsOverride | undefined)
  const partialSeed = isPartialRuntimeDraft(seed.runtime_settings as PartialRuntimeSettingsOverride | undefined)
  // A flag written into a v1 row that already has an error_handling section
  // keeps that section's meaning; one written into a row without one would
  // create a flags-only section.
  const base = seed.runtime_settings ?? current
  const seedsFlag = (seed.continue_on_error !== undefined || seed.snapshot_on_error !== undefined) && base?.error_handling == null
  const carriesFlag = Boolean(seed.runtime_settings && seed.runtime_settings.error_handling == null
    && ERROR_HANDLING_KEYS.some(key => current?.error_handling?.[key] !== undefined))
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

/**
 * seededScenarioRuntime for partial rows: the same rules, each written as its
 * own path. A seed's runtime_settings replaces the current defaults (a v1 seed
 * is converted without changing its meaning), the current row's authored
 * iterations, log level, auto transactions, error-handling flags and browser
 * settings carry over where the seed leaves them unset, and pacing and think
 * time fragments replace their whole section, as they do in a v1 row.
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
    const pacing = overrideFieldValue(draft, 'pacing') as RuntimeSettingsOverride['pacing'] | undefined
    const sameType = pacing?.type === seed.pacing.type
    draft = setOverrideField(draft, 'pacing', { ...(sameType ? pacing : {}), ...seed.pacing, type: seed.pacing.type })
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
// opt-out or a scenario's device profile), where runtime authors them.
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
  const runtimeOwnsIterations = group.runtime_settings?.run_logic !== undefined
    || group.runtime_settings?.iterations !== undefined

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
  return {
    name: group.name || '',
    script_id: group.script_id || fallbackScriptId,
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
  }
}

export function booleanSelectValue(value?: boolean): '' | 'true' | 'false' {
  if (value === undefined) return ''
  return value ? 'true' : 'false'
}

function carriesRedactionMask(value: string): boolean {
  const upper = value.toUpperCase()
  return upper.includes('[REDACTED]') || upper.includes('%5BREDACTED%5D')
}

// Canonical override path for comparing a JSON leaf with a listed field: the
// server lists browser_config.* as browser.* and accepts a config. prefix.
function canonicalOverridePath(path: string): string {
  let lower = path.trim().toLowerCase()
  if (lower.startsWith('config.')) lower = lower.slice('config.'.length)
  if (lower === 'browser_config') return 'browser'
  if (lower.startsWith('browser_config.')) return `browser.${lower.slice('browser_config.'.length)}`
  return lower
}

export interface CopiedMaskedCredentials {
  runtime?: RuntimeSettingsOverride
  /** Partial-row paths no longer overridden: the script's own value applies. */
  dropped: string[]
  /** Masked values left in place, which must be re-entered or cleared before saving. */
  reenter: string[]
}

// A copy is a new scenario, so the server has no saved value to keep behind a
// copied mask and refuses it. A partial row stops overriding a masked path it
// lists by itself; any other mask (a whole-section row, a list element, a path
// covered by a listed parent) stays for the author to re-enter or clear.
export function withoutCopiedMaskedCredentials(runtime?: RuntimeSettingsOverride): CopiedMaskedCredentials {
  if (!runtime) return { runtime, dropped: [], reenter: [] }
  const clone = structuredClone(runtime) as RuntimeSettingsOverride & Record<string, unknown>
  const fields = Array.isArray(clone.override_fields) ? [...clone.override_fields] : []
  const masked: Array<{ path: string, remove?: () => void }> = []
  const walk = (node: unknown, path: string, remove?: () => void) => {
    if (typeof node === 'string') {
      if (carriesRedactionMask(node)) masked.push({ path, remove })
      return
    }
    if (Array.isArray(node)) {
      node.forEach((item, index) => walk(item, `${path}.${index}`))
      return
    }
    if (node && typeof node === 'object') {
      const record = node as Record<string, unknown>
      for (const key of Object.keys(record)) {
        if (!path && key === 'override_fields') continue
        walk(record[key], path ? `${path}.${key}` : key, () => { delete record[key] })
      }
    }
  }
  walk(clone, '')
  const dropped: string[] = []
  const reenter: string[] = []
  for (const leaf of masked) {
    const path = canonicalOverridePath(leaf.path)
    const fieldIndex = fields.findIndex(field => canonicalOverridePath(field) === path)
    const shown = leaf.path.replace(/^browser_config\./, 'browser.')
    if (fieldIndex >= 0 && leaf.remove) {
      leaf.remove()
      fields.splice(fieldIndex, 1)
      dropped.push(shown)
    } else {
      reenter.push(shown)
    }
  }
  if (dropped.length === 0) return { runtime: clone, dropped, reenter }
  // An empty list would turn the row into a whole-section override.
  if (fields.length === 0) return { runtime: undefined, dropped, reenter }
  return { runtime: { ...clone, override_fields: fields } as RuntimeSettingsOverride, dropped, reenter }
}

// What Copy from scenario did with the source's masked credentials, for the
// builder's notice; empty when nothing was masked.
export function copiedMaskedCredentialNotice(scenario: StoredScenario): string {
  const rows = [
    { name: 'Scenario defaults', runtime: scenario.runtime_settings },
    ...[...(scenario.scripts || [])]
      .sort((left, right) => (left.order ?? 0) - (right.order ?? 0))
      .map((group, index) => ({ name: group.name || `Group ${index + 1}`, runtime: group.runtime_settings })),
  ]
  const parts: string[] = []
  for (const row of rows) {
    const { dropped, reenter } = withoutCopiedMaskedCredentials(row.runtime)
    if (dropped.length > 0) parts.push(`${row.name}: ${dropped.join(', ')} not copied; the script's own value applies.`)
    if (reenter.length > 0) parts.push(`${row.name}: re-enter or clear ${reenter.join(', ')} before saving.`)
  }
  if (parts.length === 0) return ''
  return `Stored credentials are not copied to a new scenario. ${parts.join(' ')}`
}

export function scenarioFormStateFromStoredScenario(
  scenario: StoredScenario,
  fallbackScriptId: string,
  cloneDraft = false,
): ScenarioFormState {
  const groups = [...(scenario.scripts || [])]
    .sort((left, right) => (left.order ?? 0) - (right.order ?? 0))
    .map(group => cloneDraft ? { ...group, runtime_settings: withoutCopiedMaskedCredentials(group.runtime_settings).runtime } : group)
    .map(group => scenarioFormGroupFromStored(group, fallbackScriptId))
  const rootRuntime = cloneDraft ? withoutCopiedMaskedCredentials(scenario.runtime_settings).runtime : scenario.runtime_settings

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
    data_pools: scenario.data_pools?.map(binding => cloneDraft ? {
      pool_id: binding.pool_id,
      scope: binding.scope,
      project_table_id: binding.project_table_id,
      pool_name: binding.pool_name,
      alias: binding.alias,
      access_mode: binding.access_mode === 'live' ? 'live' : 'read_only',
      selection_strategy: binding.selection_strategy,
      ...(binding.live_options ? { live_options: structuredClone(binding.live_options) } : {}),
    } : { ...binding, access_mode: binding.access_mode === 'live' ? 'live' : 'read_only', ...(binding.live_options ? { live_options: structuredClone(binding.live_options) } : {}) }),
  }
}
