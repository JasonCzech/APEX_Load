import type { ScriptDefinition, ScriptDataSource } from '../types/scripts'
import { parameterReadsDataset } from './dslParameterCatalog'
import { effectiveColumnRowCounts, hasHeaderRow, normalizeColumnRowCounts } from './inlineDataCodec'
import { parseInlineData, stringifyInlineData } from './scriptEditorUtils'

const canonical = (value: string) => value.trim().toLowerCase()
const tokenPattern = /\{\{\s*(param|data|var)\.([^{}]+?)\s*\}\}/g

export interface ParameterUsage { path: string; token: string }

interface CachedParamToken {
  relPath: string
  canonicalName: string
  token: string
}

const EXECUTABLE_SCRIPT_SECTIONS = ['config', 'init', 'actions', 'teardown'] as const
const paramTokensByObject = new WeakMap<object, readonly CachedParamToken[]>()

function collectParamTokensInto(value: unknown, relPath: string, out: CachedParamToken[]): void {
  if (typeof value === 'string') {
    for (const match of value.matchAll(tokenPattern)) {
      if (match[1] === 'param') out.push({ relPath, canonicalName: canonical(match[2]), token: match[0] })
    }
    return
  }
  if (Array.isArray(value)) {
    for (let i = 0; i < value.length; i++) collectParamTokensInto(value[i], `${relPath}[${i}]`, out)
    return
  }
  if (value && typeof value === 'object') {
    const record = value as Record<string, unknown>
    for (const key of Object.keys(record)) {
      collectParamTokensInto(record[key], relPath ? `${relPath}.${key}` : key, out)
    }
  }
}

function cachedObjectParamTokens(value: object): readonly CachedParamToken[] {
  const cached = paramTokensByObject.get(value)
  if (cached) return cached
  const collected: CachedParamToken[] = []
  collectParamTokensInto(value, '', collected)
  paramTokensByObject.set(value, collected)
  return collected
}

function forEachExecutableParamToken(
  script: ScriptDefinition,
  onToken: (canonicalName: string, path: string, token: string) => void,
): void {
  for (const key of EXECUTABLE_SCRIPT_SECTIONS) {
    if (!(key in script)) continue
    const section: unknown = script[key]
    if (Array.isArray(section)) {
      for (let i = 0; i < section.length; i++) {
        const item: unknown = section[i]
        const prefix = `${key}[${i}]`
        if (item && typeof item === 'object') {
          for (const entry of cachedObjectParamTokens(item)) {
            onToken(entry.canonicalName, entry.relPath ? `${prefix}.${entry.relPath}` : prefix, entry.token)
          }
        } else if (typeof item === 'string') {
          for (const match of item.matchAll(tokenPattern)) {
            if (match[1] === 'param') onToken(canonical(match[2]), prefix, match[0])
          }
        }
      }
      continue
    }
    if (section && typeof section === 'object') {
      for (const entry of cachedObjectParamTokens(section)) {
        onToken(entry.canonicalName, entry.relPath ? `${key}.${entry.relPath}` : key, entry.token)
      }
      continue
    }
    if (typeof section === 'string') {
      for (const match of section.matchAll(tokenPattern)) {
        if (match[1] === 'param') onToken(canonical(match[2]), key, match[0])
      }
    }
  }
}

function visitExecutable(script: ScriptDefinition, visit: (value: string, path: string) => void): void {
  const walk = (value: unknown, path: string): void => {
    if (typeof value === 'string') { visit(value, path); return }
    if (Array.isArray(value)) {
      for (let i = 0; i < value.length; i++) walk(value[i], `${path}[${i}]`)
      return
    }
    if (value && typeof value === 'object') {
      const record = value as Record<string, unknown>
      for (const key of Object.keys(record)) walk(record[key], `${path}.${key}`)
    }
  }
  for (const key of EXECUTABLE_SCRIPT_SECTIONS) {
    if (key in script) walk(script[key as keyof ScriptDefinition], key)
  }
}

/** Visit executable values only. Imported evidence and dataset contents are immutable evidence here. */
function mapExecutable(script: ScriptDefinition, map: (value: string, path: string) => string): ScriptDefinition {
  const walk = (value: unknown, path: string): unknown => {
    if (typeof value === 'string') return map(value, path)
    if (Array.isArray(value)) return value.map((item, index) => walk(item, `${path}[${index}]`))
    if (value && typeof value === 'object') return Object.fromEntries(Object.entries(value).map(([key, item]) => [key, walk(item, `${path}.${key}`)]))
    return value
  }
  return { ...script, ...Object.fromEntries(EXECUTABLE_SCRIPT_SECTIONS.filter(key => key in script).map(key => [key, walk(script[key as keyof ScriptDefinition], key)])) }
}

