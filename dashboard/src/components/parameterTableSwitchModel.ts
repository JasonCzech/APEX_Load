import type { ScriptDataSource, ScriptDefinition, ScriptParameterDefinition } from '../types/scripts'
import { parameterReadsDataset } from './dslParameterCatalog'
import { isLinkedDataset, parameterColumnForLink, tableStepNameProblem } from './linkedDatasetModel'
import { isLiveTableDataset, isProjectLiveTableDataset } from './liveTableDatasetLabels'
import { datasetRemovalImpact } from './parameterIntegrity'
import { findDataSourceIndexByName, normalizeParameterDataLookup } from './scriptEditorImportModel'

export type ColumnMatchKind = 'exact' | 'case_or_name' | 'fallback' | 'unknown' | 'empty'

export interface SwitchableParameterItem {
  index: number
  parameter: ScriptParameterDefinition
  name: string
}

export interface ParameterColumnMappingPreview {
  parameterIndex: number
  parameterName: string
  previousColumn: string
  nextColumn: string
  match: ColumnMatchKind
}

export interface DetachedSameLineItem {
  parameterIndex: number
  parameterName: string
  previousLeader: string
  direction: 'outgoing' | 'incoming'
}

export interface ParameterTableSwitchPlan {
  parameterIndex: number
  selectedParameter: ScriptParameterDefinition | null
  fromSource: ScriptDataSource | null
  fromSourceIndex: number | null
  targetSource: ScriptDataSource | null
  targetSourceIndex: number | null
  targetSourceName: string
  targetColumns: string[]
  isLocalFromSource: boolean
  isSharedTargetSource: boolean
  sameUnderlyingTable: boolean
  siblingParameters: SwitchableParameterItem[]
  columnMappings: ParameterColumnMappingPreview[]
  detachedSameLineOnAllSwitch: DetachedSameLineItem[]
  detachedSameLineOnSingleSwitch: DetachedSameLineItem[]
  stepReferences: string[]
  tableStepProblem: string
  canRemoveFromSource: boolean
}

export function formatColumnMappingSummary(mapping: ParameterColumnMappingPreview): string {
  if (!mapping.nextColumn) return 'no matching column (select one after switching)'
  const base = `${mapping.previousColumn || 'none'} → ${mapping.nextColumn}`
  if (mapping.match === 'fallback') return `${base} (fallback — column not found)`
  if (mapping.match === 'case_or_name') return `${base} (auto-matched)`
  if (mapping.match === 'unknown') return `${base} (target columns unknown)`
  return base
}

/**
 * Strips `data_source` / `column` bindings while keeping all other parameter
 * fields so `linkRunReadColumns` still sees `{{data.<alias>.<col>}}` tokens.
 */
export function scriptWithoutParameterSourceBindings(script: ScriptDefinition): ScriptDefinition {
  if (!script.parameters?.length) return script
  return {
    ...script,
    parameters: script.parameters.map(parameter => {
      const next = { ...parameter }
      delete next.data_source
      delete next.column
      return next
    }),
  }
}

export interface ApplyParameterTableSwitchResult {
  script: ScriptDefinition
  removedSourceIndex: number | null
  removedSourceName: string | null
  movedCount: number
  detachedNames: string[]
  notice: string
}

/**
 * Reports whether two datasets point to the same underlying table: the same
 * script alias, the same shared project data pool (`pool_id`), or the same
 * project live table (`project_table_id`).
 */
export function areDataSourcesSameSharedTable(
  a?: ScriptDataSource | null,
  b?: ScriptDataSource | null,
): boolean {
  if (!a || !b) return false
  const aName = normalizeParameterDataLookup(a.name)
  const bName = normalizeParameterDataLookup(b.name)
  if (aName && aName === bName) return true
  if (isLinkedDataset(a) && isLinkedDataset(b)) {
    const aPool = (a.pool_id || '').trim()
    const bPool = (b.pool_id || '').trim()
    return Boolean(aPool && bPool && aPool === bPool)
  }
  if (isProjectLiveTableDataset(a) && isProjectLiveTableDataset(b)) {
    const aTable = (a.live_table?.project_table_id || '').trim()
    const bTable = (b.live_table?.project_table_id || '').trim()
    return Boolean(aTable && bTable && aTable === bTable)
  }
  return false
}

