// The scenario Data step's read-only review: one row per resolved dataset
// the scenario's scripts read, built from the effective inputs and the
// scripts, data pools and project live tables they name. Pure: no React.
import type {
  EffectiveDataNeed,
  EffectiveInputsIssue,
  EffectiveInputsResponse,
  EffectiveLiveTableSummary,
  InputLayer,
} from '../../types/inputs'
import type { SharedDataPoolListEntry } from '../../types/dataPools'
import type { ProjectLiveTableView } from '../../types/projectLiveTables'
import type { ScriptDataSource } from '../../types/scripts'
import type { StoredScript } from '../../types/storedContent'
import { parameterReadsDataset } from '../dslParameterCatalog'
import { summarizeInlineData } from '../inlineDataCodec'
import { describeParameterPolicy, issueKey, normalizeGroupName, winningLayer } from '../inputsModel'

export type ScenarioDatasetKind = 'script_file' | 'data_pool' | 'run_live_table' | 'project_live_table' | 'not_supplied'

export const SCENARIO_DATASET_KIND_LABELS: Record<ScenarioDatasetKind, string> = {
  script_file: 'Script file',
  data_pool: 'Data pool',
  run_live_table: 'Live table for this run',
  project_live_table: 'Project live table',
  not_supplied: 'Not supplied',
}

export interface ScenarioDatasetUse {
  groupName: string
  groupIndex: number
  scriptId: string
  scriptName: string
  alias: string
  strategy?: string
}

export interface ScenarioDatasetParameter {
  groupName: string
  name: string
  column?: string
  policy: string
  setBy: InputLayer | 'script'
}

export type ScenarioDatasetState = 'ok' | 'warning' | 'error'

export interface ScenarioDatasetRow {
  key: string
  kind: ScenarioDatasetKind
  name: string
  aliases: string[]
  usedBy: ScenarioDatasetUse[]
  columnsRead: string[]
  columnsAvailable: string[]
  parameters: ScenarioDatasetParameter[]
  issues: EffectiveInputsIssue[]
  state: ScenarioDatasetState
  /** Pool list count or parsed file rows; null when unknown. */
  rowCount: number | null
  poolId?: string
  /** The pool as the project's pool list reports it, when it is listed. */
  pool?: SharedDataPoolListEntry
  /** A pool link whose pool is not in the project's pool list. */
  poolUnavailable?: boolean
  projectTableId?: string
  projectTable?: ProjectLiveTableView
  /** The live table's behaviour, for live kinds. */
  live?: EffectiveLiveTableSummary & { seedPoolId?: string; seedPoolName?: string }
  /** The script's own dataset, for a script file (its first using script). */
  scriptSource?: ScriptDataSource
}

export interface ScenarioDataSummary {
  datasets: number
  scriptFiles: number
  dataPools: number
  liveTables: number
  notSupplied: number
  issues: number
}

export interface ScenarioDataView {
  rows: ScenarioDatasetRow[]
  unattachedIssues: EffectiveInputsIssue[]
  summary: ScenarioDataSummary
  /** Parameters that read no dataset (values, counters, dates…). */
  otherParameterCount: number
  /** The groups that read any data, in group order. */
  groupNames: string[]
}

export interface ScenarioDataInput {
  response?: EffectiveInputsResponse | null
  scriptsById?: ReadonlyMap<string, StoredScript>
  pools?: readonly SharedDataPoolListEntry[]
  /** False while the pool list has not loaded: an unlisted pool is not yet unavailable. */
  poolsLoaded?: boolean
  projectTables?: readonly ProjectLiveTableView[]
}

export type ScenarioDatasetKindFilter = 'all' | 'script_file' | 'data_pool' | 'live_table' | 'not_supplied'

export interface ScenarioDatasetFilter {
  query?: string
  kind?: ScenarioDatasetKindFilter
  group?: string
  issuesOnly?: boolean
}

const lower = (value: string | undefined): string => (value || '').trim().toLowerCase()