export function parameterUsages(script: ScriptDefinition, name: string): ParameterUsage[] {
  const target = canonical(name)
  const usages: ParameterUsage[] = []
  forEachExecutableParamToken(script, (canonicalName, path, token) => {
    if (canonicalName === target) usages.push({ path, token })
  })
  script.parameters?.forEach((parameter, index) => {
    if (canonical(parameter.same_line_as || '') === target) usages.push({ path: `parameters[${index}].same_line_as`, token: name })
  })
  return usages
}

/** Indexes executable and same-line parameter usages for all canonical parameter names in a single pass. */
export function allParameterUsagesByCanonicalName(script: ScriptDefinition): Map<string, ParameterUsage[]> {
  const byName = new Map<string, ParameterUsage[]>()
  const addUsage = (targetName: string, usage: ParameterUsage) => {
    let list = byName.get(targetName)
    if (!list) {
      list = []
      byName.set(targetName, list)
    }
    list.push(usage)
  }
  forEachExecutableParamToken(script, (canonicalName, path, token) => {
    addUsage(canonicalName, { path, token })
  })
  script.parameters?.forEach((parameter, index) => {
    const refName = canonical(parameter.same_line_as || '')
    if (refName) addUsage(refName, { path: `parameters[${index}].same_line_as`, token: parameter.same_line_as || '' })
  })
  return byName
}

export function renameScriptParameter(script: ScriptDefinition, index: number, name: string): ScriptDefinition {
  const current = script.parameters?.[index]
  if (!current) throw new Error('Parameter no longer exists.')
  const nextName = name.trim()
  if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(nextName)) throw new Error('Use a letter or underscore followed by letters, numbers, or underscores.')
  if (script.parameters?.some((parameter, other) => other !== index && canonical(parameter.name) === canonical(nextName))) throw new Error('A parameter with that name already exists.')
  let ambiguous = false
  visitExecutable(script, value => {
    if (ambiguous) return
    for (const match of value.matchAll(tokenPattern)) if (match[1] === 'var' && canonical(match[2]) === canonical(current.name)) ambiguous = true
  })
  if (ambiguous) throw new Error('This name is also used by a var token. In Source, change parameter references to explicit param tokens before renaming; extracted variables may use the same name.')
  const next = mapExecutable(script, value => value.replace(tokenPattern, (token, namespace: string, expression: string) => namespace === 'param' && canonical(expression) === canonical(current.name) ? `{{param.${nextName}}}` : token))
  next.parameters = script.parameters?.map((parameter, other) => ({ ...parameter, ...(other === index ? { name: nextName } : {}), ...(canonical(parameter.same_line_as || '') === canonical(current.name) ? { same_line_as: nextName } : {}) }))
  return next
}

export function datasetColumnDependencies(script: ScriptDefinition, source: ScriptDataSource, column: string): string[] {
  const dependencies = (script.parameters || []).filter(parameter => parameterReadsDataset(parameter) && canonical(parameter.data_source || '') === canonical(source.name) && (canonical(parameter.column || '') === canonical(column) || (!parameter.column && parseInlineData(source).columns.length === 1))).map(parameter => `Parameter ${parameter.name}`)
  visitExecutable(script, (value, path) => {
    for (const match of value.matchAll(tokenPattern)) {
      if (['data', 'var'].includes(match[1]) && match[2].trim() === `${source.name}.${column}`) dependencies.push(path)
    }
  })
  return [...new Set(dependencies)]
}

export function renameDatasetColumn(script: ScriptDefinition, sourceIndex: number, columnIndex: number, name: string): ScriptDefinition {
  const source = script.data_sources?.[sourceIndex]
  if (!source) throw new Error('Dataset no longer exists.')
  const parsed = parseInlineData(source)
  const { columns, rows } = parsed
  if (columnIndex < 0 || columnIndex >= columns.length) throw new Error('Column no longer exists.')
  const oldName = columns[columnIndex]
  const nextName = name.trim()
  if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(nextName)) throw new Error('Column names must start with a letter or underscore and contain only letters, numbers, or underscores.')
  if (columns.some((column, index) => index !== columnIndex && canonical(column) === canonical(nextName))) throw new Error('A column with that name already exists.')
  const countsByIndex = source.column_row_counts ? effectiveColumnRowCounts(source, parsed) : undefined
  columns[columnIndex] = nextName
  const nextColumnRowCounts = countsByIndex
    ? normalizeColumnRowCounts(columns, rows.length, countsByIndex)
    : undefined
  const next = oldName
    ? mapExecutable(script, value => value.replace(tokenPattern, (token, namespace: string, expression: string) => ['data', 'var'].includes(namespace) && expression.trim() === `${source.name}.${oldName}` ? `{{${namespace}.${source.name}.${nextName}}}` : token))
    : { ...script }
  next.data_sources = script.data_sources?.map((item, index) => {
    if (index !== sourceIndex) return item
    const updated: ScriptDataSource = {
      ...source,
      columns: !hasHeaderRow(source) ? columns : [],
      inline_data: stringifyInlineData(source, columns, rows),
      column_row_counts: nextColumnRowCounts,
    }
    if (!nextColumnRowCounts) delete updated.column_row_counts
    return updated
  })
  next.parameters = oldName
    ? script.parameters?.map(parameter => parameterReadsDataset(parameter) && canonical(parameter.data_source || '') === canonical(source.name) && canonical(parameter.column || '') === canonical(oldName) ? { ...parameter, column: nextName } : parameter)
    : script.parameters
  return next
}

