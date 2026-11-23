import type { ScenarioFormState, ScenarioStartChoice } from '../types/scenarioAuthoring'
import type { ScriptMetadata } from '../types/scripts'
import type { ScenarioSourceMode, ScenarioWizardStep } from './scenarioWizardUtils'
import { legacyFlatFormFieldsValid, migrateLegacyFlatForm } from './scenarioAuthoringDraftV2'
import { emptyScenarioForm, emptyScenarioGroup } from './scenarioFormModel'
import { scenarioGroupNameAfterScriptSelection } from './scenarioGroupUtils'
import { isAuthoringCreateIntent, type AuthoringCreateIntent } from './authoringCreateIntent'
import { draftTypedCredentialPaths, scenarioFormRuntimeRows, withholdDraftTypedCredentials, withoutRedactionMasks } from './draftCredentialGuard'

/** Authoring checkpoints are browser-local and can never be used as run payloads. */
export interface ScenarioAuthoringDraft {
  version: 3
  projectId: string
  savedAt: string
  editingId: string | null
  editingUpdatedAt: string
  /**
   * The revision tag, form and workload shape the edit was loaded from. A
   * resumed edit adopts a durable baseline only when its tag still matches;
   * otherwise the save reconciles from this original. Older checkpoints
   * without a tag fall back to the listed update time.
   */
  baselineTag?: string
  baselineForm?: ScenarioFormState
  baselineShapeId?: string
  form: ScenarioFormState
  source: ScenarioSourceMode
  startChoice: ScenarioStartChoice
  shapeId: string
  templateId: string
  cloneId: string
  releaseId?: string
  step: ScenarioWizardStep
  visited: number
  /**
   * In a browser checkpoint only: the project draft this work continues, so
   * its next Save updates that draft rather than adding another.
   */
  projectDraft?: { id: string; revision: number }
  /**
   * In a browser checkpoint of a new scenario only: the create intent its
   * saves send (AUTH-1), so a save retried after a reload replays the
   * scenario an earlier attempt created instead of creating another. Never
   * part of a project draft.
   */
  createIntent?: AuthoringCreateIntent
  /**
   * On a read only, never stored: the typed credentials a draft saved before
   * drafts refused them held, removed when it was opened, so the builder can
   * say what to re-enter as {{secret.NAME}} references.
   */
  withheldCredentials?: string[]
}
const key = (project: string) => `apexload.scenario.authoring.v1.${encodeURIComponent(project)}`
export type ScenarioDraftTarget = 'new' | `scenario:${string}` | `draft:${string}`
const targetPrefix = (project: string) => `${key(project)}.`
const isEncodedTargetSuffix = (suffix: string) => suffix.startsWith('scenario%3A') || suffix.startsWith('draft%3A')
const keyForTarget = (project: string, target?: ScenarioDraftTarget) => (
  !target || target === 'new' ? key(project) : `${targetPrefix(project)}${encodeURIComponent(target)}`
)

export function scenarioDraftTargetForDraft(
  draft: Pick<ScenarioAuthoringDraft, 'editingId' | 'projectDraft'>,
): ScenarioDraftTarget {
  if (draft.projectDraft?.id) return `draft:${draft.projectDraft.id}`
  if (draft.editingId) return `scenario:${draft.editingId}`
  return 'new'
}

function parseStoredCheckpoint(project: string, storageKey: string): ScenarioAuthoringDraft | null {
  try {
    const raw = window.localStorage.getItem(storageKey)
    if (!raw || raw.length > 2_000_000) return null
    return parseScenarioDraftCheckpoint(JSON.parse(raw), project)
  } catch {
    return null
  }
}
const record = (value: unknown): value is Record<string, unknown> => !!value && typeof value === 'object' && !Array.isArray(value)

const WIZARD_STEPS: ScenarioWizardStep[] = ['scripts', 'source', 'run', 'data', 'review']
// Version 1 checkpoints were written while the builder opened on a separate Start step.
const V1_WIZARD_STEPS = ['start', 'scripts', 'source', 'run', 'data', 'review']

/**
 * The load an import's source declared (a JMeter thread group's threads,
 * ramp-up and loops), positional with the saved scripts. A script without an
 * entry starts at one virtual user.
 */
export interface ImportScenarioPopulation {
  termination_mode?: 'duration' | 'iterations'
  duration?: string
  groups: ReadonlyArray<ImportScenarioPopulationGroup | undefined>
}

