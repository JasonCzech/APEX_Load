import { runPolicySelectionProblem, type RunAnalysisPolicySelections } from './analysisPolicies/runPolicySelection'
import type { MonitorBinding, MonitorRule } from '../types/runMonitoring'
import type { MetricSLAConfig } from '../types/metricSla'
import type { ScenarioDataPoolBinding } from '../types/dataPools'
import type { GroupRunOverride, RunDefaultOverrides } from './newTestRunModel'
import type { RunTraceContextSettings } from './runTraceContext'
import { draftTypedCredentialPaths, type DraftRuntimeRow } from './draftCredentialGuard'

export type ScheduleWindowDraft = {
  name: string
  days_of_week: number[]
  start_time: string
  end_time: string
  timezone?: string
}
export type ScheduleDraft = {
  revision?: number
  name: string
  cron_expr: string
  timezone: string
  release_id: string
  timeslot_id: string
  run_name_template: string
  enabled: boolean
  approval_policy: string
  missed_run_policy: string
  blackout_windows: ScheduleWindowDraft[]
  maintenance_windows: ScheduleWindowDraft[]
  availability_windows: ScheduleWindowDraft[]
  disabled_from: string
  disabled_until: string
  analysis_policy_selections?: RunAnalysisPolicySelections
}
export interface NewTestDraft {
  version: 1
  projectId: string
  applicationId: string
  scenarioId: string
  scenarioUpdatedAt: string
  pageMode: 'launch' | 'schedules'
  runName: string
  releaseId: string
  runDefaultOverrides: RunDefaultOverrides
  groupRunOverrides: Record<string, GroupRunOverride>
  /** The run's data bindings (the Inputs editor's rows); absent when there are none. */
  runDataPools?: ScenarioDataPoolBinding[]
  scheduledStartLocal: string
  stopAtEnabled?: boolean
  stopAtLocal?: string
  selectedTimeslotId: string
  elkConnectionId?: string
  dynatraceConnectionId?: string
  monitorBindings?: MonitorBinding[]
  traceContext?: RunTraceContextSettings
  analysisPolicySelections?: RunAnalysisPolicySelections
  /** Drafts saved before metric SLAs carried only the run's monitor rules; restored as `metricSlaDraft`. */
  monitorRules?: MonitorRule[]
  /** The run's metric SLA layer (overrides, own SLAs, provider-pinned rules); absent when it inherits the scenario's. */
  metricSlaDraft?: { metric_slas?: MetricSLAConfig; monitor_rules?: MonitorRule[] }
  newReleaseName: string
  showNewRelease: boolean
  scheduleDraft: ScheduleDraft
  editingScheduleId: string | null
}
const key = (project: string, application: string) => `apexload.newTest.draft.v1.${encodeURIComponent(project)}.${encodeURIComponent(application)}`
const record = (value: unknown): value is Record<string, unknown> => Boolean(value && typeof value === 'object' && !Array.isArray(value))

const validMonitorRules = (rules: unknown) => Array.isArray(rules) && rules.length <= 32 && rules.every(rule => record(rule) && typeof rule.source_id === 'string' && typeof rule.metric === 'string' && typeof rule.threshold === 'number')

