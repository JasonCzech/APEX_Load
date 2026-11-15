import type { ScenarioDataPoolBinding } from '../types/dataPools'
import type {
  DataSourceKind,
  EffectiveDataNeed,
  EffectiveInputsGroup,
  EffectiveInputsIssue,
  GroupParameterOverrides,
  InputLayer,
  ParameterOverrides,
  ParameterPatch,
} from '../types/inputs'
import type { ScriptParameterDefinition } from '../types/scripts'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'

export const LAYER_LABELS: Record<InputLayer | 'script', string> = {
  script: 'Script',
  scenario: 'Scenario',
  plan_entry: 'Plan entry',
  run: 'This run',
}

export const SOURCE_LABELS: Record<DataSourceKind, string> = {
  script: 'Script data',
  data_pool: 'Data pool',
  live_table: 'Live table for this run',
  project_table: 'Project live table',
  missing: 'Missing',
}

const NON_OVERRIDABLE_FIELDS = new Set(
  FALLBACK_DSL_PARAMETER_CATALOG.fields.filter(field => !field.overridable).map(field => field.name),
)

const LAYER_RANK: Record<InputLayer, number> = {
  scenario: 1,
  plan_entry: 2,
  run: 3,
}

function normalizeParamName(name: string): string {
  return name.trim().toLowerCase()
}

export function normalizeGroupName(name: string): string {
  return name.trim().replace(/\s+/g, ' ').toLowerCase()
}

/** Whether a parameter patch overrides at least one overridable field. */
export function hasParameterPatch(patch?: ParameterPatch): boolean {
  return hasPatchFields(patch)
}

function copyDefinedPatch(patch?: ParameterPatch): ParameterPatch {
  const clean: Record<string, unknown> = {}
  if (!patch) return clean as ParameterPatch
  for (const [key, value] of Object.entries(patch)) {
    if (NON_OVERRIDABLE_FIELDS.has(key) || value === undefined || value === null) continue
    clean[key] = Array.isArray(value) ? [...value] : value
  }
  return clean as ParameterPatch
}

function hasPatchFields(patch?: ParameterPatch): boolean {
  if (!patch) return false
  for (const [key, value] of Object.entries(patch)) {
    if (!NON_OVERRIDABLE_FIELDS.has(key) && value !== undefined && value !== null) return true
  }
  return false
}

/** A parameter with a patch applied: set fields replace, others stay. Never mutates. */
export function applyParameterPatch(
  parameter: ScriptParameterDefinition,
  patch?: ParameterPatch,
): ScriptParameterDefinition {
  const next: Record<string, unknown> = { ...parameter }
  if (Array.isArray(parameter.values)) {
    next.values = [...parameter.values]
  }
  if (patch) {
    for (const [key, value] of Object.entries(patch)) {
      if (NON_OVERRIDABLE_FIELDS.has(key) || value === undefined || value === null) continue
      next[key] = Array.isArray(value) ? [...value] : value
    }
  }
  return next as ScriptParameterDefinition
}

/** The patch for a parameter name, ignoring case and surrounding spaces; undefined when none. */
export function patchFor(overrides: ParameterOverrides | undefined, name: string): ParameterPatch | undefined {
  if (!overrides) return undefined
  const target = normalizeParamName(name)
  if (!target) return undefined
  for (const [key, patch] of Object.entries(overrides)) {
    if (normalizeParamName(key) === target) return patch
  }
  return undefined
}

/** Every parameter of a list with its patch applied; names match ignoring case and surrounding spaces. */
export function applyParameterOverrides(
  parameters: ScriptParameterDefinition[],
  overrides?: ParameterOverrides,
): ScriptParameterDefinition[] {
  return parameters.map(parameter => applyParameterPatch(parameter, patchFor(overrides, parameter.name)))
}

/** Overrides with one parameter's patch replaced; an empty or undefined patch removes the entry. */
export function withParameterPatch(
  overrides: ParameterOverrides | undefined,
  name: string,
  patch: ParameterPatch | undefined,
): ParameterOverrides {
  const target = normalizeParamName(name)
  const next: ParameterOverrides = {}
  if (overrides) {
    for (const [key, existing] of Object.entries(overrides)) {
      if (normalizeParamName(key) === target) continue
      next[key] = copyDefinedPatch(existing)
    }
  }
  const clean = copyDefinedPatch(patch)
  if (hasPatchFields(clean)) {
    next[name] = clean
  }
  return next
}

/** A patch with a delta merged in: a field whose delta value is undefined is removed (reset to inherited). */
export function mergePatch(
  patch: ParameterPatch | undefined,
  delta: Partial<Record<keyof ScriptParameterDefinition, unknown>>,
): ParameterPatch {
  const next: Record<string, unknown> = { ...copyDefinedPatch(patch) }
  for (const [key, value] of Object.entries(delta)) {
    if (NON_OVERRIDABLE_FIELDS.has(key)) continue
    if (value === undefined || value === null) {
      delete next[key]
    } else {
      next[key] = Array.isArray(value) ? [...value] : value
    }
  }
  return next as ParameterPatch
}

