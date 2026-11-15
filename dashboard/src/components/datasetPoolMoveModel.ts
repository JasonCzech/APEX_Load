import type { ScriptActionDefinition, ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { isDelimitedDataSource, parseInlineData } from './inlineDataCodec'
import { normalizeParameterDataLookup } from './scriptEditorImportModel'
import { isReferenceableColumnName, rowsToCSV } from './ux/dataRowGridModel'

export interface DatasetPoolMoveBlockerOptions {
  hasUnreviewedRawChanges?: boolean
}

function collectForEachSourceUsage(steps: ScriptActionDefinition[] | undefined, targetKey: string): boolean {
  for (const step of steps || []) {
    const control = step.control as {
      for_each?: { source?: string }
      steps?: ScriptActionDefinition[]
      else?: ScriptActionDefinition[]
      else_steps?: ScriptActionDefinition[]
      default?: ScriptActionDefinition[]
      cases?: Array<{ steps?: ScriptActionDefinition[] }>
      branches?: Array<{ steps?: ScriptActionDefinition[] }>
    } | undefined
    if (step.type === 'control_loop' && normalizeParameterDataLookup(control?.for_each?.source) === targetKey) {
      return true
    }
    if (
      collectForEachSourceUsage(control?.steps, targetKey) ||
      collectForEachSourceUsage(control?.else, targetKey) ||
      collectForEachSourceUsage(control?.else_steps, targetKey) ||
      collectForEachSourceUsage(control?.default, targetKey) ||
      (control?.cases || []).some(item => collectForEachSourceUsage(item.steps, targetKey)) ||
      (control?.branches || []).some(branch => collectForEachSourceUsage(branch.steps, targetKey))
    ) {
      return true
    }
  }
  return false
}

/** Reports whether any control_loop for_each step iterates this dataset by name. */
export function datasetHasForEachConsumer(script: ScriptDefinition, sourceName: string): boolean {
  const targetKey = normalizeParameterDataLookup(sourceName)
  if (!targetKey) return false
  return (
    collectForEachSourceUsage(script.init, targetKey) ||
    collectForEachSourceUsage(script.actions, targetKey) ||
    collectForEachSourceUsage(script.teardown, targetKey)
  )
}

/** Why this dataset cannot be moved to a shared data pool, or '' when it can. */
export function datasetPoolMoveBlocker(
  script: ScriptDefinition,
  index: number,
  options?: DatasetPoolMoveBlockerOptions,
): string {
  const source = script.data_sources?.[index]
  if (!source) return 'Select a dataset to move.'
  if (!isDelimitedDataSource(source)) {
    return 'Only CSV and DAT datasets can become a data pool.'
  }
  if (options?.hasUnreviewedRawChanges) {
    return 'Apply or discard raw data edits before moving this dataset to a data pool.'
  }
  if (!(source.inline_data || '').trim()) {
    return "This dataset's rows are not stored in the script, so there is nothing to move."
  }
  const sourceKey = normalizeParameterDataLookup(source.name)
  const readingParameters = (script.parameters || []).filter(
    parameter => normalizeParameterDataLookup(parameter.data_source) === sourceKey,
  )
  if (readingParameters.length > 0) {
    const count = readingParameters.length
    return `${count} parameter${count === 1 ? ' reads' : 's'} this dataset, and a script cannot reference a dataset it does not hold. Keep the dataset and bind the alias ${source.name} in a scenario instead; the binding replaces it for that run.`
  }
  const { columns, rows } = parseInlineData(source)
  if (
    columns.length === 0 ||
    columns.some(column => !isReferenceableColumnName(column)) ||
    new Set(columns).size !== columns.length
  ) {
    return 'Rename the columns first: data pool columns use letters, numbers, underscores and hyphens, and each name once.'
  }
  if (rows.length === 0) {
    return 'Add at least one row before moving this dataset.'
  }
  return ''
}

/** The dataset as a comma-separated file with a header row, for importDataPoolRows. */
export function datasetPoolCSV(source: ScriptDataSource): { columns: string[]; csv: string; rows: number } {
  const { columns, rows } = parseInlineData(source)
  const csv = rowsToCSV(
    columns,
    rows.map(row => Object.fromEntries(columns.map((column, at) => [column, row[at] ?? '']))),
  )
  return { columns, csv, rows: rows.length }
}
