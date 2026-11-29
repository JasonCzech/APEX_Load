import type { ScriptDataSource, ScriptDefinition, ScriptParameterDefinition } from '../types/scripts'
import { canonicalParameterType, parameterReadsDataset, type DslParameterCatalog } from './dslParameterCatalog'
import { dataSourceColumns, effectiveColumnRowCount, isDelimitedDataSource, trimGoSpace } from './inlineDataCodec'
import { findDataSourceIndexByName, normalizeParameterDataLookup } from './scriptEditorImportModel'
import { parseInlineData } from './scriptEditorUtils'
import { allocatesUniqueRows, autoAllocatesUniqueRows } from './uniqueRowAllocation'

export { allocatesUniqueRows, autoAllocatesUniqueRows }

export interface AllocationRowRange {
  start: number
  end: number
}

export interface AllocationPreviewSlice {
  parameters: ScriptParameterDefinition[]
  dataSources: ScriptDataSource[]
}

export function allocationValueCount(
  script: ScriptDefinition,
  parameter: ScriptParameterDefinition,
  catalog?: DslParameterCatalog,
): number | null {
  const paramType = canonicalParameterType(parameter.type, catalog) || 'list'
  if (paramType !== 'file' && paramType !== 'list') return null
  if ((parameter.values?.length ?? 0) > 0) {
    return parameter.values!.length
  }
  if (paramType === 'list' && !parameter.data_source?.trim()) {
    return parameter.values?.length ?? 0
  }
  if (!parameter.data_source?.trim()) {
    return null
  }
  const sourceIdx = findDataSourceIndexByName(script.data_sources, parameter.data_source)
  if (sourceIdx === null) return null
  const source = script.data_sources?.[sourceIdx]
  if (!source || !source.inline_data?.trim()) return null
  const column = trimGoSpace(parameter.column || '')
  if (isDelimitedDataSource(source)) {
    const parsed = parseInlineData(source)
    const columnIndex = column ? parsed.columns.indexOf(column) : -1
    if (columnIndex < 0) {
      return null
    }
    return effectiveColumnRowCount(source, parsed, columnIndex)
  }
  if ((source.type || '').trim().toLowerCase() === 'jsonl') {
    const fields = Object.keys(source.fields || {}).map(trimGoSpace).filter(Boolean)
    if (fields.length > 0 && (!column || !fields.includes(column))) {
      return null
    }
    return source.inline_data.split(/\r?\n/).filter(line => trimGoSpace(line) !== '').length
  }
  return null
}

export function allocationRowRange(
  parameter: ScriptParameterDefinition,
  blockSize: number,
  vuserOrdinal: number,
  catalog?: DslParameterCatalog,
): AllocationRowRange | null {
  if (!Number.isInteger(blockSize) || blockSize <= 0 || !Number.isInteger(vuserOrdinal) || vuserOrdinal < 1) {
    return null
  }
  const ordinal = vuserOrdinal - 1
  const isCounter = canonicalParameterType(parameter.type, catalog) === 'counter'
  const startBase = isCounter ? (parameter.start ?? 0) : Math.max(1, parameter.start_row ?? 1)
  const start = startBase + ordinal * blockSize
  return {
    start,
    end: start + blockSize - 1,
  }
}

export function allocationPreviewSlice(
  script: ScriptDefinition,
  parameter: ScriptParameterDefinition,
  catalog?: DslParameterCatalog,
): AllocationPreviewSlice {
  const byName = new Map(
    (script.parameters || [])
      .filter(candidate => candidate.name?.trim())
      .map(candidate => [normalizeParameterDataLookup(candidate.name), candidate]),
  )
  const parameters: ScriptParameterDefinition[] = [parameter]
  const seen = new Set<string>()
  const startKey = normalizeParameterDataLookup(parameter.name)
  if (startKey) seen.add(startKey)

  let nextName = normalizeParameterDataLookup(parameter.same_line_as)
  while (nextName && !seen.has(nextName)) {
    seen.add(nextName)
    const target = byName.get(nextName)
    if (!target) break
    parameters.push(target)
    nextName = normalizeParameterDataLookup(target.same_line_as)
  }

  const neededSources = new Set(
    parameters
      .filter(candidate => parameterReadsDataset(candidate, catalog))
      .map(candidate => normalizeParameterDataLookup(candidate.data_source))
      .filter(Boolean),
  )
  const dataSources = (script.data_sources || []).filter(source =>
    neededSources.has(normalizeParameterDataLookup(source.name)),
  )
  return { parameters, dataSources }
}

export function allocationPreviewBlocker(
  script: ScriptDefinition,
  parameter: ScriptParameterDefinition,
  catalog?: DslParameterCatalog,
): string {
  const paramType = canonicalParameterType(parameter.type, catalog) || 'list'
  if (paramType === 'counter') return ''
  if ((parameter.values?.length ?? 0) > 0) return ''
  if (paramType !== 'file' && paramType !== 'list') return ''

  const sourceName = (parameter.data_source || '').trim()
  if (!sourceName) {
    return paramType === 'file'
      ? 'Select a dataset for this file parameter to preview unique row allocation.'
      : ''
  }
  const sourceIdx = findDataSourceIndexByName(script.data_sources, sourceName)
  if (sourceIdx === null) {
    return `Dataset "${sourceName}" is missing from this script.`
  }
  const source = script.data_sources?.[sourceIdx]
  if (!source) {
    return `Dataset "${sourceName}" is missing from this script.`
  }
  if (!source.inline_data?.trim()) {
    return 'Dataset rows are not embedded locally, so capacity cannot be checked here.'
  }

  const column = trimGoSpace(parameter.column || '')
  if (isDelimitedDataSource(source)) {
    const columns = dataSourceColumns(source)
    if (!columns.length) {
      return `Dataset "${source.name}" has no columns or rows yet.`
    }
    if (!column) {
      return 'Choose a column on this dataset to check unique row allocation.'
    }
    if (!columns.some(candidate => trimGoSpace(candidate) === column)) {
      return `Column "${column}" was not found in dataset "${source.name}".`
    }
  } else if ((source.type || '').trim().toLowerCase() === 'jsonl') {
    const fields = Object.keys(source.fields || {}).map(trimGoSpace).filter(Boolean)
    if (fields.length > 0) {
      if (!column) {
        return 'Choose a column on this dataset to check unique row allocation.'
      }
      if (!fields.includes(column)) {
        return `Column "${column}" was not found in dataset "${source.name}".`
      }
    }
  }
  return ''
}