function pushUnique(target: string[], values: readonly string[] | undefined) {
  for (const value of values || []) {
    const trimmed = value.trim()
    if (trimmed && !target.some(existing => existing.toLowerCase() === trimmed.toLowerCase())) target.push(trimmed)
  }
}

function needKind(need: EffectiveDataNeed): ScenarioDatasetKind {
  switch (need.source) {
    case 'script': return 'script_file'
    case 'data_pool': return 'data_pool'
    case 'live_table': return 'run_live_table'
    case 'project_table': return 'project_live_table'
    default: return 'not_supplied'
  }
}

function needKey(kind: ScenarioDatasetKind, need: EffectiveDataNeed, scriptId: string): string {
  const alias = lower(need.alias)
  switch (kind) {
    case 'script_file': return `file:${scriptId}:${alias}`
    case 'data_pool': return need.pool_id ? `pool:${need.pool_id}` : `pool-missing:${scriptId}:${alias}`
    case 'run_live_table': return `rlive:${alias}`
    case 'project_live_table': return need.project_table_id ? `ptable:${need.project_table_id}` : `ptable-missing:${scriptId}:${alias}`
    default: return `missing:${alias}`
  }
}

function scriptSourceFor(script: StoredScript | undefined, alias: string): ScriptDataSource | undefined {
  const sources = script?.script?.data_sources || []
  return sources.find(source => source.name === alias) ?? sources.find(source => lower(source.name) === lower(alias))
}

function fileRowCount(source: ScriptDataSource | undefined): number | null {
  if (!source || typeof source.inline_data !== 'string' || source.inline_data === '') return null
  try {
    return summarizeInlineData(source).rows
  } catch {
    return null
  }
}

const STATE_RANK: Record<ScenarioDatasetState, number> = { error: 0, warning: 1, ok: 2 }

