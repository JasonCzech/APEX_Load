import type { ScriptDefinition, ScriptDataSource, ScriptParameterDefinition } from '../types/scripts'
import { datasetHasForEachConsumer } from './datasetPoolMoveModel'
import {
  dataSourceColumns,
  effectiveColumnRowCount,
  effectiveColumnRowCounts,
  hasHeaderRow,
  isDelimitedDataSource,
  lookupExplicitColumnRowCount,
  parseInlineRecords,
  resolveInlineDataDelimiter,
  trimGoSpace,
  withInlineDataRows,
} from './inlineDataCodec'
import { tableStepNameProblem } from './linkedDatasetModel'
import {
  EMPTY_DATA_SOURCE,
  EMPTY_PARAMETER,
  parseInlineData,
  sanitizeVarName,
  stringifyInlineData,
} from './scriptEditorUtils'
import { applyParameterTypeDefaults } from './scriptParameterFormat'
import { getCachedDslParameterCatalog, parameterReadsDataset, pruneParameterForType } from './dslParameterCatalog'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'
import { findDataSourceIndexByName, normalizeParameterDataLookup } from './scriptEditorImportModel'
import { areDataSourcesSameSharedTable, wouldCreateSameLineCycle } from './parameterTableSwitchModel'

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
  dataSources?: readonly DataSourceConfig[],
): ParameterSameLineOption[] {
  if (idx === null) return []
  const catalog = getCachedDslParameterCatalog() ?? FALLBACK_DSL_PARAMETER_CATALOG
  const current = parameters[idx]
  const sourceName = normalizeParameterDataLookup(current?.data_source)
  if (!current || !sourceName || !parameterReadsDataset(current, catalog)) return []
  const currentSourceList = dataSources ? [...dataSources] : undefined
  const currentSourceIdx = currentSourceList ? findDataSourceIndexByName(currentSourceList, current.data_source) : null
  const currentSource = currentSourceIdx !== null ? currentSourceList?.[currentSourceIdx] : null
  return parameters
    .map((parameter, index) => ({ parameter, index }))
    .filter(({ parameter, index }) => {
      if (index === idx || !parameter.name?.trim() || !parameterReadsDataset(parameter, catalog)) {
        return false
      }
      if (wouldCreateSameLineCycle(parameters, current.name || '', parameter.name)) {
        return false
      }
      const candidateSourceName = normalizeParameterDataLookup(parameter.data_source)
      if (!candidateSourceName) return false
      if (candidateSourceName === sourceName) return true
      if (!currentSource || !currentSourceList) return false
      const candidateSourceIdx = findDataSourceIndexByName(currentSourceList, parameter.data_source)
      const candidateSource = candidateSourceIdx !== null ? currentSourceList[candidateSourceIdx] : null
      return Boolean(candidateSource && areDataSourcesSameSharedTable(currentSource, candidateSource))
    })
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
  if (!currentValue || sameLineOptions.some(option => option.value.toLowerCase() === currentValue.toLowerCase())) {
    return sameLineOptions
  }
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

export function getExactParameterDataColumnIndexes(
  parameter: ParameterConfig,
  columns: readonly string[],
): number[] {
  const trimmed = trimGoSpace(parameter.column || '')
  if (!trimmed) return []
  const exactIndex = columns.findIndex(column => trimGoSpace(column) === trimmed)
  return exactIndex >= 0 ? [exactIndex] : []
}

export function getParameterDataColumnIndexes(parameter: ParameterConfig, columns: string[]): number[] {
  const exactIndexes = getExactParameterDataColumnIndexes(parameter, columns)
  if (exactIndexes.length > 0) return exactIndexes

  const configuredColumn = normalizeParameterDataLookup(parameter.column)
  if (!configuredColumn) return []

  const foldedIndex = columns.findIndex(column => normalizeParameterDataLookup(column) === configuredColumn)
  return foldedIndex >= 0 ? [foldedIndex] : []
}

export function stringifyFocusedParameterData(source: DataSourceConfig, parsed: { columns: string[]; rows: string[][] }, columnIndexes: number[]): string {
  const columns = columnIndexes.map(colIdx => parsed.columns[colIdx] || `col_${colIdx + 1}`)
  const rowLimit = columnIndexes.length > 0
    ? columnIndexes.reduce((max, colIdx) => Math.max(max, effectiveColumnRowCount(source, parsed, colIdx)), 0)
    : parsed.rows.length
  const rows = parsed.rows.slice(0, rowLimit).map(row => columnIndexes.map(colIdx => row[colIdx] || ''))
  return stringifyInlineData(source, columns, rows)
}

export function focusedRawWidthWarning(
  source: DataSourceConfig,
  columnCount: number,
  rawValue: string,
  parsedColumns?: readonly string[],
  columnIndexes?: readonly number[],
): string {
  if (columnCount <= 0 || !rawValue) return ''
  const records = parseInlineRecords(rawValue, resolveInlineDataDelimiter(source))
  if (records.length === 0) return ''
  for (let i = 0; i < records.length; i += 1) {
    if (records[i].length > columnCount) {
      return `Focused raw view edits ${columnCount} column${columnCount === 1 ? '' : 's'}, but line ${i + 1} has ${records[i].length} values. Quote values containing the delimiter or edit all columns in Datasets.`
    }
  }
  if (hasHeaderRow(source) && records.length > 0 && parsedColumns && columnIndexes?.length) {
    const editedIndexSet = new Set(columnIndexes)
    const seen = new Set<string>()
    parsedColumns.forEach((col, idx) => {
      if (editedIndexSet.has(idx)) return
      const normalized = normalizeParameterDataLookup(col)
      if (normalized) seen.add(normalized)
    })
    for (let position = 0; position < columnIndexes.length; position += 1) {
      const nextHeader = trimGoSpace(records[0]?.[position] ?? '')
      if (!nextHeader) {
        return 'Focused raw header cannot be blank.'
      }
      const normalized = normalizeParameterDataLookup(nextHeader)
      if (seen.has(normalized)) {
        return `Focused raw header "${nextHeader}" duplicates an existing column in this dataset.`
      }
      seen.add(normalized)
    }
  }
  return ''
}

export function applyFocusedParameterDataEdit(
  source: DataSourceConfig,
  parsed: { columns: string[]; rows: string[][] },
  columnIndexes: number[],
  rawValue: string,
): DataSourceConfig {
  const resolvedDelimiter = resolveInlineDataDelimiter(source)
  const pinnedDelimiter = resolvedDelimiter === '\t' ? 'tab' : resolvedDelimiter === ',' ? 'comma' : resolvedDelimiter
  const viewSource: DataSourceConfig = {
    ...source,
    delimiter: pinnedDelimiter,
    columns: !hasHeaderRow(source) ? columnIndexes.map(colIdx => parsed.columns[colIdx] || `col_${colIdx + 1}`) : [],
    column_row_counts: undefined,
    inline_data: rawValue,
  }
  const rawRecords = parseInlineRecords(rawValue, resolvedDelimiter)
  const focused = rawRecords.length === 0
    ? { columns: columnIndexes.map(colIdx => parsed.columns[colIdx] || `col_${colIdx + 1}`), rows: [] as string[][] }
    : parseInlineData(viewSource)
  const nextColumns = [...parsed.columns]
  if (hasHeaderRow(source) && rawRecords.length > 0) {
    columnIndexes.forEach((colIdx, position) => {
      nextColumns[colIdx] = trimGoSpace(rawRecords[0]?.[position] ?? '')
    })
  }

  const nextCounts = effectiveColumnRowCounts(source, parsed)
  const positionByColumnIndex = new Map<number, number>()
  columnIndexes.forEach((colIdx, position) => {
    positionByColumnIndex.set(colIdx, position)
    if (colIdx >= 0 && colIdx < nextCounts.length) {
      nextCounts[colIdx] = focused.rows.length
    }
  })

  const rowCount = nextCounts.reduce((max, count) => Math.max(max, count), 0)
  const nextRows = Array.from({ length: rowCount }, (_, rowIdx) =>
    nextColumns.map((_, colIdx) => {
      const position = positionByColumnIndex.get(colIdx)
      if (position !== undefined) {
        return rowIdx < focused.rows.length ? (focused.rows[rowIdx]?.[position] || '') : ''
      }
      return rowIdx < (nextCounts[colIdx] ?? 0) ? (parsed.rows[rowIdx]?.[colIdx] || '') : ''
    }),
  )

  return {
    ...withInlineDataRows(source, nextColumns, nextRows, nextCounts),
    columns: !hasHeaderRow(source) ? nextColumns : [],
  }
}

export function mergeFocusedParameterData(
  source: DataSourceConfig,
  parsed: { columns: string[]; rows: string[][] },
  columnIndexes: number[],
  rawValue: string,
): string {
  return applyFocusedParameterDataEdit(source, parsed, columnIndexes, rawValue).inline_data || ''
}

interface ParameterSourceMergeCandidate {
  columnIndex: number | null
  parameter: ParameterConfig
  parameterIndex: number
  parsed: { columns: string[]; rows: string[][] }
  rowCount: number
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
  columnRowCounts?: Record<string, number>
  mergedSourceIndex: number
  mergedSourceName: string
  rowCount: number
  script: ScriptData
}

function isParameterSourceMergeEligible(source?: DataSourceConfig | null): source is DataSourceConfig {
  if (!source || !isDelimitedDataSource(source)) return false
  if ((source.encoding || '').trim()) return false
  return Boolean((source.inline_data || '').trim())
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

  const catalog = getCachedDslParameterCatalog() ?? FALLBACK_DSL_PARAMETER_CATALOG
  const usedColumns = new Set<string>()
  return (script.parameters || []).flatMap((parameter, parameterIndex) => {
    if (!parameterReadsDataset(parameter, catalog)) return []
    const sourceMatch = sourceByName.get(normalizeParameterDataLookup(parameter.data_source))
    if (!sourceMatch || !isParameterSourceMergeEligible(sourceMatch.source)) return []

    const parsed = parseInlineData(sourceMatch.source)
    const columnIndexes = getExactParameterDataColumnIndexes(parameter, parsed.columns)
    const columnIndex = columnIndexes[0] ?? null
    const rowCount = columnIndex !== null ? effectiveColumnRowCount(sourceMatch.source, parsed, columnIndex) : 0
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
      rowCount,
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

const DATA_TEMPLATE_PREFIX = /\{\{[\s\u0085]*(?:data|var)\./i
const CEL_TOKEN = /\/\/[^\r\n]*|[bB]?(?:"(?:\\.|[^"\\\r\n])*"|'(?:\\.|[^'\\\r\n])*')|[A-Za-z_]\w*|\S/g
const utf8Decoder = new TextDecoder()
const dataTemplateStringsCache = new WeakMap<object, readonly string[]>()

function celExprReferencesSource(
  expr: string,
  matchesKey: (key: string) => boolean,
): boolean {
  if (!expr || !/\b(?:data|vars?)\b/.test(expr)) return false
  if (expr.includes('"""') || expr.includes("'''") || /\b(?:[rR][bB]?|[bB][rR])['"]/.test(expr)) return true
  const tokens: string[] = []
  for (const [tok] of expr.matchAll(CEL_TOKEN)) {
    if (tok === '"' || tok === '\'') return true
    if (!tok.startsWith('//')) tokens.push(tok)
  }
  for (let i = 0; i < tokens.length; i++) {
    const tok = tokens[i]
    if (tokens[i - 1] === '.' || (tok !== 'data' && tok !== 'var' && tok !== 'vars')) continue
    if (tokens[i + 1] === '.') {
      const member = tokens[i + 2] || ''
      if (tokens[i + 3] === '(' || !/^[A-Za-z_]\w*$/.test(member) || matchesKey(member.toLowerCase())) return true
    } else if (tokens[i + 1] === '[') {
      const keyTok = tokens[i + 2] || ''
      if (tokens[i + 3] !== ']' || !/^("(?:[^"\\])*"|'(?:[^'\\])*')$/.test(keyTok) || matchesKey(keyTok.slice(1, -1).toLowerCase())) {
        return true
      }
    } else {
      return true
    }
  }
  return false
}

function actionConditionExprReferencesSource(
  actions: ScriptData['actions'] | undefined,
  matchesKey: (key: string) => boolean,
): boolean {
  return Boolean(actions?.some(action => {
    const c = action.control as Record<string, unknown> | undefined
    if (!c) return false
    const hasExpr = (v: unknown) => typeof (v as { expr?: unknown } | undefined)?.expr === 'string' && celExprReferencesSource((v as { expr: string }).expr, matchesKey)
    const cases = (c.cases as Array<{ condition?: unknown; steps?: ScriptData['actions'] }> | undefined) || []
    const branches = (c.branches as Array<{ steps?: ScriptData['actions'] }> | undefined) || []
    return hasExpr(c.condition)
      || hasExpr((c.for_each as { condition?: unknown } | undefined)?.condition)
      || cases.some(item => hasExpr(item?.condition) || actionConditionExprReferencesSource(item?.steps, matchesKey))
      || branches.some(branch => actionConditionExprReferencesSource(branch?.steps, matchesKey))
      || [c.steps, c.else, c.else_steps, c.default].some(list => actionConditionExprReferencesSource(list as ScriptData['actions'] | undefined, matchesKey))
  }))
}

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
  if (typeof record.body === 'string' && typeof record.body_encoding === 'string' && trimGoSpace(record.body_encoding).toLowerCase() === 'base64') {
    try {
      const compact = record.body.replace(/\s+/g, '').replace(/-/g, '+').replace(/_/g, '/')
      if (compact) {
        const binary = atob(compact.padEnd(Math.ceil(compact.length / 4) * 4, '='))
        const decoded = utf8Decoder.decode(Uint8Array.from(binary, ch => ch.charCodeAt(0)))
        if (DATA_TEMPLATE_PREFIX.test(decoded)) out.push(decoded)
      }
    } catch {
      // Malformed base64 is not template-expanded by the engine.
    }
  }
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
  if (!candidates.some(candidate => candidate.rowCount > 0)) return false
  const sourceStrategies = new Set(candidates.map(candidate => (candidate.source.strategy || 'sequential').trim().toLowerCase()))
  if (sourceStrategies.size !== 1) return false
  // The original sources are removed after the merge. Every source column must
  // therefore have a parameter mapping; otherwise the operation would silently
  // discard data even when no current action happens to reference that column.
  for (const candidate of candidates) {
    const mapped = candidates.filter(other => other.sourceIndex === candidate.sourceIndex)
    if (new Set(mapped.map(item => item.columnIndex)).size !== candidate.parsed.columns.length) return false
  }
  const sourceNames = Array.from(new Set(candidates.map(candidate => trimGoSpace(candidate.source.name)).filter(Boolean)))
  if (sourceNames.length === 0) return true
  if (sourceNames.some(name => datasetHasForEachConsumer(script, name) || Boolean(tableStepNameProblem(script, name)))) return false
  const sourceKeySet = new Set(sourceNames.flatMap(name => {
    const lower = name.toLowerCase()
    const prefix = lower.split('.')[0]
    return [lower, prefix, trimGoSpace(prefix)].filter(Boolean)
  }))
  const sourceDotPrefixes = sourceNames.map(name => `${name.toLowerCase()}.`)
  const matchesKey = (key: string) => sourceKeySet.has(key) || sourceDotPrefixes.some(prefix => key.startsWith(prefix))
  if ([script.init, script.actions, script.teardown].some(list => actionConditionExprReferencesSource(list, matchesKey))) {
    return false
  }
  const pattern = new RegExp(`\\{\\{[\\s\\u0085]*(?:data|var)\\.[\\s\\u0085]*(?:${sourceNames.map(name => name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|')})\\.`, 'i')
  const hasMatch = (strings: readonly string[]) => strings.some(text => pattern.test(text))
  if (script.config && hasMatch(collectDataTemplateStrings(script.config))) return false
  for (const list of [script.init, script.actions, script.teardown, script.parameters]) {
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
    path: '',
    strategy: (candidates[0].source.strategy || 'sequential').trim().toLowerCase(),
    delimiter: 'comma',
    first_row_header: true,
    columns: [],
  }
  const columns = candidates.map(candidate => candidate.targetColumn)
  const countsByIndex = candidates.map(candidate => candidate.rowCount)
  const rowCount = countsByIndex.reduce((max, count) => Math.max(max, count), 0)
  const rows = Array.from({ length: rowCount }, (_, rowIdx) =>
    candidates.map(candidate => {
      if (candidate.columnIndex === null || rowIdx >= candidate.rowCount) return ''
      return candidate.parsed.rows[rowIdx]?.[candidate.columnIndex] || ''
    }),
  )
  const mergedSource = withInlineDataRows(targetSourceShell, columns, rows, countsByIndex)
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
    columnRowCounts: mergedSource.column_row_counts,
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

export function parseFirstDataSourceValue(script: ScriptDefinition, parameter: ScriptParameterDefinition): string | undefined {
  const sourceIdx = findDataSourceIndexByName(script.data_sources, parameter.data_source)
  const source = sourceIdx !== null ? script.data_sources?.[sourceIdx] : undefined
  if (!source || !source.inline_data || !isDelimitedDataSource(source) || source.encoding === 'base64' || source.inline_data.length > 1024 * 1024) return undefined
  const columns = dataSourceColumns(source)
  const colIndexes = getExactParameterDataColumnIndexes(parameter, columns)
  if (colIndexes.length === 0) return undefined
  const colIndex = colIndexes[0]
  const explicitLimit = lookupExplicitColumnRowCount(source.column_row_counts, columns[colIndex] ?? '')
  const exhaustion = (parameter.on_exhaustion || 'wrap').trim().toLowerCase()
  const onEmpty = exhaustion === 'empty' ? '' : undefined
  if (explicitLimit !== undefined && explicitLimit <= 0) return onEmpty
  const startIdx = Math.max(0, (parameter.start_row ?? 1) - 1)
  const headerOffset = hasHeaderRow(source) ? 1 : 0
  const cap = explicitLimit ?? Infinity
  const rows = parseInlineRecords(source.inline_data, resolveInlineDataDelimiter(source), Math.max(4, headerOffset + Math.min(cap, startIdx + 1) + 1))
  if (!rows.length) return undefined
  const dataRows = rows.slice(headerOffset)
  const activeCount = Math.min(cap, dataRows.length)
  if (activeCount <= 0) return onEmpty
  let targetIdx = startIdx
  if (targetIdx >= activeCount) {
    if (exhaustion === 'wrap') targetIdx %= activeCount
    else if (exhaustion === 'last') targetIdx = activeCount - 1
    else if (exhaustion === 'empty') return ''
    else return undefined
  }
  const raw = dataRows[targetIdx]?.[colIndex] ?? ''
  return /\[REDACTED\]|\[MASKED\]|<redacted>/i.test(raw) ? '[REDACTED]' : raw.trim()
}

export function findParameterByName(parameters: readonly ParameterConfig[], name: string): ParameterConfig | undefined {
  const wanted = name.trim()
  if (!wanted) return undefined
  return parameters.find(candidate => candidate.name === wanted)
    || parameters.find(candidate => candidate.name?.trim().toLowerCase() === wanted.toLowerCase())
}

/**
 * The update cadence the run applies. A same-row parameter follows its root
 * master's cadence (matching `pkg/engine/parameters.go`
 * `effectiveParameterUpdateInSet`) instead of its own update field, which may
 * be omitted or stale.
 */
export function effectiveParameterUpdate(parameter: ParameterConfig, parameters: readonly ParameterConfig[]): string {
  const own = parameter.update || 'each_iteration'
  if (!parameter.same_line_as?.trim()) return own
  const seen = new Set<string>()
  if (parameter.name?.trim()) seen.add(parameter.name.trim().toLowerCase())
  let current: ParameterConfig = parameter
  while (current.same_line_as?.trim()) {
    const master = findParameterByName(parameters, current.same_line_as)
    const masterKey = master?.name?.trim().toLowerCase()
    if (!master || !masterKey || seen.has(masterKey)) return own
    seen.add(masterKey)
    current = master
  }
  return current.update || 'each_iteration'
}
