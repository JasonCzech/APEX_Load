import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { isDelimitedDataSource, parseInlineData } from './inlineDataCodec'
import { normalizeParameterDataLookup } from './scriptEditorImportModel'
import { isReferenceableColumnName, rowsToCSV } from './ux/dataRowGridModel'

/** Why this dataset cannot be moved to a shared data pool, or '' when it can. */
export function datasetPoolMoveBlocker(script: ScriptDefinition, index: number): string {
  const source = script.data_sources?.[index]
  if (!source) return 'Select a dataset to move.'
  if (!isDelimitedDataSource(source)) {
    return 'Only CSV and DAT datasets can become a data pool.'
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
    return `${count} parameter${count === 1 ? ' reads' : 's read'} this dataset, and a script cannot reference a dataset it does not hold. Keep the dataset and bind the alias ${source.name} in a scenario instead; the binding replaces it for that run.`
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