/** Builds the Data step's rows from the effective inputs and the assets they name. */
export function buildScenarioDataView(input: ScenarioDataInput): ScenarioDataView {
  const groups = input.response?.groups || []
  const pools = input.pools || []
  const poolsLoaded = input.poolsLoaded ?? true
  const tables = input.projectTables || []
  const rowsByKey = new Map<string, ScenarioDatasetRow>()
  // group (normalized) -> alias (lower) -> row key, to attach issues and parameters.
  const keyByGroupAlias = new Map<string, Map<string, string>>()
  const groupNames: string[] = []

  for (const group of groups) {
    const script = input.scriptsById?.get(group.script_id)
    const scriptName = group.script_name || script?.name || group.script_id
    const groupKey = normalizeGroupName(group.name)
    for (const need of group.data || []) {
      if (!need.alias?.trim()) continue
      const kind = needKind(need)
      const key = needKey(kind, need, group.script_id)
      let row = rowsByKey.get(key)
      if (!row) {
        row = {
          key,
          kind,
          name: need.alias,
          aliases: [],
          usedBy: [],
          columnsRead: [],
          columnsAvailable: [],
          parameters: [],
          issues: [],
          state: 'ok',
          rowCount: null,
        }
        if (kind === 'script_file') {
          row.scriptSource = scriptSourceFor(script, need.alias)
          row.rowCount = fileRowCount(row.scriptSource)
        }
        if (kind === 'data_pool' && need.pool_id) {
          row.poolId = need.pool_id
          row.pool = pools.find(pool => pool.id === need.pool_id)
          row.rowCount = row.pool?.row_count ?? null
          row.poolUnavailable = poolsLoaded && !row.pool
        }
        if (kind === 'project_live_table' && need.project_table_id) {
          row.projectTableId = need.project_table_id
          row.projectTable = tables.find(table => table.id === need.project_table_id)
        }
        if (kind === 'run_live_table' || kind === 'project_live_table') {
          row.live = {
            ...(need.live_table ?? { scope: kind === 'project_live_table' ? 'project' : 'run' }),
            ...(need.pool_id ? { seedPoolId: need.pool_id } : {}),
            ...(need.pool_name || (need.pool_id && pools.find(pool => pool.id === need.pool_id)?.name)
              ? { seedPoolName: need.pool_name || pools.find(pool => pool.id === need.pool_id)?.name }
              : {}),
          }
        }
        rowsByKey.set(key, row)
      }
      pushUnique(row.aliases, [need.alias])
      if (!row.usedBy.some(use => use.groupIndex === group.group_index && lower(use.alias) === lower(need.alias))) {
        row.usedBy.push({
          groupName: group.name,
          groupIndex: group.group_index,
          scriptId: group.script_id,
          scriptName,
          alias: need.alias,
          ...(need.strategy ? { strategy: need.strategy } : {}),
        })
      }
      pushUnique(row.columnsRead, need.columns)
      pushUnique(row.columnsAvailable, need.available_columns)
      if (!keyByGroupAlias.has(groupKey)) keyByGroupAlias.set(groupKey, new Map())
      keyByGroupAlias.get(groupKey)!.set(lower(need.alias), key)
      if (!groupNames.includes(group.name)) groupNames.push(group.name)
    }
  }

  // Parameters that read a dataset join that dataset's row.
  let otherParameterCount = 0
  for (const group of groups) {
    const aliasKeys = keyByGroupAlias.get(normalizeGroupName(group.name))
    for (const parameter of group.parameters || []) {
      const effective = parameter.effective
      const source = parameterReadsDataset(effective) ? lower(effective.data_source) : ''
      const rowKey = source ? aliasKeys?.get(source) : undefined
      const row = rowKey ? rowsByKey.get(rowKey) : undefined
      if (!row) {
        otherParameterCount += 1
        continue
      }
      row.parameters.push({
        groupName: group.name,
        name: parameter.name,
        ...(effective.column ? { column: effective.column } : {}),
        policy: describeParameterPolicy(effective),
        setBy: winningLayer(parameter.overridden_fields ?? {}),
      })
    }
  }

  // Issues attach to the rows they name; the rest are shown above the list.
  const unattached: EffectiveInputsIssue[] = []
  const unattachedKeys = new Set<string>()
  // A parameter whose dataset or column the scenario overrides.
  const scenarioRepointed = (groupName: string | undefined, parameterName: string): boolean => groups.some(group => {
    if (groupName && normalizeGroupName(group.name) !== normalizeGroupName(groupName)) return false
    const fields = group.parameters?.find(item => lower(item.name) === lower(parameterName))?.overridden_fields ?? {}
    return fields.data_source === 'scenario' || fields.column === 'scenario'
  })
  const parameterAlias = (groupName: string | undefined, parameterName: string): string => {
    for (const group of groups) {
      if (groupName && normalizeGroupName(group.name) !== normalizeGroupName(groupName)) continue
      const match = group.parameters?.find(item => lower(item.name) === lower(parameterName))
      if (match && parameterReadsDataset(match.effective) && match.effective.data_source) return lower(match.effective.data_source)
    }
    return ''
  }
  for (const issue of input.response?.issues || []) {
    // A finding about the scenario's own parameter override is fixed in Run
    // settings › Parameters, not in the script: keep it off the dataset row.
    const scenarioOverride = Boolean(issue.parameter) && (issue.layer === 'scenario' || scenarioRepointed(issue.group, issue.parameter!))
    const alias = scenarioOverride ? '' : issue.alias ? lower(issue.alias) : issue.parameter ? parameterAlias(issue.group, issue.parameter) : ''
    const targets = new Set<string>()
    if (alias) {
      for (const [groupKey, aliases] of keyByGroupAlias) {
        if (issue.group && groupKey !== normalizeGroupName(issue.group)) continue
        const key = aliases.get(alias)
        if (key) targets.add(key)
      }
    }
    if (targets.size === 0) {
      const key = issueKey(issue)
      if (!unattachedKeys.has(key)) {
        unattachedKeys.add(key)
        unattached.push(issue)
      }
      continue
    }
    for (const key of targets) {
      const row = rowsByKey.get(key)!
      if (!row.issues.some(existing => issueKey(existing) === issueKey(issue))) row.issues.push(issue)
    }
  }

  const rows = [...rowsByKey.values()]
  for (const row of rows) {
    if (row.kind === 'data_pool' && row.pool && row.aliases.length > 1) row.name = row.pool.name
    // A pool missing from this browser's (cached) pool list is a warning:
    // only the server's own finding about the link is an error that blocks.
    const missingTarget = row.key.startsWith('pool-missing:') || row.key.startsWith('ptable-missing:')
    if (missingTarget || row.issues.some(issue => issue.severity === 'error')) row.state = 'error'
    else if (row.kind === 'not_supplied' || Boolean(row.poolUnavailable) || Boolean(row.pool?.archived_at) || row.issues.length > 0) row.state = 'warning'
  }
  rows.sort((a, b) => STATE_RANK[a.state] - STATE_RANK[b.state]
    || a.name.localeCompare(b.name, undefined, { sensitivity: 'base' })
    || a.key.localeCompare(b.key))

  const issueKeys = new Set<string>()
  for (const row of rows) for (const issue of row.issues) issueKeys.add(issueKey(issue))
  for (const issue of unattached) issueKeys.add(issueKey(issue))

  return {
    rows,
    unattachedIssues: unattached,
    summary: {
      datasets: rows.length,
      scriptFiles: rows.filter(row => row.kind === 'script_file').length,
      dataPools: rows.filter(row => row.kind === 'data_pool').length,
      liveTables: rows.filter(row => row.kind === 'run_live_table' || row.kind === 'project_live_table').length,
      notSupplied: rows.filter(row => row.kind === 'not_supplied').length,
      issues: issueKeys.size,
    },
    otherParameterCount,
    groupNames,
  }
}