/** field -> layer for one parameter: the inherited map, with every field this layer's patch sets marked as `layer`. */
export function overrideProvenance(
  inherited: Record<string, InputLayer> | undefined,
  patch: ParameterPatch | undefined,
  layer: InputLayer,
): Record<string, InputLayer> {
  const next: Record<string, InputLayer> = { ...(inherited || {}) }
  if (patch) {
    for (const [key, value] of Object.entries(patch)) {
      if (NON_OVERRIDABLE_FIELDS.has(key) || value === undefined || value === null) continue
      next[key] = layer
    }
  }
  return next
}

/** The highest layer in a provenance map (run > plan_entry > scenario), or 'script' when empty. */
export function winningLayer(provenance: Record<string, InputLayer>): InputLayer | 'script' {
  let winner: InputLayer | 'script' = 'script'
  let bestRank = 0
  for (const candidate of Object.values(provenance)) {
    const rank = LAYER_RANK[candidate] ?? 0
    if (rank > bestRank) {
      bestRank = rank
      winner = candidate
    }
  }
  return winner
}

/** Override names that match no parameter of the group (stale overrides). */
export function staleOverrideNames(
  parameters: ScriptParameterDefinition[],
  overrides?: ParameterOverrides,
): string[] {
  if (!overrides) return []
  const known = new Set(parameters.map(parameter => normalizeParamName(parameter.name)))
  return Object.keys(overrides).filter(key => hasPatchFields(overrides[key]) && !known.has(normalizeParamName(key)))
}

/** Data needs after this layer's bindings: a binding whose alias matches (ignoring case) supplies the need. */
export function applyBindingsToNeeds(
  needs: EffectiveDataNeed[],
  bindings: ScenarioDataPoolBinding[],
  layer: InputLayer,
  poolName: (id: string) => string | undefined,
  scriptSourceNames: string[],
): EffectiveDataNeed[] {
  const scriptSources = new Set(scriptSourceNames.map(name => normalizeParamName(name)))
  return needs.map(need => {
    const aliasKey = normalizeParamName(need.alias)
    const binding = bindings.find(candidate => normalizeParamName(candidate.alias) === aliasKey && Boolean(aliasKey))
    if (!binding) return need
    const source: DataSourceKind = binding.scope === 'project'
      ? 'project_table'
      : binding.access_mode === 'live'
        ? 'live_table'
        : 'data_pool'
    return {
      ...need,
      source,
      strategy: binding.selection_strategy || undefined,
      layer,
      pool_id: binding.pool_id || undefined,
      pool_name: (binding.pool_id ? poolName(binding.pool_id) : undefined) || binding.pool_name || undefined,
      project_table_id: binding.project_table_id || undefined,
      replaces_script_source: scriptSources.has(aliasKey),
      available_columns: undefined,
    }
  })
}

/** One-line value summary of a parameter for the list. */
export function describeParameterValue(parameter: ScriptParameterDefinition): string {
  if (parameter.type === 'file') {
    const source = parameter.data_source || 'data source'
    return parameter.column ? `${source} → ${parameter.column}` : source
  }
  if (parameter.values && parameter.values.length > 0) {
    const preview = parameter.values.slice(0, 4).join(', ')
    return parameter.values.length > 4 ? `${preview}, … (${parameter.values.length} values)` : preview
  }
  return parameter.type || 'list'
}

const PARAMETER_SELECTION_LABELS: Record<string, string> = {
  sequential: 'Sequential selection',
  random: 'Random selection',
  unique: 'Unique selection',
}

const PARAMETER_UPDATE_LABELS: Record<string, string> = {
  once: 'Once per VUser',
  each_iteration: 'Each iteration',
  each_occurrence: 'Each occurrence',
}

const PARAMETER_EXHAUSTION_LABELS: Record<string, string> = {
  wrap: 'Wrap',
  abort: 'Abort',
  error: 'Error',
  last: 'Last value',
  random: 'Random value',
}

/** One-line summary of applicable selection, update, and exhaustion policies (for read-only run tables). */
export function describeParameterPolicy(parameter: ScriptParameterDefinition): string {
  const kind = (parameter.type || 'list').trim().toLowerCase()
  const parts: string[] = []
  if (kind === 'file' || kind === 'list' || kind === 'counter') {
    if (parameter.same_line_as) {
      parts.push(`Same row as ${parameter.same_line_as}`)
    } else if (parameter.selection) {
      const sel = parameter.selection.trim().toLowerCase()
      parts.push(PARAMETER_SELECTION_LABELS[sel] ?? parameter.selection)
    }
    if (parameter.update) {
      const upd = parameter.update.trim().toLowerCase()
      parts.push(PARAMETER_UPDATE_LABELS[upd] ?? parameter.update)
    }
    if (parameter.on_exhaustion) {
      const exh = parameter.on_exhaustion.trim().toLowerCase()
      parts.push(`On exhaustion: ${PARAMETER_EXHAUSTION_LABELS[exh] ?? parameter.on_exhaustion}`)
    }
    if (typeof parameter.start_row === 'number' && parameter.start_row > 1) {
      parts.push(`Start row: ${parameter.start_row}`)
    }
    if (typeof parameter.block_size === 'number' && parameter.block_size > 0) {
      parts.push(`Block size: ${parameter.block_size}`)
    }
    if (parameter.auto_allocate) {
      parts.push('Auto-allocate rows')
    }
    if (parameter.value_for_each_vuser) {
      parts.push('One value per VUser')
    }
    return parts.join(' · ')
  }
  if (parameter.update) {
    const upd = parameter.update.trim().toLowerCase()
    parts.push(PARAMETER_UPDATE_LABELS[upd] ?? parameter.update)
  }
  if (parameter.format) {
    parts.push(`Format: ${parameter.format}`)
  }
  return parts.join(' · ')
}

