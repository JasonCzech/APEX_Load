import { isValidElement, type ReactNode } from 'react'

import type {
  RunContinuityStatus,
  RunInputsSnapshot,
  ScenarioDataPoolBinding,
  ScenarioRuntimeSettingsDraft,
  TestGroup,
  TestRunManifest,
  TestRunManifestConfiguration,
  TestRunManifestRuntimeChange,
  TestSummary,
} from '../types'
import type { MetricSLA, MetricSLAComparator, MetricSLAFamily, MetricSLAStatistic } from '../types/metricSla'
import type { ScriptConfig } from '../types/scripts'
import type { DeclaredLiveTableUse, LinkedDataPoolUse } from '../types/testConfiguration'
import { formatDateTime } from '../utils/dateTime'
import { formatBrowserRuntimeSummary } from './browserRuntimeSummary'
import { effectiveRuntimeSourcesFromManifest } from './runtime-settings/effectiveRuntimeSources'
import {
  formatAutoTransactions,
  formatLogLevel,
  formatReviewTiming,
  resolveRuntimeRowsValue,
  runtimeBrowserSettings,
} from './runtimeSettingsModel'
import type { ScenarioScriptDetail } from './testExecutionScenarioModel'

export type DefinitionValue = string | number | boolean | null | undefined
export type DefinitionEntry = [string, DefinitionValue | ReactNode]

export function formatSetupDateTime(value?: string | null): string {
  if (!value) return 'Not set'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return formatDateTime(date, { seconds: true })
}

export function formatSetupBoolean(value?: boolean): string {
  if (value === undefined) return 'Not set'
  return value ? 'Enabled' : 'Disabled'
}

export function formatSetupValue(value: string | number | boolean | null | undefined): string {
  if (value === null || value === undefined || value === '') return 'Not set'
  if (typeof value === 'boolean') return value ? 'Yes' : 'No'
  return String(value)
}

export function hasNonEmptyJson(value: unknown): boolean {
  if (!value || typeof value !== 'object') return false
  if (Array.isArray(value)) return value.length > 0
  return Object.keys(value as Record<string, unknown>).length > 0
}

export function manifestConfigDiffEntries(config: TestRunManifestConfiguration): Array<[string, DefinitionValue]> {
  return [
    ['Status', config.status],
    ['Duration', config.duration],
    ['Total VUsers', config.total_vusers],
    ['Active VUsers', config.active_vusers],
    ['Start delay', config.start_delay],
    ['Scenario mode', config.scenario_mode],
    ['Script shakeout', formatSetupBoolean(config.script_shakeout)],
    ['Resource baseline', formatSetupBoolean(config.resource_baseline)],
    ['Baseline pinned', formatSetupBoolean(config.baseline_pinned)],
  ]
}

export function formatRuntimeChangeDetails(change: TestRunManifestRuntimeChange): string {
  const details = change.details || {}
  const entries = Object.entries(details)
  if (entries.length === 0) return 'No details'
  return entries
    .map(([key, value]) => `${key.replace(/_/g, ' ')}: ${Array.isArray(value) ? value.join(', ') : String(value)}`)
    .join(' | ')
}

export function safeManifestFilename(value?: string | null): string {
  return value?.trim().toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'test-run'
}

export function continuityPolicyLabel(continuity?: RunContinuityStatus, assignmentFailover?: 'fail' | 'continue'): string {
  const policy = continuity?.policy || assignmentFailover
  if (policy !== 'continue') return 'Fail on controller failover'
  const failovers = continuity?.failovers?.length || 0
  const survived = failovers ? ` · survived ${failovers} failover${failovers === 1 ? '' : 's'}` : ''
  return `Continue through failover${continuity?.armed ? ' (armed)' : ''}${survived}`
}

export function extractTransactionNamesFromActions(actions: unknown): string[] {
  const names = new Set<string>()
  const visit = (items: unknown) => {
    if (!Array.isArray(items)) return
    for (const item of items) {
      if (!item || typeof item !== 'object') continue
      const record = item as Record<string, unknown>
      const type = String(record.type || '')
      if (type === 'transaction' || type === 'start_transaction' || type === 'end_transaction') {
        const params = record.params && typeof record.params === 'object' ? (record.params as Record<string, unknown>) : undefined
        const candidate = params?.name ?? record.name
        if (typeof candidate === 'string' && candidate.trim()) names.add(candidate.trim())
      }
      if (Array.isArray(record.actions)) visit(record.actions)
      if (Array.isArray(record.then_actions)) visit(record.then_actions)
      if (Array.isArray(record.else_actions)) visit(record.else_actions)
      if (Array.isArray(record.steps)) visit(record.steps)
      if (record.params && typeof record.params === 'object') {
        const params = record.params as Record<string, unknown>
        if (Array.isArray(params.actions)) visit(params.actions)
        if (Array.isArray(params.then_actions)) visit(params.then_actions)
        if (Array.isArray(params.else_actions)) visit(params.else_actions)
      }
    }
  }
  visit(actions)
  return Array.from(names)
}

