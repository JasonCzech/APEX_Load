import type { ScriptDefinition, ScriptDataSource, ScriptParameterDefinition } from '../types/scripts'
import { hasHeaderRow, resolveInlineDataDelimiter } from './inlineDataCodec'
import {
  EMPTY_DATA_SOURCE,
  EMPTY_PARAMETER,
  parseInlineData,
  sanitizeVarName,
  stringifyInlineData,
} from './scriptEditorUtils'
import { applyParameterTypeDefaults } from './scriptParameterFormat'
import { getCachedDslParameterCatalog, pruneParameterForType } from './dslParameterCatalog'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'
import { normalizeParameterDataLookup } from './scriptEditorImportModel'

type ScriptData = ScriptDefinition
type DataSourceConfig = ScriptDataSource
type ParameterConfig = ScriptParameterDefinition

export interface ParameterSameLineOption {
  label: string
  value: string
}

export function getSameLineParameterOptions(
  parameters: ParameterConfig[],
  idx: number | null,
): ParameterSameLineOption[] {
  if (idx === null) return []
  const current = parameters[idx]
  const sourceName = normalizeParameterDataLookup(current?.data_source)
  if (!current || !sourceName || (current.type !== 'file' && current.type !== 'list')) return []
  return parameters
    .map((parameter, index) => ({ parameter, index }))
    .filter(({ parameter, index }) =>
      index !== idx
      && Boolean(parameter.name?.trim())
      && (parameter.type === 'file' || parameter.type === 'list')
      && normalizeParameterDataLookup(parameter.data_source) === sourceName,
    )
    .map(({ parameter }) => ({
      label: `${parameter.name}${parameter.column ? ` (${parameter.column})` : ''}`,
      value: parameter.name || '',
    }))
}

export function getSameLineParameterSelectOptions(
  parameter: ParameterConfig,
  sameLineOptions: ParameterSameLineOption[],
): ParameterSameLineOption[] {
  const currentValue = parameter.same_line_as?.trim()
  if (!currentValue || sameLineOptions.some(option => option.value === currentValue)) return sameLineOptions
  return [{ label: `${currentValue} (unmatched)`, value: currentValue }, ...sameLineOptions]
}

export type DataSourceDelimiterChoice = 'auto' | 'comma' | 'tab' | 'custom'
export type DataSourceSortDirection = 'asc' | 'desc'

const dataSourceSortCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

export function getDataSourceDelimiterChoice(source: DataSourceConfig): DataSourceDelimiterChoice {
  const rawDelimiter = source.delimiter || ''
  if (rawDelimiter === '\t') return 'tab'
  const delimiter = rawDelimiter.trim()
  const normalized = delimiter.toLowerCase()
  if (!delimiter || normalized === 'auto') return 'auto'
  if (normalized === 'comma' || delimiter === ',') return 'comma'
  if (delimiter === '\\t' || normalized === 'tab') return 'tab'
  return 'custom'
}

export function getDataSourceDelimiterValue(choice: DataSourceDelimiterChoice, custom = ''): string {
  if (choice === 'auto') return 'auto'
  if (choice === 'tab') return 'tab'
  if (choice === 'comma') return 'comma'
  return custom
}

export function customDelimiterError(value: string): string {
  if (value === '\r' || value === '\n') return 'Quotes and line breaks cannot be used as a delimiter.'
  if (value === '\t') return 'Use Comma or Tab for that separator.'
  const trimmed = value.trim()
  if (!trimmed) return 'Enter a single delimiter character.'
  if (trimmed === '\\t' || trimmed === ',') return 'Use Comma or Tab for that separator.'
  if (Array.from(trimmed).length !== 1) return 'Use a single delimiter character.'
  if (trimmed === '"') return 'Quotes and line breaks cannot be used as a delimiter.'
  return ''
}

export function formatDataSourceDelimiterLabel(source: DataSourceConfig): string {
  const choice = getDataSourceDelimiterChoice(source)
  const resolved = resolveInlineDataDelimiter(source)
  if (choice === 'auto') return `Auto: ${resolved === '\t' ? 'Tab' : 'Comma'}`
  if (choice === 'tab') return 'Tab'
  if (choice === 'comma') return 'Comma'
  return `Custom (${resolved})`
}