/** Number of parameters a layer overrides across groups. */
export function overrideCount(overrides?: GroupParameterOverrides): number {
  if (!overrides) return 0
  let count = 0
  for (const groupOverrides of Object.values(overrides)) {
    if (!groupOverrides) continue
    for (const patch of Object.values(groupOverrides)) {
      if (hasPatchFields(patch)) count += 1
    }
  }
  return count
}

/** One group's parameter overrides matched ignoring case and repeated spaces. */
export function groupOverridesFor(
  overrides: GroupParameterOverrides | undefined,
  groupName: string,
): ParameterOverrides | undefined {
  if (!overrides) return undefined
  const target = normalizeGroupName(groupName)
  if (!target) return undefined
  for (const [key, groupOverrides] of Object.entries(overrides)) {
    if (normalizeGroupName(key) === target) return groupOverrides
  }
  return undefined
}

/** Group overrides map with one group's overrides replaced; empty group overrides or blank group names remove/skip the entry. */
export function withGroupOverrides(
  overrides: GroupParameterOverrides | undefined,
  groupName: string,
  groupPatch: ParameterOverrides | undefined,
): GroupParameterOverrides {
  const trimmedName = groupName.trim()
  const target = normalizeGroupName(trimmedName)
  const next: GroupParameterOverrides = {}
  if (overrides) {
    for (const [key, existing] of Object.entries(overrides)) {
      const normalizedKey = normalizeGroupName(key)
      if (!normalizedKey || (target && normalizedKey === target)) continue
      if (existing && Object.keys(existing).length > 0) {
        next[key] = existing
      }
    }
  }
  if (!target) return next
  if (groupPatch) {
    const clean: ParameterOverrides = {}
    for (const [paramKey, paramPatch] of Object.entries(groupPatch)) {
      const cleaned = copyDefinedPatch(paramPatch)
      if (hasPatchFields(cleaned)) clean[paramKey] = cleaned
    }
    if (Object.keys(clean).length > 0) {
      next[trimmedName] = clean
    }
  }
  return next
}

/** Merges two parameter override maps for one group, combining patches per parameter ignoring case and surrounding spaces. */
export function mergeParameterOverrides(
  base?: ParameterOverrides,
  overlay?: ParameterOverrides,
): ParameterOverrides | undefined {
  let result: ParameterOverrides = {}
  if (base) {
    for (const [paramName, patch] of Object.entries(base)) {
      result = withParameterPatch(result, paramName, patch)
    }
  }
  if (overlay) {
    for (const [paramName, patch] of Object.entries(overlay)) {
      const existing = patchFor(result, paramName)
      result = withParameterPatch(
        result,
        paramName,
        mergePatch(existing, patch as Partial<Record<keyof ScriptParameterDefinition, unknown>>),
      )
    }
  }
  return Object.keys(result).length > 0 ? result : undefined
}

/** The full parameter list for the pre-start PUT: the server's projected list with the pending patches applied. */
export function fullParameterList(
  group: EffectiveInputsGroup,
  pending?: ParameterOverrides,
): ScriptParameterDefinition[] {
  return group.parameters.map(parameter => applyParameterPatch(parameter.effective, patchFor(pending, parameter.name)))
}

export const issueKey = (issue: EffectiveInputsIssue): string =>
  [issue.severity, issue.code, issue.group, issue.parameter, issue.field, issue.alias, issue.message].join('|')

/** Issues for one row. Group names compare ignoring case and repeated spaces; an issue without a group applies to every group. */
export function issuesFor(
  issues: EffectiveInputsIssue[] | undefined,
  target: { group?: string; parameter?: string; alias?: string },
): EffectiveInputsIssue[] {
  if (!issues?.length) return []
  const wantGroup = target.group !== undefined ? normalizeGroupName(target.group) : undefined
  const wantParam = target.parameter !== undefined ? normalizeParamName(target.parameter) : undefined
  const wantAlias = target.alias !== undefined ? normalizeParamName(target.alias) : undefined
  if (wantParam === undefined && wantAlias === undefined) return []
  return issues.filter(issue => {
    if (issue.group) {
      if (wantGroup === undefined || normalizeGroupName(issue.group) !== wantGroup) return false
    }
    if (wantParam !== undefined) {
      return Boolean(issue.parameter && normalizeParamName(issue.parameter) === wantParam)
    }
    return Boolean(issue.alias && normalizeParamName(issue.alias) === wantAlias)
  })
}