/**
 * Finds an existing linked data pool entry in `dataSources` pointing to
 * `poolId`, optionally excluding one dataset index (such as the local table
 * being replaced).
 */
export function findExistingPoolLinkIndex(
  dataSources: readonly ScriptDataSource[] | undefined,
  poolId: string,
  excludeIndex?: number,
): number {
  const wanted = poolId.trim()
  if (!wanted || !dataSources?.length) return -1
  return dataSources.findIndex(
    (source, index) => index !== excludeIndex && isLinkedDataset(source) && (source.pool_id || '').trim() === wanted,
  )
}

/**
 * Reports whether setting `currentName`'s `same_line_as` to
 * `candidateLeaderName` would create a cycle.
 */
export function wouldCreateSameLineCycle(
  parameters: readonly ScriptParameterDefinition[],
  currentName: string,
  candidateLeaderName: string,
): boolean {
  const currentKey = normalizeParameterDataLookup(currentName)
  const candidateKey = normalizeParameterDataLookup(candidateLeaderName)
  if (!currentKey || !candidateKey) return false
  if (candidateKey === currentKey) return true

  const byName = new Map<string, ScriptParameterDefinition>()
  for (const parameter of parameters) {
    const key = normalizeParameterDataLookup(parameter.name)
    if (key && !byName.has(key)) byName.set(key, parameter)
  }

  const visited = new Set<string>()
  let cursor = candidateKey
  while (cursor && !visited.has(cursor)) {
    visited.add(cursor)
    const leader = byName.get(cursor)
    const next = normalizeParameterDataLookup(leader?.same_line_as)
    if (!next) return false
    if (next === currentKey) return true
    cursor = next
  }
  return false
}

function classifyColumnMatch(
  targetSourceName: string,
  targetColumns: readonly string[],
  currentColumn: string | undefined,
  paramName: string,
  columnsComplete = true,
): { nextColumn: string; match: ColumnMatchKind } {
  if (!targetSourceName.trim()) return { nextColumn: '', match: 'empty' }
  const own = (currentColumn || '').trim()
  if (!columnsComplete && own) {
    if (targetColumns.includes(own)) {
      return { nextColumn: own, match: 'exact' }
    }
    return { nextColumn: own, match: 'unknown' }
  }
  const nextColumn = parameterColumnForLink([...targetColumns], currentColumn, paramName)
  if (!nextColumn) return { nextColumn: '', match: 'empty' }
  if (targetColumns.length === 0) return { nextColumn, match: 'unknown' }
  if (own && nextColumn === own && targetColumns.includes(own)) {
    return { nextColumn, match: 'exact' }
  }
  if (
    nextColumn.toLowerCase() === paramName.trim().toLowerCase()
    || (own && nextColumn.toLowerCase() === own.toLowerCase())
  ) {
    return { nextColumn, match: 'case_or_name' }
  }
  return { nextColumn, match: 'fallback' }
}

function sourceByName(
  dataSources: readonly ScriptDataSource[] | undefined,
  name: string | undefined,
): { index: number | null; source: ScriptDataSource | null } {
  const idx = findDataSourceIndexByName(dataSources ? [...dataSources] : undefined, name)
  if (idx === null || !dataSources?.[idx]) return { index: null, source: null }
  return { index: idx, source: dataSources[idx] }
}

function parametersShareEffectiveSource(
  aSource: ScriptDataSource | null,
  aSourceName: string,
  bSource: ScriptDataSource | null,
  bSourceName: string,
): boolean {
  if (aSource && bSource) return areDataSourcesSameSharedTable(aSource, bSource)
  if (aSource || bSource) return false
  const aKey = normalizeParameterDataLookup(aSourceName)
  const bKey = normalizeParameterDataLookup(bSourceName)
  return Boolean(aKey && bKey && aKey === bKey)
}