export function compareDataSourceCellValues(first: string | undefined, second: string | undefined): number {
  const normalizedFirst = (first || '').trim()
  const normalizedSecond = (second || '').trim()
  return dataSourceSortCollator.compare(normalizedFirst, normalizedSecond)
}

export function formatDataSourceColumnLabel(column: string | undefined, colIdx: number): string {
  const normalized = (column || '').trim()
  return normalized || `Column ${colIdx + 1}`
}

export function dataSourceRowMatchesFilter(
  row: string[],
  query: string,
  filterColumn: number | 'all',
): boolean {
  const normalizedQuery = query.trim().toLowerCase()
  if (!normalizedQuery) return true
  const values = filterColumn === 'all' ? row : [row[filterColumn] || '']
  return values.some(value => (value || '').toLowerCase().includes(normalizedQuery))
}

export function getParameterDataColumnIndexes(parameter: ParameterConfig, columns: string[]): number[] {
  const configuredColumn = normalizeParameterDataLookup(parameter.column)
  if (!configuredColumn) {
    return columns.length === 1 ? [0] : []
  }

  const exactColumnIndex = columns.findIndex(column => normalizeParameterDataLookup(column) === configuredColumn)
  if (exactColumnIndex >= 0) return [exactColumnIndex]

  return columns.length === 1 ? [0] : []
}

export function stringifyFocusedParameterData(source: DataSourceConfig, parsed: { columns: string[]; rows: string[][] }, columnIndexes: number[]): string {
  const columns = columnIndexes.map(colIdx => parsed.columns[colIdx] || `col_${colIdx + 1}`)
  const rows = parsed.rows.map(row => columnIndexes.map(colIdx => row[colIdx] || ''))
  return stringifyInlineData(source, columns, rows)
}

export function mergeFocusedParameterData(
  source: DataSourceConfig,
  parsed: { columns: string[]; rows: string[][] },
  columnIndexes: number[],
  rawValue: string,
): string {
  const viewSource: DataSourceConfig = {
    ...source,
    columns: !hasHeaderRow(source) ? columnIndexes.map(colIdx => parsed.columns[colIdx] || `col_${colIdx + 1}`) : [],
    inline_data: rawValue,
  }
  const focused = parseInlineData(viewSource)
  const nextColumns = [...parsed.columns]
  if (hasHeaderRow(source)) {
    columnIndexes.forEach((colIdx, position) => {
      const nextName = focused.columns[position]?.trim()
      if (nextName) nextColumns[colIdx] = nextName
    })
  }

  const rowCount = Math.max(parsed.rows.length, focused.rows.length)
  const nextRows = Array.from({ length: rowCount }, (_, rowIdx) => {
    const nextRow = [...(parsed.rows[rowIdx] || [])]
    while (nextRow.length < nextColumns.length) nextRow.push('')
    columnIndexes.forEach((colIdx, position) => {
      nextRow[colIdx] = focused.rows[rowIdx]?.[position] || ''
    })
    return nextRow.slice(0, nextColumns.length)
  })

  return stringifyInlineData(source, nextColumns, nextRows)
}

interface ParameterSourceMergeCandidate {
  columnIndex: number | null
  parameter: ParameterConfig
  parameterIndex: number
  parsed: { columns: string[]; rows: string[][] }
  source: DataSourceConfig
  sourceIndex: number
  targetColumn: string
}

export interface ParameterSourceMergeSummary {
  canMerge: boolean
  parameterCount: number
  sourceCount: number
}

export interface ParameterSourceMergeResult extends ParameterSourceMergeSummary {
  mergedSourceIndex: number
  mergedSourceName: string
  rowCount: number
  script: ScriptData
}

function isParameterSourceMergeEligible(source?: DataSourceConfig | null): source is DataSourceConfig {
  if (!source) return false
  const type = (source.type || '').trim().toLowerCase()
  // A link holds no rows of its own: merging it would make an empty CSV of a data pool's columns.
  if (type === 'data_pool') return false
  const path = (source.path || source.name || '').trim().toLowerCase()
  return type === 'csv' || type === 'dat' || path.endsWith('.csv') || path.endsWith('.dat')
}

