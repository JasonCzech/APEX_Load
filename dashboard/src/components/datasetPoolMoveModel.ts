import type { ScriptActionDefinition, ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { isDelimitedDataSource, parseInlineData, summarizeColumnRowRange } from './inlineDataCodec'
import { tableStepNameProblem } from './linkedDatasetModel'
import { normalizeParameterDataLookup } from './scriptEditorImportModel'
import { isReferenceableColumnName, rowsToCSV } from './ux/dataRowGridModel'

export interface DatasetPoolMoveBlockerOptions {
  hasUnreviewedRawChanges?: boolean
  /** Whether the viewer may create data pools; 'unknown' while the check runs, 'failed' when it could not run. */
  manageAccess?: 'unknown' | 'allowed' | 'denied' | 'failed'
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

/** The blocker while the permission check runs. */
export const DATASET_POOL_MOVE_CHECKING = 'Checking permission…'
/** The blocker when the permission check failed: the author can check again. */
export const DATASET_POOL_MOVE_ACCESS_FAILED = 'Could not check whether you can create data pools.'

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
  if (options?.manageAccess === 'unknown') return DATASET_POOL_MOVE_CHECKING
  if (options?.manageAccess === 'failed') return DATASET_POOL_MOVE_ACCESS_FAILED
  if (options?.manageAccess === 'denied') {
    return 'Creating a data pool needs the manage data pools permission. You can still use an existing data pool instead.'
  }
  const tableProblem = tableStepNameProblem(script, source.name)
  if (tableProblem) return tableProblem
  if (options?.hasUnreviewedRawChanges) {
    return 'Apply or discard the data edits not applied yet before moving this dataset to a data pool.'
  }
  if ((source.encoding || '').trim()) {
    return `This dataset's rows are stored encoded (${source.encoding!.trim()}), so they cannot be moved here. Use an existing data pool instead.`
  }
  if (!(source.inline_data || '').trim()) {
    return "This dataset's rows are not stored in the script, so there is nothing to move."
  }
  // Parameters and steps keep reading the dataset: it becomes a link to the new data pool.
  const { columns, rows } = parseInlineData(source)
  if (
    columns.length === 0 ||
    columns.some(column => !isReferenceableColumnName(column)) ||
    new Set(columns).size !== columns.length
  ) {
    return 'Rename the columns first: data pool columns use letters, numbers, underscores and hyphens, and each name once.'
  }
  const range = summarizeColumnRowRange(source)
  if (rows.length === 0 || range.max === 0) {
    return 'Add at least one row before moving this dataset.'
  }
  if (range.jagged) {
    return 'Columns in this dataset have different row counts. Give every column the same number of rows before moving it to a data pool.'
  }
  return ''
}

/** The dataset as a comma-separated file with a header row, for importDataPoolRows. */
export function datasetPoolCSV(source: ScriptDataSource): { columns: string[]; csv: string; rows: number } {
  const { columns, rows } = parseInlineData(source)
  const activeRows = rows.slice(0, summarizeColumnRowRange(source).max)
  const csv = rowsToCSV(
    columns,
    activeRows.map(row => Object.fromEntries(columns.map((column, at) => [column, row[at] ?? '']))),
  )
  return { columns, csv, rows: activeRows.length }
}