export interface SecretBindingSummary {
  scope: string
  name: string
  detail: string
}

export function collectReferencedSecrets(
  inputs?: RunInputsSnapshot | null,
  manifest?: TestRunManifest | null,
): SecretBindingSummary[] {
  const seen = new Map<string, SecretBindingSummary>()
  const add = (scope: string, name: string, detail: string) => {
    const trimmed = name.trim()
    if (!trimmed) return
    const key = `${scope}\u0000${trimmed}\u0000${detail}`
    if (!seen.has(key)) seen.set(key, { scope, name: trimmed, detail })
  }

  const scanConfig = (scope: string, value: unknown, prefix = '') => {
    if (typeof value === 'string') {
      for (const match of value.matchAll(/\{\{\s*secret\.([A-Za-z0-9._-]+)(?::[A-Za-z0-9._-]+)?\s*\}\}/g)) {
        add(scope, match[1], `Setting ${prefix}`)
      }
      return
    }
    if (!value || typeof value !== 'object') return
    if (Array.isArray(value)) {
      value.forEach((item, index) => scanConfig(scope, item, `${prefix}[${index}]`))
      return
    }
    for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
      const nextPath = prefix ? `${prefix}.${k}` : k
      scanConfig(scope, v, nextPath)
    }
  }

  const scanInputs = (snapshot?: RunInputsSnapshot | null) => {
    if (!snapshot) return
    for (const group of snapshot.groups || []) {
      for (const param of group.parameters || []) {
        scanConfig(group.name, param.effective, `Parameter ${param.name}`)
      }
    }
  }

  scanInputs(inputs ?? manifest?.inputs)

  if (manifest?.current_configuration?.runtime_settings) {
    scanConfig('Run default', manifest.current_configuration.runtime_settings)
  }
  for (const script of manifest?.scripts || []) {
    if (script.runtime_settings) scanConfig(script.group_name, script.runtime_settings)
    if (script.script_config) scanConfig(`${script.group_name} (script)`, script.script_config)
  }

  return Array.from(seen.values())
}

export interface FlattenedLiveTableBinding {
  key: string
  alias: string
  scope: string
  groups: string[]
  sourceName: string
  sourceId: string
  selectionStrategy: string
  provenance: string
}

export function collectConfiguredLiveTableBindings(
  test: TestSummary,
): FlattenedLiveTableBinding[] {
  const byKey = new Map<string, FlattenedLiveTableBinding>()
  const dataPools: ScenarioDataPoolBinding[] = test.data_pools || []

  for (const binding of dataPools) {
    if (binding.access_mode !== 'live') continue
    const key = `${binding.alias}\u0000${binding.scope || 'run'}`
    byKey.set(key, {
      key,
      alias: binding.alias,
      scope: binding.scope || 'run',
      groups: [],
      sourceName: binding.pool_name || (binding.scope === 'project' ? 'Project live table' : 'Run-scoped table'),
      sourceId: binding.project_table_id || binding.pool_id || '—',
      selectionStrategy: binding.selection_strategy || 'Default',
      provenance: 'Run binding',
    })
  }

  for (const group of test.groups || []) {
    const declared: DeclaredLiveTableUse[] = group.declared_live_tables || []
    for (const item of declared) {
      const key = `${item.alias}\u0000${item.scope || 'run'}`
      const existing = byKey.get(key)
      const provenance = item.overridden ? 'Run override' : item.derived ? 'Script declared' : 'Scenario binding'
      if (existing) {
        if (!existing.groups.includes(group.name)) existing.groups.push(group.name)
        if (item.overridden || item.derived) existing.provenance = provenance
        if (existing.sourceId === '—' && (item.project_table_id || item.pool_id)) {
          existing.sourceId = item.project_table_id || item.pool_id || '—'
        }
        if (
          (existing.sourceName === 'Run-scoped table' || existing.sourceName === 'Project live table')
          && (item.project_table_name || item.pool_name)
        ) {
          existing.sourceName = item.project_table_name || item.pool_name || existing.sourceName
        }
      } else {
        byKey.set(key, {
          key,
          alias: item.alias,
          scope: item.scope || 'run',
          groups: [group.name],
          sourceName: item.project_table_name || item.pool_name || 'Run-scoped table',
          sourceId: item.project_table_id || item.pool_id || '—',
          selectionStrategy: 'Default',
          provenance,
        })
      }
    }
  }

  return Array.from(byKey.values())
}

export interface FlattenedLinkedPoolRow extends LinkedDataPoolUse {
  groupName: string
}

export function collectLinkedDataPools(groups?: TestGroup[]): FlattenedLinkedPoolRow[] {
  const rows: FlattenedLinkedPoolRow[] = []
  for (const group of groups || []) {
    for (const pool of group.linked_data_pools || []) {
      rows.push({ ...pool, groupName: group.name })
    }
  }
  return rows
}

