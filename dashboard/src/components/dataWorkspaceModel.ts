import { isLiveTableDataset, liveTableDatasetSubtitle } from './liveTableDatasetLabels'
import type { ScriptDefinition } from '../types/scripts'
import { parameterReadsDataset } from './dslParameterCatalog'
import { isDelimitedDataSource, summarizeColumnRowRange } from './inlineDataCodec'
import { isLinkedDataset, linkedDatasetSubtitle } from './linkedDatasetModel'
import { allParameterUsagesByCanonicalName } from './parameterIntegrity'
import { referenceColumns, type LinkedColumns } from './referenceScopeModel'
import { usesTableSteps, type DataAliasUsage } from './scriptDataUsageModel'
import { findDataSourceIndexByName, normalizeParameterDataLookup } from './scriptEditorImportModel'
import { summarizeInlineData } from './scriptEditorUtils'
import { groupThousands } from '../utils/numberFormat'

export type DataWorkspaceSection = 'parameters' | 'datasets' | 'shared'

export interface DataWorkspaceNavItem {
  section: DataWorkspaceSection
  key: string
  index?: number
  alias?: string
  label: string
  subtitle: string
  typeChip?: string
  badge?: string
  badges?: string[]
  badgeTone?: 'warning' | 'info'
  searchText: string
}

export interface DataWorkspaceNav {
  parameters: DataWorkspaceNavItem[]
  datasets: DataWorkspaceNavItem[]
  shared: DataWorkspaceNavItem[]
  counts: Record<DataWorkspaceSection, number>
}

export interface DataWorkspaceSelection {
  section: DataWorkspaceSection
  parameterIndex: number | null
  datasetIndex: number | null
  sharedAlias: string | null
}

export interface ForEachSourceOption {
  name: string
  group: 'dataset' | 'shared'
  label: string
  columns?: string[]
}

/** Names the script uses but does not hold; a name its own live table declaration supplies is a dataset. */
export function sharedDataUsage(usage: DataAliasUsage[]): DataAliasUsage[] {
  return usage.filter(item => !item.suppliedByLiveTable && (!item.suppliedByScript || usesTableSteps(item)))
}

export interface BuildDataWorkspaceNavOptions {
  script: ScriptDefinition
  sharedUsage: DataAliasUsage[]
  unreviewedRawDatasets?: ReadonlySet<number>
  unboundAliases?: ReadonlySet<string>
  mismatchAliases?: ReadonlySet<string>
}

function datasetSubtitle(script: ScriptDefinition, index: number): string {
  const source = script.data_sources?.[index]
  if (!source) return ''
  const mappedCount = (script.parameters || []).filter(
    parameter => parameterReadsDataset(parameter) && normalizeParameterDataLookup(parameter.data_source) === normalizeParameterDataLookup(source.name),
  ).length
  const mappedSuffix = mappedCount > 0 ? ` · ${mappedCount} parameter${mappedCount === 1 ? '' : 's'}` : ''
  if (isLinkedDataset(source)) return linkedDatasetSubtitle(source, mappedCount)
  if (isLiveTableDataset(source)) return `${liveTableDatasetSubtitle(source)}${mappedSuffix}`
  const sourceType = (source.type || 'csv').trim().toLowerCase()
  if (sourceType === 'file') {
    const assetName = source.file_name?.trim() || source.path?.trim() || 'File asset'
    return `${assetName}${mappedSuffix}`
  }
  if (!isDelimitedDataSource(source)) {
    return `${sourceType.toUpperCase()} dataset${mappedSuffix}`
  }
  if (!source.inline_data?.trim() && (source.path || source.storage_ref || source.staged_asset)) {
    return `External ${sourceType.toUpperCase()} file${mappedSuffix}`
  }
  const summary = summarizeInlineData(source)
  const range = summarizeColumnRowRange(source)
  const rowsPart = range.jagged
    ? `${groupThousands(range.min)}–${groupThousands(range.max)} rows`
    : `${groupThousands(range.max)} row${range.max === 1 ? '' : 's'}`
  return `${rowsPart} · ${summary.columns} col${summary.columns === 1 ? '' : 's'}${mappedSuffix}`
}

