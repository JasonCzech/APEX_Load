import type { ScriptDefinition, ScriptParameterDefinition } from '../types/scripts'
import { isDelimitedDataSource, trimGoSpace } from './inlineDataCodec'
import { findDataSourceIndexByName } from './scriptEditorImportModel'
import { parseInlineData } from './scriptEditorUtils'
import { allocatesUniqueRows, autoAllocatesUniqueRows } from './uniqueRowAllocation'

export { allocatesUniqueRows, autoAllocatesUniqueRows }

export const MAX_PARAMETER_ROW_INDEX = 1_000_000_000

export interface AllocationRowRange {
  start: number
  end: number
}

export interface ParameterAllocationPreviewResult {
  allocated: boolean
  kind: 'counter' | 'rows' | 'none'
  rows: number | null
  usableRows: number | null
  blockSize: number
  population: number
  unusedRows: number | null
  lastVUserRows: number | null
  error: string
}

export function allocationValueCount(
  script: ScriptDefinition,
  parameter: ScriptParameterDefinition,
): number | null {
  const paramType = (parameter.type || 'list').trim().toLowerCase()
  if (paramType === 'counter') return null
  if ((parameter.values?.length ?? 0) > 0) {
    return parameter.values!.length
  }
  if (paramType === 'list' && !parameter.data_source?.trim()) {
    return parameter.values?.length ?? 0
  }
  if ((paramType !== 'file' && paramType !== 'list') || !parameter.data_source?.trim()) {
    return null
  }
  const sourceIdx = findDataSourceIndexByName(script.data_sources, parameter.data_source)
  if (sourceIdx === null) return null
  const source = script.data_sources?.[sourceIdx]
  if (!source || !source.inline_data?.trim()) return null
  const column = trimGoSpace(parameter.column || '')
  if (isDelimitedDataSource(source)) {
    const parsed = parseInlineData(source)
    if (!column || !parsed.columns.includes(column)) {
      return null
    }
    return parsed.rows.length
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
): AllocationRowRange | null {
  if (!Number.isInteger(blockSize) || blockSize <= 0 || !Number.isInteger(vuserOrdinal) || vuserOrdinal < 1) {
    return null
  }
  const ordinal = vuserOrdinal - 1
  const isCounter = (parameter.type || '').trim().toLowerCase() === 'counter'
  const startBase = isCounter ? (parameter.start ?? 0) : Math.max(1, parameter.start_row ?? 1)
  const start = startBase + ordinal * blockSize
  return {
    start,
    end: start + blockSize - 1,
  }
}

export function previewUniqueAllocation(
  script: ScriptDefinition,
  parameter: ScriptParameterDefinition,
  vusers: number,
  iterations: number,
): ParameterAllocationPreviewResult {
  if (!allocatesUniqueRows(parameter)) {
    return {
      allocated: false,
      kind: 'none',
      rows: null,
      usableRows: null,
      blockSize: 0,
      population: 0,
      unusedRows: null,
      lastVUserRows: null,
      error: '',
    }
  }
  if (!Number.isInteger(vusers) || vusers < 1) {
    return {
      allocated: true,
      kind: 'none',
      rows: null,
      usableRows: null,
      blockSize: 0,
      population: vusers,
      unusedRows: null,
      lastVUserRows: null,
      error: 'Virtual user count must be at least 1.',
    }
  }
  if (!Number.isInteger(iterations) || iterations < 0) {
    return {
      allocated: true,
      kind: 'none',
      rows: null,
      usableRows: null,
      blockSize: 0,
      population: vusers,
      unusedRows: null,
      lastVUserRows: null,
      error: 'Iterations must be 0 or greater.',
    }
  }

  const population = vusers
  const paramType = (parameter.type || 'list').trim().toLowerCase()
  const update = (parameter.update || '').trim() || 'each_iteration'
  const onExhaustion = (parameter.on_exhaustion || '').trim() || 'wrap'

  if (paramType === 'counter') {
    const blockSize = parameter.block_size ?? 0
    const step = parameter.step ?? 0
    const end = parameter.end ?? 0
    const autoAllocate = Boolean(parameter.auto_allocate)
    if (
      blockSize <= 0 ||
      blockSize > MAX_PARAMETER_ROW_INDEX ||
      step !== 1 ||
      end !== 0 ||
      autoAllocate
    ) {
      return {
        allocated: true,
        kind: 'counter',
        rows: null,
        usableRows: null,
        blockSize: 0,
        population,
        unusedRows: null,
        lastVUserRows: null,
        error: 'Unique counter requires an explicit positive block size, step 1, no end value, and auto-allocate off.',
      }
    }
    if (onExhaustion === 'error' && iterations > blockSize && update === 'each_iteration') {
      return {
        allocated: true,
        kind: 'counter',
        rows: null,
        usableRows: null,
        blockSize,
        population,
        unusedRows: null,
        lastVUserRows: null,
        error: `Block size ${blockSize} is smaller than ${iterations} iterations with error on exhaustion.`,
      }
    }
    return {
      allocated: true,
      kind: 'counter',
      rows: null,
      usableRows: null,
      blockSize,
      population,
      unusedRows: null,
      lastVUserRows: null,
      error: '',
    }
  }

  const totalRows = allocationValueCount(script, parameter)
  if (totalRows === null) {
    return {
      allocated: true,
      kind: 'rows',
      rows: null,
      usableRows: null,
      blockSize: 0,
      population,
      unusedRows: null,
      lastVUserRows: null,
      error: 'Dataset rows are not embedded locally; attach inline data or preview against the controller.',
    }
  }

  const startOffset = Math.max(0, (parameter.start_row ?? 1) - 1)
  const usableRows = Math.max(0, totalRows - startOffset)
  let blockSize = parameter.block_size ?? 0

  if (blockSize <= 0) {
    if (!autoAllocatesUniqueRows(parameter)) {
      return {
        allocated: true,
        kind: 'rows',
        rows: totalRows,
        usableRows,
        blockSize: 0,
        population,
        unusedRows: null,
        lastVUserRows: null,
        error: 'Unique allocation requires a positive block size.',
      }
    }
    if (update === 'once') {
      blockSize = 1
    } else if (update === 'each_occurrence') {
      return {
        allocated: true,
        kind: 'rows',
        rows: totalRows,
        usableRows,
        blockSize: 0,
        population,
        unusedRows: null,
        lastVUserRows: null,
        error: 'Unique allocation with each_occurrence requires an explicit block_size.',
      }
    } else if (iterations > 0) {
      blockSize = iterations
    } else {
      blockSize = Math.floor(usableRows / population)
    }
  }

  if (blockSize <= 0 || blockSize > MAX_PARAMETER_ROW_INDEX || (population - 1) * blockSize >= usableRows) {
    return {
      allocated: true,
      kind: 'rows',
      rows: totalRows,
      usableRows,
      blockSize: 0,
      population,
      unusedRows: null,
      lastVUserRows: null,
      error: `Insufficient unique rows for ${population} VUsers (${usableRows} usable rows available).`,
    }
  }

  const lastVUserRows = Math.min(blockSize, Math.max(0, usableRows - (population - 1) * blockSize))
  if (onExhaustion === 'error') {
    if (update === 'each_iteration' && iterations > blockSize) {
      return {
        allocated: true,
        kind: 'rows',
        rows: totalRows,
        usableRows,
        blockSize,
        population,
        unusedRows: Math.max(0, usableRows - blockSize * population),
        lastVUserRows,
        error: `Block size ${blockSize} is smaller than ${iterations} iterations with error on exhaustion.`,
      }
    }
    if (iterations > 0 && update !== 'once' && usableRows - (population - 1) * blockSize < Math.min(blockSize, iterations)) {
      return {
        allocated: true,
        kind: 'rows',
        rows: totalRows,
        usableRows,
        blockSize,
        population,
        unusedRows: Math.max(0, usableRows - blockSize * population),
        lastVUserRows,
        error: `Last VUser receives only ${usableRows - (population - 1) * blockSize} rows, fewer than ${Math.min(blockSize, iterations)} required.`,
      }
    }
  }

  return {
    allocated: true,
    kind: 'rows',
    rows: totalRows,
    usableRows,
    blockSize,
    population,
    unusedRows: Math.max(0, usableRows - blockSize * population),
    lastVUserRows,
    error: '',
  }
}