function uniqueParameterMergeColumnName(requested: string, used: Set<string>): string {
  const base = (requested || 'parameter').trim() || 'parameter'
  let candidate = base
  let suffix = 2
  while (used.has(normalizeParameterDataLookup(candidate))) {
    candidate = `${base}_${suffix}`
    suffix += 1
  }
  used.add(normalizeParameterDataLookup(candidate))
  return candidate
}

export interface DatasetRawDraftState {
  value: string
  base: string
  sourceBase?: string
}

export function rawDraftKey(name: string): string {
  return name.trim().toLowerCase()
}

export function hasUnreviewedRawDraft<T extends DatasetRawDraftState>(
  source: DataSourceConfig | undefined | null,
  drafts?: Record<string, T>,
): boolean {
  if (!source || !drafts) return false
  const key = rawDraftKey(source.name)
  if (!key) return false
  const draft = drafts[key]
  return Boolean(draft && (source.inline_data || '') === (draft.sourceBase ?? draft.base) && draft.value !== draft.base)
}

export function pruneDatasetRawDrafts<T extends DatasetRawDraftState>(
  current: Record<string, T>,
  dataSources?: DataSourceConfig[],
): Record<string, T> {
  const sources = dataSources || []
  let changed = false
  const next: Record<string, T> = {}
  for (const [key, draft] of Object.entries(current)) {
    const source = sources.find(candidate => rawDraftKey(candidate.name) === key)
    const currentSourceBase = source ? (source.inline_data || '') : null
    const expectedSourceBase = draft.sourceBase ?? draft.base
    if (!source || currentSourceBase !== expectedSourceBase || draft.value === draft.base) {
      changed = true
      continue
    }
    next[key] = draft
  }
  return changed ? next : current
}

function uniqueMergedParameterSourceName(sources: DataSourceConfig[]): string {
  const used = new Set(sources.map(source => normalizeParameterDataLookup(source.name)))
  const base = 'merged_parameters'
  let candidate = base
  let suffix = 2
  while (used.has(normalizeParameterDataLookup(candidate))) {
    candidate = `${base}_${suffix}`
    suffix += 1
  }
  return candidate
}

function collectParameterSourceMergeCandidates(script: ScriptData): ParameterSourceMergeCandidate[] {
  const sources = script.data_sources || []
  const sourceByName = new Map<string, { index: number; source: DataSourceConfig }>()
  sources.forEach((source, index) => {
    const key = normalizeParameterDataLookup(source.name)
    if (key) sourceByName.set(key, { index, source })
  })

  const usedColumns = new Set<string>()
  return (script.parameters || []).flatMap((parameter, parameterIndex) => {
    if (parameter.type !== 'file' && parameter.type !== 'list') return []
    const sourceMatch = sourceByName.get(normalizeParameterDataLookup(parameter.data_source))
    if (!sourceMatch || !isParameterSourceMergeEligible(sourceMatch.source)) return []

    const parsed = parseInlineData(sourceMatch.source)
    const columnIndexes = getParameterDataColumnIndexes(parameter, parsed.columns)
    const columnIndex = columnIndexes[0] ?? null
    const sourceColumnName = columnIndex !== null ? parsed.columns[columnIndex] : ''
    const targetColumn = uniqueParameterMergeColumnName(
      parameter.name || parameter.column || sourceColumnName || `parameter_${parameterIndex + 1}`,
      usedColumns,
    )

    return [{
      columnIndex,
      parameter,
      parameterIndex,
      parsed,
      source: sourceMatch.source,
      sourceIndex: sourceMatch.index,
      targetColumn,
    }]
  })
}

export function summarizeParameterSourceMerge(script: ScriptData): ParameterSourceMergeSummary {
  const candidates = collectParameterSourceMergeCandidates(script)
  const sourceCount = new Set(candidates.map(candidate => candidate.sourceIndex)).size
  return {
    canMerge: sourceCount > 1 && candidates.length > 0 && parameterSourceMergeIsLossless(script, candidates),
    parameterCount: candidates.length,
    sourceCount,
  }
}