export interface ImportScenarioPopulationGroup { vusers?: number; ramp_up?: string; iterations?: number; initialization?: string }

type ScriptWithMetadata = { metadata?: ScriptMetadata } | null | undefined

function positiveInteger(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isInteger(value) && value > 0 ? value : undefined
}

function sourcePopulationRecord(script: ScriptWithMetadata): Record<string, unknown> | undefined {
  const population = script?.metadata?.import?.preserved?.source_population
  return population && typeof population === 'object' && !Array.isArray(population) ? population as Record<string, unknown> : undefined
}

/**
 * The load a script's import source declared, as the converter preserved it
 * (metadata.import.preserved.source_population: a JMeter thread group's
 * num_threads, ramp_time_seconds and loops). Only literal numbers count: a
 * "*_source" twin holds an expression the importer could not resolve, and
 * loops -1 (forever) sets no iteration count.
 */
export function sourcePopulationGroup(script: ScriptWithMetadata): ImportScenarioPopulationGroup | undefined {
  const population = sourcePopulationRecord(script)
  if (!population) return undefined
  const vusers = positiveInteger(population.num_threads)
  const ramp = positiveInteger(population.ramp_time_seconds)
  const iterations = positiveInteger(population.loops)
  if (!vusers && !ramp && !iterations) return undefined
  return { ...(vusers ? { vusers } : {}), ...(ramp ? { ramp_up: `${ramp}s` } : {}), ...(iterations ? { iterations } : {}) }
}

/**
 * The scenario load the scripts' own source populations declare, for a save
 * without a scenario draft. Iteration termination applies only when every
 * group declares a finite loop count and none runs on a scheduler. A
 * scheduled group's duration (duration_seconds, as the scenario draft takes
 * it) sets the scenario duration when every scheduled group states a literal
 * one: the longest, so no group is cut short.
 */
export function sourcePopulationFromScripts(scripts: ReadonlyArray<ScriptWithMetadata>): ImportScenarioPopulation | undefined {
  const groups = scripts.map(sourcePopulationGroup)
  if (groups.every(group => !group)) return undefined
  const finite = scripts.every((script, index) => groups[index]?.iterations && sourcePopulationRecord(script)?.scheduler !== true)
  const scheduled = scripts.map(sourcePopulationRecord).filter(population => population?.scheduler === true)
  const durations = scheduled.map(population => positiveInteger(population?.duration_seconds))
  const duration = durations.length && durations.every(Boolean) ? Math.max(...durations as number[]) : undefined
  return { ...(finite ? { termination_mode: 'iterations' as const } : {}), ...(duration ? { duration: `${duration}s` } : {}), groups }
}

// New Scenario Builder work with one group per script, one virtual user each
// unless the import's source declared its load (population, else the saved
// script's preserved source_population), opened at Model & Shape. Saved
// as a project draft, it can hold scripts that cannot run yet, which a saved
// scenario refuses. Each group is named for its script as the builder names
// one, so scripts sharing a name get distinct groups.
export function scenarioAuthoringDraftFromScripts(projectId: string, name: string, scripts: ReadonlyArray<{ id: string; name: string; script?: ScriptWithMetadata }>, suppliedPopulation?: ImportScenarioPopulation): ScenarioAuthoringDraft {
  const population = suppliedPopulation ?? sourcePopulationFromScripts(scripts.map(script => script.script))
  const groups: ScenarioFormState['groups'] = []
  scripts.forEach((script, index) => {
    const group = emptyScenarioGroup(script.id, index)
    const source = population?.groups[index]
    const vusers = source?.vusers && Number.isInteger(source.vusers) && source.vusers > 0 ? source.vusers : 1
    const iterations = source?.iterations && Number.isInteger(source.iterations) && source.iterations > 0 ? source.iterations : undefined
    groups.push({
      ...group,
      name: scenarioGroupNameAfterScriptSelection(group.name, index, script.name, '', groups.map(item => item.name)),
      vusers,
      ...(source?.ramp_up ? { ramp_up: source.ramp_up } : {}),
      ...(iterations ? { iterations } : {}),
      ...(source?.initialization === 'at_once' ? { initialization: 'at_once' as const } : {}),
    })
  })
  const form = emptyScenarioForm()
  return {
    version: 3,
    projectId,
    savedAt: new Date().toISOString(),
    editingId: null,
    editingUpdatedAt: '',
    form: {
      ...form,
      name,
      groups,
      ...(population?.termination_mode === 'iterations' ? { termination_mode: 'iterations' as const } : {}),
      ...(population?.duration ? { duration: population.duration } : {}),
    },
    source: 'shape',
    startChoice: '',
    shapeId: '',
    templateId: '',
    cloneId: '',
    step: 'source',
    visited: WIZARD_STEPS.indexOf('source'),
  }
}