export function renderDefinitionValue(value: DefinitionValue | ReactNode): ReactNode {
  if (isValidElement(value)) return value
  return formatSetupValue(value as DefinitionValue)
}

export function effectiveScriptConfigForGroup(
  group: TestGroup,
  manifest?: TestRunManifest | null,
  detail?: ScenarioScriptDetail,
): ScriptConfig | undefined {
  const manifestScript = manifest?.scripts?.find(item => item.group_name === group.name)
  return (manifestScript?.script_config ?? detail?.script?.config) as ScriptConfig | undefined
}

export function describeEffectiveTargetUrl(
  group: TestGroup,
  manifest: TestRunManifest | null | undefined,
  test: TestSummary,
  detail?: ScenarioScriptDetail,
): string {
  const manifestSources = manifest ? effectiveRuntimeSourcesFromManifest(manifest) : null
  const groupLayer = manifestSources
    ? manifestSources.groups.find(item => item.name === group.name)?.row
    : group.runtime_settings
  const scenarioRuntimeLayer = manifestSources ? manifestSources.scenarioRow : test.runtime_settings
  const resolvedBase = resolveRuntimeRowsValue('base_url', [groupLayer, scenarioRuntimeLayer])
  if (resolvedBase.index === 0) {
    return typeof resolvedBase.value === 'string' && resolvedBase.value
      ? `${resolvedBase.value} (group override)`
      : 'Cleared by group override'
  }
  if (resolvedBase.index === 1) {
    return typeof resolvedBase.value === 'string' && resolvedBase.value
      ? `${resolvedBase.value} (run default)`
      : 'Cleared by run default'
  }
  const scriptConfig = effectiveScriptConfigForGroup(group, manifest, detail)
  const scriptBase = scriptConfig?.base_url
  if (scriptBase) return `${scriptBase} (script)`
  return 'Defined per action / unset'
}

export function formatScenarioRuntimeValue(
  test: TestSummary,
  path: 'run_logic.iterations' | 'run_logic.auto_transactions' | 'log.level',
): string {
  const { index, value } = resolveRuntimeRowsValue(path, [test.runtime_settings])
  if (index < 0) return 'Script default'
  if (path === 'run_logic.iterations') {
    return typeof value === 'number' && value > 0 ? String(value) : 'Duration-driven'
  }
  if (path === 'run_logic.auto_transactions') {
    if (typeof value !== 'string' || !value) return 'Engine default'
    return formatAutoTransactions(value) ?? value
  }
  if (typeof value !== 'string' || !value) return 'Engine default'
  return formatLogLevel(value) ?? (value.charAt(0).toUpperCase() + value.slice(1))
}

export function formatScenarioPacingSummary(test: TestSummary): string {
  return formatReviewTiming('pacing', [test.runtime_settings as ScenarioRuntimeSettingsDraft | undefined], 'Script default')
}

export function formatScenarioThinkTimeSummary(test: TestSummary): string {
  return formatReviewTiming('think_time', [test.runtime_settings as ScenarioRuntimeSettingsDraft | undefined], 'Script default')
}

export function formatScenarioContinueOnErrorSummary(test: TestSummary): string {
  const { index, value } = resolveRuntimeRowsValue('error_handling.continue_on_error', [test.runtime_settings])
  if (index < 0 || typeof value !== 'boolean') return 'Enabled (scenario default)'
  return value ? 'Enabled' : 'Disabled'
}

export function formatScenarioSnapshotOnErrorSummary(test: TestSummary): string {
  const { index, value } = resolveRuntimeRowsValue('error_handling.snapshot_on_error', [test.runtime_settings])
  if (index < 0 || typeof value !== 'boolean') return 'Script default'
  return value ? 'Enabled' : 'Disabled'
}

export function formatScenarioBrowserSummary(test: TestSummary): string {
  return formatBrowserRuntimeSummary(runtimeBrowserSettings(test.runtime_settings)) || 'Script-level settings'
}

export function formatMetricSlaFamilyLabel(family: MetricSLAFamily): string {
  if (family === 'device') return 'Device'
  return family === 'network_latency' ? 'Network latency' : 'Monitor'
}

export function formatMetricSlaStatisticLabel(statistic: MetricSLAStatistic | string): string {
  if (!statistic) return 'Value'
  return statistic.replace(/_/g, ' ')
}

export function formatMetricSlaComparatorSymbol(comparator: MetricSLAComparator): string {
  switch (comparator) {
    case 'lt': return '<'
    case 'lte': return '<='
    case 'gt': return '>'
    case 'gte': return '>='
    case 'eq': return '='
    case 'neq': return '!='
    default: return comparator
  }
}

export function formatMetricSlaRuleSummary(sla: MetricSLA): string {
  if (sla.name) return sla.name
  return sla.id
}