const DATA_TEMPLATE_PREFIX = /\{\{\s*data\./i
const dataTemplateStringsCache = new WeakMap<object, readonly string[]>()

function collectDataTemplateStringsUncached(value: unknown, out: string[]): void {
  if (typeof value === 'string') {
    if (DATA_TEMPLATE_PREFIX.test(value)) out.push(value)
    return
  }
  if (!value || typeof value !== 'object') return
  if (typeof (value as { toJSON?: unknown }).toJSON === 'function') {
    const serialized = JSON.stringify(value)
    if (serialized && DATA_TEMPLATE_PREFIX.test(serialized)) out.push(serialized)
    return
  }
  if (Array.isArray(value)) {
    for (let i = 0; i < value.length; i++) collectDataTemplateStringsUncached(value[i], out)
    return
  }
  const record = value as Record<string, unknown>
  for (const key of Object.keys(record)) {
    if (DATA_TEMPLATE_PREFIX.test(key)) out.push(key)
    collectDataTemplateStringsUncached(record[key], out)
  }
}

function collectDataTemplateStrings(value: unknown): readonly string[] {
  if (value !== null && typeof value === 'object') {
    const cached = dataTemplateStringsCache.get(value)
    if (cached) return cached
    const collected: string[] = []
    collectDataTemplateStringsUncached(value, collected)
    dataTemplateStringsCache.set(value, collected)
    return collected
  }
  const collected: string[] = []
  collectDataTemplateStringsUncached(value, collected)
  return collected
}

function parameterSourceMergeIsLossless(
  script: ScriptData,
  candidates: ReturnType<typeof collectParameterSourceMergeCandidates>,
): boolean {
  if (candidates.some(candidate => candidate.columnIndex === null)) return false
  const rowCounts = new Set(candidates.map(candidate => candidate.parsed.rows.length))
  if (rowCounts.size !== 1) return false
  const sourceStrategies = new Set(candidates.map(candidate => (candidate.source.strategy || 'sequential').trim().toLowerCase()))
  if (sourceStrategies.size !== 1) return false
  const candidatesBySource = new Map<number, typeof candidates>()
  candidates.forEach(candidate => {
    candidatesBySource.set(candidate.sourceIndex, [...(candidatesBySource.get(candidate.sourceIndex) || []), candidate])
  })
  // The original sources are removed after the merge. Every source column must
  // therefore have a parameter mapping; otherwise the operation would silently
  // discard data even when no current action happens to reference that column.
  for (const sourceCandidates of candidatesBySource.values()) {
    const usedColumns = new Set(sourceCandidates.map(candidate => candidate.columnIndex))
    if (usedColumns.size !== sourceCandidates[0].parsed.columns.length) return false
  }
  const sourceNames = Array.from(new Set(candidates.map(candidate => candidate.source.name).filter(Boolean)))
  if (sourceNames.length === 0) return true
  const patterns = sourceNames.map(name => new RegExp(`\\{\\{\\s*data\\.${name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\.`, 'i'))
  const hasMatch = (strings: readonly string[]) => strings.some(text => patterns.some(pattern => pattern.test(text)))
  if (script.config && hasMatch(collectDataTemplateStrings(script.config))) return false
  for (const list of [script.init, script.actions, script.teardown]) {
    if (!list) continue
    for (let i = 0; i < list.length; i++) {
      if (hasMatch(collectDataTemplateStrings(list[i]))) return false
    }
  }
  return true
}

export function buildMergedParameterSourceScript(script: ScriptData): ParameterSourceMergeResult | null {
  const candidates = collectParameterSourceMergeCandidates(script)
  const sourceIndexes = new Set(candidates.map(candidate => candidate.sourceIndex))
  if (sourceIndexes.size <= 1 || candidates.length === 0 || !parameterSourceMergeIsLossless(script, candidates)) return null

  const sources = script.data_sources || []
  const parameters = script.parameters || []
  const mergedSourceName = uniqueMergedParameterSourceName(sources)
  const targetSourceShell: DataSourceConfig = {
    ...EMPTY_DATA_SOURCE,
    name: mergedSourceName,
    type: 'csv',
    path: `${mergedSourceName}.csv`,
    strategy: candidates[0].source.strategy || 'sequential',
    delimiter: 'comma',
    first_row_header: true,
    columns: [],
  }
  const columns = candidates.map(candidate => candidate.targetColumn)
  const rowCount = candidates.reduce((max, candidate) => Math.max(max, candidate.parsed.rows.length), 0)
  const rows = Array.from({ length: rowCount }, (_, rowIdx) =>
    candidates.map(candidate => {
      if (candidate.columnIndex === null) return ''
      return candidate.parsed.rows[rowIdx]?.[candidate.columnIndex] || ''
    }),
  )
  const mergedSource: DataSourceConfig = {
    ...targetSourceShell,
    inline_data: stringifyInlineData(targetSourceShell, columns, rows),
  }
  const targetColumnByParameterIndex = new Map(candidates.map(candidate => [candidate.parameterIndex, candidate.targetColumn]))
  const nextParameters = parameters.map((parameter, index) => {
    const targetColumn = targetColumnByParameterIndex.get(index)
    if (!targetColumn) return parameter
    return {
      ...parameter,
      data_source: mergedSourceName,
      column: targetColumn,
    }
  })
  const nextSources = sources.filter((_, index) => !sourceIndexes.has(index))
  const mergedSourceIndex = nextSources.length
  nextSources.push(mergedSource)

  return {
    canMerge: true,
    mergedSourceIndex,
    mergedSourceName,
    parameterCount: candidates.length,
    rowCount,
    script: {
      ...script,
      data_sources: nextSources,
      parameters: nextParameters,
    },
    sourceCount: sourceIndexes.size,
  }
}

export interface BuiltinParameterRequestResult {
  /** The same array when an existing parameter is reused; a new array with the created parameter appended otherwise. */
  parameters: ParameterConfig[]
  index: number
  name: string
  reused: boolean
  existingType?: string
}

/** A built-in (generated) parameter request never changes a parameter that already has the requested name. */
export function resolveBuiltinParameterRequest(
  parameters: ParameterConfig[],
  requestedName: string,
  parameterType: string,
  typeConfig?: Partial<ParameterConfig>,
): BuiltinParameterRequestResult {
  const requested = sanitizeVarName(requestedName)
  const index = parameters.findIndex(parameter => sanitizeVarName(parameter.name || '') === requested)
  if (index >= 0) return { parameters, index, name: parameters[index].name || requested, reused: true, existingType: parameters[index].type || 'list' }
  const catalog = getCachedDslParameterCatalog() ?? FALLBACK_DSL_PARAMETER_CATALOG
  const created = pruneParameterForType(
    applyParameterTypeDefaults(
      { name: requested, type: parameterType, update: typeConfig?.update || EMPTY_PARAMETER.update, ...typeConfig },
      parameterType,
    ),
    catalog,
  )
  const allowedFormats = catalog.fields.find(field => field.name === 'format')?.type_options?.[parameterType]
  if (allowedFormats && created.format && !allowedFormats.includes(created.format)) {
    delete created.format
  }
  return { parameters: [...parameters, created], index: parameters.length, name: requested, reused: false }
}

export const DATA_ROW_STRATEGY_HELP: Record<string, string> = {
  sequential: 'All VUsers share one position and take rows in order for {{data.<name>.<column>}} references (one row loaded per iteration), wrapping around at the end.',
  random: 'Each iteration takes a row at random for {{data.<name>.<column>}} references and uses it across all steps in that iteration.',
  unique: 'Each VUser keeps one row for the whole run for {{data.<name>.<column>}} references. Rows repeat when VUsers outnumber rows.',
  pop: 'All VUsers consume each row once across the run for {{data.<name>.<column>}} references and stop when rows are exhausted.',
}

export const STRATEGY_OPTION_LABELS: Record<string, string> = {
  sequential: 'Sequential',
  random: 'Random',
  unique: 'Unique',
  pop: 'Take once',
}

/**
 * The dataset auto-parameterization writes its values into: auto_params, or
 * the first auto_params_<n> no link or non-CSV dataset holds, so it never
 * writes rows into a link to a data pool.
 */
export function autoParamsSourceName(sources: DataSourceConfig[] | undefined): string {
  const holds = (name: string) => (sources || []).find(source => (source.name || '').trim().toLowerCase() === name)
  const usable = (name: string) => {
    const existing = holds(name)
    if (!existing) return true
    const type = (existing.type || 'csv').trim().toLowerCase()
    return (type === 'csv' || type === 'dat') && !(existing.encoding || '').trim()
  }
  if (usable('auto_params')) return holds('auto_params')?.name || 'auto_params'
  let suffix = 2
  while (!usable(`auto_params_${suffix}`)) suffix += 1
  return holds(`auto_params_${suffix}`)?.name || `auto_params_${suffix}`
}