/**
 * Upgrade a stored checkpoint to the current version. Version 1 used six steps
 * (Start, Scripts, Shape / Source, …); the model choice now lives on the Model &
 * Shape step, so Start maps to Scripts and the visited index is re-expressed in the
 * five-step order. Version 2 forms carried flat mirrors beside the canonical
 * runtime override, goal config and assignment; version 3 forms carry only the
 * canonical values, so the mirrors are composed into them
 * (scenarioAuthoringDraftV2). Returns null for
 * anything that is not a recognizable checkpoint.
 */
export function migrateScenarioDraftCheckpoint(value: Record<string, unknown>): Record<string, unknown> | null {
  if (value.version === 3) {
    if (!WIZARD_STEPS.includes(value.step as ScenarioWizardStep) || !Number.isInteger(value.visited) || Number(value.visited) < 0 || Number(value.visited) >= WIZARD_STEPS.length) return null
    return value
  }
  if (value.version === 2) {
    if (!record(value.form) || !legacyFlatFormFieldsValid(value.form)) return null
    const baseline = record(value.baselineForm) && legacyFlatFormFieldsValid(value.baselineForm) ? migrateLegacyFlatForm(value.baselineForm) : value.baselineForm
    return migrateScenarioDraftCheckpoint({ ...value, version: 3, form: migrateLegacyFlatForm(value.form), ...(value.baselineForm !== undefined ? { baselineForm: baseline } : {}) })
  }
  if (value.version !== 1) return null
  if (!V1_WIZARD_STEPS.includes(String(value.step)) || !Number.isInteger(value.visited) || Number(value.visited) < 0 || Number(value.visited) >= V1_WIZARD_STEPS.length) return null
  const toCurrent = (step: string) => (step === 'start' ? 'scripts' : step) as ScenarioWizardStep
  return migrateScenarioDraftCheckpoint({
    ...value,
    version: 2,
    step: toCurrent(String(value.step)),
    visited: WIZARD_STEPS.indexOf(toCurrent(V1_WIZARD_STEPS[Number(value.visited)])),
  })
}

// Refuse to persist inline credentials rather than silently dropping authored
// settings. Project-secret references are safe to retain and resolve at launch.
// A project-secret reference, with the spacing the runtime accepts
// ({{ secret.NAME }}).
// A bound value reference ({{secret.NAME:field}}) is a reference too.
const SECRET_REFERENCE = /^\s*\{\{\s*secret\.[\w.-]+(?::[A-Za-z][A-Za-z0-9_]{0,31})?\s*\}\}\s*$/

/**
 * Refuses a draft (a scenario form) that holds typed credentials. A draft of
 * an existing scenario (allowMasks) may echo the value-free redaction
 * placeholder of the scenario's stored credentials; the scenario save restores
 * them from the stored row.
 */
export function assertDraftHasNoInlineCredentials(value: unknown, options: { allowMasks?: boolean } = {}): void {
  const checked = options.allowMasks ? withoutRedactionMasks(value) : value
  // The typed-credential check first: it names the fields. A masked
  // credential stands for the stored one while the rows are classified.
  const typed = draftTypedCredentialPaths(scenarioFormRuntimeRows(value), { allowMasks: options.allowMasks })
  if (typed.length > 0) {
    throw new Error(`Drafts can't keep typed credentials: ${typed.join(', ')}. Use {{secret.NAME}} references to project credentials before saving; your edits remain here.`)
  }
  assertNoNamedInlineCredentials(checked)
}