export function buildDataWorkspaceNav({
  script,
  sharedUsage,
  unreviewedRawDatasets,
  unboundAliases,
  mismatchAliases,
}: BuildDataWorkspaceNavOptions): DataWorkspaceNav {
  const unboundKeys = new Set(Array.from(unboundAliases || [], alias => normalizeParameterDataLookup(alias)))
  const mismatchKeys = new Set(Array.from(mismatchAliases || [], alias => normalizeParameterDataLookup(alias)))
  const usagesByName = allParameterUsagesByCanonicalName(script)

  const parameters: DataWorkspaceNavItem[] = (script.parameters || []).map((parameter, index) => {
    const label = parameter.name?.trim() || `Parameter ${index + 1}`
    const paramType = (parameter.type || 'list').trim() || 'list'
    const usages = parameter.name?.trim() ? (usagesByName.get(parameter.name.trim().toLowerCase()) || []) : []
    const actionKeys = new Set(usages.map(u => /^(init|actions|teardown)\[\d+\]/.exec(u.path)?.[0] || u.path))
    const refSummary = usages.length === 0
      ? '0 refs'
      : `${usages.length} ref${usages.length === 1 ? '' : 's'} · ${actionKeys.size} action${actionKeys.size === 1 ? '' : 's'}`
    const legacyRefSearch = `${usages.length} reference${usages.length === 1 ? '' : 's'}`
    const sourceName = parameterReadsDataset(parameter) ? (parameter.data_source?.trim() || '') : ''
    const hasMissingDataset = Boolean(
      sourceName && findDataSourceIndexByName(script.data_sources, sourceName) === null,
    )
    const sourcePart = sourceName
      ? parameter.column?.trim() ? `${sourceName} · ${parameter.column.trim()}` : sourceName
      : ''
    const subtitle = [refSummary, sourcePart].filter(Boolean).join(' · ')
    const badge = hasMissingDataset ? 'Missing dataset' : undefined
    return {
      section: 'parameters',
      key: `param:${index}`,
      index,
      label,
      typeChip: paramType.toUpperCase(),
      subtitle,
      badge,
      badgeTone: badge ? 'warning' : undefined,
      searchText: [label, paramType, refSummary, legacyRefSearch, sourceName, parameter.column, subtitle, badge]
        .filter(Boolean)
        .join(' ')
        .toLowerCase(),
    }
  })

  const datasets: DataWorkspaceNavItem[] = (script.data_sources || []).map((source, index) => {
    const label = source.name?.trim() || `Dataset ${index + 1}`
    const subtitle = datasetSubtitle(script, index)
    const hasUnreviewedRaw = Boolean(unreviewedRawDatasets?.has(index))
    const badge = hasUnreviewedRaw ? 'Unreviewed raw changes' : undefined
    return {
      section: 'datasets',
      key: `dataset:${index}`,
      index,
      label,
      subtitle,
      badge,
      badgeTone: badge ? 'warning' : undefined,
      searchText: [label, source.type, source.path, source.file_name, source.pool_name, source.strategy, subtitle, badge]
        .filter(Boolean)
        .join(' ')
        .toLowerCase(),
    }
  })

  const shared: DataWorkspaceNavItem[] = sharedUsage.map((item) => {
    const ops = [...new Set([...item.operations, ...item.nativeOperations])]
    const colsSummary = item.columns.length > 0 ? `${item.columns.length} col${item.columns.length === 1 ? '' : 's'}` : ''
    const opsSummary = ops.join(', ')
    const modeSummary = usesTableSteps(item)
      ? 'Live table'
      : item.readsEachIteration
        ? 'Read each iteration'
        : ''
    const subtitle = [modeSummary, opsSummary || (modeSummary ? '' : 'Shared alias'), colsSummary].filter(Boolean).join(' · ')
    const aliasKey = normalizeParameterDataLookup(item.alias)
    const isUnbound = unboundKeys.has(aliasKey)
    const hasMismatch = mismatchKeys.has(aliasKey)
    const badges: string[] = []
    if (isUnbound) badges.push('Not supplied')
    if (hasMismatch) badges.push('Binding mismatch')
    if (item.suppliedByScript) badges.push('Also a dataset in this script')
    const badge = badges[0]
    const badgeTone = isUnbound || hasMismatch ? 'warning' : badges.length > 0 ? 'info' : undefined
    return {
      section: 'shared',
      key: `shared:${item.alias}`,
      alias: item.alias,
      label: item.alias,
      subtitle,
      badge,
      badges: badges.length > 0 ? badges : undefined,
      badgeTone,
      searchText: [item.alias, ...item.columns, ...ops, subtitle, ...badges]
        .filter(Boolean)
        .join(' ')
        .toLowerCase(),
    }
  })

  return {
    parameters,
    datasets,
    shared,
    counts: {
      parameters: parameters.length,
      datasets: datasets.length,
      shared: shared.length,
    },
  }
}