function buildParamIndexByName(parameters: readonly ScriptParameterDefinition[]): Map<string, number> {
  const paramIndexByName = new Map<string, number>()
  parameters.forEach((parameter, index) => {
    const key = normalizeParameterDataLookup(parameter.name)
    if (key && !paramIndexByName.has(key)) paramIndexByName.set(key, index)
  })
  return paramIndexByName
}

function findDetachedSameLineItems(
  parameters: readonly ScriptParameterDefinition[],
  dataSources: readonly ScriptDataSource[],
  movedIndices: ReadonlySet<number>,
  targetSource: ScriptDataSource | null,
  targetSourceName: string,
): DetachedSameLineItem[] {
  const paramIndexByName = buildParamIndexByName(parameters)
  const effectiveSourceFor = (index: number): { reads: boolean; source: ScriptDataSource | null; name: string } => {
    const param = parameters[index]
    const reads = Boolean(param && parameterReadsDataset(param))
    if (!reads) return { reads: false, source: null, name: '' }
    if (movedIndices.has(index)) {
      return {
        reads: true,
        source: targetSource,
        name: targetSource?.name || targetSourceName,
      }
    }
    const match = sourceByName(dataSources, param?.data_source)
    return {
      reads: true,
      source: match.source,
      name: match.source?.name || param?.data_source || '',
    }
  }

  const detached: DetachedSameLineItem[] = []
  parameters.forEach((parameter, index) => {
    const rawLeader = (parameter.same_line_as || '').trim()
    const leaderKey = normalizeParameterDataLookup(rawLeader)
    if (!leaderKey) return
    const leaderIdx = paramIndexByName.get(leaderKey)
    const selfMoved = movedIndices.has(index)
    const leaderMoved = leaderIdx !== undefined && movedIndices.has(leaderIdx)
    if (!selfMoved && !leaderMoved) return

    const selfEff = effectiveSourceFor(index)
    const leaderEff = leaderIdx !== undefined
      ? effectiveSourceFor(leaderIdx)
      : { reads: false, source: null, name: '' }
    const staysCompatible = leaderIdx !== undefined
      && leaderIdx !== index
      && selfEff.reads
      && leaderEff.reads
      && parametersShareEffectiveSource(selfEff.source, selfEff.name, leaderEff.source, leaderEff.name)
    if (!staysCompatible) {
      detached.push({
        parameterIndex: index,
        parameterName: parameter.name || `Parameter ${index + 1}`,
        previousLeader: (leaderIdx !== undefined ? parameters[leaderIdx]?.name : '') || rawLeader,
        direction: selfMoved ? 'outgoing' : 'incoming',
      })
    }
  })
  return detached
}

/**
 * Computes the impact of switching `script.parameters[parameterIdx]` to
 * `targetSourceName`: sibling parameters on the same source, column mappings,
 * `same_line_as` detachments on all-sibling vs single-parameter switches, and
 * whether the old local source becomes unused.
 */