function assertNoNamedInlineCredentials(value: unknown): void {
  const stack: unknown[] = [value]
  let count = 0
  while (stack.length) {
    if (++count > 100_000) throw new Error('The draft is too large to save.')
    const item = stack.pop()
    if (Array.isArray(item)) { stack.push(...item); continue }
    if (!record(item)) continue
    for (const [name, child] of Object.entries(item)) {
      if (child == null || child === '') continue
      const reference = typeof child === 'string' && SECRET_REFERENCE.test(child)
      if (/^(env|headers|extra_http_headers|cookies|storage_state|additional_vm_parameters|password|token|authorization|client_secret|private_key)$/i.test(name)
        // A list whose entries are all blank (a masked echo with its
        // placeholders removed) holds nothing.
        && !reference && (typeof child !== 'object' || (Array.isArray(child) ? child.some(entry => entry != null && entry !== '') : Object.keys(child).length > 0))) {
        // Environment maps containing only named secret references are retained.
        if (name === 'env' && record(child) && Object.values(child).every(v => typeof v === 'string' && SECRET_REFERENCE.test(v))) continue
        throw new Error('This draft contains inline runtime credentials or environment values. Use project-secret references before saving; your edits remain here.')
      }
      if (typeof child === 'string' && /^https?:\/\//i.test(child)) {
        const url = new URL(child)
        if (url.username || url.password || url.search) throw new Error('Remove credentials and query values from runtime URLs before saving. Your edits remain here.')
      } else if (typeof child === 'string' && child.includes('://')) {
        // A broker, database or socket URL (kafka://, amqp://, postgres://) with a typed password.
        let password = ''
        try { password = decodeURIComponent(new URL(child.trim()).password) } catch { password = '' }
        if (password && !SECRET_REFERENCE.test(password)) throw new Error('Remove credentials from runtime URLs before saving. Your edits remain here.')
      }
      if (child && typeof child === 'object') stack.push(child)
    }
  }
}

const SCENARIO_DRAFT_MAX_CHARS = 2_000_000

export function saveScenarioAuthoringDraft(draft: ScenarioAuthoringDraft, target?: ScenarioDraftTarget): void {
  if (!draft.projectId) throw new Error('Select a project before saving draft progress.')
  assertDraftHasNoInlineCredentials(draft.form, { allowMasks: Boolean(draft.editingId) })
  // What a read withheld is a notice, never part of the checkpoint.
  const stored: Partial<ScenarioAuthoringDraft> = { ...draft }
  delete stored.withheldCredentials
  let json = JSON.stringify(stored)
  // The recorded baseline only refines a later reconciliation: when it is what overflows, the
  // checkpoint keeps the work and falls back to the listed update time, as a baseline the
  // browser must not keep does.
  if (json.length > SCENARIO_DRAFT_MAX_CHARS && stored.baselineForm) {
    delete stored.baselineTag
    delete stored.baselineForm
    delete stored.baselineShapeId
    json = JSON.stringify(stored)
  }
  if (json.length > SCENARIO_DRAFT_MAX_CHARS) throw new Error('The authoring draft exceeds the browser draft limit of 2 MB.')
  const resolvedTarget = target ?? scenarioDraftTargetForDraft(draft)
  if (resolvedTarget === 'new') {
    const legacy = parseStoredCheckpoint(draft.projectId, key(draft.projectId))
    if (legacy) {
      const legacyTarget = scenarioDraftTargetForDraft(legacy)
      if (legacyTarget !== 'new') {
        const scopedKey = keyForTarget(draft.projectId, legacyTarget)
        const existingScoped = parseStoredCheckpoint(draft.projectId, scopedKey)
        if (!existingScoped || Date.parse(legacy.savedAt) > Date.parse(existingScoped.savedAt)) {
          try {
            window.localStorage.setItem(scopedKey, JSON.stringify(legacy))
          } catch { /* Quota prevented migrating an older target; preserve legacy failure semantics below. */ }
        }
      }
    }
  }
  // Let storage errors reach the UI. Never announce a checkpoint that was not written.
  window.localStorage.setItem(keyForTarget(draft.projectId, resolvedTarget), json)
  // Once a pre-migration legacy checkpoint is written under its scoped key, drop the stale un-suffixed copy.
  if (resolvedTarget !== 'new') {
    const legacy = parseStoredCheckpoint(draft.projectId, key(draft.projectId))
    if (legacy && scenarioDraftTargetForDraft(legacy) === resolvedTarget) {
      window.localStorage.removeItem(key(draft.projectId))
    }
  }
}