export function filterDataWorkspaceNav(nav: DataWorkspaceNav, query: string): DataWorkspaceNav {
  const normalized = query.trim().toLowerCase()
  if (!normalized) return nav
  const parameters = nav.parameters.filter(item => item.searchText.includes(normalized))
  const datasets = nav.datasets.filter(item => item.searchText.includes(normalized))
  const shared = nav.shared.filter(item => item.searchText.includes(normalized))
  return {
    parameters,
    datasets,
    shared,
    counts: {
      parameters: parameters.length,
      datasets: datasets.length,
      shared: shared.length,
    },
  }
}

export function resolveDataWorkspaceSelection(
  current: DataWorkspaceSelection,
  nav: DataWorkspaceNav,
  options?: { preferNonEmpty?: boolean },
): DataWorkspaceSelection {
  let section: DataWorkspaceSection = current.section === 'datasets' || current.section === 'shared'
    ? current.section
    : 'parameters'
  if (options?.preferNonEmpty && nav[section].length === 0) {
    const order: DataWorkspaceSection[] = ['parameters', 'datasets', 'shared']
    const nonEmpty = order.find(candidate => nav[candidate].length > 0)
    if (nonEmpty) section = nonEmpty
  }
  const parameterIndex = current.parameterIndex !== null && current.parameterIndex >= 0 && current.parameterIndex < nav.parameters.length
    ? current.parameterIndex
    : nav.parameters.length > 0 ? 0 : null
  const datasetIndex = current.datasetIndex !== null && current.datasetIndex >= 0 && current.datasetIndex < nav.datasets.length
    ? current.datasetIndex
    : nav.datasets.length > 0 ? 0 : null
  const matchedShared = current.sharedAlias
    ? nav.shared.find(item => (item.alias || '').trim().toLowerCase() === current.sharedAlias!.trim().toLowerCase())
    : undefined
  const sharedAlias = matchedShared?.alias ?? nav.shared[0]?.alias ?? null
  return {
    section,
    parameterIndex,
    datasetIndex,
    sharedAlias,
  }
}

export function forEachSourceOptions(
  script: ScriptDefinition,
  dataUsage: DataAliasUsage[],
  /** A link's data pool columns now (useLinkedDataPools); a link left out offers its saved list. */
  linkedColumns?: LinkedColumns,
): ForEachSourceOption[] {
  const seen = new Set<string>()
  const options: ForEachSourceOption[] = []

  for (const source of script.data_sources || []) {
    const name = (source.name || '').trim()
    const sourceType = (source.type || '').trim().toLowerCase()
    if (!name || sourceType === 'file') continue
    const key = name.toLowerCase()
    if (seen.has(key)) continue
    seen.add(key)
    options.push({ name, group: 'dataset', label: name, columns: referenceColumns(source, linkedColumns).columns })
  }

  for (const usage of dataUsage) {
    const name = (usage.alias || '').trim()
    if (!name || usage.suppliedByScript || usesTableSteps(usage)) continue
    const key = name.toLowerCase()
    if (seen.has(key)) continue
    seen.add(key)
    options.push({
      name,
      group: 'shared',
      label: name,
      columns: [...usage.columns],
    })
  }

  return options
}