function rowSearchText(row: ScenarioDatasetRow): string {
  return [
    row.name,
    ...row.aliases,
    row.pool?.name,
    row.projectTable?.name,
    row.live?.seedPoolName,
    ...row.usedBy.flatMap(use => [use.scriptName, use.groupName]),
    ...row.columnsRead,
    ...row.columnsAvailable,
  ].filter(Boolean).join('\n').toLowerCase()
}

/** Keeps the rows that match every set part of the filter. */
export function filterDatasetRows(rows: readonly ScenarioDatasetRow[], filter: ScenarioDatasetFilter): ScenarioDatasetRow[] {
  const query = lower(filter.query)
  const group = filter.group ? normalizeGroupName(filter.group) : ''
  return rows.filter(row => {
    if (filter.issuesOnly && row.state === 'ok') return false
    if (filter.kind && filter.kind !== 'all') {
      if (filter.kind === 'live_table') {
        if (row.kind !== 'run_live_table' && row.kind !== 'project_live_table') return false
      } else if (row.kind !== filter.kind) return false
    }
    if (group && !row.usedBy.some(use => normalizeGroupName(use.groupName) === group)) return false
    if (query && !rowSearchText(row).includes(query)) return false
    return true
  })
}

/** "3 script files · 2 data pools · 1 live table", or "" when there are none. */
export function datasetKindsSummary(summary: ScenarioDataSummary): string {
  const plural = (count: number, one: string, many: string) => `${count} ${count === 1 ? one : many}`
  const parts: string[] = []
  if (summary.scriptFiles) parts.push(plural(summary.scriptFiles, 'script file', 'script files'))
  if (summary.dataPools) parts.push(plural(summary.dataPools, 'data pool', 'data pools'))
  if (summary.liveTables) parts.push(plural(summary.liveTables, 'live table', 'live tables'))
  if (summary.notSupplied) parts.push(`${summary.notSupplied} not supplied`)
  return parts.join(' · ')
}