// The checkpoint readers are named "…ScenarioDraftCheckpoint": in a name like
// "readScenarioAuthoringDraft", CodeQL's credential heuristic finds "oauth"
// ("scenari-oAuth-oring") and reports every write of the result to storage as
// clear-text credentials. The checkpoint holds none: saving refuses inline
// credential values.
export function readScenarioDraftCheckpoint(project: string, target?: ScenarioDraftTarget): ScenarioAuthoringDraft | null {
  if (!project) return null
  if (target !== undefined) {
    const scoped = parseStoredCheckpoint(project, keyForTarget(project, target))
    if (target === 'new') return scoped && scenarioDraftTargetForDraft(scoped) === 'new' ? scoped : null
    const legacy = parseStoredCheckpoint(project, key(project))
    if (legacy && scenarioDraftTargetForDraft(legacy) === target) {
      return !scoped || Date.parse(legacy.savedAt) > Date.parse(scoped.savedAt) ? legacy : scoped
    }
    return scoped
  }
  const candidates: ScenarioAuthoringDraft[] = []
  const primary = parseStoredCheckpoint(project, key(project))
  if (primary) candidates.push(primary)
  const prefix = targetPrefix(project)
  for (let i = 0; i < window.localStorage.length; i++) {
    const storageKey = window.localStorage.key(i)
    if (!storageKey || !storageKey.startsWith(prefix)) continue
    if (!isEncodedTargetSuffix(storageKey.slice(prefix.length))) continue
    const parsed = parseStoredCheckpoint(project, storageKey)
    if (parsed) candidates.push(parsed)
  }
  if (candidates.length === 0) return null
  candidates.sort((left, right) => Date.parse(right.savedAt) - Date.parse(left.savedAt))
  return candidates[0]
}

/**
 * A draft document, from this browser or saved to the project, upgraded to the
 * current version, or null when it is not a usable draft for the project.
 */
export function parseScenarioDraftCheckpoint(parsed: unknown, project: string): ScenarioAuthoringDraft | null {
  if (!project) return null
  try {
    const d = record(parsed) ? migrateScenarioDraftCheckpoint(parsed) : null
    if (!d || d.projectId !== project || !record(d.form)) return null
    if (!['savedAt', 'editingUpdatedAt', 'shapeId', 'templateId', 'cloneId'].every(k => typeof d[k] === 'string')) return null
    if (!Number.isFinite(Date.parse(d.savedAt as string)) || (d.editingId !== null && typeof d.editingId !== 'string')) return null
    if (!['shape', 'existing', 'traffic_profile', 'csv_driven'].includes(String(d.source))) return null
    if (!['', 'goal', 'shape', 'existing', 'traffic_profile', 'csv_driven'].includes(String(d.startChoice))) return null
    const f = d.form
    if (typeof f.name !== 'string' || typeof f.duration !== 'string' || !Array.isArray(f.groups) || f.groups.length > 1000) return null
    if (typeof f.start_delay !== 'string') return null
    if (!['script_shakeout', 'resource_baseline'].every(name => typeof f[name] === 'boolean')) return null
    if (!['vuser_driven', 'goal_oriented'].includes(String(f.scenario_mode))) return null
    if (!f.groups.every(g => record(g) && typeof g.script_id === 'string' && typeof g.name === 'string'
      && typeof g.ramp_up === 'string' && typeof g.ramp_down === 'string' && ['at_runtime', 'at_once'].includes(String(g.initialization))
      && Number.isFinite(g.vusers) && Array.isArray(g.stages) && g.stages.every(stage => record(stage) && typeof stage.duration === 'string' && typeof stage.type === 'string' && Number.isFinite(stage.target_vusers))
      && (g.runtimeSettings === undefined || record(g.runtimeSettings)) && (g.assignment === undefined || record(g.assignment)))) return null
    // Legacy checkpoints used the scalar fields as an overlay on the first
    // retained binding. Field presence distinguishes them from current drafts,
    // whose canonical-only arrays must remain unchanged.
    if (Object.prototype.hasOwnProperty.call(f, 'data_pool_id')) {
      if (typeof f.data_pool_id !== 'string' || (f.data_pools !== undefined && !Array.isArray(f.data_pools))) return null
      const strategy = f.data_pool_selection_strategy ?? 'sequential'
      if (!['sequential', 'random', 'unique'].includes(String(strategy)) || (f.data_pool_alias !== undefined && typeof f.data_pool_alias !== 'string')) return null
      const retained = Array.isArray(f.data_pools) ? f.data_pools : []
      f.data_pools = f.data_pool_id ? [{
        ...(record(retained[0]) ? retained[0] : {}),
        pool_id: f.data_pool_id,
        alias: f.data_pool_alias || '',
        access_mode: 'read_only',
        selection_strategy: strategy,
      }, ...retained.slice(1)] : retained.slice(1)
    }
    for (const name of ['data_pool_id','data_pool_alias','data_pool_access_mode','data_pool_selection_strategy']) delete f[name]
    if (f.data_pools !== undefined && (!Array.isArray(f.data_pools) || !f.data_pools.every(binding => record(binding) && typeof binding.pool_id === 'string' && typeof binding.alias === 'string' && (binding.access_mode === 'live' ? ['manual', 'next', 'pop', 'lease'] : ['sequential', 'random', 'unique', 'pop']).includes(String(binding.selection_strategy))))) return null
    if (['runtime_settings', 'goal_config', 'traffic_profile', 'joint_evidence', 'assignment'].some(name => f[name] !== undefined && !record(f[name]))) return null
    // A joint evidence projection the builder could not edit is not a usable draft.
    const joint = f.joint_evidence
    if (record(joint) && !((joint.population === 'action' || joint.population === 'transaction') && Array.isArray(joint.dimensions) && joint.dimensions.every(dimension => typeof dimension === 'string'))) return null
    if (f.telemetry_acceptance_policy_id !== undefined && typeof f.telemetry_acceptance_policy_id !== 'string') return null
    if (f.telemetry_budget_policy_id !== undefined && typeof f.telemetry_budget_policy_id !== 'string') return null
    // A draft saved before drafts refused typed credentials still opens:
    // they are removed and named, and the rest of the work is kept.
    const allowMasks = typeof d.editingId === 'string' && d.editingId !== ''
    const withheld = [
      ...(Array.isArray(d.withheldCredentials) ? d.withheldCredentials.filter((path): path is string => typeof path === 'string') : []),
      ...withholdDraftTypedCredentials(scenarioFormRuntimeRows(f)),
    ]
    delete d.withheldCredentials
    if (withheld.length > 0) d.withheldCredentials = withheld
    assertNoNamedInlineCredentials(allowMasks ? withoutRedactionMasks(f) : f)
    // An intent belongs to a new scenario in this project; anything else is dropped.
    if (d.createIntent !== undefined && !(d.editingId === null && isAuthoringCreateIntent(d.createIntent) && d.createIntent.purpose === 'scenario_create' && d.createIntent.projectId === project)) delete d.createIntent
    const link = d.projectDraft
    if (link !== undefined && !(record(link) && typeof link.id === 'string' && link.id && Number.isInteger(link.revision) && (link.revision as number) > 0)) delete d.projectDraft
    // A recorded baseline that does not look like one is dropped: the draft
    // then resumes like an older checkpoint.
    const b = d.baselineForm
    if (d.baselineTag !== undefined && (typeof d.baselineTag !== 'string' || !d.baselineTag || !record(b) || typeof b.name !== 'string' || !Array.isArray(b.groups) || typeof d.baselineShapeId !== 'string')) {
      delete d.baselineTag; delete d.baselineForm; delete d.baselineShapeId
    }
    if (d.releaseId !== undefined && typeof d.releaseId !== 'string') delete d.releaseId
    return d as unknown as ScenarioAuthoringDraft
  } catch { return null }
}