export function analyzeParameterTableSwitch(
  script: ScriptDefinition,
  parameterIdx: number,
  targetSourceName: string,
  targetColumns: readonly string[],
  options?: { targetSourceOverride?: ScriptDataSource | null; columnsComplete?: boolean } | null,
): ParameterTableSwitchPlan {
  const targetSourceOverride = options?.targetSourceOverride ?? null
  const columnsComplete = options?.columnsComplete ?? true
  const parameters = script.parameters || []
  const dataSources = script.data_sources || []
  const selectedParameter = parameterIdx >= 0 && parameterIdx < parameters.length ? parameters[parameterIdx] : null
  const fromMatch = selectedParameter && parameterReadsDataset(selectedParameter)
    ? sourceByName(dataSources, selectedParameter.data_source)
    : { index: null, source: null }
  const effectiveTargetNameInput = targetSourceOverride?.name || targetSourceName
  const targetMatch = targetSourceOverride
    ? {
      index: findDataSourceIndexByName(dataSources, targetSourceOverride.name),
      source: targetSourceOverride,
    }
    : effectiveTargetNameInput.trim()
      ? sourceByName(dataSources, effectiveTargetNameInput)
      : { index: null, source: null }

  const isLocalFromSource = Boolean(
    fromMatch.source
    && !isLinkedDataset(fromMatch.source)
    && !isLiveTableDataset(fromMatch.source),
  )
  const isSharedTargetSource = Boolean(
    targetMatch.source
    && (isLinkedDataset(targetMatch.source) || isLiveTableDataset(targetMatch.source)),
  )
  const sameUnderlyingTable = Boolean(
    fromMatch.source
    && targetMatch.source
    && areDataSourcesSameSharedTable(fromMatch.source, targetMatch.source),
  )

  const fromNameKey = normalizeParameterDataLookup(
    fromMatch.source?.name ?? (selectedParameter && parameterReadsDataset(selectedParameter) ? selectedParameter.data_source : ''),
  )
  const siblingParameters: SwitchableParameterItem[] = fromNameKey
    ? parameters.flatMap((parameter, index) => {
      if (index === parameterIdx) return []
      if (!parameterReadsDataset(parameter)) return []
      if (normalizeParameterDataLookup(parameter.data_source) !== fromNameKey) return []
      return [{ index, parameter, name: parameter.name || `Parameter ${index + 1}` }]
    })
    : []

  const resolvedTargetName = targetMatch.source?.name || effectiveTargetNameInput.trim()
  const cols = [...targetColumns]
  const columnMappings: ParameterColumnMappingPreview[] = []
  if (selectedParameter) {
    const mapped = classifyColumnMatch(resolvedTargetName, cols, selectedParameter.column, selectedParameter.name || '', columnsComplete)
    columnMappings.push({
      parameterIndex: parameterIdx,
      parameterName: selectedParameter.name || `Parameter ${parameterIdx + 1}`,
      previousColumn: (selectedParameter.column || '').trim(),
      nextColumn: mapped.nextColumn,
      match: mapped.match,
    })
  }
  for (const sibling of siblingParameters) {
    const mapped = classifyColumnMatch(resolvedTargetName, cols, sibling.parameter.column, sibling.name, columnsComplete)
    columnMappings.push({
      parameterIndex: sibling.index,
      parameterName: sibling.name,
      previousColumn: (sibling.parameter.column || '').trim(),
      nextColumn: mapped.nextColumn,
      match: mapped.match,
    })
  }

  const singleMoved = new Set<number>(selectedParameter ? [parameterIdx] : [])
  const allMoved = new Set<number>(selectedParameter ? [parameterIdx, ...siblingParameters.map(item => item.index)] : [])
  const detachedSameLineOnSingleSwitch = selectedParameter
    ? findDetachedSameLineItems(parameters, dataSources, singleMoved, targetMatch.source, resolvedTargetName)
    : []
  const detachedSameLineOnAllSwitch = selectedParameter
    ? findDetachedSameLineItems(parameters, dataSources, allMoved, targetMatch.source, resolvedTargetName)
    : []

  const stepReferences = fromMatch.source
    ? datasetRemovalImpact(script, fromMatch.source.name).stepPaths
    : []
  const tableStepProblem = fromMatch.source ? tableStepNameProblem(script, fromMatch.source.name) : ''
  const canRemoveFromSource = Boolean(
    isLocalFromSource
    && fromMatch.index !== null
    && fromMatch.index !== targetMatch.index
    && targetMatch.source
    && stepReferences.length === 0
    && !tableStepProblem,
  )

  return {
    parameterIndex: parameterIdx,
    selectedParameter,
    fromSource: fromMatch.source,
    fromSourceIndex: fromMatch.index,
    targetSource: targetMatch.source,
    targetSourceIndex: targetMatch.index,
    targetSourceName: resolvedTargetName,
    targetColumns: cols,
    isLocalFromSource,
    isSharedTargetSource,
    sameUnderlyingTable,
    siblingParameters,
    columnMappings,
    detachedSameLineOnAllSwitch,
    detachedSameLineOnSingleSwitch,
    stepReferences,
    tableStepProblem,
    canRemoveFromSource,
  }
}