function validDraft(value: unknown): value is NewTestDraft {
  if (!record(value) || value.version !== 1) return false
  if (!['projectId', 'applicationId', 'scenarioId', 'scenarioUpdatedAt', 'runName', 'releaseId', 'scheduledStartLocal', 'selectedTimeslotId', 'newReleaseName'].every(field => typeof value[field] === 'string')) return false
  if (value.stopAtEnabled !== undefined && typeof value.stopAtEnabled !== 'boolean') return false
  if (value.stopAtLocal !== undefined && typeof value.stopAtLocal !== 'string') return false
  if (value.elkConnectionId !== undefined && typeof value.elkConnectionId !== 'string') return false
  if (value.dynatraceConnectionId !== undefined && typeof value.dynatraceConnectionId !== 'string') return false
  if (value.analysisPolicySelections !== undefined && runPolicySelectionProblem(value.analysisPolicySelections)) return false
  if (value.monitorBindings !== undefined && (!Array.isArray(value.monitorBindings) || value.monitorBindings.length > 32 || !value.monitorBindings.every(binding => record(binding) && typeof binding.source_id === 'string' && typeof binding.required === 'boolean'))) return false
  if (value.traceContext !== undefined && (!record(value.traceContext) || typeof value.traceContext.enabled !== 'boolean'
    || (value.traceContext.transaction_marker !== undefined && typeof value.traceContext.transaction_marker !== 'boolean')
    || (value.traceContext.origins !== undefined && (!Array.isArray(value.traceContext.origins) || value.traceContext.origins.length > 64 || !value.traceContext.origins.every(origin => typeof origin === 'string'))))) return false
  if (value.monitorRules !== undefined && !validMonitorRules(value.monitorRules)) return false
  if (value.metricSlaDraft !== undefined) {
    const draft = value.metricSlaDraft
    if (!record(draft)) return false
    if (draft.monitor_rules !== undefined && !validMonitorRules(draft.monitor_rules)) return false
    if (draft.metric_slas !== undefined) {
      const layer = draft.metric_slas
      if (!record(layer)) return false
      if (layer.overrides !== undefined && (!record(layer.overrides) || Object.keys(layer.overrides).length > 64 || !Object.values(layer.overrides).every(record))) return false
      if (layer.additional !== undefined && (!Array.isArray(layer.additional) || layer.additional.length > 64 || !layer.additional.every(sla => record(sla) && typeof sla.id === 'string' && typeof sla.metric === 'string' && typeof sla.family === 'string'))) return false
    }
  }
  if (value.runDataPools !== undefined && (!Array.isArray(value.runDataPools) || value.runDataPools.length > 256 || !value.runDataPools.every(binding => record(binding)
    && typeof binding.alias === 'string' && typeof binding.pool_id === 'string'
    && ['access_mode', 'selection_strategy', 'scope', 'project_table_id', 'pool_name'].every(field => binding[field] === undefined || typeof binding[field] === 'string')
    && (binding.live_options === undefined || record(binding.live_options))))) return false
  if (typeof value.showNewRelease !== 'boolean') return false
  if (!['launch', 'schedules'].includes(String(value.pageMode))) return false
  if (value.editingScheduleId !== null && typeof value.editingScheduleId !== 'string') return false
  if (!record(value.runDefaultOverrides) || !record(value.groupRunOverrides) || !record(value.scheduleDraft)) return false
  const defaults = value.runDefaultOverrides
  if (!record(defaults.runtime_settings) || (defaults.duration !== undefined && typeof defaults.duration !== 'string')) return false
  if (!['script_shakeout', 'resource_baseline'].every(field => defaults[field] === undefined || typeof defaults[field] === 'boolean')) return false
  if (!Object.values(value.groupRunOverrides).every(group => record(group)
    && (group.vusers === undefined || (typeof group.vusers === 'number' && Number.isSafeInteger(group.vusers)))
    && ['ramp_up', 'ramp_down'].every(field => group[field] === undefined || typeof group[field] === 'string')
    && (group.runtime_settings === undefined || record(group.runtime_settings))
    && (group.assignment === undefined || record(group.assignment)))) return false
  const schedule = value.scheduleDraft
  if (!['name', 'cron_expr', 'timezone', 'release_id', 'timeslot_id', 'run_name_template', 'approval_policy', 'missed_run_policy', 'disabled_from', 'disabled_until'].every(field => typeof schedule[field] === 'string')) return false
  if (schedule.revision !== undefined && (!Number.isInteger(schedule.revision) || Number(schedule.revision) < 1)) return false
  if (schedule.analysis_policy_selections !== undefined && runPolicySelectionProblem(schedule.analysis_policy_selections)) return false
  if (typeof schedule.enabled !== 'boolean') return false
  return ['blackout_windows', 'maintenance_windows', 'availability_windows'].every(field => {
    const windows = schedule[field]
    return Array.isArray(windows) && windows.every(window => record(window)
      && ['name', 'start_time', 'end_time'].every(prop => typeof window[prop] === 'string')
      && Array.isArray(window.days_of_week) && window.days_of_week.every(day => Number.isInteger(day) && day >= 0 && day <= 6))
  })
}

/** A New Test draft refused because its run overrides hold typed credentials. */
export class NewTestDraftCredentialError extends Error {}

/**
 * The typed credentials of a draft's run overrides (the run defaults and each
 * group's row), as "path (where)". The value-free redaction placeholder a
 * masked read returns and {{secret.NAME}} references are kept.
 */
export function newTestDraftTypedCredentialPaths(draft: NewTestDraft): string[] {
  const rows: DraftRuntimeRow[] = []
  const defaults: unknown = draft.runDefaultOverrides?.runtime_settings
  if (record(defaults)) rows.push({ path: 'run defaults', row: defaults })
  for (const [group, override] of Object.entries(draft.groupRunOverrides ?? {})) {
    const row: unknown = override?.runtime_settings
    if (record(row)) rows.push({ path: `group “${group}”`, row })
  }
  return draftTypedCredentialPaths(rows, { allowMasks: true })
}

export function saveNewTestDraft(draft: NewTestDraft): void {
  const typed = newTestDraftTypedCredentialPaths(draft)
  if (typed.length > 0) {
    throw new NewTestDraftCredentialError(`Draft not saved: browser drafts can't keep typed credentials (${typed.join(', ')}). Use {{secret.NAME}} references to project credentials; your edits remain on this page.`)
  }
  // Explicit draft saving is local to this tab; it never uses a test/schedule API.
  window.sessionStorage.setItem(key(draft.projectId, draft.applicationId), JSON.stringify(draft))
}
export function readNewTestDraft(project: string, application: string): NewTestDraft | null {
  if (!project || !application) return null
  try {
    const raw = window.sessionStorage.getItem(key(project, application))
    if (!raw || raw.length > 1_000_000) return null
    const draft: unknown = JSON.parse(raw)
    return validDraft(draft) && draft.projectId === project && draft.applicationId === application ? draft : null
  } catch { return null }
}
export function clearNewTestDraft(project: string, application: string): void {
  try { window.sessionStorage.removeItem(key(project, application)) } catch { /* Execution must not fail because local storage is unavailable. */ }
}