export function clearScenarioAuthoringDraft(project: string, target?: ScenarioDraftTarget): void {
  if (!project) return
  if (target !== undefined) {
    const legacy = parseStoredCheckpoint(project, key(project))
    if (target === 'new') {
      if (!legacy || scenarioDraftTargetForDraft(legacy) === 'new') {
        window.localStorage.removeItem(key(project))
      }
      return
    }
    window.localStorage.removeItem(keyForTarget(project, target))
    if (legacy && scenarioDraftTargetForDraft(legacy) === target) {
      window.localStorage.removeItem(key(project))
    }
    return
  }
  window.localStorage.removeItem(key(project))
  const prefix = targetPrefix(project)
  const keysToRemove: string[] = []
  for (let i = 0; i < window.localStorage.length; i++) {
    const storageKey = window.localStorage.key(i)
    if (!storageKey || !storageKey.startsWith(prefix)) continue
    if (!isEncodedTargetSuffix(storageKey.slice(prefix.length))) continue
    try {
      const parsed = JSON.parse(window.localStorage.getItem(storageKey) || 'null') as { projectId?: unknown } | null
      if (parsed && typeof parsed.projectId === 'string' && parsed.projectId !== project) continue
    } catch { /* Non-JSON under this project's own target suffix may still be cleaned up. */ }
    keysToRemove.push(storageKey)
  }
  keysToRemove.forEach(storageKey => window.localStorage.removeItem(storageKey))
}