/**
 * Applies a previously analyzed parameter table switch atomically, preserving
 * intra-table `same_line_as` references, detaching any broken cross-table
 * `same_line_as` links to `sequential`, and optionally removing the unused
 * local dataset.
 */
export function applyParameterTableSwitch(
  script: ScriptDefinition,
  plan: ParameterTableSwitchPlan,
  options: { scope: 'all' | 'single'; removeUnusedSource: boolean },
): ApplyParameterTableSwitchResult {
  const parameters = script.parameters || []
  const dataSources = script.data_sources || []
  if (!plan.selectedParameter) {
    return {
      script,
      removedSourceIndex: null,
      removedSourceName: null,
      movedCount: 0,
      detachedNames: [],
      notice: '',
    }
  }

  const movedIndices = new Set<number>([plan.parameterIndex])
  if (options.scope === 'all') {
    for (const sibling of plan.siblingParameters) movedIndices.add(sibling.index)
  }

  const mappingByIndex = new Map(plan.columnMappings.map(mapping => [mapping.parameterIndex, mapping]))
  const detachedItems = findDetachedSameLineItems(parameters, dataSources, movedIndices, plan.targetSource, plan.targetSourceName)
  const detachedIndexSet = new Set(detachedItems.map(item => item.parameterIndex))
  const detachedNames: string[] = []
  const detachedNameSet = new Set<string>()
  for (const item of detachedItems) {
    const key = normalizeParameterDataLookup(item.parameterName)
    if (!key || detachedNameSet.has(key)) continue
    detachedNameSet.add(key)
    detachedNames.push(item.parameterName)
  }

  const nextParameters = parameters.map((parameter, index) => {
    const next = { ...parameter }
    if (movedIndices.has(index)) {
      if (plan.targetSourceName) next.data_source = plan.targetSourceName
      else delete next.data_source
      const mapping = mappingByIndex.get(index)
      if (mapping) {
        if (mapping.nextColumn) next.column = mapping.nextColumn
        else delete next.column
      }
    }
    if (detachedIndexSet.has(index)) {
      delete next.same_line_as
      delete next.auto_allocate
      next.selection = 'sequential'
    }
    return next
  })

  const shouldRemoveUnused = Boolean(
    options.removeUnusedSource
    && plan.canRemoveFromSource
    && plan.fromSourceIndex !== null
    && (options.scope === 'all' || plan.siblingParameters.length === 0),
  )

  const removedSourceIndex = shouldRemoveUnused ? plan.fromSourceIndex : null
  const removedSourceName = shouldRemoveUnused && plan.fromSource ? plan.fromSource.name : null
  const nextDataSources = shouldRemoveUnused && plan.fromSourceIndex !== null
    ? dataSources.filter((_, index) => index !== plan.fromSourceIndex)
    : dataSources

  const nextScript: ScriptDefinition = {
    ...script,
    ...(nextDataSources !== dataSources ? { data_sources: nextDataSources } : {}),
    parameters: nextParameters,
  }

  const targetLabel = plan.targetSource?.pool_name?.trim()
    ? `${plan.targetSourceName} (${plan.targetSource.pool_name.trim()})`
    : plan.targetSourceName || 'no dataset'
  const movedNames = Array.from(movedIndices)
    .sort((a, b) => a - b)
    .map(index => nextParameters[index]?.name || `Parameter ${index + 1}`)
  const summaryParts: string[] = [
    movedNames.length === 1
      ? `Switched ${movedNames[0]} to ${targetLabel}.`
      : `Switched ${movedNames.length} parameters (${movedNames.join(', ')}) to ${targetLabel}.`,
  ]
  if (detachedNames.length > 0) {
    summaryParts.push(`Reset Same row as to Sequential on ${detachedNames.join(', ')}.`)
  }
  if (removedSourceName) {
    summaryParts.push(`Removed unused local dataset ${removedSourceName}.`)
  }
  summaryParts.push('Undo structural edit restores the previous setup.')

  return {
    script: nextScript,
    removedSourceIndex,
    removedSourceName,
    movedCount: movedNames.length,
    detachedNames,
    notice: summaryParts.join(' '),
  }
}