export function validateDatasetReplacement(script: ScriptDefinition, sourceIndex: number, replacement: ScriptDataSource): void {
  const source = script.data_sources?.[sourceIndex]
  if (!source) throw new Error('Dataset no longer exists.')
  if (source.name !== replacement.name && ((script.parameters || []).some(parameter => parameterReadsDataset(parameter) && parameter.data_source === source.name) || parseInlineData(source).columns.some(column => datasetColumnDependencies(script, source, column).length))) throw new Error('Remap dataset references before changing its name. No data was changed.')
  const before = parseInlineData(source).columns
  const after = parseInlineData(replacement).columns
  const removed = before.filter(column => !after.some(next => next === column))
  const affected = removed.flatMap(column => datasetColumnDependencies(script, source, column))
  if (affected.length) throw new Error(`Remap these references before removing or replacing columns: ${[...new Set(affected)].join(', ')}. No data was changed.`)
}

export interface ParameterRemovalImpact { stepPaths: string[]; sameRowParameters: string[] }

/** What stops resolving when a parameter is deleted: step fields that reference it and parameters that take its row. */
export function parameterRemovalImpact(script: ScriptDefinition, name: string): ParameterRemovalImpact {
  const stepPaths: string[] = []
  const sameRowParameters: string[] = []
  for (const usage of parameterUsages(script, name)) {
    const match = /^parameters\[(\d+)\]\.same_line_as$/.exec(usage.path)
    if (match) sameRowParameters.push(script.parameters?.[Number(match[1])]?.name || usage.path)
    else stepPaths.push(usage.path)
  }
  visitExecutable(script, (value, path) => {
    for (const match of value.matchAll(tokenPattern)) {
      if (match[1] === 'var' && canonical(match[2]) === canonical(name)) stepPaths.push(path)
    }
  })
  return { stepPaths: [...new Set(stepPaths)], sameRowParameters }
}

export interface DatasetRemovalImpact { parameters: string[]; stepPaths: string[] }

/** What stops resolving when a dataset is deleted: parameters mapped to it, {{data.name.*}} / {{var.name.*}} tokens and for_each loops over it. */
export function datasetRemovalImpact(script: ScriptDefinition, name: string): DatasetRemovalImpact {
  const target = canonical(name)
  const parameters = (script.parameters || []).filter(parameter => parameterReadsDataset(parameter) && canonical(parameter.data_source || '') === target).map(parameter => parameter.name)
  const stepPaths: string[] = []
  visitExecutable(script, (value, path) => {
    if (path.endsWith('.for_each.source') && canonical(value) === target) stepPaths.push(path)
    for (const match of value.matchAll(tokenPattern)) {
      if (['data', 'var'].includes(match[1]) && canonical(match[2].split('.')[0]) === target && match[2].includes('.')) stepPaths.push(path)
    }
  })
  const scanParameterValue = (value: unknown, path: string) => {
    if (typeof value === 'string') {
      for (const match of value.matchAll(tokenPattern)) {
        if (['data', 'var'].includes(match[1]) && canonical(match[2].split('.')[0]) === target && match[2].includes('.')) stepPaths.push(path)
      }
      return
    }
    if (Array.isArray(value)) {
      value.forEach((item, i) => scanParameterValue(item, `${path}[${i}]`))
      return
    }
    if (value && typeof value === 'object') {
      const record = value as Record<string, unknown>
      for (const key of Object.keys(record)) scanParameterValue(record[key], `${path}.${key}`)
    }
  }
  script.parameters?.forEach((parameter, index) => scanParameterValue(parameter, `parameters[${index}]`))
  return { parameters, stepPaths: [...new Set(stepPaths)] }
}

export function removeScriptParameter(script: ScriptDefinition, name: string, index?: number): ScriptDefinition {
  const parameters = script.parameters || []
  const targetIndex = index !== undefined && index >= 0 && index < parameters.length && canonical(parameters[index].name) === canonical(name)
    ? index
    : parameters.findIndex(parameter => parameter.name === name)
  if (targetIndex < 0) throw new Error('Parameter no longer exists.')
  return { ...script, parameters: parameters.filter((_, other) => other !== targetIndex) }
}

export function removeScriptDataSource(script: ScriptDefinition, name: string): ScriptDefinition {
  const sources = script.data_sources || []
  const index = sources.findIndex(source => source.name === name)
  if (index < 0) throw new Error('Dataset no longer exists.')
  return { ...script, data_sources: sources.filter((_, other) => other !== index) }
}
